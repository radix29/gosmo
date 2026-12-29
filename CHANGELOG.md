# Changelog

All notable changes to gosmo are documented here, newest first, from
`v0.0.4` onward — this is the history. `RELEASE.md` carries the current
release only, as a short summary of the entry below it.

## v0.7.1

Two availability group fixes: following the primary through a listener, and
configuration-only replicas.

### Added

- **`AvailabilityGroup.LocalServerName`** is the instance that answered the group read, taken in the same statement as `PrimaryReplicaServerName`. Empty on an `AvailabilityGroupRef` handle.
- **`Server.CurrentName`** reads the name of the instance the connection reaches now; `gosmotest` answers it from `Fake.Info.Name`.

### Fixed

- **`AvailabilityGroup.IsLocalPrimary`** compared the primary with `Server.Name`, read once at connect. Through an availability group listener the pool reconnects to the new primary after a failover, so the answer was stale. It now compares with `LocalServerName`.
- **Configuration-only replicas:** `CreateAvailabilityGroup` and `AddReplica` wrote `FAILOVER_MODE` and other options that the server refuses for a `CONFIGURATION_ONLY` replica (Msg 47110). Only `ENDPOINT_URL`, `AVAILABILITY_MODE` and `SESSION_TIMEOUT` are written now.

### Changed

- `Server.Name` is documented as the connect-time name, which a listener failover leaves behind.
- `SetAvailabilityMode` is documented: SQL Server 2025 refuses to change an existing replica to or from `CONFIGURATION_ONLY` (Msg 47113, 47112); remove it and add it again.
- **`gosmotest`:** a canned availability group row needs one more column, the answering instance's name, after the synchronization health.

## v0.7.0

Policy-Based Management, data scripting, object search and catalog name reads,
a channel for the server's informational messages, and a large review of wrong
results, broken scripts and permission handling. **Breaking** in a few narrow
places. **Migrating:**

- `Article` is no longer comparable (it holds the `JoinFilters` slice): compare
  fields, or use `slices.EqualFunc` / `reflect.DeepEqual`.
- `Database.BulkInsert` / `BulkInsertInto` return 0 rows with any error.
- `ServerResourceStats` / `LatestServerResourceStats` return
  `ErrUnsupportedVersion` on anything but an Azure SQL Managed Instance.
- Query Store reports return `ErrInvalidRequest` for an empty or reversed
  window or baseline.
- `ScriptServerRole` returns `ErrDefinitionHidden` for CREATE of a role whose
  owner the login cannot see.

### Added

- **Policy-Based Management** — `Server.Policies()`: policies, conditions, facets, categories and subscriptions, object sets, configuration, evaluation history and health state, with create, alter, rename and drop; `Policy.Evaluate` on demand; policy expressions (`ParsePolicyExpr`, `FormatPolicyExpr`); an embedded facet catalogue (`PolicyFacetCatalog`); SSMS policy files (`ExportPolicy`, `ParsePolicyFile`, `PlanImport`, `ImportPolicy`); `ScriptPolicy` / `ScriptPolicyCondition`. `Schedule.UID`, `CreateScheduleRequest.UID` and `Server.ScheduleByUID`.
- **Data scripting** — `Scripter.WriteTableData` streams rows as `INSERT`s in foreign key order; `WriteDatabaseObjectsWithData` writes schema and data together; `ListDatabaseObjects` with `ObjectScriptOptions.Select` picks objects; `ValueLiteral` renders one result value as T-SQL.
- **`Database.SearchObjects`** searches names, columns or module text over every listed family.
- **Catalog names** — `Database.TableSourceNames`, `TableConstraints`, `NamedObjects`, `StatisticNames` and `ForeignKeys` (every key in one read); `CatalogColumn` gains identity, computed, sparse, column set, generated, hidden and graph flags.
- **`Database.SystemExecutableProcedures`** lists system SQL, CLR and extended procedures.
- **`Database.ReadCollation`** reads the collation of a database `AUTO_CLOSE` has closed.
- **`WithMessages`** delivers the server's informational messages from a write (`ServerMessage`); `gosmotest.Result.Notices` fakes them.
- **`Trigger.DropOn` / `RenameOn`** act only when the trigger is still on the expected parent.
- **`EntraCache.Credential`** reuses a connection's Entra sign-in for other Azure resources, never prompting.
- **Capabilities** — user-defined server roles (`ServerRolePermission`, `PermitsOnServerRole`), user-defined database roles (`DatabaseSecurableRole`), the `##MS_…##` server roles of 2022 and `PolicyAdministratorRole`; `Server.CanReadServerActivity` / `CanReadWaitStats` accept `VIEW SERVER PERFORMANCE STATE`.
- **JSON indexes (SQL Server 2025)** — `Index.JSONPaths`, `OptimizeForArraySearch`, `IndexTypeJSON`, scripted as `CREATE JSON INDEX`.
- **Replication** — `Article.FilterProcedure`, `FilterObjectID` and merge `JoinFilters`; merge subscriptions fill `AgentJob`; synonym and aggregate article types.
- **`IndexUsage.Untracked`** marks indexes whose usage the server never records.

### Fixed

- **Query Store and activity:** wait reports no longer multiply executions and wait time; forced plans are read from the plan catalog; `TopQueries` no longer cuts a character under `_SC` collations; a waiting task is attributed to its own request; `ActiveSessions` returns one row per session.
- **Scripts:** hidden check constraints are refused; graph, XML-compressed and memory-optimized indexes script correctly; one-filegroup partition schemes use `ALL TO`; negative `float`/`real` no longer overflows; expired routes are refused; grantors are kept; a trailing `--` comment in a filter or default no longer swallows what follows; vector and hash indexes are no longer scripted as B-trees; module scripts restate the startup flag and name the signatures a replay drops; role scripts count members the login cannot see.
- **Permissions:** rows are no longer dropped when the grantor or grantee is hidden; newer permission names are accepted through `sys.fn_builtin_permissions`; `FindSecurables` and `Table.Detail` no longer hide objects with a hidden owner; job update or delete refusals (error 14525) are recognised.
- **Storage:** columnstore delta stores, delete bitmaps and delete buffers are now counted; `Index.StorageInfo` reports XML indexes.
- **Bulk copy:** `datetime2`, `time` and `datetimeoffset` round to the column scale as `INSERT` does.
- **Availability groups:** one distributed group no longer fails the read of every group on SQL Server 2025.
- **Replication:** databases the login cannot read are skipped instead of failing the listing; Monitor reads are correct with several publishers and merge retentions in days.
- **Other:** `ExecProc` under `WithScript` keeps the `datetimeoffset` offset; `ObjectFilter` and `MatchText` agree on every collation (case- and width-insensitive); unresolved `EXEC` dependencies no longer resolve to tables; `LastBackups` matches history by the instance's collation; XEvents file resumes skip no buffers; `ActualPlan` keeps only real plans; a BACKUP on a lost connection no longer hangs.

### Changed

- **Breaking — `Article`** is no longer comparable (see Migrating).
- `ServerResourceStats` is Managed Instance only.
- `Database.TableSizes` takes two round trips.
- Permission allowlists add 37 database, 2 schema and 16 server names.
- Internal: list and single-row reads share one set of row helpers.
- Dependencies (indirect): `microsoft-authentication-library-for-go` v1.11.0, `go-crypt/x` v0.5.0.

## v0.6.2

A performance and cancellation release for gossms: lean index and key listings,
faster reads on wide and large databases, and a connection timeout that bounds
login only. Not breaking.

### Added

- **`Database.IndexSummaries(ctx, schema, name)` and `Database.KeySummaries(ctx, schema, name)`** list a table's indexes (of a table or indexed view), and its primary key, unique constraints and foreign keys, with column names (`IndexSummary`, `KeySummary`, `KeyKind`). Each is one read with no `TableByName` lookup; `KeySummaries` takes two on Fabric Warehouse, which has no `FOR JSON` inside `UNION`. A missing or invisible object is `ErrNotFound`. On a table with 510 indexes: 34 ms and 2 ms, against about 510 ms through `Table.Indexes` / `Table.ForeignKeys`, which stay the reads for scripting and editing.
- **`Trigger.SetEnabledOn(ctx, parent, on)`** enables or disables a trigger only on the expected table or view, with no lookup: SQL Server checks the parent in the statement, so a trigger recreated on another object is not toggled.
- **`gosmotest.ErrResponderPanic`:** a panicking `OnFunc` matcher or responder fails the test and returns this error, instead of unwinding through `database/sql`'s locks.

### Fixed

- **`ConnectTimeout` limited queries too.** The driver's `connection timeout` applies to every socket read, so a statement the server took longer than `ConnectTimeout` to answer failed, and so could its cancellation. The bound now covers login I/O (sign-in probes included) and a stalled write only.
- **Late cancellation.** A context ending as a result set finished could be lost, returning a partial or successful result. Reads, `CheckDB`, execution-plan capture, `AcquireConn` and `PinnedConn.Release` now return the context error; the last two discard the connection.
- **Primary-key column detection** in `Table.Columns`, `Database.ObjectColumns`, table types and the scripter's batch read visited every index once per column. A table with 1004 columns and 510 indexes took 2.9 s; now 0.14 s on a fresh plan.
- **`Database.DiskUsage`** joined allocation units through a `CASE`, which made it quadratic: 4.7–5.1 s on a database with 2000 tables, now under 0.1 s, with the same figures.
- **`Table.SpaceUsed` and `Database.TableSpaceUsedAll`** no longer join `sys.indexes`: 0.6 s to 10 ms on a table with 510 indexes.
- **EXECUTE script template:** a procedure with a `@return_value` parameter got the variable declared twice (Msg 134). The return code now goes to `@return_value_2`, `_3`, …

### Changed

- `ConnectionOptions.ConnectionString` carries `connection timeout=0`. Another client using the string must bound login I/O itself, besides the dial timeout it carries.
- Dependencies: `golang.org/x/crypto` v0.62.0 (indirect).
- A failed `Trigger.SetEnabled` names the trigger, its parent and the database.
- `OPEN-THREADS.md` records that storage reads do not count columnstore delta stores, with the measured options.

## v0.6.1

A small release: one new listing for Fabric Query Insights, a dependency bump
and a shorter README. Not breaking.

### Added

