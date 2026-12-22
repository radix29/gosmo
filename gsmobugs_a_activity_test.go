//go:build livedb && (gsmobugs || gsmobugs_a)

// GSMO-03 and GSMO-04: blocker attribution and session cardinality with more
// than one request per session (MARS), SQL fixture, plus the performance
// baseline of the four monitor reads on the real DMVs. See gosmo-bugs.md.
//
// go-mssqldb has no MARS, so two requests of one session cannot be produced
// live. The public API runs over a pool that substitutes sys.dm_exec_sessions,
// sys.dm_exec_requests, sys.dm_os_waiting_tasks, sys.dm_os_tasks and
// sys.dm_exec_connections with tables of an isolated schema in HealthClinic
// (gsmoaNewFixture). sys.dm_os_tasks is unread on 16325c9b; it is
// substituted because the fix maps waiting_task_address to task_address
// through it. The oracle is the fixture: the waiting task belongs to one
// request, identified by task_address -> (session_id, request_id).
package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"
)

var gsmoaActivityViews = []string{
	"dm_exec_sessions",
	"dm_exec_requests",
	"dm_os_waiting_tasks",
	"dm_os_tasks",
	"dm_exec_connections",
}

const gsmoaClientPID = 4242

// gsmoaActivityFixture builds:
//
//	9001: MARS session, two requests. Request 0 runs (SELECT, task 0x0A);
//	      request 1 (UPDATE, task 0x0B) is blocked by 9002 on LCK_M_X.
//	      The only waiting task is 0x0B.
//	9002: idle head blocker with an open transaction.
//	9003: one parallel request (control, as TestLiveParallelBlocker): the
//	      coordinator (task 0x0C) waits CXCONSUMER, its worker (0x0D) is
//	      blocked by 9002 on LCK_M_S.
//
// The unblocked request of 9001 is inserted first, so a read that takes
// whichever request comes first tends to take it.
func gsmoaActivityFixture(t *testing.T, ctx context.Context, db *sql.DB) *gsmoaFixture {
	t.Helper()
	f := gsmoaNewFixture(t, ctx, db, "act", gsmoaActivityViews, nil)
	f.Exec(`INSERT INTO `+f.Table("dm_exec_sessions")+`
 (session_id, login_name, host_name, program_name, host_process_id, database_id, status, cpu_time, memory_usage,
  total_elapsed_time, last_request_start_time, open_transaction_count, reads, writes, logical_reads, is_user_process)
VALUES
 (9001, N'gsmo_a', HOST_NAME(), N'gsmo mars client', `+fmt.Sprint(gsmoaClientPID)+`, DB_ID(), N'running', 1, 2, 3, '2026-01-01T10:00:00', 0, 0, 0, 0, 1),
 (9002, N'gsmo_a_blocker', N'gsmo_blocker_host', N'gsmo blocker', 777, DB_ID(), N'sleeping', 0, 2, 3, '2026-01-01T09:00:00', 1, 0, 0, 0, 1),
 (9003, N'gsmo_a', HOST_NAME(), N'gsmo parallel client', `+fmt.Sprint(gsmoaClientPID)+`, DB_ID(), N'running', 1, 2, 3, '2026-01-01T10:00:00', 0, 0, 0, 0, 1)`,
		`INSERT INTO `+f.Table("dm_exec_requests")+`
 (session_id, request_id, start_time, status, command, database_id, blocking_session_id, wait_type, wait_time, wait_resource,
  task_address, cpu_time, total_elapsed_time, reads, writes, logical_reads)
VALUES
 (9001, 0, '2026-01-01T10:00:00', N'running',   N'SELECT', DB_ID(), 0,    NULL,         0,    N'',                   0x0A, 11, 100, 1, 0, 10),
 (9001, 1, '2026-01-01T10:00:05', N'suspended', N'UPDATE', DB_ID(), 9002, N'LCK_M_X',   5000, N'KEY: 5:1 (aaaa)',    0x0B, 22, 200, 2, 0, 20),
 (9003, 0, '2026-01-01T10:00:00', N'suspended', N'SELECT', DB_ID(), 0,    N'CXCONSUMER', 3000, N'',                  0x0C, 33, 300, 3, 0, 30)`,
		`INSERT INTO `+f.Table("dm_os_tasks")+` (task_address, session_id, request_id, exec_context_id, task_state)
VALUES (0x0A, 9001, 0, 0, N'RUNNING'), (0x0B, 9001, 1, 0, N'SUSPENDED'),
       (0x0C, 9003, 0, 0, N'SUSPENDED'), (0x0D, 9003, 0, 1, N'SUSPENDED')`,
		`INSERT INTO `+f.Table("dm_os_waiting_tasks")+`
 (waiting_task_address, session_id, exec_context_id, wait_duration_ms, wait_type, blocking_session_id, resource_description)
VALUES (0x0B, 9001, 0, 5000, N'LCK_M_X', 9002, N'keylock hobtid=1 dbid=5 mode=X'),
       (0x0C, 9003, 0, 3000, N'CXCONSUMER', NULL, N'exchangeEvent'),
       (0x0D, 9003, 1, 2900, N'LCK_M_S', 9002, N'keylock hobtid=1 dbid=5 mode=S')`,
		`INSERT INTO `+f.Table("dm_exec_connections")+` (session_id, connection_id, last_read)
VALUES (9001, NEWID(), '2026-01-01T10:00:05'), (9002, NEWID(), '2026-01-01T09:00:00'), (9003, NEWID(), '2026-01-01T10:00:00')`)
	return f
}

