//go:build gsmobugs || gsmobugs_a

// GSMO-06: an empty or reversed Query Store window (From == To, From > To)
// must be refused with ErrInvalidRequest before any SQL is sent. On
// 16325c9b resolve() checks no order, and the overlap predicate
// (rsi.end_time > From AND rsi.start_time < To) then matches the interval
// that contains both bounds, so the report returns real activity for a range
// that holds none. See gosmo-bugs.md.
//
// Offline, over the recording driver of query_store_reports_test.go
// (qsRecDB): the oracle is the absence of any recorded statement.
package gosmo

import (
	"context"
	"errors"
	"testing"
	"time"
)

// gsmoaQSReports is every QueryStore report that reads a window.
var gsmoaQSReports = []struct {
	name string
	run  func(QueryStore, QueryStoreReportOptions) error
}{
	{"OverallConsumption", func(q QueryStore, o QueryStoreReportOptions) error {
		_, err := q.OverallConsumption(context.Background(), o)
		return err
	}},
	{"TopResourceQueries", func(q QueryStore, o QueryStoreReportOptions) error {
		_, err := q.TopResourceQueries(context.Background(), o)
		return err
	}},
	{"ForcedPlanQueries", func(q QueryStore, o QueryStoreReportOptions) error {
		_, err := q.ForcedPlanQueries(context.Background(), o)
		return err
	}},
	{"HighVariationQueries", func(q QueryStore, o QueryStoreReportOptions) error {
		_, err := q.HighVariationQueries(context.Background(), o)
		return err
	}},
	{"RegressedQueries", func(q QueryStore, o QueryStoreReportOptions) error {
		_, err := q.RegressedQueries(context.Background(), o)
		return err
	}},
	{"TrackedQuery", func(q QueryStore, o QueryStoreReportOptions) error {
		_, err := q.TrackedQuery(context.Background(), 42, o)
		return err
	}},
	{"Plans", func(q QueryStore, o QueryStoreReportOptions) error {
		_, err := q.Plans(context.Background(), 42, o)
		return err
	}},
	{"WaitCategories", func(q QueryStore, o QueryStoreReportOptions) error {
		_, err := q.WaitCategories(context.Background(), o)
		return err
	}},
	{"WaitingQueries(All)", func(q QueryStore, o QueryStoreReportOptions) error {
		_, err := q.WaitingQueries(context.Background(), QSWaitAllCategories, o)
		return err
	}},
	{"WaitingQueries(Lock)", func(q QueryStore, o QueryStoreReportOptions) error {
		_, err := q.WaitingQueries(context.Background(), QSWaitLock, o)
		return err
	}},
}

func TestGSMO06_QueryStoreReportRejectsEmptyAndReversedWindows(t *testing.T) {
	at := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	for _, w := range []struct {
		name     string
		from, to time.Time
	}{
		{"From==To", at, at},
		{"From>To", at.Add(10 * time.Minute), at},
	} {
		for _, r := range gsmoaQSReports {
			d := qsRecDB(t, 17, nil, nil)
			err := r.run(d.QueryStore(), QueryStoreReportOptions{From: w.from, To: w.to})
			sent := len(qsRec.recorded())
			if !errors.Is(err, ErrInvalidRequest) || sent != 0 {
				t.Errorf("GSMO-06 %s with %s window: got err=%v and %d statement(s) sent, want ErrInvalidRequest and none sent",
					r.name, w.name, err, sent)
			}
		}
	}
}

// RegressedQueries reads a second window; an empty or reversed baseline is
// refused too, even when the reported window is valid.
func TestGSMO06_RegressedQueriesRejectsEmptyAndReversedBaseline(t *testing.T) {
	to := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	from := to.Add(-time.Hour)
	for _, b := range []struct {
		name     string
		from, to time.Time
	}{
		{"BaselineFrom==BaselineTo", from.Add(-time.Hour), from.Add(-time.Hour)},
		{"BaselineFrom>BaselineTo", from.Add(-time.Hour), from.Add(-2 * time.Hour)},
	} {
		d := qsRecDB(t, 17, nil, nil)
		_, err := d.QueryStore().RegressedQueries(context.Background(), QueryStoreReportOptions{
			From: from, To: to, BaselineFrom: b.from, BaselineTo: b.to,
		})
		sent := len(qsRec.recorded())
		if !errors.Is(err, ErrInvalidRequest) || sent != 0 {
			t.Errorf("GSMO-06 RegressedQueries with %s: got err=%v and %d statement(s) sent, want ErrInvalidRequest and none sent",
				b.name, err, sent)
		}
	}
}

// Controls (pass before and after the fix): a valid window, a baseline that
// touches the window without overlapping it, and the zero-value defaults are
// all accepted and reach the server; a report that ignores the baseline
// ignores a reversed one.
func TestGSMO06_QueryStoreReportAcceptsValidWindows(t *testing.T) {
	to := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	from := to.Add(-time.Hour)
	for _, o := range []struct {
		name string
		opts QueryStoreReportOptions
	}{
		{"valid", QueryStoreReportOptions{From: from, To: to}},
		{"touching baseline", QueryStoreReportOptions{From: from, To: to, BaselineFrom: from.Add(-time.Hour), BaselineTo: from}},
		{"defaults", QueryStoreReportOptions{}},
	} {
		for _, r := range gsmoaQSReports {
			d := qsRecDB(t, 17, nil, nil)
			if err := r.run(d.QueryStore(), o.opts); err != nil {
				t.Errorf("%s with %s window: %v", r.name, o.name, err)
			}
			if len(qsRec.recorded()) == 0 {
				t.Errorf("%s with %s window sent no statement", r.name, o.name)
			}
		}
	}
	d := qsRecDB(t, 17, nil, nil)
	if _, err := d.QueryStore().TopResourceQueries(context.Background(), QueryStoreReportOptions{
		From: from, To: to, BaselineFrom: from, BaselineTo: from.Add(-time.Hour),
	}); err != nil {
		t.Errorf("TopResourceQueries ignores the baseline, but a reversed one failed it: %v", err)
	}
}
