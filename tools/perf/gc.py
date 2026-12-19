#!/usr/bin/env python3
"""The Shell's garbage collector in a perf run (37-motion.md §7).

Reads, in any order:
  - the Shell's dump (shell-dump.json, phone-shell --dump; host.sh keeps it
    as <run>.dump.json, the kit as perf-<run>.dump.json): its "go", what the
    runtime counted since the Shell started;
  - logs with GODEBUG=gctrace=1 lines (host.sh's <run>.log, the kit's
    perf-<run>.log from the journal; a service's log): one line a cycle.

Each process numbers its cycles from 1 and the lines carry no process, so
lines of several processes in one log (helpers that inherited GODEBUG) are
told apart by their numbers; the longest run of them is reported, the
others counted.

  tools/perf/gc.py [--name RUN] FILE...
"""
import argparse
import json
import re
import sys

LINE = re.compile(
    r"gc (\d+) @([\d.]+)s \d+%: ([\d.]+)\+([\d.]+)\+([\d.]+) ms clock, "
    r"[\d.]+\+([\d.]+)/[\d.]+/[\d.]+\+[\d.]+ ms cpu, "
    r"\d+->\d+->(\d+) MB, (\d+) MB goal, \d+ MB stacks, \d+ MB globals, (\d+) P( \(forced\))?")


def quantile(values, q):
    v = sorted(values)
    return v[min(len(v) - 1, int(q * len(v)))] if v else 0.0


def processes(lines):
    """The gctrace cycles of each process in lines, in order: n follows n-1."""
    procs = []
    for line in lines:
        m = LINE.search(line)
        if not m:
            continue
        n = int(m.group(1))
        cycle = {"n": n, "at": float(m.group(2)), "stw": [float(m.group(3)), float(m.group(5))],
                 "mark": float(m.group(4)), "assist": float(m.group(6)), "live": int(m.group(7)),
                 "goal": int(m.group(8)), "procs": int(m.group(9)), "forced": bool(m.group(10))}
        for p in reversed(procs):
            if p[-1]["n"] == n - 1:
                p.append(cycle)
                break
        else:
            procs.append([cycle])
    return procs


def gctrace(name, path, lines):
    procs = processes(lines)
    if not procs:
        return []
    p = max(procs, key=len)
    span = p[-1]["at"] - p[0]["at"]
    stw = [s for c in p for s in c["stw"]]
    marks = [c["mark"] for c in p]
    assists = [c["assist"] for c in p]
    rate = f" ({len(p) / span * 60:.1f} a minute)" if span > 0 else ""
    out = [f"{name}: gctrace ({path}): {len(p)} cycles in {span:.1f} s{rate}, {p[-1]['procs']} P; "
           f"stop-the-world ms p50/p95/max {quantile(stw, .5):.3f}/{quantile(stw, .95):.3f}/{max(stw):.3f}; "
           f"mark phase ms p50/max {quantile(marks, .5):.2f}/{max(marks):.2f}; "
           f"assists {sum(assists):.1f} ms of CPU (at most {max(assists):.2f} a cycle); "
           f"live heap {min(c['live'] for c in p)}-{max(c['live'] for c in p)} MB, "
           f"goal {min(c['goal'] for c in p)}-{max(c['goal'] for c in p)} MB"]
    forced = sum(c["forced"] for c in p)
    if forced:
        out[0] += f", {forced} forced"
    if len(procs) > 1:
        out.append(f"{name}: gctrace ({path}): {len(procs) - 1} other processes' lines left out "
                   f"({sum(len(q) for q in procs) - len(p)} cycles)")
    return out


def dump(name, path, d):
    g = d.get("go")
    if not isinstance(g, dict):
        return [f"{name}: {path}: no \"go\" (a Shell older than its GC report)"]
    pause = g.get("gc_pause_ms", {})
    limit = g.get("gomemlimit_mb")
    off = g.get("gogc", 0) >= 1 << 63
    goal = "" if off else f", goal {g.get('heap_goal_mb')} MB"
    memory = f"; Go's memory {g['go_memory_mb']} MB" if "go_memory_mb" in g else ""
    if "rss_mb" in g:
        memory += f", resident {g['rss_mb']} MB (at most {g.get('rss_peak_mb')})"
    out = [f"{name}: the Shell's Go: {g.get('gc_cycles')} GC cycles ({g.get('gc_forced')} forced), "
           f"pauses ms p50/p99/max {pause.get('p50')}/{pause.get('p99')}/{pause.get('max')}, "
           f"assists {g.get('gc_assist_ms')} ms, GC {g.get('gc_cpu_ms')} ms of CPU against {g.get('user_cpu_ms')} ms of its own; "
           f"heap {g.get('heap_live_mb')} MB live{goal}, {g.get('allocated_mb')} MB allocated{memory}; "
           f"GOGC {'off' if off else g.get('gogc')}, GOMEMLIMIT {f'{limit} MB' if limit is not None else 'none'}, GOMAXPROCS {g.get('gomaxprocs')}"]
    if g.get("frames_made"):
        render, push = g.get("frame_render_kb", 0), g.get("frame_push_kb", 0)
        out.append(f"{name}: a frame made allocates {render + push:.1f} KB: rendering {render} KB "
                   f"({g.get('frame_render_objects')} objects), building and sending {push} KB "
                   f"({g.get('frame_push_objects')} objects); {g.get('frames_made')} frames made")
    return out


def main():
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--name", default="gc", help="the run's name, at the start of each line")
    ap.add_argument("files", nargs="+")
    a = ap.parse_args()
    out = []
    for path in a.files:
        try:
            text = open(path, errors="replace").read()
        except OSError as e:
            out.append(f"{a.name}: {e}")
            continue
        try:
            d = json.loads(text)
        except ValueError:
            d = None
        if isinstance(d, dict):
            out += dump(a.name, path, d)
        else:
            out += gctrace(a.name, path, text.splitlines()) or [f"{a.name}: {path}: no gctrace lines (GODEBUG=gctrace=1)"]
    print("\n".join(out))


if __name__ == "__main__":
    sys.exit(main())
