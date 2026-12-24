package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/radix29/gosmo/tsql"
)

// ============================================================
// Scripter — database principals (schema, user, role)
// ============================================================

func hiddenOwnerRefusal(what, owner string, verb ScriptVerb) error {
	if owner != "" || verb == ScriptDrop {
		return nil
	}
	return unsupportedf("gosmo: script %s: owner: %w; it needs permission to view the owning principal",
		what, ErrDefinitionHidden)
}

// ScriptSchema generates the CREATE (or DROP) script for one schema, with
// its extended properties (ScriptOptions.ExtendedProperties).
func (sc *Scripter) ScriptSchema(ctx context.Context, name string) (string, error) {
	s, err := sc.db.SchemaByName(ctx, name)
	if err != nil {
		return "", err
	}
	if err := hiddenOwnerRefusal("schema "+QuoteName(s.Name), s.Owner, sc.opts.verb()); err != nil {
		return "", err
	}
	props, err := sc.scriptExtendedPropertiesAt(ctx, 3, s.ID, ExtendedPropertyLevel{Level0Type: "SCHEMA", Level0Name: s.Name})
	if err != nil {
		return "", fmt.Errorf("gosmo: script schema %q: %w", s.Name, err)
	}
	return buildSchemaScript(s, sc.opts) + props, nil
}

// buildSchemaScript assembles one schema's script. CREATE SCHEMA has to be
// the first statement of its batch, so its existence guard is a dynamic EXEC
// rather than an IF wrapping the statement itself.
func buildSchemaScript(s *Schema, opts ScriptOptions) string {
	drop := fmt.Sprintf("DROP SCHEMA IF EXISTS %s;\nGO\n", QuoteName(s.Name))
	return opts.envelope(drop, "", func(sb *strings.Builder) {
		stmt := "CREATE SCHEMA " + QuoteName(s.Name)
		if s.Owner != "" {
			stmt += " AUTHORIZATION " + QuoteName(s.Owner)
		}
		if opts.IncludeIfNotExists {
			fmt.Fprintf(sb, "IF SCHEMA_ID(%s) IS NULL\n    EXEC(%s);\nGO\n",
				QuoteLiteral(s.Name), QuoteLiteral(stmt))
			return
		}
		fmt.Fprintf(sb, "%s;\nGO\n", stmt)
	})
}

// ScriptUser generates the CREATE (or DROP) script for one database user,
// with its extended properties (ScriptOptions.ExtendedProperties).
func (sc *Scripter) ScriptUser(ctx context.Context, name string) (string, error) {
	u, err := sc.db.UserByName(ctx, name)
	if err != nil {
		return "", err
	}
	return sc.withExtendedPropertiesAt(ctx, buildUserScript(u, sc.opts), fmt.Sprintf("user %q", u.Name),
		4, u.ID, ExtendedPropertyLevel{Level0Type: "USER", Level0Name: u.Name})
}

