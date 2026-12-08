# Release notes

The current release, in brief. Detail and history are in
[CHANGELOG.md](CHANGELOG.md).

## v0.6.0

### New

- `Table.ReferencingEdgeConstraints`; `EdgeConstraint.Schema` / `TableName`.
- `MatchText`: `ObjectFilter`'s comparison in Go.
- `ColumnTypes`: `rows.ColumnTypes` that survives the driver's CLR-type panic.
- Statistics `AutoDrop` and `PersistSamplePercent` (create, read, script), with `ServerInfo.SupportsStatisticsAutoDrop` / `SupportsPersistSamplePercent`.
- `Column.IsANSIPaddingOff`.

### Fixes

- Table scripts restate per-column `ANSI_PADDING` instead of always `ON`.
- Fabric Warehouse catalog includes `queryinsights` views and columns.
- Entra tenant and client IDs compared case-insensitively.
- A cross-database call inside `InTransaction` on Azure SQL Database / Fabric SQL database is refused up front (`ErrUnsupported`).
- Per-database pools are capped (8 cached, 2 idle) and retired when their database goes away.

### Changes

- **Breaking:** `Table.ReferencingForeignKeys` returns `(keys, complete, err)`.
- **Breaking:** `NameKey` / `SameName` ignore trailing spaces under every collation.
- `azcore` v1.24.1, `golang.org/x/crypto` v0.60.0; `golang.org/x/net` dropped.
