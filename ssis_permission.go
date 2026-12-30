package gosmo

import (
	"context"
	"database/sql"
	"fmt"
)

// ssis_permission.go covers the catalog's own permissions on folders,
// projects and environments. They are rows of SSISDB, not SQL Server's GRANT:
// a principal is a user or role of SSISDB, and sysadmin and ssis_admin are
// past all of them.

// SSISObjectType is the kind of a catalog object, in the catalog's codes.
type SSISObjectType int

const (
	SSISObjectFolder      SSISObjectType = 1
	SSISObjectProject     SSISObjectType = 2
	SSISObjectEnvironment SSISObjectType = 3
	SSISObjectOperation   SSISObjectType = 4
)

// SSISPermission is one of the catalog's permissions, in its codes. The ones
// from SSISCreateObjects up apply to a folder's contents.
type SSISPermission int

const (
	SSISRead                    SSISPermission = 1
	SSISModify                  SSISPermission = 2
	SSISExecute                 SSISPermission = 3
	SSISManagePermissions       SSISPermission = 4
	SSISCreateObjects           SSISPermission = 100
	SSISReadObjects             SSISPermission = 101
	SSISModifyObjects           SSISPermission = 102
	SSISExecuteObjects          SSISPermission = 103
	SSISManageObjectPermissions SSISPermission = 104
)

func (p SSISPermission) String() string {
	switch p {
	case SSISRead:
		return "Read"
	case SSISModify:
		return "Modify"
	case SSISExecute:
		return "Execute"
	case SSISManagePermissions:
		return "Manage Permissions"
	case SSISCreateObjects:
		return "Create Objects"
	case SSISReadObjects:
		return "Read Objects"
	case SSISModifyObjects:
		return "Modify Objects"
	case SSISExecuteObjects:
		return "Execute Objects"
	case SSISManageObjectPermissions:
		return "Manage Object Permissions"
	}
	return fmt.Sprintf("SSISPermission(%d)", int(p))
}

// SSISPermissions are the permissions the catalog accepts on t.
func SSISPermissions(t SSISObjectType) []SSISPermission {
	switch t {
	case SSISObjectFolder:
		return []SSISPermission{SSISRead, SSISModify, SSISManagePermissions, SSISCreateObjects, SSISReadObjects,
			SSISModifyObjects, SSISExecuteObjects, SSISManageObjectPermissions}
	case SSISObjectProject:
		return []SSISPermission{SSISRead, SSISModify, SSISExecute, SSISManagePermissions}
	case SSISObjectEnvironment, SSISObjectOperation:
		return []SSISPermission{SSISRead, SSISModify, SSISManagePermissions}
	}
	return nil
}

// SSISPermissionEntry is a permission granted or denied on one object itself:
// what its folder gives is not listed.
type SSISPermissionEntry struct {
	// Principal is a user or role of SSISDB, empty for one that was dropped.
	Principal     string
	PrincipalType string // sys.database_principals.type_desc
	Permission    SSISPermission
	Deny          bool
	Grantor       string
}

// ssisSecurable addresses an object for the permission procedures, which take
// ids: idQuery is the subquery that finds its.
type ssisSecurable struct {
	kind    SSISObjectType
	label   string
	idQuery string
}

func (f *SSISFolder) securable() ssisSecurable {
	return ssisSecurable{SSISObjectFolder, fmt.Sprintf("SSIS folder %q", f.Name),
		"(SELECT folder_id FROM catalog.folders WHERE name = " + QuoteLiteral(f.Name) + ")"}
}

func (p *SSISProject) securable() ssisSecurable {
	return ssisSecurable{SSISObjectProject, p.label(),
		"(SELECT p.project_id FROM catalog.projects p JOIN catalog.folders f ON f.folder_id = p.folder_id WHERE f.name = " +
			QuoteLiteral(p.folder.Name) + " AND p.name = " + QuoteLiteral(p.Name) + ")"}
}

func (e *SSISEnvironment) securable() ssisSecurable {
	return ssisSecurable{SSISObjectEnvironment, e.label(),
		"(SELECT e.environment_id FROM catalog.environments e JOIN catalog.folders f ON f.folder_id = e.folder_id WHERE f.name = " +
			QuoteLiteral(e.folder.Name) + " AND e.name = " + QuoteLiteral(e.Name) + ")"}
}

func (is IntegrationServices) permissions(ctx context.Context, o ssisSecurable) ([]SSISPermissionEntry, error) {
	rows, err := is.db().query(ctx, `
SELECT ISNULL(u.name, N''), ISNULL(u.type_desc, N''), x.permission_type, x.is_deny, ISNULL(g.name, N'')
FROM   catalog.explicit_object_permissions x
LEFT   JOIN sys.database_principals u ON u.principal_id = x.principal_id
LEFT   JOIN sys.database_principals g ON g.principal_id = x.grantor_id
WHERE  x.object_type = @p1 AND x.object_id = `+o.idQuery+`
ORDER  BY 1, x.permission_type`, int(o.kind))
	return scanRows(rows, err, "list permissions on "+o.label, func(scan func(...any) error) (SSISPermissionEntry, error) {
		var e SSISPermissionEntry
		return e, scan(&e.Principal, &e.PrincipalType, &e.Permission, &e.Deny, &e.Grantor)
	})
}

