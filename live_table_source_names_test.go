//go:build livedb

// Live verification of TableSourceNames.
//
//	go test -tags livedb . -run TestLiveTableSourceNames -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// Creates and drops its own throwaway database; touches nothing else.
package gosmo

import (
	"slices"
	"testing"
)

// TestLiveTableSourceNames pins the kinds Catalog leaves out: a synonym, a
// queue, a sys view and, in master, a shipped table.
func TestLiveTableSourceNames(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()
	d, drop := liveScratchDB(t, db, ctx, "gosmo_sourcenames_live")
	defer drop()
	liveExecIn(t, d, ctx, `CREATE SCHEMA s`, `CREATE TABLE s.t (a int)`, `CREATE VIEW dbo.v AS SELECT a FROM s.t`,
		`CREATE SYNONYM dbo.syn FOR s.t`, `CREATE QUEUE dbo.q`,
		`CREATE FUNCTION dbo.f() RETURNS TABLE AS RETURN SELECT 1 a`)

	names, err := d.TableSourceNames(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []CatalogName{{"s", "t"}, {"dbo", "v"}, {"dbo", "syn"}, {"dbo", "q"},
		{"sys", "tables"}, {"sys", "sysobjects"}, {"INFORMATION_SCHEMA", "TABLES"}} {
		if !slices.Contains(names, want) {
			t.Errorf("%v is missing", want)
		}
	}
	if slices.Contains(names, CatalogName{"dbo", "f"}) {
		t.Error("a function is listed")
	}
	master, err := d.server.DatabaseRef("master").TableSourceNames(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(master, CatalogName{"dbo", "spt_values"}) {
		t.Error("master's spt_values is missing")
	}
}
