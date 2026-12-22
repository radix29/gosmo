package gosmo

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
)

func TestScriptTableStatisticsCancellationAfterScanIsNotSuccessful(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(map[bool]string{false: "healthy", true: "cancelled"}[cancelled], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				connector := &mappingCompletionConnector{match: "s.user_created = 1"}
				if cancelled {
					connector.cancel = cancel
				}
				pool := sql.OpenDB(connector)
				defer pool.Close()
				options := []driver.Value{
					false, "", "", int64(0), "", "TABLE", "", "", nil, "SQL_Latin1_General_CP1_CI_AS",
					"SCHEMA_AND_DATA", "", false, "", int64(0), false, "", "", nil,
					"", "", false, nil,
					"", "", "", "", nil, nil, "", "", "", "", "", "",
				}
				names := make([]string, len(options))
				for i := range names {
					names[i] = "option"
				}
				captured.reset(
					tableMetadataRow("dbo", "Contacts"),
					columnCompletionFixture(),
					cannedRow{match: "FROM   sys.tables AS t", cols: names, row: options},
					cannedRow{match: "i.index_id IN (0, 1)",
						cols: []string{"name", "partition_scheme", "default", "partition_column"},
						row:  []driver.Value{"PRIMARY", false, true, ""}},
					cannedRow{match: connector.match,
						cols: []string{"name", "filter", "definition", "no_recompute", "incremental",
							"auto_drop", "persisted_sample", "column", "object_id"},
						row: []driver.Value{"ST_Contacts_Email", false, "", false, false, false, nil, "Email", int64(1)}},
				)
				d := &Database{server: &Server{db: pool, info: &ServerInfo{VersionMajor: 16, EngineEdition: EngineExpress}}, Name: "testdb"}
				opts := DefaultScriptOptions()
				opts.ExtendedProperties = false
				script, err := NewScripter(d, opts).ScriptTable(ctx, "dbo", "Contacts")
				if !connector.scanned {
					t.Fatal("fixture did not scan the final statistic field")
				}
				if cancelled {
					if !errors.Is(err, context.Canceled) || script != "" {
						t.Fatalf("cancelled statistics presented as a successful script: script-present=%v err=%v", script != "", err)
					}
				} else if err != nil || !strings.Contains(script, "CREATE STATISTICS [ST_Contacts_Email] ON [dbo].[Contacts] ([Email])") {
					t.Fatalf("healthy user statistic lost: script-present=%v err=%v", script != "", err)
				}
			})
		})
	}
}

func TestBuildIndexScriptFabricConstraints(t *testing.T) {
	for _, fabric := range []bool{false, true} {
		for _, primary := range []bool{false, true} {
			idx := &Index{Name: "K", IsPrimaryKey: primary, IsUniqueConstraint: !primary,
				IsClustered: true, IsDisabled: true, KeyColumns: []IndexColumn{{Name: "ID"}}}
			got := buildIndexScript(idx, "[dbo].[T]", DataSpace{}, DefaultScriptOptions(), fabric)
			if strings.Contains(got, "NOT ENFORCED") != fabric {
				t.Errorf("fabric=%v primary=%v: incorrect constraint enforcement:\n%s", fabric, primary, got)
			}
			if strings.Contains(got, "ALTER INDEX") == fabric {
				t.Errorf("fabric=%v primary=%v: incorrect ALTER INDEX inclusion:\n%s", fabric, primary, got)
			}
			if fabric && (!strings.Contains(got, "NONCLUSTERED ([ID]) NOT ENFORCED;") || strings.Contains(got, "WITH (")) {
				t.Errorf("Fabric key has unsupported clustered or index options:\n%s", got)
			}
		}
	}
}

func TestViewIndexesOmitsAlterIndexOnFabric(t *testing.T) {
	idx := &Index{Name: "IX", Type: IndexTypeNonClustered, IsDisabled: true,
		KeyColumns: []IndexColumn{{Name: "ID"}}}
	for _, fabric := range []bool{false, true} {
		got := viewIndexes([]*Index{idx}, nil, "[dbo].[V]", DefaultScriptOptions(), fabric)
		if strings.Contains(got, "ALTER INDEX") == fabric {
			t.Errorf("fabric=%v: incorrect ALTER INDEX inclusion:\n%s", fabric, got)
		}
	}
}

