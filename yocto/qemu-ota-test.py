#!/usr/bin/env python3
"""Test how yocto/qemu-ota.sh runs a boot and judges A's first try, outside
kas-container: its functions boot, timeout_scale and first_try taken out of
the script and run on their own (as qemu-ota-delta-test.py does) with
qemu-boot.sh, which boot runs the machine with, with runqemu on PATH made
up (a machine that works and powers off, goes quiet or never ends) and
timeout too, at a hundredth of its seconds, as the quiet allowed.

boot: a machine that works past the 900 s the script used to give a boot,
writing its disk, runs to its power-off, nothing said; one that goes quiet
(nothing more on its console, nothing written to its disk) is cut off that
long after, one that keeps on past its limit at that limit, each said in
the log as a failure; one that powers off at once ends then, its run with
the arguments, the limit of its boots and the download counted as before.
timeout_scale: --timeout-scale 2 gives A's first try a screen timeout of
600 s and every run twice the quiet and the limit; 0 or a word is refused.
first_try: on a console where A's first try went as it should, only "in
order"; where the boot after an install came up on B (r154), no shell took
the restart or the screen went off before the step ended (a host too slow
for the screen timeout), what failed, each on a line.

The stall test's server (ota-www.py, run here): /.stall<path> silences the
next range alone, /.mute<path> every range of that path for MUTE seconds
(past the kernel's 300 s for a network block device's request, short of the
Shell's retry), other paths answered meanwhile. qemu-ota-stall.sh's muted on
the lines of a run where RAUC ended with its error and the Shell's retry
installed: nothing said; where RAUC died of SIGBUS (1.15.2), where the
proxy ended the silence before the NBD timeout, or no stall line: what
failed, each on a line.

    qemu-ota-test.py
"""
import contextlib
import http.client
import importlib.util
import io
import os
import re
import shutil
import socket
import subprocess
import tempfile
import threading
import time
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPT = os.path.join(HERE, "qemu-ota.sh")
HELPER = os.path.join(HERE, "qemu-boot.sh")
STALL = os.path.join(HERE, "qemu-ota-stall.sh")
# Seconds here for the script's seconds.
SCALE = 100

with open(SCRIPT, encoding="utf-8") as f:
    TEXT = f.read()
with open(STALL, encoding="utf-8") as f:
    STALL_TEXT = f.read()
with open(HELPER, encoding="utf-8") as f:
    LIMITS = re.search(r"^qemu_quiet=(\d+) qemu_cap=(\d+)$", f.read(), re.M)
QUIET, CAP = (int(LIMITS.group(1)), int(LIMITS.group(2))) if LIMITS else (600, 3600)
TRIAL_BOOT = re.search(r"^boot noreboot phone\.ota-test=install-trial .*$", TEXT, re.M)


