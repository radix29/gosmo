package dacpac

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"path"
	"strings"
	"time"
)

// Writer writes a package: the model, any scripts and data in any order, then
// [Writer.Close]. Without Close the output is not a package. One goroutine at a
// time may use it; [Compress] is the part of the work to spread.
type Writer struct {
	// Metadata and Origin are written by Close, so both can be filled in as the
	// work goes on. Close sets the checksum, and the versions when left empty.
	Metadata Metadata
	Origin   Origin

	zip     *zip.Writer
	model   hash.Hash
	names   map[string]bool   // folded names of the parts written
	tables  map[string]*table // by folded folder name
	rels    []relationship
	exts    map[string]bool // extensions used
	started time.Time
	closed  bool
}

type table struct {
	schema, name string
	files        int // files of rows so far
}

// relationship names the table of a file of rows. Microsoft writes none for a
// large value.
type relationship struct {
	schema, table, target string
}

// NewWriter starts a package on w. A caller writing a file should write to a
// temporary name and rename it after Close.
func NewWriter(w io.Writer) *Writer {
	return &Writer{zip: zip.NewWriter(w), names: map[string]bool{}, tables: map[string]*table{},
		exts: map[string]bool{}, started: time.Now()}
}

// CompressedPart is the contents of a data file, ready to be written.
type CompressedPart struct {
	data []byte
	size uint64
	crc  uint32
}

// Compress compresses a data file at a level of compress/flate. It can be
// called concurrently.
func Compress(data []byte, level int) (*CompressedPart, error) {
	var b bytes.Buffer
	z, err := flate.NewWriter(&b, level)
	if err != nil {
		return nil, fmt.Errorf("dacpac: compress: %w", err)
	}
	if _, err := z.Write(data); err != nil {
		return nil, fmt.Errorf("dacpac: compress: %w", err)
	}
	if err := z.Close(); err != nil {
		return nil, fmt.Errorf("dacpac: compress: %w", err)
	}
	return &CompressedPart{data: b.Bytes(), size: uint64(len(data)), crc: crc32.ChecksumIEEE(data)}, nil
}

// take reserves a part name.
func (w *Writer) take(name string) error {
	if w.closed {
		return errors.New("the package is closed")
	}
	key := foldName(name)
	if w.names[key] {
		return errors.New("the package has it already")
	}
	w.names[key] = true
	w.exts[strings.TrimPrefix(path.Ext(name), ".")] = true
	return nil
}

func (w *Writer) create(name string) (io.Writer, error) {
	if err := w.take(name); err != nil {
		return nil, err
	}
	return w.zip.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: w.started})
}

func (w *Writer) add(name string, b []byte) error {
	f, err := w.create(name)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return err
}

// CreateModel starts model.xml. Its contents must be written before the next
// call on w.
func (w *Writer) CreateModel() (io.Writer, error) {
	f, err := w.create(fixedNames[KindModel])
	if err != nil {
		return nil, fmt.Errorf("dacpac: write model.xml: %w", err)
	}
	w.model = sha256.New()
	return io.MultiWriter(f, w.model), nil
}

// AddScript writes a [KindPreDeploy], [KindPostDeploy] or [KindRefactorLog].
func (w *Writer) AddScript(k Kind, b []byte) error {
	switch k {
	case KindPreDeploy, KindPostDeploy, KindRefactorLog:
	default:
		return fmt.Errorf("dacpac: %s is not a script", k)
	}
	if err := w.add(fixedNames[k], b); err != nil {
		return fmt.Errorf("dacpac: write %s: %w", k, err)
	}
	return nil
}

// AddRows writes a file of a table's rows, which must end with a whole row.
//
// Two tables cannot both have data when their names differ only in case, or
// join to the same text, as [a.b].[c] and [a].[b.c]: the format gives them the
// same files. Microsoft's Export fails there too.
func (w *Writer) AddRows(schema, name string, p *CompressedPart) error {
	t, err := w.table(schema, name)
	if err == nil {
		file := fmt.Sprintf("TableData-%03d-%05d.BCP", t.files/100000, t.files%100000)
		t.files++
		if err = w.addData(t, file, p); err == nil {
			w.rels = append(w.rels, relationship{t.schema, t.name, "/" + dataName(t, file)})
		}
	}
	if err != nil {
		return fmt.Errorf("dacpac: write rows of %s.%s: %w", schema, name, err)
	}
	return nil
}

// AddBlob writes one large value to a file of its own. id is the GUID its cell
// holds. The table must have rows too: only they tell a reader its name.
func (w *Writer) AddBlob(schema, name, id string, p *CompressedPart) error {
	t, err := w.table(schema, name)
	if err == nil {
		if !isGUID(id) {
			err = fmt.Errorf("%q is not a GUID", id)
		} else {
			err = w.addData(t, "BlobData-"+id+".BIN", p)
		}
	}
	if err != nil {
		return fmt.Errorf("dacpac: write value of %s.%s: %w", schema, name, err)
	}
	return nil
}

func isGUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range []byte(s) {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
		} else if !strings.ContainsRune("0123456789abcdefABCDEF", rune(c)) {
			return false
		}
	}
	return true
}

func (w *Writer) table(schema, name string) (*table, error) {
	if schema == "" || name == "" {
		return nil, errors.New("a table needs a schema and a name")
	}
	for _, s := range []string{schema, name} {
		if err := checkXMLText(s); err != nil {
			return nil, err
		}
	}
	key := foldName(folderName(schema, name))
	t := w.tables[key]
	if t == nil {
		t = &table{schema: schema, name: name}
		w.tables[key] = t
	}
	if t.schema != schema || t.name != name {
		return nil, fmt.Errorf("table %q in schema %q has the same files in a package", t.name, t.schema)
	}
	return t, nil
}

func (w *Writer) addData(t *table, file string, p *CompressedPart) error {
	name := dataName(t, file)
	if err := w.take(name); err != nil {
		return err
	}
	h := &zip.FileHeader{Name: name, Method: zip.Deflate, CRC32: p.crc,
		CompressedSize64: uint64(len(p.data)), UncompressedSize64: p.size}
	//lint:ignore SA1019 CreateRaw writes only the fields this sets, not Modified.
	h.SetModTime(w.started)
	f, err := w.zip.CreateRaw(h)
	if err != nil {
		return err
	}
	_, err = f.Write(p.data)
	return err
}

func dataName(t *table, file string) string {
	return "Data/" + folderName(t.schema, t.name) + "/" + file
}

// Close writes the remaining parts and ends the package. It does not close the
// underlying writer.
func (w *Writer) Close() error {
	if err := w.finish(); err != nil {
		return fmt.Errorf("dacpac: finish package: %w", err)
	}
	return nil
}

func (w *Writer) finish() error {
	if w.closed {
		return errors.New("the package is closed")
	}
	if w.model == nil {
		return errors.New("it has no model")
	}
	b, err := w.Metadata.encode()
	if err != nil {
		return err
	}
	if err := w.add(fixedNames[KindMetadata], b); err != nil {
		return err
	}
	o := &w.Origin
	o.Checksums = []Checksum{{URI: modelURI, Value: strings.ToUpper(hex.EncodeToString(w.model.Sum(nil)))}}
	if len(w.rels) > 0 {
		o.ContainsExportedData = true
	}
	if o.PackageVersion == "" {
		o.PackageVersion = "3.0.0.0"
		if o.ContainsExportedData {
			o.PackageVersion = "3.1.0.0"
		}
	}
	if o.StreamVersions == nil {
		o.StreamVersions = []StreamVersion{{"Data", "2.0.0.0"}, {"DeploymentContributors", "1.0.0.0"}}
	}
	if b, err = o.encode(); err != nil {
		return err
	}
	if err := w.add(fixedNames[KindOrigin], b); err != nil {
		return err
	}
	if len(w.rels) > 0 {
		if err := w.add(fixedNames[KindRelationships], w.relationships()); err != nil {
			return err
		}
	}
	if err := w.add(fixedNames[KindContentTypes], w.contentTypes()); err != nil {
		return err
	}
	w.closed = true
	return w.zip.Close()
}

func (w *Writer) relationships() []byte {
	var b bytes.Buffer
	b.WriteString(xmlHead + `<Relationships xmlns="` + relsNamespace + `">`)
	n := 0
	add := func(typ, value, target string) {
		n++
		b.WriteString(`<Relationship Type="` + typ + `=`)
		xml.EscapeText(&b, []byte(value)) // a bytes.Buffer does not fail
		fmt.Fprintf(&b, `" Target="%s" Id="R%016x" />`, target, n)
	}
	for _, r := range w.rels {
		add("table", r.table, r.target)
		add("schema", r.schema, r.target)
	}
	b.WriteString(`</Relationships>`)
	return b.Bytes()
}

func (w *Writer) contentTypes() []byte {
	var b strings.Builder
	b.WriteString(xmlHead + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">`)
	for _, t := range [][2]string{
		{"xml", "text/xml"}, {"sql", "text/plain"}, {"BCP", "application/octet-stream"}, {"BIN", "application/octet-stream"},
		{"rels", "application/vnd.openxmlformats-package.relationships+xml"},
	} {
		if w.exts[t[0]] {
			b.WriteString(`<Default Extension="` + t[0] + `" ContentType="` + t[1] + `" />`)
		}
	}
	b.WriteString(`</Types>`)
	return []byte(b.String())
}
