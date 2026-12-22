package gosmo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/radix29/gosmo/tsql"
)

// ============================================================
// Table
// ============================================================

// ScriptTable generates a CREATE TABLE (or DROP TABLE) script.
func (sc *Scripter) ScriptTable(ctx context.Context, schema, name string) (string, error) {
	if err := requireSchema("script table", schema, name); err != nil {
		return "", err
	}
	t, err := sc.db.TableByName(ctx, schema, name)
	if err != nil {
		return "", err
	}
	return sc.scriptTable(ctx, t)
}

// scriptTable is ScriptTable for a table already looked up. Its inputs come
// from sc.tables when that covers t, and from one query each otherwise.
func (sc *Scripter) scriptTable(ctx context.Context, t *Table) (string, error) {
	schema, name := t.Schema, t.Name
	var err error
	p := tableScriptParts{isFabricDW: sc.db.server.IsFabricDW()}
	pre := sc.tables
	if pre != nil {
		if _, ok := pre.options[t.ObjectID]; !ok {
			pre = nil
		}
	}
	// The table-wide options come first: they decide whether this table is
	// one the scripter refuses, and a refusal must come before any script.
	if pre != nil {
		p.table = pre.options[t.ObjectID]
	} else if p.table, err = t.scriptOptions(ctx); err != nil {
		return "", err
	}
	if err := p.table.refusal(t.FullName()); err != nil {
		return "", err
	}
	if pre != nil {
		p.cols = pre.cols[t.ObjectID]
	} else if p.cols, err = t.Columns(ctx); err != nil {
		return "", err
	}
	if err := hiddenTypeRefusal("table "+t.FullName(), p.cols); err != nil {
		return "", err
	}
	if v := sc.opts.verb(); !p.table.IsExternal && (v == ScriptDrop || v == ScriptDropAndCreate) {
		if p.boundBy, p.boundByHidden, err = t.schemaBoundDependents(ctx); err != nil {
			return "", err
		}
		if p.referencedBy, err = t.referencingForeignKeys(ctx); err != nil {
			return "", err
		}
	}
	if p.table.IsExternal {
		// An external table has no indexes, constraints or data space of
		// its own; what it has instead is the data source and file format
		// it reads through.
		script, err := sc.scriptExternalTable(ctx, schema, name, p)
		if err != nil {
			return "", err
		}
		return sc.withTableExtendedProperties(ctx, t, p, script)
	}
	if pre != nil {
		p.indexes, p.fks, p.checks = pre.indexes[t.ObjectID], pre.fks[t.ObjectID], pre.checks[t.ObjectID]
		if err := t.attachSelectiveXML(ctx, p.indexes); err != nil {
			return "", err
		}
		if err := t.attachJSONIndexes(ctx, p.indexes); err != nil {
			return "", err
		}
	} else {
		if p.indexes, err = t.Indexes(ctx); err != nil {
			return "", err
		}
		if p.fks, err = t.ForeignKeys(ctx); err != nil {
			return "", err
		}
		if p.checks, err = t.CheckConstraints(ctx); err != nil {
			return "", err
		}
	}
	if err := hiddenDefinitionRefusal("table "+t.FullName(), sc.opts.verb(), p.cols, p.indexes, p.checks); err != nil {
		return "", err
	}
	if !sc.opts.DeferReferences {
		for _, fk := range p.fks {
			if slices.Contains(p.table.FileTableSystemObjects, fk.Name) {
				continue
			}
			if err := hiddenForeignKeyRefusal(fk, sc.opts.verb()); err != nil {
				return "", err
			}
		}
	}
	// The table's own ON clause comes from its heap or clustered index, and
	// a heap is not in the index list at all — see Table.DataSpace.
	if pre != nil {
		p.ds = pre.ds[t.ObjectID]
	} else if p.ds, err = t.DataSpace(ctx); err != nil {
		return "", err
	}
	if t.IsEdge {
		if p.ecs, err = sc.tableEdgeConstraints(ctx, t); err != nil {
			return "", err
		}
	}
	if p.stats, err = sc.scriptedStatistics(ctx, t); err != nil {
		return "", err
	}
	if p.table.IsFileTable {
		return sc.withTableExtendedProperties(ctx, t, p, buildFileTableScript(schema, name, sc.db.Name, p, sc.opts))
	}
	return sc.withTableExtendedProperties(ctx, t, p, buildTableScript(schema, name, sc.db.Name, p, sc.opts))
}

// withTableExtendedProperties appends the table's extended properties to its
// script (see ScriptOptions.ExtendedProperties). A FileTable's
// system-defined constraints and indexes are AS FILETABLE's to create, under
// names of the replay's own, so their properties have nothing to land on and
// are left out with them. So are a deferred foreign key's (DeferReferences):
// the key does not exist yet, and its own script adds them (Msg 15135 on
// replay otherwise). An edge constraint cannot carry one (Msg 15135 for every
// level form, SQL Server 2025, 2026-11-07).
func (sc *Scripter) withTableExtendedProperties(ctx context.Context, t *Table, p tableScriptParts, script string) (string, error) {
	props, err := sc.scriptExtendedProperties(ctx, t.ObjectID, true, func(ep scriptedExtProp) bool {
		if ep.level.Level2Type == "COLUMN" {
			return false
		}
		if slices.Contains(p.table.FileTableSystemObjects, ep.level.Level2Name) {
			return true
		}
		return sc.opts.DeferReferences && ep.level.Level2Type == "CONSTRAINT" &&
			slices.ContainsFunc(p.fks, func(fk *ForeignKey) bool { return fk.Name == ep.level.Level2Name })
	})
	if err != nil {
		return "", fmt.Errorf("gosmo: script table %s: %w", t.FullName(), err)
	}
	return script + props, nil
}

