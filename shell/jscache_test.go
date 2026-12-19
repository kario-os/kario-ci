package shell

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/jsrt"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/subproc/subproctest"
	"github.com/kario-os/kario/tools/prebuilt"
)

// jsrtBin is kario-jsrt as make jsrt builds it, or $KARIO_JSRT
// (prebuilt.JSRT).
func jsrtBin(t *testing.T) string {
	t.Helper()
	return prebuilt.JSRT(t)
}

// waitBuilt waits until n compiles have finished and their bytecode is
// written. The product does not promise when (the app runs from its
// source meanwhile), and on a loaded machine a compile's start, its end
// posted to the loop and the loop itself can each take seconds.
func waitBuilt(t *testing.T, c *Core, n int) {
	t.Helper()
	var slowest time.Duration
	for end := time.Now().Add(raceScale * time.Minute); ; time.Sleep(20 * time.Millisecond) {
		var built int
		var engine string
		var probed bool
		var building []string
		t0 := time.Now()
		_ = c.onLoop(func() error {
			built, engine, probed = c.jsc.built, c.jsc.engine, c.jsc.probed
			building = slices.Sorted(maps.Keys(c.jsc.building))
			return nil
		})
		slowest = max(slowest, time.Since(t0))
		if built >= n && c.jsc.w.flush(time.Until(end)) {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("%d compiles finished in a minute, want %d (engine %q, probed %v; under way: %v; the loop answered within %s)",
				built, n, engine, probed, building, slowest.Round(time.Millisecond))
		}
	}
}

