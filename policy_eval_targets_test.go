package gosmo

import (
	"errors"
	"strings"
	"testing"
)

func policyTestIs(name, class, op string, right PolicyExpr) PolicyExpr {
	return &PolicyOperator{Op: op, Left: &PolicyAttribute{Name: name, TypeClass: class}, Right: right}
}

func policyTestText(s string) PolicyExpr { return &PolicyConstant{Type: "System.String", Value: s} }

// The databases of a target set: what the library leaves out of its own accord
// depends on what the condition says.
func TestPolicyDatabaseFilter(t *testing.T) {
	const (
		notSystem  = "(CASE WHEN dtb.name IN (N'master', N'model', N'msdb', N'tempdb') THEN 1 ELSE dtb.is_distributor END) = 0"
		accessible = "HAS_DBACCESS(dtb.name) = 1"
	)
	yes := &PolicyFunction{Name: "True"}
	named := func(op, name string) PolicyExpr { return policyTestIs("Name", "String", op, policyTestText(name)) }
	for _, c := range []struct {
		name        string
		e           PolicyExpr
		byCategory  bool
		subscribers []string
		target      string // for a policy on databases; "none" for no database
		inside      string // for one on what is in them
	}{
		{"every", nil, false, nil, notSystem + " AND " + accessible, accessible},
		{"one", named("=", "it's"), false, nil, "((dtb.name) = N'it''s')", "((dtb.name) = N'it''s')"},
		{"a pattern", named("LIKE", "x%"), false, nil,
			"((dtb.name) LIKE N'x%') AND " + notSystem + " AND " + accessible, "((dtb.name) LIKE N'x%') AND " + accessible},
		{"one of two", &PolicyOperator{Op: "OR", Left: named("=", "a"), Right: &PolicyGroup{Expr: named("=", "b")}}, false, nil,
			"(((dtb.name) = N'a') OR ((dtb.name) = N'b')) AND " + accessible, "(((dtb.name) = N'a') OR ((dtb.name) = N'b')) AND " + accessible},
		{"system", policyTestIs("IsSystemObject", "Bool", "=", yes), false, nil,
			"(CAST(CASE WHEN dtb.name IN (N'master', N'model', N'msdb', N'tempdb') THEN 1 ELSE dtb.is_distributor END AS bit) = CAST(1 AS bit)) AND " + accessible,
			"(CAST(CASE WHEN dtb.name IN (N'master', N'model', N'msdb', N'tempdb') THEN 1 ELSE dtb.is_distributor END AS bit) = CAST(1 AS bit)) AND " + accessible},
		{"by access", policyTestIs("IsAccessible", "Bool", "!=", yes), false, nil,
			"(CAST(HAS_DBACCESS(dtb.name) AS bit) <> CAST(1 AS bit)) AND " + notSystem, "(CAST(HAS_DBACCESS(dtb.name) AS bit) <> CAST(1 AS bit))"},
		{"true", yes, false, nil, "(CAST(1 AS bit) = CAST(1 AS bit)) AND " + notSystem + " AND " + accessible,
			"(CAST(1 AS bit) = CAST(1 AS bit)) AND " + accessible},
		{"system, not compared", &PolicyAttribute{Name: "IsSystemObject", TypeClass: "Bool"}, false, nil,
			"(CAST(CASE WHEN dtb.name IN (N'master', N'model', N'msdb', N'tempdb') THEN 1 ELSE dtb.is_distributor END AS bit) = CAST(1 AS bit)) AND " + accessible,
			"(CAST(CASE WHEN dtb.name IN (N'master', N'model', N'msdb', N'tempdb') THEN 1 ELSE dtb.is_distributor END AS bit) = CAST(1 AS bit)) AND " + accessible},
		{"access, not compared", &PolicyAttribute{Name: "IsAccessible", TypeClass: "Bool"}, false, nil,
			"(CAST(HAS_DBACCESS(dtb.name) AS bit) = CAST(1 AS bit)) AND " + notSystem, "(CAST(HAS_DBACCESS(dtb.name) AS bit) = CAST(1 AS bit))"},
		{"nobody subscribes", nil, true, nil, "none", "none"},
		{"one subscribes", nil, true, []string{"a"}, "dtb.name IN (N'a')", "dtb.name IN (N'a')"},
		{"two subscribe", nil, true, []string{"a", "b"}, "dtb.name IN (N'a', N'b') AND " + accessible, "dtb.name IN (N'a', N'b') AND " + accessible},
	} {
		t.Run(c.name, func(t *testing.T) {
			ev := &policyEvaluator{byCategory: c.byCategory, subscribers: c.subscribers, conditions: map[int]*policyEvalCondition{}}
			level := &PolicyTargetSetLevel{Name: "Database"}
			if c.e != nil {
				level.ConditionID = 7
				ev.conditions[7] = &policyEvalCondition{&PolicyCondition{Facet: "Database"}, c.e}
			}
			for _, isTarget := range []bool{true, false} {
				want := c.inside
				if isTarget {
					want = c.target
				}
				got, some, err := ev.databaseFilter(level, isTarget)
				if err != nil {
					t.Fatal(err)
				}
				if !some {
					got = "none"
				}
				if got != want {
					t.Errorf("isTarget %v:\n%s\nwant\n%s", isTarget, got, want)
				}
			}
		})
	}
}

