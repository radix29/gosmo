//go:build livedb && (gsmobugs || gsmobugs_c)

// Live helpers for group c's GSMO regression tests (GSMO-22, 23, 24, 25, 32,
// 33). Every fixture lives in HealthClinic, in a schema (or, for routes, a
// database-scoped object) named gsmo_c_*, and is dropped by t.Cleanup.
package gosmo

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

// gsmocSetup opens the HealthClinic pool, registers its close as the first
// cleanup (so it runs last), and returns the gosmo Database for HealthClinic.
func gsmocSetup(t *testing.T, timeout time.Duration) (*sql.DB, context.Context, *Database) {
	t.Helper()
	db, ctx, done := gsmoLiveDB(t, timeout)
	t.Cleanup(done)
	srv, err := NewServer(ctx, db)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	d, err := srv.DatabaseByName(ctx, gsmoDatabase)
	if err != nil {
		t.Fatalf("DatabaseByName %s: %v", gsmoDatabase, err)
	}
	return db, ctx, d
}

// gsmocSchema creates a uniquely named schema and drops it, with every
// table, view and procedure in it, on cleanup.
func gsmocSchema(t *testing.T, ctx context.Context, db *sql.DB, prefix string) string {
	t.Helper()
	s := gsmoName("c_" + prefix)
	gsmoExec(t, ctx, db, "CREATE SCHEMA "+QuoteName(s))
	t.Cleanup(func() { gsmocDropSchema(t, db, s) })
	return s
}

func gsmocDropSchema(t *testing.T, db *sql.DB, s string) {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	const q = `
DECLARE @sql nvarchar(max) = N'';
SELECT @sql += N'DROP ' + CASE o.type WHEN 'U' THEN N'TABLE' WHEN 'V' THEN N'VIEW' ELSE N'PROCEDURE' END
             + N' ' + QUOTENAME(SCHEMA_NAME(o.schema_id)) + N'.' + QUOTENAME(o.name) + N';'
FROM   sys.objects o
WHERE  o.schema_id = SCHEMA_ID(@p1) AND o.type IN ('U', 'V', 'P') AND o.parent_object_id = 0
ORDER  BY CASE o.type WHEN 'U' THEN 2 ELSE 1 END;
EXEC (@sql);
SET @sql = N'DROP SCHEMA ' + QUOTENAME(@p1);
IF SCHEMA_ID(@p1) IS NOT NULL EXEC (@sql);`
	if _, err := db.ExecContext(c, q, s); err != nil {
		t.Errorf("cleanup schema %s: %v", s, err)
	}
}
