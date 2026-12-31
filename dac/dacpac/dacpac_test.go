package dacpac

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/radix29/gosmo/dac/internal/oracle"
)

const corpusDir = "../testdata/packages"

func corpusFiles(t testing.TB) []string {
	t.Helper()
	files, err := filepath.Glob(corpusDir + "/*/*.*pac")
	if err != nil || len(files) < 40 {
		t.Fatalf("found %d corpus packages: %v", len(files), err)
	}
	return files
}

func open(t testing.TB, file string) *Package {
	t.Helper()
	p, err := Open(file, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	return p
}

func contents(t testing.TB, p *Part) []byte {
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

// rebuild writes p's contents with a Writer.
func rebuild(t testing.TB, p *Package) []byte {
	t.Helper()
	var out bytes.Buffer
	w := NewWriter(&out)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	r, err := p.OpenModel()
	must(err)
	defer r.Close()
	m, err := w.CreateModel()
	must(err)
	_, err = io.Copy(m, r)
	must(err)
	for _, k := range []Kind{KindPreDeploy, KindPostDeploy, KindRefactorLog} {
		b, err := p.Read(k)
		must(err)
		if b != nil {
			must(w.AddScript(k, b))
		}
	}
	for _, td := range p.Tables {
		for _, part := range slices.Concat(td.Rows, td.Blobs) {
			c, err := Compress(contents(t, part), flate.DefaultCompression)
			must(err)
			if part.Kind == KindRows {
				must(w.AddRows(td.Schema, td.Table, c))
			} else {
				_, _, file := classify(part.Name)
				must(w.AddBlob(td.Schema, td.Table, file[len("BlobData-"):len(file)-len(".BIN")], c))
			}
		}
	}
	w.Metadata, w.Origin = p.Metadata, p.Origin
	w.Origin.StreamVersions, w.Origin.Checksums = nil, nil
	// Some packages without data have version 3.1.0.0 too: the project-built ones
	// and 14/server.dacpac.
	if p.Origin.ContainsExportedData || p.Origin.PackageVersion != "3.1.0.0" {
		w.Origin.PackageVersion = ""
	}
	must(w.Close())
	return out.Bytes()
}

// TestCorpusRoundTrip reads each of Microsoft's packages, writes it again and
// compares the parts byte for byte with the originals, read by other code.
func TestCorpusRoundTrip(t *testing.T) {
	for _, file := range corpusFiles(t) {
		t.Run(strings.TrimPrefix(file, corpusDir+"/"), func(t *testing.T) {
			t.Parallel()
			p := open(t, file)
			if err := p.VerifyModel(); err != nil {
				t.Error(err)
			}
			b := rebuild(t, p)
			q, err := NewReader(bytes.NewReader(b), int64(len(b)), Limits{})
			if err != nil {
				t.Fatal(err)
			}
			names := func(p *Package) []string {
				var out []string
				for _, part := range p.Parts {
					out = append(out, part.Name)
				}
				slices.Sort(out)
				return out
			}
			// Our numbering of a table's files is ours: compare how many there are.
			if len(q.Parts) != len(p.Parts) {
				t.Errorf("parts:\n%q\nwant\n%q", names(q), names(p))
			}
			for _, part := range p.Parts {
				want, err := oracle.ReadPart(file, part.Name)
				if err != nil {
					t.Fatal(err)
				}
				if part.Size != int64(len(want)) || !bytes.Equal(contents(t, part), want) {
					t.Errorf("%s is read wrong", part.Name)
				}
				switch part.Kind {
				case KindOther:
					t.Errorf("%s is not known", part.Name)
				case KindRows, KindBlob, KindRelationships:
					// Below, by table.
				case KindOrigin:
					// Microsoft writes local time with 7 digits, and an absent End.
					got, _ := q.Read(KindOrigin)
					if normalXML(got) != normalXML(want) {
						t.Errorf("Origin.xml:\n%s\nwant\n%s", got, want)
					}
				default:
					got, err := q.Read(part.Kind)
					if err != nil {
						t.Error(err)
					} else if normalXML(got) != normalXML(want) {
						t.Errorf("%s:\n%.2000s\nwant\n%.2000s", part.Name, got, want)
					}
				}
			}
			for i, td := range p.Tables {
				qd := q.Tables[i]
				if qd.Schema != td.Schema || qd.Table != td.Table || len(qd.Rows) != len(td.Rows) || len(qd.Blobs) != len(td.Blobs) {
					t.Errorf("table %+v, want %+v", qd, td)
					continue
				}
				for j, part := range slices.Concat(td.Rows, td.Blobs) {
					if got := slices.Concat(qd.Rows, qd.Blobs)[j]; !bytes.Equal(contents(t, got), contents(t, part)) {
						t.Errorf("%s differs from %s", got.Name, part.Name)
					}
				}
				if raw := strings.Split(td.Rows[0].Name, "/")[1]; folderName(td.Schema, td.Table) != raw {
					t.Errorf("folder %q, want %q", folderName(td.Schema, td.Table), raw)
				}
				if q.TableData(td.Schema, td.Table) != qd || q.TableData(td.Schema, td.Table+"x") != nil {
					t.Errorf("TableData does not find %s", td.Folder)
				}
			}
			if q.DataSize() != p.DataSize() {
				t.Errorf("data size %d, want %d", q.DataSize(), p.DataSize())
			}
		})
	}
}

// normalXML drops what means the same in XML: the line ends of the Windows and
// Linux builds of Microsoft's tool, and white space that Go writes escaped.
func normalXML(b []byte) string {
	return strings.NewReplacer("\r\n", "\n", "&#xA;", "\n", "&#x9;", "\t").Replace(string(b))
}

func TestReadsKnownPackages(t *testing.T) {
	p := open(t, corpusDir+"/17/names.bacpac")
	var got [][2]string
	for _, td := range p.Tables {
		got = append(got, [2]string{td.Schema, td.Table})
	}
	want := [][2]string{{"dbo", "-- not a comment */ /*"}, {"dbo", "Item"}, {"dbo", "line\r\nbreak"},
		{"s.dot", "we ird.$%/x"}, {"s]br", "t.[u]"}}
	if !slices.Equal(got, want) {
		t.Errorf("tables %q, want %q", got, want)
	}

	p = open(t, corpusDir+"/17/types.bacpac")
	large := p.TableData("dbo", "Large")
	if len(large.Rows) != 2 || len(large.Blobs) != 1 || large.Blob("9e903d14-e790-4ace-9894-4969a235e1c9") != large.Blobs[0] ||
		large.Blob("other") != nil || large.Blobs[0].Size != 5000000 {
		t.Errorf("dbo.Large: %+v", large)
	}
	if o := p.Origin; !o.ContainsExportedData || o.PackageVersion != "3.1.0.0" || o.Statistics.TableRowCount != 52 ||
		!o.End.IsZero() || o.Start.UTC().Format(time.DateTime) != "2026-12-31 09:59:33" ||
		!slices.Contains(o.ObjectCounts, ObjectCount{"SimpleColumn", 123}) || !strings.HasPrefix(o.ServerVersion, "Microsoft SQL Server 2025") {
		t.Errorf("origin %+v", o)
	}

	p = open(t, corpusDir+"/projects/shop.dacpac")
	if p.Metadata != (Metadata{Name: "shop", Version: "2.1.0.0", Description: "A project-built package"}) {
		t.Errorf("metadata %+v", p.Metadata)
	}
	if o := p.Origin; o.Statistics != nil || o.ServerVersion != "" || o.End.IsZero() {
		t.Errorf("origin %+v", o)
	}
}

// Folder names as Microsoft's Export writes them; the corpus has the rest.
func TestFolderName(t *testing.T) {
	for _, tc := range [][3]string{
		{"dbo", "漢字 😀é", "dbo.%E6%BC%A2%E5%AD%97%20%F0%9F%98%80%C3%A9"},
		{"dbo", "a!'()*~_-.b&c+=@,;:%41", "dbo.a%21%27%28%29%2A~_-.b%26c%2B%3D%40%2C%3B%3A%2541"},
		{"dbo", "..", "dbo..."},
		{"a.b", "c", "a.b.c"},
	} {
		if got := folderName(tc[0], tc[1]); got != tc[2] {
			t.Errorf("folderName(%q, %q) = %q, want %q", tc[0], tc[1], got, tc[2])
		}
		if got, err := decodeFolder(tc[2]); err != nil || got != tc[0]+"."+tc[1] {
			t.Errorf("decodeFolder(%q) = %q, %v", tc[2], got, err)
		}
	}
}

// file is one entry of a hand-made package.
type file struct{ name, text string }

func with(parts map[string]string, more ...file) []file {
	var out []file
	for _, n := range slices.Sorted(maps.Keys(parts)) {
		out = append(out, file{n, parts[n]})
	}
	return append(out, more...)
}

func pack(t testing.TB, files []file, edit func(*zip.FileHeader)) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, f := range files {
		h := &zip.FileHeader{Name: f.name, Method: zip.Deflate}
		if edit != nil {
			edit(h)
		}
		w, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(f.text)); err != nil && !strings.HasSuffix(f.name, "/") {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

const (
	rowsPart = "Data/dbo.T/TableData-000-00000.BCP"
	relHead  = `<Relationships xmlns="` + relsNamespace + `">`
)

func rel(typ, target string) string {
	return `<Relationship Type="` + typ + `" Target="/` + target + `" Id="R1"/>`
}

// small is a package with one table, as its parts.
func small(t testing.TB) map[string]string {
	t.Helper()
	var b bytes.Buffer
	w := NewWriter(&b)
	m, err := w.CreateModel()
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(m, "<DataSchemaModel/>")
	c, err := Compress([]byte("rows"), flate.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.AddRows("dbo", "T", c); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	p, err := NewReader(bytes.NewReader(b.Bytes()), int64(b.Len()), Limits{})
	if err != nil {
		t.Fatal(err)
	}
	parts := map[string]string{}
	for _, part := range p.Parts {
		parts[part.Name] = string(contents(t, part))
	}
	return parts
}

func readBytes(b []byte, l Limits) (*Package, error) {
	return NewReader(bytes.NewReader(b), int64(len(b)), l)
}

func TestOpenRefuses(t *testing.T) {
	base := small(t)
	without := func(name string) map[string]string {
		m := maps.Clone(base)
		if _, ok := m[name]; !ok {
			t.Fatalf("no part %s", name)
		}
		delete(m, name)
		return m
	}
	replaced := func(name, text string) []file { return with(without(name), file{name, text}) }
	origin := base["Origin.xml"]
	for _, tc := range []struct {
		what  string
		files []file
		want  error
	}{
		{"no model", with(without("model.xml")), ErrFormat},
		{"no origin", with(without("Origin.xml")), ErrFormat},
		{"parent folder", with(base, file{"../x", ""}), ErrFormat},
		{"parent folder inside", with(base, file{"Data/../../x", ""}), ErrFormat},
		{"absolute path", with(base, file{"/etc/x", ""}), ErrFormat},
		{"drive", with(base, file{"C:x", ""}), ErrFormat},
		{"backslash", with(base, file{`Data\x`, ""}), ErrFormat},
		{"control character", with(base, file{"a\nb", ""}), ErrFormat},
		{"empty name", with(base, file{"", ""}), ErrFormat},
		{"model twice", with(base, file{"model.xml", "other"}), ErrFormat},
		{"model twice, by case", with(base, file{"MODEL.xml", "other"}), ErrFormat},
		{"origin is not XML", replaced("Origin.xml", "nonsense"), ErrFormat},
		{"origin of another format", replaced("Origin.xml", strings.Replace(origin, "2012/02", "2009/08", 1)), ErrFormat},
		{"metadata is not XML", replaced("DacMetadata.xml", "<DacType"), ErrFormat},
		{"folder name not decodable", with(base, file{"Data/dbo.%zz/TableData-000-00000.BCP", ""}), ErrFormat},
		{"missing data file", with(without(rowsPart)), ErrFormat},
		{"relationship names another table", replaced("_rels/.rels", relHead+rel("table=U", rowsPart)+rel("schema=dbo", rowsPart)+"</Relationships>"), ErrFormat},
		{"relationship without schema", replaced("_rels/.rels", relHead+rel("table=T", rowsPart)+"</Relationships>"), ErrFormat},
		{"unnamed file beside a named one", with(base, file{"Data/dbo.T/TableData-000-00001.BCP", "x"}), ErrFormat},
		{"large metadata", replaced("DacMetadata.xml", strings.Repeat(" ", 2000)), ErrTooLarge},
		{"large model", replaced("model.xml", strings.Repeat(" ", 2000)), ErrTooLarge},
		{"large unknown part", with(base, file{"notes.txt", strings.Repeat(" ", 2000)}), ErrTooLarge},
		{"large value", with(base, file{"Data/dbo.T/BlobData-1.BIN", strings.Repeat(" ", 2000)}), ErrTooLarge},
	} {
		// The limit is just over the real parts.
		most := int64(len(origin)) + 100
		if most >= 2000 {
			t.Fatalf("Origin.xml has grown to %d bytes", len(origin))
		}
		_, err := readBytes(pack(t, tc.files, nil), Limits{Model: most, Other: most, Blob: most})
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", tc.what, err, tc.want)
		}
	}
}

func TestOpenAccepts(t *testing.T) {
	base := small(t)
	lower := maps.Clone(base)
	lower["origin.xml"] = lower["Origin.xml"]
	delete(lower, "Origin.xml")
	noRels := maps.Clone(base)
	noRels["_rels/.rels"] = relHead + "</Relationships>"
	bare := maps.Clone(noRels)
	delete(bare, "DacMetadata.xml")
	delete(bare, "[Content_Types].xml")
	delete(bare, "_rels/.rels")
	for what, files := range map[string][]file{
		"folders and an unknown part": with(base, file{"Data/", ""}, file{"notes.txt", "hello"}),
		"names in another case":       with(lower),
		"empty relationships":         with(noRels),
		"only what must be there":     with(bare),
	} {
		p, err := readBytes(pack(t, files, nil), Limits{})
		if err != nil {
			t.Errorf("%s: %v", what, err)
			continue
		}
		if err := p.VerifyModel(); err != nil {
			t.Errorf("%s: %v", what, err)
		}
		if td := p.TableData("dbo", "T"); td == nil || len(td.Rows) != 1 {
			t.Errorf("%s: dbo.T is %+v", what, td)
		}
		if what == "folders and an unknown part" && p.Parts[len(p.Parts)-1].Kind != KindOther {
			t.Errorf("%s: not reported", what)
		}
	}
}

// A folder does not say which of [a.b].[c] and [a].[b.c] it belongs to; the
// relationships do.
func TestSharedFolder(t *testing.T) {
	base := small(t)
	const part = "Data/a.b.c/TableData-000-00000.BCP"
	delete(base, rowsPart)
	base[part] = "x"
	base["_rels/.rels"] = relHead + rel("table=c", part) + rel("schema=a.b", part) + "</Relationships>"
	p, err := readBytes(pack(t, with(base), nil), Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if p.TableData("a.b", "c") == nil || p.TableData("a", "b.c") != nil {
		t.Error("the rows of [a.b].[c] are given to another table")
	}
}

func TestVerifyModel(t *testing.T) {
	base := small(t)
	changed := maps.Clone(base)
	changed["model.xml"] += " "
	none := maps.Clone(base)
	none["Origin.xml"] = strings.Replace(none["Origin.xml"], modelURI, "/other.xml", 1)
	for what, parts := range map[string]map[string]string{"changed model": changed, "no checksum": none} {
		p, err := readBytes(pack(t, with(parts), nil), Limits{})
		if err != nil {
			t.Fatal(err)
		}
		if err := p.VerifyModel(); !errors.Is(err, ErrChecksum) {
			t.Errorf("%s: %v", what, err)
		}
		if _, err := p.OpenModel(); !errors.Is(err, ErrChecksum) {
			t.Errorf("%s: OpenModel: %v", what, err)
		}
	}
}

func TestDamagedZip(t *testing.T) {
	files := with(small(t))
	good := pack(t, files, nil)
	z, err := zip.NewReader(bytes.NewReader(good), int64(len(good)))
	if err != nil {
		t.Fatal(err)
	}

	// central finds the directory entry of a part.
	central := func(b []byte, name string) int {
		i := bytes.LastIndex(b, []byte(name)) - 46
		if i < 0 || string(b[i:i+4]) != "PK\x01\x02" {
			t.Fatalf("no directory entry for %s", name)
		}
		return i
	}
	at := map[string]uint32{}
	for _, f := range z.File {
		i := central(good, f.Name)
		at[f.Name] = uint32(good[i+42]) | uint32(good[i+43])<<8 | uint32(good[i+44])<<16
	}
	edited := func(name string, off int, v byte) []byte {
		b := bytes.Clone(good)
		b[central(b, name)+off] = v
		return b
	}
	// The unknown part's entry points at the model's bytes.
	overlap := pack(t, append(slices.Clone(files), file{"zz.txt", "0123456789"}), nil)
	i := central(overlap, "zz.txt")
	m := at["model.xml"]
	overlap[i+42], overlap[i+43], overlap[i+44] = byte(m), byte(m>>8), byte(m>>16)

	for what, b := range map[string][]byte{
		"empty": {}, "not a zip": []byte("hello"), "cut short": good[:len(good)-30],
		"overlapping parts": overlap,
		"encrypted":         edited("model.xml", 8, 1),
		"unknown method":    edited("model.xml", 10, 12),
		"past the end":      edited("model.xml", 22, 0x7f),
	} {
		if _, err := readBytes(b, Limits{}); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: %v", what, err)
		}
	}

	// A part longer or shorter than it claims, or changed, ends in an error.
	for what, b := range map[string][]byte{
		"longer than it claims":  edited(rowsPart, 24, 2),
		"shorter than it claims": edited(rowsPart, 24, 9),
		"wrong CRC":              edited(rowsPart, 16, 1),
	} {
		p, err := readBytes(b, Limits{})
		if err != nil {
			t.Errorf("%s: %v", what, err)
			continue
		}
		r, err := p.TableData("dbo", "T").Rows[0].Open()
		if err != nil {
			t.Errorf("%s: %v", what, err)
			continue
		}
		if got, err := io.ReadAll(r); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: read %q, %v", what, got, err)
		}
	}
}

type failingDisk struct{ io.ReaderAt }

var errDisk = errors.New("disk")

func (failingDisk) ReadAt([]byte, int64) (int, error) { return 0, errDisk }

// A failing disk is not a damaged package.
func TestReadErrorIsKept(t *testing.T) {
	_, err := NewReader(failingDisk{}, 1000, Limits{})
	if !errors.Is(err, errDisk) || errors.Is(err, ErrFormat) {
		t.Errorf("%v", err)
	}
	_, err = Open(filepath.Join(t.TempDir(), "none"), Limits{})
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%v", err)
	}
}

func TestWriterRefuses(t *testing.T) {
	c, err := Compress([]byte("x"), flate.DefaultCompression)
	if err != nil {
		t.Fatal(err)
	}
	const id = "9E903D14-E790-4ACE-9894-4969A235E1C9"
	model := func(w *Writer) error { _, err := w.CreateModel(); return err }
	rows := func(schema, name string) func(*Writer) error {
		return func(w *Writer) error { return w.AddRows(schema, name, c) }
	}
	blob := func(id string) func(*Writer) error {
		return func(w *Writer) error { return w.AddBlob("dbo", "T", id, c) }
	}
	meta := func(m Metadata) func(*Writer) error {
		return func(w *Writer) error { w.Metadata = m; return w.Close() }
	}
	for what, steps := range map[string][]func(*Writer) error{
		"no model":                    {(*Writer).Close},
		"two models":                  {model, model},
		"closed twice":                {model, (*Writer).Close, (*Writer).Close},
		"rows after close":            {model, (*Writer).Close, rows("dbo", "T")},
		"tables differing in case":    {rows("dbo", "Item"), rows("dbo", "ITEM")},
		"tables sharing a folder":     {rows("a.b", "c"), rows("a", "b.c")},
		"no schema":                   {rows("", "T")},
		"name XML cannot hold":        {rows("dbo", "a\x01")},
		"broken name":                 {rows("dbo", "a\xff")},
		"not a GUID":                  {blob("../../x")},
		"the same value twice":        {blob(id), blob(strings.ToLower(id))},
		"model as a script":           {func(w *Writer) error { return w.AddScript(KindModel, nil) }},
		"description XML cannot hold": {model, meta(Metadata{Description: "\x02"})},
		"object type": {model, func(w *Writer) error {
			w.Origin.ObjectCounts = []ObjectCount{{Type: "a b"}}
			return w.Close()
		}},
	} {
		w := NewWriter(io.Discard)
		for i, step := range steps {
			err := step(w)
			if last := i == len(steps)-1; (err != nil) != last {
				t.Errorf("%s: step %d: %v", what, i, err)
			}
		}
	}
	if _, err := Compress(nil, 99); err == nil {
		t.Error("level 99 is accepted")
	}
}

func TestWriterNumbersFiles(t *testing.T) {
	c, err := Compress(nil, flate.DefaultCompression)
	if err != nil {
		t.Fatal(err)
	}
	w := NewWriter(io.Discard)
	for range 2 {
		if err := w.AddRows("dbo", "T", c); err != nil {
			t.Fatal(err)
		}
	}
	w.tables["dbo.t"].files = 100000
	if err := w.AddRows("dbo", "T", c); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range w.rels {
		got = append(got, filepath.Base(r.target))
	}
	if want := []string{"TableData-000-00000.BCP", "TableData-000-00001.BCP", "TableData-001-00000.BCP"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func FuzzOpen(f *testing.F) {
	f.Add(pack(f, with(small(f)), nil))
	for _, name := range []string{"13/empty.dacpac", "17/names.bacpac", "projects/shop.dacpac"} {
		b, err := os.ReadFile(filepath.Join(corpusDir, name))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	l := Limits{Model: 1 << 20, Other: 1 << 20, Blob: 1 << 20}
	f.Fuzz(func(t *testing.T, b []byte) {
		p, err := readBytes(b, l)
		if err != nil {
			if !errors.Is(err, ErrFormat) && !errors.Is(err, ErrTooLarge) {
				t.Errorf("unclassified: %v", err)
			}
			return
		}
		if r, err := p.OpenModel(); err == nil {
			r.Close()
		}
		for _, part := range p.Parts {
			r, err := part.Open()
			if err != nil {
				continue
			}
			if n, _ := io.CopyN(io.Discard, r, 1<<20); n > part.Size {
				t.Errorf("%s: read %d bytes of %d", part.Name, n, part.Size)
			}
			r.Close()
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
		ast, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range ast.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if first, _, _ := strings.Cut(path, "/"); strings.Contains(first, ".") {
				t.Errorf("%s imports %s: package dacpac may import only the standard library", f, path)
			}
		}
	}
}
