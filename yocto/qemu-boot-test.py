#!/usr/bin/env python3
"""Test the run of runqemu the QEMU harnesses share (yocto/qemu-boot.sh),
in each harness that boots with it, outside kas-container: the script's
boot function (and those it calls) taken out of it and run on its own with
runqemu on PATH made up, timeout too at a hundredth of its seconds, as the
quiet allowed, and ssh and what drives the machine (qemu-rescue.py,
qemu-buttons.py, qemu-datalocked.py) made up as well. All runs go at once.

Each of qemu-ota-delta.sh, qemu-ota-cut.sh, qemu-cloud.sh, qemu-fwparts.sh,
qemu-rescue.sh, qemu-statepart.sh, qemu-charger.sh, qemu-fulldata.sh,
qemu-wiperepair.sh, qemu-statecut.sh, qemu-shellwatchdog.sh,
qemu-ota-stall.sh, qemu-teepin.sh (its selftest boot and its rescue boot),
qemu-lastboot.sh, qemu-factory.sh, qemu-super.sh, qemu-datalocked.sh,
qemu-stoptimeout.sh, qemu-servicepaths.sh, qemu-bench.sh,
qemu-rescueerase.sh, qemu-cryptmove.sh and qemu-userdata.sh (a boot whose
disk is kept and one on a snapshot): a machine that works past the fixed
limit the script used to give it (900 s for the first seven; writing its
disk, or for a snapshot its console) runs to its power-off, the script's
ends of it as before and no failure; one that goes quiet is cut off and
said as a failure in the script's own format, naming the run. Bench's
machine is quiet longer than qemu-boot.sh allows and still runs to its
end, under the quiet of its own. qemu-ota.sh's own is qemu-ota-test.py.

qemu-boot.sh: no harness here starts QEMU but through it; its limits, no
cap shorter than a harness's old limit, a quiet of a harness's own with
its reason; a run the script ends itself is no cut-off; console lines
alone keep a run with a disk going; the console's input, QEMU's own
command line and a run of several boots.

    qemu-boot-test.py
"""
import collections
import os
import re
import shutil
import subprocess
import tempfile
import unittest
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))
HELPER = os.path.join(HERE, "qemu-boot.sh")
# Seconds here for the script's seconds.
SCALE = 100
# Real seconds the made-up machine works before its power-off, at least:
# past the scripts' old limit of 900 s at that scale.
WORKS = 12

with open(HELPER, encoding="utf-8") as f:
    LIMITS = re.search(r"^qemu_quiet=(\d+) qemu_cap=(\d+)$", f.read(), re.M)
QUIET, CAP = (int(LIMITS.group(1)), int(LIMITS.group(2))) if LIMITS else (600, 3600)
# Each harness's fixed limit before it booted through qemu-boot.sh, the
# longest of its boots'.
OLD = {"qemu-ota-delta.sh": 900, "qemu-ota-cut.sh": 900, "qemu-cloud.sh": 900, "qemu-fwparts.sh": 900,
       "qemu-rescue.sh": 900, "qemu-statepart.sh": 900, "qemu-charger.sh": 900, "qemu-fulldata.sh": 1500,
       "qemu-wiperepair.sh": 1200, "qemu-statecut.sh": 1800, "qemu-shellwatchdog.sh": 1140,
       "qemu-ota-stall.sh": 1800, "qemu-teepin.sh": 1800, "qemu-lastboot.sh": 1800, "qemu-factory.sh": 1800,
       "qemu-super.sh": 1800, "qemu-datalocked.sh": 1800, "qemu-stoptimeout.sh": 540,
       "qemu-servicepaths.sh": 3000, "qemu-bench.sh": 3000, "qemu-rescueerase.sh": 1200,
       "qemu-cryptmove.sh": 3000, "qemu-userdata.sh": 1800}
HARNESSES = ("qemu-ota.sh", "qemu-setupwizard.sh") + tuple(OLD)


def read(script):
    with open(os.path.join(HERE, script), encoding="utf-8") as f:
        return f.read()


def functions(script, names):
    """The script's definitions of the shell functions names."""
    text = read(script)
    found = []
    for name in names:
        m = (re.search(rf"^{name}\(\) {{\n.*?^}}\n", text, re.M | re.S)
             or re.search(rf"^{name}\(\) {{ [^\n]*}}\n", text, re.M))
        if not m:
            raise AssertionError(f"no function {name} in {script}")
        found.append(m.group(0))
    return "".join(found)


def own_quiet(script):
    """The quiet the script sets for itself, else qemu-boot.sh's."""
    m = re.search(r"^qemu_quiet=(\d+)$", read(script), re.M)
    return int(m.group(1)) if m else QUIET


