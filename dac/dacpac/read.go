package dacpac

import (
	"archive/zip"
	"bytes"
	"cmp"
	"compress/flate"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"slices"
	"strings"
)

// Limits bounds the uncompressed size of parts, in bytes, against a small file
// that unpacks to a huge one. A zero field is its default. Files of rows have
// no limit, since they are streamed and a database has any size; see
// [Package.DataSize].
//
// There is no limit on the compression ratio: rows of repeated text reach the
// highest one the format can give.
type Limits struct {
	Model int64 // model.xml and _rels/.rels; default 1 GiB
	Other int64 // every other part but the data; default 64 MiB
	Blob  int64 // one BlobData file; default 2 GiB, the most a value can have
}

func (l Limits) of(k Kind) int64 {
	switch k {
	case KindModel, KindRelationships:
		return cmp.Or(l.Model, 1<<30)
	case KindRows:
		return math.MaxInt64
	case KindBlob:
		return cmp.Or(l.Blob, 1<<31)
	}
	return cmp.Or(l.Other, 64<<20)
}

// Package is an open package. Its methods can be called concurrently.
type Package struct {
	Metadata Metadata // zero when the package has none
	Origin   Origin
	Parts    []*Part      // every file, those not known here included, in stored order
	Tables   []*TableData // the tables with data files, by folder

	byName   map[string]*Part
	byFolder map[string]*TableData
	close    func() error
}

// TableData is the data files of one table. A table without rows has none.
type TableData struct {
	// Folder is "schema.table", decoded. It does not tell [a.b].[c] from
	// [a].[b.c].
	Folder string
	// Schema and Table are from the package's relationships. Both are empty
	// when it has none for the table, which Microsoft's tools allow.
	Schema, Table string
	Rows          []*Part // by name; independent of each other
	Blobs         []*Part

	byID map[string]*Part // Blobs, by folded file name
}

// Blob is the file of a large value, by the GUID its cell holds; nil when there
// is none.
func (t *TableData) Blob(id string) *Part {
	return t.byID[foldName("BlobData-"+id+".BIN")]
}

// Open opens a package file. It reads the small parts; the model and the data
// are read when asked for, and the checksum is checked then.
func Open(name string, limits Limits) (*Package, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, fmt.Errorf("dacpac: %w", err)
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("dacpac: %w", err)
	}
	p, err := read(f, fi.Size(), limits)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("dacpac: open %s: %w", name, err)
	}
	p.close = f.Close
	return p, nil
}

// NewReader is [Open] for a package that is not a file.
func NewReader(r io.ReaderAt, size int64, limits Limits) (*Package, error) {
	p, err := read(r, size, limits)
	if err != nil {
		return nil, fmt.Errorf("dacpac: open: %w", err)
	}
	return p, nil
}

// Close closes the file that [Open] opened.
func (p *Package) Close() error {
	if p.close == nil {
		return nil
	}
	return p.close()
}

func read(r io.ReaderAt, size int64, limits Limits) (*Package, error) {
	z, err := zip.NewReader(bounded{r, size}, size)
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) { // names are checked below
		return nil, zipError(err)
	}
	p := &Package{byName: map[string]*Part{}, byFolder: map[string]*TableData{}}
	var used []span
	for _, f := range z.File {
		dir := strings.HasSuffix(f.Name, "/")
		if err := checkName(strings.TrimSuffix(f.Name, "/")); err != nil {
			return nil, err
		}
		if dir { // zip tools add these; they hold nothing
			if f.UncompressedSize64 != 0 {
				return nil, fmt.Errorf("%w: folder %s has contents", ErrFormat, f.Name)
			}
			continue
		}
		s, err := spanOf(f, size)
		if err != nil {
			return nil, err
		}
		used = append(used, s)
		if err := p.add(f, limits); err != nil {
			return nil, err
		}
	}
	if err := checkOverlap(used); err != nil {
		return nil, err
	}
	for _, k := range []Kind{KindModel, KindOrigin} {
		if p.Part(k) == nil {
			return nil, fmt.Errorf("%w: it has no %s", ErrFormat, k)
		}
	}
	b, err := p.read(KindOrigin)
	if err != nil {
		return nil, err
	}
	if p.Origin, err = parseOrigin(b); err != nil {
		return nil, err
	}
	if b, err = p.read(KindMetadata); err != nil {
		return nil, err
	}
	if b != nil {
		if p.Metadata, err = parseMetadata(b); err != nil {
			return nil, err
		}
	}
	if err := p.nameTables(); err != nil {
		return nil, err
	}
	p.Tables = slices.SortedFunc(maps.Values(p.byFolder), func(a, b *TableData) int { return strings.Compare(a.Folder, b.Folder) })
	for _, t := range p.Tables {
		byName := func(a, b *Part) int { return strings.Compare(a.Name, b.Name) }
		slices.SortFunc(t.Rows, byName)
		slices.SortFunc(t.Blobs, byName)
	}
	return p, nil
}

