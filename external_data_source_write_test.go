package gosmo

import (
	"context"
	"testing"
)

func TestCreateExternalDataSourceStatementShape(t *testing.T) {
	for _, tc := range []struct {
		spec CreateExternalDataSourceRequest
		want string
	}{
		{CreateExternalDataSourceRequest{Name: "lh", Location: "https://onelake.dfs.fabric.microsoft.com/ws/lh"},
			`CREATE EXTERNAL DATA SOURCE [lh] WITH (LOCATION = N'https://onelake.dfs.fabric.microsoft.com/ws/lh')`},
		{CreateExternalDataSourceRequest{Name: "b]x", Type: "blob_storage", Location: "https://a/it's", Credential: "c]1"},
			`CREATE EXTERNAL DATA SOURCE [b]]x] WITH (TYPE = BLOB_STORAGE, LOCATION = N'https://a/it''s', CREDENTIAL = [c]]1])`},
	} {
		got, err := tc.spec.createStatement()
		if err != nil || got != tc.want {
			t.Errorf("%+v:\n got %s (%v)\nwant %s", tc.spec, got, err, tc.want)
		}
	}
	for _, bad := range []CreateExternalDataSourceRequest{
		{Location: "https://a"},
		{Name: "x"},
		{Name: "x", Location: "https://a", Type: "HADOOP) DROP TABLE t --"},
	} {
		if _, err := bad.createStatement(); err == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
}

func TestCreateExternalDataSourceScripts(t *testing.T) {
	ctx, script := WithScript(context.Background())
	if _, err := scriptDB().CreateExternalDataSource(ctx, CreateExternalDataSourceRequest{Name: "lh", Location: "https://a/b"}); err != nil {
		t.Fatal(err)
	}
	if got := script.Statements(); len(got) != 1 || got[0] != useAppDB+`CREATE EXTERNAL DATA SOURCE [lh] WITH (LOCATION = N'https://a/b')` {
		t.Errorf("statements %q", got)
	}
}
