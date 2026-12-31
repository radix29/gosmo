package model

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// The structs of views_*.go describe the element types, and the code here reads
// them. An exported field is the property or the relationship of its name; its
// type tells which:
//
//	bool, int, enumerations, string, Number, Script       a property
//	*bool, *int                                           one whose absence says something of its own
//	Reference, *Element, a view                           a relationship with one entry
//	*Reference                                            the same, when it can be missing
//	Entry                                                 the same, resolved to an element or not
//	slices of these                                       a relationship
//
// The tag `dac:"…"` holds "required", for what an element of the type cannot be
// without, or "default=x", the value of a property that the file leaves out.
// Without a default that is the zero value.

// Number is a number as text: a sequence can go beyond every Go type.
type Number string

func (n Number) valid() bool {
	s := strings.TrimLeft(string(n), "+-")
	if len(n)-len(s) > 1 || s == "" || strings.Trim(s, "0123456789.eE+-") != "" {
		return false
	}
	_, err := strconv.ParseFloat(string(n), 64)
	return err == nil || errors.Is(err, strconv.ErrRange)
}

// Script is a T-SQL text of an element; empty when the element has none.
type Script struct {
	Text     string
	Settings *ScriptSettings // nil when the file has none
}

// NewestSchemaVersion is the newest [Model.SchemaVersion] seen. [Model.Check]
// reports a later one: what its names mean may have changed.
const NewestSchemaVersion = "3.6"

var (
	elementType   = reflect.TypeFor[*Element]()
	referenceType = reflect.TypeFor[Reference]()
	entryType     = reflect.TypeFor[Entry]()
	scriptType    = reflect.TypeFor[Script]()
	numberType    = reflect.TypeFor[Number]()
)

// field is a field of a view, with its tag read.
type field struct {
	index    int
	name     string
	relation bool
	required bool
	def      string
}

type viewType struct {
	fields []field
	byName map[string]int // of the property or relationship, to fields
}

func isRelation(t reflect.Type) bool {
	if t.Kind() == reflect.Slice || t == reflect.PointerTo(referenceType) {
		return true
	}
	return t == elementType || t == referenceType || t == entryType || t.Kind() == reflect.Struct && t != scriptType
}

func newViewType(t reflect.Type) *viewType {
	v := &viewType{byName: map[string]int{}}
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous { // the *Element itself
			continue
		}
		x := field{index: i, name: f.Name, relation: isRelation(f.Type)}
		tag := f.Tag.Get("dac")
		x.required = tag == "required"
		x.def, _ = strings.CutPrefix(tag, "default=")
		if x.required {
			x.def = ""
		}
		v.byName[f.Name] = len(v.fields)
		v.fields = append(v.fields, x)
	}
	return v
}

// viewTypes has an entry for each struct in elementViews.
var viewTypes = func() map[reflect.Type]*viewType {
	m := map[reflect.Type]*viewType{}
	for _, t := range elementViews {
		if m[t] == nil {
			m[t] = newViewType(t)
		}
	}
	return m
}()

// View reads an element as the struct of its type: View[Table](e) for an
// element of type SqlTable. It fails on an element of another type, on one that
// lacks what its type must have, and on a property, relationship or annotation
// that is not known here, so that nothing an element says is passed over. All
// that is wrong is in the error.
//
// Parts that are structs too are read the same way; a part left as an *Element,
// which can be of several types, is not looked into.
func View[T any](e *Element) (T, error) {
	var v T
	t := reflect.TypeFor[T]()
	if viewTypes[t] == nil || elementViews[e.Type] != t {
		return v, fmt.Errorf("model: %s is not a %s", e.label(), t.Name())
	}
	if problems := readView(e, reflect.ValueOf(&v).Elem(), true); len(problems) > 0 {
		return v, fmt.Errorf("model: read %s: %w", e.label(), errors.Join(problems...))
	}
	return v, nil
}

