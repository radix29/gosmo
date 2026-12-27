//go:build livedb

package gosmo

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// liveDataTypes is one column of every type a table can hold, with values at
// the edges of what its literal must carry. A gate of 0 is every version.
var liveDataTypes = []struct {
	name, typ string
	since     ServerVersion
	values    []string // T-SQL expressions; a NULL row is always added
}{
	{"c_bit", "bit", 0, []string{"0", "1"}},
	{"c_tinyint", "tinyint", 0, []string{"0", "255"}},
	{"c_smallint", "smallint", 0, []string{"-32768", "32767"}},
	{"c_int", "int", 0, []string{"-2147483648", "2147483647"}},
	{"c_bigint", "bigint", 0, []string{"-9223372036854775808", "9223372036854775807", "5"}},
	{"c_dec3838", "decimal(38,38)", 0, []string{"0.12345678901234567890123456789012345678", "-0.99999999999999999999999999999999999999", "0"}},
	{"c_dec380", "decimal(38,0)", 0, []string{"99999999999999999999999999999999999999", "-1"}},
	{"c_num3820", "numeric(38,20)", 0, []string{"123456789012345678.12345678901234567891", "-0.00000000000000000001"}},
	{"c_money", "money", 0, []string{"922337203685477.5807", "-922337203685477.5808", "0.0001"}},
	{"c_smallmoney", "smallmoney", 0, []string{"214748.3647", "-214748.3648"}},
	{"c_float", "float", 0, []string{"1.7976931348623157E+308", "-2.2250738585072014E-308", "2.2250738585072014E-308 * 2.2204460492503131E-16",
		"-0E0", "0.1E0", "CONVERT(float, 1) / 3", "SQRT(CONVERT(float, 2))", "PI() * 1E-200"}},
	{"c_real", "real", 0, []string{"3.4028234663852886E+38", "1.1754943508222875E-38", "0.1E0", "CONVERT(real, 1) / 3", "1.4012984643248171E-45"}},
	{"c_date", "date", 0, []string{"'00010101'", "'99991231'", "'20260213'"}},
	{"c_datetime", "datetime", 0, []string{"'17530101'", "'99991231 23:59:59.997'", "'20260213 01:02:03.003'"}},
	{"c_smalldt", "smalldatetime", 0, []string{"'19000101'", "'20790606 23:59'"}},
	{"c_dt2", "datetime2(7)", 0, []string{"'0001-01-01'", "'9999-12-31T23:59:59.9999999'", "'2026-02-13T01:02:03.0000001'"}},
	{"c_dt20", "datetime2(0)", 0, []string{"'2026-02-13T01:02:03'"}},
	{"c_dto", "datetimeoffset(7)", 0, []string{"'2026-02-13T01:02:03.1234567+13:45'", "'2026-02-13T01:02:03.1234567-08:00'"}},
	{"c_time", "time(7)", 0, []string{"'00:00'", "'23:59:59.9999999'"}},
	{"c_char", "char(8)", 0, []string{"'ab'", "''", "'it''s'"}},
	{"c_nchar", "nchar(8)", 0, []string{"N'ab '", "N'日本'"}},
	// Every byte but NUL, in a code page that maps not all of them.
	{"c_varchar", "varchar(400)", 0, []string{"''", "'trailing  '", "@bytes", "'a' + CHAR(10) + 'GO' + CHAR(13) + CHAR(10) + 'b'"}},
	{"c_varchar1251", "varchar(400) COLLATE Cyrillic_General_CI_AS", 0, []string{"N'Привет' COLLATE Cyrillic_General_CI_AS", "@bytes COLLATE Cyrillic_General_CI_AS"}},
	{"c_varcharjp", "varchar(400) COLLATE Japanese_CI_AS", 0, []string{"N'日本語ｶﾅ' COLLATE Japanese_CI_AS"}},
	{"c_utf8", "varchar(400) COLLATE Latin1_General_100_CI_AS_SC_UTF8", SQLServer2019, []string{"N'é日😀' COLLATE Latin1_General_100_CI_AS_SC_UTF8"}},
	{"c_nvarchar", "nvarchar(400)", 0, []string{"N''", "N'😀 $(var) ''quoted'''", "NCHAR(55357)", "N'x' + NCHAR(0) + N'y' + NCHAR(8232) + NCHAR(65279)",
		"N'back\\' + NCHAR(13) + NCHAR(10) + N'slash'", "N'tab' + NCHAR(9) + N'end '"}},
	{"c_nvmax", "nvarchar(max)", 0, []string{"REPLICATE(CONVERT(nvarchar(max), N'long ''é'' '), 5000)",
		"REPLICATE(CONVERT(nvarchar(max), N'line' + NCHAR(10)), 3000)",
		"REPLICATE(CONVERT(nvarchar(max), N'x'), 9000) + NCHAR(10) + REPLICATE(CONVERT(nvarchar(max), N'y'), 9000)"}},
	{"c_vcmax", "varchar(max)", 0, []string{"REPLICATE(CONVERT(varchar(max), 'z'), 20000)"}},
	{"c_text", "text", 0, []string{"'old é'"}},
	{"c_ntext", "ntext", 0, []string{"N'old 日'"}},
	{"c_image", "image", 0, []string{"0x", "0x0001FF"}},
	{"c_binary", "binary(6)", 0, []string{"0x01", "0xFFFFFFFFFFFF"}},
	{"c_varbinary", "varbinary(6)", 0, []string{"0x", "0x0100"}},
	{"c_vbmax", "varbinary(max)", 0, []string{"CONVERT(varbinary(max), REPLICATE(CONVERT(varchar(max), 'q'), 20000))"}},
	{"c_guid", "uniqueidentifier", 0, []string{"'F2A1C0DE-0000-0000-0000-000000000001'"}},
	{"c_xml", "xml", 0, []string{"CONVERT(xml, N'<a> <b x=\"&#10;1\"/> t&amp;é </a>', 1)", "N''", "N'text only'"}},
	{"c_hier", "hierarchyid", 0, []string{"hierarchyid::GetRoot()", "hierarchyid::Parse('/1/2.5/')"}},
	{"c_geog", "geography", 0, []string{"geography::STGeomFromText('LINESTRING(-122.360 47.656, -122.343 47.656)', 4326)"}},
	{"c_geom", "geometry", 0, []string{"geometry::STGeomFromText('POINT(1 2 3 4)', 7)"}},
	{"c_sysname", "sysname NULL", 0, []string{"N'a name'"}},
	{"c_alias", "dbo.phone", 0, []string{"'555'"}},
	{"c_sparse", "int SPARSE NULL", 0, []string{"7"}},
	{"c_variant", "sql_variant", 0, []string{"CONVERT(bit, 1)", "CONVERT(tinyint, 3)", "CONVERT(bigint, 5)", "CONVERT(decimal(38,10), 1.5)", "CONVERT(numeric(5,2), 1.5)",
		"CONVERT(money, 1.2345)", "CONVERT(smallmoney, 1.2345)", "CONVERT(float, 1) / 3", "CONVERT(real, 1) / 3", "CONVERT(date, '20260213')",
		"CONVERT(datetime, '20260213 01:02:03.003')", "CONVERT(smalldatetime, '20260213 01:02')", "CONVERT(datetime2(3), '2026-02-13T01:02:03.123')",
		"CONVERT(datetimeoffset(7), '2026-02-13T01:02:03.1234567+13:45')", "CONVERT(time(2), '01:02:03.12')",
		"CONVERT(varchar(12), 'abc') COLLATE French_CS_AS", "CONVERT(nvarchar(12), N'日' + NCHAR(10))", "CONVERT(char(5), 'ab')", "CONVERT(nchar(5), N'ab')",
		"CONVERT(varchar(5), '')", "CONVERT(binary(4), 0x01)", "CONVERT(varbinary(9), 0x0102)", "NEWID()"}},
	{"c_json", "json", SQLServer2025, []string{`N'{"a":1.10,"b":"é\n"}'`}},
	{"c_vector", "vector(3)", SQLServer2025, []string{"N'[1000.00006103515625,-0.123456789,16777217]'"}},
}

