package gosmo_test

import (
	"context"
	"testing"

	"github.com/radix29/gosmo/gosmotest"
)

// Both reads fill a merge subscription's AgentJob.
func TestLocalMergeSubscriptionAgentJob(t *testing.T) {
	ctx := context.Background()
	row := []any{"PUB1", "SalesDB", "pubM", int64(1), "", nil, "DIST1", int64(2), int64(2), "done", "merge-job"}
	f := gosmotest.New(t)
	f.On("OBJECT_ID(@p1, N'U')", gosmotest.Sets(gosmotest.Set{Columns: make([]string, 4), Rows: [][]any{{false, true, true, true}}}))
	f.On("FROM   dbo.sysmergesubscriptions AS s", gosmotest.Sets(gosmotest.Set{Columns: make([]string, 11), Rows: [][]any{row}}))
	subs, err := f.Server().DatabaseRef("SubDB").LocalSubscriptions(ctx)
	if err != nil || len(subs) != 1 {
		t.Fatalf("LocalSubscriptions = %+v, %v; want one", subs, err)
	}
	if l := subs[0]; l.AgentJob != "merge-job" || l.LastSyncSummary != "done" || l.Distributor != "DIST1" {
		t.Errorf("subscription = %+v, want its agent job and last merge", l)
	}
}
