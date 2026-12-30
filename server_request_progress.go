package gosmo

import (
	"context"
	"time"
)

// RequestProgress is one running request the server estimates the completion
// of, from sys.dm_exec_requests: a backup or restore, DBCC (CHECKDB, a shrink,
// ALTER INDEX REORGANIZE, which runs as DBCC), a rollback, a recovery.
type RequestProgress struct {
	SessionID int
	RequestID int
	// Command is what the server calls it, which is not always the statement's
	// own name: "DbccFilesCompact" for a shrink, "KILLED/ROLLBACK" for a killed
	// session.
	Command string
	// PercentComplete is 0 to 100, of the current phase: DBCC CHECKDB and a
	// shrink go through several and start over in each. 0 is also a request that
	// has reported nothing yet.
	PercentComplete float64
	// Remaining is the server's estimate, 0 while it has none.
	Remaining time.Duration
	// StartTime is when the request arrived, on the server's clock (UTC carries
	// it, as for every zoneless value), and Elapsed the time since.
	StartTime time.Time
	Elapsed   time.Duration
	// Status is the request's (running, suspended, ...) and WaitType what it
	// waits on now, empty while it does not.
	Status   string
	WaitType string
	// BlockingSessionID is the session it waits for, 0 for none.
	BlockingSessionID int
	DatabaseName      string
	LoginName         string
	HostName          string
	ProgramName       string
	// Statement is the statement the request is running, in full; empty when
	// the server no longer has its text.
	Statement string
}

// EstimatedEnd is when the server expects the request to end, on its own clock,
// or the zero time while it has no estimate.
func (p RequestProgress) EstimatedEnd() time.Time {
	if p.Remaining <= 0 {
		return time.Time{}
	}
	return p.StartTime.Add(p.Elapsed + p.Remaining)
}

// RequestProgress returns the running requests that report their progress,
// longest running first; the reading connection is left out. A backup, a
// restore, DBCC and a rollback are included from the start, before they report
// any. Most statements never report it, ALTER INDEX REBUILD among them.
//
// Rights are CanReadServerActivity's, which a caller asks first: without them
// the server shows a login only its own session, and no error.
func (s *Server) RequestProgress(ctx context.Context) ([]RequestProgress, error) {
	const q = `
SELECT r.session_id, r.request_id, r.command, CAST(r.percent_complete AS float),
       r.estimated_completion_time, r.start_time, CAST(r.total_elapsed_time AS bigint),
       r.status, ISNULL(r.wait_type, N''), CAST(ISNULL(r.blocking_session_id, 0) AS int),
       ISNULL(DB_NAME(r.database_id), N''),
       ISNULL(s.login_name, N''), ISNULL(s.host_name, N''), ISNULL(s.program_name, N''),
       ISNULL(CAST(SUBSTRING(CAST(st.text AS varbinary(max)), r.statement_start_offset + 1,
              CASE WHEN r.statement_end_offset = -1 THEN DATALENGTH(st.text)
                   ELSE r.statement_end_offset - r.statement_start_offset + 2 END) AS nvarchar(max)), N'')
FROM   sys.dm_exec_requests AS r
LEFT   JOIN sys.dm_exec_sessions AS s ON s.session_id = r.session_id
OUTER  APPLY sys.dm_exec_sql_text(r.sql_handle) AS st
CROSS  APPLY (SELECT r.command COLLATE Latin1_General_CI_AS AS name) AS c
WHERE  r.session_id <> @@SPID
  AND  (r.percent_complete > 0
        OR c.name LIKE N'BACKUP%' OR c.name LIKE N'RESTORE%' OR c.name LIKE N'DBCC%'
        OR c.name LIKE N'ROLLBACK%' OR c.name = N'KILLED/ROLLBACK')
ORDER  BY r.start_time, r.session_id, r.request_id`

	rows, err := s.query(ctx, q)
	return scanRows(rows, err, "read request progress", func(scan func(...any) error) (RequestProgress, error) {
		var p RequestProgress
		var remaining, elapsed int64
		err := scan(&p.SessionID, &p.RequestID, &p.Command, &p.PercentComplete, &remaining, &p.StartTime, &elapsed,
			&p.Status, &p.WaitType, &p.BlockingSessionID, &p.DatabaseName,
			&p.LoginName, &p.HostName, &p.ProgramName, &p.Statement)
		p.Remaining = time.Duration(max(remaining, 0)) * time.Millisecond
		p.Elapsed = time.Duration(elapsed) * time.Millisecond
		return p, err
	})
}
