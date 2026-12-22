// Package gosmo provides a Go library that mimics Microsoft SQL Server Management Objects (SMO).
// It allows you to connect to SQL Server instances and programmatically manage databases,
// tables, schemas, users, logins, indexes, stored procedures, and more.
package gosmo

import (
	"strconv"
	"strings"
	"time"
)

// ============================================================
// Enums
// ============================================================

// ServerVersion represents a SQL Server version.
type ServerVersion int

const (
	SQLServer2012 ServerVersion = 11
	SQLServer2014 ServerVersion = 12
	SQLServer2016 ServerVersion = 13
	SQLServer2017 ServerVersion = 14
	SQLServer2019 ServerVersion = 15
	SQLServer2022 ServerVersion = 16
	SQLServer2025 ServerVersion = 17
)

// MinimumServerVersion is the oldest instance gosmo supports: SQL Server 2016
// SP1 (13.0.4001), the build that introduced CREATE OR ALTER.
//
// Exactly one statement gosmo builds needs SP1 —
// Database.CreateStoredProcedure's CREATE OR ALTER PROCEDURE
// (procedure.go). Every catalog read would run on 2016 RTM, so this one
// statement is the whole of the gap; supporting RTM means rewriting it as
// IF EXISTS ... ALTER ... ELSE CREATE, which is a decision to take rather
// than an oversight to fix. TestOnlyKnownSitesEmitCreateOrAlter fails if a
// second such statement appears without one.
//
// scripter_module.go is not a second site, though it names the keywords:
// alterModuleDefinition recognises a CREATE OR ALTER the server's own stored
// definition already contains and returns it unchanged.
const MinimumServerVersion = SQLServer2016

// EngineEdition values as returned by SERVERPROPERTY('EngineEdition') and
// carried in ServerInfo.EngineEdition. 7 is unassigned and 10 was never
// shipped publicly, so the list is deliberately not contiguous. 11 is shared
// by Azure Synapse serverless SQL pool and Microsoft Fabric's SQL analytics
// endpoint and Warehouse.
type EngineEdition int

const (
	EnginePersonal          EngineEdition = 1
	EngineStandard          EngineEdition = 2
	EngineEnterprise        EngineEdition = 3
	EngineExpress           EngineEdition = 4
	EngineAzureSQLDatabase  EngineEdition = 5
	EngineAzureSynapse      EngineEdition = 6
	EngineAzureManagedInst  EngineEdition = 8
	EngineAzureSQLEdge      EngineEdition = 9
	EngineAzureSynapseSrvls EngineEdition = 11
	EngineFabricSQLDatabase EngineEdition = 12
)

// engineEditionNames is the name SSMS's server General page shows for each
// edition.
var engineEditionNames = map[EngineEdition]string{
	EnginePersonal:          "Personal/Desktop Engine",
	EngineStandard:          "Standard",
	EngineEnterprise:        "Enterprise",
	EngineExpress:           "Express",
	EngineAzureSQLDatabase:  "SQL Database",
	EngineAzureSynapse:      "SQL Data Warehouse",
	EngineAzureManagedInst:  "Managed Instance",
	EngineAzureSQLEdge:      "SQL Edge",
	EngineAzureSynapseSrvls: "Azure Synapse serverless SQL pool / Fabric",
	EngineFabricSQLDatabase: "SQL database in Fabric",
}

// String is the edition's name as SSMS shows it, or the bare number for one
// this build does not know.
func (e EngineEdition) String() string {
	if name, ok := engineEditionNames[e]; ok {
		return name
	}
	return strconv.Itoa(int(e))
}

// IsAzure reports whether e is one of the Azure-hosted engine editions, whose
// ProductVersion is a fixed compatibility fiction rather than a feature level:
// a Managed Instance answers 12.0.2000.8 (SQL Server 2014) while running an
// 18.x engine with every catalog column 2016 through 2022 added. Every version
// gate here has to ask this before it believes VersionMajor — see
// serverMajorVersion in version_gate.go.
func (e EngineEdition) IsAzure() bool {
	switch e {
	case EngineAzureSQLDatabase, EngineAzureSynapse, EngineAzureManagedInst,
		EngineAzureSQLEdge, EngineAzureSynapseSrvls, EngineFabricSQLDatabase:
		return true
	}
	return false
}

// IsDatabaseScoped reports whether e is an engine that hosts single databases
// rather than an instance — Azure SQL Database and SQL database in Fabric: no
// USE to another database, no msdb, no server-scoped catalog (logins, Agent,
// server audits, replication). Ask this, never a comparison with
// EngineAzureSQLDatabase: a site that named the one constant missed Fabric's.
func (e EngineEdition) IsDatabaseScoped() bool {
	return e == EngineAzureSQLDatabase || e == EngineFabricSQLDatabase
}

