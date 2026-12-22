//go:build livedb && (gsmobugs || gsmobugs_d)

// GSMO-35: Table.IndexUsage (index_stats.go) sets UsageVisible = 1 for every
// index once the DMV is readable and turns a missing
// sys.dm_db_index_usage_stats row into zero counts — but the DMV does not
// track spatial (or memory-optimized) indexes, so a spatial index the plan
// demonstrably uses is reported as visible and unused.
package gosmo

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

// gsmod35ActualPlan runs q with SET STATISTICS XML ON on one session and
// returns the actual plan XML (the result set after q's own).
func gsmod35ActualPlan(t *testing.T, ctx context.Context, db *sql.DB, q string) string {
	t.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("conn: %v", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "SET STATISTICS XML ON"); err != nil {
		t.Fatalf("SET STATISTICS XML ON: %v", err)
	}
	defer conn.ExecContext(context.Background(), "SET STATISTICS XML OFF")
	rows, err := conn.QueryContext(ctx, q)
	if err != nil {
		t.Fatalf("query %q: %v", q, err)
	}
	defer rows.Close()
	var plan string
	for {
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatalf("scan: %v", err)
			}
			if len(cols) == 1 && strings.Contains(cols[0], "Showplan") {
				switch v := vals[0].(type) {
				case string:
					plan = v
				case []byte:
					plan = string(v)
				}
			}
		}
		if !rows.NextResultSet() {
			break
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	if plan == "" {
		t.Fatalf("no actual plan returned for %q", q)
	}
	return plan
}

func TestGSMO35_IndexUsageDoesNotReportUsedSpatialIndexAsUnused(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 3*time.Minute)
	defer done()
	schema := gsmoName("gd35s")
	S := QuoteName(schema)
	gsmodCleanupSQL(t, db, gsmodDropSchemaSQL(schema))
	gsmoExec(t, ctx, db,
		"CREATE SCHEMA "+S+" AUTHORIZATION dbo",
		"CREATE TABLE "+S+".geo (id int NOT NULL CONSTRAINT pk_geo PRIMARY KEY CLUSTERED, k int NOT NULL, g geometry NOT NULL)",
		`INSERT `+S+`.geo (id, k, g)
SELECT n, n % 50, geometry::Point(n % 100, n / 100, 0)
FROM (SELECT TOP (5000) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) - 1 AS n
      FROM sys.all_columns a CROSS JOIN sys.all_columns b) x`,
		"CREATE INDEX ix_k ON "+S+".geo (k)",
		"CREATE SPATIAL INDEX sx ON "+S+".geo (g) USING GEOMETRY_GRID WITH (BOUNDING_BOX = (0, 0, 100, 100))",
	)

	spatialQ := "SELECT COUNT(*) FROM " + S + ".geo WITH (INDEX(sx)) WHERE g.STIntersects(geometry::STGeomFromText(N'POLYGON((10 10, 20 10, 20 20, 10 20, 10 10))', 0)) = 1"
	btreeQ := "SELECT COUNT(*) FROM " + S + ".geo WITH (INDEX(ix_k)) WHERE k = 7"
	if p := gsmod35ActualPlan(t, ctx, db, spatialQ); !strings.Contains(p, `Index="[sx]"`) {
		t.Fatalf("precondition: the actual plan of the STIntersects query does not use [sx]:\n%s", p)
	}
	if p := gsmod35ActualPlan(t, ctx, db, btreeQ); !strings.Contains(p, `Index="[ix_k]"`) || !strings.Contains(p, "Index Seek") {
		t.Fatalf("precondition: the actual plan of the B-tree query does not seek [ix_k]:\n%s", p)
	}

	// Oracle: the DMV itself, read directly.
	dmv := func(index string) (rows, seeks int64) {
		err := db.QueryRowContext(ctx, `SELECT COUNT(*), ISNULL(SUM(u.user_seeks), 0)
FROM sys.dm_db_index_usage_stats u
JOIN sys.indexes i ON i.object_id = u.object_id AND i.index_id = u.index_id
WHERE u.database_id = DB_ID() AND i.object_id = OBJECT_ID(@p1) AND i.name = @p2`, S+".geo", index).Scan(&rows, &seeks)
		if err != nil {
			t.Fatalf("dmv: %v", err)
		}
		return
	}
	spRows, _ := dmv("sx")
	btRows, btSeeks := dmv("ix_k")
	t.Logf("DMV rows: sx=%d, ix_k=%d (seeks %d)", spRows, btRows, btSeeks)

	_, d := gsmodAdmin(t, ctx)
	tb, err := d.TableByName(ctx, schema, "geo")
	if err != nil {
		t.Fatalf("TableByName: %v", err)
	}
	usage, err := tb.IndexUsage(ctx)
	if err != nil {
		t.Fatalf("IndexUsage: %v", err)
	}
	byName := map[string]*IndexUsage{}
	for _, u := range usage {
		byName[u.IndexName] = u
	}
	bt, sp := byName["ix_k"], byName["sx"]
	if bt == nil || sp == nil {
		t.Fatalf("IndexUsage lacks ix_k or sx: %+v", usage)
	}
	// B-tree control: matches the DMV.
	if !bt.UsageVisible || bt.UserSeeks != btSeeks || btSeeks < 1 {
		t.Errorf("control: ix_k UsageVisible=%v seeks=%d; DMV seeks %d", bt.UsageVisible, bt.UserSeeks, btSeeks)
	}
	if spRows != 0 {
		t.Skipf("the DMV has a row for the spatial index here (%d); GSMO-35 not reproducible", spRows)
	}
	reads := sp.UserSeeks + sp.UserScans + sp.UserLookups
	if sp.UsageVisible && reads == 0 {
		t.Errorf("GSMO-35: IndexUsage for spatial index sx (used by the actual plan; no DMV row) = UsageVisible true, seeks/scans/lookups %d/%d/%d; want usage reported as not measurable (UsageVisible false or a distinct reason), not as a visible zero",
			sp.UserSeeks, sp.UserScans, sp.UserLookups)
	}
}
