package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// ============================================================
// Query Store reports (SSMS's seven Query Store views, and the
// plan forcing behind Force/Unforce Plan)
// ============================================================
//
// Everything here reads the sys.query_store_* catalog views, which are
// database-scoped: each call goes through Database.query, which pins a
// connection and USEs d before running. A database with Query Store turned
// off is not an error — the views exist and are empty, so every report
// returns no rows.

// QSQueryStat is one query's line in a Query Store report.
//
// Which fields carry a value depends on the report: BaselineValue and
// BaselineExecCount are populated only by QueryStore.RegressedQueries,
// and Variation only by QueryStore.HighVariationQueries. Both are zero
// elsewhere.
type QSQueryStat struct {
	QueryID    int64
	QueryText  string
	ObjectName string // schema-qualified module the query is in, empty if ad hoc

	ExecCount int64
	PlanCount int
	// ForcedPlanID is the plan forced for this query, or 0 if none is.
	ForcedPlanID      int64
	LastExecutionTime time.Time

	// Value is the metric under the report's statistic, in the metric's unit.
	Value float64

	// BaselineValue is Value over the report's baseline window, and Regression
	// the amount Value has grown since — the ranking of the Regressed Queries
	// report.
	BaselineValue     float64
	BaselineExecCount int64
	Regression        float64

	// Variation is the metric's coefficient of variation, stdev/avg — the
	// ranking of the High Variation report. Dimensionless, so it compares
	// across queries of very different absolute cost.
	Variation float64
}

// QSIntervalStat is one runtime-stats interval's line in the Overall Resource
// Consumption report.
type QSIntervalStat struct {
	StartTime, EndTime time.Time
	ExecCount          int64
	Value              float64
}

// QSPlanIntervalStat is one plan's value in one interval — the per-plan time
// series behind the Tracked Queries report.
type QSPlanIntervalStat struct {
	PlanID             int64
	StartTime, EndTime time.Time
	ExecCount          int64
	Value              float64
}

// QSWaitCategory is a sys.query_store_wait_stats wait_category_desc value:
// the group Query Store files a wait type under. The constants are the
// categories the view's documentation lists, spelled as the server reports
// them; a category a later release adds arrives as a value with no constant
// here and is passed through as is, never refused.
type QSWaitCategory string

const (
	// QSWaitAllCategories, given to QueryStore.WaitingQueries, covers every
	// category at once. No row reports it.
	QSWaitAllCategories QSWaitCategory = ""

	QSWaitUnknown         QSWaitCategory = "Unknown"
	QSWaitCPU             QSWaitCategory = "CPU"
	QSWaitWorkerThread    QSWaitCategory = "Worker Thread"
	QSWaitLock            QSWaitCategory = "Lock"
	QSWaitLatch           QSWaitCategory = "Latch"
	QSWaitBufferLatch     QSWaitCategory = "Buffer Latch"
	QSWaitBufferIO        QSWaitCategory = "Buffer IO"
	QSWaitCompilation     QSWaitCategory = "Compilation"
	QSWaitSQLCLR          QSWaitCategory = "SQL CLR"
	QSWaitMirroring       QSWaitCategory = "Mirroring"
	QSWaitTransaction     QSWaitCategory = "Transaction"
	QSWaitIdle            QSWaitCategory = "Idle"
	QSWaitPreemptive      QSWaitCategory = "Preemptive"
	QSWaitServiceBroker   QSWaitCategory = "Service Broker"
	QSWaitTranLogIO       QSWaitCategory = "Tran Log IO"
	QSWaitNetworkIO       QSWaitCategory = "Network IO"
	QSWaitParallelism     QSWaitCategory = "Parallelism"
	QSWaitMemory          QSWaitCategory = "Memory"
	QSWaitUserWait        QSWaitCategory = "User Wait"
	QSWaitTracing         QSWaitCategory = "Tracing"
	QSWaitFullTextSearch  QSWaitCategory = "Full Text Search"
	QSWaitOtherDiskIO     QSWaitCategory = "Other Disk IO"
	QSWaitReplication     QSWaitCategory = "Replication"
	QSWaitLogRateGovernor QSWaitCategory = "Log Rate Governor"
)

// QSWaitStat is one wait category's line in the Query Wait Statistics report.
type QSWaitStat struct {
	Category  QSWaitCategory
	ExecCount int64
	Value     float64 // milliseconds
}

