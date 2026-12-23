package gosmo

import (
	"context"
	"database/sql/driver"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// policyImportServer answers the reads of an import of the schedule file, whose
// names it may already have.
type policyImportServer struct {
	policy, category bool
	conditions       []cannedRow
	schedule         *CreateScheduleRequest
}

func policyConditionCanned(name, facet string, e PolicyExpr) cannedRow {
	xml, _ := FormatPolicyExpr(e)
	return cannedRow{match: "FROM   msdb.dbo.syspolicy_conditions c", arg: name, cols: make([]string, 12),
		row: []driver.Value{int64(5), name, facet, xml, "stored", false, int64(0), "", "sa", time.Time{}, "", nil}}
}

func (s policyImportServer) server(t *testing.T) *Server {
	t.Helper()
	var canned []cannedRow
	if s.policy {
		canned = append(canned, cannedRow{match: "FROM   msdb.dbo.syspolicy_policies p", cols: make([]string, 23), row: []driver.Value{
			int64(20), "gossms_w15_sched", true, false, int64(0), int64(30), "c", "Server", int64(0), "", int64(0), "", int64(7), "gossms_w15_sched_ObjectSet",
			"", "", "", "", "", "sa", time.Time{}, "", nil}})
	}
	if s.category {
		canned = append(canned, cannedRow{match: "FROM   msdb.dbo.syspolicy_policy_categories", cols: make([]string, 3), row: []driver.Value{int64(1), "cat", false}})
	}
	if q := s.schedule; q != nil {
		canned = append(canned, cannedRow{match: "sysschedules", cols: make([]string, 17), row: []driver.Value{
			int64(9), q.Name, q.Enabled, int64(q.FreqType), int64(q.FreqInterval), int64(q.FreqSubdayType), int64(q.FreqSubdayInterval),
			int64(q.FreqRelativeInterval), int64(q.FreqRecurrenceFactor), int64(timeToYYYYMMDD(q.ActiveStartDate)), int64(99991231),
			int64(q.ActiveStartTime), int64(q.ActiveEndTime), time.Time{}, time.Time{}, "sa", strings.ToUpper(q.UID)}})
	}
	return policyServer(t, append(canned, s.conditions...)...)
}

func TestPolicyImportCreatesWhatIsMissing(t *testing.T) {
	f := parsePolicyTestFile(t, policyTestFile(t, "schedule"))
	pm := policyImportServer{}.server(t).Policies()
	got := rgStatements(t, func(ctx context.Context) error {
		return errOnly(pm.ImportPolicy(ctx, f, PolicyImportOptions{}))
	})
	// The pieces are the ones the creates send: their own tests have the text.
	policy := f.Policy
	want := rgStatements(t, func(ctx context.Context) error {
		for _, c := range f.Conditions {
			if _, err := pm.CreateCondition(ctx, c); err != nil {
				return err
			}
		}
		if _, err := pm.CreateCategory(ctx, CreatePolicyCategoryRequest{Name: policy.Category, MandateDatabaseSubscriptions: true}); err != nil {
			return err
		}
		if _, err := pm.server.CreateSchedule(ctx, *f.Schedule); err != nil {
			return err
		}
		return errOnly(pm.CreatePolicy(ctx, policy))
	})
	if !slices.Equal(got, want) || len(got) != 6 {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if !strings.Contains(got[4], "@enabled = 1, @freq_type = 8,") || !strings.HasSuffix(got[4], "@schedule_uid = N'e93e31a5-91e6-4d65-9a42-6de2a39f79a6'") {
		t.Errorf("schedule = %s", got[4])
	}
}

func TestPolicyImportStates(t *testing.T) {
	schedule := parsePolicyTestFile(t, policyTestFile(t, "schedule")) // enabled
	demand := parsePolicyTestFile(t, policyTestFile(t, "server"))
	for _, tc := range []struct {
		f     *PolicyFile
		state PolicyImportState
		want  bool
	}{
		{schedule, PolicyImportPreserve, true}, {schedule, PolicyImportDisable, false}, {schedule, PolicyImportEnable, true},
		{demand, PolicyImportPreserve, false}, {demand, PolicyImportEnable, false},
	} {
		pm := policyImportServer{}.server(t).Policies()
		got := rgStatements(t, func(ctx context.Context) error {
			return errOnly(pm.ImportPolicy(ctx, tc.f, PolicyImportOptions{State: tc.state}))
		})
		if last := got[len(got)-1]; strings.Contains(last, "@is_enabled = 1") != tc.want {
			t.Errorf("%s with state %d: %s", tc.f.Policy.Name, tc.state, last)
		}
	}
	if !schedule.Policy.IsEnabled {
		t.Error("importing changed the file")
	}
}

func TestPolicyImportMeetsWhatIsThere(t *testing.T) {
	f := parsePolicyTestFile(t, policyTestFile(t, "schedule"))
	opt, srv, db := f.Conditions[0], f.Conditions[1], f.Conditions[2]
	same := []cannedRow{policyConditionCanned(opt.Name, opt.Facet, opt.Expression), policyConditionCanned(srv.Name, srv.Facet, srv.Expression)}
	other := policyConditionCanned(db.Name, db.Facet, srv.Expression)
	timed := *f.Schedule
	timed.Name, timed.Enabled = "renamed", false // still the same times
	differs := timed
	differs.FreqInterval = 4

	script := func(s policyImportServer, o PolicyImportOptions) ([]string, error) {
		pm := s.server(t).Policies()
		ctx, col := WithScript(t.Context())
		_, err := pm.ImportPolicy(ctx, f, o)
		return col.Statements(), err
	}
	for name, s := range map[string]policyImportServer{
		"policy":    {policy: true},
		"condition": {conditions: append(slices.Clone(same), other)},
	} {
		if got, err := script(s, PolicyImportOptions{}); !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), "already has a "+name) || len(got) > 0 {
			t.Errorf("an existing %s without Replace: %v, sent %q", name, err, got)
		}
	}

	// Nothing to add but the policy, whatever Replace says.
	full := policyImportServer{category: true, schedule: &timed, conditions: append(slices.Clone(same), policyConditionCanned(db.Name, db.Facet, db.Expression))}
	got, err := script(full, PolicyImportOptions{})
	if err != nil || len(got) != 1 || !strings.Contains(got[0], "sp_syspolicy_add_policy") || !strings.Contains(got[0], "@schedule_uid = N'"+f.Policy.ScheduleUID+"'") {
		t.Errorf("onto a server with everything = %q, %v", got, err)
	}

	// Replacing alters what differs, and a schedule that differs is added
	// under a new uid.
	full.policy, full.schedule, full.conditions = true, &differs, append(slices.Clone(same), other)
	got, err = script(full, PolicyImportOptions{Replace: true, State: PolicyImportDisable})
	if err != nil || len(got) != 3 {
		t.Fatalf("replace = %q, %v", got, err)
	}
	if !strings.Contains(got[0], "sp_syspolicy_update_condition @name = N'gossms_w15_db', @description = N'', @expression = ") {
		t.Errorf("condition = %s", got[0])
	}
	_, uid, _ := strings.Cut(got[1], "@schedule_uid = N'")
	uid = strings.TrimSuffix(uid, "'")
	if !strings.Contains(got[1], "sp_add_schedule") || !isGUID(uid) || uid == f.Policy.ScheduleUID {
		t.Errorf("schedule = %s", got[1])
	}
	for _, w := range []string{"@object_set_name = N'gossms_w15_sched_ObjectSet'", "sp_syspolicy_update_policy @name = N'gossms_w15_sched', @condition_name = N'gossms_w15_opt', @execution_mode = 4",
		"@policy_category = N'gossms_w15_cat & <co>'", "@schedule_uid = N'" + uid + "'", "@root_condition_name = N'gossms_w15_srv'", "@is_enabled = 0",
		"@level_name = N'Database', @condition_name = N'gossms_w15_db'"} {
		if !strings.Contains(got[2], w) {
			t.Errorf("policy lacks %s:\n%s", w, got[2])
		}
	}
	if strings.Contains(got[2], "@is_enabled = 1") {
		t.Errorf("a policy imported disabled is enabled:\n%s", got[2])
	}

	// A condition cannot move to another facet.
	moved := policyImportServer{conditions: []cannedRow{policyConditionCanned(opt.Name, "Database", opt.Expression)}}
	if got, err := script(moved, PolicyImportOptions{Replace: true}); !errors.Is(err, ErrInvalidRequest) || len(got) > 0 {
		t.Errorf("a namesake on another facet: %v, sent %q", err, got)
	}
	// A schedule only named must be there.
	f.Schedule = nil
	if _, err := script(policyImportServer{}, PolicyImportOptions{}); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("an undescribed schedule: %v", err)
	}
	if got, err := script(policyImportServer{schedule: &differs}, PolicyImportOptions{}); err != nil || strings.Contains(strings.Join(got, ""), "sp_add_schedule") {
		t.Errorf("an undescribed schedule the server has: %v, %q", err, got)
	}
}

