package model

import (
	"fmt"
	"io"
	"strconv"
	"strings"
)

const (
	namespace   = "http://schemas.microsoft.com/sqlserver/dac/Serialization/2012/02"
	fileVersion = "1.2"
)

// Read reads a model.xml, to the end of r. It fails with [ErrFormat] on
// anything that a [Model] has no place for.
func Read(r io.Reader) (*Model, error) {
	m, err := (&reader{newScanner(r)}).model()
	if err != nil {
		return nil, fmt.Errorf("model: read: %w", err)
	}
	return m, nil
}

type reader struct{ *scanner }

func (r *reader) unexpected(name, in string) error {
	return r.errorf("unknown tag %s in %s", name, in)
}

// attrs hands the attributes of t to set, which returns false for one that does
// not belong there.
func (r *reader) attrs(t token, set func(name, value string) bool) error {
	for _, a := range t.attrs {
		if !set(a.name, a.value) {
			return r.errorf("attribute %s=%q of %s is not known", a.name, a.value, t.name)
		}
	}
	return nil
}

// children hands each tag inside the one just started to child, which must read
// it to its end. A nil child allows none.
func (r *reader) children(in string, child func(t token) error) error {
	for {
		t, err := r.next()
		if err != nil {
			return err
		}
		switch t.kind {
		case tokenEnd:
			return nil
		case tokenText:
			if strings.Trim(t.text, " \t\r\n") != "" {
				return r.errorf("text in %s", in)
			}
		default:
			if child == nil {
				return r.unexpected(t.name, in)
			}
			if err := child(t); err != nil {
				return err
			}
		}
	}
}

