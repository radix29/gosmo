package gosmo

import (
	"database/sql/driver"
	"errors"
	"math"
	"strings"
	"testing"
)

func TestWaitingTasksScansEveryColumnAndPassesTheLimit(t *testing.T) {
	s, c := activityServer(t, activityReply{key: "dm_os_waiting_tasks", cols: cols(13), rows: [][]driver.Value{
		{int64(61), int64(2), "LCK_M_X", int64(4), int64(12000), int64(30000), int64(57), "keylock", "Sales", "sa", "WS1", "SSMS", "UPDATE t"},
	}})
	got, err := s.WaitingTasks(t.Context(), 500)
	if err != nil {
		t.Fatal(err)
	}
	want := WaitingTaskGroup{SessionID: 61, RequestID: 2, WaitType: "LCK_M_X", Tasks: 4, WaitDurationMs: 12000, TotalWaitMs: 30000,
		BlockingSessionID: 57, Resource: "keylock", DatabaseName: "Sales", LoginName: "sa", HostName: "WS1",
		ProgramName: "SSMS", Statement: "UPDATE t"}
	if len(got) != 1 || got[0] != want {
		t.Errorf("WaitingTasks = %+v, want %+v", got, want)
	}
	if len(c.args) != 1 || c.args[0].Value != int64(500) {
		t.Errorf("args = %+v, want the limit 500", c.args)
	}

	if _, err := s.WaitingTasks(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	if c.args[0].Value != int64(math.MaxInt64) {
		t.Errorf("limit 0 sent %v, want no limit", c.args[0].Value)
	}
	if _, err := s.WaitingTasks(t.Context(), -1); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("negative limit: %v, want ErrInvalidRequest", err)
	}
}

// What the DMV's shape makes easy to get wrong: its rows are per task and
// blocker, a THREADPOOL task has no session, and an exchange wait names its own
// session as the blocker.
func TestWaitingTasksQueryShape(t *testing.T) {
	s, c := activityServer(t, activityReply{key: "dm_os_waiting_tasks", cols: cols(13)})
	if _, err := s.WaitingTasks(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	q := strings.Join(strings.Fields(c.query), " ")
	for _, want := range []string{
		"PARTITION BY wt.waiting_task_address",
		"WHERE t.task_rn = 1",
		"(s.is_user_process = 1 OR w.wait_type = N'THREADPOOL')",
		"ISNULL(NULLIF(wt.blocking_session_id, wt.session_id), 0) AS blocker",
		"ISNULL(wt.session_id, 0) <> @@SPID",
	} {
		if !strings.Contains(q, want) {
			t.Errorf("query lacks %q:\n%s", want, q)
		}
	}
}
