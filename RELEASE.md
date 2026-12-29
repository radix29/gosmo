# Release notes

The current release, in brief. Detail and history are in
[CHANGELOG.md](CHANGELOG.md).

## v0.7.0

### New

- Policy-Based Management: read, write, evaluate, script, export and import.
- Script table data, alone or with the schema.
- Object search across names, columns and module text.
- Name lists for constraints, indexes, triggers, statistics and table sources.
- `WithMessages`: the server's informational messages from a write.
- JSON indexes (SQL Server 2025).
- `Trigger.DropOn` / `RenameOn`.
- `EntraCache.Credential` for other Azure resources.
- Capabilities for server and database roles.
- Replication article filters and merge agent jobs.

### Fixes

- Wrong Query Store wait, forced-plan and session figures.
- Many broken or lossy scripts (indexes, partitions, routes, grantors, comments).
- Permission rows and objects hidden by an invisible principal.
- Columnstore and XML index storage sizes.
- Bulk copy rounding of date and time values.
- Distributed availability groups on SQL Server 2025.
- Replication Monitor with several publishers or merge retention in days.
- BACKUP hanging on a lost connection.

### Changes

- **Breaking:** `Article` is no longer comparable.
- Bulk insert returns 0 rows with any error.
- Azure server resource stats are Managed Instance only.
- Empty or reversed Query Store windows are refused.
- Server-role scripts refuse a hidden owner.
