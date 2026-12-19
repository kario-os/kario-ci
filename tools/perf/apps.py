#!/usr/bin/env python3
"""The apps' speed and memory from runs of apps.play (docs/37-motion.md §9).

  tools/perf/apps.py mem DUMP SHELLPID
  tools/perf/apps.py report [--name NAME] DIR...

mem prints, as JSON, the memory of the Shell (SHELLPID), every process it
started and each app of its dump (SIGUSR1's shell-dump.json): resident and
proportional set (Rss, Pss of /proc/PID/smaps_rollup, kB). host.sh writes
it beside each run's dump, before the run's processes end.

report reads the runs host.sh wrote in each DIR (its --out: RUN.json,
RUN.inputs.jsonl, RUN.shell.log, RUN.mem.json) and prints, over all of
them: each app's cold start (the renderer's, its process started to its
first page on the panel; the Shell's ready, the app's hello), the first key
after that page, the warm open (the last key of the scene warm-APP, the OK
on its tile), each scene's keys (key to photon: median, 95th percentile,
worst; the median of its parts), the answers of the scenes that typed into
a live field (the renderer's lines with `answer`: a key to the page its app
answered with on the panel, as the keys) and each process's memory (Pss,
MB). A
phone's run has the Shell's output as RUN.log (the kit's perf step) and,
with no python3 there, its memory as RUN.mem.txt: a line a process, its
pid, command, Pss and Rss in kB, its apps named by the Shell's dump
beside it (RUN.dump.json; 45-6t-checklist.md §14.130).
"""
import argparse
import glob
import json
import os
import re
import statistics
import sys


def rollup(pid):
    out = {}
    try:
        with open("/proc/%d/smaps_rollup" % pid) as f:
            for line in f:
                k, _, v = line.partition(":")
                if k in ("Rss", "Pss", "Pss_Anon", "Pss_File", "Swap"):
                    out[k.lower()] = int(v.split()[0])
    except (OSError, ValueError):
        return None
    return out


def comm(pid):
    try:
        with open("/proc/%d/comm" % pid) as f:
            return f.read().strip()
    except OSError:
        return "?"


def children(pid):
    out = []
    for path in glob.glob("/proc/%d/task/*/children" % pid):
        try:
            with open(path) as f:
                out += [int(p) for p in f.read().split()]
        except (OSError, ValueError):
            pass
    return out


def mem(dump_path, shell_pid):
    with open(dump_path) as f:
        dump = json.load(f)
    apps = {a["PID"]: a["ID"] for a in dump.get("apps") or [] if a.get("PID")}
    procs, todo = {}, [shell_pid]
    while todo:
        pid = todo.pop()
        if pid in procs:
            continue
        r = rollup(pid)
        if r is None:
            continue
        r["comm"] = comm(pid)
        if pid in apps:
            r["app"] = apps[pid]
        procs[pid] = r
        todo += children(pid)
    return {"shell": shell_pid, "procs": {str(p): r for p, r in sorted(procs.items())}}


def secs(s):
    """A Go duration as the Shell logs it, in ms."""
    m = re.fullmatch(r"([0-9.]+)(ns|\u00b5s|us|ms|s|m)", s)
    if not m:
        return None
    return float(m.group(1)) * {"ns": 1e-6, "\u00b5s": 1e-3, "us": 1e-3, "ms": 1.0, "s": 1e3, "m": 6e4}[m.group(2)]


def pct(v, p):
    v = sorted(v)
    return v[min(len(v) - 1, int(round(p * (len(v) - 1))))] if v else None


def fmt(v):
    return "-" if v is None else ("%.0f" % v if v >= 100 else "%.1f" % v)


def runs(dirs, name):
    for d in dirs:
        for path in sorted(glob.glob(os.path.join(d, "*.inputs.jsonl"))):
            r = os.path.basename(path)[: -len(".inputs.jsonl")]
            if name and r != name:
                continue
            yield os.path.join(d, r)


def load(base):
    run = {"base": base, "inputs": [], "starts": [], "ready": {}, "shown": {}, "mem": {}, "play": "no numbers"}
    try:
        with open(base + ".inputs.jsonl") as f:
            run["inputs"] = [json.loads(line) for line in f if line.strip()]
    except OSError:
        pass
    try:
        with open(base + ".json") as f:
            stats = json.load(f)
        run["starts"] = [(s["app"], s["ms"]) for s in stats.get("start") or []]
        p = stats.get("play") or {}
        run["play"] = p.get("state", "?") + ("" if p.get("state") == "done" else " at line %s: %s" % (p.get("line"), p.get("error")))
    except (OSError, ValueError):
        pass
    log = base + ".shell.log"
    if not os.path.exists(log):
        log = base + ".log"
    try:
        with open(log, errors="replace") as f:
            for line in f:
                m = re.search(r"(\S+) ready (\S+) after start", line)
                if m and m.group(1) not in run["ready"]:
                    run["ready"][m.group(1)] = secs(m.group(2))
                m = re.search(r"(\S+) first page shown (\S+) after start", line)
                if m and m.group(1) not in run["shown"]:
                    run["shown"][m.group(1)] = secs(m.group(2))
    except OSError:
        pass
    try:
        with open(base + ".mem.json") as f:
            m = json.load(f)
        for pid, p in m["procs"].items():
            key = p.get("app") or ("shell" if int(pid) == m["shell"] else p["comm"])
            run["mem"].setdefault(key, 0)
            run["mem"][key] += p.get("pss", 0) / 1024.0
    except (OSError, ValueError, KeyError):
        pass
    try:
        with open(base + ".dump.json") as f:
            apps = {str(a["PID"]): a["ID"] for a in json.load(f).get("apps") or [] if a.get("PID")}
    except (OSError, ValueError, KeyError, TypeError, AttributeError):
        apps = {}
    try:
        with open(base + ".mem.txt") as f:
            for line in f:
                w = line.split()
                if len(w) >= 3 and w[2].isdigit():
                    key = apps.get(w[0], "shell" if w[1] == "phone-shell" else w[1])
                    run["mem"][key] = run["mem"].get(key, 0) + int(w[2]) / 1024.0
    except OSError:
        pass
    return run


