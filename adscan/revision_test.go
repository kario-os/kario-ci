package adscan

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The package's code is what revisionPin says revision was last set for: a
// change to it fails here until revision is raised with the pin, so that
// the results kept with ListVersion (the mini-program host's) are scanned
// again on the phones that update to it.
func TestRevisionRaised(t *testing.T) {
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		if files[name], err = os.ReadFile(name); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"archive.go", "list.go", "scan.go"} {
		if files[want] == nil {
			t.Fatalf("no %s among %q", want, names)
		}
	}
	gomod, err := os.ReadFile("../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	code, err := codeDigest(files, gomod)
	if err != nil {
		t.Fatal(err)
	}
	var at int
	var pinned string
	if n, _ := fmt.Sscanf(revisionPin, "%d %s", &at, &pinned); n != 2 {
		t.Fatalf("revisionPin %q is not a revision and a digest", revisionPin)
	}
	pin := func(r int) string { return strconv.Quote(fmt.Sprintf("%d %s", r, code)) }
	switch {
	case code != pinned && revision <= at:
		t.Fatalf("the scan's code changed since revision %d was pinned: raise revision (adscan/list.go) to %d and set revisionPin to %s; "+
			"the results kept with ListVersion are scanned again then", at, at+1, pin(at+1))
	case revision < at:
		t.Fatalf("revisionPin is set at revision %d: raise revision (adscan/list.go) from %d to %d", at, revision, at)
	case revision > at:
		t.Fatalf("revision was raised to %d: set revisionPin (adscan/list.go) to %s", revision, pin(revision))
	}
}

