//go:build livedb

// Live verification that an indexed view's index and statistic script on their
// own, DROP And CREATE, and that the script replays with its extended property.
//
//	go test -tags livedb . -run TestLiveScriptViewIndex -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// Creates and drops its own throwaway database; touches nothing else.
package gosmo

import (
	"errors"
	"strings"
	"testing"
)

func TestLiveScriptViewIndex(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()
	d, drop := liveScratchDB(t, db, ctx, "gosmo_viewindex_live")
	defer drop()
	liveExecIn(t, d, ctx,
		`CREATE TABLE dbo.T (a int NOT NULL, b int)`,
		`CREATE VIEW dbo.V WITH SCHEMABINDING AS SELECT a, b FROM dbo.T`,
		`CREATE UNIQUE CLUSTERED INDEX cx ON dbo.V (a)`,
		`CREATE INDEX ix ON dbo.V (b DESC)`,
		`CREATE STATISTICS st ON dbo.V (b, a)`,
		`EXEC sp_addextendedproperty N'note', N'x', N'SCHEMA', N'dbo', N'VIEW', N'V', N'INDEX', N'ix'`,
	)
	opts := DefaultScriptOptions()
	opts.Verb = ScriptDropAndCreate
	opts.ExtendedProperties = true
	sc := NewScripter(d, opts)
	script := func() string {
		t.Helper()
		ix, err := sc.ScriptIndex(ctx, "dbo", "V", "ix")
		if err != nil {
			t.Fatal(err)
		}
		st, err := sc.ScriptStatistic(ctx, "dbo", "V", "st")
		if err != nil {
			t.Fatal(err)
		}
		return ix + st
	}
	before := script()
	for _, want := range []string{"ON [dbo].[V] ([b] DESC)", "CREATE STATISTICS [st] ON [dbo].[V] ([b], [a])", "N'VIEW'"} {
		if !strings.Contains(before, want) {
			t.Errorf("no %q in:\n%s", want, before)
		}
	}
	for _, batch := range strings.Split(before, "\nGO\n") {
		if strings.TrimSpace(batch) != "" {
			liveExecIn(t, d, ctx, batch)
		}
	}
	if after := script(); after != before {
		t.Errorf("after the replay:\n%s\nwant:\n%s", after, before)
	}
	if _, err := sc.ScriptIndex(ctx, "dbo", "nope", "ix"); !errors.Is(err, ErrNotFound) {
		t.Errorf("no such table or view: %v, want ErrNotFound", err)
	}
}
