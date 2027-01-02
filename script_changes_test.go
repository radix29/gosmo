package gosmo

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// Every exported write must work under WithScript. A caller builds a write the
// same way whether it runs or scripts it — only the context differs — so each
// write must then:
//
//   - succeed and capture at least one statement, from handles alone;
//   - send nothing, so a script can be made for a login that may not run it.
//     A write that reads to decide what to write (scriptReads) may send its
//     reads, and nothing it captured;
//   - leave its receiver as it was (setIfApplied);
//   - for a create, return a handle naming what it created (createdObject).
//
// The writes come from the source (scriptableWrites), so one added later is
// tested without being listed: its receiver is the family's Ref handle
// (scriptHandles) and its arguments plain values (scriptArg). One needing more
// than that fails until scriptChangeArgs has its arguments. The statements
// themselves are pinned whole in the script_*_write_test.go files.

// scriptableWrites is every exported function and method that hands a
// statement to the driver other than through a read helper, which retries and
// so carries no write (TestNoWriteGoesThroughARetryingRead).
func scriptableWrites(p *packageSource) []string {
	return p.exportedAPI(p.reaching([]string{sendsSQL}, readChokepoints))
}

// notScripted names the functions scriptableWrites finds that have no script,
// with why.
var notScripted = map[string]string{
	"AcquireConn":                       "hands the caller a connection",
	"PinnedConn.Release":                "gives AcquireConn's connection back",
	"StartPlanCapture":                  "SET SHOWPLAN_XML or STATISTICS XML on the caller's connection",
	"Database.EstimatedPlan":            "returns the plan of the caller's own SQL",
	"Database.ActualPlan":               "returns the plan of the caller's own SQL",
	"Server.EffectiveServerPermissions": "a read, on a session of its own for EXECUTE AS",
	"Database.BulkInsert":               "refused: its rows are a TDS stream, not T-SQL",
	"Database.PrepareBulkInsert":        "refused as BulkInsert is",
	"BulkLoader.Load":                   "refused as BulkInsert is",
	"BulkInsertOn":                      "refused as BulkInsert is",
	"ExecMessages":                      "on a session of InSession, which refuses",
	"Database.InSession":                "refused: hands the caller a connection",
	"Sequence.NextValue":                "returns the value it takes, which only the server has",
}

