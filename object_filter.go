package gosmo

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"

	"golang.org/x/text/width"
)

// binaryCollation is the collation clause compares names under: code point
// order, no equivalences of its own, on every supported version.
const binaryCollation = "Latin1_General_100_BIN2"

// object_filter.go narrows a catalog listing at the server. It is what an
// Object Explorer-style folder filter ("show me the tables whose name contains
// cust") is built on: without it a folder of ten thousand tables is read whole
// and filtered by the caller, which is exactly the folder where that hurts.

// TextOp is one comparison a text criterion makes.
type TextOp int

// TextEquals and TextNotEquals compare whole names, ignoring trailing spaces
// as SQL's `=` and `<>` do: `Orders ` equals `Orders`. TextContains and
// TextNotContains look for the text anywhere in the name, where trailing
// spaces are characters like any other, as in LIKE. MatchText defines the
// comparison; the pushed-down clause decides exactly the same.
const (
	TextContains TextOp = iota
	TextNotContains
	TextEquals
	TextNotEquals
)

// MatchText reports whether got satisfies the criterion op/want. It is the
// definition ObjectFilter's pushed-down clause implements exactly, for a
// caller that filters a listing itself (one read before a filter was set)
// and must agree with the server-side answer.
//
//   - Each character is compared by its fold (see foldRune): case is ignored
//     (Unicode simple lower case) and fullwidth and halfwidth forms equal
//     their ordinary ones, so `wide_Ａ` equals `wide_a`. Nothing else is
//     folded: accents, ignorable characters and the database's collation do
//     not take part, so the answer is the same on every database.
//   - Equals and Not Equals ignore trailing U+0020 on both sides (SQL's
//     padding rule, as NameKey applies it). Without that, `[Orders ]` matches
//     neither "Name equals Orders" nor "Name does not equal Orders" when one
//     half runs on the server and the other in the caller.
//   - Contains and Not Contains keep trailing spaces: LIKE does.
//   - An empty want matches everything, as the clause drops such a criterion.
//
// want is used as given: trim it before building both the TextCriterion and
// this call, or neither.
func MatchText(op TextOp, got, want string) bool {
	if want == "" {
		return true
	}
	switch op {
	case TextNotContains:
		return !strings.Contains(foldText(got), foldText(want))
	case TextEquals:
		return foldText(strings.TrimRight(got, " ")) == foldText(strings.TrimRight(want, " "))
	case TextNotEquals:
		return foldText(strings.TrimRight(got, " ")) != foldText(strings.TrimRight(want, " "))
	default: // TextContains
		return strings.Contains(foldText(got), foldText(want))
	}
}

// foldRune is the key MatchText compares a character by: its ordinary-width
// form, lower-cased.
func foldRune(r rune) rune {
	if f := width.LookupRune(r).Folded(); f != 0 {
		r = f
	}
	return unicode.ToLower(r)
}

// foldText is s with every character replaced by its foldRune.
func foldText(s string) string { return strings.Map(foldRune, s) }

// foldClasses maps a fold key to every character whose foldRune is that key,
// for keys shared by more than one character; built on first use.
var foldClasses = sync.OnceValue(func() map[rune][]rune {
	m := map[rune][]rune{}
	add := func(r rune) {
		if k := foldRune(r); k != r {
			m[k] = append(m[k], r)
		}
	}
	// Width forms are all in the BMP; outside it only case maps a character.
	for r := rune(0); r <= 0xFFFF; r++ {
		if r < 0xD800 || r > 0xDFFF {
			add(r)
		}
	}
	for _, cr := range unicode.CaseRanges {
		for r := rune(max(cr.Lo, 0x10000)); r <= rune(cr.Hi); r++ {
			add(r)
		}
	}
	for k, rs := range m {
		if foldRune(k) == k {
			rs = append(rs, k)
		}
		slices.Sort(rs)
		m[k] = slices.Compact(rs)
	}
	return m
})

