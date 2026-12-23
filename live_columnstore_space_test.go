//go:build livedb

package gosmo

import (
	"database/sql"
	"fmt"
	"testing"
)

// TestLiveColumnstoreSpaceMatchesTheDMV compares every storage read with
// sys.dm_db_partition_stats, and TableSizes with sp_spaceused, on tables whose
// columnstore indexes have open and tombstoned delta stores, delete bitmaps,
// delete buffers and a mapping index (which the DMV leaves out).
//
//	go test -tags livedb . -run TestLiveColumnstoreSpace -v -livedb '<dsn>'
func TestLiveColumnstoreSpaceMatchesTheDMV(t *testing.T) {
	db, ctx, done := liveDB(t)
	t.Cleanup(done)
	d, drop := liveScratchDB(t, db, ctx, "gosmo_live_csspace")
	t.Cleanup(drop)

	const fill = ` SELECT TOP (%d) ROW_NUMBER() OVER (ORDER BY (SELECT 1)), column_id, name FROM sys.all_columns`
	liveExecIn(t, d, ctx,
		`CREATE TABLE dbo.cci (id int NOT NULL, k int NOT NULL, v varchar(200))`,
		`CREATE CLUSTERED COLUMNSTORE INDEX ix_cs ON dbo.cci`,
		`CREATE INDEX ix_k ON dbo.cci (k)`,
		`CREATE TABLE dbo.ncci (id int NOT NULL PRIMARY KEY, k int NOT NULL, v varchar(200))`,
		`CREATE NONCLUSTERED COLUMNSTORE INDEX ix_cs ON dbo.ncci (k, v)`,
		`CREATE TABLE dbo.rowstore (id int NOT NULL PRIMARY KEY, k int NOT NULL, v varchar(max))`,
		`CREATE INDEX ix_k ON dbo.rowstore (k) INCLUDE (v)`,
		`INSERT dbo.cci`+fmt.Sprintf(fill, 5000),
		`INSERT dbo.ncci`+fmt.Sprintf(fill, 5000),
		`INSERT dbo.rowstore`+fmt.Sprintf(fill, 2000),
	)
	rowScan := func(dest ...any) func(*sql.Row) error {
		return func(row *sql.Row) error { return row.Scan(dest...) }
	}
	compare := func(stage string) {
		t.Helper()
		all, err := d.TableSpaceUsedAll(ctx)
		if err != nil {
			t.Fatal(err)
		}
		sizes, err := d.TableSizes(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, ts := range sizes {
			var reserved, used, data int64
			if err := d.queryRow(ctx, rowScan(&reserved, &used, &data), `
SELECT SUM(reserved_page_count), SUM(used_page_count),
       SUM(CASE WHEN index_id < 2 THEN in_row_data_page_count + lob_used_page_count + row_overflow_used_page_count ELSE 0 END)
FROM   sys.dm_db_partition_stats WHERE object_id = @p1`, ts.ObjectID); err != nil {
				t.Fatal(err)
			}
			t.Logf("%s %s: DMV reserved %d used %d data %d pages", stage, ts.Name, reserved, used, data)
			// sp_spaceused's own arithmetic over the DMV's counters.
			want := *ts
			want.ReservedKB, want.DataKB, want.IndexKB, want.UnusedKB = spaceusedSplit(reserved, used, data)
			if *ts != want {
				t.Errorf("%s: TableSizes %+v, want %+v", stage, *ts, want)
			}
			table, err := d.TableByName(ctx, "dbo", ts.Name)
			if err != nil {
				t.Fatal(err)
			}
			one, err := table.SpaceUsed(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if got := all[ts.ObjectID]; got == nil || *got != *one {
				t.Errorf("%s %s: TableSpaceUsedAll %+v, SpaceUsed %+v", stage, ts.Name, got, one)
			}
			if one.ReservedKB != reserved*8 || one.UnusedKB != (reserved-used)*8 || one.DataKB+one.IndexKB+one.LOBKB != used*8 {
				t.Errorf("%s %s: SpaceUsed %+v, DMV reserved %d used %d KB", stage, ts.Name, *one, reserved*8, used*8)
			}
			index := "ix_cs"
			if ts.Name == "rowstore" {
				index = "ix_k"
			}
			if err := d.queryRow(ctx, rowScan(&reserved, &used), `
SELECT SUM(s.reserved_page_count), SUM(s.used_page_count)
FROM   sys.dm_db_partition_stats s JOIN sys.indexes i ON i.object_id = s.object_id AND i.index_id = s.index_id
WHERE  s.object_id = @p1 AND i.name = @p2`, ts.ObjectID, index); err != nil {
				t.Fatal(err)
			}
			typed, err := table.IndexByName(ctx, index)
			if err != nil {
				t.Fatal(err)
			}
			for how, ix := range map[string]*Index{"IndexRef": table.IndexRef(index), "IndexByName": typed} {
				info, err := ix.StorageInfo(ctx)
				if err != nil {
					t.Fatal(err)
				}
				var units int64
				for _, u := range info.Allocations {
					units += u.Pages
				}
				if info.ReservedKB != reserved*8 || info.UsedKB != used*8 || units != used {
					t.Errorf("%s %s %s: StorageInfo %+v, DMV reserved %d used %d KB", stage, ts.Name, how, *info, reserved*8, used*8)
				}
			}
		}
		if len(sizes) != 3 {
			t.Errorf("%s: %d tables, want 3", stage, len(sizes))
		}
	}
	compare("open delta store")

	liveExecIn(t, d, ctx,
		`DELETE dbo.cci WHERE id % 7 = 0`,
		`DELETE dbo.ncci WHERE id % 7 = 0`,
		`ALTER INDEX ix_cs ON dbo.cci REORGANIZE WITH (COMPRESS_ALL_ROW_GROUPS = ON)`,
		`ALTER INDEX ix_cs ON dbo.ncci REORGANIZE WITH (COMPRESS_ALL_ROW_GROUPS = ON)`,
		`DELETE dbo.cci WHERE id % 5 = 0`,
		`DELETE dbo.ncci WHERE id % 5 = 0`,
		`INSERT dbo.cci`+fmt.Sprintf(fill, 500),
	)
	var kinds int
	if err := d.queryRow(ctx, rowScan(&kinds), `
SELECT COUNT(DISTINCT ip.internal_object_type) FROM sys.internal_partitions ip
JOIN sys.allocation_units a ON a.container_id = ip.hobt_id WHERE a.used_pages > 0`); err != nil {
		t.Fatal(err)
	}
	if kinds < 4 {
		t.Fatalf("fixture fills %d kinds of internal partition, want 4 (bitmap, delta store, buffer, mapping index)", kinds)
	}
	compare("reorganized with deletes")
}
