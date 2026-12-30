package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ssis_catalog.go covers the Integration Services catalog itself — SSMS's
// Integration Services Catalogs > SSISDB: whether the instance can have one,
// creating and dropping it, and its properties. What it holds is in
// ssis_folder.go, ssis_project.go, ssis_environment.go and
// ssis_permission.go; running it is in ssis_execution.go and
// ssis_operation.go.
//
// The catalog is a database, SSISDB, whose catalog schema is its API: views
// to read, procedures to write.
//
// # Who may write
//
// Every write procedure in SSISDB refuses a caller signed in with SQL Server
// authentication, sysadmin included (Msg 27123): folders and environments
// just as much as deploying and running. The catalog's own creation, its drop
// and every read are ordinary SQL Server work and take either kind of login.
// SSISAccess.SQLLogin says which this session is. (Probed on 17, 2026-12-30.)
//
// The views filter by the catalog's own permissions, so a login that sees no
// folder may simply have no permission on one.
//
// # Transactions
//
// Deploying, validating and running each wait for, or start, a process that
// reads what the procedure wrote, so they do not belong inside InTransaction.

// SSISCatalogName is the name of the Integration Services catalog, which is
// also its database. An instance has at most one, and it cannot be renamed.
const SSISCatalogName = "SSISDB"

// The names the catalog's creation gives the objects it makes outside SSISDB,
// which its drop removes. They are SSMS's, so that either tool can drop what
// the other created.
const (
	ssisStartupProcedure = "sp_ssis_startup"
	ssisCleanupLogin     = "##MS_SSISServerCleanupJobLogin##"
	ssisCleanupUser      = "##MS_SSISServerCleanupJobUser##"
	ssisMaintenanceJob   = "SSIS Server Maintenance Job"
	ssisAssemblyLogin    = "##MS_SQLEnableSystemAssemblyLoadingUser##"
	ssisAssemblyKey      = "MS_SQLEnableSystemAssemblyLoadingKey"
)

// IntegrationServices is the server's Integration Services catalog. It is a
// value handle over the server and issues no query of its own, so
// s.IntegrationServices() is free and never fails, whether or not the
// catalog exists.
type IntegrationServices struct{ server *Server }

// IntegrationServices returns the handle to the server's Integration Services
// catalog.
func (s *Server) IntegrationServices() IntegrationServices { return IntegrationServices{server: s} }

// Server returns the server the handle came from.
func (is IntegrationServices) Server() *Server { return is.server }

func (is IntegrationServices) db() *Database { return is.server.DatabaseRef(SSISCatalogName) }

// SSISAccess is what this session can do with the catalog.
type SSISAccess struct {
	// Exists reports a database named SSISDB; Online that it can be read;
	// Accessible that this login may enter it.
	Exists     bool
	Online     bool
	Accessible bool

	// SQLLogin reports a session signed in with SQL Server authentication,
	// which every write to the catalog's contents refuses.
	SQLLogin bool

	// Admin reports a member of ssis_admin or sysadmin, the two that may
	// create folders and set catalog properties. False when the catalog
	// cannot be entered, unless the login is sysadmin.
	Admin bool
}

// Access reads what this session can do with the catalog. A missing catalog
// is not an error: Exists is false.
func (is IntegrationServices) Access(ctx context.Context) (SSISAccess, error) {
	var a SSISAccess
	var sysadmin bool
	err := is.server.queryRowScan(ctx, `
SELECT CAST(CASE WHEN d.database_id IS NULL THEN 0 ELSE 1 END AS bit),
       CAST(CASE WHEN d.state = 0 THEN 1 ELSE 0 END AS bit),
       CAST(ISNULL(HAS_DBACCESS(d.name), 0) AS bit),
       CAST(CASE WHEN EXISTS (SELECT 1 FROM sys.server_principals WHERE sid = SUSER_SID() AND type = 'S') THEN 1 ELSE 0 END AS bit),
       CAST(ISNULL(IS_SRVROLEMEMBER('sysadmin'), 0) AS bit)
FROM   (SELECT 1 AS one) o
LEFT   JOIN sys.databases d ON d.name = @p1`, []any{SSISCatalogName},
		&a.Exists, &a.Online, &a.Accessible, &a.SQLLogin, &sysadmin)
	if err != nil {
		return SSISAccess{}, fmt.Errorf("gosmo: read access to the Integration Services catalog: %w", err)
	}
	a.Admin = sysadmin
	if !a.Admin && a.Accessible {
		if err := is.db().queryRowScan(ctx, "SELECT CAST(ISNULL(IS_MEMBER('ssis_admin'), 0) AS bit)", nil, &a.Admin); err != nil {
			return SSISAccess{}, fmt.Errorf("gosmo: read access to the Integration Services catalog: %w", err)
		}
	}
	return a, nil
}