// foldPattern returns the body of a LIKE pattern that, compared under a
// binary collation, matches exactly the text whose foldText is foldText(s):
// each character becomes the bracket class of every character with the same
// fold, LIKE syntax escaped for ESCAPE '\'. ok is false when a character's
// class has a member outside the BMP alongside others: a non-SC binary
// collation matches a bracket class one UTF-16 unit at a time, so such a
// class cannot be written.
func foldPattern(s string) (pattern string, ok bool) {
	classes := foldClasses()
	var b strings.Builder
	for _, r := range s {
		members, shared := classes[foldRune(r)]
		if !shared {
			b.WriteString(likeEscape(string(r)))
			continue
		}
		b.WriteByte('[')
		for _, m := range members {
			if m > 0xFFFF {
				return "", false
			}
			if strings.ContainsRune(`\%_[]^-`, m) {
				b.WriteByte('\\')
			}
			b.WriteRune(m)
		}
		b.WriteByte(']')
	}
	return b.String(), true
}

// pushable reports whether clause sends c to the server; a criterion it
// cannot write exactly is left to keepLocal instead.
func (c TextCriterion) pushable() bool {
	if c.Value == "" {
		return false
	}
	_, ok := foldPattern(c.Value)
	return ok
}

// keepLocal applies, in Go, the text criteria clause could not push down for
// cols (see TextCriterion.pushable) to a listing read with that clause; key
// gives an item's schema and name. Without such criteria it returns items as
// they are.
func keepLocal[T any](items []T, err error, f ObjectFilter, cols filterColumns, key func(T) (schema, name string)) ([]T, error) {
	if err != nil {
		return items, err
	}
	local := func(col string, criteria []TextCriterion) []TextCriterion {
		var out []TextCriterion
		for _, c := range criteria {
			if col != "" && c.Value != "" && !c.pushable() {
				out = append(out, c)
			}
		}
		return out
	}
	byName, bySchema := local(cols.name, f.Name), local(cols.schema, f.Schema)
	if len(byName) == 0 && len(bySchema) == 0 {
		return items, nil
	}
	return slices.DeleteFunc(items, func(it T) bool {
		schema, name := key(it)
		for _, c := range byName {
			if !MatchText(c.Op, name, c.Value) {
				return true
			}
		}
		for _, c := range bySchema {
			if !MatchText(c.Op, schema, c.Value) {
				return true
			}
		}
		return false
	}), nil
}

// DateOp is one comparison a date criterion makes. All three work on whole
// calendar days: a creation date is a timestamp, and "created on the 20th"
// means the day, not midnight exactly.
type DateOp int

const (
	DateOn DateOp = iota
	DateBefore
	DateAfter
)

// TextCriterion is one comparison against a name or schema.
type TextCriterion struct {
	Op    TextOp
	Value string
}

// DateCriterion is one comparison against a creation date. Only Day's
// calendar date, read in its own Location, is used: it names a day of the
// server's local calendar — the one create_date is stored in — whatever zone
// Day carries. Its time of day is ignored.
type DateCriterion struct {
	Op  DateOp
	Day time.Time
}

// ObjectFilter narrows a catalog listing. Every criterion narrows it further —
// they are AND-ed, never OR-ed — and a zero ObjectFilter narrows nothing, so
// the unfiltered listing is the same call with an empty one.
//
// Text matching is MatchText's, case- and width-insensitive regardless of the
// database's collation (see the note on clause), which is the behaviour a
// user typing into a filter box expects and the one a case-sensitive database
// would otherwise break.
type ObjectFilter struct {
	Name    []TextCriterion
	Schema  []TextCriterion
	Created []DateCriterion
	// MemoryOptimized, when set, requires sys.tables.is_memory_optimized to
	// equal it. Only the table listing has such a column; on any other family
	// it is ignored rather than failing, since a filter is a description of
	// what the caller wants and not every family can express all of it.
	MemoryOptimized *bool
}

// Empty reports whether f narrows anything at all.
func (f ObjectFilter) Empty() bool {
	return len(f.Name) == 0 && len(f.Schema) == 0 && len(f.Created) == 0 && f.MemoryOptimized == nil
}

// filterColumns names the SQL expression each criterion compares against, per
// family — sys.tables calls its schema SCHEMA_NAME(t.schema_id) and
// sys.all_objects calls it SCHEMA_NAME(o.schema_id). An empty expression means
// this family has no such column and criteria against it are dropped.
type filterColumns struct {
	name            string
	schema          string
	created         string
	memoryOptimized string
}

