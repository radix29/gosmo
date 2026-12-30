package gosmo

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSSISStatementShapes(t *testing.T) {
	is := (&Server{}).IntegrationServices()
	folder := is.FolderRef("o'ps")
	project := folder.ProjectRef("Load")
	env := folder.EnvironmentRef("Prod")
	param := &SSISParameter{project: project, Package: "Wait.dtsx", Name: "Seconds", DataType: "Int32"}
	secret := &SSISParameter{project: project, Name: "Key", DataType: "String", Sensitive: true}
	variable := &SSISVariable{environment: env, Name: "Region", DataType: "String"}
	const secretLit = "N'<insert secret here>'"

	cases := []struct {
		name  string
		write func(ctx context.Context) error
		want  []string
	}{
		{"create folder", func(ctx context.Context) error {
			return errOnly(is.CreateFolder(ctx, CreateSSISFolderRequest{Name: "o'ps"}))
		}, []string{"EXEC catalog.create_folder @folder_name = N'o''ps';"}},
		{"create folder with description", func(ctx context.Context) error {
			return errOnly(is.CreateFolder(ctx, CreateSSISFolderRequest{Name: "a", Description: "d"}))
		}, []string{"BEGIN TRY\nBEGIN TRANSACTION;\nEXEC catalog.create_folder @folder_name = N'a';\n" +
			"EXEC catalog.set_folder_description @folder_name = N'a', @folder_description = N'd';\n" +
			"COMMIT;\nEND TRY\nBEGIN CATCH\nIF @@TRANCOUNT > 0 ROLLBACK;\nTHROW;\nEND CATCH;"}},
		{"rename folder", func(ctx context.Context) error { return folder.Rename(ctx, "b") },
			[]string{"EXEC catalog.rename_folder @old_name = N'o''ps', @new_name = N'b';"}},
		{"drop folder", folder.Drop, []string{"EXEC catalog.delete_folder @folder_name = N'o''ps';"}},
		{"deploy", func(ctx context.Context) error { return errOnly(folder.DeployProject(ctx, "Load", []byte{0xAB, 1})) },
			[]string{"DECLARE @result bigint;\nEXEC catalog.deploy_project @folder_name = N'o''ps', @project_name = N'Load', " +
				"@project_stream = 0xAB01, @operation_id = @result OUTPUT;"}},
		{"move project", func(ctx context.Context) error { return project.MoveTo(ctx, "b") },
			[]string{"EXEC catalog.move_project @source_folder = N'o''ps', @project_name = N'Load', @destination_folder = N'b';"}},
		{"drop project", project.Drop, []string{"EXEC catalog.delete_project @folder_name = N'o''ps', @project_name = N'Load';"}},
		{"restore version", func(ctx context.Context) error { return project.RestoreVersion(ctx, 7) },
			[]string{"EXEC catalog.restore_project @folder_name = N'o''ps', @project_name = N'Load', @object_version_lsn = 7;"}},
		// The catalog takes an Int32 only in an integer base type.
		{"package parameter", func(ctx context.Context) error { return param.SetValue(ctx, "5") },
			[]string{"DECLARE @value sql_variant = CAST(5 AS int);\nEXEC catalog.set_object_parameter_value @object_type = 30, " +
				"@object_name = N'Wait.dtsx', @folder_name = N'o''ps', @project_name = N'Load', @parameter_name = N'Seconds', " +
				"@parameter_value = @value, @value_type = 'V';"}},
		{"sensitive project parameter", func(ctx context.Context) error { return secret.SetValue(ctx, "s3cr3t") },
			[]string{"DECLARE @value sql_variant = " + secretLit + ";\nEXEC catalog.set_object_parameter_value @object_type = 20, " +
				"@folder_name = N'o''ps', @project_name = N'Load', @parameter_name = N'Key', @parameter_value = @value, @value_type = 'V';"}},
		{"parameter from variable", func(ctx context.Context) error { return param.SetVariable(ctx, "Secs") },
			[]string{"EXEC catalog.set_object_parameter_value @object_type = 30, @object_name = N'Wait.dtsx', @folder_name = N'o''ps', " +
				"@project_name = N'Load', @parameter_name = N'Seconds', @parameter_value = N'Secs', @value_type = 'R';"}},
		{"clear parameter", param.ClearValue, []string{"EXEC catalog.clear_object_parameter_value @object_type = 30, " +
			"@object_name = N'Wait.dtsx', @folder_name = N'o''ps', @project_name = N'Load', @parameter_name = N'Seconds';"}},
		{"relative reference", func(ctx context.Context) error { return errOnly(project.AddReference(ctx, "", "Prod")) },
			[]string{"DECLARE @result bigint;\nEXEC catalog.create_environment_reference @folder_name = N'o''ps', @project_name = N'Load', " +
				"@environment_name = N'Prod', @reference_type = 'R', @reference_id = @result OUTPUT;"}},
		{"absolute reference", func(ctx context.Context) error { return errOnly(project.AddReference(ctx, "shared", "Prod")) },
			[]string{"DECLARE @result bigint;\nEXEC catalog.create_environment_reference @folder_name = N'o''ps', @project_name = N'Load', " +
				"@environment_name = N'Prod', @reference_type = 'A', @environment_folder_name = N'shared', @reference_id = @result OUTPUT;"}},
		{"drop reference", project.ReferenceRef(4).Drop, []string{"EXEC catalog.delete_environment_reference @reference_id = 4;"}},
		{"create environment", func(ctx context.Context) error {
			return errOnly(folder.CreateEnvironment(ctx, CreateSSISEnvironmentRequest{Name: "Prod", Description: "d"}))
		}, []string{"EXEC catalog.create_environment @folder_name = N'o''ps', @environment_name = N'Prod', @environment_description = N'd';"}},
		{"describe environment", func(ctx context.Context) error { return env.SetDescription(ctx, "x") },
			[]string{"EXEC catalog.set_environment_property @folder_name = N'o''ps', @environment_name = N'Prod', " +
				"@property_name = N'Description', @property_value = N'x';"}},
		{"add sensitive variable", func(ctx context.Context) error {
			return env.AddVariable(ctx, SSISVariableSpec{Name: "Key", DataType: "Int32", Sensitive: true, Value: "4242"})
		}, []string{"DECLARE @value sql_variant = " + secretLit + ";\nEXEC catalog.create_environment_variable @folder_name = N'o''ps', " +
			"@environment_name = N'Prod', @variable_name = N'Key', @data_type = N'Int32', @sensitive = 1, @value = @value, @description = N'';"}},
		{"variable value", func(ctx context.Context) error { return variable.Alter(ctx, SSISVariableChanges{Value: new("EU")}) },
			[]string{"DECLARE @value sql_variant = CAST(N'EU' AS nvarchar(4000));\nEXEC catalog.set_environment_variable_value " +
				"@folder_name = N'o''ps', @environment_name = N'Prod', @variable_name = N'Region', @value = @value;"}},
		// A new type with a new value never converts the old one, keeps the
		// description the server has, and the rename comes last.
		{"variable type and value", func(ctx context.Context) error {
			return variable.Alter(ctx, SSISVariableChanges{Name: new("R2"), DataType: new("Int32"), Value: new("1")})
		}, []string{"BEGIN TRY\nBEGIN TRANSACTION;\n" +
			"DECLARE @description nvarchar(1024) = (SELECT v.description FROM catalog.environment_variables v " +
			"JOIN catalog.environments e ON e.environment_id = v.environment_id JOIN catalog.folders f ON f.folder_id = e.folder_id " +
			"WHERE f.name = N'o''ps' AND e.name = N'Prod' AND v.name = N'Region');\n" +
			"EXEC catalog.delete_environment_variable @folder_name = N'o''ps', @environment_name = N'Prod', @variable_name = N'Region';\n" +
			"DECLARE @value sql_variant = CAST(1 AS int);\nEXEC catalog.create_environment_variable @folder_name = N'o''ps', " +
			"@environment_name = N'Prod', @variable_name = N'Region', @data_type = N'Int32', @sensitive = 0, @value = @value, @description = @description;\n" +
			"EXEC catalog.set_environment_variable_property @folder_name = N'o''ps', @environment_name = N'Prod', @variable_name = N'Region', " +
			"@property_name = N'Name', @property_value = N'R2';\n" +
			"COMMIT;\nEND TRY\nBEGIN CATCH\nIF @@TRANCOUNT > 0 ROLLBACK;\nTHROW;\nEND CATCH;"}},
		{"alter nothing", func(ctx context.Context) error { return variable.Alter(ctx, SSISVariableChanges{}) }, nil},
		{"deny on project", func(ctx context.Context) error {
			return project.ApplyPermission(ctx, VerbDeny, SSISExecute, "bob")
		}, []string{"DECLARE @object bigint = (SELECT p.project_id FROM catalog.projects p JOIN catalog.folders f ON f.folder_id = p.folder_id " +
			"WHERE f.name = N'o''ps' AND p.name = N'Load'), @principal int = DATABASE_PRINCIPAL_ID(N'bob');\n" +
			"EXEC catalog.deny_permission @object_type = 2, @object_id = @object, @principal_id = @principal, @permission_type = 3;"}},
		{"stop", is.OperationRef(9).Stop, []string{"EXEC catalog.stop_operation @operation_id = 9;"}},
		{"validate package", func(ctx context.Context) error {
			return errOnly(project.Validate(ctx, SSISValidateRequest{Package: "Wait.dtsx", Scope: SSISValidateReference, ReferenceID: 3}))
		}, []string{"DECLARE @result bigint;\nEXEC catalog.validate_package @folder_name = N'o''ps', @project_name = N'Load', " +
			"@package_name = N'Wait.dtsx', @use32bitruntime = 0, @environment_scope = N'S', @reference_id = 3, @validation_id = @result OUTPUT;"}},
		{"execute", func(ctx context.Context) error {
			return errOnly(project.Execute(ctx, SSISExecuteRequest{Package: "Wait.dtsx", ReferenceID: 3, LoggingLevel: new(SSISLoggingVerbose),
				Parameters: []SSISRunParameter{{Name: "Seconds", DataType: "Int32", Value: "1"}, {Project: true, Name: "Key", DataType: "String", Sensitive: true, Value: "s3cr3t"}},
				Overrides:  []SSISPropertyOverride{{Path: `\Package.Properties[x]`, Value: "s3cr3t", Sensitive: true}}}))
		}, []string{"DECLARE @result bigint;\nBEGIN TRY\n" +
			"EXEC catalog.create_execution @folder_name = N'o''ps', @project_name = N'Load', @package_name = N'Wait.dtsx', " +
			"@use32bitruntime = 0, @reference_id = 3, @execution_id = @result OUTPUT;\n" +
			"DECLARE @v1 sql_variant = CAST(3 AS int);\n" +
			"EXEC catalog.set_execution_parameter_value @execution_id = @result, @object_type = 50, @parameter_name = N'LOGGING_LEVEL', @parameter_value = @v1;\n" +
			"DECLARE @v2 sql_variant = CAST(1 AS int);\n" +
			"EXEC catalog.set_execution_parameter_value @execution_id = @result, @object_type = 30, @parameter_name = N'Seconds', @parameter_value = @v2;\n" +
			"DECLARE @v3 sql_variant = " + secretLit + ";\n" +
			"EXEC catalog.set_execution_parameter_value @execution_id = @result, @object_type = 20, @parameter_name = N'Key', @parameter_value = @v3;\n" +
			"EXEC catalog.set_execution_property_override_value @execution_id = @result, @property_path = N'\\Package.Properties[x]', " +
			"@property_value = " + secretLit + ", @sensitive = 1;\n" +
			"EXEC catalog.start_execution @execution_id = @result;\n" +
			"END TRY\nBEGIN CATCH\nTHROW;\nEND CATCH;"}},
		{"catalog properties", func(ctx context.Context) error {
			return is.CatalogRef().Alter(ctx, SSISCatalogChanges{CleanupVersions: new(false), RetentionDays: new(30), LoggingLevel: new(SSISLoggingPerformance)})
		}, []string{
			"EXEC catalog.configure_catalog @property_name = N'RETENTION_WINDOW', @property_value = N'30'",
			"EXEC catalog.configure_catalog @property_name = N'VERSION_CLEANUP_ENABLED', @property_value = N'FALSE'",
			"EXEC catalog.configure_catalog @property_name = N'SERVER_LOGGING_LEVEL', @property_value = N'2'"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var want []string
			for _, w := range c.want {
				want = append(want, scriptUse(SSISCatalogName)+w)
			}
			if got := rgStatements(t, c.write); !slices.Equal(got, want) {
				t.Errorf("got  %q\nwant %q", got, want)
			}
		})
	}
}

