"""Tests of scripts/review-cgroup.sh, which runs make test's go test of
./appreview in a delegated cgroup, with a stand-in for systemd-run and a
directory standing for the cgroup v2 mount: in a scope the command runs in
its child group main, KARIO_REVIEW_CGROUP the scope's directory; without
cgroup v2, systemd-run, a user manager or the controllers it runs as it
is, saying why; its exit status is the command's every way; and make test
runs the package so.

    python3 -m unittest scripts/review_cgroup_test.py
"""
import os
import re
import shutil
import subprocess
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
SCRIPT = os.path.join(HERE, "review-cgroup.sh")

# Notes its arguments; fails as with no user manager, or runs the command
# after its options as systemd-run --scope does.
FAKE_SYSTEMD_RUN = """#!/bin/sh
echo "$*" >> "$FAKE_CALLS"
if [ -n "${FAKE_FAIL:-}" ]; then
    echo "Failed to connect to bus: No medium found" >&2
    exit 1
fi
while [ $# -gt 0 ]; do
    case $1 in
    -p) shift 2 ;;
    -*) shift ;;
    *) break ;;
    esac
done
exec "$@"
"""

# What the command tells: its pid, the cgroup it was given, if any.
COMMAND = ["sh", "-c", 'echo "pid=$$ cgroup=${KARIO_REVIEW_CGROUP-unset}"; exit ${RC:-0}']
SKIPS = "running without a delegated cgroup (TestReviewCgroup and the cgroup half of TestReviewApps skip)"


def own_cgroup():
    with open("/proc/self/cgroup") as f:
        for line in f:
            if line.startswith("0::"):
                return line[3:].rstrip("\n")
    return ""


