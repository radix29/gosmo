package gosmo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/radix29/gosmo/tsql"
)

// ============================================================
// Scripter — schema objects below the table (index, constraint,
// sequence, synonym)
// ============================================================

// indexedByName is the table or indexed view schema.name, as the Table its
// index and statistic scripts are built from (View.carrier). A name that is
// neither answers TableByName's error.
func (sc *Scripter) indexedByName(ctx context.Context, schema, name string) (*Table, error) {
	t, err := sc.db.TableByName(ctx, schema, name)
	if !errors.Is(err, ErrNotFound) {
		return t, err
	}
	v, verr := sc.db.ViewByName(ctx, schema, name)
	if errors.Is(verr, ErrNotFound) {
		return nil, err
	}
	if verr != nil {
		return nil, verr
	}
	return v.carrier(), nil
}

// ScriptIndex generates the CREATE (or DROP) script for one index on a
// table or an indexed view, which table then names. An index backing a primary key or unique constraint is scripted as
// the ALTER TABLE ... ADD CONSTRAINT it really is — CREATE INDEX cannot
// recreate it. The index's extended properties follow, and a constraint's
// own with them (ScriptOptions.ExtendedProperties).
//
// An index of a type with no CREATE form here — a vector index, a type a
// newer SQL Server adds — is refused with ErrUnsupported unless only its
// DROP is asked for.
//
// As in ScriptTable, a graph table's internal columns are written as their
// pseudo-columns ($node_id, $from_id, ...), and an index of a
// memory-optimized table as the ALTER TABLE ... ADD/DROP INDEX such a table
// takes (a hash index with its BUCKET_COUNT).
func (sc *Scripter) ScriptIndex(ctx context.Context, schema, table, name string) (string, error) {
	if err := requireSchema("script index", schema, table); err != nil {
		return "", err
	}
	t, err := sc.indexedByName(ctx, schema, table)
	if err != nil {
		return "", err
	}
	indexes, err := t.Indexes(ctx)
	if err != nil {
		return "", err
	}
	idx, err := tableChild("index", indexes, schema, table, name, func(x *Index) string { return x.Name })
	if err != nil {
		return "", err
	}
	if err := hiddenDefinitionRefusal("index "+QuoteName(idx.Name)+" on "+qualifiedName(schema, table),
		sc.opts.verb(), nil, []*Index{idx}, nil); err != nil {
		return "", err
	}
	// Refused before the DROP is written: DROP + CREATE with nothing to
	// create would lose the index.
	if sc.opts.verb() != ScriptDrop && !idx.IsPrimaryKey && !idx.IsUniqueConstraint && !idx.isScriptable() &&
		!(t.IsMemoryOptimized && idx.Type == IndexTypeNonClusteredHash) {
		return "", unsupportedf("gosmo: script index %s on %s: no CREATE form for this %s index",
			QuoteName(idx.Name), qualifiedName(schema, table), idx.Type)
	}
	if t.IsNode || t.IsEdge {
		// As in ScriptTable: a graph table's internal columns carry a
		// per-table GUID and are written as their pseudo-columns.
		cols, err := t.Columns(ctx)
		if err != nil {
			return "", err
		}
		if g := graphScriptIndexes([]*Index{idx}, cols, tableScriptOptions{IsNode: t.IsNode, IsEdge: t.IsEdge}); len(g) == 1 {
			idx = g[0]
		}
	}
	var script string
	if t.IsMemoryOptimized {
		script = buildMemoryOptimizedIndexScript(idx, qualifiedName(schema, table), sc.opts)
	} else {
		// The table's own data space decides whether the index needs its ON
		// clause (indexDataSpaceClause).
		tableDS, err := t.DataSpace(ctx)
		if err != nil {
			return "", err
		}
		script = buildIndexScript(idx, qualifiedName(schema, table), tableDS, sc.opts, sc.db.server.IsFabricDW())
	}
	if idx.IsPrimaryKey || idx.IsUniqueConstraint {
		return sc.withTableChildExtendedProperties(ctx, script, t, idx.Name, "INDEX", "CONSTRAINT")
	}
	return sc.withTableChildExtendedProperties(ctx, script, t, idx.Name, "INDEX")
}

// tableChild picks the table child the Scripter was asked for by matchName:
// the name an Object Explorer node carries is the exact catalog name, and in
// a case-sensitive database a case-blind match can script a sibling instead.
func tableChild[T any](kind string, items []T, schema, table, name string, key func(T) string) (T, error) {
	v, err := matchName(items, name, key)
	if errors.Is(err, ErrAmbiguous) {
		return v, fmt.Errorf("gosmo: %s %s on %s: %w: two or more differ from it only in case, give the exact name",
			kind, QuoteName(name), qualifiedName(schema, table), ErrAmbiguous)
	}
	if err != nil {
		return v, notFoundf("gosmo: %s %s on %s not found", kind, QuoteName(name), qualifiedName(schema, table))
	}
	return v, nil
}

