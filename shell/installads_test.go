package shell

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/adscan"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/ui"
)

// The scan for advertising and tracking runs off the loop, among the
// package operations (pkgOps): with the scan held the loop goes on and no
// dialog shows; once it is done the dialog comes, saying what it found.
func TestInstallScansOffTheLoop(t *testing.T) {
	r := newSideloader(t)
	held, release := make(chan struct{}), make(chan struct{})
	saved := scanAds
	scanAds = func(files map[string][]byte) []adscan.Finding {
		close(held)
		<-release
		return saved(files)
	}
	free := sync.OnceFunc(func() { close(release) })
	t.Cleanup(func() {
		free()
		r.c.pkgs.w.flush(raceScale * time.Minute)
		scanAds = saved
	})

	r.ask("1.0", adServerJS, false)
	select {
	case <-held:
	case <-time.After(raceScale * time.Minute):
		t.Fatal("the package was not scanned")
	}
	loopTurns(t, r.c, "the scan")
	if o := r.shown(); o != nil {
		t.Fatalf("the dialog came before the scan was done:\n%s", o.text)
	}
	free()
	o := r.dialog("the dialog once the scan is done")
	if want := tr.T("Carries third-party advertising or tracking: %s", adServerEntry(t)); !strings.HasSuffix(o.text, "\n"+want) {
		t.Errorf("the dialog:\n%s\nwant it to end in %q", o.text, want)
	}
	r.press(o, KeyEsc)
	if err := r.answer("cancelling"); err == nil || err.Error() != ui.ErrCancelled || r.version() != "" {
		t.Fatalf("cancelling: %v, installed %q", err, r.version())
	}
}

// A scan before the install dialog that takes a while is said once
// adScanNote has gone by, and stays said until the dialog comes, which
// takes its place; a quick one says nothing. Before, nothing showed for as
// long as the scan took: seconds for a big package on a little core.
func TestInstallSaysItIsChecking(t *testing.T) {
	r := newSideloader(t)
	checking := tr.T("Checking the app…")
	var noted []time.Time
	_ = r.c.onLoop(func() error {
		r.c.onToast = func(s string) {
			if s == checking {
				noted = append(noted, time.Now())
			}
		}
		return nil
	})
	notes := func() []time.Time {
		var n []time.Time
		_ = r.c.onLoop(func() error { n = slices.Clone(noted); return nil })
		return n
	}
	noteUp := func() bool {
		up := false
		_ = r.c.onLoop(func() error { up = r.c.toast != nil && r.c.toast.body == checking; return nil })
		return up
	}

	asked := time.Now()
	r.ask("1.0", "", false)
	o := r.dialog("the dialog after a quick scan")
	if took := time.Since(asked); took < adScanNote && len(notes()) > 0 {
		t.Errorf("a scan done within %v said %q", took, checking)
	}
	r.press(o, KeyEsc)
	if err := r.answer("cancelling 1.0"); err == nil || err.Error() != ui.ErrCancelled {
		t.Fatalf("cancelling 1.0: %v", err)
	}

	held, release := make(chan struct{}), make(chan struct{})
	saved := scanAds
	scanAds = func(files map[string][]byte) []adscan.Finding {
		close(held)
		<-release
		return saved(files)
	}
	free := sync.OnceFunc(func() { close(release) })
	t.Cleanup(func() {
		free()
		r.c.pkgs.w.flush(raceScale * time.Minute)
		scanAds = saved
	})
	_ = r.c.onLoop(func() error { noted = nil; return nil })
	asked = time.Now()
	r.ask("2.0", adServerJS, false)
	select {
	case <-held:
	case <-time.After(raceScale * time.Minute):
		t.Fatal("the package was not scanned")
	}
	until(t, r.c, "note while the scan is held", func() bool { return r.c.toast != nil && r.c.toast.body == checking })
	switch n := notes(); {
	case len(n) != 1:
		t.Fatalf("the note came %d times", len(n))
	case n[0].Sub(asked) < adScanNote:
		t.Fatalf("the note came %v after the ask, before %v", n[0].Sub(asked), adScanNote)
	}
	if o := r.shown(); o != nil {
		t.Fatalf("the dialog came before the scan was done:\n%s", o.text)
	}
	_ = r.c.onLoop(func() error { r.c.toastEnds(time.Now().Add(time.Minute)); return nil })
	if !noteUp() {
		t.Fatal("the note went before the scan was done")
	}
	free()
	o = r.dialog("the dialog once the scan is done")
	if noteUp() {
		t.Errorf("the note stayed with the dialog:\n%s", o.text)
	}
	r.press(o, KeyEsc)
	if err := r.answer("cancelling 2.0"); err == nil || err.Error() != ui.ErrCancelled || r.version() != "" {
		t.Fatalf("cancelling 2.0: %v, installed %q", err, r.version())
	}
	if n := notes(); len(n) != 1 {
		t.Errorf("the note came %d times", len(n))
	}
}

