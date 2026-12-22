//go:build livedb && (gsmobugs || gsmobugs_d)

// GSMO-39: the permission allowlists (databasePermissionNames,
// serverPermissionNames, schemaPermissionNames) are shorter than the
// engine's vocabulary, so ApplyPermission refuses real permissions — even a
// REVOKE of one the catalog already shows — before sending anything.
package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// gsmod39Grantable reports whether the server accepts GRANT perm (rendered by
// stmt) to a throwaway principal; the grant runs in a transaction that is
// always rolled back.
func gsmod39Grantable(ctx context.Context, db *sql.DB, stmt string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, stmt)
	return err
}

// TestGSMO39_AllowlistsCoverGrantableBuiltinPermissions compares each
// allowlist with sys.fn_builtin_permissions(<class>) on this instance. A
// builtin name counts as missing only if the server actually accepts a GRANT
// of it to a throwaway principal (rolled back) — the oracle is the server.
func TestGSMO39_AllowlistsCoverGrantableBuiltinPermissions(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 3*time.Minute)
	defer done()
	user, login := gsmoName("gd39u"), gsmoName("gd39l")
	schema := gsmoName("gd39s")
	gsmodCleanupSQL(t, db, gsmodDropSchemaSQL(schema), gsmodDropUserSQL(user))
	gsmodDropLogin(t, db, login)
	gsmoExec(t, ctx, db,
		"CREATE USER "+QuoteName(user)+" WITHOUT LOGIN",
		"CREATE SCHEMA "+QuoteName(schema)+" AUTHORIZATION dbo",
		"CREATE LOGIN "+QuoteName(login)+" WITH PASSWORD = N'Gsm0!d39-"+fmt.Sprint(time.Now().UnixNano()%1e6)+"', CHECK_POLICY = OFF")
	srv, _ := gsmodAdmin(t, ctx)
	builtin, err := srv.BuiltinPermissions(ctx)
	if err != nil {
		t.Fatalf("BuiltinPermissions: %v", err)
	}
	for _, c := range []struct {
		class   string
		allowed []string
		grant   func(perm string) string
	}{
		{"DATABASE", DatabasePermissionNames(), func(p string) string { return "GRANT " + p + " TO " + QuoteName(user) }},
		{"SCHEMA", SchemaPermissionNames(), func(p string) string {
			return "GRANT " + p + " ON SCHEMA::" + QuoteName(schema) + " TO " + QuoteName(user)
		}},
		{"SERVER", ServerPermissionNames(), func(p string) string { return "USE master; GRANT " + p + " TO " + QuoteName(login) }},
	} {
		t.Run(c.class, func(t *testing.T) {
			var missing, refused []string
			for _, b := range builtin {
				if b.Class != c.class || slices.Contains(c.allowed, b.Name) {
					continue
				}
				if c.class == "DATABASE" && b.Name == "ADMINISTER DATABASE BULK OPERATIONS" {
					continue // deliberately excluded (security.go)
				}
				if err := gsmod39Grantable(ctx, db, c.grant(b.Name)); err != nil {
					refused = append(refused, b.Name)
					continue
				}
				missing = append(missing, b.Name)
			}
			t.Logf("%s: allowlist %d names; builtin names the server refuses here (ignored): %v", c.class, len(c.allowed), refused)
			if len(missing) > 0 {
				t.Errorf("GSMO-39 (%s): %d permission names the server grants are missing from the allowlist: %s",
					c.class, len(missing), strings.Join(missing, ", "))
			}
		})
	}
}

