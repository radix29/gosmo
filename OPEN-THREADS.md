# Open threads

Open work and settled decisions — nothing else. Close an item by deleting it;
add one whenever something is knowingly left undone. `CLAUDE.md` § Conventions
and `ARCHITECTURE.md` describe what *is*; this file is the only place that
records what is knowingly **not** done, and what must be watched.

It exists because gosmo had nowhere to put either: `PLAN.md` was deleted in
`916c114` as no longer relevant to the project's direction, and the tracking
lines it carried had no home afterwards.

## Version support: the policy, and how it is held

The target is **SQL Server 2016 SP1 and later**. SP1 rather than RTM because
`procedure.go` and `scripter_module.go` emit `CREATE OR ALTER` — as does gossms's
`internal/activity/block.go`, pinned there by its own test.

**The standing check is `TestLiveVersionSweep`** (`live_versionsweep_test.go`):
it calls every read gosmo exposes and reports what the server rejects. Run it
on the *oldest* instance available after any query change. A query naming a
column the instance lacks fails the whole read, and `go test ./...` says
nothing. Its reflective half (`versionsweep_reflect_test.go`) runs each call
under `WithScript`, so a ctx-only write missing from `sweepSkip` fails as
"wrote under the sweep" instead of running against the instance.

A sweep of 0 failures is not proof on its own — it passes just as happily if a
read was never reached. When re-verifying, confirm the reads were actually
*called*: the sweep's `call` helper takes a label, and logging it lists every
method swept. Refusals are gates working, not defects: every on-premises major
refuses the Azure-only DMV reads, and major 13 additionally refuses the 2017+
reads outright with `ErrUnsupportedVersion`.

The gates, recorded because the next audit will otherwise re-derive them:

| Column or construct | Held by |
|---|---|
| `STRING_AGG` (2017) — partition functions and schemes, server and database triggers, foreign keys, audit specifications, role members | `sql_agg.go` `jsonList` aggregates with `FOR JSON PATH` (2016, independent of compatibility level) and `encoding/json` decodes it, so no name is split on a separator. No raw `STRING_AGG` and no `FOR XML PATH` aggregate in non-test source. |
| Column Master Keys: `allow_enclave_computations`, `signature` (2019) | `always_encrypted.go`, `colSince(major, SQLServer2019, …)` |
| Query Store options: the 2017 and 2019 columns | `query_store.go`, `colSince` per column |
| `Table.Detail`'s `ledger_type_desc` (2022) | `table.go`, `colSince(…, SQLServer2022, …)` |
| `Statistic.Header`: DBCC returns 10 columns before 2019, 11 after | `statistics.go` binds **by column name**, with the failure named in the comment |

Which instances exist to sweep against, and the sweep's current result, are
environment facts rather than library facts: gossms's `docs/open-threads.md`
§ Version support carries them, and points here for the table above.

## Resource Governor affinity beyond processor group 0: unit-tested only

Since 2026-10-02 the scripter maps a mask in a later processor group through
`Server.Schedulers` (each group's visible-scheduler count; VIEW SERVER STATE,
refused with `ErrUnsupported` naming it). No instance in the estate has more
than one processor group, so that path is covered only by
`TestResourcePoolAffinityBeyondGroupZero`'s fake sizes. Two assumptions are
unconfirmed against a live multi-group host: that ids continue across groups
by visible-scheduler count (VISIBLE OFFLINE included), and that an external
pool's CPU ids number the same way. Replay on the first multi-group instance.

## azidentity: watch for the removal, not the deprecation

azidentity has **deprecated** `UsernamePasswordCredential` (it lacks MFA),
which `AuthEntraPassword` / ROPC uses at `entra.go` — both the options literal
and `NewUsernamePasswordCredential`. The method is **kept**: it is a supported
gosmo auth mode, verified live on Managed Instance, and both sites carry
`//lint:ignore SA1019` with that reason.

**The thread to watch is azidentity *removing* the type**, at which point ROPC
needs a replacement or the mode goes. Nothing warns of that but a failed build
after a dependency bump.

## Backup and restore `TO URL` have never executed

The statements are built and validated, and no execution has ever been
observed: executing one needs a shared access signature credential on the
container, and none exists on the Managed Instance available for testing.

The library-side question to settle when one does: **`WITH INIT` on a URL
device.** Block-blob backup to URL overwrites through `WITH FORMAT`, not
`INIT`, so a server may refuse the statement `backup.go` builds from
`BackupOptions.Init`. It has not been changed blind, because `INIT` is right
for every disk and tape device and a change would alter those too. gossms has
settled its own side the same way — it keeps `Init: true` on a URL device
rather than special-casing one device kind — so a change here waits on a real
execution, not on a preference.