// scriptChangeArgs is the arguments after the context of each write the plain
// ones do not suit.
func scriptChangeArgs(t *testing.T) map[string][]any {
	policy := parsePolicyTestFile(t, policyTestFile(t, "server"))
	condition := policy.Conditions[0]
	signer := Signer{Kind: SignerCertificate, Name: "c"}
	byCert := SymmetricKeyEncryptor{Kind: SymmetricKeyByCertificate, Name: "c"}
	open := SymmetricKeyDecryptor{Kind: SymmetricKeyByCertificate, Name: "c"}
	index := CreateIndexRequest{Name: "n", KeyColumns: []IndexColumnDef{{Name: "a"}}}
	statistic := CreateStatisticRequest{Name: "n", Columns: []string{"a"}}
	column := ColumnDefinition{Name: "a", DataType: DataTypeInt}
	schedule := CreateScheduleRequest{Name: "n", FreqType: FreqDaily, FreqInterval: 1}
	step := JobStepDefinition{Name: "n", Command: "SELECT 1"}
	replica := AvailabilityReplicaSpec{ServerName: "r", EndpointURL: "tcp://r:5022"}
	listenerIP := AvailabilityListenerIPSpec{IPAddress: "10.0.0.9", SubnetMask: "255.255.255.0"}
	audit := ServerAuditDefinition{Name: "n", Type: AuditToSecurityLog}
	auditAction := []DatabaseAuditAction{{ActionName: "SELECT", ClassDesc: "OBJECT_OR_COLUMN", SchemaName: "dbo", ObjectName: "t", Principal: "public"}}
	session := EventSessionDefinition{Name: "n", Events: []SessionEvent{{Package: "sqlserver", Name: "rpc_completed"}}}
	keyValue := ColumnEncryptionKeyValue{MasterKeyName: "m", EncryptionAlgorithm: "RSA_OAEP", EncryptedValue: []byte{1}}
	disk := DiskTarget(`C:\b.bak`)

	return map[string][]any{
		"Alert.Alter":                                          {AlertChanges{Severity: new(16)}},
		"AvailabilityGroup.AddListener":                        {AvailabilityListenerSpec{DNSName: "l", Port: 1433, IPAddresses: []AvailabilityListenerIPSpec{listenerIP}}},
		"AvailabilityGroup.AddListenerIP":                      {"l", listenerIP},
		"AvailabilityGroup.AddReplica":                         {replica},
		"AvailabilityGroup.SetAutomatedBackupPreference":       {BackupPreferPrimary},
		"AvailabilityGroup.SetHealthCheckTimeout":              {30000},
		"AvailabilityReplica.SetAvailabilityMode":              {AvailabilitySynchronousCommit},
		"AvailabilityReplica.SetFailoverMode":                  {FailoverManual},
		"AvailabilityReplica.SetPrimaryRoleAllowConnections":   {AllowConnectionsAll},
		"AvailabilityReplica.SetSecondaryRoleAllowConnections": {AllowConnectionsAll},
		"AvailabilityReplica.SetSeedingMode":                   {SeedingManual},
		"AvailabilityReplica.SetSessionTimeout":                {10},
		"BrokerQueue.Alter":                                    {QueueChanges{Status: new(true)}},
		"Certificate.Backup":                                   {CertificateBackupSpec{File: `C:\c.cer`}},
		"ColumnEncryptionKey.AddValue":                         {keyValue},
		"Credential.Alter":                                     {CredentialOptions{Identity: "i", Secret: new(scriptTestSecret)}},
		"IntegrationServices.CreateCatalog":                    {CreateSSISCatalogRequest{Password: scriptTestSecret, EnableCLR: true, RunAtStartup: true}},
		"IntegrationServices.CreateFolder":                     {CreateSSISFolderRequest{Name: "n", Description: "d"}},
		"SSISCatalog.Alter":                                    {SSISCatalogChanges{RetentionDays: new(30), EncryptionAlgorithm: new("AES_128")}},
		"SSISEnvironment.AddVariable":                          {SSISVariableSpec{Name: "n", DataType: "String", Sensitive: true, Value: scriptTestSecret}},
		"SSISEnvironment.ApplyPermission":                      {VerbGrant, SSISRead, "u"},
		"SSISFolder.ApplyPermission":                           {VerbGrant, SSISRead, "u"},
		"SSISFolder.CreateEnvironment":                         {CreateSSISEnvironmentRequest{Name: "n"}},
		"SSISProject.ApplyPermission":                          {VerbGrant, SSISRead, "u"},
		"SSISProject.Execute":                                  {SSISExecuteRequest{Package: "p.dtsx", Parameters: []SSISRunParameter{{Name: "n", DataType: "String", Sensitive: true, Value: scriptTestSecret}}}},
		"SSISVariable.Alter":                                   {SSISVariableChanges{Name: new("n"), DataType: new("String"), Sensitive: new(true), Value: new(scriptTestSecret)}},
		"Database.AddFile":                                     {DatabaseFileSpec{Name: "n", Path: `C:\n.ndf`}},
		"Database.ApplyPermission":                             {VerbGrant, Securable{Class: SecurableSchema, Name: "dbo"}, SecurableSchema.Permission("SELECT"), "u", PermissionOptions{}},
		"Database.CreateApplicationRole":                       {CreateApplicationRoleRequest{Name: "n", Password: scriptTestSecret}},
		"Database.CreateAsymmetricKey":                         {CreateAsymmetricKeyRequest{Name: "n", Algorithm: AsymmetricKeyRSA2048}},
		"Database.CreateCertificate":                           {CreateCertificateRequest{Name: "n", Subject: "s"}},
		"Database.CreateColumnEncryptionKey":                   {CreateColumnEncryptionKeyRequest{Name: "n", Values: []ColumnEncryptionKeyValue{keyValue}}},
		"Database.CreateColumnMasterKey":                       {CreateColumnMasterKeyRequest{Name: "n", KeyStoreProvider: "p", KeyPath: "k"}},
		"Database.CreateDatabaseAuditSpecification":            {CreateDatabaseAuditSpecificationRequest{Name: "n", AuditName: "a", Actions: auditAction}},
		"Database.CreateDatabaseScopedCredential":              {CreateDatabaseScopedCredentialRequest{Name: "n", Identity: "i", Secret: scriptTestSecret}},
		"Database.CreateExternalDataSource":                    {CreateExternalDataSourceRequest{Name: "n", Location: "https://a.blob.core.windows.net/c"}},
		"Database.CreateMasterKey":                             {CreateMasterKeyRequest{Password: scriptTestSecret}},
		"Database.CreatePartitionFunction":                     {CreatePartitionFunctionRequest{Name: "n", InputType: DataTypeInt, Boundaries: []string{"1"}}},
		"Database.CreatePartitionScheme":                       {CreatePartitionSchemeRequest{Name: "n", Function: "f", FileGroups: []string{"PRIMARY"}}},
		"Database.CreateRole":                                  {CreateRoleRequest{Name: "n"}},
		"Database.CreateSchema":                                {CreateSchemaRequest{Name: "n"}},
		"Database.CreateSequence":                              {CreateSequenceRequest{Schema: "dbo", Name: "n"}},
		"Database.CreateStoredProcedure":                       {CreateStoredProcedureRequest{Schema: "dbo", Name: "n", Body: "CREATE PROCEDURE dbo.n AS SELECT 1"}},
		"Database.CreateSymmetricKey":                          {CreateSymmetricKeyRequest{Name: "n", Algorithm: SymmetricKeyAES256, Encryptions: []SymmetricKeyEncryptor{byCert}}},
		"Database.CreateSynonym":                               {CreateSynonymRequest{Schema: "dbo", Name: "n", BaseObject: "dbo.t"}},
		"Database.CreateTable":                                 {CreateTableRequest{Schema: "dbo", Name: "n", Columns: []ColumnDefinition{column}}},
		"Database.CreateUser":                                  {CreateUserRequest{Name: "n", Login: "l"}},
		"Database.EnsureMasterKey":                             {scriptTestSecret},
		"Database.SetDatabaseOption":                           {DBOptAutoClose, "ON", TerminationNone},
		"Database.SetRecoveryModel":                            {RecoveryModelSimple},
		"Database.SetUserAccess":                               {UserAccessRestricted},
		"DatabaseAuditSpecification.AddActions":                {[]string(nil), auditAction},
		"DatabaseAuditSpecification.DropActions":               {[]string(nil), auditAction},
		"DatabaseFileInfo.Alter":                               {DatabaseFileChanges{NewName: "n"}},
		"DatabaseScopedCredential.Alter":                       {CredentialOptions{Identity: "i", Secret: new(scriptTestSecret)}},
		"Endpoint.SetState":                                    {EndpointStarted},
		"EventSession.AddTarget":                               {SessionTarget{Package: "package0", Name: "ring_buffer"}},
		"EventSession.Alter":                                   {session},
		"ExternalResourcePool.Alter":                           {ExternalResourcePoolOptions{MaxCPUPercent: new(50)}},
		"FullTextIndex.SetChangeTracking":                      {FullTextChangeTrackingManual},
		"FullTextIndex.StartPopulation":                        {FullTextPopulationFull},
		"Index.SetOptions":                                     {IndexSetOptions{AllowRowLocks: new(true)}},
		"Job.AddSchedule":                                      {schedule},
		"Job.AddStep":                                          {step},
		"Job.Alter":                                            {JobChanges{Description: new("d")}},
		"Job.AttachSchedule":                                   {&Schedule{ID: 1, Name: "s"}},
		"Job.DetachSchedule":                                   {&Schedule{ID: 1, Name: "s"}},
		"Job.InsertStep":                                       {step, 1},
		"Job.MoveStep":                                         {1, 2},
		"Job.ReorderSteps":                                     {reverseOrder},
		"Job.ReorderStepsFrom":                                 {[]*JobStep{{StepID: 1, Name: "a"}, {StepID: 2, Name: "b"}}, reverseOrder},
		"JobStep.Alter":                                        {step},
		"JobStep.Redefine":                                     {step},
		"Login.ChangePassword":                                 {scriptTestSecret, ChangePasswordOptions{}},
		"Login.MapToDatabase":                                  {"Sales", "u", ""},
		"Login.UnmapFromDatabase":                              {"Sales"},
		"Mail.CreateAccount":                                   {CreateMailAccountRequest{Name: "n", EmailAddress: "a@b.c", ServerName: "smtp"}},
		"Mail.CreateProfile":                                   {CreateMailProfileRequest{Name: "n"}},
		"Mail.Send":                                            {MailMessage{To: "a@b.c", Subject: "s", Body: "b"}},
		"Mail.SetConfiguration":                                {MailConfigurationChanges{MaxFileSize: new(1000)}},
		"MailAccount.Alter":                                    {MailAccountChanges{Description: new("d")}},
		"MailProfile.Alter":                                    {MailProfileChanges{Description: new("d")}},
		"MasterKey.AddEncryption":                              {MasterKeyEncryptor{Password: scriptTestSecret}, ""},
		"MasterKey.DropEncryption":                             {MasterKeyEncryptor{Password: scriptTestSecret}, ""},
		"Operator.Alter":                                       {OperatorChanges{EmailAddress: new("a@b.c")}},
		"PartitionFunction.MergeRange":                         {"1"},
		"PartitionFunction.SplitRange":                         {"1"},
		"Policies.CreateCategory":                              {CreatePolicyCategoryRequest{Name: "n"}},
		"Policies.CreateCondition":                             {condition},
		"Policies.CreatePolicy":                                {policy.Policy},
		"Policies.ImportPolicy":                                {policy, PolicyImportOptions{}},
		"Policies.SetConfiguration":                            {PolicyConfigurationChanges{Enabled: new(true)}},
		"Policy.Alter":                                         {PolicyChanges{Description: new("d")}},
		"PolicyCondition.Alter":                                {PolicyConditionChanges{Description: new("d")}},
		"QueryStore.SetOptions":                                {QueryStoreOptions{DesiredState: QueryStoreReadWrite, CaptureMode: QueryStoreCaptureAuto, SizeCleanupMode: QueryStoreCleanupAuto, WaitStatsCaptureMode: QueryStoreWaitStatsOn, IntervalMinutes: 60, FlushIntervalSec: 900, StaleThresholdDays: 30, MaxStorageMB: 100}},
		"ResourcePool.Alter":                                   {ResourcePoolOptions{MaxCPUPercent: new(50)}},
		"Route.Alter":                                          {RouteChanges{Address: new("LOCAL")}},
		"Schedule.Alter":                                       {ScheduleChanges{Enabled: new(true)}},
		"Sequence.Alter":                                       {SequenceChanges{Increment: "2"}},
		"Sequence.Restart":                                     {"1"},
		"Server.ApplyPermission":                               {VerbGrant, Securable{Class: SecurableServer}, SecurableServer.Permission("VIEW SERVER STATE"), "l", PermissionOptions{}},
		"Server.AttachDatabase":                                {AttachDatabaseRequest{Name: "n", Files: []string{`C:\n.mdf`}}},
		"Server.Backup":                                        {BackupOptions{Database: "d", Devices: []BackupTarget{disk}}},
		"Server.CreateAlert":                                   {CreateAlertRequest{Name: "n", Severity: 16}},
		"Server.CreateAvailabilityGroup":                       {CreateAvailabilityGroupRequest{Name: "n", Replicas: []AvailabilityReplicaSpec{replica}}},
		"Server.CreateBackupDevice":                            {CreateBackupDeviceRequest{Name: "n", Type: BackupDeviceDisk, PhysicalName: `C:\n.bak`}},
		"Server.CreateCategory":                                {CreateCategoryRequest{Class: CategoryClassJob, Name: "n"}},
		"Server.CreateCredential":                              {CreateCredentialRequest{Name: "n", Identity: "i", Secret: scriptTestSecret}},
		"Server.CreateDatabase":                                {CreateDatabaseRequest{Name: "n"}},
		"Server.CreateDatabaseMirroringEndpoint":               {CreateDatabaseMirroringEndpointRequest{Name: "n", Port: 5022}},
		"Server.CreateDatabaseSnapshot":                        {CreateDatabaseSnapshotRequest{Name: "n", SourceDatabase: "d", Files: []SnapshotFileSpec{{LogicalName: "d", FileName: `C:\d.ss`}}}},
		"Server.CreateExternalResourcePool":                    {CreateExternalResourcePoolRequest{Name: "n"}},
		"Server.CreateJob":                                     {CreateJobRequest{Name: "n"}},
		"Server.CreateLogin":                                   {CreateLoginRequest{Name: "n", Password: scriptTestSecret}},
		"Server.CreateOperator":                                {CreateOperatorRequest{Name: "n"}},
		"Server.CreateResourcePool":                            {CreateResourcePoolRequest{Name: "n"}},
		"Server.CreateSchedule":                                {schedule},
		"Server.CreateServerAudit":                             {audit},
		"Server.CreateServerAuditSpecification":                {CreateServerAuditSpecificationRequest{Name: "n", AuditName: "a", ActionGroups: []string{"FAILED_LOGIN_GROUP"}}},
		"Server.CreateServerRole":                              {CreateServerRoleRequest{Name: "n"}},
		"Server.CreateWorkloadGroup":                           {CreateWorkloadGroupRequest{Name: "n"}},
		"Server.InTransaction": {func(ctx context.Context) error {
			_, err := (&Server{}).exec(ctx, "SELECT 1")
			return err
		}},
		"Server.Restore":                    {RestoreOptions{Database: "d", Devices: []BackupTarget{disk}}},
		"Server.SetAgentMailSettings":       {AgentMailChanges{Enabled: new(true)}},
		"Server.VerifyBackup":               {VerifyOptions{}, disk},
		"ServerAudit.Alter":                 {audit},
		"StoredProcedure.AddSignature":      {signer, PlainSignature},
		"StoredProcedure.DropSignature":     {signer, PlainSignature},
		"SymmetricKey.AddEncryption":        {byCert, open},
		"SymmetricKey.DropEncryption":       {byCert, open},
		"Table.AlterColumn":                 {column},
		"Table.CreateFullTextIndex":         {CreateFullTextIndexRequest{Columns: []FullTextIndexColumnSpec{{Name: "a"}}, KeyIndex: "pk"}},
		"Table.CreateIndex":                 {index},
		"Table.CreateStatistic":             {statistic},
		"Trigger.AddSignature":              {signer, PlainSignature},
		"Trigger.DropSignature":             {signer, PlainSignature},
		"UserDefinedFunction.AddSignature":  {signer, PlainSignature},
		"UserDefinedFunction.DropSignature": {signer, PlainSignature},
		"View.CreateIndex":                  {index},
		"View.CreateStatistic":              {statistic},
		"WorkloadGroup.Alter":               {WorkloadGroupOptions{MaxDOP: new(2)}},
		"XEvents.CreateSession":             {session},
	}
}