// clause builds the SQL fragment and parameters for f against one family's
// columns. The fragment is a series of " AND (...)" terms, so it appends to a
// query that already has a WHERE. Its parameters are numbered from @p1, so the
// query must bind none of its own.
//
// Two rules decide whether pushing a filter down is safe at all, and both are
// implemented here rather than left to the caller:
//
//   - **Same answer as MatchText.** A collation's equivalences (width, kana,
//     ignorable characters, its own case tables) differ from MatchText's and
//     from one database to the next, and a caller that filters the result
//     again with MatchText would then lose an object under both Equals and
//     Not Equals. So no collation decides: the column is compared under a
//     binary collation against foldPattern, a pattern listing every
//     character with the same fold, which is MatchText exactly — for the
//     negative operators as much as the positive ones. Equals compares
//     RTRIM(column) to the pattern without wildcards: `=`'s padding, as
//     MatchText applies it, behind a DATALENGTH test that keeps it as cheap
//     as a LOWER(column) = LOWER(@p) comparison. A value foldPattern cannot
//     write is not sent at all; keepLocal applies it after the read.
//   - **Wildcards.** The user's text goes through likeEscape and the pattern
//     carries ESCAPE, so `%`, `_` and `[` in an object name are matched
//     literally rather than as pattern syntax.
//
// Dates compare as half-open day ranges for the same reason DateOp documents:
// the column is a timestamp and the criterion is a day.
func (f ObjectFilter) clause(cols filterColumns) (string, []any) {
	var b strings.Builder
	var args []any
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("@p%d", len(args))
	}

	text := func(col string, criteria []TextCriterion) {
		if col == "" {
			return
		}
		for _, c := range criteria {
			if !c.pushable() {
				continue
			}
			switch c.Op {
			case TextEquals:
				// Every match is exactly as long, in UTF-16 units, as the
				// trimmed value (each class member is a BMP character), so a
				// DATALENGTH test — no collation involved — rejects most
				// rows before the pattern is tried.
				v := strings.TrimRight(c.Value, " ")
				p, _ := foldPattern(v)
				fmt.Fprintf(&b, " AND DATALENGTH(RTRIM(%s)) = %s AND RTRIM(%s) COLLATE %s LIKE %s ESCAPE '\\'",
					col, arg(2*len(utf16.Encode([]rune(v)))), col, binaryCollation, arg(p))
			case TextNotEquals:
				p, _ := foldPattern(strings.TrimRight(c.Value, " "))
				fmt.Fprintf(&b, " AND RTRIM(%s) COLLATE %s NOT LIKE %s ESCAPE '\\'", col, binaryCollation, arg(p))
			case TextNotContains:
				p, _ := foldPattern(c.Value)
				fmt.Fprintf(&b, " AND (%s) COLLATE %s NOT LIKE %s ESCAPE '\\'", col, binaryCollation, arg("%"+p+"%"))
			default: // TextContains
				p, _ := foldPattern(c.Value)
				fmt.Fprintf(&b, " AND (%s) COLLATE %s LIKE %s ESCAPE '\\'", col, binaryCollation, arg("%"+p+"%"))
			}
		}
	}
	text(cols.name, f.Name)
	text(cols.schema, f.Schema)

	if cols.created != "" {
		for _, c := range f.Created {
			if c.Day.IsZero() {
				continue
			}
			// In UTC, not Day's own zone: go-mssqldb sends a time.Time as
			// datetimeoffset, and comparing create_date (a zone-less
			// datetime, promoted at +00:00) against one at another offset
			// shifts the window by that offset (T24).
			day := time.Date(c.Day.Year(), c.Day.Month(), c.Day.Day(), 0, 0, 0, 0, time.UTC)
			next := day.AddDate(0, 0, 1)
			switch c.Op {
			case DateBefore:
				fmt.Fprintf(&b, " AND %s < %s", cols.created, arg(day))
			case DateAfter:
				fmt.Fprintf(&b, " AND %s >= %s", cols.created, arg(next))
			default: // DateOn
				fmt.Fprintf(&b, " AND %s >= %s AND %s < %s",
					cols.created, arg(day), cols.created, arg(next))
			}
		}
	}

	if f.MemoryOptimized != nil && cols.memoryOptimized != "" {
		v := 0
		if *f.MemoryOptimized {
			v = 1
		}
		fmt.Fprintf(&b, " AND %s = %s", cols.memoryOptimized, arg(v))
	}

	return b.String(), args
}
