package gosmo

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// policy_evaluate.go evaluates a policy on demand: it finds the policy's
// targets, reads the properties its condition tests and computes the condition
// for each. The server has no statement for this: SSMS does it in .NET, with a
// library whose rules this follows (policy_eval_expr.go has those of the
// expression).
//
// It only reads. Nothing is recorded in the policy history, which SSMS does.
//
// # What it covers
//
// The facets in policyEvalSources, and of those the properties
// policy_eval_props.go lists. Anything else is refused with ErrUnsupported
// before a target is read, never taken as passed: CheckEvaluable says whether
// a condition is covered.
//
// # Where it departs from Microsoft's library
//
//   - A target that fails to evaluate does not stop the others.
//   - GetDate() is the server's clock, which is the one a database's dates are
//     in, not the client's.
//   - A property the login may not read is an error. SMO takes some of them as
//     false.

// PolicyEvaluation is the outcome of Policy.Evaluate.
type PolicyEvaluation struct {
	Policy *Policy
	// ServerExcluded reports that the policy's server restriction does not hold
	// for this server: the policy does not apply, and Targets is empty.
	ServerExcluded bool
	// Targets are the objects evaluated, by kind, database, schema and name.
	// Empty is also what a policy with no target of its own on the server has.
	Targets []*PolicyTargetResult
}

// PolicyTargetResult is the evaluation of one target.
type PolicyTargetResult struct {
	// Object is the SMO class of the target: Database, Table.
	Object string
	// Database and Schema are empty for a target that is in none.
	Database string
	Schema   string
	Name     string
	// Passed reports that the target complies. It is false when Err is not nil.
	Passed bool
	// Result has the condition's comparisons and what each compared, nil when
	// the target could not be read.
	Result *PolicyResult
	// Err is why the target was not evaluated: neither compliant nor in
	// violation. Object is Database, and Name that database, when what failed is
	// listing the targets in it.
	Err error
}

// Passed reports whether every target complies. An excluded server and a
// policy without targets pass, as in SSMS.
func (e *PolicyEvaluation) Passed() bool {
	return !slices.ContainsFunc(e.Targets, func(t *PolicyTargetResult) bool { return !t.Passed })
}

// policyEvalSource is where a facet's targets and properties are read.
type policyEvalSource struct {
	props map[string]policyProp
	// list reads the targets of one target set.
	list func(*policyEvaluator, context.Context, *PolicyTargetSet) ([]policyEvalTarget, error)
}

var policyEvalSources = map[string]policyEvalSource{
	"Database":             {policyDatabaseProps, (*policyEvaluator).databases},
	"IDatabaseOptions":     {policyDatabaseProps, (*policyEvaluator).databases},
	"Login":                {policyLoginProps, (*policyEvaluator).logins},
	"ILoginOptions":        {policyLoginProps, (*policyEvaluator).logins},
	"Server":               {policyServerProps, (*policyEvaluator).serverTarget},
	"IServerInformation":   {policyServerProps, (*policyEvaluator).serverTarget},
	"IServerSettings":      {policyServerProps, (*policyEvaluator).serverTarget},
	"IServerSecurityFacet": {policyServerProps, (*policyEvaluator).serverTarget},
	"ISurfaceAreaFacet":    {policyServerProps, (*policyEvaluator).serverTarget},
	"IMultipartNameFacet":  {policyNameProps, (*policyEvaluator).namedObjects},
}

// ============================================================
// What can be evaluated
// ============================================================

// CanEvaluate reports whether Policy.Evaluate covers the facet at all.
// CheckEvaluable answers for a condition on it.
func (f *PolicyFacetInfo) CanEvaluate() bool {
	_, ok := policyEvalSources[f.Name]
	return ok
}

// CheckEvaluable reports, as an error wrapping ErrUnsupported, what keeps
// Policy.Evaluate from computing e, a condition's expression on the facet: the
// facet, a property or a function it does not cover, or an element
// ParsePolicyExpr does not recognize. It asks no server, so it says nothing of
// a property the server's version lacks.
func (f *PolicyFacetInfo) CheckEvaluable(e PolicyExpr) error {
	if err := checkPolicyEvaluable(f.Name, e); err != nil {
		return unsupportedf("gosmo: evaluate policy expression: %w", err)
	}
	return nil
}

