"""Tests of scripts/fuzz-weekly.py and of the lines fuzz-weekly.yml runs it
with: the groups make fuzz-list's Go targets are fuzzed in, each target's
corpus under the cache key the fuzz workflow gives it, a cache step for each
place in a group, and a group's run, which builds the C and C++ harnesses
once and goes past a target that fails.

    python3 -m unittest scripts/fuzz_weekly_test.py
"""
import importlib.util
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
SCRIPT = os.path.join(HERE, "fuzz-weekly.py")
WEEKLY = os.path.join(ROOT, ".github/workflows/fuzz-weekly.yml")
FUZZ = os.path.join(ROOT, ".github/workflows/fuzz.yml")
sys.path.insert(0, HERE)
import fuzz_go_test  # noqa: E402 (its stand-in for go)

_spec = importlib.util.spec_from_file_location("fuzz_weekly", SCRIPT)
fw = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(fw)


def read(path):
    with open(path, encoding="utf-8") as f:
        return f.read()


def job(path, name):
    """A workflow job's lines, its own line left out."""
    m = re.search(rf"^  {re.escape(name)}:\n((?:(?:    .*)?\n)*)", read(path), re.M)
    if m is None:
        raise AssertionError(f"{path}: no job {name}")
    return m.group(1)


def step_run(path, job_name, step_id):
    """What a workflow step, named by its id, runs."""
    steps = re.split(r"^      - ", job(path, job_name), flags=re.M)[1:]
    for s in steps:
        if re.search(rf"^        id: {re.escape(step_id)}$", s, re.M):
            m = re.search(r"^        run: \|\n((?:(?:          .*)?\n)*)", s, re.M)
            if m:
                return "".join(line[10:] + "\n" for line in m.group(1).splitlines())
            m = re.search(r"^        run: (.+)$", s, re.M)
            if m:
                return m.group(1) + "\n"
    raise AssertionError(f"{path}: job {job_name} has no step {step_id} that runs something")


def minutes():
    return int(re.search(r"^  MINUTES: (\d+)$", read(WEEKLY), re.M).group(1))


def parse_outputs(text):
    out, lines, i = {}, text.split("\n"), 0
    while i < len(lines):
        if not lines[i]:
            i += 1
        elif "<<" in lines[i] and "=" not in lines[i].split("<<", 1)[0]:
            k, delim = lines[i].split("<<", 1)
            end = lines.index(delim, i + 1)
            out[k] = "\n".join(lines[i + 1:end])
            i = end + 1
        else:
            k, v = lines[i].split("=", 1)
            out[k] = v
            i += 1
    return out


def clean_env(**more):
    env = {k: v for k, v in os.environ.items()
           if not k.startswith(("MAKE", "GITHUB_", "RUNNER_")) and k not in ("MFLAGS", "GOFLAGS")}
    env.update(more)
    return env


def makefile_go_targets():
    m = re.search(r"^FUZZ_TARGETS := \\\n((?:.*\\\n)*.*)$", read(os.path.join(ROOT, "Makefile")), re.M)
    return sorted(m.group(1).replace("\\\n", " ").split())


