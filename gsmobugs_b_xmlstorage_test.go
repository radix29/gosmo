//go:build livedb && (gsmobugs || gsmobugs_b)

// GSMO-26: Index.StorageInfo joined sys.partitions on the XML index's own
// (object_id, index_id), which owns no partition, and reported a populated
// XML index as 0 KB with no allocation units. The storage lives in the
// internal node table (sys.internal_tables.parent_id/parent_minor_id).
//
// TestPerfGSMO26_StorageReads is the before/after baseline for the fix: it
// must not bring back the quadratic join reverted in 88229b0 (PERF-01).
package gosmo

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// gsmobXMLIndexPages is the oracle: used and reserved pages of an XML index
// from sys.dm_db_partition_stats over the internal node table, found through
// sys.internal_tables. The primary XML index is the node table's clustered
// index (index_id 1); a secondary is the node table's index of the same name.
// whole adds the node table's other indexes, for the primary, so the
// expected figure covers either reading of "the primary's storage".
const gsmobXMLIndexPages = `
SELECT ISNULL(SUM(CASE WHEN ii.index_id = 1 OR ii.name = xi.name THEN ps.used_page_count END), 0) * 8,
       ISNULL(SUM(CASE WHEN ii.index_id = 1 OR ii.name = xi.name THEN ps.reserved_page_count END), 0) * 8,
       ISNULL(SUM(ps.used_page_count), 0) * 8,
       ISNULL(SUM(ps.reserved_page_count), 0) * 8
FROM   sys.indexes xi
LEFT   JOIN sys.xml_indexes x ON x.object_id = xi.object_id AND x.index_id = xi.index_id
JOIN   sys.internal_tables it ON it.parent_id = xi.object_id
                             AND it.parent_minor_id = ISNULL(x.using_xml_index_id, xi.index_id)
JOIN   sys.indexes ii ON ii.object_id = it.object_id
                     AND (x.using_xml_index_id IS NULL OR ii.name = xi.name)
JOIN   sys.dm_db_partition_stats ps ON ps.object_id = ii.object_id AND ps.index_id = ii.index_id
WHERE  xi.object_id = OBJECT_ID(@p1) AND xi.name = @p2`

func TestGSMO26_StorageInfoCountsXMLIndexPages(t *testing.T) {
	db, ctx, d := gsmobHealthClinic(t, 3*time.Minute)
	s := gsmobSchema(t, ctx, db, "xmls")
	tbl := QuoteName(s) + ".X"
	gsmoExec(t, ctx, db,
		"CREATE TABLE "+tbl+" (id int NOT NULL CONSTRAINT pk_x PRIMARY KEY CLUSTERED, x xml NULL)",
		"INSERT "+tbl+` SELECT TOP (128) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)),
		   (SELECT TOP (200) o.name AS n, o.object_id AS i, o.type_desc AS t FROM sys.all_objects o FOR XML PATH('r'), ROOT('root'), TYPE)
		 FROM sys.all_objects`,
		"CREATE PRIMARY XML INDEX pxi ON "+tbl+" (x)",
		"CREATE XML INDEX sxi_path ON "+tbl+" (x) USING XML INDEX pxi FOR PATH",
	)
	table, err := d.TableByName(ctx, s, "X")
	if err != nil {
		t.Fatalf("TableByName: %v", err)
	}
	for _, name := range []string{"pxi", "sxi_path"} {
		t.Run(name, func(t *testing.T) {
			var used, reserved, usedAll, reservedAll int64
			if err := db.QueryRowContext(ctx, gsmobXMLIndexPages, s+".X", name).Scan(&used, &reserved, &usedAll, &reservedAll); err != nil {
				t.Fatalf("oracle: %v", err)
			}
			if used <= 0 {
				t.Fatalf("precondition: oracle used KB for %s = %d, want > 0", name, used)
			}
			idx, err := table.IndexByName(ctx, name)
			if err != nil {
				t.Fatalf("IndexByName: %v", err)
			}
			info, err := idx.StorageInfo(ctx)
			if err != nil {
				t.Fatalf("StorageInfo: %v", err)
			}
			okIdx := info.UsedKB == used && info.ReservedKB == reserved
			okAll := name == "pxi" && info.UsedKB == usedAll && info.ReservedKB == reservedAll
			if !okIdx && !okAll {
				alt := ""
				if name == "pxi" {
					alt = fmt.Sprintf("; the primary may also count the whole node table %d/%d", usedAll, reservedAll)
				}
				t.Errorf("GSMO-26: StorageInfo(%s) UsedKB/ReservedKB got %d/%d, want %d/%d (its node-table index via sys.internal_tables%s)",
					name, info.UsedKB, info.ReservedKB, used, reserved, alt)
			}
			var sum int64
			for _, a := range info.Allocations {
				sum += a.UsedKB
			}
			if len(info.Allocations) == 0 || sum != info.UsedKB {
				t.Errorf("GSMO-26: StorageInfo(%s) Allocations got %+v (sum %d KB), want non-empty and summing to UsedKB %d",
					name, info.Allocations, sum, info.UsedKB)
			}
		})
	}
	t.Run("rowstore control", func(t *testing.T) {
		var used, reserved int64
		if err := db.QueryRowContext(ctx, `SELECT SUM(used_page_count) * 8, SUM(reserved_page_count) * 8
FROM sys.dm_db_partition_stats WHERE object_id = OBJECT_ID(@p1) AND index_id = 1`, s+".X").Scan(&used, &reserved); err != nil {
			t.Fatalf("oracle: %v", err)
		}
		idx, err := table.IndexByName(ctx, "pk_x")
		if err != nil {
			t.Fatalf("IndexByName: %v", err)
		}
		info, err := idx.StorageInfo(ctx)
		if err != nil || info.UsedKB != used || info.ReservedKB != reserved || info.RowCount != 128 {
			t.Errorf("StorageInfo(pk_x) = %+v, %v; want UsedKB/ReservedKB %d/%d, RowCount 128", info, err, used, reserved)
		}
	})
}

