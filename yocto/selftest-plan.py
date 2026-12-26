#!/usr/bin/env python3
"""Which parts of the boot selftest each emulator of a parallel run boots
with (yocto/qemu-selftest.sh). The scenario's parts are its "#part <name>"
lines (shell/selftest.script, then shell/cts.script); a part's weight is
how long its cases took when they last ran (their seconds in the last
run's compatibility reports, or on its console where a machine handed no
report over, cut off or broken; else in the runs' before it, kept beside
the run's directory: a run of a few cases, ONLY=, leaves the others' as
they were), a case without one by its lines at that pace. The parts go
heaviest first to the machine with the least so far, the fd store check
among them as a part of a minute (it runs after the cases). A machine's
plan is its parts' weights and the boot and end every machine has.

As many machines as parts, at most one per 3 processors and one per 3 GiB
of memory (each is 4 emulated processors and 2 GiB; under TCG one uses a
processor and a half on average), unless PHONE_SELFTEST_VMS says; 1 is the
whole scenario in one boot, as before the parts. Of those, the fewest that
end as soon as all of them would: light parts share a machine rather than
add an emulator to the load; with fewer machines than that, all of them.

  selftest-plan.py <selftest.script> <cts.script> <last run's dir> [--vms N | --only] [--extra <file>...]

prints a line per machine: the seconds after which qemu-selftest.sh cuts it
off as hung (LIMIT_TIMES its plan, at least LIMIT_FLOOR), its plan in
seconds, its parts, comma-separated, and 1 where the fd store check runs (0
elsewhere); for one machine, the whole scenario, the limit and the plan
only. --only, a run of the cases ONLY= selects: one machine, cut off after
ONLY_LIMIT seconds, its plan 0 (unknown). What it decided goes to stderr.

--extra, last: a product's own parts (make yocto-selftest SELFTEST_EXTRA=),
after the scenario's and planned as they are, the files in that order; each
is refused, and nothing planned, unless phone-shell --extra would take it
(shell.ExtraParts): nothing but comments before its first "#part" line, no
step before a part's first case, parts named as none of the scenario's (in
lower-case letters, digits, - and _: the boot's phone.selftest-parts), each
case named once in all, and each case's first step a require-app, so that
an image without the product's app skips it.

  selftest-plan.py --machines <selftest.script> <cts.script> [--extra <file>...]

prints how many machines this computer takes (the Makefile asks outside
kas-container, whose rootless podman hides the user's memory limit).
"""
import glob
import importlib.util
import json
import math
import os
import re
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
PART = "#part "
PART_NAME = re.compile(r"^[a-z0-9_-]+$")
REQUIRE_APP = "require-app "
CPUS_PER_VM = 3
MEM_PER_VM = 3 << 30
# Seconds per script line where no run says better (2026-11-25: 1936 s of
# cases in 10223 lines).
PACE = 0.19
FDSTORE_S = 60
SHARE_SLACK = 0.2
# Outside the cases: the boot to the first (55 s with two machines on the
# 8-processor host, 2026-12-05), and after the last the report and
# snapshots handed over the console and the power-off (51 s after 39 cases).
BOOT_S = 60
END_S = 60
# A machine planned at 1933 s ran 2405 s (2026-12-05: its cases 16% slower
# than in the run before, a part's never measured), and the emulated clock
# falls behind on a busy shared host (915 s of guest time in 1200 s,
# 2026-11-16).
LIMIT_TIMES = 2
LIMIT_FLOOR = 1200
ONLY_LIMIT = 2400
# A case's result line on the console (shell/headless.go), the reason of a
# skip on the line under it.
CONSOLE_LINE = re.compile(r"^\[ *[0-9.]+\] selftest-boot\.sh\[[0-9]+\]: (.*)$")
RESULT = re.compile(r"^(PASS|FAIL|SKIP)  (.*)  \(([0-9.]+)s\)$")
NOT_RUN = ("not selected", "needs the case before it")


