package shell

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/lastboot"
)

// shellStopped has phone-display.service's ExecStopPost keep a stop of the
// Shell in boot, with systemd's result.
func shellStopped(t *testing.T, stateDir, boot, result string, at time.Time) {
	t.Helper()
	id := filepath.Join(t.TempDir(), "boot_id")
	if err := os.WriteFile(id, []byte(boot+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"SERVICE_RESULT": result, "EXIT_CODE": "killed", "EXIT_STATUS": "ABRT"}
	if _, _, err := lastboot.ShellStopped(lastboot.Paths{State: stateDir, BootID: id}, func(k string) string { return env[k] }, at); err != nil {
		t.Fatal(err)
	}
}

// startedShell is a Shell starting on stateDir as far as the notice goes:
// it reads the stop (in New), the boot animation starts once the renderer
// is up (RestartBoot, after New and its fsyncs), then its loop ticks once
// the animation is over.
func startedShell(t *testing.T, stateDir string) *Core {
	t.Helper()
	c := &Core{cfg: Config{StateDir: stateDir}, log: log.New(io.Discard, "", 0), ev: make(chan func(), 64)}
	c.readShellRestart()
	c.RestartBoot()
	c.tellShellRestart()
	if c.toast != nil {
		t.Fatalf("told during the boot animation: %q", c.toast.body)
	}
	c.booted = time.Now().Add(-bootDuration)
	c.tellShellRestart()
	return c
}

func toastText(c *Core) string {
	if c.toast == nil {
		return ""
	}
	return c.toast.body
}

// systemd's watchdog restarted the Shell in this boot: the new Shell says
// so once; neither its next tick nor the next Shell in the boot says it
// again. A later crash in the same boot is told on its own.
func TestShellRestartToldOnce(t *testing.T) {
	setBootID(t, "b1")
	dir := t.TempDir()
	shellStopped(t, dir, "b1", "watchdog", time.Now())
	c := startedShell(t, dir)
	if got, want := toastText(c), tr.T("The system stopped responding and has been restarted"); got != want {
		t.Fatalf("told %q, want %q", got, want)
	}
	if c.Locked() {
		t.Fatal("locked without a PIN")
	}
	c.toast = nil
	c.tellShellRestart()
	if c.toast != nil {
		t.Fatalf("told again on the next tick: %q", c.toast.body)
	}
	if got := toastText(startedShell(t, dir)); got != "" {
		t.Fatalf("the next Shell in the boot told again: %q", got)
	}
	shellStopped(t, dir, "b1", "core-dump", time.Now().Add(time.Second))
	if got, want := toastText(startedShell(t, dir)), tr.T("The system quit unexpectedly and has been restarted"); got != want {
		t.Fatalf("after a crash: %q, want %q", got, want)
	}
}

// Nothing is told for the boot before's stop, for a clean stop, for a
// damaged record or for none.
func TestShellRestartNotTold(t *testing.T) {
	setBootID(t, "b2")
	for _, c := range []struct {
		name string
		put  func(dir string)
	}{
		{"none", func(string) {}},
		{"the boot before's", func(dir string) { shellStopped(t, dir, "b1", "watchdog", time.Now()) }},
		{"a clean stop", func(dir string) { shellStopped(t, dir, "b2", "success", time.Now()) }},
		{"damaged", func(dir string) {
			_ = os.MkdirAll(filepath.Join(dir, lastboot.Dir), 0o700)
			_ = os.WriteFile(filepath.Join(dir, lastboot.Dir, lastboot.ShellFile), []byte(`{"stops":[{"boot":"b2","result":"watch`), 0o600)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			c.put(dir)
			if got := toastText(startedShell(t, dir)); got != "" {
				t.Fatalf("told %q", got)
			}
			if _, err := os.Stat(filepath.Join(dir, "shell", "shell-restart-told")); err == nil {
				t.Fatal("marked told")
			}
		})
	}
}

// Started with the screen off, the notice waits for it to light. The log
// says when it shows (yocto/qemu-shellwatchdog.sh counts that line).
func TestShellRestartToldOnceLit(t *testing.T) {
	setBootID(t, "b1")
	dir := t.TempDir()
	shellStopped(t, dir, "b1", "watchdog", time.Now())
	var logged strings.Builder
	c := &Core{cfg: Config{StateDir: dir}, log: log.New(&logged, "", 0), ev: make(chan func(), 64)}
	c.readShellRestart()
	c.screen.off = true
	c.tellShellRestart()
	if c.toast != nil || strings.Contains(logged.String(), "restart: told") {
		t.Fatalf("told with the screen off: %v, log %q", c.toast, logged.String())
	}
	c.screen.off = false
	c.tellShellRestart()
	c.tellShellRestart()
	if toastText(c) == "" {
		t.Fatal("not told once lit")
	}
	if n := strings.Count(logged.String(), "restart: told: "+toastText(c)); n != 1 {
		t.Fatalf("logged told %d times: %q", n, logged.String())
	}
}

// The Shell as phone-shell starts it: the stop put in place before, the
// notice comes from the loop's ticks once the boot animation is over.
func TestShellRestartNoticeAtStart(t *testing.T) {
	setBootID(t, "b1")
	root := t.TempDir()
	state := filepath.Join(root, "state")
	shellStopped(t, state, "b1", "watchdog", time.Now())
	app := filepath.Join(root, "apps", "test.still")
	_ = os.MkdirAll(app, 0o755)
	if err := os.WriteFile(filepath.Join(app, "manifest.json"), []byte(`{"id":"test.still","name":"Still","exec":"none"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := New(Config{W: 40, H: 24, AppsDir: filepath.Join(root, "apps"), AppBinDir: filepath.Join(root, "bin"), RunDir: t.TempDir(),
		StateDir: state, FreezeAfter: -1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	var shown []string
	c.onToast = func(s string) { shown = append(shown, s) }
	want := tr.T("The system stopped responding and has been restarted")
	deadline := time.After(10 * time.Second)
	for len(shown) == 0 {
		select {
		case f := <-c.Events():
			f()
		case <-deadline:
			t.Fatal("no notice")
		}
	}
	if shown[0] != want || c.BootProgress() >= 0 {
		t.Fatalf("shown %q, boot progress %v", shown, c.BootProgress())
	}
}
