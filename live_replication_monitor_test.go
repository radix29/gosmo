//go:build livedb

// The Replication Monitor reads against the fixture of
// live_replication_fixture_test.go, whose instance is its own distributor.
//
//	go test -tags livedb . -run TestLiveReplicationMonitor -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
package gosmo

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// fixtureDistribution is the fixture's distribution database, read the way
// a caller gets it.
func fixtureDistribution(t *testing.T, srv *Server) *DistributionDatabase {
	t.Helper()
	info, err := srv.ReplicationInfo(t.Context())
	if err != nil {
		t.Fatalf("ReplicationInfo: %v", err)
	}
	for i := range info.DistributionDatabases {
		if info.DistributionDatabases[i].Name == "distribution" {
			dd := &info.DistributionDatabases[i]
			if dd.Server() != srv {
				t.Fatalf("DistributionDatabase.Server() is not the server read from")
			}
			return dd
		}
	}
	t.Fatalf("no distribution database in %+v", info.DistributionDatabases)
	return nil
}

func TestLiveReplicationMonitor(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()
	liveReplicationFixture(t, db, ctx)
	srv := liveServer(t, db, ctx)
	dd := fixtureDistribution(t, srv)

	if ok, err := dd.CanMonitor(ctx); err != nil || !ok {
		t.Fatalf("CanMonitor as sysadmin = %v, %v; want true", ok, err)
	}

	pubrs, err := srv.MonitorPublishers(ctx)
	if err != nil {
		t.Fatalf("MonitorPublishers: %v", err)
	}
	if len(pubrs) == 0 || pubrs[0].DistributionDB != "distribution" || pubrs[0].PublicationCount < 2 {
		t.Errorf("MonitorPublishers = %+v", pubrs)
	}

	pubs, err := dd.MonitorPublications(ctx)
	if err != nil {
		t.Fatalf("MonitorPublications: %v", err)
	}
	byPub := map[string]MonitorPublication{}
	for _, p := range pubs {
		byPub[p.Publication] = p
	}
	tran, merge := byPub[replFixtureTranPub], byPub[replFixtureMergePub]
	if tran.Type != PublicationTransactional || tran.PublisherDB != replFixtureTranDB ||
		tran.SnapshotAgent == "" || tran.LogReaderAgent == "" || tran.SubscriptionCount != 1 ||
		tran.RetentionUnit != "hour" || tran.Status == ReplNeverRun {
		t.Errorf("transactional publication = %+v", tran)
	}
	if merge.Type != PublicationMerge || merge.SnapshotAgent == "" || merge.LogReaderAgent != "" ||
		merge.RetentionUnit == "" || merge.LastDistSync.IsZero() {
		t.Errorf("merge publication = %+v", merge)
	}

	subs, err := dd.MonitorSubscriptions(ctx)
	if err != nil {
		t.Fatalf("MonitorSubscriptions: %v", err)
	}
	bySub := map[string]MonitorSubscription{}
	for _, s := range subs {
		bySub[s.Publication] = s
	}
	tsub, msub := bySub[replFixtureTranPub], bySub[replFixtureMergePub]
	if tsub.SubscriberDB != replFixtureSubDB || tsub.Type != SubscriptionPull || tsub.DistributionAgent == "" ||
		tsub.MergeAgent != "" || tsub.LogReaderAgent != tran.LogReaderAgent || tsub.PublicationType != PublicationTransactional {
		t.Errorf("transactional subscription = %+v", tsub)
	}
	if msub.SubscriberDB != replFixtureSubDB || msub.MergeAgent == "" || msub.DistributionAgent != "" ||
		msub.PublicationType != PublicationMerge || msub.MergeRunDuration == nil {
		t.Errorf("merge subscription = %+v", msub)
	}

	agents, err := dd.Agents(ctx)
	if err != nil {
		t.Fatalf("Agents: %v", err)
	}
	byName := map[string]*ReplicationAgent{}
	for _, a := range agents {
		byName[a.Name] = a
		if a.DistributionDatabase() != dd {
			t.Errorf("agent %q: DistributionDatabase() is not dd", a.Name)
		}
	}
	// Each agent the procedures name is among Agents, of the right kind,
	// and has run: setup ran every one.
	for name, kind := range map[string]ReplAgentKind{
		tran.SnapshotAgent:     ReplSnapshotAgent,
		tran.LogReaderAgent:    ReplLogReaderAgent,
		merge.SnapshotAgent:    ReplSnapshotAgent,
		tsub.DistributionAgent: ReplDistributionAgent,
		msub.MergeAgent:        ReplMergeAgent,
	} {
		a := byName[name]
		if a == nil {
			t.Errorf("agent %q not among Agents", name)
			continue
		}
		if a.Kind != kind || a.Status == ReplNeverRun || a.LastTime.IsZero() || a.LastAction == "" {
			t.Errorf("agent %q = %+v, want a %v with history", name, a, kind)
		}
		if !strings.EqualFold(a.Publisher, tran.Publisher) {
			t.Errorf("agent %q Publisher = %q, want %q", name, a.Publisher, tran.Publisher)
		}
		sess, err := a.Sessions(ctx, 0, AllReplSessions)
		if err != nil {
			t.Errorf("Sessions(%q): %v", name, err)
			continue
		}
		if len(sess) == 0 || sess[0].Start.IsZero() || sess[0].LastAction == "" || sess[0].Actions == 0 {
			t.Errorf("Sessions(%q) = %+v", name, sess)
			continue
		}
		for i := 1; i < len(sess); i++ {
			if sess[i].Start.After(sess[i-1].Start) {
				t.Errorf("Sessions(%q) not newest first: %v after %v", name, sess[i].Start, sess[i-1].Start)
			}
		}
		// The newest session is the agent's last run.
		if !sess[0].Start.Equal(a.LastStart) && a.Kind != ReplMergeAgent {
			t.Errorf("Sessions(%q)[0].Start = %v, agent LastStart %v", name, sess[0].Start, a.LastStart)
		}
		// Every session, not only the newest: history cleanup keeps an
		// agent's last row alone, so an older or idle agent's session has
		// lost its opening row — the case that once read as empty.
		for i, s := range sess {
			acts, err := a.SessionActions(ctx, s)
			if err != nil {
				t.Errorf("SessionActions(%q, %d): %v", name, i, err)
				continue
			}
			if len(acts) == 0 && !sessionStillListed(t, a, s) {
				// The fixture's snapshot agents run every 5 minutes and
				// "Agent history clean up" every 10, so the oldest sessions
				// sit at the retention edge and can go between Sessions and
				// here (the loop takes ~15 s) — read last, newest first.
				t.Logf("SessionActions(%q, %d): session cleaned up by history retention while read", name, i)
				continue
			}
			if len(acts) == 0 || acts[0].Message == "" || acts[0].Time.IsZero() {
				t.Errorf("SessionActions(%q, %d) = %+v", name, i, acts)
				continue
			}
			// The newest action is the session's last (a merge session's
			// actions all carry its end time).
			if !acts[0].Time.Equal(s.End) {
				t.Errorf("SessionActions(%q, %d) read another session: newest action %v, want %v", name, i, acts[0].Time, s.End)
			}
			if a.Kind != ReplMergeAgent && acts[len(acts)-1].Time.After(s.Start) {
				t.Logf("SessionActions(%q, %d): opening row cleaned up, read from %v", name, i, acts[len(acts)-1].Time)
			}
		}
	}
	if a := byName[tsub.DistributionAgent]; a != nil &&
		(a.SubscriberDB != replFixtureSubDB || a.Subscriber == "" || a.Publication != replFixtureTranPub) {
		t.Errorf("distribution agent = %+v", a)
	}
	if a := byName[msub.MergeAgent]; a != nil && a.SubscriberDB != replFixtureSubDB {
		t.Errorf("merge agent SubscriberDB = %q, want %q", a.SubscriberDB, replFixtureSubDB)
	}
	if a := byName[tran.LogReaderAgent]; a != nil && (a.Publication != "" || a.LatencyMs == nil) {
		t.Errorf("log reader = %+v, want no publication and a latency", a)
	}

	// No error has id 0.
	if errs, err := dd.Errors(ctx, 0); err != nil || len(errs) != 0 {
		t.Errorf("Errors(0) = %+v, %v", errs, err)
	}
}

