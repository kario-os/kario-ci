package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kario-os/kario/jsrt"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// Crash records: an app that ends on its own with an error (a panic, a
// signal, a non-zero exit) leaves a record with the tail of its log, which
// the system's Settings › About phone lists (in production, opt-in reports to
// the developer through the store). Exits the system causes are not crashes:
// the low-memory killer, the user closing it after an ANR or from the task
// switcher, uninstall, the memory limit (reported on its own), and a stop:
// the Shell's own (Shutdown), systemd's at a power-off or a restart (which
// reaches the Shell before the apps' scopes, scopes.go), a stop signal.
//
// An app that keeps crashing is not started in the background again (push
// and jobs) for a while: a crash loop would otherwise burn the battery
// unseen. What it was sent waits until the user opens it.

const (
	maxCrashRecords = 50
	crashLogLines   = 20
	crashLoopCount  = 3
	crashLoopWindow = 10 * time.Minute
)

type CrashRecord struct {
	Time    time.Time `json:"time"`
	App     string    `json:"app"`
	Name    string    `json:"name"`
	Version string    `json:"version,omitempty"`
	Reason  string    `json:"reason"`
	Log     []string  `json:"log,omitempty"`
	// Backtrace: the native frames kario-jsrt wrote as a TypeScript app's
	// native code crashed, whole (the log keeps a tail); the developer
	// maps them to source lines with kario symbolize.
	Backtrace []string `json:"backtrace,omitempty"`
}

// crashPaths: where the crash records were, at the state directory's top,
// and where they are on a phone whose data is encrypted (moveTopFiles).
func (c *Core) crashPaths() (old, path string) {
	return filepath.Join(c.cfg.StateDir, "crashes.json"), filepath.Join(c.cfg.StateDir, "shell", "crashes.json")
}

func (c *Core) crashFile() string { return statefile.Moved(c.crashPaths()) }

func (c *Core) loadCrashes() {
	if c.crashes != nil {
		return
	}
	c.crashes = []CrashRecord{}
	readState(c.log.Printf, c.crashFile(), &c.crashes)
}

// exitReason describes how a process ended, or "" for a clean exit.
func exitReason(err error) string {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return ""
	}
	return ee.ProcessState.String()
}

// stopSignals ask a process to end: an app that died of one was stopped,
// not crashed. SIGKILL is not one: an app killed by no one the Shell knows
// of stays a crash.
var stopSignals = []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP}

// crashReason is exitReason for an app that ended while it was meant to
// run: "" too when a stop signal ended it.
func crashReason(err error) string {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() && slices.Contains(stopSignals, ws.Signal()) {
			return ""
		}
	}
	return exitReason(err)
}

func (c *Core) recordCrash(a *App, reason string) {
	c.loadCrashes()
	r := CrashRecord{Time: c.now(), App: a.M.ID, Name: a.M.Name, Version: a.M.Version, Reason: reason}
	var code []string
	if raw, err := os.ReadFile(filepath.Join(c.cfg.RunDir, a.M.ID+".log")); err == nil {
		lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
		code = codeLines(lines[max(0, len(lines)-4*reportLines):])
		for _, l := range lines[max(0, len(lines)-crashLogLines):] {
			if kept, more := cutRunes(l, 200); more {
				l = kept + "…"
			}
			r.Log = append(r.Log, l)
		}
		r.Backtrace = nativeBacktrace(lines, reason)
	}
	c.crashes = append(c.crashes, r)
	if n := len(c.crashes); n > maxCrashRecords {
		c.crashes = c.crashes[n-maxCrashRecords:]
	}
	c.crashWrites.save(c.crashFile(), slices.Clone(c.crashes), c.log.Printf)
	c.log.Printf("app %s crashed: %s", a.M.ID, reason)
	c.report(Report{Kind: reportCrash, Who: reportApp, Name: a.M.ID, Label: a.M.Name, AppVersion: a.M.Version, Reason: reason,
		Log: append(slices.Clone(r.Backtrace), code...)})
}

// writeCrashes writes the records' file (tests replace it).
var writeCrashes = statefile.Write

// crashWriter writes the crash records off the loop, the newest last: the
// write's two fsyncs wait for the disk, 10-30 ms a crash with the loop on
// crowded cores and more on a busy disk, and every app and the screen
// would wait with them.
type crashWriter struct {
	mu      sync.Mutex
	next    []CrashRecord
	pending bool
	writing bool
}

// save has recs written; records saved while a write is under way replace
// those still waiting for it.
func (w *crashWriter) save(path string, recs []CrashRecord, logf func(string, ...any)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.next, w.pending = recs, true
	if !w.writing {
		w.writing = true
		go w.write(path, logf)
	}
}

func (w *crashWriter) write(path string, logf func(string, ...any)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for w.pending {
		recs := w.next
		w.next, w.pending = nil, false
		w.mu.Unlock()
		raw, _ := json.MarshalIndent(recs, "", "  ")
		if err := writeCrashes(path, raw, 0o600); err != nil {
			logf("crash record: %v", err)
		}
		w.mu.Lock()
	}
	w.writing = false
}