func TestSSISCreateCatalogScript(t *testing.T) {
	is := (&Server{}).IntegrationServices()
	script := func(req CreateSSISCatalogRequest) string {
		ctx, col := WithScript(context.Background())
		if _, err := is.CreateCatalog(ctx, req); err != nil {
			t.Fatal(err)
		}
		return col.String()
	}
	full := script(CreateSSISCatalogRequest{Password: "s3cr3t", EnableCLR: true, RunAtStartup: true})
	last := 0
	for _, want := range []string{
		"A database named SSISDB already exists.", "sp_configure N'clr enabled', 1", "RESTORE DATABASE [SSISDB]",
		"CREATE MASTER KEY ENCRYPTION BY PASSWORD = N'<insert password here>'", "sp_add_trusted_assembly",
		"CREATE PROCEDURE dbo.sp_ssis_startup", "sp_procoption N'sp_ssis_startup', 'startup', 'on'",
		// A job left by an earlier catalog owns the login that is replaced.
		"sp_delete_job @job_name = N'SSIS Server Maintenance Job'", "DROP LOGIN [##MS_SSISServerCleanupJobLogin##]",
		"CREATE LOGIN [##MS_SSISServerCleanupJobLogin##]", "CREATE USER [##MS_SSISServerCleanupJobUser##]", "sp_add_jobschedule",
	} {
		at := strings.Index(full[last:], want)
		if at < 0 {
			t.Fatalf("no %q after offset %d in:\n%s", want, last, full)
		}
		last += at
	}
	if strings.Contains(full, "s3cr3t") {
		t.Error("the script carries the master key's password")
	}
	plain := script(CreateSSISCatalogRequest{Password: "x"})
	if strings.Contains(plain, "sp_configure") || !strings.Contains(plain, "CLR integration is off") || strings.Contains(plain, "'startup', 'on'") {
		t.Errorf("without EnableCLR and RunAtStartup:\n%s", plain)
	}
}

