//go:build livedb

// Live Policy-Based Management reads: build a throwaway category, two
// conditions, an object set and a disabled on-demand policy with the raw
// msdb.dbo.sp_syspolicy_* procedures, log one evaluation of it, and read
// everything back through gosmo — then what a login with no rights sees.
//
//	go test -tags livedb . -run TestLivePolicyManagement -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// The policy is never enabled and nothing server-wide is changed.
package gosmo

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	livePolicy         = "gosmo_live_policy"
	livePolicyCheck    = "gosmo_live_policy_check"
	livePolicyLevel    = "gosmo_live_policy_level"
	livePolicySet      = "gosmo_live_policy_ObjectSet"
	livePolicyCategory = "gosmo_live_policy_category"
	livePolicyLogin    = "gosmo_live_policy_login"
	livePolicyAdmin    = "gosmo_live_policy_admin"
	livePolicyPassword = "P@ssw0rd_gosmo_live_policy"

	// @AutoClose = False() and @Name = 'x', as SSMS writes them.
	livePolicyCheckExpr = `<Operator><TypeClass>Bool</TypeClass><OpType>EQ</OpType><Count>2</Count>` +
		`<Attribute><TypeClass>Bool</TypeClass><Name>AutoClose</Name></Attribute>` +
		`<Function><TypeClass>Bool</TypeClass><FunctionType>False</FunctionType><ReturnType>Bool</ReturnType><Count>0</Count></Function></Operator>`
	livePolicyLevelExpr = `<Operator><TypeClass>Bool</TypeClass><OpType>EQ</OpType><Count>2</Count>` +
		`<Attribute><TypeClass>String</TypeClass><Name>Name</Name></Attribute>` +
		`<Constant><TypeClass>String</TypeClass><ObjType>System.String</ObjType><Value>x</Value></Constant></Operator>`
)

