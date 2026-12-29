package gosmo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
)

// ============================================================
// Server (mirrors Microsoft.SqlServer.Management.Smo.Server)
// ============================================================

// Server is the top-level object representing a SQL Server instance.
// Create one with Connect() and use it to enumerate or manage databases,
// logins, server roles, linked servers, and more.
type Server struct {
	db   *sql.DB
	info *ServerInfo
	xe   xeCatalogCache // XEvents.Objects & co., filled on first use

	// builtinPerms is sys.fn_builtin_permissions, read once on the first
	// permission name an allowlist lacks; see builtinPermissionKnown.
	builtinPerms builtinPermissionCache

	// fabricDW selects Fabric Warehouse catalog queries; fixed at connect by
	// detectFabricDW. See IsFabricDW.
	fabricDW bool

	// login is the pool's connector when Connect opened it, nil for
	// NewServer; see InitialDatabase.
	login     *retargetingConnector
	databases databasePoolCache

	// ctx is the Server's lifetime, cancelled by Close. Every statement gosmo
	// runs is bounded by it as well as by the caller's ctx (see bound): closing
	// the *sql.DB alone does not stop a statement in flight, which would keep
	// its session — and whatever it locks — on the server after Close.
	ctx    context.Context
	cancel context.CancelFunc
}

// newServer is the one constructor, so every Server has its lifetime.
func newServer(db *sql.DB) *Server {
	ctx, cancel := context.WithCancel(context.Background())
	return &Server{db: db, ctx: ctx, cancel: cancel}
}

// Close cancels every statement still running through s, then closes the
// pools. Work a caller rooted in Context stops with it.
func (s *Server) Close() error {
	if s.cancel != nil {
		s.cancel()
	}
	return errors.Join(s.closeDatabasePools(), s.db.Close())
}

// Context is cancelled by Close. A caller's own background work that should
// end with the connection — a timer, a poll loop, a statement run on DB()
// directly — derives its context from it; gosmo's own methods need no such
// care, since each is bounded by it already. Never nil: Background for a nil
// Server or one built without Connect or NewServer, which nothing closes.
func (s *Server) Context() context.Context {
	if s == nil || s.ctx == nil {
		return context.Background()
	}
	return s.ctx
}

