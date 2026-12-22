package gosmo

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf16"
)

// policy_management_write.go is the write half of policy_management.go:
// conditions, policies with their object sets, categories and the settings.
// Every write is one or more msdb.dbo.sp_syspolicy_* procedure calls.
//
// # Permissions
//
// The procedures want a member of msdb's PolicyAdministratorRole, or msdb's
// dbo, which is what a sysadmin is there, and refuse anyone else with Msg 15003
// or 229. That includes a member of msdb's db_owner role and a login with
// CONTROL SERVER: they may execute the procedures, whose own check then
// refuses them. PolicyConfigurationChanges.Enabled needs more than the role:
// it alters msdb's syspolicy_event_queue, refused to a member with nothing
// else (Msg 15151). Probed on 13, 14 and 17, 2026-12-22.
//
// # What the server does not check
//
// A system policy, condition or category is protected by SSMS alone: the
// procedures alter, rename and delete one like any other. Test IsSystem first.
//
// # What the procedures do that a caller would not guess
//
//   - sp_syspolicy_update_policy clears the schedule when @schedule_uid is
//     omitted, so every Policy.Alter sends the stored one back.
//   - It accepts a check condition on another facet than the object set's
//     unless the object set is sent along. Then it, like
//     sp_syspolicy_add_policy, does nothing but return 1: the message has
//     severity 0. policyFacetChecked turns that into an error.
//   - It accepts a server restriction on a policy evaluated on change, which
//     sp_syspolicy_add_policy refuses. Policy.Alter refuses it itself.
//   - It leaves its own transaction open when the category does not exist;
//     the atomic batch rolls that back.
//   - The server vets an on-change policy's level conditions (Msg 34016) only
//     while they are attached to it, and its use of ExecuteSql (Msg 34017)
//     only as it is enabled. So a policy goes in before its target sets, and
//     is enabled after them.
//   - A name over sysname's 128 UTF-16 units is cut short without a word, so
//     every create and rename checks it with policyNameFits.
//   - Renaming a policy leaves its object set's name alone, so the name a new
//     policy's object set would get may be taken.
//   - The triggers behind the policy and condition tables end the transaction
//     when they refuse. So a write that can reach one is an execAtomic even as
//     a single statement: inside InTransaction, whatever followed a swallowed
//     refusal would otherwise run, and commit, on its own.

// policyNameFits refuses a name the procedures' sysname parameters would cut
// short without a word: the object would get a shorter name than asked for.
// It returns a bare error; the caller adds the operation.
func policyNameFits(name string) error {
	if len(utf16.Encode([]rune(name))) > 128 {
		return invalidf("the name is longer than 128 characters: %q", name)
	}
	return nil
}

// policyRename is the EXEC of one of the three rename procedures.
func policyRename(proc, name, newName string) string {
	var a procArgs
	a.str("@name", name)
	a.str("@new_name", newName)
	return a.exec(proc)
}

// policyDelete is the EXEC of a delete procedure that takes @name.
func policyDelete(proc, name string) string {
	var a procArgs
	a.str("@name", name)
	return a.exec(proc)
}

// ============================================================
// Conditions
// ============================================================

// ConditionRef returns a handle for a condition by name, without reading msdb.
// Every field but Name is zero; ConditionByName is what populates them. Every
// write addresses the condition by name, so the handle is enough for them.
func (pm Policies) ConditionRef(name string) *PolicyCondition {
	return &PolicyCondition{server: pm.server, Name: name}
}

// CreatePolicyConditionRequest describes a new condition.
type CreatePolicyConditionRequest struct {
	Name string
	// Facet is the facet's internal name (IDatabaseOptions).
	Facet string
	// Expression is what the condition tests. ParsePolicyExpr reads one from
	// XML. The server stores it unread: whether its properties exist on the
	// facet shows only when a policy is evaluated.
	Expression  PolicyExpr
	Description string
}

// policyExpr adds e with the name fields that go with it (see
// PolicyNameCondition), which the server does not derive itself.
func (a *procArgs) policyExpr(e PolicyExpr) error {
	xml, err := FormatPolicyExpr(e)
	if err != nil {
		return err
	}
	kind, object := PolicyNameCondition(e)
	a.policyExprXML(xml, kind, object)
	return nil
}

func (a *procArgs) policyExprXML(xml string, nameConditionType int, objectName string) {
	a.str("@expression", xml)
	a.int("@is_name_condition", nameConditionType)
	a.str("@obj_name", objectName)
}

