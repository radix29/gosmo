//go:build livedb

// Live verification of CatalogColumn's flags: which columns of a table SELECT *
// returns and an INSERT may name, checked against the server's own SELECT *.
//
//	go test -tags livedb . -run TestLiveCatalogColumnFlags -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// Creates and drops one throwaway database; touches nothing else.
package gosmo

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLiveCatalogColumnFlags(t *testing.T) {
	db, ctx, done := liveDBTimeout(t, 2*time.Minute)
	t.Cleanup(done)
	d, drop := liveScratchDB(t, db, ctx, "gosmo_catalog_flags")
	t.Cleanup(drop)
	liveExecIn(t, d, ctx,
		`CREATE TABLE dbo.t (id int IDENTITY, a int, b AS a * 2, rv rowversion,
  s int SPARSE, cs xml COLUMN_SET FOR ALL_SPARSE_COLUMNS)`,
		`CREATE TABLE dbo.p (id int PRIMARY KEY, f datetime2 GENERATED ALWAYS AS ROW START HIDDEN NOT NULL,
  u datetime2 GENERATED ALWAYS AS ROW END NOT NULL, PERIOD FOR SYSTEM_TIME (f, u))`,
	)
	graph := d.serverMajorVersion() >= int(SQLServer2017)
	if graph {
		liveExecIn(t, d, ctx, `CREATE TABLE dbo.e (w int) AS EDGE`)
	}
	cat, err := d.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	flags := map[string]string{}
	for _, o := range cat.Objects {
		var names []string
		colSet := slices.ContainsFunc(o.Columns, func(c CatalogColumn) bool { return c.IsColumnSet })
		for _, c := range o.Columns {
			for _, f := range []struct {
				on   bool
				name string
			}{{c.IsIdentity, "identity"}, {c.IsComputed, "computed"}, {c.IsSparse, "sparse"},
				{c.IsColumnSet, "columnset"}, {c.GeneratedAlwaysType == 1, "start"}, {c.GeneratedAlwaysType == 2, "end"},
				{c.IsHidden && c.GraphType == 0, "hidden"}} {
				if f.on {
					flags[o.Name] += c.Name + ":" + f.name + " "
				}
			}
			if !c.IsHidden && !(colSet && c.IsSparse) {
				names = append(names, c.Name)
			}
		}
		rows, err := d.query(ctx, "SELECT TOP 0 * FROM dbo."+QuoteName(o.Name))
		if err != nil {
			t.Fatal(err)
		}
		star, err := rows.Columns()
		rows.Close()
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(names, star) {
			t.Errorf("%s: the flags give %v, SELECT * returns %v", o.Name, names, star)
		}
		if o.Name == "e" {
			for _, c := range o.Columns {
				if strings.HasPrefix(c.Name, "$from_id") != (c.GraphType == GraphColumnFromIDComputed) {
					t.Errorf("%s has graph type %d", c.Name, c.GraphType)
				}
			}
		}
	}
	if got, want := flags["t"], "id:identity b:computed s:sparse cs:columnset "; got != want {
		t.Errorf("t: %q, want %q", got, want)
	}
	if got, want := flags["p"], "f:start f:hidden u:end "; got != want {
		t.Errorf("p: %q, want %q", got, want)
	}
	if want := map[bool]int{false: 2, true: 3}[graph]; len(cat.Objects) != want {
		t.Errorf("%d tables, want %d", len(cat.Objects), want)
	}
	if _, err := d.SystemCatalog(ctx); err != nil {
		t.Error(err)
	}
}
