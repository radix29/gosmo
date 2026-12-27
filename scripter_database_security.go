package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/radix29/gosmo/tsql"
)

// ============================================================
// Scripter — a database's whole security
// ============================================================

// ScriptDatabaseSecurity generates the T-SQL that recreates the database's
// security: its owner, roles, application roles, users, schemas and their
// owners, role memberships and explicit permissions — SSMS's "Script
// Database Security" shape, as one script.
//
// The script is the CREATE form whatever the options' Verb, and every
// statement is guarded or idempotent (IF DATABASE_PRINCIPAL_ID(…) IS NULL,
// IF SCHEMA_ID(…) IS NULL, ALTER AUTHORIZATION, ALTER ROLE … ADD MEMBER), so
// it can be replayed into a database that already holds part of it — the
// usual case after a restore onto another server. It names no database: it
// applies to the one it runs in, the owner's ALTER AUTHORIZATION included
// (DB_NAME()). DatabaseContext prefixes it for a reader.
//
// It leaves out what the server makes itself: public, dbo, guest,
// INFORMATION_SCHEMA and sys, the fixed roles, the ##MS_…## principals, the
// system schemas, and grants on system objects — though a grant to public or
// guest is kept, being a deliberate opening. Extended properties are not
// scripted.
//
// The order is the one replay needs. Roles are created owned by dbo —
// without AUTHORIZATION the owner would be whoever runs the script — and
// handed to their owner only once every principal exists; schemas likewise,
// after the users. Users are buildUserScript's forms (ScriptUser's), so an
// orphaned user carries its note. Contained users and application roles get
// a password placeholder that fails Windows complexity (no upper case, no
// digit), each marked "set the real password": their passwords cannot be
// read back. A permission on a class the script cannot name is listed as a
// comment rather than dropped, and so is how many members of a role the login
// cannot see.
func (sc *Scripter) ScriptDatabaseSecurity(ctx context.Context) (string, error) {
	sec, err := sc.readDatabaseSecurity(ctx)
	if err != nil {
		return "", err
	}
	if err := hiddenSecurityOwnersRefusal(sec); err != nil {
		return "", err
	}
	return buildDatabaseSecurityScript(sc.db.Name, sec), nil
}

func hiddenSecurityOwnersRefusal(sec *databaseSecurity) error {
	for _, r := range sec.roles {
		if !r.IsFixedRole && r.Name != "public" && !strings.HasPrefix(r.Name, "##") {
			if err := hiddenOwnerRefusal("database role "+QuoteName(r.Name), r.Owner, ScriptCreate); err != nil {
				return err
			}
		}
	}
	for _, s := range sec.schemas {
		if s.ID > 4 && s.ID < 16384 {
			if err := hiddenOwnerRefusal("schema "+QuoteName(s.Name), s.Owner, ScriptCreate); err != nil {
				return err
			}
		}
	}
	return nil
}

// readDatabaseSecurity reads everything ScriptDatabaseSecurity renders.
func (sc *Scripter) readDatabaseSecurity(ctx context.Context) (*databaseSecurity, error) {
	d := sc.db
	var sec databaseSecurity
	err := d.queryRow(ctx, func(row *sql.Row) error {
		var owner sql.NullString
		if err := row.Scan(&owner, &sec.ownerSID); err != nil {
			return err
		}
		sec.owner = owner.String
		return nil
	}, `SELECT SUSER_SNAME(owner_sid), owner_sid FROM sys.databases WHERE database_id = DB_ID()`)
	if err != nil {
		return nil, fmt.Errorf("gosmo: read the owner of %q: %w", d.Name, err)
	}
	if sec.roles, err = d.Roles(ctx); err != nil {
		return nil, err
	}
	if sec.hiddenMembers, err = d.hiddenRoleMembers(ctx); err != nil {
		return nil, err
	}
	if sec.appRoles, err = d.ApplicationRoles(ctx); err != nil {
		return nil, err
	}
	if sec.users, err = d.Users(ctx); err != nil {
		return nil, err
	}
	if sec.schemas, err = d.Schemas(ctx); err != nil {
		return nil, err
	}
	if sec.grants, err = d.securityGrants(ctx); err != nil {
		return nil, err
	}
	return &sec, nil
}