// scriptTestSecret stands for every password and secret in scriptChangeArgs,
// so a capture holding one is found.
const scriptTestSecret = "s3cr3t!Passw0rd"

// scriptReads names the writes that read the server to decide what to write,
// under WithScript too, → a Server answering those reads.
var scriptReads = map[string]func(*testing.T) *Server{
	"Database.EnsureMasterKey":                mapServer,
	"DatabaseAuditSpecification.AddActions":   scriptStateServer,
	"DatabaseAuditSpecification.DropActions":  scriptStateServer,
	"DatabaseAuditSpecification.Drop":         scriptStateServer,
	"DatabaseAuditSpecification.SetAudit":     scriptStateServer,
	"DatabaseAuditSpecification.WithDisabled": scriptStateServer,
	"EventSession.Alter": func(t *testing.T) *Server {
		return policyServer(t, eventSessionRows(false)...)
	},
	"Job.MoveStep":         scriptStepsServer,
	"Job.ReorderSteps":     scriptStepsServer,
	"Job.ReorderStepsFrom": scriptStepsServer,
	"Login.MapToDatabase":  mapServer,
	"Login.UnmapFromDatabase": func(t *testing.T) *Server {
		s := mapServer(t)
		mapLog.sids["h"] = mapTestSID
		mapLog.mappings["Sales"] = [][]driver.Value{{"Sales", int64(5), "u", "dbo", nil}}
		return s
	},
	"MailProfile.SetAccounts":                   func(t *testing.T) *Server { return captureServer(t, 17) },
	"Policies.CreatePolicy":                     func(t *testing.T) *Server { return captureServer(t, 17) },
	"Policies.ImportPolicy":                     func(t *testing.T) *Server { return captureServer(t, 17) },
	"ServerAudit.Alter":                         scriptStateServer,
	"ServerAudit.Drop":                          scriptStateServer,
	"ServerAudit.Rename":                        scriptStateServer,
	"ServerAudit.WithDisabled":                  scriptStateServer,
	"ServerAuditSpecification.AddActionGroups":  scriptStateServer,
	"ServerAuditSpecification.Drop":             scriptStateServer,
	"ServerAuditSpecification.DropActionGroups": scriptStateServer,
	"ServerAuditSpecification.SetAudit":         scriptStateServer,
	"ServerAuditSpecification.WithDisabled":     scriptStateServer,
	"Table.AlterColumn":                         func(t *testing.T) *Server { return policyServer(t, columnAttrsRow(nil, false, nil)) },
	"Trigger.SetEnabled": func(t *testing.T) *Server {
		return policyServer(t, cannedRow{match: "FROM   sys.triggers tr", cols: []string{"name"}, row: []driver.Value{"t"}})
	},
}

