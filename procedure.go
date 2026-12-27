package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
)

// ============================================================
// Stored-procedure execution (mirrors SSMS "Execute Stored Procedure")
// ============================================================

// ProcParam is one argument to a stored procedure. Build it with In (input),
// Out (output), or InOut (both). Output and in/out parameters carry a pointer
// the returned value is written to, exactly as with database/sql's sql.Out.
type ProcParam struct {
	name  string
	value any // input value, for In
	dest  any // pointer written to, for Out / InOut
	inOut bool

	// sqlType and sqlScale are the procedure's own type for the parameter
	// (sys.parameters: "datetimeoffset", 7), read only to script a date/time
	// argument (procParamTypes); sqlType is "" when it was not read.
	sqlType  string
	sqlScale int
}

// In supplies an input parameter (@name = value).
func In(name string, value any) ProcParam {
	return ProcParam{name: name, value: value}
}

// Out captures an OUTPUT parameter. dest must be a non-nil pointer to a
// settable value (e.g. *int64, *string); it receives the value the procedure
// writes to @name.
func Out(name string, dest any) ProcParam {
	return ProcParam{name: name, dest: dest}
}

// InOut supplies an INPUT parameter that the procedure also writes back.
// dest is both the input (its current pointed-to value is sent) and the
// output (it is overwritten with the returned value).
func InOut(name string, dest any) ProcParam {
	return ProcParam{name: name, dest: dest, inOut: true}
}

// arg converts the parameter to the driver argument ExecContext expects: a
// plain named value for input, or a named sql.Out for output / in-out.
func (p ProcParam) arg() any {
	if p.dest != nil {
		return sql.Named(p.name, sql.Out{Dest: p.dest, In: p.inOut})
	}
	return sql.Named(p.name, p.value)
}

// scriptExecProc renders an ExecProc call as the T-SQL EXEC statement that
// would run it, for capture under WithScript — input values as literals,
// output and in/out parameters as a declared variable followed by OUTPUT,
// since a script run by hand has nowhere else to put the returned value.
//
// The variable names are the parameter names, which SQL Server guarantees are
// unique within one call, so a DECLARE per output parameter can't collide
// within the statement. Two scripted calls to the same procedure in one batch
// would, which is why the DECLARE rides along with the statement it belongs
// to rather than being hoisted.
//
// A date/time argument goes by the procedure's own parameter type (sqlType):
// the RPC sends a time.Time as datetimeoffset, offset included, so for a
// datetimeoffset parameter the literal keeps the offset and an output
// variable is declared DATETIMEOFFSET; for any other type the offset-free
// literal reads as the same wall-clock time the server converts the RPC value
// to. With the type unknown, a time whose offset is not zero is refused, since
// either literal would change what one kind of parameter receives.
func scriptExecProc(proc string, params []ProcParam) (string, error) {
	var decls, args []string
	for _, p := range params {
		v := "@" + p.name
		switch {
		case p.dest == nil:
			lit, err := p.scriptLiteral(p.value)
			if err != nil {
				return "", fmt.Errorf("script: parameter %q: %w", p.name, err)
			}
			args = append(args, v+" = "+lit)
		case p.inOut:
			lit, err := p.scriptLiteral(dereference(p.dest))
			if err != nil {
				return "", fmt.Errorf("script: parameter %q: %w", p.name, err)
			}
			decls = append(decls, "DECLARE "+v+" "+p.scriptDeclType()+" = "+lit+";")
			args = append(args, v+" = "+v+" OUTPUT")
		default:
			decls = append(decls, "DECLARE "+v+" "+p.scriptDeclType()+";")
			args = append(args, v+" = "+v+" OUTPUT")
		}
	}
	stmt := "EXEC " + proc
	if len(args) > 0 {
		stmt += " " + strings.Join(args, ", ")
	}
	if len(decls) > 0 {
		stmt = strings.Join(decls, "\n") + "\n" + stmt
	}
	return stmt, nil
}