// hiddenRoleMembers counts, by role id, the direct members the login cannot
// see: DatabaseRole.hiddenMembers for every role at once.
func (d *Database) hiddenRoleMembers(ctx context.Context) (map[int]int, error) {
	const q = `
SELECT rm.role_principal_id, COUNT(*)
FROM   sys.database_role_members rm
LEFT   JOIN sys.database_principals m ON m.principal_id = rm.member_principal_id
WHERE  m.principal_id IS NULL
GROUP  BY rm.role_principal_id`
	counts := map[int]int{}
	rows, err := d.query(ctx, q)
	_, err = scanRows(rows, err, fmt.Sprintf("hidden role members in %q", d.Name), func(scan func(...any) error) (struct{}, error) {
		var id, n int
		if err := scan(&id, &n); err != nil {
			return struct{}{}, err
		}
		counts[id] = n
		return struct{}{}, nil
	})
	if err != nil {
		return nil, err
	}
	return counts, nil
}

// databaseSecurity is what ScriptDatabaseSecurity reads, unfiltered:
// buildDatabaseSecurityScript decides what is the server's own.
type databaseSecurity struct {
	owner    string // "" when the owner's login is not visible here
	ownerSID []byte
	roles    []*DatabaseRole
	appRoles []*ApplicationRole
	users    []*User
	schemas  []*Schema
	grants   []securityGrant

	// hiddenMembers counts, by role id, the members the login cannot see, which
	// roles leaves out.
	hiddenMembers map[int]int
}

// securityGrant is one explicit sys.database_permissions row with its
// securable resolved to its name parts. name is "" when the securable could
// not be resolved (a class not listed in securityGrantsQuery, or a row whose
// object is gone); kind is the grantee type of a class-4 (principal)
// securable. grantor is "" for dbo, so the statement takes the executing
// user's default, and otherwise names the principal the row records.
type securityGrant struct {
	grantee, grantor, state, permission string
	class                               int
	classDesc                           string
	majorID                             int
	kind, schema, name, column          string
}

