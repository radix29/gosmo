package gosmo

import (
	"context"
	"database/sql"
	"fmt"
)

// EdgeConstraint is a graph edge table's CONNECTION constraint (SQL Server
// 2019+): the node-table pairs an edge may join, and what deleting a node
// does to the edges that reference it.
type EdgeConstraint struct {
	Name string
	// Schema and TableName are the edge table the constraint is on, set by
	// Table.ReferencingEdgeConstraints only; Table.EdgeConstraints and a
	// whole-database script's prefetch leave them empty.
	Schema    string
	TableName string
	Clauses   []EdgeConnection
	// DeleteAction is NO_ACTION or CASCADE.
	DeleteAction string
	IsDisabled   bool
	// IsNotTrusted is set when the server has not verified the constraint
	// against every existing edge — always for a disabled one, and for one
	// added WITH NOCHECK.
	IsNotTrusted bool
}

// EdgeConnection is one `from TO to` clause of an edge constraint.
type EdgeConnection struct {
	FromSchema, FromTable string
	ToSchema, ToTable     string
}

// edgeConstraintSelect reads edge constraints with their clauses aggregated
// per constraint — one query, not one per constraint — for the tables
// parent selects (a predicate on ec.parent_object_id), ordered by name;
// extra is appended to the SELECT list.
func edgeConstraintSelect(extra, parent string) string {
	return edgeConstraintSelectWhere(extra, "ec.parent_object_id "+parent) + `
ORDER  BY ec.name`
}

// edgeConstraintSelectWhere is the edge-constraint read with extra appended
// to the select list, where as its whole predicate, and no ORDER BY.
func edgeConstraintSelectWhere(extra, where string) string {
	return `
SELECT ec.name, ec.delete_referential_action_desc, ec.is_disabled, ec.is_not_trusted,
       (SELECT OBJECT_SCHEMA_NAME(ecc.from_object_id) AS fs, OBJECT_NAME(ecc.from_object_id) AS ft,
               OBJECT_SCHEMA_NAME(ecc.to_object_id) AS ts, OBJECT_NAME(ecc.to_object_id) AS tt
        FROM   sys.edge_constraint_clauses ecc
        WHERE  ecc.object_id = ec.object_id
        ORDER BY ecc.clause_number
        FOR JSON PATH)` + extra + `
FROM   sys.edge_constraints ec
WHERE  ` + where
}

// scanEdgeConstraint scans one row of edgeConstraintSelect.
func scanEdgeConstraint(scan func(...any) error, extra ...any) (*EdgeConstraint, error) {
	ec := &EdgeConstraint{}
	var clauses sql.NullString
	if err := scan(append([]any{&ec.Name, &ec.DeleteAction, &ec.IsDisabled, &ec.IsNotTrusted, &clauses}, extra...)...); err != nil {
		return nil, err
	}
	cs, err := decodeJSONRows[struct{ FS, FT, TS, TT string }](clauses)
	if err != nil {
		return nil, err
	}
	for _, c := range cs {
		ec.Clauses = append(ec.Clauses, EdgeConnection{c.FS, c.FT, c.TS, c.TT})
	}
	return ec, nil
}

// EdgeConstraints returns the edge constraints on the table — none for a
// table that is not an edge table.
//
// Edge constraints are SQL Server 2019 (15.x); graph tables are 2017. On
// 2017 an edge table can have none, and sys.edge_constraints does not exist
// to ask, so the answer there is an empty list rather than an error.
// https://learn.microsoft.com/sql/relational-databases/tables/graph-edge-constraints
func (t *Table) EdgeConstraints(ctx context.Context) ([]*EdgeConstraint, error) {
	if err := t.requireLoaded("list edge constraints for"); err != nil {
		return nil, err
	}
	if t.db.before(SQLServer2019) {
		return nil, nil
	}
	rows, err := t.db.query(ctx, edgeConstraintSelect("", "= @p1"), t.ObjectID)
	return scanRows(rows, err, fmt.Sprintf("list edge constraints for %s", t.FullName()), func(scan func(...any) error) (*EdgeConstraint, error) {
		return scanEdgeConstraint(scan)
	})
}

// ReferencingEdgeConstraints returns the edge constraints that name the
// table in a clause, as either the from or the to node table, ordered by the
// edge table, then the constraint's name. Each constraint's Schema and
// TableName name the edge table it is on.
//
// A constraint whose DeleteAction is CASCADE deletes, when a row of this
// table is deleted, every edge that references it, and the server counts
// none of them in the statement's rows affected. A disabled constraint
// (IsDisabled) does nothing. Only a node table can be named, so for any other
// table, and below SQL Server 2019 where edge constraints do not exist, the
// list is empty and complete.
//
// The list holds only constraints the login can see: sys.edge_constraints
// shows one only to a login with a permission on its edge table, while a
// CASCADE runs without one. complete reports whether the list is provably
// every constraint. Unlike ReferencingForeignKeys there is no
// TableHasForeignRef to prove a node table referenced by nothing, so for a
// node table complete holds only when the login sees every table in the
// database, under the rule ReferencingForeignKeys documents.
func (t *Table) ReferencingEdgeConstraints(ctx context.Context) (ecs []*EdgeConstraint, complete bool, err error) {
	if err := t.requireLoaded("list edge constraints referencing"); err != nil {
		return nil, false, err
	}
	if !t.IsNode || t.db.before(SQLServer2019) {
		return nil, true, nil
	}
	rows, err := t.db.query(ctx, edgeConstraintSelectWhere(", SCHEMA_NAME(ec.schema_id), OBJECT_NAME(ec.parent_object_id)", `ec.object_id IN (
	SELECT ecc.object_id FROM sys.edge_constraint_clauses ecc
	WHERE  ecc.from_object_id = @p1 OR ecc.to_object_id = @p1)`)+`
ORDER  BY SCHEMA_NAME(ec.schema_id), OBJECT_NAME(ec.parent_object_id), ec.name`, t.ObjectID)
	ecs, err = scanRows(rows, err, fmt.Sprintf("list edge constraints referencing %s", t.FullName()), func(scan func(...any) error) (*EdgeConstraint, error) {
		var schema, table string
		ec, err := scanEdgeConstraint(scan, &schema, &table)
		if err != nil {
			return nil, err
		}
		ec.Schema, ec.TableName = schema, table
		return ec, nil
	})
	if err != nil {
		return nil, false, err
	}
	var seesAll bool
	if err := t.db.queryRow(ctx, func(row *sql.Row) error { return row.Scan(&seesAll) },
		seesEveryTableProbe, t.ObjectID); err != nil {
		return nil, false, fmt.Errorf("gosmo: probe edge-constraint visibility for %s: %w", t.FullName(), err)
	}
	return ecs, seesAll, nil
}