// sessionStillListed reports whether a's history still has session s, read
// afresh: false means history cleanup removed it after Sessions listed it.
func sessionStillListed(t *testing.T, a *ReplicationAgent, s ReplAgentSession) bool {
	t.Helper()
	sess, err := a.Sessions(t.Context(), 0, AllReplSessions)
	if err != nil {
		t.Fatalf("Sessions(%q) re-read: %v", a.Name, err)
	}
	return slices.ContainsFunc(sess, func(x ReplAgentSession) bool { return x.Start.Equal(s.Start) })
}

// TestLiveReplicationMonitorErrors reads the detail behind every error a
// failed session names. It needs an agent to have failed; drive one
// by renaming a subscriber table and running its Distribution Agent.
func TestLiveReplicationMonitorErrors(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()
	liveReplicationFixture(t, db, ctx)
	srv := liveServer(t, db, ctx)
	dd := fixtureDistribution(t, srv)

	agents, err := dd.Agents(ctx)
	if err != nil {
		t.Fatalf("Agents: %v", err)
	}
	found := 0
	for _, a := range agents {
		sess, err := a.Sessions(ctx, 0, FailedReplSessions)
		if err != nil {
			t.Fatalf("Sessions(%q, errors only): %v", a.Name, err)
		}
		for _, s := range sess {
			if s.Status != ReplFailed {
				t.Errorf("errors-only session of %q has status %v", a.Name, s.Status)
			}
			acts, err := a.SessionActions(ctx, s)
			if err != nil {
				t.Fatalf("SessionActions(%q): %v", a.Name, err)
			}
			for _, act := range acts {
				if act.ErrorID == 0 {
					continue
				}
				errs, err := dd.Errors(ctx, act.ErrorID)
				if err != nil {
					t.Fatalf("Errors(%d): %v", act.ErrorID, err)
				}
				for _, e := range errs {
					if e.Text == "" || e.Time.IsZero() {
						t.Errorf("Errors(%d) row = %+v", act.ErrorID, e)
					}
					t.Logf("%s error %d: [%s] %s: %s (seqno %s, cmd %d)", a.Name, act.ErrorID, e.Code, e.SourceName, e.Text, e.XactSeqno, e.CommandID)
				}
				found += len(errs)
			}
		}
	}
	if found == 0 {
		t.Skip("no agent history carries an error: inject one to exercise Errors")
	}
	t.Logf("%d error rows read", found)
}

