//go:build livedb

// Live verification of NamedObjects and StatisticNames.
//
//	go test -tags livedb . -run 'TestLiveNamedObjects|TestLiveStatisticNames' -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// Each creates and drops its own throwaway database; touches nothing else.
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
		`CREATE SYNONYM dbo.Syn FOR s.H`,
		`ALTER INDEX IX_c ON dbo.P DISABLE`,
		`DISABLE TRIGGER s.tr_H ON s.H`,
		`DISABLE TRIGGER ddl_t ON DATABASE`)
	got, err := d.NamedObjects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []CatalogNamedObject{
		{Kind: CatalogDatabaseTrigger, Name: "ddl_t", Disabled: true},
		{Kind: CatalogSynonym, Schema: "dbo", Name: "Syn"},
		{Kind: CatalogIndex, Schema: "dbo", Parent: "P", Name: "IX_c", IndexType: IndexTypeNonClustered, Disabled: true},
		{Kind: CatalogIndex, Schema: "dbo", Parent: "P", Name: "PK_P", Constraint: true, IndexType: IndexTypeClustered},
		{Kind: CatalogIndex, Schema: "dbo", Parent: "P", Name: "UQ_P", Constraint: true, IndexType: IndexTypeNonClustered},
		{Kind: CatalogSequence, Schema: "s", Name: "Seq"},
		{Kind: CatalogTrigger, Schema: "s", Parent: "H", Name: "tr_H", Disabled: true},
		{Kind: CatalogIndex, Schema: "s", Parent: "V", Name: "IX_V", IndexType: IndexTypeClustered},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// Index is read off auto_created and user_created: the server must agree, by
// refusing to drop those and taking the rest.
func TestLiveStatisticNames(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()
	d, drop := liveScratchDB(t, db, ctx, "gosmo_statistic_names_live")
	defer drop()
	liveExecIn(t, d, ctx, `CREATE SCHEMA s`,
		`CREATE TABLE s.T (a int NOT NULL CONSTRAINT PK_T PRIMARY KEY, b int, c int, d int, INDEX IX_c (c))`,
		`CREATE STATISTICS st_b ON s.T (b)`,
		`INSERT s.T VALUES (1, 1, 1, 1), (2, 2, 2, 2)`,
		`DECLARE @n int; SELECT @n = COUNT(*) FROM s.T WHERE d = 1 OPTION (RECOMPILE)`)
	got, err := d.StatisticNames(ctx)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, st := range got {
		if st.Schema != "s" || st.Parent != "T" {
			t.Errorf("unexpected %+v", st)
		}
		switch {
		case st.Index:
			kinds["index"]++
		case st.AutoCreated:
			kinds["auto"]++
		default:
			kinds["user"]++
		}
		_, err := d.exec(ctx, "DROP STATISTICS s.T."+QuoteName(st.Name))
		if (err != nil) != st.Index {
			t.Errorf("%+v: DROP STATISTICS answered %v", st, err)
		}
	}
	if kinds["index"] != 2 || kinds["auto"] != 1 || kinds["user"] != 1 {
		t.Errorf("got %+v", got)
	}
}