class Groups(unittest.TestCase):
    def test_every_target_once_in_as_few_groups_as_hold_them(self):
        for n in range(1, 260):
            targets = [f"./p{i:03d}:FuzzX" for i in range(n)]
            gs = fw.groups(targets)
            with self.subTest(n=n):
                self.assertEqual([t for g in gs for t in g], targets)
                self.assertEqual(len(gs), -(-n // fw.SIZE))
                self.assertLessEqual(max(map(len, gs)), fw.SIZE)
                self.assertLessEqual(max(map(len, gs)) - min(map(len, gs)), 1)

    def test_plan(self):
        lines = ["./obex:FuzzServe\n", "libfuzzer:ws-frames\n", "./audio:FuzzPlay\n", "\n", "./obex:FuzzClient\n"]
        outputs, summary = fw.plan(lines, 5)
        self.assertEqual(json.loads(outputs["groups"]),
                         [{"group": "go-1", "targets": "./audio:FuzzPlay ./obex:FuzzClient ./obex:FuzzServe"}])
        self.assertEqual(outputs["timeout"], str(3 * (2 * 5 + fw.PER_TARGET) + fw.SETUP))
        self.assertIn("3 targets in 1 group of 3, 5 minutes each", summary)
        self.assertIn("- go-1: `./audio:FuzzPlay` `./obex:FuzzClient` `./obex:FuzzServe`", summary)
        many = [f"./p{i:03d}:FuzzX\n" for i in range(101)]
        gs = json.loads(fw.plan(many, 5)[0]["groups"])
        self.assertEqual([g["group"] for g in gs], [f"go-{i:02d}" for i in range(1, 12)])
        self.assertEqual(sorted({len(g["targets"].split()) for g in gs}), [9, 10])

    def test_what_plan_refuses(self):
        for lines, mins in ((["libfuzzer:ws-frames\n"], 5), (["make[1]: Entering directory '/k'\n"], 5),
                            (["./obex:FuzzServe\n"], 0), (["./obex:FuzzServe\n"] * 1, 200)):
            with self.subTest(lines=lines, minutes=mins), self.assertRaises(fw.Error):
                fw.plan(lines, mins)
        many = [f"./p{i:03d}:FuzzX\n" for i in range(fw.SIZE)]
        top = (fw.LIMIT - fw.SETUP) // fw.SIZE
        fw.plan(many, (top - fw.PER_TARGET) // 2)
        with self.assertRaises(fw.Error):
            fw.plan(many, (top - fw.PER_TARGET) // 2 + 1)

    @unittest.skipIf(shutil.which("make") is None, "needs make")
    def test_the_workflows_groups_hold_every_go_target_of_make_fuzz_list(self):
        with tempfile.TemporaryDirectory() as tmp:
            out, summary = os.path.join(tmp, "output"), os.path.join(tmp, "summary")
            r = subprocess.run(["bash", "-e", "-c", step_run(WEEKLY, "plan", "groups")], cwd=ROOT,
                               env=clean_env(MINUTES=str(minutes()), GITHUB_OUTPUT=out, GITHUB_STEP_SUMMARY=summary),
                               capture_output=True, text=True)
            self.assertEqual(r.returncode, 0, r.stderr)
            outputs, text = parse_outputs(read(out)), read(summary)
        gs = json.loads(outputs["groups"])
        listed = subprocess.run(["make", "-s", "fuzz-list"], cwd=ROOT, env=clean_env(), capture_output=True,
                                text=True, check=True).stdout.split()
        go = sorted(t for t in listed if not t.startswith("libfuzzer:"))
        self.assertEqual(go, makefile_go_targets())
        self.assertEqual([t for g in gs for t in g["targets"].split()], go)
        self.assertLessEqual(max(len(g["targets"].split()) for g in gs), fw.SIZE)
        self.assertEqual(len({g["group"] for g in gs}), len(gs))
        self.assertLessEqual(int(outputs["timeout"]), fw.LIMIT)
        self.assertIn(f"{len(go)} targets in {len(gs)} groups", text)

    def test_the_go_job_runs_a_group_from_the_plan(self):
        text = job(WEEKLY, "fuzz-go")
        self.assertIn("    needs: plan\n", text)
        self.assertIn("    timeout-minutes: ${{ fromJSON(needs.plan.outputs.timeout) }}\n", text)
        self.assertIn("        include: ${{ fromJSON(needs.plan.outputs.groups) }}\n", text)
        self.assertIn("      TARGETS: ${{ matrix.targets }}\n", text)
        self.assertIn("      fail-fast: false\n", text)
        self.assertRegex(text, r"\n      max-parallel: \d+\n")
        self.assertIn("    needs: [fuzz, fuzz-go]\n", job(WEEKLY, "prune"))
        self.assertIn("      groups: ${{ steps.groups.outputs.groups }}\n", job(WEEKLY, "plan"))
        self.assertIn("      timeout: ${{ steps.groups.outputs.timeout }}\n", job(WEEKLY, "plan"))


class Corpus(unittest.TestCase):
    TARGETS = ["./shell:FuzzAppMsg", "./ota/delta/bsdiff:FuzzApplyPiece", "./audio/internal/textenc:FuzzDecode"]

    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="fuzz-weekly-test-")
        self.addCleanup(shutil.rmtree, self.tmp, ignore_errors=True)
        self.gocache = os.path.join(self.tmp, "go-build")
        bindir = os.path.join(self.tmp, "bin")
        os.makedirs(bindir)
        with open(os.path.join(bindir, "go"), "w") as f:
            f.write('#!/bin/sh\n[ "$*" = "env GOCACHE" ] || exit 2\necho "$FAKE_GOCACHE"\n')
        os.chmod(os.path.join(bindir, "go"), 0o755)
        self.path = bindir + os.pathsep + os.environ.get("PATH", "")

    def step(self, path, job_name, step_id, **env):
        out = os.path.join(self.tmp, "output")
        if os.path.exists(out):
            os.remove(out)
        r = subprocess.run(["bash", "-e", "-c", step_run(path, job_name, step_id)], cwd=ROOT,
                           env=clean_env(PATH=self.path, FAKE_GOCACHE=self.gocache, RUNNER_TEMP=self.tmp,
                                         GITHUB_OUTPUT=out, **env), capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)
        return parse_outputs(read(out))

    def test_the_cache_keys_and_directories_are_the_fuzz_workflows(self):
        weekly = self.step(WEEKLY, "fuzz-go", "corpus", TARGETS=" ".join(self.TARGETS))
        self.assertEqual(weekly["dirs"].split("\n"), [weekly[f"dir{i}"] for i in (1, 2, 3)])
        for i, t in enumerate(self.TARGETS, 1):
            fuzz = self.step(FUZZ, "fuzz", "corpus", TARGET=t)
            with self.subTest(target=t):
                self.assertEqual(weekly[f"dir{i}"], fuzz["dir"])
                self.assertEqual(weekly[f"key{i}"], fuzz["key"])
                self.assertTrue(os.path.isdir(weekly[f"dir{i}"]))
        self.assertEqual(weekly["dir1"], self.gocache + "/fuzz/github.com/kario-os/kario/shell/FuzzAppMsg")
        self.assertEqual(weekly["key2"], "fuzz-corpus-ota_delta_bsdiff_FuzzApplyPiece")
        self.assertNotIn("dir4", weekly)

    def test_no_more_targets_than_cache_steps(self):
        many = [f"./p{i:03d}:FuzzX" for i in range(fw.SIZE + 1)]
        r = subprocess.run([sys.executable, SCRIPT, "corpus", self.gocache] + many, capture_output=True, text=True)
        self.assertEqual(r.returncode, 2)
        self.assertIn(f"cache steps for {fw.SIZE}", r.stderr)

    def test_a_restore_and_a_save_step_for_each_place_in_a_group(self):
        text = job(WEEKLY, "fuzz-go")
        key = r"\$\{\{ steps\.corpus\.outputs\.key(\d+) \}\}-\$\{\{ github\.run_id \}\}-\$\{\{ github\.run_attempt \}\}"
        restore = re.findall(r"      - uses: actions/cache/restore@v4\n"
                             r"        if: steps\.corpus\.outputs\.dir(\d+) != ''\n"
                             r"        with:\n"
                             r"          path: \$\{\{ steps\.corpus\.outputs\.dir(\d+) \}\}\n"
                             r"          key: " + key + r"\n"
                             r"          restore-keys: \$\{\{ steps\.corpus\.outputs\.key(\d+) \}\}-\n", text)
        save = re.findall(r"      - uses: actions/cache/save@v4\n"
                          r"        if: always\(\) && steps\.corpus\.outputs\.dir(\d+) != ''\n"
                          r"        with:\n"
                          r"          path: \$\{\{ steps\.corpus\.outputs\.dir(\d+) \}\}\n"
                          r"          key: " + key + r"\n", text)
        places = [str(i) for i in range(1, fw.SIZE + 1)]
        for found in (restore, save):
            self.assertTrue(all(len(set(m)) == 1 for m in found), found)
            self.assertEqual([m[0] for m in found], places)
        self.assertEqual(text.count("actions/cache/"), 2 * fw.SIZE)
        corpus, fuzz = text.index("        id: corpus\n"), text.index("fuzz-weekly.py run")
        self.assertLess(corpus, text.index("actions/cache/restore@v4"))
        self.assertLess(text.rindex("actions/cache/restore@v4"), fuzz)
        self.assertLess(fuzz, text.index("actions/cache/save@v4"))


FAKE_MAKE = """#!{python}
import json, os, sys
with open(os.environ["FAKE_CALLS"], "a") as f:
    f.write(json.dumps([sys.argv[1:], os.environ.get("FUZZTIME"), os.environ.get("FUZZPAR")]) + "\\n")
sys.exit(1 if set(sys.argv[1:]) & set(os.environ.get("FAKE_FAIL", "").split(",")) else 0)
"""


class Run(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="fuzz-weekly-test-")
        self.addCleanup(shutil.rmtree, self.tmp, ignore_errors=True)
        self.calls = os.path.join(self.tmp, "calls")
        self.make = os.path.join(self.tmp, "make")
        with open(self.make, "w") as f:
            f.write(FAKE_MAKE.replace("{python}", sys.executable))
        os.chmod(self.make, 0o755)

    def run_group(self, targets, **env):
        r = subprocess.run([sys.executable, SCRIPT, "run"] + targets, cwd=self.tmp,
                           env=clean_env(MAKE=self.make, FAKE_CALLS=self.calls, FUZZTIME="7s", FUZZPAR="3", **env),
                           capture_output=True, text=True)
        calls = []
        if os.path.exists(self.calls):
            with open(self.calls) as f:
                calls = [json.loads(line) for line in f]
        return r.returncode, r.stdout, r.stderr, calls

    def test_the_harnesses_once_then_each_target(self):
        code, out, err, calls = self.run_group(["./a:FuzzA ./b/c:FuzzB"])
        self.assertEqual(code, 0, err)
        self.assertEqual(calls, [[["fuzz-harnesses"], "7s", "3"],
                                 [["-o", "fuzz-harnesses", "fuzz", "ONLY=^./a:FuzzA$$"], "7s", "3"],
                                 [["-o", "fuzz-harnesses", "fuzz", "ONLY=^./b/c:FuzzB$$"], "7s", "3"]])
        self.assertIn("| `./b/c:FuzzB` | passed |", out)

    def test_a_target_that_fails_does_not_stop_the_others(self):
        summary = os.path.join(self.tmp, "summary")
        code, out, err, calls = self.run_group(["./a:FuzzA", "./b:FuzzB", "./c:FuzzC"],
                                               FAKE_FAIL="ONLY=^./b:FuzzB$$", GITHUB_ACTIONS="true",
                                               GITHUB_STEP_SUMMARY=summary)
        self.assertEqual(code, 1, out + err)
        self.assertEqual([c[0][-1] for c in calls], ["fuzz-harnesses", "ONLY=^./a:FuzzA$$", "ONLY=^./b:FuzzB$$",
                                                     "ONLY=^./c:FuzzC$$"])
        self.assertIn("fuzz-weekly: failed: ./b:FuzzB\n", err)
        self.assertIn("::error::./b:FuzzB failed;", out)
        self.assertNotIn("::error::./a:FuzzA", out)
        text = read(summary)
        self.assertIn("| `./a:FuzzA` | passed |", text)
        self.assertIn("| `./b:FuzzB` | failed |", text)
        self.assertIn("| `./c:FuzzC` | passed |", text)

    def test_no_target_without_the_harnesses(self):
        code, out, err, calls = self.run_group(["./a:FuzzA"], FAKE_FAIL="fuzz-harnesses")
        self.assertEqual(code, 1)
        self.assertEqual(len(calls), 1)
        self.assertIn("make fuzz-harnesses failed", err)

    @unittest.skipIf(shutil.which("make") is None, "needs make")
    def test_the_workflows_fuzz_step_with_make_fuzz(self):
        # The C and C++ compilers stand in as true: make fuzz-harnesses runs
        # its recipe, which builds nothing.
        go = os.path.join(self.tmp, "go")
        with open(go, "w") as f:
            f.write(fuzz_go_test.FAKE_GO.replace("{python}", sys.executable).replace("{input}", fuzz_go_test.INPUT))
        os.chmod(go, 0o755)
        outcomes = os.path.join(self.tmp, "outcomes.json")
        with open(outcomes, "w") as f:
            json.dump(fuzz_go_test.OUTCOMES, f)
        fuzzbin = os.path.join(self.tmp, "fuzzbin")
        lines = [line for line in job(WEEKLY, "fuzz-go").splitlines() if "fuzz-weekly.py run" in line]
        self.assertEqual(len(lines), 1)
        cmd = lines[0].split("run: ", 1)[1]
        targets = ["./obex:FuzzDecode", "./usbshare:FuzzServer", "./obex:FuzzParams"]
        r = subprocess.run(["bash", "-e", "-c", cmd], cwd=ROOT,
                           env=clean_env(MINUTES=str(minutes()), TARGETS=" ".join(targets), GO=go, CC14="true",
                                         CXX23="true", FUZZBIN=fuzzbin, FAKE_CALLS=self.calls,
                                         FAKE_OUTCOMES=outcomes, FAKE_PLAN="pass,hung,pass"),
                           capture_output=True, text=True)
        out = r.stdout + r.stderr
        self.assertEqual(r.returncode, 1, out)
        with open(self.calls) as f:
            calls = [json.loads(line) for line in f]
        par = str(os.cpu_count())
        nproc = subprocess.run(["nproc"], capture_output=True, text=True)
        if nproc.returncode == 0:
            par = nproc.stdout.strip()
        self.assertEqual(calls, [["test", "-run=^$", f"-fuzz=^{t.split(':')[1]}$", f"-fuzztime={minutes()}m",
                                  "-fuzzminimizetime=10s", f"-parallel={par}", t.split(":")[0]] for t in targets])
        self.assertEqual(out.count(f"mkdir -p {fuzzbin}\n"), 1, out)
        self.assertIn("fuzz-weekly: failed: ./usbshare:FuzzServer\n", out)


if __name__ == "__main__":
    unittest.main()