// QSPlan is one plan of one query, with the plan XML SSMS renders below its
// Query Store views.
type QSPlan struct {
	PlanID  int64
	QueryID int64

	IsForced               bool
	ForcingType            string
	ForceFailureCount      int64
	LastForceFailureReason string

	CompatibilityLevel int
	IsTrivialPlan      bool
	IsParallelPlan     bool

	LastCompileStartTime time.Time
	LastExecutionTime    time.Time

	QueryPlanXML string

	// ExecCount and Value cover the report's window, so the caller can rank a
	// query's plans the same way its queries were ranked.
	ExecCount int64
	Value     float64
}

// scanQueryStats reads the column list every per-query report selects.
func scanQueryStats(rows *dbRows) ([]*QSQueryStat, error) {
	return collectRows(rows, func(scan func(...any) error) (*QSQueryStat, error) {
		st := &QSQueryStat{}
		var value, baseline, regression, variation sql.NullFloat64
		var last sql.NullTime
		var forced sql.NullInt64
		if err := scan(&st.QueryID, &st.QueryText, &st.ObjectName, &st.ExecCount,
			&st.PlanCount, &forced, &last, &value, &baseline, &st.BaselineExecCount,
			&regression, &variation); err != nil {
			return nil, err
		}
		st.ForcedPlanID = forced.Int64
		st.LastExecutionTime = last.Time
		st.Value = value.Float64
		st.BaselineValue = baseline.Float64
		st.Regression = regression.Float64
		st.Variation = variation.Float64
		return st, nil
	})
}

// qsQueryColumns is the per-query report column list, in scanQueryStats's
// order. Only value and variation vary between reports, and forced_plan_id
// in QueryStore.ForcedPlanQueries, which passes its own (qsQueryColumnsForced).
// The baseline and regression columns are zero here because the one report
// that fills them — Regressed Queries — reads two windows and builds its own
// column list.
func qsQueryColumns(value, variation string) string {
	return qsQueryColumnsForced("MAX(CASE WHEN p.is_forced_plan = 1 THEN p.plan_id END)", value, variation)
}

// qsQueryColumnsForced is qsQueryColumns with forced as the forced_plan_id
// expression.
func qsQueryColumnsForced(forced, value, variation string) string {
	return fmt.Sprintf(`q.query_id,
       qt.query_sql_text,
       %s AS object_name,
       SUM(rs.count_executions)                                   AS exec_count,
       COUNT(DISTINCT p.plan_id)                                  AS plan_count,
       %s AS forced_plan_id,
       MAX(rs.last_execution_time)                                AS last_execution_time,
       %s AS value,
       CAST(0 AS float) AS baseline_value,
       0                AS baseline_exec_count,
       CAST(0 AS float) AS regression,
       %s AS variation`, qsObjectName, forced, value, variation)
}

// TopResourceQueries ranks the database's queries by one metric —
// SSMS's Top Resource Consuming Queries view.
func (qs QueryStore) TopResourceQueries(ctx context.Context, opts QueryStoreReportOptions) ([]*QSQueryStat, error) {
	d := qs.db
	sp, err := opts.resolve()
	if err != nil {
		return nil, err
	}
	var a qsArgs
	top := a.add(sp.opts.Top)
	q := "SELECT TOP (" + top + ") " + qsQueryColumns(sp.value(), "CAST(0 AS float)") +
		qsRuntimeFrom + "\n" + sp.window(&a, sp.opts.From, sp.opts.To) + sp.queryFilter(&a) + "\n" + qsQueryGroupBy + sp.having(&a) +
		"\nORDER BY value DESC"

	rows, err := d.query(ctx, q, a.args...)
	if err != nil {
		return nil, fmt.Errorf("gosmo: top resource queries in %q: %w", d.Name, err)
	}
	defer rows.Close()
	stats, err := scanQueryStats(rows)
	if err != nil {
		return nil, fmt.Errorf("gosmo: top resource queries in %q: %w", d.Name, err)
	}
	return stats, nil
}

// qsForcedPlanJoin restricts a qsRuntimeFrom report to the queries with a
// forced plan, read from the plan catalog rather than from the plans that ran
// in the window, and names that plan as fp.plan_id.
const qsForcedPlanJoin = `
JOIN   (SELECT query_id, MAX(plan_id) AS plan_id
        FROM   sys.query_store_plan
        WHERE  is_forced_plan = 1
        GROUP BY query_id)                    AS fp  ON fp.query_id = q.query_id`