// TestGSMO03_BlockerAttributedToTheWaitingMARSRequest: the wait on 9002
// belongs to request 1 of session 9001 only. RequestActivity must count one
// blocked request for 9001 (two with the parallel control) and
// BlockedRequests must return one row for 9001.
func TestGSMO03_BlockerAttributedToTheWaitingMARSRequest(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 2*time.Minute)
	t.Cleanup(done) // registered first, so it runs after every fixture cleanup
	f := gsmoaActivityFixture(t, ctx, db)

	a, err := f.Srv.RequestActivity(ctx)
	if err != nil {
		t.Fatalf("RequestActivity: %v", err)
	}
	want := RequestActivity{UserSessions: 3, ActiveRequests: 3, RunnableRequests: 0, SuspendedRequests: 2, BlockedRequests: 2}
	if a != want {
		t.Errorf("GSMO-03 RequestActivity: got %+v, want %+v (one blocked MARS request of 9001 + the parallel 9003)", a, want)
	}

	got, err := f.Srv.BlockedRequests(ctx, gsmoaClientPID)
	if err != nil {
		t.Fatalf("BlockedRequests: %v", err)
	}
	type row struct {
		session, blocker int
		wait             string
	}
	var gotRows []row
	for _, b := range got {
		gotRows = append(gotRows, row{b.SessionID, b.BlockingSessionID, b.WaitType})
	}
	wantRows := []row{{9001, 9002, "LCK_M_X"}, {9003, 9002, "LCK_M_S"}}
	if fmt.Sprint(gotRows) != fmt.Sprint(wantRows) {
		t.Errorf("GSMO-03 BlockedRequests: got %d rows %v, want %d rows %v (only request 1 of 9001 is blocked)",
			len(gotRows), gotRows, len(wantRows), wantRows)
	}
}

