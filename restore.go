package gosmo

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// ============================================================
// Restore
// ============================================================

// RestoreOptions configures a RESTORE DATABASE or RESTORE LOG operation.
type RestoreOptions struct {
	// Database is the target database name (required).
	Database string
	// Action: DATABASE (default), LOG, or FILES.
	Action BackupAction
	// Files and FileGroups name the logical files / filegroups a
	// BackupActionFiles restore covers — see BackupOptions.Files for why
	// these are clauses on a RESTORE DATABASE rather than a verb of their own.
	Files      []string
	FileGroups []string
	// Devices is where the backup is read from (required) — DiskTarget,
	// URLTarget or DeviceTarget, several for a striped backup.
	Devices []BackupTarget
	// FileNumber selects which backup set on the device to restore (RESTORE's
	// WITH FILE = n, 1-based, as reported by BackupHeader.Position). Zero
	// leaves the clause off, which SQL Server reads as the first set — so a
	// device holding an appended differential or log needs this set
	// explicitly, or the full backup at position 1 is restored instead.
	FileNumber int
	// RelocateFiles maps logical file names to new physical paths.
	RelocateFiles []RelocateFile
	// Recovery is the state the restore leaves the database in; the zero
	// value writes no clause, which SQL Server reads as RECOVERY.
	Recovery RestoreRecovery
	// StandByFile is the undo file RestoreWithStandBy writes to, required by
	// it and refused with any other Recovery.
	StandByFile string
	// CloseExistingConnections clears the database of other connections
	// before the RESTORE, in the same batch — SSMS's "Close existing
	// connections to destination database". Run as a separate statement
	// first, the single-user slot it frees is open to anyone until the
	// RESTORE arrives, and a reconnecting application takes it and fails the
	// restore with "Exclusive access could not be obtained".
	//
	// An online database is set SINGLE_USER WITH ROLLBACK IMMEDIATE and,
	// when that succeeded and it is still online, read-write and SINGLE_USER
	// after the RESTORE, released to the access mode it had before —
	// RESTRICTED_USER back to RESTRICTED_USER, anything else to MULTI_USER. A
	// RESTORE that succeeded leaves the backup's own access mode, which is
	// kept; one that failed leaves the batch's SINGLE_USER, which a refused
	// RESTORE does not stop the batch from releasing. Restore repairs it
	// again, off the caller's cancellation, only if the batch itself was cut
	// short. A database that does not exist yet or is RESTORING has
	// nobody to close and is left alone. One in STANDBY refuses the ALTER
	// but can have readers, so its sessions are killed instead and no access
	// mode is changed. A Managed Instance refuses SET SINGLE_USER, so
	// Server.BuildRestoreStatement and Restore kill the database's
	// sessions there too, whatever its state, and change no access mode.
	CloseExistingConnections bool
	// Replace forces restoration over an existing database.
	Replace bool
	// Checksum verifies backup checksums.
	Checksum bool
	// Stats controls progress reporting frequency (e.g. 10 = every 10%).
	// If Progress is set and Stats is left at 0, it defaults to 10 so
	// percent-complete messages actually get emitted.
	Stats int
	// Credential names the SQL Server credential a RESTORE ... FROM URL
	// authenticates to Azure Storage with — see BackupOptions.Credential,
	// including why the shared access signature form leaves it empty.
	Credential string
	// StopAt performs a point-in-time restore, to this moment read as the
	// *server's* local wall-clock time. Its date and time-of-day fields are
	// sent as written, to the millisecond, and its Location is ignored: no
	// zone conversion is made, because RESTORE reads STOPAT in the server's
	// time zone and a caller already passing server-local times must keep
	// getting the point they asked for. A time taken in UTC or the client's
	// zone restores to the wrong point unless the zones agree — convert it
	// with In first. SQL Server rounds the milliseconds to datetime's 1/300 s.
	StopAt *time.Time
	// Progress, if set, is called for every message SQL Server emits while
	// the restore runs, including the "N percent processed" notices STATS
	// produces — pct is -1 for a message that doesn't carry a percentage.
	Progress func(pct int, message string)
}

// RelocateFile maps a logical file name to a new physical path.
type RelocateFile struct {
	LogicalName  string
	PhysicalName string
}

