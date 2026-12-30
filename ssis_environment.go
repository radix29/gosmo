package gosmo

import (
	"context"
	"fmt"
	"time"
)

// ssis_environment.go covers environments and their variables.

// SSISEnvironment is a set of variables a project's parameters can take their
// values from.
type SSISEnvironment struct {
	folder *SSISFolder

	EnvironmentID int64
	Name          string
	Description   string
	CreatedBy     string
	CreatedTime   time.Time
}

// Folder returns the folder the environment is in.
func (e *SSISEnvironment) Folder() *SSISFolder { return e.folder }

func (e *SSISEnvironment) is() IntegrationServices { return e.folder.is() }

func (e *SSISEnvironment) label() string {
	return fmt.Sprintf("SSIS environment %q in %q", e.Name, e.folder.Name)
}

// call starts a call of a procedure addressing the environment.
func (e *SSISEnvironment) call() *ssisCall {
	return new(ssisCall).str("@folder_name", e.folder.Name).str("@environment_name", e.Name)
}

// EnvironmentRef returns a handle to an environment without reading it.
func (f *SSISFolder) EnvironmentRef(name string) *SSISEnvironment {
	return &SSISEnvironment{folder: f, Name: name}
}

const ssisEnvironmentSelect = `
SELECT f.name, e.environment_id, e.name, ISNULL(e.description, N''), e.created_by_name, e.created_time
FROM   catalog.environments e
JOIN   catalog.folders f ON f.folder_id = e.folder_id`

func scanSSISEnvironment(d *Database, scan func(...any) error) (*SSISEnvironment, error) {
	e := &SSISEnvironment{folder: &SSISFolder{server: d.server}}
	return e, scan(&e.folder.Name, &e.EnvironmentID, &e.Name, &e.Description, &e.CreatedBy, &e.CreatedTime)
}

// Environments lists every environment this login may see, by folder and
// name.
func (is IntegrationServices) Environments(ctx context.Context) ([]*SSISEnvironment, error) {
	return readAll(ctx, is.db(), scanSSISEnvironment, ssisEnvironmentSelect+"\nORDER  BY f.name, e.name", nil, "list SSIS environments")
}

// Environments lists the folder's environments, by name.
func (f *SSISFolder) Environments(ctx context.Context) ([]*SSISEnvironment, error) {
	return readAll(ctx, f.is().db(), scanSSISEnvironment, ssisEnvironmentSelect+"\nWHERE  f.name = @p1\nORDER  BY e.name", []any{f.Name},
		fmt.Sprintf("list environments of SSIS folder %q", f.Name))
}

// EnvironmentByName reads one environment, or returns an error wrapping
// ErrNotFound.
func (f *SSISFolder) EnvironmentByName(ctx context.Context, name string) (*SSISEnvironment, error) {
	ref := f.EnvironmentRef(name)
	return readByName(ctx, f.is().db(), scanSSISEnvironment, ssisEnvironmentSelect+"\nWHERE  f.name = @p1 AND e.name = @p2", []any{f.Name, name},
		notFoundf("gosmo: %s not found", ref.label()), "read "+ref.label())
}

// CreateSSISEnvironmentRequest describes an environment to create.
type CreateSSISEnvironmentRequest struct {
	Name        string
	Description string
}

// CreateEnvironment creates an empty environment in the folder.
func (f *SSISFolder) CreateEnvironment(ctx context.Context, req CreateSSISEnvironmentRequest) (*SSISEnvironment, error) {
	if req.Name == "" {
		return nil, invalidf("gosmo: create SSIS environment in %q: name is required", f.Name)
	}
	e := f.EnvironmentRef(req.Name)
	stmt := e.call().str("@environment_description", req.Description).render("create_environment")
	if err := f.is().exec(ctx, "create "+e.label(), stmt); err != nil {
		return nil, err
	}
	return createdByName(ctx, e, f.EnvironmentByName, req.Name)
}

// SetDescription changes the environment's description.
func (e *SSISEnvironment) SetDescription(ctx context.Context, description string) error {
	stmt := e.call().str("@property_name", "Description").str("@property_value", description).render("set_environment_property")
	if err := e.is().exec(ctx, "describe "+e.label(), stmt); err != nil {
		return err
	}
	setIfApplied(ctx, &e.Description, description)
	return nil
}

// Rename renames the environment. A project's reference to it keeps the old
// name, and no longer resolves.
func (e *SSISEnvironment) Rename(ctx context.Context, newName string) error {
	if newName == "" {
		return invalidf("gosmo: rename %s: the new name is required", e.label())
	}
	if err := e.is().exec(ctx, "rename "+e.label(), e.call().str("@new_environment_name", newName).render("rename_environment")); err != nil {
		return err
	}
	setIfApplied(ctx, &e.Name, newName)
	return nil
}