// securityGrantsQuery reads every explicit permission but those to dbo,
// INFORMATION_SCHEMA, sys and the ##MS_…## principals, and those on system
// objects. Every name is collated to the database's: the Service Broker
// catalogs hold theirs in a binary collation, and the UNION would not
// resolve. The grantor is read too (GSMO-42), named by USER_NAME rather than
// a join so a grantor the caller cannot see costs no row; dbo reads as "".
const securityGrantsQuery = `
SELECT g.name, perm.state, perm.permission_name, perm.class, perm.class_desc, perm.major_id,
       s.kind, s.sch, s.name, s.col,
       CASE WHEN perm.grantor_principal_id = 1 THEN N''
            ELSE ISNULL(USER_NAME(perm.grantor_principal_id), N'') END
FROM   sys.database_permissions perm
JOIN   sys.database_principals g ON g.principal_id = perm.grantee_principal_id
OUTER  APPLY (
    SELECT CAST(NULL AS char(1)) AS kind,
           OBJECT_SCHEMA_NAME(perm.major_id) COLLATE DATABASE_DEFAULT AS sch,
           OBJECT_NAME(perm.major_id) COLLATE DATABASE_DEFAULT AS name,
           CASE WHEN perm.minor_id > 0 THEN COL_NAME(perm.major_id, perm.minor_id) END COLLATE DATABASE_DEFAULT AS col
    WHERE  perm.class = 1
    UNION ALL SELECT NULL, NULL, SCHEMA_NAME(perm.major_id) COLLATE DATABASE_DEFAULT, NULL WHERE perm.class = 3
    UNION ALL SELECT x.type, NULL, x.name COLLATE DATABASE_DEFAULT, NULL FROM sys.database_principals x WHERE perm.class = 4 AND x.principal_id = perm.major_id
    UNION ALL SELECT NULL, NULL, x.name COLLATE DATABASE_DEFAULT, NULL FROM sys.assemblies x WHERE perm.class = 5 AND x.assembly_id = perm.major_id
    UNION ALL SELECT NULL, SCHEMA_NAME(x.schema_id) COLLATE DATABASE_DEFAULT, x.name COLLATE DATABASE_DEFAULT, NULL FROM sys.types x WHERE perm.class = 6 AND x.user_type_id = perm.major_id
    UNION ALL SELECT NULL, SCHEMA_NAME(x.schema_id) COLLATE DATABASE_DEFAULT, x.name COLLATE DATABASE_DEFAULT, NULL FROM sys.xml_schema_collections x WHERE perm.class = 10 AND x.xml_collection_id = perm.major_id
    UNION ALL SELECT NULL, NULL, x.name COLLATE DATABASE_DEFAULT, NULL FROM sys.service_message_types x WHERE perm.class = 15 AND x.message_type_id = perm.major_id
    UNION ALL SELECT NULL, NULL, x.name COLLATE DATABASE_DEFAULT, NULL FROM sys.service_contracts x WHERE perm.class = 16 AND x.service_contract_id = perm.major_id
    UNION ALL SELECT NULL, NULL, x.name COLLATE DATABASE_DEFAULT, NULL FROM sys.services x WHERE perm.class = 17 AND x.service_id = perm.major_id
    UNION ALL SELECT NULL, NULL, x.name COLLATE DATABASE_DEFAULT, NULL FROM sys.remote_service_bindings x WHERE perm.class = 18 AND x.remote_service_binding_id = perm.major_id
    UNION ALL SELECT NULL, NULL, x.name COLLATE DATABASE_DEFAULT, NULL FROM sys.routes x WHERE perm.class = 19 AND x.route_id = perm.major_id
    UNION ALL SELECT NULL, NULL, x.name COLLATE DATABASE_DEFAULT, NULL FROM sys.fulltext_catalogs x WHERE perm.class = 23 AND x.fulltext_catalog_id = perm.major_id
    UNION ALL SELECT NULL, NULL, x.name COLLATE DATABASE_DEFAULT, NULL FROM sys.symmetric_keys x WHERE perm.class = 24 AND x.symmetric_key_id = perm.major_id
    UNION ALL SELECT NULL, NULL, x.name COLLATE DATABASE_DEFAULT, NULL FROM sys.certificates x WHERE perm.class = 25 AND x.certificate_id = perm.major_id
    UNION ALL SELECT NULL, NULL, x.name COLLATE DATABASE_DEFAULT, NULL FROM sys.asymmetric_keys x WHERE perm.class = 26 AND x.asymmetric_key_id = perm.major_id
    UNION ALL SELECT NULL, NULL, x.name COLLATE DATABASE_DEFAULT, NULL FROM sys.fulltext_stoplists x WHERE perm.class = 29 AND x.stoplist_id = perm.major_id
    UNION ALL SELECT NULL, NULL, x.name COLLATE DATABASE_DEFAULT, NULL FROM sys.registered_search_property_lists x WHERE perm.class = 31 AND x.property_list_id = perm.major_id
) s
WHERE  perm.grantee_principal_id NOT IN (1, 3, 4)
  AND  g.name NOT LIKE N'##%'
  AND  NOT (perm.class = 1 AND (perm.major_id < 0 OR OBJECTPROPERTY(perm.major_id, 'IsMSShipped') = 1))
ORDER  BY g.name, perm.class, s.sch, s.name, s.col, perm.permission_name`

// securityGrants reads securityGrantsQuery, in grant-chain order (see
// orderGrantChains).
func (d *Database) securityGrants(ctx context.Context) ([]securityGrant, error) {
	rows, err := d.query(ctx, securityGrantsQuery)
	grants, err := scanRows(rows, err, fmt.Sprintf("list permissions in %q", d.Name), func(scan func(...any) error) (securityGrant, error) {
		var g securityGrant
		var kind, schema, name, column sql.NullString
		if err := scan(&g.grantee, &g.state, &g.permission, &g.class, &g.classDesc, &g.majorID,
			&kind, &schema, &name, &column, &g.grantor); err != nil {
			return g, err
		}
		g.kind, g.schema, g.name, g.column = kind.String, schema.String, name.String, column.String
		return g, nil
	})
	if err != nil {
		return nil, err
	}
	orderGrantChains(grants)
	return grants, nil
}

