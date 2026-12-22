package gosmo

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

type policyEvaluationCase struct {
	Name, XML        string
	Result           bool
	Error            string
	Actual, Expected *string // nil for a list or a date
}

// TestPolicyEvaluationMatchesLibrary computes every expression in
// evaluations.json and compares with Microsoft's library. An error is only
// compared as one: its text is ours.
func TestPolicyEvaluationMatchesLibrary(t *testing.T) {
	data, err := os.ReadFile("testdata/policy/evaluations.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []policyEvaluationCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 190 {
		t.Fatalf("only %d cases", len(cases))
	}
	// .NET compares ß with SS by the rules of the language, which this does not.
	differs := map[string]bool{"Upper('straße') = 'STRASSE'": true}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			e, err := ParsePolicyExpr(c.XML)
			if err != nil {
				t.Fatal(err)
			}
			got, r, err := evaluatePolicyExpr(e, &policyEvalContext{collation: "SQL_Latin1_General_CP1_CI_AS"})
			if (err != nil) != (c.Error != "") {
				t.Fatalf("error = %v, library's %q", err, c.Error)
			}
			if err != nil {
				return
			}
			if got != c.Result != differs[c.Name] {
				t.Errorf("result = %v, library's %v", got, c.Result)
			}
			if c.Actual == nil && c.Expected == nil {
				return
			}
			if len(r.Clauses) != 1 {
				t.Fatalf("%d clauses, want 1", len(r.Clauses))
			}
			clause := r.Clauses[0]
			if !clause.Evaluated || clause.Passed != got {
				t.Errorf("clause = %+v, result %v", clause, got)
			}
			if c.Actual != nil && clause.Actual != *c.Actual {
				t.Errorf("actual = %q, library's %q", clause.Actual, *c.Actual)
			}
			if c.Expected != nil && clause.Expected != *c.Expected {
				t.Errorf("expected = %q, library's %q", clause.Expected, *c.Expected)
			}
		})
	}
}

func policyTestFlags(op string, left, right PolicyExpr) PolicyExpr {
	return &PolicyOperator{Op: op, Left: left, Right: right}
}

func TestPolicyEvaluation(t *testing.T) {
	const audit = "Microsoft.SqlServer.Management.Smo.AuditLevel"
	auditType := policyFacetCatalog().types[audit]
	attribute := func(name, class string) PolicyExpr { return &PolicyAttribute{Name: name, TypeClass: class} }
	text := func(s string) PolicyExpr { return &PolicyConstant{Type: "System.String", Value: s} }
	call := func(name string, args ...PolicyExpr) PolicyExpr { return &PolicyFunction{Name: name, Args: args} }
	level := attribute("AuditLevel", policyClassNumeric)
	failure := call("Enum", text(audit), text("Failure"))
	values := map[string]any{
		"AuditLevel": policyEnum{auditType, 3}, "Name": "Sales", "IsLocked": nil,
		"CreateDate": time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	date := attribute("CreateDate", "DateTime")

	for _, c := range []struct {
		name, collation string
		e               PolicyExpr
		want, fails     bool
		clause          PolicyClauseResult
	}{
		{name: "flags contain the member", e: policyTestFlags("=", level, failure), want: true, clause: PolicyClauseResult{Actual: "All", Expected: "Failure"}},
		{name: "flags, constant first", e: policyTestFlags("!=", failure, level), want: false, clause: PolicyClauseResult{Actual: "Failure", Expected: "All"}},
		{name: "case under CI", e: policyTestFlags("=", attribute("Name", "String"), text("SALES")), want: true, clause: PolicyClauseResult{Actual: "Sales", Expected: "SALES"}},
		{name: "case under CS", collation: "Latin1_General_CS_AS", e: policyTestFlags("=", attribute("Name", "String"), text("SALES")), clause: PolicyClauseResult{Actual: "Sales", Expected: "SALES"}},
		{name: "LIKE under CS", collation: "Latin1_General_BIN2", e: policyTestFlags("LIKE", attribute("Name", "String"), text("s%")), clause: PolicyClauseResult{Actual: "Sales", Expected: "s%"}},
		{name: "accents are not guessed", collation: "Latin1_General_CI_AI", e: policyTestFlags("!=", attribute("Name", "String"), text("Sáles")), fails: true, clause: PolicyClauseResult{Actual: "Sales", Expected: "Sáles"}},
		{name: "no value", e: policyTestFlags("!=", attribute("IsLocked", "Bool"), call("True")), fails: true, clause: PolicyClauseResult{Expected: "True"}},
		{name: "a date", e: policyTestFlags("<", date, call("GetDate")), want: true, clause: PolicyClauseResult{Actual: "2020-01-02 03:04:05", Expected: "2021-01-01 00:00:00"}},
		{name: "a function of a property", e: policyTestFlags("=", call("DatePart", text("dd"), date), &PolicyConstant{Type: "System.Double", Value: "2"}), want: true, clause: PolicyClauseResult{Actual: "2", Expected: "2"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, r, err := evaluatePolicyExpr(c.e, &policyEvalContext{
				collation: c.collation, now: time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC),
				property: func(name string) (any, error) { return values[name], nil },
			})
			if got != c.want || (err != nil) != c.fails {
				t.Fatalf("= %v, %v; want %v, error %v", got, err, c.want, c.fails)
			}
			c.clause.Expr, c.clause.Evaluated, c.clause.Passed = c.e, !c.fails, c.want
			if len(r.Clauses) != 1 || r.Clauses[0] != c.clause {
				t.Errorf("clauses = %+v, want %+v", r.Clauses, c.clause)
			}
		})
	}
}

// An error in one clause is the result's, and the others are still computed.
func TestPolicyEvaluationErrorKeepsClauses(t *testing.T) {
	number := func(s string) PolicyExpr { return &PolicyConstant{Type: "System.Double", Value: s} }
	bad := policyTestFlags("=", number("1"), &PolicyConstant{Type: "System.String", Value: "a"})
	good := policyTestFlags("=", number("1"), number("1"))
	passed, r, err := evaluatePolicyExpr(&PolicyOperator{Op: "OR", Left: bad, Right: &PolicyGroup{Expr: good}}, &policyEvalContext{})
	if passed || err == nil {
		t.Fatalf("= %v, %v; want an error", passed, err)
	}
	if len(r.Clauses) != 2 || r.Clauses[0].Evaluated || !r.Clauses[1].Evaluated || !r.Clauses[1].Passed {
		t.Errorf("clauses = %+v", r.Clauses)
	}
}
