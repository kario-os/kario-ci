"""Tests of scripts/fuzz-go.sh, make fuzz's run of one Go fuzz target, with a
stand-in for go that plays one outcome per call: a run Go 1.25 ends with
only its own "context deadline exceeded" and no input written runs once
more (golang/go#75804); a finding, an input written under that error, or
any other failure fails at once; and make fuzz runs its Go targets so.

    python3 -m unittest scripts/fuzz_go_test.py
"""
import json
import os
import shutil
import subprocess
import sys
import tempfile
import time
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
SCRIPT = os.path.join(HERE, "fuzz-go.sh")
INPUT = "0a1b2c3d4e5f6a7b"

PROGRESS = ("fuzz: elapsed: 0s, gathering baseline coverage: 0/3 completed\n"
            "fuzz: elapsed: 0s, gathering baseline coverage: 3/3 completed, now fuzzing with 8 workers\n"
            "fuzz: elapsed: 57s, execs: 4311492 (81434/sec), new interesting: 0 (total: 3)\n"
            "fuzz: elapsed: 1m0s, execs: 4545070 (77778/sec), new interesting: 0 (total: 3)\n"
            "fuzz: elapsed: 1m0s, execs: 4545070 (0/sec), new interesting: 0 (total: 3)\n")
FAILED = "FAIL\nexit status 1\nFAIL\t{pkg}\t60.214s\n"
MINIMIZING = "fuzz: elapsed: 58s, minimizing\n"

# name: (go's output, its exit status, whether it writes an input into the
# package's testdata/fuzz)
OUTCOMES = {
    "pass": (PROGRESS + "PASS\nok  \t{pkg}\t60.204s\n", 0, False),
    "deadline": (PROGRESS + "--- FAIL: {target} (60.01s)\n    context deadline exceeded\n" + FAILED, 1, False),
    "logged": (PROGRESS + "--- FAIL: {target} (60.01s)\n    rig_test.go:31: sockets in /tmp/rig1234\n"
               "    context deadline exceeded\n" + FAILED, 1, False),
    # The race while a crasher was being minimized: Go still writes it.
    "minimizing": (PROGRESS + MINIMIZING + "--- FAIL: {target} (60.01s)\n    context deadline exceeded\n" + FAILED,
                   1, True),
    # ... and could not: the deadline is not the error's last line.
    "unwritten": (PROGRESS + MINIMIZING + "--- FAIL: {target} (60.01s)\n    context deadline exceeded\n"
                  "    open testdata/fuzz/{target}/" + INPUT + ": permission denied\n" + FAILED, 1, False),
    "crash": (PROGRESS + MINIMIZING + "--- FAIL: {target} (58.40s)\n    --- FAIL: {target} (0.00s)\n"
              "        rpc_test.go:41: context deadline exceeded\n    \n"
              "    Failing input written to testdata/fuzz/{target}/" + INPUT + "\n"
              "    To re-run:\n    go test -run={target}/" + INPUT + "\n" + FAILED, 1, True),
    "hung": (PROGRESS + "--- FAIL: {target} (12.40s)\n"
             "    fuzzing process hung or terminated unexpectedly: exit status 2\n" + FAILED, 1, False),
    "build": ("# {pkg}\nx_test.go:3:1: syntax error: non-declaration statement outside function body\n"
              "FAIL\t{pkg} [build failed]\nFAIL\n", 1, False),
}

FAKE_GO = """#!{python}
import json, os, sys, time
with open(os.environ["FAKE_CALLS"], "a") as f:
    f.write(json.dumps(sys.argv[1:]) + "\\n")
with open(os.environ["FAKE_CALLS"]) as f:
    n = len(f.readlines())
plan = os.environ["FAKE_PLAN"].split(",")
if n > len(plan):
    sys.exit("go: call %d, the plan has %d" % (n, len(plan)))
with open(os.environ["FAKE_OUTCOMES"]) as f:
    out, rc, writes = json.load(f)[plan[n - 1]]
pkg = sys.argv[-1]
target = next(a for a in sys.argv if a.startswith("-fuzz="))[len("-fuzz=^"):-1]
if writes:
    time.sleep(0.05)
    d = os.path.join(pkg, "testdata", "fuzz", target)
    os.makedirs(d, exist_ok=True)
    with open(os.path.join(d, "{input}"), "w") as f:
        f.write("go test fuzz v1\\n[]byte(\\"x\\")\\n")
sys.stdout.write(out.format(pkg="example.com/m/" + pkg.lstrip("./"), target=target))
sys.exit(rc)
"""


