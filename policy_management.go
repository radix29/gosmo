package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// policy_management.go covers Policy-Based Management — SSMS's Management >
// Policy Management. All of its state lives in msdb, behind the
// msdb.dbo.syspolicy_* views; there is no DDL.
//
// # Permissions
//
// The views are granted to public, so any login that can enter msdb reads all
// of them, history included. Policies.Facets is the exception: it reads a
// table, syspolicy_management_facets, that nobody is granted — not even
// PolicyAdministratorRole — so it needs msdb db_datareader or more and fails
// Msg 229 otherwise (probed on 13, 14 and 17, 2026-12-22). Every other read
// here names only the views: a policy's Agent schedule and job are therefore
// given by id, since msdb.dbo.sysschedules and sysjobs are closed to public.
//
// Errors pass through unchanged, so a caller tells "not visible" from a
// failure by AsSQLError's Number.
//
// # What the server does not know
//
// The server stores a facet's name and evaluation modes and nothing else: its
// properties, their types and its display name live in Microsoft's .NET
// libraries, which policy_facet_catalog.go copies. A condition's expression is
// stored as XML and evaluated by a client (policy_evaluate.go), or by the
// server's CLR host for a policy that is not on demand.
//
// # Versions
//
// The views have the same columns from 13 through 17; nothing here is gated.

// Policies is the server's Policy-Based Management: its policies, conditions,
// facets, categories and their subscriptions, object sets, configuration,
// evaluation history and health state. It is a value handle over the server and
// issues no query of its own, so s.Policies() is free and never fails.
type Policies struct{ server *Server }

// Policies returns the handle to the server's Policy-Based Management.
func (s *Server) Policies() Policies { return Policies{server: s} }

// Server returns the server the handle came from.
func (pm Policies) Server() *Server { return pm.server }

// PolicyEvaluationMode is when a policy is evaluated. A policy has one mode; a
// facet has the set it supports, as a bit mask (PolicyFacet.Modes).
type PolicyEvaluationMode int

const (
	// PolicyOnDemand is evaluated only when a user asks. It is the zero
	// value, not a bit, and every facet supports it.
	PolicyOnDemand PolicyEvaluationMode = 0
	// PolicyOnChangePrevent rolls back a change that violates the policy.
	PolicyOnChangePrevent PolicyEvaluationMode = 1
	// PolicyOnChangeLogOnly records a change that violates the policy.
	PolicyOnChangeLogOnly PolicyEvaluationMode = 2
	// PolicyOnSchedule is evaluated by a SQL Server Agent job.
	PolicyOnSchedule PolicyEvaluationMode = 4
)

// String is SSMS's name for the mode.
func (m PolicyEvaluationMode) String() string {
	switch m {
	case PolicyOnDemand:
		return "On demand"
	case PolicyOnChangePrevent:
		return "On change: prevent"
	case PolicyOnChangeLogOnly:
		return "On change: log only"
	case PolicyOnSchedule:
		return "On schedule"
	}
	return fmt.Sprintf("PolicyEvaluationMode(%d)", int(m))
}

// ============================================================
// Policies
// ============================================================

// Policy is a policy — msdb.dbo.syspolicy_policies, with the names its ids
// stand for. Dates are server-local wall clock, carried as UTC like every
// zoneless server time in gosmo.
type Policy struct {
	server *Server

	ID        int
	Name      string
	IsEnabled bool
	// IsSystem marks a policy SQL Server installed.
	IsSystem       bool
	EvaluationMode PolicyEvaluationMode

	// ConditionID and ConditionName are the check condition; Facet is that
	// condition's facet.
	ConditionID   int
	ConditionName string
	Facet         string
	// RootConditionID and RootConditionName are the server restriction, 0 and
	// empty when the policy has none.
	RootConditionID   int
	RootConditionName string

	// CategoryID and Category are 0 and empty for the default category, which
	// has no row of its own.
	CategoryID int
	Category   string

	// ObjectSetID and ObjectSetName are the policy's targets, 0 and empty when
	// it has none. ObjectSetByName reads them.
	ObjectSetID   int
	ObjectSetName string

	// ScheduleUID is the Agent schedule's schedule_uid and JobID the job that
	// evaluates the policy, each empty when there is none.
	ScheduleUID string
	JobID       string

	Description string
	HelpText    string
	HelpLink    string

	CreatedBy  string
	CreateDate time.Time
	// ModifiedBy and ModifyDate are empty and zero until the policy is changed.
	ModifiedBy string
	ModifyDate time.Time
}