// Restore performs a RESTORE DATABASE (or LOG) operation.
func (s *Server) Restore(ctx context.Context, opts RestoreOptions) error {
	if opts.Progress != nil && opts.Stats == 0 {
		opts.Stats = 10
	}
	sqlText, err := s.BuildRestoreStatement(opts)
	if err != nil {
		return err
	}

	// The mode before the batch, for the repair below; the batch's own
	// @access goes with it when it is cut short. Read only where the batch
	// sets an access mode at all.
	mode := UserAccessMulti
	closing := opts.CloseExistingConnections && !s.refusesSingleUser()
	if closing {
		mode = s.accessModeBefore(ctx, opts.Database)
	}
	if opts.Progress == nil || Scripting(ctx) {
		_, err = s.exec(ctx, sqlText)
	} else if err = refuseInTx(ctx, s, "restore with progress"); err != nil {
		return err
	} else {
		err = s.execWithProgress(ctx, sqlText, opts.Progress)
		if err == nil {
			observe(ctx, s, ScriptEntry{Server: scriptServerName(ctx, s), SQL: sqlText})
		}
	}
	if err != nil {
		// The batch's own release does not run when the batch is cut
		// short — a cancel or an expired deadline, the likeliest ways for a
		// long restore to fail. Only then: a failed RESTORE is
		// statement-level (Msg 3201/3013 at severity 16, probed on 17 and
		// 13), so the batch has already released what it took, and a
		// repair after any error would flip a database deliberately left
		// RESTRICTED_USER to MULTI_USER (see batchCutShort). A database left
		// RESTORING, or never created, is not touched. The restore's error
		// comes first; a failed repair is joined after it (withRepair).
		cutShort := closing && batchCutShort(err)
		err = fmt.Errorf("gosmo: restore %q: %w", opts.Database, err)
		if cutShort {
			err = withRepair(err, s.releaseAfterRestore(ctx, opts.Database, mode))
		}
		return err
	}
	// RESTORING refuses every login (Msg 927), and the reset of a pooled
	// session in it.
	if opts.Recovery == RestoreWithNoRecovery {
		s.leftLoginDatabase(ctx, opts.Database, "master")
	}
	return nil
}

// BuildRestoreStatement returns the T-SQL RESTORE statement opts describes,
// without executing it — the RESTORE counterpart of BuildBackupStatement.
// Restore validates and builds the statement the same way, then runs
// what this returns.
//
// The statement is laid out over several lines — the target, the devices,
// then one WITH option per line — because a restore that relocates files
// carries a MOVE clause per database file, each holding two full paths. On
// one line that runs to several hundred columns, and a caller scripting it
// for review (goSSMS's Restore dialog does) sees the RESTORE with every MOVE
// off the right edge of the editor, which reads as the MOVE clauses being
// missing entirely. Whitespace is not significant to SQL Server here, so the
// executed statement is unchanged.
//
// With CloseExistingConnections the result is a batch — see that field — in
// the form the instance accepts: SET SINGLE_USER, or killing the database's
// sessions on a Managed Instance, which refuses SET SINGLE_USER. That is why
// this is a Server method: until 2026-09-23 a package-level
// BuildRestoreStatement sat beside this one and always wrote the SINGLE_USER
// form, which a Managed Instance fails.
//
// The result starts with USE [master] (see fromMaster): a RESTORE run from
// a session in the database it restores fails Msg 3102 — the session gossms
// and the like hold when their connection names that database, and a query
// window opened on it, where the scripted form is run.
func (s *Server) BuildRestoreStatement(opts RestoreOptions) (string, error) {
	stmt, err := buildRestoreStatement(opts, s.refusesSingleUser())
	if err != nil {
		return "", err
	}
	return fromMaster(stmt), nil
}