// scriptLiteral is scriptLiteral(v), a time keeping its offset for a
// datetimeoffset parameter (see scriptExecProc).
func (p ProcParam) scriptLiteral(v any) (string, error) {
	if nt, ok := v.(sql.NullTime); ok {
		if !nt.Valid {
			return "NULL", nil
		}
		v = nt.Time
	}
	t, ok := v.(time.Time)
	if !ok {
		return scriptLiteral(v)
	}
	switch {
	case p.sqlType == "datetimeoffset":
		return datetimeoffsetLiteral(t), nil
	case p.sqlType == "":
		if _, off := t.Zone(); off != 0 {
			return "", unsupportedf("cannot script %s: its offset is kept only by a datetimeoffset parameter, and the parameter's type could not be read",
				t.Format("2006-01-02T15:04:05.9999999-07:00"))
		}
	}
	return timeLiteral(t), nil
}

// scriptDeclType is scriptDeclType(p.dest), DATETIMEOFFSET at the
// parameter's scale for a datetimeoffset parameter.
func (p ProcParam) scriptDeclType() string {
	if p.sqlType == "datetimeoffset" {
		return fmt.Sprintf("DATETIMEOFFSET(%d)", p.sqlScale)
	}
	return scriptDeclType(p.dest)
}

// isTimeArg reports whether p carries a date/time value: a time.Time or
// sql.NullTime input, or a pointer to one as its destination.
func (p ProcParam) isTimeArg() bool {
	if p.dest != nil {
		t := reflect.TypeOf(p.dest)
		return t.Kind() == reflect.Pointer &&
			(t.Elem() == reflect.TypeFor[time.Time]() || t.Elem() == reflect.TypeFor[sql.NullTime]())
	}
	switch p.value.(type) {
	case time.Time, sql.NullTime:
		return true
	}
	return false
}

// procParamTypes fills in sqlType and sqlScale of each date/time parameter
// from proc's signature in d, for scriptExecProc. A parameter's name matches
// in SQL, by the catalog's collation. A parameter the procedure does not
// declare (or that the caller cannot see) leaves sqlType ""; a failed read is
// returned.
func (d *Database) procParamTypes(ctx context.Context, proc string, params []ProcParam) ([]ProcParam, error) {
	var values []string
	args := []any{proc}
	for i, p := range params {
		if p.isTimeArg() {
			args = append(args, "@"+p.name)
			values = append(values, fmt.Sprintf("(%d, @p%d)", i, len(args)))
		}
	}
	if len(values) == 0 {
		return params, nil
	}
	q := `SELECT v.i, ISNULL(TYPE_NAME(p.system_type_id), N''), p.scale
FROM   (VALUES ` + strings.Join(values, ", ") + `) v (i, n)
JOIN   sys.parameters p ON p.object_id = OBJECT_ID(@p1) AND p.name = v.n`
	rows, err := d.query(ctx, q, args...)
	type paramType struct {
		i     int
		typ   string
		scale int
	}
	types, err := scanRows(rows, err, "parameter types of "+proc, func(scan func(...any) error) (paramType, error) {
		var t paramType
		err := scan(&t.i, &t.typ, &t.scale)
		return t, err
	})
	if err != nil {
		return nil, err
	}
	params = slices.Clone(params)
	for _, t := range types {
		params[t.i].sqlType, params[t.i].sqlScale = t.typ, t.scale
	}
	return params, nil
}

// ProcResult is what ExecProc reports beyond the values written to any output
// parameters' pointers.
type ProcResult struct {
	// ReturnStatus is the procedure's RETURN value (0 unless the procedure
	// returns another code). SQL Server uses it by convention to signal
	// success (0) or an error (non-zero).
	ReturnStatus int32
}