// orderGrantChains stably moves every grant made under another principal's
// WITH GRANT OPTION after that grant, so a replay runs G's GRANT … WITH
// GRANT OPTION before the GRANT … AS [G] it enables. A grant whose grantor
// holds no such row here (dbo, an owner) keeps its place at depth 0.
func orderGrantChains(grants []securityGrant) {
	type key struct {
		class, majorID                        int
		column, permission, schema, name, who string
	}
	keyOf := func(g securityGrant, who string) key {
		return key{g.class, g.majorID, g.column, g.permission, g.schema, g.name, who}
	}
	withOption := map[key]int{}
	for i, g := range grants {
		if g.state == "W" {
			withOption[keyOf(g, g.grantee)] = i
		}
	}
	depth := make([]int, len(grants))
	for i := range grants {
		seen := map[int]bool{i: true}
		for j := i; grants[j].grantor != ""; {
			p, ok := withOption[keyOf(grants[j], grants[j].grantor)]
			if !ok || seen[p] {
				break
			}
			seen[p] = true
			depth[i]++
			j = p
		}
	}
	idx := make([]int, len(grants))
	for i := range idx {
		idx[i] = i
	}
	slices.SortStableFunc(idx, func(a, b int) int { return depth[a] - depth[b] })
	sorted := make([]securityGrant, len(grants))
	for i, j := range idx {
		sorted[i] = grants[j]
	}
	copy(grants, sorted)
}

// securablePrefixes is the ON clause's class keyword for each class whose
// securable a bare name (or schema.name) identifies.
var securablePrefixes = map[int]string{
	5: "ASSEMBLY", 6: "TYPE", 10: "XML SCHEMA COLLECTION",
	15: "MESSAGE TYPE", 16: "CONTRACT", 17: "SERVICE", 18: "REMOTE SERVICE BINDING", 19: "ROUTE",
	23: "FULLTEXT CATALOG", 24: "SYMMETRIC KEY", 25: "CERTIFICATE", 26: "ASYMMETRIC KEY",
	29: "FULLTEXT STOPLIST", 31: "SEARCH PROPERTY LIST",
}

// securable renders g's ON target — "" for the database itself — and
// whether it could.
func (g securityGrant) securable() (string, bool) {
	if g.class == 0 {
		return "", true
	}
	if g.name == "" {
		return "", false
	}
	switch g.class {
	case 1:
		on := "OBJECT::" + qualifiedName(g.schema, g.name)
		if g.column != "" {
			on += " (" + QuoteName(g.column) + ")"
		}
		return on, true
	case 3:
		return "SCHEMA::" + QuoteName(g.name), true
	case 4:
		switch g.kind {
		case "R":
			return "ROLE::" + QuoteName(g.name), true
		case "A":
			return "APPLICATION ROLE::" + QuoteName(g.name), true
		}
		return "USER::" + QuoteName(g.name), true
	}
	p, ok := securablePrefixes[g.class]
	if !ok {
		return "", false
	}
	if g.schema != "" {
		return p + "::" + qualifiedName(g.schema, g.name), true
	}
	return p + "::" + QuoteName(g.name), true
}

// objectKey is the objectKey of g's securable when a whole-database script
// creates it as an object (class 1), type (6) or XML schema collection (10),
// else "".
func (g securityGrant) objectKey() string {
	if g.name == "" {
		return ""
	}
	switch g.class {
	case 1:
		return objectKey('o', g.schema, g.name)
	case 6:
		return objectKey('t', g.schema, g.name)
	case 10:
		return objectKey('x', g.schema, g.name)
	}
	return ""
}

// grantScope is what a whole-database script (ScriptDatabaseObjectList)
// creates, for its permissions section.
type grantScope struct {
	// listed holds the objectKey of every object, type and XML schema
	// collection the script lists or its parent's CREATE TABLE creates;
	// missing holds those of them it leaves out.
	listed, missing map[string]bool
}

// leftOut reports a grant on a securable the script does not create, and
// that securable's name; never for a nil scope. The database, its schemas
// and principals are created by the principals block. Every other class —
// an assembly, a certificate or key, a Service Broker or full-text object —
// is outside a whole-database script, and so is an object it does not list
// (a queue, an external table, a CLR type): GRANT RECEIVE on a queue failed
// the replay with Msg 15151.
func (sc *grantScope) leftOut(g securityGrant) (string, bool) {
	if sc == nil {
		return "", false
	}
	switch g.class {
	case 0, 3, 4:
		return "", false
	case 1, 6, 10:
		k := g.objectKey()
		if k == "" || (sc.listed[k] && !sc.missing[k]) {
			return "", false
		}
		return k[2:], true
	}
	on, ok := g.securable()
	return on, ok // !ok: statement is a comment already
}

