package dacpac

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
)

var (
	// ErrFormat is a file that is not a package, or a damaged one.
	ErrFormat = errors.New("not a valid package")
	// ErrChecksum is a model that does not match the checksum in Origin.xml, or
	// a package without one. Microsoft's tools refuse both.
	ErrChecksum = errors.New("model checksum mismatch")
	// ErrTooLarge is a part over one of the [Limits].
	ErrTooLarge = errors.New("part too large")
)

// Kind says what a part of a package is.
type Kind int

const (
	KindOther         Kind = iota // not known here
	KindModel                     // model.xml
	KindMetadata                  // DacMetadata.xml
	KindOrigin                    // Origin.xml
	KindPreDeploy                 // predeploy.sql
	KindPostDeploy                // postdeploy.sql
	KindRefactorLog               // refactor.xml
	KindRows                      // Data/<table>/TableData-….BCP
	KindBlob                      // Data/<table>/BlobData-<GUID>.BIN, one large value
	KindContentTypes              // [Content_Types].xml
	KindRelationships             // _rels/.rels
)

// fixedNames holds the name of every part that is there at most once.
var fixedNames = map[Kind]string{
	KindModel:         "model.xml",
	KindMetadata:      "DacMetadata.xml",
	KindOrigin:        "Origin.xml",
	KindPreDeploy:     "predeploy.sql",
	KindPostDeploy:    "postdeploy.sql",
	KindRefactorLog:   "refactor.xml",
	KindContentTypes:  "[Content_Types].xml",
	KindRelationships: "_rels/.rels",
}

func (k Kind) String() string {
	switch k {
	case KindRows:
		return "table rows"
	case KindBlob:
		return "large value"
	}
	if n, ok := fixedNames[k]; ok {
		return n
	}
	return "other"
}

// Part is one file of a package.
type Part struct {
	Name           string // as stored, percent-encoding included
	Kind           Kind
	Size           int64 // uncompressed; reading never yields more
	CompressedSize int64

	file *zip.File
}

// Open reads the part. Parts can be read concurrently. A damaged one gives
// [ErrFormat], at the latest in place of io.EOF: only a read to the end has
// checked the contents.
func (p *Part) Open() (io.ReadCloser, error) {
	r, err := p.open()
	if err != nil {
		return nil, fmt.Errorf("dacpac: %w", err)
	}
	r.prefix = "dacpac: "
	return r, nil
}

func (p *Part) open() (*partReader, error) {
	r, err := p.file.Open()
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", p.Name, zipError(err))
	}
	return &partReader{r: r, name: p.Name}, nil
}

type partReader struct {
	r            io.ReadCloser
	prefix, name string
}

func (r *partReader) Read(b []byte) (int, error) {
	n, err := r.r.Read(b)
	if err != nil && err != io.EOF {
		err = fmt.Errorf("%sread %s: %w", r.prefix, r.name, zipError(err))
	}
	return n, err
}

func (r *partReader) Close() error { return r.r.Close() }

// foldName is the form in which two part names are compared: the packaging
// standard ignores the case of ASCII letters.
func foldName(s string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

// classify tells the kind of a part from its name, and for a data file its
// table's folder and its own name.
func classify(name string) (k Kind, folder, file string) {
	fold := foldName(name)
	for k, n := range fixedNames {
		if fold == foldName(n) {
			return k, "", ""
		}
	}
	segs := strings.Split(name, "/")
	if len(segs) != 3 || foldName(segs[0]) != "data" {
		return KindOther, "", ""
	}
	switch file := foldName(segs[2]); {
	case strings.HasPrefix(file, "tabledata-") && strings.HasSuffix(file, ".bcp"):
		return KindRows, segs[1], segs[2]
	case strings.HasPrefix(file, "blobdata-") && strings.HasSuffix(file, ".bin"):
		return KindBlob, segs[1], segs[2]
	}
	return KindOther, "", ""
}

// checkName refuses a part name that could mean a place outside the package,
// should anyone extract it.
func checkName(name string) error {
	for seg := range strings.SplitSeq(name, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("%w: part name %q", ErrFormat, name)
		}
	}
	if strings.ContainsFunc(name, func(r rune) bool { return r < ' ' || r == 0x7f || r == '\\' || r == ':' }) {
		return fmt.Errorf("%w: part name %q", ErrFormat, name)
	}
	return nil
}

// folderName is the folder of a table's files, "schema.table" with everything
// but ASCII letters, digits and "-_.~" percent-encoded. Two tables can share
// one: [a.b].[c] and [a].[b.c].
func folderName(schema, table string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for _, c := range []byte(schema + "." + table) {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', strings.IndexByte("-_.~", c) >= 0:
			b.WriteByte(c)
		default:
			b.Write([]byte{'%', hex[c>>4], hex[c&15]})
		}
	}
	return b.String()
}

func decodeFolder(folder string) (string, error) {
	s, err := url.PathUnescape(folder)
	if err != nil {
		return "", fmt.Errorf("%w: data folder %q: %w", ErrFormat, folder, err)
	}
	return s, nil
}
