package gosmo

import (
	"errors"
	"testing"
)

func TestBulkOptionsDriverMapping(t *testing.T) {
	got := BulkOptions{
		CheckConstraints:  true,
		FireTriggers:      true,
		KeepNulls:         true,
		TableLock:         true,
		RowsPerBatch:      100,
		KilobytesPerBatch: 64,
		Order:             []string{"id ASC"},
	}.driverOptions()

	if !got.CheckConstraints || !got.FireTriggers || !got.KeepNulls {
		t.Errorf("constraint/trigger/nulls flags not mapped: %+v", got)
	}
	if !got.Tablock {
		t.Error("TableLock should map to driver Tablock")
	}
	if got.RowsPerBatch != 100 || got.KilobytesPerBatch != 64 {
		t.Errorf("batch sizes = %d/%d, want 100/64", got.RowsPerBatch, got.KilobytesPerBatch)
	}
	if len(got.Order) != 1 || got.Order[0] != "id ASC" {
		t.Errorf("Order = %v, want [id ASC]", got.Order)
	}
}

func TestBulkOptionsZeroValue(t *testing.T) {
	got := BulkOptions{}.driverOptions()
	if got.CheckConstraints || got.FireTriggers || got.KeepNulls || got.Tablock {
		t.Errorf("zero BulkOptions should map to all-false, got %+v", got)
	}
	if got.RowsPerBatch != 0 || got.KilobytesPerBatch != 0 || got.Order != nil {
		t.Errorf("zero BulkOptions should leave batch/order unset, got %+v", got)
	}
}

func TestSliceRows(t *testing.T) {
	in := [][]any{{1, "a"}, {2, "b"}, {3, "c"}}
	var out [][]any
	for row, err := range SliceRows(in) {
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		out = append(out, row)
	}
	if len(out) != 3 {
		t.Fatalf("got %d rows, want 3", len(out))
	}
	if out[1][1] != "b" {
		t.Errorf("out[1][1] = %v, want b", out[1][1])
	}
}

func TestSliceRowsEarlyStop(t *testing.T) {
	in := [][]any{{1}, {2}, {3}}
	count := 0
	for range SliceRows(in) {
		count++
		break // consumer stops early; the adapter must honour it
	}
	if count != 1 {
		t.Errorf("iterated %d times, want 1 (early break)", count)
	}
}

// The destination guards run before any connection is acquired, so they are
// reachable on a zero-value Database.

func TestBulkInsertRejectsEmptyTable(t *testing.T) {
	d := &Database{}
	if _, err := d.BulkInsert(t.Context(), BulkCopy{Columns: []string{"a"}}, SliceRows(nil)); err == nil {
		t.Fatal("want error when Table is empty, got nil")
	}
}

func TestBulkInsertRejectsNoColumns(t *testing.T) {
	d := &Database{}
	if _, err := d.BulkInsert(t.Context(), BulkCopy{Table: "t"}, SliceRows(nil)); err == nil {
		t.Fatal("want error when Columns is empty, got nil")
	}
}

// A bulk load has no T-SQL form, so under WithScript there is nothing to
// collect — and before T22 it loaded the rows anyway, so a caller asking for
// a script got a write. It refuses before reaching for a connection, which a
// zero-value Database does not have.
func TestBulkInsertRefusesUnderWithScript(t *testing.T) {
	ctx, c := WithScript(t.Context())
	d := &Database{Name: "app"}
	n, err := d.BulkInsert(ctx, BulkCopy{Schema: "dbo", Table: "t", Columns: []string{"a"}}, SliceRows([][]any{{1}}))
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("BulkInsert under WithScript = %v, want an ErrUnsupported error", err)
	}
	if n != 0 || c.Len() != 0 {
		t.Errorf("BulkInsert under WithScript copied %d rows and collected %v, want neither", n, c.Entries())
	}
	bc := BulkCopy{Schema: "dbo", Table: "t", Columns: []string{"a"}}
	if _, err := d.PrepareBulkInsert(ctx, bc); !errors.Is(err, ErrUnsupported) {
		t.Errorf("PrepareBulkInsert under WithScript = %v, want an ErrUnsupported error", err)
	}
	l := &BulkLoader{db: d, bc: bc, target: "[dbo].[t]", cols: []BulkColumn{{Name: "a"}}}
	if _, err := l.Load(ctx, SliceRows([][]any{{1}})); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Load under WithScript = %v, want an ErrUnsupported error", err)
	}
}

// The same on a session the caller holds, and what hands one out: refused before
// either is reached.
func TestSessionLoadsRefuse(t *testing.T) {
	ctx, _ := WithScript(t.Context())
	d := &Database{Name: "app"}
	temp := BulkCopy{Table: "#t", Columns: []string{"a"}}
	if _, err := BulkInsertOn(ctx, nil, temp, SliceRows(nil)); !errors.Is(err, ErrUnsupported) {
		t.Errorf("BulkInsertOn under WithScript = %v, want an ErrUnsupported error", err)
	}
	if err := d.InSession(ctx, nil); !errors.Is(err, ErrUnsupported) {
		t.Errorf("InSession under WithScript = %v, want an ErrUnsupported error", err)
	}
	if _, err := BulkInsertOn(t.Context(), nil, BulkCopy{Table: "t", Columns: []string{"a"}}, nil); !errors.Is(err, ErrSchemaRequired) {
		t.Errorf("BulkInsertOn without a schema = %v, want ErrSchemaRequired", err)
	}
	// Its session would not have the table.
	if _, err := d.BulkInsert(t.Context(), temp, nil); !errors.Is(err, ErrSchemaRequired) {
		t.Errorf("BulkInsert into a temporary table = %v, want ErrSchemaRequired", err)
	}
}

// The catalog's own spelling wins, and only the pseudocolumns of a graph table
// stand for a column with another name.
func TestIsGraphColumn(t *testing.T) {
	const id = "0123456789ABCDEF0123456789ABCDEF"
	for _, c := range []struct {
		column, pseudo string
		want           bool
	}{
		{"$node_id_" + id, "$node_id", true},
		{"$edge_id_" + id, "$edge_id", true},
		{"$from_id_" + id, "$from_id", true},
		{"$to_id_" + id, "$to_id", true},
		{"$to_id_" + id, "$from_id", false},
		{"$node_id_" + id[1:], "$node_id", false},
		{"$node_id_" + id[1:] + "x", "$node_id", false},
		{"graph_id_" + id, "graph_id", false},
	} {
		if got := isGraphColumn(c.column, c.pseudo); got != c.want {
			t.Errorf("isGraphColumn(%q, %q) = %v", c.column, c.pseudo, got)
		}
	}
}
