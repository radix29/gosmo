package model

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Write writes the model as a model.xml, in the form Microsoft's tools give it.
func (m *Model) Write(w io.Writer) error {
	x := &writer{w: bufio.NewWriterSize(w, 64<<10)}
	x.model(m)
	if err := errors.Join(x.err, x.w.Flush()); err != nil {
		return fmt.Errorf("model: write: %w", err)
	}
	return nil
}

// writer keeps the first refusal; an error of w itself stays in the bufio.Writer.
type writer struct {
	w     *bufio.Writer
	depth int
	err   error
}

func (w *writer) fail(format string, args ...any) {
	if w.err == nil {
		w.err = fmt.Errorf(format, args...)
	}
}

// start writes a tag with its attributes, given as name and value; one with an
// empty value is left out, but for "Value". Without children it is closed.
func (w *writer) start(name string, children bool, attrs ...string) {
	w.indent()
	w.w.WriteString("<" + name)
	for i := 0; i < len(attrs); i += 2 {
		if attrs[i+1] == "" && attrs[i] != "Value" {
			continue
		}
		w.w.WriteString(" " + attrs[i] + `="`)
		w.attr(attrs[i+1])
		w.w.WriteByte('"')
	}
	if !children {
		w.w.WriteString(" />\n")
		return
	}
	w.w.WriteString(">\n")
	w.depth++
}

func (w *writer) end(name string) {
	w.depth--
	w.indent()
	w.w.WriteString("</" + name + ">")
	if w.depth > 0 {
		w.w.WriteByte('\n')
	}
}

func (w *writer) indent() {
	for range w.depth {
		w.w.WriteByte('\t')
	}
}

func (w *writer) check(s string) {
	if !utf8.ValidString(s) {
		w.fail("text that is not UTF-8: %.100q", s)
	}
}

// isControl tells a character that XML 1.0 has no place for. Microsoft writes and
// reads it as a number all the same.
func isControl(r rune) bool {
	return r < ' ' && r != '\t' && r != '\r' && r != '\n' || r == 0xfffe || r == 0xffff
}

func (w *writer) attr(s string) {
	w.check(s)
	for _, r := range s {
		switch {
		case r == '<':
			w.w.WriteString("&lt;")
		case r == '>':
			w.w.WriteString("&gt;")
		case r == '&':
			w.w.WriteString("&amp;")
		case r == '"':
			w.w.WriteString("&quot;")
		case r < ' ' || isControl(r):
			fmt.Fprintf(w.w, "&#x%X;", r)
		default:
			w.w.WriteRune(r)
		}
	}
}

// cdata writes s to the character: line ends in it are not the file's.
func (w *writer) cdata(s string) {
	w.check(s)
	w.w.WriteString("<![CDATA[")
	s = strings.ReplaceAll(s, "]]>", "]]]]><![CDATA[>")
	for {
		i := strings.IndexFunc(s, isControl)
		if i < 0 {
			break
		}
		w.w.WriteString(s[:i] + "]]>")
		s = s[i:]
		for r, n := utf8.DecodeRuneInString(s); isControl(r); r, n = utf8.DecodeRuneInString(s) {
			fmt.Fprintf(w.w, "&#x%X;", r)
			s = s[n:]
		}
		w.w.WriteString("<![CDATA[")
	}
	w.w.WriteString(s + "]]>")
}

func title(b bool) string {
	if b {
		return "True"
	}
	return "False"
}

func number(id int) string {
	if id == 0 {
		return ""
	}
	return strconv.Itoa(id)
}

func (w *writer) model(m *Model) {
	w.w.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	w.start("DataSchemaModel", true, "FileFormatVersion", fileVersion, "SchemaVersion", m.SchemaVersion, "DspName", m.Provider,
		"CollationLcid", strconv.Itoa(m.CollationLCID), "CollationCaseSensitive", title(m.CaseSensitive), "xmlns", namespace)
	if len(m.CustomData) > 0 {
		w.start("Header", true)
		for _, c := range m.CustomData {
			w.start("CustomData", len(c.Metadata) > 0, "Category", c.Category, "Type", c.Type)
			if len(c.Metadata) == 0 {
				continue
			}
			for _, d := range c.Metadata {
				w.start("Metadata", false, "Name", d.Name, "Value", d.Value)
			}
			w.end("CustomData")
		}
		w.end("Header")
	}
	w.start("Model", true)
	for _, e := range m.Elements {
		w.element(e)
	}
	w.end("Model")
	w.end("DataSchemaModel")
}

func (w *writer) element(e *Element) {
	if e.Type == "" {
		w.fail("element %q has no type", e.Name)
	}
	children := len(e.Properties)+len(e.Relationships)+len(e.Annotations)+len(e.Attached) > 0
	w.start("Element", children, "Type", e.Type, "Name", e.Name, "Disambiguator", number(e.ID))
	if !children {
		return
	}
	for _, p := range e.Properties {
		w.property(p)
	}
	for _, r := range e.Relationships {
		if r.Name == "" {
			w.fail("a relationship of %s %s has no name", e.Type, e.Name)
		}
		w.start("Relationship", len(r.Entries) > 0, "Name", r.Name)
		if len(r.Entries) == 0 {
			continue
		}
		for _, n := range r.Entries {
			w.entry(n)
		}
		w.end("Relationship")
	}
	for _, a := range e.Annotations {
		w.annotation(a)
	}
	for _, id := range e.Attached {
		w.start("AttachedAnnotation", false, "Disambiguator", number(id))
	}
	w.end("Element")
}

func (w *writer) entry(n Entry) {
	switch {
	case n.Element != nil:
		w.start("Entry", true)
		w.element(n.Element)
	case n.Reference != nil:
		r := n.Reference
		if r.Name == "" && r.ID == 0 {
			w.fail("a reference to nothing")
		}
		w.start("Entry", true)
		w.start("References", false, "ExternalSource", r.External, "Name", r.Name, "Disambiguator", number(r.ID))
	case len(n.Unresolved) > 0:
		w.start("Entry", true)
		for _, a := range n.Unresolved {
			w.annotation(a)
		}
	default:
		w.start("Entry", false)
		return
	}
	w.end("Entry")
}

func (w *writer) annotation(a *Annotation) {
	if a.Type == "" {
		w.fail("annotation %q has no type", a.Name)
	}
	w.start("Annotation", len(a.Properties) > 0, "Type", a.Type, "Name", a.Name, "Disambiguator", number(a.ID))
	if len(a.Properties) == 0 {
		return
	}
	for _, p := range a.Properties {
		w.property(p)
	}
	w.end("Annotation")
}

func (w *writer) property(p Property) {
	if p.Name == "" {
		w.fail("a property has no name")
	}
	if !p.Script {
		w.start("Property", false, "Name", p.Name, "Value", p.Value)
		return
	}
	w.start("Property", true, "Name", p.Name)
	w.indent()
	w.w.WriteString("<Value")
	if s := p.Settings; s != nil {
		fmt.Fprintf(w.w, ` QuotedIdentifiers="%t" AnsiNulls="%t"`, s.QuotedIdentifiers, s.AnsiNulls)
	}
	w.w.WriteByte('>')
	w.cdata(p.Value)
	w.w.WriteString("</Value>\n")
	w.end("Property")
}
