package lastboot

import (
	"regexp"
	"strings"
)

// A Warning is a lockup detector's warning the running kernel logged and
// went on after: a task blocked past hung_task_timeout_secs
// (kernel/hung_task.c), a workqueue pool that ran nothing for
// workqueue.watchdog_thresh (kernel/workqueue.c). The Shell reads them
// from this boot's kernel log for a problem report each.
type Warning struct {
	// At is the index of the detector's line in the lines read.
	At int
	// Line is the detector's line ("INFO: task modprobe:702 blocked for
	// more than 122 seconds.", "BUG: workqueue lockup - pool cpus=2
	// node=0 flags=0x0 nice=0 stuck for 33s!"; the first of a watchdog
	// pass that found several pools stalled).
	Line string
	// Task is the blocked task's name, "" for a workqueue lockup.
	Task string
	// Work is a workqueue lockup's work items running in the busy pools
	// ("in-flight: 61:test_work_fn for 31s"), at most workMax.
	Work []string
	// Trace is the frames of the call trace under Line: the blocked
	// task's; the first busy worker's of a stalled per-CPU pool.
	Trace []string
}

var (
	hungTaskLine = regexp.MustCompile(`INFO: task (.+):\d+ blocked[^\n]*? for more than \d+ seconds\.`)
	wqLockupLine = regexp.MustCompile(`BUG: workqueue lockup - [^\n]*`)
)

const (
	// hungSpan: the lines after a hung task's line that its call trace
	// starts within (its state, its worker's, before it); wqSpan the
	// lines of a workqueue lockup's dump of the busy workqueues and pools
	// and their workers' stacks.
	hungSpan = 12
	wqSpan   = 256
	workMax  = 4
	// wqWorkers heads a workqueue lockup's stacks of the busy workers
	// (show_cpu_pools_busy_workers).
	wqWorkers = "Showing backtraces of busy workers in stalled worker pools:"
)

// Warnings is the warnings in lines, a running kernel's log one message
// a line (as the journal keeps it), oldest first.
func Warnings(lines []string) []Warning {
	var out []Warning
	for i := 0; i < len(lines); i++ {
		w := Warning{At: i}
		span := hungSpan
		if m := hungTaskLine.FindStringSubmatch(lines[i]); m != nil {
			w.Line, w.Task = m[0], m[1]
		} else if w.Line = wqLockupLine.FindString(lines[i]); w.Line != "" {
			for i+1 < len(lines) && wqLockupLine.MatchString(lines[i+1]) {
				i++
			}
			span = wqSpan
		} else {
			continue
		}
		after := lines[i+1 : min(len(lines), i+1+span)]
		for j, l := range after {
			if hungTaskLine.MatchString(l) || wqLockupLine.MatchString(l) {
				after = after[:j]
				break
			}
		}
		if w.Task != "" {
			w.Trace = traceIn(after)
		} else {
			w.Work, w.Trace = workIn(after)
		}
		out = append(out, w)
	}
	return out
}

// workIn is the work items in flight in a workqueue lockup's dump, and
// the call trace of the first busy worker under wqWorkers.
func workIn(lines []string) (work, trace []string) {
	for i, l := range lines {
		l = strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, "in-flight:") && len(work) < workMax:
			work = append(work, l)
		case l == wqWorkers:
			return work, traceIn(lines[i+1:])
		}
	}
	return work, nil
}