// tableScriptParts is everything buildTableScript renders from, read by
// ScriptTable.
type tableScriptParts struct {
	cols    []*Column
	indexes []*Index
	fks     []*ForeignKey
	checks  []*CheckConstraint
	ecs     []*EdgeConstraint
	// stats are the user-created statistics, read only when
	// ScriptOptions.Statistics asks for them and the verb creates.
	stats []scriptedStatistic
	ds    DataSpace
	table tableScriptOptions
	// boundBy and referencedBy are what block the DROP — read only for a
	// script that has one.
	boundBy      []schemaBoundDependent
	referencedBy []referencingForeignKey
	// boundByHidden is a login that could not read boundBy: without VIEW
	// DEFINITION on the database, sys.sql_expression_dependencies shows no
	// rows at all, so an empty boundBy says nothing.
	boundByHidden bool

	isFabricDW bool
}

// tableScriptOptions is what a CREATE TABLE says about the table as a whole
// that no column, index or constraint carries.
type tableScriptOptions struct {
	// SystemVersioned is a system-versioned temporal table, whose history
	// table is HistorySchema.HistoryTable.
	SystemVersioned             bool
	HistorySchema, HistoryTable string
	// HistoryRetentionPeriod and HistoryRetentionUnit are the temporal
	// table's HISTORY_RETENTION_PERIOD ("6" and "MONTH"); 0 and "" when it
	// is INFINITE, the default, and before SQL Server 2017.
	HistoryRetentionPeriod int
	HistoryRetentionUnit   string
	// LockEscalation is sys.tables.lock_escalation_desc: TABLE (the
	// default), AUTO or DISABLE.
	LockEscalation string
	// PeriodStart and PeriodEnd are the PERIOD FOR SYSTEM_TIME columns; ""
	// when the table has no period.
	PeriodStart, PeriodEnd string
	// HeapPartitions is each of the heap's partitions' DATA_COMPRESSION and
	// XML_COMPRESSION, in partition_number order; nil when the table is not
	// a heap. A clustered table's compression is its clustered index's, and
	// is rendered with that.
	HeapPartitions []PartitionOptions
	// DatabaseCollation is the database default, against which a column's
	// own collation is compared: a column that differs from it gets a
	// COLLATE clause, since the script would otherwise recreate it with
	// the target database's default.
	DatabaseCollation string

	// The table's kind, copied from Table: a node or edge table (AS NODE /
	// AS EDGE), a memory-optimized one, and the two kinds refusal turns
	// away.
	IsNode, IsEdge, IsMemoryOptimized bool
	IsFileTable, IsExternal           bool
	// Durability is a memory-optimized table's DURABILITY, SCHEMA_AND_DATA or
	// SCHEMA_ONLY.
	Durability string
	// LobDataSpace is the TEXTIMAGE_ON data space, "" when the table has
	// none; LobIsFileGroup is false for a partition scheme, which takes no
	// TEXTIMAGE_ON clause. FileStreamDataSpace is the FILESTREAM_ON one.
	LobDataSpace        string
	LobIsFileGroup      bool
	FileStreamDataSpace string
	// LedgerType is sys.tables.ledger_type: 0 for a non-ledger table, 1 for
	// an updatable ledger table's history table, 2 for an updatable ledger
	// table and 3 for an append-only one. Always 0 before SQL Server 2022.
	LedgerType int
	// IsDroppedLedgerTable is a ledger table that has been dropped, which
	// the ledger keeps under a MSSQL_DroppedLedgerTable_… name.
	IsDroppedLedgerTable bool
	// LedgerViewSchema and LedgerViewName name a ledger table's ledger view,
	// and LedgerViewColumns the view's four ledger columns, in the order
	// LEDGER_VIEW takes them: transaction id, sequence number, operation
	// type, operation type description.
	LedgerViewSchema, LedgerViewName string
	LedgerViewColumns                []string

	// A FileTable's directory, file-name collation and whether its
	// namespace is enabled (sys.filetables), and the names of the
	// constraints and indexes AS FILETABLE created for it — which the table
	// script must not create a second time.
	FileTableDirectory, FileTableCollation string
	FileTableNamespaceEnabled              bool
	FileTableSystemObjects                 []string

	// External is an external table's sys.external_tables row; zero for any
	// other table.
	External externalTableOptions
}