// SSISSetup is what creating a catalog depends on.
type SSISSetup struct {
	// CatalogExists reports a database named SSISDB already there.
	CatalogExists bool

	// InstallPath is the server's DTS directory, empty when Integration
	// Services is not installed with this version's setup. BackupFile is the
	// SSISDB backup setup puts in it, which a catalog is restored from, and
	// BackupFileFound whether it is there.
	InstallPath     string
	BackupFile      string
	BackupFileFound bool

	// CLREnabled is the running value of 'clr enabled'. The catalog's
	// procedures are CLR code.
	CLREnabled bool

	// Sysadmin reports whether this login is one. Creating a catalog
	// restores a database, trusts an assembly and marks a startup procedure.
	Sysadmin bool

	// AgentRunning reports whether SQL Server Agent runs, which the
	// maintenance job needs; false also when this login may not see it.
	AgentRunning bool
}

// ssisInstallPath is a batch prefix leaving the DTS directory of this
// version's Integration Services in @dts, NULL when it is not installed.
// xp_regread reports a missing key as a message, not an error.
const ssisInstallPath = `DECLARE @dts nvarchar(1024), @key nvarchar(200) = N'SOFTWARE\Microsoft\Microsoft SQL Server\'
    + PARSENAME(CAST(SERVERPROPERTY('ProductVersion') AS nvarchar(128)), 4) + N'0\SSIS\Setup\DTSPath';
EXEC master.dbo.xp_regread N'HKEY_LOCAL_MACHINE', @key, N'', @dts OUTPUT;
`

// The files setup puts under the DTS directory.
const (
	ssisBackupFile   = `Binn\SSISDBBackup.bak`
	ssisAssemblyFile = `Binn\Microsoft.SqlServer.IntegrationServices.Server.dll`
)

// Setup reads what creating a catalog depends on. It is refused off Windows,
// where Integration Services has no catalog.
func (is IntegrationServices) Setup(ctx context.Context) (SSISSetup, error) {
	s := is.server
	if err := is.supported(); err != nil {
		return SSISSetup{}, err
	}
	var st SSISSetup
	var path sql.NullString
	err := s.queryRowScan(ctx, ssisInstallPath+`
SELECT @dts,
       CAST(CASE WHEN DB_ID(@p1) IS NULL THEN 0 ELSE 1 END AS bit),
       CAST((SELECT value_in_use FROM sys.configurations WHERE name = N'clr enabled') AS bit),
       CAST(ISNULL(IS_SRVROLEMEMBER('sysadmin'), 0) AS bit)`, []any{SSISCatalogName},
		&path, &st.CatalogExists, &st.CLREnabled, &st.Sysadmin)
	if err != nil {
		return SSISSetup{}, fmt.Errorf("gosmo: read the Integration Services setup: %w", err)
	}
	if path.String != "" {
		st.InstallPath = path.String
		st.BackupFile = JoinServerPath(path.String, ssisBackupFile)
		exists, isDir, err := s.FileSystemExists(ctx, st.BackupFile)
		if err != nil {
			return SSISSetup{}, err
		}
		st.BackupFileFound = exists && !isDir
	}
	// sys.dm_server_services needs VIEW SERVER STATE; without it the Agent is
	// simply not known to run.
	var running bool
	if err := s.queryRowScan(ctx, `
SELECT CAST(CASE WHEN EXISTS (SELECT 1 FROM sys.dm_server_services
       WHERE servicename LIKE N'SQL Server Agent%' AND status = 4) THEN 1 ELSE 0 END AS bit)`, nil, &running); err == nil {
		st.AgentRunning = running
	}
	return st, ctx.Err()
}

// supported refuses the hosts that have no catalog. An unread platform is
// left for the server to answer.
func (is IntegrationServices) supported() error {
	if info := is.server.info; info != nil && (info.IsAzure() || info.Platform == "Linux") {
		return unsupportedf("gosmo: the Integration Services catalog needs SQL Server on Windows")
	}
	return nil
}

// SSISCatalog is the catalog's properties, from catalog.catalog_properties.
type SSISCatalog struct {
	server *Server

	SchemaVersion int
	SchemaBuild   string

	EncryptionAlgorithm string

	// CleanupOperations and RetentionDays are how long an operation's records
	// are kept; CleanupVersions and MaxProjectVersions how many versions of a
	// project are.
	CleanupOperations  bool
	RetentionDays      int
	CleanupVersions    bool
	MaxProjectVersions int

	// LoggingLevel is the default for a run that names none, and
	// CustomizedLoggingLevel the level's name when it is
	// SSISLoggingCustomized.
	LoggingLevel           SSISLoggingLevel
	CustomizedLoggingLevel string

	ScaleOutEnabled bool
}

