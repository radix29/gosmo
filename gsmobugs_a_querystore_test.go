//go:build livedb && (gsmobugs || gsmobugs_a)

// GSMO-01 and GSMO-05: Query Store report regressions (SQL fixture and live)
// and their performance baselines. See gosmo-bugs.md.
//
// The SQL-fixture tests call the public QueryStore API over a pool that
// substitutes the six sys.query_store_* views it reads with tables of an
// isolated schema in HealthClinic (gsmoaNewFixture): Query Store's in-memory
// and persisted rows for one (plan, interval, execution type) key — the
// GSMO-01 condition — cannot be produced on demand, and a forced plan with no
// executions in a window beside another plan that ran (GSMO-05) needs
// intervals the test controls. The oracle is the fixture's known values.
//
// HealthClinic's Query Store options are never changed. The live GSMO-05 test
// and nothing else needs one-minute intervals, so it runs in a throwaway
// database it creates and drops.
package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"testing"
	"time"
)

var gsmoaQSViews = []string{
	"query_store_query",
	"query_store_query_text",
	"query_store_plan",
	"query_store_runtime_stats",
	"query_store_runtime_stats_interval",
	"query_store_wait_stats",
}

// The fixture window: interval 1 lies in it, interval 0 a day before it.
var (
	gsmoaQSFrom = time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	gsmoaQSTo   = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
)

// gsmoaQSFixture creates the Query Store fixture with its two intervals, and
// returns it with HealthClinic's QueryStore handle over the rewriting pool.
func gsmoaQSFixture(t *testing.T, ctx context.Context, db *sql.DB, prefix string) (*gsmoaFixture, QueryStore) {
	t.Helper()
	f := gsmoaNewFixture(t, ctx, db, prefix, gsmoaQSViews, nil)
	f.Exec(`INSERT INTO ` + f.Table("query_store_runtime_stats_interval") + ` (runtime_stats_interval_id, start_time, end_time) VALUES
 (0, '2025-12-31T10:00:00+00:00', '2025-12-31T11:00:00+00:00'),
 (1, '2026-01-01T10:00:00+00:00', '2026-01-01T11:00:00+00:00')`)
	return f, f.Srv.DatabaseRef(gsmoDatabase).QueryStore()
}

// gsmoaQSQuery adds one non-internal ad hoc query with its text.
func gsmoaQSQuery(f *gsmoaFixture, queryID int64, text string) {
	f.t.Helper()
	f.Exec(fmt.Sprintf(`INSERT INTO %s (query_id, query_text_id, object_id, is_internal_query) VALUES (%d, %d, 0, 0)`,
		f.Table("query_store_query"), queryID, queryID),
		fmt.Sprintf(`INSERT INTO %s (query_text_id, query_sql_text) VALUES (%d, N'%s')`,
			f.Table("query_store_query_text"), queryID, text))
}

func gsmoaQSPlan(f *gsmoaFixture, planID, queryID int64, forced bool) {
	f.t.Helper()
	isForced := 0
	if forced {
		isForced = 1
	}
	f.Exec(fmt.Sprintf(`INSERT INTO %s (plan_id, query_id, is_forced_plan) VALUES (%d, %d, %d)`,
		f.Table("query_store_plan"), planID, queryID, isForced))
}

// gsmoaQSRuntime adds one runtime-stats row (execution type 0, Regular).
func gsmoaQSRuntime(f *gsmoaFixture, id, planID, interval, count int64) {
	f.t.Helper()
	last := "2026-01-01T10:30:00+00:00"
	if interval == 0 {
		last = "2025-12-31T10:30:00+00:00"
	}
	f.Exec(fmt.Sprintf(`INSERT INTO %s (runtime_stats_id, plan_id, runtime_stats_interval_id, execution_type, execution_type_desc,
       count_executions, first_execution_time, last_execution_time,
       avg_duration, min_duration, max_duration, stdev_duration,
       avg_cpu_time, min_cpu_time, max_cpu_time, stdev_cpu_time)
VALUES (%d, %d, %d, 0, 'Regular', %d, '%s', '%s', 100, 100, 100, 0, 50, 50, 50, 0)`,
		f.Table("query_store_runtime_stats"), id, planID, interval, count, last, last))
}

