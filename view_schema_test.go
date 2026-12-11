package gosmo

import (
	"database/sql/driver"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestViewsInSchemaIncludesShippedViewsAndBindsSchema(t *testing.T) {
	d := captureTable(t).db
	created := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	schema := "query'insights]"
	captured.reset(cannedRow{
		match: "FROM   sys.all_views o",
		cols:  []string{"object_id", "schema", "name", "create_date", "modify_date", "bound"},
		rows: [][]driver.Value{
			{int64(1), schema, "exec_requests_history", created, created, false},
			{int64(2), schema, "future_view", created, created, true},
		},
	})
	views, err := d.ViewsInSchema(t.Context(), schema)
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 2 || views[0].Name != "exec_requests_history" || views[1].Name != "future_view" {
		t.Fatalf("views = %+v", views)
	}
	for _, v := range views {
		if v.Schema != schema || v.Database() != d || !v.CreateDate.Equal(created) {
			t.Errorf("view lost its catalog identity: %+v", v)
		}
	}
	q, args := captured.findArgs("FROM   sys.all_views o")
	if !strings.Contains(q, "SCHEMA_NAME(o.schema_id) COLLATE DATABASE_DEFAULT = @p1") ||
		strings.Contains(q, "is_ms_shipped") || strings.Contains(q, "schema_id IN") ||
		strings.Contains(q, schema) || !slices.Equal(args, []any{schema}) {
		t.Fatalf("schema listing is not bound or excludes shipped views: %s, %#v", q, args)
	}

	captured.reset()
	views, err = d.ViewsInSchema(t.Context(), "absent")
	if err != nil || len(views) != 0 {
		t.Fatalf("empty schema = %v, %v", views, err)
	}
	if _, err := d.ViewsInSchema(t.Context(), ""); !errors.Is(err, ErrSchemaRequired) {
		t.Fatalf("empty schema name error = %v", err)
	}
}