class FuzzGo(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="fuzz-go-test-")
        self.addCleanup(shutil.rmtree, self.tmp, ignore_errors=True)
        self.module = os.path.join(self.tmp, "m")
        os.makedirs(os.path.join(self.module, "pkg"))
        self.calls = os.path.join(self.tmp, "calls")
        outcomes = os.path.join(self.tmp, "outcomes.json")
        with open(outcomes, "w") as f:
            json.dump(OUTCOMES, f)
        self.go = os.path.join(self.tmp, "go")
        with open(self.go, "w") as f:
            f.write(FAKE_GO.replace("{python}", sys.executable).replace("{input}", INPUT))
        os.chmod(self.go, 0o755)
        self.env = {k: v for k, v in os.environ.items() if not k.startswith("MAKE") and k != "MFLAGS"}
        self.env.update(GO=self.go, FAKE_CALLS=self.calls, FAKE_OUTCOMES=outcomes)

    def fuzz(self, plan):
        r = subprocess.run(["sh", SCRIPT, "./pkg", "FuzzThing", "-fuzztime=60s", "-parallel=8"],
                           env=dict(self.env, FAKE_PLAN=plan), cwd=self.module, capture_output=True, text=True)
        return r.returncode, r.stdout + r.stderr

    def go_calls(self):
        if not os.path.exists(self.calls):
            return []
        with open(self.calls) as f:
            return [json.loads(line) for line in f]

    def forget_calls(self):
        if os.path.exists(self.calls):
            os.remove(self.calls)

    def written(self):
        d = os.path.join(self.module, "pkg", "testdata", "fuzz", "FuzzThing")
        return sorted(os.listdir(d)) if os.path.isdir(d) else []

    def assertOnce(self, plan):
        code, out = self.fuzz(plan)
        self.assertEqual(code, 1, out)
        self.assertEqual(len(self.go_calls()), 1, out)
        self.assertNotIn("once more", out)
        return out

    def test_a_pass_runs_once(self):
        code, out = self.fuzz("pass")
        self.assertEqual(code, 0, out)
        self.assertEqual(self.go_calls(), [["test", "-run=^$", "-fuzz=^FuzzThing$", "-fuzztime=60s", "-parallel=8",
                                            "./pkg"]])
        self.assertIn("ok  \texample.com/m/pkg", out)

    def test_the_deadline_alone_runs_once_more(self):
        code, out = self.fuzz("deadline,pass")
        self.assertEqual(code, 0, out)
        self.assertEqual(len(self.go_calls()), 2, out)
        self.assertEqual(self.go_calls()[0], self.go_calls()[1])
        self.assertIn("    context deadline exceeded\n", out)
        self.assertIn("fuzz: ./pkg:FuzzThing ended with Go's own \"context deadline exceeded\" and wrote no input "
                      "(golang/go#75804): running it once more\n", out)
        self.assertIn("ok  \texample.com/m/pkg", out)

    def test_once_more_only(self):
        code, out = self.fuzz("deadline,deadline")
        self.assertEqual(code, 1, out)
        self.assertEqual(len(self.go_calls()), 2, out)
        self.assertEqual(out.count("running it once more"), 1, out)

    def test_the_rerun_fails_as_it_fails(self):
        code, out = self.fuzz("deadline,crash")
        self.assertEqual(code, 1, out)
        self.assertEqual(len(self.go_calls()), 2, out)
        self.assertIn("Failing input written to testdata/fuzz/FuzzThing/" + INPUT, out)
        self.assertEqual(self.written(), [INPUT])

    def test_the_deadline_after_the_targets_own_lines(self):
        code, out = self.fuzz("logged,pass")
        self.assertEqual(code, 0, out)
        self.assertEqual(len(self.go_calls()), 2, out)

    def test_an_input_written_under_the_deadline_fails_at_once(self):
        out = self.assertOnce("minimizing,pass")
        self.assertEqual(self.written(), [INPUT])
        self.assertIn("fuzz: ./pkg:FuzzThing ended with \"context deadline exceeded\" but wrote "
                      "./pkg/testdata/fuzz/FuzzThing/" + INPUT + " (golang/go#75804 hid what it found)\n", out)

    def test_an_input_from_before_does_not_count(self):
        d = os.path.join(self.module, "pkg", "testdata", "fuzz", "FuzzThing")
        os.makedirs(d)
        old = os.path.join(d, "regression")
        with open(old, "w") as f:
            f.write("go test fuzz v1\n[]byte(\"old\")\n")
        past = time.time() - 600
        os.utime(old, (past, past))
        code, out = self.fuzz("deadline,pass")
        self.assertEqual(code, 0, out)
        self.assertEqual(len(self.go_calls()), 2, out)

    def test_a_finding_fails_at_once(self):
        out = self.assertOnce("crash,pass")
        self.assertIn("Failing input written to testdata/fuzz/FuzzThing/" + INPUT, out)
        self.assertEqual(self.written(), [INPUT])

    def test_other_failures_fail_at_once(self):
        for plan in ("unwritten", "hung", "build"):
            with self.subTest(plan=plan):
                self.forget_calls()
                self.assertOnce(plan + ",pass")

    def test_no_target(self):
        r = subprocess.run(["sh", SCRIPT, "./pkg"], env=self.env, cwd=self.module, capture_output=True, text=True)
        self.assertEqual(r.returncode, 2)
        self.assertIn("scripts/fuzz-go.sh PACKAGE TARGET [FLAG...]", r.stderr)
        self.assertEqual(self.go_calls(), [])

    @unittest.skipIf(shutil.which("make") is None, "needs make")
    def test_make_fuzz_runs_its_go_targets_so(self):
        def make(plan):
            r = subprocess.run(["make", "-s", "-C", ROOT, "-o", "fuzz-harnesses", "fuzz", "ONLY=^./obex:FuzzDecode$$",
                                "FUZZTIME=7s", "FUZZBIN=" + os.path.join(self.tmp, "bin"), "GO=" + self.go],
                               env=dict(self.env, FAKE_PLAN=plan), capture_output=True, text=True)
            return r.returncode, r.stdout + r.stderr

        code, out = make("deadline,pass")
        self.assertEqual(code, 0, out)
        self.assertIn("fuzz: ./obex:FuzzDecode for 7s\n", out)
        self.assertIn("running it once more", out)
        self.assertEqual(self.go_calls(), [["test", "-run=^$", "-fuzz=^FuzzDecode$", "-fuzztime=7s",
                                            "-fuzzminimizetime=10s", "-parallel=8", "./obex"]] * 2)
        self.forget_calls()
        code, out = make("hung,pass")
        self.assertNotEqual(code, 0, out)
        self.assertEqual(len(self.go_calls()), 1, out)


if __name__ == "__main__":
    unittest.main()
