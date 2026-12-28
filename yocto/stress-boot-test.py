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

The groups' memory and swap (made-up cgroup files; the run's service from
a made-up /proc/self/cgroup): the most sampled of the system's services
(system.slice less the run's service), the Shell, the apps and each app's
and its pages' group, a systemd scope's by its app, the apps that swapped
the most first; "not counted" without memory.swap.current. Each whole
round's time from the Shell's lines of its cases. phone.stress-script=
webswitch: webswitch.script's rounds, the sample sites' directory given
to the Shell (--extra-apps). The daemon-reload check over two frozen
scopes (systemd-run and systemctl made up): each group's memory.swap.max
and cgroup.freeze before and after, a reload that sets a scope's swap
back to its property (as systemd may) said as such, a scope that did not
start said as not checked, and both scopes stopped after. On a loaded
machine each step waits for what it reads, and says how long on the
console: scopes 12 s late, their files and processes a second after
their directories; systemd's property in its group 3 s after its answer;
the reload's answer 3 s late. A reload that failed is not checked.
phone.watch-loop=1: the Shell gets PHONE_WATCH_LOOP=1, the report counts
the times its loop stuck and lists its watchdog's lines; without it (or
with 0) neither, the report saying the watchdog was off.

The image's stress.script itself (gallery_checks): its photo and video
cases open their sample through the palette's Go to, each key after the
search once what it acts on is there, and the video case waits 120 s for
the video to play under stress-boot.sh's --timeout-scale, frames after.

    stress-boot-test.py [stress-boot.sh [stress.script]]