// RecoveryModel mirrors SQL Server recovery model options.
type RecoveryModel string

const (
	RecoveryModelSimple     RecoveryModel = "SIMPLE"
	RecoveryModelFull       RecoveryModel = "FULL"
	RecoveryModelBulkLogged RecoveryModel = "BULK_LOGGED"
)

var recoveryModelNames = map[RecoveryModel]bool{
	RecoveryModelSimple: true, RecoveryModelFull: true, RecoveryModelBulkLogged: true,
}

// validRecoveryModel reports whether m is a recognized recovery model.
func validRecoveryModel(m RecoveryModel) bool { return recoveryModelNames[m] }

// DatabaseState is a database's state_desc, as sys.databases and
// sys.dm_hadr_database_replica_states.database_state_desc report it. Empty
// means unread (a DatabaseRef handle). Only DatabaseOnline can be entered.
type DatabaseState string

const (
	DatabaseOnline           DatabaseState = "ONLINE"
	DatabaseRestoring        DatabaseState = "RESTORING"
	DatabaseRecovering       DatabaseState = "RECOVERING"
	DatabaseRecoveryPending  DatabaseState = "RECOVERY_PENDING"
	DatabaseSuspect          DatabaseState = "SUSPECT"
	DatabaseEmergency        DatabaseState = "EMERGENCY"
	DatabaseOffline          DatabaseState = "OFFLINE"
	DatabaseCopying          DatabaseState = "COPYING"           // Azure SQL Database geo-replication
	DatabaseOfflineSecondary DatabaseState = "OFFLINE_SECONDARY" // Azure SQL Database geo-replication
)

// FileType is a database file's type_desc (sys.database_files,
// sys.master_files).
type FileType string

const (
	FileRows     FileType = "ROWS"
	FileLog      FileType = "LOG"
	FileStream   FileType = "FILESTREAM"
	FileFullText FileType = "FULLTEXT" // pre-2008 full-text catalogs; still a valid type_desc
)

// FileState is a database file's state_desc (sys.database_files,
// sys.master_files).
type FileState string

const (
	FileOnline          FileState = "ONLINE"
	FileRestoring       FileState = "RESTORING"
	FileRecovering      FileState = "RECOVERING"
	FileRecoveryPending FileState = "RECOVERY_PENDING"
	FileSuspect         FileState = "SUSPECT"
	FileOffline         FileState = "OFFLINE"
	FileDefunct         FileState = "DEFUNCT"
)

// CompatibilityLevel mirrors SQL Server database compatibility levels.
type CompatibilityLevel int

const (
	CompatLevel2008 CompatibilityLevel = 100
	CompatLevel2012 CompatibilityLevel = 110
	CompatLevel2014 CompatibilityLevel = 120
	CompatLevel2016 CompatibilityLevel = 130
	CompatLevel2017 CompatibilityLevel = 140
	CompatLevel2019 CompatibilityLevel = 150
	CompatLevel2022 CompatibilityLevel = 160
	CompatLevel2025 CompatibilityLevel = 170
)

// DataType mirrors SQL Server column data types.
type DataType string

const (
	DataTypeBigInt           DataType = "bigint"
	DataTypeBinary           DataType = "binary"
	DataTypeBit              DataType = "bit"
	DataTypeChar             DataType = "char"
	DataTypeDate             DataType = "date"
	DataTypeDatetime         DataType = "datetime"
	DataTypeDatetime2        DataType = "datetime2"
	DataTypeDatetimeOffset   DataType = "datetimeoffset"
	DataTypeDecimal          DataType = "decimal"
	DataTypeFloat            DataType = "float"
	DataTypeGeography        DataType = "geography"
	DataTypeGeometry         DataType = "geometry"
	DataTypeHierarchyID      DataType = "hierarchyid"
	DataTypeImage            DataType = "image"
	DataTypeInt              DataType = "int"
	DataTypeMoney            DataType = "money"
	DataTypeNChar            DataType = "nchar"
	DataTypeNText            DataType = "ntext"
	DataTypeNumeric          DataType = "numeric"
	DataTypeNVarChar         DataType = "nvarchar"
	DataTypeReal             DataType = "real"
	DataTypeRowVersion       DataType = "rowversion"
	DataTypeSmallDatetime    DataType = "smalldatetime"
	DataTypeSmallInt         DataType = "smallint"
	DataTypeSmallMoney       DataType = "smallmoney"
	DataTypeSQLVariant       DataType = "sql_variant"
	DataTypeText             DataType = "text"
	DataTypeTime             DataType = "time"
	DataTypeTinyInt          DataType = "tinyint"
	DataTypeUniqueIdentifier DataType = "uniqueidentifier"
	DataTypeVarBinary        DataType = "varbinary"
	DataTypeVarChar          DataType = "varchar"
	// DataTypeVector is SQL Server 2025's vector; a column of it needs its
	// dimensions (ColumnDefinition.VectorDimensions, Column.VectorDimensions).
	DataTypeVector DataType = "vector"
	DataTypeXML    DataType = "xml"
)

