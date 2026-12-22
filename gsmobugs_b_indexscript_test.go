//go:build livedb && (gsmobugs || gsmobugs_b)

// GSMO-08, GSMO-09, GSMO-11: ScriptIndex (the standalone index script) must
// recreate the index it was read from. Each test scripts the index, runs the
// script against a new, equivalent table (or the same one after a DROP), and
// compares the catalog of the result with the original — an oracle that
// shares no SQL with gosmo.
package gosmo

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// gsmobGraphIndexColumns renders an index's key and included columns as the
// catalog has them, each graph internal column named by its graph_type_desc
// (whose name carries a per-table GUID), so two equivalent tables compare
// equal.
const gsmobGraphIndexColumns = `
SELECT i.name + ':' + STRING_AGG(
         CASE WHEN ic.is_included_column = 1 THEN N'+' ELSE N'' END
         + ISNULL(c.graph_type_desc COLLATE DATABASE_DEFAULT, c.name), N',')
         WITHIN GROUP (ORDER BY ic.is_included_column, ic.key_ordinal, ic.index_column_id)
FROM   sys.indexes i
JOIN   sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id
JOIN   sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
WHERE  i.object_id = OBJECT_ID(@p1) AND i.name = @p2
GROUP  BY i.name`

// TestGSMO08_ScriptIndexUsesGraphPseudoColumns: an index on a graph table
// scripted alone named the internal columns (from_obj_id_<GUID>, ...), which
// do not exist on any other table: Msg 1911 on replay.
func TestGSMO08_ScriptIndexUsesGraphPseudoColumns(t *testing.T) {
	db, ctx, d := gsmobHealthClinic(t, 2*time.Minute)
	if major := d.serverMajorVersion(); major != 0 && major < int(SQLServer2017) {
		t.Skipf("major %d has no graph tables", major)
	}
	s := gsmobSchema(t, ctx, db, "graph")
	q := func(n string) string { return QuoteName(s) + "." + QuoteName(n) }
	gsmoExec(t, ctx, db,
		"CREATE TABLE "+q("NodeSrc")+" (name nvarchar(50) NULL) AS NODE",
		"CREATE TABLE "+q("NodeDst")+" (name nvarchar(50) NULL) AS NODE",
		"CREATE TABLE "+q("EdgeSrc")+" (w int NULL) AS EDGE",
		"CREATE TABLE "+q("EdgeDst")+" (w int NULL) AS EDGE",
		"CREATE INDEX ix_from_to ON "+q("EdgeSrc")+" ($from_id, $to_id)",
		"CREATE INDEX ix_from_w ON "+q("EdgeSrc")+" ($from_id, w) INCLUDE ($to_id)",
		"CREATE INDEX ix_node_name ON "+q("NodeSrc")+" ($node_id, name)",
	)
	for _, tc := range []struct{ src, dst, index string }{
		{"EdgeSrc", "EdgeDst", "ix_from_to"},
		{"EdgeSrc", "EdgeDst", "ix_from_w"},
		{"NodeSrc", "NodeDst", "ix_node_name"},
	} {
		t.Run(tc.index, func(t *testing.T) {
			script, err := gsmobScripter(d, ScriptCreate).ScriptIndex(ctx, s, tc.src, tc.index)
			if err != nil {
				t.Fatalf("ScriptIndex: %v", err)
			}
			replay := strings.ReplaceAll(script, "."+QuoteName(tc.src), "."+QuoteName(tc.dst))
			if batch, err := gsmobRunScript(ctx, db, replay); err != nil {
				t.Fatalf("GSMO-08: standalone script of %s does not run on the equivalent table %s: %v\nfailing batch:\n%s\nscript:\n%s",
					tc.index, tc.dst, err, batch, script)
			}
			want := liveRowsAsStrings(t, d, ctx, gsmobGraphIndexColumns, s+"."+tc.src, tc.index)
			got := liveRowsAsStrings(t, d, ctx, gsmobGraphIndexColumns, s+"."+tc.dst, tc.index)
			if !slices.Equal(got, want) {
				t.Errorf("GSMO-08: replayed %s columns differ\n got %v\nwant %v", tc.index, got, want)
			}
		})
	}
}

// gsmobXMLIndexCompression is each XML index's XML_COMPRESSION as the server
// stores it: on the partitions of the internal node table
// (sys.internal_tables.parent_id/parent_minor_id = the table and its primary
// XML index), whose clustered index is the primary XML index and whose other
// indexes carry the secondary XML indexes' names.
const gsmobXMLIndexCompression = `
SELECT CASE WHEN ii.index_id = 1 THEN xi.name ELSE ii.name END + '=' + CAST(p.xml_compression AS varchar(1))
FROM   sys.indexes xi
JOIN   sys.internal_tables it ON it.parent_id = xi.object_id AND it.parent_minor_id = xi.index_id
JOIN   sys.indexes ii ON ii.object_id = it.object_id
JOIN   sys.partitions p ON p.object_id = ii.object_id AND p.index_id = ii.index_id
WHERE  xi.object_id = OBJECT_ID(@p1) AND xi.type = 3
ORDER  BY 1`

