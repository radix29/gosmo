package gosmo

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
)

// lengthPanicRows is a one-column, one-row set whose ColumnTypeLength panics
// with panicWith, as go-mssqldb's makeGoLangTypeLength does for a CLR
// user-defined type it does not know.
type lengthPanicRows struct {
	panicWith any
	done      bool
}

func (r *lengthPanicRows) Columns() []string { return []string{"shape"} }
func (r *lengthPanicRows) Close() error      { return nil }
func (r *lengthPanicRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = []byte{1, 2}
	return nil
}
func (r *lengthPanicRows) ColumnTypeLength(int) (int64, bool) {
	if r.panicWith != nil {
		panic(r.panicWith)
	}
	return 0, false
}

type lengthPanicConn struct{ panicWith any }

func (c lengthPanicConn) Prepare(string) (driver.Stmt, error) { return nil, errors.ErrUnsupported }
func (c lengthPanicConn) Close() error                        { return nil }
func (c lengthPanicConn) Begin() (driver.Tx, error)           { return nil, errors.ErrUnsupported }
func (c lengthPanicConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return &lengthPanicRows{panicWith: c.panicWith}, nil
}

type lengthPanicConnector struct{ panicWith any }

func (c lengthPanicConnector) Connect(context.Context) (driver.Conn, error) {
	return lengthPanicConn(c), nil
}
func (c lengthPanicConnector) Driver() driver.Driver { return nil }

var (
	_ driver.QueryerContext       = lengthPanicConn{}
	_ driver.RowsColumnTypeLength = (*lengthPanicRows)(nil)
	_ driver.Connector            = lengthPanicConnector{}
)

func queryLengthPanic(t *testing.T, panicWith any) *sql.Rows {
	t.Helper()
	db := sql.OpenDB(lengthPanicConnector{panicWith: panicWith})
	t.Cleanup(func() { db.Close() })
	rows, err := db.QueryContext(context.Background(), "SELECT shape FROM dbo.Shapes")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rows.Close() })
	return rows
}

// A CLR UDT column's driver panic comes back as an ErrUnsupported error
// naming the type, and the set can still be read and closed after it.
func TestColumnTypesTurnsTheDriverUDTPanicIntoAnError(t *testing.T) {
	rows := queryLengthPanic(t, "not implemented makeGoLangTypeLength for user defined type Point")

	cts, err := ColumnTypes(rows)
	if cts != nil || !errors.Is(err, ErrUnsupported) {
		t.Fatalf("ColumnTypes = %v, %v; want nil and an ErrUnsupported error", cts, err)
	}
	for _, want := range []string{"gosmo: describe result columns: ", "(Point)", "CAST(col AS varbinary(max))"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if strings.Count(err.Error(), "gosmo: ") != 1 {
		t.Errorf("error %q carries the prefix more than once", err)
	}

	n := 0
	for rows.Next() {
		n++
	}
	if err := rows.Err(); err != nil || n != 1 {
		t.Errorf("after the error: %d rows, err %v; want 1 row, nil", n, err)
	}
	if err := rows.Close(); err != nil {
		t.Errorf("Close after the error = %v", err)
	}
}

// The driver's other makeGoLangTypeLength panic (an unknown type id) is an
// error too, carrying the driver's text.
func TestColumnTypesTurnsTheDriverTypeIDPanicIntoAnError(t *testing.T) {
	rows := queryLengthPanic(t, "not implemented makeGoLangTypeLength for type 99")
	if _, err := ColumnTypes(rows); !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "for type 99") {
		t.Fatalf("ColumnTypes error = %v; want ErrUnsupported naming type 99", err)
	}
}

// Any panic that is not the driver's length panic is not swallowed.
func TestColumnTypesReRaisesOtherPanics(t *testing.T) {
	for _, p := range []any{"index out of range", errors.New("not implemented makeGoLangTypeLength")} {
		rows := queryLengthPanic(t, p)
		func() {
			defer func() {
				if r := recover(); r != p {
					t.Errorf("panic %v: recovered %v, want it re-raised", p, r)
				}
			}()
			_, _ = ColumnTypes(rows)
		}()
	}
}

func TestColumnTypesPassesThroughWithoutAPanic(t *testing.T) {
	rows := queryLengthPanic(t, nil)
	cts, err := ColumnTypes(rows)
	if err != nil || len(cts) != 1 || cts[0].Name() != "shape" {
		t.Fatalf("ColumnTypes = %v, %v; want the one column", cts, err)
	}
}
