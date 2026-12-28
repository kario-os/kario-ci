package main

// The developer tutorials followed as their readers follow them:
// docs/35-quickstart.md (TestQuickstart), docs/34-app-tutorial.md
// (TestTutorial), and of docs/22-developer-api.md the script of §10
// (TestDevAppScript), the commands of §9.2 (TestDocs22Commands) and the
// Go code of §12 (TestDocs22Code). The Chinese original is followed, and
// the English mirror must have the same code. A bash block runs in bash,
// in a home directory of the test's own whose ~/code/kario-os/kario is
// this tree and whose ~/.local/bin/kario is this package built (as make
// install-kario links it); a block whose caption starts with a file's path
// ("`native/fast.c`:") is that file; an unlabelled block after commands is
// what they print. kario run stops once the preview serves and the app has
// started, as Ctrl-C stops it. A step that needs what make builds (the
// Shell and phone-paint, the C SDK's library, the store) is left out
// without it, and says so; under prebuilt.RequiredEnv (make tutorials) it
// fails instead.

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/tools/prebuilt"
)

// docBlock is a fenced code block of a document: its language, its text,
// the paragraph line before it, the section it is in ("4", "7.1") and its
// line.
type docBlock struct {
	lang, text, caption, section string
	line                         int
}

func readDoc(t *testing.T, name string) []docBlock {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(prebuilt.Root(), "docs", name))
	if err != nil {
		t.Fatal(err)
	}
	var blocks []docBlock
	var section, last string
	lines := strings.Split(string(data), "\n")
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		switch {
		case strings.HasPrefix(l, "## ") || strings.HasPrefix(l, "### "):
			section = strings.TrimSuffix(strings.Fields(l)[1], ".")
			last = ""
		case strings.HasPrefix(l, "```"):
			b := docBlock{lang: strings.TrimSpace(l[3:]), caption: last, section: section, line: i + 1}
			var body []string
			for i++; i < len(lines) && !strings.HasPrefix(lines[i], "```"); i++ {
				body = append(body, lines[i])
			}
			b.text = strings.Join(body, "\n") + "\n"
			blocks = append(blocks, b)
			last = ""
		case strings.TrimSpace(l) != "":
			last = strings.TrimSpace(l)
		}
	}
	return blocks
}

var captionFile = regexp.MustCompile("^`([^`\\s]+)`.*[:\\x{FF1A}]$")

// file is the path the block's caption starts with, when the caption ends
// in a colon: the block is that file.
func (b docBlock) file() string {
	m := captionFile.FindStringSubmatch(b.caption)
	if m == nil || !strings.ContainsAny(m[1], "./") {
		return ""
	}
	return m[1]
}

func inSections(blocks []docBlock, sections ...string) []docBlock {
	return slices.DeleteFunc(slices.Clone(blocks), func(b docBlock) bool { return !slices.Contains(sections, b.section) })
}

var (
	shellComment = regexp.MustCompile(`(?m)(^|[ \t]+)#.*$`)
	goComment    = regexp.MustCompile(`(?m)(^|[ \t]+)//.*$`)
)

// sameCode: the English mirror's blocks in sections (every section with
// none named) are the original's, but for the comments of shell commands
// and Go code and the labels of diagrams.
func sameCode(t *testing.T, name string, sections ...string) {
	t.Helper()
	zh, en := readDoc(t, name), readDoc(t, "en/"+name)
	if len(sections) > 0 {
		zh, en = inSections(zh, sections...), inSections(en, sections...)
	}
	if len(zh) != len(en) {
		t.Fatalf("docs/%s has %d code blocks, docs/en/%s %d", name, len(zh), name, len(en))
	}
	for i, a := range zh {
		b := en[i]
		x, y := a.text, b.text
		switch {
		case a.lang != b.lang:
			t.Errorf("docs/%s:%d is %q, docs/en/%s:%d %q", name, a.line, a.lang, name, b.line, b.lang)
			continue
		case a.lang == "mermaid":
			continue
		case a.lang == "bash":
			x, y = shellComment.ReplaceAllString(x, ""), shellComment.ReplaceAllString(y, "")
		case a.lang == "go":
			x, y = goComment.ReplaceAllString(x, ""), goComment.ReplaceAllString(y, "")
		}
		if x != y {
			t.Errorf("docs/%s:%d and docs/en/%s:%d differ:\n%s\n---\n%s", name, a.line, name, b.line, a.text, b.text)
		}
	}
}

var tutorialKario struct {
	once           sync.Once
	dir, bin, fail string
}

