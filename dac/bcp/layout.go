package bcp

import (
	"errors"
	"fmt"
	"math"
)

var (
	// ErrFormat is data that does not fit its columns, or is damaged.
	ErrFormat = errors.New("not valid row data")
	// ErrTooLarge is a value over [Reader.MaxValue].
	ErrTooLarge = errors.New("value too large")
	// ErrValue is a value that its column cannot hold exactly.
	ErrValue = errors.New("value does not fit the column")
)

// Column describes a column that is in the data. Computed columns are not, nor
// are sparse ones in a table with a column set; model.Index.DataColumns gives
// those that are, in a struct that converts to this one.
type Column struct {
	Name             string
	Type             string // of the server, in lower case, such as "varchar"; never an alias type
	Length           int    // as declared; needed for char, elsewhere 0 when not known
	IsMax            bool   // varchar(max) and its like
	Precision, Scale int    // Precision 0 when not known
	Nullable         bool
}

// framing is how the length of a value is written.
type framing int

const (
	fixed   framing = 0 // none: the length is always the same
	prefix1 framing = 1
	prefix2 framing = 2
	prefix4 framing = 4
	prefix8 framing = 8
)

type column struct {
	Column
	frame framing
	null  uint64 // the length that means NULL
	size  int    // of every value, 0 when it varies
	most  int64  // bytes a value can have
	conv  *conversion
}

// Layout is the columns of a table, checked. It can be used concurrently.
type Layout struct{ cols []column }

const (
	maxBytes  = math.MaxInt32       // the most a (max) value can have
	maxText   = 2 * int64(maxBytes) // of varchar(max), which has two bytes here for each one there
	maxShort  = math.MaxUint16 - 1  // the most a 2-byte length can say; the next one is NULL
	maxInRow  = 8000                // of a type that is not (max)
	maxObject = maxInRow + 2 + 7    // of a sql_variant, with its head
)

// NewLayout checks the columns of a table, which must be in the model's order.
func NewLayout(columns []Column) (*Layout, error) {
	if len(columns) == 0 {
		return nil, errors.New("bcp: a table without columns")
	}
	l := &Layout{cols: make([]column, len(columns))}
	for i, c := range columns {
		var err error
		if l.cols[i], err = newColumn(c); err != nil {
			return nil, fmt.Errorf("bcp: column %q: %w", c.Name, err)
		}
	}
	return l, nil
}

func newColumn(c Column) (column, error) {
	x := column{Column: c}
	if c.Length < 0 || c.Length > maxInRow || c.Precision < 0 || c.Scale < 0 {
		return x, fmt.Errorf("length %d, precision %d, scale %d", c.Length, c.Precision, c.Scale)
	}
	typ := c.Type
	if typ == "float" && c.Precision > 0 && c.Precision <= 24 {
		typ = "real"
	}
	x.conv = conversions[typ]
	switch typ {
	case "tinyint", "smallint", "int", "bigint", "real", "float", "money", "smallmoney",
		"date", "time", "datetime2", "datetimeoffset", "datetime", "smalldatetime":
		x.size = x.conv.size
		if c.Nullable {
			x.frame = prefix1
		}
	case "bit", "decimal", "numeric", "uniqueidentifier": // a length even when NOT NULL
		x.size, x.frame = x.conv.size, prefix1
	case "char", "nchar", "varchar", "nvarchar", "sysname":
		x.frame, x.most = prefix2, 2*maxInRow
		switch {
		case c.IsMax && (typ == "varchar" || typ == "nvarchar"):
			x.frame, x.most = prefix8, maxText
		case c.IsMax:
			return x, fmt.Errorf("%s(max)", typ)
		case typ == "sysname":
			x.most = 2 * 128
		case c.Length > 0:
			x.most = 2 * int64(c.Length)
			if typ == "nchar" || typ == "char" && !c.Nullable {
				x.size = 2 * c.Length
			}
		case typ == "char":
			return x, errors.New("char without a length")
		}
		if typ == "char" && !c.Nullable {
			x.frame = fixed
		}
	case "binary", "varbinary":
		x.frame, x.most = prefix2, maxInRow
		switch {
		case c.IsMax && typ == "varbinary":
			x.frame, x.most = prefix8, maxBytes
		case c.IsMax:
			return x, errors.New("binary(max)")
		case c.Length > 0:
			x.most = int64(c.Length)
			if typ == "binary" {
				x.size = c.Length
			}
		}
	case "rowversion", "timestamp":
		x.frame, x.size = prefix2, 8
	case "text", "ntext":
		x.frame, x.most = prefix4, maxText
	case "image":
		x.frame, x.most = prefix4, maxBytes
	case "xml", "json", "vector":
		x.frame, x.most = prefix8, maxText
	case "geometry", "geography", "hierarchyid":
		x.frame, x.most = prefix8, maxBytes
	case "sql_variant":
		x.frame, x.most = prefix4, maxObject
		return x, nil // NULL is the length 0, which no value has
	default:
		return x, fmt.Errorf("unknown type %q", c.Type)
	}
	if x.size > 0 {
		x.most = int64(x.size)
	}
	if x.frame != fixed {
		x.null = math.MaxUint64 >> (64 - 8*uint(x.frame))
	}
	return x, nil
}

// inChunks is the 8-byte length that says the value follows in pieces.
const inChunks = math.MaxUint64 - 1

// checkSize is the part of check that needs no more than the length.
func (c *column) checkSize(n int64) error {
	if n > c.most || c.size > 0 && n != int64(c.size) {
		return fmt.Errorf("a value of %d bytes in a column of type %s with %d", n, c.Type, c.most)
	}
	if c.conv.text && n%2 != 0 {
		return fmt.Errorf("text of %d bytes, half a character", n)
	}
	return nil
}

// check refuses bytes that are not a value of the column.
func (c *column) check(b []byte) error {
	if err := c.checkSize(int64(len(b))); err != nil {
		return err
	}
	if c.conv.check == nil {
		return nil
	}
	return c.conv.check(c, b)
}
