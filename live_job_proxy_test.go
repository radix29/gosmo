//go:build livedb

package gosmo

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestLiveJobStepProxy: AgentProxies lists a proxy for its own subsystem only,
// to sysadmin and to a SQLAgentUserRole login it is granted to alike, and
// Redefine moves a step on to it, across subsystems and off it again, which
// Alter leaves alone. A proxy the login may not see survives a reorder.
//
// It creates a credential, a proxy, two logins and two jobs, and drops them. No
// step runs, but sp_add_proxy wants the credential's identity to be a Windows
// account (Msg 14529), so it needs a Windows host.
func TestLiveJobStepProxy(t *testing.T) {
	db, ctx, done := liveDBTimeout(t, time.Minute)
	t.Cleanup(done)
	sa := &Server{db: db}
	c := context.Background()

	const (
		pass    = "Pw!gosmo_live_jobproxy1"
		cred    = "gosmo_live_jobproxy_cred"
		proxy   = "gosmo_live_jobproxy'px"
		job     = "gosmo_live_jobproxy_job"
		owned   = "gosmo_live_jobproxy_owned"
		granted = "gosmo_live_jobproxy_granted"
		other   = "gosmo_live_jobproxy_other"
	)
	cleanup := func() {
		db.ExecContext(c, "IF EXISTS (SELECT 1 FROM msdb.dbo.sysjobs WHERE name = @p1) EXEC msdb.dbo.sp_delete_job @job_name = @p1", job)
		db.ExecContext(c, "IF EXISTS (SELECT 1 FROM msdb.dbo.sysjobs WHERE name = @p1) EXEC msdb.dbo.sp_delete_job @job_name = @p1", owned)
		db.ExecContext(c, "IF EXISTS (SELECT 1 FROM msdb.dbo.sysproxies WHERE name = @p1) EXEC msdb.dbo.sp_delete_proxy @proxy_name = @p1", proxy)
		db.ExecContext(c, "IF EXISTS (SELECT 1 FROM sys.credentials WHERE name = N'"+cred+"') DROP CREDENTIAL ["+cred+"]")
		for _, login := range []string{granted, other} {
			db.ExecContext(c, "USE msdb; IF USER_ID(N'"+login+"') IS NOT NULL DROP USER ["+login+"]")
			liveDropLogin(t, db, login)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, login := range []string{granted, other} {
		exec("CREATE LOGIN [" + login + "] WITH PASSWORD = N'" + pass + "', CHECK_POLICY = OFF")
		exec("USE msdb; CREATE USER [" + login + "] FOR LOGIN [" + login + "]; ALTER ROLE SQLAgentUserRole ADD MEMBER [" + login + "]")
	}
	exec("CREATE CREDENTIAL [" + cred + "] WITH IDENTITY = N'NT AUTHORITY\\SYSTEM', SECRET = N'" + pass + "'")
	exec("EXEC msdb.dbo.sp_add_proxy @proxy_name = @p1, @credential_name = @p2, @enabled = 1", proxy, cred)
	exec("EXEC msdb.dbo.sp_grant_proxy_to_subsystem @proxy_name = @p1, @subsystem_name = N'CmdExec'", proxy)
	exec("EXEC msdb.dbo.sp_grant_login_to_proxy @login_name = @p1, @proxy_name = @p2", granted, proxy)

	lists := func(login, subsystem string) bool {
		t.Helper()
		srv := sa
		if login != "" {
			pool := liveOpenAs(t, login, pass)
			defer pool.Close()
			srv = &Server{db: pool}
		}
		proxies, err := srv.AgentProxies(ctx, subsystem)
		if err != nil {
			t.Fatalf("AgentProxies(%s) as %q: %v", subsystem, login, err)
		}
		for _, p := range proxies {
			if p.Name == proxy {
				return p.IsEnabled && p.ID > 0
			}
		}
		return false
	}
	for _, tc := range []struct {
		login, subsystem string
		want             bool
	}{
		{"", "CmdExec", true}, {"", "PowerShell", false},
		{granted, "CmdExec", true}, {granted, "PowerShell", false},
		{other, "CmdExec", false},
	} {
		if got := lists(tc.login, tc.subsystem); got != tc.want {
			t.Errorf("proxy listed for %s to %q: %v, want %v", tc.subsystem, tc.login, got, tc.want)
		}
	}

	j, err := sa.CreateJob(ctx, CreateJobRequest{Name: job})
	if err != nil {
		t.Fatal(err)
	}
	st, err := j.AddStep(ctx, JobStepDefinition{Name: "s", Subsystem: "TSQL", Command: "SELECT 1",
		OnSuccessAction: 1, OnFailAction: 2, Flags: 4})
	if err != nil {
		t.Fatal(err)
	}
	req := reAddRequest(st)
	req.Subsystem, req.Command, req.ProxyName, req.CmdExecSuccessCode = "CmdExec", "dir", proxy, 7
	if err := st.Redefine(ctx, req); err == nil || !strings.Contains(err.Error(), "@flags") {
		t.Errorf("CmdExec with a TSQL step's flag 4: %v, want a refusal of @flags", err)
	}
	check := func(when, subsystem, proxyName string, code, flags int) {
		t.Helper()
		steps, err := j.Steps(ctx)
		if err != nil || len(steps) != 1 {
			t.Fatalf("%s: %d steps, %v", when, len(steps), err)
		}
		for what, s := range map[string]*JobStep{"stored": steps[0], "mirrored": st} {
			if s.Subsystem != subsystem || s.ProxyName != proxyName || s.CmdExecSuccessCode != code || s.Flags != flags {
				t.Errorf("%s, %s: %s proxy %q code %d flags %d, want %s %q %d %d", when, what,
					s.Subsystem, s.ProxyName, s.CmdExecSuccessCode, s.Flags, subsystem, proxyName, code, flags)
			}
		}
	}
	redefine := func(when string, req JobStepDefinition) {
		t.Helper()
		if err := st.Redefine(ctx, req); err != nil {
			t.Fatalf("%s: %v", when, err)
		}
	}
	req.Flags = 32
	redefine("to CmdExec", req)
	check("to CmdExec", "CmdExec", proxy, 7, 32)
	if err := st.Alter(ctx, JobStepDefinition{Name: "s", Subsystem: "CmdExec", Command: "dir /b", OnSuccessAction: 1, OnFailAction: 2}); err != nil {
		t.Fatal(err)
	}
	check("Alter", "CmdExec", proxy, 7, 32)
	req.Subsystem, req.Command, req.ProxyName, req.CmdExecSuccessCode, req.Flags = "TSQL", "SELECT 2", "", 0, 0
	redefine("back to TSQL", req)
	check("back to TSQL", "TSQL", "", 0, 0)

	// The owner loses its grant: the proxy's name is hidden from it, not the
	// proxy. msdb refuses to put the step back under it, so a move changes
	// nothing, where it took the step off the proxy; the owner may take it off.
	oj, err := sa.CreateJob(ctx, CreateJobRequest{Name: owned, OwnerLogin: granted})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []JobStepDefinition{
		{Name: "plain", Subsystem: "TSQL", Command: "SELECT 1", OnSuccessAction: 3, OnFailAction: 2},
		{Name: "proxied", Subsystem: "CmdExec", Command: "dir", OnSuccessAction: 1, OnFailAction: 2, ProxyName: proxy},
	} {
		if _, err := oj.AddStep(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	exec("EXEC msdb.dbo.sp_revoke_login_from_proxy @name = @p1, @proxy_name = @p2", granted, proxy)
	pool := liveOpenAs(t, granted, pass)
	t.Cleanup(func() { pool.Close() })
	mine, err := (&Server{db: pool}).JobByName(ctx, owned)
	if err != nil {
		t.Fatal(err)
	}
	proxied := func() *JobStep {
		t.Helper()
		steps, err := mine.Steps(ctx)
		if err != nil || len(steps) != 2 || steps[0].Name != "plain" || steps[1].Name != "proxied" {
			t.Fatalf("steps %+v, %v: want the order unchanged", steps, err)
		}
		if steps[0].HasHiddenProxy() {
			t.Error("a step under no proxy has a hidden one")
		}
		return steps[1]
	}
	hidden := proxied()
	if !hidden.HasHiddenProxy() {
		t.Fatalf("proxy %q, id %d: want a hidden one", hidden.ProxyName, hidden.ProxyID)
	}
	const refused = "is not allowed for subsystem"
	if err := mine.ReorderSteps(ctx, func(int) []int { return []int{2, 1} }); err == nil || !strings.Contains(err.Error(), refused) {
		t.Errorf("reorder: %v, want it refused", err)
	}
	if err := hidden.Redefine(ctx, reAddRequest(hidden)); err == nil || !strings.Contains(err.Error(), refused) {
		t.Errorf("Redefine keeping it: %v, want it refused", err)
	}
	if !proxied().HasHiddenProxy() {
		t.Fatal("a refused write took the step off its proxy")
	}
	off := reAddRequest(hidden)
	off.ProxyID = 0
	if err := hidden.Redefine(ctx, off); err != nil {
		t.Fatalf("take it off: %v", err)
	}
	if st := proxied(); st.ProxyID != 0 || hidden.ProxyID != 0 {
		t.Errorf("still under proxy %d, mirrored %d", st.ProxyID, hidden.ProxyID)
	}
}
