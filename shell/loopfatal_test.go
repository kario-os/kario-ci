package shell

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// No closure these tests give the Shell's loop calls t.Fatal, t.FailNow
// or t.Skip, itself or through a helper of these tests that does. On a
// loop a rig runs on a goroutine of its own (runLoop) that call ends the
// loop and the test binary with it (loopEvent), and the failure's own
// message is lost; the closure returns an error, or calls t.Errorf and
// returns (docs/40 §6).
func TestNoFatalOnTheLoop(t *testing.T) {
	sites, err := loopFatalSites(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(sites) > 0 {
		t.Errorf("%d calls end the test on the Shell's loop; return an error from the closure (onLoop) or call t.Errorf and return (docs/40 §6):\n%s",
			len(sites), strings.Join(sites, "\n"))
	}
}

var (
	// The calls that end a test's goroutine.
	loopStops = map[string]bool{"Fatal": true, "Fatalf": true, "FailNow": true, "Skip": true, "Skipf": true, "SkipNow": true}
	// The function literals given to these run on the Shell's loop.
	loopRunners = map[string]bool{"onLoop": true, "onLoopThen": true, "Post": true, "onLoopIn": true}
	// The function literals given to these run on a goroutine of their
	// own or after the test.
	loopElsewhere = map[string]bool{"Run": true, "Cleanup": true}
)

// loopFatal finds, in the test files of one package, the helpers that end
// the test (to a fixed point) and the calls of them or of t.Fatal & co in
// the function literals given to the loop.
type loopFatal struct {
	prod    map[string]bool // method names of the package's own code
	funcs   map[string]*ast.FuncDecl
	methods map[string][]*ast.FuncDecl
	locals  map[*ast.Object]*ast.FuncLit // name := func(...) {...} in a test file
	fatal   map[any]bool                 // a function name, "." + a method name, or a local's object
}

// loopFatalSites lists the calls that end a test on the Shell's loop in
// dir's test files, as file:line and what it calls, but the one marked
// `// loopFatalLine` (TestFatalOnTheLoopEndsTheRun's, on purpose).
func loopFatalSites(dir string) ([]string, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	g := &loopFatal{prod: map[string]bool{}, funcs: map[string]*ast.FuncDecl{}, methods: map[string][]*ast.FuncDecl{},
		locals: map[*ast.Object]*ast.FuncLit{}, fatal: map[any]bool{}}
	var files []*ast.File
	src := map[*ast.File][]string{}
	for _, p := range paths {
		if !strings.HasSuffix(p, "_test.go") {
			f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
			if err != nil {
				return nil, err
			}
			for _, d := range f.Decls {
				if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv != nil {
					g.prod[fd.Name.Name] = true
				}
			}
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		f, err := parser.ParseFile(fset, p, raw, 0)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
		src[f] = strings.Split(string(raw), "\n")
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			if fd.Recv != nil {
				g.methods[fd.Name.Name] = append(g.methods[fd.Name.Name], fd)
			} else {
				g.funcs[fd.Name.Name] = fd
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if a, ok := n.(*ast.AssignStmt); ok && len(a.Lhs) == 1 && len(a.Rhs) == 1 {
				if id, ok := a.Lhs[0].(*ast.Ident); ok && id.Obj != nil {
					if l, ok := a.Rhs[0].(*ast.FuncLit); ok {
						g.locals[id.Obj] = l
					}
				}
			}
			return true
		})
	}
	g.fixedPoint()

	seen := map[token.Pos]bool{}
	var sites []string
	marked := 0
	for _, f := range files {
		lines := src[f]
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				var lits []*ast.FuncLit
				switch n := n.(type) {
				case *ast.CallExpr:
					if name, _ := loopCallName(n); loopRunners[name] {
						for _, a := range n.Args {
							if l, ok := a.(*ast.FuncLit); ok {
								lits = append(lits, l)
							}
						}
					}
				case *ast.SendStmt:
					if s, ok := n.Chan.(*ast.SelectorExpr); ok && s.Sel.Name == "ev" {
						if l, ok := n.Value.(*ast.FuncLit); ok {
							lits = append(lits, l)
						}
					}
				}
				for _, l := range lits {
					at := fset.Position(l.Pos()).Line
					g.calls(l.Body, func(c *ast.CallExpr) {
						if !g.ends(c) || seen[c.Pos()] {
							return
						}
						seen[c.Pos()] = true
						p := fset.Position(c.Pos())
						if p.Line <= len(lines) && strings.HasSuffix(strings.TrimSpace(lines[p.Line-1]), "// loopFatalLine") {
							marked++
							return
						}
						name, _ := loopCallName(c)
						sites = append(sites, fmt.Sprintf("%s:%d: %s in %s (the closure on the loop at line %d)", filepath.Base(p.Filename), p.Line, name, fd.Name.Name, at))
					})
				}
				return true
			})
		}
	}
	if marked == 0 {
		return nil, fmt.Errorf("%s: %d test files, and not even the call marked // loopFatalLine was found on the loop", dir, len(files))
	}
	sort.Strings(sites)
	return sites, nil
}

