package gosmo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"

	mssql "github.com/microsoft/go-mssqldb"
)

// ============================================================
// Bulk copy (fast data import, mirrors bcp / SSMS "Import Data")
// ============================================================

// BulkOptions tunes a bulk-copy load, mirroring the WITH options of T-SQL's
// INSERT BULK. The zero value performs a plain load with server defaults.
type BulkOptions struct {
	// CheckConstraints enforces CHECK and FOREIGN KEY constraints on the
	// incoming rows. Off by default (as with bcp), which is faster but can
	// admit rows a normal INSERT would reject.
	CheckConstraints bool

	// FireTriggers fires AFTER INSERT triggers on the destination table.
	// Off by default, so triggers do not run during the load.
	FireTriggers bool

	// KeepNulls keeps NULLs supplied by the source instead of substituting
	// the destination column's DEFAULT.
	KeepNulls bool

	// TableLock takes a bulk-update (BU) lock on the table for the duration
	// of the load rather than acquiring row/page locks — faster for a
	// dedicated import.
	TableLock bool

	// RowsPerBatch hints the number of rows per batch sent to the server.
	// Zero lets the server decide.
	RowsPerBatch int

	// KilobytesPerBatch hints the batch size in kilobytes. Zero lets the
	// server decide.
	KilobytesPerBatch int

	// Order names the columns the source rows are already sorted by (each
	// entry a column optionally followed by " ASC"/" DESC"). When it matches
	// the destination's clustered index the server can skip an internal sort.
	Order []string
}

func (o BulkOptions) driverOptions() mssql.BulkOptions {
	return mssql.BulkOptions{
		CheckConstraints:  o.CheckConstraints,
		FireTriggers:      o.FireTriggers,
		KeepNulls:         o.KeepNulls,
		Tablock:           o.TableLock,
		RowsPerBatch:      o.RowsPerBatch,
		KilobytesPerBatch: o.KilobytesPerBatch,
		Order:             o.Order,
	}
}

// BulkCopy describes the destination of a bulk-insert load.
type BulkCopy struct {
	// Schema is the destination schema; required (see ErrSchemaRequired).
	Schema string

	// Table is the destination table name (unquoted).
	Table string

	// Columns are the destination columns, in the order each row supplies
	// its values. Required. The pseudocolumns of a graph table are given as in
	// T-SQL, such as $node_id; their values are the JSON text it shows.
	Columns []string

	// Options tunes the load; the zero value is fine.
	Options BulkOptions
}

// SliceRows adapts an in-memory slice of rows to the sequence BulkInsert
// consumes, for callers that already hold every row in memory.
func SliceRows(rows [][]any) iter.Seq2[[]any, error] {
	return func(yield func([]any, error) bool) {
		for _, r := range rows {
			if !yield(r, nil) {
				return
			}
		}
	}
}

// BulkInsert streams rows into a table using SQL Server's TDS bulk-copy
// protocol — the same fast path bcp and SSMS "Import Data" use, far faster
// than row-by-row INSERTs. It returns the number of rows copied.
//
// rows yields one []any per row, its values ordered to match bc.Columns; a
// nil element becomes SQL NULL. Yielding a non-nil error aborts the load and
// that error is returned (wrapped), so a streaming source such as a CSV
// reader can surface a read failure. Use SliceRows for an in-memory slice.
//
// Each value is checked and converted for its column before it is sent
// (BulkColumn.Converter): an int out of its column's range, a string too long
// or with a character the code page lacks, a datetime before 1753 and the
// rest that go-mssqldb would load wrong are refused, wrapping a
// *BulkValueError that names the row (1-based) and column, rather than
// wrapped, truncated or stored as '?'. A varchar's text is encoded to the
// database's code page, which is what the server reads it in. The columns
// are read from the catalog first, in the same session; a column it does not
// list (the table cannot be seen, or has no such column) is left unchecked,
// for the server to refuse. A refused value aborts the load like any other
// error: a load with no RowsPerBatch is one batch, so nothing is copied.
// A smalldatetime is stored as its time.Time's wall clock on the driver's
// default (UTC) session timezone; a go-mssqldb "timezone" DSN parameter
// moves its day by the difference.
//
// The count is the server's, reported when the load is flushed. On an error
// it is 0: rows handed to the driver before a refused value, a source error,
// a failed flush or cancelling ctx were never committed, so a caller resuming
// the import starts again from its first row.
//
// Under WithScript it refuses with an ErrUnsupported error before touching
// the server: the rows travel as a TDS bulk-load stream, not T-SQL, so there
// is no statement to collect, and loading them anyway would make a scripted
// call write. A statement observer (WithStatementObserver) is told of a
// completed load as an "INSERT BULK … -- n rows" entry — a record of what
// happened, not a runnable statement.
//
// Each call reads the columns again; a source in many parts goes through
// PrepareBulkInsert, which reads them once.
func (d *Database) BulkInsert(ctx context.Context, bc BulkCopy, rows iter.Seq2[[]any, error]) (int64, error) {
	target, err := d.bulkTarget(ctx, bc)
	if err != nil {
		return 0, err
	}
	return d.bulkInsert(ctx, bc, target, nil, rows)
}