// T-SQL has no Boolean value that is a predicate: one that stands alone is
// compared, and one that is compared already stays a value.
func TestPolicyFilterBareBoolean(t *testing.T) {
	yes, no := &PolicyFunction{Name: "True"}, &PolicyFunction{Name: "False"}
	access := &PolicyAttribute{Name: "IsAccessible", TypeClass: "Bool"}
	named := policyTestIs("Name", "String", "=", policyTestText("a"))
	join := func(op string, l, r PolicyExpr) PolicyExpr { return &PolicyOperator{Op: op, Left: l, Right: r} }
	for _, c := range []struct {
		name string
		e    PolicyExpr
		want string
	}{
		{"true", yes, "(CAST(1 AS bit) = CAST(1 AS bit))"},
		{"false", no, "(CAST(0 AS bit) = CAST(1 AS bit))"},
		{"in parentheses", &PolicyGroup{Expr: &PolicyGroup{Expr: no}}, "(CAST(0 AS bit) = CAST(1 AS bit))"},
		{"a property", access, "(CAST(HAS_DBACCESS(dtb.name) AS bit) = CAST(1 AS bit))"},
		{"under AND", join("AND", named, &PolicyGroup{Expr: yes}), "(((dtb.name) = N'a') AND (CAST(1 AS bit) = CAST(1 AS bit)))"},
		{"under OR", join("OR", no, named), "((CAST(0 AS bit) = CAST(1 AS bit)) OR ((dtb.name) = N'a'))"},
		{"nested", join("AND", named, &PolicyGroup{Expr: join("OR", no, yes)}),
			"(((dtb.name) = N'a') AND ((CAST(0 AS bit) = CAST(1 AS bit)) OR (CAST(1 AS bit) = CAST(1 AS bit))))"},
		{"compared", join("=", access, &PolicyGroup{Expr: no}), "(CAST(HAS_DBACCESS(dtb.name) AS bit) = CAST(0 AS bit))"},
	} {
		if got, err := (&policyEvaluator{}).policyFilter("Database", policyDatabaseProps, c.e); err != nil || got != c.want {
			t.Errorf("%s = %s, %v; want %s", c.name, got, err, c.want)
		}
	}
}

// A level's condition the server could not apply is refused, not ignored.
func TestPolicyFilterRefusals(t *testing.T) {
	enum := &PolicyFunction{Name: "Enum", Args: []PolicyExpr{policyTestText("Microsoft.SqlServer.Management.Smo.RecoveryModel"), policyTestText("Full")}}
	ev := &policyEvaluator{}
	if got, err := ev.policyFilter("Database", policyDatabaseProps, policyTestIs("RecoveryModel", "Numeric", "=", enum)); err != nil ||
		got != "(CAST(dtb.recovery_model AS bigint) = 1)" {
		t.Errorf("enum = %s, %v", got, err)
	}
	for name, e := range map[string]PolicyExpr{
		"IN":                   policyTestIs("Name", "String", "IN", &PolicyFunction{Name: "Array", Args: []PolicyExpr{policyTestText("a")}}),
		"a function":           policyTestIs("Name", "String", "=", &PolicyFunction{Name: "Upper", Args: []PolicyExpr{policyTestText("a")}}),
		"read in the database": policyTestIs("Size", "Numeric", ">", &PolicyConstant{Type: "System.Double", Value: "1"}),
		"not covered":          policyTestIs("DataRetentionEnabled", "Bool", "=", &PolicyFunction{Name: "True"}),
		"an unknown element":   policyTestIs("Name", "String", "=", &PolicyUnknownExpr{Name: "New", XML: "<New />"}),
	} {
		if got, err := ev.policyFilter("Database", policyDatabaseProps, e); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s = %q, %v; want ErrUnsupported", name, got, err)
		}
	}
}