def works(script):
    """Real seconds the made-up machine of a script works: past its old
    limit at this scale."""
    return max(WORKS, -(-OLD[script] // SCALE) + 1)


def console_file(name, lines):
    """A file handed over the console as console-file does (qemu-console.py)."""
    data = "".join(t + "\n" for t in lines).encode()
    return "\n".join([f"PHONE-FILE {name} {n} {zlib.adler32(t.encode()):08x} {t}" for n, t in enumerate(lines, 1)]
                     + [f"PHONE-FILE-END {name} {len(lines)} {zlib.adler32(data):08x}"])


# The machine as FAKE has it: disk (its disk, FAKE_DISK, written each second
# until FAKE_WORKS s, then it powers off), console (a console line each
# second as long), quiet (nothing after its first lines), else off at once;
# with FAKE_GAP, the first FAKE_GAP s of disk or console without either;
# with FAKE_READ, a line of its console's input echoed.
RUNQEMU = r"""#!/bin/sh
printf '%s\n' "$*" > "$FAKE_DIR/args"
echo "[    1.000000] Booting Linux on physical CPU 0x0000000000 [0x411fd070]"
[ -z "${FAKE_SAY:-}" ] || echo "$FAKE_SAY"
[ -z "${FAKE_WWW:-}" ] || echo "SENT /phone.raucb 1234 0" >> "$FAKE_WWW"
[ -z "${FAKE_READ:-}" ] || { read -r line; echo "read: $line"; }
case $FAKE in
disk | console)
	i=0
	[ -z "${FAKE_GAP:-}" ] || { sleep "$FAKE_GAP"; i=$FAKE_GAP; }
	while [ $i -lt "$FAKE_WORKS" ]; do
		sleep 1
		i=$((i + 1))
		if [ $FAKE = disk ]; then
			printf x | dd of="$FAKE_DISK" bs=1 seek=$i conv=notrunc 2> /dev/null
		else
			echo "[    2.000000] still at it ($i)"
		fi
	done ;;
quiet) sleep 1000 ;;
esac
echo "[    3.000000] reboot: Power down"
"""
TIMEOUT = r"""#!/bin/sh
echo "$1" >> "$FAKE_DIR/timeout"
s=$1
shift
exec "$REAL_TIMEOUT" $(((s + %d - 1) / %d)) "$@"
""" % (SCALE, SCALE)
# The system logged in to: what qemu-fwparts.sh asks it.
SSH = """#!/bin/sh
echo ssh-42
echo path=/run/phone-firmware/lib
"""
# qemu-rescue.py, qemu-buttons.py and qemu-datalocked.py: as long as the
# run's process (their first argument of digits alone) lives.
DRIVER = """import os
import sys
import time

pid = next(int(a) for a in sys.argv[1:] if a.isdigit())
while True:
    try:
        os.kill(pid, 0)
    except OSError:
        break
    time.sleep(0.2)
print("the machine ended")
"""


def cut_off(name, disk=True, quiet=QUIET):
    """The pattern of qemu-boot.sh's $qemu_cut for a quiet run of name."""
    return (rf'the run of "{re.escape(name)}" cut off [0-9]+ s after it started: nothing on its console'
            + (" and nothing written to its disk" if disk else "") + f" for {quiet // SCALE} s")


class Run:
    """One run of shell lines in a directory of their own ($D), with the
    made-up programs; started at once, its output read by result."""

    def __init__(self, fake, lines, say="", www=False, works=WORKS, gap=0, read=False):
        self.dir = tempfile.mkdtemp(prefix="qemu-boot-test-")
        bin, here = os.path.join(self.dir, "bin"), os.path.join(self.dir, "here")
        os.mkdir(bin)
        os.mkdir(here)
        for path, text in ((os.path.join(bin, "runqemu"), RUNQEMU), (os.path.join(bin, "timeout"), TIMEOUT),
                           (os.path.join(bin, "ssh"), SSH), (os.path.join(here, "qemu-rescue.py"), DRIVER),
                           (os.path.join(here, "qemu-buttons.py"), DRIVER),
                           (os.path.join(here, "qemu-datalocked.py"), DRIVER)):
            with open(path, "w", encoding="utf-8") as f:
                f.write(text)
            os.chmod(path, 0o755)
        for name in ("qemu-boot.sh", "qemu-console.py"):
            os.symlink(os.path.join(HERE, name), os.path.join(here, name))
        self.disk = os.path.join(self.dir, "disk.rootfs.wic")
        with open(self.disk, "wb") as f:
            f.write(bytes(64))
        env = dict(os.environ, FAKE=fake, FAKE_DIR=self.dir, FAKE_DISK=self.disk, FAKE_SAY=say,
                   FAKE_WWW=os.path.join(self.dir, "www.log") if www else "", FAKE_WORKS=str(works),
                   FAKE_GAP=str(gap) if gap else "", FAKE_READ="1" if read else "",
                   REAL_TIMEOUT=shutil.which("timeout"), PATH=bin + os.pathsep + os.environ["PATH"])
        sh = (f"set -u\nD={self.dir}\nconf=$D/qemuboot.conf disk=$D/disk.rootfs.wic\n. {HELPER}\n"
              f"qemu_quiet={QUIET // SCALE}\nt0=$(date +%s)\n{lines}"
              'echo "took $(($(date +%s) - t0))"\n')
        self.proc = subprocess.Popen(["sh", "-c", sh], env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                     text=True)
        self.out = None

    def result(self):
        """Its output (without the last line), stderr and seconds taken."""
        if self.out is None:
            self.out, self.err = self.proc.communicate(timeout=120)
        m = re.search(r"took (\d+)\n\Z", self.out)
        return (self.out[:m.start()] if m else self.out), self.err, int(m.group(1)) if m else -1

    def file(self, name):
        with open(os.path.join(self.dir, name), encoding="utf-8", errors="replace") as f:
            return f.read()


# Each harness: its script, the functions its boot needs, the shell lines
# before them (its variables) and the boot after them, as the script runs
# it; what its working machine does (disk, or console for a snapshot), what
# it says first and whether it downloads.
Harness = collections.namedtuple("Harness", "script names before call fake say www", defaults=("disk", "", False))
SELFTEST_PASSED = console_file("results.txt", ["PHONE-SELFTEST-RESULT: PASS (1/1 cases)"])
RESCUE_SCREENS = "\n".join(["phone-rescue: screen main: chose wipe", "phone-rescue: screen wipe: chose wipe",
                            "phone-rescue: screen busy wiping: emptying", "phone-rescue: screen message wiped, selected ok",
                            "phone-rescue: screen busy reboot: restarting",
                            "phone-initramfs: rescue mode: factory reset done"])
BENCH_REPORT = console_file("bench-report.txt", ["PHONE-BENCH-BEGIN", "PHONE-BENCH-END", "PHONE-BENCH-RESULT: PASS"])
USERDATA = ("log=$D/userdata.log w=$D kernel=$D/Image abdisk=$D/ab.rootfs.wic only=abc selftest=yes stop_at= "
            "abl=androidboot.mode=normal input=/dev/null here=$D/here failed=0 ")
HARNESS = {
    "delta": Harness("qemu-ota-delta.sh", ("boot", "console_checks"),
                     'log=$D/qemu-ota-delta.log wwwlog=$D/www.log here=$D/here\n: > "$wwwlog"\n',
                     'boot i1 phone.ota-test=install\nok=1\nconsole_checks\necho "ok=$ok"\n', www=True),
    "cut": Harness("qemu-ota-cut.sh", ("boot",), 'log=$D/qemu-ota-cut.log size=5000\n: > "$D/www.log"\n',
                   "boot phone.ota-test=install-cut\n", www=True),
    "cloud": Harness("qemu-cloud.sh", ("boot",), 'log=$D/qemu.log cloud=$D\necho staff-1234 > "$cloud/staff-token"\n',
                     "boot\n"),
    "fwparts": Harness("qemu-fwparts.sh", ("result", "seen", "login", "boot"),
                       "log=$D/fwparts.log w=$D name=fwparts kernel=$D/Image abl=androidboot.slot_suffix=_b "
                       "tries=0 failed=0\n", 'boot\necho "failed=$failed"\n', say="Listening on dropbear.socket"),
    "rescue": Harness("qemu-rescue.sh", ("result", "boot"),
                      "log=$D/rescue.log w=$D stick=$D/stick.img extra= here=$D/here failed=0\n",
                      'boot r1 novga enter\necho "rc=$?"\n'),
    "statepart": Harness("qemu-statepart.sh", ("result", "boot"),
                         "log=$D/statepart.log w=$D reboot=-no-reboot up='Mark the running' here=$D/here failed=0\n",
                         'boot "$disk" s1 enter\necho "rc=$?"\n'),
    "charger": Harness("qemu-charger.sh", ("result", "boot"),
                       "log=$D/charger.log w=$D rootfs=$D/rootfs.ext4 here=$D/here failed=0\n",
                       'boot c1 plug ""\necho "failed=$failed"\n', fake="console"),
    "fulldata": Harness("qemu-fulldata.sh", ("result", "boot"), "log=$D/fulldata.log w=$D here=$D/here failed=0\n",
                        'boot fill\necho "failed=$failed"\n'),
    "wiperepair": Harness("qemu-wiperepair.sh", ("result", "boot"),
                          "log=$D/wiperepair.log w=$D up='Mark the running' here=$D/here failed=0\n",
                          'boot "$disk" s1 enter\necho "rc=$?"\n'),
    "statecut": Harness("qemu-statecut.sh", ("result", "boot"),
                        "log=$D/statecut.log w=$D rootfs=$D/rootfs.ext4 here=$D/here failed=0\n",
                        'boot\necho "failed=$failed"\n', fake="console"),
    "shellwatchdog": Harness("qemu-shellwatchdog.sh", ("result", "boot"),
                             "log=$D/shellwatchdog.log w=$D rootfs=$D/rootfs.ext4 here=$D/here failed=0\n",
                             'boot\necho "failed=$failed"\n', fake="console"),
    "ota-stall": Harness("qemu-ota-stall.sh", ("boot",),
                         'log=$D/qemu-ota-stall.log wwwlog=$D/www.log size=5000\n: > "$wwwlog"\n',
                         "boot phone.ota-test=stall\n", www=True),
    "teepin": Harness("qemu-teepin.sh", ("hex", "text", "result", "boot"),
                      "log=$D/teepin.log w=$D machine=qemuarm64 here=$D/here failed=0\n",
                      'boot "$disk" t1 abc\necho "rc=$?"\n', say=SELFTEST_PASSED),
    "teepin-rescue": Harness("qemu-teepin.sh", ("result", "rescue"),
                             "log=$D/teepin.log w=$D machine=qemuarm64 here=$D/here failed=0\n",
                             'rescue "$disk" e1\necho "rc=$?"\n', say=RESCUE_SCREENS),
    "lastboot": Harness("qemu-lastboot.sh", ("result", "boot"),
                        "log=$D/lastboot.log w=$D rootfs=$D/rootfs.ext4 here=$D/here failed=0\n",
                        'boot\necho "failed=$failed"\n', fake="console"),
    "factory": Harness("qemu-factory.sh", ("result", "boot"), "log=$D/factory.log w=$D rootfs=$disk here=$D/here failed=0\n",
                       'boot f1 selftest\necho "failed=$failed"\n'),
    "super": Harness("qemu-super.sh", ("boot",),
                     "log=$D/super.log w=$D kernel=$D/Image only=abc debugfs=true here=$D/here failed=0\n"
                     "echo 'state: partition 3, byte 0, 16 bytes' > \"$w/disk.txt\"\n",
                     'boot a\necho "failed=$failed"\n', fake="console"),
    "datalocked": Harness("qemu-datalocked.sh", ("boot",), "log=$D/datalocked.log w=$D rootfs=$disk here=$D/here failed=0\n",
                          'boot shell\necho "failed=$failed"\n'),
    "stoptimeout": Harness("qemu-stoptimeout.sh", ("stops", "result", "boot"),
                           "log=$D/stoptimeout.log w=$D rootfs=$D/rootfs.ext4 here=$D/here failed=0\n",
                           'boot plain\necho "failed=$failed"\n', fake="console"),
    "servicepaths": Harness("qemu-servicepaths.sh", ("result", "boot"),
                            "log=$D/servicepaths.log w=$D c=$D/console.log rootfs=$D/rootfs.ext4 here=$D/here failed=0\n",
                            'boot\necho "code=$code failed=$failed"\n', fake="console"),
    "bench": Harness("qemu-bench.sh", ("boot",), "log=$D/qemu-bench.log here=$D/here\n", 'boot\necho "rc=$?"\n',
                     fake="console", say=BENCH_REPORT),
    "rescueerase": Harness("qemu-rescueerase.sh", ("result", "boot"),
                           "log=$D/rescueerase.log w=$D src=$D/src dev=/dev/vda4 up='Mark the running' multi='Reached target' "
                           "here=$D/here failed=0\nmkdir -p \"$src\"\nprintf '%s\\n' runqemu -drive "
                           "\"id=disk0,file=$src/uboot.img,if=none,format=raw\" -drive "
                           "\"if=pflash,format=raw,unit=1,file=$src/pflash1.img\" > \"$src/qemu.args\"\n",
                           'boot "$disk" r1 enter\necho "rc=$?"\n'),
    "cryptmove": Harness("qemu-cryptmove.sh", ("result", "boot"), "log=$D/cryptmove.log w=$D here=$D/here failed=0\n",
                         'boot "$disk" fill "phone.cryptmove-test=fill"\necho "failed=$failed"\n'),
    "userdata": Harness("qemu-userdata.sh", ("start", "finish", "result", "boot"), USERDATA + "snapshot=\n",
                        'boot unclean initramfs "$abl"\necho "rc=$rc failed=$failed"\n'),
    "userdata-snapshot": Harness("qemu-userdata.sh", ("start", "finish", "result", "boot"), USERDATA + "snapshot=snapshot\n",
                                 'boot kernel-alone kernel ""\necho "rc=$rc failed=$failed"\n', fake="console"),
}
RUNS = {}
BROKEN = {}


def start():
    """Every harness's two runs and the helper's own, at once."""
    if RUNS or BROKEN:
        return
    for name, h in HARNESS.items():
        try:
            defs = functions(h.script, h.names).replace("/work/build/ota-cut-www.log", "$D/www.log")
        except AssertionError as e:
            BROKEN[name] = str(e)
            continue
        quiet = own_quiet(h.script)
        before = (f"qemu_quiet={quiet // SCALE}\n" if quiet != QUIET else "") + h.before
        # Bench's machine quiet at first, longer than qemu-boot.sh's quiet.
        gap = QUIET // SCALE + 3 if quiet > QUIET else 0
        for fake in (h.fake, "quiet"):
            RUNS[name, fake] = Run(fake, before + defs + h.call, say=h.say, www=h.www, works=works(h.script), gap=gap)
    RUNS["helper", "console"] = Run("console", 'qemu_boot "a run" "$D/log" "$disk" "$conf" "$disk"\n'
                                    'echo "code=$? cut=$qemu_cut"\n')
    RUNS["helper", "ended"] = Run("console", 'qemu_start "a run" "$D/log" "$disk" "$conf" "$disk"\n'
                                  'sleep 2\nkill $qemu_pid\nqemu_end\necho "code=$? cut=$qemu_cut"\n')
    RUNS["helper", "input"] = Run("off", 'echo typed > "$D/in"\nqemu_boot -i "$D/in" "a run" "$D/log" "" "$conf"\n'
                                  'echo "code=$? cut=$qemu_cut"\n', read=True)
    RUNS["helper", "command"] = Run("off", 'qemu_boot -c "a run" "$D/log" "" echo its own command line\n'
                                    'echo "code=$? cut=$qemu_cut"\n')
    RUNS["helper", "boots"] = Run("off", 'qemu_boot -n 3 "a run" "$D/log" "$disk" "$conf" "$disk"\n'
                                  'echo "code=$? cut=$qemu_cut"\n')


class Harnesses(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        start()

    def run_of(self, name, fake):
        if name in BROKEN:
            self.fail(BROKEN[name])
        run = RUNS[name, fake]
        out, err, took = run.result()
        self.assertEqual(err, "")
        return run, out, took

    def works(self, name):
        run, out, took = self.run_of(name, HARNESS[name].fake)
        self.assertNotIn("FAIL", out)
        self.assertGreaterEqual(took, works(HARNESS[name].script))
        return run, out

    def quiet(self, name):
        run, out, took = self.run_of(name, "quiet")
        self.assertLess(took, 30)
        return run, out

    def test_delta(self):
        run, out = self.works("delta")
        self.assertEqual(out, "ok=1\n")
        log = run.file("qemu-ota-delta.log")
        self.assertTrue(log.startswith("=== boot i1:  phone.ota-test=install\n"), log)
        self.assertIn("reboot: Power down", run.file("qemu-ota-delta.log.text"))
        self.assertNotIn("FAIL", log)
        self.assertEqual(run.file("www.log.i1"), "SENT /phone.raucb 1234 0\n")

    def test_delta_quiet(self):
        run, out = self.quiet("delta")
        self.assertEqual(out, "  FAIL another step failed (above)\nok=0\n")
        line = rf"\nPHONE-OTA: FAIL: {cut_off('i1: phone.ota-test=install')}\n"
        self.assertRegex(run.file("qemu-ota-delta.log"), line)
        self.assertRegex(run.file("qemu-ota-delta.log.text"), line)
        self.assertNotIn("reboot: Power down", run.file("qemu-ota-delta.log"))

    def test_cut(self):
        run, out = self.works("cut")
        log = run.file("qemu-ota-cut.log")
        self.assertIn("reboot: Power down", log)
        self.assertNotIn("FAIL", log)
        self.assertTrue(log.endswith("\nPHONE-OTA: downloaded 1234 of 5000 bytes of the bundle\n"), log)

    def test_cut_quiet(self):
        run, out = self.quiet("cut")
        log = run.file("qemu-ota-cut.log")
        self.assertRegex(log, rf"\nPHONE-OTA: FAIL: {cut_off('phone.ota-test=install-cut')}\n")
        self.assertNotIn("reboot: Power down", log)

    def test_cloud(self):
        run, out = self.works("cloud")
        log = run.file("qemu.log")
        self.assertIn("reboot: Power down", log)
        self.assertNotIn("FAIL", log)
        self.assertIn(" bootparams=phone.cloud-test phone.cloud-staff=staff-1234\n", run.file("args"))

    def test_cloud_quiet(self):
        run, out = self.quiet("cloud")
        log = run.file("qemu.log")
        self.assertRegex(log, rf"\nPHONE-CLOUD: FAIL: {cut_off('phone.cloud-test')}\n")
        self.assertNotIn("staff-1234", log)

    def test_fwparts(self):
        run, out = self.works("fwparts")
        self.assertRegex(out, r"^PHONE-FWPARTS: system: PASS \(slot b's firmware linked, the system started and "
                              r"logged in over SSH \(try 1\)\)\nfailed=0\n$")
        self.assertIn("reboot: Power down", run.file("fwparts.log"))

    def test_fwparts_quiet(self):
        run, out = self.quiet("fwparts")
        self.assertRegex(out, rf"\nPHONE-FWPARTS: run: FAIL \({cut_off('fwparts')}\)\nfailed=1\n$")
        self.assertNotIn("reboot: Power down", run.file("fwparts.log"))

    def test_rescue(self):
        run, out = self.works("rescue")
        self.assertEqual(out, "rc=0\n")
        self.assertIn("the machine ended\n", run.file("rescue.log"))
        self.assertIn("reboot: Power down", run.file("r1/console.log"))

    def test_rescue_quiet(self):
        run, out = self.quiet("rescue")
        self.assertRegex(out, rf"^PHONE-RESCUE-TEST: r1-run: FAIL \({cut_off('r1')}\)\nrc=1\n$")
        self.assertNotIn("reboot: Power down", run.file("r1/console.log"))

    def test_statepart(self):
        run, out = self.works("statepart")
        self.assertEqual(out, "rc=0\n")
        log = run.file("statepart.log")
        self.assertRegex(log, r"^=== boot s1: qemu exited with 0 after [0-9]+ s \nthe machine ended\n")
        self.assertIn("reboot: Power down", log)

    def test_statepart_quiet(self):
        run, out = self.quiet("statepart")
        self.assertRegex(out, rf"^PHONE-STATEPART-TEST: s1-run: FAIL \({cut_off('s1')}\)\nrc=1\n$")
        self.assertNotIn("reboot: Power down", run.file("statepart.log"))

    def test_charger(self):
        run, out = self.works("charger")
        self.assertTrue(out.startswith("booting qemuarm64 in charger mode (c1): "), out)
        self.assertTrue(out.endswith("\nfailed=0\n"), out)
        log = run.file("charger.log")
        self.assertRegex(log, r"^== c1: qemu exited with 0 after [0-9]+ s\nthe machine ended\n")
        self.assertIn("reboot: Power down", log)

    def test_charger_quiet(self):
        run, out = self.quiet("charger")
        self.assertRegex(out, rf"\nPHONE-CHARGER: c1-run: FAIL \({cut_off('c1', disk=False)}\)\nfailed=1\n$")
        self.assertNotIn("reboot: Power down", run.file("charger.log"))

    def test_fulldata(self):
        run, out = self.works("fulldata")
        self.assertEqual(out, f"booting qemuarm64: phone.fulldata-test=fill; console: {run.dir}/fill.log\nfailed=0\n")
        log = run.file("fulldata.log")
        self.assertRegex(log, r"^== fill: qemu exited with 0 after [0-9]+ s\n.*reboot: Power down\n$")
        self.assertNotIn("FAIL", log)

    def test_fulldata_quiet(self):
        run, out = self.quiet("fulldata")
        self.assertTrue(out.endswith("\nfailed=1\n"), out)
        log = run.file("fulldata.log")
        self.assertRegex(log, rf"\nPHONE-FULLDATA-TEST: fill-run: FAIL \({cut_off('fill')}\)\n$")
        self.assertNotIn("reboot: Power down", log)

    def test_wiperepair(self):
        run, out = self.works("wiperepair")
        self.assertEqual(out, "rc=0\n")
        log = run.file("wiperepair.log")
        self.assertRegex(log, r"^=== boot s1: qemu exited with 0 after [0-9]+ s \nthe machine ended\n")
        self.assertIn("reboot: Power down", log)

    def test_wiperepair_quiet(self):
        run, out = self.quiet("wiperepair")
        self.assertRegex(out, rf"^PHONE-WIPEREPAIR-TEST: s1-run: FAIL \({cut_off('s1')}\)\nrc=1\n$")
        self.assertNotIn("reboot: Power down", run.file("wiperepair.log"))

    def test_statecut(self):
        run, out = self.works("statecut")
        self.assertEqual(out, f"booting qemuarm64: phone.statecut-test=1; console: {run.dir}/console.log\nfailed=0\n")
        self.assertRegex(run.file("statecut.log"), r"^== qemu exited with 0 after [0-9]+ s\n.*reboot: Power down\n$")
        self.assertIn(" snapshot bootparams=phone.statecut-test=1 qemuparams=-action reboot=reset\n", run.file("args"))

    def test_statecut_quiet(self):
        run, out = self.quiet("statecut")
        self.assertRegex(out, rf"\nPHONE-STATECUT-TEST: run: FAIL \({cut_off('statecut', disk=False)}\)\nfailed=1\n$")
        self.assertNotIn("reboot: Power down", run.file("statecut.log"))

    def test_shellwatchdog(self):
        run, out = self.works("shellwatchdog")
        self.assertTrue(out.endswith(f"; console: {run.dir}/console.log\nfailed=0\n"), out)
        self.assertRegex(run.file("shellwatchdog.log"), r"^== qemu exited with 0 after [0-9]+ s\n.*reboot: Power down\n$")

    def test_shellwatchdog_quiet(self):
        run, out = self.quiet("shellwatchdog")
        self.assertRegex(out, rf"\nPHONE-SHELLWATCHDOG: run: FAIL \({cut_off('shellwatchdog', disk=False)}\)\nfailed=1\n$")
        self.assertNotIn("reboot: Power down", run.file("shellwatchdog.log"))

    def test_ota_stall(self):
        run, out = self.works("ota-stall")
        log = run.file("qemu-ota-stall.log")
        self.assertTrue(log.startswith("=== boot: phone.ota-test=stall\n"), log)
        self.assertIn("reboot: Power down", log)
        self.assertNotIn("FAIL", log)
        self.assertTrue(log.endswith("\nPHONE-OTA: downloaded 1234 of 5000 bytes of the bundle\n"), log)

    def test_ota_stall_quiet(self):
        run, out = self.quiet("ota-stall")
        log = run.file("qemu-ota-stall.log")
        self.assertRegex(log, rf"\nPHONE-OTA: FAIL: {cut_off('phone.ota-test=stall')}\n"
                              r"PHONE-OTA: downloaded 1234 of 5000 bytes of the bundle\n$")
        self.assertNotIn("reboot: Power down", log)

    def test_teepin(self):
        run, out = self.works("teepin")
        self.assertRegex(out, r"^=== boot t1 \(qemuarm64\)\nqemu exited with 0 after [0-9]+ s\n"
                              r"PHONE-SELFTEST-RESULT: PASS \(1/1 cases\)\nrc=0\n$")
        self.assertIn("reboot: Power down", run.file("t1/console.log"))

    def test_teepin_quiet(self):
        run, out = self.quiet("teepin")
        self.assertRegex(out, rf"\nPHONE-TEEPIN-TEST: t1-run: FAIL \({cut_off('t1')}\)\nrc=1\n$")
        self.assertNotIn("reboot: Power down", run.file("t1/console.log"))

    def test_teepin_rescue(self):
        run, out = self.works("teepin-rescue")
        self.assertRegex(out, r"^=== boot e1 \(qemuarm64\): rescue mode\nqemu exited with 0 after [0-9]+ s \n"
                              r"the machine ended\n")
        self.assertIn("\nthe screens: main: chose wipe;wipe: chose wipe;busy wiping;message wiped;busy reboot;\nrc=0\n", out)
        self.assertIn("reboot: Power down", run.file("e1/console.log"))

    def test_teepin_rescue_quiet(self):
        run, out = self.quiet("teepin-rescue")
        self.assertRegex(out, rf"\nPHONE-TEEPIN-TEST: e1-run: FAIL \({cut_off('e1')}\)\nrc=1\n$")
        self.assertNotIn("reboot: Power down", run.file("e1/console.log"))

    def test_lastboot(self):
        run, out = self.works("lastboot")
        self.assertTrue(out.endswith(f"; console: {run.dir}/console.log\nfailed=0\n"), out)
        self.assertRegex(run.file("lastboot.log"), r"^== qemu exited with 0 after [0-9]+ s\n.*reboot: Power down\n$")
        self.assertIn(" qemuparams=-action reboot=reset -device i6300esb\n", run.file("args"))

    def test_lastboot_quiet(self):
        run, out = self.quiet("lastboot")
        self.assertRegex(out, rf"\nPHONE-LASTBOOT: run: FAIL \({cut_off('lastboot', disk=False)}\)\nfailed=1\n$")
        self.assertNotIn("reboot: Power down", run.file("lastboot.log"))

    def test_factory(self):
        run, out = self.works("factory")
        self.assertTrue(out.startswith("booting qemuarm64 in factory mode (f1): kario.factory=1 kario.factory-test=selftest "),
                        out)
        self.assertTrue(out.endswith("\nfailed=0\n"), out)
        self.assertRegex(run.file("factory.log"), r"^== f1: qemu exited with 0 after [0-9]+ s\n.*reboot: Power down\n$")

    def test_factory_quiet(self):
        run, out = self.quiet("factory")
        self.assertRegex(out, rf"\nPHONE-FACTORY: f1-run: FAIL \({cut_off('f1')}\)\nfailed=1\n$")
        self.assertNotIn("reboot: Power down", run.file("factory.log"))

    def test_super(self):
        run, out = self.works("super")
        self.assertEqual(out, f"{run.dir}/a.log: 0 files kept in {run.dir}/a\nfailed=0\n")
        self.assertIn("reboot: Power down", run.file("super.log"))
        self.assertIn(" bootparams=phone.selftest=1 phone.selftest-only=abc\n", run.file("args"))

    def test_super_quiet(self):
        run, out = self.quiet("super")
        self.assertRegex(out, rf"\nPHONE-SUPER: slot a run: FAIL \({cut_off('slot a', disk=False)}\)\nfailed=1\n$")
        self.assertNotIn("reboot: Power down", run.file("super.log"))

    def test_datalocked(self):
        run, out = self.works("datalocked")
        self.assertEqual(out, "the machine ended\nfailed=0\n")
        self.assertIn("reboot: Power down", run.file("shell/console.log"))
        self.assertFalse(os.path.exists(os.path.join(run.dir, "shell/console.in")))

    def test_datalocked_quiet(self):
        run, out = self.quiet("datalocked")
        self.assertRegex(out, rf"^the machine ended\nPHONE-DATALOCKED: shell-run: FAIL \({cut_off('shell')}\)\nfailed=1\n$")
        self.assertNotIn("reboot: Power down", run.file("shell/console.log"))

    def test_stoptimeout(self):
        run, out = self.works("stoptimeout")
        self.assertTrue(out.endswith(f"; console: {run.dir}/console-plain.log\nfailed=0\n"), out)
        self.assertRegex(run.file("stoptimeout.log"), r"^== plain: qemu exited with 0 after [0-9]+ s\n.*reboot: Power down\n")

    def test_stoptimeout_quiet(self):
        run, out = self.quiet("stoptimeout")
        self.assertRegex(out, rf"\nPHONE-STOPTIMEOUT: plain run: FAIL \({cut_off('plain', disk=False)}\)\nfailed=1\n$")
        self.assertNotIn("reboot: Power down", run.file("stoptimeout.log"))

    def test_servicepaths(self):
        run, out = self.works("servicepaths")
        self.assertTrue(out.endswith(f"; console: {run.dir}/console.log\ncode=0 failed=0\n"), out)
        self.assertIn("reboot: Power down", run.file("console.log"))

    def test_servicepaths_quiet(self):
        run, out = self.quiet("servicepaths")
        self.assertRegex(out, rf"\nPHONE-SERVICEPATHS: run: FAIL \({cut_off('servicepaths', disk=False)}\)\n"
                              r"code=[0-9]+ failed=1\n$")
        self.assertNotIn("reboot: Power down", run.file("console.log"))

    def test_bench(self):
        run, out = self.works("bench")
        self.assertEqual(out, f"booting qemuarm64 for the semantic-vs-web benchmark; log: {run.dir}/qemu-bench.log\n"
                              "qemu exited with 0\nPHONE-BENCH-BEGIN\nPHONE-BENCH-END\nPHONE-BENCH-RESULT: PASS\nrc=0\n")

    def test_bench_quiet(self):
        run, out = self.quiet("bench")
        self.assertRegex(out, rf"\nPHONE-BENCH-FAIL: run: {cut_off('bench', disk=False, quiet=own_quiet('qemu-bench.sh'))}\n"
                              r"rc=1\n$")
        self.assertNotIn("reboot: Power down", run.file("qemu-bench.log"))

    def test_rescueerase(self):
        run, out = self.works("rescueerase")
        self.assertEqual(out, "rc=0\n")
        self.assertRegex(run.file("rescueerase.log"), r"^=== boot r1: qemu exited with 0 after [0-9]+ s \nthe machine ended\n")
        self.assertIn("reboot: Power down", run.file("r1/console.log"))
        args = run.file("args")
        self.assertIn(f"-drive id=disk0,file={run.disk},if=none,format=raw -drive if=pflash,format=raw,unit=1,"
                      f"file={run.disk}.flash -qmp unix:{run.dir}/r1/qmp.sock,server,nowait ", args)

    def test_rescueerase_quiet(self):
        run, out = self.quiet("rescueerase")
        self.assertRegex(out, rf"^PHONE-RESCUEERASE-TEST: r1-run: FAIL \({cut_off('r1')}\)\nrc=1\n$")
        self.assertNotIn("reboot: Power down", run.file("r1/console.log"))

    def test_cryptmove(self):
        run, out = self.works("cryptmove")
        self.assertEqual(out, f"booting qemuarm64: phone.cryptmove-test=fill; console: {run.dir}/fill.log\nfailed=0\n")
        log = run.file("cryptmove.log")
        self.assertRegex(log, r"^== fill: qemu exited with 0 after [0-9]+ s\n.*reboot: Power down\n$")
        self.assertNotIn("FAIL", log)

    def test_cryptmove_quiet(self):
        run, out = self.quiet("cryptmove")
        self.assertTrue(out.endswith("\nfailed=1\n"), out)
        self.assertRegex(run.file("cryptmove.log"), rf"\nPHONE-CRYPTMOVE-TEST: fill-run: FAIL \({cut_off('fill')}\)\n$")

    def test_userdata(self):
        run, out = self.works("userdata")
        self.assertEqual(out, f"{run.dir}/unclean.log: 0 files kept in {run.dir}/unclean\nrc=0 failed=0\n")
        self.assertIn("reboot: Power down", run.file("unclean.txt"))
        self.assertNotIn(" snapshot ", run.file("args"))

    def test_userdata_quiet(self):
        run, out = self.quiet("userdata")
        self.assertRegex(out, rf"\nPHONE-USERDATA: unclean-run: FAIL \({cut_off('unclean')}\)\nrc=[0-9]+ failed=1\n$")
        self.assertNotIn("reboot: Power down", run.file("unclean.txt"))

    def test_userdata_snapshot(self):
        run, out = self.works("userdata-snapshot")
        self.assertEqual(out, f"{run.dir}/kernel-alone.log: 0 files kept in {run.dir}/kernel-alone\nrc=0 failed=0\n")
        self.assertIn("reboot: Power down", run.file("kernel-alone.txt"))
        self.assertIn(" snapshot ", run.file("args"))

    def test_userdata_snapshot_quiet(self):
        run, out = self.quiet("userdata-snapshot")
        self.assertRegex(out, rf"\nPHONE-USERDATA: kernel-alone-run: FAIL \({cut_off('kernel-alone', disk=False)}\)\n"
                              r"rc=[0-9]+ failed=1\n$")


class Helper(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        start()

    def test_the_limits(self):
        self.assertIsNotNone(LIMITS)
        self.assertEqual((QUIET, CAP), (600, 3600))

    def test_every_harness_runs_qemu_through_it(self):
        for script in HARNESSES:
            text = read(script)
            self.assertIn('\n. "$here"/qemu-boot.sh\n', text, script)
            self.assertEqual(re.findall(r"^[^#\n]*\b(?:runqemu|qemu-system-[a-z0-9_]+)\b.*$", text, re.M), [], script)
            for line in re.findall(r"^[^#\n]*\$\(cat [^)]*qemu\.args\"?\).*$", text, re.M):
                self.assertRegex(line, r"^\s*qemu_start -c ", script)

    def test_no_cap_is_shorter_than_the_old_limit(self):
        for script, old in OLD.items():
            m = re.search(r"^qemu_cap=(\d+)$", read(script), re.M)
            self.assertGreaterEqual(int(m.group(1)) if m else CAP, old, script)

    def test_a_quiet_of_its_own_says_why(self):
        own = {}
        for script in HARNESSES:
            if re.search(r"^qemu_quiet=", read(script), re.M):
                m = re.search(r"^#[^\n]*\nqemu_quiet=(\d+)$", read(script), re.M)
                self.assertIsNotNone(m, f"{script}: its own quiet without a comment saying why")
                own[script] = int(m.group(1))
        self.assertEqual(own, {"qemu-bench.sh": 1200})

    def test_the_console_alone_keeps_a_run_going(self):
        out, err, took = RUNS["helper", "console"].result()
        self.assertEqual((out, err), ("code=0 cut=\n", ""))
        self.assertGreaterEqual(took, WORKS)

    def test_a_run_the_script_ends_is_no_cut_off(self):
        out, err, took = RUNS["helper", "ended"].result()
        self.assertEqual(err, "")
        self.assertRegex(out, r"^code=[0-9]+ cut=\n$")
        self.assertNotEqual(out, "code=0 cut=\n")
        self.assertLess(took, 10)

    def test_the_console_input(self):
        run = RUNS["helper", "input"]
        out, err, took = run.result()
        self.assertEqual((out, err), ("code=0 cut=\n", ""))
        self.assertIn("\nread: typed\n", run.file("log"))

    def test_qemu_own_command_line(self):
        run = RUNS["helper", "command"]
        out, err, took = run.result()
        self.assertEqual((out, err), ("code=0 cut=\n", ""))
        self.assertEqual(run.file("log"), "its own command line\n")
        self.assertFalse(os.path.exists(os.path.join(run.dir, "args")))

    def test_a_run_of_several_boots(self):
        run = RUNS["helper", "boots"]
        out, err, took = run.result()
        self.assertEqual((out, err), ("code=0 cut=\n", ""))
        self.assertEqual(run.file("timeout"), f"{3 * CAP}\n")


def tearDownModule():
    for run in RUNS.values():
        if run.proc.poll() is None:
            run.proc.kill()
            run.proc.communicate()
        shutil.rmtree(run.dir, ignore_errors=True)


if __name__ == "__main__":
    unittest.main()
