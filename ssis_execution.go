package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// ssis_execution.go covers running and validating: starting an execution or a
// validation, and reading what became of them.

// SSISLoggingLevel is how much a run records, in the catalog's codes.
type SSISLoggingLevel int

const (
	SSISLoggingNone           SSISLoggingLevel = 0
	SSISLoggingBasic          SSISLoggingLevel = 1
	SSISLoggingPerformance    SSISLoggingLevel = 2
	SSISLoggingVerbose        SSISLoggingLevel = 3
	SSISLoggingRuntimeLineage SSISLoggingLevel = 4
	SSISLoggingCustomized     SSISLoggingLevel = 100
)

func (l SSISLoggingLevel) String() string {
	switch l {
	case SSISLoggingNone:
		return "None"
	case SSISLoggingBasic:
		return "Basic"
	case SSISLoggingPerformance:
		return "Performance"
	case SSISLoggingVerbose:
		return "Verbose"
	case SSISLoggingRuntimeLineage:
		return "Runtime Lineage"
	case SSISLoggingCustomized:
		return "Customized"
	}
	return fmt.Sprintf("SSISLoggingLevel(%d)", int(l))
}

// SSISRunParameter overrides a parameter's value for one execution.
type SSISRunParameter struct {
	// Project reports a project parameter, rather than one of the package's.
	Project   bool
	Name      string
	DataType  string // one of SSISDataTypes
	Sensitive bool
	Value     string // as text; see CheckSSISValue
}

// SSISPropertyOverride sets one property of the package for one execution.
type SSISPropertyOverride struct {
	Path      string // \Package.Variables[User::x].Properties[Value]
	Value     string
	Sensitive bool
}

// SSISExecuteRequest describes an execution to start.
type SSISExecuteRequest struct {
	Package string // with its .dtsx

	// ReferenceID is the environment reference to take values from, 0 for
	// none. A parameter bound to a variable needs one, or a value here.
	ReferenceID int64

	Use32Bit bool

	// LoggingLevel overrides the catalog's own; nil keeps it.
	LoggingLevel *SSISLoggingLevel

	// DumpOnError writes a dump file when the run logs an error.
	DumpOnError bool

	Parameters []SSISRunParameter
	Overrides  []SSISPropertyOverride

	// Wait returns when the run has ended, rather than when it has started.
	// The run's own failure is still not an error: read its status.
	Wait bool
}