func (is IntegrationServices) applyPermission(ctx context.Context, o ssisSecurable, verb PermissionVerb, perm SSISPermission, principal string) error {
	what := fmt.Sprintf("apply a permission on %s", o.label)
	valid := false
	for _, p := range SSISPermissions(o.kind) {
		valid = valid || p == perm
	}
	if !valid {
		return invalidf("gosmo: %s: %s does not apply to it", what, perm)
	}
	var proc string
	switch verb {
	case VerbGrant:
		proc = "grant_permission"
	case VerbDeny:
		proc = "deny_permission"
	case VerbRevoke:
		proc = "revoke_permission"
	default:
		return invalidf("gosmo: %s: %q is not GRANT, DENY or REVOKE", what, string(verb))
	}
	c := &ssisCall{declare: []string{"DECLARE @object bigint = " + o.idQuery + ", @principal int = DATABASE_PRINCIPAL_ID(" + QuoteLiteral(principal) + ");"}}
	return is.exec(ctx, what, c.raw("@object_type", fmt.Sprint(int(o.kind))).raw("@object_id", "@object").
		raw("@principal_id", "@principal").raw("@permission_type", fmt.Sprint(int(perm))).render(proc))
}

// Permissions lists what is granted and denied on the folder itself.
func (f *SSISFolder) Permissions(ctx context.Context) ([]SSISPermissionEntry, error) {
	return f.is().permissions(ctx, f.securable())
}

// ApplyPermission grants, denies or revokes a permission on the folder, to a
// user or role of SSISDB. VerbRevoke removes a grant and a denial alike.
func (f *SSISFolder) ApplyPermission(ctx context.Context, verb PermissionVerb, perm SSISPermission, principal string) error {
	return f.is().applyPermission(ctx, f.securable(), verb, perm, principal)
}

// Permissions lists what is granted and denied on the project itself.
func (p *SSISProject) Permissions(ctx context.Context) ([]SSISPermissionEntry, error) {
	return p.is().permissions(ctx, p.securable())
}

// ApplyPermission is SSISFolder.ApplyPermission for the project.
func (p *SSISProject) ApplyPermission(ctx context.Context, verb PermissionVerb, perm SSISPermission, principal string) error {
	return p.is().applyPermission(ctx, p.securable(), verb, perm, principal)
}

// Permissions lists what is granted and denied on the environment itself.
func (e *SSISEnvironment) Permissions(ctx context.Context) ([]SSISPermissionEntry, error) {
	return e.is().permissions(ctx, e.securable())
}

// ApplyPermission is SSISFolder.ApplyPermission for the environment.
func (e *SSISEnvironment) ApplyPermission(ctx context.Context, verb PermissionVerb, perm SSISPermission, principal string) error {
	return e.is().applyPermission(ctx, e.securable(), verb, perm, principal)
}

// ============================================================
// Effective rights
// ============================================================

// SSISRights is what this login may do with one object, everything counted:
// its own permissions, its roles' and the folder's.
type SSISRights struct {
	Read, Modify, Execute, ManagePermissions, CreateObjects bool
}

func (is IntegrationServices) rights(ctx context.Context, o ssisSecurable) (SSISRights, error) {
	var r SSISRights
	var admin sql.NullBool
	has := func(p SSISPermission) string {
		return fmt.Sprintf("CAST(ISNULL(MAX(CASE WHEN x.permission_type = %d THEN 1 END), 0) AS bit)", int(p))
	}
	err := is.db().queryRowScan(ctx, `
SELECT CAST(CASE WHEN IS_MEMBER('ssis_admin') = 1 OR IS_SRVROLEMEMBER('sysadmin') = 1 THEN 1 ELSE 0 END AS bit),
       `+has(SSISRead)+`, `+has(SSISModify)+`, `+has(SSISExecute)+`, `+has(SSISManagePermissions)+`, `+has(SSISCreateObjects)+`
FROM   catalog.effective_object_permissions x
WHERE  x.object_type = @p1 AND x.object_id = `+o.idQuery, []any{int(o.kind)},
		&admin, &r.Read, &r.Modify, &r.Execute, &r.ManagePermissions, &r.CreateObjects)
	if err != nil {
		return SSISRights{}, fmt.Errorf("gosmo: read this login's rights on %s: %w", o.label, err)
	}
	if admin.Bool {
		return SSISRights{true, true, true, true, true}, nil
	}
	return r, nil
}

// Rights reads what this login may do with the folder. SSISAccess.SQLLogin
// still stands in front of every write.
func (f *SSISFolder) Rights(ctx context.Context) (SSISRights, error) {
	return f.is().rights(ctx, f.securable())
}

// Rights reads what this login may do with the project.
func (p *SSISProject) Rights(ctx context.Context) (SSISRights, error) {
	return p.is().rights(ctx, p.securable())
}

// Rights reads what this login may do with the environment.
func (e *SSISEnvironment) Rights(ctx context.Context) (SSISRights, error) {
	return e.is().rights(ctx, e.securable())
}