// buildRestoreStatement is Server.BuildRestoreStatement, closing existing
// connections by killing sessions rather than by SET SINGLE_USER when
// killSessions is set.
func buildRestoreStatement(opts RestoreOptions, killSessions bool) (string, error) {
	if opts.Database == "" {
		return "", invalidf("gosmo: restore: database name is required")
	}
	if err := checkTargets("restore", opts.Devices); err != nil {
		return "", err
	}
	opts.Action = cmp.Or(opts.Action, BackupActionDatabase)
	if !validBackupAction(opts.Action) {
		return "", invalidf("gosmo: restore: unrecognized action %q", opts.Action)
	}
	if !restoreRecoveryNames[opts.Recovery] {
		return "", invalidf("gosmo: restore: unrecognized recovery %q", opts.Recovery)
	}
	if (opts.Recovery == RestoreWithStandBy) != (opts.StandByFile != "") {
		return "", invalidf("gosmo: restore: a standby file goes with, and only with, RestoreWithStandBy")
	}

	// FILES is not a RESTORE verb any more than it is a BACKUP one — see
	// BuildBackupStatement.
	action := opts.Action
	if action == BackupActionDifferential || action == BackupActionFiles {
		action = BackupActionDatabase
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "RESTORE %s %s", action, QuoteName(opts.Database))
	if opts.Action == BackupActionFiles {
		spec, err := backupFileSpec("restore", opts.Files, opts.FileGroups)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&sb, " %s", spec)
	}
	sb.WriteString("\nFROM ")
	sb.WriteString(targetList(opts.Devices))

	var withs []string
	if opts.FileNumber > 0 {
		withs = append(withs, fmt.Sprintf("FILE = %d", opts.FileNumber))
	}
	for _, rf := range opts.RelocateFiles {
		withs = append(withs, fmt.Sprintf("MOVE %s TO %s",
			QuoteLiteral(rf.LogicalName), QuoteLiteral(rf.PhysicalName)))
	}
	switch opts.Recovery {
	case RestoreWithRecovery, RestoreWithNoRecovery:
		withs = append(withs, string(opts.Recovery))
	case RestoreWithStandBy:
		withs = append(withs, fmt.Sprintf("STANDBY = %s", QuoteLiteral(opts.StandByFile)))
	}
	if opts.Replace {
		withs = append(withs, "REPLACE")
	}
	if opts.Checksum {
		withs = append(withs, "CHECKSUM")
	}
	if opts.Credential != "" {
		withs = append(withs, fmt.Sprintf("CREDENTIAL = %s", QuoteLiteral(opts.Credential)))
	}
	if opts.Stats > 0 {
		withs = append(withs, fmt.Sprintf("STATS = %d", opts.Stats))
	}
	if opts.StopAt != nil {
		withs = append(withs, "STOPAT = "+datetimeLiteral(*opts.StopAt))
	}
	if len(withs) > 0 {
		fmt.Fprintf(&sb, "\nWITH %s", strings.Join(withs, ",\n     "))
	}
	if !opts.CloseExistingConnections {
		return sb.String(), nil
	}
	if killSessions {
		return killDatabaseSessionsBatch(opts.Database) + ";\n" + sb.String() + ";", nil
	}
	// Online and read-write: a database that does not exist yet or is RESTORING
	// has no connections to close. One in STANDBY refuses the ALTER but is
	// readable, so it has readers — the log-shipping secondary — and they
	// would fail the RESTORE with "Exclusive access could not be obtained";
	// they are killed instead, as on a Managed Instance, and no access mode
	// is set, so none is released.
	//
	// The release afterwards is to the mode captured before, and only of a
	// database still SINGLE_USER. RESTORE replaces the access mode with the
	// backup's own (probed on 17, 2026-10-14: a RESTRICTED_USER backup
	// restored over a MULTI_USER or SINGLE_USER database comes back
	// RESTRICTED_USER, a MULTI_USER one over a RESTRICTED_USER database
	// MULTI_USER, and a NORECOVERY restore carries it through to the RECOVERY),
	// so after a successful RESTORE the mode is the backup's and is kept. The
	// SINGLE_USER left behind is the batch's own: a RESTORE that failed, or
	// one that does not replace the database (a file restore). A backup taken
	// SINGLE_USER restores SINGLE_USER and cannot be told apart from that, so
	// it is released too — a database locked to one session after a restore
	// that was asked to close connections is the worse outcome. The hard-coded
	// SET MULTI_USER this replaced opened a database the DBA had left
	// RESTRICTED_USER to everyone when the RESTORE was refused, and opened a
	// restored RESTRICTED_USER backup when it succeeded.
	db := QuoteName(opts.Database)
	online := restoreOnline(opts.Database, "")
	standby := fmt.Sprintf("EXISTS (SELECT 1 FROM sys.databases WHERE name = %s AND state = 0 AND is_in_standby = 1)", QuoteLiteral(opts.Database))
	return fmt.Sprintf(`%[6]s
DECLARE @closed bit = 0;
IF %[1]s
BEGIN
    ALTER DATABASE %[2]s SET SINGLE_USER WITH ROLLBACK IMMEDIATE;
    IF @@ERROR = 0 SET @closed = 1;
END
ELSE IF %[4]s
BEGIN
%[5]s;
END;
%[3]s;
IF @closed = 1 AND %[7]s
BEGIN
    %[8]s
END;`, online, db, sb.String(), standby, killDatabaseSessionsBatch(opts.Database),
		captureAccessMode(opts.Database), restoreOnline(opts.Database, "SINGLE_USER"),
		releaseAccessMode(db, "    ")), nil
}

