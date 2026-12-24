package gosmo_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/radix29/gosmo/gosmotest"
)

// helpPublication answers sp_replmonitorhelppublication as a live distributor
// with two publishers of the same database and publication does: unfiltered,
// both rows carry one publisher's agents and subscription count; filtered by
// @publisher, that publisher's own.
func helpPublication(q gosmotest.Query) gosmotest.Result {
	row := func(publisher string, subs int64, logReader string) []any {
		return []any{publisher, "db", "pub", subs, logReader}
	}
	set := gosmotest.Set{Columns: []string{"publisher", "publisher_db", "publication", "subscriptioncount", "logreader_agentname"}}
	switch {
	case len(q.Args) == 0:
		set.Rows = [][]any{row("ONE", 1, "TWO-db-2"), row("TWO", 1, "TWO-db-2")}
	case q.Arg(0) == "ONE":
		set.Rows = [][]any{row("ONE", 1, "ONE-db-1")}
	case q.Arg(0) == "TWO":
		set.Rows = [][]any{row("TWO", 0, "TWO-db-2")}
	}
	return gosmotest.Result{Sets: []gosmotest.Set{set}}
}

func TestMonitorPublicationsReadsEachPublisherOnItsOwn(t *testing.T) {
	f := gosmotest.New(t)
	f.On("sp_replmonitorhelppublication", helpPublication)
	pubs, err := f.Server().DistributionDatabaseRef("distribution").MonitorPublications(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(pubs) != 2 {
		t.Fatalf("%d publications, want 2: %+v", len(pubs), pubs)
	}
	if p := pubs[0]; p.Publisher != "ONE" || p.LogReaderAgent != "ONE-db-1" || p.SubscriptionCount != 1 {
		t.Errorf("ONE's publication = %+v", p)
	}
	if p := pubs[1]; p.Publisher != "TWO" || p.LogReaderAgent != "TWO-db-2" || p.SubscriptionCount != 0 {
		t.Errorf("TWO's publication = %+v", p)
	}
	last := f.Queries()[len(f.Queries())-1].Text
	if !strings.HasSuffix(strings.TrimSpace(last), "[distribution].dbo.sp_replmonitorhelppublication @publisher = @p1") {
		t.Errorf("per-publisher call = %q", last)
	}
}

// One publisher, in whatever case each row spells it, needs no second call.
func TestMonitorPublicationsReadsOnePublisherOnce(t *testing.T) {
	f := gosmotest.New(t)
	f.On("sp_replmonitorhelppublication", gosmotest.Sets(gosmotest.Set{
		Columns: []string{"publisher", "publication"},
		Rows:    [][]any{{"WIN10CLI", "a"}, {"win10cli", "b"}},
	}))
	pubs, err := f.Server().DistributionDatabaseRef("distribution").MonitorPublications(context.Background())
	if err != nil || len(pubs) != 2 {
		t.Fatalf("publications = %+v, %v; want 2", pubs, err)
	}
	n := 0
	for _, q := range f.Queries() {
		if strings.Contains(q.Text, "sp_replmonitorhelppublication") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("procedure called %d times, want once", n)
	}
}

// A failure of one publisher's read is the whole read's, not a short list.
func TestMonitorPublicationsReportsAPublishersFailure(t *testing.T) {
	boom := errors.New("boom")
	f := gosmotest.New(t)
	f.On("sp_replmonitorhelppublication", func(q gosmotest.Query) gosmotest.Result {
		if slices.Contains(q.Args, any("TWO")) {
			return gosmotest.Result{Err: boom}
		}
		return helpPublication(q)
	})
	pubs, err := f.Server().DistributionDatabaseRef("distribution").MonitorPublications(context.Background())
	if !errors.Is(err, boom) || pubs != nil {
		t.Errorf("publications = %+v, %v; want the failure alone", pubs, err)
	}
}

// The procedure names a Log Reader for every type of publication — its
// database's, or the previous row's. Only a transactional one has any.
func TestMonitorPublicationsNamesALogReaderForTransactionalOnly(t *testing.T) {
	f := gosmotest.New(t)
	f.On("sp_replmonitorhelppublication", gosmotest.Sets(gosmotest.Set{
		Columns: []string{"publisher", "publication", "publication_type", "snapshot_agentname", "logreader_agentname"},
		Rows: [][]any{
			{"S", "tran", int64(0), "snap-tran", "S-db-1"},
			{"S", "snapshot", int64(1), "snap-snapshot", "S-db-1"},
			{"S", "merge", int64(2), "snap-merge", "S-db-1"},
		},
	}))
	f.On("FROM   dbo.MSpublications", gosmotest.Rows())
	pubs, err := f.Server().DistributionDatabaseRef("distribution").MonitorPublications(context.Background())
	if err != nil || len(pubs) != 3 {
		t.Fatalf("publications = %+v, %v; want 3", pubs, err)
	}
	for i, want := range []string{"S-db-1", "", ""} {
		if p := pubs[i]; p.LogReaderAgent != want || p.SnapshotAgent != "snap-"+p.Publication {
			t.Errorf("%s: Log Reader %q, Snapshot Agent %q; want %q and its own", p.Publication, p.LogReaderAgent, p.SnapshotAgent, want)
		}
	}
}

// The procedures leave a merge retention's unit empty and count one in days as
// hours: 14 days read as 14 h, and no expiration as one already past.
func TestMonitorMergeRetentionIsReadInItsOwnUnit(t *testing.T) {
	for _, readable := range []bool{true, false} {
		f := gosmotest.New(t)
		f.On("sp_replmonitorhelppublication", gosmotest.Sets(gosmotest.Set{
			Columns: []string{"publisher", "publication", "publication_id", "publication_type", "retention"},
			Rows: [][]any{
				{"S", "days", int64(1), int64(2), int64(14)},
				{"S", "weeks", int64(2), int64(2), int64(2)},
				{"S", "tran", int64(3), int64(0), int64(72)},
			},
		}))
		f.On("sp_replmonitorhelpsubscription", func(q gosmotest.Query) gosmotest.Result {
			set := gosmotest.Set{Columns: []string{"publication", "publication_type", "timetoexpiration", "mergeagentname"}}
			switch q.Arg(0) {
			case int64(0):
				set.Rows = [][]any{{"tran", int64(0), int64(70), nil}}
			case int64(2):
				set.Rows = [][]any{
					{"days", int64(2), int64(12), "m-days"}, // synchronized 2 hours ago
					{"weeks", int64(2), int64(336), "m-weeks"},
					{"never", int64(2), int64(-3), "m-never"},
					{"unsynchronized", int64(2), nil, "m-days"},
				}
			}
			return gosmotest.Result{Sets: []gosmotest.Set{set}}
		})
		agents, pubs := gosmotest.Rows(), gosmotest.Rows()
		if readable {
			agents = gosmotest.Rows([]any{"m-days", int64(14), int64(0)}, []any{"m-weeks", int64(2), int64(1)}, []any{"m-never", int64(0), int64(0)})
			pubs = gosmotest.Rows([]any{int64(1), int64(0)}, []any{int64(2), int64(1)})
		}
		f.On("JOIN   dbo.MSpublications", agents)
		f.On("FROM   dbo.MSpublications", pubs)
		dd := f.Server().DistributionDatabaseRef("distribution")

		mpubs, err := dd.MonitorPublications(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		var units []string
		for _, p := range mpubs {
			units = append(units, p.RetentionUnit)
		}
		want := []string{"day", "week", "hour"}
		if !readable {
			want = []string{"", "", "hour"}
		}
		if !slices.Equal(units, want) {
			t.Errorf("readable %v: units = %q, want %q", readable, units, want)
		}

		subs, err := dd.MonitorSubscriptions(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		wantHours := map[string]any{"tran": 70, "days": 14*24 - 2, "weeks": 336, "never": nil, "unsynchronized": nil}
		if !readable {
			wantHours["days"], wantHours["weeks"] = nil, nil
		}
		if len(subs) != len(wantHours) {
			t.Fatalf("%d subscriptions, want %d", len(subs), len(wantHours))
		}
		for _, s := range subs {
			var got any
			if s.TimeToExpiration != nil {
				got = *s.TimeToExpiration
			}
			if got != wantHours[s.Publication] {
				t.Errorf("readable %v: %s expires in %v h, want %v", readable, s.Publication, got, wantHours[s.Publication])
			}
		}
	}
}
