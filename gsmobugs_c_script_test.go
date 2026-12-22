//go:build livedb && (gsmobugs || gsmobugs_c)

// GSMO-32 (ExecProc's script drops a datetimeoffset's offset) and GSMO-33
// (ScriptRoute of an expired route creates a permanent one). Service Broker
// is not enabled and no message is sent: CREATE ROUTE only writes sys.routes.
package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"
)

// gsmocRunScript executes what WithScript collected (each entry's SQL, in
// the pool's database, HealthClinic) followed by tail, and returns tail's
// single row as strings.
func gsmocRunScript(t *testing.T, ctx context.Context, db *sql.DB, c *ScriptCollector, tail string, n int) []string {
	t.Helper()
	var parts []string
	for _, e := range c.Entries() {
		parts = append(parts, e.SQL)
	}
	batch := strings.Join(parts, "\n") + "\n" + tail
	vals := make([]sql.NullString, n)
	ptrs := make([]any, n)
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := db.QueryRowContext(ctx, batch).Scan(ptrs...); err != nil {
		t.Fatalf("run script:\n%s\nerror: %v", batch, err)
	}
	out := make([]string, n)
	for i, v := range vals {
		out[i] = v.String
	}
	return out
}

// TestGSMO32_ExecProcScriptKeepsDatetimeoffset: the script WithScript
// produces for ExecProc passes a procedure the same datetimeoffset — offset
// included — that the RPC does, for In, Out and InOut, and a datetime2
// call is unchanged.
func TestGSMO32_ExecProcScriptKeepsDatetimeoffset(t *testing.T) {
	db, ctx, d := gsmocSetup(t, 2*time.Minute)
	s := gsmocSchema(t, ctx, db, "dto")
	qs := QuoteName(s)
	gsmoExec(t, ctx, db,
		"CREATE PROCEDURE "+qs+".p_in @v datetimeoffset(7), @off int OUTPUT AS SET @off = DATEPART(TZOFFSET, @v)",
		"CREATE PROCEDURE "+qs+".p_out @v datetimeoffset(7) OUTPUT AS SET @v = '2026-01-02T12:00:00+02:00'",
		"CREATE PROCEDURE "+qs+".p_inout @v datetimeoffset(7) OUTPUT, @off int OUTPUT AS "+
			"SET @off = DATEPART(TZOFFSET, @v); SET @v = SWITCHOFFSET(@v, '+03:00')",
		"CREATE PROCEDURE "+qs+".p_dt2 @v datetime2(7) OUTPUT, @seen nvarchar(40) OUTPUT AS "+
			"SET @seen = CONVERT(nvarchar(40), @v, 121); SET @v = DATEADD(hour, 1, @v)",
	)
	in := time.Date(2026, 1, 2, 12, 0, 0, 0, time.FixedZone("", 2*3600))
	// Independent oracles, computed by the server from literal text.
	var wantOut, wantInOut string
	if err := db.QueryRowContext(ctx, `SELECT
  CAST(CAST('2026-01-02T12:00:00+02:00' AS datetimeoffset(7)) AS nvarchar(40)),
  CAST(SWITCHOFFSET(CAST('2026-01-02T12:00:00+02:00' AS datetimeoffset(7)), '+03:00') AS nvarchar(40))`).Scan(&wantOut, &wantInOut); err != nil {
		t.Fatal(err)
	}
	const wantOff = "120"

	t.Run("In", func(t *testing.T) {
		var off int64
		if _, err := d.ExecProc(ctx, s, "p_in", In("v", in), Out("off", &off)); err != nil {
			t.Fatalf("ExecProc: %v", err)
		}
		if fmt.Sprint(off) != wantOff {
			t.Fatalf("fixture: RPC passed offset %d minutes, want %s", off, wantOff)
		}
		sctx, c := WithScript(ctx)
		var soff int64
		if _, err := d.ExecProc(sctx, s, "p_in", In("v", in), Out("off", &soff)); err != nil {
			t.Fatalf("ExecProc WithScript: %v", err)
		}
		got := gsmocRunScript(t, ctx, db, c, "SELECT CAST(@off AS nvarchar(40));", 1)
		if got[0] != wantOff {
			t.Errorf("GSMO-32 In: the script passed offset %s minutes, RPC passed %d; script:\n%s", got[0], off, c.String())
		}
	})
	t.Run("Out", func(t *testing.T) {
		var v time.Time
		if _, err := d.ExecProc(ctx, s, "p_out", Out("v", &v)); err != nil {
			t.Fatalf("ExecProc: %v", err)
		}
		if _, o := v.Zone(); o != 2*3600 {
			t.Fatalf("fixture: RPC returned %v, want offset +02:00", v)
		}
		sctx, c := WithScript(ctx)
		var sv time.Time
		if _, err := d.ExecProc(sctx, s, "p_out", Out("v", &sv)); err != nil {
			t.Fatalf("ExecProc WithScript: %v", err)
		}
		got := gsmocRunScript(t, ctx, db, c, "SELECT CAST(@v AS nvarchar(40));", 1)
		if got[0] != wantOut {
			t.Errorf("GSMO-32 Out: the script's @v holds %q, want %q (RPC returned %v); script:\n%s", got[0], wantOut, v, c.String())
		}
	})
	t.Run("InOut", func(t *testing.T) {
		v := in
		var off int64
		if _, err := d.ExecProc(ctx, s, "p_inout", InOut("v", &v), Out("off", &off)); err != nil {
			t.Fatalf("ExecProc: %v", err)
		}
		if fmt.Sprint(off) != wantOff {
			t.Fatalf("fixture: RPC passed offset %d minutes, want %s", off, wantOff)
		}
		sctx, c := WithScript(ctx)
		sv := in
		var soff int64
		if _, err := d.ExecProc(sctx, s, "p_inout", InOut("v", &sv), Out("off", &soff)); err != nil {
			t.Fatalf("ExecProc WithScript: %v", err)
		}
		got := gsmocRunScript(t, ctx, db, c, "SELECT CAST(@off AS nvarchar(40)), CAST(@v AS nvarchar(40));", 2)
		if got[0] != wantOff || got[1] != wantInOut {
			t.Errorf("GSMO-32 InOut: the script passed offset %s and left @v %q; RPC passed %d and returned %v, want %s and %q; script:\n%s",
				got[0], got[1], off, v, wantOff, wantInOut, c.String())
		}
	})
	t.Run("control: datetime2", func(t *testing.T) {
		v0 := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
		v := v0
		var seen string
		if _, err := d.ExecProc(ctx, s, "p_dt2", InOut("v", &v), Out("seen", &seen)); err != nil {
			t.Fatalf("ExecProc: %v", err)
		}
		sctx, c := WithScript(ctx)
		sv := v0
		var sseen string
		if _, err := d.ExecProc(sctx, s, "p_dt2", InOut("v", &sv), Out("seen", &sseen)); err != nil {
			t.Fatalf("ExecProc WithScript: %v", err)
		}
		got := gsmocRunScript(t, ctx, db, c, "SELECT @seen, CONVERT(nvarchar(40), @v, 121);", 2)
		if got[0] != seen || got[1] != v.Format("2006-01-02 15:04:05.0000000") {
			t.Errorf("control: script saw %q and returned %q; RPC saw %q and returned %v", got[0], got[1], seen, v)
		}
	})
}