// gsmoaQSWait adds one wait-stats row (execution type 0) of totalMS.
func gsmoaQSWait(f *gsmoaFixture, id, planID, interval int64, category string, totalMS int64) {
	f.t.Helper()
	catID := map[string]int{"CPU": 1, "Lock": 3}[category]
	f.Exec(fmt.Sprintf(`INSERT INTO %s (wait_stats_id, plan_id, runtime_stats_interval_id, wait_category, wait_category_desc,
       execution_type, execution_type_desc, total_query_wait_time_ms, avg_query_wait_time_ms,
       last_query_wait_time_ms, min_query_wait_time_ms, max_query_wait_time_ms, stdev_query_wait_time_ms)
VALUES (%d, %d, %d, %d, N'%s', 0, 'Regular', %d, %d, %d, %d, %d, 0)`,
		f.Table("query_store_wait_stats"), id, planID, interval, catID, category, totalMS, totalMS, totalMS, totalMS, totalMS))
}

func gsmoaNear(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

// TestGSMO01_WaitReportsPreaggregateDuplicateRows: Query Store can hold more
// than one row per (plan, interval, execution type) on either side of the
// wait reports' runtime-stats JOIN (the in-memory and the persisted row of
// the interval in progress). Each side must be reduced to the join grain
// before the JOIN, or each row of one side is counted once per row of the
// other.
//
// Fixture (all in interval 1, execution type 0):
//
//	q101 plan 1001: runtime 2 + 3 execs; Lock waits 30 + 20 ms  (duplicates on both sides)
//	q102 plan 1002: runtime 4 execs;     Lock 8 ms, CPU 12 ms   (two categories, no duplicates)
//	q103 plan 1003: runtime 1 + 1 execs; Lock 6 ms              (duplicate runtime only)
//	q104 plan 1004: runtime 7 execs;     Lock 4 + 3 ms          (duplicate waits only)
//
// Oracle: the fixture's sums.
func TestGSMO01_WaitReportsPreaggregateDuplicateRows(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 2*time.Minute)
	t.Cleanup(done) // registered first, so it runs after every fixture cleanup
	f, qs := gsmoaQSFixture(t, ctx, db, "g01")
	for _, q := range []struct {
		id   int64
		runs []int64
		lock []int64
		cpu  int64
	}{
		{101, []int64{2, 3}, []int64{30, 20}, 0},
		{102, []int64{4}, []int64{8}, 12},
		{103, []int64{1, 1}, []int64{6}, 0},
		{104, []int64{7}, []int64{4, 3}, 0},
	} {
		plan := q.id + 900
		gsmoaQSQuery(f, q.id, fmt.Sprintf("gsmo_g01 q%d", q.id))
		gsmoaQSPlan(f, plan, q.id, false)
		for i, n := range q.runs {
			gsmoaQSRuntime(f, plan*10+int64(i), plan, 1, n)
		}
		for i, ms := range q.lock {
			gsmoaQSWait(f, plan*10+int64(i), plan, 1, "Lock", ms)
		}
		if q.cpu > 0 {
			gsmoaQSWait(f, plan*10+9, plan, 1, "CPU", q.cpu)
		}
	}

	type cell struct {
		exec  int64
		total float64
	}
	opts := func(st QSStatistic) QueryStoreReportOptions {
		return QueryStoreReportOptions{From: gsmoaQSFrom, To: gsmoaQSTo, Statistic: st}
	}

	t.Run("WaitCategories", func(t *testing.T) {
		want := map[QSWaitCategory]cell{"Lock": {5 + 4 + 2 + 7, 50 + 8 + 6 + 7}, "CPU": {4, 12}}
		for _, st := range []QSStatistic{QSStatTotal, QSStatAvg} {
			got, err := qs.WaitCategories(ctx, opts(st))
			if err != nil {
				t.Fatalf("WaitCategories(%s): %v", st, err)
			}
			if len(got) != len(want) {
				t.Errorf("GSMO-01 WaitCategories(%s): %d categories, want %d", st, len(got), len(want))
			}
			for _, g := range got {
				w, ok := want[g.Category]
				if !ok {
					t.Errorf("GSMO-01 WaitCategories(%s): unexpected category %q", st, g.Category)
					continue
				}
				wantVal := w.total
				if st == QSStatAvg {
					wantVal = w.total / float64(w.exec)
				}
				if g.ExecCount != w.exec || !gsmoaNear(g.Value, wantVal) {
					t.Errorf("GSMO-01 WaitCategories(%s) %s: got ExecCount=%d Value=%g, want ExecCount=%d Value=%g (wait JOIN fan-out)",
						st, g.Category, g.ExecCount, g.Value, w.exec, wantVal)
				}
			}
		}
	})

	check := func(t *testing.T, label string, got []*QSQueryStat, err error, want map[int64]cell, st QSStatistic) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		seen := map[int64]bool{}
		for _, g := range got {
			w, ok := want[g.QueryID]
			if !ok {
				t.Errorf("GSMO-01 %s: unexpected query %d", label, g.QueryID)
				continue
			}
			seen[g.QueryID] = true
			wantVal := w.total
			if st == QSStatAvg {
				wantVal = w.total / float64(w.exec)
			}
			if g.ExecCount != w.exec || !gsmoaNear(g.Value, wantVal) {
				t.Errorf("GSMO-01 %s q%d: got ExecCount=%d Value=%g, want ExecCount=%d Value=%g (wait JOIN fan-out)",
					label, g.QueryID, g.ExecCount, g.Value, w.exec, wantVal)
			}
		}
		for id := range want {
			if !seen[id] {
				t.Errorf("GSMO-01 %s: query %d missing", label, id)
			}
		}
	}

	t.Run("WaitingQueriesLock", func(t *testing.T) {
		want := map[int64]cell{101: {5, 50}, 102: {4, 8}, 103: {2, 6}, 104: {7, 7}}
		for _, st := range []QSStatistic{QSStatTotal, QSStatAvg} {
			got, err := qs.WaitingQueries(ctx, QSWaitLock, opts(st))
			check(t, fmt.Sprintf("WaitingQueries(Lock, %s)", st), got, err, want, st)
		}
	})

	t.Run("WaitingQueriesAll", func(t *testing.T) {
		want := map[int64]cell{101: {5, 50}, 102: {4, 20}, 103: {2, 6}, 104: {7, 7}}
		for _, st := range []QSStatistic{QSStatTotal, QSStatAvg} {
			got, err := qs.WaitingQueries(ctx, QSWaitAllCategories, opts(st))
			check(t, fmt.Sprintf("WaitingQueries(All, %s)", st), got, err, want, st)
		}
	})
}

