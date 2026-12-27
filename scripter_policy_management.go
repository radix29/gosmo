package gosmo

import (
	"context"
	"strings"
)

// ============================================================
// ServerScripter — Policy Management
// ============================================================

// scripter_policy_management.go scripts policies and conditions as the
// msdb.dbo.sp_syspolicy_* calls that create and delete them, the same ones
// Policies.CreatePolicy, Policies.CreateCondition and the two Drops send, built
// by the same functions.
//
// The calls carry what SSMS's Script Policy as and Script Condition as carry
// (testdata/policy/ssms), and depart from its text in three ways:
//
//   - DROP names the object. SSMS writes its id, which on another server, or
//     here once the object was recreated, is a different object's.
//   - A policy and its object set are one batch that applies all or nothing.
//     SSMS writes two, and a failed second one leaves the object set behind.
//   - A policy goes in before its target sets, and one evaluated on change is
//     enabled last; see "What the procedures do" in policy_management_write.go.
//
// Like SSMS, a system object is scripted as any other: the server does not
// protect it from the DROP.

// policyScriptBatch writes one batch, behind guard when opts asks for guards.
func policyScriptBatch(sb *strings.Builder, opts ScriptOptions, guard, batch string) {
	if opts.IncludeIfNotExists {
		batch = guard + "BEGIN\n" + batch + "\nEND"
	}
	sb.WriteString(batch)
	sb.WriteString("\nGO\n")
}

// ScriptPolicyCondition generates the CREATE (or DROP) script for one
// condition. The expression is written as stored, so one ParsePolicyExpr does
// not recognize is scripted too. The server refuses the DROP while a policy
// uses the condition.
func (sc *ServerScripter) ScriptPolicyCondition(ctx context.Context, name string) (string, error) {
	c, err := sc.server.Policies().ConditionByName(ctx, name)
	if err != nil {
		return "", err
	}
	return buildPolicyConditionScript(c, sc.opts), nil
}

func buildPolicyConditionScript(c *PolicyCondition, opts ScriptOptions) string {
	exists := "EXISTS (SELECT 1 FROM msdb.dbo.syspolicy_conditions WHERE name = " + QuoteLiteral(c.Name) + ")\n"
	drop := "IF " + exists + "    " + policyDelete("sp_syspolicy_delete_condition", c.Name) + ";\nGO\n"
	return opts.envelope(drop, "IF NOT "+exists, func(sb *strings.Builder) {
		var a procArgs
		a.str("@name", c.Name)
		a.str("@description", c.Description)
		a.str("@facet", c.Facet)
		a.policyExprXML(c.Expression, c.NameConditionType, c.ObjectName)
		sb.WriteString(a.exec("sp_syspolicy_add_condition"))
		sb.WriteString(";\nGO\n")
	})
}

// ScriptPolicy generates the CREATE (or DROP) script for one policy with its
// object set, target sets and levels. The conditions it names, its category
// and its Agent schedule are not scripted with it and must exist; the schedule
// is named by its schedule_uid, which another server does not share, so a
// comment says so. A CREATE of an enabled policy enables it.
//
// The DROP deletes the object set, evaluation history and health state too.
func (sc *ServerScripter) ScriptPolicy(ctx context.Context, name string) (string, error) {
	pm := sc.server.Policies()
	p, err := pm.PolicyByName(ctx, name)
	if err != nil {
		return "", err
	}
	var set *PolicyObjectSet
	if p.ObjectSetID != 0 && sc.opts.verb() != ScriptDrop {
		if set, err = pm.ObjectSetByName(ctx, p.ObjectSetName); err != nil {
			return "", err
		}
	}
	return buildPolicyScript(p, set, sc.opts), nil
}

// createRequest is the request that recreates the policy, its targets aside.
func (p *Policy) createRequest() CreatePolicyRequest {
	return CreatePolicyRequest{
		Name:           p.Name,
		Condition:      p.ConditionName,
		Facet:          p.Facet,
		EvaluationMode: p.EvaluationMode,
		IsEnabled:      p.IsEnabled,
		ScheduleUID:    p.ScheduleUID,
		RootCondition:  p.RootConditionName,
		Category:       p.Category,
		Description:    p.Description,
		HelpText:       p.HelpText,
		HelpLink:       p.HelpLink,
	}
}

// buildPolicyScript scripts p with set, nil when it has none. The target sets
// are the stored ones, not the facet catalogue's, which need not know the
// facet.
func buildPolicyScript(p *Policy, set *PolicyObjectSet, opts ScriptOptions) string {
	exists := "EXISTS (SELECT 1 FROM msdb.dbo.syspolicy_policies WHERE name = " + QuoteLiteral(p.Name) + ")\n"
	drop := "IF " + exists + "BEGIN\n" + atomicBatch(policyDropStmts(p.Name)) + "\nEND\nGO\n"
	return opts.envelope(drop, "", func(sb *strings.Builder) {
		if p.ScheduleUID != "" {
			sb.WriteString("-- The policy's SQL Server Agent schedule is not scripted. @schedule_uid must name one on this server.\n")
		}
		req := p.createRequest()
		var stmts []string
		if set == nil {
			stmts = policyInsertStmts(req, "", nil)
		} else {
			req.Facet = set.Facet
			stmts = policyInsertStmts(req, set.Name, policyTargetSetStmts(set.Name, set.TargetSets))
		}
		policyScriptBatch(sb, opts, "IF NOT "+exists, atomicBatch(stmts))
	})
}
