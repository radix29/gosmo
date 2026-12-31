package bcp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"go/parser"
	gotoken "go/token"
	"io"
	"math"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func layout(t testing.TB, cols ...Column) *Layout {
	t.Helper()
	l, err := NewLayout(cols)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// all reads every row, and copies it.
func all(r *Reader) (rows [][]Value, err error) {
	for {
		row, err := r.Read()
		if err == io.EOF {
			return rows, nil
		}
		if err != nil {
			return rows, err
		}
		row = slices.Clone(row)
		for i := range row {
			row[i].Data = bytes.Clone(row[i].Data)
		}
		rows = append(rows, row)
	}
}

func TestNewLayoutRefuses(t *testing.T) {
	for _, c := range []Column{
		{Type: "cursor"}, {Type: ""}, {Type: "INT"}, {Type: "char"}, {Type: "char", Length: 8001}, {Type: "nchar", Length: -1},
		{Type: "char", Length: 5, IsMax: true}, {Type: "binary", IsMax: true}, {Type: "decimal", Precision: -1},
	} {
		if _, err := NewLayout([]Column{c}); err == nil {
			t.Errorf("%+v was accepted", c)
		}
	}
	if _, err := NewLayout(nil); err == nil {
		t.Error("no columns were accepted")
	}
}

// TestRefusesBytes feeds each type bytes that are no value of it, both ways.
func TestRefusesBytes(t *testing.T) {
	dec := func(p, s, sign byte, rest ...byte) string {
		b := append([]byte{p, s, sign}, rest...)
		return string(append(b, make([]byte, 19-len(b))...))
	}
	for _, c := range []struct {
		name string
		col  Column
		data string
	}{
		{"short int", Column{Type: "int", Nullable: true}, "\x01\x02"},
		{"bit", Column{Type: "bit"}, "\x02"},
		{"decimal sign", Column{Type: "decimal", Precision: 5, Scale: 2}, dec(5, 2, 2, 1)},
		{"decimal of another precision", Column{Type: "decimal", Precision: 5, Scale: 2}, dec(6, 2, 1, 1)},
		{"decimal of another scale", Column{Type: "decimal", Precision: 5, Scale: 2}, dec(5, 1, 1, 1)},
		{"decimal with too many digits", Column{Type: "decimal", Precision: 1}, dec(1, 0, 1, 10)},
		{"precision 39", Column{Type: "decimal"}, dec(39, 0, 1, 1)},
		{"precision 0", Column{Type: "decimal"}, dec(0, 0, 1)},
		{"scale over precision", Column{Type: "decimal"}, dec(5, 6, 1)},
		{"date", Column{Type: "date"}, "\xDB\xB9\x37"},
		{"time", Column{Type: "time"}, "\x00\xC0\x69\x2A\xC9"},
		{"datetime2 day", Column{Type: "datetime2"}, "\x00\x00\x00\x00\x00\xDB\xB9\x37"},
		{"offset", Column{Type: "datetimeoffset"}, "\x00\x00\x00\x00\x00\x05\x00\x00\x49\x03"},
		{"local year 0", Column{Type: "datetimeoffset"}, "\x00\x00\x00\x00\x00\x00\x00\x00\xFF\xFF"},
		{"local year 10000", Column{Type: "datetimeoffset"}, "\xFF\xBF\x69\x2A\xC9\xDA\xB9\x37\x01\x00"},
		{"datetime tick", Column{Type: "datetime"}, "\x00\x00\x00\x00\x00\x82\x8B\x01"},
		{"datetime before 1753", Column{Type: "datetime"}, "\x45\x2E\xFF\xFF\x00\x00\x00\x00"},
		{"smalldatetime", Column{Type: "smalldatetime"}, "\x00\x00\xA0\x05"},
		{"half a character", Column{Type: "nvarchar", Length: 5}, "a\x00b"},
		{"half a character of max", Column{Type: "nvarchar", IsMax: true}, "a\x00b"},
		{"varchar too long", Column{Type: "varchar", Length: 1}, "a\x00b\x00"},
		{"sysname too long", Column{Type: "sysname"}, strings.Repeat("a\x00", 129)},
		{"nchar too short", Column{Type: "nchar", Length: 2}, "a\x00"},
		{"binary too short", Column{Type: "binary", Length: 2}, "a"},
		{"varbinary too long", Column{Type: "varbinary", Length: 2}, "abc"},
		{"rowversion", Column{Type: "rowversion"}, "abc"},
		{"variant without head", Column{Type: "sql_variant"}, "\x38"},
		{"variant type", Column{Type: "sql_variant"}, "\x39\x00abcd"},
		{"variant properties", Column{Type: "sql_variant"}, "\x38\x01abcd"},
		{"variant cut properties", Column{Type: "sql_variant"}, "\xE7\x07abcd"},
		{"variant int", Column{Type: "sql_variant"}, "\x38\x00abc"},
		{"variant bit", Column{Type: "sql_variant"}, "\x32\x00\x02"},
		{"variant decimal", Column{Type: "sql_variant"}, "\x6A\x02\x05\x02\x01"},
		{"variant time scale", Column{Type: "sql_variant"}, "\x29\x01\x08\x00\x00\x00\x00\x00"},
		{"variant date", Column{Type: "sql_variant"}, "\x28\x00\xFF\xFF\xFF"},
		{"variant half a character", Column{Type: "sql_variant"}, "\xE7\x07\x00\x00\x00\x00\x00\x08\x00abc"},
		{"variant over its length", Column{Type: "sql_variant"}, "\xA5\x02\x01\x00ab"},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := layout(t, c.col)
			if _, err := l.AppendRow(nil, []Value{{Data: []byte(c.data)}}); !errors.Is(err, ErrValue) {
				t.Errorf("AppendRow: %v", err)
			}
			if x, err := l.Decode(0, Value{Data: []byte(c.data)}); !errors.Is(err, ErrFormat) {
				t.Errorf("Decode: %v, %v", x, err)
			}
			var b []byte
			b = append(l.cols[0].appendLength(b, uint64(len(c.data))), c.data...)
			if _, err := NewReader(bytes.NewReader(b), l).Read(); !errors.Is(err, ErrFormat) {
				t.Errorf("Read: %v", err)
			}
		})
	}
}

