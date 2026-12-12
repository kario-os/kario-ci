package shell

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// This boot's kernel log as the journal keeps it (one message a line):
// recordedHung recorded on a build host (x86-64, RHEL 8's 4.18; x86's
// "Call Trace:" is not arm64's, so no frames), the same task warned of
// again and another thread of its name; the others as the 6T's kernel
// (7.1) prints them (hal/lastboot's tests).
var (
	recordedHung = []string{
		"INFO: task dockerd:706267 blocked for more than 120 seconds.",
		"      Tainted: G                  --------r-  - 4.18.0-553.64.1.el8_10.x86_64 #1",
		`"echo 0 > /proc/sys/kernel/hung_task_timeout_secs" disables this message.`,
		"task:dockerd         state:D stack:0     pid:706267 ppid:1      flags:0x00004080",
		"Call Trace:",
		" __schedule+0x2d1/0x870",
		" ? finish_wait+0x80/0x80",
		"vethd07d841: renamed from eth0",
		"INFO: task dockerd:706267 blocked for more than 120 seconds.",
		"INFO: task dockerd:706266 blocked for more than 120 seconds.",
	}
	hungModprobe = []string{
		"INFO: task modprobe:702 blocked for more than 20 seconds.",
		"      Not tainted 7.1.0-rc1-sdm845 #1",
		"task:modprobe        state:D stack:0     pid:702   tgid:702   ppid:690    task_flags:0x400100 flags:0x00000008",
		"Call trace:",
		" __switch_to+0xf0/0x158 (T)",
		" schedule+0x34/0x110",
		" test_lockup+0x260/0x320 [test_lockup]",
	}
	wqLockup = []string{
		"BUG: workqueue lockup - pool cpus=4 node=0 flags=0x0 nice=0 stuck for 6s!",
		"Showing busy workqueues and worker pools:",
		"workqueue kblockd: flags=0x18",
		"  pwq 19: cpus=4 node=0 flags=0x0 nice=-20 active=1 refcnt=2",
		"    in-flight: 87:blk_mq_run_work_fn for 6s",
		"Showing backtraces of busy workers in stalled worker pools:",
		"pool 19:",
		"Call trace:",
		" __switch_to+0xf0/0x158 (T)",
		" blk_mq_run_work_fn+0x38/0x60",
	}
)