Restore's URL-side cases, and the dialog behaviour around backup history, are
gossms's: `docs/decisions.md` § Azure SQL Managed Instance.

## Scripter fidelity: what `ScriptTable` still does not recreate

The 2026-09-22 pass (gossms review plan Q2) made `ScriptTable` keep every
feature listed in `ARCHITECTURE.md` § Scripter, and the 2026-09-24 pass
(review plan T7) added graph tables and edge constraints, memory-optimized
tables and hash indexes, FILESTREAM and `TEXTIMAGE_ON`.

The 2026-09-24 review pass (gossms review plan W1) added typed xml columns' schema
collections, `vector(n[, float16])` columns, ordered columnstore indexes,
`HISTORY_RETENTION_PERIOD` and a non-default `LOCK_ESCALATION`
(`live_script_facets_test.go`). `ColumnDefinition` declares the typed xml and
`vector` columns and `CreateIndexRequest.ColumnstoreOrder` the `ORDER (…)`
(2026-10-01). The ordered-columnstore gates (clustered major 16,
nonclustered 17) have no major-16 instance here: 16 itself is argued from
the documentation, and only the refusal on 13/14 and acceptance on 17 are
run live. A `float16` vector needs `PREVIEW_FEATURES = ON` in the
database the script is replayed into (Msg 195 otherwise): the table script
names it in a leading comment and deliberately does not set it
(`live_script_float16_test.go`, 2026-10-01). A procedure or function with a
`float16` parameter gets the same comment, naming the parameters from
`sys.parameters` (2026-10-02). A module that uses the type only in its body —
a local variable, a table variable's or `RETURNS` table's column, a `CAST` in
a view — gets it too, unnamed: a lexical scan of the definition that skips
comments, strings and quoted identifiers (`usesFloat16Vector`, 2026-10-02).
A module that spells it only in **dynamic SQL** gets a note of its own
(`buildsFloat16Vector`, 2026-10-08): its CREATE replays with the setting off,
and running it fails with Msg 195 (`TestLiveFloat16DynamicSQLScript`). Any
EXEC admits every literal, so a false positive is possible. Literals joined by
`+` are folded first (2026-10-13), so a type name split across them is found;
one split around a variable or function call is not.

The 2026-09-24 fix-plan pass (G7–G10) added Always Encrypted columns, ledger
tables, FileTables and external tables. **Refused, not scripted** (an
`ErrUnsupported` error and no script, for every verb), by design rather than
as open work: a ledger history table and a dropped ledger table, which only
the ledger creates. A column dropped from a ledger table is left out of the
script, and the history table and ledger view of the recreated table do not
have it.

What those four kinds still leave out:

- **External tables** are verified live only on Azure SQL Managed Instance —
  no on-premises test instance has PolyBase. `SCHEMA_NAME`, `OBJECT_NAME` and
  `DISTRIBUTION` (elastic query) are unit-tested only, and so are
  `REJECTED_ROW_LOCATION` and `TABLE_OPTIONS` (`sys.external_tables`, read
  from 2022; 2026-10-02) — replay them on the Managed Instance or the first
  PolyBase instance. The data source's database-scoped credential is named, not
  scripted.
  Its user-created statistics are not scripted (`ScriptOptions.Statistics`
  covers disk-based tables and indexed views): `CREATE STATISTICS` on an
  external table imports the remote data to build them, too heavy for a
  script to do unasked.
- **Always Encrypted**: the column master and column encryption keys are
  referenced by name and must exist where the script runs.

Knowingly still missing, each of which recreates a *different* table rather
than failing:

- A disabled **clustered** index is recreated and then disabled, as the
  source is — which takes the replayed table offline, faithfully.
- **Per-column `ANSI_PADDING`** (2026-12-04) is recreated by a CREATE TABLE
  plus an `ALTER TABLE … ADD` per run of columns under each setting
  (`scripter_table_padding.go`, `TestLiveRoundTripANSIPadding` on 13, 14
  and 17). A table whose columns disagree and that cannot be split that way —
  temporal, ledger, graph, memory-optimized, a column set, FILESTREAM,
  partitioned on or `TEXTIMAGE_ON` with its LOB column in a later run, or a
  computed column over a later column — is one CREATE TABLE under ON with a
  comment naming the unpadded columns it recreates padded.
  `Table.AlterColumn` makes an unpadded column padded and cannot help it:
  `ALTER COLUMN` pads whatever the session's `SET ANSI_PADDING` (verified
  on 13, 14 and 17); only a table rebuild keeps it. Documented on the method,
  not refused.

