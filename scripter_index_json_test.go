package gosmo_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/radix29/gosmo"
	"github.com/radix29/gosmo/gosmotest"
)

// typedIndexFake is ordersFake with one index of the given type, disabled or
// not, on column doc, and the JSON catalog rows of index 1216000.
func typedIndexFake(t *testing.T, typ string, disabled bool, paths ...string) *gosmotest.Fake {
	f := ordersFake(t)
	row := indexRow("jx", 1216000, typ, false, false, 80, "", "NONE")
	row[6] = disabled
	row[14] = nil // no sys.partitions row
	f.OnFunc(read("FROM   sys.indexes i\nLEFT   JOIN sys.hash_indexes", ordersID), gosmotest.Rows(row))
	f.OnFunc(read("FROM   sys.index_columns ic", ordersID), gosmotest.Rows(
		[]any{int64(1216000), "doc", false, false, int64(0)}))
	f.OnFunc(read("AND i.index_id IN (0, 1)", ordersID), gosmotest.Rows([]any{"PRIMARY", false, true, ""}))
	if typ == "JSON" {
		f.OnFunc(read("FROM   sys.json_indexes ji", ordersID), gosmotest.Rows([]any{int64(1216000), true, "PAGE"}))
		var rows [][]any
		for _, p := range paths {
			rows = append(rows, []any{int64(1216000), p})
		}
		f.OnFunc(read("FROM   sys.json_index_paths jp", ordersID), gosmotest.Rows(rows...))
	}
	return f
}

func scriptTypedIndex(t *testing.T, f *gosmotest.Fake, verb gosmo.ScriptVerb) (string, error) {
	t.Helper()
	sc := gosmo.NewScripter(f.Server().DatabaseRef("app"), gosmo.ScriptOptions{Verb: verb})
	return sc.ScriptIndex(context.Background(), "sales", "Orders", "jx")
}

func TestScriptIndexJSONGolden(t *testing.T) {
	const with = "    WITH (OPTIMIZE_FOR_ARRAY_SEARCH = ON, FILLFACTOR = 80, DATA_COMPRESSION = PAGE);\nGO\n\n"
	got, err := scriptTypedIndex(t, typedIndexFake(t, "JSON", true, "$.\"a'b\"", "$.items"), gosmo.ScriptCreate)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "paths", got, "CREATE JSON INDEX [jx]\n    ON [sales].[Orders] ([doc])\n"+
		"    FOR (N'$.\"a''b\"', N'$.items')\n"+with+
		"ALTER INDEX [jx] ON [sales].[Orders] DISABLE;\nGO\n\n")

	// "$" alone is an index created with no FOR.
	if got, err = scriptTypedIndex(t, typedIndexFake(t, "JSON", false, "$"), gosmo.ScriptCreate); err != nil {
		t.Fatal(err)
	}
	golden(t, "whole document", got, "CREATE JSON INDEX [jx]\n    ON [sales].[Orders] ([doc])\n"+with)
}

// An index with no CREATE form is refused, so DROP + CREATE cannot drop what
// it does not recreate. It was scripted as a B-tree under the same name.
func TestScriptIndexRefusesATypeItCannotCreate(t *testing.T) {
	for _, c := range []struct{ name, typ string }{
		{"vector", "VECTOR"}, {"hash", "NONCLUSTERED HASH"}, {"future", "SOMETHING NEW"},
		{"JSON with its paths unread", "JSON"}, {"XML of no known form", "XML"},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, verb := range []gosmo.ScriptVerb{gosmo.ScriptCreate, gosmo.ScriptDropAndCreate} {
				got, err := scriptTypedIndex(t, typedIndexFake(t, c.typ, true), verb)
				if !errors.Is(err, gosmo.ErrUnsupported) || got != "" {
					t.Errorf("verb %v = %q, %v; want ErrUnsupported and no script", verb, got, err)
				}
			}
			got, err := scriptTypedIndex(t, typedIndexFake(t, c.typ, true), gosmo.ScriptDrop)
			if err != nil || !strings.Contains(got, "DROP INDEX IF EXISTS [jx] ON [sales].[Orders]") {
				t.Errorf("DROP = %q, %v", got, err)
			}
		})
	}
}
