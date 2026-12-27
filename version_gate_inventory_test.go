package gosmo

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// gatedColumn is one version gate: the catalog view the column belongs to, the
// column itself, the expression the query names it with, and the release that
// introduced it.
//
// The inventory is written by hand from the citation on each call site, never
// generated from the call sites themselves — a wrong `since` copied out of the
// code would be pinned by a test that agrees with it forever. Its two jobs are
// separate: TestEveryVersionGateIsInTheInventory keeps it in step with the
// source, and the livedb TestLiveGatedColumnsMatchTheCatalog asks a real
// instance whether each gate decided correctly for its major.
type gatedColumn struct {
	view    string        // catalog view, unqualified, in the sys schema
	column  string        // the column as the catalog names it
	expr    string        // the col argument of the colSince or bitSince call, verbatim
	since   ServerVersion // the release that introduced the column
	groupBy bool          // a hasColumnSince call drops a GROUP BY term with it

	// backported marks a column Microsoft added to an *older* major in a
	// service pack or CU, so its presence does not follow from the major at
	// all. The gate stays at the documented version, which is the only value
	// safe on an unserviced instance of every major; the live catalog check
	// then has to tolerate finding the column on a server the gate refuses it
	// to, while still failing the other way round — naming a column that is
	// absent kills the whole read, and no servicing level makes that safe.
	backported string
}

