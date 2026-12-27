package gosmo

import (
	"math"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestTextLiteral(t *testing.T) {
	enc := func(s string) []uint16 { return utf16.Encode([]rune(s)) }
	for _, c := range []struct {
		name string
		in   []uint16
		want string
	}{
		{"empty", nil, "N''"},
		{"quote", enc("it's"), "N'it''s'"},
		{"tab stays", enc("a\tb"), "N'a\tb'"},
		{"astral", enc("é😀"), "N'é😀'"},
		{"line break", enc("a\r\nGO\n"), "N'a' + NCHAR(13) + NCHAR(10) + N'GO' + NCHAR(10)"},
		{"backslash before a break", enc("a\\\nb"), "N'a\\' + NCHAR(10) + N'b'"},
		{"sqlcmd variable", enc("$(x) $"), "N'$' + N'(x) $'"},
		{"separators", enc("\u2028\ufeff"), "NCHAR(8232) + NCHAR(65279)"},
		{"lone surrogate", []uint16{'a', 0xd83d}, "CAST(0x61003DD8 AS nvarchar(max))"},
		{"reversed pair", []uint16{0xde00, 0xd83d}, "CAST(0x00DE3DD8 AS nvarchar(max))"},
	} {
		if got := textLiteral(c.in); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	if got := textLiteral(enc(strings.Repeat("x\n", 100))); !strings.HasPrefix(got, "CAST(0x78000A00") {
		t.Errorf("many line breaks: %.60s, want the bytes", got)
	}
	// Two nvarchar(4000) operands concatenate to at most 4,000 characters.
	if got := textLiteral(enc(strings.Repeat("x", 3000) + "\n" + strings.Repeat("y", 3000))); !strings.HasPrefix(got, "CAST(N'' AS nvarchar(max)) + ") {
		t.Errorf("a long concatenation has no max operand: %.60s", got)
	}
}

func TestFloatDataLiteral(t *testing.T) {
	for v, want := range map[float64]string{
		0.1:                   "1.0000000000000001E-01",
		math.Copysign(0, -1):  "-0.0000000000000000E+00",
		math.MaxFloat64:       "1.7976931348623157E+308",
		0x1p-1074:             "2.2204460492503131E-16 * 2.2250738585072014E-308",
		float64(float32(0.1)): "1.0000000149011612E-01",
		-2.5e-8:               "-2.4999999999999999E-08",
	} {
		if got, err := floatDataLiteral(v); err != nil || got != want {
			t.Errorf("%v: %s, %v; want %s", v, got, err, want)
		}
	}
	for _, v := range []float64{math.NaN(), math.Inf(1)} {
		if got, err := floatDataLiteral(v); err == nil {
			t.Errorf("%v: %s, want an error: it has no literal", v, got)
		}
	}
}

func TestVectorLiteralTakesTheExactText(t *testing.T) {
	got, err := vectorLiteral("[1.0000001e+003,1.2345678e-003]", "[1000.0000610352,0.0012345678]")
	if want := "N'[1000.00006,0.0012345678]'"; err != nil || got != want {
		t.Errorf("got %s, %v; want %s", got, err, want)
	}
}

// A value written unquoted is checked, whatever returned it.
func TestDataLiteralsRefuseUnexpectedText(t *testing.T) {
	for name, c := range map[string]struct {
		col  dataColumn
		vals []any
	}{
		"number":            {dataColumn{base: "decimal"}, []any{"1); DROP TABLE t --"}},
		"variant number":    {dataColumn{base: "sql_variant"}, []any{"int", int64(10), int64(0), int64(4), nil, []byte{'x', 0}}},
		"variant binary":    {dataColumn{base: "sql_variant"}, []any{"binary", int64(0), int64(0), int64(4), nil, []byte{'0', 0, 'x', 0, ')', 0}}},
		"variant collation": {dataColumn{base: "sql_variant"}, []any{"varchar", int64(0), int64(0), int64(4), "x y", []byte{'x', 0}}},
		"variant type":      {dataColumn{base: "sql_variant"}, []any{"xml", int64(0), int64(0), int64(4), nil, []byte{'x', 0}}},
		"wrong driver type": {dataColumn{base: "int"}, []any{"5"}},
	} {
		if got, err := c.col.literal(c.vals); err == nil {
			t.Errorf("%s: %s, want an error", name, got)
		}
	}
}

func planOf(names ...string) *dataPlan {
	p := &dataPlan{}
	for i, n := range names {
		p.tables = append(p.tables, &dataTable{id: i + 1, schema: "dbo", name: n})
	}
	return p
}

func fkOf(name, from, to string, untrusted, disabled bool) *ForeignKey {
	return &ForeignKey{Name: name, Schema: "dbo", TableName: from, ReferencedSchema: "dbo", ReferencedTable: to,
		IsNotTrusted: untrusted, IsDisabled: disabled}
}

func TestDataPlanOrder(t *testing.T) {
	fks := []*ForeignKey{
		fkOf("fk_child", "a_child", "z_parent", false, false),
		fkOf("fk_self", "tree", "tree", false, false),
		fkOf("fk_un", "a_child", "tree", true, false),
		fkOf("fk_off", "z_parent", "a_child", true, true), // disabled: no order, no cycle
		fkOf("fk_out", "tree", "elsewhere", false, false),
	}
	p := planOf("a_child", "tree", "z_parent")
	if err := p.order(fks, false); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, tb := range p.tables {
		for _, c := range tb.off {
			got = append(got, tb.name+"."+c.name)
			if c.trusted != (c.name == "fk_self") {
				t.Errorf("%s trusted = %v", c.name, c.trusted)
			}
		}
	}
	slices.Sort(got)
	if want := []string{"a_child.fk_un", "tree.fk_self"}; !slices.Equal(got, want) {
		t.Errorf("switched off = %q, want %q", got, want)
	}
	if p.tables[2].name != "a_child" {
		t.Errorf("a_child is table %q of the order, want last", p.tables[2].name)
	}
	if len(p.warnings) != 2 {
		t.Errorf("warnings = %q, want the cycle and the table outside", p.warnings)
	}
	// With the schema, the keys are created after the rows.
	p = planOf("a_child", "tree", "z_parent")
	if err := p.order(fks, true); err != nil {
		t.Fatal(err)
	}
	if p.tables[1].off != nil || p.warnings != nil || p.tables[2].name != "a_child" {
		t.Errorf("with the schema: off %v, warnings %q, last %q", p.tables[1].off, p.warnings, p.tables[2].name)
	}
}

func TestDataPlanWarningsStayComments(t *testing.T) {
	for _, n := range hostileNames {
		p := planOf(n)
		if err := p.order([]*ForeignKey{fkOf(n, n, n, false, false), fkOf(n, n, "x"+n, false, false)}, false); err != nil {
			t.Fatal(err)
		}
		var sb strings.Builder
		p.writeWarnings(&sb)
		for _, l := range strings.FieldsFunc(sb.String(), func(r rune) bool { return r == '\n' || r == '\r' }) {
			if !strings.HasPrefix(l, "-- ") {
				t.Errorf("name %q leaves its comment: %q", n, l)
			}
		}
	}
}
