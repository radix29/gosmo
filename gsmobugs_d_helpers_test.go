//go:build livedb && (gsmobugs || gsmobugs_d)

// Group d helpers for the GSMO regression tests: pools that run as a lesser
// principal, throwaway schemas and databases, and their cleanup.
package gosmo

import (
	"context"
	"database/sql"
	"net/url"
	"strings"
	"testing"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
)

// gsmodServerAsUser is a gosmo Server on the -livedb server whose every
// pooled session runs EXECUTE AS USER = user (in HealthClinic) through
// SessionInitSQL, so gosmo's own queries run as that database user. The pool
// is closed in t.Cleanup; register the user's drop before calling this so the
// pool closes first.
func gsmodServerAsUser(t *testing.T, ctx context.Context, user string) (*Server, *Database) {
	t.Helper()
	c, err := mssql.NewConnector(*liveDSN)
	if err != nil {
		t.Fatalf("connector: %v", err)
	}
	c.SessionInitSQL = "EXECUTE AS USER = " + QuoteLiteral(user)
	pool := sql.OpenDB(c)
	pool.SetMaxOpenConns(2)
	srv, err := NewServer(ctx, pool)
	if err != nil {
		pool.Close()
		t.Fatalf("NewServer as %s: %v", user, err)
	}
	t.Cleanup(func() { srv.Close() })
	var who, dbName string
	if err := pool.QueryRowContext(ctx, "SELECT USER_NAME(), DB_NAME()").Scan(&who, &dbName); err != nil {
		t.Fatalf("whoami as %s: %v", user, err)
	}
	if who != user || dbName != gsmoDatabase {
		t.Fatalf("impersonated pool runs as %q in %q, want %q in %q", who, dbName, user, gsmoDatabase)
	}
	d, err := srv.DatabaseByName(ctx, gsmoDatabase)
	if err != nil {
		t.Fatalf("DatabaseByName as %s: %v", user, err)
	}
	return srv, d
}

// gsmodAdmin is an admin gosmo Server on its own pool (NewServer takes the
// pool's ownership) and its HealthClinic Database, closed in t.Cleanup.
func gsmodAdmin(t *testing.T, ctx context.Context) (*Server, *Database) {
	t.Helper()
	pool, err := sql.Open("sqlserver", *liveDSN)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	srv, err := NewServer(ctx, pool)
	if err != nil {
		pool.Close()
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(func() { srv.Close() })
	d, err := srv.DatabaseByName(ctx, gsmoDatabase)
	if err != nil {
		t.Fatalf("DatabaseByName: %v", err)
	}
	return srv, d
}

// gsmodLoginDSN is the -livedb DSN as login, pointed at master (a throwaway
// login has no user in HealthClinic).
func gsmodLoginDSN(t *testing.T, login, pass string) string {
	t.Helper()
	u, err := url.Parse(*liveDSN)
	if err != nil {
		t.Fatalf("parse -livedb DSN: %v", err)
	}
	u.User = url.UserPassword(login, pass)
	q := u.Query()
	for k := range q {
		if strings.EqualFold(k, "database") || strings.EqualFold(k, "initial catalog") {
			q.Del(k)
		}
	}
	q.Set("database", "master")
	u.RawQuery = q.Encode()
	return u.String()
}

// gsmodCleanupSQL runs stmts in t.Cleanup on a fresh admin pool (the test's
// own pool is closed by then), failing the test on an error.
func gsmodCleanupSQL(t *testing.T, _ *sql.DB, stmts ...string) {
	t.Helper()
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		db, err := sql.Open("sqlserver", *liveDSN)
		if err != nil {
			t.Errorf("cleanup open: %v", err)
			return
		}
		defer db.Close()
		for _, s := range stmts {
			if _, err := db.ExecContext(c, s); err != nil {
				t.Errorf("cleanup %q: %v", s, err)
			}
		}
	})
}

// gsmodDropSchemaSQL drops every table in schema, then the schema.
func gsmodDropSchemaSQL(schema string) string {
	return `DECLARE @s nvarchar(max) = N'';
SELECT @s += N'DROP TABLE ' + QUOTENAME(SCHEMA_NAME(schema_id)) + N'.' + QUOTENAME(name) + N';'
FROM sys.tables WHERE schema_id = SCHEMA_ID(` + QuoteLiteral(schema) + `);
EXEC (@s);
IF SCHEMA_ID(` + QuoteLiteral(schema) + `) IS NOT NULL DROP SCHEMA ` + QuoteName(schema) + `;`
}

// gsmodDropUserSQL drops a database user if present.
func gsmodDropUserSQL(user string) string {
	return "IF DATABASE_PRINCIPAL_ID(" + QuoteLiteral(user) + ") IS NOT NULL DROP USER " + QuoteName(user)
}

// gsmodDropLogin drops a login in t.Cleanup, retrying while a just-closed
// pool's sessions are still logging out.
func gsmodDropLogin(t *testing.T, _ *sql.DB, login string) {
	t.Helper()
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		db, err := sql.Open("sqlserver", *liveDSN)
		if err != nil {
			t.Errorf("cleanup open: %v", err)
			return
		}
		defer db.Close()
		for i := 0; i < 20; i++ {
			_, err = db.ExecContext(c, "IF SUSER_ID("+QuoteLiteral(login)+") IS NOT NULL DROP LOGIN "+QuoteName(login))
			if err == nil {
				return
			}
			time.Sleep(500 * time.Millisecond)
		}
		t.Errorf("cleanup: DROP LOGIN %s: %v", login, err)
	})
}

// gsmodScratchDB creates a throwaway database named gsmo_<prefix>_<n>,
// optionally with a collation, dropped in t.Cleanup.
func gsmodScratchDB(t *testing.T, db *sql.DB, ctx context.Context, prefix, collation string) *Database {
	t.Helper()
	name := gsmoName(prefix)
	gsmodCleanupSQL(t, db,
		"IF DB_ID("+QuoteLiteral(name)+") IS NOT NULL ALTER DATABASE "+QuoteName(name)+" SET SINGLE_USER WITH ROLLBACK IMMEDIATE",
		"IF DB_ID("+QuoteLiteral(name)+") IS NOT NULL DROP DATABASE "+QuoteName(name))
	var d *Database
	if collation != "" {
		d, _ = liveScratchDBCollated(t, db, ctx, name, collation)
	} else {
		d, _ = liveScratchDB(t, db, ctx, name)
	}
	return d
}

// gsmodCheckNoLeftovers fails if any gsmo_gd* object of this group remains:
// databases, logins, and schemas/users in HealthClinic.
func gsmodCheckNoLeftovers(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	n := gsmoCount(t, ctx, db, `SELECT
  (SELECT COUNT(*) FROM sys.databases WHERE name LIKE N'gsmo[_]gd%')
+ (SELECT COUNT(*) FROM sys.server_principals WHERE name LIKE N'gsmo[_]gd%')
+ (SELECT COUNT(*) FROM sys.schemas WHERE name LIKE N'gsmo[_]gd%')
+ (SELECT COUNT(*) FROM sys.database_principals WHERE name LIKE N'gsmo[_]gd%')`)
	if n != 0 {
		t.Errorf("leftover gsmo_gd* objects: %d", n)
	}
}
