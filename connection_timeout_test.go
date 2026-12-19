package gosmo

import (
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
)

type loginTestDialer func(context.Context, string, string) (net.Conn, error)

func (d loginTestDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return d(ctx, network, addr)
}

type loginTestHostDialer struct{ loginTestDialer }

func (*loginTestHostDialer) HostName() string { return "remote-network" }

type loginDeadlineProbe struct {
	net.Conn
	mu             sync.Mutex
	deadlines      []time.Time
	writeDeadlines []time.Time
	err            error
}

func (c *loginDeadlineProbe) Read([]byte) (int, error)    { return 0, io.EOF }
func (c *loginDeadlineProbe) Write(b []byte) (int, error) { return len(b), nil }
func (c *loginDeadlineProbe) SetDeadline(deadline time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deadlines = append(c.deadlines, deadline)
	return c.err
}

func (c *loginDeadlineProbe) SetWriteDeadline(deadline time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writeDeadlines = append(c.writeDeadlines, deadline)
	return c.err
}

func TestLoginDeadlineEndsBeforeQueryIO(t *testing.T) {
	probe := &loginDeadlineProbe{}
	dialer := &loginDialer{
		Dialer: loginTestDialer(func(context.Context, string, string) (net.Conn, error) {
			return probe, nil
		}),
		timeout: time.Second,
	}
	conn, err := dialer.DialContext(context.Background(), "tcp", "unused")
	if err != nil {
		t.Fatal(err)
	}
	conn.Write([]byte("login"))
	conn.Read(make([]byte, 1))
	if len(probe.deadlines) != 2 || !probe.deadlines[0].After(time.Now()) {
		t.Fatalf("login I/O did not arm its deadline: %v", probe.deadlines)
	}
	if err := dialer.finish(false); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		conn.Write([]byte("query"))
		conn.Read(make([]byte, 1))
	}
	if len(probe.deadlines) != 3 || !probe.deadlines[2].IsZero() {
		t.Fatalf("post-login I/O retained or rearmed a deadline: %v", probe.deadlines)
	}
	if len(probe.writeDeadlines) != 10 {
		t.Fatalf("post-login writes lost their independent progress deadline: %v", probe.writeDeadlines)
	}
}

func TestLoginFinishRacesWithIOAndLateDials(t *testing.T) {
	probe := &loginDeadlineProbe{}
	entered, release := make(chan struct{}), make(chan struct{})
	dialer := &loginDialer{
		Dialer: loginTestDialer(func(context.Context, string, string) (net.Conn, error) {
			close(entered)
			<-release
			return probe, nil
		}),
		timeout: time.Second,
	}
	late := make(chan net.Conn, 1)
	go func() {
		conn, _ := dialer.DialContext(context.Background(), "tcp", "unused")
		late <- conn
	}()
	<-entered
	if err := dialer.finish(false); err != nil {
		t.Fatal(err)
	}
	close(release)
	conn := <-late
	conn.Write([]byte("late"))
	if len(probe.deadlines) != 0 {
		t.Fatalf("a losing late dial acquired a login deadline: %v", probe.deadlines)
	}

	for range 100 {
		probe := &loginDeadlineProbe{}
		conn := &loginConn{Conn: probe, timeout: time.Second}
		dialer := &loginDialer{conns: []*loginConn{conn}}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 20 {
				conn.Read(make([]byte, 1))
				conn.Write([]byte("login"))
			}
		}()
		go func() {
			defer wg.Done()
			if err := dialer.finish(false); err != nil {
				t.Error(err)
			}
		}()
		wg.Wait()
		if n := len(probe.deadlines); n == 0 || !probe.deadlines[n-1].IsZero() {
			t.Fatalf("concurrent I/O rearmed the cleared deadline: %v", probe.deadlines)
		}
	}
}

func TestLoginFinishSkipsClosedSocketsButPropagatesOtherErrors(t *testing.T) {
	sentinel := errors.New("cannot clear deadline")
	for _, tc := range []struct {
		err  error
		want error
	}{{net.ErrClosed, nil}, {sentinel, sentinel}} {
		conn := &loginConn{Conn: &loginDeadlineProbe{err: tc.err}, timeout: time.Second}
		dialer := &loginDialer{conns: []*loginConn{conn}}
		if err := dialer.finish(false); !errors.Is(err, tc.want) {
			t.Errorf("finish on %v: got %v, want %v", tc.err, err, tc.want)
		}
	}
}

func TestLoginDialerLeavesBrowserDatagramsUntouched(t *testing.T) {
	probe := &loginDeadlineProbe{}
	dialer := &loginDialer{
		Dialer: loginTestDialer(func(context.Context, string, string) (net.Conn, error) {
			return probe, nil
		}),
		timeout: time.Second,
	}
	conn, err := dialer.DialContext(context.Background(), "udp", "unused")
	if err != nil {
		t.Fatal(err)
	}
	if conn != probe {
		t.Fatal("Browser UDP connection was wrapped")
	}
	conn.Write([]byte("probe"))
	if err := dialer.finish(false); err != nil {
		t.Fatal(err)
	}
	if len(probe.deadlines) != 0 {
		t.Fatalf("login timeout changed Browser deadlines: %v", probe.deadlines)
	}
}