// Server returns the server the policy belongs to.
func (p *Policy) Server() *Server { return p.server }

// policyQuery turns the all-zero schedule_uid the procedures store for "no
// schedule" into an empty string.
const policyQuery = `
SELECT p.policy_id, p.name, p.is_enabled, p.is_system, p.execution_mode,
       p.condition_id, ISNULL(c.name, N''), ISNULL(c.facet, N''),
       ISNULL(p.root_condition_id, 0), ISNULL(rc.name, N''),
       ISNULL(p.policy_category_id, 0), ISNULL(pc.name, N''),
       ISNULL(p.object_set_id, 0), ISNULL(os.object_set_name, N''),
       ISNULL(CONVERT(nvarchar(36), NULLIF(p.schedule_uid, '00000000-0000-0000-0000-000000000000')), N''),
       ISNULL(CONVERT(nvarchar(36), p.job_id), N''),
       p.description, p.help_text, p.help_link,
       p.created_by, p.date_created, ISNULL(p.modified_by, N''), p.date_modified
FROM   msdb.dbo.syspolicy_policies p
LEFT   JOIN msdb.dbo.syspolicy_conditions c ON c.condition_id = p.condition_id
LEFT   JOIN msdb.dbo.syspolicy_conditions rc ON rc.condition_id = p.root_condition_id
LEFT   JOIN msdb.dbo.syspolicy_policy_categories pc ON pc.policy_category_id = p.policy_category_id
LEFT   JOIN msdb.dbo.syspolicy_object_sets os ON os.object_set_id = p.object_set_id`

func scanPolicy(s *Server, scan func(...any) error) (*Policy, error) {
	p := &Policy{server: s}
	var modified sql.NullTime
	if err := scan(&p.ID, &p.Name, &p.IsEnabled, &p.IsSystem, &p.EvaluationMode,
		&p.ConditionID, &p.ConditionName, &p.Facet,
		&p.RootConditionID, &p.RootConditionName,
		&p.CategoryID, &p.Category,
		&p.ObjectSetID, &p.ObjectSetName,
		&p.ScheduleUID, &p.JobID,
		&p.Description, &p.HelpText, &p.HelpLink,
		&p.CreatedBy, &p.CreateDate, &p.ModifiedBy, &modified); err != nil {
		return nil, err
	}
	p.ModifyDate = modified.Time
	return p, nil
}

// Policies returns every policy, system policies included, by name.
func (pm Policies) Policies(ctx context.Context) ([]*Policy, error) {
	s := pm.server
	rows, err := s.query(ctx, policyQuery+" ORDER BY p.name")
	return scanRows(rows, err, "list policies", func(scan func(...any) error) (*Policy, error) {
		return scanPolicy(s, scan)
	})
}

// PolicyByName returns one policy; a missing one is an error wrapping
// ErrNotFound.
func (pm Policies) PolicyByName(ctx context.Context, name string) (*Policy, error) {
	return readByName(ctx, pm.server, scanPolicy, policyQuery+" WHERE p.name = @p1", []any{name},
		notFoundf("gosmo: policy %q not found", name),
		fmt.Sprintf("read policy %q", name))
}

// ============================================================
// Conditions
// ============================================================

