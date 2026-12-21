package gosmo

import (
	"database/sql/driver"
	"errors"
	"slices"
	"testing"
)

func TestIndexSummariesPreserveColumnNamesAndHiddenFilter(t *testing.T) {
	d := qsRecDB(t, 16, []string{"name", "type", "unique", "disabled", "hypothetical", "filter", "keys", "included"}, [][]driver.Value{
		{"IX", "NONCLUSTERED", true, false, true, nil, `[{"v":"b"},{"v":"a"}]`, `[{"v":"x,y"}]`},
	})
	got, err := d.IndexSummaries(t.Context(), "d]bo", "Orders")
	if err != nil || len(got) != 1 {
		t.Fatalf("IndexSummaries: %v, %v", got, err)
	}
	idx := got[0]
	if idx.Type != IndexTypeNonClustered || !idx.IsUnique || !idx.IsHypothetical || !idx.IsFilterHidden ||
		!slices.Equal(idx.KeyColumns, []string{"b", "a"}) || !slices.Equal(idx.IncludedColumns, []string{"x,y"}) {
		t.Fatalf("index = %+v", idx)
	}
	if args := qsRec.last(t).args; len(args) != 1 || args[0] != "[d]]bo].[Orders]" {
		t.Fatalf("object argument = %v", args)
	}
}

// The UNION's column order decides which value lands in which field. A swap
// would show a foreign key without its referenced table.
func TestKeySummariesScanKindsColumnsAndReference(t *testing.T) {
	d := qsRecDB(t, 16, []string{"name", "kind", "disabled", "cols", "ref_schema", "ref_table"}, [][]driver.Value{
		{"PK_t", string(KeyKindPrimaryKey), false, `[{"v":"id"}]`, nil, nil},
		{"FK_t_p", string(KeyKindForeignKey), true, `[{"v":"a"},{"v":"b"}]`, "dbo", "parent"},
	})
	got, err := d.KeySummaries(t.Context(), "dbo", "t")
	if err != nil || len(got) != 2 {
		t.Fatalf("KeySummaries: %v, %v", got, err)
	}
	if pk := got[0]; pk.Kind != KeyKindPrimaryKey || pk.IsDisabled || !slices.Equal(pk.Columns, []string{"id"}) || pk.ReferencedTable != "" {
		t.Errorf("primary key = %+v", pk)
	}
	if fk := got[1]; fk.Kind != KeyKindForeignKey || !fk.IsDisabled || !slices.Equal(fk.Columns, []string{"a", "b"}) ||
		fk.ReferencedSchema != "dbo" || fk.ReferencedTable != "parent" {
		t.Errorf("foreign key = %+v", fk)
	}
}

// The summary reads filter on OBJECT_ID. An object that is gone must still
// read as not found, not as one without indexes or keys.
func TestSummariesReportAMissingObject(t *testing.T) {
	for _, tc := range []struct {
		name string
		read func(*Database) error
	}{
		{"indexes", func(d *Database) error { _, err := d.IndexSummaries(t.Context(), "dbo", "gone"); return err }},
		{"keys", func(d *Database) error { _, err := d.KeySummaries(t.Context(), "dbo", "gone"); return err }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, exists := range []bool{false, true} {
				d := captureTable(t).db
				captured.reset(cannedRow{match: "OBJECT_ID(@p1) IS NULL THEN 0", cols: []string{"exists"}, row: []driver.Value{exists}})
				err := tc.read(d)
				if !exists && !errors.Is(err, ErrNotFound) {
					t.Errorf("missing object: err = %v, want ErrNotFound", err)
				}
				if exists && err != nil {
					t.Errorf("object with no rows: err = %v, want nil", err)
				}
			}
		})
	}
}

// Warehouse rejects FOR JSON inside UNION, so its keys come from two reads
// that keep the SQL Server order: key indexes first, then foreign keys.
func TestKeySummariesOnFabricReadEachKindSeparately(t *testing.T) {
	d := captureTable(t).db
	d.server.fabricDW = true
	cols := []string{"name", "kind", "disabled", "cols", "ref_schema", "ref_table", "grp", "ord"}
	captured.reset(
		cannedRow{match: "FROM   sys.indexes i", cols: cols, row: []driver.Value{"PK_t", string(KeyKindPrimaryKey), false, `[{"v":"id"}]`, nil, nil, int64(0), int64(1)}},
		cannedRow{match: "FROM   sys.foreign_keys fk", cols: cols, row: []driver.Value{"FK_t", string(KeyKindForeignKey), false, `[{"v":"p"}]`, "dbo", "parent", int64(1), int64(0)}},
	)
	got, err := d.KeySummaries(t.Context(), "dbo", "t")
	if err != nil || len(got) != 2 || got[0].Name != "PK_t" || got[1].Name != "FK_t" || got[1].ReferencedTable != "parent" {
		t.Fatalf("KeySummaries = %+v, %v", got, err)
	}
	if captured.count("UNION") != 0 || captured.count("OBJECT_ID(@p1)") != 2 {
		t.Errorf("Warehouse keys must be two reads without UNION")
	}
}
