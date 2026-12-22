package gosmo

import (
	"context"
	"fmt"
	"slices"
)

// ============================================================
// Column-level permissions (GRANT SELECT (col) ON [s].[t] — SSMS's
// "Column Permissions..." button on a Securables page)
// ============================================================

// ColumnPermissionEntry is one GRANT/DENY entry recorded on a single column
// of a table, view or table-valued function — what sys.database_permissions stores as an
// OBJECT_OR_COLUMN row with a non-zero minor_id. Object-level entries
// (minor_id 0) are reported by Permissions instead, and the two are
// genuinely separate grants: a column DENY overrides an object GRANT.
type ColumnPermissionEntry struct {
	Principal     string
	PrincipalType PrincipalType // e.g. PrincipalDatabaseRole, PrincipalSQLUser
	Grantor       string
	Schema        string
	Object        string

	// ObjectType is what the column's parent is — one of the classes whose
	// HasColumns is true, as PrincipalSecurable.SecurableType reports it, so
	// a caller can key both against one securable identity. Every such class
	// carries column permissions and sys.database_permissions records them
	// identically, so without this a view's grants get mistaken for a
	// table's.
	ObjectType SecurableClass

	Column     string
	Permission ObjectPermission
	State      PermissionState // "GRANT", "GRANT_WITH_GRANT_OPTION", "DENY"
}

// columnPermissionNames allowlists the permissions SQL Server accepts on a
// column. It is much shorter than objectPermissionNames because most
// permissions have no column-level form — GRANT DELETE (col) fails with
// "Incorrect syntax near '('". See serverPermissionNames (server_security.go)
// for why an allowlist rather than quoting. A class accepts the names in
// both this and its own list (SecurableClass.ColumnPermissionNames): a
// multi-statement table function refuses UPDATE (col) as it refuses UPDATE.
var columnPermissionNames = map[ObjectPermission]bool{
	PermSelect: true, PermUpdate: true, PermReferences: true,
}

// ColumnPermissionNames returns every permission name GRANT/DENY/REVOKE
// accepts on a column of a table, sorted — the catalog a column-permissions
// grid enumerates, the way ObjectPermissionNames is the catalog for the whole
// object. SecurableClass.ColumnPermissionNames is the same for any class.
func ColumnPermissionNames() []string {
	names := make([]string, 0, len(columnPermissionNames))
	for name := range columnPermissionNames {
		names = append(names, string(name))
	}
	slices.Sort(names)
	return names
}

// columnPermissionSelect is the select list, the five joins and the
// class/minor_id predicate both column-permission reads share; each caller
// appends its own AND plus ORDER BY. A column entry is an OBJECT_OR_COLUMN
// row with a non-zero minor_id, which is the part neither caller varies.
// The principals are resolved as in permissionEntrySelect (GSMO-38).
const columnPermissionSelect = `
SELECT COALESCE(pr.name, USER_NAME(dp.grantee_principal_id), N''), ISNULL(pr.type_desc, N''),
       ISNULL(USER_NAME(dp.grantor_principal_id), N''), sch.name, obj.name, RTRIM(obj.type),
       col.name, dp.permission_name, dp.state_desc
FROM   sys.database_permissions dp
JOIN   sys.objects obj                 ON obj.object_id = dp.major_id
JOIN   sys.schemas sch                 ON sch.schema_id = obj.schema_id
JOIN   sys.columns col                 ON col.object_id = dp.major_id
                                      AND col.column_id = dp.minor_id
LEFT   JOIN sys.database_principals pr      ON pr.principal_id      = dp.grantee_principal_id
WHERE  dp.class_desc = 'OBJECT_OR_COLUMN' AND dp.minor_id > 0`

// ColumnPermissions returns every column-level GRANT/DENY entry recorded on
// schema.name, for all principals and all columns.
func (d *Database) ColumnPermissions(ctx context.Context, schema, name string) ([]*ColumnPermissionEntry, error) {
	if err := requireSchema("column permissions", schema, name); err != nil {
		return nil, err
	}
	const q = columnPermissionSelect + `
AND    dp.major_id = OBJECT_ID(@p1)
ORDER  BY pr.name, col.name, dp.permission_name`

	ref := qualifiedName(schema, name)
	return d.scanColumnPermissions(ctx, q, fmt.Sprintf("column permissions on %s in %q", ref, d.Name), ref)
}

// ColumnPermissionsForPrincipal returns every column-level GRANT/DENY entry
// principal holds anywhere in the database — the column-level counterpart of
// PermissionsForPrincipal, which reports object-, schema- and
// database-scoped entries and deliberately leaves column entries out (a
// Securables page lists securables, and a column is not one of them; SSMS
// puts them behind a per-securable "Column Permissions..." button).
func (d *Database) ColumnPermissionsForPrincipal(ctx context.Context, principal string) ([]*ColumnPermissionEntry, error) {
	const q = columnPermissionSelect + `
AND    pr.name = @p1
ORDER  BY sch.name, obj.name, col.name, dp.permission_name`

	return d.scanColumnPermissions(ctx, q,
		fmt.Sprintf("column permissions for principal %q in %q", principal, d.Name), principal)
}

// scanColumnPermissions runs one of the two column-permission queries above,
// which return identical column lists.
func (d *Database) scanColumnPermissions(ctx context.Context, q, what string, arg any) ([]*ColumnPermissionEntry, error) {
	rows, err := d.query(ctx, q, arg)
	return scanRows(rows, err, what, func(scan func(...any) error) (*ColumnPermissionEntry, error) {
		e := &ColumnPermissionEntry{}
		var perm, state, objType string
		if err := scan(&e.Principal, &e.PrincipalType, &e.Grantor,
			&e.Schema, &e.Object, &objType, &e.Column, &perm, &state); err != nil {
			return nil, err
		}
		e.ObjectType = objectSecurableClasses[objType]
		e.Permission = ObjectPermission(perm)
		e.State = PermissionState(state)
		return e, nil
	})
}
