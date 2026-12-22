package gosmo

import "strings"

// policy_eval_props.go says how policy_evaluate.go reads each facet property.
// The expressions are SMO's own (its SqlEnum XML), so a value is the one SSMS
// compares. TestLivePolicyFacetValues compares them with the answers of
// Microsoft's library.

// policyProp is how to read a property. A property with no entry in the maps
// below is not evaluated.
type policyProp struct {
	// expr is over the alias of the source: dtb for sys.databases, log for
	// sys.server_principals, none for the server.
	expr string
	// since is the first version that has the property, 0 for every one.
	since ServerVersion
	// batch are the statements that fill the variables the expression reads.
	batch []string
	// inside marks an expression to run in the database itself, where dtb is
	// its own row. closed marks one to run there when the database closes
	// itself: the server does not know the value while it is closed.
	inside, closed bool
	// neverIsZero turns a NULL date into .NET's first day, as SMO does for a
	// backup that never ran.
	neverIsZero bool
}

func policyScopedConfig(name, column, none string) policyProp {
	return policyProp{inside: true, expr: "(SELECT ISNULL(CAST(c." + column + " AS int), " + none +
		") FROM sys.database_scoped_configurations c WHERE c.name = N'" + name + "')"}
}

func policyBackup(kind string) policyProp {
	return policyProp{neverIsZero: true, expr: "(SELECT MAX(b.backup_finish_date) FROM msdb.dbo.backupset b" +
		" WHERE b.type = '" + kind + "' AND DB_ID(b.database_name) = dtb.database_id)"}
}

// policyContained is an option a contained database has of its own; the others
// have the server's.
func policyContained(column, option string) policyProp {
	return policyProp{expr: "CASE dtb.containment WHEN 0 THEN " + policyConfigValue(option) + " ELSE dtb." + column + " END"}
}

func policyMirroring(expr string) policyProp {
	return policyProp{expr: "(SELECT " + expr + " FROM sys.database_mirroring dmi WHERE dmi.database_id = dtb.database_id)"}
}

func policyChangeTracking(expr string) policyProp {
	return policyProp{expr: "ISNULL((SELECT " + expr + " FROM sys.change_tracking_databases ctb WHERE ctb.database_id = dtb.database_id), 0)"}
}

// policyConfigValue is an sp_configure option in use, 0 where the server does
// not have it.
func policyConfigValue(option string) string {
	return "ISNULL((SELECT CAST(cfg.value_in_use AS int) FROM sys.configurations cfg WHERE cfg.name = N'" + option + "'), 0)"
}

// policyPages is a sum over the database's allocation units, in KB.
func policyPages(sum string) string {
	return "(SELECT CAST(SUM(" + sum + ") AS float) * 8 FROM sys.partitions p JOIN sys.allocation_units a ON a.container_id = p.partition_id" +
		" LEFT JOIN sys.internal_tables it ON it.object_id = p.object_id)"
}

const policyDataPages = "CASE WHEN it.internal_type IN (202, 204, 207, 211, 212, 213, 214, 215, 216) THEN 0" +
	" WHEN a.type <> 1 THEN a.used_pages WHEN p.index_id < 2 THEN a.data_pages ELSE 0 END"