func TestEncodeRefuses(t *testing.T) {
	date := func(y, m, d, h, mi, s, ns int) time.Time {
		return time.Date(y, time.Month(m), d, h, mi, s, ns, time.UTC)
	}
	for _, c := range []struct {
		name string
		col  Column
		v    any
	}{
		{"NULL", Column{Type: "int"}, nil},
		{"Go type", Column{Type: "int"}, int32(1)},
		{"tinyint", Column{Type: "tinyint"}, int64(-1)},
		{"tinyint", Column{Type: "tinyint"}, int64(256)},
		{"smallint", Column{Type: "smallint"}, int64(32768)},
		{"int", Column{Type: "int"}, int64(math.MinInt32 - 1)},
		{"smallmoney", Column{Type: "smallmoney"}, Money(math.MaxInt32 + 1)},
		{"decimal scale", Column{Type: "decimal", Precision: 5, Scale: 2}, Decimal{Precision: 5, Scale: 3}},
		{"decimal precision", Column{Type: "decimal"}, Decimal{Precision: 261}},
		{"decimal digits", Column{Type: "decimal"}, Decimal{Precision: 2, Lo: 100}},
		{"date with a time", Column{Type: "date"}, date(2024, 1, 1, 1, 0, 0, 0)},
		{"year 0", Column{Type: "date"}, date(0, 1, 1, 0, 0, 0, 0)},
		{"year 10000", Column{Type: "datetime2"}, date(10000, 1, 1, 0, 0, 0, 0)},
		{"nanoseconds", Column{Type: "datetime2"}, date(2024, 1, 1, 0, 0, 0, 1)},
		{"datetime between ticks", Column{Type: "datetime"}, date(2024, 1, 1, 0, 0, 0, 4e6)},
		{"datetime after the last tick", Column{Type: "datetime"}, date(2024, 1, 1, 23, 59, 59, 999e6)},
		{"datetime too early", Column{Type: "datetime"}, date(1752, 12, 31, 0, 0, 0, 0)},
		{"smalldatetime seconds", Column{Type: "smalldatetime"}, date(2024, 1, 1, 0, 0, 1, 0)},
		{"smalldatetime too late", Column{Type: "smalldatetime"}, date(2079, 6, 7, 0, 0, 0, 0)},
		{"smalldatetime too early", Column{Type: "smalldatetime"}, date(1899, 12, 31, 0, 0, 0, 0)},
		{"a day", Column{Type: "time"}, 24 * time.Hour},
		{"offset with seconds", Column{Type: "datetimeoffset"}, date(2024, 1, 1, 0, 0, 0, 0).In(time.FixedZone("", 61))},
		{"offset of 15 h", Column{Type: "datetimeoffset"}, date(2024, 1, 1, 0, 0, 0, 0).In(time.FixedZone("", 15*3600))},
		{"UTF-8", Column{Type: "nvarchar", Length: 5}, "\xFF"},
		{"too long", Column{Type: "nvarchar", Length: 1}, "😀"},
		{"variant type", Column{Type: "sql_variant"}, Variant{Type: "xml", Value: Text{}}},
		{"variant value", Column{Type: "sql_variant"}, Variant{Type: "int", Value: "1"}},
		{"variant decimal", Column{Type: "sql_variant"}, Variant{Type: "decimal", Precision: 5, Value: Decimal{Precision: 4}}},
		{"variant length", Column{Type: "sql_variant"}, Variant{Type: "varbinary", MaxLength: 70000, Value: []byte{1}}},
		{"variant text", Column{Type: "sql_variant"}, Variant{Type: "varchar", MaxLength: 5, Value: "a"}},
	} {
		if v, err := layout(t, c.col).Encode(0, c.v); !errors.Is(err, ErrValue) {
			t.Errorf("%s: %+v, %v", c.name, v, err)
		}
	}
}

