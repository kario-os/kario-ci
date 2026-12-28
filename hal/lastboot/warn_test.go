package lastboot

import (
	"slices"
	"testing"
)

const (
	// Recorded on a build host (x86-64, RHEL 8's 4.18, 2026-12): one task's
	// warning, the same task again, another thread of the same name. x86
	// heads its stack "Call Trace:" and marks frames it is unsure of with
	// "?": not arm64's, so no frames.
	recordedHungTasks = `[29226573.669177] INFO: task dockerd:706267 blocked for more than 120 seconds.
[29226573.669187]       Tainted: G                  --------r-  - 4.18.0-553.64.1.el8_10.x86_64 #1
[29226573.669189] "echo 0 > /proc/sys/kernel/hung_task_timeout_secs" disables this message.
[29226573.669190] task:dockerd         state:D stack:0     pid:706267 ppid:1      flags:0x00004080
[29226573.669194] Call Trace:
[29226573.669198]  __schedule+0x2d1/0x870
[29226573.669206]  schedule+0x55/0xf0
[29226573.669209]  wb_wait_for_completion+0x56/0x80
[29226573.669215]  ? finish_wait+0x80/0x80
[29226573.669219]  sync_inodes_sb+0xd6/0x2c0
[29226815.384390] vethd07d841: renamed from eth0
[29226819.428773] INFO: task dockerd:706267 blocked for more than 120 seconds.
[29226819.428790]       Tainted: G                  --------r-  - 4.18.0-553.64.1.el8_10.x86_64 #1
[29226942.308453] INFO: task dockerd:706266 blocked for more than 120 seconds.
[29226942.308478] task:dockerd         state:D stack:0     pid:706266 ppid:1      flags:0x00004080
`
	// As the 6T's kernel (7.1: kernel/hung_task.c, sched_show_task,
	// arm64's stack dump) prints a task in I/O wait that a mutex's owner
	// holds up (debug_show_blocker): the blocker's stack is not the task's.
	hungInIOWait = `[ 1210.400100] INFO: task kworker/u16:3:702 blocked in I/O wait for more than 122 seconds.
[ 1210.400110]       Not tainted 7.1.0-rc1-sdm845 #1
[ 1210.400115] "echo 0 > /proc/sys/kernel/hung_task_timeout_secs" disables this message.
[ 1210.400120] task:kworker/u16:3   state:D stack:0     pid:702   tgid:702   ppid:2      task_flags:0x4208060 flags:0x00000010
[ 1210.400126] Workqueue: writeback wb_workfn (flush-8:16)
[ 1210.400130] Call trace:
[ 1210.400133]  __switch_to+0xf0/0x158 (T)
[ 1210.400140]  __schedule+0x2b4/0x7e0
[ 1210.400146]  io_schedule+0x44/0x68
[ 1210.400152]  blk_mq_get_tag+0x1b0/0x2a0
[ 1210.400160] INFO: task kworker/u16:3:702 is blocked on a mutex likely owned by task usb-storage:331.
[ 1210.400170] task:usb-storage     state:D stack:0     pid:331   tgid:331   ppid:2      task_flags:0x208040 flags:0x00000008
[ 1210.400175] Call trace:
[ 1210.400178]  __switch_to+0xf0/0x158 (T)
[ 1210.400184]  usb_stor_control_thread+0x8c/0x260
`
	// kernel/workqueue.c's watchdog (7.1) with test_lockup holding CPU4
	// with preemption off for 12 s and workqueue.watchdog_thresh at 5 s:
	// both of the CPU's pools stalled, the busy workqueues and pools, the
	// busy worker's stack.
	wqLockupConsole = `[  301.512040] test_lockup: Start on CPU4
[  308.011230] BUG: workqueue lockup - pool cpus=4 node=0 flags=0x0 nice=0 stuck for 6s!
[  308.011262] BUG: workqueue lockup - pool cpus=4 node=0 flags=0x0 nice=-20 stuck for 6s!
[  308.011270] Showing busy workqueues and worker pools:
[  308.011281] workqueue events: flags=0x100
[  308.011290]   pwq 18: cpus=4 node=0 flags=0x0 nice=0 active=1 refcnt=2
[  308.011301]     pending: psi_avgs_work
[  308.011312] workqueue mm_percpu_wq: flags=0x8
[  308.011320]   pwq 18: cpus=4 node=0 flags=0x0 nice=0 active=1 refcnt=2
[  308.011329]     pending: vmstat_update
[  308.011340] workqueue kblockd: flags=0x18
[  308.011348]   pwq 19: cpus=4 node=0 flags=0x0 nice=-20 active=1 refcnt=2
[  308.011356]     in-flight: 87:blk_mq_run_work_fn for 6s
[  308.011370] pool 18: cpus=4 node=0 flags=0x0 nice=0 hung=6s workers=3 idle: 612 47 33
[  308.011380] pool 19: cpus=4 node=0 flags=0x0 nice=-20 hung=6s workers=2 idle: 88
[  308.011390] Showing backtraces of busy workers in stalled worker pools:
[  308.011398] pool 19:
[  308.011401] task:kworker/4:1H    state:R  running task     stack:0     pid:87    tgid:87    ppid:2      task_flags:0x4208060 flags:0x00000008
[  308.011410] Workqueue: kblockd blk_mq_run_work_fn
[  308.011415] Call trace:
[  308.011420]  __switch_to+0xf0/0x158 (T)
[  308.011428]  __schedule+0x2b4/0x7e0
[  308.011433]  preempt_schedule_common+0x2c/0x60
[  308.011440]  blk_mq_run_work_fn+0x38/0x60
[  308.011446]  process_one_work+0x150/0x294
[  313.600000] test_lockup: Finish on CPU4
`
)

