package gosmo

import (
	"context"
	"fmt"
	"strings"
)

// ============================================================
// ServerScripter — server-level principals
// ============================================================

// ServerScripter generates T-SQL scripts for server-level objects, the ones
// that belong to no database: logins and server roles. Scripter's objects all
// live inside a Database, which is why these are not on it.
type ServerScripter struct {
	server *Server
	opts   ScriptOptions
}

// Server returns the server the scripter scripts.
func (sc *ServerScripter) Server() *Server { return sc.server }

// NewServerScripter creates a ServerScripter for the given server.
func NewServerScripter(s *Server, opts ScriptOptions) *ServerScripter {
	return &ServerScripter{server: s, opts: opts}
}

// ScriptLogin generates the CREATE (or DROP) script for one login, followed
// by the ALTER SERVER ROLE … ADD MEMBER that restores each of its server role
// memberships, each in its own batch after any DISABLE, as SSMS's Script
// Login as CREATE writes them. Without them a replayed login has fewer rights
// than the one scripted.
//
// A certificate- or asymmetric-key-mapped login needs one more read than the
// others: the object it maps to is named in master, not in the login's own
// row. ResolveMapping is a no-op for every other type.
func (sc *ServerScripter) ScriptLogin(ctx context.Context, name string) (string, error) {
	l, err := sc.server.LoginByName(ctx, name)
	if err != nil {
		return "", err
	}
	if err := l.ResolveMapping(ctx); err != nil {
		return "", err
	}
	script := buildLoginScript(l, sc.opts)
	if sc.opts.verb() == ScriptDrop {
		return script, nil
	}
	roles, err := l.serverRoles(ctx)
	if err != nil {
		return "", err
	}
	return script + loginRoleMemberships(l.Name, roles), nil
}

// serverRoles lists the server roles l is a direct member of, by name.
// public is not one: every login is in it implicitly, and it has no row.
func (l *Login) serverRoles(ctx context.Context) ([]string, error) {
	const q = `
SELECT r.name
FROM   sys.server_role_members rm
JOIN   sys.server_principals r ON r.principal_id = rm.role_principal_id
JOIN   sys.server_principals m ON m.principal_id = rm.member_principal_id
WHERE  m.name = @p1
ORDER  BY r.name`
	rows, err := l.server.query(ctx, q, l.Name)
	return scanRows(rows, err, fmt.Sprintf("server roles of login %q", l.Name), func(scan func(...any) error) (string, error) {
		var n string
		err := scan(&n)
		return n, err
	})
}

// loginRoleMemberships renders one ALTER SERVER ROLE … ADD MEMBER per role,
// each its own batch. public is skipped should it ever be listed: ADD MEMBER
// to it is refused.
func loginRoleMemberships(login string, roles []string) string {
	var sb strings.Builder
	for _, r := range roles {
		if r == "public" {
			continue
		}
		fmt.Fprintf(&sb, "ALTER SERVER ROLE %s ADD MEMBER %s;\nGO\n", QuoteName(r), QuoteName(login))
	}
	return sb.String()
}