def load_jobs():
    spec = importlib.util.spec_from_file_location("yocto_jobs", os.path.join(HERE, "..", "scripts", "yocto-jobs.py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def parts_of(paths):
    """The parts in the order they first appear, and each case's part and
    step lines, by case name."""
    order, cases, part, case = [], {}, None, None
    for path in paths:
        with open(path, encoding="utf-8") as f:
            for line in f:
                t = line.strip()
                if t.startswith(PART):
                    part, case = t[len(PART):].strip(), None
                    if part not in order:
                        order.append(part)
                elif t.startswith("== "):
                    if part is None:
                        sys.exit(f"{path}: a case before the first {PART.strip()} line")
                    case = t[3:]
                    cases[case] = [part, 0]
                elif t and not t.startswith("#") and case:
                    cases[case][1] += 1
    return order, cases


def extra_parts(paths, order, cases):
    """The scenario's parts and cases (parts_of) with a product's own
    parts after them (--extra), each file refused as the module's
    docstring says, naming the file and line."""
    order, cases, scenario = list(order), dict(cases), set(order)
    for path in paths:
        part = case = None
        first = False

        def no_steps():
            sys.exit(f"{path}: case {case!r} has no steps: its first must be {REQUIRE_APP.strip()}")

        with open(path, encoding="utf-8") as f:
            lines = f.read().split("\n")
        for n, line in enumerate(lines, 1):
            t, at = line.strip(), f"{path}:{n}"
            if t.startswith(PART):
                if first:
                    no_steps()
                part, case = t[len(PART):].strip(), None
                if not PART_NAME.match(part):
                    sys.exit(f"{at}: part {part!r}: a part's name is lower-case letters, digits, - and _")
                if part in scenario:
                    sys.exit(f"{at}: part {part!r} is one of the scenario's")
                if part not in order:
                    order.append(part)
                continue
            if not t or t.startswith("#"):
                continue
            if part is None:
                sys.exit(f"{at}: {t!r} before the first {PART.strip()} line")
            if t.startswith("== "):
                if first:
                    no_steps()
                case, first = t[3:], True
                if case in cases:
                    sys.exit(f"{at}: case {case!r} is the scenario's or another before it")
                cases[case] = [part, 0]
                continue
            if case is None:
                sys.exit(f"{at}: {t!r} before the first case of part {part!r}")
            if first and not (t.startswith(REQUIRE_APP) and t[len(REQUIRE_APP):].strip()):
                sys.exit(f"{at}: case {case!r} begins with {t!r}: a product's case begins with {REQUIRE_APP}<app-id>")
            first = False
            cases[case][1] += 1
        if first:
            no_steps()
        if part is None:
            sys.exit(f"{path}: no {PART.strip()} line: nothing to add")
    return order, cases


def last_seconds(run_dir):
    """Each case's seconds in the last run's compatibility reports, or on
    the console of a machine that handed none over; a case skipped for the
    emulator counts as it took, one left out by ONLY= or after a failure
    before it (shell/headless.go's notSelected and previousFailed) as if it
    had not run."""
    took = {}
    for vm in glob.glob(os.path.join(run_dir, "*", "")):
        try:
            with open(os.path.join(vm, "cts-device.json"), encoding="utf-8") as f:
                report = json.load(f)
        except (OSError, ValueError):
            took.update(console_seconds(os.path.join(vm, "console.log")))
            continue
        for c in report.get("cases") or []:
            if c.get("status") == "SKIP" and c.get("message", "").startswith(NOT_RUN):
                continue
            took[c["name"]] = float(c.get("seconds", 0))
    return took


def console_seconds(path):
    """Each case's seconds on its result line on a machine's console; a
    skip without a reason under it was not selected."""
    took, skipped = {}, None
    try:
        with open(path, encoding="utf-8", errors="replace") as f:
            lines = f.read().replace("\r", "").splitlines()
    except OSError:
        return took
    for line in lines:
        m = CONSOLE_LINE.match(re.sub(r"\x1b\[[0-9;]*m", "", line))
        if not m:
            continue
        text = m.group(1)
        if skipped:
            why = text[2:] if text.startswith("  ") else NOT_RUN[0]
            if not why.startswith(NOT_RUN):
                took[skipped[0]] = skipped[1]
            skipped = None
        r = RESULT.match(text)
        if r and r.group(1) == "SKIP":
            skipped = (r.group(2), float(r.group(3)))
        elif r:
            took[r.group(2)] = float(r.group(3))
    return took


def kept_path(run_dir):
    return os.path.normpath(run_dir) + ".seconds.json"


def known_seconds(run_dir):
    """Each case's seconds when it last ran: the last run's (last_seconds),
    else those kept from the runs before it; what it returns is kept for
    the next run."""
    try:
        with open(kept_path(run_dir), encoding="utf-8") as f:
            took = {str(k): float(v) for k, v in json.load(f).items()}
    except (OSError, ValueError, AttributeError, TypeError):
        took = {}
    took.update(last_seconds(run_dir))
    try:
        with open(kept_path(run_dir), "w", encoding="utf-8") as f:
            json.dump(took, f, ensure_ascii=False, sort_keys=True)
    except OSError:
        pass
    return took


def weights(order, cases, took):
    known = [(took[n], c[1]) for n, c in cases.items() if n in took]
    lines = sum(l for _, l in known)
    pace = sum(s for s, _ in known) / lines if lines else PACE
    w = {p: 0.0 for p in order}
    for name, (part, n) in cases.items():
        w[part] += took.get(name, n * pace)
    return w


def machines(n_parts, cpus, memory):
    return max(1, min(n_parts, cpus // CPUS_PER_VM, memory // MEM_PER_VM))


def limit(planned):
    return max(LIMIT_FLOOR, math.ceil(LIMIT_TIMES * planned))


def plan(order, w, n):
    """The parts of each of n machines, in the script's order, and which
    one runs the fd store check."""
    load, bins, fd = [0.0] * n, [[] for _ in range(n)], 0
    items = [(w[p], order.index(p), p) for p in order] + [(FDSTORE_S, len(order), None)]
    for s, _, p in sorted(items, key=lambda t: (-t[0], t[1])):
        i = load.index(min(load))
        if p is None:
            fd = i
        else:
            bins[i].append(p)
        load[i] += s
    return [sorted(b, key=order.index) for b in bins], fd, load


def fewest(order, w, n):
    """The plan on the fewest of n machines that ends as soon as n would:
    a machine more only adds an emulator to the processors' load. A machine
    with more than one part keeps SHARE_SLACK of the longest free: the
    weights are one run's, and on a busy host one case took three times as
    long as in the run before (2026-11-25). Where parts must share the n
    machines beyond that slack, the plan on all n."""
    longest = max(plan(order, w, n)[2])
    for m in range(1, n):
        bins, fd, load = plan(order, w, m)
        if all(l <= (longest if len(b) == 1 else (1 - SHARE_SLACK) * longest) for b, l in zip(bins, load)):
            return bins, fd, load
    return plan(order, w, n)


def main(argv):
    args = argv[1:]
    vms = os.environ.get("PHONE_SELFTEST_VMS", "")
    if "--vms" in args:
        i = args.index("--vms")
        vms = args[i + 1]
        del args[i : i + 2]
    count = "--machines" in args
    if count:
        args.remove("--machines")
    only = "--only" in args
    if only:
        args.remove("--only")
    extra = []
    if "--extra" in args:
        i = args.index("--extra")
        extra = args[i + 1:]
        del args[i:]
        if not extra:
            sys.exit("--extra: no file")
    if len(args) != (2 if count else 3):
        sys.exit(__doc__)
    order, cases = parts_of(args[:2])
    if extra:
        ours = len(order)
        order, cases = extra_parts(extra, order, cases)
        print(f"selftest-plan: a product's parts (--extra): {', '.join(order[ours:])}", file=sys.stderr)
    jobs = load_jobs()
    cpus = jobs.processors()
    known = [m for m in (jobs.mem_total(), jobs.cgroup_limit()) if m]
    memory = min(known) if known else MEM_PER_VM
    if count:
        print(machines(len(order), cpus, memory))
        return 0
    took = known_seconds(args[2])
    if only:
        print(f"selftest-plan: 1 machine, the cases ONLY= selects, cut off after {ONLY_LIMIT} s", file=sys.stderr)
        print(f"{ONLY_LIMIT} 0")
        return 0
    if vms:
        if not vms.isdigit() or int(vms) < 1:
            sys.exit(f"PHONE_SELFTEST_VMS={vms}: a number of machines, 1 or more")
        n, why = min(int(vms), len(order)), f"PHONE_SELFTEST_VMS={vms}"
    else:
        n = machines(len(order), cpus, memory)
        why = f"{cpus} processors, {jobs.gib(memory)} of memory: at most one per {CPUS_PER_VM} processors and {jobs.gib(MEM_PER_VM)}"
    w = weights(order, cases, took)
    source = f"the runs' {len(took)} cases" if took else f"the lines at {PACE} s each"
    if n == 1:
        planned = round(sum(w.values()) + FDSTORE_S + BOOT_S + END_S)
        print(f"selftest-plan: 1 machine, the whole scenario ({why}), about {planned} s by {source}, "
              f"cut off after {limit(planned)} s", file=sys.stderr)
        print(f"{limit(planned)} {planned}")
        return 0
    bins, fd, load = fewest(order, w, n)
    fewer = f", {len(bins)} of them end as soon" if len(bins) < n else ""
    print(f"selftest-plan: {n} machines for {len(order)} parts ({why}{fewer}); weights from {source}", file=sys.stderr)
    for i, b in enumerate(bins):
        planned = round(load[i] + BOOT_S + END_S)
        print(f"selftest-plan:   vm{i + 1}: {','.join(b)}{' + fd store' if i == fd else ''}, about {planned} s, "
              f"cut off after {limit(planned)} s", file=sys.stderr)
        print(f"{limit(planned)} {planned} {','.join(b)} {int(i == fd)}")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
