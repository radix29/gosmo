//go:build livedb

// Live verification of the by-name finders added alongside the bulk
// listings, in two batches: PartitionFunctionByName,
// PartitionSchemeByName, SecurityPolicyByName,
// ColumnMasterKeyByName and ColumnEncryptionKeyByName, then
// SchemaByName, IndexByName, StatisticByName,
// ForeignKeyByName and Table.ChangeTracking.
//
// Only the server can say whether these queries run at all, and whether each
// returns the same object its listing does — the point of adding them was to
// replace a scan of the listing, so any drift between the two is the bug.
//
//	go test -tags livedb . -run TestLiveByName -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// Creates and drops its own throwaway database; touches nothing else.
package gosmo

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
)

// liveScratchDB creates a throwaway database and returns a *Database for it
// plus a dropper.
//
// NewServer, not &Server{db: db}: a hand-built Server has no info, and
// serverMajorVersion's "0 means newest" convention then makes every version
// gate answer as though the instance were the newest one. A live test against
// SQL Server 2017 would sail past a 2019-only refusal and fail at the server
// instead of exercising the gate — which is the whole point of running it
// there.
func liveScratchDB(t *testing.T, db *sql.DB, ctx context.Context, name string) (*Database, func()) {
	t.Helper()
	if _, err := db.ExecContext(ctx, "IF DB_ID('"+name+"') IS NOT NULL ALTER DATABASE ["+name+"] SET SINGLE_USER WITH ROLLBACK IMMEDIATE"); err != nil {
		t.Fatalf("pre-drop prep %s: %v", name, err)
	}
	if _, err := db.ExecContext(ctx, "IF DB_ID('"+name+"') IS NOT NULL DROP DATABASE ["+name+"]"); err != nil {
		t.Fatalf("pre-drop %s: %v", name, err)
	}
	if _, err := db.ExecContext(ctx, "CREATE DATABASE ["+name+"]"); err != nil {
		t.Fatalf("create database %s: %v", name, err)
	}
	srv, err := NewServer(ctx, db)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	d, err := srv.DatabaseByName(ctx, name)
	if err != nil {
		t.Fatalf("DatabaseByName %s: %v", name, err)
	}
	return d, func() {
		c := context.Background()
		db.ExecContext(c, "ALTER DATABASE ["+name+"] SET SINGLE_USER WITH ROLLBACK IMMEDIATE")
		db.ExecContext(c, "DROP DATABASE ["+name+"]")
	}
}

func liveExecIn(t *testing.T, d *Database, ctx context.Context, stmts ...string) {
	t.Helper()
	for _, s := range stmts {
		if _, err := d.exec(ctx, s); err != nil {
			t.Fatalf("exec %.60q: %v", s, err)
		}
	}
}