// statement renders g as its GRANT, DENY or REVOKE, or the comment listing
// one it cannot name.
func (g securityGrant) statement() string {
	verb, to := "GRANT", " TO "
	switch g.state {
	case "D":
		verb = "DENY"
	case "R":
		verb, to = "REVOKE", " FROM "
	}
	on, ok := g.securable()
	if !ok {
		return "-- not scripted: " + tsql.CommentSafe(fmt.Sprintf("%s %s on %s id %d%s%s",
			verb, g.permission, g.classDesc, g.majorID, strings.ToLower(to), QuoteName(g.grantee))) + "\n"
	}
	stmt := verb + " " + g.permission
	if on != "" {
		stmt += " ON " + on
	}
	stmt += to + QuoteName(g.grantee)
	if g.state == "W" {
		stmt += " WITH GRANT OPTION"
	}
	if g.grantor != "" {
		stmt += " AS " + QuoteName(g.grantor)
	}
	return stmt + ";\n"
}

// isServerPrincipal reports a principal the server makes itself: public (0),
// dbo, guest, INFORMATION_SCHEMA and sys (1–4), or a ##MS_…## one.
func isServerPrincipal(id int, name string) bool {
	return id <= 4 || strings.HasPrefix(name, "##")
}

// buildDatabaseSecurityScript assembles ScriptDatabaseSecurity's script for
// dbName (named in the header comment only) from what it read.
func buildDatabaseSecurityScript(dbName string, sec *databaseSecurity) string {
	head, tail := buildDatabaseSecurityParts(dbName, sec, nil)
	return head + tail
}

