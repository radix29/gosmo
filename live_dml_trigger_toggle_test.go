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

// DropOn and RenameOn act on a trigger on the expected parent, and leave one recreated on another object as it was:
// name, state and parent.
func TestLiveDMLTriggerDropRenameOn(t *testing.T) {
	pool, ctx, done := liveDB(t)
	t.Cleanup(done)
	d, dropDB := liveScratchDB(t, pool, ctx, "gosmo_trigger_drop_rename_on")
	t.Cleanup(dropDB)
	const schema, name, renamed = "Sales.Archive", "tr]'x", "new]'name"
	liveExecIn(t, d, ctx,
		"CREATE SCHEMA [Sales.Archive]",
		"CREATE TABLE [Sales.Archive].[o'brien] (id int)",
		"CREATE TABLE [Sales.Archive].[other] (id int)",
		"CREATE VIEW [Sales.Archive].[v] AS SELECT id FROM [Sales.Archive].[other]")
	create := func(parent, timing string) {
		t.Helper()
		liveExecIn(t, d, ctx, "CREATE TRIGGER "+qualifiedName(schema, name)+
			" ON "+qualifiedName(schema, parent)+" "+timing+" INSERT AS RETURN;")
	}
	gone := func(n string) {
		t.Helper()
		if _, err := d.TriggerByName(ctx, schema, n); !errors.Is(err, ErrNotFound) {
			t.Errorf("trigger %s: err = %v, want ErrNotFound", n, err)
		}
	}
	for _, owner := range []struct{ name, timing string }{{"o'brien", "AFTER"}, {"v", "INSTEAD OF"}} {
		t.Run(owner.name, func(t *testing.T) {
			create(owner.name, owner.timing)
			tr := d.TriggerRef(schema, name)

			for what, err := range map[string]error{
				"DropOn":         tr.DropOn(ctx, "other"),
				"RenameOn":       tr.RenameOn(ctx, "other", renamed),
				"DropOn gone":    tr.DropOn(ctx, "no such table"),
				"RenameOn gone":  tr.RenameOn(ctx, "no such table", renamed),
				"DropOn in tx":   d.Server().InTransaction(ctx, func(ctx context.Context) error { return tr.DropOn(ctx, "other") }),
				"RenameOn in tx": d.Server().InTransaction(ctx, func(ctx context.Context) error { return tr.RenameOn(ctx, "other", renamed) }),
			} {
				if err == nil {
					t.Errorf("%s accepted a parent the trigger is not on", what)
				}
			}
			if read, err := d.TriggerByName(ctx, schema, name); err != nil || !read.IsEnabled || read.TableName != owner.name || tr.Name != name {
				t.Fatalf("trigger changed after refusals: read=%+v handle=%+v err=%v", read, tr, err)
			}

			if err := tr.RenameOn(ctx, owner.name, renamed); err != nil {
				t.Fatal(err)
			}
			gone(name)
			if read, err := d.TriggerByName(ctx, schema, renamed); err != nil || !read.IsEnabled || tr.Name != renamed {
				t.Fatalf("after RenameOn: read=%+v handle=%+v err=%v", read, tr, err)
			}
			if err := tr.DropOn(ctx, owner.name); err != nil {
				t.Fatal(err)
			}
			gone(renamed)

			// The captured script does the same.
			create(owner.name, owner.timing)
			scriptCtx, script := WithScript(ctx)
			ref := d.TriggerRef(schema, name)
			if err := errors.Join(ref.RenameOn(scriptCtx, owner.name, renamed),
				d.TriggerRef(schema, renamed).DropOn(scriptCtx, owner.name)); err != nil {
				t.Fatal(err)
			}
			for _, e := range script.Entries() {
				liveExecIn(t, d, ctx, e.SQL)
			}
			gone(name)
			gone(renamed)
		})
	}
}