var policyDatabaseProps = map[string]policyProp{
	"AcceleratedRecoveryEnabled":             {expr: "dtb.is_accelerated_database_recovery_on", since: SQLServer2019},
	"ActiveConnections":                      {expr: "(SELECT COUNT(*) FROM sys.sysprocesses p WHERE p.dbid = dtb.database_id)"},
	"AnsiNullDefault":                        {expr: "dtb.is_ansi_null_default_on"},
	"AnsiNullsEnabled":                       {expr: "dtb.is_ansi_nulls_on"},
	"AnsiPaddingEnabled":                     {expr: "dtb.is_ansi_padding_on"},
	"AnsiWarningsEnabled":                    {expr: "dtb.is_ansi_warnings_on"},
	"ArithmeticAbortEnabled":                 {expr: "dtb.is_arithabort_on"},
	"AutoClose":                              {expr: "dtb.is_auto_close_on"},
	"AutoCreateIncrementalStatisticsEnabled": {expr: "dtb.is_auto_create_stats_incremental_on"},
	"AutoCreateStatisticsEnabled":            {expr: "dtb.is_auto_create_stats_on"},
	"AutoShrink":                             {expr: "dtb.is_auto_shrink_on"},
	"AutoUpdateStatisticsAsync":              {expr: "dtb.is_auto_update_stats_async_on"},
	"AutoUpdateStatisticsEnabled":            {expr: "dtb.is_auto_update_stats_on"},
	"AvailabilityDatabaseSynchronizationState": {expr: "(SELECT MAX(rs.synchronization_state) FROM sys.dm_hadr_database_replica_states rs" +
		" WHERE rs.database_id = dtb.database_id AND rs.is_local = 1)"},
	"AvailabilityGroupName": {expr: "ISNULL((SELECT ag.name FROM sys.availability_replicas ar JOIN sys.availability_groups ag" +
		" ON ag.group_id = ar.group_id WHERE ar.replica_id = dtb.replica_id), N'')"},
	"BrokerEnabled": {expr: "dtb.is_broker_enabled"},
	"CaseSensitive": {closed: true, expr: "CASE WHEN dtb.collation_name IS NULL THEN NULL" +
		" WHEN CHARINDEX(N'_CS_', dtb.collation_name) > 0 OR CHARINDEX(N'_BIN', dtb.collation_name) > 0 THEN 1 ELSE 0 END"},
	"CatalogCollation":                   {expr: "dtb.catalog_collation_type", since: SQLServer2019},
	"ChangeTrackingAutoCleanUp":          policyChangeTracking("CAST(ctb.is_auto_cleanup_on AS int)"),
	"ChangeTrackingEnabled":              policyChangeTracking("1"),
	"ChangeTrackingRetentionPeriod":      policyChangeTracking("ctb.retention_period"),
	"ChangeTrackingRetentionPeriodUnits": policyChangeTracking("ctb.retention_period_units"),
	"CloseCursorsOnCommitEnabled":        {expr: "dtb.is_cursor_close_on_commit_on"},
	"Collation":                          {expr: "dtb.collation_name", closed: true},
	"CompatibilityLevel":                 {expr: "dtb.compatibility_level", closed: true},
	"ConcatenateNullYieldsNull":          {expr: "dtb.is_concat_null_yields_null_on"},
	"ContainmentType":                    {expr: "dtb.containment"},
	"CreateDate":                         {expr: "dtb.create_date"},
	"DataSpaceUsage":                     {inside: true, expr: policyPages(policyDataPages)},
	"DatabaseGuid":                       {expr: "(SELECT drs.database_guid FROM sys.database_recovery_status drs WHERE drs.database_id = dtb.database_id)"},
	"DatabaseOwnershipChaining":          {expr: "dtb.is_db_chaining_on"},
	"DatabaseSnapshotBaseName":           {expr: "ISNULL(DB_NAME(dtb.source_database_id), N'')"},
	"DateCorrelationOptimization":        {expr: "dtb.is_date_correlation_on"},
	"DboLogin":                           {inside: true, expr: "IS_MEMBER(N'db_owner')"},
	"DefaultFileGroup":                   {inside: true, expr: "(SELECT TOP 1 ds.name FROM sys.data_spaces ds WHERE ds.is_default = 1 AND ds.type = 'FG')"},
	"DefaultFileStreamFileGroup": {inside: true,
		expr: "ISNULL((SELECT MIN(ds.name) FROM sys.data_spaces ds WHERE ds.is_default = 1 AND ds.type = 'FD'), N'')"},
	"DefaultFullTextCatalog": {inside: true, expr: "ISNULL((SELECT TOP 1 ftc.name FROM sys.fulltext_catalogs ftc WHERE ftc.is_default = 1), N'')"},
	"DefaultSchema":          {inside: true, expr: "SCHEMA_NAME()"},
	"DelayedDurability":      {expr: "dtb.delayed_durability", closed: true},
	"EncryptionEnabled":      {expr: "dtb.is_encrypted"},
	"FilestreamDirectoryName": {expr: "ISNULL((SELECT fs.directory_name FROM sys.database_filestream_options fs" +
		" WHERE fs.database_id = dtb.database_id), N'')"},
	"FilestreamNonTransactedAccess": {expr: "ISNULL((SELECT fs.non_transacted_access FROM sys.database_filestream_options fs" +
		" WHERE fs.database_id = dtb.database_id), 0)"},
	"HasDatabaseEncryptionKey": {expr: "CASE WHEN EXISTS (SELECT 1 FROM sys.dm_database_encryption_keys dek" +
		" WHERE dek.database_id = dtb.database_id) THEN 1 ELSE 0 END"},
	"HasFileInCloud": {inside: true, expr: "CASE WHEN EXISTS (SELECT 1 FROM sys.database_files f WHERE f.state = 0" +
		" AND f.physical_name LIKE N'https%' COLLATE SQL_Latin1_General_CP1_CI_AS) THEN 1 ELSE 0 END"},
	"HasMemoryOptimizedObjects":               {inside: true, expr: "CASE WHEN EXISTS (SELECT 1 FROM sys.filegroups fg WHERE fg.type = 'FX') THEN 1 ELSE 0 END"},
	"HonorBrokerPriority":                     {expr: "dtb.is_honor_broker_priority_on"},
	"ID":                                      {expr: "dtb.database_id"},
	"IndexSpaceUsage":                         {inside: true, expr: policyPages("a.used_pages - " + policyDataPages)},
	"IsAccessible":                            {expr: "HAS_DBACCESS(dtb.name)"},
	"IsDatabaseSnapshot":                      {expr: "ISNULL(dtb.source_database_id, 0)"},
	"IsDatabaseSnapshotBase":                  {expr: "(SELECT COUNT(*) FROM sys.databases snap WHERE snap.source_database_id = dtb.database_id)"},
	"IsDbAccessAdmin":                         {inside: true, expr: "IS_MEMBER(N'db_accessadmin')"},
	"IsDbBackupOperator":                      {inside: true, expr: "IS_MEMBER(N'db_backupoperator')"},
	"IsDbDatareader":                          {inside: true, expr: "IS_MEMBER(N'db_datareader')"},
	"IsDbDatawriter":                          {inside: true, expr: "IS_MEMBER(N'db_datawriter')"},
	"IsDbDdlAdmin":                            {inside: true, expr: "IS_MEMBER(N'db_ddladmin')"},
	"IsDbDenyDatareader":                      {inside: true, expr: "IS_MEMBER(N'db_denydatareader')"},
	"IsDbDenyDatawriter":                      {inside: true, expr: "IS_MEMBER(N'db_denydatawriter')"},
	"IsDbOwner":                               {inside: true, expr: "IS_MEMBER(N'db_owner')"},
	"IsDbSecurityAdmin":                       {inside: true, expr: "IS_MEMBER(N'db_securityadmin')"},
	"IsFabricDatabase":                        {expr: "0"},
	"IsFullTextEnabled":                       {expr: "dtb.is_fulltext_enabled"},
	"IsLedger":                                {expr: "dtb.is_ledger_on", since: SQLServer2022},
	"IsMailHost":                              {inside: true, expr: "(SELECT COUNT(*) FROM sys.services sv WHERE sv.name = N'InternalMailService')"},
	"IsManagementDataWarehouse":               {inside: true, expr: "(SELECT COUNT(*) FROM sys.extended_properties ep WHERE ep.name = N'Microsoft_DataCollector_MDW_Version')"},
	"IsMirroringEnabled":                      policyMirroring("CASE WHEN dmi.mirroring_partner_name IS NULL THEN 0 ELSE 1 END"),
	"IsParameterizationForced":                {expr: "dtb.is_parameterization_forced"},
	"IsReadCommittedSnapshotOn":               {expr: "dtb.is_read_committed_snapshot_on"},
	"IsSqlDw":                                 {expr: "0"},
	"IsSystemObject":                          {expr: "CASE WHEN dtb.name IN (N'master', N'model', N'msdb', N'tempdb') THEN 1 ELSE dtb.is_distributor END"},
	"IsUpdateable":                            {expr: "CASE LOWER(CONVERT(nvarchar(128), DATABASEPROPERTYEX(dtb.name, 'Updateability'))) WHEN N'read_write' THEN 1 ELSE 0 END"},
	"LastBackupDate":                          policyBackup("D"),
	"LastDifferentialBackupDate":              policyBackup("I"),
	"LastGoodCheckDbTime":                     {expr: "ISNULL(CAST(DATABASEPROPERTYEX(dtb.name, 'LastGoodCheckDbTime') AS datetime), 0)"},
	"LastLogBackupDate":                       policyBackup("L"),
	"LegacyCardinalityEstimation":             policyScopedConfig("LEGACY_CARDINALITY_ESTIMATION", "value", "0"),
	"LegacyCardinalityEstimationForSecondary": policyScopedConfig("LEGACY_CARDINALITY_ESTIMATION", "value_for_secondary", "2"),
	"LocalCursorsDefault":                     {expr: "dtb.is_local_cursor_default"},
	"LogReuseWaitStatus":                      {expr: "ISNULL(dtb.log_reuse_wait, 0)"},
	"MaxDop":                                  policyScopedConfig("MAXDOP", "value", "0"),
	"MemoryAllocatedToMemoryOptimizedObjectsInKB": {inside: true,
		expr: "ISNULL((SELECT SUM(ms.memory_allocated_for_table_kb) + SUM(ms.memory_allocated_for_indexes_kb) FROM sys.dm_db_xtp_table_memory_stats ms), 0)"},
	"MemoryUsedByMemoryOptimizedObjectsInKB": {inside: true,
		expr: "ISNULL((SELECT SUM(ms.memory_used_by_table_kb) + SUM(ms.memory_used_by_indexes_kb) FROM sys.dm_db_xtp_table_memory_stats ms), 0)"},
	"MirroringFailoverLogSequenceNumber": policyMirroring("ISNULL(dmi.mirroring_failover_lsn, 0)"),
	"MirroringID":                        policyMirroring("ISNULL(dmi.mirroring_guid, '00000000-0000-0000-0000-000000000000')"),
	"MirroringPartner":                   policyMirroring("ISNULL(dmi.mirroring_partner_name, N'')"),
	"MirroringPartnerInstance":           policyMirroring("ISNULL(dmi.mirroring_partner_instance, N'')"),
	"MirroringRedoQueueMaxSize":          policyMirroring("ISNULL(CASE dmi.mirroring_redo_queue_type WHEN N'UNLIMITED' THEN 0 ELSE dmi.mirroring_redo_queue END, 0)"),
	"MirroringRoleSequence":              policyMirroring("ISNULL(dmi.mirroring_role_sequence, 0)"),
	"MirroringSafetyLevel":               policyMirroring("ISNULL(dmi.mirroring_safety_level + 1, 0)"),
	"MirroringSafetySequence":            policyMirroring("ISNULL(dmi.mirroring_safety_sequence, 0)"),
	"MirroringStatus":                    policyMirroring("ISNULL(dmi.mirroring_state + 1, 0)"),
	"MirroringTimeout":                   policyMirroring("ISNULL(dmi.mirroring_connection_timeout, 0)"),
	"MirroringWitness":                   policyMirroring("ISNULL(dmi.mirroring_witness_name, N'')"),
	"MirroringWitnessStatus":             policyMirroring("ISNULL(dmi.mirroring_witness_state + 1, 0)"),
	"Name":                               {expr: "dtb.name"},
	"NestedTriggersEnabled":              policyContained("is_nested_triggers_on", "nested triggers"),
	"NumericRoundAbortEnabled":           {expr: "dtb.is_numeric_roundabort_on"},
	"Owner":                              {expr: "ISNULL(SUSER_SNAME(dtb.owner_sid), N'')"},
	"PageVerify":                         {expr: "dtb.page_verify_option"},
	"ParameterSniffing":                  policyScopedConfig("PARAMETER_SNIFFING", "value", "0"),
	"ParameterSniffingForSecondary":      policyScopedConfig("PARAMETER_SNIFFING", "value_for_secondary", "2"),
	"PersistentVersionStoreFileGroup": {inside: true, since: SQLServer2019, expr: "ISNULL((SELECT fg.name FROM sys.dm_tran_persistent_version_store_stats pvs" +
		" JOIN sys.filegroups fg ON fg.data_space_id = pvs.pvs_filegroup_id WHERE pvs.database_id = dtb.database_id), N'')"},
	"PersistentVersionStoreSizeKB": {since: SQLServer2019, expr: "ISNULL((SELECT pvs.persistent_version_store_size_kb" +
		" FROM sys.dm_tran_persistent_version_store_stats pvs WHERE pvs.database_id = dtb.database_id), 0)"},
	"PrimaryFilePath": {expr: "ISNULL((SELECT " + policyDirectory("mf.physical_name") + " FROM sys.master_files mf" +
		" WHERE mf.database_id = dtb.database_id AND mf.data_space_id = 1 AND mf.file_id = 1), N'')"},
	"QueryOptimizerHotfixes":             policyScopedConfig("QUERY_OPTIMIZER_HOTFIXES", "value", "0"),
	"QueryOptimizerHotfixesForSecondary": policyScopedConfig("QUERY_OPTIMIZER_HOTFIXES", "value_for_secondary", "2"),
	"QuotedIdentifiersEnabled":           {expr: "dtb.is_quoted_identifier_on"},
	"ReadOnly":                           {expr: "dtb.is_read_only"},
	"RecoveryForkGuid":                   {expr: "(SELECT drs.recovery_fork_guid FROM sys.database_recovery_status drs WHERE drs.database_id = dtb.database_id)"},
	"RecoveryModel":                      {expr: "dtb.recovery_model"},
	"RecursiveTriggersEnabled":           {expr: "dtb.is_recursive_triggers_on"},
	"RemoteDataArchiveEnabled":           {expr: "dtb.is_remote_data_archive_enabled"},
	"ReplicationOptions":                 {expr: "dtb.is_published * 1 + dtb.is_subscribed * 2 + dtb.is_merge_published * 4"},
	"ServiceBrokerGuid":                  {expr: "dtb.service_broker_guid"},
	"Size":                               {inside: true, expr: "(SELECT SUM(CAST(f.size AS float)) * 8 / 1024 FROM sys.database_files f WHERE f.type IN (0, 1, 2, 3, 4))"},
	"SnapshotIsolationState":             {expr: "dtb.snapshot_isolation_state"},
	"SpaceAvailable": {inside: true, expr: "(SELECT CASE WHEN x.kb < 0 THEN 0 ELSE x.kb END FROM (SELECT" +
		" ((SELECT SUM(CAST(f.size AS float)) FROM sys.database_files f WHERE f.type IN (0, 2, 4))" +
		" - (SELECT SUM(a.total_pages) FROM sys.partitions p JOIN sys.allocation_units a ON a.container_id = p.partition_id)" +
		" - (SELECT ISNULL(SUM(CAST(f.size AS bigint)), 0) FROM sys.database_files f WHERE f.type = 2)) * 8 AS kb) x)"},
	"Status": {expr: "CASE WHEN dtb.collation_name IS NULL THEN 512 ELSE 0 END | CASE WHEN dtb.is_in_standby = 1 THEN 64 ELSE 0 END" +
		" | CASE dtb.state WHEN 1 THEN 2 WHEN 2 THEN 8 WHEN 3 THEN 4 WHEN 4 THEN 16 WHEN 5 THEN 256 WHEN 6 THEN 32 ELSE 1 END"},
	"TargetRecoveryTime":               {expr: "dtb.target_recovery_time_in_seconds", closed: true},
	"TransformNoiseWords":              policyContained("is_transform_noise_words_on", "transform noise words"),
	"Trustworthy":                      {expr: "dtb.is_trustworthy_on"},
	"TwoDigitYearCutoff":               policyContained("two_digit_year_cutoff", "two digit year cutoff"),
	"UserAccess":                       {expr: "dtb.user_access"},
	"UserName":                         {inside: true, expr: "USER_NAME()"},
	"Version":                          {expr: "DATABASEPROPERTYEX(dtb.name, 'Version')", closed: true},
	"IsVarDecimalStorageFormatEnabled": {expr: "CASE WHEN dtb.database_id > 4 THEN 1 ELSE 0 END"},
}

