// Package deporder sorts things that need each other, as the objects of a
// database do, so that each comes after what it needs. It imports only the
// standard library, so a consumer that orders the objects of a file need not
// link the mssql driver, as importing gosmo does.
//
// gosmo orders its own scripts with it.
package deporder

import (
	"container/heap"
	"errors"
	"fmt"
	"slices"
)

// Edge says From needs To: To comes first.
type Edge[K comparable] struct {
	From, To K
	// Bound marks a need that cannot be put off, such as that of a view for its
	// table. One that is not Bound can be broken when it is part of a cycle: SQL
	// Server creates a procedure before the procedure it calls.
	Bound bool
}

// ErrDuplicate is a node that is there twice.
var ErrDuplicate = errors.New("duplicate node")

// CycleError is a cycle of bound edges, for which there is no order.
type CycleError[K comparable] struct {
	Nodes []K // those of the cycle, and of other cycles tied up with it, sorted
}

func (e *CycleError[K]) Error() string {
	return fmt.Sprintf("a cycle of bound edges among %v", e.Nodes)
}

// Sort orders nodes so that each follows what it needs. Among those that are
// ready together the lowest by cmp comes first, which must tell any two apart
// for the order to be the same each time. An edge from a node to itself, or with
// an end that is not in nodes, is ignored; two edges between the same nodes are
// one, Bound if either is.
//
// A cycle is broken at its lowest node that has no bound edge into it; broken has
// the edges that the order does not respect. When every node of a cycle has one,
// the error is a [CycleError].
func Sort[K comparable](nodes []K, cmp func(a, b K) int, edges []Edge[K]) (order []K, broken []Edge[K], err error) {
	known := make(map[K]bool, len(nodes))
	for _, n := range nodes {
		if known[n] {
			return nil, nil, fmt.Errorf("%w: %v", ErrDuplicate, n)
		}
		known[n] = true
	}
	waiting := map[K]map[K]bool{} // node -> what it still needs -> bound
	dependents := map[K][]K{}
	for _, e := range edges {
		if e.From == e.To || !known[e.From] || !known[e.To] {
			continue
		}
		if waiting[e.From] == nil {
			waiting[e.From] = map[K]bool{}
		}
		bound, dup := waiting[e.From][e.To]
		if !dup {
			dependents[e.To] = append(dependents[e.To], e.From)
		}
		waiting[e.From][e.To] = bound || e.Bound
	}

	ready := &queue[K]{cmp: cmp}
	for _, n := range nodes {
		if len(waiting[n]) == 0 {
			ready.items = append(ready.items, n)
		}
	}
	heap.Init(ready)
	order = make([]K, 0, len(nodes))
	for len(order) < len(nodes) {
		if ready.Len() == 0 {
			pick, err := breakAt(nodes, cmp, waiting)
			if err != nil {
				return nil, nil, err
			}
			var cut []Edge[K]
			for to := range waiting[pick] {
				cut = append(cut, Edge[K]{From: pick, To: to})
			}
			slices.SortFunc(cut, func(a, b Edge[K]) int { return cmp(a.To, b.To) })
			broken = append(broken, cut...)
			delete(waiting, pick)
			heap.Push(ready, pick)
		}
		n := heap.Pop(ready).(K)
		order = append(order, n)
		for _, d := range dependents[n] {
			if _, ok := waiting[d][n]; !ok {
				continue // broken before
			}
			delete(waiting[d], n)
			if len(waiting[d]) == 0 {
				delete(waiting, d)
				heap.Push(ready, d)
			}
		}
	}
	return order, broken, nil
}

// breakAt picks the node whose needs are given up when nothing is ready. It is one
// of a cycle that waits for nothing outside itself: what only waits for a cycle
// need not be touched.
func breakAt[K comparable](nodes []K, cmp func(a, b K) int, waiting map[K]map[K]bool) (K, error) {
	var pick K
	found := false
	var stuck []K
	for _, c := range closedCycles(nodes, waiting) {
		for _, n := range c {
			unbound := true
			for _, bound := range waiting[n] {
				unbound = unbound && !bound
			}
			if unbound && (!found || cmp(n, pick) < 0) {
				pick, found = n, true
			}
		}
		stuck = append(stuck, c...)
	}
	if !found {
		slices.SortFunc(stuck, cmp)
		return pick, &CycleError[K]{Nodes: stuck}
	}
	return pick, nil
}

// closedCycles is the strongly connected components of the graph of what waits
// that have no edge out of them (Tarjan's algorithm, without recursion, as a chain
// of objects can be long).
func closedCycles[K comparable](nodes []K, waiting map[K]map[K]bool) [][]K {
	type frame struct {
		node K
		next []K // needs not looked at yet
	}
	needs := func(n K) []K {
		var out []K
		for to := range waiting[n] {
			out = append(out, to)
		}
		return out
	}
	index, low := map[K]int{}, map[K]int{}
	component := map[K]int{} // of the nodes that are done, from 1
	components := 0
	var stack []K
	var out [][]K
	for _, start := range nodes {
		if index[start] != 0 || len(waiting[start]) == 0 {
			continue
		}
		visit := func(n K) frame {
			index[n] = len(index) + 1
			low[n] = index[n]
			stack = append(stack, n)
			return frame{n, needs(n)}
		}
		for calls := []frame{visit(start)}; len(calls) > 0; {
			f := &calls[len(calls)-1]
			if len(f.next) > 0 {
				to := f.next[0]
				f.next = f.next[1:]
				switch {
				case index[to] == 0:
					calls = append(calls, visit(to))
				case component[to] == 0:
					low[f.node] = min(low[f.node], index[to])
				}
				continue
			}
			n := f.node
			calls = calls[:len(calls)-1]
			if len(calls) > 0 {
				up := calls[len(calls)-1].node
				low[up] = min(low[up], low[n])
			}
			if low[n] != index[n] {
				continue
			}
			components++
			i := slices.Index(stack, n)
			members := slices.Clone(stack[i:])
			stack = stack[:i]
			for _, m := range members {
				component[m] = components
			}
			closed := true
			for _, m := range members {
				for to := range waiting[m] {
					closed = closed && component[to] == components
				}
			}
			if closed {
				out = append(out, members)
			}
		}
	}
	return out
}

type queue[K any] struct {
	items []K
	cmp   func(a, b K) int
}

func (q *queue[K]) Len() int           { return len(q.items) }
func (q *queue[K]) Less(i, j int) bool { return q.cmp(q.items[i], q.items[j]) < 0 }
func (q *queue[K]) Swap(i, j int)      { q.items[i], q.items[j] = q.items[j], q.items[i] }
func (q *queue[K]) Push(x any)         { q.items = append(q.items, x.(K)) }
func (q *queue[K]) Pop() any {
	n := q.items[len(q.items)-1]
	q.items = q.items[:len(q.items)-1]
	return n
}
