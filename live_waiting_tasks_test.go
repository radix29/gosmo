//go:build livedb

// Live verification of WaitingTasks against a real lock wait, serial and
// inside a parallel plan.
//
//	go test -tags livedb . -run TestLiveWaitingTasks -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// Creates a global temporary table, which goes when its connection closes;
// touches nothing else.
package gosmo

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

func TestLiveWaitingTasks(t *testing.T) {
	db, ctx, done := liveDB(t)
	t.Cleanup(done)
	srv, err := NewServer(ctx, db)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	conn := func() (*sql.Conn, int) {
		t.Helper()
		c, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("connection: %v", err)
		}
		t.Cleanup(func() { c.Close() })
		var spid int
		if err := c.QueryRowContext(ctx, "SELECT @@SPID").Scan(&spid); err != nil {
			t.Fatalf("@@SPID: %v", err)
		}
		return c, spid
	}
	head, headID := conn()
	for _, q := range []string{
		`DROP TABLE IF EXISTS ##gosmo_live_waittasks`,
		`CREATE TABLE ##gosmo_live_waittasks (id INT NOT NULL PRIMARY KEY, pad CHAR(100) NOT NULL DEFAULT 'x')`,
		`INSERT ##gosmo_live_waittasks (id)
		 SELECT TOP (300000) ROW_NUMBER() OVER (ORDER BY (SELECT NULL))
		 FROM sys.all_objects a CROSS JOIN sys.all_objects b`,
		`BEGIN TRANSACTION`,
		`UPDATE ##gosmo_live_waittasks SET pad = 'y' WHERE id = 150000`,
	} {
		if _, err := head.ExecContext(ctx, q); err != nil {
			t.Fatalf("head: %s: %v", q, err)
		}
	}
	t.Cleanup(func() { head.ExecContext(context.Background(), "IF @@TRANCOUNT > 0 ROLLBACK") })

	for _, tc := range []struct{ name, hint string }{
		{"parallel", "OPTION (MAXDOP 4, USE HINT('ENABLE_PARALLEL_PLAN_PREFERENCE'))"},
		{"serial", "OPTION (MAXDOP 1)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader, readerID := conn()
			rctx, cancel := context.WithCancel(ctx)
			finished := make(chan error, 1)
			stmt := "SELECT COUNT(*) FROM ##gosmo_live_waittasks WHERE pad <> N'ž' " + tc.hint
			go func() {
				var n int
				// The offsets, not the whole batch, pick the statement.
				finished <- reader.QueryRowContext(rctx, "DECLARE @before int = 1; "+stmt).Scan(&n)
			}()
			t.Cleanup(func() { cancel(); <-finished })

			deadline := time.Now().Add(15 * time.Second)
			for {
				got, err := srv.WaitingTasks(ctx, 0)
				if err != nil {
					t.Fatal(err)
				}
				seen := map[string]int{}
				var lock *WaitingTaskGroup
				for i, w := range got {
					if w.SessionID != readerID {
						continue
					}
					seen[w.WaitType]++
					if strings.HasPrefix(w.WaitType, "LCK_M") {
						lock = &got[i]
					}
				}
				for wait, n := range seen {
					if n > 1 {
						t.Errorf("%d rows for %s, want one", n, wait)
					}
				}
				if lock != nil {
					t.Logf("%+v (all: %v)", *lock, seen)
					if lock.BlockingSessionID != headID || lock.Tasks < 1 || lock.TotalWaitMs < lock.WaitDurationMs || lock.DatabaseName == "" ||
						lock.LoginName == "" || lock.Resource == "" || strings.TrimSpace(lock.Statement) != stmt {
						t.Errorf("lock wait = %+v, want blocker %d and statement %q", *lock, headID, stmt)
					}
					one, err := srv.WaitingTasks(ctx, 1)
					if err != nil || len(one) != 1 {
						t.Errorf("limit 1 returned %d rows, %v", len(one), err)
					}
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("reader %d never showed its lock wait: %v", readerID, seen)
				}
				time.Sleep(100 * time.Millisecond)
			}
		})
	}
}
