//go:build livedb && (gsmobugs || gsmobugs_a || gsmobugs_b || gsmobugs_c || gsmobugs_d)

// Shared helpers for the GSMO-* regression and performance tests (see
// gosmo-bugs.md in the refactoring-plan repository). Every GSMO test is
// expected to FAIL on 16325c9b and pass once its bug is fixed; the Perf tests
// only measure and pass. Run them with:
//
//	go test -count=1 -tags "livedb gsmobugs" -run 'GSMO' . -args -livedb=<DSN>
//
// The DSN must name database HealthClinic; gsmoLiveDB checks DB_NAME().
package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"testing"
	"time"
)

// gsmoDatabase is the only database the GSMO tests write to.
const gsmoDatabase = "HealthClinic"

// gsmoLiveDB is liveDBTimeout that also fails unless the pool's database is
// HealthClinic, so no fixture lands in master or an application database.
func gsmoLiveDB(t *testing.T, timeout time.Duration) (*sql.DB, context.Context, func()) {
	t.Helper()
	db, ctx, done := liveDBTimeout(t, timeout)
	var name string
	if err := db.QueryRowContext(ctx, "SELECT DB_NAME()").Scan(&name); err != nil {
		done()
		t.Fatalf("DB_NAME: %v", err)
	}
	if name != gsmoDatabase {
		done()
		t.Fatalf("GSMO tests need -livedb with database=%s, got %q", gsmoDatabase, name)
	}
	return db, ctx, done
}

// gsmoName is a unique, bracket-safe object name for one test run.
func gsmoName(prefix string) string {
	return fmt.Sprintf("gsmo_%s_%d", prefix, time.Now().UnixNano()%1_000_000_000)
}

// gsmoExec runs each statement, failing the test on the first error.
func gsmoExec(t *testing.T, ctx context.Context, db *sql.DB, stmts ...string) {
	t.Helper()
	for _, s := range stmts {
		if _, err := db.ExecContext(ctx, s); err != nil {
			t.Fatalf("exec %q: %v", s, err)
		}
	}
}

// gsmoCount runs a single-value COUNT query.
func gsmoCount(t *testing.T, ctx context.Context, db *sql.DB, q string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := db.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", q, err)
	}
	return n
}

// gsmoMeasure runs fn six times on the same pools. The first run is discarded
// as the cold start (plan compile, metadata caches); the second is the
// measurement; runs 3-6 are the stability check. If the second run is more
// than 20% off the median of runs 3-6 the series is repeated once. The result
// is logged as one PERF line, which the report's before/after table quotes.
func gsmoMeasure(t *testing.T, bug, api string, fn func() error) time.Duration {
	t.Helper()
	for attempt := 1; ; attempt++ {
		runs := make([]time.Duration, 6)
		for i := range runs {
			start := time.Now()
			if err := fn(); err != nil {
				t.Fatalf("%s %s run %d: %v", bug, api, i+1, err)
			}
			runs[i] = time.Since(start)
		}
		rest := slices.Clone(runs[2:])
		slices.Sort(rest)
		median := (rest[1] + rest[2]) / 2
		second := runs[1]
		off := float64(second-median) / float64(median)
		stable := off <= 0.20 && off >= -0.20
		t.Logf("PERF %s %s second=%v median3-6=%v cold=%v stable=%v attempt=%d", bug, api,
			second.Round(time.Microsecond), median.Round(time.Microsecond), runs[0].Round(time.Microsecond), stable, attempt)
		if stable || attempt == 2 {
			return second
		}
	}
}
