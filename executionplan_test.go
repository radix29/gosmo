package gosmo

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
)

func TestCapturePlanCancellationAfterScanIsNotSuccessful(t *testing.T) {
	completionErr := errors.New("driver completion failed")
	for _, mode := range []PlanMode{PlanEstimated, PlanActual} {
		for _, transactional := range []bool{false, true} {
			for _, tc := range []struct {
				name      string
				cancelled bool
				closeErr  error
				wantErr   error
			}{
				{name: "healthy"},
				{name: "cancelled", cancelled: true, wantErr: context.Canceled},
				{name: "driver error", closeErr: completionErr, wantErr: completionErr},
			} {
				path := "pool"
				if transactional {
					path = "transaction"
				}
				t.Run(mode.String()+"/"+path+"/"+tc.name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						ctx, cancel := context.WithCancel(t.Context())
						defer cancel()
						query := "SELECT name FROM sys.databases WHERE name = N'master'"
						connector := &mappingCompletionConnector{
							match: query, closeErr: tc.closeErr, allowTx: transactional,
						}
						if tc.cancelled {
							connector.cancel = cancel
						}
						pool := sql.OpenDB(connector)
						defer pool.Close()
						captured.reset(
							cannedRow{match: "DECLARE @home sysname", cols: []string{"home"}, row: []driver.Value{"master"}},
							cannedRow{match: query, cols: []string{ShowplanColumn}, row: []driver.Value{sp0}},
						)
						s := &Server{db: pool, info: &ServerInfo{VersionMajor: 16, EngineEdition: EngineExpress}}
						if transactional {
							tx, err := pool.BeginTx(t.Context(), nil)
							if err != nil {
								t.Fatal(err)
							}
							defer tx.Rollback()
							ctx = context.WithValue(ctx, txCtxKey{}, &serverTx{
								server: s, tx: tx, home: "master", current: "master",
							})
						}
						db := s.DatabaseRef("master")
						var plan *ExecutionPlan
						var err error
						if mode == PlanEstimated {
							plan, err = db.EstimatedPlan(ctx, query)
						} else {
							plan, err = db.ActualPlan(ctx, query)
						}
						if !connector.scanned {
							t.Fatal("fixture did not scan the final plan field")
						}
						if captured.find("SET "+mode.setOption()+" OFF") == "" {
							t.Fatal("plan capture did not turn off after its read")
						}
						if tc.wantErr != nil {
							if !errors.Is(err, tc.wantErr) || plan != nil {
								t.Fatalf("failed plan read presented as success: plan=%+v err=%v", plan, err)
							}
						} else if err != nil || plan == nil || len(plan.All) != 1 || plan.XML != sp0 {
							t.Fatalf("healthy plan lost: plan=%+v err=%v", plan, err)
						}
					})
				})
			}
		}
	}
}

// -- fake driver returning scripted showplan result sets ---------------------

// fakePlanSet is one result set the fake connection hands back: its column
// names and the single-column rows under them.
type fakePlanSet struct {
	cols []string
	rows []string
}

// fakePlanScript is the answer the next QueryContext will give. It is package
// state because database/sql owns connection creation; every test that uses
// the driver sets it before opening a pool.
var fakePlanScript []fakePlanSet

type fakePlanDriver struct{}

func (fakePlanDriver) Open(string) (driver.Conn, error) { return &fakePlanConn{}, nil }

type fakePlanConn struct{}