// CreateCondition creates a condition and returns it read back, or, under
// Scripting(ctx), the ConditionRef handle.
func (pm Policies) CreateCondition(ctx context.Context, req CreatePolicyConditionRequest) (*PolicyCondition, error) {
	switch {
	case req.Name == "":
		return nil, invalidf("gosmo: create policy condition: condition has no name")
	case req.Facet == "":
		return nil, invalidf("gosmo: create policy condition %q: condition has no facet", req.Name)
	case req.Expression == nil:
		return nil, invalidf("gosmo: create policy condition %q: condition has no expression", req.Name)
	}
	if err := policyNameFits(req.Name); err != nil {
		return nil, fmt.Errorf("gosmo: create policy condition: %w", err)
	}
	var a procArgs
	a.str("@name", req.Name)
	a.str("@description", req.Description)
	a.str("@facet", req.Facet)
	if err := a.policyExpr(req.Expression); err != nil {
		return nil, err
	}
	if _, err := pm.server.exec(ctx, a.exec("sp_syspolicy_add_condition")); err != nil {
		return nil, fmt.Errorf("gosmo: create policy condition %q: %w", req.Name, err)
	}
	return createdByName(ctx, pm.ConditionRef(req.Name), pm.ConditionByName, req.Name)
}

// PolicyConditionChanges is a change to a condition. A nil field is left as
// stored; an empty Description clears it. The facet is not here: as in SSMS, it
// is fixed when the condition is created.
type PolicyConditionChanges struct {
	Expression  PolicyExpr
	Description *string
}

// Alter applies every field set on o, then reads the condition again into c.
// An empty o issues nothing. A new expression applies at once to every policy
// using the condition.
func (c *PolicyCondition) Alter(ctx context.Context, o PolicyConditionChanges) error {
	if o.Expression == nil && o.Description == nil {
		return nil
	}
	pm := c.server.Policies()
	var a procArgs
	a.str("@name", c.Name)
	a.strPtr("@description", o.Description)
	if o.Expression != nil {
		if err := a.policyExpr(o.Expression); err != nil {
			return err
		}
	}
	if err := pm.server.execAtomic(ctx, []string{a.exec("sp_syspolicy_update_condition")}); err != nil {
		return fmt.Errorf("gosmo: alter policy condition %q: %w", c.Name, err)
	}
	fresh, err := createdByName(ctx, c, pm.ConditionByName, c.Name)
	if err != nil {
		return err
	}
	*c = *fresh
	return nil
}

// Rename renames the condition. Policies refer to it by id and follow.
func (c *PolicyCondition) Rename(ctx context.Context, newName string) error {
	if newName == "" {
		return invalidf("gosmo: rename policy condition %q: new name is empty", c.Name)
	}
	if err := policyNameFits(newName); err != nil {
		return fmt.Errorf("gosmo: rename policy condition %q: %w", c.Name, err)
	}
	if _, err := c.server.exec(ctx, policyRename("sp_syspolicy_rename_condition", c.Name, newName)); err != nil {
		return fmt.Errorf("gosmo: rename policy condition %q: %w", c.Name, err)
	}
	setIfApplied(ctx, &c.Name, newName)
	return nil
}

// Drop deletes the condition. The server refuses while a policy uses it; see
// DependentPolicies.
func (c *PolicyCondition) Drop(ctx context.Context) error {
	if _, err := c.server.exec(ctx, policyDelete("sp_syspolicy_delete_condition", c.Name)); err != nil {
		return fmt.Errorf("gosmo: drop policy condition %q: %w", c.Name, err)
	}
	return nil
}

// ============================================================
// Target sets
// ============================================================

// PolicyTargetSpec is one kind of object a policy applies to: a PolicyTargetSet
// as a write takes it.
type PolicyTargetSpec struct {
	// TypeSkeleton is PolicyFacetTarget.TypeSkeleton, "Server/Database/Table".
	TypeSkeleton string
	// IsEnabled applies the policy to this kind of object.
	IsEnabled bool
	// Levels restrict the steps of TypeSkeleton. A step not listed means every
	// object.
	Levels []PolicyTargetLevelSpec
}

// PolicyTargetLevelSpec restricts one level of a target.
type PolicyTargetLevelSpec struct {
	// TypeSkeleton is PolicyFacetTargetLevel.TypeSkeleton, "Server/Database".
	TypeSkeleton string
	// Condition names the condition an object must meet; empty means every
	// object.
	Condition string
}

