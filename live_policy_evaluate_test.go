//go:build livedb

// Policy evaluation against a server, alone and beside Microsoft's policy
// library, which the scripts in scripts/ run on a Windows host over ssh:
//
//	go test -tags livedb . -run 'TestLivePolicy(FacetValues|Evaluate)' -v \
//	  -policy-library host -policy-instance '.\SQL2017' \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// Without -policy-library TestLivePolicyFacetValues only reads the values, and
// TestLivePolicyEvaluate checks the outcomes it knows.
package gosmo

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"math"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

var (
	policyLibraryHost     = flag.String("policy-library", "", "a Windows host to run Microsoft's policy library on, by ssh")
	policyLibraryInstance = flag.String("policy-instance", ".", "the instance under test, as that host names it")
)

// livePolicyLibrary runs a script from scripts/ on the library's host and
// decodes its JSON into out.
func livePolicyLibrary(t *testing.T, script string, out any, args ...string) {
	t.Helper()
	remote := fmt.Sprintf("gosmo_%d_%s", time.Now().UnixNano(), script)
	if msg, err := exec.CommandContext(t.Context(), "scp", "-q", "scripts/"+script, *policyLibraryHost+":"+remote).CombinedOutput(); err != nil {
		t.Fatalf("copy %s: %v: %s", script, err, msg)
	}
	defer exec.Command("ssh", *policyLibraryHost, "del "+remote).Run()
	command := "powershell -NoProfile -ExecutionPolicy Bypass -File " + remote + " -Instance " + *policyLibraryInstance
	data, err := exec.CommandContext(t.Context(), "ssh", *policyLibraryHost, command+" "+strings.Join(args, " ")).Output()
	if err != nil {
		t.Fatalf("%s: %v", script, err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatalf("%s: %v in %.300s", script, err, data)
	}
}

// livePolicyTestAll is an expression that names each property once.
func livePolicyTestAll(facet *PolicyFacetInfo, props map[string]policyProp, skip func(policyProp) bool) (PolicyExpr, []string) {
	f := &PolicyFunction{Name: "Array"}
	var names []string
	for _, p := range facet.Properties {
		if prop, ok := props[p.Name]; ok && !skip(prop) {
			f.Args = append(f.Args, &PolicyAttribute{Name: p.Name, TypeClass: p.Type.Class})
			names = append(names, p.Name)
		}
	}
	return f, names
}

func TestLivePolicyFacetValues(t *testing.T) {
	db, ctx, done := liveDB(t)
	t.Cleanup(done)
	srv, err := NewServer(ctx, db)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	// These change between the dump and this read.
	volatile := []string{"ActiveConnections", "PhysicalMemoryUsageInKB", "ProcessorUsage", "SpaceAvailable", "Size",
		"DataSpaceUsage", "IndexSpaceUsage", "LogReuseWaitStatus", "PersistentVersionStoreSizeKB", "RecoveryForkGuid"}
	got := map[string]map[string]any{} // by facet and target
	for name, source := range policyEvalSources {
		if name == "IMultipartNameFacet" {
			continue
		}
		info, _ := PolicyFacetInfoByName(name)
		var read []string
		ev := &policyEvaluator{server: srv, facet: info}
		ev.check, read = livePolicyTestAll(info, source.props, func(p policyProp) bool { return p.since != 0 && srv.before(p.since) })
		ts := &PolicyTargetSet{}
		if info.Targets[0].Object != "Server" {
			ts.Levels = []*PolicyTargetSetLevel{{Name: info.Targets[0].Object}}
			// Every object, system ones too.
			all := &PolicyOperator{Op: "OR", Left: livePolicySystem(true), Right: livePolicySystem(false)}
			ts.Levels[0].ConditionID = 1
			ev.conditions = map[int]*policyEvalCondition{1: {&PolicyCondition{Facet: ts.Levels[0].Name}, all}}
		}
		targets, err := source.list(ev, ctx, ts)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, target := range targets {
			key := name + "|" + target.name
			if target.object == "Server" {
				key = name + "|"
			}
			if target.err != nil {
				t.Errorf("%s: %v", key, target.err)
			}
			got[key] = target.values
			if len(target.values) != len(read) {
				t.Errorf("%s: %d values, want %d", key, len(target.values), len(read))
			}
		}
	}

	if *policyLibraryHost == "" {
		return
	}
	var dump []struct{ Facet, Target, Prop, Type, Value string }
	livePolicyLibrary(t, "policy-facet-values.ps1", &dump)
	compared, unsupported := 0, map[string]bool{}
	for _, d := range dump {
		values, ok := got[d.Facet+"|"+d.Target]
		if !ok {
			t.Errorf("%s of %s was not read", d.Facet, d.Target)
			continue
		}
		v, ok := values[d.Prop]
		if !ok {
			unsupported[d.Facet+"."+d.Prop] = true
			continue
		}
		if slices.Contains(volatile, d.Prop) {
			continue
		}
		if d.Prop == "DefaultFullTextCatalog" {
			continue // the library reads it in master, whatever the database
		}
		compared++
		text := policyText(v)
		switch v := v.(type) {
		case nil:
			if d.Type == "null" || d.Value == "PropertyCannotBeRetrievedException" {
				continue
			}
		case policyEnum:
			text = strconv.FormatInt(v.value, 10)
		case time.Time:
			text = v.Format("2006-01-02T15:04:05.000")
		case []any:
			text = ""
			for _, b := range v {
				text += fmt.Sprintf("%02X", b)
			}
		case float64:
			if f, err := strconv.ParseFloat(d.Value, 64); err == nil && math.Abs(f-v) < 1e-6 {
				text = d.Value
			}
		}
		if text != d.Value {
			t.Errorf("%s of %s: %s = %q, library's %s %q", d.Facet, d.Target, d.Prop, text, d.Type, d.Value)
		}
	}
	if compared < 500 {
		t.Errorf("only %d values compared", compared)
	}
	t.Logf("%d values compared; not covered: %s", compared, strings.Join(slices.Sorted(maps.Keys(unsupported)), ", "))
}

func livePolicySystem(v bool) PolicyExpr {
	name := "False"
	if v {
		name = "True"
	}
	return &PolicyOperator{Op: "=", Left: &PolicyAttribute{Name: "IsSystemObject", TypeClass: "Bool"}, Right: &PolicyFunction{Name: name}}
}

const livePolicyEvalPrefix = "gosmo_live_poleval"

func TestLivePolicyEvaluate(t *testing.T) {
	db, ctx, done := liveDB(t)
	t.Cleanup(done) // registered first, so it runs after the drops below
	srv, err := NewServer(ctx, db)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	pm := srv.Policies()
	const (
		pre = livePolicyEvalPrefix
		// a closes itself, b is case sensitive, off is offline.
		a, b, off = pre + "_a", pre + "_b", pre + "_off"
	)
	exec := func(ctx context.Context, stmt string) error {
		_, err := db.ExecContext(ctx, stmt)
		return err
	}
	sweep := func(ctx context.Context) error {
		ours := func(name string) bool { return strings.HasPrefix(name, pre) }
		policies, err := pm.Policies(ctx)
		errs := []error{err}
		for _, p := range policies {
			if ours(p.Name) {
				errs = append(errs, p.Drop(ctx))
			}
		}
		conditions, err := pm.Conditions(ctx)
		errs = append(errs, err)
		for _, c := range conditions {
			if ours(c.Name) {
				errs = append(errs, c.Drop(ctx))
			}
		}
		subs, err := pm.CategorySubscriptions(ctx)
		errs = append(errs, err)
		for _, s := range subs {
			if ours(s.Target) {
				errs = append(errs, exec(ctx, fmt.Sprintf("EXEC msdb.dbo.sp_syspolicy_delete_policy_category_subscription @policy_category_subscription_id = %d", s.ID)))
			}
		}
		categories, err := pm.Categories(ctx)
		errs = append(errs, err)
		for _, c := range categories {
			if ours(c.Name) {
				errs = append(errs, c.Drop(ctx))
			}
		}
		// Dropping an offline database leaves its files behind.
		errs = append(errs, exec(ctx, "IF DATABASEPROPERTYEX(N'"+off+"', 'Status') = 'OFFLINE' ALTER DATABASE ["+off+"] SET ONLINE"))
		for _, name := range []string{a, b, off} {
			errs = append(errs, exec(ctx, "IF DB_ID(N'"+name+"') IS NOT NULL DROP DATABASE ["+name+"]"))
		}
		errs = append(errs, exec(ctx, "IF SUSER_ID(N'"+pre+"_login') IS NOT NULL DROP LOGIN ["+pre+"_login]"))
		return errors.Join(errs...)
	}
	if err := sweep(ctx); err != nil {
		t.Fatalf("drop leftovers: %v", err)
	}
	t.Cleanup(func() {
		if err := sweep(context.Background()); err != nil {
			t.Errorf("drop: %v", err)
		}
	})
	for _, stmt := range []string{
		"CREATE DATABASE [" + a + "]", "CREATE DATABASE [" + b + "] COLLATE Latin1_General_CS_AS", "CREATE DATABASE [" + off + "]",
		"ALTER DATABASE [" + a + "] SET RECOVERY SIMPLE", "ALTER DATABASE [" + b + "] SET RECOVERY FULL",
		"CREATE LOGIN [" + pre + "_login] WITH PASSWORD = N'x7!Kd92_pQ', CHECK_POLICY = OFF", "ALTER LOGIN [" + pre + "_login] DISABLE",
	} {
		if err := exec(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	for _, database := range []string{a, b} {
		for _, stmt := range []string{
			"CREATE SCHEMA x", "CREATE TABLE dbo.ok_1 (id int)", "CREATE TABLE x.bad (id int)", "CREATE VIEW x.ok_view AS SELECT 1 AS n",
			"CREATE PROCEDURE dbo.ok_proc AS RETURN 0", "CREATE FUNCTION dbo.ok_fn () RETURNS int AS BEGIN RETURN 1 END",
			"CREATE SYNONYM dbo.ok_syn FOR dbo.ok_1", "CREATE SEQUENCE x.bad_seq",
			"CREATE XML SCHEMA COLLECTION dbo.ok_xml AS N'<xsd:schema xmlns:xsd=\"http://www.w3.org/2001/XMLSchema\"/>'",
		} {
			if err := exec(ctx, "EXEC ["+database+"].sys.sp_executesql N'"+strings.ReplaceAll(stmt, "'", "''")+"'"); err != nil {
				t.Fatalf("%s: %v", stmt, err)
			}
		}
	}
	for _, stmt := range []string{"ALTER DATABASE [" + a + "] SET AUTO_CLOSE ON", "ALTER DATABASE [" + off + "] SET OFFLINE WITH ROLLBACK IMMEDIATE"} {
		if err := exec(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}

	// Expressions, by the property's own type.
	attr := func(facet, name string) PolicyExpr {
		info, _ := PolicyFacetInfoByName(facet)
		p, ok := info.Property(name)
		if !ok {
			t.Fatalf("%s has no %s", facet, name)
		}
		return &PolicyAttribute{Name: name, TypeClass: p.Type.Class}
	}
	value := func(facet, name string, v any) PolicyExpr {
		switch v := v.(type) {
		case bool:
			if v {
				return &PolicyFunction{Name: "True"}
			}
			return &PolicyFunction{Name: "False"}
		case int:
			return &PolicyConstant{Type: "System.Double", Value: strconv.Itoa(v)}
		case PolicyExpr:
			return v
		}
		info, _ := PolicyFacetInfoByName(facet)
		p, _ := info.Property(name)
		s := &PolicyConstant{Type: "System.String", Value: v.(string)}
		if p.Type.IsEnum() {
			return &PolicyFunction{Name: "Enum", Args: []PolicyExpr{&PolicyConstant{Type: "System.String", Value: p.Type.Name}, s}}
		}
		return s
	}
	is := func(facet, name, op string, v any) PolicyExpr {
		return &PolicyOperator{Op: op, Left: attr(facet, name), Right: value(facet, name, v)}
	}
	join := func(op string, first PolicyExpr, more ...PolicyExpr) PolicyExpr {
		for _, e := range more {
			first = &PolicyOperator{Op: op, Left: first, Right: &PolicyGroup{Expr: e}}
		}
		return first
	}
	conditions := 0
	condition := func(facet string, e PolicyExpr) string {
		if e == nil {
			return ""
		}
		conditions++
		name := fmt.Sprintf("%s_c%02d", pre, conditions)
		if _, err := pm.CreateCondition(ctx, CreatePolicyConditionRequest{Name: name, Facet: facet, Expression: e}); err != nil {
			t.Fatalf("CreateCondition: %v", err)
		}
		return name
	}
	for _, name := range []string{"_subscribed", "_none"} {
		if _, err := pm.CreateCategory(ctx, CreatePolicyCategoryRequest{Name: pre + name}); err != nil {
			t.Fatalf("CreateCategory: %v", err)
		}
	}
	if err := exec(ctx, "EXEC msdb.dbo.sp_syspolicy_add_policy_category_subscription @target_type = N'DATABASE', @target_object = N'"+a+"', @policy_category = N'"+pre+"_subscribed'"); err != nil {
		t.Fatalf("subscribe: %v", err)
	}

	ours := is("Database", "Name", "LIKE", pre+"%")
	named := []string{"Sequence", "StoredProcedure", "Synonym", "Table", "UserDefinedFunction", "View", "XmlSchemaCollection"}
	const names, options = "IMultipartNameFacet", "IDatabaseOptions"
	type levels map[string]PolicyExpr
	cases := []struct {
		name, facet string
		check       PolicyExpr
		levels      levels   // by SMO class
		objects     []string // the target sets enabled, all of the facet's when nil
		root        PolicyExpr
		category    string
		// want has our own targets, "a" for one that complies and "!a" for one
		// that does not, "?a" for one with an error; nil when not checked here.
		want []string
		// libraryFails marks a condition the library makes invalid SQL of: it
		// drops the error and finds no target.
		libraryFails bool
	}{
		{name: "every database", facet: options, check: is(options, "AutoClose", "=", false), want: []string{"!a", "b"}},
		{name: "one database", facet: options, check: is(options, "AutoClose", "=", false), levels: levels{"Database": is("Database", "Name", "=", a)}, want: []string{"!a"}},
		{name: "one offline database", facet: options, check: is(options, "AutoClose", "=", false), levels: levels{"Database": is("Database", "Name", "=", off)}, want: []string{"off"}},
		{name: "system databases", facet: options, check: is(options, "ReadOnly", "=", false), levels: levels{"Database": is("Database", "IsSystemObject", "=", true)}, want: []string{}},
		{name: "database by id", facet: options, check: is(options, "Trustworthy", "=", false), levels: levels{"Database": is("Database", "ID", "=", 4)}, want: []string{}},
		{name: "databases by an enum", facet: "Database", check: is("Database", "Collation", "LIKE", "%_CS_%"),
			levels: levels{"Database": join("AND", ours, join("OR", is("Database", "RecoveryModel", "=", "Full"), is("Database", "ReadOnly", "=", true)))}, want: []string{"b"}},
		{name: "a closed database's values", facet: options, levels: levels{"Database": ours},
			check: join("AND", is(options, "Collation", "NOT LIKE", "%_CS_%"), is(options, "CompatibilityLevel", "!=", "Version100")), want: []string{"a", "!b"}},
		{name: "values inside", facet: "Database", levels: levels{"Database": ours},
			check: join("AND", is("Database", "Size", ">", 1), is("Database", "DefaultFileGroup", "=", "PRIMARY"), is("Database", "IsDbOwner", "=", true),
				is("Database", "LastBackupDate", "<", &PolicyFunction{Name: "DateAdd", Args: []PolicyExpr{&PolicyConstant{Type: "System.String", Value: "day"},
					&PolicyConstant{Type: "System.Double", Value: "-1"}, &PolicyFunction{Name: "GetDate"}}})), want: []string{"a", "b"}},
		{name: "inaccessible databases", facet: "Database", check: is("Database", "Name", "NOT LIKE", "%off"), levels: levels{"Database": is("Database", "IsAccessible", "=", false)}, want: []string{"!off"}},
		{name: "either name", facet: options, check: is(options, "RecoveryModel", "=", "Simple"),
			levels: levels{"Database": join("OR", is("Database", "Name", "=", a), is("Database", "Name", "=", "master"))}, want: []string{"a"}},
		{name: "subscribed category", facet: options, check: is(options, "AutoClose", "=", false), category: "_subscribed", want: []string{"!a"}},
		{name: "subscribed, with a filter", facet: options, check: is(options, "AutoClose", "=", false), category: "_subscribed", levels: levels{"Database": ours}, want: []string{"!a"}},
		{name: "subscribed, another database", facet: options, check: is(options, "AutoClose", "=", false), category: "_subscribed",
			levels: levels{"Database": is("Database", "Name", "=", b)}, want: []string{}},
		{name: "category nobody has", facet: options, check: is(options, "AutoClose", "=", false), category: "_none", want: []string{}},
		{name: "category, tables", facet: names, check: is(names, "Name", "LIKE", "ok%"), category: "_subscribed", objects: []string{"Table"}, want: []string{"a.dbo.ok_1", "!a.x.bad"}},
		{name: "restriction holds", facet: options, check: is(options, "AutoClose", "=", false), levels: levels{"Database": ours},
			root: is("IServerInformation", "VersionMajor", ">=", 13), want: []string{"!a", "b"}},
		{name: "restriction does not", facet: options, check: is(options, "AutoClose", "=", false), levels: levels{"Database": ours},
			root: is("Server", "VersionMajor", "<", 13), want: []string{}},
		{name: "names", facet: names, check: is(names, "Name", "LIKE", "ok%"), levels: levels{"Database": ours}, objects: named, want: []string{
			"!a.x.bad_seq", "a.dbo.ok_proc", "a.dbo.ok_syn", "a.dbo.ok_1", "!a.x.bad", "a.dbo.ok_fn", "a.x.ok_view", "a.dbo.ok_xml",
			"!b.x.bad_seq", "b.dbo.ok_proc", "b.dbo.ok_syn", "b.dbo.ok_1", "!b.x.bad", "b.dbo.ok_fn", "b.x.ok_view", "b.dbo.ok_xml"}},
		{name: "names by collation", facet: names, check: is(names, "Name", "=", "OK_1"), objects: []string{"Table"},
			levels: levels{"Database": ours, "Table": is("Table", "Name", "LIKE", "ok%")}, want: []string{"a.dbo.ok_1", "!b.dbo.ok_1"}},
		{name: "tables of a schema, everywhere", facet: names, check: is(names, "Name", "!=", "bad"), objects: []string{"Table"},
			levels: levels{"Table": is("Table", "Schema", "=", "x")}, want: []string{"!a.x.bad", "!b.x.bad"}},
		{name: "system tables of msdb", facet: names, check: is(names, "Name", "LIKE", "s%"), objects: []string{"Table"},
			levels: levels{"Database": is("Database", "Name", "=", "msdb"), "Table": is("Table", "IsSystemObject", "=", true)}, want: []string{}},
		{name: "every login", facet: "Login", check: is("Login", "PasswordPolicyEnforced", "=", true), want: []string{"!login"}},
		{name: "disabled logins", facet: "ILoginOptions", check: is("ILoginOptions", "LoginType", "=", "SqlLogin"),
			levels: levels{"Login": is("Login", "IsDisabled", "=", true)}, want: []string{"login"}},
		{name: "a system login", facet: "Login", check: is("Login", "Name", "=", "SA"), levels: levels{"Login": is("Login", "Name", "=", "sa")}, want: []string{}},
		{name: "true", facet: options, check: is(options, "AutoClose", "=", false), levels: levels{"Database": value("", "", true)}, want: []string{"!a", "b"}, libraryFails: true},
		{name: "false", facet: options, check: is(options, "AutoClose", "=", false), levels: levels{"Database": value("", "", false)}, want: []string{}, libraryFails: true},
		{name: "true under AND, tables", facet: names, check: is(names, "Name", "LIKE", "ok%"), objects: []string{"Table"},
			levels: levels{"Database": join("AND", ours, value("", "", true)), "Table": value("", "", true)}, want: []string{"a.dbo.ok_1", "!a.x.bad", "b.dbo.ok_1", "!b.x.bad"}, libraryFails: true},
		{name: "false under OR", facet: options, check: is(options, "AutoClose", "=", false), levels: levels{"Database": join("OR", value("", "", false), ours)}, want: []string{"!a", "b"}, libraryFails: true},
		{name: "logins, true", facet: "Login", check: is("Login", "PasswordPolicyEnforced", "=", true), levels: levels{"Login": value("", "", true)}, want: []string{"!login"}, libraryFails: true},
		{name: "server", facet: "Server", check: join("AND", is("Server", "IsClustered", "=", false), is("Server", "AuditLevel", "=", "Failure"),
			is("Server", "MasterDBPath", "LIKE", "%DATA"), is("Server", "PhysicalMemory", ">", 1000))},
		{name: "server security", facet: "IServerSecurityFacet", check: join("AND", is("IServerSecurityFacet", "PublicServerRoleIsGrantedPermissions", "=", false),
			is("IServerSecurityFacet", "LoginMode", "=", "Mixed"))},
		{name: "surface area", facet: "ISurfaceAreaFacet", check: join("AND", is("ISurfaceAreaFacet", "OleAutomationEnabled", "=", false), is("ISurfaceAreaFacet", "SoapEndpointsEnabled", "=", false))},
		{name: "server settings", facet: "IServerSettings", check: is("IServerSettings", "NumberOfLogFiles", "=", -1)},
	}
	found := map[string]*PolicyEvaluation{}
	libraryFails := map[string]bool{}
	for i, c := range cases {
		req := CreatePolicyRequest{Name: fmt.Sprintf("%s_p%02d %s", pre, i, c.name), Facet: c.facet, Condition: condition(c.facet, c.check)}
		if c.category != "" {
			req.Category = pre + c.category
		}
		if c.root != nil {
			facet := "Server"
			if c.name == "restriction holds" {
				facet = "IServerInformation"
			}
			req.RootCondition = condition(facet, c.root)
		}
		info, _ := PolicyFacetInfoByName(c.facet)
		byClass := map[string]string{}
		for class, e := range c.levels {
			byClass[class] = condition(class, e)
		}
		for _, target := range info.Targets {
			if c.objects != nil && !slices.Contains(c.objects, target.Object) {
				continue
			}
			spec := PolicyTargetSpec{TypeSkeleton: target.TypeSkeleton, IsEnabled: true}
			for _, l := range target.Levels {
				if name := byClass[l.Object]; name != "" {
					spec.Levels = append(spec.Levels, PolicyTargetLevelSpec{TypeSkeleton: l.TypeSkeleton, Condition: name})
				}
			}
			req.Targets = append(req.Targets, spec)
		}
		p, err := pm.CreatePolicy(ctx, req)
		if err != nil {
			t.Fatalf("CreatePolicy %s: %v", c.name, err)
		}
		r, err := p.Evaluate(ctx)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		found[p.Name] = r
		libraryFails[p.Name] = c.libraryFails
		if r.ServerExcluded != (c.name == "restriction does not") {
			t.Errorf("%s: ServerExcluded = %v", c.name, r.ServerExcluded)
		}
		got := []string{}
		for _, target := range r.Targets {
			name := target.Name
			if target.Database != "" {
				name = target.Database + "." + target.Schema + "." + name
			}
			if own, ok := strings.CutPrefix(name, pre+"_"); ok {
				mark := "!"
				if target.Err != nil {
					mark = "?"
				} else if target.Passed {
					mark = ""
				}
				got = append(got, mark+own)
			}
		}
		if c.want == nil {
			if len(r.Targets) != 1 {
				t.Errorf("%s: %d targets, want the server", c.name, len(r.Targets))
			}
			continue
		}
		slices.Sort(got)
		slices.Sort(c.want)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: our targets = %q, want %q", c.name, got, c.want)
		}
	}
	if history, err := pm.History(ctx, PolicyHistoryFilter{}); err != nil {
		t.Errorf("History: %v", err)
	} else {
		for _, h := range history {
			if strings.HasPrefix(h.PolicyName, pre) {
				t.Errorf("Evaluate recorded history for %s", h.PolicyName)
			}
		}
	}

	if *policyLibraryHost == "" {
		return
	}
	var library []struct {
		Policy, Failure string
		Targets         []struct {
			Object, Database, Schema, Name, Error string
			Passed                                bool
		}
	}
	livePolicyLibrary(t, "policy-evaluate.ps1", &library, "-Prefix", pre)
	if len(library) != len(cases) {
		t.Errorf("the library evaluated %d policies, want %d", len(library), len(cases))
	}
	compared := 0
	for _, l := range library {
		r := found[l.Policy]
		if r == nil {
			continue
		}
		if l.Failure != "" {
			t.Errorf("%s: library failed: %s", l.Policy, l.Failure)
		}
		if libraryFails[l.Policy] {
			if len(l.Targets) != 0 {
				t.Errorf("%s: the library found %d targets, want its query to fail", l.Policy, len(l.Targets))
			}
			continue
		}
		lines := map[string]string{}
		for _, target := range r.Targets {
			lines[strings.Join([]string{target.Object, target.Database, target.Schema, target.Name}, "|")] = fmt.Sprint(target.Passed)
		}
		for _, target := range l.Targets {
			compared++
			if target.Object == "Server" {
				target.Name = srv.Name()
			}
			key := strings.Join([]string{target.Object, target.Database, target.Schema, target.Name}, "|")
			got, ok := lines[key]
			if !ok {
				t.Errorf("%s: %s is a target of the library's only", l.Policy, key)
			} else if got != fmt.Sprint(target.Passed) {
				t.Errorf("%s: %s = %s, library's %v %s", l.Policy, key, got, target.Passed, target.Error)
			}
			delete(lines, key)
		}
		for key := range lines {
			t.Errorf("%s: %s is not a target of the library's", l.Policy, key)
		}
	}
	t.Logf("%d targets of %d policies compared", compared, len(library))
}
