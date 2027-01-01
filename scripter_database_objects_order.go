package gosmo

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/radix29/gosmo/deporder"
)

// ============================================================
// Dependency ordering for a whole-database script
// ============================================================

// orderNode is one object in the dependency graph of a database script.
// rank breaks ties between objects that are ready together, so the output is
// deterministic: lower rank first, then schema, then name.
type orderNode struct {
	key          string
	rank         int
	schema, name string
}

// orderEdge says from needs to: to must be created before from. bound marks
// a schema-bound reference, which can never be broken.
type orderEdge struct {
	from, to string
	bound    bool
}

// compare falls back on the key, so that no two nodes are equal: a type and a
// table can have the same name.
func (a orderNode) compare(b orderNode) int {
	return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(a.schema, b.schema), cmp.Compare(a.name, b.name), cmp.Compare(a.key, b.key))
}

// orderObjects sorts nodes so every object follows what it references
// (deporder.Sort, ties by orderNode.compare). An edge naming a node that is
// not in the set, and a self-reference, is ignored.
//
// A cycle can only be made of references SQL Server resolves late (a
// procedure calling a procedure, a view of a function that reads the view's
// table), since a cycle of schema-bound ones could not have been created. It
// is broken at its lowest-ordered node whose still-unmet references are all
// unbound, and each broken reference is returned as a warning. A cycle
// with no such node is an internal error, and so is a duplicate node key: it
// would emit one object twice and drop the other without a trace.
func orderObjects(nodes []orderNode, edges []orderEdge) ([]orderNode, []string, error) {
	byKey := make(map[string]orderNode, len(nodes))
	keys := make([]string, 0, len(nodes))
	for _, n := range nodes {
		if _, dup := byKey[n.key]; dup {
			return nil, nil, fmt.Errorf("gosmo: script database objects: duplicate object key %q", n.key)
		}
		byKey[n.key] = n
		keys = append(keys, n.key)
	}
	needs := make([]deporder.Edge[string], 0, len(edges))
	for _, e := range edges {
		needs = append(needs, deporder.Edge[string]{From: e.from, To: e.to, Bound: e.bound})
	}
	order, broken, err := deporder.Sort(keys, func(a, b string) int { return byKey[a].compare(byKey[b]) }, needs)
	if err != nil {
		if c, ok := errors.AsType[*deporder.CycleError[string]](err); ok {
			slices.Sort(c.Nodes)
			return nil, nil, fmt.Errorf("gosmo: script database objects: a cycle of schema-bound references among %s", strings.Join(c.Nodes, ", "))
		}
		return nil, nil, fmt.Errorf("gosmo: script database objects: %w", err)
	}
	out := make([]orderNode, 0, len(order))
	for _, k := range order {
		out = append(out, byKey[k])
	}
	var warnings []string
	for _, e := range broken {
		warnings = append(warnings, warningf("dependency cycle broken: %s -> %s", byKey[e.From].display(), byKey[e.To].display()))
	}
	return out, warnings, nil
}

func (a orderNode) display() string {
	if a.schema == "" {
		return QuoteName(a.name)
	}
	return qualifiedName(a.schema, a.name)
}
