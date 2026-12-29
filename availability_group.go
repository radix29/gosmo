package gosmo

// availability_group.go models Always On availability groups: the group
// itself, how it is read, the settings that change it, and the drop and
// failover that act on the whole group. Its replicas are in
// availability_replica.go, the per-database synchronization state in
// availability_database.go, the listeners clients connect through in
// availability_listener.go, and CREATE AVAILABILITY GROUP in
// availability_group_create.go.
//
// Everything here is readable from any replica, but not everything means the
// same thing on every replica. sys.availability_groups and
// sys.availability_replicas are cluster-wide metadata and agree everywhere;
// the sys.dm_hadr_* DMVs describe what *this* instance can currently see, and
// a secondary routinely reports less than the primary does — most visibly,
// per-database queue sizes and commit times are only populated for databases
// the local instance actually hosts. Callers that need the full picture should
// read from the primary; AvailabilityGroup.PrimaryReplicaServerName and
// IsLocalPrimary exist so they can tell where they are and follow it.

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// AvailabilityGroup represents one Always On availability group, as seen from
// the instance the owning Server is connected to.
//
// The fields sourced from sys.dm_hadr_availability_group_states
// (PrimaryReplicaServerName, PrimaryRecoveryHealth, SynchronizationHealth) are
// empty when the local instance has no state row for the group — which happens
// while the group is resolving, or on an instance that has joined but not yet
// connected. An empty PrimaryReplicaServerName means "unknown from here", not
// "no primary exists".
type AvailabilityGroup struct {
	server *Server

	ID              string
	Name            string
	ResourceID      string
	ResourceGroupID string

	// ClusterType is WSFC, EXTERNAL or NONE. It is empty before SQL Server
	// 2017, which had no cluster_type column and only ever meant WSFC.
	// Upper-cased by agColumns, which is what makes those spellings true —
	// SQL Server reports this one in lower case.
	//
	// This is the field that decides whether a failover can be performed
	// through T-SQL at all: under EXTERNAL the cluster manager owns failover
	// and SQL Server rejects both ALTER AVAILABILITY GROUP ... FAILOVER and
	// ... FORCE_FAILOVER_ALLOW_DATA_LOSS with error 47104.
	ClusterType ClusterType

	AutomatedBackupPreference BackupPreference
	FailureConditionLevel     int
	HealthCheckTimeout        int
	Version                   int

	// BasicFeatures reports a Basic availability group (Standard edition):
	// one database, two replicas, no readable secondary. SQL Server 2016+.
	BasicFeatures bool
	DTCSupport    bool
	DBFailover    bool

	// IsDistributed reports a distributed availability group, which joins two
	// availability groups rather than instances: its replicas' names and
	// PrimaryReplicaServerName are *group* names, not servers to connect to. The
	// settings it has none of (FailureConditionLevel, HealthCheckTimeout,
	// Version, AutomatedBackupPreference and the flags here) are zero.
	IsDistributed bool

	// RequiredSynchronizedSecondariesToCommit is SQL Server 2017+; it is 0 on
	// older versions, which is also a legitimate value, so it cannot be used
	// to detect support.
	RequiredSynchronizedSecondariesToCommit int

	// IsContained reports a contained availability group, which carries its
	// own master and msdb. SQL Server 2022+.
	IsContained bool

	PrimaryReplicaServerName string
	PrimaryRecoveryHealth    RecoveryHealth
	SynchronizationHealth    SynchronizationHealth

	// LocalServerName is the instance that answered the read. Server.Name is
	// read at connect instead, and through a listener still names the old
	// primary after a failover. Empty on an AvailabilityGroupRef handle.
	LocalServerName string
}

// IsLocalPrimary reports whether the instance this group was read from is
// currently the group's primary replica. False when the primary is elsewhere
// *or* unknown from here, so it is safe to branch on but not to invert:
// !IsLocalPrimary() does not prove a remote primary exists.
//
// Always false on a distributed group, whose primary is a group and not an
// instance, even if that group is named like this server.
func (ag *AvailabilityGroup) IsLocalPrimary() bool {
	if ag.IsDistributed || ag.PrimaryReplicaServerName == "" || ag.server == nil {
		return false
	}
	return strings.EqualFold(ag.PrimaryReplicaServerName, cmp.Or(ag.LocalServerName, ag.server.Name()))
}

