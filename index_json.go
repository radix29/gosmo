package gosmo

import (
	"context"
	"fmt"
	"strings"
)

// -- JSON indexes (SQL Server 2025) --------------------------------------------

// attachJSONIndexes reads the options and paths of every JSON index in
// indexes, two queries for all of them — and none when there is no such
// index, so the catalog views are never named on a server older than 2025.
//
// The compression is read here too: a JSON index has no row of its own in
// sys.partitions, its data being in an internal table whose parent_minor_id
// is the index's ID.
func (t *Table) attachJSONIndexes(ctx context.Context, indexes []*Index) error {
	byID := make(map[int]*Index)
	for _, idx := range indexes {
		if idx.Type == IndexTypeJSON {
			byID[idx.IndexID] = idx
		}
	}
	if len(byID) == 0 {
		return nil
	}

	type optionRow struct {
		indexID     int
		arraySearch bool
		compression string
	}
	rows, err := t.db.query(ctx, `
SELECT ji.index_id, ji.optimize_for_array_search, ISNULL(p.data_compression_desc, '')
FROM   sys.json_indexes ji
OUTER  APPLY (SELECT TOP 1 sp.data_compression_desc
              FROM   sys.internal_tables it
              JOIN   sys.partitions sp ON sp.object_id = it.object_id
              WHERE  it.parent_object_id = ji.object_id AND it.parent_minor_id = ji.index_id
                AND  it.internal_type_desc = 'JSON_INDEX_TABLE'
              ORDER  BY sp.index_id, sp.partition_number) p
WHERE  ji.object_id = @p1`, t.ObjectID)
	options, err := scanRows(rows, err, fmt.Sprintf("json index options on %s", t.FullName()),
		func(scan func(...any) error) (optionRow, error) {
			var r optionRow
			err := scan(&r.indexID, &r.arraySearch, &r.compression)
			return r, err
		})
	if err != nil {
		return err
	}
	for _, r := range options {
		if idx := byID[r.indexID]; idx != nil {
			idx.OptimizeForArraySearch = r.arraySearch
			if r.compression != "" {
				idx.Partitions = []PartitionOptions{{DataCompression: DataCompression(r.compression)}}
			}
		}
	}

	type pathRow struct {
		indexID int
		path    string
	}
	rows, err = t.db.query(ctx, `
SELECT jp.index_id, jp.path
FROM   sys.json_index_paths jp
WHERE  jp.object_id = @p1
ORDER  BY jp.index_id, jp.path`, t.ObjectID)
	paths, err := scanRows(rows, err, fmt.Sprintf("json index paths on %s", t.FullName()),
		func(scan func(...any) error) (pathRow, error) {
			var r pathRow
			err := scan(&r.indexID, &r.path)
			return r, err
		})
	if err != nil {
		return err
	}
	for _, r := range paths {
		if idx := byID[r.indexID]; idx != nil {
			idx.JSONPaths = append(idx.JSONPaths, r.path)
		}
	}
	return nil
}

// jsonIndexCreate renders a JSON index's CREATE up to the statement
// terminator. The path "$" alone is what leaving FOR off means. There is no
// ON clause (the server refuses one), and the WITH list takes no
// STATISTICS_NORECOMPUTE or XML_COMPRESSION.
func jsonIndexCreate(idx *Index, tableName string) string {
	var sb strings.Builder
	col := ""
	if len(idx.KeyColumns) > 0 {
		col = idx.KeyColumns[0].ref()
	}
	fmt.Fprintf(&sb, "CREATE JSON INDEX %s\n    ON %s (%s)", QuoteName(idx.Name), tableName, col)
	if len(idx.JSONPaths) != 1 || idx.JSONPaths[0] != "$" {
		paths := make([]string, len(idx.JSONPaths))
		for i, p := range idx.JSONPaths {
			paths[i] = QuoteLiteral(p)
		}
		fmt.Fprintf(&sb, "\n    FOR (%s)", strings.Join(paths, ", "))
	}
	var o []string
	if idx.OptimizeForArraySearch {
		o = append(o, "OPTIMIZE_FOR_ARRAY_SEARCH = ON")
	}
	o = append(o, xmlOrSpatialOptions(idx)...)
	o = append(o, compressionOptions(idx.Partitions, rowstoreCompressed)...)
	sb.WriteString(withList(o))
	return sb.String()
}