// bound is ctx, also cancelled when s closes; release frees the link and must
// be called once the statement is done — for a read returning rows, when the
// rows close (dbRows does it). A Server built without newServer (a test's
// bare literal) has no lifetime, and ctx is returned as is.
func (s *Server) bound(ctx context.Context) (_ context.Context, release func()) {
	if s.ctx == nil {
		return ctx, func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

// IsFabricDW reports whether s is a Microsoft Fabric Warehouse (or a SQL
// analytics endpoint), whose catalog lacks much of SQL Server's: gosmo then
// sends Fabric's forms of its catalog reads and scripts. It is decided once,
// at Connect or NewServer, and never changes: see detectFabricDW for the rule,
// and ConnectionOptions.FabricDW to override it.
func (s *Server) IsFabricDW() bool { return s != nil && s.fabricDW }

// DB returns the underlying *sql.DB for ad-hoc queries. A statement run on
// it is bounded only by the context it is given; derive that from Context
// for it to stop at Close.
func (s *Server) DB() *sql.DB { return s.db }

// Info returns server metadata (version, edition, paths ...) as read once, at
// connect. It is a snapshot and is never refreshed: a setting changed since —
// a default data, log or backup directory moved in SSMS or with T-SQL — is
// not in it until the next connect. Read DefaultPaths for directories a
// caller is about to write files to.
func (s *Server) Info() *ServerInfo { return s.info }

// collation is the server's collation, or "" (case-insensitive, per
// CollationIgnoresCase) when the server info was never read.
func (s *Server) collation() string {
	if s.info == nil {
		return ""
	}
	return s.info.Collation
}

// DefaultPaths is the instance's default directories for new data, log and
// backup files.
type DefaultPaths struct {
	Data   string
	Log    string
	Backup string // from the registry on SQL Server 2017 and older; see backupPathFromRegistry
}

// DefaultPaths reads the instance's default data, log and backup
// directories now, rather than from the connect-time snapshot Info holds.
// Anything that places a file — a restore relocating its files, a new or
// attached database, a backup — should use this: with Info's copy, a default
// moved since connect sends the files to the old directory. A path the
// server does not report comes back empty, as it does in Info.
func (s *Server) DefaultPaths(ctx context.Context) (DefaultPaths, error) {
	const q = `
	SELECT SERVERPROPERTY('InstanceDefaultDataPath'),
	       SERVERPROPERTY('InstanceDefaultLogPath'),
	       SERVERPROPERTY('InstanceDefaultBackupPath')`
	var data, log, backup sql.NullString
	if err := s.queryRowScan(ctx, q, nil, &data, &log, &backup); err != nil {
		return DefaultPaths{}, fmt.Errorf("gosmo: read default paths: %w", err)
	}
	p := DefaultPaths{Data: data.String, Log: log.String, Backup: backup.String}
	if p.Backup == "" && s.info != nil {
		p.Backup = s.backupPathFromRegistry(ctx, s.info.Platform)
	}
	return p, nil
}

// Name returns the SQL Server instance name as read once, at connect. Through
// an availability group listener the pool reconnects to the new primary after a
// failover, so it can name an instance the connection has left; CurrentName
// asks.
func (s *Server) Name() string { return s.info.Name }

// CurrentName reads the name of the instance the connection reaches now. It
// differs from Name after an availability group listener has moved to another
// replica.
func (s *Server) CurrentName(ctx context.Context) (string, error) {
	var name sql.NullString
	if err := s.queryRowScan(ctx, "SELECT SERVERPROPERTY('ServerName')", nil, &name); err != nil {
		return "", fmt.Errorf("gosmo: read current server name: %w", err)
	}
	return name.String, nil
}

// CurrentDatabase returns the name of the database the connection is
// currently in: ConnectionOptions.Database at Connect, "master" when that was
// left empty (applyDefaults fills it in, so the login's default database is
// not used); for a Server built by NewServer over a pool whose DSN names no
// database, the login's default; or whatever a session-level USE has since
// switched to.
func (s *Server) CurrentDatabase(ctx context.Context) (string, error) {
	var name string
	if err := s.queryRowScan(ctx, "SELECT DB_NAME()", nil, &name); err != nil {
		return "", fmt.Errorf("gosmo: current database: %w", err)
	}
	return name, nil
}

// CurrentLogin returns the server login name the connection is
// authenticated as (SUSER_NAME()) — the real login behind the
// connection, which for Windows/Entra auth differs from whatever was
// passed as ConnectionOptions.User (often empty for those methods).
// Info().Login holds the same answer from the connect, without a round trip.
func (s *Server) CurrentLogin(ctx context.Context) (string, error) {
	var name string
	if err := s.queryRowScan(ctx, "SELECT SUSER_NAME()", nil, &name); err != nil {
		return "", fmt.Errorf("gosmo: current login: %w", err)
	}
	return name, nil
}

// -- Internal helpers ----------------------------------------------------------

// refusesSingleUser reports whether the instance rejects ALTER DATABASE ... SET
// SINGLE_USER, the statement a forced drop or rename uses to clear a database
// of other connections. A Managed Instance does, with Msg 5008 "This ALTER
// DATABASE statement is not supported" (verified live, 2026-09-11) — and a
// forced drop that led with it failed before reaching the DROP at all.
func (s *Server) refusesSingleUser() bool {
	return s.info.IsManagedInstance()
}

// fromMaster prefixes stmt with USE [master] in the same batch, for a
// statement that fails while the session issuing it is in the database it
// names. A pooled connection is reset on checkout to the DSN's database
// (ConnectionOptions.Database), so with a connection opened on Sales, a DROP
// DATABASE [Sales] ran from inside Sales and failed Msg 3702 — even after
// SET SINGLE_USER, which makes the executing session the single user, and
// killDatabaseSessionsBatch skips @@SPID. The USE lasts only until the pool
// resets the connection again (a server-scope GRANT does the same, see
// Server.ApplyPermission), and
// it is what makes the captured script runnable from a query window sitting in
// the database, as SSMS's own scripts are.
//
// Probed on 17 and 13 from a session in the database (2026-10-22): DROP
// DATABASE (3702), RESTORE from a backup or a snapshot (3102) and
// sp_detach_db (3703) fail there; ALTER DATABASE … MODIFY NAME, SET
// OFFLINE, SET READ_ONLY and MODIFY FILEGROUP … READ_ONLY succeed, and are
// sent as they are.
func fromMaster(stmt string) string {
	return "USE [master];\n" + stmt
}

// killDatabaseSessionsBatch KILLs every other user session in the database
// name — the Managed Instance stand-in for SET SINGLE_USER WITH ROLLBACK
// IMMEDIATE — and waits, bounded, for them to leave, so the statement after
// it finds the database free. A forced drop or rename, and a restore closing
// existing connections, lead their batch with it: in one batch with the
// statement it clears the way for, so a session reconnecting in between has
// no round trip to do it in.
//
// A session counts when the database is its current one or when it holds a
// database lock there: the second catches a request running in the database
// from a session whose context is elsewhere, which DB_ID alone misses. Each
// KILL is in its own TRY because a session can end between the SELECT and
// its KILL, and the "not an active process ID" that raises is not a failure.
// The wait matters because a KILL returns before the session's rollback
// finishes, and until it does the database is still in use and the DROP
// fails with Msg 3702; ROLLBACK IMMEDIATE waits out the same rollback itself.
func killDatabaseSessionsBatch(name string) string {
	return fmt.Sprintf(`DECLARE @db int = DB_ID(%[1]s), @kill nvarchar(max) = N'', @waits int = 0;
SELECT @kill += N'BEGIN TRY KILL ' + CAST(s.session_id AS nvarchar(10)) + N'; END TRY BEGIN CATCH END CATCH; '
FROM sys.dm_exec_sessions AS s
WHERE %[2]s;
EXEC (@kill);
WHILE @waits < 150 AND EXISTS (
    SELECT 1 FROM sys.dm_exec_sessions AS s
    WHERE %[2]s)
BEGIN
    WAITFOR DELAY '00:00:00.200';
    SET @waits += 1;
END`, QuoteLiteral(name), databaseSessionPredicate)
}

// databaseSessionPredicate selects, over sys.dm_exec_sessions AS s, the
// sessions killDatabaseSessionsBatch kills — and therefore the ones it waits
// for. One string for both: the wait once checked only database_id, so a
// session killed for its database lock was left rolling back unwaited and the
// DROP after it failed Msg 3702.
const databaseSessionPredicate = `s.is_user_process = 1 AND s.session_id <> @@SPID
  AND (s.database_id = @db OR s.session_id IN (
    SELECT l.request_session_id FROM sys.dm_tran_locks AS l
    WHERE l.resource_type = N'DATABASE' AND l.resource_database_id = @db))`

// exclusiveBatch renders op — a statement needing the database name to
// itself — as one batch that takes exclusive access with SET SINGLE_USER WITH
// ROLLBACK IMMEDIATE, runs op only if that succeeded, and puts the database
// back to the access mode it had on entry when op fails and the database
// still exists: the forced Database.Drop and Database.Detach.
// (Database.Rename's is renameExclusiveBatch, since which name to release
// depends on whether the rename happened.)
//
// One batch, not three execs, because the slot SINGLE_USER frees is taken
// by whichever session asks first. As separate execs — possibly on different
// pooled connections, a round trip and a pool acquisition apart — a
// reconnecting application could take it in between, and the DROP then
// failed Msg 3702. The restore's CloseExistingConnections (Q4) has the same
// shape; see buildRestoreStatement.
//
// Only a database in a state that accepts the ALTER (singleUserState) is set
// SINGLE_USER. One that is RESTORING (Msg 5052) or RECOVERY_PENDING (Msg
// 5181) refuses it, so the drop never ran and the refusal was the whole
// answer — exactly when deleting the database is the usual next step (probed
// on 17, 2026-10-15). Nobody can be connected to such a database, so op runs
// as it is; the server's own refusal of op (sp_detach_db on a RECOVERY_PENDING
// database, Msg 3707) is then the answer. A database in STANDBY can have
// readers — the log-shipping secondary — so its sessions are killed instead,
// as the restore does, and no access mode is set or released. The state is
// tested in the batch, not read beforehand, so a state change between a read
// and the write cannot bring the failure back.
//
// Two behaviours of the server, both probed on 17.0, fix the rest of the
// shape:
//
// A refused ALTER (Msg 5011 + 5069) is statement-level: the batch carries on,
// so @@ERROR gates op on it — without that, op would run against a database
// whose connections are still open — and both messages reach the caller.
//
// A failed DROP DATABASE (Msg 3709, a snapshot on the database) or
// sp_detach_db aborts the batch despite being severity 16, so a trailing
// repair never ran and the database stayed SINGLE_USER. Inside TRY the
// failure goes to CATCH instead, which repairs and re-raises the original
// error with THROW. Only a database this batch set SINGLE_USER (@closed) is
// released.
func exclusiveBatch(name, op string) string {
	db := QuoteName(name)
	standby := fmt.Sprintf("EXISTS (SELECT 1 FROM sys.databases WHERE name = %s AND state = 0 AND is_in_standby = 1)", QuoteLiteral(name))
	return fmt.Sprintf(`%[4]s
DECLARE @closed bit = 0, @run bit = 0;
IF %[6]s
BEGIN
    ALTER DATABASE %[1]s SET SINGLE_USER WITH ROLLBACK IMMEDIATE;
    IF @@ERROR = 0 SELECT @closed = 1, @run = 1;
END
ELSE IF %[7]s
BEGIN
%[8]s;
    SET @run = 1;
END
ELSE SET @run = 1;
IF @run = 1
BEGIN TRY
    %[2]s;
END TRY
BEGIN CATCH
    IF @closed = 1 AND DB_ID(%[3]s) IS NOT NULL
    BEGIN
        %[5]s
    END;
    THROW;
END CATCH;`, db, op, QuoteLiteral(name), captureAccessMode(name), releaseAccessMode(db, "        "),
		singleUserState(name), standby, killDatabaseSessionsBatch(name))
}

// singleUserState is the EXISTS test that the database is in a state where
// SET SINGLE_USER WITH ROLLBACK IMMEDIATE is accepted and can have sessions to
// close: ONLINE and read-write (not in STANDBY), or EMERGENCY — which a
// sysadmin can be connected to, and where the ALTER succeeds (probed on 17).
// OFFLINE takes the ALTER too but has no sessions, so it is left out with
// RESTORING, RECOVERY_PENDING and SUSPECT, which refuse it.
func singleUserState(name string) string {
	return fmt.Sprintf("EXISTS (SELECT 1 FROM sys.databases WHERE name = %s AND state IN (0, 5) AND is_in_standby = 0)",
		QuoteLiteral(name))
}

// renameExclusiveBatch is exclusiveBatch for ALTER DATABASE … MODIFY NAME:
// the release runs on success too, under the new name, and on failure under
// the old one — never under the new name then, which may be another
// database's.
//
// Renaming onto a system database's name fails the whole batch at compile
// time (Msg 5058, MULTI_USER cannot be set on master) before anything runs,
// which leaves nothing to repair.
func renameExclusiveBatch(oldName, newName string) string {
	return fmt.Sprintf(`%[3]s
DECLARE @closed bit = 0;
ALTER DATABASE %[1]s SET SINGLE_USER WITH ROLLBACK IMMEDIATE;
IF @@ERROR = 0 SET @closed = 1;
IF @closed = 1
BEGIN
    BEGIN TRY
        ALTER DATABASE %[1]s MODIFY NAME = %[2]s;
    END TRY
    BEGIN CATCH
        %[4]s
        THROW;
    END CATCH;
    %[5]s
END;`, QuoteName(oldName), QuoteName(newName), captureAccessMode(oldName),
		releaseAccessMode(QuoteName(oldName), "        "), releaseAccessMode(QuoteName(newName), "    "))
}

// captureAccessMode declares @access, the database's user-access mode before
// an exclusive batch takes it SINGLE_USER, for releaseAccessMode to put back.
// A hard-coded MULTI_USER release opened a database the DBA had left
// RESTRICTED_USER to everyone on every forced rename (gossms always renames
// with force), and on every refused forced drop or detach.
func captureAccessMode(name string) string {
	return fmt.Sprintf("DECLARE @access nvarchar(60) = (SELECT user_access_desc FROM sys.databases WHERE name = %s);",
		QuoteLiteral(name))
}

// releaseAccessMode renders, as one statement, the release of the database
// named by the bracketed db to captureAccessMode's @access: RESTRICTED_USER
// back to RESTRICTED_USER, SINGLE_USER left as it is, and anything else —
// MULTI_USER, or no row read — to MULTI_USER. indent prefixes the ELSE line,
// so the statement sits in whatever block it is placed in.
func releaseAccessMode(db, indent string) string {
	return fmt.Sprintf(`IF @access = N'RESTRICTED_USER' ALTER DATABASE %[1]s SET RESTRICTED_USER;
%[2]sELSE IF ISNULL(@access, N'') <> N'SINGLE_USER' ALTER DATABASE %[1]s SET MULTI_USER;`, db, indent)
}

// batchCutShort reports whether err means an exclusiveBatch did not run to
// its end — so its own MULTI_USER repair may not have run either, and the
// caller must issue one. A server error of ordinary severity is reported
// after the batch has done its own repair (a refused ALTER goes on to the
// @@ERROR gate, a failed op to CATCH); a cancel, an expired deadline, a
// dropped connection or a severity-20+ error ends the batch where it stands
// — TRY/CATCH catches neither an attention nor a severity-20 error.
//
// Repairing only then, rather than after any error, keeps the contract that a
// refused ALTER leaves the access mode alone: a database deliberately left
// RESTRICTED_USER whose forced drop was refused must not come back MULTI_USER.
func batchCutShort(err error) bool {
	me, ok := errors.AsType[mssql.Error](err)
	return !ok || me.Class >= 20
}

// ReleaseIdleConnections closes every connection sitting idle in the pool, so
// that none of this Server's own sessions is left inside a database a
// following statement needs exclusive access to.
//
// A database-scoped read switches its pooled connection into the database
// and hands it back; the driver resets the session only on the connection's
// next use, so until then the idle session sits in that database holding a
// shared database lock — for up to ConnectionOptions.ConnMaxIdleTime. A
// detach, a rename, SET READ_ONLY, SET READ_COMMITTED_SNAPSHOT or a
// filegroup's READ_ONLY issued straight after such a read fails (Msg 3703,
// 5070) or waits behind the caller's own session. Every method here that
// issues one of those calls this first; call it before issuing one by hand.
//
// Connections checked out at the time are untouched, and the pool
// configuration is not changed: each idle connection is taken and discarded.
// The idle count is read again before each take, so connections another
// goroutine takes first end the loop early instead of each costing a fresh
// dial that is only discarded (database/sql has no take-only-if-idle, so a
// take racing between the read and Conn can still dial one); and the count
// read on entry bounds it, so a pool other goroutines keep refilling cannot
// hold it. Under WithScript it does
// nothing.
func (s *Server) ReleaseIdleConnections(ctx context.Context) error {
	if Scripting(ctx) {
		return nil
	}
	secondary, release := s.leaseCachedDatabasePools()
	defer release()
	for _, pool := range append([]*sql.DB{s.db}, secondary...) {
		for range pool.Stats().Idle {
			if pool.Stats().Idle == 0 {
				break
			}
			conn, err := pool.Conn(ctx)
			if err != nil {
				return fmt.Errorf("gosmo: release idle connections: %w", err)
			}
			// Not Close: that would return it to the idle list, which is what
			// this is emptying.
			DiscardConn(conn)
		}
	}
	return nil
}

// releaseIdle is ReleaseIdleConnections for a method about to need exclusive
// access. Best effort: a failure to acquire is the statement's own failure a
// moment later, reported there with what was being attempted.
func (s *Server) releaseIdle(ctx context.Context) { _ = s.ReleaseIdleConnections(ctx) }

// repairTimeout bounds a repair's statement. Short on purpose: an access-mode
// repair runs while the caller still holds the single-user slot, a window's
// re-enable has nothing to wait for either, and a repair that hangs is worse
// than one that gives up.
const repairTimeout = 10 * time.Second

// repair runs fn, the statement that puts back what a write changed for its
// own purposes — an access mode a forced write set (restoreAccessMode and its
// variants), or a disable window's closing re-enable (withAuditDisabled,
// auditSpecScope.withDisabled, EventSession.Alter's stop window) — under ctx's
// values but not its cancellation, bounded at repairTimeout.
//
// The case a repair exists for is the one where ctx is already dead: SET
// SINGLE_USER WITH ROLLBACK IMMEDIATE waits out the rollback of whatever it
// killed, a user cancels a slow Apply, a deadline runs out inside the window.
// A repair issued on that context fails without reaching the server, leaving
// the database locked to a single login, or auditing switched off, exactly
// when the write promised it would not. Same shape, and the same reason, as
// capturePlan's deferred SET ... OFF (executionplan.go).
//
// The values are kept, so under WithScript the repair is still captured rather
// than run, and a rename inside an audit window still restores under its new
// name. The repair is not reported to a statement observer: it puts back what
// the write changed (see WithStatementObserver).
//
// A failed repair is never discarded: on a failure path it goes through
// withRepair, alongside the write's own error.
func repair(ctx context.Context, fn func(context.Context) error) error {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(unobserved(ctx)), repairTimeout)
	defer cancel()
	return fn(rctx)
}

// withRepair is err, the failure that made a repair necessary, with the
// repair's own failure rerr joined after it as a *RepairError when there was
// one. The write's error stays first — it is what the caller asked about, and
// errors.Is/As still find it — but a failed repair leaves the database
// SINGLE_USER or auditing switched off, which the caller has to be told rather
// than find out.
func withRepair(err, rerr error) error {
	if rerr == nil {
		return err
	}
	return errors.Join(err, &RepairError{Err: rerr})
}

// RepairError is the failure of the statement that puts back what a write
// changed for its own purposes, joined after the write's error: a forced Drop,
// Detach, Rename or a Restore with CloseExistingConnections cut short whose
// database could not be set back from SINGLE_USER, or a failed write inside an
// audit, audit specification or event session's disable window that could not
// re-enable it. Its message says what was left behind.
//
// The write's own error is usually a cancellation, which a caller tends to
// report as just "cancelled" — errors.AsType finds this one so that the state
// the server was left in is reported too.
type RepairError struct{ Err error }

func (e *RepairError) Error() string { return e.Err.Error() }
func (e *RepairError) Unwrap() error { return e.Err }

// restoreAccessMode puts a database this package set to SINGLE_USER back to
// mode, the access mode it had before (accessModeBefore) — the repair after a
// forced detach or drop cut short with the database still there. A database
// that was SINGLE_USER already is left as it is.
func (s *Server) restoreAccessMode(ctx context.Context, name string, mode UserAccess) error {
	return s.repairAccessMode(ctx, name, mode,
		fmt.Sprintf("ALTER DATABASE %s SET %s", QuoteName(name), releaseMode(mode)))
}

// restoreAccessModeAfterRename is restoreAccessMode for a forced rename cut
// short, when nothing says whether the rename happened: the old name still
// existing means it did not. A name taken by another database is the one
// case where the new name exists and the rename did not happen — and there the
// old name exists too, so the other database is never touched.
func (s *Server) restoreAccessModeAfterRename(ctx context.Context, oldName, newName string, mode UserAccess) error {
	m := releaseMode(mode)
	return s.repairAccessMode(ctx, oldName, mode, fmt.Sprintf(`IF DB_ID(%s) IS NOT NULL ALTER DATABASE %s SET %s
ELSE IF DB_ID(%s) IS NOT NULL ALTER DATABASE %s SET %s`,
		QuoteLiteral(oldName), QuoteName(oldName), m, QuoteLiteral(newName), QuoteName(newName), m))
}

// repairAccessMode runs stmt, an access-mode repair of the database name, via
// repair — nothing at all when the database was SINGLE_USER before the write.
// Its error says what the failure leaves behind, since the caller sees it
// joined after the write's own (withRepair).
func (s *Server) repairAccessMode(ctx context.Context, name string, mode UserAccess, stmt string) error {
	if mode == UserAccessSingle {
		return nil
	}
	err := repair(ctx, func(ctx context.Context) error {
		_, err := s.exec(ctx, stmt)
		return err
	})
	if err != nil {
		return fmt.Errorf("gosmo: database %q may still be SINGLE_USER: setting it back to %s failed: %w",
			name, releaseMode(mode), err)
	}
	return nil
}

// releaseMode is the mode a repair releases to: RESTRICTED_USER kept, anything
// else MULTI_USER — the same rule as the batches' releaseAccessMode, and never
// a string spliced in unchecked.
func releaseMode(mode UserAccess) UserAccess {
	if mode == UserAccessRestricted {
		return UserAccessRestricted
	}
	return UserAccessMulti
}

// accessModeBefore reads the database's user-access mode ahead of an
// exclusive batch, for the client-side repair of a batch cut short: by then
// the database is SINGLE_USER and what it was has gone with the batch's own
// @access (captureAccessMode). Best effort, like the repair it serves — a
// failed read, or no row, answers MULTI_USER, the release used before the
// mode was kept. Nothing to repair under WithScript, so nothing is read.
func (s *Server) accessModeBefore(ctx context.Context, name string) UserAccess {
	if Scripting(ctx) {
		return UserAccessMulti
	}
	var mode string
	if err := s.queryRowScan(ctx, "SELECT user_access_desc FROM sys.databases WHERE name = @p1",
		[]any{name}, &mode); err != nil {
		return UserAccessMulti
	}
	return UserAccess(mode)
}

// query runs a server-scoped, rows-returning read against the pool — the
// Server-level counterpart of Database.query. A single read is idempotent, so
// a transient failure (IsTransient: a dropped connection, a deadlock victim,
// one of Azure SQL's transient errors) is re-run on a fresh connection, up to
// readRetryAttempts tries in all (withRetry). Unlike Database.query there is
// no database to enter, so q runs as given. Inside InTransaction it runs on
// the transaction's connection and is never retried.
func (s *Server) query(ctx context.Context, q string, args ...any) (*dbRows, error) {
	ctx, release := s.bound(ctx)
	var rows *sql.Rows
	var err error
	if t := txFrom(ctx, s); t != nil {
		// Never retried: a fresh connection is outside the transaction.
		var conn sqlConn
		if conn, err = t.serverConn(ctx); err == nil {
			rows, err = conn.QueryContext(ctx, q, args...)
			err = withAllMessages(err)
		}
	} else {
		rows, err = withRetry(ctx, func() (*sql.Rows, error) {
			return s.db.QueryContext(ctx, q, args...)
		})
	}
	if err != nil {
		release()
		return nil, err
	}
	return &dbRows{Rows: rows, release: release, ctx: ctx}, nil
}

// queryRow runs a server-scoped, single-row read and hands the result to
// scan, retrying the whole query+scan as one unit on a transient connection
// failure. Unlike query (and unlike Database.queryRow), this can't hand the
// caller a live *sql.Row to scan later: QueryRowContext itself never
// returns an error — it only ever surfaces at Scan — so the scan has to run
// inside the retried closure to be covered by it at all. scan is usually
// row.Scan(&dest1, &dest2, ...) wrapped in a closure, or — for the several
// row types with a shared scanX(server, row.Scan) helper (see
// agent_schedule.go/agent_alert.go/agent_operator.go) — a closure around
// that call instead.
func (s *Server) queryRow(ctx context.Context, scan func(*sql.Row) error, q string, args ...any) (err error) {
	ctx, release := s.bound(ctx)
	defer release()
	defer func() {
		if err == nil {
			err = ctx.Err()
		}
	}()
	if t := txFrom(ctx, s); t != nil {
		conn, err := t.serverConn(ctx)
		if err != nil {
			return err
		}
		return withAllMessages(scan(conn.QueryRowContext(ctx, q, args...)))
	}
	_, err = withRetry(ctx, func() (struct{}, error) {
		return struct{}{}, scan(s.db.QueryRowContext(ctx, q, args...))
	})
	return err
}

// queryRowScan is a queryRow convenience for the common case of scanning
// straight into a fixed list of destinations, sparing the caller a
// `func(row *sql.Row) error { return row.Scan(dest...) }` closure of their
// own. Callers that need to do something other than a bare Scan (e.g. the
// shared scanAlert/scanOperator/scanSchedule helpers in
// agent_alert.go/agent_operator.go/agent_schedule.go) should keep calling
// queryRow directly.
func (s *Server) queryRowScan(ctx context.Context, q string, args []any, dest ...any) error {
	return s.queryRow(ctx, func(row *sql.Row) error { return row.Scan(dest...) }, q, args...)
}

// execScan runs stmt — a write that reads a value back, such as an EXEC with
// an OUTPUT parameter followed by a SELECT of it — and scans its one row into
// dest, exactly once. It is queryRowScan without withRetry, and that is the
// whole point: a connection that breaks after the server has run the write
// but before the row arrives fails with one of the errors IsRetryable
// accepts, and a retry would run the write a second time. sp_send_dbmail was
// the case: a retried send queued the message twice.
//
// It does not handle Scripting(ctx) or observe: a caller's scripted text
// differs from what it runs (a named result column), so the caller does both.
func (s *Server) execScan(ctx context.Context, stmt string, args []any, dest ...any) error {
	ctx, release := s.bound(ctx)
	defer release()
	var conn sqlConn = s.db
	if t := txFrom(ctx, s); t != nil {
		c, err := t.serverConn(ctx)
		if err != nil {
			return err
		}
		conn = c
	}
	return withAllMessages(conn.QueryRowContext(ctx, stmt, args...).Scan(dest...))
}

// loadInfo populates s.info. It runs two statements rather than one, and the
// split is load-bearing: every value in the first is a SERVERPROPERTY or
// @@VERSION call that any login can make, while the second reads
// sys.dm_os_sys_info, which needs VIEW SERVER STATE (VIEW SERVER PERFORMANCE
// STATE on SQL Server 2022 and later). Joined into one statement — as this was
// until 2026-08-25 — the DMV's permission check fails the whole SELECT, and
// since Connect calls loadInfo, a db_owner with no server-level rights could
// not open a connection at all.
//
// Only the first statement's failure is fatal. The second degrades to
// SysInfoUnavailable so the connection still succeeds.
func (s *Server) loadInfo(ctx context.Context) error {
	const q = `
	SELECT
		SERVERPROPERTY('ServerName')           AS server_name,
		SERVERPROPERTY('Edition')              AS edition,
		SERVERPROPERTY('ProductVersion')       AS product_version,
		SERVERPROPERTY('ProductLevel')         AS product_level,
		SERVERPROPERTY('Collation')            AS collation,
		CAST(SERVERPROPERTY('IsClustered')  AS INT),
		CAST(SERVERPROPERTY('IsHadrEnabled') AS INT),
		CAST(SERVERPROPERTY('IsSingleUser') AS INT),
		CAST(SERVERPROPERTY('EngineEdition') AS INT),
		@@VERSION,
		SERVERPROPERTY('InstanceDefaultDataPath'),
		SERVERPROPERTY('InstanceDefaultLogPath'),
		SERVERPROPERTY('InstanceDefaultBackupPath'),
		SUSER_NAME()`

	info := &ServerInfo{}
	var isClustered, isHADR, isSingleUser, engineEdition sql.NullInt64
	var osVer, dataPath, logPath, backupPath, login sql.NullString

	if err := s.queryRowScan(ctx, q, nil,
		&info.Name, &info.Edition, &info.ProductVersion, &info.ProductLevel,
		&info.Collation, &isClustered, &isHADR, &isSingleUser, &engineEdition, &osVer,
		&dataPath, &logPath, &backupPath, &login,
	); err != nil {
		return fmt.Errorf("gosmo: load server info: %w", err)
	}

	const sysInfoQuery = `
	SELECT osi.physical_memory_kb / 1024, osi.cpu_count
	FROM   sys.dm_os_sys_info osi`

	var memMB, cpuCount sql.NullInt64
	if err := s.queryRowScan(ctx, sysInfoQuery, nil, &memMB, &cpuCount); err != nil {
		info.SysInfoUnavailable = true
	}

	info.IsClustered = isClustered.Int64 == 1
	info.IsHADREnabled = isHADR.Int64 == 1
	info.IsSingleUser = isSingleUser.Int64 == 1
	info.EngineEdition = EngineEdition(engineEdition.Int64)
	info.OSVersion = osVer.String
	info.Platform = platformFromVersionString(osVer.String)
	info.PhysicalMemoryMB = memMB.Int64
	info.LogicalCPUCount = int(cpuCount.Int64)
	info.DefaultDataPath = dataPath.String
	info.DefaultLogPath = logPath.String
	info.DefaultBackupPath = backupPath.String
	info.Login = login.String

	parts := strings.SplitN(info.ProductVersion, ".", 4)
	if len(parts) >= 3 {
		info.VersionMajor, _ = strconv.Atoi(parts[0])
		info.VersionMinor, _ = strconv.Atoi(parts[1])
		info.VersionBuild, _ = strconv.Atoi(parts[2])
	}
	if info.DefaultBackupPath == "" {
		info.DefaultBackupPath = s.backupPathFromRegistry(ctx, info.Platform)
	}
	s.info = info
	return nil
}

// backupPathFromRegistry reads the instance's configured backup directory out
// of the registry. SERVERPROPERTY('InstanceDefaultBackupPath') is SQL Server
// 2019 (15.x) and later and returns NULL before it, while the Data and Log
// properties are populated on every version — so without this, everything that
// defaults a backup location (Server Properties' default locations, Back Up
// Database, the destination browser, New Backup Device, New Audit) comes up
// blank on 2017 and older.
//
// Windows only: there is no registry on Linux, and every caller already copes
// with an empty path, so a failure here — no registry key, or a login without
// the rights to run xp_instance_regread — returns "" rather than failing the
// connection loadInfo is part of.
//
// xp_instance_regread rewrites MSSQLServer to the instance's own key, so this
// is right for a named instance without composing the path by hand.
func (s *Server) backupPathFromRegistry(ctx context.Context, platform string) string {
	if platform != "Windows" {
		return ""
	}
	const q = `
DECLARE @path nvarchar(4000);
EXEC master.dbo.xp_instance_regread N'HKEY_LOCAL_MACHINE',
     N'Software\Microsoft\MSSQLServer\MSSQLServer', N'BackupDirectory', @path OUTPUT;
SELECT @path`

	var path sql.NullString
	if err := s.queryRowScan(ctx, q, nil, &path); err != nil {
		return ""
	}
	return path.String
}

// platformFromVersionString extracts the host OS family from @@VERSION,
// whose last line reads "... (64-bit) on Windows 10 Pro ..." or "...
// (64-bit) on Linux (Ubuntu 24.04) ...".
//
// Azure names no host at all — a Managed Instance's banner is "Microsoft SQL
// Azure (RTM) - 12.0.2000.8 ..." with neither suffix — so without the third
// case every Azure edition reports its platform as unknown. "Azure" is the
// truthful answer there: the host OS is not the caller's to see, and the
// hosting model is what a caller displaying this actually wants to know.
func platformFromVersionString(v string) string {
	switch {
	case strings.Contains(v, " on Windows"):
		return "Windows"
	case strings.Contains(v, " on Linux"):
		return "Linux"
	case strings.Contains(v, "Microsoft SQL Azure"):
		return "Azure"
	}
	return ""
}