// A cancelled change of algorithm or drop never reaches its batch's CATCH, so
// SSISDB has to be put back from here.
func TestSSISCutShortLeavesNoSingleUser(t *testing.T) {
	for name, write := range map[string]func(*SSISCatalog, context.Context) error{
		"encryption": func(c *SSISCatalog, ctx context.Context) error {
			return c.Alter(ctx, SSISCatalogChanges{EncryptionAlgorithm: new("AES_128")})
		},
		"drop": (*SSISCatalog).Drop,
	} {
		t.Run(name, func(t *testing.T) {
			c := detServer(t).IntegrationServices().CatalogRef()
			if err := write(c, detCancelOn(t, "SET SINGLE_USER")); err == nil {
				t.Fatal("no error from a cancelled write")
			}
			stmts := detLog.statements()
			if last := stmts[len(stmts)-1]; last != "ALTER DATABASE [SSISDB] SET MULTI_USER" {
				t.Errorf("last statement is %q, want SSISDB put back to MULTI_USER", last)
			}
		})
	}
}

func TestSSISRefusals(t *testing.T) {
	is := (&Server{}).IntegrationServices()
	p := is.FolderRef("f").ProjectRef("p")
	for name, write := range map[string]func(ctx context.Context) error{
		"no password": func(ctx context.Context) error { return errOnly(is.CreateCatalog(ctx, CreateSSISCatalogRequest{})) },
		"retention": func(ctx context.Context) error {
			return is.CatalogRef().Alter(ctx, SSISCatalogChanges{RetentionDays: new(0)})
		},
		"execute on folder": func(ctx context.Context) error {
			return is.FolderRef("f").ApplyPermission(ctx, VerbGrant, SSISExecute, "u")
		},
		"scope without id": func(ctx context.Context) error {
			return errOnly(p.Validate(ctx, SSISValidateRequest{Scope: SSISValidateReference}))
		},
		"id without scope": func(ctx context.Context) error { return errOnly(p.Validate(ctx, SSISValidateRequest{ReferenceID: 1})) },
		"empty project":    func(ctx context.Context) error { return errOnly(is.FolderRef("f").DeployProject(ctx, "p", nil)) },
		"bad run parameter": func(ctx context.Context) error {
			return errOnly(p.Execute(ctx, SSISExecuteRequest{Package: "k", Parameters: []SSISRunParameter{{Name: "n", DataType: "Int32", Value: "s3cr3t"}}}))
		},
	} {
		ctx, col := WithScript(context.Background())
		err := write(ctx)
		if !errors.Is(err, ErrInvalidRequest) || len(col.Statements()) != 0 {
			t.Errorf("%s: err %v, statements %q; want ErrInvalidRequest and none", name, err, col.Statements())
		}
		if err != nil && strings.Contains(err.Error(), "s3cr3t") {
			t.Errorf("%s: the error quotes the value: %v", name, err)
		}
	}
	linux := &Server{info: &ServerInfo{VersionMajor: 17, Platform: "Linux"}}
	if _, err := linux.IntegrationServices().Setup(context.Background()); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Setup on Linux: %v; want ErrUnsupported", err)
	}
}

