# CLAUDE.md

Context for Claude Code sessions on **gosmo**.

## What this is

Pure-Go (no CGO) library mimicking SQL Server Management Objects (SMO) without
WMI/COM, over `github.com/microsoft/go-mssqldb`. Go 1.27. Module
`github.com/radix29/gosmo`.

- `ARCHITECTURE.md`: API map (Mermaid), feature map, errors, authentication,
  connection internals. Diagrams live in `diagram/*.mmd`; only
  `diagram/00-map.mmd` is inlined. Read § Maintaining this document before
  touching a diagram.
- Read only what the task touches: `quoting.go`'s doc comments for anything
  building an identifier or literal; `server_databases.go`/`login.go`'s for
  handle-vs-lookup.

## This is a library, not gossms's back end

**goSSMS** (`~/go/gossms`) is the main consumer, developed alongside via an
active `replace github.com/radix29/gosmo => ../gosmo`. **It is not the
definition of gosmo's API** — gosmo has other users.

- **Never remove or narrow a capability because gossms doesn't call it** —
  files, exported methods/types/fields, or fields only some paths populate.
  (The 2026-09-22 removal of the context-free `Foo` delegates and `*Seq`
  iterators was a one-off author waiver, not a precedent.)
- Unused surface may be made faster, have its doc made accurate, or be pinned
  with a test. Removal or narrowing — raise it instead.
- Optimisation preserves the API: same signature, results, errors.
- Adding capability for gossms is encouraged — as a library feature, not a shim.

## Build & verify

```
go build ./...  &&  go test ./...  &&  gofmt -w .  &&  go vet ./...
staticcheck ./...           # must stay clean; deadcode is not a gate here (library surface)
go test -race -count=1 ./...  # a change touching concurrency (retry, pool, gosmotest); before a tag
go vet -tags livedb ./...   # after any rename, and before a tag
go test -tags livedb . -run '^(TestLiveA|TestLiveB)$' -livedb '<dsn>'   # the tests a change touches
go test -tags livedb . -short -livedb '<dsn>'   # broad check: skips tests over 15 s
GOSMO_LIVE_SSH_HOST=win10cli go test -tags livedb ...   # on 13/14: lets cleanup delete non-backup files over ssh
```

Live runs cover what the change touches; the full run (~16 min per instance)
is for a tag. A live test taking 15 s or more starts with `skipSlowInShort(t)`.