func TestScriptTableForeignKeyFabricNotEnforced(t *testing.T) {
	for _, fabric := range []bool{false, true} {
		d := captureDatabase(t)
		d.server.fabricDW = fabric
		sc := NewScripter(d, DefaultScriptOptions())
		fk := &ForeignKey{Name: "FK", Columns: []string{"ID"}, ReferencedSchema: "dbo",
			ReferencedTable: "Parent", ReferencedColumns: []string{"ID"},
			IsDisabled: true, IsNotTrusted: true, IsNotForReplication: true, DeleteAction: "CASCADE"}
		got, err := sc.scriptTableForeignKey(context.Background(), &Table{db: d, Schema: "dbo", Name: "T"}, fk)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(got, "REFERENCES [dbo].[Parent] ([ID]) NOT ENFORCED;") != fabric {
			t.Errorf("fabric=%v: incorrect foreign-key enforcement:\n%s", fabric, got)
		}
		for _, sqlServerOnly := range []string{"WITH NOCHECK", "NOCHECK CONSTRAINT", "NOT FOR REPLICATION", "ON DELETE CASCADE"} {
			if strings.Contains(got, sqlServerOnly) == fabric {
				t.Errorf("fabric=%v: incorrect inclusion of %q:\n%s", fabric, sqlServerOnly, got)
			}
		}
	}
}

func TestBuildIndexScriptConstraintBackedIndexIsAConstraint(t *testing.T) {
	opts := DefaultScriptOptions()
	pk := &Index{AllowRowLocks: true, AllowPageLocks: true, Name: "PK_T", IsPrimaryKey: true, IsUnique: true, IsClustered: true,
		KeyColumns: []IndexColumn{{Name: "id"}}}

	got := buildIndexScript(pk, "[dbo].[T]", DataSpace{}, opts, false)
	if !strings.Contains(got, "ADD CONSTRAINT [PK_T] PRIMARY KEY CLUSTERED ([id] ASC)") {
		t.Errorf("primary key not scripted as a constraint — CREATE INDEX cannot recreate one:\n%s", got)
	}
	if strings.Contains(got, "CREATE ") && strings.Contains(got, "INDEX [PK_T]") {
		t.Errorf("primary key scripted as CREATE INDEX:\n%s", got)
	}

	opts.Verb = ScriptDrop
	if got := buildIndexScript(pk, "[dbo].[T]", DataSpace{}, opts, false); !strings.Contains(got, "ALTER TABLE [dbo].[T] DROP CONSTRAINT IF EXISTS [PK_T]") {
		t.Errorf("dropping a key-backed index must drop the constraint:\n%s", got)
	}
}

func TestBuildIndexScriptOrdinaryIndex(t *testing.T) {
	idx := &Index{AllowRowLocks: true, AllowPageLocks: true, Name: "IX_T_a", Type: IndexTypeNonClustered, KeyColumns: []IndexColumn{{Name: "a"}}}
	opts := DefaultScriptOptions()

	got := buildIndexScript(idx, "[dbo].[T]", DataSpace{}, opts, false)
	if !strings.Contains(got, "CREATE NONCLUSTERED INDEX [IX_T_a]") {
		t.Errorf("index not scripted as CREATE INDEX:\n%s", got)
	}

	opts.Verb = ScriptDrop
	if got := buildIndexScript(idx, "[dbo].[T]", DataSpace{}, opts, false); !strings.Contains(got, "DROP INDEX IF EXISTS [IX_T_a] ON [dbo].[T]") {
		t.Errorf("index drop wrong:\n%s", got)
	}

	opts.Verb = ScriptDropAndCreate
	got = buildIndexScript(idx, "[dbo].[T]", DataSpace{}, opts, false)
	if drop, create := strings.Index(got, "DROP INDEX"), strings.Index(got, "CREATE NONCLUSTERED"); drop < 0 || create < 0 || drop > create {
		t.Errorf("DROP-and-CREATE out of order or incomplete:\n%s", got)
	}
}