// buildDatabaseSecurityParts is buildDatabaseSecurityScript in two: the
// database owner, roles, users, schemas, ownership and role memberships, and
// the permissions section alone. A whole-database script puts the first
// before the objects and the second after, when every securable exists.
// A permission on a securable the script does not create (scope nil for a
// security-only script, which keeps them all) is a comment line instead: the
// replay would fail it (Msg 15151).
//
// With a scope, a user mapped to a certificate or asymmetric key is a
// comment too, as is every statement naming it — a schema's owner (the
// schema is created under dbo instead), a role's owner, a membership, a
// permission to it or on it: the script creates no certificate or key, so
// the CREATE USER would fail the replay and every statement after it naming
// the user. Without a scope (ScriptDatabaseSecurity, which replays into a
// database that may hold the certificate) the user is scripted.
func buildDatabaseSecurityParts(dbName string, sec *databaseSecurity, scope *grantScope) (principalsPart, permissionsPart string) {
	opts := ScriptOptions{IncludeIfNotExists: true}
	var sb strings.Builder
	fmt.Fprintf(&sb, "/* Security of database %s. Every password below is a placeholder: the\n"+
		"   server does not expose them. Set the real one on each line marked\n"+
		"   \"set the real password\" before running this. */\n",
		tsql.BlockCommentSafe(QuoteName(dbName)))

	section := func(title string) { fmt.Fprintf(&sb, "\n-- %s\n", title) }

	// unmapped is every certificate- or key-mapped user a scoped script
	// leaves out; notScripted writes stmt as the comment naming why.
	unmapped := map[string]bool{}
	if scope != nil {
		for _, u := range sec.users {
			if u.IsMapped() && !isServerPrincipal(u.ID, u.Name) {
				unmapped[u.Name] = true
			}
		}
	}
	notScripted := func(sb *strings.Builder, stmt, what string) {
		fmt.Fprintf(sb, "-- not scripted: %s\n", tsql.CommentSafe(stmt+": "+what+" is not scripted"))
	}
	userOn := func(name string) string { return "USER::" + QuoteName(name) }

	section("Database owner")
	if sec.owner == "" {
		fmt.Fprintf(&sb, "-- the owner's login is not visible here (SID %s)\n", binaryLiteral(sec.ownerSID))
	} else {
		fmt.Fprintf(&sb, "DECLARE @db nvarchar(300) = QUOTENAME(DB_NAME());\n"+
			"EXEC (N'ALTER AUTHORIZATION ON DATABASE::' + @db + N' TO %s;');\nGO\n",
			escapeSingle(QuoteName(sec.owner)))
	}

	// principals is every name a membership may name: a scripted role or user.
	principals := map[string]bool{}
	var roles []*DatabaseRole
	for _, r := range sec.roles {
		if !r.IsFixedRole && !isServerPrincipal(r.ID, r.Name) {
			roles = append(roles, r)
			principals[r.Name] = true
		}
	}
	section("Database roles")
	for _, r := range roles {
		sb.WriteString(buildDatabaseRoleScript(&DatabaseRole{Name: r.Name, Owner: "dbo"}, opts))
	}

	section("Application roles")
	for _, r := range sec.appRoles {
		sb.WriteString(buildApplicationRoleScript(r, opts))
	}

	section("Database users")
	for _, u := range sec.users {
		if isServerPrincipal(u.ID, u.Name) {
			continue
		}
		if unmapped[u.Name] {
			on, kind := "CERTIFICATE", "certificate"
			if u.UserType == PrincipalAsymmetricKeyMappedUser {
				on, kind = "ASYMMETRIC KEY", "asymmetric key"
			}
			obj := mappedObjectName(u.MappedObject, kind)
			notScripted(&sb, "CREATE USER "+QuoteName(u.Name)+" FROM "+on+" "+obj, on+"::"+obj)
			continue
		}
		principals[u.Name] = true
		s := buildUserScript(u, opts)
		if strings.EqualFold(u.AuthType, "DATABASE") {
			s = strings.Replace(s, ";\nGO\n", ";  -- set the real password\nGO\n", 1)
		}
		sb.WriteString(s)
	}

	var schemas []*Schema
	for _, s := range sec.schemas {
		if s.ID > 4 && s.ID < 16384 {
			schemas = append(schemas, s)
		}
	}
	section("Schemas")
	for _, s := range schemas {
		if unmapped[s.Owner] {
			c := *s
			c.Owner = ""
			s = &c
		}
		sb.WriteString(buildSchemaScript(s, opts))
	}

	// A schema that already existed keeps its owner through the guarded
	// CREATE above; this hands it over either way.
	section("Ownership")
	owned := false
	for _, s := range schemas {
		if s.Owner != "" {
			stmt := fmt.Sprintf("ALTER AUTHORIZATION ON SCHEMA::%s TO %s", QuoteName(s.Name), QuoteName(s.Owner))
			if unmapped[s.Owner] {
				notScripted(&sb, stmt, userOn(s.Owner))
				continue
			}
			sb.WriteString(stmt)
			sb.WriteString(";\n")
			owned = true
		}
	}
	for _, r := range roles {
		if r.Owner != "" && r.Owner != "dbo" {
			stmt := fmt.Sprintf("ALTER AUTHORIZATION ON ROLE::%s TO %s", QuoteName(r.Name), QuoteName(r.Owner))
			if unmapped[r.Owner] {
				notScripted(&sb, stmt, userOn(r.Owner))
				continue
			}
			sb.WriteString(stmt)
			sb.WriteString(";\n")
			owned = true
		}
	}
	if owned {
		sb.WriteString("GO\n")
	}

	section("Role memberships")
	members := false
	for _, r := range sec.roles {
		if strings.HasPrefix(r.Name, "##") {
			continue
		}
		sb.WriteString(hiddenMembersNote("database role, "+tsql.CommentSafe(QuoteName(r.Name))+",", sec.hiddenMembers[r.ID]))
		for _, m := range r.Members {
			if unmapped[m] {
				notScripted(&sb, fmt.Sprintf("ALTER ROLE %s ADD MEMBER %s", QuoteName(r.Name), QuoteName(m)), userOn(m))
				continue
			}
			if principals[m] {
				fmt.Fprintf(&sb, "ALTER ROLE %s ADD MEMBER %s;\n", QuoteName(r.Name), QuoteName(m))
				members = true
			}
		}
	}
	if members {
		sb.WriteString("GO\n")
	}

	principalsPart = sb.String()
	sb.Reset()
	section("Permissions")
	for _, g := range sec.grants {
		if unmapped[g.grantor] {
			// The script cannot create the grantor, so AS would fail the
			// replay; the grant is kept under the executing user instead.
			g.grantor = ""
		}
		what, out := scope.leftOut(g)
		switch {
		case out:
		case unmapped[g.grantee]:
			what, out = userOn(g.grantee), true
		case g.class == 4 && unmapped[g.name]:
			what, out = userOn(g.name), true
		}
		if out {
			notScripted(&sb, strings.TrimSuffix(g.statement(), ";\n"), what)
			continue
		}
		sb.WriteString(g.statement())
	}
	if len(sec.grants) > 0 {
		sb.WriteString("GO\n")
	}
	return principalsPart, sb.String()
}
