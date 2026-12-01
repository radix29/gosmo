# Release notes

The current release, in brief. Detail and history are in
[CHANGELOG.md](CHANGELOG.md).

## v0.5.0

### New

- `Server.BuiltinPermissions`: the engine's permission vocabulary.
- `FileNameSafe` exported; `PinnedConn` (`Conn`, `Home`, `Release`).
- `ServerRoles` lists create/modify dates and owners.

### Fixes

- Direct Azure SQL Database and Fabric SQL database connections: per-database pools; accessibility probed in the target.
- Whole-database scripting on Fabric Warehouse no longer fails on partition and graph metadata.
- Entra sign-in reused when the tenant ID differs only in case.
- Roles, schemas and foreign keys with hidden owners or targets are listed; scripting their CREATE is refused (`ErrDefinitionHidden`).
- Snapshot sparse-file path no longer becomes an NTFS stream.
- Bulk copy: `datetime`, `smalldatetime`, `datetimeoffset`, `decimal` and `money` conversion corrections.
- `tsql.Spans` handles a number's exponent sign (`1e--5`).

### Changes

- **Breaking:** `AcquireConn` returns `*PinnedConn`; end the session with `Release`.
- `Close` and `ReleaseIdleConnections` cover the per-database pools.
- `DatabaseRole.Owner`, `Schema.Owner`, `ForeignKey.Referenced*` are empty when not visible.
- `golang-jwt/jwt/v5` v5.4.0 (indirect).
