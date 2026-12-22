//go:build livedb && (gsmobugs || gsmobugs_d)

// GSMO-07: a JOIN on sys.database_principals for the owner hides objects the
// caller can see when the owner principal is not visible to the caller.
// Table.Detail (table.go detailSelect) and FindSecurables' schema branch
// (securable_search.go findSecurablesFrom) both inner-join the owner.
package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"testing"
	"time"
)

// gsmod07Fixture creates, in HealthClinic, an owner (USER WITHOUT LOGIN), a
// reader (USER WITHOUT LOGIN), a schema owned by the owner holding tables
// tables t1..tN (owned through the schema), and grants the reader SELECT on
// the schema. Everything is dropped in t.Cleanup.
func gsmod07Fixture(t *testing.T, ctx context.Context, db *sql.DB, tables int) (schema, owner, reader string) {
	t.Helper()
	schema, owner, reader = gsmoName("gd07s"), gsmoName("gd07o"), gsmoName("gd07r")
	gsmodCleanupSQL(t, db, gsmodDropSchemaSQL(schema), gsmodDropUserSQL(reader), gsmodDropUserSQL(owner))
	gsmoExec(t, ctx, db,
		"CREATE USER "+QuoteName(owner)+" WITHOUT LOGIN",
		"CREATE USER "+QuoteName(reader)+" WITHOUT LOGIN",
		"CREATE SCHEMA "+QuoteName(schema)+" AUTHORIZATION "+QuoteName(owner),
		fmt.Sprintf(`DECLARE @i int = 1;
WHILE @i <= %d
BEGIN
  DECLARE @q nvarchar(400) = N'CREATE TABLE %s.' + QUOTENAME(N't' + CAST(@i AS nvarchar(10))) + N' (id int NOT NULL)';
  EXEC (@q);
  SET @i += 1;
END`, tables, QuoteName(schema)),
		"GRANT SELECT ON SCHEMA::"+QuoteName(schema)+" TO "+QuoteName(reader),
	)
	return schema, owner, reader
}

// gsmod07Oracle checks, on the reader's own session, that the reader sees the
// schema and the table but not their owner — the condition GSMO-07 needs.
func gsmod07Oracle(t *testing.T, ctx context.Context, srv *Server, schema, owner string) {
	t.Helper()
	pool := srv.DB()
	if n := gsmoCount(t, ctx, pool, "SELECT COUNT(*) FROM sys.schemas WHERE name = @p1", schema); n != 1 {
		t.Fatalf("precondition: reader sees %d schemas named %s, want 1", n, schema)
	}
	if n := gsmoCount(t, ctx, pool, "SELECT COUNT(*) FROM sys.tables WHERE schema_id = SCHEMA_ID(@p1) AND name = N't1'", schema); n != 1 {
		t.Fatalf("precondition: reader sees %d tables %s.t1, want 1", n, schema)
	}
	if n := gsmoCount(t, ctx, pool, "SELECT COUNT(*) FROM sys.database_principals WHERE name = @p1", owner); n != 0 {
		t.Skipf("owner %s is visible to the reader (%d rows); GSMO-07 cannot be reproduced", owner, n)
	}
}

func TestGSMO07_TableDetailToleratesInvisibleOwner(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 2*time.Minute)
	defer done()
	schema, owner, reader := gsmod07Fixture(t, ctx, db, 1)
	srv, d := gsmodServerAsUser(t, ctx, reader)
	gsmod07Oracle(t, ctx, srv, schema, owner)

	tb, err := d.TableByName(ctx, schema, "t1")
	if err != nil {
		t.Fatalf("TableByName as reader: %v (the reader sees the table in sys.tables)", err)
	}
	det, err := tb.Detail(ctx)
	if err != nil {
		t.Fatalf("GSMO-07: Table.Detail as a reader who sees %s.t1 but not its owner: got error %v; want a detail with an empty Owner", schema, err)
	}
	if det.Owner != "" || !det.OwnedBySchemaOwner {
		t.Errorf("GSMO-07: Detail Owner %q, OwnedBySchemaOwner %v; want \"\" (owner not visible), true", det.Owner, det.OwnedBySchemaOwner)
	}
}

func TestGSMO07_FindSecurablesListsSchemaWithInvisibleOwner(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 2*time.Minute)
	defer done()
	schema, owner, reader := gsmod07Fixture(t, ctx, db, 1)
	srv, d := gsmodServerAsUser(t, ctx, reader)
	gsmod07Oracle(t, ctx, srv, schema, owner)

	got, err := d.FindSecurables(ctx, SecurableSearch{Name: schema})
	if err != nil {
		t.Fatalf("FindSecurables as reader: %v", err)
	}
	var names []string
	for _, s := range got {
		names = append(names, fmt.Sprintf("%s:%s.%s", s.Class, s.Schema, s.Name))
	}
	want := []string{"SCHEMA:." + schema, "TABLE:" + schema + ".t1"}
	for _, w := range want {
		if !slices.Contains(names, w) {
			t.Errorf("GSMO-07: FindSecurables(%q) as reader = %v; want it to contain %s (oracle: sys.schemas/sys.tables as reader list it)", schema, names, w)
		}
	}
}

// TestPerfGSMO07_TableDetailAndFindSecurables measures the two reads whose
// owner JOIN the fix turns into a LEFT JOIN (or drops), on a schema of 2000
// tables owned by a USER WITHOUT LOGIN, as the admin (who sees the owner, so
// both shapes return the same rows).
func TestPerfGSMO07_TableDetailAndFindSecurables(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 15*time.Minute)
	defer done()
	start := time.Now()
	schema, _, _ := gsmod07Fixture(t, ctx, db, 2000)
	t.Logf("fixture: 2000 tables in %s, %v", schema, time.Since(start).Round(time.Millisecond))
	_, d := gsmodAdmin(t, ctx)

	tables, err := d.TablesBySchema(ctx, schema)
	if err != nil || len(tables) != 2000 {
		t.Fatalf("TablesBySchema: %d, %v", len(tables), err)
	}
	gsmoMeasure(t, "GSMO-07", "Table.Detail x200", func() error {
		for _, tb := range tables[:200] {
			if _, err := tb.Detail(ctx); err != nil {
				return err
			}
		}
		return nil
	})
	gsmoMeasure(t, "GSMO-07", "FindSecurables(schema)", func() error {
		got, err := d.FindSecurables(ctx, SecurableSearch{Name: schema})
		if err == nil && len(got) != 2001 {
			return fmt.Errorf("FindSecurables returned %d, want 2001", len(got))
		}
		return err
	})
	gsmoMeasure(t, "GSMO-07", "FindSecurables(all)", func() error {
		_, err := d.FindSecurables(ctx, SecurableSearch{})
		return err
	})
}