// ForcedPlanQueries lists the queries that have a forced plan —
// SSMS's Queries With Forced Plans view.
//
// Which queries have a forced plan, and which plan it is, is read from the
// plan catalog, independently of the window: a forced plan that did not run
// in it — forcing failed, say, and another plan ran instead — still marks
// its query, and ForcedPlanID still names it. The metrics are those of every
// plan of the query that ran in the window; the forced-plan predicate is a
// join on the query rather than a WHERE on the plan, because filtering the
// other plans out at the row level would report the forced plan's cost as
// the query's total. A query none of whose plans ran in the window is not
// reported, as in every other per-query report.
func (qs QueryStore) ForcedPlanQueries(ctx context.Context, opts QueryStoreReportOptions) ([]*QSQueryStat, error) {
	d := qs.db
	sp, err := opts.resolve()
	if err != nil {
		return nil, err
	}
	var a qsArgs
	top := a.add(sp.opts.Top)
	q := "SELECT TOP (" + top + ") " + qsQueryColumnsForced("MAX(fp.plan_id)", sp.value(), "CAST(0 AS float)") +
		qsRuntimeFrom + qsForcedPlanJoin + "\n" + sp.window(&a, sp.opts.From, sp.opts.To) + sp.queryFilter(&a) + "\n" + qsQueryGroupBy + sp.having(&a) +
		"\nORDER BY value DESC"

	rows, err := d.query(ctx, q, a.args...)
	if err != nil {
		return nil, fmt.Errorf("gosmo: queries with forced plans in %q: %w", d.Name, err)
	}
	defer rows.Close()
	stats, err := scanQueryStats(rows)
	if err != nil {
		return nil, fmt.Errorf("gosmo: queries with forced plans in %q: %w", d.Name, err)
	}
	return stats, nil
}

// HighVariationQueries ranks queries by how unstable one metric is
// — SSMS's Queries With High Variation view.
//
// Ranking is by coefficient of variation (stdev/avg), not by stdev: the most
// expensive query in the database otherwise tops a variation report merely for
// being expensive. Value still carries the statistic the caller asked for, so
// the report can show the cost beside the instability.
func (qs QueryStore) HighVariationQueries(ctx context.Context, opts QueryStoreReportOptions) ([]*QSQueryStat, error) {
	d := qs.db
	sp, err := opts.resolve()
	if err != nil {
		return nil, err
	}
	stdev, _ := qsStatistic(QSStatStdDev)
	avg, _ := qsStatistic(QSStatAvg)
	variation := fmt.Sprintf("(%s) / NULLIF(%s, 0)",
		stdev.runtime("rs", sp.metric.column), avg.runtime("rs", sp.metric.column))

	var a qsArgs
	top := a.add(sp.opts.Top)
	q := "SELECT TOP (" + top + ") " + qsQueryColumns(sp.value(), variation) +
		qsRuntimeFrom + "\n" + sp.window(&a, sp.opts.From, sp.opts.To) + sp.queryFilter(&a) + "\n" + qsQueryGroupBy + sp.having(&a) +
		"\nORDER BY variation DESC"

	rows, err := d.query(ctx, q, a.args...)
	if err != nil {
		return nil, fmt.Errorf("gosmo: high variation queries in %q: %w", d.Name, err)
	}
	defer rows.Close()
	stats, err := scanQueryStats(rows)
	if err != nil {
		return nil, fmt.Errorf("gosmo: high variation queries in %q: %w", d.Name, err)
	}
	return stats, nil
}