// Execute starts a package of the project and returns the execution's id,
// which is also its operation's. It is one batch: a value the server refuses
// starts nothing, and leaves an execution that is only Created.
func (p *SSISProject) Execute(ctx context.Context, req SSISExecuteRequest) (int64, error) {
	what := fmt.Sprintf("execute package %q of %s", req.Package, p.label())
	if req.Package == "" {
		return 0, invalidf("gosmo: execute a package of %s: the package's name is required", p.label())
	}
	var run, shown strings.Builder
	both := func(s string) { run.WriteString(s + "\n"); shown.WriteString(s + "\n") }
	both(ssisDeclareResult)
	both("BEGIN TRY")
	create := p.call().str("@package_name", req.Package).raw("@use32bitruntime", fmt.Sprint(boolToInt(req.Use32Bit)))
	if req.ReferenceID != 0 {
		create.raw("@reference_id", fmt.Sprint(req.ReferenceID))
	}
	both(create.raw("@execution_id", "@result OUTPUT").render("create_execution"))

	n := 0
	set := func(objectType int, name, runLit, shownLit string) {
		n++
		v := fmt.Sprintf("@v%d", n)
		call := new(ssisCall).raw("@execution_id", "@result").raw("@object_type", fmt.Sprint(objectType)).
			str("@parameter_name", name).raw("@parameter_value", v).render("set_execution_parameter_value")
		run.WriteString("DECLARE " + v + " sql_variant = " + runLit + ";\n" + call + "\n")
		shown.WriteString("DECLARE " + v + " sql_variant = " + shownLit + ";\n" + call + "\n")
	}
	// Object type 50 is the run's own settings.
	setting := func(name, sqlType string, v int) {
		lit := fmt.Sprintf("CAST(%d AS %s)", v, sqlType)
		set(50, name, lit, lit)
	}
	if req.LoggingLevel != nil {
		setting("LOGGING_LEVEL", "int", int(*req.LoggingLevel))
	}
	if req.DumpOnError {
		setting("DUMP_ON_ERROR", "bit", 1)
	}
	if req.Wait {
		setting("SYNCHRONIZED", "int", 1)
	}
	for _, v := range req.Parameters {
		lit, err := ssisLiteral(v.DataType, v.Value)
		if err != nil {
			return 0, fmt.Errorf("gosmo: %s: parameter %q: %w", what, v.Name, err)
		}
		shownLit := lit
		if v.Sensitive {
			shownLit = QuoteLiteral(SecretPlaceholder)
		}
		objectType := 30
		if v.Project {
			objectType = 20
		}
		set(objectType, v.Name, lit, shownLit)
	}
	for _, o := range req.Overrides {
		call := func(value string) string {
			return new(ssisCall).raw("@execution_id", "@result").str("@property_path", o.Path).str("@property_value", value).
				raw("@sensitive", fmt.Sprint(boolToInt(o.Sensitive))).render("set_execution_property_override_value") + "\n"
		}
		run.WriteString(call(o.Value))
		if o.Sensitive {
			shown.WriteString(call(SecretPlaceholder))
		} else {
			shown.WriteString(call(o.Value))
		}
	}
	both(new(ssisCall).raw("@execution_id", "@result").render("start_execution"))
	// A RAISERROR in a procedure does not end the batch: without the CATCH a
	// refused value would be followed by the start.
	both("END TRY\nBEGIN CATCH\nTHROW;")
	both("END CATCH;")
	return p.is().execID(ctx, what, strings.TrimSpace(run.String()), strings.TrimSpace(shown.String()))
}

// SSISValidationScope is which environment references a validation considers.
type SSISValidationScope string

const (
	// SSISValidateDefaults uses no environment: a parameter bound to a
	// variable is not checked.
	SSISValidateDefaults SSISValidationScope = "D"
	// SSISValidateAll checks every environment the project references.
	SSISValidateAll SSISValidationScope = "A"
	// SSISValidateReference checks the one in ReferenceID.
	SSISValidateReference SSISValidationScope = "S"
)

// SSISValidateRequest describes a validation to start.
type SSISValidateRequest struct {
	Package     string // with its .dtsx; empty validates the whole project
	Scope       SSISValidationScope
	ReferenceID int64 // with SSISValidateReference
	Use32Bit    bool
}

// Validate starts a validation of the project, or of one of its packages, and
// returns the validation's id, which is also its operation's. It runs on
// after the call returns.
func (p *SSISProject) Validate(ctx context.Context, req SSISValidateRequest) (int64, error) {
	what := "validate " + p.label()
	scope := req.Scope
	if scope == "" {
		scope = SSISValidateDefaults
	}
	if (scope == SSISValidateReference) != (req.ReferenceID != 0) {
		return 0, invalidf("gosmo: %s: a reference id goes with SSISValidateReference, and only with it", what)
	}
	c := p.call()
	proc := "validate_project"
	if req.Package != "" {
		proc = "validate_package"
		what = fmt.Sprintf("validate package %q of %s", req.Package, p.label())
		c.str("@package_name", req.Package)
	} else {
		c.raw("@validate_type", "'F'") // the full one; no other is implemented
	}
	c.raw("@use32bitruntime", fmt.Sprint(boolToInt(req.Use32Bit))).str("@environment_scope", string(scope))
	if req.ReferenceID != 0 {
		c.raw("@reference_id", fmt.Sprint(req.ReferenceID))
	}
	stmt := ssisDeclareResult + "\n" + c.raw("@validation_id", "@result OUTPUT").render(proc)
	return p.is().execID(ctx, what, stmt, stmt)
}

// ============================================================
// Reading runs
// ============================================================