// codeDigest is the same for the same code with other comments, in another
// layout, with its declarations in another order or file and revision and
// revisionPin at other values; it differs with a change to what the code
// does, a directive, an import or a version of a module it imports.
func TestCodeDigest(t *testing.T) {
	const gomod = "module github.com/kario-os/kario\n\ngo 1.25.0\n\nrequire (\n\tgithub.com/klauspost/compress v1.21.0\n" +
		"\tgithub.com/ulikunitz/xz v0.5.18\n\tgolang.org/x/text v0.40.0 // indirect\n)\n"
	const code = `package adscan

import (
	"bytes"
	"compress/gzip"
	_ "embed"

	"github.com/ulikunitz/xz"
)

// revision is raised with each change.
const (
	revision    = 1
	revisionPin = "1 x"
)

//go:embed list.json
var listJSON []byte

func hostByte(c byte) bool { return 'a' <= c && c <= 'z' || c == '-' }

// at says whether a domain ends at j.
func at(raw []byte, i, j int) bool {
	return i == 0 || !hostByte(raw[i-1]) && bytes.HasPrefix(raw[j:], []byte{'.'})
}

var readers = []any{gzip.NewReader, xz.NewReader}
`
	digest := func(gomod string, files ...string) (string, error) {
		m := map[string][]byte{}
		for i, f := range files {
			m[fmt.Sprintf("f%d.go", i)] = []byte(f)
		}
		return codeDigest(m, []byte(gomod))
	}
	edit := func(s string, pairs ...string) string {
		t.Helper()
		for i := 0; i+1 < len(pairs); i += 2 {
			if !strings.Contains(s, pairs[i]) {
				t.Fatalf("no %q to edit", pairs[i])
			}
			s = strings.Replace(s, pairs[i], pairs[i+1], 1)
		}
		return s
	}
	base, err := digest(gomod, code)
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		what  string
		files []string
	}{
		{"other comments", []string{edit(code, "// at says whether a domain ends at j.\n", "", "{ return", "{ /* a letter */ return",
			"var listJSON", "// the list\nvar listJSON") + "// the end\n"}},
		{"another layout", []string{edit(code,
			"{ return 'a' <= c && c <= 'z' || c == '-' }", "{\n\treturn 'a' <= c &&\n\t\tc <= 'z' ||\n\t\tc == '-'\n}",
			"func at(raw []byte, i, j int) bool {\n", "func at(\n\traw []byte,\n\ti, j int,\n) bool {\n\n",
			"[]byte{'.'})\n", "[]byte{\n\t\t'.',\n\t});\n",
			"xz.NewReader}", "xz.NewReader};")}},
		{"its imports in another order", []string{edit(code, "\t\"bytes\"\n\t\"compress/gzip\"\n", "\t\"compress/gzip\"\n\t\"bytes\"\n")}},
		{"its declarations in another order and file", []string{`package adscan

import (
	"bytes"
	_ "embed"
)

func at(raw []byte, i, j int) bool { return i == 0 || !hostByte(raw[i-1]) && bytes.HasPrefix(raw[j:], []byte{'.'}) }

//go:embed list.json
var listJSON []byte
`, `package adscan

import "compress/gzip"
import "github.com/ulikunitz/xz"

const revision = 1

const revisionPin = "1 x"

var readers = []any{gzip.NewReader, xz.NewReader}

func hostByte(c byte) bool { return 'a' <= c && c <= 'z' || c == '-' }
`}},
		{"another revision and pin", []string{edit(code, "revision    = 1", "revision = 7", `revisionPin = "1 x"`, `revisionPin = "7 y"`)}},
	} {
		if got, err := digest(gomod, c.files...); err != nil || got != base {
			t.Errorf("%s: %s %v, want %s", c.what, got, err, base)
		}
	}
	if got, err := digest(edit(gomod, "text v0.40.0", "text v0.41.0"), code); err != nil || got != base {
		t.Errorf("another version of a module the code does not import: %s %v, want %s", got, err, base)
	}

	for _, c := range []struct{ what, gomod, code string }{
		{"an operator", gomod, edit(code, "c <= 'z'", "c < 'z'")},
		{"a literal", gomod, edit(code, "c == '-'", "c == '_'")},
		{"a negation dropped", gomod, edit(code, "!hostByte", "hostByte")},
		{"a directive", gomod, edit(code, "//go:embed list.json", "//go:embed other.json")},
		{"a build constraint", gomod, "//go:build ignore\n\n" + code},
		{"a package of the same name from elsewhere", gomod, edit(code, `"compress/gzip"`, `"github.com/klauspost/compress/gzip"`)},
		{"another version of a decoder", edit(gomod, "xz v0.5.18", "xz v0.5.19"), code},
		{"a decoder replaced", gomod + "\nreplace github.com/ulikunitz/xz => ../xz\n", code},
	} {
		if got, err := digest(c.gomod, c.code); err != nil || got == base {
			t.Errorf("%s: %s %v, the digest of the code before", c.what, got, err)
		}
	}
	if _, err := digest(gomod, edit(code, `"bytes"`, `"github.com/kario-os/kario/bytes"`)); err == nil || !strings.Contains(err.Error(), "does not cover") {
		t.Errorf("a package of this module's: %v", err)
	}
	if _, err := digest(gomod, edit(code, `"bytes"`, `"example.com/bytes"`)); err == nil {
		t.Error("a module go.mod does not have: no error")
	}
}