func TestBuildCheckConstraintScriptKeepsADisabledConstraintDisabled(t *testing.T) {
	ck := &CheckConstraint{Name: "CK_T_a", Definition: "([a]>(0))", IsDisabled: true}
	got := buildCheckConstraintScript(ck, "[dbo].[T]", DefaultScriptOptions())

	if !strings.Contains(got, "WITH NOCHECK") {
		t.Errorf("a disabled constraint must be added WITH NOCHECK, or the script fails on rows it was disabled for:\n%s", got)
	}
	if !strings.Contains(got, "NOCHECK CONSTRAINT [CK_T_a]") {
		t.Errorf("a disabled constraint must be left disabled after it is added:\n%s", got)
	}

	enabled := &CheckConstraint{Name: "CK_T_a", Definition: "([a]>(0))"}
	got = buildCheckConstraintScript(enabled, "[dbo].[T]", DefaultScriptOptions())
	if strings.Contains(got, "NOCHECK") {
		t.Errorf("an enabled constraint must not be scripted with NOCHECK:\n%s", got)
	}
}

func TestBuildSequenceScriptStartsAfterTheLastUsedValue(t *testing.T) {
	// Three NEXT VALUE FORs on a sequence starting at 1 leave current_value
	// and last_used_value at 3. Starting the copy at 3 re-issues it — a
	// duplicate key on the first insert — and restarting at StartValue
	// re-issues all three.
	seq := &Sequence{Schema: "dbo", Name: "S", DataType: DataTypeBigInt,
		StartValue: "1", CurrentValue: "3", LastUsedValue: "3", Increment: "1", MinValue: "1", MaxValue: "9999"}
	got := buildSequenceScript(seq, DefaultScriptOptions())
	if !strings.Contains(got, "START WITH 4\n") {
		t.Errorf("sequence not scripted to start after its last used value:\n%s", got)
	}
	if !strings.Contains(got, "NO CYCLE") || !strings.Contains(got, "NO CACHE") {
		t.Errorf("non-cycling, non-cached sequence not scripted as such:\n%s", got)
	}

	seq.IsCached, seq.CacheSize, seq.IsCycling = true, 50, true
	got = buildSequenceScript(seq, DefaultScriptOptions())
	if !strings.Contains(got, "CACHE 50") || strings.Contains(got, "NO CYCLE") {
		t.Errorf("cached, cycling sequence not scripted as such:\n%s", got)
	}
}

func TestSequenceStartWith(t *testing.T) {
	const big38 = "99999999999999999999999999999999999999"
	for _, tc := range []struct {
		name          string
		seq           Sequence
		want          string
		wantExhausted bool
	}{
		{"never used starts at start_value",
			Sequence{StartValue: "5", CurrentValue: "5", Increment: "2", MinValue: "1", MaxValue: "100"}, "5", false},
		{"restarted starts at the restart value",
			Sequence{StartValue: "50", CurrentValue: "50", Increment: "1", MinValue: "1", MaxValue: "100"}, "50", false},
		{"used starts one increment on",
			Sequence{StartValue: "1", CurrentValue: "3", LastUsedValue: "3", Increment: "1", MinValue: "1", MaxValue: "100"}, "4", false},
		{"negative increment",
			Sequence{StartValue: "0", CurrentValue: "-10", LastUsedValue: "-10", Increment: "-5", MinValue: "-100", MaxValue: "0"}, "-15", false},
		{"past int64",
			Sequence{StartValue: "100000000000000000000", CurrentValue: "100000000000000000000", LastUsedValue: "100000000000000000000",
				Increment: "10", MinValue: "-" + big38, MaxValue: big38}, "100000000000000000010", false},
		{"cycling wraps to MINVALUE",
			Sequence{StartValue: "5", CurrentValue: "9", LastUsedValue: "9", Increment: "2", MinValue: "-7", MaxValue: "9", IsCycling: true}, "-7", false},
		{"cycling negative wraps to MAXVALUE",
			Sequence{StartValue: "5", CurrentValue: "1", LastUsedValue: "1", Increment: "-1", MinValue: "1", MaxValue: "9", IsCycling: true}, "9", false},
		{"non-cycling at the end is exhausted",
			Sequence{StartValue: "5", CurrentValue: "9", LastUsedValue: "9", Increment: "2", MinValue: "1", MaxValue: "9"}, "9", true},
		{"pre-2017 falls back to current_value",
			Sequence{StartValue: "1", CurrentValue: "3", Increment: "1", MinValue: "1", MaxValue: "100", noLastUsed: true}, "4", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, exhausted := sequenceStartWith(&tc.seq)
			if got != tc.want || exhausted != tc.wantExhausted {
				t.Errorf("sequenceStartWith = %s, %v; want %s, %v", got, exhausted, tc.want, tc.wantExhausted)
			}
		})
	}
}