// TestDateTimeTicks: every tick of a datetime survives its rounding to
// milliseconds, and those end in 0, 3 or 7 as the server's do.
func TestDateTimeTicks(t *testing.T) {
	for n := int64(0); n < 300*86400; n++ {
		if n == 100000 {
			n = 300*86400 - 100000
		}
		d := milli(n)
		if thirds(d) != n || !strings.ContainsRune("037", rune('0'+d.Milliseconds()%10)) {
			t.Fatalf("tick %d is %v and becomes %d", n, d, thirds(d))
		}
	}
}

func TestDecimalText(t *testing.T) {
	for _, c := range []struct {
		in               string
		precision, scale int
		want             string
	}{
		{"0", 1, 0, "0"}, {"-0", 1, 0, "0"}, {"-0.00", 3, 2, "0.00"}, {"12.5", 5, 2, "12.50"}, {".5", 1, 1, "0.5"}, {"-7.", 1, 0, "-7"},
		{"12.500", 3, 1, "12.5"}, {"007", 1, 0, "7"}, {"-" + strings.Repeat("9", 38), 38, 0, "-" + strings.Repeat("9", 38)},
		{"0." + strings.Repeat("9", 38), 38, 38, "0." + strings.Repeat("9", 38)}, {"18446744073709551616", 20, 0, "18446744073709551616"},
	} {
		d, err := ParseDecimal(c.in, c.precision, c.scale)
		if err != nil || d.String() != c.want {
			t.Errorf("%q: %v, %v; want %s", c.in, d, err, c.want)
		}
	}
	for _, c := range []struct {
		in               string
		precision, scale int
	}{
		{"", 5, 2}, {".", 5, 2}, {"-", 5, 2}, {"+1", 5, 2}, {"1.2.3", 5, 2}, {"1e3", 5, 2}, {"1.005", 5, 2}, {"1000", 5, 2}, {"--1", 5, 2},
		{"1", 0, 0}, {"1", 39, 0}, {"1", 5, 6}, {"1", 5, -1}, {"1" + strings.Repeat("0", 38), 38, 0}, {strings.Repeat("9", 40), 38, 0},
		{"340282366920938463463374607431768211457", 38, 0}, // 2¹²⁸+1
	} {
		if d, err := ParseDecimal(c.in, c.precision, c.scale); !errors.Is(err, ErrValue) {
			t.Errorf("%q as (%d,%d): %v, %v", c.in, c.precision, c.scale, d, err)
		}
	}
	if s := Money(math.MinInt64).String(); s != "-922337203685477.5808" {
		t.Error(s)
	}
}

func TestParseGUIDRefuses(t *testing.T) {
	for _, s := range []string{"", "00112233445566778899AABBCCDDEEFF", "00112233-4455-6677-8899-AABBCCDDEEFG", "{00112233-4455-6677-8899-AABBCCDDEE}", "00112233-4455-6677-8899-AABBCCDDEEFF0"} {
		if _, err := ParseGUID(s); err == nil {
			t.Errorf("%q was accepted", s)
		}
	}
}