// A login that is not sysadmin can monitor only as db_owner or replmonitor
// in the distribution database; without a user there it is told no, not an
// error.
func TestLiveReplicationMonitorAccess(t *testing.T) {
	db, ctx, done := liveDB(t)
	t.Cleanup(done) // registered first, so it runs after the drops below
	liveReplicationFixture(t, db, ctx)

	const login, pass = "gosmo_repl_monitor_probe", "Pr0be!pass-9172"
	if _, err := db.ExecContext(ctx, "CREATE LOGIN "+QuoteName(login)+" WITH PASSWORD = N'"+pass+"', CHECK_POLICY = OFF"); err != nil {
		t.Fatalf("create login: %v", err)
	}
	t.Cleanup(func() {
		if _, err := db.ExecContext(ctx, "USE distribution; DROP USER IF EXISTS "+QuoteName(login)); err != nil {
			t.Errorf("drop user: %v", err)
		}
		liveDropLogin(t, db, login)
	})

	other := liveOpenAs(t, login, pass)
	t.Cleanup(func() { other.Close() })
	srv, err := NewServer(ctx, other)
	if err != nil {
		t.Fatalf("connect as %s: %v", login, err)
	}
	dd := srv.DistributionDatabaseRef("distribution")

	if ok, err := dd.CanMonitor(ctx); err != nil || ok {
		t.Errorf("CanMonitor with no user = %v, %v; want false", ok, err)
	}
	if _, err := db.ExecContext(ctx, "USE distribution; CREATE USER "+QuoteName(login)+"; ALTER ROLE replmonitor ADD MEMBER "+QuoteName(login)); err != nil {
		t.Fatalf("add to replmonitor: %v", err)
	}
	if ok, err := dd.CanMonitor(ctx); err != nil || !ok {
		t.Errorf("CanMonitor as replmonitor = %v, %v; want true", ok, err)
	}
	// msdb's distributor tables are sysadmin's alone: ReplicationInfo
	// skips them rather than failing, and still names the distribution
	// database.
	info, err := srv.ReplicationInfo(ctx)
	if err != nil {
		t.Fatalf("ReplicationInfo as replmonitor: %v", err)
	}
	if !info.IsDistributor || !info.DistributorDetailsHidden || len(info.DistributionDatabases) != 0 ||
		!slices.ContainsFunc(info.Databases, func(d ReplicationDatabase) bool { return d.Name == "distribution" && d.Distribution }) {
		t.Errorf("ReplicationInfo as replmonitor = %+v", info)
	}
	if !info.IsPublisher {
		t.Error("IsPublisher false with MSdistpublishers hidden; want it from the published databases")
	}
	if _, err := dd.MonitorPublications(ctx); err != nil {
		t.Errorf("MonitorPublications as replmonitor: %v", err)
	}
	if _, err := dd.Agents(ctx); err != nil {
		t.Errorf("Agents as replmonitor: %v", err)
	}
}

