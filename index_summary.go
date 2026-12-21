package gosmo

import (
	"context"
	"database/sql"
	"fmt"
)

// IndexSummary describes an index without its storage or scripting metadata.
type IndexSummary struct {
	Name             string
	Type             IndexType
	IsUnique         bool
	IsDisabled       bool
	IsHypothetical   bool
	FilterDefinition string
	IsFilterHidden   bool
	KeyColumns       []string
	IncludedColumns  []string
}

// IndexSummaries lists the indexes of a table or indexed view by index ID.
// This read is for engines with rowstore or columnstore indexes.
// An object that is missing or not visible is ErrNotFound, as with
// TableByName and ViewByName.
func (d *Database) IndexSummaries(ctx context.Context, schema, name string) ([]*IndexSummary, error) {
	if err := requireSchema("index summaries", schema, name); err != nil {
		return nil, err
	}
	ref := qualifiedName(schema, name)
	rows, err := d.query(ctx, indexSummarySelect, ref)
	indexes, err := scanRows(rows, err, fmt.Sprintf("list indexes for %s in %q", ref, d.Name), func(scan func(...any) error) (*IndexSummary, error) {
		idx := &IndexSummary{}
		var typeDesc string
		var filter, keys, included sql.NullString
		if err := scan(&idx.Name, &typeDesc, &idx.IsUnique, &idx.IsDisabled, &idx.IsHypothetical, &filter, &keys, &included); err != nil {
			return nil, err
		}
		idx.Type = indexTypeFromDesc(typeDesc)
		idx.FilterDefinition, idx.IsFilterHidden = filter.String, !filter.Valid
		var err error
		if idx.KeyColumns, err = decodeJSONList(keys); err != nil {
			return nil, err
		}
		idx.IncludedColumns, err = decodeJSONList(included)
		return idx, err
	})
	if err != nil || len(indexes) > 0 {
		return indexes, err
	}
	return nil, d.requireSummaryObject(ctx, ref, "table or view")
}

// requireSummaryObject tells an object without rows from one OBJECT_ID cannot
// resolve. The summary reads filter on OBJECT_ID(@p1), so a dropped or
// invisible object would otherwise read as one without indexes or keys.
func (d *Database) requireSummaryObject(ctx context.Context, ref, kind string) error {
	var exists bool
	err := d.queryRow(ctx, func(row *sql.Row) error { return row.Scan(&exists) },
		`SELECT CAST(CASE WHEN OBJECT_ID(@p1) IS NULL THEN 0 ELSE 1 END AS bit)`, ref)
	if err != nil {
		return fmt.Errorf("gosmo: find %s %s in %q: %w", kind, ref, d.Name, err)
	}
	if !exists {
		return notFoundf("gosmo: %s %s not found in %q", kind, ref, d.Name)
	}
	return nil
}

var indexSummaryKeys = jsonList("c.name", `
        FROM   sys.index_columns ic
        JOIN   sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
        WHERE  ic.object_id = i.object_id AND ic.index_id = i.index_id
          AND  ic.is_included_column = 0
          AND  NOT (ic.key_ordinal = 0 AND ic.partition_ordinal > 0)`,
	"ic.key_ordinal, ic.index_column_id")

var indexSummarySelect = `
SELECT i.name, i.type_desc, i.is_unique, i.is_disabled, i.is_hypothetical,
       CASE WHEN i.has_filter = 1 AND i.filter_definition IS NULL THEN NULL ELSE ISNULL(i.filter_definition, '') END,
       ` + indexSummaryKeys + `,
       ` + jsonList("c.name", `
        FROM   sys.index_columns ic
        JOIN   sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
        WHERE  ic.object_id = i.object_id AND ic.index_id = i.index_id
          AND  ic.is_included_column = 1`, "ic.key_ordinal, ic.index_column_id") + `
FROM   sys.indexes i
WHERE  i.object_id = OBJECT_ID(@p1) AND i.type > 0
ORDER  BY i.index_id`

// KeyKind identifies a primary key, unique constraint, or foreign key.
type KeyKind string

const (
	KeyKindPrimaryKey KeyKind = "PRIMARY_KEY_CONSTRAINT"
	KeyKindUnique     KeyKind = "UNIQUE_CONSTRAINT"
	KeyKindForeignKey KeyKind = "FOREIGN_KEY_CONSTRAINT"
)

