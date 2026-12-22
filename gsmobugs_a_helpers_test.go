//go:build livedb && (gsmobugs || gsmobugs_a)

// Group a helpers for the GSMO SQL-fixture tests (GSMO-01, 03, 04, 05, 27).
//
// The conditions behind those bugs cannot be produced in the real DMVs on
// this instance: Query Store's in-memory and persisted rows for one key, two
// MARS requests of one session (go-mssqldb has no MARS), a supplementary
// character in a cached batch under an _SC collation. So the public API runs
// over a pool whose driver rewrites the sys.* sources it reads into tables of
// an isolated schema in HealthClinic, filled with controlled rows. Every
// other part of the SQL the API generates — joins, grouping, aggregates,
// parameters — runs unchanged on the real server, and whatever shape a fix
// gives the query, the same substitution still applies to it.
package gosmo

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
)

// gsmoaRewriter turns every sys.<view> the fixture covers into the fixture's
// three-part table name. It is applied to statement text and to every string
// argument, because a database read goes as an RPC of sp_executesql with the
// query as its first argument (procRead).
type gsmoaRewriter struct {
	re      *regexp.Regexp
	schema  string
	enabled atomic.Bool
}

func newGsmoaRewriter(schema string, views []string) *gsmoaRewriter {
	alt := make([]string, len(views))
	for i, v := range views {
		alt[i] = regexp.QuoteMeta(v)
	}
	return &gsmoaRewriter{
		re:     regexp.MustCompile(`(?i)\bsys\.(` + strings.Join(alt, "|") + `)\b`),
		schema: schema,
	}
}

func (r *gsmoaRewriter) rewrite(s string) string {
	if !r.enabled.Load() {
		return s
	}
	return r.re.ReplaceAllStringFunc(s, func(m string) string {
		return "[" + gsmoDatabase + "].[" + r.schema + "].[" + strings.ToLower(m[len("sys."):]) + "]"
	})
}

type gsmoaConnector struct {
	inner driver.Connector
	rw    *gsmoaRewriter
}

func (c *gsmoaConnector) Connect(ctx context.Context) (driver.Conn, error) {
	cn, err := c.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &gsmoaConn{inner: cn, rw: c.rw}, nil
}

func (c *gsmoaConnector) Driver() driver.Driver { return c.inner.Driver() }

type gsmoaConn struct {
	inner driver.Conn
	rw    *gsmoaRewriter
}

func (c *gsmoaConn) Prepare(q string) (driver.Stmt, error) { return c.inner.Prepare(c.rw.rewrite(q)) }
func (c *gsmoaConn) Close() error                          { return c.inner.Close() }
func (c *gsmoaConn) Begin() (driver.Tx, error)             { return c.inner.Begin() } //nolint:staticcheck

func (c *gsmoaConn) PrepareContext(ctx context.Context, q string) (driver.Stmt, error) {
	return c.inner.(driver.ConnPrepareContext).PrepareContext(ctx, c.rw.rewrite(q))
}