func TestCheckEvaluable(t *testing.T) {
	facet := func(name string) *PolicyFacetInfo {
		f, ok := PolicyFacetInfoByName(name)
		if !ok {
			t.Fatalf("no facet %s", name)
		}
		return f
	}
	yes := &PolicyFunction{Name: "True"}
	if err := facet("IDatabaseOptions").CheckEvaluable(policyTestIs("AutoClose", "Bool", "=", yes)); err != nil {
		t.Errorf("AutoClose: %v", err)
	}
	for _, c := range []struct {
		facet string
		e     PolicyExpr
		want  string
	}{
		{"Table", policyTestIs("Name", "String", "=", policyTestText("a")), "the facet Table is not supported"},
		{"IServerSecurityFacet", policyTestIs("CmdExecRightsForSystemAdminsOnly", "Bool", "=", yes), "CmdExecRightsForSystemAdminsOnly of the facet Server Security"},
		// Read for Server, not a property of this facet.
		{"ISurfaceAreaFacet", policyTestIs("Edition", "String", "=", policyTestText("a")), "Edition of the facet"},
		{"Database", policyTestIs("Name", "String", "=", &PolicyFunction{Name: "ExecuteSql", Args: []PolicyExpr{policyTestText("String"), policyTestText("SELECT 1")}}), "ExecuteSql() is not supported"},
		{"Database", policyTestIs("Name", "String", "=", &PolicyUnknownExpr{Name: "New", XML: "<New />"}), "not known, New"},
	} {
		err := facet(c.facet).CheckEvaluable(c.e)
		if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.facet, err, c.want)
		}
	}
}

// Every property in the tables is one a facet has, and every facet covered has
// at least one.
func TestPolicyEvalPropsAreInCatalogue(t *testing.T) {
	used := map[string]bool{}
	for name, source := range policyEvalSources {
		f, ok := PolicyFacetInfoByName(name)
		if !ok {
			t.Fatalf("no facet %s", name)
		}
		if !f.CanEvaluate() {
			t.Errorf("%s: CanEvaluate = false", name)
		}
		n := 0
		for _, p := range f.Properties {
			if _, ok := source.props[p.Name]; ok {
				n++
				used[p.Name] = true
			}
		}
		if n == 0 {
			t.Errorf("%s has no property covered", name)
		}
	}
	for _, props := range []map[string]policyProp{policyDatabaseProps, policyLoginProps, policyServerProps} {
		for name, p := range props {
			if !used[name] {
				t.Errorf("%s is no property of a facet", name)
			}
			if p.expr == "" {
				t.Errorf("%s has no expression", name)
			}
		}
	}
	info, _ := PolicyFacetInfoByName("IMultipartNameFacet")
	for _, target := range info.Targets {
		if _, ok := policyNamedObjects[target.Object]; !ok {
			t.Errorf("no way to list %s", target.Object)
		}
	}
	if len(info.Targets) != len(policyNamedObjects) {
		t.Errorf("%d kinds of object, want %d", len(policyNamedObjects), len(info.Targets))
	}
}

func TestPolicyLikeRegexp(t *testing.T) {
	for pattern, want := range map[string]string{
		`a%_`: `\Aa.*.\n?\z`, `[^a]b`: `\A[^a]b\n?\z`, `[[]x`: `\A\[x\n?\z`, `\%`: `\A%\n?\z`, `a.b`: `\Aa\.b\n?\z`,
	} {
		if got, ok := policyLikeRegexp(pattern); !ok || got != want {
			t.Errorf("%s = %s, %v; want %s", pattern, got, ok, want)
		}
	}
	if _, ok := policyLikeRegexp("[a"); ok {
		t.Error("an unclosed bracket was accepted")
	}
}