// A policy not evaluated on schedule can keep the uid of a schedule since
// deleted, and exports with it alone: the import leaves the uid out.
func TestPolicyImportLeavesOutADeletedSchedule(t *testing.T) {
	f := parsePolicyTestFile(t, policyTestFile(t, "schedule"))
	f.Policy.EvaluationMode, f.Policy.IsEnabled = PolicyOnDemand, false
	f.Schedule = nil
	uid := f.Policy.ScheduleUID
	data, err := FormatPolicyFile(f)
	if err != nil {
		t.Fatal(err)
	}
	if f = parsePolicyTestFile(t, data); f.Schedule != nil || f.Policy.ScheduleUID != uid {
		t.Fatalf("the file reads back with schedule %+v, uid %q", f.Schedule, f.Policy.ScheduleUID)
	}
	for _, tc := range []struct {
		name   string
		server policyImportServer
		want   string // of @schedule_uid in the last statement, "" for none
	}{
		{"create", policyImportServer{}, ""},
		{"replace", policyImportServer{policy: true}, "00000000-0000-0000-0000-000000000000"},
		{"the server has it", policyImportServer{schedule: &CreateScheduleRequest{Name: "s", UID: uid}}, uid},
	} {
		pm := tc.server.server(t).Policies()
		got := rgStatements(t, func(ctx context.Context) error {
			return errOnly(pm.ImportPolicy(ctx, f, PolicyImportOptions{Replace: true}))
		})
		last := got[len(got)-1]
		if tc.want == "" && strings.Contains(last, "@schedule_uid") || !strings.Contains(last, "@schedule_uid = N'"+tc.want) && tc.want != "" {
			t.Errorf("%s: want schedule uid %q:\n%s", tc.name, tc.want, last)
		}
		if strings.Contains(strings.Join(got, ""), "sp_add_schedule") {
			t.Errorf("%s adds a schedule: %q", tc.name, got)
		}
	}
	if f.Policy.ScheduleUID != uid {
		t.Error("importing changed the file")
	}
}