// A task the kernel found blocked, and a workqueue pool it found stalled,
// in this boot's log: one problem report a boot for each task's name and
// one for the workqueue lockups, read off the loop as the screen comes on
// (at most every kernelLogEvery), with the call trace; a restarted Shell
// does not report them again, the next boot does. Before, the warnings
// were only in the journal: no report.
func TestReportOfAKernelWarning(t *testing.T) {
	dir := t.TempDir()
	saved := bootIDFile
	bootIDFile = filepath.Join(dir, "boot_id")
	t.Cleanup(func() { bootIDFile = saved })
	setBoot := func(id string) {
		if err := os.WriteFile(bootIDFile, []byte(id+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	setBoot("b1")
	t0 := time.Date(2026, 12, 4, 13, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	journal := slices.Concat(recordedHung, hungModprobe, wqLockup)
	var reads []string
	shell := func() *Core {
		c := reportsCore(t, dir)
		c.reports.kernel.read = func(cursor string) ([]kernelLine, string, error) {
			mu.Lock()
			defer mu.Unlock()
			reads = append(reads, cursor)
			n, _ := strconv.Atoi(cursor)
			var out []kernelLine
			for i, m := range journal[n:] {
				out = append(out, kernelLine{at: t0.Add(time.Duration(n+i) * time.Second), msg: m})
			}
			return out, strconv.Itoa(len(journal)), nil
		}
		return c
	}
	read := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(reads)
	}
	lit := func(c *Core) {
		t.Helper()
		c.screenOff("test")
		c.Wake("key")
		for end := time.Now().Add(raceScale * 10 * time.Second); c.reports.kernel.busy; {
			select {
			case f := <-c.ev:
				f()
			case <-time.After(time.Until(end)):
				t.Fatal("the kernel's log not read in 10 s")
			}
		}
	}

	c := shell()
	lit(c)
	reps := c.Reports()
	if len(reps) != 3 {
		t.Fatalf("after the screen came on: %d reports, want 3 (dockerd, modprobe, the workqueues): %+v", len(reps), reps)
	}
	for i, w := range []struct {
		name, reason string
		log          []string
		at           int
	}{
		{"dockerd", "INFO: task dockerd:706267 blocked for more than 120 seconds.", nil, 0},
		{"modprobe", "INFO: task modprobe:702 blocked for more than 20 seconds.",
			[]string{"__switch_to+0xf0/0x158 (T)", "schedule+0x34/0x110", "test_lockup+0x260/0x320 [test_lockup]"}, len(recordedHung)},
		{"workqueue", "BUG: workqueue lockup - pool cpus=4 node=0 flags=0x0 nice=0 stuck for 6s!",
			[]string{"in-flight: 87:blk_mq_run_work_fn for 6s", "__switch_to+0xf0/0x158 (T)", "blk_mq_run_work_fn+0x38/0x60"}, len(recordedHung) + len(hungModprobe)},
	} {
		r := reps[i]
		if r.Kind != reportHang || r.Who != reportKernel || r.Name != w.name || r.Reason != w.reason || !slices.Equal(r.Log, w.log) ||
			!r.Time.Equal(t0.Add(time.Duration(w.at)*time.Second)) || r.Count != 1 {
			t.Errorf("report %d: %+v,\nwant %s: %q %q at %s", i, r, w.name, w.reason, w.log, t0.Add(time.Duration(w.at)*time.Second))
		}
		if got := c.reportTitle(&r); got != tr.T("Part of the system got stuck") {
			t.Errorf("report %d's title %q", i, got)
		}
	}
	if n := c.reportsNotif(); n == nil || len(c.reports.covered) != 3 || c.banner != nil {
		t.Fatalf("notification %+v, banner %v", n, c.banner)
	}
	if _, raw := reportText([]*Report{&reps[1]}); !strings.Contains(string(raw), "What:    hang of kernel modprobe\n") {
		t.Fatalf("saved:\n%s", raw)
	}

	lit(c)
	if got := read(); got != 1 {
		t.Fatalf("the screen on again at once: %d reads, want 1", got)
	}
	mu.Lock()
	journal = append(journal, "INFO: task modprobe:702 blocked for more than 41 seconds.", "INFO: task jbd2/mmcblk0p2-:118 blocked for more than 120 seconds.")
	mu.Unlock()
	c.reports.kernel.at = time.Now().Add(-kernelLogEvery)
	lit(c)
	if reps := c.Reports(); len(reps) != 4 || reps[3].Name != "jbd2/mmcblk0p2-" || reads[1] != strconv.Itoa(len(journal)-2) {
		t.Fatalf("modprobe again and jbd2 after cursor %q: %+v", reads[1], reps)
	}

	reportsWritten(t, c)
	c = shell()
	lit(c)
	if reps := c.Reports(); len(reps) != 4 || reads[2] != "" || c.reportsNotif() != nil {
		t.Fatalf("a restarted Shell, this boot's log read again: %+v, notification %v", reps, c.reportsNotif())
	}

	reportsWritten(t, c)
	setBoot("b2")
	mu.Lock()
	journal, t0 = slices.Clone(hungModprobe), t0.Add(3*time.Hour)
	mu.Unlock()
	c = shell()
	lit(c)
	if reps := c.Reports(); len(reps) != 5 || reps[4].Name != "modprobe" {
		t.Fatalf("the next boot: %+v", reps)
	}

	reportsWritten(t, c)
	c = shell()
	c.SetKernelWarnings(false)
	c.screenOff("test")
	c.Wake("key")
	if c.reports.kernel.busy || read() != 4 {
		t.Fatalf("with the warnings off (a script): %d reads", read())
	}
}

// The journal's kernel lines of this boot, the kernel's own, from where
// the last read ended; its JSON as systemd 239 and 255 write it, a
// message that is not UTF-8 as its bytes.
func TestKernelJournal(t *testing.T) {
	bin := t.TempDir()
	out := filepath.Join(bin, "out")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + filepath.Join(bin, "args") + "\ncat " + out + "\n"
	if err := os.WriteFile(filepath.Join(bin, "journalctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	json := `{ "__CURSOR" : "s=8f1c;i=1a2b;b=5d2e;m=1;t=6290a;x=77", "__REALTIME_TIMESTAMP" : "1733288473669177", "MESSAGE" : "INFO: task dockerd:706267 blocked for more than 120 seconds." }
{"__CURSOR":"s=8f1c;i=1a2c;b=5d2e;m=2;t=6290b;x=78","__REALTIME_TIMESTAMP":"1733288473669198","__MONOTONIC_TIMESTAMP":"29226573669198","_BOOT_ID":"5d2e","MESSAGE":" __schedule+0x2d1/0x870"}
{"__CURSOR":"s=8f1c;i=1a2d;b=5d2e;m=3;t=6290c;x=79","__REALTIME_TIMESTAMP":"1733288473669200","MESSAGE":[67,97,108,108,32,116,114,97,99,101,58,255]}
-- Journal begins at Thu 2026-12-03 --
`
	if err := os.WriteFile(out, []byte(json), 0o644); err != nil {
		t.Fatal(err)
	}
	args := func() []string {
		raw, _ := os.ReadFile(filepath.Join(bin, "args"))
		return strings.Fields(string(raw))
	}
	lines, cursor, err := kernelJournal("")
	if err != nil || cursor != "s=8f1c;i=1a2d;b=5d2e;m=3;t=6290c;x=79" || len(lines) != 3 ||
		lines[0].msg != "INFO: task dockerd:706267 blocked for more than 120 seconds." || !lines[0].at.Equal(time.UnixMicro(1733288473669177)) ||
		lines[1].msg != " __schedule+0x2d1/0x870" || lines[2].msg != "Call trace:\xff" {
		t.Fatalf("%+v %q %v", lines, cursor, err)
	}
	want := []string{"--no-pager", "-q", "-b", "-o", "json", "--output-fields=MESSAGE", "_TRANSPORT=kernel", "SYSLOG_FACILITY=0", "-n", strconv.Itoa(kernelLogFirst)}
	if got := args(); !slices.Equal(got, want) {
		t.Fatalf("journalctl %q, want %q", got, want)
	}
	if err := os.WriteFile(out, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if lines, next, err := kernelJournal(cursor); err != nil || len(lines) != 0 || next != cursor || !slices.Contains(args(), "--after-cursor="+cursor) || slices.Contains(args(), "-n") {
		t.Fatalf("nothing new: %+v %q %v, journalctl %q", lines, next, err, args())
	}
	if err := os.WriteFile(filepath.Join(bin, "journalctl"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, next, err := kernelJournal(cursor); err == nil || next != cursor {
		t.Fatalf("journalctl failing: %q %v", next, err)
	}
}
