package gosmo

import (
	"strings"
	"testing"
)

// The table script leaves a comment for an index it cannot create, and does
// not disable it: ALTER INDEX would name an index the script never made.
func TestTableScriptCommentsOutAnIndexOfUnknownType(t *testing.T) {
	var sb strings.Builder
	writeTableDependents(&sb, []*Index{{Name: "vx", Type: "VECTOR", IsDisabled: true,
		KeyColumns: []IndexColumn{{Name: "v"}}}}, nil, tableScriptParts{}, "[dbo].[T]", ScriptOptions{})
	want := "-- VECTOR index [vx] on [dbo].[T] is not scripted (its DDL has no generic form here).\n\n"
	if got := sb.String(); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}
