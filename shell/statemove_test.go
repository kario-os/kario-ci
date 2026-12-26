package shell

import (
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
	"time"

	"github.com/kario-os/kario/hal/powerlog"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/statefile/statefiletest"
)

// stateCore is a Shell started (New) on the state directory state, and its
// log.
func stateCore(t *testing.T, state string) (*Core, *tailLog) {
	t.Helper()
	apps := t.TempDir()
	_ = os.MkdirAll(filepath.Join(apps, "sys"), 0o755)
	_ = os.WriteFile(filepath.Join(apps, "sys", "manifest.json"), []byte(`{"id": "com.test.sys", "name": "Sys", "exec": "true"}`), 0o644)
	l := &tailLog{}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(l.String())
		}
	})
	c, err := New(Config{W: 40, H: 24, AppsDir: apps, RunDir: t.TempDir(), StateDir: state, Log: l})
	if err != nil {
		t.Fatal(err)
	}
	return c, l
}

const (
	topSettings    = `{"clock_12h": true, "ring_volume": 0.5}`
	topSettingsBak = `{"clock_12h": true}`
	topCrashes     = `[{"time": "2026-12-01T10:00:00Z", "app": "com.test.sys", "name": "Sys", "reason": "killed by signal 11"}]`
	topTemp        = ".settings.json.123.tmp"
)

// topFiles writes into state the Shell's files at its top as an older
// Shell left them, with a temporary file of a writer killed in mid-write.
func topFiles(t *testing.T, state, settings string) {
	t.Helper()
	for name, data := range map[string]string{"settings.json": settings, "settings.json" + statefile.Bak: topSettingsBak, "crashes.json": topCrashes, topTemp: "{"} {
		if err := os.WriteFile(filepath.Join(state, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(state, topTemp), old, old); err != nil {
		t.Fatal(err)
	}
}

func fileIs(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Errorf("%s: %q, %v; want %q", path, got, err, want)
	}
}

func noFile(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s is there: %v", path, err)
	}
}

// settingsIn are the settings the file at path holds.
func settingsIn(t *testing.T, path string) sysSettings {
	t.Helper()
	var s sysSettings
	raw, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(raw, &s)
	}
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return s
}

// On a phone whose data is not encrypted (every board today, the 6T among
// them) the Shell's files stay at the state directory's top, where it
// reads and writes them as before, and none moves.
func TestShellStateStaysWithoutEncryption(t *testing.T) {
	state := t.TempDir()
	topFiles(t, state, topSettings)
	c, l := stateCore(t, state)
	if got, want := c.settingsPath(), filepath.Join(state, "settings.json"); got != want {
		t.Fatalf("the settings are at %s, want %s", got, want)
	}
	if got, want := c.crashFile(), filepath.Join(state, "crashes.json"); got != want {
		t.Fatalf("the crash records are at %s, want %s", got, want)
	}
	if !c.settings.Clock12 || c.settings.RingVolume != 0.5 {
		t.Fatalf("the settings read: %+v", c.settings)
	}
	fileIs(t, filepath.Join(state, "settings.json"+statefile.Bak), topSettingsBak)
	fileIs(t, filepath.Join(state, "crashes.json"), topCrashes)
	noFile(t, filepath.Join(state, "shell", "settings.json"))
	noFile(t, filepath.Join(state, "shell", "crashes.json"))
	if strings.Contains(l.String(), "moved") {
		t.Errorf("a move was said in the log:\n%s", l.String())
	}
	c.settings.Clock12 = false
	c.saveSettings()
	if settingsIn(t, filepath.Join(state, "settings.json")).Clock12 {
		t.Error("the settings were not written at the top")
	}
}

