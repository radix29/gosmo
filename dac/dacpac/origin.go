package dacpac

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// xmlHead starts every part but the model, as Microsoft writes it.
	xmlHead = "\ufeff" + `<?xml version="1.0" encoding="utf-8"?>`

	dacNamespace  = "http://schemas.microsoft.com/sqlserver/dac/Serialization/2012/02"
	relsNamespace = "http://schemas.openxmlformats.org/package/2006/relationships"

	modelURI = "/model.xml"
)

// Metadata is DacMetadata.xml: the application the package holds. Microsoft's
// Export writes version 0.0.0.0.
type Metadata struct {
	Name        string
	Version     string
	Description string
}

// Origin is Origin.xml: where a package came from. Only the checksum of the
// model has an effect; the rest is information.
type Origin struct {
	PackageVersion       string // of the format; the writer's default is Microsoft's
	ContainsExportedData bool   // the writer sets it when there are data files
	StreamVersions       []StreamVersion

	Identity       string    // a GUID, new for each package
	Start, End     time.Time // zero when absent or unreadable; Microsoft's Extract leaves End out
	ProductName    string
	ProductVersion string

	ServerVersion string // @@VERSION of the source; empty for a package built from a project
	ObjectCounts  []ObjectCount

	Statistics *ExportStatistics // nil when absent

	Checksums          []Checksum // set by the writer
	ModelSchemaVersion string     // SchemaVersion of model.xml
}

// StreamVersion is the format version of one kind of content.
type StreamVersion struct {
	Stream  string `xml:"StreamName,attr"`
	Version string `xml:",chardata"`
}

// ObjectCount is how many objects of a type the source had. Type is the model's
// element type without "Sql".
type ObjectCount struct {
	Type  string
	Count int64
}

// ExportStatistics describes the source database.
type ExportStatistics struct {
	SourceDatabaseSize int64 `xml:"SourceDatabaseSize"` // KB
	TableRowCount      int64 `xml:"TableRowCountTotalTag"`
}

// Checksum is the SHA-256 of a part, in hexadecimal.
type Checksum struct {
	URI   string `xml:"Uri,attr"` // "/model.xml"
	Value string `xml:",chardata"`
}

type xmlMetadata struct {
	XMLName     xml.Name `xml:"http://schemas.microsoft.com/sqlserver/dac/Serialization/2012/02 DacType"`
	Name        string
	Version     string
	Description string `xml:",omitempty"`
}

type xmlOrigin struct {
	XMLName           xml.Name `xml:"http://schemas.microsoft.com/sqlserver/dac/Serialization/2012/02 DacOrigin"`
	PackageProperties struct {
		Version              string
		ContainsExportedData bool
		StreamVersions       []StreamVersion `xml:"StreamVersions>Version"`
	}
	Operation struct {
		Identity, Start, End, ProductName, ProductVersion, ProductSchema string
	}
	Server             *xmlServer
	ExportStatistics   *ExportStatistics
	Checksums          []Checksum `xml:"Checksums>Checksum"`
	ModelSchemaVersion string
}

type xmlServer struct {
	ServerVersion string
	ObjectCounts  struct {
		Counts []xmlCount `xml:",any"`
	}
}

type xmlCount struct {
	XMLName xml.Name
	Count   int64 `xml:",chardata"`
}

// noTime is how Microsoft writes a time it does not have.
const noTime = "0001-01-01T00:00:00.0000000"

func parseTime(s string) time.Time {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return noTime
	}
	return t.Format("2006-01-02T15:04:05.0000000-07:00")
}

func decodeXML(name string, b []byte, v any) error {
	if err := xml.Unmarshal(bytes.TrimPrefix(b, []byte("\ufeff")), v); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrFormat, name, err)
	}
	return nil
}

// encodeXML also refuses text XML cannot hold: encoding/xml would put another
// character in its place without a word.
func encodeXML(v any, texts ...string) ([]byte, error) {
	for _, s := range texts {
		if err := checkXMLText(s); err != nil {
			return nil, err
		}
	}
	b, err := xml.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xmlHead+"\n"), b...), nil
}

func checkXMLText(s string) error {
	if !utf8.ValidString(s) || strings.ContainsFunc(s, func(r rune) bool {
		return r < ' ' && r != '\t' && r != '\n' && r != '\r' || r == 0xFFFE || r == 0xFFFF
	}) {
		return fmt.Errorf("%q has a character that XML cannot hold", s)
	}
	return nil
}

func parseMetadata(b []byte) (Metadata, error) {
	var x xmlMetadata
	if err := decodeXML(fixedNames[KindMetadata], b, &x); err != nil {
		return Metadata{}, err
	}
	return Metadata{Name: x.Name, Version: x.Version, Description: x.Description}, nil
}

func (m Metadata) encode() ([]byte, error) {
	return encodeXML(xmlMetadata{Name: m.Name, Version: m.Version, Description: m.Description},
		m.Name, m.Version, m.Description)
}

func parseOrigin(b []byte) (Origin, error) {
	var x xmlOrigin
	if err := decodeXML(fixedNames[KindOrigin], b, &x); err != nil {
		return Origin{}, err
	}
	o := Origin{
		PackageVersion:       x.PackageProperties.Version,
		ContainsExportedData: x.PackageProperties.ContainsExportedData,
		StreamVersions:       x.PackageProperties.StreamVersions,
		Identity:             x.Operation.Identity,
		Start:                parseTime(x.Operation.Start),
		End:                  parseTime(x.Operation.End),
		ProductName:          x.Operation.ProductName,
		ProductVersion:       x.Operation.ProductVersion,
		Statistics:           x.ExportStatistics,
		Checksums:            x.Checksums,
		ModelSchemaVersion:   x.ModelSchemaVersion,
	}
	if x.Server != nil {
		o.ServerVersion = x.Server.ServerVersion
		for _, c := range x.Server.ObjectCounts.Counts {
			o.ObjectCounts = append(o.ObjectCounts, ObjectCount{Type: c.XMLName.Local, Count: c.Count})
		}
	}
	return o, nil
}

func (o Origin) encode() ([]byte, error) {
	var x xmlOrigin
	x.PackageProperties.Version = o.PackageVersion
	x.PackageProperties.ContainsExportedData = o.ContainsExportedData
	x.PackageProperties.StreamVersions = o.StreamVersions
	x.Operation.Identity = o.Identity
	x.Operation.Start, x.Operation.End = formatTime(o.Start), formatTime(o.End)
	x.Operation.ProductName, x.Operation.ProductVersion = o.ProductName, o.ProductVersion
	x.Operation.ProductSchema = dacNamespace
	if o.ServerVersion != "" || len(o.ObjectCounts) > 0 {
		x.Server = &xmlServer{ServerVersion: o.ServerVersion}
		for _, c := range o.ObjectCounts {
			// It becomes an element name, which encoding/xml does not check.
			if c.Type == "" || strings.ContainsFunc(c.Type, func(r rune) bool { return (r|0x20) < 'a' || (r|0x20) > 'z' }) {
				return nil, fmt.Errorf("object type %q is not a word", c.Type)
			}
			x.Server.ObjectCounts.Counts = append(x.Server.ObjectCounts.Counts,
				xmlCount{XMLName: xml.Name{Local: c.Type}, Count: c.Count})
		}
	}
	x.ExportStatistics = o.Statistics
	x.Checksums = o.Checksums
	x.ModelSchemaVersion = o.ModelSchemaVersion
	return encodeXML(x, o.PackageVersion, o.Identity, o.ProductName, o.ProductVersion, o.ServerVersion, o.ModelSchemaVersion)
}