var dataTypeNames = map[DataType]bool{
	DataTypeBigInt: true, DataTypeBinary: true, DataTypeBit: true, DataTypeChar: true,
	DataTypeDate: true, DataTypeDatetime: true, DataTypeDatetime2: true, DataTypeDatetimeOffset: true,
	DataTypeDecimal: true, DataTypeFloat: true, DataTypeGeography: true, DataTypeGeometry: true,
	DataTypeHierarchyID: true, DataTypeImage: true, DataTypeInt: true, DataTypeMoney: true,
	DataTypeNChar: true, DataTypeNText: true, DataTypeNumeric: true, DataTypeNVarChar: true,
	DataTypeReal: true, DataTypeRowVersion: true, DataTypeSmallDatetime: true, DataTypeSmallInt: true,
	DataTypeSmallMoney: true, DataTypeSQLVariant: true, DataTypeText: true, DataTypeTime: true,
	DataTypeTinyInt: true, DataTypeUniqueIdentifier: true, DataTypeVarBinary: true,
	DataTypeVarChar: true, DataTypeVector: true, DataTypeXML: true,
}

// validDataType reports whether t is a recognized column data type.
func validDataType(t DataType) bool { return dataTypeNames[t] }

// IndexType represents the type of an index.
type IndexType string

// The values match sys.indexes.type_desc, except IndexTypeColumnStore,
// which predates IndexTypeClusteredColumnStore and keeps its original
// spelling. A type_desc with no constant here is carried through verbatim
// (see Table.Indexes), so Type is never empty for an index that
// exists.
const (
	IndexTypeClustered            IndexType = "CLUSTERED"
	IndexTypeNonClustered         IndexType = "NONCLUSTERED"
	IndexTypeXML                  IndexType = "XML"
	IndexTypeSpatial              IndexType = "SPATIAL"
	IndexTypeColumnStore          IndexType = "COLUMNSTORE"
	IndexTypeClusteredColumnStore IndexType = "CLUSTERED COLUMNSTORE"
	// IndexTypeNonClusteredHash is a memory-optimized table's hash index.
	IndexTypeNonClusteredHash IndexType = "NONCLUSTERED HASH"
	// IndexTypeJSON is a JSON index (SQL Server 2025).
	IndexTypeJSON IndexType = "JSON"
)

// IsColumnStore reports whether t is either columnstore index type.
func (t IndexType) IsColumnStore() bool {
	return t == IndexTypeColumnStore || t == IndexTypeClusteredColumnStore
}

// XMLSecondaryIndexType selects which secondary XML index CREATE XML INDEX
// builds — the FOR clause. A secondary index is always built over an
// existing primary XML index (see CreateIndexRequest).
type XMLSecondaryIndexType string

const (
	// XMLSecondaryPath indexes path/value pairs, for predicates on a path.
	XMLSecondaryPath XMLSecondaryIndexType = "PATH"
	// XMLSecondaryValue indexes value/path pairs, for predicates whose path
	// is a wildcard or a descendant axis.
	XMLSecondaryValue XMLSecondaryIndexType = "VALUE"
	// XMLSecondaryProperty indexes primary-key/path/value triples, for
	// property-bag retrieval of one row's values.
	XMLSecondaryProperty XMLSecondaryIndexType = "PROPERTY"
)

// SpatialTessellation is a spatial index's tessellation scheme — the USING
// clause of CREATE SPATIAL INDEX. The GEOMETRY_ schemes apply to a geometry
// column and the GEOGRAPHY_ ones to a geography column; the server rejects
// the mismatch.
type SpatialTessellation string

const (
	SpatialGeometryGrid      SpatialTessellation = "GEOMETRY_GRID"
	SpatialGeometryAutoGrid  SpatialTessellation = "GEOMETRY_AUTO_GRID"
	SpatialGeographyGrid     SpatialTessellation = "GEOGRAPHY_GRID"
	SpatialGeographyAutoGrid SpatialTessellation = "GEOGRAPHY_AUTO_GRID"
)

// IsGeometry reports whether s tessellates a geometry column, the two
// schemes that take a bounding box.
func (s SpatialTessellation) IsGeometry() bool {
	return s == SpatialGeometryGrid || s == SpatialGeometryAutoGrid
}

