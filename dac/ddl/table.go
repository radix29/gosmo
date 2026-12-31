package ddl

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/radix29/gosmo/dac/model"
	"github.com/radix29/gosmo/tsql"
)

// table writes the columns only; constraints and indexes are elements of their
// own.
func (b *builder) table(t model.Table) {
	b.refuse(t.IsMemoryOptimized || t.Durability != model.SchemaAndData, "a memory-optimized table")
	b.refuse(t.IsNode || t.IsEdge, "a graph table")
	b.refuse(t.TemporalSystemVersioningHistoryTable != nil || t.RetentionUnit != model.RetentionNone || t.RetentionValue != 0, "a temporal table")
	b.refuse(t.IsChangeTrackingOn || t.IsTrackColumnsUpdatedOn, "change tracking")
	b.refuse(t.PartitionScheme != nil && t.FilegroupForTextImage != nil, "a filegroup for the texts of a partitioned table")
	var cols []string
	var scripts []model.Script
	hasLOB := false
	for _, e := range t.Columns {
		switch e.Type {
		case "SqlSimpleColumn":
			if c, ok := view[model.Column](b, e); ok {
				cols = append(cols, b.column(c))
				hasLOB = hasLOB || b.isLOB(c.TypeSpecifier)
			}
		case "SqlComputedColumn":
			if c, ok := view[model.ComputedColumn](b, e); ok {
				cols = append(cols, b.computed(c.Name, c.ExpressionScript, c.IsPersisted, c.IsPersistedNullable))
				scripts = append(scripts, c.ExpressionScript)
			}
		case "SqlColumnSet":
			if c, ok := view[model.ColumnSet](b, e); ok {
				cols = append(cols, b.quotedLast(c.Name)+" "+b.dataType(c.TypeSpecifier)+" COLUMN_SET FOR ALL_SPARSE_COLUMNS")
				hasLOB = true
			}
		default:
			b.unsupported("a part of type %s", e.Type)
		}
	}
	name := b.name(t.Name, 2)
	sql := "CREATE TABLE " + name + " (\n\t" + strings.Join(cols, ",\n\t") + "\n)" + b.on(placement{t.Filegroup, t.PartitionScheme, t.PartitionColumn})
	switch {
	case t.FilegroupForTextImage != nil:
		b.checkFilegroup(t.FilegroupForTextImage.Name)
		sql += " TEXTIMAGE_ON " + b.name(t.FilegroupForTextImage.Name, 1)
	case hasLOB && t.Filegroup != nil:
		// The file says nothing: they are in the default filegroup. The server
		// would put them with the table.
		sql += " TEXTIMAGE_ON [default]"
	}
	b.add(sql+with(b.compression(t.DataCompressionOptions, t.PartitionScheme != nil))+";", scripts...).Settings.AnsiNulls = t.IsAnsiNullsOn

	if t.LockEscalation != model.EscalateToTable {
		b.add("ALTER TABLE " + name + " SET (LOCK_ESCALATION = " +
			keyword(b, "lock escalation", t.LockEscalation, map[model.LockEscalation]string{model.EscalateNever: "DISABLE", model.EscalateAuto: "AUTO"}) + ");")
	}
}

func with(options []string) string {
	if len(options) == 0 {
		return ""
	}
	return " WITH (" + strings.Join(options, ", ") + ")"
}

func (b *builder) column(c model.Column) string {
	name := b.quotedLast(c.Name)
	b.refuse(c.GeneratedAlwaysType != model.NotGenerated || c.IsHidden, "the period column "+name)
	b.refuse(c.GraphType != model.GraphNone, "the graph column "+name)
	b.refuse(c.SensitivityLabel+c.SensitivityLabelId+c.SensitivityInformationType+c.SensitivityInformationTypeId != "" || c.SensitivityRank != 0,
		"the sensitivity classification of "+name)
	s := name + " " + b.dataType(c.TypeSpecifier) + b.collate(c.Collation)
	if c.IsSparse {
		s += " SPARSE"
	}
	if c.MaskingFunction != "" {
		// The file has the text as in a literal, a quote in it doubled.
		s += " MASKED WITH (FUNCTION = " + tsql.QuoteLiteral(strings.ReplaceAll(c.MaskingFunction, "''", "'")) + ")"
	}
	if c.IsIdentity {
		s += fmt.Sprintf(" IDENTITY(%s, %s)", c.IdentitySeed, c.IdentityIncrement)
		if c.IdentityIsNotForReplication {
			s += " NOT FOR REPLICATION"
		}
	}
	if c.IsRowGuidColumn {
		s += " ROWGUIDCOL"
	}
	// Always written: what a column without it is depends on the session.
	return s + " " + nullable(c.IsNullable)
}

func (b *builder) computed(name string, expression model.Script, persisted bool, isNullable *bool) string {
	s := b.quotedLast(name) + " AS " + b.expression(expression)
	if persisted {
		s += " PERSISTED"
		if isNullable != nil && !*isNullable {
			s += " NOT NULL"
		}
	}
	return s
}

var collationName = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

func (b *builder) collate(name string) string {
	switch {
	case name == "":
		return ""
	case !collationName.MatchString(name):
		b.invalid("the collation %q", name)
	case strings.HasSuffix(strings.ToUpper(name), "_UTF8"):
		b.since(15, "2019", "the collation "+name)
	}
	return " COLLATE " + name
}