func loopCallName(c *ast.CallExpr) (name string, method bool) {
	switch f := c.Fun.(type) {
	case *ast.Ident:
		return f.Name, false
	case *ast.SelectorExpr:
		return f.Sel.Name, true
	case *ast.IndexExpr: // a generic helper: name[T](...)
		if id, ok := f.X.(*ast.Ident); ok {
			return id.Name, false
		}
	}
	return "", false
}

// calls calls f for each call in n that runs where n runs: not in a go
// statement, not in a function literal given to t.Run, t.Cleanup or the
// loop, nor in one bound to a name (it counts where it is called).
func (g *loopFatal) calls(n ast.Node, f func(*ast.CallExpr)) {
	ast.Inspect(n, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.GoStmt:
			return false
		case *ast.AssignStmt:
			if len(n.Lhs) == 1 && len(n.Rhs) == 1 {
				if id, ok := n.Lhs[0].(*ast.Ident); ok && id.Obj != nil && g.locals[id.Obj] != nil {
					return false
				}
			}
		case *ast.CallExpr:
			f(n)
			if name, _ := loopCallName(n); loopElsewhere[name] || loopRunners[name] {
				g.calls(n.Fun, f)
				for _, a := range n.Args {
					if _, lit := a.(*ast.FuncLit); !lit {
						g.calls(a, f)
					}
				}
				return false
			}
		}
		return true
	})
}

// ends tells whether c ends the test's goroutine: t.Fatal & co, or a
// helper of the tests that does. A method of the tests whose name the
// package's own code also uses is not counted: the call may be the
// Shell's.
func (g *loopFatal) ends(c *ast.CallExpr) bool {
	switch fn := c.Fun.(type) {
	case *ast.SelectorExpr:
		if loopStops[fn.Sel.Name] {
			id, ok := fn.X.(*ast.Ident)
			return !ok || id.Name != "log"
		}
		return g.fatal["."+fn.Sel.Name] && !g.prod[fn.Sel.Name]
	case *ast.Ident:
		if fn.Obj != nil && fn.Obj.Kind == ast.Var {
			return g.fatal[fn.Obj]
		}
		return g.fatal[fn.Name]
	case *ast.IndexExpr:
		if id, ok := fn.X.(*ast.Ident); ok {
			return g.fatal[id.Name]
		}
	}
	return false
}

func (g *loopFatal) fixedPoint() {
	for changed := true; changed; {
		changed = false
		mark := func(key any, body *ast.BlockStmt) {
			if g.fatal[key] {
				return
			}
			hit := false
			g.calls(body, func(c *ast.CallExpr) { hit = hit || g.ends(c) })
			if hit {
				g.fatal[key], changed = true, true
			}
		}
		for name, fd := range g.funcs {
			if !strings.HasPrefix(name, "Test") && !strings.HasPrefix(name, "Fuzz") && !strings.HasPrefix(name, "Benchmark") {
				mark(name, fd.Body)
			}
		}
		for name, fds := range g.methods {
			for _, fd := range fds {
				mark("."+name, fd.Body)
			}
		}
		for obj, l := range g.locals {
			mark(obj, l.Body)
		}
	}
}
