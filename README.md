# gosmo

A Go library that mimics **Microsoft SQL Server Management Objects (SMO)** — without WMI, COM, or Windows-only dependencies.

```
go get github.com/radix29/gosmo
```

> **Go version note:** The module requires Go 1.27

## Supported SQL Server versions

**SQL Server 2016 SP1 (13.0.4001) and later**, on Windows and on Linux.
`gosmo.MinimumServerVersion` states the floor in code.

The floor is SP1 because `CREATE OR ALTER` (13.0.4001) is emitted unconditionally
by `Database.CreateStoredProcedure`, the only statement gosmo builds that 2016 RTM
cannot parse; `TestOnlyKnownSitesEmitCreateOrAlter` guards it.

Azure SQL Managed Instance is supported and version-gated separately: it
reports a frozen 12.0 `ProductVersion` but runs an 18.x engine, so
`ServerInfo.IsAzure()` routes it to the "treat as newest" branch.

Columns and syntax added after the floor are gated rather than assumed, and
every gate is pinned three ways — see
[`ARCHITECTURE.md`](ARCHITECTURE.md#version-gating).

---

## Quick start

```go
import "github.com/radix29/gosmo"

srv, err := gosmo.Connect(ctx, gosmo.ConnectionOptions{
    Server:                 "localhost:1433",
    User:                   "sa",
    Password:               "YourPassword",
    TrustServerCertificate: true,
})
if err != nil { log.Fatal(err) }
defer srv.Close()

fmt.Println(srv.Info().ProductVersion)
```

`Connect` opens the pool itself. Where the pool is not gosmo's to open — one
shared with the rest of an application, a driver wrapped for tracing or
retries, or a fake driver in a test — `gosmo.NewServer(ctx, db)` wraps an
existing `*sql.DB` and loads the same metadata. It is the inverse of
`srv.DB()`, and ownership passes to the `Server`, whose `Close` closes the
pool.

---

## What it covers

Every object family SSMS shows, read and — where it makes sense — written:

- **Server** — info, configuration, logins and server roles, permissions and
  the connected login's capabilities, sessions, Database Mail, Resource
  Governor, Extended Events, linked servers, the error log, the server
  filesystem, memory, processor, activity and tempdb DMVs, trace flags, the plan cache
  (`TopQueries`) and deadlock graphs.
- **Database** — files and filegroups, `ALTER DATABASE` options, scoped
  configurations, space and disk usage, change tracking, users, roles,
  application roles, schemas, permissions down to column scope (`ApplyPermission`),
  detach/attach, snapshots, shrink, `CHECKDB`, exact `sp_spaceused` and log
  space reports, and security scripting (`ScriptDatabaseSecurity`).
- **Objects** — tables (with system, FileTable, external and graph tables as
  their own listings), columns, indexes, keys, constraints, statistics,
  partitions, views, procedures, functions, sequences, synonyms, triggers at
  all three scopes.
- **Programmability** — user-defined types, XML schema collections, rules,
  defaults, CLR assemblies, plan guides, external data sources, file formats
  and libraries.
- **Backup & restore** — to disk, to a logical device, or to Azure Storage,
  with headers, history, file lists, restore planning (`PlanRestore` picks the
  full, differential and log sets for a point in time) and progress callbacks.
- **Service Broker** — message types, contracts, queues, services, routes,
  remote service bindings and broker priorities, with queue and route
  settings.
- **SQL Server Agent** — jobs, steps, schedules, alerts, operators,
  categories, with each object's properties applied in one call.
- **Always On** — availability groups, replicas, databases, listeners, the
  mirroring endpoints beneath them and the certificates that authenticate
  them.
- **Security** — audits and audit specifications at both scopes, credentials
  at both scopes, endpoints, certificates, asymmetric and symmetric keys,
  column encryption.
- **Query Store** — its options and all seven report views, on `Database.QueryStore()`.
- **Full-Text Search** — catalogs, stoplists, search property lists and
  full-text indexes with their populations, read, written and scripted.
- **Replication** — distributor and publisher configuration, publications,
  articles and subscriptions, and the Replication Monitor reads; read-only.
- **Live Query Statistics** — operator counters and the in-flight plan of
  another session's running statement.
- **Azure SQL Managed Instance** — supported, not merely reachable: its own
  version gating, resource history and governance limits at instance and
  database scope, and backup to URL.
- **Azure SQL Database and Fabric** — direct connections to a single
  database: database-scoped work logs in to the target database through its
  own cached pool, and Fabric Warehouse is detected at connect.
- **Scripting** — a `Scripter` that generates CREATE/ALTER/DROP DDL for any
  of the above, `ScriptDatabaseObjects` for a whole database in dependency
  order, and `WithScript`, which collects the statements a write
  *would* run instead of running them.

`srv.InTransaction` runs several writes as one transaction. Code that calls
gosmo can be tested without a server through the `gosmotest` package.

Every method that touches the database takes a `context.Context` first, and
has that one form. Every `Create*` takes a request value and returns the
object it created.
`FooByName` reads an object from the catalog; `FooRef` is a lookup-free
handle carrying only the name. Catalog state is exported fields, and every
object reaches its parent through `Server()` or `Database()`.

The full API map — twenty-seven Mermaid class diagrams in [`diagram/`](diagram/)
under a master map, and a feature map giving gosmo's name for each SMO one —
is in [`ARCHITECTURE.md`](ARCHITECTURE.md).

---

## Authentication

`ConnectionOptions.Auth` selects the method: SQL Server logins, Windows and
Kerberos, and thirteen Microsoft Entra ID flows — managed identity, service
principal, the Azure and Azure Developer CLI credentials, interactive,
device code, on-behalf-of and Azure Pipelines OIDC among them. gosmo builds
the Entra credential itself rather than leaving it to the driver, which
would sign in once per *physical connection*; an `EntraCache` signs in once
per identity and a whole pool shares it.

Required fields are checked before anything is dialled, and the error names
the gosmo field rather than a driver parameter the caller never wrote. Each
method's fields, and the Kerberos, proxy-dialer and connection-string
options beside them, are in
[`ARCHITECTURE.md`](ARCHITECTURE.md#authentication).

---

## Security

Passwords are escaped and never spliced in raw; every keyword or literal DDL
cannot parameterize is validated by shape or allowlist before it reaches a
statement; identifier and literal quoting goes through one implementation,
pinned to the driver's own and importable without the driver as
`github.com/radix29/gosmo/tsql`. The detail is in
[`ARCHITECTURE.md`](ARCHITECTURE.md#security).

---

## Documentation

| Document | |
| --- | --- |
| [`ARCHITECTURE.md`](ARCHITECTURE.md) | The API map, the feature map, errors, authentication and the connection internals |
| [`diagram/`](diagram/) | The class map — `00-map.mmd` plus twenty-seven Mermaid class diagrams, one per group of types |
| [`RELEASE.md`](RELEASE.md) | What changed in the current release |
| [`CHANGELOG.md`](CHANGELOG.md) | The full history, from `v0.0.4` |
| [`examples/README.md`](examples/README.md) | What each runnable example covers |

---

## Running the examples

```
export MSSQL_SERVER="localhost:1433" MSSQL_USER="sa" MSSQL_PASSWORD="YourPassword" MSSQL_TRUST_CERT="true"
go run ./examples          # guided tour; seven more under examples/
```

Each example creates and drops its own throwaway database. See
[`examples/README.md`](examples/README.md).

---

## Intentionally excluded (WMI / COM / OS APIs)

Hardware enumeration, service start/stop, Windows performance counters, SQL
Server Browser enumeration, Windows Event Log, client-side registry reads,
WMI and performance-condition Agent alerts (listed, not creatable), and
multi-server Agent administration.

---

## Contributing

Pull requests are welcome. Please open an issue first for anything beyond a
small fix; see [CONTRIBUTING.md](CONTRIBUTING.md).

