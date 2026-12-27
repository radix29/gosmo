package gosmo

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/radix29/gosmo/tsql"
)

// ============================================================
// Scripter — table data as INSERT statements
// ============================================================

// DataScriptOptions selects what WriteTableData scripts.
type DataScriptOptions struct {
	// Select, when set, picks the tables; nil is every user table.
	Select func(schema, name string) bool
	// Progress, when set, is called on the caller's goroutine as each table
	// starts, after each INSERT, and once at the end with Tables ==
	// TotalTables.
	Progress func(DataProgress)
}

// DataProgress is how far a data script has come.
type DataProgress struct {
	// Tables is how many tables are finished, of TotalTables.
	Tables, TotalTables int
	// Schema and Table name the table being read, "" at the end.
	Schema, Table string
	// Rows is how many rows are written, over all tables. TotalRows is the
	// catalog's count when the script began: an estimate, which a busy table
	// or one the login sees only part of does not reach or passes.
	Rows, TotalRows int64
}

// DataScript is what a data script wrote.
type DataScript struct {
	// Tables holds each selected table, in the order written.
	Tables []DataScriptTable
	// Warnings lists what the script does not carry or needs watching: the
	// tables left out, history rows, foreign key cycles, triggers. Each is
	// comment-safe, and also a comment ahead of the data.
	Warnings []string
}

// DataScriptTable is one table of a data script.
type DataScriptTable struct {
	Schema, Name string
	Rows         int64
	// Note is why the table's data is not scripted, "" when it is.
	Note string
}

// Rows is the number of rows written, over all tables.
func (r *DataScript) Rows() int64 {
	var n int64
	for _, t := range r.Tables {
		n += t.Rows
	}
	return n
}

// The bounds on one INSERT: 1,000 rows is the server's own limit on a table
// value constructor, and the others keep a batch of wide rows compilable.
const (
	dataBatchRows  = 1000
	dataBatchCells = 20_000
	dataBatchBytes = 1 << 20
)

// WriteTableData writes the rows of the selected tables to w as multi-row
// INSERT statements, streaming: no table is held in memory. Each INSERT is a
// batch, with SET IDENTITY_INSERT around a table with an identity column.
// Computed, rowversion and generated columns are left out.
//
// The tables must exist where the script runs. A table follows those its
// foreign keys reference; the keys of a cycle, and those already untrusted,
// are switched off with NOCHECK and back on at the end, a trusted one WITH
// CHECK. Triggers stay enabled, and a warning names each that an INSERT fires.
//
// Left out, each with a Note: external tables, FileTables, edge tables
// (they reference node ids the server assigns anew), dropped ledger tables,
// history tables, a table with an Always Encrypted column, and one with a
// masked column the login may not unmask. The history rows of a temporal or
// ledger table are left out with a warning.
//
// The tables are read one after another, each in its own statement, so rows
// changed meanwhile can leave the script inconsistent between tables. On an
// error the output is incomplete. The script does not switch database itself:
// see DatabaseContext.
func (sc *Scripter) WriteTableData(ctx context.Context, w io.Writer, o DataScriptOptions) (*DataScript, error) {
	p, err := sc.db.planData(ctx, o.Select, false)
	if err != nil {
		return nil, err
	}
	bw := bufio.NewWriterSize(w, 64<<10)
	p.writeWarnings(bw)
	return sc.finishData(ctx, bw, p, o.Progress)
}

