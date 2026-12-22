# Release notes

The current release, in brief. Detail and history are in
[CHANGELOG.md](CHANGELOG.md).

## v0.6.2

### New

- `Database.IndexSummaries` / `Database.KeySummaries`: fast index and key listings for one table or view.
- `Trigger.SetEnabledOn(ctx, parent, on)`: enable or disable a trigger on an expected table or view, with no lookup.
- `gosmotest`: a panicking rule fails the test with `ErrResponderPanic`.

### Fixes

- `ConnectTimeout` no longer limits how long a query may run or its cancellation.
- Cancelled reads return the context error instead of a partial or successful result.
- Column listings and table scripts are much faster on wide tables with many indexes.
- `Database.DiskUsage` is no longer quadratic on databases with many tables.
- `Table.SpaceUsed` / `TableSpaceUsedAll` are faster on heavily indexed tables.
- The EXECUTE script template no longer clashes with a `@return_value` parameter.

### Changes

- `ConnectionString` now carries `connection timeout=0`: another client must bound login I/O itself.
- `golang.org/x/crypto` v0.62.0.
