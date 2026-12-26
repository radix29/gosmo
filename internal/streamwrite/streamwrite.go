// Package streamwrite marks the context of a write gosmo sends as a query, to
// read its messages (gosmo.WithMessages). gosmotest records such a statement as
// the Exec it stands for; without the mark it looks like any query reading
// messages, a query editor's SELECT included.
package streamwrite

import "context"

type key struct{}

// Mark is ctx marked as carrying a write.
func Mark(ctx context.Context) context.Context { return context.WithValue(ctx, key{}, true) }

// Marked reports whether Mark made ctx or an ancestor of it.
func Marked(ctx context.Context) bool {
	m, _ := ctx.Value(key{}).(bool)
	return m
}