// IsAutoGrid reports whether s is one of the automatic schemes, which pick
// their own grid densities and so take no GRIDS clause.
func (s SpatialTessellation) IsAutoGrid() bool {
	return s == SpatialGeometryAutoGrid || s == SpatialGeographyAutoGrid
}

// SpatialGridDensity is one grid level's density in a GRIDS clause.
type SpatialGridDensity string

const (
	SpatialGridLow    SpatialGridDensity = "LOW"
	SpatialGridMedium SpatialGridDensity = "MEDIUM"
	SpatialGridHigh   SpatialGridDensity = "HIGH"
)

// PermissionState represents GRANT / DENY / REVOKE.
type PermissionState string

const (
	PermissionGrant  PermissionState = "GRANT"
	PermissionDeny   PermissionState = "DENY"
	PermissionRevoke PermissionState = "REVOKE"
	// PermissionGrantWithGrantOption is a state_desc only a read reports; a
	// write asks for it with PermissionOptions.WithGrantOption.
	PermissionGrantWithGrantOption PermissionState = "GRANT_WITH_GRANT_OPTION"
)

// PrincipalType is a principal's type_desc, as sys.server_principals and
// sys.database_principals report it. The two catalogs share WINDOWS_GROUP but
// spell the Microsoft Entra group differently: EXTERNAL_GROUP at server scope,
// EXTERNAL_GROUPS in a database.
type PrincipalType string

const (
	// Server principals.
	PrincipalSQLLogin                 PrincipalType = "SQL_LOGIN"
	PrincipalWindowsLogin             PrincipalType = "WINDOWS_LOGIN"
	PrincipalServerRole               PrincipalType = "SERVER_ROLE"
	PrincipalCertificateMappedLogin   PrincipalType = "CERTIFICATE_MAPPED_LOGIN"
	PrincipalAsymmetricKeyMappedLogin PrincipalType = "ASYMMETRIC_KEY_MAPPED_LOGIN"
	PrincipalExternalLogin            PrincipalType = "EXTERNAL_LOGIN"
	PrincipalExternalGroup            PrincipalType = "EXTERNAL_GROUP"

	// Either scope.
	PrincipalWindowsGroup PrincipalType = "WINDOWS_GROUP"

	// Database principals.
	PrincipalSQLUser                 PrincipalType = "SQL_USER"
	PrincipalWindowsUser             PrincipalType = "WINDOWS_USER"
	PrincipalDatabaseRole            PrincipalType = "DATABASE_ROLE"
	PrincipalApplicationRole         PrincipalType = "APPLICATION_ROLE"
	PrincipalCertificateMappedUser   PrincipalType = "CERTIFICATE_MAPPED_USER"
	PrincipalAsymmetricKeyMappedUser PrincipalType = "ASYMMETRIC_KEY_MAPPED_USER"
	PrincipalExternalUser            PrincipalType = "EXTERNAL_USER"
	PrincipalExternalGroups          PrincipalType = "EXTERNAL_GROUPS"
)

// ObjectPermission represents a single permission on a securable.
type ObjectPermission string

const (
	PermSelect             ObjectPermission = "SELECT"
	PermInsert             ObjectPermission = "INSERT"
	PermUpdate             ObjectPermission = "UPDATE"
	PermDelete             ObjectPermission = "DELETE"
	PermExecute            ObjectPermission = "EXECUTE"
	PermControl            ObjectPermission = "CONTROL"
	PermView               ObjectPermission = "VIEW DEFINITION"
	PermAlter              ObjectPermission = "ALTER"
	PermReferences         ObjectPermission = "REFERENCES"
	PermTakeOwnership      ObjectPermission = "TAKE OWNERSHIP"
	PermViewChangeTracking ObjectPermission = "VIEW CHANGE TRACKING"
)

// DatabasePermission is a database-scoped permission name — "CONNECT",
// "CREATE TABLE", "ALTER ANY USER". GRANT/DENY/REVOKE refuse a name
// outside the allowlist DatabasePermissionNames returns, since a permission
// name can be neither quoted nor bound as a parameter.
type DatabasePermission string

// ServerPermission is a server-scoped permission name — "CONNECT SQL",
// "VIEW SERVER STATE", "CONTROL SERVER" — allowlisted the same way, by
// ServerPermissionNames.
type ServerPermission string

// BackupAction mirrors SQL Server backup types.
type BackupAction string

const (
	BackupActionDatabase     BackupAction = "DATABASE"
	BackupActionLog          BackupAction = "LOG"
	BackupActionFiles        BackupAction = "FILES"
	BackupActionDifferential BackupAction = "DATABASE_DIFFERENTIAL"
)

var backupActionNames = map[BackupAction]bool{
	BackupActionDatabase: true, BackupActionLog: true, BackupActionFiles: true,
	BackupActionDifferential: true,
}

