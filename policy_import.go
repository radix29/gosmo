package gosmo

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// policy_import.go puts a policy file on a server, as SSMS's Import Policy
// does, with these differences:
//
//   - It is one transaction. A failed import in SSMS leaves behind the
//     schedule, the conditions and the category it had created.
//   - A schedule already on the server is used when it runs at the same times.
//     SSMS also wants the same name and state, and otherwise adds another.
//   - A policy evaluated on demand imports disabled with PolicyImportEnable,
//     where SSMS fails.

// PolicyImportState is what an import makes of a policy's Enabled.
type PolicyImportState int

const (
	// PolicyImportPreserve keeps what the file says.
	PolicyImportPreserve PolicyImportState = iota
	// PolicyImportEnable enables the policy, unless it is evaluated on demand.
	PolicyImportEnable
	// PolicyImportDisable disables it.
	PolicyImportDisable
)

// PolicyImportOptions are the choices SSMS's Import dialog offers.
type PolicyImportOptions struct {
	// Replace changes a policy of the same name, and conditions that differ, to
	// what the file has. Without it either one is an error. The policy keeps
	// its evaluation history.
	Replace bool
	State   PolicyImportState
}

// PolicyImportPlan is what importing a file would meet on the server.
type PolicyImportPlan struct {
	File *PolicyFile
	// Policy is the policy the import would replace, nil when there is none.
	Policy *Policy
	// Conditions are File's, in its order.
	Conditions []PolicyImportCondition
	// NewCategory is set when the policy's category is not on the server. The
	// file has only its name, so it is created as SSMS creates it, mandating
	// database subscriptions.
	NewCategory bool
	// NewSchedule is set when the policy needs a schedule the server does not
	// have. ScheduleUID is the one to use or, for a new one, to give it. It is
	// empty when the policy is to have none.
	NewSchedule bool
	ScheduleUID string
}

// PolicyImportCondition is one condition of a file and its namesake.
type PolicyImportCondition struct {
	Request CreatePolicyConditionRequest
	// Existing is the server's condition of that name, nil when there is none.
	Existing *PolicyCondition
	// Same reports that Existing tests the same on the same facet, and is used
	// as it is. As in SSMS, a different description does not count.
	Same bool
}

// Differs reports a condition of the same name that tests something else.
// Replacing it changes it for every policy that uses it: see
// PolicyCondition.DependentPolicies.
func (c PolicyImportCondition) Differs() bool { return c.Existing != nil && !c.Same }

// PlanImport compares a file with the server and changes nothing. A condition
// whose namesake is on another facet cannot be replaced, and is refused with
// ErrInvalidRequest, as is a schedule the file only names and the server does
// not have, when the policy is evaluated on schedule. With another mode that
// uid is left out of the import: it is what a deleted schedule leaves behind.
func (pm Policies) PlanImport(ctx context.Context, f *PolicyFile) (*PolicyImportPlan, error) {
	if err := f.Validate(); err != nil {
		return nil, err
	}
	plan := &PolicyImportPlan{File: f}
	fail := func(err error) (*PolicyImportPlan, error) {
		return nil, fmt.Errorf("gosmo: import policy %q: %w", f.Policy.Name, err)
	}
	var err error
	if plan.Policy, err = foundOrNil(pm.PolicyByName(ctx, f.Policy.Name)); err != nil {
		return nil, err
	}
	for _, req := range f.Conditions {
		c := PolicyImportCondition{Request: req}
		if c.Existing, err = foundOrNil(pm.ConditionByName(ctx, req.Name)); err != nil {
			return nil, err
		}
		if c.Existing != nil {
			if c.Existing.Facet != req.Facet {
				return fail(invalidf("the server has a condition %q on another facet, %s, and a condition's facet cannot be changed",
					c.Existing.Name, c.Existing.Facet))
			}
			c.Same = samePolicyExpr(c.Existing, req.Expression)
		}
		plan.Conditions = append(plan.Conditions, c)
	}
	if name := f.Policy.Category; name != "" {
		category, err := foundOrNil(pm.CategoryByName(ctx, name))
		if err != nil {
			return nil, err
		}
		plan.NewCategory = category == nil
	}
	if uid := f.Policy.ScheduleUID; uid != "" {
		s, err := foundOrNil(pm.server.ScheduleByUID(ctx, uid))
		if err != nil {
			return nil, err
		}
		plan.ScheduleUID = uid
		switch {
		case f.Schedule == nil && s == nil && f.Policy.EvaluationMode != PolicyOnSchedule:
			plan.ScheduleUID = ""
		case f.Schedule == nil && s == nil:
			return fail(invalidf("the file does not describe the policy's schedule %s, and the server does not have it", uid))
		case f.Schedule == nil:
		case s == nil:
			plan.NewSchedule = true
		case s.createRequest().frequency() != f.Schedule.frequency():
			plan.NewSchedule, plan.ScheduleUID = true, newGUID()
		}
	}
	return plan, nil
}

