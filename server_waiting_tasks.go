package gosmo

import "context"

// WaitingTaskGroup is one request's tasks waiting on one wait type now, from
// sys.dm_os_waiting_tasks. A parallel request waits on several types at once
// (its coordinator on the exchange, a worker on a lock), so a session can have
// several.
type WaitingTaskGroup struct {
	// SessionID is 0 for tasks still waiting for a worker thread (THREADPOOL),
	// which belong to no session yet.
	SessionID int
	RequestID int
	WaitType  string
	// Tasks is how many of the request's tasks wait on WaitType.
	Tasks int
	// WaitDurationMs is the longest of their waits so far.
	WaitDurationMs int64
	// TotalWaitMs is the sum of their waits so far. WaitStats counts a wait only
	// once it ends, so this is the part it does not show yet.
	TotalWaitMs int64
	// BlockingSessionID is the session the longest blocked of them waits on, 0
	// for none; a wait on the request's own tasks (parallelism) is none. The
	// server's negative ids are kept: -2 an orphaned distributed transaction, -3
	// deferred recovery, -4 and -5 a latch owner it cannot name.
	BlockingSessionID int
	// Resource describes what that same task waits on, as the DMV words it.
	Resource string
	// The session's current database, login, client host and program; empty
	// with SessionID 0.
	DatabaseName string
	LoginName    string
	HostName     string
	ProgramName  string
	// Statement is the statement the request is running, in full; empty when
	// the server no longer has its text.
	Statement string
}

// WaitingTasks returns what user sessions wait on now, longest wait first, and
// at most limit rows (0 for all); the reading connection is left out. Idle
// waits a user session chooses (WAITFOR) are included: which to leave out is
// the caller's judgement, as for WaitStats.
//
// Rights are CanReadServerActivity's, which a caller asks first.
func (s *Server) WaitingTasks(ctx context.Context, limit int) ([]WaitingTaskGroup, error) {
	if limit < 0 {
		return nil, invalidf("gosmo: read waiting tasks: negative limit %d", limit)
	}
	// The view has a row per task and blocker: t ranks a task's rows, a blocker
	// in another session first, and w counts and ranks the tasks themselves.
	// TOP is applied before the statement text is looked up.
	const q = `
WITH t AS (
    SELECT ISNULL(wt.session_id, 0) AS session_id, ISNULL(ot.request_id, 0) AS request_id,
           wt.wait_type, wt.wait_duration_ms, ISNULL(wt.resource_description, N'') AS resource,
           ISNULL(NULLIF(wt.blocking_session_id, wt.session_id), 0) AS blocker,
           ROW_NUMBER() OVER (PARTITION BY wt.waiting_task_address
                              ORDER BY CASE WHEN wt.blocking_session_id <> wt.session_id THEN 0 ELSE 1 END,
                                       wt.wait_duration_ms DESC, wt.blocking_session_id) AS task_rn
    FROM   sys.dm_os_waiting_tasks AS wt
    LEFT   JOIN sys.dm_os_tasks AS ot ON ot.task_address = wt.waiting_task_address
    WHERE  wt.wait_type IS NOT NULL
      AND  ISNULL(wt.session_id, 0) <> @@SPID
), w AS (
    SELECT t.session_id, t.request_id, t.wait_type, t.resource, t.blocker,
           COUNT(*) OVER (PARTITION BY t.session_id, t.request_id, t.wait_type) AS tasks,
           MAX(t.wait_duration_ms) OVER (PARTITION BY t.session_id, t.request_id, t.wait_type) AS wait_ms,
           SUM(t.wait_duration_ms) OVER (PARTITION BY t.session_id, t.request_id, t.wait_type) AS total_ms,
           ROW_NUMBER() OVER (PARTITION BY t.session_id, t.request_id, t.wait_type
                              ORDER BY CASE WHEN t.blocker <> 0 THEN 0 ELSE 1 END, t.wait_duration_ms DESC) AS rn
    FROM   t
    WHERE  t.task_rn = 1
), g AS (
    SELECT TOP (@p1) w.session_id, w.request_id, w.wait_type, w.tasks, w.wait_ms, w.total_ms, w.blocker, w.resource,
           s.database_id, s.login_name, s.host_name, s.program_name
    FROM   w
    LEFT   JOIN sys.dm_exec_sessions AS s ON s.session_id = w.session_id
    WHERE  w.rn = 1
      AND  (s.is_user_process = 1 OR w.wait_type = N'THREADPOOL')
    ORDER  BY w.wait_ms DESC, w.session_id, w.request_id, w.wait_type
)
SELECT g.session_id, g.request_id, g.wait_type, g.tasks, g.wait_ms, g.total_ms, g.blocker, g.resource,
       ISNULL(DB_NAME(ISNULL(r.database_id, g.database_id)), N''),
       ISNULL(g.login_name, N''), ISNULL(g.host_name, N''), ISNULL(g.program_name, N''),
       ISNULL(CAST(SUBSTRING(CAST(st.text AS varbinary(max)), r.statement_start_offset + 1,
              CASE WHEN r.statement_end_offset = -1 THEN DATALENGTH(st.text)
                   ELSE r.statement_end_offset - r.statement_start_offset + 2 END) AS nvarchar(max)), N'')
FROM   g
LEFT   JOIN sys.dm_exec_requests AS r
         ON r.session_id = g.session_id AND r.request_id = g.request_id
OUTER  APPLY sys.dm_exec_sql_text(r.sql_handle) AS st
ORDER  BY g.wait_ms DESC, g.session_id, g.request_id, g.wait_type`

	top := int64(limit)
	if limit == 0 {
		top = 1<<63 - 1
	}
	rows, err := s.query(ctx, q, top)
	return scanRows(rows, err, "read waiting tasks", func(scan func(...any) error) (WaitingTaskGroup, error) {
		var w WaitingTaskGroup
		err := scan(&w.SessionID, &w.RequestID, &w.WaitType, &w.Tasks, &w.WaitDurationMs, &w.TotalWaitMs, &w.BlockingSessionID,
			&w.Resource, &w.DatabaseName, &w.LoginName, &w.HostName, &w.ProgramName, &w.Statement)
		return w, err
	})
}