// buildIndexScript assembles one index's script from metadata already read.
func buildIndexScript(idx *Index, tableName string, tableDS DataSpace, opts ScriptOptions, isFabricDW bool) string {
	isConstraint := idx.IsPrimaryKey || idx.IsUniqueConstraint
	drop := fmt.Sprintf("DROP INDEX IF EXISTS %s ON %s;\nGO\n", QuoteName(idx.Name), tableName)
	if isConstraint {
		drop = fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT IF EXISTS %s;\nGO\n", tableName, QuoteName(idx.Name))
	}
	return opts.envelope(drop, "", func(sb *strings.Builder) {
		if isConstraint {
			sb.WriteString(scriptKeyConstraint(idx, tableName, tableDS, opts, isFabricDW))
		} else {
			sb.WriteString(scriptIndex(idx, tableName, tableDS, opts))
		}
		if !isFabricDW {
			sb.WriteString(indexDisableStatement(idx, tableName))
		}
	})
}

// buildMemoryOptimizedIndexScript assembles the script of one index of a
// memory-optimized table, which CREATE INDEX and DROP INDEX ... ON refuse:
// such an index is added and dropped by ALTER TABLE ... ADD/DROP INDEX (or
// CONSTRAINT, for a key), in the form CREATE TABLE declares it with —
// memoryOptimizedIndexSpec, a hash index's BUCKET_COUNT included.
func buildMemoryOptimizedIndexScript(idx *Index, tableName string, opts ScriptOptions) string {
	kind, guard := "INDEX", indexExistenceGuard(idx.Name, tableName)
	def := inlineIndexDefinition(idx, tableScriptOptions{IsMemoryOptimized: true}, DataSpace{})
	if idx.IsPrimaryKey || idx.IsUniqueConstraint {
		kind, guard = "CONSTRAINT", constraintExistenceGuard(idx.Name, tableName)
		if idx.IsPrimaryKey {
			def = "CONSTRAINT " + QuoteName(idx.Name) + " PRIMARY KEY " + memoryOptimizedIndexSpec(idx)
		}
	}
	// ALTER TABLE ... DROP INDEX takes no IF EXISTS on such a table (Msg 156).
	drop := fmt.Sprintf("IF EXISTS (SELECT 1 FROM sys.indexes WHERE name = %s AND object_id = OBJECT_ID(%s))\n"+
		"    ALTER TABLE %s DROP %s %s;\nGO\n",
		QuoteLiteral(idx.Name), QuoteLiteral(tableName), tableName, kind, QuoteName(idx.Name))
	return opts.envelope(drop, guard, func(sb *strings.Builder) {
		fmt.Fprintf(sb, "ALTER TABLE %s\n    ADD %s;\nGO\n\n", tableName, def)
	})
}

// scriptKeyConstraint renders the primary key or unique constraint idx backs
// as the ALTER TABLE ... ADD CONSTRAINT that creates it.
func scriptKeyConstraint(idx *Index, tableName string, tableDS DataSpace, opts ScriptOptions, isFabricDW bool) string {
	if isFabricDW {
		return scriptFabricKeyConstraint(idx, tableName, opts)
	}
	if !idx.IsPrimaryKey {
		return scriptUniqueConstraint(idx, tableName, tableDS, opts, false)
	}
	var sb strings.Builder
	if opts.IncludeIfNotExists {
		sb.WriteString(constraintExistenceGuard(idx.Name, tableName))
	}
	clust := "NONCLUSTERED"
	if idx.IsClustered {
		clust = "CLUSTERED"
	}
	fmt.Fprintf(&sb, "ALTER TABLE %s\n    ADD CONSTRAINT %s PRIMARY KEY %s (%s)%s%s;\nGO\n\n",
		tableName, QuoteName(idx.Name), clust, indexColumnList(idx.KeyColumns),
		indexWithClause(idx, " "), indexDataSpaceClause(idx.DataSpace, tableDS))
	return sb.String()
}

// scriptFabricKeyConstraint renders a primary key or unique constraint the way
// Fabric DW accepts one: an ALTER TABLE after the CREATE, always NONCLUSTERED
// NOT ENFORCED, with bare column names. Fabric builds no index for the key, so
// its grammar takes no ASC/DESC, WITH (...) or ON clause.
func scriptFabricKeyConstraint(idx *Index, tableName string, opts ScriptOptions) string {
	var sb strings.Builder
	if opts.IncludeIfNotExists {
		sb.WriteString(constraintExistenceGuard(idx.Name, tableName))
	}
	kind := "UNIQUE"
	if idx.IsPrimaryKey {
		kind = "PRIMARY KEY"
	}
	cols := mapSlice(idx.KeyColumns, func(kc IndexColumn) string { return kc.ref() })
	fmt.Fprintf(&sb, "ALTER TABLE %s\n    ADD CONSTRAINT %s %s NONCLUSTERED (%s) NOT ENFORCED;\nGO\n\n",
		tableName, QuoteName(idx.Name), kind, strings.Join(cols, ", "))
	return sb.String()
}