// foundOrNil turns a by-name read's ErrNotFound into nil.
func foundOrNil[T any](v *T, err error) (*T, error) {
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return v, err
}

// samePolicyExpr reports whether c tests e, whatever the layout of its XML.
func samePolicyExpr(c *PolicyCondition, e PolicyExpr) bool {
	stored, err := c.ParseExpression()
	if err != nil {
		return false
	}
	a, errA := FormatPolicyExpr(stored)
	b, errB := FormatPolicyExpr(e)
	return errA == nil && errB == nil && a == b
}

// frequency is when the schedule runs, for comparing.
func (req CreateScheduleRequest) frequency() CreateScheduleRequest {
	req.Name, req.OwnerLoginName, req.UID, req.Enabled = "", "", "", false
	return req
}

func newGUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// ImportPolicy creates the file's policy, and the conditions, category and
// schedule it needs that the server does not have, all or nothing. It returns
// the policy read back, or, under Scripting(ctx), the PolicyRef handle.
// PlanImport tells beforehand what it will meet; it is asked again here, inside
// the transaction.
//
// PolicyAdministratorRole is enough, schedule included: it is a member of
// SQLAgentOperatorRole. A replaced policy's old schedule stays. The server does
// not protect system objects, so Replace changes those too.
func (pm Policies) ImportPolicy(ctx context.Context, f *PolicyFile, o PolicyImportOptions) (*Policy, error) {
	var imported *Policy
	err := pm.server.InTransaction(ctx, func(ctx context.Context) error {
		plan, err := pm.PlanImport(ctx, f)
		if err != nil {
			return err
		}
		if !o.Replace {
			if err := plan.conflict(); err != nil {
				return fmt.Errorf("gosmo: import policy %q: %w", f.Policy.Name, err)
			}
		}
		imported, err = pm.runImport(ctx, plan, o.State)
		return err
	})
	if err != nil {
		return nil, err
	}
	return imported, nil
}

// conflict refuses an import that would replace something.
func (plan *PolicyImportPlan) conflict() error {
	if plan.Policy != nil {
		return invalidf("the server already has a policy of that name")
	}
	if i := slices.IndexFunc(plan.Conditions, PolicyImportCondition.Differs); i >= 0 {
		return invalidf("the server already has a condition %q, which differs from the file's", plan.Conditions[i].Existing.Name)
	}
	return nil
}

func (pm Policies) runImport(ctx context.Context, plan *PolicyImportPlan, state PolicyImportState) (*Policy, error) {
	req := plan.File.Policy
	switch state {
	case PolicyImportEnable:
		req.IsEnabled = req.EvaluationMode != PolicyOnDemand
	case PolicyImportDisable:
		req.IsEnabled = false
	}
	for _, c := range plan.Conditions {
		var err error
		switch {
		case c.Existing == nil:
			_, err = pm.CreateCondition(ctx, c.Request)
		case !c.Same:
			err = c.Existing.Alter(ctx, PolicyConditionChanges{Expression: c.Request.Expression, Description: &c.Request.Description})
		}
		if err != nil {
			return nil, err
		}
	}
	if plan.NewCategory {
		if _, err := pm.CreateCategory(ctx, CreatePolicyCategoryRequest{Name: req.Category, MandateDatabaseSubscriptions: true}); err != nil {
			return nil, err
		}
	}
	req.ScheduleUID = plan.ScheduleUID
	if plan.NewSchedule {
		s := *plan.File.Schedule
		s.UID, s.Enabled = req.ScheduleUID, true
		if strings.TrimSpace(s.Name) == "" {
			s.Name = req.Name
		}
		if _, err := pm.server.CreateSchedule(ctx, s); err != nil {
			return nil, err
		}
	}
	if plan.Policy == nil {
		return pm.CreatePolicy(ctx, req)
	}
	err := plan.Policy.Alter(ctx, PolicyChanges{
		Condition: &req.Condition, Facet: req.Facet, Targets: req.Targets,
		EvaluationMode: &req.EvaluationMode, IsEnabled: &req.IsEnabled, ScheduleUID: &req.ScheduleUID,
		RootCondition: &req.RootCondition, Category: &req.Category,
		Description: &req.Description, HelpText: &req.HelpText, HelpLink: &req.HelpLink,
	})
	return plan.Policy, err
}
