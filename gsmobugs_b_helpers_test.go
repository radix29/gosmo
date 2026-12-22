//go:build livedb && (gsmobugs || gsmobugs_b)

// Group b helpers for the GSMO regression tests: a HealthClinic handle and an
// isolated, self-cleaning schema per test.
package gosmo

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

// gsmobHealthClinic opens the HealthClinic pool (DB_NAME() verified by
// gsmoLiveDB) and its *Database. The pool closes in t.Cleanup, after every
// cleanup registered later.
func gsmobHealthClinic(t *testing.T, timeout time.Duration) (*sql.DB, context.Context, *Database) {
	t.Helper()
	db, ctx, done := gsmoLiveDB(t, timeout)
	t.Cleanup(done)
	d, err := liveServer(t, db, ctx).DatabaseByName(ctx, gsmoDatabase)
	if err != nil {
		t.Fatalf("DatabaseByName %s: %v", gsmoDatabase, err)
	}
	return db, ctx, d
}

// gsmobSchema creates a uniquely named schema in HealthClinic and drops it,
// with every table in it, in t.Cleanup.
func gsmobSchema(t *testing.T, ctx context.Context, db *sql.DB, prefix string) string {
	t.Helper()
	name := gsmoName("b_" + prefix)
	gsmoExec(t, ctx, db, "CREATE SCHEMA "+QuoteName(name))
	t.Cleanup(func() { gsmobDropSchema(t, db, name) })
	return name
}

// gsmobDropSchema drops every table of schema (edges before nodes is not
// needed: graph tables carry no FK) and then the schema itself.
func gsmobDropSchema(t *testing.T, db *sql.DB, schema string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	const q = `
DECLARE @s nvarchar(max) = N'';
SELECT @s += N'DROP TABLE ' + QUOTENAME(SCHEMA_NAME(schema_id)) + N'.' + QUOTENAME(name) + N';'
FROM   sys.tables WHERE schema_id = SCHEMA_ID(@p1);
EXEC (@s);
SET @s = N'DROP SCHEMA ' + QUOTENAME(@p1);
IF SCHEMA_ID(@p1) IS NOT NULL EXEC (@s);`
	if _, err := db.ExecContext(ctx, q, schema); err != nil {
		t.Errorf("cleanup: drop schema %s: %v", schema, err)
	}
}

// gsmobDropPartition drops a partition scheme (if any) and then a partition
// function created by the current test, by exact name.
func gsmobDropPartition(t *testing.T, db *sql.DB, scheme, function string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if scheme != "" {
		if _, err := db.ExecContext(ctx, `IF EXISTS (SELECT 1 FROM sys.partition_schemes WHERE name = @p1)
BEGIN DECLARE @s nvarchar(400) = N'DROP PARTITION SCHEME ' + QUOTENAME(@p1); EXEC (@s); END`, scheme); err != nil {
			t.Errorf("cleanup: drop partition scheme %s: %v", scheme, err)
		}
	}
	if function != "" {
		if _, err := db.ExecContext(ctx, `IF EXISTS (SELECT 1 FROM sys.partition_functions WHERE name = @p1)
BEGIN DECLARE @s nvarchar(400) = N'DROP PARTITION FUNCTION ' + QUOTENAME(@p1); EXEC (@s); END`, function); err != nil {
			t.Errorf("cleanup: drop partition function %s: %v", function, err)
		}
	}
}

// gsmobRunScript runs each GO batch of script in HealthClinic on one pinned
// connection and returns the first error, with the failing batch.
func gsmobRunScript(ctx context.Context, db *sql.DB, script string) (string, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "USE "+QuoteName(gsmoDatabase)); err != nil {
		return "USE", err
	}
	for _, batch := range splitGoBatches(script) {
		if _, err := conn.ExecContext(ctx, batch); err != nil {
			return batch, err
		}
	}
	return "", nil
}

// gsmobScripter is a Scripter on d with the default options and verb v.
func gsmobScripter(d *Database, v ScriptVerb) *Scripter {
	o := DefaultScriptOptions()
	o.Verb = v
	return NewScripter(d, o)
}