// Server returns the connection this availability group was read from.
func (ag *AvailabilityGroup) Server() *Server { return ag.server }

// agColumns builds the sys.availability_groups select list for the connected
// server's version. Columns added after 2016, gosmo's floor, are substituted
// with typed literals rather than omitted, so the scan destination list stays
// fixed and callers get a zero value instead of a "column not found" error on
// an older instance. The 2016 flags (basic_features, dtc_support, db_failover,
// is_distributed) are named unconditionally: every supported instance has them.
func (s *Server) agColumns() string {
	major := s.serverMajorVersion()

	// 2017 added the external-cluster support this whole type keys off.
	//
	// UPPER is not cosmetic: sys.availability_groups reports cluster_type_desc
	// and automated_backup_preference_desc in *lower* case ("external",
	// "secondary") while every sys.availability_replicas *_desc column is upper
	// case. Without it the values documented on these fields are not the values
	// they hold, and the obvious ClusterType == "EXTERNAL" test silently never
	// fires. Verified against SQL Server 2025.
	clusterType := colSince(major, SQLServer2017, "UPPER(ISNULL(ag.cluster_type_desc,''))", "CAST('' AS nvarchar(60))")
	requiredSync := colSince(major, SQLServer2017, "ag.required_synchronized_secondaries_to_commit", "CAST(0 AS int)")

	// 2022 added contained availability groups.
	isContained := bitSince(major, SQLServer2022, "ISNULL(ag.is_contained, 0)")

	return strings.Join([]string{
		"CONVERT(varchar(36), ag.group_id)",
		"ag.name",
		"ISNULL(CONVERT(varchar(36), ag.resource_id),'')",
		"ISNULL(CONVERT(varchar(36), ag.resource_group_id),'')",
		clusterType,
		"UPPER(ISNULL(ag.automated_backup_preference_desc,''))", // lower case as reported — see clusterType above
		// NULL on a distributed group, which has none of these settings of its own;
		// unwrapped, one such group failed the read of every group.
		"ISNULL(ag.failure_condition_level, 0)",
		"ISNULL(ag.health_check_timeout, 0)",
		"ISNULL(ag.version, 0)",
		"ISNULL(ag.basic_features, 0)", "ISNULL(ag.dtc_support, 0)", "ISNULL(ag.db_failover, 0)",
		"ag.is_distributed",
		requiredSync, isContained,
		"ISNULL(gs.primary_replica,'')",
		"ISNULL(gs.primary_recovery_health_desc,'')",
		"ISNULL(gs.synchronization_health_desc,'')",
		// In the same statement as primary_replica, so the two agree on which
		// instance answered; see LocalServerName.
		"ISNULL(CONVERT(nvarchar(256), SERVERPROPERTY('ServerName')),'')",
	}, ", ")
}

// scanAvailabilityGroup reads one row of agColumns' select list.
func (s *Server) scanAvailabilityGroup(scan func(...any) error) (*AvailabilityGroup, error) {
	ag := &AvailabilityGroup{server: s}
	if err := scan(
		&ag.ID, &ag.Name, &ag.ResourceID, &ag.ResourceGroupID,
		&ag.ClusterType, &ag.AutomatedBackupPreference,
		&ag.FailureConditionLevel, &ag.HealthCheckTimeout, &ag.Version,
		&ag.BasicFeatures, &ag.DTCSupport, &ag.DBFailover, &ag.IsDistributed,
		&ag.RequiredSynchronizedSecondariesToCommit, &ag.IsContained,
		&ag.PrimaryReplicaServerName, &ag.PrimaryRecoveryHealth, &ag.SynchronizationHealth,
		&ag.LocalServerName,
	); err != nil {
		return nil, err
	}
	return ag, nil
}

