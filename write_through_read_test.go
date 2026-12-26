package gosmo

import (
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
)

// K1 (review plan 2026-10-02): a write never goes through the read helpers.
// query/queryRow/queryRowScan retry on a transient connection failure, and a
// connection that breaks after the server ran a write is exactly such a
// failure — so the write runs twice. sp_send_dbmail was the case: a retried
// send queued the message twice. A write that reads a value back uses execScan
// (CLAUDE.md § Conventions).
//
// This scans the SQL handed to every read-helper call: the argument's string
// literals, following an identifier to its const/var or local assignment.
// A temp table or table variable written inside a read is fine — it is the
// read's own scratch, gone with the connection — so INSERT/UPDATE/DELETE on a
// #name or @name are not counted.
//
// Identifiers resolve as packageSource's do: a const, var or local holding SQL
// is declared here.
func TestNoWriteGoesThroughARetryingRead(t *testing.T) {
	// The SQL argument's index for each read helper.
	sqlArg := map[string]int{"query": 1, "queryRow": 2, "queryRowScan": 1, "readByName": 3, "readAll": 3}

	p := parsePackageSource(t)
	fset, info, values := p.fset, p.info, p.values()

	// literals collects the string literals expr is built from.
	var literals func(expr ast.Node, seen map[types.Object]bool) []string
	literals = func(expr ast.Node, seen map[types.Object]bool) []string {
		var out []string
		ast.Inspect(expr, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.BasicLit:
				if n.Kind == token.STRING {
					if s, err := strconv.Unquote(n.Value); err == nil {
						out = append(out, s)
					}
				}
			case *ast.Ident:
				o := info.Uses[n]
				if o == nil || seen[o] {
					return true
				}
				seen[o] = true
				if v, ok := values[o]; ok {
					out = append(out, literals(v, seen)...)
				}
			}
			return true
		})
		return out
	}

	calls := 0
	for _, f := range p.files {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			var name string
			switch fun := call.Fun.(type) {
			case *ast.SelectorExpr:
				name = fun.Sel.Name
			case *ast.Ident:
				name = fun.Name
			}
			i, ok := sqlArg[name]
			if !ok || i >= len(call.Args) {
				return true
			}
			calls++
			for _, lit := range literals(call.Args[i], map[types.Object]bool{}) {
				if m := writeIn(lit); m != "" {
					t.Errorf("%s: %s is handed SQL containing %q — a retried read runs a write twice; use exec, or execScan for a write that reads a value back",
						fset.Position(call.Pos()), name, m)
				}
			}
			return true
		})
	}
	if calls == 0 {
		t.Fatal("no read-helper calls found; the helper names are wrong and this test proves nothing")
	}
}

var (
	sqlWrite = regexp.MustCompile(`(?i)\bEXEC(?:UTE)?\s+(?:\S+\.)?sp_(?:send|add|update|delete)\w*` +
		`|\bINSERT\s+[^\s#@(]` +
		`|\bUPDATE\s+[^\s#@]\S*\s+SET\b` +
		`|\bDELETE\s+[^\s#@]`)
	// INTO/FROM are optional, and RE2 can't look past them to the target, so
	// they are dropped first: "INSERT INTO @t" then reads as "INSERT @t".
	sqlWriteNoise = regexp.MustCompile(`(?i)\b(INSERT|DELETE)\s+(?:INTO|FROM)\s+`)
)

// writeIn is the first write in sql, "" when it has none.
func writeIn(sql string) string {
	return sqlWrite.FindString(sqlWriteNoise.ReplaceAllString(sql, "$1 "))
}

// stubImporter hands back an empty package for every import: the check needs
// only the package's own declarations resolved.
type stubImporter struct{}

func (stubImporter) Import(path string) (*types.Package, error) {
	p := types.NewPackage(path, filepath.Base(path))
	p.MarkComplete()
	return p, nil
}
