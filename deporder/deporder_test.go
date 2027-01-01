package deporder

import (
	"cmp"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// edges reads "a>b c=>d": a needs b, c needs d and is bound to it.
func edges(s string) []Edge[string] {
	var out []Edge[string]
	for f := range strings.FieldsSeq(s) {
		from, to, _ := strings.Cut(f, ">")
		name, bound := strings.CutSuffix(from, "=")
		out = append(out, Edge[string]{From: name, To: to, Bound: bound})
	}
	return out
}

func TestSort(t *testing.T) {
	for _, c := range []struct{ nodes, edges, want, broken string }{
		{"c b a", "", "a b c", ""},
		{"a b c d", "a=>b b=>c", "c b a d", ""},
		{"a b", "a>a a=>missing missing=>b", "a b", ""},
		{"a b", "a>b a=>b", "b a", ""},
		{"a b", "a>b b>a", "a b", "a>b"},
		{"a b", "a=>b b>a", "b a", "b>a"},
		{"a b", "a>b a=>b b>a", "b a", "b>a"},
		// a only waits for the cycle: it is not where to break it.
		{"a b c", "a>b b>c c>b", "b a c", "b>c"},
		{"a b c d", "a>d b>c c>b d>c", "b c d a", "b>c"},
		// Two cycles, one waiting for the other.
		{"a b c d", "a>b b>a c>d d>c a>c", "c d a b", "c>d a>b"},
		{"a b c", "a>b a>c b>a c>a", "a b c", "a>b a>c"},
	} {
		got, broken, err := Sort(strings.Fields(c.nodes), cmp.Compare[string], edges(c.edges))
		if err != nil {
			t.Errorf("%s: %v", c.edges, err)
		}
		var cut []string
		for _, e := range broken {
			cut = append(cut, e.From+">"+e.To)
		}
		if strings.Join(got, " ") != c.want || strings.Join(cut, " ") != c.broken {
			t.Errorf("%s: got %v without %v, want %s without %s", c.edges, got, cut, c.want, c.broken)
		}
	}
}

func TestSortErrors(t *testing.T) {
	if _, _, err := Sort([]string{"a", "a"}, cmp.Compare[string], nil); !errors.Is(err, ErrDuplicate) {
		t.Errorf("a node twice: %v", err)
	}
	_, _, err := Sort(strings.Fields("a b c d"), cmp.Compare[string], edges("a=>b d=>c c=>d"))
	if e, ok := errors.AsType[*CycleError[string]](err); !ok || !slices.Equal(e.Nodes, []string{"c", "d"}) {
		t.Errorf("a bound cycle: %v", err)
	}
}

// Each edge is respected or reported, no bound one is broken, and the order does
// not depend on that of the input.
func TestSortRandom(t *testing.T) {
	for seed := range uint64(500) {
		r := rand.New(rand.NewPCG(seed, 1))
		nodes := r.Perm(30)
		var es []Edge[int]
		for range r.IntN(70) {
			from, to := r.IntN(30), r.IntN(30)
			// Bound edges only go down: they make no cycle.
			es = append(es, Edge[int]{From: from, To: to, Bound: from > to && r.IntN(2) == 0})
		}
		order, broken, err := Sort(nodes, cmp.Compare[int], es)
		if err != nil || len(order) != len(nodes) {
			t.Fatalf("seed %d: %d nodes, %v", seed, len(order), err)
		}
		for _, e := range es {
			if e.From == e.To || slices.Index(order, e.To) < slices.Index(order, e.From) {
				continue
			}
			if e.Bound || !slices.Contains(broken, Edge[int]{From: e.From, To: e.To}) {
				t.Fatalf("seed %d: %v is not respected, broken %v", seed, e, broken)
			}
		}
		r.Shuffle(len(nodes), func(i, j int) { nodes[i], nodes[j] = nodes[j], nodes[i] })
		r.Shuffle(len(es), func(i, j int) { es[i], es[j] = es[j], es[i] })
		again, brokenAgain, _ := Sort(nodes, cmp.Compare[int], es)
		if fmt.Sprint(again, brokenAgain) != fmt.Sprint(order, broken) {
			t.Fatalf("seed %d: another order", seed)
		}
	}
}