// KeySummary describes a key constraint and its columns in key order.
type KeySummary struct {
	Name             string
	Kind             KeyKind
	IsDisabled       bool
	Columns          []string
	ReferencedSchema string
	ReferencedTable  string
}

// KeySummaries lists primary and unique keys by index ID, then foreign keys
// by name. A table that is missing or not visible is ErrNotFound, as with
// TableByName.
func (d *Database) KeySummaries(ctx context.Context, schema, name string) ([]*KeySummary, error) {
	if err := requireSchema("key summaries", schema, name); err != nil {
		return nil, err
	}
	ref := qualifiedName(schema, name)
	var keys []*KeySummary
	if d.server.IsFabricDW() {
		// Warehouse does not support FOR JSON inside the UNION branches, so
		// each branch is its own query.
		for _, q := range []string{keyIndexBranch + "\nORDER  BY i.index_id", keyForeignBranch + "\nORDER  BY fk.name"} {
			part, err := d.readKeySummaries(ctx, q, ref, true)
			if err != nil {
				return nil, err
			}
			keys = append(keys, part...)
		}
	} else {
		var err error
		if keys, err = d.readKeySummaries(ctx, keySummarySelect, ref, false); err != nil {
			return nil, err
		}
	}
	if len(keys) > 0 {
		return keys, nil
	}
	return nil, d.requireSummaryObject(ctx, ref, "table")
}

// readKeySummaries scans one key query. withOrder is a branch read on its
// own, which also returns its grp and ord sort columns.
func (d *Database) readKeySummaries(ctx context.Context, q, ref string, withOrder bool) ([]*KeySummary, error) {
	rows, err := d.query(ctx, q, ref)
	return scanRows(rows, err, fmt.Sprintf("list keys for %s in %q", ref, d.Name), func(scan func(...any) error) (*KeySummary, error) {
		k := &KeySummary{}
		var columns, refSchema, refTable sql.NullString
		dest := []any{&k.Name, &k.Kind, &k.IsDisabled, &columns, &refSchema, &refTable}
		if withOrder {
			var grp, ord int
			dest = append(dest, &grp, &ord)
		}
		if err := scan(dest...); err != nil {
			return nil, err
		}
		k.ReferencedSchema, k.ReferencedTable = refSchema.String, refTable.String
		var err error
		k.Columns, err = decodeJSONList(columns)
		return k, err
	})
}

// keyIndexBranch reads the primary key and unique constraints.
var keyIndexBranch = `
SELECT i.name, CASE WHEN i.is_primary_key = 1 THEN N'` + string(KeyKindPrimaryKey) + `' ELSE N'` + string(KeyKindUnique) + `' END AS kind,
       i.is_disabled, ` + indexSummaryKeys + ` AS cols,
       CAST(NULL AS sysname) AS ref_schema, CAST(NULL AS sysname) AS ref_table, 0 AS grp, i.index_id AS ord
FROM   sys.indexes i
WHERE  i.object_id = OBJECT_ID(@p1) AND (i.is_primary_key = 1 OR i.is_unique_constraint = 1)`

// keyForeignBranch reads the foreign keys.
var keyForeignBranch = `
SELECT fk.name, N'` + string(KeyKindForeignKey) + `', fk.is_disabled, ` + jsonList("c.name", `
        FROM   sys.foreign_key_columns fkc
        JOIN   sys.columns c ON c.object_id = fkc.parent_object_id AND c.column_id = fkc.parent_column_id
        WHERE  fkc.constraint_object_id = fk.object_id`, "fkc.constraint_column_id") + `,
       SCHEMA_NAME(rt.schema_id), rt.name, 1, 0
FROM   sys.foreign_keys fk
LEFT   JOIN sys.tables rt ON rt.object_id = fk.referenced_object_id
WHERE  fk.parent_object_id = OBJECT_ID(@p1)`

var keySummarySelect = `
SELECT name, kind, is_disabled, cols, ref_schema, ref_table
FROM (` + keyIndexBranch + `
UNION  ALL` + keyForeignBranch + `
) AS keys_by_kind
ORDER  BY grp, ord, name`
