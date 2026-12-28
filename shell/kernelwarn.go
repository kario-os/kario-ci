package shell

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/kario-os/kario/hal/lastboot"
	"github.com/kario-os/kario/statefile"
)

// Kernel warnings (docs/40-testing.md §13.1): a lockup detector that only
// warns leaves its lines in the kernel's log and the phone goes on, as
// the 6T's kernel does for a task blocked past hung_task_timeout_secs and
// for a workqueue pool that ran nothing for workqueue.watchdog_thresh
// (kario-bsp's phone-fajita.cfg). The Shell reads this boot's kernel
// lines from the journal, as iwd's joins do, when the screen comes on (at
// most every kernelLogEvery, off the loop; no timer of its own, nothing
// with the screen off), and keeps one problem report a boot for each
// task's name and one for the workqueue lockups: the call trace under
// the line its log, after a workqueue lockup's work items in flight.
// kernelWarnedFile holds the boot and the names reported, so that a
// restarted Shell does not report them again.

const (
	kernelWarnedFile = "kernelwarned"
	kernelLogEvery   = time.Minute
	// kernelLogFirst: the kernel's last lines read where nothing of them
	// was read yet (the Shell's start, a cursor the journal no longer
	// has); a boot's own are a few thousand.
	kernelLogFirst = 5000
	// kernelWhole is the report's name for the kernel as a whole (a panic,
	// a lockup that ended the boot); kernelWorkqueue for a workqueue
	// lockup's, a task's own name for a hung task's.
	kernelWhole     = "linux"
	kernelWorkqueue = "workqueue"
)

type kernelLine struct {
	at  time.Time
	msg string
}

type kernelWarns struct {
	// off: not read (SetKernelWarnings).
	off  bool
	busy bool
	at   time.Time
	// cursor: the journal's place after the last line read.
	cursor string
	// boot and names: this boot and the names reported in it, loaded once
	// from kernelWarnedFile.
	loaded bool
	boot   string
	names  []string
	// read is the kernel's lines of this boot after cursor ("": its last
	// kernelLogFirst) and the cursor after them; nil: the journal's
	// (kernelJournal) on the phone, none on a developer's machine.
	read func(cursor string) ([]kernelLine, string, error)
}

type kernelWarned struct {
	Boot  string   `json:"boot"`
	Names []string `json:"names"`
}

// SetKernelWarnings turns the reports of the kernel's warnings on or off.
// Scripts run with them off: a warning of the machine they run on (an
// emulator's slow disk) would put a notification among their cases'.
func (c *Core) SetKernelWarnings(on bool) { c.reports.kernel.off = !on }

// checkKernelLog reads the kernel's new lines for warnings; on the loop,
// as the screen comes on.
func (c *Core) checkKernelLog() {
	k := &c.reports.kernel
	read := k.read
	if read == nil && c.Sandboxed() {
		read = kernelJournal
	}
	if read == nil || k.off || k.busy || !k.at.IsZero() && time.Since(k.at) < kernelLogEvery {
		return
	}
	k.busy, k.at = true, time.Now()
	cursor, loaded := k.cursor, k.loaded
	dir := ""
	if c.cfg.StateDir != "" {
		dir = c.reportDir()
	}
	go func() {
		var kept kernelWarned
		if !loaded {
			kept = readKernelWarned(dir, bootID())
		}
		lines, next, err := read(cursor)
		msgs := make([]string, len(lines))
		for i, l := range lines {
			msgs[i] = l.msg
		}
		warns := lastboot.Warnings(msgs)
		c.Post(func() {
			k.busy = false
			if !k.loaded {
				k.loaded, k.boot, k.names = true, kept.Boot, kept.Names
			}
			if err != nil {
				c.log.Printf("kernel log: %v", err)
				k.cursor = ""
				return
			}
			k.cursor = next
			c.kernelWarnings(lines, warns)
		})
	}()
}

// readKernelWarned is the names reported in boot, from dir.
func readKernelWarned(dir, boot string) kernelWarned {
	var w kernelWarned
	if dir != "" {
		raw, _ := os.ReadFile(filepath.Join(dir, kernelWarnedFile))
		_ = json.Unmarshal(raw, &w)
	}
	if w.Boot != boot {
		return kernelWarned{Boot: boot}
	}
	return w
}

// kernelWarnings reports the warnings of a task's name, or of the
// workqueues, not reported this boot yet; on the loop.
func (c *Core) kernelWarnings(lines []kernelLine, warns []lastboot.Warning) {
	k := &c.reports.kernel
	added := false
	for _, w := range warns {
		name := cmp.Or(w.Task, kernelWorkqueue)
		if slices.Contains(k.names, name) {
			c.log.Printf("kernel: %s (reported this boot)", w.Line)
			continue
		}
		k.names, added = append(k.names, name), true
		var log []string
		for _, l := range append(slices.Clone(w.Work), w.Trace...) {
			log = append(log, scrub(l))
		}
		r := Report{Kind: reportHang, Who: reportKernel, Name: name, Reason: scrub(w.Line), Log: log}
		if at := lines[w.At].at; !at.IsZero() {
			r.Time = at.In(c.zone())
		}
		c.report(r)
	}
	if !added {
		return
	}
	raw, _ := json.Marshal(kernelWarned{Boot: k.boot, Names: k.names})
	c.onDisk(func(dir string) {
		if err := os.MkdirAll(dir, 0o700); err == nil {
			c.reportWritten(statefile.Write(filepath.Join(dir, kernelWarnedFile), append(raw, '\n'), 0o600))
		}
	})
}

// kernelJournal is the journal's kernel lines of this boot after cursor
// ("": its last kernelLogFirst) and the cursor after them. Only the
// kernel's own: a line written to /dev/kmsg from user space is LOG_USER's.
func kernelJournal(cursor string) ([]kernelLine, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	args := []string{"--no-pager", "-q", "-b", "-o", "json", "--output-fields=MESSAGE", "_TRANSPORT=kernel", "SYSLOG_FACILITY=0"}
	if cursor != "" {
		args = append(args, "--after-cursor="+cursor)
	} else {
		args = append(args, "-n", strconv.Itoa(kernelLogFirst))
	}
	out, err := exec.CommandContext(ctx, "journalctl", args...).Output()
	if err != nil {
		return nil, cursor, err
	}
	lines, next := journalEntries(out, cursor)
	return lines, next, nil
}

// journalEntries is the entries of journalctl's JSON output, one a line,
// and the cursor after the last (cursor without any).
func journalEntries(out []byte, cursor string) ([]kernelLine, string) {
	var lines []kernelLine
	for _, raw := range bytes.Split(out, []byte("\n")) {
		var e struct {
			Cursor  string          `json:"__CURSOR"`
			Time    string          `json:"__REALTIME_TIMESTAMP"`
			Message json.RawMessage `json:"MESSAGE"`
		}
		if json.Unmarshal(raw, &e) != nil || e.Cursor == "" {
			continue
		}
		cursor = e.Cursor
		l := kernelLine{msg: journalText(e.Message)}
		if us, err := strconv.ParseInt(e.Time, 10, 64); err == nil && us > 0 {
			l.at = time.UnixMicro(us)
		}
		lines = append(lines, l)
	}
	return lines, cursor
}

// journalText is a field's text: the journal writes one that is not
// UTF-8 as its bytes.
func journalText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var b []byte
	var ints []int
	if json.Unmarshal(raw, &ints) == nil {
		for _, i := range ints {
			b = append(b, byte(i))
		}
	}
	return string(b)
}