// ScriptCheckConstraint generates the script for one CHECK constraint, with
// its extended properties (ScriptOptions.ExtendedProperties). A definition the
// caller cannot see (no VIEW DEFINITION) fails CREATE and DROP+CREATE with
// ErrDefinitionHidden; DROP is still scripted.
func (sc *Scripter) ScriptCheckConstraint(ctx context.Context, schema, table, name string) (string, error) {
	if err := requireSchema("script check constraint", schema, table); err != nil {
		return "", err
	}
	t, err := sc.db.TableByName(ctx, schema, table)
	if err != nil {
		return "", err
	}
	checks, err := t.CheckConstraints(ctx)
	if err != nil {
		return "", err
	}
	ck, err := tableChild("check constraint", checks, schema, table, name, func(x *CheckConstraint) string { return x.Name })
	if err != nil {
		return "", err
	}
	// A definition hidden from the caller (NULL without VIEW DEFINITION)
	// cannot be recreated: refuse CREATE and DROP+CREATE before any DROP is
	// emitted. DROP alone needs only the name.
	if err := hiddenDefinitionRefusal("check constraint "+QuoteName(ck.Name)+" on "+qualifiedName(schema, table),
		sc.opts.verb(), nil, nil, []*CheckConstraint{ck}); err != nil {
		return "", err
	}
	return sc.withTableChildExtendedProperties(ctx, buildCheckConstraintScript(ck, qualifiedName(schema, table), sc.opts),
		t, ck.Name, "CONSTRAINT")
}

// buildCheckConstraintScript assembles one CHECK constraint's script.
func buildCheckConstraintScript(ck *CheckConstraint, tableName string, opts ScriptOptions) string {
	drop := fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT IF EXISTS %s;\nGO\n", tableName, QuoteName(ck.Name))
	return opts.envelope(drop, "", func(sb *strings.Builder) {
		sb.WriteString(scriptCheckConstraint(ck, tableName, opts))
	})
}

// scriptCheckConstraint renders the ALTER TABLE ... ADD CONSTRAINT that
// creates ck — shared by the single-constraint script and the table's.
//
// A constraint is recreated as trusted as it was. An untrusted one — disabled,
// or enabled WITH NOCHECK — is added WITH NOCHECK, which skips the check of
// existing rows and leaves it untrusted; a disabled one is then switched off
// by the trailing NOCHECK CONSTRAINT. Adding an untrusted constraint WITH
// CHECK would instead fail on exactly the rows it was left untrusted for.
func scriptCheckConstraint(ck *CheckConstraint, tableName string, opts ScriptOptions) string {
	var sb strings.Builder
	if opts.IncludeIfNotExists {
		sb.WriteString(constraintExistenceGuard(ck.Name, tableName))
	}
	with := "WITH CHECK"
	if ck.IsDisabled || ck.IsNotTrusted {
		with = "WITH NOCHECK"
	}
	nfr := ""
	if ck.IsNotForReplication {
		nfr = " NOT FOR REPLICATION"
	}
	fmt.Fprintf(&sb, "ALTER TABLE %s %s\n    ADD CONSTRAINT %s CHECK%s %s;\nGO\n",
		tableName, with, QuoteName(ck.Name), nfr, ck.Definition)
	if ck.IsDisabled {
		fmt.Fprintf(&sb, "ALTER TABLE %s NOCHECK CONSTRAINT %s;\nGO\n", tableName, QuoteName(ck.Name))
	}
	sb.WriteString("\n")
	return sb.String()
}

// ScriptStatistic generates the CREATE (or DROP) script for one statistics
// object on a table or an indexed view, which table then names.
//
// A statistic an index maintains is refused: it is created and dropped with
// its index, so CREATE STATISTICS under its name collides with the index and
// DROP STATISTICS on it fails (Msg 3739).
func (sc *Scripter) ScriptStatistic(ctx context.Context, schema, table, name string) (string, error) {
	if err := requireSchema("script statistic", schema, table); err != nil {
		return "", err
	}
	t, err := sc.indexedByName(ctx, schema, table)
	if err != nil {
		return "", err
	}
	st, err := t.StatisticByName(ctx, name)
	if err != nil {
		return "", err
	}
	if !st.IsAutoCreated && !st.IsUserCreated {
		return "", invalidf("gosmo: script statistic %q on %s: it belongs to the index of the same name; script the index instead",
			name, t.FullName())
	}
	var cols []string
	if v := sc.opts.verb(); v != ScriptDrop {
		// A filter without VIEW DEFINITION reads NULL while has_filter
		// stays set: recreated unfiltered it would be a different statistic.
		if st.HasFilter && st.FilterDef == "" {
			return "", unsupportedf("gosmo: script statistic %q on %s: its filter: %w; it needs VIEW DEFINITION on the table",
				name, t.FullName(), ErrDefinitionHidden)
		}
		if cols, err = st.Columns(ctx); err != nil {
			return "", err
		}
	}
	return buildStatisticScript(st, cols, t.FullName(), sc.opts)
}

