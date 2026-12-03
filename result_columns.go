package gosmo

import (
	"database/sql"
	"fmt"
	"strings"
)

// ColumnTypes is rows.ColumnTypes for a go-mssqldb result set, with the
// driver's panic on a column it cannot describe turned into an error.
//
// go-mssqldb (v1.12.0) panics in ColumnTypeLength for a CLR user-defined type
// other than hierarchyid, geometry and geography — a user's own dbo.Point —
// and database/sql asks every column's length eagerly, so one such column
// panics the whole call and no other column's type can be had. The error
// wraps ErrUnsupported and names the type, with the two ways to select the
// column that the driver can describe. Any other panic is re-raised.
//
// The panic leaves rows usable: database/sql releases its locks in defers,
// so the set can still be drained with Next and closed.
func ColumnTypes(rows *sql.Rows) ([]*sql.ColumnType, error) {
	cts, err := columnTypes(rows)
	if err != nil {
		return nil, fmt.Errorf("gosmo: describe result columns: %w", err)
	}
	return cts, nil
}

// driverLengthPanic prefixes both of go-mssqldb's makeGoLangTypeLength panics:
// "… for user defined type <name>" and "… for type <id>".
const (
	driverLengthPanic    = "not implemented makeGoLangTypeLength"
	driverUDTLengthPanic = driverLengthPanic + " for user defined type "
)

// columnTypes is ColumnTypes without the prefix, for a caller that names its
// own operation (Statistic.Histogram).
func columnTypes(rows *sql.Rows) (cts []*sql.ColumnType, err error) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		msg, ok := r.(string)
		if !ok || !strings.HasPrefix(msg, driverLengthPanic) {
			panic(r)
		}
		cts = nil
		if name, ok := strings.CutPrefix(msg, driverUDTLengthPanic); ok {
			err = unsupportedf("a column is a CLR user-defined type (%s) the driver cannot describe; select it as CAST(col AS varbinary(max)) or col.ToString()", name)
			return
		}
		err = unsupportedf("a column's type is one the driver cannot describe (%s)", msg)
	}()
	return rows.ColumnTypes()
}