// policyLevel is one step of a type skeleton and the condition on it.
type policyLevel struct{ skeleton, name, condition string }

// levels are the steps of the target's skeleton, outermost first, each with its
// condition. The root is not one.
func (t PolicyTargetSpec) levels() ([]policyLevel, error) {
	var levels []policyLevel
	steps := strings.Split(t.TypeSkeleton, "/")
	for i := 1; i < len(steps); i++ {
		levels = append(levels, policyLevel{skeleton: strings.Join(steps[:i+1], "/"), name: steps[i]})
	}
	seen := map[string]bool{}
	for _, l := range t.Levels {
		i := slices.IndexFunc(levels, func(x policyLevel) bool { return x.skeleton == l.TypeSkeleton })
		if i < 0 {
			return nil, invalidf("target %q has no level %q", t.TypeSkeleton, l.TypeSkeleton)
		}
		if seen[l.TypeSkeleton] {
			return nil, invalidf("target %q has level %q twice", t.TypeSkeleton, l.TypeSkeleton)
		}
		seen[l.TypeSkeleton] = true
		levels[i].condition = l.Condition
	}
	return levels, nil
}

// policyTargetsBySkeleton indexes targets, refusing one listed twice.
func policyTargetsBySkeleton(targets []PolicyTargetSpec) (map[string]PolicyTargetSpec, error) {
	m := make(map[string]PolicyTargetSpec, len(targets))
	for _, t := range targets {
		if t.TypeSkeleton == "" {
			return nil, invalidf("a target has no type skeleton")
		}
		if _, ok := m[t.TypeSkeleton]; ok {
			return nil, invalidf("target %q is listed twice", t.TypeSkeleton)
		}
		m[t.TypeSkeleton] = t
	}
	return m, nil
}

const policyDeclareTargetSet = "DECLARE @target_set_id int"

// policyAddTargetsStmts fills a new object set with every target set of the
// facet, as SSMS does: those in targets as described, the others disabled.
func policyAddTargetsStmts(objectSet, facet string, targets []PolicyTargetSpec) ([]string, error) {
	info, ok := PolicyFacetInfoByName(facet)
	if !ok || len(info.Targets) == 0 {
		return nil, unsupportedf("facet %q has no known targets", facet)
	}
	wanted, err := policyTargetsBySkeleton(targets)
	if err != nil {
		return nil, err
	}
	var sets []*PolicyTargetSet
	for _, ft := range info.Targets {
		t := wanted[ft.TypeSkeleton]
		delete(wanted, ft.TypeSkeleton)
		t.TypeSkeleton = ft.TypeSkeleton
		levels, err := t.levels()
		if err != nil {
			return nil, err
		}
		set := &PolicyTargetSet{TypeSkeleton: ft.TypeSkeleton, Type: ft.Type, IsEnabled: t.IsEnabled}
		for _, l := range levels {
			set.Levels = append(set.Levels, &PolicyTargetSetLevel{TypeSkeleton: l.skeleton, Name: l.name, ConditionName: l.condition})
		}
		sets = append(sets, set)
	}
	for _, t := range targets {
		if _, left := wanted[t.TypeSkeleton]; left {
			return nil, invalidf("facet %q has no target %q", facet, t.TypeSkeleton)
		}
	}
	return policyTargetSetStmts(objectSet, sets), nil
}

// policyTargetSetStmts adds sets, with their levels, to an object set.
func policyTargetSetStmts(objectSet string, sets []*PolicyTargetSet) []string {
	if len(sets) == 0 {
		return nil
	}
	stmts := []string{policyDeclareTargetSet}
	for _, ts := range sets {
		var a procArgs
		a.str("@object_set_name", objectSet)
		a.str("@type_skeleton", ts.TypeSkeleton)
		a.str("@type", ts.Type)
		a.bit("@enabled", ts.IsEnabled)
		a.raw("@target_set_id", "@target_set_id OUTPUT")
		stmts = append(stmts, a.exec("sp_syspolicy_add_target_set"))
		for _, l := range ts.Levels {
			var a procArgs
			a.raw("@target_set_id", "@target_set_id")
			a.str("@type_skeleton", l.TypeSkeleton)
			a.str("@level_name", l.Name)
			a.str("@condition_name", l.ConditionName)
			a.int("@target_set_level_id", 0) // an OUTPUT with no default
			stmts = append(stmts, a.exec("sp_syspolicy_add_target_set_level"))
		}
	}
	return stmts
}