// RegressedQueries ranks queries by how much one metric has grown
// between two windows — SSMS's Regressed Queries view.
//
// It compares [From, To) against [BaselineFrom, BaselineTo), which default to
// the equally long window immediately before From.
//
// An interval overlapping both windows counts in the reported one only. With
// the default baseline every report has one — the interval in progress at
// From — and SSMS counts it in both, which puts the same executions on both
// sides of the subtraction and pulls the two values together: with 60-minute
// intervals and a one-hour window, half of each window's data is shared and
// a real regression reads as half its size. The reported window keeps it
// because it is the one the report is about, and so that its values match
// Top Resource Consuming Queries' over the same From and To.
//
// The join between the two windows is an inner one on purpose: a query with
// no executions in the baseline window has not regressed, it is new, and
// ranking it by "growth from zero" would fill the report with first-time
// queries and hide the actual regressions.
func (qs QueryStore) RegressedQueries(ctx context.Context, opts QueryStoreReportOptions) ([]*QSQueryStat, error) {
	d := qs.db
	sp, err := opts.resolve()
	if err != nil {
		return nil, err
	}
	if err := sp.checkBaseline(); err != nil {
		return nil, err
	}
	var a qsArgs
	top := a.add(sp.opts.Top)

	// Both windows aggregate identically; only the interval predicates differ.
	windowCTE := func(name string, from, to time.Time, exclude func() string) string {
		return fmt.Sprintf(`%s AS (
    SELECT q.query_id,
           qt.query_sql_text                                       AS query_sql_text,
           %s                                                      AS object_name,
           SUM(rs.count_executions)                                AS exec_count,
           COUNT(DISTINCT p.plan_id)                               AS plan_count,
           MAX(CASE WHEN p.is_forced_plan = 1 THEN p.plan_id END)  AS forced_plan_id,
           MAX(rs.last_execution_time)                             AS last_execution_time,
           %s                                                      AS value
    %s
    %s
    %s%s
)`, name, qsObjectName, sp.value(), strings.TrimPrefix(qsRuntimeFrom, "\n"),
			sp.window(&a, from, to)+exclude()+sp.queryFilter(&a), qsQueryGroupBy, sp.having(&a))
	}

	// The CTEs are rendered in parameter order — recent first, then baseline —
	// because qsArgs numbers each parameter as it is appended. The baseline's
	// exclusion is a callback for the same reason: its parameters must follow
	// the baseline window's, so it is rendered after them, not before the call.
	recent := windowCTE("recent", sp.opts.From, sp.opts.To, func() string { return "" })
	baseline := windowCTE("baseline", sp.opts.BaselineFrom, sp.opts.BaselineTo, func() string {
		return "\n  AND NOT (" + qsOverlap(&a, sp.opts.From, sp.opts.To) + ")"
	})

	q := fmt.Sprintf(`WITH %s,
%s
SELECT TOP (%s)
       r.query_id,
       r.query_sql_text,
       r.object_name,
       r.exec_count,
       r.plan_count,
       r.forced_plan_id,
       r.last_execution_time,
       r.value,
       b.value                AS baseline_value,
       b.exec_count           AS baseline_exec_count,
       r.value - b.value      AS regression,
       CAST(0 AS float)       AS variation
FROM   recent   AS r
JOIN   baseline AS b ON b.query_id = r.query_id%s
ORDER BY regression DESC`, recent, baseline, top, sp.regressionFloor(&a))

	rows, err := d.query(ctx, q, a.args...)
	if err != nil {
		return nil, fmt.Errorf("gosmo: regressed queries in %q: %w", d.Name, err)
	}
	defer rows.Close()
	stats, err := scanQueryStats(rows)
	if err != nil {
		return nil, fmt.Errorf("gosmo: regressed queries in %q: %w", d.Name, err)
	}
	return stats, nil
}

// OverallConsumption totals one metric per runtime-stats interval
// across the whole database — SSMS's Overall Resource Consumption view.
//
// Rows come back oldest first, ready to plot, and Options.Top does not apply
// — the caller asked for a time range, and dropping intervals out of the
// middle of it would misdraw the chart.
func (qs QueryStore) OverallConsumption(ctx context.Context, opts QueryStoreReportOptions) ([]*QSIntervalStat, error) {
	d := qs.db
	sp, err := opts.resolve()
	if err != nil {
		return nil, err
	}
	var a qsArgs
	q := fmt.Sprintf(`SELECT rsi.start_time,
       rsi.end_time,
       SUM(rs.count_executions) AS exec_count,
       %s AS value
%s
%s
GROUP BY rsi.runtime_stats_interval_id, rsi.start_time, rsi.end_time
ORDER BY rsi.start_time`, sp.value(), qsRuntimeFrom, sp.window(&a, sp.opts.From, sp.opts.To))

	rows, err := d.query(ctx, q, a.args...)
	return scanRows(rows, err, fmt.Sprintf("overall resource consumption in %q", d.Name), func(scan func(...any) error) (*QSIntervalStat, error) {
		st := &QSIntervalStat{}
		var value sql.NullFloat64
		if err := scan(&st.StartTime, &st.EndTime, &st.ExecCount, &value); err != nil {
			return nil, err
		}
		st.Value = value.Float64
		return st, nil
	})
}