// validBackupAction reports whether a is a recognized backup/restore action.
func validBackupAction(a BackupAction) bool { return backupActionNames[a] }

// BackupSetType is what a backup set holds, as RESTORE HEADERONLY and msdb's
// backupset record it — seven kinds, against BackupAction's four ways of
// writing one. It replaced a BackupAction field on BackupHeader and
// BackupInfo on 2026-10-09: that field could not name a partial,
// differential-file or differential-partial set, and read them as a full
// (or, for msdb's G/P/Q, as the empty value every caller labelled "Full"), so
// a differential was offered for restore as a full backup.
//
// The zero value is a type gosmo does not recognise, or one not recorded.
type BackupSetType string

const (
	BackupSetDatabase            BackupSetType = "Database"             // header 1, msdb D
	BackupSetLog                 BackupSetType = "Log"                  // header 2, msdb L
	BackupSetFile                BackupSetType = "File"                 // header 4, msdb F
	BackupSetDifferential        BackupSetType = "Differential"         // header 5, msdb I
	BackupSetDifferentialFile    BackupSetType = "Differential File"    // header 6, msdb G
	BackupSetPartial             BackupSetType = "Partial"              // header 7, msdb P
	BackupSetDifferentialPartial BackupSetType = "Differential Partial" // header 8, msdb Q
)

// backupSetTypeFromHeader maps RESTORE HEADERONLY's numeric BackupType
// column; 3 is unassigned.
func backupSetTypeFromHeader(n int) BackupSetType {
	switch n {
	case 1:
		return BackupSetDatabase
	case 2:
		return BackupSetLog
	case 4:
		return BackupSetFile
	case 5:
		return BackupSetDifferential
	case 6:
		return BackupSetDifferentialFile
	case 7:
		return BackupSetPartial
	case 8:
		return BackupSetDifferentialPartial
	}
	return ""
}

// backupSetTypeFromHistory maps msdb.dbo.backupset.type.
func backupSetTypeFromHistory(letter string) BackupSetType {
	switch letter {
	case "D":
		return BackupSetDatabase
	case "L":
		return BackupSetLog
	case "F":
		return BackupSetFile
	case "I":
		return BackupSetDifferential
	case "G":
		return BackupSetDifferentialFile
	case "P":
		return BackupSetPartial
	case "Q":
		return BackupSetDifferentialPartial
	}
	return ""
}

// IsDifferential reports whether the set holds only the extents changed since
// its base — a differential of the database, of files, or of a partial
// backup. Restoring one needs that base restored first, WITH NORECOVERY.
func (t BackupSetType) IsDifferential() bool {
	return t == BackupSetDifferential || t == BackupSetDifferentialFile || t == BackupSetDifferentialPartial
}

// RestoreVerb is the RestoreOptions.Action that restores a set of this type:
// BackupActionLog for a log backup, BackupActionDatabase for every other —
// differential, file and partial sets are all read by RESTORE DATABASE.
// RESTORE DATABASE of a log backup is refused by the server.
func (t BackupSetType) RestoreVerb() BackupAction {
	if t == BackupSetLog {
		return BackupActionLog
	}
	return BackupActionDatabase
}

// PlacesFiles reports whether restoring a set of this type lays the
// database's files down, so that MOVE clauses decide where: a full or partial
// backup, the first set of a restore sequence. Every other set is restored
// onto files an earlier restore already placed. The zero value counts as
// placing files, so a set of an unrecognised type is planned as a full one.
func (t BackupSetType) PlacesFiles() bool {
	return t == BackupSetDatabase || t == BackupSetPartial || t == ""
}

// RestoreRecovery is the state a restore leaves the database in: RESTORE's
// RECOVERY, NORECOVERY and STANDBY, which are one choice rather than three
// independent settings. They were three RestoreOptions fields until
// 2026-09-22, and setting two of them together built a statement with one
// silently dropped.
type RestoreRecovery string

const (
	// RestoreRecoveryDefault writes no clause, which SQL Server reads as
	// RECOVERY.
	RestoreRecoveryDefault RestoreRecovery = ""
	// RestoreWithRecovery brings the database online; no further backups can
	// be applied to it.
	RestoreWithRecovery RestoreRecovery = "RECOVERY"
	// RestoreWithNoRecovery leaves the database RESTORING, to apply a
	// differential or log backup next.
	RestoreWithNoRecovery RestoreRecovery = "NORECOVERY"
	// RestoreWithStandBy leaves the database read-only between log restores,
	// undoing uncommitted transactions into RestoreOptions.StandByFile, which
	// it requires.
	RestoreWithStandBy RestoreRecovery = "STANDBY"
)

