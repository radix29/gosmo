package gosmo

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// rowSource is what a list read iterates. Server.query and Database.query return
// *dbRows, retaining the read context and releasing any pinned connection.
type rowSource interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
	Close() error
}

// scanRows drains a list read into a slice. rows and err are the query's two
// results, passed straight through; scan reads one row, given the Scan to
// call. rows is closed, and a failure of the query, of any scan or of
// rows.Err is wrapped "gosmo: <what>: %w" — the same message for all three,
// which is the rule CLAUDE.md § Conventions states and this makes true by
// construction. An empty what returns the error bare, for the shared readers
// whose callers name the operation. An empty result is a nil slice.
//
// scan runs inside the rows.Next() loop, so it must not query: the
// connection the read pinned is still held.
func scanRows[T any, R rowSource](rows R, err error, what string, scan func(scan func(...any) error) (T, error)) ([]T, error) {
	var out []T
	if err := readRows(rows, err, what, appendRow(&out, scan)); err != nil {
		return nil, err
	}
	return out, nil
}

// readRows is scanRows for a read whose rows do not map one to one onto a
// slice: row is called once per row and keeps what it needs. Closing, error
// wrapping and the no-query rule are scanRows'.
func readRows[R rowSource](rows R, err error, what string, row func(scan func(...any) error) error) error {
	if err == nil {
		defer rows.Close()
		err = eachRow(rows, row)
	}
	if err != nil && what != "" {
		return fmt.Errorf("gosmo: %s: %w", what, err)
	}
	return err
}

// eachRow drains the current result set, calling row once per row. It leaves
// rows open for a next result set and returns bare errors: its callers wrap.
func eachRow(rows rowSource, row func(scan func(...any) error) error) error {
	scan := rows.Scan
	for rows.Next() {
		if err := row(scan); err != nil {
			return err
		}
	}
	return rows.Err()
}

// collectRows is eachRow into a slice, one value per row.
func collectRows[T any](rows rowSource, scan func(scan func(...any) error) (T, error)) ([]T, error) {
	var out []T
	if err := eachRow(rows, appendRow(&out, scan)); err != nil {
		return nil, err
	}
	return out, nil
}

// appendRow is the row function that appends what scan builds to out.
func appendRow[T any](out *[]T, scan func(scan func(...any) error) (T, error)) func(func(...any) error) error {
	return func(row func(...any) error) error {
		v, err := scan(row)
		if err == nil {
			*out = append(*out, v)
		}
		return err
	}
}

// foundRow is the tail of a single-row read by name: sql.ErrNoRows becomes
// notFound (built with notFoundf, so errors.Is ErrNotFound), any other error
// is wrapped "gosmo: <what>: %w", and otherwise v is the result.
func foundRow[T any](v T, err error, notFound error, what string) (T, error) {
	if err != nil {
		var zero T
		return zero, rowErr(err, notFound, what)
	}
	return v, nil
}

// rowErr is foundRow's error half, for a read that goes on to fill in more
// after the row: sql.ErrNoRows becomes notFound, anything else is wrapped
// "gosmo: <what>: %w", and nil stays nil. A caller passes it a non-nil err
// (`if err != nil { return nil, rowErr(...) }`), so the not-found error is
// built only on the path that needs it.
func rowErr(err error, notFound error, what string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return notFound
	}
	if err != nil {
		return fmt.Errorf("gosmo: %s: %w", what, err)
	}
	return nil
}

// rowQuerier is what a single-row read runs on: *Server or *Database, whose
// queryRow each retry, bind and transaction rule already lives in.
type rowQuerier interface {
	queryRow(ctx context.Context, scan func(*sql.Row) error, q string, args ...any) error
	queryRowScan(ctx context.Context, q string, args []any, dest ...any) error
}

