//go:build livedb

// Live verification that JSON indexes (SQL Server 2025) script back to
// themselves and that a vector index is refused, not scripted as a B-tree.
//
//	go test -tags livedb . -run TestLiveJSONIndex -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// Creates and drops its own throwaway database; touches nothing else.
package gosmo

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestLiveJSONIndexScriptRoundTrip(t *testing.T) {
	db, ctx, done := liveDB(t)
	t.Cleanup(done)
	d, drop := liveScratchDB(t, db, ctx, "gosmo_json_index_live")
	t.Cleanup(drop)
	if !d.atLeast(SQLServer2025) {
		t.Skip("JSON indexes need SQL Server 2025")
	}
	liveExecIn(t, d, ctx,
		`CREATE TABLE dbo.Docs (id int NOT NULL CONSTRAINT PK_Docs PRIMARY KEY, a json NOT NULL, b json, c json, v vector(3))`,
		`CREATE JSON INDEX jx_paths ON dbo.Docs (a) FOR ('$.items', '$."o''k"', N'$."é"')
		    WITH (OPTIMIZE_FOR_ARRAY_SEARCH = ON, FILLFACTOR = 80, DATA_COMPRESSION = PAGE)`,
		`CREATE JSON INDEX jx_all ON dbo.Docs (b)`,
		`CREATE JSON INDEX jx_opts ON dbo.Docs (c) FOR ('$.x')
		    WITH (PAD_INDEX = ON, FILLFACTOR = 70, ALLOW_ROW_LOCKS = OFF, ALLOW_PAGE_LOCKS = OFF)`,
		`ALTER INDEX jx_opts ON dbo.Docs DISABLE`,
	)
	names := []string{"jx_paths", "jx_all", "jx_opts"}
	facts := func() string {
		t.Helper()
		tbl, err := d.TableByName(ctx, "dbo", "Docs")
		if err != nil {
			t.Fatal(err)
		}
		var sb strings.Builder
		for _, n := range names {
			x, err := tbl.IndexByName(ctx, n)
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&sb, "%s %s %v %q arr=%v ff=%d pad=%v row=%v page=%v dis=%v %s\n", x.Name, x.Type, x.KeyColumns,
				x.JSONPaths, x.OptimizeForArraySearch, x.FillFactor, x.IsPadded, x.AllowRowLocks, x.AllowPageLocks,
				x.IsDisabled, x.DataCompression())
		}
		return sb.String()
	}
	before := facts()
	t.Logf("source:\n%s", before)
	if !strings.Contains(before, `"$.items"`) || !strings.Contains(before, "é") || !strings.Contains(before, "PAGE") {
		t.Fatalf("the source indexes were not read whole:\n%s", before)
	}

	recreate := NewScripter(d, ScriptOptions{Verb: ScriptDropAndCreate})
	for _, n := range names {
		script, err := recreate.ScriptIndex(ctx, "dbo", "Docs", n)
		if err != nil {
			t.Fatal(err)
		}
		liveRunScript(t, d, ctx, script)
	}
	if after := facts(); after != before {
		t.Errorf("after ScriptIndex DROP + CREATE:\n%s\nwant\n%s", after, before)
	}

	script, err := recreate.ScriptTable(ctx, "dbo", "Docs")
	if err != nil {
		t.Fatal(err)
	}
	liveRunScript(t, d, ctx, script)
	if after := facts(); after != before {
		t.Errorf("after ScriptTable DROP + CREATE:\n%s\nwant\n%s", after, before)
	}

	// The whole-database script reads its tables through the prefetch.
	if script, err = NewScripter(d, ScriptOptions{}).ScriptDatabaseObjects(ctx, ObjectScriptOptions{}); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(script, "CREATE JSON INDEX"); n != len(names) || !strings.Contains(script, "N'$.items'") {
		t.Errorf("ScriptDatabaseObjects has %d CREATE JSON INDEX, want %d with their paths:\n%s", n, len(names), script)
	}

	liveExecIn(t, d, ctx,
		`ALTER DATABASE SCOPED CONFIGURATION SET PREVIEW_FEATURES = ON`,
		`INSERT dbo.Docs (id, a, v) SELECT value, '{}', '[1,2,3]' FROM GENERATE_SERIES(1, 200)`,
		`CREATE TABLE dbo.Vec (id int NOT NULL CONSTRAINT PK_Vec PRIMARY KEY, v vector(3) NOT NULL)`,
		`INSERT dbo.Vec SELECT id, v FROM dbo.Docs`,
		`CREATE VECTOR INDEX vx ON dbo.Vec (v) WITH (METRIC = 'cosine', TYPE = 'diskann')`,
	)
	if s, err := recreate.ScriptIndex(ctx, "dbo", "Vec", "vx"); !errors.Is(err, ErrUnsupported) || s != "" {
		t.Errorf("vector index DROP + CREATE = %q, %v; want ErrUnsupported", s, err)
	}
	if s, err := NewScripter(d, ScriptOptions{}).ScriptTable(ctx, "dbo", "Vec"); err != nil || !strings.Contains(s, "-- VECTOR index [vx]") {
		t.Errorf("vector table script = %q, %v", s, err)
	}
}
