package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// ssis_project.go covers projects: deploying, exporting, moving and dropping
// them, their packages, versions, parameters and environment references.

// SSISProject is a project deployed to the catalog.
type SSISProject struct {
	folder *SSISFolder

	ProjectID        int64
	Name             string
	Description      string
	DeployedBy       string
	LastDeployedTime time.Time
	CreatedTime      time.Time

	// VersionLSN identifies the current version (SSISProjectVersion).
	VersionLSN int64

	Validation         SSISValidationStatus
	LastValidationTime time.Time // zero when never validated
}

// Folder returns the folder the project is in.
func (p *SSISProject) Folder() *SSISFolder { return p.folder }

func (p *SSISProject) is() IntegrationServices { return p.folder.is() }

func (p *SSISProject) label() string {
	return fmt.Sprintf("SSIS project %q in %q", p.Name, p.folder.Name)
}

// call starts a call of a procedure addressing the project.
func (p *SSISProject) call() *ssisCall {
	return new(ssisCall).str("@folder_name", p.folder.Name).str("@project_name", p.Name)
}

// SSISValidationStatus is the outcome of the last validation, as the catalog
// stores it.
type SSISValidationStatus string

const (
	SSISNotValidated        SSISValidationStatus = "N"
	SSISValidationSucceeded SSISValidationStatus = "S"
	SSISValidationFailed    SSISValidationStatus = "F"
)

func (v SSISValidationStatus) String() string {
	switch v {
	case SSISNotValidated, "":
		return "Not validated"
	case SSISValidationSucceeded:
		return "Succeeded"
	case SSISValidationFailed:
		return "Failed"
	}
	return string(v)
}

// ProjectRef returns a handle to a project without reading it.
func (f *SSISFolder) ProjectRef(name string) *SSISProject { return &SSISProject{folder: f, Name: name} }

const ssisProjectSelect = `
SELECT f.name, p.project_id, p.name, ISNULL(p.description, N''), p.deployed_by_name, p.last_deployed_time,
       p.created_time, p.object_version_lsn, ISNULL(p.validation_status, 'N'), p.last_validation_time
FROM   catalog.projects p
JOIN   catalog.folders f ON f.folder_id = p.folder_id`

func scanSSISProject(d *Database, scan func(...any) error) (*SSISProject, error) {
	p := &SSISProject{folder: &SSISFolder{server: d.server}}
	var validated sql.NullTime
	err := scan(&p.folder.Name, &p.ProjectID, &p.Name, &p.Description, &p.DeployedBy, &p.LastDeployedTime,
		&p.CreatedTime, &p.VersionLSN, &p.Validation, &validated)
	p.LastValidationTime = validated.Time
	return p, err
}

// Projects lists every project this login may see, by folder and name.
func (is IntegrationServices) Projects(ctx context.Context) ([]*SSISProject, error) {
	return readAll(ctx, is.db(), scanSSISProject, ssisProjectSelect+"\nORDER  BY f.name, p.name", nil, "list SSIS projects")
}

// Projects lists the folder's projects, by name.
func (f *SSISFolder) Projects(ctx context.Context) ([]*SSISProject, error) {
	return readAll(ctx, f.is().db(), scanSSISProject, ssisProjectSelect+"\nWHERE  f.name = @p1\nORDER  BY p.name", []any{f.Name},
		fmt.Sprintf("list projects of SSIS folder %q", f.Name))
}

// ProjectByName reads one project, or returns an error wrapping ErrNotFound.
func (f *SSISFolder) ProjectByName(ctx context.Context, name string) (*SSISProject, error) {
	ref := f.ProjectRef(name)
	return readByName(ctx, f.is().db(), scanSSISProject, ssisProjectSelect+"\nWHERE  f.name = @p1 AND p.name = @p2", []any{f.Name, name},
		notFoundf("gosmo: %s not found", ref.label()), "read "+ref.label())
}