// TestGSMO39_RevokeOfGrantedPermissionIsAccepted grants a permission with
// raw T-SQL and revokes it through ApplyPermission. The oracle is
// sys.database_permissions / sys.server_permissions before and after.
func TestGSMO39_RevokeOfGrantedPermissionIsAccepted(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 3*time.Minute)
	defer done()
	user, login, schema := gsmoName("gd39ru"), gsmoName("gd39rl"), gsmoName("gd39rs")
	gsmodCleanupSQL(t, db, gsmodDropSchemaSQL(schema), gsmodDropUserSQL(user))
	gsmodDropLogin(t, db, login)
	gsmoExec(t, ctx, db,
		"CREATE USER "+QuoteName(user)+" WITHOUT LOGIN",
		"CREATE SCHEMA "+QuoteName(schema)+" AUTHORIZATION dbo",
		"CREATE LOGIN "+QuoteName(login)+" WITH PASSWORD = N'Gsm0!d39-"+fmt.Sprint(time.Now().UnixNano()%1e6)+"', CHECK_POLICY = OFF")
	srv, d := gsmodAdmin(t, ctx)

	dbCount := func(perm string, class int) int64 {
		return gsmoCount(t, ctx, db, `SELECT COUNT(*) FROM sys.database_permissions
WHERE grantee_principal_id = DATABASE_PRINCIPAL_ID(@p1) AND permission_name = @p2 AND class = @p3`, user, perm, class)
	}
	for _, c := range []struct {
		name  string
		grant string
		sec   Securable
		perm  PermissionName
		count func() int64
		apply func() error
	}{
		{name: "database ALTER ANY DATABASE SCOPED CONFIGURATION", grant: "GRANT ALTER ANY DATABASE SCOPED CONFIGURATION TO " + QuoteName(user),
			sec: Securable{Class: SecurableDatabase}, perm: DatabasePermission("ALTER ANY DATABASE SCOPED CONFIGURATION"),
			count: func() int64 { return dbCount("ALTER ANY DATABASE SCOPED CONFIGURATION", 0) }},
		{name: "database VIEW DATABASE PERFORMANCE STATE", grant: "GRANT VIEW DATABASE PERFORMANCE STATE TO " + QuoteName(user),
			sec: Securable{Class: SecurableDatabase}, perm: DatabasePermission("VIEW DATABASE PERFORMANCE STATE"),
			count: func() int64 { return dbCount("VIEW DATABASE PERFORMANCE STATE", 0) }},
		{name: "database CREATE USER", grant: "GRANT CREATE USER TO " + QuoteName(user),
			sec: Securable{Class: SecurableDatabase}, perm: DatabasePermission("CREATE USER"),
			count: func() int64 { return dbCount("CREATE USER", 0) }},
		{name: "schema CREATE SEQUENCE", grant: "GRANT CREATE SEQUENCE ON SCHEMA::" + QuoteName(schema) + " TO " + QuoteName(user),
			sec: Securable{Class: SecurableSchema, Name: schema}, perm: ObjectPermission("CREATE SEQUENCE"),
			count: func() int64 { return dbCount("CREATE SEQUENCE", 3) }},
		{name: "schema UNMASK", grant: "GRANT UNMASK ON SCHEMA::" + QuoteName(schema) + " TO " + QuoteName(user),
			sec: Securable{Class: SecurableSchema, Name: schema}, perm: ObjectPermission("UNMASK"),
			count: func() int64 { return dbCount("UNMASK", 3) }},
		{name: "server VIEW SERVER PERFORMANCE STATE", grant: "USE master; GRANT VIEW SERVER PERFORMANCE STATE TO " + QuoteName(login),
			sec: Securable{Class: SecurableServer}, perm: ServerPermission("VIEW SERVER PERFORMANCE STATE"),
			count: func() int64 {
				return gsmoCount(t, ctx, db, `SELECT COUNT(*) FROM sys.server_permissions
WHERE grantee_principal_id = SUSER_ID(@p1) AND permission_name = N'VIEW SERVER PERFORMANCE STATE'`, login)
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			gsmoExec(t, ctx, db, c.grant)
			if n := c.count(); n != 1 {
				t.Fatalf("precondition: raw GRANT left %d rows, want 1", n)
			}
			var err error
			if c.sec.Class == SecurableServer {
				err = srv.ApplyPermission(ctx, VerbRevoke, c.sec, c.perm, login, PermissionOptions{})
			} else {
				err = d.ApplyPermission(ctx, VerbRevoke, c.sec, c.perm, user, PermissionOptions{})
			}
			after := c.count()
			if err != nil || after != 0 {
				t.Errorf("GSMO-39: ApplyPermission(REVOKE %s) of a permission the catalog shows granted: err=%v, rows after=%d; want nil, 0", c.name, err, after)
			}
		})
	}
}