func TestSSISLiteral(t *testing.T) {
	for _, c := range []struct{ dataType, text, want string }{
		{"String", "it's", "CAST(N'it''s' AS nvarchar(4000))"},
		{"Boolean", "True", "CAST(1 AS bit)"},
		{"Byte", "255", "CAST(255 AS tinyint)"},
		{"Byte", "256", ""},
		{"SByte", "-128", "CAST(-128 AS smallint)"},
		{"SByte", "200", ""},
		{"Int16", " 7 ", "CAST(7 AS smallint)"},
		{"Int32", "2147483648", ""},
		{"UInt32", "4294967295", "CAST(4294967295 AS bigint)"},
		{"UInt32", "-1", ""},
		{"UInt64", "9223372036854775808", ""},
		{"Int64", "-9223372036854775808", "CAST(-9223372036854775808 AS bigint)"},
		{"Int32", "1; DROP TABLE t", ""},
		{"Double", "1.5", "CAST(1.5e+00 AS float)"},
		{"Double", "NaN", ""},
		{"Double", "Inf", ""},
		{"Single", "0.1", "CAST(1e-01 AS real)"},
		{"Decimal", "-12.340", "CAST(N'-12.340' AS decimal(38, 3))"},
		{"Decimal", "0", "CAST(N'0' AS decimal(38, 0))"},
		{"Decimal", "1e5", ""},
		{"Decimal", "", ""},
		{"Decimal", "-", ""},
		{"DateTime", "2026-01-02", "CAST(N'2026-01-02T00:00:00.0000000' AS datetime2)"},
		{"DateTime", "2026-01-02 03:04:05.5", "CAST(N'2026-01-02T03:04:05.5000000' AS datetime2)"},
		{"DateTime", "02/01/2026", ""},
		{"Object", "x", ""},
		{"String", strings.Repeat("x", 4001), ""},
	} {
		got, err := ssisLiteral(c.dataType, c.text)
		if got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("ssisLiteral(%s, %.40q) = %q, %v; want %q", c.dataType, c.text, got, err, c.want)
		}
	}
}

