//go:build livedb

// Live Policy-Based Management writes: every write in
// policy_management_write.go on throwaway conditions, policies and a category,
// read back each time; the server's refusals; one "On change: prevent" policy,
// restricted to a throwaway database, seen to roll a CREATE TABLE back; and the
// same writes as a PolicyAdministratorRole member.
//
//	go test -tags livedb . -run TestLivePolicyManagementWrites -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// The settings are changed only inside a transaction that is rolled back.
package gosmo

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

const livePolicyWritePrefix = "gosmo_live_polwr"

func livePolicyNameExpr(op, name string) PolicyExpr {
	return &PolicyOperator{Op: op, Left: &PolicyAttribute{Name: "Name", TypeClass: "String"},
		Right: &PolicyConstant{Type: "System.String", Value: name}}
}

func TestLivePolicyManagementWrites(t *testing.T) {
	db, ctx, done := liveDB(t)
	t.Cleanup(done) // registered first, so it runs after every drop below
	srv, err := NewServer(ctx, db)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	pm := srv.Policies()
	const (
		pre      = livePolicyWritePrefix
		database = pre + "_db"
		login    = pre + "_admin"
	)

	// sweep drops what a run leaves, by prefix; policies first, they hold the
	// rest.
	sweep := func(ctx context.Context) error {
		ours := func(name string) bool { return strings.HasPrefix(name, pre) }
		var errs []error
		policies, err := pm.Policies(ctx)
		errs = append(errs, err)
		for _, p := range policies {
			if ours(p.Name) {
				errs = append(errs, p.Drop(ctx))
			}
		}
		conds, err := pm.Conditions(ctx)
		errs = append(errs, err)
		for _, c := range conds {
			if ours(c.Name) {
				errs = append(errs, c.Drop(ctx))
			}
		}
		cats, err := pm.Categories(ctx)
		errs = append(errs, err)
		for _, c := range cats {
			if ours(c.Name) {
				errs = append(errs, c.Drop(ctx))
			}
		}
		_, err = db.ExecContext(ctx, `
IF EXISTS (SELECT 1 FROM msdb.dbo.sysschedules WHERE name = N'`+pre+`_sched') EXEC msdb.dbo.sp_delete_schedule @schedule_name = N'`+pre+`_sched';
IF DB_ID(N'`+database+`') IS NOT NULL DROP DATABASE [`+database+`];
IF SUSER_ID(N'`+login+`') IS NOT NULL DROP LOGIN [`+login+`];
EXEC msdb.sys.sp_executesql N'IF USER_ID(N''`+login+`'') IS NOT NULL DROP USER [`+login+`]'`)
		return errors.Join(append(errs, err)...)
	}
	if err := sweep(ctx); err != nil {
		t.Fatalf("drop leftovers: %v", err)
	}
	t.Cleanup(func() {
		if err := sweep(context.Background()); err != nil {
			t.Errorf("cleanup: %v", err)
		}
		sets, err := pm.ObjectSets(context.Background())
		if err != nil || slices.ContainsFunc(sets, func(o *PolicyObjectSet) bool { return strings.HasPrefix(o.Name, pre) }) {
			t.Errorf("an object set is left behind (%v)", err)
		}
	})

	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	refused := func(what string, number int32, err error) {
		t.Helper()
		if se, ok := AsSQLError(err); !ok || se.Number != number {
			t.Errorf("%s = %v, want Msg %d", what, err, number)
		}
	}
	condition := func(name, facet string, e PolicyExpr) *PolicyCondition {
		t.Helper()
		c, err := pm.CreateCondition(ctx, CreatePolicyConditionRequest{Name: pre + name, Facet: facet, Expression: e, Description: "gosmo's live"})
		must("CreateCondition "+name, err)
		return c
	}
	policy := func(name string) *Policy {
		t.Helper()
		p, err := pm.PolicyByName(ctx, pre+name)
		must("PolicyByName "+name, err)
		return p
	}
	// targets renders a policy's object set: enabled sets and level conditions.
	targets := func(p *Policy) string {
		t.Helper()
		set, err := pm.ObjectSetByName(ctx, p.ObjectSetName)
		must("ObjectSetByName", err)
		out := []string{set.Facet}
		for _, ts := range set.TargetSets {
			s := ts.TypeSkeleton
			if ts.IsEnabled {
				s += "+"
			}
			for _, l := range ts.Levels {
				if l.ConditionName != "" {
					s += " " + l.Name + "=" + l.ConditionName
				}
			}
			out = append(out, s)
		}
		return strings.Join(out, "; ")
	}

	// -- Conditions -------------------------------------------------------------
	autoClose := &PolicyOperator{Op: "=", Left: &PolicyAttribute{Name: "AutoClose", TypeClass: "Bool"}, Right: &PolicyFunction{Name: "False"}}
	check := condition("_check", "IDatabaseOptions", autoClose)
	if want, _ := FormatPolicyExpr(autoClose); check.Expression != want || check.Facet != "IDatabaseOptions" ||
		check.Description != "gosmo's live" || check.NameConditionType != 0 || check.CreatedBy == "" {
		t.Errorf("CreateCondition = %+v", *check)
	}
	level := condition("_level", "Database", livePolicyNameExpr("LIKE", "x%"))
	if level.NameConditionType != 2 || level.ObjectName != "x%" {
		t.Errorf("name condition = %d %q, want 2 x%%", level.NameConditionType, level.ObjectName)
	}
	must("alter condition", level.Alter(ctx, PolicyConditionChanges{Expression: livePolicyNameExpr("=", database), Description: new("")}))
	if level.NameConditionType != 1 || level.ObjectName != database || level.Description != "" || level.ModifyDate.IsZero() {
		t.Errorf("altered condition = %+v", *level)
	}
	// A handle alters without a read, and is populated by it.
	ref := pm.ConditionRef(level.Name)
	must("rename condition", ref.Rename(ctx, pre+"_lev'el"))
	must("alter by handle", ref.Alter(ctx, PolicyConditionChanges{Description: new("d")}))
	if ref.ID != level.ID || ref.Description != "d" || ref.ObjectName != database {
		t.Errorf("handle after Alter = %+v", *ref)
	}
	level = ref
	other := condition("_table", "IMultipartNameFacet", livePolicyNameExpr("LIKE", "ok%"))
	must("create spare condition", errOnly(pm.CreateCondition(ctx, CreatePolicyConditionRequest{Name: pre + "_spare", Facet: "Database", Expression: autoClose})))
	must("drop condition", pm.ConditionRef(pre+"_spare").Drop(ctx))
	if _, err := pm.ConditionByName(ctx, pre+"_spare"); !errors.Is(err, ErrNotFound) {
		t.Errorf("dropped condition: %v, want ErrNotFound", err)
	}
	refused("a facet that does not exist", 34014,
		errOnly(pm.CreateCondition(ctx, CreatePolicyConditionRequest{Name: pre + "_bad", Facet: "Nope", Expression: autoClose})))

	// -- Categories -------------------------------------------------------------
	cat, err := pm.CreateCategory(ctx, CreatePolicyCategoryRequest{Name: pre + "_cat"})
	must("CreateCategory", err)
	if cat.ID == 0 || cat.MandateDatabaseSubscriptions {
		t.Errorf("CreateCategory = %+v", *cat)
	}
	must("mandate", cat.SetMandateDatabaseSubscriptions(ctx, true))
	must("rename category", cat.Rename(ctx, pre+"_c'at"))
	if got, err := pm.CategoryByName(ctx, pre+"_c'at"); err != nil || *got != *cat || !got.MandateDatabaseSubscriptions {
		t.Errorf("category = %+v, %v; want %+v", got, err, *cat)
	}

	// -- Create a policy ----------------------------------------------------------
	must("create schedule", errOnly(db.ExecContext(ctx, `EXEC msdb.dbo.sp_add_schedule @schedule_name = N'`+pre+`_sched', @enabled = 0, @freq_type = 1, @active_start_date = 20990101`)))
	var schedule string
	must("read schedule", db.QueryRowContext(ctx, `SELECT CONVERT(nvarchar(36), schedule_uid) FROM msdb.dbo.sysschedules WHERE name = N'`+pre+`_sched'`).Scan(&schedule))
	dbTarget := func(condition string) []PolicyTargetSpec {
		return []PolicyTargetSpec{{TypeSkeleton: "Server/Database", IsEnabled: true,
			Levels: []PolicyTargetLevelSpec{{TypeSkeleton: "Server/Database", Condition: condition}}}}
	}
	p, err := pm.CreatePolicy(ctx, CreatePolicyRequest{
		Name: pre + "_p'ol", Condition: check.Name, Facet: "IDatabaseOptions", Targets: dbTarget(level.Name),
		EvaluationMode: PolicyOnSchedule, ScheduleUID: schedule, RootCondition: "IsHadrEnabled", Category: cat.Name,
		Description: "d", HelpText: "h", HelpLink: "http://example.com"})
	must("CreatePolicy", err)
	if p.ConditionName != check.Name || p.EvaluationMode != PolicyOnSchedule || p.IsEnabled || p.ScheduleUID != schedule || p.JobID == "" ||
		p.RootConditionName != "IsHadrEnabled" || p.Category != cat.Name || p.ObjectSetName != p.Name+"_ObjectSet" ||
		p.Description != "d" || p.HelpText != "h" || p.HelpLink != "http://example.com" {
		t.Errorf("CreatePolicy = %+v", *p)
	}
	if got, want := targets(p), "IDatabaseOptions; Server/Database+ Database="+level.Name; got != want {
		t.Errorf("targets = %s, want %s", got, want)
	}
	refused("drop a check condition in use", 34012, check.Drop(ctx))
	refused("drop a level condition in use", 547, level.Drop(ctx))
	refused("drop a category in use", 34012, cat.Drop(ctx))
	refused("create a policy twice", 34010, errOnly(pm.CreatePolicy(ctx, CreatePolicyRequest{Name: p.Name, Condition: check.Name, Facet: "IDatabaseOptions"})))
	if sets, err := pm.ObjectSets(ctx); err != nil || slices.ContainsFunc(sets, func(o *PolicyObjectSet) bool { return o.Name == p.Name+"_ObjectSet_1" }) {
		t.Errorf("the refused create left its object set (%v)", err)
	}

	// -- Alter it -----------------------------------------------------------------
	must("alter description", p.Alter(ctx, PolicyChanges{Description: new("new")}))
	if p.Description != "new" || p.ScheduleUID != schedule || p.JobID == "" || p.HelpText != "h" || p.RootConditionName != "IsHadrEnabled" || p.Category != cat.Name {
		t.Errorf("after a description change = %+v; want nothing else changed", *p)
	}
	must("alter targets", p.Alter(ctx, PolicyChanges{Targets: []PolicyTargetSpec{{TypeSkeleton: "Server/Database"}}}))
	if got := targets(p); got != "IDatabaseOptions; Server/Database" {
		t.Errorf("targets = %s, want none enabled or restricted", got)
	}
	refused("a target the policy lacks", 14262, p.Alter(ctx, PolicyChanges{Targets: []PolicyTargetSpec{{TypeSkeleton: "Server/Login"}}}))
	refused("a condition on another facet", 50000, p.Alter(ctx, PolicyChanges{Condition: new(other.Name)}))
	refused("a new policy on another facet than its condition's", 50000,
		errOnly(pm.CreatePolicy(ctx, CreatePolicyRequest{Name: pre + "_mixed", Condition: other.Name, Facet: "IDatabaseOptions"})))
	refused("a restriction on change", 34011, p.Alter(ctx, PolicyChanges{EvaluationMode: new(PolicyOnChangeLogOnly)}))
	refused("a category that does not exist", 34015, p.Alter(ctx, PolicyChanges{Category: new(pre + "_nope"), Description: new("lost")}))
	if got := policy("_p'ol"); *got != *p {
		t.Errorf("a refused Alter changed the policy to %+v", *got)
	}
	var open int
	must("count open transactions", db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sys.dm_exec_sessions
WHERE open_transaction_count > 0 AND session_id <> @@SPID AND login_name = SUSER_SNAME() AND program_name = PROGRAM_NAME()`).Scan(&open))
	if open != 0 {
		t.Errorf("%d sessions hold a transaction open", open)
	}
	must("clear", p.Alter(ctx, PolicyChanges{EvaluationMode: new(PolicyOnDemand), ScheduleUID: new(""), RootCondition: new(""), Category: new(""),
		Description: new(""), HelpText: new(""), HelpLink: new("")}))
	if p.EvaluationMode != PolicyOnDemand || p.ScheduleUID != "" || p.JobID != "" || p.RootConditionID != 0 || p.CategoryID != 0 ||
		p.Description != "" || p.HelpText != "" || p.HelpLink != "" {
		t.Errorf("cleared policy = %+v", *p)
	}
	refused("enable on demand", 34011, p.SetEnabled(ctx, true))
	must("drop category", cat.Drop(ctx))

	// -- Rename, and a second policy by the old name ---------------------------------
	oldName, oldSet := p.Name, p.ObjectSetName
	must("rename policy", p.Rename(ctx, pre+"_renamed"))
	if got := policy("_renamed"); got.ID != p.ID || got.ObjectSetName != oldSet {
		t.Errorf("renamed policy = %+v", *got)
	}
	second, err := pm.CreatePolicy(ctx, CreatePolicyRequest{Name: oldName, Condition: check.Name, Facet: "IDatabaseOptions"})
	must("create by the old name", err)
	if second.ObjectSetName != oldSet+"_1" {
		t.Errorf("object set = %s, want %s_1", second.ObjectSetName, oldSet)
	}
	must("drop second", second.Drop(ctx))

	// -- Another facet: the old object set goes -------------------------------------
	must("alter facet", p.Alter(ctx, PolicyChanges{Condition: new(other.Name), Facet: "IMultipartNameFacet", Targets: []PolicyTargetSpec{
		{TypeSkeleton: "Server/Database/Table", IsEnabled: true, Levels: []PolicyTargetLevelSpec{{TypeSkeleton: "Server/Database", Condition: level.Name}}}}}))
	if p.Facet != "IMultipartNameFacet" || p.ObjectSetName != pre+"_renamed_ObjectSet" ||
		!strings.Contains(targets(p), "Server/Database/Table+ Database="+level.Name) || strings.Count(targets(p), "+") != 1 {
		t.Errorf("after a facet change = %+v with %s", *p, targets(p))
	}
	if _, err := pm.ObjectSetByName(ctx, oldSet); !errors.Is(err, ErrNotFound) {
		t.Errorf("the old object set: %v, want ErrNotFound", err)
	}

	// -- On change: prevent ------------------------------------------------------------
	must("create database", errOnly(db.ExecContext(ctx, "CREATE DATABASE ["+database+"]")))
	createTable := func(name string) error {
		return errOnly(db.ExecContext(ctx, "EXEC ["+database+"].sys.sp_executesql N'CREATE TABLE dbo."+name+" (i int)'"))
	}
	cfg, err := pm.Configuration(ctx)
	must("Configuration", err)
	// enforced checks whether the server runs the policy for a new table. Where
	// it cannot evaluate one at all it refuses every table with Msg 3991, which
	// still tells a policy in force from one that is not: win10cli's Windows
	// locale is LCID 8192, which SQLCLR's connections reject (see the error log).
	enforced := func(what string, want bool) {
		t.Helper()
		if !cfg.Enabled {
			return
		}
		if err := createTable("ok_" + what); err != nil {
			if se, ok := AsSQLError(err); want && ok && se.Number == 3991 {
				t.Logf("%s: this host cannot evaluate a policy: %v", what, err)
			} else {
				t.Errorf("%s: a compliant table: %v", what, err)
			}
		}
		if err := createTable("bad_" + what); (err != nil) != want {
			t.Errorf("%s: a violating table: %v, want refused %v", what, err, want)
		}
	}
	must("enable prevent", p.Alter(ctx, PolicyChanges{EvaluationMode: new(PolicyOnChangePrevent), IsEnabled: new(true)}))
	enforced("altered", true)
	// The policy stays enabled; what stops it is its target set.
	must("switch the target off", p.Alter(ctx, PolicyChanges{Targets: []PolicyTargetSpec{{TypeSkeleton: "Server/Database/Table",
		Levels: []PolicyTargetLevelSpec{{TypeSkeleton: "Server/Database", Condition: level.Name}}}}}))
	enforced("switched_off", false)
	must("drop the enabled policy", p.Drop(ctx))
	enforced("dropped", false)
	if _, err := pm.PolicyByName(ctx, p.Name); !errors.Is(err, ErrNotFound) {
		t.Errorf("dropped policy: %v, want ErrNotFound", err)
	}

	tables := []PolicyTargetSpec{{TypeSkeleton: "Server/Database/Table", IsEnabled: true,
		Levels: []PolicyTargetLevelSpec{{TypeSkeleton: "Server/Database", Condition: level.Name}}}}
	prevent := CreatePolicyRequest{Name: pre + "_prevent", Condition: other.Name, Facet: "IMultipartNameFacet", Targets: tables,
		EvaluationMode: PolicyOnChangePrevent, IsEnabled: true}
	created, err := pm.CreatePolicy(ctx, prevent)
	must("create an enabled prevent policy", err)
	if !created.IsEnabled {
		t.Error("the policy was created disabled")
	}
	enforced("created", true)
	must("disable", created.SetEnabled(ctx, false))
	enforced("disabled", false)
	must("drop", created.Drop(ctx))

	// The two the server vets only in this order.
	sqlCond := condition("_sql", "Database", &PolicyOperator{Op: "=", Left: &PolicyFunction{Name: "ExecuteSql", Args: []PolicyExpr{
		&PolicyConstant{Type: "System.String", Value: "Numeric"}, &PolicyConstant{Type: "System.String", Value: "SELECT 1"}}},
		Right: &PolicyConstant{Type: "System.Double", Value: "1"}})
	unfiltered := prevent
	unfiltered.Targets = []PolicyTargetSpec{{TypeSkeleton: "Server/Database/Table", IsEnabled: true,
		Levels: []PolicyTargetLevelSpec{{TypeSkeleton: "Server/Database", Condition: sqlCond.Name}}}}
	if err := errOnly(pm.CreatePolicy(ctx, unfiltered)); err == nil {
		t.Error("an on-change policy with a level condition the server cannot watch was created")
	} else if se, ok := AsSQLError(err); !ok || se.Number != 34016 && se.Number != 34017 {
		t.Errorf("unwatchable level condition = %v, want Msg 34016 or 34017", err)
	}

	// -- In a transaction --------------------------------------------------------------
	rollback := errors.New("roll back")
	err = srv.InTransaction(ctx, func(ctx context.Context) error {
		if err := pm.SetConfiguration(ctx, PolicyConfigurationChanges{Enabled: new(cfg.Enabled), HistoryRetentionDays: new(cfg.HistoryRetentionDays + 3), LogOnSuccess: new(!cfg.LogOnSuccess)}); err != nil {
			return err
		}
		got, err := pm.Configuration(ctx)
		if err != nil {
			return err
		}
		if got.Enabled != cfg.Enabled || got.HistoryRetentionDays != cfg.HistoryRetentionDays+3 || got.LogOnSuccess == cfg.LogOnSuccess {
			t.Errorf("configuration = %+v, was %+v", *got, *cfg)
		}
		q := prevent
		q.EvaluationMode, q.IsEnabled = PolicyOnDemand, false
		if _, err := pm.CreatePolicy(ctx, q); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Errorf("InTransaction = %v", err)
	}
	if got, err := pm.Configuration(ctx); err != nil || *got != *cfg {
		t.Errorf("configuration after a rollback = %+v, %v; want %+v", got, err, *cfg)
	}
	if _, err := pm.PolicyByName(ctx, prevent.Name); !errors.Is(err, ErrNotFound) {
		t.Errorf("policy after a rollback: %v, want ErrNotFound", err)
	}

	// -- The script runs too -------------------------------------------------------------
	sctx, script := WithScript(ctx)
	must("script", errors.Join(
		errOnly(pm.CreatePolicy(sctx, CreatePolicyRequest{Name: pre + "_script", Condition: check.Name, Facet: "IDatabaseOptions", Targets: dbTarget(level.Name)})),
		pm.PolicyRef(pre+"_script").Alter(sctx, PolicyChanges{Description: new("scripted"), Targets: dbTarget("")}),
		pm.PolicyRef(pre+"_script").Rename(sctx, pre+"_script2")))
	for _, stmt := range script.Statements() {
		must("run "+stmt, errOnly(db.ExecContext(ctx, stmt)))
	}
	if got := policy("_script2"); got.Description != "scripted" || targets(got) != "IDatabaseOptions; Server/Database+" {
		t.Errorf("scripted policy = %+v with %s", *got, targets(got))
	}

	// -- As a policy administrator ---------------------------------------------------------
	must("create login", errOnly(db.ExecContext(ctx, "CREATE LOGIN ["+login+"] WITH PASSWORD = '"+livePolicyPassword+"', CHECK_POLICY = OFF; "+
		"EXEC msdb.sys.sp_executesql N'CREATE USER ["+login+"] FOR LOGIN ["+login+"]'")))
	pool := liveOpenAs(t, login, livePolicyPassword)
	defer pool.Close()
	lesser, err := NewServer(ctx, pool)
	must("NewServer as "+login, err)
	adm := lesser.Policies()
	newCond := CreatePolicyConditionRequest{Name: pre + "_adm", Facet: "IDatabaseOptions", Expression: autoClose}
	refused("a condition without the role", 229, errOnly(adm.CreateCondition(ctx, newCond)))
	must("grant role", errOnly(db.ExecContext(ctx, "EXEC msdb.sys.sp_executesql N'ALTER ROLE PolicyAdministratorRole ADD MEMBER ["+login+"]'")))
	c, err := adm.CreateCondition(ctx, newCond)
	must("CreateCondition as administrator", err)
	prevent.Name = pre + "_adm"
	ap, err := adm.CreatePolicy(ctx, prevent)
	must("CreatePolicy as administrator", err)
	enforced("administrator", true)
	must("Alter as administrator", ap.Alter(ctx, PolicyChanges{IsEnabled: new(false), Targets: tables}))
	must("Drop as administrator", errors.Join(ap.Drop(ctx), c.Drop(ctx)))
	must("SetConfiguration as administrator", adm.SetConfiguration(ctx, PolicyConfigurationChanges{LogOnSuccess: new(cfg.LogOnSuccess)}))
}
