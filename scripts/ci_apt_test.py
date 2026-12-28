"""Tests of scripts/ci-apt.sh, the apt step of every CI job, with stand-ins
for sudo and apt-get whose mirrors answer, fail or trickle as each test
says: a trickling mirror is cut off at the try's limit and the next try goes
without the Azure mirror; a package apt-get does not know ends it at once;
every try used up fails and installs nothing. And the workflows: every apt
step runs through the script, at the root of the checkout, after it.

    python3 -m unittest scripts/ci_apt_test.py
"""
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
SCRIPT = os.path.join(HERE, "ci-apt.sh")
WORKFLOWS = os.path.join(ROOT, ".github", "workflows")
# GitHub's ubuntu-24.04 runner's /etc/apt/apt-mirrors.txt (2026-12-24).
MIRRORS = ("http://azure.archive.ubuntu.com/ubuntu/\tpriority:1\n"
           "https://archive.ubuntu.com/ubuntu/\tpriority:2\n"
           "https://security.ubuntu.com/ubuntu/\tpriority:3\n")
WITHOUT_AZURE = MIRRORS.split("\n", 1)[1]

FAKE_SUDO = '#!/bin/sh\nexec "$@"\n'
# apt-get as ci-apt.sh calls it. The mirror is FAKE_AZURE while the list
# names the Azure mirror, FAKE_OTHER otherwise: each answers an update and
# a download with ok, fail, or trickle (a line, then nothing more, never
# done). Without package lists it knows no package, as apt-get.
FAKE_APT = """#!{python}
import json, os, sys, time
args = sys.argv[1:]
path = os.environ["CI_APT_MIRRORS"]
mirrors = open(path).read() if os.path.exists(path) else ""
azure = "azure.archive.ubuntu.com" in mirrors
state = os.environ["FAKE_STATE"]
with open(os.path.join(state, "calls"), "a") as f:
    f.write(json.dumps({"args": args, "azure": azure, "mirrors": mirrors}) + "\\n")
mirror = json.loads(os.environ["FAKE_AZURE" if azure else "FAKE_OTHER"])


def fetch(what):
    how = mirror.get(what, "ok")
    if how == "trickle":
        print("Get:1 http://mirror/ubuntu noble/main amd64 Packages [1913 kB]", flush=True)
        while True:
            time.sleep(0.2)
    if how == "fail":
        print("E: Failed to fetch http://mirror/ubuntu/dists/noble/InRelease  Could not connect")
        sys.exit(100)


def fail(*lines):
    print("\\n".join(lines))
    sys.exit(100)


lists, downloaded = os.path.join(state, "lists"), os.path.join(state, "downloaded")
if args == ["update"]:
    fetch("update")
    open(lists, "w").close()
    print("Reading package lists... Done")
elif args[:3] == ["install", "-y", "--download-only"]:
    for p in args[3:]:
        if not os.path.exists(lists) or p == os.environ.get("FAKE_UNKNOWN"):
            fail("E: Unable to locate package " + p)
        if p == os.environ.get("FAKE_NO_CANDIDATE"):
            fail("Package %s is not available, but is referred to by another package." % p,
                 "E: Package '%s' has no installation candidate" % p)
    fetch("download")
    with open(downloaded, "w") as f:
        f.write(" ".join(args[3:]))
elif args[:3] == ["install", "-y", "--no-download"]:
    if not os.path.exists(downloaded) or open(downloaded).read() != " ".join(args[3:]):
        fail("E: Unable to fetch some archives, maybe run apt-get update or try with --fix-missing?")
    if os.environ.get("FAKE_INSTALL") == "fail":
        fail("E: Sub-process /usr/bin/dpkg returned an error code (1)")
    print("Setting up " + " ".join(args[3:]))
else:
    sys.exit("apt-get: not a call of ci-apt.sh: " + " ".join(args))
"""


def read(path):
    with open(path, encoding="utf-8") as f:
        return f.read()