// TestPerfGSMO26_StorageReads measures the four storage reads that share
// allocationUnitContainer on the volume of 88229b0: about 2000 tables, one
// with 1000 columns and 498 indexes, plus 10 tables with a primary and a
// secondary XML index. It only measures and logs PERF lines.
func TestPerfGSMO26_StorageReads(t *testing.T) {
	db, ctx, d := gsmobHealthClinic(t, 30*time.Minute)
	s := gsmobSchema(t, ctx, db, "perf26")
	start := time.Now()

	const small, xmlTables = 1989, 10
	gsmoExec(t, ctx, db, fmt.Sprintf(`
DECLARE @i int = 1, @s nvarchar(max), @sch sysname = N'%s';
WHILE @i <= %d
BEGIN
    SET @s = N'CREATE TABLE ' + QUOTENAME(@sch) + N'.' + QUOTENAME(N't' + CAST(@i AS nvarchar(10)))
           + N' (id int NOT NULL PRIMARY KEY, v int NULL); INSERT ' + QUOTENAME(@sch) + N'.'
           + QUOTENAME(N't' + CAST(@i AS nvarchar(10))) + N' VALUES (1, 1);';
    EXEC (@s);
    SET @i += 1;
END`, s, small))

	// The wide table: id + c1..c999 = 1000 columns; PK + 497 indexes = 498.
	cols := make([]string, 0, 1000)
	cols = append(cols, "id int NOT NULL CONSTRAINT pk_wide PRIMARY KEY CLUSTERED")
	for i := 1; i <= 999; i++ {
		cols = append(cols, fmt.Sprintf("c%d int NULL", i))
	}
	wide := QuoteName(s) + ".Wide"
	gsmoExec(t, ctx, db, "CREATE TABLE "+wide+" ("+strings.Join(cols, ", ")+")",
		"INSERT "+wide+" (id, c1, c250) SELECT TOP (1000) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)), 1, 2 FROM sys.all_objects")
	var ix strings.Builder
	for i := 1; i <= 497; i++ {
		fmt.Fprintf(&ix, "CREATE INDEX ix_c%d ON %s (c%d);\n", i, wide, i)
	}
	gsmoExec(t, ctx, db, ix.String())

	for i := 1; i <= xmlTables; i++ {
		x := fmt.Sprintf("%s.Xml%d", QuoteName(s), i)
		gsmoExec(t, ctx, db,
			"CREATE TABLE "+x+" (id int NOT NULL PRIMARY KEY CLUSTERED, x xml NULL)",
			"INSERT "+x+` SELECT TOP (64) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)),
			   (SELECT TOP (50) o.name AS n, o.object_id AS i FROM sys.all_objects o FOR XML PATH('r'), ROOT('root'), TYPE)
			 FROM sys.all_objects`,
			fmt.Sprintf("CREATE PRIMARY XML INDEX pxi_%d ON %s (x)", i, x),
			fmt.Sprintf("CREATE XML INDEX sxi_%d ON %s (x) USING XML INDEX pxi_%d FOR PATH", i, x, i))
	}
	n := gsmoCount(t, ctx, db, "SELECT COUNT(*) FROM sys.tables WHERE schema_id = SCHEMA_ID(@p1)", s)
	nIdx := gsmoCount(t, ctx, db, "SELECT COUNT(*) FROM sys.indexes WHERE object_id = OBJECT_ID(@p1)", s+".Wide")
	nCol := gsmoCount(t, ctx, db, "SELECT COUNT(*) FROM sys.columns WHERE object_id = OBJECT_ID(@p1)", s+".Wide")
	all := gsmoCount(t, ctx, db, "SELECT COUNT(*) FROM sys.tables")
	t.Logf("fixture: %d tables in %s (%d in database), Wide has %d columns and %d indexes, %d XML tables; setup %v",
		n, s, all, nCol, nIdx, xmlTables, time.Since(start).Round(time.Second))

	wt, err := d.TableByName(ctx, s, "Wide")
	if err != nil {
		t.Fatalf("TableByName Wide: %v", err)
	}
	wideIdx, err := wt.IndexByName(ctx, "ix_c250")
	if err != nil {
		t.Fatalf("IndexByName ix_c250: %v", err)
	}
	xt, err := d.TableByName(ctx, s, "Xml1")
	if err != nil {
		t.Fatalf("TableByName Xml1: %v", err)
	}
	xmlIdx, err := xt.IndexByName(ctx, "pxi_1")
	if err != nil {
		t.Fatalf("IndexByName pxi_1: %v", err)
	}

	gsmoMeasure(t, "GSMO-26", "Index.StorageInfo(wide ix_c250)", func() error { _, err := wideIdx.StorageInfo(ctx); return err })
	gsmoMeasure(t, "GSMO-26", "Index.StorageInfo(primary XML pxi_1)", func() error { _, err := xmlIdx.StorageInfo(ctx); return err })
	gsmoMeasure(t, "GSMO-26", "Table.SpaceUsed(wide)", func() error { _, err := wt.SpaceUsed(ctx); return err })
	gsmoMeasure(t, "GSMO-26", "Database.TableSpaceUsedAll", func() error { _, err := d.TableSpaceUsedAll(ctx); return err })
	gsmoMeasure(t, "GSMO-26", "Database.TableSizes", func() error { _, err := d.TableSizes(ctx); return err })
}

