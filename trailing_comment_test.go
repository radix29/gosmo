package gosmo

import "testing"

// A filter ending in a -- comment does not swallow the clauses written after
// it: the server would build the index offline on the default filegroup, or
// the statistic with a default sample, and report no error.
func TestFilterTrailingCommentKeepsTheRest(t *testing.T) {
	const (
		index = "CREATE NONCLUSTERED INDEX [ix] ON [dbo].[t] ([a] ASC) WHERE "
		stat  = "CREATE STATISTICS [st] ON [dbo].[t] ([a]) WHERE "
	)
	for _, c := range []struct{ filter, written string }{
		{"a > 1", "a > 1"},
		{"a > 1 -- big", "a > 1 -- big\n"},
		{"a > 1 --", "a > 1 --\n"},
		// Already ended, or not a line comment at all.
		{"a > 1 -- big\n", "a > 1 -- big\n"},
		{"a > 1 -- big\n AND a < 9", "a > 1 -- big\n AND a < 9"},
		{"a > 1 /* -- big */", "a > 1 /* -- big */"},
		{"b = '-- big'", "b = '-- big'"},
		{"[a--b] > 1", "[a--b] > 1"},
	} {
		got, err := buildCreateIndexStatement("[dbo].[t]", 0, CreateIndexRequest{
			Name: "ix", KeyColumns: []IndexColumnDef{{Name: "a"}}, FilterDefinition: c.filter, Online: true, FileGroup: "fg"})
		if want := index + c.written + " WITH (ONLINE = ON) ON [fg]"; err != nil || got != want {
			t.Errorf("index, filter %q: %q, %v; want %q", c.filter, got, err, want)
		}
		got, err = buildCreateStatisticStatement("[dbo].[t]", CreateStatisticRequest{
			Name: "st", Columns: []string{"a"}, FilterDefinition: c.filter, FullScan: true, NoRecompute: true})
		if want := stat + c.written + " WITH FULLSCAN, NORECOMPUTE"; err != nil || got != want {
			t.Errorf("statistic, filter %q: %q, %v; want %q", c.filter, got, err, want)
		}
	}
}