"""
import os
import re
import shutil
import signal
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
STRESS_BOOT = os.path.join(HERE, "meta-phone", "recipes-phone", "phone-fw", "files", "stress-boot.sh")
STRESS_FILE = os.path.join(HERE, "meta-phone", "recipes-phone", "phone-fw", "files", "stress.script")

STRESS_SCRIPT = "== home\nwait home 5000\n#round\n== round {n}\nwait round {n} 5000\n== back {n}\nkey home\n"
WEBSWITCH_SCRIPT = "#round\n== site 1 {n}\nwait Sample site 1 · ready 90000\n"
# The run: its arguments into $FAKE_DIR/shell.args, the Shell's log
# $FAKE_LOG in its temporary directory (none with $FAKE_NOLOG),
# $FAKE_DURING (a sh command) while it runs, its output $FAKE_OUT, then its
# steps passed. It ends once the sampler has had time to see the log (5 s
# at most), and takes the directory with it.
PHONE_SHELL = """#!/bin/sh
echo "$*" > "$FAKE_DIR/shell.args"
echo "${PHONE_WEB_MIN_MB-unset}" > "$FAKE_DIR/shell.webmin"
echo "${PHONE_PRESSURE_TRIGGER-unset}" > "$FAKE_DIR/shell.trigger"
echo "${PHONE_WATCH_LOOP-unset}" > "$FAKE_DIR/shell.watchloop"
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
# ("<unit> <n>"), else 0. The scopes of systemd-run below, in
# phone-apps.slice: show -p ControlGroup their group; set-property
# --runtime <scope> MemorySwapMax=infinity sets their property and their
# memory.swap.max to max, the latter $FAKE_PROPERTY_LATE seconds after it
# answered (as systemd does, later on a loaded machine); daemon-reload with
# $FAKE_RELOAD=apply writes each one's property back into its
# memory.swap.max (without, leaves them; =fail, fails), and answers
# $FAKE_RELOAD_LATE seconds late; stop ends their process and removes
# them. Anything else (poweroff) does nothing.
SYSTEMCTL = """#!/bin/sh
scopes="$FAKE_DIR/cgroup/phone.slice/phone-apps.slice"
case $1 in
show)
	for u; do :; done
	if [ "$3" = ControlGroup ]; then
		[ ! -d "$scopes/$u" ] || echo "/phone.slice/phone-apps.slice/$u"
		exit 0
	fi
	n=$(awk -v u="${u%.service}" '$1 == u { print $2 }' "$FAKE_DIR/nrestarts")
	echo "${n:-0}"
	;;
set-property)
	echo max > "$scopes/$3/prop"
	if [ -n "$FAKE_PROPERTY_LATE" ]; then
		(sleep "$FAKE_PROPERTY_LATE"; echo max > "$scopes/$3/memory.swap.max") > /dev/null 2>&1 &
	else
		echo max > "$scopes/$3/memory.swap.max"
	fi
	;;
daemon-reload)
	echo reloaded >> "$FAKE_DIR/reloads"
	[ -z "$FAKE_RELOAD_LATE" ] || sleep "$FAKE_RELOAD_LATE"
	[ "$FAKE_RELOAD" != fail ] || exit 1
	[ "$FAKE_RELOAD" = apply ] || exit 0
	for g in "$scopes"/*.scope; do
		[ ! -e "$g/prop" ] || cp "$g/prop" "$g/memory.swap.max"
	done
	;;
stop)
	shift
	for u; do
		[ -d "$scopes/$u" ] || continue
		kill "$(cat "$scopes/$u/cgroup.procs")" 2>/dev/null
		rm -rf "$scopes/$u"
	done
	;;
esac
exit 0
"""
# systemd-run --scope --unit=<name> --slice=<slice> -p MemorySwapMax=0
# <command>: a group <slice's>/<name>.scope with memory.swap.max 0 (its
# property, prop, too), not frozen, holding the command; none with
# $FAKE_NOSCOPE; with $FAKE_SCOPE_LATE, made that many seconds late, its
# files and its process a second after its directory.
SYSTEMD_RUN = """#!/bin/sh
unit= slice=
while :; do
	case $1 in
	--quiet|--scope) ;;
	--unit=*) unit=${1#--unit=} ;;
	--slice=*) slice=${1#--slice=} ;;
	-p) shift ;;
	*) break ;;
	esac
	shift
done
[ -z "$FAKE_NOSCOPE" ] || exit 1
[ -z "$FAKE_SCOPE_LATE" ] || sleep "$FAKE_SCOPE_LATE"
g="$FAKE_DIR/cgroup/phone.slice/$slice/$unit.scope"
mkdir -p "$g"
[ -z "$FAKE_SCOPE_LATE" ] || sleep 1
echo 0 > "$g/memory.swap.max"
echo 0 > "$g/prop"
echo 0 > "$g/cgroup.freeze"
echo $$ > "$g/cgroup.procs"
exec "$@"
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


def cases(text):
    """A script's cases: each title's steps, without comments."""
    out, title = {}, None
    for l in text.splitlines():
        l = l.strip()
        if l.startswith("== "):
            title = l[3:]
            out[title] = []
        elif title is not None and l and not l.startswith("#"):
            out[title].append(l)
    return out


def gallery_checks(boot, script, check):
    """stress.script's photo and video cases: pressed at once, the keys
    after the palette's search reached the gallery before the palette had
    the video, the second opened the photo the gallery had focused and the
    wait for the video to play ran out on it (5 of 6 runs on the loaded
    cloud host, 2026-12-20). The video case starts from the list's first
    item: Go to lists every item but the focused one. The script's Chinese
    as escapes (scripts/no-chinese.py)."""
    scale = re.search(r"phone-shell --script .*--timeout-scale (\d+)", read(boot))
    check("stress-boot.sh: the Shell's waits scaled (--timeout-scale)", scale is not None, boot)
    found = cases(read(script))
    go_to = "wait-re \u8df3\u5230[\u2502 \\n]+\u793a\u4f8b\uff1a{} 30000"
    closed = "gone \u8df3\u5230 30000"
    playing = "wait \u64ad\u653e\u4e2d "
    for name, title, want in (
            ("photo", "\u770b\u56fe\u7247", ["type /", "type \u6d77\u8fb9", go_to.format("\u6d77\u8fb9"), "key enter", closed,
                                             "key enter", "wait \u793a\u4f8b\uff1a\u6d77\u8fb9 \xb7 30000"]),
            ("video", "\u770b\u89c6\u9891", ["key first", "type /", "type \u6e7f\u5730", go_to.format("\u6e7f\u5730"), "key enter",
                                             closed, "key enter", playing + "30000", "frames 10 60000"])):
        steps = next((s for t, s in found.items() if title in t), [])
        check(f"stress.script's {name} case: each key after the search once the palette's Go to has its sample, "
              "then once the palette is gone", any(steps[i:i + len(want)] == want for i in range(len(steps))), "\n".join(steps))
        wait = next((s for s in steps if s.startswith(playing)), None)
        if name == "video" and scale and wait:
            ms = int(wait[len(playing):]) * int(scale.group(1))
            check(f"stress.script's video case: 120 s for the video to play, not {ms // 1000} s", ms == 120000, wait)


def restart(unit, counter=1):
    """A journal line of systemd's restarting unit now, for $FAKE_DURING."""
    return f'echo "$(date +%s) {unit}.service: Scheduled restart job, restart counter is at {counter}." >> "$FAKE_DIR/journal"'


def write(path, text, mode=0o644):
    with open(path, "w", encoding="utf-8") as f:
        f.write(text)
    os.chmod(path, mode)


def read(path):
    """The file's text, "" when it is not there."""
    try:
        with open(path, encoding="utf-8", errors="replace") as f:
            return f.read()
    except OSError:
        return ""