// WriteDatabaseObjectsWithData writes ScriptDatabaseObjectList's script to w
// with the data of its tables: after every table, view and module, and ahead
// of the foreign keys, edge constraints, triggers, permissions and database
// triggers, so no key is violated and no trigger fires. data.Select picks among
// the tables the script creates. See WriteTableData for the data. The warnings
// of both come first, as comments.
func (sc *Scripter) WriteDatabaseObjectsWithData(ctx context.Context, w io.Writer, objects ObjectScriptOptions, data DataScriptOptions) (*DatabaseObjectScript, *DataScript, error) {
	objs, err := sc.ScriptDatabaseObjectList(ctx, objects)
	if err != nil {
		return nil, nil, err
	}
	created := map[string]bool{}
	for _, ob := range objs.Objects {
		if ob.Kind == ScriptedTable && ob.Note == "" {
			created[objectKey('o', ob.Schema, ob.Name)] = true
		}
	}
	p, err := sc.db.planData(ctx, func(schema, name string) bool {
		return created[objectKey('o', schema, name)] && (data.Select == nil || data.Select(schema, name))
	}, true)
	if err != nil {
		return nil, nil, err
	}
	// The first object that must wait for the rows.
	split := slices.IndexFunc(objs.Objects, func(ob ScriptedObject) bool {
		switch ob.Kind {
		case ScriptedForeignKey, ScriptedEdgeConstraint, ScriptedTrigger, ScriptedPermissions, ScriptedDatabaseTrigger:
			return true
		}
		return false
	})
	if split < 0 {
		split = len(objs.Objects)
	}

	bw := bufio.NewWriterSize(w, 64<<10)
	bw.WriteString((&DatabaseObjectScript{Warnings: objs.Warnings}).String())
	p.writeWarnings(bw)
	bw.WriteString((&DatabaseObjectScript{Objects: objs.Objects[:split]}).String())
	res, err := sc.finishData(ctx, bw, p, data.Progress)
	if err != nil {
		return nil, nil, err
	}
	bw.WriteString((&DatabaseObjectScript{Objects: objs.Objects[split:]}).String())
	if err := bw.Flush(); err != nil {
		return nil, nil, fmt.Errorf("gosmo: write data script: %w", err)
	}
	return objs, res, nil
}

// dataTable is one table of a data script, as planned.
type dataTable struct {
	id           int
	schema, name string
	rows         int64 // the catalog's count
	note         string
	cols         []dataColumn
	// off is the constraints switched off while the data loads.
	off []dataConstraint
}

func (t *dataTable) fullName() string { return qualifiedName(t.schema, t.name) }

// dataConstraint is a check constraint or foreign key switched off for the
// load. A trusted one comes back WITH CHECK, any other as it was.
type dataConstraint struct {
	name    string
	trusted bool
}

// dataPlan is everything decided before the first row is read, so the
// warnings can head the script.
type dataPlan struct {
	tables   []*dataTable
	warnings []string
}

func (p *dataPlan) warn(format string, args ...any) {
	p.warnings = append(p.warnings, warningf(format, args...))
}

func (p *dataPlan) writeWarnings(w io.Writer) {
	for _, s := range p.warnings {
		fmt.Fprintf(w, "-- %s\n", tsql.CommentSafe(s))
	}
}

// planData reads what the selected tables hold and orders them. withSchema is
// a script that creates the tables too: it adds foreign keys and triggers after
// the rows, so neither is considered but for the order.
func (d *Database) planData(ctx context.Context, sel func(schema, name string) bool, withSchema bool) (*dataPlan, error) {
	if d.server.IsFabricDW() {
		return nil, unsupportedf("gosmo: script data of %q: not supported on a Fabric warehouse", d.Name)
	}
	p := &dataPlan{}
	if err := d.readDataTables(ctx, p, sel); err != nil {
		return nil, err
	}
	if len(p.tables) == 0 {
		return p, nil
	}
	// The login a policy filters is the one that cannot see the policy.
	seesPolicies, err := d.HasPermission(ctx, "VIEW DEFINITION")
	if err != nil {
		return nil, err
	}
	if !seesPolicies {
		p.warn("without VIEW DEFINITION on the database this login cannot see a security policy that hides rows from it")
	}
	if err := d.readDataColumns(ctx, p); err != nil {
		return nil, err
	}
	if err := d.readUntrustedChecks(ctx, p); err != nil {
		return nil, err
	}
	fks, err := d.ForeignKeys(ctx)
	if err != nil {
		return nil, err
	}
	if err := p.order(fks, withSchema); err != nil {
		return nil, err
	}
	if !withSchema {
		if err := d.readInsertTriggers(ctx, p); err != nil {
			return nil, err
		}
	}
	for _, t := range p.tables {
		if t.note != "" {
			p.warn("data of table %s is not scripted: %s", t.fullName(), t.note)
		}
	}
	return p, nil
}