var restoreRecoveryNames = map[RestoreRecovery]bool{
	RestoreRecoveryDefault: true, RestoreWithRecovery: true,
	RestoreWithNoRecovery: true, RestoreWithStandBy: true,
}

// ============================================================
// Shared value types
// ============================================================

// ColumnDefault represents a column default constraint.
type ColumnDefault struct {
	Name       string
	Definition string // e.g. "(getdate())" or "((0))"
}

// FileGroup represents a SQL Server filegroup.
type FileGroup struct {
	db   *Database
	Name string

	// Type is sys.filegroups.type_desc: "ROWS_FILEGROUP",
	// "FILESTREAM_DATA_FILEGROUP" or "MEMORY_OPTIMIZED_DATA_FILEGROUP". It
	// decides what a file added to the group becomes — ALTER DATABASE ADD FILE
	// has no file-type keyword, so the same clause makes a FILESTREAM file in a
	// FILESTREAM filegroup and an ordinary data file in a ROWS one.
	Type FileGroupType

	// IsDefault is per filegroup *type*, not per database: a database with a
	// FILESTREAM filegroup reports one default ROWS filegroup and one default
	// FILESTREAM filegroup, both true.
	IsDefault  bool
	IsReadOnly bool
	// Files are the filegroup's files as Database.Files reads them, in
	// file_id order; empty for a filegroup with no files yet. FileGroup and
	// every size field are filled in, so a file found here and the same file
	// from Files compare equal field for field.
	Files []*DatabaseFileInfo
}

// FileGroupType is a filegroup's type_desc, as sys.filegroups reports it.
type FileGroupType string

const (
	RowsFileGroup            FileGroupType = "ROWS_FILEGROUP"
	FileStreamFileGroup      FileGroupType = "FILESTREAM_DATA_FILEGROUP"
	MemoryOptimizedFileGroup FileGroupType = "MEMORY_OPTIMIZED_DATA_FILEGROUP"
)

// IsFileStream reports whether files added to this filegroup are FILESTREAM
// data files, which take neither SIZE nor FILEGROWTH (SQL Server error 5509)
// and whose FILENAME is a directory rather than a file.
func (fg *FileGroup) IsFileStream() bool { return fg.Type == FileStreamFileGroup }

// Database returns the database the filegroup belongs to.
func (fg *FileGroup) Database() *Database { return fg.db }

// ServerInfo holds basic information about the connected SQL Server instance.
type ServerInfo struct {
	Name           string
	Edition        string
	ProductVersion string
	ProductLevel   string
	VersionMajor   int
	VersionMinor   int
	VersionBuild   int
	Collation      string
	IsClustered    bool
	IsHADREnabled  bool
	IsSingleUser   bool
	// EngineEdition is SERVERPROPERTY('EngineEdition'). Prefer the
	// derivations — IsAzure (what every version gate wants, since an Azure
	// edition's ProductVersion says nothing about what the instance can do),
	// IsDatabaseScoped, IsManagedInstance — to comparing it with an Engine*
	// constant.
	EngineEdition EngineEdition
	// OSVersion is @@VERSION verbatim: the multi-line SQL Server product
	// banner, whose last line names the host OS. Despite the name it is not
	// an OS version string, and it is unfit for a fixed-width label/value row
	// — the first line alone is longer than most. Platform is the parsed OS
	// family. A real OS string would be a new field, never a change of
	// meaning here.
	OSVersion string
	// Platform is the host operating system family — "Windows" or "Linux",
	// or "Azure" for an Azure edition, whose banner names no host OS and
	// whose host is not the caller's to see. Derived from @@VERSION rather
	// than sys.dm_os_host_info so it is populated on pre-2017 instances too.
	// Empty if @@VERSION names none of the three.
	Platform       string
	MaxConnections int

	// PhysicalMemoryMB and LogicalCPUCount come from sys.dm_os_sys_info and
	// are zero when SysInfoUnavailable is set. Read that flag before showing
	// either: zero there means "not readable", not "none".
	PhysicalMemoryMB int64
	LogicalCPUCount  int

	// SysInfoUnavailable reports that sys.dm_os_sys_info could not be read,
	// leaving PhysicalMemoryMB and LogicalCPUCount at zero. The usual cause
	// is a login without VIEW SERVER STATE (VIEW SERVER PERFORMANCE STATE on
	// SQL Server 2022 and later), which every other field here survives — a
	// db_owner with no server-level rights connects fine and gets everything
	// but these two.
	SysInfoUnavailable bool

	DefaultDataPath   string
	DefaultLogPath    string
	DefaultBackupPath string

	// Login is SUSER_NAME() as the connect saw it: the login the pool's
	// sessions authenticate as, which for Windows and Entra sign-ins is not
	// what ConnectionOptions.User held (often empty). CurrentLogin reads it
	// again. Empty if the server returned NULL.
	Login string
}

