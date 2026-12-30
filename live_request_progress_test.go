//go:build livedb

// Live verification of RequestProgress: DBCC held by a lock, which reports no
// percentage, and a real backup, which does.
//
//	go test -tags livedb . -run TestLiveRequestProgress -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// Creates a global temporary table, which goes when its connection closes, and
// backs msdb up to NUL, copy-only; touches nothing else.
package gosmo

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

func TestLiveRequestProgress(t *testing.T) {
	db, ctx, done := liveDB(t)
	t.Cleanup(done)
	srv, err := NewServer(ctx, db)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	conn := func(t *testing.T) (*sql.Conn, int) {
		t.Helper()
		c, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		var spid int
		if err := c.QueryRowContext(ctx, "SELECT @@SPID").Scan(&spid); err != nil {
			t.Fatal(err)
		}
		return c, spid
	}
	of := func(t *testing.T, spid int) *RequestProgress {
		t.Helper()
		rows, err := srv.RequestProgress(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range rows {
			if p.SessionID == spid {
				return &p
			}
		}
		return nil
	}

	t.Run("dbcc without a percentage", func(t *testing.T) {
		head, headID := conn(t)
		if _, err := head.ExecContext(ctx, `CREATE TABLE ##gosmo_live_progress (id INT NOT NULL);
			BEGIN TRANSACTION; INSERT ##gosmo_live_progress VALUES (1)`); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { head.ExecContext(context.Background(), "ROLLBACK; DROP TABLE ##gosmo_live_progress") })
		c, spid := conn(t)
		cctx, cancel := context.WithCancel(ctx)
		finished := make(chan struct{})
		const stmt = "DBCC CHECKTABLE (N'##gosmo_live_progress') WITH TABLOCK, NO_INFOMSGS"
		go func() { defer close(finished); c.ExecContext(cctx, "USE tempdb; "+stmt) }()
		t.Cleanup(func() { cancel(); <-finished })
		for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			p := of(t, spid)
			if p != nil && p.BlockingSessionID != 0 {
				if !strings.HasPrefix(p.Command, "DBCC") || p.BlockingSessionID != headID || p.WaitType == "" ||
					p.LoginName == "" || p.StartTime.IsZero() || strings.TrimSpace(p.Statement) != stmt {
					t.Errorf("held DBCC = %+v, want blocker %d", *p, headID)
				}
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the held DBCC never showed: %+v", p)
			}
		}
	})

	t.Run("backup with an estimate", func(t *testing.T) {
		c, spid := conn(t)
		// A small msdb is backed up between two readings: again until one lands.
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
			finished := make(chan error, 1)
			go func() {
				_, err := c.ExecContext(ctx, "BACKUP DATABASE msdb TO DISK = N'NUL' WITH COPY_ONLY, MAXTRANSFERSIZE = 65536, BUFFERCOUNT = 1")
				finished <- err
			}()
			var got *RequestProgress
			for running := true; running; {
				select {
				case err := <-finished:
					if err != nil {
						t.Fatal(err)
					}
					running = false
				default:
					if p := of(t, spid); p != nil && p.Remaining > 0 {
						got = p
					}
				}
			}
			if got != nil {
				if got.Command != "BACKUP DATABASE" || got.PercentComplete <= 0 || got.PercentComplete > 100 ||
					!got.EstimatedEnd().After(got.StartTime) {
					t.Errorf("backup = %+v", *got)
				}
				return
			}
		}
		t.Fatal("no reading of the backup had an estimate")
	})
}
