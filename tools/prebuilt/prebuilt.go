// Package prebuilt finds, for the tests that run them, the programs make
// builds in this tree: phone-paint (make paint), kario-jsrt (make jsrt),
// the staged system (make build's build/usr), the C SDK's library (make
// capi) and the fuzzing harnesses (make fuzz-harnesses). A test skips when the program is missing or
// older than a file it is built from, so a tree changed since the last
// build is not tested against the old program; a stale kario-jsrt of make
// jsrt's is built again instead. make test builds the first three before
// the Go tests and sets RequiredEnv: there such a test fails instead of
// skipping, and nothing is built.
package prebuilt

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/subproc"
)

// RequiredEnv, when set, fails a test whose program is missing or stale.
const RequiredEnv = "KARIO_PREBUILT_REQUIRED"

// JSRTRequiredEnv does for kario-jsrt what RequiredEnv does: make
// jsrt-asan and CI's go job build the runtime before the tests.
const JSRTRequiredEnv = "KARIO_JSRT_REQUIRED"

// Root is the tree this package is in.
func Root() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

// MakeLock is the file a test holds locked while it runs make in the
// tree: test processes build at once, and two makes in one build
// directory spoil each other's work.
func MakeLock() string { return makeLock(Root()) }

func makeLock(root string) string { return filepath.Join(root, "build", ".e2e-make.lock") }

// Paint is phone-paint as make paint builds it. It is checked against the
// crate's Rust files and the catalogs it embeds: cargo does not relink for
// a Cargo.toml or Cargo.lock that is only newer, which would leave the
// program stale however often it is built.
func Paint(t testing.TB) string {
	t.Helper()
	root := Root()
	bin := filepath.Join(root, "paint", "target", "release", "phone-paint")
	need(t, "make paint", stale(root, bin, paintSource, "paint/src", "paint/locale"))
	return bin
}

// Prefix is make build's staged system. scripts/stage.sh installs
// bin/kario-system anew on every make build, which makes it as old as the
// prefix; it is checked against the module's Go files outside the tests,
// go.mod, go.sum, stage.sh and the C and C++ files of the programs make
// build builds and stage.sh installs beside it (kario-jsrt,
// phone-telephonyd, the C++ sample app, the native example's library).
func Prefix(t testing.TB) string {
	t.Helper()
	root := Root()
	usr := filepath.Join(root, "build", "usr")
	need(t, "make build", stale(root, filepath.Join(usr, "bin", "kario-system"), prefixSource, "."))
	return usr
}

// CAPI is the C SDK's static library as make capi builds it (make build
// and make test build it too), checked against the C file it is compiled
// from and its header.
func CAPI(t testing.TB) string {
	t.Helper()
	root := Root()
	lib := filepath.Join(root, "build", "capi", "libphoneui.a")
	need(t, "make capi", stale(root, lib, capiSource, "sdk/c"))
	return lib
}

// JSRT is kario-jsrt as make jsrt builds it (build/jsrt), or $KARIO_JSRT
// (make jsrt-asan's), checked against the runtime's C files but the
// fuzzing harnesses', the SDK's C interface it compiles in, the
// JavaScript it embeds and the patch on QuickJS-ng; not CMakeLists.txt or
// embed.cmake, which relink nothing when only they are newer. A stale
// build/jsrt/kario-jsrt is built again (make jsrt, once a process, under
// MakeLock) unless a required variable is set; one missing, or a stale
// $KARIO_JSRT, skips the test. Under a required variable any of them
// fails it.
func JSRT(t testing.TB) string {
	t.Helper()
	bin, why, err := jsrt(Root(), os.Getenv("KARIO_JSRT"), required(JSRTRequiredEnv), makeOnce)
	if err != nil {
		t.Fatal(err)
	}
	need(t, "make jsrt", why, JSRTRequiredEnv)
	return bin
}

// jsrtProgram is jsrt.Program: the runtime's tests import this package.
const jsrtProgram = "kario-jsrt"

// jsrt is JSRT's program and why it cannot stand for its sources, built
// again with build when it is make jsrt's own and stale.
func jsrt(root, env string, required bool, build func(root, target string) error) (bin, why string, err error) {
	bin = env
	if bin == "" {
		bin = filepath.Join(root, "build", "jsrt", jsrtProgram)
	}
	why = stale(root, bin, jsrtSource, jsrtDirs...)
	if _, err := os.Stat(bin); why == "" || err != nil || env != "" || required {
		return bin, why, nil
	}
	if err := build(root, "jsrt"); err != nil {
		return bin, why, err
	}
	if why = stale(root, bin, jsrtSource, jsrtDirs...); why != "" {
		why += " after make jsrt"
	}
	return bin, why, nil
}