var gatedColumns = []gatedColumn{
	// sys.database_scoped_configurations — the view is 2016, is_value_default 2017.
	{"database_scoped_configurations", "is_value_default", "is_value_default", SQLServer2017, false, ""},

	// sys.database_query_store_options — wait stats 2017, the CUSTOM capture policy 2019.
	{"database_query_store_options", "wait_stats_capture_mode_desc", "wait_stats_capture_mode_desc", SQLServer2017, false, ""},
	{"database_query_store_options", "capture_policy_execution_count", "capture_policy_execution_count", SQLServer2019, false, ""},
	{"database_query_store_options", "capture_policy_total_compile_cpu_time_ms", "capture_policy_total_compile_cpu_time_ms", SQLServer2019, false, ""},
	{"database_query_store_options", "capture_policy_total_execution_cpu_time_ms", "capture_policy_total_execution_cpu_time_ms", SQLServer2019, false, ""},
	{"database_query_store_options", "capture_policy_stale_threshold_hours", "capture_policy_stale_threshold_hours", SQLServer2019, false, ""},

	// sys.query_store_plan — plan forcing type 2017; its GROUP BY term goes with it.
	{"query_store_plan", "plan_forcing_type_desc", "COALESCE(p.plan_forcing_type_desc, '')", SQLServer2017, true, ""},

	// sys.column_master_keys — the Always Encrypted with enclaves columns, 2019.
	{"column_master_keys", "allow_enclave_computations", "allow_enclave_computations", SQLServer2019, false, ""},
	{"column_master_keys", "signature", "signature", SQLServer2019, false, ""},

	// sys.availability_groups — 2017 external cluster, 2022 contained AGs. The
	// 2016 flags are at gosmo's floor and carry no gate.
	{"availability_groups", "cluster_type_desc", "UPPER(ISNULL(ag.cluster_type_desc,''))", SQLServer2017, false, ""},
	{"availability_groups", "required_synchronized_secondaries_to_commit", "ag.required_synchronized_secondaries_to_commit", SQLServer2017, false, ""},
	{"availability_groups", "is_contained", "ISNULL(ag.is_contained, 0)", SQLServer2022, false, ""},

	// sys.availability_group_listeners — distributed network name, 2019.
	{"availability_group_listeners", "is_distributed_network_name", "ISNULL(l.is_distributed_network_name, 0)", SQLServer2019, false,
		"DNN was backported: win10cli\\sql2016 (13.0.6404.1, SP3) has the column while win10cli\\sql2017 (14.0.2120.1) does not"},

	// sys.indexes — OPTIMIZE_FOR_SEQUENTIAL_KEY, 2019.
	{"indexes", "optimize_for_sequential_key", "i.optimize_for_sequential_key", SQLServer2019, false, ""},

	// sys.databases — the catalog collation, 2019 (Azure SQL Database's CATALOG_COLLATION).
	{"databases", "catalog_collation_type_desc", "catalog_collation_type_desc", SQLServer2019, false, ""},
	// sys.databases — accelerated database recovery, 2019.
	{"databases", "is_accelerated_database_recovery_on", "d.is_accelerated_database_recovery_on", SQLServer2019, false, ""},
	// sys.databases — ledger databases, 2022.
	{"databases", "is_ledger_on", "d.is_ledger_on", SQLServer2022, false, ""},

	// sys.tables — ledger tables, 2022.
	{"tables", "ledger_type_desc", "t.ledger_type_desc", SQLServer2022, false, ""},
	{"tables", "ledger_type", "t.ledger_type", SQLServer2022, false, ""},
	{"tables", "is_dropped_ledger_table", "t.is_dropped_ledger_table", SQLServer2022, false, ""},
	{"tables", "is_dropped_ledger_table", "t.is_dropped_ledger_table", SQLServer2022, false, ""},
	{"tables", "ledger_type", "ISNULL(t.ledger_type, 0)", SQLServer2022, false, ""},
	{"tables", "ledger_view_id", "ISNULL(OBJECT_SCHEMA_NAME(t.ledger_view_id), '')", SQLServer2022, false, ""},
	{"tables", "ledger_view_id", "ISNULL(OBJECT_NAME(t.ledger_view_id), '')", SQLServer2022, false, ""},
	{"tables", "ledger_view_id", "(SELECT TOP (4) lv.name AS v FROM sys.columns lv WHERE lv.object_id = t.ledger_view_id ORDER BY lv.column_id DESC FOR JSON PATH)", SQLServer2022, false, ""},
	{"columns", "is_dropped_ledger_column", "c.is_dropped_ledger_column", SQLServer2022, false, ""},
	{"columns", "is_dropped_ledger_column", "c.is_dropped_ledger_column", SQLServer2022, false, ""},

	// sys.tables and sys.views — what a ledger table's CREATE creates
	// (createdByParentSelect), 2022.
	{"tables", "ledger_type", "t.ledger_type", SQLServer2022, false, ""},
	{"tables", "ledger_view_id", "t.ledger_view_id", SQLServer2022, false, ""},
	{"tables", "ledger_view_id", "t.ledger_view_id", SQLServer2022, false, ""},
	{"views", "is_dropped_ledger_view", "v.is_dropped_ledger_view", SQLServer2022, false, ""},
	{"tables", "is_dropped_ledger_table", "p.is_dropped_ledger_table", SQLServer2022, false, ""},

	// sys.partitions — XML_COMPRESSION, 2022. Two call sites: the table's
	// partition list (partitionCompressionList) and the index list's, which
	// reads an XML index's internal node table (indexPartitionCompressionList).
	{"partitions", "xml_compression", "pp.xml_compression", SQLServer2022, false, ""},
	{"partitions", "xml_compression", "pp.xml_compression", SQLServer2022, false, ""},

	// sys.external_tables — rejected-row location and table options, 2022.
	{"external_tables", "rejected_row_location", "ISNULL(et.rejected_row_location, '')", SQLServer2022, false, ""},
	{"external_tables", "table_options", "ISNULL(et.table_options, '')", SQLServer2022, false, ""},

	// sys.tables — the graph columns, 2017. Two entries each because each
	// column has two call sites: the listing's SELECT list (tableSelect) and
	// the "is this a graph table" predicate (graphPredicate), which the kind
	// clauses and the kind-presence read share. The counts here and the call
	// sites in the source are compared, so a single entry would read as a
	// stale inventory rather than as a shared gate.
	//
	// Confirmed on the catalog, not from documentation: 13.0.6500.1 has
	// neither column in sys.tables, 14.0.2130.4 has both.
	{"tables", "is_node", "t.is_node", SQLServer2017, false, ""},
	{"tables", "is_node", "t.is_node", SQLServer2017, false, ""},
	{"tables", "is_node", "t.is_node", SQLServer2017, false, ""},
	{"tables", "is_edge", "t.is_edge", SQLServer2017, false, ""},
	{"tables", "is_edge", "t.is_edge", SQLServer2017, false, ""},
	{"tables", "is_edge", "t.is_edge", SQLServer2017, false, ""},

	// sys.columns — graph_type, 2017, with graph tables: the column listing and
	// the bulk catalog.
	{"columns", "graph_type", "ISNULL(c.graph_type, 0)", SQLServer2017, false, ""},
	{"columns", "graph_type", "ISNULL(c.graph_type, 0)", SQLServer2017, false, ""},
	{"columns", "graph_type", "ISNULL(c.graph_type, 0)", SQLServer2017, false, ""},

	// sys.columns and sys.parameters — the vector type's facets, 2025.
	// Confirmed on the catalog: 17.0.1135.8 has all four.
	// sys.server_event_sessions — time-bound sessions (MAX_DURATION), 2025.
	{"server_event_sessions", "max_duration", "s.max_duration", SQLServer2025, false, ""},

	{"columns", "vector_dimensions", "ISNULL(c.vector_dimensions, 0)", SQLServer2025, false, ""},
	{"columns", "vector_base_type_desc", "ISNULL(c.vector_base_type_desc, '')", SQLServer2025, false, ""},
	{"columns", "vector_base_type_desc", "ISNULL(c.vector_base_type_desc, '')", SQLServer2025, false, ""},
	{"parameters", "vector_dimensions", "ISNULL(p.vector_dimensions, 0)", SQLServer2025, false, ""},
	{"parameters", "vector_base_type_desc", "ISNULL(p.vector_base_type_desc, '')", SQLServer2025, false, ""},

	// sys.index_columns — ordered columnstore, 2022.
	{"index_columns", "column_store_order_ordinal", "ic.column_store_order_ordinal", SQLServer2022, false, ""},

	// sys.tables — temporal history retention, 2017.
	{"tables", "history_retention_period", "CASE WHEN t.history_retention_period > 0 THEN t.history_retention_period ELSE 0 END", SQLServer2017, false, ""},
	{"tables", "history_retention_period_unit_desc", "CASE WHEN t.history_retention_period > 0 THEN t.history_retention_period_unit_desc ELSE '' END", SQLServer2017, false, ""},

	// sys.sequences — last_used_value, 2017.
	{"sequences", "last_used_value", "CONVERT(nvarchar(40), s.last_used_value)", SQLServer2017, false, ""},

	// sys.external_data_sources — the PolyBase v2 columns, 2019.
	{"external_data_sources", "connection_options", "s.connection_options", SQLServer2019, false, ""},
	{"external_data_sources", "pushdown", "s.pushdown", SQLServer2019, false, ""},

	// sys.external_file_formats — first_row and parser_version.
	//
	// Microsoft documents first_row as SQL Server 2017 and later. It is not
	// there: a 14.0.2130.4 instance has neither column, and 17.0.1135.8 has
	// both, so the gate sits at 2019 — the release where the column actually
	// appears on a box product. Gating it at 2017 as documented would kill
	// the whole read on every 2017 instance, which is exactly the defect
	// class this inventory exists for.
	{"external_file_formats", "first_row", "f.first_row", SQLServer2019, false, ""},
	{"external_file_formats", "parser_version", "f.parser_version", SQLServer2019, false, ""},

	// sys.resource_governor_workload_groups — the fractional grant percent,
	// 2019, and tempdb space governance, 2025. Documented versions; the
	// catalog confirms absence on 13.0.6500.1 and 14.0.2130.4 and presence of
	// all three on 17.0.1135.8, but no 2019 or 2022 instance exists to
	// confirm the 2019 floor itself.
	{"resource_governor_workload_groups", "request_max_memory_grant_percent_numeric", "g.request_max_memory_grant_percent_numeric", SQLServer2019, false, ""},
	{"resource_governor_workload_groups", "group_max_tempdb_data_percent", "g.group_max_tempdb_data_percent", SQLServer2025, false, ""},
	{"resource_governor_workload_groups", "group_max_tempdb_data_mb", "g.group_max_tempdb_data_mb", SQLServer2025, false, ""},

	// sys.fulltext_indexes — index_version, 2025's version-2 word breakers.
	// Confirmed on the catalog: absent on 13.0.6500.1 and 14.0.2130.4,
	// present on 17.0.1135.8.
	{"fulltext_indexes", "index_version", "fi.index_version", SQLServer2025, false, ""},

	// sys.stats — AUTO_DROP, 2022. Two call sites: the statistic read
	// (statisticSelect) and the table/view script's (userStatisticsSelect).
	// Confirmed on the catalog 2026-12-04: absent on 13.0.6500.1 and
	// 14.0.2150.2, present on 17.0.1155.3.
	{"stats", "auto_drop", "s.auto_drop", SQLServer2022, false, ""},
	{"stats", "auto_drop", "s.auto_drop", SQLServer2022, false, ""},

	// Service Broker has no entry here, deliberately — see
	// TestServiceBrokerReadsNeedNoVersionGate below.
}