// The parent cannot change between DropOn's check and its drop: DISABLE
// TRIGGER holds the trigger until the transaction ends.
func TestLiveDMLTriggerDisableHoldsTheTrigger(t *testing.T) {
	pool, ctx, done := liveDB(t)
	t.Cleanup(done)
	d, dropDB := liveScratchDB(t, pool, ctx, "gosmo_trigger_lock")
	t.Cleanup(dropDB)
	liveExecIn(t, d, ctx, "CREATE TABLE dbo.t (id int)")
	liveExecIn(t, d, ctx, "CREATE TRIGGER dbo.tr ON dbo.t AFTER INSERT AS RETURN;")
	var other error
	if err := d.Server().InTransaction(ctx, func(txCtx context.Context) error {
		if _, err := d.exec(txCtx, "DISABLE TRIGGER dbo.tr ON dbo.t"); err != nil {
			return err
		}
		_, other = d.exec(ctx, "SET LOCK_TIMEOUT 500; DROP TRIGGER dbo.tr")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if other == nil || !strings.Contains(other.Error(), "Lock request time out") {
		t.Errorf("a concurrent drop: err = %v, want a lock timeout", other)
	}
}

// SQL Server refuses to drop or rename a natively compiled trigger inside a
// transaction, so DropOn and RenameOn run those outside one.
func TestLiveDMLTriggerDropRenameOnNative(t *testing.T) {
	pool, ctx, done := liveDB(t)
	t.Cleanup(done)
	srv, err := NewServer(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if srv.Info().IsAzure() {
		t.Skip("adds a memory-optimized filegroup")
	}
	const n = "gosmo_trigger_native"
	d, dropDB := liveScratchDB(t, pool, ctx, n)
	t.Cleanup(dropDB)
	liveExecMemoryOptimized(t, d, ctx,
		"ALTER DATABASE ["+n+"] ADD FILEGROUP mo CONTAINS MEMORY_OPTIMIZED_DATA",
		`DECLARE @s nvarchar(max) = N'ALTER DATABASE [`+n+`] ADD FILE (NAME = mo, FILENAME = ''' +
CAST(SERVERPROPERTY('InstanceDefaultDataPath') AS nvarchar(400)) + N'`+n+`_mo'') TO FILEGROUP mo'; EXEC (@s)`,
		"CREATE TABLE dbo.m (id int NOT NULL PRIMARY KEY NONCLUSTERED) WITH (MEMORY_OPTIMIZED = ON, DURABILITY = SCHEMA_ONLY)",
		"CREATE TABLE dbo.other (id int)",
		`CREATE TRIGGER dbo.tr ON dbo.m WITH NATIVE_COMPILATION, SCHEMABINDING AFTER INSERT AS
BEGIN ATOMIC WITH (TRANSACTION ISOLATION LEVEL = SNAPSHOT, LANGUAGE = N'us_english') DECLARE @i int = 1 END`)
	tr := d.TriggerRef("dbo", "tr")
	if tr.DropOn(ctx, "other") == nil || tr.RenameOn(ctx, "other", "tr2") == nil {
		t.Error("a parent the trigger is not on was accepted")
	}
	if read, err := d.TriggerByName(ctx, "dbo", "tr"); err != nil || !read.IsEnabled {
		t.Fatalf("trigger changed after refusals: %+v, %v", read, err)
	}
	// 2016 renames no natively compiled module, in a transaction or not.
	err = tr.RenameOn(ctx, "m", "tr2")
	if srv.Info().AtLeast(SQLServer2017) {
		if err != nil {
			t.Fatal(err)
		}
	} else if se, ok := AsSQLError(err); !ok || se.Number != 12320 {
		t.Fatalf("rename before 2017: %v, want Msg 12320", err)
	}
	if err := tr.DropOn(ctx, "m"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.TriggerByName(ctx, "dbo", tr.Name); !errors.Is(err, ErrNotFound) {
		t.Errorf("after DropOn: %v, want ErrNotFound", err)
	}
}
