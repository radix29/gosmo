package ddl

import (
	"errors"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/radix29/gosmo/dac/dacpac"
	"github.com/radix29/gosmo/dac/model"
)

func readPackage(t testing.TB, file string) *model.Model {
	t.Helper()
	p, err := dacpac.Open(file, dacpac.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	r, err := p.OpenModel()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	m, err := model.Read(r)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func corpusModel(t testing.TB, name string) *model.Model {
	return readPackage(t, filepath.Join("../testdata/packages", name+".dacpac"))
}

// written are the types that the generator writes.
var written = []string{
	"SqlSchema", "SqlFilegroup", "SqlPartitionFunction", "SqlPartitionScheme", "SqlUserDefinedDataType", "SqlTableType", "SqlTable",
	"SqlPrimaryKeyConstraint", "SqlUniqueConstraint", "SqlForeignKeyConstraint", "SqlCheckConstraint", "SqlDefaultConstraint",
	"SqlIndex", "SqlColumnStoreIndex", "SqlXmlIndex", "SqlSpatialIndex", "SqlStatistic",
}

func text(out []Statement) string {
	var s []string
	for _, x := range out {
		sql := x.SQL
		if !x.Settings.AnsiNulls {
			sql = "ANSI_NULLS OFF: " + sql
		}
		if !x.Settings.QuotedIdentifiers {
			sql = "QUOTED_IDENTIFIER OFF: " + sql
		}
		if x.AfterRows {
			sql = "after rows: " + sql
		}
		s = append(s, sql)
	}
	return strings.Join(s, "\n")
}

// The expected texts are written by hand from the sources in testdata/corpus.
// Runs of white space count as one space.
func TestCreate(t *testing.T) {
	for _, c := range []struct{ file, element, want string }{
		{"17/schema", "[sales]", `CREATE SCHEMA [sales] AUTHORIZATION [app_owner];`},
		{"17/names", "[s]]br]", `CREATE SCHEMA [s]]br] AUTHORIZATION [dbo];`},
		{"projects/shop", "[stock]", `CREATE SCHEMA [stock] AUTHORIZATION [dbo];`},
		{"17/schema", "[dbo].[Code]", `CREATE TYPE [dbo].[Code] FROM char(4) NOT NULL;`},
		{"17/types", "[dbo].[Note]", `CREATE TYPE [dbo].[Note] FROM nvarchar(max) NULL;`},
		{"17/types", "[dbo].[Price]", `CREATE TYPE [dbo].[Price] FROM decimal(9, 3) NOT NULL;`},
		{"17/schema", "[pf_int]", `CREATE PARTITION FUNCTION [pf_int] (int) AS RANGE LEFT FOR VALUES (10, 20);`},
		{"17/schema", "[pf_year]", `CREATE PARTITION FUNCTION [pf_year] (datetime2(0)) AS RANGE RIGHT FOR VALUES ('2023-01-01T00:00:00', '2024-01-01T00:00:00');`},
		{"17/schema", "[ps_int]", `CREATE PARTITION SCHEME [ps_int] AS PARTITION [pf_int] TO ([PRIMARY], [PRIMARY], [PRIMARY], [PRIMARY]);`},
		{"17/schema", "[sales].[Lines]", `CREATE TYPE [sales].[Lines] AS TABLE (
			[n] int IDENTITY(1, 1) NOT NULL, [code] char(4) COLLATE Latin1_General_BIN2 DEFAULT ('none') NOT NULL, [qty] int NULL,
			[twice] AS ([qty]*(2)),
			UNIQUE CLUSTERED ([code], [n] DESC), PRIMARY KEY NONCLUSTERED ([n]), CHECK ([qty]>(0)), INDEX [ix_qty] ([qty]) );`},
		{"17/options", "[dbo].[Everything]", `CREATE TYPE [dbo].[Everything] AS TABLE (
			[id] int IDENTITY(7, 3) NOT NULL, [g] uniqueidentifier DEFAULT (newsequentialid()) ROWGUIDCOL NOT NULL, [a] int NOT NULL, [b] int NOT NULL,
			[twice] AS ([a]*(2)) PERSISTED NOT NULL, [half] AS ([a]/(2)) PERSISTED,
			UNIQUE NONCLUSTERED ([a]) WITH (IGNORE_DUP_KEY = ON), PRIMARY KEY CLUSTERED ([id]) WITH (IGNORE_DUP_KEY = ON), CHECK ([a]>[b]) );`},
		{"17/types", "[dbo].[Numbers]", `CREATE TABLE [dbo].[Numbers] ( [id] int IDENTITY(10, 5) NOT NULL,
			[ti] tinyint NOT NULL, [tin] tinyint NULL, [si] smallint NOT NULL, [sin] smallint NULL, [i] int NOT NULL, [inn] int NULL,
			[bi] bigint NOT NULL, [bin] bigint NULL, [b] bit NOT NULL, [bn] bit NULL, [r] real NOT NULL, [rn] real NULL,
			[f] float(53) NOT NULL, [fn] float(53) NULL, [f24] real NOT NULL,
			[d] decimal(38, 0) NOT NULL, [dn] decimal(38, 38) NULL, [d1] decimal(1, 0) NOT NULL, [n] numeric(18, 4) NOT NULL, [nn] numeric(18, 4) NULL,
			[m] money NOT NULL, [mn] money NULL, [sm] smallmoney NOT NULL, [smn] smallmoney NULL,
			[c] AS ([i]*(2)), [cp] AS (CONVERT([bigint],[i])+(1)) PERSISTED NOT NULL, [rv] rowversion NOT NULL );`},
		{"17/types", "[dbo].[Times]", `CREATE TABLE [dbo].[Times] ( [id] int NOT NULL, [d] date NOT NULL, [dn] date NULL,
			[t0] time(0) NOT NULL, [t3] time(3) NULL, [t7] time(7) NULL, [d20] datetime2(0) NOT NULL, [d23] datetime2(3) NULL, [d27] datetime2(7) NULL,
			[o0] datetimeoffset(0) NOT NULL, [o3] datetimeoffset(3) NULL, [o7] datetimeoffset(7) NULL,
			[dt] datetime NOT NULL, [dtn] datetime NULL, [sd] smalldatetime NOT NULL, [sdn] smalldatetime NULL );`},
		{"17/types", "[dbo].[Aliased]", `CREATE TABLE [dbo].[Aliased] ( [id] int NOT NULL, [p] [dbo].[Phone] NOT NULL, [pn] [dbo].[Phone] NULL,
			[n] [dbo].[Note] NULL, [nr] [dbo].[Note] NOT NULL, [pr] [dbo].[Price] NOT NULL, [prn] [dbo].[Price] NULL );`},
		{"17/types", "[dbo].[Sparse]", `CREATE TABLE [dbo].[Sparse] ( [id] int NOT NULL, [a] int SPARSE NULL, [b] nvarchar(20) SPARSE NULL,
			[every] xml COLUMN_SET FOR ALL_SPARSE_COLUMNS );`},
		{"17/types", "[dbo].[Vectors]", `CREATE TABLE [dbo].[Vectors] ( [id] int NOT NULL, [v] vector(3) NOT NULL, [vn] vector(3) NULL );`},
		{"17/schema", "[sales].[Order]", `CREATE TABLE [sales].[Order] ( [id] bigint NOT NULL, [customer] int NOT NULL, [placed] datetime2(0) NOT NULL,
			[state] tinyint NOT NULL, [note] nvarchar(max) NULL, [parent] bigint NULL ) ON [ps_year] ([placed]);
			ALTER TABLE [sales].[Order] SET (LOCK_ESCALATION = AUTO);`},
		{"17/options", "[dbo].[Heap]", `CREATE TABLE [dbo].[Heap] ( [id] int NOT NULL, [v] varchar(20) NULL ) WITH (DATA_COMPRESSION = PAGE);`},
		{"17/options", "[dbo].[TableNoAnsiNulls]", `ANSI_NULLS OFF: CREATE TABLE [dbo].[TableNoAnsiNulls] ( [id] int NULL );`},
		{"17/names", "[s.dot].[PK ]]'.x]", `ALTER TABLE [s.dot].[we ird.$%/x] ADD CONSTRAINT [PK ]]'.x] PRIMARY KEY CLUSTERED ([a]]b]);`},
		{"17/schema", "[sales].[PK_Customer]", `ALTER TABLE [sales].[Customer] ADD CONSTRAINT [PK_Customer] PRIMARY KEY CLUSTERED ([id]) WITH (PAD_INDEX = ON, FILLFACTOR = 80);`},
		{"17/schema", "[sales].[PK_Order]", `ALTER TABLE [sales].[Order] ADD CONSTRAINT [PK_Order] PRIMARY KEY NONCLUSTERED ([id]) ON [PRIMARY];`},
		{"17/options", "[dbo].[PK_Parts]", `ALTER TABLE [dbo].[Parts] ADD CONSTRAINT [PK_Parts] PRIMARY KEY CLUSTERED ([id]) ON [ps] ([id]);`},
		{"17/options", "[dbo].[UQ_a]", `ALTER TABLE [dbo].[Keys] ADD CONSTRAINT [UQ_a] UNIQUE NONCLUSTERED ([a]) WITH (PAD_INDEX = ON, FILLFACTOR = 60,
			STATISTICS_NORECOMPUTE = ON, ALLOW_ROW_LOCKS = OFF, ALLOW_PAGE_LOCKS = OFF);`},
		{"17/options", "[dbo].[UQ_e]", `ALTER TABLE [dbo].[Keys] ADD CONSTRAINT [UQ_e] UNIQUE NONCLUSTERED ([e]) WITH (DATA_COMPRESSION = PAGE) ON [fg2];`},
		{"17/options", "[dbo].[UQ_clustered]", `ALTER TABLE [dbo].[Unusual] ADD CONSTRAINT [UQ_clustered] UNIQUE CLUSTERED ([a]);`},
		{"17/schema", "[sales].[FK_Order_Customer]", `ALTER TABLE [sales].[Order] WITH CHECK ADD CONSTRAINT [FK_Order_Customer] FOREIGN KEY ([customer]) REFERENCES [sales].[Customer] ([id]) ON DELETE CASCADE;`},
		{"17/schema", "[dbo].[FK_AB]", `ALTER TABLE [dbo].[CycleA] WITH CHECK ADD CONSTRAINT [FK_AB] FOREIGN KEY ([b]) REFERENCES [dbo].[CycleB] ([id]) ON UPDATE CASCADE;`},
		{"17/schema", "[sales].[FK_Order_Parent]", `ALTER TABLE [sales].[Order] WITH NOCHECK ADD CONSTRAINT [FK_Order_Parent] FOREIGN KEY ([parent]) REFERENCES [sales].[Order] ([id]) NOT FOR REPLICATION;`},
		{"17/schema", "[dbo].[FK_disabled]", `ALTER TABLE [dbo].[Trust] WITH NOCHECK ADD CONSTRAINT [FK_disabled] FOREIGN KEY ([a]) REFERENCES [sales].[Customer] ([id]);
			ALTER TABLE [dbo].[Trust] NOCHECK CONSTRAINT [FK_disabled];`},
		{"17/schema", "[dbo].[CK_untrusted]", `ALTER TABLE [dbo].[Trust] WITH NOCHECK ADD CONSTRAINT [CK_untrusted] CHECK ([a]>(0));`},
		{"17/schema", "[sales].[CK_Order_state]", `ALTER TABLE [sales].[Order] WITH NOCHECK ADD CONSTRAINT [CK_Order_state] CHECK NOT FOR REPLICATION ([state]<(10));`},
		{"17/schema", "[sales].[DF_Customer_grade]", `ALTER TABLE [sales].[Customer] ADD CONSTRAINT [DF_Customer_grade] DEFAULT ('A') FOR [grade];`},
		{"17/schema", "[sales].[Order].[CX_Order]", `CREATE CLUSTERED INDEX [CX_Order] ON [sales].[Order] ([placed], [id] DESC)
			WITH (DATA_COMPRESSION = PAGE ON PARTITIONS (1), DATA_COMPRESSION = ROW ON PARTITIONS (2 TO 3)) ON [ps_year] ([placed]);`},
		{"17/schema", "[sales].[Order].[IX_Order_customer]", `CREATE NONCLUSTERED INDEX [IX_Order_customer] ON [sales].[Order] ([customer]) INCLUDE ([state]) WHERE ([state]>(1))
			WITH (FILLFACTOR = 70, STATISTICS_NORECOMPUTE = ON, ALLOW_ROW_LOCKS = OFF, ALLOW_PAGE_LOCKS = OFF) ON [ps_year] ([placed]);`},
		{"17/schema", "[sales].[Order].[UX_Order]", `CREATE UNIQUE NONCLUSTERED INDEX [UX_Order] ON [sales].[Order] ([id], [placed]) WITH (IGNORE_DUP_KEY = ON) ON [ps_year] ([placed]);`},
		{"17/schema", "[sales].[Order].[IX_Order_off]", `CREATE NONCLUSTERED INDEX [IX_Order_off] ON [sales].[Order] ([state]) ON [PRIMARY];
			after rows: ALTER INDEX [IX_Order_off] ON [sales].[Order] DISABLE;`},
		{"17/schema", "[dbo].[Resumable].[ix_seq]", `CREATE NONCLUSTERED INDEX [ix_seq] ON [dbo].[Resumable] ([id]) WITH (OPTIMIZE_FOR_SEQUENTIAL_KEY = ON);`},
		{"17/schema", "[sales].[Totals].[CX_Totals]", `CREATE UNIQUE CLUSTERED INDEX [CX_Totals] ON [sales].[Totals] ([customer]);`},
		{"17/schema", "[dbo].[Facts].[CCI]", `CREATE CLUSTERED COLUMNSTORE INDEX [CCI] ON [dbo].[Facts] WITH (COMPRESSION_DELAY = 10);`},
		{"17/schema", "[dbo].[FactsNc].[NCCI]", `CREATE NONCLUSTERED COLUMNSTORE INDEX [NCCI] ON [dbo].[FactsNc] ([d], [k]) WHERE ([k]>(5))
			WITH (DATA_COMPRESSION = COLUMNSTORE_ARCHIVE ON PARTITIONS (1 TO 3)) ON [ps_int] ([d]);`},
		{"17/schema", "[dbo].[Docs].[XP]", `CREATE PRIMARY XML INDEX [XP] ON [dbo].[Docs] ([x]);`},
		{"17/schema", "[dbo].[Docs].[XS_value]", `CREATE XML INDEX [XS_value] ON [dbo].[Docs] ([x]) USING XML INDEX [XP] FOR VALUE;`},
		{"17/schema", "[dbo].[Docs].[SP_g]", `CREATE SPATIAL INDEX [SP_g] ON [dbo].[Docs] ([g]) USING GEOGRAPHY_AUTO_GRID;`},
		{"17/schema", "[dbo].[Docs].[SP_p]", `CREATE SPATIAL INDEX [SP_p] ON [dbo].[Docs] ([p]) USING GEOMETRY_GRID WITH (BOUNDING_BOX = (0, 0, 500, 200), GRIDS = (LOW, LOW, MEDIUM, HIGH), CELLS_PER_OBJECT = 64);`},
		{"17/options", "[dbo].[Shapes].[SP_auto]", `CREATE SPATIAL INDEX [SP_auto] ON [dbo].[Shapes] ([p]) USING GEOMETRY_AUTO_GRID WITH (BOUNDING_BOX = (0, 0, 1, 1));`},
		{"17/schema", "[sales].[Order].[st_order]", `CREATE STATISTICS [st_order] ON [sales].[Order] ([state], [customer]) WHERE ([state]>(2)) WITH NORECOMPUTE;`},
		{"17/options", "[fg2]", `ALTER DATABASE CURRENT ADD FILEGROUP [fg2];
			DECLARE @folder nvarchar(max) = CONVERT(nvarchar(max), SERVERPROPERTY('InstanceDefaultDataPath')), @db nvarchar(max) = DB_NAME();
			DECLARE @sql nvarchar(max) = N'ALTER DATABASE CURRENT ADD FILE (NAME = N''' + REPLACE(@db, N'''', N'''''') + N'_fg_fg2'', FILENAME = N''' + REPLACE(@folder + @db, N'''', N'''''') + N'_fg_fg2.ndf'') TO FILEGROUP [fg2];';
			EXEC (@sql);`},
		{"projects/shop", "[stock].[Part].[IX_kind]", `CREATE NONCLUSTERED INDEX [IX_kind] ON [stock].[Part] ([kind]) INCLUDE ([qty]) WHERE kind is not null and qty > 5;`},
	} {
		m := corpusModel(t, c.file)
		n := 0
		for _, e := range m.Index().Named(c.element) {
			if !slices.Contains(written, e.Type) {
				continue
			}
			n++
			out, err := New(m, model.Platform{Major: 17}).Create(e)
			if err != nil {
				t.Error(err)
			}
			got, want := strings.Join(strings.Fields(text(out)), " "), strings.Join(strings.Fields(c.want), " ")
			if got != want {
				t.Errorf("%s of %s:\n got %s\nwant %s", c.element, c.file, got, want)
			}
		}
		if n != 1 {
			t.Errorf("%d elements %s in %s", n, c.element, c.file)
		}
	}
}

// A constraint without a name has none in the statement, though the file has the
// one the server made up; one of a function's table has no statement.
func TestUnnamedConstraints(t *testing.T) {
	m := corpusModel(t, "projects/shop")
	var got []string
	for _, e := range m.Elements {
		if e.Name == "" && slices.Contains(written, e.Type) {
			out, err := New(m, model.Platform{}).Create(e)
			if err != nil {
				t.Error(err)
			}
			got = append(got, text(out))
		}
	}
	for _, want := range []string{
		"ALTER TABLE [stock].[Part] ADD PRIMARY KEY CLUSTERED ([id]);",
		"ALTER TABLE [stock].[Part] ADD UNIQUE NONCLUSTERED ([code]);",
		"ALTER TABLE [dbo].[PartUse] ADD PRIMARY KEY CLUSTERED ([part], [when] DESC);",
		"ALTER TABLE [dbo].[PartUse] WITH CHECK ADD FOREIGN KEY ([part]) REFERENCES [stock].[Part] ([id]);",
		"ALTER TABLE [stock].[Part] WITH CHECK ADD CHECK (qty between 1 and 500);",
		"ALTER TABLE [stock].[Part] ADD DEFAULT 1 FOR [qty];",
	} {
		if !slices.Contains(got, want) {
			t.Errorf("no statement %s in\n%s", want, strings.Join(got, "\n"))
		}
	}

	m = corpusModel(t, "17/schema")
	n := 0
	for _, e := range m.Elements {
		if r := e.Relationship("DefiningTable"); len(r) == 1 && r[0].Reference.Name == "[dbo].[Split]" {
			n++
			if out, err := New(m, model.Platform{}).Create(e); out != nil || err != nil {
				t.Errorf("%s of a function's table: %v, %v", e.Type, out, err)
			}
		}
	}
	if n != 2 {
		t.Errorf("%d constraints of a function's table", n)
	}
}

// Everything in the corpus is written or refused with an [ErrUnsupported], and
// what is refused of the types that are written is known.
func TestCorpusRefusals(t *testing.T) {
	files, err := filepath.Glob("../testdata/packages/*/*.dacpac")
	if err != nil || len(files) < 20 {
		t.Fatal(len(files), err)
	}
	name := regexp.MustCompile(`\[.*`)
	got := map[string]bool{}
	for _, file := range files {
		m := readPackage(t, file)
		g := New(m, model.Platform{Major: 17})
		for _, e := range m.Elements {
			out, err := g.Create(e)
			switch {
			case err == nil:
				if !slices.Contains(written, e.Type) {
					t.Errorf("%s: %s is written", file, e.Type)
				}
			case !errors.Is(err, ErrUnsupported) || out != nil:
				t.Errorf("%s: %v, %v", file, out, err)
			case slices.Contains(written, e.Type):
				for _, l := range strings.Split(err.Error(), "\n") {
					_, what, _ := strings.Cut(l, ErrUnsupported.Error()+": ")
					got[strings.TrimSpace(name.ReplaceAllString(what, ""))] = true
				}
			}
		}
	}
	want := []string{
		"a filegroup for memory-optimized data", "a graph table", "a hash index", "a memory-optimized table", "a memory-optimized table type",
		"a temporal table", "an index of the graph column", "an object on a memory-optimized table", "change tracking",
		"the graph column", "the period column", "the sensitivity classification of",
	}
	if g := slices.Sorted(maps.Keys(got)); !slices.Equal(g, want) {
		t.Errorf("refused:\n%s\nwant\n%s", strings.Join(g, "\n"), strings.Join(want, "\n"))
	}
}

// Every property and relationship in the corpus counts: without it the statements
// are others, or it is refused. One that the generator overlooked would be lost
// without a word.
func TestNothingIsOverlooked(t *testing.T) {
	// What does not have to change a statement, by the name of the attribute.
	idle := map[string]func(e *model.Element, value string) bool{
		"Schema": func(*model.Element, string) bool { return true }, // the name says it
		// For the order of creation.
		"CheckExpressionDependencies": func(*model.Element, string) bool { return true },
		"ExpressionDependencies":      func(*model.Element, string) bool { return true },
		"BodyDependencies":            func(*model.Element, string) bool { return true },
		"DynamicObjectForChangeTable": func(*model.Element, string) bool { return true },
		"IsPersistedNullable": func(e *model.Element, value string) bool {
			return value == "True" || !isTrue(e, "IsPersisted")
		},
		"IsMax": func(e *model.Element, _ string) bool { return e.Relationship("Type")[0].Reference.Name == "[date]" },
		// The list of a clustered columnstore index is that of the table.
		"ColumnSpecifications": func(e *model.Element, _ string) bool {
			return e.Type == "SqlColumnStoreIndex" && isTrue(e, "IsClustered")
		},
		// Automatic grids: the scheme says it.
		"GridDensityLevel1": func(_ *model.Element, v string) bool { return v == "0" },
		"GridDensityLevel2": func(_ *model.Element, v string) bool { return v == "0" },
		"GridDensityLevel3": func(_ *model.Element, v string) bool { return v == "0" },
		"GridDensityLevel4": func(_ *model.Element, v string) bool { return v == "0" },
		"XMin":              func(_ *model.Element, v string) bool { return v == "0" },
		"YMin":              func(_ *model.Element, v string) bool { return v == "0" },
	}
	seen := 0
	for _, file := range []string{"13/schema", "14/options", "17/schema", "17/options", "17/types", "17/names", "17/server", "projects/shop"} {
		m := corpusModel(t, file)
		g := New(m, model.Platform{})
		for _, top := range m.Elements {
			if !slices.Contains(written, top.Type) {
				continue
			}
			before, err := g.Create(top)
			if err != nil || before == nil {
				continue
			}
			var walk func(e *model.Element)
			try := func(e *model.Element, name, value string) {
				seen++
				after, err := g.Create(top)
				if err == nil && text(after) == text(before) && (idle[name] == nil || !idle[name](e, value)) {
					t.Errorf("%s: %s: no statement tells %s %s = %q", file, label(top), e.Type, name, value)
				}
			}
			walk = func(e *model.Element) {
				for i, p := range e.Properties {
					e.Properties = slices.Delete(slices.Clone(e.Properties), i, i+1)
					saved := e.Properties
					try(e, p.Name, p.Value)
					e.Properties = slices.Insert(saved, i, p)
				}
				if e.Type == "SqlColumnStoreIndex" && isTrue(e, "IsClustered") {
					return
				}
				for i := range e.Relationships {
					r := e.Relationships[i]
					e.Relationships[i].Entries = nil
					try(e, r.Name, "")
					e.Relationships[i].Entries = r.Entries
					for _, n := range r.Entries {
						if n.Element != nil {
							walk(n.Element)
						}
					}
				}
			}
			walk(top)
		}
	}
	if seen < 1000 {
		t.Errorf("only %d attributes tried", seen)
	}
}

func TestTargetVersion(t *testing.T) {
	m, opt, types := corpusModel(t, "17/schema"), corpusModel(t, "17/options"), corpusModel(t, "17/types")
	for _, c := range []struct {
		m       *model.Model
		element string
		since   int
		azure   bool
	}{
		{m, "[dbo].[Resumable].[ix_seq]", 15, true}, {opt, "[dbo].[PK_Seq]", 15, true},
		{types, "[dbo].[Jsons]", 17, true}, {types, "[dbo].[Vectors]", 17, true}, {types, "[dbo].[Utf8]", 15, true},
		{opt, "[fg2]", 13, false}, {opt, "[dbo].[UQ_e]", 13, false}, {opt, "[ps]", 13, true},
	} {
		e := c.m.Index().Named(c.element)[0]
		for _, p := range []model.Platform{{}, {Major: 13}, {Major: 14}, {Major: 15}, {Major: 16}, {Major: 17}, {Azure: true}} {
			want := p.Major == 0 || p.Major >= c.since
			if p.Azure {
				want = c.azure
			}
			_, err := New(c.m, p).Create(e)
			if err == nil != want || err != nil && !errors.Is(err, ErrUnsupported) {
				t.Errorf("%s on %+v: %v", c.element, p, err)
			}
		}
	}
}

func script(s string) model.Script { return model.Script{Text: s} }

func TestExpression(t *testing.T) {
	b := &builder{}
	for in, want := range map[string]string{
		"a > 1":              "a > 1",
		" a > 1 -- why\r\n":  "a > 1 -- why\n",
		"a > 1 /* -- why */": "a > 1 /* -- why */",
		"a <> '-- why'":      "a <> '-- why'",
	} {
		if got := b.expression(script(in)); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if b.expression(script(" ")); len(b.problems) != 1 {
		t.Errorf("an empty expression: %v", b.problems)
	}
}

// Extract writes the function as in a literal, its quotes doubled.
func TestMaskingFunction(t *testing.T) {
	b := &builder{}
	got := b.column(model.Column{
		Element:       &model.Element{Name: "[dbo].[t].[c]"},
		TypeSpecifier: model.DataType{Type: model.Reference{Name: "[int]", External: "BuiltIns"}},
		IsNullable:    true, MaskingFunction: `partial(1, "a''b", 2)`,
	})
	if want := `[c] int MASKED WITH (FUNCTION = N'partial(1, "a''b", 2)') NULL`; got != want || len(b.problems) > 0 {
		t.Errorf("got %s, want %s; %v", got, want, b.problems)
	}
}

func TestBoundaryDate(t *testing.T) {
	for _, c := range []struct{ typ, in, want string }{
		{"datetime", "'02/03/2024 04:05:06'", "'2024-02-03T04:05:06'"},
		{"date", "'12/31/9999 00:00:00'", "'9999-12-31T00:00:00'"},
		{"datetimeoffset", "'02/03/2024 04:05:06 +05:30'", "'2024-02-03T04:05:06+05:30'"},
		{"datetimeoffset", "'02/03/2024 04:05:06 +00:00'", "'2024-02-03T04:05:06+00:00'"},
		{"datetime2", "'02/03/2024 04:05:06.5'", "'02/03/2024 04:05:06.5'"},
		{"datetime2", "'2024-02-03'", "'2024-02-03'"},
		{"datetime2", "NULL", "NULL"},
		{"varchar", "'02/03/2024 04:05:06'", "'02/03/2024 04:05:06'"},
	} {
		typ := model.DataType{Type: model.Reference{Name: "[" + c.typ + "]", External: "BuiltIns"}}
		if got := boundaryDate(typ, c.in); got != c.want {
			t.Errorf("%s %s: %s, want %s", c.typ, c.in, got, c.want)
		}
	}
}

func TestRanges(t *testing.T) {
	for _, c := range []struct {
		in   []int
		want string
	}{{[]int{1}, "1"}, {[]int{3, 1, 2, 7}, "1 TO 3, 7"}, {[]int{1, 3, 4}, "1, 3 TO 4"}} {
		if got := ranges(c.in); got != c.want {
			t.Errorf("%v: %s, want %s", c.in, got, c.want)
		}
	}
}

func TestFileName(t *testing.T) {
	for in, want := range map[string]string{"fg 漢": "fg 漢", `a/b\c:d`: "a%2Fb%5Cc%3Ad", "a%2Fb": "a%252Fb", "t\tb": "t%09b"} {
		if got := fileName(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