// MoveTo moves the environment to another folder of the catalog.
func (e *SSISEnvironment) MoveTo(ctx context.Context, folder string) error {
	stmt := new(ssisCall).str("@source_folder", e.folder.Name).str("@environment_name", e.Name).
		str("@destination_folder", folder).render("move_environment")
	if err := e.is().exec(ctx, "move "+e.label(), stmt); err != nil {
		return err
	}
	setIfApplied(ctx, &e.folder, e.is().FolderRef(folder))
	return nil
}

// Drop deletes the environment and its variables. References to it stay, and
// no longer resolve.
func (e *SSISEnvironment) Drop(ctx context.Context) error {
	return e.is().exec(ctx, "drop "+e.label(), e.call().render("delete_environment"))
}

// SSISVariable is a variable of an environment.
type SSISVariable struct {
	environment *SSISEnvironment

	VariableID  int64
	Name        string
	Description string
	DataType    string // one of SSISDataTypes
	Sensitive   bool

	// Value is nil for a sensitive variable, whose value the catalog does not
	// return.
	Value *string
}

// Environment returns the environment the variable is in.
func (v *SSISVariable) Environment() *SSISEnvironment { return v.environment }

func (v *SSISVariable) label() string {
	return fmt.Sprintf("variable %q of %s", v.Name, v.environment.label())
}

func (v *SSISVariable) call() *ssisCall { return v.environment.call().str("@variable_name", v.Name) }

// VariableRef returns a handle to a variable without reading it. Alter needs
// the DataType and Sensitive that only a read, or the caller, fills in when it
// changes the value.
func (e *SSISEnvironment) VariableRef(name string) *SSISVariable {
	return &SSISVariable{environment: e, Name: name}
}

// Variables lists the environment's variables, by name.
func (e *SSISEnvironment) Variables(ctx context.Context) ([]*SSISVariable, error) {
	rows, err := e.is().db().query(ctx, `
SELECT v.variable_id, v.name, ISNULL(v.description, N''), v.type, v.sensitive, v.value
FROM   catalog.environment_variables v
JOIN   catalog.environments e ON e.environment_id = v.environment_id
JOIN   catalog.folders f ON f.folder_id = e.folder_id
WHERE  f.name = @p1 AND e.name = @p2
ORDER  BY v.name`, e.folder.Name, e.Name)
	return scanRows(rows, err, "list variables of "+e.label(), func(scan func(...any) error) (*SSISVariable, error) {
		v := &SSISVariable{environment: e}
		var value any
		err := scan(&v.VariableID, &v.Name, &v.Description, &v.DataType, &v.Sensitive, &value)
		v.DataType = ssisDataType(v.DataType)
		if !v.Sensitive {
			v.Value = ssisText(v.DataType, value)
		}
		return v, err
	})
}

// SSISVariableSpec describes a variable to add.
type SSISVariableSpec struct {
	Name        string
	Description string
	DataType    string // one of SSISDataTypes
	Sensitive   bool
	Value       string // as text; see CheckSSISValue
}

// stmt renders the variable's create, as run and as shown. description is the
// T-SQL expression for its description.
func (spec SSISVariableSpec) stmt(e *SSISEnvironment, description string) (run, shown string, err error) {
	run, shown, err = ssisVariant("@value", spec.DataType, spec.Value, spec.Sensitive)
	if err != nil {
		return "", "", err
	}
	call := e.call().str("@variable_name", spec.Name).str("@data_type", spec.DataType).
		raw("@sensitive", fmt.Sprint(boolToInt(spec.Sensitive))).raw("@value", "@value").
		raw("@description", description).render("create_environment_variable")
	return run + "\n" + call, shown + "\n" + call, nil
}

// AddVariable adds a variable to the environment.
func (e *SSISEnvironment) AddVariable(ctx context.Context, spec SSISVariableSpec) error {
	what := fmt.Sprintf("add variable %q to %s", spec.Name, e.label())
	if spec.Name == "" {
		return invalidf("gosmo: add a variable to %s: name is required", e.label())
	}
	run, shown, err := spec.stmt(e, QuoteLiteral(spec.Description))
	if err != nil {
		return fmt.Errorf("gosmo: %s: %w", what, err)
	}
	return e.is().execShown(ctx, what, run, shown)
}