// A store TypeScript app is precompiled after installation into the
// system's cache and starts from that bytecode; a cache changed, compiled
// from another version or by another engine, or not the system's file is
// ignored and built again; an update replaces it, an uninstall removes it.
func TestJSCache(t *testing.T) {
	if !alone(t) {
		return
	}
	bin := t.TempDir()
	if err := os.Symlink(jsrtBin(t), filepath.Join(bin, jsrt.Program)); err != nil {
		t.Fatal(err)
	}
	c := loopCore(t, bin)
	src, err := os.ReadFile(filepath.Join("..", "jsrt", "testdata", "app", "main.js"))
	if err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(t.TempDir(), "devstore")
	files := func(version, main string) map[string]string {
		return map[string]string{
			"manifest.json": `{"id": "com.example.jsc", "name": "JSC", "runtime": "js", "version": "` + version + `"}`,
			"main.js":       main,
		}
	}
	install := func(raw []byte) {
		t.Helper()
		var p *pkg.Package
		if err := c.onLoop(func() error {
			var err error
			p, err = pkg.Open(raw, c.storeRoots())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := installVia(c, p); err != nil {
			t.Fatal(err)
		}
	}
	check := func() (string, error) {
		var path string
		err := c.onLoop(func() error {
			var err error
			path, err = c.checkJSCache(c.appByID("com.example.jsc"))
			return err
		})
		return path, err
	}
	raw, key := devPackage(t, store, files("1.0", string(src)))
	_ = c.onLoop(func() error {
		c.settings.DeveloperMode = true
		_, err := c.devTrust(key)
		return err
	})
	install(raw)
	waitBuilt(t, c, 1)
	path, err := check()
	if err != nil {
		t.Fatalf("no bytecode after installation: %v", err)
	}
	if !strings.HasPrefix(path, filepath.Join(c.cfg.StateDir, jsCacheDir)) {
		t.Fatalf("bytecode at %s, outside the system's cache", path)
	}
	good, _ := os.ReadFile(path)
	if !bytes.HasPrefix(good, []byte("KJSC")) {
		t.Fatal("not bytecode")
	}
	st, _ := os.Stat(filepath.Dir(path))
	if st.Mode().Perm() != 0o711 {
		t.Fatalf("cache directory %v", st.Mode().Perm())
	}

	// It is what the app starts with: started once (and verified), its
	// source broken, it still shows its page.
	var args []string
	_ = c.onLoop(func() error {
		a := c.appByID("com.example.jsc")
		cmd, err := c.appCommand(a, t.TempDir())
		if err == nil {
			args = cmd.Args
		}
		c.Launch(a, "")
		return err
	})
	if !slices.Contains(args, jsrt.BytecodeFlag) || !slices.Contains(args, path) {
		t.Fatalf("starts as %v", args)
	}
	waitPage := func() {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			var shown bool
			_ = c.onLoop(func() error { a := c.appByID("com.example.jsc"); shown = a.ready && len(a.stack) > 0; return nil })
			if shown {
				return
			}
			if time.Now().After(end) {
				log, _ := os.ReadFile(filepath.Join(c.cfg.RunDir, "com.example.jsc.log"))
				t.Fatalf("no page; log:\n%s", log)
			}
		}
	}
	waitPage()
	_ = c.onLoop(func() error { c.kill(c.appByID("com.example.jsc")); return nil })
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		var running bool
		_ = c.onLoop(func() error { running = c.appByID("com.example.jsc").running; return nil })
		if !running {
			break
		}
	}
	mainPath := filepath.Join(c.packagesDir(), "com.example.jsc", "main.js")
	_ = os.WriteFile(mainPath, []byte("this is not JavaScript ("), 0o644)
	_ = c.onLoop(func() error { c.Launch(c.appByID("com.example.jsc"), ""); return nil })
	waitPage()
	_ = os.WriteFile(mainPath, src, 0o644)

	built := 1
	for _, bad := range []struct {
		name  string
		spoil func()
		why   string
	}{
		{"a changed byte", func() {
			b := bytes.Clone(good)
			b[len(b)/2] ^= 1
			_ = os.WriteFile(path, b, 0o644)
		}, "changed since it was compiled"},
		{"another version's", func() {
			recPath := filepath.Join(filepath.Dir(path), jsCacheRecord)
			raw, _ := os.ReadFile(recPath)
			var rec jsCacheRec
			_ = json.Unmarshal(raw, &rec)
			rec.Source = strings.Repeat("0", 64)
			raw, _ = json.Marshal(rec)
			_ = os.WriteFile(recPath, raw, 0o644)
		}, "another version"},
		{"without every statement's position", func() {
			recPath := filepath.Join(filepath.Dir(path), jsCacheRecord)
			raw, _ := os.ReadFile(recPath)
			var rec jsCacheRec
			_ = json.Unmarshal(raw, &rec)
			rec.Positions = false
			raw, _ = json.Marshal(rec)
			_ = os.WriteFile(recPath, raw, 0o644)
		}, "every statement's position"},
		{"writable by others", func() { _ = os.Chmod(path, 0o666) }, "only the system writes"},
		{"a link", func() {
			other := filepath.Join(t.TempDir(), "x.jsc")
			_ = os.WriteFile(other, good, 0o644)
			_ = os.Remove(path)
			_ = os.Symlink(other, path)
		}, "only the system writes"},
	} {
		bad.spoil()
		if _, err := check(); err == nil || !strings.Contains(err.Error(), bad.why) {
			t.Fatalf("%s: %v, want %q", bad.name, err, bad.why)
		}
		var args []string
		_ = c.onLoop(func() error { args, _ = c.withBytecode(c.appByID("com.example.jsc"), nil); return nil })
		if len(args) != 0 {
			t.Fatalf("%s: starts with %v", bad.name, args)
		}
		built++
		waitBuilt(t, c, built)
		if _, err := check(); err != nil {
			t.Fatalf("%s: not built again: %v", bad.name, err)
		}
		if again, _ := os.ReadFile(path); !bytes.Equal(again, good) {
			t.Fatalf("%s: built again differently", bad.name)
		}
	}
	_ = c.onLoop(func() error {
		c.jsc.engine = "kario-jsrt (QuickJS-ng 0.0.1)"
		defer func() { c.jsc.engine = ""; c.jsc.probed = false }()
		if _, err := c.checkJSCache(c.appByID("com.example.jsc")); err == nil || !strings.Contains(err.Error(), "compiled by") {
			t.Errorf("another engine's bytecode: %v", err)
		}
		return nil
	})

	recOf := func() jsCacheRec {
		raw, _ := os.ReadFile(filepath.Join(c.jsCachePath("com.example.jsc"), jsCacheRecord))
		var rec jsCacheRec
		_ = json.Unmarshal(raw, &rec)
		return rec
	}
	before := recOf()
	raw, _ = devPackage(t, store, files("1.1", string(src)+"\n// 1.1\n"))
	install(raw)
	// The update drops the old bytecode at once and compiles the new
	// version in the background, which may already have finished.
	if _, err := check(); err == nil && recOf().Source == before.Source {
		t.Fatal("the old version's bytecode outlived the update")
	}
	built++
	waitBuilt(t, c, built)
	if _, err := check(); err != nil {
		t.Fatalf("no bytecode after the update: %v", err)
	}
	if after := recOf(); after.Source == before.Source {
		t.Fatal("the update's bytecode has the old module's digest")
	}

	removeVia(c, "com.example.jsc")
	c.jsc.w.flush(time.Minute)
	if _, err := os.Stat(c.jsCachePath("com.example.jsc")); !os.IsNotExist(err) {
		t.Fatalf("bytecode left after uninstalling: %v", err)
	}
}