// FuzzHarness is the C or C++ fuzzing harness name in dir
// ($KARIO_CFUZZ_BIN), checked against the files its line of make
// fuzz-harnesses compiles and the headers beside them. make fuzz builds
// every harness anew first; it is not built here, as other trees' runs use
// the directory too (FUZZBIN, /tmp/fuzz/bin).
func FuzzHarness(t testing.TB, dir, name string) string {
	t.Helper()
	bin := filepath.Join(dir, name)
	need(t, "make fuzz-harnesses", stale(Root(), bin, harnessSource(name), harnessDirs(name)...))
	return bin
}

func paintSource(rel string) bool {
	return strings.HasPrefix(rel, "paint/locale/") || strings.HasPrefix(rel, "paint/src/") && strings.HasSuffix(rel, ".rs")
}

func capiSource(rel string) bool { return rel == "sdk/c/phoneui.c" || rel == "sdk/c/phoneui.h" }

func goSource(rel string) bool {
	switch rel {
	case "go.mod", "go.sum", "scripts/stage.sh":
		return true
	}
	return strings.HasSuffix(rel, ".go") && !strings.HasSuffix(rel, "_test.go")
}

// prefixSource may take a file whose change relinks nothing: the next make
// build makes the prefix newer all the same.
func prefixSource(rel string) bool {
	switch ext := path.Ext(rel); {
	case goSource(rel), jsrtSource(rel), rel == "examples/imgproc/native/imgproc.c":
		return true
	case strings.HasPrefix(rel, "telephonyd/src/"), strings.HasPrefix(rel, "sdk/c/include/"), strings.HasPrefix(rel, "sdk/c/examples/hello-cpp/"):
		return ext == ".c" || ext == ".h" || ext == ".cpp" || ext == ".hpp"
	}
	return false
}

// qjsPatch is applied to QuickJS-ng's sources by make jsrt when it is
// newer than them, which rebuilds the engine and relinks the runtime.
const qjsPatch = "yocto/meta-phone/recipes-phone/quickjs/files/kario-debugger.patch"

var jsrtDirs = []string{"jsrt/src", "sdk/c", "sdk/ts/node", path.Dir(qjsPatch)}

func jsrtSource(rel string) bool {
	switch rel {
	case "sdk/c/phoneui.c", "sdk/c/phoneui.h", "sdk/c/include/kario_native.h", "sdk/ts/node/web.js", "sdk/ts/node/db.js", "sdk/ts/node/cache.js", qjsPatch:
		return true
	}
	dir, file := path.Split(rel)
	return dir == "jsrt/src/" && !strings.HasPrefix(file, "fuzz_") && (path.Ext(file) == ".c" || path.Ext(file) == ".h")
}

// harnessSources are the files of each harness's FUZZ_SRC list in the
// Makefile, and the headers of the directories it includes from.
var harnessSources = map[string][]string{
	"phoneui-lines":   {"sdk/c/phoneui.c", "sdk/c/fuzz_lines.c", "sdk/c/*.h"},
	"telephonyd-json": {"telephonyd/src/json.cpp", "telephonyd/test/json_lines.cpp", "telephonyd/src/*.hpp"},
	"telephonyd-rpc": {"telephonyd/src/json.cpp", "telephonyd/src/loop.cpp", "telephonyd/src/apn.cpp", "telephonyd/src/emergency.cpp",
		"telephonyd/src/ims.cpp", "telephonyd/src/modem.cpp", "telephonyd/src/service.cpp", "telephonyd/src/server.cpp",
		"telephonyd/src/statefile.cpp", "telephonyd/src/uicc.cpp", "telephonyd/test/rpc_lines.cpp", "telephonyd/src/*.hpp"},
	"telephonyd-state": {"telephonyd/src/json.cpp", "telephonyd/src/loop.cpp", "telephonyd/src/apn.cpp", "telephonyd/src/ims.cpp",
		"telephonyd/src/modem.cpp", "telephonyd/src/emergency.cpp", "telephonyd/src/service.cpp", "telephonyd/src/statefile.cpp",
		"telephonyd/src/uicc.cpp", "telephonyd/test/state_files.cpp", "telephonyd/src/*.hpp"},
	"telephonyd-mm": {"telephonyd/src/json.cpp", "telephonyd/src/loop.cpp", "telephonyd/src/ims.cpp", "telephonyd/src/modem.cpp",
		"telephonyd/src/mm_state.cpp", "telephonyd/src/statefile.cpp", "telephonyd/src/uicc.cpp", "telephonyd/test/mm_text.cpp", "telephonyd/src/*.hpp"},
	"ws-frames":   {"jsrt/src/wsframe.c", "jsrt/src/fuzz_ws.c", "jsrt/src/*.h"},
	"ws-answer":   {"jsrt/src/wsframe.c", "jsrt/src/fuzz_ws_answer.c", "jsrt/src/*.h"},
	"fetch-head":  {"jsrt/src/fetchhead.c", "jsrt/src/fuzz_fetch_head.c", "jsrt/src/*.h"},
	"utf8-decode": {"jsrt/src/utf8dec.c", "jsrt/src/fuzz_utf8.c", "jsrt/src/*.h"},
	"audio-ring":  {"jsrt/src/audioring.c", "jsrt/src/fuzz_ring.c", "jsrt/src/*.h"},
}

