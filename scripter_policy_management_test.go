package gosmo

import (
	"database/sql/driver"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	policyCallRE = regexp.MustCompile(`EXEC (?:@\w+ = )?msdb\.dbo\.(sp_syspolicy_\w+) `)
	policyArgRE  = regexp.MustCompile(`^(@\w+) ?= ?(N'(?:[^']|'')*'|@?\w+(?: OUTPUT)?)(?:, )?`)
)

// policyCalls is every procedure call of a script as "proc arg=value …", sorted,
// for comparing gosmo's with SSMS's. Left out is what the two may differ in
// without meaning anything else: ids, and arguments sent as the procedure's
// default. A level is prefixed with the target set it is added to.
func policyCalls(t *testing.T, script string) []string {
	t.Helper()
	var calls []string
	target := ""
	script = strings.ReplaceAll(script, "\r\n", "\n")
	for _, m := range policyCallRE.FindAllStringSubmatchIndex(script, -1) {
		proc, rest := script[m[2]:m[3]], script[m[1]:]
		var args []string
		for {
			a := policyArgRE.FindStringSubmatch(rest)
			if a == nil {
				break
			}
			rest = rest[len(a[0]):]
			name, value := a[1], a[2]
			switch value {
			case "True":
				value = "1"
			case "False":
				value = "0"
			}
			if proc == "sp_syspolicy_add_target_set" && name == "@type_skeleton" {
				target = value
			}
			if strings.HasSuffix(name, "_id") || value == "N''" || value == "N'"+policyNoSchedule+"'" || name == "@is_enabled" && value == "0" {
				continue
			}
			args = append(args, name+"="+value)
		}
		slices.Sort(args)
		if proc == "sp_syspolicy_add_target_set_level" {
			proc = target + " " + proc
		}
		calls = append(calls, proc+" "+strings.Join(args, " "))
	}
	if len(calls) == 0 {
		t.Fatalf("no procedure call in:\n%s", script)
	}
	slices.Sort(calls)
	return calls
}

func ssmsPolicyScript(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/policy/ssms/" + file)
	if err != nil {
		t.Fatal(err)
	}
	// A Windows checkout (core.autocrlf) turns the fixture's LF into CRLF.
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

func comparePolicyCalls(t *testing.T, what, got, ssms string) {
	t.Helper()
	g, w := policyCalls(t, got), policyCalls(t, ssms)
	if !slices.Equal(g, w) {
		t.Errorf("%s:\n%s\nSSMS:\n%s", what, strings.Join(g, "\n"), strings.Join(w, "\n"))
	}
}

// The objects of testdata/policy/ssms, served as msdb stores them.
func TestPolicyScriptsMatchSSMS(t *testing.T) {
	create := ssmsPolicyScript(t, "condition_create.sql")
	_, expr, _ := strings.Cut(create, "@expression=N'")
	expr, _, _ = strings.Cut(expr, "', @is_name_condition")
	expr = strings.ReplaceAll(strings.ReplaceAll(expr, "''", "'"), "\n", "\r\n")
	when := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)

	s := policyServer(t,
		cannedRow{match: "FROM   msdb.dbo.syspolicy_policies p", cols: make([]string, 23), row: []driver.Value{
			int64(97), "gossms_w1_pol", false, false, int64(0), int64(18), "gossms_w1_cond", "IDatabaseOptions", int64(0), "",
			int64(0), "", int64(97), "gossms_w1_pol_ObjectSet", "", "", "W1 throwaway policy", "Help text", "http://example.com/w1",
			"sa", when, "", nil}},
		cannedRow{match: "FROM   msdb.dbo.syspolicy_object_sets os", cols: make([]string, 4), row: []driver.Value{
			int64(97), "gossms_w1_pol_ObjectSet", "IDatabaseOptions", false}},
		cannedRow{match: "FROM   msdb.dbo.syspolicy_target_sets ts", cols: make([]string, 10), row: []driver.Value{
			int64(97), int64(97), "Server/Database", "DATABASE", true, int64(1), "Server/Database", "Database", int64(0), ""}},
		cannedRow{match: "FROM   msdb.dbo.syspolicy_conditions c", cols: make([]string, 12), row: []driver.Value{
			int64(18), "gossms_w1_cond", "IDatabaseOptions", expr, "W1 throwaway condition", false, int64(0), "", "sa", when, "", nil}},
	)
	for _, verb := range []ScriptVerb{ScriptCreate, ScriptDrop} {
		file := map[ScriptVerb]string{ScriptCreate: "_create.sql", ScriptDrop: "_drop.sql"}[verb]
		sc := NewServerScripter(s, ScriptOptions{Verb: verb, IncludeIfNotExists: true})
		cond, err := sc.ScriptPolicyCondition(t.Context(), "gossms_w1_cond")
		if err != nil {
			t.Fatal(err)
		}
		pol, err := sc.ScriptPolicy(t.Context(), "gossms_w1_pol")
		if err != nil {
			t.Fatal(err)
		}
		if verb == ScriptDrop {
			// SSMS names neither by name.
			cond = strings.ReplaceAll(cond, "@name = N'gossms_w1_cond'", "@condition_id = 18")
			pol = strings.ReplaceAll(pol, "@name = N'gossms_w1_pol'", "@policy_id = 97")
		}
		comparePolicyCalls(t, "condition"+file, cond, ssmsPolicyScript(t, "condition"+file))
		comparePolicyCalls(t, "policy"+file, pol, ssmsPolicyScript(t, "policy"+file))
	}
}

