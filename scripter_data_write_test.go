package gosmo_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/radix29/gosmo"
	"github.com/radix29/gosmo/gosmotest"
)

// dataServer holds dbo.t (an identity column and an nvarchar) with n rows.
func dataServer(t *testing.T, n int) *gosmo.Scripter {
	t.Helper()
	f := gosmotest.New(t)
	f.On("HAS_PERMS_BY_NAME(DB_NAME(), 'DATABASE', @p1)", gosmotest.Rows([]any{true}))
	f.On("p.index_id IN (0, 1)", gosmotest.Rows(
		[]any{int64(1), "dbo", "t", int64(n), false, false, false, false, false, false, "", false},
		[]any{int64(2), "dbo", "unwanted", int64(9), false, false, false, false, false, false, "", false}))
	f.On("c.is_column_set = 0", gosmotest.Rows(
		[]any{int64(1), "id", "int", int64(56), false, "sys", "int", true, false, false, ""},
		[]any{int64(1), "v", "nvarchar", int64(231), false, "sys", "nvarchar", false, false, false, ""}))
	f.On("FROM   sys.check_constraints", gosmotest.Rows())
	f.On("FROM   sys.foreign_keys fk", gosmotest.Rows())
	f.On("FROM   sys.triggers tr", gosmotest.Rows())
	rows := make([][]any, n)
	for i := range rows {
		rows[i] = []any{int64(i + 1), []byte{'x', 0}}
	}
	f.On("FROM [dbo].[t]", gosmotest.Rows(rows...))
	return gosmo.NewScripter(f.Server().DatabaseRef("app"), gosmo.DefaultScriptOptions())
}

func onlyT(_, name string) bool { return name == "t" }

func TestWriteTableDataBatches(t *testing.T) {
	var sb strings.Builder
	var rows []int64
	res, err := dataServer(t, 2001).WriteTableData(context.Background(), &sb, gosmo.DataScriptOptions{Select: onlyT,
		Progress: func(p gosmo.DataProgress) { rows = append(rows, p.Rows) }})
	if err != nil {
		t.Fatal(err)
	}
	if want := []int64{0, 1000, 2000, 2001, 2001}; !slices.Equal(rows, want) {
		t.Errorf("progress rows = %v, want %v", rows, want)
	}
	if len(res.Tables) != 1 || res.Rows() != 2001 {
		t.Errorf("result = %+v", res)
	}
	got := sb.String()
	if n := strings.Count(got, "INSERT INTO [dbo].[t] ([id], [v]) VALUES\n("); n != 3 {
		t.Errorf("%d INSERTs, want 3", n)
	}
	if !strings.Contains(got, "(1000, N'x');\nGO\nINSERT INTO") {
		t.Error("the first INSERT does not end at 1,000 rows in its own batch")
	}
	on, off := strings.Index(got, "SET IDENTITY_INSERT [dbo].[t] ON;\nGO\n"), strings.Index(got, "SET IDENTITY_INSERT [dbo].[t] OFF;\nGO\n")
	if on < 0 || off < strings.LastIndex(got, "INSERT INTO") || on > strings.Index(got, "INSERT INTO") {
		t.Errorf("IDENTITY_INSERT at %d and %d does not surround the rows", on, off)
	}
}

func TestWriteTableDataEmptyTable(t *testing.T) {
	var sb strings.Builder
	if _, err := dataServer(t, 0).WriteTableData(context.Background(), &sb, gosmo.DataScriptOptions{Select: onlyT}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sb.String(), "IDENTITY_INSERT") || strings.Contains(sb.String(), "INSERT INTO") {
		t.Errorf("an empty table wrote:\n%s", sb.String())
	}
}

type fullWriter struct{ err error }

func (w fullWriter) Write([]byte) (int, error) { return 0, w.err }

// A writer that fails ends the script with its own error, before the table is
// read to the end.
func TestWriteTableDataStopsOnAWriteError(t *testing.T) {
	full := errors.New("disk full")
	last := int64(0)
	_, err := dataServer(t, 50_000).WriteTableData(context.Background(), fullWriter{full}, gosmo.DataScriptOptions{Select: onlyT,
		Progress: func(p gosmo.DataProgress) { last = p.Rows }})
	if !errors.Is(err, full) {
		t.Fatalf("err = %v, want the writer's", err)
	}
	if last > 10_000 {
		t.Errorf("read %d rows after the writer failed", last)
	}
}