// buildGatedColumn is a gate colSinceBuilds decides: a column Microsoft
// backported to service builds of older majors, so neither the major nor one
// build of one major says whether an instance has it.
type buildGatedColumn struct {
	view   string        // catalog view or DMF, unqualified, in the sys schema
	column string        // the column as the catalog names it
	expr   string        // the col argument of the colSinceBuilds call, verbatim
	since  ServerVersion // the first major that has it from RTM
	floors buildFloors   // per older major, its first build with the column
}

var buildGatedColumns = []buildGatedColumn{
	// sys.dm_db_stats_properties — persisted_sample_percent: 2016 SP1 CU4,
	// 2017 CU1, 2019 RTM. Confirmed on the catalog 2026-12-04: present on
	// 13.0.6500.1, absent on 14.0.2150.2 (RTM + GDR), present on 17.0.1155.3.
	// One call site (persistedSamplePercentCol), shared by the statistic
	// read and the table/view script's.
	{"dm_db_stats_properties", "persisted_sample_percent", "sp.persisted_sample_percent", SQLServer2019, persistSampleBuilds},
}

// colSinceBuildsCall matches a colSinceBuilds call site's since and col.
var colSinceBuildsCall = regexp.MustCompile(`colSinceBuilds\([^,]+,\s*(SQLServer\d+),\s*[^,]+,\s*"((?:[^"\\]|\\.)*)"`)

