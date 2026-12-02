package gosmo

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

type databasePoolScript struct {
	mu      sync.Mutex
	built   []ConnectionOptions
	queries []string
	refuse  string
	started chan struct{}
	block   bool
}

type databasePoolConnector struct {
	script   *databasePoolScript
	database string
}

func (c *databasePoolConnector) Driver() driver.Driver { return fakeQueryDriver{} }
func (c *databasePoolConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.script.mu.Lock()
	refuse := c.script.refuse
	c.script.mu.Unlock()
	if c.database == refuse {
		return nil, errors.New("login refused target database")
	}
	return &databasePoolConn{connector: c}, nil
}

type databasePoolConn struct{ connector *databasePoolConnector }

func (c *databasePoolConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (c *databasePoolConn) Close() error                        { return nil }
func (c *databasePoolConn) Begin() (driver.Tx, error)           { return databasePoolTx{}, nil }

type databasePoolTx struct{}

func (databasePoolTx) Commit() error   { return nil }
func (databasePoolTx) Rollback() error { return nil }
func (c *databasePoolConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	rows, err := c.QueryContext(ctx, q, args)
	if rows != nil {
		rows.Close()
	}
	return driver.ResultNoRows, err
}
func (c *databasePoolConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	s := c.connector.script
	s.mu.Lock()
	s.queries = append(s.queries, c.connector.database+": "+q)
	s.mu.Unlock()
	if strings.Contains(q, "USE [target]") && c.connector.database != "target" {
		return nil, errors.New("cross-database USE is unavailable")
	}
	if s.block && c.connector.database != "master" {
		select {
		case s.started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if db, inner, _, ok := unwrapProcRead(q, args); ok {
		if db != QuoteName(c.connector.database) {
			return nil, errors.New("cross-database RPC is unavailable")
		}
		q = inner
	}
	switch {
	case strings.Contains(q, "HAS_DBACCESS"):
		return &capRows{cols: 1, rows: [][]driver.Value{{nil}}}, nil
	case strings.Contains(q, "IS_ROLEMEMBER"):
		return &capRows{cols: 3, rows: [][]driver.Value{{"P", "SELECT", int64(1)}}}, nil
	default:
		return &capRows{cols: 1, rows: [][]driver.Value{{c.connector.database}}}, nil
	}
}

func databasePoolServer(t *testing.T, edition EngineEdition, script *databasePoolScript) *Server {
	t.Helper()
	opts := ConnectionOptions{Server: "test.database.windows.net", Database: "master",
		User: "test", Password: "test", Encrypt: "true", ApplicationName: "goSSMS",
		EntraCache: NewEntraCache(), MaxOpenConns: 3}
	applyDefaults(&opts)
	login, err := newRetargetingConnectorWith(opts, func(o ConnectionOptions) (driver.Connector, error) {
		script.mu.Lock()
		defer script.mu.Unlock()
		script.built = append(script.built, o)
		return &databasePoolConnector{script: script, database: o.Database}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s := newServer(sql.OpenDB(login))
	s.login = login
	s.info = &ServerInfo{EngineEdition: edition, Collation: "SQL_Latin1_General_CP1_CI_AS"}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestDatabaseScopedReadsUseTargetLoginDatabase(t *testing.T) {
	for _, edition := range []EngineEdition{EngineAzureSQLDatabase, EngineFabricSQLDatabase} {
		t.Run(edition.String(), func(t *testing.T) {
			script := &databasePoolScript{}
			s := databasePoolServer(t, edition, script)
			d := s.DatabaseRef("target")
			caps, err := d.Capabilities(t.Context())
			if err != nil || !caps.Accessible || !caps.Has("SELECT") {
				t.Fatalf("direct target capabilities = %v, %v", caps, err)
			}
			var database string
			if err := d.queryRow(t.Context(), func(row *sql.Row) error { return row.Scan(&database) }, "SELECT DB_NAME()"); err != nil || database != "target" {
				t.Fatalf("target read = %q, %v", database, err)
			}
			if _, err := d.exec(t.Context(), "PRINT N'target'"); err != nil {
				t.Fatalf("target write = %v", err)
			}
			if err := d.withSessionIn(t.Context(), func(ctx context.Context, conn *sql.Conn) error {
				return conn.QueryRowContext(ctx, "SELECT DB_NAME()").Scan(&database)
			}); err != nil || database != "target" {
				t.Fatalf("target session = %q, %v", database, err)
			}
			if len(script.built) != 2 {
				t.Fatalf("built %d connectors, want root and one reused target", len(script.built))
			}
			before, after := script.built[0], script.built[1]
			after.Database = before.Database
			if !reflect.DeepEqual(after, before) {
				t.Fatal("routing changed credentials, destination, auth cache or transport")
			}
			for _, q := range script.queries {
				if strings.HasPrefix(q, "master:") || strings.Contains(q, "HAS_DBACCESS") {
					t.Errorf("target metadata used root context: %s", q)
				}
			}
		})
	}
}

func TestDatabaseScopedTargetRefusalIsAnErrorNotCachedDenial(t *testing.T) {
	script := &databasePoolScript{refuse: "target"}
	s := databasePoolServer(t, EngineAzureSQLDatabase, script)
	caps, err := s.DatabaseRef("target").Capabilities(t.Context())
	if err == nil || caps != nil {
		t.Fatalf("refused target = %v, %v, want the actual login error", caps, err)
	}
	script.mu.Lock()
	script.refuse = ""
	script.mu.Unlock()
	caps, err = s.DatabaseRef("target").Capabilities(t.Context())
	if err != nil || !caps.Accessible {
		t.Fatalf("target did not recover after refusal: %v, %v", caps, err)
	}
}

func TestInstanceDatabaseCapabilitiesKeepServerAccessProbe(t *testing.T) {
	for _, edition := range []EngineEdition{EngineEnterprise, EngineAzureManagedInst} {
		script := &databasePoolScript{}
		s := databasePoolServer(t, edition, script)
		caps, err := s.DatabaseRef("target").Capabilities(t.Context())
		if err != nil || caps.Accessible || len(script.built) != 1 {
			t.Fatalf("edition %s lost server access gating: %v, %v", edition, caps, err)
		}
	}

}

func TestDatabaseScopedPoolsShareConcurrentLoadsButIsolateDatabases(t *testing.T) {
	script := &databasePoolScript{}
	s := databasePoolServer(t, EngineAzureSQLDatabase, script)
	var wg sync.WaitGroup
	for range 8 {
		for _, name := range []string{"one", "two"} {
			wg.Go(func() {
				var got string
				err := s.DatabaseRef(name).queryRow(t.Context(),
					func(row *sql.Row) error { return row.Scan(&got) }, "SELECT DB_NAME()")
				if err != nil || got != name {
					t.Errorf("database %q read %q, %v", name, got, err)
				}
			})
		}
	}
	wg.Wait()
	if len(script.built) != 3 {
		t.Fatalf("built %d connectors, want root and two target pools", len(script.built))
	}
	for _, name := range []string{"master", "one", "two"} {
		pool, release, err := s.databasePool(name)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		conn, err := pool.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
		if pool.Stats().Idle == 0 {
			t.Fatalf("database %q has no idle session to release", name)
		}
	}
	if err := s.ReleaseIdleConnections(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"master", "one", "two"} {
		pool, release, err := s.databasePool(name)
		if err != nil {
			t.Fatal(err)
		}
		release()
		if pool.Stats().OpenConnections != 0 {
			t.Errorf("database %q retained sessions after release: %v", name, err)
		}
	}
}

func TestDatabaseScopedPoolCloseCancelsTargetWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		script := &databasePoolScript{block: true, started: make(chan struct{}, 1)}
		s := databasePoolServer(t, EngineAzureSQLDatabase, script)
		done := make(chan error, 1)
		go func() {
			rows, err := s.DatabaseRef("target").query(context.Background(), "SELECT DB_NAME()")
			if rows != nil {
				rows.Close()
			}
			done <- err
		}()
		<-script.started
		pool, release, err := s.databasePool("target")
		if err != nil {
			t.Fatal(err)
		}
		release()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("target read after Close = %v, want cancellation", err)
		}
		if pool.Stats().OpenConnections != 0 {
			t.Fatal("Close left a target connection open")
		}
		if _, _, err := s.databasePool("another"); !errors.Is(err, context.Canceled) {
			t.Fatalf("new database pool after Close = %v", err)
		}
	})
}

func TestDatabaseScopedRoutingDoesNotEscapeTransactionOrScript(t *testing.T) {
	script := &databasePoolScript{}
	s := databasePoolServer(t, EngineAzureSQLDatabase, script)
	target := s.DatabaseRef("target")
	var got string
	scan := func(row *sql.Row) error { return row.Scan(&got) }
	err := s.InTransaction(t.Context(), func(ctx context.Context) error {
		// Every database-scoped path refuses before sending anything, and
		// leaves the transaction usable in its own database.
		if err := target.queryRow(ctx, scan, "SELECT DB_NAME()"); !errors.Is(err, ErrUnsupported) {
			t.Errorf("queryRow on another database = %v, want ErrUnsupported", err)
		}
		if rows, err := target.query(ctx, "SELECT DB_NAME()"); !errors.Is(err, ErrUnsupported) {
			if rows != nil {
				rows.Close()
			}
			t.Errorf("query on another database = %v, want ErrUnsupported", err)
		}
		if _, err := target.exec(ctx, "PRINT N'target'"); !errors.Is(err, ErrUnsupported) {
			t.Errorf("exec on another database = %v, want ErrUnsupported", err)
		}
		return s.DatabaseRef("MASTER").queryRow(ctx, scan, "SELECT DB_NAME()")
	})
	if err != nil || got != "master" {
		t.Fatalf("transaction in its own database = %q, %v", got, err)
	}
	for _, q := range script.queries {
		if strings.Contains(q, "[target]") {
			t.Errorf("refused call reached the server: %s", q)
		}
	}
	ctx, _ := WithScript(t.Context())
	if _, err := s.DatabaseRef("target").exec(ctx, "PRINT N'test'"); err != nil {
		t.Fatal(err)
	}
	if len(script.built) != 1 {
		t.Fatal("transaction or script opened a separate target connection")
	}
}

func TestDatabaseScopedPoolKeysFollowServerCollation(t *testing.T) {
	for _, collation := range []string{"SQL_Latin1_General_CP1_CI_AS", "Latin1_General_CS_AS"} {
		t.Run(collation, func(t *testing.T) {
			s := databasePoolServer(t, EngineAzureSQLDatabase, &databasePoolScript{})
			s.info.Collation = collation
			home, release, err := s.databasePool("master")
			if err != nil || home != s.db {
				t.Fatalf("home pool was replaced: %v", err)
			}
			release()
			upper, release, err := s.databasePool("Sales")
			if err != nil {
				t.Fatal(err)
			}
			release()
			lower, release, err := s.databasePool("sales")
			if err != nil {
				t.Fatal(err)
			}
			release()
			wantSame := collation == "SQL_Latin1_General_CP1_CI_AS"
			if (upper == lower) != wantSame {
				t.Fatalf("case-variant names share pool = %v, want %v", upper == lower, wantSame)
			}
		})
	}
}

func TestSecondaryPoolOptionsCapIdleOnly(t *testing.T) {
	got := secondaryPoolOptions(ConnectionOptions{MaxOpenConns: 20, MaxIdleConns: 10,
		ConnMaxIdleTime: 5 * time.Minute, ConnMaxLifetime: time.Hour})
	want := ConnectionOptions{MaxOpenConns: 20, MaxIdleConns: databasePoolMaxIdle,
		ConnMaxIdleTime: databasePoolIdleTime, ConnMaxLifetime: time.Hour}
	if got.MaxOpenConns != want.MaxOpenConns || got.MaxIdleConns != want.MaxIdleConns ||
		got.ConnMaxIdleTime != want.ConnMaxIdleTime || got.ConnMaxLifetime != want.ConnMaxLifetime {
		t.Fatalf("secondary options = %+v, want %+v", got, want)
	}
	// Tighter caller settings stay; a non-positive idle time (no limit)
	// gets the cap.
	got = secondaryPoolOptions(ConnectionOptions{MaxIdleConns: 1, ConnMaxIdleTime: 10 * time.Second})
	if got.MaxIdleConns != 1 || got.ConnMaxIdleTime != 10*time.Second {
		t.Fatalf("tighter settings = %+v", got)
	}
	if got = secondaryPoolOptions(ConnectionOptions{ConnMaxIdleTime: -1}); got.ConnMaxIdleTime != databasePoolIdleTime {
		t.Fatalf("unlimited idle time = %v", got.ConnMaxIdleTime)
	}
}

// poolClosed reports whether pool refuses new work because it was closed.
func poolClosed(t *testing.T, pool *sql.DB) bool {
	t.Helper()
	conn, err := pool.Conn(t.Context())
	if err != nil {
		return strings.Contains(err.Error(), "database is closed")
	}
	conn.Close()
	return false
}

func TestDatabaseScopedPoolsRetireLeastRecentlyUsed(t *testing.T) {
	script := &databasePoolScript{}
	s := databasePoolServer(t, EngineAzureSQLDatabase, script)
	lease := func(name string) (*sql.DB, func()) {
		t.Helper()
		pool, release, err := s.databasePool(name)
		if err != nil {
			t.Fatal(err)
		}
		return pool, release
	}
	// db0 stays leased across its retirement; db1 is the next least
	// recently used once db0 is touched again.
	first, releaseFirst := lease("db0")
	pools := map[string]*sql.DB{}
	for i := 1; i < maxDatabasePools; i++ {
		name := fmt.Sprintf("db%d", i)
		pool, release := lease(name)
		release()
		pools[name] = pool
	}
	if again, release := lease("db0"); again != first {
		t.Fatal("a cached pool was not reused")
	} else {
		release()
	}
	_, release := lease("extra")
	release()
	if !poolClosed(t, pools["db1"]) {
		t.Fatal("least recently used pool db1 was not closed")
	}
	if poolClosed(t, first) || poolClosed(t, pools["db2"]) {
		t.Fatal("a more recently used pool was closed")
	}
	if n := len(s.databases.pools); n != maxDatabasePools {
		t.Fatalf("cached %d pools, want %d", n, maxDatabasePools)
	}

	// Retire db0 while leased: usable until its lease ends.
	for i := range maxDatabasePools {
		_, release := lease(fmt.Sprintf("new%d", i))
		release()
	}
	if poolClosed(t, first) {
		t.Fatal("a leased pool was closed under its lease")
	}
	releaseFirst()
	releaseFirst() // idempotent
	if !poolClosed(t, first) {
		t.Fatal("a retired pool stayed open after its last lease")
	}
	if again, release := lease("db0"); again == first {
		t.Fatal("a retired pool was handed out again")
	} else {
		release()
	}
}

func TestDatabaseScopedPoolForgottenWhenDatabaseLeft(t *testing.T) {
	script := &databasePoolScript{}
	s := databasePoolServer(t, EngineAzureSQLDatabase, script)
	before, release, err := s.databasePool("Target")
	if err != nil {
		t.Fatal(err)
	}
	release()
	if err := s.DatabaseRef("target").Drop(t.Context(), TerminationNone); err != nil {
		t.Fatal(err)
	}
	if !poolClosed(t, before) {
		t.Fatal("the dropped database's pool is still open")
	}
	after, release, err := s.databasePool("target")
	if err != nil {
		t.Fatal(err)
	}
	release()
	if after == before {
		t.Fatal("the dropped database's pool was reused")
	}
	if len(script.built) != 3 {
		t.Fatalf("built %d connectors, want root and two target pools", len(script.built))
	}
	// Scripted, nothing is written and the pool stays.
	ctx, _ := WithScript(t.Context())
	if err := s.DatabaseRef("target").Drop(ctx, TerminationNone); err != nil {
		t.Fatal(err)
	}
	if poolClosed(t, after) {
		t.Fatal("a scripted drop retired the pool")
	}
}
