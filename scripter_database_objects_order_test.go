package gosmo

import (
	"slices"
	"strings"
	"testing"
)

func testNodes(names ...string) []orderNode {
	var out []orderNode
	for _, n := range names {
		out = append(out, orderNode{key: objectKey('o', "dbo", n), rank: 0, schema: "dbo", name: n})
	}
	return out
}

func orderNames(t *testing.T, nodes []orderNode, edges []orderEdge) ([]string, []string) {
	t.Helper()
	got, warn, err := orderObjects(nodes, edges)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, n := range got {
		names = append(names, n.name)
	}
	return names, warn
}

func edge(from, to string, bound bool) orderEdge {
	return orderEdge{from: objectKey('o', "dbo", from), to: objectKey('o', "dbo", to), bound: bound}
}

func TestOrderObjectsDependenciesFirst(t *testing.T) {
	// v3 -> v2 -> v1 -> t; names sort the other way round.
	got, warn := orderNames(t, testNodes("a_v3", "b_v2", "c_v1", "d_t", "z_free"),
		[]orderEdge{edge("a_v3", "b_v2", true), edge("b_v2", "c_v1", true), edge("c_v1", "d_t", true)})
	want := []string{"d_t", "c_v1", "b_v2", "a_v3", "z_free"}
	if !slices.Equal(got, want) || len(warn) != 0 {
		t.Errorf("got %v %v, want %v", got, warn, want)
	}
}

// A table or alias type bound to a rule or default (sp_bindrule,
// sp_bindefault) has a bound edge to it: its script calls sp_bind*, so the
// rule comes first whatever the names, and even when the table is in a
// cycle that must be broken (the bound edge is never the one broken).
func TestOrderObjectsBindingBeforeBoundObject(t *testing.T) {
	ty := orderEdge{from: objectKey('t', "dbo", "a_qty"), to: objectKey('o', "dbo", "z_rule"), bound: true}
	nodes := append(testNodes("b_t", "z_rule", "c_p"), orderNode{key: objectKey('t', "dbo", "a_qty"), schema: "dbo", name: "a_qty"})
	got, _ := orderNames(t, nodes, []orderEdge{
		edge("b_t", "z_rule", true), ty, edge("b_t", "c_p", false), edge("c_p", "b_t", false)})
	if i, j, k := slices.Index(got, "z_rule"), slices.Index(got, "b_t"), slices.Index(got, "a_qty"); i < 0 || i > j || i > k {
		t.Errorf("got %v, want z_rule before b_t and a_qty", got)
	}
}

func TestOrderObjectsRankThenName(t *testing.T) {
	nodes := []orderNode{
		{key: "o:dbo.b", rank: 4, schema: "dbo", name: "b"},
		{key: "o:dbo.a", rank: 7, schema: "dbo", name: "a"},
		{key: "o:dbo.c", rank: 4, schema: "dbo", name: "c"},
	}
	got, _ := orderNames(t, nodes, nil)
	if !slices.Equal(got, []string{"b", "c", "a"}) {
		t.Errorf("got %v", got)
	}
}

func TestOrderObjectsIgnoresSelfAndUnknownEdges(t *testing.T) {
	got, warn := orderNames(t, testNodes("a", "b"),
		[]orderEdge{edge("a", "a", false), edge("a", "missing", true)})
	if !slices.Equal(got, []string{"a", "b"}) || len(warn) != 0 {
		t.Errorf("got %v %v", got, warn)
	}
}

func TestOrderObjectsBreaksUnboundCycle(t *testing.T) {
	// p1 <-> p2, and p3 needs p2 (bound edges never broken).
	got, warn := orderNames(t, testNodes("p1", "p2", "p3"),
		[]orderEdge{edge("p1", "p2", false), edge("p2", "p1", false), edge("p3", "p2", true)})
	if !slices.Equal(got, []string{"p1", "p2", "p3"}) {
		t.Errorf("got %v", got)
	}
	if len(warn) != 1 || !strings.Contains(warn[0], "[dbo].[p1] -> [dbo].[p2]") {
		t.Errorf("warnings %v", warn)
	}
}