// IsAzure reports whether the connected instance is one of the Azure-hosted
// engine editions — SQL Database, Managed Instance, Synapse, SQL Edge, Fabric.
// On those, VersionMajor is a fixed number Azure returns for compatibility (12
// on a Managed Instance) and is not the feature level; read it for display
// only.
func (i *ServerInfo) IsAzure() bool {
	return i != nil && i.EngineEdition.IsAzure()
}

// IsDatabaseScoped reports whether the connection is to a single-database
// engine (EngineEdition.IsDatabaseScoped). A nil ServerInfo is not: with
// nothing read, the instance is assumed, as everywhere else.
func (i *ServerInfo) IsDatabaseScoped() bool {
	return i != nil && i.EngineEdition.IsDatabaseScoped()
}

// IsManagedInstance reports whether the connection is to Azure SQL Managed
// Instance: an instance (msdb, Agent, server scope) with Azure's limits on
// files, backups and ALTER DATABASE.
func (i *ServerInfo) IsManagedInstance() bool {
	return i != nil && i.EngineEdition == EngineAzureManagedInst
}

// IsFabricSQLDatabase reports whether the connection is to SQL database in
// Fabric: Azure SQL Database's engine (IsDatabaseScoped), with refusals of its
// own — ALTER INDEX ALL among them (Table.RebuildAllIndexesScript).
func (i *ServerInfo) IsFabricSQLDatabase() bool {
	return i != nil && i.EngineEdition == EngineFabricSQLDatabase
}

