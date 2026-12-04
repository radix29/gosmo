package gosmo

import (
	"fmt"
	"slices"
	"strings"

	"github.com/radix29/gosmo/tsql"
)

// -- ANSI_PADDING in a table script ---------------------------------------------
//
// A char, varchar, binary or varbinary column keeps the ANSI_PADDING setting
// of the session that created it (Column.IsANSIPaddingOff): one created under
// OFF trims the trailing blanks and zero bytes of what is stored in it. A
// table script written under an unconditional SET ANSI_PADDING ON recreates
// such a column padded, and the replayed table then stores data the original
// would have trimmed, with no error.
//
// ALTER TABLE … ALTER COLUMN cannot put the setting back: it makes the column
// padded whatever the session's setting (checked on 13, 14 and 17). Only
// CREATE TABLE and ALTER TABLE … ADD honour it, so a script reproduces a
// table whose columns disagree the way SSMS does: CREATE TABLE with the
// columns up to the first change of setting, then each later run of columns
// added under its own setting.

// tablePadding is how buildTableScript reproduces its columns' ANSI_PADDING.
type tablePadding struct {
	// set writes SET ANSI_PADDING lines at all (ScriptOptions.AnsiPadding).
	set bool
	// createOff runs the CREATE TABLE under SET ANSI_PADDING OFF.
	createOff bool
	// create are the columns the CREATE TABLE declares; later are added
	// after it, run by run.
	create []*Column
	later  []paddingRun
	// note is the comment written when the table's columns disagree and the
	// table cannot be split (unsplittablePadding): it names the columns the
	// script recreates padded.
	note string
}

// paddingRun is consecutive columns added under one ANSI_PADDING setting.
type paddingRun struct {
	off  bool
	cols []*Column
}

// endsOff reports whether the script leaves the session's ANSI_PADDING OFF
// after the CREATE TABLE and its runs, and so must set it back ON.
func (tp tablePadding) endsOff() bool {
	if len(tp.later) > 0 {
		return tp.later[len(tp.later)-1].off
	}
	return tp.createOff
}

// planTablePadding decides how a table script with the columns cols (those
// its CREATE TABLE declares, in column_id order) reproduces their
// ANSI_PADDING. Without ScriptOptions.AnsiPadding there are no SET lines at
// all and every column is in the CREATE TABLE, as before the setting was
// read. Fabric DW never reports a column unpadded (ansiPaddingSQL).
func planTablePadding(cols []*Column, p tableScriptParts, opts ScriptOptions) tablePadding {
	tp := tablePadding{set: opts.AnsiPadding, create: cols}
	if !opts.AnsiPadding {
		return tp
	}
	runs := paddingRuns(cols)
	tp.createOff = runs[0].off
	if len(runs) == 1 {
		return tp
	}
	if reason := unsplittablePadding(runs, p); reason != "" {
		tp.createOff = false
		tp.note = paddingNote(cols, reason)
		return tp
	}
	tp.create, tp.later = runs[0].cols, runs[1:]
	return tp
}

// paddingRuns splits cols into runs of one ANSI_PADDING setting each. A
// column the setting does not apply to joins the run it is in, so a legacy
// table whose int columns sit between its unpadded varchar ones is one run.
// The result has at least one run.
func paddingRuns(cols []*Column) []paddingRun {
	runs := []paddingRun{{}}
	decided := false
	for _, c := range cols {
		cur := &runs[len(runs)-1]
		if c.paddable {
			switch {
			case !decided:
				cur.off, decided = c.IsANSIPaddingOff, true
			case cur.off != c.IsANSIPaddingOff:
				runs = append(runs, paddingRun{off: c.IsANSIPaddingOff})
				cur = &runs[len(runs)-1]
			}
		}
		cur.cols = append(cur.cols, c)
	}
	return runs
}