// buildStatisticScript assembles one statistic's script from metadata
// already read: its filter and its NORECOMPUTE, INCREMENTAL, AUTO_DROP and
// persisted sample, the five things that make it the statistic it is. A
// sample the statistic was last built with that is not persisted is not a
// property of the statistic and is not scripted; the server picks its default
// sample, as SSMS's script leaves it to.
//
// A persisted sample is restated as the sample that persists it: 100 as
// FULLSCAN, a whole percent n as SAMPLE n PERCENT. A fractional one (a
// persisted SAMPLE n ROWS reads back as, say, 24.68) has no T-SQL spelling —
// SAMPLE takes a whole percent — so it is rounded up and a comment names the
// original. Dropping it instead would let later automatic updates fall back
// to the default sample with no trace in the script.
//
// The DROP is always guarded: DROP STATISTICS has no IF EXISTS form, and the
// DROP half of DROP And CREATE must be re-runnable.
func buildStatisticScript(st *Statistic, cols []string, tableName string, opts ScriptOptions) (string, error) {
	exists := fmt.Sprintf("EXISTS (SELECT 1 FROM sys.stats WHERE name = %s AND object_id = OBJECT_ID(%s))",
		QuoteLiteral(st.Name), QuoteLiteral(tableName))
	drop := fmt.Sprintf("IF %s\n    DROP STATISTICS %s.%s;\nGO\n", exists, tableName, QuoteName(st.Name))
	guard := fmt.Sprintf("IF NOT %s\n", exists)
	req := CreateStatisticRequest{
		Name:             st.Name,
		Columns:          cols,
		FilterDefinition: st.FilterDef,
		NoRecompute:      st.NoRecompute,
		Incremental:      st.IsIncremental,
		AutoDrop:         st.AutoDrop,
	}
	// The note heads the CREATE: before its IF NOT EXISTS guard when there
	// is one, so the guard and its statement stay adjacent.
	note := persistedSample(st.PersistedSamplePercent, &req)
	if opts.IncludeIfNotExists {
		guard, note = note+guard, ""
	}
	return opts.envelopeErr(drop, guard, func(sb *strings.Builder) error {
		sb.WriteString(note)
		stmt, err := buildCreateStatisticStatement(tableName, req)
		if err != nil {
			return err
		}
		sb.WriteString(stmt)
		sb.WriteString(";\nGO\n")
		return nil
	})
}

// persistedSample sets req's sampling to persist pct, a statistic's
// PersistedSamplePercent, and returns the comment line a fractional pct needs
// ("" for none). 0 persists nothing and leaves req alone.
func persistedSample(pct float64, req *CreateStatisticRequest) string {
	if pct <= 0 {
		return ""
	}
	req.PersistSamplePercent = true
	whole := int(math.Ceil(pct))
	if whole >= 100 {
		req.FullScan = true
	} else {
		req.SamplePercent = whole
	}
	if float64(whole) == pct {
		return ""
	}
	return "-- " + tsql.CommentSafe(fmt.Sprintf("The persisted sample was %s percent (a SAMPLE n ROWS); SAMPLE takes a whole percent, so it is rounded up to %d.",
		strconv.FormatFloat(pct, 'f', -1, 64), whole)) + "\n"
}

// scriptedStatistic is one user-created statistic as a table or view script
// restates it (ScriptOptions.Statistics): the Statistic's own fields and its
// columns in stat-column order.
type scriptedStatistic struct {
	st   *Statistic
	cols []string
}

// userStatisticsSelect reads the user-created statistics of the objects
// object selects ("= @p1", or allTables), one row per statistic column,
// ordered so each statistic's rows are adjacent. An index's own statistic
// and an auto-created one have user_created = 0.
//
// The persisted sample comes from sys.dm_db_stats_properties, OUTER APPLYed
// as statisticSelect does, so a login that cannot read it gets NULL (none
// persisted) rather than losing the statistic. The APPLY is left out where
// the column is not there to read: on an instance without it, and on Fabric
// DW, which has no such DMF to apply.
func userStatisticsSelect(object string, srv *Server) string {
	autoDrop, persisted, apply := "CAST(0 AS bit)", "CAST(NULL AS float)", ""
	if !srv.IsFabricDW() {
		autoDrop = bitSince(srv.serverMajorVersion(), SQLServer2022, "s.auto_drop")
		if hasPersistedSamplePercent(srv) {
			persisted = persistedSamplePercentCol(srv)
			apply = "\nOUTER  APPLY sys.dm_db_stats_properties(s.object_id, s.stats_id) sp"
		}
	}
	return `
SELECT s.name, s.has_filter, ISNULL(s.filter_definition, ''),
       s.no_recompute, s.is_incremental, ` + autoDrop + `,
       ` + persisted + `, c.name, s.object_id
FROM   sys.stats s
JOIN   sys.stats_columns sc ON sc.object_id = s.object_id AND sc.stats_id = s.stats_id
JOIN   sys.columns c ON c.object_id = sc.object_id AND c.column_id = sc.column_id` + apply + `
WHERE  s.user_created = 1 AND s.object_id ` + object + `
ORDER  BY s.object_id, s.name, sc.stats_column_id`
}