// ExecProc executes a stored procedure by schema and name, binding the given
// parameters and capturing its return status. Output parameter values are
// written to the pointers passed to Out / InOut. Any result sets the
// procedure emits are discarded; use the query methods when you need the rows.
func (d *Database) ExecProc(ctx context.Context, schema, name string, params ...ProcParam) (ProcResult, error) {
	if err := requireSchema("exec proc", schema, name); err != nil {
		return ProcResult{}, err
	}
	if name == "" {
		return ProcResult{}, invalidf("gosmo: exec proc: no procedure name")
	}
	proc := qualifiedName(schema, name)

	// Scripting can't go through d.exec: the statement handed to the driver
	// is the bare procedure name, with everything else carried as RPC
	// arguments, so capturing that text alone yields a "statement" that is
	// just an object name — no EXEC, no parameters. Build the T-SQL form
	// here instead. The status is left at its zero value, as it is for every
	// other write under WithScript, since nothing ran.
	if Scripting(ctx) {
		params, err := d.procParamTypes(ctx, proc, params)
		if err != nil {
			return ProcResult{}, fmt.Errorf("gosmo: exec proc %s: script: %w", proc, err)
		}
		stmt, err := scriptExecProc(proc, params)
		if err != nil {
			return ProcResult{}, fmt.Errorf("gosmo: exec proc %s: %w", proc, err)
		}
		if _, err := d.exec(ctx, stmt); err != nil {
			return ProcResult{}, fmt.Errorf("gosmo: exec proc %s: %w", proc, err)
		}
		return ProcResult{}, nil
	}

	// The driver runs a bare procedure name with named args as an RPC, which
	// is what makes OUTPUT parameters and the return status available. The
	// name carries d's, so the procedure runs in d and the session stays in
	// its login database (see withConn) — a procedure runs in the database
	// it belongs to, sys ones in the database named, so a session switched to
	// d calls the same one.
	args := make([]any, 0, len(params)+1)
	for _, p := range params {
		args = append(args, p.arg())
	}
	var status mssql.ReturnStatus
	args = append(args, &status)

	err := d.withConn(ctx, func(ctx context.Context, c sqlConn) error {
		_, err := execMessages(ctx, c, QuoteName(d.Name)+"."+proc, args...)
		if err != nil && txFrom(ctx, d.server) == nil {
			if uerr := d.recheckEntry(ctx, c, err); uerr != nil {
				return uerr
			}
		}
		return err
	})
	if err != nil {
		return ProcResult{}, fmt.Errorf("gosmo: exec proc %s: %w", proc, err)
	}
	observe(ctx, d.server, ScriptEntry{Server: scriptServerName(ctx, d.server), Database: d.Name, SQL: proc})
	return ProcResult{ReturnStatus: int32(status)}, nil
}

// -- Stored procedures ---------------------------------------------------------

// StoredProcedure represents a stored procedure.
type StoredProcedure struct {
	db *Database

	ObjectID   int
	Schema     string
	Name       string
	CreateDate time.Time
	ModifyDate time.Time
}

// StoredProcedures returns the stored procedures an ObjectFilter matches,
// narrowed by the server. The zero ObjectFilter returns every one.
func (d *Database) StoredProcedures(ctx context.Context, filter ObjectFilter) ([]*StoredProcedure, error) {
	where, args := filter.clause(moduleFilterColumns)
	p, err := moduleListWhere(ctx, d, "stored procs", userProcedures, "", where, args, scanStoredProcedure)
	return keepLocal(p, err, filter, moduleFilterColumns, procedureKey)
}

const systemProcedureScope = " AND o.is_ms_shipped = 1 AND o.schema_id = 4"

var (
	userProcedures   = moduleSource{from: "sys.procedures o", kind: "o.is_ms_shipped = 0"}
	systemProcedures = moduleSource{from: "sys.all_objects o", kind: "o.type IN ('P','PC')" + systemProcedureScope, system: true}
)

func scanStoredProcedure(d *Database, scan func(...any) error) (*StoredProcedure, error) {
	p := &StoredProcedure{db: d}
	if err := scan(&p.ObjectID, &p.Schema, &p.Name,
		&p.CreateDate, &p.ModifyDate); err != nil {
		return nil, err
	}
	return p, nil
}