// TestGSMO05_ForcedPlanQueriesReportsForcedPlanInactiveInWindow: a query's
// forced status comes from the plan catalog, not from the plans that ran in
// the window. Fixture:
//
//	q201: plan 7 forced, ran 3 times a day before the window;
//	      plan 8 not forced, ran 5 times in the window      -> ForcedPlanID 7, ExecCount 5
//	q202: plan 9 not forced, ran 4 times in the window      -> not reported (control)
//	q203: plan 10 forced, ran 2 times in the window         -> ForcedPlanID 10, ExecCount 2 (control)
//
// Oracle: the fixture's sys.query_store_plan.is_forced_plan and counts.
func TestGSMO05_ForcedPlanQueriesReportsForcedPlanInactiveInWindow(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 2*time.Minute)
	t.Cleanup(done) // registered first, so it runs after every fixture cleanup
	f, qs := gsmoaQSFixture(t, ctx, db, "g05")
	gsmoaQSQuery(f, 201, "gsmo_g05 forced plan idle")
	gsmoaQSPlan(f, 7, 201, true)
	gsmoaQSPlan(f, 8, 201, false)
	gsmoaQSRuntime(f, 70, 7, 0, 3)
	gsmoaQSRuntime(f, 80, 8, 1, 5)
	gsmoaQSQuery(f, 202, "gsmo_g05 never forced")
	gsmoaQSPlan(f, 9, 202, false)
	gsmoaQSRuntime(f, 90, 9, 1, 4)
	gsmoaQSQuery(f, 203, "gsmo_g05 forced and active")
	gsmoaQSPlan(f, 10, 203, true)
	gsmoaQSRuntime(f, 100, 10, 1, 2)

	got, err := qs.ForcedPlanQueries(ctx, QueryStoreReportOptions{From: gsmoaQSFrom, To: gsmoaQSTo})
	if err != nil {
		t.Fatalf("ForcedPlanQueries: %v", err)
	}
	type row struct{ forced, exec int64 }
	want := map[int64]row{201: {7, 5}, 203: {10, 2}}
	gotm := map[int64]row{}
	for _, g := range got {
		gotm[g.QueryID] = row{g.ForcedPlanID, g.ExecCount}
	}
	if _, ok := gotm[202]; ok {
		t.Errorf("GSMO-05 ForcedPlanQueries: query 202 has no forced plan but is reported")
	}
	for id, w := range want {
		g, ok := gotm[id]
		if !ok {
			t.Errorf("GSMO-05 ForcedPlanQueries: query %d missing; got rows %v, want ForcedPlanID=%d ExecCount=%d",
				id, gotm, w.forced, w.exec)
			continue
		}
		if g != w {
			t.Errorf("GSMO-05 ForcedPlanQueries q%d: got ForcedPlanID=%d ExecCount=%d, want ForcedPlanID=%d ExecCount=%d",
				id, g.forced, g.exec, w.forced, w.exec)
		}
	}
}

