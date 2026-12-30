package gosmo

import (
	"database/sql/driver"
	"testing"
	"time"
)

func TestRequestProgressScansEveryColumn(t *testing.T) {
	start := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	s, _ := activityServer(t, activityReply{key: "percent_complete", cols: cols(15), rows: [][]driver.Value{
		{int64(61), int64(2), "BACKUP DATABASE", 25.5, int64(90_000), start, int64(30_000), "suspended", "BACKUPIO",
			int64(57), "Sales", "sa", "WS1", "SSMS", "BACKUP DATABASE Sales"},
		{int64(62), int64(0), "DBCC", 0.0, int64(0), start, int64(5), "running", "", int64(0), "", "", "", "", ""},
	}})
	got, err := s.RequestProgress(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := RequestProgress{SessionID: 61, RequestID: 2, Command: "BACKUP DATABASE", PercentComplete: 25.5,
		Remaining: 90 * time.Second, StartTime: start, Elapsed: 30 * time.Second, Status: "suspended", WaitType: "BACKUPIO",
		BlockingSessionID: 57, DatabaseName: "Sales", LoginName: "sa", HostName: "WS1", ProgramName: "SSMS",
		Statement: "BACKUP DATABASE Sales"}
	if len(got) != 2 || got[0] != want {
		t.Fatalf("RequestProgress = %+v, want %+v first", got, want)
	}
	if end := got[0].EstimatedEnd(); !end.Equal(start.Add(2 * time.Minute)) {
		t.Errorf("EstimatedEnd = %v, want start + elapsed + remaining", end)
	}
	if end := got[1].EstimatedEnd(); !end.IsZero() {
		t.Errorf("EstimatedEnd without an estimate = %v, want zero", end)
	}
}