// policyUpdateTargetsStmts changes the target sets policy has. The levels go
// after the switch: their trigger is what makes an on-change policy watch the
// new targets.
func policyUpdateTargetsStmts(policy string, targets []PolicyTargetSpec) ([]string, error) {
	if _, err := policyTargetsBySkeleton(targets); err != nil {
		return nil, err
	}
	stmts := []string{policyDeclareTargetSet}
	for _, t := range targets {
		levels, err := t.levels()
		if err != nil {
			return nil, err
		}
		stmts = append(stmts, "SET @target_set_id = (SELECT ts.target_set_id FROM msdb.dbo.syspolicy_target_sets ts "+
			"JOIN msdb.dbo.syspolicy_policies p ON p.object_set_id = ts.object_set_id "+
			"WHERE p.name = "+QuoteLiteral(policy)+" AND ts.type_skeleton = "+QuoteLiteral(t.TypeSkeleton)+")")
		var a procArgs
		a.raw("@target_set_id", "@target_set_id")
		a.bit("@enabled", t.IsEnabled)
		stmts = append(stmts, a.exec("sp_syspolicy_update_target_set"))
		for _, l := range levels {
			var a procArgs
			a.raw("@target_set_id", "@target_set_id")
			a.str("@type_skeleton", l.skeleton)
			a.str("@condition_name", l.condition)
			stmts = append(stmts, a.exec("sp_syspolicy_update_target_set_level"))
		}
	}
	return stmts, nil
}

func policyAddObjectSetStmt(objectSet, facet string) string {
	var a procArgs
	a.str("@object_set_name", objectSet)
	a.str("@facet", facet)
	a.int("@object_set_id", 0) // an OUTPUT with no default
	return a.exec("sp_syspolicy_add_object_set")
}

// freeObjectSetName is the name SSMS gives policy's object set,
// <policy>_ObjectSet, with a number after it when that is taken. It reads the
// server under WithScript too.
func (pm Policies) freeObjectSetName(ctx context.Context, policy string) (string, error) {
	// sysname is 128 UTF-16 units; the rest is for the suffix and a number.
	const room = 128 - len("_ObjectSet_99999")
	units, end := 0, len(policy)
	for i, r := range policy {
		if units += utf16.RuneLen(r); units > room {
			end = i
			break
		}
	}
	base := policy[:end] + "_ObjectSet"
	rows, err := pm.server.query(ctx, `
SELECT object_set_name FROM msdb.dbo.syspolicy_object_sets WHERE object_set_name LIKE @p1 ESCAPE '\'`, likeEscape(base)+"%")
	names, err := scanRows(rows, err, "read policy object set names", func(scan func(...any) error) (string, error) {
		var n string
		err := scan(&n)
		return n, err
	})
	if err != nil {
		return "", err
	}
	collation := pm.server.collation()
	taken := map[string]bool{}
	for _, n := range names {
		taken[NameKey(collation, n)] = true
	}
	name := base
	for i := 1; taken[NameKey(collation, name)]; i++ {
		name = fmt.Sprintf("%s_%d", base, i)
	}
	return name, nil
}

// ============================================================
// Policies
// ============================================================

// PolicyRef returns a handle for a policy by name, without reading msdb. Every
// field but Name is zero; PolicyByName is what populates them. Every write
// addresses the policy by name, so the handle is enough for them.
func (pm Policies) PolicyRef(name string) *Policy {
	return &Policy{server: pm.server, Name: name}
}

// CreatePolicyRequest describes a new policy.
type CreatePolicyRequest struct {
	Name string
	// Condition names the check condition and Facet is that condition's facet;
	// the server refuses another.
	Condition string
	Facet     string
	// Targets are the kinds of object the policy applies to, among the facet's
	// PolicyFacetInfo.Targets. One not listed is created disabled, so with no
	// Targets the policy applies to nothing.
	Targets []PolicyTargetSpec

	EvaluationMode PolicyEvaluationMode
	// IsEnabled needs a mode other than on demand.
	IsEnabled bool
	// ScheduleUID is an Agent schedule's schedule_uid. On schedule needs one.
	ScheduleUID string
	// RootCondition names the server restriction, empty for none. A policy
	// evaluated on change cannot have one.
	RootCondition string
	// Category is empty for the default category.
	Category string

	Description string
	HelpText    string
	HelpLink    string
}