// scriptStateServer has every audit and audit specification switched on.
func scriptStateServer(t *testing.T) *Server {
	return policyServer(t, cannedRow{match: "SELECT is_state_enabled", cols: []string{"is_state_enabled"}, row: []driver.Value{true}})
}

// scriptStepsServer has a job of three steps.
func scriptStepsServer(t *testing.T) *Server {
	s := captureJob(t, plainSteps(3)...).server
	s.info = &ServerInfo{VersionMajor: 17}
	captured.canned = append(captured.canned, cannedRow{match: "SELECT CONVERT(varchar(36), job_id)", cols: []string{"id"}, row: []driver.Value{"job-id"}})
	return s
}

// scriptHandles is a handle of each type a write is declared on, by type name:
// every one the Ref methods and facets reach from s, and the types with no Ref
// or whose Ref lacks what a write needs. The names are "h", so that no
// scriptArg is one of them.
func scriptHandles(s *Server) map[string]reflect.Value {
	d := s.DatabaseRef("h")
	out := map[string]reflect.Value{}
	for _, h := range []any{
		s,
		&AvailabilityReplica{server: s, GroupName: "h", ReplicaServerName: "h"},
		&Category{server: s, Class: CategoryClassJob, Name: "h"},
		&DatabaseMirroringEndpoint{server: s, Name: "h"},
		&DatabaseSnapshot{server: s, Name: "h", SourceDatabase: "h"},
		&Endpoint{server: s, EndpointID: 65536, Name: "h"},
		&JobStep{job: s.JobRef("h"), StepID: 1, Name: "h"},
		&SecurityPolicy{db: d, Schema: "h", Name: "h"},
		&SSISParameter{project: s.IntegrationServices().FolderRef("h").ProjectRef("h"), Name: "h", DataType: "String"},
		&Index{table: d.TableRef("h", "h"), Name: "h", Type: IndexTypeNonClustered,
			KeyColumns: []IndexColumn{{Name: "a"}}, DataSpace: DataSpace{Name: "PRIMARY"}},
	} {
		v := reflect.ValueOf(h)
		out[v.Type().Elem().Name()] = v
	}
	for queue := slices.Collect(maps.Values(out)); len(queue) > 0; queue = queue[1:] {
		for m, method := range queue[0].Methods() {
			mt := method.Type()
			if mt.NumOut() != 1 || !strings.HasSuffix(m.Name, "Ref") && (mt.NumIn() != 0 || !isFacet(mt.Out(0))) {
				continue
			}
			var args []reflect.Value
			for in := range mt.Ins() {
				arg := scriptArg(in) // a step's number
				if in.Kind() == reflect.String {
					arg = reflect.ValueOf("h").Convert(in)
				}
				args = append(args, arg)
			}
			h := method.Call(args)[0]
			name := reflect.Indirect(h).Type().Name()
			if _, ok := out[name]; !ok {
				out[name] = h
				queue = append(queue, h)
			}
		}
	}
	return out
}