// TestGSMO04_ActiveSessionsOneRowPerSessionAndSessionByIDDeterministic:
// ActiveSessions returns one row per session (oracle: COUNT(DISTINCT
// session_id) of the fixture's sessions, idle 9002 included), and the row of
// MARS session 9001 — in ActiveSessions and in SessionByID, every time — is
// the documented representative request: the blocked one before the others
// (request 1: UPDATE, blocked by 9002, request CPU 22).
func TestGSMO04_ActiveSessionsOneRowPerSessionAndSessionByIDDeterministic(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 2*time.Minute)
	t.Cleanup(done)
	f := gsmoaActivityFixture(t, ctx, db)
	distinct := gsmoCount(t, ctx, db, "SELECT COUNT(DISTINCT session_id) FROM "+f.Table("dm_exec_sessions")+" WHERE is_user_process = 1")

	type rep struct {
		command string
		blocker int
		cpu     int64
	}
	wantRep := rep{"UPDATE", 9002, 22}

	t.Run("ActiveSessions", func(t *testing.T) {
		got, err := f.Srv.ActiveSessions(ctx, UserSessionsOnly)
		if err != nil {
			t.Fatalf("ActiveSessions: %v", err)
		}
		per := map[int][]rep{}
		for _, s := range got {
			per[s.SessionID] = append(per[s.SessionID], rep{s.Command, s.BlockingSessionID, s.RequestCPUTime})
		}
		if int64(len(got)) != distinct || len(per[9001]) != 1 {
			t.Errorf("GSMO-04 ActiveSessions: got %d rows (%d for session 9001: %v), want %d rows, one per session",
				len(got), len(per[9001]), per[9001], distinct)
		}
		if len(per[9001]) >= 1 && per[9001][0] != wantRep && len(per[9001]) == 1 {
			t.Errorf("GSMO-04 ActiveSessions 9001: got %+v, want the blocked request %+v", per[9001][0], wantRep)
		}
		if len(per[9002]) != 1 || per[9002][0].command != "" {
			t.Errorf("GSMO-04 ActiveSessions: idle head blocker 9002 got %v, want one row with no command", per[9002])
		}
	})

	t.Run("SessionByID", func(t *testing.T) {
		seen := map[rep]int{}
		for range 10 {
			s, err := f.Srv.SessionByID(ctx, 9001)
			if err != nil {
				t.Fatalf("SessionByID: %v", err)
			}
			seen[rep{s.Command, s.BlockingSessionID, s.RequestCPUTime}]++
		}
		if len(seen) != 1 || seen[wantRep] != 10 {
			t.Errorf("GSMO-04 SessionByID(9001) x10: got %v, want %+v every time (the blocked request first)", seen, wantRep)
		}
	})
}

// TestPerfGSMO03_RequestActivity measures the monitor reads GSMO-03's and
// GSMO-04's fixes reshape (RequestActivity, BlockedRequests, ActiveSessions,
// SessionByID) on the real DMVs: 200 extra connections from this process,
// 50 of them in WAITFOR DELAY and 30 blocked on a row lock held by another.
// Only the fixture table is written to.
func TestPerfGSMO03_RequestActivity(t *testing.T) {
	gsmoaActivityPerf(t)
}

