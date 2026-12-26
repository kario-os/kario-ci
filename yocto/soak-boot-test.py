#!/usr/bin/env python3
"""Test the growth report of the image's soak run (soak-boot.sh report, under
busybox's awk where there is one, else a POSIX awk, as the image's is) on
made-up samples, a minute apart for two hours, and on the samples of a
measured two-hour run (testdata/soak-qemu-2h.csv, QEMU, 2026-11-29): the
Shell's services and the renderer flat or in a sawtooth pass, and so does
every process of the measured run; a service whose resident memory, open
descriptors, threads or goroutines keep growing, or a Shell whose
goroutines do, is a leak and fails the run, and so is a slow one (3.5 MB/h
in a service, 7 MB/h in the Shell) laid on the measured run; a restarted
service is a new series; a daemon of the system's growing is reported, not
judged. Each judged process has its trend per hour and its curve, and its
own memory (anon) where the samples have it. The system's memory (group
"memory") is never judged: it is summed up at rest before the rounds and
after them, with its least and most. The rest periods are left out of the
judgement: a Shell that holds more after its first round than on the
standby before it passes, and a leak during the rounds still fails. In a
short run a service past its limit while the rounds run passes when the
least it held at rest after them is back within its limit of the least
before them, and fails when it is still up there or has no samples at rest.
A run whose script stopped has no rest after its rounds (<rest after> 0):
its last samples are rounds, so a service that fell back in them is judged
by its thirds alone, and its memory and curve lines say there was no rest
after. The run itself (a copy of soak-boot.sh with its paths in a temporary
directory; phone-shell, console-file, systemctl and dmesg made up, busybox's
grep and sed where there is busybox) tells a Shell that stopped at a step or
ended before its result line, and says how many rounds ran, from one whose
case failed only at its end and went on through the rest after the rounds;
its report says how long a round took, from the times of its cases, and
lists the apps a round went to stop that the Shell had already ended for
memory (the appstop step's lines), none when there were none. Its rest
before the rounds is the 5 s up to the Shell's result line of that case,
what was sampled before left out: a Shell that takes 8 s to start, its
threads 28 until then and 40 from its first round (as on QEMU), is no
leak, and the report says where that rest was. Its
mode: by default the Shell's state in /tmp and no --crypt; with
phone.soak-crypt=1 on an image with phone-datakeys.service (a made-up
systemctl says its ExecStart) the Shell gets --crypt with the board's crypt
and its state in /var/lib/selftest, and the report says what phone-datakeys
made; an encrypted run where phone-datakeys made neither class fails, and
so does phone.soak-crypt=1 on an image without it, at once, no Shell run.

The groups' memory and swap (group "cgroup", the swap_kb column) are never
judged either: the system's services, the Shell and the apps at rest before
the rounds and after them, with their most; the most each group swapped,
the apps' groups that did the most first; the processes that swapped the
most (VmSwap); nothing of them for an older run's samples, without
swap_kb. The run samples them from made-up cgroup files (the run's
service from a made-up /proc/self/cgroup).

    soak-boot-test.py [soak-boot.sh]
"""
import os
import re
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
SOAK_BOOT = os.path.join(HERE, "meta-phone", "recipes-phone", "phone-fw", "files", "soak-boot.sh")
MEASURED = os.path.join(HERE, "testdata", "soak-qemu-2h.csv")
START = 100
HEADER = "seconds,group,name,pid,rss_kb,fds,threads,goroutines"
# The soak's Shell: its arguments and TMPDIR in $FAKE_DIR/shell-args, its
# process and a service's in $FAKE_DIR/proc, flat; $FAKE_RESTED seconds
# after its start (5: it starts at once, and its rest takes 5 s) its
# output $FAKE_OUT up to its rest's result line, then the Shell's threads
# go from the first of $FAKE_THREADS to the last ("28 40"; 8 by default);
# after $FAKE_SECONDS the rest of its output and exit code $FAKE_RC. With
# $FAKE_LOG, its run directory with that as its log (shell.log), removed
# as it ends, and its goroutines (SIGUSR1's dump: 9; no services').
PHONE_SHELL = r"""#!/bin/sh
[ "$1" != --service-goroutines ] || exit 0
printf '%s\n%s\n' "$*" "${TMPDIR:-}" > "$FAKE_DIR/shell-args"
echo "${PHONE_PRESSURE_TRIGGER-unset}" > "$FAKE_DIR/shell-trigger"
proc() {
	mkdir -p "$FAKE_DIR/proc/$1/fd"
	: > "$FAKE_DIR/proc/$1/fd/0"
	echo "$2" > "$FAKE_DIR/proc/$1/comm"
	printf 'PPid:\t%s\nVmRSS:\t%s kB\nThreads:\t%s\nRssAnon:\t%s kB\nRssFile:\t20000 kB\n' "$3" "$4" "$5" $(($4 - 20000)) > "$FAKE_DIR/proc/$1/status"
	printf 'Pss:\t%s kB\n' "$4" > "$FAKE_DIR/proc/$1/smaps_rollup"
}
threads=${FAKE_THREADS:-8}
# Its own parent: the sampler knows the Shell's processes by their parent,
# a row's pid here being the made-up directory's path.
proc $$ phone-shell $$ 48000 "${threads%% *}"
proc $(($$ + 1)) phone-mediad $$ 30000 8
run=
if [ -n "$FAKE_LOG" ]; then
	run=${TMPDIR:-$FAKE_DIR/tmp}/phone-selftest-1/run
	mkdir -p "$run"
	printf '%s' "$FAKE_LOG" > "$run/shell.log"
	trap 'echo "  \"goroutines\": 9," > "$run/shell-dump.json"' USR1
fi
rest="soak: at rest before the rounds  ("
start=$(cut -d. -f1 /proc/uptime)
rested=
while [ "$(cut -d. -f1 /proc/uptime)" -lt $((start + FAKE_SECONDS)) ]; do
	if [ -z "$rested" ] && [ "$(cut -d. -f1 /proc/uptime)" -ge $((start + ${FAKE_RESTED:-5})) ]; then
		rested=1
		proc $$ phone-shell $$ 48000 "${threads##* }"
		printf '%s' "$FAKE_OUT" | awk -v r="$rest" '{ print } index($0, r) { exit }'
	fi
	sleep 1 &
	wait $!
done
[ -z "$run" ] || rm -rf "${run%/run}"
if [ -n "$rested" ]; then
	printf '%s' "$FAKE_OUT" | awk -v r="$rest" 'p { print } index($0, r) { p = 1 }'
else
	printf '%s' "$FAKE_OUT"
fi
exit "$FAKE_RC"
"""
CONSOLE_FILE = """#!/bin/sh
cp "$2" "$FAKE_DIR/console.$1"
"""
# systemctl: with $FAKE_CRYPT, the image has phone-datakeys.service for a
# board with that crypt (its ExecStart as systemctl show prints it).
SYSTEMCTL = """#!/bin/sh
if [ "$1" = show ] && [ -n "$FAKE_CRYPT" ]; then
	echo "ExecStart={ path=/usr/bin/phone-datakeys ; argv[]=/usr/bin/phone-datakeys start --crypt $FAKE_CRYPT ; ignore_errors=no ; start_time=[n/a] ; stop_time=[n/a] ; pid=0 ; code=(null) ; status=0/0 }"
fi
exit 0
"""
# Two cases a round.
SOAK_SCRIPT = "== soak: one\nkey f4\n== soak: two\nkey f4\n"
MEMINFO = "MemTotal:        2048000 kB\nMemAvailable:    1536000 kB\nMemFree:         1024000 kB\n"
RESTED = r"at rest before the rounds: (\d+) to (\d+) s of uptime, the Shell started at (\d+) s"


