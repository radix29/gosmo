package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

// ObjectSearchScope is what SearchObjects compares the text with.
type ObjectSearchScope int

const (
	// SearchObjectNames compares it with the object's name, and with
	// schema.name when the text holds a dot.
	SearchObjectNames ObjectSearchScope = iota
	// SearchColumnNames compares it with the columns of tables and views: one
	// match per column.
	SearchColumnNames
	// SearchModuleText compares it with the T-SQL of the modules, under
	// SearchDefinitions' rule. An encrypted or CLR module has no text.
	SearchModuleText
)

// ObjectSearch narrows SearchObjects. Text is matched as a case-insensitive
// substring whatever the collation, with %, _ and [ taken literally; an empty
// one matches everything. Limit caps the rows returned; 0 means no cap.
type ObjectSearch struct {
	Text  string
	In    ObjectSearchScope
	Limit int
}

// TypeDesc values of the matches sys.types holds: sys.objects.type_desc has no
// word for them (a table type's own sys.objects row is internal).
const (
	TypeDescAliasType = "ALIAS_TYPE"
	TypeDescTableType = "TABLE_TYPE"
	TypeDescCLRType   = "CLR_TYPE"
)

// ObjectMatch is one object SearchObjects found.
type ObjectMatch struct {
	Schema   string
	Name     string
	Type     string // sys.objects.type, trimmed ("U", "PC"); "" for a type
	TypeDesc string // sys.objects.type_desc, or a TypeDesc… constant for a type
	// TableKind is the family a table, or the table a trigger is on, belongs
	// to (never TableKindAll); TableKindAll, the zero value, for the rest.
	TableKind TableKind
	// ParentSchema, ParentName and ParentTypeDesc are a trigger's table or
	// view, "" for every other object.
	ParentSchema, ParentName, ParentTypeDesc string
	// Column is the matching column under SearchColumnNames, "" otherwise.
	Column string
}

// searchedObjects is the sys.objects rows SearchObjects looks at: what Tables
// (every TableKind), Views, StoredProcedures, UserDefinedFunctions,
// ExternalFunctions, Triggers, Sequences, Synonyms, Rules and Defaults list. A
// shipped object is left out except where those listings keep it: system
// tables, sequences and synonyms.
const searchedObjects = `(o.type IN ('U','SO','SN')
        OR o.is_ms_shipped = 0 AND (o.type IN ('V','P','PC','X','FN','IF','TF','FS','FT','XF','TR','TA','R')
                                    OR o.type = 'D' AND o.parent_object_id = 0))`

