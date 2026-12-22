package gosmo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ============================================================
// Server activity
// ============================================================
//
// The instance-wide DMV readings an activity monitor samples: performance
// counters, waits, file I/O, memory clerks, request counts and host CPU
// (scheduler load is on Schedulers, server_config.go; tempdb usage is in
// tempdb_usage.go). Each is one round trip returning the server's own
// cumulative or current figures. None derives a rate: a per-second figure
// needs two readings and the time between them, which is the caller's to keep.
//
// Every read here needs VIEW SERVER STATE (VIEW SERVER PERFORMANCE STATE is
// enough from SQL Server 2022). Without it a read is either refused or
// narrowed to the caller's own session, and a narrowed one looks like an idle
// server — ask CanReadServerActivity first.

// HasViewServerState reports whether the connected login holds VIEW SERVER
// STATE, the wide right that covers every read in this file and
// tempdb_usage.go. It answers only that literal question: from SQL Server 2022
// a login without it may still hold VIEW SERVER PERFORMANCE STATE, which is
// enough for these reads — CanReadServerActivity is their preflight. It is
// asked rather than inferred from a read, because some reads without it come
// back narrowed rather than refused.
func (s *Server) HasViewServerState(ctx context.Context) (bool, error) {
	var ok int
	err := s.queryRowScan(ctx,
		`SELECT CASE WHEN HAS_PERMS_BY_NAME(NULL, NULL, 'VIEW SERVER STATE') = 1 THEN 1 ELSE 0 END`,
		nil, &ok)
	if err != nil {
		return false, fmt.Errorf("gosmo: check VIEW SERVER STATE: %w", err)
	}
	return ok == 1, nil
}

// CanReadServerActivity reports whether the connected login may read the
// performance DMVs every read in this file samples (wait statistics,
// performance counters, file I/O, memory clerks, requests and host CPU). It is
// the preflight for those reads, where HasViewServerState answers only the
// literal question about the wide right.
//
// The right those DMVs need depends on the version: VIEW SERVER STATE before
// SQL Server 2022, and from 2022 VIEW SERVER PERFORMANCE STATE, which VIEW
// SERVER STATE implies but which can also be granted on its own. A login with
// only VIEW SERVER SECURITY STATE gets false: it does not cover this group.
func (s *Server) CanReadServerActivity(ctx context.Context) (bool, error) {
	q := `SELECT CASE WHEN HAS_PERMS_BY_NAME(NULL, NULL, 'VIEW SERVER STATE') = 1 THEN 1 ELSE 0 END`
	if majorAtLeast(s.serverMajorVersion(), SQLServer2022) {
		q = `SELECT CASE WHEN HAS_PERMS_BY_NAME(NULL, NULL, 'VIEW SERVER STATE') = 1
              OR HAS_PERMS_BY_NAME(NULL, NULL, 'VIEW SERVER PERFORMANCE STATE') = 1 THEN 1 ELSE 0 END`
	}
	var ok int
	if err := s.queryRowScan(ctx, q, nil, &ok); err != nil {
		return false, fmt.Errorf("gosmo: check server activity permissions: %w", err)
	}
	return ok == 1, nil
}

// CanReadWaitStats reports whether the connected login may read WaitStats:
// sys.dm_os_wait_stats belongs to the group CanReadServerActivity checks.
func (s *Server) CanReadWaitStats(ctx context.Context) (bool, error) {
	return s.CanReadServerActivity(ctx)
}

// CounterType is a performance counter's cntr_type: the Windows PERF_* type
// that says how its cntr_value is read. Most values are wrong taken raw — a
// cumulative counter only grows, and a fraction needs its base row.
type CounterType int

const (
	// CounterRawCount (PERF_COUNTER_LARGE_RAWCOUNT) is a gauge: the value is
	// the reading.
	CounterRawCount CounterType = 65792
	// CounterBulkCount (PERF_COUNTER_BULK_COUNT) is cumulative: a per-second
	// rate is the change between two readings over the seconds between them.
	CounterBulkCount CounterType = 272696576
	// CounterCounter (PERF_COUNTER_COUNTER) is read as CounterBulkCount.
	CounterCounter CounterType = 272696320
	// CounterRawFraction (PERF_LARGE_RAW_FRACTION) is a ratio: the value over
	// its CounterRawBase row.
	CounterRawFraction CounterType = 537003264
	// CounterAverageBulk (PERF_AVERAGE_BULK) is an average: the change in the
	// value over the change in its CounterRawBase row.
	CounterAverageBulk CounterType = 1073874176
	// CounterRawBase (PERF_LARGE_RAW_BASE) is the divisor of a
	// CounterRawFraction or CounterAverageBulk, published as a row of its own
	// named after it plus " base" (spelling and case vary).
	CounterRawBase CounterType = 1073939712
)