class CiApt(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="ci-apt-test-")
        self.addCleanup(shutil.rmtree, self.tmp, ignore_errors=True)
        self.bin = os.path.join(self.tmp, "bin")
        self.state = os.path.join(self.tmp, "state")
        os.mkdir(self.bin)
        os.mkdir(self.state)
        for name, text in (("sudo", FAKE_SUDO), ("apt-get", FAKE_APT.replace("{python}", sys.executable))):
            p = os.path.join(self.bin, name)
            with open(p, "w", encoding="utf-8") as f:
                f.write(text)
            os.chmod(p, 0o755)
        self.mirrors = os.path.join(self.tmp, "apt-mirrors.txt")
        with open(self.mirrors, "w", encoding="utf-8") as f:
            f.write(MIRRORS)
        # The runner's image comes with package lists.
        open(os.path.join(self.state, "lists"), "w").close()
        self.env = {k: v for k, v in os.environ.items() if not k.startswith(("CI_APT_", "FAKE_"))}
        self.env.update(PATH=self.bin + os.pathsep + os.environ["PATH"], CI_APT_MIRRORS=self.mirrors,
                        CI_APT_PAUSE="0", FAKE_STATE=self.state, FAKE_AZURE="{}", FAKE_OTHER="{}")

    def apt(self, *pkgs, args=("apt-get", "install", "-y"), **env):
        start = time.monotonic()
        r = subprocess.run(["sh", SCRIPT, *args, *pkgs], env=dict(self.env, **env), capture_output=True,
                           text=True, timeout=120)
        return r.returncode, r.stdout + r.stderr, time.monotonic() - start

    def calls(self):
        path = os.path.join(self.state, "calls")
        if not os.path.exists(path):
            return []
        return [json.loads(line) for line in read(path).splitlines()]

    def steps(self):
        """Each call as (update, download or install; the mirror it had)."""
        kind = {"--download-only": "download", "--no-download": "install"}
        return [("update" if c["args"] == ["update"] else kind[c["args"][2]], "azure" if c["azure"] else "other")
                for c in self.calls()]

    def forget_calls(self):
        os.remove(os.path.join(self.state, "calls"))

    def assertListAsBefore(self):
        self.assertEqual(read(self.mirrors), MIRRORS)

    def test_a_mirror_that_answers_installs_at_once(self):
        code, out, _ = self.apt("g++-14", "cmake", "ninja-build")
        self.assertEqual(code, 0, out)
        self.assertEqual([c["args"] for c in self.calls()], [
            ["update"],
            ["install", "-y", "--download-only", "g++-14", "cmake", "ninja-build"],
            ["install", "-y", "--no-download", "g++-14", "cmake", "ninja-build"]])
        self.assertEqual(self.steps(), [("update", "azure"), ("download", "azure"), ("install", "azure")])
        self.assertIn("ci-apt: try 1 of 3 (at most 240 s)\n", out)
        self.assertIn("Setting up g++-14 cmake ninja-build\n", out)
        self.assertListAsBefore()

    def test_a_trickle_is_cut_off_and_the_next_try_goes_without_azure(self):
        code, out, secs = self.apt("ffmpeg", CI_APT_TRY="2", FAKE_AZURE='{"download": "trickle"}')
        self.assertEqual(code, 0, out)
        self.assertEqual(self.steps(), [("update", "azure"), ("download", "azure"),
                                        ("update", "other"), ("download", "other"), ("install", "other")])
        self.assertIn("ci-apt: try 1 cut off at its limit of 2 s\n", out)
        self.assertIn("ci-apt: try 2 of 3, without the Azure mirror (at most 2 s)\n", out)
        self.assertEqual(self.calls()[2]["mirrors"], WITHOUT_AZURE)
        self.assertGreaterEqual(secs, 1)
        self.assertLess(secs, 10)
        self.assertListAsBefore()

    def test_a_trickling_update_uses_up_its_try(self):
        code, out, _ = self.apt("ffmpeg", CI_APT_TRY="2", FAKE_AZURE='{"update": "trickle"}')
        self.assertEqual(code, 0, out)
        self.assertEqual(self.steps(), [("update", "azure"), ("update", "other"), ("download", "other"),
                                        ("install", "other")])
        self.assertIn("ci-apt: try 1 cut off at its limit of 2 s\n", out)
        self.assertListAsBefore()

    def test_every_try_used_up_fails_and_installs_nothing(self):
        code, out, _ = self.apt("ffmpeg", CI_APT_TRY="2", FAKE_AZURE='{"download": "trickle"}',
                                FAKE_OTHER='{"update": "fail", "download": "fail"}')
        self.assertEqual(code, 1, out)
        self.assertEqual(self.steps(), [("update", "azure"), ("download", "azure"), ("update", "other"),
                                        ("download", "other"), ("update", "azure"), ("download", "azure")])
        self.assertIn("ci-apt: try 2 did not download the packages (apt-get exit 100)\n", out)
        self.assertIn("ci-apt: try 3 cut off at its limit of 2 s\n", out)
        self.assertRegex(out, r"ci-apt: apt-get did not download the packages in \d+ s and 3 tries\n")
        self.assertNotIn("installing", out)
        self.assertListAsBefore()

    def test_the_budget_ends_the_tries(self):
        code, out, secs = self.apt("ffmpeg", CI_APT_TRY="2", CI_APT_TRIES="9", CI_APT_BUDGET="4",
                                   FAKE_AZURE='{"update": "trickle"}', FAKE_OTHER='{"update": "trickle"}')
        self.assertEqual(code, 1, out)
        updates = self.steps()
        self.assertIn(len(updates), (2, 3), out)
        self.assertEqual(updates[:2], [("update", "azure"), ("update", "other")])
        self.assertRegex(out, rf"did not download the packages in \d+ s and {len(updates)} tries\n")
        self.assertLess(secs, 4 + 3)
        self.assertListAsBefore()

    def test_a_package_apt_get_does_not_know_ends_it_at_once(self):
        for env, line in (({"FAKE_UNKNOWN": "nope"}, "E: Unable to locate package nope\n"),
                          ({"FAKE_NO_CANDIDATE": "nope"}, "E: Package 'nope' has no installation candidate\n")):
            with self.subTest(line=line):
                code, out, _ = self.apt("cmake", "nope", **env)
                self.assertEqual(code, 100, out)
                self.assertEqual(self.steps(), [("update", "azure"), ("download", "azure")])
                self.assertIn(line, out)
                self.assertIn("ci-apt: apt-get does not know a package: no more tries\n", out)
                self.assertListAsBefore()
                self.forget_calls()

    def test_a_package_unknown_without_lists_is_tried_again(self):
        # The update failed and the image had no lists: apt-get knows no
        # package at all, which says nothing of the package.
        os.remove(os.path.join(self.state, "lists"))
        code, out, _ = self.apt("cmake", FAKE_AZURE='{"update": "fail"}')
        self.assertEqual(code, 0, out)
        self.assertEqual(self.steps(), [("update", "azure"), ("download", "azure"), ("update", "other"),
                                        ("download", "other"), ("install", "other")])
        self.assertIn("E: Unable to locate package cmake\n", out)
        self.assertNotIn("no more tries", out)

    def test_the_install_fails_as_it_fails(self):
        code, out, _ = self.apt("cmake", FAKE_INSTALL="fail")
        self.assertEqual(code, 100, out)
        self.assertIn("E: Sub-process /usr/bin/dpkg returned an error code (1)\n", out)
        self.assertListAsBefore()

    def test_a_list_without_azure_is_left_as_it_is(self):
        for text in (WITHOUT_AZURE, None):
            with self.subTest(list=text):
                if text is None:
                    os.remove(self.mirrors)
                else:
                    with open(self.mirrors, "w", encoding="utf-8") as f:
                        f.write(text)
                    os.utime(self.mirrors, (1, 1))
                code, out, _ = self.apt("cmake", CI_APT_TRY="1", CI_APT_TRIES="2", FAKE_OTHER='{"update": "trickle"}')
                self.assertEqual(code, 1, out)
                self.assertEqual(self.steps(), [("update", "other")] * 2)
                self.assertNotIn("without the Azure mirror", out)
                if text is None:
                    self.assertFalse(os.path.exists(self.mirrors))
                else:
                    self.assertEqual(read(self.mirrors), text)
                    self.assertEqual(os.stat(self.mirrors).st_mtime, 1)
                self.forget_calls()

    def test_only_apt_get_install_y_and_packages(self):
        for args in (["apt-get", "install", "-y"], ["apt-get", "install", "cmake"], ["install", "-y", "cmake"],
                     ["apt-get", "remove", "-y", "cmake"], ["apt-get", "install", "-y", "-o", "Acquire::Retries=3",
                                                            "cmake"],
                     ["apt-get", "install", "-y", "cmake", "--no-install-recommends"]):
            with self.subTest(args=args):
                code, out, _ = self.apt(args=args)
                self.assertEqual(code, 2, out)
        for env in ({"CI_APT_TRY": "4m"}, {"CI_APT_TRIES": "-1"}):
            with self.subTest(env=env):
                code, out, _ = self.apt("cmake", **env)
                self.assertEqual(code, 2, out)
        self.assertEqual(self.calls(), [])
        self.assertListAsBefore()

    def test_a_workflow_step_runs_as_written(self):
        # capi's step as GitHub's runner runs it, in the tree.
        (cmd,) = [c for job, c in apt_steps(read(os.path.join(WORKFLOWS, "ci.yml"))) if job == "capi"]
        r = subprocess.run(["bash", "-e", "-c", cmd], cwd=ROOT, env=self.env, capture_output=True, text=True,
                           timeout=60)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertEqual(self.calls()[-1]["args"], ["install", "-y", "--no-download", "g++-14", "cmake", "ninja-build"])