func (c *fakePlanConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (c *fakePlanConn) Close() error                        { return nil }
func (c *fakePlanConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }

func (c *fakePlanConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return driver.RowsAffected(0), nil
}

func (c *fakePlanConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	// loadInfo's two queries run once when NewServer builds the *Server;
	// only the batch under test gets the scripted plan sets.
	if strings.Contains(q, "SERVERPROPERTY") || strings.Contains(q, "dm_os_sys_info") {
		return fakeInfoAnswer(q, nil)
	}
	return &fakePlanRows{sets: fakePlanScript}, nil
}

type fakePlanRows struct {
	sets []fakePlanSet
	set  int
	row  int
}

func (r *fakePlanRows) Columns() []string { return r.sets[r.set].cols }
func (r *fakePlanRows) Close() error      { return nil }

func (r *fakePlanRows) Next(dest []driver.Value) error {
	s := r.sets[r.set]
	if r.row >= len(s.rows) {
		return io.EOF
	}
	dest[0] = s.rows[r.row]
	r.row++
	return nil
}

func (r *fakePlanRows) HasNextResultSet() bool { return r.set+1 < len(r.sets) }

func (r *fakePlanRows) NextResultSet() error {
	if !r.HasNextResultSet() {
		return io.EOF
	}
	r.set++
	r.row = 0
	return nil
}

func init() { sql.Register("fakeplan", fakePlanDriver{}) }

// planTestServer opens a *Server over the fake driver with script installed.
func planTestServer(t *testing.T, script []fakePlanSet) *Server {
	t.Helper()
	fakePlanScript = script
	pool, err := sql.Open("fakeplan", "")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { pool.Close() })
	s, err := NewServer(context.Background(), pool)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return s
}

const planCol = ShowplanColumn

// sp0…sp3 are minimal Showplan XML documents, distinct by their Build:
// capturePlan keeps only a ShowPlanXML root in the showplan namespace.
const (
	spOpen = `<ShowPlanXML xmlns="http://schemas.microsoft.com/sqlserver/2004/07/showplan" Build="`
	sp0    = spOpen + `0"/>`
	sp1    = spOpen + `1"/>`
	sp2    = spOpen + `2"/>`
	sp3    = spOpen + `3"/>`
)

// TestCapturePlanKeepsEveryRowOfOneShowplanSet pins the SHOWPLAN_XML shape: a
// three-statement batch comes back as three rows of one result set, and every
// one of them is a statement's plan. Keeping only the last was the defect.
func TestCapturePlanKeepsEveryRowOfOneShowplanSet(t *testing.T) {
	s := planTestServer(t, []fakePlanSet{
		{cols: []string{planCol}, rows: []string{sp1, sp2, sp3}},
	})
	plan, err := s.DatabaseRef("tempdb").EstimatedPlan(context.Background(), "batch")
	if err != nil {
		t.Fatalf("EstimatedPlan: %v", err)
	}
	want := []string{sp1, sp2, sp3}
	if len(plan.All) != len(want) {
		t.Fatalf("All = %v, want %v", plan.All, want)
	}
	for i := range want {
		if plan.All[i] != want[i] {
			t.Errorf("All[%d] = %q, want %q", i, plan.All[i], want[i])
		}
	}
	if plan.XML != sp3 {
		t.Errorf("XML = %q, want the last plan %q", plan.XML, sp3)
	}
}

// TestCapturePlanKeepsEveryShowplanResultSet pins the STATISTICS XML shape:
// each statement's own result set, then its plan in a set of its own.
func TestCapturePlanKeepsEveryShowplanResultSet(t *testing.T) {
	s := planTestServer(t, []fakePlanSet{
		{cols: []string{"id"}, rows: []string{"row"}},
		{cols: []string{planCol}, rows: []string{sp1}},
		{cols: []string{"id"}, rows: []string{"row"}},
		{cols: []string{planCol}, rows: []string{sp2}},
	})
	plan, err := s.DatabaseRef("tempdb").ActualPlan(context.Background(), "batch")
	if err != nil {
		t.Fatalf("ActualPlan: %v", err)
	}
	if len(plan.All) != 2 || plan.All[0] != sp1 || plan.All[1] != sp2 {
		t.Fatalf("All = %v, want [sp1 sp2]", plan.All)
	}
	if plan.XML != sp2 {
		t.Errorf("XML = %q, want %q", plan.XML, sp2)
	}
}