func TestBuildSequenceScriptExhaustedSaysSo(t *testing.T) {
	seq := &Sequence{Schema: "dbo", Name: "S", DataType: DataTypeInt,
		StartValue: "1", CurrentValue: "9", LastUsedValue: "9", Increment: "1", MinValue: "1", MaxValue: "9"}
	got := buildSequenceScript(seq, DefaultScriptOptions())
	if !strings.Contains(got, "-- This sequence is exhausted") || !strings.Contains(got, "START WITH 9\n") {
		t.Errorf("exhausted sequence not flagged:\n%s", got)
	}
}

func TestBuildSequenceScriptCarriesDecimalPrecision(t *testing.T) {
	// The bare numeric type means numeric(18,0), so a numeric(12,0)
	// sequence came back wider than it went in.
	seq := &Sequence{Schema: "dbo", Name: "S", DataType: DataTypeNumeric, DataTypeSchema: "sys",
		Precision: 12, Scale: 0, StartValue: "1", CurrentValue: "1", Increment: "1",
		MinValue: "-999999999999", MaxValue: "999999999999"}
	got := buildSequenceScript(seq, DefaultScriptOptions())
	if !strings.Contains(got, "AS [numeric](12,0)\n") {
		t.Errorf("numeric precision not scripted:\n%s", got)
	}
	seq.DataType, seq.Precision = DataTypeInt, 10
	got = buildSequenceScript(seq, DefaultScriptOptions())
	if !strings.Contains(got, "AS [int]\n") {
		t.Errorf("int must not carry a precision:\n%s", got)
	}
}

func TestBuildSequenceScriptQualifiesAnAliasDataType(t *testing.T) {
	// A sequence over a user-defined alias type scripts the type's name
	// alone unless its schema is carried too — and an unqualified alias
	// resolves against whoever runs the script, not whoever owns it.
	seq := &Sequence{Schema: "dbo", Name: "S", DataType: "bigid", DataTypeSchema: "app",
		StartValue: "1", CurrentValue: "1", Increment: "1", MinValue: "1", MaxValue: "9999"}
	got := buildSequenceScript(seq, DefaultScriptOptions())
	if !strings.Contains(got, "AS [app].[bigid]") {
		t.Errorf("alias data type not schema-qualified:\n%s", got)
	}

	builtin := &Sequence{Schema: "dbo", Name: "S", DataType: DataTypeBigInt, DataTypeSchema: "sys",
		StartValue: "1", CurrentValue: "1", Increment: "1", MinValue: "1", MaxValue: "9999"}
	got = buildSequenceScript(builtin, DefaultScriptOptions())
	if !strings.Contains(got, "AS [bigint]") || strings.Contains(got, "[sys].[bigint]") {
		t.Errorf("built-in data type must stay unqualified:\n%s", got)
	}
}