// buildUserScript assembles one database user's script.
//
// Which CREATE USER form applies is decided by UserType and AuthType, not by
// LoginName alone: a user created FOR LOGIN whose login was later dropped
// still reports AuthType "INSTANCE" with an empty LoginName, and scripting
// that as a contained user would silently produce a different kind of
// principal. A contained user's password is not in the catalog and cannot be
// scripted — the placeholder is left for the operator to fill in, exactly as
// SSMS does.
//
// A certificate- or asymmetric-key-mapped user goes first, ahead of
// LoginName: it shares its SID with any login mapped to the same object, and
// FOR LOGIN would then recreate it through a login it does not need. It takes
// no DEFAULT_SCHEMA — SQL Server refuses the clause for such a user (probed
// on 17, 2026-09-24).
//
// An orphaned user — made FOR LOGIN, its login since dropped — is scripted
// FOR LOGIN of its own name, the only candidate left, under a comment
// saying so (orphanedUserNote): replayed where a login of that name exists,
// the user silently maps to it, whoever it belongs to.
func buildUserScript(u *User, opts ScriptOptions) string {
	drop := fmt.Sprintf("DROP USER IF EXISTS %s;\nGO\n", QuoteName(u.Name))
	guard := fmt.Sprintf("IF DATABASE_PRINCIPAL_ID(%s) IS NULL\n", QuoteLiteral(u.Name))
	orphaned := isOrphanedUser(u)
	if orphaned {
		// The note goes ahead of the guard, which envelope would write first.
		guard = ""
	}
	return opts.envelope(drop, guard, func(sb *strings.Builder) {
		if orphaned {
			sb.WriteString(orphanedUserNote(u))
			if opts.IncludeIfNotExists {
				fmt.Fprintf(sb, "IF DATABASE_PRINCIPAL_ID(%s) IS NULL\n", QuoteLiteral(u.Name))
			}
		}
		stmt := "CREATE USER " + QuoteName(u.Name)
		// withOpen is buildLoginScript's flag, for its reason: sniffing " WITH "
		// back out of stmt matched a user named [x WITH y], and DEFAULT_SCHEMA
		// then continued a WITH list that was never opened.
		withOpen := false
		takesSchema := true
		switch {
		case u.UserType == PrincipalCertificateMappedUser:
			stmt += " FROM CERTIFICATE " + mappedUserObject(u, "certificate")
			takesSchema = false
		case u.UserType == PrincipalAsymmetricKeyMappedUser:
			stmt += " FROM ASYMMETRIC KEY " + mappedUserObject(u, "asymmetric key")
			takesSchema = false
		case strings.EqualFold(u.AuthType, "DATABASE"):
			stmt += " WITH PASSWORD = N'<password, sysname, >'"
			withOpen = true
		case strings.EqualFold(u.AuthType, "EXTERNAL"):
			stmt += " FROM EXTERNAL PROVIDER"
		case u.LoginName != "":
			stmt += " FOR LOGIN " + QuoteName(u.LoginName)
		case orphaned:
			// The login it was made for is gone, so its own name is the only
			// candidate left, and the note above says so rather than this
			// quietly turning it into a login-less user.
			stmt += " FOR LOGIN " + QuoteName(u.Name)
		case strings.EqualFold(u.AuthType, "WINDOWS"):
			// A Windows principal with no login: a contained database's Windows
			// user, which the bare statement creates. WITHOUT LOGIN would make a
			// SQL user nobody can connect as.
		default:
			stmt += " WITHOUT LOGIN"
		}
		if u.DefaultSchema != "" && takesSchema {
			if withOpen {
				stmt += ", DEFAULT_SCHEMA = " + QuoteName(u.DefaultSchema)
			} else {
				stmt += " WITH DEFAULT_SCHEMA = " + QuoteName(u.DefaultSchema)
			}
		}
		fmt.Fprintf(sb, "%s;\nGO\n", stmt)
	})
}

// isOrphanedUser reports a user created FOR LOGIN whose login is gone: it
// keeps AuthType INSTANCE with no login matching its SID. The case order is
// buildUserScript's, so a mapped user is never one.
func isOrphanedUser(u *User) bool {
	return u.UserType != PrincipalCertificateMappedUser && u.UserType != PrincipalAsymmetricKeyMappedUser &&
		u.LoginName == "" && strings.EqualFold(u.AuthType, "INSTANCE")
}

// orphanedUserNote is the comment ahead of an orphaned user's CREATE USER:
// what it is, its SID, and that FOR LOGIN names a login of the user's own
// name, which it never had.
func orphanedUserNote(u *User) string {
	sid := "unknown"
	if len(u.SID) > 0 {
		sid = binaryLiteral(u.SID)
	}
	return fmt.Sprintf("-- %s is orphaned: no login matches its SID %s.\n"+
		"-- FOR LOGIN below names a login of the user's own name, which it was not\n"+
		"-- created for; where one exists, the user maps to it, whoever it belongs to.\n"+
		"-- Name the intended login, or create the user WITHOUT LOGIN, before running this.\n",
		tsql.CommentSafe(QuoteName(u.Name)), sid)
}

// mappedUserObject is mappedObjectName for a user: the certificate or key it
// maps to, or an SSMS-style placeholder when that object is gone.
func mappedUserObject(u *User, kind string) string {
	if u.MappedObject == "" {
		return fmt.Sprintf("[<%s name, sysname, >]", kind)
	}
	return QuoteName(u.MappedObject)
}

