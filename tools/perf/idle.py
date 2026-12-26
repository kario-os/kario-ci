#!/usr/bin/env python3
"""Wake-ups with the screen off, against a budget (28-battery.md §3).

A thread's voluntary context switches count the sleeps it woke from; a
process's wake-ups are its threads' together. With the screen off and the
phone awake (the seconds after each wake, a board that cannot suspend, a
trusted computer keeping it awake) each one takes a CPU out of its idle
state.

  tools/perf/idle.py count --secs S [--tree PID] [--budget FILE] [--proc DIR]
      Counts the wake-ups of every process (or of PID and its descendants)
      over S seconds and prints them a minute each, most first, each against
      the budget's line for it, then the processes the budget judges
      together. Exit status: 0 within the budget, 1 over it, 2 on an error.

  tools/perf/idle.py check BEFORE AFTER --secs S [--budget FILE]
      The same from two snapshots taken S seconds apart elsewhere, a line
      "pid wake-ups comm" a process (the kit's wakeups step on a phone).

The budget (idle-budget.txt beside this file) has a line a process name: a
pattern (fnmatch, against the process's comm, the first 15 bytes of its
name) and the wake-ups a minute it may take at most, or "-" for one not
judged; the first line that matches is the one. "total N" holds the judged
processes together. A process the budget does not name is listed, not
judged.
"""
import argparse
import fnmatch
import os
import sys
import time

HERE = os.path.dirname(os.path.abspath(__file__))


def wakes(proc, pid):
    """The voluntary context switches of pid's threads together; None for
    a process that is gone."""
    n, seen = 0, False
    try:
        threads = os.listdir(f"{proc}/{pid}/task")
    except OSError:
        return None
    for t in threads:
        try:
            with open(f"{proc}/{pid}/task/{t}/status") as f:
                for line in f:
                    if line.startswith("voluntary_ctxt_switches:"):
                        n += int(line.split()[1])
                        seen = True
        except (OSError, ValueError, IndexError):
            pass
    return n if seen else None


def comm(proc, pid):
    try:
        with open(f"{proc}/{pid}/comm") as f:
            return f.read().strip()
    except OSError:
        return ""


def parent(proc, pid):
    try:
        with open(f"{proc}/{pid}/stat") as f:
            # The name is in parentheses and may hold spaces and parentheses.
            return int(f.read().rsplit(")", 1)[1].split()[1])
    except (OSError, ValueError, IndexError):
        return 0


def pids(proc):
    try:
        return [int(d) for d in os.listdir(proc) if d.isdigit()]
    except OSError:
        return []


def tree(proc, root):
    """root and its descendants."""
    kids = {}
    for p in pids(proc):
        kids.setdefault(parent(proc, p), []).append(p)
    out, todo = [], [root]
    while todo:
        p = todo.pop()
        out.append(p)
        todo += kids.get(p, [])
    return out


def snapshot(proc, root=None):
    """{(pid, comm): wake-ups} of every process, or of root's tree."""
    snap = {}
    for p in (tree(proc, root) if root else pids(proc)):
        n = wakes(proc, p)
        if n is not None:
            snap[(p, comm(proc, p))] = n
    return snap


def read_snapshot(path):
    snap = {}
    with open(path) as f:
        for line in f:
            parts = line.split(None, 2)
            if len(parts) == 3 and parts[0].isdigit() and parts[1].isdigit():
                snap[(int(parts[0]), parts[2].strip())] = int(parts[1])
    return snap


def load_budget(path):
    """[(pattern, limit or None)], total limit or None."""
    lines, total = [], None
    with open(path) as f:
        for raw in f:
            words = raw.split("#", 1)[0].split()
            if not words:
                continue
            if len(words) != 2:
                raise ValueError(f"{path}: {raw.strip()!r}: a pattern and a number of wake-ups a minute (or -)")
            limit = None if words[1] == "-" else float(words[1])
            if words[0] == "total":
                total = limit
            else:
                lines.append((words[0], limit))
    return lines, total


def rows(before, after, secs):
    """Each process of after: (per minute, wake-ups, pid, comm, new), most
    first. A process started between the two counts all its wake-ups."""
    out = []
    for (p, name), n in after.items():
        was = before.get((p, name))
        d = n - was if was is not None else n
        out.append((d * 60 / secs, d, p, name, was is None))
    out.sort(key=lambda r: (-r[0], r[3], r[2]))
    return out


def judge(table, budget):
    """The report's lines and whether every process judged is within the
    budget."""
    lines, total = budget
    ok, judged = True, 0.0
    out = [f"{'a minute':>9} {'wake-ups':>9} {'pid':>7}  {'process':<16} budget"]
    over = []
    for per_min, d, p, name, new in table:
        limit, matched = None, False
        for pattern, lim in lines:
            if fnmatch.fnmatchcase(name, pattern):
                limit, matched = lim, True
                break
        if not matched:
            verdict = "not in the budget"
        elif limit is None:
            verdict = "not judged"
        else:
            judged += per_min
            verdict = f"{limit:g} ok" if per_min <= limit else f"{limit:g} OVER"
            if per_min > limit:
                ok = False
                over.append(f"{name} (pid {p}) woke {per_min:.1f} times a minute, over its {limit:g}")
        if d == 0 and not matched:
            continue
        note = " (started during the count)" if new else ""
        out.append(f"{per_min:9.1f} {d:9d} {p:7d}  {name:<16} {verdict}{note}")
    if total is not None:
        within = judged <= total
        ok = ok and within
        out.append(f"{judged:9.1f} {'':9} {'':7}  {'judged together':<16} {total:g} {'ok' if within else 'OVER'}")
        if not within:
            over.append(f"the processes judged woke {judged:.1f} times a minute together, over the total's {total:g}")
    out += over
    out.append("PASS" if ok else "FAIL")
    return out, ok


def report(before, after, secs, budget_path):
    budget = load_budget(budget_path)
    head = f"wake-ups with the screen off over {secs:g} s, a minute each (budget: {budget_path})"
    lines, ok = judge(rows(before, after, secs), budget)
    print("\n".join([head] + lines))
    return 0 if ok else 1


def main():
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    sub = ap.add_subparsers(dest="cmd", required=True)
    c = sub.add_parser("count", help="count the wake-ups over --secs seconds")
    c.add_argument("--secs", type=float, required=True)
    c.add_argument("--tree", type=int, help="only this process and its descendants")
    c.add_argument("--proc", default="/proc")
    k = sub.add_parser("check", help="judge two snapshots taken --secs seconds apart")
    k.add_argument("before")
    k.add_argument("after")
    k.add_argument("--secs", type=float, required=True)
    for p in (c, k):
        p.add_argument("--budget", default=os.path.join(HERE, "idle-budget.txt"))
    a = ap.parse_args()
    if a.secs <= 0:
        ap.error("--secs must be more than 0")
    try:
        load_budget(a.budget)
        if a.cmd == "count":
            before = snapshot(a.proc, a.tree)
            if not before:
                print(f"idle: no process to count{f' (pid {a.tree})' if a.tree else ''}", file=sys.stderr)
                return 2
            time.sleep(a.secs)
            after = snapshot(a.proc, a.tree)
        else:
            before, after = read_snapshot(a.before), read_snapshot(a.after)
        return report(before, after, a.secs, a.budget)
    except (OSError, ValueError) as e:
        print(f"idle: {e}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    sys.exit(main())