// AvailabilityGroups returns every availability group this instance
// participates in. Returns an empty slice — not an error — on an instance
// where Always On is disabled or no group has been created.
func (s *Server) AvailabilityGroups(ctx context.Context) ([]*AvailabilityGroup, error) {
	q := `
	SELECT ` + s.agColumns() + `
	FROM sys.availability_groups ag
	LEFT JOIN sys.dm_hadr_availability_group_states gs ON gs.group_id = ag.group_id
	ORDER BY ag.name`

	rows, err := s.query(ctx, q)
	return scanRows(rows, err, "list availability groups", func(scan func(...any) error) (*AvailabilityGroup, error) {
		return s.scanAvailabilityGroup(scan)
	})
}

// AvailabilityGroupRef returns a lightweight handle to an availability group by
// name, with no query and no metadata: every field but Name is zero, so
// ClusterType, PrimaryReplicaServerName and IsLocalPrimary all read as
// "unknown" rather than as fact. Use AvailabilityGroupByName to get a group
// whose fields mean something.
//
// This exists for the one case where the group cannot be read: a secondary of
// an EXTERNAL- or NONE-cluster group has no row for it until Join succeeds, so
// the join has to be issued against a handle built from the name alone. It is
// also what a WithScript-derived context needs when the group has only been
// scripted, not created — there is then no row to read back. The same split as
// Server.DatabaseRef vs Server.DatabaseByName.
func (s *Server) AvailabilityGroupRef(name string) *AvailabilityGroup {
	return &AvailabilityGroup{server: s, Name: name}
}

// AvailabilityGroupByName returns one availability group by name, or an error
// wrapping ErrNotFound if this instance knows no group by that name. That
// error also satisfies errors.Is(err, sql.ErrNoRows), which this method
// promised before ErrNotFound existed. Note that neither sentinel was ever
// returned bare — both have always needed errors.Is rather than ==.
func (s *Server) AvailabilityGroupByName(ctx context.Context, name string) (*AvailabilityGroup, error) {
	q := `
	SELECT ` + s.agColumns() + `
	FROM sys.availability_groups ag
	LEFT JOIN sys.dm_hadr_availability_group_states gs ON gs.group_id = ag.group_id
	WHERE ag.name = @p1`

	return readByName(ctx, s, (*Server).scanAvailabilityGroup, q, []any{name},
		notFoundfAlso(sql.ErrNoRows, "gosmo: availability group %q not found", name),
		fmt.Sprintf("availability group %q", name))
}

// -- Group settings --------------------------------------------------------
//
// Every setter below issues one ALTER AVAILABILITY GROUP statement and must be
// run against the primary replica: SQL Server rejects these on a secondary.
// AvailabilityGroup.IsLocalPrimary reports whether the connection this group
// was read from qualifies.
//
// Changing settings is *not* the same as failing over, which is the one
// operation an EXTERNAL (Pacemaker/Corosync-managed) cluster refuses through
// T-SQL — see AvailabilityGroup.ClusterType. Note though that a cluster
// manager may own some of these values and reassert its own: on Linux the
// ocf:mssql:ag resource agent maintains
// REQUIRED_SYNCHRONIZED_SECONDARIES_TO_COMMIT itself.

// alterSet runs one ALTER AVAILABILITY GROUP ... SET (<option>) statement.
func (ag *AvailabilityGroup) alterSet(ctx context.Context, option string) error {
	_, err := ag.server.exec(ctx,
		fmt.Sprintf("ALTER AVAILABILITY GROUP %s SET (%s)", QuoteName(ag.Name), option))
	return err
}

// BackupPreference is a group's AUTOMATED_BACKUP_PREFERENCE, spelled as both
// ALTER accepts it and automated_backup_preference_desc reports it, so a value
// read off a group round-trips back through the setter unchanged.
type BackupPreference string

const (
	BackupPreferPrimary   BackupPreference = "PRIMARY"
	BackupSecondaryOnly   BackupPreference = "SECONDARY_ONLY"
	BackupPreferSecondary BackupPreference = "SECONDARY" // falls back to the primary
	BackupAnyReplica      BackupPreference = "NONE"
)

// backupPreferences is BackupPreference's validity check.
var backupPreferences = map[BackupPreference]bool{
	BackupPreferPrimary: true, BackupSecondaryOnly: true, BackupPreferSecondary: true, BackupAnyReplica: true,
}