func TestBuildSynonymScript(t *testing.T) {
	syn := &Synonym{Schema: "dbo", Name: "S", BaseObject: "[other].[dbo].[T]"}
	got := buildSynonymScript(syn, DefaultScriptOptions())
	if !strings.Contains(got, "CREATE SYNONYM [dbo].[S] FOR [other].[dbo].[T]") {
		t.Errorf("synonym script wrong:\n%s", got)
	}

	opts := DefaultScriptOptions()
	opts.Verb = ScriptDrop
	if got := buildSynonymScript(syn, opts); !strings.Contains(got, "DROP SYNONYM IF EXISTS [dbo].[S]") {
		t.Errorf("synonym drop wrong:\n%s", got)
	}
}

func TestBuildStatisticScriptKeepsFilterAndOptions(t *testing.T) {
	st := &Statistic{Name: "st_a", IsUserCreated: true, HasFilter: true, FilterDef: "([a]>(0))",
		NoRecompute: true, IsIncremental: true}
	opts := ScriptOptions{Verb: ScriptDropAndCreate}
	got, err := buildStatisticScript(st, []string{"a", "b"}, "[dbo].[T]", opts)
	if err != nil {
		t.Fatal(err)
	}
	want := "IF EXISTS (SELECT 1 FROM sys.stats WHERE name = N'st_a' AND object_id = OBJECT_ID(N'[dbo].[T]'))\n" +
		"    DROP STATISTICS [dbo].[T].[st_a];\nGO\n\n" +
		"CREATE STATISTICS [st_a] ON [dbo].[T] ([a], [b]) WHERE ([a]>(0)) WITH NORECOMPUTE, INCREMENTAL = ON;\nGO\n"
	if got != want {
		t.Errorf("buildStatisticScript =\n%s\nwant\n%s", got, want)
	}

	opts = ScriptOptions{Verb: ScriptDrop}
	got, err = buildStatisticScript(st, nil, "[dbo].[T]", opts)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "CREATE") {
		t.Errorf("DROP script carries a CREATE:\n%s", got)
	}
}

// A table script restates its user-created statistics after the
// constraints and before any index is disabled — a disabled clustered index
// takes the table offline and CREATE STATISTICS then fails. Under DROP AND
// CREATE the statistic carries no DROP of its own: DROP TABLE removed it.
func TestTableScriptRestatesUserStatistics(t *testing.T) {
	col := []*Column{{Name: "a", DataType: DataTypeInt}, {Name: "b", DataType: DataTypeInt}}
	cix := &Index{Name: "CIX", IsClustered: true, IsDisabled: true, Type: IndexTypeClustered,
		KeyColumns: []IndexColumn{{Name: "a"}}}
	p := tableScriptParts{cols: col, indexes: []*Index{cix},
		checks: []*CheckConstraint{{Name: "CK", Definition: "([a]>(0))"}},
		stats: []scriptedStatistic{
			{st: &Statistic{Name: "st1", IsUserCreated: true, NoRecompute: true}, cols: []string{"a", "b"}},
			{st: &Statistic{Name: "st2", IsUserCreated: true, HasFilter: true, FilterDef: "([b] IS NOT NULL)"}, cols: []string{"b"}},
			{st: &Statistic{Name: "st3", IsUserCreated: true, HasFilter: true}, cols: []string{"a"}},
		}}
	opts := DefaultScriptOptions()
	opts.Verb = ScriptDropAndCreate
	got := buildTableScript("dbo", "T", "d", p, opts)
	st1 := "IF NOT EXISTS (SELECT 1 FROM sys.stats WHERE name = N'st1' AND object_id = OBJECT_ID(N'[dbo].[T]'))\n" +
		"CREATE STATISTICS [st1] ON [dbo].[T] ([a], [b]) WITH NORECOMPUTE;\nGO\n\n"
	st2 := "CREATE STATISTICS [st2] ON [dbo].[T] ([b]) WHERE ([b] IS NOT NULL);\nGO\n\n"
	st3 := "-- Statistic [st3] on [dbo].[T] is not scripted: its filter is not visible to the login (it needs VIEW DEFINITION).\n\n"
	for _, want := range []string{st1, st2, st3} {
		if !strings.Contains(got, want) {
			t.Errorf("table script lacks\n%s\nin\n%s", want, got)
		}
	}
	if strings.Contains(got, "DROP STATISTICS") {
		t.Errorf("DROP AND CREATE drops a statistic of its own:\n%s", got)
	}
	ck, s1, dis := strings.Index(got, "ADD CONSTRAINT [CK]"), strings.Index(got, st1), strings.Index(got, "ALTER INDEX [CIX] ON [dbo].[T] DISABLE")
	if ck < 0 || dis < 0 || ck >= s1 || s1 >= dis {
		t.Errorf("want the check constraint, then the statistics, then the disable (at %d, %d, %d):\n%s", ck, s1, dis, got)
	}

	opts.Verb = ScriptDrop
	if got := buildTableScript("dbo", "T", "d", p, opts); strings.Contains(got, "STATISTICS") {
		t.Errorf("a DROP script carries a statistic:\n%s", got)
	}
}