// buildLoginScript assembles one login's script.
//
// Only a SQL or Windows login can carry DEFAULT_DATABASE or DEFAULT_LANGUAGE
// in CREATE LOGIN; FROM EXTERNAL PROVIDER takes no WITH option list, so an
// external login's go out as a following ALTER LOGIN. A certificate- or
// asymmetric-key-mapped login gets neither: SQL Server refuses DEFAULT_DATABASE
// (and DEFAULT_LANGUAGE is a syntax error, 2026-09-24) for those in
// CREATE *and* ALTER ("Cannot use the parameter DEFAULT_DATABASE for a
// certificate or asymmetric key login", verified live), while still reporting
// one in sys.server_principals — so scripting the value back is a script that
// fails on the login it came from.
//
// A SQL login's password is stored only as a hash and is not scripted, so the
// statement carries a placeholder for the operator to fill in. Its SID is,
// and that is not decoration: a login recreated on another server with a
// fresh SID leaves every database user that was mapped to it orphaned, which
// is the main reason to script a login at all. SID is a SQL-login clause
// only — a Windows or external login's SID comes from the directory, and
// naming one is a syntax error.
//
// Note DROP LOGIN has no IF EXISTS form — unlike DROP USER or DROP ROLE — so
// the drop is guarded by SUSER_ID instead.
func buildLoginScript(l *Login, opts ScriptOptions) string {
	drop := fmt.Sprintf("IF SUSER_ID(%s) IS NOT NULL\n    DROP LOGIN %s;\nGO\n",
		QuoteLiteral(l.Name), QuoteName(l.Name))
	guard := fmt.Sprintf("IF SUSER_ID(%s) IS NULL\n", QuoteLiteral(l.Name))
	return opts.envelope(drop, guard, func(sb *strings.Builder) {
		stmt := "CREATE LOGIN " + QuoteName(l.Name)

		// withOpen tracks whether the WITH keyword has already been emitted, so
		// the next clause knows to continue the list with a comma. Read from the
		// branch taken, never sniffed back out of stmt with strings.Contains: a
		// login legitimately named [svc WITH rights] made a Windows login's
		// DEFAULT_DATABASE continue a WITH list that was never opened.
		withOpen := false
		// takesWithOptions is the other half of the same rule: CREATE LOGIN's
		// WITH list exists for SQL and Windows logins only, so DEFAULT_DATABASE
		// goes out as an ALTER for the rest rather than as a clause that does
		// not parse.
		takesWithOptions := true
		// alterDefaultDB is the third state: the login takes a default database
		// and language, but only through a separate ALTER LOGIN.
		alterDefaultDB := false
		switch l.LoginType {
		case PrincipalWindowsLogin, PrincipalWindowsGroup:
			stmt += " FROM WINDOWS"
		case PrincipalExternalLogin, PrincipalExternalGroup:
			stmt += " FROM EXTERNAL PROVIDER"
			takesWithOptions = false
			alterDefaultDB = true
		case PrincipalCertificateMappedLogin:
			stmt += " FROM CERTIFICATE " + mappedObjectName(l.MappedObject, "certificate")
			takesWithOptions = false
		case PrincipalAsymmetricKeyMappedLogin:
			stmt += " FROM ASYMMETRIC KEY " + mappedObjectName(l.MappedObject, "asymmetric key")
			takesWithOptions = false
		default:
			stmt += " WITH PASSWORD = N'<password, sysname, >'"
			withOpen = true
			if len(l.SID) > 0 {
				stmt += ", SID = " + binaryLiteral(l.SID)
			}
		}
		// with continues the WITH list, opening it first if no branch has.
		with := func(clause string) {
			if withOpen {
				stmt += ", "
			} else {
				stmt += " WITH "
				withOpen = true
			}
			stmt += clause
		}
		var altered []string
		for _, opt := range []struct{ value, clause string }{
			{l.DefaultDatabase, "DEFAULT_DATABASE = "},
			{l.DefaultLanguage, "DEFAULT_LANGUAGE = "},
		} {
			switch {
			case opt.value == "":
			case takesWithOptions:
				with(opt.clause + QuoteName(opt.value))
			case alterDefaultDB:
				altered = append(altered, opt.clause+QuoteName(opt.value))
			}
		}
		if l.IsSQLLogin() {
			// Both always written, as SSMS does: CHECK_POLICY defaults to ON, so a
			// login created with it OFF came back enforcing a policy its
			// placeholder password then has to pass.
			with("CHECK_EXPIRATION = " + onOff(l.IsExpirationChecked))
			with("CHECK_POLICY = " + onOff(l.IsPolicyChecked))
		}
		fmt.Fprintf(sb, "%s;\nGO\n", stmt)
		if len(altered) > 0 {
			fmt.Fprintf(sb, "ALTER LOGIN %s WITH %s;\nGO\n",
				QuoteName(l.Name), strings.Join(altered, ", "))
		}
		if l.IsDisabled {
			fmt.Fprintf(sb, "ALTER LOGIN %s DISABLE;\nGO\n", QuoteName(l.Name))
		}
	})
}

