package bcp

import (
	"bytes"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/radix29/gosmo/dac/dacpac"
	"github.com/radix29/gosmo/dac/model"
)

const packages = "../testdata/packages"

type dataFile struct {
	name   string
	layout *Layout
	cols   []Column
	table  *dacpac.TableData
	data   []byte
}

func partData(t testing.TB, p *dacpac.Part) []byte {
	t.Helper()
	r, err := p.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// dataFiles is every file of rows in a package.
func dataFiles(t testing.TB, p *dacpac.Package) []dataFile {
	t.Helper()
	r, err := p.OpenModel()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	m, err := model.Read(r)
	if err != nil {
		t.Fatal(err)
	}
	x, found := m.Index(), 0
	var out []dataFile
	for _, e := range m.Elements {
		if e.Type != "SqlTable" {
			continue
		}
		columns, err := x.DataColumns(e)
		if err != nil {
			t.Fatal(err)
		}
		cols := make([]Column, len(columns))
		for i, c := range columns {
			cols[i] = Column(c)
		}
		l, err := NewLayout(cols) // also of tables without rows
		if err != nil {
			t.Fatalf("%s: %v", e.Name, err)
		}
		name, err := model.SplitName(e.Name)
		if err != nil {
			t.Fatal(err)
		}
		td := p.TableData(name[0], name[1])
		if td == nil {
			continue
		}
		found++
		for _, part := range td.Rows {
			out = append(out, dataFile{part.Name, l, cols, td, partData(t, part)})
		}
	}
	if found != len(p.Tables) {
		t.Fatalf("%d tables with rows, the model has %d of them", len(p.Tables), found)
	}
	return out
}

func (f *dataFile) reader() *Reader {
	r := NewReader(bytes.NewReader(f.data), f.layout)
	r.OpenFile = func(id string) (io.ReadCloser, error) {
		if p := f.table.Blob(id); p != nil {
			return p.Open()
		}
		return nil, nil
	}
	return r
}

// TestCorpus reads every file of rows that Microsoft's tool made, takes each value
// to its Go form and back, and writes the same bytes again.
func TestCorpus(t *testing.T) {
	files, err := filepath.Glob(packages + "/*/*.bacpac")
	if err != nil || len(files) < 19 {
		t.Fatalf("%d packages, %v", len(files), err)
	}
	types, blobs := map[string]bool{}, 0
	for _, file := range files {
		t.Run(filepath.Base(filepath.Dir(file))+"/"+filepath.Base(file), func(t *testing.T) {
			p, err := dacpac.Open(file, dacpac.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			var rows int64
			for _, f := range dataFiles(t, p) {
				var out []byte
				r := f.reader()
				for {
					row, err := r.Read()
					if err == io.EOF {
						break
					}
					if err != nil {
						t.Fatalf("%s: %v", f.name, err)
					}
					rows++
					again := make([]Value, len(row))
					for i, v := range row {
						x, err := f.layout.Decode(i, v)
						if err != nil {
							t.Fatalf("%s: %v", f.name, err)
						}
						if again[i], err = f.layout.Encode(i, x); err != nil {
							t.Fatalf("%s: %v", f.name, err)
						}
						if !bytes.Equal(again[i].Data, v.Data) || again[i].Null != v.Null {
							t.Fatalf("%s: row %d, %s: %v is % .60x and becomes % .60x", f.name, rows, f.cols[i].Name, x, v.Data, again[i].Data)
						}
						if f.layout.WantsFile(i, v) != (v.File != "") {
							t.Errorf("%s: a value of %d bytes, in a file: %v", f.name, len(v.Data), v.File != "")
						}
						if v.File != "" {
							blobs++
						}
						again[i].File = v.File
						types[fmt.Sprintf("%s nullable=%t null=%t", f.cols[i].Type, f.cols[i].Nullable, v.Null)] = true
						if x, ok := x.(Variant); ok {
							types["variant "+x.Type] = true
						}
					}
					if out, err = f.layout.AppendRow(out, again); err != nil {
						t.Fatalf("%s: %v", f.name, err)
					}
				}
				if !bytes.Equal(out, f.data) {
					t.Errorf("%s: written again, it differs", f.name)
				}
			}
			var want int64 // a package without rows does not say so
			if s := p.Origin.Statistics; s != nil {
				want = s.TableRowCount
			}
			if rows != want {
				t.Errorf("%d rows, Origin.xml says %d", rows, want)
			}
		})
	}
	if blobs == 0 {
		t.Error("no value in a file of its own")
	}
	// The corpus must have every type, NULL included, or the test says little.
	for typ := range conversions {
		want := []string{typ + " nullable=false null=false", typ + " nullable=true null=false", typ + " nullable=true null=true"}
		switch typ {
		case "timestamp": // the same as rowversion
			continue
		case "sysname":
			want = want[:1]
		case "rowversion": // the server never stores a NULL
			want = want[:2]
		}
		for _, w := range want {
			if !types[w] {
				t.Errorf("not in the corpus: %s", w)
			}
		}
	}
	for _, v := range variantTypes {
		if !types["variant "+v.name] {
			t.Errorf("no sql_variant of type %s", v.name)
		}
	}
}

// TestCorpusValues compares what is read with the source, testdata/corpus/types.sql.
func TestCorpusValues(t *testing.T) {
	p, err := dacpac.Open(packages+"/17/types.bacpac", dacpac.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	got := map[string][]string{} // by table and column, in the order of the first column
	for _, f := range dataFiles(t, p) {
		if f.table.Table == "Large" {
			continue
		}
		r := f.reader()
		for {
			row, err := r.Read()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			for i, v := range row {
				x, err := f.layout.Decode(i, v)
				if err != nil {
					t.Fatal(err)
				}
				s := fmt.Sprint(x)
				if b, ok := x.([]byte); ok {
					s = fmt.Sprintf("%x", b)
				}
				if len(s) > 80 {
					s = s[:80]
				}
				key := f.table.Table + "." + f.cols[i].Name
				got[key] = append(got[key], s)
			}
		}
	}
	for key, want := range map[string]string{
		"Numbers.id":  "10|20|25",
		"Numbers.ti":  "0|1|7",
		"Numbers.si":  "-32768|1|7",
		"Numbers.inn": "-2147483648|<nil>|<nil>",
		"Numbers.bi":  "-9223372036854775808|1|7",
		"Numbers.b":   "false|true|true",
		"Numbers.r":   "-3.4e+38|1|7",
		"Numbers.f":   "-1.79e+308|0.1|7",
		"Numbers.d":   "-99999999999999999999999999999999999999|0|7",
		"Numbers.dn":  "-0.99999999999999999999999999999999999999|<nil>|<nil>",
		"Numbers.n":   "-99999999999999.9999|0.0000|7.0000",
		"Numbers.m":   "-922337203685477.5808|0.0000|7.0000",
		"Numbers.smn": "-0.0001|<nil>|<nil>",
		"Times.d":     "0001-01-01 00:00:00 +0000 UTC|9999-12-31 00:00:00 +0000 UTC|2024-02-29 00:00:00 +0000 UTC",
		"Times.t3":    "0s|23h59m59.999s|<nil>",
		"Times.t7":    "0s|23h59m59.9999999s|<nil>",
		"Times.d27":   "0001-01-01 00:00:00 +0000 UTC|9999-12-31 23:59:59.9999999 +0000 UTC|<nil>",
		"Times.o0":    "0001-01-02 00:00:00 +0000 +0000|9999-12-31 09:59:59 -1400 -1400|2024-02-29 12:34:56 +0545 +0545",
		"Times.dt":    "1753-01-01 00:00:00 +0000 UTC|9999-12-31 23:59:59.997 +0000 UTC|2024-02-29 12:34:56.003 +0000 UTC",
		"Times.sd":    "1900-01-01 00:00:00 +0000 UTC|2079-06-06 23:59:00 +0000 UTC|2024-02-29 12:34:00 +0000 UTC",
		"Texts.c":     "        |abc     |12345678",
		"Texts.vcn":   "|x  |<nil>",
		"Texts.nvc":   "|😀 \uFFFDx|" + strings.Repeat("n", 50),
		"Texts.x":     `|<a b="1">é漢</a>|<r/>`,
		"Binaries.b":  "00000000|ffffffff|01000000",
		"Binaries.vb": "|ffff|01",
		"Binaries.u":  "00000000-0000-0000-0000-000000000000|00112233-4455-6677-8899-AABBCCDDEEFF|6F9619FF-8B86-D011-B42D-00C04FC964FF",
		"Aliased.pr":  "1.125|0.000",
		"Aliased.prn": "-1.125|<nil>",
		"Jsons.jn":    "[]|<nil>",
	} {
		if g := strings.Join(got[key], "|"); g != want {
			t.Errorf("%s: %q, want %q", key, g, want)
		}
	}
	var variants []string
	for _, f := range dataFiles(t, p) {
		if f.table.Table != "Variants" {
			continue
		}
		for r := f.reader(); ; {
			row, err := r.Read()
			if err == io.EOF {
				break
			}
			for i := 1; err == nil && i < len(row); i++ {
				var x any
				if x, err = f.layout.Decode(i, row[i]); err == nil {
					if v, ok := x.(Variant); ok {
						if b, ok := v.Value.([]byte); ok {
							v.Value = fmt.Sprintf("%x", b)
						}
						variants = append(variants, fmt.Sprintf("%s(%d,%d,%d) %v", v.Type, v.Precision, v.Scale, v.MaxLength, v.Value))
					}
				}
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	want := []string{"int(0,0,0) -1", "bigint(0,0,0) 1", "smallint(0,0,0) 2", "tinyint(0,0,0) 3", "bit(0,0,0) true",
		"decimal(5,2,0) 1.25", "numeric(38,10,0) -1.5000000000", "money(0,0,0) 1.5000", "smallmoney(0,0,0) -1.5000",
		"float(0,0,0) 0.1", "real(0,0,0) 0.5", "date(0,0,0) 2024-02-29 00:00:00 +0000 UTC", "time(0,3,0) 12h34m56.789s",
		"datetime2(0,2,0) 2024-02-29 12:34:56.78 +0000 UTC", "datetimeoffset(0,7,0) 2024-02-29 12:34:56.1234567 +0545 +0545",
		"datetime(0,0,0) 2024-02-29 12:34:56.003 +0000 UTC", "smalldatetime(0,0,0) 2024-02-29 12:34:00 +0000 UTC",
		"char(0,0,5) 6162632020", "varchar(0,0,4) 636166e9", "nchar(0,0,10) 漢    ", "nvarchar(0,0,6) 漢😀",
		"binary(0,0,4) 01020000", "varbinary(0,0,1) 01", "uniqueidentifier(0,0,0) 00112233-4455-6677-8899-AABBCCDDEEFF",
		"varchar(0,0,0) ", "nvarchar(0,0,6) Мир", "varchar(0,0,3) cce8f0"}
	if !reflect.DeepEqual(variants, want) {
		t.Errorf("variants:\n%s\nwant\n%s", strings.Join(variants, "\n"), strings.Join(want, "\n"))
	}
}