// DeployProject deploys ispac, a project deployment file's content, to the
// folder as name, which must be the name inside the file (see
// ParseSSISProject). A project already there gets a new version and keeps its
// parameter values and references.
//
// It returns once the server has finished, with the id of the operation: on
// failure too when one was started, and its messages (SSISOperation.Messages)
// are then the reason — the error itself is only Msg 27203.
func (f *SSISFolder) DeployProject(ctx context.Context, name string, ispac []byte) (int64, error) {
	p := f.ProjectRef(name)
	if name == "" || len(ispac) == 0 {
		return 0, invalidf("gosmo: deploy an SSIS project to %q: a name and the project's content are required", f.Name)
	}
	stmt := ssisDeclareResult + "\n" + p.call().raw("@project_stream", "@p1").raw("@operation_id", "@result OUTPUT").render("deploy_project")
	return f.is().execID(ctx, "deploy "+p.label(), stmt, stmt, ispac)
}

// Export returns the project's current version as a deployment file's
// content, with sensitive values removed by the server.
func (p *SSISProject) Export(ctx context.Context) ([]byte, error) {
	var ispac []byte
	err := p.is().db().queryRowScan(ctx, "EXEC catalog.get_project @folder_name = @p1, @project_name = @p2",
		[]any{p.folder.Name, p.Name}, &ispac)
	if err != nil {
		return nil, rowErr(err, notFoundf("gosmo: %s not found", p.label()), "export "+p.label())
	}
	return ispac, nil
}

// MoveTo moves the project to another folder of the catalog. A relative
// environment reference then looks in the new folder.
func (p *SSISProject) MoveTo(ctx context.Context, folder string) error {
	stmt := new(ssisCall).str("@source_folder", p.folder.Name).str("@project_name", p.Name).
		str("@destination_folder", folder).render("move_project")
	if err := p.is().exec(ctx, "move "+p.label(), stmt); err != nil {
		return err
	}
	setIfApplied(ctx, &p.folder, p.is().FolderRef(folder))
	return nil
}

// Drop deletes the project and all its versions.
func (p *SSISProject) Drop(ctx context.Context) error {
	return p.is().exec(ctx, "drop "+p.label(), p.call().render("delete_project"))
}

// ============================================================
// Packages
// ============================================================

// SSISPackage is a package of a project.
type SSISPackage struct {
	project *SSISProject

	PackageID   int64
	Name        string // with its .dtsx
	Description string

	// EntryPoint reports a package meant to be run directly.
	EntryPoint bool

	VersionMajor, VersionMinor, VersionBuild int
	FormatVersion                            int

	Validation         SSISValidationStatus
	LastValidationTime time.Time // zero when never validated
}

// Project returns the project the package is in.
func (k *SSISPackage) Project() *SSISProject { return k.project }

const ssisPackageSelect = `
SELECT f.name, p.name, k.package_id, k.name, ISNULL(k.description, N''), k.entry_point, k.version_major, k.version_minor,
       k.version_build, k.package_format_version, ISNULL(k.validation_status, 'N'), k.last_validation_time
FROM   catalog.packages k
JOIN   catalog.projects p ON p.project_id = k.project_id
JOIN   catalog.folders f ON f.folder_id = p.folder_id`

// scanSSISPackage gives the package a project that is a ProjectRef.
func scanSSISPackage(d *Database, scan func(...any) error) (*SSISPackage, error) {
	p := &SSISProject{folder: &SSISFolder{server: d.server}}
	k := &SSISPackage{project: p}
	var validated sql.NullTime
	err := scan(&p.folder.Name, &p.Name, &k.PackageID, &k.Name, &k.Description, &k.EntryPoint, &k.VersionMajor, &k.VersionMinor,
		&k.VersionBuild, &k.FormatVersion, &k.Validation, &validated)
	k.LastValidationTime = validated.Time
	return k, err
}

// Packages lists every package this login may see, of each project's current
// version, by folder, project and name. Each one's Project is a handle, as
// ProjectRef returns.
func (is IntegrationServices) Packages(ctx context.Context) ([]*SSISPackage, error) {
	return readAll(ctx, is.db(), scanSSISPackage, ssisPackageSelect+"\nORDER  BY f.name, p.name, k.name", nil, "list SSIS packages")
}

