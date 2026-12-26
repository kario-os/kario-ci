#!/usr/bin/env python3
"""fuzz-weekly's Go jobs (.github/workflows/fuzz-weekly.yml, docs/17-app-sandbox.md
§9.2): make fuzz's Go targets in groups, a job each, every target fuzzed for
the same time.

    make -s fuzz-list | python3 scripts/fuzz-weekly.py plan MINUTES [--summary FILE]
        The plan job's outputs: groups, the matrix (the Go targets sorted and
        cut into as few groups of at most SIZE as hold them, their sizes at
        most one apart), and timeout, the minutes a group job may take with
        MINUTES per target. FILE gets the Markdown summary.
    python3 scripts/fuzz-weekly.py corpus GOCACHE TARGETS...
        Each target's corpus directory and cache key as the fuzz workflow
        names them (dirN and keyN, N from 1), the directories made, and dirs,
        all of them.
    python3 scripts/fuzz-weekly.py run TARGETS...
        make fuzz of each target in turn (FUZZTIME and FUZZPAR from the
        environment, as make fuzz takes them), the C and C++ harnesses built
        first and once. A target that fails does not stop those after it; the
        run fails at the end, naming them. MAKE: the make command (make).

TARGETS are make fuzz-list's names, as arguments or space-separated in one
(the matrix's targets).
"""
import argparse
import json
import os
import re
import subprocess
import sys
import time
import uuid

# Targets per group job: fuzz-weekly.yml restores and saves each target's
# corpus in steps of its own (GitHub runs no step in a loop), SIZE of each.
SIZE = 10
# A group job's minutes: each target fuzzed twice (make fuzz's run once more
# after Go's own deadline, scripts/fuzz-go.sh) and PER_TARGET for building
# its test binary, the corpus's baseline and minimizing; SETUP for apt, Go,
# Node.js, go mod vendor, the harnesses and the caches. LIMIT is GitHub's.
PER_TARGET = 3
SETUP = 20
LIMIT = 360
MODULE = "github.com/kario-os/kario"
GO_TARGET = re.compile(r"\./[\w./-]+:Fuzz\w*")


class Error(Exception):
    pass


def go_targets(lines):
    """make fuzz-list's Go targets, sorted: those of a package next to each
    other, so a group builds each package's test binary once."""
    targets = set()
    for line in lines:
        t = line.strip()
        if not t or t.startswith("libfuzzer:"):
            continue
        if not GO_TARGET.fullmatch(t):
            raise Error(f"not a Go target of make fuzz-list: {t!r}")
        targets.add(t)
    if not targets:
        raise Error("make fuzz-list has no Go target")
    return sorted(targets)


