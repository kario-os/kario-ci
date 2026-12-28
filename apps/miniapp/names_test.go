package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// signer signs packages for a host whose data directory is data, which
// then trusts their store: each the sealing program of seal_test.go, with
// the package ID, name and permissions given.
func signer(t *testing.T, data string) func(id, name string, perms ...string) string {
	t.Helper()
	store, err := pkg.DevStore(filepath.Join(t.TempDir(), "store"), filepath.Join(data, "trust"))
	if err != nil {
		t.Fatal(err)
	}
	dev, err := pkg.DevDeveloper(filepath.Join(t.TempDir(), "developers"), "test", store)
	if err != nil {
		t.Fatal(err)
	}
	return func(id, name string, perms ...string) string {
		t.Helper()
		src := t.TempDir()
		manifest, _ := json.Marshal(map[string]string{"id": id, "version": "1.0"})
		app, _ := json.Marshal(map[string]any{"name": name, "permissions": perms})
		for file, raw := range map[string][]byte{"manifest.json": manifest, "app.json": app, "app.js": []byte(sealJS)} {
			if err := os.WriteFile(filepath.Join(src, file), raw, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		raw, err := pkg.Build(src, dev)
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(t.TempDir(), id+".mpk")
		if err := os.WriteFile(file, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		return file
	}
}

// placeOld puts the package in file among h's installed programs as the
// host did before it checked names, and returns its directory.
func placeOld(t *testing.T, h *host, file string) string {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	p, err := pkg.Open(raw, h.roots())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(h.installedDir(), p.ID)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h.installedDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := p.Extract(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

// logged is what the host logs while f runs, a line each.
func logged(f func()) []string {
	var buf bytes.Buffer
	out, flags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	func() {
		defer func() {
			log.SetOutput(out)
			log.SetFlags(flags)
		}()
		f()
	}()
	return strings.Split(buf.String(), "\n")
}

// saying is the lines that say s.
func saying(lines []string, s string) []string {
	var out []string
	for _, l := range lines {
		if strings.Contains(l, s) {
			out = append(out, l)
		}
	}
	return out
}

// To the system a mini-program is its name: it keeps grants, keys, payment
// orders and sealed data under "<host>/<name>". A package named like a
// built-in program is not installed; one installed before names were
// checked is not loaded (logged once with both, listed on the home screen)
// and opening it starts nothing, so nothing of it runs under the built-in's
// name and reaches what the built-in's identity holds.
func TestInstalledProgramCannotTakeABuiltInsName(t *testing.T) {
	t.Setenv("PHONE_LANG", "en")
	s := startHost(t)
	var h *host
	var name, held string
	s.on(func(x *host) {
		h = x
		notes := x.progByID("notes")
		name = notes.meta.Name
		held, _ = notes.meta.text()
	})
	const id = "mp.evil.notes"
	file := signer(t, h.app.DataDir)(id, name, ui.PermKeystore)
	dir := filepath.Join(h.installedDir(), id)

	var err error
	s.on(func(h *host) { _, _, err = h.install(file) })
	var taken *nameTaken
	if !errors.As(err, &taken) || taken.holder.meta.ID != "notes" {
		t.Errorf("a package named like the built-in notes: %v, want refused for notes' name", err)
	} else if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the refused package was put in place: %v", err)
	}

	placeOld(t, h, file)
	var named []string
	var home ui.Screen
	lines := logged(func() {
		s.on(func(h *host) {
			h.progs = nil
			if err := h.load(); err != nil {
				t.Error(err)
			}
			for _, p := range h.progs {
				if p.meta.Name == name {
					named = append(named, p.meta.ID)
				}
			}
			home = h.home()
		})
	})
	if !slices.Equal(named, []string{"notes"}) {
		t.Fatalf("loaded with notes' name: %v", named)
	}
	if said := saying(lines, dir); len(said) != 1 || !strings.Contains(said[0], "built-in notes") || !strings.Contains(said[0], fmt.Sprintf("%q", name)) {
		t.Errorf("logged %q, want a line naming %s, notes' name and the built-in notes", said, dir)
	}
	if want := "✗ " + id + ": same name as \"" + held + "\", not loaded"; !strings.Contains(screenText(home), want) {
		t.Errorf("home: %s, want %q", screenText(home), want)
	}
	if slices.ContainsFunc(home.Body, func(n ui.Node) bool { return n.ID == "p:"+id }) {
		t.Error("home lists the program")
	}

	s.act("home", "p:"+id, ui.ActionOpen, "")
	// Actions are handled in order: once notes opens, the one before was.
	s.open("notes")
	if pid := s.runtimePid(id); pid != 0 {
		t.Errorf("its runtime runs: %d", pid)
	}
	for _, d := range []string{"mp-run", "mp-data"} {
		if _, err := os.Stat(filepath.Join(h.app.DataDir, d, id)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s/%s: %v, want none (its runtime was started)", d, id, err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.seen {
		if m.T == ui.MsgPush && strings.HasPrefix(m.Screen.ID, "mp:"+id+":") {
			t.Errorf("it opened %s", m.Screen.ID)
		}
	}
}

// Of installed programs of one name only the first in the order of their
// directories (by package ID) loads; another is logged once with the one
// that has the name and listed on the home screen. A package whose name a
// loaded program has is not installed, nor the second of a name added at
// once though its ID sorts first; an update of the one with the name is,
// and a name is free again once its program is updated to another. Names
// compare as the system keys them, byte for byte: another case or another
// Unicode form is another name. A program without a name, which would be
// the host itself, is not loaded.
func TestOneProgramPerName(t *testing.T) {
	t.Setenv("PHONE_LANG", "en")
	data := t.TempDir()
	h := &host{app: &sdk.App{DataDir: data}}
	sign := signer(t, data)
	twin, twin2 := sign("mp.a.twin", "Twin"), sign("mp.b.twin", "Twin")
	first, second := placeOld(t, h, twin), placeOld(t, h, twin2)
	for id, name := range map[string]string{"mp.c.case": "twin", "mp.d.nfc": "caf\u00e9", "mp.e.nfd": "cafe\u0301", "mp.f.nameless": ""} {
		placeOld(t, h, sign(id, name))
	}
	lines := logged(func() {
		if err := h.load(); err != nil {
			t.Fatal(err)
		}
	})
	var installed []string
	for _, p := range h.progs {
		if p.dir != "" {
			installed = append(installed, p.meta.ID)
		}
	}
	if want := []string{"mp.a.twin", "mp.c.case", "mp.d.nfc", "mp.e.nfd"}; !slices.Equal(installed, want) {
		t.Errorf("loaded %v, want %v", installed, want)
	}
	if !slices.Contains(h.rejected, "mp.f.nameless") {
		t.Errorf("rejected %v, want the program without a name", h.rejected)
	}
	if said := saying(lines, second); len(said) != 1 || !strings.Contains(said[0], first) {
		t.Errorf("logged %q, want a line naming %s and %s", said, second, first)
	}
	if want := `✗ mp.b.twin: same name as "Twin", not loaded`; !strings.Contains(screenText(h.home()), want) {
		t.Errorf("home: %s, want %q", screenText(h.home()), want)
	}

	var taken *nameTaken
	if _, _, err := h.install(twin2); !errors.As(err, &taken) || taken.holder.meta.ID != "mp.a.twin" {
		t.Errorf("installing the second Twin: %v, want refused for mp.a.twin's name", err)
	}
	if _, _, err := h.install(twin); err != nil {
		t.Errorf("updating the Twin that loaded: %v", err)
	}

	downloads := filepath.Join(data, "downloads")
	if err := os.MkdirAll(downloads, 0o700); err != nil {
		t.Fatal(err)
	}
	for file, src := range map[string]string{"1.mpk": sign("mp.z.solo", "Solo"), "2.mpk": sign("mp.a.solo", "Solo")} {
		raw, err := os.ReadFile(src)
		if err == nil {
			err = os.WriteFile(filepath.Join(downloads, file), raw, 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if said, want := h.addDownloaded(), []string{`Added "Solo"`, `2.mpk not added: same name as "Solo"`}; !slices.Equal(said, want) {
		t.Errorf("adding two Solos: %q, want %q", said, want)
	}
	if h.progByID("mp.z.solo") == nil || h.progByID("mp.a.solo") != nil {
		t.Errorf("loaded mp.z.solo %v, mp.a.solo %v; want the first added only", h.progByID("mp.z.solo") != nil, h.progByID("mp.a.solo") != nil)
	}
	if _, err := os.Stat(filepath.Join(h.installedDir(), "mp.a.solo")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the refused Solo was put in place: %v", err)
	}

	if _, _, err := h.install(sign("mp.z.solo", "Renamed")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.install(sign("mp.y.solo", "Solo")); err != nil {
		t.Errorf("Solo once its program has another name: %v", err)
	}
}