// TestChunks: text is cut from 5 MiB on, as Microsoft's tool does it, and other
// types are not. Chunks of any size are read.
func TestChunks(t *testing.T) {
	text, clr := layout(t, Column{Type: "nvarchar", IsMax: true}), layout(t, Column{Type: "geometry"})
	for _, c := range []struct {
		l      *Layout
		size   int
		chunks []int
	}{
		{text, 5 << 20, nil}, {text, 5<<20 + 2, []int{4 << 20, 1<<20 + 2}}, {text, 8 << 20, []int{4 << 20, 4 << 20}}, {clr, 9 << 20, nil},
	} {
		data := bytes.Repeat([]byte("a\x00"), c.size/2)
		b, err := c.l.AppendRow(nil, []Value{{Data: data}})
		if err != nil {
			t.Fatal(err)
		}
		n := binary.LittleEndian.Uint64(b)
		if c.chunks == nil {
			if n != uint64(c.size) || len(b) != 8+c.size {
				t.Errorf("%d bytes: length %d", c.size, n)
			}
		} else {
			if n != inChunks {
				t.Errorf("%d bytes: length %d", c.size, n)
			}
			at := 8
			for _, want := range append(c.chunks, 0) {
				if got := int(binary.LittleEndian.Uint32(b[at:])); got != want {
					t.Fatalf("%d bytes: a chunk of %d, want %d", c.size, got, want)
				}
				at += 4 + want
			}
			if at != len(b) {
				t.Errorf("%d bytes: %d after the end", c.size, len(b)-at)
			}
		}
		rows, err := all(NewReader(bytes.NewReader(b), c.l))
		if err != nil || len(rows) != 1 || !bytes.Equal(rows[0][0].Data, data) {
			t.Errorf("%d bytes: %d rows, %v", c.size, len(rows), err)
		}
	}
	small := "\xFE\xFF\xFF\xFF\xFF\xFF\xFF\xFF" + "\x01\x00\x00\x00a" + "\x03\x00\x00\x00\x00b\x00" + "\x00\x00\x00\x00"
	empty := "\xFE\xFF\xFF\xFF\xFF\xFF\xFF\xFF\x00\x00\x00\x00"
	rows, err := all(NewReader(iotest.OneByteReader(strings.NewReader(small+empty)), text))
	if err != nil || len(rows) != 2 || string(rows[0][0].Data) != "a\x00b\x00" || rows[1][0].Null || len(rows[1][0].Data) != 0 {
		t.Errorf("%v, %v", rows, err)
	}
}

const id = "6F9619FF-8B86-D011-B42D-00C04FC964FF"

func TestFiles(t *testing.T) {
	l := layout(t, Column{Type: "varbinary", IsMax: true, Nullable: true})
	large := bytes.Repeat([]byte{7}, FileSize)
	if !l.WantsFile(0, Value{Data: large}) || l.WantsFile(0, Value{Data: large[1:]}) || l.WantsFile(0, Value{Null: true}) {
		t.Error("WantsFile is wrong")
	}
	if layout(t, Column{Type: "image"}).WantsFile(0, Value{Data: large}) {
		t.Error("WantsFile of an image")
	}
	row, err := l.AppendRow(nil, []Value{{Data: large, File: id}})
	if err != nil || len(row) != 8+47 || string(row[8:]) != "!BIN_FILE!:"+id {
		t.Fatalf("% x, %v", row, err)
	}
	read := func(b []byte, most int64, open func(string) (io.ReadCloser, error)) (Value, error) {
		r := NewReader(bytes.NewReader(b), l)
		r.OpenFile, r.MaxValue = open, most
		row, err := r.Read()
		if err != nil {
			return Value{}, err
		}
		return row[0], nil
	}
	give := func(b []byte) func(string) (io.ReadCloser, error) {
		return func(s string) (io.ReadCloser, error) {
			if s != id {
				t.Errorf("asked for %q", s)
			}
			return io.NopCloser(bytes.NewReader(b)), nil
		}
	}
	if v, err := read(row, 0, give(large)); err != nil || v.File != id || !bytes.Equal(v.Data, large) {
		t.Errorf("%q, %d bytes, %v", v.File, len(v.Data), err)
	}
	if v, err := read(row, 0, func(string) (io.ReadCloser, error) { return nil, nil }); err != nil || v.File != "" || string(v.Data) != "!BIN_FILE!:"+id {
		t.Errorf("without the file: %+v, %v", v, err)
	}
	if _, err := read(row, 0, nil); err == nil {
		t.Error("a file was passed over")
	}
	broken := errors.New("broken")
	if _, err := read(row, 0, func(string) (io.ReadCloser, error) { return nil, broken }); !errors.Is(err, broken) {
		t.Error(err)
	}
	if _, err := read(row, 100, give(large)); !errors.Is(err, ErrTooLarge) {
		t.Error(err)
	}
	// Text that only starts like the mark is a value.
	plain, err := l.AppendRow(nil, []Value{{Data: []byte("!BIN_FILE!:")}})
	if err != nil {
		t.Fatal(err)
	}
	if v, err := read(plain, 0, nil); err != nil || string(v.Data) != "!BIN_FILE!:" {
		t.Errorf("%+v, %v", v, err)
	}
	if _, err := l.AppendRow(nil, []Value{{File: "../x"}}); !errors.Is(err, ErrValue) {
		t.Error(err)
	}
	if _, err := layout(t, Column{Type: "image"}).AppendRow(nil, []Value{{File: id}}); !errors.Is(err, ErrValue) {
		t.Error(err)
	}
}