// TestGSMO26_StorageInfoSameThroughIndexRefAndIndexByName checks that an
// IndexRef, whose type is unknown, reads the same storage as the same index
// read through IndexByName, whose type is known: StorageInfo picks its query
// by the known type, so both paths must agree for rowstore and XML indexes.
func TestGSMO26_StorageInfoSameThroughIndexRefAndIndexByName(t *testing.T) {
	db, ctx, d := gsmobHealthClinic(t, 3*time.Minute)
	s := gsmobSchema(t, ctx, db, "xref")
	tbl := QuoteName(s) + ".X"
	gsmoExec(t, ctx, db,
		"CREATE TABLE "+tbl+" (id int NOT NULL CONSTRAINT pk_x PRIMARY KEY CLUSTERED, x xml NULL, v int NULL)",
		"INSERT "+tbl+` SELECT TOP (128) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)),
		   (SELECT TOP (200) o.name AS n, o.object_id AS i FROM sys.all_objects o FOR XML PATH('r'), ROOT('root'), TYPE), 1
		 FROM sys.all_objects`,
		"CREATE INDEX ix_v ON "+tbl+" (v)",
		"CREATE PRIMARY XML INDEX pxi ON "+tbl+" (x)",
		"CREATE XML INDEX sxi_path ON "+tbl+" (x) USING XML INDEX pxi FOR PATH",
	)
	table, err := d.TableByName(ctx, s, "X")
	if err != nil {
		t.Fatalf("TableByName: %v", err)
	}
	for _, name := range []string{"pk_x", "ix_v", "pxi", "sxi_path"} {
		t.Run(name, func(t *testing.T) {
			typed, err := table.IndexByName(ctx, name)
			if err != nil {
				t.Fatalf("IndexByName: %v", err)
			}
			a, err := typed.StorageInfo(ctx)
			if err != nil {
				t.Fatalf("StorageInfo via IndexByName: %v", err)
			}
			b, err := table.IndexRef(name).StorageInfo(ctx)
			if err != nil {
				t.Fatalf("StorageInfo via IndexRef: %v", err)
			}
			if a.UsedKB <= 0 {
				t.Errorf("GSMO-26: StorageInfo(%s, type %q).UsedKB = %d, want > 0", name, typed.Type, a.UsedKB)
			}
			if a.UsedKB != b.UsedKB || a.ReservedKB != b.ReservedKB || a.RowCount != b.RowCount || !slices.Equal(a.Allocations, b.Allocations) {
				t.Errorf("GSMO-26: StorageInfo(%s) differs:\n IndexByName = %+v\n IndexRef    = %+v", name, a, b)
			}
		})
	}
}
