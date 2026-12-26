package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/statefile"
)

// A case that fails leaves none of Settings' changes to the runs after it
// on the same state directory, as the emulator's servicepaths test runs
// five headless selftests on /var/lib/phone (night pass 512: a failed
// video case left developer mode on, and the next run's pay sample refused
// to pay). Here the first Shell's case turns developer mode and vibrate
// mode on and fails; the second Shell, on the same state, runs a case that
// needs developer mode off: with a lock-screen PIN set, turning it on asks
// for the PIN. Before, that case failed: developer mode was on already,
// and nothing asked.
func TestFailedCaseLeavesNoSettingsToTheNextRun(t *testing.T) {
	if !alone(t) {
		return
	}
	p := newKeepPhone(t)
	c, stop := p.core()
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	if r.Run("== turns developer mode on and fails\nsetting developer_mode 1\nsetting silent 1\nwait not-on-the-screen 50\n") {
		t.Fatalf("passed:\n%s", out.String())
	}
	if want := "  settings: developer_mode, silent put back as the part found them (the case did not run to its end): <nil>\n"; !strings.Contains(out.String(), want) {
		t.Errorf("no %q:\n%s", want, out.String())
	}
	stop()

	c, _ = p.core()
	if c.settings.DeveloperMode || c.settings.Silent {
		t.Errorf("the next Shell starts with developer mode %v, vibrate mode %v", c.settings.DeveloperMode, c.settings.Silent)
	}
	out.Reset()
	r = &Runner{C: c, Out: &out, Scale: raceScale}
	ask := tr.T("Turn on developer mode")
	if !r.Run("== needs developer mode off\nlock-pin 2468\nsetting developer_mode 1\nwait " + ask + " 3000\ntype 2468\nkey enter\ngone " + ask +
		" 3000\nsetting developer_mode 0\n") {
		t.Errorf("the next run failed:\n%s", out.String())
	}
}

// Where the cases that put a setting back do not run, the part's end puts
// it back: those an --only run leaves out, and after a part that leaves it
// changed (which fails its last case), so the next part starts as the
// part before found it. A setting a case leaves for the next case of its
// part still reaches it.
func TestPartEndPutsTheSettingsBack(t *testing.T) {
	if !alone(t) {
		return
	}
	const (
		on      = "== turns it on\nsetting developer_mode 1\n"
		relies  = "== relies on it\nsetting stay_awake 1\nsetting stay_awake 0\nsetting developer_mode 0\n"
		back    = "  settings: developer_mode put back as the part found them (#part a ends): <nil>\n"
		leftOff = "#part a leaves setting developer_mode: true (a fresh boot: false)"
	)
	for _, s := range []struct {
		name, script, only, cases string
		back                      bool
	}{
		{"carried to the part's next case", "sleep 10\n#part a\n" + on + relies + "#part b\n== b1\nsleep 10\n", "",
			"turns it on PASS, relies on it PASS, b1 PASS", false},
		{"the case that puts it back left out", "sleep 10\n#part a\n" + on + relies + "#part b\n== b1\nsleep 10\n", "turns it on|b1",
			"turns it on PASS, relies on it SKIP, b1 PASS", true},
		{"left by the part", "sleep 10\n#part a\n" + on + "#part b\n== b1\nsleep 10\n", "",
			"turns it on FAIL, b1 PASS", true},
	} {
		t.Run(s.name, func(t *testing.T) {
			c := snapCore(t)
			var out strings.Builder
			r := &Runner{C: c, Out: &out}
			if s.only != "" {
				r.Only = regexp.MustCompile(s.only)
			}
			r.Run(s.script)
			if got := caseLine(r.Cases); got != s.cases {
				t.Fatalf("cases %s, want %s\n%s", got, s.cases, out.String())
			}
			if strings.Contains(out.String(), back) != s.back {
				t.Errorf("put back at the part's end %v, want %v:\n%s", !s.back, s.back, out.String())
			}
			if s.back && !strings.Contains(out.String(), leftOff) {
				t.Errorf("no %q:\n%s", leftOff, out.String())
			}
			var kept sysSettings
			raw, err := os.ReadFile(c.settingsPath())
			if err == nil {
				err = json.Unmarshal(raw, &kept)
			}
			if c.settings.DeveloperMode || err != nil || kept.DeveloperMode {
				t.Errorf("developer mode %v at the end, %v in %s (%v)", c.settings.DeveloperMode, kept.DeveloperMode, c.settingsPath(), err)
			}
		})
	}
}