// PolicyCondition is a condition — msdb.dbo.syspolicy_conditions. Dates are
// server-local wall clock, as Policy's.
type PolicyCondition struct {
	server *Server

	ID   int
	Name string
	// Facet is the facet's internal name (IDatabaseOptions), not the display
	// name SSMS shows.
	Facet string
	// Expression is the condition's expression tree as stored: XML.
	// ParseExpression parses it.
	Expression  string
	Description string
	// IsSystem marks a condition SQL Server installed.
	IsSystem bool

	// NameConditionType is the stored is_name_condition: non-zero when the
	// condition only compares the target's name, which is then ObjectName.
	NameConditionType int
	ObjectName        string

	CreatedBy  string
	CreateDate time.Time
	// ModifiedBy and ModifyDate are empty and zero until the condition is
	// changed.
	ModifiedBy string
	ModifyDate time.Time
}

// Server returns the server the condition belongs to.
func (c *PolicyCondition) Server() *Server { return c.server }

const policyConditionQuery = `
SELECT c.condition_id, c.name, ISNULL(c.facet, N''), ISNULL(c.expression, N''),
       c.description, c.is_system,
       ISNULL(c.is_name_condition, 0), ISNULL(c.obj_name, N''),
       c.created_by, c.date_created, ISNULL(c.modified_by, N''), c.date_modified
FROM   msdb.dbo.syspolicy_conditions c`

func scanPolicyCondition(s *Server, scan func(...any) error) (*PolicyCondition, error) {
	c := &PolicyCondition{server: s}
	var created, modified sql.NullTime
	if err := scan(&c.ID, &c.Name, &c.Facet, &c.Expression,
		&c.Description, &c.IsSystem,
		&c.NameConditionType, &c.ObjectName,
		&c.CreatedBy, &created, &c.ModifiedBy, &modified); err != nil {
		return nil, err
	}
	c.CreateDate, c.ModifyDate = created.Time, modified.Time
	return c, nil
}

// Conditions returns every condition, system conditions included, by name.
func (pm Policies) Conditions(ctx context.Context) ([]*PolicyCondition, error) {
	s := pm.server
	rows, err := s.query(ctx, policyConditionQuery+" ORDER BY c.name")
	return scanRows(rows, err, "list policy conditions", func(scan func(...any) error) (*PolicyCondition, error) {
		return scanPolicyCondition(s, scan)
	})
}

// ConditionByName returns one condition; a missing one is an error wrapping
// ErrNotFound.
func (pm Policies) ConditionByName(ctx context.Context, name string) (*PolicyCondition, error) {
	return readByName(ctx, pm.server, scanPolicyCondition, policyConditionQuery+" WHERE c.name = @p1", []any{name},
		notFoundf("gosmo: policy condition %q not found", name),
		fmt.Sprintf("read policy condition %q", name))
}

// DependentPolicies returns the policies that use the condition, by name: as
// the check condition, as the server restriction, or on a level of a target
// set. The server refuses to delete a condition while any of the three holds.
func (c *PolicyCondition) DependentPolicies(ctx context.Context) ([]*Policy, error) {
	s := c.server
	what := fmt.Sprintf("list policies using condition %q", c.Name)
	if err := requireID(what, c.ID != 0); err != nil {
		return nil, err
	}
	rows, err := s.query(ctx, policyQuery+`
WHERE  p.condition_id = @p1 OR p.root_condition_id = @p1
   OR  EXISTS (SELECT 1
               FROM   msdb.dbo.syspolicy_target_sets ts
               JOIN   msdb.dbo.syspolicy_target_set_levels l ON l.target_set_id = ts.target_set_id
               WHERE  ts.object_set_id = p.object_set_id AND l.condition_id = @p1)
ORDER  BY p.name`, c.ID)
	return scanRows(rows, err, what, func(scan func(...any) error) (*Policy, error) {
		return scanPolicy(s, scan)
	})
}

// ============================================================
// Facets
// ============================================================

// PolicyFacet is a facet as the server knows it —
// msdb.dbo.syspolicy_management_facets. PolicyFacetInfoByName describes it.
type PolicyFacet struct {
	ID int
	// Name is the internal name (IDatabaseOptions), the one conditions and
	// object sets carry.
	Name string
	// Modes is a mask of the evaluation modes the facet supports besides on
	// demand. Supports tests it.
	Modes PolicyEvaluationMode
}