// isFacet reports whether t is a feature's facet (CLAUDE.md § Conventions): a
// struct value with methods, holding only its parent.
func isFacet(t reflect.Type) bool {
	return t.Kind() == reflect.Struct && t.PkgPath() == sourcePath && t.NumMethod() > 0 && t.NumField() <= 2 &&
		t.Field(0).Type.Kind() == reflect.Pointer
}

// scriptArg is a plain value of t: a name, a number, true, one of an element,
// a function returning nil, and a struct's zero.
func scriptArg(t reflect.Type) reflect.Value {
	v := reflect.New(t).Elem()
	switch t.Kind() {
	case reflect.String:
		v.SetString("x")
	case reflect.Int, reflect.Int64:
		v.SetInt(1)
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Slice:
		v = reflect.Append(v, scriptArg(t.Elem()))
	case reflect.Func:
		v = reflect.MakeFunc(t, func([]reflect.Value) []reflect.Value {
			var out []reflect.Value
			for o := range t.Outs() {
				out = append(out, reflect.Zero(o))
			}
			return out
		})
	}
	return v
}

// callArgs is what the write m is called with after the context: args, or
// scriptArg values when there are none.
func callArgs(m reflect.Type, args []any) []reflect.Value {
	var in []reflect.Value
	for _, a := range args {
		in = append(in, reflect.ValueOf(a))
	}
	for i := 1; args == nil && i < m.NumIn(); i++ {
		at := m.In(i)
		if m.IsVariadic() && i == m.NumIn()-1 {
			at = at.Elem()
		}
		in = append(in, scriptArg(at))
	}
	return in
}