// policyFacetChecked is exec, a call of sp_syspolicy_add_policy or
// sp_syspolicy_update_policy that sends a condition and an object set, followed
// by the error the procedure does not raise when their facets differ.
func policyFacetChecked(exec string) []string {
	return []string{
		"DECLARE @policy_result int",
		strings.Replace(exec, "EXEC ", "EXEC @policy_result = ", 1),
		"IF @policy_result <> 0 RAISERROR(N'The check condition and the object set are on different facets.', 16, 1)",
	}
}

// policyOnChange reports whether m is one of the two on-change modes.
func policyOnChange(m PolicyEvaluationMode) bool {
	return m&(PolicyOnChangePrevent|PolicyOnChangeLogOnly) != 0
}

func policyCreateStmts(req CreatePolicyRequest, objectSet string) ([]string, error) {
	targets, err := policyAddTargetsStmts(objectSet, req.Facet, req.Targets)
	if err != nil {
		return nil, err
	}
	return policyInsertStmts(req, objectSet, targets), nil
}

// policyInsertStmts creates req's policy with objectSet, which targets fill,
// or with none when objectSet is empty. req.Targets is not read.
func policyInsertStmts(req CreatePolicyRequest, objectSet string, targets []string) []string {
	enableLast := req.IsEnabled && policyOnChange(req.EvaluationMode)
	var a procArgs
	a.str("@name", req.Name)
	a.str("@condition_name", req.Condition)
	a.strSet("@policy_category", req.Category)
	a.str("@description", req.Description)
	a.str("@help_text", req.HelpText)
	a.str("@help_link", req.HelpLink)
	a.strSet("@schedule_uid", req.ScheduleUID)
	a.int("@execution_mode", int(req.EvaluationMode))
	a.bit("@is_enabled", req.IsEnabled && !enableLast)
	a.strSet("@root_condition_name", req.RootCondition)
	a.strSet("@object_set", objectSet)
	add := a.exec("sp_syspolicy_add_policy")
	stmts := []string{add}
	if objectSet != "" {
		stmts = slices.Concat([]string{policyAddObjectSetStmt(objectSet, req.Facet)}, policyFacetChecked(add), targets)
	}
	if enableLast {
		var a procArgs
		a.str("@name", req.Name)
		a.strSet("@schedule_uid", req.ScheduleUID)
		a.bit("@is_enabled", true)
		stmts = append(stmts, a.exec("sp_syspolicy_update_policy"))
	}
	return stmts
}

// CreatePolicy creates a policy with its object set, target sets and levels,
// all or nothing, and returns it read back, or, under Scripting(ctx), the
// PolicyRef handle. It reads the names of the object sets first, under
// WithScript too, to pick a free one. A facet Microsoft's library does not
// know has no targets to create, and is refused with ErrUnsupported.
//
// An enabled policy in force on change takes effect at once, server-wide:
// PolicyOnChangePrevent rolls back what violates it.
func (pm Policies) CreatePolicy(ctx context.Context, req CreatePolicyRequest) (*Policy, error) {
	switch {
	case req.Name == "":
		return nil, invalidf("gosmo: create policy: policy has no name")
	case req.Condition == "":
		return nil, invalidf("gosmo: create policy %q: policy has no check condition", req.Name)
	case req.Facet == "":
		return nil, invalidf("gosmo: create policy %q: policy has no facet", req.Name)
	}
	if err := policyNameFits(req.Name); err != nil {
		return nil, fmt.Errorf("gosmo: create policy: %w", err)
	}
	// Built once to refuse a bad request before anything is read.
	if _, err := policyCreateStmts(req, ""); err != nil {
		return nil, fmt.Errorf("gosmo: create policy %q: %w", req.Name, err)
	}
	objectSet, err := pm.freeObjectSetName(ctx, req.Name)
	if err != nil {
		return nil, err
	}
	stmts, err := policyCreateStmts(req, objectSet)
	if err == nil {
		err = pm.server.execAtomic(ctx, stmts)
	}
	if err != nil {
		return nil, fmt.Errorf("gosmo: create policy %q: %w", req.Name, err)
	}
	return createdByName(ctx, pm.PolicyRef(req.Name), pm.PolicyByName, req.Name)
}