// TestEveryVersionGateIsInTheInventory for the build gates.
func TestEveryBuildGateIsInTheInventory(t *testing.T) {
	inSource := map[string]int{}
	sites := 0
	for _, path := range gosmoSourceFiles(t) {
		if path == "version_gate.go" {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		for _, m := range colSinceBuildsCall.FindAllStringSubmatch(string(src), -1) {
			inSource[m[1]+" "+m[2]]++
		}
		sites += strings.Count(string(src), "colSinceBuilds(")
	}
	if sum := sumCounts(inSource); sum != sites {
		t.Errorf("scan matched %d colSinceBuilds calls but the source has %d", sum, sites)
	}
	inInventory := map[string]int{}
	for _, g := range buildGatedColumns {
		if !strings.Contains(g.expr, g.column) {
			t.Errorf("%s.%s: expression %q does not name the column", g.view, g.column, g.expr)
		}
		inInventory[versionConstName(g.since)+" "+g.expr]++
	}
	for key, n := range inSource {
		if inInventory[key] != n {
			t.Errorf("build gate %q: %d call sites, %d inventory entries", key, n, inInventory[key])
		}
	}
	for key, n := range inInventory {
		if inSource[key] != n {
			t.Errorf("build-gate inventory entry %q: %d entries, %d call sites — stale?", key, n, inSource[key])
		}
	}
}

// The seven Service Broker catalog views are the same shape on gosmo's floor
// as on the newest major: the full column list of sys.service_message_types,
// service_contracts, service_contract_message_usages, services,
// service_queues, routes, remote_service_bindings, conversation_priorities
// and dm_broker_queue_monitors was compared on 13.0.6500.1 and 17.0.1135.8 on
// 2026-09-16 and is identical, column for column. Nothing in the set is newer
// than the floor: is_poison_message_handling_enabled arrived in 2012 and
// conversation priorities in 2008 R2.
//
// This says so as a test rather than as a comment because a family absent
// from the inventory and a family that needs nothing in it read identically —
// and because serverMajorVersion() answers 0 on Azure by design, so a gate
// added here later would silently withhold columns there. A real gate is
// still allowed; it just has to be put in the inventory and this expectation
// updated with it.
func TestServiceBrokerReadsNeedNoVersionGate(t *testing.T) {
	for _, path := range []string{"service_broker.go", "service_broker_routing.go"} {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if text := string(src); strings.Contains(text, "colSince(") ||
			strings.Contains(text, "bitSince(") || strings.Contains(text, "hasColumnSince(") {
			t.Errorf("%s gates a column by version, but no Service Broker column "+
				"needs one on gosmo's major-13 floor — add it to gatedColumns and "+
				"update this test if the catalog has genuinely changed", path)
		}
	}
}

// colSinceCall matches a colSince or bitSince call site's version argument
// and its col argument, which is always a double-quoted literal — a computed expression
// there would be invisible to this scan, so the test below insists the two
// counts agree rather than only that every call it saw is known.
var colSinceCall = regexp.MustCompile(`(?:colSince|bitSince)\([^,]+,\s*(SQLServer\d+),\s*"((?:[^"\\]|\\.)*)"`)

// A gate the inventory does not know about is a gate nothing checks against a
// real catalog, and a stale entry is a check of a query that no longer exists.
func TestEveryVersionGateIsInTheInventory(t *testing.T) {
	inSource := map[string]int{}
	colSinceSites, hasColumnSites := 0, 0
	for _, path := range gosmoSourceFiles(t) {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		text := string(src)
		if filepath.Base(path) == "version_gate.go" {
			continue // the declarations themselves, not call sites
		}
		for _, m := range colSinceCall.FindAllStringSubmatch(text, -1) {
			inSource[m[1]+" "+m[2]]++
		}
		colSinceSites += strings.Count(text, "colSince(") + strings.Count(text, "bitSince(")
		hasColumnSites += strings.Count(text, "hasColumnSince(")
	}
	if sum := sumCounts(inSource); sum != colSinceSites {
		t.Errorf("scan matched %d colSince calls but the source has %d — a call site names its column with something other than a literal", sum, colSinceSites)
	}

	inInventory := map[string]int{}
	wantGroupBy := 0
	for _, g := range gatedColumns {
		inInventory[versionConstName(g.since)+" "+g.expr]++
		if g.groupBy {
			wantGroupBy++
		}
	}
	if hasColumnSites != wantGroupBy {
		t.Errorf("source has %d hasColumnSince calls, inventory declares %d groupBy gates", hasColumnSites, wantGroupBy)
	}
	for key, n := range inSource {
		if inInventory[key] != n {
			t.Errorf("gate %q: %d call sites, %d inventory entries", key, n, inInventory[key])
		}
	}
	for key, n := range inInventory {
		if inSource[key] != n {
			t.Errorf("inventory entry %q: %d entries, %d call sites — stale?", key, n, inSource[key])
		}
	}
}

// The column named in each entry must appear in the expression that selects
// it, or the live catalog check asks about a different column than the query
// reads.
func TestEveryInventoryEntryNamesItsColumn(t *testing.T) {
	for _, g := range gatedColumns {
		if !strings.Contains(g.expr, g.column) {
			t.Errorf("%s.%s: expression %q does not name the column", g.view, g.column, g.expr)
		}
	}
}

func sumCounts(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}

// versionConstName renders a ServerVersion the way the source names it, so the
// inventory and the scan compare on the same key.
func versionConstName(v ServerVersion) string {
	switch v {
	case SQLServer2012:
		return "SQLServer2012"
	case SQLServer2014:
		return "SQLServer2014"
	case SQLServer2016:
		return "SQLServer2016"
	case SQLServer2017:
		return "SQLServer2017"
	case SQLServer2019:
		return "SQLServer2019"
	case SQLServer2022:
		return "SQLServer2022"
	case SQLServer2025:
		return "SQLServer2025"
	}
	return "unknown"
}

// gosmoSourceFiles lists the package's non-test .go files.
func gosmoSourceFiles(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	var files []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		files = append(files, name)
	}
	sort.Strings(files)
	return files
}
