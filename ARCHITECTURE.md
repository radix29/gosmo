# gosmo architecture

The whole API surface of gosmo, as class diagrams and as a feature map, plus
the pieces a caller has to understand to use it: how versions are gated, what
the errors mean, how every authentication method is configured, and how a
`Database`-scoped call reaches the server.

[`README.md`](README.md) is the short version — what the library is and how to
start. This document is the reference. `RELEASE.md` carries the current
release and `CHANGELOG.md` the history.

**Contents**

- [Version gating](#version-gating) — how a column or statement newer than the
  floor is handled, and how each gate is pinned.
- [Architecture](#architecture) — the master map, and the twenty-eight Mermaid
  class diagrams in [`diagram/`](diagram/) that cover every type gosmo
  exports.
- [Feature map](#feature-map) — SMO's names against gosmo's, family by family,
  with the usage notes for each.
- [Errors](#errors) — the sentinel errors and what they distinguish.
- [Authentication](#authentication) — every `AuthMethod`, Entra credential
  caching, Kerberos, and the connection-string surface.
- [Connection helpers](#connection-helpers-internal) — why a `Database` call
  pins a connection and a `Server` call does not.
- [Security](#security) — what is escaped, what is allowlisted, and what owns
  a connection.
- [Maintaining this document](#maintaining-this-document) — the rules the
  class map has to be edited under.

---

## Version gating

gosmo supports **SQL Server 2016 SP1 (13.0.4001) and later** — see
[`README.md`](README.md#supported-sql-server-versions) for why the floor is
SP1 rather than RTM, and for how Azure SQL Managed Instance is placed.

Columns and syntax added after the floor are gated rather than assumed —
`colSince` substitutes a typed literal for a column the instance lacks, so
a caller gets a zero value instead of a failed read, and a statement an
older parser rejects is refused before it is sent (see
`Database.EnclaveComputationsSupported`, `QueryStore.WaitStatsSupported`),
wrapping `ErrUnsupportedVersion`. An instance whose version was never read
is treated as newest.

Every gate is pinned three ways, because a wrong one is invisible on the
instance it was written against: `testdata/version_gates/*.sql` holds each
gated `SELECT` list rendered at majors 13 through 17 (regenerate with
`go test -run TestGatedQueries -updategolden`, then read the diff — regenerating is
not review), a hand-written inventory is kept in step with the call sites,
and the live-instance sweep asks a real server whether each gate decided
correctly for its own major.

---

## Architecture

The class map is **twenty-nine Mermaid diagrams in [`diagram/`](diagram/)** — the
master map below, and twenty-eight class diagrams, one per group of types. It is
one map, not twenty-nine: an edge that crosses files is drawn in the file that
defines the class it points *into*, where the other end shows up as a bare
box (`Server --> AvailabilityGroup` lives in
[`16-availability-groups.mmd`](diagram/16-availability-groups.mmd)).

Only the master map is inlined here. A Markdown preview renders a fenced
diagram and not a linked file, so open a `.mmd` in a Mermaid-aware editor, or
paste it into [mermaid.live](https://mermaid.live), to see it drawn. Each
file is a standalone `classDiagram` and renders on its own.

Every type with a parent carries a `Server()` or `Database()` back-pointer;
a class shows it as the `-server`/`-db` field, the accessor, or both.

### The map at a glance

Which diagram holds what, and the links that cross between them. Every arrow
stands for edges drawn in the diagram it points at. Each node is one file in
[`diagram/`](diagram/), numbered the same way, and clicking it opens that
file where the renderer allows it.

```mermaid
flowchart TB
    subgraph A0["Connecting and the Server object"]
        direction TB
        N01["01 · Connection options"]
        N02["02 · The Server object"]
        N03["03 · Server info and authentication"]
    end
    subgraph A1["Server security, credentials, and logins"]
        direction TB
        N04["04 · Server security, credentials, and logins"]
    end
    subgraph A2["The Database handle"]
        direction TB
        N05["05 · The Database handle"]
        N06["06 · Database snapshots"]
    end
    subgraph A3["Connection internals, errors, and capabilities"]
        direction TB
        N07["07 · Connection internals, errors, and capabilities"]
    end
    subgraph A4["A database: files, options, catalog, and permissions"]
        direction TB
        N08["08 · Files, options, and catalog"]
        N09["09 · Filters, permissions, and execution"]
        N27["27 · Query Store"]
    end
    subgraph A5["Tables, their children, and the object families"]
        direction TB
        N10["10 · Tables, columns, and indexes"]
        N11["11 · Keys, statistics, table kinds, and types"]
        N12["12 · Programmability, external resources, and the scripters"]
        N13["13 · Script options and the database object families"]
        N20["20 · Service Broker"]
    end
    subgraph A6["Backup, restore, and SQL Server Agent"]
        direction TB
        N14["14 · Backup, restore, and Agent jobs"]
        N15["15 · Agent alerts, operators, and schedules"]
    end
    subgraph A7["High availability and instance-level services"]
        direction TB
        N16["16 · Always On availability groups"]
        N17["17 · Endpoints, audits, and audit specifications"]
        N18["18 · Database triggers, keys, certificates, and the error log"]
        N21["21 · The master key, module signatures, and EKM keys"]
        N22["22 · Resource Governor"]
        N23["23 · Database Mail"]
        N28["28 · Policy Management"]
        N29["29 · Integration Services catalog"]
        N30["30 · Integration Services projects and runs"]
        N24["24 · Extended Events"]
        N25["25 · Replication"]
        N26["26 · Full-Text Search"]
    end
    subgraph A8["Azure instance resources"]
        direction TB
        N19["19 · Azure instance resources"]
    end

    N02 -- "owns logins, credentials, security info" --> N04
    N02 -- "owns databases and snapshots" --> N05
    N02 -- "reads through ServerQuery and withRetry" --> N07
    N02 -- "owns backup devices and Agent jobs" --> N14
    N02 -- "owns availability groups" --> N16
    N02 -- "owns endpoints and server audits" --> N17
    N02 -- "exposes the Azure instance views" --> N19
    N02 -- "owns the Resource Governor configuration" --> N22
    N02 -- "exposes the Database Mail facet" --> N23
    N02 -- "exposes the Policy Management facet" --> N28
    N02 -- "exposes the Integration Services facet" --> N29
    N29 -- "folders own projects, the facet lists runs" --> N30
    N02 -- "exposes the Extended Events facet" --> N24
    N02 -- "reads the replication configuration" --> N25
    N02 -- "reads the full-text component" --> N26
    N05 -- "writes through withConn, captured by ScriptCollector" --> N07
    N05 -- "has files, options, catalog" --> N08
    N05 -- "exposes the Query Store facet" --> N27
    N05 -- "exposes database-scoped Extended Events" --> N24
    N05 -- "filters listings and answers permissions" --> N09
    N05 -- "contains tables and indexes" --> N10
    N05 -- "contains the object families" --> N13
    N05 -- "owns the Service Broker families" --> N20
    N05 -- "owns database audit specifications" --> N17
    N05 -- "owns the master key and module signatures" --> N21
    N05 -- "exposes its own Azure resource views" --> N19
    N05 -- "holds publications and local subscriptions" --> N25
    N05 -- "holds full-text catalogs, stoplists and indexes" --> N26
    click N01 href "diagram/01-connection-options.mmd"
    click N02 href "diagram/02-server.mmd"
    click N03 href "diagram/03-server-info-and-authentication.mmd"
    click N04 href "diagram/04-server-security-and-logins.mmd"
    click N05 href "diagram/05-database-handle.mmd"
    click N06 href "diagram/06-database-snapshots.mmd"
    click N07 href "diagram/07-connection-internals.mmd"
    click N08 href "diagram/08-database-files-and-catalog.mmd"
    click N09 href "diagram/09-database-filters-and-permissions.mmd"
    click N10 href "diagram/10-tables-and-indexes.mmd"
    click N11 href "diagram/11-statistics-and-table-kinds.mmd"
    click N12 href "diagram/12-programmability-and-external.mmd"
    click N13 href "diagram/13-script-options-and-objects.mmd"
    click N14 href "diagram/14-backup-restore-and-jobs.mmd"
    click N15 href "diagram/15-agent-alerts-and-schedules.mmd"
    click N16 href "diagram/16-availability-groups.mmd"
    click N17 href "diagram/17-endpoints-and-audits.mmd"
    click N18 href "diagram/18-triggers-keys-and-error-log.mmd"
    click N19 href "diagram/19-azure-instance-resources.mmd"
    click N20 href "diagram/20-service-broker.mmd"
    click N21 href "diagram/21-master-key-and-signatures.mmd"
    click N22 href "diagram/22-resource-governor.mmd"
    click N23 href "diagram/23-database-mail.mmd"
    click N24 href "diagram/24-extended-events.mmd"
    click N25 href "diagram/25-replication.mmd"
    click N26 href "diagram/26-fulltext.mmd"
    click N27 href "diagram/27-query-store.mmd"
    click N28 href "diagram/28-policy-management.mmd"
    click N29 href "diagram/29-integration-services.mmd"
    click N30 href "diagram/30-integration-services-projects.mmd"
```

### Connecting and the `Server` object

The entry point, `ConnectionOptions`, the `Server` object itself and every
authentication method it can connect with.

| Diagram | Holds |
| --- | --- |
| [`01-connection-options.mmd`](diagram/01-connection-options.mmd) | `ConnectionOptions` — every field the entry point accepts. |
| [`02-server.mmd`](diagram/02-server.mmd) | `Server` — every method the instance-level handle exposes. |
| [`03-server-info-and-authentication.mmd`](diagram/03-server-info-and-authentication.mmd) | `ServerInfo`, `EngineEdition`, and every `AuthMethod` with its Entra, device-code and Kerberos options. |

### Server security, credentials, and logins

Server-level security and permissions, credentials and cryptographic
providers, the machine-level views `Server` exposes, and the `Login` object.

| Diagram | Holds |
| --- | --- |
| [`04-server-security-and-logins.mmd`](diagram/04-server-security-and-logins.mmd) | Server permissions and security info, credentials (server and database scoped), cryptographic providers, the machine-level views, and `Login`. |

### The `Database` handle

`Database` itself — the handle every database-scoped call goes through — and
database snapshots. What a database *contains* is the next four diagrams.

| Diagram | Holds |
| --- | --- |
| [`05-database-handle.mmd`](diagram/05-database-handle.mmd) | `Database` — the handle every database-scoped call goes through. One class, and the largest diagram of the set. |
| [`06-database-snapshots.mmd`](diagram/06-database-snapshots.mmd) | `DatabaseSnapshot` and the request types that create one. |

### Connection internals, errors, and capabilities

The internal connection helpers every read and write goes through, shared
quoting, the sentinel errors, what the connected login may do, and the
`WithScript` collector that can capture a write instead of running it.

| Diagram | Holds |
| --- | --- |
| [`07-connection-internals.mmd`](diagram/07-connection-internals.mmd) | `withConn`, `dbRows`, `withRetry` and the other internal helpers, shared quoting, the sentinel errors, `Capabilities`, and the `WithScript` collector. |

### A database: files, options, catalog, and permissions

What `Database` exposes about itself — its files and filegroups, its
`ALTER DATABASE` options, change tracking, the bulk catalog snapshot, Query
Store, dependencies and search, and the whole permissions surface, including
column-level and effective permissions.

| Diagram | Holds |
| --- | --- |
| [`08-database-files-and-catalog.mmd`](diagram/08-database-files-and-catalog.mmd) | Files and filegroups, `ALTER DATABASE` options, change tracking, the bulk catalog snapshot, detach/attach, scoped configuration, dependencies and search. |
| [`09-database-filters-and-permissions.mmd`](diagram/09-database-filters-and-permissions.mmd) | `ObjectFilter` and its criteria, database capabilities, disk usage, execution plans, the whole permissions surface, bulk copy, and stored-procedure execution. |
| [`27-query-store.mmd`](diagram/27-query-store.mmd) | Query Store: the `QueryStore` facet `Database.QueryStore()` returns (options, the seven SSMS reports, plans, plan forcing), the report options and their metric/statistic/unit enums, the result rows, and `QSWaitCategory`. |

### Tables, their children, and the object families

`Table` and everything hanging off it (columns, indexes, foreign keys,
constraints, statistics, partitions), the other object families a database
contains, and the `Scripter` that generates CREATE DDL for any of them.

| Diagram | Holds |
| --- | --- |
| [`10-tables-and-indexes.mmd`](diagram/10-tables-and-indexes.mmd) | `Table`, `Column`, `Index` and everything an index reports — storage, allocation, XML and spatial variants. |
| [`11-statistics-and-table-kinds.mmd`](diagram/11-statistics-and-table-kinds.mmd) | Index fragmentation, spatial tessellation, data spaces, foreign keys and check constraints, statistics and their histograms, table details and kinds, and the user-defined types. |
| [`12-programmability-and-external.mmd`](diagram/12-programmability-and-external.mmd) | Rules and defaults, assemblies, plan guides, PolyBase and elastic-query resources, `Scripter` and `ServerScripter`. |
| [`13-script-options-and-objects.mmd`](diagram/13-script-options-and-objects.mmd) | `ScriptVerb`/`ScriptOptions`, and schemas, views, procedures, functions, users, roles, filegroups, triggers, server roles and linked servers. |
| [`20-service-broker.mmd`](diagram/20-service-broker.mmd) | Message types and their validation, contracts and their messages, services, queues and queue monitors, routes, remote service bindings and conversation priorities. |

### Backup, restore, and SQL Server Agent

Backup and restore options and the metadata read back off a device, and
the whole Agent node — jobs and their steps and history, alerts, operators,
shared schedules, and categories.

| Diagram | Holds |
| --- | --- |
| [`14-backup-restore-and-jobs.mmd`](diagram/14-backup-restore-and-jobs.mmd) | Backup and restore options, backup headers, files, targets and devices, Agent status, `Job`, `JobStep` and job history. |
| [`15-agent-alerts-and-schedules.mmd`](diagram/15-agent-alerts-and-schedules.mmd) | Alerts and their notifications, operators, schedules and frequencies, job categories and the Agent enumerations. |

### High availability and instance-level services

Always On availability groups with their replicas, databases and listeners;
the database mirroring endpoint they ship log through; the certificates that
authenticate it; and the two host-facing reads — the error log and the
server's own filesystem.

| Diagram | Holds |
| --- | --- |
| [`16-availability-groups.mmd`](diagram/16-availability-groups.mmd) | `AvailabilityGroup`, its replicas, databases and listeners, and the request types that create one. |
| [`17-endpoints-and-audits.mmd`](diagram/17-endpoints-and-audits.mmd) | The mirroring endpoint and the other endpoints, server and database audits and their specifications, and server triggers. |
| [`18-triggers-keys-and-error-log.mmd`](diagram/18-triggers-keys-and-error-log.mmd) | Database DDL triggers, asymmetric keys and certificates, the error log surface, and the server filesystem views. |
| [`21-master-key-and-signatures.mmd`](diagram/21-master-key-and-signatures.mmd) | The database master key and its encryptions, module signatures and their signers, certificate backup, and the EKM `FROM PROVIDER` half of a key spec. |
| [`22-resource-governor.mmd`](diagram/22-resource-governor.mmd) | The user-configurable Resource Governor: its stored and effective configuration, resource pools, workload groups, external pools, and their runtime statistics. |
| [`23-database-mail.mmd`](diagram/23-database-mail.mmd) | Database Mail: accounts, profiles and their ordered accounts, profile security, system parameters, status and queues, mail items and the mail log; their writes and scripts. |
| [`24-extended-events.mmd`](diagram/24-extended-events.mmd) | Extended Events: sessions with their events and targets, session specs and templates, live status, event-file and ring-buffer readers, and the package/object library; their writes and scripts. |
| [`25-replication.mmd`](diagram/25-replication.mmd) | Replication, read-only: the distributor and publisher configuration, publications with their articles and publisher-side subscriptions, the subscriptions databases here hold, and the Replication Monitor reads (publishers, publications, subscriptions, agents, sessions, errors). |
| [`26-fulltext.mmd`](diagram/26-fulltext.mmd) | Full-Text Search: the instance's component (languages, document types), a database's catalogs, stoplists and search property lists, and full-text indexes with their columns and running populations; each family's `Ref` handle, create request and writes. |
| [`28-policy-management.mmd`](diagram/28-policy-management.mmd) | Policy-Based Management, reads and writes: policies, conditions and their expression trees, facets and their embedded catalogue, categories and their database subscriptions, object sets with their target sets and levels, configuration, evaluation history and health state, evaluation on demand, and policy files with their import. |
| [`29-integration-services.mmd`](diagram/29-integration-services.mmd) | The Integration Services catalog (SSISDB): creating, configuring and dropping it, folders, environments and their variables, and the permissions on them. |
| [`30-integration-services-projects.mmd`](diagram/30-integration-services-projects.mmd) | Integration Services projects: deployment files, packages, versions, parameters and environment references; executing and validating, and the operations, executions, validations and messages the catalog keeps. |

### Azure instance resources

The views an Azure SQL Managed Instance exposes and an on-premises instance
has no analogue for: its own 15-second resource history, the resource
governor's fixed limits, and the Windows job object the engine process runs
inside — and, per database, the same two in miniature. Every one of them
refuses with `ErrUnsupportedVersion` on a non-Azure engine edition — see
`azure_resources.go`.

The instance and database halves pair up: `ServerResourceStat` and
`DatabaseResourceStat` are histories to plot, `InstanceResourceGovernance` and
`UserDBResourceGovernance` the ceilings those percentages are percentages
*of*.

| Diagram | Holds |
| --- | --- |
| [`19-azure-instance-resources.mmd`](diagram/19-azure-instance-resources.mmd) | The Managed Instance resource history and governance views, instance and per-database. |

---

## Feature map

### Server

| SMO equivalent          | gosmo                                      |
| ----------------------- | ------------------------------------------ |
| `Server.Databases`      | `srv.Databases(ctx)` / `srv.DatabaseRef(name)` (no-I/O handle) |
| Current database         | `srv.CurrentDatabase(ctx)`                    |
| Default file locations   | `srv.DefaultPaths(ctx)` → `DefaultPaths{Data, Log, Backup}`, read now — `srv.Info()`'s `Default*Path` fields are the connect-time snapshot, stale once a default moves; place files with this one |
| Current login (`SUSER_NAME()`) | `srv.Info().Login` (read at connect) / `srv.CurrentLogin(ctx)` |
| Connection lifetime      | `srv.Context()` — cancelled by `srv.Close()`, which also stops every gosmo statement in flight; derive work run on `srv.DB()` from it |
| `Server.Logins`         | `srv.Logins(ctx)` / `srv.LoginByName(ctx, name)` / `srv.LoginRef(name)` (no-I/O handle) |
| `Server.Roles`          | `srv.ServerRoles(ctx)` / `srv.ServerRoleByName(ctx, name)` / `srv.ServerRoleRef(name)` (no-I/O handle) / `srv.ServerRoleMembers(ctx, role)`; writes on the handle — `role.AddMember(ctx, member)` / `role.RemoveMember(ctx, member)` |
| Server role administration | `role.Rename(ctx, newName)` / `role.SetOwner(ctx, owner)` / `role.AddMember\|RemoveMember(ctx, member)` — a login joins or leaves through the role, as a user does through `db.RoleRef(name)` |
| Create a server role    | `srv.CreateServerRole(ctx, CreateServerRoleRequest{Name, Owner})` |
| Drop a server role      | `srv.ServerRoleRef(name).Drop(ctx)` / `role.Drop(ctx)`  |
| Drop a database         | `srv.DatabaseRef(name).Drop(ctx, term)` / `db.Drop(ctx, term)` — `gosmo.TerminationRollbackImmediate` closes other connections first |
| Rename a database       | `srv.DatabaseRef(old).Rename(ctx, new, term)` / `db.Rename(ctx, new, term)` — `gosmo.TerminationRollbackImmediate` puts it in single-user mode first |
| Detach a database       | `srv.DatabaseRef(name).Detach(ctx, gosmo.DetachOptions{...})` — leaves the files on disk; a detach that fails after `DropConnections` is put back to the access mode it had |
| Free the pool's own sessions from a database | `srv.ReleaseIdleConnections(ctx)` — closes idle pooled connections, so none blocks an exclusive-access statement (detach, rename, drop, `SET READ_ONLY`, RCSI, filegroup read-only — each of which calls it itself) from inside the database. gosmo's own reads and writes never leave one there (`procRead`, `execIn`); only a session a caller switched with `AcquireConn` and closed directly, bypassing `PinnedConn.Release`, does |
| Attach a database       | `srv.AttachDatabase(ctx, gosmo.AttachDatabaseRequest{Name, Files, Owner, RebuildLog})` → `*Database` (read back; the `DatabaseRef` under `Scripting`) — the name need not be the one it was detached under |
| Read a detached file    | `srv.DetachedDatabaseInfo(ctx, primaryFilePath)` → `*DetachedDatabase` (`.Name`, `.Files`, `.DataFiles()`, `.LogFiles()`) — the only way to learn a detached database's other files |
| Database snapshots      | `srv.DatabaseSnapshots(ctx)` / `srv.DatabaseSnapshotByName(ctx, name)` / `srv.DatabaseSnapshotRef(name)` (no-I/O handle) / `srv.SnapshotsOf(ctx, database)` / `srv.CreateDatabaseSnapshot(ctx, req)` / `srv.RestoreFromSnapshot(ctx, database, snapshot)` — see [Database snapshots](#database-snapshots) |
| `Server.LinkedServers`  | `srv.LinkedServers(ctx)` (`DataAccess` = `is_data_access_enabled`); through one, `srv.LinkedServerDatabases(ctx, ls)` / `srv.LinkedServerCatalog(ctx, ls, db)` — `Catalog`'s snapshot read from the remote's own sys views via `OPENQUERY`, SQL Server remotes only (see `linked_server.go`) |
| `Server.Configuration`  | `srv.Configurations(ctx)` / `srv.ConfigurationByName(ctx, name)` / `srv.ConfigurationRef(name)` (no-I/O handle). Both reads fill `Default`/`HasDefault`: the **engine** default for the server's major from a per-major table (13–17, `server_config_defaults.go`), not Setup's recommendation; `HasDefault` false on Azure, a newer major, or an option the table omits. A self-configuring option's default 0 lies below its reported `Minimum` |
| Change sp_configure options | `srv.ApplyConfiguration(ctx, []gosmo.ConfigChange{{Name, Value}}, gosmo.ConfigApplyOptions{Override})` — one batch: turns `show advanced options` on for it when needed and puts it back, one `RECONFIGURE`. `ConfigurationOption.SetValue` is the bare `sp_configure`, which fails Msg 15123 for an advanced option while `show advanced options` is 0 |
| `Server.JobServer` (Agent) | see [SQL Server Agent](#sql-server-agent) below |
| Active sessions         | `srv.ActiveSessions(ctx, gosmo.UserSessionsOnly)` (or `AllSessions`) — with the blocker and wait (`WaitResource`), open transactions, session I/O totals, the running `Command`, and `RecentText` (the connection's last batch: what an idle head blocker ran) |
| Plan cache: top statements | `srv.TopQueries(ctx, gosmo.TopQueriesOptions{By, Average, Top, Database})` → `[]*CachedQueryStat` (`dm_exec_query_stats`, ranked before text and database are looked up); one statement's plan `srv.CachedPlan(ctx, planHandle, stmtStart, stmtEnd)` (`dm_exec_text_query_plan`, `ErrNotFound` once evicted) — VIEW SERVER STATE (`plan_cache.go`) |
| What sessions wait on now | `srv.WaitingTasks(ctx, limit)` — `sys.dm_os_waiting_tasks` grouped by request and wait type, longest first, with the blocker, database, client and running statement (`server_waiting_tasks.go`) |
| Progress of long commands | `srv.RequestProgress(ctx)` — backup, restore, DBCC, shrink, index reorganize and rollback from `sys.dm_exec_requests`, with percent complete, estimated end and running statement (`server_request_progress.go`) |
| Own blocked requests    | `srv.BlockedRequests(ctx, os.Getpid())` — this client's pooled sessions waiting on another, with the blocker |
| One session             | `srv.SessionByID(ctx, id)`                      |
| Kill session            | `srv.KillSession(ctx, id)`                      |
| Error log               | `srv.ReadLog(ctx, logType, n, search)` (zero `LogSearch` = whole file) / `srv.EnumErrorLogs(ctx, logType)` / `srv.CycleLog(ctx, logType)` — see [Error log](#error-log) |
| Database Mail           | `srv.Mail().Accounts(ctx)` / `srv.Mail().AccountByName(ctx, name)` / `srv.Mail().Profiles(ctx)` / `srv.Mail().ProfileByName(ctx, name)` (each with its ordered `Accounts`) / `srv.Mail().PrincipalProfiles(ctx)` (SID 0x00 = public) / `srv.Mail().Configuration(ctx)` / `srv.Mail().Status(ctx)` (`MailDisabled` while 'Database Mail XPs' is 0, not an error) / `srv.Mail().Queues(ctx)` (VIEW SERVER STATE) / `srv.Mail().Items(ctx, gosmo.MailItemFilter{...})` / `srv.Mail().ItemByID(ctx, id)` / `srv.Mail().Events(ctx, gosmo.MailEventFilter{...})`. Writes: `srv.Mail().CreateAccount(ctx, req)` / `srv.Mail().AccountRef(name).Alter(ctx, gosmo.MailAccountChanges{...})` (nil `Credentials` keeps the stored user and password) / `.Drop(ctx)`; `srv.Mail().CreateProfile(ctx, req)` / `srv.Mail().ProfileRef(name).Alter` / `.Drop` / `.SetAccounts(ctx, ordered)` / `.Grant(ctx, principal, gosmo.MailDefaultProfile)` (or `MailNotDefaultProfile`) / `.SetGrantDefault` / `.Revoke`; `srv.Mail().SetConfiguration(ctx, opts)`; `srv.Mail().Start(ctx)` / `.Stop(ctx)`; `srv.Mail().Send(ctx, gosmo.MailMessage{Profile, To, Subject, Body})` → mailitem_id (never retried); `srv.Mail().DeleteItems(ctx, before, status)` / `.DeleteLog(ctx, before, eventType)`. The log also reads as `ReadLog(ctx, gosmo.ErrorLogDatabaseMail, 0, gosmo.LogSearch{})`. Scripts: `ScriptMailAccount` / `ScriptMailProfile` / `ScriptDatabaseMail`, the password as `<insert password here>` (also under `WithScript` and to a statement observer) — msdb permission, not sysadmin; see `database_mail.go`, `database_mail_write.go`, `database_mail_service.go` |
| Policy Management       | `srv.Policies().Policies(ctx)` / `.PolicyByName(ctx, name)`; `.Conditions(ctx)` / `.ConditionByName(ctx, name)` (`Expression` is the stored XML) and `cond.DependentPolicies(ctx)`; `cond.ParseExpression()` / `gosmo.ParsePolicyExpr(xml)` (a tree with `.Text()` and `.String()`; unrecognized elements are kept), `gosmo.FormatPolicyExpr(e)` (back to XML), `gosmo.InspectPolicyExpr(e, fn)` and `gosmo.PolicyNameCondition(e)` — see `policy_expression.go`; `.Facets(ctx)` (names and evaluation modes only; needs SELECT on an msdb table that even `PolicyAdministratorRole` lacks); `gosmo.PolicyFacetCatalog()` / `gosmo.PolicyFacetInfoByName(name)` (embedded, no connection: display name, properties with types, operators and enum values, targets — see `policy_facet_catalog.go`); `.Categories(ctx)` / `.CategoryByName(ctx, name)`; `.CategorySubscriptions(ctx)`; `.ObjectSets(ctx)` / `.ObjectSetByName(ctx, name)` (each with its target sets and levels); `.Configuration(ctx)`; `.History(ctx, gosmo.PolicyHistoryFilter{...})` / `.HistoryDetails(ctx, ...)` (`detail.ParseResult()` / `gosmo.ParsePolicyResult(xml)`: each clause with its actual and expected value — see `policy_result.go`); `.HealthState(ctx)` (targets now in violation); `policy.Evaluate(ctx)` (reads only: each target with its clauses, for the facets and properties `facet.CanEvaluate()` / `facet.CheckEvaluable(expr)` accept, `ErrUnsupported` for the rest — see `policy_evaluate.go`). Writes: `.CreateCondition(ctx, req)` / `.ConditionRef(name).Alter(ctx, gosmo.PolicyConditionChanges{...})` / `.Rename` / `.Drop`; `.CreatePolicy(ctx, req)` (with its object set, target sets and levels, all or nothing) / `.PolicyRef(name).Alter(ctx, gosmo.PolicyChanges{...})` (a `Facet` replaces the object set) / `.SetEnabled` / `.Rename` / `.Drop`; `.CreateCategory(ctx, req)` / `.CategoryRef(name).SetMandateDatabaseSubscriptions` / `.Rename` / `.Drop`; `.SetConfiguration(ctx, gosmo.PolicyConfigurationChanges{...})`. Policy files, SSMS's Export and Import Policy: `.ExportPolicy(ctx, name)` gives a `*PolicyFile`, `gosmo.FormatPolicyFile(f)` / `gosmo.ParsePolicyFile(data)` write and read (and validate) the XML — see `policy_file.go`; `.PlanImport(ctx, f)` (what is on the server already) and `.ImportPolicy(ctx, f, gosmo.PolicyImportOptions{Replace, State})` (all or nothing) — see `policy_import.go`. Every read but `Facets` is open to public, a write needs `PolicyAdministratorRole` or sysadmin (msdb `db_owner` and CONTROL SERVER are refused), and turning `Enabled` on or off needs more than the role; the server does not protect system objects — see `policy_management.go`, `policy_management_write.go`. Scripts: `ScriptPolicy` / `ScriptPolicyCondition` — see `scripter_policy_management.go` |
| Integration Services    | `srv.IntegrationServices()`: `.Setup(ctx)` (what the server lacks), `.Access(ctx)`, `.CreateCatalog(ctx, req)`, `.Catalog(ctx)` with `Alter`/`Drop`; `.Folders(ctx)`, `.Projects(ctx)`, `.Environments(ctx)` and their `Ref`/`ByName` forms; `folder.DeployProject(ctx, name, ispac)` (`gosmo.ParseSSISProject` reads an .ispac first), `project.Export`/`Versions`/`RestoreVersion`/`MoveTo`/`Parameters`/`References`, `project.Execute(ctx, req)`/`Validate(ctx, req)` returning the operation id; `.Operations`/`.Executions`/`.Validations(ctx, filter)`, `op.Messages(ctx)`/`MessagesAfter(ctx, id)`/`LatestMessages(ctx, limit)`, `op.Stop(ctx)`. SSISDB refuses every change to its contents, and `Export`, from a SQL Server login, sysadmin included (Msg 27123): connect with Windows authentication. |
| Create login (safe)     | `srv.CreateLogin(ctx, gosmo.CreateLoginRequest{Name, Password, Source, ...})` — SQL, Windows, external provider, certificate or asymmetric key |
| Authentication mode     | `srv.SecurityInfo(ctx)`                       |
| Server-level permissions | `srv.ServerPermissions(ctx)` / `srv.ApplyPermission(ctx, verb, gosmo.Securable{Class: gosmo.SecurableServer}, perm, principal, opts)` / `srv.ServerPermissionNames()` |
| The engine's permission vocabulary | `srv.BuiltinPermissions(ctx)` — `sys.fn_builtin_permissions(DEFAULT)` as `BuiltinPermission{Class, Name}`: every name the engine knows, not the caller's grants or gosmo's write allowlist; not on Fabric Warehouse |
| Server permissions with modifiers | `ApplyPermission`'s `opts gosmo.PermissionOptions` — `WITH GRANT OPTION`, `CASCADE`, `GRANT OPTION FOR`; the zero value is the plain statement |
| Effective server permissions | `srv.EffectiveServerPermissions(ctx, login)` (`EXECUTE AS LOGIN` + `fn_my_permissions`) |
| Credentials              | `srv.Credentials(ctx)` / `srv.CredentialByName(ctx, name)` / `srv.CredentialRef(name)` (no-I/O handle) / `srv.CreateCredential(ctx, spec)` / `cred.Alter(ctx, gosmo.CredentialOptions{Identity, Secret})` / `cred.Drop(ctx)` — see [Credentials](#credentials) |
| Cryptographic providers  | `srv.CryptographicProviders(ctx)`             |
| Server audits            | `srv.ServerAudits(ctx)` / `srv.ServerAuditByName(ctx, name)` / `srv.ServerAuditRef(name)` (no-I/O handle) / `srv.CreateServerAudit(ctx, spec)` — see [Audits](#audits-and-audit-specifications) |
| Server audit specifications | `srv.ServerAuditSpecifications(ctx)` / `...ByName(ctx, name)` / `srv.ServerAuditSpecificationRef(name)` (no-I/O handle) / `srv.CreateServerAuditSpecification(ctx, spec)` |
| Audit action groups      | `srv.AuditActionGroups(ctx)` / `srv.DatabaseAuditActionGroups(ctx)` / `srv.DatabaseAuditActions(ctx)` |
| Resource Governor        | `srv.ResourceGovernor(ctx)` (stored) / `srv.ResourceGovernorStatus(ctx)` (in force, pending flag; VIEW SERVER STATE) / `srv.ResourcePools(ctx)` / `srv.ResourcePoolByName(ctx, name)` / `pool.WorkloadGroups(ctx)` / `srv.WorkloadGroups(ctx)` / `srv.WorkloadGroupByName(ctx, name)` / `srv.ExternalResourcePools(ctx)` / `srv.ExternalResourcePoolByName(ctx, name)` / `srv.ResourcePoolStats(ctx)` / `srv.WorkloadGroupStats(ctx)` — the catalog reads return nothing, not an error, without VIEW ANY DEFINITION; see `resource_governor.go`. Writes: `srv.CreateResourcePool` / `CreateWorkloadGroup` / `CreateExternalResourcePool(ctx, req)`, `.Alter(ctx, …Options)` / `.Drop(ctx)` on each (`…Ref(name)` handles; a pool's `Affinity *PoolAffinity` writes AFFINITY SCHEDULER/CPU, NUMANODE or AUTO, ids from `srv.Schedulers`), and on `srv.ResourceGovernorRef()`: `SetClassifier` / `SetMaxOutstandingIOPerVolume` / `Reconfigure` (also enables) / `Enable` / `Disable` / `ResetStatistics`; `srv.ClassifierFunctionCandidates(ctx)`. No write reconfigures on its own — see `resource_governor_write.go` |
| Extended Events sessions | `srv.XEvents().Sessions(ctx)` / `srv.XEvents().SessionByName(ctx, name)` / `srv.XEvents().SessionRef(name)` (no-I/O handle) / `srv.XEvents().CreateSession(ctx, spec)` — see [Extended Events](#extended-events) |
| Backup devices           | `srv.BackupDevices(ctx)` / `srv.BackupDeviceByName(ctx, name)` / `srv.BackupDeviceRef(name)` (no-I/O handle) / `srv.CreateBackupDevice(ctx, gosmo.CreateBackupDeviceRequest{Name, Type, PhysicalName})` / `dev.Drop(ctx, gosmo.KeepDeviceFile)` (or `DeleteDeviceFile`) / `dev.Headers(ctx)` |
| Endpoints (all protocols) | `srv.Endpoints(ctx)` / `srv.EndpointByName(ctx, name)` / `ep.SetState(ctx, state)` / `ep.Drop(ctx)` / `ep.MirroringDetail(ctx)` / `ep.ServiceBrokerDetail(ctx)` — see [Endpoints](#endpoints) |
| Server DDL / logon triggers | `srv.ServerTriggers(ctx)` / `srv.ServerTriggerByName(ctx, name)` / `srv.ServerTriggerRef(name)` (no-I/O handle) / `tr.SetEnabled(ctx, on)` / `tr.Drop(ctx)` |
| Azure engine edition             | `srv.Info().IsAzure()` — the test every version gate asks before it believes `VersionMajor`, which Azure freezes; `IsDatabaseScoped()` / `IsManagedInstance()` / `IsFabricSQLDatabase()` refine it (all nil-safe) |
| Fabric Warehouse                 | `srv.IsFabricDW()` — decided once at `Connect`/`NewServer` from `EngineEdition` (11, unless a Synapse serverless host) and the host name; `ConnectionOptions.FabricDW` (`new(true)`) overrides it |
| Version gate for a caller        | `srv.Info().AtLeast(v)` / `AtLeastBuild(v, build)` — gosmo's own gate, exported: an unread version and an Azure edition count as newest |
| Azure resource history           | `srv.ServerResourceStats(ctx, max)` / `srv.LatestServerResourceStats(ctx)` — `sys.server_resource_stats`, one row per 15-second window; Managed Instance only |
| Azure resource limits            | `srv.InstanceResourceGovernance(ctx)` / `srv.OSJobObject(ctx)` — see [Azure instance resources](#azure-instance-resources) |
| Azure per-database limits        | `srv.UserDBResourceGovernance(ctx)` — one row per database on the instance, from wherever the connection is |
| Allocated size of every database, data and log | `srv.DatabaseSizes(ctx)` → `map[database_id]DatabaseSize{DataKB, LogKB}` — one `sys.master_files` read, any state; a database the login cannot see is absent |
| Which databases the login can open | `srv.DatabaseAccess(ctx)` → `map[database_id]bool` — `HAS_DBACCESS` for the whole instance in one read (a database not ONLINE reads false for everyone); `db.Capabilities(ctx).Accessible` is the same answer for one database |
| Files of one database, in any state | `srv.DatabaseFiles(ctx, name)` — reads `sys.master_files`, so it answers for an OFFLINE / RECOVERY_PENDING / SUSPECT database that `db.Files(ctx)` cannot `USE` |
| Every database file on the instance (whose path is taken) | `srv.InstanceFiles(ctx)` → `[]*InstanceFile{DatabaseID, DatabaseName, FileID, Name, PhysicalName, Type}` — one `sys.master_files` read, any state |
| Live memory stats        | `srv.MemoryStats(ctx)`                        |
| Instance start and uptime | `srv.StartTime(ctx)` → start (server-local, carried in UTC), uptime by the server's own clock (VIEW SERVER STATE) |
| Trace flags              | `srv.TraceFlags(ctx)` → `[]TraceFlag{Flag, Global, Session}` (DBCC TRACESTATUS(-1)); `srv.SetTraceFlag(ctx, flag, on)` — always global, sysadmin, lost at restart; a startup-only flag is ignored without an error, so read `TraceFlags` after (`server_traceflag.go`) |
| Languages                | `srv.Languages(ctx)`                          |
| Processors / NUMA topology | `srv.ProcessorInfo(ctx)`; `srv.Schedulers(ctx)` — the visible schedulers with CPU, NUMA node and processor group (what `PoolAffinity` names) and each one's current load (VIEW SERVER STATE) |
| Disk volumes              | `srv.DiskVolumes(ctx)`                        |
| The volume behind each database file | `srv.FileVolumes(ctx)` → `[]FileVolume{DatabaseID, FileID, PhysicalName, MountPoint, VolumeName, TotalBytes, AvailableBytes}, visible` — one row per file; without VIEW SERVER STATE `visible` is false and no error. `FileVolume.Plausible()` / `DiskVolumeInfo.Plausible()` drop a host's nonsense figures (total 0, available > total) |
| Activity readings (activity monitor) | `srv.CanReadServerActivity(ctx)` / `CanReadWaitStats(ctx)` first (2022+ accepts `VIEW SERVER PERFORMANCE STATE`), then `srv.PerformanceCounters(ctx, counters, instances)` (instance prefix stripped; decode by `CounterType`), `WaitStats`, `FileIOStats`, `MemoryClerks`, `RequestActivity`, `HostCPU` — raw cumulative or current figures, no rates (`server_activity.go`) |
| tempdb usage              | `srv.TempDBSpace(ctx)` / `TempDBFiles` / `TempDBObjects` (by `TempDBObjectKind`) / `TempDBSessions` (`tempdb_usage.go`) |
| `Server.EnumDirectories` / `EnumFiles` | `srv.EnumFileSystem(ctx, path)` / `srv.FixedDrives(ctx)` / `srv.FileSystemExists(ctx, path)` — see [Server filesystem](#server-filesystem) |
| Host OS family            | `srv.Info().Platform` (`"Windows"` / `"Linux"`, from `@@VERSION`) |
| `Server.AvailabilityGroups` | `srv.AvailabilityGroups(ctx)` / `srv.AvailabilityGroupRef(name)` (no-I/O handle) / `srv.AvailabilityGroupByName(ctx, name)` — see [Always On](#always-on-availability-groups) |
| Database mirroring endpoint | `srv.DatabaseMirroringEndpoint(ctx)` / `srv.CreateDatabaseMirroringEndpoint(ctx, spec)` |
| Verify / inspect a backup | `srv.VerifyBackup(ctx, t...)` / `srv.BackupHeaders(ctx, t...)` / `srv.BackupFileList(ctx, setNumber, t...)`, with each `t` a `gosmo.DiskTarget(path)`, `gosmo.URLTarget(url)` or `gosmo.DeviceTarget(name)` — every family of a striped set |
| Is this device a blob?    | `gosmo.IsBackupURL(device)` — decides `TO URL` vs `TO DISK`; a Managed Instance refuses DISK outright |
| Log backup chain state    | `srv.DatabaseRecoveryStatuses(ctx)` / `db.RecoveryStatus(ctx)` → `*DatabaseRecoveryStatus` |
| Would the server refuse this backup? | `db.BackupRefusal(action, status)` → `BackupRefusal` (tempdb, snapshot, master full-only, SIMPLE log, no differential base, no log chain; `BackupAllowed` when nothing known refuses) — pure, fails open on a nil status |
| What may this login do?   | `srv.Capabilities(ctx)` → `*Capabilities` — see [Capabilities](#capabilities-of-the-connected-login) |
| Wrap a `*sql.DB` you already have | `gosmo.NewServer(ctx, db)` — the inverse of `srv.DB()` |
| Test code that calls gosmo, without a server | `f := gosmotest.New(t)`, `f.On(text, gosmotest.Rows(…))`, then `f.Server()` (one shared) or `f.Connect(ctx)` (one per dial): real gosmo over canned rows, positional in the query's SELECT order; a database read's transport (`[db].sys.sp_executesql`, a `USE` batch) is stripped before matching, and a query no rule answers fails the test naming it; a write (an Exec, or a BACKUP/RESTORE reading progress messages, `Query.Messages`) needs no rule, a bulk load is one recorded Exec per row |

### Database

| SMO equivalent                  | gosmo                                       |
| ------------------------------- | ------------------------------------------- |
| Catalog row fields               | `db.Name` / `db.ID` / `db.State` / `db.RecoveryModel` / `db.CompatibilityLevel` / `db.Collation` / `db.IsReadOnly` / `db.CreateDate` / `db.SourceDatabaseID` — exported fields, like every other type's; a `DatabaseRef` handle carries only `Name` |
| Collation of an `AUTO_CLOSE`-closed database | `db.ReadCollation(ctx)` — reads from inside the database when `db.Collation` is empty |
| Do two names match?              | `gosmo.SameName(collation, a, b)` / `gosmo.CollationIgnoresCase(collation)`; map key: `gosmo.NameKey(collation, name)` — by the scope's collation token (`CS`, `BIN`, `BIN2` compare exactly), trailing spaces ignored under every collation as the server pads sysname; which letters pair is the server's, per collation, from the generated `collation_case_tables.go`; no query |
| Is a system database             | `db.IsSystem()` — derived from `db.ID`, so false on a `DatabaseRef` handle, `master` included |
| Is a database snapshot           | `db.IsSnapshot()` — derived from `db.SourceDatabaseID`; see [Database snapshots](#database-snapshots) |
| Parent server                    | `db.Server()` — a back-pointer, so still a method |
| `Database.Tables`               | `db.Tables(ctx, gosmo.TableQuery{Kind, Filter})` (zero = every user table) / `db.TablesBySchema(ctx, schema)` |
| One family of tables (System, FileTables, External, Graph) | `db.Tables(ctx, gosmo.TableQuery{Kind: kind})` / `db.TableKindsPresent(ctx)` — see [Table kinds](#table-kinds) |
| Bulk table/view + column snapshot | `db.Catalog(ctx)` (user objects; on Fabric Warehouse also visible autogenerated `queryinsights` views) / `db.SystemCatalog(ctx)` (`sys` schema, plus INFORMATION_SCHEMA's views); `Catalog.Functions` holds the table-valued functions (`IF`/`TF`/`FT`) and their result columns, kept out of `Objects`; `Catalog.Aggregates` the user-defined (CLR, `AF`) aggregates and their return types; `Catalog.Types` the user-defined types (alias, CLR, table) as `CatalogType{UserTypeID, Schema, Name, Kind}` (empty for `SystemCatalog`) |
| Every name a FROM can name | `db.TableSourceNames(ctx)` → `[]CatalogName{Schema, Name}`: tables, views, synonyms and queues the login can see, shipped and system ones included; no functions |
| Every table constraint, by name | `db.TableConstraints(ctx)` → `[]CatalogConstraint{Schema, Table, Name, Kind}`: primary, unique and foreign keys, check, default and edge constraints on user tables |
| Every index, trigger, sequence and synonym, by name | `db.NamedObjects(ctx)` → `[]CatalogNamedObject{Kind, Schema, Parent, Name, Constraint, IndexType, Disabled}`: DML and database triggers, and the table or view an index or trigger is on |
| Every statistic, by name | `db.StatisticNames(ctx)` → `[]CatalogStatistic{Schema, Parent, Name, AutoCreated, Index}`: `Index` marks an index's own, which `DROP STATISTICS` refuses |
| `Database.Views`                | `db.Views(ctx, f)` / `db.ViewByName(ctx, schema, name)` / `db.ViewRef(schema, name)` (no-I/O handle) / `v.Drop(ctx)` / `v.Triggers(ctx)` / `v.Columns(ctx)`; an indexed view's `v.Indexes` / `IndexByName` / `IndexRef` / `CreateIndex` / `RebuildAllIndexes` and `v.Statistics` / `StatisticByName` / `StatisticRef` / `CreateStatistic` / `UpdateStatistics` — a table's, through a carrier `Table`; the results answer `View()`, and `Table()` nil (see `view_indexes.go`) |
| `Database.StoredProcedures`     | `db.StoredProcedures(ctx, f)` / `db.StoredProcedureByName(ctx, schema, name)` / `db.StoredProcedureRef(schema, name)` (no-I/O handle) / `db.CreateStoredProcedure(ctx, req)` / `p.Drop(ctx)` |
| `Database.UserDefinedFunctions` | `db.UserDefinedFunctions(ctx, f)` (T-SQL and CLR; `f.FuncType` is a `FunctionType` — `IsScalar()`, `IsCLR()`) / `db.UserDefinedFunctionByName(ctx, schema, name)` / `db.UserDefinedFunctionRef(schema, name)` (no-I/O handle) / `f.Drop(ctx)` |
| System Views/Procedures/Functions | `db.ViewsInSchema(ctx, schema)` (every visible view of one schema, shipped ones included, e.g. Fabric `queryinsights`) / `db.SystemViews(ctx, f)` / `db.SystemStoredProcedures(ctx, f)` / `db.SystemFunctions(ctx, f)` |
| A module's T-SQL text           | `v.Definition(ctx)` / `p.Definition(ctx)` / `f.Definition(ctx)` / `tr.Definition(ctx)` (DML trigger) / `r.Definition(ctx)` / `df.Definition(ctx)` — read by name, so a `Ref` handle is enough; `""` for an encrypted or CLR module, `ErrNotFound` for a missing one or one of another kind. Listings and `*ByName` carry no text: the `sys` schema alone ships about 1,400 procedures |
| `Database.Schemas`              | `db.Schemas(ctx)` / `db.SchemaByName(ctx, name)` / `db.SchemaRef(name)` / `db.CreateSchema(ctx, req)` / `schema.ObjectCount(ctx)` / `schema.ObjectCountsByType(ctx)` |
| `Database.Users`                | `db.Users(ctx)` / `db.UserByName(ctx, name)` / `db.UserRef(name)` (no-I/O handle) / `db.CreateUser(ctx, gosmo.CreateUserRequest{Name, Kind, ...})` — for login, with password (contained), without login, Windows, certificate, asymmetric key, external provider |
| Database user administration    | `user.Rename(ctx, newName)` / `user.SetDefaultSchema(ctx, schemaName)` / `user.SetLogin(ctx, loginName)` |
| `Database.AuditSpecifications`  | `db.DatabaseAuditSpecifications(ctx)` / `...ByName(ctx, name)` / `db.DatabaseAuditSpecificationRef(name)` (no-I/O handle) / `db.CreateDatabaseAuditSpecification(ctx, spec)` |
| `Database.Roles`                | `db.Roles(ctx)` / `db.RoleByName(ctx, name)` / `db.RoleRef(name)` (no-I/O handle) / `db.RoleMembers(ctx, roleName)`; writes on the handle — `role.AddMember(ctx, member)` / `role.RemoveMember(ctx, member)` |
| Database role administration    | `db.CreateRole(ctx, req)` / `role.Rename(ctx, newName)` / `role.SetOwner(ctx, newOwner)` / `role.Drop(ctx)` / `db.RoleRef(name).Drop(ctx)` |
| Application roles               | `db.ApplicationRoles(ctx)` / `db.ApplicationRoleByName(ctx, name)` / `db.ApplicationRoleRef(name)` (no-I/O handle) / `db.CreateApplicationRole(ctx, req)` (password redacted in captures); writes on the handle — `ar.Rename(ctx, newName)` / `ar.SetDefaultSchema(ctx, schemaName)` / `ar.ChangePassword(ctx, newPassword)` / `ar.Drop(ctx)`; `sc.ScriptApplicationRole(ctx, name)` (password placeholder) |
| Database principals (one read)  | `db.Principals(ctx, kinds...)` — users, database roles and application roles in one round trip (`*DatabasePrincipals`, each family as its own read fills it; roles also carry SID and dates); `gosmo.PrincipalKindUser` / `PrincipalKindRole` / `PrincipalKindApplicationRole` narrow it, none means all |
| `Database.FileGroups`           | `db.FileGroups(ctx)` — `fg.Type` is the `type_desc` (ROWS / FILESTREAM / MEMORY_OPTIMIZED), `fg.IsFileStream()` the common test |
| `Database.Triggers`             | `db.Triggers(ctx)` / `db.ObjectTriggers(ctx, schema, name)` (one table or view, by name) / `db.TriggerByName(ctx, schema, name)` (the trigger's own schema = its parent's) / `db.TriggerRef(schema, name)` (no-I/O handle) / `tr.Drop(ctx)` / `tr.Rename(ctx, newName)` / `tr.SetEnabled(ctx, on)` (a `TriggerRef` looks up the parent it names) / `tr.SetEnabledOn(ctx, parent, on)` (no lookup; SQL Server checks the expected parent in the write, but does not distinguish recreation on the same parent) / `tr.DropOn(ctx, parent)` / `tr.RenameOn(ctx, parent, newName)` (the same check, in one transaction with the write; a natively compiled trigger, refused in a transaction, is checked just before it) |
| Database-scope DDL triggers     | `db.DatabaseTriggers(ctx)` / `db.DatabaseTriggerByName(ctx, name)` / `db.DatabaseTriggerRef(name)` (no-I/O handle) / `tr.SetEnabled(ctx, on)` / `tr.Drop(ctx)` — see [Database DDL triggers](#database-ddl-triggers) |
| `Database.Sequences`            | `db.Sequences(ctx)` / `db.SequenceByName(ctx, schema, name)` / `db.SequenceRef(schema, name).Drop(ctx)` / `db.CreateSequence(ctx, req)` (`Precision` for decimal and numeric) / `seq.Alter(ctx, gosmo.SequenceChanges{…})` (unset field = unchanged; values are decimal-digit strings) / `seq.TracksLastUsedValue()` |
| `Database.Synonyms`             | `db.Synonyms(ctx)` / `db.SynonymByName(ctx, schema, name)` / `db.SynonymRef(schema, name).Drop(ctx)` |
| `Database.UserDefinedDataTypes` / `...TableTypes` / `...Types` (CLR) | `db.UserDefinedDataTypes(ctx)` / `db.UserDefinedTableTypes(ctx)` / `db.ClrTypes(ctx)` (each with `...ByName(ctx, schema, name)`) / `db.SystemDataTypes(ctx)` — see [Types, rules and defaults](#types-rules-and-defaults) |
| `Database.XMLSchemaCollections` | `db.XMLSchemaCollections(ctx)` / `db.XMLSchemaCollectionByName(ctx, schema, name)` / `c.Definition(ctx)` |
| `Database.Rules` / `Database.Defaults` | `db.Rules(ctx)` / `db.Defaults(ctx)` (each with `...ByName(ctx, schema, name)` and `db.Drop...`) — read-only, deprecated families |
| `Database.Assemblies`           | `db.Assemblies(ctx)` / `db.AssemblyByName(ctx, name)` / `a.Files(ctx)` / `a.Modules(ctx)` — see [Assemblies](#assemblies) |
| `Database.PlanGuides`           | `db.PlanGuides(ctx)` / `db.PlanGuideByName(ctx, name)` / `db.PlanGuideRef(name)` (no-I/O handle) / `g.SetEnabled(ctx, on)` / `g.Drop(ctx)` — see [Plan guides](#plan-guides) |
| External data sources / file formats / libraries | `db.ExternalDataSources(ctx)` / `db.ExternalFileFormats(ctx)` / `db.ExternalLibraries(ctx)` (each with `...ByName(ctx, name)` and `db.Drop...`) — see [External resources](#external-resources) |
| Rename a schema-scoped object | `x.Rename(ctx, newName)` on its handle — table, view, procedure, function, trigger, sequence, synonym, rule, default, alias type; a constraint is `t.RenameConstraint(ctx, name, newName)` |
| Move an object to another schema | `x.Transfer(ctx, targetSchema)` on its handle — `ALTER SCHEMA ... TRANSFER`, which `sp_rename` cannot do; every family above but the trigger, plus the table and CLR types, XML schema collections and queues |
| Parameters of a procedure or function | `db.Parameters(ctx, schema, name)` → `[]*Parameter` |
| Return type of a scalar function | `db.ReturnType(ctx, schema, name)` → `*Parameter` (nil for a procedure or table-valued function) |
| Filtered listings                | every listing above that takes an `ObjectFilter` `f` (a zero one narrows nothing) — see [Filtering a listing](#filtering-a-listing) |
| What may this login do here?     | `db.Capabilities(ctx)` → `*DatabaseCapabilities` |
| Partition functions             | `db.PartitionFunctions(ctx)` / `db.PartitionFunctionByName(ctx, name)` / `db.PartitionFunctionRef(name)` |
| Partition schemes               | `db.PartitionSchemes(ctx)` / `db.PartitionSchemeByName(ctx, name)` / `db.PartitionSchemeRef(name)` |
| Extended properties             | `db.ExtendedProperties(ctx, level)` / `db.AddExtendedProperty(ctx, ...)` / `db.SetExtendedProperty(ctx, ...)` / `db.DropExtendedProperty(ctx, ...)` |
| `Database.Certificates`         | `db.Certificates(ctx)` / `db.CertificateByName(ctx, name)` / `db.CreateCertificate(ctx, req)` / `cert.Drop(ctx)` — see [Certificates](#certificates-and-the-database-master-key) |
| `Database.AsymmetricKeys`       | `db.AsymmetricKeys(ctx)` / `db.AsymmetricKeyByName(ctx, name)` / `db.AsymmetricKeyRef(name)` / `db.CreateAsymmetricKey(ctx, req)` / `key.Drop(ctx)` — generated keys only; every import form reads the server's own filesystem or an EKM provider |
| `Database.SymmetricKeys`        | `db.SymmetricKeys(ctx)` / `db.SymmetricKeyByName(ctx, name)` / `db.SymmetricKeyRef(name)` / `db.CreateSymmetricKey(ctx, req)` / `key.AddEncryption(ctx, enc, dec)` / `key.DropEncryption(ctx, enc, dec)` / `key.Drop(ctx)` — each key with its `Encryptions` (certificate / asymmetric key / symmetric key / password), the master key excluded |
| Database master key             | `db.HasMasterKey(ctx)` / `db.CreateMasterKey(ctx, gosmo.CreateMasterKeyRequest{Password})` / `db.EnsureMasterKey(ctx, password)` / `db.MasterKey(ctx)` / `db.MasterKeyRef()` — see [Certificates](#certificates-and-the-database-master-key) |
| Module signatures               | `db.ModuleSignatures(ctx)` / `db.SignaturesOn(ctx, schema, module)` / `db.SignableModules(ctx)` / `proc.AddSignature(ctx, ...)` / `.DropSignature(ctx, ...)` on a `StoredProcedure`, `UserDefinedFunction` or `Trigger` handle / `cert.SignedModules(ctx)` / `key.SignedModules(ctx)` |
| Column master keys              | `db.ColumnMasterKeys(ctx)` / `db.ColumnMasterKeyByName(ctx, name)` / `db.ColumnMasterKeyRef(name)` / `db.CreateColumnMasterKey(ctx, gosmo.CreateColumnMasterKeyRequest{Name, KeyStoreProvider, KeyPath, Signature})` — a `Signature` makes it allow enclave computations |
| Column encryption keys          | `db.ColumnEncryptionKeys(ctx)` / `db.ColumnEncryptionKeyByName(ctx, name)` / `db.ColumnEncryptionKeyRef(name)` / `db.CreateColumnEncryptionKey(ctx, gosmo.CreateColumnEncryptionKeyRequest{Name, Values})` / `cek.AddValue(ctx, value)` / `cek.DropValue(ctx, masterKeyName)` — the two halves of a master-key rotation |
| Security policies (RLS)         | `db.SecurityPolicies(ctx)` / `db.SecurityPolicyByName(ctx, schema, name)` |
| Database scoped credentials     | `db.DatabaseScopedCredentials(ctx)` / `db.DatabaseScopedCredentialByName(ctx, name)` / `db.DatabaseScopedCredentialRef(name)` (no-I/O handle) / `db.CreateDatabaseScopedCredential(ctx, spec)` — see [Credentials](#credentials) |
| `Database.RecoveryModel`        | `db.SetRecoveryModel(ctx, model)`                |
| `Database.CompatibilityLevel`   | `db.SetCompatibilityLevel(ctx, level)`           |
| Space used                      | `db.SpaceUsed(ctx)`                            |
| Disk usage report               | `db.DiskUsage(ctx)` — data/index/unused/unallocated against the file totals, and the log's used/unused split, in MB |
| `sp_spaceused` figures, exactly | `db.SpaceReport(ctx)` (database: size, unallocated, reserved/data/index/unused, file sizes and used, in KB) / `db.TableSizes(ctx)` (every table: schema, name, rows, reserved/data/index/unused, two round trips) — the procedure's arithmetic per version, unlike `SpaceUsed`/`DiskUsage`/`TableSpaceUsedAll`, whose split differs (`database_space.go`) |
| Log usage, reuse wait, VLFs     | `db.LogSpace(ctx)` — `dm_db_log_space_usage` + `log_reuse_wait_desc` + `dm_db_log_info` counts (2016 SP2+, else `VLFsKnown` false); needs VIEW SERVER STATE |
| A log's real shrink floor       | `db.LogShrinkFloors(ctx)` — per log `file_id`, the end of its last active VLF in KB (`dm_db_log_info`, 2016 SP2+, else `ErrUnsupported`); needs VIEW SERVER STATE |
| Azure per-database resources    | `db.ResourceStats(ctx, max)` / `db.LatestResourceStats(ctx)` / `db.ResourceGovernance(ctx)` — see [Azure instance resources](#azure-instance-resources) |
| Every table's row count / space used, without a query per table | `db.TableRowCounts(ctx)` / `db.TableSpaceUsedAll(ctx)` (keyed by `object_id`) |
| ALTER DATABASE SET options      | `db.Options(ctx)` / `db.SetDatabaseOption(ctx, opt, value, term)` — `term` is the `WITH` clause: `gosmo.TerminationNone` waits for other sessions, `gosmo.TerminationRollbackImmediate` rolls them back |
| Restrict access (single/multi/restricted user) | `db.SetUserAccess(ctx, mode)`     |
| Take offline / bring online     | `db.SetOffline(ctx)` / `db.SetOnline(ctx)`        |
| Change ownership                | `db.SetOwner(ctx, principal)`                    |
| Database Scoped Configuration   | `db.DatabaseScopedConfigs(ctx)` / `db.SetDatabaseScopedConfig(ctx, name, value, gosmo.ScopedConfigPrimary)` (or `ScopedConfigSecondary`) |
| Transparent data encryption     | `db.EncryptionKey(ctx)` — the TDE key from `sys.dm_database_encryption_keys` (VIEW SERVER STATE), its algorithm and the server certificate or asymmetric key protecting it; `ErrNotFound` when there is none |
| Query Store                     | `qs := db.QueryStore()` (a no-I/O facet) → `qs.Options(ctx)` / `qs.SetOptions(ctx, opts)` / `qs.Flush(ctx)` / `qs.Clear(ctx)` |
| Query Store reports (SSMS's seven views) | `qs.TopResourceQueries(ctx, opts)` / `.RegressedQueries(opts)` / `.HighVariationQueries(opts)` / `.ForcedPlanQueries(opts)` / `.OverallConsumption(opts)` / `.TrackedQuery(queryID, opts)` / `.WaitCategories(opts)` + `.WaitingQueries(category, opts)` (`QSWaitCategory`) |
| Query Store plans and plan XML  | `qs.Plans(ctx, queryID, opts)` / `qs.QueryText(ctx, queryID)` |
| Force / unforce a plan          | `qs.ForcePlan(ctx, queryID, planID)` / `qs.UnforcePlan(ctx, queryID, planID)` |
| What a report can rank by       | `qs.Metrics()` / `gosmo.QSStatistics()` / `gosmo.QSMetricUnit(m)` — metrics are version-gated, and `qs.WaitStatsSupported()` gates the two wait reports (2017+) |
| Every file, incl. log           | `db.Files(ctx)`                                |
| Add / alter / remove file       | `db.AddFile(ctx, spec)` / `db.FileRef(name).Alter(ctx, m)` / `db.FileRef(name).Drop(ctx)` — `Files` returns the same handles, populated |
| Shrink database / file          | `db.Shrink(ctx, gosmo.ShrinkDatabaseOptions{...})` (DBCC SHRINKDATABASE; zero value is the bare form) / `db.FileRef(name).Shrink(ctx, gosmo.ShrinkFileOptions{...})` (DBCC SHRINKFILE: target MB — 0 sent as 1 unless `SendZeroTarget` —, `TRUNCATEONLY`, `NOTRUNCATE`, `EMPTYFILE`; returns the DBCC row as `ShrinkResult`); `Wait` adds `WAIT_AT_LOW_PRIORITY`, 2022+ (`ServerInfo.SupportsShrinkLowPriority`). `Files` fills `SpaceUsedKB` |
| Consistency check               | `db.CheckDB(ctx, gosmo.CheckDBOptions{...})` — DBCC CHECKDB `WITH NO_INFOMSGS, ALL_ERRORMSGS, TABLERESULTS` (`PhysicalOnly`, `NoIndex`, `ExtendedLogicalChecks`, `DataPurity`, `MaxDOP`); the rows as `[]*CheckDBError`, none for a clean database, `IsSummary()` for 8989/8990. Never retried; no REPAIR option |
| Fragmentation, every index      | `db.FragmentationStats(ctx, mode, minPct, minPages)` — one `dm_db_index_physical_stats` scan of the database, filtered on the server, as `[]*DatabaseIndexFragmentation` (an `IndexFragmentation` plus schema, object, index type) |
| Update stale statistics         | `db.UpdateStatistics(ctx, resample)` — `sys.sp_updatestats` |
| Add / remove filegroup          | `db.AddFileGroup(ctx, name)` / `db.FileGroupRef(name).Drop(ctx)` — `FileGroups` returns the same handles, populated |
| Filegroup default / read-only   | `fg.SetDefault(ctx)` / `fg.SetReadOnly(ctx, ro, term)` — `TerminationRollbackImmediate` kills the database's sessions in the same batch, since `MODIFY FILEGROUP` ignores `WITH ROLLBACK IMMEDIATE` |
| CREATE DATABASE file placement  | `CreateDatabaseRequest.PrimaryFile` / `.LogFile` (`*DatabaseFileSpec`) |
| Change tracking                 | `db.ChangeTracking(ctx)` / `db.SetChangeTracking(ctx, info)` |
| Table change tracking           | `db.TableChangeTracking(ctx)` / `db.TableRef(schema, name).ChangeTracking(ctx)` / `.SetChangeTracking(ctx, gosmo.TableChangeTrackingOptions{Enabled, TrackColumnsUpdated})` |
| Database-level permissions      | `db.DatabasePermissions(ctx)` / `db.ApplyPermission(ctx, verb, gosmo.Securable{Class: gosmo.SecurableDatabase}, perm, principal, opts)` |

### Table

| SMO equivalent        | gosmo                              |
| --------------------- | ---------------------------------- |
| `Database.Tables` (no-I/O handle) | `db.TableRef(schema, name)` — works under `WithScript`, where `TableByName`'s catalog read has nothing to find |
| `Table.Columns`       | `t.Columns(ctx)`                      |
| `Table.Indexes`       | `t.Indexes(ctx)` / `t.IndexByName(ctx, name)` |
| Index and key listings, names and flags only | `db.IndexSummaries(ctx, schema, name)` (table or indexed view) / `db.KeySummaries(ctx, schema, name)` (primary key, unique constraints, foreign keys) — one lean read, no `TableByName`; `ErrNotFound` when missing or invisible |
| XML indexes           | `t.XMLIndexes(ctx)` → `[]*XMLIndex` (primary/secondary/selective, and which primary) |
| JSON indexes (SQL Server 2025) | `Index.JSONPaths` / `Index.OptimizeForArraySearch` on an index of type `IndexTypeJSON`, scripted as `CREATE JSON INDEX`; an index type with no `CREATE` form (vector, hash) is refused by `ScriptIndex` with `ErrUnsupported` and left as a comment by `ScriptTable` |
| `Table.ForeignKeys`   | `t.ForeignKeys(ctx)` / `t.ForeignKeyByName(ctx, name)`; `d.ForeignKeys(ctx)` — every key in the database in one read; `t.ReferencingForeignKeys(ctx)` — the keys that reference the table, with their `DeleteAction`/`UpdateAction` (`ForeignKey.Schema`/`TableName` name the table a key is on), and `complete`: false when a key on a table the login cannot see does or may reference it |
| `Table.Checks`        | `t.CheckConstraints(ctx)`             |
| Graph edge constraints | `t.EdgeConstraints(ctx)` → `[]*EdgeConstraint` (2019+; empty below); `t.ReferencingEdgeConstraints(ctx)` — the constraints naming a node table in a clause (`Schema`/`TableName` set), with `complete` as for `ReferencingForeignKeys` |
| `Table.Statistics`    | `t.Statistics(ctx)` / `t.StatisticByName(ctx, name)` / `t.StatisticRef(name)` (no-I/O handle) |
| `Table.Partitions`    | `t.Partitions(ctx)`                   |
| `Table.Triggers`      | `t.Triggers(ctx)`                     |
| `Table.RowCount`      | `t.RowCount(ctx)` (all tables at once: `db.TableRowCounts(ctx)`) |
| Rows matching a filter predicate | `t.CountWhere(ctx, predicate)`  |
| Validate a filter predicate | `t.CheckWhereSyntax(ctx, predicate)` |
| Object details (lock escalation, ANSI_NULLS, CDC, temporal, ledger, ...) | `t.Detail(ctx)` |
| Space used (`sp_spaceused`-style) | `t.SpaceUsed(ctx)` (all tables at once: `db.TableSpaceUsedAll(ctx)`) |
| Truncate              | `t.Truncate(ctx)`                     |
| Drop / rename / move  | `t.Drop(ctx, gosmo.DropTableOnly)` (or `DropTableCascade`) / `t.Rename(ctx, newName)` / `t.Transfer(ctx, targetSchema)` |
| Fragmentation         | `t.FragmentationStats(ctx, mode)` / `v.FragmentationStats(ctx, mode)` (an indexed view) |
| Index usage (seeks, scans, lookups, updates) | `t.IndexUsage(ctx)` / `v.IndexUsage(ctx)` — `sys.dm_db_index_usage_stats`; without VIEW SERVER STATE every row reads `UsageVisible` false |
| Rebuild all indexes   | `t.RebuildAllIndexes(ctx, fillFactor)` / `t.RebuildAllIndexesWith(ctx, gosmo.IndexRebuildOptions{...})` (every rebuild option: fill factor, pad index, compression, `Online`, `MaxDOP`); `t.RebuildAllIndexesScript(ctx, opts)` returns the batch without running it. On SQL database in Fabric, which refuses `ALTER INDEX ALL`, all three send one `ALTER INDEX [name]` per index |
| Reorganize all indexes | `t.ReorganizeAllIndexes(ctx)` / `v.ReorganizeAllIndexes(ctx)` — `ALTER INDEX ALL … REORGANIZE` (`v.RebuildAllIndexesWith` / `v.RebuildAllIndexesScript` too) |
| Update all statistics | `t.UpdateStatistics(ctx, gosmo.StatisticsUpdateOptions{FullScan, SamplePercent, Resample})` — the zero value sends no WITH, so the server picks the sample; a full scan is `FullScan: true`; `v.UpdateStatistics` for an indexed view |
| Create index          | `t.CreateIndex(ctx, req)` — every index type, see below |
| Alter column          | `t.AlterColumn(ctx, col)`               |
| Drop / rename a column | `t.DropColumn(ctx, name)` / `t.RenameColumn(ctx, name, newName)` |
| Drop a constraint     | `t.DropConstraint(ctx, name)`           |
| Where the rows live (`ON` clause) | `t.DataSpace(ctx)` → `DataSpace` (filegroup or partition scheme) |
| Columns of a table *or view* | `db.ObjectColumns(ctx, schema, name)` — `Table.Columns` reaches tables only |

### Table kinds

SSMS files four families of tables into their own folders under Tables —
System Tables, FileTables, External Tables and Graph Tables — and lists the
rest directly under Tables. Every one of them is an ordinary `sys.tables`
row distinguished by a flag, so `db.Tables(ctx, gosmo.TableQuery{})` — kind
`TableKindAll`, the zero value — keeps returning all of them: a listing that
silently omitted one would disagree with the catalog. A caller building a
*tree* asks for one `Kind` at a time instead, so each table appears exactly
once, under its own folder.

| `TableKind`          | Selects                                              |
| -------------------- | ---------------------------------------------------- |
| `TableKindAll`       | not ms-shipped: every family but System (the zero value) |
| `TableKindUser`      | the residue — not ms-shipped, and none of the other four |
| `TableKindSystem`    | `is_ms_shipped = 1`                                  |
| `TableKindFileTable` | `is_filetable = 1`                                   |
| `TableKindExternal`  | `is_external = 1`                                    |
| `TableKindGraph`     | `is_node = 1 OR is_edge = 1`                         |

```go
user, _ := db.Tables(ctx, gosmo.TableQuery{Kind: gosmo.TableKindUser})
graph, err := db.Tables(ctx, gosmo.TableQuery{Kind: gosmo.TableKindGraph, Filter: gosmo.ObjectFilter{...}})

p, _ := db.TableKindsPresent(ctx) // which sub-folders to show, in one query
if p.FileTable { /* ... */ }
```

`is_node`/`is_edge` are SQL Server 2017 columns. Below 2017 the graph
predicate is a constant false — so `TableKindUser` still works and
`TableKindsPresent().Graph` is false — but a `TableKindGraph` listing is
refused with `ErrUnsupportedVersion` rather than answered with an empty list
that would read as "this database has none".

### Index

| gosmo                               |
| ----------------------------------- |
| `t.IndexByName(ctx, name)` / `t.IndexRef(name)` (no-I/O handle) |
| `idx.Table()` — the table it is on, or `idx.View()` for an indexed view's (`Table()` nil then); every method below names it itself |
| `idx.Rebuild(ctx, gosmo.IndexRebuildOptions{FillFactor, PadIndex, DataCompression})` — the zero value is a plain `REBUILD` |
| `idx.Reorganize(ctx)`                 |
| `idx.Disable(ctx)` / `idx.Enable(ctx)` |
| `idx.Rename(ctx, newName)` — also renames a PK/UNIQUE constraint |
| `idx.SetOptions(ctx, gosmo.IndexSetOptions{IgnoreDupKey, AllowRowLocks, AllowPageLocks})` — a nil field is not sent; leave `IgnoreDupKey` nil on a PK/UNIQUE-backing index, which rejects it |
| `idx.SetIncludedColumns(ctx, columns)` — via `CREATE INDEX ... DROP_EXISTING`, every option and the ON clause restated; needs `IndexByName`, not a handle |
| `idx.IncludedColumnsSupported()` — nil, or why the INCLUDE list cannot change |
| `idx.UpdateStatistics(ctx, gosmo.StatisticsUpdateOptions{...})` — zero value: the server's sample, as for `st.Update` |
| `idx.StorageInfo(ctx)` — filegroup, partitioning, allocation-unit space |
| `idx.Fragmentation(ctx, mode)` — one index (`t.FragmentationStats(ctx, mode)` does all) |
| `idx.DataSpace` — the filegroup or partition scheme it is on, read with the index |
| `idx.Drop(ctx)`                       |

`Index.Type` is a `sys.indexes.type_desc` value — `IndexTypeClustered`,
`IndexTypeNonClustered`, `IndexTypeXML`, `IndexTypeSpatial`,
`IndexTypeColumnStore`, `IndexTypeClusteredColumnStore`, or the server's own
text for a type gosmo has no constant for (e.g. `NONCLUSTERED HASH`), so it
is never empty for an index that exists. `idx.Type.IsColumnStore()` covers
both columnstore forms — neither has an `INCLUDE` list, so
`SetIncludedColumns` rejects them rather than silently producing a rowstore
index. It rejects everything but a rowstore nonclustered index backing no
constraint, before sending anything; `IncludedColumnsSupported` asks the
same question up front, for a UI to grey the choice. The statement comes
from the scripter's own builder (`rowstoreIndexCreate`), so it and Script as
CREATE cannot drift, and its ON clause is always explicit: under
`DROP_EXISTING` an omitted ON means the *table's* data space, not the
default filegroup.

`CreateIndexRequest` creates any of them, and which of its fields apply
depends on `Type`:

| Type                          | Statement                                    | Its own fields |
| ----------------------------- | -------------------------------------------- | -------------- |
| `IndexTypeClustered` / `IndexTypeNonClustered` (and the zero value) | `CREATE [UNIQUE] CLUSTERED\|NONCLUSTERED INDEX` | `IsUnique`, `IncludedColumns` and `FilterDefinition` (nonclustered only) |
| `IndexTypeColumnStore`        | `CREATE NONCLUSTERED COLUMNSTORE INDEX`      | `FilterDefinition`, `CompressionDelay`, `ColumnstoreOrder` (a subset of its key columns; SQL Server 2025) |
| `IndexTypeClusteredColumnStore` | `CREATE CLUSTERED COLUMNSTORE INDEX`       | takes no key columns at all — it covers every column; `ColumnstoreOrder` (SQL Server 2022) |
| `IndexTypeXML`                | `CREATE [PRIMARY] XML INDEX`                 | `IsPrimaryXML`, or `PrimaryXMLIndex` + `SecondaryXMLType` |
| `IndexTypeSpatial`            | `CREATE SPATIAL INDEX ... USING`             | `Tessellation`, `BoundingBox` (the `GEOMETRY_` schemes), `GridLevels`, `CellsPerObject` |

A combination the server would reject is refused before anything is
executed — a unique columnstore index, a DESC columnstore key column, a
repeated `ORDER` column, a fill factor on a columnstore index, a geography index with a bounding box, a
secondary XML index naming no primary — with an error naming the field
rather than a parse error naming a column number. An `ORDER (…)` the
instance is too old for is refused with `ErrUnsupportedVersion`.

### Statistics

| SSMS equivalent                | gosmo                                     |
| ------------------------------ | ----------------------------------------- |
| Statistics of a table          | `t.Statistics(ctx)` / `t.CreateStatistic(ctx, gosmo.CreateStatisticRequest{...})` — name and columns, plus a sample, filter, `FULLSCAN`, `NORECOMPUTE`, `INCREMENTAL`, `AutoDrop` (2022+) and `PersistSamplePercent` (2019+, 2016/2017 from a build; `ServerInfo.SupportsStatisticsAutoDrop`/`SupportsPersistSamplePercent`); `Statistic.AutoDrop`/`PersistedSamplePercent` read them back |
| Statistic's key columns        | `st.Columns(ctx)`                            |
| `DBCC SHOW_STATISTICS` header  | `st.Header(ctx)` → `*StatisticHeader`        |
| ... density vector             | `st.DensityVector(ctx)` → `[]*StatisticDensity` |
| ... histogram                  | `st.Histogram(ctx)` → `[]*StatisticHistogramStep` |
| One statistic by name          | `t.StatisticByName(ctx, name)` / `t.StatisticRef(name)` (no-I/O handle) |
| Update / drop                  | `st.Update(ctx, gosmo.StatisticsUpdateOptions{...})` (zero value: the server's sample) / `st.Drop(ctx)` |
| Rename                         | `st.Rename(ctx, newName)`                      |

### Login

| gosmo                                   |
| --------------------------------------- |
| `srv.CreateLogin(ctx, req)` |
| `login.ChangePassword(ctx, newPassword, gosmo.ChangePasswordOptions{MustChange, Unlock})` |
| `login.SetEnabled(ctx, on)`                 |
| `srv.ServerRoleRef(role).AddMember\|RemoveMember(ctx, login.Name)` — role membership is the role's write |
| `login.Drop(ctx)`                          |
| `login.Rename(ctx, newName)`                 |
| `login.SetDefaultDatabase(ctx, name)` / `login.SetDefaultLanguage(ctx, name)` |
| `login.SetPasswordPolicy(ctx, gosmo.PasswordPolicy{CheckPolicy, CheckExpiration})` |
| `login.MapCredential(ctx, name)` / `login.UnmapCredential(ctx, name)` |
| `login.Details(ctx)` — locked/expired/policy/last-login status |
| `login.ResolveMapping(ctx)` — fills `login.MappedObject` for a certificate- or asymmetric-key-mapped login |
| `login.UserMappings(ctx)` / `login.MapToDatabase(ctx, ...)` / `login.UnmapFromDatabase(ctx, db)` |

### Capabilities of the connected login

What the login on this connection may actually do — its fixed-role
memberships and its permission states — in one round trip per scope, so a
caller can gate its UI up front instead of discovering permissions from
failed calls.

```go
caps, _ := srv.Capabilities(ctx)
if caps.Has("ALTER ANY LOGIN") { /* offer New Login */ }
if !caps.Allows("SHUTDOWN")    { /* grey out Shutdown */ }

dcaps, _ := db.Capabilities(ctx)
if !dcaps.Accessible            { /* don't expand this database at all */ }
if dcaps.Permits("BACKUP DATABASE") { /* offer Back Up */ }
```

`ProbedServerRoles`, `ProbedServerPermissions`, `ProbedDatabaseRoles` and
`ProbedDatabasePermissions` are the names that get asked about — a working
subset chosen for what an application actually gates on, not the grantable
catalogs `ServerPermissionNames()`/`DatabasePermissionNames()` return.
`ProbedMasterPermissions` (CREATE DATABASE) is asked of master by the server
probe and read through `MasterPermission(name)`: granted in master alone it
lets the login create a database, yet `CREATE ANY DATABASE` reads 0 for it.

**The answer is three-way, and that is the point.** `HAS_PERMS_BY_NAME`
returns NULL *without raising* for a permission the instance does not define,
so a permission introduced in a later version reads as `CapabilityUnknown` on
an older one rather than as denied, and a caller that folds unknown into
denied hides a feature on every instance that names it differently.

| Question                       | Method                                       |
| ------------------------------ | -------------------------------------------- |
| Should I *offer* this?         | `Has(name)` — known to be held                |
| Should I *withhold* this?      | `Allows(name)` (server) / `Permits(name)` (database) — not known to be denied |
| Exact state                    | `Permission(name)` → `CapabilityGranted` / `CapabilityDenied` / `CapabilityUnknown` |
| Role membership                | `InServerRole(name)` / `InRole(name)`, `IsSysadmin()` |
| Did the probe run at all?      | `Probed()`                                   |

`Has` and `Allows` are deliberately not opposites: withholding must **fail
open**, because the server remains the authority and refusing something a
sysadmin may well be allowed to do is the worse error. `sysadmin` is not
folded into `InServerRole` because SQL Server does not fold it in either —
`IS_SRVROLEMEMBER('SQLAgentUserRole')` is 0 for `sa` — and a role test cannot
fail open on its own, which is what `Probed()` is for: `InServerRole` answers
false for a role never asked about exactly as for one the login is not in.

At database scope, `Accessible` is `HAS_DBACCESS` and is the one field to
check before expanding a database or opening its properties, since every
folder under an inaccessible one fails separately and identically. A database
the login cannot open answers unknown to every permission — there was nothing
inside it to ask — so `Allows` alone would report "not known to be denied"
for exactly the databases the login has no business writing to. `Permits` is
`Allows` plus that accessibility, and is the database-scope test for
withholding. Every method is nil-safe; a nil `*DatabaseCapabilities` is
"nothing known" and fails open, but the **zero value** is not — its
`Accessible` is false, which reads as a measured "cannot open this".

#### Schema, object and column scope

A database probe also answers for the securables inside it, so an action can
be gated on the thing it actually touches rather than on database-wide
permission.

| Scope  | Offer                          | Withhold                                        |
| ------ | ------------------------------ | ----------------------------------------------- |
| Schema | `HasOnSchema(schema, name)`    | `AllowsOnSchema` / `PermitsOnSchema` / `DeniedOnSchema` |
| Object | `HasOnObject(schema, obj, name)` | `DeniedOnObject(schema, obj, name)`           |
| Column | `HasOnColumn(schema, obj, col, name)` | `DeniedOnColumn(...)` / `DeniedOnAnyColumn(schema, obj, name)` |

`ProbedSchemaPermissions` and `ProbedObjectPermissions` name what is asked
about; `ObjectKey(schema, object)` and `ColumnKey(schema, object, column)`
build the map keys of the raw `SchemaPermissions`, `ObjectPermissions` and
`ColumnPermissions` blocks. `SchemaPermission`, `ObjectPermission` and
`ColumnPermission` return the exact `CapabilityState`.

**Schema scope works like database scope; object and column scope do not.**
The schema block is asked with `HAS_PERMS_BY_NAME`, once per schema, so it
answers three ways and folds in whatever implies the permission — a principal
holding `CONTROL` on the schema, or `ALTER ANY SCHEMA`, or `db_owner`,
answers granted for `ALTER` without any of those being asked separately. The
object and column blocks are read straight out of `sys.database_permissions`
instead, one query for the whole database rather than one per object, and so
report only what is **explicit**: an object with no grant, no deny and no
distinct owner has no row at all. That makes `HasOnObject` an *additional*
reason to permit something — alongside the database- and schema-scope answers
— and never a reason to withhold it. The withholding reads are the `Denied*`
ones, which ask for a state that was recorded rather than for the absence of
one, and a principal denied on the object cannot write it however wide its
other grants are: SQL Server resolves DENY over GRANT across scopes.

Two exceptions belong to the caller. A member of `sysadmin` bypasses the
check entirely and must be asked about first — the probe reads permissions
through `public`, and a DENY to `public` is recorded for the one login the
server never applies it to. And a database that was never probed records
nothing, which `Probed()` reports.

`DeniedOnAnyColumn` is a separate question from `DeniedOnObject` because
column rows live in their own block: an action that touches the whole object
is withheld by a denial on any single column, but recording that denial on
the table would make it a denial of every column.

#### Explicit denials, and per-securable server scope

`HAS_PERMS_BY_NAME` answers what the login *effectively* has, which is why a
DENY it does not currently lose to is invisible in it. The `Explicit*` blocks
are catalog reads of the recorded DENY rows beside it, so an action can be
withheld on the grounds the server will actually refuse it:

| Scope                             | Withhold                                     |
| --------------------------------- | -------------------------------------------- |
| A named database (server scope)   | `caps.DeniedOnDatabase(name)`                 |
| A user-defined server role (membership) | `caps.PermitsOnServerRole(role, "ALTER")` / `ServerRolePermission(role, name)` |
| A login, server role or endpoint  | `caps.DeniedOnLogin` / `DeniedOnServerRole` / `DeniedOnEndpoint`, or `DeniedOnServerSecurable(kind, name, permission)` |
| A database user or role           | `dcaps.DeniedOnPrincipal(principal, name)`    |
| An availability group             | `caps.AvailabilityGroupPermission(group, name)` / `HasOnAvailabilityGroup` / `PermitsOnAvailabilityGroup` |

`ExplicitServerPermissions` is keyed by `ServerSecurableKey(kind, name)`, so
a login, a server role and an endpoint of the same name stay apart;
`ServerSecurableKind` is `ServerSecurableLogin`, `ServerSecurableServerRole`
or `ServerSecurableEndpoint`. `ProbedServerSecurablePermissions` and
`ProbedAvailabilityGroupPermissions` name what is asked about.

Availability-group scope is the exception in this group: it is a
`HAS_PERMS_BY_NAME` probe like schema scope, not a catalog read, so it answers
three ways and has both an offering and a withholding form. Everything else
here reads DENY rows only, and so answers exactly one question — is this
recorded as denied — never "is it granted".

The same two caveats as above still belong to the caller: `sysadmin` bypasses
every check, and an unprobed scope records nothing.

### Filtering a listing

An `ObjectFilter` narrows a catalog listing at the server rather than in the
caller — the SSMS Object Explorer "Filter Settings" dialog.

```go
tables, _ := db.Tables(ctx, gosmo.TableQuery{Filter: gosmo.ObjectFilter{
    Name:    []gosmo.TextCriterion{{Op: gosmo.TextContains, Value: "order"}},
    Schema:  []gosmo.TextCriterion{{Op: gosmo.TextNotEquals, Value: "staging"}},
    Created: []gosmo.DateCriterion{{Op: gosmo.DateAfter, Day: cutoff}},
}})
```

| Family                 | Method                                    |
| ---------------------- | ----------------------------------------- |
| Tables                 | `db.Tables(ctx, gosmo.TableQuery{Filter: f})` |
| Views                  | `db.Views(ctx, f)` / `db.SystemViews(ctx, f)` / `db.ViewsInSchema(ctx, schema)` |
| Stored procedures      | `db.StoredProcedures(ctx, f)` / `db.SystemStoredProcedures(ctx, f)` (SQL and CLR) / `db.SystemExecutableProcedures(ctx, f)` (system SQL, CLR and extended procedures) |
| Functions              | `db.UserDefinedFunctions(ctx, f)` / `db.SystemFunctions(ctx, f)` |

Criteria are AND-ed, never OR-ed, and a zero `ObjectFilter` narrows nothing —
the unfiltered listing is the same call with an empty one (`f.Empty()`
reports which). `TextOp` is `TextContains`, `TextNotContains`, `TextEquals`
or `TextNotEquals`; `DateOp` is `DateOn`, `DateBefore` or `DateAfter`, all
over whole calendar days, since a creation date is a timestamp and "created
on the 20th" means the day. `MemoryOptimized` applies only to the table
listing, whose catalog view is the only one with such a column; elsewhere it
is ignored rather than failing, because a filter describes what the caller
wants and not every family can express all of it.

Matching is case-insensitive **regardless of the database's collation** — the
comparison lowercases both sides, because a bare `LIKE` follows the collation
and would drop rows on a case-sensitive instance. The pattern is escaped with
an `ESCAPE` clause, because `%`, `_` and `[` are legal in an identifier and
an unescaped filter for `pct_1` also matches `pct1100`.

`TextEquals` and `TextNotEquals` are SQL's `=` and `<>`, which pad: `Orders `
equals `Orders`. The `LIKE` ops keep trailing spaces. A caller that also
filters in Go (a listing read before the filter was set, or criteria it cannot
push down) uses `gosmo.MatchText(op, got, want)`, the same comparison, so the
two halves cannot disagree on a name.

### Dependencies, search, permissions, and execution plans

| SMO / SSMS equivalent      | gosmo                                                     |
| --------------------------- | ---------------------------------------------------------- |
| Object dependencies (uses)  | `db.Dependencies(ctx, schema, name)` — an unqualified (caller-dependent) reference is resolved by name and flagged `IsCallerDependent` |
| Object dependencies (used by) | `db.Dependents(ctx, schema, name)`                            |
| Object search                | `db.Search(ctx, pattern)` (names) / `db.SearchDefinitions(ctx, pattern)` (module text) / `db.SearchColumns(ctx, pattern)` (table and view columns) / `db.SearchObjects(ctx, gosmo.ObjectSearch{Text, In, Limit})` (names, columns or module text over every listed family: also sequences, synonyms, types, CLR modules, a trigger's parent and a table's `TableKind`) |
| Object of any kind by name   | `db.ObjectByName(ctx, schema, name)` → `*ObjectInfo` (`sys.objects`: id, type, parent) / `db.ObjectsNamed(ctx, name)` (every schema) |
| Securable search (for a permissions picker) | `db.FindSecurables(ctx, gosmo.SecurableSearch{Name: ..., Limit: ...})` → `[]Securable` (`Columns` nil) (schemas, objects, types, certificates) |
| Object permissions           | `db.Permissions(ctx, schema, name)`                            |
| Grant / deny / revoke (any securable in a database) | `db.ApplyPermission(ctx, gosmo.VerbGrant\|VerbDeny\|VerbRevoke, gosmo.Securable{Class, Schema, Name, Columns}, perm, principal, opts)` — tables, views, schemas, procedures, scalar / inline / multi-statement functions, sequences, synonyms, types, certificates |
| Schema permissions            | `db.SchemaPermissions(ctx, schema)`                            |
| Every securable one principal holds | `db.PermissionsForPrincipal(ctx, principal)`             |
| Column permissions           | `db.ColumnPermissions(ctx, schema, name)` / `db.ColumnPermissionsForPrincipal(ctx, principal)` |
| Grant / deny / revoke (column) | `ApplyPermission` with `Securable.Columns` set on a `SecurableTable` or `SecurableView` |
| Effective permissions        | `db.EffectivePermissions(ctx, principal)` / `db.EffectiveObjectPermissions(ctx, schema, name, principal)` / `db.EffectiveSchemaPermissions(ctx, schema, principal)` |
| Permission-name catalogs (for pickers) | `class.PermissionNames()` for any `gosmo.SecurableClass`; also `gosmo.ObjectPermissionNames()` (tables) / `SchemaPermissionNames()` / `DatabasePermissionNames()` / `ServerPermissionNames()` / `ColumnPermissionNames()` |
| Estimated execution plan     | `db.EstimatedPlan(ctx, sql)` (`SET SHOWPLAN_XML`, statement not run) |
| Actual execution plan        | `db.ActualPlan(ctx, sql)` (`SET STATISTICS XML`, statement runs)|
| Every plan a multi-statement batch produced | `plan.All` (`plan.XML` is the last of them) |
| Recognising a plan result set in a caller's own batch | `gosmo.ShowplanColumn` (a one-column set with this name is a plan, not data) |
| Capturing plans around a caller's own batches | `stop, err := gosmo.StartPlanCapture(ctx, conn, gosmo.PlanEstimated\|PlanActual)`; `defer stop()` (switches it off even after ctx is cancelled) |
| Live Query Statistics (another session's running statement) | `srv.QueryProfiles(ctx, sessionID)` — `sys.dm_exec_query_profiles`, one row per operator per thread; `srv.InFlightPlan(ctx, sessionID)` — `sys.dm_exec_query_statistics_xml`, the showplan with counters so far (`ErrNotFound` when idle). Poll from another connection; the watched session must be profiled (`StartPlanCapture(…, PlanActual)`, or 2019+'s lightweight profiling). VIEW SERVER STATE (`query_profile.go`) |

Every GRANT, DENY and REVOKE is one `ApplyPermission` call: `Server`'s for
`SecurableServer`, `Database`'s for every other class. The `Securable`'s class
decides the ON clause and which permission names are accepted (each class has
its own allowlist, probed live on 2016 and 2025 — EXECUTE on a procedure but
not on a table, INSERT on an inline function but not on a multi-statement
one); anything else is refused with `ErrInvalidRequest` before it is sent.
`PermissionOptions` is the last argument, and its zero value renders the plain
statement. The eighteen `Grant`/`Deny`/`Revoke…Permission` methods (and
`User.Grant`/`Deny`/`Revoke`) it replaced were removed on 2026-10-08.

```go
orders := gosmo.Securable{Class: gosmo.SecurableTable, Schema: "dbo", Name: "Orders"}

// WITH GRANT OPTION, and the CASCADE that taking such a grant back requires.
db.ApplyPermission(ctx, gosmo.VerbGrant, orders, gosmo.PermSelect, "app_reader",
    gosmo.PermissionOptions{WithGrantOption: true})
db.ApplyPermission(ctx, gosmo.VerbRevoke, orders, gosmo.PermSelect, "app_reader",
    gosmo.PermissionOptions{Cascade: true})

// Downgrade WITH GRANT OPTION back to a plain GRANT (REVOKE GRANT OPTION FOR).
db.ApplyPermission(ctx, gosmo.VerbRevoke, orders, gosmo.PermSelect, "app_reader",
    gosmo.PermissionOptions{GrantOptionOnly: true})

// EXECUTE on a procedure.
db.ApplyPermission(ctx, gosmo.VerbGrant,
    gosmo.Securable{Class: gosmo.SecurableProcedure, Schema: "dbo", Name: "usp_Report"},
    gosmo.PermExecute, "app_reader", gosmo.PermissionOptions{})
```

A modifier the verb has no form for is rejected rather than quietly dropped —
`WithGrantOption` on a `DENY`, `Cascade` on a `GRANT`. Column permissions are
their own grants, separate from the object-level ones (`Permissions` reports
those), and only `SELECT`, `UPDATE` and `REFERENCES` have a column-level form
at all; `ColumnPermissionNames()` is that catalog.

`Effective*Permissions` answers "what can this principal actually do", with
role membership, inherited scopes, ownership and `DENY` already resolved —
SSMS's Effective tab. It resolves by impersonating the principal, so the
argument must be a database *user* (or, for `srv.EffectiveServerPermissions`,
a login): SQL Server refuses to impersonate a role, and `fn_my_permissions`
has no principal argument to use instead.

### Query Store reports

SSMS's seven Query Store views, plus the plan list and the forcing behind
Force/Unforce Plan.

```go
opts := gosmo.QueryStoreReportOptions{
    Metric:    gosmo.QSMetricDuration,
    Statistic: gosmo.QSStatAvg,
    From:      time.Now().Add(-24 * time.Hour),
    Top:       25,
}
rows, _ := db.QueryStore().TopResourceQueries(ctx, opts)
plans, _ := db.QueryStore().Plans(ctx, rows[0].QueryID, opts)
db.QueryStore().ForcePlan(ctx, rows[0].QueryID, plans[0].PlanID)
```

| SSMS view                    | gosmo                                              |
| ---------------------------- | -------------------------------------------------- |
| Top Resource Consuming Queries | `db.QueryStore().TopResourceQueries(ctx, opts)` → `[]*QSQueryStat` |
| Regressed Queries            | `db.QueryStore().RegressedQueries(ctx, opts)`               |
| Queries With High Variation  | `db.QueryStore().HighVariationQueries(ctx, opts)`           |
| Queries With Forced Plans    | `db.QueryStore().ForcedPlanQueries(ctx, opts)`              |
| Overall Resource Consumption | `db.QueryStore().OverallConsumption(ctx, opts)` → `[]*QSIntervalStat` |
| Tracked Queries              | `db.QueryStore().TrackedQuery(ctx, queryID, opts)` → `[]*QSPlanIntervalStat` |
| Query Wait Statistics        | `db.QueryStore().WaitCategories(ctx, opts)` → `[]*QSWaitStat`, then `db.QueryStore().WaitingQueries(ctx, category, opts)` |
| The plans of one query       | `db.QueryStore().Plans(ctx, queryID, opts)` → `[]*QSPlan` (`.QueryPlanXML`) |
| The statement behind a row   | `db.QueryStore().QueryText(ctx, queryID)`                   |
| Force / unforce a plan       | `db.QueryStore().ForcePlan(ctx, queryID, planID)` / `db.QueryStore().UnforcePlan(ctx, queryID, planID)` |

`Metric` and `Statistic` pick what rows are ranked by; empty means average
duration. `From`/`To` bound the window half-open, a zero `To` meaning now and
a zero `From` an hour before it. `BaselineFrom`/`BaselineTo` and
`MinRegressionPct` apply to the Regressed Queries report alone, `QueryIDs` to
the four per-query reports, and `Top` caps every one of them.

**Query Store stores raw engine units, not display ones** — durations in
microseconds, I/O and memory in 8-KB pages, waits in milliseconds — so
`gosmo.QSMetricUnit(m)` reports which, and a caller formatting a value has to
ask. `db.QueryStore().Metrics()` returns the metrics the connected instance
supports and `db.QueryStore().WaitStatsSupported()` gates the two wait reports,
which need SQL Server 2017. A database with Query Store turned off is not an
error: the catalog views exist and are empty, so every report returns no
rows.

### Detach and attach

| SSMS equivalent                    | gosmo                                              |
| ---------------------------------- | -------------------------------------------------- |
| Tasks → Detach                     | `db.Detach(ctx, gosmo.DetachOptions{...})` |
| Databases → Attach                 | `srv.AttachDatabase(ctx, gosmo.AttachDatabaseRequest{Name, Files, Owner, RebuildLog})` → `*Database` |
| The Attach dialog's file list      | `srv.DetachedDatabaseInfo(ctx, primaryFilePath)` → `*DetachedDatabase` |
| The paths to detach from           | `srv.DatabaseFiles(ctx, name)` — reads `sys.master_files`, so it answers for a database `db.Files(ctx)` cannot `USE` |

`DetachOptions`' three fields are named for what they **do**, not for
`sp_detach_db`'s parameters, whose senses are inverted — so the zero value
skips the statistics update and keeps the full-text index files, which is
both what SSMS offers unchecked and what a large database wants.
`DropConnections` rolls back and disconnects everything using the database
first; a detach that then fails puts it back to the access mode it had
(`MULTI_USER`, or `RESTRICTED_USER` kept), so a refusal never leaves the
database single-user nor opens a restricted one. A forced `Rename` and `Drop`
release the same way.

`DetachedDatabaseInfo` reads the file list held *inside* a detached primary
data file (the undocumented `DBCC CHECKPRIMARYFILE` that SMO — and so SSMS —
uses). It is the only way to learn a detached database's other files, and so
the only way an Attach dialog can be built: `.DataFiles()` and `.LogFiles()`
split what it returns.

### Database snapshots

| SSMS equivalent                        | gosmo                                              |
| -------------------------------------- | -------------------------------------------------- |
| Databases → Database Snapshots         | `srv.DatabaseSnapshots(ctx)` / `srv.DatabaseSnapshotByName(ctx, name)` / `srv.DatabaseSnapshotRef(name)` (no-I/O handle) |
| The snapshots of one database          | `srv.SnapshotsOf(ctx, database)`                        |
| New Database Snapshot                  | `srv.CreateDatabaseSnapshot(ctx, gosmo.CreateDatabaseSnapshotRequest{Name, SourceDatabase, Files})` |
| Its default sparse-file paths          | `srv.SnapshotFileDefaults(ctx, source, snapshotName)` → `[]SnapshotFileSpec` |
| Restore Database from Snapshot         | `srv.RestoreFromSnapshot(ctx, database, snapshot)` / `snap.Restore(ctx)` |
| Delete                                 | `snap.Drop(ctx)` — deletes the sparse files; the source is untouched |
| Browse a snapshot's contents           | `snap.Database()` → the snapshot as a `*Database` |

A snapshot is an ordinary `sys.databases` row with `source_database_id`
set, so `srv.Databases(ctx)` returns it too — deliberately, since the catalog
shows it. `db.IsSnapshot()` is what a caller building a tree filters on, so
the snapshot appears once, in its own folder beside System Databases rather
than under its source.

Leave `Files` nil and one sparse file is placed beside each of the source's
`ROWS` files, named `<stem>_<snapshot>.ss` — with the extension kept in the
stem (`<stem>_ndf_<snapshot>.ss`) for a file that would otherwise collide with
an earlier one, as `db.mdf` and `db.ndf` in one folder do. Only `ROWS` files are ever named:
a snapshot has no log and no FILESTREAM container, and naming either is the
usual way a hand-built `CREATE DATABASE ... AS SNAPSHOT OF` fails. The paths
belong to the *server's* filesystem and are split on both separators, so a
Linux client builds a correct Windows path.

`RestoreFromSnapshot` reverts the source; the server refuses it unless that
snapshot is the source's only one and nobody else is connected to either
database, and gosmo reports the server's error rather than pre-empting a
check that could change before the statement runs. The no-I/O handle leaves
`SourceDatabase` empty, so `snap.Restore(ctx)` refuses on it — use
`srv.RestoreFromSnapshot` with both names. Under `WithScript`,
`CreateDatabaseSnapshot` returns a name-only handle.

### Types, rules and defaults

SSMS's *db* → Programmability → Types, Rules and Defaults. These families
are read, scripted and dropped; there is deliberately no create or alter —
`CREATE TYPE` has no `ALTER`, and rules and defaults have been deprecated
since SQL Server 2008 in favour of `CHECK` and `DEFAULT` constraints.

| SSMS folder                   | gosmo                                              |
| ----------------------------- | -------------------------------------------------- |
| User-Defined Data Types (alias types) | `db.UserDefinedDataTypes(ctx)` / `db.UserDefinedDataTypeByName(ctx, schema, name)` → `*UserDefinedDataType` |
| User-Defined Table Types      | `db.UserDefinedTableTypes(ctx)` / `...ByName(ctx, schema, name)` / `tt.Columns(ctx)` |
| User-Defined Types (CLR)      | `db.ClrTypes(ctx)` / `db.ClrTypeByName(ctx, schema, name)` — `.Assembly` / `.AssemblyClass` name the implementation |
| System Data Types             | `db.SystemDataTypes(ctx)` — the connected instance's own list, not a hard-coded one |
| XML Schema Collections        | `db.XMLSchemaCollections(ctx)` / `...ByName(ctx, schema, name)` / `c.Definition(ctx)` (`XML_SCHEMA_NAMESPACE`) |
| Rules                         | `db.Rules(ctx)` / `db.RuleByName(ctx, schema, name)` → `*Rule` / `r.Definition(ctx)`; `db.RuleDefinitions(ctx)` is every rule's text in one round trip, keyed by `ObjectID` |
| Defaults                      | `db.Defaults(ctx)` / `db.DefaultByName(ctx, schema, name)` → `*Default` / `df.Definition(ctx)`; `db.DefaultDefinitions(ctx)` likewise |

| Operation        | Alias type | Table / CLR type | XML schema collection | Rule / default |
| ---------------- | ---------- | ---------------- | --------------------- | -------------- |
| Drop             | `db.UserDefinedDataTypeRef(schema, name).Drop(ctx)` / `t.Drop(ctx)` | `db.UserDefinedTableTypeRef` / `db.ClrTypeRef` / `t.Drop(ctx)` | `db.XMLSchemaCollectionRef(schema, name).Drop(ctx)` / `c.Drop(ctx)` | `db.RuleRef` / `db.DefaultRef` / `.Drop(ctx)` |
| Rename           | `t.Rename(ctx, newName)` | — (`sp_rename` has no class for them) | — | `r.Rename(ctx, newName)` |
| Move to a schema | `t.Transfer(ctx, targetSchema)` | `t.Transfer(ctx, targetSchema)` | `c.Transfer(ctx, targetSchema)` | `r.Transfer(ctx, targetSchema)` |

All four type families live in `sys.types`, separated only by flags; a
table type is `is_user_defined` too, so the alias-type reads exclude it
explicitly rather than trusting that flag alone. `ALTER SCHEMA ... TRANSFER`
needs the `TYPE::` or `XML SCHEMA COLLECTION::` class prefix, which each
handle's `Transfer` adds — the default `OBJECT` class finds nothing in
`sys.types`. Only an alias type has a `Rename`: sp_rename's `USERDATATYPE`
class covers nothing else, and passing it a table or CLR type renames nothing
and reports success. Rules and defaults *are* `sys.objects` rows, so theirs
use the default classes.

`Defaults()` returns standalone `CREATE DEFAULT` objects only.
`sys.objects` type `D` also covers every `DF_…` default constraint on every
table; the `parent_object_id = 0` predicate is what keeps those out.

A drop of any of these is refused by the server while something is still
bound to it — a column, parameter or variable typed on the type or
collection, a column or type bound to the rule or default (`sp_unbindrule`
/ `sp_unbindefault` release it) — and the server's error names the blocker.

### Assemblies

| SSMS equivalent                   | gosmo                                          |
| --------------------------------- | ---------------------------------------------- |
| *db* → Programmability → Assemblies | `db.Assemblies(ctx)` / `db.AssemblyByName(ctx, name)` → `*Assembly` |
| Its files                         | `a.Files(ctx)` → `[]*AssemblyFile` (name, id, byte length) / `a.FileContent(ctx, fileID)` (the bytes) |
| The routines and types it implements | `a.Modules(ctx)` → `[]*AssemblyModule` (object, class, method) |
| Delete                            | `a.Drop(ctx)` / `db.AssemblyRef(name).Drop(ctx)`           |

`PermissionSet` is an `AssemblyPermissionSet` — `AssemblySafe`,
`AssemblyExternalAccess` or `AssemblyUnsafe`. There is no create or alter:
both need the compiled binary. `ScriptAssembly` therefore emits a template,
not a runnable script — the payload is a placeholder that says so, because
the bytes run to megabytes. `PERMISSION_SET` is always written out, and an
assembly registered with `is_visible = 0` gets its `ALTER ASSEMBLY ... WITH
VISIBILITY = OFF` back, so a re-created dependency stays hidden from
`CREATE PROCEDURE`.

### Plan guides

| SSMS equivalent                   | gosmo                                          |
| --------------------------------- | ---------------------------------------------- |
| *db* → Programmability → Plan Guides | `db.PlanGuides(ctx)` / `db.PlanGuideByName(ctx, name)` / `db.PlanGuideRef(name)` (no-I/O handle) |
| Enable / Disable                  | `g.SetEnabled(ctx, on)` — `sp_control_plan_guide` |
| Delete                            | `g.Drop(ctx)` / `db.PlanGuideRef(name).Drop(ctx)`          |
| Script                            | `sc.ScriptPlanGuide(ctx, name)` — the `sp_create_plan_guide` call, every argument named |

`Scope` is a `PlanGuideScope` (`PlanGuideScopeObject`, `...SQL`,
`...Template`); `ScopeObject`/`ScopeSchema`/`ScopeName` name the routine of
an OBJECT guide and `ScopeBatch` holds the batch text of a SQL one.
Enabling and disabling is the one write: a disabled guide is invisible from the
query side, so it is the operation that makes the folder worth having.
There is no create — its arguments *are* the statement, matched character
for character. SetEnabled addresses the guide by name, so the no-I/O
handle is enough.

### External resources

SSMS's *db* → External Resources: the PolyBase and elastic-query objects,
and Machine Learning Services' external libraries.

| SSMS folder              | gosmo                                              |
| ------------------------ | -------------------------------------------------- |
| External Data Sources    | `db.ExternalDataSources(ctx)` / `db.ExternalDataSourceByName(ctx, name)` / `s.Drop(ctx)` / `db.ExternalDataSourceRef(name).Drop(ctx)` |
| External File Formats    | `db.ExternalFileFormats(ctx)` / `db.ExternalFileFormatByName(ctx, name)` / `f.Drop(ctx)` / `db.ExternalFileFormatRef(name).Drop(ctx)` |
| External Libraries       | `db.ExternalLibraries(ctx)` / `db.ExternalLibraryByName(ctx, name)` / `l.Drop(ctx)` / `db.ExternalLibraryRef(name).Drop(ctx)` |

Read, script and drop only: data sources and file formats have no `ALTER`
that restates them, and `ALTER EXTERNAL LIBRARY` replaces the package
binary. Version exposure differs per family. Data sources and file formats
exist on every supported major, with their later columns gated one by one
(`ExternalFileFormat.FirstRow` is documented as 2017 but first appears in
2019, and is gated there). `sys.external_libraries` is missing entirely before 2017, so the
external-library reads are refused there with `ErrUnsupportedVersion` before
a statement is sent. The scripts carry catalog values the `CREATE` has no
clause for — a file format's row terminator, a library's scope — as
comments, and guard each `DROP` with a catalog lookup, since none of the
three `DROP`s takes `IF EXISTS`.

### Service Broker

SSMS's *db* → Service Broker: the seven families under it. All seven are read,
script and drop; there is no create anywhere, and the *scripts* never emit an
`ALTER` even for the six families that have one. Two families additionally
have a real write — `ALTER QUEUE` and `ALTER ROUTE` — because their settings
are the ones that change in operation rather than at design time.

| SSMS folder              | gosmo                                              |
| ------------------------ | -------------------------------------------------- |
| Message Types            | `db.ServiceBroker().MessageTypes(ctx)` / `db.ServiceBroker().MessageTypeByName(ctx, name)` / `mt.Drop(ctx)` / `db.ServiceBroker().MessageTypeRef(name).Drop(ctx)` |
| Contracts                | `db.ServiceBroker().Contracts(ctx)` / `db.ServiceBroker().ContractByName(ctx, name)` / `c.Drop(ctx)` / `db.ServiceBroker().ContractRef(name).Drop(ctx)` |
| Queues                   | `db.ServiceBroker().Queues(ctx)` / `db.ServiceBroker().QueueByName(ctx, schema, name)` / `q.Drop(ctx)` / `db.ServiceBroker().QueueRef(schema, name).Drop(ctx)` |
| Services                 | `db.ServiceBroker().Services(ctx)` / `db.ServiceBroker().ServiceByName(ctx, name)` / `s.Drop(ctx)` / `db.ServiceBroker().ServiceRef(name).Drop(ctx)` |
| Routes                   | `db.ServiceBroker().Routes(ctx)` / `db.ServiceBroker().RouteByName(ctx, name)` / `r.Drop(ctx)` / `db.ServiceBroker().RouteRef(name).Drop(ctx)` |
| Remote Service Bindings  | `db.ServiceBroker().RemoteServiceBindings(ctx)` / `db.ServiceBroker().RemoteServiceBindingByName(ctx, name)` / `b.Drop(ctx)` / `db.ServiceBroker().RemoteServiceBindingRef(name).Drop(ctx)` |
| Broker Priorities        | `db.ServiceBroker().Priorities(ctx)` / `db.ServiceBroker().PriorityByName(ctx, name)` / `p.Drop(ctx)` / `db.ServiceBroker().PriorityRef(name).Drop(ctx)` |
| Queue Properties (write)  | `q.Alter(ctx, QueueChanges{…})` / `db.ServiceBroker().QueueRef(schema, name).Alter(ctx, s)` / `q.Transfer(ctx, targetSchema)` |
| Route Properties (write)  | `r.Alter(ctx, RouteChanges{…})` / `db.ServiceBroker().RouteRef(name).Alter(ctx, s)` |
| A queue's message counts | `db.ServiceBroker().QueueMessageCounts(ctx)` → `map[objectID]int64`, or `q.MessageCount(ctx)` |
| A queue's activation state | `db.ServiceBroker().QueueMonitors(ctx)` → `[]*QueueMonitor` |

Nothing here is gated on the broker being enabled: `ENABLE_BROKER` decides
whether messages are delivered, not whether these objects can be read or
dropped. Nothing is gated on the version either — the catalog views are the
same shape on the 2016 floor as on 17.

**Queues are the one schema-scoped family.** The other six have an owner
(`principal_id`) and no schema at all, which is why their names are single
identifiers and their permissions are database-scoped where a queue's are
object-scoped.

**System membership is read three different ways, and they do not agree.**
Message types, contracts and services use id `< 65536`; queues use
`is_ms_shipped`, because their object ids are ordinary ones; routes mark
nothing, because `AutoCreatedLocal` sits at 65536 — inside the user range —
and `sys.routes` has no system flag. In `msdb`, Database Mail's queues are
therefore system objects while the same feature's services and message types
are user objects. That asymmetry is SQL Server's and is pinned by a test.

Two reads are separate calls on purpose. `QueueMessageCounts` and
`QueueMonitors` both need `VIEW DATABASE STATE`, so a caller without it loses
them and still gets a complete queue listing; the counts come from
`sys.internal_tables` joined to `sys.dm_db_partition_stats`, never from
`SELECT COUNT(*)` on the queue, which needs `RECEIVE` and takes locks on a
live queue.

`MessageType.Validation` is a `MessageTypeValidation`, and the value is
decoded rather than taken from the catalog: `validation_desc` reports `XML`
for both `WELL_FORMED_XML` and `VALID_XML WITH SCHEMA COLLECTION`, and only
`xml_collection_id` tells them apart. `ContractMessage.SentBy` decodes two
bits, not one column — both set is `SENT BY ANY`.

**The two writes take a nil field to mean "leave this alone"**, so a page
sends only what changed. `QueueChanges` is `Status`, `Retention`,
`PoisonMessageHandling`, `Activation` and `DropActivation`; one `STATUS` moves
the enqueue and receive halves together, because the server moves both.
`QueueActivation` is restated in full rather than field by field: enabling
activation on a queue that has none is refused unless the procedure, the
reader count and the principal are all given, and a queue that was read has
all four to hand (`ActivationProcedureSchema`/`Name` are resolved through
`OBJECT_ID` for exactly this). `EXECUTE AS SELF` never round-trips — the
server resolves it to the principal running the statement — so the receiver
keeps the principal it had and only a re-read can say which it became.

`RouteChanges` **cannot clear anything**: `= NULL` is a parse error on every
clause, an empty `BROKER_INSTANCE` or `MIRROR_ADDRESS` is refused, and
`LIFETIME` must be 1 or more. gosmo refuses those up front rather than
sending a statement the server will reject; a route that has to lose a
setting is dropped and created again. `LifetimeSeconds` is counted from when
the statement runs.

The rights the two writes need are not the same shape. `ALTER ANY ROUTE`
alone covers both altering and dropping a route. A queue's do not pair:
`ALTER ON OBJECT::<queue>` drives the alter but is refused for the drop,
which needs `CONTROL` on the queue or `ALTER` on its schema — measured on
majors 13, 14 and 17, which answered identically.

The scripts are `ScriptMessageType`, `ScriptContract`, `ScriptBrokerQueue`,
`ScriptBrokerService`, `ScriptRoute`, `ScriptRemoteServiceBinding` and
`ScriptBrokerPriority`. Each `DROP` is guarded with a catalog lookup, because
none of the seven statements accepts `IF EXISTS` (Msg 156 on every one). A
route scripts with the lifetime it has *left*: `sys.routes` keeps the expiry
instant, not the `LIFETIME` seconds it was given. On Azure SQL Managed
Instance `CREATE REMOTE SERVICE BINDING` is refused (Msg 41906) at compile
time, which aborts its whole batch — so that one `CREATE` belongs in a batch
of its own; `ALTER` and `DROP` are accepted there normally.

### Scripter

```go
sc := gosmo.NewScripter(db, gosmo.DefaultScriptOptions())
ddl, _ := sc.ScriptTable(ctx, "dbo", "MyTable")
ddl, _ := sc.ScriptView(ctx, "dbo", "MyView")             // + an indexed view's indexes, clustered first
ddl, _ := sc.ScriptStoredProcedure(ctx, "dbo", "MyProc")
ddl, _ := sc.ScriptFunction(ctx, "dbo", "MyFunc")
ddl, _ := sc.ScriptTrigger(ctx, "dbo", "MyTrigger")   // a CLR procedure, function or trigger: rebuilt AS EXTERNAL NAME from the catalog
ddl, _ := sc.ScriptIndex(ctx, "dbo", "MyTable", "IX_MyTable_a")
ddl, _ := sc.ScriptCheckConstraint(ctx, "dbo", "MyTable", "CK_MyTable_a")
ddl, _ := sc.ScriptForeignKey(ctx, "dbo", "MyTable", "FK_MyTable_Other") // these three: exact name first, see matchName
ddl, _ := sc.ScriptStatistic(ctx, "dbo", "MyTable", "st_MyTable_a") // filter, NORECOMPUTE, INCREMENTAL kept
ddl, _ := sc.ScriptSequence(ctx, "dbo", "MySeq")
ddl, _ := sc.ScriptSynonym(ctx, "dbo", "MySyn")
ddl, _ := sc.ScriptSchema(ctx, "sales")
ddl, _ := sc.ScriptUser(ctx, "app_user")                 // an orphaned user: FOR LOGIN of its own name, under a comment saying so
ddl, _ := sc.ScriptDatabaseRole(ctx, "app_rw")
ddl, _ := sc.ScriptDatabaseSecurity(ctx)                 // owner, roles, users, schemas, memberships, grants: re-runnable, names no database
ddl, _ := sc.ScriptPartitionFunction(ctx, "pfMonthly")
ddl, _ := sc.ScriptPartitionScheme(ctx, "psMonthly")
ddl, _ := sc.ScriptSecurityPolicy(ctx, "sec", "TenantFilter")
ddl, _ := sc.ScriptColumnMasterKey(ctx, "CMK1")
ddl, _ := sc.ScriptColumnEncryptionKey(ctx, "CEK1")
ddl, _ := sc.ScriptCertificate(ctx, "AppCert")   // FROM BINARY: the public certificate, no private key
ddl, _ := sc.ScriptAsymmetricKey(ctx, "AppKey")  // WITH ALGORITHM: a new key pair, not this one
ddl, _ := sc.ScriptSymmetricKey(ctx, "AppSymKey") // WITH ALGORITHM + every ENCRYPTION BY: a new key, passwords as placeholders
ddl, _ := sc.ScriptUserDefinedDataType(ctx, "dbo", "PhoneNumber")
ddl, _ := sc.ScriptUserDefinedTableType(ctx, "dbo", "OrderLines") // keys, checks, indexes and COLLATE too
ddl, _ := sc.ScriptClrType(ctx, "dbo", "Point")
ddl, _ := sc.ScriptXMLSchemaCollection(ctx, "dbo", "InvoiceSchema")
ddl, _ := sc.ScriptRule(ctx, "dbo", "PositiveRule")
ddl, _ := sc.ScriptDefault(ctx, "dbo", "ZeroDefault")
ddl, _ := sc.ScriptAssembly(ctx, "MyClrLib")   // a template: the binary is a placeholder
ddl, _ := sc.ScriptPlanGuide(ctx, "PG_OrderLookup")
ddl, _ := sc.ScriptExternalDataSource(ctx, "HadoopCluster")
ddl, _ := sc.ScriptExternalFileFormat(ctx, "CsvFormat")
ddl, _ := sc.ScriptExternalLibrary(ctx, "randomForest")
ddl, _ := sc.ScriptFullTextCatalog(ctx, "DocsCatalog")
ddl, _ := sc.ScriptFullTextStoplist(ctx, "LegalWords")   // CREATE + one ADD per word, each guarded
ddl, _ := sc.ScriptSearchPropertyList(ctx, "DocProps")   // CREATE + one ADD per property, each guarded
ddl, _ := sc.ScriptFullTextIndex(ctx, "dbo", "Docs")     // + DISABLE when the index is disabled
ddl, _ := sc.ScriptDatabase(ctx)                         // files, filegroups, log, options; reads through USE
all, _ := sc.ScriptDatabaseObjects(ctx, gosmo.ObjectScriptOptions{}) // every object, dependency-ordered; FKs deferred; cycles reported
objs, _ := sc.ListDatabaseObjects(ctx, gosmo.ObjectScriptOptions{})  // the same objects, not scripted; pick some with ObjectScriptOptions.Select
res, _ := sc.WriteTableData(ctx, w, gosmo.DataScriptOptions{})       // rows as INSERTs, streamed; tables in foreign key order
_, res, _ = sc.WriteDatabaseObjectsWithData(ctx, w, gosmo.ObjectScriptOptions{}, gosmo.DataScriptOptions{}) // both; rows before the foreign keys and triggers

// Logins and server roles belong to no database, so they have their own
// scripter.
ssc := gosmo.NewServerScripter(srv, gosmo.DefaultScriptOptions())
ddl, _ := ssc.ScriptLogin(ctx, "app_login")              // + ALTER SERVER ROLE … ADD MEMBER per role, after any DISABLE
ddl, _ := ssc.ScriptServerRole(ctx, "ops")
ddl, _ := ssc.ScriptEndpoint(ctx, "Hadr_endpoint")
ddl, _ := ssc.ScriptCredential(ctx, "AzureBlob")
ddl, _ := ssc.ScriptBackupDevice(ctx, "NightlyFull")
ddl, _ := ssc.ScriptServerAudit(ctx, "Audit-Logins")
ddl, _ := ssc.ScriptServerAuditSpecification(ctx, "Spec-Logins")
ddl, _ := ssc.ScriptServerTrigger(ctx, "trg_ddl_guard")
ddl, _ := ssc.ScriptResourceGovernor(ctx) // classifier, I/O, RECONFIGURE or DISABLE
ddl, _ := ssc.ScriptResourcePool(ctx, "reporting")
ddl, _ := ssc.ScriptWorkloadGroup(ctx, "reports")
ddl, _ := ssc.ScriptExternalResourcePool(ctx, "ml")
ddl, _ := ssc.ScriptPolicyCondition(ctx, "AutoClose off")
ddl, _ := ssc.ScriptPolicy(ctx, "Database options") // + its object set and targets; conditions, category and schedule must exist
```

A Resource Governor pool, group or external-pool script ends in a comment,
not in `ALTER RESOURCE GOVERNOR RECONFIGURE`: RECONFIGURE also enables a
disabled governor. A built-in object scripts as an `ALTER` of its non-default
options, and its DROP is refused with `ErrUnsupported`, as is affinity outside
processor group 0 (see `scripter_resource_governor.go`).

A scripted credential carries a `<insert secret here>` placeholder: the
secret is not readable from the catalog, and emitting nothing there would
produce a statement that runs and creates a credential that cannot
authenticate.

`ScriptOptions.Verb` selects the statement form: `ScriptCreate` (the
default), `ScriptDrop`, `ScriptDropAndCreate` — the DROP and the CREATE, in
that order and in separate batches — or `ScriptAlter`, which applies to
module objects (view, procedure, function, trigger) and rewrites the leading
`CREATE` of the stored definition, leaving a `CREATE OR ALTER` definition
alone. The older `ScriptDrops bool` is still honoured, and means
`Verb = ScriptDrop` while `Verb` is left at its zero value.

There are also DML templates, in the shape SSMS's "SELECT To"/"INSERT To"
produce — `ScriptSelect`, `ScriptInsert`, `ScriptUpdate`, `ScriptDelete`,
`ScriptExecute` and `ScriptFunctionCall`. They carry `<name, type,>`
placeholders wherever the operator has to supply a value and are
deliberately not runnable as they stand; `ScriptInsert`/`ScriptUpdate` leave
out identity and computed columns, which reject an explicit value, and on a
table with a column set its sparse columns (Msg 360 refuses a list naming
both; the set is how they are written). The
parameter metadata behind `ScriptExecute` is `Database.Parameters(schema,
name)`, which reads `sys.parameters` for a procedure or function.

`ScriptOptions.IncludeHeaders` and `IncludeIfNotExists` apply to
`ScriptTable` and `ScriptDatabase` — the view/procedure/function/trigger
methods return the module's definition verbatim from `sys.sql_modules`, and
guard only what follows it: a view's indexes and the extended properties. The existence check is per statement, never a
block spanning several: `GO` is a client-side batch break, so a `BEGIN`
block containing one is split across batches and the script can't parse.
`ScriptTable` emits a unique constraint as the `ALTER TABLE ... ADD
CONSTRAINT` it really is rather than as a `CREATE INDEX`, and skips XML and
spatial indexes with a comment naming what was left out, their DDL having no
generic form here.

`ScriptTable` recreates the table it read, not an approximation of it — each
of these was once dropped without a word, and `CREATE To` used to clone a
schema then produced a different one: `datetime2(0)`/`time(0)`/
`datetimeoffset(0)` (the bare type means 7), CHECK constraints with their
trust (`WITH NOCHECK`, `NOCHECK CONSTRAINT`) and `NOT FOR REPLICATION`,
`PERSISTED` computed columns, `ROWGUIDCOL`, `IDENTITY … NOT FOR REPLICATION`,
`SPARSE` and column sets, `MASKED WITH`, a system-versioned table's `GENERATED
ALWAYS` / `HIDDEN` period columns, `PERIOD FOR SYSTEM_TIME` and `SYSTEM_VERSIONING`
(its `DROP` switches versioning off first, and keeps the history table) with
its `HISTORY_RETENTION_PERIOD`, a schema-qualified alias type, a typed
`xml(DOCUMENT|CONTENT …)` column, a `vector(n)` column (the bare type does not
parse; a `float16` one adds a comment naming the `PREVIEW_FEATURES` setting
its replay needs, which the script does not change), a column `COLLATE` that differs from the database default, a heap's
`DATA_COMPRESSION`, a non-default `LOCK_ESCALATION`, a columnstore index's
`ORDER (…)`, and each index's `PAD_INDEX`, `FILLFACTOR`, `IGNORE_DUP_KEY`, lock
options, compression and disabled state (disabled at the end of the script,
since a disabled clustered index takes the table offline).
A `DROP` or `DROP AND CREATE` opens with a comment naming the modules
schema-bound to the table — a natively compiled module on a memory-optimized
table, a `SCHEMABINDING` view — since they make the `DROP` fail with Msg 3729
and leave the table as it was (`live_script_schemabound_test.go`); they are
named, not dropped.
`live_script_fidelity_test.go` and `live_script_facets_test.go` replay a
script into a second database and compare the catalogs.

A module's script ends with what running it loses (`scripter_module_state.go`):
`sp_procoption` for a startup procedure in `master`, which `ALTER` keeps, and a
comment naming each signature, which `DROP` and `ALTER` both drop, with the
`ADD SIGNATURE` that puts it back — signing needs the signer's private key.

`ScriptOptions.ExtendedProperties` (on in `DefaultScriptOptions`, as SSMS's
"Script extended properties" is) appends one `EXEC
sys.sp_addextendedproperty` per property, each its own batch, to
`ScriptTable`, `ScriptView`, `ScriptStoredProcedure`, `ScriptFunction` and
`ScriptTrigger`: the object's own, its columns', parameters', indexes' and —
a table's — constraints'. One query reads them all
(`objectExtendedProperties`). `ScriptSchema`, `ScriptDatabase`,
`ScriptUser`, `ScriptDatabaseRole`, `ScriptApplicationRole`, the alias/table/CLR type, sequence, synonym,
XML schema collection, partition function/scheme, DDL trigger, rule, default,
assembly, plan guide and Service Broker scripts (all but a broker priority,
which no level names) append their own object's, read by `(class, major_id,
minor_id)` at a level the caller names (`extendedPropertiesAt`) — the
database's from inside it, before `READ_ONLY` would refuse them, followed by
its filegroups' and their files' (classes 20 and 22,
`fileLayoutExtendedProperties`); a table type's columns' are class 8
(`typeColumnExtendedProperties`). `ScriptIndex`, `ScriptCheckConstraint` and
`ScriptForeignKey` filter the table's read down to the one child they create
(`withTableChildExtendedProperties`) — by level as well as name, since an
index and a constraint on one table can share a name. A value keeps its `sql_variant` base type: an
`nvarchar` goes out as `N'…'`, any other is converted back from lossless text
into a `DECLARE @value sql_variant` first. Guarded by `fn_listextendedproperty`
under `IncludeIfNotExists`, and always under `ScriptAlter`, since `ALTER VIEW`
drops the view's indexes with their properties while `ALTER` keeps the rest.
`live_script_extended_properties_test.go` round-trips every base type and
level, CREATE, ALTER and DROP AND CREATE, and every securable above. What is still not scripted is in
`OPEN-THREADS.md` § Scripter fidelity.

`ScriptOptions.Statistics` (on in `DefaultScriptOptions`, where SSMS defaults
to "Do not script statistics") appends to `ScriptTable` and `ScriptView` — and
so to `ScriptDatabaseObjects`, through the table prefetch — one guarded `CREATE
STATISTICS` per user-created statistic, with its columns, filter,
`NORECOMPUTE` and `INCREMENTAL`, after the constraints (a view's indexes) and
before any index is disabled. An auto-created `_WA_Sys_` statistic and an
index's own are left to the server. One whose filter the login cannot see is a
comment naming it, and a `DatabaseObjectScript` warning, not a refusal of the
whole table (`TestLiveRoundTripUserStatistics`).

Beyond a plain disk-based table it scripts graph node and edge tables (`AS
NODE`/`AS EDGE`, without the internal columns and the automatic
`GRAPH_UNIQUE_INDEX_…`, an index on a pseudo-column as `$from_id`/`$to_id`,
and edge constraints with their trust), memory-optimized tables
(`MEMORY_OPTIMIZED`, `DURABILITY`, every index inline, `HASH … BUCKET_COUNT`),
`FILESTREAM` columns with `FILESTREAM_ON`, `TEXTIMAGE_ON`, Always Encrypted
columns (`ENCRYPTED WITH`, the key referenced by name), ledger tables (`LEDGER
= ON` with the ledger view and its column names, the history table, and the
`GENERATED ALWAYS AS TRANSACTION_ID`/`SEQUENCE_NUMBER` columns) and FileTables
(`AS FILETABLE` with its directory, collation and constraint names, and only
what was added after it) (`live_script_table_kinds_test.go`). An external
table is `CREATE EXTERNAL TABLE`/`DROP EXTERNAL TABLE`, preceded by its data
source and file format, each guarded so the script also runs where they
already exist (`live_script_external_table_test.go`, on Managed Instance). A
ledger history table and a dropped ledger table are refused with an
`ErrUnsupported` error and no script, for every verb: only the ledger makes
them, and as a plain table under the same name `DROP AND CREATE` would drop
the original.

A module script (view, procedure, function, trigger) opens with the `SET
ANSI_NULLS` and `SET QUOTED_IDENTIFIER` the module was compiled under, each in
its own batch, as SSMS's does: both govern what the module does, and without
them it is recreated under the running session's settings.

### No iterators

gosmo has no `iter.Seq2` forms of its collection methods. Until 2026-09-22
every one had a `FooSeq(ctx)` beside it, but each ran the slice method to
completion and then yielded from the slice — breaking early saved no query and
no memory — so it offered nothing `for _, x := range xs` after one error check
does not. A streaming iterator (yielding from `rows.Next()`) would earn its
place, but it holds a pinned connection for the whole loop, and a query inside
the loop body is exactly the pool-exhausting shape `CLAUDE.md` § Conventions
forbids; add one only for a collection too large to materialise, with that
warning on it.

### Scripting pending writes (`WithScript`)

Distinct from the Scripter above (which generates CREATE DDL for objects
that already exist): `WithScript` captures the exact statement(s) a set of
*pending* write calls would run, without running them — for an editor-style
"preview the SQL" or "script my changes instead of applying them" action.

```go
ctx, script := gosmo.WithScript(context.Background())

srv.ApplyPermission(ctx, gosmo.VerbGrant, gosmo.Securable{Class: gosmo.SecurableServer},
    gosmo.ServerPermission("CONNECT SQL"), "app_user", gosmo.PermissionOptions{})
db.SetDatabaseOption(ctx, gosmo.DBOptAutoShrink, "ON", gosmo.TerminationNone)

fmt.Print(script.String()) // never executed against the server
```

Every write method in the package funnels through one of two chokepoints
(`Server.exec`, `Database.exec`); `WithScript` intercepts there, so
this works for any write call, not just an allowlisted subset. Each capture
is a `ScriptEntry{Server, Database, SQL}` — where the statement would have
run, and the statement alone. `String()` is the one renderer: every
statement in a batch of its own (followed by `GO`, since `CREATE SCHEMA` and
`CREATE PROCEDURE` must open their batch and two captures in one batch
collide on a repeated `DECLARE`), a `USE [db];` + `GO` wherever the database
changes (and `USE [master]` before a server-scoped statement that follows a
database-scoped one), and a `-- on <server>` line opening each instance's run
when the capture spans more than one. `Statements()` gives each entry as a
standalone script instead. `WithScriptServer(ctx, name)` relabels captures
issued through a handle on one instance but meant for another — scripting an
availability group secondary's `JOIN` without connecting to it. Read methods
are unaffected — only the two exec chokepoints consult the collector. The
one write that bypasses them is `Database.BulkInsert`: its rows are a TDS
bulk-load stream with no T-SQL form, so under `WithScript` it refuses with
an `ErrUnsupported` error rather than load anything, and an observer is told
of a completed load as an `INSERT BULK … -- n rows` entry.

`WithStatementObserver(ctx, fn)` is the executing twin, hooked at the same
chokepoints: `fn` receives the `ScriptEntry` of every statement a write ran
*successfully*, so a caller running several writes in a row learns which of
them reached the server before one failed. It never fires under `WithScript`,
nor for a failed statement, and runs on the goroutine that issued the write.

`WithMessages(ctx, fn)` (`messages.go`), hooked where a write executes
(`execMessages`), hands `fn` the informational messages the server sent with it:
CREATE INDEX on too wide a key succeeds with a warning alone. The driver delivers
messages for a query only, so such a write is sent as one and its message stream
drained while its rows advance; without a handler it stays a plain Exec.

**Secrets are redacted from both.** A password, credential secret, key
source or identity value a write sends reaches the server and nothing else:
the captured and observed copies carry `gosmo.PasswordPlaceholder` (`<insert
password here>`), `SecretPlaceholder`, `KeySourcePlaceholder` or
`IdentityValuePlaceholder` (a symmetric key's `IDENTITY_VALUE`: with the key
source it re-creates the key) in its place — the same placeholders the
scripters emit for a secret the catalog never exposes.
`gosmo.WithScriptSecrets(ctx)` keeps the real values in a `WithScript`
capture, for a script a machine runs rather than a person reads; observers
are redacted regardless. Every such write goes through `execSecret`
(`script.go`, and `Database.execSecret`), which replaces whole literals
(`redactSecrets`), and `secret_redaction_test.go` lists every one.

Bound parameters are substituted into the captured text as literals, since
a script pasted into a query editor has nothing to bind `@p1` to, and
`ExecProc` is captured as the `EXEC` form it would run — inputs as literals,
`OUTPUT` parameters as a `DECLARE`d variable — rather than as the bare
procedure name the driver sends over RPC.

`gosmo.Scripting(ctx)` reports whether a context is one of these. It matters
to any caller mirroring a write into its own state: under `WithScript` the
write returns success without the server ever seeing it, so a rename
followed by a re-read *by the new name* finds nothing. gosmo honours this
for its own cached state too — a scripted `Rename`/`SetEnabled`/`SetOwner`
leaves the object it was called on unchanged. The lookup-free `…Ref` handles
(`srv.DatabaseRef(name)`, `srv.LoginRef(name)`, `db.UserRef(name)`,
`t.StatisticRef(name)` and the rest — `CLAUDE.md`'s `Ref` bullet lists
every family) exist for the same reason: an
object whose `CREATE` was only collected can't be found by a `...ByName`
query, and the `Create*` methods return one of these handles under
`WithScript`.

### Several writes as one transaction (`InTransaction`)

`srv.InTransaction(ctx, fn)` begins one transaction and hands `fn` a context
carrying it; every chokepoint (`Server.exec`/`query`/`queryRow`/`execScan`,
`Database.withConn`/`query`/`queryRow`) runs on it when the context's
transaction is on the same `Server`, never retried. `fn`'s nil commits;
an error, a panic or cancellation rolls back.

- **Reads go through it too** — a read on another session of a catalog row
  the transaction changed would wait on its own locks. A database-scoped
  statement leaves the session in its database, so the next server-scoped
  one switches back to the one the transaction began in. The transaction
  tracks the database its session is in (`serverTx.current`): a write skips
  its `USE` when already there, and a failed statement (or a server
  permission's `USE master`) forgets it, so the next one re-sends `USE`.
  Before COMMIT or ROLLBACK it switches back to the database it began in
  (`goHome`, best effort), so the connection does not go back to the pool
  holding a lock on another — as no pooled call does (`execIn`).
- **Observers hear after COMMIT**, in order, and nothing on a rollback.
- **Refused inside** (`ErrUnsupported`): the paths that need a session of
  their own — Backup/Restore with progress, `BulkInsert`, the two
  effective-permission impersonations. Statements SQL Server refuses in a
  user transaction fail as they would by hand (Msg 574 for `ALTER RESOURCE
  GOVERNOR RECONFIGURE`/`DISABLE`, which therefore run after it).
- A nested call on the same `Server` joins; on another it refuses. Under
  `WithScript` it only runs `fn`, adding no `BEGIN TRANSACTION`.
- Receiver mirroring (`setIfApplied`) is not undone by a rollback: re-read.
- **Multi-statement writes** (`execAtomic`: `CreateJob`, `ReorderSteps`,
  `SetAccounts`, `CreateLogin` with defaults, `AddSchedule` with an owner,
  `Mail.CreateAccount` with a timeout, cascading `Table.Drop`) drop their own `BEGIN TRANSACTION`/`XACT_ABORT`
  inside one — a bare `ROLLBACK` there would end the caller's transaction. One
  that fails marks the transaction, and `InTransaction` then refuses to
  COMMIT even when `fn` swallowed the error.
- Live (17): a rolled-back `ALTER RESOURCE GOVERNOR WITH (CLASSIFIER_FUNCTION
  …)` still sets `is_reconfiguration_pending`; pool and group DDL does not.

### Backup & Restore

```go
srv.Backup(ctx, gosmo.BackupOptions{
    Database: "MyDB",
    Devices:  []gosmo.BackupTarget{gosmo.DiskTarget(`C:\Backups\MyDB.bak`)},
    CopyOnly: true,
    // Optional: receive "N percent processed" notices as the backup runs
    // (Stats defaults to 10 automatically once Progress is set).
    Progress: func(pct int, message string) { fmt.Println(pct, message) },
})

srv.Restore(ctx, gosmo.RestoreOptions{
    Database: "MyDB_Restored",
    Devices:  []gosmo.BackupTarget{gosmo.DiskTarget(`C:\Backups\MyDB.bak`)},
    RelocateFiles: []gosmo.RelocateFile{
        {LogicalName: "MyDB",     PhysicalName: `C:\Data\MyDB.mdf`},
        {LogicalName: "MyDB_log", PhysicalName: `C:\Data\MyDB.ldf`},
    },
    // RestoreWithNoRecovery / RestoreWithStandBy (+ StandByFile) leave it
    // restoring for a further differential or log restore.
    Recovery: gosmo.RestoreWithRecovery,
    Replace:  true,
    // Optional: clear the database of other connections in the same batch as
    // the RESTORE — SINGLE_USER WITH ROLLBACK IMMEDIATE, or KILLs on a
    // Managed Instance — and release it afterwards.
    CloseExistingConnections: true,
    // Optional: which backup set on the device to restore (WITH FILE = n,
    // 1-based, as reported by BackupHeader.Position). Left at 0, SQL Server
    // restores the first set — so an appended differential or log needs this.
    FileNumber: 1,
    // Optional: same progress callback as Backup, above.
    Progress: func(pct int, message string) { fmt.Println(pct, message) },
})

// File / filegroup backup and restore. There is no BACKUP FILES verb in
// T-SQL — these render as a BACKUP/RESTORE DATABASE carrying FILE = /
// FILEGROUP = clauses — and at least one file or filegroup is required.
srv.Backup(ctx, gosmo.BackupOptions{
    Database:   "MyDB",
    Action:     gosmo.BackupActionFiles,
    FileGroups: []string{"FG_Archive"},
    Devices:    []gosmo.BackupTarget{gosmo.DiskTarget(`C:\Backups\MyDB_FG.bak`)},
})

// Inspect a backup device before restoring — SSMS's Restore Database
// dialog's backup-set/file picker.
bak := gosmo.DiskTarget(`C:\Backups\MyDB.bak`)
headers, _ := srv.BackupHeaders(ctx, bak)
files, _ := srv.BackupFileList(ctx, 0, bak) // 0: the first set on the device
err := srv.VerifyBackup(ctx, bak)

// A device backups were appended to holds one set per backup, and their file
// lists differ. Pass the same 1-based set number to the file list and to the
// restore, or the MOVE clauses name logical files the restored set doesn't
// contain and SQL Server rejects the statement.
files, _ = srv.BackupFileList(ctx, headers[1].Position, bak)

// A backup striped over several files is one media set: every read, and the
// restore, names all of them — one stripe alone is refused. BackupHistory
// returns one entry per set, with its files in Devices and its place on
// them in Position.
history, _ := srv.BackupHistory(ctx, "MyDB")
for _, b := range history {
	targets := make([]gosmo.BackupTarget, len(b.Devices))
	for i, d := range b.Devices {
		targets[i] = gosmo.DiskTarget(d)
	}
	err = srv.VerifyBackup(ctx, targets...)
	// ...RestoreOptions{Devices: targets, FileNumber: b.Position,
	//     Action: b.SetType.RestoreVerb()} — RESTORE LOG for a log set
}

// Every database's last full, differential and log backup at once; a nil
// one is none in msdb, so a database never backed up is listed too.
last, _ := srv.LastBackups(ctx)

// SSMS's restore plan: the newest full, its newest differential (matched by
// DifferentialBaseGUID), then the log backups that chain on from it by LSN
// (FirstLSN/LastLSN, compared with CompareLSN) — up to the log holding
// StopAt, the server's wall clock. A StopAt the chain cannot reach is
// refused before anything is written.
plan, err := gosmo.PlanRestore(history, gosmo.RestorePlanOptions{
	StopAt:  &stopAt,
	TailLog: true, // the tail is backed up next, and restored after plan.Sets
})
// The tail-log backup: BACKUP LOG ... WITH NORECOVERY leaves the database
// RESTORING, so nothing commits after it. NoTruncate is the form for a
// damaged database. Both are BackupActionLog only.
srv.Backup(ctx, gosmo.BackupOptions{Database: "MyDB", Action: gosmo.BackupActionLog,
	Devices: []gosmo.BackupTarget{gosmo.DiskTarget(`C:\Backups\MyDB_tail.trn`)}, NoRecovery: true})
// Restore plan.Sets in order WITH NORECOVERY, StopAt on each log, then the
// tail (when plan.TailLog) — the last of them WITH RECOVERY.
```

#### Backing up to Azure Storage

A device that is an `http`/`https` URL is a blob, and renders as `TO URL` /
`FROM URL` rather than `TO DISK`. `gosmo.DiskTarget(path)` classifies an
`http`/`https` path as a blob by that shape — `gosmo.IsBackupURL(device)` is
the same test a caller can ask itself — and `gosmo.URLTarget(url)` states it
outright.

It is not a cosmetic difference on Azure SQL Managed Instance, which refuses
every `DISK` device with *"SQL Database Managed Instance supports database
restore from URI backup device only"* — and whose
`SERVERPROPERTY('InstanceDefaultBackupPath')` is itself a container URL, so a
caller building a default destination out of it arrives holding a URL without
having decided to.

`BackupOptions.Credential` / `RestoreOptions.Credential` name the SQL Server
credential the statement authenticates with (`WITH CREDENTIAL = N'...'`), the
storage-account-key form. Leave it empty for the shared access signature
form, which is what Managed Instance uses: there the credential's *name* is
the container URL and SQL Server finds it itself, so naming it is not merely
unnecessary but wrong.

#### Logical backup devices

A backup device is a named alias for a physical location — SSMS's Server
Objects → Backup Devices — usable anywhere `BACKUP` or `RESTORE` takes one.

| SSMS equivalent               | gosmo                                                    |
| ----------------------------- | -------------------------------------------------------- |
| Server Objects → Backup Devices | `srv.BackupDevices(ctx)` / `srv.BackupDeviceByName(ctx, name)` / `srv.BackupDeviceRef(name)` (no-I/O handle) |
| New backup device             | `srv.CreateBackupDevice(ctx, gosmo.CreateBackupDeviceRequest{Name: name, Type: gosmo.BackupDeviceDisk, PhysicalName: path})` |
| Delete (optionally the file)  | `dev.Drop(ctx, gosmo.KeepDeviceFile)` / `DeleteDeviceFile`     |
| Contents                      | `dev.Headers(ctx)` → `[]*BackupHeader`                       |

There is no `Alter`, deliberately: `sp_addumpdevice` and `sp_dropdevice` are
the whole write surface, and a device's name, type and physical path are
fixed at creation.

`BackupOptions.Devices`, `RestoreOptions.Devices` and the three RESTORE-side
reads all take a `BackupTarget`, so each can name a device as well as a path —
`dev.Target()` is the same thing from a `*BackupDevice`:

```go
t := gosmo.DeviceTarget("NightlyFull")     // or gosmo.DiskTarget(path)
srv.Backup(ctx, gosmo.BackupOptions{Database: "MyDB", Devices: []gosmo.BackupTarget{t}})
headers, _ := srv.BackupHeaders(ctx, t)
files, _   := srv.BackupFileList(ctx, headers[0].Position, t)
err := srv.VerifyBackup(ctx, t)
```

The two forms are not interchangeable, which is why they are separate
constructors rather than one string: a logical device is named bare (`FROM
[NightlyFull]`), and passing its name as a path yields `FROM DISK =
N'NightlyFull'`, which SQL Server reads as a *file* of that name in the
server's default backup directory.

### SQL Server Agent

Everything under SSMS's SQL Server Agent node that a SQL-only client can
reach: jobs and their steps, shared schedules, alerts, operators, and the
categories they're filed under. WMI alerts and performance-condition
alerts are visible but not manageable — see
[Features intentionally excluded](README.md#features-intentionally-excluded-require-wmi--com--os-apis).

```go
// Is Agent even running? (Reported, not inferred from a failed call.)
status, _ := srv.AgentInfo(ctx)
fmt.Println(status.Running, status.StatusText, status.LastStartupTime)

// How many jobs, schedules, alerts (and event alerts) and operators, in one query.
counts, _ := srv.AgentCounts(ctx)
```

On an Azure engine edition there is no Windows service to report and
`sys.dm_server_services` is empty, so the read falls back to two SQL-visible
facts that keep the no-WMI contract: a session under `program_name LIKE
N'SQLAgent%'` means Agent is up right now, and `msdb.dbo.syssessions`'
newest `agent_start_date` is its last startup. A login without `VIEW SERVER
STATE` sees no sessions and reads as stopped, which is why the startup time
is still reported alongside.

Agent's own settings — SSMS's SQL Server Agent Properties — are so far the
Alert System page's mail profile. Agent keeps them in the registry, not msdb:
`AgentMailSettings` reads them with `xp_instance_regread` (public may),
`SetAgentMailSettings` writes them with `sp_set_sqlagent_properties`
(sysadmin or msdb `db_owner`; CONTROL SERVER alone writes the value and is
then refused Agent's reload notification, Msg 14260). On Linux, where Agent
reads them from `mssql.conf`, both refuse with `ErrAgentSettingsInMssqlConf`.

```go
mail, _ := srv.AgentMailSettings(ctx) // .Enabled, .Profile
err := srv.SetAgentMailSettings(ctx, gosmo.AgentMailChanges{
    Enabled: new(true), Profile: new("Ops"),
})
```

`srv.JobRef(name)`, `srv.AlertRef(name)`, `srv.OperatorRef(name)` and
`srv.ScheduleRef(name)` return a no-I/O handle carrying only the name — the
Agent counterparts of `srv.DatabaseRef`/`srv.LoginRef`. Every write method on
those types addresses its object by name, so a handle is enough to keep
operating on one you already know exists; the `...ByName` form is what
queries `msdb` and populates the cached fields. Schedules are the exception:
their names are not unique, so a schedule with an ID is addressed by it
(see Shared schedules below) and only a `ScheduleRef` falls back to its name. A
job step is addressed by number: `job.StepRef(stepID)`. `WithScript` intercepts
writes only, so a `...ByName` read under it still reaches the server; the
handle is what `CreateJob`/`CreateAlert`/`CreateOperator`/`CreateSchedule`
return there, since an object whose `CREATE` was only collected is not in
`msdb` to be read back.

#### Applying several properties at once

Each `Set*` method is its own `sp_update_*` round trip, which is the right
shape for a single change. A properties page applying five edits wants the
other shape, and msdb offers it: `sp_update_job` and its siblings take every
updatable parameter in one call. `Alter` is that call, for each of the four
families.

```go
job.Alter(ctx, gosmo.JobChanges{
    Description: new("Runs the nightly full backup"),
    Category:    new("Database Maintenance"),
    OwnerLogin:  new("sa"),
    Enabled:     new(true),
})   // one statement, not four

sched.Alter(ctx, gosmo.ScheduleChanges{
    Frequency: &gosmo.ScheduleFrequency{ /* ... */ },
    Range:     &gosmo.ScheduleActiveRange{StartTime: 20000},
})
```

`AlertChanges`, `OperatorChanges`, `JobChanges` and `ScheduleChanges` carry
**pointer** fields because a nil is the only way to say "leave this alone":
`0`, `""` and `false` are all values these parameters accept, and an alert's
job response is in fact cleared by sending `N''`. A field left nil is absent
from the statement and is not mirrored back onto the receiver either. An
empty `Changes` emits nothing at all, rather than a parameterless
`sp_update_*` that msdb rejects.

`ScheduleChanges` takes its frequency and its active range as whole units,
for the reason `ScheduleFrequency` already states: `freq_interval`'s meaning
depends on `freq_type`, so half a frequency is not one. It addresses the
schedule by `@schedule_id`, falling back to `@name` when the receiver has no
ID — so a schedule is writable from a no-I/O `ScheduleRef` handle. `Drop`,
`Job.AttachSchedule` and `Job.DetachSchedule` key the same way. The one
read keyed by id, `Schedule.Jobs`, looks the id up through `ScheduleByName`
on a `ScheduleRef` instead, so a shared name is `ErrAmbiguous`, not "no jobs".

`Alter` is the one spelling of these writes. `SetEnabled()`/`Rename()` stay
beside it — they read better than a struct literal for a single edit — and
each is a one-line wrapper over its family's `Alter`, so there is one
statement builder and one receiver mirror per family. The other per-property
setters (`Job.SetOwner`, `Alert.SetTrigger`, `Schedule.SetFrequency` and the
rest) were removed on 2026-10-26: each was a second spelling of one `Changes`
field. Every string argument is bound (`boundArgs`), not spliced: a captured
or observed statement shows it as `N'...'` again. An empty category is sent
as what each class accepts (`agentCategoryTarget`): `[Uncategorized]` for an
alert or operator, `[DEFAULT]` for a job, mirrored as the `[Uncategorized
(Local)]` msdb then reports.

`SetEnabled(ctx, on)` is `Enable` or `Disable` picked by a flag, for a caller
that holds the wanted state (a menu toggle, a checkbox). Every handle with the
pair has it except `Index` and `ResourceGovernor`, whose `Enable` is more than
a flag — a rebuild, and a `RECONFIGURE` that applies every pending change.
`set_enabled_test.go` pins each to the statement of the call it stands for.

#### Jobs and steps

```go
job, _ := srv.CreateJob(ctx, gosmo.CreateJobRequest{Name: "NightlyBackup", Enabled: true})
step, _ := job.AddStep(ctx, gosmo.JobStepDefinition{ // read back: step.StepID is its number
    Name:            "Run backup",
    Subsystem:       "TSQL",
    Command:         "EXEC dbo.RunNightlyBackup",
    Database:        "MyDB",
    OnSuccessAction: 1,
    OnFailAction:    2,
})
job.Alter(ctx, gosmo.JobChanges{ // every sp_update_job change in one call
    NotifyEmailOperatorName: new("DBA on call"),
    NotifyLevelEmail:        new(gosmo.NotifyOnFailure),
})
job.Start(ctx, step.Name)

// Edit or remove a step in place.
steps, _ := job.Steps(ctx)
steps[0].Alter(ctx, gosmo.JobStepDefinition{ /* ... */ })
steps[0].Drop(ctx)

// Change a step's type or the proxy it runs under: Redefine writes every field.
proxies, _ := srv.AgentProxies(ctx, "PowerShell")
steps[1].Redefine(ctx, gosmo.JobStepDefinition{ /* ... */ ProxyName: proxies[0].Name})

// Reorder them: insert at a position, move one step, or reorder the lot.
job.InsertStep(ctx, gosmo.JobStepDefinition{ /* ... */ }, 2)
job.MoveStep(ctx, 3, 1)
job.ReorderSteps(ctx, func(n int) []int { return []int{3, 1, 2} })

// History, per job or across every job at once.
entries, _ := job.History(ctx, 50)
recent, _ := srv.JobHistory(ctx, 200)
failed, _ := srv.SearchJobHistory(ctx, gosmo.JobHistoryFilter{
	Since: since, Outcomes: []gosmo.JobOutcome{gosmo.JobOutcomeFailed},
})
```

`JobStep.LastRunDate` is when the step last ran (zero — test with `IsZero()` —
for a step that never has), and `LastRunElapsed` is `LastRunDuration` decoded:
the raw field is msdb's `HHMMSS` integer, so `10230` is 1h 02m 30s, not 10230
seconds. Display code should use `LastRunElapsed`.

msdb has no procedure that renumbers a step in place, so a move is a delete
followed by an insert at the target position — which is why `JobStep` carries
the step's whole definition (proxy, additional parameters, CmdExec success
code, target server, run-as user, OS priority) and not just the fields a UI
shows: all of it has to survive the round trip. `sp_add_jobstep` renumbers
every later step *and* follows their "go to step N" references, but
`sp_delete_jobstep` clears such a reference instead of following it, so
`ReorderSteps` rewrites every reference itself afterwards, through
`JobStep.SetFlow`. `ReorderSteps` needs a job read with `JobByName` — the step
listing is by `job_id`, which a bare `srv.JobRef(name)` handle does not carry.

The whole reorder goes to the server as **one transactional batch**, so a job
is either in the requested order or in the order it started in, and never in
the state between a step's delete and its re-insert — where the step exists
nowhere but in gosmo's memory. The step listing that decides the order is
read outside that transaction, so a concurrent edit of the same job is still
last-writer-wins: the batch makes the reorder atomic, not serializable.
Under `WithScript`, after other step writes were collected, that listing is
stale: `ReorderStepsFrom` takes the steps from the caller instead.

`Job.CurrentState` is Agent's own `job_state`, read from
`xp_sqlagent_enum_jobs` — the value SSMS's Job Activity Monitor displays.
Agent keeps it in memory and msdb has no column for it, so a job the read
does not cover falls back to a `sysjobactivity`-derived value where only
`JobStateExecuting` and `JobStateIdle` can be told apart. That happens with
Agent stopped, and for every login but `sysadmin` (the extended procedure has
no grants); a job listing has to survive both rather than fail.
`JobStateUnknown` is what a multi-server job Agent does not run itself
reports.

msdb grants its Agent roles none of the tables the job, step, history and
schedule reads join — only `sysjobs_view`, `sysschedules_localserver_view`,
`syscategories` and the `sp_help_*` procedures. So each of those reads is one
batch (`agentRead`) that a sysadmin answers from the tables and anyone else
from the procedures, their result sets captured with `INSERT ... EXECUTE` into
table variables and joined back into the same select list; the procedures
apply msdb's visibility (SQLAgentUserRole its own jobs, Reader and Operator
every one). `sp_help_job` itself cannot be captured — it nests an
`INSERT ... EXECUTE` of its own — hence `sp_help_jobserver` per job for the
last run. A non-sysadmin's step reads no `additional_parameters`, and no proxy
name the login is not granted: `JobStep.HasHiddenProxy` tells such a step from one
with no proxy, and `ReorderSteps` puts it back by `ProxyID`.

`JobStepDefinition`'s two string fields read an empty value differently, because
msdb does: an empty `Database` means "leave the step's database alone"
(`sp_update_jobstep` accepts `N''` for `@database_name` and changes nothing),
while an empty `OutputFileName` is sent and *does* clear the step's output
file. There is no way to null the step's database through msdb at all.

#### Shared schedules

A schedule is an object in its own right, shared by any number of jobs —
`Job.AddSchedule` creates one from the same `CreateScheduleRequest` and
attaches it in a single step, while
`AttachSchedule`/`DetachSchedule` wire up (or unwire) one that already
exists without creating or deleting it.

**Schedule names are not unique.** `msdb.dbo.sysschedules.name` has no
constraint, and SSMS's New Job ▸ Schedules makes one schedule per job, so
several jobs scheduled "Daily" mean several schedules named `Daily`. msdb
refuses a by-name `sp_attach_schedule`, `sp_update_schedule` or
`sp_delete_schedule` that matches more than one (Msg 14371);
`sp_detach_schedule` resolves the name within the job only. So the
`schedule_id` is the identity: `ScheduleByID` reads by it, `ScheduleByName`
returns an error wrapping `ErrAmbiguous` for a shared name rather than an
arbitrary match, `CreateSchedule` reads back the schedule it made through
`sp_add_schedule`'s `@schedule_id OUTPUT` — `AddSchedule` likewise through
`sp_add_jobschedule`'s, its fallback handle carrying the id — and every write
sends `@schedule_id` whenever the `*Schedule` carries one.

```go
sched, _ := srv.CreateSchedule(ctx, gosmo.CreateScheduleRequest{
    Name:            "Weeknights at 2am",
    Enabled:         true,
    FreqType:        gosmo.FreqWeekly,
    FreqInterval:    gosmo.WeekdayMonday | gosmo.WeekdayTuesday | gosmo.WeekdayWednesday |
                     gosmo.WeekdayThursday | gosmo.WeekdayFriday,
    FreqSubdayType:  gosmo.SubdayOnce,
    ActiveStartTime: 20000, // HHMMSS — 02:00:00
})

job.AttachSchedule(ctx, sched) // by sched.ID
// "Occurs every week on Monday, Tuesday, Wednesday, Thursday, Friday at
// 02:00:00. Schedule is active from 2026-07-28."
fmt.Println(sched.Description())

jobs, _ := sched.Jobs(ctx) // which jobs this schedule drives
```

#### Alerts and operators

```go
op, _ := srv.CreateOperator(ctx, gosmo.CreateOperatorRequest{
    Name:         "DBA on call",
    Enabled:      true,
    EmailAddress: "dba@example.com",
})

alert, _ := srv.CreateAlert(ctx, gosmo.CreateAlertRequest{
    Name:     "Severity 17+",
    Enabled:  true,
    Severity: 17,
})
alert.Notify(ctx, op.Name, gosmo.NotifyMethodEmail)
alert.Alter(ctx, gosmo.AlertChanges{JobName: new("NightlyBackup")}) // run a job in response

// The "referenced by" direction, for an operator's properties page.
alerts, _ := op.NotifyingAlerts(ctx)
notified, _ := op.NotifyingJobs(ctx)

// Only the alerts gosmo can fully manage (no WMI, no perf counters).
manageable, _ := srv.EventAlerts(ctx)
```

#### Categories

```go
cats, _ := srv.Categories(ctx, gosmo.CategoryClassJob)
cat, _ := srv.CategoryByName(ctx, gosmo.CategoryClassJob, "Nightly")
srv.CreateCategory(ctx, gosmo.CreateCategoryRequest{Class: gosmo.CategoryClassAlert, Name: "Storage"})
srv.CategoryRef(gosmo.CategoryClassAlert, "Storage").Drop(ctx)
```

### Always On availability groups

The whole SSMS Always On node — the group, its replicas, the per-database
synchronization state, and the listeners clients connect through.

| SSMS equivalent                   | gosmo                                                        |
| --------------------------------- | ------------------------------------------------------------ |
| Availability Groups node          | `srv.AvailabilityGroups(ctx)` / `srv.AvailabilityGroupRef(name)` (no-I/O handle) / `srv.AvailabilityGroupByName(ctx, name)` |
| Availability Replicas node        | `ag.Replicas(ctx)` → `[]*AvailabilityReplica`                    |
| Availability Databases node       | `ag.Databases(ctx)` → `[]*AvailabilityDatabase` (queue sizes, rates, `SecondaryLagSeconds`, last sent/received/hardened/redone/commit times) |
| Availability Group Listeners node | `ag.Listeners(ctx)` → `[]*AvailabilityGroupListener` (with their IP configurations) |
| Group properties                  | `ag.SetAutomatedBackupPreference(ctx, p)` / `SetFailureConditionLevel(n)` / `SetHealthCheckTimeout(ms)` / `SetDBFailover(on)` / `SetDTCSupport(perDB)` / `SetRequiredSynchronizedSecondariesToCommit(n)` |
| Replica properties                | `r.SetAvailabilityMode(ctx, m)` / `SetFailoverMode(m)` / `SetSeedingMode(m)` / `SetSessionTimeout(s)` / `SetBackupPriority(n)` / `SetPrimaryRoleAllowConnections(m)` / `SetSecondaryRoleAllowConnections(m)` |
| Read-only routing                 | `r.SetReadOnlyRoutingURL(ctx, url)` / `r.SetReadOnlyRoutingList(ctx, list)` / `r.ReadOnlyRoutingList(ctx)` |
| Add / remove a replica            | `ag.AddReplica(ctx, spec)` / `ag.RemoveReplica(ctx, serverName)` / `r.Drop(ctx)` |
| Add / remove a database           | `ag.AddDatabase(ctx, name)` / `ag.RemoveDatabase(ctx, name)`            |
| Join / unjoin on a secondary      | `ag.JoinDatabase(ctx, name)` / `ag.UnjoinDatabase(ctx, name)`           |
| Suspend / resume data movement    | `ag.SuspendDatabase(ctx, name)` / `ag.ResumeDatabase(ctx, name)`        |
| Listeners                         | `ag.AddListener(ctx, spec)` / `ag.AddListenerIP(ctx, dns, ip)` / `ag.SetListenerPort(ctx, dns, port)` / `ag.RemoveListener(ctx, dns)` |
| New Availability Group wizard     | `srv.CreateAvailabilityGroup(ctx, req)` / `ag.Join(ctx, clusterType)` / `ag.GrantCreateAnyDatabase(ctx)` / `ag.DenyCreateAnyDatabase(ctx)` |
| Failover / forced failover        | `ag.Failover(ctx)` / `ag.ForceFailoverAllowDataLoss(ctx)`           |
| Drop                              | `ag.Drop(ctx)`                                                   |

**Read from the primary when the answer has to be complete.**
`sys.availability_groups` and `sys.availability_replicas` are cluster-wide
metadata and agree on every replica, but the `sys.dm_hadr_*` DMVs describe
only what *this* instance can currently see — most visibly, per-database
queue sizes and commit times are populated only for databases the local
instance actually hosts. `ag.PrimaryReplicaServerName` and
`ag.IsLocalPrimary()` are there so a caller can tell where it is and follow
the primary; an empty `PrimaryReplicaServerName` means "unknown from here",
not "no primary exists".

Through a listener the pool reconnects to the new primary after a failover,
while `srv.Name()` keeps the name read at connect. `ag.LocalServerName` is the
instance that answered the group read, which `IsLocalPrimary()` compares with;
`srv.CurrentName(ctx)` asks the same outside a group read.

A `CONFIGURATION_ONLY` replica takes only an endpoint URL and a session
timeout, and an existing replica cannot be changed to or from that mode: remove
it and add it again.

Setting a group up needs two things below it, both also new here: every
instance must have a **database mirroring endpoint** started with `CONNECT`
granted to the other instances' service accounts, and — for certificate
authentication — each instance needs the others' public **certificates**.

### Replication (read-only)

What SSMS's Replication folder and Replication Monitor show; nothing here
configures replication (`replication.go`, `replication_subscription.go`,
`replication_monitor.go`).

| SSMS equivalent                     | gosmo                                                        |
| ----------------------------------- | ------------------------------------------------------------ |
| Distributor / publisher configuration | `srv.ReplicationInfo(ctx)` — distributor, distribution databases (`msdb..MSdistributiondbs`), registered publishers (`MSdistpublishers`), published and distribution databases |
| Local Publications                  | `srv.LocalPublications(ctx)` / `db.Publications(ctx)` / `db.PublicationByName(ctx, name)` → `[]*Publication` (snapshot, transactional, peer-to-peer, merge) |
| Publication › Articles              | `pub.Articles(ctx)` → `[]*Article` (source, destination, row filter or filter procedure, merge `JoinFilters`, `SchemaOption.Options()`) |
| Publication › Subscriptions         | `pub.Subscriptions(ctx)` → `[]*Subscription`, as the publisher records them |
| Local Subscriptions                 | `srv.LocalSubscriptions(ctx)` / `db.LocalSubscriptions(ctx)` → `[]*LocalSubscription`, from the subscriber's own tables |
| Replication Monitor › publishers    | `srv.MonitorPublishers(ctx)` → `[]MonitorPublisher` (`sp_replmonitorhelppublisher`; none on a non-distributor) |
| Replication Monitor › publications / subscriptions | `dd.MonitorPublications(ctx)` / `dd.MonitorSubscriptions(ctx)` → status, `MonitorWarning`, latency, thresholds, performance (`sp_replmonitorhelppublication` / `…subscription`), on a `*DistributionDatabase` from `ReplicationInfo`, or `srv.DistributionDatabaseRef(name)` for a login that cannot read msdb's distributor tables (`DistributorDetailsHidden`; the names are in `ReplicationInfo.Databases`) |
| Replication Monitor › agents, history | `dd.Agents(ctx)` → `[]*ReplicationAgent` with the last run; `agent.Sessions(ctx, hours, gosmo.AllReplSessions)` (or `FailedReplSessions`) / `agent.SessionActions(ctx, session)` (`sp_MSenum_*`, `_s`, `_sd`) |
| Error details                       | `dd.Errors(ctx, id)` → `[]ReplicationError` (`sp_MSget_repl_error`) |
| Monitor rights                      | `dd.CanMonitor(ctx)` — sysadmin, or db_owner/`replmonitor` in the distribution database |

**Every read finds nothing, without an error, where replication made no
tables** — each asks `OBJECT_ID` before naming one. Azure SQL Database is
refused (`ErrUnsupportedVersion`). `sys.databases.is_subscribed` stays 0 for
a pull subscriber, so local subscriptions are found by the subscriber tables a
database holds, not by that flag. Server names compare case-insensitively:
replication stores each row with whatever spelling `@@SERVERNAME` had.

**The monitor reads go through procedures, never the `MS*` tables**:
`replmonitor` has no `SELECT` on `MS*_agents`/`_history`, only the procedures
that check the role themselves. Their result sets are read by column name
(`namedRow`), and the `sp_MSenum_*` times arrive as
`fn_replformatdatetime` text (`parseReplTime`).

### Full-Text Search

What SSMS shows under a database's Storage › Full Text Catalogs / Full Text
Stoplists / Search Property Lists, and of a table's full-text index
(`fulltext.go` reads, `fulltext_write.go` writes, `scripter_fulltext.go`
scripts). Each family has a `Ref` handle — `db.FullText().CatalogRef(name)`,
`db.FullText().StoplistRef(name)`, `db.FullText().SearchPropertyListRef(name)`,
`tbl.FullTextIndexRef()` (a table has at most one; works from a `TableRef`) —
and every write addresses its object by name, so a handle is enough.

| SSMS equivalent                     | gosmo                                                        |
| ----------------------------------- | ------------------------------------------------------------ |
| Is Full-Text installed; `sp_fulltext_service` settings | `srv.FullTextInfo(ctx)` → `Installed`, `LoadOSResources`, `VerifySignature`, `UpgradeOption`, `Languages` (`sys.fulltext_languages`), `DocumentTypes` (`sys.fulltext_document_types`) |
| Full Text Catalogs                  | `db.FullText().Catalogs(ctx)` / `db.FullText().CatalogByName(ctx, name)` → `[]*FullTextCatalog` with the `FULLTEXTCATALOGPROPERTY` counters (items, unique keys, size, populate status, merge, last population) |
| Catalog › Tables/Views              | `cat.Indexes(ctx)` → `[]*FullTextIndex` |
| Full Text Stoplists                 | `db.FullText().Stoplists(ctx)` / `db.FullText().StoplistByName(ctx, name)`; `list.Stopwords(ctx)` → `[]FullTextStopword` |
| Search Property Lists               | `db.FullText().SearchPropertyLists(ctx)` / `db.FullText().SearchPropertyListByName(ctx, name)`; `list.Properties(ctx)` → `[]SearchProperty` |
| Table › Full-Text index › Properties | `tbl.FullTextIndex(ctx)` (`ErrNotFound` without one; a `TableRef` is refused) / `db.FullText().Indexes(ctx)` → key index, catalog, filegroup, change tracking, stoplist (`StoplistKind` Off/System/User), property list, `IndexVersion` (2025), last crawl, the `OBJECTPROPERTYEX` `TableFulltext*` counters, `Columns` |
| Population in progress              | `idx.Populations(ctx)` → `[]FullTextPopulation` (`sys.dm_fts_index_population`) |
| New Full-Text Catalog               | `db.FullText().CreateCatalog(ctx, CreateFullTextCatalogRequest{Name, AccentSensitive *bool, IsDefault, Owner})` |
| Catalog › Rebuild / Optimize / default / owner / Delete | `cat.Rebuild(ctx, accentSensitive *bool)`, `cat.Reorganize(ctx)`, `cat.SetDefault(ctx)`, `cat.SetOwner(ctx, o)`, `cat.Drop(ctx)` |
| New Full-Text Stoplist              | `db.FullText().CreateStoplist(ctx, CreateFullTextStoplistRequest{Name, FromSystem \| From [+ FromDatabase], Owner})` |
| Stoplist › words / owner / Delete   | `list.AddStopword(ctx, word, language)`, `DropStopword`, `DropLanguageStopwords(ctx, language)`, `DropAllStopwords`, `SetOwner`, `Drop` — a language is an LCID (`"1033"`, `"0x0409"`, `"0"` neutral) or a name |
| New Search Property List            | `db.FullText().CreateSearchPropertyList(ctx, CreateSearchPropertyListRequest{Name, From [+ FromDatabase], Owner})` |
| Property list › properties / owner / Delete | `pl.AddProperty(ctx, SearchProperty{Name, SetGUID, IntID, Description})`, `pl.DropProperty(ctx, name)`, `SetOwner`, `Drop` |
| Table › Full-Text index › Define    | `tbl.CreateFullTextIndex(ctx, CreateFullTextIndexRequest{Columns []FullTextIndexColumnSpec, KeyIndex, Catalog, FileGroup, ChangeTracking, NoPopulation, StoplistOff \| Stoplist, SearchPropertyList})` |
| Full-Text index › Enable/Disable, Track Changes, columns, stoplist, property list | `idx.Enable`, `Disable`, `SetChangeTracking(ctx, ct)`, `AddColumn(ctx, spec, pop)`, `DropColumn(ctx, name, pop)` (`gosmo.FullTextRepopulate` / `FullTextNoPopulation`), `SetStoplist(ctx, kind, name)`, `SetSearchPropertyList(ctx, name)` (`""` is OFF) |
| Start Full/Incremental Population, Apply Tracked Changes, Stop | `idx.StartPopulation(ctx, FullTextPopulationFull \| Incremental \| Update)`, `StopPopulation`, `PausePopulation`, `ResumePopulation`, `Drop` |

**An instance without the component reads empty, not failed** — the catalog
views exist either way, and `FullTextInfo.Installed` is what tells "none" from
"can't have any". **`Populations` is a separate read** because the DMV needs
VIEW SERVER STATE (VIEW SERVER PERFORMANCE STATE from 2022): folded into the
index read it would fail the index for every other login. **A stoplist or
search property list statement must end in a semicolon** (Msg 10736), so those
writes carry one and nothing else does. **None of the writes may run in a user
transaction** — keep them out of `Server.Transaction`. **A script's ADDs are
guarded one by one**: adding a word the stoplist already has fails (Msg 30033),
so a re-run would stop at the first. No family has `DROP … IF EXISTS`; the
DROP script tests the catalog view instead. **Who may drop one** is
`DatabaseCapabilities`' to answer: `ALTER ANY FULLTEXT CATALOG` (one right for
all three families, in `ProbedDatabasePermissions`) or `CONTROL` on the
catalog, stoplist or list itself — `DatabaseSecurableFullTextCatalog`,
`…FullTextStoplist`, `…SearchPropertyList` (classes 23, 29, 31) in the
per-securable block, which reads 1 for its owner. **Who may create and alter
one** (2026-10-08, majors 14 and 17): `CREATE FULLTEXT CATALOG` (in
`ProbedDatabasePermissions`) creates all three; the effective `ALTER` on the
securable runs its ALTERs, except `AS DEFAULT`, which needs `ALTER ANY
FULLTEXT CATALOG`; and `REFERENCES` on it (in `ProbedSecurablePermissions`)
is what naming it in a full-text index needs beside `ALTER` on the table —
`ALTER` on the database and `ALTER ANY FULLTEXT CATALOG` read 0 for it and are
refused.

### Certificates and the database master key

| SSMS equivalent                  | gosmo                                                    |
| -------------------------------- | -------------------------------------------------------- |
| Security → Certificates          | `db.Certificates(ctx)` / `db.CertificateByName(ctx, name)` / `db.CertificateRef(name)` |
| Security → Asymmetric Keys       | `db.AsymmetricKeys(ctx)` / `db.AsymmetricKeyByName(ctx, name)` / `db.AsymmetricKeyRef(name)` |
| Security → Symmetric Keys        | `db.SymmetricKeys(ctx)` / `db.SymmetricKeyByName(ctx, name)` (`ErrNotFound` on absence) / `db.SymmetricKeyRef(name)` |
| New / drop certificate           | `db.CreateCertificate(ctx, gosmo.CreateCertificateRequest{...})` / `cert.Drop(ctx)` |
| Database master key              | `db.HasMasterKey(ctx)` / `db.CreateMasterKey(ctx, req)` / `db.EnsureMasterKey(ctx, password)` (creates it only when absent; under `WithScript` the check is real and only the `CREATE` is captured) |
| Master key properties / regenerate | `db.MasterKey(ctx)` (`ErrNotFound` when absent or invisible) / `mk.Regenerate(ctx, password, gosmo.MasterKeyRegenerate, openPassword)` (or `MasterKeyForceRegenerate`) |
| Master key encryptions / backup  | `mk.AddEncryption(ctx, enc, openPassword)` / `mk.DropEncryption(ctx, ...)` (service master key or password) / `mk.Backup(ctx, file, password, openPassword)` / `mk.Drop(ctx)` — `openPassword` opens a key the service master key no longer encrypts |
| Back up a certificate            | `cert.Backup(ctx, gosmo.CertificateBackupSpec{...})` — files on the *server*, private key optional |
| Remove a private key             | `cert.RemovePrivateKey(ctx)` / `asymKey.RemovePrivateKey(ctx)` — irreversible; there is no `BACKUP ASYMMETRIC KEY` |
| Change owner                     | `cert.SetOwner(ctx, u)` / `asymKey.SetOwner(ctx, u)` / `symKey.SetOwner(ctx, u)` — `ALTER AUTHORIZATION`, which drops the object's explicit permissions |
| Keys held by an EKM provider     | `CreateAsymmetricKeyRequest.FromProvider` / `CreateSymmetricKeyRequest.FromProvider` (`gosmo.ProviderKey`) — not run live; no test instance has a provider |
| Module signatures                | `db.StoredProcedureRef(schema, module).AddSignature(ctx, gosmo.Signer{...}, gosmo.PlainSignature)` (or `CounterSignature`) (also `UserDefinedFunctionRef`, `TriggerRef`) / `.DropSignature(ctx, ...)` / `db.SignaturesOn(ctx, schema, module)` / `cert.SignedModules(ctx)` / `asymKey.SignedModules(ctx)` |
| Export the public certificate    | `cert.Encoded(ctx)` → `[]byte` (`CERTENCODED`)               |
| Import it on another instance    | `CreateCertificateRequest.FromBinary` (`CREATE CERTIFICATE ... FROM BINARY`, every supported version) |
| New / drop asymmetric key        | `db.CreateAsymmetricKey(ctx, gosmo.CreateAsymmetricKeyRequest{...})` (generated: `WITH ALGORITHM`) / `key.Drop(ctx)` |
| New / drop symmetric key         | `db.CreateSymmetricKey(ctx, gosmo.CreateSymmetricKeyRequest{...})` (`KEY_SOURCE` / `IDENTITY_VALUE` optional) / `key.Drop(ctx)` |
| Symmetric key → Encryption       | `key.AddEncryption(ctx, enc, dec)` / `key.DropEncryption(ctx, enc, dec)` — `dec` opens the key; OPEN, ALTER and CLOSE go as one batch on one connection |
| Script as CREATE / DROP          | `sc.ScriptCertificate(ctx, name)` — `FROM BINARY` of the public certificate; the private key is not scripted |
| Script asymmetric key            | `sc.ScriptAsymmetricKey(ctx, name)` — `WITH ALGORITHM` and owner: a new key pair, since neither half can be scripted back |
| Script symmetric key             | `sc.ScriptSymmetricKey(ctx, name)` — `WITH ALGORITHM`, owner and every `ENCRYPTION BY`, passwords as placeholders: a new key, since neither the material nor `KEY_SOURCE`/`IDENTITY_VALUE` can be read back |

`Encoded` and `FromBinary` are the pair that moves a certificate between
instances **without filesystem access on either host**. The documented route
is `BACKUP CERTIFICATE` to a file, copy the file, `CREATE CERTIFICATE FROM
FILE` — which a client library cannot do. Only the ASN.1-encoded *public*
certificate crosses the wire, which is what makes this safe over an ordinary
connection, and it is enough for database mirroring endpoints, where each
instance keeps its own key pair and holds only its peers' public
certificates.

`CertificateByName` reports a certificate that isn't there as an error
wrapping `ErrNotFound`, like every other by-name lookup — it answered
`(nil, nil)` until 2026-09-22. See [Errors](#errors).

### Database mirroring endpoints

| SSMS equivalent                | gosmo                                                     |
| ------------------------------ | --------------------------------------------------------- |
| Server Objects → Endpoints     | `srv.DatabaseMirroringEndpoint(ctx)` → `*DatabaseMirroringEndpoint` |
| New endpoint                   | `srv.CreateDatabaseMirroringEndpoint(ctx, gosmo.CreateDatabaseMirroringEndpointRequest{...})` |
| Start / stop / drop            | `e.Start(ctx)` / `e.Stop(ctx)` / `e.Drop(ctx)`                      |
| Grant CONNECT to a peer's login | `e.GrantConnect(ctx, login)`                                   |
| The `TCP://host:port` form     | `e.URL()`                                                  |

An instance can have **at most one** database mirroring endpoint, whatever
it is called and however many availability groups use it — a server rule,
not a convention. A second availability group over the same pair of
instances reuses the first one's endpoint and port, so code that sets a
group up should read the endpoint before considering creating one. An
endpoint left `STOPPED` is the usual reason a replica that looks correctly
configured never synchronizes.

### Endpoints

`DatabaseMirroringEndpoint` above is one endpoint of one kind. `Endpoint` is
any row of `sys.endpoints`, whatever its protocol and payload — SSMS's Server
Objects → Endpoints folder in full.

| SSMS equivalent                 | gosmo                                                     |
| ------------------------------- | --------------------------------------------------------- |
| Server Objects → Endpoints      | `srv.Endpoints(ctx)` / `srv.EndpointByName(ctx, name)` |
| Start / stop / disable          | `ep.SetState(ctx, gosmo.EndpointStarted \| gosmo.EndpointStopped \| gosmo.EndpointDisabled)` |
| Drop                            | `ep.Drop(ctx)`                                                |
| Mirroring detail                | `ep.MirroringDetail(ctx)` → `*DatabaseMirroringEndpoint`      |
| Service Broker detail           | `ep.ServiceBrokerDetail(ctx)` → `*ServiceBrokerEndpointDetail` |

Type-specific detail is read on demand rather than in the listing, so
enumerating every endpoint costs one query rather than three.

The five built-in endpoints — the Dedicated Admin Connection, TSQL Local
Machine, TSQL Named Pipes, TSQL Default TCP and TSQL Default VIA, all with
`endpoint_id` below 65536 — cannot be altered or dropped. `SetState` and
`Drop` return `ErrSystemEndpoint` for them, because SQL Server's own refusal
names neither the endpoint nor the reason. There is deliberately no
`srv.EndpointRef(name)` no-I/O handle for this family: `IsSystem` is derived
from the scanned id, so such a handle would carry id 0 and refuse every write
on itself.

### Audits and audit specifications

SSMS's Security → Audits and Security → Server Audit Specifications. An audit
is the destination — a file, the Windows Application log or the Security log
— and a specification names the action groups written to it.

| SSMS equivalent                | gosmo                                                      |
| ------------------------------ | ---------------------------------------------------------- |
| Security → Audits              | `srv.ServerAudits(ctx)` / `srv.ServerAuditByName(ctx, name)` / `srv.ServerAuditRef(name)` (no-I/O handle) |
| New audit                      | `srv.CreateServerAudit(ctx, gosmo.ServerAuditDefinition{...})`         |
| Alter / rename / drop          | `a.Alter(ctx, spec)` / `a.Rename(ctx, newName)` / `a.Drop(ctx)`          |
| Enable / disable               | `a.SetEnabled(ctx, on)`                                          |
| Is it running, and to which file | `a.Status(ctx)` → `*ServerAuditStatus`                       |
| Security → Server Audit Specifications | `srv.ServerAuditSpecifications(ctx)` / `...ByName(ctx, name)` / `srv.ServerAuditSpecificationRef(name)` |
| New specification              | `srv.CreateServerAuditSpecification(ctx, gosmo.CreateServerAuditSpecificationRequest{...})` |
| Add / drop action groups       | `spec.AddActionGroups(ctx, g...)` / `spec.DropActionGroups(ctx, g...)` |
| Point it at another audit      | `spec.SetAudit(ctx, auditName)`                                  |
| Enable / disable / drop        | `spec.SetEnabled(ctx, on)` / `spec.Drop(ctx)`                      |
| What can be audited            | `srv.AuditActionGroups(ctx)`                                   |
| Database → Security → Database Audit Specifications | `db.DatabaseAuditSpecifications(ctx)` / `...ByName(ctx, name)` / `db.DatabaseAuditSpecificationRef(name)` |
| New database specification     | `db.CreateDatabaseAuditSpecification(ctx, gosmo.CreateDatabaseAuditSpecificationRequest{...})` |
| Add / drop groups and actions  | `spec.AddActions(ctx, groups, actions)` / `spec.DropActions(ctx, groups, actions)` |
| What can be audited in a database | `srv.DatabaseAuditActionGroups(ctx)` / `srv.DatabaseAuditActions(ctx)` |

**Every write but the state toggle needs the object disabled**, and both
types handle that themselves: SQL Server refuses `ALTER` and `DROP` on an
enabled audit ("This command requires audit to be disabled") and on an
enabled specification. Each write disables, applies, re-enables — and only if
it was the one that disabled — and restores the state on the failure path
too. `a.WithDisabled(ctx, fn)` and `spec.WithDisabled(ctx, fn)` expose that
for a caller making several changes at once.

**A repair that fails is reported, never dropped.** The re-enable above, an
event session's restart after its stop window, and the access-mode repair of
a forced `Drop`/`Detach`/`Rename` or a `Restore` with
`CloseExistingConnections` cut short all run through one helper (`repair`,
`server.go`: off the caller's cancellation, ten seconds). When the write
failed and the repair failed too, the result is `errors.Join(writeErr,
*RepairError)` — the write's error first, the repair's message saying what was
left (`database "x" may still be SINGLE_USER…`). A caller that shows a
cancellation as just "cancelled" looks for the `*RepairError` with
`errors.AsType`.

Two details do not follow from the catalog. The constants
(`AuditToApplicationLog`, `AuditFailureShutdown`, …) are `type_desc` values,
not T-SQL keywords — `APPLICATION LOG` is written `TO APPLICATION_LOG` and
`SHUTDOWN SERVER INSTANCE` as `ON_FAILURE = SHUTDOWN` — so never build a
statement out of one. And the two size limits disagree on their sentinel:
`MaxFileSize` uses 0 for UNLIMITED, `MaxRolloverFiles` uses
`gosmo.AuditUnlimited`.

`ServerAuditSpecification.AuditName` is empty for an orphaned specification:
dropping an audit a specification still references succeeds and leaves the
`audit_guid` pointing at nothing. The same holds for
`DatabaseAuditSpecification.AuditName`.

A **database** audit specification is not the server one with a different
keyword. It records individual actions on securables as well as action
groups, so a clause is either `ADD (SCHEMA_OBJECT_ACCESS_GROUP)` or
`ADD (SELECT ON OBJECT::[dbo].[T] BY [public])` — hence
`DatabaseAuditAction` and the paired `AddActions`/`DropActions` in place of
the server half's group-only `AddActionGroups`/`DropActionGroups`. The two
halves of an action clause quote in opposite ways: the action name and the
securable class are keywords and are charset-checked, the securable and the
principal are identifiers and are bracket-quoted.

### Extended Events

SSMS's Management → Extended Events → Sessions, Watch Live Data's source, and
the library the New Session dialog picks from. `extended_events.go` (model,
catalog), `extended_events_script.go` (DDL, scripter), `extended_events_read.go`
(target readers, event XML), `extended_events_templates.go` (XEvent Profiler
specs, New Session templates, target builders).

| SSMS equivalent                  | gosmo                                                      |
| -------------------------------- | ---------------------------------------------------------- |
| Extended Events → Sessions       | `srv.XEvents().Sessions(ctx)` / `srv.XEvents().SessionByName(ctx, name)` / `srv.XEvents().SessionRef(name)` (no-I/O handle) — each with its `Events` and `Targets` |
| New session                      | `srv.XEvents().CreateSession(ctx, gosmo.EventSessionDefinition{...})`   |
| Properties → OK                  | `es.Alter(ctx, spec)` — the minimal ADD/DROP diff against the catalog; start from `es.Definition()` |
| Start / Stop / Delete            | `es.Start(ctx)` / `es.Stop(ctx)` / `es.Drop(ctx)`              |
| Running state, dropped events, current file | `es.Status(ctx)` → `*EventSessionStatus`            |
| Script Session as CREATE         | `NewServerScripter(srv, opts).ScriptEventSession(ctx, name)`   |
| View Target Data (event_file)    | `srv.XEvents().ReadFile(ctx, es.EventFilePattern(), cursor, max)` — incremental by `EventFileCursor` |
| One event out of a busy file set (system_health's deadlocks) | `srv.XEvents().ReadFileEvents(ctx, pattern, cursor, max, []string{"xml_deadlock_report"})` — filtered by the server on `object_name` |
| A deadlock graph                 | `gosmo.DecodeDeadlockReport(b)` → `*DeadlockReport` (victims, processes with their frames, resources with owners and waiters) — an `xml_report` value or an `.xdl` file (`deadlock_report.go`) |
| View Target Data (ring_buffer)   | `es.ReadRingBuffer(ctx)` → `*RingBufferData`                  |
| The .xel files of an event_file  | `srv.XEvents().Files(ctx, pattern)` — oldest first, via `EnumFileSystem`; a cursor into a file rollover deleted fails `errors.Is(err, gosmo.ErrEventFileGone)` |
| Add a target                     | `es.AddTarget(ctx, gosmo.EventFileTarget(name, mb, files))` / `gosmo.RingBufferTarget(kb)` — no stop needed |
| XEvent Profiler (Standard / TSQL) | `gosmo.XEProfilerStandard()` / `gosmo.XEProfilerTSQL()` — SSMS's definitions as specs, no target |
| New Session → Template           | `gosmo.XESessionTemplates()` — name, category, description and a fresh nameless spec each; reconstructed, not copied from SSMS's .xml files, and each checked live to read back unchanged |
| Event XML a caller already holds | `gosmo.DecodeEventXML(b)` / `gosmo.DecodeRingBuffer(b)`         |
| The event / action / target library | `srv.XEvents().Packages(ctx)` / `srv.XEvents().Objects(ctx, kind)` (a pred_source's value type in `TypeName`) / `srv.XEvents().ObjectColumns(ctx, pkg, obj)` / `srv.XEvents().MapValues(ctx, pkg, map)` — cached per `Server` |
| Azure SQL Database (database-scoped) | `db.XEvents().Sessions(ctx)` / `.SessionByName` / `.SessionRef` / `.CreateSession` — the same facet type, `es.Database()` non-nil, `ON DATABASE` |

**Live data is polled from a target**, never read from the XE stream SSMS
uses (`sys.fn_MSxe_read_event_stream` is undocumented, and so is its binary
format). An `event_file` read resumes exactly from its cursor; a
`ring_buffer` is re-read whole and new events are told apart by `XEvent.Seq`,
the `package0.event_sequence` action.

**Every WITH option but STARTUP_STATE is refused on a running session** (Msg
25707). `Alter` stops the session around such a change and restarts it, on the
failure path too — the audit's disable window. Adding and dropping events and
targets needs no stop, but events and targets cannot share one statement, so
`Alter` emits one per group.

`EventSessionDefinition`'s zero values: `RetentionMode`, `MaxDispatchLatency`,
`MaxMemory` and `MemoryPartitionMode` at zero mean "server default" on a create
and "leave alone" on an alter; INFINITE latency is `gosmo.XEInfinite`, which
is what a catalog 0 reads as through `es.Definition()`.

### Credentials

SSMS's Security → Credentials, and the identity a login can be mapped to.

| SSMS equivalent           | gosmo                                                |
| ------------------------- | ---------------------------------------------------- |
| Security → Credentials    | `srv.Credentials(ctx)` / `srv.CredentialByName(ctx, name)` / `srv.CredentialRef(name)` (no-I/O handle) |
| New credential            | `srv.CreateCredential(ctx, gosmo.CreateCredentialRequest{Name, Identity, Secret, CryptographicProvider})` |
| Change identity or secret | `cred.Alter(ctx, gosmo.CredentialOptions{Identity, Secret})` — `Secret` is a `*string`, and nil **clears** the stored secret: `ALTER CREDENTIAL` resets both halves, so there is no form that changes the identity and keeps the secret |
| Drop                      | `cred.Drop(ctx)`                                        |
| Cryptographic providers   | `srv.CryptographicProviders(ctx)`                       |

**The secret is write-only.** `sys.credentials` never exposes it and there is
no read that does, which is why `Alter` takes a pointer rather than a string
and why a scripted credential carries a `<insert secret here>` placeholder
instead of a value it cannot know.

Database-scoped credentials are a separate securable with their own DDL, and
live on `*Database` rather than `*Server` — SSMS's *database* → Security →
Database Scoped Credentials. There is no `FOR CRYPTOGRAPHIC PROVIDER` form of
one, so `CreateDatabaseScopedCredentialRequest` has no provider field.

| SSMS equivalent                       | gosmo                                          |
| ------------------------------------- | ---------------------------------------------- |
| *db* → Security → Database Scoped Credentials | `db.DatabaseScopedCredentials(ctx)` / `db.DatabaseScopedCredentialByName(ctx, name)` / `db.DatabaseScopedCredentialRef(name)` (no-I/O handle) |
| New database scoped credential        | `db.CreateDatabaseScopedCredential(ctx, gosmo.CreateDatabaseScopedCredentialRequest{Name, Identity, Secret})` |
| Change identity or secret             | `dsc.Alter(ctx, identity, secret)` — same `*string`, same meaning |
| Drop                                  | `dsc.Drop(ctx)`                                   |

### Server triggers

Server-scope DDL and LOGON triggers — SSMS's Server Objects → Triggers.

| SSMS equivalent            | gosmo                                              |
| -------------------------- | -------------------------------------------------- |
| Server Objects → Triggers  | `srv.ServerTriggers(ctx)` / `srv.ServerTriggerByName(ctx, name)` / `srv.ServerTriggerRef(name)` |
| Enable / disable / drop    | `tr.SetEnabled(ctx, on)` / `tr.Drop(ctx)`                    |

A different family from `db.Triggers(ctx)`, which reads DML triggers on a table.
A trigger declared `FOR` a whole event group lists that group's individual
events in `Events`, which is what the catalog records; a CLR trigger's script
names the group as declared. `Definition` is empty
for an encrypted trigger and for a CLR one, which has no row in
`sys.server_sql_modules` at all.

### Database DDL triggers

The database-scope half of the same family — SSMS's *db* → Programmability →
Database Triggers. A third family from the two above: `db.Triggers(ctx)` reads
DML triggers on a table (`parent_class = 1`), `srv.ServerTriggers(ctx)` reads the
server-scope ones (`parent_class = 100`), and these are `parent_class = 0`.

| SSMS equivalent                        | gosmo                                        |
| -------------------------------------- | -------------------------------------------- |
| *db* → Programmability → Database Triggers | `db.DatabaseTriggers(ctx)` / `db.DatabaseTriggerByName(ctx, name)` / `db.DatabaseTriggerRef(name)` (no-I/O handle) |
| Enable / disable / drop                | `tr.SetEnabled(ctx, on)` / `tr.Drop(ctx)` |
| Script one                             | `sc.ScriptDatabaseTrigger(ctx, name)`             |

The scope keyword differs from the server family's and is not
interchangeable: `ENABLE`/`DISABLE`/`DROP TRIGGER ... ON DATABASE`, not `ON
ALL SERVER`. `Events` lists a declared event group's individual events, as the
catalog records them, and `Definition` is empty for an encrypted or CLR
trigger.

`db.ObjectTriggers(ctx, schema, name)` belongs to the DML family rather than this
one: it is `Table.Triggers` addressed by name, and the reader a view's INSTEAD
OF triggers previously had none of, `View` being a plain row struct with no
back-pointer to its database.

### Error log

| SSMS equivalent                  | gosmo                                        |
| -------------------------------- | -------------------------------------------- |
| Management → SQL Server Logs     | `srv.EnumErrorLogs(ctx, gosmo.ErrorLogSQLServer)` → `[]*ErrorLogFile` |
| Agent → Error Logs               | `srv.EnumErrorLogs(ctx, gosmo.ErrorLogAgent)`      |
| Open a log                       | `srv.ReadLog(ctx, logType, n, gosmo.LogSearch{})` → `[]*ErrorLogEntry` |
| ... filtered at the server        | `srv.ReadLog(ctx, logType, n, gosmo.LogSearch{Text1: ..., From: ..., To: ...})` |
| ... the SQL Server log, shorthand | `srv.ReadErrorLog(ctx, n)`                        |
| Recycle the log                  | `srv.CycleLog(ctx, logType)` (`srv.CycleErrorLog(ctx)` is the SQL Server-log shorthand) |

`ErrorLogType` is the log-type argument `xp_readerrorlog` and
`sp_enumerrorlogs` themselves take, so it passes straight through — which is
why the Agent log is readable through the same methods rather than a
second set of them. Log number 0 is the current log, 1 the most recent
archive, and so on.

`LogSearch` is `xp_readerrorlog`'s own arguments 3-6, with its semantics:
`Text1` and `Text2` are case-insensitive substrings **AND-ed together**, not
two alternatives, and `From`/`To` bound the entry timestamp. Filtering at the
server rather than in the caller is what makes the current log usable on a
busy instance, where it runs to tens of thousands of entries. A zero
`LogSearch` reads the whole file.

`xp_readerrorlog` is sysadmin's alone (Msg 229 for securityadmin and VIEW
SERVER STATE alike, verified on 13, 14 and 17). On that refusal `ReadLog`
reads through `sp_readerrorlog`, which admits securityadmin, VIEW SERVER
STATE and (2022 on) VIEW ANY ERROR LOG but passes on only the two strings,
so the date bounds are applied in Go, inclusive and cut to the second as the
server cuts them. Without any of those the error is `PermissionDenied`
(Msg 27219).

### Server filesystem

SMO's `Server.EnumDirectories`/`EnumFiles`, and the fixed-drive list behind
SSMS's file-browse dialogs.

| SSMS equivalent               | gosmo                                       |
| ----------------------------- | ------------------------------------------- |
| Browse a server-side folder   | `srv.EnumFileSystem(ctx, path)` → `[]*FileSystemEntry` |
| Drive list in a browse dialog | `srv.FixedDrives(ctx)` → `[]*FixedDrive`        |
| Does this path exist?         | `srv.FileSystemExists(ctx, path)` → `(exists, isDirectory bool, err error)` |
| Split or join a server path   | `gosmo.JoinServerPath(dir, file)` / `ServerPathDir` / `ServerPathBase` / `ServerPathExt` — no query |

Every path here is interpreted by the **server**, not by the process calling
gosmo — routinely two different machines with different path conventions,
which is the whole reason these exist rather than a caller using
`os.ReadDir`. Each reads `sys.dm_os_enumerate_filesystem` /
`sys.dm_os_enumerate_fixed_drives` on SQL Server 2017 and later, and falls
back to `xp_dirtree` / `xp_fixeddrives` otherwise. The fallback reports no
`Size` and no `LastModified`; an instance whose version gosmo has not
established takes it, since `xp_dirtree` exists everywhere and the DMV does
not.

The path functions follow the same rule without a query: they split on
either separator and join with the one `dir` already uses, never with the
client's `path/filepath`. `JoinServerPath` keeps a `dir` that already ends
in a separator as it is, so a root (`C:\`, `/`, `\\host\share\`) joins
exactly.

### Bulk copy

Streams rows into a table over the TDS bulk-copy protocol — the same fast
path `bcp` and SSMS's "Import Data" use, far faster than row-by-row
`INSERT`s.

```go
n, err := db.BulkInsert(ctx, gosmo.BulkCopy{
    Table:   "Orders",
    Columns: []string{"OrderID", "CustomerID", "OrderDate"},
    Options: gosmo.BulkOptions{TableLock: true},
}, gosmo.SliceRows(rows)) // or your own iter.Seq2[[]any, error], e.g. a CSV reader
```

Each value is checked and converted for its column before it is sent
(`BulkColumn.Converter`, `bulkvalue.go`), from a read of the target's
columns in the load's session: go-mssqldb alone wraps an int too big for its
column (300 into a tinyint loads 44), truncates a float bound for an int,
sends a varchar's UTF-8 bytes for the server to read in the database's code
page (`café` stored as `cafÃ©`), and drops a smalldatetime's seconds. A
refused value is a `*BulkValueError` naming the 1-based row and the column,
and the load copies nothing. A caller that wants to check without loading (a
dry run) builds the `BulkColumn` itself; the converter is idempotent, so
values it returned load unchanged. A column the catalog read does not list
is left to the server.

### Data-tier packages (`dac`, `dac/dacpac`, `dac/model`, `dac/bcp`, `dac/ddl`)

The container of a DACPAC or BACPAC, read and written without a server or the
driver: `dacpac.Open` lists the parts and the tables' data files, reads
`DacMetadata.xml` and `Origin.xml`, and gives out the model only after its
checksum; `dacpac.NewWriter` writes a package that Microsoft's sqlpackage reads,
taking data files compressed in parallel (`dacpac.Compress`). `dacpac.Limits` and
the checks in `Open` are for packages from untrusted places.

`model.Read` turns `model.xml` into a graph of elements and `Model.Write` writes it
back, byte for byte as Microsoft does, elements of unknown types included.
`model.View[model.Table](e)` gives an element as a struct with its defaults filled
in, and fails on anything it does not know; `Model.Check` lists all of that at
once. `Model.Index` follows references.

```go
r, err := p.OpenModel() // p is a *dacpac.Package
m, err := model.Read(r)
for _, e := range m.Elements {
    if e.Type == "SqlTable" {
        t, err := model.View[model.Table](e)
        // t.Name, t.Schema.Name, t.IsMemoryOptimized, t.Columns …
    }
}
```

`bcp` reads and writes the row files. `Reader` cuts a file into values, checked
against the columns that `Index.DataColumns` gives; `Layout.Decode` and `Encode`
turn a value into a Go one and back without loss, and `Layout.AppendRow` writes
rows as Microsoft's tool does.

```go
columns, err := m.Index().DataColumns(table) // table is a *model.Element
cols := make([]bcp.Column, len(columns))
for i, c := range columns {
    cols[i] = bcp.Column(c)
}
layout, err := bcp.NewLayout(cols)
r := bcp.NewReader(file, layout)
r.OpenFile = func(id string) (io.ReadCloser, error) { // a large varbinary(max)
    if part := data.Blob(id); part != nil { // data is the table's *dacpac.TableData
        return part.Open()
    }
    return nil, nil
}
for {
    row, err := r.Read() // io.EOF after the last row
    v, err := layout.Decode(0, row[0])
}
```

`ddl.New(m, target).Create(e)` gives the batches that create one element on a
version of SQL Server: schemas, types, tables, constraints, indexes, partitioning
and filegroups so far. It refuses with `ddl.ErrUnsupported` what it cannot write in
full, an attribute as much as an object. The order is the caller's.

`dac.Inspect(ctx, p)` does all of this to check a package: the checksum, every
row, every other part to its end. It lists the damage it finds, what of the model is
not known, and the rows of each table.

### Execute stored procedures

Runs a stored procedure as an RPC, so `OUTPUT` parameters and the return
status come back to the caller — unlike a plain `db.Exec`-style call.

```go
var rowsAffected int
result, err := db.ExecProc(ctx, "dbo", "usp_UpdateStock",
    gosmo.In("ProductID", 42),
    gosmo.Out("RowsAffected", &rowsAffected),
)
fmt.Println(result.ReturnStatus, rowsAffected)
```

---

## Errors

Every error is wrapped `gosmo: <what was being attempted>: %w`, including
the ones raised partway through reading a result set — so a cancellation
mid-scan names the operation it interrupted rather than arriving as a bare
`context deadline exceeded`.

`AsSQLError` unwraps a driver error into a structured `SQLError` — number,
severity class, state, originating procedure/line, and (for a batch that
raised more than one) the full `All` list — without callers needing to
import the underlying driver package themselves.

```go
if _, err := db.CreateTable(ctx, req); err != nil {
    if sqlErr, ok := gosmo.AsSQLError(err); ok {
        fmt.Println(sqlErr.Header(ctx)) // "Msg 2714, Level 16, State 6, Line 1"
    }
}
```

### Classifying a SQL Server error

Three predicates answer the questions a caller otherwise asks of message
text, keyed on error numbers so they hold on a server of any language:

- `ClassifyRefusal(err)` returns `PermissionDenied` (the server stated a
  denial: Msg 229, 230, 262, 297, 300, 916), `MissingOrDenied` (its
  deliberately ambiguous "does not exist or you do not have permission":
  1088, 3701, 5011, 15151, 15247) or `NotRefused`, with the message that said
  so. It reads the *first* qualifying message of the batch: the last is
  usually the contentless Msg 297 or 3013. `IsPermissionDenied` and
  `IsMissingOrDenied` are its two booleans. Nothing may narrow
  `MissingOrDenied` to either half — the server withholds which on purpose.
- `IsAlreadyExists(err)` — a CREATE refused because the name is taken
  (1801, 1913, 2714, 15023, 15025), in any message of the batch.
- `Mail.Send`'s known refusals wrap `ErrMailProfileInvalid`,
  `ErrMailNoDefaultProfile`, `ErrMailStopped` and `ErrMailXPsDisabled`.

### `ErrNotFound`

Every by-name lookup that reports absence as an error wraps `ErrNotFound`,
so "this object does not exist" is testable without matching on message
text:

```go
db, err := srv.DatabaseByName(ctx, "Sales")
switch {
case errors.Is(err, gosmo.ErrNotFound):
    // create it
case err != nil:
    return err // permission, connection, timeout — not absence
}
```

The distinction matters: a caller that reads *any* error as absence goes on
to create an object it never established was missing, and then reports the
creation's failure instead of the permission or connection error that
actually stopped it.

Two conventions coexist, deliberately:

- Most by-name lookups — `LoginByName`, `DatabaseByName`, `TableByName`,
  `UserByName`, `RoleByName`, `JobByName`, `AlertByName`,
  `OperatorByName`, `ScheduleByName`, `ServerRoleByName`,
  `ConfigurationByName`, `AvailabilityGroupByName`, `CertificateByName`,
  `AsymmetricKeyByName`, `SymmetricKeyByName`, and the Scripter's lookups —
  return an error wrapping `ErrNotFound`. (`CertificateByName` and
  `AsymmetricKeyByName` answered `(nil, nil)` until 2026-09-22.) So do the
  optional singletons — `MasterKey`, `DatabaseMirroringEndpoint`,
  `MirroringDetail`, `ServiceBrokerDetail` — for "none" (`(nil, nil)` until
  2026-11-17).
- `AgentStatus` reports an unreachable Agent as a populated value
  (`StatusText` "Unknown"), not an error.

`AvailabilityGroupByName`'s not-found error additionally still satisfies
`errors.Is(err, sql.ErrNoRows)`, which it promised before `ErrNotFound`
existed.

A `Drop` method does **not** use `IF EXISTS`: dropping something that isn't
there comes back as the server's own "Cannot drop ... because it does not
exist", uniformly across every object family. A caller that wants the
idempotent form ignores the error — a decision it can make and this package
cannot make for it. The DDL that `Scripter` *generates* does keep
`IF EXISTS`, since that output exists to be re-run.

### `ErrUnsupported`

`Scripter.ScriptTable` refuses a table it cannot express faithfully —
external, FileTable, ledger, Always Encrypted — with an error wrapping
`ErrUnsupported`, before any text is produced. It is not
`ErrUnsupportedVersion`: nothing is wrong with the server's version.

### `ErrDefinitionHidden`

A script that needs a definition the login cannot read — a module's text, a
table's (or table type's) default, check or computed-column expression, or a
filtered index's or statistic's predicate (`Index.IsFilterHidden`,
`Statistic.HasFilter` with an empty `FilterDef`), each NULL without VIEW
DEFINITION — is refused with an error wrapping both `ErrDefinitionHidden` and
`ErrUnsupported`, rather than written with the expression missing (`DEFAULT`
followed by nothing), the column turned plain or the index unfiltered. DROP restates nothing and is not refused by it. A module whose text
reads NULL is checked with `OBJECTPROPERTY(…, 'IsEncrypted')`: an encrypted
one, whose text no permission reveals, wraps `ErrUnsupported` alone, so a
caller can tell "grant VIEW DEFINITION" from "cannot be scripted".

### `ErrInvalidRequest`

A call refused for its own arguments — a required name left empty, a value
outside its allowlist or range, options that exclude each other, a
permission the securable's class does not take — wraps `ErrInvalidRequest`,
decided before any statement is sent. Retrying it, or asking another server,
gives the same answer: the request has to change. It is distinct from
`ErrUnsupported` (the request is fine; gosmo has no form for it) and from
`ErrSchemaRequired`, which an empty schema wraps instead. Message text is
unchanged by the sentinel. `invalid_request_test.go` fails on any
`fmt.Errorf` that wraps nothing and is not on its list of refusals about the
server's state.

### `ErrAmbiguous`

A by-name lookup whose name the catalog does not keep unique, and which
matched more than one object, returns an error wrapping `ErrAmbiguous`
instead of one of the matches — a write keyed by an arbitrary match's id
lands on an object the caller never meant. `ScheduleByName` is the one such
lookup; its error names `ScheduleByID`.

### `ErrSchemaRequired`

Every call that takes a schema-scoped name refuses an empty schema with
`ErrSchemaRequired`, before a statement is built — parameters
(`db.Parameters(ctx, "", "p")`), request fields
(`CreateTableRequest.Schema`) and handles (`db.SequenceRef("", "s").Drop(ctx)`,
any write on `db.TableRef("", "t")`) alike. An empty schema once meant dbo to
some calls and the caller's own default schema to others; either default
addresses the wrong object for some caller.

### `ErrHandleNotLoaded`

A read keyed by a catalog id the receiver lacks — every `ObjectID`-keyed
`Table` read (`Columns`, `Indexes`, `Statistics`, `Triggers`, `RowCount`,
`Detail`, `SpaceUsed`, …) on a `db.TableRef` handle — refuses with
`ErrHandleNotLoaded` before any query. It used to ask for object 0 and answer
with an empty result, indistinguishable from a real empty table. The
name-keyed reads (`FragmentationStats`, `Index.StorageInfo`,
`Statistic.Columns`/`Histogram`) and every write still work from a handle; a
`Create*` whose read-back is refused returns the new object's handle, as
`createdObject` does for one the caller cannot see.

### `EntryError`

A database-scoped call that fails because its database cannot be entered —
missing, offline, restoring, single-user, or refusing the login (916): the
numbers `cannotEnterErrors` lists — returns a `*EntryError{Database, Err}`
under the call's own prefix: `gosmo: space used: cannot enter database x:
mssql: …`. `Err` is the server's error, so `AsSQLError` and the number still
reach it. Every helper that enters a database reports it this way
(`recheckEntry`, `use`, `withSessionIn`, a transaction switching home), and
leaves the prefix to the exported call — it read `gosmo: space used: gosmo:
USE x: …` until 2026-11-04. `TestEntryErrorCarriesOnePrefix` drives each
helper shape through an exported call against a refusing fake.

### `BulkValueError`

A value `BulkInsert` refuses before sending it — out of its column's range,
too long, with more decimal places than the scale, or with a character the
column's or the database's code page lacks — is a `*BulkValueError{Row,
Column, Reason}` under the load's prefix: `gosmo: bulk insert into
[dbo].[t]: row 2, column [qty]: 300 is out of range (0 to 255)`. It wraps
`ErrInvalidRequest`. From `BulkColumn.Converter`'s function, outside a load,
`Row` is 0, and with no `BulkColumn.Name` the message is the `Reason` alone,
for a caller to place in its own (gossms names the file line).

### `ErrUnsupportedVersion`

A call gosmo refuses because the connected instance is older than the
feature it names wraps `ErrUnsupportedVersion` — decided here, before any
statement is sent, because the server's own answer would be a parse error
naming syntax the caller never wrote
(`CreateColumnMasterKey` with a `Signature` below SQL Server 2019 is the standing
case). It is only for that: a missing *column* is gated instead, so the read
returns a zero value rather than an error. Where a caller can ask in
advance, it should — `db.EnclaveComputationsSupported()`,
`db.QueryStore().WaitStatsSupported()`, `db.QueryStore().Metrics()` — and hide the
option rather than let it fail on submit.

---

## Authentication

`ConnectionOptions.Auth` selects the authentication method:

| Constant                               | When to use                                        | Fields / notes |
| -------------------------------------- | -------------------------------------------------- | -------------- |
| `AuthSQLServer` (default)              | SQL Server login + password                        | `User`, `Password` |
| `AuthWindows`                          | Windows / Kerberos (domain-joined host)            | see below |
| `AuthEntraMSI`                         | Azure Managed Identity (system- or user-assigned)  | `ClientID` for user-assigned |
| `AuthEntraServicePrincipal`            | Service principal with secret or certificate       | `User` = client ID, `TenantID`, `Password` or `ClientCertPath` |
| `AuthEntraServicePrincipalAccessToken` | A bearer token you already hold                    | `AccessToken`; prefer `AccessTokenProvider` |
| `AuthEntraPassword`                    | Entra ID user + password (non-interactive)         | `User`, `Password`, optional `ApplicationClientID`. No MFA; deprecated by azidentity |
| `AuthEntraInteractive`                 | Browser-based interactive login                    | optional `User` (login hint), `ApplicationClientID` |
| `AuthEntraDeviceCode`                  | Device code flow                                   | optional `ApplicationClientID`; the code goes to `DeviceCodePrompt`, else stdout |
| `AuthEntraDefault`                     | Default credential chain (env → MSI → AzCLI)       | — |
| `AuthEntraIntegrated`                  | Same chain as `AuthEntraDefault`                   | not Windows SSO: go-mssqldb has no such credential |
| `AuthEntraAzCLI`                       | `az login` credential                              | — |
| `AuthEntraAzureDeveloperCLI`           | `azd auth login` credential                        | — |
| `AuthEntraAzurePipelines`              | Azure DevOps pipeline OIDC                         | `User` = client ID, `TenantID` (or `AZURESUBSCRIPTION_*` env); `serviceconnectionid` / `systemtoken` via `ExtraParams` or env |
| `AuthEntraOnBehalfOf`                  | Middle-tier on-behalf-of exchange                  | `User` = client ID, `AccessToken` = user assertion, `Password` or `ClientCertPath` |

Required fields are checked before anything is dialled, and the error names
the gosmo field (`gosmo: AuthEntraServicePrincipal requires User (the
application's client ID)`); `AuthMethod.String()` gives the constant's name. `TenantID` is
honoured by every Entra method except `AuthEntraMSI` and
`AuthEntraServicePrincipalAccessToken`. Left empty, service principal,
password, on-behalf-of, Azure Pipelines, interactive and device code sign in
to the tenant the server announces at login, as SSMS does — not
azidentity's `organizations` default, which refuses a personal Microsoft
account that is a member of the server's tenant.

gosmo builds the Entra credential itself rather than leaving it to
go-mssqldb, which would construct a new one for every physical connection —
a browser sign-in, or a new device code, per pooled connection. Each
credential lives in an `EntraCache` keyed by identity (method, tenant,
client and application IDs, user or login hint, certificate path,
authority, and a digest of the secrets — never the server), and its tokens
are reused until five minutes before they expire, so a pool opening twenty
connections at once signs in once. Nothing is written to disk.

- **`ConnectionOptions.EntraCache`** — share one `NewEntraCache()` across
  every `Connect` that should share a sign-in, typically one per process.
  Nil gives each `Server` a private cache: its own connections share a
  sign-in, other `Server`s' do not. `Clear()` forgets every credential and
  token, for switching accounts.
- **`EntraCache.Warm(ctx, opts)`** signs in before dialling, so a human
  sign-in runs under a context of the caller's choosing (long, cancellable)
  instead of the connect timeout inside the TDS login handshake. The scope,
  authority and tenant are the server's to announce, part-way through a
  login, so `Warm` first opens one and abandons it as soon as the server has
  named them — before any token is sent — and the cache remembers the answer
  per server. The probe is bounded by `ConnectTimeout`, and its failure (an
  unreachable server, one without Entra support) is `Warm`'s error. Azure
  SQL logs each probe as Error 33155. `Warm` is a no-op for non-Entra
  methods, `AccessTokenProvider` and `AuthEntraServicePrincipalAccessToken`.
- **`ConnectionOptions.DeviceCodePrompt`** receives a `DeviceCodeMessage`
  (code, URL and Microsoft's one-line instruction) in place of azidentity's
  default of printing to stdout, which a terminal UI, GUI or service cannot
  show. A credential shared through an `EntraCache` uses the prompt of the
  most recent connection that set one, so pass one process-wide prompt.

Every Entra method is checked against go-mssqldb's own parser in the test
suite. Verified end to end against Azure SQL Managed Instance, with
`TenantID` blank: `AuthEntraInteractive`, `AuthEntraDeviceCode`,
`AuthEntraPassword`, `AuthEntraServicePrincipal` (client secret),
`AuthEntraAzCLI` and `AuthEntraDefault` (reaching the Azure CLI) — each
signing in once for many pooled connections. The other methods have not yet
been driven against a live tenant.

`AuthWindows` uses native SSPI on Windows. On every other platform it
authenticates via Kerberos instead — run `kinit` first for ambient
single sign-on, or set `ConnectionOptions.Kerberos` (`KerberosOptions`)
for a keytab, realm, credential cache, or custom `krb5.conf`.
`ConnectionOptions.ServerSPN` overrides the target SPN when the driver's
own derivation from the address doesn't match (e.g. a load balancer or
CNAME in front of the instance).

`ConnectionOptions.AccessTokenProvider`, when set, is called to obtain a
bearer token for each new pooled connection — use it instead of the
static `AccessToken` field for tokens that expire during the connection's
lifetime (Entra tokens are good for roughly an hour). It takes precedence
over both `AccessToken` and `Auth`.

`ConnectionOptions.SessionInitSQL` runs on every pooled connection right
after it is reset, before the first query — the equivalent of SSMS's
Query Execution `SET` options (e.g. `"SET ARITHABORT ON; SET ANSI_NULLS ON"`).

`ConnectionOptions.Dialer` replaces the dialer used for every network
operation — the TDS connection and the SQL Server Browser probe alike —
for routing through a proxy or an SSH tunnel, or for controlling address
selection. Left nil, gosmo uses the driver's own dialer, except when
`Server` names an instance with no port: that connection needs a Browser
probe (a single UDP datagram to port 1434), and gosmo substitutes a
dialer that sends it to *every* resolved address and takes the first
reply. On a dual-stack host whose Browser answers on only one family, the
driver's own dialer probes whichever address the resolver returned first
and, half the time, reports the timeout as `no instance matching
'<name>'` — a network fault that reads like a misspelled instance.

A Browser reply is cached for two minutes, process-wide, per host and
request. go-mssqldb probes Browser for *every* new physical connection to
`host\instance`, not once per pool, so a pool growing by eight connections
sent eight datagrams and waited for eight replies — and every one of them was
a fresh chance for Browser to stay silent and fail that connection with "no
instance matching". Any failed connection attempt discards the host's cached
replies, so an instance that restarted on a new dynamic port is re-probed
rather than dialled at the old one.

`ConnectionOptions.ExtraParams` carries go-mssqldb connection-string
parameters that have no `ConnectionOptions` field of their own — `packet
size`, `ApplicationIntent`, `MultiSubnetFailover`, `dial timeout`,
`keepalive`. Keys are matched case-insensitively, as the driver matches them.
A parameter a `ConnectionOptions` field already controls is **refused**, never
merged — server, port, database, credentials, app name, connection timeout,
the TLS settings and every authentication parameter, along with their ADO.NET
synonyms (`initial catalog`, `uid`, `trust server certificate`, …). Otherwise
which of the two won would depend on the driver's parsing order rather than on
anything the caller wrote. `Connect` and `ConnectionString` fail with an
`*ExtraParamError` naming the key.

`dial timeout` is the one parameter that is both: gosmo writes it from
`ConnectTimeout`, rounded up to whole seconds, since the driver otherwise dials
on its own 15 s default. An `ExtraParams` entry for it replaces that default
instead of being refused.

gosmo writes `connection timeout=0`: the driver's timeout covers every read on
the socket, queries and their cancellation included. `loginConnector`
(`connection_timeout.go`) instead bounds login I/O by `ConnectTimeout`, clears
the deadline once logged in, and keeps only a per-write bound. Every native
connector dial goes through `newLoginConnector`, sign-in probes too. Another
client using `ConnectionString` must bound login I/O itself.

`ConnectionOptions.ConnectionString(maskSecrets)` renders the DSN gosmo would
dial with, without dialling — for a UI's "copy connection string", a log line,
or a bug report. `maskSecrets` replaces every password, client secret,
certificate password, access token and user assertion with a fixed
placeholder, so the result is safe to display — and no longer connects;
unmasked, it is a live credential.

`gosmo.ParseServerAddress(server)` parses any address form SSMS's own
"Server name" field accepts — `host`, `host:port`, `host,port`,
`host\instance`, `host\instance,port` — into `(host, instance, port)`.
A host of `.` or `(local)` comes back as `localhost`, the host the driver
dials for them; `(localdb)\…` is refused by name, since LocalDB answers on
shared memory or named pipes only. Exported so a caller building its own connection-address UI can reuse the
same parsing `Connect` relies on internally.

A caller with a separate port field sets `ConnectionOptions.Port` rather than
folding it into `Server`; a port written in `Server` wins over it, and on a
named instance either one skips the SQL Server Browser lookup. Every reader of
the dial target (the DSN host, the Browser-dialer choice, the Entra sign-in
cache key) goes through the internal `ConnectionOptions.address`, so the two
spellings dial alike.

---

## Connection helpers (internal)

A `Database`-scoped call runs in `<db>` without ever leaving its pooled
session there: a read or a write is an RPC call of `[db].sys.sp_executesql`
(`procRead`), so it pins a `*sql.Conn` only for the call's duration (and
the rows'). A session left in `db` held a shared lock on it until the next
checkout, and someone else's `RESTORE`, `SET OFFLINE` or `SET SINGLE_USER`
failed meanwhile. `Server`-scoped calls go straight to the pool.

| Helper                 | Purpose                                                                                     |
| ---------------------- | ------------------------------------------------------------------------------------------- |
| `Database.withConn`    | Acquires a `*sql.Conn` (retried) and hands it to a callback that names `db` itself — `execIn`'s call, `ExecProc`'s `[db].[schema].[proc]` (not retried — the callback is the caller's write), releasing the conn on return. Inside `InTransaction` the conn is the transaction's, switched with `USE`. |
| `Database.execIn`      | A pooled write is an RPC call of `[db].sys.sp_executesql`, in `procRead`'s form, never retried; a can't-enter failure goes through `recheckEntry` as a read's does. Its statement is a batch of its own, so a `CREATE VIEW`/`PROCEDURE`/`SCHEMA` still opens it, and a `SET` in it ends with the call. Also the path of `Sequence.NextValue` and `DatabaseFileInfo.Shrink`, whose writes return a row. |
| `Database.withSessionIn` | For a callback that needs its session in `db` across calls — `capturePlan`'s `SET SHOWPLAN_XML`/`STATISTICS XML`, `BulkInsert`'s `INSERT BULK`: `USE db` (retried with the acquire), the callback, then `USE` back to the login database; a session that cannot switch back is discarded, not pooled. |
| `Database.query`       | Returns `*dbRows`, whose `Close()` closes the rows **and** the conn pinned for them. `*sql.Rows.Close` alone would leak that conn out of the pool permanently. |
| `Database.queryRow`    | Takes a `func(*sql.Row) error` scan callback and runs acquire + query + scan as one retried unit. The scan has to be inside it: `QueryRowContext` never returns an error, so a scan run afterwards would never be retried. |
| `Database.procRead` / `recheckEntry` | A pooled read (`query`, `queryRow`) is an RPC call of `[db].sys.sp_executesql` with the query, its declarations and its arguments: it runs in `db` and the session never leaves its login database, so no idle connection holds a lock on `db` afterwards. A call failing with a can't-enter number (`cannotEnterErrors`) makes one empty call of `db`'s `sp_executesql`: its error if it fails (an `EntryError`), else the read's own. An argument `procParamType` cannot declare fails the read (`ErrUnsupported`). |
| `Database.useBatch` / `recheckUse` | A read inside `InTransaction` sends `USE` and the query as one guarded batch — one round trip — and the session stays in `db`. A failed batch runs `USE` alone once to tell the halves apart: its error if it fails (an `EntryError`), else the batch's own; the query never runs twice. |
| `Database.exec`        | Thin wrapper over `execIn` for non-SELECT statements; also where `WithScript` intercepts database-scoped writes. |
| `Server.query`         | Server-scoped rows-returning read, retried — no `USE`, so a plain `*sql.Rows` is enough.    |
| `Server.queryRow`      | Server-scoped single-row read, same scan-callback shape and reason as `Database.queryRow`.   |
| `Server.queryRowScan`  | `queryRow` convenience for a plain `row.Scan(dest...)`, sparing the caller a closure.        |
| `withRetry`            | Retries each of the read helpers above up to 3 times (linear backoff) on an `IsTransient` failure — a dropped connection, a deadlock victim (Msg 1205) or an Azure SQL transient error — reads only, since retrying is only safe when the operation is idempotent, and never inside `InTransaction`, where a 1205 has already rolled the transaction back. |

`gosmo.IsTransient(err)` exposes the test `withRetry` uses, for callers
running their own idempotent reads outside gosmo's query helpers.
`gosmo.IsRetryable(err)` is its narrower half: the connection failed.

`gosmo.AcquireConn(ctx, db, database)` is the pinned-connection
counterpart, for a caller that runs a whole script or session on one
`*sql.Conn` of its own: it acquires, runs the `[USE …;] SELECT DB_NAME()`
prologue, and retries on a fresh connection under the same budget and rule
when the pool hands back a dead one — the protection `withRetry` gives
gosmo's own reads, which `database/sql` does not extend to a pinned conn.
Only the prologue is retried; whatever the caller goes on to run is not.
It returns a `*PinnedConn` (`.Conn`, `.Home()`) whose `Release(ctx)` reads
`DB_NAME()` again and pools the connection only if it is still `Home()`,
discarding it otherwise or when the read fails, so a caller's `USE` never
parks an idle session in a database.
`gosmo.DiscardConn(conn)` is the unconditional release: the connection is
closed rather than pooled, for a caller that cannot vouch for the session
it leaves (an open transaction, a switched role, an interrupted batch).

A pool `Connect` opens dials through `retargetingConnector`
(`connection_retarget.go`), not the driver connector directly: a login names
its database and is refused (Msg 4063, or 4060) once that database cannot be
opened, so a `Drop`, `Detach`, `SetOffline`, `Rename`, NORECOVERY `Restore`,
SINGLE_USER `SetUserAccess` or `UnjoinDatabase` of the pool's own login
database moves the pool — to master, or to the new name — and releases idle
sessions. A cause gosmo cannot predict (another session's write) is caught
when it happens: once `Connect` has returned, a dial the login database
refuses moves the pool to master and dials again (not on Azure SQL Database,
whose master cannot reach the other databases). The pool never moves back.
Database names are compared under the server collation (`SameName` on
`ServerInfo.Collation`, set on the connector once `Connect` has read it), so
on a case-sensitive server a write on `Sales` leaves a pool on `sales` alone.
`Server.InitialDatabase` reports where the pool logs in now, for a caller
cloning the options for another connection. A `NewServer` pool is never
moved.

On Azure SQL Database and Fabric SQL Database, database-scoped pooled calls
instead use a lazily opened pool logging directly into their target database
(`connection_database.go`). These pools clone the original connection options,
including the shared Entra cache, and keep the original Server's identity and
lifetime. Concurrent callers reuse a pool per database; Close cancels its work
and closes every pool, and ReleaseIdleConnections includes their idle sessions.
The connection limits are per pool, so a secondary pool keeps at most 2 idle
sessions for at most a minute (the caller's `MaxIdleConns`/`ConnMaxIdleTime`
when tighter) and at most 8 are cached: past that the least recently used is
retired. A retired pool closes when its last lease ends (`databasePool`
returns a release func, which a read's rows hold until they close), so nothing
acquiring from it finds it closed. `leftLoginDatabase` — every drop, rename,
detach and other write that leaves a name unopenable — retires that name's
pool too, so the next use logs in afresh or reports the database gone.
Transactions stay on their original session rather than escaping to a target
pool: a database-scoped call on another database inside `InTransaction`
refuses up front with `ErrUnsupported` (`Database.reachableIn`), rather than
failing Msg 40508 on the session and losing the transaction. NewServer cannot clone an externally supplied pool, so it must already
connect to the database being used. Capabilities on database-scoped engines
proves accessibility through the target query, not HAS_DBACCESS in master;
a target login failure remains an error rather than a cached false denial.

---

## Security

- **Passwords are escaped, never spliced in raw.** `CreateLogin` and `ChangePassword` quote the password as an `N'...'` literal through the same `QuoteLiteral` escaping every other string literal in the package uses, so it's injection-proof regardless of password content. `HASHED` is emitted only for `CreateLoginRequest.PasswordHash` (a hash SQL Server produced, rendered as a `0x…` binary literal), never for a cleartext password.
- **Connection lifetimes are correctly scoped.** `Database.query` returns a `*dbRows` that owns both the `*sql.Rows` and the `*sql.Conn` pinned to run its `USE`, closing both together — `*sql.Rows.Close` on its own would leave that connection checked out of the pool for good. Every statement is also bounded by the `Server`'s lifetime (`Server.bound`): `Close` cancels `Server.Context()` and with it each statement in flight, which closing the `*sql.DB` alone leaves running — and its session on the server.
- **Values that can't be parameterized are validated by shape or allowlist.** DDL can't parameterize keyword or literal arguments, so anything spliced into one is checked first: recovery models, data types, and backup actions against their known sets; partition function boundary values against the shape of a well-formed SQL Server literal; Query Store mode keywords and index data-compression settings against their allowlists.
- **One shared quoting implementation.** `QuoteName` and `QuoteLiteral` forward to the stdlib-only `tsql` sub-package, which reproduces the driver's `TSQLQuoter` rules (`QuoteLiteral` adding the `N` prefix, so a literal is never varchar) and is pinned to it by `TestTSQLQuoterParity`; a consumer that only builds T-SQL text can import `github.com/radix29/gosmo/tsql` without linking the driver. The same package holds `CommentSafe`/`BlockCommentSafe` and `Spans`, the one lexical scanner behind every script-text rewrite. so gosmo's internal identifier/literal escaping — and any caller or downstream consumer (e.g. gossms) building its own DDL — go through the same tested implementation rather than a hand-rolled one. Beside them: `QualifiedName` (`[schema].[name]`, or `[name]` for an empty schema — never `[].[name]`, which `OBJECT_ID` resolves to NULL; the unexported `qualifiedName` gosmo uses internally calls it), `QuoteNameIfNeeded` (brackets only a name that is not an ASCII regular identifier or is a reserved keyword — for text a person reads), `UnquoteName` (the inverse of `QuoteName` for one part), `IsReservedKeyword` (the documented list, pinned against the parser by `TestLiveReservedKeywords`), and `QuoteAnsiLiteral` (a varchar `'…'`, for an Extended Events `ansi_string` predicate).
- **Permission and SET-option names are allowlisted, not interpolated.** `GRANT`/`DENY`/`REVOKE` and `ALTER DATABASE ... SET` are DDL and can't parameterize their keyword arguments; every method that accepts one (`ApplyPermission`, per securable class; `SetDatabaseOption`, ...) rejects any name not on its allowlist instead of splicing caller input directly into the statement.

---

## Maintaining this document

The feature map is the API surface consumers actually read, so it is kept in
step with the code as methods are added: `Server`, `Database`, `Table`,
`Index`, Statistics, `Login`, login capabilities, object filters,
dependencies/search/permissions/execution plans, `Scripter`/`ServerScripter`,
Query Store reports, detach/attach, Backup & Restore and backup devices, SQL
Server Agent, Always On, certificates and asymmetric keys, endpoints, audits
and audit specifications (server and database), credentials (server and
database scoped), server triggers, database DDL triggers, error log, server
filesystem, Azure instance and per-database resources, database snapshots,
table kinds, the Programmability families (types, rules, defaults, assemblies,
plan guides), external resources, the Service Broker families, replication,
full-text search, Policy Management and Integration Services.

The class diagrams need the same treatment. They live in `diagram/`, one
`.mmd` file per group of types, and § Architecture above links every one of
them from the table under its area.

- **The class map is many small diagrams, not one, and has to stay that way.**
  Mermaid refuses to render a diagram whose text (comments stripped) exceeds
  50,000 characters — it draws an error box in place of the whole thing, on
  GitHub included. The single diagram reached 52,533 during `v0.0.9` and had
  to be split. **50,000 is only GitHub's ceiling, though — other renderers
  give up well below it, and silently.** VS Code's Markdown preview left a
  33,000-character diagram as a wall of raw reflowed text with no error box
  at all, while a 22,000-character one next to it rendered; that is what
  broke the map into `diagram/*.mmd` after `v0.0.13`. The budget now is
  **6,000 characters of class bodies** per file, comments stripped, which
  lands a file around 7,000 once its relationship block is added — far under
  anything that has been seen to fail. The packing is by class: a new type
  joins the file its neighbours are in, or starts a new file when that one is
  full. `05-database-handle.mmd` is the one exception at ~11.6k — `Database`
  is a single class and a class cannot be split.
- **A new file has to be wired into the map.** `diagram/00-map.mmd` and the
  copy of it fenced in § Architecture are the index: a new file gets a node
  in its area's `subgraph`, a `click` line, its cross-area arrows, and a row
  in that area's table. The two copies of the master are kept identical —
  it is the only diagram inlined in the document, because a Markdown preview
  renders a fence and not a link.
- **An edge that crosses files is drawn in the file that defines the class it
  points *into*.** The other end shows up there as a bare box, which is
  intended — `Server` and `Database` appear as bare boxes in most files.
  `node` with the `mermaid` package parses a diagram without a browser
  (`mermaid.parse` under a `jsdom` global), and
  `npx -p @mermaid-js/mermaid-cli mmdc -i diagram/NN-x.mmd -o /tmp/x.svg`
  actually renders one; parsing is not rendering, so check the size too.
- **A diagram's method signature leaves out the leading `ctx`** every
  database-touching method takes — `+Sequences() []*Sequence` is
  `Sequences(ctx)`. The feature map and the Go snippets spell it out.
- **Free text inside a class body is parsed as a member.** The diagrams
  use prose lines inside a class to carry a caveat, which Mermaid accepts
  — but a prose line that *starts* with `(` is read as a malformed method
  and fails the whole diagram. Reword rather than reflow.