// add takes one file of the zip into p.
func (p *Package) add(f *zip.File, limits Limits) error {
	switch {
	case f.Flags&1 != 0:
		return fmt.Errorf("%w: %s is encrypted", ErrFormat, f.Name)
	case f.Method != zip.Store && f.Method != zip.Deflate:
		return fmt.Errorf("%w: %s has compression method %d", ErrFormat, f.Name, f.Method)
	case f.UncompressedSize64 > math.MaxInt64:
		return fmt.Errorf("%w: %s has an impossible size", ErrFormat, f.Name)
	}
	kind, folder, file := classify(f.Name)
	part := &Part{Name: f.Name, Kind: kind, Size: int64(f.UncompressedSize64), CompressedSize: int64(f.CompressedSize64), file: f}
	if most := limits.of(kind); part.Size > most {
		return fmt.Errorf("%w: %s has %d bytes, the limit is %d", ErrTooLarge, f.Name, part.Size, most)
	}
	key := foldName(f.Name)
	if p.byName[key] != nil {
		return fmt.Errorf("%w: it has two parts named %s", ErrFormat, f.Name)
	}
	p.byName[key] = part
	p.Parts = append(p.Parts, part)
	if kind != KindRows && kind != KindBlob {
		return nil
	}
	folder, err := decodeFolder(folder)
	if err != nil {
		return err
	}
	t := p.byFolder[folder]
	if t == nil {
		t = &TableData{Folder: folder, byID: map[string]*Part{}}
		p.byFolder[folder] = t
	}
	if kind == KindRows {
		t.Rows = append(t.Rows, part)
	} else {
		t.Blobs = append(t.Blobs, part)
		t.byID[foldName(file)] = part
	}
	return nil
}

// bounded answers a read outside the file as the end of it. A directory entry can
// give any offset, and archive/zip passes a negative one on: each io.ReaderAt
// then has its own error, which would not be told from a failing disk.
type bounded struct {
	io.ReaderAt
	size int64
}

func (r bounded) ReadAt(b []byte, off int64) (int, error) {
	if off < 0 || off > r.size {
		return 0, io.ErrUnexpectedEOF
	}
	return r.ReaderAt.ReadAt(b, off)
}

// span is where the contents of a part lie in the file.
type span struct {
	start, end int64
	name       string
}

func spanOf(f *zip.File, size int64) (span, error) {
	start, err := f.DataOffset()
	if err != nil {
		return span{}, fmt.Errorf("%s: %w", f.Name, zipError(err))
	}
	if start < 0 || start > size || f.CompressedSize64 > uint64(size-start) {
		return span{}, fmt.Errorf("%w: %s reaches past the end of the file", ErrFormat, f.Name)
	}
	return span{start, start + int64(f.CompressedSize64), f.Name}, nil
}

// checkOverlap refuses parts that share bytes: that is how a small file holds
// many huge parts.
func checkOverlap(used []span) error {
	slices.SortFunc(used, func(a, b span) int { return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(a.end, b.end)) })
	for i := 1; i < len(used); i++ {
		if used[i-1].end > used[i].start {
			return fmt.Errorf("%w: %s and %s overlap", ErrFormat, used[i-1].name, used[i].name)
		}
	}
	return nil
}

// zipError marks damage as ErrFormat, and leaves a failing disk as it is.
func zipError(err error) error {
	_, corrupt := errors.AsType[flate.CorruptInputError](err)
	if corrupt || errors.Is(err, zip.ErrFormat) || errors.Is(err, zip.ErrChecksum) || errors.Is(err, zip.ErrAlgorithm) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("%w: %w", ErrFormat, err)
	}
	return err
}