// mappedObjectName renders the certificate or asymmetric key a mapped login
// or user points at. ResolveMapping leaves MappedObject empty when the object has
// been dropped or the caller never resolved it, and a script that silently
// named nothing would not parse — an SSMS-style placeholder says what the
// operator has to fill in.
func mappedObjectName(name, kind string) string {
	if name == "" {
		return fmt.Sprintf("[<%s name, sysname, >]", kind)
	}
	return QuoteName(name)
}

// ScriptServerRole generates the CREATE (or DROP) script for one server role,
// including the ALTER SERVER ROLE statements that restore its membership.
// A role whose owner the login cannot see fails CREATE and DROP AND CREATE
// with ErrDefinitionHidden: without AUTHORIZATION the role would belong to
// whoever replays the script. DROP is still scripted. A member the login
// cannot see has no name to script, so CREATE and DROP AND CREATE open with a
// comment saying how many are missing.
func (sc *ServerScripter) ScriptServerRole(ctx context.Context, name string) (string, error) {
	r, err := sc.server.ServerRoleByName(ctx, name)
	if err != nil {
		return "", err
	}
	if err := hiddenOwnerRefusal("server role "+QuoteName(r.Name), r.Owner, sc.opts.verb()); err != nil {
		return "", err
	}
	script := buildServerRoleScript(r, sc.opts)
	if sc.opts.verb() == ScriptDrop {
		return script, nil
	}
	hidden, err := r.hiddenMembers(ctx)
	if err != nil {
		return "", err
	}
	return hiddenMembersNote("server role", hidden) + script, nil
}

// hiddenMembers counts r's direct members the login cannot see.
// sys.server_role_members has a row for each of them, but
// sys.server_principals hides the principal, so Members leaves them out.
func (r *ServerRole) hiddenMembers(ctx context.Context) (int, error) {
	const q = `
SELECT COUNT(*)
FROM   sys.server_role_members rm
LEFT   JOIN sys.server_principals m ON m.principal_id = rm.member_principal_id
WHERE  rm.role_principal_id = @p1 AND m.principal_id IS NULL`
	var n int
	if err := r.server.queryRowScan(ctx, q, []any{r.ID}, &n); err != nil {
		return 0, fmt.Errorf("gosmo: hidden members of server role %q: %w", r.Name, err)
	}
	return n, nil
}

// hiddenMembersNote is the comment for n members of a role of the given kind
// ("server role", "database role") that hiddenMembers counted, "" for none.
func hiddenMembersNote(kind string, n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return fmt.Sprintf("-- 1 member of this %s is not visible to this login: its ADD MEMBER is not scripted.\n", kind)
	}
	return fmt.Sprintf("-- %d members of this %s are not visible to this login: their ADD MEMBER is not scripted.\n", n, kind)
}

// buildServerRoleScript assembles one server role's script. DROP SERVER ROLE
// has no IF EXISTS form, so the drop is guarded the same way a login's is.
func buildServerRoleScript(r *ServerRole, opts ScriptOptions) string {
	drop := fmt.Sprintf("IF SUSER_ID(%s) IS NOT NULL\n    DROP SERVER ROLE %s;\nGO\n",
		QuoteLiteral(r.Name), QuoteName(r.Name))
	guard := fmt.Sprintf("IF SUSER_ID(%s) IS NULL\n", QuoteLiteral(r.Name))
	return opts.envelope(drop, guard, func(sb *strings.Builder) {
		fmt.Fprintf(sb, "CREATE SERVER ROLE %s", QuoteName(r.Name))
		if r.Owner != "" {
			fmt.Fprintf(sb, " AUTHORIZATION %s", QuoteName(r.Owner))
		}
		sb.WriteString(";\nGO\n")
		for _, m := range r.Members {
			fmt.Fprintf(sb, "ALTER SERVER ROLE %s ADD MEMBER %s;\nGO\n", QuoteName(r.Name), QuoteName(m))
		}
	})
}

