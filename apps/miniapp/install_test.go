package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/sdk"
)

// powerCut stops an install as the power going would.
type powerCut struct{}

// cutInstall installs file, the power going after the install's n-th step
// (installStep; 0: never): nothing after it runs, not even an error's
// cleanup. It returns the steps taken.
func cutInstall(t *testing.T, h *host, file string, n int) (steps []string) {
	t.Helper()
	saved := installStep
	defer func() { installStep = saved }()
	installStep = func(step string) {
		steps = append(steps, step)
		if len(steps) == n {
			panic(powerCut{})
		}
	}
	defer func() {
		if r := recover(); r != nil && r != (powerCut{}) {
			panic(r)
		}
	}()
	if _, _, err := h.install(file); err != nil {
		t.Fatal(err)
	}
	return steps
}

// An update of a signed mini-program cut short by a power cut after any of
// its steps leaves one version whole at the next start, the old one until
// the new one is in place; a first install cut short leaves nothing or the
// program. Before, the old version was removed before the new one was
// renamed in (a cut between them lost the program) and nothing was synced.
func TestInstallCutShortLeavesAVersionWhole(t *testing.T) {
	data := t.TempDir()
	store, err := pkg.DevStore(filepath.Join(t.TempDir(), "store"), filepath.Join(data, "trust"))
	if err != nil {
		t.Fatal(err)
	}
	dev, err := pkg.DevDeveloper(filepath.Join(t.TempDir(), "developers"), "test", store)
	if err != nil {
		t.Fatal(err)
	}
	build := func(version string) string {
		src := t.TempDir()
		_ = os.CopyFS(src, os.DirFS(counterDir))
		manifest, _ := json.Marshal(map[string]string{"id": "mp.example.counter", "version": version})
		if err := os.WriteFile(filepath.Join(src, "manifest.json"), manifest, 0o644); err != nil {
			t.Fatal(err)
		}
		raw, err := pkg.Build(src, dev)
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(t.TempDir(), version+".mpk")
		if err := os.WriteFile(file, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		return file
	}
	v1, v2 := build("1.0"), build("2.0")
	h := &host{app: &sdk.App{DataDir: data}}
	var synced []string
	savedSync := syncTree
	t.Cleanup(func() { syncTree = savedSync })
	syncTree = func(dir string) error {
		synced = append(synced, dir)
		return savedSync(dir)
	}
	installed := func() string {
		t.Helper()
		h.progs = nil
		h.loadInstalled()
		if len(h.rejected) != 0 || len(h.progs) > 1 {
			t.Fatalf("rejected %v, loaded %d", h.rejected, len(h.progs))
		}
		for _, d := range []string{"mp-new", "mp-old"} {
			if ents, _ := os.ReadDir(filepath.Join(data, d)); len(ents) != 0 {
				t.Fatalf("left in %s: %v", d, ents)
			}
		}
		if len(h.progs) == 0 {
			return ""
		}
		raw, _ := os.ReadFile(filepath.Join(h.installedDir(), "mp.example.counter", "manifest.json"))
		var m struct{ Version string }
		_ = json.Unmarshal(raw, &m)
		return m.Version
	}

	all := cutInstall(t, h, v1, 0)
	if got := installed(); got != "1.0" {
		t.Fatalf("installed: %q", got)
	}
	inPlace := slices.Index(all, "in place")
	if inPlace < 0 {
		t.Fatalf("steps %v", all)
	}
	if want := filepath.Join(data, "mp-new", "mp.example.counter"); !slices.Contains(synced, want) || !slices.Contains(all[:inPlace], "synced") {
		t.Errorf("synced %v (want %s), steps %v", synced, want, all)
	}
	for n := 1; n <= len(all); n++ {
		cutInstall(t, h, v1, 0)
		cutInstall(t, h, v2, n)
		want := "1.0"
		if n > inPlace {
			want = "2.0"
		}
		if got := installed(); got != want {
			t.Errorf("update cut after %q: version %q, want %q", all[n-1], got, want)
		}
	}

	for n := 1; n <= len(all); n++ {
		_ = os.RemoveAll(h.installedDir())
		cutInstall(t, h, v2, n)
		if got := installed(); got != "" && got != "2.0" {
			t.Errorf("first install cut after %q: version %q", all[n-1], got)
		}
		if got := installed(); got != "" && n <= inPlace {
			t.Errorf("first install cut after %q, before it was in place: loaded", all[n-1])
		}
	}
}
