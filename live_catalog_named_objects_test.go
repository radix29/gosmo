//go:build livedb

// Live verification of NamedObjects.
//
//	go test -tags livedb . -run TestLiveNamedObjects -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// Creates and drops its own throwaway database; touches nothing else.
package gosmo

import (
	"slices"
	"testing"
)

func TestLiveNamedObjects(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()
	d, drop := liveScratchDB(t, db, ctx, "gosmo_named_objects_live")
	defer drop()
	liveExecIn(t, d, ctx, `CREATE SCHEMA s`,
		`CREATE TABLE dbo.P (a int NOT NULL CONSTRAINT PK_P PRIMARY KEY, b int CONSTRAINT UQ_P UNIQUE, c int, INDEX IX_c (c))`,
		`CREATE TABLE s.H (a int)`, // a heap: its row in sys.indexes has no name
		`CREATE TYPE dbo.tt AS TABLE (a int PRIMARY KEY)`,
		`CREATE VIEW s.V WITH SCHEMABINDING AS SELECT a FROM dbo.P`,
		`CREATE UNIQUE CLUSTERED INDEX IX_V ON s.V (a)`,
		`CREATE TRIGGER s.tr_H ON s.H AFTER INSERT AS RETURN`,
		`CREATE TRIGGER ddl_t ON DATABASE FOR DROP_SYNONYM AS RETURN`,
		`CREATE SEQUENCE s.Seq`,
		`CREATE SYNONYM dbo.Syn FOR s.H`)
	got, err := d.NamedObjects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []CatalogNamedObject{
		{Kind: CatalogDatabaseTrigger, Name: "ddl_t"},
		{Kind: CatalogSynonym, Schema: "dbo", Name: "Syn"},
		{Kind: CatalogIndex, Schema: "dbo", Parent: "P", Name: "IX_c"},
		{Kind: CatalogIndex, Schema: "dbo", Parent: "P", Name: "PK_P", Constraint: true},
		{Kind: CatalogIndex, Schema: "dbo", Parent: "P", Name: "UQ_P", Constraint: true},
		{Kind: CatalogSequence, Schema: "s", Name: "Seq"},
		{Kind: CatalogTrigger, Schema: "s", Parent: "H", Name: "tr_H"},
		{Kind: CatalogIndex, Schema: "s", Parent: "V", Name: "IX_V"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}