func (e *Element) label() string {
	if e.Name == "" {
		return e.Type
	}
	return e.Type + " " + e.Name
}

// readView fills dst, a view, from e. Unless deep, the parts of e are only
// checked to be of the right type.
func readView(e *Element, dst reflect.Value, deep bool) (problems []error) {
	fail := func(format string, args ...any) { problems = append(problems, fmt.Errorf(format, args...)) }
	dst.FieldByName("Element").Set(reflect.ValueOf(e))
	vt := viewTypes[dst.Type()]
	seen := make([]bool, len(vt.fields))
	for _, p := range e.Properties {
		i, ok := vt.byName[p.Name]
		if !ok || vt.fields[i].relation {
			fail("unknown property %s", p.Name)
			continue
		}
		seen[i] = true
		if err := setProperty(dst.Field(vt.fields[i].index), p); err != nil {
			fail("property %s: %w", p.Name, err)
		}
	}
	for _, r := range e.Relationships {
		i, ok := vt.byName[r.Name]
		if !ok || !vt.fields[i].relation {
			fail("unknown relationship %s", r.Name)
			continue
		}
		seen[i] = len(r.Entries) > 0
		for _, err := range setRelationship(dst.Field(vt.fields[i].index), r.Entries, deep) {
			fail("%s: %w", r.Name, err)
		}
	}
	for i, f := range vt.fields {
		switch {
		case seen[i]:
		case f.required:
			fail("it has no %s", f.name)
		case f.def != "":
			if err := setProperty(dst.Field(f.index), Property{Name: f.name, Value: f.def}); err != nil {
				fail("default of %s: %w", f.name, err)
			}
		}
	}
	for _, a := range e.Annotations {
		problems = append(problems, checkAnnotation(a)...)
	}
	return problems
}

func setProperty(dst reflect.Value, p Property) error {
	if dst.Type() == scriptType {
		dst.Set(reflect.ValueOf(Script{Text: p.Value, Settings: p.Settings}))
		return nil
	}
	if p.Script {
		return errors.New("it is a script")
	}
	if dst.Kind() == reflect.Pointer {
		dst.Set(reflect.New(dst.Type().Elem()))
		dst = dst.Elem()
	}
	switch dst.Kind() {
	case reflect.Bool:
		b, ok := parseBool(p.Value)
		if !ok {
			return fmt.Errorf("%q is not True or False", p.Value)
		}
		dst.SetBool(b)
	case reflect.Int:
		n, err := strconv.Atoi(p.Value)
		if err != nil {
			return fmt.Errorf("%q is not a whole number", p.Value)
		}
		dst.SetInt(int64(n))
	default:
		if dst.Type() == numberType && !Number(p.Value).valid() {
			return fmt.Errorf("%q is not a number", p.Value)
		}
		dst.SetString(p.Value)
	}
	return nil
}

func setRelationship(dst reflect.Value, entries []Entry, deep bool) (problems []error) {
	if dst.Kind() != reflect.Slice {
		switch len(entries) {
		case 0:
			return nil
		case 1:
			if dst.Type() == reflect.PointerTo(referenceType) {
				dst.Set(reflect.New(referenceType))
				dst = dst.Elem()
			}
			return setEntry(dst, entries[0], deep)
		}
		return []error{fmt.Errorf("it has %d entries and not one", len(entries))}
	}
	s := reflect.MakeSlice(dst.Type(), len(entries), len(entries))
	for i, n := range entries {
		problems = append(problems, setEntry(s.Index(i), n, deep)...)
	}
	dst.Set(s)
	return problems
}

