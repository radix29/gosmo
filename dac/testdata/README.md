# Test corpus for DACPAC and BACPAC

| Path | What |
|---|---|
| `corpus/*.sql` | sources of the test databases; `-- @since N` limits a batch to major version N and later |
| `packages/<13, 14, 17>/` | what Microsoft's sqlpackage made of them on that version |
| `corpus/options.sql` | the options and attributes the others leave at their defaults |
| `projects/` | SQL projects, and `build.sh` that builds them on a host with the .NET SDK |
| `packages/projects/` | the packages built from them |

`dac/internal/oracle` judges with them; its package comment says how. sqlpackage
(170.4.83.3 made these files) is needed only for the commands below, on the
PATH, and never by gosmo itself.

```sh
O=./dac/internal/oracle
go test $O                                                         # offline, on the checked-in packages
go test -tags livedb $O -run TestLiveCorpus -livedb '<dsn>'        # the databases still give these packages
go test -tags livedb $O -run TestLiveCorpus -livedb '<dsn>' -update-corpus   # after changing a source
go test -tags livedb $O -run TestLiveRoundTrip -livedb '<dsn>'     # Microsoft's Import and Publish, compared
go test -tags livedb $O -run TestLiveStrictOracleMutations -timeout 30m      # after a new sqlpackage or option
dac/testdata/projects/build.sh <ssh host>
```

- Use `-parallel 4`, or `-parallel 1` on a server short of memory.
- After changing a source, update the packages on every version, then run the
  mutation test with `-update-blind-spots` and read what changed.
- Values must be the same in every run: no `SYSDATETIME()`, `NEWID()` or
  server-made history rows.

`dac/internal/oracle/testdata/script_blind_spots.txt` lists what the strict
script does not notice and only `ModelDiff` does. `DoAllowPageLocks` of a
primary key is there because the corpus has it only on memory-optimized tables.