// SetAutomatedBackupPreference chooses where automated backups of this group's
// databases should run: PRIMARY, SECONDARY_ONLY, SECONDARY (prefer a secondary
// but fall back to the primary) or NONE (any replica).
//
// The preference is advisory. SQL Server does not enforce it — it is exposed to
// backup jobs through sys.fn_hadr_backup_is_preferred_replica, which the job
// has to consult.
func (ag *AvailabilityGroup) SetAutomatedBackupPreference(ctx context.Context, pref BackupPreference) error {
	pref = upperKeyword(pref)
	if !backupPreferences[pref] {
		return invalidf("gosmo: set automated backup preference: unrecognized preference %q", pref)
	}
	if err := ag.alterSet(ctx, "AUTOMATED_BACKUP_PREFERENCE = "+string(pref)); err != nil {
		return fmt.Errorf("gosmo: set automated backup preference of availability group %q: %w", ag.Name, err)
	}
	setIfApplied(ctx, &ag.AutomatedBackupPreference, pref)
	return nil
}

// SetFailureConditionLevel sets how severe a condition must be before an
// automatic failover is triggered, 1 (server down only) to 5 (any qualifying
// internal error).
func (ag *AvailabilityGroup) SetFailureConditionLevel(ctx context.Context, level int) error {
	if level < 1 || level > 5 {
		return invalidf("gosmo: set failure condition level: level %d out of range 1-5", level)
	}
	if err := ag.alterSet(ctx, fmt.Sprintf("FAILURE_CONDITION_LEVEL = %d", level)); err != nil {
		return fmt.Errorf("gosmo: set failure condition level of availability group %q: %w", ag.Name, err)
	}
	setIfApplied(ctx, &ag.FailureConditionLevel, level)
	return nil
}

// SetHealthCheckTimeout sets how long, in milliseconds, the cluster waits for
// sp_server_diagnostics before declaring the instance unresponsive. SQL Server
// enforces a 15000 ms floor.
func (ag *AvailabilityGroup) SetHealthCheckTimeout(ctx context.Context, ms int) error {
	if ms < 15000 {
		return invalidf("gosmo: set health check timeout: %d ms is below the 15000 ms minimum", ms)
	}
	if err := ag.alterSet(ctx, fmt.Sprintf("HEALTH_CHECK_TIMEOUT = %d", ms)); err != nil {
		return fmt.Errorf("gosmo: set health check timeout of availability group %q: %w", ag.Name, err)
	}
	setIfApplied(ctx, &ag.HealthCheckTimeout, ms)
	return nil
}

// SetDBFailover turns database-level health detection on or off: with it on, a
// single database going offline triggers failover of the whole group.
func (ag *AvailabilityGroup) SetDBFailover(ctx context.Context, on bool) error {
	if err := ag.alterSet(ctx, "DB_FAILOVER = "+onOff(on)); err != nil {
		return fmt.Errorf("gosmo: set database level health detection of availability group %q: %w", ag.Name, err)
	}
	setIfApplied(ctx, &ag.DBFailover, on)
	return nil
}

// SetDTCSupport turns per-database DTC support on (PER_DB) or off (NONE).
// SQL Server 2016+.
func (ag *AvailabilityGroup) SetDTCSupport(ctx context.Context, perDB bool) error {
	value := "NONE"
	if perDB {
		value = "PER_DB"
	}
	if err := ag.alterSet(ctx, "DTC_SUPPORT = "+value); err != nil {
		return fmt.Errorf("gosmo: set DTC support of availability group %q: %w", ag.Name, err)
	}
	setIfApplied(ctx, &ag.DTCSupport, perDB)
	return nil
}

// SetRequiredSynchronizedSecondariesToCommit sets how many synchronous
// secondaries must acknowledge a transaction before it commits on the primary.
// SQL Server 2017+; refused with ErrUnsupportedVersion below that.
//
// Raising it above the number of healthy synchronous secondaries stops the
// primary accepting writes, which is the intended trade for guaranteed
// zero-data-loss failover — it is not a setting to nudge experimentally on a
// live group.
func (ag *AvailabilityGroup) SetRequiredSynchronizedSecondariesToCommit(ctx context.Context, n int) error {
	if n < 0 {
		return invalidf("gosmo: set required synchronized secondaries to commit: %d is negative", n)
	}
	if ag.server.before(SQLServer2017) {
		return unsupportedVersionf("gosmo: set required synchronized secondaries to commit: requires SQL Server 2017 or later")
	}
	if err := ag.alterSet(ctx, fmt.Sprintf("REQUIRED_SYNCHRONIZED_SECONDARIES_TO_COMMIT = %d", n)); err != nil {
		return fmt.Errorf("gosmo: set required synchronized secondaries to commit of availability group %q: %w", ag.Name, err)
	}
	setIfApplied(ctx, &ag.RequiredSynchronizedSecondariesToCommit, n)
	return nil
}

