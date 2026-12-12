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
own memory (anon) where the samples have it.

    soak-boot-test.py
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
    def __init__(self, d):
        self.d = d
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

    def report(self, text, start=START):
        path = os.path.join(self.d, "samples.csv")
        with open(path, "w") as f:
            f.write(text)
        p = subprocess.run(["sh", SOAK_BOOT, "report", path, str(start)], capture_output=True, text=True, env=self.env)
        assert p.returncode == 0, p.stderr
        assert p.stderr == "", p.stderr
        return p.stdout.splitlines()


def line(lines, key):
    return next((l for l in lines if l.startswith(key + ":")), "")


def main():
    failures = []

    def check(name, ok, detail=""):
        if not ok:
            failures.append(f"{name}\n{detail}")

    with tempfile.TemporaryDirectory() as d:
        r = Run(d)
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

    for f in failures:
        print("FAIL:", f)
    print(f"soak-boot-test: {'FAIL' if failures else 'PASS'} (under {r.awk})")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