def www():
    """ota-www.py, loaded anew."""
    spec = importlib.util.spec_from_file_location("ota_www", os.path.join(HERE, "ota-www.py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def function(name, text=TEXT, script=SCRIPT):
    """The script's definition of the shell function name."""
    m = re.search(rf"^{name}\(\) {{\n.*?^}}\n", text, re.M | re.S)
    if not m:
        raise AssertionError(f"no function {name} in {script}")
    return m.group(0)


# The machine as bootparams' fake= has it: works (its disk written each
# second for 12 s, then it powers off), quiet (nothing after its first
# line), busy (a console line each second, never ending), else off at once.
RUNQEMU = r"""#!/bin/sh
for a; do case $a in bootparams=*) params=${a#bootparams=} ;; esac; done
printf '%s\n' "$*" > "$FAKE_DIR/args"
echo "[    1.000000] Booting Linux on physical CPU 0x0000000000 [0x411fd070]"
echo "SENT /phone.raucb 1234 0" >> "$FAKE_DIR/ota-www.log"
case " $params " in
*" fake=works "*)
	for i in 1 2 3 4 5 6 7 8 9 10 11 12; do
		sleep 1
		printf x | dd of="$2" bs=1 seek=$i conv=notrunc 2> /dev/null
	done ;;
*" fake=quiet "*) sleep 1000 ;;
*" fake=busy "*) while :; do sleep 1; echo "[    2.000000] still at it"; done ;;
esac
echo "[    3.000000] reboot: Power down"
"""
TIMEOUT = r"""#!/bin/sh
echo "$1" >> "$FAKE_DIR/timeout"
s=$1
shift
exec "$REAL_TIMEOUT" $(((s + %d - 1) / %d)) "$@"
""" % (SCALE, SCALE)


class Boot(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.mkdtemp(prefix="qemu-ota-test-")
        self.addCleanup(shutil.rmtree, self.dir)
        bin = os.path.join(self.dir, "bin")
        os.mkdir(bin)
        for name, text in (("runqemu", RUNQEMU), ("timeout", TIMEOUT)):
            with open(os.path.join(bin, name), "w", encoding="utf-8") as f:
                f.write(text)
            os.chmod(os.path.join(bin, name), 0o755)
        self.env = dict(os.environ, FAKE_DIR=self.dir, REAL_TIMEOUT=shutil.which("timeout"),
                        PATH=bin + os.pathsep + os.environ["PATH"])
        self.disk = os.path.join(self.dir, "ota-disk.rootfs.wic")
        with open(self.disk, "wb") as f:
            f.write(bytes(64))
        open(os.path.join(self.dir, "ota-www.log"), "w").close()

    def boot(self, args, cap=CAP, before=""):
        """boot <args> with the limits at a hundredth (quiet; cap through
        timeout), after the shell lines before; its log and how long it
        took."""
        log = os.path.join(self.dir, "qemu-ota.log")
        sh = (f"set -u\nlog={log} conf={self.dir}/qemuboot.conf disk={self.disk} size=5000\n"
              f". {HELPER}\nqemu_quiet={QUIET // SCALE} qemu_cap={cap}\n" + before
              + function("boot").replace("/work/build/", self.dir + "/") + f"boot {args}\n")
        began = time.monotonic()
        r = subprocess.run(["sh", "-c", sh], env=self.env, capture_output=True, text=True, timeout=120)
        took = time.monotonic() - began
        self.assertEqual(r.stderr, "")
        with open(log, encoding="utf-8") as f:
            return f.read(), took

    def test_a_machine_working_past_the_old_limit_runs_to_its_end(self):
        log, took = self.boot("phone.ota-test=install fake=works")
        self.assertIn("reboot: Power down", log)
        self.assertNotIn("FAIL", log)
        self.assertIn("PHONE-OTA: downloaded 1234 of 5000 bytes of the bundle\n", log)
        self.assertGreater(took, 900 / SCALE)

    def test_a_quiet_machine_is_cut_off_and_said(self):
        log, took = self.boot("phone.ota-test=install fake=quiet")
        self.assertNotIn("reboot: Power down", log)
        self.assertRegex(log, r'\nPHONE-OTA: FAIL: the run of "phone.ota-test=install fake=quiet" cut off [0-9]+ s '
                              rf"after it started: nothing on its console and nothing written to its disk for "
                              rf"{QUIET // SCALE} s\n")
        self.assertLess(took, 30)

    def test_a_machine_past_its_limit_is_cut_off_and_said(self):
        log, took = self.boot("phone.ota-test=install fake=busy", cap=1000)
        self.assertIn("still at it", log)
        self.assertNotIn("reboot: Power down", log)
        self.assertRegex(log, r'\nPHONE-OTA: FAIL: the run of "phone.ota-test=install fake=busy" cut off [0-9]+ s '
                              r"after it started: still running after its limit of 1000 s\n")

    def test_a_machine_off_at_once(self):
        log, took = self.boot("novga 3x noreboot phone.ota-test=install-trial phone.gui=1")
        self.assertNotIn("FAIL", log)
        self.assertTrue(log.startswith("=== boot: novga phone.ota-test=install-trial phone.gui=1\n"), log)
        self.assertIn("PHONE-OTA: downloaded 1234 of 5000 bytes of the bundle\n", log)
        with open(os.path.join(self.dir, "args"), encoding="utf-8") as f:
            self.assertEqual(f.read(), f"{self.dir}/qemuboot.conf {self.disk} nographic novga slirp "
                                       "qemuparams=-no-reboot bootparams=phone.ota-test=install-trial phone.gui=1\n")
        with open(os.path.join(self.dir, "timeout"), encoding="utf-8") as f:
            self.assertEqual(f.read(), f"{3 * CAP}\n")
        self.assertLess(took, 10)

    def test_the_limits(self):
        self.assertEqual((QUIET, CAP), (600, 3600))
        self.assertIsNotNone(LIMITS)

    def test_a_timeout_scale_of_two(self):
        self.assertIsNotNone(TRIAL_BOOT)
        args = TRIAL_BOOT.group(0)[len("boot "):]
        log, took = self.boot(args, before=function("timeout_scale") + "timeout_scale 2\n"
                              + 'echo "limits $screen_off $qemu_quiet $qemu_cap" >> "$log"\n')
        self.assertNotIn("FAIL", log)
        self.assertIn(f"limits 600 {2 * QUIET // SCALE} {2 * CAP}\n", log)
        with open(os.path.join(self.dir, "args"), encoding="utf-8") as f:
            self.assertIn(" systemd.setenv=PHONE_SCREEN_OFF=600\n", f.read())
        with open(os.path.join(self.dir, "timeout"), encoding="utf-8") as f:
            self.assertEqual(f.read(), f"{2 * CAP}\n")

    def test_a_timeout_scale_refused(self):
        for scale in ("0", "two", ""):
            sh = f". {HELPER}\n" + function("timeout_scale") + f"timeout_scale '{scale}'\necho went on\n"
            r = subprocess.run(["sh", "-c", sh], capture_output=True, text=True, timeout=60)
            self.assertEqual((r.returncode, r.stdout), (2, ""), scale)
            self.assertEqual(r.stderr, f"qemu-ota.sh: --timeout-scale takes a whole number from 1, not '{scale}'\n")


# As boot writes them: noreboot and 3x are not kernel parameters.
TRIAL = "=== boot:  phone.ota-test=install-trial phone.gui=1 systemd.mask=phone-telephonyd.service systemd.setenv=PHONE_SCREEN_OFF=300\n"
NEXT = "=== boot: novga phone.ota-test=install-trial phone.gui=1\n"
ROOM = "PHONE-OTA: room: state partition vda1 16384 KiB, 14585 for files, 14519 free, its files 33\n"
HEALTH = 'health=shell=0.6,renderer="phone-paint,0.1.0,-,Apache-2.0",app=com.phone.settings,ready_ms=851 state=whole'
WHY = "system update: slot a on trial did not pass its health check (telephonyd is not running): restarting into its next try once the phone is not in use; slot b is the one to go back to"
# r153's first try of A (its PHONE-OTA lines; the console's around them).
GOOD = (TRIAL + ROOM
        + f"PHONE-OTA: booted=a primary=a good=b tries=2 root=/dev/mapper/root_a:ro {HEALTH}\n"
        + "PHONE-OTA: install on trial refused: Failed marking slot rootfs.1 non-bootable (bad): ...\n"
        + "[  158.200000] ota-healthy: telephonyd is not running\n"
        + f"PHONE-OTA: shell: {WHY};\n"
        + "PHONE-OTA: trial failed: telephonyd is not running; the phone restarts by itself\n"
        + f"PHONE-OTA: the shell took the restart (the screen on since it started): {WHY}\n"
        + "ota-unhealthy: telephonyd is not running; the shell restarts the phone into the next try once it is not in use\n"
        + "phone-shell: screen off (timeout)\n"
        + "phone-shell: system update: restarting into the next try of the slot on trial: the phone is not in use\n"
        + NEXT)
# r154's: the install before it cut off, the boot came up on B.
ON_B = (TRIAL + ROOM
        + f"PHONE-OTA: booted=b primary=b good=b tries=0 root=/dev/mapper/root_b:ro {HEALTH}\n"
        + "PHONE-OTA: shell: system update: installing 0.6 did not finish: the phone restarted meanwhile; still on slot b;\n"
        + NEXT)
# A host too slow for the screen timeout: the screen off before the check
# failed, the shell took the restart with it off and restarted at once.
LATE = (TRIAL + ROOM
        + f"PHONE-OTA: booted=a primary=a good=b tries=2 root=/dev/mapper/root_a:ro {HEALTH}\n"
        + "PHONE-OTA: install on trial refused: Failed marking slot rootfs.1 non-bootable (bad): ...\n"
        + "phone-shell: screen off (timeout)\n"
        + "[  358.200000] ota-healthy: telephonyd is not running\n"
        + f"PHONE-OTA: shell: {WHY};\n"
        + "PHONE-OTA: trial failed: telephonyd is not running; the phone restarts by itself\n"
        + f"PHONE-OTA: the shell took the restart (screen off (timeout)): {WHY}\n"
        + "phone-shell: system update: restarting into the next try of the slot on trial: the phone is not in use\n"
        + NEXT)


class FirstTry(unittest.TestCase):
    def first_try(self, console):
        with tempfile.NamedTemporaryFile("w", encoding="utf-8", suffix=".text") as f:
            f.write(console)
            f.flush()
            sh = (f"set -u\nok=1 scale=1 screen_off=300\nclean=$(cat {f.name})\n" + function("first_try")
                  + "first_try\necho \"ok=$ok\"\n")
            r = subprocess.run(["sh", "-c", sh], capture_output=True, text=True, timeout=60)
        self.assertEqual(r.stderr, "")
        return r.stdout

    def test_as_it_should_go(self):
        self.assertEqual(self.first_try(GOOD), "the shell's restart of A's first try: in order\nok=1\n")

    def test_on_b(self):
        self.assertEqual(self.first_try(ON_B), "A's first try: slots booted: b (a alone expected)\n"
                         "A's first try: not slot a on trial with the shell up (booted=a primary=a good=b tries=2 "
                         f"expected): booted=b primary=b good=b tries=0 root=/dev/mapper/root_b:ro {HEALTH};\n"
                         "A's first try: no failed check for telephonyd: no \"trial failed\" line\n"
                         "the shell's restart of A's first try: not in order: lines 0 0 0 0\nok=0\n")

    def test_no_boot_reported(self):
        self.assertEqual(self.first_try(TRIAL + NEXT), "A's first try: slots booted: none (a alone expected)\n"
                         "A's first try: not slot a on trial with the shell up (booted=a primary=a good=b tries=2 "
                         "expected): no boot reported\n"
                         "A's first try: no failed check for telephonyd: no \"trial failed\" line\n"
                         "the shell's restart of A's first try: not in order: lines 0 0 0 0\nok=0\n")

    def test_no_shell_took_the_restart(self):
        console = GOOD.replace(
            "ota-unhealthy: telephonyd is not running; the shell restarts the phone into the next try once it is not in use\n",
            "ota-unhealthy: telephonyd is not running; no shell took the restart: restarting into the next try\n")
        self.assertEqual(self.first_try(console), "A's first try: ota-unhealthy: telephonyd is not running; no shell "
                         "took the restart: restarting into the next try\n"
                         "the shell's restart of A's first try: not in order: lines 8 0 10 11\nok=0\n")

    def test_the_screen_off_before_the_step_ended(self):
        self.assertEqual(self.first_try(LATE), "A's first try: the screen went off by its timeout (line 5, 300 s after "
                         "the shell started) before the step ended, so the order says nothing; on a busy host run "
                         "again with --timeout-scale 2\n"
                         "the shell's restart of A's first try: not in order: lines 0 0 5 10\nok=0\n")


class Silence(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.mkdtemp(prefix="qemu-ota-test-")
        self.addCleanup(shutil.rmtree, self.dir)
        self.data = bytes(range(256)) * 1024
        for name in ("b.raucb", "c.raucb"):
            with open(os.path.join(self.dir, name), "wb") as f:
                f.write(self.data)
        self.said = io.StringIO()
        quiet = contextlib.ExitStack()
        quiet.enter_context(contextlib.redirect_stdout(io.StringIO()))
        quiet.enter_context(contextlib.redirect_stderr(self.said))
        self.addCleanup(quiet.close)
        self.www = www()
        self.www.MUTE = 3
        self.server = self.www.Server(("127.0.0.1", 0), lambda *a: self.www.ReportHandler(*a, directory=self.dir))
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.addCleanup(self.server.server_close)
        self.addCleanup(self.server.shutdown)

    def get(self, path, first, last, wait=10):
        """The bytes of the range; None for a response that sent nothing
        within wait seconds."""
        c = http.client.HTTPConnection("127.0.0.1", self.server.server_address[1], timeout=wait)
        try:
            c.request("GET", path, headers={"Range": f"bytes={first}-{last}"})
            r = c.getresponse()
            self.assertEqual(r.status, 206)
            return r.read()
        except socket.timeout:
            return None
        finally:
            c.close()

    def ask(self, how, path):
        c = http.client.HTTPConnection("127.0.0.1", self.server.server_address[1], timeout=10)
        try:
            c.request("GET", f"/.{how}{path}")
            self.assertEqual(c.getresponse().status, 204)
        finally:
            c.close()

    def test_a_stall_silences_the_next_range_alone(self):
        self.ask("stall", "/b.raucb")
        self.assertIsNone(self.get("/b.raucb", 0, 65535, wait=1))
        self.assertIn("STALL /b.raucb after 0 bytes of the range from 0", self.said.getvalue())
        self.assertEqual(self.get("/b.raucb", 0, 65535), self.data[:65536])

    def test_a_mute_silences_every_range_of_its_path_for_its_seconds(self):
        self.assertEqual(self.get("/b.raucb", 0, 65535), self.data[:65536])
        self.ask("mute", "/b.raucb")
        began = time.monotonic()
        self.assertIsNone(self.get("/b.raucb", 65536, 131071, wait=0.5))
        self.assertIsNone(self.get("/b.raucb", 65536, 131071, wait=0.5))
        self.assertIsNone(self.get("/b.raucb", 0, 0, wait=0.5))
        self.assertEqual(self.get("/c.raucb", 0, 65535), self.data[:65536])
        said = self.said.getvalue()
        self.assertEqual(said.count("MUTE /b.raucb after 0 bytes of the range from 65536"), 2, said)
        self.assertIn("MUTE /b.raucb after 0 bytes of the range from 0", said)
        self.assertNotIn("/c.raucb after", said)
        time.sleep(max(0, began + 3.3 - time.monotonic()))
        self.assertEqual(self.get("/b.raucb", 65536, 131071), self.data[65536:131072])

    def test_the_mute_outlasts_the_nbd_timeout_not_the_shell_s_retry(self):
        # RAUC's request timeout for its network block device; the Shell's
        # question to the server, then its first retry.
        mute = www().MUTE
        self.assertLess(300, mute)
        self.assertLess(mute, 300 + 15 + 30)


IO_ERROR = ('{"type":"s","data":"idle"} {"type":"s","data":"Installation error: Failed updating slot rootfs.1: '
            'Failed to copy data: Error reading from file: Input/output error"} '
            '{"type":"(isi)","data":[100,"Installing failed.",1]} ')
RETRY = ("system update: the download of http://127.0.0.1:41005/phone.raucb stopped (Installing failed. | "
         "The download stopped: the update server does not give the bundle (timeout)); trying again at 12:05:52")
SILENT = "PHONE-OTA: silent (mute) after 2112 KB of the bundle, at 12:00:00\n"
# The patched RAUC: its error at the NBD timeout, the Shell's retry installed.
PATCHED = (SILENT
           + "PHONE-OTA: stall mute: the proxy ended a download 60 s after the silence; RAUC asked again 61 s after the "
           "silence (5 requests failed); the kernel's NBD timeout: 301; the shell's retry: " + RETRY
           + "; the shell's failure: none; installed 418 s after the silence\n"
           + "PHONE-OTA: stall mute: RAUC's error over D-Bus: 302 s after the silence: " + IO_ERROR + "\n"
           + "PHONE-OTA: stall mute: RAUC's hash index: Continuing after adaptive mode error: Failed to read hash index "
           "/run/rauc/mnt/bundle/rootfs.img.block-hash-index: Input/output error;\n"
           + "PHONE-OTA: stall mute: rauc.service: [   92.183316] qemuarm64 systemd[1]: Started rauc.service - Rauc "
           "Update Service.;\n")
DUMPED = ("[  393.501776] qemuarm64 systemd[1]: rauc.service: Main process exited, code=dumped, status=7/BUS;"
          "[  393.517402] qemuarm64 systemd[1]: rauc.service: Failed with result 'core-dump'.;")
# RAUC 1.15.2: SIGBUS at the NBD timeout, no error; the Shell's retry installed.
OLD = (PATCHED.replace("302 s after the silence: " + IO_ERROR, "none")
       .replace("Continuing after adaptive mode error: Failed to read hash index "
                "/run/rauc/mnt/bundle/rootfs.img.block-hash-index: Input/output error;", "")
       .replace("rauc.service: [", "rauc.service: " + DUMPED + "["))
# The proxy ended the silence before the kernel's NBD timeout.
SAVED = (SILENT
         + "PHONE-OTA: stall mute: the proxy ended a download 60 s after the silence; RAUC asked again 61 s after the "
         "silence (1 requests failed); the kernel's NBD timeout: none; the shell's retry: none; the shell's failure: "
         "none; installed 82 s after the silence\n"
         + "PHONE-OTA: stall mute: RAUC's error over D-Bus: none\n"
         + "PHONE-OTA: stall mute: rauc.service: [   92.183316] qemuarm64 systemd[1]: Started rauc.service.;\n")


class Muted(unittest.TestCase):
    def muted(self, out):
        with tempfile.NamedTemporaryFile("w", encoding="utf-8", suffix=".text") as f:
            f.write(out)
            f.flush()
            sh = f"set -u\nok=1\nout=$(cat {f.name})\n" + function("muted", STALL_TEXT, STALL) + "muted\necho \"ok=$ok\"\n"
            r = subprocess.run(["sh", "-c", sh], capture_output=True, text=True, timeout=60)
        self.assertEqual(r.stderr, "")
        return r.stdout

    def test_rauc_s_error_and_the_shell_s_retry(self):
        self.assertEqual(self.muted(PATCHED), "ok=1\n")

    def test_rauc_killed_by_sigbus(self):
        self.assertEqual(self.muted(OLD), "stall mute: no error of RAUC's over D-Bus: none\n"
                         f"stall mute: rauc.service killed: {DUMPED}[   92.183316] qemuarm64 systemd[1]: Started "
                         "rauc.service - Rauc Update Service.;\nok=0\n")

    def test_no_nbd_timeout(self):
        self.assertEqual(self.muted(SAVED), "stall mute: the kernel's NBD timeout: none\n"
                         "stall mute: no error of RAUC's over D-Bus: none\n"
                         "stall mute: the shell's retry: none\nok=0\n")

    def test_not_installed(self):
        out = PATCHED.replace("the shell's failure: none; installed 418 s",
                              "the shell's failure: 331; not installed (FAIL: line 9: wait timed out) 900 s")
        self.assertEqual(self.muted(out), "stall mute: the shell's failure: 331 s after the silence\n"
                         "stall mute: not installed within 600 s of the silence: not installed (FAIL: line 9: wait "
                         "timed out) 900 s after the silence\nok=0\n")

    def test_no_stall_line(self):
        self.assertEqual(self.muted("PHONE-OTA: FAIL: the download never went silent: 12 KB of the bundle, installed\n"),
                         "stall mute: no stall line\nok=0\n")


if __name__ == "__main__":
    unittest.main()
