package gosmo

import (
	"context"
	"database/sql/driver"
	"errors"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

// Every statement here ran against 13, 14 and 17 in
// TestLivePolicyManagementWrites; these pin the text.

const (
	// @Name = 'o''b' as Microsoft's library writes it, quote doubled.
	policyTestExprXML = "<Operator>\r\n  <TypeClass>Bool</TypeClass>\r\n  <OpType>EQ</OpType>\r\n  <Count>2</Count>\r\n" +
		"  <Attribute>\r\n    <TypeClass>String</TypeClass>\r\n    <Name>Name</Name>\r\n  </Attribute>\r\n" +
		"  <Constant>\r\n    <TypeClass>String</TypeClass>\r\n    <ObjType>System.String</ObjType>\r\n    <Value>o''b</Value>\r\n  </Constant>\r\n</Operator>"
	policyTestSchedule = "11111111-2222-3333-4444-555555555555"
)

func policyTestExpr() PolicyExpr {
	return &PolicyOperator{Op: "=", Left: &PolicyAttribute{Name: "Name", TypeClass: "String"},
		Right: &PolicyConstant{Type: "System.String", Value: "o'b"}}
}

type policyWriteCase struct {
	name  string
	write func(ctx context.Context) error
	want  []string
}

func runPolicyWriteCases(t *testing.T, cases []policyWriteCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := rgStatements(t, c.write); !slices.Equal(got, c.want) {
				t.Errorf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

func TestPolicyConditionStatementShapes(t *testing.T) {
	pm := (&Server{}).Policies()
	c := pm.ConditionRef("o'c")
	expr := "@expression = N'" + strings.ReplaceAll(policyTestExprXML, "'", "''") + "', @is_name_condition = 1, @obj_name = N'o''b'"
	runPolicyWriteCases(t, []policyWriteCase{
		{"create", func(ctx context.Context) error {
			return errOnly(pm.CreateCondition(ctx, CreatePolicyConditionRequest{Name: "o'c", Facet: "Database", Expression: policyTestExpr(), Description: "d'e"}))
		}, []string{"EXEC msdb.dbo.sp_syspolicy_add_condition @name = N'o''c', @description = N'd''e', @facet = N'Database', " + expr}},
		// An expression that is not a name condition must clear the fields of
		// one that was.
		{"alter expression", func(ctx context.Context) error {
			return c.Alter(ctx, PolicyConditionChanges{Expression: policyTestExpr()})
		}, []string{atomicBatch([]string{"EXEC msdb.dbo.sp_syspolicy_update_condition @name = N'o''c', " + expr})}},
		{"alter description", func(ctx context.Context) error { return c.Alter(ctx, PolicyConditionChanges{Description: new("")}) },
			[]string{atomicBatch([]string{"EXEC msdb.dbo.sp_syspolicy_update_condition @name = N'o''c', @description = N''"})}},
		{"alter nothing", func(ctx context.Context) error { return c.Alter(ctx, PolicyConditionChanges{}) }, nil},
		{"rename", func(ctx context.Context) error { return c.Rename(ctx, "n'w") },
			[]string{"EXEC msdb.dbo.sp_syspolicy_rename_condition @name = N'o''c', @new_name = N'n''w'"}},
		{"drop", c.Drop, []string{"EXEC msdb.dbo.sp_syspolicy_delete_condition @name = N'o''c'"}},
	})
}

func TestPolicyCategoryAndConfigurationStatementShapes(t *testing.T) {
	pm := (&Server{}).Policies()
	c := pm.CategoryRef("o'c")
	runPolicyWriteCases(t, []policyWriteCase{
		{"create", func(ctx context.Context) error {
			return errOnly(pm.CreateCategory(ctx, CreatePolicyCategoryRequest{Name: "o'c", MandateDatabaseSubscriptions: true}))
		}, []string{"EXEC msdb.dbo.sp_syspolicy_add_policy_category @name = N'o''c', @mandate_database_subscriptions = 1, @policy_category_id = 0"}},
		{"mandate", func(ctx context.Context) error { return c.SetMandateDatabaseSubscriptions(ctx, false) },
			[]string{"EXEC msdb.dbo.sp_syspolicy_update_policy_category @name = N'o''c', @mandate_database_subscriptions = 0"}},
		{"rename", func(ctx context.Context) error { return c.Rename(ctx, "n'w") },
			[]string{"EXEC msdb.dbo.sp_syspolicy_rename_policy_category @name = N'o''c', @new_name = N'n''w'"}},
		{"drop", c.Drop, []string{"EXEC msdb.dbo.sp_syspolicy_delete_policy_category @name = N'o''c'"}},
		{"configuration", func(ctx context.Context) error {
			return pm.SetConfiguration(ctx, PolicyConfigurationChanges{Enabled: new(false), HistoryRetentionDays: new(7), LogOnSuccess: new(true)})
		}, []string{atomicBatch([]string{
			"EXEC msdb.dbo.sp_syspolicy_configure @name = N'Enabled', @value = 0",
			"EXEC msdb.dbo.sp_syspolicy_configure @name = N'HistoryRetentionInDays', @value = 7",
			"EXEC msdb.dbo.sp_syspolicy_configure @name = N'LogOnSuccess', @value = 1",
		})}},
		{"configuration, nothing", func(ctx context.Context) error { return pm.SetConfiguration(ctx, PolicyConfigurationChanges{}) }, nil},
	})
}

func TestPolicyStatementShapes(t *testing.T) {
	const (
		addTarget  = "EXEC msdb.dbo.sp_syspolicy_add_target_set @object_set_name = N'o''p_ObjectSet', "
		addLevel   = "EXEC msdb.dbo.sp_syspolicy_add_target_set_level @target_set_id = @target_set_id, "
		declareSet = "DECLARE @target_set_id int"
		schedule   = "DECLARE @schedule_uid uniqueidentifier = (SELECT schedule_uid FROM msdb.dbo.syspolicy_policies WHERE name = N'o''p')"
		update     = "EXEC msdb.dbo.sp_syspolicy_update_policy @name = N'o''p', "
	)
	checked := func(exec string) []string {
		return []string{"DECLARE @policy_result int", "EXEC @policy_result = " + strings.TrimPrefix(exec, "EXEC "),
			"IF @policy_result <> 0 RAISERROR(N'The check condition and the object set are on different facets.', 16, 1)"}
	}
	addObjectSet := func(facet string) string {
		return "EXEC msdb.dbo.sp_syspolicy_add_object_set @object_set_name = N'o''p_ObjectSet', @facet = N'" + facet + "', @object_set_id = 0"
	}
	restricted := []string{
		"DECLARE @restricted_mode int = (SELECT CASE WHEN root_condition_id IS NOT NULL AND execution_mode & 3 <> 0 THEN execution_mode END " +
			"FROM msdb.dbo.syspolicy_policies WHERE name = N'o''p')",
		"IF @restricted_mode IS NOT NULL RAISERROR(34011, 16, 1, 'root_condition', @restricted_mode)",
	}
	triggerSets := func(enabled string) []string {
		return []string{declareSet,
			addTarget + "@type_skeleton = N'Server/Database/Table/Trigger', @type = N'TRIGGER', @enabled = " + enabled + ", @target_set_id = @target_set_id OUTPUT",
			addLevel + "@type_skeleton = N'Server/Database', @level_name = N'Database', @condition_name = N'o''db', @target_set_level_id = 0",
			addLevel + "@type_skeleton = N'Server/Database/Table', @level_name = N'Table', @condition_name = N'', @target_set_level_id = 0",
			addLevel + "@type_skeleton = N'Server/Database/Table/Trigger', @level_name = N'Trigger', @condition_name = N'', @target_set_level_id = 0",
			addTarget + "@type_skeleton = N'Server/Database/View/Trigger', @type = N'TRIGGER', @enabled = 0, @target_set_id = @target_set_id OUTPUT",
			addLevel + "@type_skeleton = N'Server/Database', @level_name = N'Database', @condition_name = N'', @target_set_level_id = 0",
			addLevel + "@type_skeleton = N'Server/Database/View', @level_name = N'View', @condition_name = N'', @target_set_level_id = 0",
			addLevel + "@type_skeleton = N'Server/Database/View/Trigger', @level_name = N'Trigger', @condition_name = N'', @target_set_level_id = 0",
		}
	}
	noTriggerSets := triggerSets("0")
	noTriggerSets[2] = strings.Replace(noTriggerSets[2], "N'o''db'", "N''", 1)
	trigger := []PolicyTargetSpec{{TypeSkeleton: "Server/Database/Table/Trigger", IsEnabled: true,
		Levels: []PolicyTargetLevelSpec{{TypeSkeleton: "Server/Database", Condition: "o'db"}}}}

	pm := captureServer(t, 17).Policies()
	p := pm.PolicyRef("o'p")
	alter := func(o PolicyChanges) func(context.Context) error {
		return func(ctx context.Context) error { return p.Alter(ctx, o) }
	}
	batch := func(parts ...[]string) []string { return []string{atomicBatch(slices.Concat(parts...))} }
	runPolicyWriteCases(t, []policyWriteCase{
		{"create", func(ctx context.Context) error {
			return errOnly(pm.CreatePolicy(ctx, CreatePolicyRequest{Name: "o'p", Condition: "c'c", Facet: "Trigger", Targets: trigger,
				EvaluationMode: PolicyOnSchedule, IsEnabled: true, ScheduleUID: policyTestSchedule, RootCondition: "r'c", Category: "k'c",
				Description: "d'd", HelpText: "h'h", HelpLink: "l'l"}))
		}, batch([]string{addObjectSet("Trigger")},
			checked("EXEC msdb.dbo.sp_syspolicy_add_policy @name = N'o''p', @condition_name = N'c''c', @policy_category = N'k''c', "+
				"@description = N'd''d', @help_text = N'h''h', @help_link = N'l''l', @schedule_uid = N'"+policyTestSchedule+"', "+
				"@execution_mode = 4, @is_enabled = 1, @root_condition_name = N'r''c', @object_set = N'o''p_ObjectSet'"),
			triggerSets("1"))},
		// The server vets the levels of a policy it already has, and its use
		// of ExecuteSql as it is enabled: hence last.
		{"create on change", func(ctx context.Context) error {
			return errOnly(pm.CreatePolicy(ctx, CreatePolicyRequest{Name: "o'p", Condition: "c", Facet: "IDatabaseOptions", EvaluationMode: PolicyOnChangeLogOnly, IsEnabled: true}))
		}, batch([]string{addObjectSet("IDatabaseOptions")},
			checked("EXEC msdb.dbo.sp_syspolicy_add_policy @name = N'o''p', @condition_name = N'c', @description = N'', @help_text = N'', @help_link = N'', "+
				"@execution_mode = 2, @is_enabled = 0, @object_set = N'o''p_ObjectSet'"),
			[]string{declareSet,
				addTarget + "@type_skeleton = N'Server/Database', @type = N'DATABASE', @enabled = 0, @target_set_id = @target_set_id OUTPUT",
				addLevel + "@type_skeleton = N'Server/Database', @level_name = N'Database', @condition_name = N'', @target_set_level_id = 0",
				update + "@is_enabled = 1"})},
		// The procedure clears a schedule it is not sent.
		{"enable", func(ctx context.Context) error { return p.SetEnabled(ctx, true) },
			batch([]string{schedule, update + "@schedule_uid = @schedule_uid, @is_enabled = 1"})},
		{"alter everything on the row", alter(PolicyChanges{EvaluationMode: new(PolicyOnDemand), IsEnabled: new(false), ScheduleUID: new(""),
			RootCondition: new(""), Category: new(""), Description: new("d'd"), HelpText: new("h'h"), HelpLink: new("l'l")}),
			batch([]string{update + "@execution_mode = 0, @policy_category = N'', @schedule_uid = N'00000000-0000-0000-0000-000000000000', " +
				"@description = N'd''d', @help_text = N'h''h', @help_link = N'l''l', @root_condition_name = N'', @is_enabled = 0"})},
		{"alter condition", alter(PolicyChanges{Condition: new("c'c")}),
			batch([]string{schedule,
				"DECLARE @object_set_id int = (SELECT object_set_id FROM msdb.dbo.syspolicy_policies WHERE name = N'o''p')"},
				checked(update+"@condition_name = N'c''c', @schedule_uid = @schedule_uid, @object_set_id = @object_set_id"))},
		{"alter restriction", alter(PolicyChanges{RootCondition: new("r'c"), ScheduleUID: new(policyTestSchedule)}),
			batch([]string{update + "@schedule_uid = N'" + policyTestSchedule + "', @root_condition_name = N'r''c'"}, restricted)},
		{"alter to on change", alter(PolicyChanges{EvaluationMode: new(PolicyOnChangePrevent)}),
			batch([]string{schedule, update + "@execution_mode = 1, @schedule_uid = @schedule_uid"}, restricted)},
		{"alter targets", alter(PolicyChanges{Targets: trigger[:1]}),
			batch([]string{declareSet,
				"SET @target_set_id = (SELECT ts.target_set_id FROM msdb.dbo.syspolicy_target_sets ts " +
					"JOIN msdb.dbo.syspolicy_policies p ON p.object_set_id = ts.object_set_id " +
					"WHERE p.name = N'o''p' AND ts.type_skeleton = N'Server/Database/Table/Trigger')",
				"EXEC msdb.dbo.sp_syspolicy_update_target_set @target_set_id = @target_set_id, @enabled = 1",
				"EXEC msdb.dbo.sp_syspolicy_update_target_set_level @target_set_id = @target_set_id, @type_skeleton = N'Server/Database', @condition_name = N'o''db'",
				"EXEC msdb.dbo.sp_syspolicy_update_target_set_level @target_set_id = @target_set_id, @type_skeleton = N'Server/Database/Table', @condition_name = N''",
				"EXEC msdb.dbo.sp_syspolicy_update_target_set_level @target_set_id = @target_set_id, @type_skeleton = N'Server/Database/Table/Trigger', @condition_name = N''"})},
		{"alter facet", alter(PolicyChanges{Condition: new("c'c"), Facet: "Trigger", Targets: trigger}),
			batch([]string{schedule,
				"DECLARE @is_enabled bit = (SELECT is_enabled FROM msdb.dbo.syspolicy_policies WHERE name = N'o''p')",
				addObjectSet("Trigger")},
				checked(update+"@condition_name = N'c''c', @schedule_uid = @schedule_uid, @object_set = N'o''p_ObjectSet', @is_enabled = 0"),
				triggerSets("1"),
				[]string{update + "@schedule_uid = @schedule_uid, @is_enabled = @is_enabled"})},
		{"alter facet, no targets", alter(PolicyChanges{Condition: new("c'c"), Facet: "Trigger", IsEnabled: new(true), ScheduleUID: new("")}),
			batch([]string{addObjectSet("Trigger")},
				checked(update+"@condition_name = N'c''c', @schedule_uid = N'00000000-0000-0000-0000-000000000000', @object_set = N'o''p_ObjectSet', @is_enabled = 0"),
				noTriggerSets,
				[]string{update + "@schedule_uid = N'00000000-0000-0000-0000-000000000000', @is_enabled = 1"})},
		{"alter nothing", alter(PolicyChanges{}), nil},
		{"rename", func(ctx context.Context) error { return p.Rename(ctx, "n'w") },
			batch([]string{"EXEC msdb.dbo.sp_syspolicy_rename_policy @name = N'o''p', @new_name = N'n''w'"})},
		{"drop", p.Drop, batch([]string{
			"DECLARE @object_set_id int = (SELECT object_set_id FROM msdb.dbo.syspolicy_policies WHERE name = N'o''p')",
			"EXEC msdb.dbo.sp_syspolicy_delete_policy @name = N'o''p'",
			"IF @object_set_id IS NOT NULL EXEC msdb.dbo.sp_syspolicy_delete_object_set @object_set_id = @object_set_id"})},
	})
	if p.Name != "o'p" {
		t.Errorf("a scripted rename changed the handle to %q", p.Name)
	}
}

// A policy renamed away leaves its object set's name taken. Names compare as
// the server compares them, and the name must fit sysname.
func TestPolicyObjectSetNameIsFree(t *testing.T) {
	long := strings.Repeat("a", 111) + "😀😀"
	for _, tc := range []struct {
		policy string
		taken  []string
		want   string
	}{
		{"p", nil, "p_ObjectSet"},
		{"p", []string{"P_objectset", "p_ObjectSet_2"}, "p_ObjectSet_1"},
		{"p", []string{"p_ObjectSet", "p_ObjectSet_1"}, "p_ObjectSet_2"},
		{long, nil, strings.Repeat("a", 111) + "_ObjectSet"},
	} {
		rows := make([][]driver.Value, len(tc.taken))
		for i, n := range tc.taken {
			rows[i] = []driver.Value{n}
		}
		s := policyServer(t, cannedRow{match: "SELECT object_set_name", cols: make([]string, 1), rows: rows})
		s.info.Collation = "SQL_Latin1_General_CP1_CI_AS"
		got, err := s.Policies().freeObjectSetName(t.Context(), tc.policy)
		if err != nil || got != tc.want {
			t.Errorf("name for %q with %q taken = %q, %v; want %q", tc.policy, tc.taken, got, err, tc.want)
		}
		if n := len(utf16.Encode([]rune(got))); n > 122 {
			t.Errorf("%q is %d units, no room for a number", got, n)
		}
	}
}

// sysname counts UTF-16 units, so an emoji is two of the 128.
func TestPolicyNameLength(t *testing.T) {
	pm := captureServer(t, 17).Policies()
	fits, long := strings.Repeat("a", 126)+"😀", strings.Repeat("a", 127)+"😀"
	for what, write := range map[string]func(context.Context, string) error{
		"create policy condition": func(ctx context.Context, name string) error {
			return errOnly(pm.CreateCondition(ctx, CreatePolicyConditionRequest{Name: name, Facet: "Database", Expression: policyTestExpr()}))
		},
		"rename policy condition": func(ctx context.Context, name string) error { return pm.ConditionRef("c").Rename(ctx, name) },
		"create policy": func(ctx context.Context, name string) error {
			return errOnly(pm.CreatePolicy(ctx, CreatePolicyRequest{Name: name, Condition: "c", Facet: "IDatabaseOptions"}))
		},
		"rename policy": func(ctx context.Context, name string) error { return pm.PolicyRef("p").Rename(ctx, name) },
		"create policy category": func(ctx context.Context, name string) error {
			return errOnly(pm.CreateCategory(ctx, CreatePolicyCategoryRequest{Name: name}))
		},
		"rename policy category": func(ctx context.Context, name string) error { return pm.CategoryRef("k").Rename(ctx, name) },
	} {
		captured.reset()
		err := write(t.Context(), long)
		if !errors.Is(err, ErrInvalidRequest) || !strings.HasPrefix(err.Error(), "gosmo: "+what) || !strings.Contains(err.Error(), "longer than 128") {
			t.Errorf("%s, 129 units: %v", what, err)
		}
		if q := captured.find("syspolicy"); q != "" {
			t.Errorf("%s, 129 units: sent before refusing: %s", what, q)
		}
		if got := strings.Join(rgStatements(t, func(ctx context.Context) error { return write(ctx, fits) }), "\n"); !strings.Contains(got, fits) {
			t.Errorf("%s, 128 units: sent %q", what, got)
		}
	}
}

func TestPolicyWriteRefusals(t *testing.T) {
	s := captureServer(t, 17)
	pm := s.Policies()
	valid := CreatePolicyRequest{Name: "p", Condition: "c", Facet: "IDatabaseOptions"}
	create := func(change func(*CreatePolicyRequest)) func(context.Context) error {
		return func(ctx context.Context) error {
			req := valid
			change(&req)
			return errOnly(pm.CreatePolicy(ctx, req))
		}
	}
	db := PolicyTargetSpec{TypeSkeleton: "Server/Database"}
	level := PolicyTargetLevelSpec{TypeSkeleton: "Server/Database"}
	condition := func(req CreatePolicyConditionRequest) func(context.Context) error {
		return func(ctx context.Context) error { return errOnly(pm.CreateCondition(ctx, req)) }
	}
	for name, tc := range map[string]struct {
		write func(context.Context) error
		want  error
	}{
		"condition without name":       {condition(CreatePolicyConditionRequest{Facet: "Database", Expression: policyTestExpr()}), ErrInvalidRequest},
		"condition without facet":      {condition(CreatePolicyConditionRequest{Name: "c", Expression: policyTestExpr()}), ErrInvalidRequest},
		"condition without expression": {condition(CreatePolicyConditionRequest{Name: "c", Facet: "Database"}), ErrInvalidRequest},
		"condition, bad expression":    {condition(CreatePolicyConditionRequest{Name: "c", Facet: "Database", Expression: &PolicyOperator{Op: "="}}), ErrInvalidRequest},
		"condition renamed to nothing": {func(ctx context.Context) error { return pm.ConditionRef("c").Rename(ctx, "") }, ErrInvalidRequest},
		"policy without name":          {create(func(r *CreatePolicyRequest) { r.Name = "" }), ErrInvalidRequest},
		"policy without condition":     {create(func(r *CreatePolicyRequest) { r.Condition = "" }), ErrInvalidRequest},
		"policy without facet":         {create(func(r *CreatePolicyRequest) { r.Facet = "" }), ErrInvalidRequest},
		"facet with no targets":        {create(func(r *CreatePolicyRequest) { r.Facet = "Processor" }), ErrUnsupported},
		"unknown facet":                {create(func(r *CreatePolicyRequest) { r.Facet = "Nope" }), ErrUnsupported},
		"target of another facet":      {create(func(r *CreatePolicyRequest) { r.Targets = []PolicyTargetSpec{{TypeSkeleton: "Server/Login"}} }), ErrInvalidRequest},
		"target twice":                 {create(func(r *CreatePolicyRequest) { r.Targets = []PolicyTargetSpec{db, db} }), ErrInvalidRequest},
		"target without skeleton":      {create(func(r *CreatePolicyRequest) { r.Targets = []PolicyTargetSpec{{}} }), ErrInvalidRequest},
		"level twice": {create(func(r *CreatePolicyRequest) {
			r.Targets = []PolicyTargetSpec{{TypeSkeleton: "Server/Database", Levels: []PolicyTargetLevelSpec{level, level}}}
		}), ErrInvalidRequest},
		"level of another target": {func(ctx context.Context) error {
			return pm.PolicyRef("p").Alter(ctx, PolicyChanges{Targets: []PolicyTargetSpec{{TypeSkeleton: "Server/Login", Levels: []PolicyTargetLevelSpec{level}}}})
		}, ErrInvalidRequest},
		"alter to no condition": {func(ctx context.Context) error {
			return pm.PolicyRef("p").Alter(ctx, PolicyChanges{Condition: new("")})
		}, ErrInvalidRequest},
		"alter to a facet with no targets": {func(ctx context.Context) error {
			return pm.PolicyRef("p").Alter(ctx, PolicyChanges{Condition: new("c"), Facet: "Processor"})
		}, ErrUnsupported},
		"facet without condition": {func(ctx context.Context) error {
			return pm.PolicyRef("p").Alter(ctx, PolicyChanges{Facet: "IDatabaseOptions", Targets: []PolicyTargetSpec{db}})
		}, ErrInvalidRequest},
		"policy renamed to nothing":   {func(ctx context.Context) error { return pm.PolicyRef("p").Rename(ctx, "") }, ErrInvalidRequest},
		"category without name":       {func(ctx context.Context) error { return errOnly(pm.CreateCategory(ctx, CreatePolicyCategoryRequest{})) }, ErrInvalidRequest},
		"category renamed to nothing": {func(ctx context.Context) error { return pm.CategoryRef("c").Rename(ctx, "") }, ErrInvalidRequest},
		"negative retention": {func(ctx context.Context) error {
			return pm.SetConfiguration(ctx, PolicyConfigurationChanges{HistoryRetentionDays: new(-1)})
		}, ErrInvalidRequest},
	} {
		captured.reset()
		if err := tc.write(t.Context()); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
		if q := captured.find("syspolicy"); q != "" {
			t.Errorf("%s: sent before refusing: %s", name, q)
		}
	}
}