// Packages lists the packages of the project's current version, by name.
func (p *SSISProject) Packages(ctx context.Context) ([]*SSISPackage, error) {
	ks, err := readAll(ctx, p.is().db(), scanSSISPackage, ssisPackageSelect+"\nWHERE  f.name = @p1 AND p.name = @p2\nORDER  BY k.name",
		[]any{p.folder.Name, p.Name}, "list packages of "+p.label())
	for _, k := range ks {
		k.project = p
	}
	return ks, err
}

// ============================================================
// Versions
// ============================================================

// SSISProjectVersion is one deployment of a project that the catalog still
// has.
type SSISProjectVersion struct {
	LSN          int64
	Description  string
	CreatedBy    string
	CreatedTime  time.Time
	RestoredBy   string
	RestoredTime time.Time // zero when never restored
	Current      bool
}

// Versions lists the project's versions, newest first.
func (p *SSISProject) Versions(ctx context.Context) ([]SSISProjectVersion, error) {
	rows, err := p.is().db().query(ctx, `
SELECT v.object_version_lsn, ISNULL(v.description, N''), v.created_by, v.created_time, ISNULL(v.restored_by, N''),
       v.last_restored_time, CAST(CASE WHEN v.object_version_lsn = p.object_version_lsn THEN 1 ELSE 0 END AS bit)
FROM   catalog.object_versions v
JOIN   catalog.projects p ON p.project_id = v.object_id AND v.object_type = 20
JOIN   catalog.folders f ON f.folder_id = p.folder_id
WHERE  f.name = @p1 AND p.name = @p2
ORDER  BY v.object_version_lsn DESC`, p.folder.Name, p.Name)
	return scanRows(rows, err, "list versions of "+p.label(), func(scan func(...any) error) (SSISProjectVersion, error) {
		var v SSISProjectVersion
		var restored sql.NullTime
		err := scan(&v.LSN, &v.Description, &v.CreatedBy, &v.CreatedTime, &v.RestoredBy, &restored, &v.Current)
		v.RestoredTime = restored.Time
		return v, err
	})
}

// RestoreVersion makes an older version the current one. The server refuses
// the current one (Msg 27155).
func (p *SSISProject) RestoreVersion(ctx context.Context, lsn int64) error {
	stmt := p.call().raw("@object_version_lsn", fmt.Sprint(lsn)).render("restore_project")
	if err := p.is().exec(ctx, fmt.Sprintf("restore version %d of %s", lsn, p.label()), stmt); err != nil {
		return err
	}
	setIfApplied(ctx, &p.VersionLSN, lsn)
	return nil
}

// ============================================================
// Parameters
// ============================================================

// SSISParameter is a parameter of a project or of one of its packages. A
// connection manager's properties are parameters too, named CM.<connection
// manager>.<property>.
type SSISParameter struct {
	project *SSISProject

	ParameterID int64

	// Package is the package's name, empty for a project parameter.
	Package     string
	Name        string
	DataType    string // one of SSISDataTypes
	Required    bool
	Sensitive   bool
	Description string

	// DesignDefault is the value in the deployed project, and Value the one
	// set on the server. Nil is none, and always for a sensitive one, whose
	// value the catalog does not return.
	DesignDefault *string
	Value         *string

	// ValueSet reports a value or a reference set on the server.
	ValueSet bool

	// Variable is the environment variable the value comes from, empty when
	// it is a value of its own.
	Variable string
}

// Project returns the project the parameter belongs to.
func (r *SSISParameter) Project() *SSISProject { return r.project }

// ParameterRef returns a handle to a parameter without reading it. pkg is
// empty for a project parameter. SetValue needs the DataType and Sensitive
// that only a read, or the caller, fills in.
func (p *SSISProject) ParameterRef(pkg, name string) *SSISParameter {
	return &SSISParameter{project: p, Package: pkg, Name: name}
}