func (r *reader) model() (*Model, error) {
	t, err := r.next()
	if err != nil {
		return nil, err
	}
	if t.name != "DataSchemaModel" {
		return nil, r.errorf("it does not start with a DataSchemaModel")
	}
	m := &Model{}
	var version, ns string
	err = r.attrs(t, func(name, value string) bool {
		ok := true
		switch name {
		case "FileFormatVersion":
			version = value
		case "SchemaVersion":
			m.SchemaVersion = value
		case "DspName":
			m.Provider = value
		case "CollationLcid":
			m.CollationLCID, err = strconv.Atoi(value)
			ok = err == nil
		case "CollationCaseSensitive":
			m.CaseSensitive, ok = parseBool(value)
		case "xmlns":
			ns = value
		default: // a prefix some writers declare and nothing uses
			ok = strings.HasPrefix(name, "xmlns:")
		}
		return ok
	})
	if err != nil {
		return nil, err
	}
	if ns != namespace || version != fileVersion {
		return nil, r.errorf("it is of version %q in namespace %q, known is %q in %q", version, ns, fileVersion, namespace)
	}
	found := false
	err = r.children(t.name, func(t token) error {
		if err := r.attrs(t, func(string, string) bool { return false }); err != nil {
			return err
		}
		switch {
		case t.name == "Header" && !found && m.CustomData == nil:
			return r.children(t.name, func(t token) error { return r.customData(m, t) })
		case t.name == "Model" && !found:
			found = true
			return r.children(t.name, func(t token) error {
				if t.name != "Element" {
					return r.unexpected(t.name, "Model")
				}
				e, err := r.element(t)
				m.Elements = append(m.Elements, e)
				return err
			})
		}
		return r.unexpected(t.name, "DataSchemaModel")
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, r.errorf("it has no Model")
	}
	_, err = r.next() // only the end can follow
	return m, err
}

func (r *reader) customData(m *Model, t token) error {
	if t.name != "CustomData" {
		return r.unexpected(t.name, "Header")
	}
	var c CustomData
	err := r.attrs(t, func(name, value string) bool {
		switch name {
		case "Category":
			c.Category = value
		case "Type":
			c.Type = value
		default:
			return false
		}
		return true
	})
	if err != nil {
		return err
	}
	err = r.children(t.name, func(t token) error {
		if t.name != "Metadata" {
			return r.unexpected(t.name, "CustomData")
		}
		var d Metadata
		err := r.attrs(t, func(name, value string) bool {
			switch name {
			case "Name":
				d.Name = value
			case "Value":
				d.Value = value
			default:
				return false
			}
			return true
		})
		if err != nil {
			return err
		}
		c.Metadata = append(c.Metadata, d)
		return r.children(t.name, nil)
	})
	m.CustomData = append(m.CustomData, c)
	return err
}

func parseBool(s string) (value, ok bool) {
	switch {
	case strings.EqualFold(s, "True"):
		return true, true
	case strings.EqualFold(s, "False"):
		return false, true
	}
	return false, false
}

func parseID(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	return n, err == nil && n > 0
}

func (r *reader) element(t token) (*Element, error) {
	e := &Element{}
	err := r.attrs(t, func(name, value string) bool {
		ok := true
		switch name {
		case "Type":
			e.Type = value
		case "Name":
			e.Name = value
		case "Disambiguator":
			e.ID, ok = parseID(value)
		default:
			ok = false
		}
		return ok
	})
	if err != nil {
		return nil, err
	}
	if e.Type == "" {
		return nil, r.errorf("an Element without a Type")
	}
	return e, r.children(t.name, func(t token) error {
		switch t.name {
		case "Property":
			p, err := r.property(t, e.Properties)
			e.Properties = append(e.Properties, p)
			return err
		case "Relationship":
			var rel Relationship
			if err := r.nameOnly(t, &rel.Name); err != nil {
				return err
			}
			for i := range e.Relationships {
				if e.Relationships[i].Name == rel.Name {
					return r.errorf("%s %s has two relationships %s", e.Type, e.Name, rel.Name)
				}
			}
			err := r.children(t.name, func(t token) error {
				if t.name != "Entry" || len(t.attrs) > 0 {
					return r.unexpected(t.name, "Relationship")
				}
				n, err := r.entry()
				rel.Entries = append(rel.Entries, n)
				return err
			})
			e.Relationships = append(e.Relationships, rel)
			return err
		case "Annotation":
			a, err := r.annotation(t)
			e.Annotations = append(e.Annotations, a)
			return err
		case "AttachedAnnotation":
			id := 0
			err := r.attrs(t, func(name, value string) (ok bool) {
				id, ok = parseID(value)
				return ok && name == "Disambiguator"
			})
			if err != nil {
				return err
			}
			if id == 0 {
				return r.errorf("an AttachedAnnotation without a Disambiguator")
			}
			e.Attached = append(e.Attached, id)
			return r.children(t.name, nil)
		}
		return r.unexpected(t.name, "Element")
	})
}

// nameOnly reads the one attribute of a tag that must have a Name.
func (r *reader) nameOnly(t token, name *string) error {
	if len(t.attrs) != 1 || t.attrs[0].name != "Name" || t.attrs[0].value == "" {
		return r.errorf("a %s that has not just a Name", t.name)
	}
	*name = t.attrs[0].value
	return nil
}

func (r *reader) entry() (n Entry, err error) {
	full := false
	err = r.children("Entry", func(t token) error {
		if full && (n.Unresolved == nil || t.name != "Annotation") {
			return r.errorf("an Entry with two parts")
		}
		full = true
		switch t.name {
		case "Element":
			var err error
			n.Element, err = r.element(t)
			return err
		case "Annotation":
			a, err := r.annotation(t)
			n.Unresolved = append(n.Unresolved, a)
			return err
		case "References":
			n.Reference = &Reference{}
			err := r.attrs(t, func(name, value string) bool {
				ok := true
				switch name {
				case "Name":
					n.Reference.Name = value
				case "ExternalSource":
					n.Reference.External = value
				case "Disambiguator":
					n.Reference.ID, ok = parseID(value)
				default:
					ok = false
				}
				return ok
			})
			if err != nil {
				return err
			}
			if n.Reference.Name == "" && n.Reference.ID == 0 {
				return r.errorf("a reference to nothing")
			}
			return r.children(t.name, nil)
		}
		return r.unexpected(t.name, "Entry")
	})
	return n, err
}

func (r *reader) annotation(t token) (*Annotation, error) {
	a := &Annotation{}
	err := r.attrs(t, func(name, value string) bool {
		ok := true
		switch name {
		case "Type":
			a.Type = value
		case "Name":
			a.Name = value
		case "Disambiguator":
			a.ID, ok = parseID(value)
		default:
			ok = false
		}
		return ok
	})
	if err != nil {
		return nil, err
	}
	if a.Type == "" {
		return nil, r.errorf("an Annotation without a Type")
	}
	return a, r.children(t.name, func(t token) error {
		if t.name != "Property" {
			return r.unexpected(t.name, "Annotation")
		}
		p, err := r.property(t, a.Properties)
		a.Properties = append(a.Properties, p)
		return err
	})
}

// property reads one, which must have another name than those before.
func (r *reader) property(t token, before []Property) (Property, error) {
	var p Property
	hasValue := false
	err := r.attrs(t, func(name, value string) bool {
		switch name {
		case "Name":
			p.Name = value
		case "Value":
			p.Value, hasValue = value, true
		default:
			return false
		}
		return true
	})
	if err != nil {
		return p, err
	}
	if p.Name == "" || findProperty(before, p.Name) != nil {
		return p, r.errorf("a property without a name, or a second %q", p.Name)
	}
	err = r.children(t.name, func(t token) error {
		if t.name != "Value" || hasValue {
			return r.unexpected(t.name, "Property")
		}
		hasValue, p.Script = true, true
		if len(t.attrs) > 0 {
			var s ScriptSettings
			err := r.attrs(t, func(name, value string) (ok bool) {
				switch name {
				case "QuotedIdentifiers":
					s.QuotedIdentifiers, ok = parseBool(value)
				case "AnsiNulls":
					s.AnsiNulls, ok = parseBool(value)
				}
				return ok
			})
			if err != nil {
				return err
			}
			if len(t.attrs) != 2 {
				return r.errorf("a Value with one of its two settings")
			}
			p.Settings = &s
		}
		// Text is one token up to the next tag, which must be the end.
		text, err := r.next()
		if err != nil || text.kind == tokenEnd {
			return err
		}
		if text.kind != tokenText {
			return r.unexpected(text.name, "Value")
		}
		p.Value = text.text
		return r.children(t.name, nil)
	})
	if err == nil && !hasValue {
		err = r.errorf("property %s has no value", p.Name)
	}
	return p, err
}