// ScriptDatabaseRole generates the CREATE (or DROP) script for one database
// role, including the ALTER ROLE statements that restore its membership, and
// its extended properties (ScriptOptions.ExtendedProperties). A member the
// login cannot see has no name to script, so CREATE and DROP AND CREATE open
// with a comment saying how many are missing, as ScriptServerRole's do.
func (sc *Scripter) ScriptDatabaseRole(ctx context.Context, name string) (string, error) {
	r, err := sc.db.RoleByName(ctx, name)
	if err != nil {
		return "", err
	}
	if err := hiddenOwnerRefusal("database role "+QuoteName(r.Name), r.Owner, sc.opts.verb()); err != nil {
		return "", err
	}
	// A role's properties take the USER level type: sp_addextendedproperty
	// has no ROLE, and USER names any database principal (class 4).
	script, err := sc.withExtendedPropertiesAt(ctx, buildDatabaseRoleScript(r, sc.opts), fmt.Sprintf("database role %q", r.Name),
		4, r.ID, ExtendedPropertyLevel{Level0Type: "USER", Level0Name: r.Name})
	if err != nil || sc.opts.verb() == ScriptDrop {
		return script, err
	}
	hidden, err := r.hiddenMembers(ctx)
	if err != nil {
		return "", err
	}
	return hiddenMembersNote("database role", hidden) + script, nil
}

// hiddenMembers counts r's direct members the login cannot see.
// sys.database_role_members has a row for each of them, but
// sys.database_principals hides the principal, so Members leaves them out.
func (r *DatabaseRole) hiddenMembers(ctx context.Context) (int, error) {
	const q = `
SELECT COUNT(*)
FROM   sys.database_role_members rm
LEFT   JOIN sys.database_principals m ON m.principal_id = rm.member_principal_id
WHERE  rm.role_principal_id = @p1 AND m.principal_id IS NULL`
	var n int
	if err := r.db.queryRow(ctx, func(row *sql.Row) error { return row.Scan(&n) }, q, r.ID); err != nil {
		return 0, fmt.Errorf("gosmo: hidden members of database role %q: %w", r.Name, err)
	}
	return n, nil
}

// buildDatabaseRoleScript assembles one database role's script.
func buildDatabaseRoleScript(r *DatabaseRole, opts ScriptOptions) string {
	drop := fmt.Sprintf("DROP ROLE IF EXISTS %s;\nGO\n", QuoteName(r.Name))
	guard := fmt.Sprintf("IF DATABASE_PRINCIPAL_ID(%s) IS NULL\n", QuoteLiteral(r.Name))
	return opts.envelope(drop, guard, func(sb *strings.Builder) {
		fmt.Fprintf(sb, "CREATE ROLE %s", QuoteName(r.Name))
		if r.Owner != "" {
			fmt.Fprintf(sb, " AUTHORIZATION %s", QuoteName(r.Owner))
		}
		sb.WriteString(";\nGO\n")
		for _, m := range r.Members {
			fmt.Fprintf(sb, "ALTER ROLE %s ADD MEMBER %s;\nGO\n", QuoteName(r.Name), QuoteName(m))
		}
	})
}

// ScriptApplicationRole generates the CREATE (or DROP) script for one
// application role, with its extended properties
// (ScriptOptions.ExtendedProperties). The password cannot be read back, so
// the CREATE carries PasswordPlaceholder on a line marked "set the real
// password" — the form ScriptDatabaseSecurity uses for every application
// role.
func (sc *Scripter) ScriptApplicationRole(ctx context.Context, name string) (string, error) {
	r, err := sc.db.ApplicationRoleByName(ctx, name)
	if err != nil {
		return "", err
	}
	// USER is the level type for any database principal (class 4), as for a
	// database role.
	return sc.withExtendedPropertiesAt(ctx, buildApplicationRoleScript(r, sc.opts), fmt.Sprintf("application role %q", r.Name),
		4, r.PrincipalID, ExtendedPropertyLevel{Level0Type: "USER", Level0Name: r.Name})
}

// buildApplicationRoleScript assembles one application role's script.
// DROP APPLICATION ROLE has no IF EXISTS form, so the DROP is guarded by a
// catalog check that also requires type 'A': a user or role of the same name
// is not this principal.
func buildApplicationRoleScript(r *ApplicationRole, opts ScriptOptions) string {
	drop := fmt.Sprintf("IF EXISTS (SELECT 1 FROM sys.database_principals WHERE name = %s AND type = 'A')\n"+
		"DROP APPLICATION ROLE %s;\nGO\n", QuoteLiteral(r.Name), QuoteName(r.Name))
	guard := fmt.Sprintf("IF DATABASE_PRINCIPAL_ID(%s) IS NULL\n", QuoteLiteral(r.Name))
	return opts.envelope(drop, guard, func(sb *strings.Builder) {
		fmt.Fprintf(sb, "CREATE APPLICATION ROLE %s WITH PASSWORD = N'%s'", QuoteName(r.Name), PasswordPlaceholder)
		if r.DefaultSchema != "" {
			sb.WriteString(", DEFAULT_SCHEMA = ")
			sb.WriteString(QuoteName(r.DefaultSchema))
		}
		sb.WriteString(";  -- set the real password\nGO\n")
	})
}