// tutorialProgram is this package built: the kario make install-kario links
// into ~/.local/bin.
func tutorialProgram(t *testing.T) string {
	tutorialKario.once.Do(func() {
		dir, err := os.MkdirTemp("", "kario-tutorial-")
		if err != nil {
			tutorialKario.fail = err.Error()
			return
		}
		tutorialKario.dir, tutorialKario.bin = dir, filepath.Join(dir, "kario")
		if out, err := exec.Command("go", "build", "-o", tutorialKario.bin, ".").CombinedOutput(); err != nil {
			tutorialKario.fail = fmt.Sprintf("%v\n%s", err, out)
		}
	})
	if tutorialKario.fail != "" {
		t.Fatalf("building kario: %s", tutorialKario.fail)
	}
	return tutorialKario.bin
}

// tutorial is a reader's terminal: their home directory, where their shell
// is, and what the steps wrote.
type tutorial struct {
	t         *testing.T
	doc       string
	home, cwd string
	env       []string
	shell     bool
	have      map[string]bool
	written   map[string]bool
	ports     map[string]string
}

func newTutorial(t *testing.T, doc string) *tutorial {
	n := node(t)
	kario := tutorialProgram(t)
	home := t.TempDir()
	tu := &tutorial{t: t, doc: doc, home: home, cwd: home, have: map[string]bool{}, written: map[string]bool{}, ports: map[string]string{}}
	for _, d := range []string{"code/kario-os", ".local/bin"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(prebuilt.Root(), filepath.Join(home, "code", "kario-os", "kario")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(kario, filepath.Join(home, ".local", "bin", "kario")); err != nil {
		t.Fatal(err)
	}
	tu.env = tutorialEnv(t, home, n)
	var shell, paint string
	t.Run("make build and paint", func(t *testing.T) { shell, paint = stagedShell(t) })
	if shell != "" {
		tu.env = append(tu.env, "KARIO_SHELL="+shell, "KARIO_RENDERER="+paint)
		tu.shell = true
	}
	return tu
}

// tutorialEnv is the test's environment with home as the home directory,
// ~/.local/bin first on PATH and nothing of kario's or the phone's set;
// Go's caches, its settings and Rust's toolchain stay the user's own.
func tutorialEnv(t *testing.T, home, node string) []string {
	user, _ := os.UserHomeDir()
	out, err := exec.Command("go", "env", "-json", "GOPATH", "GOMODCACHE", "GOCACHE", "GOENV").Output()
	goenv := map[string]string{}
	if err == nil {
		err = json.Unmarshal(out, &goenv)
	}
	if err != nil {
		t.Fatalf("go env: %v", err)
	}
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return strings.HasPrefix(k, "KARIO_") || strings.HasPrefix(k, "PHONE_") || strings.HasPrefix(k, "XDG_") ||
			slices.Contains([]string{"HOME", "PATH", "GOFLAGS", "GOWORK", "CDPATH", "BASH_ENV", "ENV"}, k)
	})
	for _, k := range slices.Sorted(maps.Keys(goenv)) {
		env = append(env, k+"="+goenv[k])
	}
	for k, d := range map[string]string{"CARGO_HOME": ".cargo", "RUSTUP_HOME": ".rustup"} {
		if fi, err := os.Stat(filepath.Join(user, d)); os.Getenv(k) == "" && err == nil && fi.IsDir() {
			env = append(env, k+"="+filepath.Join(user, d))
		}
	}
	return append(env, "HOME="+home, "PATH="+filepath.Join(home, ".local", "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GOFLAGS=", "GOWORK=off", "KARIO_NODE="+node)
}

// tutorialPrelude comes before a block's commands. kario does as the reader
// does, but for what needs a person: kario run with -preview stops once the
// preview serves and the app's log is there (with -watch once a change is
// built again; with -profile the timeline must be written), as Ctrl-C
// stops it; the text UI, a debugger, a store off the machine, a phone on
// the data cable (kario device, and kario symbolize without the crash
// record one brought) and make are left out, each with a line saying so.
// kario test -lang is left out too: the tutorial's cases expect English.
const tutorialPrelude = `set -eo pipefail
trap 'rc=$?; set +e; pwd >"$KARIO_TUTORIAL_CWD"; jobs -p | xargs -r kill 2>/dev/null; wait; exit $rc' EXIT
skipped() { echo "KARIO-TUTORIAL: not run, $1: $2"; }
kario() {
	case "$1" in
	run) tutorial_run "$@" ;;
	preview)
		if [ -z "$KARIO_SHELL" ]; then skipped "no staged Shell" "kario $*"; return; fi
		command kario "$@" ;;
	test)
		case " $* " in
		*" -inspect "*) skipped "it waits for a debugger" "kario $*" ;;
		*" -lang "*) skipped "the cases expect English" "kario $*" ;;
		*) command kario "$@" ;;
		esac ;;
	publish|accept)
		case " $* " in
		*" -store http://127.0.0.1:"*) command kario "$@" ;;
		*) skipped "a store off this machine" "kario $*" ;;
		esac ;;
	device) skipped "a phone on the data cable" "kario $*" ;;
	symbolize)
		if [ -e "${!#}" ]; then command kario "$@"; else skipped "a crash record from a phone" "kario $*"; fi ;;
	*) command kario "$@" ;;
	esac
}
make() { skipped "make is not the tutorial's" "make $*"; }
tutorial_run() {
	local app="${!#}" a prev="" profile="" watch="" id applog out pid rc=0
	for a in "$@"; do
		[ "$prev" != -profile ] || profile=$a
		[ "$a" != -watch ] || watch=1
		prev=$a
	done
	case " $* " in
	*" -inspect "*) skipped "it waits for a debugger" "kario $*"; return ;;
	*" -preview "*) ;;
	*) skipped "the text UI needs a terminal" "kario $*"; return ;;
	esac
	if [ ! -f "$app/manifest.json" ]; then skipped "no app $app here" "kario $*"; return; fi
	if [ -z "$KARIO_SHELL" ]; then skipped "no staged Shell" "kario $*"; return; fi
	id=$(sed -n 's/.*"id": *"\([^"]*\)".*/\1/p' "$app/manifest.json" | head -n 1)
	applog=$HOME/.local/state/phone-sim/run/$id.log
	out=$(mktemp)
	rm -f "$applog"
	command kario "$@" >"$out" 2>&1 &
	pid=$!
	tutorial_n=0
	until grep -q '^PHONE-PREVIEW:' "$out" && [ -e "$applog" ]; do
		tutorial_wait "$pid" "$out" "the preview and the app's log" || return 1
	done
	if [ -n "$watch" ]; then
		echo >>"$app/src/main.ts"
		tutorial_n=0
		until grep -q '^kario run: built again' "$out"; do
			tutorial_wait "$pid" "$out" "a build after a change" || return 1
		done
	fi
	kill -INT "$pid"
	wait "$pid" || rc=$?
	cat "$out"
	if [ "$rc" -ne 0 ]; then echo "KARIO-TUTORIAL: kario run exited with $rc on Ctrl-C"; return 1; fi
	if [ -n "$profile" ] && [ ! -s "$profile" ]; then echo "KARIO-TUTORIAL: kario run wrote no $profile"; return 1; fi
}
tutorial_wait() {
	if ! kill -0 "$1" 2>/dev/null; then cat "$2"; echo "KARIO-TUTORIAL: kario run ended before $3"; return 1; fi
	tutorial_n=$((tutorial_n + 1))
	if [ "$tutorial_n" -gt 1200 ]; then cat "$2"; echo "KARIO-TUTORIAL: kario run: no $3 in two minutes"; kill -INT "$1"; return 1; fi
	sleep 0.1
}
`

var docPort = regexp.MustCompile(`127\.0\.0\.1:87[0-9][0-9]`)

// bash runs a block's commands where the reader's shell is, each address
// the document gives on the loopback a free one, and returns what they
// printed; the shell stays where the commands left it.
func (tu *tutorial) bash(b docBlock) string {
	t := tu.t
	t.Helper()
	text := docPort.ReplaceAllStringFunc(b.text, func(a string) string {
		if tu.ports[a] == "" {
			tu.ports[a] = freeAddr(t)
		}
		return tu.ports[a]
	})
	dir := t.TempDir()
	script, cwd := filepath.Join(dir, "block.sh"), filepath.Join(dir, "cwd")
	if err := os.WriteFile(script, []byte(tutorialPrelude+text), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", script)
	cmd.Dir, cmd.Env = tu.cwd, append(slices.Clone(tu.env), "KARIO_TUTORIAL_CWD="+cwd)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.CombinedOutput()
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	t.Logf("%s:%d:\n%s", tu.doc, b.line, out)
	if data, e := os.ReadFile(cwd); e == nil {
		tu.cwd = strings.TrimSpace(string(data))
	}
	if err != nil {
		t.Fatalf("docs/%s:%d: %v\n%s\n%s", tu.doc, b.line, err, b.text, out)
	}
	return string(out)
}

var tsLang = map[string]bool{"ts": true, "js": true}

// put writes a block captioned with a file's path, relative to where the
// reader's shell is: a JSON object's keys go into the file there, and
// TypeScript named again goes into the file as docs/34 §2 says (tsMerge);
// otherwise the block is the whole file.
func (tu *tutorial) put(b docBlock, name string) {
	t := tu.t
	p := filepath.Join(tu.cwd, name)
	old, err := os.ReadFile(p)
	data := []byte(b.text)
	switch {
	case err == nil && b.lang == "json":
		var m, add map[string]any
		if err := json.Unmarshal(old, &m); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if err := json.Unmarshal(data, &add); err != nil {
			t.Fatalf("docs/%s:%d: %v", tu.doc, b.line, err)
		}
		maps.Copy(m, add)
		if data, err = json.MarshalIndent(m, "", "  "); err != nil {
			t.Fatal(err)
		}
	case tu.written[p] && tsLang[b.lang]:
		data = []byte(tsMerge(string(old), b.text))
	case tu.written[p]:
		t.Fatalf("docs/%s:%d: %s again, and it is not TypeScript", tu.doc, b.line, name)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	tu.written[p] = true
}

// needs says what of make's a block's commands use and this tree lacks
// (built and no older than its sources), "" when nothing.
func (tu *tutorial) needs(b docBlock) string {
	for _, n := range []struct {
		uses, what string
		get        func(testing.TB) string
	}{
		{"/kario/build/capi", "make capi", prebuilt.CAPI},
		{"/kario/build/bin", "make build", prebuilt.Prefix},
		{"/kario/build/usr", "make build", prebuilt.Prefix},
	} {
		if !strings.Contains(b.text, n.uses) {
			continue
		}
		ok, seen := tu.have[n.what]
		if !seen {
			var p string
			tu.t.Run(n.what, func(t *testing.T) { p = n.get(t) })
			ok = p != ""
			tu.have[n.what] = ok
		}
		if !ok {
			return n.what
		}
	}
	if strings.Contains(b.text, "cargo ") {
		if _, err := exec.LookPath("cargo"); err != nil {
			return "cargo"
		}
	}
	return ""
}

// follow goes through the blocks in order: bash blocks run, a captioned
// block is written (put), an unlabelled one after commands is what they
// printed, any other is given to fragment; after each section, done. A
// block needing what this tree lacks leaves out the rest of its section.
func (tu *tutorial) follow(blocks []docBlock, fragment func(docBlock), done func(section string)) {
	t := tu.t
	var out, skip string
	ran := false
	for i, b := range blocks {
		switch {
		case b.section == skip:
		case b.file() != "":
			tu.put(b, b.file())
			ran = false
		case b.lang == "bash":
			if why := tu.needs(b); why != "" {
				t.Logf("docs/%s:%d: without %s, §%s from here on is not run", tu.doc, b.line, why, b.section)
				skip, ran = b.section, false
				break
			}
			out, ran = tu.bash(b), true
		case b.lang == "" && ran:
			if err := printed(b.text, out, tu.home, strings.Contains(out, "KARIO-TUTORIAL: not run, no staged Shell")); err != nil {
				t.Errorf("docs/%s:%d: %v", tu.doc, b.line, err)
			}
			ran = false
		case b.lang == "mermaid":
		case fragment != nil:
			fragment(b)
		default:
			t.Errorf("docs/%s:%d: a %q block with no file named before it", tu.doc, b.line, b.lang)
		}
		if t.Failed() {
			t.FailNow()
		}
		if done != nil && (i == len(blocks)-1 || blocks[i+1].section != b.section) {
			done(b.section)
		}
	}
}

var (
	docNumber   = regexp.MustCompile(`[0-9]+(?:\.[0-9]+)*`)
	previewLine = regexp.MustCompile(`^[a-z0-9_-]+: \S+\.png \(`)
)

// printed checks that what a block shows (want) was printed (got), line by
// line in order with others between: a number stands for any number
// (sizes, times, ports), "…" for lines left out, and ~ for the home
// directory. Without the Shell, the lines of kario run and kario preview
// are not looked for.
func printed(want, got, home string, shellLess bool) error {
	lines := strings.Split(strings.ReplaceAll(got, home, "~"), "\n")
	i := 0
	for _, w := range strings.Split(want, "\n") {
		w = strings.TrimRight(w, " ")
		if w == "" || w == "…" {
			continue
		}
		if shellLess && (strings.HasPrefix(w, "PHONE-PREVIEW:") || strings.HasPrefix(w, "kario run:") || previewLine.MatchString(w)) {
			continue
		}
		var re strings.Builder
		last := 0
		for _, m := range docNumber.FindAllStringIndex(w, -1) {
			re.WriteString(regexp.QuoteMeta(w[last:m[0]]) + docNumber.String())
			last = m[1]
		}
		line := regexp.MustCompile("^" + re.String() + regexp.QuoteMeta(w[last:]) + "$")
		for i < len(lines) && !line.MatchString(strings.TrimRight(lines[i], " \r")) {
			i++
		}
		if i == len(lines) {
			return fmt.Errorf("the line %q was not printed (in this order):\n%s", w, got)
		}
		i++
	}
	return nil
}

// tsDecl is a top-level statement of a TypeScript file, with the comments
// before it: an import (key "import <module>" or "import type <module>",
// its names), a declaration (key its name), app(…) (key "app()"), or
// another statement (key its first line).
type tsDecl struct {
	key   string
	lines []string
	names []string
}

var (
	tsImport = regexp.MustCompile(`^import\s+(type\s+)?\{([^}]*)\}\s+from\s+"([^"]+)";?$`)
	tsName   = regexp.MustCompile(`^(?:export\s+)?(?:async\s+)?(?:function|const|let|var|interface|type|class)\s+([A-Za-z_$][\w$]*)`)
)

func tsComment(l string) bool {
	return strings.HasPrefix(l, "//") || strings.HasPrefix(l, "/*") || strings.HasPrefix(l, " *")
}

func tsDecls(src string) []tsDecl {
	var decls []tsDecl
	var pending []string
	for _, l := range strings.Split(strings.TrimRight(src, "\n"), "\n") {
		first := ""
		if l != "" {
			first = l[:1]
		}
		switch {
		case tsComment(l):
			pending = append(pending, l)
		case l == "" && len(pending) > 0:
			pending = append(pending, l)
		case first != "" && strings.ContainsAny(first, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ_$"):
			d := tsDecl{key: l, lines: append(pending, l)}
			if m := tsImport.FindStringSubmatch(l); m != nil {
				d.key = "import " + m[1] + m[3]
				for _, n := range strings.Split(m[2], ",") {
					if n = strings.TrimSpace(n); n != "" {
						d.names = append(d.names, n)
					}
				}
			} else if m := tsName.FindStringSubmatch(l); m != nil {
				d.key = m[1]
			} else if strings.HasPrefix(l, "app(") {
				d.key = "app()"
			}
			decls, pending = append(decls, d), nil
		default:
			if len(decls) == 0 {
				decls = append(decls, tsDecl{key: ""})
			}
			d := &decls[len(decls)-1]
			d.lines, pending = append(append(d.lines, pending...), l), nil
		}
	}
	if len(pending) > 0 {
		decls = append(decls, tsDecl{key: "", lines: pending})
	}
	return decls
}

// tsMerge puts a step's code into a file as docs/34 §2 tells the reader: a
// declaration replaces the one of the same name, a new one goes above
// app(…), and an import's names join the file's import from that module.
func tsMerge(file, step string) string {
	decls := tsDecls(file)
	index := func(key string) int { return slices.IndexFunc(decls, func(d tsDecl) bool { return d.key == key }) }
	for _, d := range tsDecls(step) {
		i := index(d.key)
		switch {
		case i >= 0 && d.names != nil:
			names := slices.Compact(slices.Sorted(slices.Values(append(slices.Clone(decls[i].names), d.names...))))
			decls[i].names, decls[i].lines = names, slices.Clone(decls[i].lines)
			for j, l := range decls[i].lines {
				if strings.HasPrefix(l, "import ") {
					decls[i].lines[j] = tsImportLine(d.key, names)
				}
			}
		case i >= 0:
			decls[i] = d
		default:
			at := len(decls)
			if d.names != nil {
				at = 0
				for j, e := range decls {
					if e.names != nil {
						at = j + 1
					}
				}
			} else if a := index("app()"); a >= 0 {
				at = a
			}
			decls = slices.Insert(decls, at, d)
		}
	}
	var b strings.Builder
	for i, d := range decls {
		if i > 0 {
			b.WriteString("\n")
			if d.names == nil || decls[i-1].names == nil {
				b.WriteString("\n")
			}
		}
		b.WriteString(strings.TrimRight(strings.Join(d.lines, "\n"), "\n"))
	}
	return b.String() + "\n"
}

func tsImportLine(key string, names []string) string {
	module, typ := strings.TrimPrefix(key, "import "), ""
	if m, ok := strings.CutPrefix(module, "type "); ok {
		module, typ = m, "type "
	}
	return fmt.Sprintf("import %s{ %s } from %q;", typ, strings.Join(names, ", "), module)
}

// tsCode is a file's statements by key, without comments or blank lines,
// an import as its sorted names.
func tsCode(src string) map[string]string {
	code := map[string]string{}
	for _, d := range tsDecls(src) {
		if d.names != nil {
			code[d.key] = strings.Join(slices.Sorted(slices.Values(d.names)), ", ")
			continue
		}
		var lines []string
		for _, l := range d.lines {
			if s := strings.TrimSpace(l); s != "" && !strings.HasPrefix(s, "//") && !strings.HasPrefix(s, "/*") && !strings.HasPrefix(s, "*") {
				lines = append(lines, strings.TrimRight(l, " "))
			}
		}
		if len(lines) > 0 {
			code[d.key] = strings.Join(lines, "\n")
		}
	}
	return code
}

// sameTS reports where the TypeScript files got and want differ statement
// by statement.
func sameTS(t *testing.T, what, got, want string) {
	t.Helper()
	g, w := tsCode(got), tsCode(want)
	for _, k := range slices.Sorted(maps.Keys(w)) {
		if g[k] != w[k] {
			t.Errorf("%s: %q is\n%s\nbut the sample has\n%s", what, k, g[k], w[k])
		}
	}
	for _, k := range slices.Sorted(maps.Keys(g)) {
		if _, ok := w[k]; !ok {
			t.Errorf("%s: %q is not in the sample", what, k)
		}
	}
}

// The quickstart's TypeScript app (§1), its C++ and Go apps (§3) and its
// native module in C, C++ and Rust (§4), as written. Its §0 installs the
// tools and §2 is Cursor: neither is run.
func TestQuickstart(t *testing.T) {
	t.Parallel()
	sameCode(t, "35-quickstart.md")
	tu := newTutorial(t, "35-quickstart.md")
	tu.follow(inSections(readDoc(t, "35-quickstart.md"), "1", "3.1", "3.2", "4"), nil, nil)
}

// tutorialCases are the sample's test cases (examples/karioui-notes) the
// tutorial's app must pass after each section of docs/34; after §9 it
// passes them all, with the reader's own copy of the file.
var tutorialCases = map[string][]string{
	"2": {"a note is added from the input, shown newest first, counted"},
	"4": {"OK opens a note; the clipboard is a capability; Back returns",
		"notes outlive the process; the open note comes back after a tombstone"},
	"5": {"delete asks first, the right soft key clears all"},
	"6": {"the disk full: the system says so in its words, the notes stay; with room again the next change writes them all"},
	"7": {"a refused capability says why; cancelling says so"},
	"7.1": {"push data adds a note once; the app says so only when the system did not",
		"the push token goes to the app's own server with fetch; a refusal says what the server answered",
		"a note a push brought in the background is kept for the next process"},
	"7.2": {"the daily reminder is a background job: it notifies, and turning it off cancels it",
		"the reminder switch shows at once, before the system answers",
		"a job the system refuses leaves the reminder off and says why"},
	"8": {"the disk full on a system without storage.full: the app says so itself", "Spanish"},
}

// tutorialIllustrations are blocks of docs/34 (their first line) that show
// what no sample has: §7's manifest of an app with the camera.
var tutorialIllustrations = []string{`{ "permissions": ["camera"], "purposes": { "camera": "Scan a code to add a note" } }`}

var testCase = regexp.MustCompile(`(?m)^test\("((?:[^"\\]|\\.)*)"`)

// The tutorial as its reader follows it: a project from kario new, each
// section's code put in as the text says, then the sample's cases of that
// section passing on it; §3's previews evaluated; at the end its
// src/main.ts statement by statement the sample's, its manifest asking for
// what the sample's asks, and (with make build) §11 publishing it to the
// store on the machine.
func TestTutorial(t *testing.T) {
	t.Parallel()
	const doc = "34-app-tutorial.md"
	sameCode(t, doc)
	root := prebuilt.Root()
	sample := filepath.Join(root, "examples", "karioui-notes")
	cases, err := os.ReadFile(filepath.Join(sample, "test", "notes.test.ts"))
	if err != nil {
		t.Fatal(err)
	}
	var all, staged []string
	for _, m := range testCase.FindAllStringSubmatch(string(cases), -1) {
		all = append(all, m[1])
	}
	for _, names := range tutorialCases {
		staged = append(staged, names...)
	}
	if sort.Strings(all); !slices.Equal(all, slices.Sorted(slices.Values(staged))) {
		t.Fatalf("the sample's cases %q, the tutorial's sections take %q: give each case the section that makes it pass", all, staged)
	}

	tu := newTutorial(t, doc)
	project := func() string { return filepath.Join(tu.cwd, "notes") }
	var upTo []string
	fragments := map[string]string{}
	for _, f := range []string{"examples/karioui-notes/src/main.ts", "examples/karioui-notes/test/notes.test.ts", "examples/gems/src/main.ts",
		"examples/gems/manifest.json", "examples/karioui-notes/src/locale/zh-Hans.json"} {
		data, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			t.Fatal(err)
		}
		fragments[f] = string(data)
	}
	fragment := func(b docBlock) {
		if slices.Contains(tutorialIllustrations, strings.TrimSpace(b.text)) {
			return
		}
		for f, src := range fragments {
			if b.lang == "json" && strings.HasSuffix(f, ".json") && jsonPart(b.text, src) || b.lang != "json" && !strings.HasSuffix(f, ".json") && linesIn(b.text, src) {
				return
			}
		}
		t.Errorf("docs/%s:%d: the %s block is in no sample (%s)", doc, b.line, b.lang, strings.Join(slices.Sorted(maps.Keys(fragments)), ", "))
	}
	done := func(section string) {
		if section == "3" {
			if _, err := projectPreviews(t, node(t), project(), ""); err != nil {
				t.Fatalf("after §3: %v", err)
			}
		}
		names, ok := tutorialCases[section]
		if !ok {
			return
		}
		upTo = append(upTo, names...)
		tu.sampleCases(section, project(), filepath.Join(sample, "test", "notes.test.ts"), upTo)
	}
	tu.follow(readDoc(t, doc), fragment, done)

	for _, f := range []string{"src/main.ts", "src/previews.ts"} {
		got, err := os.ReadFile(filepath.Join(project(), f))
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(filepath.Join(sample, f))
		if err != nil {
			t.Fatal(err)
		}
		sameTS(t, "the tutorial's "+f, string(got), string(want))
	}
	var got, want map[string]any
	for p, m := range map[string]*map[string]any{filepath.Join(project(), "manifest.json"): &got, filepath.Join(sample, "manifest.json"): &want} {
		data, err := os.ReadFile(p)
		if err == nil {
			err = json.Unmarshal(data, m)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, k := range []string{"permissions", "privacy", "runtime", "main"} {
		if !reflect.DeepEqual(got[k], want[k]) {
			t.Errorf("the tutorial's manifest has %s %v, the sample's %v", k, got[k], want[k])
		}
	}
}

// sampleCases runs the sample's cases named on a copy of the tutorial's
// project, as kario test -run does; each must pass.
func (tu *tutorial) sampleCases(section, project, file string, names []string) {
	t := tu.t
	dir := filepath.Join(t.TempDir(), "notes")
	if err := os.CopyFS(dir, os.DirFS(project)); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err == nil {
		err = os.MkdirAll(filepath.Join(dir, "test"), 0o755)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "test", filepath.Base(file)), data, 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = regexp.QuoteMeta(n)
	}
	cmd := exec.Command(tutorialProgram(t), "test", "-run", "^(?:"+strings.Join(quoted, "|")+")$", dir)
	cmd.Env = tu.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("after §%s the tutorial's app fails the sample's cases: %v\n%s", section, err, out)
	}
	if want := fmt.Sprintf("ℹ pass %d\n", len(names)); !strings.Contains(string(out), want) {
		t.Fatalf("after §%s: no %q:\n%s", section, want, out)
	}
}

// linesIn says whether the code's lines are among src's in order, blank
// lines and indentation aside.
func linesIn(code, src string) bool {
	var have []string
	for _, l := range strings.Split(src, "\n") {
		have = append(have, strings.TrimSpace(l))
	}
	i := 0
	for _, l := range strings.Split(code, "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		for i < len(have) && have[i] != l {
			i++
		}
		if i == len(have) {
			return false
		}
		i++
	}
	return true
}

// jsonPart says whether the object part's keys are src's, with the same
// values.
func jsonPart(part, src string) bool {
	var p, s map[string]any
	if json.Unmarshal([]byte(part), &p) != nil || json.Unmarshal([]byte(src), &s) != nil {
		return false
	}
	for k, v := range p {
		if !reflect.DeepEqual(s[k], v) {
			return false
		}
	}
	return true
}

// docs/22 §10's case against the developer's own app, from its script on
// (the block before it is the system's own commands, in the source tree).
func TestDevAppScript(t *testing.T) {
	t.Parallel()
	const doc = "22-developer-api.md"
	sameCode(t, doc, "10")
	blocks := inSections(readDoc(t, doc), "10")
	i := slices.IndexFunc(blocks, func(b docBlock) bool { return b.file() == "my-app.script" })
	if i < 0 {
		t.Fatalf("docs/%s §10 has no block captioned `my-app.script`", doc)
	}
	newTutorial(t, doc).follow(blocks[i:], nil, nil)
}

// docs/22 §9.2's commands in a reader's terminal, with the key and the
// certificate §12 and docs/34 §11 have the reader make (here from a
// development store, not by registering with one): every command runs but
// those that need a phone on the data cable.
func TestDocs22Commands(t *testing.T) {
	t.Parallel()
	const doc = "22-developer-api.md"
	sameCode(t, doc, "9.2")
	var cmds []docBlock
	for _, b := range inSections(readDoc(t, doc), "9.2") {
		if b.lang == "bash" {
			cmds = append(cmds, b)
		}
	}
	if len(cmds) != 1 {
		t.Fatalf("docs/%s §9.2 has %d command blocks, want one", doc, len(cmds))
	}
	tu := newTutorial(t, doc)
	store, err := pkg.DevStore(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dev, err := pkg.DevDeveloper(tu.home, "dev", store)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := json.MarshalIndent(dev.Cert, "", "  ")
	if err == nil {
		err = os.WriteFile(filepath.Join(tu.home, "dev.cert"), cert, 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
	out := tu.bash(cmds[0])
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "KARIO-TUTORIAL: not run") && !strings.Contains(l, ": kario device ") && !strings.Contains(l, ": kario symbolize ") {
			t.Errorf("docs/%s:%d: %s", doc, cmds[0].line, l)
		}
	}
	for _, f := range []string{"notes/build/main.js", "notes.phoneapp", "notes.phonesym"} {
		if _, err := os.Stat(filepath.Join(tu.cwd, f)); err != nil {
			t.Errorf("docs/%s:%d: the commands left no %s: %v", doc, cmds[0].line, f, err)
		}
	}
}

// docs22Free are the names docs/22 §12's Go code uses and does not
// declare, as a reader's program has them.
const docs22Free = "keyDir string, store *pkg.Store, roots pkg.Roots"

var goDecl = regexp.MustCompile(`(?m)^\s*([A-Za-z_]\w*(?:\s*,\s*[A-Za-z_]\w*)*)\s*:=`)

// goVet builds and vets code as the body of a function whose parameters
// are free, every name it declares used, in a module of the reader's that
// takes github.com/kario-os/kario from this tree as docs/35 §3.2 sets one
// up.
func goVet(t *testing.T, code, free string) error {
	t.Helper()
	var body strings.Builder
	for _, l := range strings.Split(strings.TrimRight(code, "\n"), "\n") {
		body.WriteString("\t" + l + "\n")
	}
	for _, m := range goDecl.FindAllStringSubmatch(code, -1) {
		for _, n := range strings.Split(m[1], ",") {
			if n = strings.TrimSpace(n); n != "_" {
				fmt.Fprintf(&body, "\t_ = %s\n", n)
			}
		}
	}
	src := "package main\n\nimport \"github.com/kario-os/kario/pkg\"\n\nfunc main() {}\n\nfunc docCode(" + free + ") {\n" + body.String() + "}\n"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	env := tutorialEnv(t, t.TempDir(), "")
	for _, args := range [][]string{
		{"mod", "init", "example.com/docs22"},
		{"mod", "edit", "-require=github.com/kario-os/kario@v0.0.0", "-replace=github.com/kario-os/kario=" + prebuilt.Root()},
		{"mod", "tidy"},
		{"vet", "./..."},
	} {
		cmd := exec.Command("go", args...)
		cmd.Dir, cmd.Env = dir, env
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("go %s: %v\n%s\n%s", strings.Join(args, " "), err, out, src)
		}
	}
	return nil
}

// docs/22 §12's Go code builds and vets against this tree; the same code
// calling what pkg does not have does not.
func TestDocs22Code(t *testing.T) {
	t.Parallel()
	const doc = "22-developer-api.md"
	sameCode(t, doc, "12")
	var code []docBlock
	for _, b := range inSections(readDoc(t, doc), "12") {
		if b.lang == "go" {
			code = append(code, b)
		}
	}
	if len(code) == 0 {
		t.Fatalf("docs/%s §12 has no Go block", doc)
	}
	for _, b := range code {
		if err := goVet(t, b.text, docs22Free); err != nil {
			t.Errorf("docs/%s:%d: %v", doc, b.line, err)
		}
	}
	t.Run("broken", func(t *testing.T) {
		if goVet(t, code[0].text+"pkg.NoSuchFunction()\n", docs22Free) == nil {
			t.Fatal("code calling pkg.NoSuchFunction built and vetted")
		}
	})
}