// StoredProcedureByName returns one user stored procedure by schema and
// name.
//
// It returns an error satisfying errors.Is(err, ErrNotFound) when the
// database has no such procedure.
func (d *Database) StoredProcedureByName(ctx context.Context, schema, name string) (*StoredProcedure, error) {
	if err := requireSchema("stored procedure by name", schema, name); err != nil {
		return nil, err
	}
	procs, err := moduleListWhere(ctx, d, "stored procs", userProcedures, "",
		"AND SCHEMA_NAME(o.schema_id) COLLATE DATABASE_DEFAULT = @p1 AND o.name = @p2", []any{schema, name}, scanStoredProcedure)
	if err != nil {
		return nil, fmt.Errorf("gosmo: find stored procedure %s in %q: %w", qualifiedName(schema, name), d.Name, err)
	}
	if len(procs) == 0 {
		return nil, notFoundf("gosmo: stored procedure %s not found in %q", qualifiedName(schema, name), d.Name)
	}
	return procs[0], nil
}

// CreateStoredProcedureRequest describes a stored procedure to create or
// replace.
type CreateStoredProcedureRequest struct {
	Schema string // required; see ErrSchemaRequired
	Name   string
	Body   string // the raw T-SQL after AS
}

// CreateStoredProcedure creates (or replaces) a stored procedure, and returns
// it read back from the catalog — or, under Scripting(ctx), one carrying only
// its schema and name, since nothing ran.
func (d *Database) CreateStoredProcedure(ctx context.Context, req CreateStoredProcedureRequest) (*StoredProcedure, error) {
	if req.Name == "" {
		return nil, invalidf("gosmo: create stored procedure: name is required")
	}
	schema := req.Schema
	if err := requireSchema("create stored procedure", schema, req.Name); err != nil {
		return nil, err
	}
	q := fmt.Sprintf("CREATE OR ALTER PROCEDURE %s\nAS\n%s", qualifiedName(schema, req.Name), req.Body)
	if _, err := d.exec(ctx, q); err != nil {
		return nil, fmt.Errorf("gosmo: create stored procedure %s: %w", qualifiedName(schema, req.Name), err)
	}
	return createdObject(ctx, d.StoredProcedureRef(schema, req.Name), func() (*StoredProcedure, error) {
		return d.StoredProcedureByName(ctx, schema, req.Name)
	})
}

// SystemStoredProcedures returns the SQL and CLR stored procedures SQL Server
// ships in the "sys" schema (sp_help, sp_who, ...).
//
// Reads sys.all_objects rather than sys.procedures for the same reason
// SystemViews reads sys.all_objects instead of sys.views: shipped
// objects are invisible through the non-"all_" catalog views. Restricted to
// types 'P'/'PC' (SQL/CLR stored procedure), matching what sys.procedures
// itself documents. Use SystemExecutableProcedures to also list extended
// stored procedures ('X'). The "sys" schema is identical in every
// database on a server, so this only needs loading once per connection. The
// zero ObjectFilter returns every one.
func (d *Database) SystemStoredProcedures(ctx context.Context, filter ObjectFilter) ([]*StoredProcedure, error) {
	return d.listSystemProcedures(ctx, filter, systemProcedures)
}

// SystemExecutableProcedures lists the SQL, CLR and extended stored
// procedures SQL Server ships in "sys", including sp_describe_first_result_set.
// The zero ObjectFilter returns all visible matches.
func (d *Database) SystemExecutableProcedures(ctx context.Context, filter ObjectFilter) ([]*StoredProcedure, error) {
	src := systemProcedures
	src.kind = "o.type IN ('P','PC','X')" + systemProcedureScope
	return d.listSystemProcedures(ctx, filter, src)
}

func (d *Database) listSystemProcedures(ctx context.Context, filter ObjectFilter, src moduleSource) ([]*StoredProcedure, error) {
	where, args := filter.clause(moduleFilterColumns)
	p, err := moduleListWhere(ctx, d, "system stored procs", src, "", where, args, scanStoredProcedure)
	return keepLocal(p, err, filter, moduleFilterColumns, procedureKey)
}

// -- Parameters ----------------------------------------------------------------