func setEntry(dst reflect.Value, n Entry, deep bool) []error {
	switch t := dst.Type(); {
	case t == entryType:
		dst.Set(reflect.ValueOf(n))
		var out []error
		for _, a := range n.Unresolved {
			out = append(out, checkAnnotation(a)...)
		}
		return out
	case t == referenceType:
		if n.Reference == nil {
			return []error{errors.New("an entry is not a reference")}
		}
		dst.Set(reflect.ValueOf(*n.Reference))
		return nil
	case n.Element == nil:
		return []error{errors.New("an entry is not an element")}
	case t == elementType:
		dst.Set(reflect.ValueOf(n.Element))
		return nil
	case elementViews[n.Element.Type] != t:
		return []error{fmt.Errorf("unknown part %s", n.Element.label())}
	case !deep:
		return nil
	}
	var out []error
	for _, err := range readView(n.Element, dst, deep) {
		out = append(out, fmt.Errorf("%s: %w", n.Element.label(), err))
	}
	return out
}

func checkAnnotation(a *Annotation) (problems []error) {
	known, ok := annotationProperties[a.Type]
	if !ok {
		return []error{fmt.Errorf("unknown annotation %s", a.Type)}
	}
	for _, p := range a.Properties {
		if !slices.Contains(known, p.Name) {
			problems = append(problems, fmt.Errorf("unknown property %s of annotation %s", p.Name, a.Type))
		}
	}
	return problems
}

// Problem is something in a model that is not known here or cannot be right.
type Problem struct {
	Element *Element // the object, not the part of it; nil for the model itself
	Text    string
}

func (p Problem) String() string {
	if p.Element == nil {
		return p.Text
	}
	return p.Element.label() + ": " + p.Text
}

// Check lists every element that [View] would refuse, those of an unknown type
// included, and every reference that leads nowhere. A caller that must carry a
// schema whole stops when there is one.
func (m *Model) Check() []Problem {
	var out []Problem
	if _, err := m.Platform(); err != nil {
		out = append(out, Problem{nil, fmt.Sprintf("unknown platform %q", m.Provider)})
	}
	if newer, ok := newerVersion(m.SchemaVersion, NewestSchemaVersion); !ok || newer {
		out = append(out, Problem{nil, fmt.Sprintf("unknown schema version %q", m.SchemaVersion)})
	}
	for _, c := range m.CustomData {
		if !slices.Contains(customCategories, c.Category) {
			out = append(out, Problem{nil, fmt.Sprintf("unknown header %q", c.Category)})
		}
	}
	x := m.Index()
	ids := map[int]bool{}
	m.all(func(top, e *Element) {
		where := ""
		if e != top {
			where = e.label() + ": "
		}
		add := func(format string, args ...any) {
			out = append(out, Problem{top, where + fmt.Sprintf(format, args...)})
		}
		useID := func(id int) {
			if id != 0 && ids[id] {
				add("a second element or annotation with the number %d", id)
			}
			ids[id] = true
		}
		useID(e.ID)
		for _, a := range e.Annotations {
			useID(a.ID)
		}
		t := elementViews[e.Type]
		if t == nil {
			add("unknown type")
		} else {
			for _, err := range readView(e, reflect.New(t).Elem(), false) { // its parts get their own turn
				add("%v", err)
			}
		}
		for _, r := range e.Relationships {
			for _, n := range r.Entries {
				if n.Reference != nil && n.Reference.External == "" && len(x.Find(*n.Reference)) == 0 {
					add("%s refers to %s, which is not there", r.Name, n.Reference)
				}
			}
		}
		for _, id := range e.Attached {
			if x.ByID(id) == nil {
				add("it refers to number %d, which is not there", id)
			}
		}
	})
	return out
}

func (r Reference) String() string {
	if r.Name == "" {
		return "number " + strconv.Itoa(r.ID)
	}
	return r.Name
}

func newerVersion(a, b string) (newer, ok bool) {
	var v [2][2]int
	for i, s := range []string{a, b} {
		major, minor, _ := strings.Cut(s, ".")
		for j, n := range []string{major, minor} {
			x, err := strconv.Atoi(n)
			if err != nil {
				return false, false
			}
			v[i][j] = x
		}
	}
	return slices.Compare(v[0][:], v[1][:]) > 0, true
}
