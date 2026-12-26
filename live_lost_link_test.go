//go:build livedb

// Live: a Backup or a WithMessages write whose link is lost before the server
// replies returns an error instead of waiting for a message that never comes.
// The connection runs through a local proxy the test cuts; KILL will not do, as
// a killed session still answers.
//
//	go test -tags livedb . -run TestLiveLostLink -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// The backup path runs a WAITFOR in place of a BACKUP, so the link is certainly
// cut before the reply. Creates nothing.
package gosmo

import (
	"context"
	"database/sql"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
)

// cutDialer dials directly, and closes every connection it made on cut.
type cutDialer struct {
	mu    sync.Mutex
	conns []net.Conn
}

func (d *cutDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	server, err := new(net.Dialer).DialContext(ctx, network, addr)
	if err != nil || network != "tcp" { // udp is SQL Browser
		return server, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		server.Close()
		return nil, err
	}
	defer ln.Close()
	client, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		server.Close()
		return nil, err
	}
	near, err := ln.Accept()
	if err != nil {
		server.Close()
		client.Close()
		return nil, err
	}
	go func() { _, _ = io.Copy(server, near) }()
	go func() { _, _ = io.Copy(near, server) }()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.conns = append(d.conns, near, server)
	return client, nil
}

func (d *cutDialer) cut() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.conns {
		c.Close()
	}
	d.conns = nil
}

func TestLiveLostLink(t *testing.T) {
	_, ctx, done := liveDB(t)
	t.Cleanup(done)

	connector, err := mssql.NewConnector(*liveDSN)
	if err != nil {
		t.Fatal(err)
	}
	link := &cutDialer{}
	connector.Dialer = link
	pool := sql.OpenDB(connector)
	t.Cleanup(func() { pool.Close() })
	s := liveServer(t, pool, ctx)

	const slow = "WAITFOR DELAY '00:00:20'"
	for what, write := range map[string]func(context.Context) error{
		"backup": func(ctx context.Context) error { return s.execWithProgress(ctx, slow, func(int, string) {}) },
		"messages": func(ctx context.Context) error {
			_, err := s.exec(WithMessages(ctx, func(ServerMessage) {}), slow)
			return err
		},
	} {
		t.Run(what, func(t *testing.T) {
			wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			ended := make(chan error, 1)
			go func() { ended <- write(wctx) }()
			time.Sleep(time.Second)
			link.cut()
			start := time.Now()
			err := <-ended
			if took := time.Since(start); err == nil || took > 3*time.Second {
				t.Errorf("returned %v, %v after the link was cut", err, took)
			}
			t.Logf("returned %v", err)
		})
	}
}