// A file with no target sets replaces a policy as it creates one: with every
// target set of the facet, disabled.
func TestPolicyImportWithoutTargetSets(t *testing.T) {
	f := parsePolicyTestFile(t, policyTestFile(t, "schedule"))
	f.Policy.Targets = nil
	f.Conditions = f.Conditions[:2] // the third restricted a level
	data, err := FormatPolicyFile(f)
	if err != nil {
		t.Fatal(err)
	}
	if f = parsePolicyTestFile(t, data); len(f.Policy.Targets) > 0 || !f.Policy.IsEnabled {
		t.Fatalf("the file reads back as %+v", f.Policy)
	}
	last := func(s policyImportServer) string {
		pm := s.server(t).Policies()
		got := rgStatements(t, func(ctx context.Context) error {
			return errOnly(pm.ImportPolicy(ctx, f, PolicyImportOptions{Replace: true}))
		})
		return got[len(got)-1]
	}
	targets := func(batch string) (sets []string) {
		for line := range strings.Lines(batch) {
			if strings.Contains(line, "sp_syspolicy_add_target_set") {
				sets = append(sets, strings.TrimSpace(line))
			}
		}
		return sets
	}
	created, replaced := last(policyImportServer{}), last(policyImportServer{policy: true})
	if got, want := targets(replaced), targets(created); len(want) == 0 || !slices.Equal(got, want) {
		t.Errorf("target sets, replacing:\n%q\ncreating:\n%q", got, want)
	}
	if strings.Contains(replaced, "@enabled = 1") {
		t.Errorf("a target set is enabled:\n%s", replaced)
	}
	if on := strings.Index(replaced, "@is_enabled = 1"); on < strings.LastIndex(replaced, "sp_syspolicy_add_target_set") {
		t.Errorf("the policy is not enabled last:\n%s", replaced)
	}
}