// PolicyChanges is a change to a policy. A nil field is left as stored.
type PolicyChanges struct {
	// Condition names another check condition. When it is on another facet, set
	// Facet too; otherwise the server refuses it.
	Condition *string
	// Facet, when not empty, is Condition's facet and gives the policy a new
	// object set on it, as CreatePolicy would with Targets, in place of the one
	// it has. It needs Condition. A target not listed in Targets is created
	// disabled, so with no Targets the policy applies to nothing.
	Facet string
	// Targets replace the description of the target sets they name; without
	// Facet, one not listed is left as stored.
	Targets []PolicyTargetSpec

	EvaluationMode *PolicyEvaluationMode
	IsEnabled      *bool
	// ScheduleUID is an Agent schedule's schedule_uid; empty clears it.
	ScheduleUID *string
	// RootCondition names the server restriction; empty removes it.
	RootCondition *string
	// Category names the category; empty is the default one.
	Category *string

	Description *string
	HelpText    *string
	HelpLink    *string
}

func (o PolicyChanges) empty() bool {
	return !o.properties() && len(o.Targets) == 0
}

// properties reports whether o changes the policy's own row.
func (o PolicyChanges) properties() bool {
	return o.Condition != nil || o.Facet != "" || o.EvaluationMode != nil || o.IsEnabled != nil ||
		o.ScheduleUID != nil || o.RootCondition != nil || o.Category != nil ||
		o.Description != nil || o.HelpText != nil || o.HelpLink != nil
}

// policyStored declares @variable as a column of the policy's row, for an
// argument that must carry the stored value.
func policyStored(variable, sqlType, column, policy string) string {
	return "DECLARE " + variable + " " + sqlType + " = (SELECT " + column +
		" FROM msdb.dbo.syspolicy_policies WHERE name = " + QuoteLiteral(policy) + ")"
}

const policyNoSchedule = "00000000-0000-0000-0000-000000000000"

// policyAlterStmts renders Alter. objectSet is the new object set's name, used
// only with a Facet.
func policyAlterStmts(name string, o PolicyChanges, objectSet string) ([]string, error) {
	if !o.properties() {
		return policyUpdateTargetsStmts(name, o.Targets)
	}
	var stmts []string
	var a procArgs
	a.str("@name", name)
	a.strPtr("@condition_name", o.Condition)
	if o.EvaluationMode != nil {
		a.int("@execution_mode", int(*o.EvaluationMode))
	}
	a.strPtr("@policy_category", o.Category)
	schedule := "@schedule_uid"
	if o.ScheduleUID == nil {
		stmts = append(stmts, policyStored("@schedule_uid", "uniqueidentifier", "schedule_uid", name))
	} else if *o.ScheduleUID == "" {
		schedule = QuoteLiteral(policyNoSchedule)
	} else {
		schedule = QuoteLiteral(*o.ScheduleUID)
	}
	a.raw("@schedule_uid", schedule)
	a.strPtr("@description", o.Description)
	a.strPtr("@help_text", o.HelpText)
	a.strPtr("@help_link", o.HelpLink)
	a.strPtr("@root_condition_name", o.RootCondition)

	enabled := "" // what the last statement of a facet change sets
	switch {
	case o.Facet != "":
		if o.IsEnabled == nil {
			stmts = append(stmts, policyStored("@is_enabled", "bit", "is_enabled", name))
			enabled = "@is_enabled"
		} else if *o.IsEnabled {
			enabled = "1"
		}
		stmts = append(stmts, policyAddObjectSetStmt(objectSet, o.Facet))
		a.str("@object_set", objectSet)
		a.bit("@is_enabled", false)
	case o.Condition != nil:
		// The stored object set, sent so that the server compares facets.
		stmts = append(stmts, policyStored("@object_set_id", "int", "object_set_id", name))
		a.raw("@object_set_id", "@object_set_id")
		fallthrough
	default:
		a.bitPtr("@is_enabled", o.IsEnabled)
	}
	if update := a.exec("sp_syspolicy_update_policy"); o.Condition != nil {
		stmts = append(stmts, policyFacetChecked(update)...)
	} else {
		stmts = append(stmts, update)
	}

	if o.EvaluationMode != nil && policyOnChange(*o.EvaluationMode) || o.RootCondition != nil && *o.RootCondition != "" {
		stmts = append(stmts,
			policyStored("@restricted_mode", "int", "CASE WHEN root_condition_id IS NOT NULL AND execution_mode & 3 <> 0 THEN execution_mode END", name),
			"IF @restricted_mode IS NOT NULL RAISERROR(34011, 16, 1, 'root_condition', @restricted_mode)")
	}

	if o.Facet == "" && len(o.Targets) == 0 {
		return stmts, nil
	}
	var targets []string
	var err error
	if o.Facet != "" {
		targets, err = policyAddTargetsStmts(objectSet, o.Facet, o.Targets)
	} else {
		targets, err = policyUpdateTargetsStmts(name, o.Targets)
	}
	if err != nil {
		return nil, err
	}
	stmts = append(stmts, targets...)
	if enabled != "" {
		var a procArgs
		a.str("@name", name)
		a.raw("@schedule_uid", schedule)
		a.raw("@is_enabled", enabled)
		stmts = append(stmts, a.exec("sp_syspolicy_update_policy"))
	}
	return stmts, nil
}