// a_report only calls a procedure of the cycle: breaking the cycle there, as was
// done once, made it too early and warned of a reference that was none.
func TestOrderObjectsBreaksInsideTheCycle(t *testing.T) {
	got, warn := orderNames(t, testNodes("a_report", "p1", "p2"),
		[]orderEdge{edge("a_report", "p1", false), edge("p1", "p2", false), edge("p2", "p1", false)})
	if !slices.Equal(got, []string{"p1", "a_report", "p2"}) || len(warn) != 1 || !strings.Contains(warn[0], "[dbo].[p1] -> [dbo].[p2]") {
		t.Errorf("got %v %v", got, warn)
	}
}

func TestOrderObjectsBreaksAtNodeWithoutBoundWait(t *testing.T) {
	// v1 (lowest) needs p2 bound; p2 needs v1 unbound: only p2 can be broken.
	got, warn := orderNames(t, testNodes("v1", "p2"),
		[]orderEdge{edge("v1", "p2", true), edge("p2", "v1", false)})
	if !slices.Equal(got, []string{"p2", "v1"}) || len(warn) != 1 {
		t.Errorf("got %v %v", got, warn)
	}
}

func TestOrderObjectsBoundCycleIsAnError(t *testing.T) {
	_, _, err := orderObjects(testNodes("a", "b"), []orderEdge{edge("a", "b", true), edge("b", "a", true)})
	if err == nil || !strings.Contains(err.Error(), "schema-bound") {
		t.Errorf("err = %v", err)
	}
}

func TestOrderObjectsDeterministic(t *testing.T) {
	nodes := testNodes("n1", "n2", "n3", "n4", "n5", "n6")
	edges := []orderEdge{edge("n1", "n4", false), edge("n4", "n1", false), edge("n2", "n6", true)}
	first, _ := orderNames(t, nodes, edges)
	for range 20 {
		if got, _ := orderNames(t, nodes, edges); !slices.Equal(got, first) {
			t.Fatalf("order changed: %v vs %v", got, first)
		}
	}
}

// A dot inside a name must not make two objects share a key: [a.b].[c] and
// [a].[b.c] once both keyed "o:a.b.c", so one was scripted twice and the
// other never.
func TestObjectKeyIsInjective(t *testing.T) {
	pairs := [][2]string{{"a.b", "c"}, {"a", "b.c"}, {"a]", "b"}, {"a", "]b"}, {"a].[b", "c"}, {"a", "b].[c"}}
	seen := map[string][2]string{}
	for _, p := range pairs {
		k := objectKey('o', p[0], p[1])
		if prev, dup := seen[k]; dup {
			t.Errorf("objectKey(%q, %q) = objectKey(%q, %q) = %q", p[0], p[1], prev[0], prev[1], k)
		}
		seen[k] = p
	}
	if objectKey('o', "s", "n") == objectKey('t', "s", "n") {
		t.Error("prefix ignored")
	}
}

func TestOrderObjectsDuplicateKeyIsAnError(t *testing.T) {
	_, _, err := orderObjects(testNodes("a", "a"), nil)
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("err = %v", err)
	}
}

// TestDatabaseObjectWarningsAreCommentSafe pins that the warnings hold no
// control character where they are made, not only once String writes them:
// Warnings is exported, and callers (gossms's CLI) print it as is.
func TestDatabaseObjectWarningsAreCommentSafe(t *testing.T) {
	hostile := "a\rSELECT 'injected' AS x--"
	_, cycle := orderNames(t, testNodes(hostile, "b"),
		[]orderEdge{edge(hostile, "b", false), edge("b", hostile, false)})
	_, late, err := scriptQueue(t.Context(), []pendingObject{{
		obj:  ScriptedObject{Kind: ScriptedProcedure, Schema: "dbo", Name: hostile},
		late: []string{objectKey('o', "dbo", hostile+"2")},
		gen:  func() (string, error) { return "SELECT 1\n", nil },
	}}, map[string]bool{objectKey('o', "dbo", hostile+"2"): true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	warn := append(cycle, late...)
	if len(warn) != 2 {
		t.Fatalf("want a cycle and a late-reference warning, got %q", warn)
	}
	for _, w := range warn {
		if strings.ContainsAny(w, "\r\n") || !strings.Contains(w, "injected") {
			t.Errorf("warning not comment-safe or lost the name: %q", w)
		}
	}
	for line := range strings.Lines((&DatabaseObjectScript{Warnings: warn}).String()) {
		if !strings.HasPrefix(line, "-- ") {
			t.Errorf("line outside the warning comments: %q", line)
		}
	}
}