// Supports reports whether a policy on the facet may use mode. On demand is
// always allowed.
func (f *PolicyFacet) Supports(mode PolicyEvaluationMode) bool {
	return f.Modes&mode == mode
}

// Facets returns every facet, by internal name. Unlike the other reads it is
// refused (Msg 229) to a login without SELECT on the msdb table; see
// "Permissions" above.
func (pm Policies) Facets(ctx context.Context) ([]*PolicyFacet, error) {
	rows, err := pm.server.query(ctx, `
SELECT management_facet_id, name, execution_mode
FROM   msdb.dbo.syspolicy_management_facets
ORDER  BY name`)
	return scanRows(rows, err, "list policy facets", func(scan func(...any) error) (*PolicyFacet, error) {
		f := &PolicyFacet{}
		err := scan(&f.ID, &f.Name, &f.Modes)
		return f, err
	})
}

// ============================================================
// Categories
// ============================================================

// PolicyCategory is a policy category —
// msdb.dbo.syspolicy_policy_categories.
type PolicyCategory struct {
	server *Server

	ID   int
	Name string
	// MandateDatabaseSubscriptions applies the category's policies to every
	// database; otherwise only to databases that subscribe.
	MandateDatabaseSubscriptions bool
}

// Server returns the server the category belongs to.
func (c *PolicyCategory) Server() *Server { return c.server }

const policyCategoryQuery = `
SELECT policy_category_id, name, mandate_database_subscriptions
FROM   msdb.dbo.syspolicy_policy_categories`

func scanPolicyCategory(s *Server, scan func(...any) error) (*PolicyCategory, error) {
	c := &PolicyCategory{server: s}
	err := scan(&c.ID, &c.Name, &c.MandateDatabaseSubscriptions)
	return c, err
}

// Categories returns the policy categories, by name. The default category,
// which SSMS lists as <Default>, has no row and is not among them.
func (pm Policies) Categories(ctx context.Context) ([]*PolicyCategory, error) {
	s := pm.server
	rows, err := s.query(ctx, policyCategoryQuery+" ORDER BY name")
	return scanRows(rows, err, "list policy categories", func(scan func(...any) error) (*PolicyCategory, error) {
		return scanPolicyCategory(s, scan)
	})
}

// CategoryByName returns one policy category; a missing one is an error
// wrapping ErrNotFound.
func (pm Policies) CategoryByName(ctx context.Context, name string) (*PolicyCategory, error) {
	return readByName(ctx, pm.server, scanPolicyCategory, policyCategoryQuery+" WHERE name = @p1", []any{name},
		notFoundf("gosmo: policy category %q not found", name),
		fmt.Sprintf("read policy category %q", name))
}

// PolicyCategorySubscription is a database's subscription to a category that
// does not mandate them — msdb.dbo.syspolicy_policy_category_subscriptions.
type PolicyCategorySubscription struct {
	ID int
	// TargetType is the kind of object subscribed; the server accepts only
	// "DATABASE".
	TargetType string
	// Target is the database's name as given when it subscribed. The server
	// does not follow a rename or a drop.
	Target     string
	CategoryID int
	Category   string
}

// CategorySubscriptions returns every database's category subscriptions, by
// database and category.
func (pm Policies) CategorySubscriptions(ctx context.Context) ([]*PolicyCategorySubscription, error) {
	rows, err := pm.server.query(ctx, `
SELECT s.policy_category_subscription_id, s.target_type, s.target_object,
       s.policy_category_id, ISNULL(pc.name, N'')
FROM   msdb.dbo.syspolicy_policy_category_subscriptions s
LEFT   JOIN msdb.dbo.syspolicy_policy_categories pc ON pc.policy_category_id = s.policy_category_id
ORDER  BY s.target_object, pc.name, s.policy_category_subscription_id`)
	return scanRows(rows, err, "list policy category subscriptions", func(scan func(...any) error) (*PolicyCategorySubscription, error) {
		c := &PolicyCategorySubscription{}
		err := scan(&c.ID, &c.TargetType, &c.Target, &c.CategoryID, &c.Category)
		return c, err
	})
}

