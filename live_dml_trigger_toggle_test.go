//go:build livedb

// Live round trip of the DML trigger toggle (Trigger.SetEnabled): the
// statement names the parent, which a catalog-read Trigger carries and a
// TriggerRef looks up. It runs both on a table and on a view, in a schema
// other than dbo, and reads is_disabled back each time.
//
//	go test -tags livedb . -run TestLiveDMLTriggerToggle -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// Creates and drops its own throwaway database; touches nothing else.
package gosmo

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

const liveDMLTriggerToggleDB = "gossms_dml_trig_toggle_db"

func TestLiveDMLTriggerToggle(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()
	d, dropDB := liveScratchDB(t, db, ctx, liveDMLTriggerToggleDB)
	defer dropDB()

	liveExecIn(t, d, ctx,
		"CREATE SCHEMA [Sales.Archive]",
		"CREATE TABLE [Sales.Archive].[o'brien] (id int NOT NULL)",
		"CREATE VIEW [Sales.Archive].V AS SELECT id FROM [Sales.Archive].[o'brien]")
	liveExecIn(t, d, ctx,
		"CREATE TRIGGER [Sales.Archive].[tr]]T] ON [Sales.Archive].[o'brien] AFTER INSERT AS PRINT 'dml';")
	liveExecIn(t, d, ctx,
		"CREATE TRIGGER [Sales.Archive].tr_V ON [Sales.Archive].V INSTEAD OF INSERT AS PRINT 'view dml';")

	enabled := func(name string) bool {
		t.Helper()
		tr, err := d.TriggerByName(ctx, "Sales.Archive", name)
		if err != nil {
			t.Fatalf("TriggerByName %s: %v", name, err)
		}
		return tr.IsEnabled
	}

	// A catalog-read trigger on a table.
	tr, err := d.TriggerByName(ctx, "Sales.Archive", "tr]T")
	if err != nil {
		t.Fatalf("TriggerByName: %v", err)
	}
	if err := tr.SetEnabled(ctx, false); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if tr.IsEnabled || enabled("tr]T") {
		t.Error("table trigger still enabled after Disable")
	}
	if err := tr.SetEnabled(ctx, true); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if !tr.IsEnabled || !enabled("tr]T") {
		t.Error("table trigger still disabled after Enable")
	}

	// A handle on a view's trigger: the parent is looked up.
	ref := d.TriggerRef("Sales.Archive", "tr_V")
	if err := ref.SetEnabled(ctx, false); err != nil {
		t.Fatalf("TriggerRef SetEnabled(false): %v", err)
	}
	if enabled("tr_V") {
		t.Error("view trigger still enabled after SetEnabled(false)")
	}
	if err := ref.SetEnabled(ctx, true); err != nil {
		t.Fatalf("TriggerRef SetEnabled(true): %v", err)
	}
	if !enabled("tr_V") {
		t.Error("view trigger still disabled after SetEnabled(true)")
	}

	if err := d.TriggerRef("Sales.Archive", "gone").SetEnabled(ctx, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing trigger: err = %v, want ErrNotFound", err)
	}
}

func TestLiveDMLTriggerExpectedParent(t *testing.T) {
	pool, ctx, done := liveDB(t)
	t.Cleanup(done)
	srv, err := NewServer(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if srv.Info().IsAzure() {
		t.Skip("SQL Server-only expected-parent acceptance")
	}
	name := fmt.Sprintf("gosmo_trigger_parent_%d", time.Now().UnixNano())
	if _, err := pool.ExecContext(ctx, "CREATE DATABASE "+QuoteName(name)); err != nil {
		t.Fatal(err)
	}
	t.Logf("owned database: %s", name)
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := pool.ExecContext(cleanup, "ALTER DATABASE "+QuoteName(name)+
			" SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE "+QuoteName(name)); err != nil {
			t.Errorf("cleanup owned database %s: %v", name, err)
			return
		}
		var count int
		if err := pool.QueryRowContext(cleanup, "SELECT COUNT(*) FROM sys.databases WHERE name = @p1", name).Scan(&count); err != nil || count != 0 {
			t.Errorf("verify database cleanup: count=%d, err=%v", count, err)
		} else {
			t.Logf("verified owned database removed: %s", name)
		}
	})
	d := srv.DatabaseRef(name)
	liveExecIn(t, d, ctx,
		"CREATE SCHEMA [Sales.Archive]",
		"CREATE TABLE [Sales.Archive].[original] (id int)",
		"CREATE TABLE [Sales.Archive].[replacement] (id int)",
		"CREATE VIEW [Sales.Archive].[v] AS SELECT id FROM [Sales.Archive].[original]")
	for _, owner := range []struct {
		name, timing string
	}{{"original", "AFTER"}, {"v", "INSTEAD OF"}} {
		t.Run(owner.name, func(t *testing.T) {
			const schema, trigger = "Sales.Archive", "tr]parent"
			create := func(parent, timing string) {
				t.Helper()
				liveExecIn(t, d, ctx, "CREATE TRIGGER "+qualifiedName(schema, trigger)+
					" ON "+qualifiedName(schema, parent)+" "+timing+" INSERT AS RETURN;")
			}
			create(owner.name, owner.timing)
			tr := d.TriggerRef(schema, trigger)
			for _, enabled := range []bool{false, true} {
				if err := tr.SetEnabledOn(ctx, owner.name, enabled); err != nil {
					t.Fatal(err)
				}
				read, err := d.TriggerByName(ctx, schema, trigger)
				if err != nil || read.IsEnabled != enabled || tr.IsEnabled != enabled {
					t.Fatalf("valid parent toggle: read=%+v, handle=%+v, err=%v", read, tr, err)
				}
			}
			scriptCtx, script := WithScript(ctx)
			if err := tr.SetEnabledOn(scriptCtx, owner.name, false); err != nil {
				t.Fatal(err)
			}
			entries := script.Entries()
			if !tr.IsEnabled || len(entries) != 1 || entries[0].Database != name ||
				!strings.Contains(entries[0].SQL, "ON "+qualifiedName(schema, owner.name)) {
				t.Fatal("script changed receiver state or lost expected parent")
			}
			liveExecIn(t, d, ctx, entries[0].SQL)
			if read, err := d.TriggerByName(ctx, schema, trigger); err != nil || read.IsEnabled {
				t.Fatalf("script replay: read=%+v err=%v", read, err)
			}
			if err := tr.Drop(ctx); err != nil {
				t.Fatal(err)
			}
			create("replacement", "AFTER")
			for _, enabled := range []bool{false, true} {
				if err := tr.SetEnabledOn(ctx, "replacement", !enabled); err != nil {
					t.Fatal(err)
				}
				if err := tr.SetEnabledOn(ctx, owner.name, enabled); err == nil {
					t.Fatal("stale parent unexpectedly accepted")
				}
				read, err := d.TriggerByName(ctx, schema, trigger)
				if err != nil || read.TableName != "replacement" || read.IsEnabled != !enabled || tr.IsEnabled != !enabled {
					t.Fatalf("replacement changed after refusal: read=%+v handle=%+v err=%v", read, tr, err)
				}
			}
			if err := tr.Drop(ctx); err != nil {
				t.Fatal(err)
			}
		})
	}
}