class ReviewCgroup(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="review-cgroup-test-")
        self.addCleanup(shutil.rmtree, self.tmp, ignore_errors=True)
        self.fs = os.path.join(self.tmp, "cgroup")
        self.scope = self.fs + own_cgroup()
        os.makedirs(self.scope, exist_ok=True)
        self.put(os.path.join(self.fs, "cgroup.controllers"), "cpuset cpu io memory pids\n")
        self.bin = os.path.join(self.tmp, "bin")
        os.makedirs(self.bin)
        self.put(os.path.join(self.bin, "systemd-run"), FAKE_SYSTEMD_RUN)
        os.chmod(os.path.join(self.bin, "systemd-run"), 0o755)
        self.calls = os.path.join(self.tmp, "calls")
        self.env = {k: v for k, v in os.environ.items()
                    if not k.startswith("MAKE") and k not in ("MFLAGS", "KARIO_REVIEW_CGROUP", "FAKE_FAIL", "RC")}
        self.env.update(KARIO_CGROUP_FS=self.fs, FAKE_CALLS=self.calls,
                        PATH=self.bin + os.pathsep + os.environ.get("PATH", "/usr/bin:/bin"))

    def put(self, path, text):
        with open(path, "w") as f:
            f.write(text)

    def run_script(self, rc=0, **env):
        r = subprocess.run(["sh", SCRIPT, *COMMAND], env=dict(self.env, RC=str(rc), **env), capture_output=True,
                           text=True, timeout=60)
        told = re.findall(r"^pid=(\d+) cgroup=(.*)$", r.stdout, re.M)
        self.assertEqual(len(told), 1, r.stdout + r.stderr)
        return r.returncode, told[0][0], told[0][1], r.stderr

    def systemd_runs(self):
        if not os.path.exists(self.calls):
            return []
        with open(self.calls) as f:
            return f.read().splitlines()

    def test_in_a_delegated_scope(self):
        self.put(os.path.join(self.scope, "cgroup.controllers"), "cpu memory pids\n")
        for rc in (0, 3):
            with self.subTest(rc=rc):
                code, pid, cgroup, err = self.run_script(rc)
                self.assertEqual(code, rc, err)
                self.assertEqual(cgroup, self.scope, err)
                with open(os.path.join(self.scope, "main", "cgroup.procs")) as f:
                    self.assertEqual(f.read().strip(), pid, "the command itself moved into main")
                self.assertIn(f"review-cgroup: KARIO_REVIEW_CGROUP={self.scope} (delegated: cpu memory pids)", err)
                self.assertNotIn("skip", err)
        runs = self.systemd_runs()
        self.assertEqual(len(runs), 2, runs)
        self.assertTrue(runs[0].startswith("--user --scope -p Delegate=yes --quiet sh " + SCRIPT + " --in-scope "),
                        runs)

    def test_controllers_not_delegated(self):
        self.put(os.path.join(self.scope, "cgroup.controllers"), "cpu memory\n")
        code, _, cgroup, err = self.run_script(4)
        self.assertEqual((code, cgroup), (4, "unset"), err)
        self.assertIn(f"review-cgroup: no pids controller delegated to {self.scope}: {SKIPS}", err)
        self.assertEqual(len(self.systemd_runs()), 1)

    def test_no_user_manager(self):
        for rc in (0, 5):
            with self.subTest(rc=rc):
                code, _, cgroup, err = self.run_script(rc, FAKE_FAIL="1")
                self.assertEqual((code, cgroup), (rc, "unset"), err)
                self.assertIn("Failed to connect to bus", err)
                self.assertIn(f"review-cgroup: no systemd user scope (systemd-run exited 1): {SKIPS}", err)
        self.assertEqual(len(self.systemd_runs()), 2, "systemd-run was tried once each time")

    def test_no_cgroup_v2(self):
        os.remove(os.path.join(self.fs, "cgroup.controllers"))
        code, _, cgroup, err = self.run_script(6)
        self.assertEqual((code, cgroup), (6, "unset"), err)
        self.assertIn(f"review-cgroup: no cgroup v2 at {self.fs}: {SKIPS}", err)
        self.assertEqual(self.systemd_runs(), [])

    def test_no_systemd_run(self):
        tools = os.path.join(self.tmp, "tools")
        os.makedirs(tools)
        for t in ("sh", "sed", "mkdir", "grep", "cat", "id", "mktemp", "rm"):
            os.symlink(shutil.which(t), os.path.join(tools, t))
        code, _, cgroup, err = self.run_script(7, PATH=tools)
        self.assertEqual((code, cgroup), (7, "unset"), err)
        self.assertIn(f"review-cgroup: no systemd-run: {SKIPS}", err)

    def test_a_cgroup_given_is_kept(self):
        code, _, cgroup, err = self.run_script(0, KARIO_REVIEW_CGROUP="/sys/fs/cgroup/system.slice/store.service")
        self.assertEqual((code, cgroup), (0, "/sys/fs/cgroup/system.slice/store.service"), err)
        self.assertEqual(self.systemd_runs(), [])

    def test_no_command(self):
        r = subprocess.run(["sh", SCRIPT], env=self.env, capture_output=True, text=True)
        self.assertEqual(r.returncode, 2)
        self.assertIn("scripts/review-cgroup.sh COMMAND [ARG...]", r.stderr)
        self.assertEqual(self.systemd_runs(), [])

    def test_make_test_runs_appreview_so(self):
        with open(os.path.join(ROOT, "Makefile")) as f:
            make = f.read()
        recipe = re.search(r"^test: telephonyd capi .*\n((?:\t.*\n)+)", make, re.M).group(1)
        packages = [line for line in recipe.splitlines() if "$(GO) list ./..." in line]
        self.assertEqual(len(packages), 1, recipe)
        self.assertIn("-e 'github.com/kario-os/kario/appreview'", packages[0])
        self.assertIn("\tKARIO_PREBUILT_REQUIRED=1 sh scripts/review-cgroup.sh $(GO) test -timeout 30m ./appreview\n",
                      recipe)


if __name__ == "__main__":
    unittest.main()