// Every text a read produces must be one a write accepts.
func TestSSISTextRoundTrips(t *testing.T) {
	for _, c := range []struct {
		dataType string
		value    any
	}{
		{"Boolean", true}, {"Int32", int64(-5)}, {"Double", 1e300}, {"Double", 0.1}, {"Decimal", []byte("12.50")},
		{"DateTime", time.Date(2026, 1, 2, 3, 4, 5, 123456700, time.UTC)}, {"String", ""},
		{"Decimal", 1e-7}, {"Decimal", 1e20},
	} {
		text := ssisText(c.dataType, c.value)
		if text == nil {
			t.Fatalf("ssisText(%v) = nil", c.value)
		}
		if err := CheckSSISValue(c.dataType, *text); err != nil {
			t.Errorf("%s %v reads as %q, which cannot be written: %v", c.dataType, c.value, *text, err)
		}
	}
	if ssisText("String", nil) != nil {
		t.Error("ssisText(nil) is not nil")
	}
}

// The driver returns the real in a sql_variant as a float64.
func TestSSISFloatText(t *testing.T) {
	for _, c := range []struct {
		dataType string
		value    float64
		want     string
	}{
		{"Single", float64(float32(0.1)), "0.1"}, {"Double", 0.1, "0.1"}, {"Double", 1234567, "1234567"},
		{"Double", 0, "0"}, {"Double", -2.5e300, "-2.5e+300"}, {"Decimal", 1e-7, "0.0000001"},
	} {
		if got := *ssisText(c.dataType, c.value); got != c.want {
			t.Errorf("%s %v reads as %q, want %q", c.dataType, c.value, got, c.want)
		}
	}
}