// flush waits up to d for the records saved to be written; whether they
// were.
func (w *crashWriter) flush(d time.Duration) bool {
	for end := time.Now().Add(d); ; time.Sleep(2 * time.Millisecond) {
		w.mu.Lock()
		busy := w.writing
		w.mu.Unlock()
		if !busy {
			return true
		}
		if !time.Now().Before(end) {
			return false
		}
	}
}

var crashSignal = regexp.MustCompile(`: (SIG[A-Z]+)(?: at 0x[0-9a-f]+)?$`)

var crashSignals = map[string]syscall.Signal{"SIGSEGV": syscall.SIGSEGV, "SIGBUS": syscall.SIGBUS, "SIGILL": syscall.SIGILL,
	"SIGFPE": syscall.SIGFPE, "SIGABRT": syscall.SIGABRT}

// nativeBacktrace is the backtrace kario-jsrt wrote as the process died:
// the last of the log when the log ends with it and it names the signal
// the process died of (one an earlier run left stays out). As the first
// process of its pid namespace (the device) kario-jsrt cannot die of a
// signal it raised (abort's), and exits with 128 + its number instead.
func nativeBacktrace(lines []string, reason string) []string {
	bt := jsrt.LastBacktrace(lines)
	if len(bt) < 2 || bt[len(bt)-1] != jsrt.BacktraceEnd || !slices.Equal(lines[len(lines)-len(bt):], bt) {
		return nil
	}
	m := crashSignal.FindStringSubmatch(bt[0])
	if m == nil {
		return nil
	}
	sig, ok := crashSignals[m[1]]
	if !ok {
		return nil
	}
	if reason != "signal: "+sig.String() && !strings.HasPrefix(reason, "signal: "+sig.String()+" ") && reason != "exit status "+strconv.Itoa(128+int(sig)) {
		return nil
	}
	return bt
}

// crashLooping: the app crashed crashLoopCount times within crashLoopWindow.
func (c *Core) crashLooping(a *App) bool {
	c.loadCrashes()
	n, cut := 0, c.now().Add(-crashLoopWindow)
	for _, r := range c.crashes {
		if r.App == a.M.ID && r.Time.After(cut) {
			n++
		}
	}
	return n >= crashLoopCount
}

// Crashes are the kept records, oldest first.
func (c *Core) Crashes() []CrashRecord {
	c.loadCrashes()
	return c.crashes
}

// appEnvValue reads one of the variables apps get (the simulated clouds).
func (c *Core) appEnvValue(key string) string {
	for _, kv := range c.cfg.AppEnv {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v
		}
	}
	return os.Getenv(key)
}

// confirmCrashSend asks before one crash record of a store app goes to its
// developer through the store backend: its reason, version, time and the
// last lines of the app's log, nothing else from the device.
func (c *Core) confirmCrashSend(i int) {
	recent := c.Crashes()[max(0, len(c.Crashes())-10):]
	if i < 0 || i >= len(recent) {
		c.showToast(tr.T("This record is gone"))
		return
	}
	r := recent[i]
	a := c.appByID(r.App)
	if a == nil {
		c.showToast(tr.T("“%s” has been uninstalled", r.Name))
		return
	}
	inst := readInstallRecord(a.M.dir)
	url := c.appEnvValue(ui.EnvStoreServer)
	switch {
	case inst.Store != "store":
		c.showToast(tr.T("Only apps installed from the app store can send crash records to their developer"))
		return
	case url == "":
		c.showToast(tr.T("Not connected to the app store"))
		return
	}
	text := tr.T("Send this crash of “%s” to its developer “%s”?\nWhat is sent: the reason, version, time and the last %d lines of its log.", a.M.Name, inst.Developer, len(r.Log))
	if n := len(jsrt.ParseBacktrace(r.Backtrace)); n > 0 {
		text += "\n" + tr.T("And the %d native frames of the crash: where in the app's code it happened, no data.", n)
	}
	c.pushOverlay(&confirmOverlay{text: text, onYes: func() {
		body, _ := json.Marshal(map[string]any{"app": r.App, "version": r.Version, "reason": r.Reason,
			"time": r.Time.UTC().Format(time.RFC3339), "log": r.Log, "backtrace": r.Backtrace})
		go func() {
			res, err := (&http.Client{Timeout: 10 * time.Second}).Post(strings.TrimSuffix(url, "/")+"/v1/crashes", "application/json", bytes.NewReader(body))
			if err == nil {
				res.Body.Close()
				if res.StatusCode != 200 {
					err = errors.New(tr.T("The store answered %d", res.StatusCode))
				}
			}
			c.Post(func() {
				if err != nil {
					c.showToast(tr.T("Sending failed: %v", err))
					return
				}
				c.log.Printf("crash of %s sent to its developer", r.App)
				c.showToast(tr.T("Sent to the developer of “%s”", a.M.Name))
			})
		}()
	}})
}