// Two publishers on one distributor: each publication names only its own
// publisher's agents. The fixture has one publisher, so this needs a
// distributor serving two, with a database of the same name published by both
// (gossms docs/replication-fix-plan.md § Verification), and skips elsewhere.
func TestLiveReplicationMonitorTwoPublishers(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()
	srv := liveServer(t, db, ctx)
	info, err := srv.ReplicationInfo(ctx)
	if err != nil {
		t.Fatalf("ReplicationInfo: %v", err)
	}
	publishers := map[string]bool{}
	for i := range info.DistributionDatabases {
		dd := &info.DistributionDatabases[i]
		pubs, err := dd.MonitorPublications(ctx)
		if err != nil {
			t.Fatalf("MonitorPublications: %v", err)
		}
		subs, err := dd.MonitorSubscriptions(ctx)
		if err != nil {
			t.Fatalf("MonitorSubscriptions: %v", err)
		}
		for _, p := range pubs {
			publishers[strings.ToUpper(p.Publisher)] = true
			t.Logf("%s %s.%s: %d subscriptions, %q, %q", p.Publisher, p.PublisherDB, p.Publication,
				p.SubscriptionCount, p.SnapshotAgent, p.LogReaderAgent)
			for _, agent := range []string{p.SnapshotAgent, p.LogReaderAgent} {
				if agent != "" && !strings.HasPrefix(strings.ToUpper(agent), strings.ToUpper(p.Publisher)+"-") {
					t.Errorf("%s's %s.%s names %q, another publisher's agent", p.Publisher, p.PublisherDB, p.Publication, agent)
				}
			}
			own := 0
			for _, s := range subs {
				if strings.EqualFold(s.Publisher, p.Publisher) && strings.EqualFold(s.PublisherDB, p.PublisherDB) &&
					strings.EqualFold(s.Publication, p.Publication) {
					own++
				}
			}
			if own != p.SubscriptionCount {
				t.Errorf("%s's %s.%s: SubscriptionCount %d, %d listed", p.Publisher, p.PublisherDB, p.Publication, p.SubscriptionCount, own)
			}
		}
	}
	if len(publishers) < 2 {
		t.Skip("needs a distributor serving two publishers")
	}
}

// Every merge subscription's expiration against its publication's retention:
// last synchronization plus the retention in its own unit. It reads whatever
// merge publications the distributor has, and skips with none.
func TestLiveReplicationMonitorMergeExpiration(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()
	srv := liveServer(t, db, ctx)
	info, err := srv.ReplicationInfo(ctx)
	if err != nil {
		t.Fatalf("ReplicationInfo: %v", err)
	}
	checked := 0
	for i := range info.DistributionDatabases {
		dd := &info.DistributionDatabases[i]
		pubs, err := dd.MonitorPublications(ctx)
		if err != nil {
			t.Fatalf("MonitorPublications: %v", err)
		}
		subs, err := dd.MonitorSubscriptions(ctx)
		if err != nil {
			t.Fatalf("MonitorSubscriptions: %v", err)
		}
		var now time.Time
		if err := db.QueryRowContext(ctx, `SELECT GETDATE()`).Scan(&now); err != nil {
			t.Fatal(err)
		}
		for _, s := range subs {
			if s.PublicationType != PublicationMerge || s.LastDistSync.IsZero() {
				continue
			}
			i := slices.IndexFunc(pubs, func(p MonitorPublication) bool {
				return p.Publisher == s.Publisher && p.PublisherDB == s.PublisherDB && p.Publication == s.Publication
			})
			if i < 0 {
				t.Errorf("subscription to unlisted publication %s", s.Publication)
				continue
			}
			p := pubs[i]
			checked++
			if p.Retention == 0 {
				if s.TimeToExpiration != nil {
					t.Errorf("%s never expires, TimeToExpiration = %d", p.Publication, *s.TimeToExpiration)
				}
				continue
			}
			var end time.Time
			switch p.RetentionUnit {
			case "day":
				end = s.LastDistSync.AddDate(0, 0, p.Retention)
			case "week":
				end = s.LastDistSync.AddDate(0, 0, 7*p.Retention)
			case "month":
				end = s.LastDistSync.AddDate(0, p.Retention, 0)
			case "year":
				end = s.LastDistSync.AddDate(p.Retention, 0, 0)
			default:
				t.Errorf("%s: RetentionUnit %q", p.Publication, p.RetentionUnit)
				continue
			}
			want := int(end.Sub(now).Hours())
			if s.TimeToExpiration == nil || *s.TimeToExpiration < want-1 || *s.TimeToExpiration > want+1 {
				t.Errorf("%s (%d %s): TimeToExpiration = %v, want about %d", p.Publication, p.Retention, p.RetentionUnit, s.TimeToExpiration, want)
				continue
			}
			t.Logf("%s (%d %s): %d h", p.Publication, p.Retention, p.RetentionUnit, *s.TimeToExpiration)
		}
	}
	if checked == 0 {
		t.Skip("needs a synchronized merge subscription")
	}
}