// BulkLoader is a bulk load of one table, prepared by PrepareBulkInsert: each
// Load is a load of its own. It can be used concurrently.
type BulkLoader struct {
	db     *Database
	bc     BulkCopy
	target string
	cols   []BulkColumn // of bc.Columns, in that order
}

// PrepareBulkInsert reads bc's columns from the catalog, once for any number of
// loads into the table. BulkInsert says what a load does; it refuses here what
// BulkInsert refuses before it touches the server. The table's columns must stay
// as they are while the loader is used.
func (d *Database) PrepareBulkInsert(ctx context.Context, bc BulkCopy) (*BulkLoader, error) {
	target, err := d.bulkTarget(ctx, bc)
	if err != nil {
		return nil, err
	}
	bc.Columns, bc.Options.Order = slices.Clone(bc.Columns), slices.Clone(bc.Options.Order)
	l := &BulkLoader{db: d, bc: bc, target: target}
	err = d.withSessionIn(ctx, func(ctx context.Context, conn *sql.Conn) error {
		var err error
		l.cols, err = l.bc.readColumns(ctx, conn, target)
		return err
	})
	if err != nil {
		return nil, prefixEntry(err, "bulk insert into "+target)
	}
	return l, nil
}

// Database returns the database the loader writes to.
func (l *BulkLoader) Database() *Database { return l.db }

// Columns is the destination columns as the catalog has them, in the order of
// BulkCopy.Columns. One it does not list has a Name only. A graph pseudocolumn
// has the name of the column behind it.
func (l *BulkLoader) Columns() []BulkColumn { return slices.Clone(l.cols) }

// Load is BulkInsert into the prepared table, on a session of its own: loads
// that run at the same time are independent, each a transaction.
func (l *BulkLoader) Load(ctx context.Context, rows iter.Seq2[[]any, error]) (int64, error) {
	if _, err := l.db.bulkTarget(ctx, l.bc); err != nil {
		return 0, err
	}
	return l.db.bulkInsert(ctx, l.bc, l.target, l.cols, rows)
}

// BulkInsertOn is BulkInsert on a session the caller holds, such as InSession's:
// part of the transaction open on it, if any, and able to fill a temporary table
// of it. That one is a Table beginning with # and needs no Schema; for its varchar
// columns the code page of tempdb takes the place of the database's. Any other is
// looked up in the database the session is in.
//
// After an error the session is discarded (DiscardConn), as it may be in the
// middle of the load: what was open on it is rolled back, and the next statement
// on conn fails. So the transaction is one begun with a statement: conn cannot be
// discarded while a sql.Tx of conn.BeginTx is open, and the call would not return.
// A statement observer is not told of the load, which the caller
// may still roll back. Under WithScript it refuses as BulkInsert does.
func BulkInsertOn(ctx context.Context, conn *sql.Conn, bc BulkCopy, rows iter.Seq2[[]any, error]) (int64, error) {
	target, err := bc.checked(ctx)
	if err != nil {
		return 0, err
	}
	cols, err := bc.readColumns(ctx, conn, target)
	if err != nil {
		DiscardConn(conn)
		return 0, withAllMessages(err)
	}
	n, err := bc.load(ctx, conn, target, cols, rows)
	if err != nil {
		DiscardConn(conn)
	}
	return n, withAllMessages(err)
}

// isTemporary reports whether the table is one of the session's, in tempdb.
func (bc *BulkCopy) isTemporary() bool { return strings.HasPrefix(bc.Table, "#") }

// bulkTarget is bc's quoted table, or why ctx and bc admit no load on a session
// that ends with it.
func (d *Database) bulkTarget(ctx context.Context, bc BulkCopy) (string, error) {
	target, err := bc.checked(ctx)
	if err != nil {
		return "", err
	}
	if bc.Schema == "" { // a temporary table, which a new session does not have
		return "", requireSchema("bulk insert into", bc.Schema, bc.Table)
	}
	return target, refuseInTx(ctx, d.server, "bulk insert into "+target)
}