// scanUserStatistics groups userStatisticsSelect's rows by object_id. owner
// gives the table each statistic is on, nil for one to drop.
func scanUserStatistics(rows rowSource, owner func(id int) *Table) (map[int][]scriptedStatistic, error) {
	out := map[int][]scriptedStatistic{}
	for rows.Next() {
		var id int
		var col string
		var persisted sql.NullFloat64
		st := &Statistic{IsUserCreated: true}
		if err := rows.Scan(&st.Name, &st.HasFilter, &st.FilterDef, &st.NoRecompute, &st.IsIncremental,
			&st.AutoDrop, &persisted, &col, &id); err != nil {
			return nil, err
		}
		st.PersistedSamplePercent = persisted.Float64
		t := owner(id)
		if t == nil {
			continue
		}
		list := out[id]
		if n := len(list); n > 0 && list[n-1].st.Name == st.Name {
			list[n-1].cols = append(list[n-1].cols, col)
			continue
		}
		st.table = t
		out[id] = append(list, scriptedStatistic{st: st, cols: []string{col}})
	}
	return out, rows.Err()
}

// scriptedStatistics is what ScriptOptions.Statistics adds to t's script:
// its user-created statistics, from sc.tables when that covers t, and none
// when the option is off or the verb is a bare DROP. t needs only its
// ObjectID, so a Table carrying a view's serves ScriptView.
func (sc *Scripter) scriptedStatistics(ctx context.Context, t *Table) ([]scriptedStatistic, error) {
	if !sc.opts.Statistics || sc.opts.verb() == ScriptDrop {
		return nil, nil
	}
	if pre := sc.tables; pre != nil {
		if _, ok := pre.options[t.ObjectID]; ok {
			return pre.stats[t.ObjectID], nil
		}
	}
	rows, err := sc.db.query(ctx, userStatisticsSelect("= @p1", sc.db.server), t.ObjectID)
	if err != nil {
		return nil, fmt.Errorf("gosmo: read statistics for %s: %w", t.FullName(), err)
	}
	defer rows.Close()
	stats, err := scanUserStatistics(rows, func(int) *Table { return t })
	if err != nil {
		return nil, fmt.Errorf("gosmo: read statistics for %s: %w", t.FullName(), err)
	}
	return stats[t.ObjectID], nil
}

// scriptTableStatistic renders one statistic of a table or view script as
// CREATE STATISTICS, guarded as ScriptStatistic guards it. The surrounding
// script carries the verb, so the statistic's own envelope is always the
// CREATE: under DROP AND CREATE the DROP TABLE has already removed it.
//
// A statistic whose filter the login cannot see becomes a comment naming it,
// where ScriptStatistic refuses: recreated unfiltered it would be a different
// statistic, and one statistic must not fail the whole table.
//
// A persisted sample is scripted but cannot take effect here: SQL Server keeps
// PERSIST_SAMPLE_PERCENT only for a statistic built over rows, and the table
// the script creates is empty (verified 2026-12-04 on 13.0.6500 and
// 17.0.1155: the flag reads 0, and an UPDATE STATISTICS on the empty table
// does not set it either). A comment gives the UPDATE STATISTICS to run once
// the data is loaded.
func scriptTableStatistic(s scriptedStatistic, tableName string, opts ScriptOptions) string {
	if s.st.HasFilter && s.st.FilterDef == "" {
		return "-- " + tsql.CommentSafe(fmt.Sprintf("Statistic %s on %s is not scripted: its filter is not visible to the login (it needs VIEW DEFINITION).",
			QuoteName(s.st.Name), tableName)) + "\n\n"
	}
	create := opts
	create.Verb, create.ScriptDrops = ScriptCreate, false
	script, err := buildStatisticScript(s.st, s.cols, tableName, create)
	if err != nil {
		// Unreachable from the catalog — a statistic has a name and a
		// column — but a script must not lose one in silence.
		return "-- " + tsql.CommentSafe(fmt.Sprintf("Statistic %s on %s is not scripted: %v", QuoteName(s.st.Name), tableName, err)) + "\n\n"
	}
	if pct := s.st.PersistedSamplePercent; pct > 0 {
		var req CreateStatisticRequest
		persistedSample(pct, &req)
		sample := "FULLSCAN"
		if !req.FullScan {
			sample = fmt.Sprintf("SAMPLE %d PERCENT", req.SamplePercent)
		}
		script += "-- " + tsql.CommentSafe(fmt.Sprintf("SQL Server persists a sample only for a statistic built over rows; once %s is loaded, run: UPDATE STATISTICS %s %s WITH %s, PERSIST_SAMPLE_PERCENT = ON;",
			tableName, tableName, QuoteName(s.st.Name), sample)) + "\n"
	}
	return script + "\n"
}

