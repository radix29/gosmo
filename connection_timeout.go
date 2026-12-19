package gosmo

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"
)

type loginConnector struct {
	*mssql.Connector
	dialer  mssql.Dialer
	timeout time.Duration
}

func newLoginConnector(connector *mssql.Connector, opts ConnectionOptions) (driver.Connector, error) {
	dialer := connector.Dialer
	if dialer == nil {
		dsn, err := baseDSN(opts)
		if err != nil {
			return nil, err
		}
		cfg, err := msdsn.Parse(dsn)
		if err != nil {
			return nil, fmt.Errorf("gosmo: build connector: %w", err)
		}
		keepAlive := cfg.KeepAlive
		if keepAlive == 0 {
			keepAlive = 30 * time.Second
		}
		dialer = &net.Dialer{KeepAlive: keepAlive}
	}
	timeout := (opts.ConnectTimeout + time.Second - 1) / time.Second * time.Second
	return &loginConnector{Connector: connector, dialer: dialer, timeout: timeout}, nil
}

func (c *loginConnector) Connect(ctx context.Context) (driver.Conn, error) {
	dialer := &loginDialer{Dialer: c.dialer, timeout: c.timeout}
	connector := *c.Connector
	connector.Dialer = dialer
	if host, ok := c.dialer.(mssql.HostDialer); ok {
		connector.Dialer = loginHostDialer{loginDialer: dialer, host: host}
	}
	conn, err := connector.Connect(ctx)
	if finishErr := dialer.finish(err != nil); err == nil && finishErr != nil {
		conn.Close()
		return nil, finishErr
	}
	return conn, err
}

type loginHostDialer struct {
	*loginDialer
	host mssql.HostDialer
}

func (d loginHostDialer) HostName() string { return d.host.HostName() }

// Each Connect owns its sockets: parallel pool dials must not clear one
// another's login deadlines. UDP Browser probes retain their own deadlines.
type loginDialer struct {
	mssql.Dialer
	timeout  time.Duration
	mu       sync.Mutex
	finished bool
	failed   bool
	conns    []*loginConn
}

func (d *loginDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	conn, err := d.Dialer.DialContext(ctx, network, addr)
	if err != nil || network != "tcp" && network != "tcp4" && network != "tcp6" {
		return conn, err
	}
	d.mu.Lock()
	if d.failed {
		d.mu.Unlock()
		conn.Close()
		return nil, net.ErrClosed
	}
	wrapped := &loginConn{Conn: conn, writeTimeout: d.timeout}
	if !d.finished {
		wrapped.timeout = d.timeout
		d.conns = append(d.conns, wrapped)
	}
	d.mu.Unlock()
	return wrapped, nil
}

func (d *loginDialer) finish(failed bool) error {
	d.mu.Lock()
	d.finished = true
	d.failed = failed
	conns := d.conns
	d.conns = nil
	d.mu.Unlock()
	var err error
	for _, conn := range conns {
		// Native Connect can return a live socket with a SessionInitSQL
		// error; database/sql discards that result without closing it.
		if failed {
			conn.Close()
			continue
		}
		conn.mu.Lock()
		conn.timeout = 0
		var clearErr error
		if !conn.closed {
			clearErr = conn.Conn.SetDeadline(time.Time{})
		}
		conn.mu.Unlock()
		if clearErr != nil && !errors.Is(clearErr, net.ErrClosed) {
			err = errors.Join(err, clearErr)
		}
	}
	return err
}

type loginConn struct {
	net.Conn
	mu           sync.Mutex
	timeout      time.Duration
	writeTimeout time.Duration
	closed       bool
}

func (c *loginConn) Close() error {
	c.mu.Lock()
	c.closed = true
	c.timeout = 0
	c.writeTimeout = 0
	c.mu.Unlock()
	return c.Conn.Close()
}

func (c *loginConn) ioDeadline(write bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.timeout > 0 {
		return c.Conn.SetDeadline(time.Now().Add(c.timeout))
	}
	if write && c.writeTimeout > 0 {
		return c.Conn.SetWriteDeadline(time.Now().Add(c.writeTimeout))
	}
	return nil
}

func (c *loginConn) Read(b []byte) (int, error) {
	if err := c.ioDeadline(false); err != nil {
		return 0, err
	}
	return c.Conn.Read(b)
}

func (c *loginConn) Write(b []byte) (int, error) {
	if err := c.ioDeadline(true); err != nil {
		return 0, err
	}
	return c.Conn.Write(b)
}
