package gosmo

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// packageSource is a package's non-test source, parsed and resolved, with the
// call graph the source guards walk (TestNoQueryInsideARowScan,
// TestSweepCoversEveryRead, TestEveryWriteHasAScriptChange).
//
// Identifiers resolve through go/types over the package's own declarations:
// every import is an empty stub (stubImporter), so nothing waits on
// type-checking the driver, and the type errors that leaves are ignored. A
// function or method declared here resolves all the same, to its own
// receiver's: Login.Drop is not Job.Drop.
type packageSource struct {
	fset  *token.FileSet
	files []*ast.File
	info  *types.Info
	decls map[string]*ast.FuncDecl // by sourceKey
	uses  map[string][]string      // sourceKey → the functions its body uses
}

// Two pseudo-functions stand for sending something to the server: sendsSQL is
// used by a body that hands a statement to database/sql, sendsRead by one that
// hands a read to a rowQuerier or catalogQuerier, whose type is not known there.
const (
	sendsSQL  = "<sql>"
	sendsRead = "<querier>"
)

// sqlSenders maps each method name that sends one to its pseudo-function. The
// driver's are unresolved (its package is a stub) and the queriers' are an
// interface's; one declared here on a concrete type resolves to itself instead.
var sqlSenders = map[string]string{
	"QueryContext": sendsSQL, "QueryRowContext": sendsSQL, "ExecContext": sendsSQL,
	"PrepareContext": sendsSQL, "BeginTx": sendsSQL,
	"query": sendsRead, "queryRow": sendsRead, "queryRowScan": sendsRead,
}

// readChokepoints are the functions every read leaves the package through:
// they retry, so no write uses them (TestNoWriteGoesThroughARetryingRead).
var readChokepoints = []string{"Server.query", "Server.queryRow", "Database.query", "Database.queryRow", sendsRead}

// parsePackageSource is packageSource over this package's own files.
func parsePackageSource(t *testing.T) *packageSource {
	t.Helper()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		files = append(files, f)
	}
	if len(files) == 0 {
		t.Fatal("no source files checked; the glob is wrong and this test proves nothing")
	}
	return resolveSource(fset, files)
}

// plantedSource is packageSource over one file of planted code, for a guard's
// self-test.
func plantedSource(t *testing.T, src string) *packageSource {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "planted.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	return resolveSource(fset, []*ast.File{f})
}

func resolveSource(fset *token.FileSet, files []*ast.File) *packageSource {
	p := &packageSource{
		fset: fset, files: files,
		info:  &types.Info{Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}},
		decls: map[string]*ast.FuncDecl{}, uses: map[string][]string{},
	}
	conf := types.Config{Importer: stubImporter{}, Error: func(error) {}}
	_, _ = conf.Check(sourcePath, fset, files, p.info)
	for _, f := range files {
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Body != nil {
				k := sourceKey(p.info.Defs[fd.Name])
				p.decls[k] = fd
				p.uses[k] = p.usedIn(fd.Body)
			}
		}
	}
	return p
}

// sourcePath is the import path the source is checked under.
const sourcePath = "github.com/radix29/gosmo"

// usedIn is every function and method of the package n uses, by sourceKey. Any
// use counts, not only a call: a method value handed on, or a call in a
// function literal, is the enclosing body's own.
func (p *packageSource) usedIn(n ast.Node) []string {
	var out []string
	ast.Inspect(n, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			k := sourceKey(p.info.Uses[id])
			if k == "" {
				k = p.sender(id)
			}
			if k != "" && !slices.Contains(out, k) {
				out = append(out, k)
			}
		}
		return true
	})
	return out
}

// sender is the pseudo-function id stands for: a sqlSenders method of the
// driver's or of a querier interface. "" for anything else.
func (p *packageSource) sender(id *ast.Ident) string {
	o := p.info.Uses[id]
	if _, isFunc := o.(*types.Func); isFunc || o == nil && p.info.Defs[id] == nil {
		return sqlSenders[id.Name]
	}
	return ""
}