// Alter applies every field set on o, all or nothing, then reads the policy
// again into p. An empty o issues nothing. An enabled policy cannot be set to
// on demand without disabling it in the same change.
func (p *Policy) Alter(ctx context.Context, o PolicyChanges) error {
	if o.empty() {
		return nil
	}
	pm := p.server.Policies()
	if o.Condition != nil && *o.Condition == "" {
		return invalidf("gosmo: alter policy %q: a policy needs a check condition", p.Name)
	}
	objectSet := ""
	if o.Facet != "" {
		if o.Condition == nil {
			return invalidf("gosmo: alter policy %q: a new facet needs a condition", p.Name)
		}
		if _, err := policyAlterStmts(p.Name, o, ""); err != nil {
			return fmt.Errorf("gosmo: alter policy %q: %w", p.Name, err)
		}
		var err error
		if objectSet, err = pm.freeObjectSetName(ctx, p.Name); err != nil {
			return err
		}
	}
	stmts, err := policyAlterStmts(p.Name, o, objectSet)
	if err == nil {
		err = pm.server.execAtomic(ctx, stmts)
	}
	if err != nil {
		return fmt.Errorf("gosmo: alter policy %q: %w", p.Name, err)
	}
	fresh, err := createdByName(ctx, p, pm.PolicyByName, p.Name)
	if err != nil {
		return err
	}
	*p = *fresh
	return nil
}

// SetEnabled enables or disables the policy. The server refuses to enable one
// that is evaluated on demand. Disabling clears its health state.
func (p *Policy) SetEnabled(ctx context.Context, on bool) error {
	return p.Alter(ctx, PolicyChanges{IsEnabled: &on})
}

// Rename renames the policy. Its object set keeps the name it has.
func (p *Policy) Rename(ctx context.Context, newName string) error {
	if newName == "" {
		return invalidf("gosmo: rename policy %q: new name is empty", p.Name)
	}
	if err := policyNameFits(newName); err != nil {
		return fmt.Errorf("gosmo: rename policy %q: %w", p.Name, err)
	}
	if err := p.server.execAtomic(ctx, []string{policyRename("sp_syspolicy_rename_policy", p.Name, newName)}); err != nil {
		return fmt.Errorf("gosmo: rename policy %q: %w", p.Name, err)
	}
	setIfApplied(ctx, &p.Name, newName)
	return nil
}

// Drop deletes the policy with its object set, evaluation history and health
// state. Its conditions, category and schedule stay.
func (p *Policy) Drop(ctx context.Context) error {
	if err := p.server.execAtomic(ctx, policyDropStmts(p.Name)); err != nil {
		return fmt.Errorf("gosmo: drop policy %q: %w", p.Name, err)
	}
	return nil
}

func policyDropStmts(name string) []string {
	return []string{
		policyStored("@object_set_id", "int", "object_set_id", name),
		policyDelete("sp_syspolicy_delete_policy", name),
		"IF @object_set_id IS NOT NULL EXEC msdb.dbo.sp_syspolicy_delete_object_set @object_set_id = @object_set_id",
	}
}

// ============================================================
// Categories
// ============================================================

// CategoryRef returns a handle for a policy category by name, without reading
// msdb. Every field but Name is zero; CategoryByName is what populates them.
// Every write addresses the category by name, so the handle is enough for them.
func (pm Policies) CategoryRef(name string) *PolicyCategory {
	return &PolicyCategory{server: pm.server, Name: name}
}

// CreatePolicyCategoryRequest describes a new policy category.
type CreatePolicyCategoryRequest struct {
	Name string
	// MandateDatabaseSubscriptions applies the category's policies to every
	// database. SSMS ticks it for a new category; here it is off unless set.
	MandateDatabaseSubscriptions bool
}