func TestLiveByNameFindersMatchTheirListings(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()

	d, drop := liveScratchDB(t, db, ctx, "gosmo_byname_live")
	defer drop()

	liveExecIn(t, d, ctx,
		`CREATE PARTITION FUNCTION gosmo_pf (INT) AS RANGE RIGHT FOR VALUES (100, 200)`,
		`CREATE PARTITION SCHEME gosmo_ps AS PARTITION gosmo_pf ALL TO ([PRIMARY])`,
		`CREATE COLUMN MASTER KEY gosmo_cmk WITH (KEY_STORE_PROVIDER_NAME = 'MSSQL_CERTIFICATE_STORE', KEY_PATH = 'CurrentUser/My/DEADBEEF')`,
		`CREATE COLUMN ENCRYPTION KEY gosmo_cek WITH VALUES (COLUMN_MASTER_KEY = gosmo_cmk, ALGORITHM = 'RSA_OAEP', ENCRYPTED_VALUE = 0x0123456789ABCDEF)`,
		`CREATE SCHEMA rls`,
		`CREATE TABLE dbo.gosmo_rls_target (id INT NOT NULL, owner_name SYSNAME NOT NULL)`,
		`CREATE FUNCTION rls.gosmo_pred(@owner AS SYSNAME) RETURNS TABLE WITH SCHEMABINDING
		 AS RETURN SELECT 1 AS ok WHERE @owner = USER_NAME()`,
		`CREATE SECURITY POLICY rls.gosmo_policy
		 ADD FILTER PREDICATE rls.gosmo_pred(owner_name) ON dbo.gosmo_rls_target
		 WITH (STATE = ON)`,
	)

	t.Run("PartitionFunction", func(t *testing.T) {
		list, err := d.PartitionFunctions(ctx)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(list) != 1 {
			t.Fatalf("listing returned %d partition functions, want 1", len(list))
		}
		got, err := d.PartitionFunctionByName(ctx, "gosmo_pf")
		if err != nil {
			t.Fatalf("by name: %v", err)
		}
		want := list[0]
		if got.Name != want.Name || got.FunctionID != want.FunctionID ||
			got.BoundaryCount != want.BoundaryCount || got.InputType != want.InputType ||
			got.IsRight != want.IsRight {
			t.Errorf("by name = %+v, listing = %+v", got, want)
		}
		if len(got.Boundaries) != 2 || got.Boundaries[0] != "100" || got.Boundaries[1] != "200" {
			t.Errorf("boundaries = %v, want [100 200]", got.Boundaries)
		}
	})

	t.Run("PartitionScheme", func(t *testing.T) {
		list, err := d.PartitionSchemes(ctx)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(list) != 1 {
			t.Fatalf("listing returned %d partition schemes, want 1", len(list))
		}
		got, err := d.PartitionSchemeByName(ctx, "gosmo_ps")
		if err != nil {
			t.Fatalf("by name: %v", err)
		}
		want := list[0]
		if got.Name != want.Name || got.SchemeID != want.SchemeID || got.FunctionName != want.FunctionName {
			t.Errorf("by name = %+v, listing = %+v", got, want)
		}
		if len(got.FileGroups) != len(want.FileGroups) {
			t.Errorf("filegroups = %v, listing = %v", got.FileGroups, want.FileGroups)
		}
	})

	t.Run("ColumnMasterKey", func(t *testing.T) {
		list, err := d.ColumnMasterKeys(ctx)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(list) != 1 {
			t.Fatalf("listing returned %d column master keys, want 1", len(list))
		}
		got, err := d.ColumnMasterKeyByName(ctx, "gosmo_cmk")
		if err != nil {
			t.Fatalf("by name: %v", err)
		}
		want := list[0]
		if got.Name != want.Name || got.ID != want.ID ||
			got.KeyStoreProviderName != want.KeyStoreProviderName || got.KeyPath != want.KeyPath ||
			got.AllowEnclaveComputations != want.AllowEnclaveComputations {
			t.Errorf("by name = %+v, listing = %+v", got, want)
		}
	})

	t.Run("ColumnEncryptionKey", func(t *testing.T) {
		list, err := d.ColumnEncryptionKeys(ctx)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(list) != 1 {
			t.Fatalf("listing returned %d column encryption keys, want 1", len(list))
		}
		got, err := d.ColumnEncryptionKeyByName(ctx, "gosmo_cek")
		if err != nil {
			t.Fatalf("by name: %v", err)
		}
		want := list[0]
		if got.Name != want.Name || got.ID != want.ID ||
			got.MasterKeyName != want.MasterKeyName || got.EncryptionAlgorithm != want.EncryptionAlgorithm {
			t.Errorf("by name = %+v, listing = %+v", got, want)
		}
		// The encrypted values are the part nothing can regenerate, and the
		// fold that produces them is the only shared code here.
		if len(got.Values) != len(want.Values) {
			t.Fatalf("by name has %d values, listing has %d", len(got.Values), len(want.Values))
		}
		for i := range got.Values {
			if string(got.Values[i].EncryptedValue) != string(want.Values[i].EncryptedValue) {
				t.Errorf("value %d differs from the listing's", i)
			}
		}
	})

	t.Run("SecurityPolicy", func(t *testing.T) {
		list, err := d.SecurityPolicies(ctx)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(list) != 1 {
			t.Fatalf("listing returned %d security policies, want 1", len(list))
		}
		got, err := d.SecurityPolicyByName(ctx, "rls", "gosmo_policy")
		if err != nil {
			t.Fatalf("by name: %v", err)
		}
		want := list[0]
		if got.Name != want.Name || got.Schema != want.Schema || got.ObjectID != want.ObjectID ||
			got.IsEnabled != want.IsEnabled || got.IsSchemaBound != want.IsSchemaBound {
			t.Errorf("by name = %+v, listing = %+v", got, want)
		}
		// Predicates come from a second query, which the by-name path has to
		// run for itself — a policy loaded without them scripts as an empty
		// CREATE SECURITY POLICY.
		if len(got.Predicates) != 1 {
			t.Fatalf("by name loaded %d predicates, want 1", len(got.Predicates))
		}
		if got.Predicates[0].TargetTable != "gosmo_rls_target" || got.Predicates[0].PredicateType != "FILTER" {
			t.Errorf("predicate = %+v", got.Predicates[0])
		}
	})

	// Every finder answers a missing name with ErrNotFound, the way the
	// thirteen that predate them do — gossms branches on it.
	t.Run("NotFound", func(t *testing.T) {
		cases := map[string]func() error{
			"PartitionFunction": func() error {
				_, err := d.PartitionFunctionByName(ctx, "nope")
				return err
			},
			"PartitionScheme": func() error {
				_, err := d.PartitionSchemeByName(ctx, "nope")
				return err
			},
			"ColumnMasterKey": func() error {
				_, err := d.ColumnMasterKeyByName(ctx, "nope")
				return err
			},
			"ColumnEncryptionKey": func() error {
				_, err := d.ColumnEncryptionKeyByName(ctx, "nope")
				return err
			},
			"SecurityPolicy": func() error {
				_, err := d.SecurityPolicyByName(ctx, "rls", "nope")
				return err
			},
		}
		for name, call := range cases {
			err := call()
			if !errors.Is(err, ErrNotFound) {
				t.Errorf("%s missing name: err = %v, want ErrNotFound", name, err)
			}
		}
	})
}

