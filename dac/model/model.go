package model

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"
)

// ErrFormat is a model.xml that is damaged, or of a form not known here.
var ErrFormat = errors.New("not a valid model")

// Model is the contents of a model.xml.
type Model struct {
	SchemaVersion string // rises with the features used; see [NewestSchemaVersion]
	Provider      string // DspName; see [Model.Platform]
	CollationLCID int
	CaseSensitive bool // of the names, by the database's collation

	// CustomData is the header, which only packages built from a project have:
	// settings, SQLCMD variables and references to other projects.
	CustomData []CustomData
	Elements   []*Element
}

// CustomData is one entry of the header.
type CustomData struct {
	Category, Type string
	Metadata       []Metadata
}

// Metadata is a name and a value of a [CustomData].
type Metadata struct{ Name, Value string }

// Element is one object, or a part of one.
type Element struct {
	Type string // such as "SqlTable"
	// Name is the full name, each part in brackets. It is empty for a part that
	// needs none and for a constraint named by the server; see
	// [Element.InlineName].
	Name string
	ID   int // Disambiguator: what a [Reference] can point at; 0 is none

	Properties    []Property
	Relationships []Relationship
	Annotations   []*Annotation
	Attached      []int // the IDs of annotations on other elements
}

// Property is a value of an element or an annotation.
type Property struct {
	Name, Value string
	// Script tells a value of T-SQL, kept to the character, line ends included.
	// The file has another form for it.
	Script   bool
	Settings *ScriptSettings // of a Script; nil when the file has none
}

// ScriptSettings are the options that a script was created under.
type ScriptSettings struct{ QuotedIdentifiers, AnsiNulls bool }

// Relationship is a named list of parts, or of references to other elements.
type Relationship struct {
	Name    string
	Entries []Entry
}

// Entry holds one of its fields. It is empty for a dependency that has no
// element, such as a column of a function's returned table.
type Entry struct {
	Element   *Element
	Reference *Reference
	// Unresolved is a name the database did not resolve, once for each kind of
	// object it could be.
	Unresolved []*Annotation
}

// Reference names another element, spelled as that element is.
type Reference struct {
	Name     string
	External string // "BuiltIns" for a system object, or the file name of another package
	ID       int    // beside a name, or alone for an element without one
}

// Annotation is a note on an element. Those with an ID can be attached to a
// second element, such as the column of an inline constraint.
type Annotation struct {
	Type, Name string
	ID         int
	Properties []Property
}

func findProperty(ps []Property, name string) *Property {
	for i := range ps {
		if ps[i].Name == name {
			return &ps[i]
		}
	}
	return nil
}

// Property is the property of that name, nil when the file leaves it out: it
// then has its default, which [View] knows.
func (e *Element) Property(name string) *Property { return findProperty(e.Properties, name) }

// Property is the property of that name, or nil.
func (a *Annotation) Property(name string) *Property { return findProperty(a.Properties, name) }

// Relationship is the entries of the relationship of that name.
func (e *Element) Relationship(name string) []Entry {
	for i := range e.Relationships {
		if e.Relationships[i].Name == name {
			return e.Relationships[i].Entries
		}
	}
	return nil
}

// Annotation is the first annotation of a type, or nil.
func (e *Element) Annotation(typ string) *Annotation {
	for _, a := range e.Annotations {
		if a.Type == typ {
			return a
		}
	}
	return nil
}

// Types of annotations.
const (
	annNotTrusted       = "IsNotTrustedPropertyAnnotation"
	annOnline           = "OnlinePropertyAnnotation"
	annUnresolved       = "PersistedResolvableAnnotation"
	annInlineConstraint = "SqlInlineConstraintAnnotation"
	annInlineIndex      = "SqlInlineIndexAnnotation"
	annModuleText       = "SysCommentsObjectAnnotation"
)

// IsNotTrusted tells a check or foreign key constraint that the server has not
// checked against all rows.
func (e *Element) IsNotTrusted() bool { return e.Annotation(annNotTrusted) != nil }

// InlineName reports whether a constraint has no name of its own, and gives the
// one the server made up for it, empty when the file has none.
func (e *Element) InlineName() (name string, inline bool) {
	a := e.Annotation(annInlineConstraint)
	if e.Name != "" || a == nil {
		return "", false
	}
	return a.Name, true
}

// CurrentValue is the last value an identity column or a sequence gave when the
// package was made; false when the file does not say.
func (e *Element) CurrentValue() (Number, bool) {
	a := e.Annotation(annOnline)
	if a == nil {
		return "", false
	}
	p := a.Property("Value")
	if p == nil || !Number(p.Value).valid() {
		return "", false
	}
	return Number(p.Value), true
}