// externalTableOptions is what CREATE EXTERNAL TABLE's WITH clause says,
// read from sys.external_tables.
type externalTableOptions struct {
	DataSource, FileFormat, Location string
	// RejectType is VALUE or PERCENTAGE, "" for a source that takes no
	// reject options; RejectSampleValue applies to PERCENTAGE only.
	RejectType                     string
	RejectValue, RejectSampleValue sql.NullFloat64
	// RemoteSchema and RemoteObject are an elastic-query table's SCHEMA_NAME
	// and OBJECT_NAME, and Distribution with ShardingColumn a shard-map
	// table's DISTRIBUTION; "" when the table has none.
	RemoteSchema, RemoteObject   string
	Distribution, ShardingColumn string
	// RejectedRowLocation and TableOptions are SQL Server 2022's; "" when
	// unset or on an older instance.
	RejectedRowLocation, TableOptions string
}

// scriptOptions reads tableScriptOptions in one round trip.
func (t *Table) scriptOptions(ctx context.Context) (tableScriptOptions, error) {
	o := tableScriptOptions{
		IsNode: t.IsNode, IsEdge: t.IsEdge, IsMemoryOptimized: t.IsMemoryOptimized,
		IsFileTable: t.IsFileTable, IsExternal: t.IsExternal,
	}
	if err := t.db.queryRow(ctx, func(row *sql.Row) error {
		return scanTableScriptOptions(row.Scan, &o)
	}, t.scriptOptionsSelect(), t.ObjectID); err != nil && !errors.Is(err, sql.ErrNoRows) {
		// No row is a table dropped since it was looked up; the column and
		// index reads beside this one answer that with empty lists, and so
		// does this.
		return o, fmt.Errorf("gosmo: script options for %s: %w", t.FullName(), err)
	}
	return o, nil
}

// scanTableScriptOptions reads one row of scriptOptionsSelectWith(…) into o;
// extra are the destinations of the columns that call appended.
func scanTableScriptOptions(scan func(...any) error, o *tableScriptOptions, extra ...any) error {
	var heap, ledgerCols, ftObjects sql.NullString
	e := &o.External
	if err := scan(append([]any{&o.SystemVersioned, &o.HistorySchema, &o.HistoryTable,
		&o.HistoryRetentionPeriod, &o.HistoryRetentionUnit, &o.LockEscalation,
		&o.PeriodStart, &o.PeriodEnd, &heap, &o.DatabaseCollation,
		&o.Durability, &o.LobDataSpace, &o.LobIsFileGroup, &o.FileStreamDataSpace,
		&o.LedgerType, &o.IsDroppedLedgerTable, &o.LedgerViewSchema, &o.LedgerViewName, &ledgerCols,
		&o.FileTableDirectory, &o.FileTableCollation, &o.FileTableNamespaceEnabled, &ftObjects,
		&e.DataSource, &e.FileFormat, &e.Location, &e.RejectType, &e.RejectValue, &e.RejectSampleValue,
		&e.RemoteSchema, &e.RemoteObject, &e.Distribution, &e.ShardingColumn,
		&e.RejectedRowLocation, &e.TableOptions}, extra...)...); err != nil {
		return err
	}
	var err error
	if o.HeapPartitions, err = decodePartitionCompression(heap); err != nil {
		return err
	}
	// Read last-first, so the four come back in view order.
	if o.LedgerViewColumns, err = decodeJSONList(ledgerCols); err != nil {
		return err
	}
	slices.Reverse(o.LedgerViewColumns)
	o.FileTableSystemObjects, err = decodeJSONList(ftObjects)
	return err
}

// scriptOptionsSelect is scriptOptions' query, version-gated.
//
// The ledger columns are SQL Server 2022's, with ledger tables; every table
// on an older instance is a non-ledger one. A ledger view's four ledger
// columns follow the table's own, so they are its last four by column_id,
// read as a jsonList-shaped column. HISTORY_RETENTION_PERIOD is SQL Server
// 2017's; -1 is INFINITE, read as 0 so that it is left implicit.
// sys.filetables and sys.external_tables are older than gosmo's 2016 floor;
// external_tables' rejected_row_location and table_options are 2022's.
//
// The sys.filetables join is gated on t.is_filetable: ungated, SQL Server 17
// re-ran the view's full sysschobjs scan once per table under an empty table
// spool, and over every table of a database (prefetchTables) that was ~1.0 s
// of this statement's ~1.45 s at 500 tables (fix plan F5, 2026-11-18).
// https://learn.microsoft.com/sql/relational-databases/system-catalog-views/sys-tables-transact-sql
func (t *Table) scriptOptionsSelect() string { return t.scriptOptionsSelectWith("", "= @p1") }