// Object sets of more levels and targets, and one with no level, against
// Microsoft's library.
func TestPolicyObjectSetScriptsMatchSSMS(t *testing.T) {
	variants := ssmsPolicyScript(t, "dmf_variants.sql")
	for facet, enabled := range map[string]string{"IMultipartNameFacet": "", "Table": "Server/Database/Table",
		"IServerInformation": "Server", "StoredProcedure": "Server/Database/StoredProcedure"} {
		_, want, ok := strings.Cut(variants, "-- ### object set "+facet+"\n")
		if !ok {
			t.Fatalf("no object set %s", facet)
		}
		want, _, _ = strings.Cut(want, "-- ###")
		var targets []PolicyTargetSpec
		if enabled != "" {
			targets = []PolicyTargetSpec{{TypeSkeleton: enabled, IsEnabled: true}}
		}
		name := "gossms_w1_" + facet
		stmts, err := policyAddTargetsStmts(name, facet, targets)
		if err != nil {
			t.Fatal(err)
		}
		comparePolicyCalls(t, facet, policyAddObjectSetStmt(name, facet)+"\n"+strings.Join(stmts, "\n"), want)
	}
}

func TestBuildPolicyScript(t *testing.T) {
	const exists = "EXISTS (SELECT 1 FROM msdb.dbo.syspolicy_policies WHERE name = N'o''p')\n"
	p := &Policy{Name: "o'p", IsEnabled: true, EvaluationMode: PolicyOnChangeLogOnly, ConditionName: "c'c", Facet: "Processor",
		Category: "k'c", ObjectSetID: 3, ObjectSetName: "old'set"}
	// A name from before a rename, and a facet the catalogue does not describe.
	set := &PolicyObjectSet{Name: "old'set", Facet: "Processor", TargetSets: []*PolicyTargetSet{{TypeSkeleton: "Server/Database", Type: "DATABASE",
		IsEnabled: true, Levels: []*PolicyTargetSetLevel{{TypeSkeleton: "Server/Database", Name: "Database", ConditionName: "l'c"}}}}}
	batch := atomicBatch([]string{
		"EXEC msdb.dbo.sp_syspolicy_add_object_set @object_set_name = N'old''set', @facet = N'Processor', @object_set_id = 0",
		"DECLARE @policy_result int",
		"EXEC @policy_result = msdb.dbo.sp_syspolicy_add_policy @name = N'o''p', @condition_name = N'c''c', @policy_category = N'k''c', " +
			"@description = N'', @help_text = N'', @help_link = N'', @execution_mode = 2, @is_enabled = 0, @object_set = N'old''set'",
		"IF @policy_result <> 0 RAISERROR(N'The check condition and the object set are on different facets.', 16, 1)",
		"DECLARE @target_set_id int",
		"EXEC msdb.dbo.sp_syspolicy_add_target_set @object_set_name = N'old''set', @type_skeleton = N'Server/Database', @type = N'DATABASE', " +
			"@enabled = 1, @target_set_id = @target_set_id OUTPUT",
		"EXEC msdb.dbo.sp_syspolicy_add_target_set_level @target_set_id = @target_set_id, @type_skeleton = N'Server/Database', " +
			"@level_name = N'Database', @condition_name = N'l''c', @target_set_level_id = 0",
		"EXEC msdb.dbo.sp_syspolicy_update_policy @name = N'o''p', @is_enabled = 1",
	})
	drop := "IF " + exists + "BEGIN\n" + atomicBatch([]string{
		"DECLARE @object_set_id int = (SELECT object_set_id FROM msdb.dbo.syspolicy_policies WHERE name = N'o''p')",
		"EXEC msdb.dbo.sp_syspolicy_delete_policy @name = N'o''p'",
		"IF @object_set_id IS NOT NULL EXEC msdb.dbo.sp_syspolicy_delete_object_set @object_set_id = @object_set_id",
	}) + "\nEND\nGO\n"
	guarded := "IF NOT " + exists + "BEGIN\n" + batch + "\nEND\nGO\n"
	for _, tc := range []struct {
		name string
		opts ScriptOptions
		want string
	}{
		{"create", ScriptOptions{}, batch + "\nGO\n"},
		{"guarded", ScriptOptions{IncludeIfNotExists: true}, guarded},
		{"drop", ScriptOptions{Verb: ScriptDrop}, drop},
		{"drop and create", ScriptOptions{Verb: ScriptDropAndCreate, IncludeIfNotExists: true}, drop + "\n" + guarded},
	} {
		if got := buildPolicyScript(p, set, tc.opts); got != tc.want {
			t.Errorf("%s =\n%s\nwant\n%s", tc.name, got, tc.want)
		}
	}

	bare := &Policy{Name: "p", EvaluationMode: PolicyOnSchedule, IsEnabled: true, ConditionName: "c", RootConditionName: "r", ScheduleUID: policyTestSchedule}
	want := "-- The policy's SQL Server Agent schedule is not scripted. @schedule_uid must name one on this server.\n" +
		atomicBatch([]string{"EXEC msdb.dbo.sp_syspolicy_add_policy @name = N'p', @condition_name = N'c', @description = N'', @help_text = N'', " +
			"@help_link = N'', @schedule_uid = N'" + policyTestSchedule + "', @execution_mode = 4, @is_enabled = 1, @root_condition_name = N'r'"}) + "\nGO\n"
	if got := buildPolicyScript(bare, nil, ScriptOptions{}); got != want {
		t.Errorf("scheduled, no object set =\n%s\nwant\n%s", got, want)
	}
}