func checkPolicyEvaluable(facet string, e PolicyExpr) error {
	source, ok := policyEvalSources[facet]
	if !ok {
		name := facet
		if info, ok := PolicyFacetInfoByName(facet); ok {
			name = info.DisplayName
		}
		return unsupportedf("the facet %s is not supported", name)
	}
	return checkPolicyProps(facet, source.props, e)
}

func checkPolicyProps(facet string, props map[string]policyProp, e PolicyExpr) (err error) {
	info, _ := PolicyFacetInfoByName(facet)
	InspectPolicyExpr(e, func(e PolicyExpr) bool {
		switch e := e.(type) {
		case *PolicyAttribute:
			_, known := info.Property(e.Name)
			if _, ok := props[e.Name]; !ok || !known {
				err = cmp.Or(err, unsupportedf("the property %s of the facet %s is not supported", e.Name, info.DisplayName))
			}
		case *PolicyFunction:
			if _, ok := policyFunctionArgs[e.Name]; !ok {
				err = cmp.Or(err, unsupportedf("%s() is not supported", e.Name))
			}
		case *PolicyUnknownExpr:
			err = cmp.Or(err, unsupportedf("the expression has an element that is not known, %s", e.Name))
		case *PolicyConstant:
			if _, verr := policyConstantValue(e); errors.Is(verr, ErrUnsupported) {
				err = cmp.Or(err, verr)
			}
		}
		return err == nil
	})
	return err
}

// ============================================================
// Evaluating
// ============================================================

// policyEvaluator holds what one evaluation reads once.
type policyEvaluator struct {
	server     *Server
	facet      *PolicyFacetInfo
	check      PolicyExpr
	conditions map[int]*policyEvalCondition
	// subscribers are the databases of a category that does not apply to all,
	// nil for one that does.
	subscribers []string
	byCategory  bool
	now         time.Time
}

type policyEvalCondition struct {
	*PolicyCondition
	expr PolicyExpr
}

// policyEvalTarget is a target with the values of the properties the condition
// tests, or the error reading them.
type policyEvalTarget struct {
	object, database, schema, name string
	collation                      string
	values                         map[string]any
	err                            error
}

// Evaluate evaluates the policy now, whether or not it is enabled, against the
// server's current state. It changes nothing on the server and records nothing
// in the policy history.
//
// It evaluates the facets and properties CheckEvaluable accepts and refuses any
// other policy with ErrUnsupported. An error is one that keeps the whole policy
// from being evaluated; a target's own is in its result.
func (p *Policy) Evaluate(ctx context.Context) (*PolicyEvaluation, error) {
	what := fmt.Sprintf("evaluate policy %q", p.Name)
	if err := requireID(what, p.ID != 0); err != nil {
		return nil, err
	}
	out, err := p.evaluate(ctx)
	if err != nil {
		return nil, fmt.Errorf("gosmo: %s: %w", what, unprefixed{err})
	}
	return out, nil
}

// unprefixed drops the "gosmo: " of an exported read's error, which the caller
// adds again.
type unprefixed struct{ error }

func (e unprefixed) Error() string { return strings.TrimPrefix(e.error.Error(), "gosmo: ") }
func (e unprefixed) Unwrap() error { return e.error }

