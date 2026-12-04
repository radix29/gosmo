package gosmo

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// updateGolden rewrites the golden files instead of comparing against them.
// Regenerating is not review: the point of the files is that a gate can only
// change through a diff a human reads, so run it, then read `git diff`.
var updateGolden = flag.Bool("updategolden", false, "rewrite the version-gate golden files")

// goldenMajors are the majors gosmo supports, from the floor to the newest
// release it knows. 13, 15 and 16 have no instance in the house and never
// will have one here — the golden file is the only thing that says what gosmo
// sends them.
var goldenMajors = []int{13, 14, 15, 16, 17}

// goldenQuery is one gated SELECT-list builder, rendered per major.
//
// views lists the catalog views the query reads that carry gated columns, so
// the rendering can be cross-checked against the hand-written gatedColumns
// inventory rather than only against itself: a golden file regenerated from a
// builder whose `since` is wrong would otherwise pin the bug forever.
type goldenQuery struct {
	name  string
	views []string

	// columns narrows which gated columns of those views this query is
	// expected to name. A view read by more than one gated query needs it:
	// sys.tables is read by the table listing (is_node, is_edge) and by the
	// per-table detail read (ledger_type_desc), and neither names the
	// other's columns, so an unnarrowed pairing would demand each name the
	// column it has no business selecting. Empty means every gated column of
	// the views listed.
	columns []string

	render func(major int) string
}

// covers reports whether g is one of the gates this query is expected to
// render.
func (q goldenQuery) covers(g gatedColumn) bool {
	if !containsString(q.views, g.view) {
		return false
	}
	return len(q.columns) == 0 || containsString(q.columns, g.column)
}

var goldenQueries = []goldenQuery{
	{"catalog_collation", []string{"databases"}, []string{"catalog_collation_type_desc"}, func(m int) string {
		return catalogCollationExpr(m)
	}},
	{"database_options", []string{"databases"}, []string{"is_accelerated_database_recovery_on", "is_ledger_on"}, func(m int) string {
		return dbAtMajor(m).optionsSelect()
	}},
	{"agcolumns", []string{"availability_groups"}, nil, func(m int) string {
		return (&Server{info: &ServerInfo{VersionMajor: m}}).agColumns()
	}},
	{"listeners", []string{"availability_group_listeners"}, nil, func(m int) string {
		return (&Server{info: &ServerInfo{VersionMajor: m}}).listenerSelect()
	}},
	{"column_master_keys", []string{"column_master_keys"}, nil, func(m int) string {
		return dbAtMajor(m).columnMasterKeySelect()
	}},
	{"query_store_options", []string{"database_query_store_options"}, nil, func(m int) string {
		return dbAtMajor(m).queryStoreOptionsSelect()
	}},
	{"query_store_plans", []string{"query_store_plan"}, nil, func(m int) string {
		return dbAtMajor(m).queryStorePlansQuery("CAST(0 AS float)", "@p1", "@p2", "@p3")
	}},
	{"scoped_config", []string{"database_scoped_configurations"}, nil, func(m int) string {
		return dbAtMajor(m).scopedConfigSelect()
	}},
	{"table_detail", []string{"tables"}, []string{"ledger_type_desc"}, func(m int) string {
		return (&Table{db: dbAtMajor(m)}).detailSelect()
	}},
	{"table_script_options", []string{"tables", "external_tables", "partitions"}, []string{"ledger_type", "is_dropped_ledger_table", "ledger_view_id",
		"history_retention_period", "history_retention_period_unit_desc", "rejected_row_location", "table_options", "xml_compression"}, func(m int) string {
		return (&Table{db: dbAtMajor(m)}).scriptOptionsSelect()
	}},
	{"created_by_parent", []string{"tables", "views"}, []string{"ledger_type", "ledger_view_id", "is_dropped_ledger_view"}, func(m int) string {
		return dbAtMajor(m).createdByParentSelect()
	}},
	{"index_list", []string{"indexes", "partitions"}, nil, func(m int) string {
		return (&Table{db: dbAtMajor(m)}).indexListSelect()
	}},
	{"index_columns", []string{"index_columns"}, nil, func(m int) string {
		return (&Table{db: dbAtMajor(m)}).indexColumnsSelect()
	}},
	{"columns", []string{"columns"}, nil, func(m int) string {
		return dbAtMajor(m).columnSelect()
	}},
	{"parameters", []string{"parameters"}, nil, func(m int) string {
		return dbAtMajor(m).parameterSelect()
	}},
	{"sequences", []string{"sequences"}, nil, func(m int) string {
		return dbAtMajor(m).sequenceSelect()
	}},
	{"table_list", []string{"tables"}, []string{"is_node", "is_edge"}, func(m int) string {
		return dbAtMajor(m).tableSelect()
	}},
	{"table_kinds", []string{"tables"}, []string{"is_node", "is_edge"}, func(m int) string {
		return kindClause(m, TableKindUser) + "\n" + kindClause(m, TableKindGraph)
	}},
	{"external_data_sources", []string{"external_data_sources"}, nil, func(m int) string {
		return dbAtMajor(m).externalDataSourceSelect()
	}},
	{"external_file_formats", []string{"external_file_formats"}, nil, func(m int) string {
		return dbAtMajor(m).externalFileFormatSelect()
	}},
	{"event_sessions", []string{"server_event_sessions"}, nil, func(m int) string {
		return eventSessionSelect(xeServerScope, m)
	}},
	{"workload_groups", []string{"resource_governor_workload_groups"}, nil, func(m int) string {
		return (&Server{info: &ServerInfo{VersionMajor: m}}).workloadGroupSelect()
	}},
	{"fulltext_indexes", []string{"fulltext_indexes"}, nil, func(m int) string {
		return dbAtMajor(m).fullTextIndexSelect("")
	}},
	{"statistics", []string{"stats"}, nil, func(m int) string {
		return (&Table{db: dbAtMajor(m)}).statisticSelect()
	}},
	{"user_statistics", []string{"stats"}, nil, func(m int) string {
		return userStatisticsSelect("= @p1", dbAtMajor(m).server)
	}},
}

