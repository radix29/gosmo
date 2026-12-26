package gosmo

import (
	"fmt"
	"go/ast"
	"go/types"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Never query inside a row loop (CLAUDE.md § Conventions): what runs per row
// runs while the rows hold their connection, so a query there holds one
// connection while acquiring another — pool exhaustion — and runs again when
// the read is retried. This follows every function the package runs per row
// to anything that sends a statement.
func TestNoQueryInsideARowScan(t *testing.T) {
	found, scans := queriesInRowScans(parsePackageSource(t))
	for _, v := range found {
		t.Error(v)
	}
	// A few hundred reads scan rows; far fewer means the scan stopped seeing
	// them and proves nothing.
	if scans < 300 {
		t.Errorf("only %d row scans found", scans)
	}
}

// rowScanSeeds are the functions running an argument while a row is open that
// the source does not show doing it: the row reaches scan from inside a
// retry. Every other one — scanRows, readAll, a family's own — is found by
// following the argument (queriesInRowScans).
var rowScanSeeds = map[string]int{"Server.queryRow": 1, "Database.queryRow": 1, "queryRow": 1}

// queriesInRowScans reports, sorted, each function used per row that sends a
// statement, and how many row scans it checked. A row scan is the body of a
// "for rows.Next()" loop, or the function argument of a call that runs it per
// row. Such a function is one whose own parameter a row scan uses, so readAll
// is found from its literal handed to scanRows, scanRows from appendRow, and
// eachRow from its loop.
func queriesInRowScans(p *packageSource) ([]string, int) {
	sends := p.reaching([]string{sendsSQL, sendsRead}, nil)
	perRow := map[string]map[int]bool{} // function → its arguments run per row
	for k, i := range rowScanSeeds {
		perRow[k] = map[int]bool{i: true}
	}
	values := p.values()

	var found []string
	scans := 0
	// scan checks one row scan in the function k, and reports whether it made
	// a parameter of k a per-row one that was not known to be.
	scan := func(k string, n ast.Node) bool {
		scans++
		grew := false
		for _, n := range p.resolve(n, values) {
			for _, u := range p.usedIn(n) {
				if sends[u] {
					pos := p.fset.Position(n.Pos())
					msg := fmt.Sprintf("%s:%d: %s runs %s per row, which sends a statement while the rows hold their connection"+
						" — fetch the children in one query and group in Go", filepath.Base(pos.Filename), pos.Line, k, u)
					if !slices.Contains(found, msg) {
						found = append(found, msg)
					}
				}
			}
			for i, param := range p.params(k) {
				if _, isFunc := param.Type().Underlying().(*types.Signature); isFunc && p.mentions(n, param) && !perRow[k][i] {
					if perRow[k] == nil {
						perRow[k] = map[int]bool{}
					}
					perRow[k][i] = true
					grew = true
				}
			}
		}
		return grew
	}
	for again := true; again; {
		again, scans = false, 0
		for k, fd := range p.decls {
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.ForStmt:
					if isNextCall(n.Cond) && scan(k, n.Body) {
						again = true
					}
				case *ast.CallExpr:
					for i := range perRow[p.callee(n)] {
						if i < len(n.Args) && scan(k, n.Args[i]) {
							again = true
						}
					}
				}
				return true
			})
		}
	}
	slices.Sort(found)
	return found, scans
}

// isNextCall reports whether e is x.Next() with no argument.
func isNextCall(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "Next"
}

// TestQueryInRowScanScan is the guard's self-test on planted code: a scan
// that queries directly, through a function, a method value, a local, a
// helper of the family's own or a raw loop is caught; one that only scans,
// or queries after its loop, is not.
func TestQueryInRowScanScan(t *testing.T) {
	const helpers = `package gosmo
type rowSource interface { Next() bool; Scan(...any) error }
type querier interface { query(q string) (rowSource, error); queryRow(ctx int, scan func(rowSource) error, q string) error }
type Server struct{ db *sql.DB }
func (s *Server) query(q string) (rowSource, error) { return s.db.QueryContext(q) }
func (s *Server) exec(q string) error { _, err := s.db.ExecContext(q); return err }
type scanFunc = func(...any) error
func eachRow(rows rowSource, row func(scanFunc) error) error {
	for rows.Next() { if err := row(rows.Scan); err != nil { return err } }
	return nil
}
func scanRows[T any](rows rowSource, err error, scan func(scanFunc) (T, error)) error {
	return eachRow(rows, func(s scanFunc) error { _, err := scan(s); return err })
}
func family(rows rowSource, each func(scanFunc) error) error { return eachRow(rows, each) }
func child(s *Server) error { return s.exec("x") }
func fill(v *int) []any { return []any{v} }
func (s *Server) scanThing(scan scanFunc) error { return child(s) }
func (s *Server) scanClean(scan scanFunc) error { var v int; return scan(fill(&v)...) }
`
	for _, c := range []struct{ name, body, want string }{
		{"direct", `eachRow(rows, func(scan scanFunc) error { _, err := s.query("x"); return err })`, "Server.query"},
		{"through a function", `scanRows(rows, nil, func(scan scanFunc) (int, error) { return 0, child(s) })`, "child"},
		{"method value", `eachRow(rows, s.scanThing)`, "Server.scanThing"},
		{"local", `each := func(scan scanFunc) error { return child(s) }; eachRow(rows, each)`, "child"},
		{"family helper", `family(rows, func(scan scanFunc) error { return child(s) })`, "child"},
		{"raw loop", `for rows.Next() { child(s) }`, "child"},
		{"driver in a loop", `for rows.Next() { s.db.QueryRowContext("x") }`, sendsSQL},
		{"querier row", `var q querier; q.queryRow(0, func(r rowSource) error { return child(s) }, "x")`, "child"},
		{"clean literal", `scanRows(rows, nil, func(scan scanFunc) (int, error) { var v int; return v, scan(fill(&v)...) })`, ""},
		{"clean method", `eachRow(rows, s.scanClean)`, ""},
		{"value read before", `n := child(s); for rows.Next() { _ = n }`, ""},
		{"after the loop", `for rows.Next() { rows.Scan() }; child(s)`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := plantedSource(t, helpers+"func planted(s *Server, rows rowSource) {\n"+c.body+"\n}\n")
			got, _ := queriesInRowScans(p)
			if c.want == "" {
				if len(got) != 0 {
					t.Errorf("flagged %q, want nothing", got)
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0], "planted runs "+c.want+" per row") {
				t.Errorf("flagged %q, want planted running %s", got, c.want)
			}
		})
	}
}