def groups(targets, size=SIZE):
    n = -(-len(targets) // size)
    return [targets[len(targets) * i // n:len(targets) * (i + 1) // n] for i in range(n)]


def timeout(size, minutes):
    t = size * (2 * minutes + PER_TARGET) + SETUP
    if t > LIMIT:
        raise Error(f"a group of {size} at {minutes} minutes may take {t} minutes, past GitHub's {LIMIT}: "
                    "fewer minutes or a smaller SIZE")
    return t


def plan(lines, minutes):
    """The plan job's outputs and its summary."""
    if minutes < 1:
        raise Error("MINUTES is a whole number from 1")
    targets = go_targets(lines)
    gs = groups(targets)
    width = len(str(len(gs)))
    matrix = [{"group": f"go-{i:0{width}d}", "targets": " ".join(g)} for i, g in enumerate(gs, 1)]
    biggest = max(len(g) for g in gs)
    t = timeout(biggest, minutes)
    sizes = " or ".join(str(n) for n in sorted({len(g) for g in gs}))
    summary = ["### fuzz-weekly: the Go targets", "",
               f"{len(targets)} targets in {len(gs)} group{'s' if len(gs) > 1 else ''} of {sizes}, "
               f"{minutes} minutes each; a group job may take {t} minutes:", ""]
    summary += [f"- {m['group']}: " + " ".join(f"`{x}`" for x in m["targets"].split()) for m in matrix]
    outputs = {"groups": json.dumps(matrix, separators=(",", ":")), "timeout": str(t)}
    return outputs, "\n".join(summary) + "\n"


def corpus(gocache, targets):
    """Where Go keeps each target's corpus and its cache key, as fuzz.yml's
    "Where the target keeps its corpus" step has them: a cache entry's
    version is its path's text, so both must be the same strings."""
    if len(targets) > SIZE:
        raise Error(f"{len(targets)} targets: fuzz-weekly.yml has cache steps for {SIZE}")
    outputs, dirs = {}, []
    for i, t in enumerate(targets, 1):
        if not GO_TARGET.fullmatch(t):
            raise Error(f"not a Go target of make fuzz-list: {t!r}")
        pkg, name = t.split(":", 1)
        d = f"{gocache}/fuzz/{MODULE}/{pkg[2:]}/{name}"
        os.makedirs(d, exist_ok=True)
        outputs[f"dir{i}"] = d
        outputs[f"key{i}"] = "fuzz-corpus-" + re.sub(r"[^A-Za-z0-9._-]", "_", t[2:])
        dirs.append(d)
    outputs["dirs"] = "\n".join(dirs)
    return outputs


def write_outputs(f, outputs):
    for k, v in outputs.items():
        if "\n" in v:
            delim = "EOF_" + uuid.uuid4().hex
            f.write(f"{k}<<{delim}\n{v}\n{delim}\n")
        else:
            f.write(f"{k}={v}\n")


def run(targets, env):
    make = env.get("MAKE") or "make"
    for t in targets:
        if not GO_TARGET.fullmatch(t):
            raise Error(f"not a Go target of make fuzz-list: {t!r}")
    print("fuzz-weekly: the C and C++ harnesses (make fuzz-harnesses)", flush=True)
    rc = subprocess.run([make, "fuzz-harnesses"], env=env).returncode
    if rc != 0:
        print(f"fuzz-weekly: make fuzz-harnesses failed ({rc}); no target fuzzed", file=sys.stderr)
        return rc
    results = []
    for i, t in enumerate(targets, 1):
        print(f"fuzz-weekly: {i}/{len(targets)} {t}", flush=True)
        start = time.monotonic()
        rc = subprocess.run([make, "-o", "fuzz-harnesses", "fuzz", f"ONLY=^{t}$$"], env=env).returncode
        results.append((t, rc, time.monotonic() - start))
    failed = [t for t, rc, _ in results if rc != 0]
    lines = ["| target | result | minutes |", "|---|---|---|"]
    lines += [f"| `{t}` | {'failed' if rc else 'passed'} | {secs / 60:.1f} |" for t, rc, secs in results]
    if env.get("GITHUB_STEP_SUMMARY"):
        with open(env["GITHUB_STEP_SUMMARY"], "a", encoding="utf-8") as f:
            f.write("\n".join(lines) + "\n")
    print("\n".join(lines), flush=True)
    if not failed:
        return 0
    for t in failed:
        if env.get("GITHUB_ACTIONS") == "true":
            print(f"::error::{t} failed; Go's failing input is in this job's crashers artifact")
    print("fuzz-weekly: failed: " + " ".join(failed), file=sys.stderr)
    return 1


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    sub = ap.add_subparsers(dest="cmd", required=True)
    p = sub.add_parser("plan")
    p.add_argument("minutes", type=int)
    p.add_argument("--summary")
    p = sub.add_parser("corpus")
    p.add_argument("gocache")
    p.add_argument("targets", nargs="+")
    p = sub.add_parser("run")
    p.add_argument("targets", nargs="+")
    args = ap.parse_args(argv)
    try:
        if args.cmd == "plan":
            outputs, summary = plan(sys.stdin, args.minutes)
            if args.summary:
                with open(args.summary, "a", encoding="utf-8") as f:
                    f.write(summary)
            write_outputs(sys.stdout, outputs)
            return 0
        targets = [t for a in args.targets for t in a.split()]
        if args.cmd == "corpus":
            write_outputs(sys.stdout, corpus(args.gocache, targets))
            return 0
        return run(targets, dict(os.environ))
    except Error as e:
        print(f"fuzz-weekly: {e}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    sys.exit(main())