# The command of an apt step: the script, then the words of the apt-get
# command it stands for and the packages (where a reader of the workflow
# finds them), then perhaps what the step runs next.
STEP = re.compile(r"^(?:run: )?sh scripts/ci-apt\.sh apt-get install -y(?: [a-z0-9][a-z0-9.+-]*)+(?: && .+)?$")


def jobs_of(text):
    """{job: its lines} of a workflow."""
    jobs, job = {}, None
    for line in text.split("\njobs:\n", 1)[1].splitlines():
        m = re.match(r"^  ([A-Za-z0-9_-]+):\s*$", line)
        if m:
            job = m.group(1)
            jobs[job] = []
        elif line and not line[0].isspace() and not line.startswith("#"):
            break
        elif job:
            jobs[job].append(line)
    return jobs


def steps_of(lines):
    """A job's steps, each its lines (comments between steps left out)."""
    steps = []
    for line in lines:
        if line.startswith("      - "):
            steps.append([line])
        elif steps and line.startswith("        "):
            steps[-1].append(line)
    return steps


def apt_steps(text):
    """(job, command) of each apt step of a workflow."""
    return [(job, line.strip().removeprefix("- ").removeprefix("run: ")) for job, lines in jobs_of(text).items()
            for line in lines if "scripts/ci-apt.sh" in line and not line.strip().startswith("#")]


