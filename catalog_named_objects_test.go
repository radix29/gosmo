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
		[]any{"DT", "", "", "ddl_t", false, "", true},
		[]any{"IX", "dbo", "T", "IX_T", false, "NONCLUSTERED COLUMNSTORE", true},
		[]any{"IX", "dbo", "T", "PK_T", true, "CLUSTERED", false},
		[]any{"SN", "dbo", "", "Syn", false, "", false},
		[]any{"SO", "s", "", "Seq", false, "", false},
		[]any{"TR", "s", "U", "tr_U", false, "", true},
		[]any{"TA", "s", "U", "tr_clr", false, "", false},
	))
	got, err := f.Server().DatabaseRef("app").NamedObjects(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []gosmo.CatalogNamedObject{
		{Kind: gosmo.CatalogDatabaseTrigger, Name: "ddl_t", Disabled: true},
		{Kind: gosmo.CatalogIndex, Schema: "dbo", Parent: "T", Name: "IX_T", IndexType: gosmo.IndexTypeColumnStore, Disabled: true},
		{Kind: gosmo.CatalogIndex, Schema: "dbo", Parent: "T", Name: "PK_T", Constraint: true, IndexType: gosmo.IndexTypeClustered},
		{Kind: gosmo.CatalogSynonym, Schema: "dbo", Name: "Syn"},
		{Kind: gosmo.CatalogSequence, Schema: "s", Name: "Seq"},
		{Kind: gosmo.CatalogTrigger, Schema: "s", Parent: "U", Name: "tr_U", Disabled: true},
		{Kind: gosmo.CatalogTrigger, Schema: "s", Parent: "U", Name: "tr_clr"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestStatisticNames(t *testing.T) {
	f := gosmotest.New(t)
	f.On("sys.stats", gosmotest.Rows(
		[]any{"dbo", "T", "PK_T", false, true},
		[]any{"dbo", "T", "_WA_Sys_1", true, false},
		[]any{"s", "V", "st", false, false},
	))
	got, err := f.Server().DatabaseRef("app").StatisticNames(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []gosmo.CatalogStatistic{
		{Schema: "dbo", Parent: "T", Name: "PK_T", Index: true},
		{Schema: "dbo", Parent: "T", Name: "_WA_Sys_1", AutoCreated: true},
		{Schema: "s", Parent: "V", Name: "st"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
