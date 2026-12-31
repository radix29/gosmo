package ddl

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/radix29/gosmo/dac/model"
	"github.com/radix29/gosmo/tsql"
)

// ErrUnsupported is an element, or an attribute of one, that the generator has no
// T-SQL for, or that the target version does not have.
var ErrUnsupported = errors.New("not supported")

// Statement is one batch.
type Statement struct {
	Element *model.Element // what it makes
	SQL     string
	// Settings are the session's QUOTED_IDENTIFIER and ANSI_NULLS that the batch
	// has to run under: the server keeps them with what is created. The other
	// settings are those every driver starts with, ANSI_PADDING ON among them.
	Settings model.ScriptSettings
	// AfterRows marks a batch for when the tables have their rows. A table whose
	// clustered index is disabled takes none.
	AfterRows bool
}

// Generator writes the statements for the elements of one model.
type Generator struct {
	index  *model.Index
	target model.Platform
}

// New makes a Generator of the elements of m, for a server of the version of
// target. A Major of 0 is taken for the newest version. The model must not change
// while the Generator is in use.
func New(m *model.Model, target model.Platform) *Generator {
	return &Generator{index: m.Index(), target: target}
}

// Create gives the batches that create an element of [model.Model.Elements], in
// their order. There is none for a part of another element's text, such as a
// default in the table that a function returns. The current value of an identity
// column is left to whoever loads the rows.
//
// An element that cannot be written in full gives no batch, and an error that
// names everything in the way; what is not supported is an [ErrUnsupported].
func (g *Generator) Create(e *model.Element) ([]Statement, error) {
	b := &builder{Generator: g, element: e}
	switch e.Type {
	case "SqlSchema":
		create(b, b.schema)
	case "SqlFilegroup":
		create(b, b.filegroup)
	case "SqlPartitionFunction":
		create(b, b.partitionFunction)
	case "SqlPartitionScheme":
		create(b, b.partitionScheme)
	case "SqlUserDefinedDataType":
		create(b, b.aliasType)
	case "SqlTableType":
		create(b, b.tableType)
	case "SqlTable":
		create(b, b.table)
	case "SqlPrimaryKeyConstraint":
		create(b, b.primaryKey)
	case "SqlUniqueConstraint":
		create(b, b.uniqueConstraint)
	case "SqlForeignKeyConstraint":
		create(b, b.foreignKey)
	case "SqlCheckConstraint":
		create(b, b.checkConstraint)
	case "SqlDefaultConstraint":
		create(b, b.defaultConstraint)
	case "SqlIndex":
		create(b, b.tableIndex)
	case "SqlColumnStoreIndex":
		create(b, b.columnStoreIndex)
	case "SqlXmlIndex":
		create(b, b.xmlIndex)
	case "SqlSpatialIndex":
		create(b, b.spatialIndex)
	case "SqlStatistic":
		create(b, b.statistic)
	default:
		b.unsupported("an object of this type")
	}
	if len(b.problems) > 0 {
		return nil, fmt.Errorf("ddl: create %s: %w", label(e), errors.Join(b.problems...))
	}
	return b.out, nil
}

func label(e *model.Element) string {
	if e.Name != "" {
		return e.Type + " " + e.Name
	}
	for _, r := range []string{"DefiningTable", "ForColumn"} {
		if n := e.Relationship(r); len(n) == 1 && n[0].Reference != nil {
			return e.Type + " on " + n[0].Reference.Name
		}
	}
	return e.Type
}

// builder collects the statements for one element, and all that is wrong with it.
type builder struct {
	*Generator
	element  *model.Element
	out      []Statement
	problems []error
}

// create calls write with the view of b's element.
func create[T any](b *builder, write func(T)) {
	if v, ok := view[T](b, b.element); ok {
		write(v)
	}
}

func view[T any](b *builder, e *model.Element) (T, bool) {
	v, err := model.View[T](e)
	if err != nil {
		b.problems = append(b.problems, err)
	}
	return v, err == nil
}

func (b *builder) unsupported(format string, args ...any) {
	b.problems = append(b.problems, fmt.Errorf("%w: "+format, append([]any{ErrUnsupported}, args...)...))
}

