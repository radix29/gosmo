package oracle

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// RowsOptions says what two bacpacs may differ in.
type RowsOptions struct {
	// LooseVariants compares sql_variant by value, not by type: Microsoft's
	// Import turns decimal(5,2) into numeric(38,…), varchar into nvarchar, and
	// so on.
	LooseVariants bool
}

// RowsDiff compares the rows of two bacpacs, table by table, in any order: "-"
// lines are in a only, "+" lines in b only. rowversion is left out, since a
// load makes new ones.
//
// It cuts the files into values by the framing rules of the format and compares
// the bytes; it is not the row codec of package bcp, which it is there to check.
func RowsDiff(a, b string, o RowsOptions) ([]string, error) {
	ra, err := readRows(a, o)
	if err != nil {
		return nil, err
	}
	rb, err := readRows(b, o)
	if err != nil {
		return nil, err
	}
	return sortedDiff(ra, rb), nil
}

// field is one column as it is laid out in the data.
type field struct {
	name   string
	prefix int  // bytes of the length; 0 for a value that is always there
	size   int  // of the value when prefix is 0
	skip   bool // read, not compared
	typ    string
}

// fixedSizes are the types with no prefix when NOT NULL.
var fixedSizes = map[string]int{
	"tinyint": 1, "smallint": 2, "int": 4, "bigint": 8, "real": 4, "float": 8, "money": 8, "smallmoney": 4,
	"date": 3, "time": 5, "datetime2": 8, "datetimeoffset": 10, "datetime": 8, "smalldatetime": 4,
}

func newField(name, typ string, nullable, isMax bool, length string) (field, error) {
	f := field{name: name, typ: typ}
	size, fixed := fixedSizes[typ]
	switch {
	case fixed && !nullable:
		f.size = size
	case fixed, slices.Contains([]string{"bit", "decimal", "numeric", "uniqueidentifier"}, typ):
		f.prefix = 1
	case typ == "char" && !nullable:
		n, err := strconv.Atoi(cmpOr(length, "1"))
		if err != nil {
			return f, fmt.Errorf("oracle: column %s: %w", name, err)
		}
		f.size = 2 * n
	case isMax, slices.Contains([]string{"xml", "json", "vector", "geometry", "geography", "hierarchyid"}, typ):
		f.prefix = 8
	case slices.Contains([]string{"char", "nchar", "varchar", "nvarchar", "sysname", "binary", "varbinary", "rowversion"}, typ):
		f.prefix = 2
		f.skip = typ == "rowversion"
	case slices.Contains([]string{"text", "ntext", "image", "sql_variant"}, typ):
		f.prefix = 4
	default:
		return f, fmt.Errorf("oracle: column %s: unknown type %s", name, typ)
	}
	return f, nil
}

func cmpOr(s, or string) string {
	if s == "" {
		return or
	}
	return s
}

// typeName is the last part of a built-in's name: [int], or [sys].[geometry].
func typeName(ref string) string {
	parts := splitName(ref)
	return strings.ToLower(parts[len(parts)-1])
}

// splitName takes [a].[b]]c] apart.
func splitName(s string) []string {
	var out []string
	for s != "" {
		s = strings.TrimPrefix(strings.TrimPrefix(s, "."), "[")
		var part strings.Builder
		for s != "" {
			if strings.HasPrefix(s, "]]") {
				part.WriteByte(']')
				s = s[2:]
				continue
			}
			if s[0] == ']' {
				s = s[1:]
				break
			}
			part.WriteByte(s[0])
			s = s[1:]
		}
		out = append(out, part.String())
	}
	return out
}

