package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// downloadCounter signs the sample counter (mp.example.counter, "Counter"
// in English) for a host whose data directory is data, which then trusts
// its store, and puts it in the host's downloads.
func downloadCounter(t *testing.T, data string) string {
	t.Helper()
	store, err := pkg.DevStore(filepath.Join(t.TempDir(), "store"), filepath.Join(data, "trust"))
	if err != nil {
		t.Fatal(err)
	}
	dev, err := pkg.DevDeveloper(filepath.Join(t.TempDir(), "developers"), "test", store)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := pkg.Build(counterDir, dev)
	if err != nil {
		t.Fatal(err)
	}
	downloads := filepath.Join(data, "downloads")
	if err := os.MkdirAll(downloads, 0o700); err != nil {
		t.Fatal(err)
	}
	mpk := filepath.Join(downloads, "counter.mpk")
	if err := os.WriteFile(mpk, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return mpk
}

func listed(sc ui.Screen, id string) bool {
	return slices.ContainsFunc(sc.Body, func(n ui.Node) bool { return n.ID == "p:"+id })
}

// An installed mini-program is deleted from its row, as WeChat deletes
// one: a Delete action the Shell confirms first, on installed programs
// alone. The host ends its runtime and asks the system, as the program, to
// forget what it keeps under the program's name (origin.forget: its grants,
// the files handed to it, its keys); only once the system has, the
// program's storage, its runtime's files and its files go, its row with
// them, and added again it starts from nothing. Refused, it is listed again
// with all it had; while the system forgets, it is not installed or loaded
// again. Before, an installed program could not be deleted.
func TestDeleteInstalledProgram(t *testing.T) {
	t.Setenv("PHONE_LANG", "en")
	s := startHost(t)
	var h *host
	s.on(func(x *host) { h = x })
	data := h.app.DataDir
	mpk := downloadCounter(t, data)
	const id, name = "mp.example.counter", "\u8ba1\u6570\u5668"
	s.on(func(h *host) {
		h.addDownloaded()
		h.app.Update(h.home())
	})
	page := s.open(id)
	s.act(page.ID, "", "inc", "")
	s.page("Clicked 1 times")
	store, run, files := filepath.Join(data, "mp-data", id), filepath.Join(data, "mp-run", id), filepath.Join(data, "mp", id)
	stored(t, store, `"n"`)
	pid := s.runtimePid(id)
	s.act(page.ID, "", "mp.exit", "")
	s.waitDepth(1)

	var home ui.Screen
	s.on(func(h *host) { home = h.home() })
	deletes := map[string]ui.Action{}
	for _, n := range home.Body {
		for _, a := range n.Actions {
			if a.ID == "delete" {
				deletes[n.ID] = a
			}
		}
	}
	want := ui.Action{ID: "delete", Label: "Delete", Key: "d", Group: ui.GroupDanger,
		Confirm: `Delete "Counter"? Its data and permissions on this phone are deleted with it.`}
	if a, ok := deletes["p:"+id]; !ok || a != want || len(deletes) != 1 {
		t.Fatalf("delete actions %+v, want %+v on p:%s alone", deletes, want, id)
	}

	s.act("home", "p:"+id, "delete", "")
	req := s.req(ui.CapOriginForget)
	if req.Origin != name {
		t.Errorf("origin.forget as %q, want as the program, %q", req.Origin, name)
	}
	gone(t, pid)
	if listed(s.top(), id) {
		t.Error("listed while the system forgets it")
	}
	s.reply(req.Req, nil, "the system is busy")
	s.toast(`"Counter" not deleted: the system is busy`)
	if !listed(s.top(), id) {
		t.Errorf("refused, not listed again: %s", screenText(s.top()))
	}
	for _, d := range []string{store, files} {
		if _, err := os.Stat(d); err != nil {
			t.Errorf("refused, %s: %v", d, err)
		}
	}

	s.act("home", "p:"+id, "delete", "")
	req = s.req(ui.CapOriginForget)
	s.on(func(h *host) {
		if _, _, err := h.install(mpk); err == nil {
			t.Error("installed again while the system forgets it")
		}
		h.reload(nil)
		if h.progByID(id) != nil {
			t.Error("loaded again while the system forgets it")
		}
	})
	s.reply(req.Req, map[string]bool{"forgotten": true}, "")
	s.toast(`Deleted "Counter"`)
	if listed(s.top(), id) {
		t.Errorf("deleted, still listed: %s", screenText(s.top()))
	}
	for _, d := range []string{store, run, files} {
		if _, err := os.Stat(d); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("deleted, %s: %v, want gone", d, err)
		}
	}
	if left, _ := os.ReadDir(filepath.Join(data, "mp-gone")); len(left) != 0 {
		t.Errorf("left in mp-gone: %v", left)
	}
	s.on(func(h *host) {
		h.progs = nil
		if err := h.load(); err != nil {
			t.Error(err)
		}
		if h.progByID(id) != nil {
			t.Error("deleted, loaded at the next start")
		}
		h.addDownloaded()
	})
	if page := s.open(id); !strings.Contains(screenText(page), "Clicked 0 times") {
		t.Errorf("added again: %s, want it from nothing", screenText(page))
	}
}

// cutRemove deletes p's storage and files, the power going after the n-th
// step (removeStep; 0: never). It returns the steps taken.
func cutRemove(t *testing.T, h *host, p *program, n int) (steps []string) {
	t.Helper()
	saved := removeStep
	defer func() { removeStep = saved }()
	removeStep = func(step string) {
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
	if err := h.removeFiles(p); err != nil {
		t.Fatal(err)
	}
	return steps
}

// A delete cut short by a power cut after any of its steps leaves the
// program whole, its storage gone or not, or gone; whatever was moved
// aside is removed at the next start.
func TestDeleteCutShortLeavesProgramWholeOrGone(t *testing.T) {
	data := t.TempDir()
	mpk := downloadCounter(t, data)
	h := &host{app: &sdk.App{DataDir: data}}
	const id = "mp.example.counter"
	store := filepath.Join(data, "mp-data", id)
	installed := func() *program {
		t.Helper()
		h.progs = nil
		h.loadInstalled()
		if len(h.rejected) != 0 {
			t.Fatalf("rejected %v", h.rejected)
		}
		if left, _ := os.ReadDir(h.goneDir()); len(left) != 0 {
			t.Fatalf("left in mp-gone: %v", left)
		}
		return h.progByID(id)
	}
	place := func() *program {
		t.Helper()
		if _, _, err := h.install(mpk); err != nil {
			t.Fatal(err)
		}
		for _, d := range []string{store, filepath.Join(data, "mp-run", id)} {
			err := os.MkdirAll(d, 0o700)
			if err == nil {
				err = os.WriteFile(filepath.Join(d, "x"), []byte("x"), 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		p := installed()
		if p == nil {
			t.Fatal("not installed")
		}
		return p
	}

	all := cutRemove(t, h, place(), 0)
	if p := installed(); p != nil {
		t.Fatalf("loaded after its delete (steps %v)", all)
	}
	moved := slices.Index(all, "files moved")
	if moved < 0 {
		t.Fatalf("steps %v", all)
	}
	for n := 1; n <= len(all); n++ {
		cutRemove(t, h, place(), n)
		p := installed()
		if (p != nil) != (n <= moved) {
			t.Errorf("delete cut after %q: loaded %v", all[n-1], p != nil)
		}
		if _, err := os.Stat(store); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("delete cut after %q: its storage %v, want gone", all[n-1], err)
		}
	}
}