func TestReadRefuses(t *testing.T) {
	i := Column{Name: "i", Type: "int"}
	text := Column{Name: "v", Type: "nvarchar", IsMax: true}
	for _, c := range []struct {
		name string
		col  Column
		data string
		want error
	}{
		{"cut value", i, "\x01\x00\x00\x00\x02", ErrFormat},
		{"cut length", text, "\x01\x00", ErrFormat},
		{"no value", text, "\x02\x00\x00\x00\x00\x00\x00\x00", ErrFormat},
		{"no chunk", text, "\xFE\xFF\xFF\xFF\xFF\xFF\xFF\xFF", ErrFormat},
		{"no last chunk", text, "\xFE\xFF\xFF\xFF\xFF\xFF\xFF\xFF\x02\x00\x00\x00a\x00", ErrFormat},
		{"NULL", text, "\xFF\xFF\xFF\xFF\xFF\xFF\xFF\xFF", ErrFormat},
		{"huge", text, "\xFD\xFF\xFF\xFF\xFF\xFF\xFF\xFF", ErrFormat},
		{"over the type", text, "\x00\x00\x00\x00\x01\x00\x00\x00", ErrFormat},
		{"over MaxValue", text, "\x00\x00\x00\x40\x00\x00\x00\x00", ErrTooLarge},
		{"chunk over MaxValue", text, "\xFE\xFF\xFF\xFF\xFF\xFF\xFF\xFF\x02\x00\x00\x00a\x00\x00\x00\x00\x40", ErrTooLarge},
	} {
		r := NewReader(strings.NewReader(c.data), layout(t, c.col))
		r.MaxValue = 1 << 20
		_, err := all(r)
		if !errors.Is(err, c.want) || !strings.Contains(err.Error(), "row ") || !strings.Contains(err.Error(), strconv.Quote(c.col.Name)) {
			t.Errorf("%s: %v", c.name, err)
		}
		if _, again := r.Read(); again != err {
			t.Errorf("%s: then %v", c.name, again)
		}
	}
	// A failing disk is not a damaged file.
	broken := errors.New("broken")
	for _, data := range []string{"", "\x01"} {
		r := NewReader(io.MultiReader(strings.NewReader(data), iotest.ErrReader(broken)), layout(t, i))
		if _, err := r.Read(); !errors.Is(err, broken) || errors.Is(err, ErrFormat) {
			t.Errorf("after %d bytes: %v", len(data), err)
		}
	}
}

// TestLengthIsNotTrusted: a few bytes that claim 2 GiB take little memory.
func TestLengthIsNotTrusted(t *testing.T) {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for _, head := range []string{"\x00\x00\x00\x7F\x00\x00\x00\x00", "\xFE\xFF\xFF\xFF\xFF\xFF\xFF\xFF\x00\x00\x00\x7F"} {
		if _, err := NewReader(strings.NewReader(head+"abc"), layout(t, Column{Type: "varbinary", IsMax: true})).Read(); !errors.Is(err, ErrFormat) {
			t.Error(err)
		}
	}
	runtime.ReadMemStats(&after)
	if n := after.TotalAlloc - before.TotalAlloc; n > 8<<20 {
		t.Errorf("%d bytes allocated", n)
	}
}