func testSilentLoginOptions(t *testing.T) ConnectionOptions {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		conn, err := ln.Accept()
		if err == nil {
			defer conn.Close()
			select {
			case <-done:
			case <-time.After(4 * time.Second):
			}
		}
	})
	t.Cleanup(func() { close(done); ln.Close(); wg.Wait() })
	return ConnectionOptions{
		Server: ln.Addr().String(), User: "u", Password: "p",
		ConnectTimeout: 500 * time.Millisecond,
	}
}

func TestLoginTimeoutStillBoundsSilentPrelogin(t *testing.T) {
	opts := testSilentLoginOptions(t)
	applyDefaults(&opts)
	connector, err := buildPoolConnector(opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	conn, err := connector.Connect(ctx)
	if err == nil {
		conn.Close()
		t.Fatal("silent prelogin unexpectedly succeeded")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("login timeout did not bound silent prelogin: %v after %v", err, elapsed)
	}
}

func TestLoginTimeoutStillBoundsSilentEntraProbe(t *testing.T) {
	opts := testSilentLoginOptions(t)
	opts.Auth = AuthEntraInteractive
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	err := NewEntraCache().Warm(ctx, opts)
	if elapsed := time.Since(start); err == nil || elapsed > 3*time.Second || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("login timeout did not bound silent Entra prelogin: %v after %v", err, elapsed)
	}
}

func TestLoginConnectorPreservesKeepAlive(t *testing.T) {
	opts := ConnectionOptions{
		Server: "localhost", User: "u", Password: "p",
		ExtraParams: url.Values{"keepAlive": {"73"}},
	}
	applyDefaults(&opts)
	connector, err := buildPoolConnector(opts)
	if err != nil {
		t.Fatal(err)
	}
	dialer := connector.(*loginConnector).dialer.(*net.Dialer)
	if dialer.KeepAlive != 73*time.Second {
		t.Fatalf("KeepAlive = %v, want caller's 73s", dialer.KeepAlive)
	}
}

func TestLoginConnectorPreservesCallerHostDialer(t *testing.T) {
	sentinel := errors.New("stop before login")
	var addresses []string
	dialer := &loginTestHostDialer{func(_ context.Context, network, addr string) (net.Conn, error) {
		addresses = append(addresses, network+" "+addr)
		return nil, sentinel
	}}
	opts := ConnectionOptions{
		Server: "only-resolvable-behind-proxy.invalid", User: "u", Password: "p",
		Dialer: dialer,
	}
	applyDefaults(&opts)
	native, err := buildConnector(opts)
	if err != nil {
		t.Fatal(err)
	}
	connector, err := poolConnector(native, opts)
	if err != nil {
		t.Fatal(err)
	}
	_, err = connector.Connect(context.Background())
	if !errors.Is(err, sentinel) {
		t.Fatalf("caller dialer was bypassed: %v", err)
	}
	if len(addresses) != 1 || addresses[0] != "tcp only-resolvable-behind-proxy.invalid:1433" {
		t.Fatalf("HostDialer did not receive the unresolved address: %v", addresses)
	}
	if native.Dialer != dialer {
		t.Fatal("Connect mutated the shared native connector's Dialer")
	}
}

func TestLoginConnectorFailedRetargetWithFunctionDialer(t *testing.T) {
	refused := mssql.Error{Number: 4060, Message: "login database refused"}
	opts := ConnectionOptions{
		Server: "127.0.0.1", Database: "Sales", User: "u", Password: "p",
		Dialer: loginTestDialer(func(context.Context, string, string) (net.Conn, error) {
			return nil, refused
		}),
	}
	applyDefaults(&opts)
	connector, err := newRetargetingConnector(opts)
	if err != nil {
		t.Fatal(err)
	}
	connector.enableFallBack()
	connector.build = func(ConnectionOptions) (driver.Connector, error) {
		return nil, errors.New("cannot rebuild fallback connector")
	}
	_, err = connector.Connect(context.Background())
	if !loginDatabaseRefused(err) {
		t.Fatalf("failed fallback must preserve login refusal: %v", err)
	}
}

func TestLoginFinishSkipsClosedRedirectedTransports(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	conn := &loginConn{Conn: client, timeout: time.Second}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	dialer := &loginDialer{conns: []*loginConn{conn}}
	if err := dialer.finish(false); err != nil {
		t.Fatalf("discarded transport prevented deadline cleanup: %v", err)
	}
}

func TestLoginFinishRacesWithTransportClose(t *testing.T) {
	for range 50 {
		client, server := net.Pipe()
		conn := &loginConn{Conn: client, timeout: time.Second}
		dialer := &loginDialer{conns: []*loginConn{conn}}
		var wg sync.WaitGroup
		wg.Go(func() { conn.Close() })
		wg.Go(func() {
			if err := dialer.finish(false); err != nil {
				t.Error(err)
			}
		})
		wg.Wait()
		server.Close()
	}
}

