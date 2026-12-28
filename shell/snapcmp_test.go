package shell

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

func TestSnapMasks(t *testing.T) {
	v := &snapView{masks: []*regexp.Regexp{regexp.MustCompile(`(\d{4})/article`)}}
	for in, want := range map[string]string{
		"12:57":                            "00:00",
		"sent 9:05 PM":                     "sent 0:00 PM",
		"updated 13:05:13 ago":             "updated 00:00:00 ago",
		"11-21 13:02 paid":                 "00-00 00:00 paid",
		"open http://127.0.0.1:34745/x":    "open http://127.0.0.1:00000/x",
		"device PH-7e0435fb3c15 key":       "device PH-000000000000 key",
		"Kario-EDD5":                       "Kario-0000",
		"http://127.0.0.1:4\n0389/article": "http://127.0.0.1:0\n#/article",
		// What does not change from run to run stays.
		"Kario-Test 16:9 v9.0.0 50%": "Kario-Test 16:9 v9.0.0 50%",
	} {
		if got := v.text(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// A frame's text is masked before the renderer lays it out; the files and
// ids the renderer looks up, and the numbers, are not touched.
func TestSnapViewFrame(t *testing.T) {
	raw := []byte(`{"t":"frame","n":12345678901234567,"status":{"time":"13:57","battery":82},` +
		`"nodes":[{"id":"alarm:12:30","text":"at 12:30","icon":"/icons/12:30.png","src":"http://127.0.0.1:40389/a.png","frac":0.25}]}`)
	got, err := (&snapView{}).frame(raw)
	if err != nil {
		t.Fatal(err)
	}
	var f map[string]any
	d := json.NewDecoder(bytes.NewReader(got))
	d.UseNumber()
	if err := d.Decode(&f); err != nil {
		t.Fatal(err)
	}
	node := f["nodes"].([]any)[0].(map[string]any)
	if f["status"].(map[string]any)["time"] != "00:00" || node["text"] != "at 00:00" {
		t.Errorf("text not masked: %s", got)
	}
	if node["icon"] != "/icons/12:30.png" || node["id"] != "alarm:12:30" || node["src"] != "http://127.0.0.1:40389/a.png" {
		t.Errorf("a file or an id masked: %s", got)
	}
	if f["n"].(json.Number) != "12345678901234567" || node["frac"].(json.Number) != "0.25" {
		t.Errorf("numbers changed: %s", got)
	}
}

func TestParseUnstable(t *testing.T) {
	rules, err := parseUnstable("# a comment\n\n41-* skip\n78-charging mask (\\d+)°\nqr skip-pixel\n")
	if err != nil || len(rules) != 3 {
		t.Fatalf("%v %v", rules, err)
	}
	b := &Baselines{rules: rules}
	if b.compared("41-weather", "text") || b.compared("qr", "pixel") || !b.compared("qr", "text") || !b.compared("78-charging", "text") {
		t.Error("skips")
	}
	if got := b.view("78-charging").text("57° 13:05"); got != "#° 00:00" {
		t.Errorf("mask: %q", got)
	}
	for _, bad := range []string{"x", "x frob", "x mask", "x mask (", "x skip extra", "[ skip"} {
		if _, err := parseUnstable(bad); err == nil {
			t.Errorf("%q taken", bad)
		}
	}
}

// Every line of the checked-in list names snapshots the script takes: one
// left behind would hide a new snapshot of the same name.
func TestUnstableNamesSnapshots(t *testing.T) {
	b, err := LoadBaselines(filepath.Join("testdata", "snapshots"), "bar-qwerty")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, line := range strings.Split(SelftestScript, "\n") {
		if n, ok := snapName(line); ok {
			names = append(names, n)
		}
	}
	for _, r := range b.rules {
		found := false
		for _, n := range names {
			if ok, _ := path.Match(r.name, n); ok {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: %q is no snapshot of the selftest", UnstableFile, r.name)
		}
	}
}

// The checked-in rules hide what the runs showed changing, and only that.
func TestUnstableMasks(t *testing.T) {
	b, err := LoadBaselines(filepath.Join("testdata", "snapshots"), "bar-qwerty")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, a, b, kept string }{
		{"52-video", " 0:00 / 0:00 ━━─────── playing", " 0:00 / 0:00 ━━━────── playing", "/ 0:00 # playing"},
		{"40-about", "  Kernel  4.18.0-553.72.1.el8_10.x86_64\n  Up      6m1s\n  Apps    21\n", "  Kernel             6.8.0-1017-azure\n  Up    1h2m3s\n  Apps    21\n", "Apps    21"},
		{"10-trusted-confirm", "Order P1763520000001", "Order P1763523600002", "Order P#"},
		{"76-pay-fingerprint", "Order: P1795263012345", "Order: P1795266612346", "Order: P#"},
		{"77-pay-invalidated", "Order: P1795263012345", "Order: P1795266612346", "Order: P#"},
		{"53-tutorial-reminder", "Push token\n  UEgtN2UwNDM1ZmIzYzE1AGNvbS5leGFtcGxl.q8-Zt_0vR2xkLm9TbWF-9J-Rw\n",
			"Push token\n  UEgtYTkxYzA0NGQ3ZTIyAGNvbS5leGFtcGxl.Xw3_Lp-0dGhlcmUtaGVyZQ\n", "Push token\n  #\n"},
		{"53-tutorial-reminder", "  UEgtN2UwNDM1ZmIzYzE1AGNvbS5leGFt…", "  UEgtYTkxYzA0NGQ3ZTIy-GNvbS5leGFt…", "  #…"},
		{"70-usb-trust", "Trust this computer?\n Weather: Beijing Sunny 57°F", "Trust this computer?\n Weather: Beijing Showers 59°F", "computer?\n Weather: #"},
		{"93-nfc-present", "Hold near the reader\n Weather: Beijing Sunny 57°F", "Hold near the reader\n Weather: Beijing Showers 59°F", "reader\n Weather: #"},
		{"47-sim-pin", "\u5df2\u62e8", "\u5df2\u62e8 · 00:01", "#"},
		{"switch-qr", "  \u5bc6\u7801                      Q7rT2mW9xK4p\n", "  \u5bc6\u7801                      Hn4vB8sZ3cWe\n", "  \u5bc6\u7801                      #\n"},
		{"53-vpn", " 10.77.0.2/32 · 0 \u79d2\u524d\u63e1\u624b", " 10.77.0.2/32 · 2 \u79d2\u524d\u63e1\u624b", "10.77.0.2/32 · #\u63e1\u624b"},
		{"53-vpn", " 10.77.0.2/32 · \u8fd8\u6ca1\u6709\u63e1\u624b", " 10.77.0.2/32 · 1 \u79d2\u524d\u63e1\u624b", "10.77.0.2/32 · #\u63e1\u624b"},
		{"accounts-calendar", "\u258c 2 \u79d2\u524d\u5df2\u540c\u6b65", "\u258c 1 \u5206\u949f\u524d\u5df2\u540c\u6b65", "\u258c #\u5df2\u540c\u6b65"},
	} {
		v := b.view(c.name)
		if x, y := v.text(c.a), v.text(c.b); x != y || !strings.Contains(x, c.kept) {
			t.Errorf("%s: %q and %q", c.name, x, y)
		}
	}
}

// snapCore is a Shell without apps for the Runner to drive; the process's
// language and region come back afterwards.
func snapCore(t *testing.T) *Core {
	t.Helper()
	keepLocale(t)
	root := t.TempDir()
	run, err := os.MkdirTemp("", "snapcmp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	app := filepath.Join(root, "apps", "test.still")
	_ = os.MkdirAll(app, 0o755)
	if err := os.WriteFile(filepath.Join(app, "manifest.json"), []byte(`{"id":"test.still","name":"Still","exec":"none"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := New(Config{W: 40, H: 24, AppsDir: filepath.Join(root, "apps"), AppBinDir: filepath.Join(root, "bin"), RunDir: run,
		StateDir: filepath.Join(root, "state"), FreezeAfter: -1, Log: testLog(t)})
	if err != nil {
		t.Fatal(err)
	}
	jobsWritten(t, c)
	t.Cleanup(c.Shutdown)
	return c
}

// While a compared snapshot is drawn, the time and date, the battery, the
// signal, the boot animation and the overlays' animation are the same
// whenever and wherever it runs.
func TestSnapshotHeldStill(t *testing.T) {
	c := snapCore(t)
	c.RestartBoot()
	draw := func() (status string, date string, boot float64, phase float64, period int) {
		status = strings.SplitN(c.Render().Plain(), "\n", 2)[0]
		phase, period = c.overlayPhase(time.Now().Add(-700*time.Millisecond), time.Second)
		return status, c.idleInfo().Date, c.BootProgress(), phase, period
	}
	c.snapping = &snapView{}
	s1, d1, b1, p1, n1 := draw()
	c.SetClockSkew(50 * time.Hour)
	time.Sleep(50 * time.Millisecond)
	s2, d2, b2, p2, n2 := draw()
	if s1 != s2 || d1 != d2 || b1 != snapBoot || b2 != snapBoot || p1 != 0 || p2 != 0 || n1 != 0 || n2 != 0 {
		t.Errorf("moved while snapping: %q %q %v %v %v / %q %q %v %v %v", s1, d1, b1, p1, n1, s2, d2, b2, p2, n2)
	}
	if p := c.shownPower(); p != simulatedPower {
		t.Errorf("battery %+v", p)
	}
	c.SetPower(Power{Level: 40})
	if p := c.shownPower(); p.Level != 40 {
		t.Errorf("the script's battery not shown: %+v", p)
	}
	c.snapping = nil
	if _, d3, _, _, _ := draw(); d3 == d1 {
		t.Errorf("the date is held still outside snapshots too: %q", d3)
	}
}

const snapScript = "== idle\nsleep 1600\nat sys.idle 8000\nsnap t-idle\n"

func runSnaps(t *testing.T, c *Core, b *Baselines, snapDir string) (bool, string, []CaseResult) {
	t.Helper()
	var out strings.Builder
	r := &Runner{C: c, SnapDir: snapDir, Out: &out, Baselines: b}
	ok := r.Run(snapScript)
	return ok, out.String(), r.Cases
}

// A run records its text snapshots as the baselines, a later one at
// another time compares equal, a changed baseline fails the case with a
// diff, a skipped snapshot is not compared and a missing one fails. A
// whole run that skips every snapshot compares none and fails, unless it
// only draws; a run of some of the cases may skip all of its own.
func TestTextBaselines(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	dir, snaps := t.TempDir(), t.TempDir()
	base := filepath.Join(dir, "text", "bar-qwerty")
	_ = os.MkdirAll(base, 0o755)
	_ = os.WriteFile(filepath.Join(base, "gone.txt"), []byte("x"), 0o644)
	load := func(update bool) *Baselines {
		b, err := LoadBaselines(dir, "bar-qwerty")
		if err != nil {
			t.Fatal(err)
		}
		b.Update = update
		return b
	}

	if ok, out, _ := runSnaps(t, c, load(true), snaps); !ok || !strings.Contains(out, "text recorded 1") {
		t.Fatalf("recording:\n%s", out)
	}
	want, err := os.ReadFile(filepath.Join(base, "t-idle.txt"))
	if err != nil || !strings.HasPrefix(string(want), " 00:00 ") {
		t.Fatalf("baseline %q %v", want, err)
	}
	if _, err := os.Stat(filepath.Join(base, "gone.txt")); !os.IsNotExist(err) {
		t.Error("the baseline of a snapshot the script no longer takes stayed")
	}

	c.SetClockSkew(26 * time.Hour)
	if ok, out, _ := runSnaps(t, c, load(false), snaps); !ok || !strings.Contains(out, "text same 1") {
		d, _ := os.ReadFile(filepath.Join(snaps, "diff", "t-idle.diff"))
		t.Fatalf("a day later:\n%s%s", out, d)
	}

	_ = os.WriteFile(filepath.Join(base, "t-idle.txt"), bytes.Replace(want, []byte("\n"), []byte("\nchanged\n"), 1), 0o644)
	ok, out, cases := runSnaps(t, c, load(false), snaps)
	if ok || len(cases) != 1 || cases[0].Status != "FAIL" || !strings.Contains(cases[0].Message, "text t-idle") ||
		!strings.Contains(out, "SNAPSHOT-DIFF: text t-idle") || !strings.Contains(out, "PHONE-SELFTEST-RESULT: FAIL") {
		t.Fatalf("a changed baseline: %v %+v\n%s", ok, cases, out)
	}
	if d, err := os.ReadFile(filepath.Join(snaps, "diff", "t-idle.diff")); err != nil || !strings.Contains(string(d), "@@ line 2\n-changed\n+") {
		t.Errorf("diff %q %v", d, err)
	}

	_ = os.WriteFile(filepath.Join(dir, UnstableFile), []byte("t-* skip\n"), 0o644)
	ok, out, cases = runSnaps(t, c, load(false), snaps)
	if ok || len(cases) != 1 || cases[0].Status != "PASS" || !strings.Contains(out, "text not compared 1") ||
		!strings.Contains(out, "PHONE-SNAPSHOTS-UNCOMPARED: no text snapshot compared: unstable.txt skips all 1 ") ||
		!strings.Contains(out, "PHONE-SELFTEST-RESULT: FAIL") {
		t.Fatalf("a whole run, every snapshot skipped: %v %+v\n%s", ok, cases, out)
	}
	if _, err := os.Stat(filepath.Join(snaps, "diff")); !os.IsNotExist(err) {
		t.Error("the last run's diffs stayed")
	}
	drawOnly, part := load(false), load(false)
	drawOnly.UncomparedOK, part.Parts = true, true
	for what, b := range map[string]*Baselines{"only drawing": drawOnly, "a part": part} {
		if ok, out, _ := runSnaps(t, c, b, snaps); !ok || !strings.Contains(out, "text not compared 1") || strings.Contains(out, "UNCOMPARED") {
			t.Fatalf("every snapshot skipped, %s:\n%s", what, out)
		}
	}
	var some strings.Builder
	r := &Runner{C: c, SnapDir: snaps, Out: &some, Baselines: load(false), Only: regexp.MustCompile("^idle$")}
	if !r.Run(snapScript) || !strings.Contains(some.String(), "text not compared 1") || strings.Contains(some.String(), "UNCOMPARED") {
		t.Fatalf("every snapshot skipped, --only:\n%s", some.String())
	}

	os.Remove(filepath.Join(dir, UnstableFile))
	os.Remove(filepath.Join(base, "t-idle.txt"))
	if ok, out, _ := runSnaps(t, c, load(false), snaps); ok || !strings.Contains(out, "no baseline") {
		t.Fatalf("no baseline:\n%s", out)
	}
}

// addedScript: "selected" goes on from "shows", which goes on from "opens"
// (require-previous); "shows"'s snapshot has the battery that "drains",
// above them in their part, left.
const addedScript = "snap t-boot\n#part a\n== drains\npower 40\n== opens\nat sys.idle 8000\n" +
	"== shows\nrequire-previous\nsnap t-shows\n== selected\nrequire-previous\nsleep 10\n"

// --only compares the snapshots of the cases it selects, not those of the
// cases it adds for them to go on from (onlyAdded), whose screens show what
// the cases it leaves out left: every `make selftest` of the screen reader's
// cases (2026-12-18 to 12-21) failed on 17-ime-pinyin, the pinyin input
// case's, which the reader's input case goes on from; its chat with Zhang
// San lacked the transfer #part chat's first stretch makes. --only records
// no such snapshot either; it compares the boot's and a selected case's, and
// the whole run every one.
func TestOnlyComparesTheSnapshotsOfWhatItSelects(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	dir := t.TempDir()
	run := func(update bool, only string) (bool, string, []CaseResult) {
		t.Helper()
		b, err := LoadBaselines(dir, "bar-qwerty")
		if err != nil {
			t.Fatal(err)
		}
		b.Update = update
		var out strings.Builder
		r := &Runner{C: c, SnapDir: t.TempDir(), Out: &out, Baselines: b}
		if only != "" {
			r.Only = regexp.MustCompile(only)
		}
		// Each run begins with a boot's battery.
		c.restorePower(nil)
		ok := r.Run(addedScript)
		return ok, out.String(), r.Cases
	}
	if ok, out, _ := run(true, ""); !ok || !strings.Contains(out, "PHONE-SNAPSHOTS: text recorded 2\n") {
		t.Fatalf("recording the whole run:\n%s", out)
	}
	shows := filepath.Join(dir, "text", "bar-qwerty", "t-shows.txt")
	want, err := os.ReadFile(shows)
	if err != nil || !strings.Contains(string(want), "40%") {
		t.Fatalf("t-shows without the battery drains left: %q %v", want, err)
	}
	if ok, out, _ := run(false, ""); !ok || !strings.Contains(out, "PHONE-SNAPSHOTS: text same 2\n") {
		t.Fatalf("the whole run:\n%s", out)
	}
	ok, out, cases := run(false, "^selected$")
	if got, want := caseLine(cases), "drains SKIP, opens PASS, shows PASS, selected PASS"; !ok || got != want {
		t.Fatalf("--only selected: %v, cases %s, want %s\n%s", ok, got, want, out)
	}
	if !strings.Contains(out, "PHONE-SNAPSHOTS: text not compared (cases --only added) 1, text same 1\n") ||
		!strings.Contains(out, "  SNAPSHOT: t-shows: not compared, its case is one --only added") {
		t.Errorf("--only selected:\n%s", out)
	}
	ok, out, cases = run(false, "^shows$")
	if got, want := caseLine(cases), "drains SKIP, opens PASS, shows FAIL, selected SKIP"; ok || got != want || !strings.Contains(out, "SNAPSHOT-DIFF: text t-shows") {
		t.Errorf("--only shows, its own snapshot: %v, cases %s, want %s\n%s", ok, got, want, out)
	}
	if ok, out, _ := run(true, "^selected$"); !ok || !strings.Contains(out, "PHONE-SNAPSHOTS: text not compared (cases --only added) 1, text recorded 1\n") {
		t.Fatalf("recording --only selected:\n%s", out)
	}
	if got, _ := os.ReadFile(shows); !bytes.Equal(got, want) {
		t.Errorf("recording --only selected recorded t-shows:\n%s", got)
	}
}

// A compared run's boot snapshot shows the animation even when the runner
// got to it after the animation ended (a loaded machine), but only before
// any other step and the first case; the live screen is not held.
func TestBootSnapshotWhenLate(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	dir, snaps := t.TempDir(), t.TempDir()
	b, err := LoadBaselines(dir, "bar-qwerty")
	if err != nil {
		t.Fatal(err)
	}
	b.Update = true
	late := (bootDuration + 300*time.Millisecond).Milliseconds()
	var out strings.Builder
	r := &Runner{C: c, SnapDir: snaps, Out: &out, Baselines: b}
	script := fmt.Sprintf("sleep %d\nsnap t-boot\nsnap t-after\n== idle\nat sys.idle 8000\n", late)
	if !r.Run(script) {
		t.Fatalf("run:\n%s", out.String())
	}
	if p := c.BootProgress(); p != -1 {
		t.Errorf("live boot progress %v after the animation", p)
	}
	brand := strings.Join(strings.Split(Brand, ""), " ")
	shows := func(name string) bool {
		raw, err := os.ReadFile(filepath.Join(snaps, name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(raw), brand)
	}
	if !shows("t-boot") {
		t.Error("the late boot snapshot missed the animation")
	}
	if shows("t-after") {
		t.Error("a snapshot after the boot one still shows the animation")
	}

	out.Reset()
	r = &Runner{C: c, SnapDir: snaps, Out: &out, Baselines: b}
	if !r.Run(fmt.Sprintf("sleep %d\nat sys.idle 8000\nsnap t-step\n", late)) {
		t.Fatalf("run:\n%s", out.String())
	}
	out.Reset()
	r = &Runner{C: c, SnapDir: snaps, Out: &out, Baselines: b}
	if !r.Run(fmt.Sprintf("== first\nsleep %d\nsnap t-case\n", late)) {
		t.Fatalf("run:\n%s", out.String())
	}
	if shows("t-step") || shows("t-case") {
		t.Error("held past another step or the first case")
	}
}

// A case ends the boot animation itself: a part's first case that
// snapshots at once (a subset on a fast machine) does not show it, while
// the script's boot snapshot before the first case still does, on time or
// late. Outside a run the animation plays as before.
func TestFirstCaseEndsTheBoot(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	dir, snaps := t.TempDir(), t.TempDir()
	b, err := LoadBaselines(dir, "bar-qwerty")
	if err != nil {
		t.Fatal(err)
	}
	b.Update = true
	brand := strings.Join(strings.Split(Brand, ""), " ")
	shows := func(name string) bool {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(snaps, name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(raw), brand)
	}
	late := (bootDuration + 300*time.Millisecond).Milliseconds()
	for _, script := range []string{
		"snap t-boot\n== first\nsnap t-first\n",
		fmt.Sprintf("sleep %d\nsnap t-boot\n== first\nsnap t-first\n", late),
	} {
		var out strings.Builder
		r := &Runner{C: c, SnapDir: snaps, Out: &out, Baselines: b}
		if !r.Run(script) {
			t.Fatalf("run %q:\n%s", script, out.String())
		}
		if !shows("t-boot") {
			t.Errorf("%q: the boot snapshot missed the animation", script)
		}
		if shows("t-first") {
			t.Errorf("%q: the first case's snapshot shows the animation", script)
		}
	}

	c.RestartBoot()
	(&Runner{C: c}).holdBoot("== first")
	c.snapping = &snapView{}
	if p := c.BootProgress(); p != -1 {
		t.Errorf("a snapshot at the first case's start: boot progress %v", p)
	}
	c.snapping = nil
	if p := c.BootProgress(); p != -1 {
		t.Errorf("the screen at the first case's start: boot progress %v", p)
	}
	c.RestartBoot()
	if p := c.BootProgress(); p < 0 {
		t.Errorf("outside a run the animation does not play: %v", p)
	}
}

// A snapshot waits for the page in front to be done with what it is busy
// with: the store's reload after a refused install, still running under
// the next install's dialog on a loaded machine, put the spinner into some
// runs' 43-install and not others'. A page still busy after the wait is
// taken as it is; one that waits for the person (snap <name> busy) is
// taken busy at once, and must be busy.
func TestSnapshotWaitsForABusyPage(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	a := &App{M: &Manifest{ID: "test.store", Name: "Store"}, running: true}
	page := func(busy bool) {
		a.stack = []*View{newView(ui.Screen{ID: "main", Title: "App Store", Busy: busy, Body: []ui.Node{{Kind: ui.KindText, Text: "Installed"}}})}
	}
	c.fg = a
	snaps := t.TempDir()
	var out strings.Builder
	// run runs script past the boot animation (Run starts it), and then
	// as the script begins.
	run := func(script string, then func()) bool {
		out.Reset()
		c.Post(func() {
			c.booted = time.Now().Add(-bootDuration)
			if then != nil {
				then()
			}
		})
		return (&Runner{C: c, SnapDir: snaps, Out: &out}).Run(script)
	}
	busyIn := func(name string) bool {
		raw, err := os.ReadFile(filepath.Join(snaps, name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		title := strings.Split(string(raw), "\n")[1]
		if !strings.Contains(title, "App Store") {
			t.Fatalf("%s: title %q\n%s", name, title, raw)
		}
		return strings.HasSuffix(strings.TrimRight(title, " "), "…")
	}

	page(true)
	reloaded := func() { time.AfterFunc(time.Second, func() { c.Post(func() { page(false) }) }) }
	if !run("snap t-reload\n", reloaded) {
		t.Fatalf("run:\n%s", out.String())
	}
	if busyIn("t-reload") {
		t.Error("taken while the page was still busy")
	}

	page(true)
	t0 := time.Now()
	if !run("snap t-call busy\n", nil) {
		t.Fatalf("run:\n%s", out.String())
	}
	if !busyIn("t-call") || time.Since(t0) > snapBusyWait/2 {
		t.Errorf("a page that waits for the person: busy %v after %v", busyIn("t-call"), time.Since(t0))
	}

	defer func(d time.Duration) { snapBusyWait = d }(snapBusyWait)
	snapBusyWait = 200 * time.Millisecond
	if !run("snap t-stuck\n", nil) || !busyIn("t-stuck") || !strings.Contains(out.String(), "t-stuck: the page in front is still busy") {
		t.Errorf("a page busy past the wait: busy %v\n%s", busyIn("t-stuck"), out.String())
	}

	page(false)
	if run("snap t-idle busy\n", nil) || !strings.Contains(out.String(), "not busy") {
		t.Errorf("a busy snapshot of a page not busy:\n%s", out.String())
	}
}

// A snapshot is the same however late after a toast the runner gets to
// it (a loaded machine took tonight's 43-install, accounts and
// 93-nfc-cards pixel snapshots without the toast their baselines held):
// taken at once or 3 s later it shows no toast. One that names the toast
// (snap <name> toast) shows the case's last since the last input either
// way, and none from an earlier case.
func TestSnapshotToastNotTimed(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	dir, snaps := t.TempDir(), t.TempDir()
	b, err := LoadBaselines(dir, "bar-qwerty")
	if err != nil {
		t.Fatal(err)
	}
	b.Update = true
	var out strings.Builder
	r := &Runner{C: c, SnapDir: snaps, Out: &out, Baselines: b}
	step := func(cmd, arg string) {
		t.Helper()
		if err := r.step(cmd, arg); err != nil {
			t.Fatalf("%s %s: %v\n%s", cmd, arg, err, out.String())
		}
	}
	const toast = "Saved to Files"
	snapAfter := func(late time.Duration, name string, flags ...string) string {
		t.Helper()
		step("type", "")
		c.showToast(toast)
		if late > 0 {
			step("sleep", strconv.Itoa(int(late.Milliseconds())))
		}
		step("snap", strings.Join(append([]string{name}, flags...), " "))
		raw, err := os.ReadFile(filepath.Join(snaps, name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	c.Post(func() { c.booted = time.Now().Add(-bootDuration) })
	step("at", "sys.idle 8000")

	now, late := snapAfter(0, "t-now"), snapAfter(3*time.Second, "t-late")
	if now != late || strings.Contains(now, toast) {
		t.Errorf("taken at once:\n%s\ntaken 3 s later:\n%s", now, late)
	}
	now, late = snapAfter(0, "t-now-toast", "toast"), snapAfter(3*time.Second, "t-late-toast", "toast")
	if now != late || !strings.Contains(now, toast) {
		t.Errorf("naming the toast, taken at once:\n%s\ntaken 3 s later:\n%s", now, late)
	}
	if c.toast != nil {
		t.Errorf("the toast held for the snapshot stayed: %+v", c.toast)
	}

	out.Reset()
	c.Post(func() {
		c.booted = time.Now().Add(-bootDuration)
		time.AfterFunc(300*time.Millisecond, func() { c.Post(func() { c.showToast(toast) }) })
	})
	if r.Run("== shows\nwait "+toast+" 8000\n== next\nsnap t-next\nsnap t-next-toast toast\n") || len(r.Cases) != 2 ||
		r.Cases[0].Status != "PASS" || r.Cases[1].Status != "FAIL" || !strings.Contains(r.Cases[1].Message, "no toast in this case") {
		t.Errorf("an earlier case's toast named: %+v\n%s", r.Cases, out.String())
	}
	if raw, err := os.ReadFile(filepath.Join(snaps, "t-next.txt")); err != nil || strings.Contains(string(raw), toast) {
		t.Errorf("an earlier case's toast in the snapshot (%v):\n%s", err, raw)
	}
}

// A restart in place (the factory reset's cases) carries the comparison
// over to the next Shell: its counts, and a difference before the restart
// still fails the case.
func TestSnapshotsAcrossARestart(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	dir, snaps := t.TempDir(), t.TempDir()
	resume := filepath.Join(t.TempDir(), "resume.json")
	const script = "== restart\nsleep 1600\nat sys.idle 8000\nsnap t-before\nshell-restart\nsnap t-after\n"
	runner := func(update bool, out *strings.Builder) *Runner {
		b, err := LoadBaselines(dir, "bar-qwerty")
		if err != nil {
			t.Fatal(err)
		}
		b.Update = update
		return &Runner{C: c, SnapDir: snaps, Out: out, Baselines: b, ResumeFile: resume}
	}
	run := func(update bool) (bool, string, []CaseResult) {
		var out strings.Builder
		r := runner(update, &out)
		r.Restart = func(string) error { return os.ErrProcessDone }
		r.Run(script)
		res, err := LoadResume(resume)
		if err != nil {
			t.Fatal(err)
		}
		out.Reset()
		r = runner(update, &out)
		r.Resume = res
		ok := r.Run(script)
		return ok, out.String(), r.Cases
	}

	if ok, out, _ := run(true); !ok || !strings.Contains(out, "PHONE-SNAPSHOTS: text recorded 2\n") || strings.Contains(out, "NOT-RECORDED") {
		t.Fatalf("recording:\n%s", out)
	}
	before := filepath.Join(dir, "text", "bar-qwerty", "t-before.txt")
	want, err := os.ReadFile(before)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(before, append([]byte("changed\n"), want...), 0o644)
	ok, out, cases := run(false)
	if ok || len(cases) != 1 || cases[0].Status != "FAIL" || !strings.Contains(cases[0].Message, "text t-before") ||
		!strings.Contains(out, "PHONE-SNAPSHOTS: text differ 1, text same 1\n") {
		t.Fatalf("a difference before the restart: %v %+v\n%s", ok, cases, out)
	}
}

// recordingScript: part a's last case fails, as #part phone's store case
// of a student's day did in the serial runs of `make pixel-baselines` on
// 2026-12-17 (the store backend still had what #part store took down), so
// a run in one Shell never reaches part b, which a part's own Shell runs.
const recordingScript = "snap t-boot\n" +
	"#part a\n== a\nat sys.idle 8000\nsnap t-a\n== a-skipped\nrequire-env PHONE_TEST_NEVER_SET\nsnap t-skipped\n" +
	"== a-fails\nwait no such text 200\nsnap t-failed\n" +
	"#part b\n== b\nat sys.idle 8000\nsnap t-b\n"

// recordingBaselines is a baselines directory whose text baselines of
// recordingScript's snapshots t-b, t-skipped and t-failed are old, with one
// of a snapshot the script no longer takes.
func recordingBaselines(t *testing.T) (dir string, file func(name string) string) {
	t.Helper()
	dir = t.TempDir()
	base := filepath.Join(dir, "text", "bar-qwerty")
	_ = os.MkdirAll(base, 0o755)
	for name, text := range map[string]string{"t-b": "stale\n", "t-skipped": "old skipped\n", "t-failed": "old failed\n", "gone": "x"} {
		if err := os.WriteFile(filepath.Join(base, name+".txt"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir, func(name string) string {
		raw, _ := os.ReadFile(filepath.Join(base, name+".txt"))
		return string(raw)
	}
}

// A recording run in one Shell that a failed case ended, or that skipped
// a case, leaves the baselines of the snapshots it did not take as they
// were, and its last lines name them and say why (night pass 477: two
// serial `make pixel-baselines` never reached 99-anti-theft and
// 99-factory-keys and said nothing).
func TestRecordingNamesWhatItDidNotRecord(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	dir, file := recordingBaselines(t)
	b, err := LoadBaselines(dir, "bar-qwerty")
	if err != nil {
		t.Fatal(err)
	}
	b.Update = true
	var out strings.Builder
	r := &Runner{C: c, SnapDir: t.TempDir(), Out: &out, Baselines: b}
	if r.Run(recordingScript) {
		t.Fatalf("a run with a failed case passed:\n%s", out.String())
	}
	want := "PHONE-SNAPSHOTS-NOT-RECORDED: text 3 of 5, their baselines as they were: " +
		"t-skipped (its case was skipped: needs env PHONE_TEST_NEVER_SET), t-failed (its case failed before it), t-b (its case was not reached)\n"
	if !strings.Contains(out.String(), want) {
		t.Errorf("want %q in\n%s", want, out.String())
	}
	if file("t-b") != "stale\n" || file("t-skipped") != "old skipped\n" || file("t-failed") != "old failed\n" {
		t.Errorf("baselines of snapshots not taken changed: %q %q %q", file("t-b"), file("t-skipped"), file("t-failed"))
	}
	if !strings.HasPrefix(file("t-a"), " 00:00 ") || file("gone") != "" {
		t.Errorf("t-a %q not recorded, or the baseline of a snapshot no longer in the script stayed: %q", file("t-a"), file("gone"))
	}
}

// A recording run in parts (phone-shell --update-baselines --parallel)
// records what each part's own Shell takes, the snapshots after a failed
// case of another part too: each part records into a copy of its own,
// the real baselines are left alone until Adopt puts the copies
// together, the boot's snapshot, which both parts take, once. A part that
// took a snapshot otherwise than another is a clash: its baseline stays.
func TestRecordingInParts(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	dir, file := recordingBaselines(t)
	names, err := ScriptParts(recordingScript)
	if err != nil {
		t.Fatal(err)
	}
	var copies []BaselineCopy
	var cases []CaseResult
	for _, name := range names {
		text, err := SelectParts(recordingScript, []string{name})
		if err != nil {
			t.Fatal(err)
		}
		cp := BaselineCopy{Part: name, Dir: t.TempDir()}
		b, err := LoadBaselines(cp.Dir, "bar-qwerty")
		if err != nil {
			t.Fatal(err)
		}
		b.Update, b.Parts = true, true
		var out strings.Builder
		r := &Runner{C: c, SnapDir: t.TempDir(), Out: &out, Baselines: b}
		if r.Run(text) != (name == "b") || strings.Contains(out.String(), "NOT-RECORDED") {
			t.Fatalf("part %s:\n%s", name, out.String())
		}
		copies, cases = append(copies, cp), append(cases, r.Cases...)
	}
	if file("t-b") != "stale\n" || file("gone") != "x" || file("t-a") != "" {
		t.Fatalf("a part recorded into the baselines themselves: t-b %q, gone %q, t-a %q", file("t-b"), file("gone"), file("t-a"))
	}

	b, err := LoadBaselines(dir, "bar-qwerty")
	if err != nil {
		t.Fatal(err)
	}
	recorded, clashes, err := b.Adopt(copies, recordingScript, true)
	if err != nil || clashes != nil {
		t.Fatalf("%v %v", clashes, err)
	}
	if !strings.HasPrefix(file("t-b"), " 00:00 ") || !strings.HasPrefix(file("t-a"), " 00:00 ") || file("t-boot") == "" {
		t.Errorf("not recorded: t-b %q, t-a %q, t-boot %q", file("t-b"), file("t-a"), file("t-boot"))
	}
	if file("t-skipped") != "old skipped\n" || file("t-failed") != "old failed\n" || file("gone") != "" || b.Counts()["text dropped"] != 1 {
		t.Errorf("t-skipped %q, t-failed %q, gone %q, counts %v", file("t-skipped"), file("t-failed"), file("gone"), b.Counts())
	}
	want := []string{"text 2 of 5, their baselines as they were: " +
		"t-skipped (its case was skipped: needs env PHONE_TEST_NEVER_SET), t-failed (its case failed before it)"}
	if got := b.Unrecorded(recordingScript, cases, []string{"text"}, recorded); !slices.Equal(got, want) {
		t.Errorf("unrecorded %q\nwant %q", got, want)
	}

	boot := file("t-boot")
	if err := os.WriteFile(filepath.Join(copies[1].Dir, "text", "bar-qwerty", "t-boot.txt"), []byte("other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	recorded, clashes, err = b.Adopt(copies, recordingScript, true)
	if err != nil || !slices.Equal(clashes, []string{"text t-boot: the parts a and b took it differently"}) || file("t-boot") != boot {
		t.Fatalf("a clash: %q %v, t-boot %q", clashes, err, file("t-boot"))
	}
	if got := b.Unrecorded(recordingScript, cases, []string{"text"}, recorded); len(got) != 1 || !strings.Contains(got[0], "t-boot (the parts took it differently)") {
		t.Errorf("unrecorded %q", got)
	}
}

// Adopt puts the parts' pixel hashes into the manifest of their renderer,
// form factor and fonts, keeping the entries of snapshots no part took,
// dropping (a whole run only) those the script no longer takes, and keeps
// an entry two parts took differently as it was.
func TestAdoptPixelEntries(t *testing.T) {
	dir := t.TempDir()
	rel := filepath.Join("pixel", "fake", "bar-t9.json")
	manifest := func(dir string, snaps map[string]string) {
		t.Helper()
		if err := writeManifest(filepath.Join(dir, rel), pixelManifest{Renderer: "fake", Device: "bar-t9", Snapshots: snaps}); err != nil {
			t.Fatal(err)
		}
	}
	read := func() map[string]string {
		t.Helper()
		var m pixelManifest
		raw, _ := os.ReadFile(filepath.Join(dir, rel))
		if err := json.Unmarshal(raw, &m); err != nil || m.Renderer != "fake" || m.Device != "bar-t9" {
			t.Fatalf("manifest %s (%v)", raw, err)
		}
		return m.Snapshots
	}
	manifest(dir, map[string]string{"t-boot": "old-boot", "t-a": "old-a", "t-skipped": "old-s", "gone": "x"})
	_ = os.MkdirAll(filepath.Join(dir, "text", "bar-t9"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "text", "bar-t9", "gone.txt"), []byte("x"), 0o644)
	a, bb := BaselineCopy{"a", t.TempDir()}, BaselineCopy{"b", t.TempDir()}
	manifest(a.Dir, map[string]string{"t-boot": "boot", "t-a": "new-a"})
	manifest(bb.Dir, map[string]string{"t-boot": "boot2", "t-b": "new-b"})
	load := func() *Baselines {
		b, err := LoadBaselines(dir, "bar-t9")
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	b := load()
	recorded, clashes, err := b.Adopt([]BaselineCopy{a, bb}, "", false)
	want := map[string]string{"t-boot": "old-boot", "t-a": "new-a", "t-b": "new-b", "t-skipped": "old-s", "gone": "x"}
	if err != nil || !slices.Equal(clashes, []string{"pixel t-boot: the parts a and b took it differently (hash boot, boot2)"}) ||
		!maps.Equal(read(), want) || recorded["pixel t-boot"] || !recorded["pixel t-b"] {
		t.Fatalf("some cases, a clash: %q %v %v\n%v", clashes, err, recorded, read())
	}

	manifest(bb.Dir, map[string]string{"t-boot": "boot", "t-b": "new-b"})
	b = load()
	if _, clashes, err = b.Adopt([]BaselineCopy{a, bb}, recordingScript, false); err != nil || clashes != nil {
		t.Fatal(clashes, err)
	}
	want = map[string]string{"t-boot": "boot", "t-a": "new-a", "t-b": "new-b", "t-skipped": "old-s"}
	if !maps.Equal(read(), want) || b.Counts()["pixel dropped"] != 1 {
		t.Errorf("a whole run: %v, counts %v", read(), b.Counts())
	}
	if _, err := os.Stat(filepath.Join(dir, "text", "bar-t9", "gone.txt")); err != nil {
		t.Error("a run that took no text snapshot dropped a text baseline")
	}
}

// A part of a recording run in parts records into a copy of its own what
// its Shell takes, and two parts that took the same snapshot clash unless
// they took it the same: the script's parts take snapshots of their own,
// the boot's (before the first part, every part's) aside.
func TestPartsTakeTheirOwnSnapshots(t *testing.T) {
	by, part := map[string]string{}, ""
	for i, line := range strings.Split(SelftestScript, "\n") {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), partMark); ok {
			part = strings.TrimSpace(name)
			continue
		}
		n, ok := snapName(line)
		if !ok || part == "" {
			continue
		}
		if p, seen := by[n]; seen && p != part {
			t.Errorf("line %d: snapshot %s is taken in the parts %s and %s", i+1, n, p, part)
		}
		by[n] = part
	}
	if len(by) < 100 {
		t.Errorf("only %d snapshots in the parts", len(by))
	}
}

func writeTestPNG(t *testing.T, file string, img image.Image, level png.CompressionLevel) {
	t.Helper()
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: level}).Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Pixel baselines are hashes of the pixels (another encoding of the same
// pixels is the same); a difference fails with an image of it when the
// baseline's PNG is kept, unless its case is one --only added; a form
// factor without baselines is not compared.
func TestPixelBaselines(t *testing.T) {
	dir, pix, imgs := t.TempDir(), t.TempDir(), t.TempDir()
	img := image.NewNRGBA(image.Rect(0, 0, 4, 3))
	for i := range img.Pix {
		img.Pix[i] = 200
	}
	var out strings.Builder
	r := &Runner{Out: &out, GUI: &GUI{info: RendererInfo{Name: "fake-renderer"}}}
	snap := func(device string, update bool, level png.CompressionLevel) {
		t.Helper()
		writeTestPNG(t, filepath.Join(pix, "a.png"), img, level)
		b := &Baselines{Dir: dir, Device: device, Update: update, Images: imgs, PixelDir: pix, counts: map[string]int{}}
		r.Baselines = b
		if err := b.pixelSnap(r, "a"); err != nil {
			t.Fatal(err)
		}
	}

	snap("bar-t9", true, png.DefaultCompression)
	raw, err := os.ReadFile(filepath.Join(dir, "pixel", "fake-renderer", "bar-t9.json"))
	if err != nil || !strings.Contains(string(raw), `"a": "`) {
		t.Fatalf("manifest %s %v", raw, err)
	}
	if _, err := os.Stat(filepath.Join(imgs, "a.png")); err != nil {
		t.Error("the baseline's image not kept")
	}

	snap("bar-t9", false, png.BestCompression)
	if len(r.snapDiffs) != 0 || r.Baselines.counts["pixel same"] != 1 {
		t.Fatalf("the same pixels: %v\n%s", r.snapDiffs, out.String())
	}

	img.SetNRGBA(1, 1, color.NRGBA{255, 255, 255, 255})
	snap("bar-t9", false, png.DefaultCompression)
	if len(r.snapDiffs) != 1 || !strings.Contains(out.String(), "1 pixels differ") {
		t.Fatalf("a changed pixel: %v\n%s", r.snapDiffs, out.String())
	}
	d, err := readPNG(filepath.Join(pix, "diff", "a.png"))
	if err != nil || d.Bounds().Dx() != 3*4+16 || d.Bounds().Dy() != 3 {
		t.Fatalf("diff image %v %v", d, err)
	}
	if c := color.NRGBAModel.Convert(d.At(2*(4+8)+1, 1)).(color.NRGBA); c != (color.NRGBA{255, 0, 0, 255}) {
		t.Errorf("the differing pixel is %v", c)
	}

	r.snapDiffs, r.Only, r.cur = nil, regexp.MustCompile("^selected$"), "added"
	snap("bar-t9", false, png.DefaultCompression)
	if len(r.snapDiffs) != 0 || r.Baselines.counts["pixel not compared (cases --only added)"] != 1 {
		t.Fatalf("a case --only added: %v %v\n%s", r.snapDiffs, r.Baselines.counts, out.String())
	}
	r.Only, r.cur = nil, ""

	r.snapDiffs = nil
	out.Reset()
	snap("communicator", false, png.DefaultCompression)
	if len(r.snapDiffs) != 0 || !strings.Contains(out.String(), "no pixel baselines") {
		t.Fatalf("no baselines here: %v\n%s", r.snapDiffs, out.String())
	}
	if raw, _ := os.ReadFile(filepath.Join(pix, RunManifest)); !strings.Contains(string(raw), `"a": "`) {
		t.Errorf("run manifest %s", raw)
	}
	if got, want := r.Baselines.PixelMissing(), filepath.Join(dir, "pixel", "fake-renderer")+" has none for communicator"; got != want {
		t.Errorf("missing: %q, want %q", got, want)
	}
}

// snapPaint starts, for the Runner, a renderer that calls itself
// phone-paint (TestFakeSnapRenderer: every snapshot the same 2×2 PNG in
// pix), so that its pixel baselines go by this machine's fonts.
func snapPaint(t *testing.T, c *Core, pix string) *GUI {
	t.Helper()
	dir := t.TempDir()
	renderer := filepath.Join(dir, "renderer")
	script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run='^TestFakeSnapRenderer$' -- \"$@\"\n", os.Args[0])
	if err := os.WriteFile(renderer, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PHONE_FAKE_FRAMES", filepath.Join(dir, "frames"))
	t.Setenv("PHONE_FAKE_SNAP_NAME", "phone-paint")
	dev, _ := DeviceByID("bar-t9")
	g, err := StartGUI(c, renderer, dev, "--headless", "--snap-dir", pix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	return g
}

// A compared run whose fonts have no pixel baselines compared nothing and
// passed (CI's runners, night pass 344: "pixel without baselines 142"):
// it fails with a line naming its fonts and the directory's, though its
// cases pass. Only drawing (PIXEL_NO_BASELINES=1, --uncompared-ok) it
// passes as before; with the baselines of its fonts it compares.
func TestPixelBaselinesForOtherFonts(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	dir, pix := t.TempDir(), t.TempDir()
	g := snapPaint(t, c, pix)
	fonts := paintFonts()
	other := "0badf00d"
	if fonts == other {
		other = "89bf499c"
	}
	base := filepath.Join(dir, "pixel", "phone-paint")
	write := func(fonts, sum string) {
		t.Helper()
		if err := writeManifest(filepath.Join(base, "bar-t9-"+fonts+".json"),
			pixelManifest{Renderer: "phone-paint", Device: "bar-t9", Fonts: fonts, Snapshots: map[string]string{"t-idle": sum}}); err != nil {
			t.Fatal(err)
		}
	}
	write(other, "0123456789abcdef0123456789abcdef")
	run := func(drawOnly bool) (bool, string, []CaseResult) {
		t.Helper()
		b, err := LoadBaselines(dir, "bar-t9")
		if err != nil {
			t.Fatal(err)
		}
		b.PixelDir, b.UncomparedOK = pix, drawOnly
		var out strings.Builder
		r := &Runner{C: c, GUI: g, Out: &out, Baselines: b}
		ok := r.Run(snapScript)
		return ok, out.String(), r.Cases
	}

	ok, out, cases := run(false)
	want := fmt.Sprintf("PHONE-SNAPSHOTS-UNCOMPARED: no pixel snapshot compared (1 without baselines, 0 skipped): this run's fonts are %s, %s has bar-t9's for the fonts %s;",
		fonts, base, other)
	if ok || len(cases) != 1 || cases[0].Status != "PASS" || !strings.Contains(out, want) ||
		!strings.Contains(out, "PIXEL_NO_BASELINES=1") || !strings.Contains(out, "PHONE-SELFTEST-RESULT: FAIL (1/1 cases)") {
		t.Fatalf("no baselines for this run's fonts: %v %+v, want %q in\n%s", ok, cases, want, out)
	}

	ok, out, _ = run(true)
	if !ok || !strings.Contains(out, "PHONE-SNAPSHOTS: pixel without baselines 1\n") || strings.Contains(out, "UNCOMPARED") {
		t.Fatalf("only drawing:\n%s", out)
	}

	var m pixelManifest
	raw, _ := os.ReadFile(filepath.Join(pix, RunManifest))
	if err := json.Unmarshal(raw, &m); err != nil || m.Fonts != fonts || m.Snapshots["t-idle"] == "" {
		t.Fatalf("run manifest %s (%v)", raw, err)
	}
	write(fonts, m.Snapshots["t-idle"])
	if ok, out, _ = run(false); !ok || !strings.Contains(out, "PHONE-SNAPSHOTS: pixel same 1\n") || strings.Contains(out, "UNCOMPARED") {
		t.Fatalf("the baselines of this run's fonts:\n%s", out)
	}
	write(fonts, "0123456789abcdef0123456789abcdef")
	if ok, out, _ = run(false); ok || !strings.Contains(out, "SNAPSHOT-DIFF: pixel t-idle") || strings.Contains(out, "UNCOMPARED") {
		t.Fatalf("a different snapshot:\n%s", out)
	}
}

// Uncompared fails a kind of snapshot none of which was compared: for want
// of pixel baselines, or, in a whole run, every one skipped.
func TestUncompared(t *testing.T) {
	const missing = "this run's fonts are af8618ca, d has bar-t9's for the fonts 89bf499c"
	for _, c := range []struct {
		counts map[string]int
		whole  bool
		want   string
	}{
		{map[string]int{"pixel same": 1, "pixel not compared": 12}, true, ""},
		{map[string]int{"pixel differ": 1, "pixel not compared": 12}, true, ""},
		{map[string]int{"pixel not compared": 12, "pixel without baselines": 142}, true,
			"no pixel snapshot compared (142 without baselines, 12 skipped): " + missing + "; make pixel-baselines records them (to only draw:"},
		{map[string]int{"pixel without baselines": 3}, false, "no pixel snapshot compared (3 without baselines, 0 skipped): " + missing},
		{map[string]int{"pixel not compared": 12}, true, "no pixel snapshot compared: unstable.txt skips all 12 (to only draw:"},
		{map[string]int{"pixel not compared": 12}, false, ""},
		{map[string]int{"text same": 140, "pixel without baselines": 3}, true, "no pixel snapshot compared (3 without"},
		{map[string]int{"text not compared": 2, "pixel without baselines": 3}, true, "no text snapshot compared: unstable.txt skips all 2; no pixel snapshot compared (3 without"},
		{map[string]int{}, true, ""},
	} {
		got := Uncompared(c.counts, missing, c.whole)
		if c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("%v (whole %v): %q, want %q", c.counts, c.whole, got, c.want)
		}
	}
}

// Another release of the fonts phone-paint finds is another set of pixel
// baselines.
func TestPaintFonts(t *testing.T) {
	if !alone(t) {
		return
	}
	dir := t.TempDir()
	t.Setenv("PHONE_PAINT_FONTS", dir)
	font := filepath.Join(dir, "NotoSansCJK-Regular.ttc")
	_ = os.WriteFile(font, []byte("one"), 0o644)
	a := paintFonts()
	if b := paintFonts(); a != b || len(a) != 8 {
		t.Fatalf("%q %q", a, b)
	}
	_ = os.WriteFile(font, []byte("two"), 0o644)
	b := paintFonts()
	if b == a {
		t.Error("the same fingerprint for other fonts")
	}
	emoji := filepath.Join(dir, paintEmojiFile)
	_ = os.WriteFile(emoji, []byte("one"), 0o644)
	c := paintFonts()
	_ = os.WriteFile(emoji, []byte("two"), 0o644)
	if d := paintFonts(); c == b || d == c {
		t.Errorf("the emoji font found: %q, another one %q; without it %q", c, d, b)
	}
}

// paintFonts looks for the fonts where phone-paint does.
func TestPaintFontsLookWherePaintDoes(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "paint", "src", "canvas.rs"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range append(append([]string{"PHONE_PAINT_FONTS", "NotoSansCJK-Regular", "NotoSansCJK-Bold", paintEmojiFile, paintEmoji}, paintFontDirs...), paintFallbacks...) {
		if !strings.Contains(string(raw), strconv.Quote(s)) {
			t.Errorf("paint/src/canvas.rs no longer names %q", s)
		}
	}
}