// scriptOptionsSelectWith is scriptOptionsSelect with extra appended to the
// select list and the object predicate set to object, as indexListSelectWith.
func (t *Table) scriptOptionsSelectWith(extra, object string) string {
	major := t.db.serverMajorVersion()
	fileFormat := "ISNULL(eff.name, '')"
	fileFormatJoin := "\nLEFT   JOIN sys.external_file_formats eff ON eff.file_format_id = et.file_format_id"
	if t.db.server.IsFabricDW() {
		fileFormat = "CAST('' AS sysname)"
		fileFormatJoin = ""
	}
	return `
SELECT CAST(CASE WHEN t.temporal_type = 2 THEN 1 ELSE 0 END AS BIT),
       ISNULL(OBJECT_SCHEMA_NAME(t.history_table_id), ''),
       ISNULL(OBJECT_NAME(t.history_table_id), ''),
       ` + colSince(major, SQLServer2017, "CASE WHEN t.history_retention_period > 0 THEN t.history_retention_period ELSE 0 END", "CAST(0 AS int)") + `,
       ` + colSince(major, SQLServer2017, "CASE WHEN t.history_retention_period > 0 THEN t.history_retention_period_unit_desc ELSE '' END", "CAST('' AS nvarchar(60))") + `,
       ISNULL(t.lock_escalation_desc, ''),
       ISNULL(COL_NAME(p.object_id, p.start_column_id), ''),
       ISNULL(COL_NAME(p.object_id, p.end_column_id), ''),
       ` + partitionCompressionList(major, "t.object_id", "0") + `,
       ISNULL(CONVERT(sysname, DATABASEPROPERTYEX(DB_NAME(), 'Collation')), ''),
       ISNULL(t.durability_desc, ''),
       ISNULL(lds.name, ''), CAST(CASE WHEN lds.type = 'FG' THEN 1 ELSE 0 END AS bit),
       ISNULL(fds.name, ''),
       ` + colSince(major, SQLServer2022, "t.ledger_type", "CAST(0 AS tinyint)") + `,
       ` + bitSince(major, SQLServer2022, "t.is_dropped_ledger_table") + `,
       ` + colSince(major, SQLServer2022, "ISNULL(OBJECT_SCHEMA_NAME(t.ledger_view_id), '')", "CAST('' AS sysname)") + `,
       ` + colSince(major, SQLServer2022, "ISNULL(OBJECT_NAME(t.ledger_view_id), '')", "CAST('' AS sysname)") + `,
       ` + colSince(major, SQLServer2022, "(SELECT TOP (4) lv.name AS v FROM sys.columns lv WHERE lv.object_id = t.ledger_view_id ORDER BY lv.column_id DESC FOR JSON PATH)",
		"CAST(NULL AS nvarchar(max))") + `,
       ISNULL(ft.directory_name, ''), ISNULL(ft.filename_collation_name, ''), ISNULL(ft.is_enabled, 0),
       ` + jsonList("OBJECT_NAME(so.object_id)",
		"\n        FROM sys.filetable_system_defined_objects so WHERE so.parent_object_id = t.object_id", "") + `,
       ISNULL(eds.name, ''), ` + fileFormat + `, ISNULL(et.location, ''),
       ISNULL(et.reject_type, ''), et.reject_value, et.reject_sample_value,
       ISNULL(et.remote_schema_name, ''), ISNULL(et.remote_object_name, ''),
       ISNULL(et.distribution_desc, ''), ISNULL(COL_NAME(et.object_id, et.sharding_col_id), ''),
       ` + colSince(major, SQLServer2022, "ISNULL(et.rejected_row_location, '')", "CAST('' AS nvarchar(4000))") + `,
       ` + colSince(major, SQLServer2022, "ISNULL(et.table_options, '')", "CAST('' AS nvarchar(1000))") + extra + `
FROM   sys.tables AS t
LEFT   JOIN sys.periods p ON p.object_id = t.object_id
LEFT   JOIN sys.data_spaces lds ON lds.data_space_id = NULLIF(t.lob_data_space_id, 0)
LEFT   JOIN sys.data_spaces fds ON fds.data_space_id = t.filestream_data_space_id
LEFT   JOIN sys.filetables ft ON t.is_filetable = 1 AND ft.object_id = t.object_id
LEFT   JOIN sys.external_tables et ON et.object_id = t.object_id
LEFT   JOIN sys.external_data_sources eds ON eds.data_source_id = et.data_source_id` + fileFormatJoin + `
WHERE  t.object_id ` + object
}