// refuse is unsupported, if is.
func (b *builder) refuse(is bool, what string) {
	if is {
		b.unsupported("%s", what)
	}
}

func (b *builder) invalid(format string, args ...any) {
	b.problems = append(b.problems, fmt.Errorf("%w: "+format, append([]any{model.ErrFormat}, args...)...))
}

// since refuses what before a major version of SQL Server does not exist.
func (b *builder) since(major int, year, what string) {
	if !b.target.Azure && b.target.Major != 0 && b.target.Major < major {
		b.unsupported("%s before SQL Server %s", what, year)
	}
}

// add adds a batch, under the settings of the scripts in it.
func (b *builder) add(sql string, scripts ...model.Script) *Statement {
	s := model.ScriptSettings{QuotedIdentifiers: true, AnsiNulls: true}
	for _, x := range scripts {
		if x.Settings != nil {
			s.QuotedIdentifiers = s.QuotedIdentifiers && x.Settings.QuotedIdentifiers
			s.AnsiNulls = s.AnsiNulls && x.Settings.AnsiNulls
		}
	}
	b.out = append(b.out, Statement{Element: b.element, SQL: sql, Settings: s})
	return &b.out[len(b.out)-1]
}

// name checks that a name has as many parts as it must, and quotes each.
func (b *builder) name(name string, parts int) string {
	p, err := model.SplitName(name)
	if err != nil || len(p) != parts {
		b.invalid("the name %q", name)
		return ""
	}
	return model.JoinName(p...)
}

// lastName is the last part of a name, unquoted: that of a column, an index or a
// constraint.
func (b *builder) lastName(name string) string {
	p, err := model.SplitName(name)
	if err != nil {
		b.invalid("the name %q", name)
		return ""
	}
	return p[len(p)-1]
}

func (b *builder) quotedLast(name string) string { return tsql.QuoteName(b.lastName(name)) }

func (b *builder) columns(refs []model.Reference) string {
	var out []string
	for _, r := range refs {
		out = append(out, b.quotedLast(r.Name))
	}
	return strings.Join(out, ", ")
}

func (b *builder) keyColumns(cols []model.IndexedColumn) string {
	var out []string
	for _, c := range cols {
		s := b.quotedLast(c.Column.Name)
		if !c.IsAscending {
			s += " DESC"
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

// expression is a script to go on after. A project has its author's text, which
// can end in a comment that would swallow what follows.
func (b *builder) expression(s model.Script) string {
	text := strings.TrimSpace(s.Text)
	if text == "" {
		b.invalid("an empty expression")
	}
	var last tsql.Span
	for last = range tsql.Spans(text) {
	}
	if last.Kind == tsql.SpanLineComment {
		text += "\n"
	}
	return text
}

// keyword is the word for a value of an enumeration.
func keyword[T ~int](b *builder, what string, v T, words map[T]string) string {
	w, ok := words[v]
	if !ok {
		b.unsupported("%s %d", what, int(v))
	}
	return w
}

// find is the element of one of the types that a reference points at, or nil.
func (b *builder) find(r model.Reference, types ...string) *model.Element {
	for _, e := range b.index.Find(r) {
		if slices.Contains(types, e.Type) {
			return e
		}
	}
	return nil
}

func isTrue(e *model.Element, property string) bool {
	p := e.Property(property)
	return p != nil && strings.EqualFold(p.Value, "true")
}

// owner is the full name of the table or view that a constraint, an index or a
// statistic is on. It is false when the element has no statement of its own: a
// constraint of a function's returned table is in the function's text.
func (b *builder) owner(r model.Reference) (string, bool) {
	e := b.find(r, "SqlTable", "SqlView")
	if e == nil {
		if b.find(r, "SqlMultiStatementTableValuedFunction") == nil {
			b.invalid("%s, which it is on, is not there", r)
		}
		return "", false
	}
	if isTrue(e, "IsMemoryOptimized") {
		b.unsupported("an object on a memory-optimized table")
	}
	return b.name(e.Name, 2), true
}

func (b *builder) schema(s model.Schema) {
	sql := "CREATE SCHEMA " + b.name(s.Name, 1)
	if s.Authorizer != nil {
		sql += " AUTHORIZATION " + b.name(s.Authorizer.Name, 1)
	}
	b.add(sql + ";")
}