// TrackedQuery returns one query's per-plan time series — SSMS's
// Tracked Queries view.
//
// Rows come back plan by plan, oldest interval first, which is the order a
// per-plan series is plotted in.
func (qs QueryStore) TrackedQuery(ctx context.Context, queryID int64, opts QueryStoreReportOptions) ([]*QSPlanIntervalStat, error) {
	d := qs.db
	sp, err := opts.resolve()
	if err != nil {
		return nil, err
	}
	var a qsArgs
	q := fmt.Sprintf(`SELECT p.plan_id,
       rsi.start_time,
       rsi.end_time,
       SUM(rs.count_executions) AS exec_count,
       %s AS value
%s
%s
  AND q.query_id = %s
GROUP BY p.plan_id, rsi.runtime_stats_interval_id, rsi.start_time, rsi.end_time
ORDER BY p.plan_id, rsi.start_time`,
		sp.value(), qsRuntimeFrom, sp.window(&a, sp.opts.From, sp.opts.To), a.add(queryID))

	rows, err := d.query(ctx, q, a.args...)
	return scanRows(rows, err, fmt.Sprintf("tracked query %d in %q", queryID, d.Name), func(scan func(...any) error) (*QSPlanIntervalStat, error) {
		st := &QSPlanIntervalStat{}
		var value sql.NullFloat64
		if err := scan(&st.PlanID, &st.StartTime, &st.EndTime, &st.ExecCount, &value); err != nil {
			return nil, err
		}
		st.Value = value.Float64
		return st, nil
	})
}

// queryStorePlansQuery renders the plan-list query. Split out from
// QueryStore.Plans so the version gate below can be asserted at every
// major without a server.
func (d *Database) queryStorePlansQuery(valueExpr, from, to, id string) string {
	// plan_forcing_type_desc is "SQL Server 2017 (14.x) and later versions" in
	// the column table of
	// https://learn.microsoft.com/sql/relational-databases/system-catalog-views/sys-query-store-plan-transact-sql
	// — naming it on 2016 fails the whole plan list, which is what Force Plan
	// picks from. The GROUP BY term has to go with it: a constant there is a
	// SQL Server error, not a no-op.
	major := d.serverMajorVersion()
	forcingType := colSince(major, SQLServer2017, "COALESCE(p.plan_forcing_type_desc, '')", "CAST('' AS nvarchar(60))")
	forcingGroupBy := ""
	if hasColumnSince(major, SQLServer2017) {
		forcingGroupBy = " p.plan_forcing_type_desc,"
	}

	return fmt.Sprintf(`SELECT p.plan_id,
       p.query_id,
       p.is_forced_plan,
       %s,
       p.force_failure_count,
       COALESCE(p.last_force_failure_reason_desc, ''),
       p.compatibility_level,
       p.is_trivial_plan,
       p.is_parallel_plan,
       p.last_compile_start_time,
       p.last_execution_time,
       COALESCE(p.query_plan, ''),
       COALESCE(SUM(rs.count_executions), 0) AS exec_count,
       %s AS value
FROM   sys.query_store_plan AS p
LEFT JOIN (sys.query_store_runtime_stats AS rs
           JOIN sys.query_store_runtime_stats_interval AS rsi
             ON rsi.runtime_stats_interval_id = rs.runtime_stats_interval_id
            AND rsi.end_time > %s AND rsi.start_time < %s)
       ON rs.plan_id = p.plan_id
WHERE  p.query_id = %s
GROUP BY p.plan_id, p.query_id, p.is_forced_plan,%s
         p.force_failure_count, p.last_force_failure_reason_desc,
         p.compatibility_level, p.is_trivial_plan, p.is_parallel_plan,
         p.last_compile_start_time, p.last_execution_time, p.query_plan
ORDER BY p.plan_id`,
		forcingType, valueExpr, from, to, id, forcingGroupBy)
}

// Plans returns every plan Query Store holds for one query, with
// its cost over the report's window — the plan list under SSMS's Query Store
// views, and what Force Plan picks from.
//
// The runtime-stats join is a LEFT one: a plan that did not run inside the
// window still exists, is still forceable, and still has plan XML worth
// showing — dropping it would hide the very plan a user opened the report to
// force back.
//
// The window sits on the inner join between runtime stats and their interval,
// nested inside the LEFT one, so it filters the stats rows themselves. On a
// LEFT JOIN of the interval alone it only blanked the interval, every stats
// row still joined its plan, and the plan's ExecCount and Value covered its
// whole history whatever window was asked for.
func (qs QueryStore) Plans(ctx context.Context, queryID int64, opts QueryStoreReportOptions) ([]*QSPlan, error) {
	d := qs.db
	sp, err := opts.resolve()
	if err != nil {
		return nil, err
	}
	var a qsArgs
	q := d.queryStorePlansQuery(sp.value(), a.add(sp.opts.From), a.add(sp.opts.To), a.add(queryID))

	rows, err := d.query(ctx, q, a.args...)
	return scanRows(rows, err, fmt.Sprintf("query store plans for query %d in %q", queryID, d.Name), func(scan func(...any) error) (*QSPlan, error) {
		pl := &QSPlan{}
		var value sql.NullFloat64
		var compiled, executed sql.NullTime
		if err := scan(&pl.PlanID, &pl.QueryID, &pl.IsForced, &pl.ForcingType,
			&pl.ForceFailureCount, &pl.LastForceFailureReason, &pl.CompatibilityLevel,
			&pl.IsTrivialPlan, &pl.IsParallelPlan, &compiled, &executed,
			&pl.QueryPlanXML, &pl.ExecCount, &value); err != nil {
			return nil, err
		}
		pl.LastCompileStartTime = compiled.Time
		pl.LastExecutionTime = executed.Time
		pl.Value = value.Float64
		return pl, nil
	})
}