// checked is bc's quoted table, or why ctx and bc admit no load.
func (bc *BulkCopy) checked(ctx context.Context) (string, error) {
	if bc.Table == "" {
		return "", invalidf("gosmo: bulk insert: no destination table")
	}
	if len(bc.Columns) == 0 {
		return "", invalidf("gosmo: bulk insert into %q: no columns specified", bc.Table)
	}
	var target string
	if bc.Schema == "" && bc.isTemporary() {
		target = QuoteName(bc.Table)
	} else if err := requireSchema("bulk insert into", bc.Schema, bc.Table); err != nil {
		return "", err
	} else {
		target = qualifiedName(bc.Schema, bc.Table)
	}
	if Scripting(ctx) {
		return "", unsupportedf("gosmo: bulk insert into %s: a bulk copy cannot be scripted — its rows are a TDS stream, not T-SQL", target)
	}
	return target, nil
}

// bulkInsert loads rows on a session of its own; nil cols are read there first.
func (d *Database) bulkInsert(ctx context.Context, bc BulkCopy, target string, cols []BulkColumn, rows iter.Seq2[[]any, error]) (int64, error) {
	// INSERT BULK names the table in the session's database, so the session
	// is switched to d for the load and back after (withSessionIn).
	var n int64
	err := d.withSessionIn(ctx, func(ctx context.Context, conn *sql.Conn) error {
		var err error
		if cols == nil {
			if cols, err = bc.readColumns(ctx, conn, target); err != nil {
				return err
			}
		}
		n, err = bc.load(ctx, conn, target, cols, rows)
		return err
	})
	if err != nil {
		// load prefixes its own errors; withSessionIn's failure to enter d
		// is left to its caller.
		return n, prefixEntry(err, "bulk insert into "+target)
	}
	observe(ctx, d.server, ScriptEntry{
		Server:   scriptServerName(ctx, d.server),
		Database: d.Name,
		SQL:      fmt.Sprintf("INSERT BULK %s (%s) -- %d rows", target, quoteNames(bc.Columns), n),
	})
	return n, nil
}

// load is BulkInsert's copy on conn, a session switched to the target's
// database. It returns the rows copied, the server's count once flushed,
// and 0 with any error.
func (bc *BulkCopy) load(ctx context.Context, conn *sql.Conn, target string, cols []BulkColumn, rows iter.Seq2[[]any, error]) (int64, error) {
	// Converters keep state, so each load has its own.
	names, convs := make([]string, len(cols)), make([]func(any) (any, error), len(cols))
	for i, c := range cols {
		names[i] = c.Name
		if c.Type == "" { // passes values on as they are
			continue
		}
		conv, err := c.Converter()
		if err != nil {
			return 0, err
		}
		convs[i] = conv
	}
	// mssql.CopyIn encodes the target and options into an "INSERTBULK ..."
	// statement that the driver turns into a streaming bulk-copy session; the
	// statement must live on this one pinned connection for the load to work.
	stmt, err := conn.PrepareContext(ctx, mssql.CopyIn(target, bc.Options.driverOptions(), names...))
	if err != nil {
		return 0, fmt.Errorf("gosmo: prepare bulk insert into %s: %w", target, err)
	}
	defer stmt.Close()

	// Abandoning the load without that final flush leaves the connection
	// mid-bulk-copy: the server is still waiting for rows, so the next
	// statement run on it fails with "Bulk load data was expected but not
	// sent". Returning it to the pool hands that failure to an unrelated
	// caller, so it is discarded instead (DiscardConn).
	discard := func() { DiscardConn(conn) }

	// n numbers the source rows handed to the driver, for messages only: the
	// driver buffers them until the flush, and a load abandoned before it
	// commits none of them, so every error before a successful flush returns
	// 0 rows copied.
	var n int64
	for row, rerr := range rows {
		if rerr != nil {
			discard()
			return 0, fmt.Errorf("gosmo: bulk insert into %s: reading row %d: %w", target, n+1, rerr)
		}
		if len(row) != len(bc.Columns) {
			discard()
			return 0, invalidf("gosmo: bulk insert into %s: row %d has %d values, want %d",
				target, n+1, len(row), len(bc.Columns))
		}
		vals := make([]any, len(row))
		for i, v := range row {
			if v == nil || convs[i] == nil {
				vals[i] = v
				continue
			}
			cv, err := convs[i](v)
			if err != nil {
				discard()
				if ve, ok := errors.AsType[*BulkValueError](err); ok {
					ve.Row = n + 1
				}
				return 0, fmt.Errorf("gosmo: bulk insert into %s: %w", target, err)
			}
			vals[i] = cv
		}
		if _, err := stmt.ExecContext(ctx, vals...); err != nil {
			discard()
			return 0, fmt.Errorf("gosmo: bulk insert into %s: row %d: %w", target, n+1, err)
		}
		n++
	}

	// A final Exec with no arguments flushes the buffered rows and reports the
	// authoritative server-side row count. A failed flush confirms none: the
	// server rolls the one-batch load back.
	res, err := stmt.ExecContext(ctx)
	if err != nil {
		discard()
		return 0, fmt.Errorf("gosmo: bulk insert into %s: flush: %w", target, err)
	}
	if copied, err := res.RowsAffected(); err == nil {
		n = copied
	}
	return n, nil
}

