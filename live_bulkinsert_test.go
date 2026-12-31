//go:build livedb

// Live verification of BulkInsert's WithScript and statement-observer
// handling (T22): an observed load reports one INSERT BULK entry carrying the
// server's row count, and a scripted one refuses and copies nothing.
//
//	go test -tags livedb . -run TestLiveBulkInsert -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// Creates and drops its own database; touches nothing else.
package gosmo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLiveBulkInsertObservedAndScripted(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()

	const name = "gosmo_bulkinsert_live"
	d, drop := liveScratchDB(t, db, ctx, name)
	defer drop()
	if _, err := db.ExecContext(ctx, "CREATE TABLE "+QuoteName(name)+".dbo.t (a int, [b]]c] nvarchar(10))"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	count := func() int {
		var n int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+QuoteName(name)+".dbo.t").Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}
	bc := BulkCopy{Schema: "dbo", Table: "t", Columns: []string{"a", "b]c"}}
	rows := SliceRows([][]any{{1, "x"}, {2, "y"}, {3, nil}})

	sctx, c := WithScript(ctx)
	if _, err := d.BulkInsert(sctx, bc, rows); !errors.Is(err, ErrUnsupported) {
		t.Errorf("BulkInsert under WithScript = %v, want an ErrUnsupported error", err)
	}
	if n := count(); n != 0 || c.Len() != 0 {
		t.Errorf("a scripted bulk insert left %d rows and collected %v, want neither", n, c.Entries())
	}

	octx, got := observed(ctx)
	n, err := d.BulkInsert(octx, bc, rows)
	if err != nil {
		t.Fatalf("BulkInsert: %v", err)
	}
	if n != 3 || count() != 3 {
		t.Errorf("BulkInsert copied %d (table has %d), want 3", n, count())
	}
	want := "INSERT BULK [dbo].[t] ([a], [b]]c]) -- 3 rows"
	if len(*got) != 1 || (*got)[0].SQL != want || (*got)[0].Database != name {
		t.Errorf("observed %+v, want one entry %q in %s", *got, want, name)
	}
}

