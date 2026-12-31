package model

import (
	"bytes"
	"errors"
	"go/parser"
	gotoken "go/token"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/radix29/gosmo/dac/dacpac"
)

func corpusFiles(t testing.TB) []string {
	t.Helper()
	files, err := filepath.Glob("../testdata/packages/*/*.*pac")
	if err != nil || len(files) < 40 {
		t.Fatalf("%d packages, %v", len(files), err)
	}
	return files
}

func corpusModel(t testing.TB, file string) []byte {
	t.Helper()
	p, err := dacpac.Open(file, dacpac.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	b, err := p.Read(dacpac.KindModel)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustRead(t testing.TB, b []byte) *Model {
	t.Helper()
	m, err := Read(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func written(t testing.TB, m *Model) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := m.Write(&b); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// Every model Microsoft wrote is read, known in full, and written back to the
// same bytes.
func TestCorpusRoundTrip(t *testing.T) {
	for _, file := range corpusFiles(t) {
		b := corpusModel(t, file)
		m := mustRead(t, b)
		got := written(t, m)
		if strings.Contains(file, "projects") { // built on Windows, with CR LF between the tags
			b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
			got = bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n"))
		}
		if !bytes.Equal(got, b) {
			i := 0
			for i < min(len(got), len(b)) && got[i] == b[i] {
				i++
			}
			from := max(0, i-80)
			t.Errorf("%s differs at byte %d:\n got %q\nwant %q", file, i, got[from:min(len(got), i+80)], b[from:min(len(b), i+80)])
		}
		for _, p := range m.Check() {
			t.Errorf("%s: %s", file, p)
		}
		m.all(func(_, e *Element) {
			for _, err := range readView(e, reflect.New(elementViews[e.Type]).Elem(), true) {
				t.Errorf("%s: %s: %v", file, e.label(), err)
			}
		})
	}
}

// Every field of every view is a name that Microsoft has written: a guessed one
// would read as its default for ever.
func TestEveryFieldIsInTheCorpus(t *testing.T) {
	seen := map[string]bool{}
	for _, file := range corpusFiles(t) {
		mustRead(t, corpusModel(t, file)).all(func(_, e *Element) {
			view := elementViews[e.Type].Name()
			seen[e.Type] = true
			for _, p := range e.Properties {
				seen[view+"."+p.Name] = true
			}
			for _, r := range e.Relationships {
				seen[view+"."+r.Name] = true
			}
		})
	}
	for typ, view := range elementViews {
		if !seen[typ] {
			t.Errorf("no element of type %s", typ)
		}
		for _, f := range viewTypes[view].fields {
			if name := view.Name() + "." + f.name; !seen[name] {
				seen[name] = true // once
				t.Errorf("%s is in no package", name)
			}
		}
	}
}

// A default that does not parse would show only on an element without the value.
func TestDefaultsParse(t *testing.T) {
	for _, view := range elementViews {
		for i := range view.NumField() {
			f := view.Field(i)
			tag, ok := f.Tag.Lookup("dac")
			def, isDefault := strings.CutPrefix(tag, "default=")
			switch {
			case !ok || tag == "required":
			case !isDefault || isRelation(f.Type):
				t.Errorf("%s.%s has the tag %q", view.Name(), f.Name, tag)
			default:
				v := reflect.New(f.Type).Elem()
				if err := setProperty(v, Property{Value: def}); err != nil || v.IsZero() {
					t.Errorf("%s.%s has the default %q: %v", view.Name(), f.Name, def, err)
				}
			}
		}
	}
}

func find[T any](t *testing.T, m *Model, typ, name string) T {
	t.Helper()
	for _, e := range m.Elements {
		if e.Type == typ && e.Name == name {
			v, err := View[T](e)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
	}
	t.Fatalf("no %s %s", typ, name)
	panic("unreachable")
}

func TestViewsOfKnownObjects(t *testing.T) {
	m := mustRead(t, corpusModel(t, "../testdata/packages/17/schema.dacpac"))
	if p, err := m.Platform(); err != nil || p != (Platform{Major: 17}) || m.CollationLCID != 1033 || m.CaseSensitive {
		t.Errorf("platform %v, %v; collation %d, %v", p, err, m.CollationLCID, m.CaseSensitive)
	}
	x := m.Index()

	table := find[Table](t, m, "SqlTable", "[sales].[Customer]")
	if table.Schema.Name != "[sales]" || table.LockEscalation != EscalateNever || !table.IsChangeTrackingOn || table.Filegroup != nil {
		t.Errorf("table %+v", table)
	}
	id, err := View[Column](table.Columns[0])
	if err != nil {
		t.Fatal(err)
	}
	if id.IsNullable || !id.IsIdentity || id.TypeSpecifier.Type != (Reference{Name: "[int]", External: "BuiltIns"}) {
		t.Errorf("column %+v", id)
	}

	fk := find[ForeignKey](t, m, "SqlForeignKeyConstraint", "[sales].[FK_Order_Customer]")
	if fk.OnDeleteAction != Cascade || fk.OnUpdateAction != NoAction || x.Find(fk.ForeignTable)[0] != table.Element {
		t.Errorf("foreign key %+v", fk)
	}
	index := find[TableIndex](t, m, "SqlIndex", "[sales].[Order].[CX_Order]")
	if !index.IsClustered || index.IsUnique || !index.DoAllowRowLocks || index.PartitionScheme == nil || index.PartitionScheme.Name != "[ps_year]" ||
		len(index.ColumnSpecifications) != 2 || !index.ColumnSpecifications[0].IsAscending || index.ColumnSpecifications[1].IsAscending ||
		len(index.DataCompressionOptions) != 3 || index.DataCompressionOptions[0].CompressionLevel != CompressPage {
		t.Errorf("index %+v", index)
	}
	seq := find[Sequence](t, m, "SqlSequence", "[sales].[OrderNo]")
	if seq.StartValue != "" || seq.MinValue != "100" || seq.Increment != "5" || !seq.IsCycling || !seq.IsCached || seq.CacheSize != 20 {
		t.Errorf("sequence %+v", seq)
	}
	trigger := find[Trigger](t, m, "SqlDmlTrigger", "[sales].[TR_Order2]")
	if trigger.InsertOrderRestriction != OrderFirst || !trigger.IsCaller {
		t.Errorf("trigger %+v", trigger)
	}
	proc := find[Procedure](t, m, "SqlProcedure", "[sales].[Place]")
	if proc.IsCaller || proc.User == nil || proc.User.Name != "[app_user]" || len(proc.Parameters) != 6 ||
		proc.Parameters[1].DefaultExpressionScript.Text != "NULL" || !proc.Parameters[2].IsReadOnly || !proc.Parameters[5].IsOutput {
		t.Errorf("procedure %+v", proc)
	}

	trusted, untrusted := 0, 0
	for _, e := range m.Elements {
		if e.Type != "SqlCheckConstraint" {
			continue
		}
		if e.IsNotTrusted() {
			untrusted++
		} else {
			trusted++
		}
		if name, inline := e.InlineName(); inline != (e.Name == "") || inline && !strings.Contains(name, "[CK__") {
			t.Errorf("%s has the inline name %q, %v", e.label(), name, inline)
		}
	}
	if trusted == 0 || untrusted != 3 {
		t.Errorf("%d trusted check constraints, %d untrusted", trusted, untrusted)
	}
	if v, ok := find[Sequence](t, m, "SqlSequence", "[dbo].[Plain]").CurrentValue(); !ok || v != "1" {
		t.Errorf("current value %q, %v", v, ok)
	}

	options := mustRead(t, corpusModel(t, "../testdata/packages/17/options.dacpac"))
	db, err := View[DatabaseOptions](options.Elements[slices.IndexFunc(options.Elements, func(e *Element) bool { return e.Type == "SqlDatabaseOptions" })])
	if err != nil {
		t.Fatal(err)
	}
	if db.ServiceBrokerOption != BrokerDisabled || db.RecoveryMode != RecoveryBulkLogged || db.IsAutoCreateStatisticsOn ||
		db.QueryStoreDesiredState == nil || *db.QueryStoreDesiredState != QueryStoreReadOnly ||
		db.ParameterSniffingForSecondary == nil || *db.ParameterSniffingForSecondary || !db.ParameterSniffing {
		t.Errorf("options %+v", db)
	}
}

// Every module's parts add up to the length Microsoft gives, and its odd
// characters are those of the source.
func TestModuleText(t *testing.T) {
	n := 0
	for _, file := range corpusFiles(t) {
		if strings.Contains(file, "projects") {
			continue // CR LF or LF: the build's text is not the one it counted
		}
		m := mustRead(t, corpusModel(t, file))
		for _, e := range m.Elements {
			_, isModule := reflect.New(elementViews[e.Type]).Elem().Type().FieldByName("IsAnsiNullsOn")
			if !isModule || e.Type == "SqlTable" || e.Type == "SqlDatabaseOptions" {
				continue
			}
			n++
			if s, ok := e.ModuleText(); !ok {
				t.Errorf("%s: %s: %q", file, e.label(), s)
			}
		}
	}
	if n < 100 {
		t.Errorf("only %d modules", n)
	}
	m := mustRead(t, corpusModel(t, "../testdata/packages/13/options.dacpac"))
	const want = "CREATE PROCEDURE dbo.LineEnds\r\nAS\r\nSELECT N'a\r\nb\nc\rd\x01\x1fe]]>f\t\u0085\u2028\U0001f600';"
	p := find[Procedure](t, m, "SqlProcedure", "[dbo].[LineEnds]")
	if got, ok := p.ModuleText(); !ok || got != want {
		t.Errorf("got  %q, %v\nwant %q", got, ok, want)
	}
	p.Element.Annotations[0].Property("Length").Value = "5"
	if _, ok := p.ModuleText(); ok {
		t.Error("a text of another length than the file gives was returned as whole")
	}
}

const head = `<?xml version="1.0" encoding="utf-8"?>
<DataSchemaModel FileFormatVersion="1.2" SchemaVersion="2.9" DspName="Microsoft.Data.Tools.Schema.Sql.Sql130DatabaseSchemaProvider" CollationLcid="1033" CollationCaseSensitive="False" xmlns="` + namespace + `">`

func doc(elements string) string {
	return head + "<Model>" + elements + "</Model></DataSchemaModel>"
}

func TestReadRefuses(t *testing.T) {
	for name, s := range map[string]string{
		"nothing":                   "",
		"only a declaration":        `<?xml version="1.0"?>`,
		"another document":          `<DacType/>`,
		"no namespace":              strings.Replace(doc(""), namespace, "", 1),
		"another version":           strings.Replace(doc(""), `"1.2"`, `"1.3"`, 1),
		"another encoding":          strings.Replace(doc(""), "utf-8", "utf-16", 1),
		"no Model":                  head + "</DataSchemaModel>",
		"two Models":                strings.Replace(doc(""), "<Model>", "<Model/><Model>", 1),
		"a document type":           "<!DOCTYPE x>" + doc(""),
		"text after it":             doc("") + "x",
		"a second document":         doc("") + "<x/>",
		"an unknown tag":            doc(`<Object/>`),
		"an unknown attribute":      doc(`<Element Type="SqlTable" Color="red"/>`),
		"an attribute twice":        doc(`<Element Type="a" Type="b"/>`),
		"attributes not apart":      doc(`<Element Type="a"Name="b"/>`),
		"an attribute unquoted":     doc(`<Element Type=a/>`),
		"no type":                   doc(`<Element Name="[a]"/>`),
		"text":                      doc(`<Element Type="a">b</Element>`),
		"the wrong end":             doc(`<Element Type="a"></Entry>`),
		"no end":                    head + "<Model>",
		"a number that is not one":  doc(`<Element Type="a" Disambiguator="x"/>`),
		"a number of zero":          doc(`<Element Type="a" Disambiguator="0"/>`),
		"a property twice":          doc(`<Element Type="a"><Property Name="p" Value="1"/><Property Name="p" Value="2"/></Element>`),
		"a property without value":  doc(`<Element Type="a"><Property Name="p"/></Element>`),
		"a property with two":       doc(`<Element Type="a"><Property Name="p" Value="1"><Value>2</Value></Property></Element>`),
		"half the settings":         doc(`<Element Type="a"><Property Name="p"><Value AnsiNulls="true">2</Value></Property></Element>`),
		"a relationship twice":      doc(`<Element Type="a"><Relationship Name="r"/><Relationship Name="r"/></Element>`),
		"an entry with two":         doc(`<Element Type="a"><Relationship Name="r"><Entry><References Name="[a]"/><References Name="[b]"/></Entry></Relationship></Element>`),
		"an entry with two kinds":   doc(`<Element Type="a"><Relationship Name="r"><Entry><Annotation Type="b"/><References Name="[b]"/></Entry></Relationship></Element>`),
		"a reference to nothing":    doc(`<Element Type="a"><Relationship Name="r"><Entry><References/></Entry></Relationship></Element>`),
		"an unknown entity":         doc(`<Element Type="&nbsp;"/>`),
		"half a surrogate pair":     doc(`<Element Type="&#xD800;"/>`),
		"a character out of range":  doc(`<Element Type="&#x110000;"/>`),
		"text that is not UTF-8":    doc("<Element Type=\"\xff\"/>"),
		"a script that is not":      doc("<Element Type=\"a\"><Property Name=\"p\"><Value><![CDATA[\xff]]></Value></Property></Element>"),
		"a < in a value":            doc(`<Element Type="a<b"/>`),
		"a CDATA without end":       head + "<Model><![CDATA[",
		"elements nested too often": doc(strings.Repeat(`<Element Type="a"><Relationship Name="r"><Entry>`, 1000)),
	} {
		if m, err := Read(strings.NewReader(s)); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: %v, %v", name, m, err)
		}
	}
}

func TestReadAccepts(t *testing.T) {
	const want = "a\r\nb\rc<&\x01 ]]> d"
	m := mustRead(t, []byte("\ufeff"+strings.Replace(doc("<!-- <![CDATA[ --><Element\r\n\tType = 'SqlRule' Name=\"[&lt;&#x5D;]\" ><Property Name=\"p\">"+
		"<Value>a\r\n<!-- no -->b\rc&lt;<![CDATA[&]]>&#1; <![CDATA[]]]]><![CDATA[>]]> d</Value></Property></Element >"), "xmlns=", `xmlns:xsi="x" xmlns=`, 1)))
	e := m.Elements[0]
	if e.Type != "SqlRule" || e.Name != "[<]]" || e.Property("p").Value != want || !e.Property("p").Script {
		t.Errorf("%+v", e)
	}
	again := mustRead(t, written(t, m))
	if !reflect.DeepEqual(again, m) {
		t.Errorf("written and read again: %+v", again.Elements[0])
	}
}

// Cut short anywhere, a model is refused; and a failing disk is not called a
// damaged file.
func TestReadCutShort(t *testing.T) {
	b := written(t, mustRead(t, corpusModel(t, "../testdata/packages/17/search.dacpac")))
	for i := range len(b) {
		if _, err := Read(bytes.NewReader(b[:i])); !errors.Is(err, ErrFormat) {
			t.Fatalf("the first %d of %d bytes: %v", i, len(b), err)
		}
	}
	broken := errors.New("disk")
	for i := 0; i < len(b); i += 97 {
		_, err := Read(io.MultiReader(bytes.NewReader(b[:i]), iotest.ErrReader(broken)))
		if !errors.Is(err, broken) || errors.Is(err, ErrFormat) {
			t.Fatalf("an error after %d bytes: %v", i, err)
		}
	}
	if m, err := Read(iotest.OneByteReader(bytes.NewReader(b))); err != nil || !bytes.Equal(written(t, m), b) {
		t.Errorf("a byte at a time: %v", err)
	}
}

func TestWriteRefuses(t *testing.T) {
	for name, e := range map[string]*Element{
		"no type":             {Name: "[a]"},
		"not UTF-8":           {Type: "a", Name: "\xff"},
		"a nameless property": {Type: "a", Properties: []Property{{Value: "v"}}},
		"an empty reference":  {Type: "a", Relationships: []Relationship{{Name: "r", Entries: []Entry{{Reference: &Reference{}}}}}},
	} {
		if err := (&Model{Elements: []*Element{e}}).Write(io.Discard); err == nil {
			t.Errorf("%s: written", name)
		}
	}
	broken := errors.New("disk")
	if err := (&Model{}).Write(failing{broken}); !errors.Is(err, broken) {
		t.Errorf("a failing writer: %v", err)
	}
}

type failing struct{ err error }

func (f failing) Write([]byte) (int, error) { return 0, f.err }

const pk = `<Element Type="SqlPrimaryKeyConstraint" Name="[dbo].[PK]"%s>%s<Relationship Name="ColumnSpecifications"><Entry><Element Type="SqlIndexedColumnSpecification">` +
	`<Relationship Name="Column"><Entry><References Name="[dbo].[T].[a]"/></Entry></Relationship></Element></Entry></Relationship>` +
	`<Relationship Name="DefiningTable"><Entry><References Name="[dbo].[T]"/></Entry></Relationship>%s</Element>`

const tableT = `<Element Type="SqlTable" Name="[dbo].[T]"><Relationship Name="Columns"><Entry><Element Type="SqlSimpleColumn" Name="[dbo].[T].[a]">` +
	`<Relationship Name="TypeSpecifier"><Entry><Element Type="SqlTypeSpecifier"><Relationship Name="Type"><Entry><References ExternalSource="BuiltIns" Name="[int]"/></Entry></Relationship></Element></Entry></Relationship>` +
	`</Element></Entry></Relationship><Relationship Name="Schema"><Entry><References ExternalSource="BuiltIns" Name="[dbo]"/></Entry></Relationship></Element>`

func key(attrs, before, after string) string {
	s := strings.Replace(pk, "%s", attrs, 1)
	return strings.Replace(strings.Replace(s, "%s", before, 1), "%s", after, 1)
}

func TestCheck(t *testing.T) {
	property := func(name, value string) string { return `<Property Name="` + name + `" Value="` + value + `"/>` }
	for _, c := range []struct{ name, model, want string }{
		{"nothing wrong", doc(tableT + key("", "", "")), ""},
		{"an unknown type", doc(`<Element Type="SqlNew" Name="[n]"/>`), "SqlNew [n]: unknown type"},
		{"an unknown property", doc(tableT + key("", property("IsNew", "True"), "")), "unknown property IsNew"},
		{"an unknown relationship", doc(tableT + key("", "", `<Relationship Name="New"/>`)), "unknown relationship New"},
		{"a property as a relationship", doc(tableT + key("", "", `<Relationship Name="IsClustered"/>`)), "unknown relationship IsClustered"},
		{"an unknown annotation", doc(tableT + key("", "", `<Annotation Type="New"/>`)), "unknown annotation New"},
		{"an unknown property of one", doc(tableT + key("", "", `<Annotation Type="IsNotTrustedPropertyAnnotation">`+property("x", "")+`</Annotation>`)), "unknown property x of annotation"},
		{"a value of the wrong kind", doc(tableT + key("", property("IsClustered", "maybe"), "")), `property IsClustered: "maybe" is not True or False`},
		{"a number that is not one", doc(tableT + key("", property("FillFactor", "x"), "")), `property FillFactor: "x" is not a whole number`},
		{"something missing", doc(`<Element Type="SqlRule" Name="[r]"/>`), "it has no Schema"},
		{"a wrong part", doc(strings.Replace(tableT+key("", "", ""), "SqlIndexedColumnSpecification", "SqlTypeSpecifier", 1)), "unknown part SqlTypeSpecifier"},
		{"something in a part", doc(strings.Replace(tableT, `[a]">`, `[a]">`+property("IsNew", "1"), 1)), "SqlTable [dbo].[T]: SqlSimpleColumn [dbo].[T].[a]: unknown property IsNew"},
		{"a dangling name", doc(key("", "", "")), "DefiningTable refers to [dbo].[T], which is not there"},
		{"a dangling number", doc(tableT + key("", "", `<AttachedAnnotation Disambiguator="4"/>`)), "number 4, which is not there"},
		{"a number twice", doc(tableT + key(` Disambiguator="4"`, "", `<Annotation Type="IsNotTrustedPropertyAnnotation" Disambiguator="4"/>`)), "a second element or annotation with the number 4"},
		{"a newer schema", strings.Replace(doc(""), "2.9", "3.10", 1), `unknown schema version "3.10"`},
		{"another platform", strings.Replace(doc(""), "Sql130", "SqlDw", 1), "unknown platform"},
		{"another header", strings.Replace(doc(""), "<Model>", `<Header><CustomData Category="New"/></Header><Model>`, 1), `unknown header "New"`},
	} {
		m := mustRead(t, []byte(c.model))
		var got []string
		for _, p := range m.Check() {
			got = append(got, p.String())
		}
		if all := strings.Join(got, "\n"); !strings.Contains(all, c.want) || c.want == "" && all != "" {
			t.Errorf("%s: %q, want %q", c.name, all, c.want)
		}
		if !reflect.DeepEqual(mustRead(t, written(t, m)), m) {
			t.Errorf("%s: it was not kept", c.name)
		}
	}
}

func TestViewRefuses(t *testing.T) {
	m := mustRead(t, []byte(doc(tableT+strings.Replace(key("", "", ""), `[a]"/>`, `[a]"/></Entry><Entry><References Name="[dbo].[T].[a]"/>`, 1))))
	if _, err := View[TableIndex](m.Elements[0]); err == nil {
		t.Error("a table was viewed as an index")
	}
	if _, err := View[string](m.Elements[0]); err == nil {
		t.Error("a table was viewed as a string")
	}
	if _, err := View[PrimaryKey](m.Elements[1]); err == nil || !strings.Contains(err.Error(), "2 entries and not one") {
		t.Errorf("a key column of two columns: %v", err)
	}
}

func TestPlatform(t *testing.T) {
	for in, want := range map[string]Platform{"Sql130": {Major: 13}, "Sql90": {Major: 9}, "Sql170": {Major: 17}, "SqlAzureV12": {Azure: true}, "SqlDwUnified": {}, "Sql135": {}} {
		got, err := (&Model{Provider: "Microsoft.Data.Tools.Schema.Sql." + in + "DatabaseSchemaProvider"}).Platform()
		if got != want || (err != nil) != (want == Platform{}) {
			t.Errorf("%s: %v, %v", in, got, err)
		}
	}
}

func TestNumber(t *testing.T) {
	for s, want := range map[string]bool{"1": true, "-1": true, "99999999999999999999999999999999999999": true, "1.5": true, "1E-05": true,
		"": false, "-": false, "--1": false, "1 ": false, "0x1": false, "NaN": false, "Inf": false, "1;": false, "1_0": false} {
		if Number(s).valid() != want {
			t.Errorf("%q: %v", s, !want)
		}
	}
}

func TestNames(t *testing.T) {
	for name, parts := range map[string][]string{
		"[a]": {"a"}, "[a.b].[c]]d]": {"a.b", "c]d"}, "[]]]": {"]"}, "[]": {""}, "[dbo].[p].[@x]": {"dbo", "p", "@x"},
	} {
		if got, err := SplitName(name); err != nil || !slices.Equal(got, parts) {
			t.Errorf("SplitName(%s) = %q, %v", name, got, err)
		}
		if got := JoinName(parts...); got != name {
			t.Errorf("JoinName(%q) = %s", parts, got)
		}
	}
	for _, name := range []string{"", "a", "[a", "[a]b", "[a].", "[a].b", "[a]]", "[a]..[b]"} {
		if got, err := SplitName(name); !errors.Is(err, ErrFormat) {
			t.Errorf("SplitName(%s) = %q, %v", name, got, err)
		}
	}
	for _, file := range corpusFiles(t) {
		for _, e := range mustRead(t, corpusModel(t, file)).Elements {
			if e.Name == "" {
				continue
			}
			if parts, err := SplitName(e.Name); err != nil || JoinName(parts...) != e.Name {
				t.Errorf("%s: %s: %q, %v", file, e.label(), parts, err)
			}
		}
	}
}

func FuzzRead(f *testing.F) {
	for _, name := range []string{"17/search", "17/options", "projects/shop"} {
		f.Add(corpusModel(f, "../testdata/packages/"+name+".dacpac"))
	}
	f.Add([]byte(doc(tableT + key("", "", ""))))
	f.Fuzz(func(t *testing.T, b []byte) {
		m, err := Read(bytes.NewReader(b))
		if err != nil {
			if !errors.Is(err, ErrFormat) {
				t.Fatalf("an error of no kind: %v", err)
			}
			return
		}
		m.Check()
		var out bytes.Buffer
		if err := m.Write(&out); err != nil {
			t.Fatal(err)
		}
		again := mustRead(t, out.Bytes())
		if !bytes.Equal(written(t, again), out.Bytes()) {
			t.Fatal("written twice, it differs")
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
				t.Errorf("%s imports %s: package model may import only the standard library", f, path)
			}
		}
	}
}
