package gosmo

import (
	"context"
	"database/sql/driver"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// policyServer is a Server on the capture driver answering with canned.
func policyServer(t *testing.T, canned ...cannedRow) *Server {
	t.Helper()
	s := captureServer(t, 17)
	captured.reset(canned...)
	return s
}

// A target set arrives as one row per level, and one with no level (the
// server itself) as a row whose level is NULL. Neither the sets nor their
// levels may leak into a neighbour.
func TestPolicyObjectSetsGroupTheirLevels(t *testing.T) {
	const table, view = "Server/Database/Table", "Server/Database/View"
	s := policyServer(t,
		cannedRow{match: "syspolicy_object_sets os", cols: make([]string, 4), rows: [][]driver.Value{
			{int64(2), "a_set", "IServerInformation", true},
			{int64(1), "b_set", "IMultipartNameFacet", false},
		}},
		cannedRow{match: "syspolicy_target_sets ts", cols: make([]string, 10), rows: [][]driver.Value{
			{int64(1), int64(10), table, "TABLE", true, int64(100), "Server/Database", "Database", int64(7), "UserDb"},
			{int64(1), int64(10), table, "TABLE", true, int64(101), table, "Table", int64(0), ""},
			{int64(1), int64(11), view, "VIEW", false, int64(102), "Server/Database", "Database", int64(0), ""},
			{int64(1), int64(11), view, "VIEW", false, int64(103), view, "View", int64(0), ""},
			{int64(2), int64(12), "Server", "SERVER", true, nil, "", "", int64(0), ""},
		}})

	got, err := s.Policies().ObjectSets(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []*PolicyObjectSet{
		{server: s, ID: 2, Name: "a_set", Facet: "IServerInformation", IsSystem: true, TargetSets: []*PolicyTargetSet{
			{ID: 12, TypeSkeleton: "Server", Type: "SERVER", IsEnabled: true},
		}},
		{server: s, ID: 1, Name: "b_set", Facet: "IMultipartNameFacet", TargetSets: []*PolicyTargetSet{
			{ID: 10, TypeSkeleton: table, Type: "TABLE", IsEnabled: true, Levels: []*PolicyTargetSetLevel{
				{ID: 100, TypeSkeleton: "Server/Database", Name: "Database", ConditionID: 7, ConditionName: "UserDb"},
				{ID: 101, TypeSkeleton: table, Name: "Table"},
			}},
			{ID: 11, TypeSkeleton: view, Type: "VIEW", Levels: []*PolicyTargetSetLevel{
				{ID: 102, TypeSkeleton: "Server/Database", Name: "Database"},
				{ID: 103, TypeSkeleton: view, Name: "View"},
			}},
		}},
	}
	// Field by field: DeepEqual on the whole set would walk into its *Server.
	if !slices.EqualFunc(got, want, func(g, w *PolicyObjectSet) bool {
		return g.server == w.server && g.ID == w.ID && g.Name == w.Name && g.Facet == w.Facet &&
			g.IsSystem == w.IsSystem && reflect.DeepEqual(g.TargetSets, w.TargetSets)
	}) {
		t.Errorf("ObjectSets: got %+v, want %+v", got, want)
	}
}

// By name, the second read is keyed by the id the first one found.
func TestPolicyObjectSetByNameReadsOnlyItsTargets(t *testing.T) {
	s := policyServer(t, cannedRow{match: "syspolicy_object_sets os", cols: make([]string, 4),
		row: []driver.Value{int64(42), "x_set", "Table", false}})
	if _, err := s.Policies().ObjectSetByName(t.Context(), "x_set"); err != nil {
		t.Fatal(err)
	}
	q, args := captured.findArgs("syspolicy_target_sets ts")
	if !strings.Contains(q, "WHERE ts.object_set_id = @p1") || !reflect.DeepEqual(args, []any{int64(42)}) {
		t.Errorf("target set read = %q with %v; want it keyed by object set 42", q, args)
	}
}

func TestPolicyFinderNotFound(t *testing.T) {
	pm := policyServer(t).Policies()
	for name, find := range map[string]func(context.Context, string) error{
		"PolicyByName":    func(c context.Context, n string) error { return errOnly(pm.PolicyByName(c, n)) },
		"ConditionByName": func(c context.Context, n string) error { return errOnly(pm.ConditionByName(c, n)) },
		"CategoryByName":  func(c context.Context, n string) error { return errOnly(pm.CategoryByName(c, n)) },
		"ObjectSetByName": func(c context.Context, n string) error { return errOnly(pm.ObjectSetByName(c, n)) },
	} {
		if err := find(t.Context(), "absent"); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s(absent) = %v, want ErrNotFound", name, err)
		}
	}
}

// DependentPolicies keyed by id 0 would answer "no policy uses it".
func TestPolicyConditionDependentPoliciesNeedsAnID(t *testing.T) {
	s := policyServer(t)
	_, err := (&PolicyCondition{server: s, Name: "c"}).DependentPolicies(t.Context())
	if !errors.Is(err, ErrHandleNotLoaded) {
		t.Errorf("err = %v, want ErrHandleNotLoaded", err)
	}
	if q := captured.find("syspolicy"); q != "" {
		t.Errorf("queried before refusing: %s", q)
	}
}

func TestPolicyHistoryFilter(t *testing.T) {
	since := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	before := since.Add(time.Hour)
	for _, tc := range []struct {
		name string
		f    PolicyHistoryFilter
		top  string
		// where is the clause for History; HistoryDetails has the same one on
		// its own result and date columns.
		where string
		args  []any
	}{
		{"zero", PolicyHistoryFilter{}, "TOP (1000)", "", []any{}},
		{"every field", PolicyHistoryFilter{PolicyID: 5, ExecutionID: 6, FailedOnly: true, Since: since, Before: before, Max: 7}, "TOP (7)",
			" WHERE h.policy_id = @p1 AND h.history_id = @p2 AND h.result = 0" +
				" AND h.start_date >= CAST(@p3 AS datetime) AND h.start_date < CAST(@p4 AS datetime)",
			[]any{int64(5), int64(6), since, before}},
		{"before alone", PolicyHistoryFilter{Before: before}, "TOP (1000)",
			" WHERE h.start_date < CAST(@p1 AS datetime)", []any{before}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := policyServer(t)
			if _, err := s.Policies().History(t.Context(), tc.f); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Policies().HistoryDetails(t.Context(), tc.f); err != nil {
				t.Fatal(err)
			}
			detailWhere := strings.NewReplacer("h.result", "d.result", "h.start_date", "d.execution_date").Replace(tc.where)
			for _, r := range []struct{ from, tail string }{
				{"FROM   msdb.dbo.syspolicy_policy_execution_history h", "p.policy_id = h.policy_id" + tc.where + " ORDER BY h.history_id DESC"},
				{"FROM   msdb.dbo.syspolicy_policy_execution_history_details d", "p.policy_id = h.policy_id" + detailWhere + " ORDER BY d.detail_id DESC"},
			} {
				q, args := captured.findArgs(r.from)
				if !strings.Contains(q, tc.top) || !strings.HasSuffix(q, r.tail) {
					t.Errorf("query = %s\nwant %s and the tail %q", q, tc.top, r.tail)
				}
				if !reflect.DeepEqual(args, tc.args) {
					t.Errorf("args = %v, want %v", args, tc.args)
				}
			}
		})
	}
}