// TestGSMO33_ScriptRouteDoesNotReviveExpiredRoute: a route whose LIFETIME
// has run out is not scripted as a CREATE ROUTE without LIFETIME — that
// recreates it as a route that never expires (sys.routes.lifetime NULL).
// Refusing, or skipping the CREATE with a diagnostic, both pass.
func TestGSMO33_ScriptRouteDoesNotReviveExpiredRoute(t *testing.T) {
	db, ctx, d := gsmocSetup(t, time.Minute)
	route := gsmoName("c_route")
	replay := route + "_replay"
	t.Cleanup(func() {
		for _, r := range []string{route, replay} {
			db.Exec("IF EXISTS (SELECT 1 FROM sys.routes WHERE name = @p1) DROP ROUTE "+QuoteName(r), r)
		}
	})
	gsmoExec(t, ctx, db, "CREATE ROUTE "+QuoteName(route)+" WITH SERVICE_NAME = N'gsmo_c_svc', LIFETIME = 1, ADDRESS = N'TCP://gsmo.invalid:4022'")
	time.Sleep(2500 * time.Millisecond)
	// Oracle: the catalog says the route has expired.
	if n := gsmoCount(t, ctx, db, "SELECT COUNT_BIG(*) FROM sys.routes WHERE name = @p1 AND lifetime < SYSUTCDATETIME()", route); n != 1 {
		t.Fatalf("fixture: route %s has not expired (%d rows)", route, n)
	}

	script, err := NewScripter(d, ScriptOptions{}).ScriptRoute(ctx, route)
	if err != nil {
		t.Logf("ScriptRoute refused the expired route: %v", err)
		return
	}
	if !strings.Contains(script, "CREATE ROUTE") {
		return // skipped
	}
	if !strings.Contains(script, "LIFETIME") {
		t.Errorf("GSMO-33: ScriptRoute of expired route %s emitted a CREATE ROUTE without LIFETIME:\n%s", route, script)
	}
	// Replay under another name and read what the catalog made of it.
	for _, b := range splitBatches(strings.ReplaceAll(script, QuoteName(route), QuoteName(replay))) {
		if strings.TrimSpace(b) == "" {
			continue
		}
		if _, err := db.ExecContext(ctx, b); err != nil {
			t.Logf("replay batch failed (acceptable: not a permanent route): %v", err)
			return
		}
	}
	if n := gsmoCount(t, ctx, db, "SELECT COUNT_BIG(*) FROM sys.routes WHERE name = @p1 AND lifetime IS NULL", replay); n != 0 {
		t.Errorf("GSMO-33: replaying the script of expired route %s created %s with lifetime NULL (never expires)", route, replay)
	}
}