// The catalog stores a type as its creator spelled it.
func TestSSISDataTypeSpelling(t *testing.T) {
	for name, want := range map[string]string{"int32": "Int32", "STRING": "String", "Boolean": "Boolean", "Object": "Object"} {
		if got := ssisDataType(name); got != want {
			t.Errorf("ssisDataType(%s) = %s, want %s", name, got, want)
		}
	}
}

func TestParseSSISProject(t *testing.T) {
	ispac, err := os.ReadFile("testdata/ssis/gosmo_fixture.ispac")
	if err != nil {
		t.Fatal(err)
	}
	p, err := ParseSSISProject(ispac)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "gosmo_fixture" || p.Version != "1.0.0" || p.ProtectionLevel != "DontSaveSensitive" || len(p.Parameters) != 5 || len(p.Packages) != 2 {
		t.Errorf("project = %+v", p)
	}
	if !p.Parameters[1].Sensitive || p.Parameters[0].Sensitive || p.Parameters[1].Name != "ApiKey" {
		t.Errorf("parameters = %+v; want ApiKey sensitive and Region not", p.Parameters)
	}
	fail := p.Packages[1]
	if fail.Name != "Fail.dtsx" || !fail.EntryPoint || len(fail.Parameters) != 1 || !fail.Parameters[0].Required {
		t.Errorf("second package = %+v", fail)
	}
	for name, content := range map[string][]byte{"empty": nil, "not a zip": []byte("hello"), "cut": ispac[:len(ispac)/2]} {
		if _, err := ParseSSISProject(content); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v; want ErrInvalidRequest", name, err)
		}
	}
}