def samples(series, minutes=120, anon=False, swap=False):
    """The sampler's lines: series maps (group, name, pid) to a function of
    the minute giving (rss kB, fds, threads, goroutines or "-"[, anon kB,
    file kB[, swap kB]]), or None while that process is not there."""
    out = [HEADER + (",anon_kb,file_kb" if anon or swap else "") + (",swap_kb" if swap else "")]
    for m in range(minutes + 1):
        for (group, name, pid), f in series.items():
            v = f(m)
            if v is not None:
                out.append(f"{START + 60 * m},{group},{name},{pid}," + ",".join(str(x) for x in v))
    return "\n".join(out) + "\n"


def measured(leak=None):
    """The measured run's samples; leak: (name, column, per hour) added to
    that process's column, growing steadily from its first sample."""
    with open(MEASURED) as f:
        lines = f.read().splitlines()
    cols = lines[0].split(",")
    first = int(lines[1].split(",")[0])
    out = [lines[0]]
    for l in lines[1:]:
        v = l.split(",")
        if leak and v[2] == leak[0]:
            i = cols.index(leak[1])
            v[i] = str(int(v[i]) + int(leak[2] * (int(v[0]) - first) / 3600))
        out.append(",".join(v))
    return "\n".join(out) + "\n"


def flat(rss, fds=9, threads=8, gor="-"):
    return lambda m: (rss, fds, threads, gor)


