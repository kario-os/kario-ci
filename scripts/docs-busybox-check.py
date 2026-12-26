#!/usr/bin/env python3
"""The phone checklists (docs/45-6t-checklist.md and its first part
docs/47-6t-checklist-part1.md, docs/46-qcm6490-checklist.md, and their
English translations) call head and od in their code only as the
image's busybox takes them: head with -n N alone, the rule
scripts/yocto-check.py keeps for the layer's files (head_refused), and od
with its small set of options (oe-core's defconfig has no DESKTOP, so no
-A, -t, -N, -j). A tester who types or pastes `head -1` or `od -An -tx1` on
Kario's console gets "invalid option" and nothing else. The code is each
fenced block's lines and each inline code span; the computer's head and od
take these forms too, so the lines meant for the computer keep to them as
well and the check needs no mark of where a line runs. A call a pattern
cannot see (the command after systemd-run's options, a $HEAD) is not
checked.

    scripts/docs-busybox-check.py [repo]
"""
import importlib.util
import os
import re
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
_spec = importlib.util.spec_from_file_location("yocto_check", os.path.join(HERE, "yocto-check.py"))
yc = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(yc)

CHECKLISTS = ("45-6t-checklist.md", "46-qcm6490-checklist.md", "47-6t-checklist-part1.md")
FENCE = re.compile(r"^\s*(```|~~~)")
SPAN = re.compile(r"(`+)(.+?)\1")
OD_CALL = re.compile(yc.SHELL_COMMAND + r"od((?:[ \t]+-[^\s|;&)`]*)*)")
OD_TAKES = re.compile(r"-[abcdeFfhiloxsv]+|-")


def code(text):
    """The code of a Markdown text: [(line number, code)], a fenced block's
    lines one by one and each inline span whole."""
    out, fence = [], None
    for n, line in enumerate(text.splitlines(), 1):
        m = FENCE.match(line)
        if fence:
            if m and m.group(1) == fence:
                fence = None
            else:
                out.append((n, line))
        elif m:
            fence = m.group(1)
        else:
            out += [(n, s.group(2)) for s in SPAN.finditer(line)]
    return out


def od_refused(line):
    """The calls of od in a line of shell that the image's busybox od, the
    small one, refuses."""
    if line.lstrip().startswith("#"):
        return []
    out = []
    for m in OD_CALL.finditer(line):
        opts = m.group(1).split()
        opts = opts[:opts.index("--")] if "--" in opts else opts
        if not all(OD_TAKES.fullmatch(o) for o in opts):
            out.append("od" + m.group(1))
    return out


def refused(text):
    """The calls of head and od in a Markdown text's code that the image's
    busybox refuses: [(line number, the call)]."""
    return [(n, call) for n, c in code(text)
            for call in [call for _, call in yc.head_refused(c)] + od_refused(c)]


def check(repo):
    bad = []
    for d in ("docs", "docs/en"):
        for name in CHECKLISTS:
            path = os.path.join(d, name)
            if not os.path.exists(os.path.join(repo, path)):
                bad.append(f"{path}: not there (a checklist renamed: rename it in {os.path.basename(__file__)} too)")
                continue
            with open(os.path.join(repo, path), encoding="utf-8") as f:
                for n, call in refused(f.read()):
                    why = ("the image's busybox head takes -n N alone (oe-core's defconfig has no FEATURE_FANCY_HEAD)"
                           if call.startswith("head") else
                           "the image's busybox od is the small one (oe-core's defconfig has no DESKTOP): "
                           "-abcdeFfhiloxsv alone; hexdump -v -e '/1 \"%02x \"' prints bytes in hex")
                    bad.append(f"{path}:{n}: {call}: {why}, and refuses this: a tester who types it on the phone gets "
                               "\"invalid option\" and nothing else")
    return bad


def main(argv):
    repo = argv[0] if argv else os.path.dirname(HERE)
    bad = check(repo)
    for b in bad:
        print("docs-busybox-check:", b)
    print(f"docs-busybox-check: {2 * len(CHECKLISTS)} checklists, {len(bad)} problems")
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
