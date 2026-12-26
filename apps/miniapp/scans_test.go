package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/adscan"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// watchScans notes the host's scans of installed programs (scanDir): the
// function it returns is the IDs scanned since it was last called, sorted.
func watchScans(t *testing.T) func() []string {
	t.Helper()
	var ids []string
	saved := scanDir
	scanDir = func(dir string) ([]adscan.Finding, error) {
		ids = append(ids, filepath.Base(dir))
		return saved(dir)
	}
	t.Cleanup(func() { scanDir = saved })
	return func() []string {
		out := ids
		ids = nil
		slices.Sort(out)
		return out
	}
}

// packer signs packages for a host whose data directory is data, which
// then trusts their store: a program of the ID (its name too) and version
// given, with app.js and the other files given.
func packer(t *testing.T, data string) func(id, version, js string, files map[string][]byte) string {
	t.Helper()
	store, err := pkg.DevStore(filepath.Join(t.TempDir(), "store"), filepath.Join(data, "trust"))
	if err != nil {
		t.Fatal(err)
	}
	dev, err := pkg.DevDeveloper(filepath.Join(t.TempDir(), "developers"), "test", store)
	if err != nil {
		t.Fatal(err)
	}
	return func(id, version, js string, files map[string][]byte) string {
		t.Helper()
		src := t.TempDir()
		manifest, _ := json.Marshal(map[string]string{"id": id, "version": version})
		app, _ := json.Marshal(map[string]any{"name": id})
		all := map[string][]byte{"manifest.json": manifest, "app.json": app, "app.js": []byte(js)}
		maps.Copy(all, files)
		for name, raw := range all {
			if err := os.WriteFile(filepath.Join(src, name), raw, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		raw, err := pkg.Build(src, dev)
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(t.TempDir(), id+"-"+version+".mpk")
		if err := os.WriteFile(file, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		return file
	}
}

// zipOf is a zip of one member.
func zipOf(t *testing.T, member string, body []byte) []byte {
	t.Helper()
	var z bytes.Buffer
	zw := zip.NewWriter(&z)
	w, _ := zw.Create(member)
	_, _ = w.Write(body)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return z.Bytes()
}

// restart is a start of the host on data: a new host loading the
// programs. It returns the host and what it logged.
func restart(t *testing.T, data string) (*host, []string) {
	t.Helper()
	h := &host{app: &sdk.App{DataDir: data}}
	lines := logged(func() {
		if err := h.load(); err != nil {
			t.Fatal(err)
		}
	})
	return h, lines
}

// keptScan is a program's scan as the host keeps it in its data
// directory's mp-scans.json.
type keptScan struct {
	Package, List string
	Found         []adscan.Finding
}

// keptScans is the scans the host keeps in data, by program ID.
func keptScans(t *testing.T, data string) map[string]keptScan {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(data, "mp-scans.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Format   string
		Programs map[string]keptScan
	}
	if err := json.Unmarshal(raw, &f); err != nil || f.Format != "kario-miniapp-scans/1" {
		t.Fatalf("mp-scans.json: %v: %s", err, raw)
	}
	return f.Programs
}

// signatureSum is the SHA-256 of the signature of the program id
// installed in data.
func signatureSum(t *testing.T, data, id string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(data, "mp", id, "META", "signature.json"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

const adsJS = "\nfetch(\"https://pos.baidu.com/x\");\n"

// The host scans a program for advertising and tracking once: when it
// installs it (its load right after does not scan it again), or at the
// first start that finds it installed before; the next starts with the
// same package and the same list do not scan it. Each scan is kept by the
// SHA-256 of the program's signature, which holds its files' SHA-256,
// with the list's version. Before, every installed program was scanned at
// every start, and once more right after its install.
func TestScanKeptAcrossStarts(t *testing.T) {
	t.Setenv("PHONE_LANG", "en")
	data := t.TempDir()
	pack := packer(t, data)
	scans := watchScans(t)
	h := &host{app: &sdk.App{DataDir: data}}
	placeOld(t, h, pack("mp.a.old", "1.0", sealJS, nil))
	if err := h.load(); err != nil {
		t.Fatal(err)
	}
	if got := scans(); !slices.Equal(got, []string{"mp.a.old"}) {
		t.Fatalf("the first start scanned %v, want mp.a.old", got)
	}

	downloads := filepath.Join(data, "downloads")
	if err := os.MkdirAll(downloads, 0o700); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(pack("mp.b.new", "1.0", sealJS, nil))
	if err := os.WriteFile(filepath.Join(downloads, "b.mpk"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if said := h.addDownloaded(); !slices.Equal(said, []string{`Added "mp.b.new"`}) {
		t.Fatalf("added: %q", said)
	}
	if got := scans(); len(got) != 0 {
		t.Errorf("the load after install scanned %v", got)
	}

	for i := range 2 {
		h, _ := restart(t, data)
		if got := scans(); len(got) != 0 {
			t.Errorf("start %d with the same packages scanned %v", i+2, got)
		}
		if h.progByID("mp.a.old") == nil || h.progByID("mp.b.new") == nil || len(h.rejected)+len(h.ads) != 0 {
			t.Errorf("start %d: rejected %v, ads %v", i+2, h.rejected, h.ads)
		}
	}
	kept := keptScans(t, data)
	if ids := slices.Sorted(maps.Keys(kept)); !slices.Equal(ids, []string{"mp.a.old", "mp.b.new"}) {
		t.Fatalf("kept %v", ids)
	}
	for id, s := range kept {
		if s.Package != signatureSum(t, data, id) || s.List != adscan.ListVersion() || len(s.Found) != 0 {
			t.Errorf("%s kept as %+v", id, s)
		}
	}
}

// A program is scanned again at a start when its package changed (an
// update, or files of another package put in its place), when the list
// changed (a system update), and when the kept scans do not read or are
// not the host's, which are then written anew and hold at the next
// start; the programs that did not change are not.
func TestScanAgain(t *testing.T) {
	t.Setenv("PHONE_LANG", "en")
	data := t.TempDir()
	pack := packer(t, data)
	scans := watchScans(t)
	h := &host{app: &sdk.App{DataDir: data}}
	placeOld(t, h, pack("mp.a", "1.0", sealJS, nil))
	placeOld(t, h, pack("mp.b", "1.0", sealJS, nil))
	both := []string{"mp.a", "mp.b"}
	startScans := func(what string, want []string) []string {
		t.Helper()
		h, lines := restart(t, data)
		if got := scans(); !slices.Equal(got, want) {
			t.Errorf("%s: scanned %v, want %v", what, got, want)
		}
		if h.progByID("mp.b") == nil {
			t.Errorf("%s: mp.b not loaded: rejected %v", what, h.rejected)
		}
		return lines
	}
	startScans("first start", both)
	startScans("same packages", nil)

	placeOld(t, h, pack("mp.a", "1.1", sealJS+adsJS, nil))
	if h, _ := restart(t, data); !slices.Equal(h.ads, []string{"mp.a"}) || h.progByID("mp.a") != nil {
		t.Errorf("mp.a 1.1 with ads: ads %v", h.ads)
	}
	if got := scans(); !slices.Equal(got, []string{"mp.a"}) {
		t.Errorf("mp.a's package changed: scanned %v, want mp.a", got)
	}
	if s := keptScans(t, data)["mp.a"]; s.Package != signatureSum(t, data, "mp.a") || len(s.Found) != 1 || s.Found[0].Match != "pos.baidu.com" {
		t.Errorf("mp.a 1.1 kept as %+v", s)
	}
	placeOld(t, h, pack("mp.a", "1.2", sealJS, nil))
	startScans("mp.a's package changed again", []string{"mp.a"})
	startScans("same packages after the update", nil)

	saved := listVersion
	t.Cleanup(func() { listVersion = saved })
	listVersion = func() string { return "the list of a system update" }
	startScans("the list changed", both)
	startScans("the same new list", nil)
	if s := keptScans(t, data)["mp.b"]; s.List != "the list of a system update" {
		t.Errorf("kept with the list %q", s.List)
	}
	listVersion = saved
	startScans("the list changed back", both)

	for _, c := range []struct{ what, file string }{
		{"cut short", `{"format": "kario-miniapp-scans/1", "programs": {"mp.a": {"package": "`},
		{"empty", ""},
		{"not JSON", "\x00\x01scans"},
		{"another format", `{"format": "kario-miniapp-scans/2", "programs": {}}`},
		{"no format", `{"programs": {}}`},
		{"a scan without its package", `{"format": "kario-miniapp-scans/1", "programs": {"mp.a": {"package": "x", "list": "y"}}}`},
		{"a finding of no kind", `{"format": "kario-miniapp-scans/1", "programs": {"mp.a": {"package": "` + signatureSum(t, data, "mp.a") +
			`", "list": "` + adscan.ListVersion() + `", "found": [{"file": "app.js", "match": "x", "entry": "x", "kind": "fine"}]}}}`},
	} {
		if err := os.WriteFile(filepath.Join(data, "mp-scans.json"), []byte(c.file), 0o600); err != nil {
			t.Fatal(err)
		}
		lines := startScans("a file "+c.what, both)
		if l := saying(lines, "mp-scans.json ignored, its programs scanned again: "); len(l) != 1 {
			t.Errorf("a file %s: logged %q", c.what, lines)
		}
		if kept := keptScans(t, data); !slices.Equal(slices.Sorted(maps.Keys(kept)), both) || kept["mp.b"].Package != signatureSum(t, data, "mp.b") {
			t.Errorf("a file %s: written anew as %+v", c.what, kept)
		}
		startScans("after a file "+c.what+" was written anew", nil)
	}
}

// A program refused at a start is refused at the next ones without being
// scanned again, its scan kept as what it found: one carrying advertising
// is listed as such, one the scan cannot look into fails verification,
// each logged with the evidence as at its scan.
func TestRefusedKeptRefused(t *testing.T) {
	t.Setenv("PHONE_LANG", "en")
	data := t.TempDir()
	pack := packer(t, data)
	scans := watchScans(t)
	h := &host{app: &sdk.App{DataDir: data}}
	placeOld(t, h, pack("mp.a.ads", "1.0", sealJS+adsJS, nil))
	placeOld(t, h, pack("mp.d.bomb", "1.0", sealJS, map[string][]byte{"data.zip": zipOf(t, "zeros", make([]byte, 4<<20))}))
	var first []string
	for i := range 3 {
		h, lines := restart(t, data)
		want := []string{"mp.a.ads", "mp.d.bomb"}
		if i > 0 {
			want = nil
		}
		if got := scans(); !slices.Equal(got, want) {
			t.Errorf("start %d scanned %v, want %v", i+1, got, want)
		}
		if !slices.Equal(h.ads, []string{"mp.a.ads"}) || !slices.Equal(h.rejected, []string{"mp.d.bomb"}) ||
			h.progByID("mp.a.ads") != nil || h.progByID("mp.d.bomb") != nil {
			t.Errorf("start %d: ads %v, rejected %v", i+1, h.ads, h.rejected)
		}
		said := append(saying(lines, "mini-program mp.a.ads not loaded: found third-party advertising or tracking"),
			saying(lines, "mini-program mp.d.bomb not loaded: it has compressed data the scan")...)
		if len(said) != 2 || !strings.Contains(said[0], "app.js:") || !strings.Contains(said[0], "pos.baidu.com [ads: ") ||
			!strings.Contains(said[1], "data.zip!zeros: cannot be scanned: it unpacks to more than 100 times its size") {
			t.Errorf("start %d logged %q", i+1, lines)
		}
		if i == 0 {
			first = said
		} else if !slices.Equal(said, first) {
			t.Errorf("start %d logged %q, the first %q", i+1, said, first)
		}
		home := screenText(h.home())
		for _, w := range []string{"✗ mp.a.ads: carries advertising or tracking, not loaded", "✗ mp.d.bomb: files failed verification, not loaded"} {
			if !strings.Contains(home, w) {
				t.Errorf("start %d: home %s, want %q", i+1, home, w)
			}
		}
	}
	kept := keptScans(t, data)
	if f := kept["mp.a.ads"].Found; len(f) != 1 || f[0].Kind != adscan.KindAds || f[0].Match != "pos.baidu.com" {
		t.Errorf("mp.a.ads kept as %+v", kept["mp.a.ads"])
	}
	if f := kept["mp.d.bomb"].Found; len(f) == 0 || slices.ContainsFunc(f, func(x adscan.Finding) bool { return x.Kind != adscan.KindUnscanned }) {
		t.Errorf("mp.d.bomb kept as %+v", kept["mp.d.bomb"])
	}
}

// A program deleted leaves the kept scans; while the system forgets it
// (the delete may still be refused, the program listed again) its scan
// stays.
func TestScanDroppedWithProgram(t *testing.T) {
	t.Setenv("PHONE_LANG", "en")
	data := t.TempDir()
	pack := packer(t, data)
	h := &host{app: &sdk.App{DataDir: data}}
	placeOld(t, h, pack("mp.a", "1.0", sealJS, nil))
	placeOld(t, h, pack("mp.b", "1.0", sealJS, nil))
	if err := h.load(); err != nil {
		t.Fatal(err)
	}
	p := h.progByID("mp.a")
	if p == nil {
		t.Fatalf("mp.a not loaded: rejected %v", h.rejected)
	}
	h.deleting = p
	h.reload(nil)
	if ids := slices.Sorted(maps.Keys(keptScans(t, data))); !slices.Equal(ids, []string{"mp.a", "mp.b"}) {
		t.Errorf("while the system forgets mp.a, kept %v", ids)
	}
	h.deleting = nil
	if err := h.removeFiles(p); err != nil {
		t.Fatal(err)
	}
	h.reload(nil)
	if ids := slices.Sorted(maps.Keys(keptScans(t, data))); !slices.Equal(ids, []string{"mp.b"}) {
		t.Errorf("mp.a deleted, kept %v", ids)
	}
}

// holdScan holds the host's scans of the installed program id (scanDir),
// each sent on the channel it returns as it begins, until the function it
// returns is called (or for 2*wait).
func holdScan(t *testing.T, id string) (<-chan struct{}, func()) {
	t.Helper()
	began, release := make(chan struct{}, 4), make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	saved := scanDir
	scanDir = func(dir string) ([]adscan.Finding, error) {
		if filepath.Base(dir) == id {
			began <- struct{}{}
			select {
			case <-release:
			case <-time.After(2 * wait):
			}
		}
		return saved(dir)
	}
	t.Cleanup(func() { scanDir = saved })
	t.Cleanup(free)
	return began, free
}

// lists is whether sc lists the program id.
func lists(sc ui.Screen, id string) bool {
	return slices.ContainsFunc(sc.Body, func(n ui.Node) bool { return n.ID == "p:"+id })
}

// shows waits until the top screen shows want.
func (s *shell) shows(want string) {
	s.t.Helper()
	deadline := time.Now().Add(wait)
	for !strings.Contains(screenText(s.top()), want) {
		if time.Now().After(deadline) {
			s.t.Fatalf("no %q; top: %s", want, screenText(s.top()))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// homes is the home screens the host has sent, in order.
func (s *shell) homes() []ui.Screen {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []ui.Screen
	for _, m := range s.seen {
		if m.Screen != nil && m.Screen.ID == "home" {
			out = append(out, *m.Screen)
		}
	}
	return out
}

// A start shows home at once with the installed programs whose kept scan
// holds, and verifies and scans the others (after a system update changed
// the list, all of them) off the loop, which answers the system meanwhile:
// a check that has not answered after checkingNote shows "Checking the
// mini-program…" on home, once, until the programs checked replace it,
// their scans kept. Before, the scan ran before the host's first screen,
// which said nothing until it had ended.
func TestStartSaysItIsChecking(t *testing.T) {
	t.Setenv("PHONE_LANG", "en")
	const checking = "Checking the mini-program…"
	data := t.TempDir()
	pack := packer(t, data)
	h := &host{app: &sdk.App{DataDir: data}}
	placeOld(t, h, pack("mp.b.kept", "1.0", sealJS, nil))
	if err := h.load(); err != nil {
		t.Fatal(err)
	}
	placeOld(t, h, pack("mp.a.new", "1.0", sealJS, nil))
	began, free := holdScan(t, "mp.a.new")

	started := time.Now()
	s := runHostOn(t, "", data)
	if first := s.homes()[0]; !lists(first, "mp.b.kept") || lists(first, "mp.a.new") || strings.Contains(screenText(first), checking) {
		t.Errorf("the first home: %s; want mp.b.kept, not yet mp.a.new", screenText(first))
	}
	select {
	case <-began:
	case <-time.After(wait):
		t.Fatal("mp.a.new was not scanned")
	}
	s.page(checking)
	if d := time.Since(started); d < checkingNote {
		t.Errorf("%q after %v, before %v", checking, d, checkingNote)
	}
	s.send(ui.Msg{T: ui.MsgPing, Value: "7"})
	if m := s.expect(ui.MsgPong); m.Value != "7" {
		t.Errorf("pong %q", m.Value)
	}

	free()
	if home := s.page("mp.a.new"); !lists(home, "mp.a.new") || !lists(home, "mp.b.kept") || strings.Contains(screenText(home), checking) {
		t.Errorf("after the scan: home %s", screenText(home))
	}
	n := 0
	for _, sc := range s.homes() {
		if strings.Contains(screenText(sc), checking) {
			n++
		}
	}
	if n != 1 {
		t.Errorf("said %q %d times", checking, n)
	}
	if k := keptScans(t, data)["mp.a.new"]; k.Package != signatureSum(t, data, "mp.a.new") || len(k.Found) != 0 {
		t.Errorf("mp.a.new kept as %+v", k)
	}
}

// A program its scan at a start refuses is not offered, and is logged,
// listed and kept as when the scan ran before the host's first screen; the
// others load.
func TestStartScanRefuses(t *testing.T) {
	t.Setenv("PHONE_LANG", "en")
	data, same := t.TempDir(), t.TempDir()
	pack := packer(t, data)
	files := []string{
		pack("mp.a.ads", "1.0", sealJS+adsJS, nil),
		pack("mp.c.clean", "1.0", sealJS, nil),
		pack("mp.d.bomb", "1.0", sealJS, map[string][]byte{"data.zip": zipOf(t, "zeros", make([]byte, 4<<20))}),
	}
	if err := os.CopyFS(filepath.Join(same, "trust"), os.DirFS(filepath.Join(data, "trust"))); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{data, same} {
		h := &host{app: &sdk.App{DataDir: dir}}
		for _, f := range files {
			placeOld(t, h, f)
		}
	}
	want, wantLines := restart(t, same)

	var s *shell
	lines := logged(func() {
		s = runHostOn(t, "", data)
		s.shows("✗ mp.a.ads: carries advertising or tracking, not loaded")
	})
	installed := func(h *host) []string {
		var ids []string
		for _, p := range h.progs {
			if p.dir != "" {
				ids = append(ids, p.meta.ID)
			}
		}
		return ids
	}
	var ads, rejected, loaded []string
	var home ui.Screen
	s.on(func(h *host) { ads, rejected, loaded, home = h.ads, h.rejected, installed(h), h.home() })
	if !slices.Equal(loaded, []string{"mp.c.clean"}) || !slices.Equal(loaded, installed(want)) ||
		!slices.Equal(ads, want.ads) || !slices.Equal(rejected, want.rejected) {
		t.Errorf("loaded %v, ads %v, rejected %v; before home: loaded %v, ads %v, rejected %v", loaded, ads, rejected, installed(want), want.ads, want.rejected)
	}
	if lists(home, "mp.a.ads") || lists(home, "mp.d.bomb") || screenText(home) != screenText(want.home()) {
		t.Errorf("home %s; before home: %s", screenText(home), screenText(want.home()))
	}
	// The running host logs with its ID first (sdk.New), the host loaded
	// before it without.
	notLoaded := func(lines []string) []string {
		var out []string
		for _, l := range saying(lines, " not loaded: ") {
			out = append(out, strings.TrimPrefix(l, testHostID+": "))
		}
		return out
	}
	if got, w := notLoaded(lines), notLoaded(wantLines); len(w) != 2 || !slices.Equal(got, w) {
		t.Errorf("logged %q; before home: %q", got, w)
	}
	alike := func(a, b keptScan) bool {
		return a.Package == b.Package && a.List == b.List && slices.Equal(a.Found, b.Found)
	}
	if got, w := keptScans(t, data), keptScans(t, same); len(w) != 3 || !maps.EqualFunc(got, w, alike) {
		t.Errorf("kept %+v; before home: %+v", got, w)
	}
}

// An add while a start's check runs puts nothing in place until the check
// has answered: a package named like a program being checked is refused,
// as when that program loaded before the host's first screen.
func TestAddWaitsForTheCheck(t *testing.T) {
	t.Setenv("PHONE_LANG", "en")
	data := t.TempDir()
	sign := signer(t, data)
	placeOld(t, &host{app: &sdk.App{DataDir: data}}, sign("mp.a.twin", "Twin"))
	downloads := filepath.Join(data, "downloads")
	raw, err := os.ReadFile(sign("mp.b.twin", "Twin"))
	if err == nil {
		err = os.MkdirAll(downloads, 0o700)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(downloads, "b.mpk"), raw, 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
	opened := make(chan struct{}, 1)
	saved := scanPackage
	t.Cleanup(func() { scanPackage = saved })
	scanPackage = func(files map[string][]byte) []adscan.Finding {
		defer func() { opened <- struct{}{} }()
		return saved(files)
	}
	began, free := holdScan(t, "mp.a.twin")
	s := runHostOn(t, "", data)
	select {
	case <-began:
	case <-time.After(wait):
		t.Fatal("mp.a.twin was not scanned")
	}
	s.act("home", "", "add", "")
	select {
	case <-opened:
	case <-time.After(wait):
		t.Fatal("the package added was not scanned")
	}
	time.Sleep(100 * time.Millisecond)

	free()
	s.page(`b.mpk not added: same name as "Twin"`)
	if _, err := os.Stat(filepath.Join(data, "mp", "mp.b.twin")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("mp.b.twin was put in place: %v", err)
	}
	s.on(func(h *host) {
		if h.progByID("mp.a.twin") == nil || h.progByID("mp.b.twin") != nil || h.adding != nil {
			t.Errorf("loaded mp.a.twin %v, mp.b.twin %v; an add under way %v", h.progByID("mp.a.twin") != nil, h.progByID("mp.b.twin") != nil, h.adding != nil)
		}
	})
}

// An add whose load finds the kept scans unreadable shows what it added at
// once, a program they no longer hold loaded as it was, and checks that one
// off the loop, keeping its scan anew. Before, that rescan ran on the loop,
// and home said nothing until it had ended.
func TestReloadChecksOffTheLoop(t *testing.T) {
	t.Setenv("PHONE_LANG", "en")
	data := t.TempDir()
	pack := packer(t, data)
	h := &host{app: &sdk.App{DataDir: data}}
	placeOld(t, h, pack("mp.a.old", "1.0", sealJS, nil))
	if err := h.load(); err != nil {
		t.Fatal(err)
	}
	downloads := filepath.Join(data, "downloads")
	raw, err := os.ReadFile(pack("mp.b.new", "1.0", sealJS, nil))
	if err == nil {
		err = os.MkdirAll(downloads, 0o700)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(downloads, "b.mpk"), raw, 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
	began, free := holdScan(t, "mp.a.old")
	s := runHostOn(t, "", data)
	if err := os.WriteFile(filepath.Join(data, "mp-scans.json"), []byte("\x00\x01scans"), 0o600); err != nil {
		t.Fatal(err)
	}

	s.act("home", "", "add", "")
	select {
	case <-began:
	case <-time.After(wait):
		t.Fatal("mp.a.old was not scanned again")
	}
	if home := s.page(`Added "mp.b.new"`); !lists(home, "mp.a.old") || !lists(home, "mp.b.new") {
		t.Errorf("after the add: home %s", screenText(home))
	}
	s.send(ui.Msg{T: ui.MsgPing, Value: "7"})
	if m := s.expect(ui.MsgPong); m.Value != "7" {
		t.Errorf("pong %q", m.Value)
	}

	free()
	deadline := time.Now().Add(wait)
	for keptScans(t, data)["mp.a.old"].Package != signatureSum(t, data, "mp.a.old") {
		if time.Now().After(deadline) {
			t.Fatalf("mp.a.old's scan not kept anew: %+v", keptScans(t, data))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if k := keptScans(t, data); k["mp.b.new"].Package != signatureSum(t, data, "mp.b.new") {
		t.Errorf("kept %+v", k)
	}
	s.on(func(h *host) {
		if h.progByID("mp.a.old") == nil || h.progByID("mp.b.new") == nil {
			t.Errorf("rejected %v, ads %v", h.rejected, h.ads)
		}
	})
	for i, sc := range s.homes() {
		if !lists(sc, "mp.a.old") {
			t.Errorf("home %d of %d: %s, without mp.a.old", i+1, len(s.homes()), screenText(sc))
		}
	}
}