func gsmoaActivityPerf(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 10*time.Minute)
	t.Cleanup(done)
	schema := gsmoName("a_actperf")
	gsmoExec(t, ctx, db, "CREATE SCHEMA "+QuoteName(schema))
	t.Cleanup(func() { gsmoaRemoveQSQueries(t, db, schema); gsmoaDropSchema(t, db, schema) })
	tbl := QuoteName(gsmoDatabase) + "." + QuoteName(schema) + ".t" // load connections open in the login's default database
	gsmoExec(t, ctx, db, "CREATE TABLE "+tbl+" (id int NOT NULL PRIMARY KEY, v int NOT NULL)",
		"INSERT INTO "+tbl+" (id, v) VALUES (1, 0)")

	load, err := sql.Open("sqlserver", *liveDSN)
	if err != nil {
		t.Fatal(err)
	}
	load.SetMaxOpenConns(260)
	load.SetMaxIdleConns(260)
	loadCtx, stopLoad := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	var conns []*sql.Conn
	t.Cleanup(func() {
		stopLoad()
		wg.Wait()
		for _, c := range conns {
			c.Close()
		}
		load.Close()
	})
	for range 201 {
		c, err := load.Conn(ctx)
		if err != nil {
			t.Fatalf("open load connection: %v", err)
		}
		if err := c.PingContext(ctx); err != nil {
			t.Fatalf("ping load connection: %v", err)
		}
		conns = append(conns, c)
	}
	blocker := conns[0]
	if _, err := blocker.ExecContext(ctx, "BEGIN TRAN; UPDATE "+tbl+" SET v = v + 1 WHERE id = 1"); err != nil {
		t.Fatalf("blocker: %v", err)
	}
	t.Cleanup(func() { blocker.ExecContext(context.Background(), "IF @@TRANCOUNT > 0 ROLLBACK") })
	var blockerSPID int
	blocker.QueryRowContext(ctx, "SELECT @@SPID").Scan(&blockerSPID)
	for i, c := range conns[1:] {
		q := ""
		switch {
		case i < 30:
			q = "SELECT v FROM " + tbl + " WITH (READCOMMITTEDLOCK) WHERE id = 1" // blocks under RCSI too
		case i < 80:
			q = "WAITFOR DELAY '00:10:00'"
		default:
			continue
		}
		wg.Add(1)
		go func(c *sql.Conn, q string) {
			defer wg.Done()
			if _, err := c.ExecContext(loadCtx, q); err != nil && loadCtx.Err() == nil {
				t.Logf("load query failed: %v", err)
			}
		}(c, q)
	}
	var blocked, busy int64
	for range 100 {
		blocked = gsmoCount(t, ctx, db, "SELECT COUNT_BIG(*) FROM sys.dm_exec_requests WHERE wait_type LIKE N'LCK[_]M[_]%' AND blocking_session_id <> 0") // later waiters queue behind the first
		busy = gsmoCount(t, ctx, db, "SELECT COUNT_BIG(*) FROM sys.dm_exec_requests WHERE wait_type = 'WAITFOR'")
		if blocked >= 30 && busy >= 50 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("volume: sessions=%d user sessions=%d requests=%d blocked on %d=%d WAITFOR=%d",
		gsmoCount(t, ctx, db, "SELECT COUNT_BIG(*) FROM sys.dm_exec_sessions"),
		gsmoCount(t, ctx, db, "SELECT COUNT_BIG(*) FROM sys.dm_exec_sessions WHERE is_user_process = 1"),
		gsmoCount(t, ctx, db, "SELECT COUNT_BIG(*) FROM sys.dm_exec_requests"), blockerSPID, blocked, busy) // blocked: lock waits in the chain headed by the blocker
	if blocked < 30 || busy < 50 {
		t.Fatalf("load not in place: blocked=%d waitfor=%d", blocked, busy)
	}
	var blockedSPID int
	db.QueryRowContext(ctx, "SELECT TOP (1) session_id FROM sys.dm_os_waiting_tasks WHERE blocking_session_id = @p1", blockerSPID).Scan(&blockedSPID)

	srv, err := NewServer(ctx, db)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	var nBlocked, nSessions int
	gsmoMeasure(t, "GSMO-03", "RequestActivity", func() error {
		a, err := srv.RequestActivity(ctx)
		nBlocked = a.BlockedRequests
		return err
	})
	gsmoMeasure(t, "GSMO-03", "BlockedRequests", func() error {
		_, err := srv.BlockedRequests(ctx, os.Getpid())
		return err
	})
	gsmoMeasure(t, "GSMO-04", "ActiveSessions", func() error {
		s, err := srv.ActiveSessions(ctx, UserSessionsOnly)
		nSessions = len(s)
		return err
	})
	gsmoMeasure(t, "GSMO-04", "SessionByID", func() error {
		_, err := srv.SessionByID(ctx, blockedSPID)
		return err
	})
	t.Logf("RequestActivity.BlockedRequests=%d ActiveSessions rows=%d", nBlocked, nSessions)
}