func (p *Policy) evaluate(ctx context.Context) (*PolicyEvaluation, error) {
	s := p.server
	pm := s.Policies()
	ev := &policyEvaluator{server: s, conditions: map[int]*policyEvalCondition{}}
	conditions, err := pm.Conditions(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range conditions {
		ev.conditions[c.ID] = &policyEvalCondition{PolicyCondition: c}
	}

	check, err := ev.condition(p.ConditionID)
	if err != nil {
		return nil, err
	}
	if err := checkPolicyEvaluable(check.Facet, check.expr); err != nil {
		return nil, err
	}
	ev.facet, _ = PolicyFacetInfoByName(check.Facet)
	ev.check = check.expr

	if p.ObjectSetID == 0 {
		return nil, invalidf("the policy has no object set")
	}
	set, err := pm.ObjectSetByName(ctx, p.ObjectSetName)
	if err != nil {
		return nil, err
	}

	if err := s.queryRowScan(ctx, "SELECT GETDATE()", nil, &ev.now); err != nil {
		return nil, fmt.Errorf("read the server's time: %w", err)
	}
	out := &PolicyEvaluation{Policy: p}
	if p.RootConditionID != 0 {
		holds, err := ev.restriction(ctx, p.RootConditionID)
		if err != nil {
			return nil, fmt.Errorf("server restriction %s: %w", p.RootConditionName, err)
		}
		if !holds {
			out.ServerExcluded = true
			return out, nil
		}
	}
	if err := ev.readCategory(ctx, p); err != nil {
		return nil, err
	}

	for _, ts := range set.TargetSets {
		if !ts.IsEnabled {
			continue
		}
		targets, err := policyEvalSources[ev.facet.Name].list(ev, ctx, ts)
		if err != nil {
			return nil, err
		}
		for _, t := range targets {
			out.Targets = append(out.Targets, ev.evaluate(t))
		}
	}
	slices.SortStableFunc(out.Targets, func(a, b *PolicyTargetResult) int {
		return cmp.Or(cmp.Compare(a.Object, b.Object), cmp.Compare(a.Database, b.Database),
			cmp.Compare(a.Schema, b.Schema), cmp.Compare(a.Name, b.Name))
	})
	return out, nil
}

// condition returns a condition with its expression parsed.
func (ev *policyEvaluator) condition(id int) (*policyEvalCondition, error) {
	c := ev.conditions[id]
	if c == nil {
		return nil, notFoundf("condition %d not found", id)
	}
	if c.expr == nil {
		e, err := parsePolicyExpr(c.Expression)
		if err != nil {
			return nil, fmt.Errorf("condition %q: %w", c.Name, err)
		}
		c.expr = e
	}
	return c, nil
}

// restriction evaluates the server restriction.
func (ev *policyEvaluator) restriction(ctx context.Context, id int) (bool, error) {
	c, err := ev.condition(id)
	if err != nil {
		return false, err
	}
	if err := checkPolicyEvaluable(c.Facet, c.expr); err != nil {
		return false, err
	}
	info, _ := PolicyFacetInfoByName(c.Facet)
	t, err := ev.readServer(ctx, info, c.expr)
	if err != nil {
		return false, err
	}
	holds, _, err := evaluatePolicyExpr(c.expr, ev.context(t))
	return holds, err
}

func (ev *policyEvaluator) readCategory(ctx context.Context, p *Policy) error {
	if p.CategoryID == 0 { // the default category applies to every database
		return nil
	}
	pm := ev.server.Policies()
	c, err := pm.CategoryByName(ctx, p.Category)
	if err != nil {
		return err
	}
	if c.MandateDatabaseSubscriptions {
		return nil
	}
	subs, err := pm.CategorySubscriptions(ctx)
	if err != nil {
		return err
	}
	ev.byCategory = true
	for _, s := range subs {
		if s.CategoryID == p.CategoryID && s.TargetType == "DATABASE" {
			ev.subscribers = append(ev.subscribers, s.Target)
		}
	}
	return nil
}

func (ev *policyEvaluator) context(t policyEvalTarget) *policyEvalContext {
	return &policyEvalContext{collation: t.collation, now: ev.now, property: func(name string) (any, error) {
		return t.values[name], nil
	}}
}

func (ev *policyEvaluator) evaluate(t policyEvalTarget) *PolicyTargetResult {
	r := &PolicyTargetResult{Object: t.object, Database: t.database, Schema: t.schema, Name: t.name, Err: t.err}
	if t.err == nil {
		r.Passed, r.Result, r.Err = evaluatePolicyExpr(ev.check, ev.context(t))
	}
	return r
}

// policyProperties are the names of the properties an expression tests, once
// each.
func policyProperties(e PolicyExpr) []string {
	var names []string
	InspectPolicyExpr(e, func(e PolicyExpr) bool {
		if a, ok := e.(*PolicyAttribute); ok && !slices.Contains(names, a.Name) {
			names = append(names, a.Name)
		}
		return true
	})
	return names
}

// checkVersion refuses a property the server's version does not have.
func (ev *policyEvaluator) checkVersion(name string, p policyProp) error {
	if p.since != 0 && ev.server.before(p.since) {
		return unsupportedf("the property %s does not exist on this version of SQL Server", name)
	}
	return nil
}
