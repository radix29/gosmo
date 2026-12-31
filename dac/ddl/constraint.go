package ddl

import (
	"fmt"
	"strings"

	"github.com/radix29/gosmo/dac/model"
)

// constraintName is "CONSTRAINT [x] ", or nothing for one that the server names.
func (b *builder) constraintName(e *model.Element) string {
	if e.Name == "" {
		return ""
	}
	b.name(e.Name, 2)
	return "CONSTRAINT " + b.quotedLast(e.Name) + " "
}

func (b *builder) primaryKey(k model.PrimaryKey) {
	table, ok := b.owner(k.DefiningTable)
	if !ok {
		return
	}
	if k.IsHash || k.BucketCount != 0 {
		b.unsupported("a hash index")
	}
	b.add(fmt.Sprintf("ALTER TABLE %s ADD %sPRIMARY KEY %s (%s)%s%s;", table, b.constraintName(k.Element), clustered(k.IsClustered), b.keyColumns(k.ColumnSpecifications),
		with(b.indexOptions(indexOptions{
			fillFactor: k.FillFactor, padded: k.IsPadded, ignoreDuplicates: k.DoIgnoreDuplicateKey, rowLocks: k.DoAllowRowLocks, pageLocks: k.DoAllowPageLocks,
			recompute: k.DoRecomputeStatistics, sequential: k.DoOptimizeForSequentialKey, compression: k.DataCompressionOptions, partitioned: k.PartitionScheme != nil,
		})), b.on(placement{k.Filegroup, k.PartitionScheme, k.PartitionColumn})))
}

func (b *builder) uniqueConstraint(k model.UniqueConstraint) {
	table, ok := b.owner(k.DefiningTable)
	if !ok {
		return
	}
	b.add(fmt.Sprintf("ALTER TABLE %s ADD %sUNIQUE %s (%s)%s%s;", table, b.constraintName(k.Element), clustered(k.IsClustered), b.keyColumns(k.ColumnSpecifications),
		with(b.indexOptions(indexOptions{
			fillFactor: k.FillFactor, padded: k.IsPadded, ignoreDuplicates: k.DoIgnoreDuplicateKey, rowLocks: k.DoAllowRowLocks, pageLocks: k.DoAllowPageLocks,
			recompute: k.DoRecomputeStatistics, sequential: k.DoOptimizeForSequentialKey, compression: k.DataCompressionOptions, partitioned: k.PartitionScheme != nil,
		})), b.on(placement{k.Filegroup, k.PartitionScheme, k.PartitionColumn})))
}

func (b *builder) foreignKey(k model.ForeignKey) {
	table, ok := b.owner(k.DefiningTable)
	if !ok {
		return
	}
	if len(k.Columns) != len(k.ForeignColumns) {
		b.invalid("%d columns that refer to %d", len(k.Columns), len(k.ForeignColumns))
	}
	sql := fmt.Sprintf("%sFOREIGN KEY (%s) REFERENCES %s (%s)", b.constraintName(k.Element), b.columns(k.Columns), b.name(k.ForeignTable.Name, 2), b.columns(k.ForeignColumns))
	for _, a := range []struct {
		event  string
		action model.ForeignKeyAction
	}{{"DELETE", k.OnDeleteAction}, {"UPDATE", k.OnUpdateAction}} {
		if a.action != model.NoAction {
			sql += " ON " + a.event + " " + keyword(b, "foreign key action", a.action, map[model.ForeignKeyAction]string{
				model.Cascade: "CASCADE", model.SetNull: "SET NULL", model.SetDefault: "SET DEFAULT"})
		}
	}
	if k.IsNotForReplication {
		sql += " NOT FOR REPLICATION"
	}
	b.checked(table, sql, k.IsDisabled)
}

func (b *builder) checkConstraint(c model.CheckConstraint) {
	table, ok := b.owner(c.DefiningTable)
	if !ok {
		return
	}
	sql := b.constraintName(c.Element) + "CHECK "
	if c.IsNotForReplication {
		sql += "NOT FOR REPLICATION "
	}
	b.checked(table, sql+"("+b.expression(c.CheckExpressionScript)+")", c.IsDisabled, c.CheckExpressionScript)
}

// checked adds a constraint that the server can trust or not.
func (b *builder) checked(table, constraint string, disabled bool, scripts ...model.Script) {
	check := "CHECK"
	if disabled || b.element.IsNotTrusted() {
		check = "NOCHECK"
	}
	b.add("ALTER TABLE "+table+" WITH "+check+" ADD "+constraint+";", scripts...)
	if !disabled {
		return
	}
	// Extract gives a disabled constraint its name, also one the server made up.
	if b.element.Name == "" {
		b.unsupported("a disabled constraint without a name")
		return
	}
	b.add("ALTER TABLE " + table + " NOCHECK CONSTRAINT " + b.quotedLast(b.element.Name) + ";")
}

func (b *builder) defaultConstraint(d model.DefaultConstraint) {
	table, ok := b.owner(d.DefiningTable)
	if !ok {
		return
	}
	b.add(strings.Join([]string{"ALTER TABLE", table, "ADD", b.constraintName(d.Element) + "DEFAULT", b.expression(d.DefaultExpressionScript),
		"FOR", b.quotedLast(d.ForColumn.Name)}, " ")+";", d.DefaultExpressionScript)
}