// Each column lands in its own field: the two target columns of a health row,
// and a subscription's target and category, are all strings and swap silently.
func TestPolicySubscriptionsAndHealthStateFillEveryField(t *testing.T) {
	ran := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	pm := policyServer(t,
		cannedRow{match: "syspolicy_policy_category_subscriptions s", cols: make([]string, 5),
			row: []driver.Value{int64(1), "DATABASE", "AppDB", int64(7), "Cat"}},
		cannedRow{match: "syspolicy_system_health_state hs", cols: make([]string, 7),
			row: []driver.Value{int64(2), int64(9), "Pol", "by name", "by id", ran, true}},
	).Policies()

	subs, err := pm.CategorySubscriptions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := []*PolicyCategorySubscription{{ID: 1, TargetType: "DATABASE", Target: "AppDB", CategoryID: 7, Category: "Cat"}}; !reflect.DeepEqual(subs, want) {
		t.Errorf("CategorySubscriptions = %+v, want %+v", subs, want)
	}
	health, err := pm.HealthState(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := []*PolicyHealthState{{ID: 2, PolicyID: 9, PolicyName: "Pol", Target: "by name", TargetWithID: "by id", LastRunDate: ran, Succeeded: true}}; !reflect.DeepEqual(health, want) {
		t.Errorf("HealthState = %+v, want %+v", health, want)
	}
}

func TestPolicyFacetSupports(t *testing.T) {
	logOnly := &PolicyFacet{Modes: PolicyOnChangeLogOnly | PolicyOnSchedule}
	for mode, want := range map[PolicyEvaluationMode]bool{
		PolicyOnDemand: true, PolicyOnChangePrevent: false, PolicyOnChangeLogOnly: true, PolicyOnSchedule: true,
	} {
		if got := logOnly.Supports(mode); got != want {
			t.Errorf("Supports(%v) = %v, want %v", mode, got, want)
		}
	}
	if none := (&PolicyFacet{}); !none.Supports(PolicyOnDemand) || none.Supports(PolicyOnSchedule) {
		t.Error("a facet with no modes must support on demand only")
	}
}