// TestGSMO05_LiveForcedPlanWhoseForcingFailedIsReported reproduces GSMO-05
// on a real Query Store, in a throwaway database with one-minute intervals:
// plan B (an index seek) is forced and runs; after the interval ends the
// index is dropped, so forcing fails (NO_INDEX) and the query runs five times
// on another plan. Over a window that starts after B's last interval, the
// query still has a forced plan (oracle: sys.query_store_plan.is_forced_plan
// = 1 for B) and ran five times; ForcedPlanQueries must report it.
func TestGSMO05_LiveForcedPlanWhoseForcingFailedIsReported(t *testing.T) {
	skipSlowInShort(t)
	db, ctx, done := gsmoLiveDB(t, 5*time.Minute)
	t.Cleanup(done) // registered first, so it runs after every fixture cleanup
	name := gsmoName("a_g05db")
	d, drop := liveScratchDB(t, db, ctx, name)
	t.Cleanup(drop)
	liveExecIn(t, d, ctx,
		"ALTER DATABASE "+QuoteName(name)+" SET QUERY_STORE = ON (OPERATION_MODE = READ_WRITE, QUERY_CAPTURE_MODE = ALL, "+
			"INTERVAL_LENGTH_MINUTES = 1, DATA_FLUSH_INTERVAL_SECONDS = 60)",
		`CREATE TABLE dbo.t (id int IDENTITY PRIMARY KEY, val int NOT NULL, pad char(200) NOT NULL DEFAULT 'x')`,
		`INSERT INTO dbo.t (val) SELECT TOP (20000) ABS(CHECKSUM(NEWID())) % 1000 FROM sys.all_columns a CROSS JOIN sys.all_columns b`,
		`CREATE INDEX ix_val ON dbo.t (val)`,
		`CREATE PROCEDURE dbo.p @v int AS SELECT COUNT(*) FROM dbo.t WHERE val = @v`)
	for i := range 3 {
		liveExecIn(t, d, ctx, fmt.Sprintf("EXEC dbo.p %d", i))
	}
	qs := d.QueryStore()
	if err := qs.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	var queryID, planB int64
	rows, err := d.query(ctx, `SELECT TOP (1) q.query_id, p.plan_id FROM sys.query_store_query q
JOIN sys.query_store_plan p ON p.query_id = q.query_id
WHERE q.object_id = OBJECT_ID('dbo.p') ORDER BY p.plan_id`)
	if err != nil {
		t.Fatalf("find plan: %v", err)
	}
	if rows.Next() {
		rows.Scan(&queryID, &planB)
	}
	rows.Close()
	if planB == 0 {
		t.Fatal("procedure's plan not in Query Store")
	}
	if err := qs.ForcePlan(ctx, queryID, planB); err != nil {
		t.Fatalf("ForcePlan: %v", err)
	}
	t.Cleanup(func() { qs.UnforcePlan(context.Background(), queryID, planB) })
	liveExecIn(t, d, ctx, "EXEC dbo.p 1")
	if err := qs.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}

	// Wait for the next minute boundary: B's last interval ends there.
	var nowUTC time.Time
	if err := db.QueryRowContext(ctx, "SELECT SYSUTCDATETIME()").Scan(&nowUTC); err != nil {
		t.Fatal(err)
	}
	from := nowUTC.Truncate(time.Minute).Add(time.Minute)
	time.Sleep(from.Sub(nowUTC) + 2*time.Second)

	liveExecIn(t, d, ctx, "DROP INDEX ix_val ON dbo.t", "EXEC sp_recompile 'dbo.p'")
	for i := range 5 {
		liveExecIn(t, d, ctx, fmt.Sprintf("EXEC dbo.p %d", i))
	}
	if err := qs.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}

	// Oracle, straight from the catalog.
	var forced int
	var failure sql.NullString
	var otherExec, bExec sql.NullInt64
	q := `SELECT CAST(p.is_forced_plan AS int), p.last_force_failure_reason_desc,
       (SELECT SUM(rs.count_executions) FROM sys.query_store_runtime_stats rs
        JOIN sys.query_store_runtime_stats_interval i ON i.runtime_stats_interval_id = rs.runtime_stats_interval_id
        JOIN sys.query_store_plan p2 ON p2.plan_id = rs.plan_id
        WHERE p2.query_id = @p1 AND rs.plan_id <> @p2 AND i.end_time > @p3),
       (SELECT SUM(rs.count_executions) FROM sys.query_store_runtime_stats rs
        JOIN sys.query_store_runtime_stats_interval i ON i.runtime_stats_interval_id = rs.runtime_stats_interval_id
        WHERE rs.plan_id = @p2 AND i.end_time > @p3)
FROM sys.query_store_plan p WHERE p.plan_id = @p2`
	err = d.queryRow(ctx, func(r *sql.Row) error { return r.Scan(&forced, &failure, &otherExec, &bExec) }, q, queryID, planB, from)
	if err != nil {
		t.Fatalf("oracle: %v", err)
	}
	t.Logf("oracle: plan %d forced=%d failure=%q other plans' execs in window=%d forced plan's execs in window=%d",
		planB, forced, failure.String, otherExec.Int64, bExec.Int64)
	if forced != 1 || otherExec.Int64 != 5 || bExec.Int64 != 0 {
		t.Skipf("scenario not produced (forced=%d other=%d forced-plan=%d); not a GSMO-05 verdict", forced, otherExec.Int64, bExec.Int64)
	}

	got, err := qs.ForcedPlanQueries(ctx, QueryStoreReportOptions{From: from, To: time.Now().UTC().Add(time.Hour)})
	if err != nil {
		t.Fatalf("ForcedPlanQueries: %v", err)
	}
	for _, g := range got {
		if g.QueryID == queryID {
			if g.ForcedPlanID != planB || g.ExecCount != 5 {
				t.Errorf("GSMO-05 live: got ForcedPlanID=%d ExecCount=%d, want ForcedPlanID=%d ExecCount=5", g.ForcedPlanID, g.ExecCount, planB)
			}
			return
		}
	}
	t.Errorf("GSMO-05 live: query %d with forced plan %d (forcing failed: %s) missing from ForcedPlanQueries (%d rows); want ForcedPlanID=%d ExecCount=5",
		queryID, planB, failure.String, len(got), planB)
}