// ============================================================
// Object sets
// ============================================================

// PolicyObjectSet is what a policy applies to — msdb.dbo.syspolicy_object_sets
// with its target sets.
type PolicyObjectSet struct {
	server *Server

	ID       int
	Name     string
	Facet    string
	IsSystem bool

	// TargetSets has one entry per kind of object the facet covers, by type
	// skeleton.
	TargetSets []*PolicyTargetSet
}

// Server returns the server the object set belongs to.
func (o *PolicyObjectSet) Server() *Server { return o.server }

// PolicyTargetSet is one kind of object in an object set —
// msdb.dbo.syspolicy_target_sets.
type PolicyTargetSet struct {
	ID int
	// TypeSkeleton is the path to the object kind, "Server/Database/Table".
	TypeSkeleton string
	// Type is the object kind, "TABLE".
	Type      string
	IsEnabled bool

	// Levels are the steps of TypeSkeleton below Server, outermost first:
	// Database, then Table. Empty for a target that is the server itself.
	Levels []*PolicyTargetSetLevel
}

// PolicyTargetSetLevel is one level of a target set —
// msdb.dbo.syspolicy_target_set_levels.
type PolicyTargetSetLevel struct {
	ID           int
	TypeSkeleton string
	Name         string
	// ConditionID and ConditionName restrict the level, 0 and empty when it
	// means every object.
	ConditionID   int
	ConditionName string
}

const policyObjectSetQuery = `
SELECT os.object_set_id, os.object_set_name, os.facet_name, os.is_system
FROM   msdb.dbo.syspolicy_object_sets os`

// policyTargetSetQuery has one row per level, or one with a NULL level for a
// target set that has none (Server).
const policyTargetSetQuery = `
SELECT ts.object_set_id, ts.target_set_id, ts.type_skeleton, ts.type, ts.enabled,
       l.target_set_level_id, ISNULL(l.type_skeleton, N''), ISNULL(l.level_name, N''),
       ISNULL(l.condition_id, 0), ISNULL(c.name, N'')
FROM   msdb.dbo.syspolicy_target_sets ts
LEFT   JOIN msdb.dbo.syspolicy_target_set_levels l ON l.target_set_id = ts.target_set_id
LEFT   JOIN msdb.dbo.syspolicy_conditions c ON c.condition_id = l.condition_id`

// ObjectSets returns every object set with its target sets, by name. Two
// round trips: the sets, then every level grouped in Go.
func (pm Policies) ObjectSets(ctx context.Context) ([]*PolicyObjectSet, error) {
	return pm.objectSets(ctx, "list policy object sets", "", nil)
}

// ObjectSetByName returns one object set with its target sets; a missing one
// is an error wrapping ErrNotFound.
func (pm Policies) ObjectSetByName(ctx context.Context, name string) (*PolicyObjectSet, error) {
	sets, err := pm.objectSets(ctx, fmt.Sprintf("read policy object set %q", name),
		" WHERE os.object_set_name = @p1", []any{name})
	if err != nil {
		return nil, err
	}
	if len(sets) == 0 {
		return nil, notFoundf("gosmo: policy object set %q not found", name)
	}
	return sets[0], nil
}