// With ScriptOptions.Statistics off, or under a bare DROP, the table script
// reads no statistics at all: the Scripter here has no database to read from.
func TestScriptedStatisticsReadsNothingWhenNotAsked(t *testing.T) {
	tbl := &Table{Schema: "dbo", Name: "T", ObjectID: 7}
	for _, opts := range []ScriptOptions{{Statistics: false}, {Statistics: true, Verb: ScriptDrop}, {Statistics: true, ScriptDrops: true}} {
		got, err := (&Scripter{opts: opts}).scriptedStatistics(t.Context(), tbl)
		if err != nil || got != nil {
			t.Errorf("%+v: got %v, %v; want nothing read", opts, got, err)
		}
	}
	if !DefaultScriptOptions().Statistics {
		t.Error("DefaultScriptOptions leaves statistics out")
	}
}

// The read keeps only user-created statistics — never an auto-created
// _WA_Sys_ one or an index's own — and groups each statistic's columns.
func TestUserStatisticsSelect(t *testing.T) {
	if q := userStatisticsSelect("= @p1", nil); !strings.Contains(q, "s.user_created = 1 AND s.object_id = @p1") ||
		!strings.Contains(q, "ORDER  BY s.object_id, s.name, sc.stats_column_id") {
		t.Errorf("userStatisticsSelect:\n%s", q)
	}
}

// The Scripter's index, check-constraint and foreign-key lookups go through
// matchName: in a _CS_ database a table can hold IX_a and ix_A, and the name
// an Object Explorer node carries is exact. A case-blind first match scripted
// — and a DROP-and-CREATE then dropped — the sibling.
func TestScriptTableChildPicksTheExactName(t *testing.T) {
	idx := []*Index{{Name: "IX_a"}, {Name: "ix_A"}}
	ck := []*CheckConstraint{{Name: "CK_x"}, {Name: "ck_X"}}
	fk := []*ForeignKey{{Name: "FK_p"}, {Name: "fk_P"}}
	check := func(kind string, got string, err error, want string) {
		t.Helper()
		if err != nil || got != want {
			t.Errorf("%s: got %q, %v; want %q", kind, got, err, want)
		}
	}
	for i := range 2 {
		gi, err := tableChild("index", idx, "dbo", "T", idx[i].Name, func(x *Index) string { return x.Name })
		check("index", gi.Name, err, idx[i].Name)
		gc, err := tableChild("check constraint", ck, "dbo", "T", ck[i].Name, func(x *CheckConstraint) string { return x.Name })
		check("check constraint", gc.Name, err, ck[i].Name)
		gf, err := tableChild("foreign key", fk, "dbo", "T", fk[i].Name, func(x *ForeignKey) string { return x.Name })
		check("foreign key", gf.Name, err, fk[i].Name)
	}
	if _, err := tableChild("index", idx, "dbo", "T", "ix_a", func(x *Index) string { return x.Name }); !errors.Is(err, ErrAmbiguous) {
		t.Errorf("a name two indexes match case-blindly: err %v, want ErrAmbiguous", err)
	}
	if _, err := tableChild("index", idx[:1], "dbo", "T", "ix_a", func(x *Index) string { return x.Name }); err != nil {
		t.Errorf("a name one index matches case-blindly: %v, want it found", err)
	}
	if _, err := tableChild("index", idx, "dbo", "T", "nope", func(x *Index) string { return x.Name }); !errors.Is(err, ErrNotFound) ||
		!strings.Contains(err.Error(), "index [nope] on [dbo].[T] not found") {
		t.Errorf("no match: err %v, want the not-found message", err)
	}
}