// codeDigest is a digest of a package's code (its files by name) and of the
// go.mod lines of the modules it imports. The code is each top-level
// declaration's tokens, in any order: comments but directives left out, as
// are the declarations of revision and revisionPin, and the separators that
// gofmt's layout adds or drops (a semicolon at a line's end, a comma before
// a closing bracket) made one way; each import is one by itself.
func codeDigest(files map[string][]byte, gomod []byte) (string, error) {
	var items []string
	imports := map[string]bool{}
	for name, src := range files {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
		if err != nil {
			return "", err
		}
		off := func(p token.Pos) int { return fset.Position(p).Offset }
		// The tokens before ends[0] are the file's package clause and
		// build constraints, then up to each end a declaration.
		ends := []int{off(f.Name.End())}
		skip := [][2]int{{off(f.Package), off(f.Name.End())}}
		for _, d := range f.Decls {
			ends = append(ends, off(d.End()))
			g, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			if g.Tok == token.IMPORT {
				skip = append(skip, [2]int{off(g.Pos()), off(g.End())})
				for _, s := range g.Specs {
					s := s.(*ast.ImportSpec)
					path, _ := strconv.Unquote(s.Path.Value)
					imports[s.Name.String()+" "+path] = true
				}
				continue
			}
			var pins [][2]int
			for _, s := range g.Specs {
				if s, ok := s.(*ast.ValueSpec); ok && len(s.Names) == 1 && (s.Names[0].Name == "revision" || s.Names[0].Name == "revisionPin") {
					pins = append(pins, [2]int{off(s.Pos()), off(s.End())})
				}
			}
			if len(pins) > 0 && len(pins) == len(g.Specs) {
				pins = [][2]int{{off(g.Pos()), off(g.End())}}
			}
			skip = append(skip, pins...)
		}
		var sc scanner.Scanner
		sc.Init(fset.AddFile(name, -1, len(src)), src, nil, scanner.ScanComments)
		pieces := make([][]string, len(ends)+1)
		i := 0
		for {
			pos, tok, lit := sc.Scan()
			if tok == token.EOF {
				break
			}
			o := fset.Position(pos).Offset
			for i < len(ends) && o >= ends[i] {
				i++
			}
			switch {
			case slices.ContainsFunc(skip, func(r [2]int) bool { return r[0] <= o && o < r[1] }):
				continue
			case tok == token.COMMENT:
				if !strings.HasPrefix(lit, "//go:") && !strings.HasPrefix(lit, "// +build") {
					continue
				}
				lit = strings.TrimSpace(lit)
			case tok == token.SEMICOLON:
				lit = ";"
			case !tok.IsLiteral():
				lit = tok.String()
			}
			pieces[i] = append(pieces[i], lit)
		}
		head := tidy(pieces[0])
		for _, p := range pieces[1:] {
			if p = tidy(p); len(p) > 0 {
				items = append(items, strings.Join(append(slices.Clone(head), p...), "\x00"))
			}
		}
	}

	module, lines := "", map[string][]string{}
	for _, line := range strings.Split(string(gomod), "\n") {
		line, _, _ = strings.Cut(line, "//")
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "module" {
			module = f[1]
		}
		if len(f) > 0 && (f[0] == "require" || f[0] == "replace") {
			f = f[1:]
		}
		if len(f) >= 2 {
			lines[f[0]] = append(lines[f[0]], strings.Join(f, " "))
		}
	}
	mods := map[string]bool{}
	for imp := range imports {
		items = append(items, "import "+imp)
		_, path, _ := strings.Cut(imp, " ")
		if first, _, _ := strings.Cut(path, "/"); !strings.Contains(first, ".") {
			continue
		}
		if path == module || strings.HasPrefix(path, module+"/") {
			return "", fmt.Errorf("the code imports %s, a package of %s whose code the digest does not cover", path, module)
		}
		mod := ""
		for m := range lines {
			if (path == m || strings.HasPrefix(path, m+"/")) && len(m) > len(mod) {
				mod = m
			}
		}
		if mod == "" {
			return "", fmt.Errorf("go.mod has no module of %s", path)
		}
		mods[mod] = true
	}
	for m := range mods {
		items = append(items, "module "+strings.Join(lines[m], "\x00"))
	}

	slices.Sort(items)
	h := sha256.New()
	for _, it := range items {
		fmt.Fprintf(h, "%d:%s\n", len(it), it)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// tidy is a declaration's tokens without the separators a layout may add
// or drop: a semicolon first, last or after another, a semicolon or comma
// before a closing bracket.
func tidy(toks []string) []string {
	var out []string
	for _, t := range toks {
		switch t {
		case ";":
			if len(out) == 0 || out[len(out)-1] == ";" {
				continue
			}
		case ")", "]", "}":
			for len(out) > 0 && (out[len(out)-1] == ";" || out[len(out)-1] == ",") {
				out = out[:len(out)-1]
			}
		}
		out = append(out, t)
	}
	for len(out) > 0 && out[len(out)-1] == ";" {
		out = out[:len(out)-1]
	}
	return out
}