// buildTableScript assembles the CREATE (or DROP) TABLE script from metadata
// already read. Split out of ScriptTable so the assembly — where every
// bug this has had has lived — can be unit-tested without a server; the
// method above is then only the catalog reads that feed it.
func buildTableScript(schema, name, dbName string, p tableScriptParts, opts ScriptOptions) string {
	fullName := qualifiedName(schema, name)

	// DROP TABLE refuses a system-versioned table; versioning has to be
	// switched off first. The history table is left in place, so a DROP
	// And CREATE reattaches it by name and keeps the history.
	var drop strings.Builder
	drop.WriteString(schemaBoundNote(fullName, p.boundBy, p.boundByHidden))
	drop.WriteString(referencingForeignKeyNote(fullName, p.referencedBy, p.table.SystemVersioned))
	if p.table.SystemVersioned {
		if opts.IncludeIfNotExists {
			fmt.Fprintf(&drop, "IF OBJECT_ID(%s, N'U') IS NOT NULL\n    ",
				QuoteLiteral(fullName))
		}
		fmt.Fprintf(&drop, "ALTER TABLE %s SET (SYSTEM_VERSIONING = OFF);\nGO\n", fullName)
	}
	if opts.IncludeIfNotExists {
		fmt.Fprintf(&drop, "IF OBJECT_ID(%s, N'U') IS NOT NULL\n    ",
			QuoteLiteral(fullName))
	}
	fmt.Fprintf(&drop, "DROP TABLE %s;\nGO\n", fullName)

	// The CREATE TABLE's guard follows the header and SET lines, so it is
	// written below rather than passed as the envelope's.
	return opts.envelope(drop.String(), "", func(sb *strings.Builder) {
		if opts.IncludeHeaders {
			fmt.Fprintf(sb, "/* Table: %s  Database: %s */\n", tsql.BlockCommentSafe(fullName), tsql.BlockCommentSafe(dbName))
		}
		sb.WriteString(previewFeaturesNote(p.cols))
		// A graph table's internal columns are AS NODE / AS EDGE's to
		// create, and a column dropped from a ledger table is the ledger's
		// record of it, not a column the table has.
		cols := slices.DeleteFunc(slices.Clone(p.cols), func(col *Column) bool {
			return col.GraphType != 0 || col.IsDroppedLedgerColumn
		})
		pad := planTablePadding(cols, p, opts)
		sb.WriteString(pad.note)
		if pad.set {
			sb.WriteString(paddingSet(pad.createOff))
		}
		// The existence check guards only the CREATE TABLE, and closes before the
		// batch does. Wrapping the indexes and foreign keys in it too — which is
		// what this did — put GO separators inside a BEGIN block: GO is a
		// client-side batch break, so the block was split across batches, leaving
		// batch one with an unclosed BEGIN and the last batch a bare END. The
		// whole script failed to parse. Each following statement gets its own
		// guard instead, which is also what SSMS emits.
		if opts.IncludeIfNotExists {
			fmt.Fprintf(sb, "IF OBJECT_ID(%s, N'U') IS NULL\n", QuoteLiteral(fullName))
		}
		fmt.Fprintf(sb, "CREATE TABLE %s (\n", fullName)

		indexes := graphScriptIndexes(p.indexes, p.cols, p.table)
		if p.isFabricDW {
			indexes = slices.DeleteFunc(slices.Clone(indexes), func(idx *Index) bool {
				return idx.Type == IndexTypeClusteredColumnStore
			})
		}
		inline := inlineIndexes(indexes, p.cols, p.table)

		var pkIdx *Index
		for _, idx := range indexes {
			if idx.IsPrimaryKey {
				pkIdx = idx
				break
			}
		}
		// The primary key is added after the columns when it may name one
		// a later run adds, or is over a computed column, which an index
		// cannot be created on under ANSI_PADDING OFF (Msg 1934).
		pkAfter := pkIdx != nil && !p.isFabricDW && !p.table.IsMemoryOptimized &&
			(len(pad.later) > 0 || pad.createOff && keyHasComputedColumn(pkIdx, cols))

		elems := make([]string, 0, len(cols)+2)
		for _, col := range pad.create {
			elems = append(elems, tableColumnDefinition(col, p.table.DatabaseCollation, p.isFabricDW))
		}
		if p.table.PeriodStart != "" && p.table.PeriodEnd != "" {
			elems = append(elems, fmt.Sprintf("PERIOD FOR SYSTEM_TIME (%s, %s)",
				QuoteName(p.table.PeriodStart), QuoteName(p.table.PeriodEnd)))
		}
		switch {
		case pkIdx != nil && p.table.IsMemoryOptimized:
			elems = append(elems, fmt.Sprintf("CONSTRAINT %s PRIMARY KEY %s",
				QuoteName(pkIdx.Name), memoryOptimizedIndexSpec(pkIdx)))
		case pkIdx != nil && !p.isFabricDW && !pkAfter:
			clust := "NONCLUSTERED"
			if pkIdx.IsClustered {
				clust = "CLUSTERED"
			}
			elems = append(elems, fmt.Sprintf("CONSTRAINT %s PRIMARY KEY %s (%s)%s%s",
				QuoteName(pkIdx.Name), clust, indexColumnList(pkIdx.KeyColumns),
				indexWithClause(pkIdx, " "), indexDataSpaceClause(pkIdx.DataSpace, p.ds)))
		}
		for _, idx := range indexes {
			if inline[idx.Name] {
				elems = append(elems, inlineIndexDefinition(idx, p.table, p.ds))
			}
		}
		for i, e := range elems {
			sb.WriteString("    ")
			sb.WriteString(e)
			if i < len(elems)-1 {
				sb.WriteString(",")
			}
			sb.WriteString("\n")
		}

		var tableOpts []string
		if p.table.IsMemoryOptimized {
			tableOpts = append(tableOpts, "MEMORY_OPTIMIZED = ON")
			if p.table.Durability != "" {
				tableOpts = append(tableOpts, "DURABILITY = "+p.table.Durability)
			}
		} else {
			tableOpts = append(tableOpts, compressionOptions(p.table.HeapPartitions, rowstoreCompressed)...)
			tableOpts = append(tableOpts, xmlCompressionOptions(p.table.HeapPartitions)...)
		}
		if p.table.SystemVersioned {
			tableOpts = append(tableOpts, systemVersioningOption(p.table))
		}
		tableOpts = append(tableOpts, ledgerOptions(p.table)...)
		with := ""
		if len(tableOpts) > 0 {
			with = "\nWITH (" + strings.Join(tableOpts, ", ") + ")"
		}
		// AS NODE / AS EDGE precedes the ON clause; the server refuses it after.
		fmt.Fprintf(sb, ")%s%s%s%s;\nGO\n\n", graphTableClause(p.table),
			dataSpaceClause(p.ds), tableStorageClauses(p), with)
		writePaddingRuns(sb, pad, fullName, p.table.DatabaseCollation, opts)
		if pkAfter {
			sb.WriteString(scriptKeyConstraint(pkIdx, fullName, p.ds, opts, false))
		}
		sb.WriteString(lockEscalationStatement(p.table, fullName))
		sb.WriteString(columnBindings(p.cols, fullName))

		writeTableDependents(sb, indexes, inline, p, fullName, opts)
	})
}