// ScriptDatabaseAuditSpecification generates the CREATE (or DROP) script for
// one database audit specification.
func (sc *Scripter) ScriptDatabaseAuditSpecification(ctx context.Context, name string) (string, error) {
	spec, err := sc.db.DatabaseAuditSpecificationByName(ctx, name)
	if err != nil {
		return "", err
	}
	return buildDatabaseAuditSpecificationScript(spec, sc.opts)
}

// buildDatabaseAuditSpecificationScript assembles one specification's script.
//
// An orphaned specification — one whose audit has been dropped out from under
// it, which SQL Server allows — is refused rather than scripted with an empty
// FOR SERVER AUDIT clause, which would not parse. Same as the server half.
func buildDatabaseAuditSpecificationScript(s *DatabaseAuditSpecification, opts ScriptOptions) (string, error) {
	drop := fmt.Sprintf("IF EXISTS (SELECT 1 FROM sys.database_audit_specifications WHERE name = %s)\nBEGIN\n"+
		"    ALTER DATABASE AUDIT SPECIFICATION %s WITH ( STATE = OFF );\n"+
		"    DROP DATABASE AUDIT SPECIFICATION %s;\nEND\nGO\n",
		QuoteLiteral(s.Name), QuoteName(s.Name), QuoteName(s.Name))
	return opts.envelopeErr(drop, "", func(sb *strings.Builder) error {

		if s.AuditName == "" {
			return fmt.Errorf("gosmo: script database audit specification %q: it names no audit", s.Name)
		}
		create, err := CreateDatabaseAuditSpecificationRequest{
			Name:         s.Name,
			AuditName:    s.AuditName,
			ActionGroups: s.ActionGroups,
			Actions:      s.Actions,
			Enabled:      s.IsEnabled,
		}.createStatement()
		if err != nil {
			return fmt.Errorf("gosmo: script database audit specification %q: %w", s.Name, err)
		}

		if opts.IncludeIfNotExists {
			fmt.Fprintf(sb, "IF NOT EXISTS (SELECT 1 FROM sys.database_audit_specifications WHERE name = %s)\nBEGIN\n%s\nEND\nGO\n",
				QuoteLiteral(s.Name), create)
		} else {
			sb.WriteString(create)
			sb.WriteString("\nGO\n")
		}
		return nil
	})
}

// ScriptDatabaseScopedCredential generates the CREATE (or DROP) script for
// one database-scoped credential.
func (sc *Scripter) ScriptDatabaseScopedCredential(ctx context.Context, name string) (string, error) {
	c, err := sc.db.DatabaseScopedCredentialByName(ctx, name)
	if err != nil {
		return "", err
	}
	return buildDatabaseScopedCredentialScript(c, sc.opts), nil
}

// buildDatabaseScopedCredentialScript assembles one database-scoped
// credential's script.
//
// The secret is not readable through any catalog view, so the script carries
// SecretPlaceholder and says so — the same treatment, and for the
// same reason, as buildCredentialScript's. Emitting no SECRET clause at all
// would produce a script that silently creates the credential without one.
// DROP DATABASE SCOPED CREDENTIAL has no IF EXISTS form, so the drop is
// guarded with a sys.database_scoped_credentials lookup.
func buildDatabaseScopedCredentialScript(c *DatabaseScopedCredential, opts ScriptOptions) string {
	drop := fmt.Sprintf("IF EXISTS (SELECT 1 FROM sys.database_scoped_credentials WHERE name = %s)\n"+
		"    DROP DATABASE SCOPED CREDENTIAL %s;\nGO\n",
		QuoteLiteral(c.Name), QuoteName(c.Name))
	return opts.envelope(drop, "", func(sb *strings.Builder) {
		sb.WriteString("/* The credential's secret cannot be read from the server. Replace the\n" +
			"   placeholder below, or remove the SECRET clause if it has none. */\n")
		if opts.IncludeIfNotExists {
			fmt.Fprintf(sb, "IF NOT EXISTS (SELECT 1 FROM sys.database_scoped_credentials WHERE name = %s)\n",
				QuoteLiteral(c.Name))
		}
		fmt.Fprintf(sb, "CREATE DATABASE SCOPED CREDENTIAL %s WITH IDENTITY = %s, SECRET = N'%s';\nGO\n",
			QuoteName(c.Name), QuoteLiteral(c.Identity), SecretPlaceholder)
	})
}