// tableFields reads the layout of every table from the model, by the name of
// its folder.
func tableFields(model *node) (map[string][]field, error) {
	aliases := map[string]*node{}
	for _, e := range model.Children {
		if e.attr("Type") == "SqlUserDefinedDataType" {
			aliases[e.attr("Name")] = e
		}
	}
	tables := map[string][]field{}
	for _, e := range model.Children {
		if e.attr("Type") != "SqlTable" {
			continue
		}
		var fields []field
		columns := e.entries("Columns")
		// A column set carries the sparse columns.
		hasSet := slices.ContainsFunc(columns, func(c *node) bool { return c.attr("Type") == "SqlColumnSet" })
		for _, c := range columns {
			if c.attr("Type") == "SqlComputedColumn" || hasSet && c.property("IsSparse") == "True" {
				continue
			}
			spec := c.entries("TypeSpecifier")
			if len(spec) != 1 || len(spec[0].entries("Type")) != 1 {
				return nil, fmt.Errorf("oracle: column %s has no type", c.attr("Name"))
			}
			facets, ref := spec[0], spec[0].entries("Type")[0].attr("Name")
			if alias := aliases[ref]; alias != nil {
				facets, ref = alias, alias.entries("Type")[0].attr("Name")
			}
			f, err := newField(c.attr("Name"), typeName(ref), c.property("IsNullable") != "False",
				facets.property("IsMax") == "True", facets.property("Length"))
			if err != nil {
				return nil, err
			}
			fields = append(fields, f)
		}
		tables[strings.Join(splitName(e.attr("Name")), ".")] = fields
	}
	return tables, nil
}

func readRows(file string, o RowsOptions) ([]string, error) {
	b, err := ReadPart(file, "model.xml")
	if err != nil {
		return nil, err
	}
	_, model, err := parseModel(b)
	if err != nil {
		return nil, err
	}
	tables, err := tableFields(model)
	if err != nil {
		return nil, err
	}
	z, err := zip.OpenReader(file)
	if err != nil {
		return nil, fmt.Errorf("oracle: open %s: %w", file, err)
	}
	defer z.Close()
	var rows []string
	for _, f := range z.File {
		rest, ok := strings.CutPrefix(f.Name, "Data/")
		if !ok || !strings.HasSuffix(f.Name, ".BCP") {
			continue
		}
		folder, _, _ := strings.Cut(rest, "/")
		table, err := url.PathUnescape(folder)
		if err != nil {
			return nil, fmt.Errorf("oracle: folder %s: %w", folder, err)
		}
		fields, ok := tables[table]
		if !ok {
			return nil, fmt.Errorf("oracle: %s: rows of %s, which the model does not have", file, table)
		}
		data, err := ReadPart(file, f.Name)
		if err != nil {
			return nil, err
		}
		for r := bytes.NewReader(data); r.Len() > 0; {
			row := strconv.Quote(table)
			for _, fd := range fields {
				v, err := fd.read(r)
				if err != nil {
					return nil, fmt.Errorf("oracle: %s: %s: %w", f.Name, fd.name, err)
				}
				if fd.skip {
					continue
				}
				if fd.prefix == 8 {
					// A large binary value is a file of its own, and the row
					// holds its name.
					if id, ok := bytes.CutPrefix(v, []byte("!BIN_FILE!:")); ok {
						if v, err = ReadPart(file, "Data/"+folder+"/BlobData-"+string(id)+".BIN"); err != nil {
							return nil, err
						}
					}
				}
				row += " | " + fd.text(v, o)
			}
			rows = append(rows, row)
		}
	}
	slices.Sort(rows)
	return rows, nil
}

// read cuts the next value; nil is NULL.
func (f field) read(r *bytes.Reader) ([]byte, error) {
	size := uint64(f.size)
	if f.prefix > 0 {
		p := make([]byte, 8)
		if _, err := io.ReadFull(r, p[:f.prefix]); err != nil {
			return nil, err
		}
		size = binary.LittleEndian.Uint64(p)
		if null := uint64(math.MaxUint64) >> (64 - 8*f.prefix); size == null {
			return nil, nil
		}
		if f.prefix == 8 && size == math.MaxUint64-1 {
			return readChunks(r)
		}
	}
	return readN(r, size)
}

func readChunks(r *bytes.Reader) ([]byte, error) {
	out := []byte{}
	for {
		var n uint32
		if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
			return nil, err
		}
		if n == 0 {
			return out, nil
		}
		b, err := readN(r, uint64(n))
		if err != nil {
			return nil, err
		}
		out = append(out, b...)
	}
}

func readN(r *bytes.Reader, n uint64) ([]byte, error) {
	if n > uint64(r.Len()) {
		return nil, fmt.Errorf("a value of %d bytes where %d are left", n, r.Len())
	}
	b := make([]byte, n)
	_, err := io.ReadFull(r, b)
	return b, err
}