// ScriptCredential generates the CREATE (or DROP) script for one server-level
// credential.
func (sc *ServerScripter) ScriptCredential(ctx context.Context, name string) (string, error) {
	c, err := sc.server.CredentialByName(ctx, name)
	if err != nil {
		return "", err
	}
	return buildCredentialScript(c, sc.opts), nil
}

// ScriptBackupDevice generates the CREATE (or DROP) script for one logical
// backup device.
func (sc *ServerScripter) ScriptBackupDevice(ctx context.Context, name string) (string, error) {
	d, err := sc.server.BackupDeviceByName(ctx, name)
	if err != nil {
		return "", err
	}
	return buildBackupDeviceScript(d, sc.opts), nil
}

// buildBackupDeviceScript assembles one backup device's script.
//
// sp_dropdevice has no IF EXISTS of its own, so the drop is guarded with a
// sys.backup_devices lookup the way a credential's is. The device's type_desc
// is the catalog's spelling ("VIRTUAL_DEVICE"), not the keyword
// sp_addumpdevice takes, so it is mapped back — a script emitting
// @devtype = N'VIRTUAL_DEVICE' is one the server refuses.
func buildBackupDeviceScript(d *BackupDevice, opts ScriptOptions) string {
	drop := fmt.Sprintf("IF EXISTS (SELECT 1 FROM sys.backup_devices WHERE name = %s)\n    EXEC sp_dropdevice @logicalname = %s;\nGO\n",
		QuoteLiteral(d.Name), QuoteLiteral(d.Name))
	guard := fmt.Sprintf("IF NOT EXISTS (SELECT 1 FROM sys.backup_devices WHERE name = %s)\n",
		QuoteLiteral(d.Name))
	return opts.envelope(drop, guard, func(sb *strings.Builder) {
		fmt.Fprintf(sb, "EXEC sp_addumpdevice @devtype = %s, @logicalname = %s, @physicalname = %s;\nGO\n",
			QuoteLiteral(string(backupDeviceKeyword(d.Type))), QuoteLiteral(d.Name), QuoteLiteral(d.PhysicalName))
	})
}

// ScriptServerTrigger generates the CREATE (or DROP) script for one
// server-scope DDL or logon trigger.
func (sc *ServerScripter) ScriptServerTrigger(ctx context.Context, name string) (string, error) {
	t, err := sc.server.ServerTriggerByName(ctx, name)
	if err != nil {
		return "", err
	}
	if t.Definition == "" && sc.opts.verb() != ScriptDrop {
		// As ScriptDatabaseTrigger: a CLR trigger's CREATE is rebuilt from
		// the catalog, into this call's own read.
		def, err := sc.server.clrServerTrigger(ctx, name)
		if err != nil {
			return "", fmt.Errorf("gosmo: script server trigger %q: %w", name, err)
		}
		t.Definition = def
	}
	return buildServerTriggerScript(t, sc.opts)
}

// buildServerTriggerScript assembles one server trigger's script from the
// definition sys.server_sql_modules stores, through buildDDLTriggerScript.
func buildServerTriggerScript(t *ServerTrigger, opts ScriptOptions) (string, error) {
	return buildDDLTriggerScript(ddlTriggerScript{kind: "server", scope: "ALL SERVER", name: t.Name, definition: t.Definition,
		isCLR: t.IsCLR, ansiNulls: t.UsesANSINulls, quotedIdentifier: t.UsesQuotedIdentifier, enabled: t.IsEnabled}, opts)
}

