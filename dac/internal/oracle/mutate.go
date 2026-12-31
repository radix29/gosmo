package oracle

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

// Mutation is one thing taken out of a model.xml: an element of a type, or a
// property of a name on that type.
type Mutation struct {
	Type     string // of the element
	Property string // empty when the whole element goes
	Element  string // the name of the element chosen, for messages
	start    int64  // of the bytes taken out
	end      int64
}

func (m Mutation) String() string {
	if m.Property == "" {
		return m.Type
	}
	return m.Type + "." + m.Property
}

// Mutations finds them all, grouped by element and property type. The elements
// nothing else names come first in their group, since a dangling reference is
// refused before anything is compared.
func Mutations(model []byte) ([][]Mutation, error) {
	type open struct {
		kind, typ, name string
		start           int64
	}
	var (
		out   [][]Mutation
		index = map[string]int{} // key to position in out
		used  = map[string]bool{}
		stack []open
		found []Mutation
		dec   = xml.NewDecoder(bytes.NewReader(readable(model)))
	)
	for {
		start := dec.InputOffset()
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("oracle: read model.xml: %w", err)
		}
		switch tok := tok.(type) {
		case xml.StartElement:
			o := open{kind: tok.Name.Local, start: start}
			for _, a := range tok.Attr {
				switch a.Name.Local {
				case "Type":
					o.typ = a.Value
				case "Name":
					o.name = a.Value
				}
			}
			if o.kind == "References" {
				used[o.name] = true
			}
			stack = append(stack, o)
		case xml.EndElement:
			o := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			m := Mutation{Element: o.name, start: o.start, end: dec.InputOffset()}
			switch {
			case o.kind == "Element":
				m.Type = o.typ
			// A property of an annotation is the annotation's, not the element's.
			case o.kind == "Property" && len(stack) > 0 && stack[len(stack)-1].kind == "Element":
				m.Type, m.Property, m.Element = stack[len(stack)-1].typ, o.name, stack[len(stack)-1].name
			default:
				continue
			}
			found = append(found, m)
		}
	}
	for _, m := range found {
		i, seen := index[m.String()]
		if !seen {
			i = len(out)
			index[m.String()] = i
			out = append(out, nil)
		}
		out[i] = append(out[i], m)
	}
	for _, group := range out {
		slices.SortStableFunc(group, func(a, b Mutation) int {
			rank := func(m Mutation) int {
				if m.Property == "" && used[m.Element] {
					return 1
				}
				return 0
			}
			return rank(a) - rank(b)
		})
	}
	return out, nil
}

// Apply returns model without what m names. An entry left empty goes too.
func (m Mutation) Apply(model []byte) []byte {
	before, after := model[:m.start], model[m.end:]
	if b, ok := bytes.CutSuffix(bytes.TrimRight(before, " \t\r\n"), []byte("<Entry>")); ok {
		if a, ok := bytes.CutPrefix(bytes.TrimLeft(after, " \t\r\n"), []byte("</Entry>")); ok {
			before, after = b, a
		}
	}
	return append(bytes.Clone(before), after...)
}

// WriteWithModel copies package src to dst with another model.xml, and the
// checksum that goes with it.
func WriteWithModel(src, dst string, model []byte) (err error) {
	old, err := ReadPart(src, "model.xml")
	if err != nil {
		return err
	}
	z, err := zip.OpenReader(src)
	if err != nil {
		return fmt.Errorf("oracle: open %s: %w", src, err)
	}
	defer z.Close()
	f, err := os.Create(dst)
	if err != nil {
		return fmt.Errorf("oracle: %w", err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	w := zip.NewWriter(f)
	for _, part := range z.File {
		b, err := ReadPart(src, part.Name)
		if err != nil {
			return err
		}
		switch part.Name {
		case "model.xml":
			b = model
		case "Origin.xml":
			was, is := checksum(old), checksum(model)
			if !bytes.Contains(b, []byte(was)) {
				return fmt.Errorf("oracle: %s: Origin.xml does not hold the checksum of model.xml", src)
			}
			b = bytes.ReplaceAll(b, []byte(was), []byte(is))
		}
		p, err := w.Create(part.Name)
		if err != nil {
			return fmt.Errorf("oracle: write %s: %w", dst, err)
		}
		if _, err := p.Write(b); err != nil {
			return fmt.Errorf("oracle: write %s: %w", dst, err)
		}
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("oracle: write %s: %w", dst, err)
	}
	return nil
}

func checksum(b []byte) string {
	return strings.ToUpper(fmt.Sprintf("%x", sha256.Sum256(b)))
}
