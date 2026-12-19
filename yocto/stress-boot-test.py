#!/usr/bin/env python3
"""Test the image's low-memory stress run (stress-boot.sh) outside the
image: a copy of it with its paths (the kernel command line, the script,
/tmp, the console) in a temporary directory, phone-shell, console-file,
systemctl, journalctl and dmesg made up (busybox's awk, grep and sed where
there is busybox, as the image's are). A service restarted in the run
fails it and is named with how often, from systemd's journal, though its
NRestarts is back where it was by the end (RESTART_RESET=1); a restart
before the run does not, though its NRestarts goes back to 0 in the run;
neither do other units' restarts; a boot whose journal has no line of
systemd's is no pass. The services the script's Shell runs itself, which
it restarts, fail it too when its log says one was restarted or given up,
but not for an app's exit or a service with nothing to serve. What the
Shell itself did (background pages and apps the low-memory killer ended,
apps started again from their tombstones, apps killed at their limit,
renderer restarts, web processes) is read
from its log, which phone-shell keeps in its temporary directory and
removes with it; a run whose log was not found is no pass. NRestarts
stays in the report, and zram's count where there is zram. So do the web
process trees' peaks (each app's
highest sample of its group's memory.peak, a systemd scope's too, of its
memory.max, with the most anonymous memory, times at the limit and OOM
kills sampled where the group has them) and the web processes the Shell
started (its lines of them
too) and saw end under a page, which do not judge the run. A failure's
report ends with the last memory snapshot, its biggest processes listed
by a head that takes no -NUM, as the image's busybox.

    stress-boot-test.py [stress-boot.sh]
"""
import os
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
STRESS_BOOT = os.path.join(HERE, "meta-phone", "recipes-phone", "phone-fw", "files", "stress-boot.sh")

STRESS_SCRIPT = "wait home 5000\n#round\nwait round {n} 5000\n"
# The run: the Shell's log $FAKE_LOG in its temporary directory (none with
# $FAKE_NOLOG), $FAKE_DURING (a sh command) while it runs, its output
# $FAKE_OUT, then its steps passed. It ends once the sampler has had time
# to see the log (5 s at most), and takes the directory with it.
PHONE_SHELL = """#!/bin/sh
dir="$FAKE_DIR/tmp/phone-selftest-1234"
if [ -z "$FAKE_NOLOG" ]; then
	mkdir -p "$dir/run"
	printf '%s' "$FAKE_LOG" > "$dir/run/shell.log"
fi
[ -n "$FAKE_DURING" ] && sh -c "$FAKE_DURING"
i=0
while [ -z "$FAKE_NOLOG" ] && [ ! -e "$FAKE_DIR/tmp/stress-shell.log" ] && [ $i -lt 50 ]; do
	sleep 0.1
	i=$((i + 1))
done
printf '%s' "$FAKE_OUT"
echo "PASS  round 1  (1.0s)"
rm -rf "$dir"
exit 0
"""
# phone-shell's own lines of no service restarted: an app's exit, a service
# with nothing to serve on this board.
CALM = "2026/12/15 05:00:01 app com.phone.music exited (exit status 2)\n" \
       "2026/12/15 05:00:02 phone-nfcd exited before serving: nothing for it on this board; not restarted\n"