## Scripter fidelity: what `ScriptDatabase` still leaves out

`ScriptDatabase` emits `CREATE DATABASE [name]` with its containment, file
layout, collation and `WITH FILESTREAM (NON_TRANSACTED_ACCESS,
DIRECTORY_NAME), LEDGER = ON`, then the recovery model, compatibility level,
empty and read-only filegroups, **every** `SET` option explicitly whatever its
value, as SSMS does (2026-10-13, so the replaying instance's `model` no longer
leaks in), change tracking when on, Query Store, then under `USE [db]` the TDE
key and the scoped configurations away from their default, `SET ENCRYPTION
ON`, the owner, and last the user access and `READ_ONLY`/`READ_WRITE`. `ACCELERATED_DATABASE_RECOVERY` is
written for a 2019+ source only, with `PERSISTENT_VERSION_STORE_FILEGROUP`
when ADR is on and its version store is off `PRIMARY` (read from
`sys.dm_tran_persistent_version_store_stats` inside the database; a refused
read leaves a comment). A snapshot scripts as `CREATE DATABASE … ON
(…) AS SNAPSHOT OF [source]` and nothing more. The options and change
tracking are read from inside the database: one `AUTO_CLOSE` has closed
reports NULL at server scope for its collation, `TARGET_RECOVERY_TIME`,
`DELAYED_DURABILITY`, ADR and the change tracking retention (its
`sys.change_tracking_databases` row stays; the empty unit dropped `SET
CHANGE_TRACKING` from about one script in four on 14, 2026-11-05) —
`TestLiveScriptDatabaseReadsAClosedDatabaseFromInside` calls the three reads
on a closed database and fails at server scope.
`TestLiveScriptDatabaseFileLayoutRoundTrips`,
`TestLiveScriptDatabaseOptionsRoundTrip`,
`TestLiveScriptDatabaseSnapshotRoundTrips`,
`TestLiveScriptDatabaseContainmentRoundTrips` and
`TestLiveScriptDatabaseInDatabaseSettingsRoundTrip` and
`TestLiveScriptDatabaseKeyLeftByEncryptionOff` replay the script and
compare the catalog (green on 13, 14, 17; FILESTREAM, ADR and LEDGER only on
17). The containment test turns "contained database authentication" on and
back off; the TDE one leaves tempdb encrypted until the instance restarts.
Knowingly left out, each of which a replay silently gets wrong rather than
refuses:

- **TDE**: the key is read whether encryption is on or not — a key left
  behind by `SET ENCRYPTION OFF` is created without `SET ENCRYPTION ON`. Its
  DMV needs VIEW SERVER STATE; without it the key is not scripted, and a
  comment says so — for an unencrypted database that the leftover key was
  not checked (2026-11-05). The protecting certificate or
  asymmetric key is named, not scripted — it must exist, with its private
  key, where the script runs. An asymmetric-key protector is unit-tested
  only (needs EKM).
- **Scoped configurations** are written only where they differ from the
  default (`is_value_default`; on 2016, which lacks it, the four documented
  defaults — any other row is skipped). The value's sql_variant base type
  decides its spelling (`bit` → OFF/ON, an integer type → the number, a
  string → a bare keyword, or an `N'…'` literal when it is not one), the same
  on 2016. The literal form (Azure's `LEDGER_DIGEST_STORAGE_ENDPOINT` URL) is
  unit-tested only (no Azure SQL Database).
- **ADR's version store filegroup on 2019 and 2022 is untested**: no such
  instance exists here, and the DMV's permission differs by version (VIEW
  SERVER STATE before 2022, VIEW DATABASE PERFORMANCE STATE after).
- **The paths and FILESTREAM directory name are the source's own**: replayed
  on the same instance under the same name after a DROP that is right; as a
  copy, the caller edits them.

## Scripter: extended properties beyond tables and modules