// TestLiveSchemaAndTableChildFindersMatchTheirListings covers the second
// batch — the finders that replaced a fetch-the-whole-listing-then-compare
// in gossms's Schema, Index, Statistics, Foreign Key and Change Tracking
// property pages.
func TestLiveSchemaAndTableChildFindersMatchTheirListings(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()

	d, drop := liveScratchDB(t, db, ctx, "gosmo_byname_live2")
	defer drop()

	liveExecIn(t, d, ctx,
		`ALTER DATABASE [gosmo_byname_live2] SET CHANGE_TRACKING = ON (CHANGE_RETENTION = 2 DAYS, AUTO_CLEANUP = ON)`,
		`CREATE SCHEMA app`,
		`CREATE TABLE app.parent (id INT NOT NULL CONSTRAINT pk_parent PRIMARY KEY, code NVARCHAR(20) NOT NULL)`,
		`CREATE TABLE app.child (id INT NOT NULL PRIMARY KEY, parent_id INT NOT NULL, note NVARCHAR(50) NULL)`,
		`ALTER TABLE app.child ADD CONSTRAINT fk_child_parent FOREIGN KEY (parent_id)
		 REFERENCES app.parent (id) ON DELETE CASCADE`,
		`CREATE NONCLUSTERED INDEX ix_child_note ON app.child (parent_id DESC) INCLUDE (note)`,
		`CREATE STATISTICS st_child_note ON app.child (note)`,
		`ALTER TABLE app.child ENABLE CHANGE_TRACKING WITH (TRACK_COLUMNS_UPDATED = ON)`,
	)

	child, err := d.TableByName(ctx, "app", "child")
	if err != nil {
		t.Fatalf("TableByName app.child: %v", err)
	}

	t.Run("Schema", func(t *testing.T) {
		list, err := d.Schemas(ctx)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		var want *Schema
		for _, sc := range list {
			if sc.Name == "app" {
				want = sc
			}
		}
		if want == nil {
			t.Fatal("listing did not include schema app")
		}
		got, err := d.SchemaByName(ctx, "app")
		if err != nil {
			t.Fatalf("by name: %v", err)
		}
		if got.Name != want.Name || got.ID != want.ID || got.Owner != want.Owner {
			t.Errorf("by name = %+v, listing = %+v", got, want)
		}
	})

	t.Run("Index", func(t *testing.T) {
		list, err := child.Indexes(ctx)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		var want *Index
		for _, ix := range list {
			if ix.Name == "ix_child_note" {
				want = ix
			}
		}
		if want == nil {
			t.Fatal("listing did not include ix_child_note")
		}
		got, err := child.IndexByName(ctx, "ix_child_note")
		if err != nil {
			t.Fatalf("by name: %v", err)
		}
		if got.Name != want.Name || got.IndexID != want.IndexID || got.Type != want.Type ||
			got.IsUnique != want.IsUnique || got.IsPrimaryKey != want.IsPrimaryKey ||
			!slices.Equal(got.Partitions, want.Partitions) || got.FillFactor != want.FillFactor {
			t.Errorf("by name = %+v, listing = %+v", got, want)
		}
		// The columns come from the second query, which the by-name path
		// runs narrowed to one index_id — the narrowing is the part that can
		// silently return nothing, and an index scripted without its key
		// columns is not a CREATE INDEX at all.
		if len(got.KeyColumns) != 1 || got.KeyColumns[0].Name != "parent_id" || !got.KeyColumns[0].Descending {
			t.Errorf("key columns = %+v, want [parent_id DESC]", got.KeyColumns)
		}
		if len(got.IncludedColumns) != 1 || got.IncludedColumns[0].Name != "note" {
			t.Errorf("included columns = %+v, want [note]", got.IncludedColumns)
		}
	})

	t.Run("Statistic", func(t *testing.T) {
		list, err := child.Statistics(ctx)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		var want *Statistic
		for _, st := range list {
			if st.Name == "st_child_note" {
				want = st
			}
		}
		if want == nil {
			t.Fatal("listing did not include st_child_note")
		}
		got, err := child.StatisticByName(ctx, "st_child_note")
		if err != nil {
			t.Fatalf("by name: %v", err)
		}
		if got.Name != want.Name || got.StatID != want.StatID ||
			got.IsUserCreated != want.IsUserCreated || got.IsAutoCreated != want.IsAutoCreated ||
			got.HasFilter != want.HasFilter || got.NoRecompute != want.NoRecompute ||
			got.TotalRows != want.TotalRows || got.Steps != want.Steps {
			t.Errorf("by name = %+v, listing = %+v", got, want)
		}
	})

	t.Run("ForeignKey", func(t *testing.T) {
		list, err := child.ForeignKeys(ctx)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(list) != 1 {
			t.Fatalf("listing returned %d foreign keys, want 1", len(list))
		}
		got, err := child.ForeignKeyByName(ctx, "fk_child_parent")
		if err != nil {
			t.Fatalf("by name: %v", err)
		}
		want := list[0]
		if got.Name != want.Name || got.ReferencedSchema != want.ReferencedSchema ||
			got.ReferencedTable != want.ReferencedTable ||
			got.DeleteAction != want.DeleteAction || got.UpdateAction != want.UpdateAction ||
			got.IsDisabled != want.IsDisabled {
			t.Errorf("by name = %+v, listing = %+v", got, want)
		}
		// Both column lists are jsonList subqueries; an empty one scripts
		// a FOREIGN KEY with no columns.
		if len(got.Columns) != 1 || got.Columns[0] != "parent_id" {
			t.Errorf("columns = %v, want [parent_id]", got.Columns)
		}
		if len(got.ReferencedColumns) != 1 || got.ReferencedColumns[0] != "id" {
			t.Errorf("referenced columns = %v, want [id]", got.ReferencedColumns)
		}
	})

	t.Run("ReferencingForeignKeys", func(t *testing.T) {
		parent, err := d.TableByName(ctx, "app", "parent")
		if err != nil {
			t.Fatalf("parent: %v", err)
		}
		list, complete, err := parent.ReferencingForeignKeys(ctx)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if !complete {
			t.Error("a login that owns the database got an incomplete list")
		}
		if len(list) != 1 {
			t.Fatalf("listing returned %d foreign keys, want 1", len(list))
		}
		fk := list[0]
		if fk.Name != "fk_child_parent" || fk.Schema != "app" || fk.TableName != "child" ||
			fk.ReferencedSchema != "app" || fk.ReferencedTable != "parent" ||
			fk.DeleteAction != "CASCADE" || fk.UpdateAction != "NO_ACTION" || fk.IsDisabled {
			t.Errorf("referencing key = %+v", fk)
		}
		// The parent side is filled on the owning table's read too.
		own, err := child.ForeignKeyByName(ctx, "fk_child_parent")
		if err != nil {
			t.Fatalf("by name: %v", err)
		}
		if own.Schema != "app" || own.TableName != "child" {
			t.Errorf("own key's table = %s.%s, want app.child", own.Schema, own.TableName)
		}
		if refs, complete, err := child.ReferencingForeignKeys(ctx); err != nil || len(refs) != 0 || !complete {
			t.Errorf("child's referencing keys = %v, complete %v, %v; want none, complete", refs, complete, err)
		}
	})

	t.Run("TableChangeTracking", func(t *testing.T) {
		list, err := d.TableChangeTracking(ctx)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		byName := map[string]*TableChangeTracking{}
		for _, tct := range list {
			byName[tct.Schema+"."+tct.Name] = tct
		}
		for _, name := range []string{"child", "parent"} {
			want := byName["app."+name]
			if want == nil {
				t.Fatalf("listing did not include app.%s", name)
			}
			got, err := d.TableRef("app", name).ChangeTracking(ctx)
			if err != nil {
				t.Fatalf("by name app.%s: %v", name, err)
			}
			if *got != *want {
				t.Errorf("app.%s by name = %+v, listing = %+v", name, got, want)
			}
		}
		// parent has tracking off and must still come back — a table the
		// LEFT JOIN drops would read as "not found" and lose the page.
		if off := byName["app.parent"]; off.Enabled {
			t.Error("app.parent reports change tracking enabled; the test premise is wrong")
		}
		if on := byName["app.child"]; !on.Enabled || !on.TrackColumnsUpdated {
			t.Errorf("app.child = %+v, want enabled with columns tracked", on)
		}
	})

	t.Run("NotFound", func(t *testing.T) {
		cases := map[string]func() error{
			"Schema": func() error {
				_, err := d.SchemaByName(ctx, "nope")
				return err
			},
			"Index": func() error {
				_, err := child.IndexByName(ctx, "nope")
				return err
			},
			"Statistic": func() error {
				_, err := child.StatisticByName(ctx, "nope")
				return err
			},
			"ForeignKey": func() error {
				_, err := child.ForeignKeyByName(ctx, "nope")
				return err
			},
			"TableChangeTracking": func() error {
				_, err := d.TableRef("app", "nope").ChangeTracking(ctx)
				return err
			},
		}
		for name, call := range cases {
			err := call()
			if !errors.Is(err, ErrNotFound) {
				t.Errorf("%s missing name: err = %v, want ErrNotFound", name, err)
			}
		}
	})
}
