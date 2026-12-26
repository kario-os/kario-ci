package sdktest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const sdkPath = "github.com/kario-os/kario/sdk"

// The apps', the examples' and the compatibility probe's tests start an
// app in their own process with New or Conn, which put back what the app
// sets for its whole process (the log's prefix, its clock, TZ), never with
// sdk.New or a PHONE_UI_FD of their own: the next test, in whatever order
// (-shuffle), finds the process as it was. An app run in a process of its
// own gets the connection in that process's environment (exec.Cmd's Env),
// which is not looked at.
func TestAppTestsStartAppsWithNew(t *testing.T) {
	uses, files, err := directUses("../..", "../../apps", "../../examples", "../../cts")
	if err != nil {
		t.Fatal(err)
	}
	if files < 100 {
		t.Fatalf("only %d test files in apps/, examples/ and cts/", files)
	}
	for _, u := range uses {
		t.Errorf("%s starts an app past sdktest.New and sdktest.Conn", u)
	}
}

// directUses walks dirs for the tests that start an app in their own
// process past New and Conn: "<file> <func>", the file named from top,
// for each function of a _test.go file that uses sdk.New (by whatever
// name the file imports the SDK) or sets PHONE_UI_FD with a Setenv.
// files is how many test files it read.
func directUses(top string, dirs ...string) (uses []string, files int, err error) {
	for _, dir := range dirs {
		err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if p != dir && (d.Name() == "testdata" || d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".")) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			name, err := filepath.Rel(top, p)
			if err != nil {
				return err
			}
			found, err := direct(filepath.ToSlash(name), src)
			if err != nil {
				return err
			}
			files++
			uses = append(uses, found...)
			return nil
		})
		if err != nil {
			return nil, 0, err
		}
	}
	slices.Sort(uses)
	return slices.Compact(uses), files, nil
}

// direct is directUses for one file, src, named name: one entry per use,
// "-" for a use outside a function.
func direct(name string, src []byte) ([]string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	pkg := ""
	for _, imp := range f.Imports {
		if path, _ := strconv.Unquote(imp.Path.Value); path == sdkPath {
			pkg = "sdk"
			if imp.Name != nil {
				pkg = imp.Name.Name
			}
		}
	}
	var uses []string
	for _, d := range f.Decls {
		in := name + " -"
		if fn, ok := d.(*ast.FuncDecl); ok {
			in = name + " " + fn.Name.Name
		}
		ast.Inspect(d, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				if x, ok := n.X.(*ast.Ident); ok && pkg != "" && x.Name == pkg && n.Sel.Name == "New" {
					uses = append(uses, in)
				}
			case *ast.CallExpr:
				if fn, ok := n.Fun.(*ast.Ident); ok && pkg == "." && fn.Name == "New" {
					uses = append(uses, in)
				}
				if fn, ok := n.Fun.(*ast.SelectorExpr); ok && fn.Sel.Name == "Setenv" && len(n.Args) > 0 {
					if lit, ok := n.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						if v, _ := strconv.Unquote(lit.Value); v == "PHONE_UI_FD" {
							uses = append(uses, in)
						}
					}
				}
			}
			return true
		})
	}
	return uses, nil
}

// direct finds sdk.New by whatever name a test imports the SDK, and
// PHONE_UI_FD set for an app's main; not New or Conn, the environment of
// an app's own process, other variables, or another package's New.
func TestDirectUses(t *testing.T) {
	for _, c := range []struct {
		src  string
		want []string
	}{
		{`import "github.com/kario-os/kario/sdk"
func start(t *testing.T) { a, _ := sdk.New(); _ = a }`, []string{"x_test.go start"}},
		{`import kario "github.com/kario-os/kario/sdk"
var newApp = kario.New`, []string{"x_test.go -"}},
		{`import . "github.com/kario-os/kario/sdk"
func start() { New() }`, []string{"x_test.go start"}},
		{`func start(t *testing.T) { t.Setenv("PHONE_UI_FD", "3"); go main() }`, []string{"x_test.go start"}},
		{"func start() { _ = os.Setenv(`PHONE_UI_FD`, \"3\") }", []string{"x_test.go start"}},
		{`import (
	"os/exec"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/sdk/sdktest"
)
func start(t *testing.T) {
	a, conn := sdktest.New(t)
	shell := sdktest.Conn(t)
	cmd := exec.Command("app")
	cmd.Env = []string{"PHONE_UI_FD=3"}
	t.Setenv("PHONE_DATA_DIR", t.TempDir())
	_ = sdk.Now()
}`, nil},
		{`import "github.com/kario-os/kario/wire"
func start() { wire.New(nil); New() }`, nil},
	} {
		got, err := direct("x_test.go", []byte("package main\n\n"+c.src+"\n"))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s\nfound %q, want %q", c.src, got, c.want)
		}
	}
}

// The walk fails a test that calls sdk.New in an app's directory; it
// reads the tests only, not the app's own source or its testdata, and
// names each use by its file from the top.
func TestDirectUsesWalk(t *testing.T) {
	top := t.TempDir()
	write := func(name, src string) {
		p := filepath.Join(top, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bad := "package main\n\nimport \"github.com/kario-os/kario/sdk\"\n\nfunc start() { sdk.New() }\n"
	write("apps/notes/main.go", bad)
	write("apps/notes/start_test.go", bad)
	write("apps/notes/testdata/old_test.go", bad)
	write("examples/chat/chat_test.go", "package main\n\nimport \"github.com/kario-os/kario/sdk/sdktest\"\n\nfunc start(t *testing.T) { sdktest.New(t) }\n")
	uses, files, err := directUses(top, filepath.Join(top, "apps"), filepath.Join(top, "examples"))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"apps/notes/start_test.go start"}; files != 2 || !slices.Equal(uses, want) {
		t.Fatalf("%d test files, uses %q; want 2, %q", files, uses, want)
	}
}