// QueryText returns one query's SQL text and the schema-qualified
// module it belongs to, empty if it is ad hoc.
//
// A query id Query Store no longer holds — cleanup removes them — comes
// back as an error wrapping ErrNotFound.
func (qs QueryStore) QueryText(ctx context.Context, queryID int64) (text, objectName string, err error) {
	d := qs.db
	q := fmt.Sprintf(`SELECT qt.query_sql_text, %s
FROM   sys.query_store_query      AS q
JOIN   sys.query_store_query_text AS qt ON qt.query_text_id = q.query_text_id
WHERE  q.query_id = @p1`, qsObjectName)

	err = d.queryRow(ctx, func(row *sql.Row) error {
		return row.Scan(&text, &objectName)
	}, q, queryID)
	if err != nil {
		return "", "", rowErr(err, notFoundf("gosmo: query store query %d in %q: not found", queryID, d.Name),
			fmt.Sprintf("query store query %d in %q", queryID, d.Name))
	}
	return text, objectName, nil
}

// -- Wait statistics -----------------------------------------------------------

// WaitStatsSupported reports whether this instance has
// sys.query_store_wait_stats, which SQL Server 2017 added. Below it the two
// wait reports return an error rather than an empty result, so a caller
// building a report list should leave them out.
func (qs QueryStore) WaitStatsSupported() bool {
	d := qs.db
	// An unread version is treated as supported for the same reason QueryStore.Metrics
	// treats it as supporting everything: the query is a better authority than
	// a version we never learned.
	return d.atLeast(SQLServer2017)
}

// errWaitStatsUnsupported explains the version gate in the terms a caller can
// show a user.
func (d *Database) errWaitStatsUnsupported() error {
	return unsupportedVersionf("gosmo: query store wait statistics in %q: requires SQL Server 2017 or later", d.Name)
}

// qsWaitFrom is the join both wait reports read: ws, the wait stats folded by
// qsWaitStats or qsWaitStatsAcrossCategories, beside the runtime stats of the
// same plan, interval and execution type. The runtime-stats join is what
// supplies count_executions: sys.query_store_wait_stats has no execution
// count of its own, so an average wait per execution cannot be computed from
// it alone.
//
// Both sides are reduced to one row per join key before they meet. Query
// Store can hold more than one row per plan, interval and execution type on
// either side — the in-memory and the persisted row of the interval in
// progress — and a bare JOIN counts each row of one side once per row of the
// other. The fold is a GROUP BY, not SUM(DISTINCT ...), which would merge two
// rows that merely carry equal values. The interval is part of the key, so
// the report's window, applied to rsi after the join, selects whole folded
// rows; filtering the folds themselves by an interval subquery made the
// optimizer pick a plan more than twice as slow.
func qsWaitFrom(ws string) string {
	return qsWaitFromText(ws, `
JOIN   sys.query_store_query_text             AS qt  ON qt.query_text_id = q.query_text_id`)
}

// qsWaitFromText is qsWaitFrom with text as the query-text join, or "" for
// a report that shows no text (QueryStore.WaitCategories): reading the text
// view there only costs time.
func qsWaitFromText(ws, text string) string {
	return fmt.Sprintf(`
FROM   %s AS ws
JOIN   sys.query_store_plan                   AS p   ON p.plan_id = ws.plan_id
JOIN   sys.query_store_query                  AS q   ON q.query_id = p.query_id%s
JOIN   sys.query_store_runtime_stats_interval AS rsi ON rsi.runtime_stats_interval_id = ws.runtime_stats_interval_id
LEFT JOIN (SELECT rs.plan_id, rs.runtime_stats_interval_id, rs.execution_type,
                  SUM(rs.count_executions)    AS count_executions,
                  MAX(rs.last_execution_time) AS last_execution_time
           FROM   sys.query_store_runtime_stats AS rs
           GROUP BY rs.plan_id, rs.runtime_stats_interval_id, rs.execution_type) AS rs
       ON  rs.plan_id = ws.plan_id
      AND  rs.runtime_stats_interval_id = ws.runtime_stats_interval_id
      AND  rs.execution_type = ws.execution_type`, ws, text)
}