// TestLiveBulkInsertChecksValues: what go-mssqldb alone loaded wrong (review
// plan 2026-11-04 A2) is now converted or refused. A varchar's text arrives
// in its code page, not as UTF-8 bytes read as the database's; smalldatetime
// rounds as the server does; 300 for a tinyint, and a character the
// database's code page lacks, are refused naming the row and column, and
// leave the table as it was.
func TestLiveBulkInsertChecksValues(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()

	const name = "gosmo_bulkcheck_live"
	d, drop := liveScratchDB(t, db, ctx, name)
	defer drop()
	if _, err := db.ExecContext(ctx, "ALTER DATABASE "+QuoteName(name)+" COLLATE Latin1_General_CI_AS"); err != nil {
		t.Fatalf("collate database: %v", err)
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE "+QuoteName(name)+`.dbo.t (ti tinyint,
		vc varchar(10) COLLATE Latin1_General_CI_AS, vcc varchar(10) COLLATE Cyrillic_General_CI_AS,
		sdt smalldatetime, nc nchar(3))`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	bc := BulkCopy{Schema: "dbo", Table: "t", Columns: []string{"ti", "vc", "vcc", "sdt", "nc"}}
	when := time.Date(2024, 2, 29, 13, 45, 29, 999000000, time.UTC)
	if _, err := d.BulkInsert(ctx, bc, SliceRows([][]any{{uint8(7), "café", nil, when, "é"}})); err != nil {
		t.Fatalf("BulkInsert: %v", err)
	}
	var vc, sdt, nc string
	if err := db.QueryRowContext(ctx, "SELECT CONVERT(varchar(30), CAST(vc AS varbinary(30)), 1), "+
		"CONVERT(varchar(16), sdt, 120), nc + '|' FROM "+QuoteName(name)+".dbo.t").Scan(&vc, &sdt, &nc); err != nil {
		t.Fatal(err)
	}
	if vc != "0x636166E9" || sdt != "2024-02-29 13:46" || nc != "é  |" {
		t.Errorf("stored vc %s, sdt %s, nc %q; want 0x636166E9, 2024-02-29 13:46, \"é  |\"", vc, sdt, nc)
	}

	for _, c := range []struct {
		row  []any
		want string
	}{
		{[]any{300, nil, nil, nil, nil}, "row 2, column [ti]: 300 is out of range (0 to 255)"},
		{[]any{1, nil, "Ж", nil, nil}, "row 2, column [vcc]: 'Ж' (U+0416) is not in the database's code page 1252"},
	} {
		_, err := d.BulkInsert(ctx, bc, SliceRows([][]any{{1, "ok", nil, nil, nil}, c.row}))
		if _, ok := errors.AsType[*BulkValueError](err); !ok || !strings.HasSuffix(err.Error(), c.want) {
			t.Errorf("BulkInsert %v = %v, want a *BulkValueError ending %q", c.row, err, c.want)
		}
	}
	var n int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+QuoteName(name)+".dbo.t").Scan(&n); err != nil || n != 1 {
		t.Errorf("table has %d rows (%v) after the refused loads, want 1", n, err)
	}
}

// TestLiveBulkInsertSmalldatetimeKeepsWallClock: a zoned time.Time lands in
// smalldatetime (and datetime) as its own wall clock, rounded on it — not on
// the UTC day go-mssqldb's encodeDateTim4 would take (review plan
// 2026-11-26 B1): 23:30 −05:00 stays on 2026-01-01, and 01:59:45 EDT on the
// fall-back day rounds to 02:00, not back an hour to 01:00.
func TestLiveBulkInsertSmalldatetimeKeepsWallClock(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()

	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("no zone database: %v", err)
	}
	const name = "gosmo_bulksdt_live"
	d, drop := liveScratchDB(t, db, ctx, name)
	defer drop()
	if _, err := db.ExecContext(ctx, "CREATE TABLE "+QuoteName(name)+".dbo.t (id int, sdt smalldatetime, dt datetime)"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	cases := []struct {
		in   time.Time
		want string // smalldatetime, then datetime
	}{
		{time.Date(2026, 1, 1, 23, 30, 0, 0, time.FixedZone("", -5*3600)), "2026-01-01 23:30|2026-01-01 23:30:00.000"},
		{time.Date(2026, 1, 1, 0, 30, 0, 0, time.FixedZone("", 3600)), "2026-01-01 00:30|2026-01-01 00:30:00.000"},
		{time.Date(2026, 11, 1, 5, 59, 45, 0, time.UTC).In(ny), "2026-11-01 02:00|2026-11-01 01:59:45.000"}, // EDT
	}
	rows := make([][]any, len(cases))
	for i, c := range cases {
		rows[i] = []any{i, c.in, c.in}
	}
	bc := BulkCopy{Schema: "dbo", Table: "t", Columns: []string{"id", "sdt", "dt"}}
	if _, err := d.BulkInsert(ctx, bc, SliceRows(rows)); err != nil {
		t.Fatalf("BulkInsert: %v", err)
	}
	got, err := db.QueryContext(ctx, "SELECT CONVERT(varchar(16), sdt, 120) + '|' + CONVERT(varchar(23), dt, 121) FROM "+
		QuoteName(name)+".dbo.t ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	for i := 0; got.Next(); i++ {
		var s string
		if err := got.Scan(&s); err != nil {
			t.Fatal(err)
		}
		if s != cases[i].want {
			t.Errorf("%v stored %s, want %s", cases[i].in, s, cases[i].want)
		}
	}
	if err := got.Err(); err != nil {
		t.Fatal(err)
	}
}

// TestLiveBulkInsertRoundsFloatsAsInsert: a float bound for decimal or money
// is stored as an INSERT of the same float parameter stores it — an exact
// binary tie rounded away from zero, not to even as strconv rounds it
// (bug-fix plan 2026-11-13 B3), and a value just off a tie (1.005 is
// 1.00499… in binary) to nearest.
func TestLiveBulkInsertRoundsFloatsAsInsert(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()

	const name = "gosmo_bulkround_live"
	d, drop := liveScratchDB(t, db, ctx, name)
	defer drop()
	for _, tbl := range []string{"loaded", "ins"} {
		if _, err := db.ExecContext(ctx, "CREATE TABLE "+QuoteName(name)+".dbo."+tbl+
			" (id int, d2 decimal(5,2), d0 decimal(5,0), m money, sm smallmoney)"); err != nil {
			t.Fatalf("create table %s: %v", tbl, err)
		}
	}
	values := []float64{2.5, -2.5, 0.5, -0.5, 99.5, 0.125, -0.125, 0.375, 9.75, 1.005, 9.995,
		0.03125, -0.03125, 0.00005, -0.00015, 2.00005, 1.0e-10}
	rows := make([][]any, len(values))
	for i, v := range values {
		rows[i] = []any{i, v, v, v, v}
		if _, err := db.ExecContext(ctx, "INSERT "+QuoteName(name)+".dbo.ins VALUES (@p1, @p2, @p2, @p2, @p2)", i, v); err != nil {
			t.Fatalf("insert %v: %v", v, err)
		}
	}
	bc := BulkCopy{Schema: "dbo", Table: "loaded", Columns: []string{"id", "d2", "d0", "m", "sm"}}
	if _, err := d.BulkInsert(ctx, bc, SliceRows(rows)); err != nil {
		t.Fatalf("BulkInsert: %v", err)
	}
	// Money in style 2: the default shows two places and hides the ties at
	// the fourth.
	row := func(a string) string {
		return fmt.Sprintf("CONCAT(%[1]s.d2, ' ', %[1]s.d0, ' ', CONVERT(varchar(30), %[1]s.m, 2), ' ', CONVERT(varchar(30), %[1]s.sm, 2))", a)
	}
	q, err := db.QueryContext(ctx, "SELECT i.id, "+row("b")+", "+row("i")+" "+
		"FROM "+QuoteName(name)+".dbo.ins i JOIN "+QuoteName(name)+".dbo.loaded b ON b.id = i.id ORDER BY i.id")
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	n := 0
	for q.Next() {
		var id int
		var bulk, ins string
		if err := q.Scan(&id, &bulk, &ins); err != nil {
			t.Fatal(err)
		}
		n++
		if bulk != ins {
			t.Errorf("%v: bulk loaded %s, INSERT stored %s", values[id], bulk, ins)
		}
	}
	if err := q.Err(); err != nil {
		t.Fatal(err)
	}
	if n != len(values) {
		t.Errorf("compared %d rows, want %d", n, len(values))
	}
}

// TestLiveBulkLoader: a prepared loader takes rows from several goroutines, keeps
// identity values, and loads the pseudocolumns of a graph table, which the graph
// then follows.
func TestLiveBulkLoader(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()

	const name = "gosmo_bulkloader_live"
	d, drop := liveScratchDB(t, db, ctx, name)
	defer drop()
	if _, err := db.ExecContext(ctx, "CREATE TABLE "+QuoteName(name)+".dbo.t (id int IDENTITY PRIMARY KEY, v nvarchar(10) NULL DEFAULT 'x')"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	l, err := d.PrepareBulkInsert(ctx, BulkCopy{Schema: "dbo", Table: "t", Columns: []string{"id", "v"}, Options: BulkOptions{KeepNulls: true}})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			if n, err := l.Load(ctx, SliceRows([][]any{{10*i + 5, nil}, {10*i + 7, "b"}})); err != nil || n != 2 {
				t.Errorf("load %d: %d rows, %v", i, n, err)
			}
		})
	}
	wg.Wait()
	var n, sum, nulls int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*), SUM(id), COUNT(*) - COUNT(v) FROM "+QuoteName(name)+".dbo.t").Scan(&n, &sum, &nulls); err != nil {
		t.Fatal(err)
	}
	if n != 16 || sum != 656 || nulls != 8 {
		t.Errorf("%d rows, sum %d, %d NULLs; want 16, 656, 8", n, sum, nulls)
	}

	if d.before(SQLServer2017) {
		return // no graph tables
	}
	for _, q := range []string{"CREATE TABLE dbo.n (id int) AS NODE", "CREATE TABLE dbo.e (w int) AS EDGE"} {
		if _, err := d.exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	id := func(kind, table string, n int) string {
		return fmt.Sprintf(`{"type":"%s","schema":"dbo","table":"%s","id":%d}`, kind, table, n)
	}
	for _, c := range []struct {
		table   string
		columns []string
		row     []any
	}{
		{"n", []string{"$node_id", "id"}, []any{id("node", "n", 40), 1}},
		{"n", []string{"$node_id", "id"}, []any{id("node", "n", 41), 2}},
		{"e", []string{"$edge_id", "$from_id", "$to_id", "w"}, []any{id("edge", "e", 7), id("node", "n", 40), id("node", "n", 41), 9}},
	} {
		if _, err := d.BulkInsert(ctx, BulkCopy{Schema: "dbo", Table: c.table, Columns: c.columns}, SliceRows([][]any{c.row})); err != nil {
			t.Fatal(err)
		}
	}
	var got string
	if err := d.queryRowScan(ctx, "SELECT CONCAT(a.id, '-', e.w, '-', b.id, ' ', e.$edge_id) FROM dbo.n a, dbo.e e, dbo.n b WHERE MATCH(a-(e)->b)", nil, &got); err != nil {
		t.Fatal(err)
	}
	if want := "1-9-2 " + id("edge", "e", 7); got != want {
		t.Errorf("the graph has %q, want %q", got, want)
	}
}

// TestLiveBulkInsertOn: a load on the caller's session fills a temporary table of
// it, takes part in its transaction, and after an error leaves no session that
// could commit half of it. The text of a varchar in a temporary table is read in
// the code page of tempdb, which is not that of the session's database here.
func TestLiveBulkInsertOn(t *testing.T) {
	db, ctx, done := liveDB(t)
	t.Cleanup(done)
	const name = "gosmo_bulkon_live"
	d, drop := liveScratchDBCollated(t, db, ctx, name, "Cyrillic_General_CI_AS")
	t.Cleanup(drop)
	exec := func(ctx context.Context, conn *sql.Conn, q string) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	temp := BulkCopy{Table: "#t", Columns: []string{"id", "v", "n"}}
	err := d.InSession(ctx, func(ctx context.Context, conn *sql.Conn) error {
		exec(ctx, conn, "CREATE TABLE dbo.t (id int, v varchar(20))")
		exec(ctx, conn, "BEGIN TRAN; CREATE TABLE #t (id int, v varchar(20) COLLATE Latin1_General_CI_AS, n nvarchar(20))")
		n, err := BulkInsertOn(ctx, conn, temp, SliceRows([][]any{{1, "café", "漢"}, {2, "é", nil}}))
		if err != nil || n != 2 {
			t.Fatalf("BulkInsertOn = %d, %v", n, err)
		}
		if n, err = BulkInsertOn(ctx, conn, BulkCopy{Schema: "dbo", Table: "t", Columns: []string{"id"}}, SliceRows([][]any{{1}})); err != nil || n != 1 {
			t.Fatalf("BulkInsertOn = %d, %v", n, err)
		}
		var v, u string
		if err := conn.QueryRowContext(ctx, "SELECT CONVERT(varchar(20), CONVERT(varbinary(20), v), 1), n FROM #t WHERE id = 1").Scan(&v, &u); err != nil {
			t.Fatal(err)
		}
		if v != "0x636166E9" || u != "漢" {
			t.Errorf("stored %s and %q", v, u)
		}
		exec(ctx, conn, "ROLLBACK")
		var left int
		if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM dbo.t").Scan(&left); err != nil || left != 0 {
			t.Errorf("%d rows, %v after a rollback", left, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	err = d.InSession(ctx, func(ctx context.Context, conn *sql.Conn) error {
		exec(ctx, conn, "BEGIN TRAN; INSERT dbo.t (id) VALUES (1)")
		_, err := BulkInsertOn(ctx, conn, BulkCopy{Schema: "dbo", Table: "t", Columns: []string{"id"}}, SliceRows([][]any{{2}, {"x"}}))
		if _, err := conn.ExecContext(ctx, "COMMIT"); !errors.Is(err, sql.ErrConnDone) {
			t.Errorf("the session is still there after an error: %v", err)
		}
		return err
	})
	if ve, ok := errors.AsType[*BulkValueError](err); !ok || ve.Row != 2 {
		t.Errorf("a wrong value: %v", err)
	}
	var left int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+QuoteName(name)+".dbo.t").Scan(&left); err != nil || left != 0 {
		t.Errorf("%d rows, %v after a failed load", left, err)
	}
}