// PerformanceCounter is one row of sys.dm_os_performance_counters.
type PerformanceCounter struct {
	// Object is object_name without its instance prefix: a default instance
	// publishes "SQLServer:Buffer Manager" and a named one
	// "MSSQL$INST:Buffer Manager", and both are "Buffer Manager" here, so a
	// caller matching on it works on either.
	Object string
	// Counter is counter_name and Instance instance_name (a database name,
	// "_Total", or empty), both with SQL Server's blank padding trimmed.
	Counter  string
	Instance string
	Value    int64
	Type     CounterType
}

// PerformanceCounters reads the performance counters named in counters,
// limited to the instance names in instances. Either list empty means no
// limit on that column.
//
// The instance limit is worth giving: the Databases object publishes a row
// per database and Plan Cache one per cache type, so an unlimited read on a
// 200-database server returns about a thousand rows where a caller reading
// only "" and "_Total" uses forty.
func (s *Server) PerformanceCounters(ctx context.Context, counters, instances []string) ([]PerformanceCounter, error) {
	var b strings.Builder
	b.WriteString(`
SELECT RTRIM(object_name), RTRIM(counter_name), RTRIM(instance_name), cntr_value, cntr_type
FROM   sys.dm_os_performance_counters
WHERE  1 = 1`)
	var args []any
	in := func(column string, values []string) {
		if len(values) == 0 {
			return
		}
		b.WriteString("\n  AND  RTRIM(")
		b.WriteString(column)
		b.WriteString(") IN (")
		for i, v := range values {
			if i > 0 {
				b.WriteString(", ")
			}
			args = append(args, v)
			fmt.Fprintf(&b, "@p%d", len(args))
		}
		b.WriteString(")")
	}
	in("counter_name", counters)
	in("instance_name", instances)

	rows, err := s.query(ctx, b.String(), args...)
	return scanRows(rows, err, "read performance counters", func(scan func(...any) error) (PerformanceCounter, error) {
		var c PerformanceCounter
		err := scan(&c.Object, &c.Counter, &c.Instance, &c.Value, &c.Type)
		c.Object = counterObject(c.Object)
		return c, err
	})
}

// counterObject strips object_name's instance prefix, up to the first colon.
func counterObject(object string) string {
	if _, rest, ok := strings.Cut(object, ":"); ok {
		object = rest
	}
	return strings.TrimSpace(object)
}

// WaitStat is one row of sys.dm_os_wait_stats: a wait type's totals since the
// instance started or the statistics were last cleared.
type WaitStat struct {
	WaitType     string
	WaitingTasks int64
	WaitTimeMs   int64
	// SignalWaitTimeMs is the part of WaitTimeMs spent runnable, after the
	// resource was signalled and before a scheduler picked the task up — CPU
	// pressure, whatever the wait type.
	SignalWaitTimeMs int64
	MaxWaitTimeMs    int64
}

// WaitStats returns every wait type's cumulative totals, background and idle
// waits included: which of them to leave out of a picture is the caller's
// judgement, and the list differs between versions.
func (s *Server) WaitStats(ctx context.Context) ([]WaitStat, error) {
	rows, err := s.query(ctx, `
SELECT wait_type, waiting_tasks_count, wait_time_ms, signal_wait_time_ms, max_wait_time_ms
FROM   sys.dm_os_wait_stats`)
	return scanRows(rows, err, "read wait statistics", func(scan func(...any) error) (WaitStat, error) {
		var w WaitStat
		err := scan(&w.WaitType, &w.WaitingTasks, &w.WaitTimeMs, &w.SignalWaitTimeMs, &w.MaxWaitTimeMs)
		return w, err
	})
}