// Where shell/ is encrypted (a board whose data is, 43-phone-partitions.md
// §11.3) the Shell moves its files at the top into shell/ as it starts,
// before it reads them, and reads and writes them there; the top keeps
// none of them, nor a temporary file of theirs.
func TestShellStateMovesIntoAnEncryptedShellDirectory(t *testing.T) {
	state := t.TempDir()
	shell := filepath.Join(state, "shell")
	topFiles(t, state, topSettings)
	statefiletest.Encrypt(t, map[string]statefile.Crypt{shell: statefile.Open})
	c, l := stateCore(t, state)
	if got, want := c.settingsPath(), filepath.Join(shell, "settings.json"); got != want {
		t.Fatalf("the settings are at %s, want %s", got, want)
	}
	if got, want := c.crashFile(), filepath.Join(shell, "crashes.json"); got != want {
		t.Fatalf("the crash records are at %s, want %s", got, want)
	}
	if !c.settings.Clock12 || c.settings.RingVolume != 0.5 {
		t.Fatalf("the settings moved were not read: %+v", c.settings)
	}
	fileIs(t, filepath.Join(shell, "settings.json"+statefile.Bak), topSettingsBak)
	fileIs(t, filepath.Join(shell, "crashes.json"), topCrashes)
	for _, name := range []string{"settings.json", "settings.json" + statefile.Bak, "crashes.json", topTemp} {
		noFile(t, filepath.Join(state, name))
	}
	for _, name := range []string{"settings.json", "crashes.json"} {
		if want := "state: moved " + filepath.Join(state, name) + " into " + shell; !strings.Contains(l.String(), want) {
			t.Errorf("the log does not say %q", want)
		}
	}
	c.settings.Clock12 = false
	c.saveSettings()
	if settingsIn(t, filepath.Join(shell, "settings.json")).Clock12 {
		t.Error("the settings were not written in shell/")
	}
	noFile(t, filepath.Join(state, "settings.json"))
}

// With no room on the data partition for a file's copy (a file system that
// takes no more than 4 KiB of a file, the settings being 8) that file does
// not move: the Shell starts from it at the top, reads it there and says
// so, and shell/ gets no part of it. The crash records, small enough,
// move. A start with room moves the rest
// (TestShellStateMovesIntoAnEncryptedShellDirectory).
func TestShellStateOnAFullDataPartition(t *testing.T) {
	state := t.TempDir()
	shell := filepath.Join(state, "shell")
	big := `{"clock_12h": true, "ring_volume": 0.5, "unknown": "` + strings.Repeat("x", 8<<10) + `"}`
	topFiles(t, state, big)
	statefiletest.Encrypt(t, map[string]statefile.Crypt{shell: statefile.Open})
	statefiletest.FailPast(t, 4<<10, func() {
		c, l := stateCore(t, state)
		if got, want := c.settingsPath(), filepath.Join(state, "settings.json"); got != want {
			t.Fatalf("the settings are at %s, want %s", got, want)
		}
		if !c.settings.Clock12 || c.settings.RingVolume != 0.5 {
			t.Fatalf("the settings at the top were not read: %+v", c.settings)
		}
		fileIs(t, filepath.Join(state, "settings.json"), big)
		fileIs(t, filepath.Join(state, "settings.json"+statefile.Bak), topSettingsBak)
		if want := "state: " + filepath.Join(state, "settings.json") + " not moved into " + shell; !strings.Contains(l.String(), want) {
			t.Errorf("the log does not say %q", want)
		}
		if got, want := c.crashFile(), filepath.Join(shell, "crashes.json"); got != want {
			t.Errorf("the crash records are at %s, want %s", got, want)
		}
		ents, _ := os.ReadDir(shell)
		var names []string
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), ".settings.json") || strings.HasPrefix(e.Name(), "settings.json") || e.Name() == "crashes.json" {
				names = append(names, e.Name())
			}
		}
		if !slices.Equal(names, []string{"crashes.json"}) {
			t.Errorf("shell/ has %v of the files moved, want only crashes.json", names)
		}
	})
}

const (
	topPower  = `{"t":"2026-12-01T10:00:00Z","ev":"start","mono":1,"boot":1,"full":true}` + "\n"
	topPower1 = `{"t":"2026-11-30T10:00:00Z","ev":"start","mono":1,"boot":1,"full":true}` + "\n"
)