// dataTablesSelect lists the user tables, with the count of rows, what keeps
// a table's data out, and the history table that will be missing.
func (d *Database) dataTablesSelect() string {
	major := d.serverMajorVersion()
	ledger := colSince(major, SQLServer2022, "ISNULL(t.ledger_type, 0)", "CAST(0 AS tinyint)")
	return `
SELECT t.object_id, SCHEMA_NAME(t.schema_id), t.name,
       ISNULL((SELECT SUM(p.rows) FROM sys.partitions p WHERE p.object_id = t.object_id AND p.index_id IN (0, 1)), 0),
       t.is_external, t.is_filetable,
       ` + bitSince(major, SQLServer2017, "t.is_node") + `, ` + bitSince(major, SQLServer2017, "t.is_edge") + `,
       CAST(CASE WHEN t.temporal_type = 1 OR ` + ledger + ` = 1 THEN 1 ELSE 0 END AS bit),
       ` + bitSince(major, SQLServer2022, "t.is_dropped_ledger_table") + `,
       ISNULL(QUOTENAME(SCHEMA_NAME(h.schema_id)) + N'.' + QUOTENAME(h.name), N''),
       CAST(CASE WHEN EXISTS (SELECT 1 FROM sys.security_predicates sp
                              JOIN sys.security_policies pol ON pol.object_id = sp.object_id
                              WHERE sp.target_object_id = t.object_id AND sp.predicate_type = 0 AND pol.is_enabled = 1)
                 THEN 1 ELSE 0 END AS bit)
FROM   sys.tables t
LEFT JOIN sys.tables h ON h.object_id = t.history_table_id
WHERE  t.is_ms_shipped = 0
ORDER  BY SCHEMA_NAME(t.schema_id), t.name`
}

func (d *Database) readDataTables(ctx context.Context, p *dataPlan, sel func(schema, name string) bool) error {
	type row struct {
		dataTable
		external, fileTable, node, edge, isHistory, dropped, filtered bool
		history                                                       string
	}
	rows, err := d.query(ctx, d.dataTablesSelect())
	list, err := scanRows(rows, err, fmt.Sprintf("list tables in %q", d.Name), func(scan func(...any) error) (*row, error) {
		r := &row{}
		err := scan(&r.id, &r.schema, &r.name, &r.rows, &r.external, &r.fileTable, &r.node, &r.edge, &r.isHistory,
			&r.dropped, &r.history, &r.filtered)
		return r, err
	})
	if err != nil {
		return err
	}
	list = slices.DeleteFunc(list, func(r *row) bool { return sel != nil && !sel(r.schema, r.name) })
	covered := map[string]bool{} // history tables whose own table is here
	for _, r := range list {
		if r.history != "" {
			covered[r.history] = true
		}
	}
	for _, r := range list {
		t := &r.dataTable
		switch {
		case r.isHistory && covered[t.fullName()]:
			continue // its table's warning names it
		case r.isHistory:
			t.note = "a history table takes no INSERT while its table is versioned"
		case r.external:
			t.note = "it is an external table"
		case r.fileTable:
			t.note = "it is a FileTable"
		case r.edge:
			t.note = "it is an edge table, and its rows name node ids the server assigns anew"
		case r.dropped:
			t.note = "it is a dropped ledger table"
		default:
			if r.history != "" {
				p.warn("the history rows of table %s, in %s, are not scripted", t.fullName(), r.history)
			}
			if r.node {
				p.warn("the rows of node table %s get new $node_id values", t.fullName())
			}
			if r.filtered {
				p.warn("a security policy filters table %s: only the rows this login sees are scripted", t.fullName())
			}
		}
		p.tables = append(p.tables, t)
	}
	return nil
}

// dataColumnsSelect lists every user table's columns an INSERT can name, with
// the system type under an alias. The columns a masked one hides from the
// login are asked per column from 2022, whose UNMASK can be granted on one.
func (d *Database) dataColumnsSelect() string {
	major := d.serverMajorVersion()
	return `
SELECT c.object_id, c.name, ISNULL(bt.name, N''), c.system_type_id, ISNULL(ut.is_assembly_type, 0),
       ISNULL(SCHEMA_NAME(ut.schema_id), N''), ISNULL(ut.name, N''), c.is_identity,
       CAST(CASE WHEN c.encryption_type IS NULL THEN 0 ELSE 1 END AS bit),
       CAST(CASE WHEN c.is_masked = 1
                  AND ISNULL(HAS_PERMS_BY_NAME(DB_NAME(), 'DATABASE', 'UNMASK'), 0) = 0
                  AND ISNULL(HAS_PERMS_BY_NAME(QUOTENAME(SCHEMA_NAME(t.schema_id)) + N'.' + QUOTENAME(t.name),
                                               'OBJECT', 'UNMASK', QUOTENAME(c.name), 'COLUMN'), 0) = 0
                 THEN 1 ELSE 0 END AS bit),
       ` + colSince(major, SQLServer2025, "ISNULL(c.vector_base_type_desc, '')", "CAST('' AS nvarchar(60))") + `
FROM   sys.columns c
JOIN   sys.tables t ON t.object_id = c.object_id
LEFT JOIN sys.types ut ON ut.user_type_id = c.user_type_id
LEFT JOIN sys.types bt ON bt.user_type_id = CASE WHEN ut.is_user_defined = 0 AND ut.name <> N'sysname'
                                                 THEN c.user_type_id ELSE c.system_type_id END
WHERE  t.is_ms_shipped = 0 AND c.is_computed = 0 AND c.is_column_set = 0 AND c.generated_always_type = 0
  AND  c.system_type_id <> 189
  AND  ` + colSince(major, SQLServer2017, "ISNULL(c.graph_type, 0)", "CAST(0 AS int)") + ` = 0
  AND  ` + bitSince(major, SQLServer2022, "c.is_dropped_ledger_column") + ` = 0
ORDER  BY c.object_id, c.column_id`
}