// -- Operations ------------------------------------------------------------
//
// The statements below change the *shape* of a group rather than its settings:
// which databases and replicas belong to it, which listener clients reach it
// through, whether it exists at all, and which replica is primary.
//
// Each one has a role it must be run from, and running it from the wrong one
// fails rather than doing something surprising — the doc comment on each says
// which. Two rules cover most of them: membership changes (ADD/REMOVE DATABASE,
// REMOVE REPLICA, ADD/REMOVE LISTENER, DROP) go to the primary, and the
// secondary-side database statements (JoinDatabase, UnjoinDatabase, Suspend,
// Resume) act on the copy held by the instance they are run against.

// alter runs one ALTER AVAILABILITY GROUP <name> <clause> statement.
func (ag *AvailabilityGroup) alter(ctx context.Context, clause string) error {
	_, err := ag.server.exec(ctx,
		fmt.Sprintf("ALTER AVAILABILITY GROUP %s %s", QuoteName(ag.Name), clause))
	return err
}

// -- The group itself ------------------------------------------------------

// Drop deletes the availability group.
//
// Run against the primary, which drops the group cluster-wide. Running it on a
// secondary instead removes only that replica's participation and leaves the
// group running elsewhere — SQL Server does not warn about the difference, so
// check IsLocalPrimary first if the intent is to delete the group.
//
// The databases survive: the primary's copies stay online and read-write, and
// each secondary is left with the same unusable copies RemoveDatabase leaves
// behind.
func (ag *AvailabilityGroup) Drop(ctx context.Context) error {
	if _, err := ag.server.exec(ctx, "DROP AVAILABILITY GROUP "+QuoteName(ag.Name)); err != nil {
		return fmt.Errorf("gosmo: drop availability group %q: %w", ag.Name, err)
	}
	return nil
}

// Failover makes this replica the primary, without data loss.
//
// Run against the secondary that should become primary — not against the
// current primary. The target must be a synchronous-commit replica in the
// SYNCHRONIZED state; SQL Server refuses otherwise rather than failing over with
// loss.
//
// Whether this works at all is decided by ClusterType, and only WSFC allows it.
// Under EXTERNAL it is rejected with error 47104 ("Use the cluster management
// tools to perform the operation"), because the external cluster manager owns
// failover — Pacemaker's `crm resource move`, not SQL Server. Under NONE it is
// rejected with error 47122, which says only forced failover is supported. Both
// verified against SQL Server 2025. Check ClusterType before offering this; the
// statement is sent and refused, not silently ignored.
func (ag *AvailabilityGroup) Failover(ctx context.Context) error {
	if err := ag.alter(ctx, "FAILOVER"); err != nil {
		return fmt.Errorf("gosmo: fail over availability group %q: %w", ag.Name, err)
	}
	return nil
}

// ForceFailoverAllowDataLoss makes this replica the primary even though it may
// not hold every committed transaction.
//
// Run against the secondary that should become primary. This is the disaster
// path: any transaction the target had not hardened is lost, and every other
// secondary has to be resumed (and may need reseeding) afterwards. Prefer
// Failover wherever the target is SYNCHRONIZED.
//
// Rejected with error 47104 under an EXTERNAL cluster type, exactly as Failover
// is. Under NONE it is the *only* failover there is, which is why a read-scale
// group has no lossless one.
func (ag *AvailabilityGroup) ForceFailoverAllowDataLoss(ctx context.Context) error {
	if err := ag.alter(ctx, "FORCE_FAILOVER_ALLOW_DATA_LOSS"); err != nil {
		return fmt.Errorf("gosmo: force fail over availability group %q with data loss: %w", ag.Name, err)
	}
	return nil
}