// gsmoaQSWorkload adds n distinct queries to HealthClinic's Query Store, each
// run often enough for QUERY_CAPTURE_MODE = AUTO to capture it, over a table
// in an isolated schema. Every query text carries the schema name, which is
// how cleanup finds them for sp_query_store_remove_query. It returns the
// captured (query_id, plan_id) pairs.
func gsmoaQSWorkload(t *testing.T, ctx context.Context, db *sql.DB, n int) (schema string, pairs [][2]int64) {
	t.Helper()
	schema = gsmoName("a_qsperf")
	gsmoExec(t, ctx, db, "CREATE SCHEMA "+QuoteName(schema))
	t.Cleanup(func() {
		c := context.Background()
		// Unforce and remove every query this workload put in Query Store.
		rows, err := db.QueryContext(c, `SELECT q.query_id, p.plan_id, CAST(p.is_forced_plan AS int)
FROM sys.query_store_query q JOIN sys.query_store_query_text qt ON qt.query_text_id = q.query_text_id
LEFT JOIN sys.query_store_plan p ON p.query_id = q.query_id
WHERE qt.query_sql_text LIKE '%' + @p1 + '%'`, schema)
		if err != nil {
			t.Errorf("cleanup: list workload queries: %v", err)
		} else {
			type qp struct{ q, p, f int64 }
			var all []qp
			for rows.Next() {
				var x qp
				var p, f sql.NullInt64
				rows.Scan(&x.q, &p, &f)
				x.p, x.f = p.Int64, f.Int64
				all = append(all, x)
			}
			rows.Close()
			removed := map[int64]bool{}
			for _, x := range all {
				if x.f == 1 {
					db.ExecContext(c, "EXEC sys.sp_query_store_unforce_plan @query_id = @p1, @plan_id = @p2", x.q, x.p)
				}
			}
			for _, x := range all {
				if !removed[x.q] {
					removed[x.q] = true
					if _, err := db.ExecContext(c, "EXEC sys.sp_query_store_remove_query @p1", x.q); err != nil {
						t.Errorf("cleanup: remove query %d: %v", x.q, err)
					}
				}
			}
			var left int64
			db.QueryRowContext(c, `SELECT COUNT_BIG(*) FROM sys.query_store_query_text WHERE query_sql_text LIKE '%' + @p1 + '%'`, schema).Scan(&left)
			t.Logf("cleanup: removed %d workload queries from Query Store, %d texts left", len(removed), left)
		}
		gsmoaDropSchema(t, db, schema)
	})
	gsmoExec(t, ctx, db,
		"CREATE TABLE "+QuoteName(schema)+".t (id int NOT NULL PRIMARY KEY, val int NOT NULL)",
		"INSERT INTO "+QuoteName(schema)+".t (id, val) SELECT TOP (2000) ROW_NUMBER() OVER (ORDER BY (SELECT 1)), ABS(CHECKSUM(NEWID())) % 100 FROM sys.all_columns")
	// The column alias makes each text distinct even after parameterization.
	batch := fmt.Sprintf(`
DECLARE @i int = 0, @j int, @s nvarchar(400);
WHILE @i < %d
BEGIN
    SET @s = N'SELECT COUNT(*) AS c' + CAST(@i AS nvarchar(10)) + N' FROM %s.t WHERE val = @v';
    SET @j = 0;
    WHILE @j < 32
    BEGIN
        EXEC sys.sp_executesql @s, N'@v int', @v = @j;
        SET @j += 1;
    END
    SET @i += 1;
END`, n, QuoteName(schema))
	gsmoExec(t, ctx, db, batch, "EXEC sys.sp_query_store_flush_db")
	rows, err := db.QueryContext(ctx, `SELECT q.query_id, MIN(p.plan_id)
FROM sys.query_store_query q JOIN sys.query_store_query_text qt ON qt.query_text_id = q.query_text_id
JOIN sys.query_store_plan p ON p.query_id = q.query_id
WHERE qt.query_sql_text LIKE '%' + @p1 + '%' GROUP BY q.query_id`, schema)
	if err != nil {
		t.Fatalf("workload queries: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var p [2]int64
		rows.Scan(&p[0], &p[1])
		pairs = append(pairs, p)
	}
	t.Logf("workload: %d distinct queries captured in Query Store (asked %d)", len(pairs), n)
	return schema, pairs
}

// gsmoaQSVolume logs HealthClinic's Query Store size, the fixture volume.
func gsmoaQSVolume(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	t.Logf("volume: queries=%d plans=%d runtime_stats=%d wait_stats=%d forced=%d",
		gsmoCount(t, ctx, db, "SELECT COUNT_BIG(*) FROM sys.query_store_query"),
		gsmoCount(t, ctx, db, "SELECT COUNT_BIG(*) FROM sys.query_store_plan"),
		gsmoCount(t, ctx, db, "SELECT COUNT_BIG(*) FROM sys.query_store_runtime_stats"),
		gsmoCount(t, ctx, db, "SELECT COUNT_BIG(*) FROM sys.query_store_wait_stats"),
		gsmoCount(t, ctx, db, "SELECT COUNT_BIG(*) FROM sys.query_store_plan WHERE is_forced_plan = 1"))
}

// TestPerfGSMO01_WaitCategories measures the two wait reports GSMO-01's fix
// reshapes, over a 7-day window of HealthClinic's Query Store plus 500
// synthetic queries.
func TestPerfGSMO01_WaitCategories(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 10*time.Minute)
	t.Cleanup(done) // registered first, so it runs after every fixture cleanup
	gsmoaQSWorkload(t, ctx, db, 500)
	gsmoaQSVolume(t, ctx, db)
	srv, err := NewServer(ctx, db)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	qs := srv.DatabaseRef(gsmoDatabase).QueryStore()
	now := time.Now()
	opts := QueryStoreReportOptions{From: now.Add(-7 * 24 * time.Hour), To: now.Add(time.Hour)}
	gsmoMeasure(t, "GSMO-01", "WaitCategories", func() error { _, err := qs.WaitCategories(ctx, opts); return err })
	gsmoMeasure(t, "GSMO-01", "WaitingQueries(All)", func() error {
		_, err := qs.WaitingQueries(ctx, QSWaitAllCategories, opts)
		return err
	})
	gsmoMeasure(t, "GSMO-01", "WaitingQueries(Lock)", func() error {
		_, err := qs.WaitingQueries(ctx, QSWaitLock, opts)
		return err
	})
	gsmoMeasure(t, "GSMO-01", "WaitingQueries(CPU)", func() error {
		_, err := qs.WaitingQueries(ctx, QSWaitCPU, opts)
		return err
	})
}