// What the phone learns or makes up by itself stays as it is: the SIM's
// country, the hotspot's name. Developer mode goes through its switch,
// its options with it; a change of those alone puts nothing back.
func TestSettingsBackKeepsWhatThePhoneLearns(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	found := c.settings.clone()
	r.partSettings = &found
	c.settings.SimRegion, c.settings.HotspotSSID = "CN", "Kario-1234"
	r.settingsBack("learned")
	if out.Len() > 0 {
		t.Errorf("put back what the phone learned:\n%s", out.String())
	}
	c.settings.DeveloperMode, c.settings.StayAwake, c.settings.Silent = true, true, true
	r.settingsBack("changed")
	if want := "  settings: developer_mode, silent, stay_awake put back as the part found them (changed): <nil>\n"; out.String() != want {
		t.Errorf("said %q, want %q", out.String(), want)
	}
	s := c.settings
	if s.DeveloperMode || s.StayAwake || s.Silent || s.SimRegion != "CN" || s.HotspotSSID != "Kario-1234" {
		t.Errorf("developer mode %v, stay awake %v, vibrate %v, SIM region %q, hotspot %q", s.DeveloperMode, s.StayAwake, s.Silent, s.SimRegion, s.HotspotSSID)
	}
}

// A Shell that goes on with a case after a restart in place (Resume) puts
// back the settings as the part found them before the restart, not as the
// case had left them by then.
func TestSettingsBackAfterARestart(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	found := c.settings.clone()
	c.settings.DeveloperMode = true
	var out strings.Builder
	r := &Runner{C: c, Out: &out, Resume: &Resume{Line: 2, Case: "turns it on", PartSettings: &found}}
	if r.Run("== turns it on\nsetting developer_mode 1\nwait not-on-the-screen 50\n") {
		t.Fatalf("passed:\n%s", out.String())
	}
	if c.settings.DeveloperMode {
		t.Errorf("developer mode left on:\n%s", out.String())
	}
}

// killedCaseEnv names the directory a child of
// TestKilledCaseLeavesNoSettingsToTheNextSelftest runs its Shell in, until
// it is killed in a case.
const killedCaseEnv = "KARIO_TEST_KILLED_CASE"

// A Shell killed in a case (the watchdog, the OOM killer, the emulator's
// timeout) gets to neither the case's end nor the part's, which put the
// settings back. The next selftest on its state directory starts from the
// settings the killed run's part found, as phone-shell starts it
// (SettingsBackAtStart before the Shell reads them); a run that ends
// leaves no record. Before, the next Shell started with the developer
// mode and vibrate mode the killed case had turned on.
func TestKilledCaseLeavesNoSettingsToTheNextSelftest(t *testing.T) {
	if root := os.Getenv(killedCaseEnv); root != "" {
		c := sharedStateCore(t, root, "run1")
		(&Runner{C: c, Out: os.Stdout}).Run("== turns developer mode on and is killed\nsetting developer_mode 1\nsetting silent 1\nwait not-on-the-screen 600000\n")
		t.Error("the case ran to its end")
		return
	}
	if !alone(t) {
		return
	}
	root, err := os.MkdirTemp("", "casekill-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	state := filepath.Join(root, "state")
	path := statefile.Moved(filepath.Join(state, "settings.json"), filepath.Join(state, "shell", "settings.json"))
	left := func() (s sysSettings) {
		_, _ = statefile.ReadJSON(path, &s)
		return s
	}
	cmd := childCmd(t, nil, killedCaseEnv+"="+root)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := StartProcess(cmd); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	for t0 := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		if s := left(); s.DeveloperMode && s.Silent {
			break
		}
		select {
		case err := <-exited:
			t.Fatalf("the Shell ended before it was killed (%v):\n%s", err, out.String())
		default:
		}
		if time.Since(t0) > raceScale*time.Minute {
			_ = cmd.Process.Kill()
			<-exited
			t.Fatalf("the case did not turn developer mode and vibrate mode on:\n%s", out.String())
		}
	}
	_ = cmd.Process.Kill()
	<-exited
	var rec sysSettings
	if _, err := statefile.ReadJSON(settingsRecord(state), &rec); err != nil || rec.DeveloperMode || rec.Silent {
		t.Fatalf("the killed run's record: %v, developer mode %v, vibrate mode %v\n%s", err, rec.DeveloperMode, rec.Silent, out.String())
	}

	var said []string
	SettingsBackAtStart(state, func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) })
	want := "settings: developer_mode, silent put back as the part found them (a selftest on " + state + " did not end): <nil>"
	if len(said) != 1 || said[0] != want {
		t.Errorf("said %q, want %q", said, want)
	}
	c := sharedStateCore(t, root, "run2")
	if c.settings.DeveloperMode || c.settings.Silent {
		t.Errorf("the next Shell starts with developer mode %v, vibrate mode %v", c.settings.DeveloperMode, c.settings.Silent)
	}
	var next strings.Builder
	if !(&Runner{C: c, Out: &next}).Run("== runs to its end\nsetting silent 1\nsetting silent 0\n") {
		t.Errorf("the next run failed:\n%s", next.String())
	}
	if _, err := os.Lstat(settingsRecord(state)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a run that ended left its record (%v)", err)
	}
}