// unsplittablePadding is why a table whose columns disagree on ANSI_PADDING
// cannot be scripted as a CREATE TABLE plus ALTER TABLE … ADD runs, "" when it
// can. Each is something CREATE TABLE must declare alongside a column a later
// run adds, or a column ALTER TABLE … ADD cannot add.
func unsplittablePadding(runs []paddingRun, p tableScriptParts) string {
	o := p.table
	first := runs[0].cols
	var later []*Column
	for _, r := range runs[1:] {
		later = append(later, r.cols...)
	}
	isLater := func(name string) bool {
		return slices.ContainsFunc(later, func(c *Column) bool { return c.Name == name })
	}
	all := append(slices.Clone(first), later...)
	switch {
	case o.PeriodStart != "" || o.SystemVersioned:
		return "a PERIOD FOR SYSTEM_TIME table"
	case o.LedgerType != 0:
		return "a ledger table"
	case o.IsNode || o.IsEdge:
		return "a graph table"
	case o.IsMemoryOptimized:
		return "a memory-optimized table"
	case slices.ContainsFunc(all, func(c *Column) bool { return c.IsColumnSet }):
		return "a table with a column set"
	case hasFileStreamColumn(all):
		return "a table with a FILESTREAM column"
	case p.ds.IsPartitionScheme && isLater(p.ds.PartitionColumn):
		return "a table partitioned on a column added later"
	case strings.Contains(tableStorageClauses(p), "TEXTIMAGE_ON") && !hasLOBColumn(first):
		return "a table with TEXTIMAGE_ON and no LOB column before the first change"
	}
	// A computed column's definition names its columns bracketed
	// (sys.computed_columns.definition); one naming a column added after it
	// fails the statement it is in. Matched case-insensitively, which can
	// only refuse too much.
	for i, c := range all {
		if !c.IsComputed {
			continue
		}
		def := strings.ToLower(c.ComputedText)
		for _, l := range all[i+1:] {
			if isLater(l.Name) && strings.Contains(def, strings.ToLower(QuoteName(l.Name))) {
				return "a table with a computed column over a column added later"
			}
		}
	}
	return ""
}

// paddingNote is the comment written above a table script that recreates
// unpadded columns padded, because the table is kind (unsplittablePadding).
func paddingNote(cols []*Column, kind string) string {
	var names []string
	for _, c := range cols {
		if c.IsANSIPaddingOff {
			names = append(names, tsql.CommentSafe(QuoteName(c.Name)))
		}
	}
	return "-- " + strings.Join(names, ", ") + ": created under SET ANSI_PADDING OFF, so\n" +
		"-- trailing blanks (zero bytes) are trimmed from what is stored. This script\n" +
		"-- creates them padded: " + kind + " cannot be created as a CREATE\n" +
		"-- TABLE and ALTER TABLE ... ADD under separate settings, and ALTER COLUMN\n" +
		"-- always makes a column padded.\n"
}

// paddingSet is the SET line switching the session to off or on.
func paddingSet(off bool) string {
	if off {
		return "SET ANSI_PADDING OFF;\nGO\n\n"
	}
	return "SET ANSI_PADDING ON;\nGO\n\n"
}

// writePaddingRuns writes the ALTER TABLE … ADD of each later run under its
// own setting, then sets the session back ON if the script left it OFF.
// Under IncludeIfNotExists a run is guarded on its first column, as every
// statement after the CREATE TABLE has its own guard.
func writePaddingRuns(sb *strings.Builder, tp tablePadding, fullName, dbCollation string, opts ScriptOptions) {
	for _, r := range tp.later {
		sb.WriteString(paddingSet(r.off))
		if opts.IncludeIfNotExists {
			fmt.Fprintf(sb, "IF COL_LENGTH(%s, %s) IS NULL\n", QuoteLiteral(fullName), QuoteLiteral(r.cols[0].Name))
		}
		defs := make([]string, len(r.cols))
		for i, c := range r.cols {
			defs[i] = tableColumnDefinition(c, dbCollation, false)
		}
		fmt.Fprintf(sb, "ALTER TABLE %s ADD\n    %s;\nGO\n\n", fullName, strings.Join(defs, ",\n    "))
	}
	if tp.set && tp.endsOff() {
		sb.WriteString(paddingSet(false))
	}
}

// keyHasComputedColumn reports whether idx has a computed key column.
func keyHasComputedColumn(idx *Index, cols []*Column) bool {
	return slices.ContainsFunc(idx.KeyColumns, func(k IndexColumn) bool {
		return slices.ContainsFunc(cols, func(c *Column) bool { return c.Name == k.Name && c.IsComputed })
	})
}