// ScriptEndpoint generates the CREATE (or DROP) script for one endpoint.
//
// A built-in endpoint is refused with ErrSystemEndpoint: neither half of its
// script would run, since it can be neither dropped nor created.
func (sc *ServerScripter) ScriptEndpoint(ctx context.Context, name string) (string, error) {
	e, err := sc.server.EndpointByName(ctx, name)
	if err != nil {
		return "", err
	}
	if e.IsSystem {
		return "", fmt.Errorf("gosmo: script endpoint %q: %w", e.Name, ErrSystemEndpoint)
	}

	drop := fmt.Sprintf("IF EXISTS (SELECT 1 FROM sys.endpoints WHERE name = %s)\n    DROP ENDPOINT %s;\nGO\n",
		QuoteLiteral(e.Name), QuoteName(e.Name))
	guard := fmt.Sprintf("IF NOT EXISTS (SELECT 1 FROM sys.endpoints WHERE name = %s)\n",
		QuoteLiteral(e.Name))
	return sc.opts.envelopeErr(drop, guard, func(sb *strings.Builder) error {
		payload, err := sc.endpointPayloadClause(ctx, e)
		if err != nil {
			return err
		}
		fmt.Fprintf(sb, "CREATE ENDPOINT %s", QuoteName(e.Name))
		if e.Owner != "" {
			fmt.Fprintf(sb, "\n    AUTHORIZATION %s", QuoteName(e.Owner))
		}
		if e.State != "" {
			fmt.Fprintf(sb, "\n    STATE = %s", scriptKeyword("endpoint state", e.State,
				EndpointStarted, EndpointStopped, EndpointDisabled))
		}
		fmt.Fprintf(sb, "\n    AS TCP (LISTENER_PORT = %d, LISTENER_IP = ALL)\n    FOR %s;\nGO\n", e.Port, payload)
		return nil
	})
}

// endpointPayloadClause builds the FOR <payload> half of CREATE ENDPOINT,
// reading the type-specific catalog view the payload needs.
//
// A payload this cannot reproduce is an error rather than an omitted clause:
// CREATE ENDPOINT requires one, so a script without it does not run, and a
// script with the wrong one creates a different endpoint than the original.
//
// One value is genuinely unrecoverable and is written as REQUIRED: the catalog
// records only is_encryption_enabled, which does not separate ENCRYPTION =
// REQUIRED from = SUPPORTED. SSMS's own script makes the same substitution.
func (sc *ServerScripter) endpointPayloadClause(ctx context.Context, e *Endpoint) (string, error) {
	switch e.Type {
	case "TSQL":
		return "TSQL ()", nil

	case "DATABASE_MIRRORING":
		d, err := e.MirroringDetail(ctx)
		if err != nil {
			return "", err
		}
		cert, err := e.mirroringCertificateName(ctx)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("DATABASE_MIRRORING (AUTHENTICATION = %s, ENCRYPTION = %s, ROLE = %s)",
			endpointAuthClause(d.ConnectionAuth, cert),
			endpointEncryptionClause(d.IsEncryptionEnabled, d.EncryptionAlgorithm),
			scriptKeyword("endpoint role", orElse(d.Role, "ALL"), "ALL", "PARTNER", "WITNESS")), nil

	case "SERVICE_BROKER":
		d, err := e.ServiceBrokerDetail(ctx)
		if err != nil {
			return "", err
		}
		forwarding := "DISABLED"
		if d.IsMessageForwardingEnabled {
			forwarding = "ENABLED"
		}
		return fmt.Sprintf("SERVICE_BROKER (AUTHENTICATION = %s, ENCRYPTION = %s, MESSAGE_FORWARDING = %s, MESSAGE_FORWARD_SIZE = %d)",
			endpointAuthClause(d.ConnectionAuth, d.CertificateName),
			endpointEncryptionClause(d.EncryptionAlgorithm != "" && d.EncryptionAlgorithm != "NONE", d.EncryptionAlgorithm),
			forwarding, d.MessageForwardingSize), nil

	default:
		return "", unsupportedf("gosmo: script endpoint %q: goSMO cannot script a %s endpoint", e.Name, orElse(e.Type, "typeless"))
	}
}