// ModuleText is the CREATE statement of a view, procedure, function or trigger
// as its author wrote it, but for white space at its end. It is false when the
// file does not have the head of the statement, or when its parts do not add up
// to the length the file gives.
func (e *Element) ModuleText() (string, bool) {
	if f := e.Relationship("FunctionBody"); len(f) == 1 && f[0].Element != nil {
		e = f[0].Element
	}
	a := e.Annotation(annModuleText)
	body := e.Property("BodyScript")
	if body == nil {
		body = e.Property("QueryScript")
	}
	if a == nil || body == nil {
		return "", false
	}
	head, length := a.Property("HeaderContents"), a.Property("Length")
	if head == nil || length == nil {
		return "", false
	}
	s := head.Value + body.Value
	if foot := a.Property("FooterContents"); foot != nil {
		s += foot.Value
	}
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return s, length.Value == strconv.Itoa(n)
}

// Platform is the product a model is for.
type Platform struct {
	Major int  // of SQL Server, such as 13 for 2016; 0 for Azure
	Azure bool // Azure SQL Database
}

// Platform reads the product from Provider.
func (m *Model) Platform() (Platform, error) {
	s, ok := strings.CutPrefix(m.Provider, "Microsoft.Data.Tools.Schema.Sql.Sql")
	if s, ok2 := strings.CutSuffix(s, "DatabaseSchemaProvider"); ok && ok2 {
		if s == "AzureV12" {
			return Platform{Azure: true}, nil
		}
		if n, err := strconv.Atoi(s); err == nil && n >= 90 && n%10 == 0 {
			return Platform{Major: n / 10}, nil
		}
	}
	return Platform{}, fmt.Errorf("model: %w: unknown platform %q", ErrFormat, m.Provider)
}

// all calls f for every element, a parent before its parts, with the outermost
// element that holds it.
func (m *Model) all(f func(top, e *Element)) {
	var walk func(top, e *Element)
	walk = func(top, e *Element) {
		f(top, e)
		for _, r := range e.Relationships {
			for _, n := range r.Entries {
				if n.Element != nil {
					walk(top, n.Element)
				}
			}
		}
	}
	for _, e := range m.Elements {
		walk(e, e)
	}
}

// Index finds elements by name and by ID. It does not follow later changes to
// the model.
type Index struct {
	byName map[string][]*Element
	byID   map[int]*Element
}

// Index makes an [Index] of the elements and their parts.
func (m *Model) Index() *Index {
	x := &Index{byName: map[string][]*Element{}, byID: map[int]*Element{}}
	m.all(func(_, e *Element) {
		if e.Name != "" {
			x.byName[e.Name] = append(x.byName[e.Name], e)
		}
		if e.ID != 0 {
			x.byID[e.ID] = e
		}
		for _, a := range e.Annotations {
			if a.ID != 0 {
				x.byID[a.ID] = e
			}
		}
	})
	return x
}

// Named is the elements of a name, spelled exactly so. There can be several: a
// login and its user, a table and its full-text index.
func (x *Index) Named(name string) []*Element { return x.byName[name] }

// ByID is the element that has an ID, or has the annotation that has it; nil
// when there is none.
func (x *Index) ByID(id int) *Element { return x.byID[id] }

// Find is what a reference points at. It is empty when that is a system object
// or in another package, and otherwise only in a damaged model.
func (x *Index) Find(r Reference) []*Element {
	if r.External != "" {
		return nil
	}
	if r.ID != 0 {
		if e := x.byID[r.ID]; e != nil && (r.Name == "" || e.Name == r.Name) {
			return []*Element{e}
		}
		return nil
	}
	return x.byName[r.Name]
}

// SplitName takes the brackets off the parts of a name.
func SplitName(name string) ([]string, error) {
	var parts []string
	for s := name; ; {
		if !strings.HasPrefix(s, "[") {
			break
		}
		s = s[1:]
		var b strings.Builder
		for {
			i := strings.IndexByte(s, ']')
			if i < 0 {
				return nil, fmt.Errorf("model: %w: name %q", ErrFormat, name)
			}
			b.WriteString(s[:i])
			if s = s[i+1:]; !strings.HasPrefix(s, "]") {
				break
			}
			b.WriteByte(']')
			s = s[1:]
		}
		parts = append(parts, b.String())
		if s == "" {
			return parts, nil
		}
		if !strings.HasPrefix(s, ".") {
			break
		}
		s = s[1:]
	}
	return nil, fmt.Errorf("model: %w: name %q", ErrFormat, name)
}

// JoinName is the reverse of [SplitName].
func JoinName(parts ...string) string {
	var b strings.Builder
	for i, p := range parts {
		if i > 0 {
			b.WriteByte('.')
		}
		b.WriteString("[" + strings.ReplaceAll(p, "]", "]]") + "]")
	}
	return b.String()
}