// qsWaitStats folds the wait stats into one row per plan, interval,
// execution type and category, for a report that keeps categories apart;
// filter is a WHERE clause on the view's alias ws, or empty. Min and max
// carry over. The average and standard deviation of duplicate rows are
// pooled, each row weighted by its executions — total / avg, as the view
// keeps no count — so the statistics over a folded row read as over a
// single one; a single row passes through unchanged.
func qsWaitStats(filter string) string {
	n := "(ws.total_query_wait_time_ms / NULLIF(ws.avg_query_wait_time_ms, 0))"
	return fmt.Sprintf(`(SELECT ws.plan_id, ws.runtime_stats_interval_id, ws.execution_type, ws.wait_category_desc,
               SUM(ws.total_query_wait_time_ms) AS total_query_wait_time_ms,
               MIN(ws.min_query_wait_time_ms)   AS min_query_wait_time_ms,
               MAX(ws.max_query_wait_time_ms)   AS max_query_wait_time_ms,
               CASE WHEN COUNT(*) = 1 THEN MAX(ws.avg_query_wait_time_ms)
                    ELSE ISNULL(CAST(SUM(ws.total_query_wait_time_ms) AS float) / NULLIF(SUM(%[1]s), 0), 0)
               END AS avg_query_wait_time_ms,
               CASE WHEN COUNT(*) = 1 THEN MAX(ws.stdev_query_wait_time_ms)
                    ELSE ISNULL(%[2]s, 0)
               END AS stdev_query_wait_time_ms
        FROM   sys.query_store_wait_stats AS ws%[3]s
        GROUP BY ws.plan_id, ws.runtime_stats_interval_id, ws.execution_type, ws.wait_category_desc)`,
		n, qsPooledStdev("ws.stdev_query_wait_time_ms", "ws.avg_query_wait_time_ms", n), filter)
}

// qsWaitStatsAcrossCategories folds every category into one row per plan,
// interval and execution type, so it meets its runtime-stats row exactly
// once. Only the total survives the fold: min, max and stdev are measured per
// category, and nothing records a per-execution wait across categories to
// take them over — QueryStore.WaitingQueries refuses those statistics here.
const qsWaitStatsAcrossCategories = `(SELECT plan_id, runtime_stats_interval_id, execution_type,
               SUM(total_query_wait_time_ms) AS total_query_wait_time_ms
        FROM   sys.query_store_wait_stats
        GROUP BY plan_id, runtime_stats_interval_id, execution_type)`

// WaitCategories totals wait time by category — the top half of
// SSMS's Query Wait Statistics view.
//
// Values are milliseconds whatever Options.Metric says — Query Store records
// wait time and nothing else per category — but Options.Statistic still
// applies.
func (qs QueryStore) WaitCategories(ctx context.Context, opts QueryStoreReportOptions) ([]*QSWaitStat, error) {
	d := qs.db
	if !qs.WaitStatsSupported() {
		return nil, d.errWaitStatsUnsupported()
	}
	sp, err := opts.resolve()
	if err != nil {
		return nil, err
	}
	var a qsArgs
	top := a.add(sp.opts.Top)
	q := fmt.Sprintf(`SELECT TOP (%s) ws.wait_category_desc,
       COALESCE(SUM(rs.count_executions), 0) AS exec_count,
       %s AS value
%s
%s
GROUP BY ws.wait_category_desc
ORDER BY value DESC`, top, sp.stat.wait("ws", "rs"), qsWaitFromText(qsWaitStats(""), ""), sp.window(&a, sp.opts.From, sp.opts.To))

	rows, err := d.query(ctx, q, a.args...)
	return scanRows(rows, err, fmt.Sprintf("query store wait categories in %q", d.Name), func(scan func(...any) error) (*QSWaitStat, error) {
		st := &QSWaitStat{}
		var value sql.NullFloat64
		if err := scan(&st.Category, &st.ExecCount, &value); err != nil {
			return nil, err
		}
		st.Value = value.Float64
		return st, nil
	})
}