// refusingConnector is a server that must not be reached: every dial is
// counted, and fails.
type refusingConnector struct{ dials atomic.Int32 }

func (c *refusingConnector) Connect(context.Context) (driver.Conn, error) {
	c.dials.Add(1)
	return nil, errors.New("reached the server")
}
func (c *refusingConnector) Driver() driver.Driver { return captureDriver{} }

// TestEveryWriteHasAScriptChange calls every exported write under WithScript
// and holds it to the rules at the top of this file.
func TestEveryWriteHasAScriptChange(t *testing.T) {
	writes := scriptableWrites(parsePackageSource(t))
	if len(writes) < 400 {
		t.Errorf("only %d writes found; the source scan stopped seeing them", len(writes))
	}
	args := scriptChangeArgs(t)
	for list, keys := range map[string][]string{
		"notScripted":      slices.Collect(maps.Keys(notScripted)),
		"scriptChangeArgs": slices.Collect(maps.Keys(args)),
		"scriptReads":      slices.Collect(maps.Keys(scriptReads)),
	} {
		for _, k := range keys {
			if !slices.Contains(writes, k) {
				t.Errorf("%s names %s, which is no exported write — stale entry", list, k)
			}
		}
	}
	for _, k := range writes {
		if notScripted[k] == "" {
			t.Run(k, func(t *testing.T) {
				for _, problem := range scriptChangeProblems(t, k, args[k]) {
					t.Error(problem)
				}
			})
		}
	}
}