// TestPerfGSMO05_ForcedPlanQueries measures ForcedPlanQueries over a 7-day
// window of HealthClinic's Query Store plus 500 synthetic queries, 50 of them
// with a forced plan (unforced and removed in cleanup).
func TestPerfGSMO05_ForcedPlanQueries(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 10*time.Minute)
	t.Cleanup(done) // registered first, so it runs after every fixture cleanup
	_, pairs := gsmoaQSWorkload(t, ctx, db, 500)
	srv, err := NewServer(ctx, db)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	qs := srv.DatabaseRef(gsmoDatabase).QueryStore()
	forced := 0
	for _, p := range pairs {
		if forced == 50 {
			break
		}
		if err := qs.ForcePlan(ctx, p[0], p[1]); err != nil {
			t.Fatalf("ForcePlan %d/%d: %v", p[0], p[1], err)
		}
		forced++
	}
	gsmoaQSVolume(t, ctx, db)
	now := time.Now()
	opts := QueryStoreReportOptions{From: now.Add(-7 * 24 * time.Hour), To: now.Add(time.Hour)}
	var n int
	gsmoMeasure(t, "GSMO-05", "ForcedPlanQueries", func() error {
		got, err := qs.ForcedPlanQueries(ctx, opts)
		n = len(got)
		return err
	})
	t.Logf("ForcedPlanQueries returned %d rows (Top %d), %d plans forced by the test", n, QSDefaultTop, forced)
}