// ScriptForeignKey generates the script for one foreign key, with its
// extended properties (ScriptOptions.ExtendedProperties).
func (sc *Scripter) ScriptForeignKey(ctx context.Context, schema, table, name string) (string, error) {
	if err := requireSchema("script foreign key", schema, table); err != nil {
		return "", err
	}
	t, err := sc.db.TableByName(ctx, schema, table)
	if err != nil {
		return "", err
	}
	fks, err := t.ForeignKeys(ctx)
	if err != nil {
		return "", err
	}
	fk, err := tableChild("foreign key", fks, schema, table, name, func(x *ForeignKey) string { return x.Name })
	if err != nil {
		return "", err
	}
	return sc.scriptTableForeignKey(ctx, t, fk)
}

// scriptTableForeignKey is ScriptForeignKey for a key already read.
func (sc *Scripter) scriptTableForeignKey(ctx context.Context, t *Table, fk *ForeignKey) (string, error) {
	if err := hiddenForeignKeyRefusal(fk, sc.opts.verb()); err != nil {
		return "", err
	}
	return sc.withTableChildExtendedProperties(ctx, buildForeignKeyScript(fk, qualifiedName(t.Schema, t.Name), sc.opts, sc.db.server.IsFabricDW()),
		t, fk.Name, "CONSTRAINT")
}

func hiddenForeignKeyRefusal(fk *ForeignKey, verb ScriptVerb) error {
	if verb == ScriptDrop {
		return nil
	}
	hidden := fk.ReferencedSchema == "" || fk.ReferencedTable == "" || len(fk.Columns) == 0 ||
		len(fk.Columns) != len(fk.ReferencedColumns)
	for _, name := range fk.Columns {
		hidden = hidden || name == ""
	}
	for _, name := range fk.ReferencedColumns {
		hidden = hidden || name == ""
	}
	if hidden {
		return unsupportedf("gosmo: script foreign key %s: referenced table or columns: %w; "+
			"it needs VIEW DEFINITION on the referenced table", QuoteName(fk.Name), ErrDefinitionHidden)
	}
	return nil
}

// tableEdgeConstraints is t.EdgeConstraints, from sc.tables when that covers
// t.
func (sc *Scripter) tableEdgeConstraints(ctx context.Context, t *Table) ([]*EdgeConstraint, error) {
	if pre := sc.tables; pre != nil {
		if _, ok := pre.options[t.ObjectID]; ok {
			return pre.ecs[t.ObjectID], nil
		}
	}
	return t.EdgeConstraints(ctx)
}

// tableForeignKeys is t.ForeignKeys, from sc.tables when that covers t.
func (sc *Scripter) tableForeignKeys(ctx context.Context, t *Table) ([]*ForeignKey, error) {
	if pre := sc.tables; pre != nil {
		if _, ok := pre.options[t.ObjectID]; ok {
			return pre.fks[t.ObjectID], nil
		}
	}
	return t.ForeignKeys(ctx)
}

// buildForeignKeyScript assembles one foreign key's script, reusing the same
// renderer ScriptTable uses for the table's own keys.
func buildForeignKeyScript(fk *ForeignKey, tableName string, opts ScriptOptions, isFabricDW bool) string {
	drop := fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT IF EXISTS %s;\nGO\n", tableName, QuoteName(fk.Name))
	return opts.envelope(drop, "", func(sb *strings.Builder) {
		sb.WriteString(scriptForeignKey(fk, tableName, opts, isFabricDW))
	})
}

// ScriptSequence generates the CREATE (or DROP) script for one sequence, with
// its extended properties (ScriptOptions.ExtendedProperties).
func (sc *Scripter) ScriptSequence(ctx context.Context, schema, name string) (string, error) {
	if err := requireSchema("script sequence", schema, name); err != nil {
		return "", err
	}
	seq, err := sc.db.SequenceByName(ctx, schema, name)
	if err != nil {
		return "", err
	}
	if seq.IsTypeHidden {
		return "", unsupportedf("gosmo: script sequence %s: its user-defined type is one the login cannot see; "+
			"it needs REFERENCES or VIEW DEFINITION on the type", qualifiedName(seq.Schema, seq.Name))
	}
	return sc.withExtendedPropertiesAt(ctx, buildSequenceScript(seq, sc.opts), "sequence "+qualifiedName(seq.Schema, seq.Name),
		1, seq.ObjectID, ExtendedPropertyLevel{Level0Type: "SCHEMA", Level0Name: seq.Schema, Level1Type: "SEQUENCE", Level1Name: seq.Name})
}