func harnessSource(name string) func(rel string) bool {
	return func(rel string) bool {
		return slices.ContainsFunc(harnessSources[name], func(p string) bool {
			ok, _ := path.Match(p, rel)
			return ok
		})
	}
}

func harnessDirs(name string) []string {
	var dirs []string
	for _, p := range harnessSources[name] {
		if d := path.Dir(p); !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	return dirs
}

// skipDir: what holds no sources of the programs (build output, the
// vendored modules, test data), and what the go command ignores.
func skipDir(name string) bool {
	switch name {
	case "build", "vendor", "target", "testdata", "node_modules":
		return true
	}
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
}

// stale says why bin cannot stand for its sources, the files under dirs
// (relative to root) that source accepts: it is missing, or older than the
// newest of them, which it names; "" when it is not.
func stale(root, bin string, source func(rel string) bool, dirs ...string) string {
	rel := func(p string) string {
		if r, err := filepath.Rel(root, p); err == nil && !strings.HasPrefix(r, "..") {
			return filepath.ToSlash(r)
		}
		return p
	}
	fi, err := os.Stat(bin)
	if err != nil {
		return "no " + rel(bin)
	}
	var newest string
	var at time.Time
	for _, d := range dirs {
		_ = filepath.WalkDir(filepath.Join(root, d), func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if e.IsDir() {
				if p != filepath.Join(root, d) && skipDir(e.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			if !e.Type().IsRegular() || !source(rel(p)) {
				return nil
			}
			if i, err := e.Info(); err == nil && i.ModTime().After(at) {
				newest, at = rel(p), i.ModTime()
			}
			return nil
		})
	}
	if at.After(fi.ModTime()) {
		return rel(bin) + " is older than " + newest
	}
	return ""
}

// required says whether RequiredEnv or one of envs is set.
func required(envs ...string) bool {
	return slices.ContainsFunc(append([]string{RequiredEnv}, envs...), func(e string) bool { return os.Getenv(e) != "" })
}

func need(t testing.TB, build, why string, envs ...string) {
	t.Helper()
	if why == "" {
		return
	}
	if required(envs...) {
		t.Fatalf("%s (%s)", why, build)
	}
	t.Skipf("%s (%s)", why, build)
}

var made = struct {
	sync.Mutex
	err map[string]error
}{err: map[string]error{}}

// makeOnce runs make target in root once a process.
func makeOnce(root, target string) error {
	made.Lock()
	defer made.Unlock()
	err, ok := made.err[target]
	if !ok {
		err = runMake(root, target)
		made.err[target] = err
	}
	return err
}

// runMake runs make target in root holding MakeLock. make and its jobs
// inherit the locked file, so the lock holds until the last of them ends;
// they end with this process: make passes SIGTERM on to ninja, which ends
// its jobs, and waits for them.
func runMake(root, target string) error {
	lock := makeLock(root)
	if err := os.MkdirAll(filepath.Dir(lock), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	cmd := exec.Command("make", "-s", "-C", root, target)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return k == "MAKEFLAGS" || k == "MFLAGS" || k == "MAKELEVEL"
	})
	cmd.ExtraFiles = []*os.File{f}
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	if out, err := subproc.CombinedOutput(cmd); err != nil {
		return fmt.Errorf("make %s: %v\n%s", target, err, out)
	}
	return nil
}
