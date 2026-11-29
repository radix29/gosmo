package gosmo_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/radix29/gosmo"
	"github.com/radix29/gosmo/gosmotest"
)

func TestScriptDatabaseObjectListPartitioningByEdition(t *testing.T) {
	for _, fabric := range []bool{false, true} {
		name := "SQLServer"
		if fabric {
			name = "Fabric"
		}
		t.Run(name, func(t *testing.T) {
			f := gosmotest.New(t)
			if fabric {
				f.Info.EngineEdition = gosmo.EngineAzureSynapseSrvls
			}
			partitionRows := gosmotest.Rows()
			if fabric {
				partitionRows = gosmotest.Fail(mssql.Error{
					Number: 15871, Message: "FUNCTION 'SQL_VARIANT_PROPERTY' is not supported.",
				})
			}
			f.On("sys.partition_functions", partitionRows)
			f.On("sys.partition_schemes", partitionRows)
			f.On("FROM   sys.schemas s", gosmotest.Rows([]any{"app", 5, "dbo"}))
			f.On("HAS_PERMS_BY_NAME(DB_NAME(), 'DATABASE'", gosmotest.Rows([]any{true}))
			srv := f.Server()
			f.On("", gosmotest.Rows())
			sc := gosmo.NewScripter(srv.DatabaseRef("app"), gosmo.DefaultScriptOptions())
			res, err := sc.ScriptDatabaseObjectList(context.Background(), gosmo.ObjectScriptOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Objects) != 1 || res.Objects[0].Kind != gosmo.ScriptedSchema ||
				!strings.Contains(res.Objects[0].SQL, "CREATE SCHEMA [app]") {
				t.Fatalf("schema was not scripted: %+v", res.Objects)
			}
			for _, from := range []string{"FROM   sys.partition_functions pf", "FROM   sys.partition_schemes ps"} {
				read := false
				for _, q := range f.Queries() {
					read = read || strings.Contains(q.Text, from)
				}
				if read == fabric {
					t.Errorf("%s read = %v, want %v", from, read, !fabric)
				}
			}
		})
	}
}

func TestScriptDatabaseObjectListPrefetchEdgesByEdition(t *testing.T) {
	for _, c := range []struct {
		name   string
		engine gosmo.EngineEdition
		edges  bool
	}{
		{"SQLServer", gosmo.EngineEnterprise, true},
		{"AzureSQL", gosmo.EngineAzureSQLDatabase, true},
		{"FabricSQLDatabase", gosmo.EngineFabricSQLDatabase, true},
		{"FabricWarehouse", gosmo.EngineAzureSynapseSrvls, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := gosmotest.New(t)
			f.Info.EngineEdition = c.engine
			when := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
			f.On("SELECT t.object_id, SCHEMA_NAME(t.schema_id), t.name",
				gosmotest.Rows([]any{100, "dbo", "T", when, when, false, false, false, false, false, false, false}))
			stop := errors.New("table metadata read failed")
			batchRead := false
			f.On("c.object_id IN (SELECT object_id FROM sys.tables)", func(q gosmotest.Query) gosmotest.Result {
				batchRead = true
				edges := strings.Contains(q.Text, "sys.edge_constraint_clauses")
				if edges != c.edges {
					t.Errorf("edge metadata read = %v, want %v", edges, c.edges)
				}
				if edges && !c.edges {
					return gosmotest.Fail(mssql.Error{
						Number: 15871, Message: "'edge_constraint_clauses' is not supported.",
					})(q)
				}
				return gosmotest.Fail(stop)(q)
			})
			srv := f.Server()
			f.On("", gosmotest.Rows())
			sc := gosmo.NewScripter(srv.DatabaseRef("app"), gosmo.DefaultScriptOptions())
			_, err := sc.ScriptDatabaseObjectList(context.Background(), gosmo.ObjectScriptOptions{
				Kinds: []gosmo.ScriptedKind{gosmo.ScriptedTable},
			})
			if !batchRead || !errors.Is(err, stop) {
				t.Fatalf("prefetch read = %v, error = %v; want the metadata error preserved", batchRead, err)
			}
		})
	}
}

func TestScriptDatabaseObjectListFabricConsumesPrefetchResults(t *testing.T) {
	for _, statistics := range []bool{false, true} {
		name := "WithoutStatistics"
		if statistics {
			name = "WithStatistics"
		}
		t.Run(name, func(t *testing.T) {
			f := gosmotest.New(t)
			f.Info.EngineEdition = gosmo.EngineAzureSynapseSrvls
			when := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
			f.On("SELECT t.object_id, SCHEMA_NAME(t.schema_id), t.name",
				gosmotest.Rows([]any{100, "dbo", "T", when, when, false, false, false, false, false, false, false}))
			count := 7
			if statistics {
				count++
			}
			f.On("c.object_id IN (SELECT object_id FROM sys.tables)",
				gosmotest.Sets(make([]gosmotest.Set, count)...))
			stop := errors.New("dependency processing reached")
			f.On("HAS_PERMS_BY_NAME(DB_NAME(), 'DATABASE'", gosmotest.Fail(stop))
			srv := f.Server()
			f.On("", gosmotest.Rows())
			opts := gosmo.DefaultScriptOptions()
			opts.Statistics = statistics
			sc := gosmo.NewScripter(srv.DatabaseRef("app"), opts)
			_, err := sc.ScriptDatabaseObjectList(context.Background(), gosmo.ObjectScriptOptions{
				Kinds: []gosmo.ScriptedKind{gosmo.ScriptedTable},
			})
			if !errors.Is(err, stop) {
				t.Fatalf("prefetch did not reach dependency processing: %v", err)
			}
		})
	}
}
