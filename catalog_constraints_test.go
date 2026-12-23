package gosmo_test

import (
	"slices"
	"testing"

	"github.com/radix29/gosmo"
	"github.com/radix29/gosmo/gosmotest"
)

func TestTableConstraints(t *testing.T) {
	f := gosmotest.New(t)
	// sys.objects.type is CHAR(2), so a one-letter code arrives padded.
	f.On("t.object_id = o.parent_object_id", gosmotest.Rows(
		[]any{"dbo", "T", "CK_T", "C "},
		[]any{"dbo", "T", "DF_T", "D "},
		[]any{"dbo", "T", "EC_T", "EC"},
		[]any{"dbo", "T", "FK_T", "F "},
		[]any{"dbo", "T", "PK_T", "PK"},
		[]any{"s", "U", "UQ_U", "UQ"},
	))
	got, err := f.Server().DatabaseRef("app").TableConstraints(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []gosmo.CatalogConstraint{
		{Schema: "dbo", Table: "T", Name: "CK_T", Kind: gosmo.CatalogCheckConstraint},
		{Schema: "dbo", Table: "T", Name: "DF_T", Kind: gosmo.CatalogDefaultConstraint},
		{Schema: "dbo", Table: "T", Name: "EC_T", Kind: gosmo.CatalogEdgeConstraint},
		{Schema: "dbo", Table: "T", Name: "FK_T", Kind: gosmo.CatalogForeignKey},
		{Schema: "dbo", Table: "T", Name: "PK_T", Kind: gosmo.CatalogPrimaryKey},
		{Schema: "s", Table: "U", Name: "UQ_U", Kind: gosmo.CatalogUniqueConstraint},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