`ScriptOptions.ExtendedProperties` restates the properties of every object
a single-object script creates in a table's, a module's, a database's, a
schema's, a user's, a role's, an alias or table type's (and its columns'),
a sequence's, a synonym's, an XML schema collection's, a partition
function's and scheme's and a DDL trigger's script, and of the one index or
constraint `ScriptIndex`, `ScriptCheckConstraint` and `ScriptForeignKey`
create (2026-10-14); since 2026-11-05 also a CLR type's, rule's, default's,
assembly's, plan guide's, Service Broker object's, and a database script's
filegroups' and files'.

By design: a broker priority's are not scripted — no
`sp_addextendedproperty` level names one, so it cannot have any. A table script leaves out its triggers' properties (it does not
create the triggers — `ScriptTrigger` carries them), and a FileTable's
system-defined constraints' and indexes' (AS FILETABLE names those afresh).
A `sql_variant` base type without a case in `extPropType` is a comment, not
a statement — none known to exist.

## Server-role scripting with hidden related principals

`ServerScripter.ScriptServerRole` does not refuse a hidden owner:
`ServerRoleByName` returns an empty Owner and `buildServerRoleScript` omits
AUTHORIZATION, so recreation defaults to the executing principal. Membership
also reflects only visible direct members. This predates the Details metadata
changes; the database-role/schema refusal does not cover this separate API.
Before changing it, exercise a restricted login against throwaway server roles
and define how incomplete membership is reported. DROP-only must remain usable.

## `ScriptTable` is 8–12 round trips — considered, not batched

gossms review plan G15 (2026-10-08) batched `LocalPublications`,
`LocalSubscriptions` and `UserMappingsIn` into one round trip after the
database list (`perDatabaseBatch`). `ScriptTable` was looked at in the same
pass and left alone: it reads through the public `TableByName`,
`scriptOptions`, `Columns`, `Indexes` (two queries), `ForeignKeys`,
`CheckConstraints`, `DataSpace` and, by kind, `EdgeConstraints` and the
schema-bound/referencing reads a DROP needs (with, since 2026-11-05, a
VIEW DEFINITION probe when no dependent is listed) — plus, since 2026-10-13,
one for the extended properties. Batching means splitting each into
a select list and a scanner and reading them as one multi-result-set batch, as
`Database.catalog` does — every family's scan code moves, for one
user-triggered script per table. Worth doing only if a whole-database script
(every table in a loop) is built; then batch per database, not per table.

That is what `ScriptDatabaseObjectList` does (`prefetchTables`). Its
extended properties were still read per table — and again per foreign key,
for its parent table — until gossms review step D1 (2026-11-16) added them to
the batch: a database of 500 tables went from ~1,020 queries to 20, the same
as at 50 tables (`TestLiveScriptingManyTablesReadsPerCallNotPerTable`).

## Whole-database scripting: the prefetch batch (measured, partly fixed)

Measured in D1 (win10cli, SQL Server 17, Extended Events): scripting 500
tables took ~9 s warm and ~11 s cold, all server-side; the prefetch batch
alone ~8.4 s at 500 tables, most of it compiling.

Remeasured 2026-11-18 (gossms fix plan F5, same instance, per-statement
`sys.dm_exec_query_stats` and actual plans): **that compile cost belongs to a
freshly built database.** D1's test creates its tables just before scripting,
so system-table statistics are still moving and five of the ten statements
recompile ("Statistics changed") on every run. Once the database settles, the
plans stay cached between runs (execution_count climbs, plan_generation_num
stays) and a warm prefetch at 500 tables was **~3.2 s of pure execution**.
Only the index-columns and data-space statements still recompile now and then
("Cardinality estimation feedback", cheap). So splitting the batch to keep
plans cached would buy nothing, and was not done.

Per-row scalar functions in `scriptOptionsSelectWith` are not the cost:
replacing all seven `OBJECT_NAME`/`COL_NAME`-style calls changed nothing;
dropping the three JSON subqueries saved ~0.3 s. The cost was the
`sys.filetables` join: the view's full `sysschobjs` scan re-ran once per table
under an empty table spool (500 executions, 2.7 M rows read, ~1.05 s). Gating
the join on `t.is_filetable = 1` took the statement from ~1.45 s to ~0.45 s
and the warm prefetch from ~3.2 s to **~2.1 s** at 500 tables.
`TestLiveScriptingManyTablesReadsPerCallNotPerTable` passes on 17 and 13 (40
round trips at both 50 and 500 tables), as does `TestLiveScriptTableKinds`'s
FileTable case.

What remains at 500 tables, warm: options ~0.45 s, columns ~0.5 s, extended
properties ~0.4 s, indexes ~0.35 s, the rest under 0.15 s each — ordinary
per-row seeks, no further spool rescans. Not worth more for a one-off script.

## Keys `FROM PROVIDER` have never executed