// TestViewIndexesFollowTheView pins N1's script of an indexed view's
// indexes: the clustered one first whatever order they were read in, each
// guarded as a table's are, a disabled one disabled last, and under ALTER a
// comment first — ALTER VIEW drops them all.
func TestViewIndexesFollowTheView(t *testing.T) {
	cix := &Index{Name: "CIX_vB", Type: IndexTypeClustered, IsClustered: true, IsUnique: true,
		AllowRowLocks: true, AllowPageLocks: true, KeyColumns: []IndexColumn{{Name: "Cat"}}}
	ix := &Index{Name: "IX_vB_n", Type: IndexTypeNonClustered, IsDisabled: true,
		AllowRowLocks: true, AllowPageLocks: true, KeyColumns: []IndexColumn{{Name: "n"}}}
	opts := DefaultScriptOptions()
	want := "IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'CIX_vB' AND object_id = OBJECT_ID(N'[dbo].[vB]'))\n" +
		"CREATE UNIQUE CLUSTERED INDEX [CIX_vB]\n    ON [dbo].[vB] ([Cat] ASC);\nGO\n\n" +
		"IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'IX_vB_n' AND object_id = OBJECT_ID(N'[dbo].[vB]'))\n" +
		"CREATE NONCLUSTERED INDEX [IX_vB_n]\n    ON [dbo].[vB] ([n] ASC);\nGO\n\n" +
		"ALTER INDEX [IX_vB_n] ON [dbo].[vB] DISABLE;\nGO\n\n"
	if got := viewIndexes([]*Index{ix, cix}, nil, "[dbo].[vB]", opts, false); got != want {
		t.Errorf("view indexes:\n%s\nwant:\n%s", got, want)
	}
	opts.Verb = ScriptAlter
	if got := viewIndexes([]*Index{cix}, nil, "[dbo].[vB]", opts, false); !strings.HasPrefix(got, "-- ALTER VIEW drops every index on the view") {
		t.Errorf("under ALTER:\n%s", got)
	}
	if got := viewIndexes(nil, nil, "[dbo].[v]", opts, false); got != "" {
		t.Errorf("a plain view: %q", got)
	}
}

// A table script's statistic is created on the empty table the script
// creates, where SQL Server does not keep a persisted sample (verified
// 2026-12-04): the script says how to persist it once the data is loaded.
func TestScriptTableStatisticPersistedSampleNeedsRows(t *testing.T) {
	st := &Statistic{Name: "s", IsUserCreated: true, AutoDrop: true, PersistedSamplePercent: 24.68}
	got := scriptTableStatistic(scriptedStatistic{st: st, cols: []string{"c"}}, "[dbo].[t]", DefaultScriptOptions())
	for _, want := range []string{
		"CREATE STATISTICS [s] ON [dbo].[t] ([c]) WITH SAMPLE 25 PERCENT, PERSIST_SAMPLE_PERCENT = ON, AUTO_DROP = ON;",
		"-- SQL Server persists a sample only for a statistic built over rows; once [dbo].[t] is loaded, run: UPDATE STATISTICS [dbo].[t] [s] WITH SAMPLE 25 PERCENT, PERSIST_SAMPLE_PERCENT = ON;",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("script:\n%s\nwant it to contain:\n%s", got, want)
		}
	}
	st.PersistedSamplePercent = 0
	if got := scriptTableStatistic(scriptedStatistic{st: st, cols: []string{"c"}}, "[dbo].[t]", DefaultScriptOptions()); strings.Contains(got, "UPDATE STATISTICS") {
		t.Errorf("no persisted sample, yet the script says to persist one:\n%s", got)
	}
}