// Parameters lists the parameters of the project and its packages, the
// project's own first.
func (p *SSISProject) Parameters(ctx context.Context) ([]*SSISParameter, error) {
	rows, err := p.is().db().query(ctx, `
SELECT r.parameter_id, CASE WHEN r.object_type = 30 THEN r.object_name ELSE N'' END, r.parameter_name, r.data_type,
       r.required, r.sensitive, ISNULL(r.description, N''), r.design_default_value, r.default_value, r.value_set,
       CASE WHEN r.value_type = 'R' THEN ISNULL(r.referenced_variable_name, N'') ELSE N'' END
FROM   catalog.object_parameters r
JOIN   catalog.projects p ON p.project_id = r.project_id
JOIN   catalog.folders f ON f.folder_id = p.folder_id
WHERE  f.name = @p1 AND p.name = @p2
ORDER  BY r.object_type, r.object_name, r.parameter_name`, p.folder.Name, p.Name)
	return scanRows(rows, err, "list parameters of "+p.label(), func(scan func(...any) error) (*SSISParameter, error) {
		r := &SSISParameter{project: p}
		var design, value any
		err := scan(&r.ParameterID, &r.Package, &r.Name, &r.DataType, &r.Required, &r.Sensitive, &r.Description,
			&design, &value, &r.ValueSet, &r.Variable)
		if !r.Sensitive {
			r.DesignDefault, r.Value = ssisText(r.DataType, design), ssisText(r.DataType, value)
		}
		return r, err
	})
}

func (r *SSISParameter) label() string {
	if r.Package != "" {
		return fmt.Sprintf("parameter %q of package %q of %s", r.Name, r.Package, r.project.label())
	}
	return fmt.Sprintf("parameter %q of %s", r.Name, r.project.label())
}

// call starts a call of a procedure addressing the parameter.
func (r *SSISParameter) call() *ssisCall {
	c := new(ssisCall)
	if r.Package == "" {
		c.raw("@object_type", "20")
	} else {
		c.raw("@object_type", "30").str("@object_name", r.Package)
	}
	return c.str("@folder_name", r.project.folder.Name).str("@project_name", r.project.Name).str("@parameter_name", r.Name)
}

// ssisVariant declares @value as the sql_variant for text, in the form that
// runs and the form that is shown, which differ for a sensitive one.
func ssisVariant(name, dataType, text string, sensitive bool) (run, shown string, err error) {
	lit, err := ssisLiteral(dataType, text)
	if err != nil {
		return "", "", err
	}
	run = "DECLARE " + name + " sql_variant = " + lit + ";"
	if sensitive {
		return run, "DECLARE " + name + " sql_variant = " + QuoteLiteral(SecretPlaceholder) + ";", nil
	}
	return run, run, nil
}

// SetValue sets the parameter's value on the server, given as text (see
// CheckSSISValue).
func (r *SSISParameter) SetValue(ctx context.Context, text string) error {
	what := "set " + r.label()
	if r.DataType == "" {
		return requireID(what, false)
	}
	run, shown, err := ssisVariant("@value", r.DataType, text, r.Sensitive)
	if err != nil {
		return fmt.Errorf("gosmo: %s: %w", what, err)
	}
	call := r.call().raw("@parameter_value", "@value").raw("@value_type", "'V'").render("set_object_parameter_value")
	if err := r.is().execShown(ctx, what, run+"\n"+call, shown+"\n"+call); err != nil {
		return err
	}
	if !r.Sensitive {
		setIfApplied(ctx, &r.Value, &text)
	}
	setIfApplied(ctx, &r.ValueSet, true)
	setIfApplied(ctx, &r.Variable, "")
	return nil
}

func (r *SSISParameter) is() IntegrationServices { return r.project.is() }

