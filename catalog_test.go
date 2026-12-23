package gosmo

import (
	"context"
	"strings"
	"testing"
)

func TestCatalogFabricQueryInsightsSources(t *testing.T) {
	for _, fabric := range []bool{false, true} {
		t.Run(map[bool]string{false: "SQL Server", true: "Fabric Warehouse"}[fabric], func(t *testing.T) {
			d := captureDatabase(t)
			d.server.fabricDW = fabric
			_, _ = d.Catalog(context.Background())
			q := captured.find("FROM")
			if fabric {
				for _, source := range []string{"FROM   sys.all_objects o", "FROM   sys.all_columns c", "JOIN   sys.all_objects o"} {
					if !strings.Contains(q, source) {
						t.Errorf("Fabric catalog does not read %q:\n%s", source, q)
					}
				}
				const filter = "o.type IN ('U','V') AND (o.is_ms_shipped = 0 OR (o.type = 'V' AND SCHEMA_NAME(o.schema_id) = N'queryinsights'))"
				if got := strings.Count(q, filter); got != 2 {
					t.Errorf("Query Insights view filter appears %d times, want objects and columns:\n%s", got, q)
				}
			} else {
				if !strings.Contains(q, "FROM   sys.objects o") || !strings.Contains(q, "FROM   sys.columns c") {
					t.Errorf("native catalog no longer reads user objects and columns:\n%s", q)
				}
				if strings.Contains(q, "sys.all_") || strings.Contains(q, "queryinsights") {
					t.Errorf("Fabric catalog exception leaked into SQL Server:\n%s", q)
				}
			}
		})
	}
}

// graph_type does not exist on SQL Server 2016; naming it there would fail the
// whole catalog.
func TestCatalogGatesGraphType(t *testing.T) {
	for major, want := range map[int]bool{int(SQLServer2016): false, int(SQLServer2017): true} {
		if got := strings.Contains(catalogColumnsSelect(major, "sys.objects", "sys.columns", "1 = 1"), "c.graph_type"); got != want {
			t.Errorf("major %d reads graph_type: %v, want %v", major, got, want)
		}
	}
}

func TestCatalogObjectType(t *testing.T) {
	cases := []struct {
		typeCode string
		want     CatalogObjectType
	}{
		{"V", CatalogView},
		{"U", CatalogTable},
		{"IF", CatalogFunction},
		{"TF", CatalogFunction},
		{"FT", CatalogFunction},
	}
	for _, c := range cases {
		t.Run(c.typeCode, func(t *testing.T) {
			if got := catalogObjectType(c.typeCode); got != c.want {
				t.Errorf("catalogObjectType(%q) = %v, want %v", c.typeCode, got, c.want)
			}
		})
	}
}