// FileIOStat is one database file's cumulative I/O since the database came
// online, from sys.dm_io_virtual_file_stats.
type FileIOStat struct {
	DatabaseID int
	FileID     int
	// Database is empty for a database the login cannot see; its I/O is still
	// reported.
	Database string
	IsLog    bool

	Reads          int64
	BytesRead      int64
	IOStallReadMs  int64
	Writes         int64
	BytesWritten   int64
	IOStallWriteMs int64
}

// FileIOStats returns every database file's cumulative I/O. A file's counters
// restart when its database is detached and reattached, or the instance
// restarts, so a caller differencing two readings must expect them to go
// backwards.
func (s *Server) FileIOStats(ctx context.Context) ([]FileIOStat, error) {
	rows, err := s.query(ctx, `
SELECT vfs.database_id, vfs.file_id, ISNULL(DB_NAME(vfs.database_id), N''),
       CASE WHEN mf.type = 1 THEN 1 ELSE 0 END,
       vfs.num_of_reads, vfs.num_of_bytes_read, vfs.io_stall_read_ms,
       vfs.num_of_writes, vfs.num_of_bytes_written, vfs.io_stall_write_ms
FROM   sys.dm_io_virtual_file_stats(NULL, NULL) AS vfs
LEFT   JOIN sys.master_files AS mf
         ON mf.database_id = vfs.database_id AND mf.file_id = vfs.file_id`)
	return scanRows(rows, err, "read file I/O statistics", func(scan func(...any) error) (FileIOStat, error) {
		var f FileIOStat
		err := scan(&f.DatabaseID, &f.FileID, &f.Database, &f.IsLog,
			&f.Reads, &f.BytesRead, &f.IOStallReadMs,
			&f.Writes, &f.BytesWritten, &f.IOStallWriteMs)
		return f, err
	})
}

// MemoryClerk is one memory clerk type's total, summed over the NUMA nodes
// sys.dm_os_memory_clerks lists it under.
type MemoryClerk struct {
	// Type is the clerk type, e.g. "MEMORYCLERK_SQLBUFFERPOOL" or
	// "CACHESTORE_SQLCP". New releases add types.
	Type string
	MB   float64
}

// MemoryClerks returns the memory each clerk type holds, in no particular
// order.
func (s *Server) MemoryClerks(ctx context.Context) ([]MemoryClerk, error) {
	rows, err := s.query(ctx, `
SELECT type, SUM(pages_kb) / 1024.0
FROM   sys.dm_os_memory_clerks
GROUP  BY type`)
	return scanRows(rows, err, "read memory clerks", func(scan func(...any) error) (MemoryClerk, error) {
		var c MemoryClerk
		err := scan(&c.Type, &c.MB)
		return c, err
	})
}

// RequestActivity is the instance's current user sessions and requests.
// "User" is is_user_process = 1 throughout; a session_id > 50 cut-off
// disagrees at the edges and would make the request counts inconsistent with
// the session count.
type RequestActivity struct {
	UserSessions int
	// The request counts leave out the connection that read them, which would
	// otherwise always look busy.
	ActiveRequests    int
	RunnableRequests  int
	SuspendedRequests int
	// BlockedRequests are requests waiting on another session, by the
	// sessionBlockerJoin rule — a parallel request counts too.
	BlockedRequests int
}