// systemVersioningOption renders a temporal table's SYSTEM_VERSIONING entry
// for CREATE TABLE's WITH clause: its history table and any finite
// retention. Left off, the retention reverts to INFINITE and the history the
// original ages out is kept forever.
func systemVersioningOption(o tableScriptOptions) string {
	var sub []string
	if o.HistoryTable != "" {
		sub = append(sub, "HISTORY_TABLE = "+qualifiedName(o.HistorySchema, o.HistoryTable))
	}
	if o.HistoryRetentionPeriod > 0 && o.HistoryRetentionUnit != "" {
		unit := scriptKeyword("history retention unit", o.HistoryRetentionUnit, "DAY", "WEEK", "MONTH", "YEAR")
		if o.HistoryRetentionPeriod != 1 && !strings.HasPrefix(unit, "<") {
			unit += "S"
		}
		sub = append(sub, fmt.Sprintf("HISTORY_RETENTION_PERIOD = %d %s", o.HistoryRetentionPeriod, unit))
	}
	if len(sub) == 0 {
		return "SYSTEM_VERSIONING = ON"
	}
	return "SYSTEM_VERSIONING = ON (" + strings.Join(sub, ", ") + ")"
}

// lockEscalationStatement renders the ALTER TABLE that restores a table's
// LOCK_ESCALATION, or "" for the default, TABLE. CREATE TABLE has no clause
// for it, so without this the recreated table escalates where the original
// was set not to. A memory-optimized table takes no locks and refuses the
// option.
func lockEscalationStatement(o tableScriptOptions, fullName string) string {
	if o.LockEscalation == "" || strings.EqualFold(o.LockEscalation, "TABLE") || o.IsMemoryOptimized {
		return ""
	}
	return fmt.Sprintf("ALTER TABLE %s SET (LOCK_ESCALATION = %s);\nGO\n\n", fullName,
		scriptKeyword("lock escalation", o.LockEscalation, "AUTO", "DISABLE"))
}

// columnBindings renders the sp_bindrule and sp_bindefault that bind a legacy
// rule or default to a column, as buildUserDefinedDataTypeScript does for a
// type's. Without them the replayed column accepts values the original
// rejects and fills in no default. A binding the column inherits from its
// alias type is not on the Column (columnSelect) and is bound with the type.
func columnBindings(cols []*Column, fullName string) string {
	var sb strings.Builder
	for _, col := range cols {
		column := fullName + "." + QuoteName(col.Name)
		if col.BoundRule != "" {
			fmt.Fprintf(&sb, "EXEC sp_bindrule %s, %s;\nGO\n",
				QuoteLiteral(qualifiedName(col.BoundRuleSchema, col.BoundRule)), QuoteLiteral(column))
		}
		if col.BoundDefault != "" {
			fmt.Fprintf(&sb, "EXEC sp_bindefault %s, %s;\nGO\n",
				QuoteLiteral(qualifiedName(col.BoundDefaultSchema, col.BoundDefault)), QuoteLiteral(column))
		}
	}
	if sb.Len() > 0 {
		sb.WriteString("\n")
	}
	return sb.String()
}

