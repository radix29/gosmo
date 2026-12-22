//go:build livedb && (gsmobugs || gsmobugs_d)

// GSMO-13 (gosmo side): HasViewServerState is the only monitoring preflight
// goSMO offers and it asks for the broad VIEW SERVER STATE, while SQL Server
// 2022+ lets sys.dm_os_wait_stats be read with VIEW SERVER PERFORMANCE STATE
// alone. The fix keeps HasViewServerState literal and adds a version- and
// DMV-group-aware preflight; this test looks for one on *Server and demands
// it answers like the server does.
package gosmo

import (
	"context"
	"database/sql"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

// gsmod13Preflights returns *Server methods shaped func(ctx) (bool, error)
// that look like a monitoring/DMV-group preflight, excluding the literal
// HasViewServerState.
func gsmod13Preflights(srv *Server) []reflect.Method {
	re := regexp.MustCompile(`(?i)^(can|has|may).*(wait|monitor|activity|dmv|performancestate)`)
	ctxT := reflect.TypeOf((*context.Context)(nil)).Elem()
	errT := reflect.TypeOf((*error)(nil)).Elem()
	var out []reflect.Method
	st := reflect.TypeOf(srv)
	for i := 0; i < st.NumMethod(); i++ {
		m := st.Method(i)
		if m.Name == "HasViewServerState" || !re.MatchString(m.Name) {
			continue
		}
		ft := m.Type // receiver is In(0)
		if ft.NumIn() == 2 && ft.In(1) == ctxT && ft.NumOut() == 2 &&
			ft.Out(0).Kind() == reflect.Bool && ft.Out(1) == errT {
			out = append(out, m)
		}
	}
	return out
}

func TestGSMO13_MonitoringPreflightHonoursPerformanceState(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 3*time.Minute)
	defer done()
	var major int
	if err := db.QueryRowContext(ctx, "SELECT CAST(SERVERPROPERTY('ProductMajorVersion') AS int)").Scan(&major); err != nil {
		t.Fatalf("version: %v", err)
	}
	if major < 16 {
		t.Skipf("VIEW SERVER PERFORMANCE STATE needs SQL Server 2022+ (major %d)", major)
	}

	perf, none := gsmoName("gd13p"), gsmoName("gd13n")
	pass := "Gd13!" + strings.ReplaceAll(perf, "_", "x") + "aA9"
	// Drops registered first: t.Cleanup is LIFO, so login pools close earlier.
	gsmodDropLogin(t, db, perf)
	gsmodDropLogin(t, db, none)
	gsmoExec(t, ctx, db,
		"CREATE LOGIN "+QuoteName(perf)+" WITH PASSWORD = "+QuoteLiteral(pass)+", CHECK_POLICY = OFF",
		"CREATE LOGIN "+QuoteName(none)+" WITH PASSWORD = "+QuoteLiteral(pass)+", CHECK_POLICY = OFF",
		"EXEC master.sys.sp_executesql N'GRANT VIEW SERVER PERFORMANCE STATE TO "+strings.ReplaceAll(QuoteName(perf), "'", "''")+"'",
	)

	open := func(login string) (*sql.DB, *Server) {
		ldb, err := sql.Open("sqlserver", gsmodLoginDSN(t, login, pass))
		if err != nil {
			t.Fatalf("open %s: %v", login, err)
		}
		ldb.SetMaxOpenConns(2)
		t.Cleanup(func() { ldb.Close() })
		srv, err := NewServer(ctx, ldb)
		if err != nil {
			t.Fatalf("NewServer as %s: %v", login, err)
		}
		return ldb, srv
	}
	pdb, psrv := open(perf)
	_, nsrv := open(none)

	// Oracle: the server itself, queried raw as each login.
	var oracle int
	if err := pdb.QueryRowContext(ctx, "SELECT COUNT(*) FROM sys.dm_os_wait_stats").Scan(&oracle); err != nil || oracle == 0 {
		t.Fatalf("precondition: login with only VIEW SERVER PERFORMANCE STATE cannot read dm_os_wait_stats (rows %d, err %v)", oracle, err)
	}

	// Read path and literal gate (both must stay as they are).
	ws, err := psrv.WaitStats(ctx)
	if err != nil || len(ws) == 0 {
		t.Errorf("WaitStats as perf-state login: %d rows, err %v; want the %d rows the DMV returns", len(ws), err, oracle)
	}
	if _, err := nsrv.WaitStats(ctx); err == nil {
		t.Errorf("control: WaitStats as login without rights succeeded; want a permission error")
	}
	broad, err := psrv.HasViewServerState(ctx)
	if err != nil || broad {
		t.Errorf("control: HasViewServerState as perf-state login = %v, %v; want false (literal semantics)", broad, err)
	}
	caps, err := psrv.Capabilities(ctx)
	if err != nil {
		t.Fatalf("Capabilities: %v", err)
	}
	if st := caps.Permission("VIEW SERVER PERFORMANCE STATE"); st != CapabilityGranted {
		t.Errorf("control: Capabilities.Permission(VIEW SERVER PERFORMANCE STATE) = %v; want Granted", st)
	}

	// The regression: a DMV-group preflight must exist and agree with the server.
	pre := gsmod13Preflights(psrv)
	if len(pre) == 0 {
		t.Fatalf("GSMO-13: no version/DMV-group monitoring preflight on *Server (only HasViewServerState); as a login with only VIEW SERVER PERFORMANCE STATE: HasViewServerState=%v while dm_os_wait_stats returns %d rows and WaitStats returns %d; want a preflight (e.g. CanReadWaitStats(ctx) (bool, error)) that answers true here and false for a login without rights", broad, oracle, len(ws))
	}
	for _, m := range pre {
		call := func(s *Server) (bool, error) {
			r := m.Func.Call([]reflect.Value{reflect.ValueOf(s), reflect.ValueOf(ctx)})
			e, _ := r[1].Interface().(error)
			return r[0].Bool(), e
		}
		if ok, err := call(psrv); err != nil || !ok {
			t.Errorf("GSMO-13: %s as perf-state login = %v, %v; want true (dm_os_wait_stats returns %d rows)", m.Name, ok, err, oracle)
		}
		if ok, _ := call(nsrv); ok {
			t.Errorf("GSMO-13: %s as login without rights = true; want false", m.Name)
		}
	}
}