// ============================================================
// Scripter — certificates and keys
// ============================================================

// ScriptCertificate generates the CREATE (or DROP) script for one
// certificate.
//
// CREATE reads the public certificate with CERTENCODED and emits it as FROM
// BINARY, which recreates the same certificate — same thumbprint, subject,
// issuer, serial number and validity — on every supported version. The
// private key cannot be read back, so a script run elsewhere yields a
// certificate that can verify but not sign or decrypt; the script says so.
func (sc *Scripter) ScriptCertificate(ctx context.Context, name string) (string, error) {
	c, err := sc.db.CertificateByName(ctx, name)
	if err != nil {
		return "", err
	}
	var encoded []byte
	if sc.opts.verb() != ScriptDrop {
		if encoded, err = c.Encoded(ctx); err != nil {
			return "", err
		}
	}
	return buildCertificateScript(c, encoded, sc.opts), nil
}

// buildCertificateScript assembles one certificate's script from the catalog
// row and its CERTENCODED bytes (unused for a DROP-only script). DROP
// CERTIFICATE has no IF EXISTS form, so the drop is guarded with a
// sys.certificates lookup.
func buildCertificateScript(c *Certificate, encoded []byte, opts ScriptOptions) string {
	drop := fmt.Sprintf("IF EXISTS (SELECT 1 FROM sys.certificates WHERE name = %s)\n"+
		"    DROP CERTIFICATE %s;\nGO\n",
		QuoteLiteral(c.Name), QuoteName(c.Name))
	return opts.envelope(drop, "", func(sb *strings.Builder) {
		if c.HasPrivateKey() {
			sb.WriteString("/* The certificate's private key cannot be read from the server, so it is\n" +
				"   not scripted: this recreates the public certificate only, which can\n" +
				"   verify signatures and encrypt, but not sign or decrypt. */\n")
		}
		if opts.IncludeIfNotExists {
			fmt.Fprintf(sb, "IF NOT EXISTS (SELECT 1 FROM sys.certificates WHERE name = %s)\n",
				QuoteLiteral(c.Name))
		}
		sb.WriteString("CREATE CERTIFICATE ")
		sb.WriteString(QuoteName(c.Name))
		if c.Owner != "" {
			sb.WriteString(" AUTHORIZATION ")
			sb.WriteString(QuoteName(c.Owner))
		}
		sb.WriteString("\n    FROM BINARY = ")
		sb.WriteString(binaryLiteral(encoded))
		// ON is the default, so only a certificate switched off says anything.
		if !c.IsActiveForBeginDialog {
			sb.WriteString("\n    ACTIVE FOR BEGIN_DIALOG = OFF")
		}
		sb.WriteString(";\nGO\n")
	})
}

// ScriptAsymmetricKey generates the CREATE (or DROP) script for one
// asymmetric key.
//
// Neither half of an asymmetric key can be scripted back into existence:
// CREATE ASYMMETRIC KEY has no FROM BINARY form, only imports that read the
// server's filesystem or an EKM provider. So CREATE is the generated form with
// the key's algorithm and owner, and says the result is a new key pair.
func (sc *Scripter) ScriptAsymmetricKey(ctx context.Context, name string) (string, error) {
	k, err := sc.db.AsymmetricKeyByName(ctx, name)
	if err != nil {
		return "", err
	}
	return buildAsymmetricKeyScript(k, sc.opts), nil
}

