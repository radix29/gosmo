package gosmo

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// columnstoreUnit is the pages one columnstore index keeps in internal
// partitions, for one allocation-unit type and summed over its partitions.
type columnstoreUnit struct {
	objectID int
	indexID  int
	unitType int // sys.allocation_units.type: 1 in-row, 2 LOB, 3 row overflow
	typeDesc string
	total    int64
	used     int64
	data     int64
}

// isBase reports whether the unit belongs to the table's own storage (a
// clustered columnstore index) rather than to a nonclustered one.
func (u columnstoreUnit) isBase() bool { return u.indexID < 2 }

// columnstoreUnitsSelect reads the storage allocationUnitContainer's join
// cannot reach: a columnstore index's delta stores, delete bitmaps and delete
// buffers each have a hobt of their own, owned by no row of sys.partitions.
// The three types (3, 2, 4) are the ones sys.dm_db_partition_stats adds to the
// index's own pages; it leaves the mapping index (5) out, and so does this.
//
// It is a read of its own, never a branch of the main join: an OR, EXISTS or
// UNION ALL there cost the hash join and made the storage reads quadratic in
// the number of tables.
const columnstoreUnitsSelect = `
SELECT ip.object_id, ip.index_id, a.type, a.type_desc,
       SUM(a.total_pages), SUM(a.used_pages), SUM(a.data_pages)
FROM   sys.internal_partitions ip
JOIN   sys.allocation_units a ON a.container_id = ip.hobt_id`

// The WHERE of columnstoreUnitsSelect: every index, one table's (@p1 its
// object_id), or one index (@p1 its name, @p2 its table's quoted name).
const (
	columnstoreUnitsAll   = "\nWHERE  ip.internal_object_type IN (2, 3, 4)"
	columnstoreUnitsTable = columnstoreUnitsAll + ` AND ip.object_id = @p1`
	columnstoreUnitsIndex = `
JOIN   sys.indexes i ON i.object_id = ip.object_id AND i.index_id = ip.index_id` +
		columnstoreUnitsAll + ` AND i.object_id = OBJECT_ID(@p2) AND i.name = @p1`
)

// columnstoreUnits returns the internal columnstore storage filter selects,
// for the caller to add to figures it has already read.
//
// A server that refuses the read gives no units and no error, so the caller
// still returns what it has: the figures without the internal storage. A
// cancelled or timed-out ctx is an error, as in every other read.
//
// The two reads are not one snapshot: the tuple mover can move a columnstore
// table's rows between them.
func (d *Database) columnstoreUnits(ctx context.Context, filter string, args ...any) ([]columnstoreUnit, error) {
	rows, err := d.query(ctx, columnstoreUnitsSelect+filter+`
GROUP  BY ip.object_id, ip.index_id, a.type, a.type_desc`, args...)
	units, err := scanRows(rows, err, fmt.Sprintf("columnstore storage in %q", d.Name), func(scan func(...any) error) (columnstoreUnit, error) {
		var u columnstoreUnit
		err := scan(&u.objectID, &u.indexID, &u.unitType, &u.typeDesc, &u.total, &u.used, &u.data)
		return u, err
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		return nil, nil
	}
	return units, nil
}

// addColumnstore adds u to the table's figures, by the same split as the
// query: LOB pages first, then the base table's against the other indexes'.
func (info *TableSpaceInfo) addColumnstore(u columnstoreUnit) {
	info.ReservedKB += u.total * 8
	info.UnusedKB += (u.total - u.used) * 8
	switch {
	case u.unitType == 2:
		info.LOBKB += u.used * 8
	case u.isBase():
		info.DataKB += u.used * 8
	default:
		info.IndexKB += u.used * 8
	}
}

// addColumnstore adds u to the index's figures and to its allocation unit of
// the same type.
func (info *IndexStorageInfo) addColumnstore(u columnstoreUnit) {
	info.ReservedKB += u.total * 8
	info.UsedKB += u.used * 8
	for i := range info.Allocations {
		if info.Allocations[i].Type == u.typeDesc {
			info.Allocations[i].Pages += u.used
			info.Allocations[i].UsedKB += u.used * 8
			return
		}
	}
	info.Allocations = append(info.Allocations, IndexAllocationUnit{Type: u.typeDesc, Pages: u.used, UsedKB: u.used * 8})
	slices.SortFunc(info.Allocations, func(a, b IndexAllocationUnit) int { return strings.Compare(a.Type, b.Type) })
}