// The script's pkg-build ads signs a sample as an app of its own (its ID
// ends in .ads) with one more file reaching a listed advertising server,
// the sample's program still executable; the sample stays as it was.
func TestPkgBuildAdsStep(t *testing.T) {
	c := loopCore(t, t.TempDir())
	src := c.exampleDir("notes")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(src, "manifest.json"), []byte(`{"id": "com.example.notes", "name": "Notes", "exec": "phone-app-notes"}`), 0o644)
	_ = os.WriteFile(filepath.Join(src, "phone-app-notes"), []byte("#!/bin/sh\n"), 0o755)
	r := &Runner{C: c, Out: io.Discard}
	open := func(file string) *pkg.Package {
		t.Helper()
		var raw []byte
		if err := c.onLoop(func() error {
			if err := r.step("pkg-build", "notes com.test.sys downloads/"+file); err != nil {
				return err
			}
			var err error
			raw, err = os.ReadFile(c.appFile(c.appByID("com.test.sys"), "downloads/"+strings.Fields(file)[0]))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		p, err := pkg.OpenFor(raw, pkg.LoadRoots(filepath.Join(c.cfg.StateDir, "trust")), pkg.HostArch())
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	ads, clean := open("notes-ads.phoneapp ads"), open("notes.phoneapp")
	found := adscan.Default().Files(ads.Data)
	if ads.ID != "com.example.notes.ads" || len(found) == 0 || found[0].File != "ads.js" || found[0].Match != "pos.baidu.com" {
		t.Errorf("pkg-build ads: %s, found %v", ads.ID, found)
	}
	if i := slices.IndexFunc(ads.Files, func(f pkg.File) bool { return f.Path == "phone-app-notes" }); i < 0 || ads.Files[i].Mode != 0o755 {
		t.Errorf("pkg-build ads: the program is not executable: %+v", ads.Files)
	}
	if found := adscan.Default().Files(clean.Data); clean.ID != "com.example.notes" || len(found) != 0 {
		t.Errorf("pkg-build: %s, found %v", clean.ID, found)
	}
	if _, err := os.Stat(filepath.Join(src, "ads.js")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the sample got ads.js: %v", err)
	}
}

// The dialog names the first three entries the scan matched, those the
// user did not accept with the installed version first, and how many more
// there are, and says when compressed data could not be looked into.
func TestAdsWarningLines(t *testing.T) {
	var found []adscan.Finding
	for _, e := range []string{"A", "B", "A", "C", "D", "E"} {
		found = append(found, adscan.Finding{File: "main.js", Match: "x.example", Entry: e, Kind: adscan.KindAds})
	}
	unscanned := adscan.Finding{File: "data.xz", Match: "xz compression, which the scan cannot unpack", Entry: "format", Kind: adscan.KindUnscanned}
	carries := func(entries ...string) string {
		return tr.T("Carries third-party advertising or tracking: %s", strings.Join(entries, tr.T("; ")))
	}
	notChecked := tr.T("Not fully checked for third-party advertising or tracking: it has compressed data the check cannot open")
	for _, c := range []struct {
		found    []adscan.Finding
		accepted adsFound
		want     []string
	}{
		{nil, adsFound{}, nil},
		{found[:3], adsFound{}, []string{carries("A", "B")}},
		{found, adsFound{}, []string{carries("A", "B", "C", tr.T("%d more on the list", 2))}},
		{[]adscan.Finding{unscanned}, adsFound{}, []string{notChecked}},
		{[]adscan.Finding{unscanned, found[0], unscanned}, adsFound{}, []string{carries("A"), notChecked}},
		{found[:3], adsFound{Entries: []string{"A"}}, []string{carries("B", "A")}},
		{found, adsFound{Entries: []string{"A", "B", "C"}}, []string{carries("D", "E", "A", tr.T("%d more on the list", 2))}},
		{found, adsFound{Entries: []string{"E", "A", "B", "C", "D"}}, []string{carries("A", "B", "C", tr.T("%d more on the list", 2))}},
		{[]adscan.Finding{unscanned}, adsFound{Unscanned: true}, []string{notChecked}},
	} {
		if got := adsWarning(c.found, c.accepted); !slices.Equal(got, c.want) {
			t.Errorf("%v, %+v accepted: %q, want %q", c.found, c.accepted, got, c.want)
		}
	}
}

// What an update carries beyond what the user accepted: entries not on
// the record, and compressed data not looked into unless that was there.
func TestAdsBeyondAccepted(t *testing.T) {
	ads := adsFound{Entries: []string{"B", "A", "C"}, Unscanned: true}
	for _, c := range []struct {
		accepted, want adsFound
	}{
		{adsFound{}, ads},
		{ads, adsFound{}},
		{adsFound{Entries: []string{"C", "A", "B"}}, adsFound{Unscanned: true}},
		{adsFound{Entries: []string{"A", "D"}, Unscanned: true}, adsFound{Entries: []string{"B", "C"}}},
	} {
		got := ads.beyond(c.accepted)
		if !slices.Equal(got.Entries, c.want.Entries) || got.Unscanned != c.want.Unscanned || got.none() != c.want.none() {
			t.Errorf("beyond %+v: %+v, want %+v", c.accepted, got, c.want)
		}
	}
	if !(adsFound{}).none() || (adsFound{Unscanned: true}).none() || (adsFound{Entries: []string{"A"}}).none() {
		t.Error("none")
	}
}
