package gosmo

import (
	"database/sql/driver"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDatabaseRolesKeepRowsWithHiddenOwners(t *testing.T) {
	for _, byName := range []bool{false, true} {
		t.Run(map[bool]string{false: "list", true: "by name"}[byName], func(t *testing.T) {
			d := captureDatabase(t)
			row := []driver.Value{"readers", int64(20), false, nil, `[{"v":"reader"}]`}
			cols := []string{"name", "principal_id", "is_fixed_role", "owner", "members"}
			if byName {
				row = []driver.Value{"readers", int64(20), false, nil, []byte{1}, time.Time{}, time.Time{}, `[{"v":"reader"}]`}
				cols = []string{"name", "principal_id", "is_fixed_role", "owner", "sid", "created", "modified", "members"}
			}
			captured.reset(cannedRow{match: "FROM   sys.database_principals r", cols: cols, row: row})
			var roles []*DatabaseRole
			var err error
			if byName {
				var role *DatabaseRole
				role, err = d.RoleByName(t.Context(), "readers")
				roles = []*DatabaseRole{role}
			} else {
				roles, err = d.Roles(t.Context())
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(roles) != 1 || roles[0].Name != "readers" || roles[0].Owner != "" ||
				!slices.Equal(roles[0].Members, []string{"reader"}) || roles[0].Database() != d {
				t.Fatalf("visible role lost to hidden owner: %+v", roles)
			}
			q := captured.find("FROM   sys.database_principals r")
			if !strings.Contains(q, "LEFT JOIN sys.database_principals p ON p.principal_id = r.owning_principal_id") {
				t.Fatalf("owner visibility must not filter roles: %s", q)
			}
			if captured.count("FROM   sys.database_principals r") != 1 {
				t.Fatal("reading a hidden owner added a lookup")
			}
		})
	}
}

func TestSchemasKeepRowsWithHiddenOwners(t *testing.T) {
	for _, byName := range []bool{false, true} {
		t.Run(map[bool]string{false: "list", true: "by name"}[byName], func(t *testing.T) {
			d := captureDatabase(t)
			captured.reset(cannedRow{
				match: "FROM   sys.schemas s", cols: []string{"name", "schema_id", "owner"},
				row: []driver.Value{"sales", int64(5), nil},
			})
			var schemas []*Schema
			var err error
			if byName {
				var schema *Schema
				schema, err = d.SchemaByName(t.Context(), "sales")
				schemas = []*Schema{schema}
			} else {
				schemas, err = d.Schemas(t.Context())
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(schemas) != 1 || schemas[0].Name != "sales" || schemas[0].Owner != "" ||
				schemas[0].ID != 5 || schemas[0].Database() != d {
				t.Fatalf("visible schema lost to hidden owner: %+v", schemas)
			}
			if q := captured.find("FROM   sys.schemas s"); !strings.Contains(q,
				"LEFT JOIN sys.database_principals p ON p.principal_id = s.principal_id") {
				t.Fatalf("owner visibility must not filter schemas: %s", q)
			}
		})
	}
}

func TestForeignKeysKeepRowsWithHiddenReferences(t *testing.T) {
	for _, byName := range []bool{false, true} {
		t.Run(map[bool]string{false: "list", true: "by name"}[byName], func(t *testing.T) {
			tbl := captureTable(t)
			captured.reset(cannedRow{
				match: "FROM   sys.foreign_keys fk",
				cols: []string{"name", "is_disabled", "is_not_trusted", "is_not_for_replication",
					"delete_action", "update_action", "schema", "table", "columns", "referenced_columns"},
				row: []driver.Value{"FK_parent", true, true, false, "NO_ACTION", "NO_ACTION",
					nil, nil, `[{"v":"parent_id"}]`, nil},
			})
			var keys []*ForeignKey
			var err error
			if byName {
				var key *ForeignKey
				key, err = tbl.ForeignKeyByName(t.Context(), "FK_parent")
				keys = []*ForeignKey{key}
			} else {
				keys, err = tbl.ForeignKeys(t.Context())
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(keys) != 1 || keys[0].Name != "FK_parent" || !keys[0].IsDisabled ||
				keys[0].ReferencedSchema != "" || keys[0].ReferencedTable != "" ||
				!slices.Equal(keys[0].Columns, []string{"parent_id"}) ||
				keys[0].Schema != tbl.Schema || keys[0].TableName != tbl.Name {
				t.Fatalf("visible foreign key lost to hidden reference: %+v", keys)
			}
			if q := captured.find("FROM   sys.foreign_keys fk"); !strings.Contains(q,
				"LEFT JOIN sys.tables rt ON rt.object_id = fk.referenced_object_id") {
				t.Fatalf("reference visibility must not filter foreign keys: %s", q)
			}
		})
	}
}

func TestDatabaseForeignKeys(t *testing.T) {
	d := captureDatabase(t)
	captured.reset(cannedRow{
		match: "FROM   sys.foreign_keys fk",
		cols: []string{"name", "is_disabled", "is_not_trusted", "is_not_for_replication",
			"delete_action", "update_action", "schema", "table", "columns", "referenced_columns",
			"parent_schema", "parent_table"},
		row: []driver.Value{"FK_line", false, false, false, "CASCADE", "NO_ACTION",
			"sales", "Order", `[{"v":"a"},{"v":"b"}]`, `[{"v":"x"},{"v":"y"}]`, "ship", "Line"},
	})
	keys, err := d.ForeignKeys(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[0].Schema != "ship" || keys[0].TableName != "Line" ||
		keys[0].ReferencedSchema != "sales" || keys[0].ReferencedTable != "Order" ||
		!slices.Equal(keys[0].Columns, []string{"a", "b"}) ||
		!slices.Equal(keys[0].ReferencedColumns, []string{"x", "y"}) {
		t.Fatalf("keys = %+v", keys)
	}
	q := captured.find("FROM   sys.foreign_keys fk")
	if !strings.Contains(q, "WHERE  fk.is_ms_shipped = 0") || strings.Contains(q, "@p1") {
		t.Fatalf("want every user key, unparameterised: %s", q)
	}
}

func TestScriptingHiddenOwnersDoesNotInventOwnership(t *testing.T) {
	for _, schema := range []bool{false, true} {
		for _, verb := range []ScriptVerb{ScriptCreate, ScriptDropAndCreate, ScriptDrop} {
			d := captureDatabase(t)
			captured.reset(
				cannedRow{match: "FROM   sys.schemas s", cols: []string{"name", "schema_id", "owner"},
					row: []driver.Value{"sales", int64(5), nil}},
				cannedRow{match: "FROM   sys.database_principals r",
					cols: []string{"name", "id", "fixed", "owner", "sid", "created", "modified", "members"},
					row:  []driver.Value{"readers", int64(20), false, nil, []byte{1}, time.Time{}, time.Time{}, nil}},
			)
			opts := DefaultScriptOptions()
			opts.Verb, opts.ExtendedProperties = verb, false
			sc := NewScripter(d, opts)
			var script string
			var err error
			if schema {
				script, err = sc.ScriptSchema(t.Context(), "sales")
			} else {
				script, err = sc.ScriptDatabaseRole(t.Context(), "readers")
			}
			if verb == ScriptDrop {
				if err != nil || !strings.Contains(script, "DROP ") || strings.Contains(script, "CREATE ") {
					t.Fatalf("schema=%v: hidden owner blocked DROP: %q, %v", schema, script, err)
				}
			} else if !errors.Is(err, ErrDefinitionHidden) || script != "" {
				t.Fatalf("schema=%v verb=%v: unknown owner scripted as a default: %q, %v", schema, verb, script, err)
			}
		}
	}
}

func TestSecurityScriptRefusesHiddenOwnership(t *testing.T) {
	for _, schema := range []bool{false, true} {
		for _, kind := range []ScriptedKind{"", ScriptedPrincipals, ScriptedPermissions} {
			d := captureDatabase(t)
			hidden := cannedRow{match: "FROM   sys.database_principals r",
				cols: []string{"name", "id", "fixed", "owner", "members"},
				row:  []driver.Value{"readers", int64(20), false, nil, nil}}
			if schema {
				hidden = cannedRow{match: "FROM   sys.schemas s",
					cols: []string{"name", "schema_id", "owner"}, row: []driver.Value{"sales", int64(5), nil}}
			}
			captured.reset(hidden, cannedRow{
				match: "SELECT SUSER_SNAME(owner_sid)", cols: []string{"owner", "sid"},
				row: []driver.Value{"sa", []byte{1}},
			}, cannedRow{match: "HAS_PERMS_BY_NAME", cols: []string{"allowed"}, row: []driver.Value{true}},
				cannedRow{match: "FROM   sys.database_permissions perm",
					cols: []string{"grantee", "state", "permission", "class", "class_desc", "major_id", "kind", "schema", "name", "column", "grantor"},
					row:  []driver.Value{"public", "G", "CONNECT", int64(0), "DATABASE", int64(0), nil, nil, nil, nil, ""}})
			sc := NewScripter(d, DefaultScriptOptions())
			var script string
			var err error
			var emittedPermission bool
			if kind != "" {
				var result *DatabaseObjectScript
				result, err = sc.ScriptDatabaseObjectList(t.Context(), ObjectScriptOptions{
					IncludePermissions: true, Kinds: []ScriptedKind{kind},
				})
				if result != nil {
					script = result.String()
					for _, obj := range result.Objects {
						if obj.Kind == ScriptedPermissions && strings.Contains(obj.SQL, "\nGRANT CONNECT TO [public];\n") {
							emittedPermission = true
						}
					}
				}
			} else {
				script, err = sc.ScriptDatabaseSecurity(t.Context())
			}
			if kind == ScriptedPermissions {
				if err != nil || !emittedPermission || strings.Contains(script, "CREATE ROLE") || strings.Contains(script, "CREATE SCHEMA") {
					t.Errorf("schema=%v: permissions-only script did not preserve GRANT-only output: %q, %v", schema, script, err)
				}
			} else if !errors.Is(err, ErrDefinitionHidden) || script != "" {
				t.Errorf("schema=%v kind=%q: unknown owner became caller/dbo-owned recreation: %q, %v", schema, kind, script, err)
			}
		}
	}
}

func TestForeignKeyScriptsRefuseHiddenReferencesBeforeDropping(t *testing.T) {
	for _, verb := range []ScriptVerb{ScriptCreate, ScriptDropAndCreate, ScriptDrop} {
		d := captureDatabase(t)
		captured.reset(tableMetadataRow("dbo", "Child"), cannedRow{
			match: "FROM   sys.foreign_keys fk",
			cols: []string{"name", "disabled", "untrusted", "replication", "delete_action", "update_action",
				"schema", "table", "columns", "referenced_columns"},
			row: []driver.Value{"FK_parent", false, false, false, "NO_ACTION", "NO_ACTION",
				nil, nil, `[{"v":"parent_id"}]`, nil},
		})
		opts := DefaultScriptOptions()
		opts.Verb, opts.ExtendedProperties = verb, false
		script, err := NewScripter(d, opts).ScriptForeignKey(t.Context(), "dbo", "Child", "FK_parent")
		if verb == ScriptDrop {
			if err != nil || !strings.Contains(script, "DROP CONSTRAINT") || strings.Contains(script, "REFERENCES") {
				t.Fatalf("hidden reference blocked DROP: %q, %v", script, err)
			}
		} else if !errors.Is(err, ErrDefinitionHidden) || script != "" {
			t.Fatalf("verb=%v: hidden reference returned an unsafe script: %q, %v", verb, script, err)
		}
	}
}

func TestPrefetchedTableScriptsRefuseIncompleteForeignKeys(t *testing.T) {
	for _, verb := range []ScriptVerb{ScriptCreate, ScriptDropAndCreate, ScriptDrop} {
		d := captureDatabase(t)
		captured.reset(cannedRow{match: "HAS_PERMS_BY_NAME", cols: []string{"allowed"}, row: []driver.Value{true}})
		opts := DefaultScriptOptions()
		opts.Verb, opts.ExtendedProperties = verb, false
		sc := NewScripter(d, opts)
		tbl := &Table{db: d, ObjectID: 1, Schema: "dbo", Name: "Child"}
		sc.tables = &tablePrefetch{
			options: map[int]tableScriptOptions{1: {}},
			cols:    map[int][]*Column{1: {{Name: "parent_id", DataType: DataTypeInt}}},
			fks: map[int][]*ForeignKey{1: {{
				Name: "FK_parent", Columns: []string{"parent_id", "tenant_id"},
				ReferencedSchema: "dbo", ReferencedTable: "Parent", ReferencedColumns: []string{"id"},
			}}},
		}
		script, err := sc.scriptTable(t.Context(), tbl)
		if verb == ScriptDrop {
			if err != nil || !strings.Contains(script, "DROP TABLE") {
				t.Fatalf("incomplete reference blocked DROP: %q, %v", script, err)
			}
		} else if !errors.Is(err, ErrDefinitionHidden) || script != "" {
			t.Fatalf("verb=%v: incomplete reference returned unsafe table recreation: %q, %v", verb, script, err)
		}
		sc.opts.DeferReferences = true
		if script, err := sc.scriptTable(t.Context(), tbl); err != nil || strings.Contains(script, "REFERENCES") {
			t.Fatalf("deferring references still demanded hidden FK metadata: %q, %v", script, err)
		}
	}
}

// TestReferencingForeignKeysCompleteness: sys.foreign_keys hides a key on a
// table the login cannot see, yet its CASCADE still runs, so the list is
// complete only when the probe proves nothing is hidden.
func TestReferencingForeignKeysCompleteness(t *testing.T) {
	key := []driver.Value{"FK_child", false, false, false, "NO_ACTION", "NO_ACTION",
		"my.schema", "Sales.Archive", `[{"v":"pid"}]`, `[{"v":"id"}]`, "dbo", "child"}
	for _, tc := range []struct {
		name                string
		keys                bool
		referenced, seesAll bool
		want                bool
	}{
		{"unreferenced, sees nothing", false, false, false, true},
		{"referenced, no key visible", false, true, true, false},
		{"referenced, sees every table", true, true, true, true},
		{"referenced, some tables hidden", true, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tbl := captureTable(t)
			rows := [][]driver.Value{}
			if tc.keys {
				rows = append(rows, key)
			}
			captured.reset(
				cannedRow{match: "FROM   sys.foreign_keys fk",
					cols: []string{"name", "is_disabled", "is_not_trusted", "is_not_for_replication",
						"delete_action", "update_action", "rschema", "rtable", "columns", "referenced_columns",
						"schema", "table"},
					rows: rows},
				cannedRow{match: "TableHasForeignRef", cols: []string{"referenced", "sees_all"},
					row: []driver.Value{tc.referenced, tc.seesAll}},
			)
			keys, complete, err := tbl.ReferencingForeignKeys(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if complete != tc.want || len(keys) != len(rows) {
				t.Errorf("complete = %v with %d keys, want %v with %d", complete, len(keys), tc.want, len(rows))
			}
			q := captured.find("TableHasForeignRef")
			for _, want := range []string{"sys.user_token", "p.state = 'D'", "p.major_id <> @p1", "USER_NAME() = N'dbo'"} {
				if !strings.Contains(q, want) {
					t.Errorf("probe lacks %q: %s", want, q)
				}
			}
		})
	}
}

// TestReferencingEdgeConstraintsCompleteness: sys.edge_constraints hides a
// constraint on an edge table the login cannot see, yet its CASCADE still
// deletes edges, and no TableHasForeignRef counterpart proves a node table
// unreferenced, so the list is complete only when the login sees every
// table — or when the table cannot be referenced at all.
func TestReferencingEdgeConstraintsCompleteness(t *testing.T) {
	ec := []driver.Value{"ec_knows", "CASCADE", false, false,
		`[{"fs":"dbo","ft":"Person","ts":"dbo","tt":"Person"}]`, "dbo", "Knows"}
	for _, tc := range []struct {
		name             string
		node, ecs, sees  bool
		want, wantProbed bool
	}{
		{"not a node table", false, false, false, true, false},
		{"node, sees every table, none visible", true, false, true, true, true},
		{"node, sees every table, one visible", true, true, true, true, true},
		{"node, some tables hidden, none visible", true, false, false, false, true},
		{"node, some tables hidden, one visible", true, true, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tbl := captureTable(t)
			tbl.IsNode = tc.node
			rows := [][]driver.Value{}
			if tc.ecs {
				rows = append(rows, ec)
			}
			captured.reset(
				cannedRow{match: "FROM   sys.edge_constraints ec",
					cols: []string{"name", "delete_action", "is_disabled", "is_not_trusted", "clauses", "schema", "table"},
					rows: rows},
				cannedRow{match: "sys.user_token", cols: []string{"sees_all"}, row: []driver.Value{tc.sees}},
			)
			ecs, complete, err := tbl.ReferencingEdgeConstraints(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if complete != tc.want || len(ecs) != len(rows) {
				t.Errorf("complete = %v with %d constraints, want %v with %d", complete, len(ecs), tc.want, len(rows))
			}
			if tc.ecs && (ecs[0].Schema != "dbo" || ecs[0].TableName != "Knows" || ecs[0].DeleteAction != "CASCADE" ||
				len(ecs[0].Clauses) != 1 || ecs[0].Clauses[0].FromTable != "Person") {
				t.Errorf("constraint = %+v", *ecs[0])
			}
			q := captured.find("sys.edge_constraint_clauses ecc")
			if probed := q != ""; probed != tc.wantProbed {
				t.Fatalf("queried = %v, want %v", probed, tc.wantProbed)
			}
			if tc.wantProbed && !strings.Contains(q, "ecc.from_object_id = @p1 OR ecc.to_object_id = @p1") {
				t.Errorf("read lacks the from/to predicate: %s", q)
			}
		})
	}
}

// Below SQL Server 2019 there are no edge constraints and no
// sys.edge_constraints to ask: a node table is complete and unqueried.
func TestReferencingEdgeConstraintsBefore2019(t *testing.T) {
	tbl := captureTable(t)
	tbl.IsNode = true
	tbl.db.server.info = &ServerInfo{VersionMajor: 14}
	ecs, complete, err := tbl.ReferencingEdgeConstraints(t.Context())
	if err != nil || !complete || len(ecs) != 0 {
		t.Fatalf("= %v, %v, %v; want empty, complete, nil", ecs, complete, err)
	}
	if q := captured.find("edge_constraint"); q != "" {
		t.Errorf("queried on 2017: %s", q)
	}
}
