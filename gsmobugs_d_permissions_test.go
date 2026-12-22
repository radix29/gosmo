//go:build livedb && (gsmobugs || gsmobugs_d)

// GSMO-38: permissionEntrySelect (security.go) and columnPermissionSelect
// (column_permission.go) inner-join the grantor in sys.database_principals,
// so a permission whose grantor the caller cannot see disappears from
// Permissions / SchemaPermissions / DatabasePermissions / ColumnPermissions
// even though the caller sees the sys.database_permissions row itself.
package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"
)

// gsmod38Fixture builds, in HealthClinic, schema S with tables t and tc,
// users G (grantor) and R (grantee) WITHOUT LOGIN, and the chain
// dbo -> G WITH GRANT OPTION -> R at four scopes: object (SELECT on S.t),
// schema (EXECUTE on SCHEMA::S), database (CREATE PROCEDURE) and column
// (SELECT (c) on S.tc). G's grants run under EXECUTE AS USER = G, so
// grantor_principal_id of R's rows is G.
func gsmod38Fixture(t *testing.T, ctx context.Context, db *sql.DB) (schema, g, r string) {
	t.Helper()
	schema, g, r = gsmoName("gd38s"), gsmoName("gd38g"), gsmoName("gd38r")
	// R first: G cannot be dropped while R holds a permission G granted.
	gsmodCleanupSQL(t, db, gsmodDropSchemaSQL(schema), gsmodDropUserSQL(r), gsmodDropUserSQL(g))
	S, G, R := QuoteName(schema), QuoteName(g), QuoteName(r)
	gsmoExec(t, ctx, db,
		"CREATE USER "+G+" WITHOUT LOGIN",
		"CREATE USER "+R+" WITHOUT LOGIN",
		"CREATE SCHEMA "+S+" AUTHORIZATION dbo",
		"CREATE TABLE "+S+".t (id int NOT NULL, c int NULL)",
		"CREATE TABLE "+S+".tc (id int NOT NULL, c int NULL)",
		"GRANT SELECT ON "+S+".t TO "+G+" WITH GRANT OPTION",
		"GRANT EXECUTE ON SCHEMA::"+S+" TO "+G+" WITH GRANT OPTION",
		"GRANT CREATE PROCEDURE TO "+G+" WITH GRANT OPTION",
		"GRANT SELECT ON "+S+".tc (c) TO "+G+" WITH GRANT OPTION",
		"EXECUTE AS USER = "+QuoteLiteral(g)+";\n"+
			"GRANT SELECT ON "+S+".t TO "+R+";\n"+
			"GRANT EXECUTE ON SCHEMA::"+S+" TO "+R+";\n"+
			"GRANT CREATE PROCEDURE TO "+R+";\n"+
			"GRANT SELECT ON "+S+".tc (c) TO "+R+";\n"+
			"REVERT;",
	)
	// The admin control: every one of R's rows has grantor G.
	if n := gsmoCount(t, ctx, db, `SELECT COUNT(*) FROM sys.database_permissions
WHERE grantee_principal_id = DATABASE_PRINCIPAL_ID(@p1) AND grantor_principal_id = DATABASE_PRINCIPAL_ID(@p2)`, r, g); n != 4 {
		t.Fatalf("fixture: R has %d permissions granted by G, want 4", n)
	}
	return schema, g, r
}