// objectSets reads the object sets matching where, then their target sets —
// every one's, or with a where, the one set's. Both reads wrap with what.
func (pm Policies) objectSets(ctx context.Context, what, where string, args []any) ([]*PolicyObjectSet, error) {
	s := pm.server
	rows, err := s.query(ctx, policyObjectSetQuery+where+" ORDER BY os.object_set_name", args...)
	sets, err := scanRows(rows, err, what, func(scan func(...any) error) (*PolicyObjectSet, error) {
		o := &PolicyObjectSet{server: s}
		err := scan(&o.ID, &o.Name, &o.Facet, &o.IsSystem)
		return o, err
	})
	if err != nil || len(sets) == 0 {
		return sets, err
	}

	byID := make(map[int]*PolicyObjectSet, len(sets))
	for _, o := range sets {
		byID[o.ID] = o
	}
	tsWhere := ""
	if where != "" {
		tsWhere = " WHERE ts.object_set_id = @p1"
		args = []any{sets[0].ID}
	}
	type levelRow struct {
		objectSetID int
		target      *PolicyTargetSet
		level       *PolicyTargetSetLevel // nil when the target set has none
	}
	// A level's skeleton is a prefix of the next one's, so length orders them.
	rows, err = s.query(ctx, policyTargetSetQuery+tsWhere+
		" ORDER BY ts.object_set_id, ts.type_skeleton, ts.target_set_id, LEN(l.type_skeleton)", args...)
	levels, err := scanRows(rows, err, what, func(scan func(...any) error) (levelRow, error) {
		r := levelRow{target: &PolicyTargetSet{}}
		var levelID sql.NullInt64
		var l PolicyTargetSetLevel
		if err := scan(&r.objectSetID, &r.target.ID, &r.target.TypeSkeleton, &r.target.Type, &r.target.IsEnabled,
			&levelID, &l.TypeSkeleton, &l.Name, &l.ConditionID, &l.ConditionName); err != nil {
			return r, err
		}
		if levelID.Valid {
			l.ID = int(levelID.Int64)
			r.level = &l
		}
		return r, nil
	})
	if err != nil {
		return nil, err
	}
	var target *PolicyTargetSet // the one the previous row belonged to
	for _, r := range levels {
		if target == nil || target.ID != r.target.ID {
			target = r.target
			if o := byID[r.objectSetID]; o != nil {
				o.TargetSets = append(o.TargetSets, target)
			}
		}
		if r.level != nil {
			target.Levels = append(target.Levels, r.level)
		}
	}
	return sets, nil
}

// ============================================================
// Configuration
// ============================================================

// PolicyConfiguration is Policy-Based Management's settings —
// msdb.dbo.syspolicy_configuration, one row per setting. A missing setting
// reads as its zero value.
type PolicyConfiguration struct {
	// Enabled is the master switch. The server reports it off on Express,
	// whatever is stored.
	Enabled bool
	// HistoryRetentionDays is how long evaluation history is kept; 0 keeps it
	// forever.
	HistoryRetentionDays int
	// LogOnSuccess also records evaluations that pass.
	LogOnSuccess bool
	// PurgeHistoryJobID is the Agent job that deletes old history, empty when
	// there is none.
	PurgeHistoryJobID string
}

// Configuration reads Policy-Based Management's settings.
func (pm Policies) Configuration(ctx context.Context) (*PolicyConfiguration, error) {
	c := &PolicyConfiguration{}
	// current_value is a sql_variant: int for the first three, binary(16) for
	// the job id. One subquery each, so no cast meets another setting's type.
	err := pm.server.queryRowScan(ctx, `
SELECT CAST(ISNULL((SELECT CAST(current_value AS int) FROM msdb.dbo.syspolicy_configuration WHERE name = N'Enabled'), 0) AS bit),
       ISNULL((SELECT CAST(current_value AS int) FROM msdb.dbo.syspolicy_configuration WHERE name = N'HistoryRetentionInDays'), 0),
       CAST(ISNULL((SELECT CAST(current_value AS int) FROM msdb.dbo.syspolicy_configuration WHERE name = N'LogOnSuccess'), 0) AS bit),
       ISNULL(CONVERT(nvarchar(36), (SELECT CAST(CAST(current_value AS binary(16)) AS uniqueidentifier)
              FROM msdb.dbo.syspolicy_configuration WHERE name = N'PurgeHistoryJobGuid')), N'')`,
		nil, &c.Enabled, &c.HistoryRetentionDays, &c.LogOnSuccess, &c.PurgeHistoryJobID)
	if err != nil {
		return nil, fmt.Errorf("gosmo: read policy configuration: %w", err)
	}
	return c, nil
}