// SetVariable makes the parameter take its value from the environment
// variable of that name, in whichever referenced environment a run chooses.
func (r *SSISParameter) SetVariable(ctx context.Context, variable string) error {
	if variable == "" {
		return invalidf("gosmo: set %s: the variable's name is required", r.label())
	}
	stmt := r.call().str("@parameter_value", variable).raw("@value_type", "'R'").render("set_object_parameter_value")
	if err := r.is().exec(ctx, "set "+r.label(), stmt); err != nil {
		return err
	}
	setIfApplied(ctx, &r.Value, nil)
	setIfApplied(ctx, &r.ValueSet, true)
	setIfApplied(ctx, &r.Variable, variable)
	return nil
}

// ClearValue drops the value or reference set on the server, so the deployed
// project's own applies.
func (r *SSISParameter) ClearValue(ctx context.Context) error {
	if err := r.is().exec(ctx, "clear "+r.label(), r.call().render("clear_object_parameter_value")); err != nil {
		return err
	}
	setIfApplied(ctx, &r.Value, nil)
	setIfApplied(ctx, &r.ValueSet, false)
	setIfApplied(ctx, &r.Variable, "")
	return nil
}

// ============================================================
// Environment references
// ============================================================

// SSISEnvironmentReference lets a project's runs and validations use an
// environment. It names the environment, so it can outlive it.
type SSISEnvironmentReference struct {
	project *SSISProject

	ReferenceID int64
	Environment string

	// Folder is the environment's folder, empty for a relative reference: the
	// folder the project is in, wherever it moves.
	Folder string

	Validation         SSISValidationStatus
	LastValidationTime time.Time // zero when never validated
}

// Project returns the project holding the reference.
func (r *SSISEnvironmentReference) Project() *SSISProject { return r.project }

// ReferenceRef returns a handle to an environment reference without reading
// it.
func (p *SSISProject) ReferenceRef(id int64) *SSISEnvironmentReference {
	return &SSISEnvironmentReference{project: p, ReferenceID: id}
}

// References lists the project's environment references.
func (p *SSISProject) References(ctx context.Context) ([]*SSISEnvironmentReference, error) {
	rows, err := p.is().db().query(ctx, `
SELECT r.reference_id, r.environment_name, CASE WHEN r.reference_type = 'A' THEN r.environment_folder_name ELSE N'' END,
       ISNULL(r.validation_status, 'N'), r.last_validation_time
FROM   catalog.environment_references r
JOIN   catalog.projects p ON p.project_id = r.project_id
JOIN   catalog.folders f ON f.folder_id = p.folder_id
WHERE  f.name = @p1 AND p.name = @p2
ORDER  BY 3, r.environment_name`, p.folder.Name, p.Name)
	return scanRows(rows, err, "list environment references of "+p.label(), func(scan func(...any) error) (*SSISEnvironmentReference, error) {
		r := &SSISEnvironmentReference{project: p}
		var validated sql.NullTime
		err := scan(&r.ReferenceID, &r.Environment, &r.Folder, &r.Validation, &validated)
		r.LastValidationTime = validated.Time
		return r, err
	})
}

// AddReference lets the project use an environment and returns the
// reference's id. An empty folder makes it relative: the environment is
// looked for beside the project.
func (p *SSISProject) AddReference(ctx context.Context, folder, environment string) (int64, error) {
	what := fmt.Sprintf("reference environment %q from %s", environment, p.label())
	if environment == "" {
		return 0, invalidf("gosmo: %s: the environment's name is required", what)
	}
	c := p.call().str("@environment_name", environment)
	if folder == "" {
		c.raw("@reference_type", "'R'")
	} else {
		c.raw("@reference_type", "'A'").str("@environment_folder_name", folder)
	}
	stmt := ssisDeclareResult + "\n" + c.raw("@reference_id", "@result OUTPUT").render("create_environment_reference")
	return p.is().execID(ctx, what, stmt, stmt)
}

// Drop removes the reference, not the environment.
func (r *SSISEnvironmentReference) Drop(ctx context.Context) error {
	return r.project.is().exec(ctx, fmt.Sprintf("drop environment reference %d of %s", r.ReferenceID, r.project.label()),
		new(ssisCall).raw("@reference_id", fmt.Sprint(r.ReferenceID)).render("delete_environment_reference"))
}
