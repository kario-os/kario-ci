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
case failed only at its end and went on through the rest after the rounds.

    soak-boot-test.py [soak-boot.sh]
"""
import os
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
SOAK_BOOT = os.path.join(HERE, "meta-phone", "recipes-phone", "phone-fw", "files", "soak-boot.sh")
MEASURED = os.path.join(HERE, "testdata", "soak-qemu-2h.csv")
START = 100
HEADER = "seconds,group,name,pid,rss_kb,fds,threads,goroutines"
# The soak's Shell: its process and a service's in $FAKE_DIR/proc, flat,
# then after $FAKE_SECONDS its output $FAKE_OUT and exit code $FAKE_RC.
PHONE_SHELL = r"""#!/bin/sh
proc() {
	mkdir -p "$FAKE_DIR/proc/$1/fd"
	: > "$FAKE_DIR/proc/$1/fd/0"
	echo "$2" > "$FAKE_DIR/proc/$1/comm"
	printf 'PPid:\t%s\nVmRSS:\t%s kB\nThreads:\t8\nRssAnon:\t%s kB\nRssFile:\t20000 kB\n' "$3" "$4" $(($4 - 20000)) > "$FAKE_DIR/proc/$1/status"
	printf 'Pss:\t%s kB\n' "$4" > "$FAKE_DIR/proc/$1/smaps_rollup"
}
proc $$ phone-shell 1 48000
proc $(($$ + 1)) phone-mediad $$ 30000
sleep "$FAKE_SECONDS"
printf '%s' "$FAKE_OUT"
exit "$FAKE_RC"
"""
CONSOLE_FILE = """#!/bin/sh
cp "$2" "$FAKE_DIR/console.$1"
"""
# Two cases a round.
SOAK_SCRIPT = "== soak: one\nkey f4\n== soak: two\nkey f4\n"
MEMINFO = "MemTotal:        2048000 kB\nMemAvailable:    1536000 kB\nMemFree:         1024000 kB\n"


def samples(series, minutes=120, anon=False):
    """The sampler's lines: series maps (group, name, pid) to a function of
    the minute giving (rss kB, fds, threads, goroutines or "-"[, anon kB,
    file kB]), or None while that process is not there."""
    out = [HEADER + (",anon_kb,file_kb" if anon else "")]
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

    def soak(self, name, seconds, rc, out):
        """Starts the image's run of 3 rounds, a sample a second (a rest of
        5 s), in a directory of its own, its Shell made up; soaked() gives
        its report's lines and what it printed."""
        d = os.path.join(self.d, name)
        bindir = os.path.join(d, "bin")
        for sub in ("bin", "tmp", "proc"):
            os.makedirs(os.path.join(d, sub))
        for f, text in (("bin/phone-shell", PHONE_SHELL), ("bin/console-file", CONSOLE_FILE),
                        ("bin/systemctl", "#!/bin/sh\nexit 0\n"), ("bin/dmesg", "#!/bin/sh\nexit 0\n"),
                        ("cmdline", "console=ttyAMA0 phone.soak=3 phone.soak-every=1\n"),
                        ("soak.script", SOAK_SCRIPT), ("meminfo", MEMINFO)):
            with open(os.path.join(d, f), "w") as w:
                w.write(text)
            if f.startswith("bin/"):
                os.chmod(os.path.join(d, f), 0o755)
        busybox = shutil.which("busybox")
        if busybox:
            for applet in ("grep", "sed"):
                os.symlink(busybox, os.path.join(bindir, applet))
        with open(self.script) as f:
            text = f.read()
        # /tmp first: d may be under it. /proc/uptime stays: the samples' times.
        for old, new in (("/tmp", os.path.join(d, "tmp")), ("/proc/cmdline", os.path.join(d, "cmdline")),
                         ("/proc/[0-9]*", os.path.join(d, "proc", "[0-9]*")), ("/proc/meminfo", os.path.join(d, "meminfo")),
                         ("/usr/share/phone/soak.script", os.path.join(d, "soak.script")),
                         ("/usr/bin/phone-shell", os.path.join(bindir, "phone-shell")),
                         ("/usr/libexec/phone/console-file", os.path.join(bindir, "console-file")),
                         ("/dev/console", os.path.join(d, "console")),
                         ("systemctl poweroff", os.path.join(bindir, "systemctl") + " poweroff")):
            if old not in text:
                sys.exit(f"soak-boot-test: {self.script} has no {old}; the run would use the host's")
            text = text.replace(old, new)
        copied = os.path.join(d, "soak-boot.sh")
        with open(copied, "w") as f:
            f.write(text)
        env = {**self.env, "PATH": bindir + os.pathsep + self.env["PATH"], "FAKE_DIR": d,
               "FAKE_SECONDS": str(seconds), "FAKE_RC": str(rc), "FAKE_OUT": out}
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
        # The image's runs take 16 to 22 s each: they go on meanwhile. The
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
        went_on = r.soak("went-on", 22, 1, "PASS  soak: at rest before the rounds  (5.0s)\n" +
                         passed.replace("PASS  soak: two", "FAIL  soak: two") + passed * 2 +
                         "PASS  soak: at rest after the rounds  (5.0s)\n"
                         "PHONE-SELFTEST-FAILED: soak: two: leaves reminders waiting: made up\n"
                         "PHONE-SELFTEST-RESULT: FAIL (7/8 cases)\n")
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

    for f in failures:
        print("FAIL:", f)
    print(f"soak-boot-test: {'FAIL' if failures else 'PASS'} (under {r.awk})")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