// readByName is a whole single-row read by name: q runs on o, the family's
// scanX(o, scan) builds the result, and foundRow's tail applies — no row is
// notFound, any other error is wrapped "gosmo: <what>: %w".
func readByName[O rowQuerier, T any](ctx context.Context, o O, scan func(O, func(...any) error) (T, error), q string, args []any, notFound error, what string) (T, error) {
	var v T
	err := o.queryRow(ctx, func(row *sql.Row) error {
		var err error
		v, err = scan(o, row.Scan)
		return err
	}, q, args...)
	return foundRow(v, err, notFound, what)
}

// readAll is readByName's list counterpart: q runs on o and the family's
// scanX(o, scan) builds each row, as scanRows wraps it.
func readAll[O catalogQuerier, T any](ctx context.Context, o O, scan func(O, func(...any) error) (T, error), q string, args []any, what string) ([]T, error) {
	rows, err := o.query(ctx, q, args...)
	return scanRows(rows, err, what, func(row func(...any) error) (T, error) { return scan(o, row) })
}

// createdObject is the tail of every Create*: it returns what was created.
// Under Scripting(ctx) the statement was only collected, so there is nothing
// to read and handle — the family's name-only Ref form — is the answer.
// Otherwise read fetches the object back from the catalog.
//
// A read-back that finds nothing returns handle too, not the not-found error.
// The create succeeded; what failed is visibility — SQL Server hides a
// catalog row from a principal with no permission on it, and the one that
// created an object is not always one that can see it afterwards. Reporting
// that as an error would tell the caller a create that happened had failed.
// The same holds for a read-back refused with ErrHandleNotLoaded: CreateIndex
// on a TableRef is a valid write, and only its read-back needs an ObjectID.
// Any other read error is returned as is.
func createdObject[T any](ctx context.Context, handle T, read func() (T, error)) (T, error) {
	if Scripting(ctx) {
		return handle, nil
	}
	v, err := read()
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrHandleNotLoaded) {
		return handle, nil
	}
	return v, err
}

// createdByName is createdObject for the common case of an object read back
// by its one name: handle is the family's Ref(name), byName its ByName. An
// object keyed by more than a name (schema, class, id) passes its own read
// closure to createdObject instead.
func createdByName[T any](ctx context.Context, handle T, byName func(context.Context, string) (T, error), name string) (T, error) {
	return createdObject(ctx, handle, func() (T, error) { return byName(ctx, name) })
}

// createOwned is the shared body of the CREATE … AUTHORIZATION creates —
// CreateSchema, CreateRole, CreateServerRole: refuse an empty name, run
// "<stmt> [name] [AUTHORIZATION [owner]]" through exec, and hand back the
// object through createdObject. what names it in the error texts ("schema",
// "database role", "server role"), which stay those of the three methods.
func createOwned[T any](ctx context.Context, exec func(context.Context, string, ...any) (sql.Result, error),
	what, stmt, name, owner string, ref T, byName func(context.Context, string) (T, error)) (T, error) {
	var zero T
	if name == "" {
		return zero, invalidf("gosmo: create %s: name is required", what)
	}
	q := stmt + " " + QuoteName(name)
	if owner != "" {
		q += " AUTHORIZATION " + QuoteName(owner)
	}
	if _, err := exec(ctx, q); err != nil {
		return zero, fmt.Errorf("gosmo: create %s %q: %w", what, name, err)
	}
	return createdByName(ctx, ref, byName, name)
}

// matchName picks the item whose key is name. A name read from the catalog
// matches exactly, so an exact match always wins; failing that, a single
// case-insensitive match is taken, so a caller typing ix_a still finds IX_A
// on the default case-insensitive collation. Two or more case-insensitive
// matches and no exact one is ErrAmbiguous — in a _CS_ database IX_a and ix_A
// are two indexes, and taking either would script, alter or drop the wrong
// one. None is ErrNotFound. Both are returned bare: the caller names what it
// was looking for.
//
// Exact-first needs no collation, so it is right on a Ref handle too, whose
// Collation is empty.
func matchName[T any](items []T, name string, key func(T) string) (T, error) {
	var zero, folded T
	n := 0
	for _, it := range items {
		k := key(it)
		if k == name {
			return it, nil
		}
		if strings.EqualFold(k, name) {
			folded = it
			n++
		}
	}
	switch n {
	case 0:
		return zero, ErrNotFound
	case 1:
		return folded, nil
	}
	return zero, ErrAmbiguous
}