class WorkflowsTest(unittest.TestCase):
    def setUp(self):
        self.files = {n: read(os.path.join(WORKFLOWS, n)) for n in sorted(os.listdir(WORKFLOWS))
                      if n.endswith((".yml", ".yaml"))}

    def test_every_apt_step_runs_through_the_script(self):
        # An apt-get of a step's own would install without the limits and
        # the other mirror.
        n = 0
        for name, text in self.files.items():
            for i, line in enumerate(text.splitlines(), 1):
                s = line.strip()
                if s.startswith("#") or not re.search(r"apt-get|\bapt (install|update)\b", s):
                    continue
                with self.subTest(file=name, line=i):
                    self.assertRegex(s, STEP)
                    n += 1
        self.assertGreater(n, 0)

    def test_each_apt_step_runs_at_the_root_after_the_checkout(self):
        n = 0
        for name, text in self.files.items():
            self.assertNotRegex(text.split("\njobs:\n", 1)[0], r"(?m)^defaults:", name)
            for job, lines in jobs_of(text).items():
                head = lines[:lines.index("    steps:")] if "    steps:" in lines else lines
                checkout = None
                for step in steps_of(lines):
                    body = "\n".join(step)
                    if checkout is None and "uses: actions/checkout@" in body:
                        checkout = body
                    if "scripts/ci-apt.sh" not in body:
                        continue
                    n += 1
                    with self.subTest(file=name, job=job):
                        self.assertIsNotNone(checkout, "an apt step before the checkout")
                        self.assertNotRegex(checkout, r"\n +(path|repository|sparse-checkout):")
                        self.assertNotIn("working-directory:", body)
                        self.assertFalse([h for h in head if h.startswith("    defaults:")])
        self.assertEqual(n, sum(len(apt_steps(t)) for t in self.files.values()))
        self.assertGreater(n, 0)

    def test_the_checks_job_runs_this_test(self):
        self.assertIn("scripts/ci_apt_test.py", "\n".join(jobs_of(self.files["ci.yml"])["checks"]))


if __name__ == "__main__":
    unittest.main()
