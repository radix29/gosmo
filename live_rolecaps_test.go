//go:build livedb

// Live verification of the per-role ALTER both capability probes read: that it
// is the answer the server gives to ADD MEMBER on a user-defined role.
//
//	go test -tags livedb . -run TestLiveRoleCapabilities -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// Creates and drops its own throwaway database, logins and server roles.
package gosmo

import (
	"context"
	"testing"
)

// TestLiveRoleCapabilitiesMatchWhatTheServerEnforces pins the results recorded
// on ProbedServerRolePermissions and ProbedSecurablePermissions, identical on
// majors 13, 14 and 17 (2026-12-23).
func TestLiveRoleCapabilitiesMatchWhatTheServerEnforces(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()

	const login, member = "gosmo_live_rolecaps", "gosmo_live_rolecaps_m"
	const pass = "P@ssw0rd_gosmo_live"
	srvRoles := []string{"gosmo_live_r_alter", "gosmo_live_r_own", "gosmo_live_r_member", "gosmo_live_r.none"}

	d, drop := liveScratchDB(t, db, ctx, "gosmo_rolecaps_live")
	defer drop()

	clean := func() {
		for _, r := range srvRoles {
			db.ExecContext(context.Background(), "IF SUSER_ID('"+r+"') IS NOT NULL BEGIN "+
				"IF IS_SRVROLEMEMBER('"+r+"', '"+login+"') = 1 ALTER SERVER ROLE ["+r+"] DROP MEMBER ["+login+"]; "+
				"IF IS_SRVROLEMEMBER('"+r+"', '"+member+"') = 1 ALTER SERVER ROLE ["+r+"] DROP MEMBER ["+member+"]; "+
				"DROP SERVER ROLE ["+r+"] END")
		}
		for _, l := range []string{login, member} {
			db.ExecContext(context.Background(), "IF SUSER_ID('"+l+"') IS NOT NULL DROP LOGIN ["+l+"]")
		}
	}
	clean()
	defer clean()
	mustExec := func(stmt string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	for _, l := range []string{login, member} {
		mustExec("CREATE LOGIN [" + l + "] WITH PASSWORD = '" + pass + "', CHECK_POLICY = OFF")
	}
	for _, r := range srvRoles {
		mustExec("CREATE SERVER ROLE [" + r + "] AUTHORIZATION [sa]")
	}
	mustExec("GRANT ALTER ON SERVER ROLE::gosmo_live_r_alter TO [" + login + "]")
	mustExec("ALTER AUTHORIZATION ON SERVER ROLE::gosmo_live_r_own TO [" + login + "]")
	// VIEW DEFINITION, or a role the login holds nothing on is hidden from it and
	// has no row. The dot reads back only if the block quotes the name.
	mustExec("GRANT VIEW DEFINITION ON SERVER ROLE::[gosmo_live_r.none] TO [" + login + "]")
	mustExec("ALTER SERVER ROLE gosmo_live_r_member ADD MEMBER [" + login + "]")

	liveExecIn(t, d, ctx,
		`CREATE USER [`+login+`] FOR LOGIN [`+login+`]`,
		`CREATE USER m WITHOUT LOGIN`,
		`CREATE ROLE r_alter`, `CREATE ROLE r_own`, `CREATE ROLE r_member`, `CREATE ROLE [r.none]`,
		`GRANT ALTER ON ROLE::r_alter TO [`+login+`]`,
		`ALTER AUTHORIZATION ON ROLE::r_own TO [`+login+`]`,
		`GRANT VIEW DEFINITION ON ROLE::[r.none] TO [`+login+`]`,
		`ALTER ROLE r_member ADD MEMBER [`+login+`]`,
	)

	pool := liveOpenAs(t, login, pass)
	defer pool.Close()
	// Not NewServer: loadInfo reads server-scope DMVs this login has no rights to.
	srv := &Server{db: pool}
	sc, err := srv.Capabilities(ctx)
	if err != nil {
		t.Fatalf("server Capabilities as %s: %v", login, err)
	}
	dc, err := srv.DatabaseRef(d.Name).Capabilities(ctx)
	if err != nil {
		t.Fatalf("database Capabilities as %s: %v", login, err)
	}

	check := func(what string, got, want CapabilityState, stmt string) {
		t.Helper()
		if got != want {
			t.Errorf("%s ALTER = %v, want %v", what, got, want)
		}
		_, err := pool.ExecContext(ctx, stmt)
		if ok := err == nil; ok != (want == CapabilityGranted) {
			t.Errorf("%s: %s answered %v, while ALTER should read %v", what, stmt, err, want)
		}
	}
	for i, want := range []CapabilityState{CapabilityGranted, CapabilityGranted, CapabilityDenied, CapabilityDenied} {
		r := srvRoles[i]
		check("server role "+r, sc.ServerRolePermission(r, "ALTER"), want,
			"ALTER SERVER ROLE ["+r+"] ADD MEMBER ["+member+"]")
	}
	for _, tc := range []struct {
		role string
		want CapabilityState
	}{
		{"r_alter", CapabilityGranted}, {"r_own", CapabilityGranted},
		{"r_member", CapabilityDenied}, {"r.none", CapabilityDenied},
	} {
		check("role "+tc.role, dc.SecurablePermission(DatabaseSecurableRole, "", tc.role, "ALTER"), tc.want,
			"USE ["+d.Name+"]; ALTER ROLE ["+tc.role+"] ADD MEMBER m")
	}
	if got := sc.ServerRolePermission("sysadmin", "ALTER"); got != CapabilityUnknown {
		t.Errorf("a fixed server role was asked about: %v", got)
	}
	if got := dc.SecurablePermission(DatabaseSecurableRole, "", "db_datareader", "ALTER"); got != CapabilityUnknown {
		t.Errorf("a fixed database role was asked about: %v", got)
	}
}