`CreateAsymmetricKeyRequest.FromProvider` and `CreateSymmetricKeyRequest.FromProvider`
(`cryptographic_provider.go`) build `CREATE … FROM PROVIDER` from the
documented grammar and are pinned by unit tests only. Executing one needs an
EKM provider DLL registered with `CREATE CRYPTOGRAPHIC PROVIDER` and `EKM
provider enabled` switched on, and no test instance has one (win10cli: zero
rows in `sys.cryptographic_providers`, the option at 0, 2026-09-22).

What to check when one exists: whether `OPEN_EXISTING` really accepts no
`ALGORITHM` (the builder omits it when the caller leaves it empty), and
whether a provider symmetric key accepts `IDENTITY_VALUE` — refused here
until seen.

## Entra users and Entra login defaults have never executed

`CreateUserRequest{Kind: UserFromExternalProvider}` (with `ObjectID` and
`DEFAULT_SCHEMA` in one `WITH` list), and the external-login half of
`buildLoginScript` (`DEFAULT_DATABASE` and `DEFAULT_LANGUAGE` in one following
`ALTER LOGIN`), are pinned by unit tests only. Every other user kind and the
SQL/Windows login script were replayed on 13 and 17 (2026-09-24,
`live_user_kinds_test.go`); these need a real directory principal, which none
of the test instances has — `t-qmi-01` is reachable with SQL auth, but no Entra
user or group to name.

What to check when one exists: that `FROM EXTERNAL PROVIDER WITH OBJECT_ID =
…, DEFAULT_SCHEMA = …` parses in that order, and that an Entra login takes
`DEFAULT_LANGUAGE` through `ALTER LOGIN` as it does `DEFAULT_DATABASE`.

## Live tests leave non-backup files on 13 and 14 — closed when `GOSMO_LIVE_SSH_HOST` is set