func TestGSMO38_PermissionsKeepRowWithInvisibleGrantor(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 2*time.Minute)
	defer done()
	schema, g, r := gsmod38Fixture(t, ctx, db)
	_, admin := gsmodAdmin(t, ctx)
	rsrv, rd := gsmodServerAsUser(t, ctx, r)
	pool := rsrv.DB()

	if n := gsmoCount(t, ctx, pool, "SELECT COUNT(*) FROM sys.database_principals WHERE name = @p1", g); n != 0 {
		t.Skipf("grantor %s is visible to %s; GSMO-38 cannot be reproduced", g, r)
	}

	type entry struct{ principal, grantor, perm string }
	for _, c := range []struct {
		scope  string
		perm   string
		oracle string // as R: visible rows of the securable, one arg (schema)
		read   func(d *Database) ([]entry, error)
	}{
		{"object", "SELECT",
			"SELECT COUNT(*) FROM sys.database_permissions WHERE class = 1 AND major_id = OBJECT_ID(QUOTENAME(@p1) + N'.t') AND minor_id = 0",
			func(d *Database) ([]entry, error) {
				es, err := d.Permissions(ctx, schema, "t")
				var out []entry
				for _, e := range es {
					out = append(out, entry{e.Principal, e.Grantor, string(e.Permission)})
				}
				return out, err
			}},
		{"schema", "EXECUTE",
			"SELECT COUNT(*) FROM sys.database_permissions WHERE class = 3 AND major_id = SCHEMA_ID(@p1)",
			func(d *Database) ([]entry, error) {
				es, err := d.SchemaPermissions(ctx, schema)
				var out []entry
				for _, e := range es {
					out = append(out, entry{e.Principal, e.Grantor, string(e.Permission)})
				}
				return out, err
			}},
		{"database", "CREATE PROCEDURE",
			"SELECT COUNT(*) FROM sys.database_permissions WHERE class = 0 AND @p1 IS NOT NULL",
			func(d *Database) ([]entry, error) {
				es, err := d.DatabasePermissions(ctx)
				var out []entry
				for _, e := range es {
					out = append(out, entry{e.Principal, e.Grantor, string(e.Permission)})
				}
				return out, err
			}},
		{"column", "SELECT",
			"SELECT COUNT(*) FROM sys.database_permissions WHERE class = 1 AND major_id = OBJECT_ID(QUOTENAME(@p1) + N'.tc') AND minor_id > 0",
			func(d *Database) ([]entry, error) {
				es, err := d.ColumnPermissions(ctx, schema, "tc")
				var out []entry
				for _, e := range es {
					out = append(out, entry{e.Principal, e.Grantor, string(e.Permission)})
				}
				return out, err
			}},
	} {
		t.Run(c.scope, func(t *testing.T) {
			has := func(es []entry) bool {
				for _, e := range es {
					if e.principal == r && e.perm == c.perm {
						return true
					}
				}
				return false
			}
			// Admin control: the row is there with grantor G.
			adm, err := c.read(admin)
			if err != nil {
				t.Fatalf("admin read: %v", err)
			}
			if !has(adm) {
				t.Fatalf("admin control: %s %s for %s missing: %v", c.scope, c.perm, r, adm)
			}
			visible := gsmoCount(t, ctx, pool, c.oracle, schema)
			got, err := c.read(rd)
			if err != nil {
				t.Fatalf("read as %s: %v", r, err)
			}
			t.Logf("%s: R sees %d catalog rows, API returned %d: %v", c.scope, visible, len(got), got)
			if visible == 0 {
				t.Skipf("%s: the row is not visible to R in sys.database_permissions; not reproducible at this scope", c.scope)
			}
			if !has(got) || int64(len(got)) != visible {
				t.Errorf("GSMO-38 (%s): as %s the API returned %d entries %v; want %d (sys.database_permissions rows visible to R), including %s %s granted by an invisible grantor",
					c.scope, r, len(got), got, visible, r, c.perm)
			}
		})
	}
}

// TestPerfGSMO38_Permissions measures the three permission reads whose
// grantor JOIN the fix turns into a LEFT JOIN, with 500 grantees holding
// object, schema and database grants in an isolated schema of HealthClinic.
func TestPerfGSMO38_Permissions(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 15*time.Minute)
	defer done()
	const users = 500
	schema, prefix := gsmoName("gd38ps"), gsmoName("gd38pu")
	gsmodCleanupSQL(t, db, gsmodDropSchemaSQL(schema), fmt.Sprintf(`DECLARE @s nvarchar(max) = N'';
SELECT @s += N'DROP USER ' + QUOTENAME(name) + N';' FROM sys.database_principals WHERE name LIKE %s;
EXEC (@s);`, QuoteLiteral(prefix+"[_]%")))
	start := time.Now()
	gsmoExec(t, ctx, db,
		"CREATE SCHEMA "+QuoteName(schema)+" AUTHORIZATION dbo",
		"CREATE TABLE "+QuoteName(schema)+".t (id int NOT NULL)",
		fmt.Sprintf(`DECLARE @i int = 1, @u sysname, @q nvarchar(max);
WHILE @i <= %d
BEGIN
  SET @u = QUOTENAME(%s + N'_' + CAST(@i AS nvarchar(10)));
  SET @q = N'CREATE USER ' + @u + N' WITHOUT LOGIN; GRANT SELECT, INSERT ON %s.t TO ' + @u
         + N'; GRANT EXECUTE ON SCHEMA::%s TO ' + @u + N'; GRANT CREATE VIEW TO ' + @u + N';';
  EXEC (@q);
  SET @i += 1;
END`, users, QuoteLiteral(prefix), QuoteName(schema), QuoteName(schema)),
	)
	t.Logf("fixture: %d users, %d object + %d schema + %d database grants, %v",
		users, 2*users, users, users, time.Since(start).Round(time.Millisecond))
	_, d := gsmodAdmin(t, ctx)
	gsmoMeasure(t, "GSMO-38", "Permissions", func() error {
		es, err := d.Permissions(ctx, schema, "t")
		if err == nil && len(es) != 2*users {
			return fmt.Errorf("Permissions = %d entries, want %d", len(es), 2*users)
		}
		return err
	})
	gsmoMeasure(t, "GSMO-38", "SchemaPermissions", func() error {
		_, err := d.SchemaPermissions(ctx, schema)
		return err
	})
	gsmoMeasure(t, "GSMO-38", "DatabasePermissions", func() error {
		_, err := d.DatabasePermissions(ctx)
		return err
	})
}
