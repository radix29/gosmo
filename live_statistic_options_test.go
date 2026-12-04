//go:build livedb

package gosmo

import (
	"strings"
	"testing"
)

// B1 (2026-12-04): a statistic's AUTO_DROP and persisted sample were never
// read or scripted, so a replayed statistic blocked ALTER TABLE … ALTER
// COLUMN (Msg 5074/4922) and later automatic updates went back to the default
// sample. Create each, script it, drop it, replay the script, and compare
// what the catalog says; then the ALTER COLUMN the replayed AUTO_DROP
// statistic must not block. Options the instance lacks are skipped, and on
// such an instance CreateStatistic must refuse them.
func TestLiveStatisticOptionsRoundTrip(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()

	d, drop := liveScratchDB(t, db, ctx, "gosmo_statopts")
	defer drop()
	liveExecIn(t, d, ctx,
		`CREATE TABLE dbo.t (a int NOT NULL, b int NULL, c int NULL)`,
		`INSERT INTO dbo.t (a, b, c) SELECT TOP (5000) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)), 1, 2 FROM sys.all_columns x CROSS JOIN sys.all_columns y`,
	)
	tbl, err := d.TableByName(ctx, "dbo", "t")
	if err != nil {
		t.Fatalf("TableByName: %v", err)
	}
	info := d.server.Info()
	autoDrop, persist := info.SupportsStatisticsAutoDrop(), info.SupportsPersistSamplePercent()
	t.Logf("%s: AUTO_DROP %v, PERSIST_SAMPLE_PERCENT %v", info.ProductVersion, autoDrop, persist)

	if !autoDrop {
		if _, err := tbl.CreateStatistic(ctx, CreateStatisticRequest{Name: "s_x", Columns: []string{"b"}, AutoDrop: true}); !strings.Contains(errString(err), "AUTO_DROP") {
			t.Errorf("CreateStatistic(AutoDrop) on %s = %v, want a version refusal", info.ProductVersion, err)
		}
	}
	if !persist {
		if _, err := tbl.CreateStatistic(ctx, CreateStatisticRequest{Name: "s_x", Columns: []string{"a"}, FullScan: true, PersistSamplePercent: true}); !strings.Contains(errString(err), "PERSIST_SAMPLE_PERCENT") {
			t.Errorf("CreateStatistic(PersistSamplePercent) on %s = %v, want a version refusal", info.ProductVersion, err)
		}
	}

	type want struct {
		name      string
		autoDrop  bool
		persisted float64 // 0: none; <0: fractional, any
	}
	var wants []want
	if autoDrop {
		if _, err := tbl.CreateStatistic(ctx, CreateStatisticRequest{Name: "s_auto", Columns: []string{"b"}, AutoDrop: true}); err != nil {
			t.Fatalf("CreateStatistic s_auto: %v", err)
		}
		wants = append(wants, want{"s_auto", true, 0})
	}
	if persist {
		if _, err := tbl.CreateStatistic(ctx, CreateStatisticRequest{Name: "s_pers", Columns: []string{"a"}, SamplePercent: 50, PersistSamplePercent: true}); err != nil {
			t.Fatalf("CreateStatistic s_pers: %v", err)
		}
		if _, err := tbl.CreateStatistic(ctx, CreateStatisticRequest{Name: "s_full", Columns: []string{"a", "c"}, FullScan: true, PersistSamplePercent: true}); err != nil {
			t.Fatalf("CreateStatistic s_full: %v", err)
		}
		liveExecIn(t, d, ctx, `CREATE STATISTICS s_frac ON dbo.t (c) WITH SAMPLE 1234 ROWS, PERSIST_SAMPLE_PERCENT = ON`)
		wants = append(wants, want{"s_pers", false, 50}, want{"s_full", false, 100}, want{"s_frac", false, -1})
	}
	if len(wants) == 0 {
		t.Skipf("%s has neither option", info.ProductVersion)
	}

	sc := NewScripter(d, DefaultScriptOptions())
	scripts := map[string]string{}
	for _, w := range wants {
		st, err := tbl.StatisticByName(ctx, w.name)
		if err != nil {
			t.Fatalf("StatisticByName %s: %v", w.name, err)
		}
		if st.AutoDrop != w.autoDrop {
			t.Errorf("%s: AutoDrop = %v, want %v", w.name, st.AutoDrop, w.autoDrop)
		}
		switch {
		case w.persisted < 0:
			if st.PersistedSamplePercent <= 0 || st.PersistedSamplePercent == float64(int(st.PersistedSamplePercent)) {
				t.Errorf("%s: PersistedSamplePercent = %v, want a fractional percent", w.name, st.PersistedSamplePercent)
			}
		case st.PersistedSamplePercent != w.persisted:
			t.Errorf("%s: PersistedSamplePercent = %v, want %v", w.name, st.PersistedSamplePercent, w.persisted)
		}
		script, err := sc.ScriptStatistic(ctx, "dbo", "t", w.name)
		if err != nil {
			t.Fatalf("ScriptStatistic %s: %v", w.name, err)
		}
		t.Logf("%s:\n%s", w.name, script)
		scripts[w.name] = script
	}

	// The table script carries the same options (ScriptOptions.Statistics).
	tableScript, err := sc.ScriptTable(ctx, "dbo", "t")
	if err != nil {
		t.Fatalf("ScriptTable: %v", err)
	}
	if autoDrop && !strings.Contains(tableScript, "AUTO_DROP = ON") {
		t.Errorf("table script lost AUTO_DROP:\n%s", tableScript)
	}
	if persist && (strings.Count(tableScript, "PERSIST_SAMPLE_PERCENT = ON;\nGO") != 3 ||
		strings.Count(tableScript, "is loaded, run: UPDATE STATISTICS") != 3) {
		t.Errorf("table script does not persist three samples, each with its post-load UPDATE:\n%s", tableScript)
	}

	for _, w := range wants {
		liveExecIn(t, d, ctx, "DROP STATISTICS dbo.t."+QuoteName(w.name))
		for batch := range strings.SplitSeq(scripts[w.name], "\nGO\n") {
			if strings.TrimSpace(batch) != "" {
				liveExecIn(t, d, ctx, batch)
			}
		}
		st, err := tbl.StatisticByName(ctx, w.name)
		if err != nil {
			t.Fatalf("replayed %s: %v", w.name, err)
		}
		if st.AutoDrop != w.autoDrop {
			t.Errorf("replayed %s: AutoDrop = %v, want %v", w.name, st.AutoDrop, w.autoDrop)
		}
		want := w.persisted
		if want < 0 {
			want = 25 // 1234 of 5000 rows is 24.68, rounded up
		}
		if st.PersistedSamplePercent != want {
			t.Errorf("replayed %s: PersistedSamplePercent = %v, want %v", w.name, st.PersistedSamplePercent, want)
		}
	}
	if autoDrop {
		liveExecIn(t, d, ctx, `ALTER TABLE dbo.t ALTER COLUMN b bigint NULL`)
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