// renderGolden is the file's whole text: every major, in order, under a header
// naming it.
func renderGolden(q goldenQuery) string {
	var sb strings.Builder
	for _, major := range goldenMajors {
		fmt.Fprintf(&sb, "-- major %d\n%s\n", major, strings.TrimRight(q.render(major), "\n"))
	}
	return sb.String()
}

func goldenPath(name string) string {
	return filepath.Join("testdata", "version_gates", name+".sql")
}

// The SQL gosmo sends majors 13, 15 and 16 cannot be run anywhere here, so it
// is pinned as text. A gate that changes shows up as a diff on this file.
func TestGatedQueriesMatchTheirGoldenFiles(t *testing.T) {
	for _, q := range goldenQueries {
		t.Run(q.name, func(t *testing.T) {
			got := renderGolden(q)
			path := goldenPath(q.name)
			if *updateGolden {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatalf("write %s: %v", path, err)
				}
				t.Logf("rewrote %s — read the diff before committing it", path)
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v (run go test -run TestGatedQueries -updategolden to create it)", path, err)
			}
			if got != strings.ReplaceAll(string(want), "\r\n", "\n") {
				t.Errorf("rendered SQL differs from %s.\n--- got ---\n%s\n--- want ---\n%s", path, got, want)
			}
		})
	}
}

// The golden files are generated from the builders, so on their own they pin
// whatever the builders do — including a wrong `since`. This checks each
// rendering against gatedColumns instead, which is written from the citation
// on each call site and never from the code.
func TestGoldenRenderingsAgreeWithTheGateInventory(t *testing.T) {
	for _, q := range goldenQueries {
		gates := 0
		for _, g := range gatedColumns {
			if !q.covers(g) {
				continue
			}
			gates++
			for _, major := range goldenMajors {
				sql := q.render(major)
				named := strings.Contains(sql, g.column)
				if want := majorAtLeast(major, g.since); named != want {
					t.Errorf("%s at major %d names %s.%s = %v, want %v (introduced in %s)",
						q.name, major, g.view, g.column, named, want, versionConstName(g.since))
				}
			}
		}
		if gates == 0 {
			t.Errorf("%s has no inventory entry for any of %v — the golden file checks nothing but itself", q.name, q.views)
		}
	}
}

// Every gated column in the inventory must be reachable from a golden query,
// or a gate exists that no golden file covers.
func TestEveryGatedColumnHasAGoldenQuery(t *testing.T) {
	for _, g := range gatedColumns {
		covered := false
		for _, q := range goldenQueries {
			if q.covers(g) {
				covered = true
			}
		}
		if !covered {
			t.Errorf("%s.%s is gated but no golden query reads %s", g.view, g.column, g.view)
		}
	}
}

// Arity is what A4 broke: a gate that drops a column instead of substituting
// one leaves the scan destination list one short, and nothing says so until a
// live run on that major. Per-query destination counts are asserted in
// version_gate_test.go; this is the blanket rule.
func TestGatedQueriesHaveTheSameArityAtEveryMajor(t *testing.T) {
	for _, q := range goldenQueries {
		want := -1
		for _, major := range goldenMajors {
			sql := q.render(major)
			list := sql
			if strings.Contains(sql, "SELECT") {
				list = selectList(t, sql)
			}
			n := len(selectExprs(t, list))
			if want == -1 {
				want = n
				continue
			}
			if n != want {
				t.Errorf("%s selects %d expressions at major %d, %d at major %d — a Scan arity error on one of them",
					q.name, n, major, want, goldenMajors[0])
			}
		}
	}
}

func containsString(list []string, s string) bool {
	return slices.Contains(list, s)
}