// buildSequenceScript assembles one sequence's script. START WITH is the
// next value the sequence would hand out (sequenceStartWith), not the value
// it was created with: scripting a sequence and running the script elsewhere
// has to keep handing out unused numbers.
func buildSequenceScript(seq *Sequence, opts ScriptOptions) string {
	fullName := qualifiedName(seq.Schema, seq.Name)
	drop := fmt.Sprintf("DROP SEQUENCE IF EXISTS %s;\nGO\n", fullName)
	return opts.envelope(drop, "", func(sb *strings.Builder) {
		// A sequence may be declared over a user-defined alias type, whose name
		// alone resolves against the executing principal's default schema when
		// the script is re-run — a different type, or none. Qualify anything
		// that is not a built-in. A built-in decimal/numeric carries its
		// precision: the bare name means (18,0), so numeric(12,0) came back
		// wider than it went in.
		dataType := QuoteName(string(seq.DataType))
		if s := seq.DataTypeSchema; s != "" && !strings.EqualFold(s, "sys") {
			dataType = qualifiedName(s, string(seq.DataType))
		} else if (seq.DataType == DataTypeDecimal || seq.DataType == DataTypeNumeric) && seq.Precision > 0 {
			dataType += fmt.Sprintf("(%d,%d)", seq.Precision, seq.Scale)
		}
		start, exhausted := sequenceStartWith(seq)
		// Checked before the comment below as well as the statement: a
		// hand-built Sequence may carry a line break there.
		start = scriptInteger("sequence start value", start)
		if exhausted {
			// The name stays out of the comment: a bracketed name may hold a
			// line break, which would end the comment and turn the rest into
			// T-SQL.
			fmt.Fprintf(sb, "-- This sequence is exhausted: it does not cycle and has handed out\n"+
				"-- its last value, %s. START WITH repeats that value, so the\n"+
				"-- recreated sequence hands it out once more, then is exhausted too.\n", start)
		}
		if opts.IncludeIfNotExists {
			fmt.Fprintf(sb, "IF OBJECT_ID(%s, N'SO') IS NULL\n", QuoteLiteral(fullName))
		}
		fmt.Fprintf(sb, "CREATE SEQUENCE %s\n    AS %s\n    START WITH %s\n    INCREMENT BY %s\n    MINVALUE %s\n    MAXVALUE %s\n",
			fullName, dataType, start, scriptInteger("sequence increment", seq.Increment),
			scriptInteger("sequence minimum", seq.MinValue), scriptInteger("sequence maximum", seq.MaxValue))
		if seq.IsCycling {
			sb.WriteString("    CYCLE\n")
		} else {
			sb.WriteString("    NO CYCLE\n")
		}
		switch {
		case seq.IsCached && seq.CacheSize > 0:
			fmt.Fprintf(sb, "    CACHE %d;\n", seq.CacheSize)
		case seq.IsCached:
			sb.WriteString("    CACHE;\n")
		default:
			sb.WriteString("    NO CACHE;\n")
		}
		sb.WriteString("GO\n")
	})
}

// sequenceStartWith returns the value a recreated seq must START WITH so that
// its first NEXT VALUE FOR is one the original has not handed out yet.
//
// current_value is the *last* value handed out, so starting there re-issues
// it — a duplicate key the first time the copy is used. The next value is
// last_used_value + increment; when last_used_value is NULL nothing has been
// handed out since CREATE or RESTART, and start_value (which RESTART moves)
// is next. Before 2017 there is no last_used_value, and current_value +
// increment is used instead: for a sequence never used, that skips one
// number, but it never repeats one.
//
// Past the end of its range a cycling sequence wraps to MINVALUE (MAXVALUE
// for a negative increment). A non-cycling one is exhausted: there is no
// unused value to start at, so its last value is returned with exhausted
// set, and the caller says so in the script.
func sequenceStartWith(seq *Sequence) (start string, exhausted bool) {
	last := seq.LastUsedValue
	if last == "" && seq.noLastUsed {
		last = seq.CurrentValue
	}
	if last == "" {
		return seq.StartValue, false
	}
	lastN, ok1 := new(big.Int).SetString(last, 10)
	inc, ok2 := new(big.Int).SetString(seq.Increment, 10)
	lo, ok3 := new(big.Int).SetString(seq.MinValue, 10)
	hi, ok4 := new(big.Int).SetString(seq.MaxValue, 10)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		// Not reachable from a catalog read — a sequence's values are
		// integers — but a hand-built Sequence may carry anything; its
		// last value is at least within range.
		return last, false
	}
	next := new(big.Int).Add(lastN, inc)
	switch {
	case inc.Sign() > 0 && next.Cmp(hi) > 0, inc.Sign() < 0 && next.Cmp(lo) < 0:
		if !seq.IsCycling {
			return last, true
		}
		if inc.Sign() > 0 {
			return seq.MinValue, false
		}
		return seq.MaxValue, false
	}
	return next.String(), false
}