// restoreOnline is the EXISTS test that the database is online and read-write
// (not in STANDBY) — and, when access is set, in that user-access mode.
func restoreOnline(name, access string) string {
	cond := ""
	if access != "" {
		cond = " AND user_access_desc = " + QuoteLiteral(access)
	}
	return fmt.Sprintf("EXISTS (SELECT 1 FROM sys.databases WHERE name = %s AND state = 0 AND is_in_standby = 0%s)",
		QuoteLiteral(name), cond)
}

// releaseAfterRestore is restoreAccessMode for a restore with
// CloseExistingConnections cut short: it releases the database to mode only
// if it is still online, read-write and SINGLE_USER — the batch's own
// SINGLE_USER. A database left RESTORING, never created, or carrying the
// access mode of a backup that did restore is not touched.
func (s *Server) releaseAfterRestore(ctx context.Context, name string, mode UserAccess) error {
	return s.repairAccessMode(ctx, name, mode, fmt.Sprintf("IF %s\n    ALTER DATABASE %s SET %s",
		restoreOnline(name, "SINGLE_USER"), QuoteName(name), releaseMode(mode)))
}

// backupHistorySelect is the msdb read behind BackupHistory and LastBackups
// (which put their own WHERE after it), at package scope so
// TestBackupHistoryQueryWrapsEveryNullableColumn can check that every
// nullable column is still wrapped.
//
// backupmediafamily has one row per media family *and* per mirror, so the
// join returns a striped set once per stripe. Only the first mirror is read
// (any mirror is a complete copy), and groupBackupFamilies folds the families
// back into one BackupInfo per set — which is why each ORDER BY keeps a set's
// rows together, in family order.
const backupHistorySelect = `
SELECT ISNULL(bs.database_name,'')` + backupHistoryColumns

// backupHistoryColumns is backupHistorySelect after its first column, the
// database name, which LastBackups replaces with the current database's.
const backupHistoryColumns = `, ISNULL(bs.name,''), ISNULL(bs.description,''),
       ISNULL(bs.type,''),
       bs.backup_start_date, bs.backup_finish_date, ISNULL(bs.backup_size,0),
       ISNULL(bmf.physical_device_name,''), ISNULL(bs.user_name,''),
       ISNULL(bs.server_name,''),
       ISNULL(bs.database_version,0), ISNULL(bs.compatibility_level,0),
       ISNULL(bs.position,0), ISNULL(bs.backup_set_id,0), ISNULL(bs.media_set_id,0),
       ISNULL(bms.mirror_count,1), ISNULL(bs.is_copy_only,0),
       ISNULL(CONVERT(varchar(40), bs.first_lsn),''), ISNULL(CONVERT(varchar(40), bs.last_lsn),''),
       ISNULL(CONVERT(varchar(36), bs.backup_set_uuid),''),
       ISNULL(CONVERT(varchar(36), bs.differential_base_guid),''),
       ISNULL(CONVERT(varchar(36), bs.first_recovery_fork_guid),''),
       ISNULL(CONVERT(varchar(36), bs.last_recovery_fork_guid),''),
       ISNULL(CONVERT(varchar(40), bs.fork_point_lsn),'')
FROM   msdb.dbo.backupset bs
JOIN   msdb.dbo.backupmediafamily bmf ON bmf.media_set_id = bs.media_set_id AND bmf.mirror = 0
LEFT JOIN msdb.dbo.backupmediaset bms ON bms.media_set_id = bs.media_set_id`