// clrSystemType is sys.columns.system_type_id of every CLR type, the built-in
// ones (hierarchyid, geometry, geography) included.
const clrSystemType = 240

func (d *Database) readDataColumns(ctx context.Context, p *dataPlan) error {
	byID := p.byID()
	rows, err := d.query(ctx, d.dataColumnsSelect())
	return readRows(rows, err, fmt.Sprintf("list columns in %q", d.Name), func(scan func(...any) error) error {
		var id, system int
		var c dataColumn
		var clr, encrypted, masked bool
		var typeSchema, typeName, vectorBase string
		if err := scan(&id, &c.name, &c.base, &system, &clr, &typeSchema, &typeName, &c.identity,
			&encrypted, &masked, &vectorBase); err != nil {
			return err
		}
		t := byID[id]
		if t == nil || t.note != "" {
			return nil
		}
		c.base = strings.ToLower(c.base)
		c.float16 = strings.EqualFold(vectorBase, "float16")
		if (clr || system == clrSystemType) && typeName != "" {
			c.clrType = QuoteName(typeName)
			if typeSchema != "sys" {
				c.clrType = qualifiedName(typeSchema, typeName)
			}
		}
		switch {
		case encrypted:
			t.note = "column " + QuoteName(c.name) + " is Always Encrypted"
		case masked:
			t.note = "column " + QuoteName(c.name) + " is masked and the login lacks UNMASK"
		case c.exprs() == nil:
			t.note = "the type of column " + QuoteName(c.name) + " is not visible to the login or not supported"
		case c.base == "vector" && !c.float16:
			p.warn("column %s of table %s is a float32 vector: a component below 0.01 may lose its last digit",
				QuoteName(c.name), t.fullName())
		}
		t.cols = append(t.cols, c)
		return nil
	})
}

func (p *dataPlan) byID() map[int]*dataTable {
	m := make(map[int]*dataTable, len(p.tables))
	for _, t := range p.tables {
		m[t.id] = t
	}
	return m
}

// readUntrustedChecks finds the enabled check constraints existing rows may
// violate: an INSERT of such a row would fail where the original sits.
func (d *Database) readUntrustedChecks(ctx context.Context, p *dataPlan) error {
	byID := p.byID()
	rows, err := d.query(ctx, `
SELECT parent_object_id, name
FROM   sys.check_constraints
WHERE  is_disabled = 0 AND is_not_trusted = 1
ORDER  BY parent_object_id, name`)
	return readRows(rows, err, fmt.Sprintf("list untrusted check constraints in %q", d.Name), func(scan func(...any) error) error {
		var id int
		var name string
		if err := scan(&id, &name); err != nil {
			return err
		}
		if t := byID[id]; t != nil && t.note == "" {
			t.off = append(t.off, dataConstraint{name: name})
		}
		return nil
	})
}

// readInsertTriggers warns of each enabled trigger the script's INSERTs fire.
func (d *Database) readInsertTriggers(ctx context.Context, p *dataPlan) error {
	byID := p.byID()
	rows, err := d.query(ctx, `
SELECT tr.parent_id, tr.name
FROM   sys.triggers tr
WHERE  tr.parent_class = 1 AND tr.is_disabled = 0
  AND  EXISTS (SELECT 1 FROM sys.trigger_events te WHERE te.object_id = tr.object_id AND te.type = 1)
ORDER  BY tr.parent_id, tr.name`)
	return readRows(rows, err, fmt.Sprintf("list triggers in %q", d.Name), func(scan func(...any) error) error {
		var id int
		var name string
		if err := scan(&id, &name); err != nil {
			return err
		}
		if t := byID[id]; t != nil && t.note == "" {
			p.warn("trigger %s fires on each INSERT into %s; DISABLE TRIGGER first if it should not",
				QuoteName(name), t.fullName())
		}
		return nil
	})
}