var (
	ioWaitTrace = []string{"__switch_to+0xf0/0x158 (T)", "__schedule+0x2b4/0x7e0", "io_schedule+0x44/0x68", "blk_mq_get_tag+0x1b0/0x2a0"}
	wqTrace     = []string{"__switch_to+0xf0/0x158 (T)", "__schedule+0x2b4/0x7e0", "preempt_schedule_common+0x2c/0x60",
		"blk_mq_run_work_fn+0x38/0x60", "process_one_work+0x150/0x294"}
)

// The kernel's warnings in a running boot's log, as the journal keeps it
// (one message a line, no level or time): each with its task, or none for
// a workqueue lockup, and the call trace under it, not the next one's.
func TestWarnings(t *testing.T) {
	lines := logLines([]byte(recordedHungTasks + hungTaskConsole + hungInIOWait + wqLockupConsole))
	want := []Warning{
		{Line: "INFO: task dockerd:706267 blocked for more than 120 seconds.", Task: "dockerd"},
		{Line: "INFO: task dockerd:706267 blocked for more than 120 seconds.", Task: "dockerd"},
		{Line: "INFO: task dockerd:706266 blocked for more than 120 seconds.", Task: "dockerd"},
		{Line: "INFO: task modprobe:702 blocked for more than 20 seconds.", Task: "modprobe",
			Trace: []string{"__switch_to+0xf0/0x158 (T)", "__schedule+0x2b4/0x7e0", "schedule+0x34/0x110", "schedule_timeout+0x84/0x120", "test_lockup+0x260/0x320 [test_lockup]"}},
		{Line: "INFO: task kworker/u16:3:702 blocked in I/O wait for more than 122 seconds.", Task: "kworker/u16:3", Trace: ioWaitTrace},
		{Line: "BUG: workqueue lockup - pool cpus=4 node=0 flags=0x0 nice=0 stuck for 6s!", Work: []string{"in-flight: 87:blk_mq_run_work_fn for 6s"}, Trace: wqTrace},
	}
	got := Warnings(lines)
	if len(got) != len(want) {
		t.Fatalf("%d warnings, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.Line != w.Line || g.Task != w.Task || !slices.Equal(g.Work, w.Work) || !slices.Equal(g.Trace, w.Trace) || lines[g.At] == "" {
			t.Errorf("warning %d: %+v,\nwant %+v", i, g, w)
		}
	}
	if got := Warnings(logLines([]byte(consoleLog + softLockupDump))); len(got) != 0 {
		t.Errorf("a boot without them, a soft lockup's panic: %+v", got)
	}
}

// A workqueue lockup warned of, then a reset that kept the RAM: the
// Last restart says which pool, the busy worker's stack under it.
func TestWorkqueueLockupThenReset(t *testing.T) {
	ph := newPhone(t)
	ph.boot("b1", nil)
	r := ph.boot("b2", map[string]string{"console-ramoops-0": wqLockupConsole})
	if r.Last.Reason != Watchdog || r.Last.Summary != "BUG: workqueue lockup - pool cpus=4 node=0 flags=0x0 nice=-20 stuck for 6s!" || !slices.Equal(r.Last.Trace, wqTrace) {
		t.Fatalf("got %q %q %q", r.Last.Reason, r.Last.Summary, r.Last.Trace)
	}
}