// BackupHistory returns the backup history for a database from msdb, newest
// first, one BackupInfo per backup set whatever number of files it was striped
// over — see BackupInfo.Devices.
//
// Every column read here is nullable in msdb, and a NULL in any of them used
// to kill the whole read — which took Database Properties' General page, the
// Backup History viewer and Restore's backup-history source down with it. On
// an on-prem instance the columns happen to be populated by whatever ran the
// backup, so this never showed; Azure SQL Managed Instance's automated backups
// leave physical_device_name, user_name and server_name NULL, and
//
//	sql: Scan error on column index 7, name "physical_device_name"
//
// was the entire General page. A NULL means "not recorded", so every column is
// ISNULL'd in the query *and* scanned through a sql.Null* destination: the
// ISNULL is what the server sends, the Null destination is what survives a
// column this list forgets to wrap. Do not narrow either half back because a
// particular server populates the columns.
func (s *Server) BackupHistory(ctx context.Context, databaseName string) ([]*BackupInfo, error) {
	rows, err := s.query(ctx, backupHistorySelect+`
WHERE  bs.database_name = @p1
ORDER  BY bs.backup_finish_date DESC, bs.backup_set_id DESC, bmf.family_sequence_number`, databaseName)
	perFamily, err := scanRows(rows, err, fmt.Sprintf("backup history for %q", databaseName), scanBackupInfo)
	if err != nil {
		return nil, err
	}
	return groupBackupFamilies(perFamily), nil
}

// scanBackupInfo reads one backupHistorySelect row — see BackupHistory for
// why every column goes through a sql.Null* destination.
func scanBackupInfo(scan func(...any) error) (*BackupInfo, error) {
	b := &BackupInfo{}
	var dbName, setName, desc, bType, device, user, server sql.NullString
	var start, finish sql.NullTime
	var size, dbVersion, compat, position, setID, mediaSetID, mirrors sql.NullInt64
	var copyOnly sql.NullBool
	var firstLSN, lastLSN, setGUID, baseGUID sql.NullString
	var firstFork, lastFork, forkPoint sql.NullString
	if err := scan(
		&dbName, &setName, &desc, &bType,
		&start, &finish, &size,
		&device, &user, &server,
		&dbVersion, &compat,
		&position, &setID, &mediaSetID, &mirrors,
		&copyOnly,
		&firstLSN, &lastLSN, &setGUID, &baseGUID,
		&firstFork, &lastFork, &forkPoint,
	); err != nil {
		return nil, err
	}
	b.DatabaseName, b.BackupSetName, b.Description = dbName.String, setName.String, desc.String
	b.BackupStart, b.BackupFinish = start.Time, finish.Time
	b.BackupSize = size.Int64
	b.DeviceName, b.UserName, b.ServerName = device.String, user.String, server.String
	b.Devices = []string{device.String}
	b.DatabaseVersion = int(dbVersion.Int64)
	b.CompatibilityLevel = CompatibilityLevel(compat.Int64)
	b.Position, b.BackupSetID, b.MediaSetID = int(position.Int64), setID.Int64, int(mediaSetID.Int64)
	b.MirrorCount = max(int(mirrors.Int64), 1)
	b.SetType = backupSetTypeFromHistory(bType.String)
	b.IsCopyOnly = copyOnly.Bool
	b.FirstLSN, b.LastLSN = firstLSN.String, lastLSN.String
	b.BackupSetGUID, b.DifferentialBaseGUID = setGUID.String, baseGUID.String
	b.FirstRecoveryForkGUID, b.LastRecoveryForkGUID = firstFork.String, lastFork.String
	b.ForkPointLSN = forkPoint.String
	return b, nil
}

// DatabaseLastBackups is one database's most recent backup of each kind, as
// msdb recorded them. A nil backup is none in msdb: never taken, or its
// history deleted (sp_delete_backuphistory, a restored msdb).
type DatabaseLastBackups struct {
	DatabaseName  string
	RecoveryModel RecoveryModel
	// Full is the last full database backup, Differential the last
	// differential and Log the last log backup. A copy-only backup counts
	// (BackupInfo.IsCopyOnly says which it was): it restores like any other,
	// though it is no differential's base.
	Full, Differential, Log *BackupInfo
}