// sourceKey names a function of the package: "<type>.<method>", or a plain
// function by its name. "" for anything else, an interface's method included,
// which has no body to follow.
func sourceKey(o types.Object) string {
	fn, ok := o.(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != sourcePath {
		return ""
	}
	fn = fn.Origin()
	recv := fn.Signature().Recv()
	if recv == nil {
		return fn.Name()
	}
	rt := recv.Type()
	if p, ok := rt.(*types.Pointer); ok {
		rt = p.Elem()
	}
	n, ok := rt.(*types.Named)
	if !ok || types.IsInterface(n) {
		return ""
	}
	return n.Obj().Name() + "." + fn.Name()
}

// reaching is every function that uses one of targets, directly or through
// other functions, the targets included. A function named in stop is neither
// entered nor returned.
func (p *packageSource) reaching(targets, stop []string) map[string]bool {
	callers := map[string][]string{}
	for k, used := range p.uses {
		for _, u := range used {
			callers[u] = append(callers[u], k)
		}
	}
	out := map[string]bool{}
	queue := slices.Clone(targets)
	for len(queue) > 0 {
		k := queue[0]
		queue = queue[1:]
		if out[k] || slices.Contains(stop, k) {
			continue
		}
		out[k] = true
		queue = append(queue, callers[k]...)
	}
	return out
}

// exportedAPI is the sorted keys of set a caller of the package can call: an
// exported function, or an exported method of an exported type.
func (p *packageSource) exportedAPI(set map[string]bool) []string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(set)) {
		typeName, method, isMethod := strings.Cut(k, ".")
		if p.decls[k] != nil && token.IsExported(typeName) && (!isMethod || token.IsExported(method)) {
			out = append(out, k)
		}
	}
	return out
}

// callee is the function call calls, by sourceKey — or, for a method of an
// interface declared here, its bare name. "" when it is not one of the
// package's.
func (p *packageSource) callee(call *ast.CallExpr) string {
	fun := call.Fun
	switch x := fun.(type) {
	case *ast.IndexExpr:
		fun = x.X
	case *ast.IndexListExpr:
		fun = x.X
	}
	var id *ast.Ident
	switch x := fun.(type) {
	case *ast.Ident:
		id = x
	case *ast.SelectorExpr:
		id = x.Sel
	default:
		return ""
	}
	fn, ok := p.info.Uses[id].(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != sourcePath {
		return ""
	}
	if k := sourceKey(fn); k != "" {
		return k
	}
	return fn.Name()
}

// params is the parameters of the function k, in order.
func (p *packageSource) params(k string) []*types.Var {
	fn, ok := p.info.Defs[p.decls[k].Name].(*types.Func)
	if !ok {
		return nil
	}
	return slices.Collect(fn.Signature().Params().Variables())
}

// mentions reports whether n uses o.
func (p *packageSource) mentions(n ast.Node, o types.Object) bool {
	found := false
	ast.Inspect(n, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && p.info.Uses[id] == o {
			found = true
		}
		return !found
	})
	return found
}

// values is what each const, var or := local was declared with, package-level
// or local, by object.
func (p *packageSource) values() map[types.Object]ast.Expr {
	out := map[types.Object]ast.Expr{}
	for _, f := range p.files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch d := n.(type) {
			case *ast.ValueSpec:
				for i, name := range d.Names {
					if o := p.info.Defs[name]; o != nil && i < len(d.Values) {
						out[o] = d.Values[i]
					}
				}
			case *ast.AssignStmt:
				if d.Tok != token.DEFINE || len(d.Lhs) != len(d.Rhs) {
					return true
				}
				for i, lhs := range d.Lhs {
					if id, ok := lhs.(*ast.Ident); ok {
						if o := p.info.Defs[id]; o != nil {
							out[o] = d.Rhs[i]
						}
					}
				}
			}
			return true
		})
	}
	return out
}

// resolve is n and the function values of the variables it uses, followed
// through variables declared from others.
func (p *packageSource) resolve(n ast.Node, values map[types.Object]ast.Expr) []ast.Node {
	out := []ast.Node{n}
	seen := map[types.Object]bool{}
	for i := 0; i < len(out); i++ {
		ast.Inspect(out[i], func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				o, _ := p.info.Uses[id].(*types.Var)
				if o == nil || seen[o] || values[o] == nil {
					return true
				}
				if _, isFunc := o.Type().Underlying().(*types.Signature); isFunc {
					seen[o] = true
					out = append(out, values[o])
				}
			}
			return true
		})
	}
	return out
}
