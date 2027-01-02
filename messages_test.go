package gosmo_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/radix29/gosmo"
	"github.com/radix29/gosmo/gosmotest"
)

func collect(ctx context.Context, into *[]string, tag string) context.Context {
	return gosmo.WithMessages(ctx, func(m gosmo.ServerMessage) {
		*into = append(*into, fmt.Sprintf("%s%d %s", tag, m.Number, m.Message))
	})
}

// WithMessages hands a write's messages to its handler — server-scoped,
// database-scoped, inside InTransaction, and ahead of a failure — and the write
// is otherwise what it is without one.
func TestWithMessages(t *testing.T) {
	notice := mssql.Error{Number: 1945, Message: "Warning!"}
	refused := mssql.Error{Number: 6106, Class: 16, Message: "not an active process"}
	f := gosmotest.New(t)
	f.OnExec("KILL 9", func(gosmotest.Query) gosmotest.Result {
		return gosmotest.Result{Notices: []mssql.Error{notice}, Err: refused}
	})
	// More than the driver's queue holds: the stream is read while it runs.
	many := slices.Repeat([]mssql.Error{notice}, 40)
	f.OnExec("KILL 8", func(gosmotest.Query) gosmotest.Result { return gosmotest.Result{Notices: many} })
	f.OnExec("", func(gosmotest.Query) gosmotest.Result { return gosmotest.Result{Notices: []mssql.Error{notice}} })
	s := f.Server()

	var got []string
	ctx := collect(t.Context(), &got, "")
	check := func(what string, n int) {
		t.Helper()
		if want := slices.Repeat([]string{"1945 Warning!"}, n); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %d messages", what, got, n)
		}
		got = nil
	}

	if err := s.KillSession(ctx, 7); err != nil {
		t.Error(err)
	}
	check("server scope", 1)
	if err := s.KillSession(ctx, 8); err != nil {
		t.Error(err)
	}
	check("more than the queue holds", 40)
	if err := s.DatabaseRef("app").SchemaRef("s").Drop(ctx); err != nil {
		t.Error(err)
	}
	check("database scope", 1)
	last := f.Queries()[len(f.Queries())-1]
	if last.Database != "app" || last.Text != "DROP SCHEMA [s]" || !last.Exec || len(last.Args) != 0 {
		t.Errorf("sent %+v", last)
	}
	if err := s.InTransaction(ctx, func(ctx context.Context) error { return s.KillSession(ctx, 7) }); err != nil {
		t.Error(err)
	}
	check("transaction", 1)

	err := s.KillSession(ctx, 9)
	if se, ok := gosmo.AsSQLError(err); !ok || se.Number != 6106 {
		t.Errorf("the failing write returned %v", err)
	}
	check("failed write", 1)

	if err := s.KillSession(t.Context(), 7); err != nil {
		t.Error(err)
	}
	check("no handler", 0)
	sctx, script := gosmo.WithScript(ctx)
	if err := s.KillSession(sctx, 7); err != nil || script.Len() != 1 {
		t.Errorf("scripted: %v, %d entries", err, script.Len())
	}
	check("WithScript", 0)

	both := gosmo.WithMessages(collect(ctx, &got, "inner "), nil)
	if err := s.KillSession(both, 7); err != nil {
		t.Error(err)
	}
	if want := []string{"1945 Warning!", "inner 1945 Warning!"}; !slices.Equal(got, want) {
		t.Errorf("two handlers got %q, want %q", got, want)
	}
}

// A write cancelled, or cut off, under WithMessages returns that error rather
// than waiting for a message that will not come.
func TestWithMessagesInterrupted(t *testing.T) {
	broken := errors.New("connection reset")
	f := gosmotest.New(t)
	f.OnExec("KILL 7", gosmotest.Hold(nil, nil))
	f.OnExec("KILL 8", func(gosmotest.Query) gosmotest.Result { return gosmotest.Result{Err: broken, DropConn: true} })
	s := f.Server()
	ctx, cancel := context.WithCancel(gosmo.WithMessages(t.Context(), func(gosmo.ServerMessage) {}))
	defer cancel()
	if err := s.KillSession(ctx, 8); !errors.Is(err, broken) {
		t.Errorf("a dropped connection returned %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- s.KillSession(ctx, 7) }()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled write returned %v", err)
	}
}

// ExecMessages does for a caller's own session what a write does: with a handler, and without.
func TestExecMessages(t *testing.T) {
	f := gosmotest.New(t)
	f.OnExec("", func(gosmotest.Query) gosmotest.Result {
		return gosmotest.Result{Notices: []mssql.Error{{Message: "said"}}, Err: mssql.Error{Number: 50000, Class: 16, Message: "no"}}
	})
	var got []string
	for _, ctx := range []context.Context{collect(t.Context(), &got, ""), t.Context()} {
		err := f.Server().DatabaseRef("app").InSession(ctx, func(ctx context.Context, conn *sql.Conn) error {
			_, err := gosmo.ExecMessages(ctx, conn, "PRINT 'said'")
			return err
		})
		if e, ok := gosmo.AsSQLError(err); !ok || e.Number != 50000 {
			t.Errorf("got %v", err)
		}
		last := f.Queries()[len(f.Queries())-1]
		if last.Database != "app" || last.Text != "PRINT 'said'" || !last.Exec {
			t.Errorf("sent %+v", last)
		}
	}
	if !slices.Equal(got, []string{"0 said"}) {
		t.Errorf("messages %q", got)
	}
}