- **`Database.ViewsInSchema(ctx, schema)`** returns every visible view in one schema, shipped views included (Fabric Warehouse's `queryinsights` views, for one). It reads `sys.all_views`, so unlike `SystemViews` it is not limited to `sys` and `INFORMATION_SCHEMA`, and unlike `Views` it does not drop Microsoft-shipped objects. The schema name matches under the database's collation; an empty schema returns `ErrSchemaRequired` before any statement is built.

### Changed

- Dependencies: `golang.org/x/text` v0.45.0, `golang.org/x/crypto` v0.61.0 (indirect), `golang.org/x/sys` v0.51.0 (indirect).
- Documentation: `README.md` and `examples/README.md` are shorter, with the Azure method details updated, and `README.md` gains a co-author section. `ARCHITECTURE.md` and the database-handle diagram list `ViewsInSchema`.

## v0.6.0

A scripting-fidelity and Azure-pool release. gosmo now scripts per-column
`ANSI_PADDING`, statistics `AUTO_DROP` and `PERSIST_SAMPLE_PERCENT`, bounds the
per-database pools Azure SQL Database and Fabric SQL database open, and tells a
caller when a "who references this table" list may be incomplete. **Breaking.**
**Migrating:**

- `Table.ReferencingForeignKeys(ctx)` returns `(keys, complete, err)`: take the
  extra `complete` result. When it is false, a key on a table the login cannot
  see references (or may reference) the table.
- `NameKey` / `SameName` ignore trailing spaces under every collation (see
  Changed): a caller that displayed a `NameKey` as a name loses the spaces.

### Added

- **`Table.ReferencingEdgeConstraints(ctx)`** returns the graph edge constraints naming the table as a from or to node table, with `complete` (as for `ReferencingForeignKeys`). `EdgeConstraint.Schema` / `TableName` name the edge table, set by this method only. Empty and complete below SQL Server 2019 and for a non-node table.
- **`MatchText(op, got, want)`**, `ObjectFilter`'s comparison in Go, for a caller that filters a listing itself and must agree with the pushed-down clause. `TextEquals`/`TextNotEquals` ignore trailing spaces, as SQL's `=`/`<>` pad (`[Orders ]` equals `Orders`); `TextContains`/`TextNotContains` keep them, as `LIKE` does. A caller comparing bytes hid `[Orders ]` from both "equals Orders" and "does not equal Orders" once one half ran on the server. `TextOp`'s doc now states the padding rule.
- **`ColumnTypes(rows)`** is `rows.ColumnTypes` for a go-mssqldb result set with the driver's panic on a CLR user-defined type other than `hierarchyid`/`geometry`/`geography` turned into an `ErrUnsupported` error naming the type and how to select the column instead. Any other panic is re-raised.
- **Statistics `AUTO_DROP` and `PERSIST_SAMPLE_PERCENT`.** `CreateStatisticRequest.AutoDrop` / `PersistSamplePercent` (the latter needs `FullScan` or `SamplePercent`), and `Statistic.AutoDrop` / `PersistedSamplePercent` read back from `sys.stats` and `sys.dm_db_stats_properties`. `ServerInfo.SupportsStatisticsAutoDrop` (2022+) and `SupportsPersistSamplePercent` (2019+; 2016 from 13.0.4446, 2017 from 14.0.3006) gate them; an instance without them gets `ErrUnsupportedVersion` instead of a syntax error. `ScriptStatistic` and table scripts restate both. A fractional persisted sample is rounded up to a whole percent with a comment naming the original.
- **`Column.IsANSIPaddingOff`**: a `char`, `varchar`, `binary` or `varbinary` column (not `max`) created under `SET ANSI_PADDING OFF`. Always false on Fabric Warehouse.

### Fixed

- **`ANSI_PADDING` in table scripts.** `ScriptOptions.AnsiPadding` always wrote `ON`, so a replayed unpadded column came back padded. A table whose columns were all created under `OFF` is scripted under `OFF` and set back `ON`; a table whose columns disagree is a `CREATE TABLE` plus an `ALTER TABLE … ADD` per run under each setting. Where the table cannot be split (temporal, ledger, graph, memory-optimized, column set, `FILESTREAM`, partitioned, a computed column over a later column), one `CREATE TABLE` under `ON` carries a comment naming the columns it recreates padded. `Table.AlterColumn` still pads (the server's rule); documented.
- **Fabric Warehouse `queryinsights`.** `Database.Catalog` now includes the visible autogenerated `queryinsights` views and their columns, so completion no longer misses them. SQL Server catalog filtering is unchanged.
- **Entra key** compares tenant and client IDs in lower case, so the same ID in a different case no longer opens a second sign-in.
- **Database-scoped calls on another database inside `InTransaction`** on Azure SQL Database and Fabric SQL database refuse up front with `ErrUnsupported` instead of failing Msg 40508 and losing the transaction.
- **Secondary per-database pools** are bounded: at most 8 cached (least recently used retired, closed when its last lease ends), 2 idle sessions for a minute each. A drop, rename, detach or other write that leaves a name unopenable retires its pool.

### Changed

- **Breaking — `Table.ReferencingForeignKeys`** returns `complete` as well (see Migrating). It is true when the table is referenced by no key, for the database owner, and for a login with a database-wide read or modify permission that nothing denies; it is false when a key on a table the login cannot see may reference the table.
- **`NameKey` and `SameName` ignore trailing spaces, under every collation.** SQL Server compares identifiers as padded `sysname`, so `FG1` and `FG1 ` are one name under every collation, `_BIN2` included (`CREATE TABLE [t]` fails beside `[t ]`). Both used to call them different, so a duplicate check let `FG1 ` through and the CREATE failed at the server. Only trailing U+0020 is dropped; a leading space, a trailing tab or no-break space still count. **Breaking:** the key of a name with trailing spaces changes, and on a case-sensitive collation the key is no longer the name itself but the name less its trailing spaces; a caller that showed a `NameKey` as a name (it is not a display form) loses the spaces.
- `ScriptOptions.AnsiPadding` now means "restate each column's padding" (see Fixed).
- Dependencies: `azcore` v1.24.1, `azure-sdk-for-go/sdk/internal` v1.13.1 (indirect), `golang.org/x/crypto` v0.60.0 (indirect); `golang.org/x/net` no longer required.

## v0.5.0

A catalog-detail and Azure release for gossms. gosmo now connects straight to
an Azure SQL Database or Fabric SQL database other than the login's own,
exposes the engine's permission vocabulary, and refuses to script an object
whose owner or referenced table the login cannot see, where it used to script
a wrong one silently. **Breaking:** `AcquireConn` returns a `*PinnedConn`.
**Migrating:**

- `gosmo.AcquireConn(ctx, db, database)` returns `*PinnedConn`, not
  `*sql.Conn`: use `pc.Conn` for statements, and end the session with
  `pc.Release(ctx)` (pools the connection only if its session is still in
  `pc.Home()`, discards it otherwise) instead of `Conn.Close()`. `Close` on
  the `Conn` still works but pools a session that `USE` moved to another
  database, where it holds a shared lock.

### Added

- **`Server.BuiltinPermissions(ctx)`** — the engine's permission vocabulary from `sys.fn_builtin_permissions(DEFAULT)`, as `BuiltinPermission{Class, Name}`, including names newer than gosmo's write allowlists. The catalog, not the caller's grants. Not available on Fabric Warehouse.
- **`FileNameSafe(name)`** — replaces with `_` each character a Windows file name cannot hold (`\ / : * ? " < > |`, control characters), for a sysname that becomes one element of a server path (a backup, standby or data file named after a database). `RestoreRelocation.Moves` already applied it; now exported.
- **`PinnedConn`** (`Conn`, `Home()`, `Release(ctx)`) — what `AcquireConn` returns; see Migrating.
- **`ServerRoles` returns `CreateDate` / `ModifyDate`** and the owner for every role, in the listing itself.

### Fixed

- **Direct Azure SQL Database and Fabric SQL database connections.** `HAS_DBACCESS` in `master` marked accessible databases unavailable, and metadata reads reused the login's pool. Database-scoped work now goes through a lazily opened, cached pool that logs in to the target database (the original authentication and Entra cache preserved; `Close` and `ReleaseIdleConnections` cover them), and `Database.Capabilities` probes the target directly. A failed target login is an error, not a cached denial. SQL Server and Managed Instance routing is unchanged. `NewServer` cannot clone a supplied pool, so it must already connect to the database it uses.
- **Whole-database scripting on Fabric Warehouse** failed with "SQL_VARIANT_PROPERTY is not supported": partition-function and partition-scheme reads and the graph edge-constraint prefetch are skipped there.
- **Entra sign-in cache** treated the same tenant ID in different letter case as two tenants, so a second endpoint opened the browser again. Tenant IDs are compared lowercased.
- **Hidden related metadata.** Database roles, schemas and foreign keys whose owner or referenced table the login cannot see are now listed (owner or referenced name empty) instead of dropped by an inner join. Scripting a CREATE of such a role, schema or foreign key (including whole-database and table scripts) is refused with `ErrDefinitionHidden`; DROP still works.
- **`CreateDatabaseSnapshot`'s default sparse-file path** put the snapshot name in unchanged: a name holding a time (`Sales_snapshot 10:30`) made the path an NTFS alternate data stream: the CREATE succeeded, with the sparse file hidden in a stream of a 0-byte file `…_Sales_snapshot 10` that DROP DATABASE then left behind. A `/` named a missing directory. The name now goes through `FileNameSafe`.
- **Bulk copy value conversion.** `datetime` and `smalldatetime` store the value's wall clock rather than its UTC instant (a zoned `smalldatetime` could land a day off). `datetimeoffset` refuses a UTC year outside 1–9999 and an offset that is not whole minutes within ±14:00. `decimal` / `money` accept trailing zeros past the scale (`12.5000` for scale 2).
- **`tsql.Spans`** read `--` after a number's exponent sign (`1e--5`) as a comment; the sign now belongs to the number, as the server lexes it.
- **A `PinnedConn` session left in another database** is discarded on `Release` rather than pooled holding a shared database lock; a cancel during `AcquireConn`'s backoff returns the context error joined with the transient one.
- **Capability scan** files `K:`, `S:` and `G:` answers through one helper (no behaviour change beyond a nil-map guard).

### Changed

- **Breaking — `AcquireConn`** returns `*PinnedConn` (see Migrating); its prologue is `[USE db;] SELECT DB_NAME()`.
- `DatabaseRole.Owner`, `Schema.Owner` and `ForeignKey.ReferencedSchema` / `ReferencedTable` are empty when the login cannot see the principal or table.
- `Server.Close` closes the per-database pools with the main one; `ReleaseIdleConnections` frees idle sessions in all of them.
- The `tsql` number rule matches gossms's `sqltext` lexer (`0x`, fractions, exponents).
- Dependencies: `golang-jwt/jwt/v5` v5.4.0 (indirect, from v5.3.1).

## v0.4.0

A Fabric and consistency release for gossms. gosmo now decides on its own
whether a connection is a Fabric Warehouse, so `Server.IsFabricDW` becomes a
read-only method; `ServerInfo.EngineEdition` is typed and SQL database in
Fabric is a known edition; the optional singletons (master key, mirroring
endpoint, endpoint details) report "none" as `ErrNotFound` like every other
lookup. Whole-database scripting no longer fails its replay on a user mapped
to a certificate or asymmetric key, and its prefetch is about a third faster.
`Catalog` lists user-defined types, and name matching follows each
collation's own case rules. **Breaking.** **Migrating:**

- `srv.IsFabricDW` becomes `srv.IsFabricDW()`. Code that assigned it after
  `Connect` drops the assignment: detection is automatic, and
  `ConnectionOptions.FabricDW` overrides it (`FabricDW: new(true)`). A
  `NewServer` caller gets detection by EngineEdition alone.
- `ServerInfo.EngineEdition` is `EngineEdition`, not `int`: drop the
  `EngineEdition(info.EngineEdition)` conversion, and compare with the
  `Engine*` constants directly — or better, ask `IsAzure`, `IsDatabaseScoped`,
  `IsManagedInstance` or `IsFabricSQLDatabase`. Code that wanted
  `== EngineAzureSQLDatabase` to mean "no instance scope" wants
  `IsDatabaseScoped()`, which covers Fabric's SQL database too.
- `Database.MasterKey`, `Server.DatabaseMirroringEndpoint`,
  `Endpoint.MirroringDetail` and `Endpoint.ServiceBrokerDetail` return an
  error wrapping `ErrNotFound` where they returned `(nil, nil)`: replace
  `if m == nil` with `if errors.Is(err, ErrNotFound)`.
- `ObjectByName`, `ObjectsNamed`, `ViewByName` and the column reads
  (`ObjectColumns`, `Table.Columns`, `View.Columns`, which now read
  `sys.all_columns`) now see what SQL Server ships: `sys.objects`,
  `INFORMATION_SCHEMA.TABLES` and the type-`S` system base tables resolve, and
  their columns read, where they were not found. `ObjectsNamed` returns a
  shipped object only when no user object has the name, so a one-part name
  that was unambiguous stays so. Code that used `ObjectByName` to mean "a user
  object exists" tests `ObjectInfo.IsMSShipped` as well.
- `SystemViews` and `SystemCatalog` include INFORMATION_SCHEMA's views
  beside `sys`'s, as SSMS's System Views folder does, and `SystemViews`,
  `SystemStoredProcedures` and `SystemFunctions` order by schema then name
  (INFORMATION_SCHEMA first). A caller that wanted only `sys` filters on
  `View.Schema`.

### Added

- **`ConnectionOptions.FabricDW *bool`** — overrides Fabric Warehouse detection; nil detects.
- **Fabric Warehouse detection:** `Connect` and `NewServer` decide `IsFabricDW()` from `SERVERPROPERTY('EngineEdition')`. Edition 11 is Fabric (Warehouse or SQL analytics endpoint) unless the host is an Azure Synapse serverless endpoint (`*.sql.azuresynapse.net` and its sovereign-cloud forms); an edition gosmo does not know falls back to the host name (`*datawarehouse.fabric.microsoft.com`). Fixed for the life of the `Server`.
- **SQL database in Fabric:** `EngineFabricSQLDatabase` (12); `IsAzure` includes it. `EngineEdition.String()` gives the edition names SSMS shows.
- **Edition helpers:** `EngineEdition.IsDatabaseScoped`, and on `ServerInfo` (nil-safe) `IsDatabaseScoped`, `IsManagedInstance` and `IsFabricSQLDatabase`.
- **`Table.RebuildAllIndexesScript` / `View.RebuildAllIndexesScript`** — the batch `RebuildAllIndexesWith` would send, without sending it.
- **`Database.EnsureMasterKey(ctx, password)`** — creates the master key only when the database has none and reports whether it did; under `Scripting(ctx)` the check still reads the real server.
- **`QueryStoreReportOptions.Effective()`** — the options with the report reads' defaults filled in, for labelling a report from the same values the query uses.
- **`ServerInfo.AtLeast(v)` / `ServerInfo.AtLeastBuild(v, build)`** — gosmo's version gate, exported (nil-safe): an unread version and an Azure edition count as newest, as every gate inside gosmo does. For a caller gating its own feature, instead of comparing `VersionMajor` by hand.
- **`Table.ReferencingForeignKeys`** — the foreign keys that reference the table (a self-reference included), each with its `DeleteAction`/`UpdateAction`: what a DELETE or UPDATE of the table does to rows the server does not count. **`ForeignKey.Schema` / `TableName`** name the table a key is on, filled by `Table`'s foreign-key reads.
- **`Catalog.Types`** — the user-defined data types (alias, CLR, table) the login can see, as `CatalogType{UserTypeID, Schema, Name, Kind}` with `CatalogTypeKind` (`CatalogAliasType`, `CatalogClrType`, `CatalogTableType`), read in the same round trip as the rest of the snapshot; empty for `SystemCatalog`.

### Changed

- **Breaking — shipped objects resolve by name** (`ObjectByName`, `ObjectsNamed`, `ViewByName`, column reads), and **`SystemViews` / `SystemCatalog` include INFORMATION_SCHEMA** (see Migrating).
- **Breaking — `Server.IsFabricDW`** is a method, decided at connect, and can no longer be set (see Migrating).
- **Breaking — `ServerInfo.EngineEdition`** is typed (`gosmotest`'s `Info` too).
- **Breaking — optional singletons** report absence as `ErrNotFound` (see Migrating).
- **SQL database in Fabric** is treated as a single-database engine everywhere an Azure SQL Database check stood: it is no longer version-gated as a SQL Server 2014 engine, and the replication refusal names the edition. `RebuildAllIndexes*` and `ReorganizeAllIndexes` on it send one `ALTER INDEX` per index, since it refuses `ALTER INDEX ALL`.
- **`SameName` / `NameKey` follow the collation's own case pairing:** which letters pair is the server's, per collation (Turkish and Azeri pair `i` with `İ`, Kazakh keeps `Ё`/`ё` apart, the Kelvin sign pairs with `K` from the 140 collations), taken from the generated `collation_case_tables.go` for every collation SQL Server 2025 lists. A collation not listed, or an unread one, still folds by Unicode simple folding. `TestLiveCaseTables` regenerates and checks the table against the server.
- `HasMasterKey` and `CreateMasterKey` move to `master_key.go` with the rest of the master key; `MasterKey` reads the key and its server-encryption flag in one round trip.
- A retry ended by its context returns the context error joined with the transient error that caused the retry; `errors.Is(err, context.Canceled)` still holds.
- **go-mssqldb v1.12.0** (from v1.11.2). Its Kerberos client is now the community-maintained `go-krb5/krb5` fork of `jcmturner/gokrb5` (indirect dependencies change accordingly); `KerberosOptions` is unchanged.
- **`ExtraParams` refuses `Authentication`** as a reserved key: v1.12.0 reads it as the ADO.NET synonym of `fedauth`, which `ConnectionOptions.AuthMethod` controls. Before, it was silently ignored in the URL gosmo builds. Set `AuthMethod` instead.

### Fixed

- **`ScriptDatabaseObjects` / `ScriptDatabaseObjectList` with `IncludePermissions`:** a user mapped to a certificate or asymmetric key is a `-- not scripted:` comment, as is every statement naming it (schema and role ownership, memberships, permissions), since the script creates no certificate or key; the replay into an empty database failed on it. `ScriptDatabaseSecurity` still scripts the user.
- **Whole-database scripting prefetch:** the table-options read joins `sys.filetables` only for a FileTable. Unconditional, SQL Server 17 rescanned the view once per table; at 500 tables that statement went from ~1.45 s to ~0.45 s and the warm prefetch from ~3.2 s to ~2.1 s.
- **`BackupRefusal`:** `tempdb` and `master` are recognised by name under the server's collation, so on a case-sensitive server a user database `TempDB` or `Master` is no longer refused as the system one.
- Error messages that truncate a value cut at a rune boundary instead of through a multi-byte character.

## v0.3.0

An API-consistency and hardening release for gossms. Full-text search and
Service Broker leave `*Database` for facet handles, `d.FullText()` and
`d.ServiceBroker()`, so their calls drop the family prefix; enabling and
disabling is one call, `SetEnabled(ctx, on)`, everywhere; statistics updates
take one options struct; a few helpers gossms carried twice move into gosmo;
and name comparisons that ignored the collation now follow it. Fabric
Warehouse gains table scripting and dependency reads. **Breaking.**
**Migrating:**

- `d.FullTextCatalogs(ctx)` becomes `d.FullText().Catalogs(ctx)` and
  `d.BrokerQueues(ctx)` becomes `d.ServiceBroker().Queues(ctx)`; the renames
  are under Changed. Each facet's `Database()` returns its database.
  `Server.FullTextInfo`, Resource Governor and Backup keep their place
  (`CLAUDE.md` § Conventions).
- `x.Enable(ctx)` / `x.Disable(ctx)` become `x.SetEnabled(ctx, true)` /
  `x.SetEnabled(ctx, false)` on every type listed under Changed. `Index` and
  `ResourceGovernor` keep `Enable`/`Disable`.
- `login.AddToServerRole(ctx, r)` becomes
  `srv.ServerRoleRef(r).AddMember(ctx, login.Name)` (likewise
  `RemoveFromServerRole` → `RemoveMember`); `user.AddToRole(ctx, r)` becomes
  `db.RoleRef(r).AddMember(ctx, user.Name)` (likewise `RemoveFromRole`).
- A `samplePct int` statistics call becomes `StatisticsUpdateOptions`:
  `Update(ctx, 0)` (FULLSCAN) is `Update(ctx, StatisticsUpdateOptions{FullScan: true})`;
  `Update(ctx, 50)` is `{SamplePercent: 50}`. The zero value now means the
  server's default sampling, never a full scan.

### Added

- **`Database.Principals(ctx, kinds ...PrincipalKind)`** returns `DatabasePrincipals{Users, Roles, ApplicationRoles}` in one round trip instead of three; `PrincipalKindUser`, `PrincipalKindRole` and `PrincipalKindApplicationRole` limit the read. A role carries what `RoleByName` fills, SID and dates included.
- **`Database.BackupRefusal(action, status)`** returns a `BackupRefusal` — why SQL Server would refuse a backup (`BackupRefusedTempdb`, `…Snapshot`, `…MasterFullOnly`, `…SimpleRecovery`, `…NoDifferentialBase`, `…NoLogChain`; `BackupAllowed` is the empty value), decided from the database state without a round trip.
- **`DiscardConn(conn)`** closes a pooled `*sql.Conn` instead of returning it to the pool, for a session the caller cannot vouch for (a bulk copy left mid-load, a failed `USE` back, an open transaction). Idempotent.
- **`RepairError`** — a write whose disable window (audit, audit specification, event session, database access mode) could not be re-opened reports what was left behind; `errors.AsType[*RepairError]` finds it behind a cancellation.
- **`JobState.Running() (running, known bool)`** — whether `sp_start_job` would refuse the job as already running; `JobStateUnknown` and `JobStateSuspended` answer `known=false`.
- **`SecurableClass.Permission(name)`** — the name as the class's `PermissionName` type (`ServerPermission`, `DatabasePermission` or `ObjectPermission`).
- **`Schema.IsSystem()`** — guest, `INFORMATION_SCHEMA`, `sys` and the fixed database roles' schemas; `dbo` is not one. Derived from `ID`, so false on a `SchemaRef` handle.
- **Fabric Warehouse:** `Database.ExternalFunctions` (type `XF`); `CREATE TABLE` scripting (key constraints as `NONCLUSTERED … NOT ENFORCED`, bare column names); `Statistics` reads from `sys.stats` and `STATS_DATE`.
- **Scripting user-created statistics:** table and view scripts, and `ScriptDatabaseObjects`, emit `CREATE STATISTICS` for user-created statistics.
- `CONTRIBUTING.md`.

### Changed

- **Breaking — full-text** (`fulltext.go`, `fulltext_write.go`): `Database.FullText()` returns a `FullText` handle with `Catalogs`, `CatalogByName`, `CatalogRef`, `CreateCatalog`, `Stoplists`, `StoplistByName`, `StoplistRef`, `CreateStoplist`, `SearchPropertyLists`, `SearchPropertyListByName`, `SearchPropertyListRef`, `CreateSearchPropertyList` and `Indexes`, replacing `Database.FullTextCatalogs`, `FullTextCatalogByName`, `FullTextCatalogRef`, `CreateFullTextCatalog`, `FullTextStoplists`, `FullTextStoplistByName`, `FullTextStoplistRef`, `CreateFullTextStoplist`, `SearchPropertyLists`, `SearchPropertyListByName`, `SearchPropertyListRef`, `CreateSearchPropertyList` and `FullTextIndexes`.
- **Breaking — Service Broker** (`service_broker*.go`): `Database.ServiceBroker()` returns a `ServiceBroker` handle with `Queues`/`QueueByName`/`QueueRef`, `Services`/`ServiceByName`/`ServiceRef`, `Priorities`/`PriorityByName`/`PriorityRef`, `MessageTypes`, `Contracts`, `Routes`, `RemoteServiceBindings` (each with `…ByName` and `…Ref`), `QueueMessageCounts` and `QueueMonitors`, replacing the `Database` methods of the same families (`BrokerQueues`, `BrokerServices`, `BrokerPriorities` and their finders lose the `Broker` prefix).
- **Breaking — `SetEnabled` only:** `Enable` and `Disable` are removed from `Alert`, `Job`, `Operator`, `Schedule`, `ServerAudit`, `ServerAuditSpecification`, `DatabaseAuditSpecification`, `Trigger`, `DatabaseTrigger`, `ServerTrigger`, `FullTextIndex`, `Login`, `PlanGuide` and `SecurityPolicy`; use `SetEnabled(ctx, on)`.
- **Breaking — role membership:** `Login.AddToServerRole`, `Login.RemoveFromServerRole`, `User.AddToRole` and `User.RemoveFromRole` are removed; use the role's `AddMember` / `RemoveMember`.
- **Breaking — statistics updates:** `Statistic.Update`, `Index.UpdateStatistics`, `Table.UpdateStatistics` and `View.UpdateStatistics` take `StatisticsUpdateOptions` instead of `samplePct int`; `Statistic.UpdateWith`, `Table.UpdateStatisticsWith` and `View.UpdateStatisticsWith` are gone (`Table.UpdateAllStatistics` is now `UpdateStatistics`). The zero options value sends no `WITH`, so the server samples as it chooses; before, a bare `0` meant FULLSCAN.
- **`PlanRestore`** narrows the history to one recovery path using the recovery-fork fields, so a restore to an earlier point no longer picks the timeline the user rolled back from.
- **`SearchDefinitions`** still folds case under the database's collation but compares ordinally (`Latin1_General_100_BIN2`): about 5× faster over a large database (8.3 s → 1.6 s, 5,050 modules). What a linguistic collation treats as equal beyond case no longer matches — in an accent-insensitive database "cafe" no longer finds "café".
- **Whole-database scripting** reads extended properties and table facets in bulk (one read per kind, not per object); `ScriptDatabaseObjects` scales with the number of properties rather than tables × properties.
- **`Dependents`** on Fabric Warehouse reads `sys.sql_expression_dependencies` (the DMV is refused with Msg 15871), resolving unqualified names schema-then-`dbo`.
- Identifiers go through `QuoteName` and string literals through `QuoteLiteral` everywhere; backup-device and extended-property writes bind their arguments; a catalog keyword, number or stored name reaching a script passes a closed-set check, and an unrecognised value becomes a placeholder the server refuses.
- `Statistic` column reads bind the table name instead of splicing it into an `OBJECT_ID` literal: one plan for every table.
- Schema, database-role and server-role creation share one code path; the output is unchanged.
- Script output, the version sweep (`reflectSweep`, `sweepMustCall`) and the documentation follow the facets.
- Go 1.27.4 (the `toolchain` line is gone); `golang.org/x/crypto` v0.59.0.

### Fixed

- **Connection retargeting** compared database names case-blind: on a case-sensitive server a write to `Sales` could re-point a pool whose login database is `sales`. Names now compare under the server collation (`retargetingConnector.setCollation`, set by `Connect`). Pinned offline; not yet run against a case-sensitive server.
- **Pool hygiene:** a connection left in a state the caller could not vouch for is discarded (`DiscardConn`) rather than pooled, and a failed access-mode repair is reported instead of lost.
- **Columnstore `ORDER`** accepted a column cased unlike its key column (the server refused it later with a less useful error); both checks are now exact.
- **`ScriptDatabaseObjects`** scripts database DDL triggers last, after the permissions, so a replay no longer fires them on its own GRANT/DENY (a "no DDL" `ROLLBACK` guard aborted with Msg 3609). Warnings are comment-safe: a name holding a CR or LF can no longer end the `--` comment and run as T-SQL.
- **Bulk loads** round a `float` bound for a `decimal` column as `CAST` does — an exact tie away from zero (2.5 → 3, 0.125 → 0.13) — instead of to even.
- **Fabric Warehouse** key constraints no longer emit `ASC`/`DESC`, which its grammar rejects.

## v0.2.0

A feature release for gossms v0.2.0. The largest addition is whole-database
scripting: `ScriptDatabaseObjects` scripts every object of a database in
dependency order, deferring foreign keys and edge constraints and reporting any
cycle, with ledger tables, rules, defaults, extended properties and
permissions on missing objects handled. Around it come maintenance and space
reads (`CheckDB`, `SpaceReport`, `LogSpace`, `IndexUsage`, `TopQueries`), the
`gosmotest` package for testing code that calls gosmo without a server, and
value-checked bulk loads. SQL Server Agent reads now work for the Agent roles
that msdb grants no tables to. One breaking change: sequence values are
strings. **Migrating:** the `Sequence` numeric fields and calls below take and
return `string` (decimal digits) instead of `int64`, because a sequence of
`decimal(38,0)` or `bigint` can exceed what a Go `int64` or a JSON number
carries.

### Added

- **Whole-database scripting** (`scripter_database_objects.go`, `scripter_database_objects_order.go`, `scripter_table_prefetch.go`) — `Scripter.ScriptDatabaseObjects(ObjectScriptOptions)` returns one replayable script of every object; `ScriptDatabaseObjectList` returns the `DatabaseObjectScript{Objects, Warnings}` behind it, each `ScriptedObject` with its `ScriptedKind`, schema, name, owning table and SQL. Objects are ordered by dependency (Kahn's algorithm over `sys.sql_expression_dependencies`, falling back to `sys.sql_dependencies` without VIEW DEFINITION); foreign keys and edge constraints are created after their tables; a dependency cycle is broken and named in `Warnings`, as is a reference to an object the script leaves out. `ObjectScriptOptions` takes `Kinds`, `IncludePermissions` (the database owner, roles, users, memberships and every GRANT/DENY, principals first and permissions last) and a `Progress` callback. Table state is read in one prefetch batch.
- **`Scripter.ScriptApplicationRole`**, and extended properties after the CREATE of application roles, assemblies, CLR types, rules, defaults, Service Broker objects and plan guides, plus the filegroups' and their files' (classes 20 and 22) in a database script.
- **Ledger and graph scripting** — SQL Server 2022 ledger tables are scripted with their history table and ledger view; an object a parent table creates is tracked so it is not scripted twice. A GRANT on an object the script does not create is written as a comment.
- **`Server.CreateServerRole(CreateServerRoleRequest{Name, Owner})`** and the `CREATE SERVER ROLE` capability probe.
- **Space and log reads** (`database_space.go`) — `Database.SpaceReport` and `TableSizes` reproduce `sp_spaceused` exactly (data, index, reserved, unused, unallocated, per-table rows, memory-optimized tables flagged); `LogSpace` gives log size, used, reuse wait and VLF counts; `LogShrinkFloors` gives each log's real shrink floor.
- **Instance-wide file and size reads** — `Server.DatabaseSizes`, `InstanceFiles`, `FileVolumes` (the volume behind each file; `FileVolume.Plausible`), `DatabaseAccess` (`HAS_DBACCESS` for every database in one read), `StartTime`, `CurrentTime` and `CollationCodePage`.
- **Maintenance** (`database_maintenance.go`) — `Database.CheckDB(CheckDBOptions)` returning `[]*CheckDBError` (`IsSummary`), `FragmentationStats` for every index in one scan, `UpdateStatistics(resample)`; `Server.LastBackups` (each database's latest full, differential and log backup, a never-backed-up database included).
- **Index and statistics maintenance** — `Table.RebuildAllIndexesWith` and `View.RebuildAllIndexesWith` with every rebuild option (`Online`, `MaxDOP` added to `IndexRebuildOptions`), `ReorganizeAllIndexes`, `IndexUsage` (`sys.dm_db_index_usage_stats`, `UsageVisible` false without VIEW SERVER STATE), `Statistic.UpdateWith`, `Table.UpdateStatisticsWith` and `View.UpdateStatisticsWith` with `StatisticsUpdateOptions`; `View.FragmentationStats`; `ServerInfo.SupportsOnlineIndexOperations`.
- **Plan cache** (`plan_cache.go`) — `Server.TopQueries(TopQueriesOptions)` ranks cached statements by CPU, duration, reads, writes or executions, total or average, returning `[]*CachedQueryStat`; `Server.CachedPlan` returns one statement's plan.
- **Deadlocks** — `DecodeDeadlockReport` turns an `xml_deadlock_report` value or `.xdl` file into a `DeadlockReport` (victims, processes with frames, resources with owners and waiters); `XEvents.ReadFileEvents` reads only the named events out of a busy file set.
- **Search and lookup** — `Database.SearchDefinitions` (module text), `SearchColumns`, `ObjectByName` and `ObjectsNamed` (`ObjectInfo` for an object of any kind), `ReturnType` of a scalar function.
- **Agent** — `Job.Alerts` (`JobAlert`), `Server.SearchJobHistory(JobHistoryFilter{JobName, Since, Until, Outcomes, IncludeSteps, Max})`.
- **Trace flags and configuration defaults** — `Server.TraceFlags` and `SetTraceFlag`; `ConfigurationOption.Default` and `HasDefault` hold the engine default for the server's version, filled by both configuration reads.
- **Sessions** — `ActiveSession` gains the running `Command`, `CommandText`, `RecentText`, `OpenTransactionCount`, and session `Reads` and `Writes`; the `KILL` permission is probed.
- **`gosmotest`** — `gosmotest.New(t)` returns a `Fake` whose `Server()` and `Connect` run real gosmo over canned rows (`On`, `OnRegexp`, `OnFunc`, `OnExec`; responders `Rows`, `Sets`, `Fail`, `Hold`); `Queries` and `TxLog` record what ran; bulk loads, progress messages and transactions are simulated.
- **Bulk load checking** (`bulkvalue.go`) — each value is checked and converted for its column before it is sent; `BulkColumn.Converter` exposes the check for a dry run, and a refused value is a `*BulkValueError` naming the row and column.
- **Errors and capabilities** — `ErrDefinitionHidden` and `*EntryError{Database, Err}`; `Database.HasPermission`, `Capabilities.MasterPermission`, and probes for `ALTER ANY SERVER ROLE`, `VIEW ANY ERROR LOG`, `IMPERSONATE`, `VIEW DATABASE PERFORMANCE STATE` and `ALTER ANY DATABASE SCOPED CONFIGURATION`.
- **`ScriptCollector.Add`** — appends statements gathered by a `WithStatementObserver`, so a dry run and the real run compare as text.
- **Hidden-definition flags** — `Index.IsFilterHidden`, and `Column.IsTypeHidden` (also on parameters and sequences) for a user-defined type the login cannot see.

### Changed

- **Breaking: sequence values are strings.** `CreateSequenceRequest.StartValue`, `Increment`, `MinValue`, `MaxValue`, `SequenceChanges.RestartWith`, `Increment`, `MinValue`, `MaxValue` (and the `Sequence` fields they read back), `Sequence.Restart` and `Sequence.NextValue` use `string` instead of `int64` or `*int64`; an empty string means unset, and a value that is not a number is refused with `ErrInvalidRequest`. **Migrating:** `StartValue: 1` → `StartValue: "1"`; `RestartWith: &n` → `RestartWith: strconv.FormatInt(n, 10)`; `NextValue` returns a string, parse it with `strconv` or `big.Int`.
- **Agent reads work for the Agent roles.** msdb grants its Agent roles none of the tables the job, step, history, schedule and operator reads join, so a sysadmin is answered from the tables and everyone else from `sysjobs_view` and the `sp_help_*` procedures, with msdb's own visibility (`SQLAgentUserRole` its own jobs, Reader and Operator every job). A non-sysadmin reads no `JobStep.AdditionalParameters`, and no `ProxyName` for a proxy it is not granted.
- **`ReadLog` falls back to `sp_readerrorlog`** when `xp_readerrorlog` is refused, which admits `securityadmin`, `VIEW SERVER STATE` and (2022) `VIEW ANY ERROR LOG`; the date bounds are applied in Go.
- **Hidden definitions are refused, not omitted.** A script that needs a definition the login cannot read (a module, a default, check or computed-column expression, a filtered index or statistic predicate) fails with an error wrapping `ErrDefinitionHidden` and `ErrUnsupported` instead of writing `DEFAULT` followed by nothing; tables and types with a hidden user-defined type are refused likewise, and listings of columns, parameters and sequences join `sys.types` with a left join so a hidden type no longer drops the row.
- **Disabled indexes** are left out of the per-table index fragmentation read.
- Server and database audit specifications share one `auditSpecScope` for their disable, alter and rebind mechanics; the generated statements are unchanged.
- Dependencies: `golang.org/x/text` v0.44.0, `golang.org/x/sync` v0.25.0, `golang.org/x/sys` v0.50.0.
- Documentation: `ARCHITECTURE.md` feature map and the class diagrams (`02`, `05`, `07`, `10`, `11`, `12`, `13`, `14`, `24`) cover the additions above; `OPEN-THREADS.md` records the closed-database change-tracking read and the leftover-encryption-key note.

### Fixed

- **Bulk loads no longer corrupt values silently.** go-mssqldb wraps an int too big for its column (300 into a `tinyint` loaded 44), truncates a float bound for an int, sends a `varchar`'s UTF-8 bytes for the server to read in the database's code page (`café` stored as `cafÃ©`) and drops a `smalldatetime`'s seconds; each is now converted or refused before the load.
- **`ScriptDatabase` could omit `SET CHANGE_TRACKING`** (about one script in four on 14): change tracking is now read from inside the database, as the other options are.
- **A table script placed foreign keys and edge constraints before their referenced tables**; they are now deferred, together with their extended properties, so the script replays.
- **Sequence values beyond `int64`** no longer overflow (see Changed).
- **`DBCC` permission denial (Msg 2571)** is recognised as `PermissionDenied`.
- **A login without database-wide `VIEW DEFINITION`** read no dependencies at all (both dependency views are all-or-nothing) and silently ordered objects wrongly; `Database.HasPermission` now tells an empty list from a hidden one, and a schema-bound object the login cannot see is handled in a table's drop and script.
- **An Agent job, step, history or schedule read** no longer fails for a login holding only an Agent role, which msdb grants none of the underlying tables.

## v0.1.2

A small additive release for gossms v0.1.2's creation dialogs: database roles,
application roles and sequences gain create and alter calls, and the
capability probe learns the permissions those dialogs gate on. No breaking
changes.

### Added

- **`Database.CreateRole(CreateRoleRequest{Name, Owner})`** runs `CREATE ROLE`, optionally with `AUTHORIZATION`, and returns the role read back from the catalog (the `RoleRef` handle under `Scripting`).
- **Application roles** (`application_role.go`) — `ApplicationRole` with `Database.ApplicationRoles`, `ApplicationRoleByName` (`ErrNotFound` when absent), `ApplicationRoleRef` (no-I/O handle) and `CreateApplicationRole(CreateApplicationRoleRequest)`; on the handle `Rename`, `SetDefaultSchema`, `ChangePassword` and `Drop`. The password goes through `QuoteLiteral` and a capture or observer sees a placeholder; an empty password is refused.
- **`Sequence.Alter(SequenceChanges)`** — one `ALTER SEQUENCE` for `RestartWith`, `Increment`, `MinValue`, `MaxValue`, `Cycle` and `Cache` (`SequenceCache{Enabled, Size}`); a nil field is left as stored, an empty value issues nothing, and a zero increment or `MinValue >= MaxValue` is refused.
- **`CreateSequenceRequest.Precision`** (1 to 38) for `decimal` and `numeric` sequences; any other type with a precision is refused.
- **Capability probes** — `CREATE ROLE`, `CREATE SYNONYM` (needs `ALTER` on the target schema too), `CREATE SEQUENCE` (a schema-scope permission) and `ALTER ANY APPLICATION ROLE`, with the probed behavior on majors 13 and 17 documented in `capabilities.go`.

### Changed

- `ScriptDatabaseSecurity` lists application roles through the public `ApplicationRoles`; the private row type is gone.
- Database and server DDL trigger scripts are assembled by one `buildDDLTriggerScript`; the output is unchanged.
- `Rules` and `Defaults` listings and their `…ByName` finders share `scanRule` and `scanDefault`.
- Dependencies: `azcore` v1.24.0, `go.yaml.in/yaml` v3.0.6.
- Documentation: `ARCHITECTURE.md` feature map, `README.md` and the class diagrams (`05`, `13`) cover roles, application roles and sequences; `OPEN-THREADS.md` records that the two audit-specification scopes duplicate their write mechanics.

### Fixed

- Nothing user-visible.

## v0.1.1

A hardening and tidy-up release. Related methods move onto small handle types
(`Database.QueryStore()`, `Server.Mail()`, `Server.XEvents()`), the many
`Foo`/`FooFiltered` listing pairs collapse into one method taking an
`ObjectFilter`, and request types are named for what they do (`…Definition`,
`…Changes`). The connection pool now follows a database that is dropped,
detached or renamed, reads retry deadlocks and Azure's transient errors, and
a restore sequence can be planned from backup history. Those renames are the
breaking changes; each **Migrating** note says what a caller rewrites.

### Added

- **Database shrink** (`shrink.go`) — `Database.Shrink(ShrinkDatabaseOptions)` runs `DBCC SHRINKDATABASE`; `DatabaseFileInfo.Shrink(ShrinkFileOptions)` runs `DBCC SHRINKFILE` and returns a `ShrinkResult` (where the shrink stopped). `ShrinkTruncate` and `ShrinkWait` select `TRUNCATEONLY`/`NOTRUNCATE` and `WAIT_AT_LOW_PRIORITY`; `ServerInfo.SupportsShrinkLowPriority` says whether the instance takes the latter.
- **Restore planning** (`restore_plan.go`) — `PlanRestore(history, RestorePlanOptions)` picks, from `BackupInfo` history, the full backup, the differential taken against it and the unbroken log chain that reach a point in time, and returns a `RestorePlan` (`Sets`, `TailLog`). `BackupInfo` gains `FirstLSN`, `LastLSN`, `BackupSetGUID` and `DifferentialBaseGUID`; `CompareLSN` orders two LSNs.
- **`Scripter.ScriptDatabaseSecurity`** — one idempotent script of a database's roles, application roles, users, schemas, memberships, ownership and permissions (`scripter_database_security.go`).
- **Indexed views** (`view_indexes.go`) — `View.Columns`, `Indexes`, `IndexByName`, `IndexRef`, `CreateIndex`, `RebuildAllIndexes`, `Statistics`, `StatisticByName`, `StatisticRef`, `CreateStatistic` and `UpdateAllStatistics`; `Index.View()` and `Statistic.View()` return the owning view. `Database.ViewByName`.
- **Index options** — `XML_COMPRESSION` (SQL Server 2022) and `STATISTICS_INCREMENTAL` in index scripts; `Index.DataCompression()` and `XMLCompression()`; `PartitionOptions` carries both per partition.
- **Lookups** — `Database.TriggerByName`, `UserDefinedFunctionByName`, `Server.SessionByID`, `Server.InitialDatabase`, `QualifiedName`.
- **`Trigger.Enable`, `Disable` and `SetEnabled`.**
- **Transient-error rule** — `IsTransient(err)` is `IsRetryable` plus deadlock victims (Msg 1205) and Azure SQL's transient errors; gosmo's reads and `AcquireConn` retry on it.
- **Typed enums** — `DatabaseState`, `FileType`, `FileState`, `FileGroupType`, `PrincipalType`, `AuditStatus`, `BackupFileType`, `XEObjectKind`, `QSWaitCategory`, and the availability-group states (`SynchronizationState`, `ReplicaRole`, `ReplicaOperationalState`, `ReplicaConnectedState`, `RecoveryHealth`, `SynchronizationHealth`).
- **`ServerInfo.Supported`** — whether the instance is at or above the supported floor.
- **`PasswordPolicy`**, **`TableChangeTrackingOptions`** and **`TableQuery`** option types for the calls that took positional booleans or parallel methods.

### Changed

- **Breaking: handle types group related methods.** **Migrating:**
  - Query Store: `Database.QueryStore()` returns a `QueryStore` handle; `Database.QueryStoreTopResourceQueries(…)` → `Database.QueryStore().TopResourceQueries(…)`, likewise `ForcedPlanQueries`, `HighVariationQueries`, `RegressedQueries`, `OverallConsumption`, `TrackedQuery`, `Plans`, `QueryText`, `WaitStatsSupported`, `WaitCategories`, `WaitingQueries`, `ForcePlan`, `UnforcePlan`; the old `QueryStore()` read is `QueryStore().Options()`, `SetQueryStoreOptions` is `SetOptions`, `FlushQueryStore`/`ClearQueryStore` are `Flush`/`Clear`, `QueryStoreMetrics` is `Metrics`.
  - Database Mail: `Server.MailAccounts()` → `Server.Mail().Accounts()`; the same for `AccountByName`, `AccountRef`, `Profiles`, `ProfileByName`, `ProfileRef`, `PrincipalProfiles`, `Configuration`, `Status`, `Queues`, `Visibility`, `Items`, `ItemByID`, `Events`, `CreateAccount`, `CreateProfile`; `SetMailConfiguration`, `StartDatabaseMail`, `StopDatabaseMail`, `SendMail`, `DeleteMailItems`, `DeleteMailLog` → `Mail().SetConfiguration`, `Start`, `Stop`, `Send`, `DeleteItems`, `DeleteLog`.
  - Extended Events: `Server.EventSessions()` / `Database.EventSessions()` → `Server.XEvents().Sessions()` / `Database.XEvents().Sessions()`; `EventSessionByName`, `EventSessionRef`, `CreateEventSession` → `SessionByName`, `SessionRef`, `CreateSession`; `XEPackages`, `XEObjects`, `XEObjectColumns`, `XEMapValues`, `ReadEventFile`, `EventFiles` → `Packages`, `Objects`, `ObjectColumns`, `MapValues`, `ReadFile`, `Files`. `XEObjects` takes an `XEObjectKind`.
- **Breaking: one listing method per family, taking an `ObjectFilter`.** **Migrating:** `Tables()` → `Tables(TableQuery{})`; `TablesFiltered(f)` → `Tables(TableQuery{Filter: f})`; `TablesOfKind(k)` / `TablesOfKindFiltered(k, f)` → `Tables(TableQuery{Kind: k, Filter: f})`; `Views`, `SystemViews`, `StoredProcedures`, `SystemStoredProcedures`, `UserDefinedFunctions` and `SystemFunctions` take the filter directly (a zero `ObjectFilter{}` for all), and their `…Filtered` twins are gone.
- **Breaking: request types renamed.** **Migrating:** `JobStepRequest` → `JobStepDefinition`; `EventSessionSpec` → `EventSessionDefinition` (and `EventSession.Spec()` → `Definition()`); `ServerAuditSpec` → `ServerAuditDefinition`; `AttachSpec` → `AttachDatabaseRequest`; `FileModify` → `DatabaseFileChanges`; `QueueSettings` → `QueueChanges`; `RouteSettings` → `RouteChanges`; `MailAccountOptions` → `MailAccountChanges`; `MailProfileOptions` → `MailProfileChanges`; `MailConfigurationOptions` → `MailConfigurationChanges`; `AlertNotificationRef` → `OperatorAlert`; `JobNotificationRef` → `OperatorJob`; `SecurableRef` → `Securable`.
- **Breaking: signatures.**
  - `AttachDatabase(AttachDatabaseRequest)` returns the attached `*Database`.
  - `Table.SetChangeTracking(TableChangeTrackingOptions)` replaces the two booleans.
  - `Login.SetPasswordPolicy(PasswordPolicy)` replaces `checkPolicy, checkExpiration`.
  - `Server.ReadLog(logType, n, LogSearch)` takes the search; `ReadLogFiltered` is gone (pass a zero `LogSearch` for all entries).
  - `DatabaseFileInfo.Shrink(ShrinkFileOptions)` returns a `ShrinkResult`, not a size.
  - `Login.AddServerRoleMember` / `RemoveServerRoleMember` → `AddToServerRole` / `RemoveFromServerRole`; `Database.DatabaseRoles` → `Roles`.
- **Breaking: removed** — the agent per-property setters (`Job.SetDescription`, `SetCategory`, `SetOwner`, `SetStartStep`, `SetEmailNotify`, `SetDeleteLevel`; `Alert.SetTrigger`, `SetDatabase`, `SetDelay`, `SetNotificationMessage`, `SetCategory`, `SetJobResponse`; `Operator.SetEmailAddress`, `SetCategory`; `Schedule.SetFrequency`, `SetActiveRange`, `SetOwner`) in favour of `Job.Alter(JobChanges)` and its `Alert`, `Operator` and `Schedule` twins, which already existed; and the generic helper `Ptr`.
- **Typed fields** — database, file and filegroup states and types, and principal types, are named string types instead of `string`; comparing against the constants (`DatabaseOnline`, `FileRows`, `PrincipalSQLLogin`, …) still works.
- **Error messages carry the `gosmo: ` prefix once**: an exported method returns its error as it got it, and a helper whose caller wraps leaves the prefix off.
- **Version checks** go through `majorAtLeast`/`majorBefore`; an Azure edition and an unread version count as newest, and bit columns missing below their version read `false` (`bitSince`).
- Dependencies: `golang.org/x/net` v0.62.0.

### Fixed

- **A connection pool followed a dropped, detached or renamed database into an error.** The pool's connector now retargets to the login database (or `master`) when the current one goes away, and a drop or restore runs from `master`; `Connect` falls back to it when the configured initial database refuses the login.
- **A write inside `InTransaction` left the session in another database** after commit or rollback; the session returns to its home database.
- **A database access refusal stopped a login-to-user mapping scan** over every database; the refused one is reported and the rest are read. A user read that hit access contention is retried.
- **A pooled read or write held a lock on its database.** It switched the session with `USE`, so a concurrent `RESTORE`, `SET OFFLINE` or `SET SINGLE_USER` failed with "Exclusive access could not be obtained"; it now runs as an RPC of that database's own `sp_executesql` and the session stays in its login database. An argument type the RPC cannot declare is `ErrUnsupported`, not a fallback.
- **Statements with bound text** — Agent job, alert and schedule writes, and `Mail.Send` — bind their values as parameters instead of splicing them into the statement, and the statement observer shows the bound text.
- **Deadlock victims and Azure transient errors** failed reads that are safe to run again; they are retried (see `IsTransient`).
- **Query Store option writes** are validated by shape, closing an injection path through a crafted value.
- **`Sequence.NextValue` was retried after a transient failure**, which could skip a value; only acquiring the connection is retried now.
- **Version gates**: reflective tests now sweep every write for its guard; columns and syntax newer than the floor are gated consistently across indexes, tables and statistics.

## v0.1.0

The first minor release. Scripting is broader (extended properties, indexed
views, login server roles, database layout), the `tsql` sub-package makes the
T-SQL text layer usable without the driver, and every remaining boolean
"mode" parameter becomes a named type. Those type changes are the breaking
ones; each **Migrating** note says what a caller rewrites.

### Added

- **Package `tsql`** (`github.com/radix29/gosmo/tsql`) — the T-SQL text layer as a leaf package that imports only the standard library, so a consumer that builds or reads T-SQL text without connecting need not link the mssql driver. It holds `QuoteName`, `QuoteLiteral`, `QuoteAnsiLiteral` and `UnquoteName`; `CommentSafe` and `BlockCommentSafe` (a name kept from ending a `--` or `/* */` comment); and `Spans`, the lexical scanner behind every script-text rewrite, which splits text into code, comments, literals and quoted identifiers (`Span`, `SpanKind`, `Unescape`). `TestImportsOnlyStdlib` keeps the package a leaf, and `TestTSQLQuoterParity` pins its quoting to the driver's `TSQLQuoter`.
- **Extended properties in scripts** (`scripter_extended_properties.go`) — `ScriptOptions.ExtendedProperties` (on in `DefaultScriptOptions`, as in SSMS) appends one `sp_addextendedproperty` per property to the table, view, procedure, function and trigger scripts (the object's own, and its columns', parameters', indexes' and constraints'), and to the schema, database, user, role, type, sequence, synonym, XML schema collection, partition function/scheme and DDL trigger scripts. A value keeps its `sql_variant` base type; the statements are guarded by `fn_listextendedproperty` under `IncludeIfNotExists`.
- **`Database.EncryptionKey`** — the transparent-data-encryption key (`DatabaseEncryptionKey`: algorithm, length, state, and the server certificate or asymmetric key protecting it) from `sys.dm_database_encryption_keys`; `ErrNotFound` when there is none.
- **`Server.AvailabilityDatabaseCandidates`** — every database with each fact SQL Server checks before it joins an availability group (`AvailabilityDatabaseCandidate`: recovery model, log backup chain, read-only, snapshot, access mode, auto-close, mirroring), so a caller says which are refused and why.
- **`DatabaseRecoveryStatus` differential base** — `DifferentialBaseLSN`, `DifferentialBaseKnown` and `HasDifferentialBase` say whether a differential backup has a base (Msg 3035 otherwise); `Database.RecoverFromRestoring` brings a RESTORING database online.
- **`Database.IsDistributor`**, **`DatabaseFileInfo.SizeOnDiskKB`** (a snapshot's sparse-file footprint, filled by `Server.DatabaseFiles`) and **`DatabaseFileInfo.Shrink`**.
- **Database options** — `DBChaining`, `ForcedParameterization`, `DateCorrelation`, `HonorBrokerPriority`, `DelayedDurability`, `TargetRecoveryTimeSeconds`, `AcceleratedDatabaseRecovery` and `IsLedger` on `DatabaseOptions`; `DatabaseOption.NeedsExclusiveAccess`; `Database.PersistentVersionStoreFileGroup`; `QueryStoreIntervalMinutes`.
- **Permissions** — `SecurableClass.HasColumns`, `SchemaScoped` and `ColumnPermissionNames`; `PermissionsForPrincipal` and `FindSecurables` cover every securable class, types and certificates included.
- **Tables and columns** — `TableDetail.Owner` and `OwnedBySchemaOwner`; `Column.Collation` on create and alter; `Column.BoundRule`/`BoundDefault` (legacy bindings) on columns and user-defined types; `ServerTrigger`, `StoredProcedure` and `UserDefinedFunction` carry `UsesANSINulls`, `UsesQuotedIdentifier` and `IsCLR`.
- **Backup and login** — `VerifyOptions` (file number, checksum) for `VerifyBackup`; `ServerInfo.SupportsBackupCompression`; `ChangePasswordOptions.CheckPolicy` and `CheckExpiration`; `Scripter.DatabaseContext`.
- **Named modes** — `Termination`-style types replace booleans: `DeviceFileMode`, `MailProfileDefault`, `ScopedConfigReplica`, `FullTextRepopulation`, `MasterKeyRegenerateMode`, `ReplSessionFilter`, `ReconfigureMode`, `SessionScope`, `SignatureKind` and `TableDropMode`.

### Changed

- **Breaking: boolean mode parameters are named types.** **Migrating:**
  - `Database.Drop`/`Rename(…, force)` → `term Termination` (`TerminationRollbackImmediate` for `true`);
  - `Table.Drop(ctx, cascade)` → `DropTableOnly` / `DropTableCascade`;
  - `BackupDevice.Drop(ctx, deleteFile)` → `KeepDeviceFile` / `DeleteDeviceFile`;
  - `Server.ActiveSessions(ctx, includeSystem)` → `UserSessionsOnly` / `AllSessions`;
  - `Server.Reconfigure(ctx, override)` → `ReconfigureChecked` / `ReconfigureOverride`;
  - `SetDatabaseScopedConfig(…, forSecondary)` → `ScopedConfigPrimary` / `ScopedConfigSecondary`;
  - `AddSignature`/`DropSignature(…, counter)` → `PlainSignature` / `CounterSignature`;
  - `MasterKey.Regenerate(…, force, …)` → `MasterKeyRegenerate` / `MasterKeyForceRegenerate`;
  - `FullTextIndex.AddColumn`/`DropColumn(…, noPopulation)` → `FullTextRepopulate` / `FullTextNoPopulation`;
  - `ReplicationAgent.Sessions(ctx, hours, errorsOnly)` → `AllReplSessions` / `FailedReplSessions`;
  - `MailProfile.Grant`/`SetGrantDefault(…, isDefault)` → `MailNotDefaultProfile` / default.
- **Breaking: `VerifyBackup(ctx, opts VerifyOptions, targets...)`** takes the options first. **Migrating:** pass `VerifyOptions{}`.
- **Breaking: `SecurableRef.Type` and `PrincipalSecurable.SecurableType` are `SecurableClass`**, not strings.
- **Breaking: `AvailabilityGroup.RequiredSynchronizedSecondariesToCommit` is `*int`** — nil where the server has no such column.
- **Breaking: `TableDetail.SchemaOwner` is `Owner`** with `OwnedBySchemaOwner`.
- **`QuoteName`, `QuoteLiteral`, `QuoteAnsiLiteral` and `UnquoteName` forward to `tsql`.** Same signatures and output; existing callers need no change.
- **A forced `Drop`, `Rename` or `Detach` restores the access mode the database had** (MULTI_USER or RESTRICTED_USER) instead of forcing MULTI_USER; a database that refuses SINGLE_USER (RESTORING, RECOVERY_PENDING, OFFLINE) is dropped as it is and one in STANDBY has its sessions killed.
- **`ScriptLogin` adds `ALTER SERVER ROLE … ADD MEMBER`**; `ScriptUser` scripts an orphaned user under a comment; `ScriptView` scripts an indexed view's indexes, clustered first; `ScriptTable` leaves sparse columns out of a column-set table's DML.
- **`CreateDatabase`** places a file given without a path in the server's default data or log directory.
- **Index operations are refused before they run** when the index kind cannot take them, and Query Store intervals outside the server's allowed list, and a CHECK_POLICY/CHECK_EXPIRATION combination SQL Server rejects, are `ErrInvalidRequest`.
- **A server address with a bad port** is refused with a message naming it; `.` and `(local)` resolve to `localhost`, and `(localdb)\…` is refused.
- Dependencies: `shopspring/decimal` v1.6.0.

### Fixed

- **A panic in an `InTransaction` callback** now rolls back and keeps unwinding as the same panic, not as an error.
- **A read with arguments inside a transaction** left the session in another database; the `USE` is sent even when the session is already there.
- **Forced drop** failed for databases that cannot be set SINGLE_USER (RESTORING Msg 5052, RECOVERY_PENDING Msg 5181); the drop never ran. A detach no longer leaves a RESTRICTED_USER database MULTI_USER.
- **Snapshot file names** collided for data files differing only by extension (`db.mdf`, `db.ndf`); the extension is kept in the stem.
- **Table space split** double-counted LOB data of nonclustered indexes; the four parts now sum to `ReservedKB`. **tempdb file usage** read the configured size instead of the grown one.
- **`ALTER COLUMN` reset a string column's collation** to the database default when none was given; it keeps the current one.
- **`ENCRYPTION = DISABLED ALGORITHM`** was emitted for a disabled column encryption, a syntax error (Msg 102).
- **Permission reports** missed types, certificates and other securable classes; **dependencies** of an unqualified name resolved to the wrong schema and are flagged `IsCallerDependent`.
- **Scripts replayed wrongly:** scoped configuration values of non-text types were quoted as text; an index on a different filegroup than its table lost its `ON` clause; masking functions containing quotes; server triggers lost `ANSI_NULLS`/`QUOTED_IDENTIFIER`; a renamed module scripted its old name.
- **Setting a server option** left "show advanced options" on, or wrote 0 over a pending 1; the configured value is restored.
- **Password policy** statements were sent that SQL Server rejects (`CHECK_EXPIRATION` without `CHECK_POLICY`, `MUST_CHANGE` without both); they are refused before the statement.
- **A schedule's zero start/end date and time** documented and handled as msdb reads them.
- **Float16 vectors** in concatenated dynamic-SQL literals are now noted in the script.

## v0.0.17

Two new families — Full-Text Search and Replication — plus Live Query
Statistics reads and one permission entry point for every securable. The
breaking changes move the last few `Database`-level writes onto their handles
and replace the per-class Grant/Deny/Revoke methods. Each **Migrating** note
says what a caller rewrites.

### Added

- **Full-Text Search** (`fulltext.go`, `fulltext_write.go`, `scripter_fulltext.go`) — `Server.FullTextInfo` (installed state, languages, document types); `Database.FullTextCatalogs`/`FullTextCatalogByName`/`FullTextCatalogRef`/`CreateFullTextCatalog`, with `Rebuild`, `Reorganize`, `SetDefault`, `SetOwner`, `Drop` and `Indexes`; `FullTextStoplists` with `AddStopword`, `DropStopword`, `DropLanguageStopwords`, `DropAllStopwords` and `Stopwords`; `SearchPropertyLists` with `AddProperty`, `DropProperty` and `Properties`; `Database.FullTextIndexes` and `Table.FullTextIndex`/`FullTextIndexRef`/`CreateFullTextIndex`, with `Enable`/`Disable`/`SetEnabled`, `AddColumn`, `DropColumn`, `SetChangeTracking`, `SetStoplist`, `SetSearchPropertyList`, `StartPopulation`/`StopPopulation`/`PausePopulation`/`ResumePopulation` and `Populations`. `Scripter.ScriptFullTextCatalog`/`ScriptFullTextStoplist`/`ScriptSearchPropertyList`/`ScriptFullTextIndex` script each family. The index read is versioned per major (`testdata/version_gates/fulltext_indexes.sql`); the capability keys for full-text DROP and CREATE were probed on majors 14 and 17.
- **Replication, read-only** (`replication.go`, `replication_subscription.go`) — `Server.ReplicationInfo` (distributor, publishers, replicated databases), `DistributionDatabaseRef`, `Database.Publications`/`PublicationByName`, `Server.LocalPublications`, `Publication.Articles` and `Subscriptions`, `Database.LocalSubscriptions`/`Server.LocalSubscriptions` for the subscriber end. `PublicationType`, `SubscriptionType` and `SchemaOption` (with `Options()`) decode the catalog's bit fields. gosmo creates and alters none of it.
- **Replication Monitor reads** (`replication_monitor.go`) — `DistributionDatabase.CanMonitor`, `MonitorPublications`, `MonitorSubscriptions`, `Agents`, `Errors`; `Server.MonitorPublishers`; and per agent `Sessions` (by hours, errors only) and `SessionActions`. `ReplAgentStatus`, `ReplAgentKind` and `MonitorWarning` decode status, kind and the warning bit mask. A database without monitor access answers through `CanMonitor` instead of failing the read.
- **Live Query Statistics** (`query_profile.go`) — `Server.QueryProfiles` (`sys.dm_exec_query_profiles`, one row per operator per thread), `Server.InFlightPlan` (`sys.dm_exec_query_statistics_xml`, the showplan with the counters so far; `ErrNotFound` when idle) and `Server.SessionLoginTime`. Both describe another session, so a caller polls on a connection of its own.
- **`ApplyPermission`** (`permission_options.go`) — `Server.ApplyPermission` and `Database.ApplyPermission(ctx, verb, Securable, perm, principal, opts)` issue one GRANT, DENY or REVOKE on any securable class. `PermissionVerb`, `SecurableClass` (`PermissionNames()` lists the permissions a class accepts), `Securable` and `PermissionName` replace the per-class methods; the allowlist per class is unchanged and a name outside it is `ErrInvalidRequest`. Classes now include full-text catalogs, stoplists and search property lists.
- **`Server.BlockedRequests(ctx, clientPID)`** (`server_activity.go`) — the requests of one client process that another session blocks, longest wait first, with the blocker's login, host and program. Negative blocking ids and the reading connection are left out.
- **`SetEnabled(ctx, on)`** on every handle that has `Enable`/`Disable` — `Login`, `Job`, `Alert`, `Operator`, `Schedule`, `ServerAudit`, `ServerAuditSpecification`, `DatabaseAuditSpecification`, `DatabaseTrigger`, `ServerTrigger`, `PlanGuide`, `SecurityPolicy` and `FullTextIndex`; `set_enabled_test.go` pins that each maps to its pair.
- **`ErrInvalidRequest`** (`errors.go`) — a call refused for its own arguments before any statement is sent (a permission name outside the allowlist, an empty column list, an unsafe value). Distinct from `ErrUnsupported`, where the request is well formed but gosmo has no form for it, and from `ErrSchemaRequired`. `invalid_request_test.go` enforces that every such refusal wraps it.
- **`ScriptDatabase` writes the layout and options** — every filegroup's files with `SIZE`, `MAXSIZE`, `FILEGROWTH` and `FILENAME`, empty and read-only filegroups, `FILESTREAM` options, and the options that differ from a new database's (auto-close, auto-shrink, auto statistics, page verify, trustworthy, read-committed snapshot, snapshot isolation, change tracking), plus Query Store. Round-trip tests replay the script under a new name and compare the catalog.
- **Query Store `WAIT_STATS_CAPTURE_MODE`** — `SetQueryStoreOptions` sets it on SQL Server 2017 and later and leaves it out below; the scripter and the setter share one option list (`queryStoreOnOptions`).
- **Backup set types** — `BackupSetType` with `IsDifferential`, `RestoreVerb` and `PlacesFiles`, so a client picks the restore action from the set's own kind; `BackupHeader.SetType` (replacing `BackupType`).
- **Smaller additions** — `Login.UserMappingsIn(ctx, dbs)` (one round trip for a given list of databases), `SplitName` (a dotted name split by the quoting rules), `Database.RuleDefinitions`/`DefaultDefinitions`, `DatabaseFileInfo.IsPrimaryFile`, `ExtendedProperty.IsNull`, `Job` and `Schedule` child reads on a `Ref` handle (the id is looked up by name), `ErrHandleNotLoaded` for every other `Ref` child read, `perDatabaseBatch` for per-database listings.

### Changed

- **Breaking: permission writes are `ApplyPermission`.** `GrantPermission`/`DenyPermission`/`RevokePermission`, the `…SchemaPermission`, `…DatabasePermission` and `…ColumnPermission` forms on `Database`, `…ServerPermission` on `Server` and `User.Grant`/`Deny`/`Revoke` are removed. **Migrating:** `db.ApplyPermission(ctx, VerbGrant, Securable{Class: SecurableTable, Schema: s, Name: n}, perm, principal, opts)`; column scope is a `Securable` field.
- **Breaking: change tracking is on the table.** `Database.SetTableChangeTracking` and `TableChangeTrackingFor` are `Table.SetChangeTracking` and `Table.ChangeTracking`. **Migrating:** `db.TableRef(s, n).SetChangeTracking(ctx, true, false)`.
- **Breaking: signatures are on the module.** `Database.AddSignature`/`DropSignature` are the same pair on `StoredProcedure`, `UserDefinedFunction` and `Trigger`. **Migrating:** `db.StoredProcedureRef(s, n).AddSignature(ctx, by, false)`; an inline function cannot be signed.
- **Breaking: file listings return `*DatabaseFileInfo`.** `FileGroup.Files` is `[]*DatabaseFileInfo` and the separate `DatabaseFile` type is gone; sizes are `SizeKB`, `MaxSizeKB`, `GrowthKB` and `GrowthPercent`. **Migrating:** read the same fields from `DatabaseFileInfo`; `IsPrimaryFile` is a method.
- **Breaking: `BackupHeader.BackupType` is `SetType`** (`BackupSetType`), mapped from the header's numeric column without folding partial backups into a database backup.
- **`ErrUnsupported` reads "not supported"**, not "not supported by the scripter" — it is returned outside the scripter too. Match it with `errors.Is`.
- **Reordering Agent steps** re-adds a moved step with its "go to step N" actions as "go to next step" and writes the real targets in one repair pass, following `sp_delete_jobstep`'s actual remapping.
- **A schedule without `ActiveStartDate`** leaves `@active_start_date` out so msdb fills in the server's today.
- **`ScriptDatabase` and setters write file sizes** in MB from 2 TB up (`fileSizeLiteral`).
- Dependencies: Go toolchain 1.27.2, `azcore` v1.23.3, `golang.org/x/{crypto,net,sync,sys,text}` updated.

### Fixed

- **Reordering Agent steps rolled back** for a legitimate order — moving "step 3, on failure go to step 1" to the top made `sp_verify_jobstep` reject a step that goes to itself (Msg 14235).
- **A schedule's start date shifted by a day** for a client in another time zone than the server.
- **Extended properties with a NULL value** failed the whole read; `Value` is "" and `IsNull` is set.
- **Statistics histograms** rendered a NULL key as `<nil>` and a binary key as a decimal byte list; keys now render as the server prints them, by the leading column's type.
- **Files of 2 TB and larger** scripted as `Msg 102` (`2147483648KB`), and a file size over 2 GB overflowed; sizes read as `bigint`.
- **`LOGINPROPERTY` "never" dates** came back as the server's 1900-01-01 sentinel shifted by its UTC offset; they are the zero `Time`.
- **Query Store wait reports** counted an execution once per wait category; the across-category report folds categories first.
- **`…Ref` handle child reads** asked for id 0 and answered "no children" (assembly files, alert notifications, availability replicas, job steps and schedules); they now look the id up by name or return `ErrHandleNotLoaded`.
- **A database that cannot be entered** (Msg 924) failed a whole per-database batch before its TRY ran; the procedure is named through a variable (`perDatabaseExec`).
- **Float16 vector in dynamic SQL** is noted in the script, since the replay would fail with Msg 195.

## v0.0.16

Three new families — Extended Events, Resource Governor and Database Mail —
plus transactions, restore planning and server-activity reads. The breaking
changes finish the v0.0.15 pass: writes on files, filegroups, role members,
Agent steps, categories and schedules move onto their handles. Each
**Migrating** note says what a caller rewrites.

### Added

- **Extended Events** (`extended_events.go`, `extended_events_read.go`, `extended_events_script.go`, `extended_events_templates.go`) — `Server.EventSessions`/`EventSessionByName`/`EventSessionRef`/`CreateEventSession(EventSessionSpec)`, the same four on `Database` for Azure SQL Database, and on a session `Spec`, `Status`, `Start`, `Stop`, `Alter` (the minimal ADD/DROP diff against the catalog), `AddTarget` and `Drop`. `ReadEventFile` resumes from an `EventFileCursor` (`ErrEventFileGone` when a rollover deleted the file), `ReadRingBuffer` returns decoded `XEvent`s, and `DecodeEventXML`/`DecodeRingBuffer` decode XML a caller already holds. `XEPackages`/`XEObjects`/`XEObjectColumns`/`XEMapValues` read the event, action and target library (cached per `Server`). `XEProfilerStandard`, `XEProfilerTSQL` and `XESessionTemplates` carry SSMS's definitions; `ScriptEventSession` scripts a session. Live data is polled from a target, never from the undocumented XE stream.
- **Resource Governor** (`resource_governor.go`, `resource_governor_write.go`, `scripter_resource_governor.go`) — `Server.ResourceGovernor`, `ResourceGovernorStatus` (in force, with the pending-reconfigure flag), `ResourcePools`, `WorkloadGroups`, `ExternalResourcePools` with `ByName` forms, and `ResourcePoolStats`/`WorkloadGroupStats`. Writes: `Create*`, `Alter` and `Drop` on each, a pool's `Affinity` (`AFFINITY SCHEDULER`/`CPU`, `NUMANODE`, `AUTO`) and, on `ResourceGovernorRef()`, `SetClassifier`, `SetMaxOutstandingIOPerVolume`, `Reconfigure`, `Enable`, `Disable` and `ResetStatistics`. No write reconfigures by itself. `ClassifierFunctionCandidates` lists what can be a classifier. The scripter emits only options that differ from the defaults. Affinity beyond processor group 0 goes through `Server.Schedulers`.
- **Database Mail** (`database_mail.go`, `database_mail_write.go`, `scripter_database_mail.go`) — accounts, profiles with their ordered accounts, profile security (`MailPrincipalProfiles`; SID `0x00` is public), `MailConfiguration`, `MailStatus`, `MailQueues`, `MailItems`/`MailItemByID` and `MailEvents`, with filters. Writes: `CreateMailAccount`/`CreateMailProfile`, `Alter`/`Drop` on each handle, `SetAccounts`, `Grant`/`SetGrantDefault`/`Revoke`, `SetMailConfiguration`, `StartDatabaseMail`/`StopDatabaseMail`, `DeleteMailItems`/`DeleteMailLog` and `SendMail(MailMessage)`, which returns the `mailitem_id` and is never retried. `ScriptMailAccount`/`ScriptMailProfile`/`ScriptDatabaseMail` write the password as a placeholder. `ErrMailProfileInvalid`, `ErrMailNoDefaultProfile`, `ErrMailStopped` and `ErrMailXPsDisabled` name the refusals.
- **`Server.InTransaction(ctx, fn)`** (`transaction.go`) — several writes as one transaction on one session; `fn`'s nil commits, an error, a panic or cancellation rolls back. A nested call on the same `Server` joins; the paths that need a session of their own (`Backup`/`Restore` with progress, `BulkInsert`, the effective-permission impersonations) are refused with `ErrUnsupported`. Observers hear after `COMMIT`. Multi-statement writes (`CreateJob`, `ReorderSteps`, `SetAccounts`, cascading `Table.Drop`) join it instead of opening their own.
- **Restore planning** (`restore_plan.go`) — `BackupHeader.SetNumber`, `BackupInfo.SetNumber`/`Restorable`, `BackupSetAt`, `RestoreRelocation` (`Moves`, `NeedsFileList`) and `RestoreOptions.FromHeader`, so a client picks the set and the file placement by the rules the server enforces. `Server.BuildBackupStatement` joins `BuildRestoreStatement` as a method.
- **Server activity and tempdb** (`server_activity.go`, `tempdb_usage.go`) — `HasViewServerState`, `PerformanceCounters` (decode by `CounterType`), `WaitStats`, `FileIOStats`, `MemoryClerks`, `RequestActivity`, `HostCPU`, and `TempDBSpace`/`TempDBFiles`/`TempDBObjects`/`TempDBSessions`. Raw readings; rates are the caller's.
- **CLR modules script** (`scripter_module_clr.go`) — CLR procedures, functions and triggers (database and server) are rebuilt from the catalog, with default parameter values; `UserDefinedFunction.FuncType` is a `FunctionType` (`IsScalar`, `IsCLR`) and CLR functions are listed.
- **Module text by name** — `Definition(ctx)` on procedures and functions beside the existing view, trigger, rule and default forms.
- **Table-valued functions and user-defined aggregates in `Catalog`** — `Catalog.Functions` (`IF`/`TF`/`FT`, with result columns) and `Catalog.Aggregates` (`CatalogAggregate`), kept out of `Objects`.
- **Agent** — `Server.AgentMailSettings`/`SetAgentMailSettings`, `ScheduleByID`, `Job.IsSystem`, `Category.Server`/`CategoryRef`, and `Job.AddSchedule` returns the `*Schedule` it made.
- **Linked servers** — `LinkedServerDatabases` and `LinkedServerCatalog` read a remote SQL Server's catalog through `OPENQUERY`.
- **Names that follow the collation** (`collation.go`) — `CollationIgnoresCase`, `SameName` and `NameKey` compare and key names the way the scope's collation does; `Database.CallerDefaultSchema` reads the caller's default schema.
- **Error classification** — `ClassifyRefusal` (`RefusalKind`), `IsPermissionDenied`, `IsMissingOrDenied` and `IsAlreadyExists`, keyed on the error number, never the wording. `ErrAmbiguous` for a name the catalog does not make unique.
- **Quoting** — `QuoteNameIfNeeded`, `UnquoteName`, `IsReservedKeyword` (pinned against the parser by a live test) and `QuoteAnsiLiteral`.
- **Scripting** — `WithScriptSecrets` shows real secrets in a capture (an observer always sees placeholders), `ScriptCollector.Entries`/`Len`, `float16` vector and 2022 external-table options, `StartPlanCapture` (`PlanMode`), `Server.Context()` (cancelled by `Close`, which now stops every statement in flight), `ServerInfo.IsWindows`, `JoinServerPath`/`ServerPathBase`/`ServerPathDir`/`ServerPathExt`, `DatabaseFileInfo`/`FileGroup` `Database()`, `ConnectionOptions.ConnectionString(maskSecrets)`, `DetachedDatabase.LogFiles`, `Certificate.IsExpired`, `Login.IsSystem`/`IsSQLLogin`, `QueryStoreInfo.IsReadable`.

### Changed

- **Breaking: file and filegroup writes are on the handle.** `AlterFile`, `RemoveFile`, `RemoveFileGroup`, `SetDefaultFileGroup` and `SetFileGroupReadOnly` on `Database` are now `FileRef(n).Alter`/`Drop` and `FileGroupRef(n).Drop`/`SetDefault`/`SetReadOnly`. **Migrating:** call the method on the handle; `Files` and `FileGroups` return the same handles, populated.
- **Breaking: role membership is on the role.** `Database.AddRoleMember`/`RemoveRoleMember` are `DatabaseRole.AddMember`/`RemoveMember`; `ServerRole` gains the same pair. **Migrating:** `db.RoleRef(r).AddMember(ctx, m)`.
- **Breaking: Agent writes follow the handle shape.** `Job.AddStep`/`InsertStep` return the `*JobStep`; `JobStep.Delete` is `Drop`; `Alert.RemoveNotify` is `RemoveNotification`; `Server.DeleteCategory` is `Category.Drop`; `JobScheduleRequest` is `CreateScheduleRequest`; `AttachSchedule`/`DetachSchedule` take the `*Schedule`, not its name. **Migrating:** attach by `ScheduleByID`, which is unambiguous.
- **Breaking: `Credential.Alter` and `DatabaseScopedCredential.Alter` take `CredentialOptions`** instead of `(identity, secret)`.
- **Breaking: `BuildBackupStatement` is `Server.BuildBackupStatement`**, as `BuildRestoreStatement` already was.
- **Breaking: `ObjectKey` and catalog keys use a separator no name can hold**, so `a.b` in schema `x` and `a` in schema `x.b` no longer collide. **Migrating:** build keys with `ObjectKey`, never by concatenation.
- **A by-name lookup returns the catalog's spelling** on a case-insensitive server, not the one the caller typed (`UserByName` included).
- **`ScheduleByName` refuses a name two schedules share** with `ErrAmbiguous`; use `ScheduleByID`.
- **Login setters mirror their fields**, so a handle read before a write shows the new value without a reload.
- **Multi-statement writes are all-or-nothing** (`execAtomic`) — `CreateJob`, `ReorderSteps`, `SetAccounts`, `CreateLogin` with defaults, `AddSchedule` with an owner, `CreateMailAccount` with a timeout and cascading `Table.Drop` run in one transaction, and a failure leaves nothing behind.
- **Name comparisons in gosmo's queries use `COLLATE DATABASE_DEFAULT`** where a schema name meets a catalog column, so a case-sensitive database no longer raises a collation conflict.
- **A statement runs `USE` only when the session is in another database**, and a failed `USE` is reported as itself, not as the query's failure.
- Dependencies: `shopspring/decimal` v1.5.0, `azure-sdk-for-go` internal v1.13.0.

### Fixed

- **Case-sensitive databases and collation conflicts** — name lookups, `Scripter` table children whose names differ only by case, and schema comparisons failed or returned the wrong object.
- **Script of a table-valued function or a schema-bound dependent** — a table-valued function listed as a table; `DROP TABLE` did not name the schema-bound modules in its way; `ScriptTable` read dependents it only needed to drop.
- **A foreign key referencing a table was scripted wrongly on `DROP`.**
- **Hostile names in script comments** — the scripter now writes a name into a comment safely.
- **`Index.Fragmentation` and `Table.FragmentationStats`** accepted any mode string; `FragmentationMode` is now normalised.
- **A restore moved files into a name the server could not create** — a Windows path with `\ / : * ? " < > |`, or a set number that did not match its `FILELISTONLY`.
- **Mail profile accounts** compared names without the server's collation.
- **A secret reached a captured script** — `redactSecrets` now replaces whole literals, so a password that contains a quote is still hidden.
- **A write that reads a value back could be retried** — `execScan` runs it once, and a test pins that no write goes through `query`/`queryRow*`.

## v0.0.15

A consolidation release: the API now has one shape everywhere, and most of
the change is breaking. Each **Migrating** note says what a caller rewrites;
nothing that was possible before is gone, except the `*Seq` iterators.

### Added

- **Symmetric keys** (`symmetric_key.go`) — `Database.SymmetricKeys`/`SymmetricKeyByName`/`SymmetricKeyRef`/`CreateSymmetricKey(CreateSymmetricKeyRequest)`, `key.AddEncryption(enc, dec)`/`DropEncryption`/`SetOwner`/`Drop`. Each key carries its `Encryptions` (certificate, asymmetric key, symmetric key, password); the database master key is excluded. `AddEncryption`/`DropEncryption` need the key open, so `OPEN`, `ALTER` and `CLOSE` go as one batch on one connection, and a failed `ALTER` still closes the key before its error is re-raised. `SymmetricKeyAlgorithm` and `SymmetricKeyEncryptionKind` name the grammar's values.
- **The database master key as an object** (`master_key.go`) — `Database.MasterKey()` (nil when absent or invisible), `MasterKeyRef()`, and on it `Regenerate`, `AddEncryption`/`DropEncryption` (service master key or password), `Backup(file, encryptionPassword, openPassword)` and `Drop`. `openPassword` opens a key the service master key no longer encrypts. `CreateMasterKey` takes a `CreateMasterKeyRequest` and returns the key.
- **Module signatures** (`signature.go`) — `Database.ModuleSignatures`, `SignaturesOn(schema, module)`, `SignableModules`, `AddSignature`/`DropSignature(schema, module, Signer, counter)`, and `Certificate.SignedModules`/`AsymmetricKey.SignedModules`. `ADD [COUNTER] SIGNATURE` is how a module gets a permission its caller lacks, and none of it was reachable before.
- **More certificate and asymmetric-key writes** — `Certificate.Backup(CertificateBackupSpec)` (files on the *server*, private key optional), `RemovePrivateKey` and `SetOwner` on both, `Database.CreateAsymmetricKey(CreateAsymmetricKeyRequest)` for generated keys, and `FromProvider` (`ProviderKey`) on both key requests for keys held by an EKM provider. `Certificate` gains `IssuerName`, `SerialNumber`, `KeyLength`, `Owner`, `AttestedBy`, `IsActiveForBeginDialog` and `PvtKeyLastBackupDate`; `AsymmetricKey` gains `Owner`, `ProviderType` and `AttestedBy`. `FROM PROVIDER` is unit-tested only — see `OPEN-THREADS.md`.
- **Four more scripting verbs** — `Scripter.ScriptCertificate` (`FROM BINARY` of the public certificate, never the private key), `ScriptAsymmetricKey` and `ScriptSymmetricKey`. Neither key's material can be read back, so both script a *new* key with the same algorithm, owner and encryptions, passwords as placeholders. Plus `ScriptStatistic`, keeping the filter, `NORECOMPUTE` and `INCREMENTAL`.
- **`ScriptTable` recreates what it read** (`scripter_table.go`, `scripter_table_kinds.go`, `scripter_index.go`) — each of these was dropped without a word before, so a "Script as CREATE" cloned a different table: `datetime2(0)`-style precision, CHECK and FOREIGN KEY trust and `NOT FOR REPLICATION`, `PERSISTED`, `ROWGUIDCOL`, `SPARSE` and column sets, `MASKED WITH`, the system-versioning columns, period, history table and `HISTORY_RETENTION_PERIOD`, schema-qualified alias types, typed `xml` columns, `vector(n)` columns, a column `COLLATE`, a heap's and each partition's `DATA_COMPRESSION`, `LOCK_ESCALATION`, an ordered columnstore's `ORDER (…)`, and each index's options and disabled state. It now also scripts graph node and edge tables with their edge constraints, memory-optimized tables and hash indexes, `FILESTREAM`/`TEXTIMAGE_ON`, Always Encrypted columns, ledger tables, FileTables, external tables (with their data source and file format, each guarded), XML and spatial indexes. A module script opens with the `ANSI_NULLS`/`QUOTED_IDENTIFIER` it was compiled under. `live_script_fidelity_test.go` and `live_script_facets_test.go` replay a script into a second database and compare the catalogs; what is still missing is in `OPEN-THREADS.md` § Scripter fidelity.
- **Catalog detail the scripter needed, as fields** — `Column` gains `TypeSchema`, `IsUserDefinedType`, `XMLSchemaCollection`(`Schema`)/`IsXMLDocument`, `VectorDimensions`/`VectorBaseType`, `IsSparse`/`IsColumnSet`, `IsPersisted`, `IsFileStream`, `IsHidden`, `GeneratedAlwaysType`, `GraphType`, `MaskingFunction`, the Always Encrypted trio and `IdentityNotForReplication`; `Parameter` the same type facets. `Index` gains `OptimizeForSequentialKey`, `StatisticsNoRecompute`, `CompressionDelay`, `PartitionCompression`, `ColumnstoreOrder`, `BucketCount`, the XML (`IsPrimaryXML`, `PrimaryXMLIndex`, `SecondaryXMLType`) and spatial (`Tessellation`, `BoundingBox`, `GridLevels`, `CellsPerObject`) facets. `ForeignKey`/`CheckConstraint.IsNotTrusted`, `CheckConstraint.IsNotForReplication`, `Table.EdgeConstraints` (`EdgeConstraint`), `Login.DefaultLanguage`/`IsPolicyChecked`/`IsExpirationChecked`, `User.MappedObject`, `PartitionFunction.MaxLength`/`Precision`/`Scale`, `Sequence.Precision`/`Scale`/`LastUsedValue`.
- **`CreateUserRequest`** (`database_users.go`) — every kind of database user, as `UserKind`: for a login, with a password (contained), without a login, Windows, from a certificate or asymmetric key, and from an external provider.
- **Rename and Transfer on every schema-scoped handle** (`schema_object.go`) — `Rename(newName)` on tables, views, procedures, functions, triggers, sequences, synonyms, rules, defaults and alias types; `Transfer(targetSchema)` on all of those but the trigger, plus table and CLR types, XML schema collections and queues. `Table.RenameConstraint`. The class keyword `ALTER SCHEMA … TRANSFER` needs (`TYPE::`, `XML SCHEMA COLLECTION::`) is added for the caller.
- **Thirty-four more `Ref` handles** — every schema-scoped family, the keys, partition functions and schemes, roles, schemas, assemblies, external resources, the Service Broker families, and `Table.IndexRef`: fifty-six in all.
- **`Server.ApplyConfiguration([]ConfigChange, ConfigApplyOptions)`** (`server_config.go`) — several `sp_configure` changes in one batch with one `RECONFIGURE`, switching `show advanced options` on for the batch and back when it was off (a bare `sp_configure` of an advanced option fails Msg 15123).
- **`Server.ReleaseIdleConnections`** (`connection.go`) — closes the pool's idle sessions, which otherwise sit in the last database they read and block exclusive access. Detach, rename, drop, `SET READ_ONLY`, RCSI and filegroup read-only call it themselves.
- **`Server.DefaultPaths`** — the data, log and backup defaults read now; `Info()`'s fields are the connect-time snapshot. **`Server.AgentCounts`** — the Agent node's five counts in one query. **`Server.CategoryByName`**.
- **`WithStatementObserver(ctx, fn)`** (`script.go`) — the executing twin of `WithScript`: `fn` sees every statement a write ran successfully, so a caller running several writes learns which reached the server before one failed.
- **`WithScriptServer(ctx, name)`** — relabels captures meant for another instance (an availability group secondary's `JOIN`). A capture is now a `ScriptEntry{Server, Database, SQL}`; `ScriptCollector.String()` renders the whole run with `GO` after each statement, `USE` wherever the database changes and a `-- on <server>` line per instance, and `Statements()` gives each entry standalone.
- **`RestoreOptions.CloseExistingConnections`** — SSMS's "Close existing connections", in the same batch as the `RESTORE` so a reconnecting client cannot take the freed slot. `SINGLE_USER WITH ROLLBACK IMMEDIATE` on-premises, session kills on a Managed Instance or a `STANDBY` database; access is restored even when the restore fails.
- **`Index.IncludedColumnsSupported()`**, **`Index.Table()`**, **`Statistic.Table()`**, **`View.Triggers`**, **`Database.SequenceByName`/`StoredProcedureByName`/`SynonymByName`**, **`Column.TypeString()`**/**`TypeString(dt, maxLength, precision, scale)`**, **`UserDefinedDataType.BaseTypeString()`**, **`UserKind.String()`**, and `Database()` back-pointers on the module handles, `MasterKey`, `SymmetricKey` and `ModuleSignature`.
- **`ErrSchemaRequired`** and **`ErrUnsupported`** (`errors.go`) — see Changed.
- **Capabilities.** `DatabaseSecurableCertificate`, `DatabaseSecurableAsymmetricKey` and `DatabaseSecurableSymmetricKey` joined the per-securable `CONTROL` probe.

### Changed

- **Breaking: one form per method.** The context-free `Foo` delegates are gone and each `FooContext` is now `Foo(ctx, …)` — 676 pairs. **Migrating:** drop the `Context` suffix; a call without a context gains `ctx` as its first argument.
- **Breaking: the `*Seq` iterators are removed** — all 128. Each ran its slice method to completion before yielding, so it saved no query and no memory (`ARCHITECTURE.md` § No iterators). **Migrating:** call the slice method and range over the result.
- **Breaking: every `Create*` is `CreateX(ctx, CreateXRequest) (*X, error)`.** The positional forms (`CreateSchema(name, owner)`, `CreateUser(user, login, schema)`, `CreateLogin(name, password, opts)`, `CreateBackupDevice(name, type, path)`, …) take a request value, the `*Spec`/`*Options` request types are renamed `*Request` (`CertificateSpec` → `CreateCertificateRequest`, `CreateDatabaseOptions` → `CreateDatabaseRequest`, …), and each returns the created object, read back from the catalog — a name-only `Ref` handle under `WithScript`. `CreateColumnMasterKeyWithSignature` folded into `CreateColumnMasterKeyRequest.Signature`. **Migrating:** build the request; ignore the result where it is not wanted.
- **Breaking: writes on an existing object are methods on its handle.** `Database.Drop*`, `RenameObject`, `RenameTable`, `TransferObject`, `TransferType`, `TransferXMLSchemaCollection` and `RenameUserDefinedDataType` are gone; `Server.DropDatabase`/`RenameDatabase`/`DetachDatabase`/`DropLogin`/`DropServerRole` are `Database.Drop`/`Rename`/`Detach`, `Login.Drop` and `ServerRole.Drop`; `Database.AlterBrokerQueue`/`AlterRoute` are `BrokerQueue.Alter`/`Route.Alter`. `Index` methods no longer take the `*Table` (the index knows it), `Table.TruncateTable` is `Truncate`, `JobStep.Update` is `Alter`. **Migrating:** `db.DropView(ctx, s, n)` becomes `db.ViewRef(s, n).Drop(ctx)`, and so on.
- **Breaking: string modes are typed.** Availability group and replica modes (`ClusterType`, `BackupPreference`, `AvailabilityMode`, `FailoverMode`, `SeedingMode`, `AllowConnections`), Query Store states and modes, `UserAccess`, `DataCompression`, `ChangeTrackingUnit`, `FragmentationMode`, and database- and server-scope permission names (`DatabasePermission`, `ServerPermission`). **Migrating:** use the named constants; a string literal still converts.
- **Breaking: one permission method per verb and scope.** The eighteen `...WithOptions` twins merged into `Grant`/`Deny`/`Revoke…Permission`, which take `PermissionOptions` last; the zero value is the plain statement.
- **Breaking: option structs replace positional flags** — `Index.Rebuild(IndexRebuildOptions)` (was `Rebuild`/`RebuildWithOptions`), `Index.SetOptions(IndexSetOptions)` with nil meaning "leave alone" (`SetLockOptions` folded in), `Login.ChangePassword(pw, ChangePasswordOptions)`, `Table.CreateStatistic(CreateStatisticRequest)`. `SetDatabaseOption`, `SetReadOnly` and `SetFileGroupReadOnly` take a `Termination`; `RestoreOptions.Recovery` is a `RestoreRecovery` (`NoRecovery` and `StandBy` folded in, `StandBy` renamed `StandByFile`); `Index.UpdateStatistics` takes a sample.
- **Breaking: backup locations are `BackupTarget`s everywhere.** `BackupOptions.Devices` and `RestoreOptions.Devices` were strings sniffed for a URL and could not name a logical device. `BackupHeaders`, `BackupFileList` and `VerifyBackup` take `targets ...BackupTarget`, so a striped set is read whole; the string and `...From` variants are gone. `BuildRestoreStatement` is a `Server` method, because the batch it writes depends on the instance.
- **Breaking: renames for one vocabulary** — `ChangeOwner` → `SetOwner` (`Schema`, `DatabaseRole`, `ServerRole`); `SetState(on)` → `Enable`/`Disable` on audits and audit specifications; `ColumnTypeString(col)` → `col.TypeString()`; `ScriptCollector.Statements` (field) → `Entries []ScriptEntry` with a `Statements()` method.
- **Breaking: numeric catalog values that can exceed int64 are strings** — `Sequence.StartValue`/`Increment`/`MinValue`/`MaxValue`/`CurrentValue` and `Column.IdentitySeed`/`IdentityIncrement`, as the decimal digits the catalog holds. A `decimal(38,0)` sequence or identity failed the whole listing with an arithmetic overflow. `ColumnDefinition.Precision`/`Scale` are `*int`, nil meaning the type's default.
- **An empty schema is refused, never guessed** — every call taking a schema-scoped name returns `ErrSchemaRequired` for `""`. It meant `dbo` to some calls and the caller's default schema to others, so `DropTable("", "t")` could drop `sales.t`.
- **`ScriptTable` refuses what it cannot express** with `ErrUnsupported` — a ledger history table and a dropped ledger table — rather than scripting a plain table that `DROP AND CREATE` would destroy the original with.
- **`CertificateByName` and `AsymmetricKeyByName` return `ErrNotFound`** for a missing key, like every other by-name lookup, instead of `(nil, nil)`.
- **`QuoteLiteral` returns an `N'…'` literal**, and every internal literal goes through it.
- **`ConnectTimeout` covers the TCP dial** — gosmo writes it as `dial timeout` too, since the driver applies `connection timeout` only after the dial and otherwise dials on its own 15 s. A `dial timeout` in `ExtraParams` overrides it rather than being refused.
- **`BackupInfo` is one entry per backup set** — `BackupHistory` folds a striped set's media families into `Devices`, with `Position`, `MediaSetID`, `BackupSetID` and `MirrorCount`.
- Role-member and other list aggregates use `FOR JSON PATH` and `encoding/json` (`sql_agg.go` `jsonList`) instead of `FOR XML PATH` string splitting.
- The scripters share one `CREATE`/`DROP` envelope (47 hand-written copies before) and the table scripter moved to `scripter_table.go`, `scripter_table_kinds.go`, `scripter_index.go` and `scripter_module.go`.
- `examples/iterators` is removed with the iterators.
- Dependencies: `azcore` v1.23.2, and indirectly `microsoft-authentication-library-for-go` v1.10.1 and `hashicorp/go-uuid` v1.0.4.

### Fixed

- **A captured write runs as captured** (`script.go`) — `Index.Rename`, `Table.Rename` and `Table.Drop(cascade)` recorded their `@p1` placeholders, so a Script Changes result failed with "Must declare the scalar variable". Bound parameters are now substituted as literals.
- **`Table.Drop(cascade)` is atomic** (`table.go`) — it was two executions, and a failed `DROP TABLE` left the table in place with its incoming foreign keys already gone.
- **`Index.SetIncludedColumns` keeps the index as it was** — it rebuilt the index without its fill factor, pad, lock, `NORECOMPUTE` and `IGNORE_DUP_KEY` options, and on the table's data space rather than the index's. It now uses the scripter's own builder, with an explicit `ON` clause.
- **Non-ASCII file paths and names** (`quoting.go`) — literals without the `N` prefix passed through the database code page, so a Cyrillic or CJK `FILENAME` created a file somewhere else, or failed.
- **A role name containing a comma** was split into two roles that do not exist in `Login.UserMappings`.
- **`Index.StorageInfo` row count** — summed over the allocation-unit join, a table with LOB and row-overflow data reported three times its rows.
- **A partitioned index with mixed compression** scripted as uniformly compressed from its first partition.
- **`Index.UpdateStatistics` took no sample** and used the server default, while `Statistic.Update(0)` was a `FULLSCAN`; both now read `0` as `FULLSCAN`.
- **Detach and the other exclusive-access writes failed on a database nobody else was using** (Msg 3703) — the pool's own idle session from a read a moment earlier held it. Each now releases the pool's idle sessions first.
- **`BackupHistory` listed a striped backup once per stripe.**
- **A `decimal(38,0)` sequence or identity column failed the whole listing** with an arithmetic overflow (see Changed).
- **`CreateTable`** created `datetime2(7)` when asked for `datetime2(0)`, and silently dropped a decimal scale given without a precision or a precision on a type that takes none; the first is now expressible and the others are refused.
- **`ScriptSequence` over a sized type** lost its precision and scale, and **a partition function over `datetime2(0)` or `nvarchar(20)`** scripted as the bare type.

## v0.0.14

### Added

- **Service Broker** (`service_broker.go`, `service_broker_queue.go`, `service_broker_routing.go`) — SSMS's *db* → Service Broker, all seven families: `Database.MessageTypes`/`MessageTypeByName`, `Contracts`/`ContractByName`, `BrokerQueues`/`BrokerQueueByName(schema, name)`, `BrokerServices`/`BrokerServiceByName`, `Routes`/`RouteByName`, `RemoteServiceBindings`/`RemoteServiceBindingByName` and `BrokerPriorities`/`BrokerPriorityByName`, each with its `Drop` on the object and on `Database`, its `FullName` and its `...Seq`. Read, script and drop; no create. Queues are the one schema-scoped family — they are `sys.objects` rows of type `'SQ'` — and every other family's name is a single identifier. `MessageTypeValidation` is decoded rather than read, because `validation_desc` reports `XML` for both `WELL_FORMED_XML` and `VALID_XML WITH SCHEMA COLLECTION` and only `xml_collection_id` tells them apart; `ContractMessage.SentBy` decodes two bits into `ContractSentByInitiator`/`Target`/`Any`. System membership is read three different ways and deliberately left disagreeing — id `< 65536` for message types, contracts and services, `is_ms_shipped` for queues, nothing for routes — because that is how SQL Server records it (in `msdb`, Database Mail's queues are system objects and the same feature's services are not). Nothing is gated on `ENABLE_BROKER` or on the version: the nine catalog views were compared column for column on 13.0.6500.1 and 17.0.1135.8 and are identical, which `TestServiceBrokerReadsNeedNoVersionGate` pins.
  - **Two real writes.** `BrokerQueue.Alter(QueueSettings)`/`Database.AlterBrokerQueue` and `Route.Alter(RouteSettings)`/`Database.AlterRoute`, with a nil field meaning "leave this alone". `QueueActivation` is restated whole, because enabling activation on a queue that has none is refused unless procedure, reader count and principal are all given; `QueueExecuteAsSelf`/`QueueExecuteAsOwner` name the two non-user principals, and `SELF` never round-trips. `RouteSettings` cannot clear anything — `= NULL` does not parse on any clause — so an empty `BROKER_INSTANCE`/`MIRROR_ADDRESS` or a `LIFETIME` below 1 is refused before sending. `Route.LifetimeSeconds` is what is left of the expiry.
  - **Queue state, as separate calls.** `Database.QueueMessageCounts()`/`BrokerQueue.MessageCount()` and `Database.QueueMonitors()` both need `VIEW DATABASE STATE`, so a caller without it still gets a complete queue listing. Counts come from the queue's internal table joined to `sys.dm_db_partition_stats`, never `SELECT COUNT(*)` on the queue, which needs `RECEIVE` and takes locks on a live one.
  - **Seven scripting verbs** (`scripter_service_broker.go`) — `ScriptMessageType`, `ScriptContract`, `ScriptBrokerQueue`, `ScriptBrokerService`, `ScriptRoute`, `ScriptRemoteServiceBinding`, `ScriptBrokerPriority`. None of the seven `DROP`s accepts `IF EXISTS` (Msg 156), so each is guarded with a catalog lookup; a route scripts with the lifetime it has *left*; and `CREATE REMOTE SERVICE BINDING` is refused on a Managed Instance at compile time (Msg 41906), aborting its whole batch, so it is emitted in a batch of its own.
  - **Capabilities.** `ALTER ANY MESSAGE TYPE`, `ALTER ANY CONTRACT`, `ALTER ANY SERVICE`, `ALTER ANY ROUTE` and `ALTER ANY REMOTE SERVICE BINDING` joined `ProbedDatabasePermissions`, and `CONTROL` joined `ProbedObjectPermissions`: `ALTER SCHEMA ... TRANSFER` of a queue needs `CONTROL` on it and is refused to `ALTER` (probed live on 17), and the object block is the one scope that can tell the two apart.
- **Batched SQL Server Agent writes** (`agent_alter.go`) — `Job.Alter(JobChanges)`, `Alert.Alter(AlertChanges)`, `Operator.Alter(OperatorChanges)` and `Schedule.Alter(ScheduleChanges)`, each one `sp_update_*` call naming only the parameters the caller set, in place of one round trip per `Set*`. The fields are pointers because `0`, `""` and `false` are all values msdb accepts — nil is the only way to say "leave this alone" — and `gosmo.Ptr(v)` takes the address of a literal inside a struct literal. An empty `Changes` emits nothing, rather than the parameterless `sp_update_*` msdb rejects. `ScheduleChanges` takes the frequency and the new `ScheduleActiveRange` as whole units, since `freq_interval`'s meaning depends on `freq_type`, and is the one batched form addressable from a `Ref` handle: it falls back to `@name` when the receiver carries no id. The per-property setters stay, and are not deprecated.
- **`AcquireConn(ctx, db, database)`** (`retry.go`) — a pinned `*sql.Conn`, switched to `database`, retried on a fresh connection when the pool hands back a dead one. `database/sql`'s own bad-connection retry covers `*sql.DB` calls only, so a caller running a whole script on one pinned connection had no protection against one dropped while idle (NAT timeout, killed session, failover). Only the idempotent `USE`/`SELECT 1` prologue is retried, never what the caller runs next.
- **Four more lookup-free handles** — `Server.ServerRoleRef`, `Server.ConfigurationRef`, `Database.UserRef`, `Table.StatisticRef`, alongside the renamed ones below, for twenty-two `Ref` families in all.
- **A parent back-pointer on every type that holds one** — `Server() *Server` or `Database() *Database`, now also on — among others — `Login`, `Job`, `Alert`, `Operator`, `Schedule`, `Credential`, `Endpoint`, the audits, `Schema`, `User`, `DatabaseRole`, `Certificate`, the Always Encrypted keys, `Sequence`, `Synonym`, the partition types, `SecurityPolicy`, both scripters, and the Service Broker families. It was 26 types out of 54, close enough to a coin flip that no caller could guess; `parent_accessor_wiring_test.go` now fails on a type with a `db`/`server` field and no accessor.
- **`Sequence.DataTypeSchema`** (`sequence_synonym.go`) — the schema of the sequence's type: `sys` for a built-in, the owning schema for an alias type.
- **`ShowplanColumn`** (`executionplan.go`) — the showplan result-set column name, exported so a caller running its own `SET SHOWPLAN_XML`/`STATISTICS XML` batch can tell a plan document from data the way `capturePlan` does.
- **Sixteen more `*Seq` iterators** (`iter.go`) — the eight Service Broker ones (including `QueueMonitorSeq`), `AsymmetricKeySeq`, `DatabaseAuditSpecificationSeq`, `CryptographicProviderSeq`, `DatabaseRecoveryStatusSeq`, and the child collections `Assembly.FileSeq`/`ModuleSeq`, `UserDefinedTableType.ColumnSeq` and `BackupDevice.HeaderSeq`, bringing the set to 128.

### Changed

- **`Database`'s catalog state is exported fields, not accessors** (`database.go`) — `Name`, `ID`, `State`, `RecoveryModel`, `CompatibilityLevel`, `Collation`, `IsReadOnly`, `CreateDate` and `SourceDatabaseID`, like every other type's. `Database` was the last holdout, and the shape was unguessable from the type. Only derivations (`IsSystem`, `IsSnapshot`) and the back-pointer (`Server`) stay methods. **Migrating:** drop the parentheses — `db.Name()` becomes `db.Name`.
- **Every lookup-free handle takes the `Ref` suffix** — `Server.Database(name)` is now `DatabaseRef`, and likewise `LoginRef`, `JobRef`, `AlertRef`, `OperatorRef`, `ScheduleRef`, `CredentialRef`, `BackupDeviceRef`, `ServerTriggerRef`, `ServerAuditRef`, `ServerAuditSpecificationRef`, `AvailabilityGroupRef`, `DatabaseSnapshotRef`, `Database.TableRef`, `PlanGuideRef`, `DatabaseTriggerRef`, `DatabaseScopedCredentialRef` and `DatabaseAuditSpecificationRef`. The handle carries only the name and issues no query, and the un-suffixed name let `srv.Database("x").State()` compile into a silent zero value — `IsSystem()` answering false for `master`. `...ByName` is the form that reads the catalog. A handle is needed only when there is nothing to read — no connection, or an object a script is about to create — since `WithScript` intercepts writes only. **Migrating:** rename the call; a caller that read fields off the handle wanted `...ByName`.
- **`Table.DB()` is `Table.Database()`**, the name every other back-pointer uses; `Server.DB()` keeps returning the `*sql.DB` pool. **Migrating:** rename the call.
- **`Xml` is `XML` in every identifier** — `XMLSchemaCollection`, `Database.XMLSchemaCollections`/`XMLSchemaCollectionByName`/`XMLSchemaCollectionSeq`/`DropXMLSchemaCollection`/`TransferXMLSchemaCollection`, `Scripter.ScriptXMLSchemaCollection` and `DatabaseSecurableXMLSchemaCollection`, per Go's initialism rule. **Migrating:** rename the identifiers.
- **The large files are split along their own section banners** — `server.go` (into `connection.go`, `login.go`, `server_role.go`, `linked_server.go`), `security.go` (`always_encrypted.go`, `security_policy.go`), `capabilities.go` (`capabilities_database.go`, `_server.go`, `_query.go`, `_scan.go`), `availability_group.go` (`availability_replica.go`, `_database.go`, `_listener.go`, `availability_group_create.go`) and `agent_job.go` (`agent_job_step.go`, `agent_job_history.go`, `agent_status.go`). No behaviour change; the two job reads and the three permission reads now share one select list each.
- **Every write path has an offline test of the exact statement it emits** — the zero-coverage count went from 86 to 0, bar `Login.MapToDatabase`/`UnmapFromDatabase`, which read before they write and stay live-only (see `OPEN-THREADS.md`). `method_pair_wiring_test.go` pins all 676 `Foo`→`FooContext` delegates, which nothing else executes, against a delegate wired to a same-signature sibling.
- `OPEN-THREADS.md` is new: open work and settled decisions — the version-support policy and its gates, the azidentity ROPC deprecation to watch, the never-executed backup `TO URL`.

### Fixed

- **`Alert.SetTrigger`, `Schedule.SetFrequency` and `Schedule.SetActiveRange` no longer mutate the receiver under `WithScript`** (`agent_alert.go`, `agent_schedule.go`) — they assigned the new values directly, so a scripted change left the handle describing state the server never had. They now go through `setIfApplied`, as every other mirrored write does.
- **A scripted sequence over an alias type names the right type** (`scripter_objects.go`) — `ScriptSequence` emitted the type's bare name, which a re-run resolves against the executing principal's default schema: a different type, or none. Anything not in `sys` is now schema-qualified, from `Sequence.DataTypeSchema`.

## v0.0.13

### Added

- **Database snapshots** (`database_snapshot.go`) — `Server.DatabaseSnapshots`/`DatabaseSnapshotByName`/`DatabaseSnapshot` (the lightweight handle)/`DatabaseSnapshotSeq`/`SnapshotsOf(database)`, `CreateDatabaseSnapshot(CreateDatabaseSnapshotRequest)`, `SnapshotFileDefaults(source, snapshotName)`, `snapshot.Restore()`/`Server.RestoreFromSnapshot(database, snapshot)` and `snapshot.Drop()`, with `Database.IsSnapshot()` and `Database.SourceDatabaseID()` beside them. SSMS files snapshots in a server-level folder, a sibling of System Databases rather than a child of the source database, which is why the family hangs off `Server`. A snapshot is an ordinary row in `sys.databases` with `source_database_id` set, so `Server.Databases` keeps returning it — a listing that silently disagreed with the catalog would be the worse bug — and `IsSnapshot` is what a caller building a *tree* filters on so it appears exactly once. `CREATE DATABASE ... AS SNAPSHOT OF` needs one sparse file per data file of the source, with the source's own logical names, so `SnapshotFileDefaults` builds that list; a request naming no files fills it in from there. `RESTORE DATABASE ... FROM DATABASE_SNAPSHOT` requires every *other* snapshot of the same source to be dropped first, which is the failure a caller hits and the reason `SnapshotsOf` exists.
- **Types, rules, defaults and XML schema collections** (`user_defined_type.go`, `rule_default.go`) — SSMS's Programmability ▸ Types folder, all four families plus the built-in list beside it: `Database.UserDefinedDataTypes` (alias types), `UserDefinedTableTypes` (with `t.Columns()`), `ClrTypes`, `SystemDataTypes` and `XmlSchemaCollections` (with `c.Definition()`), each with its `...ByName(schema, name)` and `...Seq`, plus `DropType`, `DropXmlSchemaCollection`, `TransferType`, `TransferXmlSchemaCollection` and `RenameUserDefinedDataType`. All four live in `sys.types`, separated only by flag columns, and getting the predicates wrong files one family's members under another's folder: a table type satisfies `is_user_defined` too, so every alias-type predicate excludes `is_table_type` explicitly rather than relying on `is_user_defined` alone. `Database.Rules` and `Database.Defaults` (`rule_default.go`) read the two deprecated families for databases old enough to still hold them, with no create, deliberately — `CREATE RULE` and `CREATE DEFAULT` have been superseded by check and default constraints since 2008. The trap is on the defaults side: `sys.objects` type `'D'` covers both the standalone `CREATE DEFAULT` object and every `DF_…` default constraint on every table, so the listing is predicated on `parent_object_id = 0` or it is mostly table constraints.
- **CLR assemblies** (`assembly.go`) — `Database.Assemblies`/`AssemblyByName`/`AssemblySeq`/`DropAssembly`, with `a.Files()`, `a.FileContent(fileID)` and `a.Modules()`. An assembly is database-scoped and not schema-scoped, so every name here is a single identifier. The payload is megabytes of binary and is deliberately not fetched with the listing. `clr_name` is guarded with `HAS_PERMS_BY_NAME`: reading it raises Msg 300 on any assembly the caller can see but not read the definition of, and one such row fails the whole statement — db_ddladmin is exactly such a principal, since `ALTER ANY ASSEMBLY` carries no `VIEW DEFINITION`, and without the guard it could not list the assemblies it is allowed to drop. The shipped assemblies are exempt, because their `clr_name` reads for anyone while the permission check answers 0 on them.
- **Plan guides** (`plan_guide.go`) — `Database.PlanGuides`/`PlanGuideByName`/`PlanGuide` (the handle)/`PlanGuideSeq`/`DropPlanGuide`, with `g.Enable()` and `g.Disable()`. Read, enable, disable and drop; no create, which would need an `sp_create_plan_guide` call whose argument set is the statement text itself. Enable/Disable is what makes the folder worth having — a disabled plan guide is invisible from the query side, since the statements it covers simply compile without it. `PlanGuideScope` names the three `scope_type_desc` values.
- **External resources** (`external_resource.go`) — the PolyBase and elastic-query objects SSMS groups under External Resources: `Database.ExternalDataSources`, `ExternalFileFormats` and `ExternalLibraries`, each with `...ByName(name)`, `...Seq` and `Database.Drop...`. Version exposure differs per family and the three cases are not the same shape: the first two views exist on every supported major and have two later columns each, gated per column with `colSince`; `sys.external_libraries` is 2017 and its absence on 13 is not something a per-column gate can paper over, so the read is refused with `ErrUnsupportedVersion` before a statement is sent, as the Query Store wait reads are.
- **Table kinds** (`table_kind.go`) — `TableKind` (`TableKindUser`, `TableKindSystem`, `TableKindFileTable`, `TableKindExternal`, `TableKindGraph`), `Database.TablesOfKind(kind)`, `TablesOfKindFiltered(kind, filter)` and `TableKindsPresent()` → `TableKindPresence`, with `Table.IsSystem`, `IsFileTable`, `IsExternal`, `IsNode` and `IsEdge` carrying the flags they are derived from. The families SSMS files into their own sub-folders under Tables are all ordinary `sys.tables` rows distinguished by a flag, so `Tables`/`TablesFiltered` keep returning every one of them and `TablesOfKind` is what a caller building a tree asks instead, each table appearing exactly once. `TableKindUser` is the residue — a table that is none of the other four — and `TableKindsPresent` answers in one query which sub-folders a database needs at all, so a tree does not open five listings to find four of them empty.
- **`Database.DiskUsage()`** (`database.go`) — the numbers behind SSMS's Disk Usage report, in MB: `DataFilesMB`/`LogFilesMB` against the parts they are made of (`DataMB`, `IndexMB`, `UnusedMB`, `UnallocatedMB`, and `LogUsedMB`/`LogUnusedMB`). `UnusedMB` is space already allocated to an object in extents whose pages it has not filled, `UnallocatedMB` file space handed to nothing yet, so a shrink reclaims the latter and an index rebuild the former. The four data parts sum to slightly *less* than `DataFilesMB`, the difference being the database's own internal pages (IAM, boot page, allocation bitmaps) which belong to no allocation unit — read the parts against each other, which is how the SSMS report presents them too.
- **Azure per-database resource views** (`azure_resources.go`) — the database-scoped counterparts of `v0.0.12`'s instance ones. `Database.ResourceStats(max)`/`LatestResourceStats` reads `sys.dm_db_resource_stats`, one pre-aggregated row per 15-second window over roughly an hour; `Database.ResourceGovernance` and `Server.UserDBResourceGovernance`/`...Seq` read `sys.dm_user_db_resource_governance`, the ceilings those percentages are percentages *of*. The stats view is scoped to the connection's database, which is why it hangs off `Database`; the governance view is not, and returns every database on the instance from wherever the connection is, which is why it exists at both scopes. Both refuse with `ErrUnsupportedVersion` on a non-Azure engine edition. `DatabaseResourceStat.AvgInstanceCPUPercent`/`AvgInstanceMemoryPercent` are the two instance-wide figures in an otherwise per-database row, and are what says whether a quiet database is sharing a busy instance.
- **Per-securable database capabilities** (`capabilities.go`) — `DatabaseCapabilities.SecurablePermissions`, with `SecurablePermission(kind, schema, name, perm)`, `HasOnSecurable` and `PermitsOnSecurable`, `DatabaseSecurableKind` (`ASSEMBLY`, `TYPE`, `XML SCHEMA COLLECTION`), `DatabaseSecurableKey(kind, schema, name)` and `ProbedSecurablePermissions`. `ServerSecurableKind`'s database-scope twin, but a `HAS_PERMS_BY_NAME` probe rather than a catalog read, because the answer wanted is the *effective* permission — folding in ownership of the securable, ownership of or `CONTROL` on its schema, and `CONTROL` on the database — which no catalog row holds. `CONTROL` is the one name worth asking, probed live on majors 13, 14 and 17: `ALTER SCHEMA ... TRANSFER` goes through exactly when it reads 1, and a drop goes through then *and* under wider rights that read 0, so for a drop it is an additional reason to permit and never the whole test. `ALTER` is deliberately not probed — granting it alone reads 1 and permits neither statement, and denying it reads 0 while the drop still goes through. There is no DENY-direction block for these three families because SQL Server needs none: `DENY CONTROL` withholds `VIEW DEFINITION` with it and the securable disappears from the catalog view it is listed from, so there is nothing for a gate to withhold. `ALTER ANY ASSEMBLY`, `ALTER ANY EXTERNAL DATA SOURCE`, `ALTER ANY EXTERNAL FILE FORMAT` and `ALTER ANY EXTERNAL LIBRARY` joined the database-scope probe list.
- **Eleven more scripting verbs** (`scripter_programmability.go`, `scripter_external.go`) — `Scripter.ScriptUserDefinedDataType`, `ScriptUserDefinedTableType`, `ScriptClrType`, `ScriptXmlSchemaCollection`, `ScriptRule`, `ScriptDefault`, `ScriptAssembly`, `ScriptPlanGuide`, `ScriptExternalDataSource`, `ScriptExternalFileFormat` and `ScriptExternalLibrary`, each with its `...Context` pair. None of these objects has an ALTER form that restates it, so every family scripts as CREATE, DROP, or DROP-and-CREATE and `ScriptAlter` falls back to the CREATE the way `ScriptOptions.Verb` documents. Two carry something a script cannot reproduce — an assembly's binary payload and a plan guide's `sp_create_plan_guide` arguments — and both are emitted with the shape the server would accept and a placeholder in place of what cannot be read back, never with the clause omitted, which would silently create a different object. Catalog columns with no place in the creating statement (a file format's row terminator, a library's scope) are emitted as comments rather than as invented clauses that would not parse.
- **`ConnectionOptions.ExtraParams`** (`server.go`) — go-mssqldb connection-string parameters that have no `ConnectionOptions` field of their own: `packet size`, `ApplicationIntent`, `MultiSubnetFailover`, `dial timeout`, `keepalive`. Keys are matched case-insensitively, as the driver matches them. A parameter a field already controls is *refused*, never merged — server, port, database, credentials, app name, connect timeout, the TLS settings and every authentication parameter, along with the ADO.NET synonyms the driver maps onto them (`initial catalog`, `uid`, `trust server certificate`) — because otherwise which of the two won would depend on the driver's parsing order rather than on anything the caller wrote. `Connect` and `ConnectionString` fail with an `*ExtraParamError` naming the key; `TestReservedDSNKeysCoverEveryKeyGosmoWrites` pins the reserved list against every key gosmo itself writes.
- **`ConnectionOptions.ConnectionString(maskSecrets)`** (`server.go`) — the DSN `Connect` would dial, from the same builder after the same defaults, without dialling: for a "copy connection string" action, a log line, or a bug report. Masked, every password, client secret, certificate password, access token and user assertion is replaced by a fixed placeholder — fixed rather than a run of asterisks as long as the secret, which would leak its length — so the result is safe to display and no longer connects. Tokens an `AccessTokenProvider` mints never appear either way.
- **`AuthMethod.String()`** (`auth.go`) — the constant's Go name, so an error or a log line naming a method is readable.
- **Fourteen more `*Seq` iterators** (`iter.go`) — the snapshot, type, XML schema collection, assembly, rule, default, plan guide, external-resource and per-database governance families, bringing the set to 112.

### Changed

- **Entra credentials are built here, once per identity** (`entra.go`, new) — every Entra `AuthMethod` now gets its credential from gosmo rather than from go-mssqldb's `azuread` connector. The driver constructs a fresh `azidentity` credential inside its token callback, which it calls once per *physical connection*: a browser sign-in per pooled connection for `AuthEntraInteractive`, a new device code per connection for `AuthEntraDeviceCode`, an `az` subprocess per connection for `AuthEntraAzCLI`. Its credential construction is unexported, so the only fix short of forking it is to do that part here. The DSN is still built by `buildDSN` and still validated by the azuread parser, and the Entra parameters are read back under the driver's own key names, so the keys a caller passes through `ExtraParams` keep meaning what they meant. `entraConfig.credentialSpec` mirrors go-mssqldb v1.11.0's workflow table one workflow at a time, with four deliberate differences: `TenantID` reaches every credential that takes one (the driver drops it for all but the client-credential workflows); with no `TenantID` the human flows sign in to the tenant the *server* names, as SSMS does, rather than azidentity's `organizations`, where a personal Microsoft account that is a member of the server's tenant is refused outright; `AuthEntraInteractive`'s login hint is passed rather than parsed and discarded; and the device code can be redirected. A driver bump that adds or renames a workflow fails `TestEveryDriverWorkflowIsMappedOrRefused`. **Migrating:** nothing in the API changed shape, but an Entra connection that used to sign in per pooled connection now signs in once — set `ConnectionOptions.EntraCache` to share that sign-in across `Server`s, and `DeviceCodePrompt` to put the code somewhere a user can see it.
  - `NewEntraCache()`/`EntraCache.Warm(ctx, opts)`/`Clear()` are the cache itself, keyed by identity — method, tenant, client and application IDs, user or login hint, certificate path, authority, and a digest of the secrets, never the server. Tokens are reused until five minutes before they expire; nothing is written to disk. `Warm` signs in *before* dialling so a human sign-in runs under a context of the caller's choosing rather than the connect timeout inside the TDS login handshake: the scope, authority and tenant are the server's to announce part-way through a login, so it opens one and abandons it as soon as they are named, before any token is sent.
  - `ConnectionOptions.DeviceCodePrompt` takes a `DeviceCodeMessage` in place of azidentity's default of printing to standard output, which a terminal UI, a GUI or a service cannot show.
  - `ConnectionOptions.ApplicationClientID` defaults to the public client azidentity itself falls back to (`04b07795-…`) for `AuthEntraPassword` and `AuthEntraInteractive`, which go-mssqldb requires one for, so all three human flows sign in through the same app.
  - Doc corrections that are not behaviour changes but were wrong: `AuthEntraIntegrated` is not Windows SSO — go-mssqldb has no such credential and runs the same `DefaultAzureCredential` chain as `AuthEntraDefault`; `AuthEntraPassword` cannot satisfy MFA and its underlying credential is deprecated upstream; `AuthEntraAzurePipelines` and `AuthEntraOnBehalfOf` now name every field and environment variable they actually read.
- **A `Database` read costs one round trip, not two** (`database.go`) — `Database.query` pins a pooled connection and issued its own `USE` before the query. `useBatch` sends both as one batch, worth 41 ms per read against an Azure SQL Managed Instance and 1.3 ms on a LAN. The guard is what makes one batch safe: a `USE` that fails — a missing, offline or inaccessible database, errors 911, 942 and 916 — raises its error and the batch goes on, so without `IF @@ERROR <> 0 RETURN` the query would run in whatever database the pooled session was last in and return *that* database's rows as this one's. `@@ERROR` rather than a `DB_NAME()` comparison, which would depend on the collation it is compared in and on how the caller cased the name. The prefix shares the query's first line so reported line numbers are unchanged, and a failing read replays the two statements separately to reproduce the error it always gave — only a failure pays for that.
- **A SQL Server Browser reply is cached for two minutes** (`dialer.go`) — go-mssqldb probes Browser for every new physical connection to `host\instance`, not once per pool: a pool growing by eight connections sent eight datagrams and waited for eight replies, a third of the time that growth took on a LAN, and each probe was a fresh chance for Browser to stay silent and fail *that* connection with "no instance matching" however many had just succeeded. The cache is process-wide, because every pool to a host asks the same question, and keyed by the host and the request datagram itself, so an all-instances request and a DAC request are never confused. What makes it safe is `evictingConnector`: any failed connection attempt discards the host's cached replies, so an instance restarted on a new dynamic port is re-probed rather than dialled at the old one. The eviction is deliberately indiscriminate — a wrong password evicts too — because it costs one re-probe, where telling a stale port apart from every other failure would mean second-guessing the driver's errors.
- **A forced drop or rename works on a Managed Instance** (`server.go`) — `DropDatabase(force)` and `RenameDatabase(force)` lead with `ALTER DATABASE ... SET SINGLE_USER WITH ROLLBACK IMMEDIATE`, which a Managed Instance rejects outright with Msg 5008 (verified live), so the forced path failed before reaching the statement it was clearing the way for. `refusesSingleUser` routes those instances through `killDatabaseSessions` instead: every other user session in the database is killed in one batch, counting a session both when the database is its current one and when it holds a database lock there — the second catches a request running in the database from a session whose context is elsewhere, which `DB_ID` alone misses. Each `KILL` is in its own `TRY`, because a session can end between the `SELECT` and its `KILL` and "not an active process ID" is not a failure, and the batch then waits, bounded, for the rollbacks to finish: a `KILL` returns before the session's rollback does, and until it does the database is still in use and the drop fails with Msg 3702.
- **`RestoreOptions.StopAt` keeps its milliseconds, and says which clock it is on** (`backup.go`) — the statement formatted to whole seconds, silently discarding sub-second precision from a point-in-time restore. It now renders to the millisecond, which is as fine as `datetime` records. The documented contract is the other half: `STOPAT` is read in the *server's* local wall-clock time, so the value's date and time-of-day fields are sent as written and its `Location` is ignored — a time taken in UTC or the client's zone restores to the wrong point unless the zones agree, and must be converted with `In` first.
- **An audit's disable window closes even when its context is cancelled** (`audit.go`, `audit_specification.go`, `database_audit_specification.go`) — SQL Server refuses every ALTER and the DROP while an audit or specification is enabled, so each write disables, applies and re-enables. The re-enable ran on the caller's context, and a cancelled context is the likeliest way for one of these writes to fail part-way — a user cancelling a slow apply, or a deadline running out inside the window — so re-enabling failed without reaching the server and auditing stayed switched *off* exactly when the window promised it would not. `restoreWindow` runs the closing re-enable under the context's values but not its cancellation, bounded at ten seconds, the same shape `restoreMultiUser` already used. The values are kept, so under `WithScript` the re-enable is still captured rather than run, and a rename inside the window still restores under its new name.
- **An interrupted `EXECUTE AS` read no longer poisons a pooled connection** (`effective_permission.go`) — the REVERT in these batches was documented as belt-and-braces and is not. An ad hoc `EXECUTE AS` outlives its batch, and a pooled session still impersonating cannot be reset: the server kills it, and the *next* caller handed that connection fails with Msg 596, "the session is in the kill state". A complete scan is safe, because go-mssqldb reads to the end of the response before reporting the last result set finished, so the REVERT has run by then. A scan that stops early is not — a cancelled context or a scan error reaches the server as an attention, the batch is aborted before its REVERT, and the session stays impersonated. `readImpersonated` therefore discards the pinned connection rather than returning it to the pool whenever the scan stopped short. Verified live on 2016, 2017 and 2025 with a `WAITFOR` widening the gap; without one it is well under a millisecond, and 280 cancelled reads through this package did not hit it. `EffectiveServerPermissionsContext` pins its own connection now, for the same reason.
- **One binary-literal renderer** (`helpers.go`) — `binaryLiteral` replaces three near-copies (`hexLiteral`, `scriptLiteral`'s inline `0x%X`, `formatHistogramKey`'s, and the certificate `FROM BINARY` one), all uppercase-hex with the `0x` prefix. **Behaviour change:** `WithScript` now renders a nil `[]byte` parameter as `NULL` and an empty non-nil one as `0x`, matching what go-mssqldb sends for each; it previously rendered both as `0x00`, which is a one-byte value and neither of them.
- **Four new version gates, checked against real instances rather than the documentation** (`version_gate_inventory_test.go`) — `sys.tables.is_node`/`is_edge` at 2017 (absent on 13.0.6500.1, present on 14.0.2130.4), `sys.external_data_sources.connection_options`/`pushdown` at 2019, and `sys.external_file_formats.first_row`/`parser_version` at 2019. Microsoft documents `first_row` as 2017 and a 14.0.2130.4 instance does not have it; gating it as documented would have killed the whole read on every 2017 instance, which is the defect class the inventory exists for.
- `Server.Databases` reads `source_database_id`, which is what `Database.IsSnapshot` is derived from.
- **The documentation is split** — `README.md` is now a short summary of the project: what it is, the supported versions, a quick start, what it covers and how to run the examples. Everything it used to carry as reference — the six Mermaid class diagrams, the feature map, the error and authentication reference, the connection internals and the security notes — moved verbatim to the new `ARCHITECTURE.md`, which `gosmo.mermaid` is now generated from and kept byte-identical to. `PLAN.md` is gone; the rules the class map has to be edited under, the only part of it that was not already said elsewhere, are `ARCHITECTURE.md` § Maintaining this document.
- Dependencies: `azcore` and `azidentity` are direct requirements now rather than indirect, since `entra.go` builds credentials with them.

### Fixed

- **`Server.CreateDatabase` with a log file and no data file** (`server.go`) — SQL Server takes a `LOG ON` clause only after an `ON` clause naming at least one data file, so a request customising only the log failed outright. Omitting the data file is how a caller says "the server's default", so `defaultPrimaryFile` spells that default out — logical name and `.mdf` in the instance's default data directory, every size and growth left to `model`. The path is joined with the separator the server's own directory already uses, not the client's.
- **`ParseServerAddress` handles IPv6** (`server.go`) — a literal is accepted bare (`fe80::1`), bracketed (`[fe80::1]`), or with a port as `[fe80::1]:1433` or `fe80::1,1433`. A colon is read as a port separator only when what precedes it is a host that can carry one — a name, an IPv4 address, or a bracketed literal — so the last group of a bare literal is no longer mistaken for a port (`2001:db8::5` is a host, not `2001:db8:` on port 5). In the DSN, `dsnHost` brackets the literal, because `url.Parse` otherwise takes its last group for a port or rejects it outright, and gives a literal with no port the explicit 1433 the driver would have dialled anyway, since the driver only unbrackets when a port follows. A literal with a named instance and no port has no URL form the driver reads back correctly — it would carry the brackets into the Browser probe's address — so that combination is an error naming the fix rather than a dial that fails somewhere less obvious.
- **`entraClientAtTenant` no longer appends a tenant twice** (`server.go`) — the driver splits `user id` at its first `@`, so a `User` already carrying a tenant with `TenantID` appended again signed in to the tenant `T@T`. A `User` that names a different tenant from `TenantID` is now refused rather than silently preferring either.

## v0.0.12

### Added

- **Database-scope DDL triggers** (`database_trigger.go`) — `Database.DatabaseTriggers`/`DatabaseTriggerByName`/`DatabaseTrigger` (the lightweight handle)/`DatabaseTriggerSeq`, with `Enable`, `Disable` and `Drop`. The third trigger family, and the one that had no reader at all: `Database.Triggers` reads DML triggers on a table (`parent_class = 1`) and `Server.ServerTriggers` the server-scope ones (`parent_class = 100`), leaving `parent_class = 0` — SSMS's *db* → Programmability → Database Triggers — unread. The scope keyword is not the server family's and is not interchangeable with it: `ENABLE`/`DISABLE`/`DROP TRIGGER ... ON DATABASE`, never `ON ALL SERVER`. `Events` lists a declared event group's individual events, as the catalog records them, and `Definition` is empty for an encrypted or CLR trigger.
- **`Database.ObjectTriggers(schema, name)`** (`view.go`) — `Table.Triggers` addressed by name rather than through a `*Table`, and therefore the first reader a view's INSTEAD OF triggers have: `View` is a plain row struct with no back-pointer to its database, so nothing could ask for them. The parent is resolved by `OBJECT_ID`, which does not care which of the two it is.
- **Database audit specifications** (`database_audit_specification.go`) — the database half of `v0.0.11`'s audit work, complete: `Database.DatabaseAuditSpecifications`/`DatabaseAuditSpecificationByName`/`DatabaseAuditSpecification` (the handle)/`CreateDatabaseAuditSpecification(DatabaseAuditSpecificationSpec)`, and `SetState`, `AddActions`, `DropActions`, `SetAudit`, `Drop` and `WithDisabled` on the specification. It carries the same rule the server half does — SQL Server refuses every ALTER and the DROP while the specification is enabled, so each write disables, applies and re-enables, only if it was the one that disabled, and restores the state on the failure path too. Unlike the server half, a database specification audits individual securables as well as action groups (`ADD (SELECT ON OBJECT::[dbo].[T] BY [public])`), hence `DatabaseAuditAction` and the paired `AddActions`/`DropActions` in place of the group-only `AddActionGroups`/`DropActionGroups`. The two halves of an action clause quote in opposite directions: the action name and the securable class are keywords and are charset-checked, the securable and the principal are identifiers and are bracket-quoted. `Server.DatabaseAuditActionGroups` and `Server.DatabaseAuditActions` list what the instance defines.
- **Database-scoped credentials** (`database_credential.go`) — `Database.DatabaseScopedCredentials`/`DatabaseScopedCredentialByName`/`DatabaseScopedCredential` (the handle)/`DatabaseScopedCredentialSeq`, `CreateDatabaseScopedCredential(DatabaseScopedCredentialSpec)`, `Alter(identity, secret)` and `Drop()`. A separate securable from `Server.Credentials` with its own DDL, and one with no `FOR CRYPTOGRAPHIC PROVIDER` form, so the spec has no provider field. The secret is write-only here for the same reason as at server scope: `sys.database_scoped_credentials` never exposes it.
- **Azure instance resources** (`azure_resources.go`) — the three instance-scoped views an Azure SQL Managed Instance exposes and an on-premises instance has no analogue for. `Server.ServerResourceStats(max)`/`LatestServerResourceStats` reads `sys.server_resource_stats`, one pre-aggregated row per 15-second window over roughly 14 days — plot it, never run it through a per-second delta. `Server.InstanceResourceGovernance` reads `sys.dm_instance_resource_governance`, the fixed ceilings that history is read against. `Server.OSJobObject` reads `sys.dm_os_job_object`, the host's limits on the engine process, below the governor's limits on itself. All three refuse with `ErrUnsupportedVersion` on a non-Azure engine edition.
- **`EngineEdition` and `IsAzure`** (`types.go`) — the `SERVERPROPERTY('EngineEdition')` values as named constants, with `EngineEdition.IsAzure()` and `ServerInfo.IsAzure()` folding the five Azure-hosted ones. 7 is unassigned and 10 never shipped publicly, so the list is deliberately not contiguous.
- **Backup and restore to Azure Storage** (`backup.go`) — `IsBackupURL(device)` classifies a device as a blob (`http`/`https`) rather than a path, which decides `TO URL`/`FROM URL` against `TO DISK`/`FROM DISK`; `BackupOptions.Devices` and `RestoreOptions.Devices` are plain strings, so their shape is all there is to go on and `backupDeviceClause` asks it per device. `URLTarget(url)` states the same thing outright on the RESTORE-side reads, and `DiskTarget` recognises the usual spelling itself, because all three of `VerifyBackup`, `BackupHeaders` and `BackupFileList` funnel through it. `BackupOptions.Credential`/`RestoreOptions.Credential` name the SQL Server credential the statement authenticates with (`WITH CREDENTIAL = N'...'`), the storage-account-key form — left empty for the shared access signature form, which is what Managed Instance uses, where the credential's *name* is the container URL and naming it here is not merely unnecessary but wrong. None of this is cosmetic: a Managed Instance answers any DISK device with *"SQL Database Managed Instance supports database restore from URI backup device only"*, and its `SERVERPROPERTY('InstanceDefaultBackupPath')` is itself a container URL, so a caller building a default destination out of it arrives holding a URL without ever having decided to.
- **Explicit denials, as their own capability blocks** (`capabilities.go`) — `HAS_PERMS_BY_NAME` answers what a login *effectively* has, so a DENY it does not currently lose to is invisible in it. `Capabilities.ExplicitServerPermissions` and `DatabaseCapabilities.ExplicitDatabasePermissions`/`ExplicitPrincipalPermissions` are catalog reads of the recorded DENY rows beside it, with `DeniedOnServerSecurable(kind, name, permission)` and its `DeniedOnLogin`/`DeniedOnServerRole`/`DeniedOnEndpoint` forms, `DeniedOnDatabase(name)` and `DeniedOnPrincipal(principal, name)`. `ServerSecurableKind` (`ServerSecurableLogin`, `ServerSecurableServerRole`, `ServerSecurableEndpoint`) and `ServerSecurableKey(kind, name)` build the server-scope key, so a login, a server role and an endpoint of the same name stay apart; `ProbedServerSecurablePermissions` names what is read. Only DENY rows are read, so these answer exactly one question — is this recorded as denied — and never "is it granted".
- **Availability-group scope capabilities** (`capabilities.go`) — `Capabilities.AvailabilityGroupPermissions` with `AvailabilityGroupPermission(group, name)`, `HasOnAvailabilityGroup` and `PermitsOnAvailabilityGroup`, over `ProbedAvailabilityGroupPermissions`. Unlike the blocks above this is a `HAS_PERMS_BY_NAME` probe rather than a catalog read, so it answers three ways and has both an offering and a withholding form, as schema scope does.
- **`FileGroup.Type`** (`types.go`, `database_files.go`) — `sys.filegroups.type_desc`, one of the `RowsFileGroup`, `FileStreamFileGroup` and `MemoryOptimizedFileGroup` constants, with `FileGroup.IsFileStream()` for the common test. `ALTER DATABASE ADD FILE` has no file-type keyword, so the group a file is added to is what decides whether it becomes a FILESTREAM file or an ordinary data one — and a FILESTREAM file takes neither SIZE nor FILEGROWTH (error 5509) and names a directory rather than a file. `IsDefault` is per filegroup *type*, not per database, which the field's doc comment now says.
- **Three more scripting verbs** (`scripter.go`, `scripter_security.go`) — `Scripter.ScriptDatabaseAuditSpecification`, `ScriptDatabaseScopedCredential` and `ScriptDatabaseTrigger`, each with its `...Context` pair. As at server scope, a scripted credential carries a `<insert secret here>` placeholder rather than a value it cannot know.
- **Two more `*Seq` iterators** (`iter.go`) — `Database.DatabaseScopedCredentialSeq` and `Database.DatabaseTriggerSeq`, bringing the set to 98.

### Changed

- **An Azure engine edition is version-gated as newest, not as what it reports** (`version_gate.go`) — `Server.serverMajorVersion` returns 0 for any Azure edition, which routes it through the "version never read ⇒ treat as newest" convention `colSince` documents. Azure returns a frozen `ProductVersion`: a Managed Instance says 12.0.2000.8 — SQL Server 2014, below gosmo's own floor — while running an 18.x engine that has every catalog column gated on 2016 through 2022 and creates databases at compatibility level 170. Believing that 12 put an MI under every gate here, and the failure was silent rather than loud: `colSince` substitutes a zero literal, so the read succeeded and simply returned nothing for columns the instance has. `ServerInfo.VersionMajor` keeps its 12 — a caller displaying a version wants what the server said. Every gate now asks through `serverMajorVersion`, including the availability-group, Query Store report and filesystem reads that were reading `info.VersionMajor` directly.
- **`EndpointSpec.EncryptionAlgorithm` is validated** (`endpoint.go`) — like `Role` and `Encryption` beside it, it is now checked against the sub-clause's whole grammar (`RC4`, `AES`, `AES RC4`, `RC4 AES`; empty still omits the clause) instead of being upper-cased and interpolated. `normalized()`'s doc claimed every keyword-valued part was validated and this was the one that was not. **Migrating:** a value the server would have rejected now fails client-side, with `unrecognized endpoint encryption algorithm`.
- **`Server.AgentInfo` answers on Azure** (`agent_job.go`) — `sys.dm_server_services` returns no rows at all on an Azure edition (there is no Windows service to report, and `xp_servicecontrol` fails outright), so the on-prem read fell to its "Unknown" branch on a Managed Instance whose Agent was demonstrably running. Two SQL-visible facts stand in, keeping the no-WMI contract: a session under `program_name LIKE N'SQLAgent%'` means Agent is up right now, and `msdb.dbo.syssessions`' newest `agent_start_date` is its last startup. A login without `VIEW SERVER STATE` sees no sessions and so reads as stopped, which is why the startup time is reported alongside rather than instead.
- Dependencies: the `golang.org/x` chain (`crypto` v0.57.0, `net` v0.59.0, `sync` v0.23.0, `sys` v0.48.0, `text` v0.42.0); toolchain go1.27.1.

### Fixed

- **A NULL anywhere in `Server.BackupHistory` no longer kills the whole read** (`backup.go`) — every column it reads is nullable in msdb, and on an on-premises instance they happen to be populated by whatever ran the backup, so this never showed. Azure SQL Managed Instance's automated backups leave `physical_device_name`, `user_name` and `server_name` NULL, and `sql: Scan error on column index 7, name "physical_device_name"` was the entire Database Properties General page, the backup-history viewer and Restore's history source. A NULL means "not recorded", so every column is now `ISNULL`'d in the query *and* scanned through a `sql.Null*` destination — the ISNULL is what the server sends, the Null destination is what survives a column the list forgets to wrap. `TestBackupHistoryQueryWrapsEveryNullableColumn` pins the first half.
- **A scripted column encryption key rotation no longer mutates the handle** (`security.go`) — `AddValueContext` and `DropValueContext` mirrored the change onto `Values` and the `MasterKeyName`/`EncryptionAlgorithm` summary unconditionally, so under `WithScript` — where nothing reaches the server — the handle came back describing a rotation that had not happened. They now mirror only when `!Scripting(ctx)`, as `JobStep.UpdateContext` already did. The consequence was a caller's own pre-flight check reading the wrong count: scripting an ADD VALUE and then a DROP VALUE let the drop past a guard that exists to refuse leaving the key with no value at all.
- **The server filesystem reads no longer take the legacy path on Azure** (`filesystem.go`) — `EnumFileSystem` fell back to the pre-2017 `xp_dirtree` shape and `FixedDrives` to the pre-2019 one on a Managed Instance, which reports 12 and has both `sys.dm_os_enumerate_fixed_drives` and the file-listing DMF regardless. The legacy path loses `Size` and `LastModified` for no reason.

### Removed

- **`JobStateCancelling` and `JobStateRunning`** (`agent_job.go`), deprecated
  since `v0.0.11`. They named states Agent's `job_state` encoding does not
  have, no read in this package returned either, and their negative values
  existed only so a switch over the real encoding could not reach them by
  accident. **Migrating:** callers of `JobStateRunning` want
  `JobStateExecuting`; a job being stopped reports
  `JobStatePerformingCompletionActions`, which is what `JobStateCancelling` was
  reaching for. Agent's real encoding, from `xp_sqlagent_enum_jobs`: 1
  Executing, 2 WaitingForWorker, 3 BetweenRetries, 4 Idle, 5 Suspended, 6
  WaitingForStepToFinish, 7 PerformingCompletionActions, 0 a job Agent does not
  run itself.

## v0.0.11

### Added

- **Server audits and server audit specifications** (`audit.go`, `audit_specification.go`) — SSMS's Security > Audits and Security > Server Audit Specifications, complete: `Server.ServerAudits`/`ServerAuditByName`/`ServerAudit` (the lightweight handle), `CreateServerAudit(ServerAuditSpec)`, `audit.Alter`/`Rename`/`SetState`/`Drop`/`Status`, and the same six for a specification plus `AddActionGroups`/`DropActionGroups`/`SetAudit`. `Server.AuditActionGroups` lists the action groups the instance defines. Both families carry the rule the server enforces and nothing else does: SQL Server refuses every ALTER and the DROP while the object is enabled ("This command requires audit to be disabled", verified live, not read from the documentation), so each write disables, applies, and re-enables — **only if it was the one that disabled** — and restores the state on the failure path too. `WithDisabled(ctx, fn)` exposes that dance for a caller doing several writes at once. `ServerAuditStatus` reads sys.dm_server_audit_status for the file actually being written, which the catalog does not hold. `AuditUnlimited` is MAX_ROLLOVER_FILES = UNLIMITED; `MaxFileSize` uses 0 for the same thing, because the two columns do not agree on a sentinel. The destination and on-failure constants are `type_desc` values, never keywords — APPLICATION LOG is written `TO APPLICATION_LOG` and SHUTDOWN SERVER INSTANCE as `ON_FAILURE = SHUTDOWN`, and `auditDestinationKeyword` does the translation so no caller builds a statement from a description.
- **Logical backup devices** (`backup_device.go`) — `Server.BackupDevices`/`BackupDeviceByName`/`BackupDevice`/`BackupDeviceSeq`, `CreateBackupDevice(name, BackupDeviceDisk|BackupDeviceTape, physicalName)`, `device.Drop(deleteFile)` and `device.Headers()`. There is no `Alter`, deliberately: `sp_addumpdevice` and `sp_dropdevice` are the whole write surface and a device's name, type and path are fixed at creation.
- **`BackupTarget`** (`backup.go`) — a RESTORE-side read now names either a path or a logical device, built with `DiskTarget(path)` or `DeviceTarget(name)`. `VerifyBackupFrom`, `BackupHeadersFrom` and `BackupFileListForSetFrom` take one; the three string-taking methods delegate to them with `DiskTarget` and are unchanged for existing callers. The two forms are not interchangeable — a logical device is named bare (`FROM [dev]`) and passing its name as a path yields `FROM DISK = N'dev'`, which SQL Server reads as a file of that name in the default backup directory.
- **Credentials, as a family rather than a dropdown source** (`credential.go`) — `Server.Credentials` (moved here from `server_security.go`), plus `CredentialByName`, the `Credential(name)` handle, `CreateCredential(CredentialSpec)`, `credential.Alter(identity, secret)` and `credential.Drop()`. `Credential` gained `CredentialID`, `TargetType` and `CryptographicProvider`, and `Server.CryptographicProviders` reads sys.cryptographic_providers behind the last of those. The secret is write-only everywhere: sys.credentials never exposes it, so `Alter` takes `*string` — nil leaves the secret alone, non-nil replaces it — and a scripted credential emits a `<insert secret here>` placeholder rather than a value it cannot know.
- **Endpoints of every protocol** (`endpoint.go`) — `Server.Endpoints`/`EndpointByName`/`EndpointSeq` return `*Endpoint` for any row of sys.endpoints, with `SetState(EndpointStarted|EndpointStopped|EndpointDisabled)` and `Drop()`. Type-specific detail is read on demand — `MirroringDetail()` and `ServiceBrokerDetail()` — so listing every endpoint costs one query rather than three. `ErrSystemEndpoint` refuses a write to one of the five built-ins (endpoint_id < 65536: the DAC, TSQL Local Machine, Named Pipes, Default TCP, Default VIA), because SQL Server's own refusal names neither the endpoint nor the reason. There is no lightweight `Server.Endpoint(name)` handle for this family, and the doc comment says why: `IsSystem` is derived from the scanned id, so a name-only handle would carry id 0 and reject every write on itself.
- **Server-scope DDL and logon triggers** (`server_trigger.go`) — `Server.ServerTriggers`/`ServerTriggerByName`/`ServerTrigger`/`ServerTriggerSeq`, with `Enable`, `Disable` and `Drop`. A different family from `Database.Triggers` (DML triggers on a table); database-scope DDL triggers remain unread.
- **Asymmetric keys** (`asymmetric_key.go`) — `Database.AsymmetricKeys`/`AsymmetricKeyByName` and `key.HasPrivateKey()`. Read only, and deliberately: unlike `CREATE CERTIFICATE ... FROM BINARY` there is no way to move an existing key between instances over a connection — every `CREATE ASYMMETRIC KEY` source reads the server's own filesystem.
- **Detach and attach** (`database_attach.go`) — `Server.DetachDatabase(name, DetachOptions)`, `Server.AttachDatabase(AttachSpec)` and `Server.DetachedDatabaseInfo(primaryFilePath)`, the last reading the file list out of a detached primary data file (`DBCC CHECKPRIMARYFILE`), which is the only way to learn a detached database's other files and so the only way an Attach dialog can be built. `DetachOptions`' three fields are named for what they *do*, not for `sp_detach_db`'s parameters, whose senses are inverted — so the zero value skips the statistics update and keeps the full-text index files, which is both what SSMS offers unchecked and what a large database wants.
- **Query Store reports** (`query_store_reports.go`) — SSMS's seven Query Store views as seven methods on `Database`: `QueryStoreTopResourceQueries`, `QueryStoreRegressedQueries`, `QueryStoreHighVariationQueries`, `QueryStoreForcedPlanQueries`, `QueryStoreOverallConsumption`, `QueryStoreTrackedQuery` and `QueryStoreWaitCategories` + `QueryStoreWaitingQueries(category, …)`. Alongside them `QueryStorePlans(queryID, …)` and `QueryStoreQueryText(queryID)` for the plan list and the statement behind a row, and `QueryStoreForcePlan`/`QueryStoreUnforcePlan` for the forcing SSMS puts on the plan chart. `QueryStoreReportOptions` carries the metric, the statistic, the interval, a baseline interval for the two comparison reports, `Top`, `MinExecCount` and `IncludeInternal`. `QSMetric`/`QSStatistic` name what a report ranks by; `QSMetricUnit` reports whether a value is microseconds, 8-KB pages, bytes, milliseconds or a bare count, because Query Store stores raw engine units and a caller formatting one has to know which. `Database.QueryStoreMetrics()` returns the metrics this instance supports and `QueryStoreWaitStatsSupported()` gates the two wait reports (2017+).
- **Column encryption key rotation** (`security.go`) — `cek.AddValue(ColumnEncryptionKeyValue)` and `cek.DropValue(masterKeyName)`, the two halves of a column master key rotation: both values coexist while clients still hold either master key, and the old one is dropped once they all have the new one. As with `CreateColumnEncryptionKey`, the encrypted value is produced client-side by something that can reach the master key; nothing here can generate it. Both re-seat `MasterKeyName`/`EncryptionAlgorithm` on the handle, so a caller rendering a summary from the object it already holds never names a master key the rotation has dropped.
- **Capabilities at schema, object and column scope** (`capabilities.go`) — `DatabaseCapabilities` gained `SchemaPermissions`, `ExplicitSchemaPermissions`, `ObjectPermissions` and `ColumnPermissions`, with `SchemaPermission`/`HasOnSchema`/`AllowsOnSchema`/`PermitsOnSchema`/`DeniedOnSchema`, `ObjectPermission`/`HasOnObject`/`DeniedOnObject`, `ColumnPermission`/`HasOnColumn`/`DeniedOnColumn`/`DeniedOnAnyColumn`, and `Probed()`. `ProbedSchemaPermissions` and `ProbedObjectPermissions` name the lists; `ObjectKey`/`ColumnKey` build the map keys. The schema block is asked with `HAS_PERMS_BY_NAME` and answers three ways like the database-scope block; the object and column blocks are read out of sys.database_permissions instead, one query for the whole database rather than one per object, and therefore report only what is **explicit** — which is why `HasOnObject` is an *additional* reason to permit something and never a reason to withhold it, and why `DeniedOnObject`/`DeniedOnAnyColumn` (which ask for a state that was recorded, not for the absence of one) are the sound withholding reads.
- **`ConnectionOptions.Dialer`** (`server.go`, `dialer.go`) — an `mssql.Dialer` used for every network operation the driver performs, for routing through a proxy or an SSH tunnel or controlling address selection.
- **`Server.DatabaseFiles(name)`** (`database_files.go`) — one database's files read from sys.master_files rather than sys.database_files, so it answers for a database in any state. `Database.Files` runs its read through a `USE`, which an OFFLINE, RECOVERY_PENDING or SUSPECT database refuses — exactly the states someone needs the paths in, such as on the way to a detach. `FileGroup` is always empty here: sys.filegroups is database-scoped and cannot be joined from the server catalog.
- **Six more `ServerScripter` verbs** (`scripter_server.go`) — `ScriptEndpoint`, `ScriptCredential`, `ScriptBackupDevice`, `ScriptServerAudit`, `ScriptServerAuditSpecification` and `ScriptServerTrigger`, each with its `…Context` pair.
- **`CreateLoginOptions.ObjectID`** (`server.go`) — the Microsoft Entra ID object id an external-provider login names explicitly (`FROM EXTERNAL PROVIDER WITH OBJECT_ID = '…'`, SQL Server 2022+), for a display name the directory finds ambiguous. Naming it for any other login source is an error rather than a silently ignored field.
- **Five more `*Seq` iterators** (`iter.go`) — `BackupDeviceSeq`, `ServerTriggerSeq`, `EndpointSeq`, `ServerAuditSeq`, `ServerAuditSpecificationSeq`.
- **Agent's live job state** (`agent_job.go`) — `Jobs` and `JobByName` now overlay the state `xp_sqlagent_enum_jobs` reports, which is where Agent actually keeps it; msdb has no column for it. The read is refused for a login with neither `sysadmin` nor `SQLAgentReaderRole`, and returns nothing with Agent stopped, so both fall back to the sysjobactivity-derived value rather than failing the listing — a job listing has to survive an Agent outage.
- **A version-gating layer** (`version_gate.go`, `errors.go`, `types.go`) — `colSince` substitutes a typed literal for a column the connected instance does not have, keeping the scan destination list the same length, and `hasColumnSince` handles the one shape that cannot be substituted (a GROUP BY term, where SQL Server rejects a constant). An instance whose version was never read is treated as newest. `ErrUnsupportedVersion` is the sentinel every refusal-before-sending wraps, for a statement whose failure would otherwise come back as a parse error naming syntax the caller never wrote. `MinimumServerVersion` states the floor — SQL Server 2016 SP1 — in code, and `SQLServer2025` was added to the version constants. Coverage is pinned three ways: `version_gate_golden_test.go` renders every gated SELECT list at majors 13 through 17 into `testdata/version_gates/*.sql` (regenerate with `-updategolden`, then read the diff — regenerating is not review), `version_gate_inventory_test.go` keeps a hand-written table of every gate in step with the source, and the livedb sweep asks a real instance whether each gate decided correctly for its major.
- **`commaList`** (`sql_agg.go`) — one rendering of the comma-separated aggregate that five queries were each writing as `STRING_AGG` and that two of the new families need too, as the `FOR XML PATH` form that works across gosmo's whole supported range. Two details in it are load-bearing and documented as such: `, TYPE).value('.', 'nvarchar(max)')`, without which an identifier containing `&`, `<` or `>` comes back XML-escaped and matches nothing; and the `STUFF(…, 1, 1, '')` that strips the separator the concatenation puts in front of every row.
- **`atomicBatch`** (`script.go`) — renders several statements as one all-or-nothing batch, with `SET XACT_ABORT ON` (so a cancelled context's attention rolls the transaction back rather than leaving it open), TRY/CATCH rather than checked return codes (a batch-scoped `DECLARE` collides with itself when a `ScriptCollector` concatenates two of them), and `THROW` rather than a `RAISERROR` of our own, so the caller is told what msdb actually said.

### Changed

- **`JobState`'s values are Agent's real encoding.** They were `sysjobactivity.current_execution_status`, which is not what Agent reports: the constants are renumbered (`JobStateExecuting` is 1, not 4; `JobStateIdle` is 4, not 1), `JobStateUnknown` (0, a multi-server job Agent does not run itself) and `JobStateWaitingForStepToFinish` (6) are new, and code comparing a `JobState` against a *literal* rather than a constant now compares against the wrong thing. `JobStateCancelling` and `JobStateRunning` name states the encoding does not have; they are kept so existing callers compile, given negative values so a switch over the real encoding cannot reach them, and marked deprecated — see § Unreleased for their removal.
- **`Credential` moved** from `server_security.go` to `credential.go` and carries a server back-reference. A `Credential` built as a struct literal has no server behind it and panics on `Alter` or `Drop`; one from `Server.Credential(name)` or any of the reads is fine.
- **`Statistic.Header` binds by column name** rather than position. `DBCC SHOW_STATISTICS`'s result shape is not a documented contract and has changed — 10 columns before SQL Server 2019, 11 from it — so a fixed destination list failed every statistic on an older instance with a Scan arity error. A column the instance does not return leaves its field zero; one it grows next is discarded rather than breaking the read.
- **`Database.Search` lowercases both sides of its `LIKE`**, the rule `ObjectFilter.clause` already documented: a bare `LIKE` follows the database collation, so on a case-sensitive one a search for `customer` never found `Customer`. Lowering only the column is worse — a pattern with any upper-case letter then matches nothing at all.
- **`ServerInfo.OSVersion`'s doc comment now says what the field holds**: `@@VERSION` verbatim, the multi-line product banner, whose first line alone is longer than most fixed-width label/value rows. `Platform` is the parsed OS family. A real OS string would be a new field, never a change of meaning here.
- **`Server.DropDatabase(name, force=true)` restores MULTI_USER when the DROP fails.** The drop can genuinely fail after the ALTER succeeded — another session takes the single-user slot, the database belongs to an availability group, the login may set state but not drop — and left alone the database stays unreachable by every other login. Best effort; the drop's own error is still what the caller is told. Only under `force`, because otherwise nothing here set the access mode and a MULTI_USER on the way out would undo a deliberate RESTRICTED_USER.
- **The MULTI_USER repair runs on a `context.WithoutCancel` derivation with its own 10s timeout** (`Server.restoreMultiUser`, used by `RenameDatabase` and now `DropDatabase`). The statement before it is `SET SINGLE_USER WITH ROLLBACK IMMEDIATE`, which waits out the rollback of whatever it killed and is therefore the one likely to have exhausted the caller's deadline — a repair issued on the dead context fails without reaching the server. `WithoutCancel` keeps the context's values, so a caller under `WithScript` still captures the statement instead of running it.
- **`bindScriptArgs` skips string literals, quoted identifiers and comments** (`scriptCodeSpans`). Substitution was textual over the whole statement, which was correct for every statement gosmo binds today and silently wrong for the first one to both interpolate a name and bind a parameter — an object actually named `@p1` reaches the statement inside an escaped literal, and rewriting it there changes which object the generated DDL names. A placeholder that occurs *only* inside skipped text is an error rather than a script that looks fine until it is run by hand.
- **Job step reordering is one transactional batch** (`Job.ReorderStepsContext`, `MoveStep`). msdb cannot renumber a step in place, so a move is a delete followed by an insert; a failure between the two committed the delete and left the step's definition nowhere but in gosmo's memory. The step listing that decides the order is still read outside the transaction, so a concurrent edit of the same job remains last-writer-wins: the batch makes the reorder atomic, not serializable.
- **`ConnectionOptions` with a named instance and no port gets a dual-stack Browser dialer by default** (`dialer.go`) — see § Fixed. TCP dials pass straight through to a stock `net.Dialer`; only the Browser probe fans out, to at most 8 resolved addresses.
- **`Server.loadInfo` fills `DefaultBackupPath` from the registry when `SERVERPROPERTY` returns nothing** (Windows only, `xp_instance_regread`, which rewrites `MSSQLServer` to the instance's own key). A failure — no key, or a login without the rights — returns empty rather than failing the connection.
- **`CreateLogin`'s doc comments correct what `FROM EXTERNAL PROVIDER` accepts**: `OBJECT_ID` is the only `WITH` option it takes, and `DEFAULT_DATABASE` alongside it does not parse, which is why a default database for such a login still goes through a following `ALTER LOGIN`.

### Fixed

- **A running Agent job reported idle, and an idle one running.** The `sysjobactivity`-derived fallback in both job reads had its `CASE` inverted — a job with a start and no stop date is executing, and it was mapped to the idle value. Compounding it, the values themselves were the wrong encoding (see § Changed).
- **Every listener read failed on SQL Server 2016 and 2017** with "Invalid column name": `is_distributed_network_name` arrived in 2019, and `ISNULL` does not save a name the parser cannot resolve. Now gated.
- **Database Properties > Query Store rendered an error in place of the page on 2016 and 2017.** `wait_stats_capture_mode_desc` is 2017+ and the four `capture_policy_*` columns 2019+, and naming one the instance lacks fails the whole read. Both sets are gated, and `SetQueryStoreOptions` omits the `WAIT_STATS_CAPTURE_MODE` clause below 2017 rather than sending it to be rejected.
- **`Table.Detail` failed on anything before SQL Server 2022** — `ledger_type_desc` is a 2022 column. Gated, substituting `NON_LEDGER_TABLE`, which is what every table on an older instance is.
- **Column master key reads failed before SQL Server 2019** — `allow_enclave_computations` and `signature` are enclave metadata and do not exist earlier. Gated. `CreateColumnMasterKeyWithSignature` now refuses below 2019 (wrapping `ErrUnsupportedVersion`) instead of sending an `ENCLAVE_COMPUTATIONS` clause the parser rejects with "Incorrect syntax near ','", and `Database.EnclaveComputationsSupported()` lets a caller hide the option rather than let it fail on submit.
- **Database scoped configurations failed on SQL Server 2016** — the view is 2016 but `is_value_default` is 2017. Gated; `IsValueDefault` reads false there, which is what a caller that cannot ask must assume.
- **Five catalog reads used `STRING_AGG`, which is SQL Server 2017**, and so failed on the 2016 floor: the trigger listing, the two foreign key column lists in `Table.ForeignKeys`, and the partition function and partition scheme reads. All now render through `commaList`, which works across the whole supported range at no measurable cost — these are metadata reads over tens of rows.
- **`Database.ExtendedProperties` returned no rows for a zero `ExtendedPropertyLevel`.** The level-0 arguments were hard-quoted, so an empty level was sent as an empty `N''` literal, which `fn_listextendedproperty` reads as a level *named by the empty string* rather than an absent one — while `AddExtendedProperty` and its siblings write those as NULL. The read and the three writes now name the same object.
- **A named instance with no port often failed to connect on a dual-stack host**, reported as `no instance matching '<name>'` — a network fault that reads like a misspelled instance. The SQL Server Browser probe is a single UDP datagram; `go-mssqldb` dials `udp` once and `net` picks whichever address the resolver returned first, while Browser very often answers on IPv4 only, and UDP has no happy-eyeballs fallback to recover it. gosmo now probes every resolved address at once and takes the first reply.
- **`ServerInfo.DefaultBackupPath` was empty on SQL Server 2017 and older**, because `SERVERPROPERTY('InstanceDefaultBackupPath')` is 2019+ and returns NULL before it — so everything that defaults a backup location came up blank. Read from the registry there instead.
- **`Scripter.ScriptDatabase` panicked on a `Server` built without `NewServer`** — the header interpolated `info.ProductVersion` through a nil `info`. It now reports no version.
- **A failed forced `DropDatabase` left the database in SINGLE_USER**, unreachable by every other login until someone noticed. See § Changed.
- **A failed job step reorder could lose a step outright.** See § Changed.

### Dependencies

- `github.com/microsoft/go-mssqldb` v1.10.0 → v1.11.0.
- `github.com/Azure/azure-sdk-for-go/sdk/azcore` v1.23.0 → v1.23.1, `sdk/azidentity` v1.14.0 → v1.14.1, `github.com/AzureAD/microsoft-authentication-library-for-go` v1.8.0 → v1.9.0, `golang.org/x/crypto` v0.55.0 → v0.56.0 (all indirect).

## v0.0.10

### Added

- **A scripting layer that covers the whole SSMS "Script <object> as" menu** (`scripter_objects.go`, `scripter_security.go`, `scripter_dml.go`, `scripter_server.go`). `Scripter` gained `ScriptTrigger`, `ScriptIndex`, `ScriptCheckConstraint`, `ScriptForeignKey`, `ScriptSequence`, `ScriptSynonym`, `ScriptSchema`, `ScriptUser`, `ScriptDatabaseRole`, `ScriptPartitionFunction`, `ScriptPartitionScheme`, `ScriptSecurityPolicy`, `ScriptColumnMasterKey` and `ScriptColumnEncryptionKey`; the new `ServerScripter` (`NewServerScripter(srv, opts)`) carries `ScriptLogin` and `ScriptServerRole`, which belong to no database and so could not live on `Scripter`. `ScriptDatabaseContext` is now exported alongside `ScriptDatabase`, completing the method pair.
- **DML templates** (`scripter_dml.go`): `ScriptSelect`, `ScriptInsert`, `ScriptUpdate`, `ScriptDelete`, `ScriptExecute` and `ScriptFunctionCall` — SSMS's "SELECT To"/"INSERT To" forms. They carry `<name, type,>` placeholders where the operator supplies a value and are deliberately not runnable as they stand; `ScriptInsert`/`ScriptUpdate` omit identity and computed columns, which reject an explicit value.
- **`ScriptOptions.Verb`** (`ScriptVerb`: `ScriptCreate`, `ScriptDrop`, `ScriptDropAndCreate`, `ScriptAlter`). `ScriptDropAndCreate` emits the DROP and the CREATE in that order and in separate batches; `ScriptAlter` applies to the module objects (view, procedure, function, trigger) and rewrites the leading `CREATE` of the stored definition, leaving a `CREATE OR ALTER` definition alone. The older `ScriptDrops bool` is still honoured and means `Verb = ScriptDrop`, but only while `Verb` is at its zero value, so no existing caller changes behaviour.
- **`Database.Parameters(schema, name)`** and **`ParameterSeq`** (`procedure.go`, `iter.go`): `sys.parameters` for one procedure or function, in declaration order, as `[]*Parameter` with `TypeString()`. A scalar function's return value, which the catalog also stores there as `parameter_id` 0, is not a parameter and is not returned. This is the metadata `ScriptExecute` and `ScriptFunctionCall` render from.
- **`Capabilities` and `DatabaseCapabilities`** (`capabilities.go`): what the connected login may actually do, at server scope (`Server.Capabilities`) and inside one database (`Database.Capabilities`), in one round trip each — fixed-role memberships from `IS_SRVROLEMEMBER`/`IS_ROLEMEMBER` and permission states from `HAS_PERMS_BY_NAME`, over the names in `ProbedServerRoles`, `ProbedServerPermissions`, `ProbedDatabaseRoles` and `ProbedDatabasePermissions`. **The three-way `CapabilityState` is the point**: `HAS_PERMS_BY_NAME` returns NULL without raising for a permission the instance does not define, so `CapabilityUnknown` is neither granted nor denied, and folding it into denied hides a feature on every instance that names it differently. The accessor pairs encode which direction each caller wants — `Has` ("known to be held", for *offering* something) against `Allows`/`Permits` ("not known to be denied", for *withholding* something, which must fail open because the server remains the authority). `DatabaseCapabilities.Accessible` is `HAS_DBACCESS` and the one field to check before expanding a database, since every folder under an inaccessible one fails separately and identically; `Permits` is `Allows` plus that accessibility, because a database the login cannot open answers Unknown to every permission and `Allows` alone would offer Back Up and Delete on exactly the databases it has no business writing to. Every method is nil-safe, and `Probed()` exists because a *role* test cannot fail open on its own: `InServerRole` answers false for a role never asked about exactly as for one the login is not in.
- **`ObjectFilter`** (`object_filter.go`) and the `...Filtered` listings: `Database.TablesFiltered`, `ViewsFiltered`, `SystemViewsFiltered`, `StoredProceduresFiltered`, `SystemStoredProceduresFiltered`, `UserDefinedFunctionsFiltered` and `SystemFunctionsFiltered`. Criteria are `TextCriterion` over name and schema (`TextContains`, `TextNotContains`, `TextEquals`, `TextNotEquals`), `DateCriterion` over creation date (`DateOn`, `DateBefore`, `DateAfter`, all on whole calendar days) and `MemoryOptimized`; every criterion is AND-ed, and a zero filter narrows nothing, so the unfiltered listing is the same call with an empty one. Two rules in the clause builder are load-bearing: the comparison is `LOWER(col) LIKE LOWER(@p)`, because a bare `LIKE` follows the database collation and drops rows on a case-sensitive one; and the pattern is escaped with `likeEscape` plus `ESCAPE`, because `%`, `_` and `[` are legal in an identifier and an unescaped filter for `pct_1` also matches `pct1100`. `MemoryOptimized` is ignored on the families whose catalog view has no such column rather than failing, since a filter describes what the caller wants and not every family can express all of it.
- **`NewServer(ctx, db)`** (`server.go`): wraps an already-open `*sql.DB` as a `Server`, loading the same metadata `ConnectContext` does. The inverse of `DB()`, for a pool that is not gosmo's to open — one shared with the rest of an application, a driver wrapped for tracing, or a fake driver in a test. It is the seam that makes gosmo's read and write paths reachable from a caller's tests at all; without it a `Server` could only come from a real network connection. Ownership passes to the returned `Server`, whose `Close` closes `db`.
- **Every index type `CREATE INDEX` has** (`index.go`). `CreateIndexRequest` grew `FilterDefinition`, `DropExisting`, `CompressionDelay`, `FileGroup`/`PartitionScheme`/`PartitionColumns`, the XML fields (`IsPrimaryXML`, `PrimaryXMLIndex`, `SecondaryXMLType`) and the spatial ones (`Tessellation`, `BoundingBox`, `GridLevels`, `CellsPerObject`), with `XMLSecondaryIndexType`, `SpatialTessellation` (plus `IsGeometry`/`IsAutoGrid`), `SpatialBoundingBox`, `SpatialGridLevels` and `SpatialGridDensity` as the supporting types. Clustered columnstore is now created rather than refused. Every combination the server would reject is refused before anything executes — a unique columnstore index, a fill factor on one, a geography index with a bounding box, a secondary XML index naming no primary — with an error naming the field rather than a parse error naming a column number.
- **XML index metadata**: `Table.XMLIndexes` / `XMLIndexSeq` (`sys.xml_indexes`) reporting what `sys.indexes` cannot — whether an index is the table's primary XML index or a secondary one, which secondary form it is, and which primary it is built over. A caller offering to create a secondary index has to know which primaries exist.
- **`Table.CreateStatisticWithOptions(CreateStatisticRequest)`** (`statistics.go`): filtered statistics, `FULLSCAN`, `NORECOMPUTE` and `INCREMENTAL`, none of which the three-argument `CreateStatistic` could express.
- **`Table.DataSpace`** (`table.go`) and the **`Index.DataSpace`** field (`index.go`), carrying the new `DataSpace` — the filegroup or partition scheme an object's rows live on, and for a scheme the partitioning column, since both are part of the `ON` clause. `Name` is empty for an index with no data space of its own in `sys.indexes`, which is a memory-optimized table's. `Table.DataSpace` reads `index_id` 0 or 1 so it answers for a heap as well as a clustered table, and a table with no such row — a `Database.Table` handle, or a memory-optimized table — reads as the zero `DataSpace` and no error. `Index.FilterDefinition` is read alongside it.
- **By-name finders**, completing the collection/handle/by-name convention: `Table.IndexByName`, `ForeignKeyByName`, `StatisticByName`; `Database.SchemaByName`, `SecurityPolicyByName`, `PartitionFunctionByName`, `PartitionSchemeByName`, `ColumnMasterKeyByName`, `ColumnEncryptionKeyByName`, `TableChangeTrackingFor(schema, name)`. Each reports absence as an `ErrNotFound`-wrapping error, except `TableChangeTrackingFor`, where a table with tracking switched off is `Enabled: false` and only a missing table is not-found. `live_bynamefinders_test.go` pins every one against a real instance.
- **`Table.DropColumn` and `Table.RenameColumn`** (`table.go`), and **`Database.TransferObject(targetSchema, schema, name)`** — `ALTER SCHEMA ... TRANSFER`, the operation `sp_rename` cannot do, since a rename takes a bare name and never crosses schemas. The object keeps its name and `object_id`; permissions granted on it directly are dropped by the server, which is documented behaviour and the reason this is not cosmetic. `DropColumn` and `RenameColumn` are bare, like the rest of their families: the server's refusal of a column something depends on *is* the answer, and `sp_rename` updates nothing that names the renamed column.
- **Job step ordering** (`agent_job.go`): `Job.InsertStep(req, stepID)`, `Job.MoveStep(stepID, newStepID)`, `Job.ReorderSteps(order)` and `JobStep.SetFlow(...)`. msdb has no procedure that renumbers a step in place, so a move is a delete followed by an insert at the target position — which is why `JobStep` and `JobStepRequest` gained `ProxyName`, `AdditionalParameters`, `CmdExecSuccessCode`, `Server`, `DatabaseUserName` and `OSRunPriority`: the whole definition has to survive the round trip. `sp_add_jobstep` renumbers later steps *and* follows their "go to step N" references, but `sp_delete_jobstep` clears such a reference instead of following it, so `ReorderSteps` rewrites every reference itself through the composed mapping. `SetFlow` omits every parameter but the four, which `sp_update_jobstep` reads as "leave alone" — that is what makes it safe for the repair pass. `live_jobreorder_test.go` verifies the result against msdb.
- **Login sources** (`server.go`, `login.go`): `CreateLoginOptions.Source` (`LoginSource`) creates a login `FROM EXTERNAL PROVIDER`, `FROM CERTIFICATE` or `FROM ASYMMETRIC KEY` as well as the SQL and Windows forms. `LoginSourceAuto` is the zero value and keeps `CreateLogin`'s original behaviour exactly — empty password means Windows, non-empty means SQL. `Login.MappedObject` and `Login.ResolveMapping` name the certificate or asymmetric key a mapped login authenticates through; it is not read with the login because the name lives in `master`, not in `sys.server_principals`.
- **Server-side log filtering** (`error_log.go`): `Server.ReadLogFiltered(logType, n, LogSearch{...})` passes `xp_readerrorlog`'s own arguments 3-6 through — two case-insensitive substrings AND-ed together, and a timestamp range. Filtering at the server rather than in the caller is what makes the current log usable on a busy instance, where it runs to tens of thousands of entries. The date bounds go as *text*: verified live, `xp_readerrorlog` rejects a typed datetime and parses the string itself. `Server.CycleLog(logType)` generalizes `CycleErrorLog` to both families, naming the Agent's procedure three-part because it lives in msdb.
- **Log backup chain state** (`backup.go`): `Server.DatabaseRecoveryStatuses` and `Database.RecoveryStatus` return `DatabaseRecoveryStatus` — `last_log_backup_lsn` and the `LogBackupChainStarted` flag named for the question callers ask. The distinction is not "has a backup": a FULL-recovery database that has never had a full backup is in the so-called pseudo-simple model with no log chain, and `ALTER AVAILABILITY GROUP ... ADD DATABASE` fails it with Msg 1475.
- **`Schema.ObjectCountsByType`** (`schema_user.go`) → `SchemaObjectCounts`, the per-category breakdown Schema Properties shows. It is a separate method rather than a widening of `ObjectCount` because the two do not agree: `ObjectCount` is one `COUNT` over `sys.objects`, while each count here reproduces the predicate of the listing it stands in for, down to the `sys.sql_modules` join that keeps a CLR or extended procedure out of the stored-procedure count.
- **Always Encrypted key management** (`security.go`): `Database.CreateColumnEncryptionKey(name, values)` with the new `ColumnEncryptionKeyValue`, and `CreateColumnMasterKeyWithSignature`. `ColumnEncryptionKey` now carries every encrypted value, not just the first — scripting a key means reproducing those bytes exactly, since nothing can regenerate them.
- **`Server.EnumFileSystemIsLegacy`** (`filesystem.go`): the same positive version gate `EnumFileSystemContext` applies, exposed. Two things differ on the `xp_dirtree` path and a caller may need to say so: entries carry no `Size` or `LastModified`, and `xp_dirtree` returns no rows *and no error* to a login that is not sysadmin, which is indistinguishable from an empty directory unless the caller knows which path ran.
- **`DatabaseFileSpec.DisableGrowth` and `FileModify.DisableGrowth`** (`database_files.go`): `FILEGROWTH = 0`. Separate fields because zero cannot say it — `GrowthKB = 0` means "omit the clause", which is the opposite of switching growth off, and on `FileModify` it meant an `ALTER` with no growth clause at all, so a file whose only edit was "growth off" produced an empty statement and an apply that reported success and did nothing.
- **`SecurityPolicy.IsSchemaBound`**: part of the `CREATE` statement, so a policy scripted without it behaves differently from the original.
- **Two new `*Seq` iterators** (`iter.go`): `ParameterSeq` and `XMLIndexSeq`, bringing the total to 91.
- **`gosmo`'s own test seam and 15 new live suites.** `server_newserver_test.go`, `executionplan_test.go`, `index_create_test.go`, `capabilities_test.go`, `object_filter_test.go`, `errors_test.go`, `error_log_test.go`, `login_write_test.go` and the five `scripter_*_test.go` suites run offline against fake drivers; `live_bynamefinders_test.go`, `live_createindex_test.go`, `live_jobreorder_test.go`, `live_objectfilter_test.go`, `live_recoverystatus_test.go`, `live_schemacounts_test.go`, `live_scriptdatabase_test.go`, `live_scriptlogin_test.go`, `live_scripttable_partition_test.go`, `live_certlogin_test.go`, `live_columnmasterkey_test.go`, `live_cyclelog_test.go`, `live_dropcolumn_transfer_test.go`, `live_readlogfiltered_test.go`, `live_backupreads_test.go` and `live_setifapplied_test.go` run under `-tags livedb` against a real instance. The scripting suites feed generated T-SQL back to the server and assert it is accepted, which is the only check that a script is a script.

### Changed

- **`Server.Logins` and `LoginByName` list every server principal, not just the SQL and Windows ones.** The type filter now also admits Entra (`'E'`, `'X'`) and the certificate- and asymmetric-key-mapped logins (`'C'`, `'K'`) that hold permissions for signed code — which is what SSMS's Logins folder shows. A caller enumerating logins on an Entra-enabled instance previously saw a short list with no indication anything was missing.
- **`ExecutionPlan` holds every plan document a batch produced**, in the new `All []string`. A batch of several statements yields several plans, not one: `SET SHOWPLAN_XML` returns one row per statement and `SET STATISTICS XML` an extra result set per statement, and the capture kept only the last. `XML` still holds that last one and is unchanged for existing callers; a caller that means "the plan for the batch" wants `All`.
- **`ColumnTypeString` is now one renderer shared with `Parameter.TypeString`** (`sqlTypeString`), since `sys.columns` and `sys.parameters` carry the same length/precision/scale columns. Output is unchanged.
- **`Scripter.ScriptTable` emits the `ON` clause** for the table and for each index, from `DataSpace` — a scripted partitioned table used to land on the default filegroup, unpartitioned. Primary key and unique constraints are scripted as `ALTER TABLE ... ADD CONSTRAINT`, not as `CREATE INDEX`.
- **`ScriptOptions.ScriptDrops`** is documented as the older, narrower spelling of `Verb = ScriptDrop`; new code sets `Verb`.
- **`SetFileGroupReadOnly` emits `READ_ONLY`/`READ_WRITE`**, not `READONLY`/`READWRITE`. `ALTER DATABASE` accepts the unspaced pair only for backward compatibility, and SQL Server documents it as deprecated and slated for removal.
- **A scripted `CreateDatabaseMirroringEndpoint` returns a handle** built from the spec instead of `(nil, nil)`. Under `WithScript` the `CREATE` is only collected, so the read-back found no endpoint and the caller was left with nothing to script the `GRANT CONNECT`s and `ALTER`s against — and a nil return was indistinguishable from a failed create. This is what every other scripted `Create*` already did.
- **`Sequence.Restart` goes through `setIfApplied`**, the last direct assignment the `v0.0.7` sweep missed: under `WithScript` nothing ran, so the object claimed a current value the server does not have. `NextValue` still assigns directly and now says why — it is the value the server just returned, and reads run against the server under `WithScript` too.
- **An error carrying several server messages reports all of them.** `withRetry` and `execContext` now render an `mssql.Error`'s whole `All` slice (class 11 and above) instead of only its top message, which for a DDL failure is routinely the generic "could not complete" over the specific reason underneath it.
- Go 1.27 and `reflect.TypeFor` in place of `reflect.TypeOf(T{})` in `script.go`'s type table.

### Fixed

- **A login without `VIEW SERVER STATE` could not connect at all.** `loadInfo` read `SERVERPROPERTY` values and `sys.dm_os_sys_info` in one `SELECT`, so the DMV's permission check failed the whole statement — and `Connect` calls `loadInfo`, so a `db_owner` with no server-level rights was refused a connection rather than losing two fields. It is now two statements: the first, which any login can make, is fatal on failure; the second degrades to the new `ServerInfo.SysInfoUnavailable`, leaving `PhysicalMemoryMB` and `LogicalCPUCount` at zero. Read that flag before showing either — zero there means "not readable", not "none".
- **`ScriptDatabase` emitted T-SQL that cannot parse for a lightweight handle.** Alone among the `Script*` methods it renders from the `Database`'s cached metadata rather than querying, and `Server.Database(name)` carries none by design, so it produced `SET RECOVERY ;` and `COMPATIBILITY_LEVEL = 0`. A handle with no recovery model is now refilled from `sys.databases` first, and each line is still guarded on its own value: a refresh that cannot run leaves the script short a setting, which is recoverable, rather than syntactically broken, which is not.
- **`CreateLogin` built statements SQL Server rejects for every login kind but the two it knew.** `FROM CERTIFICATE`, `FROM ASYMMETRIC KEY` and `FROM EXTERNAL PROVIDER` take no `WITH` option list, so naming `DEFAULT_DATABASE` there is a syntax error; an external-provider login now gets one through a following `ALTER LOGIN`, and a certificate- or key-mapped login, which cannot have one at all, is refused with an error naming the field rather than the server's. A password on a non-SQL login and `MustChange` on anything but a SQL login are refused for the same reason.
- **`ScriptLogin` omitted a SQL login's SID**, so re-running the script on another instance produced a login whose database users all orphaned. The generated `CREATE LOGIN` now carries `SID = 0x...`, verified live to round-trip.
- **`CreateDatabaseMirroringEndpoint`'s validation and its statement could disagree.** Defaults and keyword-casing were applied inside the statement builder, so nothing else could see them; both the statement and the scripted handle are now built from one `normalized()` spec.

### Dependencies

- Go 1.27 (`toolchain go1.27.0`).

## v0.0.9

### Added

- **Always On availability groups** (`availability_group.go`, ~1,960 lines): the whole SSMS Always On node, read and write. `Server.AvailabilityGroups`, `AvailabilityGroup(name)` (a no-I/O handle) and `AvailabilityGroupByName` read `sys.availability_groups` joined to `sys.dm_hadr_availability_group_states`; `AvailabilityGroup.Replicas`, `.Databases` and `.Listeners` read the replicas, the per-database synchronization state (queue sizes, rates, `SecondaryLagSeconds`, the four last-*-time stamps) and the listeners with their IP configurations. Writes cover the group (`SetAutomatedBackupPreference`, `SetFailureConditionLevel`, `SetHealthCheckTimeout`, `SetDBFailover`, `SetDTCSupport`, `SetRequiredSynchronizedSecondariesToCommit`), the replicas (`SetAvailabilityMode`, `SetFailoverMode`, `SetSeedingMode`, `SetPrimaryRoleAllowConnections`, `SetSecondaryRoleAllowConnections`, `SetSessionTimeout`, `SetBackupPriority`, `SetReadOnlyRoutingURL`, `SetReadOnlyRoutingList`), membership (`AddReplica`/`RemoveReplica`, `AddDatabase`/`RemoveDatabase`, `JoinDatabase`/`UnjoinDatabase`, `SuspendDatabase`/`ResumeDatabase`), listeners (`AddListener`, `AddListenerIP`, `SetListenerPort`, `RemoveListener`), lifecycle (`CreateAvailabilityGroup`, `Join`, `Drop`, `GrantCreateAnyDatabase`/`DenyCreateAnyDatabase`) and failover (`Failover`, `ForceFailoverAllowDataLoss`). **A cluster-wide catalog view and a `sys.dm_hadr_*` DMV do not mean the same thing**: the catalog agrees on every replica, the DMVs describe only what the local instance can see, so a secondary reports no queue sizes or commit times for databases it does not host. `PrimaryReplicaServerName` and `IsLocalPrimary` exist so a caller can tell where it is and follow the primary; an empty `PrimaryReplicaServerName` means "unknown from here", not "no primary".
- **Certificates and the database master key** (`certificate.go`): `Database.Certificates`, `CertificateByName`, `CreateCertificate(CertificateSpec)`, `Certificate.Drop`, `HasMasterKey` and `CreateMasterKey`. `Certificate.Encoded` (`CERTENCODED`) and `CertificateSpec.FromBinary` (`CREATE CERTIFICATE ... FROM BINARY`) are the pair that moves a certificate between instances **without filesystem access on either host** — the documented `BACKUP CERTIFICATE`-to-file route needs it and a client library has none. Only the public certificate crosses the wire, which is what makes it safe over an ordinary connection and enough for mirroring endpoints, where each instance keeps its own private key. `FROM BINARY` requires SQL Server 2022 or later. `CertificateByName` reports absence as `(nil, nil)` rather than an error, because its callers branch on absence as the ordinary case.
- **The database mirroring endpoint** (`endpoint.go`): `Server.DatabaseMirroringEndpoint`, `CreateDatabaseMirroringEndpoint(EndpointSpec)`, `Start`, `Stop`, `Drop`, `GrantConnect(login)` and `URL()`. This is Always On's transport: a replica cannot join a group until every instance has one started and has granted the others' service accounts `CONNECT` on it. **An instance can have at most one**, whatever it is called — a server rule, not a convention — so a second availability group over the same pair of instances reuses the first one's endpoint and port, and setup code reads before it considers creating.
- **Error log reading** (`error_log.go`): `Server.EnumErrorLogs(logType)` lists the archived log files with their sizes and last-written times, and `ReadLog(logType, logNumber)` reads one. `ErrorLogType` is `ErrorLogSQLServer` or `ErrorLogAgent` — the log-type argument `xp_readerrorlog`/`sp_enumerrorlogs` themselves take, so it passes straight through — which makes the Agent log readable through the same two methods rather than a second pair. `ReadErrorLog(n)` remains as the SQL Server-log shorthand, and `CycleErrorLog` starts a new one.
- **Server-side filesystem enumeration** (`filesystem.go`): `Server.EnumFileSystem(path)`, `FixedDrives()` and `FileSystemExists(path)` — SMO's `EnumDirectories`/`EnumFiles` equivalent. Every path is interpreted by the **server**, which is routinely a different machine with different path conventions from the process calling gosmo; that is the whole reason these exist rather than a caller using `os.ReadDir`. Each has a modern and a legacy implementation (`sys.dm_os_enumerate_filesystem` / `sys.dm_os_enumerate_fixed_drives` against `xp_dirtree` / `xp_fixeddrives`) chosen by instance version.
- **`ErrNotFound`** (`errors.go`): the sentinel every by-name lookup that reports absence as an error now wraps, so a caller can tell "this object does not exist" from "the lookup itself failed" with `errors.Is` instead of matching message text. A caller that reads any error as absence goes on to create an object it never established was missing, and then reports the creation's failure instead of the permission or connection error that actually stopped it. Message text is unchanged: `notFoundError` carries the caller-facing string and reaches the sentinel through `Unwrap() []error`. Three conventions coexist deliberately and `ErrNotFound`'s doc comment names all three — most lookups wrap it, `CertificateByName` returns `(nil, nil)`, and `AgentStatus` reports an unreachable Agent as a populated value. `AvailabilityGroupByName` additionally still satisfies `errors.Is(err, sql.ErrNoRows)`, which it promised before the sentinel existed. Pinned live against a real server by `live_notfound_test.go`.
- **Drop and rename, filled in** across the object families that had one but not the other: `Database.DropView`, `DropFunction`, `DropTrigger`, `DropSequence`, `DropSynonym`, `DropDatabaseRole` and `RenameObject`; `Server.DropServerRole` and `RenameDatabase(old, new, force)`; `Table.DropConstraint`; `Statistic.Rename`; and `Drop` methods on `DatabaseRole` and `ServerRole` to match the by-name forms. `RenameObject` covers every schema-scoped object `sp_rename`'s default `'OBJECT'` type takes — view, procedure, function, sequence, synonym, trigger — and documents that `newName` is a bare name, because `sp_rename` refuses a qualified one and a rename does not move an object between schemas.
- **`Database.Table(schema, name)`** (`table.go`): the lightweight no-I/O `Table` handle, matching `Server.Database`/`Server.Login`/the four Agent handles — the form that works under a `WithScript`-derived context, where `TableByName`'s catalog read has nothing to find.
- **`ServerInfo.Platform`** (`types.go`, `server.go`): the host OS family, `"Windows"` or `"Linux"`, derived from `@@VERSION` rather than `sys.dm_os_host_info` so it is populated on pre-2017 instances too. Empty when `@@VERSION` names neither.
- **Seven new `*Seq` iterators** (`iter.go`): `AvailabilityGroupSeq`, `ReplicaSeq`, `DatabaseSeq`, `ListenerSeq`, `CertificateSeq`, `ReadLogSeq` and `EnumErrorLogSeq` — one for every collection-returning method added here, per the standing convention.
- **`script_*_write_test.go`** (`script_write_common_test.go` plus agent, extended-properties, files, maintenance and security suites): statement-pinning coverage using `WithScript` as a serverless harness, asserting the **whole** statement rather than a substring. Every case feeds a quote-hostile value — `o'brien`, `a]b`, `Sales.Archive` — through each parameter that reaches the statement text, so a name that loses its brackets or a literal whose apostrophe stops being doubled shows up as a diff here instead of as a live failure months later.
- **Live test suites** (`-tags livedb`): `live_availability_group_test.go` verifies the Always On layer against a real two-node cluster, including the catalog-versus-DMV asymmetry above and a create/drop cycle behind its own flag; `live_notfound_test.go` pins the `ErrNotFound` classification against what SQL Server actually returns for each lookup; `live_filesystem_test.go` pins that the `xp_dirtree` fallback describes the same directory the DMV does, entry for entry.
- **`drop_rename_test.go`** and **`error_log_test.go`, `errors_test.go`, `certificate_test.go`, `endpoint_test.go`, `filesystem_test.go`, `availability_group_test.go`**: offline statement and parsing coverage for everything above.

### Changed

- **A `DROP` method no longer emits `IF EXISTS`.** Half of them carried it and half did not, so the same gesture in a caller's UI reported two different things about the same situation: deleting an already-gone view said "deleted", deleting an already-gone sequence said the server refused. Dropping something that isn't there is now uniformly the server's own "Cannot drop ... because it does not exist". A caller that wants the idempotent form ignores the error — a decision it can make and this package cannot make for it. The generated **scripts** keep `IF EXISTS`: `Scripter`'s DROP-and-CREATE output exists to be re-run, which is the opposite requirement.
- **Errors are wrapped with what was being attempted, everywhere** (~35 files). `rows.Err()` and every `rows.Scan` now wrap with the *same* message their function's query error uses, per the convention in `CLAUDE.md`: a failure mid-iteration was otherwise indistinguishable from any other and reached the caller as a naked `context deadline exceeded` naming nothing. The shared scan helpers still return bare errors on purpose — only their callers know which operation to name.
- **`BuildRestoreStatement` lays the statement out over several lines** (`backup.go`) — target, devices, then one `WITH` option per line. A restore that relocates files carries a `MOVE` clause per database file, each holding two full paths; on one line that runs to several hundred columns, and a caller scripting it for review sees every `MOVE` off the right edge of the editor, which reads as the clauses being missing. Whitespace is not significant to SQL Server here, so the executed statement is unchanged.
- **`EnumFileSystemContext`'s version gate now fails toward `xp_dirtree`** (`filesystem.go`). It gated negatively — `xp_dirtree` only on a *known* pre-2017 instance, so an unknown version (no `ServerInfo` loaded, or a major of 0) fell through to `sys.dm_os_enumerate_filesystem`. The DMV does not exist before SQL Server 2017 and `xp_dirtree` exists everywhere, so the guess was aimed at the branch that can fail outright. The gate is now positive: the DMV only on a known 2017-or-later instance, everything else on `xp_dirtree`. **Visible to callers only in the unknown-version case**, which now returns entries with `Size` and `LastModified` zero rather than an error — a caller browsing for a path needs the names and the directory flag and can live without the other two. Every known version is unchanged.
- **`escapeLikePattern` is gone; `securable_search.go` uses the existing `likeEscape`** (`helpers.go`). `v0.0.8` shipped a second, identical LIKE escaper rather than reaching for the one already there. `likeEscape`'s doc comment absorbed the reasoning and `helpers_test.go` the cases; behaviour is identical.
- `Database.CreateUser` refuses an empty login name instead of emitting `FOR LOGIN []`, which the server rejects with a message naming an empty login the caller never typed. A user with no login is `CREATE USER ... WITHOUT LOGIN`, a different statement, so this refuses rather than picking one.

### Fixed

- **An empty schema made a statement address the wrong object.** `qualifiedName` emitted `[].[name]`, which `OBJECT_ID` resolves to NULL; it now returns `[name]` (`helpers.go`). Most callers take `schema` straight from an exported method's parameter, so an empty one reached the statement and the caller got an empty result set rather than an error. Pinned by `helpers_test.go`.
- **`Table.Indexes` could exhaust a connection pool** (`table.go`). It now reads every index's columns in one query instead of one per index. The columns were fetched inside the loop over the indexes, and `Database.query` pins its own pooled connection and issues its own `USE`, so a table with 20 indexes cost 42 round trips across 21 connections — with the outer connection held throughout, which is the shape that exhausts a pool rather than merely being slow. Now 2. `indexListContext` drains and closes its rows before the column query opens, so the two never hold two connections at once.
- **`Login.UserMappings` reported a short list as success.** Its skip — there to pass over a database it cannot read — also swallowed a failure that struck partway through a database's rows, whose earlier rows were already in the result. The skip is now narrowed to a database whose query never opened (`login.go`); once rows are being read, a failure ends the scan with an error. The per-database loop is also documented as serial **on purpose** — fanning it across a worker pool was tried and measured slower against a 46-database instance, because `Database.query` pins a pooled connection of its own and each worker pays a full TCP+TLS+login handshake on a pool with nothing idle.

### Dependencies

- `github.com/Azure/azure-sdk-for-go/sdk/azcore` 1.22.0 → 1.23.0, `github.com/AzureAD/microsoft-authentication-library-for-go` 1.7.2 → 1.8.0, `golang.org/x/crypto` 0.54.0 → 0.55.0, `golang.org/x/net` 0.57.0 → 0.58.0, `golang.org/x/text` 0.40.0 → 0.41.0, new indirect `golang.org/x/sync` 0.22.0; toolchain go1.26.5 → go1.26.6. All indirect, all through the driver's own dependency set.

## v0.0.8

### Added

- **`PermissionOptions` and a `...WithOptions` form of every GRANT/DENY/REVOKE** (`permission_options.go`): `WithGrantOption`, `Cascade`, and `GrantOptionOnly` (`REVOKE GRANT OPTION FOR`) — the modifiers the plain trios had no way to express, at every scope: object, column, schema, database, and server. Fifteen new method pairs, all rendering through one `permissionStmt.render`. A modifier the verb has no form for is an error rather than a silently plain statement: `WITH GRANT OPTION` on a `DENY`, `CASCADE` on a `GRANT`, `GRANT OPTION FOR` on anything but a `REVOKE`. The zero value renders exactly what the plain method renders, which is what makes the delegation below safe.
- **Column-level permissions** (`column_permission.go`): `Database.ColumnPermissions(schema, name)` and `ColumnPermissionsForPrincipal(principal)` read the `OBJECT_OR_COLUMN` rows of `sys.database_permissions` with a non-zero `minor_id` — the grants `Permissions` does not report, and genuinely separate ones (a column `DENY` overrides an object `GRANT`). `Grant|Deny|RevokeColumnPermission(schema, name, perm, cols, principal)` and their `WithOptions` forms write them, one statement covering all named columns. `ColumnPermissionNames()` is the catalog a column-permissions grid enumerates: only `SELECT`, `UPDATE` and `REFERENCES` have a column-level form at all, since `GRANT DELETE (col)` is a syntax error. `ColumnPermissionEntry.ObjectType` distinguishes a view's grants from a table's, which `sys.database_permissions` records identically.
- **Effective permissions** (`effective_permission.go`): `Database.EffectivePermissions(principal)`, `EffectiveObjectPermissions(schema, name, principal)`, `EffectiveSchemaPermissions(schema, principal)` and `Server.EffectiveServerPermissions(login)` report what a principal can actually do — SSMS's Effective tab — with role membership, ownership, inherited scopes and `DENY` already resolved by the server rather than re-derived here. Asking about an object reports its column-level permissions too, as rows carrying `EffectivePermission.Subentity`. The principal must be a user or login: resolution works by impersonating it, and SQL Server refuses to impersonate a role (Msg 15517), while `fn_my_permissions` has no principal argument to use instead.
- **Securable search** (`securable_search.go`): `Database.FindSecurables(SecurableSearch{Name, Limit})` → `[]SecurableRef` returns the schemas, tables and views matching what a user typed, in one query, ordered schemas-then-tables-then-views so a capped search returns a stable prefix. It exists for a permissions picker on a database with thousands of tables, where "list the whole catalog and filter in the client" is both slow to open and useless as a picker. Matching is case-insensitive and substring, against the qualified name, with LIKE wildcards in the input escaped (`escapeLikePattern`) so a typed `%` matches a literal `%`.
- **`Database.ObjectColumns(schema, name)`** (`table.go`): the columns of a table *or a view*, in ordinal order. `Table.Columns` covers tables only and a view has no handle type carrying an `object_id`, so this was the missing way to reach a view's columns — which do carry permissions, and so do appear on a Securables page. The joins that supply identity, computed text, defaults and primary key don't match for a view, so those come back zero-valued; everything else is real. An `OBJECT_ID` that resolves to nothing is reported as an error rather than as an empty column list.
- **`Server.BackupFileListForSet(device, fileNumber)`** (`backup.go`): `RESTORE FILELISTONLY WITH FILE = n`, for a device backups were appended to. Such a device holds one set per backup and their file lists differ, so building `RESTORE`'s `MOVE` clauses from the wrong set names logical files the restored set doesn't contain — which SQL Server rejects outright. `fileNumber` is the same 1-based value as `BackupHeader.Position` and `RestoreOptions.FileNumber`.
- **`JobStep.LastRunDate` and `JobStep.LastRunElapsed`** (`agent_job.go`): when the step last ran, and its last run's duration as a `time.Duration`. `LastRunDuration` remains msdb's raw `HHMMSS` integer (`10230` is 1h 02m 30s, not 10230 seconds) — `LastRunElapsed` is that value decoded, and is what display code should use. `LastRunDate` is zero for a step that has never run, so `IsZero()` is the test, not a sentinel date.
- **Seven new `*Seq` iterators** (`iter.go`): `ColumnPermissionSeq`, `ColumnPermissionsForPrincipalSeq`, `EffectivePermissionSeq`, `EffectiveObjectPermissionSeq`, `EffectiveSchemaPermissionSeq`, `EffectiveServerPermissionSeq`, and `ObjectColumnSeq` — one for every collection-returning method added here, per the standing convention.
- **Live verification tests** (`live_execproc_script_test.go`, `live_setifapplied_test.go`): a scripted `ExecProc` is now checked by running the script it generates against a real server for every output-parameter destination type, and the `setIfApplied` setters by asserting the server's own state after a scripted call. Both cover behaviour the fakes cannot: what SQL Server accepts, and what it did not change.

### Changed

- **BREAKING: `Table.AddColumn` and `Table.DropColumn` are gone** (`table.go`), along with their `Context` variants. `AlterColumn` remains; its doc comment no longer points at the removed pair for the identity/default cases.
- **The twelve plain `Grant|Deny|Revoke...Permission` methods are now one-line delegations** to their `WithOptions` counterparts passing `PermissionOptions{}` (`security.go`, `server_security.go`), instead of each rendering its own `fmt.Sprintf`. Behaviour is unchanged, deliberately and verifiably: `legacy_permission_delegation_test.go` pins the exact statement and the exact validation error every one of them produced before the change. The point is that there is now one renderer and one set of error strings rather than two that have to be kept in step as modifiers are added.
- **`ConfigurationOption.SetValue` and the five `Database` state setters go through `setIfApplied`** (`server_config.go`, `database.go`): `SetRecoveryModel`, `SetCompatibilityLevel`, `SetReadOnly`, `SetOffline` and `SetOnline` were the remaining direct assignments `v0.0.7`'s sweep missed, so under `WithScript` each left its object claiming state the server never took.
- **`Server.BackupFileList` documents that it reads the *first* set** and delegates to `BackupFileListForSetContext(ctx, device, 0)`; the statement is built by a testable `backupFileListQuery` rather than inline.
- `Table.Columns` and `Database.ObjectColumns` share one `columnSelect` and one `scanColumns` — the two differ only in the `WHERE`, because a `Table` already holds an `object_id` while `ObjectColumns` has a name to resolve.
- `JobStepRequest.Database` and `.OutputFileName` document that they read an empty value differently, because msdb does — see the fix below.

### Fixed

- **A scripted `ExecProc` declared `SQL_VARIANT` for output parameters that cannot receive one.** `scriptDeclType`'s kind switch sent every `sql.Null*` destination (a struct), `mssql.UniqueIdentifier` (a `[16]byte` array) and `mssql.NullUniqueIdentifier` to `SQL_VARIANT`, so the generated script failed on execution with "Implicit conversion from data type sql_variant to int is not allowed" — and `sql.Null*` is *the* way to receive a nullable output parameter, so this hit the ordinary case. A `declTypeByName` map now answers for those types ahead of the kind switch, verified live against every entry (`script.go`).
- **`IsRetryable` reported a caller's own expired deadline as transient** (`retry.go`). `context.DeadlineExceeded` implements `net.Error`, so it passed the `net.Error` timeout test and every read wrapped in `WithRetry` waited out three attempts on a deadline that had already passed. Both context errors are now rejected explicitly, named together so they can't drift apart.
- **Blanking a job step's output file silently kept the old path.** `JobStep.UpdateContext` omitted `@output_file_name` when the request's value was empty, so a caller's form clearing the field changed nothing on the server while the local `JobStep` reported it as cleared. `@output_file_name` does honour `N''` — it nulls the column — so it is now always sent. `@database_name` is the opposite case, verified against SQL Server 2025: `sp_update_jobstep` accepts `N''` and changes nothing, so an empty `Database` is now read as "leave it alone" and, crucially, is no longer mirrored onto the local `JobStep` either — which had been the only reason the object claimed a database the server had never stopped using.
- **`Job.Steps` never reported when a step last ran.** `sysjobsteps.last_run_time` wasn't selected, so the date half had no time to pair with and the field didn't exist at all. Both columns are now read; `last_run_date = 0` (never ran) is left as a zero `time.Time` rather than being decoded into a year-zero date.

### Dependencies

No dependency changes.

## v0.0.7

### Added

- **`Scripting(ctx) bool`** (`script.go`): reports whether `ctx` came from `WithScript`, i.e. whether a write invoked with it records its statement instead of running it. A caller that mirrors a write into its own state needs to know — under `WithScript` a write returns success without the server ever seeing it, so state derived from "it worked" is wrong. The case it exists for is a rename: an editor that renames an object and then re-reads it by the new name finds nothing. Reads are unaffected by `WithScript` either way.
- **Lightweight Agent handles** (`agent_alert.go`, `agent_job.go`, `agent_operator.go`, `agent_schedule.go`): `Server.Alert(name)`, `Server.Job(name)`, `Server.Operator(name)`, `Server.Schedule(name)` return a no-I/O handle carrying only the name — the Agent-side counterparts of `Server.Database`/`Server.Login`. Every write method on those four types addresses its object by name, so a handle is enough to keep operating on one the caller already knows exists, and it is the only usable form under `WithScript`, where the `...ByName` lookup is a real read and an object whose `sp_add_*` was merely collected isn't there to find. `CreateAlertContext`/`CreateJobContext`/`CreateOperatorContext`/`CreateScheduleContext` now return such a handle under `WithScript` rather than failing their read-back.
- **Whole-database space and row-count reads** (`partition.go`, `table.go`): `Database.TableSpaceUsedAll`/`Context` → `map[int]*TableSpaceInfo` and `Database.TableRowCounts`/`Context` → `map[int]int64`, both keyed by `object_id` — the per-table `Table.SpaceUsed`/`Table.RowCount` for every user table in one round trip instead of one query (and one pooled connection) per table, which is what a grid listing a few hundred tables was costing. Same aggregates and filters as the per-table forms, so the numbers are identical. A table with no row in `sys.partitions` is absent from the map rather than present as zero.
- **File and filegroup backup/restore** (`backup.go`): `BackupOptions.Files`/`FileGroups` and `RestoreOptions.Files`/`FileGroups` render the `FILE = N'...'` / `FILEGROUP = N'...'` clauses a `BackupActionFiles` operation needs. At least one of the two is required for that action — with neither, the statement would render as a plain full `BACKUP DATABASE`, quietly doing far more work than the caller asked for.
- **`RestoreOptions.FileNumber`** (`backup.go`): `RESTORE ... WITH FILE = n`, selecting which backup set on the device to restore (1-based, as reported by `BackupHeader.Position`). Zero leaves the clause off, which SQL Server reads as the first set — so a device holding an appended differential or log needs this set explicitly.
- **`IndexTypeClusteredColumnStore`** and **`IndexType.IsColumnStore()`** (`types.go`): the sixth `sys.indexes.type_desc` value, plus the predicate covering both columnstore forms. `Table.Indexes` now maps `CLUSTERED COLUMNSTORE` to it (and sets `IsClustered`), and carries any *other* unrecognized `type_desc` — `NONCLUSTERED HASH`, or whatever a newer SQL Server adds — through as the server's own text rather than leaving `Type` empty.
- **Sampling-percentage validation** (`statistics.go`): `Statistic.Update`, `Table.UpdateAllStatistics`, and `Table.CreateStatistic` (and their `Context` variants) now reject a `samplePct` outside 0-100 with a gosmo error rather than letting it reach the server as a `SAMPLE n PERCENT` syntax error. 0 keeps its existing meaning of "not a percentage" — FULLSCAN, or the server's own default sampling.
- **Eight runnable examples** (`examples/`): the single guided-tour program is now backed by `backup/`, `bulkcopy/`, `diagnostic/`, `iterators/`, `jobs/`, `maintain/`, `scripting/`, and `security/`, each going deep on one subject, plus `examples/README.md` and a shared `examples/internal/demo` harness. Each creates its own throwaway database and drops it afterwards; nothing already on the instance is modified.

### Changed

- **BREAKING: every `*Seq()` iterator now takes a `context.Context`** (`iter.go`) — `db.TableSeq()` becomes `db.TableSeq(ctx)`, and so on for all 75 of them. They previously wrapped the plain (non-`Context`) collection method, i.e. `context.Background()`, so ranging over one was uncancellable and unbounded — the one part of the public API `v0.0.6`'s context-everywhere work didn't reach. Each now runs on the matching `...Context` method, so an iterator is cancellable and can carry a deadline like any other read here. The fetch is still deferred until the iterator is actually ranged over, so `ctx` is evaluated then, not at the call that builds it. No iterator was added or removed; they now share one `seqFrom` helper rather than each repeating the yield loop.
- **A scripted write no longer mirrors its change onto the receiver.** New internal `setIfApplied` (`script.go`) replaces every direct assignment a write method made back onto its object — `Rename` updating `.Name`, `Enable` updating `.IsEnabled`, and so on across `agent_alert.go`, `agent_job.go`, `database_role.go`, `index.go`, `login.go`, `schema_user.go`, `security.go`, `server.go`. Under `WithScript` the write only recorded a statement and the server still holds the old value, so the object was left claiming state the server didn't have and the next call built from it (a second rename, a delete by name) targeted an object that doesn't exist.
- **`Table.CreateIndex` rejects `IndexTypeClusteredColumnStore`** rather than quietly emitting a plain `NONCLUSTERED` index: `CREATE CLUSTERED COLUMNSTORE INDEX` takes no key columns at all and doesn't fit the statement that method builds. Likewise `Index.SetIncludedColumns` now refuses a columnstore index — it has no `INCLUDE` list, and the `CREATE ... WITH (DROP_EXISTING = ON)` behind that method would have replaced it with a rowstore index of a different kind.
- **`BulkInsert` discards its connection when a load is abandoned** (`bulkcopy.go`). Returning early — a row-iterator error, a wrong-width row, a failed row exec, a failed flush — left the connection mid-bulk-copy with the server still waiting for rows, so the next statement run on it failed with "Bulk load data was expected but not sent" in the hands of an unrelated caller. The connection is now poisoned (via `driver.ErrBadConn`) so the pool discards it instead of handing it on.
- **A cancelled context ends `Login.UserMappings`'s per-database scan** (`login.go`): the loop deliberately skips a database it can't read, but a cancellation isn't one of those — every remaining database would fail the same way. It now checks `ctx.Err()` and returns, rather than issuing a doomed query per database.
- `ScriptOptions.IncludeHeaders` and `IncludeIfNotExists` document that they apply to `ScriptTable`/`ScriptDatabase` only — `ScriptView`/`StoredProcedure`/`Function` return the module definition verbatim from `sys.sql_modules` and synthesize no DDL to guard.
- `QuoteLiteral` (`quoting.go`) and `escapeSingle` (`helpers.go`) now document which to reach for, and that neither quotes an *identifier*: one going inside a string literal — `OBJECT_ID`, `DBCC SHOW_STATISTICS`, `fn_listextendedproperty` — needs `QuoteName`/`qualifiedName` applied first, with `escapeSingle` on top. `identifier_quoting_test.go` pins it.
- Doc comments corrected or filled in across `index.go`, `login.go`, `query_store.go`, `schema_user.go`, `security.go`, `server_security.go`, `statistics.go`, `table.go` and `server_config.go`, including `Context`-variant comments on methods that had shipped without one, and `Server.DatabaseByName` now states outright how it differs from `Server.Database` and that the two are not interchangeable.

### Fixed

- **A scripted parameterised write produced a script that couldn't run.** `Database.exec` recorded the statement text with the driver's `@p1`/`@p2` placeholders still in it, so a captured statement pasted into a query editor failed with "Must declare the scalar variable '@p1'". Arguments are now substituted as T-SQL literals (`bindScriptArgs`/`scriptLiteral`, `script.go`). This hit `Index.Rename`, `Database.RenameTable`, `Table.DropColumn`, and `Database.DropTable(cascade=true)` — every parameterised write method, all four reachable from a "Script Changes" action.
- **`ExecProc` scripted as a bare object name.** The driver runs a procedure call as an RPC, so the statement text handed to the chokepoint is just the procedure name — no `EXEC`, no parameters. Under `WithScript` it now renders the real `EXEC` form (`scriptExecProc`, `procedure.go`): inputs as literals, output and in/out parameters as a `DECLARE`d variable followed by `OUTPUT`, typed from what the caller intends to read the value into.
- **`ScriptTable`'s `IncludeIfNotExists` emitted a script that could not parse.** The existence check opened a `BEGIN` block spanning the `CREATE TABLE`, its indexes, and its foreign keys — with `GO` separators inside it. `GO` is a client-side batch break, so the block was split across batches, leaving an unclosed `BEGIN` in the first and a bare `END` in the last. Each statement now carries its own single-statement guard, which is also what SSMS emits.
- **`ScriptTable` scripted a unique constraint as a `CREATE INDEX`**, leaving the constraint itself missing from the generated script. A unique constraint is backed by an index in `sys.indexes` but belongs to the table; it now scripts as the `ALTER TABLE ... ADD CONSTRAINT ... UNIQUE` it really is.
- **`ScriptTable` pasted an index's `type_desc` into the B-tree `CREATE INDEX` form**, producing DDL SQL Server rejects for anything that isn't a plain rowstore index. Clustered and nonclustered columnstore indexes now get their own grammar (no column list, and no `ASC`/`DESC` respectively), and XML/spatial indexes are emitted as a comment naming what was skipped rather than as a statement that cannot run.
- **`ScriptTable`'s existence checks used an unquoted two-part name** (`OBJECT_ID(N'schema.name')`), so a schema or table name containing a `.` resolved to the wrong object or to NULL. Both now go through `qualifiedName`.
- **`Table.FragmentationStats` and `Index.Fragmentation` passed an unquoted name to `OBJECT_ID`** for the same reason — and there the failure is silent and worse: a NULL `object_id` means "every object in the database" to `sys.dm_db_index_physical_stats`, so a table whose name contains a `.` returned plausible fragmentation numbers for the wrong tables instead of an error.
- **`SetDatabaseScopedConfig(..., forSecondary: true)` was a syntax error, always.** `FOR SECONDARY` precedes `SET` — `ALTER DATABASE SCOPED CONFIGURATION FOR SECONDARY SET MAXDOP = PRIMARY` — and the clause was being appended after the assignment instead, which made the `forSecondary` argument unusable outright. Statement building is now split into `buildScopedConfigStatement` so the clause order is asserted without a server.
- **`SetQueryStoreOptions` was rejected outright by SQL Server.** `STALE_QUERY_THRESHOLD_DAYS` is not a top-level `SET QUERY_STORE` option — it is only accepted inside `CLEANUP_POLICY = (...)` — and its presence failed the whole statement, taking every other Query Store option with it.
- **`BackupActionFiles` emitted `BACKUP FILES [db]`**, which is not T-SQL: there is no `FILES` backup verb, only a `BACKUP DATABASE` carrying `FILE =`/`FILEGROUP =` clauses. Both `BuildBackupStatement` and `BuildRestoreStatement` now render the real form, and `BuildRestoreStatement` also maps `BackupActionDifferential` down to `DATABASE` the way the backup side already did.
- **`Table.CheckWhereSyntax` discarded the error it exists to report.** It returned `rows.Close()` bare, so a predicate rejected by the server came back as the driver's own unwrapped error instead of gosmo's `check syntax for <table>` wrapping, unlike every other failure path in the method.

### Dependencies

No dependency changes.

## v0.0.6

### Added

- **SQL Server Agent alerts** (`agent_alert.go`, new): `Server.Alerts`/`AlertByName`/`CreateAlert` (+ `Context` variants) and the new `Alert` type, with a full write surface — `Enable`/`Disable`/`Drop`/`Rename`/`SetTrigger`/`SetDatabase`/`SetDelay`/`SetNotificationMessage`/`SetJobResponse`/`SetCategory` — plus operator notification links: `Alert.Notifications`, `Notify`, `RemoveNotify`. New supporting types: `CreateAlertRequest`, `AlertNotification`, `NotificationMethod` (msdb's Email/Pager/NetSend bitmask, with a `String` that renders e.g. `"Email, Pager"`) and its `NotifyMethodEmail`/`NotifyMethodPager`/`NotifyMethodNetSend` constants. `Alert.IsEventAlert` and `Server.EventAlerts`/`EventAlertsContext` narrow the list to plain SQL Server event alerts — the subset implementable without WMI or Windows performance counters, matching the exclusions in the README's "Features intentionally excluded". Classification reads `sysalerts.event_source`, not `wmi_query`/`wmi_namespace`: those two columns aren't present on every build (absent on Linux SQL Server, live-confirmed), so selecting them would fail the whole alert list.
- **SQL Server Agent operators** (`agent_operator.go`, new): `Server.Operators`/`OperatorByName`/`CreateOperator` (+ `Context`) and the `Operator` type with `Enable`/`Disable`/`Drop`/`Rename`/`SetEmailAddress`/`SetCategory`. `Operator.NotifyingAlerts` and `NotifyingJobs` are the "referenced by" direction — every alert and job configured to notify this operator (new `AlertNotificationRef`, `JobNotificationRef`). New `CreateOperatorRequest`.
- **SQL Server Agent shared schedules** (`agent_schedule.go`, new): `Server.Schedules`/`ScheduleByName`/`CreateSchedule` (+ `Context`) and the `Schedule` type with `Enable`/`Disable`/`Drop`/`Rename`/`SetOwner`/`SetFrequency`/`SetActiveRange`. `Schedule.Jobs` lists the jobs a shared schedule is attached to, and `Job.AttachSchedule`/`DetachSchedule`/`Schedules` manage that attachment without creating or deleting the schedule itself (unlike the pre-existing `Job.AddSchedule`, which creates one and attaches it in a single step). `Schedule.Description` renders the frequency and active-date range as the one-line English sentence SSMS's Schedule Properties dialog shows. New types and constants: `ScheduleFrequency`, `ScheduleFreqType` (`FreqOnce`/`FreqDaily`/`FreqWeekly`/`FreqMonthly`/`FreqMonthlyRelative`/`FreqAutoStart`/`FreqOnIdle`), `ScheduleSubdayType` (`SubdayOnce`/`SubdaySeconds`/`SubdayMinutes`/`SubdayHours`), `CreateScheduleRequest`, the `Weekday*` bitmask (for a `FreqWeekly` schedule's `FreqInterval`), and the `RelativeDay*`/`Relative*` values a `FreqMonthlyRelative` schedule uses instead.
- **SQL Server Agent categories** (`agent_category.go`, new): `Server.Categories(class)`/`CreateCategory`/`DeleteCategory` (+ `Context`), the `Category` type, and `CategoryClass` (`CategoryClassJob`/`CategoryClassAlert`/`CategoryClassOperator`) — the job/alert/operator category pickers in every Agent properties dialog. `sp_add_category`'s `@type` is derived per class rather than fixed: `LOCAL` for JOB, `NONE` for ALERT and OPERATOR, the only value those two accept ("The specified '@type' is invalid (valid values are: NONE)", live-verified). Clearing a category — `Alert.SetCategory("")`, `Operator.SetCategory("")` — sends the real `[Uncategorized]` category rather than an empty name, which `sp_update_alert`/`sp_update_operator` reject outright ("The specified '@category_name' does not exist"); jobs differ here, using `[Uncategorized (Local)]`.
- **Agent run state**: `Server.AgentInfo`/`AgentInfoContext` → new `AgentStatus` (running flag, status text, last startup time) from `sys.dm_server_services` (whose column is `last_startup_time`, not `startup_time`), so a caller can label SQL Server Agent as stopped rather than reporting an error when it isn't running.
- **Agent job administration** (`agent_job.go`): `Job.Rename`, `SetDescription`, `SetCategory`, `SetOwner`, `SetStartStep`, `SetDeleteLevel`, `SetEmailNotify` (+ `Context` for each) round out the job-properties write surface. New `NotifyLevel` type (`NotifyNever`/`NotifyOnSuccess`/`NotifyOnFailure`/`NotifyOnComplete`) and new `Job` fields `DeleteLevel`, `NotifyLevelEmail`, `NotifyEmailOperatorName`. `JobStep.Update` replaces a step's definition in place (`sp_update_jobstep`) and `JobStep.Delete` removes it; `JobStep` gained `Database`, `OnSuccessStepID`, `OnFailStepID`, `OutputFileName`, and the raw `Flags` bitmask, with `JobStepRequest` gaining the matching `OnSuccessStepID`/`OnFailStepID`/`OutputFileName`. `Server.JobHistory(limit)`/`JobHistoryContext` reads job-level history across every job (the pre-existing `Job.History` is per-job), and `JobHistoryEntry` gained `JobName` for it.
- **Server role administration** (`server.go`): `Server.ServerRoleByName` (principal detail — SID, create/modify dates — that the tree-listing `ServerRoles` leaves out), `ServerRoleMembers` (each member's name *and* principal type, vs. `ServerRoles`'s concatenated name list), `AddServerRoleMember`/`RemoveServerRoleMember`, and `ServerRole.Rename`/`ChangeOwner` (+ `Context` for each) — SSMS's Server Role Properties dialog. `ServerRole` gained `ID`, `Owner`, `SID`, `CreateDate`, `ModifyDate`.
- **Index administration and diagnostics** (`index.go`): `Index.SetOptions` (`ALTER INDEX ... SET`) and `SetLockOptions` (the lock-granularity subset only — SQL Server rejects `IGNORE_DUP_KEY` outright on an index backing a PRIMARY KEY or UNIQUE constraint, live-verified); `RebuildWithOptions` (fill factor, pad index, data compression — none of which is a plain `SET` option); `SetIncludedColumns`, which reissues a full `CREATE INDEX ... WITH (DROP_EXISTING = ON)` since changing the `INCLUDE` list isn't an `ALTER`; `Rename` (via `sp_rename` — also how a PRIMARY KEY or UNIQUE constraint gets renamed, its name being the backing index's); `UpdateStatistics`; `StorageInfo` → new `IndexStorageInfo`/`IndexAllocationUnit` (filegroup/partitioning plus the `IN_ROW_DATA`/`LOB_DATA`/`ROW_OVERFLOW_DATA` breakdown); and `Fragmentation`, the single-index analog of `Table.FragmentationStats`. `Index` gained `IsPadded`, `IgnoreDupKey`, `AllowRowLocks`, `AllowPageLocks`, `DataCompression`; `IndexFragmentation` gained `AvgPageSpaceUsedPct` (populated only in `SAMPLED`/`DETAILED` mode, matching the DMV).
- **Statistics detail** (`statistics.go`): `Statistic.Columns` (in stat-column order), and the three `DBCC SHOW_STATISTICS` result sets as first-class types — `Header` → `StatisticHeader`, `DensityVector` → `StatisticDensity`, `Histogram` → `StatisticHistogramStep` (+ `Context` variants) — SSMS's Statistics Properties > Details page. `Statistic` gained `NoRecompute`, `IsIncremental`, `ModificationCounter`.
- **Filtered-predicate helpers** (`table.go`): `Table.CountWhere(predicate)` counts the rows a filtered index or statistic's predicate would qualify (SSMS's "Estimate Rows"), and `Table.CheckWhereSyntax(predicate)` validates one without scanning any data ("Check Syntax"), both with `Context` variants.
- **`Server.CurrentLogin`/`CurrentLoginContext`** (`server.go`): the login the connection is actually authenticated as (`SUSER_NAME()`) — which for Windows/Entra auth differs from whatever was passed as `ConnectionOptions.User`, often empty for those methods.
- **`ConnectionOptions.ConnMaxIdleTime`** (`server.go`), defaulting to 5 minutes when zero: caps how long a pooled connection may sit idle before it's evicted rather than handed out again. Without it, a connection silently dropped while idle — by a firewall/NAT idle timeout, a load balancer, or the server closing a long-idle session — sits in the pool looking usable until something tries it and fails.
- **`Database.FileGroups`/`FileGroupsContext`** (`database_files.go`) now reports `FileGroup.IsReadOnly` and each member file's `IsPrimaryFile`/`FileGroupName` alongside the existing size/growth columns.
- **40 new `*Seq()` iterators** (`iter.go`), completing the `Foo`/`FooContext`/`FooSeq` trio for every collection method that was missing one: on `*Database` — `DatabaseRoleSeq`, `DatabaseScopedConfigSeq`, `DependencySeq`, `DependentSeq`, `ExtendedPropertySeq`, `FileGroupSeq`, `PermissionSeq`, `PermissionsForPrincipalSeq`, `RoleMemberSeq`, `SchemaPermissionSeq`, `SearchSeq`, `TablesBySchemaSeq`, `TriggerSeq`, `UserDefinedFunctionSeq`; on `*Server` — `ActiveSessionSeq`, `AlertSeq`, `BackupHistorySeq`, `CategorySeq`, `ConfigurationSeq`, `EventAlertSeq`, `JobHistorySeq`, `LinkedServerSeq`, `MailProfileSeq`, `OperatorSeq`, `ReadErrorLogSeq`, `ScheduleSeq`, `ServerRoleMemberSeq`, `ServerRoleSeq`; and `Alert.NotificationSeq`, `Operator.NotifyingAlertSeq`/`NotifyingJobSeq`, `Schedule.JobSeq`, `Job.HistorySeq`/`ScheduleSeq`/`StepSeq`, `Statistic.ColumnSeq`/`DensityVectorSeq`/`HistogramSeq`, `Table.CheckConstraintSeq`/`FragmentationStatsSeq`.
- **Nine missing `Context` twins** filled in, for methods that had shipped without one: `Login.Drop`, `Schema.Drop`, `User.Drop`, `User.AddToRole`, `User.RemoveFromRole`, `Index.Enable`, `Job.Enable`, `Job.Disable`, `Server.BackupHistory`.

### Changed

- **Server-scoped reads now retry transient connection failures.** `Server.query`/`queryRow`/`queryRowScan` are new internal chokepoints mirroring `Database.query`/`queryRow`, and roughly every server-level read in the package (`server.go`, `server_config.go`, `server_security.go`, `login.go`, `backup.go`, `agent_*.go`) now goes through them instead of calling `s.db.QueryContext`/`QueryRowContext` directly. Retry previously only covered `Database`-scoped reads.
- **`Database.queryRow` now takes a scan callback** — `queryRow(ctx, func(row *sql.Row) error, q, args...) error` — instead of returning `(*sql.Row, func(), error)` for the caller to scan later. `QueryRowContext` itself never returns an error; the failure only surfaces at `Scan` time, so a `Scan` that ran *after* the retry wrapper returned was never covered by it. This is internal, but it changes the shape of nearly every single-row read in the package (`scripter.go`, `query_store.go`, `table.go`, …).
- **`IsRetryable` recognizes more transient failures**: in addition to the driver's `RetryableError` and a wrapped `driver.ErrBadConn`, it now reports true for the raw connection-level failures the driver itself treats as fatal to a connection — a `net.Error`, a corrupted TDS stream (`mssql.StreamError`), a connection-severing `mssql.ServerError`, or `io.EOF`. Those surface unwrapped whenever the driver decided retrying the exact in-flight call wasn't safe; that restriction is about re-running the *same* call, not about whether the connection is salvageable, so a caller retrying its own idempotent operation on a fresh connection still is.
- **`ScriptCollector.Statements` is now guarded by a mutex.** Nothing stops a caller from reusing one `WithScript` context across write calls issued from several goroutines, which previously raced on the slice append.
- **Input validation on values that can't be parameterized.** New shape/allowlist checks reject unrecognized input before it reaches a DDL string: `validRecoveryModel`, `validDataType`, and `validBackupAction` (`types.go`); `validPartitionBoundary`, a literal-shape check for partition function boundary values (`partition.go`); `ALTER DATABASE SET QUERY_STORE`'s `OPERATION_MODE`/`QUERY_CAPTURE_MODE`/`SIZE_BASED_CLEANUP_MODE`/`WAIT_STATS_CAPTURE_MODE` keywords (`query_store.go`); and `Index.RebuildWithOptions`'s `dataCompression` argument (`index.go`).
- **`database.go` split by object family**, matching the one-file-per-family convention: views moved to `view.go`, stored procedures to `procedure.go`, user-defined functions to `function.go`, database roles and role membership to `database_role.go`, and filegroup listing to `database_files.go` alongside the file methods already there. No API change.
- `Alert`/`Operator`/`Schedule` reads share `scanAlert`/`scanOperator`/`scanSchedule` helpers so the list and single-item queries can't drift apart.

### Fixed

- **`Database.query` leaked a pooled connection on every call.** It acquired a dedicated `*sql.Conn` (needed to run `USE` before the query) and returned the bare `*sql.Rows`, on the assumption that closing the rows would release the connection — it doesn't: `*sql.Rows.Close` only frees the query's own resources, and the `*sql.Conn` stays checked out until *its* `Close` runs, which nothing did. Every rows-returning `Database` read permanently consumed one pool slot: an application that set `ConnectionOptions.MaxOpenConns` wedged completely after that many reads, every later call blocking forever waiting for a connection that could never come back, and one that left it unlimited grew its connection count without bound instead. `query` now returns a `*dbRows` wrapper whose `Close` closes the rows *and* the connection.
- **`Database.queryRow`'s retry never covered the failure it existed for** — see the signature change above.
- **Server-scope `GRANT`/`DENY`/`REVOKE` silently did nothing outside a `master` session.** SQL Server rejects permission changes at server scope unless the session's current database is `master` ("Permissions at the server scope can only be granted when the current database is master") — a real engine restriction, live-verified, so `Server.GrantServerPermission` and its `Deny`/`Revoke` siblings only worked from a connection that happened to be in `master`. Each statement now carries a `USE master` prefix in the same batch (`server_security.go`).
- **`CreateJob` created jobs SQL Server Agent then refused to start.** A job that isn't enlisted on a target server via `sp_add_jobserver` fails at `sp_start_job` ("does not have a target server"); `CreateJobContext` now enlists it on `(local)` as part of creation.
- **A job's `NextRunDate` reported the year 1900 instead of "never".** The query coalesced a NULL `next_scheduled_run_date` to the `'19000101'` sentinel; it now scans through `sql.NullTime` and leaves `NextRunDate` the zero `time.Time`.
- **`Job.JobID` came back corrupted.** `sysjobs.job_id` is a `uniqueidentifier`, and scanning it straight into a `string` yields the raw 16 bytes rather than the GUID text; the query now selects `CONVERT(varchar(36), j.job_id)`.
- **Partition boundary values were spliced into DDL unvalidated** (`partition.go`) — `CREATE PARTITION FUNCTION ... FOR VALUES`, `SPLIT RANGE`, and `MERGE RANGE` take literals that can't be parameterized, so each value is now checked against the shape of a well-formed SQL Server literal (signed integer/decimal, hex, a properly escaped quoted string/date, or `NULL`) before use.
- **`Sequence.NextValue` ran through the retried read path**, but `NEXT VALUE FOR` advances the sequence — a write, not an idempotent read, and re-running it on a transient failure consumes an extra value. It now uses `withConn`, which doesn't retry the caller's statement.
- **`Database.EstimatedPlan`/`ActualPlan`'s cleanup used `context.Background()`**, which can never time out, so an unresponsive connection could block the deferred `SET SHOWPLAN_XML OFF`/`SET STATISTICS XML OFF` forever. Cleanup now runs on `context.WithTimeout(context.WithoutCancel(ctx), 5s)` — still runs when the caller's context is already canceled, but bounded.
- `Login.Drop`, `Schema.Drop`, and `User.Drop` ignored any `WithScript` collector or cancellation because they delegated to the `Server`/`Database`-level method with a fresh `context.Background()`; each now routes through its own `DropContext`.
- `formatColumnType` (`table.go`) documents that it trusts `col.DataType` — callers validate via `validDataType` first — replacing a stale comment claiming it was the package's single canonical implementation (`ColumnTypeString` in `scripter.go` is its `*Column` counterpart).

### Dependencies

No dependency changes — `go.mod` and `go.sum` are byte-for-byte identical to `v0.0.5`.

## v0.0.5

### Added

- **Database catalog snapshot** (`catalog.go`): `Database.Catalog`/`CatalogContext` bulk-loads every user table/view and its columns in two queries instead of one object at a time — for callers like a SQL editor's autocomplete that need to inventory a whole database up front. `Database.SystemCatalog`/`SystemCatalogContext` does the same for the built-in `sys` schema, reading `sys.all_objects`/`sys.all_columns` (unlike `sys.objects`/`sys.columns`, which despite the generic names never surface `is_ms_shipped` rows). New types: `Catalog`, `CatalogObject`, `CatalogColumn`, `CatalogObjectType` (`CatalogTable`/`CatalogView`).
- **System object folders** (`database.go`): `Database.SystemViews`/`SystemStoredProcedures`/`SystemFunctions` (+ `Context` variants) list the shipped `sys.*` views/procs/functions, same `all_*`-view reasoning as `SystemCatalog` — backs Object Explorer's System Views/Procedures/Functions folders.
- **Query Store** (`query_store.go`): `Database.QueryStore`/`QueryStoreContext` reads `sys.database_query_store_options` into `QueryStoreInfo`; `SetQueryStoreOptions`/Context turns it on (`QueryStoreOptions`) or off via `ALTER DATABASE ... SET QUERY_STORE`; `FlushQueryStore`/Context and `ClearQueryStore`/Context — SSMS's Database Properties > Query Store page.
- **Database Scoped Configuration** (`database_scoped_config.go`): `Database.DatabaseScopedConfigs`/Context reads `sys.database_scoped_configurations` (`DatabaseScopedConfig`; boolean options render as `"0"`/`"1"` text, not `"OFF"`/`"ON"` — verified live); `SetDatabaseScopedConfig`/Context issues `ALTER DATABASE SCOPED CONFIGURATION SET name = value [FOR SECONDARY]`, validated by a new `isSimpleIdentifier` token-shape check (an allowlist would go stale — SQL Server adds new scoped-config options every release) — SSMS's Database Properties > Database Scoped Configuration page.
- **Permissions for a principal, and schema-scoped permissions** (`security.go`): `Database.PermissionsForPrincipal`/Context (new `PrincipalSecurable` type) reports every securable one principal holds a grant on, across database/schema/table/view scope — the inverse of the existing securable-centric `Permissions`; excludes stored-proc/function securables for now. `SchemaPermissions`/Context and `GrantSchemaPermission`/`DenySchemaPermission`/`RevokeSchemaPermission` (+ Context) add GRANT/DENY/REVOKE at schema scope, backed by a new allowlist that includes `EXECUTE` (schema-only, verified live) alongside the object-level set — SSMS's Schema Properties > Permissions and Database Role Properties > Securables pages. `PermissionEntry` gained a `Grantor` field, populated by both.
- **Permission-name catalogs for pickers**: `ObjectPermissionNames()`, `SchemaPermissionNames()`, `DatabasePermissionNames()` (`security.go`) and `ServerPermissionNames()` (`server_security.go`) return every valid permission name at that scope, sorted — for building a Permissions-page dropdown. New `ObjectPermission` constants: `PermAlter`, `PermReferences`, `PermTakeOwnership`, `PermViewChangeTracking`.
- **Backup/restore diagnostics** (`backup.go`): `Server.VerifyBackup`/Context (`RESTORE VERIFYONLY`), `BackupHeaders`/Context (`RESTORE HEADERONLY` → new `BackupHeader`), `BackupFileList`/Context (`RESTORE FILELISTONLY` → new `BackupFile`) — SSMS's Restore Database dialog's backup-set/file picker. Standalone `BuildRestoreStatement(opts) (string, error)` joins the existing `BuildBackupStatement` as a side-effect-free statement builder. **Differential backups**: new `BackupActionDifferential` constant (`BuildBackupStatement` now emits `WITH DIFFERENTIAL`; `BackupHistoryContext` now maps `sys.backupset.type = 'I'` to it). `RestoreOptions.Progress func(pct int, message string)` — restore gets the same live progress-notice callback backup already had; `Stats` defaults to 10 when `Progress` is set and `Stats` is left at 0.
- **Disk volumes and processor info** (`server_config.go`): `Server.DiskVolumes`/Context → `DiskVolumeInfo` (mount point, volume name, sample file path, total/available MB) from `sys.dm_os_volume_stats`. `Server.ProcessorInfo`/Context → `ProcessorInfo` (CPU count, hyperthread ratio, NUMA node count, per-CPU NUMA map) from `sys.dm_os_sys_info`/`sys.dm_os_schedulers` — SSMS's Server Properties > Processors page.
- **Lightweight `Server.Database`/`Server.Login` handles** (`server.go`): return a no-I/O handle (name only) for issuing further calls against an object the caller already knows exists — needed because a `WithScript`-scripted `CreateDatabase`/`CreateLogin` has no real row to look up afterward.
- **Database/role/user single-item lookups and administration** (`database.go`, `schema_user.go`): `UserByName`/Context (includes `SID` and the matching server `LoginName`/`LoginDisabled` — omitted from the tree-listing `Users`); `RoleByName`/Context (`SID`, `CreateDate`, `ModifyDate` — new `DatabaseRole` fields); `DatabaseRole.Rename`/`ChangeOwner` (+ Context); `RoleMembers`/Context (new `RoleMember` type: name + principal type, vs. `DatabaseRole.Members`'s name-only list); `SetUserAccess`/Context (`MULTI_USER`/`SINGLE_USER`/`RESTRICTED_USER` — SSMS Database Properties > Options "Restrict access"); `SetOffline`/`SetOnline` (+ Context — Object Explorer "Take/Bring Database Offline/Online"); `User.Rename`/`SetDefaultSchema`/`SetLogin` (+ Context); `Schema.ObjectCount`/Context (SSMS's Owned Schemas "Object count", loaded lazily).
- **CREATE DATABASE file placement**: `CreateDatabaseOptions.PrimaryFile`/`LogFile *DatabaseFileSpec` render `CREATE DATABASE ... ON PRIMARY (...) LOG ON (...)` — previously `CreateDatabase` could only set a collation and always took the server's default file path/size.
- **Table diagnostics** (`table.go`, `partition.go`): `Table.Detail`/Context → new `TableDetail` (schema owner, lock escalation, ANSI_NULLS, replication/CDC flags, temporal type, memory-optimized durability, ledger type, PK name, data space) — SSMS Table Properties > General "Object details". `Table.SpaceUsed`/Context → new `TableSpaceInfo` (Reserved/Data/Index/LOB/Unused KB, filegroup), mirroring `sp_spaceused` — SSMS Table Properties > Storage page.
- **Server/database info**: `ServerInfo.IsSingleUser`/`EngineEdition` (raw `SERVERPROPERTY('EngineEdition')`); `DatabaseOptions.IsEncrypted` (TDE status); `SpaceInfo.AvailLogMB` (the log-file counterpart of the existing `UnallocatedMB`); `FileGroup.IsReadOnly`; `LoginDetails.BadPasswordTime`; `CompatLevel2025`.
- **`ColumnTypeString(col *Column) string`** (`scripter.go`): the previously-unexported `scriptColType` is now exported, for rendering a column's T-SQL type outside of scripting (e.g. a Table Properties > Columns grid).
- **14 new `*Seq()` iterators** (`iter.go`): `DiskVolumeSeq`, `BackupHeaderSeq`, `BackupFileSeq`, `SystemViewSeq`, `SystemStoredProcedureSeq`, `SystemFunctionSeq`, `SynonymSeq`, `PartitionFunctionSeq`, `PartitionSchemeSeq`, `DatabaseExtendedPropertySeq`, `ColumnMasterKeySeq`, `ColumnEncryptionKeySeq`, `SecurityPolicySeq`, `PartitionSeq` (on `*Table`).
- **`Context` variants added throughout**, closing the last gaps in the `Foo`/`FooContext` pairing convention: every previously context-less write/read method in `security.go` (column master/encryption keys, security policies), `partition.go` (partition functions/schemes, split/merge/drop), `sequence_synonym.go` (sequence/synonym CRUD, `NextValue`), and `extended_properties.go` (`DatabaseExtendedPropertiesContext`/`ExtendedPropertiesContext`).
- `version/version.go`: `Version` is now resolved automatically too, the same way `Commit`/`Date` already were — from `-ldflags -X`, then `debug.BuildInfo` (the main module's own version when gosmo is built standalone, or the consuming module's pinned version when gosmo is embedded as a dependency), and only then the literal `"(devel)"` default. No more hand-edited version string to remember to bump on each release.

### Changed

- **Password handling no longer sends `HASHED` (bug fix).** `CreateLogin`/`ChangePassword`/`ChangePasswordWithOptions` previously encoded the password as a UTF-16LE hex literal sent as `WITH PASSWORD = 0x... HASHED` — `HASHED` tells SQL Server the value is already one of its own password-hash formats, so passing a hex encoding of cleartext under it either failed outright or silently created a login nothing could ever authenticate as. Passwords are now quoted as an `N'...'` string literal via the new `nStringLiteral` helper (same escaping every other string literal in the package uses); `passwordHexLiteral` is gone.
- **`MUST_CHANGE`/`UNLOCK` no longer produce invalid SQL (bug fix).** They're password-clause modifiers that must follow `PASSWORD = '...'` space-separated, not comma-separated `<set_option>` items — the old comma-joined form (`PASSWORD = '...', UNLOCK`) was rejected by SQL Server outright ("Incorrect syntax near 'UNLOCK'"). `MUST_CHANGE` now also adds `CHECK_EXPIRATION = ON`, which SQL Server requires alongside it.
- **`AgentJob`/`JobByName`'s last-run and running-state fields now report real values (bug fix).** `LastRunOutcome`/`LastRunDuration` previously read from `msdb.dbo.sysjobactivity`, which doesn't carry them for a completed run, so they silently stayed at their `ISNULL` defaults; they now read from `msdb.dbo.sysjobservers`. `JobState`'s "is running" flag previously read a `sysjobactivity.job_state` column that doesn't exist (`ISNULL` again always won), and is now computed from `start_execution_date`/`stop_execution_date`. Any caller/UI rendering these fields will show different (correct) data after upgrading.
- `sql.ErrNoRows` comparisons across `login.go`, `server.go`, `server_config.go`, `database.go`, `database_options.go`, `agent_job.go`, `change_tracking.go`, and `scripter.go` now use `errors.Is` instead of `==`, so a wrapped not-found error is still recognized.

### Fixed

- **`CreateColumnMasterKey`'s key name was interpolated unquoted** into `CREATE COLUMN MASTER KEY %s WITH (...)` — a name containing `]`, whitespace, or a reserved word could produce broken or unintended SQL. Now quoted via `quoteIdent`, like every other identifier in the package.
- **`CreatePartitionScheme`'s filegroup names were hand-wrapped as `"[%s]"`** with no escaping of an embedded `]`; now uses `quoteIdent`.
- **Sequence/synonym schema-qualified names were hand-built as `"[%s].[%s]"`** with no escaping, across `Create`/`Drop`/`Restart`/`NextValue` (Sequence) and `Create`/`Drop` (Synonym); now built via the shared `qualifiedName` helper.
- **`Sequence.NextValue` silently discarded a failed query** (`row, _, _ := ...`) and proceeded to scan it anyway; the error is now checked and wrapped.
- **Object-level `GrantPermission`/`DenyPermission`/`RevokePermission` had no permission-name validation.** A new `objectPermissionNames` allowlist (mirroring the database-scoped variant's, which already validated) closes the gap.
- **`databasePermissionNames` dropped `"ADMINISTER DATABASE BULK OPERATIONS"`**, verified live to be rejected at database scope ("not supported... use the server level 'ADMINISTER BULK OPERATIONS' permission", which `serverPermissionNames` already lists) — previously accepted client-side only to fail server-side with a confusing error.
- **`ActiveSessionsContext` could fail to scan a background/system session** with a `NULL` `login_name`/`host_name`/`program_name`; those columns are now `ISNULL`-coalesced.
- **The package doc comment said `Package smo`**, not `Package gosmo` — a real `go doc`-visible mismatch with the actual `package gosmo` clause, now corrected.
- `executionplan.go`: one error message was missing the `"gosmo: "` prefix every other error in the package uses.

### Dependencies

No dependency version changes — `go.mod` only gained a `toolchain go1.26.5` directive; `go.sum` is unchanged.

## v0.0.4

### Added

- **Bulk copy** (`bulkcopy.go`): `Database.BulkInsert`/`BulkInsertContext`
  stream rows into a table over the TDS bulk-copy protocol — the same
  fast path `bcp` and SSMS's "Import Data" use. `BulkCopy`/`BulkOptions`
  describe the destination and `WITH` tuning (constraints, triggers,
  nulls, table lock, batch size, sort order); `SliceRows` adapts an
  in-memory `[][]any` to the `iter.Seq2[[]any, error]` the loader
  consumes, for callers that already hold every row in memory.
- **Stored-procedure execution** (`procedure.go`): `Database.ExecProc`/
  `ExecProcContext` run a procedure as an RPC, so `OUTPUT` parameters and
  the return status come back to the caller. `In`/`Out`/`InOut` build
  `ProcParam` values; `ProcResult.ReturnStatus` carries the status code.
- **Structured SQL errors** (`errors.go`): `AsSQLError` unwraps a driver
  error into `SQLError` (number, class, state, originating
  server/procedure/line, and the full `All` list for a batch that raised
  more than one), with `Header()`/`Error()`/`IsError()` for SSMS-style
  formatting and severity checks — without callers needing to import the
  underlying driver package.
- **Execution plans** (`executionplan.go`): `Database.EstimatedPlan`
  (`SET SHOWPLAN_XML`, statement not run) and `Database.ActualPlan`
  (`SET STATISTICS XML`, statement runs) return the Showplan XML SSMS's
  graphical plan view parses.
- **Object dependencies** (`dependency.go`): `Database.Dependencies`
  (what an object references) and `Database.Dependents` (what references
  it), from `sys.sql_expression_dependencies`.
- **Object search** (`search.go`): `Database.Search(pattern)` finds
  tables/views/procs/functions/triggers by name, matching SSMS's Object
  Explorer Details search box.
- **Object-level and database-scoped permissions** (`security.go`):
  `Database.Permissions`/`GrantPermission`/`DenyPermission`/
  `RevokePermission` for object-level GRANT/DENY/REVOKE, and
  `Database.DatabasePermissions`/`GrantDatabasePermission`/
  `DenyDatabasePermission`/`RevokeDatabasePermission` for database-scoped
  ones (CONNECT, CREATE TABLE, ...). Permission names are allowlisted,
  not interpolated, since GRANT/DENY/REVOKE can't parameterize them.
- **Server security, permissions, and credentials** (`server_security.go`):
  `Server.SecurityInfo` (authentication mode), `Server.ServerPermissions`/
  `GrantServerPermission`/`DenyServerPermission`/`RevokeServerPermission`,
  and `Server.Credentials`.
- **Server memory and languages** (`server_config.go`): `Server.MemoryStats`
  (live figures from `sys.dm_os_sys_memory`/`sys.dm_os_performance_counters`
  — SSMS's Server Properties > Memory "Current values") and
  `Server.Languages` (from `sys.syslanguages`).
- **`Server.CurrentDatabase`/`CurrentDatabaseContext`**: returns the
  database the pooled connection is currently in.
- **`Server.LoginByName`/`LoginByNameContext`**: single-login lookup,
  alongside the existing bulk `Logins()`.
- **Database files and filegroups** (`database_files.go`):
  `Database.Files` lists every file including the log (unlike
  `FileGroups`, which only sees filegroup members); `AddFile`/`AlterFile`/
  `RemoveFile` and `AddFileGroup`/`RemoveFileGroup`/`SetDefaultFileGroup`/
  `SetFileGroupReadOnly` manage them — SSMS's Database Properties > Files
  page.
- **Database options** (`database_options.go`): `Database.Options` reads
  the `ALTER DATABASE SET` options and related flags (owner, page verify,
  user access, containment, ANSI/ARITHABORT settings, ...) from
  `sys.databases`; `SetDatabaseOption` changes one via an allowlisted
  option name; `SetOwner` transfers ownership — SSMS's Database
  Properties > Options page.
- **Change tracking** (`change_tracking.go`): `Database.ChangeTracking`/
  `SetChangeTracking` for database-level change tracking, and
  `Database.TableChangeTracking`/`SetTableChangeTracking` per table —
  SSMS's Database Properties > Change Tracking page.
- **`Database.IsSystem()`**: reports whether a database is one of the
  four built-in system databases (by `database_id`, not name).
- **`SpaceInfo.UnallocatedMB`**: free space within already-allocated data
  files (SSMS's "Space available"), alongside the existing space fields.
- **Kerberos support** (`kerberos.go`): `AuthWindows` now authenticates
  via Kerberos on every non-Windows platform (previously effectively
  unsupported cross-platform), using the pure-Go `gokrb5` client.
  `ConnectionOptions.Kerberos` (`KerberosOptions`) configures a config
  file, credential cache, keytab, realm, or DNS/UDP tuning; the zero
  value uses the ambient `kinit` cache. `ConnectionOptions.ServerSPN`
  overrides the derived SPN when needed.
- **`ConnectionOptions.AccessTokenProvider`**: a per-connection callback
  that mints a fresh bearer token for each new pooled connection, so
  tokens that expire mid-session (Entra tokens, ~1 hour) are refreshed
  automatically instead of embedded once and going stale. Takes
  precedence over `AccessToken` and `Auth`.
- **`ConnectionOptions.SessionInitSQL`**: T-SQL run on every pooled
  connection right after reset, before the first query — the equivalent
  of SSMS's Query Execution `SET` options.
- **`ParseServerAddress(server)`**: parses every address form SSMS's own
  "Server name" field accepts (`host`, `host:port`, `host,port`,
  `host\instance`, `host\instance,port`) into `(host, instance, port)`.
  Named-instance addresses (`host\instance`) now connect correctly —
  previously a literal backslash would have been mishandled in the DSN.
- **`QuoteName`/`QuoteLiteral`** (`quoting.go`): T-SQL identifier and
  string-literal quoting backed by the driver's own `TSQLQuoter`, shared
  by gosmo's internal escaping and available to callers building their
  own DDL.
- **`IsRetryable(err)`** (`retry.go`): reports whether an error is a
  driver-retryable failure or a dropped pooled connection. `Database.query`
  and `Database.queryRow` now retry transient failures automatically (3
  attempts, linear backoff) since reads are idempotent; `IsRetryable` is
  exported for callers making the same decision about their own
  statements.
- **`WithScript`/`ScriptCollector`** (`script.go`): `WithScript(ctx)`
  returns a context that causes every write funneled through
  `Server.execContext`/`Database.exec` to append its statement to
  `ScriptCollector.Statements` instead of executing — a dry-run/"generate
  script" mode covering the whole write API, not an allowlisted subset.
  Read methods are unaffected.
- **`Database.SetExtendedProperty`/`SetExtendedPropertyContext`**:
  explicit update-only variant of extended properties (`sp_updateextendedproperty`),
  restoring the update path removed from `AddExtendedProperty` (see
  Changed, below).
- **`Table.Triggers`/`TriggersContext`**: per-table trigger listing,
  alongside the existing database-wide `Database.Triggers`.
- **`Column.IsPrimaryKey`**: new field on `Table.Columns()` results.
- **`Login.Details`/`DetailsContext`**: `LoginDetails` — locked/expired/
  must-change-password/policy-checked flags, password-last-set, best-effort
  last login, bad password count, default language, mapped credential, and
  server CONNECT SQL state — SSMS's Login Properties > Status page.
- **`Login.Rename`/`RenameContext`**: renames a login (`ALTER LOGIN ...
  WITH NAME =`), updating `Login.Name` in place on success.
- **`Login.SetDefaultDatabase`/`SetDefaultLanguage`** (+ `Context` variants).
- **`Login.SetPasswordPolicy`/`SetPasswordPolicyContext`**: toggles
  `CHECK_POLICY`/`CHECK_EXPIRATION`.
- **`Login.ChangePasswordWithOptions`/`...Context`**: adds `MUST_CHANGE`/
  `UNLOCK` support beyond the existing `ChangePassword`.
- **`Login.MapCredential`/`UnmapCredential`** (+ `Context` variants).
- **`Login.UserMappings`/`UserMappingsContext`**: every database a login
  maps to, with default schema and role membership.
- **`Login.MapToDatabase`/`UnmapFromDatabase`** (+ `Context` variants):
  map/unmap a login to a database user in one call.
- New `*Seq()` iterators in `iter.go` for every collection added above:
  `ServerPermissionSeq`, `CredentialSeq`, `LanguageSeq`,
  `DatabasePermissionSeq`, `FileSeq`, `TableChangeTrackingSeq`,
  `UserMappingSeq`, `TriggerSeq` (on `*Table`).

### Changed

- **`Database.AddExtendedProperty` no longer upserts (breaking).**
  Previously it fell back to `sp_updateextendedproperty` if the property
  already existed; it now only calls `sp_addextendedproperty` and fails
  if the property is already set at that level. Callers that relied on
  the old upsert behavior should switch to the new
  `SetExtendedProperty`/`SetExtendedPropertyContext`.
- **`AuthWindows` on non-Windows platforms now actively attempts Kerberos
  authentication**, rather than being an effectively unsupported/no-op
  path. Existing non-Windows callers passing `AuthWindows` will hit this
  new code path; see the Kerberos section in the README's Authentication
  docs.
- `ConnectContext` now builds a driver `*mssql.Connector` via the new
  `buildConnector` and opens the pool with `sql.OpenDB`, instead of
  `sql.Open(driverName, dsn)` — what makes `AccessTokenProvider` and
  `SessionInitSQL` possible. No caller-visible signature change.
- Every write method across the package (`Server`, `Database`, `Login`,
  `AgentJob`, ...) now funnels through one of two chokepoints
  (`Server.execContext`, `Database.exec`) so `WithScript` can intercept
  it; no signature changes.
- `Database.query`/`queryRow` now retry transient failures automatically
  (see `IsRetryable`, above).
- `version/version.go`: `Commit`/`Date` are now populated automatically
  at `init()` time — from the Go toolchain's VCS stamp when gosmo is the
  main module, or decoded from gosmo's own pseudo-version string when
  it's embedded as a dependency (e.g. in gossms) — instead of staying
  `"unknown"` without explicit `-ldflags`. `-ldflags -X` overrides still
  work.

### Fixed

- `Server.BackupHistoryContext`: an unnamed backup set (NULL `name` in
  `sys.backupset`) no longer fails the scan — the column is coalesced to
  `""`.
- Named-instance server addresses (`host\instance[,port]`) now produce a
  correct DSN; previously the literal backslash could be mishandled by
  the URL-based DSN builder.

### Dependencies

- `github.com/microsoft/go-mssqldb` upgraded `v1.7.2` → `v1.10.0`.
- `github.com/golang-sql/sqlexp` promoted from indirect to direct
  (used by `backup.go` for BACKUP/RESTORE progress notices).
- New indirect dependency `github.com/jcmturner/gokrb5/v8` (and the rest
  of the `jcmturner/*` family) — the pure-Go Kerberos client backing
  `kerberos.go`.
- Routine indirect bumps pulled in by the go-mssqldb upgrade: the Azure
  SDK (`azcore`, `azidentity`) and MSAL packages, plus `golang.org/x/crypto`
  (→ `v0.54.0`), `golang.org/x/net` (→ `v0.57.0`), `golang.org/x/sys`
  (→ `v0.47.0`), and `golang.org/x/text` (→ `v0.40.0`).