CONSOLE_FILE = """#!/bin/sh
cp "$2" "$FAKE_DIR/console.$1"
"""
# show -p NRestarts --value <unit>: the unit's line in $FAKE_DIR/nrestarts
# ("<unit> <n>"), else 0; anything else (poweroff) does nothing.
SYSTEMCTL = """#!/bin/sh
[ "$1" = show ] || exit 0
for u; do :; done
n=$(awk -v u="${u%.service}" '$1 == u { print $2 }' "$FAKE_DIR/nrestarts")
echo "${n:-0}"
"""
# systemd's lines (_PID=1) from $FAKE_DIR/journal ("<epoch> <line>"), those
# from --since @<epoch> on, the first -n of them; nothing of a unit's own.
JOURNALCTL = """#!/bin/sh
since=0 n=0 pid1=
while [ $# -gt 0 ]; do
	case $1 in
	--since) since=${2#@}; shift ;;
	-n) n=$2; shift ;;
	_PID=1) pid1=1 ;;
	esac
	shift
done
[ -n "$pid1" ] || exit 0
awk -v since="$since" -v n="$n" '$1 >= since { sub(/^[0-9]+ /, ""); print; if (n && ++k >= n) exit }' "$FAKE_DIR/journal"
"""
DMESG = "#!/bin/sh\nexit 0\n"
# The image's busybox head (without FEATURE_FANCY_HEAD) takes no -NUM.
HEAD = """#!/bin/sh
case $1 in -[0-9]*) echo "head: invalid option -- '${1#-}'" >&2; exit 1 ;; esac
exec %s "$@"
"""
# The snapshot's sort of the processes, $FAKE_SLOW seconds late: a snapshot
# on a loaded machine.
SORT = """#!/bin/sh
[ "$1" = -rn ] && [ -n "$FAKE_SLOW" ] && sleep "$FAKE_SLOW"
exec %s "$@"
"""


def restart(unit, counter=1):
    """A journal line of systemd's restarting unit now, for $FAKE_DURING."""
    return f'echo "$(date +%s) {unit}.service: Scheduled restart job, restart counter is at {counter}." >> "$FAKE_DIR/journal"'


def write(path, text, mode=0o644):
    with open(path, "w", encoding="utf-8") as f:
        f.write(text)
    os.chmod(path, mode)


def copy(script, d):
    """The script with its paths in d; each must be there to be moved."""
    with open(script, encoding="utf-8") as f:
        text = f.read()
    # /tmp first: d is under it.
    moves = [("/tmp", os.path.join(d, "tmp")),
             ("/proc/cmdline", os.path.join(d, "cmdline")),
             ("/usr/share/phone/stress.script", os.path.join(d, "stress.script")),
             ("/usr/bin/phone-shell", os.path.join(d, "bin", "phone-shell")),
             ("/usr/libexec/phone/console-file", os.path.join(d, "bin", "console-file")),
             ("/dev/console", os.path.join(d, "console")),
             ("/sys/fs/cgroup", os.path.join(d, "cgroup")),
             ("/sys/block/zram0/mm_stat", os.path.join(d, "mm_stat")),
             ("systemctl poweroff", os.path.join(d, "bin", "systemctl") + " poweroff")]
    for old, new in moves:
        if old not in text:
            sys.exit(f"stress-boot-test: {script} has no {old}; the test would run the host's")
        text = text.replace(old, new)
    out = os.path.join(d, "stress-boot.sh")
    write(out, text, 0o755)
    return out