`liveRemoveFile` (`live_remove_file_test.go`) cannot delete a file that is
not a backup (a STANDBY undo `.dat`/`.tuf`, an `.xel`) on 2016 or 2017 with
`xp_cmdshell` off: `xp_delete_files` is 2019+, and `xp_delete_file 0` refuses
anything without a backup header. With `GOSMO_LIVE_SSH_HOST=win10cli` it
falls back to `ssh win10cli del /q "<file>"` (only when the host matches
`@@SERVERNAME`'s machine part); verified on 13 and 14, 2026-11-18. Without the
variable such a file is still logged by name, not failed. The tests
deliberately never enable `xp_cmdshell`.

## Columnstore delta stores: storage reads do not count them

`allocationUnitContainer` (`partition.go`) joins `sys.allocation_units` to
`sys.partitions` by `a.container_id = p.partition_id` only. Four reads use it:
`Table.SpaceUsed`, `Database.TableSpaceUsedAll`, `Database.TableSizes` and
`Index.StorageInfo`.

**The known gap.** A columnstore delta store (OPEN, CLOSED or TOMBSTONE row
group) has its own hobt, which no row of `sys.partitions` owns. Its pages are
not counted, so a columnstore table with a delta store reports less than
`sys.dm_db_partition_stats`. Measured on SQL Server 2022: reserved 584 KB
instead of 848 KB, data 0 KB instead of 104 KB. Rowstore tables match the DMV
exactly, because `partition_id` and `hobt_id` are the same value.

**Why the exact join was reverted.** `4463050` (PR #35) replaced the equality
join with `OR` branches and a correlated `EXISTS` over
`sys.column_store_row_groups`. The optimizer cannot use a hash join on that
condition, so the reads became quadratic in the number of tables. On a
database with 2000 empty tables (SQL Server Express 2022):

| Read | Equality join | `OR` + `EXISTS` join |
|---|---|---|
| `TableSpaceUsedAll` | 0.2–0.4 s | more than 300 s (timeout) |
| `TableSizes` | 0.4 s | more than 60 s (timeout) |
| `Table.SpaceUsed` (one table, 6 columns) | 0.004–0.06 s | 1.8–2.3 s |
| `Table.SpaceUsed` (1000 columns, 498 indexes) | 0.5 s | more than 60 s (timeout) |
| `Index.StorageInfo` (one index of that table) | 0.013 s | about 5 s |

goSSMS Object Explorer Details showed every Tables size as N/A after its 30 s
fetch timeout.

**Options to count the delta store, with the measurements so far:**

1. **Separate delta-store read, added in Go.** Keep the equality join. Send a
   second query that reads only rows of `sys.column_store_row_groups` with a
   `delta_store_hobt_id`, joined to `sys.allocation_units` by equality, grouped
   by `object_id`. Add its pages to the base result.
   - Measured: base 0.2 s plus delta 0.08–0.13 s on the 2000-table database.
     Equal to the DMV for a clustered columnstore, a nonclustered columnstore,
     and after `REORGANIZE` (TOMBSTONE row groups).
   - Risks: one more round trip. The two reads are not one snapshot, so the
     tuple mover can move pages between them (columnstore tables only).
     `TableSizes` must split the delta pages into its `sp_spaceused` counters:
     a clustered columnstore's delta counts as data, a nonclustered one's as
     index. If the delta read fails, return the base result, not an error.
2. **One batch with a table variable.** Fill `@delta` with the same delta
   read, then run the equality-join query with `LEFT JOIN @delta`. One round
   trip and no Go merge code.
   - Measured for `TableSpaceUsedAll` on the 2000-table database, 10 calls
     per sample: 118 ms per call for the equality join, 126 ms for the
     batch. Equal to the DMV for every table, columnstore included.
   - A guard `IF NOT EXISTS (... sys.column_store_row_groups ...)` that runs
     the plain query when no delta store exists costs the same (+7 ms): the
     cost is the read of `sys.column_store_row_groups` itself. Option 1 pays
     it too, plus a round trip.
   - Not adopted for that reason: tables without columnstore must not get
     slower. Adopt only if a 5-7 % slower read is accepted.
   - Risks: more complex SQL text in four places, and a `tempdb` allocation
     per call. Fabric DW does not support table variables; goSSMS does not
     send `TableSpaceUsedAll` there, but check the other three reads.
3. **Delta store in a derived table of the same query** (`UNION ALL` of the
   allocation units and the delta-store units, joined by equality). Measured
   3.5–3.8 s on the 2000-table database: rejected, because the plan depends on
   the optimizer's estimates over catalog views.
4. **Three `UNION ALL` branches per allocation-unit type.** Measured 34–53 s:
   rejected.
5. **Per-object reads** (`Table.SpaceUsed`, `Index.StorageInfo`): a
   `UNION ALL` of the delta-store units filtered to the one object measured
   0.08–0.14 s. This form is safe for the per-object reads only.

**Tests required for any option:**

- Rowstore tables (heap, clustered, nonclustered, LOB and row-overflow data)
  equal `sys.dm_db_partition_stats`, byte for byte, as they do now.
- A clustered and a nonclustered columnstore with an OPEN delta store, and the
  same after `REORGANIZE ... COMPRESS_ALL_ROW_GROUPS`, equal the DMV.
- Each of the four reads stays below 1 s on a database with 2000 tables and
  no columnstore; compare against the equality join on the same instance.
- A database with many columnstore row groups (a large warehouse) stays below
  the goSSMS fetch timeout.
- `TestLiveVersionSweep` on the oldest instance: `sys.column_store_row_groups`
  must exist on every supported version.
- `TestStorageReadsJoinAllocationUnitsByEquality` keeps the join free of `OR`
  and `EXISTS`; change it together with the chosen option.

## Agent schedules are addressed by id — settled, do not re-raise

Schedule names are not unique in msdb (`ARCHITECTURE.md` § Shared schedules).
`ScheduleByName` refuses a shared name with `ErrAmbiguous`; every write sends
`@schedule_id` when the handle has one, and only a `ScheduleRef` falls back
to the name. Do not "simplify" a schedule write back to `@schedule_name` —
`TestScheduleProceduresAddressByKey` fails on it, and msdb answers Msg 14371
as soon as two schedules share the name.

## The two DDL-trigger files stay near-identical — settled, do not re-raise

`database_trigger.go` and `server_trigger.go` duplicate roughly thirty lines:
`scanDatabaseTrigger`/`scanServerTrigger` are twelve identical lines apart
from the receiver, and the `SetEnabled` block below each differs only in the
scope the statement targets (`ON DATABASE` versus `ON ALL SERVER`) and in
which exec helper it reaches (`db.exec` versus `server.exec`).

Reviewed 2026-09-18 and **deliberately left duplicated.** Unifying it needs
either generics over two receivers with different `db`/`server` fields, or a
shared struct both embed — and the second changes the shape of two exported
types for no caller's benefit. Neither pays for itself against thirty lines
that have not drifted.

What was done instead: each `scanX` now carries a comment naming the other as
its twin, so a change to one prompts a look at the other. Keep those two
comments in step if either file moves. A future duplicate-code scan will find
this pair again; this entry is the answer.