// endpointAuthClause turns a connection_auth_desc back into the AUTHENTICATION
// clause that produces it. The desc names the methods in the order the clause
// listed them ("NTLM, CERTIFICATE"), and each Windows method is spelled
// "WINDOWS <method>" in the clause but bare in the desc.
func endpointAuthClause(desc, certificate string) string {
	if desc == "" {
		return "WINDOWS NEGOTIATE"
	}
	parts := strings.Split(desc, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		switch p = strings.TrimSpace(p); p {
		case "":
		case "CERTIFICATE":
			if certificate == "" {
				// Naming no certificate would be a clause the server refuses,
				// which beats one that silently authenticates differently.
				out = append(out, "CERTIFICATE <certificate name>")
			} else {
				out = append(out, "CERTIFICATE "+QuoteName(certificate))
			}
		default:
			out = append(out, "WINDOWS "+scriptKeyword("Windows authentication method", p, "NTLM", "KERBEROS", "NEGOTIATE"))
		}
	}
	if len(out) == 0 {
		return "WINDOWS NEGOTIATE"
	}
	return strings.Join(out, " ")
}

// endpointEncryptionClause builds the ENCRYPTION clause. See
// endpointPayloadClause for why an enabled one is always REQUIRED.
func endpointEncryptionClause(enabled bool, algorithm string) string {
	if !enabled {
		return "DISABLED"
	}
	if algorithm == "" || algorithm == "NONE" {
		return "REQUIRED"
	}
	// The clause separates a mixed form with a space ("AES RC4"); accept the
	// desc's comma spelling too.
	alg := strings.Join(strings.Fields(strings.ReplaceAll(algorithm, ",", " ")), " ")
	if !endpointAlgorithms[strings.ToUpper(alg)] {
		return "REQUIRED ALGORITHM " + unrecognized("encryption algorithm")
	}
	return "REQUIRED ALGORITHM " + strings.ToUpper(alg)
}

// backupDeviceKeyword maps sys.backup_devices.type_desc to the keyword
// sp_addumpdevice takes.
func backupDeviceKeyword(typeDesc string) BackupDeviceType {
	switch strings.ToUpper(typeDesc) {
	case "TAPE":
		return BackupDeviceTape
	default:
		return BackupDeviceDisk
	}
}

// buildCredentialScript assembles one credential's script. DROP CREDENTIAL has
// no IF EXISTS form, so the drop is guarded with a sys.credentials lookup the
// way a server role's is guarded with SUSER_ID.
func buildCredentialScript(c *Credential, opts ScriptOptions) string {
	drop := fmt.Sprintf("IF EXISTS (SELECT 1 FROM sys.credentials WHERE name = %s)\n    DROP CREDENTIAL %s;\nGO\n",
		QuoteLiteral(c.Name), QuoteName(c.Name))
	return opts.envelope(drop, "", func(sb *strings.Builder) {
		sb.WriteString("/* The credential's secret cannot be read from the server. Replace the\n" +
			"   placeholder below, or remove the SECRET clause if it has none. */\n")
		if opts.IncludeIfNotExists {
			fmt.Fprintf(sb, "IF NOT EXISTS (SELECT 1 FROM sys.credentials WHERE name = %s)\n",
				QuoteLiteral(c.Name))
		}
		fmt.Fprintf(sb, "CREATE CREDENTIAL %s WITH IDENTITY = %s, SECRET = N'%s'",
			QuoteName(c.Name), QuoteLiteral(c.Identity), SecretPlaceholder)
		if c.CryptographicProvider != "" {
			fmt.Fprintf(sb, " FOR CRYPTOGRAPHIC PROVIDER %s", QuoteName(c.CryptographicProvider))
		}
		sb.WriteString(";\nGO\n")
	})
}

// ScriptServerAudit generates the CREATE (or DROP) script for one server audit.
func (sc *ServerScripter) ScriptServerAudit(ctx context.Context, name string) (string, error) {
	a, err := sc.server.ServerAuditByName(ctx, name)
	if err != nil {
		return "", err
	}
	return buildServerAuditScript(a, sc.opts), nil
}

