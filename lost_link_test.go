package gosmo

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	"github.com/golang-sql/sqlexp"
)

// lostLink is a connection lost before the server replied to a statement read
// through the message stream: as go-mssqldb does then, it queues no message and
// only advancing the rows returns the error (TestLiveLostLink).
type lostLink struct{ closed chan struct{} }

var errLostLink = errors.New("read: EOF")

func (c *lostLink) Connect(context.Context) (driver.Conn, error) { return c, nil }
func (c *lostLink) Driver() driver.Driver                        { return nil }
func (c *lostLink) Prepare(string) (driver.Stmt, error)          { return nil, driver.ErrSkip }
func (c *lostLink) Begin() (driver.Tx, error)                    { return nil, driver.ErrSkip }
func (c *lostLink) Close() error                                 { close(c.closed); return nil }
func (c *lostLink) CheckNamedValue(nv *driver.NamedValue) error {
	if m, ok := nv.Value.(*sqlexp.ReturnMessage); ok {
		sqlexp.ReturnMessageInit(m)
		return driver.ErrRemoveArgument
	}
	return nil
}
func (c *lostLink) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return lostRows{}, nil
}

type lostRows struct{}

func (lostRows) Columns() []string         { return nil }
func (lostRows) Close() error              { return nil }
func (lostRows) Next([]driver.Value) error { return errLostLink }
func (lostRows) HasNextResultSet() bool    { return true }
func (lostRows) NextResultSet() error      { return errLostLink }

// A BACKUP with progress, and a write under WithMessages, whose link is lost
// before the reply end with that error, and the connection is not pooled again.
// The BACKUP waited for a message until its context ended.
func TestStreamedWriteOnLostLink(t *testing.T) {
	for name, write := range map[string]func(context.Context, *Server) error{
		"progress": func(ctx context.Context, s *Server) error {
			return s.execWithProgress(ctx, "BACKUP", func(int, string) {})
		},
		"messages": func(ctx context.Context, s *Server) error {
			_, err := s.exec(WithMessages(ctx, func(ServerMessage) {}), "GRANT")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			link := &lostLink{closed: make(chan struct{})}
			db := sql.OpenDB(link)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := write(ctx, &Server{db: db}); !errors.Is(err, errLostLink) || ctx.Err() != nil {
				t.Errorf("returned %v (context: %v), want %v at once", err, ctx.Err(), errLostLink)
			}
			select {
			case <-link.closed:
			default:
				t.Error("the lost connection went back to the pool")
			}
		})
	}
}