// bulkColumnsQuery reads the target's columns as BulkColumn takes them, in
// the session's database (the load's). TYPE_NAME of system_type_id is an
// alias type's base type; the CLR types share system_type_id 240, which
// names no type, so they read as "" and go unchecked. COLLATIONPROPERTY is
// NULL, read as 0, for a column with no collation.
const bulkColumnsQuery = `SELECT c.name, ISNULL(TYPE_NAME(NULLIF(c.system_type_id, 240)), ''),
       CASE WHEN c.max_length = -1 THEN -1
            WHEN c.system_type_id IN (231, 239) THEN c.max_length / 2
            ELSE c.max_length END,
       c.precision, c.scale,
       ISNULL(CAST(COLLATIONPROPERTY(c.collation_name, 'CodePage') AS int), 0),
       ISNULL(CAST(COLLATIONPROPERTY(CAST(DATABASEPROPERTYEX(DB_NAME(), 'Collation') AS nvarchar(128)), 'CodePage') AS int), 0)
FROM sys.columns c
WHERE c.object_id = OBJECT_ID(@p1)`

// readColumns is each of bc.Columns as the catalog has it, read on conn; with a
// Name only for one the catalog does not list. A name matches exactly, as
// go-mssqldb matches it: a load naming a column in another case fails in the
// driver (live on 17 and 13), so there is nothing for a looser match to check.
func (bc *BulkCopy) readColumns(ctx context.Context, conn *sql.Conn, target string) ([]BulkColumn, error) {
	wrap := func(err error) error {
		return fmt.Errorf("gosmo: bulk insert into %s: read its columns: %w", target, err)
	}
	q, name := bulkColumnsQuery, target
	if bc.isTemporary() {
		// The server reads its char bytes in the code page of tempdb, whatever the
		// database of the session (live on 13, 14 and 17).
		q = strings.NewReplacer("FROM sys.columns", "FROM tempdb.sys.columns", "DB_NAME()", "N'tempdb'").Replace(q)
		name = "tempdb.." + QuoteName(bc.Table)
	}
	rows, err := conn.QueryContext(ctx, q, name)
	if err != nil {
		return nil, wrap(err)
	}
	defer rows.Close()
	var all []BulkColumn
	for rows.Next() {
		var c BulkColumn
		if err := rows.Scan(&c.Name, &c.Type, &c.Length, &c.Precision, &c.Scale,
			&c.CodePage, &c.DatabaseCodePage); err != nil {
			return nil, wrap(err)
		}
		all = append(all, c)
	}
	if err := rows.Err(); err != nil {
		return nil, wrap(err)
	}
	cols := make([]BulkColumn, len(bc.Columns))
	for i, name := range bc.Columns {
		j := slices.IndexFunc(all, func(c BulkColumn) bool { return c.Name == name })
		if j < 0 {
			j = slices.IndexFunc(all, func(c BulkColumn) bool { return isGraphColumn(c.Name, name) })
		}
		if j < 0 {
			cols[i].Name = name
			continue
		}
		cols[i] = all[j]
	}
	return cols, nil
}

// isGraphColumn reports whether column is the one behind the pseudocolumn of a
// node or edge table: $node_id is $node_id_ and 32 hex digits in the catalog,
// different in each table, and INSERT BULK takes only that name.
func isGraphColumn(column, pseudo string) bool {
	switch pseudo {
	case "$node_id", "$edge_id", "$from_id", "$to_id":
	default:
		return false
	}
	id, ok := strings.CutPrefix(column, pseudo+"_")
	if !ok || len(id) != 32 {
		return false
	}
	for i := range len(id) {
		if !isHexDigit(id[i]) {
			return false
		}
	}
	return true
}