// sharedStateCore is a Shell on root's state directory, with the run
// directory run in root, as snapCore's but for the directory: a Shell
// after it goes on with that state.
func sharedStateCore(t *testing.T, root, run string) *Core {
	t.Helper()
	app := filepath.Join(root, "apps", "test.still")
	_ = os.MkdirAll(app, 0o755)
	_ = os.MkdirAll(filepath.Join(root, run), 0o700)
	if err := os.WriteFile(filepath.Join(app, "manifest.json"), []byte(`{"id":"test.still","name":"Still","exec":"none"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := New(Config{W: 40, H: 24, AppsDir: filepath.Join(root, "apps"), AppBinDir: filepath.Join(root, "bin"), RunDir: filepath.Join(root, run),
		StateDir: filepath.Join(root, "state"), FreezeAfter: -1, Log: testLog(t)})
	if err != nil {
		t.Fatal(err)
	}
	jobsWritten(t, c)
	t.Cleanup(c.Shutdown)
	return c
}

// The record lasts as long as the run: a run that ends leaves none, its
// last case passed or failed (whose end put the settings back), in one
// part or several.
func TestSettingsRecordGoesWithTheRun(t *testing.T) {
	if !alone(t) {
		return
	}
	for _, s := range []struct{ name, script string }{
		{"passes", "== on and off\nsetting developer_mode 1\nsetting developer_mode 0\n"},
		{"fails", "== on and fails\nsetting developer_mode 1\nwait not-on-the-screen 50\n"},
		{"parts", "#part a\n== a\nsleep 10\n#part b\n== b on and off\nsetting silent 1\nsetting silent 0\n#part a\n== a again\nsleep 10\n"},
	} {
		t.Run(s.name, func(t *testing.T) {
			c := snapCore(t)
			var out strings.Builder
			(&Runner{C: c, Out: &out}).Run(s.script)
			if _, err := os.Lstat(settingsRecord(c.cfg.StateDir)); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the record left (%v):\n%s", err, out.String())
			}
			if c.settings.DeveloperMode || c.settings.Silent {
				t.Errorf("developer mode %v, vibrate mode %v at the end:\n%s", c.settings.DeveloperMode, c.settings.Silent, out.String())
			}
		})
	}
}

// SettingsBackAtStart without a record does nothing; with one, it writes
// back what differs but what the phone learned since, or says nothing
// differs, in one line, and the record goes.
func TestSettingsBackAtStart(t *testing.T) {
	state := t.TempDir()
	path, rec := filepath.Join(state, "settings.json"), settingsRecord(state)
	write := func(p string, s sysSettings) {
		t.Helper()
		raw, _ := json.Marshal(s)
		if err := statefile.Write(p, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	back := func() (said []string, now sysSettings) {
		SettingsBackAtStart(state, func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) })
		now = defaultSettings()
		if _, err := statefile.ReadJSON(path, &now); err != nil {
			t.Fatal(err)
		}
		return said, now
	}
	found := defaultSettings()
	left := found.clone()
	left.DeveloperMode, left.StayAwake, left.SimRegion = true, true, "CN"
	write(path, left)

	if said, now := back(); len(said) > 0 || !now.DeveloperMode {
		t.Errorf("without a record: said %q, developer mode %v", said, now.DeveloperMode)
	}
	write(rec, found)
	said, now := back()
	why := "(a selftest on " + state + " did not end)"
	if want := "settings: developer_mode, stay_awake put back as the part found them " + why + ": <nil>"; len(said) != 1 || said[0] != want {
		t.Errorf("said %q, want %q", said, want)
	}
	if now.DeveloperMode || now.StayAwake || now.SimRegion != "CN" {
		t.Errorf("developer mode %v, stay awake %v, SIM region %q", now.DeveloperMode, now.StayAwake, now.SimRegion)
	}
	if fileExists(rec) {
		t.Error("the record stays after the settings went back")
	}
	write(rec, found)
	if said, _ := back(); len(said) != 1 || said[0] != "settings: as the part found them "+why {
		t.Errorf("with nothing to put back said %q", said)
	}
	if fileExists(rec) {
		t.Error("the record stays with nothing to put back")
	}
}