// sessionBlockerJoin derives the session a request is blocked by, for every
// read that reports one (RequestActivity, BlockedRequests, ActiveSessions) so
// they cannot drift. It needs sys.dm_exec_requests in scope as r.
//
// dm_exec_requests.blocking_session_id names the blocker of the request's own
// task only. A request running a parallel plan waits on its workers
// (CXCONSUMER/CXPACKET, blocking_session_id 0) while the lock wait sits on a
// worker task — and sysprocesses puts that on an ecid > 0 row with a zero
// sql_handle. sys.dm_os_waiting_tasks is the one view that names the blocker
// for every task, so the blocker is the longest-waiting task's whose blocker
// is another session, falling back to the request's own column: that keeps
// the negative ids (-2 orphaned DTC, -3 deferred recovery, -4 latch owner) a
// worker never reports. The column's own session id — an exchange wait on
// some builds — is not a blocker and reads 0. The wait reported with it is that task's, not the
// coordinator's exchange wait.
//
// A waiting task is attributed to its request, not its session: the task's
// address (waiting_task_address) names it in sys.dm_os_tasks, which carries
// the request_id. A MARS session runs several requests at once, and a wait
// keyed by session alone would mark every one of them blocked.
//
// The waiting tasks are ranked once in a derived table, not per request in
// an APPLY: an activity monitor reads this every few seconds, and each APPLY
// would scan the DMV again. The join to sys.dm_os_tasks is an equality join
// on the task address, so it stays one pass over each view.
const sessionBlockerJoin = `
LEFT   JOIN (SELECT ot.session_id, ot.request_id, wt.blocking_session_id, wt.wait_type, wt.wait_duration_ms, wt.resource_description,
                    ROW_NUMBER() OVER (PARTITION BY ot.session_id, ot.request_id
                                       ORDER BY wt.wait_duration_ms DESC, wt.blocking_session_id) AS rn
             FROM   sys.dm_os_waiting_tasks AS wt
             JOIN   sys.dm_os_tasks         AS ot ON ot.task_address = wt.waiting_task_address
             WHERE  wt.blocking_session_id > 0
               AND  wt.blocking_session_id <> wt.session_id) AS wb
         ON wb.session_id = r.session_id AND wb.request_id = r.request_id AND wb.rn = 1`

// The columns sessionBlockerJoin derives: blocker, wait type, wait time and
// the resource waited on, zero values for a session with no request.
const (
	sessionBlockerID           = `COALESCE(wb.blocking_session_id, NULLIF(r.blocking_session_id, r.session_id), 0)`
	sessionBlockerWaitType     = `COALESCE(wb.wait_type, r.wait_type, N'')`
	sessionBlockerWaitMS       = `COALESCE(wb.wait_duration_ms, r.wait_time, 0)`
	sessionBlockerWaitResource = `COALESCE(CASE WHEN wb.session_id IS NULL OR wb.blocking_session_id = r.blocking_session_id
                                                 THEN NULLIF(r.wait_resource, N'') END,
                                            wb.resource_description, N'')`
)

// sessionBlockerWaitResource prefers the request's own wait_resource (KEY:
// 5:72057594043236352 (8194443284a0), what sp_who2 and sp_WhoIsActive show)
// whenever the request's own task is the one blocked; only a parallel
// request's blocked worker falls back to dm_os_waiting_tasks'
// resource_description, which words the same lock differently (keylock
// hobtid=… dbid=… mode=X) and is the only description of the worker's wait.

// RequestActivity counts the user sessions and the requests they are running.
func (s *Server) RequestActivity(ctx context.Context) (RequestActivity, error) {
	var a RequestActivity
	err := s.queryRowScan(ctx, `
SELECT COUNT(DISTINCT s.session_id),
       COUNT(r.session_id),
       ISNULL(SUM(CASE WHEN r.status = 'runnable' THEN 1 ELSE 0 END), 0),
       ISNULL(SUM(CASE WHEN r.status = 'suspended' THEN 1 ELSE 0 END), 0),
       ISNULL(SUM(CASE WHEN `+sessionBlockerID+` <> 0 THEN 1 ELSE 0 END), 0)
FROM   sys.dm_exec_sessions AS s
LEFT   JOIN sys.dm_exec_requests AS r
         ON r.session_id = s.session_id AND r.session_id <> @@SPID`+sessionBlockerJoin+`
WHERE  s.is_user_process = 1`, nil,
		&a.UserSessions, &a.ActiveRequests, &a.RunnableRequests, &a.SuspendedRequests, &a.BlockedRequests)
	if err != nil {
		return RequestActivity{}, fmt.Errorf("gosmo: read request activity: %w", err)
	}
	return a, nil
}

// BlockedRequest is one request waiting on another session, as
// BlockedRequests reports it.
type BlockedRequest struct {
	SessionID int
	// WaitType and WaitTimeMS are the wait on the blocker — a parallel
	// request's blocked worker's, not its own exchange wait.
	WaitType   string
	WaitTimeMS int64
	// BlockingSessionID is the session it waits on directly, which may itself
	// be waiting further down a chain.
	BlockingSessionID int
	// The blocking session's login, client host and program, as it reported
	// them at login; empty when it has none (a system session).
	BlockerLogin   string
	BlockerHost    string
	BlockerProgram string
}

