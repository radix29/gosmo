//go:build livedb

// The defaults of the views are Microsoft's: with each one written out in full,
// sqlpackage finds no difference from the package that leaves them out. It needs
// the tool and no server:
//
//	go test -tags livedb ./dac/model -run TestLive
package model

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/radix29/gosmo/dac/internal/oracle"
)

func TestLiveDefaults(t *testing.T) {
	tool, err := oracle.FindTool()
	if err != nil {
		t.Skip(err)
	}
	for _, name := range []string{"13/schema", "14/options", "17/schema", "17/options", "17/server", "17/memory", "17/fulltext", "projects/shop"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file := filepath.Join("../testdata/packages", name+".dacpac")
			m := mustRead(t, corpusModel(t, file))
			added := 0
			m.all(func(_, e *Element) {
				view := elementViews[e.Type]
				for _, f := range viewTypes[view].fields {
					def := f.def
					if def == "" && view.Field(f.index).Type.Kind() == reflect.Bool {
						def = "False"
					}
					if def == "" || e.Property(f.name) != nil {
						continue
					}
					switch {
					case f.name == "IsMax" && e.Type != "SqlTypeSpecifier": // one view for three types
						continue
					case e.Type == "SqlQueue" && e.Relationship("ActivationProcedure") == nil && (f.name == "IsActivationOn" || f.name == "IsOwner"):
						continue // refused without a procedure, whatever the value
					}
					e.Properties = append(e.Properties, Property{Name: f.name, Value: def})
					added++
				}
			})
			full := filepath.Join(t.TempDir(), "full.dacpac")
			if err := oracle.WriteWithModel(file, full, written(t, m)); err != nil {
				t.Fatal(err)
			}
			// Not always empty: a SQLCMD variable makes a package differ from itself.
			want, err := tool.PackageDiff(t.Context(), file, file)
			if err != nil {
				t.Fatal(err)
			}
			got, err := tool.PackageDiff(t.Context(), full, file)
			if err != nil || !slices.Equal(got, want) {
				t.Errorf("%d defaults written: %v\n%.3000s\nwant\n%s", added, err, strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}