// escapeSingle escapes single quotes in a string literal for use in T-SQL.
// Prefer parameterised queries ($1 / ?) for values; use this only where
// parameters are not accepted (e.g. DDL statements, stored procedure names).
//
// It escapes only — the surrounding quotes come from the caller. An nvarchar
// literal of its own is QuoteLiteral's job, not this one's: this is for a
// varchar '…' (no N) and for a value spliced into a larger literal. It does
// not bracket-quote: an identifier going into a literal needs
// qualifiedName/QuoteName first. See QuoteLiteral (quoting.go).
func escapeSingle(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

// boundArgs numbers the bound arguments of one statement or batch: each str
// records v and returns its placeholder, @p1 upward, for the caller to write
// where the literal would go; vals is what exec then binds. A batch of several
// statements shares one, so the numbering runs across all of them.
//
// It is for a procedure's string arguments — msdb's Agent procedures above
// all — which bind where DDL cannot: no hand-escaping, and one plan however
// the names vary. A captured or observed statement carries each value back as
// N'...' (bindScriptArgs), the text the hand-escaped form had. Integers stay
// literals: they come from Go ints, with nothing to escape, and each bound one
// would spend a parameter of the 2,100 a batch may carry.
type boundArgs struct{ vals []any }

func (b *boundArgs) str(v string) string {
	b.vals = append(b.vals, v)
	return "@p" + strconv.Itoa(len(b.vals))
}

// nullableStr renders an optional argument: an N'…' literal, or the keyword
// NULL for the empty string. gosmo ISNULLs its text columns to an empty string,
// which is not the same argument as NULL to a procedure.
func nullableStr(s string) string {
	if s == "" {
		return "NULL"
	}
	return QuoteLiteral(s)
}

// binaryLiteral renders b as a T-SQL 0x… binary literal in uppercase hex.
// Empty (or nil) b renders as 0x, the empty binary string — DATALENGTH(0x)
// is 0, where 0x00 would be one zero byte. A caller for which nil means NULL
// checks for it first.
func binaryLiteral(b []byte) string {
	return "0x" + strings.ToUpper(hex.EncodeToString(b))
}

// boolToInt converts a bool to 0/1 for T-SQL BIT parameters.
func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// requireSchema is the one rule for a caller-supplied schema: an empty one is
// refused, by every call that takes a schema-scoped name. It used to mean two
// things — dbo to DropSequence and ~20 like it, the caller's own default
// schema to DropTable, which passed it to qualifiedName unqualified — so a
// login whose default schema was sales got sales.t from DropTable("", "t")
// and dbo.s from DropSequence("", "s"). Defaulting either way addresses the
// wrong object for some caller; refusing cannot.
//
// what is the operation, for the message ("drop view"); name the object.
func requireSchema(what, schema, name string) error {
	if schema == "" {
		return fmt.Errorf("gosmo: %s %q: %w", what, name, ErrSchemaRequired)
	}
	return nil
}

// requireID refuses a read keyed by a catalog id the receiver does not have
// (ok false) — a …Ref handle, whose id is zero. Without it the read asks for
// id 0 and answers with an empty list, or a confusing server error, which a
// caller cannot tell from an object that really has no children. Table has
// its own form, requireLoaded.
//
// what is the operation with the object named, as the read's other errors
// carry it ("list files of assembly \"a\" in \"db\"").
func requireID(what string, ok bool) error {
	if !ok {
		return fmt.Errorf("gosmo: %s: %w", what, ErrHandleNotLoaded)
	}
	return nil
}

// qualifiedName returns [schema].[name], or just [name] when schema is empty.
// Most callers get schema from an exported method's parameter, and the naive
// form emits "[].[name]" for an empty one — which OBJECT_ID resolves to NULL,
// so the caller gets an empty result set rather than an error. It is
// QualifiedName, kept short for the many call sites here.
func qualifiedName(schema, name string) string {
	return QualifiedName(schema, name)
}

// likeEscape escapes T-SQL LIKE wildcard characters (%, _, [) in s so it can
// be embedded in a pattern (e.g. '%' + @p1 + '%') and matched literally.
// Pair with an ESCAPE '\' clause on the LIKE itself — without the clause the
// backslashes this adds are matched as themselves.
//
// The escaping is not cosmetic. _ and % are both legal in an identifier, so a
// user searching for one gets a wildcard match instead of the name they typed;
// and a name containing [ turns the pattern into a character class that
// silently matches nothing, so the search comes up empty with no explanation.
func likeEscape(s string) string { return likeEscaper.Replace(s) }

// likeEscaper is built once: a strings.Replacer is safe for concurrent use and
// compiles its lookup on first use, which a per-call one paid every time.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`, `[`, `\[`)

// moduleDefinition is the read behind every module's Definition(ctx): the
// T-SQL text of the schema-scoped object [schema].[name], if it is one of the
// kinds kind (a predicate on sys.all_objects o) admits. It reads by name, so
// a Ref handle is enough.
//
// Listings carry no definition — a module's text can be megabytes, and the
// sys schema alone ships about 1,400 procedures — so this is the one place
// it is read.
//
// An object that is not there, or is of another kind (a table named like the
// view asked for), is ErrNotFound. One that is there with no readable text —
// encrypted, or CLR, which has no module — is "", not an error: OBJECT_DEFINITION
// is NULL for both. sys.all_objects rather than sys.objects, so a system
// module in the sys schema is found too.
func (d *Database) moduleDefinition(ctx context.Context, what, kind, schema, name string) (string, error) {
	if err := requireSchema("read "+what+" definition", schema, name); err != nil {
		return "", err
	}
	q := `
SELECT OBJECT_DEFINITION(o.object_id)
FROM   sys.all_objects o
WHERE  o.object_id = OBJECT_ID(@p1) AND ` + kind

	var def sql.NullString
	err := d.queryRowScan(ctx, q, []any{qualifiedName(schema, name)}, &def)
	return foundRow(def.String, err,
		notFoundf("gosmo: %s %s not found in %q", what, qualifiedName(schema, name), d.Name),
		fmt.Sprintf("read %s %s definition in %q", what, qualifiedName(schema, name), d.Name))
}

// moduleSource is where one module listing reads its rows: from, a catalog
// view aliased o, and kind, the predicate that keeps the family's rows. A
// system listing reads sys.all_objects (shipped objects are invisible
// through the non-"all_" views) in the sys schema (and INFORMATION_SCHEMA,
// for views), and orders by schema_id then name. INFORMATION_SCHEMA and sys
// are schema_id 3 and 4 in every database; comparing the id rather than
// SCHEMA_NAME(o.schema_id) = 'sys' lets the predicate seek.
type moduleSource struct {
	from, kind string
	system     bool
}

// moduleColumns is the column list every module listing starts with; a
// family's extra columns follow it.
const moduleColumns = `
SELECT o.object_id, SCHEMA_NAME(o.schema_id), o.name,
       o.create_date, o.modify_date`

// moduleFilterColumns maps an ObjectFilter onto a moduleSource's o. None of
// them has a memory-optimized column (only sys.tables does).
var moduleFilterColumns = filterColumns{
	name:    "o.name",
	schema:  "SCHEMA_NAME(o.schema_id) COLLATE DATABASE_DEFAULT",
	created: "o.create_date",
}

// viewKey, procedureKey and functionKey give keepLocal a module's schema and
// name.
func viewKey(v *View) (string, string)                    { return v.Schema, v.Name }
func procedureKey(p *StoredProcedure) (string, string)    { return p.Schema, p.Name }
func functionKey(f *UserDefinedFunction) (string, string) { return f.Schema, f.Name }

// moduleListWhere is the one listing behind the view, stored procedure and
// function families, user and system: moduleColumns then extra, from src,
// narrowed by where (an ObjectFilter clause over moduleFilterColumns, or a
// by-name predicate) bound to args. build makes one T from a row.
func moduleListWhere[T any](ctx context.Context, d *Database, what string, src moduleSource, extra, where string, args []any,
	build func(*Database, func(...any) error) (T, error)) ([]T, error) {
	order := "SCHEMA_NAME(o.schema_id), o.name"
	if src.system {
		order = "o.schema_id, o.name"
	}
	q := moduleColumns + extra + `
FROM   ` + src.from + `
WHERE  ` + src.kind + ` ` + where + `
ORDER  BY ` + order

	rows, err := d.query(ctx, q, args...)
	return scanRows(rows, err, fmt.Sprintf("list %s in %q", what, d.Name), func(scan func(...any) error) (T, error) {
		return build(d, scan)
	})
}

// perDatabaseBatch runs q in each of dbs in one round trip: every database's
// run is that database's sp_executesql inside its own TRY/CATCH, so a
// database that cannot be entered is skipped server-side rather than failing
// the whole listing — the shape Login.UserMappings has. Any other error, q's
// own included, fails the batch. See
// perDatabaseExec for why the procedure is named through a variable. Each of q's result
// sets starts with DB_NAME(), under a column alias naming what the set holds.
// read builds one value from a row, given that alias and a scan that fills
// the row's remaining columns; attach then gives it the row's database. The
// values come back in dbs order, then in the order q produces them.
//
// A failure reading the rows is not skipped: rows already read would be
// returned as a short list called success.
func perDatabaseBatch[T any](ctx context.Context, s *Server, what string, dbs []*Database, q string,
	read func(kind string, scan func(...any) error) (T, error), attach func(T, *Database)) ([]T, error) {
	if len(dbs) == 0 {
		return nil, nil
	}
	byName := make(map[string]*Database, len(dbs))
	var sb strings.Builder
	sb.WriteString("SET NOCOUNT ON;\nDECLARE @proc nvarchar(300), @q nvarchar(max) = ")
	sb.WriteString(QuoteLiteral(q))
	sb.WriteString(";\n")
	for _, d := range dbs {
		byName[d.Name] = d
		sb.WriteString(perDatabaseExec(d.Name, ""))
	}
	wrap := func(err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("gosmo: %s: %w", what, err)
	}
	rows, err := s.query(ctx, sb.String())
	if err != nil {
		return nil, wrap(err)
	}
	defer rows.Close()
	var out []T
	for {
		cols, err := rows.Columns()
		if err != nil {
			return nil, wrap(err)
		}
		for rows.Next() {
			var dbName string
			v, err := read(cols[0], func(dest ...any) error {
				return rows.Scan(append([]any{&dbName}, dest...)...)
			})
			if err != nil {
				return nil, wrap(err)
			}
			d := byName[dbName]
			if d == nil {
				return nil, wrap(fmt.Errorf("a result set names database %q, which was not asked for", dbName))
			}
			attach(v, d)
			out = append(out, v)
		}
		if !rows.NextResultSet() {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, wrap(err)
	}
	return out, nil
}

// perDatabaseExec is one database's step of a per-database batch: @q run by
// that database's sp_executesql, with args (", N'@p1 …', @p1 = …" or "")
// appended, inside a TRY/CATCH that skips the database when it cannot be
// entered (perDatabaseSkipErrors) and re-raises anything else. The batch
// declares @proc nvarchar(300) and @q.
//
// The CATCH sees q's own faults too — a compile error inside sp_executesql
// (a column missing on an older major, Msg 207; a collation conflict, 468)
// lands in the caller's TRY — so an empty CATCH turned a broken query into
// "no rows in that database", and TestLiveVersionSweep could not see it. The
// THROW ends the batch with the real error, which the caller wraps.
//
// The procedure is named through @proc, not written EXEC [db].sys.sp_executesql:
// a literal three-part name is resolved when the batch compiles, so a database
// that cannot be entered — held in SINGLE_USER by another session, Msg 924 —
// fails the whole batch before any TRY runs. EXEC @proc resolves the name
// when that statement executes, inside its TRY (probed on 2025, 2026-10-08).
// The literal form passed a live test only while the batch's plan was cached.
func perDatabaseExec(database, args string) string {
	return "BEGIN TRY SET @proc = " + QuoteLiteral(QuoteName(database)+".sys.sp_executesql") +
		"; EXEC @proc @q" + args + "; END TRY BEGIN CATCH IF ERROR_NUMBER() NOT IN (" +
		perDatabaseSkipErrors + ") THROW; END CATCH;\n"
}

// cannotEnterErrors are the errors that mean a database could not be
// entered. Probed live on 2016, 2017 and 2025 (2026-10-23): 942 OFFLINE; 924
// SINGLE_USER held by another session; 927 RESTORING; 916 no access (also a
// non-sysadmin facing RESTRICTED_USER or EMERGENCY); 911 dropped or renamed
// since it was listed. Taken from the documentation, not reproducible on a
// test instance: 922 recovering, 926 SUSPECT, 945 files inaccessible, 952 in
// transition, 976 and 978 a non-readable AG secondary, 40613 Azure database
// unavailable. A per-database batch skips a database on one
// (perDatabaseSkipErrors), and recheckEntry decides from one whether a read's
// own database refused it.
var cannotEnterErrors = []int32{911, 916, 922, 924, 926, 927, 942, 945, 952, 976, 978, 40613}

// perDatabaseSkipErrors is cannotEnterErrors as the list a per-database
// batch's CATCH skips.
var perDatabaseSkipErrors = func() string {
	nums := mapSlice(cannotEnterErrors, func(n int32) string { return strconv.Itoa(int(n)) })
	return strings.Join(nums, ", ")
}()

// onOff renders a T-SQL ON/OFF option value.
func onOff(v bool) string {
	if v {
		return "ON"
	}
	return "OFF"
}

// mapSlice returns f of each element of xs, in order; never nil.
func mapSlice[T, U any](xs []T, f func(T) U) []U {
	out := make([]U, len(xs))
	for i, x := range xs {
		out[i] = f(x)
	}
	return out
}

// anySlice is xs as a query's argument list.
func anySlice[T any](xs []T) []any {
	return mapSlice(xs, func(x T) any { return x })
}

// quoteNames is each name bracketed, joined by ", ": a column or filegroup
// list.
func quoteNames(names []string) string {
	return strings.Join(mapSlice(names, QuoteName), ", ")
}

// sortedNames is a permission allowlist's names, sorted; never nil.
func sortedNames[K ~string, V any](m map[K]V) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, string(name))
	}
	slices.Sort(names)
	return names
}

// listedByName picks name out of a list read of d, for a kind with no
// by-name query; kind names it in an error.
func listedByName[T any](ctx context.Context, d *Database, kind string, list func(context.Context) ([]*T, error),
	name string, key func(*T) string) (*T, error) {
	items, err := list(ctx)
	if err != nil {
		return nil, err
	}
	v, err := matchName(items, name, key)
	if err != nil {
		return nil, fmt.Errorf("gosmo: %s %q in database %q: %w", kind, name, d.Name, err)
	}
	return v, nil
}
