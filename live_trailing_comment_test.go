//go:build livedb

package gosmo

import "testing"

// A filter ending in a -- comment keeps the options written after it: only the
// catalog can tell, since the server runs the shorter statement without error.
func TestLiveFilterTrailingCommentKeepsOptions(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()

	d, drop := liveScratchDB(t, db, ctx, "gosmo_trailcmt")
	defer drop()
	liveExecIn(t, d, ctx, `CREATE TABLE dbo.t (a int NOT NULL, b int NULL)`)
	tbl, err := d.TableByName(ctx, "dbo", "t")
	if err != nil {
		t.Fatalf("TableByName: %v", err)
	}

	if _, err := tbl.CreateIndex(ctx, CreateIndexRequest{Name: "ix", KeyColumns: []IndexColumnDef{{Name: "a"}},
		FilterDefinition: "b > 1 -- big", FillFactor: 70, PadIndex: true, FileGroup: "PRIMARY"}); err != nil {
		t.Fatalf("CreateIndex: %v", err)
	}
	if got := liveScalar(t, d, ctx, `SELECT CONCAT(fill_factor, '|', is_padded, '|', filter_definition) FROM sys.indexes WHERE name = 'ix'`); got != "70|1|([b]>(1))" {
		t.Errorf("index = %s, want 70|1|([b]>(1))", got)
	}

	if _, err := tbl.CreateStatistic(ctx, CreateStatisticRequest{Name: "st", Columns: []string{"a"},
		FilterDefinition: "b > 1 -- big", FullScan: true, NoRecompute: true}); err != nil {
		t.Fatalf("CreateStatistic: %v", err)
	}
	if got := liveScalar(t, d, ctx, `SELECT CONCAT(no_recompute, '|', filter_definition) FROM sys.stats WHERE name = 'st'`); got != "1|([b]>(1))" {
		t.Errorf("statistic = %s, want 1|([b]>(1))", got)
	}
}

// A default ending in a -- comment still creates the table: unclosed, its
// bracket makes the server refuse the statement.
func TestLiveDefaultTrailingComment(t *testing.T) {
	db, ctx, done := liveDB(t)
	t.Cleanup(done)

	d, drop := liveScratchDB(t, db, ctx, "gosmo_trailcmt_def")
	t.Cleanup(drop)
	if _, err := d.CreateTable(ctx, CreateTableRequest{Schema: "dbo", Name: "t", Columns: []ColumnDefinition{
		{Name: "a", DataType: DataTypeInt, DefaultValue: "7 -- lucky"},
		{Name: "b", DataType: DataTypeInt, IsNullable: true},
	}}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}
	liveExecIn(t, d, ctx, `INSERT dbo.t (b) VALUES (1)`)
	if got := liveScalar(t, d, ctx, `SELECT CONCAT(a, '|', b) FROM dbo.t`); got != "7|1" {
		t.Errorf("row = %s, want 7|1", got)
	}
}