// scriptChangeProblems calls the write named key once under WithScript and
// returns each rule it breaks.
func scriptChangeProblems(t *testing.T, key string, args []any) []string {
	t.Helper()
	refuse := &refusingConnector{}
	pool := sql.OpenDB(refuse)
	defer pool.Close()
	s := &Server{db: pool, info: &ServerInfo{VersionMajor: 17, Name: "srv"}}
	answer, reads := scriptReads[key]
	if reads {
		s = answer(t)
	}
	typeName, method, _ := strings.Cut(key, ".")
	h, ok := scriptHandles(s)[typeName]
	if !ok {
		return []string{fmt.Sprintf("no %s to call it on: add one to scriptHandles", typeName)}
	}
	problems := scriptProblems(t, h, method, args)
	if n := refuse.dials.Load(); n != 0 {
		problems = append(problems, "reached the server under WithScript: a write that must read first goes in scriptReads")
	}
	if !reads {
		return problems
	}
	sent := scriptSent(s)
	if len(sent) == 0 {
		problems = append(problems, "sent no read — stale scriptReads entry")
	}
	for _, q := range sent {
		if !readStart.MatchString(q) || writeIn(q) != "" {
			problems = append(problems, "sent something other than a read under WithScript: "+q)
		}
	}
	return problems
}

// scriptProblems is scriptChangeProblems without what the server saw: h's
// method, its error, its capture, its receiver and its result.
func scriptProblems(t *testing.T, h reflect.Value, method string, args []any) []string {
	t.Helper()
	m := h.MethodByName(method)
	in := callArgs(m.Type(), args)

	ctx, script := WithScript(t.Context())
	before := handleState(h)
	out := m.Call(append([]reflect.Value{reflect.ValueOf(ctx)}, in...))

	var problems []string
	bad := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }
	if err, _ := out[len(out)-1].Interface().(error); err != nil {
		bad("under WithScript: %v — if it needs other arguments, add them to scriptChangeArgs", err)
		return problems
	}
	if script.Len() == 0 {
		bad("captured nothing")
	}
	if strings.Contains(script.String(), scriptTestSecret) {
		bad("a secret reached the script:\n%s", script)
	}
	if after := handleState(h); after != before {
		bad("the receiver changed under WithScript:\nbefore %s\n after %s", before, after)
	}
	if len(out) > 1 && strings.HasPrefix(method, "Create") {
		if out[0].Kind() == reflect.Pointer && out[0].IsNil() {
			bad("returned a nil handle")
		} else if got, want := objectName(out[0]), objectName(in[0]); got != want {
			bad("returned a handle named %q, want the created %q", got, want)
		}
	}
	return problems
}

// readStart is how a scriptReads write's reads begin; the Agent step read
// opens with SET NOCOUNT ON.
var readStart = regexp.MustCompile(`^\s*(?:SELECT\b|WITH\b|SET NOCOUNT ON;)`)

