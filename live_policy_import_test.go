//go:build livedb

// Live check of policy files: the files Microsoft's library exported import,
// export again byte for byte, replace what is there, and leave nothing behind
// when an import fails.
//
//	go test -tags livedb . -run TestLivePolicyImport -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// Everything created carries a prefix and is dropped.
package gosmo

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strings"
	"testing"
)

func TestLivePolicyImport(t *testing.T) {
	db, ctx, done := liveDB(t)
	t.Cleanup(done)
	srv, err := NewServer(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	pm := srv.Policies()
	const pre = "gosmo_live_polimp_"
	// Not the file's uid: another run's schedule may have it.
	uid := newGUID()
	file := func(name string) ([]byte, *PolicyFile) {
		t.Helper()
		s := strings.ReplaceAll(string(policyTestFile(t, name)), "gossms_w15_", pre)
		s = strings.ReplaceAll(s, "gossms__w15__", strings.ReplaceAll(pre, "_", "__"))
		s = strings.ReplaceAll(s, "e93e31a5-91e6-4d65-9a42-6de2a39f79a6", uid)
		return []byte(s), parsePolicyTestFile(t, []byte(s))
	}
	// left lists what carries the prefix, and drops it when drop is set.
	left := func(ctx context.Context, drop bool) []string {
		var names []string
		see := func(kind, name string, remove func(context.Context) error) {
			if !strings.HasPrefix(name, pre) {
				return
			}
			names = append(names, kind+" "+name)
			if drop {
				if err := remove(ctx); err != nil {
					t.Errorf("drop %s %s: %v", kind, name, err)
				}
			}
		}
		check := func(err error) {
			if err != nil {
				t.Errorf("list: %v", err)
			}
		}
		policies, err := pm.Policies(ctx)
		check(err)
		for _, p := range policies {
			see("policy", p.Name, p.Drop)
		}
		conditions, err := pm.Conditions(ctx)
		check(err)
		for _, c := range conditions {
			see("condition", c.Name, c.Drop)
		}
		categories, err := pm.Categories(ctx)
		check(err)
		for _, c := range categories {
			see("category", c.Name, c.Drop)
		}
		schedules, err := srv.Schedules(ctx)
		check(err)
		for _, s := range schedules {
			see("schedule", s.Name, s.Drop)
		}
		if !drop {
			sets, err := pm.ObjectSets(ctx)
			check(err)
			for _, s := range sets {
				see("object set", s.Name, nil)
			}
		}
		return names
	}
	left(ctx, true)
	t.Cleanup(func() {
		left(context.Background(), true)
		if names := left(context.Background(), false); len(names) > 0 {
			t.Errorf("left behind: %q", names)
		}
	})

	for _, name := range []string{"multipart", "schedule", "server"} {
		data, f := file(name)
		// server's condition is schedule's too: the same, so it is shared.
		p, err := pm.ImportPolicy(ctx, f, PolicyImportOptions{})
		if err != nil {
			t.Fatalf("import %s: %v", name, err)
		}
		if p.IsEnabled != f.Policy.IsEnabled || p.ObjectSetName != f.ObjectSet || !strings.EqualFold(p.ScheduleUID, f.Policy.ScheduleUID) {
			t.Errorf("%s imported as %+v", name, *p)
		}
		back, err := pm.ExportPolicy(ctx, p.Name)
		if err != nil {
			t.Fatalf("export %s: %v", name, err)
		}
		if got, err := FormatPolicyFile(back); err != nil || !bytes.Equal(got, data) {
			t.Errorf("%s exports differently (%v):\ngot  %s\nwant %s", name, err, got, data)
		}
	}
	if c, err := pm.CategoryByName(ctx, pre+"cat & <co>"); err != nil || !c.MandateDatabaseSubscriptions {
		t.Errorf("category = %+v, %v", c, err)
	}

	// Again: refused, then replaced in place.
	_, f := file("schedule")
	before, err := pm.PolicyByName(ctx, f.Policy.Name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pm.ImportPolicy(ctx, f, PolicyImportOptions{}); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("import twice: %v, want ErrInvalidRequest", err)
	}
	f.Conditions[2].Expression = livePolicyNameExpr("=", "other")
	f.Schedule.FreqInterval = WeekdayFriday
	f.Policy.HelpText = "replaced"
	plan, err := pm.PlanImport(ctx, f)
	if err != nil || plan.Policy == nil || plan.NewCategory || !plan.NewSchedule || !plan.Conditions[0].Same || !plan.Conditions[2].Differs() {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	p, err := pm.ImportPolicy(ctx, f, PolicyImportOptions{Replace: true, State: PolicyImportDisable})
	if err != nil {
		t.Fatalf("replace: %v", err)
	}
	if p.ID != before.ID || p.IsEnabled || p.HelpText != "replaced" || p.ScheduleUID == before.ScheduleUID || p.EvaluationMode != PolicyOnSchedule {
		t.Errorf("replaced policy = %+v", *p)
	}
	if s, err := srv.ScheduleByUID(ctx, p.ScheduleUID); err != nil || s.FreqInterval != WeekdayFriday || !s.Enabled {
		t.Errorf("schedule = %+v, %v", s, err)
	}
	back, err := pm.ExportPolicy(ctx, p.Name)
	if err != nil || back.Conditions[2].Expression.Text() != "@Name = 'other'" || len(back.Policy.Targets) != 1 || !back.Policy.Targets[0].IsEnabled || len(back.Policy.Targets[0].Levels) != 1 {
		t.Errorf("replaced policy exports as %+v, %v", back, err)
	}

	// A file with no target sets replaces it too, as it would create it: every
	// target set of the facet, disabled, and the policy still enabled.
	_, bare := file("schedule")
	bare.Policy.Targets, bare.Conditions = nil, bare.Conditions[:2]
	data, err := FormatPolicyFile(bare)
	if err != nil {
		t.Fatal(err)
	}
	if p, err = pm.ImportPolicy(ctx, parsePolicyTestFile(t, data), PolicyImportOptions{Replace: true}); err != nil {
		t.Fatalf("replace without target sets: %v", err)
	}
	if p.ID != before.ID || !p.IsEnabled || p.EvaluationMode != PolicyOnSchedule {
		t.Errorf("replaced without target sets = %+v", *p)
	}
	if back, err = pm.ExportPolicy(ctx, p.Name); err != nil || len(back.Policy.Targets) != 1 || back.Policy.Targets[0].IsEnabled || len(back.Policy.Targets[0].Levels) != 0 {
		t.Errorf("replaced without target sets exports as %+v, %v", back, err)
	}

	// Off schedule, the policy outlives its schedule and keeps the uid: what it
	// exports still imports, over the policy and as a new one.
	demand, disabled := PolicyOnDemand, false
	if err := p.Alter(ctx, PolicyChanges{EvaluationMode: &demand, IsEnabled: &disabled}); err != nil {
		t.Fatalf("take the policy off schedule: %v", err)
	}
	s, err := srv.ScheduleByUID(ctx, p.ScheduleUID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Drop(ctx); err != nil {
		t.Fatalf("drop the schedule: %v", err)
	}
	for _, replace := range []bool{true, false} {
		if back, err = pm.ExportPolicy(ctx, p.Name); err != nil {
			t.Fatalf("export with a deleted schedule: %v", err)
		}
		if replace && (back.Schedule != nil || !strings.EqualFold(back.Policy.ScheduleUID, s.UID)) {
			t.Errorf("exported with schedule %+v, uid %q, want only the uid %s", back.Schedule, back.Policy.ScheduleUID, s.UID)
		}
		back.Policy.ScheduleUID = s.UID // the replace cleared it on the server
		data, err := FormatPolicyFile(back)
		if err != nil {
			t.Fatal(err)
		}
		if !replace {
			if err := p.Drop(ctx); err != nil {
				t.Fatal(err)
			}
		}
		got, err := pm.ImportPolicy(ctx, parsePolicyTestFile(t, data), PolicyImportOptions{Replace: replace})
		if err != nil {
			t.Fatalf("import with a deleted schedule, replace %t: %v", replace, err)
		}
		if p, err = pm.PolicyByName(ctx, got.Name); err != nil || p.ScheduleUID != "" || p.EvaluationMode != PolicyOnDemand {
			t.Fatalf("imported with a deleted schedule, replace %t: %+v, %v", replace, p, err)
		}
	}

	// A failure at the very end takes the rest back: the server vets the level
	// of a policy evaluated on change last.
	left(ctx, true)
	_, f = file("schedule")
	f.Policy.EvaluationMode, f.Policy.RootCondition = PolicyOnChangeLogOnly, ""
	f.Conditions = []CreatePolicyConditionRequest{f.Conditions[0], f.Conditions[2]}
	f.Conditions[1].Expression = &PolicyOperator{Op: "=", Left: &PolicyAttribute{Name: "Owner", TypeClass: "String"}, Right: &PolicyConstant{Type: "System.String", Value: "x"}}
	if _, err := pm.ImportPolicy(ctx, f, PolicyImportOptions{}); err == nil {
		t.Error("a level restricted by owner was accepted on change")
	} else if se, ok := AsSQLError(err); !ok || se.Number != 34016 {
		t.Errorf("a level restricted by owner on change: %v, want Msg 34016", err)
	}
	if names := left(ctx, false); len(names) > 0 {
		t.Errorf("the failed import left %q", names)
	}

	// PolicyAdministratorRole imports, schedule included; public, who reads
	// policies, cannot export one with a schedule.
	const login, password = pre + "login", "Aa1!gosmo_live"
	exec := func(ctx context.Context, q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	drop := func(ctx context.Context) {
		exec(ctx, "EXEC msdb.sys.sp_executesql N'IF USER_ID(N''"+login+"'') IS NOT NULL DROP USER "+login+"'; IF SUSER_ID(N'"+login+"') IS NOT NULL DROP LOGIN "+login)
	}
	drop(ctx)
	t.Cleanup(func() { drop(context.Background()) })
	exec(ctx, "CREATE LOGIN "+login+" WITH PASSWORD = '"+password+"', CHECK_POLICY = OFF; GRANT VIEW SERVER STATE TO "+login)
	exec(ctx, "EXEC msdb.sys.sp_executesql N'CREATE USER "+login+"; ALTER ROLE PolicyAdministratorRole ADD MEMBER "+login+"'")
	dsn, err := url.Parse(*liveDSN)
	if err != nil {
		t.Fatal(err)
	}
	dsn.User = url.UserPassword(login, password)
	lowDB, err := sql.Open("sqlserver", dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	defer lowDB.Close()
	low, err := NewServer(ctx, lowDB)
	if err != nil {
		t.Fatal(err)
	}
	_, f = file("schedule")
	if _, err := low.Policies().ImportPolicy(ctx, f, PolicyImportOptions{State: PolicyImportDisable}); err != nil {
		t.Errorf("import as a policy administrator: %v", err)
	}
	if _, err := low.Policies().ExportPolicy(ctx, f.Policy.Name); err != nil {
		t.Errorf("export as a policy administrator: %v", err)
	}
	exec(ctx, "EXEC msdb.sys.sp_executesql N'ALTER ROLE PolicyAdministratorRole DROP MEMBER "+login+"'")
	if _, err := low.Policies().ExportPolicy(ctx, f.Policy.Name); err == nil {
		t.Error("public exported a policy without its schedule")
	} else if se, ok := AsSQLError(err); !ok || se.Number != 229 {
		t.Errorf("export as public: %v, want Msg 229", err)
	}

	// Every system policy has a form, and one that validates.
	policies, err := pm.Policies(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range policies {
		if !p.IsSystem {
			continue
		}
		f, err := pm.ExportPolicy(ctx, p.Name)
		if err != nil {
			t.Errorf("export %s: %v", p.Name, err)
			continue
		}
		data, err := FormatPolicyFile(f)
		if err == nil {
			_, err = ParsePolicyFile(data)
		}
		if err != nil {
			t.Errorf("%s: %v", p.Name, err)
		}
	}
}