// buildServerAuditScript assembles one server audit's script.
//
// Both halves are wrapped in BEGIN/END blocks rather than the bare one-statement
// guard the other server scripters use, because each half is two statements: the
// server refuses DROP SERVER AUDIT while the audit is enabled, so the drop has to
// disable it first, and an enabled audit has to be switched back on after the
// create. DROP SERVER AUDIT has no IF EXISTS form of its own, hence the catalog
// guard — the same shape as the credential's.
func buildServerAuditScript(a *ServerAudit, opts ScriptOptions) string {
	drop := fmt.Sprintf("IF EXISTS (SELECT 1 FROM sys.server_audits WHERE name = %s)\nBEGIN\n"+
		"    ALTER SERVER AUDIT %s WITH ( STATE = OFF );\n    DROP SERVER AUDIT %s;\nEND\nGO\n",
		QuoteLiteral(a.Name), QuoteName(a.Name), QuoteName(a.Name))
	return opts.envelope(drop, "", func(sb *strings.Builder) {

		spec := ServerAuditDefinition{
			Name:             a.Name,
			Type:             a.Type,
			QueueDelay:       a.QueueDelay,
			OnFailure:        a.OnFailure,
			Predicate:        a.Predicate,
			FilePath:         strings.TrimRight(a.LogFilePath, `\/`),
			MaxFileSize:      a.MaxFileSize,
			MaxRolloverFiles: a.MaxRolloverFiles,
			MaxFiles:         a.MaxFiles,
			ReserveDiskSpace: a.ReserveDiskSpace,
		}
		// The spec builder validates a caller-supplied spec; this one is built
		// from a row that already exists on the server, so the error cannot fire.
		create, _ := spec.createServerAuditStatement()

		if opts.IncludeIfNotExists {
			fmt.Fprintf(sb, "IF NOT EXISTS (SELECT 1 FROM sys.server_audits WHERE name = %s)\nBEGIN\n%s\nEND\nGO\n",
				QuoteLiteral(a.Name), create)
		} else {
			sb.WriteString(create)
			sb.WriteString("\nGO\n")
		}
		if a.IsEnabled {
			fmt.Fprintf(sb, "\nALTER SERVER AUDIT %s WITH ( STATE = ON );\nGO\n", QuoteName(a.Name))
		}
	})
}

// ScriptServerAuditSpecification generates the CREATE (or DROP) script for one
// server audit specification.
func (sc *ServerScripter) ScriptServerAuditSpecification(ctx context.Context, name string) (string, error) {
	spec, err := sc.server.ServerAuditSpecificationByName(ctx, name)
	if err != nil {
		return "", err
	}
	return buildServerAuditSpecificationScript(spec, sc.opts)
}

// buildServerAuditSpecificationScript assembles one specification's script.
//
// An orphaned specification — one whose audit has been dropped out from under
// it, which SQL Server allows — is refused rather than scripted with an empty
// FOR SERVER AUDIT clause, which would not parse.
func buildServerAuditSpecificationScript(s *ServerAuditSpecification, opts ScriptOptions) (string, error) {
	drop := fmt.Sprintf("IF EXISTS (SELECT 1 FROM sys.server_audit_specifications WHERE name = %s)\nBEGIN\n"+
		"    ALTER SERVER AUDIT SPECIFICATION %s WITH ( STATE = OFF );\n"+
		"    DROP SERVER AUDIT SPECIFICATION %s;\nEND\nGO\n",
		QuoteLiteral(s.Name), QuoteName(s.Name), QuoteName(s.Name))
	return opts.envelopeErr(drop, "", func(sb *strings.Builder) error {

		if s.AuditName == "" {
			return fmt.Errorf("gosmo: script server audit specification %q: it names no audit", s.Name)
		}
		create, err := CreateServerAuditSpecificationRequest{
			Name:         s.Name,
			AuditName:    s.AuditName,
			ActionGroups: s.ActionGroups,
			Enabled:      s.IsEnabled,
		}.createStatement()
		if err != nil {
			return fmt.Errorf("gosmo: script server audit specification %q: %w", s.Name, err)
		}

		if opts.IncludeIfNotExists {
			fmt.Fprintf(sb, "IF NOT EXISTS (SELECT 1 FROM sys.server_audit_specifications WHERE name = %s)\nBEGIN\n%s\nEND\nGO\n",
				QuoteLiteral(s.Name), create)
		} else {
			sb.WriteString(create)
			sb.WriteString("\nGO\n")
		}
		return nil
	})
}