func TestLivePolicyManagementReads(t *testing.T) {
	db, ctx, done := liveDB(t)
	t.Cleanup(done) // registered first, so it runs after every drop below

	srv, err := NewServer(ctx, db)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	pm := srv.Policies()

	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	// drop removes every fixture that exists, so it clears a crashed run's
	// leftovers and is the cleanup too. The policy goes first: it holds the
	// rest.
	drop := func(ctx context.Context) error {
		_, err := db.ExecContext(ctx, `
IF EXISTS (SELECT 1 FROM msdb.dbo.syspolicy_policies WHERE name = @p1) EXEC msdb.dbo.sp_syspolicy_delete_policy @name = @p1;
IF EXISTS (SELECT 1 FROM msdb.dbo.syspolicy_object_sets WHERE object_set_name = @p2) EXEC msdb.dbo.sp_syspolicy_delete_object_set @object_set_name = @p2;
IF EXISTS (SELECT 1 FROM msdb.dbo.syspolicy_conditions WHERE name = @p3) EXEC msdb.dbo.sp_syspolicy_delete_condition @name = @p3;
IF EXISTS (SELECT 1 FROM msdb.dbo.syspolicy_conditions WHERE name = @p4) EXEC msdb.dbo.sp_syspolicy_delete_condition @name = @p4;
DECLARE @sub int = (SELECT MAX(s.policy_category_subscription_id) FROM msdb.dbo.syspolicy_policy_category_subscriptions s
                    JOIN msdb.dbo.syspolicy_policy_categories pc ON pc.policy_category_id = s.policy_category_id WHERE pc.name = @p5);
IF @sub IS NOT NULL EXEC msdb.dbo.sp_syspolicy_delete_policy_category_subscription @policy_category_subscription_id = @sub;
IF EXISTS (SELECT 1 FROM msdb.dbo.syspolicy_policy_categories WHERE name = @p5) EXEC msdb.dbo.sp_syspolicy_delete_policy_category @name = @p5;`,
			livePolicy, livePolicySet, livePolicyCheck, livePolicyLevel, livePolicyCategory)
		return err
	}
	if err := drop(ctx); err != nil {
		t.Fatalf("drop leftovers: %v", err)
	}
	t.Cleanup(func() {
		if err := drop(context.Background()); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})

	// -- Fixtures ---------------------------------------------------------------
	exec(`DECLARE @id int; EXEC msdb.dbo.sp_syspolicy_add_policy_category @name = @p1,
     @mandate_database_subscriptions = 0, @policy_category_id = @id OUTPUT`, livePolicyCategory)
	addCondition := func(name, facet, expr string) {
		t.Helper()
		exec(`DECLARE @id int; EXEC msdb.dbo.sp_syspolicy_add_condition @name = @p1, @description = N'gosmo live',
     @facet = @p2, @expression = @p3, @is_name_condition = 0, @obj_name = N'', @condition_id = @id OUTPUT`, name, facet, expr)
	}
	addCondition(livePolicyCheck, "IDatabaseOptions", livePolicyCheckExpr)
	addCondition(livePolicyLevel, "Database", livePolicyLevelExpr)
	exec(`DECLARE @os int, @ts int;
EXEC msdb.dbo.sp_syspolicy_add_object_set @object_set_name = @p1, @facet = N'IDatabaseOptions', @object_set_id = @os OUTPUT;
EXEC msdb.dbo.sp_syspolicy_add_target_set @object_set_name = @p1, @type_skeleton = N'Server/Database', @type = N'DATABASE',
     @enabled = 1, @target_set_id = @ts OUTPUT;
EXEC msdb.dbo.sp_syspolicy_add_target_set_level @target_set_id = @ts, @type_skeleton = N'Server/Database',
     @level_name = N'Database', @condition_name = @p2, @target_set_level_id = 0;`, livePolicySet, livePolicyLevel)
	exec(`DECLARE @id int; EXEC msdb.dbo.sp_syspolicy_add_policy @name = @p1, @condition_name = @p2, @policy_category = @p3,
     @description = N'desc', @help_text = N'help', @help_link = N'http://example.com', @execution_mode = 0, @is_enabled = 0,
     @policy_id = @id OUTPUT, @root_condition_name = N'IsHadrEnabled', @object_set = @p4`,
		livePolicy, livePolicyCheck, livePolicyCategory, livePolicySet)

	// -- Policies ---------------------------------------------------------------
	p, err := pm.PolicyByName(ctx, livePolicy)
	if err != nil {
		t.Fatalf("PolicyByName: %v", err)
	}
	if p.IsEnabled || p.IsSystem || p.EvaluationMode != PolicyOnDemand ||
		p.ConditionName != livePolicyCheck || p.Facet != "IDatabaseOptions" || p.RootConditionName != "IsHadrEnabled" ||
		p.Category != livePolicyCategory || p.ObjectSetName != livePolicySet || p.ScheduleUID != "" || p.JobID != "" ||
		p.Description != "desc" || p.HelpText != "help" || p.HelpLink != "http://example.com" ||
		p.CreatedBy == "" || p.CreateDate.IsZero() {
		t.Errorf("PolicyByName = %+v", *p)
	}
	all, err := pm.Policies(ctx)
	if err != nil {
		t.Fatalf("Policies: %v", err)
	}
	system := 0
	for _, x := range all {
		if x.IsSystem {
			system++
		}
	}
	if system != 16 || !slices.ContainsFunc(all, func(x *Policy) bool { return *x == *p }) {
		t.Errorf("Policies: %d system policies among %d, want 16 and the fixture as PolicyByName read it", system, len(all))
	}

	// -- Conditions -------------------------------------------------------------
	conds, err := pm.Conditions(ctx)
	if err != nil {
		t.Fatalf("Conditions: %v", err)
	}
	if n := len(conds); n < 19 {
		t.Errorf("Conditions = %d, want the 17 system ones and two fixtures", n)
	}
	c, err := pm.ConditionByName(ctx, livePolicyCheck)
	if err != nil {
		t.Fatalf("ConditionByName: %v", err)
	}
	if c.Facet != "IDatabaseOptions" || c.Expression != livePolicyCheckExpr || c.Description != "gosmo live" ||
		c.IsSystem || c.NameConditionType != 0 || c.CreateDate.IsZero() || !c.ModifyDate.IsZero() {
		t.Errorf("ConditionByName = %+v", *c)
	}
	// One condition for each of the three ways a policy can use one.
	for _, name := range []string{livePolicyCheck, livePolicyLevel, "IsHadrEnabled"} {
		c, err := pm.ConditionByName(ctx, name)
		if err != nil {
			t.Fatalf("ConditionByName(%s): %v", name, err)
		}
		deps, err := c.DependentPolicies(ctx)
		if err != nil || !slices.ContainsFunc(deps, func(x *Policy) bool { return x.Name == livePolicy }) {
			t.Errorf("DependentPolicies of %s = %d policies, %v; want the fixture among them", name, len(deps), err)
		}
	}

	// -- Facets, categories, object sets, configuration ----------------------------
	facets, err := pm.Facets(ctx)
	if err != nil {
		t.Fatalf("Facets: %v", err)
	}
	i := slices.IndexFunc(facets, func(f *PolicyFacet) bool { return f.Name == "ApplicationRole" })
	if len(facets) != 96 || i < 0 || !facets[i].Supports(PolicyOnChangePrevent) {
		t.Errorf("Facets = %d with ApplicationRole at %d; want 96, and it supporting prevent", len(facets), i)
	}
	cat, err := pm.CategoryByName(ctx, livePolicyCategory)
	if err != nil || cat.MandateDatabaseSubscriptions || cat.ID != p.CategoryID {
		t.Errorf("CategoryByName = %+v, %v", cat, err)
	}
	if cats, err := pm.Categories(ctx); err != nil || !slices.ContainsFunc(cats, func(x *PolicyCategory) bool { return x.ID == cat.ID }) {
		t.Errorf("Categories = %d, %v; want the fixture among them", len(cats), err)
	}
	exec(`EXEC msdb.dbo.sp_syspolicy_add_policy_category_subscription @target_type = N'DATABASE', @target_object = N'tempdb',
     @policy_category = @p1`, livePolicyCategory)
	if subs, err := pm.CategorySubscriptions(ctx); err != nil || !slices.ContainsFunc(subs, func(x *PolicyCategorySubscription) bool {
		return x.ID != 0 && x.TargetType == "DATABASE" && x.Target == "tempdb" && x.CategoryID == cat.ID && x.Category == livePolicyCategory
	}) {
		t.Errorf("CategorySubscriptions = %d, %v; want tempdb's among them", len(subs), err)
	}
	set, err := pm.ObjectSetByName(ctx, livePolicySet)
	if err != nil {
		t.Fatalf("ObjectSetByName: %v", err)
	}
	if len(set.TargetSets) != 1 || set.Facet != "IDatabaseOptions" || set.ID != p.ObjectSetID ||
		set.TargetSets[0].Type != "DATABASE" || !set.TargetSets[0].IsEnabled ||
		len(set.TargetSets[0].Levels) != 1 || set.TargetSets[0].Levels[0].ConditionName != livePolicyLevel {
		t.Errorf("ObjectSetByName = %+v", *set)
	}
	sets, err := pm.ObjectSets(ctx)
	if err != nil {
		t.Fatalf("ObjectSets: %v", err)
	}
	for _, o := range sets {
		if len(o.TargetSets) == 0 {
			t.Errorf("object set %s has no target set", o.Name)
		}
		for _, ts := range o.TargetSets {
			if want := strings.Count(ts.TypeSkeleton, "/"); len(ts.Levels) != want {
				t.Errorf("%s: %s has %d levels, want %d", o.Name, ts.TypeSkeleton, len(ts.Levels), want)
			} else if want > 0 && ts.Levels[want-1].TypeSkeleton != ts.TypeSkeleton {
				t.Errorf("%s: innermost level of %s is %s", o.Name, ts.TypeSkeleton, ts.Levels[want-1].TypeSkeleton)
			}
		}
	}
	cfg, err := pm.Configuration(ctx)
	if err != nil {
		t.Fatalf("Configuration: %v", err)
	}
	var enabled, retention int
	var purgeJob string
	if err := db.QueryRowContext(ctx, `
SELECT (SELECT CAST(current_value AS int) FROM msdb.dbo.syspolicy_configuration WHERE name = N'Enabled'),
       (SELECT CAST(current_value AS int) FROM msdb.dbo.syspolicy_configuration WHERE name = N'HistoryRetentionInDays'),
       ISNULL((SELECT CONVERT(nvarchar(36), job_id) FROM msdb.dbo.sysjobs WHERE name = N'syspolicy_purge_history'), N'')`).
		Scan(&enabled, &retention, &purgeJob); err != nil {
		t.Fatal(err)
	}
	if cfg.Enabled != (enabled == 1) || cfg.HistoryRetentionDays != retention || cfg.PurgeHistoryJobID != purgeJob {
		t.Errorf("Configuration = %+v; want enabled %d, retention %d, purge job %s", *cfg, enabled, retention, purgeJob)
	}

	// -- History ----------------------------------------------------------------
	exec(`DECLARE @h bigint;
EXEC msdb.dbo.sp_syspolicy_log_policy_execution_start @policy_id = @p1, @is_full_run = 1, @history_id = @h OUTPUT;
EXEC msdb.dbo.sp_syspolicy_log_policy_execution_detail @history_id = @h, @target_query_expression = N'SQLSERVER:\x',
     @target_query_expression_with_id = N'SQLSERVER:\x', @result = 0, @result_detail = N'<Operator/>', @exception_message = N'detail msg';`, p.ID)
	f := PolicyHistoryFilter{PolicyID: p.ID}
	h, err := pm.History(ctx, f)
	if err != nil || len(h) != 1 {
		t.Fatalf("History = %d, %v; want the one evaluation", len(h), err)
	}
	if h[0].PolicyName != livePolicy || h[0].StartDate.IsZero() || !h[0].EndDate.IsZero() || h[0].Succeeded {
		t.Errorf("a running evaluation = %+v; want no end date and not succeeded", *h[0])
	}
	exec("EXEC msdb.dbo.sp_syspolicy_log_policy_execution_end @history_id = @p1, @result = 1", h[0].ID)
	if h, err = pm.History(ctx, f); err != nil || len(h) != 1 || h[0].EndDate.IsZero() || !h[0].Succeeded {
		t.Errorf("the finished evaluation = %+v, %v", h, err)
	}
	d, err := pm.HistoryDetails(ctx, PolicyHistoryFilter{ExecutionID: h[0].ID, FailedOnly: true})
	if err != nil || len(d) != 1 || d[0].ExecutionID != h[0].ID || d[0].PolicyName != livePolicy || d[0].Target != `SQLSERVER:\x` ||
		d[0].Succeeded || d[0].ResultDetail != "<Operator/>" || d[0].ExceptionMessage != "detail msg" {
		t.Errorf("HistoryDetails = %+v, %v", d, err)
	}
	// The bounds meet on the evaluation's own date, as the driver rounded it.
	for _, tc := range []struct {
		name string
		f    PolicyHistoryFilter
		want int
	}{
		{"failed only", PolicyHistoryFilter{PolicyID: p.ID, FailedOnly: true}, 0},
		{"since its date", PolicyHistoryFilter{PolicyID: p.ID, Since: h[0].StartDate}, 1},
		{"before its date", PolicyHistoryFilter{PolicyID: p.ID, Before: h[0].StartDate}, 0},
		{"before a second later", PolicyHistoryFilter{PolicyID: p.ID, Before: h[0].StartDate.Add(time.Second)}, 1},
	} {
		if got, err := pm.History(ctx, tc.f); err != nil || len(got) != tc.want {
			t.Errorf("History %s = %d, %v; want %d", tc.name, len(got), err, tc.want)
		}
	}

	// The server writes health state only for an enabled policy, which this one
	// must not become, so the row goes in by hand; deleting the policy clears it.
	exec(`INSERT INTO msdb.dbo.syspolicy_system_health_state_internal
     (policy_id, last_run_date, target_query_expression_with_id, target_query_expression, result)
VALUES (@p1, GETDATE(), N'SQLSERVER:\id', N'SQLSERVER:\name', 0)`, p.ID)
	if hs, err := pm.HealthState(ctx); err != nil || !slices.ContainsFunc(hs, func(x *PolicyHealthState) bool {
		return x.ID != 0 && x.PolicyID == p.ID && x.PolicyName == livePolicy && x.Target == `SQLSERVER:\name` &&
			x.TargetWithID == `SQLSERVER:\id` && !x.LastRunDate.IsZero() && !x.Succeeded
	}) {
		t.Errorf("HealthState = %d, %v; want the fixture's row", len(hs), err)
	}

	// -- Lesser logins ------------------------------------------------------------
	// Everything is public but the facets, which even
	// PolicyAdministratorRole is not granted.
	as := func(login, role string) Policies {
		t.Helper()
		dropLogin := `IF SUSER_ID(@p1) IS NOT NULL DROP LOGIN [` + login + `];
EXEC msdb.sys.sp_executesql N'IF USER_ID(N''` + login + `'') IS NOT NULL DROP USER [` + login + `]'`
		exec(dropLogin, login)
		exec("CREATE LOGIN [" + login + "] WITH PASSWORD = '" + livePolicyPassword + "', CHECK_POLICY = OFF")
		t.Cleanup(func() {
			if _, err := db.ExecContext(context.Background(), dropLogin, login); err != nil {
				t.Errorf("cleanup %s: %v", login, err)
			}
		})
		if role != "" {
			exec("EXEC msdb.sys.sp_executesql N'CREATE USER [" + login + "] FOR LOGIN [" + login + "]; " +
				"ALTER ROLE [" + role + "] ADD MEMBER [" + login + "]'")
		}
		pool := liveOpenAs(t, login, livePolicyPassword)
		t.Cleanup(func() { pool.Close() })
		s, err := NewServer(ctx, pool)
		if err != nil {
			t.Fatalf("NewServer as %s: %v", login, err)
		}
		return s.Policies()
	}
	public := as(livePolicyLogin, "")
	for name, read := range map[string]func() error{
		"Policies":       func() error { return errOnly(public.Policies(ctx)) },
		"Conditions":     func() error { return errOnly(public.Conditions(ctx)) },
		"Categories":     func() error { return errOnly(public.Categories(ctx)) },
		"ObjectSets":     func() error { return errOnly(public.ObjectSets(ctx)) },
		"Configuration":  func() error { return errOnly(public.Configuration(ctx)) },
		"History":        func() error { return errOnly(public.History(ctx, PolicyHistoryFilter{})) },
		"HistoryDetails": func() error { return errOnly(public.HistoryDetails(ctx, PolicyHistoryFilter{})) },
		"Subscriptions":  func() error { return errOnly(public.CategorySubscriptions(ctx)) },
		"HealthState":    func() error { return errOnly(public.HealthState(ctx)) },
	} {
		if err := read(); err != nil {
			t.Errorf("public %s: %v", name, err)
		}
	}
	if got, err := public.PolicyByName(ctx, livePolicy); err != nil || got.ID != p.ID {
		t.Errorf("public PolicyByName = %+v, %v; want the fixture", got, err)
	}
	if se, ok := AsSQLError(errOnly(public.Facets(ctx))); !ok || se.Number != 229 {
		t.Errorf("public Facets: want Msg 229, got %v", se)
	}
	admin := as(livePolicyAdmin, "PolicyAdministratorRole")
	if se, ok := AsSQLError(errOnly(admin.Facets(ctx))); !ok || se.Number != 229 {
		t.Errorf("PolicyAdministratorRole Facets: want Msg 229, got %v", se)
	}
	if _, err := pm.PolicyByName(ctx, livePolicy+"_absent"); !errors.Is(err, ErrNotFound) {
		t.Errorf("PolicyByName(absent) = %v, want ErrNotFound", err)
	}
}