Plain `go`, no Makefile. `go test ./...` uses fakes (`captureConn`,
`fakeQueryConn`) and needs no server. `gosmotest` is exported for callers'
tests (gossms's `object` commands): a change to how gosmo sends a database read
(`procRead`, `useBatch`) must keep `gosmotest`'s unwrapping and
`gosmotest_test.go` in step. Real SQL behaviour must also run against a live
instance (details not in the repo; ask): create throwaway objects, exercise the
write, drop them; never mutate pre-existing objects.

- **A live test drops its login with `liveDropLogin`**: a bare `DROP LOGIN` fails
  while a closed pool's session lingers, and the login left behind fails the
  next run.
- **`go vet ./...` does not compile the `livedb` tests** — the 2026-09-17 `Ref`
  rename silently broke 17 of them. Hence the `-tags livedb` line.
- **Every write has an offline test of its exact statement.** Add the case to
  the matching `script_*_write_test.go` table (`drop_rename_test.go` for a
  one-statement drop) in the same change; a write that reads first uses a
  row-serving fake driver (`login_map_test.go`). Mutation-check it — swap a
  parameter name or drop a `dbo` default and confirm the case fails; a case
  built from the constant the code uses proves nothing.
- **A DSN test asserts what the driver parses**, not only what gosmo writes
  (four Entra methods shipped unable to connect): go through `buildConnector`
  and assert on `msdsn.Parse(dsn).Parameters` (`auth_test.go`'s `driverParams`).
  A known unfixed bug is pinned with a `knownBroken` marker.
- **Every native connector dial, including sign-in probes, uses `newLoginConnector`.**
  The driver's `connection timeout` also limits query I/O; it is not a
  substitute for the login-only bound.
- **A live test closes its connection with `t.Cleanup`, never `defer`,** when it
  drops objects in a `t.Cleanup` — a deferred close runs first and every drop
  fails silently.
- **Read another database's catalog under `USE [db]`, never `[db].sys.…` from
  master** — an ad-hoc plan keeps the database id it compiled against, so after
  a drop/recreate reassigns ids the same text reads the other database.
- **A script's database settings are read from inside the database**
  (`Database.queryRow`, as `readDatabaseLayout`): a database with `AUTO_CLOSE`
  closed reports NULL in many columns at server scope, so a read looks complete
  yet drops a statement.
- **A live test creates or replays memory-optimized objects through
  `liveExecMemoryOptimized` / `liveRunMemoryOptimizedScript`** — Msg 701 there
  is the host's memory and skips; elsewhere it fails.
- **After a change to quoting, `NameKey` or script-text rewriting**
  (`bindScriptArgs`, `alterModuleDefinition`, `ParseServerAddress`), run
  `go test -run XXX -fuzz FuzzNames -fuzztime 60s -fuzzminimizetime 0`; a
  crasher's `testdata/fuzz/` file stays as the regression seed. A change to
  `tsql.Spans` also runs `FuzzSpans` in `./tsql`, one to `dac/dacpac` `FuzzOpen` there, one to `dac/model`'s reader or `dac/bcp` `FuzzRead` there.
- **A field of a `dac/model` view is a name seen in a package**: add what writes it
  to `dac/testdata/corpus` first (its README has the steps), then run
  `go test -tags livedb ./dac/model -run TestLiveDefaults`.
- **A change to `dac/ddl` runs `go test -tags livedb ./dac/ddl -run TestLiveCreate`
  on every version**: Microsoft's sqlpackage reads back what was created. What the
  corpus lacks goes into `dac/ddl/testdata/extra.sql`.
- **`collation_case_tables.go` is generated** (which letters each collation
  pairs ignoring case). Regenerate it against the newest instance with
  `go test -tags livedb . -run TestLiveCaseTables -update-case-tables -livedb '<dsn>'`
  (~4 min), then run it again without the flag on every instance; never
  hand-edit it.
- **`policy_facet_catalog.json.gz` is generated** by
  `scripts/policy-facet-catalog.ps1`, on a Windows host with the newest SQL
  Server's SQLPS module. After regenerating, run
  `go test . -run PolicyFacetCatalog` and `TestLivePolicyFacetCatalog` on every
  instance; never hand-edit it.
- **`testdata/policy/expressions.json` holds Microsoft's library's answers**: add
  a case as `name` and `xml`, then regenerate with
  `scripts/policy-expressions.ps1` on the same kind of host.
- **`testdata/policy/evaluations.json` is the same for what an expression
  evaluates to** (`scripts/policy-evaluations.ps1`). A change to a policy
  property's SQL (`policy_eval_props.go`) or to how targets are picked runs
  `TestLivePolicyFacetValues` and `TestLivePolicyEvaluate` with
  `-policy-library <host>` on every instance: they compare with that library.
- Build and test **here** before relying on a change from gossms — a gossms
  build compiles only the packages it imports.

## Conventions

- **One form, context first.** Every database-touching method takes `ctx` first
  and has no other form — no `Foo`/`FooContext` pair (the old pairs were 707
  untested delegates, one miswired). Accessors over fetched state take no ctx.
- **Errors** wrap with `%w`, prefixed `gosmo: ` + the attempted operation:
  `fmt.Errorf("gosmo: drop statistic %q: %w", st.Name, err)`. An error wrapping
  nothing is a refusal: `invalidf` for the caller's arguments
  (`ErrInvalidRequest`), `unsupportedf` when gosmo has no form for the request
  (`ErrUnsupported`) — `invalid_request_test.go` enforces it. The prefix goes on
  once: an unexported helper whose caller wraps leaves it off; a caller of an
  exported method returns its error as is (`TestNoWrapOfAnAlreadyPrefixedError`).
- **A write never goes through `query`/`queryRow*`** — they retry (`withRetry`),
  and a write retried after a broken connection runs twice. A write that reads a
  value back (an `OUTPUT` parameter) uses `execScan`.
  `write_through_read_test.go` enforces it.
- **Row iteration.** Every `query` gets `defer rows.Close()` and a checked
  `rows.Err()`; it and every `rows.Scan` wrap with the *same* message as the
  query error (else a mid-iteration failure surfaces as a bare `context deadline
  exceeded`). List reads use `scanRows` (`helpers.go`); where a family `scanX(owner, scan)`
  builds the row, a list is `readAll` and a by-name read `readByName`; rows folded into
  a map or groups go through `readRows`, one of several result sets through `eachRow`; any other single-row read
  ends in `foundRow`, or `rowErr` when it fills in more after the row
  (`sql.ErrNoRows` → `notFoundf`). Hand-roll only where no row is not an error.
  Shared scan helpers (`scanColumns`, `scanExtProps`, `scanEffectivePermissions`,
  `securityPredicates`, `indexColumns`, `execWithProgress`) return bare errors on
  purpose; their callers wrap.
- **Quoting** — `quoting.go`'s and `tsql/quote.go`'s doc comments are the
  authority. The text layer (quoting, comment safety, the `tsql.Spans` scanner)
  lives in package `tsql`, stdlib-only (`TestImportsOnlyStdlib`); the root's
  `QuoteName`/`QualifiedName`/`QuoteLiteral`/`QuoteAnsiLiteral`/`UnquoteName`
  forward to it. `QuoteName`/`qualifiedName` bracket an identifier;
  `QuoteLiteral` builds a whole literal; `escapeSingle` (`helpers.go`) escapes
  inside quotes already in the format string. An identifier *inside* a literal
  (`OBJECT_ID`, `DBCC SHOW_STATISTICS`, `fn_listextendedproperty`) needs both:
  `escapeSingle(t.FullName())`. Wrong forms resolve to the wrong object or NULL —
  and a NULL `object_id` means "every object" to `sys.dm_db_index_physical_stats`.
  `identifier_quoting_test.go` pins it. Prefer a query parameter where accepted.
  A catalog `*_desc` keyword, numeric text or stored name going into a script
  passes `catalog_keyword.go`'s `scriptKeyword`/`scriptInteger`/
  `scriptObjectName` (closed set, else a placeholder the server refuses);
  `TestNoRawStringFieldIsInterpolatedIntoSQL` fails on a bare `%s` field.
- **A name built-in compared with a parameter is collated**:
  `SCHEMA_NAME(x.schema_id) COLLATE DATABASE_DEFAULT = @p1`. A `USE d; …` batch
  (a read inside `InTransaction`, `useBatch`) binds parameters in the starting
  database's collation, so the bare form fails Msg 468 and costs three round
  trips; a pooled read (`procRead`) binds them in `d`.
  `collation_lookup_test.go` enforces it, `filterColumns` maps included.
- **A name or stored value written into a script comment is wrapped**:
  `tsql.CommentSafe` inside `--` (a line break ends the comment),
  `tsql.BlockCommentSafe` inside `/* */` (`*/` closes it, `/*` nests). Otherwise
  the remainder runs as T-SQL. `comment_safe_test.go` lists every site; a new one
  goes there too.
- **SQL the caller writes with a clause after it goes through `sqlText`**
  (`quoting.go`): a trailing `--` comment would swallow the clause with no error.
- **A name from the catalog is matched exactly.** Picking one of several fetched
  rows by name goes through `matchName` (`helpers.go`): exact first, a single
  case-insensitive match only as fallback, several `ErrAmbiguous`. A bare
  `strings.EqualFold` takes the wrong sibling in a `_CS_` database
  (`IX_a`/`ix_A`); comparing two catalog names is `==`.
- **Never query inside a `rows.Next()` loop.** `Database.query` pins its own
  pooled connection (`dbRows`), so per-row lookups hold the outer connection
  while acquiring more — pool exhaustion. Fetch children in one query ordered by
  parent id and group in Go (`Table.Indexes`: 42 round trips → 2).
  `TestNoQueryInsideARowScan` enforces it.
- **A per-database batch names `sp_executesql` through a variable**
  (`perDatabaseExec`): a literal `EXEC [db].sys.sp_executesql` resolves at
  compile, so one database that cannot be entered (Msg 924) fails the whole
  batch before its TRY runs — hidden while the plan is cached. Its CATCH skips
  only a can't-enter error (`perDatabaseSkipErrors`); anything else is the read's
  failure (an empty CATCH hid broken queries from `TestLiveVersionSweep`).
- **Gate a version only through `version_gate.go`** — `colSince`/`bitSince` for a
  column, `atLeast`/`before` (on `Server`/`Database`, or `majorAtLeast`/
  `majorBefore` on a `major int`) for everything else. Major 0 (unread, or Azure)
  is newest; a bare `major < int(…)` blanked AG columns on every Managed
  Instance. Never gate at or below 2016, the floor. Callers gate through the
  exported `ServerInfo.AtLeast`/`AtLeastBuild`, the same comparison.
  `TestVersionGatesGoThroughMajorAtLeast` enforces it.
- **Zoneless server clocks are `time.UTC`, never `time.Local`** — go-mssqldb
  returns `datetime` in UTC, so hand-decoded values (`parseSQLAgentDate`,
  error-log lines) must match.
- **Files.** One per subject area (`table.go`, `index.go`, …), `helpers.go` for
  cross-file helpers, `types.go` for shared enums. Over ~900 lines is a prompt to
  split along existing section banners: extract by exact line range, diff
  byte-for-byte, then delete the source.
- **A new exported read is swept**: `TestSweepCoversEveryRead` fails until
  reflection reaches it, or `live_versionsweep_reads_test.go` calls it and
  `sweepMustCall` lists it, or `sweepElsewhere` names the live test that does.
- **Script mode.** `TestEveryWriteHasAScriptChange` calls every exported write
  under it; one needing real arguments gets them in `scriptChangeArgs`.
  `WithScript` collects statements instead of executing;
  `Scripting(ctx)` detects it. A path that *reads* to decide what to write breaks
  under it:
  - A `Create*` reading its object back returns a name-only handle under
    `Scripting(ctx)` via `createdObject` (`helpers.go`); a new one must too.
  - A write mirroring onto the receiver (`Rename` → `.Name`, `SetEnabled` →
    `.IsEnabled`) goes through `setIfApplied`, never direct assignment.
  - Bound parameters in a captured statement are substituted to literals
    (`bindScriptArgs`) — nothing binds `@p1` in a query editor.
  - A write sending a secret (password, credential secret, key source) goes
    through `execSecret`/`execPasswords`, never plain `exec`, and gets a row in
    `secret_redaction_test.go` — captures and observers carry a placeholder
    (`WithScriptSecrets` opts a capture back in).
- **Every `Create*` is `CreateX(ctx, CreateXRequest) (*X, error)`.** The request
  is a value; the result comes back through `createdObject` (the `XRef` handle
  under `Scripting(ctx)` or when the new row isn't visible). A full description
  that `Alter` takes too is an `XDefinition` (`ServerAuditDefinition`).
- **An `Alter` argument whose unset fields mean "leave as stored" is
  `XChanges`** (`JobChanges`, `QueueChanges`, `DatabaseFileChanges`), not
  `Options`/`Settings`. A shared CREATE-and-ALTER `WITH` list
  (`ResourcePoolOptions`) or a T-SQL `SET (…)` mirror (`QueryStoreOptions`) is
  not a patch and keeps its name.
- **A description of one part — a file, replica, column, listener — is
  `XSpec`**: an element of a request's list (`DatabaseFileSpec`,
  `AvailabilityReplicaSpec`, `FullTextIndexColumnSpec`) or the argument of a
  write that adds or emits that part (`AvailabilityGroup.AddListener`'s
  `AvailabilityListenerSpec`, `Certificate.Backup`'s
  `CertificateBackupSpec`). Plain fields, no `Ref`, no writes of its own.
- **A write on an existing object is a method on its handle** —
  `db.ViewRef(s, n).Drop(ctx)`, `t.Rename(ctx, n)` — never
  `Parent.VerbX(ctx, name, …)`. A new family gets its `Ref` and writes together.
- **Catalog state is an exported field, not an accessor** (`Login.SID`,
  `Table.Name`, `Database.State`). Only derivations (`Database.IsSystem`,
  `IsSnapshot`) and back-pointers stay methods. Don't add an accessor over a
  scanned field.
- **A whole feature behind a shared name prefix is a facet**, not a run of
  prefixed methods on `Database`/`Server`: a value handle holding only the
  parent, returned by a no-context, no-I/O method named for the feature, whose
  methods drop the prefix — `d.QueryStore().TopResourceQueries(ctx, opts)`, not
  `d.QueryStoreTopResourceQueries`. A facet changes nothing about lookups, `Ref`
  semantics or `WithScript`; its result and option types keep their names
  (`QSQueryStat`). Seven exist: `d.QueryStore()`, `d.ServiceBroker()`,
  `d.FullText()`, `s.Mail()`, `s.Policies()`, `s.IntegrationServices()` and `XEvents()` (on both `Server` and `Database`:
  one type whose session methods follow the scope it came from, like
  `EventSession`). Agent (`Jobs`, `Alerts`, …) stays unprefixed on `Server`, as
  do Resource Governor (`ResourceGovernor`/`ResourceGovernorRef` already name
  the singleton), Backup (operations, not a family) and `Server.FullTextInfo`
  (a one-method facet adds nothing) — decided 2026-11-12. A facet type
  holding a `ctx`-only read is pointed at by `reflectSweep` in
  `live_versionsweep_test.go` and listed in `sweptTypes`; its `ctx`-only writes
  go in `sweepSkip`.
- **Every type holding a parent exposes it** as `Database() *Database` or
  `Server() *Server` — one line, no context, never another name (`Server.DB()` is
  the `*sql.DB` pool). `parent_accessor_wiring_test.go` enforces it; deliberate
  omissions go in `parentAccessorExceptions` with a reason.
- **The `Ref` suffix marks a lookup-free handle** — this bullet is the authority
  (gossms's `CLAUDE.md`, `docs/decisions.md` and `dbOf` in
  `internal/tui/explorer_object_ops.go` point here). `Server.DatabaseRef(name)`
  carries only the name, no query; `Server.DatabaseByName(name)` reads the
  catalog. Not interchangeable: only the populated one answers field questions,
  and only the handle works with nothing to read — no connection, or an object a
  script is about to *create* (a New-X dialog's Script Changes). `WithScript`
  alone is not that case: it intercepts writes only, so by-name reads still hit
  the server.
  - Nearly every object family pairs `XRef` with `XByName` (list:
    `grep -h 'func .*Ref(' *.go`; facet handles such as `Mail.AccountRef`,
    `XEvents.SessionRef`, `Table.FullTextIndexRef` included). Two singletons have
    a handle with no name: `MasterKeyRef` and `ResourceGovernorRef`, read by
    `MasterKey` and `ResourceGovernor`. Every other by-name lookup is `*ByName`
    with no handle.
  - **Agent schedule names are not unique** — address a schedule by its
    `schedule_id` (`ScheduleByID`, `Schedule.key`) where an id is in hand.
    `ScheduleByName` returns `ErrAmbiguous` for a shared name.
  - **A child read keyed by a catalog id the handle lacks** refuses it with
    `ErrHandleNotLoaded` before any query (`requireID`; `Table.requireLoaded`) —
    or, where the id is one cheap lookup by name away (`Job.id`,
    `Login.identity`), looks it up without caching it. Never query with the zero
    id: it answers "no children". A new such read gets a row in
    `handle_not_loaded_test.go`.
  - A schema-scoped handle takes its schema as given and refuses an empty one on
    write (`ErrSchemaRequired` via `requireSchema`).
  - `Endpoint` deliberately has no handle: `IsSystem` derives from a scanned id,
    so a name-only handle would refuse every write (see `endpoint.go` above
    `ErrSystemEndpoint`).
  - **A new handle method takes the `Ref` suffix** — it stops
    `s.Database("x").State()` compiling into a silent zero value. See `go doc
    gosmo.Server.DatabaseRef`.
  - **A result row is never named `…Ref`** — it has nothing to look up
    (`OperatorAlert`, not `AlertNotificationRef`).
- **Every read returning a type fills every field it declares.** Where a read
  cannot (the server hides the source), the field's doc names that read and the
  zero must not be a plausible value. A new field only one of several reads fills
  is a bug. `Users`/`UserByName` share one select (`userSelect`, pinned by
  `TestUsersFillsWhatUserByNameFills`); `DatabaseFiles` is the documented
  exception for a database that cannot be entered.

## Open threads

`OPEN-THREADS.md` holds work knowingly left undone and what to watch (azidentity's
deprecated ROPC credential, the version-support gate table, backup `TO URL`).
Deferred work, or a lesson belonging in neither this file nor `ARCHITECTURE.md`,
goes there — not into a commit message.

## Release

`RELEASE.md` is the current release, `CHANGELOG.md` the history; don't edit either
in a feature or fix unless asked. gossms cannot release while gosmo's `HEAD` is
untagged — tag and push here first.