func TestLoginFinishRetainsBoundedQueryWrites(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	dialer := &loginDialer{
		Dialer: loginTestDialer(func(context.Context, string, string) (net.Conn, error) {
			return client, nil
		}),
		timeout: 50 * time.Millisecond,
	}
	conn, err := dialer.DialContext(context.Background(), "tcp", "unused")
	if err != nil {
		t.Fatal(err)
	}
	if err := dialer.finish(false); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := conn.Write([]byte("query")); done <- err }()
	select {
	case err := <-done:
		timeout, ok := errors.AsType[net.Error](err)
		if !ok || !timeout.Timeout() {
			t.Fatalf("blocked query write = %v, want progress timeout", err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked query write lost its timeout after login")
	}
}

func TestLoginWriteDeadlineDoesNotBoundQueryReads(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	dialer := &loginDialer{
		Dialer: loginTestDialer(func(context.Context, string, string) (net.Conn, error) {
			return client, nil
		}),
		timeout: 30 * time.Millisecond,
	}
	conn, err := dialer.DialContext(context.Background(), "tcp", "unused")
	if err != nil {
		t.Fatal(err)
	}
	if err := dialer.finish(false); err != nil {
		t.Fatal(err)
	}
	go func() {
		if _, err := server.Read(make([]byte, 1)); err == nil {
			time.Sleep(90 * time.Millisecond)
			server.Write([]byte("r"))
		}
	}()
	if _, err := conn.Write([]byte("q")); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 1)
	if _, err := conn.Read(b); err != nil || b[0] != 'r' {
		t.Fatalf("write progress deadline interrupted the quiet query read: %q, %v", b, err)
	}
}

func TestFailedLoginClosesOwnedTransports(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	conn := &loginConn{Conn: client, timeout: time.Second}
	dialer := &loginDialer{conns: []*loginConn{conn}}
	done := make(chan error, 1)
	go func() { _, err := conn.Read(make([]byte, 1)); done <- err }()
	if err := dialer.finish(true); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("failed login did not close the pending reader: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("failed login left its response reader blocked")
	}
}

func TestFailedLoginClosesLateDial(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	entered, release := make(chan struct{}), make(chan struct{})
	dialer := &loginDialer{
		Dialer: loginTestDialer(func(context.Context, string, string) (net.Conn, error) {
			close(entered)
			<-release
			return client, nil
		}),
		timeout: time.Second,
	}
	done := make(chan error, 1)
	go func() {
		conn, err := dialer.DialContext(context.Background(), "tcp", "unused")
		if conn != nil {
			conn.Close()
			done <- errors.New("failed attempt returned a late transport")
			return
		}
		done <- err
	}()
	<-entered
	if err := dialer.finish(true); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; !errors.Is(err, net.ErrClosed) {
		t.Fatalf("late dial after failed login: %v", err)
	}
	if _, err := server.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("late dial socket was not closed: %v", err)
	}
}

func TestLoginConnectorConcurrentAttemptsOwnTheirSockets(t *testing.T) {
	type attemptKey struct{}
	var clients, servers [2]net.Conn
	ready := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
	failFirst, cleanup := make(chan struct{}), make(chan struct{})
	var peers sync.WaitGroup
	for i := range clients {
		clients[i], servers[i] = net.Pipe()
		peers.Go(func() {
			if _, err := servers[i].Read(make([]byte, 4096)); err != nil {
				return
			}
			close(ready[i])
			if i == 0 {
				select {
				case <-failFirst:
				case <-cleanup:
				}
				servers[i].Close()
			} else {
				servers[i].Read(make([]byte, 1))
			}
		})
	}
	t.Cleanup(func() {
		close(cleanup)
		for i := range clients {
			clients[i].Close()
			servers[i].Close()
		}
		peers.Wait()
	})
	opts := ConnectionOptions{
		Server: "127.0.0.1", User: "u", Password: "p", ConnectTimeout: 2 * time.Second,
		Dialer: loginTestDialer(func(ctx context.Context, _, _ string) (net.Conn, error) {
			return clients[ctx.Value(attemptKey{}).(int)], nil
		}),
	}
	applyDefaults(&opts)
	connector, err := buildPoolConnector(opts)
	if err != nil {
		t.Fatal(err)
	}
	results := [2]chan error{make(chan error, 1), make(chan error, 1)}
	start := time.Now()
	for i := range results {
		go func() {
			conn, err := connector.Connect(context.WithValue(context.Background(), attemptKey{}, i))
			if err == nil {
				conn.Close()
				err = errors.New("silent prelogin unexpectedly succeeded")
			}
			results[i] <- err
		}()
	}
	for _, peer := range ready {
		select {
		case <-peer:
		case <-time.After(2 * time.Second):
			t.Fatal("concurrent connection attempt did not reach prelogin")
		}
	}
	close(failFirst)
	if err := <-results[0]; err == nil {
		t.Fatal("first attempt did not fail")
	}
	select {
	case err := <-results[1]:
		if elapsed := time.Since(start); elapsed < 1500*time.Millisecond || !strings.Contains(err.Error(), "timeout") {
			t.Fatalf("first failed attempt altered the second socket/deadline: %v after %v", err, elapsed)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first failed attempt cleared the second attempt's login timeout")
	}
}
