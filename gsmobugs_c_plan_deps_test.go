//go:build livedb && (gsmobugs || gsmobugs_c)

// GSMO-24 (ActualPlan keeps an ordinary result named like the showplan
// column) and GSMO-25 (Dependencies resolves a caller-dependent EXEC to a
// table).
package gosmo

import (
	"bytes"
	"database/sql"
	"encoding/xml"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

const gsmocShowplanNS = "http://schemas.microsoft.com/sqlserver/2004/07/showplan"

// gsmocIsShowplan is the oracle for GSMO-24: the value is an XML document
// whose root is ShowPlanXML in the showplan namespace.
func gsmocIsShowplan(s string) bool {
	dec := xml.NewDecoder(bytes.NewReader([]byte(s)))
	for {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		if se, ok := tok.(xml.StartElement); ok {
			return se.Name.Local == "ShowPlanXML" && se.Name.Space == gsmocShowplanNS
		}
	}
}

// TestGSMO24_ActualPlanKeepsOnlyShowplanDocuments: a result set that only
// borrows the showplan column's alias is not a plan; ExecutionPlan.All holds
// the real Showplan XML documents only, one per executed statement.
func TestGSMO24_ActualPlanKeepsOnlyShowplanDocuments(t *testing.T) {
	db, ctx, d := gsmocSetup(t, time.Minute)
	alias := QuoteName(ShowplanColumn)
	// oracle counts the Showplan XML documents the server returns for sqlText
	// under SET STATISTICS XML ON, on a raw session, by parsing every value.
	oracle := func(sqlText string) int {
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := conn.ExecContext(ctx, "SET STATISTICS XML ON"); err != nil {
			t.Fatal(err)
		}
		defer conn.ExecContext(ctx, "SET STATISTICS XML OFF")
		rows, err := conn.QueryContext(ctx, sqlText)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		n := 0
		for {
			cols, _ := rows.Columns()
			for rows.Next() {
				vals := make([]sql.NullString, len(cols))
				ptrs := make([]any, len(cols))
				for i := range vals {
					ptrs[i] = &vals[i]
				}
				if err := rows.Scan(ptrs...); err != nil {
					t.Fatal(err)
				}
				for _, v := range vals {
					if gsmocIsShowplan(v.String) {
						n++
					}
				}
			}
			if !rows.NextResultSet() {
				break
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return n
	}
	const table = "SELECT COUNT_BIG(*) AS n FROM sys.objects"
	for _, c := range []struct {
		name string
		sql  string
	}{
		{"ordinary row with the alias (the report's repro)", "SELECT N'ordinary result' AS " + alias},
		{"ordinary row with the alias, from a table", "SELECT TOP (1) N'ordinary result' AS " + alias + " FROM sys.objects"},
		{"real plan then ordinary row", table + "; SELECT N'ordinary result' AS " + alias},
		{"control: real plan only", table},
	} {
		t.Run(c.name, func(t *testing.T) {
			wantPlans := oracle(c.sql)
			p, err := d.ActualPlan(ctx, c.sql)
			if wantPlans == 0 {
				if err == nil {
					t.Errorf("GSMO-24: the server returned no Showplan XML, but ActualPlan succeeded with %d documents %.60q", len(p.All), p.All)
				}
				return
			}
			if err != nil {
				t.Fatalf("ActualPlan: %v", err)
			}
			var bad []string
			for _, doc := range p.All {
				if !gsmocIsShowplan(doc) {
					bad = append(bad, fmt.Sprintf("%.60q", doc))
				}
			}
			if len(bad) > 0 || len(p.All) != wantPlans || !gsmocIsShowplan(p.XML) {
				t.Errorf("GSMO-24: ActualPlan returned %d documents (non-showplan: %v; XML is showplan: %v), want %d Showplan XML documents",
					len(p.All), bad, gsmocIsShowplan(p.XML), wantPlans)
			}
		})
	}
	t.Run("control: an SQL error still propagates", func(t *testing.T) {
		if _, err := d.ActualPlan(ctx, "SELECT N'x' AS "+alias+"; SELECT 1/0 AS boom"); err == nil {
			t.Error("ActualPlan over a failing batch returned no error")
		}
	})
}

// TestGSMO25_DependenciesIgnoresTableForCallerDependentExec: EXEC of an
// unqualified name whose only match is a table is not an edge to that table
// (the server fails it with 2812), and a table of the same name in the
// module's schema must not hide the dbo procedure EXEC really runs.
func TestGSMO25_DependenciesIgnoresTableForCallerDependentExec(t *testing.T) {
	db, ctx, d := gsmocSetup(t, 2*time.Minute)
	s := gsmocSchema(t, ctx, db, "dep")
	qs := QuoteName(s)
	onlyTable := gsmoName("c_tbl")
	shadowed := gsmoName("c_shadow")
	dboProc := "[dbo]." + QuoteName(shadowed)
	t.Cleanup(func() { db.Exec("IF OBJECT_ID(N'" + dboProc + "', 'P') IS NOT NULL DROP PROCEDURE " + dboProc) })
	gsmoExec(t, ctx, db,
		"CREATE TABLE "+qs+"."+QuoteName(onlyTable)+" (a int)",
		"CREATE TABLE "+qs+"."+QuoteName(shadowed)+" (a int)",
		"CREATE PROCEDURE "+dboProc+" AS SELECT 42 AS answer",
		"CREATE PROCEDURE "+qs+".target AS SELECT 1 AS one",
		"CREATE PROCEDURE "+qs+".p_only_table AS EXEC "+QuoteName(onlyTable),
		"CREATE PROCEDURE "+qs+".p_shadowed AS EXEC "+QuoteName(shadowed),
		"CREATE PROCEDURE "+qs+".p_valid AS EXEC target",
		"CREATE PROCEDURE "+qs+".p_select AS SELECT a FROM "+qs+"."+QuoteName(onlyTable),
	)

	// Oracle 1: the catalog did not bind the reference, it is caller-dependent.
	unbound := gsmoCount(t, ctx, db, `SELECT COUNT_BIG(*) FROM sys.sql_expression_dependencies
WHERE referencing_id = OBJECT_ID(@p1) AND referenced_id IS NULL AND is_caller_dependent = 1`, s+".p_only_table")
	if unbound != 1 {
		t.Fatalf("fixture: p_only_table has %d unbound caller-dependent references, want 1", unbound)
	}
	// Oracle 2: what EXEC actually runs.
	_, err := db.ExecContext(ctx, "EXEC "+qs+".p_only_table")
	if se, ok := AsSQLError(err); !ok || se.Number != 2812 {
		t.Fatalf("fixture: EXEC p_only_table = %v, want Msg 2812", err)
	}
	var answer int
	shadowRuns := db.QueryRowContext(ctx, "EXEC "+qs+".p_shadowed").Scan(&answer) == nil && answer == 42

	edges := func(proc string) []string {
		deps, err := d.Dependencies(ctx, s, proc)
		if err != nil {
			t.Fatalf("Dependencies %s: %v", proc, err)
		}
		var out []string
		for _, e := range deps {
			out = append(out, e.Schema+"."+e.Name+":"+e.TypeDesc)
		}
		return out
	}
	if got := edges("p_only_table"); slices.ContainsFunc(got, func(e string) bool { return strings.HasSuffix(e, ":USER_TABLE") }) {
		t.Errorf("GSMO-25: Dependencies(p_only_table) = %v; EXEC %s fails with 2812, want no USER_TABLE edge", got, onlyTable)
	}
	if shadowRuns {
		want := "dbo." + shadowed + ":SQL_STORED_PROCEDURE"
		if got := edges("p_shadowed"); !slices.Equal(got, []string{want}) {
			t.Errorf("GSMO-25: Dependencies(p_shadowed) = %v; EXEC runs dbo.%s, want [%s]", got, shadowed, want)
		}
	} else {
		t.Logf("GSMO-25: EXEC p_shadowed did not run dbo.%s on this server; two-schema case not asserted", shadowed)
	}
	if got, want := edges("p_valid"), []string{s + ".target:SQL_STORED_PROCEDURE"}; !slices.Equal(got, want) {
		t.Errorf("control: Dependencies(p_valid) = %v, want %v", got, want)
	}
	if got, want := edges("p_select"), []string{s + "." + onlyTable + ":USER_TABLE"}; !slices.Equal(got, want) {
		t.Errorf("control: Dependencies(p_select) = %v, want %v", got, want)
	}
}
