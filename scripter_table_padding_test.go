package gosmo

import (
	"strings"
	"testing"
)

// padCol is a varchar(10) NULL column; off is created under ANSI_PADDING OFF.
func padCol(name string, off bool) *Column {
	return &Column{Name: name, DataType: DataTypeVarChar, MaxLength: 10, IsNullable: true,
		paddable: true, IsANSIPaddingOff: off}
}

// intCol is an int NOT NULL column, which ANSI_PADDING does not apply to.
func intCol(name string) *Column { return &Column{Name: name, DataType: DataTypeInt} }

func pkOn(cols ...string) *Index {
	idx := &Index{Name: "PK_t", IsPrimaryKey: true, IsUnique: true, IsClustered: true, Type: IndexTypeClustered,
		AllowRowLocks: true, AllowPageLocks: true}
	for _, c := range cols {
		idx.KeyColumns = append(idx.KeyColumns, IndexColumn{Name: c})
	}
	return idx
}

func paddingOpts() ScriptOptions {
	o := DefaultScriptOptions()
	o.IncludeHeaders, o.IncludeIfNotExists = false, false
	return o
}

func TestBuildTableScriptANSIPadding(t *testing.T) {
	for _, c := range []struct {
		name string
		p    tableScriptParts
		opts func(*ScriptOptions)
		want string
	}{{
		name: "padded only: SET ON, as before the setting was read",
		p:    tableScriptParts{cols: []*Column{intCol("id"), padCol("v", false)}},
		want: "SET ANSI_PADDING ON;\nGO\n\n" +
			"CREATE TABLE [dbo].[t] (\n    [id] int NOT NULL,\n    [v] varchar(10) NULL\n);\nGO\n\n",
	}, {
		name: "all unpadded: CREATE under OFF, the session set back ON, the key inline",
		p: tableScriptParts{cols: []*Column{intCol("id"), padCol("v", true), intCol("n"), padCol("w", true)},
			indexes: []*Index{pkOn("id")}},
		want: "SET ANSI_PADDING OFF;\nGO\n\n" +
			"CREATE TABLE [dbo].[t] (\n    [id] int NOT NULL,\n    [v] varchar(10) NULL,\n    [n] int NOT NULL,\n" +
			"    [w] varchar(10) NULL,\n    CONSTRAINT [PK_t] PRIMARY KEY CLUSTERED ([id] ASC)\n);\nGO\n\n" +
			"SET ANSI_PADDING ON;\nGO\n\n",
	}, {
		name: "mixed: CREATE with the first run, ADD per later run, the key after",
		p: tableScriptParts{cols: []*Column{intCol("id"), padCol("v", true), padCol("w", false), intCol("n"), padCol("x", true)},
			indexes: []*Index{pkOn("x")}},
		want: "SET ANSI_PADDING OFF;\nGO\n\n" +
			"CREATE TABLE [dbo].[t] (\n    [id] int NOT NULL,\n    [v] varchar(10) NULL\n);\nGO\n\n" +
			"SET ANSI_PADDING ON;\nGO\n\n" +
			"ALTER TABLE [dbo].[t] ADD\n    [w] varchar(10) NULL,\n    [n] int NOT NULL;\nGO\n\n" +
			"SET ANSI_PADDING OFF;\nGO\n\n" +
			"ALTER TABLE [dbo].[t] ADD\n    [x] varchar(10) NULL;\nGO\n\n" +
			"SET ANSI_PADDING ON;\nGO\n\n" +
			"ALTER TABLE [dbo].[t]\n    ADD CONSTRAINT [PK_t] PRIMARY KEY CLUSTERED ([x] ASC);\nGO\n\n",
	}, {
		name: "mixed, ending ON: no trailing SET",
		p:    tableScriptParts{cols: []*Column{padCol("v", true), padCol("w", false)}},
		want: "SET ANSI_PADDING OFF;\nGO\n\n" +
			"CREATE TABLE [dbo].[t] (\n    [v] varchar(10) NULL\n);\nGO\n\n" +
			"SET ANSI_PADDING ON;\nGO\n\n" +
			"ALTER TABLE [dbo].[t] ADD\n    [w] varchar(10) NULL;\nGO\n\n",
	}, {
		name: "mixed under IncludeIfNotExists: each run guarded on its first column",
		p:    tableScriptParts{cols: []*Column{padCol("v", false), padCol("w", true)}},
		opts: func(o *ScriptOptions) { o.IncludeIfNotExists = true },
		want: "SET ANSI_PADDING ON;\nGO\n\n" +
			"IF OBJECT_ID(N'[dbo].[t]', N'U') IS NULL\n" +
			"CREATE TABLE [dbo].[t] (\n    [v] varchar(10) NULL\n);\nGO\n\n" +
			"SET ANSI_PADDING OFF;\nGO\n\n" +
			"IF COL_LENGTH(N'[dbo].[t]', N'w') IS NULL\n" +
			"ALTER TABLE [dbo].[t] ADD\n    [w] varchar(10) NULL;\nGO\n\n" +
			"SET ANSI_PADDING ON;\nGO\n\n",
	}, {
		name: "AnsiPadding off: no SET line, one CREATE",
		p:    tableScriptParts{cols: []*Column{padCol("v", true), padCol("w", false)}},
		opts: func(o *ScriptOptions) { o.AnsiPadding = false },
		want: "CREATE TABLE [dbo].[t] (\n    [v] varchar(10) NULL,\n    [w] varchar(10) NULL\n);\nGO\n\n",
	}, {
		name: "all unpadded, key over a computed column: the key after SET ON",
		p: tableScriptParts{cols: []*Column{padCol("v", true),
			{Name: "k", IsComputed: true, IsPersisted: true, ComputedText: "(len([v]))"}},
			indexes: []*Index{pkOn("k")}},
		want: "SET ANSI_PADDING OFF;\nGO\n\n" +
			"CREATE TABLE [dbo].[t] (\n    [v] varchar(10) NULL,\n    [k] AS (len([v])) PERSISTED NOT NULL\n);\nGO\n\n" +
			"SET ANSI_PADDING ON;\nGO\n\n" +
			"ALTER TABLE [dbo].[t]\n    ADD CONSTRAINT [PK_t] PRIMARY KEY CLUSTERED ([k] ASC);\nGO\n\n",
	}, {
		name: "mixed, computed column over an earlier column: still split",
		p: tableScriptParts{cols: []*Column{padCol("v", true), padCol("w", false),
			{Name: "k", IsComputed: true, ComputedText: "(len([V]))"}}},
		want: "SET ANSI_PADDING OFF;\nGO\n\n" +
			"CREATE TABLE [dbo].[t] (\n    [v] varchar(10) NULL\n);\nGO\n\n" +
			"SET ANSI_PADDING ON;\nGO\n\n" +
			"ALTER TABLE [dbo].[t] ADD\n    [w] varchar(10) NULL,\n    [k] AS (len([V]));\nGO\n\n",
	}} {
		t.Run(c.name, func(t *testing.T) {
			opts := paddingOpts()
			if c.opts != nil {
				c.opts(&opts)
			}
			if got := buildTableScript("dbo", "t", "db", c.p, opts); got != c.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

// TestBuildTableScriptANSIPaddingUnsplittable: a table whose columns
// disagree but whose kind cannot take a CREATE TABLE plus ALTER TABLE … ADD
// runs is one CREATE TABLE under ON, with a comment naming the columns it
// recreates padded.
func TestBuildTableScriptANSIPaddingUnsplittable(t *testing.T) {
	mixed := func() []*Column { return []*Column{intCol("id"), padCol("v", true), padCol("w", false)} }
	for _, c := range []struct {
		name, kind string
		p          tableScriptParts
	}{
		{"temporal", "a PERIOD FOR SYSTEM_TIME table", tableScriptParts{cols: mixed(),
			table: tableScriptOptions{SystemVersioned: true, PeriodStart: "id", PeriodEnd: "id"}}},
		{"ledger", "a ledger table", tableScriptParts{cols: mixed(), table: tableScriptOptions{LedgerType: 3}}},
		{"node", "a graph table", tableScriptParts{cols: mixed(), table: tableScriptOptions{IsNode: true}}},
		{"memory-optimized", "a memory-optimized table", tableScriptParts{cols: mixed(),
			table: tableScriptOptions{IsMemoryOptimized: true}}},
		{"column set", "a table with a column set", tableScriptParts{cols: append(mixed(),
			&Column{Name: "cs", DataType: DataTypeXML, MaxLength: -1, IsNullable: true, IsColumnSet: true})}},
		{"FILESTREAM", "a table with a FILESTREAM column", tableScriptParts{cols: append(mixed(),
			&Column{Name: "f", DataType: DataTypeVarBinary, MaxLength: -1, IsNullable: true, IsFileStream: true})}},
		{"partitioned on a later column", "a table partitioned on a column added later", tableScriptParts{cols: mixed(),
			ds: DataSpace{Name: "ps", IsPartitionScheme: true, PartitionColumn: "w"}}},
		{"TEXTIMAGE_ON with the LOB column later", "a table with TEXTIMAGE_ON and no LOB column before the first change",
			tableScriptParts{cols: append(mixed(), &Column{Name: "m", DataType: DataTypeVarChar, MaxLength: -1, IsNullable: true}),
				ds:    DataSpace{Name: "fg"},
				table: tableScriptOptions{LobDataSpace: "lob", LobIsFileGroup: true}}},
		{"computed over a later column", "a table with a computed column over a column added later", tableScriptParts{
			cols: []*Column{padCol("v", true), {Name: "k", IsComputed: true, ComputedText: "(len([W]))"}, padCol("w", false)}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := buildTableScript("dbo", "t", "db", c.p, paddingOpts())
			if !strings.Contains(got, "-- [v]: created under SET ANSI_PADDING OFF") ||
				!strings.Contains(got, "creates them padded: "+c.kind+" cannot") {
				t.Errorf("want a note naming [v] and %q, got:\n%s", c.kind, got)
			}
			if strings.Contains(got, "SET ANSI_PADDING OFF;") || strings.Contains(got, "ALTER TABLE [dbo].[t] ADD\n") ||
				strings.Count(got, "SET ANSI_PADDING ON;") != 1 {
				t.Errorf("want one CREATE TABLE under ON, got:\n%s", got)
			}
		})
	}
	// The same columns on a plain table split.
	if got := buildTableScript("dbo", "t", "db", tableScriptParts{cols: mixed()}, paddingOpts()); !strings.Contains(got, "ALTER TABLE [dbo].[t] ADD\n    [w]") {
		t.Errorf("a plain table did not split:\n%s", got)
	}
}

func TestPaddingRuns(t *testing.T) {
	names := func(rs []paddingRun) string {
		var parts []string
		for _, r := range rs {
			s := "ON:"
			if r.off {
				s = "OFF:"
			}
			for _, c := range r.cols {
				s += c.Name
			}
			parts = append(parts, s)
		}
		return strings.Join(parts, " ")
	}
	for _, c := range []struct {
		cols []*Column
		want string
	}{
		{nil, "ON:"},
		{[]*Column{intCol("a"), intCol("b")}, "ON:ab"},
		// A column the setting does not apply to joins the run it is in, the
		// first run's leading ones included.
		{[]*Column{intCol("a"), padCol("b", true), intCol("c"), padCol("d", true)}, "OFF:abcd"},
		{[]*Column{intCol("a"), padCol("b", true), intCol("c"), padCol("d", false), padCol("e", true)}, "OFF:abc ON:d OFF:e"},
		// (max) and nvarchar are not paddable, whatever is_ansi_padded says.
		{[]*Column{padCol("a", true), {Name: "m", DataType: DataTypeVarChar, MaxLength: -1}, padCol("b", true)}, "OFF:amb"},
	} {
		if got := names(paddingRuns(c.cols)); got != c.want {
			t.Errorf("paddingRuns = %q, want %q", got, c.want)
		}
	}
}