// SSISVariableChanges is a change to a variable. A nil field is left as
// stored.
type SSISVariableChanges struct {
	Name        *string
	Description *string

	// DataType converts the stored value, which the server refuses when it
	// cannot (Msg 27210), unless Value comes with it.
	DataType *string

	// Sensitive false makes the catalog decrypt the stored value and show it
	// to everyone who may read the environment, unless Value replaces it.
	Sensitive *bool

	Value *string
}

// storedDescription declares @description as the variable's.
func (v *SSISVariable) storedDescription() string {
	return "DECLARE @description nvarchar(1024) = (SELECT v.description FROM catalog.environment_variables v " +
		"JOIN catalog.environments e ON e.environment_id = v.environment_id JOIN catalog.folders f ON f.folder_id = e.folder_id " +
		"WHERE f.name = " + QuoteLiteral(v.environment.folder.Name) + " AND e.name = " + QuoteLiteral(v.environment.Name) +
		" AND v.name = " + QuoteLiteral(v.Name) + ");"
}

// Alter changes the variable, all of it or none.
func (v *SSISVariable) Alter(ctx context.Context, ch SSISVariableChanges) error {
	what := "alter " + v.label()
	if ch.Name != nil && *ch.Name == "" {
		return invalidf("gosmo: %s: the new name is required", what)
	}
	dataType, sensitive := v.DataType, v.Sensitive
	if ch.DataType != nil {
		dataType = *ch.DataType
	}
	if ch.Sensitive != nil {
		sensitive = *ch.Sensitive
	}
	var run, shown []string
	add := func(stmts ...string) {
		run = append(run, stmts...)
		shown = append(shown, stmts...)
	}
	property := func(name, value string) string {
		return v.call().str("@property_name", name).str("@property_value", value).render("set_environment_variable_property")
	}
	protect := func() string {
		return v.call().raw("@sensitive", fmt.Sprint(boolToInt(sensitive))).render("set_environment_variable_protection")
	}
	switch {
	case ch.Value != nil && (ch.DataType != nil || ch.Sensitive != nil):
		// With a new type or protection the old value is in the way: the
		// server converts or decrypts it first. Replacing the variable never
		// touches it. Nothing refers to a variable by id.
		if dataType == "" {
			return requireID(what, false)
		}
		spec := SSISVariableSpec{Name: v.Name, DataType: dataType, Sensitive: sensitive, Value: *ch.Value}
		// Kept as the server has it: v may be a Ref, or read before another
		// session changed it.
		description := "@description"
		if ch.Description != nil {
			description = QuoteLiteral(*ch.Description)
		}
		r, s, err := spec.stmt(v.environment, description)
		if err != nil {
			return fmt.Errorf("gosmo: %s: %w", what, err)
		}
		if ch.Description == nil {
			add(v.storedDescription())
		}
		add(v.call().render("delete_environment_variable"))
		run, shown = append(run, r), append(shown, s)
	default:
		if ch.DataType != nil {
			add(property("Type", *ch.DataType))
		}
		if ch.Sensitive != nil {
			add(protect())
		}
		if ch.Value != nil {
			if dataType == "" {
				return requireID(what, false)
			}
			r, s, err := ssisVariant("@value", dataType, *ch.Value, sensitive)
			if err != nil {
				return fmt.Errorf("gosmo: %s: %w", what, err)
			}
			call := v.call().raw("@value", "@value").render("set_environment_variable_value")
			run, shown = append(run, r+"\n"+call), append(shown, s+"\n"+call)
		}
		if ch.Description != nil {
			add(property("Description", *ch.Description))
		}
	}
	if ch.Name != nil {
		add(property("Name", *ch.Name)) // last: the others address the old one
	}
	if len(run) == 0 {
		return nil
	}
	if err := v.environment.is().execShown(ctx, what, ssisAtomic(run...), ssisAtomic(shown...)); err != nil {
		return err
	}
	if sensitive {
		setIfApplied(ctx, &v.Value, nil)
	} else if ch.Value != nil {
		setIfApplied(ctx, &v.Value, ch.Value)
	}
	setPtrIfApplied(ctx, &v.Name, ch.Name)
	setPtrIfApplied(ctx, &v.Description, ch.Description)
	setPtrIfApplied(ctx, &v.DataType, ch.DataType)
	setPtrIfApplied(ctx, &v.Sensitive, ch.Sensitive)
	return nil
}

// Drop removes the variable. A parameter that takes its value from it stays
// bound to the name.
func (v *SSISVariable) Drop(ctx context.Context) error {
	return v.environment.is().exec(ctx, "drop "+v.label(), v.call().render("delete_environment_variable"))
}