// TestGSMO09_ScriptIndexKeepsXMLCompression: primary and secondary XML
// indexes created WITH (XML_COMPRESSION = ON) on a table whose own data is
// not XML-compressed were scripted without the option.
func TestGSMO09_ScriptIndexKeepsXMLCompression(t *testing.T) {
	db, ctx, d := gsmobHealthClinic(t, 2*time.Minute)
	if major := d.serverMajorVersion(); major != 0 && major < int(SQLServer2022) {
		t.Skipf("major %d has no XML_COMPRESSION", major)
	}
	s := gsmobSchema(t, ctx, db, "xmlc")
	q := func(n string) string { return QuoteName(s) + "." + QuoteName(n) }
	for _, n := range []string{"XSrc", "XDst"} {
		gsmoExec(t, ctx, db, "CREATE TABLE "+q(n)+" (id int NOT NULL CONSTRAINT "+QuoteName("pk_"+n)+" PRIMARY KEY CLUSTERED, x xml NULL)")
	}
	gsmoExec(t, ctx, db,
		"INSERT "+q("XSrc")+" VALUES (1, N'<a><b>1</b></a>'), (2, N'<a><b>2</b></a>')",
		"CREATE PRIMARY XML INDEX pxi ON "+q("XSrc")+" (x) WITH (XML_COMPRESSION = ON)",
		"CREATE XML INDEX sxi_path ON "+q("XSrc")+" (x) USING XML INDEX pxi FOR PATH WITH (XML_COMPRESSION = ON)",
	)
	want := liveRowsAsStrings(t, d, ctx, gsmobXMLIndexCompression, s+".XSrc")
	if !slices.Equal(want, []string{"=pxi=1", "=sxi_path=1"}) {
		t.Fatalf("precondition: source XML compression = %v", want)
	}
	for _, name := range []string{"pxi", "sxi_path"} {
		script, err := gsmobScripter(d, ScriptCreate).ScriptIndex(ctx, s, "XSrc", name)
		if err != nil {
			t.Fatalf("ScriptIndex %s: %v", name, err)
		}
		if !strings.Contains(script, "XML_COMPRESSION = ON") {
			t.Errorf("GSMO-09: ScriptIndex(%s) has no XML_COMPRESSION = ON:\n%s", name, script)
		}
		replay := strings.ReplaceAll(script, "."+QuoteName("XSrc"), "."+QuoteName("XDst"))
		if batch, err := gsmobRunScript(ctx, db, replay); err != nil {
			t.Fatalf("replay %s: %v\n%s", name, err, batch)
		}
	}
	if got := liveRowsAsStrings(t, d, ctx, gsmobXMLIndexCompression, s+".XDst"); !slices.Equal(got, want) {
		t.Errorf("GSMO-09: XML index compression after replaying ScriptIndex\n got %v\nwant %v", got, want)
	}
}

// gsmobHashIndex is a memory-optimized table's hash indexes with their
// bucket counts, from sys.hash_indexes.
const gsmobHashIndex = `
SELECT h.name + ':' + h.type_desc COLLATE DATABASE_DEFAULT + ':' + CAST(h.bucket_count AS varchar(20))
FROM   sys.hash_indexes h WHERE h.object_id = OBJECT_ID(@p1) ORDER BY 1`