// SearchObjects finds database objects by name, by column name or by module
// text: tables, views, stored procedures, functions, DML triggers with the
// table or view each is on, sequences, synonyms, rules, standalone defaults,
// CLR modules, and — by name — alias, table and CLR types. Aggregates,
// database DDL triggers and XML schema collections are not searched.
//
// Search, SearchColumns and SearchDefinitions are the narrower reads over the
// four classic families; this one also says where an object is filed.
//
// A name search returns exact matches first, then names starting with the
// text, then the rest, each by name, so a capped search keeps the closest
// ones. The other two are ordered by object and column.
func (d *Database) SearchObjects(ctx context.Context, search ObjectSearch) ([]*ObjectMatch, error) {
	if search.Limit < 0 {
		return nil, invalidf("gosmo: search objects: negative limit %d", search.Limit)
	}
	args := []any{likeEscape(search.Text)}
	column, join, where, types := "N''", "", "", ""
	order := "x.name, x.[schema], x.column_id"
	switch search.In {
	case SearchObjectNames:
		where = searchNameClause("o.schema_id", "o.name", search.Text)
		types = `
    UNION ALL
    SELECT SCHEMA_NAME(t.schema_id), t.name,
           CASE WHEN t.is_table_type = 1 THEN '` + TypeDescTableType + `'
                WHEN t.is_assembly_type = 1 THEN '` + TypeDescCLRType + `'
                ELSE '` + TypeDescAliasType + `' END,
           '', 0, NULL, NULL, NULL, N'', 0
    FROM   sys.types t
    WHERE  t.is_user_defined = 1 AND ` + searchNameClause("t.schema_id", "t.name", search.Text)
		args = append(args, search.Text)
		order = `CASE WHEN LOWER(x.name) = LOWER(@p2) THEN 0
              WHEN LOWER(x.name) LIKE LOWER(@p1) + '%' ESCAPE '\' THEN 1 ELSE 2 END, ` + order
	case SearchColumnNames:
		column, join = "c.name", `
    JOIN   sys.columns c ON c.object_id = o.object_id`
		where = `o.type IN ('U','V') AND LOWER(c.name) LIKE '%' + LOWER(@p1) + '%' ESCAPE '\'`
	case SearchModuleText:
		join = `
    JOIN   sys.sql_modules m ON m.object_id = o.object_id`
		where = `LOWER(m.definition) COLLATE Latin1_General_100_BIN2 LIKE '%' + LOWER(@p1) + '%' ESCAPE '\'`
	default:
		return nil, invalidf("gosmo: search objects: unknown scope %d", int(search.In))
	}
	columnID := "0"
	if search.In == SearchColumnNames {
		columnID = "c.column_id"
	}
	top := ""
	if search.Limit > 0 {
		args = append(args, search.Limit)
		top = "TOP (@p" + strconv.Itoa(len(args)) + ") "
	}

	q := `
SELECT ` + top + `x.[schema], x.name, x.type_desc, x.type, x.table_kind,
       x.parent_schema, x.parent_name, x.parent_type, x.column_name
FROM (
    SELECT SCHEMA_NAME(o.schema_id) AS [schema], o.name AS name, o.type_desc AS type_desc,
           RTRIM(o.type) AS type,
           ` + tableKindSQL(d.serverMajorVersion()) + ` AS table_kind,
           SCHEMA_NAME(p.schema_id) AS parent_schema, p.name AS parent_name, p.type_desc AS parent_type,
           ` + column + ` AS column_name, ` + columnID + ` AS column_id
    FROM   sys.objects o` + join + `
    LEFT   JOIN sys.objects p ON p.object_id = o.parent_object_id
    LEFT   JOIN sys.tables t ON t.object_id = ISNULL(p.object_id, o.object_id)
    WHERE  ` + searchedObjects + `
    AND    ` + where + types + `
) x
ORDER  BY ` + order

	rows, err := d.query(ctx, q, args...)
	return scanRows(rows, err, fmt.Sprintf("search objects for %q in %q", search.Text, d.Name), scanObjectMatch)
}

// searchNameClause compares a name with @p1, and schema.name too when text
// holds a dot (without one, a schema's name would match all its objects).
func searchNameClause(schemaID, name, text string) string {
	const like = ` LIKE '%' + LOWER(@p1) + '%' ESCAPE '\'`
	byName := "LOWER(" + name + ")" + like
	if !strings.Contains(text, ".") {
		return byName
	}
	return "(" + byName + " OR LOWER(SCHEMA_NAME(" + schemaID + ") COLLATE DATABASE_DEFAULT + N'.' + " +
		name + ")" + like + ")"
}

// tableKindSQL is the TableKind of the sys.tables row t, LEFT JOINed: kindClause's families, as one expression.
func tableKindSQL(major int) string {
	return fmt.Sprintf(`CASE WHEN t.object_id IS NULL THEN %d
                WHEN t.is_ms_shipped = 1 THEN %d
                WHEN t.is_filetable = 1 THEN %d
                WHEN t.is_external = 1 THEN %d
                WHEN %s THEN %d ELSE %d END`,
		TableKindAll, TableKindSystem, TableKindFileTable, TableKindExternal,
		graphPredicate(major), TableKindGraph, TableKindUser)
}

func scanObjectMatch(scan func(...any) error) (*ObjectMatch, error) {
	m := &ObjectMatch{}
	var parentSchema, parentName, parentType sql.NullString
	if err := scan(&m.Schema, &m.Name, &m.TypeDesc, &m.Type, &m.TableKind,
		&parentSchema, &parentName, &parentType, &m.Column); err != nil {
		return nil, err
	}
	m.ParentSchema, m.ParentName, m.ParentTypeDesc = parentSchema.String, parentName.String, parentType.String
	return m, nil
}