// Parameter mirrors one row of sys.parameters: a parameter of a stored
// procedure or a function. The return value of a scalar function, which the
// catalog also stores there as parameter_id 0, is not a parameter and is not
// returned.
type Parameter struct {
	Name       string // including the leading @
	Ordinal    int
	DataType   DataType
	MaxLength  int // -1 = MAX
	Precision  int
	Scale      int
	IsOutput   bool
	HasDefault bool

	// TypeSchema is the schema DataType belongs to — "sys" for a built-in
	// type — and IsUserDefinedType is sys.types.is_user_defined, as on
	// Column: an alias or table type's unqualified name resolves against the
	// executing user's default schema, so TypeString qualifies it.
	TypeSchema        string
	IsUserDefinedType bool
	// IsTypeHidden is Column.IsTypeHidden's: a user-defined type the login
	// cannot see, DataType its base system type ("" for a CLR type),
	// TypeSchema "".
	IsTypeHidden bool

	// XMLSchemaCollectionSchema, XMLSchemaCollection, IsXMLDocument,
	// VectorDimensions and VectorBaseType are the typed-xml and vector
	// facets, as on Column.
	XMLSchemaCollectionSchema string
	XMLSchemaCollection       string
	IsXMLDocument             bool
	VectorDimensions          int
	VectorBaseType            string
}

// TypeString returns the T-SQL data-type fragment for the parameter, in the
// same form Column.TypeString gives a column: a user-defined type is
// schema-qualified and carries no length.
func (p *Parameter) TypeString() string {
	return catalogType{
		dt: p.DataType, typeSchema: p.TypeSchema, userDefined: p.IsUserDefinedType, hidden: p.IsTypeHidden,
		maxLength: p.MaxLength, precision: p.Precision, scale: p.Scale,
		xmlSchema: p.XMLSchemaCollectionSchema, xmlCollection: p.XMLSchemaCollection, xmlDocument: p.IsXMLDocument,
		vectorDimensions: p.VectorDimensions, vectorBaseType: p.VectorBaseType,
	}.String()
}

// Parameters returns the parameters of one stored procedure or function, in
// declaration order.
func (d *Database) Parameters(ctx context.Context, schema, name string) ([]*Parameter, error) {
	if err := requireSchema("parameters", schema, name); err != nil {
		return nil, err
	}
	rows, err := d.query(ctx, d.parameterQuery(parameterView(schema), "p.parameter_id > 0"), schema, name)
	return scanRows(rows, err, fmt.Sprintf("list parameters of %s", qualifiedName(schema, name)), scanParameter)
}

// ReturnType returns the type a scalar function returns — sys.parameters'
// parameter_id 0, which has no name and Ordinal 0 — as a Parameter whose
// TypeString renders it. It is nil, with no error, for an object that
// returns no scalar: a stored procedure, a table-valued function, or no
// object at all (as Parameters answers no rows).
func (d *Database) ReturnType(ctx context.Context, schema, name string) (*Parameter, error) {
	if err := requireSchema("return type", schema, name); err != nil {
		return nil, err
	}
	rows, err := d.query(ctx, d.parameterQuery(parameterView(schema), "p.parameter_id = 0"), schema, name)
	ps, err := scanRows(rows, err, fmt.Sprintf("read the return type of %s", qualifiedName(schema, name)), scanParameter)
	if err != nil || len(ps) == 0 {
		return nil, err
	}
	return ps[0], nil
}

// scanParameter builds one Parameter from a parameterQuery row.
func scanParameter(scan func(...any) error) (*Parameter, error) {
	p := &Parameter{}
	var typeName string
	if err := scan(&p.Name, &p.Ordinal, &typeName,
		&p.MaxLength, &p.Precision, &p.Scale, &p.IsOutput, &p.HasDefault,
		&p.TypeSchema, &p.IsUserDefinedType,
		&p.XMLSchemaCollectionSchema, &p.XMLSchemaCollection, &p.IsXMLDocument,
		&p.VectorDimensions, &p.VectorBaseType, &p.IsTypeHidden); err != nil {
		return nil, err
	}
	p.DataType = DataType(typeName)
	return p, nil
}

// parameterSelect is Parameters' query. The vector_* columns are SQL Server
// 2025's, with the vector type; the typed-xml ones predate gosmo's floor.
// https://learn.microsoft.com/sql/relational-databases/system-catalog-views/sys-parameters-transact-sql
func (d *Database) parameterSelect() string {
	return d.parameterQuery("sys.parameters", "p.parameter_id > 0")
}