// BlockedRequests returns the requests of one client process that are blocked
// by another session (sessionBlockerJoin), longest wait first. The process is the one whose
// sessions report clientPID as their host_process_id from the caller's own
// host (HOST_NAME()), so a client finds its own pooled connections waiting
// with its process id — go-mssqldb sends os.Getpid() at login. The reading
// connection is left out. The negative blocking ids (orphaned distributed
// transactions, latch owners not yet identified) are not sessions and are
// left out too.
//
// Without VIEW SERVER STATE the caller sees only its own session, so the
// result is empty rather than an error — ask HasViewServerState to tell the
// two apart.
func (s *Server) BlockedRequests(ctx context.Context, clientPID int) ([]BlockedRequest, error) {
	const q = `
SELECT r.session_id, x.wait_type, x.wait_ms, x.blocker,
       ISNULL(b.login_name, N''), ISNULL(b.host_name, N''), ISNULL(b.program_name, N'')
FROM   sys.dm_exec_requests AS r
JOIN   sys.dm_exec_sessions AS s ON s.session_id = r.session_id` + sessionBlockerJoin + `
CROSS  APPLY (SELECT ` + sessionBlockerID + ` AS blocker,
                     ` + sessionBlockerWaitType + ` AS wait_type,
                     ` + sessionBlockerWaitMS + ` AS wait_ms) AS x
LEFT   JOIN sys.dm_exec_sessions AS b ON b.session_id = x.blocker
WHERE  x.blocker > 0
  AND  r.session_id <> @@SPID
  AND  s.host_process_id = @p1
  AND  s.host_name = HOST_NAME()
ORDER  BY x.wait_ms DESC, r.session_id`

	rows, err := s.query(ctx, q, clientPID)
	return scanRows(rows, err, "blocked requests", func(scan func(...any) error) (BlockedRequest, error) {
		var b BlockedRequest
		err := scan(&b.SessionID, &b.WaitType, &b.WaitTimeMS, &b.BlockingSessionID,
			&b.BlockerLogin, &b.BlockerHost, &b.BlockerProgram)
		return b, err
	})
}

// HostCPU is the host's busy CPU at the newest scheduler-monitor record,
// split between SQL Server and every other process. It is host-wide, unlike
// a scheduler's load: a server pinned by another process shows only here.
type HostCPU struct {
	SQLServerPercent int
	OtherPercent     int
}

// HostCPU reads the newest RING_BUFFER_SCHEDULER_MONITOR record. SQL Server
// writes one a minute, so readings closer together than that repeat. A
// freshly started instance has none yet, and reads as the zero HostCPU.
func (s *Server) HostCPU(ctx context.Context) (HostCPU, error) {
	// The LIKE narrows to health records before the XML cast, which keeps
	// this cheap enough to sample every few seconds.
	var c HostCPU
	err := s.queryRowScan(ctx, `
WITH CpuUsage AS
(
    SELECT DATEADD(ms, -1 * (osi.ms_ticks - rb.[timestamp]), SYSDATETIME()) AS EventTime,
           x.value('(./Record/SchedulerMonitorEvent/SystemHealth/ProcessUtilization)[1]', 'int') AS SQLServerCPUPercent,
           x.value('(./Record/SchedulerMonitorEvent/SystemHealth/SystemIdle)[1]', 'int') AS SystemIdlePercent
    FROM   sys.dm_os_ring_buffers rb
    CROSS  JOIN sys.dm_os_sys_info osi
    CROSS  APPLY (SELECT CAST(rb.record AS xml)) AS r(x)
    WHERE  rb.ring_buffer_type = N'RING_BUFFER_SCHEDULER_MONITOR'
      AND  rb.record LIKE '%<SystemHealth>%'
)
SELECT TOP (1) SQLServerCPUPercent, 100 - SystemIdlePercent - SQLServerCPUPercent
FROM   CpuUsage
ORDER  BY EventTime DESC`, nil, &c.SQLServerPercent, &c.OtherPercent)
	if errors.Is(err, sql.ErrNoRows) {
		return HostCPU{}, nil
	}
	if err != nil {
		return HostCPU{}, fmt.Errorf("gosmo: read host CPU: %w", err)
	}
	return c, nil
}
