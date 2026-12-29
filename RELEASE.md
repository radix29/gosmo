# Release notes

The current release, in brief. Detail and history are in
[CHANGELOG.md](CHANGELOG.md).

## v0.7.1

### New

- `AvailabilityGroup.LocalServerName`: the instance that answered the read.
- `Server.CurrentName`: the instance the connection reaches now.

### Fixes

- `IsLocalPrimary` wrong through a listener after a failover.
- Configuration-only replicas could not be created or added.

### Changes

- `Server.Name` is documented as the connect-time name.
- `gosmotest` availability group rows take one more column.