// The loop does not wait for the flash to store a compile's bytecode, and
// an uninstall's removal, queued behind that store, still leaves nothing.
// Before, the loop wrote both files (four fsyncs) as the compile ended,
// about when the user opens the app just installed.
func TestJSCacheIsStoredOffTheLoop(t *testing.T) {
	const id = "com.example.jsc"
	dir, main := t.TempDir(), []byte("export {};\n")
	sum := sha256.Sum256(main)
	src := hex.EncodeToString(sum[:])
	sig, _ := json.Marshal(pkg.Signature{Files: []pkg.File{{Path: jsrt.DefaultMain, SHA256: src}}})
	if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(pkg.SigPath)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, pkg.SigPath), sig, 0o644); err != nil {
		t.Fatal(err)
	}
	a := &App{M: &Manifest{ID: id, Runtime: jsrt.Runtime, installed: true, dir: dir}}
	c := &Core{log: log.New(io.Discard, "", 0), cfg: Config{StateDir: t.TempDir()}, apps: []*App{a}}
	c.jsc.engine, c.jsc.probed = "kario-jsrt (test)", true
	held := make(chan struct{})
	release := sync.OnceFunc(func() { close(held) })
	saved := writeJSCache
	writeJSCache = func(dir string, bc, rec []byte) error {
		<-held
		return saved(dir, bc, rec)
	}
	t.Cleanup(func() {
		release()
		c.jsc.w.flush(time.Minute)
		writeJSCache = saved
	})
	store := func() {
		c.storeJSCache(id, dir, src, c.jsc.engine, attachable(a), []byte("KJSC bytecode"), time.Millisecond, nil)
	}
	stored := make(chan struct{})
	go func() {
		store()
		close(stored)
	}()
	select {
	case <-stored:
	case <-time.After(10 * time.Second):
		release()
		<-stored
		t.Fatal("the loop waited for the bytecode's write")
	}
	c.dropJSCache(id)
	release()
	if !c.jsc.w.flush(time.Minute) {
		t.Fatal("the writes did not end")
	}
	if _, err := os.Stat(c.jsCachePath(id)); !os.IsNotExist(err) {
		t.Fatalf("the bytecode outlived its removal: %v", err)
	}
	store()
	c.jsc.w.flush(time.Minute)
	if _, err := c.checkJSCache(a); err != nil {
		t.Fatalf("not stored: %v", err)
	}
	if !slices.ContainsFunc(c.stopWriters(), func(w stateWriter) bool { return w.name == "bytecode" }) {
		t.Fatal("Shutdown does not wait for the bytecode's writes")
	}
}

// The compiler ends with the Shell however the Shell ends: unconfined (no
// phone-sandbox beside the runtime, as in the end-to-end tests) it had no
// parent-death signal, and a part of the scenario killed while it compiled
// an installed app left it running from the part's prefix.
func TestCompilerDiesWithTheShell(t *testing.T) {
	if subproctest.Child(t) {
		bin := os.Getenv("STANDIN_DIR")
		runtime := "#!/bin/sh\ncase \"$1\" in --version) echo 'kario-jsrt (stand-in)'; exit 0;; esac\n" + strings.TrimPrefix(subproctest.StandInHere(), "#!/bin/sh\n")
		if err := os.WriteFile(filepath.Join(bin, jsrt.Program), []byte(runtime), 0o755); err != nil {
			t.Fatal(err)
		}
		c := loopCore(t, bin)
		src, err := os.ReadFile(filepath.Join("..", "jsrt", "testdata", "app", "main.js"))
		if err != nil {
			t.Fatal(err)
		}
		raw, key := devPackage(t, filepath.Join(t.TempDir(), "devstore"), map[string]string{
			"manifest.json": `{"id": "com.example.jsc", "name": "JSC", "runtime": "js", "version": "1.0"}`,
			"main.js":       string(src),
		})
		var p *pkg.Package
		if err := c.onLoop(func() error {
			c.settings.DeveloperMode = true
			if _, err := c.devTrust(key); err != nil {
				return err
			}
			var err error
			p, err = pkg.Open(raw, c.storeRoots())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := installVia(c, p); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		return
	}
	t.Parallel()
	if pid := subproctest.Survivor(t, "STANDIN_DIR="+t.TempDir()); pid != 0 {
		t.Fatalf("the compiler (pid %d) outlived the Shell", pid)
	}
}