func (c *gsmoaConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.inner.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

func (c *gsmoaConn) Ping(ctx context.Context) error { return c.inner.(driver.Pinger).Ping(ctx) }

func (c *gsmoaConn) ResetSession(ctx context.Context) error {
	return c.inner.(driver.SessionResetter).ResetSession(ctx)
}

func (c *gsmoaConn) IsValid() bool { return c.inner.(driver.Validator).IsValid() }

// CheckNamedValue rewrites a string argument before go-mssqldb sees it: the
// sp_executesql text of a database read arrives here, not in Prepare.
func (c *gsmoaConn) CheckNamedValue(nv *driver.NamedValue) error {
	if s, ok := nv.Value.(string); ok {
		nv.Value = c.rw.rewrite(s)
	}
	return c.inner.(driver.NamedValueChecker).CheckNamedValue(nv)
}

// gsmoaFixture is one isolated schema in HealthClinic holding fixture copies
// of the sys.* views a test substitutes, and a gosmo Server whose reads see
// those copies in place of the real views.
type gsmoaFixture struct {
	t      *testing.T
	ctx    context.Context
	admin  *sql.DB // unrewritten pool, for setup and oracles
	Schema string
	Srv    *Server
	rw     *gsmoaRewriter
}

// gsmoaNewFixture creates the schema and, for each view, an empty table with
// the view's columns, every one nullable (the LEFT JOIN makes SELECT INTO
// drop NOT NULL), so a row names only the columns the test controls. TVFs
// (sys.dm_exec_sql_text and the like) are substituted by functions the test
// creates itself with gsmoaExec; list them in tvfs.
func gsmoaNewFixture(t *testing.T, ctx context.Context, admin *sql.DB, prefix string, views, tvfs []string) *gsmoaFixture {
	t.Helper()
	schema := gsmoName("a_" + prefix)
	f := &gsmoaFixture{t: t, ctx: ctx, admin: admin, Schema: schema}
	gsmoExec(t, ctx, admin, "CREATE SCHEMA "+QuoteName(schema))
	t.Cleanup(func() { gsmoaDropSchema(t, admin, schema) })
	for _, v := range views {
		gsmoExec(t, ctx, admin, fmt.Sprintf(
			"SELECT TOP (0) v.* INTO %s FROM (VALUES (1)) AS d(x) LEFT JOIN sys.%s AS v ON 1 = 0",
			f.Table(v), v))
	}
	f.rw = newGsmoaRewriter(schema, append(append([]string{}, views...), tvfs...))
	conn, err := mssql.NewConnector(*liveDSN)
	if err != nil {
		t.Fatalf("connector: %v", err)
	}
	pool := sql.OpenDB(&gsmoaConnector{inner: conn, rw: f.rw})
	t.Cleanup(func() { pool.Close() })
	srv, err := NewServer(ctx, pool)
	if err != nil {
		t.Fatalf("NewServer over the fixture pool: %v", err)
	}
	f.Srv = srv
	f.rw.enabled.Store(true)
	return f
}

// Table is the fixture copy of sys.<view>, three-part and quoted.
func (f *gsmoaFixture) Table(view string) string {
	return QuoteName(gsmoDatabase) + "." + QuoteName(f.Schema) + "." + QuoteName(view)
}

// Exec runs setup statements on the unrewritten pool.
func (f *gsmoaFixture) Exec(stmts ...string) {
	f.t.Helper()
	gsmoExec(f.t, f.ctx, f.admin, stmts...)
}

// gsmoaDropSchema drops every object in schema, then the schema. It runs in
// cleanup on a fresh context, so a timed-out test still cleans up.
func gsmoaDropSchema(t *testing.T, db *sql.DB, schema string) {
	ctx := context.Background()
	rows, err := db.QueryContext(ctx, `
SELECT o.name, o.type FROM sys.objects AS o
WHERE  o.schema_id = SCHEMA_ID(@p1) AND o.parent_object_id = 0
ORDER  BY CASE WHEN o.type IN ('P','V','FN','IF','TF') THEN 0 ELSE 1 END`, schema)
	if err != nil {
		t.Errorf("cleanup: list %s: %v", schema, err)
		return
	}
	type obj struct{ name, typ string }
	var objs []obj
	for rows.Next() {
		var o obj
		if err := rows.Scan(&o.name, &o.typ); err == nil {
			objs = append(objs, o)
		}
	}
	rows.Close()
	for _, o := range objs {
		kind := "TABLE"
		switch strings.TrimSpace(o.typ) {
		case "P":
			kind = "PROCEDURE"
		case "V":
			kind = "VIEW"
		case "FN", "IF", "TF":
			kind = "FUNCTION"
		}
		if _, err := db.ExecContext(ctx, "DROP "+kind+" "+QuoteName(schema)+"."+QuoteName(o.name)); err != nil {
			t.Errorf("cleanup: drop %s %s.%s: %v", kind, schema, o.name, err)
		}
	}
	if _, err := db.ExecContext(ctx, "DROP SCHEMA "+QuoteName(schema)); err != nil {
		t.Errorf("cleanup: drop schema %s: %v", schema, err)
	}
}

// gsmoaRemoveQSQueries removes from HealthClinic's Query Store every query
// whose text contains marker (a fixture schema name), so automatic capture of
// the test's own statements leaves nothing behind.
func gsmoaRemoveQSQueries(t *testing.T, db *sql.DB, marker string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT q.query_id FROM sys.query_store_query AS q
JOIN sys.query_store_query_text AS qt ON qt.query_text_id = q.query_text_id
WHERE qt.query_sql_text LIKE N'%' + @p1 + N'%'`, marker)
	if err != nil {
		t.Errorf("cleanup: list Query Store queries for %s: %v", marker, err)
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		if _, err := db.ExecContext(ctx, "EXEC sys.sp_query_store_remove_query @p1", id); err != nil {
			t.Errorf("cleanup: remove Query Store query %d: %v", id, err)
		}
	}
}
