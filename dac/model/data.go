package model

import (
	"errors"
	"fmt"
	"strings"
)

// DataColumn is a column that is in the row data of a BACPAC, with its alias type
// resolved. It converts to a bcp.Column.
type DataColumn struct {
	Name             string
	Type             string // of the server, in lower case, such as "varchar"
	Length           int
	IsMax            bool
	Precision, Scale int
	Nullable         bool
}

// DataColumns is the columns of a table that are in the row data, in its order.
// Left out are computed columns, and sparse ones when there is a column set: that
// carries them.
func (x *Index) DataColumns(table *Element) ([]DataColumn, error) {
	t, err := View[Table](table)
	if err != nil {
		return nil, err
	}
	hasSet := false
	for _, e := range t.Columns {
		hasSet = hasSet || e.Type == "SqlColumnSet"
	}
	var out []DataColumn
	for _, e := range t.Columns {
		var typ DataType
		nullable := true
		switch e.Type {
		case "SqlComputedColumn":
			continue
		case "SqlColumnSet":
			c, err := View[ColumnSet](e)
			if err != nil {
				return nil, err
			}
			typ = c.TypeSpecifier
		default:
			c, err := View[Column](e)
			if err != nil {
				return nil, err
			}
			if c.IsSparse && hasSet {
				continue
			}
			typ, nullable = c.TypeSpecifier, c.IsNullable
		}
		d, err := x.dataColumn(typ)
		if err != nil {
			return nil, fmt.Errorf("model: column %s: %w", e.Name, err)
		}
		name, err := SplitName(e.Name)
		if err != nil {
			return nil, err
		}
		d.Name, d.Nullable = name[len(name)-1], nullable
		out = append(out, d)
	}
	return out, nil
}

// dataColumn is the type of a column. That of an alias type is the type under
// it; whether NULL is allowed is the column's own.
func (x *Index) dataColumn(t DataType) (DataColumn, error) {
	d := DataColumn{Length: t.Length, IsMax: t.IsMax, Precision: t.Precision, Scale: t.Scale}
	ref := t.Type
	if ref.External == "" {
		var alias *Element
		for _, e := range x.Find(ref) { // a table can have the same name
			if e.Type == "SqlUserDefinedDataType" {
				alias = e
			}
		}
		if alias == nil {
			return d, fmt.Errorf("%w: %s is not an alias type", ErrFormat, ref)
		}
		a, err := View[AliasType](alias)
		if err != nil {
			return d, err
		}
		d = DataColumn{Length: a.Length, IsMax: a.IsMax, Precision: a.Precision, Scale: a.Scale}
		ref = a.Type
	}
	if ref.External != "BuiltIns" {
		return d, errors.New("its type " + ref.String() + " is not one of the server")
	}
	name, err := SplitName(ref.Name)
	if err != nil {
		return d, err
	}
	d.Type = strings.ToLower(name[len(name)-1])
	return d, nil
}
