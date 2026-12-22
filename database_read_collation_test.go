package gosmo_test

import (
	"context"
	"strings"
	"testing"

	"github.com/radix29/gosmo/gosmotest"
)

// A database AUTO_CLOSE has closed answers a NULL collation_name in
// sys.databases: ReadCollation asks the database itself, keeps the answer,
// and does not ask again.
func TestReadCollationAsksInsideTheDatabaseOnce(t *testing.T) {
	f := gosmotest.New(t)
	srv := f.Server()
	f.On("DATABASEPROPERTYEX(DB_NAME(), 'Collation')", gosmotest.Rows([]any{"Latin1_General_CS_AS"}))
	d := srv.DatabaseRef("app")
	asked := func() int {
		n := 0
		for _, q := range f.Queries() {
			if strings.Contains(q.Text, "DATABASEPROPERTYEX(DB_NAME(), 'Collation')") {
				n++
			}
		}
		return n
	}
	for range 2 {
		c, err := d.ReadCollation(context.Background())
		if err != nil || c != "Latin1_General_CS_AS" || d.Collation != c || d.CatalogCollation != c {
			t.Fatalf("ReadCollation = %q, %v; Collation %q, CatalogCollation %q", c, err, d.Collation, d.CatalogCollation)
		}
	}
	if n := asked(); n != 1 {
		t.Errorf("collation asked %d times, want once", n)
	}
}