// IsWindows reports whether the server host uses Windows path conventions.
// Platform is the direct answer; for an instance that reported none, or an
// Azure one, the default backup path decides, a Windows path being
// recognizable by its backslashes. A nil ServerInfo is not Windows.
func (i *ServerInfo) IsWindows() bool {
	if i == nil {
		return false
	}
	switch i.Platform {
	case "Windows":
		return true
	case "Linux":
		return false
	}
	return strings.Contains(i.DefaultBackupPath, `\`)
}

// SupportsBackupCompression reports whether the edition accepts BACKUP ...
// WITH COMPRESSION: Enterprise and Developer (EngineEdition 3), Standard (2)
// but not Web, which shares Standard's EngineEdition and is told apart only by
// the Edition string, and Managed Instance (8). Express (4) and the rest
// refuse the clause with Msg 1844. NO_COMPRESSION is accepted everywhere, so
// this gates only forcing compression on.
//
// A nil ServerInfo answers true: with nothing to go on, a caller offers the
// option and lets the server's refusal speak, rather than hiding it.
func (i *ServerInfo) SupportsBackupCompression() bool {
	if i == nil {
		return true
	}
	switch i.EngineEdition {
	case EngineEnterprise, EngineAzureManagedInst:
		return true
	case EngineStandard:
		return !strings.Contains(strings.ToLower(i.Edition), "web")
	}
	return false
}

// SupportsOnlineIndexOperations reports whether the edition accepts
// ONLINE = ON in index DDL (ALTER INDEX ... REBUILD, CREATE INDEX): Enterprise
// and Developer (EngineEdition 3), Azure SQL Database (5), Managed Instance
// (8) and SQL database in Fabric (12, Azure SQL Database's engine). Standard, Web and Express refuse it with Msg 1712, and so do
// the other Azure engines. OFFLINE is accepted everywhere, so this gates only
// asking for an online operation.
//
// A nil ServerInfo answers true, as SupportsBackupCompression does.
func (i *ServerInfo) SupportsOnlineIndexOperations() bool {
	if i == nil {
		return true
	}
	switch i.EngineEdition {
	case EngineEnterprise, EngineAzureSQLDatabase, EngineAzureManagedInst, EngineFabricSQLDatabase:
		return true
	}
	return false
}

// SupportsShrinkLowPriority reports whether DBCC SHRINKDATABASE and DBCC
// SHRINKFILE accept WITH WAIT_AT_LOW_PRIORITY: SQL Server 2022 (16) and
// later, and the Azure editions, whose VersionMajor is not a feature level
// (see IsAzure). Earlier versions refuse the clause as a syntax error.
//
// A nil ServerInfo answers true, as SupportsBackupCompression does.
func (i *ServerInfo) SupportsShrinkLowPriority() bool {
	return majorAtLeast(i.featureMajor(), SQLServer2022)
}

// SupportsStatisticsAutoDrop reports whether CREATE STATISTICS accepts
// AUTO_DROP = ON and sys.stats reports it: SQL Server 2022 (16) and later,
// and the Azure editions. A nil ServerInfo answers true, as
// SupportsBackupCompression does.
func (i *ServerInfo) SupportsStatisticsAutoDrop() bool {
	return majorAtLeast(i.featureMajor(), SQLServer2022)
}

// persistSampleBuilds are the builds that backported PERSIST_SAMPLE_PERCENT
// and sys.dm_db_stats_properties.persisted_sample_percent: 2016 SP1 CU4
// (13.0.4446) and 2017 CU1 (14.0.3006). 2019 has it from RTM.
var persistSampleBuilds = buildFloors{SQLServer2016: 4446, SQLServer2017: 3006}

// SupportsPersistSamplePercent reports whether CREATE STATISTICS accepts
// PERSIST_SAMPLE_PERCENT = ON and the persisted percent can be read back:
// SQL Server 2019 and later, 2016 from 13.0.4446 and 2017 from 14.0.3006
// (14.0.2150, RTM plus GDR, lacks it), and the Azure editions. A nil
// ServerInfo answers true, as SupportsBackupCompression does.
func (i *ServerInfo) SupportsPersistSamplePercent() bool {
	return backportedAtLeast(i, SQLServer2019, persistSampleBuilds)
}

// minimumServerBuild is the build of MinimumServerVersion that gosmo needs:
// 13.0.4001, SQL Server 2016 SP1.
const minimumServerBuild = 4001

// Supported reports whether the connected instance is one gosmo supports:
// MinimumServerVersion (SQL Server 2016 SP1) or later. An older instance
// connects fine and then fails read by read with "Invalid column name", so a
// caller checks this once on connect and warns rather than refusing — most
// reads still work.
//
// An Azure edition, an unread version and a nil ServerInfo answer true, the
// "0 = newest" rule every version gate follows (majorAtLeast).
func (i *ServerInfo) Supported() bool {
	major := i.featureMajor()
	if majorBefore(major, MinimumServerVersion) {
		return false
	}
	return i == nil || i.VersionMajor != int(MinimumServerVersion) || i.VersionBuild >= minimumServerBuild
}

// BackupInfo holds metadata about a specific database backup.
type BackupInfo struct {
	DatabaseName  string
	BackupSetName string
	Description   string
	SetType       BackupSetType
	// IsCopyOnly marks a COPY_ONLY backup, taken outside the backup
	// sequence: a copy-only full is no differential's base, and a copy-only
	// log does not truncate the log.
	IsCopyOnly   bool
	BackupStart  time.Time
	BackupFinish time.Time
	BackupSize   int64
	// DeviceName is Devices[0], kept for the common single-file backup.
	DeviceName string
	// Devices is every media family the set was written to, in
	// family_sequence_number order — one path for a plain backup, several for
	// a striped one, and a RESTORE has to name them all. Mirrors are left
	// out: any one mirror is a complete copy, and the first is the one read.
	Devices []string
	// Position is the set's place on its media (RESTORE's WITH FILE = n). A
	// file written with NOINIT holds one set per backup appended to it, and
	// a RESTORE that leaves the clause off reads set 1, the oldest.
	Position int
	// BackupSetID and MediaSetID are msdb's keys for the set and its media.
	BackupSetID int64
	MediaSetID  int
	// MirrorCount is how many mirrored copies the media set has, 1 when it
	// is not mirrored.
	MirrorCount        int
	UserName           string
	ServerName         string
	DatabaseVersion    int
	CompatibilityLevel CompatibilityLevel
	// FirstLSN and LastLSN bound the log the set holds. A log backup's
	// FirstLSN is the LastLSN of the log backup before it, which is how a log
	// chain is followed (PlanRestore). Both are msdb's numeric(25,0) as
	// decimal text, "" when NULL: compare them with CompareLSN, never as
	// strings.
	FirstLSN, LastLSN string
	// BackupSetGUID is msdb's backup_set_uuid for the set. DifferentialBaseGUID
	// is, for a differential, the BackupSetGUID of the full backup it was
	// taken against — the only full it restores onto — and "" otherwise.
	BackupSetGUID, DifferentialBaseGUID string
	// FirstRecoveryForkGUID and LastRecoveryForkGUID are the recovery forks
	// the set starts and ends on (msdb's first_/last_recovery_fork_guid), ""
	// when NULL. A restore WITH RECOVERY to an earlier point starts a new
	// fork, and the backups taken after it overlap the abandoned timeline's
	// LSNs, so LSNs alone cannot tell the two apart (PlanRestore). The two
	// differ only on the set that crosses into a new fork; its ForkPointLSN
	// is where it left the parent fork (msdb's fork_point_lsn, decimal text
	// like FirstLSN, "" when NULL).
	FirstRecoveryForkGUID, LastRecoveryForkGUID string
	ForkPointLSN                                string
}