// liveDataFingerprint is one line per row of table, every value as the bytes
// it is stored as — text by code point, floats by bit pattern, a variant with
// its properties — so two tables equal here hold the same data.
func liveDataFingerprint(t *testing.T, d *Database, ctx context.Context, table string, cols []string) []string {
	t.Helper()
	var exprs []string
	for _, c := range cols {
		q := QuoteName(c)
		switch {
		case c == "c_float":
			q = "CONVERT(varbinary(8), " + q + ")"
		case c == "c_real":
			q = "CONVERT(varbinary(4), " + q + ")"
		case c == "c_json" || c == "c_xml":
			q = "CONVERT(varbinary(max), CONVERT(nvarchar(max), " + q + "))"
		case c == "c_vector":
			q = "CONVERT(varbinary(max), CONVERT(varchar(max), CONVERT(json, " + q + ")))"
		case c == "c_ntext":
			q = "CONVERT(varbinary(max), CONVERT(nvarchar(max), " + q + "))"
		case c == "c_text":
			q = "CONVERT(varbinary(max), CONVERT(varchar(max), " + q + "))"
		case c == "c_variant":
			q = "CONVERT(varbinary(max), CONCAT(CONVERT(nvarchar(50), SQL_VARIANT_PROPERTY(" + q + ", 'BaseType')), '|', CONVERT(nvarchar(50), SQL_VARIANT_PROPERTY(" + q +
				", 'Precision')), '|', CONVERT(nvarchar(50), SQL_VARIANT_PROPERTY(" + q + ", 'Scale')), '|', CONVERT(nvarchar(50), SQL_VARIANT_PROPERTY(" + q +
				", 'MaxLength')), '|', CONVERT(nvarchar(128), SQL_VARIANT_PROPERTY(" + q + ", 'Collation')), '|', CONVERT(nvarchar(max), CONVERT(varbinary(8000), " + q + "), 1)))"
		default:
			q = "CONVERT(varbinary(max), " + q + ")"
		}
		exprs = append(exprs, "ISNULL(CONVERT(varchar(64), HASHBYTES('SHA2_256', "+q+"), 2), 'NULL') AS "+QuoteName(c))
	}
	out := liveRowsAsStrings(t, d, ctx, "SELECT "+strings.Join(exprs, ", ")+" FROM "+table)
	slices.Sort(out)
	return out
}