func policyLoginSubquery(column, from string) policyProp {
	return policyProp{expr: "ISNULL((SELECT TOP 1 " + column + " FROM " + from + "), N'')"}
}

const policyLoginConnect = "(SELECT sp.state FROM sys.server_permissions sp WHERE sp.grantee_principal_id = log.principal_id AND sp.type = N'COSQ')"

var policyLoginProps = map[string]policyProp{
	"AsymmetricKey":             policyLoginSubquery("ak.name", "master.sys.asymmetric_keys ak WHERE ak.sid = log.sid"),
	"Certificate":               policyLoginSubquery("cert.name", "master.sys.certificates cert WHERE cert.sid = log.sid"),
	"CreateDate":                {expr: "log.create_date"},
	"Credential":                policyLoginSubquery("c.name", "sys.credentials c WHERE c.credential_id = log.credential_id"),
	"DateLastModified":          {expr: "log.modify_date"},
	"DefaultDatabase":           {expr: "ISNULL(log.default_database_name, N'')"},
	"DenyWindowsLogin":          {expr: "CASE " + policyLoginConnect + " WHEN 'D' THEN 1 ELSE 0 END"},
	"HasAccess":                 {expr: "CASE WHEN " + policyLoginConnect + " IS NULL THEN 0 ELSE 1 END"},
	"ID":                        {expr: "log.principal_id"},
	"IsDisabled":                {expr: "log.is_disabled"},
	"IsLocked":                  {expr: "LOGINPROPERTY(log.name, N'IsLocked')"},
	"IsPasswordExpired":         {expr: "LOGINPROPERTY(log.name, N'IsExpired')"},
	"IsSystemObject":            {expr: "CASE WHEN log.principal_id < 256 THEN 1 ELSE 0 END"},
	"Language":                  {expr: "ISNULL(log.default_language_name, N'')"},
	"LanguageAlias":             {expr: "(SELECT l.alias FROM sys.syslanguages l WHERE l.name = log.default_language_name)"},
	"LoginType":                 {expr: "CASE log.type WHEN 'U' THEN 0 WHEN 'G' THEN 1 WHEN 'S' THEN 2 WHEN 'C' THEN 3 WHEN 'K' THEN 4 WHEN 'E' THEN 5 WHEN 'X' THEN 6 END"},
	"MustChangePassword":        {expr: "LOGINPROPERTY(log.name, N'IsMustChange')"},
	"Name":                      {expr: "log.name"},
	"PasswordExpirationEnabled": {expr: "ISNULL((SELECT sl.is_expiration_checked FROM sys.sql_logins sl WHERE sl.principal_id = log.principal_id), 0)"},
	"PasswordHashAlgorithm":     {expr: "ISNULL(CAST(LOGINPROPERTY(log.name, N'PasswordHashAlgorithm') AS int), 0)"},
	"PasswordPolicyEnforced":    {expr: "ISNULL((SELECT sl.is_policy_checked FROM sys.sql_logins sl WHERE sl.principal_id = log.principal_id), 0)"},
	"Sid":                       {expr: "log.sid"},
	"WindowsLoginAccessType": {expr: "CASE WHEN log.type NOT IN ('U', 'G') THEN 99 ELSE CASE ISNULL(" + policyLoginConnect +
		", '') WHEN '' THEN 0 WHEN 'G' THEN 1 ELSE 2 END END"},
}