// parameterView is the catalog view listing schema's parameters: a shipped
// object's (sys.sp_addlogin) are in sys.all_parameters only, the sys schema
// holds nothing else, and a user object's stay on sys.parameters.
func parameterView(schema string) string {
	if strings.EqualFold(schema, "sys") {
		return "sys.all_parameters"
	}
	return "sys.parameters"
}

// parameterQuery is view's (sys.parameters or sys.all_parameters) select of
// the object @p1.@p2, narrowed by which (a predicate on parameter_id).
func (d *Database) parameterQuery(view, which string) string {
	major := d.serverMajorVersion()
	return `
SELECT p.name, p.parameter_id, ` + typeNameSQL("p") + `,
       p.max_length, p.precision, p.scale,
       p.is_output, p.has_default_value,
       ISNULL(SCHEMA_NAME(tp.schema_id), N''), ISNULL(tp.is_user_defined, CAST(1 AS bit)),
       ISNULL(SCHEMA_NAME(xsc.schema_id), ''), ISNULL(xsc.name, ''), p.is_xml_document,
       ` + colSince(major, SQLServer2025, "ISNULL(p.vector_dimensions, 0)", "CAST(0 AS int)") + `,
       ` + colSince(major, SQLServer2025, "ISNULL(p.vector_base_type_desc, '')", "CAST('' AS nvarchar(60))") + `,
       ` + typeHiddenSQL + `
FROM   ` + view + ` p
LEFT   JOIN sys.types tp ON tp.user_type_id = p.user_type_id
LEFT   JOIN sys.xml_schema_collections xsc
       ON  xsc.xml_collection_id = NULLIF(p.xml_collection_id, 0)
WHERE  p.object_id = OBJECT_ID(QUOTENAME(@p1) + N'.' + QUOTENAME(@p2))
  AND  ` + which + `
ORDER  BY p.parameter_id`
}

// StoredProcedureRef returns a lightweight handle for the stored procedure [schema].[name] — no
// query; every field but Schema and Name is zero. See Server.DatabaseRef for
// when a handle is the right form.
func (d *Database) StoredProcedureRef(schema, name string) *StoredProcedure {
	return &StoredProcedure{db: d, Schema: schema, Name: name}
}

// Database returns the database the stored procedure belongs to.
func (p *StoredProcedure) Database() *Database { return p.db }

// Definition returns the procedure's T-SQL text: "" for an encrypted or CLR
// procedure, ErrNotFound when there is no such procedure. Listings do not
// carry it; this reads it by name, so a StoredProcedureRef is enough.
func (p *StoredProcedure) Definition(ctx context.Context) (string, error) {
	return p.db.moduleDefinition(ctx, "stored procedure", "o.type IN ('P','PC')", p.Schema, p.Name)
}

// Drop drops the stored procedure. A stored procedure that isn't there is the server's
// error, not a silent success — see the note on Table.Drop.
func (p *StoredProcedure) Drop(ctx context.Context) error {
	return p.db.dropSchemaObject(ctx, "stored procedure", "PROCEDURE", p.Schema, p.Name)
}

// Rename renames the stored procedure (sp_rename's 'OBJECT' class). newName is a bare
// name; a rename never moves the stored procedure between schemas — see Transfer.
func (p *StoredProcedure) Rename(ctx context.Context, newName string) error {
	if err := p.db.renameSchemaObject(ctx, "stored procedure", renameObjectClass, p.Schema, p.Name, newName); err != nil {
		return err
	}
	setIfApplied(ctx, &p.Name, newName)
	return nil
}

// Transfer moves the stored procedure into another schema (ALTER SCHEMA ... TRANSFER).
// It keeps its name and object_id; permissions granted on it directly are
// dropped by the server.
func (p *StoredProcedure) Transfer(ctx context.Context, targetSchema string) error {
	if err := p.db.transferSchemaObject(ctx, "stored procedure", transferObjectClass, targetSchema, p.Schema, p.Name); err != nil {
		return err
	}
	setIfApplied(ctx, &p.Schema, targetSchema)
	return nil
}
