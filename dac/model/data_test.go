package model

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestDataColumns(t *testing.T) {
	const dir = "../testdata/packages/17/"
	find := func(m *Model, name string) *Element {
		i := slices.IndexFunc(m.Elements, func(e *Element) bool { return e.Type == "SqlTable" && e.Name == name })
		if i < 0 {
			t.Fatalf("no table %s", name)
		}
		return m.Elements[i]
	}
	m := mustRead(t, corpusModel(t, dir+"types.bacpac"))
	x := m.Index()
	for table, want := range map[string]string{
		"[dbo].[Sparse]":  "id int(0,0,0) false, every xml(0,0,0) true",
		"[dbo].[Aliased]": "id int(0,0,0) false, p varchar(20,0,0) false, pn varchar(20,0,0) true, n nvarchar(-1,0,0) true, nr nvarchar(-1,0,0) false, pr decimal(0,9,3) false, prn decimal(0,9,3) true",
		"[dbo].[Vectors]": "id int(0,0,0) false, v vector(0,0,0) false, vn vector(0,0,0) true",
	} {
		cols, err := x.DataColumns(find(m, table))
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, c := range cols {
			if c.IsMax {
				c.Length = -1
			}
			got = append(got, fmt.Sprintf("%s %s(%d,%d,%d) %t", c.Name, c.Type, c.Length, c.Precision, c.Scale, c.Nullable))
		}
		if s := strings.Join(got, ", "); s != want {
			t.Errorf("%s:\n%s\nwant\n%s", table, s, want)
		}
	}
	// Numbers has two computed columns, one of them persisted.
	cols, err := x.DataColumns(find(m, "[dbo].[Numbers]"))
	if err != nil || slices.ContainsFunc(cols, func(c DataColumn) bool { return c.Name == "c" || c.Name == "cp" }) {
		t.Errorf("%v, %v", cols, err)
	}

	m.Elements = slices.DeleteFunc(m.Elements, func(e *Element) bool { return e.Name == "[dbo].[Phone]" })
	if _, err := m.Index().DataColumns(find(m, "[dbo].[Aliased]")); !errors.Is(err, ErrFormat) {
		t.Errorf("without its alias type: %v", err)
	}
}