class Run:
    def __init__(self, d, script):
        self.d = d
        self.script = script
        self.env = dict(os.environ)
        self.awk = "awk"
        for path, run in ((shutil.which("busybox"), "busybox awk"), (shutil.which("gawk"), "gawk --posix")):
            if path:
                bin_dir = os.path.join(d, "bin")
                os.makedirs(bin_dir)
                with open(os.path.join(bin_dir, "awk"), "w") as f:
                    f.write(f'#!/bin/sh\nexec {path} {run.split(" ", 1)[1]} "$@"\n')
                os.chmod(os.path.join(bin_dir, "awk"), 0o755)
                self.env["PATH"] = bin_dir + os.pathsep + self.env["PATH"]
                self.awk = run
                break

    def report(self, text, start=START, rest=None, after=None):
        path = os.path.join(self.d, "samples.csv")
        with open(path, "w") as f:
            f.write(text)
        args = ["sh", self.script, "report", path, str(start)] + [str(x) for x in (rest, after) if x is not None]
        p = subprocess.run(args, capture_output=True, text=True, env=self.env)
        assert p.returncode == 0, p.stderr
        assert p.stderr == "", p.stderr
        return p.stdout.splitlines()

    def soak(self, name, seconds, rc, out, cmdline="", crypt="", log="", rested=5, threads="8"):
        """Starts the image's run of 3 rounds, a sample a second (a rest of
        5 s), in a directory of its own, its Shell made up (log: its own
        log, in a run directory it removes as it ends; rested: the seconds
        after its start its rest's result line comes, threads its threads
        before and after), cmdline added to the kernel's command line,
        crypt the board's (none: the image has no phone-datakeys.service);
        soaked() gives its report's lines and what it printed."""
        d = os.path.join(self.d, name)
        bindir = os.path.join(d, "bin")
        for sub in ("bin", "tmp", "proc"):
            os.makedirs(os.path.join(d, sub))
        for f, text in (("bin/phone-shell", PHONE_SHELL), ("bin/console-file", CONSOLE_FILE),
                        ("bin/systemctl", SYSTEMCTL), ("bin/dmesg", "#!/bin/sh\nexit 0\n"),
                        ("cmdline", f"console=ttyAMA0 phone.soak=3 phone.soak-every=1{cmdline}\n"),
                        ("soak.script", SOAK_SCRIPT), ("meminfo", MEMINFO),
                        ("self-cgroup", "0::/system.slice/phone-soak.service/shell\n")):
            with open(os.path.join(d, f), "w") as w:
                w.write(text)
            if f.startswith("bin/"):
                os.chmod(os.path.join(d, f), 0o755)
        # The groups (MB of memory, of swap): the system's services 100 and 2,
        # the Shell 100 and 1, the apps 200 and 7, of them the chat sample's
        # 150 and 5.
        svc = os.path.join(d, "cgroup", "system.slice", "phone-soak.service")
        for g, mem, swap in ((os.path.join(d, "cgroup", "system.slice"), 400, 10), (svc, 300, 8),
                             (os.path.join(svc, "shell"), 100, 1), (os.path.join(svc, "app.com.example.chat"), 150, 5)):
            os.makedirs(g)
            for f, v in (("memory.current", mem), ("memory.swap.current", swap)):
                with open(os.path.join(g, f), "w") as w:
                    w.write(f"{v << 20}\n")
        busybox = shutil.which("busybox")
        if busybox:
            for applet in ("grep", "sed"):
                os.symlink(busybox, os.path.join(bindir, applet))
        with open(self.script) as f:
            text = f.read()
        # /tmp first: d may be under it. /proc/uptime stays: the samples' times.
        # An older script has no groups' files, and reads none then.
        for old, new in (("/tmp", os.path.join(d, "tmp")), ("/proc/cmdline", os.path.join(d, "cmdline")),
                         ("/proc/self/cgroup", os.path.join(d, "self-cgroup")),
                         ("/proc/[0-9]*", os.path.join(d, "proc", "[0-9]*")), ("/proc/meminfo", os.path.join(d, "meminfo")),
                         ("/sys/fs/cgroup", os.path.join(d, "cgroup")),
                         ("/usr/share/phone/soak.script", os.path.join(d, "soak.script")),
                         ("/var/lib/selftest", os.path.join(d, "var-lib-selftest")),
                         ("/usr/bin/phone-shell", os.path.join(bindir, "phone-shell")),
                         ("/usr/libexec/phone/console-file", os.path.join(bindir, "console-file")),
                         ("/dev/console", os.path.join(d, "console")),
                         ("systemctl poweroff", os.path.join(bindir, "systemctl") + " poweroff")):
            if old not in text:
                if old in ("/proc/self/cgroup", "/sys/fs/cgroup"):
                    continue
                sys.exit(f"soak-boot-test: {self.script} has no {old}; the run would use the host's")
            text = text.replace(old, new)
        copied = os.path.join(d, "soak-boot.sh")
        with open(copied, "w") as f:
            f.write(text)
        env = {**self.env, "PATH": bindir + os.pathsep + self.env["PATH"], "FAKE_DIR": d,
               "FAKE_SECONDS": str(seconds), "FAKE_RC": str(rc), "FAKE_OUT": out, "FAKE_CRYPT": crypt, "FAKE_LOG": log,
               "FAKE_RESTED": str(rested), "FAKE_THREADS": threads}
        env.pop("TMPDIR", None)
        printed = open(os.path.join(d, "out"), "w")
        p = subprocess.Popen(["sh", copied], stdout=printed, stderr=subprocess.STDOUT, env=env)
        printed.close()
        return d, p

    def soaked(self, run):
        d, p = run
        p.wait(timeout=120)
        with open(os.path.join(d, "out"), errors="replace") as f:
            printed = f.read()
        try:
            with open(os.path.join(d, "tmp", "soak-report.txt"), errors="replace") as f:
                text = f.read()
        except OSError:
            text = ""
        return text.splitlines(), f"exit code {p.returncode}\n{printed}\n{text}"


def line(lines, key):
    return next((l for l in lines if l.startswith(key + ":")), "")


def first(lines, prefix):
    return next((l for l in lines if l.startswith(prefix)), "")