func (f field) text(v []byte, o RowsOptions) string {
	switch {
	case v == nil:
		return "NULL"
	case f.typ == "sql_variant" && o.LooseVariants:
		s, err := looseVariant(v)
		if err != nil {
			return fmt.Sprintf("%x (%v)", v, err)
		}
		return s
	case len(v) > 200:
		return fmt.Sprintf("%d bytes, SHA-256 %x", len(v), sha256.Sum256(v))
	}
	return fmt.Sprintf("%x", v)
}

// looseVariant renders the value of a sql_variant without its type.
func looseVariant(b []byte) (string, error) {
	if len(b) < 2 || len(b) < 2+int(b[1]) {
		return "", errors.New("short sql_variant")
	}
	kind, props, v := b[0], b[2:2+int(b[1])], b[2+int(b[1]):]
	signed := func() int64 {
		var u uint64
		for i := len(v) - 1; i >= 0; i-- {
			u = u<<8 | uint64(v[i])
		}
		shift := 64 - 8*len(v)
		return int64(u<<shift) >> shift
	}
	number := func(r *big.Rat) string { return "number " + r.RatString() }
	days := func(b []byte) int64 { return int64(b[0]) | int64(b[1])<<8 | int64(b[2])<<16 }
	ticks := func(b []byte) int64 { return days(b) | int64(b[3])<<24 | int64(b[4])<<32 }
	// moment counts 1/300 s from 0001-01-01, the precision a datetime keeps.
	moment := func(day, tick int64) string { return fmt.Sprintf("moment %d %d", day, (tick*3+50000)/100000) }
	const epoch1900 = 693595
	switch kind {
	case 0x38, 0x7F, 0x34: // int, bigint, smallint
		return number(new(big.Rat).SetInt64(signed())), nil
	case 0x30, 0x32: // tinyint, bit
		return number(new(big.Rat).SetInt64(int64(v[0]))), nil
	case 0x6A, 0x6C: // decimal, numeric
		mag := slices.Clone(v[1:])
		slices.Reverse(mag)
		n := new(big.Int).SetBytes(mag)
		if v[0] == 0 {
			n.Neg(n)
		}
		return number(new(big.Rat).SetFrac(n, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(props[1])), nil))), nil
	case 0x3C: // money, high half first
		n := int64(binary.LittleEndian.Uint32(v))<<32 | int64(binary.LittleEndian.Uint32(v[4:]))
		return number(big.NewRat(n, 10000)), nil
	case 0x7A: // smallmoney
		return number(big.NewRat(signed(), 10000)), nil
	case 0x3E: // float
		return "float " + strconv.FormatFloat(math.Float64frombits(binary.LittleEndian.Uint64(v)), 'g', -1, 64), nil
	case 0x3B: // real
		return "float " + strconv.FormatFloat(float64(math.Float32frombits(binary.LittleEndian.Uint32(v))), 'g', -1, 64), nil
	case 0x28: // date
		return moment(days(v), 0), nil
	case 0x29: // time, always kept at scale 7
		return fmt.Sprintf("time %x", v), nil
	case 0x2A: // datetime2
		return moment(days(v[5:]), ticks(v)), nil
	case 0x3D: // datetime
		return fmt.Sprintf("moment %d %d", epoch1900+int64(int32(binary.LittleEndian.Uint32(v))), binary.LittleEndian.Uint32(v[4:])), nil
	case 0x3A: // smalldatetime
		return fmt.Sprintf("moment %d %d", epoch1900+int64(binary.LittleEndian.Uint16(v)), int(binary.LittleEndian.Uint16(v[2:]))*60*300), nil
	case 0xAF, 0xA7: // char, varchar, in a code page of their own
		return "text " + asciiOnly([]rune(string(latin1(v)))), nil
	case 0xEF, 0xE7: // nchar, nvarchar
		u := make([]uint16, len(v)/2)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(v[2*i:])
		}
		return "text " + asciiOnly(utf16.Decode(u)), nil
	case 0xAD, 0xA5: // binary, varbinary
		return fmt.Sprintf("binary %x", v), nil
	}
	return fmt.Sprintf("type %x %x %x", kind, props, v), nil
}

func latin1(b []byte) []rune {
	out := make([]rune, len(b))
	for i, c := range b {
		out[i] = rune(c)
	}
	return out
}

// asciiOnly puts one "?" for every other character: the code page of a
// variant's text is not known here.
func asciiOnly(s []rune) string {
	for i, r := range s {
		if r > 126 {
			s[i] = '?'
		}
	}
	return strconv.Quote(string(s))
}