// powerFiles writes into state the power log and the one kept before it
// as an older Shell left them at its top, that one being before.
func powerFiles(t *testing.T, state, before string) {
	t.Helper()
	for name, data := range map[string]string{powerlog.Name: topPower, powerlog.Name + ".1": before} {
		if err := os.WriteFile(filepath.Join(state, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// The power log stays at the state directory's top on a phone whose data
// is not encrypted, where the Shell, phone-powerlog and the reports read
// it; where shell/ is encrypted it moves there with the one kept before
// it, and is read and written there.
func TestPowerLogMovesIntoAnEncryptedShellDirectory(t *testing.T) {
	state := t.TempDir()
	powerFiles(t, state, topPower1)
	_, l := stateCore(t, state)
	top := filepath.Join(state, powerlog.Name)
	if got := powerlog.Files(state); !slices.Equal(got, []string{top + ".1", top}) {
		t.Fatalf("without encryption the power log is at %v", got)
	}
	if strings.Contains(l.String(), "moved") {
		t.Errorf("a move was said in the log:\n%s", l.String())
	}

	state = t.TempDir()
	shell := filepath.Join(state, "shell")
	powerFiles(t, state, topPower1)
	statefiletest.Encrypt(t, map[string]statefile.Crypt{shell: statefile.Open})
	c, l := stateCore(t, state)
	top, moved := filepath.Join(state, powerlog.Name), filepath.Join(shell, powerlog.Name)
	if got := powerlog.Files(state); !slices.Equal(got, []string{moved + ".1", moved}) {
		t.Fatalf("the power log is at %v, want in %s", got, shell)
	}
	fileIs(t, moved, topPower)
	fileIs(t, moved+".1", topPower1)
	noFile(t, top)
	noFile(t, top+".1")
	for _, p := range []string{top + ".1", top} {
		if want := "state: moved " + p + " into " + shell; !strings.Contains(l.String(), want) {
			t.Errorf("the log does not say %q", want)
		}
	}
	c.setupPowerLog()
	c.sleep.plog.Flush()
	if recs, _, err := powerlog.ReadFile(moved); err != nil || len(recs) != 2 {
		t.Errorf("the Shell's line is not in %s: %d lines, %v", moved, len(recs), err)
	}
	noFile(t, top)
}

// With no room on the data partition for the one kept before the log (a
// file system that takes no more than 4 KiB of a file, that one being 8)
// neither moves, though the log is small enough: the log would start over
// beside it and leave an older one at the top to replace it at the next
// start. The Shell writes the log at the top and says so.
func TestPowerLogOnAFullDataPartition(t *testing.T) {
	state := t.TempDir()
	shell := filepath.Join(state, "shell")
	big := strings.Repeat(topPower1, (8<<10)/len(topPower1)+1)
	powerFiles(t, state, big)
	statefiletest.Encrypt(t, map[string]statefile.Crypt{shell: statefile.Open})
	statefiletest.FailPast(t, 4<<10, func() {
		_, l := stateCore(t, state)
		top := filepath.Join(state, powerlog.Name)
		if got := powerlog.Files(state); !slices.Equal(got, []string{top + ".1", top}) {
			t.Fatalf("the power log is at %v, want at the top", got)
		}
		fileIs(t, top, topPower)
		fileIs(t, top+".1", big)
		if want := "state: " + top + ".1 not moved into " + shell; !strings.Contains(l.String(), want) {
			t.Errorf("the log does not say %q:\n%s", want, l.String())
		}
		noFile(t, filepath.Join(shell, powerlog.Name))
		noFile(t, filepath.Join(shell, powerlog.Name+".1"))
	})
}

// A shell/ whose key is not in the kernel hides the Shell's files: they
// read as locked, said in the log, and neither as missing (a new phone,
// whose setup wizard would ask over storage that takes no write) nor as
// read. Nothing at the top moves into it.
func TestShellStateInALockedShellDirectory(t *testing.T) {
	lt, _ := setupCore(t, "")
	c := lt.c
	shell := filepath.Join(c.cfg.StateDir, "shell")
	statefiletest.Encrypt(t, map[string]statefile.Crypt{shell: statefile.Locked})
	var lines []string
	logf := func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) }
	var s sysSettings
	if ok, damaged := readState(logf, c.settingsPath(), &s); ok || !damaged || len(lines) != 1 || !strings.Contains(lines[0], "locked") {
		t.Fatalf("a locked file read: ok %v, damaged %v, log %q", ok, damaged, lines)
	}
	if c.freshData() {
		t.Fatal("a locked shell/ reads as a new phone")
	}
	c.loadSetup(c.freshData())
	if c.setup.on {
		t.Fatal("the wizard began over a locked shell/")
	}

	topFiles(t, c.cfg.StateDir, topSettings)
	l := &tailLog{}
	c.log = log.New(l, "", 0)
	c.moveTopFiles(time.Now())
	fileIs(t, filepath.Join(c.cfg.StateDir, "settings.json"), topSettings)
	fileIs(t, filepath.Join(c.cfg.StateDir, "crashes.json"), topCrashes)
	if got, want := c.settingsPath(), filepath.Join(c.cfg.StateDir, "settings.json"); got != want {
		t.Errorf("the settings are at %s, want %s", got, want)
	}
	if !strings.Contains(l.String(), "not moved into "+shell+": locked") {
		t.Errorf("the log does not say the files were not moved, locked:\n%s", l.String())
	}

	statefiletest.Encrypt(t, map[string]statefile.Crypt{shell: statefile.Open})
	for _, name := range []string{"settings.json", "settings.json" + statefile.Bak} {
		_ = os.Remove(filepath.Join(c.cfg.StateDir, name))
	}
	if !c.freshData() {
		t.Fatal("a new phone with shell/ open is not new")
	}
}

// unlockDevice has state's keystore say the owner unlocked the device
// (Settings › Developer options), which lets their own renderer in.
func unlockDevice(t *testing.T, state string) {
	t.Helper()
	ks, err := keystore.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := ks.SetUnlocked(true); err != nil {
		t.Fatal(err)
	}
}

// The owner's renderer in shell/, where a Shell moved it, is used on an
// unlocked device as one at the top was.
func TestTheOwnersRendererInTheShellsDirectory(t *testing.T) {
	state := t.TempDir()
	own := filepath.Join(state, "shell", "renderer")
	if os.Mkdir(filepath.Dir(own), 0o700) != nil || os.WriteFile(own, []byte("#!/bin/sh\n"), 0o755) != nil {
		t.Fatal("shell/renderer")
	}
	if got := RendererOverride(state); got != "" {
		t.Fatalf("%s is used on a locked device", got)
	}
	unlockDevice(t, state)
	if got := RendererOverride(state); got != own {
		t.Fatalf("the renderer used: %q, want %q", got, own)
	}
}

// The owner's renderer at the state directory's top (where the owner put
// it before 2026-12-20) moves into shell/ where that is encrypted, as the
// Shell starts and before it reads it, whole and as runnable as it was,
// and is used from there; the next start finds nothing to move. Where
// shell/ is not encrypted (every board today) it stays at the top, which
// the system in the other slot reads (43-phone-partitions.md §11.6), and
// so it does where shell/ is locked, said in the log.
func TestTheOwnersRendererMovesIntoAnEncryptedShellDirectory(t *testing.T) {
	state := t.TempDir()
	top, shell := filepath.Join(state, "renderer"), filepath.Join(state, "shell")
	own := filepath.Join(shell, "renderer")
	const program = "#!/bin/sh\nexec /usr/local/bin/my-gui \"$@\"\n"
	if os.WriteFile(top, []byte(program), 0o755) != nil || os.Mkdir(shell, 0o700) != nil {
		t.Fatal("the state directory")
	}
	unlockDevice(t, state)
	var said []string
	logf := func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) }

	MoveRenderer(time.Now(), logf, state)
	if got := RendererOverride(state); got != top || len(said) != 0 {
		t.Fatalf("shell/ not encrypted: %q used, said %q", got, said)
	}
	noFile(t, own)

	statefiletest.Encrypt(t, map[string]statefile.Crypt{shell: statefile.Locked})
	MoveRenderer(time.Now(), logf, state)
	if got := RendererOverride(state); got != top || len(said) != 1 || !strings.Contains(said[0], "not moved into "+shell+": locked") {
		t.Fatalf("shell/ locked: %q used, said %q", got, said)
	}
	fileIs(t, top, program)

	said = nil
	statefiletest.Encrypt(t, map[string]statefile.Crypt{shell: statefile.Open})
	MoveRenderer(time.Now(), logf, state)
	if got := RendererOverride(state); got != own {
		t.Fatalf("the renderer used: %q, want %q", got, own)
	}
	if want := "state: moved " + top + " into " + shell; !slices.Equal(said, []string{want}) {
		t.Errorf("said %q, want %q", said, want)
	}
	noFile(t, top)
	fileIs(t, own, program)
	if fi, err := os.Stat(own); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("shell/renderer: %v, %v", fi, err)
	}

	said = nil
	MoveRenderer(time.Now(), logf, state)
	if got := RendererOverride(state); got != own || len(said) != 0 {
		t.Errorf("the next start: %q used, said %q", got, said)
	}
	fileIs(t, own, program)
	noFile(t, top)
}
