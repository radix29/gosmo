package gosmo

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"

	"github.com/golang-sql/sqlexp"
	mssql "github.com/microsoft/go-mssqldb"
	"github.com/radix29/gosmo/internal/streamwrite"
)

// ============================================================
// A write's informational messages
// ============================================================

// ServerMessage is an informational message (severity 10 or lower) the server
// sent while a statement ran. SQL Server has no separate class for a warning:
// Msg 1945 ("Warning! The maximum key length …") and Msg 15477 (sp_rename's
// standing caution) arrive alike, and the text is in the session's language, so
// only Number tells which are worth showing.
type ServerMessage struct {
	Number    int32
	State     uint8
	Class     uint8 // the severity, as sent: 0 for a severity 10 message
	Message   string
	Procedure string // the procedure that raised it, "" for a plain batch
	Line      int32
}

// messagesCtxKey carries the func(ServerMessage) WithMessages installs.
type messagesCtxKey struct{}

// WithMessages returns a derived context under which fn receives the
// informational messages the server sends while a gosmo write method invoked
// with it executes a statement. The server reports some traps as a message and
// no error: CREATE INDEX on a key that can exceed 1,700 bytes succeeds with only
// a warning that later inserts can fail.
//
// fn is called on the goroutine that issued the write, in the order the server
// sent the messages, after the statement ended and before the write returns —
// also for a statement that then failed, whose error messages are its error's.
// A caller writing from several goroutines at once synchronises fn itself. A
// message is reported inside InTransaction too, whatever becomes of the
// transaction. A handler already on ctx keeps receiving, before fn. Under
// WithScript nothing is executed, so nothing is reported.
//
// The write's error is what it is without a handler, but for a server-scoped
// batch of several statements that fail one by one: it carries them all, where
// the driver otherwise stops at the first.
//
// Reads report none, nor does a write that reads a value back, a bulk load, or
// a Backup or Restore with a Progress, which receives its messages itself.
func WithMessages(ctx context.Context, fn func(ServerMessage)) context.Context {
	if fn == nil {
		return ctx
	}
	if parent := messagesFrom(ctx); parent != nil {
		own := fn
		fn = func(m ServerMessage) {
			parent(m)
			own(m)
		}
	}
	return context.WithValue(ctx, messagesCtxKey{}, fn)
}

func messagesFrom(ctx context.Context) func(ServerMessage) {
	fn, _ := ctx.Value(messagesCtxKey{}).(func(ServerMessage))
	return fn
}

// badConnRetries is how often execMessages takes another pooled connection when
// the one it got turns out dead before the statement was sent. Each dead one is
// dropped from the pool, so this bounds how many idle ones a server restart may
// leave; sql.DB instead dials after two, which sql.Conn has no way to ask for.
const badConnRetries = 20

// execMessages is c.ExecContext with the informational messages delivered to
// ctx's WithMessages handler, if there is one. The caller wraps the error with
// withAllMessages, as for ExecContext.
func execMessages(ctx context.Context, c sqlConn, q string, args ...any) (sql.Result, error) {
	fn := messagesFrom(ctx)
	if fn == nil {
		return c.ExecContext(ctx, q, args...)
	}
	pool, ok := c.(*sql.DB)
	if !ok {
		return execStream(ctx, c, fn, q, args)
	}
	// A connection of its own, so that execStream can discard it if it breaks.
	for try := 0; ; try++ {
		conn, err := pool.Conn(ctx)
		if err != nil {
			return nil, err
		}
		res, err := execStream(ctx, conn, fn, q, args)
		conn.Close()
		if _, unsent := errors.AsType[unsentError](err); unsent && try < badConnRetries {
			continue
		}
		return res, err
	}
}

// ExecMessages is conn.ExecContext on the session that Database.InSession hands
// out, with the informational messages delivered to ctx's WithMessages handler, if
// there is one, and every message of a failed batch in the error, as from gosmo's own
// writes. Like those it runs q once. When the link broke or ctx ended, conn is already
// discarded (DiscardConn).
func ExecMessages(ctx context.Context, conn *sql.Conn, q string, args ...any) (sql.Result, error) {
	res, err := execMessages(ctx, conn, q, args...)
	return res, withAllMessages(err)
}

// unsentError is a statement refused by a dead connection before it was sent,
// which alone makes a write safe to send again.
type unsentError struct{ error }

func (e unsentError) Unwrap() error { return e.error }

// execStream is c.ExecContext through the driver's message stream, with the
// informational messages handed to fn once the statement ended.
func execStream(ctx context.Context, c sqlConn, fn func(ServerMessage), q string, args []any) (sql.Result, error) {
	var notices []ServerMessage
	affected, err := runStream(streamwrite.Mark(ctx), c, q, args, func(m fmt.Stringer) {
		if n, ok := m.(mssql.Error); ok {
			notices = append(notices, ServerMessage{Number: n.Number, State: n.State, Class: n.Class,
				Message: n.Message, Procedure: n.ProcName, Line: n.LineNo})
		}
	})
	for _, n := range notices {
		fn(n)
	}
	if err != nil {
		return nil, err
	}
	return driver.RowsAffected(affected), nil
}

// streamEnd is what runStream queues behind a statement's last message.
type streamEnd struct{}

// runStream runs q on c through the driver's message stream, which it offers for
// a query alone, handing each notice to notice as it arrives, on the caller's
// goroutine. Every error message of the statement is in the error (streamError).
//
// The rows, not the stream, say when the statement ended: a connection lost
// before the reply puts nothing in the stream, and waiting there hung a BACKUP
// until its context ended. They are only advanced by NextResultSet: Rows.Next on
// a statement without columns has the driver look for some, and drop the error
// it finds.
func runStream(ctx context.Context, c sqlConn, q string, args []any, notice func(fmt.Stringer)) (affected int64, err error) {
	stream := &sqlexp.ReturnMessage{}
	rows, err := c.QueryContext(ctx, q, append(slices.Clone(args), stream)...)
	if err != nil {
		if errors.Is(err, driver.ErrBadConn) {
			err = unsentError{err}
		}
		return 0, err
	}
	defer rows.Close()

	// The stream is bounded and the driver blocks on a full one, so it is read
	// while the rows advance. The driver queues each message ahead of the end of
	// its statement, so everything is ahead of streamEnd — which must arrive
	// after a cancel too, and is given up only if notice panicked.
	ectx, stop := context.WithCancel(context.WithoutCancel(ctx))
	defer stop()
	var rowsErr error
	go func() {
		for rows.NextResultSet() {
		}
		rowsErr = rows.Err()
		rows.Close()
		_ = sqlexp.ReturnMessageEnqueue(ectx, stream, streamEnd{})
	}()
	var failures []mssql.Error
	var other error
	for ended := false; !ended; {
		switch m := stream.Message(ectx).(type) {
		case sqlexp.MsgNotice:
			notice(m.Message)
		case sqlexp.MsgError:
			if e, ok := errors.AsType[mssql.Error](m.Error); ok {
				failures = append(failures, e)
			} else if other == nil {
				other = m.Error
			}
		case sqlexp.MsgRowsAffected:
			affected += m.Count
		case streamEnd:
			ended = true
		}
	}

	if rowsErr != nil {
		// Not the statement's own failure, which is in the stream: a broken
		// link or a cancel. The driver does not mark the connection bad here.
		if conn, ok := c.(*sql.Conn); ok {
			DiscardConn(conn)
		}
		if ctx.Err() != nil {
			return 0, rowsErr
		}
	}
	return affected, streamError(failures, other, rowsErr)
}