// order sorts the tables so each follows those its enabled foreign keys
// reference, and decides which keys must be off for the load.
func (p *dataPlan) order(fks []*ForeignKey, withSchema bool) error {
	byKey := map[string]*dataTable{}
	var nodes []orderNode
	for _, t := range p.tables {
		k := objectKey('o', t.schema, t.name)
		byKey[k] = t
		nodes = append(nodes, orderNode{key: k, schema: t.schema, name: t.name})
	}
	type link struct {
		fk       *ForeignKey
		from, to string
	}
	var links []link
	var edges []orderEdge
	for _, fk := range fks {
		from := objectKey('o', fk.Schema, fk.TableName)
		if t := byKey[from]; fk.IsDisabled || t == nil || t.note != "" {
			continue
		}
		l := link{fk, from, objectKey('o', fk.ReferencedSchema, fk.ReferencedTable)}
		links = append(links, l)
		edges = append(edges, orderEdge{from: l.from, to: l.to})
	}
	sorted, _, err := orderObjects(nodes, edges)
	if err != nil {
		return err
	}
	at := make(map[string]int, len(sorted))
	p.tables = p.tables[:0]
	for i, n := range sorted {
		at[n.key] = i
		p.tables = append(p.tables, byKey[n.key])
	}
	if withSchema {
		return nil
	}
	for _, l := range links {
		t := byKey[l.from]
		target, ok := byKey[l.to]
		switch {
		case !ok || target.note != "":
			p.warn("foreign key %s of %s references %s, whose data is not scripted: its rows must already be there",
				QuoteName(l.fk.Name), t.fullName(), qualifiedName(l.fk.ReferencedSchema, l.fk.ReferencedTable))
			if !l.fk.IsNotTrusted {
				continue
			}
		case at[l.to] >= at[l.from]:
			p.warn("foreign key %s of %s is part of a cycle: it is off while the data loads and checked at the end",
				QuoteName(l.fk.Name), t.fullName())
		case !l.fk.IsNotTrusted:
			continue
		}
		t.off = append(t.off, dataConstraint{name: l.fk.Name, trusted: !l.fk.IsNotTrusted})
	}
	return nil
}

// dataSetOptions are the session options an INSERT needs where a table has an
// indexed view, a filtered index or a computed column's index (Msg 1934):
// sqlcmd starts with QUOTED_IDENTIFIER off.
const dataSetOptions = `SET ANSI_NULLS, ANSI_PADDING, ANSI_WARNINGS, ARITHABORT, CONCAT_NULL_YIELDS_NULL, QUOTED_IDENTIFIER ON;
SET NUMERIC_ROUNDABORT OFF;
SET NOCOUNT ON;
GO
`

// finishData writes p's data and flushes w.
func (sc *Scripter) finishData(ctx context.Context, w *bufio.Writer, p *dataPlan, progress func(DataProgress)) (*DataScript, error) {
	if progress == nil {
		progress = func(DataProgress) {}
	}
	res := &DataScript{Warnings: p.warnings}
	state := DataProgress{TotalTables: len(p.tables)}
	scripted := 0
	for _, t := range p.tables {
		if t.note == "" {
			state.TotalRows += t.rows
			scripted++
		}
	}
	if scripted > 0 {
		w.WriteString("\n" + dataSetOptions)
	}
	setConstraints(w, p.tables, false)
	for _, t := range p.tables {
		out := DataScriptTable{Schema: t.schema, Name: t.name, Note: t.note}
		if t.note == "" {
			state.Schema, state.Table = t.schema, t.name
			progress(state)
			before := state.Rows
			if err := sc.db.writeRows(ctx, w, t, func(n int) {
				state.Rows += int64(n)
				progress(state)
			}); err != nil {
				return nil, fmt.Errorf("gosmo: script data of %s: %w", t.fullName(), err)
			}
			out.Rows = state.Rows - before
		}
		res.Tables = append(res.Tables, out)
		state.Tables++
	}
	setConstraints(w, p.tables, true)
	if scripted > 0 {
		w.WriteString("SET NOCOUNT OFF;\nGO\n")
	}
	state.Schema, state.Table = "", ""
	progress(state)
	if err := w.Flush(); err != nil {
		return nil, fmt.Errorf("gosmo: write data script: %w", err)
	}
	return res, nil
}