// TestLiveScriptDataRoundTrip scripts a database's schema and data into an
// empty one, then its data alone into an emptied copy, over a table holding
// every type and the tables that need care, and compares every value.
//
//	go test -tags livedb . -run TestLiveScriptData -v -livedb '...'
func TestLiveScriptDataRoundTrip(t *testing.T) {
	db, ctx, done := liveDBTimeout(t, 180*time.Second)
	defer done()
	src, dropSrc := liveScratchDB(t, db, ctx, "gosmo_data_src_live")
	defer dropSrc()
	dst, dropDst := liveScratchDB(t, db, ctx, "gosmo_data_dst_live")
	defer dropDst()

	defs := []string{"id int IDENTITY(5,3) NOT NULL CONSTRAINT pk_all PRIMARY KEY"}
	cols := []string{"id"}
	var inserts []string
	const bytesVar = "DECLARE @bytes varchar(400) = '', @i int = 1; WHILE @i < 256 BEGIN SET @bytes += CHAR(@i); SET @i += 1 END; "
	for _, c := range liveDataTypes {
		if c.since != 0 && !src.atLeast(c.since) {
			continue
		}
		defs = append(defs, c.name+" "+c.typ)
		cols = append(cols, c.name)
		for _, v := range c.values {
			inserts = append(inserts, bytesVar+"INSERT INTO dbo.all_types ("+c.name+") VALUES ("+v+")")
		}
	}
	defs = append(defs, "rv rowversion", "comp AS id * 2")
	liveExecIn(t, src, ctx,
		`CREATE TYPE dbo.phone FROM varchar(20)`,
		"CREATE TABLE dbo.all_types ("+strings.Join(defs, ", ")+")",
		"INSERT INTO dbo.all_types DEFAULT VALUES; INSERT INTO dbo.all_types DEFAULT VALUES",
	)
	liveExecIn(t, src, ctx, inserts...)
	liveExecIn(t, src, ctx,
		// More than one INSERT's worth, under a filtered index, which needs
		// the SET options.
		`CREATE TABLE dbo.many (id bigint NOT NULL CONSTRAINT pk_many PRIMARY KEY, v varchar(20) NULL, f float NULL, r real NULL)`,
		`CREATE INDEX ix_many ON dbo.many (v) WHERE v IS NOT NULL`,
		`INSERT INTO dbo.many SELECT TOP (2500) ROW_NUMBER() OVER (ORDER BY (SELECT 1)), CASE WHEN a.object_id % 3 = 0 THEN 'x' END,
		   RAND(CHECKSUM(NEWID())) * POWER(CONVERT(float, 10), CHECKSUM(NEWID()) % 300), RAND(CHECKSUM(NEWID())) * POWER(CONVERT(float, 10), CHECKSUM(NEWID()) % 37)
		 FROM sys.all_objects a CROSS JOIN sys.all_objects b`,
		// Named so that the order by name is the wrong one.
		`CREATE TABLE dbo.z_parent (id int NOT NULL CONSTRAINT pk_zp PRIMARY KEY)`,
		`CREATE TABLE dbo.a_child (id int NOT NULL, p int NOT NULL CONSTRAINT fk_child REFERENCES dbo.z_parent (id))`,
		`INSERT INTO dbo.z_parent VALUES (1), (2)`,
		`INSERT INTO dbo.a_child VALUES (1, 2)`,
		`CREATE TABLE dbo.tree (id int NOT NULL CONSTRAINT pk_tree PRIMARY KEY, up int NULL CONSTRAINT fk_tree REFERENCES dbo.tree (id))`,
		`INSERT INTO dbo.tree VALUES (1, 2), (2, NULL)`,
		// Rows an enabled constraint never checked.
		`CREATE TABLE dbo.untrusted (n int NOT NULL, p int NULL)`,
		`INSERT INTO dbo.untrusted VALUES (-1, 99)`,
		`ALTER TABLE dbo.untrusted WITH NOCHECK ADD CONSTRAINT ck_un CHECK (n > 0)`,
		`ALTER TABLE dbo.untrusted WITH NOCHECK ADD CONSTRAINT fk_un FOREIGN KEY (p) REFERENCES dbo.z_parent (id)`,
		`CREATE TABLE dbo.only_rv (rv rowversion)`,
		`INSERT INTO dbo.only_rv DEFAULT VALUES; INSERT INTO dbo.only_rv DEFAULT VALUES`,
		`CREATE TABLE dbo.colset (id int, a int SPARSE, b varchar(5) SPARSE, cs xml COLUMN_SET FOR ALL_SPARSE_COLUMNS)`,
		`INSERT INTO dbo.colset (id, a, b) VALUES (1, 2, 'x'), (2, NULL, NULL)`,
		`CREATE TABLE dbo.temporal (id int NOT NULL CONSTRAINT pk_tmp PRIMARY KEY, v int,
		   s datetime2 GENERATED ALWAYS AS ROW START NOT NULL, e datetime2 GENERATED ALWAYS AS ROW END NOT NULL,
		   PERIOD FOR SYSTEM_TIME (s, e)) WITH (SYSTEM_VERSIONING = ON (HISTORY_TABLE = dbo.temporal_hist))`,
		`INSERT INTO dbo.temporal (id, v) VALUES (1, 1)`,
		`UPDATE dbo.temporal SET v = 2`,
		`CREATE TABLE dbo.audit (n int)`,
		`CREATE TRIGGER dbo.tr_parent ON dbo.z_parent AFTER INSERT AS INSERT INTO dbo.audit SELECT id FROM inserted`,
		`CREATE SCHEMA [odd ]]s]`,
		`CREATE TABLE [odd ]]s].[t'1] ([c]]1] int, [c 2] varchar(5))`,
		`INSERT INTO [odd ]]s].[t'1] VALUES (1, 'x')`,
	)
	tables := map[string][]string{
		"dbo.all_types": cols, "dbo.many": {"id", "v"}, "dbo.z_parent": {"id"}, "dbo.a_child": {"id", "p"},
		"dbo.tree": {"id", "up"}, "dbo.untrusted": {"n", "p"}, "dbo.colset": {"id", "a", "b"}, "dbo.temporal": {"id", "v"},
		"dbo.audit": {"n"}, "[odd ]]s].[t'1]": {"c]1", "c 2"},
	}
	if src.atLeast(SQLServer2017) {
		liveExecIn(t, src, ctx,
			`CREATE TABLE dbo.node (id int) AS NODE`, `CREATE TABLE dbo.edge (w int) AS EDGE`,
			`INSERT INTO dbo.node (id) VALUES (1), (2)`,
			`INSERT INTO dbo.edge ($from_id, $to_id, w) SELECT a.$node_id, b.$node_id, 1 FROM dbo.node a, dbo.node b WHERE a.id < b.id`)
		tables["dbo.node"] = []string{"id"}
	}
	if src.atLeast(SQLServer2022) {
		liveExecIn(t, src, ctx,
			`CREATE TABLE dbo.ledger_a (id int, v int) WITH (LEDGER = ON (APPEND_ONLY = ON))`,
			`INSERT INTO dbo.ledger_a (id, v) VALUES (1, 2)`,
			`CREATE TABLE dbo.ledger_u (id int NOT NULL CONSTRAINT pk_lu PRIMARY KEY, v int) WITH (SYSTEM_VERSIONING = ON, LEDGER = ON)`,
			`INSERT INTO dbo.ledger_u (id, v) VALUES (1, 2)`)
		tables["dbo.ledger_a"], tables["dbo.ledger_u"] = []string{"id", "v"}, []string{"id", "v"}
	}

	compare := func(when string, skip ...string) {
		t.Helper()
		for table, cols := range tables {
			if slices.Contains(skip, table) {
				continue
			}
			want, got := liveDataFingerprint(t, src, ctx, table, cols), liveDataFingerprint(t, dst, ctx, table, cols)
			if len(want) == 0 && table != "dbo.audit" {
				t.Fatalf("the fixture's %s is empty", table)
			}
			if !slices.Equal(want, got) {
				t.Errorf("%s: %s differs: %d rows, want %d", when, table, len(got), len(want))
				for i := range min(len(want), len(got)) {
					w, g := strings.Fields(want[i]), strings.Fields(got[i])
					for j := range min(len(w), len(g)) {
						if w[j] != g[j] {
							t.Logf("  row %d: %s, want %s", i, g[j], w[j])
						}
					}
				}
			}
		}
		// Floats by bits, over random exponents.
		const bits = `SELECT CONVERT(varchar(20), id) + CONVERT(varchar(20), CONVERT(binary(8), f), 1) + CONVERT(varchar(20), CONVERT(binary(4), r), 1) AS b FROM dbo.many ORDER BY id`
		if want, got := liveRowsAsStrings(t, src, ctx, bits), liveRowsAsStrings(t, dst, ctx, bits); !slices.Equal(want, got) {
			t.Errorf("%s: dbo.many's floats differ", when)
		}
		if got := liveScalar(t, dst, ctx, `SELECT COUNT(*) FROM dbo.only_rv`); got != "2" {
			t.Errorf("%s: only_rv has %s rows, want 2", when, got)
		}
		const trust = `SELECT name, is_disabled, is_not_trusted FROM sys.foreign_keys UNION ALL SELECT name, is_disabled, is_not_trusted FROM sys.check_constraints ORDER BY name`
		if want, got := liveRowsAsStrings(t, src, ctx, trust), liveRowsAsStrings(t, dst, ctx, trust); !slices.Equal(want, got) {
			t.Errorf("%s: constraints:\n%s\nwant\n%s", when, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}

	sc := NewScripter(src, DefaultScriptOptions())
	var both bytes.Buffer
	var last DataProgress
	_, res, err := sc.WriteDatabaseObjectsWithData(ctx, &both, ObjectScriptOptions{}, DataScriptOptions{Progress: func(p DataProgress) { last = p }})
	if err != nil {
		t.Fatalf("WriteDatabaseObjectsWithData: %v", err)
	}
	if last.Tables != last.TotalTables || last.Tables != len(res.Tables) || last.Rows != res.Rows() || last.Rows < 2500 {
		t.Errorf("last progress = %+v, result has %d tables, %d rows", last, len(res.Tables), res.Rows())
	}
	for i, l := range strings.Split(both.String(), "\n") {
		if strings.ContainsAny(l, "\r\x00") {
			t.Errorf("line %d holds a raw control character", i+1)
		}
	}
	// The language and date order of the replaying session must not matter.
	livePinnedRun(t, db, ctx, dst.Name, "SET LANGUAGE French\nGO\n"+both.String())
	compare("schema and data")

	// The data alone, into the same tables emptied.
	liveExecIn(t, dst, ctx,
		`DELETE FROM dbo.a_child; DELETE FROM dbo.untrusted; DELETE FROM dbo.z_parent; UPDATE dbo.tree SET up = NULL; DELETE FROM dbo.tree;
		 DELETE FROM dbo.all_types; DELETE FROM dbo.many; DELETE FROM dbo.only_rv; DELETE FROM dbo.colset; DELETE FROM dbo.temporal; DELETE FROM dbo.audit;
		 DELETE FROM [odd ]]s].[t'1]`)
	if src.atLeast(SQLServer2017) {
		liveExecIn(t, dst, ctx, `DELETE FROM dbo.node`)
	}
	notLedger := func(_, name string) bool { return !strings.HasPrefix(name, "ledger_") }
	var alone bytes.Buffer
	res, err = sc.WriteTableData(ctx, &alone, DataScriptOptions{Select: notLedger})
	if err != nil {
		t.Fatalf("WriteTableData: %v", err)
	}
	livePinnedRun(t, db, ctx, dst.Name, alone.String())
	compare("data alone", "dbo.audit")
	if got := liveScalar(t, dst, ctx, `SELECT COUNT(*) FROM dbo.audit`); got != "2" {
		t.Errorf("the trigger wrote %s rows, want 2: it stays enabled", got)
	}
	want := []string{"trigger [tr_parent] fires", "[fk_tree] of [dbo].[tree] is part of a cycle", "history rows of table [dbo].[temporal], in [dbo].[temporal_hist]"}
	if src.atLeast(SQLServer2017) {
		want = append(want, "data of table [dbo].[edge] is not scripted", "node table [dbo].[node]")
	}
	for _, w := range want {
		if !slices.ContainsFunc(res.Warnings, func(s string) bool { return strings.Contains(s, w) }) || !strings.Contains(alone.String(), w) {
			t.Errorf("no warning %q in the result and the script: %q", w, res.Warnings)
		}
	}
}

// TestLiveScriptDataMaskedAndFiltered: a login that would read masked values
// gets no script of them, and one behind a row filter a warning.
func TestLiveScriptDataMaskedAndFiltered(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()
	src, drop := liveScratchDB(t, db, ctx, "gosmo_data_mask_live")
	defer drop()
	const login, pass = "gosmo_data_mask_live", "gosmo!Data1x"
	liveDropLogin(t, db, login)
	defer liveDropLogin(t, db, login)
	if _, err := db.ExecContext(ctx, "CREATE LOGIN "+login+" WITH PASSWORD = '"+pass+"', CHECK_POLICY = OFF; GRANT VIEW SERVER STATE TO "+login); err != nil {
		t.Fatal(err)
	}
	liveExecIn(t, src, ctx,
		`CREATE USER gosmo_data_mask_live FOR LOGIN gosmo_data_mask_live`,
		`CREATE TABLE dbo.masked (id int, [e x] varchar(30) MASKED WITH (FUNCTION = 'default()'))`,
		`INSERT INTO dbo.masked VALUES (1, 'secret')`,
		`CREATE TABLE dbo.rls (id int)`, `INSERT INTO dbo.rls VALUES (1), (2)`,
		`CREATE FUNCTION dbo.fn_rls(@id int) RETURNS TABLE WITH SCHEMABINDING AS RETURN SELECT 1 AS ok WHERE @id = 1`,
		`CREATE SECURITY POLICY dbo.pol ADD FILTER PREDICATE dbo.fn_rls(id) ON dbo.rls WITH (STATE = ON)`,
		`GRANT SELECT TO gosmo_data_mask_live`)
	script := func() (*DataScript, string) {
		t.Helper()
		as := liveOpenAs(t, login, pass)
		defer as.Close()
		srv, err := NewServer(ctx, as)
		if err != nil {
			t.Fatal(err)
		}
		var sb strings.Builder
		res, err := NewScripter(srv.DatabaseRef(src.Name), DefaultScriptOptions()).WriteTableData(ctx, &sb, DataScriptOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return res, sb.String()
	}
	note := func(res *DataScript) string {
		for _, tb := range res.Tables {
			if tb.Name == "masked" {
				return tb.Note
			}
		}
		return "absent"
	}
	res, text := script()
	if !strings.Contains(note(res), "UNMASK") || strings.Contains(text, "INSERT INTO [dbo].[masked]") {
		t.Errorf("masked: note %q\n%s", note(res), text)
	}
	if !strings.Contains(text, "this login cannot see a security policy") {
		t.Errorf("no warning that a policy would be invisible:\n%s", text)
	}
	liveExecIn(t, src, ctx, `GRANT VIEW DEFINITION TO gosmo_data_mask_live`)
	if _, text = script(); !strings.Contains(text, "a security policy filters table [dbo].[rls]") || strings.Contains(text, "this login cannot see") {
		t.Errorf("with VIEW DEFINITION, no row-filter warning:\n%s", text)
	}
	grant := `GRANT UNMASK TO gosmo_data_mask_live`
	if src.atLeast(SQLServer2022) {
		grant = `GRANT UNMASK ON dbo.masked([e x]) TO gosmo_data_mask_live`
	}
	liveExecIn(t, src, ctx, grant)
	if res, text = script(); note(res) != "" || !strings.Contains(text, "N'secret'") {
		t.Errorf("with UNMASK: note %q\n%s", note(res), text)
	}
}

// TestLiveScriptDatabaseObjectsSelected scripts part of a database: the
// listing, the warning for each kind of reference to what was left out, and a
// replay of a selection that is complete.
func TestLiveScriptDatabaseObjectsSelected(t *testing.T) {
	db, ctx, done := liveDBTimeout(t, 90*time.Second)
	defer done()
	src, dropSrc := liveScratchDB(t, db, ctx, "gosmo_sel_src_live")
	defer dropSrc()
	dst, dropDst := liveScratchDB(t, db, ctx, "gosmo_sel_dst_live")
	defer dropDst()
	liveExecIn(t, src, ctx,
		`CREATE SCHEMA app`,
		`CREATE PARTITION FUNCTION sel_pf (int) AS RANGE RIGHT FOR VALUES (1)`,
		`CREATE PARTITION SCHEME sel_ps AS PARTITION sel_pf ALL TO ([PRIMARY])`,
		`CREATE TYPE app.code FROM varchar(10)`,
		`CREATE TABLE app.p (id int NOT NULL CONSTRAINT pk_p PRIMARY KEY)`,
		`CREATE TABLE app.c (id int NOT NULL, x app.code, p int CONSTRAINT fk_c REFERENCES app.p (id)) ON sel_ps (id)`,
		`CREATE VIEW app.v AS SELECT id FROM app.p`,
		`CREATE PROCEDURE app.pr AS SELECT id FROM app.v`,
		`CREATE TRIGGER app.tr ON app.c AFTER INSERT AS SELECT id FROM app.v`,
		`CREATE TABLE app.t (id int NOT NULL CONSTRAINT pk_t PRIMARY KEY, s datetime2 GENERATED ALWAYS AS ROW START NOT NULL,
		   e datetime2 GENERATED ALWAYS AS ROW END NOT NULL, PERIOD FOR SYSTEM_TIME (s, e)) WITH (SYSTEM_VERSIONING = ON (HISTORY_TABLE = app.t_hist))`,
		`CREATE VIEW app.vh AS SELECT id FROM app.t_hist`,
		`CREATE ROLE sel_r`, `GRANT SELECT ON app.p TO sel_r`, `GRANT SELECT ON app.c TO sel_r`)
	sc := NewScripter(src, DefaultScriptOptions())

	list, err := sc.ListDatabaseObjects(ctx, ObjectScriptOptions{})
	if err != nil {
		t.Fatal(err)
	}
	full, err := sc.ScriptDatabaseObjectList(ctx, ObjectScriptOptions{})
	if err != nil {
		t.Fatal(err)
	}
	names := func(objs []ScriptedObject) []string {
		var out []string
		for _, o := range objs {
			out = append(out, fmt.Sprintf("%s %s.%s.%s", o.Kind, o.Schema, o.Table, o.Name))
		}
		slices.Sort(out)
		return out
	}
	if got, want := names(list), names(full.Objects); !slices.Equal(got, want) {
		t.Errorf("listed\n%s\nscripted\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	only := func(keep ...string) ObjectScriptOptions {
		return ObjectScriptOptions{IncludePermissions: true, Select: func(o ScriptedObject) bool { return slices.Contains(keep, o.Name) }}
	}
	res, err := sc.ScriptDatabaseObjectList(ctx, only("c", "fk_c", "tr", "pr", "vh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{
		"table [app].[c] needs type [app].[code], which is not selected",
		"table [app].[c] needs partition scheme [sel_ps], which is not selected",
		"foreign key [app].[fk_c] on [app].[c] needs table [app].[p], which is not selected",
		"procedure [app].[pr] references view [app].[v], which is not selected",
		"trigger [app].[tr] on [app].[c] references view [app].[v], which is not selected",
		"view [app].[vh] needs table [app].[t], which is not selected",
	} {
		if !slices.Contains(res.Warnings, w) {
			t.Errorf("no warning %q in\n%s", w, strings.Join(res.Warnings, "\n"))
		}
	}
	text := res.String()
	if strings.Contains(text, "\nGRANT SELECT ON OBJECT::[app].[p]") || !strings.Contains(text, "\nGRANT SELECT ON OBJECT::[app].[c]") {
		t.Errorf("a GRANT on an unselected table is a comment, one on a selected table is not:\n%s", text)
	}
	noSchema := only("p")
	noSchema.IncludePermissions = false
	if res, err = sc.ScriptDatabaseObjectList(ctx, noSchema); err != nil {
		t.Fatal(err)
	}
	if want := []string{"schema [app] is not selected; selected objects in it: 1"}; !slices.Equal(res.Warnings, want) {
		t.Errorf("warnings = %q, want %q", res.Warnings, want)
	}

	complete := only("app", "p", "v", "pr")
	complete.IncludePermissions = false
	if res, err = sc.ScriptDatabaseObjectList(ctx, complete); err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 0 || len(res.Objects) != 4 {
		t.Errorf("a complete selection: %d objects, warnings %q", len(res.Objects), res.Warnings)
	}
	livePinnedRun(t, db, ctx, dst.Name, res.String())
}

// TestLiveScriptDataMemoryOptimized replays data into memory-optimized tables,
// a foreign key cycle among them.
func TestLiveScriptDataMemoryOptimized(t *testing.T) {
	db, ctx, done := liveDBTimeout(t, 120*time.Second)
	defer done()
	src, drop := liveScratchDB(t, db, ctx, "gosmo_data_mo_live")
	defer drop()
	addMemoryOptimizedFilegroup(t, db, ctx, src)
	liveExecMemoryOptimized(t, src, ctx,
		`CREATE TABLE dbo.m (id int IDENTITY NOT NULL CONSTRAINT pk_m PRIMARY KEY NONCLUSTERED, up int NULL CONSTRAINT fk_m REFERENCES dbo.m (id), v nvarchar(max)) WITH (MEMORY_OPTIMIZED = ON)`,
		`INSERT INTO dbo.m (up, v) VALUES (NULL, N'a')`, `INSERT INTO dbo.m (up, v) VALUES (1, N'b')`)
	var sb strings.Builder
	if _, err := NewScripter(src, DefaultScriptOptions()).WriteTableData(ctx, &sb, DataScriptOptions{}); err != nil {
		t.Fatal(err)
	}
	liveExecMemoryOptimized(t, src, ctx, `DELETE FROM dbo.m WHERE id = 2`, `DELETE FROM dbo.m`)
	livePinnedRun(t, db, ctx, src.Name, sb.String())
	if got := liveScalar(t, src, ctx, `SELECT SUM(id * 10 + ISNULL(up, 0)) FROM dbo.m`); got != "31" {
		t.Errorf("replayed sum = %s, want 31\n%s", got, sb.String())
	}
}

func addMemoryOptimizedFilegroup(t *testing.T, db *sql.DB, ctx context.Context, d *Database) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `DECLARE @p nvarchar(400) = CONVERT(nvarchar(400), SERVERPROPERTY('InstanceDefaultDataPath'));
EXEC ('ALTER DATABASE [`+d.Name+`] ADD FILEGROUP mo CONTAINS MEMORY_OPTIMIZED_DATA;
ALTER DATABASE [`+d.Name+`] ADD FILE (NAME = mo, FILENAME = ''' + @p + '`+d.Name+`_mo'') TO FILEGROUP mo')`); err != nil {
		t.Fatal(err)
	}
}