def copy(script, d):
    """The script with its paths in d; each must be there to be moved, but
    for those an older script lacks, which it reads nothing of then."""
    with open(script, encoding="utf-8") as f:
        text = f.read()
    # The console is a device: a > on it empties nothing, as the file's would.
    text = re.sub(r"(?<!>)> /dev/console", ">> /dev/console", text)
    # /tmp first: d is under it.
    moves = [("/tmp", os.path.join(d, "tmp")),
             ("/proc/cmdline", os.path.join(d, "cmdline")),
             ("/proc/self/cgroup", os.path.join(d, "self-cgroup")),
             ("/proc/sys/vm/swappiness", os.path.join(d, "swappiness")),
             ("/usr/share/phone/", os.path.join(d, "share") + "/"),
             ("/usr/bin/phone-shell", os.path.join(d, "bin", "phone-shell")),
             ("/usr/libexec/phone/console-file", os.path.join(d, "bin", "console-file")),
             ("/dev/console", os.path.join(d, "console")),
             ("/sys/fs/cgroup", os.path.join(d, "cgroup")),
             ("/sys/block/zram0/mm_stat", os.path.join(d, "mm_stat")),
             ("systemctl poweroff", os.path.join(d, "bin", "systemctl") + " poweroff"),
             ("systemctl daemon-reload", os.path.join(d, "bin", "systemctl") + " daemon-reload")]
    older = ("/proc/self/cgroup", "/proc/sys/vm/swappiness", "systemctl daemon-reload")
    for old, new in moves:
        if old not in text:
            if old in older:
                continue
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
                           ("systemd-run", SYSTEMD_RUN), ("journalctl", JOURNALCTL), ("dmesg", DMESG),
                           ("head", HEAD % shutil.which("head")), ("sort", SORT % shutil.which("sort"))):
            write(os.path.join(bindir, name), text, 0o755)
        busybox = shutil.which("busybox")
        if busybox:
            for applet in ("awk", "grep", "sed"):
                os.symlink(busybox, os.path.join(bindir, applet))
        cmdline = "console=ttyAMA0 phone.stress=2\n"
        os.makedirs(os.path.join(d, "share"))
        write(os.path.join(d, "share", "stress.script"), STRESS_SCRIPT)
        write(os.path.join(d, "share", "webswitch.script"), WEBSWITCH_SCRIPT)
        write(os.path.join(d, "self-cgroup"), "0::/system.slice/phone-stress.service/shell\n")
        write(os.path.join(d, "swappiness"), "150\n")
        copied = copy(script, d)
        env = {**os.environ, "PATH": bindir + os.pathsep + os.environ["PATH"], "FAKE_DIR": d}

        # systemd's lines before the run: a boot, one restart of telephonyd's.
        booted = "1 Started phone-telephonyd.service - Phone telephony service.\n" \
                 "1 phone-telephonyd.service: Scheduled restart job, restart counter is at 1.\n"

        def run(journal, nrestarts, during="", out=CALM, log="", nolog=False, slow="", cmd=cmdline, reload="",
                noscope=False, scope_late="", property_late="", reload_late=""):
            write(os.path.join(d, "journal"), journal)
            write(os.path.join(d, "nrestarts"), nrestarts)
            write(os.path.join(d, "cmdline"), cmd)
            write(os.path.join(d, "reloads"), "")
            # A run ended here (below) leaves the check's scopes it never stopped.
            left = os.path.join(cgroup, "phone.slice", "phone-apps.slice")
            for n in os.listdir(left) if os.path.isdir(left) else []:
                if n.startswith("phone-reloadcheck-"):
                    shutil.rmtree(os.path.join(left, n))
            report = os.path.join(d, "console.stress-report.txt")
            if os.path.exists(report):
                os.remove(report)
            # The sampler's last sleep outlives the run: no pipe for it to hold.
            # A run not ended in 120 s is ended with all it started.
            with open(os.path.join(d, "out"), "w") as f:
                p = subprocess.Popen(["sh", copied], stdout=f, stderr=subprocess.STDOUT, start_new_session=True,
                                     env={**env, "FAKE_DURING": during, "FAKE_OUT": out, "FAKE_LOG": log,
                                          "FAKE_NOLOG": "1" if nolog else "", "FAKE_SLOW": slow,
                                          "FAKE_RELOAD": reload, "FAKE_NOSCOPE": "1" if noscope else "",
                                          "FAKE_SCOPE_LATE": scope_late, "FAKE_PROPERTY_LATE": property_late,
                                          "FAKE_RELOAD_LATE": reload_late})
                try:
                    code = p.wait(timeout=120)
                except subprocess.TimeoutExpired:
                    os.killpg(p.pid, signal.SIGKILL)
                    code = f"{p.wait()} (not ended in 120 s)"
            with open(os.path.join(d, "out"), encoding="utf-8", errors="replace") as f:
                log = f.read()
            try:
                with open(report, encoding="utf-8", errors="replace") as f:
                    text = f.read()
            except OSError:
                text = ""
            lines = text.splitlines()
            return lines, f"exit code {code}\n{log}\n{text}"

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
        check("the swap as on the phone: who may swap and the swappiness said",
              line(lines, "swap for: ") == "swap for: the system's services, the Shell and the frozen apps' groups; vm.swappiness 150", out)
        check("no group's files: each group's memory unread, the swap not counted",
              line(lines, "memory by group") == "memory by group, most sampled (MB): system services -, the Shell -, apps -" and
              line(lines, "swap by group") == "swap by group: not counted (the groups have no memory.swap.current)", out)
        check("stress.script's rounds: said, no other apps given to the Shell",
              line(lines, "script: ") == "script: stress.script" and "--extra-apps" not in read(os.path.join(d, "shell.args")), out)
        check("nothing ended for memory: none by the pressure alone, no reasons",
              line(lines, "of them ") == "of them with 15% or more of the memory available (the pressure alone): 0" and
              not any(l.startswith("  ") and "memory" in l for l in lines), out)
        check("no phone.pressure-trigger: the Shell's own mode, none tight for the trigger alone, no line of it said",
              read(os.path.join(d, "shell.trigger")).strip() == "unset" and
              line(lines, "of them tight ") == "of them tight for the pressure trigger alone: 0" and
              line(lines, "memory pressure trigger") == "memory pressure trigger: none (the Shell's log has no line of it)", out)
        check("no phone.watch-loop: the Shell runs no loop watchdog, the report says it was off",
              read(os.path.join(d, "shell.watchloop")).strip() == "unset" and
              line(lines, "the loop's watchdog") == "the loop's watchdog: off (phone.watch-loop=1 turns it on)", out)
        check("no whole round's case finished: said",
              line(lines, "round times ") == "round times (s, each whole round's cases): no whole round", out)
        scopes = os.path.join(cgroup, "phone.slice", "phone-apps.slice")
        check("daemon-reload leaving the frozen scopes as they were: each one's swap and freezer before and after",
              line(lines, "daemon-reload ") == "daemon-reload over frozen app scopes: written into the group, as the Shell does: "
              "memory.swap.max max -> max, cgroup.freeze 1 -> 1; set through systemd (MemorySwapMax=infinity): "
              "memory.swap.max max -> max, cgroup.freeze 1 -> 1", out)
        check("daemon-reload: run once, both scopes stopped after",
              read(os.path.join(d, "reloads")) == "reloaded\n" and os.path.isdir(scopes) and
              not any(n.startswith("phone-reloadcheck-") for n in os.listdir(scopes)), out)

        # The groups' memory and swap: half at the start, all of it a second
        # in, half again three seconds after. Each child written before its
        # parent going up and after it going down: no sample sees more than
        # all of it. The system's services are system.slice less the run's
        # service (/proc/self/cgroup: its shell group), the apps the service
        # less the Shell; a scope's by its app; an app that swapped nothing
        # not listed. The rounds' times: a case before them, two a round.
        svc = os.path.join(cgroup, "system.slice", "phone-stress.service")
        groups = [(os.path.join(svc, "shell"), 100, 1), (os.path.join(svc, "app.com.example.chat"), 150, 5),
                  (os.path.join(svc, "app.com.example.chat.web"), 50, 2), (os.path.join(svc, "app.com.example.calc"), 10, 0),
                  (os.path.join(scopes, "app-com.example.notes-812.scope"), 20, 0.5), (svc, 300, 8),
                  (os.path.join(cgroup, "system.slice"), 400, 10)]

        def fill(part):
            return "; ".join(f'echo {int(m * part * 1048576)} > "{g}/memory.current"; '
                             f'echo {int(s * part * 1048576)} > "{g}/memory.swap.current"'
                             for g, m, s in (groups if part == 1 else groups[::-1]))
        for g, _, _ in groups:
            os.makedirs(g, exist_ok=True)
        subprocess.run(["sh", "-c", fill(0.5)], check=True)
        cases = "PASS  home  (2.0s)\nPASS  round 1  (3.5s)\nFAIL  back 1  (1.5s)\nPASS  round 2  (4.0s)\n"
        lines, out = run(booted, "phone-telephonyd 1\n", f"sleep 1; {fill(1)}; sleep 3; {fill(0.5)}; sleep 3",
                         out=CALM + cases, noscope=True)
        shutil.rmtree(os.path.join(cgroup, "system.slice"))
        shutil.rmtree(os.path.join(scopes, "app-com.example.notes-812.scope"))
        check("the groups' memory and swap: reported, not judged", lines[-1:] == ["PHONE-STRESS-RESULT: PASS"], out)
        check("the groups' memory: the most sampled of the system's services, the Shell and the apps",
              line(lines, "memory by group") == "memory by group, most sampled (MB): system services 100, the Shell 100, apps 200", out)
        check("the groups' swap: the most sampled, the apps that swapped by their group, the most first",
              line(lines, "swap by group") == "swap by group, most sampled (MB): system services 2.0, the Shell 1.0, apps 7.0 "
              "(com.example.chat 5.0, com.example.chat.web 2.0, com.example.notes 0.5)", out)
        check("the rounds' times: each whole round's cases summed, the case before them left out",
              line(lines, "round times ") == "round times (s, each whole round's cases): 5.0, 5.0", out)
        check("the groups' samples for the host: a console file of them",
              "shell 102400 1024" in read(os.path.join(d, "console.stress-groups.txt")) and
              read(os.path.join(d, "console.stress-mem.txt")) != "", out)
        check("a scope for the daemon-reload check that did not start: not checked, no reload",
              line(lines, "daemon-reload ") == "daemon-reload over frozen app scopes: not checked "
              "(the scope phone-reloadcheck-file did not start, or has no memory.swap.max)" and
              read(os.path.join(d, "reloads")) == "", out)

        # The switching run: webswitch.script's rounds, the sample sites'
        # manifests given to the Shell; a daemon-reload that writes the
        # scope's property back over what was written into its group.
        lines, out = run(booted, "phone-telephonyd 1\n", out=CALM + "PASS  site 1 1  (12.0s)\n",
                         cmd="console=ttyAMA0 phone.stress=2 phone.stress-script=webswitch\n", reload="apply")
        sites = os.path.join(d, "share", "examples", "websites")
        check("phone.stress-script=webswitch: its script and the sites' directory said",
              line(lines, "script: ") == f"script: webswitch.script, apps from {sites}", out)
        check("phone.stress-script=webswitch: the sites' directory given to the Shell, the script's rounds run",
              f"--extra-apps {sites} " in read(os.path.join(d, "shell.args")) and
              "== site 1 2\n" in read(os.path.join(d, "tmp", "stress.script")), out)
        check("phone.stress-script=webswitch: a round a case",
              line(lines, "round times ") == "round times (s, each whole round's cases): 12.0, 1.0", out)
        check("daemon-reload writing the scope's property back: the group's swap said closed again, systemd's kept open",
              line(lines, "daemon-reload ") == "daemon-reload over frozen app scopes: written into the group, as the Shell does: "
              "memory.swap.max max -> 0, cgroup.freeze 1 -> 1; set through systemd (MemorySwapMax=infinity): "
              "memory.swap.max max -> max, cgroup.freeze 1 -> 1", out)

        # The daemon-reload check on a loaded machine (2026-12-21: the cloud
        # host at load 45-50): each step waits for what it reads and says
        # how long on the console. The scopes 12 s late, their files and
        # processes a second after their directories: the check gave up after
        # 10 s, and took a directory for the scope. systemd's property in its
        # group 3 s after its answer and the reload's answer 3 s late: the
        # check read the group at once.
        def waited(what):
            m = re.search(r"^phone-stress: daemon-reload check: the scopes up after ([0-9.]+) s, MemorySwapMax=infinity "
                          r"in its group after ([0-9.]+) s, the reload answered after ([0-9.]+) s$",
                          read(os.path.join(d, "console")), re.M)
            return float(m.group(what)) if m else -1
        unchanged = "daemon-reload over frozen app scopes: written into the group, as the Shell does: memory.swap.max " \
                    "max -> max, cgroup.freeze 1 -> 1; set through systemd (MemorySwapMax=infinity): memory.swap.max " \
                    "max -> max, cgroup.freeze 1 -> 1"
        write(os.path.join(d, "console"), "")
        lines, out = run(booted, "phone-telephonyd 1\n", scope_late="12")
        check("daemon-reload with the scopes 12 s late, their processes a second after their groups: waited for, checked",
              line(lines, "daemon-reload ") == unchanged and waited(1) >= 13, out + "\nconsole: " + read(os.path.join(d, "console")))
        check("daemon-reload with the scopes late: run once, both scopes stopped after",
              read(os.path.join(d, "reloads")) == "reloaded\n" and
              not any(n.startswith("phone-reloadcheck-") for n in os.listdir(scopes)), out)
        write(os.path.join(d, "console"), "")
        lines, out = run(booted, "phone-telephonyd 1\n", reload="apply", property_late="3", reload_late="3")
        check("daemon-reload with systemd's property in its group 3 s after its answer, the reload's answer 3 s late: "
              "each waited for, the group's swap said closed again, systemd's kept open",
              line(lines, "daemon-reload ") == "daemon-reload over frozen app scopes: written into the group, as the Shell does: "
              "memory.swap.max max -> 0, cgroup.freeze 1 -> 1; set through systemd (MemorySwapMax=infinity): "
              "memory.swap.max max -> max, cgroup.freeze 1 -> 1" and waited(2) >= 3 and waited(3) >= 3,
              out + "\nconsole: " + read(os.path.join(d, "console")))
        lines, out = run(booted, "phone-telephonyd 1\n", reload="fail")
        check("a daemon-reload that failed: not checked, both scopes stopped after",
              line(lines, "daemon-reload ") == "daemon-reload over frozen app scopes: not checked (the daemon-reload exited with 1)" and
              read(os.path.join(d, "reloads")) == "reloaded\n" and
              not any(n.startswith("phone-reloadcheck-") for n in os.listdir(scopes)), out)

        # phone.stress-swap=apps: a system service's group and the Shell's
        # kept out of the swap, the run's service (the apps') left open;
        # swappiness-80: vm.swappiness 80, the groups left as they are.
        svc = os.path.join(cgroup, "system.slice", "phone-stress.service")
        other = os.path.join(cgroup, "system.slice", "phone-mediad.service")
        held = (other, svc, os.path.join(svc, "shell"))
        for g in held:
            os.makedirs(g, exist_ok=True)
            write(os.path.join(g, "memory.swap.max"), "max\n")
        lines, out = run(booted, "phone-telephonyd 1\n", cmd="console=ttyAMA0 phone.stress=2 phone.stress-swap=apps\n")
        check("phone.stress-swap=apps: the system's services and the Shell at 0, the apps' service open, said",
              [read(os.path.join(g, "memory.swap.max")).strip() for g in held] == ["0", "max", "0"] and
              line(lines, "swap for: ") == "swap for: the apps' groups only (phone.stress-swap=apps: the system's services "
              "and the Shell at memory.swap.max 0); vm.swappiness 150", out)
        for g in held:
            write(os.path.join(g, "memory.swap.max"), "max\n")
        lines, out = run(booted, "phone-telephonyd 1\n", cmd="console=ttyAMA0 phone.stress=2 phone.stress-swap=swappiness-80\n")
        check("phone.stress-swap=swappiness-80: vm.swappiness 80, every group left as it was",
              read(os.path.join(d, "swappiness")).strip() == "80" and
              [read(os.path.join(g, "memory.swap.max")).strip() for g in held] == ["max", "max", "max"] and
              line(lines, "swap for: ") == "swap for: the system's services, the Shell and the frozen apps' groups; "
              "vm.swappiness 80", out)
        shutil.rmtree(os.path.join(cgroup, "system.slice"))
        write(os.path.join(d, "swappiness"), "150\n")

        # The Shell's log, which phone-shell removes with its temporary
        # directory, has what the low-memory killer and the limits ended.
        ended = "2026/12/16 08:01:01 memory tight (available 300000 of 968000 kB, psi 12.0, stalled 15.0% since the last " \
                "check): ending the pages of background app com.example.chat\n" \
                "2026/12/16 08:01:02 memory low (available 80000 of 968000 kB, 20000 more compressing frozen apps, psi 25.0, " \
                "stalled 30.0% since the last check): ending background app com.phone.gallery (frozen)\n" \
                "2026/12/16 08:01:02 com.phone.gallery: tombstone with 2 pages, 120 bytes of state\n" \
                "2026/12/16 08:01:09 app com.example.big: killed for its memory limit (256 MB)\n" \
                "2026/12/16 08:01:30 com.phone.gallery: started again from its tombstone, ended 28s ago\n"
        write(os.path.join(d, "mm_stat"), f"{300 << 20} {90 << 20} {100 << 20} 0 {120 << 20} 2048 0 12 12\n")
        lines, out = run(booted, "phone-telephonyd 1\n", log=ended)
        os.remove(os.path.join(d, "mm_stat"))
        check("background pages and an app ended, an app at its limit: PASS", lines[-1:] == ["PHONE-STRESS-RESULT: PASS"], out)
        check("background pages and an app ended: counted from the Shell's log",
              line(lines, "low-memory killer: ") == "low-memory killer: 1 background pages and 1 background apps ended", out)
        check("background pages and an app ended: the pages with 31% available ended by the pressure alone, "
              "each end's line from the Shell's log",
              line(lines, "of them ") == "of them with 15% or more of the memory available (the pressure alone): 1" and
              "  " + ended.splitlines()[1] in lines and "  " + ended.splitlines()[0] in lines, out)
        check("an app started again from its tombstone: counted from the Shell's log",
              line(lines, "apps started again ") == "apps started again from their tombstones: 1", out)
        check("zram: what it holds, in how much memory, the most",
              line(lines, "zram ") == "zram at the end: 300 MB of pages in 100 MB of memory (at most 120 MB)", out)
        check("an app at its limit: counted from the Shell's log",
              line(lines, "apps killed at their own memory limit: ") == "apps killed at their own memory limit: 1; kernel OOM kills outside them: 0", out)
        check("the Shell's log: its lines", line(lines, "the Shell's log: ") == "the Shell's log: 5 lines", out)
        check("no phone.web-min-mb: the Shell's own least for pages, nothing refused, no last step",
              read(os.path.join(d, "shell.webmin")).strip() == "unset" and
              line(lines, "web pages refused ") == "web pages refused for the phone's memory: 0" and
              line(lines, "the last step: ") == "the last step: 0 foreground pages ended", out)

        # phone.pressure-trigger=<mode>: given to the Shell, its line at the
        # start said with it; the ends the trigger alone made tight counted.
        armed = "2026/12/22 08:00:00 memory pressure trigger on /sys/fs/cgroup/system.slice/phone-stress.service/" \
                "memory.pressure: some 100ms in 1s, which makes memory tight under 25% available " \
                "(PHONE_PRESSURE_TRIGGER=tight-under-25)\n" \
                "2026/12/22 08:00:00 memory pressure trigger on /sys/fs/cgroup/system.slice/phone-stress.service/" \
                "memory.pressure: full 25% of 10s, the last step from outside the loop\n"
        ended = "2026/12/22 08:01:01 memory tight (available 240000 of 968000 kB, psi 0.5, stalled 0.3% since the last " \
                "check, tight for the pressure trigger alone): ending the pages of background app com.example.chat\n" \
                "2026/12/22 08:01:04 memory tight (available 130000 of 968000 kB, psi 2.0, stalled 1.0% since the last " \
                "check, the pressure trigger fired): ending background app com.phone.gallery (frozen)\n"
        lines, out = run(booted, "phone-telephonyd 1\n", log=armed + ended,
                         cmd="console=ttyAMA0 phone.stress=2 phone.pressure-trigger=tight-under-25\n")
        check("phone.pressure-trigger=tight-under-25: given to the Shell, its trigger's line said with the parameter",
              read(os.path.join(d, "shell.trigger")).strip() == "tight-under-25" and
              line(lines, "memory pressure trigger") == armed.splitlines()[0].split(" ", 2)[2] +
              "; phone.pressure-trigger=tight-under-25", out)
        check("phone.pressure-trigger: the end the trigger alone made tight counted, the other not",
              line(lines, "low-memory killer: ") == "low-memory killer: 1 background pages and 1 background apps ended" and
              line(lines, "of them ") == "of them with 15% or more of the memory available (the pressure alone): 1" and
              line(lines, "of them tight ") == "of them tight for the pressure trigger alone: 1" and
              "  " + ended.splitlines()[0] in lines, out)

        # phone.watch-loop=1: the Shell runs its loop watchdog; the report
        # counts the times the loop stuck and lists the watchdog's lines,
        # and the stuck watch's line with the last step's, as before.
        held = "the loop's goroutine [runnable] encoding/json.Marshal < wire.(*Conn).SendFiles < shell.(*webProc).send"
        watched = f"2026/12/22 09:00:00 loop: has not turned for 5s; {held}; finding it took 2.4s and 31 major page faults\n" \
                  f"2026/12/22 09:00:09 loop: still has not turned after 10s; {held}; " \
                  "112 major page faults of the Shell's since the last dump; finding it took 9.8s and 140 major page faults\n" \
                  "2026/12/22 09:00:07 memory: every task waited on memory together 25% of 10s or more and the Shell's " \
                  "loop made no memory check for 11.0 s: ending the pages of foreground app com.example.chat from outside " \
                  "the loop\n" \
                  "2026/12/22 09:00:19 loop: turned again after 14s; 30 major page faults of the Shell's since the last dump\n" \
                  "2026/12/22 09:01:00 loop: has not turned for 6s; the loop's goroutine [runnable] shell.(*Core).Render; " \
                  "finding it took 0.01s and 0 major page faults\n" \
                  "2026/12/22 09:01:02 loop: turned again after 7s; 4 major page faults of the Shell's since the last dump\n"
        lines, out = run(booted, "phone-telephonyd 1\n", log=watched, cmd="console=ttyAMA0 phone.stress=2 phone.watch-loop=1\n")
        said = [l for l in watched.splitlines() if " loop: " in l]
        check("phone.watch-loop=1: given to the Shell, the times its loop stuck counted, the watchdog's lines listed",
              read(os.path.join(d, "shell.watchloop")).strip() == "1" and
              line(lines, "the loop's watchdog") == "the loop's watchdog (phone.watch-loop=1): the loop stuck 2 times" and
              all("  " + l in lines for l in said) and len(said) == 5, out)
        check("phone.watch-loop=1: the stuck watch's line with the last step's",
              line(lines, "the last step: ") == "the last step: 1 foreground pages ended" and
              "  " + watched.splitlines()[2] in lines, out)
        lines, out = run(booted, "phone-telephonyd 1\n", cmd="console=ttyAMA0 phone.stress=2 phone.watch-loop=0\n")
        check("phone.watch-loop=0: no loop watchdog",
              read(os.path.join(d, "shell.watchloop")).strip() == "unset" and
              line(lines, "the loop's watchdog") == "the loop's watchdog: off (phone.watch-loop=1 turns it on)", out)

        # A run stuck in reclaim never gets to its report: every 10 s the
        # sample goes to the console, with the apps' group's pressure and the
        # Shell's last low-memory line (the Shell waits up to 40 s for the
        # first: on a busy host the sample's processes start late). The last
        # step's ends and the pages refused for the phone's memory are
        # counted; phone.web-min-mb is the Shell's least for pages.
        svc = os.path.join(cgroup, "system.slice", "phone-stress.service")
        os.makedirs(svc)
        write(os.path.join(svc, "memory.pressure"),
              "some avg10=12.50 avg60=1.00 avg300=0.00 total=5\nfull avg10=3.25 avg60=0.00 avg300=0.00 total=2\n")
        last = "2026/12/21 08:00:10 memory low (available 9000 of 496000 kB, psi 80.0, stalled 85.0% since the last check), " \
               "every task waited on memory together 62% of the last 10.0 s, nothing else left to end: " \
               "ending the pages of foreground app com.example.chat"
        refused = "2026/12/21 08:00:12 web process for com.example.chat: not started: MemTotal 485 MB, pages need 700 MB " \
                  "(PHONE_WEB_MIN_MB)"
        # The console taken once the sample (about 10 s in, later on a loaded
        # host) and two pressure lines are on it, 90 s at most.
        seen = 'i=0; until grep -q "s: available" "$FAKE_DIR/console" && ' \
               '[ "$(grep -c "psi at" "$FAKE_DIR/console")" -ge 2 ] || [ $i -ge 900 ]; do sleep 0.1; i=$((i + 1)); done; ' \
               'cp "$FAKE_DIR/console" "$FAKE_DIR/console.live"'
        write(os.path.join(d, "console"), "")
        lines, out = run(booted, "phone-telephonyd 1\n", seen,
                         log=f"{last}\n{refused}\n", cmd="console=ttyAMA0 phone.stress=2 phone.web-min-mb=700\n")
        shutil.rmtree(os.path.join(cgroup, "system.slice"))
        live = read(os.path.join(d, "console.live"))
        check("the sample on the console while the run goes on: the memory, both pressures, the Shell's last line",
              live.startswith("phone-stress: ") and "s: available " in live and "memory pressure (avg10, %) some " in live and
              "the apps' group some 12.50 full 3.25; memory: system " in live and
              f"; the Shell's last low-memory line: {last}\n" in live, out + "\nconsole: " + live)
        psi = [x for x in live.splitlines() if x.startswith("phone-stress: psi at ")]
        check("the pressure lines on the console every 5 s, read by the shell itself: the root's, the apps' group's whole",
              len(psi) >= 2 and all(" s: root" in x for x in psi) and
              psi[0].endswith("; the apps' group some avg10=12.50 avg60=1.00 avg300=0.00 total=5, "
                              "full avg10=3.25 avg60=0.00 avg300=0.00 total=2"), out + "\nconsole: " + live)
        check("the apps' group's pressure: the most sampled",
              line(lines, "pressure of the apps' group") == "pressure of the apps' group (avg10, %): some up to 12.5, full up to 3.25", out)
        check("the last step: counted, its line from the Shell's log, not among the background ends",
              line(lines, "the last step: ") == "the last step: 1 foreground pages ended" and "  " + last in lines and
              line(lines, "low-memory killer: ") == "low-memory killer: 0 background pages and 0 background apps ended", out)
        check("phone.web-min-mb=700: given to the Shell, the pages it refused counted with its line",
              read(os.path.join(d, "shell.webmin")).strip() == "700" and
              line(lines, "web pages refused ") == "web pages refused for the phone's memory: 1 (phone.web-min-mb=700)" and
              "  " + refused in lines, out)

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

    gallery_checks(script, sys.argv[2] if len(sys.argv) > 2 else STRESS_FILE, check)
    for f in failures:
        print("FAIL:", f)
    print(f"stress-boot-test: {'FAIL' if failures else 'PASS'}")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
