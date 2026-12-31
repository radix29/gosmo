package oracle

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// node is one XML element of model.xml, with nothing interpreted.
type node struct {
	XMLName  xml.Name
	Attrs    []xml.Attr `xml:",any,attr"`
	Text     string     `xml:",chardata"`
	Children []*node    `xml:",any"`
}

func (n *node) attr(name string) string {
	for _, a := range n.Attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func (n *node) child(name string) *node {
	for _, c := range n.Children {
		if c.XMLName.Local == name {
			return c
		}
	}
	return nil
}

// named is the first child of the given kind and Name.
func (n *node) named(kind, name string) *node {
	for _, c := range n.Children {
		if c.XMLName.Local == kind && c.attr("Name") == name {
			return c
		}
	}
	return nil
}

// property is the value of a Property, from its attribute or its Value child.
func (n *node) property(name string) string {
	p := n.named("Property", name)
	if p == nil {
		return ""
	}
	if v := p.child("Value"); v != nil {
		return v.Text
	}
	return p.attr("Value")
}

// entries are the Element and References nodes of a Relationship.
func (n *node) entries(relationship string) []*node {
	r := n.named("Relationship", relationship)
	if r == nil {
		return nil
	}
	var out []*node
	for _, e := range r.Children {
		out = append(out, e.Children...)
	}
	return out
}

// ReadPart reads one part of a package.
func ReadPart(file, part string) ([]byte, error) {
	z, err := zip.OpenReader(file)
	if err != nil {
		return nil, fmt.Errorf("oracle: open %s: %w", file, err)
	}
	defer z.Close()
	f, err := z.Open(part)
	if err != nil {
		return nil, fmt.Errorf("oracle: open %s: %w", file, err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("oracle: read %s of %s: %w", part, file, err)
	}
	return b, nil
}

// controlRef is a control character as Microsoft writes it, against the rules of
// XML 1.0.
var controlRef = regexp.MustCompile(`&#x(?:[1-8BCEF]|1[0-9A-F]);`)

// readable makes b fit for encoding/xml, which refuses a controlRef: it becomes
// text of the same length.
func readable(b []byte) []byte {
	return controlRef.ReplaceAllFunc(b, func(ref []byte) []byte { return append([]byte{'~'}, ref[1:]...) })
}

func parseModel(b []byte) (root, model *node, err error) {
	root = new(node)
	// encoding/xml would also read CR LF as LF, and a changed line end in a
	// module would go unnoticed.
	b = bytes.ReplaceAll(readable(b), []byte{'\r'}, []byte("\ue00d"))
	if err := xml.Unmarshal(b, root); err != nil {
		return nil, nil, fmt.Errorf("oracle: read model.xml: %w", err)
	}
	if model = root.child("Model"); model == nil {
		return nil, nil, errors.New("oracle: model.xml has no Model")
	}
	return root, model, nil
}

// ModelDiff compares two model.xml as sets of elements: "-" lines are in a
// only, "+" lines in b only. Left out is what differs between two extractions
// of equal databases: the names the server made up, the random passwords that
// stand in for real ones, and the numbers that tie an annotation to its element
// (compared by what they point at).
func ModelDiff(a, b []byte) ([]string, error) {
	ea, err := canonicalModel(a)
	if err != nil {
		return nil, err
	}
	eb, err := canonicalModel(b)
	if err != nil {
		return nil, err
	}
	return sortedDiff(ea, eb), nil
}

// sortedDiff compares two sorted lists as multisets.
func sortedDiff(a, b []string) []string {
	var out []string
	for len(a) > 0 || len(b) > 0 {
		switch {
		case len(b) == 0 || len(a) > 0 && a[0] < b[0]:
			out, a = append(out, "- "+a[0]), a[1:]
		case len(a) == 0 || b[0] < a[0]:
			out, b = append(out, "+ "+b[0]), b[1:]
		default:
			a, b = a[1:], b[1:]
		}
	}
	return out
}

func canonicalModel(b []byte) ([]string, error) {
	root, model, err := parseModel(b)
	if err != nil {
		return nil, err
	}
	c := canon{targets: map[string]*node{}}
	for _, e := range model.Children {
		// A number belongs to the element, or to an annotation on it.
		if d := e.attr("Disambiguator"); d != "" {
			c.targets[d] = e
		}
		for _, an := range e.Children {
			if d := an.attr("Disambiguator"); d != "" && an.XMLName.Local == "Annotation" {
				c.targets[d] = e
			}
		}
	}
	// The collation rules the names; platform and schema version are the
	// writer's, and follow from the elements.
	out := []string{"DataSchemaModel CollationLcid=" + root.attr("CollationLcid") + " CollationCaseSensitive=" + root.attr("CollationCaseSensitive")}
	for _, e := range model.Children {
		out = append(out, c.text(e, false))
	}
	slices.Sort(out)
	return out, nil
}

// graphIndex is the index the server makes for a node or edge table, under a
// new name each time.
var graphIndex = regexp.MustCompile(`GRAPH_UNIQUE_INDEX_[0-9A-F]{32}`)

type canon struct {
	targets map[string]*node // by Disambiguator
}

// text renders n on one line. With inTarget it is what a Disambiguator points
// at, whose own numbers are left out: they may point back.
func (c canon) text(n *node, inTarget bool) string {
	var s strings.Builder
	s.WriteString(n.XMLName.Local)
	kind := n.XMLName.Local
	systemNamed := kind == "Annotation" && n.attr("Type") == "SqlInlineConstraintAnnotation"
	attrs := slices.Clone(n.Attrs)
	slices.SortFunc(attrs, func(a, b xml.Attr) int { return strings.Compare(a.Name.Local, b.Name.Local) })
	for _, a := range attrs {
		switch {
		case a.Name.Local == "Name" && systemNamed:
		case a.Name.Local == "Value" && kind == "Property" && n.attr("Name") == "Password":
			// Of a login or an application role: random, new in each package.
			s.WriteString(" Value=random")
		case a.Name.Local == "Disambiguator":
			// Beside a name the number says nothing more, and is written for
			// one of two equal databases only.
			if kind != "References" && kind != "AttachedAnnotation" || inTarget || n.attr("Name") != "" {
				continue
			}
			if t := c.targets[a.Value]; t != nil {
				fmt.Fprintf(&s, " ->(%s)", c.text(t, true))
			} else {
				s.WriteString(" ->(nothing)")
			}
		default:
			fmt.Fprintf(&s, " %s=%q", a.Name.Local, graphIndex.ReplaceAllString(a.Value, "GRAPH_UNIQUE_INDEX"))
		}
	}
	if len(n.Children) == 0 && n.Text != "" {
		fmt.Fprintf(&s, " %q", n.Text)
	}
	if len(n.Children) > 0 {
		var kids []string
		for _, k := range n.Children {
			kids = append(kids, c.text(k, inTarget))
		}
		// The entries of a relationship are in an order that counts, columns
		// above all; the rest, a list of dependencies and the messages of a
		// contract are sets.
		if kind != "Relationship" || strings.HasSuffix(n.attr("Name"), "Dependencies") || n.attr("Name") == "Messages" {
			slices.Sort(kids)
		}
		s.WriteString(" {" + strings.Join(kids, "; ") + "}")
	}
	return s.String()
}