// buildAsymmetricKeyScript assembles one asymmetric key's script. DROP
// ASYMMETRIC KEY has no IF EXISTS form, so the drop is guarded with a
// sys.asymmetric_keys lookup.
func buildAsymmetricKeyScript(k *AsymmetricKey, opts ScriptOptions) string {
	drop := fmt.Sprintf("IF EXISTS (SELECT 1 FROM sys.asymmetric_keys WHERE name = %s)\n"+
		"    DROP ASYMMETRIC KEY %s;\nGO\n",
		QuoteLiteral(k.Name), QuoteName(k.Name))
	return opts.envelope(drop, "", func(sb *strings.Builder) {
		sb.WriteString("/* An asymmetric key cannot be recreated from what the server exposes, so\n" +
			"   this creates a NEW key pair with the same algorithm, not this key: what\n" +
			"   the original signed or encrypted will not verify or decrypt with it.")
		if !k.HasPrivateKey() {
			sb.WriteString("\n   The original holds only a public key; the result has a private key too.")
		}
		if k.ProviderType != "" {
			sb.WriteString("\n   The original is held by an EKM provider (FROM PROVIDER); the result is not.")
		}
		sb.WriteString(" */\n")
		if opts.IncludeIfNotExists {
			fmt.Fprintf(sb, "IF NOT EXISTS (SELECT 1 FROM sys.asymmetric_keys WHERE name = %s)\n",
				QuoteLiteral(k.Name))
		}
		sb.WriteString("CREATE ASYMMETRIC KEY ")
		sb.WriteString(QuoteName(k.Name))
		if k.Owner != "" {
			sb.WriteString(" AUTHORIZATION ")
			sb.WriteString(QuoteName(k.Owner))
		}
		alg := k.Algorithm
		if !AsymmetricKeyAlgorithm(alg).valid() {
			// An EKM key's algorithm can be one CREATE ... WITH ALGORITHM does
			// not take, or none; leave the choice to the script's reader.
			alg = "<algorithm>"
		}
		sb.WriteString("\n    WITH ALGORITHM = ")
		sb.WriteString(alg)
		if k.PvtKeyEncryptionType == "ENCRYPTED_BY_PASSWORD" {
			sb.WriteString("\n    ENCRYPTION BY PASSWORD = N'" + PasswordPlaceholder + "'")
		}
		sb.WriteString(";\nGO\n")
	})
}

// ScriptSymmetricKey generates the CREATE (or DROP) script for one symmetric
// key.
//
// A symmetric key's material cannot be read back, and neither can the
// KEY_SOURCE and IDENTITY_VALUE that would regenerate it. So CREATE carries
// the algorithm, owner and every ENCRYPTION BY the key has now — passwords
// as placeholders — and says the result is a new key.
func (sc *Scripter) ScriptSymmetricKey(ctx context.Context, name string) (string, error) {
	k, err := sc.db.SymmetricKeyByName(ctx, name)
	if err != nil {
		return "", err
	}
	return buildSymmetricKeyScript(k, sc.opts), nil
}

// buildSymmetricKeyScript assembles one symmetric key's script. DROP
// SYMMETRIC KEY has no IF EXISTS form, so the drop is guarded with a
// sys.symmetric_keys lookup.
func buildSymmetricKeyScript(k *SymmetricKey, opts ScriptOptions) string {
	drop := fmt.Sprintf("IF EXISTS (SELECT 1 FROM sys.symmetric_keys WHERE name = %s)\n"+
		"    DROP SYMMETRIC KEY %s;\nGO\n",
		QuoteLiteral(k.Name), QuoteName(k.Name))
	return opts.envelope(drop, "", func(sb *strings.Builder) {

		// Each encryptor becomes one ENCRYPTION BY item. An encryptor the reader
		// cannot see, or a kind a symmetric key cannot be created with (MASTER
		// KEY, an unrecognised one), is left as a placeholder rather than dropped:
		// a script that silently lost a way to open the key would be wrong in a
		// way nobody sees until that way is needed.
		var items, parents []string
		for _, e := range k.Encryptions {
			switch e.Kind {
			case SymmetricKeyByPassword:
				items = append(items, "PASSWORD = N'"+PasswordPlaceholder+"'")
			case SymmetricKeyByCertificate, SymmetricKeyByAsymmetricKey, SymmetricKeyBySymmetricKey:
				n := "<" + strings.ToLower(string(e.Kind)) + " name>"
				if e.Name != "" {
					n = QuoteName(e.Name)
				}
				items = append(items, string(e.Kind)+" "+n)
				if e.Kind == SymmetricKeyBySymmetricKey {
					parents = append(parents, n)
				}
			default:
				items = append(items, "<"+e.CryptTypeDesc+">")
			}
		}

		sb.WriteString("/* A symmetric key's material cannot be read from the server, so this\n" +
			"   creates a NEW key with the same algorithm and encryptions, not this key:\n" +
			"   data encrypted with the original will not decrypt with it. Only a key\n" +
			"   created with KEY_SOURCE and IDENTITY_VALUE can be recreated, by adding\n" +
			"   both to the WITH clause with their original values.")
		if len(k.Encryptions) == 0 && k.ProviderType == "" {
			sb.WriteString("\n   No encryption of the original could be read; the one below is a placeholder.")
			items = append(items, "PASSWORD = N'"+PasswordPlaceholder+"'")
		}
		for _, p := range parents {
			sb.WriteString("\n   ")
			sb.WriteString(p)
			sb.WriteString(" must be open in this session first: OPEN SYMMETRIC KEY ")
			sb.WriteString(p)
			sb.WriteString(" DECRYPTION BY <decryptor>.")
		}
		if k.ProviderType != "" {
			sb.WriteString("\n   The original is held by an EKM provider (FROM PROVIDER); the result is not.")
		}
		sb.WriteString(" */\n")

		if opts.IncludeIfNotExists {
			fmt.Fprintf(sb, "IF NOT EXISTS (SELECT 1 FROM sys.symmetric_keys WHERE name = %s)\n",
				QuoteLiteral(k.Name))
		}
		sb.WriteString("CREATE SYMMETRIC KEY ")
		sb.WriteString(QuoteName(k.Name))
		if k.Owner != "" {
			sb.WriteString(" AUTHORIZATION ")
			sb.WriteString(QuoteName(k.Owner))
		}
		alg := k.Algorithm
		if !SymmetricKeyAlgorithm(alg).valid() {
			alg = "<algorithm>"
		}
		sb.WriteString("\n    WITH ALGORITHM = ")
		sb.WriteString(alg)
		if len(items) > 0 {
			sb.WriteString("\n    ENCRYPTION BY ")
			sb.WriteString(strings.Join(items, ",\n        "))
		}
		sb.WriteString(";\nGO\n")
	})
}