// Server returns the server the catalog is on.
func (c *SSISCatalog) Server() *Server { return c.server }

// CatalogRef returns a handle to the catalog without reading it: every field
// is at its zero value.
func (is IntegrationServices) CatalogRef() *SSISCatalog {
	return &SSISCatalog{server: is.server}
}

// Catalog reads the catalog's properties, or returns an error wrapping
// ErrNotFound when the server has no catalog.
func (is IntegrationServices) Catalog(ctx context.Context) (*SSISCatalog, error) {
	const what = "read the Integration Services catalog"
	var exists bool
	if err := is.server.queryRowScan(ctx, "SELECT CAST(CASE WHEN DB_ID(@p1) IS NULL THEN 0 ELSE 1 END AS bit)",
		[]any{SSISCatalogName}, &exists); err != nil {
		return nil, fmt.Errorf("gosmo: %s: %w", what, err)
	}
	if !exists {
		return nil, notFoundf("gosmo: the server has no Integration Services catalog")
	}
	c := is.CatalogRef()
	rows, err := is.db().query(ctx, "SELECT property_name, property_value FROM catalog.catalog_properties")
	err = readRows(rows, err, what, func(scan func(...any) error) error {
		var name string
		var value sql.NullString
		if err := scan(&name, &value); err != nil {
			return err
		}
		c.setProperty(name, value.String)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return c, nil
}

// setProperty stores one catalog property. A name this version of gosmo does
// not know is left out.
func (c *SSISCatalog) setProperty(name, value string) {
	n, _ := strconv.Atoi(value)
	yes := strings.EqualFold(value, "TRUE")
	switch name {
	case "SCHEMA_VERSION":
		c.SchemaVersion = n
	case "SCHEMA_BUILD":
		c.SchemaBuild = value
	case "ENCRYPTION_ALGORITHM":
		c.EncryptionAlgorithm = value
	case "OPERATION_CLEANUP_ENABLED":
		c.CleanupOperations = yes
	case "RETENTION_WINDOW":
		c.RetentionDays = n
	case "VERSION_CLEANUP_ENABLED":
		c.CleanupVersions = yes
	case "MAX_PROJECT_VERSIONS":
		c.MaxProjectVersions = n
	case "SERVER_LOGGING_LEVEL":
		c.LoggingLevel = SSISLoggingLevel(n)
	case "SERVER_CUSTOMIZED_LOGGING_LEVEL":
		c.CustomizedLoggingLevel = value
	case "IS_SCALEOUT_ENABLED":
		c.ScaleOutEnabled = yes
	}
}

// SSISCatalogChanges is a change to the catalog's properties. A nil field is
// left as stored.
type SSISCatalogChanges struct {
	CleanupOperations  *bool
	RetentionDays      *int // 1 to 3650
	CleanupVersions    *bool
	MaxProjectVersions *int // 1 to 9999

	// LoggingLevel may not be SSISLoggingCustomized unless
	// CustomizedLoggingLevel names one, here or already.
	LoggingLevel           *SSISLoggingLevel
	CustomizedLoggingLevel *string

	// EncryptionAlgorithm is one of SSISEncryptionAlgorithms. Changing it
	// re-encrypts everything in the catalog and needs the database to itself:
	// every other session in SSISDB is disconnected and rolled back, and the
	// server refuses it while an operation runs.
	EncryptionAlgorithm *string
}

// SSISEncryptionAlgorithms are the algorithms the catalog encrypts sensitive
// values with.
var SSISEncryptionAlgorithms = []string{"AES_256", "AES_192", "AES_128", "DESX", "TRIPLE_DES_3KEY", "TRIPLE_DES"}

// Alter changes the catalog's properties, one configure_catalog each.
func (c *SSISCatalog) Alter(ctx context.Context, ch SSISCatalogChanges) error {
	const what = "alter the Integration Services catalog"
	if v := ch.RetentionDays; v != nil && (*v < 1 || *v > 3650) {
		return invalidf("gosmo: %s: the retention period is 1 to 3650 days", what)
	}
	if v := ch.MaxProjectVersions; v != nil && (*v < 1 || *v > 9999) {
		return invalidf("gosmo: %s: the number of project versions is 1 to 9999", what)
	}
	set := func(name, value string) string {
		return "EXEC catalog.configure_catalog @property_name = " + QuoteLiteral(name) + ", @property_value = " + QuoteLiteral(value)
	}
	yes := func(b bool) string { return strings.ToUpper(strconv.FormatBool(b)) }
	var stmts []string
	if v := ch.CleanupOperations; v != nil {
		stmts = append(stmts, set("OPERATION_CLEANUP_ENABLED", yes(*v)))
	}
	if v := ch.RetentionDays; v != nil {
		stmts = append(stmts, set("RETENTION_WINDOW", strconv.Itoa(*v)))
	}
	if v := ch.CleanupVersions; v != nil {
		stmts = append(stmts, set("VERSION_CLEANUP_ENABLED", yes(*v)))
	}
	if v := ch.MaxProjectVersions; v != nil {
		stmts = append(stmts, set("MAX_PROJECT_VERSIONS", strconv.Itoa(*v)))
	}
	if v := ch.CustomizedLoggingLevel; v != nil {
		stmts = append(stmts, set("SERVER_CUSTOMIZED_LOGGING_LEVEL", *v))
	}
	if v := ch.LoggingLevel; v != nil {
		stmts = append(stmts, set("SERVER_LOGGING_LEVEL", strconv.Itoa(int(*v))))
	}
	db := c.server.IntegrationServices().db()
	for _, stmt := range stmts {
		if _, err := db.exec(ctx, stmt); err != nil {
			return fmt.Errorf("gosmo: %s: %w", what, err)
		}
	}
	if v := ch.EncryptionAlgorithm; v != nil {
		// From master: a session that is in SSISDB when it goes back to
		// MULTI_USER could be the one that holds it. The CATCH puts the
		// database back whatever the change did, unless the batch was cut short.
		//
		// The transaction is for that case too: configure_catalog writes its
		// operation as Running before it opens one of its own, and a cancel left
		// it so, which refused every later change (Msg 27139). A refused change is
		// undone by the procedure, so the CATCH commits its Failed operation.
		c.server.releaseIdle(ctx)
		mode := c.server.accessModeBefore(ctx, SSISCatalogName)
		if _, err := c.server.exec(ctx, `ALTER DATABASE [SSISDB] SET SINGLE_USER WITH ROLLBACK IMMEDIATE;
BEGIN TRY
    BEGIN TRANSACTION;
    EXEC [SSISDB].catalog.configure_catalog @property_name = N'ENCRYPTION_ALGORITHM', @property_value = `+QuoteLiteral(*v)+`;
    COMMIT;
    ALTER DATABASE [SSISDB] SET MULTI_USER;
END TRY
BEGIN CATCH
    IF XACT_STATE() = 1 COMMIT;
    IF XACT_STATE() = -1 ROLLBACK;
    ALTER DATABASE [SSISDB] SET MULTI_USER;
    THROW;
END CATCH;`); err != nil {
			cutShort := batchCutShort(err)
			err = fmt.Errorf("gosmo: %s: %w", what, err)
			if cutShort {
				err = withRepair(err, c.server.restoreAccessMode(ctx, SSISCatalogName, mode))
			}
			return err
		}
		setIfApplied(ctx, &c.EncryptionAlgorithm, *v)
	}
	setPtrIfApplied(ctx, &c.CleanupOperations, ch.CleanupOperations)
	setPtrIfApplied(ctx, &c.RetentionDays, ch.RetentionDays)
	setPtrIfApplied(ctx, &c.CleanupVersions, ch.CleanupVersions)
	setPtrIfApplied(ctx, &c.MaxProjectVersions, ch.MaxProjectVersions)
	setPtrIfApplied(ctx, &c.LoggingLevel, ch.LoggingLevel)
	setPtrIfApplied(ctx, &c.CustomizedLoggingLevel, ch.CustomizedLoggingLevel)
	return nil
}

// ============================================================
// Create and drop
// ============================================================

// CreateSSISCatalogRequest describes the catalog to create.
type CreateSSISCatalogRequest struct {
	// Password encrypts the database master key that protects the catalog's
	// sensitive values. It is needed again to restore SSISDB on another
	// server, and nothing can recover it.
	Password string

	// EnableCLR turns on 'clr enabled', server-wide. Without it the create
	// fails on a server where it is off.
	EnableCLR bool

	// RunAtStartup marks sp_ssis_startup to run when SQL Server starts, which
	// ends the operations a restart cut off. The procedure is created either
	// way.
	RunAtStartup bool

	// Progress, if set, is called before each step.
	Progress func(SSISCreateStep)
}

// SSISCreateStep is one step of creating a catalog.
type SSISCreateStep int

const (
	SSISStepCheck SSISCreateStep = iota
	SSISStepCLR
	SSISStepRestore
	SSISStepMasterKey
	SSISStepAssembly
	SSISStepStartup
	SSISStepCleanupLogin
	SSISStepMaintenanceJob
)

func (s SSISCreateStep) String() string {
	switch s {
	case SSISStepCheck:
		return "Check the server"
	case SSISStepCLR:
		return "Enable CLR integration"
	case SSISStepRestore:
		return "Restore SSISDB from the setup backup"
	case SSISStepMasterKey:
		return "Create the database master key"
	case SSISStepAssembly:
		return "Trust the Integration Services assembly"
	case SSISStepStartup:
		return "Create the startup procedure"
	case SSISStepCleanupLogin:
		return "Create the cleanup login"
	case SSISStepMaintenanceJob:
		return "Create the maintenance job"
	}
	return fmt.Sprintf("SSISCreateStep(%d)", int(s))
}

// SSISCreateSteps are the steps a create of req runs, in order.
func SSISCreateSteps(req CreateSSISCatalogRequest) []SSISCreateStep {
	steps := []SSISCreateStep{SSISStepCheck}
	if req.EnableCLR {
		steps = append(steps, SSISStepCLR)
	}
	return append(steps, SSISStepRestore, SSISStepMasterKey, SSISStepAssembly, SSISStepStartup,
		SSISStepCleanupLogin, SSISStepMaintenanceJob)
}

// SSISCreateError is a create that failed part-way.
type SSISCreateError struct {
	// Step is the one that failed, and Err why.
	Step SSISCreateStep
	Err  error

	// Left is what the steps before it changed and is still so. SSISDB is
	// not among them when the create could drop the database it had restored.
	Left []SSISCreateStep
}

func (e *SSISCreateError) Error() string {
	msg := fmt.Sprintf("gosmo: create the Integration Services catalog: %s: %v", strings.ToLower(e.Step.String()), e.Err)
	if len(e.Left) == 0 {
		return msg
	}
	var left []string
	for _, s := range e.Left {
		left = append(left, strings.ToLower(s.String()))
	}
	return msg + " (done and still in place: " + strings.Join(left, "; ") + ")"
}

func (e *SSISCreateError) Unwrap() error { return e.Err }

// CreateCatalog creates the Integration Services catalog as SSMS does: it
// restores SSISDB from the backup setup installed, gives it a master key,
// trusts its assembly, and makes the startup procedure, the cleanup login and
// the maintenance job.
//
// The steps cannot be one transaction. A failure after the restore, or a
// cancel during it, drops the SSISDB this call restored, so that a corrected
// request can run again, and the *SSISCreateError says what else is left. A
// database that was there before is never touched: the first step refuses one.
func (is IntegrationServices) CreateCatalog(ctx context.Context, req CreateSSISCatalogRequest) (*SSISCatalog, error) {
	if req.Password == "" {
		return nil, invalidf("gosmo: create the Integration Services catalog: a password is required")
	}
	if err := is.supported(); err != nil {
		return nil, err
	}
	var done []SSISCreateStep
	restored := false
	var restoring string // when the restore began, by the server's clock
	for _, step := range SSISCreateSteps(req) {
		if req.Progress != nil && !Scripting(ctx) {
			req.Progress(step)
		}
		var err error
		if step == SSISStepRestore && !Scripting(ctx) {
			err = is.server.queryRowScan(ctx, "SELECT CONVERT(nvarchar(30), GETDATE(), 126)", nil, &restoring)
		}
		if err == nil {
			err = is.createStep(ctx, step, req)
		}
		if err != nil {
			// ctx may be what ended the step.
			dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			if step == SSISStepRestore && restoring != "" && batchCutShort(err) && is.finishRestore(dctx, restoring) {
				restored, done = true, append(done, step)
			}
			if restored {
				if derr := is.db().Drop(dctx, TerminationRollbackImmediate); derr == nil {
					done = slicesWithout(done, SSISStepRestore, SSISStepMasterKey)
				}
			}
			cancel()
			return nil, &SSISCreateError{Step: step, Err: err, Left: slicesWithout(done, SSISStepCheck)}
		}
		restored = restored || step == SSISStepRestore
		done = append(done, step)
	}
	return createdObject(ctx, is.CatalogRef(), func() (*SSISCatalog, error) { return is.Catalog(ctx) })
}

// finishRestore reports whether a restore cut short, begun at since, left an
// SSISDB, and readies it to be dropped. A cancelled RESTORE leaves the database
// RESTORING, and dropping it so leaves its files, which refuse the next restore
// (probed on 17, 2026-12-30): it is restored to the end first. One created
// before since is not this call's.
func (is IntegrationServices) finishRestore(ctx context.Context, since string) bool {
	var state int
	if err := is.server.queryRowScan(ctx, "SELECT state FROM sys.databases WHERE name = @p1 AND create_date >= CONVERT(datetime, @p2, 126)",
		[]any{SSISCatalogName, since}, &state); err != nil {
		return false
	}
	if state != 0 {
		// Best effort: the drop is still worth it, and reports nothing else.
		_, _ = is.server.exec(ctx, ssisRestoreBackup+", REPLACE;")
	}
	return true
}

// slicesWithout is steps without the ones in drop.
func slicesWithout(steps []SSISCreateStep, drop ...SSISCreateStep) []SSISCreateStep {
	var out []SSISCreateStep
	for _, s := range steps {
		keep := true
		for _, d := range drop {
			keep = keep && s != d
		}
		if keep {
			out = append(out, s)
		}
	}
	return out
}

// ssisRestoreBackup is a batch restoring SSISDB, left open for more options.
const ssisRestoreBackup = ssisInstallPath + `DECLARE @backup nvarchar(1100) = @dts + N'` + ssisBackupFile + `',
    @data nvarchar(1100) = CAST(SERVERPROPERTY('InstanceDefaultDataPath') AS nvarchar(1024)) + N'SSISDB.mdf',
    @log nvarchar(1100) = CAST(SERVERPROPERTY('InstanceDefaultLogPath') AS nvarchar(1024)) + N'SSISDB.ldf';
RESTORE DATABASE [SSISDB] FROM DISK = @backup WITH MOVE N'data' TO @data, MOVE N'log' TO @log`

// createStep runs one step. Each is one batch that finds out for itself what
// it needs to know, so a script of them runs without gosmo.
func (is IntegrationServices) createStep(ctx context.Context, step SSISCreateStep, req CreateSSISCatalogRequest) error {
	s := is.server
	var err error
	switch step {
	case SSISStepCheck:
		q := `IF ISNULL(IS_SRVROLEMEMBER('sysadmin'), 0) = 0
    THROW 50000, N'Creating the Integration Services catalog needs sysadmin.', 1;
IF DB_ID(N'SSISDB') IS NOT NULL
    THROW 50000, N'A database named SSISDB already exists.', 1;
`
		if !req.EnableCLR {
			q += `IF NOT EXISTS (SELECT 1 FROM sys.configurations WHERE name = N'clr enabled' AND value_in_use = 1)
    THROW 50000, N'CLR integration is off, and the Integration Services catalog needs it.', 1;
`
		}
		_, err = s.exec(ctx, q+ssisInstallPath+`IF @dts IS NULL
    THROW 50000, N'Integration Services is not installed on this server.', 1;`)

	case SSISStepCLR:
		_, err = s.exec(ctx, "EXEC sys.sp_configure N'clr enabled', 1;\nRECONFIGURE;")

	case SSISStepRestore:
		// No REPLACE: a file already there belongs to something else.
		_, err = s.exec(ctx, ssisRestoreBackup+`;
IF EXISTS (SELECT 1 FROM sys.databases WHERE name = N'SSISDB' AND is_read_only = 1)
    ALTER DATABASE [SSISDB] SET READ_WRITE WITH ROLLBACK IMMEDIATE;`)

	case SSISStepMasterKey:
		// The backup may carry a master key nobody knows the password of.
		_, err = is.db().execPasswords(ctx, `IF EXISTS (SELECT 1 FROM sys.symmetric_keys WHERE name = N'`+masterKeyName+`')
    DROP MASTER KEY;
CREATE MASTER KEY ENCRYPTION BY PASSWORD = `+QuoteLiteral(req.Password)+`;`, req.Password)

	case SSISStepAssembly:
		_, err = s.exec(ctx, ssisTrustAssembly)

	case SSISStepStartup:
		err = is.createStartupProcedure(ctx, req.RunAtStartup)

	case SSISStepCleanupLogin:
		// SSISDB dropped as a plain database leaves the job behind, and a login
		// that owns a job cannot be dropped (Msg 15170).
		if _, err = s.DatabaseRef("msdb").exec(ctx, ssisDropMaintenanceJob); err != nil {
			return err
		}
		// The password is made on the server and known to nobody: the login
		// is disabled, and only owns the maintenance job.
		if _, err = s.exec(ctx, `IF SUSER_ID(N'`+ssisCleanupLogin+`') IS NOT NULL
    DROP LOGIN [`+ssisCleanupLogin+`];
DECLARE @create nvarchar(max) = N'CREATE LOGIN [`+ssisCleanupLogin+`] WITH PASSWORD = '
    + QUOTENAME(CONVERT(nvarchar(120), CRYPT_GEN_RANDOM(48), 2), '''') + N', CHECK_POLICY = OFF';
EXEC sys.sp_executesql @create;
ALTER LOGIN [`+ssisCleanupLogin+`] DISABLE;
GRANT VIEW SERVER STATE TO [`+ssisCleanupLogin+`];`); err != nil {
			return err
		}
		_, err = is.db().exec(ctx, `IF DATABASE_PRINCIPAL_ID(N'`+ssisCleanupUser+`') IS NOT NULL
    DROP USER [`+ssisCleanupUser+`];
CREATE USER [`+ssisCleanupUser+`] FOR LOGIN [`+ssisCleanupLogin+`];
GRANT EXECUTE ON internal.cleanup_server_retention_window TO [`+ssisCleanupUser+`];
GRANT EXECUTE ON internal.cleanup_server_project_version TO [`+ssisCleanupUser+`];`)

	case SSISStepMaintenanceJob:
		_, err = s.DatabaseRef("msdb").exec(ctx, ssisCreateMaintenanceJob)
	}
	return err
}

// ssisTrustAssembly lets SSISDB's UNSAFE assembly load under 'clr strict
// security': its hash goes into sys.trusted_assemblies on 2017 and later, and
// a login made from its key gets UNSAFE ASSEMBLY on 2016, which has no such
// list.
const ssisTrustAssembly = ssisInstallPath + `DECLARE @dll nvarchar(1100) = @dts + N'` + ssisAssemblyFile + `', @q nvarchar(max);
IF OBJECT_ID(N'sys.sp_add_trusted_assembly') IS NOT NULL
BEGIN
    DECLARE @hash varbinary(64);
    SET @q = N'SELECT @hash = HASHBYTES(''SHA2_512'', BulkColumn) FROM OPENROWSET(BULK N''' + REPLACE(@dll, N'''', N'''''') + N''', SINGLE_BLOB) AS dll';
    EXEC sys.sp_executesql @q, N'@hash varbinary(64) OUTPUT', @hash OUTPUT;
    IF NOT EXISTS (SELECT 1 FROM sys.trusted_assemblies WHERE hash = @hash)
        EXEC sys.sp_add_trusted_assembly @hash, @dll;
END
ELSE
BEGIN
    IF SUSER_ID(N'` + ssisAssemblyLogin + `') IS NOT NULL
        DROP LOGIN [` + ssisAssemblyLogin + `];
    IF EXISTS (SELECT 1 FROM sys.asymmetric_keys WHERE name = N'` + ssisAssemblyKey + `')
        DROP ASYMMETRIC KEY [` + ssisAssemblyKey + `];
    SET @q = N'CREATE ASYMMETRIC KEY [` + ssisAssemblyKey + `] FROM EXECUTABLE FILE = N''' + REPLACE(@dll, N'''', N'''''') + N'''';
    EXEC sys.sp_executesql @q;
    CREATE LOGIN [` + ssisAssemblyLogin + `] FROM ASYMMETRIC KEY [` + ssisAssemblyKey + `];
    GRANT UNSAFE ASSEMBLY TO [` + ssisAssemblyLogin + `];
END`

const ssisDropStartupProcedure = `IF OBJECT_ID(N'dbo.` + ssisStartupProcedure + `', N'P') IS NOT NULL
BEGIN
    EXEC sys.sp_procoption N'` + ssisStartupProcedure + `', 'startup', 'off';
    DROP PROCEDURE dbo.` + ssisStartupProcedure + `;
END`

// createStartupProcedure makes master's sp_ssis_startup, which runs SSISDB's
// own startup procedure through dynamic SQL: a secondary replica that cannot
// be read must not fail it.
func (is IntegrationServices) createStartupProcedure(ctx context.Context, atStartup bool) error {
	master := is.server.DatabaseRef("master")
	stmts := []string{ssisDropStartupProcedure, `CREATE PROCEDURE dbo.` + ssisStartupProcedure + `
AS
SET NOCOUNT ON;
IF DB_ID(N'SSISDB') IS NULL
    RETURN;
IF NOT EXISTS (SELECT 1 FROM [SSISDB].sys.procedures WHERE name = N'startup')
    RETURN;
EXEC sys.sp_executesql N'EXEC [SSISDB].catalog.startup';`}
	if atStartup {
		stmts = append(stmts, "EXEC sys.sp_procoption N'"+ssisStartupProcedure+"', 'startup', 'on'")
	}
	for _, stmt := range stmts {
		if _, err := master.exec(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

const ssisDropMaintenanceJob = `IF EXISTS (SELECT 1 FROM dbo.sysjobs WHERE name = N'` + ssisMaintenanceJob + `')
    EXEC dbo.sp_delete_job @job_name = N'` + ssisMaintenanceJob + `';`

// ssisMaintenanceStep is a step's command: run proc where SSISDB can be
// written, which on an availability group is the primary replica.
func ssisMaintenanceStep(proc string) string {
	return QuoteLiteral(`IF DB_ID('SSISDB') IS NOT NULL AND ISNULL((SELECT rs.role FROM sys.dm_hadr_availability_replica_states rs
        JOIN sys.availability_databases_cluster adc ON adc.group_id = rs.group_id
        WHERE rs.is_local = 1 AND adc.database_name = 'SSISDB'), 1) = 1
    EXEC [SSISDB].[internal].[` + proc + `]`)
}

var ssisCreateMaintenanceJob = ssisDropMaintenanceJob + `
EXEC dbo.sp_add_job @job_name = N'` + ssisMaintenanceJob + `', @enabled = 1, @owner_login_name = N'` + ssisCleanupLogin + `',
    @description = N'Runs every day. Removes operation records that are outside the retention window and keeps the maximum number of versions per project.';
EXEC dbo.sp_add_jobserver @job_name = N'` + ssisMaintenanceJob + `', @server_name = N'(LOCAL)';
EXEC dbo.sp_add_jobstep @job_name = N'` + ssisMaintenanceJob + `', @step_name = N'SSIS Server Operation Records Maintenance',
    @subsystem = N'TSQL', @database_name = N'msdb', @on_success_action = 3, @retry_attempts = 3, @retry_interval = 3,
    @command = ` + ssisMaintenanceStep("cleanup_server_retention_window") + `;
EXEC dbo.sp_add_jobstep @job_name = N'` + ssisMaintenanceJob + `', @step_name = N'SSIS Server Max Version Per Project Maintenance',
    @subsystem = N'TSQL', @database_name = N'msdb', @retry_attempts = 3, @retry_interval = 3,
    @command = ` + ssisMaintenanceStep("cleanup_server_project_version") + `;
EXEC dbo.sp_add_jobschedule @job_name = N'` + ssisMaintenanceJob + `', @name = N'SSISDB Scheduler', @enabled = 1,
    @freq_type = 4, @freq_interval = 1, @freq_subday_type = 1, @active_start_time = 0;`

// Drop removes the catalog, everything deployed to it and what its creation
// made outside SSISDB: the startup procedure, the maintenance job, the
// cleanup login and the trust in its assembly. CLR integration stays as it
// is. Every session in SSISDB is disconnected and rolled back.
//
// SSISDB goes last, so a drop that fails earlier can be run again.
func (c *SSISCatalog) Drop(ctx context.Context) error {
	s := c.server
	steps := []struct {
		db   *Database
		stmt string
	}{
		{s.DatabaseRef("master"), ssisDropStartupProcedure},
		{s.DatabaseRef("msdb"), ssisDropMaintenanceJob},
		{c.server.IntegrationServices().db(), `DECLARE @hash varbinary(64) = (SELECT HASHBYTES('SHA2_512', f.content)
    FROM sys.assembly_files f JOIN sys.assemblies a ON a.assembly_id = f.assembly_id
    WHERE a.name = N'ISSERVER' AND f.file_id = 1);
IF @hash IS NOT NULL AND OBJECT_ID(N'sys.sp_drop_trusted_assembly') IS NOT NULL
BEGIN
    IF EXISTS (SELECT 1 FROM sys.trusted_assemblies WHERE hash = @hash)
        EXEC sys.sp_drop_trusted_assembly @hash;
END`},
		{nil, `IF SUSER_ID(N'` + ssisCleanupLogin + `') IS NOT NULL
    DROP LOGIN [` + ssisCleanupLogin + `];
IF SUSER_ID(N'` + ssisAssemblyLogin + `') IS NOT NULL
    DROP LOGIN [` + ssisAssemblyLogin + `];
IF EXISTS (SELECT 1 FROM sys.asymmetric_keys WHERE name = N'` + ssisAssemblyKey + `')
    DROP ASYMMETRIC KEY [` + ssisAssemblyKey + `];`},
	}
	for _, step := range steps {
		var err error
		if step.db != nil {
			_, err = step.db.exec(ctx, step.stmt)
		} else {
			_, err = s.exec(ctx, step.stmt)
		}
		if err != nil {
			return fmt.Errorf("gosmo: drop the Integration Services catalog: %w", err)
		}
	}
	return c.server.IntegrationServices().db().Drop(ctx, TerminationRollbackImmediate)
}
