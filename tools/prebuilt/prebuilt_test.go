package prebuilt

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// tree writes files under a new root, each with its age.
func tree(t *testing.T, files map[string]time.Duration) string {
	t.Helper()
	root := t.TempDir()
	now := time.Now()
	for f, age := range files {
		p := filepath.Join(root, f)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(f), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// A renderer from before its sources changed (a tree updated, the
// program not built again) is stale; the newest source is named.
func TestPaintStale(t *testing.T) {
	bin := "paint/target/release/phone-paint"
	files := map[string]time.Duration{
		bin:                     time.Hour,
		"paint/src/main.rs":     2 * time.Hour,
		"paint/locale/es.json":  3 * time.Hour,
		"paint/Cargo.toml":      time.Minute,
		"paint/Cargo.lock":      time.Minute,
		"paint/src/README.txt":  time.Minute,
		"paint/target/x/new.rs": time.Minute,
	}
	root := tree(t, files)
	check := func() string { return stale(root, filepath.Join(root, bin), paintSource, "paint/src", "paint/locale") }
	if why := check(); why != "" {
		t.Fatalf("built after its sources: %q", why)
	}
	for _, src := range []string{"paint/locale/es.json", "paint/src/main.rs"} {
		_ = os.Chtimes(filepath.Join(root, src), time.Now(), time.Now())
		if why, want := check(), bin+" is older than "+src; why != want {
			t.Fatalf("%s newer: %q, want %q", src, why, want)
		}
	}
	_ = os.Remove(filepath.Join(root, bin))
	if why := check(); why != "no "+bin {
		t.Fatalf("missing: %q", why)
	}
}

// The staged system goes stale with the programs' Go sources, the module
// files, the staging script and the C and C++ programs it stages; not
// with tests, test data, the vendored modules or build output.
func TestPrefixStale(t *testing.T) {
	bin := "build/usr/bin/kario-system"
	old := map[string]time.Duration{
		bin:                         time.Hour,
		"shell/core.go":             2 * time.Hour,
		"shell/core_test.go":        time.Minute,
		"shell/testdata/fake.go":    time.Minute,
		"vendor/x/y.go":             time.Minute,
		"build/bin/kario-system.go": time.Minute,
		"build/jsrt/x.c":            time.Minute,
		".git/hooks/x.go":           time.Minute,
		"_old/x.go":                 time.Minute,
		"docs/13-prototype.md":      time.Minute,
		"paint/src/main.rs":         time.Minute,
		"jsrt/src/fuzz_ws.c":        time.Minute,
		"telephonyd/test/x.cpp":     time.Minute,
		"telephonyd/README.md":      time.Minute,
		"sdk/c/test_phoneui.c":      time.Minute,
	}
	root := tree(t, old)
	if why := stale(root, filepath.Join(root, bin), prefixSource, "."); why != "" {
		t.Fatalf("staged after its sources: %q", why)
	}
	for _, src := range []string{"go.sum", "scripts/stage.sh", "apps/settings/main.go", "jsrt/src/net.c", qjsPatch,
		"telephonyd/src/modem.cpp", "telephonyd/src/modem.hpp", "sdk/c/examples/hello-cpp/main.cpp", "sdk/c/include/kario_native.hpp",
		"examples/imgproc/native/imgproc.c"} {
		root := tree(t, map[string]time.Duration{bin: time.Hour, src: time.Minute})
		if why, want := stale(root, filepath.Join(root, bin), prefixSource, "."), bin+" is older than "+src; why != want {
			t.Fatalf("%q, want %q", why, want)
		}
	}
}

// The C SDK's library goes stale with its C file and its header; not with
// its test, its fuzzing harness, the native module headers or the sample.
func TestCAPIStale(t *testing.T) {
	lib := "build/capi/libphoneui.a"
	root := tree(t, map[string]time.Duration{
		lib:                                 time.Hour,
		"sdk/c/test_phoneui.c":              time.Minute,
		"sdk/c/fuzz_lines.c":                time.Minute,
		"sdk/c/CMakeLists.txt":              time.Minute,
		"sdk/c/include/kario_native.h":      time.Minute,
		"sdk/c/examples/hello-cpp/main.cpp": time.Minute,
	})
	if why := stale(root, filepath.Join(root, lib), capiSource, "sdk/c"); why != "" {
		t.Fatalf("built after its sources: %q", why)
	}
	for _, src := range []string{"sdk/c/phoneui.c", "sdk/c/phoneui.h"} {
		root := tree(t, map[string]time.Duration{lib: time.Hour, src: time.Minute})
		if why, want := stale(root, filepath.Join(root, lib), capiSource, "sdk/c"), lib+" is older than "+src; why != want {
			t.Fatalf("%q, want %q", why, want)
		}
	}
}

// kario-jsrt goes stale with the C files it is linked from, the headers
// they include, the JavaScript it embeds and QuickJS-ng's patch; not with
// the fuzzing harnesses, the CMake files (ninja relinks nothing for them
// alone) or the SDK's other files.
func TestJSRTStale(t *testing.T) {
	bin := "build/jsrt/kario-jsrt"
	old := map[string]time.Duration{
		bin:                                time.Hour,
		"jsrt/src/main.c":                  2 * time.Hour,
		"jsrt/src/fuzz_ws.c":               time.Minute,
		"jsrt/CMakeLists.txt":              time.Minute,
		"jsrt/embed.cmake":                 time.Minute,
		"jsrt/runtime_test.go":             time.Minute,
		"sdk/c/fuzz_lines.c":               time.Minute,
		"sdk/c/include/kario_native.hpp":   time.Minute,
		"sdk/c/examples/hello-cpp/main.cc": time.Minute,
		"sdk/ts/node/run.mjs":              time.Minute,
		"build/quickjs-0.18.0/quickjs.c":   time.Minute,
	}
	root := tree(t, old)
	if why := stale(root, filepath.Join(root, bin), jsrtSource, jsrtDirs...); why != "" {
		t.Fatalf("built after its sources: %q", why)
	}
	for _, src := range []string{"jsrt/src/net.c", "jsrt/src/jsrt.h", "jsrt/src/languages.h", "sdk/c/phoneui.c", "sdk/c/phoneui.h",
		"sdk/c/include/kario_native.h", "sdk/ts/node/web.js", "sdk/ts/node/db.js", "sdk/ts/node/cache.js", qjsPatch} {
		root := tree(t, map[string]time.Duration{bin: time.Hour, src: time.Minute})
		if why, want := stale(root, filepath.Join(root, bin), jsrtSource, jsrtDirs...), bin+" is older than "+src; why != want {
			t.Fatalf("%q, want %q", why, want)
		}
	}
}

// The C files jsrtSource takes from jsrt/src are those CMakeLists.txt
// links into kario-jsrt: one it did not link would leave the program
// stale after every make jsrt, one it missed would not make it stale.
func TestJSRTSourcesAreCMakes(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(Root(), "jsrt", "CMakeLists.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var linked []string
	for _, m := range regexp.MustCompile(`(?m)^\s*(?:add_executable|target_sources)\(kario-jsrt ([^)]*)\)`).FindAllStringSubmatch(string(raw), -1) {
		for _, f := range strings.Fields(m[1]) {
			if strings.HasPrefix(f, "src/") && strings.HasSuffix(f, ".c") {
				linked = append(linked, "jsrt/"+f)
			} else if f == "${PHONEUI_SRC}/phoneui.c" {
				linked = append(linked, "sdk/c/phoneui.c")
			}
		}
	}
	files, _ := filepath.Glob(filepath.Join(Root(), "jsrt", "src", "*.c"))
	var taken []string
	for _, f := range append(files, filepath.Join(Root(), "sdk", "c", "phoneui.c")) {
		if rel, _ := filepath.Rel(Root(), f); jsrtSource(filepath.ToSlash(rel)) {
			taken = append(taken, filepath.ToSlash(rel))
		}
	}
	slices.Sort(linked)
	slices.Sort(taken)
	if len(linked) < 10 || !slices.Equal(linked, taken) {
		t.Fatalf("CMakeLists.txt links %v,\njsrtSource takes %v", linked, taken)
	}
}

// A stale kario-jsrt of make jsrt's is built again, once, and then run;
// $KARIO_JSRT, one missing, or one in a run that built the programs first
// (a required variable) is never built: those skip, or fail when
// required.
func TestJSRT(t *testing.T) {
	bin := "build/jsrt/kario-jsrt"
	newer := map[string]time.Duration{bin: time.Hour, "jsrt/src/main.c": time.Minute}
	var builds []string
	touch := func(root, target string) error {
		builds = append(builds, target)
		return os.Chtimes(filepath.Join(root, bin), time.Now(), time.Now())
	}
	check := func(name string, files map[string]time.Duration, env string, required bool, build func(root, target string) error,
		wantWhy string, wantBuilds int) {
		t.Helper()
		builds = nil
		root := tree(t, files)
		got, why, err := jsrt(root, env, required, build)
		if want := filepath.Join(root, bin); env == "" && got != want || env != "" && got != env {
			t.Errorf("%s: %s", name, got)
		}
		if why != wantWhy || len(builds) != wantBuilds || err != nil {
			t.Errorf("%s: %q, built %v, %v; want %q, %d builds", name, why, builds, err, wantWhy, wantBuilds)
		}
	}
	check("up to date", map[string]time.Duration{bin: time.Minute, "jsrt/src/main.c": time.Hour}, "", false, touch, "", 0)
	check("stale", newer, "", false, touch, "", 1)
	if builds[0] != "jsrt" {
		t.Errorf("built %v", builds)
	}
	check("still stale", newer, "", false, func(root, target string) error { builds = append(builds, target); return nil },
		bin+" is older than jsrt/src/main.c after make jsrt", 1)
	check("required", newer, "", true, touch, bin+" is older than jsrt/src/main.c", 0)
	check("missing", map[string]time.Duration{"jsrt/src/main.c": time.Minute}, "", false, touch, "no "+bin, 0)
	other := filepath.Join(t.TempDir(), "kario-jsrt")
	_ = os.WriteFile(other, nil, 0o755)
	_ = os.Chtimes(other, time.Now().Add(-time.Hour), time.Now().Add(-time.Hour))
	check("$KARIO_JSRT", newer, other, false, touch, other+" is older than jsrt/src/main.c", 0)

	root := tree(t, newer)
	if _, _, err := jsrt(root, "", false, func(string, string) error { return errors.New("make jsrt: exit status 2") }); err == nil {
		t.Error("a failed make jsrt passed")
	}
}

// make runs in the tree holding the lock, without the make it may run
// under (its jobserver's descriptors are not this one's), and fails with
// its output.
func TestRunMake(t *testing.T) {
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("no flock")
	}
	root, bin := t.TempDir(), t.TempDir()
	out := filepath.Join(root, "made")
	fake := "#!/bin/sh\necho \"$@\" >" + out + "\necho \"${MAKEFLAGS-none}\" >>" + out +
		"\nif flock -n " + makeLock(root) + " true; then echo unlocked; else echo locked; fi >>" + out + "\n[ \"$4\" != fails ] || { echo broken; exit 2; }\n"
	if err := os.WriteFile(filepath.Join(bin, "make"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("MAKEFLAGS", " -j8 --jobserver-auth=3,4")
	if err := runMake(root, "jsrt"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(out)
	if want := "-s -C " + root + " jsrt\nnone\nlocked\n"; string(raw) != want {
		t.Fatalf("make saw %q, want %q", raw, want)
	}
	if err := exec.Command("flock", "-n", makeLock(root), "true").Run(); err != nil {
		t.Errorf("the lock held after make: %v", err)
	}
	if err := runMake(root, "fails"); err == nil || !strings.Contains(err.Error(), "broken") {
		t.Errorf("a failing make: %v", err)
	}
}

// A harness goes stale with the files its line of make fuzz-harnesses
// compiles and their headers, not with another harness's; it lives
// outside the tree (FUZZBIN).
func TestHarnessStale(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "ws-frames")
	_ = os.WriteFile(bin, nil, 0o755)
	_ = os.Chtimes(bin, time.Now().Add(-time.Hour), time.Now().Add(-time.Hour))
	check := func(src string) string {
		root := tree(t, map[string]time.Duration{"jsrt/src/wsframe.c": 2 * time.Hour, src: time.Minute})
		return stale(root, bin, harnessSource("ws-frames"), harnessDirs("ws-frames")...)
	}
	for _, src := range []string{"jsrt/src/net.c", "jsrt/src/fuzz_utf8.c", "jsrt/CMakeLists.txt", "sdk/c/phoneui.h"} {
		if why := check(src); why != "" {
			t.Errorf("%s newer: %q", src, why)
		}
	}
	for _, src := range []string{"jsrt/src/wsframe.c", "jsrt/src/fuzz_ws.c", "jsrt/src/wsframe.h"} {
		if why, want := check(src), bin+" is older than "+src; why != want {
			t.Errorf("%q, want %q", why, want)
		}
	}
}

// Each harness's sources are its FUZZ_SRC list in the Makefile, the only
// list make fuzz-harnesses and fuzz-libfuzzer-harnesses build it from, and
// LF_TARGETS, the harnesses make test links (fuzz-link-check), names each.
func TestHarnessSourcesAreTheMakefiles(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(Root(), "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	mk := strings.ReplaceAll(string(raw), "\\\n", " ")
	addprefix := regexp.MustCompile(`\$\(addprefix ([^,]+),([^)]*)\)`)
	lists := map[string][]string{}
	for _, m := range regexp.MustCompile(`(?m)^FUZZ_SRC_(\S+) := (.*)$`).FindAllStringSubmatch(mk, -1) {
		lists[m[1]] = strings.Fields(addprefix.ReplaceAllStringFunc(m[2], func(s string) string {
			a := addprefix.FindStringSubmatch(s)
			var out []string
			for _, f := range strings.Fields(a[2]) {
				out = append(out, a[1]+f)
			}
			return strings.Join(out, " ")
		}))
	}
	for name, patterns := range harnessSources {
		var want []string
		for _, p := range patterns {
			if !strings.Contains(p, "*") {
				want = append(want, p)
			}
		}
		if got := lists[name]; !slices.Equal(got, want) {
			t.Errorf("%s: the Makefile's FUZZ_SRC_%s is %v, harnessSources has %v", name, name, got, want)
		}
	}
	if len(lists) != len(harnessSources) {
		t.Errorf("%d FUZZ_SRC lists in the Makefile, %d in harnessSources", len(lists), len(harnessSources))
	}
	for target, prefix := range map[string]string{"fuzz-harnesses": "", "fuzz-libfuzzer-harnesses": "lf-"} {
		_, recipe, _ := strings.Cut(mk, "\n"+target+":\n")
		recipe, _, _ = strings.Cut(recipe, "\n\n")
		var built []string
		for _, line := range strings.Split(recipe, "\n") {
			_, after, ok := strings.Cut(line, "-o $(FUZZBIN)/"+prefix)
			if !ok {
				continue
			}
			words := strings.Fields(after)
			var srcs []string
			for _, w := range words[1:] {
				if strings.HasPrefix(w, "$(") || strings.HasSuffix(w, ".c") || strings.HasSuffix(w, ".cpp") {
					srcs = append(srcs, w)
				}
			}
			if want := []string{"$(FUZZ_SRC_" + words[0] + ")"}; !slices.Equal(srcs, want) {
				t.Errorf("make %s builds %s from %v, want %v", target, words[0], srcs, want)
			}
			built = append(built, words[0])
		}
		if !slices.Equal(slices.Sorted(maps.Keys(harnessSources)), slices.Sorted(slices.Values(built))) {
			t.Errorf("make %s builds %v, harnessSources has %v", target, built, slices.Sorted(maps.Keys(harnessSources)))
		}
	}
	lf := regexp.MustCompile(`(?m)^LF_TARGETS := (.*)$`).FindStringSubmatch(mk)
	if lf == nil {
		t.Fatal("no LF_TARGETS in the Makefile")
	}
	var linked []string
	for _, w := range strings.Fields(lf[1]) {
		linked = append(linked, strings.TrimPrefix(w, "libfuzzer:"))
	}
	if !slices.Equal(slices.Sorted(maps.Keys(harnessSources)), slices.Sorted(slices.Values(linked))) {
		t.Errorf("LF_TARGETS (make fuzz-link-check) has %v, harnessSources %v", linked, slices.Sorted(maps.Keys(harnessSources)))
	}
}

type fakeTB struct {
	testing.TB
	skipped, failed string
}

func (f *fakeTB) Helper() {}

func (f *fakeTB) Skipf(format string, args ...any) {
	f.skipped = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func (f *fakeTB) Fatalf(format string, args ...any) {
	f.failed = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// A stale or missing program skips the test, and fails it where make test
// built the programs first and says so, or where the package's own
// variable says so.
func TestNeed(t *testing.T) {
	t.Setenv(JSRTRequiredEnv, "")
	run := func(required, why string, envs ...string) *fakeTB {
		t.Setenv(RequiredEnv, required)
		f := &fakeTB{TB: t}
		done := make(chan struct{})
		go func() {
			defer close(done)
			need(f, "make paint", why, envs...)
		}()
		<-done
		return f
	}
	why := "build/jsrt/kario-jsrt is older than jsrt/src/net.c"
	t.Setenv(JSRTRequiredEnv, "1")
	if f := run("", why, JSRTRequiredEnv); f.failed != why+" (make paint)" || f.skipped != "" {
		t.Fatalf("stale under %s: %+v", JSRTRequiredEnv, f)
	}
	if f := run("", why); f.skipped != why+" (make paint)" || f.failed != "" {
		t.Fatalf("stale under another package's variable: %+v", f)
	}
	t.Setenv(JSRTRequiredEnv, "")
	if f := run("", ""); f.skipped != "" || f.failed != "" {
		t.Fatalf("up to date: %+v", f)
	}
	why = "paint/target/release/phone-paint is older than paint/src/touch.rs"
	if f := run("", why); f.skipped != why+" (make paint)" || f.failed != "" {
		t.Fatalf("stale: %+v", f)
	}
	if f := run("1", why); f.failed != why+" (make paint)" || f.skipped != "" {
		t.Fatalf("stale under make test: %+v", f)
	}
	if f := run("1", ""); f.skipped != "" || f.failed != "" {
		t.Fatalf("up to date under make test: %+v", f)
	}
}

func TestRoot(t *testing.T) {
	for _, f := range []string{"go.mod", "paint/Cargo.toml", "scripts/stage.sh"} {
		if _, err := os.Stat(filepath.Join(Root(), f)); err != nil {
			t.Error(err)
		}
	}
}
