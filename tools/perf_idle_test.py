"""Tests for tools/perf/idle.py (28-battery.md §3): wake-ups a minute from
two counts of each process's voluntary context switches, a process's tree,
and the budget's verdict."""
import importlib.util
import os
import shutil
import subprocess
import sys
import tempfile
import unittest

FW = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
IDLE = os.path.join(FW, "tools", "perf", "idle.py")
spec = importlib.util.spec_from_file_location("idle", IDLE)
idle = importlib.util.module_from_spec(spec)
spec.loader.exec_module(idle)


class IdleTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.proc = os.path.join(self.tmp, "proc")

    def tearDown(self):
        shutil.rmtree(self.tmp)

    def write(self, path, text):
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as f:
            f.write(text)

    def process(self, pid, ppid, comm, *threads):
        """A process of the fake /proc whose threads woke threads[i] times."""
        d = os.path.join(self.proc, str(pid))
        self.write(f"{d}/comm", comm + "\n")
        self.write(f"{d}/stat", f"{pid} ({comm}) S {ppid} {pid} {pid} 0 -1\n")
        shutil.rmtree(f"{d}/task", ignore_errors=True)
        for i, n in enumerate(threads):
            self.write(f"{d}/task/{pid + i}/status",
                       f"Name:\t{comm}\nvoluntary_ctxt_switches:\t{n}\nnonvoluntary_ctxt_switches:\t3\n")

    def budget(self, text):
        path = os.path.join(self.tmp, "budget.txt")
        self.write(path, text)
        return path

    # A process's wake-ups are its threads' together; the tree is the
    # process and its descendants, not its parent nor another tree.
    def test_snapshot_of_a_tree(self):
        self.process(1, 0, "systemd", 5)
        self.process(100, 1, "phone-shell", 10, 20)
        self.process(101, 100, "phone-audiod", 7)
        self.process(102, 101, "aplay", 2)
        self.process(200, 1, "sshd", 9)
        self.write(f"{self.proc}/self/comm", "python3\n")
        self.assertEqual(idle.snapshot(self.proc, 100),
                         {(100, "phone-shell"): 30, (101, "phone-audiod"): 7, (102, "aplay"): 2})
        self.assertEqual(len(idle.snapshot(self.proc)), 5)
        # A name with a space and a parenthesis still gives the parent.
        self.process(103, 100, "a (b) c", 1)
        self.assertEqual(idle.parent(self.proc, 103), 100)

    # Over 120 s: per minute, most first; a process started meanwhile
    # counts all its wake-ups; one in the budget at "-" is listed, not
    # judged; one over its line, or the judged together over the total,
    # fails.
    def test_rates_and_the_budget(self):
        before = {(100, "phone-shell"): 1000, (101, "phone-audiod"): 50, (102, "phone-pushgw"): 10, (103, "sshd"): 4}
        after = {(100, "phone-shell"): 1400, (101, "phone-audiod"): 110, (102, "phone-pushgw"): 2010, (103, "sshd"): 4,
                 (104, "phone-smsd"): 12}
        table = idle.rows(before, after, 120)
        self.assertEqual([(r[3], r[0]) for r in table],
                         [("phone-pushgw", 1000.0), ("phone-shell", 200.0), ("phone-audiod", 30.0), ("phone-smsd", 6.0), ("sshd", 0.0)])
        budget = idle.load_budget(self.budget(
            "# comment\nphone-shell 240\nphone-pushgw -   # the developer machine's\nphone-* 20\ntotal 300\n"))
        lines, ok = idle.judge(table, budget)
        self.assertFalse(ok)
        self.assertEqual(lines, [
            " a minute  wake-ups     pid  process          budget",
            "   1000.0      2000     102  phone-pushgw     not judged",
            "    200.0       400     100  phone-shell      240 ok",
            "     30.0        60     101  phone-audiod     20 OVER",
            "      6.0        12     104  phone-smsd       20 ok (started during the count)",
            "    236.0                    judged together  300 ok",
            "phone-audiod (pid 101) woke 30.0 times a minute, over its 20",
            "FAIL",
        ])
        _, ok = idle.judge(table, idle.load_budget(self.budget("phone-shell 240\nphone-* 30\ntotal 230\n")))
        self.assertFalse(ok)
        # The first line that matches is the one.
        lines, ok = idle.judge(table, idle.load_budget(self.budget("phone-shell 240\nphone-* 30\nphone-pushgw -\n")))
        self.assertFalse(ok)
        self.assertIn("   1000.0      2000     102  phone-pushgw     30 OVER", lines)
        lines, ok = idle.judge(table, idle.load_budget(self.budget("phone-pushgw -\nphone-shell 240\nphone-* 30\n")))
        self.assertTrue(ok, lines)
        self.assertEqual(lines[-1], "PASS")

    def test_a_budget_line_it_cannot_read(self):
        with self.assertRaises(ValueError):
            idle.load_budget(self.budget("phone-shell\n"))

    # check: the kit's two snapshots ("pid wake-ups comm", wake_snap in
    # on-phone.sh), the exit status the verdict.
    def test_check_two_snapshots(self):
        a = os.path.join(self.tmp, "a")
        b = os.path.join(self.tmp, "b")
        self.write(a, "812 1000 phone-shell\n901 20 phone-telephony\n77 5 ModemManager\n")
        self.write(b, "812 1300 phone-shell\n901 50 phone-telephony\n77 905 ModemManager\n")
        budget = self.budget("phone-shell 40\nphone-* 10\n")
        r = subprocess.run([sys.executable, IDLE, "check", a, b, "--secs", "600", "--budget", budget],
                           capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertIn("     90.0       900      77  ModemManager     not in the budget", r.stdout)
        self.assertIn("     30.0       300     812  phone-shell      40 ok", r.stdout)
        r = subprocess.run([sys.executable, IDLE, "check", a, b, "--secs", "60", "--budget", budget],
                           capture_output=True, text=True)
        self.assertEqual(r.returncode, 1, r.stdout + r.stderr)
        self.assertIn("phone-telephony (pid 901) woke 30.0 times a minute, over its 10", r.stdout)

    def test_count_the_fake_proc(self):
        self.process(100, 1, "phone-shell", 10)
        r = subprocess.run([sys.executable, IDLE, "count", "--secs", "0.1", "--tree", "100", "--proc", self.proc,
                            "--budget", self.budget("phone-shell 1\n")], capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertIn("      0.0         0     100  phone-shell      1 ok", r.stdout)
        r = subprocess.run([sys.executable, IDLE, "count", "--secs", "0.1", "--tree", "999", "--proc", self.proc,
                            "--budget", self.budget("phone-shell 1\n")], capture_output=True, text=True)
        self.assertEqual(r.returncode, 2, r.stdout + r.stderr)

    # The budget in the tree reads, and names the Shell, the renderer and
    # every service the Shell starts.
    def test_the_budget_in_the_tree(self):
        lines, total = idle.load_budget(os.path.join(FW, "tools", "perf", "idle-budget.txt"))
        self.assertIsNotNone(total)
        names = ["phone-shell", "phone-paint", "phone-audiod", "phone-telephony", "phone-smsd", "phone-nfcd", "phone-pushd",
                 "phone-displayd", "phone-mediad", "phone-keystored", "phone-imed"]
        for n in names:
            limit = next((lim for pattern, lim in lines if idle.fnmatch.fnmatchcase(n, pattern)), "none")
            self.assertIsInstance(limit, float, n)


if __name__ == "__main__":
    unittest.main()
