package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kario-os/kario/adscan"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/sdk"
)

// No third-party advertising or tracking in a mini-program
// (33-app-guidelines.md §4): a package whose code reaches an ad server is
// not added, the evidence logged; one installed before is not loaded, and
// the home screen says why.
func TestProgramWithAds(t *testing.T) {
	t.Setenv("PHONE_LANG", "en")
	data := t.TempDir()
	h := &host{app: &sdk.App{DataDir: data}}
	store, err := pkg.DevStore(filepath.Join(t.TempDir(), "store"), filepath.Join(data, "trust"))
	if err != nil {
		t.Fatal(err)
	}
	dev, err := pkg.DevDeveloper(filepath.Join(t.TempDir(), "developers"), "test", store)
	if err != nil {
		t.Fatal(err)
	}
	sign := func(id, name, js string) string {
		t.Helper()
		src := t.TempDir()
		manifest, _ := json.Marshal(map[string]string{"id": id, "version": "1.0"})
		app, _ := json.Marshal(map[string]any{"name": name})
		for file, raw := range map[string][]byte{"manifest.json": manifest, "app.json": app, "app.js": []byte(js)} {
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
	ads := sign("mp.a.ads", "Ads", sealJS+"\nfetch(\"https://pos.baidu.com/x\");\n")
	clean := sign("mp.b.clean", "Clean", sealJS)

	var refused *adscan.Error
	if _, _, err := h.install(ads); !errors.As(err, &refused) || refused.Findings[0].File != "app.js" || refused.Findings[0].Match != "pos.baidu.com" {
		t.Fatalf("install: %v", err)
	}
	downloads := filepath.Join(data, "downloads")
	_ = os.MkdirAll(downloads, 0o700)
	for file, src := range map[string]string{"1.mpk": ads, "2.mpk": clean} {
		raw, _ := os.ReadFile(src)
		if err := os.WriteFile(filepath.Join(downloads, file), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var said []string
	lines := logged(func() { said = h.addDownloaded() })
	if len(said) != 2 || !strings.HasPrefix(said[0], "1.mpk not added: it carries advertising or tracking (") || !strings.Contains(said[0], "Baidu Union") ||
		said[1] != `Added "Clean"` {
		t.Fatalf("added: %q", said)
	}
	if l := saying(lines, "1.mpk: found third-party advertising or tracking"); len(l) != 1 || !strings.Contains(l[0], "app.js:") ||
		!strings.Contains(l[0], "pos.baidu.com [ads: ") || !strings.Contains(l[0], "§4") {
		t.Fatalf("logged: %q", lines)
	}
	if _, err := os.Stat(filepath.Join(h.installedDir(), "mp.a.ads")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the refused program was put in place: %v", err)
	}

	placeOld(t, h, ads)
	h.progs = nil
	lines = logged(func() {
		if err := h.load(); err != nil {
			t.Fatal(err)
		}
	})
	if h.progByID("mp.a.ads") != nil || h.progByID("mp.b.clean") == nil || len(h.ads) != 1 || h.ads[0] != "mp.a.ads" || len(h.rejected) != 0 {
		t.Fatalf("loaded: ads %v, rejected %v", h.ads, h.rejected)
	}
	if l := saying(lines, "mini-program mp.a.ads not loaded: found third-party advertising or tracking"); len(l) != 1 {
		t.Fatalf("logged: %q", lines)
	}
	if want := "✗ mp.a.ads: carries advertising or tracking, not loaded"; !strings.Contains(screenText(h.home()), want) {
		t.Fatalf("home: %s", screenText(h.home()))
	}
}

// What is compressed in a mini-program is scanned too: an ad server in a
// zip's script is advertising; a zip bomb, or a zip that cannot be opened,
// is a program the scan cannot look into, which fails verification, the
// log saying why.
func TestProgramWithArchives(t *testing.T) {
	t.Setenv("PHONE_LANG", "en")
	data := t.TempDir()
	h := &host{app: &sdk.App{DataDir: data}}
	store, err := pkg.DevStore(filepath.Join(t.TempDir(), "store"), filepath.Join(data, "trust"))
	if err != nil {
		t.Fatal(err)
	}
	dev, err := pkg.DevDeveloper(filepath.Join(t.TempDir(), "developers"), "test", store)
	if err != nil {
		t.Fatal(err)
	}
	sign := func(id, file, member string, body []byte) string {
		t.Helper()
		var z bytes.Buffer
		zw := zip.NewWriter(&z)
		w, _ := zw.Create(member)
		_, _ = w.Write(body)
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		src := t.TempDir()
		manifest, _ := json.Marshal(map[string]string{"id": id, "version": "1.0"})
		app, _ := json.Marshal(map[string]any{"name": id})
		for name, raw := range map[string][]byte{"manifest.json": manifest, "app.json": app, "app.js": []byte(sealJS), file: z.Bytes()} {
			if err := os.WriteFile(filepath.Join(src, name), raw, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		raw, err := pkg.Build(src, dev)
		if err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(t.TempDir(), id+".mpk")
		if err := os.WriteFile(out, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		return out
	}
	ads := sign("mp.c.zipads", "lib.zip", "lib/track.js", []byte("fetch(\"https://pos.baidu.com/x\");\n"))
	bomb := sign("mp.d.bomb", "data.zip", "zeros", make([]byte, 4<<20))
	broken := sign("mp.e.broken", "lib.zip", "inner.zip", []byte("PK\x03\x04 and then no zip"))

	var refused *adscan.Error
	if _, _, err := h.install(ads); !errors.As(err, &refused) || refused.Unscanned() || refused.Findings[0].File != "lib.zip!lib/track.js" || refused.Findings[0].Line != 1 {
		t.Fatalf("install: %v", err)
	}
	downloads := filepath.Join(data, "downloads")
	_ = os.MkdirAll(downloads, 0o700)
	for file, src := range map[string]string{"1.mpk": ads, "2.mpk": bomb, "3.mpk": broken} {
		raw, _ := os.ReadFile(src)
		if err := os.WriteFile(filepath.Join(downloads, file), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var said []string
	lines := logged(func() { said = h.addDownloaded() })
	if len(said) != 3 || !strings.HasPrefix(said[0], "1.mpk not added: it carries advertising or tracking (") || !strings.Contains(said[0], "Baidu Union") ||
		said[1] != "2.mpk failed verification" || said[2] != "3.mpk failed verification" {
		t.Fatalf("added: %q", said)
	}
	if l := saying(lines, "2.mpk: it has compressed data the scan"); len(l) != 1 || !strings.Contains(l[0], "data.zip!zeros: cannot be scanned: it unpacks to more than 100 times its size") {
		t.Fatalf("logged: %q", lines)
	}
	if l := saying(lines, "3.mpk: it has compressed data the scan"); len(l) != 1 ||
		!strings.Contains(l[0], "lib.zip!inner.zip: cannot be scanned: it looks like zip but cannot be opened: zip: not a valid zip file") {
		t.Fatalf("logged: %q", lines)
	}

	placeOld(t, h, bomb)
	h.progs = nil
	lines = logged(func() {
		if err := h.load(); err != nil {
			t.Fatal(err)
		}
	})
	if h.progByID("mp.d.bomb") != nil || len(h.ads) != 0 || len(h.rejected) != 1 || h.rejected[0] != "mp.d.bomb" {
		t.Fatalf("loaded: ads %v, rejected %v", h.ads, h.rejected)
	}
	if l := saying(lines, "mini-program mp.d.bomb not loaded: it has compressed data"); len(l) != 1 {
		t.Fatalf("logged: %q", lines)
	}
	if want := "✗ mp.d.bomb: files failed verification, not loaded"; !strings.Contains(screenText(h.home()), want) {
		t.Fatalf("home: %s", screenText(h.home()))
	}
}