// ============================================================
// History
// ============================================================

// PolicyExecution is one evaluation of a policy —
// msdb.dbo.syspolicy_policy_execution_history. Dates are server-local wall
// clock, as Policy's.
type PolicyExecution struct {
	ID         int64
	PolicyID   int
	PolicyName string
	StartDate  time.Time
	// EndDate is zero while the evaluation runs, and stays zero if it never
	// finished; Succeeded is false until it has.
	EndDate   time.Time
	Succeeded bool
	// ExceptionMessage and Exception are the error that stopped the
	// evaluation: its text, and the full .NET exception.
	ExceptionMessage string
	Exception        string
}

// PolicyExecutionDetail is one target's result within an evaluation —
// msdb.dbo.syspolicy_policy_execution_history_details.
type PolicyExecutionDetail struct {
	ID          int64
	ExecutionID int64
	PolicyID    int
	PolicyName  string
	// Target is the target's URN or path, as the evaluation recorded it.
	Target        string
	ExecutionDate time.Time
	Succeeded     bool
	// ResultDetail is the evaluated expression with each clause's actual
	// value: XML, which ParseResult reads.
	ResultDetail     string
	ExceptionMessage string
	Exception        string
}

// policyHistoryRowLimit bounds a history read whose filter sets no Max.
const policyHistoryRowLimit = 1000

// PolicyHistoryFilter narrows Policies.History and Policies.HistoryDetails.
// The zero value reads the newest 1000 rows of every policy.
type PolicyHistoryFilter struct {
	// PolicyID keeps one policy's evaluations; 0 keeps all.
	PolicyID int
	// ExecutionID keeps one evaluation; 0 keeps all.
	ExecutionID int64
	// FailedOnly keeps rows whose own result is a failure. For History that
	// includes an evaluation still running.
	FailedOnly bool
	// Since and Before keep rows dated at or after, and strictly before, a
	// wall-clock time (compared as server-local, against StartDate or
	// ExecutionDate); zero keeps all.
	Since  time.Time
	Before time.Time
	// Max caps the rows read, newest first; 0 or less means 1000.
	Max int
}

// where is the filter's WHERE clause and arguments, for a query whose
// evaluation is aliased h and whose own result and date columns are given.
func (f PolicyHistoryFilter) where(result, date string) (string, []any) {
	var conds []string
	var args []any
	bind := func(format string, v any) {
		args = append(args, v)
		conds = append(conds, fmt.Sprintf(format, len(args)))
	}
	if f.PolicyID != 0 {
		bind("h.policy_id = @p%d", f.PolicyID)
	}
	if f.ExecutionID != 0 {
		bind("h.history_id = @p%d", f.ExecutionID)
	}
	if f.FailedOnly {
		conds = append(conds, result+" = 0")
	}
	// CAST to datetime for the reason Mail.Items' Before gives.
	if !f.Since.IsZero() {
		bind(date+" >= CAST(@p%d AS datetime)", f.Since)
	}
	if !f.Before.IsZero() {
		bind(date+" < CAST(@p%d AS datetime)", f.Before)
	}
	return whereClause(conds), args
}

func (f PolicyHistoryFilter) limit() int {
	if f.Max <= 0 {
		return policyHistoryRowLimit
	}
	return f.Max
}