// SSISExecution is one run of a package.
type SSISExecution struct {
	server *Server

	ExecutionID int64
	Folder      string
	Project     string
	Package     string
	Status      SSISStatus
	CreatedTime time.Time
	StartTime   time.Time // zero when not started
	EndTime     time.Time // zero when not finished

	// Environment is the one the run took values from, empty for none, and
	// EnvironmentFolder its folder, empty when it was the project's own.
	Environment       string
	EnvironmentFolder string

	Caller     string
	ExecutedAs string
	StoppedBy  string
	Use32Bit   bool
	VersionLSN int64
	ProcessID  int
	Machine    string
}

// Server returns the server the execution is on.
func (e *SSISExecution) Server() *Server { return e.server }

// Duration is how long the run took, or has taken by now when it is still
// running. Zero before it starts.
func (e *SSISExecution) Duration(now time.Time) time.Duration {
	switch {
	case e.StartTime.IsZero():
		return 0
	case e.EndTime.IsZero():
		return max(0, now.Sub(e.StartTime))
	}
	return e.EndTime.Sub(e.StartTime)
}

const ssisExecutionColumns = `o.execution_id, o.folder_name, o.project_name, o.package_name, o.status, o.created_time, o.start_time,
       o.end_time, ISNULL(o.environment_name, N''), ISNULL(o.environment_folder_name, N''), o.caller_name, o.executed_as_name,
       ISNULL(o.stopped_by_name, N''), o.use32bitruntime, o.project_lsn, ISNULL(o.process_id, 0), ISNULL(o.machine_name, N'')
FROM   catalog.executions o`

func scanSSISExecution(d *Database, scan func(...any) error) (*SSISExecution, error) {
	e := &SSISExecution{server: d.server}
	var start, end sql.NullTime
	err := scan(&e.ExecutionID, &e.Folder, &e.Project, &e.Package, &e.Status, &e.CreatedTime, &start, &end,
		&e.Environment, &e.EnvironmentFolder, &e.Caller, &e.ExecutedAs, &e.StoppedBy, &e.Use32Bit, &e.VersionLSN,
		&e.ProcessID, &e.Machine)
	e.StartTime, e.EndTime = start.Time, end.Time
	return e, err
}

// Executions lists runs of packages, newest first.
func (is IntegrationServices) Executions(ctx context.Context, f SSISOperationFilter) ([]*SSISExecution, error) {
	where, args := f.where("o.created_time", "o.package_name")
	return readAll(ctx, is.db(), scanSSISExecution, "\nSELECT "+f.top()+ssisExecutionColumns+where+"\nORDER  BY o.execution_id DESC",
		args, "list SSIS executions")
}

// ExecutionByID reads one run, or returns an error wrapping ErrNotFound.
func (is IntegrationServices) ExecutionByID(ctx context.Context, id int64) (*SSISExecution, error) {
	return readByName(ctx, is.db(), scanSSISExecution, "\nSELECT "+ssisExecutionColumns+"\nWHERE  o.execution_id = @p1", []any{id},
		notFoundf("gosmo: SSIS execution %d not found", id), fmt.Sprintf("read SSIS execution %d", id))
}

// SSISExecutionParameter is a value one run used.
type SSISExecutionParameter struct {
	// Kind is 20 for a project parameter, 30 for a package's and 50 for one
	// of the run's own settings, such as LOGGING_LEVEL.
	Kind      int
	Name      string
	DataType  string
	Sensitive bool
	Value     *string // nil when none, and always for a sensitive one
}

// Parameters lists the values the run used.
func (e *SSISExecution) Parameters(ctx context.Context) ([]SSISExecutionParameter, error) {
	rows, err := e.server.IntegrationServices().db().query(ctx, `
SELECT v.object_type, v.parameter_name, v.parameter_data_type, v.sensitive, v.parameter_value
FROM   catalog.execution_parameter_values v
WHERE  v.execution_id = @p1
ORDER  BY v.object_type, v.parameter_name`, e.ExecutionID)
	return scanRows(rows, err, fmt.Sprintf("list parameters of SSIS execution %d", e.ExecutionID), func(scan func(...any) error) (SSISExecutionParameter, error) {
		var v SSISExecutionParameter
		var value any
		err := scan(&v.Kind, &v.Name, &v.DataType, &v.Sensitive, &value)
		if !v.Sensitive {
			v.Value = ssisText(v.DataType, value)
		}
		return v, err
	})
}

