package shell

import (
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// reportsCore is a Shell with Settings and an app that takes files, its
// state and run directories its own.
func reportsCore(t *testing.T, dir string) *Core {
	t.Helper()
	app := func(id, name string, share ...string) *App {
		return &App{M: &Manifest{ID: id, Name: name, Share: share}, out: make(chan outbound, 64)}
	}
	c := &Core{log: log.New(io.Discard, "", 0), cfg: Config{StateDir: filepath.Join(dir, "state"), RunDir: filepath.Join(dir, "run")},
		ev: make(chan func(), 64), settings: defaultSettings(),
		apps: []*App{app(appSettings, "Settings"), app("com.example.mail", "Mail", "file"), app("com.example.a", "Alpha")}}
	_ = os.MkdirAll(c.cfg.RunDir, 0o700)
	c.files = openFiles(filepath.Join(c.cfg.StateDir, "files"), t.Logf)
	c.sys = &App{M: &Manifest{ID: "system"}, system: true}
	t.Cleanup(func() { crashesWritten(t, c) })
	return c
}

// reportsWritten waits for the reports' files as a Shell's Shutdown does,
// but as long as their fsyncs take on a loaded disk (seconds each).
func reportsWritten(t *testing.T, c *Core) {
	t.Helper()
	w := &c.reports.w
	w.flush(raceScale * time.Minute)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.writing {
		t.Fatal("the reports' files not written in a minute")
	}
}

func TestReportScrub(t *testing.T) {
	for in, want := range map[string]string{
		"sms to +86 138 0013 8000 failed":                                "sms to <number> failed",
		"imei 490154203237518 read":                                      "imei <number> read",
		"account bob.smith@example.com signed in":                        "account <email> signed in",
		"fetch https://dav.example.com/u/bob?token=abc failed":           "fetch <link> failed",
		"lease 192.168.1.23 from 192.168.1.1":                            "lease <address> from <address>",
		"peer aa:bb:cc:dd:ee:ff paired":                                  "peer <address> paired",
		"route fe80::1:2:3:4 up":                                         "route <address> up",
		`hotspot: network name "Bob's phone"`:                            `hotspot: network name "…"`,
		"group “Family” saved":                                           `group "…" saved`,
		"2026-11-30T10:45:12+0800 renderer: SIGSEGV at 0x7f3a12345678":   "2026-11-30T10:45:12+0800 renderer: SIGSEGV at 0x7f3a12345678",
		"2026/11/30 10:45:12 app com.phone.music exited (exit status 2)": "2026/11/30 10:45:12 app com.phone.music exited (exit status 2)",
	} {
		if got := scrub(in); got != want {
			t.Errorf("scrub(%q) = %q, want %q", in, got, want)
		}
	}
	if got := scrub(strings.Repeat("x", 300)); len([]rune(got)) != reportLineRunes+1 {
		t.Errorf("a long line kept %d runes", len([]rune(got)))
	}
}

// Of a process's log only the lines of a stack trace go in, a Go frame's
// arguments (values from memory) left out; what the app printed does not.
func TestReportCodeLines(t *testing.T) {
	log := []string{
		"draft saved: Dear Alice, meet me at 5",
		"panic: runtime error: index out of range [5] with length 3",
		"",
		"goroutine 1 [running]:",
		"main.(*app).send(0xc000123450, {0xc0000a2000, 0x1d})",
		"\t/src/apps/messages/main.go:812 +0x1a4",
		"github.com/kario-os/kario/sdk.(*App).Run[...](0xc0001)",
		"created by main.main in goroutine 1",
		"TypeError: cannot read property 'name' of undefined (user Alice)",
		"    at render (main.js:12:3)",
	}
	want := []string{
		"panic: runtime error: index out of range [5] with length 3",
		"goroutine 1 [running]:",
		"main.(*app).send(…)",
		"\t/src/apps/messages/main.go:812 +0x1a4",
		"github.com/kario-os/kario/sdk.(*App).Run[...](…)",
		"created by main.main in goroutine 1",
		"    at render (main.js:12:3)",
	}
	if got := codeLines(log); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("code lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// An app's crash leaves a report without what the app printed; the same
// crash again counts on it; a quiet notification in Settings' name tells
// of the new ones, and a restarted Shell finds them without telling again.
func TestReportsOfAppCrashes(t *testing.T) {
	dir := t.TempDir()
	c := reportsCore(t, dir)
	a := c.appByID("com.example.a")
	a.M.Version = "1.2"
	_ = os.WriteFile(filepath.Join(c.cfg.RunDir, a.M.ID+".log"), []byte("note for Alice: 13800138000\npanic: boom\n\ngoroutine 1 [running]:\nmain.main()\n\t/src/main.go:9 +0x1d\n"), 0o600)
	c.recordCrash(a, "exit status 2")
	reps := c.Reports()
	if len(reps) != 1 {
		t.Fatalf("%d reports", len(reps))
	}
	r := reps[0]
	if r.Kind != reportCrash || r.Who != reportApp || r.Name != a.M.ID || r.AppVersion != "1.2" || r.Reason != "exit status 2" || r.System != SystemVersion || r.Count != 1 {
		t.Fatalf("report %+v", r)
	}
	if got := strings.Join(r.Log, "\n"); strings.Contains(got, "Alice") || !strings.Contains(got, "main.main(…)") {
		t.Fatalf("the app's log in the report:\n%s", got)
	}
	n := c.reportsNotif()
	if n == nil || n.n.Title != tr.T("“%s” crashed", "Alpha") || len(n.n.Actions) != 2 || c.banner != nil || c.unseen() != 1 {
		t.Fatalf("notification %+v, banner %v", n, c.banner)
	}

	c.recordCrash(a, "exit status 2")
	if reps := c.Reports(); len(reps) != 1 || reps[0].Count != 2 {
		t.Fatalf("the same crash again: %+v", reps)
	}
	c.recordCrash(a, "signal: segmentation fault")
	if reps := c.Reports(); len(reps) != 2 {
		t.Fatalf("another crash: %d reports", len(reps))
	}
	if n := c.reportsNotif(); n.n.Title != tr.T("%d problem reports", 2) || len(c.NotifiedReports()) != 2 {
		t.Fatalf("notification %q of %v", n.n.Title, c.NotifiedReports())
	}
	c.clockSkew = reportMerge + time.Minute
	c.recordCrash(a, "exit status 2")
	if reps := c.Reports(); len(reps) != 3 {
		t.Fatalf("the same crash after %s: %d reports", reportMerge, len(reps))
	}

	reportsWritten(t, c)
	again := reportsCore(t, dir)
	again.reportsAtStart()
	if reps := again.Reports(); len(reps) != 3 || reps[0].Count != 2 || again.reportsNotif() != nil {
		t.Fatalf("after a restart: %d reports, notification %v", len(reps), again.reportsNotif())
	}
	for range maxReports + 3 {
		again.clockSkew += reportMerge
		again.recordCrash(a, "exit status 3")
	}
	reportsWritten(t, again)
	files, _ := filepath.Glob(filepath.Join(again.reportDir(), "*.json"))
	if len(again.Reports()) != maxReports || len(files) != maxReports {
		t.Fatalf("%d reports kept, %d files", len(again.Reports()), len(files))
	}
}

// A report the previous Shell wrote as its loop stuck, and no
// notification told of (it was aborted first), is told of at the start.
func TestReportsLeftByThePreviousShell(t *testing.T) {
	dir := t.TempDir()
	c := reportsCore(t, dir)
	_ = os.WriteFile(filepath.Join(c.cfg.RunDir, "shell.log"), []byte("radio: joined \"Home 5G\"\nsleep: woke (irq 121)\n"), 0o600)
	r, err := c.loopHangReport(6*time.Second, "the loop's goroutine [syscall] os.ReadFile < shell.(*Core).readSensor")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.Log, "\n"); strings.Contains(got, "Home 5G") || !strings.Contains(got, "readSensor") || !strings.Contains(got, "irq 121") {
		t.Fatalf("hang report's log:\n%s", got)
	}
	next := reportsCore(t, dir)
	next.KeepCrashOutput()
	if reps := next.Reports(); len(reps) != 1 || reps[0].Who != reportShell || reps[0].Kind != reportHang {
		t.Fatalf("reports %+v", reps)
	}
	if n := next.reportsNotif(); n == nil || n.n.Title != tr.T("The system stopped responding") {
		t.Fatalf("notification %+v", n)
	}
	// The same stuck loop again, its report listed once the loop turned:
	// counted on the first. A hang report's id is the millisecond it was
	// written in; on a phone the next comes seconds later.
	for time.Now().UnixMilli() <= r.ID {
		time.Sleep(time.Millisecond)
	}
	r2, _ := next.loopHangReport(7*time.Second, "elsewhere")
	next.adoptReport(r2)
	reportsWritten(t, next)
	files, _ := filepath.Glob(filepath.Join(next.reportDir(), "*.json"))
	if reps := next.Reports(); len(reps) != 1 || reps[0].Count != 2 || len(files) != 1 {
		t.Fatalf("%d reports (%+v), %d files", len(reps), reps, len(files))
	}
}

// The Shell's own panic, written by the Go runtime as it died, is a
// report of the next Shell: the panic's line scrubbed and its frames.
func TestReportOfTheShellsOwnCrash(t *testing.T) {
	if dir := os.Getenv("KARIO_REPORT_CRASH_DIR"); dir != "" {
		c := reportsCore(t, dir)
		c.KeepCrashOutput()
		panic("dialling +86 138 0013 8000 failed")
	}
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run", "^TestReportOfTheShellsOwnCrash$")
	cmd.Env = append(os.Environ(), "KARIO_REPORT_CRASH_DIR="+dir)
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "panic: dialling") {
		t.Fatalf("the child did not crash: %v\n%s", err, out)
	}
	c := reportsCore(t, dir)
	c.KeepCrashOutput()
	reps := c.Reports()
	if len(reps) != 1 {
		t.Fatalf("%d reports", len(reps))
	}
	r := reps[0]
	// The test's runner recovers and panics again: Go says so after it.
	if r.Who != reportShell || r.Kind != reportCrash || !strings.HasPrefix(r.Reason, "panic: dialling <number> failed") {
		t.Fatalf("report %+v", r)
	}
	if got := strings.Join(r.Log, "\n"); !strings.Contains(got, "TestReportOfTheShellsOwnCrash(…)") || strings.Contains(got, "138") {
		t.Fatalf("crash report's log:\n%s", got)
	}
	if n := c.reportsNotif(); n == nil || n.n.Title != tr.T("The system restarted after a crash") {
		t.Fatalf("notification %+v", n)
	}
	// This Shell's crash output starts empty: a clean start is no report.
	if raw, err := os.ReadFile(filepath.Join(c.reportDir(), shellCrashFile)); err != nil || len(raw) != 0 {
		t.Fatalf("crash output %q, %v", raw, err)
	}
}

// A renderer that died: how it ended and the end of its log, scrubbed.
func TestReportOfARendererCrash(t *testing.T) {
	dir := t.TempDir()
	c := reportsCore(t, dir)
	_ = os.WriteFile(filepath.Join(c.cfg.RunDir, "gui.log"), []byte("kms: page flip timed out\nthread 'main' panicked at src/kms.rs:310:9\n"), 0o600)
	g := &GUI{cmd: exec.Command("sh", "-c", "ulimit -c 0; kill -SEGV $$")}
	if err := g.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c.rendererCrashed("/usr/lib/phone/renderer", g.exitReason(5*time.Second))
	reps := c.Reports()
	if len(reps) != 1 || reps[0].Who != reportRenderer || reps[0].Name != "renderer" || !strings.HasPrefix(reps[0].Reason, "signal: segmentation fault") ||
		!strings.Contains(strings.Join(reps[0].Log, "\n"), "src/kms.rs:310:9") {
		t.Fatalf("reports %+v", reps)
	}
}

// An app that does not answer: the ANR dialog, and a report.
func TestReportOfAnANR(t *testing.T) {
	c, a, rd, app := anrRig(t)
	_ = c.onLoop(func() error { c.probe(a); return nil })
	nextPing(t, rd, app)
	until(t, c, "the ANR dialog", func() bool { return anrShown(c) })
	var reps []Report
	_ = c.onLoop(func() error { reps = append(reps, c.Reports()...); return nil })
	if len(reps) != 1 || reps[0].Kind != reportHang || reps[0].Name != "test.slow" {
		t.Fatalf("reports %+v", reps)
	}
}

// Saved once into Files (what a trusted computer gets over USB), shared
// from there through the share sheet, deleted with its file kept.
func TestReportSaveShareDelete(t *testing.T) {
	dir := t.TempDir()
	c := reportsCore(t, dir)
	a := c.appByID("com.example.a")
	_ = os.WriteFile(filepath.Join(c.cfg.RunDir, a.M.ID+".log"), []byte("secret 13800138000\n"), 0o600)
	c.recordCrash(a, "exit status 2")
	id := float64(c.Reports()[0].ID)
	if err := c.settingsSet(ui.SettingReportSave, id); err != nil {
		t.Fatal(err)
	}
	if len(c.files.Items) != 1 {
		t.Fatalf("%d files", len(c.files.Items))
	}
	f := c.files.Items[0]
	raw, _ := os.ReadFile(c.files.path(f))
	if !strings.HasPrefix(f.Name, "kario-report-") || !strings.HasSuffix(f.Name, "-app-crash.txt") ||
		!strings.Contains(string(raw), "Kario problem report") || !strings.Contains(string(raw), "exit status 2") || strings.Contains(string(raw), "13800138000") {
		t.Fatalf("file %s:\n%s", f.Name, raw)
	}
	if err := c.settingsSet(ui.SettingReportShare, id); err != nil {
		t.Fatal(err)
	}
	o, ok := c.topOverlay().(*shareOverlay)
	if !ok || len(c.files.Items) != 1 || len(o.targets) != 1 || o.targets[0].M.ID != "com.example.mail" {
		t.Fatalf("share: %d files, overlay %T", len(c.files.Items), c.topOverlay())
	}
	c.popOverlay(o)
	if err := c.settingsSet(ui.SettingReportDelete, id); err != nil {
		t.Fatal(err)
	}
	reportsWritten(t, c)
	files, _ := filepath.Glob(filepath.Join(c.reportDir(), "*.json"))
	if len(c.Reports()) != 0 || len(files) != 0 || c.reportsNotif() != nil || len(c.files.Items) != 1 {
		t.Fatalf("after delete: %d reports, %d report files, notification %v, %d files", len(c.Reports()), len(files), c.reportsNotif(), len(c.files.Items))
	}
	if err := c.settingsSet(ui.SettingReportSave, id); err == nil {
		t.Fatal("saved a deleted report")
	}
}

// The notification's save puts every report it tells of into one file.
func TestReportsNotificationSave(t *testing.T) {
	c := reportsCore(t, t.TempDir())
	a := c.appByID("com.example.a")
	c.recordCrash(a, "exit status 2")
	c.rendererCrashed("/usr/lib/phone/renderer", "signal: aborted")
	n := c.reportsNotif()
	if n == nil {
		t.Fatal("no notification")
	}
	c.sendNotifAction(n, "save", "")
	if c.reportsNotif() != nil || len(c.files.Items) != 1 || !strings.HasPrefix(c.files.Items[0].Name, "kario-reports-") {
		t.Fatalf("notification %v, files %+v", c.reportsNotif(), c.files.Items)
	}
	raw, _ := os.ReadFile(c.files.path(c.files.Items[0]))
	if strings.Count(string(raw), "Kario problem report ") != 2 {
		t.Fatalf("file:\n%s", raw)
	}
}
