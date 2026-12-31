package bcp

import (
	"encoding/binary"
	"fmt"
	"slices"
)

// Variant is a value of a sql_variant column, with the type it has.
type Variant struct {
	Type             string  // of the server, such as "decimal"
	Precision, Scale int     // Precision of decimal and numeric; Scale of these, time, datetime2 and datetimeoffset
	MaxLength        int     // of character and binary types, in bytes
	Collation        [5]byte // of character types, as the server's protocol has it
	// Value is as [Layout.Decode] gives one of Type, but for char and varchar:
	// those are []byte in the code page of Collation.
	Value any
}

// variantType is a type that a variant can hold. After its number come the
// length of the properties and the properties.
type variantType struct {
	code  byte
	name  string
	props int // bytes of properties
}

var variantTypes = []variantType{
	{0x38, "int", 0}, {0x7F, "bigint", 0}, {0x34, "smallint", 0}, {0x30, "tinyint", 0}, {0x32, "bit", 0},
	{0x6A, "decimal", 2}, {0x6C, "numeric", 2}, {0x3C, "money", 0}, {0x7A, "smallmoney", 0},
	{0x3E, "float", 0}, {0x3B, "real", 0}, {0x28, "date", 0}, {0x29, "time", 1}, {0x2A, "datetime2", 1},
	{0x2B, "datetimeoffset", 1}, {0x3D, "datetime", 0}, {0x3A, "smalldatetime", 0}, {0x24, "uniqueidentifier", 0},
	{0xAF, "char", 7}, {0xA7, "varchar", 7}, {0xEF, "nchar", 7}, {0xE7, "nvarchar", 7},
	{0xAD, "binary", 2}, {0xA5, "varbinary", 2},
}

func getVariant(_ *column, b []byte) (any, error) {
	if len(b) < 2 {
		return nil, fmt.Errorf("a sql_variant of %d bytes", len(b))
	}
	i := slices.IndexFunc(variantTypes, func(t variantType) bool { return t.code == b[0] })
	if i < 0 {
		return nil, fmt.Errorf("a sql_variant of the unknown type %#x", b[0])
	}
	t := variantTypes[i]
	if int(b[1]) != t.props || len(b) < 2+t.props {
		return nil, fmt.Errorf("a sql_variant of type %s with %d bytes of properties", t.name, b[1])
	}
	props, data := b[2:2+t.props], b[2+t.props:]
	v := Variant{Type: t.name}
	switch t.props {
	case 1:
		if v.Scale = int(props[0]); v.Scale > 7 {
			return nil, fmt.Errorf("a sql_variant of type %s(%d)", t.name, v.Scale)
		}
	case 7:
		v.Collation = [5]byte(props)
		props = props[5:]
		fallthrough
	case 2:
		if t.name == "decimal" || t.name == "numeric" {
			v.Precision, v.Scale = int(props[0]), int(props[1])
			break
		}
		if v.MaxLength = int(binary.LittleEndian.Uint16(props)); v.MaxLength > maxInRow || len(data) > v.MaxLength {
			return nil, fmt.Errorf("a sql_variant of type %s with %d bytes of %d", t.name, len(data), v.MaxLength)
		}
	}
	var err error
	v.Value, err = getVariantValue(&v, data)
	if err != nil {
		return nil, fmt.Errorf("sql_variant: %w", err)
	}
	return v, nil
}

func getVariantValue(v *Variant, data []byte) (any, error) {
	size := func(n int) error {
		if len(data) != n {
			return fmt.Errorf("a %s of %d bytes", v.Type, len(data))
		}
		return nil
	}
	switch v.Type {
	case "decimal", "numeric": // without the precision and scale a column repeats
		if err := size(17); err != nil {
			return nil, err
		}
		return getDecimal(data, v.Precision, v.Scale)
	case "char", "varchar":
		return data, nil
	case "nchar", "nvarchar":
		if len(data)%2 != 0 {
			return nil, size(-1)
		}
	}
	conv := conversions[v.Type]
	if conv.size > 0 {
		if err := size(conv.size); err != nil {
			return nil, err
		}
	}
	return conv.get(&column{Column: Column{Type: v.Type}}, data)
}

func putVariant(c *column, x any) ([]byte, error) {
	v, err := as[Variant](c, x)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(variantTypes, func(t variantType) bool { return t.name == v.Type })
	if i < 0 {
		return nil, fmt.Errorf("a sql_variant of type %q", v.Type)
	}
	t := variantTypes[i]
	if v.Precision < 0 || v.Precision > maxPrecision || v.Scale < 0 || v.Scale > maxPrecision || v.MaxLength < 0 || v.MaxLength > maxInRow {
		return nil, fmt.Errorf("a sql_variant of type %s, precision %d, scale %d, length %d", v.Type, v.Precision, v.Scale, v.MaxLength)
	}
	b := []byte{t.code, byte(t.props)}
	in := &column{Column: Column{Type: v.Type}}
	var data []byte
	switch t.props {
	case 1:
		b = append(b, byte(v.Scale))
	case 7:
		b = append(b, v.Collation[:]...)
		fallthrough
	case 2:
		if v.Type == "decimal" || v.Type == "numeric" {
			d, err := as[Decimal](in, v.Value)
			if err != nil {
				return nil, err
			}
			if d.Precision != v.Precision || d.Scale != v.Scale {
				return nil, fmt.Errorf("a decimal(%d,%d) in a sql_variant of (%d,%d)", d.Precision, d.Scale, v.Precision, v.Scale)
			}
			return append(append(b, byte(v.Precision), byte(v.Scale)), d.put()...), nil
		}
		b = binary.LittleEndian.AppendUint16(b, uint16(v.MaxLength))
	}
	if v.Type == "char" || v.Type == "varchar" {
		data, err = as[[]byte](in, v.Value)
	} else {
		data, err = conversions[v.Type].put(in, v.Value)
	}
	if err != nil {
		return nil, err
	}
	return append(b, data...), nil // checked as a whole by Encode
}