def short(app):
    return app.rsplit(".", 1)[-1]


def report(dirs, name, out=sys.stdout):
    all_runs = [load(b) for b in runs(dirs, name)]
    w = out.write
    w("apps: %d runs\n" % len(all_runs))
    for r in all_runs:
        w("  %s: %s\n" % (r["base"], r["play"]))
    cold, ready, shown = {}, {}, {}
    for r in all_runs:
        seen = set()
        for app, ms in r["starts"]:
            if app not in seen:
                seen.add(app)
                cold.setdefault(short(app), []).append(ms)
        for app, ms in r["ready"].items():
            ready.setdefault(short(app), []).append(ms)
        for app, ms in r["shown"].items():
            shown.setdefault(short(app), []).append(ms)
    scenes, answers = {}, {}
    for r in all_runs:
        by = {}
        for line in r["inputs"]:
            if line.get("scene") and "answer" in line:
                answers.setdefault(line["scene"], []).append(line)
            elif line.get("scene"):
                by.setdefault(line["scene"], []).append(line)
        for s, lines in by.items():
            scenes.setdefault(s, []).append(lines)
    w("\ncold start, ms (median, worst; renderer: process started to its first page on the panel)\n")
    w("%-10s %5s %8s %8s %8s %8s\n" % ("app", "runs", "start", "worst", "ready", "1st key"))
    for app in sorted(cold, key=lambda a: -statistics.median(cold[a])):
        key = [ls[0]["ms"] for ls in scenes.get(app + "-key", []) if ls]
        w("%-10s %5d %8s %8s %8s %8s\n" % (app, len(cold[app]), fmt(statistics.median(cold[app])), fmt(max(cold[app])),
                                           fmt(statistics.median(ready[app])) if app in ready else "-",
                                           fmt(statistics.median(key)) if key else "-"))
    warm = {s[len("warm-"):]: [ls[-1]["ms"] for ls in v if ls] for s, v in scenes.items() if s.startswith("warm-")}
    if warm:
        w("\nwarm open, ms (the OK on the tile of the app still running, to its page on the panel)\n")
        for app in sorted(warm):
            w("%-10s %5d %8s %8s\n" % (app, len(warm[app]), fmt(statistics.median(warm[app])), fmt(max(warm[app]))))
    def row(s, lines, k):
        ms = [x[k] for x in lines]
        part = lambda p: statistics.median([x[p] for x in lines if p in x]) if any(p in x for x in lines) else None
        w("%-24s %5d %8s %8s %8s %8s %8s %8s\n" % (s, len(ms), fmt(statistics.median(ms)), fmt(pct(ms, 0.95)), fmt(max(ms)),
                                                     fmt(part("app")), fmt(part("shell_frame")), fmt(part("show"))))
    head = "%-24s %5s %8s %8s %8s %8s %8s %8s\n" % ("scene", "keys", "median", "p95", "worst", "app", "frame", "show")
    w("\nscenes, key to photon, ms (all runs' keys)\n" + head)
    for s in sorted(scenes):
        if s.endswith("-key") or s.startswith("warm-"):
            continue
        row(s, [x for ls in scenes[s] for x in ls], "ms")
    if answers:
        w("\nanswers of live fields, ms (a key typed to its app's page on the panel; all runs' keys)\n" + head)
        for s in sorted(answers):
            row(s, answers[s], "answer")
    mem_all = {}
    for r in all_runs:
        for k, v in r["mem"].items():
            mem_all.setdefault(k, []).append(v)
    if mem_all:
        w("\nmemory at the run's end, Pss MB (median over the runs)\n")
        for k in sorted(mem_all, key=lambda k: -statistics.median(mem_all[k])):
            w("%-28s %8.1f\n" % (k, statistics.median(mem_all[k])))
    return 0


def main(argv):
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    sub = ap.add_subparsers(dest="cmd", required=True)
    m = sub.add_parser("mem")
    m.add_argument("dump")
    m.add_argument("shell", type=int)
    r = sub.add_parser("report")
    r.add_argument("--name", default="")
    r.add_argument("dirs", nargs="+")
    a = ap.parse_args(argv)
    if a.cmd == "mem":
        json.dump(mem(a.dump, a.shell), sys.stdout, indent=1)
        print()
        return 0
    return report(a.dirs, a.name)


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