// writeTableDependents writes the statements that follow a CREATE TABLE:
// the indexes and unique constraints not declared inside it (inline, by
// name, and the primary key), the foreign keys, check constraints and edge
// constraints, the user-created statistics, and last the disabling of any
// disabled index.
func writeTableDependents(sb *strings.Builder, indexes []*Index, inline map[string]bool,
	p tableScriptParts, fullName string, opts ScriptOptions) {
	// Non-PK indexes. A unique *constraint* is backed by an index in
	// sys.indexes but is not created with CREATE INDEX — it belongs to the
	// table, and scripting it as an index leaves the constraint missing. On
	// SQL Server the primary key is inline in the CREATE TABLE; Fabric DW
	// takes it only as a NOT ENFORCED ALTER TABLE, so there it is added here.
	//
	// A secondary XML index is built over its primary, which must exist
	// first, so the secondaries go last whatever their index IDs say.
	var ordered, secondaryXML []*Index
	for _, idx := range indexes {
		if idx.PrimaryXMLIndex != "" {
			secondaryXML = append(secondaryXML, idx)
		} else {
			ordered = append(ordered, idx)
		}
	}
	ordered = append(ordered, secondaryXML...)
	for _, idx := range ordered {
		if idx.IsPrimaryKey && p.isFabricDW {
			sb.WriteString(scriptKeyConstraint(idx, fullName, p.ds, opts, true))
			continue
		}
		if idx.IsPrimaryKey || inline[idx.Name] {
			continue
		}
		if idx.IsUniqueConstraint {
			sb.WriteString(scriptUniqueConstraint(idx, fullName, p.ds, opts, p.isFabricDW))
			continue
		}
		sb.WriteString(scriptIndex(idx, fullName, p.ds, opts))
	}

	if !opts.DeferReferences {
		for _, fk := range p.fks {
			sb.WriteString(scriptForeignKey(fk, fullName, opts, p.isFabricDW))
		}
	}
	for _, ck := range p.checks {
		sb.WriteString(scriptCheckConstraint(ck, fullName, opts))
	}
	if !opts.DeferReferences {
		for _, ec := range p.ecs {
			sb.WriteString(scriptEdgeConstraint(ec, fullName, opts))
		}
	}

	for _, st := range p.stats {
		sb.WriteString(scriptTableStatistic(st, fullName, opts))
	}

	// Disabled indexes are disabled last. Disabling a clustered index takes
	// the whole table offline, so doing it where the index is created would
	// fail every CREATE INDEX, ADD CONSTRAINT and CREATE STATISTICS after it.
	if !p.isFabricDW {
		for _, idx := range indexes {
			sb.WriteString(indexDisableStatement(idx, fullName))
		}
	}
}

// tableColumnDefinition renders one column of a CREATE TABLE, in the clause
// order the CREATE TABLE grammar lists. dbCollation is the database default;
// a column collated differently gets a COLLATE clause.
func tableColumnDefinition(col *Column, dbCollation string, isFabricDW bool) string {
	var sb strings.Builder
	name := QuoteName(col.Name)
	switch {
	case col.IsComputed && col.ComputedText != "":
		fmt.Fprintf(&sb, "%s AS %s", name, col.ComputedText)
		if col.IsPersisted {
			sb.WriteString(" PERSISTED")
			// NOT NULL is valid only on a persisted computed column; a
			// non-persisted one's nullability is derived from its expression.
			if !col.IsNullable {
				sb.WriteString(" NOT NULL")
			}
		}
		return sb.String()
	case col.IsColumnSet:
		// A column set takes no nullability clause: it is always nullable.
		fmt.Fprintf(&sb, "%s %s COLUMN_SET FOR ALL_SPARSE_COLUMNS", name, col.TypeString())
		return sb.String()
	}
	fmt.Fprintf(&sb, "%s %s", name, col.TypeString())
	if col.IsFileStream {
		sb.WriteString(" FILESTREAM")
	}
	if col.Collation != "" && dbCollation != "" && !strings.EqualFold(col.Collation, dbCollation) {
		fmt.Fprintf(&sb, " COLLATE %s", col.Collation)
	}
	if col.IsSparse {
		sb.WriteString(" SPARSE")
	}
	if col.MaskingFunction != "" {
		fmt.Fprintf(&sb, " MASKED WITH (FUNCTION = '%s')", escapeSingle(col.MaskingFunction))
	}
	if col.IsIdentity {
		if isFabricDW && col.IdentitySeed == "" && col.IdentityIncrement == "" {
			sb.WriteString(" IDENTITY")
		} else {
			fmt.Fprintf(&sb, " IDENTITY(%s,%s)", col.IdentitySeed, col.IdentityIncrement)
		}
		if col.IdentityNotForReplication {
			sb.WriteString(" NOT FOR REPLICATION")
		}
	}
	if g := generatedAlwaysClauses[col.GeneratedAlwaysType]; g != "" {
		sb.WriteString(" GENERATED ALWAYS AS ")
		sb.WriteString(g)
		// HIDDEN is part of the GENERATED ALWAYS clause and does not parse
		// without it.
		if col.IsHidden {
			sb.WriteString(" HIDDEN")
		}
	}
	if col.IsRowGUID {
		sb.WriteString(" ROWGUIDCOL")
	}
	if col.ColumnEncryptionKey != "" {
		fmt.Fprintf(&sb, " ENCRYPTED WITH (COLUMN_ENCRYPTION_KEY = %s, ENCRYPTION_TYPE = %s, ALGORITHM = '%s')",
			QuoteName(col.ColumnEncryptionKey),
			scriptKeyword("encryption type", col.EncryptionType, "DETERMINISTIC", "RANDOMIZED"),
			escapeSingle(col.EncryptionAlgorithm))
	}
	if !col.IsNullable {
		sb.WriteString(" NOT NULL")
	} else {
		sb.WriteString(" NULL")
	}
	if col.DefaultValue != nil {
		fmt.Fprintf(&sb, " CONSTRAINT %s DEFAULT %s",
			QuoteName(col.DefaultValue.Name), col.DefaultValue.Definition)
	}
	return sb.String()
}

