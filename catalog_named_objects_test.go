package gosmo_test

import (
	"slices"
	"testing"

	"github.com/radix29/gosmo"
	"github.com/radix29/gosmo/gosmotest"
)

func TestNamedObjects(t *testing.T) {
	f := gosmotest.New(t)
	f.On("o.type IN ('TR','TA','SO','SN')", gosmotest.Rows(
		[]any{"DT", "", "", "ddl_t", false},
		[]any{"IX", "dbo", "T", "IX_T", false},
		[]any{"IX", "dbo", "T", "PK_T", true},
		[]any{"SN", "dbo", "", "Syn", false},
		[]any{"SO", "s", "", "Seq", false},
		[]any{"TR", "s", "U", "tr_U", false},
		[]any{"TA", "s", "U", "tr_clr", false},
	))
	got, err := f.Server().DatabaseRef("app").NamedObjects(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []gosmo.CatalogNamedObject{
		{Kind: gosmo.CatalogDatabaseTrigger, Name: "ddl_t"},
		{Kind: gosmo.CatalogIndex, Schema: "dbo", Parent: "T", Name: "IX_T"},
		{Kind: gosmo.CatalogIndex, Schema: "dbo", Parent: "T", Name: "PK_T", Constraint: true},
		{Kind: gosmo.CatalogSynonym, Schema: "dbo", Name: "Syn"},
		{Kind: gosmo.CatalogSequence, Schema: "s", Name: "Seq"},
		{Kind: gosmo.CatalogTrigger, Schema: "s", Parent: "U", Name: "tr_U"},
		{Kind: gosmo.CatalogTrigger, Schema: "s", Parent: "U", Name: "tr_clr"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
