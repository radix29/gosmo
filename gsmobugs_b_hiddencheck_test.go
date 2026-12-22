//go:build livedb && (gsmobugs || gsmobugs_b)

// GSMO-02: ScriptCheckConstraint for a login that sees the table but not the
// CHECK's definition (sys.check_constraints.definition IS NULL without VIEW
// DEFINITION) returned "ADD CONSTRAINT [..] CHECK ;" with a nil error, and
// under DropAndCreate a valid DROP in front of it. CREATE and DROP+CREATE
// must refuse with ErrDefinitionHidden; DROP alone needs no definition.
package gosmo

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestGSMO02_ScriptCheckConstraintRefusesHiddenDefinition(t *testing.T) {
	db, ctx, d := gsmobHealthClinic(t, 2*time.Minute)
	schema := gsmobSchema(t, ctx, db, "ck")
	const table, ck = "K", "ck_own"
	tbl := qualifiedName(schema, table)
	gsmoExec(t, ctx, db, fmt.Sprintf("CREATE TABLE %s (id int NOT NULL CONSTRAINT %s CHECK (id > 0))", tbl, QuoteName(ck)))

	login := gsmoName("b_ckl")
	pass := "Gs!" + strings.TrimPrefix(login, "gsmo_b_ckl_") + "#Qz9"
	gsmoExec(t, ctx, db, "CREATE LOGIN "+QuoteName(login)+" WITH PASSWORD = N'"+pass+"', CHECK_POLICY = OFF")
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if _, err := db.ExecContext(c, "DROP LOGIN "+QuoteName(login)); err != nil {
			t.Errorf("cleanup: drop login: %v", err)
		}
	})
	gsmoExec(t, ctx, db, "CREATE USER "+QuoteName(login)+" FOR LOGIN "+QuoteName(login))
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if _, err := db.ExecContext(c, "DROP USER "+QuoteName(login)); err != nil {
			t.Errorf("cleanup: drop user: %v", err)
		}
	})
	gsmoExec(t, ctx, db, "GRANT SELECT ON "+tbl+" TO "+QuoteName(login))

	ldb := liveOpenAs(t, login, pass)
	t.Cleanup(func() { ldb.Close() }) // runs before DROP USER / DROP LOGIN

	// Oracle: the restricted login sees the constraint, not its definition.
	var dbName string
	var defNull int
	if err := ldb.QueryRowContext(ctx, `SELECT DB_NAME(), CASE WHEN cc.definition IS NULL THEN 1 ELSE 0 END
FROM sys.check_constraints cc WHERE cc.parent_object_id = OBJECT_ID(@p1) AND cc.name = @p2`, tbl, ck).Scan(&dbName, &defNull); err != nil {
		t.Fatalf("oracle as %s: %v", login, err)
	}
	if dbName != gsmoDatabase || defNull != 1 {
		t.Fatalf("precondition: as %s DB_NAME()=%q definition-is-null=%d, want %s and 1", login, dbName, defNull, gsmoDatabase)
	}
	ld, err := liveServer(t, ldb, ctx).DatabaseByName(ctx, gsmoDatabase)
	if err != nil {
		t.Fatalf("DatabaseByName as %s: %v", login, err)
	}

	for _, tc := range []struct {
		name string
		v    ScriptVerb
	}{{"Create", ScriptCreate}, {"DropAndCreate", ScriptDropAndCreate}} {
		t.Run("verb "+tc.name, func(t *testing.T) {
			s, err := gsmobScripter(ld, tc.v).ScriptCheckConstraint(ctx, schema, table, ck)
			if !errors.Is(err, ErrDefinitionHidden) {
				t.Errorf("GSMO-02: ScriptCheckConstraint(%s) as restricted user: got err=%v script=%q; want ErrDefinitionHidden and no script", tc.name, err, s)
			}
			if strings.Contains(strings.ToUpper(s), "DROP CONSTRAINT") {
				t.Errorf("GSMO-02: %s emitted a DROP ahead of an unbuildable CREATE:\n%s", tc.name, s)
			}
		})
	}
	t.Run("verb Drop", func(t *testing.T) {
		s, err := gsmobScripter(ld, ScriptDrop).ScriptCheckConstraint(ctx, schema, table, ck)
		if err != nil || !strings.Contains(s, "DROP CONSTRAINT") {
			t.Errorf("GSMO-02: ScriptCheckConstraint(Drop) as restricted user = %q, %v; want a DROP CONSTRAINT and nil", s, err)
		}
	})
	t.Run("admin control", func(t *testing.T) {
		s, err := gsmobScripter(d, ScriptCreate).ScriptCheckConstraint(ctx, schema, table, ck)
		if err != nil || !strings.Contains(s, "CHECK ([id]>(0))") {
			t.Errorf("ScriptCheckConstraint as admin = %q, %v; want CHECK ([id]>(0))", s, err)
		}
	})
}
