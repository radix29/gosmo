package gosmo

import (
	"database/sql/driver"
	"strings"
	"testing"
)

// The storage reads join allocation units by equality only: an OR or a
// correlated EXISTS in the join made them quadratic in the number of tables
// (over 300 s for 2000 tables).
func TestStorageReadsJoinAllocationUnitsByEquality(t *testing.T) {
	for _, kind := range []string{"table", "tables", "sizes", "index"} {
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
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, needle := range needles {
				query := captured.find(needle)
				if !strings.Contains(query, "JOIN sys.allocation_units a ON a.container_id = p.partition_id") &&
					!strings.Contains(query, "JOIN   sys.allocation_units a ON a.container_id = p.partition_id") {
					t.Errorf("%s query does not join allocation units by partition_id:\n%s", needle, query)
				}
				for _, slow := range []string{"EXISTS (", "sys.column_store_row_groups", "p.hobt_id"} {
					if strings.Contains(query, slow) {
						t.Errorf("%s query has %q in the allocation-unit join", needle, slow)
					}
				}
			}
		})
	}
}
