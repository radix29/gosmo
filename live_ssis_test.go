//go:build livedb

package gosmo

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"
)

// The Integration Services live tests need a Windows server with Integration
// Services installed. The catalog refuses a SQL login's writes, so the second
// one also needs a Windows sign-in: a DSN whose user is DOMAIN\name signs in
// with NTLM from any platform.

// TestLiveSSISCreateAndDropCatalog makes a catalog and drops it, so it runs
// only where there is none. The rest of the package's SSIS coverage is
// TestLiveSSISContent, which needs one to stay.
func TestLiveSSISCreateAndDropCatalog(t *testing.T) {
	skipSlowInShort(t)
	db, ctx, done := liveDBTimeout(t, 5*time.Minute)
	t.Cleanup(done)
	s, err := NewServer(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	is := s.IntegrationServices()
	st, err := is.Setup(ctx)
	if errors.Is(err, ErrUnsupported) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("setup: %+v", st)
	if st.CatalogExists || !st.BackupFileFound || !st.Sysadmin {
		t.Skip("needs Integration Services, no catalog and sysadmin")
	}
	if _, err := is.Catalog(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Catalog with none there: %v; want ErrNotFound", err)
	}

	// With CLR off and no leave to turn it on, nothing may be left behind.
	if !st.CLREnabled {
		var ce *SSISCreateError
		_, err := is.CreateCatalog(ctx, CreateSSISCatalogRequest{Password: "Gosmo-Live#1"})
		if !errors.As(err, &ce) || ce.Step != SSISStepCheck || len(ce.Left) != 0 {
			t.Fatalf("create without CLR: %v; want a refusal by the check", err)
		}
	}

	var steps []SSISCreateStep
	req := CreateSSISCatalogRequest{Password: "Gosmo-Live#1", EnableCLR: !st.CLREnabled, RunAtStartup: true,
		Progress: func(s SSISCreateStep) { steps = append(steps, s) }}
	dropped := false
	t.Cleanup(func() {
		if !dropped {
			_ = is.CatalogRef().Drop(context.Background())
		}
	})
	c, err := is.CreateCatalog(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if c.SchemaVersion == 0 || c.EncryptionAlgorithm != "AES_256" || c.RetentionDays != 365 || !slices.Equal(steps, SSISCreateSteps(req)) {
		t.Errorf("catalog %+v after steps %v", c, steps)
	}
	made := func() (n int) {
		t.Helper()
		if err := db.QueryRowContext(ctx, `SELECT
 (SELECT COUNT(*) FROM master.sys.procedures WHERE name = 'sp_ssis_startup')
 + (SELECT COUNT(*) FROM msdb.dbo.sysjobs WHERE name = 'SSIS Server Maintenance Job')
 + (SELECT COUNT(*) FROM sys.server_principals WHERE name = '##MS_SSISServerCleanupJobLogin##' AND is_disabled = 1)
 + (SELECT COUNT(*) FROM sys.trusted_assemblies WHERE description LIKE '%IntegrationServices.Server.dll')`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := made(); n != 4 {
		t.Errorf("%d of the 4 objects outside SSISDB are there", n)
	}
	if _, err := is.CreateCatalog(ctx, req); err == nil {
		t.Error("a second create succeeded")
	}
	if _, err := is.Catalog(ctx); err != nil {
		t.Errorf("the refused second create touched the first: %v", err)
	}
	if err := c.Drop(ctx); err != nil {
		t.Fatal(err)
	}
	dropped = true
	if n := made(); n != 0 {
		t.Errorf("%d objects outside SSISDB outlived the drop", n)
	}
	if a, err := is.Access(ctx); err != nil || a.Exists {
		t.Errorf("access after the drop: %+v, %v", a, err)
	}
}

func TestLiveSSISContent(t *testing.T) {
	skipSlowInShort(t)
	db, ctx, done := liveDBTimeout(t, 5*time.Minute)
	t.Cleanup(done)
	s, err := NewServer(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	is := s.IntegrationServices()
	a, err := is.Access(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !a.Exists || !a.Accessible {
		t.Skip("no Integration Services catalog here")
	}
	const folderName = "gosmo_live_o'ne"
	if a.SQLLogin {
		_, err := is.CreateFolder(ctx, CreateSSISFolderRequest{Name: folderName})
		if se, ok := AsSQLError(err); !ok || se.Number != 27123 {
			t.Errorf("a SQL login's write: %v; want Msg 27123", err)
		}
		t.Skip("the catalog refuses a SQL login's writes: use a Windows sign-in")
	}
	if !a.Admin {
		t.Skip("needs ssis_admin or sysadmin")
	}
	ispac, err := os.ReadFile("testdata/ssis/gosmo_fixture.ispac")
	if err != nil {
		t.Fatal(err)
	}
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}

	cat, err := is.Catalog(ctx)
	must("catalog", err)
	days := cat.RetentionDays
	must("set retention", cat.Alter(ctx, SSISCatalogChanges{RetentionDays: new(days%3650 + 1)}))
	cat, err = is.Catalog(ctx)
	must("catalog", err)
	if cat.RetentionDays != days%3650+1 {
		t.Errorf("retention %d; want %d", cat.RetentionDays, days%3650+1)
	}
	must("restore retention", cat.Alter(ctx, SSISCatalogChanges{RetentionDays: &days}))

	drop := func(name string) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		f := is.FolderRef(name)
		ps, _ := f.Projects(ctx)
		for _, p := range ps {
			_ = p.Drop(ctx)
		}
		es, _ := f.Environments(ctx)
		for _, e := range es {
			_ = e.Drop(ctx)
		}
		_ = f.Drop(ctx)
	}
	names := []string{folderName, folderName + "2"}
	for _, n := range names {
		drop(n)
		t.Cleanup(func() { drop(n) })
	}

	f, err := is.CreateFolder(ctx, CreateSSISFolderRequest{Name: folderName, Description: "first"})
	must("create folder", err)
	if f.FolderID == 0 || f.Description != "first" {
		t.Errorf("folder = %+v", f)
	}
	must("describe", f.SetDescription(ctx, "second"))
	must("rename", f.Rename(ctx, names[1]))
	must("rename back", f.Rename(ctx, names[0]))
	f, err = is.FolderByName(ctx, folderName)
	must("folder by name", err)
	if f.Description != "second" {
		t.Errorf("description %q", f.Description)
	}
	other, err := is.CreateFolder(ctx, CreateSSISFolderRequest{Name: names[1]})
	must("create second folder", err)
	if fs, err := is.Folders(ctx); err != nil || len(fs) < 2 {
		t.Errorf("folders: %d, %v", len(fs), err)
	}

	// Deploy, twice for a second version, and refuse a bad one with its reason.
	id, err := f.DeployProject(ctx, "gosmo_fixture", ispac)
	must("deploy", err)
	op, err := is.OperationByID(ctx, id)
	must("deploy operation", err)
	if op.Type != SSISOpDeployProject || op.Status != SSISStatusSucceeded {
		t.Errorf("deploy operation = %+v", op)
	}
	if id, err = f.DeployProject(ctx, "wrong_name", ispac); err == nil || id == 0 {
		t.Errorf("deploy under a wrong name: id %d, %v; want an error with its operation", id, err)
	} else if ms, merr := is.OperationRef(id).Messages(ctx, SSISMessageError); merr != nil || len(ms) == 0 {
		t.Errorf("messages of the failed deployment: %v, %v", ms, merr)
	} else {
		t.Logf("%v: %s", err, ms[0].Text)
	}
	_, err = f.DeployProject(ctx, "gosmo_fixture", ispac)
	must("deploy again", err)
	p, err := f.ProjectByName(ctx, "gosmo_fixture")
	must("project", err)
	if ps, err := is.Projects(ctx); err != nil || !slices.ContainsFunc(ps, func(x *SSISProject) bool { return x.ProjectID == p.ProjectID }) {
		t.Errorf("projects: %v", err)
	}
	vs, err := p.Versions(ctx)
	must("versions", err)
	if len(vs) != 2 || !vs[0].Current || vs[1].Current {
		t.Fatalf("versions = %+v", vs)
	}
	must("restore version", p.RestoreVersion(ctx, vs[1].LSN))
	if vs, _ = p.Versions(ctx); len(vs) != 2 || !vs[1].Current || vs[1].RestoredTime.IsZero() {
		t.Errorf("versions after restore = %+v", vs)
	}
	out, err := p.Export(ctx)
	must("export", err)
	if pf, err := ParseSSISProject(out); err != nil || pf.Name != "gosmo_fixture" || len(pf.Packages) != 2 {
		t.Errorf("exported project = %+v, %v", pf, err)
	}
	ks, err := p.Packages(ctx)
	must("packages", err)
	if len(ks) != 2 || ks[1].Name != "Wait.dtsx" || ks[1].Description != "Waits, then succeeds" || !ks[1].EntryPoint {
		t.Errorf("packages = %+v", ks)
	}
	catalogPackages, err := is.Packages(ctx)
	must("all packages", err)
	if !slices.ContainsFunc(catalogPackages, func(k *SSISPackage) bool {
		return k.Name == "Wait.dtsx" && k.Project().Name == p.Name && k.Project().Folder().Name == f.Name
	}) {
		t.Errorf("the catalog's packages miss this project's: %+v", catalogPackages)
	}

	// Environment, one variable of each type and every kind of change.
	e, err := f.CreateEnvironment(ctx, CreateSSISEnvironmentRequest{Name: "Prod", Description: "d"})
	must("create environment", err)
	values := map[string]string{"Boolean": "True", "Byte": "200", "DateTime": "2026-01-02 03:04:05", "Decimal": "12.50", "Double": "0.1",
		"Int16": "-3", "Int32": "5", "Int64": "-9223372036854775808", "SByte": "-3", "Single": "0.1", "String": "it's", "UInt32": "4294967295", "UInt64": "7"}
	for _, dt := range SSISDataTypes {
		must("add "+dt, e.AddVariable(ctx, SSISVariableSpec{Name: "v" + dt, DataType: dt, Value: values[dt], Description: dt}))
		must("add sensitive "+dt, e.AddVariable(ctx, SSISVariableSpec{Name: "s" + dt, DataType: dt, Value: values[dt], Sensitive: true}))
	}
	variable := func(name string) *SSISVariable {
		t.Helper()
		all, err := e.Variables(ctx)
		must("variables", err)
		for _, v := range all {
			if v.Name == name {
				return v
			}
		}
		t.Fatalf("no variable %s", name)
		return nil
	}
	all, err := e.Variables(ctx)
	must("variables", err)
	if len(all) != 2*len(SSISDataTypes) {
		t.Errorf("%d variables", len(all))
	}
	for _, v := range all {
		if v.Sensitive != (v.Value == nil) || v.Value != nil && *v.Value != values[v.DataType] {
			t.Errorf("%s %s sensitive %v reads %v; want %q", v.Name, v.DataType, v.Sensitive, v.Value, values[v.DataType])
		}
	}
	must("value", variable("vInt32").Alter(ctx, SSISVariableChanges{Value: new("1")}))
	must("type and value", variable("vString").Alter(ctx, SSISVariableChanges{DataType: new("Int32"), Value: new("77"), Name: new("Secs")}))
	if v := variable("Secs"); v.DataType != "Int32" || *v.Value != "77" || v.Description != "String" {
		t.Errorf("altered variable = %+v", v)
	}
	must("type alone", variable("vByte").Alter(ctx, SSISVariableChanges{DataType: new("Int64"), Description: new("x")}))
	if v := variable("vByte"); v.DataType != "Int64" || *v.Value != "200" || v.Description != "x" {
		t.Errorf("converted variable = %+v", v)
	}
	// A type comes back as SSISDataTypes spells it, and a Ref's alter keeps the
	// description only the server knows.
	must("add int32", e.AddVariable(ctx, SSISVariableSpec{Name: "lower", DataType: "int32", Value: "5", Description: "kept"}))
	if v := variable("lower"); v.DataType != "Int32" {
		t.Errorf("a variable created as int32 reads as %s", v.DataType)
	}
	must("alter a ref", e.VariableRef("lower").Alter(ctx, SSISVariableChanges{DataType: new("String"), Value: new("x")}))
	if v := variable("lower"); v.DataType != "String" || *v.Value != "x" || v.Description != "kept" {
		t.Errorf("variable altered through a ref = %+v", v)
	}
	// All or none: the impossible conversion must take the description back.
	must("a text", e.AddVariable(ctx, SSISVariableSpec{Name: "text", DataType: "String", Value: "abc", Description: "before"}))
	if err := variable("text").Alter(ctx, SSISVariableChanges{Description: new("after"), Name: new("sInt32")}); err == nil {
		t.Error("a rename onto another variable succeeded")
	}
	if v := variable("text"); v.Description != "before" {
		t.Errorf("a failed alter kept its description change: %+v", v)
	}
	must("protect", variable("text").Alter(ctx, SSISVariableChanges{Sensitive: new(true)}))
	if v := variable("text"); !v.Sensitive || v.Value != nil {
		t.Errorf("protected variable = %+v", v)
	}
	must("unprotect with a value", variable("text").Alter(ctx, SSISVariableChanges{Sensitive: new(false), Value: new("open")}))
	if v := variable("text"); v.Sensitive || *v.Value != "open" {
		t.Errorf("unprotected variable = %+v", v)
	}
	must("drop variable", variable("text").Drop(ctx))
	must("describe environment", e.SetDescription(ctx, "changed"))
	must("rename environment", e.Rename(ctx, "Prod2"))
	must("move environment", e.MoveTo(ctx, other.Name))
	if es, err := is.Environments(ctx); err != nil || !slices.ContainsFunc(es, func(x *SSISEnvironment) bool {
		return x.Folder().Name == other.Name && x.Name == "Prod2" && x.Description == "changed"
	}) {
		t.Errorf("environments after the move: %v", err)
	}
	must("move back", e.MoveTo(ctx, folderName))
	if _, err := f.EnvironmentByName(ctx, "Prod2"); err != nil {
		t.Error(err)
	}
	if es, err := f.Environments(ctx); err != nil || len(es) != 1 {
		t.Errorf("folder's environments: %d, %v", len(es), err)
	}

	// Parameters and references.
	param := func(pkg, name string) *SSISParameter {
		t.Helper()
		ps, err := p.Parameters(ctx)
		must("parameters", err)
		for _, r := range ps {
			if r.Package == pkg && r.Name == name {
				return r
			}
		}
		t.Fatalf("no parameter %s %s", pkg, name)
		return nil
	}
	if r := param("", "Since"); r.DesignDefault == nil || *r.DesignDefault != "2026-01-02 03:04:05" || r.ValueSet {
		t.Errorf("Since = %+v", r)
	}
	must("set project parameter", param("", "Batch").SetValue(ctx, "9"))
	must("set sensitive parameter", param("", "ApiKey").SetValue(ctx, "k"))
	if r := param("", "ApiKey"); !r.ValueSet || r.Value != nil {
		t.Errorf("ApiKey = %+v", r)
	}
	if r := param("", "Batch"); !r.ValueSet || *r.Value != "9" {
		t.Errorf("Batch = %+v", r)
	}
	must("clear", param("", "Batch").ClearValue(ctx))
	if r := param("", "Batch"); r.ValueSet || r.Value != nil {
		t.Errorf("cleared Batch = %+v", r)
	}
	must("set variable", param("Wait.dtsx", "Seconds").SetVariable(ctx, "vInt32"))
	if r := param("Wait.dtsx", "Seconds"); r.Variable != "vInt32" {
		t.Errorf("Seconds = %+v", r)
	}
	refID, err := p.AddReference(ctx, "", "Prod2")
	must("relative reference", err)
	absID, err := p.AddReference(ctx, folderName, "Prod2")
	must("absolute reference", err)
	refs, err := p.References(ctx)
	must("references", err)
	if len(refs) != 2 || refs[0].ReferenceID != refID || refs[0].Folder != "" || refs[1].Folder != folderName {
		t.Errorf("references = %+v; want %d relative then %d", refs, refID, absID)
	}
	must("drop reference", p.ReferenceRef(absID).Drop(ctx))

	// Permissions, to public: every catalog has it.
	for _, o := range []struct {
		name  string
		apply func(context.Context, PermissionVerb, SSISPermission, string) error
		list  func(context.Context) ([]SSISPermissionEntry, error)
		right func(context.Context) (SSISRights, error)
	}{
		{"folder", f.ApplyPermission,
			func(ctx context.Context) ([]SSISPermissionEntry, error) { return f.Permissions(ctx) },
			func(ctx context.Context) (SSISRights, error) { return f.Rights(ctx) }},
		{"project", p.ApplyPermission,
			func(ctx context.Context) ([]SSISPermissionEntry, error) { return p.Permissions(ctx) },
			func(ctx context.Context) (SSISRights, error) { return p.Rights(ctx) }},
		{"environment", e.ApplyPermission,
			func(ctx context.Context) ([]SSISPermissionEntry, error) { return e.Permissions(ctx) },
			func(ctx context.Context) (SSISRights, error) { return e.Rights(ctx) }},
	} {
		of := func() (SSISPermissionEntry, bool) {
			ps, err := o.list(ctx)
			must(o.name+" permissions", err)
			i := slices.IndexFunc(ps, func(x SSISPermissionEntry) bool { return x.Principal == "public" && x.Permission == SSISModify })
			if i < 0 {
				return SSISPermissionEntry{}, false
			}
			return ps[i], true
		}
		must("grant on "+o.name, o.apply(ctx, VerbGrant, SSISModify, "public"))
		if x, ok := of(); !ok || x.Deny {
			t.Errorf("%s after grant: %+v %v", o.name, x, ok)
		}
		must("deny on "+o.name, o.apply(ctx, VerbDeny, SSISModify, "public"))
		if x, ok := of(); !ok || !x.Deny {
			t.Errorf("%s after deny: %+v %v", o.name, x, ok)
		}
		must("revoke on "+o.name, o.apply(ctx, VerbRevoke, SSISModify, "public"))
		if x, ok := of(); ok {
			t.Errorf("%s after revoke: %+v", o.name, x)
		}
		if r, err := o.right(ctx); err != nil || !r.Modify {
			t.Errorf("%s rights: %+v, %v", o.name, r, err)
		}
	}

	// Run: with the environment's value, waited for; one that fails; one
	// stopped; one refused before it starts.
	id, err = p.Execute(ctx, SSISExecuteRequest{Package: "Wait.dtsx", ReferenceID: refID, LoggingLevel: new(SSISLoggingVerbose), Wait: true,
		Parameters: []SSISRunParameter{{Project: true, Name: "Batch", DataType: "Int32", Value: "3"}}})
	must("execute", err)
	x, err := is.ExecutionByID(ctx, id)
	must("execution", err)
	if x.Status != SSISStatusSucceeded || x.Environment != "Prod2" || x.Package != "Wait.dtsx" || x.EndTime.IsZero() {
		t.Errorf("execution = %+v", x)
	}
	stats, err := x.ExecutableStatistics(ctx)
	must("statistics", err)
	if !slices.ContainsFunc(stats, func(s SSISExecutableStatistic) bool { return s.Name == "Pause" && s.Duration > 500*time.Millisecond }) {
		t.Errorf("statistics = %+v; want Pause to have waited", stats)
	}
	vals, err := x.Parameters(ctx)
	must("run parameters", err)
	if !slices.ContainsFunc(vals, func(v SSISExecutionParameter) bool { return v.Name == "Seconds" && v.Value != nil && *v.Value == "1" }) {
		t.Errorf("run parameters = %+v; want Seconds 1 from the environment", vals)
	}
	// The rest start together: each spends seconds in a process of its own.
	failID, err := p.Execute(ctx, SSISExecuteRequest{Package: "Fail.dtsx", Parameters: []SSISRunParameter{{Name: "ExitCode", DataType: "Int32", Value: "1"}}})
	must("execute the failing package", err)
	longID, err := p.Execute(ctx, SSISExecuteRequest{Package: "Wait.dtsx", Parameters: []SSISRunParameter{{Name: "Seconds", DataType: "Int32", Value: "60"}}})
	must("execute a long run", err)
	val1, err := p.Validate(ctx, SSISValidateRequest{Package: "Wait.dtsx", Scope: SSISValidateReference, ReferenceID: refID})
	must("validate", err)
	val2, err := p.Validate(ctx, SSISValidateRequest{})
	must("validate project", err)
	if id, err := p.Execute(ctx, SSISExecuteRequest{Package: "Fail.dtsx"}); err == nil {
		t.Errorf("a run without its required parameter started: %d", id)
	}
	o := waitSSIS(t, ctx, is, longID, func(s SSISStatus) bool { return s == SSISStatusRunning })
	must("stop", o.Stop(ctx))
	if o = waitSSIS(t, ctx, is, longID, SSISStatus.Finished); o.Status != SSISStatusCanceled || o.StoppedBy == "" {
		t.Errorf("stopped run = %+v", o)
	}
	if o := waitSSIS(t, ctx, is, failID, SSISStatus.Finished); o.Status != SSISStatusFailed {
		t.Errorf("failing run = %+v", o)
	}
	if ms, err := is.OperationRef(failID).Messages(ctx); err != nil || len(ms) < 3 {
		t.Errorf("messages of the failed run: %d, %v", len(ms), err)
	} else if rest, err := is.OperationRef(failID).MessagesAfter(ctx, ms[1].ID); err != nil || !slices.Equal(rest, ms[2:]) {
		t.Errorf("after the second of %d messages: %d, %v", len(ms), len(rest), err)
	} else if last, err := is.OperationRef(failID).LatestMessages(ctx, 2); err != nil || !slices.Equal(last, ms[len(ms)-2:]) {
		t.Errorf("the newest 2 of %d messages: %+v, %v", len(ms), last, err)
	}
	if ms, err := is.OperationRef(failID).Messages(ctx, SSISMessageError); err != nil || len(ms) == 0 || ms[0].Package != "Fail.dtsx" {
		t.Errorf("its errors = %+v, %v", ms, err)
	}
	waitSSIS(t, ctx, is, val1, SSISStatus.Finished)
	waitSSIS(t, ctx, is, val2, SSISStatus.Finished)
	since := SSISOperationFilter{Since: time.Now().Add(-time.Hour), Folder: folderName, Project: "gosmo_fixture", Limit: 2}
	if v, err := is.Validations(ctx, since); err != nil || len(v) != 2 || v[0].Object != "gosmo_fixture" || v[1].Object != "Wait.dtsx" {
		t.Errorf("validations = %+v, %v", v, err)
	}
	if v, err := is.Executions(ctx, since); err != nil || len(v) != 2 || v[1].Status != SSISStatusCanceled {
		t.Errorf("executions = %+v, %v", v, err)
	}
	if v, err := is.Operations(ctx, SSISOperationFilter{Types: []SSISOperationType{SSISOpDeployProject}, Statuses: []SSISStatus{SSISStatusFailed}, Limit: 1}); err != nil || len(v) != 1 {
		t.Errorf("failed deployments = %+v, %v", v, err)
	}

	must("move project", p.MoveTo(ctx, other.Name))
	if _, err := other.ProjectByName(ctx, "gosmo_fixture"); err != nil {
		t.Error(err)
	}
	if err := other.Drop(ctx); err == nil {
		t.Error("a folder that is not empty was dropped")
	}
	must("drop project", p.Drop(ctx))
	must("drop environment", e.Drop(ctx))
	must("drop folder", other.Drop(ctx))
}

func waitSSIS(t *testing.T, ctx context.Context, is IntegrationServices, id int64, done func(SSISStatus) bool) *SSISOperation {
	t.Helper()
	for range 60 {
		o, err := is.OperationByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if done(o.Status) {
			return o
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("operation %d did not get there in a minute", id)
	return nil
}