// ============================================================
// Scripter — row-level security and Always Encrypted keys
// ============================================================

// ScriptSecurityPolicy generates the CREATE (or DROP) script for one
// row-level security policy.
func (sc *Scripter) ScriptSecurityPolicy(ctx context.Context, schema, name string) (string, error) {
	if err := requireSchema("script security policy", schema, name); err != nil {
		return "", err
	}
	p, err := sc.db.SecurityPolicyByName(ctx, schema, name)
	if err != nil {
		return "", err
	}
	return buildSecurityPolicyScript(p, sc.opts), nil
}

// buildSecurityPolicyScript assembles one security policy's script. STATE
// carries the policy's current enabled/disabled state: a disabled policy
// recreated as STATE = ON starts filtering rows the original was not.
func buildSecurityPolicyScript(p *SecurityPolicy, opts ScriptOptions) string {
	full := qualifiedName(p.Schema, p.Name)
	drop := fmt.Sprintf("DROP SECURITY POLICY IF EXISTS %s;\nGO\n", full)
	guard := fmt.Sprintf("IF OBJECT_ID(%s, N'SP') IS NULL\n", QuoteLiteral(full))
	return opts.envelope(drop, guard, func(sb *strings.Builder) {
		fmt.Fprintf(sb, "CREATE SECURITY POLICY %s", full)
		for i, pred := range p.Predicates {
			sep := "\n    ADD "
			if i > 0 {
				sb.WriteString(",")
			}
			fmt.Fprintf(sb, "%s%s PREDICATE %s ON %s", sep, pred.PredicateType,
				unwrapPredicate(pred.PredicateDefinition), qualifiedName(pred.TargetSchema, pred.TargetTable))
			if pred.Operation != "" {
				fmt.Fprintf(sb, " %s", pred.Operation)
			}
		}
		state := "OFF"
		if p.IsEnabled {
			state = "ON"
		}
		fmt.Fprintf(sb, "\n    WITH (STATE = %s, SCHEMABINDING = %s)", state, onOff(p.IsSchemaBound))
		if p.IsNotForReplication {
			sb.WriteString("\n    NOT FOR REPLICATION")
		}
		sb.WriteString(";\nGO\n")
	})
}

// ScriptColumnMasterKey generates the CREATE (or DROP) script for one
// Always Encrypted column master key.
func (sc *Scripter) ScriptColumnMasterKey(ctx context.Context, name string) (string, error) {
	k, err := sc.db.ColumnMasterKeyByName(ctx, name)
	if err != nil {
		return "", err
	}
	return buildColumnMasterKeyScript(k, sc.opts), nil
}