func TestBuildPolicyConditionScript(t *testing.T) {
	const exists = "EXISTS (SELECT 1 FROM msdb.dbo.syspolicy_conditions WHERE name = N'o''c')\n"
	// Not an expression gosmo reads: it goes out as stored.
	c := &PolicyCondition{Name: "o'c", Facet: "Database", Description: "d'd", Expression: "<New>it''s</New>", NameConditionType: 2, ObjectName: "x'%"}
	create := "EXEC msdb.dbo.sp_syspolicy_add_condition @name = N'o''c', @description = N'd''d', @facet = N'Database', " +
		"@expression = N'<New>it''''s</New>', @is_name_condition = 2, @obj_name = N'x''%';\nGO\n"
	drop := "IF " + exists + "    EXEC msdb.dbo.sp_syspolicy_delete_condition @name = N'o''c';\nGO\n"
	if got := buildPolicyConditionScript(c, ScriptOptions{}); got != create {
		t.Errorf("create =\n%s\nwant\n%s", got, create)
	}
	want := drop + "\nIF NOT " + exists + create
	if got := buildPolicyConditionScript(c, ScriptOptions{Verb: ScriptDropAndCreate, IncludeIfNotExists: true}); got != want {
		t.Errorf("drop and create =\n%s\nwant\n%s", got, want)
	}
}