// CreateCategory creates a policy category and returns it read back, or, under
// Scripting(ctx), the CategoryRef handle.
func (pm Policies) CreateCategory(ctx context.Context, req CreatePolicyCategoryRequest) (*PolicyCategory, error) {
	if req.Name == "" {
		return nil, invalidf("gosmo: create policy category: category has no name")
	}
	if err := policyNameFits(req.Name); err != nil {
		return nil, fmt.Errorf("gosmo: create policy category: %w", err)
	}
	var a procArgs
	a.str("@name", req.Name)
	a.bit("@mandate_database_subscriptions", req.MandateDatabaseSubscriptions)
	a.int("@policy_category_id", 0) // an OUTPUT with no default
	if _, err := pm.server.exec(ctx, a.exec("sp_syspolicy_add_policy_category")); err != nil {
		return nil, fmt.Errorf("gosmo: create policy category %q: %w", req.Name, err)
	}
	return createdByName(ctx, pm.CategoryRef(req.Name), pm.CategoryByName, req.Name)
}

// SetMandateDatabaseSubscriptions sets whether the category's policies apply to
// every database or only to those that subscribe.
func (c *PolicyCategory) SetMandateDatabaseSubscriptions(ctx context.Context, on bool) error {
	var a procArgs
	a.str("@name", c.Name)
	a.bit("@mandate_database_subscriptions", on)
	if _, err := c.server.exec(ctx, a.exec("sp_syspolicy_update_policy_category")); err != nil {
		return fmt.Errorf("gosmo: alter policy category %q: %w", c.Name, err)
	}
	setIfApplied(ctx, &c.MandateDatabaseSubscriptions, on)
	return nil
}

// Rename renames the category. Policies and subscriptions refer to it by id and
// follow.
func (c *PolicyCategory) Rename(ctx context.Context, newName string) error {
	if newName == "" {
		return invalidf("gosmo: rename policy category %q: new name is empty", c.Name)
	}
	if err := policyNameFits(newName); err != nil {
		return fmt.Errorf("gosmo: rename policy category %q: %w", c.Name, err)
	}
	if _, err := c.server.exec(ctx, policyRename("sp_syspolicy_rename_policy_category", c.Name, newName)); err != nil {
		return fmt.Errorf("gosmo: rename policy category %q: %w", c.Name, err)
	}
	setIfApplied(ctx, &c.Name, newName)
	return nil
}

// Drop deletes the category. The server refuses while a policy is in it or a
// database subscribes to it.
func (c *PolicyCategory) Drop(ctx context.Context) error {
	if _, err := c.server.exec(ctx, policyDelete("sp_syspolicy_delete_policy_category", c.Name)); err != nil {
		return fmt.Errorf("gosmo: drop policy category %q: %w", c.Name, err)
	}
	return nil
}

// ============================================================
// Configuration
// ============================================================

// PolicyConfigurationChanges is a change to Policy-Based Management's settings.
// A nil field is left as stored.
type PolicyConfigurationChanges struct {
	// Enabled is the master switch. Express refuses to turn it on.
	Enabled *bool
	// HistoryRetentionDays is how long history is kept; 0 keeps it forever.
	HistoryRetentionDays *int
	LogOnSuccess         *bool
}

// SetConfiguration applies every setting set on o, all or nothing. An empty
// o issues nothing.
func (pm Policies) SetConfiguration(ctx context.Context, o PolicyConfigurationChanges) error {
	if o.HistoryRetentionDays != nil && *o.HistoryRetentionDays < 0 {
		return invalidf("gosmo: alter policy configuration: history retention cannot be negative")
	}
	var stmts []string
	set := func(name string, value int) {
		var a procArgs
		a.str("@name", name)
		a.int("@value", value)
		stmts = append(stmts, a.exec("sp_syspolicy_configure"))
	}
	if o.Enabled != nil {
		set("Enabled", boolToInt(*o.Enabled))
	}
	if o.HistoryRetentionDays != nil {
		set("HistoryRetentionInDays", *o.HistoryRetentionDays)
	}
	if o.LogOnSuccess != nil {
		set("LogOnSuccess", boolToInt(*o.LogOnSuccess))
	}
	if len(stmts) == 0 {
		return nil
	}
	if err := pm.server.execAtomic(ctx, stmts); err != nil {
		return fmt.Errorf("gosmo: alter policy configuration: %w", err)
	}
	return nil
}
