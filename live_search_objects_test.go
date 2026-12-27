//go:build livedb

// Live verification of Database.SearchObjects: every family it searches, in
// a case-sensitive database.
//
//	go test -tags livedb . -run TestLiveSearchObjects -v -livedb '<dsn>'
package gosmo

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLiveSearchObjects(t *testing.T) {
	db, ctx, done := liveDBTimeout(t, 2*time.Minute)
	t.Cleanup(done)
	d, drop := liveScratchDBCollated(t, db, ctx, "gosmo_search_objects_live", "Latin1_General_CS_AS")
	t.Cleanup(drop)
	liveCLRAssembly(t, db, ctx, d, "w7clr")
	liveExecIn(t, d, ctx,
		"CREATE SCHEMA Sales",
		"CREATE TABLE Sales.FindTable (id int CONSTRAINT DF_FindInline DEFAULT 1, FindCol int, find_1 int)",
		"CREATE VIEW Sales.FindView AS SELECT FindCol FROM Sales.FindTable",
		"CREATE TRIGGER Sales.FindTrigger ON Sales.FindTable AFTER INSERT AS SELECT 'needle_1'",
		"CREATE TRIGGER Sales.FindViewTrigger ON Sales.FindView INSTEAD OF INSERT AS SELECT 1",
		"CREATE PROCEDURE Sales.FindProc AS SELECT 'NEEDLE_1'",
		"CREATE PROCEDURE Sales.FindOther AS SELECT 'needlex1'",
		"CREATE FUNCTION Sales.FindScalar() RETURNS int AS BEGIN RETURN 1 END",
		"CREATE FUNCTION Sales.FindInlineFn() RETURNS TABLE AS RETURN SELECT 1 AS a",
		"CREATE FUNCTION Sales.FindMulti() RETURNS @t TABLE (a int) AS BEGIN RETURN END",
		"CREATE SEQUENCE Sales.FindSequence AS int",
		"CREATE SYNONYM Sales.FindSynonym FOR Sales.FindTable",
		"CREATE TYPE Sales.FindAlias FROM int",
		"CREATE TYPE Sales.FindTableType AS TABLE (a int)",
		"CREATE TYPE Sales.FindClrType EXTERNAL NAME w7clr.W7Point",
		"CREATE RULE Sales.FindRule AS @x > 0",
		"CREATE DEFAULT Sales.FindDefault AS 1",
		"CREATE FUNCTION Sales.FindClrFn(@x int) RETURNS int AS EXTERNAL NAME w7clr.W7Clr.Twice",
		"CREATE FUNCTION Sales.FindClrTvf(@c int) RETURNS TABLE (n int) AS EXTERNAL NAME w7clr.W7Clr.Seq",
		"CREATE PROCEDURE Sales.FindClrProc @x int, @s nvarchar(20), @y int OUTPUT AS EXTERNAL NAME w7clr.W7Clr.Echo",
		"CREATE TRIGGER Sales.FindClrTrigger ON Sales.FindTable AFTER DELETE AS EXTERNAL NAME w7clr.W7Clr.Noop",
	)
	want := []string{
		"FindAlias ALIAS_TYPE", "FindClrFn CLR_SCALAR_FUNCTION", "FindClrProc CLR_STORED_PROCEDURE",
		"FindClrTrigger CLR_TRIGGER kind " + TableKindUser.String() + " on Sales.FindTable USER_TABLE", "FindClrTvf CLR_TABLE_VALUED_FUNCTION",
		"FindClrType CLR_TYPE", "FindDefault DEFAULT_CONSTRAINT", "FindInlineFn SQL_INLINE_TABLE_VALUED_FUNCTION",
		"FindMulti SQL_TABLE_VALUED_FUNCTION", "FindOther SQL_STORED_PROCEDURE", "FindProc SQL_STORED_PROCEDURE",
		"FindRule RULE", "FindScalar SQL_SCALAR_FUNCTION", "FindSequence SEQUENCE_OBJECT", "FindSynonym SYNONYM",
		"FindTable USER_TABLE kind " + TableKindUser.String(), "FindTableType TABLE_TYPE",
		"FindTrigger SQL_TRIGGER kind " + TableKindUser.String() + " on Sales.FindTable USER_TABLE", "FindView VIEW",
		"FindViewTrigger SQL_TRIGGER on Sales.FindView VIEW",
	}
	find := func(s ObjectSearch) []string {
		t.Helper()
		found, err := d.SearchObjects(ctx, s)
		if err != nil {
			t.Fatalf("SearchObjects(%+v): %v", s, err)
		}
		var out []string
		for _, m := range found {
			if m.Schema != "Sales" {
				t.Errorf("SearchObjects(%+v) found %s.%s", s, m.Schema, m.Name)
			}
			if isType := strings.HasSuffix(m.TypeDesc, "_TYPE"); isType != (m.Type == "") {
				t.Errorf("%s has type %q", m.Name, m.Type)
			}
			line := m.Name + " " + m.TypeDesc
			if m.TableKind != TableKindAll {
				line += fmt.Sprintf(" kind %v", m.TableKind)
			}
			if m.ParentName != "" {
				line += " on " + m.ParentSchema + "." + m.ParentName + " " + m.ParentTypeDesc
			}
			if m.Column != "" {
				line += " column " + m.Column
			}
			out = append(out, line)
		}
		return out
	}
	for _, text := range []string{"FIND", "sales.find"} {
		got := find(ObjectSearch{Text: text})
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("SearchObjects(%s) =\n%q\nwant\n%q", text, got, want)
		}
	}
	// The exact name first, then the ones it starts.
	if got := find(ObjectSearch{Text: "findtable", Limit: 2}); !slices.Equal(got, []string{want[15], want[16]}) {
		t.Errorf("SearchObjects(findtable, 2) = %q", got)
	}
	if got := find(ObjectSearch{Text: "FIND_1", In: SearchColumnNames}); !slices.Equal(got, []string{want[15] + " column find_1"}) {
		t.Errorf("columns FIND_1 = %q", got)
	}
	if got := find(ObjectSearch{Text: "findcol", In: SearchColumnNames}); !slices.Equal(got,
		[]string{want[15] + " column FindCol", "FindView VIEW column FindCol"}) {
		t.Errorf("columns findcol = %q", got)
	}
	if got := find(ObjectSearch{Text: "Needle_1", In: SearchModuleText}); !slices.Equal(got,
		[]string{"FindProc SQL_STORED_PROCEDURE", want[17]}) {
		t.Errorf("module text Needle_1 = %q", got)
	}

	if d.atLeast(SQLServer2017) {
		liveExecIn(t, d, ctx, "CREATE TABLE Sales.GraphNode (id int) AS NODE",
			"CREATE TRIGGER Sales.GraphTrigger ON Sales.GraphNode AFTER INSERT AS SELECT 1")
		if got := find(ObjectSearch{Text: "Graph"}); !slices.Equal(got, []string{
			"GraphNode USER_TABLE kind " + TableKindGraph.String(),
			"GraphTrigger SQL_TRIGGER kind " + TableKindGraph.String() + " on Sales.GraphNode USER_TABLE"}) {
			t.Errorf("SearchObjects(Graph) = %q", got)
		}
	}

	// msdb is mostly shipped objects: only the ones a listing returns appear.
	msdb, err := d.Server().DatabaseByName(ctx, "msdb")
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := msdb.SearchObjects(ctx, ObjectSearch{Text: "sysjobs"})
	if err != nil || !slices.ContainsFunc(jobs, func(m *ObjectMatch) bool {
		return m.Name == "sysjobs" && m.TableKind == TableKindSystem
	}) || slices.ContainsFunc(jobs, func(m *ObjectMatch) bool { return m.TypeDesc == "VIEW" }) {
		t.Errorf("msdb sysjobs = %+v, %v; want the system table and no shipped view", jobs, err)
	}
}
