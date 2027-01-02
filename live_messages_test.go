//go:build livedb

// Live WithMessages: the server's warnings on a write reach the handler, and a
// write run through the driver's message stream otherwise ends as one run
// through Exec does — same error, and no hang when its session is killed or it
// is cancelled.
//
//	go test -tags livedb . -run TestLiveWithMessages -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// Creates and drops a throwaway database.
package gosmo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestLiveWithMessages(t *testing.T) {
	db, ctx, done := liveDB(t)
	t.Cleanup(done)
	d, drop := liveScratchDB(t, db, ctx, "gosmo_messages_live")
	t.Cleanup(drop)
	s := d.server

	var got []int32
	var plainIdle error
	mctx := WithMessages(ctx, func(m ServerMessage) { got = append(got, m.Number) })
	want := func(what string, want ...int32) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s: messages %v, want %v", what, got, want)
		}
		got = nil
	}

	if _, err := d.exec(ctx, "CREATE TABLE dbo.t (id int NOT NULL, a nvarchar(900))"); err != nil {
		t.Fatal(err)
	}
	ix := CreateIndexRequest{Name: "ix", Type: IndexTypeNonClustered, KeyColumns: []IndexColumnDef{{Name: "a"}}}
	if _, err := d.TableRef("dbo", "t").CreateIndex(mctx, ix); err != nil {
		t.Fatal(err)
	}
	want("wide index", 1945)
	err := s.InTransaction(mctx, func(ctx context.Context) error {
		_, err := d.exec(ctx, "CREATE INDEX ix2 ON dbo.t (a)")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	want("wide index in a transaction", 1945)
	res, err := s.exec(mctx, "DECLARE @i int = 0; WHILE @i < 40 BEGIN PRINT @p1; SET @i += 1 END; DECLARE @t table (i int); INSERT @t VALUES (1), (2)", "hello")
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := res.RowsAffected(); n != 2 {
		t.Errorf("rows affected = %d, want 2", n)
	}
	if len(got) != 40 {
		t.Errorf("%d messages, want 40", len(got))
	}
	got = nil
	pr, err := d.ExecProc(mctx, "sys", "sp_rename", In("objname", "dbo.t.a"), In("newname", "b"), In("objtype", "COLUMN"))
	if err != nil || pr.ReturnStatus != 0 {
		t.Errorf("sp_rename: %+v, %v", pr, err)
	}
	want("procedure", 15477)

	// On a session of the caller's own, whose state stays from one batch to the next.
	if err := d.InSession(mctx, func(ctx context.Context, conn *sql.Conn) error {
		for _, q := range []string{"SELECT 1 AS a INTO #t", "IF EXISTS (SELECT * FROM #t) RAISERROR('there', 1, 1)"} {
			if _, err := ExecMessages(ctx, conn, q); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Error(err)
	}
	want("own session", 50000)

	// The failures of a write are the same with and without a handler.
	for _, stmt := range []string{
		"SELECT * FROM dbo.nope",
		"SELECT 1 AS a; RAISERROR('one', 16, 1)",
		"EXEC sys.sp_rename 'dbo.nope', 'x'",
		"CREATE TABLE sys.t (id int)",
		"syntax error here",
	} {
		for what, exec := range map[string]func(context.Context) error{
			"server":   func(ctx context.Context) error { _, err := s.exec(ctx, stmt); return err },
			"database": func(ctx context.Context) error { _, err := d.exec(ctx, stmt); return err },
		} {
			plain, streamed := exec(ctx), exec(mctx)
			if (plain == nil) != (streamed == nil) || plain != nil && plain.Error() != streamed.Error() {
				t.Errorf("%s, %s:\n without a handler %v\n with one         %v", what, stmt, plain, streamed)
			}
		}
	}
	got = nil

	// A connection that died idle in the pool is no more an error than it is
	// for Exec.
	for _, wctx := range []context.Context{ctx, mctx} {
		one, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var id int
		if err := one.QueryRowContext(ctx, "SELECT @@SPID").Scan(&id); err != nil {
			t.Fatal(err)
		}
		killer, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		one.Close()
		if _, err := killer.ExecContext(ctx, fmt.Sprintf("KILL %d", id)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
		_, err = s.exec(wctx, "SELECT 1")
		t.Logf("a write on a killed idle session (handler: %v) returned %v", messagesFrom(wctx) != nil, err)
		if messagesFrom(wctx) == nil {
			plainIdle = err
		} else if (err == nil) != (plainIdle == nil) {
			t.Errorf("a write on a killed idle session: %v with a handler, %v without", err, plainIdle)
		}
		killer.Close()
	}

	// A killed session ends the write, on the server and in a database.
	for what, exec := range map[string]func(context.Context, string) error{
		"server":   func(ctx context.Context, q string) error { _, err := s.exec(ctx, q); return err },
		"database": func(ctx context.Context, q string) error { _, err := d.exec(ctx, q); return err },
	} {
		mark := "gosmo_messages_" + what
		slow := "SET CONTEXT_INFO 0x" + map[string]string{"server": "C22A", "database": "C22B"}[what] + "; WAITFOR DELAY '00:00:20'"
		ended := make(chan error, 1)
		start := time.Now()
		go func() { ended <- exec(mctx, slow) }()
		var id int
		for id == 0 && time.Since(start) < 10*time.Second {
			time.Sleep(100 * time.Millisecond)
			_ = db.QueryRowContext(ctx, `SELECT session_id FROM sys.dm_exec_requests r CROSS APPLY sys.dm_exec_sql_text(r.sql_handle) x
WHERE r.wait_type = 'WAITFOR' AND r.session_id <> @@SPID AND x.text LIKE @p1`, "%"+slow[17:23]+"%").Scan(&id)
		}
		if id == 0 {
			t.Fatalf("%s: the waiting session was not found", mark)
		}
		if err := s.KillSession(ctx, id); err != nil {
			t.Fatal(err)
		}
		if err := <-ended; err == nil || time.Since(start) > 15*time.Second {
			t.Errorf("%s: killed write returned %v after %v", mark, err, time.Since(start))
		} else {
			t.Logf("%s: killed write returned %v", mark, err)
		}

		cctx, cancel := context.WithTimeout(mctx, 500*time.Millisecond)
		start = time.Now()
		if err := exec(cctx, slow); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
			t.Errorf("%s: cancelled write returned %v after %v", mark, err, time.Since(start))
		}
		cancel()
		if err := exec(mctx, "SELECT 1"); err != nil {
			t.Errorf("%s: the write after them: %v", mark, err)
		}
	}
}