// buildColumnMasterKeyScript assembles one column master key's script. A key
// that allows enclave computations carries its signature verbatim — the
// server verifies it against the rest of the metadata, and it cannot be
// recomputed here.
func buildColumnMasterKeyScript(k *ColumnMasterKey, opts ScriptOptions) string {
	// DROP COLUMN MASTER KEY has no IF EXISTS form.
	drop := fmt.Sprintf("IF EXISTS (SELECT 1 FROM sys.column_master_keys WHERE name = %s)\n    DROP COLUMN MASTER KEY %s;\nGO\n",
		QuoteLiteral(k.Name), QuoteName(k.Name))
	guard := fmt.Sprintf("IF NOT EXISTS (SELECT 1 FROM sys.column_master_keys WHERE name = %s)\n",
		QuoteLiteral(k.Name))
	return opts.envelope(drop, guard, func(sb *strings.Builder) {
		fmt.Fprintf(sb, "CREATE COLUMN MASTER KEY %s\nWITH (\n    KEY_STORE_PROVIDER_NAME = %s,\n    KEY_PATH = %s",
			QuoteName(k.Name), QuoteLiteral(k.KeyStoreProviderName), QuoteLiteral(k.KeyPath))
		if k.AllowEnclaveComputations {
			fmt.Fprintf(sb, ",\n    ENCLAVE_COMPUTATIONS (SIGNATURE = %s)", binaryLiteral(k.Signature))
		}
		sb.WriteString("\n);\nGO\n")
	})
}

// ScriptColumnEncryptionKey generates the CREATE (or DROP) script for one
// Always Encrypted column encryption key.
func (sc *Scripter) ScriptColumnEncryptionKey(ctx context.Context, name string) (string, error) {
	k, err := sc.db.ColumnEncryptionKeyByName(ctx, name)
	if err != nil {
		return "", err
	}
	return buildColumnEncryptionKeyScript(k, sc.opts), nil
}

// buildColumnEncryptionKeyScript assembles one column encryption key's
// script, restating every encrypted value it holds — a key mid-rotation has
// one per master key, and dropping any of them makes the data encrypted
// under it unreadable.
func buildColumnEncryptionKeyScript(k *ColumnEncryptionKey, opts ScriptOptions) string {
	// DROP COLUMN ENCRYPTION KEY has no IF EXISTS form either.
	drop := fmt.Sprintf("IF EXISTS (SELECT 1 FROM sys.column_encryption_keys WHERE name = %s)\n    DROP COLUMN ENCRYPTION KEY %s;\nGO\n",
		QuoteLiteral(k.Name), QuoteName(k.Name))
	guard := fmt.Sprintf("IF NOT EXISTS (SELECT 1 FROM sys.column_encryption_keys WHERE name = %s)\n",
		QuoteLiteral(k.Name))
	return opts.envelope(drop, guard, func(sb *strings.Builder) {
		fmt.Fprintf(sb, "CREATE COLUMN ENCRYPTION KEY %s\nWITH VALUES", QuoteName(k.Name))
		for i, v := range k.Values {
			if i > 0 {
				sb.WriteString(",")
			}
			fmt.Fprintf(sb, "\n(\n    COLUMN_MASTER_KEY = %s,\n    ALGORITHM = '%s',\n    ENCRYPTED_VALUE = %s\n)",
				QuoteName(v.MasterKeyName), escapeSingle(v.EncryptionAlgorithm), binaryLiteral(v.EncryptedValue))
		}
		sb.WriteString(";\nGO\n")
	})
}

// unwrapPredicate strips the parentheses sys.security_predicates wraps a
// predicate definition in. ADD FILTER PREDICATE takes a function call and
// nothing else — the catalog's own "([sec].[fn]([col]))" form is rejected
// with "Incorrect syntax near '('", which is only visible by running the
// generated script.
func unwrapPredicate(def string) string {
	def = strings.TrimSpace(def)
	if !strings.HasPrefix(def, "(") || !strings.HasSuffix(def, ")") {
		return def
	}
	// Only when that first "(" is the one the last ")" closes — a definition
	// that merely starts and ends with a paren must be left alone. Only code
	// counts: a ")" inside N')', [fn)x] or a comment is text, and counting it
	// reaches depth 0 early and leaves the catalog's wrapping in place.
	depth := 0
	for sp := range tsql.Spans(def) {
		if sp.Kind != tsql.SpanCode {
			continue
		}
		for i := sp.Start; i < sp.End; i++ {
			switch def[i] {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 && i != len(def)-1 {
					return def
				}
			}
		}
	}
	return strings.TrimSpace(def[1 : len(def)-1])
}

// onOff renders a T-SQL ON/OFF option value.
func onOff(v bool) string {
	if v {
		return "ON"
	}
	return "OFF"
}
