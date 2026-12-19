"""Tests for tools/perf/gc.py (37-motion.md §7): gctrace lines told apart by
process, read out of a journal too, and the Shell's dump."""
import json
import os
import subprocess
import sys
import tempfile
import unittest

FW = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
GC = os.path.join(FW, "tools", "perf", "gc.py")


def cycle(n, at, stw1, mark, stw2, assist, live, goal, forced=False):
    return (f"gc {n} @{at}s 0%: {stw1}+{mark}+{stw2} ms clock, 0.03+{assist}/0.5/0.1+0.01 ms cpu, "
            f"{live + 1}->{live + 2}->{live} MB, {goal} MB goal, 0 MB stacks, 0 MB globals, 2 P" + (" (forced)" if forced else ""))


class GCTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp()

    def tearDown(self):
        subprocess.run(["rm", "-rf", self.tmp])

    def write(self, name, text):
        path = os.path.join(self.tmp, name)
        with open(path, "w", encoding="utf-8") as f:
            f.write(text)
        return path

    def gc(self, *files):
        r = subprocess.run([sys.executable, GC, "--name", "cpu-target", *files], capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)
        return r.stdout.splitlines()

    # The Shell's cycles in the journal (phone-display's), a helper's
    # numbered from 1 among them: the Shell's are the longest run. (Two
    # processes both at their first cycle are not told apart.)
    def test_cycles_of_one_process_out_of_a_journal(self):
        shell = [cycle(1, 0.01, 0.02, 1.5, 0.1, 0.4, 1, 4), cycle(2, 2.5, 0.03, 2.0, 0.01, 1.2, 5, 10),
                 cycle(3, 10.5, 0.05, 3.0, 4.2, 0.3, 6, 12, forced=True)]
        helper = [cycle(1, 0.02, 0.01, 0.5, 0.01, 0.0, 1, 4)]
        journal = "".join(f"Nov 29 01:02:0{i} fajita phone-shell[812]: {line}\n"
                          for i, line in enumerate([shell[0], "phone-shell: started", shell[1], helper[0], shell[2]]))
        log = self.write("perf-cpu-full.log", journal)
        out = self.gc(log)
        self.assertEqual(out, [
            f"cpu-target: gctrace ({log}): 3 cycles in 10.5 s (17.2 a minute), 2 P; "
            "stop-the-world ms p50/p95/max 0.050/4.200/4.200; mark phase ms p50/max 2.00/3.00; "
            "assists 1.9 ms of CPU (at most 1.20 a cycle); live heap 1-6 MB, goal 4-12 MB, 1 forced",
            f"cpu-target: gctrace ({log}): 1 other processes' lines left out (1 cycles)",
        ])

    def test_a_log_without_cycles(self):
        log = self.write("perf-cpu-full.log", "phone-shell: started\n")
        self.assertEqual(self.gc(log), [f"cpu-target: {log}: no gctrace lines (GODEBUG=gctrace=1)"])

    def test_the_shell_s_dump(self):
        go = {"gc_cycles": 15, "gc_forced": 0, "gc_pause_ms": {"p50": 0.02, "p99": 0.23, "max": 0.23},
              "gc_assist_ms": 10.07, "gc_cpu_ms": 47.77, "user_cpu_ms": 1209.24, "heap_live_mb": 7.05,
              "heap_goal_mb": 14.64, "allocated_mb": 80.9, "go_memory_mb": 20.69, "rss_mb": 43.43, "rss_peak_mb": 45.08,
              "gogc": 100, "gomaxprocs": 2, "frames_made": 1063, "frame_render_kb": 1.9, "frame_render_objects": 27,
              "frame_push_kb": 3.58, "frame_push_objects": 39}
        dump = self.write("perf-cpu-full.dump.json", json.dumps({"go": go}))
        self.assertEqual(self.gc(dump), [
            "cpu-target: the Shell's Go: 15 GC cycles (0 forced), pauses ms p50/p99/max 0.02/0.23/0.23, "
            "assists 10.07 ms, GC 47.77 ms of CPU against 1209.24 ms of its own; heap 7.05 MB live, goal 14.64 MB, "
            "80.9 MB allocated; Go's memory 20.69 MB, resident 43.43 MB (at most 45.08); GOGC 100, GOMEMLIMIT none, GOMAXPROCS 2",
            "cpu-target: a frame made allocates 5.5 KB: rendering 1.9 KB (27 objects), building and sending 3.58 KB "
            "(39 objects); 1063 frames made",
        ])
        # GOGC=off: the runtime's percent is -1 (a uint64 in the dump), no goal.
        off = {**go, "gogc": (1 << 64) - 1, "gc_cycles": 0, "gomemlimit_mb": 96, "frames_made": 0}
        dump = self.write("off.dump.json", json.dumps({"go": off}))
        line = self.gc(dump)
        self.assertEqual(len(line), 1)
        self.assertIn("GOGC off, GOMEMLIMIT 96 MB, GOMAXPROCS 2", line[0])
        self.assertNotIn("goal", line[0])
        old = self.write("old.dump.json", json.dumps({"apps": []}))
        self.assertEqual(self.gc(old), [f"cpu-target: {old}: no \"go\" (a Shell older than its GC report)"])


if __name__ == "__main__":
    unittest.main()
