# gosmo

A Go library that mimics **Microsoft SQL Server Management Objects (SMO)** — without WMI, COM, or Windows-only dependencies.

```
go get github.com/radix29/gosmo
```

> **Go version note:** The module requires Go 1.27

## Supported SQL Server versions

**SQL Server 2016 SP1 (13.0.4001) and later**, on Windows and on Linux.
`gosmo.MinimumServerVersion` states the floor in code.

The floor is SP1 because `CREATE OR ALTER` is emitted unconditionally by
`Database.CreateStoredProcedure`. Azure SQL Managed Instance reports a frozen
12.0 but runs 18.x, so `ServerInfo.IsAzure()` routes it to the "newest" branch.
Later columns and syntax are gated; see
[`ARCHITECTURE.md`](ARCHITECTURE.md#version-gating).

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

`gosmo.NewServer(ctx, db)` wraps an existing `*sql.DB` (shared pool, wrapped
driver, test fake); ownership passes to the `Server`, whose `Close` closes it.

## What it covers

Every object family SSMS shows, read and — where it makes sense — written:

- **Server** — info, configuration, logins and roles, permissions, sessions, Database Mail, Policy Management, the Integration Services catalog (SSISDB), Resource Governor, Extended Events, linked servers, error log, server filesystem, DMVs, trace flags, plan cache, deadlock graphs.
- **Database** — files and filegroups, options, scoped configurations, space usage, change tracking, object and name search, users, roles, schemas, permissions to column scope, detach/attach, snapshots, shrink, `CHECKDB`, security scripting.
- **Objects** — tables (incl. system, FileTable, external, graph), columns, indexes, keys, constraints, statistics, partitions, views, procedures, functions, sequences, synonyms, triggers.
- **Programmability** — user-defined types, XML schema collections, rules, defaults, CLR assemblies, plan guides, external data sources, file formats, libraries.
- **Backup & restore** — disk, device or Azure Storage; headers, history, `PlanRestore` point-in-time planning, progress callbacks.
- **Service Broker**, **SQL Server Agent**, **Always On** (groups, replicas, listeners, endpoints, certificates), **Security** (audits, credentials, endpoints, certificates, keys), **Query Store**, **Full-Text Search**.
- **Replication** — configuration, publications, articles, subscriptions, Monitor reads; read-only.
- **Live Query Statistics** — operator counters and in-flight plan of another session.
- **Azure** — SQL Managed Instance (own gating, resource history, backup to URL); SQL Database and Fabric direct connections (Fabric Warehouse detected at connect).
- **Scripting** — `Scripter` for CREATE/ALTER/DROP DDL, `ScriptDatabaseObjects` in dependency order, table data as `INSERT`s, and `WithScript`, which collects the statements a write *would* run.

`srv.InTransaction` runs several writes as one transaction; the `gosmotest`
package tests callers without a server.

Conventions: every database-touching method takes a `context.Context` first
and has one form; every `Create*` takes a request value and returns the
object; `FooByName` reads the catalog, `FooRef` is a lookup-free handle;
catalog state is exported fields; objects reach their parent via `Server()` or
`Database()`. The API map (28 Mermaid diagrams in [`diagram/`](diagram/) and a
feature map from SMO names) is in [`ARCHITECTURE.md`](ARCHITECTURE.md).

## Authentication and security

`ConnectionOptions.Auth` selects SQL logins, Windows/Kerberos or one of
thirteen Microsoft Entra ID flows; an `EntraCache` signs in once per identity
for the whole pool. Required fields are checked before dialling, with errors
naming the gosmo field. Passwords are escaped, non-parameterizable DDL is
validated, and quoting goes through one implementation importable as
`github.com/radix29/gosmo/tsql`. Detail: [`ARCHITECTURE.md`](ARCHITECTURE.md#authentication),
[`#security`](ARCHITECTURE.md#security).

## Documentation

| Document | |
| --- | --- |
| [`ARCHITECTURE.md`](ARCHITECTURE.md) | The API map, the feature map, errors, authentication and the connection internals |
| [`diagram/`](diagram/) | The class map — `00-map.mmd` plus twenty-eight Mermaid class diagrams, one per group of types |
| [`RELEASE.md`](RELEASE.md) | What changed in the current release |
| [`CHANGELOG.md`](CHANGELOG.md) | The full history, from `v0.0.4` |
| [`examples/README.md`](examples/README.md) | What each runnable example covers |

## Running the examples

```
export MSSQL_SERVER="localhost:1433" MSSQL_USER="sa" MSSQL_PASSWORD="YourPassword" MSSQL_TRUST_CERT="true"
go run ./examples          # guided tour; seven more under examples/
```

Each example creates and drops its own throwaway database.

## Intentionally excluded (WMI / COM / OS APIs)

Hardware enumeration, service start/stop, performance counters, Browser
enumeration, Windows Event Log, registry reads, WMI and performance-condition
Agent alerts (listed, not creatable), multi-server Agent administration.

## Co-Author

[Jovan Popovic](https://www.linkedin.com/in/jovan-popovic/) is co-author of
this library, alongside goSSMS and its sibling libraries.

## Contributing

Pull requests are welcome. Please open an issue first for anything beyond a
small fix; see [CONTRIBUTING.md](CONTRIBUTING.md).

