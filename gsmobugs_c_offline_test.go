//go:build gsmobugs || gsmobugs_c

// Offline regression tests for GSMO-12 (XEvents.ReadFile's cursor can skip
// buffers the server returned out of order) and GSMO-14 (LastBackups drops
// history whose database name differs only by case on a case-insensitive
// instance).
package gosmo

import (
	"cmp"
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// -- GSMO-12 -----------------------------------------------------------------

// gsmocXERow is one row of sys.fn_xe_file_target_read_file.
type gsmocXERow struct {
	file   string
	offset int64
	event  string
}

// gsmocXEFake models fn_xe_file_target_read_file for one test: rows come in
// their "physical" order unless the query has an ORDER BY (then by file and
// offset, stable within a buffer), and a cursor (file, offset) skips the
// cursor's buffer and every earlier offset of that file, as the server does.
var gsmocXEFake struct {
	mu      sync.Mutex
	rows    []gsmocXERow
	queries []string
}

type gsmocXEDriver struct{}
type gsmocXEConn struct{ captureConn }

func (gsmocXEDriver) Open(string) (driver.Conn, error) { return &gsmocXEConn{}, nil }

func (c *gsmocXEConn) QueryContext(_ context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if _, inner, innerArgs, ok := unwrapProcRead(q, args); ok {
		q, args = inner, innerArgs
	}
	gsmocXEFake.mu.Lock()
	defer gsmocXEFake.mu.Unlock()
	gsmocXEFake.queries = append(gsmocXEFake.queries, q)
	cols := []string{"file_name", "file_offset", "event_data"}
	if !strings.Contains(q, "fn_xe_file_target_read_file") {
		return &qsRecRows{cols: cols}, nil
	}
	var curFile string
	curOff := int64(-1)
	if len(args) >= 3 && args[1].Value != nil {
		curFile = fmt.Sprint(args[1].Value)
		switch v := args[2].Value.(type) {
		case int64:
			curOff = v
		case int:
			curOff = int64(v)
		}
	}
	src := slices.Clone(gsmocXEFake.rows)
	if strings.Contains(strings.ToUpper(q), "ORDER BY") {
		slices.SortStableFunc(src, func(a, b gsmocXERow) int {
			return cmp.Or(strings.Compare(a.file, b.file), cmp.Compare(a.offset, b.offset))
		})
	}
	var out [][]driver.Value
	for _, r := range src {
		if curFile != "" && (r.file < curFile || (r.file == curFile && r.offset <= curOff)) {
			continue
		}
		xml := fmt.Sprintf(`<event name="%s" package="gsmo" timestamp="2026-01-01T00:00:00.000Z"></event>`, r.event)
		out = append(out, []driver.Value{r.file, r.offset, xml})
	}
	return &qsRecRows{cols: cols, rows: out}, nil
}

func init() { sql.Register("gsmocxe", gsmocXEDriver{}) }

// TestGSMO12_ReadFileResumesWithoutSkippingBuffers: reading an event file
// with max = 1 until it is exhausted returns every event exactly once, even
// when the server's rows are not in buffer order — two buffers of one file
// arriving 20 then 10, or one buffer's rows split around another buffer.
func TestGSMO12_ReadFileResumesWithoutSkippingBuffers(t *testing.T) {
	const f = `C:\log\gsmo_0_1.xel`
	for _, c := range []struct {
		name string
		rows []gsmocXERow
	}{
		{"buffers 20 then 10", []gsmocXERow{{f, 20, "ev_a"}, {f, 10, "ev_b"}}},
		{"buffer 10 split around 20", []gsmocXERow{{f, 10, "ev_a"}, {f, 20, "ev_b"}, {f, 10, "ev_c"}}},
		{"control: in order", []gsmocXERow{{f, 10, "ev_a"}, {f, 10, "ev_b"}, {f, 20, "ev_c"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			gsmocXEFake.mu.Lock()
			gsmocXEFake.rows, gsmocXEFake.queries = c.rows, nil
			gsmocXEFake.mu.Unlock()
			db, err := sql.Open("gsmocxe", "")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			s := &Server{db: db, info: &ServerInfo{VersionMajor: 17}}

			var got []string
			cur := EventFileCursor{}
			for range 10 {
				evs, next, err := s.XEvents().ReadFile(t.Context(), "gsmo*.xel", cur, 1)
				if err != nil {
					t.Fatalf("ReadFile: %v", err)
				}
				for _, e := range evs {
					got = append(got, e.Name)
				}
				if len(evs) == 0 {
					break
				}
				cur = next
			}
			var want []string
			for _, r := range c.rows {
				want = append(want, r.event)
			}
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("GSMO-12: reads with max=1 over rows %v returned events %v, want each of %v exactly once",
					c.rows, got, want)
			}
		})
	}
}

// -- GSMO-14 -----------------------------------------------------------------

// TestGSMO14_LastBackupsMatchesNameByInstanceCollation: on a case-insensitive
// instance, msdb history recorded as "fixtureDB" belongs to the database now
// listed as "FixtureDb"; LastBackups must attach it, not drop it as a dropped
// database's history.
func TestGSMO14_LastBackupsMatchesNameByInstanceCollation(t *testing.T) {
	at := time.Date(2026, 10, 30, 1, 0, 0, 0, time.UTC)
	set := func(db, typ string, id int64, device string) []driver.Value {
		return []driver.Value{db, "", "", typ, at, at, int64(1024), device, "sa", "srv",
			int64(957), int64(160), int64(1), id, id, int64(1), false, "1", "2", "", "", "", "", ""}
	}
	d := qsRecDB(t, 17, nil, nil)
	qsRec.route("msdb.dbo.backupset", anonCols(24), [][]driver.Value{
		set("fixtureDB", "D", 10, "/b/fixture.bak"),
		set("fixtureDB", "L", 11, "/b/fixture.trn"),
	})
	qsRec.route("FROM   sys.databases", []string{"name", "recovery_model_desc"}, [][]driver.Value{
		{"FixtureDb", "FULL"},
	})
	// For a fix that asks the instance for its collation.
	qsRec.route("Collation", []string{"collation"}, [][]driver.Value{{"SQL_Latin1_General_CP1_CI_AS"}})

	got, err := d.server.LastBackups(context.Background())
	if err != nil {
		t.Fatalf("LastBackups: %v", err)
	}
	if len(got) != 1 || got[0].DatabaseName != "FixtureDb" {
		t.Fatalf("LastBackups = %d databases (%v), want only FixtureDb", len(got), got)
	}
	fx := got[0]
	if fx.Full == nil || fx.Log == nil || fx.Full.BackupSetID != 10 || fx.Log.BackupSetID != 11 {
		t.Errorf("GSMO-14: FixtureDb on a CI instance has Full=%v Log=%v, want the full (set 10) and log (set 11) recorded under fixtureDB",
			fx.Full, fx.Log)
	}
}