// scriptSent is every statement a scriptReads server got, from whichever of
// the two recording drivers it runs on.
func scriptSent(s *Server) []string {
	if s.db.Driver() == (mapDriver{}) {
		var out []string
		for _, st := range mapStatements("") {
			out = append(out, st.q)
		}
		return out
	}
	captured.mu.Lock()
	defer captured.mu.Unlock()
	return slices.Clone(captured.qs)
}

// handleState is h's fields printed, a slice's by its elements, so an element
// written in place shows. "" for a Server, whose fields are a connection's.
func handleState(h reflect.Value) string {
	if _, isServer := h.Interface().(*Server); isServer {
		return ""
	}
	return fmt.Sprintf("%#v", reflect.Indirect(h).Interface())
}

// objectName is the Name field of a struct or a pointer to one, or a name
// itself; "" for what has none.
func objectName(v reflect.Value) string {
	if v = reflect.Indirect(v); v.Kind() == reflect.String {
		return v.String()
	}
	if v.Kind() == reflect.Struct {
		if f := v.FieldByName("Name"); f.IsValid() {
			return f.String()
		}
	}
	return ""
}

// scriptFaults is a handle whose writes each break one rule, and one that
// breaks none.
type scriptFaults struct {
	s    *Server
	Name string
}

func (f *scriptFaults) Good(ctx context.Context) error {
	_, err := f.s.exec(ctx, "ALTER x")
	return err
}
func (f *scriptFaults) Fails(ctx context.Context) error  { return errors.New("boom") }
func (f *scriptFaults) Silent(ctx context.Context) error { return nil }
func (f *scriptFaults) Leaks(ctx context.Context, password string) error {
	_, err := f.s.exec(ctx, "ALTER x PASSWORD = "+password)
	return err
}
func (f *scriptFaults) Mirrors(ctx context.Context, name string) error {
	f.Name = name
	return f.Good(ctx)
}
func (f *scriptFaults) CreateNil(ctx context.Context, name string) (*scriptFaults, error) {
	return nil, f.Good(ctx)
}
func (f *scriptFaults) CreateUnnamed(ctx context.Context, name string) (*scriptFaults, error) {
	return &scriptFaults{}, f.Good(ctx)
}

// TestScriptProblems is the rules' self-test: each fault is reported, alone.
func TestScriptProblems(t *testing.T) {
	for _, c := range []struct {
		method string
		args   []any
		want   string
	}{
		{"Good", nil, ""},
		{"Fails", nil, "boom"},
		{"Silent", nil, "captured nothing"},
		{"Leaks", []any{scriptTestSecret}, "a secret reached the script"},
		{"Mirrors", nil, "the receiver changed"},
		{"CreateNil", nil, "a nil handle"},
		{"CreateUnnamed", nil, `named "", want the created "x"`},
	} {
		got := scriptProblems(t, reflect.ValueOf(&scriptFaults{s: &Server{}, Name: "h"}), c.method, c.args)
		if c.want == "" && len(got) != 0 || c.want != "" && (len(got) != 1 || !strings.Contains(got[0], c.want)) {
			t.Errorf("%s: problems = %q, want %q", c.method, got, c.want)
		}
	}
}

// TestScriptableWritesScan is the enumerator's self-test on planted code: a
// write through a helper, a method value or a function literal is found; a
// read, an unexported write, an unexported type's, and a text builder named
// like another type's write are not.
func TestScriptableWritesScan(t *testing.T) {
	got := scriptableWrites(plantedSource(t, `package gosmo
type Server struct{ db *sql.DB }
func (s *Server) query(q string) { s.db.QueryContext(q) }
func (s *Server) exec(q string) { s.db.ExecContext(q) }
type Table struct{ s *Server }
func (t *Table) Drop() { t.s.exec("DROP") }
func (t *Table) Rename() { run(t.s.exec) }
func (t *Table) Alter() { go func() { t.Drop() }() }
func (t *Table) Columns() { t.s.query("SELECT") }
func (t *Table) hidden() { t.s.exec("x") }
type hidden struct{ s *Server }
func (h hidden) Write() { h.s.exec("x") }
type Text struct{}
func (Text) Drop() string { return "DROP" }
func (x Text) Script() string { return x.Drop() }
func CreateThing(s *Server) { s.exec("CREATE") }
func run(f func(string)) { f("x") }
`))
	if want := []string{"CreateThing", "Table.Alter", "Table.Drop", "Table.Rename"}; !slices.Equal(got, want) {
		t.Errorf("writes = %q, want %q", got, want)
	}
}