// SSISExecutableResult is how an executable of a run ended, in the
// catalog's codes.
type SSISExecutableResult int

const (
	SSISExecutableSuccess    SSISExecutableResult = 0
	SSISExecutableFailure    SSISExecutableResult = 1
	SSISExecutableCompletion SSISExecutableResult = 2
	SSISExecutableCanceled   SSISExecutableResult = 3
)

func (r SSISExecutableResult) String() string {
	switch r {
	case SSISExecutableSuccess:
		return "Success"
	case SSISExecutableFailure:
		return "Failure"
	case SSISExecutableCompletion:
		return "Completion"
	case SSISExecutableCanceled:
		return "Canceled"
	}
	return fmt.Sprintf("SSISExecutableResult(%d)", int(r))
}

// SSISExecutableStatistic is one run of one executable — the package, a
// container or a task — within an execution.
type SSISExecutableStatistic struct {
	Name      string
	Package   string
	Path      string // \Package\Loop[1]\Task
	StartTime time.Time
	EndTime   time.Time
	Duration  time.Duration
	Result    SSISExecutableResult
}

// ExecutableStatistics lists what the run's executables did, in the order
// they started. A run with no logging has none.
func (e *SSISExecution) ExecutableStatistics(ctx context.Context) ([]SSISExecutableStatistic, error) {
	rows, err := e.server.IntegrationServices().db().query(ctx, `
SELECT x.executable_name, x.package_name, s.execution_path, s.start_time, s.end_time, s.execution_duration, s.execution_result
FROM   catalog.executable_statistics s
JOIN   catalog.executables x ON x.executable_id = s.executable_id AND x.execution_id = s.execution_id
WHERE  s.execution_id = @p1
ORDER  BY s.start_time, s.statistics_id`, e.ExecutionID)
	return scanRows(rows, err, fmt.Sprintf("list executables of SSIS execution %d", e.ExecutionID), func(scan func(...any) error) (SSISExecutableStatistic, error) {
		var x SSISExecutableStatistic
		var path sql.NullString
		var end sql.NullTime
		var ms, result sql.NullInt64
		err := scan(&x.Name, &x.Package, &path, &x.StartTime, &end, &ms, &result)
		x.Path, x.EndTime = path.String, end.Time
		x.Duration, x.Result = time.Duration(ms.Int64)*time.Millisecond, SSISExecutableResult(result.Int64)
		return x, err
	})
}

// SSISValidation is one validation of a project or package.
type SSISValidation struct {
	server *Server

	ValidationID int64
	Folder       string
	Project      string
	Object       string // the package's name, or the project's
	Type         SSISOperationType
	Scope        SSISValidationScope
	Status       SSISStatus
	StartTime    time.Time // zero when not started
	EndTime      time.Time // zero when not finished
	Caller       string
	Use32Bit     bool
}

// Server returns the server the validation is on.
func (v *SSISValidation) Server() *Server { return v.server }

// Validations lists validations, newest first. The filter's Package is the
// object's name.
func (is IntegrationServices) Validations(ctx context.Context, f SSISOperationFilter) ([]*SSISValidation, error) {
	where, args := f.where("o.start_time", "o.object_name")
	return readAll(ctx, is.db(), func(d *Database, scan func(...any) error) (*SSISValidation, error) {
		v := &SSISValidation{server: d.server}
		var start, end sql.NullTime
		err := scan(&v.ValidationID, &v.Folder, &v.Project, &v.Object, &v.Type, &v.Scope, &v.Status, &start, &end, &v.Caller, &v.Use32Bit)
		v.StartTime, v.EndTime = start.Time, end.Time
		return v, err
	}, "\nSELECT "+f.top()+`o.validation_id, o.folder_name, o.project_name, ISNULL(o.object_name, N''), o.operation_type, o.environment_scope,
       o.status, o.start_time, o.end_time, o.caller_name, o.use32bitruntime
FROM   catalog.validations o`+where+"\nORDER  BY o.validation_id DESC", args, "list SSIS validations")
}