// TestGSMO11_ScriptIndexMemoryOptimizedHash: a hash index of a
// memory-optimized table scripted alone came out as disk DDL (CREATE INDEX
// without HASH or BUCKET_COUNT, DROP INDEX ... ON), which such a table
// refuses: it takes ALTER TABLE ... ADD/DROP INDEX. ErrUnsupported in place of
// a script is also an accepted fix.
//
// The memory-optimized filegroup is never added to HealthClinic: the test
// runs in a throwaway database it drops afterwards.
func TestGSMO11_ScriptIndexMemoryOptimizedHash(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 3*time.Minute)
	t.Cleanup(done)
	var dataPath string
	if err := db.QueryRowContext(ctx, `SELECT CONVERT(nvarchar(260), SERVERPROPERTY('InstanceDefaultDataPath'))`).Scan(&dataPath); err != nil {
		t.Fatalf("data path: %v", err)
	}
	// The filegroup is declared in CREATE DATABASE: on this Express instance
	// ALTER DATABASE ... ADD FILEGROUP ... MEMORY_OPTIMIZED_DATA is refused
	// under the default AUTO_CLOSE (Msg 10794), and ADD FILE to it with
	// AUTO_CLOSE off fails with Msg 35221.
	n := gsmoName("b_xtp")
	gsmoExec(t, ctx, db, "CREATE DATABASE "+QuoteName(n)+
		" ON PRIMARY (NAME = "+QuoteName(n+"_d")+", FILENAME = '"+dataPath+n+".mdf'),"+
		" FILEGROUP MOG CONTAINS MEMORY_OPTIMIZED_DATA (NAME = "+QuoteName(n+"_mo")+", FILENAME = '"+dataPath+n+"_mo')"+
		" LOG ON (NAME = "+QuoteName(n+"_l")+", FILENAME = '"+dataPath+n+".ldf')")
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		db.ExecContext(c, "ALTER DATABASE "+QuoteName(n)+" SET SINGLE_USER WITH ROLLBACK IMMEDIATE")
		if _, err := db.ExecContext(c, "DROP DATABASE "+QuoteName(n)); err != nil {
			t.Errorf("cleanup: drop database %s: %v", n, err)
		}
	})
	d, err := liveServer(t, db, ctx).DatabaseByName(ctx, n)
	if err != nil {
		t.Fatalf("DatabaseByName %s: %v", n, err)
	}
	for _, tbl := range []string{"m_dc", "m_drop"} {
		liveExecMemoryOptimized(t, d, ctx, fmt.Sprintf(`CREATE TABLE dbo.%s (
    id int NOT NULL CONSTRAINT pk_%s PRIMARY KEY NONCLUSTERED,
    v  int NOT NULL,
    INDEX ix_h HASH (v) WITH (BUCKET_COUNT = 1024)
) WITH (MEMORY_OPTIMIZED = ON, DURABILITY = SCHEMA_ONLY)`, tbl, tbl))
	}
	want := liveRowsAsStrings(t, d, ctx, gsmobHashIndex, "dbo.m_dc")
	if len(want) != 1 || !strings.Contains(want[0], ":1024") {
		t.Fatalf("precondition: hash indexes = %v", want)
	}

	runIn := func(script string) error {
		for _, batch := range splitGoBatches(script) {
			if _, err := d.exec(ctx, batch); err != nil {
				skipOnHostMemory(t, err)
				return fmt.Errorf("%w\nfailing batch:\n%s", err, batch)
			}
		}
		return nil
	}
	script := func(tbl string, v ScriptVerb) (string, bool) {
		s, err := gsmobScripter(d, v).ScriptIndex(ctx, "dbo", tbl, "ix_h")
		if errors.Is(err, ErrUnsupported) {
			return "", false
		}
		if err != nil {
			t.Fatalf("ScriptIndex %s: %v", tbl, err)
		}
		return s, true
	}

	t.Run("DropAndCreate", func(t *testing.T) {
		s, ok := script("m_dc", ScriptDropAndCreate)
		if !ok {
			return
		}
		if err := runIn(s); err != nil {
			t.Fatalf("GSMO-11: DROP+CREATE script of a hash index does not run on the memory-optimized table: %v\nscript:\n%s", err, s)
		}
		if got := liveRowsAsStrings(t, d, ctx, gsmobHashIndex, "dbo.m_dc"); !slices.Equal(got, want) {
			t.Errorf("GSMO-11: after DROP+CREATE hash indexes\n got %v\nwant %v\nscript:\n%s", got, want, s)
		}
	})
	t.Run("Drop then Create", func(t *testing.T) {
		create, okC := script("m_drop", ScriptCreate)
		dropS, okD := script("m_drop", ScriptDrop)
		if !okD {
			// ErrUnsupported in place of an unusable script is an accepted fix.
			liveExecMemoryOptimized(t, d, ctx, "ALTER TABLE dbo.m_drop DROP INDEX ix_h")
		} else if err := runIn(dropS); err != nil {
			t.Errorf("GSMO-11: DROP script of a hash index does not run on the memory-optimized table: %v\nscript:\n%s", err, dropS)
			// Drop it the XTP way so CREATE is still checked on its own.
			liveExecMemoryOptimized(t, d, ctx, "ALTER TABLE dbo.m_drop DROP INDEX ix_h")
		}
		if got := liveRowsAsStrings(t, d, ctx, gsmobHashIndex, "dbo.m_drop"); len(got) != 0 {
			t.Errorf("GSMO-11: after DROP hash indexes = %v, want none", got)
		}
		if !okC {
			return
		}
		if err := runIn(create); err != nil {
			t.Fatalf("GSMO-11: CREATE script of a hash index does not run on the memory-optimized table: %v\nscript:\n%s", err, create)
		}
		if got := liveRowsAsStrings(t, d, ctx, gsmobHashIndex, "dbo.m_drop"); !slices.Equal(got, want) {
			t.Errorf("GSMO-11: after CREATE hash indexes\n got %v\nwant %v\nscript:\n%s", got, want, create)
		}
	})
}