// History reads policy evaluations, newest first. Unless
// PolicyConfiguration.LogOnSuccess is on, the server records only failures.
func (pm Policies) History(ctx context.Context, f PolicyHistoryFilter) ([]*PolicyExecution, error) {
	where, args := f.where("h.result", "h.start_date")
	rows, err := pm.server.query(ctx, fmt.Sprintf(`
SELECT TOP (%d) h.history_id, h.policy_id, ISNULL(p.name, N''), h.start_date, h.end_date, h.result,
       ISNULL(h.exception_message, N''), ISNULL(h.exception, N'')
FROM   msdb.dbo.syspolicy_policy_execution_history h
LEFT   JOIN msdb.dbo.syspolicy_policies p ON p.policy_id = h.policy_id`, f.limit())+
		where+" ORDER BY h.history_id DESC", args...)
	return scanRows(rows, err, "read policy history", func(scan func(...any) error) (*PolicyExecution, error) {
		e := &PolicyExecution{}
		var end sql.NullTime
		if err := scan(&e.ID, &e.PolicyID, &e.PolicyName, &e.StartDate, &end, &e.Succeeded,
			&e.ExceptionMessage, &e.Exception); err != nil {
			return nil, err
		}
		e.EndDate = end.Time
		return e, nil
	})
}

// HistoryDetails reads per-target evaluation results, newest first. An
// evaluation that recorded no target has none.
func (pm Policies) HistoryDetails(ctx context.Context, f PolicyHistoryFilter) ([]*PolicyExecutionDetail, error) {
	where, args := f.where("d.result", "d.execution_date")
	rows, err := pm.server.query(ctx, fmt.Sprintf(`
SELECT TOP (%d) d.detail_id, d.history_id, h.policy_id, ISNULL(p.name, N''),
       d.target_query_expression, d.execution_date, d.result, ISNULL(d.result_detail, N''),
       ISNULL(d.exception_message, N''), ISNULL(d.exception, N'')
FROM   msdb.dbo.syspolicy_policy_execution_history_details d
JOIN   msdb.dbo.syspolicy_policy_execution_history h ON h.history_id = d.history_id
LEFT   JOIN msdb.dbo.syspolicy_policies p ON p.policy_id = h.policy_id`, f.limit())+
		where+" ORDER BY d.detail_id DESC", args...)
	return scanRows(rows, err, "read policy history details", func(scan func(...any) error) (*PolicyExecutionDetail, error) {
		d := &PolicyExecutionDetail{}
		err := scan(&d.ID, &d.ExecutionID, &d.PolicyID, &d.PolicyName,
			&d.Target, &d.ExecutionDate, &d.Succeeded, &d.ResultDetail,
			&d.ExceptionMessage, &d.Exception)
		return d, err
	})
}

// ============================================================
// Health state
// ============================================================

// PolicyHealthState is a target currently in violation of an enabled policy —
// msdb.dbo.syspolicy_system_health_state, which SSMS's Object Explorer health
// icons come from. The date is server-local wall clock, as Policy's.
type PolicyHealthState struct {
	ID         int64
	PolicyID   int
	PolicyName string
	// Target is the target's URN or path, as the evaluation recorded it, and
	// TargetWithID the same with ids for names, which a rename leaves alone.
	Target       string
	TargetWithID string
	LastRunDate  time.Time
	// Succeeded is the stored result. The server records only failures, so it
	// is false on every row it wrote itself.
	Succeeded bool
}

// HealthState returns the targets whose latest evaluation failed, by policy
// and target. The server clears a policy's rows when the policy is disabled,
// changes condition or is evaluated in full again, so a target with no row is
// either compliant or not evaluated.
func (pm Policies) HealthState(ctx context.Context) ([]*PolicyHealthState, error) {
	rows, err := pm.server.query(ctx, `
SELECT hs.health_state_id, hs.policy_id, ISNULL(p.name, N''),
       hs.target_query_expression, hs.target_query_expression_with_id,
       hs.last_run_date, hs.result
FROM   msdb.dbo.syspolicy_system_health_state hs
LEFT   JOIN msdb.dbo.syspolicy_policies p ON p.policy_id = hs.policy_id
ORDER  BY p.name, hs.target_query_expression, hs.health_state_id`)
	return scanRows(rows, err, "read policy health state", func(scan func(...any) error) (*PolicyHealthState, error) {
		h := &PolicyHealthState{}
		err := scan(&h.ID, &h.PolicyID, &h.PolicyName, &h.Target, &h.TargetWithID, &h.LastRunDate, &h.Succeeded)
		return h, err
	})
}
