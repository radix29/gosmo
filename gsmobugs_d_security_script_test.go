//go:build livedb && (gsmobugs || gsmobugs_d)

// GSMO-42: securityGrantsQuery does not read grantor_principal_id and
// securityGrant.statement emits no AS [grantor], so a replayed security
// script records dbo as the grantor of a derived grant and REVOKE ... CASCADE
// from the real grantor no longer takes the derived access away.
package gosmo

import (
	"testing"
	"time"
)

func TestGSMO42_ScriptDatabaseSecurityKeepsGrantorChain(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 5*time.Minute)
	defer done()
	src := gsmodScratchDB(t, db, ctx, "gd42src", "")
	dst := gsmodScratchDB(t, db, ctx, "gd42dst", "")

	// Chain dbo -> G (WITH GRANT OPTION) -> R in the source.
	liveExecIn(t, src, ctx,
		"CREATE USER G WITHOUT LOGIN",
		"CREATE USER R WITHOUT LOGIN",
		"CREATE TABLE dbo.t (id int NOT NULL)",
		"GRANT SELECT ON dbo.t TO G WITH GRANT OPTION",
		"EXECUTE AS USER = N'G'; GRANT SELECT ON dbo.t TO R; REVERT;",
	)
	// The table is an object, not security: the replay target needs it.
	liveExecIn(t, dst, ctx, "CREATE TABLE dbo.t (id int NOT NULL)")

	script, err := NewScripter(src, DefaultScriptOptions()).ScriptDatabaseSecurity(ctx)
	if err != nil {
		t.Fatalf("ScriptDatabaseSecurity: %v", err)
	}
	t.Logf("script:\n%s", script)
	liveRunScript(t, dst, ctx, script)

	const grantorOfR = `SELECT ISNULL(USER_NAME(grantor_principal_id), N'?') FROM sys.database_permissions
WHERE grantee_principal_id = DATABASE_PRINCIPAL_ID(N'R') AND class = 1 AND major_id = OBJECT_ID(N'dbo.t')`
	const permsOfR = `SELECT CAST(COUNT(*) AS nvarchar(10)) FROM sys.database_permissions
WHERE grantee_principal_id = DATABASE_PRINCIPAL_ID(N'R')
  AND class = 1 AND major_id = OBJECT_ID(N'dbo.t')`

	srcGrantor, dstGrantor := liveScalar(t, src, ctx, grantorOfR), liveScalar(t, dst, ctx, grantorOfR)
	if srcGrantor != "G" {
		t.Fatalf("fixture: source grantor of R's SELECT is %q, want G", srcGrantor)
	}
	if dstGrantor != srcGrantor {
		t.Errorf("GSMO-42: grantor of R's SELECT after replay = %q; want %q (USER_NAME(grantor_principal_id) as in the source)", dstGrantor, srcGrantor)
	}

	const revoke = "REVOKE SELECT ON dbo.t FROM G CASCADE"
	liveExecIn(t, src, ctx, revoke)
	liveExecIn(t, dst, ctx, revoke)
	srcLeft, dstLeft := liveScalar(t, src, ctx, permsOfR), liveScalar(t, dst, ctx, permsOfR)
	if srcLeft != "0" {
		t.Fatalf("oracle: after %s the source leaves R %s permissions on dbo.t, want 0", revoke, srcLeft)
	}
	if dstLeft != srcLeft {
		t.Errorf("GSMO-42: after %s the replayed copy leaves R %s permissions on dbo.t; want %s as in the source (the grantor chain was lost)", revoke, dstLeft, srcLeft)
	}
}