// nameTables gives the tables their names from the relationships.
func (p *Package) nameTables() error {
	b, err := p.read(KindRelationships)
	if err != nil || b == nil {
		return err
	}
	var x struct {
		XMLName       xml.Name `xml:"http://schemas.openxmlformats.org/package/2006/relationships Relationships"`
		Relationships []struct {
			Type   string `xml:",attr"`
			Target string `xml:",attr"`
		} `xml:"Relationship"`
	}
	if err := decodeXML(fixedNames[KindRelationships], b, &x); err != nil {
		return err
	}
	type name struct{ schema, table *string }
	names := map[string]name{} // by folded part name
	for _, r := range x.Relationships {
		what, value, _ := strings.Cut(r.Type, "=")
		if what != "table" && what != "schema" {
			continue
		}
		key := foldName(strings.TrimPrefix(r.Target, "/"))
		if part := p.byName[key]; part == nil {
			return fmt.Errorf("%w: the data file %s is missing", ErrFormat, r.Target)
		}
		n := names[key]
		if what == "table" {
			n.table = &value
		} else {
			n.schema = &value
		}
		names[key] = n
	}
	for _, t := range p.byFolder {
		// All of a table's rows have the same names, or none has any. Microsoft
		// writes no relationship for a large value.
		for i, part := range t.Rows {
			var schema, table string
			if n, ok := names[foldName(part.Name)]; ok {
				if n.schema == nil || n.table == nil || *n.schema+"."+*n.table != t.Folder {
					return fmt.Errorf("%w: the relationships of %s do not name its table", ErrFormat, part.Name)
				}
				schema, table = *n.schema, *n.table
			}
			if i == 0 {
				t.Schema, t.Table = schema, table
			} else if schema != t.Schema || table != t.Table {
				return fmt.Errorf("%w: the files in folder %s are of more than one table", ErrFormat, t.Folder)
			}
		}
	}
	return nil
}

// Part is the part of a kind that is there at most once; nil when it is not.
func (p *Package) Part(k Kind) *Part {
	return p.byName[foldName(fixedNames[k])]
}

// TableData is the data files of a table, by its exact name; nil when it has
// none. A caller that loads data must also check that no entry of Tables was
// left over: names are matched by case, and a leftover entry is rows lost.
func (p *Package) TableData(schema, table string) *TableData {
	t := p.byFolder[schema+"."+table]
	if t == nil || t.Table != "" && (t.Schema != schema || t.Table != table) {
		return nil
	}
	return t
}

// DataSize is the uncompressed size of all rows and large values.
func (p *Package) DataSize() int64 {
	var n int64
	for _, part := range p.Parts {
		if part.Kind == KindRows || part.Kind == KindBlob {
			if part.Size > math.MaxInt64-n {
				return math.MaxInt64
			}
			n += part.Size
		}
	}
	return n
}

// Read returns the whole contents of a part that is there at most once, such as
// [KindPreDeploy]; nil when it is not. Use [Package.OpenModel] for the model.
func (p *Package) Read(k Kind) ([]byte, error) {
	b, err := p.read(k)
	if err != nil {
		return nil, fmt.Errorf("dacpac: %w", err)
	}
	return b, nil
}

func (p *Package) read(k Kind) ([]byte, error) {
	part := p.Part(k)
	if part == nil {
		return nil, nil
	}
	r, err := part.open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	// The buffer grows with what arrives, not with the size the file claims.
	b := bytes.NewBuffer([]byte{})
	if _, err := io.Copy(b, r); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// VerifyModel checks model.xml against the checksum in Origin.xml. Nothing in a
// package vouches for its rows but the zip's own CRC, checked as they are read.
func (p *Package) VerifyModel() error {
	i := slices.IndexFunc(p.Origin.Checksums, func(c Checksum) bool { return foldName(c.URI) == modelURI })
	if i < 0 {
		return fmt.Errorf("dacpac: %w: Origin.xml has none", ErrChecksum)
	}
	r, err := p.Part(KindModel).open()
	if err != nil {
		return fmt.Errorf("dacpac: %w", err)
	}
	defer r.Close()
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return fmt.Errorf("dacpac: %w", err)
	}
	got, want := hex.EncodeToString(h.Sum(nil)), strings.TrimSpace(p.Origin.Checksums[i].Value)
	if !strings.EqualFold(got, want) {
		return fmt.Errorf("dacpac: %w: Origin.xml has %q, model.xml gives %q", ErrChecksum, want, strings.ToUpper(got))
	}
	return nil
}

// OpenModel reads model.xml, after [Package.VerifyModel].
func (p *Package) OpenModel() (io.ReadCloser, error) {
	if err := p.VerifyModel(); err != nil {
		return nil, err
	}
	return p.Part(KindModel).Open()
}