// setConstraints switches every planned constraint off, or back on.
func setConstraints(w *bufio.Writer, tables []*dataTable, on bool) {
	wrote := false
	for _, t := range tables {
		for _, c := range t.off {
			switch {
			case !on:
				fmt.Fprintf(w, "ALTER TABLE %s NOCHECK CONSTRAINT %s;\n", t.fullName(), QuoteName(c.name))
			case c.trusted:
				fmt.Fprintf(w, "ALTER TABLE %s WITH CHECK CHECK CONSTRAINT %s;\n", t.fullName(), QuoteName(c.name))
			default:
				fmt.Fprintf(w, "ALTER TABLE %s WITH NOCHECK CHECK CONSTRAINT %s;\n", t.fullName(), QuoteName(c.name))
			}
			wrote = true
		}
	}
	if wrote {
		w.WriteString("GO\n")
	}
}

// writeRows streams one table's rows to w, calling wrote with the size of each
// INSERT.
func (d *Database) writeRows(ctx context.Context, w *bufio.Writer, t *dataTable, wrote func(rows int)) error {
	var names, exprs []string
	identity := false
	widths := make([]int, len(t.cols)) // how many expressions each column takes
	for i, c := range t.cols {
		e := c.exprs()
		names = append(names, QuoteName(c.name))
		exprs = append(exprs, e...)
		widths[i] = len(e)
		identity = identity || c.identity
	}
	insert := "INSERT INTO " + t.fullName() + " (" + strings.Join(names, ", ") + ") VALUES\n"
	defaults := len(t.cols) == 0 // nothing but computed or rowversion columns
	if defaults {
		exprs = []string{"1"}
	}
	// t.fullName is the catalog's own; a plain SELECT names no order.
	rows, err := d.query(ctx, "SELECT "+strings.Join(exprs, ", ")+" FROM "+t.fullName())
	if err != nil {
		return err
	}
	defer rows.Close()

	vals := make([]any, len(exprs))
	dest := make([]any, len(exprs))
	for i := range vals {
		dest[i] = &vals[i]
	}
	inBatch, size, started := 0, 0, false
	endBatch := func() error {
		if inBatch == 0 {
			return nil
		}
		if !defaults {
			w.WriteString(";\n")
		}
		w.WriteString("GO\n")
		// A bufio.Writer keeps its first error; this is where a full disk or
		// a size cap stops the read.
		if _, err := w.Write(nil); err != nil {
			return err
		}
		wrote(inBatch)
		inBatch, size = 0, 0
		return nil
	}
	var line strings.Builder
	err = eachRow(rows, func(scan func(...any) error) error {
		if err := scan(dest...); err != nil {
			return err
		}
		if !started {
			started = true
			w.WriteString("\n")
			if identity {
				fmt.Fprintf(w, "SET IDENTITY_INSERT %s ON;\nGO\n", t.fullName())
			}
		}
		line.Reset()
		if defaults {
			line.WriteString("INSERT INTO ")
			line.WriteString(t.fullName())
			line.WriteString(" DEFAULT VALUES;\n")
		} else {
			line.WriteByte('(')
			at := 0
			for i, c := range t.cols {
				n := widths[i]
				lit, err := c.literal(vals[at : at+n])
				if err != nil {
					return fmt.Errorf("column %s: %w", QuoteName(c.name), err)
				}
				at += n
				if i > 0 {
					line.WriteString(", ")
				}
				line.WriteString(lit)
			}
			line.WriteByte(')')
		}
		if inBatch > 0 && size+line.Len() > dataBatchBytes {
			if err := endBatch(); err != nil {
				return err
			}
		}
		switch {
		case defaults:
		case inBatch == 0:
			w.WriteString(insert)
		default:
			w.WriteString(",\n")
		}
		w.WriteString(line.String())
		size += line.Len()
		inBatch++
		if inBatch == dataBatchRows || inBatch*max(len(t.cols), 1) >= dataBatchCells {
			return endBatch()
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := endBatch(); err != nil {
		return err
	}
	if started && identity {
		fmt.Fprintf(w, "SET IDENTITY_INSERT %s OFF;\nGO\n", t.fullName())
	}
	return nil
}
