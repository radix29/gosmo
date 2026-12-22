//go:build livedb

// Live Policy Management scripts: every condition and policy on the server,
// system ones included, scripted under a throwaway name, run and read back;
// then an enabled on-change policy and a scheduled one through CREATE, DROP AND
// CREATE and DROP, each run twice.
//
//	go test -tags livedb . -run TestLivePolicyScripts -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// The enabled policy only logs, and is restricted to a database that does not
// exist.
package gosmo

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLivePolicyScripts(t *testing.T) {
	db, ctx, done := liveDB(t)
	t.Cleanup(done) // registered first, so it runs after every drop below
	srv, err := NewServer(ctx, db)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	pm := srv.Policies()
	tempdb := srv.DatabaseRef("tempdb") // a script must run from any database
	const pre = "gosmo_live_polscr"
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	sweep := func(ctx context.Context) error {
		policies, err := pm.Policies(ctx)
		errs := []error{err}
		for _, p := range policies {
			if strings.HasPrefix(p.Name, pre) {
				errs = append(errs, p.Drop(ctx))
			}
		}
		conds, err := pm.Conditions(ctx)
		errs = append(errs, err)
		for _, c := range conds {
			if strings.HasPrefix(c.Name, pre) {
				errs = append(errs, c.Drop(ctx))
			}
		}
		_, err = db.ExecContext(ctx, `IF EXISTS (SELECT 1 FROM msdb.dbo.sysschedules WHERE name = N'`+pre+`_sched') EXEC msdb.dbo.sp_delete_schedule @schedule_name = N'`+pre+`_sched'`)
		return errors.Join(append(errs, err)...)
	}
	must("drop leftovers", sweep(ctx))
	t.Cleanup(func() {
		if err := sweep(context.Background()); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})

	// plain drops from a copy what the server assigns.
	plainPolicy := func(p Policy) Policy {
		p.ID, p.ObjectSetID, p.JobID, p.IsSystem = 0, 0, "", false
		p.CreatedBy, p.ModifiedBy, p.CreateDate, p.ModifyDate = "", "", time.Time{}, time.Time{}
		return p
	}
	plainCondition := func(c PolicyCondition) PolicyCondition {
		c.ID, c.IsSystem = 0, false
		c.CreatedBy, c.ModifiedBy, c.CreateDate, c.ModifyDate = "", "", time.Time{}, time.Time{}
		return c
	}
	plainSet := func(o *PolicyObjectSet) []PolicyTargetSet {
		var out []PolicyTargetSet
		if o == nil {
			return out
		}
		for _, ts := range o.TargetSets {
			c := *ts
			c.ID, c.Levels = 0, nil
			for _, l := range ts.Levels {
				l := *l
				l.ID = 0
				c.Levels = append(c.Levels, &l)
			}
			out = append(out, c)
		}
		return out
	}
	objectSet := func(p *Policy) *PolicyObjectSet {
		t.Helper()
		if p.ObjectSetID == 0 {
			return nil
		}
		o, err := pm.ObjectSetByName(ctx, p.ObjectSetName)
		must("ObjectSetByName", err)
		return o
	}

	// -- Everything the server has ---------------------------------------------------
	opts := DefaultScriptOptions()
	conds, err := pm.Conditions(ctx)
	must("Conditions", err)
	for _, c := range conds {
		want := *c
		want.Name = pre + "_copy"
		liveRunScript(t, tempdb, ctx, buildPolicyConditionScript(&want, opts))
		got, err := pm.ConditionByName(ctx, want.Name)
		must("read copy of "+c.Name, err)
		if plainCondition(*got) != plainCondition(want) {
			t.Errorf("condition %q replayed as %+v\nwant %+v", c.Name, *got, want)
		}
		must("drop copy", got.Drop(ctx))
	}
	policies, err := pm.Policies(ctx)
	must("Policies", err)
	for _, p := range policies {
		want, set := *p, objectSet(p)
		want.Name, want.IsEnabled = pre+"_copy", false
		if set != nil {
			set.Name, want.ObjectSetName = pre+"_copy_set", pre+"_copy_set"
		}
		liveRunScript(t, tempdb, ctx, buildPolicyScript(&want, set, opts))
		got, err := pm.PolicyByName(ctx, want.Name)
		must("read copy of "+p.Name, err)
		if plainPolicy(*got) != plainPolicy(want) || !reflect.DeepEqual(plainSet(objectSet(got)), plainSet(set)) {
			t.Errorf("policy %q replayed as %+v\nwant %+v", p.Name, *got, want)
		}
		must("drop copy", got.Drop(ctx))
	}
	t.Logf("replayed %d conditions and %d policies", len(conds), len(policies))

	// -- Our own, by every verb ----------------------------------------------------------
	check, err := pm.CreateCondition(ctx, CreatePolicyConditionRequest{Name: pre + "_ch'eck", Facet: "IMultipartNameFacet",
		Expression: livePolicyNameExpr("LIKE", "it's%"), Description: "line 1\r\nline 'two'"})
	must("create check", err)
	level, err := pm.CreateCondition(ctx, CreatePolicyConditionRequest{Name: pre + "_level", Facet: "Database", Expression: livePolicyNameExpr("=", pre+"_no_such_db")})
	must("create level", err)
	must("create schedule", errOnly(db.ExecContext(ctx, `EXEC msdb.dbo.sp_add_schedule @schedule_name = N'`+pre+`_sched', @enabled = 0, @freq_type = 1, @active_start_date = 20990101`)))
	var schedule string
	must("read schedule", db.QueryRowContext(ctx, `SELECT CONVERT(nvarchar(36), schedule_uid) FROM msdb.dbo.sysschedules WHERE name = N'`+pre+`_sched'`).Scan(&schedule))
	target := []PolicyTargetSpec{{TypeSkeleton: "Server/Database/Table", IsEnabled: true,
		Levels: []PolicyTargetLevelSpec{{TypeSkeleton: "Server/Database", Condition: level.Name}}}}

	script := func(verb ScriptVerb, gen func(*ServerScripter) (string, error)) string {
		t.Helper()
		o := opts
		o.Verb = verb
		s, err := gen(NewServerScripter(srv, o))
		must("script", err)
		return s
	}
	for _, req := range []CreatePolicyRequest{
		{Name: pre + "_on'change", EvaluationMode: PolicyOnChangeLogOnly, IsEnabled: true, HelpText: "h'h"},
		{Name: pre + "_scheduled", EvaluationMode: PolicyOnSchedule, IsEnabled: true, ScheduleUID: schedule, RootCondition: "IsHadrEnabled"},
	} {
		req.Condition, req.Facet, req.Targets = check.Name, "IMultipartNameFacet", target
		// Renamed, so that the object set does not carry the policy's name.
		final := req.Name
		req.Name += "_old"
		p, err := pm.CreatePolicy(ctx, req)
		must("CreatePolicy", err)
		must("Rename", p.Rename(ctx, final))
		p, err = pm.PolicyByName(ctx, final)
		must("PolicyByName", err)
		want, wantSet := plainPolicy(*p), plainSet(objectSet(p))

		gen := func(sc *ServerScripter) (string, error) { return sc.ScriptPolicy(ctx, final) }
		create, drop, both := script(ScriptCreate, gen), script(ScriptDrop, gen), script(ScriptDropAndCreate, gen)
		same := func(what string) *Policy {
			t.Helper()
			got, err := pm.PolicyByName(ctx, final)
			must(what, err)
			if plainPolicy(*got) != want || !reflect.DeepEqual(plainSet(objectSet(got)), wantSet) {
				t.Errorf("%s: %+v\nwant %+v", what, *got, want)
			}
			return got
		}
		liveRunScript(t, tempdb, ctx, create)
		if got := same("guarded create"); got.ID != p.ID {
			t.Errorf("a guarded CREATE replaced policy %s", final)
		}
		liveRunScript(t, tempdb, ctx, both)
		if got := same("drop and create"); got.ID == p.ID {
			t.Errorf("DROP AND CREATE left policy %s alone", final)
		}
		liveRunScript(t, tempdb, ctx, drop)
		liveRunScript(t, tempdb, ctx, drop)
		if _, err := pm.PolicyByName(ctx, final); !errors.Is(err, ErrNotFound) {
			t.Errorf("after DROP: %v, want ErrNotFound", err)
		}
		if _, err := pm.ObjectSetByName(ctx, want.ObjectSetName); !errors.Is(err, ErrNotFound) {
			t.Errorf("object set after DROP: %v, want ErrNotFound", err)
		}
		liveRunScript(t, tempdb, ctx, create)
		must("drop", same("create").Drop(ctx))
	}

	gen := func(sc *ServerScripter) (string, error) { return sc.ScriptPolicyCondition(ctx, check.Name) }
	both, drop := script(ScriptDropAndCreate, gen), script(ScriptDrop, gen)
	liveRunScript(t, tempdb, ctx, both)
	got, err := pm.ConditionByName(ctx, check.Name)
	must("ConditionByName", err)
	if got.ID == check.ID || plainCondition(*got) != plainCondition(*check) {
		t.Errorf("condition after DROP AND CREATE = %+v\nwant %+v", *got, *check)
	}
	liveRunScript(t, tempdb, ctx, drop)
	liveRunScript(t, tempdb, ctx, drop)
	if _, err := pm.ConditionByName(ctx, check.Name); !errors.Is(err, ErrNotFound) {
		t.Errorf("condition after DROP: %v, want ErrNotFound", err)
	}
}