// WaitingQueries ranks the queries waiting in one category — the
// drill-down half of SSMS's Query Wait Statistics view.
//
// category is one of the Category values QueryStore.WaitCategories
// returned, or a QSWaitCategory constant. QSWaitAllCategories covers every
// one of them, each query's waits summed across
// categories; only QSStatAvg and QSStatTotal are defined then — Min, Max and
// Std dev are per-category measurements — and the others return an error
// wrapping ErrInvalidRequest. Values are milliseconds.
func (qs QueryStore) WaitingQueries(ctx context.Context, category QSWaitCategory, opts QueryStoreReportOptions) ([]*QSQueryStat, error) {
	d := qs.db
	if !qs.WaitStatsSupported() {
		return nil, d.errWaitStatsUnsupported()
	}
	sp, err := opts.resolve()
	if err != nil {
		return nil, err
	}
	if category == QSWaitAllCategories {
		if s := sp.stat.Statistic; s != QSStatAvg && s != QSStatTotal {
			return nil, invalidf("gosmo: query store waiting queries in %q: statistic %q is per wait category; name a category or use %q or %q",
				d.Name, s, QSStatAvg, QSStatTotal)
		}
	}
	var a qsArgs
	top := a.add(sp.opts.Top)
	where := sp.window(&a, sp.opts.From, sp.opts.To)
	ws := qsWaitStatsAcrossCategories
	if category != QSWaitAllCategories {
		// The category is filtered before the fold, so only its rows are
		// aggregated.
		ws = qsWaitStats("\n        WHERE  ws.wait_category_desc = " + a.add(string(category)))
	}
	q := fmt.Sprintf(`SELECT TOP (%s) q.query_id,
       qt.query_sql_text,
       %s AS object_name,
       COALESCE(SUM(rs.count_executions), 0)                  AS exec_count,
       COUNT(DISTINCT p.plan_id)                              AS plan_count,
       MAX(CASE WHEN p.is_forced_plan = 1 THEN p.plan_id END) AS forced_plan_id,
       -- The runtime row's own time, as every other report reads it; the
       -- interval's end (which can lie in the future) only when the LEFT
       -- JOIN found none.
       COALESCE(MAX(rs.last_execution_time), MAX(rsi.end_time)) AS last_execution_time,
       %s AS value,
       CAST(0 AS float) AS baseline_value,
       0                AS baseline_exec_count,
       CAST(0 AS float) AS regression,
       CAST(0 AS float) AS variation
%s
%s
%s
ORDER BY value DESC`, top, qsObjectName, sp.stat.wait("ws", "rs"), qsWaitFrom(ws), where, qsQueryGroupBy)

	rows, err := d.query(ctx, q, a.args...)
	if err != nil {
		return nil, fmt.Errorf("gosmo: query store waiting queries in %q: %w", d.Name, err)
	}
	defer rows.Close()
	stats, err := scanQueryStats(rows)
	if err != nil {
		return nil, fmt.Errorf("gosmo: query store waiting queries in %q: %w", d.Name, err)
	}
	return stats, nil
}

// -- Plan forcing --------------------------------------------------------------

// ForcePlan pins one plan as the only plan the optimizer may use
// for a query — SSMS's Force Plan.
//
// It needs ALTER on the database.
//
// Forcing does not guarantee the plan is used: the engine records a failure
// on sys.query_store_plan.last_force_failure_reason_desc and silently
// recompiles when the plan can no longer be produced (a dropped index, say).
// Read the plan back with QueryStore.Plans to see whether it took.
func (qs QueryStore) ForcePlan(ctx context.Context, queryID, planID int64) error {
	d := qs.db
	const q = `EXEC sys.sp_query_store_force_plan @query_id = @p1, @plan_id = @p2`
	if _, err := d.exec(ctx, q, queryID, planID); err != nil {
		return fmt.Errorf("gosmo: force plan %d for query %d in %q: %w", planID, queryID, d.Name, err)
	}
	return nil
}

// UnforcePlan releases a plan forced by QueryStore.ForcePlan,
// returning the query to normal optimization — SSMS's Unforce Plan.
//
// It needs ALTER on the database.
func (qs QueryStore) UnforcePlan(ctx context.Context, queryID, planID int64) error {
	d := qs.db
	const q = `EXEC sys.sp_query_store_unforce_plan @query_id = @p1, @plan_id = @p2`
	if _, err := d.exec(ctx, q, queryID, planID); err != nil {
		return fmt.Errorf("gosmo: unforce plan %d for query %d in %q: %w", planID, queryID, d.Name, err)
	}
	return nil
}