// LastBackups returns, for every database on the instance but tempdb and the
// database snapshots (neither can be backed up), its last full, differential
// and log backup, in database name order — the "when was each database last
// backed up" check, in two round trips whatever the number of databases. A
// database with no backup in msdb is listed with nil backups, which is the
// point: BackupHistory per database can only show backups that exist.
//
// msdb keys its history by database name, so a database dropped and
// recreated under the same name shows its predecessor's backups, as SSMS
// does. The name is resolved as the server resolves it (DB_ID, under the
// instance collation), not byte for byte: on a case-insensitive instance
// history recorded as "salesDB" is the database now named "SalesDb", on a
// case-sensitive one it is not. File, filegroup and partial backups are not
// read.
func (s *Server) LastBackups(ctx context.Context) ([]*DatabaseLastBackups, error) {
	const dbs = `
SELECT name, recovery_model_desc
FROM   sys.databases
WHERE  database_id <> 2 AND source_database_id IS NULL
ORDER  BY name`
	rows, err := s.query(ctx, dbs)
	out, err := scanRows(rows, err, "last backups", func(scan func(...any) error) (*DatabaseLastBackups, error) {
		l := &DatabaseLastBackups{}
		var model sql.NullString
		if err := scan(&l.DatabaseName, &model); err != nil {
			return nil, err
		}
		l.RecoveryModel = RecoveryModel(model.String)
		return l, nil
	})
	if err != nil {
		return nil, err
	}
	// The newest set of each kind per database, its families in order. msdb
	// records a name, spelled as it was then; DB_ID resolves it by the
	// instance's rules to the database it names now, which keys the newest
	// and names the row — so the Go side never compares the history's
	// spelling. History no database answers to is a dropped database's.
	rows, err = s.query(ctx, `
SELECT ISNULL(d.name,'')`+backupHistoryColumns+`
JOIN  (SELECT backup_set_id, database_id
       FROM  (SELECT backup_set_id, DB_ID(database_name) AS database_id,
                     ROW_NUMBER() OVER (PARTITION BY DB_ID(database_name), type
                                        ORDER BY backup_finish_date DESC, backup_set_id DESC) AS rn
              FROM   msdb.dbo.backupset
              WHERE  type IN ('D', 'I', 'L') AND DB_ID(database_name) IS NOT NULL) AS ranked
       WHERE  rn = 1) AS newest ON newest.backup_set_id = bs.backup_set_id
JOIN   sys.databases d ON d.database_id = newest.database_id
ORDER  BY bs.backup_set_id, bmf.family_sequence_number`)
	perFamily, err := scanRows(rows, err, "last backups", scanBackupInfo)
	if err != nil {
		return nil, err
	}
	// The rows carry sys.databases' own name for the database, so this is an
	// exact match; NameKey under the server collation keeps it one should a
	// row carry another spelling the server calls the same name.
	collation := s.collation()
	byName := make(map[string]*DatabaseLastBackups, len(out))
	for _, l := range out {
		byName[NameKey(collation, l.DatabaseName)] = l
	}
	for _, b := range groupBackupFamilies(perFamily) {
		l := byName[NameKey(collation, b.DatabaseName)]
		if l == nil {
			continue // a dropped database's history
		}
		b.DatabaseName = l.DatabaseName
		switch b.SetType {
		case BackupSetDatabase:
			l.Full = b
		case BackupSetDifferential:
			l.Differential = b
		case BackupSetLog:
			l.Log = b
		}
	}
	return out, nil
}

// groupBackupFamilies folds BackupHistory's one-row-per-media-family read into
// one BackupInfo per backup set, keeping the sets' order and each set's
// families in the order read. Rows of one set arrive together (the query
// orders by set id before family), but the fold keys on the id rather than on
// adjacency, so an ordering change cannot split a set in two. A row with no
// set id — only a fake or a damaged msdb produces one — stays its own entry.
func groupBackupFamilies(rows []*BackupInfo) []*BackupInfo {
	out := make([]*BackupInfo, 0, len(rows))
	byID := make(map[int64]*BackupInfo, len(rows))
	for _, b := range rows {
		if b.BackupSetID != 0 {
			if first, ok := byID[b.BackupSetID]; ok {
				first.Devices = append(first.Devices, b.Devices...)
				continue
			}
			byID[b.BackupSetID] = b
		}
		out = append(out, b)
	}
	return out
}