// What the server answers only through a procedure, put in a variable a server
// property reads.
const (
	policyVersionBatch = "DECLARE @ver TABLE (id int, name sysname, internal_value int, value nvarchar(512));\n" +
		"INSERT @ver EXEC master.dbo.xp_msver;"
	policyProcessorBatch = "DECLARE @proc TABLE (value int);\nINSERT @proc EXEC msdb.sys.sp_getProcessorUsage;"
	policyProxyBatch     = "DECLARE @proxy TABLE (proxy_id int, proxy_name sysname NULL, flags int, name sysname NULL, sid varbinary(85) NULL, principal_id int NULL);\n" +
		"INSERT @proxy EXEC msdb.dbo.sp_enum_login_for_proxy @name = N'public';"
)

const (
	policyInstanceKey = `SOFTWARE\Microsoft\MSSQLServer`
	policyServerKey   = policyInstanceKey + `\MSSQLServer`
	policyServicesKey = `SYSTEM\CurrentControlSet\Services`
)

// policyRegistry is a value from the registry; expr wraps it, with %s for the
// variable that holds it.
func policyRegistry(typ, key, value, expr string) policyProp {
	_, leaf, _ := strings.Cut(key[strings.LastIndex(key, `\`):], `\`)
	proc, name := "xp_instance_regread", "N'"+value+"'"
	switch leaf {
	case "SQLBrowser":
		proc = "xp_regread" // one for the host, not the instance's
	case "SQL": // the list of instances
		proc, name = "xp_regread", "@@SERVICENAME"
	}
	v := "@reg" + leaf + value
	return policyProp{expr: strings.ReplaceAll(expr, "%s", v), batch: []string{"DECLARE " + v + " " + typ + ";\nEXEC master.dbo." + proc +
		" N'HKEY_LOCAL_MACHINE', N'" + key + "', " + name + ", " + v + " OUTPUT, N'no_output';"}}
}

// policyDirectory is the directory of a file name.
func policyDirectory(file string) string {
	const sep = "ISNULL(CONVERT(nchar(1), SERVERPROPERTY('PathSeparator')), N'\\')"
	return "LEFT(" + file + ", LEN(" + file + ") - CHARINDEX(" + sep + ", REVERSE(" + file + ")))"
}

func policyVersionInfo(column, name string) policyProp {
	return policyProp{batch: []string{policyVersionBatch}, expr: "(SELECT " + column + " FROM @ver WHERE name = N'" + name + "')"}
}

func policyServerProperty(name string) policyProp {
	return policyProp{expr: "SERVERPROPERTY(N'" + name + "')"}
}

func policyServerText(name string) policyProp {
	return policyProp{expr: "ISNULL(CONVERT(nvarchar(4000), SERVERPROPERTY(N'" + name + "')), N'')"}
}

func policyOption(name string) policyProp { return policyProp{expr: policyConfigValue(name)} }

func policyMasterDirectory(file string) policyProp {
	return policyProp{expr: "(SELECT " + policyDirectory("mf.physical_name") + " FROM sys.master_files mf WHERE mf.database_id = 1 AND mf.file_id = " + file + ")"}
}

func policyCluster(column, none string) policyProp {
	return policyProp{expr: "ISNULL((SELECT TOP 1 hc." + column + " FROM sys.dm_hadr_cluster hc), " + none + ")"}
}

var policyServerProps = map[string]policyProp{
	"AuditLevel":                  policyRegistry("int", policyServerKey, "AuditLevel", "%s"),
	"BackupDirectory":             policyRegistry("nvarchar(512)", policyServerKey, "BackupDirectory", "%s"),
	"BrowserServiceAccount":       policyRegistry("nvarchar(512)", policyServicesKey+`\SQLBrowser`, "ObjectName", "ISNULL(%s, N'')"),
	"BrowserStartMode":            policyRegistry("int", policyServicesKey+`\SQLBrowser`, "Start", "ISNULL(%s, 4)"),
	"BuildClrVersionString":       policyServerProperty("BuildClrVersion"),
	"BuildNumber":                 {expr: "@@MICROSOFTVERSION & 0xffff"},
	"ClusterName":                 policyCluster("cluster_name", "N''"),
	"ClusterQuorumState":          policyCluster("quorum_state", "3"),
	"ClusterQuorumType":           policyCluster("quorum_type", "4"),
	"Collation":                   policyServerProperty("Collation"),
	"CollationID":                 policyServerProperty("CollationID"),
	"ComparisonStyle":             policyServerProperty("ComparisonStyle"),
	"ComputerNamePhysicalNetBIOS": policyServerText("ComputerNamePhysicalNetBIOS"),
	"DefaultFile":                 policyServerProperty("InstanceDefaultDataPath"),
	"DefaultLog":                  policyServerProperty("InstanceDefaultLogPath"),
	"Edition":                     policyServerProperty("Edition"),
	"EngineEdition":               policyServerProperty("EngineEdition"),
	"ErrorLogPath":                {expr: "ISNULL(" + policyDirectory("CONVERT(nvarchar(512), SERVERPROPERTY('ErrorLogFileName'))") + ", N'')"},
	"ErrorLogSizeKb":              policyRegistry("int", policyServerKey, "ErrorLogSizeInKb", "ISNULL(%s, 0)"),
	"FilestreamLevel":             policyRegistry("int", policyServerKey+`\Filestream`, "EnableLevel", "%s"),
	"FilestreamShareName":         policyRegistry("nvarchar(512)", policyServerKey+`\Filestream`, "ShareName", "ISNULL(%s, N'')"),
	"HadrManagerStatus":           policyServerProperty("HadrManagerStatus"),
	"HostDistribution":            {since: SQLServer2017, expr: "(SELECT hi.host_distribution FROM sys.dm_os_host_info hi)"},
	"HostPlatform":                {expr: "CASE CONVERT(nvarchar(1), SERVERPROPERTY('PathSeparator')) WHEN N'/' THEN N'Linux' ELSE N'Windows' END"},
	"HostRelease":                 {since: SQLServer2017, expr: "(SELECT hi.host_release FROM sys.dm_os_host_info hi)"},
	"HostServicePackLevel":        {since: SQLServer2017, expr: "(SELECT hi.host_service_pack_level FROM sys.dm_os_host_info hi)"},
	"HostSku":                     {since: SQLServer2017, expr: "(SELECT hi.host_sku FROM sys.dm_os_host_info hi)"},
	"InstallDataDirectory":        policyRegistry("nvarchar(512)", policyInstanceKey+`\Setup`, "SQLDataRoot", "ISNULL(%s, N'')"),
	"InstallSharedDirectory":      policyRegistry("nvarchar(512)", policyInstanceKey+`\Setup`, "SQLPath", "ISNULL(%s, N'')"),
	"InstanceName":                policyServerText("InstanceName"),
	"IsCaseSensitive": {expr: "CASE WHEN CHARINDEX(N'_CS_', CONVERT(nvarchar(128), SERVERPROPERTY('Collation'))) > 0" +
		" OR CHARINDEX(N'_BIN', CONVERT(nvarchar(128), SERVERPROPERTY('Collation'))) > 0 THEN 1 ELSE 0 END"},
	"IsClustered":                {expr: "ISNULL(CAST(SERVERPROPERTY('IsClustered') AS int), 0)"},
	"IsFullTextInstalled":        {expr: "FULLTEXTSERVICEPROPERTY('IsFullTextInstalled')"},
	"IsHadrEnabled":              policyServerProperty("IsHadrEnabled"),
	"IsJsonDataTypeEnabled":      {expr: "CASE WHEN EXISTS (SELECT 1 FROM sys.types ty WHERE ty.system_type_id = 244) THEN 1 ELSE 0 END"},
	"IsPolyBaseInstalled":        policyServerProperty("IsPolyBaseInstalled"),
	"IsSingleUser":               policyServerProperty("IsSingleUser"),
	"IsXTPSupported":             {expr: "ISNULL(CAST(SERVERPROPERTY('IsXTPSupported') AS int), 0)"},
	"Language":                   policyVersionInfo("value", "Language"),
	"LoginMode":                  policyRegistry("int", policyServerKey, "LoginMode", "CASE WHEN %s < 3 THEN %s ELSE 9 END"),
	"MailProfile":                policyRegistry("nvarchar(512)", policyServerKey, "MailAccountName", "ISNULL(%s, N'')"),
	"MasterDBLogPath":            policyMasterDirectory("2"),
	"MasterDBPath":               policyMasterDirectory("1"),
	"MaxPrecision":               {expr: "@@MAX_PRECISION"},
	"NamedPipesEnabled":          policyRegistry("int", policyServerKey+`\SuperSocketNetLib\Np`, "Enabled", "%s"),
	"NetName":                    policyServerText("MachineName"),
	"NumberOfLogFiles":           policyRegistry("int", policyServerKey, "NumErrorLogs", "ISNULL(%s, -1)"),
	"OSVersion":                  policyVersionInfo("value", "WindowsVersion"),
	"PathSeparator":              {expr: "ISNULL(CONVERT(nvarchar(1), SERVERPROPERTY('PathSeparator')), N'\\')"},
	"PerfMonMode":                policyRegistry("int", policyServerKey, "Performance", "ISNULL(%s, 1000)"),
	"PhysicalMemory":             policyVersionInfo("internal_value", "PhysicalMemory"),
	"PhysicalMemoryUsageInKB":    {expr: "(SELECT pm.physical_memory_in_use_kb FROM sys.dm_os_process_memory pm)"},
	"Platform":                   policyVersionInfo("value", "Platform"),
	"ProcessorUsage":             {batch: []string{policyVersionBatch, policyProcessorBatch}, expr: "(SELECT TOP 1 value FROM @proc) / (SELECT internal_value FROM @ver WHERE name = N'ProcessorCount')"},
	"Processors":                 policyVersionInfo("internal_value", "ProcessorCount"),
	"Product":                    policyVersionInfo("value", "ProductName"),
	"ProductLevel":               policyServerProperty("ProductLevel"),
	"ProductUpdateLevel":         policyServerText("ProductUpdateLevel"),
	"ResourceLastUpdateDateTime": policyServerProperty("ResourceLastUpdateDateTime"),
	"ResourceVersionString":      policyServerProperty("ResourceVersion"),
	"RootDirectory":              policyRegistry("nvarchar(512)", policyInstanceKey+`\Setup`, "SQLPath", "%s"),
	"ServerType":                 {expr: "1"},
	"ServiceAccount":             policyRegistry("nvarchar(512)", policyServicesKey+`\MSSQLSERVER`, "ObjectName", "ISNULL(%s, N'')"),
	"ServiceInstanceId":          policyRegistry("nvarchar(512)", `SOFTWARE\Microsoft\Microsoft SQL Server\Instance Names\SQL`, "", "ISNULL(%s, N'')"),
	"ServiceName":                {expr: "@@SERVICENAME"},
	"ServiceStartMode":           policyRegistry("int", policyServicesKey+`\MSSQLSERVER`, "Start", "ISNULL(%s, 2)"),
	"SqlCharSet":                 policyServerProperty("SqlCharSet"),
	"SqlCharSetName":             policyServerProperty("SqlCharSetName"),
	"SqlDomainGroup":             policyRegistry("nvarchar(512)", policyInstanceKey+`\Setup`, "SQLGroup", "ISNULL(SUSER_SNAME(SID_BINARY(ISNULL(%s, N''))), N'')"),
	"SqlSortOrder":               policyServerProperty("SqlSortOrder"),
	"SqlSortOrderName":           policyServerProperty("SqlSortOrderName"),
	"Status":                     {expr: "1"},
	"TapeLoadWaitTime":           {expr: "-1"},
	"TcpEnabled":                 policyRegistry("int", policyServerKey+`\SuperSocketNetLib\Tcp`, "Enabled", "%s"),
	"VersionMajor":               {expr: "(@@MICROSOFTVERSION / 0x1000000) & 0xff"},
	"VersionMinor":               {expr: "(@@MICROSOFTVERSION / 0x10000) & 0xff"},
	"VersionString":              policyServerProperty("ProductVersion"),

	// Server Security.
	"CommonCriteriaComplianceEnabled":      policyOption("common criteria compliance enabled"),
	"CrossDBOwnershipChainingEnabled":      policyOption("cross db ownership chaining"),
	"ProxyAccountEnabled":                  {expr: "(SELECT COUNT(*) FROM sys.credentials c WHERE c.name = N'##xp_cmdshell_proxy_account##')"},
	"ProxyAccountIsGrantedToPublicRole":    {batch: []string{policyProxyBatch}, expr: "(SELECT COUNT(*) FROM @proxy)"},
	"PublicServerRoleIsGrantedPermissions": {expr: "(SELECT COUNT(*) FROM sys.server_permissions sp WHERE sp.grantee_principal_id = 2 AND sp.state IN ('G', 'W'))"},
	"ReplaceAlertTokensEnabled":            policyRegistry("int", agentRegistryKey, "AlertReplaceRuntimeTokens", "ISNULL(%s, 0)"),
	"XPCmdShellEnabled":                    policyOption("xp_cmdshell"),

	// Surface Area Configuration.
	"AdHocRemoteQueriesEnabled":   policyOption("Ad Hoc Distributed Queries"),
	"ClrIntegrationEnabled":       policyOption("clr enabled"),
	"DatabaseMailEnabled":         policyOption("Database Mail XPs"),
	"OleAutomationEnabled":        policyOption("Ole Automation Procedures"),
	"RemoteDacEnabled":            policyOption("remote admin connections"),
	"ServiceBrokerEndpointActive": {expr: "(SELECT COUNT(*) FROM sys.endpoints ep WHERE ep.type = 3 AND ep.state = 0)"},
	"SoapEndpointsEnabled":        {expr: "(SELECT COUNT(*) FROM sys.endpoints ep WHERE ep.type = 1 AND ep.state <> 2)"},
	"SqlMailEnabled":              policyOption("SQL Mail XPs"),
}
