//go:build livedb && (gsmobugs || gsmobugs_c)

// GSMO-22 and GSMO-23: BulkInsert's stored values and its returned count,
// each compared with an independent oracle (a plain INSERT converted by SQL
// Server, and COUNT_BIG(*) on the target).
package gosmo

import (
	"errors"
	"fmt"
	"iter"
	"testing"
	"time"
)

// TestGSMO22_BulkInsertDatetime2ScaleMatchesInsert: a time.Time bulk loaded
// into datetime2(0..6) is stored as a plain INSERT converting the same value
// stores it — rounded at half a unit (possibly onto the next day), and
// refused when the rounded value would leave the type's range — not
// truncated by the TDS encoder.
func TestGSMO22_BulkInsertDatetime2ScaleMatchesInsert(t *testing.T) {
	db, ctx, d := gsmocSetup(t, 3*time.Minute)
	s := gsmocSchema(t, ctx, db, "dt2")

	const tick = 100 * time.Nanosecond
	noon := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	lastSecond := time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
	mismatches := 0
	for scale := 0; scale <= 6; scale++ {
		unit := tick
		for range 7 - scale {
			unit *= 10
		}
		half := unit / 2
		values := []struct {
			what string
			v    time.Time
		}{
			{"below half", noon.Add(half - tick)},
			{"exactly half", noon.Add(half)},
			{"above half", noon.Add(half + tick)},
			{"across midnight", time.Date(2026, 1, 1, 23, 59, 59, 999_999_900, time.UTC)},
			{"end of range, rounds down", lastSecond.Add(time.Second - unit + half - tick)},
			{"end of range, rounds out of range", lastSecond.Add(time.Second - tick)},
		}
		ins, blk := fmt.Sprintf("ins%d", scale), fmt.Sprintf("blk%d", scale)
		for _, tbl := range []string{ins, blk} {
			gsmoExec(t, ctx, db, fmt.Sprintf("CREATE TABLE %s.%s (id int NOT NULL, v datetime2(%d) NULL)",
				QuoteName(s), QuoteName(tbl), scale))
		}
		for id, c := range values {
			lit := c.v.Format("2006-01-02T15:04:05.0000000")
			// Oracle: the server's own conversion from datetime2(7).
			_, insErr := db.ExecContext(ctx, fmt.Sprintf("INSERT %s.%s (id, v) VALUES (@p1, CAST(@p2 AS datetime2(7)))",
				QuoteName(s), QuoteName(ins)), id, lit)
			_, blkErr := d.BulkInsert(ctx, BulkCopy{Schema: s, Table: blk, Columns: []string{"id", "v"}},
				SliceRows([][]any{{id, c.v}}))
			read := func(tbl string, err error) string {
				if err != nil {
					return "refused"
				}
				var out string
				if err := db.QueryRowContext(ctx, fmt.Sprintf("SELECT CONVERT(varchar(30), v, 121) FROM %s.%s WHERE id = @p1",
					QuoteName(s), QuoteName(tbl)), id).Scan(&out); err != nil {
					return "missing (" + err.Error() + ")"
				}
				return out
			}
			want, got := read(ins, insErr), read(blk, blkErr)
			if got != want {
				mismatches++
				t.Errorf("GSMO-22: datetime2(%d) %s, input %s: BulkInsert stored %s, plain INSERT stored %s",
					scale, c.what, lit, got, want)
			}
		}
	}
	t.Logf("GSMO-22: %d mismatches across scales 0-6", mismatches)
}

// TestGSMO23_BulkInsertCountsRowsWritten: the count BulkInsert returns is
// the number of rows the server holds afterwards (COUNT_BIG(*)), not the
// number of rows handed to the driver before the load failed.
func TestGSMO23_BulkInsertCountsRowsWritten(t *testing.T) {
	db, ctx, d := gsmocSetup(t, 2*time.Minute)
	s := gsmocSchema(t, ctx, db, "bcnt")

	errSource := errors.New("gsmo source read failure")
	failingSource := func(yield func([]any, error) bool) {
		for _, v := range []any{1, 2} {
			if !yield([]any{v}, nil) {
				return
			}
		}
		yield(nil, errSource)
	}
	cases := []struct {
		name    string
		ddl     string
		rows    iter.Seq2[[]any, error]
		wantErr bool
	}{
		{"late validation error (300 into tinyint)", "v tinyint NULL", SliceRows([][]any{{1}, {2}, {300}}), true},
		{"server error on flush (duplicate key)", "v int NOT NULL PRIMARY KEY", SliceRows([][]any{{1}, {2}, {1}}), true},
		{"iterator error", "v int NULL", failingSource, true},
		{"control: success", "v tinyint NULL", SliceRows([][]any{{1}, {2}, {3}}), false},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tbl := fmt.Sprintf("t%d", i)
			gsmoExec(t, ctx, db, fmt.Sprintf("CREATE TABLE %s.%s (%s)", QuoteName(s), QuoteName(tbl), c.ddl))
			n, err := d.BulkInsert(ctx, BulkCopy{Schema: s, Table: tbl, Columns: []string{"v"}}, c.rows)
			if (err != nil) != c.wantErr {
				t.Fatalf("BulkInsert err = %v, want error: %v", err, c.wantErr)
			}
			written := gsmoCount(t, ctx, db, fmt.Sprintf("SELECT COUNT_BIG(*) FROM %s.%s", QuoteName(s), QuoteName(tbl)))
			if n != written {
				t.Errorf("GSMO-23: BulkInsert returned %d rows (err %v), but COUNT_BIG(*) = %d rows were written", n, err, written)
			}
		})
	}
}
