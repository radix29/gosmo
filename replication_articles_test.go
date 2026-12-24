package gosmo_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/radix29/gosmo"
	"github.com/radix29/gosmo/gosmotest"
)

// articleRow is one row of either Articles query.
func articleRow(name string, typ int64, filter string, filterID int64, filterProc string) []any {
	return []any{name, typ, false, "dbo", name, "dbo", name, filter, filterID, filterProc, int64(1), int64(1), ""}
}

var articleColumns = []string{"name", "type", "schema_only", "schema", "object", "dest_owner", "dest_object",
	"filter", "filter_id", "filter_proc", "pre", "option", "description"}

func onlyPublication(t *testing.T, f *gosmotest.Fake) *gosmo.Publication {
	t.Helper()
	pubs, err := f.Server().DatabaseRef("db").Publications(context.Background())
	if err != nil || len(pubs) != 1 {
		t.Fatalf("Publications = %+v, %v; want one", pubs, err)
	}
	return pubs[0]
}

// A manual filter is a procedure and no clause; one the login may not see keeps
// its id, so the article does not read as unfiltered.
func TestArticlesFilterProcedure(t *testing.T) {
	f := gosmotest.New(t)
	f.On("OBJECT_ID(@p1, N'U')", gosmotest.Sets(gosmotest.Set{Columns: []string{"tran", "merge"}, Rows: [][]any{{true, false}}}))
	f.On("FROM   dbo.syspublications", gosmotest.Sets(gosmotest.Set{Columns: make([]string, 23), Rows: [][]any{{
		int64(1), "pub", "", int64(0), int64(0), int64(1), int64(336), int64(3),
		true, true, false, false, int64(1), true, "", false, "", "", false, true, false, false, false}}}))
	f.On("FROM   dbo.sysarticles AS a", gosmotest.Sets(gosmotest.Set{Columns: articleColumns, Rows: [][]any{
		articleRow("Hidden", 3, "", 77, ""),
		articleRow("Manual", 3, "", 42, "dbo.FLTR"),
		articleRow("Plain", 1, "", 0, ""),
	}}))
	arts, err := onlyPublication(t, f).Articles(context.Background())
	if err != nil || len(arts) != 3 {
		t.Fatalf("Articles = %+v, %v; want 3", arts, err)
	}
	for i, want := range []struct {
		id   int
		proc string
	}{{77, ""}, {42, "dbo.FLTR"}, {0, ""}} {
		if a := arts[i]; a.FilterObjectID != want.id || a.FilterProcedure != want.proc || a.PreCreationCommand != "drop" {
			t.Errorf("%s: %d %q %q, want %d %q drop", a.Name, a.FilterObjectID, a.FilterProcedure, a.PreCreationCommand, want.id, want.proc)
		}
	}
}

// The codes sp_addarticle stores for the two kinds, as measured on SQL Server 2025.
func TestArticlesNameSynonymAndAggregateTypes(t *testing.T) {
	f := gosmotest.New(t)
	f.On("OBJECT_ID(@p1, N'U')", gosmotest.Sets(gosmotest.Set{Columns: []string{"tran", "merge"}, Rows: [][]any{{true, false}}}))
	f.On("FROM   dbo.syspublications", gosmotest.Sets(gosmotest.Set{Columns: make([]string, 23), Rows: [][]any{{
		int64(1), "pub", "", int64(0), int64(0), int64(1), int64(336), int64(3),
		true, true, false, false, int64(1), true, "", false, "", "", false, true, false, false, false}}}))
	agg, syn := articleRow("Agg", 96, "", 0, ""), articleRow("Syn", 160, "", 0, "")
	agg[2], syn[2] = true, true
	f.On("FROM   dbo.sysarticles AS a", gosmotest.Sets(gosmotest.Set{Columns: articleColumns, Rows: [][]any{agg, syn}}))
	arts, err := onlyPublication(t, f).Articles(context.Background())
	if err != nil || len(arts) != 2 {
		t.Fatalf("Articles = %+v, %v; want 2", arts, err)
	}
	for i, want := range []string{"aggregate schema only", "synonym schema only"} {
		if a := arts[i]; a.Type != want || !a.SchemaOnly {
			t.Errorf("%s: Type, SchemaOnly = %q, %v; want %q, true", a.Name, a.Type, a.SchemaOnly, want)
		}
	}
}

func mergeArticlesFake(t *testing.T, joins gosmotest.Responder) *gosmotest.Fake {
	f := gosmotest.New(t)
	f.On("OBJECT_ID(@p1, N'U')", gosmotest.Sets(gosmotest.Set{Columns: []string{"tran", "merge"}, Rows: [][]any{{false, true}}}))
	f.On("FROM   dbo.sysmergepublications", gosmotest.Sets(gosmotest.Set{Columns: make([]string, 22), Rows: [][]any{{
		"id", "pub", "", int64(1), int64(14), int64(0), int64(0), true, true, false, false, int64(1),
		true, "", false, "", "", int64(100), int64(0), int64(0), false, int64(14)}}}))
	f.On("FROM   dbo.sysmergesubsetfilters AS f", joins)
	f.On("FROM   dbo.sysmergearticles AS a", gosmotest.Sets(gosmotest.Set{Columns: articleColumns, Rows: [][]any{
		articleRow("Child", 10, "", 0, ""), articleRow("Parent", 10, "Region = 1", 0, ""),
	}}))
	return f
}

func TestMergeArticlesJoinFilters(t *testing.T) {
	f := mergeArticlesFake(t, gosmotest.Sets(gosmotest.Set{
		Columns: []string{"article", "name", "join_article", "clause", "unique_key", "type"},
		Rows: [][]any{
			{"Child", "join", "Parent", "a = b", int64(1), int64(1)},
			{"Child", "record", "Parent", "c = d", int64(0), int64(2)},
			{"Child", "both", "Parent", "e = f", int64(1), int64(3)},
		}}))
	arts, err := onlyPublication(t, f).Articles(context.Background())
	if err != nil || len(arts) != 2 {
		t.Fatalf("Articles = %+v, %v; want 2", arts, err)
	}
	want := []gosmo.ArticleJoinFilter{
		{Name: "join", JoinArticle: "Parent", Clause: "a = b", UniqueKey: true, FiltersRows: true},
		{Name: "record", JoinArticle: "Parent", Clause: "c = d", LogicalRecord: true},
		{Name: "both", JoinArticle: "Parent", Clause: "e = f", UniqueKey: true, FiltersRows: true, LogicalRecord: true},
	}
	if !slices.Equal(arts[0].JoinFilters, want) {
		t.Errorf("Child's join filters = %+v, want %+v", arts[0].JoinFilters, want)
	}
	if arts[1].JoinFilters != nil || arts[1].Filter != "Region = 1" {
		t.Errorf("Parent = %+v, want its own filter and no join filter", arts[1])
	}
}

// A refused join filter read fails the articles: without it a filtered article
// would read as unfiltered.
func TestMergeArticlesJoinFilterFailure(t *testing.T) {
	boom := errors.New("boom")
	f := mergeArticlesFake(t, func(gosmotest.Query) gosmotest.Result { return gosmotest.Result{Err: boom} })
	if arts, err := onlyPublication(t, f).Articles(context.Background()); !errors.Is(err, boom) {
		t.Errorf("Articles = %+v, %v; want the join filter read's error", arts, err)
	}
}
