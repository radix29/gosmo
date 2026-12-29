package gosmo_test

import (
	"context"
	"strings"
	"testing"

	"github.com/radix29/gosmo/gosmotest"
)

// distributedGroupRow is a distributed group as SQL Server 2025 answers q: the
// settings it has none of are NULL, so each arrives as nil unless q wraps it.
func distributedGroupRow(q gosmotest.Query) gosmotest.Result {
	setting := func(column string, zero any) any {
		if strings.Contains(q.Text, "ISNULL(ag."+column+",") {
			return zero
		}
		return nil
	}
	return gosmotest.Rows([]any{
		"293D5489-6A49-7B0F-BD41-02E0EF0B1401", "dist", "", "", "NONE", "",
		setting("failure_condition_level", int64(0)), setting("health_check_timeout", int64(0)),
		setting("version", int64(0)),
		setting("basic_features", false), setting("dtc_support", false), setting("db_failover", false),
		true, int64(0), setting("is_contained", false),
		"gosmotest", "ONLINE", "HEALTHY", // the primary group shares the server's name
		"gosmotest",
	})(q)
}

// One distributed group failed the read of every group on the instance:
// "converting NULL to int is unsupported".
func TestDistributedAvailabilityGroupReads(t *testing.T) {
	f := gosmotest.New(t)
	f.OnFunc(func(q gosmotest.Query) bool { return strings.Contains(q.Text, "FROM sys.availability_groups ag") },
		distributedGroupRow)
	srv := f.Server()

	groups, err := srv.AvailabilityGroups(context.Background())
	if err != nil {
		t.Fatalf("AvailabilityGroups: %v", err)
	}
	byName, err := srv.AvailabilityGroupByName(context.Background(), "dist")
	if err != nil {
		t.Fatalf("AvailabilityGroupByName: %v", err)
	}
	for _, ag := range append(groups, byName) {
		if ag.Name != "dist" || !ag.IsDistributed || ag.FailureConditionLevel != 0 {
			t.Errorf("group = %+v, want the distributed group with zero settings", ag)
		}
		if ag.IsLocalPrimary() {
			t.Error("IsLocalPrimary() = true: the primary is a group, not this server")
		}
	}
}

// Through a listener the pool lands on the new primary after a failover, while
// Server.Name still says the old one: the group read has to go by the instance
// that answered it.
func TestIsLocalPrimaryFollowsTheInstanceThatAnswered(t *testing.T) {
	f := gosmotest.New(t)
	f.Info.Name = "old"
	primary := "old"
	f.OnFunc(func(q gosmotest.Query) bool { return strings.Contains(q.Text, "FROM sys.availability_groups ag") },
		func(q gosmotest.Query) gosmotest.Result {
			return gosmotest.Rows([]any{
				"ag-1", "AAG1", "", "", "EXTERNAL", "", int64(0), int64(0), int64(0),
				false, false, false, false, int64(0), false,
				primary, "ONLINE", "HEALTHY", f.Info.Name,
			})(q)
		})
	srv := f.Server()
	ctx := context.Background()

	for _, tt := range []struct {
		primary, answering string
		want               bool
	}{{"old", "old", true}, {"new", "new", true}, {"old", "new", false}, {"new", "old", false}} {
		primary, f.Info.Name = tt.primary, tt.answering
		ag, err := srv.AvailabilityGroupByName(ctx, "AAG1")
		if err != nil {
			t.Fatal(err)
		}
		if got := ag.IsLocalPrimary(); got != tt.want {
			t.Errorf("primary %s read from %s: IsLocalPrimary() = %v, want %v", tt.primary, tt.answering, got, tt.want)
		}
		if name, err := srv.CurrentName(ctx); err != nil || name != tt.answering {
			t.Errorf("CurrentName() = %q, %v; want %q", name, err, tt.answering)
		}
	}
	if srv.Name() != "old" {
		t.Errorf("Name() = %q, want the connect-time name", srv.Name())
	}
}