// TestCapturePlanIgnoresNonPlanResultSets checks the column-name gate still
// decides what counts: a single-column set that is not the showplan column
// must not be collected as a plan.
func TestCapturePlanIgnoresNonPlanResultSets(t *testing.T) {
	s := planTestServer(t, []fakePlanSet{
		{cols: []string{"name"}, rows: []string{"not a plan"}},
		{cols: []string{planCol}, rows: []string{sp1}},
	})
	plan, err := s.DatabaseRef("tempdb").ActualPlan(context.Background(), "batch")
	if err != nil {
		t.Fatalf("ActualPlan: %v", err)
	}
	if len(plan.All) != 1 || plan.All[0] != sp1 {
		t.Fatalf("All = %v, want [sp1]", plan.All)
	}
}

// TestCapturePlanErrorsWhenNoPlanCameBack keeps the empty case an error
// rather than an ExecutionPlan holding nothing.
func TestCapturePlanErrorsWhenNoPlanCameBack(t *testing.T) {
	s := planTestServer(t, []fakePlanSet{
		{cols: []string{"name"}, rows: []string{"not a plan"}},
	})
	if _, err := s.DatabaseRef("tempdb").EstimatedPlan(context.Background(), "batch"); err == nil {
		t.Fatal("want an error when no showplan set came back, got nil")
	}
}

// execRecorder records the statements StartPlanCapture sends, failing the
// ones fail names, and whether each one's context was already done.
type execRecorder struct {
	stmts   []string
	ctxErrs []error
	fail    map[string]error
}

func (r *execRecorder) ExecContext(ctx context.Context, query string, _ ...any) (sql.Result, error) {
	r.stmts = append(r.stmts, query)
	r.ctxErrs = append(r.ctxErrs, ctx.Err())
	return nil, r.fail[query]
}

func TestStartPlanCaptureSwitchesTheOptionOnAndOff(t *testing.T) {
	for _, c := range []struct {
		mode    PlanMode
		on, off string
	}{
		{PlanEstimated, "SET SHOWPLAN_XML ON", "SET SHOWPLAN_XML OFF"},
		{PlanActual, "SET STATISTICS XML ON", "SET STATISTICS XML OFF"},
	} {
		ctx, cancel := context.WithCancel(context.Background())
		r := &execRecorder{}
		stop, err := StartPlanCapture(ctx, r, c.mode)
		if err != nil {
			t.Fatalf("%v: %v", c.mode, err)
		}
		// A cancelled run is the one that most needs the option off again.
		cancel()
		if err := stop(); err != nil {
			t.Fatalf("%v stop: %v", c.mode, err)
		}
		if got := strings.Join(r.stmts, "; "); got != c.on+"; "+c.off {
			t.Errorf("%v sent %q", c.mode, got)
		}
		if err := r.ctxErrs[1]; err != nil {
			t.Errorf("%v: stop ran under a done context: %v", c.mode, err)
		}
	}
}

func TestStartPlanCaptureReportsBothFailures(t *testing.T) {
	boom := io.ErrUnexpectedEOF
	r := &execRecorder{fail: map[string]error{"SET SHOWPLAN_XML ON": boom}}
	stop, err := StartPlanCapture(context.Background(), r, PlanEstimated)
	if stop != nil || err == nil || err.Error() != "gosmo: enable estimated execution plan capture: unexpected EOF" {
		t.Fatalf("enable failure: stop non-nil %v, err %v", stop != nil, err)
	}

	r = &execRecorder{fail: map[string]error{"SET STATISTICS XML OFF": boom}}
	stop, err = StartPlanCapture(context.Background(), r, PlanActual)
	if err != nil {
		t.Fatal(err)
	}
	if err := stop(); err == nil || err.Error() != "gosmo: disable actual execution plan capture: unexpected EOF" {
		t.Fatalf("disable failure: %v", err)
	}

	if _, err := StartPlanCapture(context.Background(), &execRecorder{}, 0); err == nil {
		t.Fatal("mode 0 was accepted")
	}
}