// generatedAlwaysClauses is what follows GENERATED ALWAYS AS for each
// sys.columns.generated_always_type: a temporal table's period columns and
// a ledger table's transaction-id and sequence-number columns.
var generatedAlwaysClauses = map[int]string{
	1:  "ROW START",
	2:  "ROW END",
	7:  "TRANSACTION_ID START",
	8:  "TRANSACTION_ID END",
	9:  "SEQUENCE_NUMBER START",
	10: "SEQUENCE_NUMBER END",
}

// scriptUniqueConstraint renders a unique constraint backed by idx as the
// ALTER TABLE ... ADD CONSTRAINT it really is.
func scriptUniqueConstraint(idx *Index, tableName string, tableDS DataSpace, opts ScriptOptions, isFabricDW bool) string {
	if isFabricDW {
		return scriptFabricKeyConstraint(idx, tableName, opts)
	}
	var sb strings.Builder
	if opts.IncludeIfNotExists {
		sb.WriteString(constraintExistenceGuard(idx.Name, tableName))
	}
	clust := "NONCLUSTERED"
	if idx.IsClustered {
		clust = "CLUSTERED"
	}
	fmt.Fprintf(&sb, "ALTER TABLE %s\n    ADD CONSTRAINT %s UNIQUE %s (%s)%s%s;\nGO\n\n",
		tableName, QuoteName(idx.Name), clust, indexColumnList(idx.KeyColumns),
		indexWithClause(idx, " "), indexDataSpaceClause(idx.DataSpace, tableDS))
	return sb.String()
}

// constraintExistenceGuard renders the one-line IF that skips adding a
// constraint that already exists on tableName.
//
// Scoped by parent_object_id, not by name alone: constraint names are only
// unique per schema, so a bare name match would skip a genuinely missing
// constraint because something unrelated elsewhere shares its name — and a
// false positive here means silently omitting DDL, which is worse than
// re-running it and getting an error. Both unique constraints and foreign
// keys carry the table as their parent.
func constraintExistenceGuard(name, tableName string) string {
	return fmt.Sprintf("IF NOT EXISTS (SELECT 1 FROM sys.objects WHERE name = %s AND parent_object_id = OBJECT_ID(%s))\n",
		QuoteLiteral(name), QuoteLiteral(tableName))
}

// scriptForeignKey renders the ALTER TABLE ... ADD CONSTRAINT that creates fk.
//
// Trust, disabled state and NOT FOR REPLICATION are carried over exactly as
// scriptCheckConstraint carries them, for the same reason: adding an
// untrusted key WITH CHECK fails (Msg 547) on the very rows it was left
// untrusted for, and a key recreated enabled starts refusing writes the
// original let through.
func scriptForeignKey(fk *ForeignKey, tableName string, opts ScriptOptions, isFabricDW bool) string {
	var sb strings.Builder
	if opts.IncludeIfNotExists {
		sb.WriteString(constraintExistenceGuard(fk.Name, tableName))
	}
	cols := make([]string, len(fk.Columns))
	for i, c := range fk.Columns {
		cols[i] = QuoteName(c)
	}
	refCols := make([]string, len(fk.ReferencedColumns))
	for i, c := range fk.ReferencedColumns {
		refCols[i] = QuoteName(c)
	}
	if isFabricDW {
		fmt.Fprintf(&sb, "ALTER TABLE %s\n    ADD CONSTRAINT %s\n    FOREIGN KEY (%s)\n    REFERENCES %s (%s) NOT ENFORCED;\nGO\n\n",
			tableName, QuoteName(fk.Name), strings.Join(cols, ", "),
			qualifiedName(fk.ReferencedSchema, fk.ReferencedTable), strings.Join(refCols, ", "))
		return sb.String()
	}
	with := "WITH CHECK"
	if fk.IsDisabled || fk.IsNotTrusted {
		with = "WITH NOCHECK"
	}
	fmt.Fprintf(&sb,
		"ALTER TABLE %s %s\n    ADD CONSTRAINT %s\n    FOREIGN KEY (%s)\n    REFERENCES %s (%s)",
		tableName, with, QuoteName(fk.Name),
		strings.Join(cols, ", "),
		qualifiedName(fk.ReferencedSchema, fk.ReferencedTable),
		strings.Join(refCols, ", "),
	)
	if fk.DeleteAction != "" && fk.DeleteAction != "NO_ACTION" {
		fmt.Fprintf(&sb, "\n    ON DELETE %s", strings.ReplaceAll(fk.DeleteAction, "_", " "))
	}
	if fk.UpdateAction != "" && fk.UpdateAction != "NO_ACTION" {
		fmt.Fprintf(&sb, "\n    ON UPDATE %s", strings.ReplaceAll(fk.UpdateAction, "_", " "))
	}
	if fk.IsNotForReplication {
		sb.WriteString("\n    NOT FOR REPLICATION")
	}
	sb.WriteString(";\nGO\n")
	if fk.IsDisabled {
		fmt.Fprintf(&sb, "ALTER TABLE %s NOCHECK CONSTRAINT %s;\nGO\n", tableName, QuoteName(fk.Name))
	}
	sb.WriteString("\n")
	return sb.String()
}