def main():
    script = os.path.abspath(sys.argv[1]) if len(sys.argv) > 1 else SOAK_BOOT
    failures = []

    def check(name, ok, detail=""):
        if not ok:
            failures.append(f"{name}\n{detail}")

    with tempfile.TemporaryDirectory() as d:
        r = Run(d, script)
        # The image's runs take 16 to 32 s each: they go on meanwhile. The
        # Shell stops at a step in round 2 (its case's line, then the step's),
        # or ends in round 3 without its result line, or a case fails at its
        # end only and the script goes on to its end.
        passed = "".join(f"PASS  soak: {c}  (1.0s)\n" for c in ("one", "two"))
        stopped = r.soak("stopped", 16, 1, "PASS  soak: at rest before the rounds  (5.0s)\n" + passed +
                         "PASS  soak: one  (1.0s)\nFAIL  soak: two  (32.0s)\n  line 13: key f4: made up\n  screen:\n"
                         "     00:00\n  processes:\n  shell log: none (made up)\n"
                         "PHONE-SELFTEST-FAILED: soak: two: line 13: key f4: made up\nPHONE-SELFTEST-RESULT: FAIL (4/5 cases)\n")
        crashed = r.soak("crashed", 16, 2, "PASS  soak: at rest before the rounds  (5.0s)\n" + passed * 2 +
                         "PASS  soak: one  (1.0s)\npanic: made up\n")
        pressed = ("2026/12/21 08:01:01 memory tight (available 1400000 of 2000000 kB, psi 12.0, stalled 15.0% since the last "
                   "check): ending the pages of background app com.example.chat")
        gone = ("  appstop com.example.clock: already ended for memory at 08:01:02.345 (the low-memory killer: memory low "
                "(available 90000 of 2000000 kB, psi 40.0, stalled 30.0% since the last check))")
        went_on = r.soak("went-on", 22, 1, "PASS  soak: at rest before the rounds  (5.0s)\n" + pressed + "\n" +
                         passed.replace("PASS  soak: two", "FAIL  soak: two") + gone + "\n" + passed * 2 +
                         "PASS  soak: at rest after the rounds  (5.0s)\n"
                         "PHONE-SELFTEST-FAILED: soak: two: leaves reminders waiting: made up\n"
                         "PHONE-SELFTEST-RESULT: FAIL (7/8 cases)\n")
        # phone.soak-crypt=1: the Shell's phone-datakeys made both classes
        # (its lines first), or said nothing; or the image has no
        # phone-datakeys.service. Rounds of 4, 6 and 5 s.
        datakeys = ("phone-datakeys: the keystore's backend: software\n"
                    "phone-datakeys: the de key 5f3a: in the kernel\nphone-datakeys: the ce key 9c1e: in the kernel\n"
                    "phone-datakeys: shell (de): made\nphone-datakeys: ../iwd (de): made\nphone-datakeys: apps (ce): made\n")
        timed = ("PASS  soak: at rest before the rounds  (5.0s)\n"
                 "PASS  soak: one  (1.0s)\nPASS  soak: two  (3.0s)\nPASS  soak: one  (2.0s)\nPASS  soak: two  (4.0s)\n"
                 "PASS  soak: one  (1.0s)\nPASS  soak: two  (4.0s)\n"
                 "PASS  soak: at rest after the rounds  (5.0s)\nPHONE-SELFTEST-RESULT: PASS (8/8 cases)\n")
        encrypted = r.soak("encrypted", 16, 0, datakeys + timed, cmdline=" phone.soak-crypt=1", crypt="iv_ino_lblk_64")
        unencrypted = r.soak("unencrypted", 16, 0, timed, cmdline=" phone.soak-crypt=1", crypt="iv_ino_lblk_64")
        no_datakeys = r.soak("no-datakeys", 16, 0, timed, cmdline=" phone.soak-crypt=1")
        # phone.pressure-trigger=tight: given to the Shell, which says so at
        # its start; an end the trigger alone made tight, one it did not.
        # All three in the Shell's own log only, as in passing rounds.
        armed = ("2026/12/22 08:00:00 memory pressure trigger on /sys/fs/cgroup/system.slice/phone-soak.service/"
                 "memory.pressure: some 100ms in 1s, which makes memory tight (PHONE_PRESSURE_TRIGGER=tight)\n")
        alone = ("2026/12/22 08:01:01 memory tight (available 900000 of 2000000 kB, psi 0.4, stalled 0.2% since the last "
                 "check, tight for the pressure trigger alone): ending the pages of background app com.example.chat")
        fired = ("2026/12/22 08:01:05 memory tight (available 250000 of 2000000 kB, psi 3.0, stalled 2.0% since the last "
                 "check, the pressure trigger fired): ending background app com.example.clock (frozen)")
        triggered = r.soak("triggered", 16, 0, timed, cmdline=" phone.pressure-trigger=tight",
                           log=armed + alone + "\n" + fired + "\n")
        # A Shell that takes 8 s to start (on QEMU half a minute to
        # minutes), then rests 5 s: its threads 28 until its rounds begin,
        # 40 from then on, as the Go runtime starts them for the first
        # round's work and keeps them (QEMU, 532 MB: 28 at rest, 40 from
        # the first round). A rest counted from the Shell's start took its
        # start and its rest for rounds: 28 -> 40, a leak.
        slow = r.soak("slow-start", 32, 0, timed, rested=13, threads="28 40")
        base = {
            ("shell", "phone-shell", "440"): lambda m: (48000 + (m % 7) * 900, 62, 14, 130 + m % 5),
            ("shell", "phone-smsd", "566"): flat(27888),
            ("shell", "renderer", "801"): lambda m: (44000 + (2000 if m % 10 < 5 else 0), 5, 6, "-"),
            ("system", "systemd-journal", "180"): lambda m: (9000 + 200 * m, 30, 1, "-"),
        }
        out = r.report(samples(base))
        text = "\n".join(out)
        check("flat and sawtooth series pass", "GROWTH: FAIL" not in out and
              line(out, "shell phone-smsd 566").endswith(" ok") and line(out, "shell renderer 801").endswith(" ok") and
              line(out, "shell phone-shell 440").endswith(" ok"), text)
        check("the Shell's goroutines reported", "goroutines 131 -> 130 (growth +0, limit 16) ok" in line(out, "shell phone-shell 440"), text)
        check("a flat series' trend is none", "trend +0 kB/h" in line(out, "shell phone-smsd 566"), text)
        journal = line(out, "system systemd-journal 180")
        check("a daemon of the system's growing: reported, not judged", journal.endswith(" not judged") and
              "trend +12000 kB/h" in journal, text)
        check("no curve of the system's daemons", not any(l.startswith("curve system ") for l in out), text)
        curve = next((l for l in out if l.startswith("curve shell phone-smsd 566:")), "")
        check("a judged process's curve: eleven points over the run",
              curve == "curve shell phone-smsd 566: rss kB at minute 1..120: " + " ".join(["27888"] * 11), text)

        leaks = {
            "rss": lambda m: (27000 + 450 * m, 9, 8, "-"),
            "fds": lambda m: (27000, 9 + m // 4, 8, "-"),
            "threads": lambda m: (27000, 9, 8 + m // 4, "-"),
        }
        for what, f in leaks.items():
            out = r.report(samples({**base, ("shell", "phone-pushd", "575"): f}))
            check(f"a service whose {what} keeps growing is a leak", "GROWTH: FAIL" in out and
                  line(out, "shell phone-pushd 575").endswith(" LEAK"), "\n".join(out))
        out = r.report(samples({**base, ("shell", "phone-pushd", "575"): leaks["rss"]}))
        check("a growing service's trend per hour", "trend +27000 kB/h" in line(out, "shell phone-pushd 575"), "\n".join(out))

        shell = {**base, ("shell", "phone-shell", "440"): lambda m: (48000, 62, 14, 130 + 2 * m)}
        out = r.report(samples(shell))
        check("a Shell whose goroutines keep growing is a leak", "GROWTH: FAIL" in out and
              line(out, "shell phone-shell 440").endswith(" LEAK") and
              "goroutines 132 -> 370 (growth +160, limit 16)" in line(out, "shell phone-shell 440"), "\n".join(out))

        svc_gor = {**base, ("shell", "phone-pushd", "575"): lambda m: (31000, 9, 8, "-" if m % 9 == 4 else 11)}
        out = r.report(samples(svc_gor))
        check("a service's goroutines reported, a sample without them left out",
              "GROWTH: FAIL" not in out and "goroutines 11 -> 11 (growth +0, limit 8) ok" in line(out, "shell phone-pushd 575"),
              "\n".join(out))
        svc_gor = {**base, ("shell", "phone-pushd", "575"): lambda m: (31000, 9, 8, "-" if m % 9 == 4 else 11 + m // 6)}
        out = r.report(samples(svc_gor))
        check("a service whose goroutines keep growing (one every 6 minutes) is a leak", "GROWTH: FAIL" in out and
              line(out, "shell phone-pushd 575").endswith(" LEAK"), "\n".join(out))

        fonts = {**base, ("shell", "renderer", "801"): lambda m: (44000 + 15 * m, 5, 3, "-", 2000, 42000 + 15 * m)}
        out = r.report(samples(fonts, anon=True))
        check("the resident memory's own part reported beside it", "GROWTH: FAIL" not in out and
              "anon 2000 -> 2000 kB (growth +0) ok" in line(out, "shell renderer 801"), "\n".join(out))

        out = r.report(measured(), start=32)
        judged = [l for l in out if l.startswith("shell ")]
        check("every process of the measured two-hour run passes", "GROWTH: FAIL" not in out and len(judged) == 15 and
              all(l.endswith(" ok") for l in judged) and not any("anon" in l for l in judged), "\n".join(out))
        for name, column, per_hour, what in (
            ("phone-smsd", "rss_kb", 3500, "a service's memory, 3.5 MB/h"),
            ("phone-mediad", "rss_kb", 3500, "a service's memory, 3.5 MB/h, in its sawtooth"),
            ("renderer", "rss_kb", 3500, "the renderer's memory, 3.5 MB/h"),
            ("phone-shell", "rss_kb", 7000, "the Shell's memory, 7 MB/h, in its sawtooth"),
            ("phone-pushd", "fds", 4, "a service's descriptors, one every 15 minutes"),
            ("phone-pushd", "threads", 4, "a service's threads, one every 15 minutes"),
            ("phone-shell", "goroutines", 15, "the Shell's goroutines, one every 4 minutes"),
        ):
            out = r.report(measured((name, column, per_hour)), start=32)
            check(f"a slow leak laid on the measured run fails: {what}", "GROWTH: FAIL" in out and
                  sum(l.endswith(" LEAK") for l in out if l.startswith("shell ")) == 1 and
                  next((l for l in out if l.startswith(f"shell {name} ")), "").endswith(" LEAK"), "\n".join(out))

        restarted = {**base,
                     ("shell", "phone-mediad", "542"): lambda m: (31000, 9, 8, "-") if m < 60 else None,
                     ("shell", "phone-mediad", "990"): lambda m: (12000, 7, 6, "-") if m >= 60 else None}
        out = r.report(samples(restarted))
        check("a restarted service is a new series, neither a leak",
              "GROWTH: FAIL" not in out and line(out, "shell phone-mediad 542").endswith(" ok") and
              line(out, "shell phone-mediad 990").endswith(" ok"), "\n".join(out))

        out = r.report(samples(base, minutes=4))
        check("too few samples: said, not judged", "GROWTH: FAIL" not in out and
              "shell phone-smsd 566: 4 samples" in out, "\n".join(out))

        def system_memory(m):
            return (900 if m <= 5 else 650 + m % 3 if m < 115 else 700) * 1024, "-", "-", "-"

        mem = {**base,
               ("memory", "MemAvailable", "0"): system_memory,
               ("memory", "Cached", "0"): lambda m: ((200 + 6 * m) * 1024, "-", "-", "-")}
        out = r.report(samples(mem), rest=300)
        text = "\n".join(out)
        check("the system's memory: neither judged nor in the growth lines, however its caches grow",
              "GROWTH: FAIL" not in out and not any(l.startswith("memory ") and "growth" in l for l in out), text)
        check("the system's memory at rest before the rounds and after them, its least and most",
              "memory MemAvailable: 900 MB at rest before, 700 after; least 650, most 900" in out and
              "memory Cached: 215 MB at rest before, 905 after; least 200, most 920" in out, text)
        out = r.report(samples(mem))
        check("without rest periods (an older run's samples) the least and most only",
              "memory MemAvailable: least 650 MB, most 900" in out, "\n".join(out))
        check("an older run's samples, without swap_kb: no line of the groups",
              not any(l.startswith(("memory by group", "swap by group", "swapped processes")) for l in out), "\n".join(out))

        # The groups (kB): rest until minute 5, rounds to 25, rest from 26;
        # the apps' groups there only in the rounds, one of them swapping
        # nothing. The Shell's process swapped 4 MB once, smsd half a MB.
        def group(before, rounds, after, swap=0, swap_rounds=0):
            return lambda m: (before if m <= 5 else rounds if m < 26 else after, "-", "-", "-", 0, 0,
                              swap if m <= 5 else swap_rounds)

        def app(mem, swap):
            return lambda m: (mem, "-", "-", "-", 0, 0, swap) if 6 <= m < 26 else None

        swapped = {
            ("shell", "phone-shell", "440"): lambda m: (48000 + (m % 7) * 900, 62, 14, 130 + m % 5, 20000, 28000,
                                                        4096 if m == 20 else 0),
            ("shell", "phone-smsd", "566"): lambda m: (27888, 9, 8, "-", 9000, 18888, 512 if m > 10 else 0),
            ("shell", "renderer", "801"): lambda m: (44000, 5, 6, "-", 2000, 42000, 0),
            ("memory", "MemAvailable", "0"): lambda m: (system_memory(m)[0], "-", "-", "-", 0, 0, 0),
            ("cgroup", "system", "0"): group(100 << 10, 150 << 10, 120 << 10, 0, 2048),
            ("cgroup", "shell", "0"): group(60 << 10, 70 << 10, 65 << 10, 0, 1024),
            ("cgroup", "apps", "0"): group(0, 200 << 10, 0, 0, 5120),
            ("cgroup", "com.example.chat", "0"): app(150 << 10, 3072),
            ("cgroup", "com.example.chat.web", "0"): app(50 << 10, 1024),
            ("cgroup", "com.example.calc", "0"): app(10 << 10, 0),
        }
        out = r.report(samples(swapped, minutes=31, swap=True), rest=300)
        text = "\n".join(out)
        check("the groups' memory at rest before the rounds and after them, with its most",
              "memory by group (MB, at rest before -> after the rounds): system services 100 -> 120, most 150; "
              "the Shell 60 -> 65, most 70; apps 0 -> 0, most 200" in out, text)
        check("the groups' swap: the most sampled, the apps that swapped by their group, the most first",
              "swap by group, most sampled (MB): system services 2.0, the Shell 1.0, apps 5.0 "
              "(com.example.chat 3.0, com.example.chat.web 1.0)" in out, text)
        check("the processes that swapped the most",
              "swapped processes, most sampled (MB): phone-shell 4.0, phone-smsd 0.5" in out, text)
        check("the groups and the swap column judge nothing and are no growth line",
              "GROWTH: FAIL" not in out and not any(l.startswith("cgroup ") for l in out) and
              all(l.endswith(" ok") for l in out if l.startswith("shell ")) and
              len([l for l in out if l.startswith("shell ")]) == 3, text)

        # The Shell on the standby before any app ran (minutes 0 to 5), then
        # rounds and the standby after them holding what the first round left.
        def warmed(m):
            return (54000, 57, 29, 68) if m <= 5 else (62000 + (m % 7) * 900, 60, 42, 71)

        warm = {**base, ("shell", "phone-shell", "440"): warmed}
        out = r.report(samples(warm, minutes=30), rest=300)
        check("the standby before the rounds is no baseline: a Shell warmed by its first round passes",
              "GROWTH: FAIL" not in out and line(out, "shell phone-shell 440").endswith(" ok") and
              "threads 42 -> 42 (growth +0, limit 4)" in line(out, "shell phone-shell 440"), "\n".join(out))
        out = r.report(samples({**warm, ("shell", "phone-pushd", "575"): leaks["threads"]}), rest=300)
        check("a leak during the rounds still fails with the rest periods left out", "GROWTH: FAIL" in out and
              line(out, "shell phone-pushd 575").endswith(" LEAK"), "\n".join(out))

        # A short run: rounds from minute 6 to 25 between the rest periods.
        # phone-mediad holds a video's buffers and descriptors while the
        # rounds run and gives them back a few minutes into the rest after
        # them (QEMU, 2026-12-16: 42.2, 42.2, 33.4, 33.4 MB); its few samples
        # a third fall early in the rounds where it held less and late where
        # it held more (the 12-round runs: +5.6 MB by the thirds).
        playing = [(36100, 9), (38200, 9), (35300, 9), (41000, 15), (37400, 9), (39600, 9), (43900, 17),
                   (40100, 9), (46800, 15), (42300, 9), (47800, 17), (44600, 15), (41200, 9), (45900, 15),
                   (43100, 15), (47300, 17), (44800, 9), (46200, 15), (42700, 15), (45500, 17)]

        def held(after):
            def f(m):
                if 6 <= m <= 25:
                    return playing[m - 6][0], playing[m - 6][1], 10, 14
                return (34000 if m < 6 else 42200 if m < 29 else after) + m % 3 * 60, 9, 10, 14
            return f

        out = r.report(samples({**base, ("shell", "phone-mediad", "542"): held(34400)}, minutes=31), rest=300)
        mediad = line(out, "shell phone-mediad 542")
        check("a short run: a service past its limit while the rounds run, back at rest after them, is no leak",
              "GROWTH: FAIL" not in out and mediad.endswith(" ok") and
              "(growth +6250, limit 4096, given back at rest: 34000 -> 34400;" in mediad and
              "fds 9 -> 17 (growth +6, limit 4, given back at rest: 9 -> 9)" in mediad, "\n".join(out))
        check("a judged process's curve has the least it held at rest before and after the rounds",
              next((l for l in out if l.startswith("curve shell phone-mediad 542:")), "").endswith(
                  "; least at rest 34000 before, 34400 after"), "\n".join(out))
        out = r.report(samples({**base, ("shell", "phone-mediad", "542"): held(41000)}, minutes=31), rest=300)
        check("a short run: the same service still up at rest after the rounds is a leak", "GROWTH: FAIL" in out and
              line(out, "shell phone-mediad 542").endswith(" LEAK") and
              "still up at rest: 34000 -> 41000" in line(out, "shell phone-mediad 542"), "\n".join(out))
        late = held(34400)
        out = r.report(samples({**base, ("shell", "phone-mediad", "990"): lambda m: late(m) if m >= 6 else None},
                               minutes=31), rest=300)
        check("a short run: a service with no samples at rest before the rounds is judged by its thirds alone",
              "GROWTH: FAIL" in out and line(out, "shell phone-mediad 990").endswith(" LEAK") and
              "at rest" not in line(out, "shell phone-mediad 990"), "\n".join(out))

        # A run whose script stopped in its rounds: the last five minutes are
        # still rounds. phone-pushd grows through them and falls back in the
        # last three samples, which a rest after would read as given back.
        def fell(m):
            return (30000 if m <= 5 else 30000 + 400 * (m - 5) if m <= 28 else 30200), 9, 8, 9

        series = {**mem, ("shell", "phone-pushd", "575"): fell}
        out = r.report(samples(series, minutes=31), rest=300)
        check("a run's last samples as its rest after the rounds: a service fallen back in them is given back",
              "GROWTH: FAIL" not in out and "given back at rest: 30000 -> 30200" in line(out, "shell phone-pushd 575"),
              "\n".join(out))
        out = r.report(samples(series, minutes=31), rest=300, after=0)
        pushd = line(out, "shell phone-pushd 575")
        check("a run with no rest after its rounds: its last samples are rounds, a service fallen back in them a leak",
              "GROWTH: FAIL" in out and pushd.endswith(" LEAK") and
              "(growth +5600, limit 4096, no rest after the rounds;" in pushd and "at rest:" not in pushd, "\n".join(out))
        check("a run with no rest after its rounds: its curves say so",
              next((l for l in out if l.startswith("curve shell phone-pushd 575:")), "").endswith(
                  "; least at rest 30000 before, no rest after the rounds"), "\n".join(out))
        check("a run with no rest after its rounds: its memory lines say so",
              "memory MemAvailable: 900 MB at rest before, no rest after the rounds; least 650, most 900" in out,
              "\n".join(out))

        lines, out = r.soaked(stopped)
        rounds = line(lines, "rounds")
        check("the Shell stopped at a step in round 2: the rounds that ran, no rest after them",
              rounds.startswith("rounds: 1 of 3 in ") and rounds.endswith(
                  " s, then the script stopped: no rest after the rounds; script exit code 1; service restarts 0;"
                  " sampled every 1 s"), out)
        check("the Shell stopped at a step: its memory lines say there was no rest after the rounds",
              "memory MemAvailable: 1500 MB at rest before, no rest after the rounds; least 1500, most 1500" in lines, out)
        check("the Shell stopped at a step: its curves say there was no rest after the rounds",
              first(lines, "curve shell phone-mediad ").endswith("; least at rest 30000 before, no rest after the rounds") and
              first(lines, "shell phone-mediad ").endswith(" ok") and lines[-1:] == ["PHONE-SOAK-RESULT: FAIL"], out)
        lines, out = r.soaked(crashed)
        rounds = line(lines, "rounds")
        check("the Shell ended in round 3 without its result line: 2 rounds ran, no rest after them",
              rounds.startswith("rounds: 2 of 3 in ") and rounds.endswith(
                  " s, then the script stopped: no rest after the rounds; script exit code 2; service restarts 0;"
                  " sampled every 1 s") and
              "memory MemAvailable: 1500 MB at rest before, no rest after the rounds; least 1500, most 1500" in lines, out)
        lines, out = r.soaked(went_on)
        rounds = line(lines, "rounds")
        check("a case failed at its end only: the script went on, all rounds and the rest after them",
              rounds.startswith("rounds: 3 in ") and rounds.endswith(
                  " s; script exit code 1; service restarts 0; sampled every 1 s") and
              "memory MemAvailable: 1500 MB at rest before, 1500 after; least 1500, most 1500" in lines and
              first(lines, "curve shell phone-mediad ").endswith("; least at rest 30000 before, 30000 after") and
              lines[-1:] == ["PHONE-SOAK-RESULT: FAIL"], out)
        d = went_on[0]
        args = open(os.path.join(d, "shell-args")).read().splitlines()
        check("by default the Shell's state in /tmp, not encrypted: no --crypt, no TMPDIR, the report says so",
              lines[1:2] == [f"mode: plain: the Shell's state in {d}/tmp, not encrypted"] and
              "--crypt" not in args[0] and args[1:] == [""], out + f"\nshell-args: {args}")
        check("a round's time: its cases' times summed, the rest periods left out",
              "a round: 2 s on average, least 2, most 2 (3 whole rounds, the times of their cases)" in lines, out)
        rest = re.fullmatch(RESTED, line(lines, "at rest before the rounds"))
        check("a Shell that starts at once: its rest the 5 s up to its end, from its start",
              rest is not None and int(rest[2]) - int(rest[1]) == 5 and 0 <= int(rest[1]) - int(rest[3]) <= 3, out)
        with open(os.path.join(d, "tmp", "soak-samples.csv")) as f:
            csv = f.read().splitlines()
        check("the run samples the groups: the swap column, a row a group",
              csv[:1] == ["seconds,group,name,pid,rss_kb,fds,threads,goroutines,anon_kb,file_kb,swap_kb"] and
              any(l.endswith(",cgroup,shell,0,102400,-,-,-,0,0,1024") for l in csv) and
              any(l.endswith(",cgroup,com.example.chat,0,153600,-,-,-,0,0,5120") for l in csv) and
              any(",shell,phone-mediad," in l and l.endswith(",0") for l in csv), out + "\n" + "\n".join(csv[:12]))
        check("the run's report: a background app's pages ended with 70% of the memory available, by the pressure alone",
              line(lines, "low memory").startswith("low memory: the Shell ended 0 background apps and the pages of 1, ") and
              "of them with 15% or more of the memory available (the pressure alone): 1" in lines and "  " + pressed in lines, out)
        check("the run's report: an app a round went to stop, already ended for memory, with the Shell's line",
              "apps a round went to stop, already ended for memory: 1" in lines and gone in lines, out)
        check("no phone.pressure-trigger: the Shell's own mode, none tight for the trigger alone, no line of it said",
              open(os.path.join(d, "shell-trigger")).read().strip() == "unset" and
              "of them tight for the pressure trigger alone: 0" in lines and
              "memory pressure trigger: none (the Shell's log has no line of it)" in lines, out)
        check("the run's report: the groups' memory and swap, no process swapped",
              "memory by group (MB, at rest before -> after the rounds): system services 100 -> 100, most 100; "
              "the Shell 100 -> 100, most 100; apps 200 -> 200, most 200" in lines and
              "swap by group, most sampled (MB): system services 2.0, the Shell 1.0, apps 7.0 (com.example.chat 5.0)" in lines and
              "swapped processes, most sampled (MB): none" in lines, out)

        lines, out = r.soaked(encrypted)
        d = encrypted[0]
        args = open(os.path.join(d, "shell-args")).read().splitlines()
        check("phone.soak-crypt=1: the Shell gets --crypt with the board's crypt and its state in /var/lib/selftest",
              args[0].endswith(" --crypt iv_ino_lblk_64") and args[1:] == [os.path.join(d, "var-lib-selftest")] and
              os.path.isdir(os.path.join(d, "var-lib-selftest")), out + f"\nshell-args: {args}")
        check("phone.soak-crypt=1: the report says the state was encrypted and what phone-datakeys made, and passes",
              lines[1:2] == [f"mode: encrypted: the Shell's state in {d}/var-lib-selftest, encrypted as the phone's "
                             "(phone-shell --crypt iv_ino_lblk_64); phone-datakeys made 2 de and 1 ce directories, "
                             "the de key in the kernel, the ce key in the kernel"] and
              "a round: 5 s on average, least 4, most 6 (3 whole rounds, the times of their cases)" in lines and
              "apps a round went to stop, already ended for memory: 0" in lines and
              lines[-1:] == ["PHONE-SOAK-RESULT: PASS"], out)
        lines, out = r.soaked(unencrypted)
        check("phone.soak-crypt=1 where phone-datakeys made neither class: the run fails, saying so",
              line(lines, "mode").endswith("; phone-datakeys made 0 de and 0 ce directories, the de key not said, "
                                           "the ce key not said") and lines[-1:] == ["PHONE-SOAK-RESULT: FAIL"], out)
        lines, out = r.soaked(triggered)
        check("phone.pressure-trigger=tight: given to the Shell, its trigger's line said with the parameter",
              open(os.path.join(triggered[0], "shell-trigger")).read().strip() == "tight" and
              armed.strip().split(" ", 2)[2] + "; phone.pressure-trigger=tight" in lines, out)
        check("phone.pressure-trigger: the end the trigger alone made tight counted, the other not, "
              "from the Shell's own log after its run directory went",
              line(lines, "low memory").startswith("low memory: the Shell ended 1 background apps and the pages of 1, ") and
              "of them with 15% or more of the memory available (the pressure alone): 1" in lines and
              "of them tight for the pressure trigger alone: 1" in lines and "  " + alone in lines and "  " + fired in lines and
              not os.path.exists(os.path.join(triggered[0], "tmp", "phone-selftest-1")), out)
        lines, out = r.soaked(slow)
        phone_shell = first(lines, "shell phone-shell ")
        rest = re.fullmatch(RESTED, line(lines, "at rest before the rounds"))
        check("a Shell slow to start: its rest counted back from its end, the threads its first round started no leak",
              lines[-1:] == ["PHONE-SOAK-RESULT: PASS"] and phone_shell.endswith(" ok") and
              "threads 40 -> 40 (growth +0, limit 4)" in phone_shell, out)
        check("a Shell slow to start: the report says where its rest before the rounds was",
              rest is not None and int(rest[2]) - int(rest[1]) == 5 and 8 <= int(rest[1]) - int(rest[3]) <= 12, out)
        lines, out = r.soaked(no_datakeys)
        check("phone.soak-crypt=1 on an image without phone-datakeys.service: no Shell, a failed report at once",
              lines == ["PHONE-SOAK-BEGIN", "mode: encrypted state asked for (phone.soak-crypt=1), but the image has no "
                        "phone-datakeys.service (its board encrypts no data): no rounds ran",
                        "PHONE-SOAK-END", "PHONE-SOAK-RESULT: FAIL"] and out.startswith("exit code 1\n") and
              not os.path.exists(os.path.join(no_datakeys[0], "shell-args")) and
              os.path.exists(os.path.join(no_datakeys[0], "console.soak-report.txt")), out)

    for f in failures:
        print("FAIL:", f)
    print(f"soak-boot-test: {'FAIL' if failures else 'PASS'} (under {r.awk})")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