// ScriptSynonym generates the CREATE (or DROP) script for one synonym, with
// its extended properties (ScriptOptions.ExtendedProperties).
func (sc *Scripter) ScriptSynonym(ctx context.Context, schema, name string) (string, error) {
	if err := requireSchema("script synonym", schema, name); err != nil {
		return "", err
	}
	syn, err := sc.db.SynonymByName(ctx, schema, name)
	if err != nil {
		return "", err
	}
	return sc.withExtendedPropertiesAt(ctx, buildSynonymScript(syn, sc.opts), "synonym "+qualifiedName(syn.Schema, syn.Name),
		1, syn.ObjectID, ExtendedPropertyLevel{Level0Type: "SCHEMA", Level0Name: syn.Schema, Level1Type: "SYNONYM", Level1Name: syn.Name})
}

// buildSynonymScript assembles one synonym's script. BaseObject comes from
// sys.synonyms already bracket-quoted, so it is emitted as stored.
func buildSynonymScript(syn *Synonym, opts ScriptOptions) string {
	fullName := qualifiedName(syn.Schema, syn.Name)
	drop := fmt.Sprintf("DROP SYNONYM IF EXISTS %s;\nGO\n", fullName)
	guard := fmt.Sprintf("IF OBJECT_ID(%s, N'SN') IS NULL\n", QuoteLiteral(fullName))
	return opts.envelope(drop, guard, func(sb *strings.Builder) {
		fmt.Fprintf(sb, "CREATE SYNONYM %s FOR %s;\nGO\n", fullName, scriptObjectName("base object name", syn.BaseObject))
	})
}

// ScriptPartitionFunction generates the CREATE (or DROP) script for one
// partition function, with its extended properties
// (ScriptOptions.ExtendedProperties).
func (sc *Scripter) ScriptPartitionFunction(ctx context.Context, name string) (string, error) {
	pf, err := sc.db.PartitionFunctionByName(ctx, name)
	if err != nil {
		return "", err
	}
	return sc.withExtendedPropertiesAt(ctx, buildPartitionFunctionScript(pf, sc.opts), fmt.Sprintf("partition function %q", pf.Name),
		21, pf.FunctionID, ExtendedPropertyLevel{Level0Type: "PARTITION FUNCTION", Level0Name: pf.Name})
}

// buildPartitionFunctionScript assembles one partition function's script.
func buildPartitionFunctionScript(pf *PartitionFunction, opts ScriptOptions) string {
	drop := fmt.Sprintf("DROP PARTITION FUNCTION IF EXISTS %s;\nGO\n", QuoteName(pf.Name))
	guard := fmt.Sprintf("IF NOT EXISTS (SELECT 1 FROM sys.partition_functions WHERE name = %s)\n",
		QuoteLiteral(pf.Name))
	return opts.envelope(drop, guard, func(sb *strings.Builder) {
		side := "LEFT"
		if pf.IsRight {
			side = "RIGHT"
		}
		fmt.Fprintf(sb, "CREATE PARTITION FUNCTION %s (%s)\n    AS RANGE %s FOR VALUES (%s);\nGO\n",
			QuoteName(pf.Name), TypeString(pf.InputType, pf.MaxLength, pf.Precision, pf.Scale), side,
			strings.Join(pf.Boundaries, ", "))
	})
}

// ScriptPartitionScheme generates the CREATE (or DROP) script for one
// partition scheme, with its extended properties
// (ScriptOptions.ExtendedProperties).
func (sc *Scripter) ScriptPartitionScheme(ctx context.Context, name string) (string, error) {
	ps, err := sc.db.PartitionSchemeByName(ctx, name)
	if err != nil {
		return "", err
	}
	// A scheme is a data space: its properties are class 20, a filegroup's
	// class, keyed by data_space_id.
	return sc.withExtendedPropertiesAt(ctx, buildPartitionSchemeScript(ps, sc.opts), fmt.Sprintf("partition scheme %q", ps.Name),
		20, ps.SchemeID, ExtendedPropertyLevel{Level0Type: "PARTITION SCHEME", Level0Name: ps.Name})
}

// buildPartitionSchemeScript assembles one partition scheme's script.
func buildPartitionSchemeScript(ps *PartitionScheme, opts ScriptOptions) string {
	drop := fmt.Sprintf("DROP PARTITION SCHEME IF EXISTS %s;\nGO\n", QuoteName(ps.Name))
	guard := fmt.Sprintf("IF NOT EXISTS (SELECT 1 FROM sys.partition_schemes WHERE name = %s)\n",
		QuoteLiteral(ps.Name))
	return opts.envelope(drop, guard, func(sb *strings.Builder) {
		fmt.Fprintf(sb, "CREATE PARTITION SCHEME %s\n    AS PARTITION %s TO (%s);\nGO\n",
			QuoteName(ps.Name), QuoteName(ps.FunctionName), quoteNames(ps.FileGroups))
	})
}
