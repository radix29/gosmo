//go:build livedb && (gsmobugs || gsmobugs_a)

// GSMO-27: TopQueries cuts a statement out of its batch with SUBSTRING over
// statement_start_offset / 2 + 1. The DMV offsets are UTF-16 byte offsets,
// but under a supplementary-character (_SC) collation SUBSTRING counts a
// surrogate pair as one character, so every supplementary character before
// or inside the statement shifts the cut. See gosmo-bugs.md.
//
// SQL fixture: the public TopQueries runs over a pool that substitutes
// sys.dm_exec_query_stats with a table, and sys.dm_exec_sql_text and
// sys.dm_exec_plan_attributes with inline functions, in an isolated schema in
// HealthClinic (gsmoaNewFixture). The batch text comes from a column with an
// explicit Latin1_General_100_CI_AS_SC collation; the instance and database
// collations are untouched. Oracle: the statement text the test cut by its
// own UTF-16 offsets.
package gosmo

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func gsmoaUTF16Bytes(s string) int { return 2 * len(utf16.Encode([]rune(s))) }

func TestGSMO27_TopQueriesCutsStatementsByUTF16Offsets(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 2*time.Minute)
	t.Cleanup(done) // registered first, so it runs after every fixture cleanup
	f := gsmoaNewFixture(t, ctx, db, "g27", []string{"dm_exec_query_stats"}, []string{"dm_exec_sql_text", "dm_exec_plan_attributes"})
	sch := QuoteName(f.Schema)
	f.Exec(
		"CREATE TABLE "+sch+".batch_text (handle varbinary(64) NOT NULL, text nvarchar(max) COLLATE Latin1_General_100_CI_AS_SC NOT NULL)",
		"CREATE FUNCTION "+sch+".dm_exec_sql_text(@h varbinary(64)) RETURNS TABLE AS RETURN SELECT text FROM "+sch+".batch_text WHERE handle = @h",
		"CREATE FUNCTION "+sch+".dm_exec_plan_attributes(@h varbinary(64)) RETURNS TABLE AS RETURN SELECT CAST(N'dbid' AS nvarchar(128)) AS attribute, CAST(DB_ID() AS sql_variant) AS value",
	)

	const smile = "\U0001F600" // a supplementary character: two UTF-16 units
	cases := []struct {
		name         string
		before, stmt string
		after        string // empty: statement_end_offset -1
	}{
		{"supplementary before, end -1", "SELECT 1 AS a; /*" + smile + "*/ ", "SELECT 42 AS expected;", ""},
		{"supplementary before, numeric end", "SELECT 2 AS b; /*" + smile + "*/ ", "SELECT 43 AS expected;", " SELECT 3 AS tail;"},
		{"supplementary inside, numeric end", "SELECT 4 AS c; ", "SELECT N'" + smile + "' AS expected;", " SELECT 5 AS tail;"},
		{"no supplementary (control)", "SELECT 6 AS d; ", "SELECT 44 AS expected;", " SELECT 7 AS tail;"},
	}
	want := map[string]string{}
	for i, c := range cases {
		handle := fmt.Sprintf("0x%02X", i+1)
		plan := fmt.Sprintf("0x%02X", 0x10+i)
		start := gsmoaUTF16Bytes(c.before)
		end := -1
		if c.after != "" {
			// The offset of the statement's last character, as the DMV records it.
			end = start + gsmoaUTF16Bytes(c.stmt) - 2
		}
		f.Exec(
			fmt.Sprintf("INSERT INTO %s (handle, text) VALUES (%s, N'%s')", f.Table("batch_text"), handle,
				strings.ReplaceAll(c.before+c.stmt+c.after, "'", "''")),
			fmt.Sprintf(`INSERT INTO %s (sql_handle, plan_handle, query_hash, statement_start_offset, statement_end_offset,
       execution_count, total_worker_time, total_elapsed_time, total_logical_reads, total_logical_writes,
       last_execution_time, creation_time)
VALUES (%s, %s, %s, %d, %d, 1, %d, 1, 1, 0, '2026-01-01T10:00:00', '2026-01-01T09:00:00')`,
				f.Table("dm_exec_query_stats"), handle, plan, plan, start, end, 1000-i))
		want[plan] = c.stmt
	}

	got, err := f.Srv.TopQueries(ctx, TopQueriesOptions{By: TopByCPU, Top: 10})
	if err != nil {
		t.Fatalf("TopQueries: %v", err)
	}
	if len(got) != len(cases) {
		t.Fatalf("TopQueries returned %d rows, want %d", len(got), len(cases))
	}
	for i, g := range got {
		plan := fmt.Sprintf("0x%X", g.PlanHandle)
		w := want[fmt.Sprintf("0x%02X", 0x10+i)]
		if plan != fmt.Sprintf("0x%X", 0x10+i) {
			t.Fatalf("row %d is plan %s, want 0x%X (ranking by fixture CPU)", i, plan, 0x10+i)
		}
		if g.Text != w {
			t.Errorf("GSMO-27 TopQueries %s: got Text %q, want %q", cases[i].name, g.Text, w)
		}
	}
}