func TestAppendRow(t *testing.T) {
	l := layout(t, Column{Name: "a", Type: "int"}, Column{Name: "b", Type: "bit", Nullable: true})
	b, err := l.AppendRow([]byte("x"), []Value{{Data: []byte{1, 2, 3, 4}}, {Null: true}})
	if err != nil || string(b) != "x\x01\x02\x03\x04\xFF" {
		t.Errorf("% x, %v", b, err)
	}
	for _, row := range [][]Value{nil, {{Data: []byte{1, 2, 3, 4}}}, {{Null: true}, {Null: true}}, {{Data: []byte{1, 2, 3, 4}}, {Data: []byte{2}}}} {
		if b, err := l.AppendRow([]byte("x"), row); err == nil || string(b) != "x" {
			t.Errorf("%v: %q, %v", row, b, err)
		}
	}
}

// fuzzLayout makes columns of bytes: a type, and its attributes.
func fuzzLayout(b []byte) *Layout {
	var names []string
	for n := range conversions {
		names = append(names, n)
	}
	slices.Sort(names)
	var cols []Column
	for ; len(b) >= 2 && len(cols) < 6; b = b[2:] {
		c := Column{Type: names[int(b[0])%len(names)], Nullable: b[1]&1 != 0, IsMax: b[1]&2 != 0, Length: int(b[1] >> 3)}
		if b[1]&4 != 0 {
			c.Precision, c.Scale = int(b[1]>>3)+1, int(b[1]>>5)
		}
		cols = append(cols, c)
	}
	l, err := NewLayout(cols)
	if err != nil {
		return nil
	}
	return l
}

// FuzzRead: whatever is read as a row goes to Go values and back unchanged, and
// what is refused is refused as damaged.
func FuzzRead(f *testing.F) {
	for i := range len(conversions) {
		f.Add([]byte{byte(i), 1 | 5<<3, byte(i), 5 << 3}, bytes.Repeat([]byte{2, 0, 1, 0, 0, 0, 0, 0}, 8))
		f.Add([]byte{byte(i), 3}, []byte("\xFE\xFF\xFF\xFF\xFF\xFF\xFF\xFF\x02\x00\x00\x00a\x00\x00\x00\x00\x00"))
	}
	for _, v := range variantTypes {
		head := append([]byte{v.code, byte(v.props)}, bytes.Repeat([]byte{5}, v.props)...)
		for _, n := range []int{1, 2, 3, 4, 5, 8, 10, 16, 17} {
			b := append(head[:len(head):len(head)], make([]byte, n)...)
			f.Add([]byte{0, 0}, append(binary.LittleEndian.AppendUint32(nil, uint32(len(b))), b...))
		}
	}
	f.Fuzz(func(t *testing.T, cols, data []byte) {
		l := fuzzLayout(cols)
		if l == nil {
			return
		}
		r := NewReader(bytes.NewReader(data), l)
		r.MaxValue = 1 << 20
		r.OpenFile = func(string) (io.ReadCloser, error) { return nil, nil }
		rows, err := all(r)
		if err != nil && !errors.Is(err, ErrFormat) && !errors.Is(err, ErrTooLarge) {
			t.Errorf("unclassified: %v", err)
		}
		for _, row := range rows {
			again := make([]Value, len(row))
			for i, v := range row {
				x, err := l.Decode(i, v)
				if err != nil {
					t.Fatalf("read, not decoded: %v", err)
				}
				if again[i], err = l.Encode(i, x); err != nil {
					t.Fatalf("%v (% x) is not encoded: %v", x, v.Data, err)
				}
				if again[i].Null != v.Null || !bytes.Equal(again[i].Data, v.Data) {
					t.Fatalf("%v: % x became % x", x, v.Data, again[i].Data)
				}
			}
			b, err := l.AppendRow(nil, again)
			if err != nil {
				t.Fatal(err)
			}
			r := NewReader(bytes.NewReader(b), l)
			r.OpenFile = func(string) (io.ReadCloser, error) { return nil, nil }
			if back, err := all(r); err != nil || len(back) != 1 {
				t.Fatalf("%d rows, %v", len(back), err)
			}
		}
	})
}

func TestImportsOnlyStdlib(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		ast, err := parser.ParseFile(gotoken.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range ast.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if first, _, _ := strings.Cut(path, "/"); strings.Contains(first, ".") {
				t.Errorf("%s imports %s: package bcp may import only the standard library", f, path)
			}
		}
	}
}