def main():
    script = sys.argv[1] if len(sys.argv) > 1 else STRESS_BOOT
    failures = []

    def check(what, cond, out=""):
        if not cond:
            failures.append(f"{what}\n{out}")

    with tempfile.TemporaryDirectory() as d:
        bindir = os.path.join(d, "bin")
        os.makedirs(bindir)
        os.makedirs(os.path.join(d, "tmp"))
        cgroup = os.path.join(d, "cgroup")
        os.makedirs(cgroup)
        for name, text in (("phone-shell", PHONE_SHELL), ("console-file", CONSOLE_FILE), ("systemctl", SYSTEMCTL),
                           ("journalctl", JOURNALCTL), ("dmesg", DMESG), ("head", HEAD % shutil.which("head")),
                           ("sort", SORT % shutil.which("sort"))):
            write(os.path.join(bindir, name), text, 0o755)
        busybox = shutil.which("busybox")
        if busybox:
            for applet in ("awk", "grep", "sed"):
                os.symlink(busybox, os.path.join(bindir, applet))
        write(os.path.join(d, "cmdline"), "console=ttyAMA0 phone.stress=2\n")
        write(os.path.join(d, "stress.script"), STRESS_SCRIPT)
        copied = copy(script, d)
        env = {**os.environ, "PATH": bindir + os.pathsep + os.environ["PATH"], "FAKE_DIR": d}

        # systemd's lines before the run: a boot, one restart of telephonyd's.
        booted = "1 Started phone-telephonyd.service - Phone telephony service.\n" \
                 "1 phone-telephonyd.service: Scheduled restart job, restart counter is at 1.\n"

        def run(journal, nrestarts, during="", out=CALM, log="", nolog=False, slow=""):
            write(os.path.join(d, "journal"), journal)
            write(os.path.join(d, "nrestarts"), nrestarts)
            report = os.path.join(d, "console.stress-report.txt")
            if os.path.exists(report):
                os.remove(report)
            # The sampler's last sleep outlives the run: no pipe for it to hold.
            with open(os.path.join(d, "out"), "w") as f:
                p = subprocess.run(["sh", copied], stdout=f, stderr=subprocess.STDOUT, timeout=120,
                                   env={**env, "FAKE_DURING": during, "FAKE_OUT": out, "FAKE_LOG": log,
                                        "FAKE_NOLOG": "1" if nolog else "", "FAKE_SLOW": slow})
            with open(os.path.join(d, "out"), encoding="utf-8", errors="replace") as f:
                log = f.read()
            try:
                with open(report, encoding="utf-8", errors="replace") as f:
                    text = f.read()
            except OSError:
                text = ""
            lines = text.splitlines()
            return lines, f"exit code {p.returncode}\n{log}\n{text}"

        def line(lines, prefix):
            return next((l for l in lines if l.startswith(prefix)), None)

        # A zram device left unset (phone.zram=0) counts zeros.
        write(os.path.join(d, "mm_stat"), "0 0 0 0 0 0 0 0 0\n")
        lines, out = run(booted, "phone-telephonyd 1\n")
        os.remove(os.path.join(d, "mm_stat"))
        check("no restart in the run: PASS", lines[-1:] == ["PHONE-STRESS-RESULT: PASS"], out)
        check("no restart in the run: the journal's count says none",
              line(lines, "service restarts in the run (systemd's journal): ") == "service restarts in the run (systemd's journal): none", out)
        check("no restart in the run: NRestarts reported", line(lines, "NRestarts before: ") is not None and
              "phone-telephonyd=1 " in (line(lines, "NRestarts after:  ") or ""), out)
        check("no restart in the run: none of the Shell's own, an app's exit and a declined service not counted",
              line(lines, "the Shell's own services restarted: ") == "the Shell's own services restarted: none", out)
        check("no web page in the run: no tree seen",
              line(lines, "web process trees, ") == "web process trees, their groups' memory.peak: none seen", out)
        check("no web page in the run: none started",
              line(lines, "web processes started: ") == "web processes started: none; ended under a page: 0", out)
        check("no restart in the run: the Shell's log read", line(lines, "the Shell's log: ") == "the Shell's log: 0 lines", out)
        check("zram left unset: no line of it", line(lines, "zram ") is None and line(lines, "swap: ") is not None, out)

        # The Shell's log, which phone-shell removes with its temporary
        # directory, has what the low-memory killer and the limits ended.
        ended = "2026/12/16 08:01:01 low memory: ending the pages of background app com.example.chat\n" \
                "2026/12/16 08:01:02 low memory: ending background app com.phone.gallery (frozen)\n" \
                "2026/12/16 08:01:02 com.phone.gallery: tombstone with 2 pages, 120 bytes of state\n" \
                "2026/12/16 08:01:09 app com.example.big: killed for its memory limit (256 MB)\n" \
                "2026/12/16 08:01:30 com.phone.gallery: started again from its tombstone, ended 28s ago\n"
        write(os.path.join(d, "mm_stat"), f"{300 << 20} {90 << 20} {100 << 20} 0 {120 << 20} 2048 0 12 12\n")
        lines, out = run(booted, "phone-telephonyd 1\n", log=ended)
        os.remove(os.path.join(d, "mm_stat"))
        check("background pages and an app ended, an app at its limit: PASS", lines[-1:] == ["PHONE-STRESS-RESULT: PASS"], out)
        check("background pages and an app ended: counted from the Shell's log",
              line(lines, "low-memory killer: ") == "low-memory killer: 1 background pages and 1 background apps ended", out)
        check("an app started again from its tombstone: counted from the Shell's log",
              line(lines, "apps started again ") == "apps started again from their tombstones: 1", out)
        check("zram: what it holds, in how much memory, the most",
              line(lines, "zram ") == "zram at the end: 300 MB of pages in 100 MB of memory (at most 120 MB)", out)
        check("an app at its limit: counted from the Shell's log",
              line(lines, "apps killed at their own memory limit: ") == "apps killed at their own memory limit: 1; kernel OOM kills outside them: 0", out)
        check("the Shell's log: its lines", line(lines, "the Shell's log: ") == "the Shell's log: 5 lines", out)

        lines, out = run(booted, "phone-telephonyd 1\n", nolog=True)
        check("no Shell's log while it ran: FAIL", lines[-1:] == ["PHONE-STRESS-RESULT: FAIL"], out)
        check("no Shell's log while it ran: said so", (line(lines, "the Shell's log: ") or "").startswith("the Shell's log: not found"), out)

        shell = "2026/12/15 05:00:03 phone-telephonyd exited (signal: killed); restarting\n" \
                "2026/12/15 05:00:05 phone-telephonyd exited (exit status 2); restarting\n" \
                "2026/12/15 05:00:09 phone-x ended 21 times within 9.5s, the last time exit status 3; not restarted again\n"
        lines, out = run(booted, "phone-telephonyd 1\n", out=CALM + shell)
        check("the Shell's own telephonyd restarted twice and a crash loop given up, systemd's units calm: FAIL",
              lines[-1:] == ["PHONE-STRESS-RESULT: FAIL"], out)
        check("the Shell's own services: each named with how often",
              line(lines, "the Shell's own services restarted: ") ==
              "the Shell's own services restarted: phone-telephonyd 2; not restarted again: phone-x 1", out)

        lines, out = run(booted, "phone-telephonyd 0\n", restart("phone-telephonyd", 2))
        check("telephonyd restarted in the run, NRestarts back at 0 by the end (RESTART_RESET=1): FAIL",
              lines[-1:] == ["PHONE-STRESS-RESULT: FAIL"], out)
        check("telephonyd restarted in the run: named, once",
              line(lines, "service restarts in the run ") == "service restarts in the run (systemd's journal): phone-telephonyd 1", out)

        during = "; ".join([restart("phone-nfcd", 1), restart("phone-audiod", 1), restart("phone-nfcd", 2),
                            restart("phone-imed2"), restart("ModemManager"), restart("phone-storesrv-extra")])
        lines, out = run(booted, "", during)
        check("audiod once and nfcd twice in the run, other units' restarts beside them: FAIL",
              lines[-1:] == ["PHONE-STRESS-RESULT: FAIL"], out)
        check("audiod once and nfcd twice: each named with how often, no other unit",
              line(lines, "service restarts in the run ") == "service restarts in the run (systemd's journal): phone-audiod 1, phone-nfcd 2", out)

        lines, out = run(booted, "phone-telephonyd 1\n", "echo phone-telephonyd 0 > \"$FAKE_DIR/nrestarts\"")
        check("a restart before the run, its NRestarts back at 0 in the run: PASS",
              lines[-1:] == ["PHONE-STRESS-RESULT: PASS"], out)

        lines, out = run("1 Started phone-x.service.\n", "", restart("ModemManager") + "; " + restart("iwd"))
        check("only other units restarted in the run: PASS", lines[-1:] == ["PHONE-STRESS-RESULT: PASS"], out)

        lines, out = run("", "")
        check("no line of systemd's in this boot: FAIL", lines[-1:] == ["PHONE-STRESS-RESULT: FAIL"], out)
        check("no line of systemd's in this boot: said so",
              "service restarts: unknown (journalctl has no line of systemd's in this boot)" in lines, out)

        # A failure 13 s in: its report ends with the last memory snapshot
        # (about 10 s in), the biggest processes listed, also when that
        # snapshot is still being taken as the run ends.
        lines, out = run(booted, "", "sleep 13", log="2026/12/15 05:00:04 renderer restarted: phone-paint (/usr/lib/phone/renderer)\n",
                         slow="6")
        check("a renderer restart in the Shell's log: FAIL", lines[-1:] == ["PHONE-STRESS-RESULT: FAIL"], out)
        check("a renderer restart: counted", line(lines, "renderer restarts: ") == "renderer restarts: 1", out)
        check("a failure's report: the last snapshot lists the biggest processes",
              any(l.startswith("snapshot at ") for l in lines) and any(l.split(" ")[1:2] == ["kB"] for l in lines) and
              "invalid option" not in out, out)

        # The chat sample's tree in the Shell's group peaks at 301 MB, then a
        # new tree's group starts lower; a scope's tree has no limit.
        chat = os.path.join(cgroup, "system.slice", "phone-stress.service", "app.com.example.chat.web")
        notes = os.path.join(cgroup, "phone-apps.slice", "app-com.example.notes.web-812.scope")
        for group, peak, limit in ((chat, 200, str(384 << 20)), (notes, 100, "max")):
            os.makedirs(group)
            write(os.path.join(group, "memory.current"), f"{30 << 20}\n")
            write(os.path.join(group, "memory.peak"), f"{peak << 20}\n")
            write(os.path.join(group, "memory.max"), limit + "\n")

        def counters(anon, at_max):
            return f'printf "anon {anon << 20}\\nanon_thp 0\\nfile 1\\n" > "{chat}/memory.stat"; ' \
                   f'printf "low 0\\nhigh 0\\nmax {at_max}\\noom 0\\noom_kill 0\\n" > "{chat}/memory.events"'
        subprocess.run(["sh", "-c", counters(120, 3)], check=True)
        during = f'sleep 1; echo {301 << 20} > "{chat}/memory.peak"; {counters(180, 7)}; sleep 4; ' \
                 f'echo {50 << 20} > "{chat}/memory.peak"; {counters(40, 0)}; sleep 4'
        started = "2026/12/16 08:00:01 web process for com.example.chat: pid 812 (memory 384 MB)\n" \
                  "2026/12/16 08:00:05 web process for com.example.chat: frozen without a page\n"
        ended = "2026/12/16 08:00:20 web view com.example.chat/page: its web process ended; in place of the page: x " \
                "(memory peak 384 MB of 384 MB, oom 3, oom_kill 1)\n"
        lines, out = run(booted, "phone-telephonyd 1\n", during, log=started + ended + started.replace("pid 812", "pid 845"))
        shutil.rmtree(os.path.join(cgroup, "system.slice"))
        shutil.rmtree(os.path.join(cgroup, "phone-apps.slice"))
        check("web pages in the run: reported, not judged", lines[-1:] == ["PHONE-STRESS-RESULT: PASS"], out)
        web = line(lines, "web process trees, ") or ""
        check("web pages in the run: the chat sample's tree at its highest sample, of its limit, with its group's counters",
              "com.example.chat 301 MB of 384 MB (anonymous sampled up to 180 MB; at its limit 7 times, OOM kills 0)" in web, out)
        check("web pages in the run: a scope's tree named by its app, with no limit and no counters",
              "com.example.notes 100 MB" in web and "com.example.notes 100 MB " not in web, out)
        check("web pages in the run: started twice, ended under a page once",
              line(lines, "web processes started: ") == "web processes started: com.example.chat 2; ended under a page: 1", out)
        check("web pages in the run: the Shell's lines of the starts, with the memory it gave",
              "2026/12/16 08:00:01 web process for com.example.chat: pid 845 (memory 384 MB)" in lines, out)

    for f in failures:
        print("FAIL:", f)
    print(f"stress-boot-test: {'FAIL' if failures else 'PASS'}")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
