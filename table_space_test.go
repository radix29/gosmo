package gosmo

import (
	"context"
	"database/sql/driver"
	"slices"
	"strings"
	"testing"
)

// The storage reads join allocation units by equality only: an OR or a
// correlated EXISTS in the join made them quadratic in the number of tables
// (over 300 s for 2000 tables).
func TestStorageReadsJoinAllocationUnitsByEquality(t *testing.T) {
	for _, kind := range []string{"table", "tables", "sizes", "index", "disk"} {
		t.Run(kind, func(t *testing.T) {
			table := captureTable(t)
			captured.reset(
				cannedRow{match: "WHERE  p.object_id = @p1", cols: []string{"reserved", "data", "index", "lob", "unused", "filegroup"},
					row: []driver.Value{int64(160), int64(64), int64(32), int64(48), int64(16), "PRIMARY"}},
				cannedRow{match: "p.object_id,", cols: []string{"id", "reserved", "data", "index", "lob", "unused", "filegroup"},
					row: []driver.Value{int64(1), int64(160), int64(64), int64(32), int64(48), int64(16), "PRIMARY"}},
				cannedRow{match: "WITH alloc AS", cols: []string{"id", "schema", "name", "memory", "rows", "total", "used", "data"},
					row: []driver.Value{int64(1), "dbo", "Wide", false, int64(10), int64(20), int64(18), int64(8)}},
				cannedRow{match: "ds.name, ds.type", cols: []string{"space", "type", "function", "column", "rows", "used", "reserved"},
					row: []driver.Value{"PRIMARY", "FG", "", "", int64(10), int64(144), int64(160)}},
				cannedRow{match: "a.type_desc,", cols: []string{"type", "pages", "used"},
					row: []driver.Value{"IN_ROW_DATA", int64(8), int64(64)}},
				cannedRow{match: "a.unused_mb", cols: []string{"files", "log", "unallocated", "avail", "data", "index", "unused"},
					row: []driver.Value{float64(100), float64(20), float64(30), float64(5), float64(40), float64(20), float64(10)}},
			)
			var err error
			var needles []string
			switch kind {
			case "table":
				_, err = table.SpaceUsed(t.Context())
				needles = []string{"AS reserved_kb"}
			case "tables":
				_, err = table.db.TableSpaceUsedAll(t.Context())
				needles = []string{"p.object_id,"}
			case "sizes":
				_, err = table.db.TableSizes(t.Context())
				needles = []string{"WITH alloc AS"}
			case "index":
				_, err = table.IndexRef("IX").StorageInfo(t.Context())
				needles = []string{"ds.name, ds.type", "a.type_desc,"}
			case "disk":
				_, err = table.db.DiskUsage(t.Context())
				needles = []string{"a.unused_mb"}
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, needle := range needles {
				query := captured.find(needle)
				if !strings.Contains(strings.Join(strings.Fields(query), " "), "JOIN sys.allocation_units a ON a.container_id = p.partition_id") {
					t.Errorf("%s query does not join allocation units by partition_id:\n%s", needle, query)
				}
				for _, slow := range []string{"EXISTS (", "sys.column_store_row_groups", "sys.internal_partitions", "p.hobt_id", "= CASE WHEN a.type"} {
					if strings.Contains(query, slow) {
						t.Errorf("%s query has %q in the allocation-unit join", needle, slow)
					}
				}
			}
		})
	}
}

// columnstoreReply is the internal-partition read's answer for object 1: a
// clustered index's in-row (10 total, 6 used, 4 data pages) and LOB units, and
// a nonclustered one's in-row unit; object 99 is no table in the base read.
func columnstoreReply(rows ...[]driver.Value) cannedRow {
	return cannedRow{match: "sys.internal_partitions",
		cols: []string{"object_id", "index_id", "type", "type_desc", "total", "used", "data"}, rows: rows}
}

var columnstoreRows = [][]driver.Value{
	{int64(1), int64(1), int64(1), "IN_ROW_DATA", int64(10), int64(6), int64(4)},
	{int64(1), int64(1), int64(2), "LOB_DATA", int64(5), int64(3), int64(0)},
	{int64(1), int64(2), int64(1), "IN_ROW_DATA", int64(20), int64(12), int64(9)},
	{int64(99), int64(1), int64(1), "IN_ROW_DATA", int64(7), int64(7), int64(7)},
}

// A columnstore index's delta stores, delete bitmaps and delete buffers are
// added to every storage read, each in the column its index belongs to.
func TestStorageReadsAddColumnstoreInternalPartitions(t *testing.T) {
	spaceCols := []string{"reserved", "data", "index", "lob", "unused", "filegroup"}
	want := TableSpaceInfo{ReservedKB: 160 + 35*8, DataKB: 64 + 6*8, IndexKB: 32 + 12*8,
		LOBKB: 48 + 3*8, UnusedKB: 16 + 14*8, FileGroup: "PRIMARY"}
	const filter = "ip.internal_object_type IN (2, 3, 4)"

	t.Run("Table.SpaceUsed", func(t *testing.T) {
		table := captureTable(t)
		captured.reset(columnstoreReply(columnstoreRows[:3]...),
			cannedRow{match: "WHERE  p.object_id = @p1", cols: spaceCols,
				row: []driver.Value{int64(160), int64(64), int64(32), int64(48), int64(16), "PRIMARY"}})
		got, err := table.SpaceUsed(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if *got != want {
			t.Errorf("SpaceUsed = %+v, want %+v", *got, want)
		}
		if q := captured.find("sys.internal_partitions"); !strings.Contains(q, filter+" AND ip.object_id = @p1") {
			t.Errorf("read is not limited to the table:\n%s", q)
		}
	})
	t.Run("TableSpaceUsedAll", func(t *testing.T) {
		table := captureTable(t)
		captured.reset(columnstoreReply(columnstoreRows...),
			cannedRow{match: "p.object_id,", cols: append([]string{"id"}, spaceCols...),
				row: []driver.Value{int64(1), int64(160), int64(64), int64(32), int64(48), int64(16), "PRIMARY"}})
		got, err := table.db.TableSpaceUsedAll(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[1] == nil || *got[1] != want {
			t.Errorf("TableSpaceUsedAll = %+v, want only 1: %+v", got, want)
		}
	})
	t.Run("TableSizes", func(t *testing.T) {
		table := captureTable(t)
		captured.reset(columnstoreReply(columnstoreRows...),
			cannedRow{match: "WITH alloc AS", cols: []string{"id", "schema", "name", "memory", "rows", "total", "used", "data"},
				row: []driver.Value{int64(1), "dbo", "T", false, int64(10), int64(20), int64(18), int64(8)}})
		got, err := table.db.TableSizes(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		// Pages: reserved 20+35, used 18+21, data 8 + 4 (in-row data) + 3 (LOB used).
		want := TableSize{ObjectID: 1, Schema: "dbo", Name: "T", Rows: 10,
			ReservedKB: 55 * 8, DataKB: 15 * 8, IndexKB: (39 - 15) * 8, UnusedKB: (55 - 39) * 8}
		if len(got) != 1 || *got[0] != want {
			t.Errorf("TableSizes = %+v, want %+v", *got[0], want)
		}
	})
	t.Run("Index.StorageInfo", func(t *testing.T) {
		table := captureTable(t)
		captured.reset(columnstoreReply(columnstoreRows[:2]...),
			cannedRow{match: "ds.name, ds.type", cols: []string{"space", "type", "function", "column", "rows", "used", "reserved"},
				row: []driver.Value{"PRIMARY", "FG", "", "", int64(10), int64(16), int64(72)}},
			cannedRow{match: "SELECT a.type_desc,", cols: []string{"type", "pages", "used"},
				row: []driver.Value{"LOB_DATA", int64(2), int64(16)}})
		got, err := table.IndexRef("IX").StorageInfo(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		wantUnits := []IndexAllocationUnit{{"IN_ROW_DATA", 6, 48}, {"LOB_DATA", 5, 40}}
		if got.ReservedKB != 72+15*8 || got.UsedKB != 16+9*8 || !slices.Equal(got.Allocations, wantUnits) {
			t.Errorf("StorageInfo = %+v, want reserved 192, used 88, units %+v", *got, wantUnits)
		}
		// A rowstore index has none, so it does not pay for the read.
		captured.reset(cannedRow{match: "ds.name, ds.type", cols: []string{"space", "type", "function", "column", "rows", "used", "reserved"},
			row: []driver.Value{"PRIMARY", "FG", "", "", int64(10), int64(16), int64(72)}})
		rowstore := table.IndexRef("IX")
		rowstore.Type = IndexTypeNonClustered
		if _, err := rowstore.StorageInfo(t.Context()); err != nil {
			t.Fatal(err)
		}
		if n := captured.count("sys.internal_partitions"); n != 0 {
			t.Errorf("a rowstore index read sys.internal_partitions %d times, want 0", n)
		}
	})
	t.Run("DiskUsage", func(t *testing.T) {
		table := captureTable(t)
		captured.reset(
			columnstoreReply(
				[]driver.Value{int64(1), int64(1), int64(1), "IN_ROW_DATA", int64(512), int64(256), int64(200)},
				[]driver.Value{int64(1), int64(2), int64(1), "IN_ROW_DATA", int64(128), int64(128), int64(100)}),
			cannedRow{match: "a.unused_mb", cols: []string{"files", "log", "unallocated", "avail", "data", "index", "unused"},
				row: []driver.Value{float64(100), float64(20), float64(30), float64(5), float64(40), float64(20), float64(10)}})
		got, err := table.db.DiskUsage(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if got.DataMB != 42 || got.IndexMB != 21 || got.UnusedMB != 12 {
			t.Errorf("DiskUsage data %v index %v unused %v, want 42, 21, 12", got.DataMB, got.IndexMB, got.UnusedMB)
		}
	})
}

// A refused internal-partition read leaves the figures already read; a
// cancelled one is the caller's cancellation, not a smaller table.
func TestColumnstoreUnitsFailure(t *testing.T) {
	table := captureTable(t)
	bad := cannedRow{match: "sys.internal_partitions", cols: []string{"one"}, row: []driver.Value{int64(1)}}
	captured.reset(bad)
	if units, err := table.db.columnstoreUnits(t.Context(), columnstoreUnitsAll); err != nil || units != nil {
		t.Errorf("failed read = %v, %v; want no units and no error", units, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := table.db.columnstoreUnits(ctx, columnstoreUnitsAll); err == nil {
		t.Error("cancelled read returned no error")
	}
}
