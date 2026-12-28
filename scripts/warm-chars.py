#!/usr/bin/env python3
"""Write paint/src/warm.txt: the Han characters phone-paint outlines in
idle time after boot (paint/src/warm.rs, 37-motion.md §2.14).

Two parts, each after a line starting with '#': those of the UI's own
strings (every component's zh-Hans and zh-Hant catalogs), the most used
first; then the rest of GB2312's level 1 (the 3755 most common
characters), in its order. Run it again after adding strings with
characters the list lacks (warm.rs's test says how many).

    scripts/warm-chars.py [repo]
"""
import collections
import json
import os
import subprocess
import sys


def han(ch):
    return 0x3400 <= ord(ch) <= 0x9FFF or 0xF900 <= ord(ch) <= 0xFAFF


def catalogs(repo):
    out = subprocess.run(["git", "-C", repo, "ls-files", "--cached", "--others", "--exclude-standard"],
                         capture_output=True, text=True, check=True).stdout
    for p in sorted(out.split()):
        d, base = os.path.split(p)
        if os.path.basename(d) == "locale" and base in ("zh-Hans.json", "zh-Hant.json") and not p.startswith("examples/"):
            yield os.path.join(repo, p)


def gb2312_level1():
    out = []
    for row in range(0xB0, 0xD8):
        for col in range(0xA1, 0xFF):
            try:
                out.append(bytes([row, col]).decode("gb2312"))
            except UnicodeDecodeError:
                pass
    return out


def main():
    repo = sys.argv[1] if len(sys.argv) > 1 else os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
    seen = collections.Counter()
    for p in catalogs(repo):
        with open(p, encoding="utf-8") as f:
            for text in json.load(f).values():
                seen.update(ch for ch in str(text) if han(ch))
    level1 = gb2312_level1()
    assert len(level1) == 3755, len(level1)
    ui = [ch for ch, _ in sorted(seen.items(), key=lambda kv: (-kv[1], kv[0]))]
    rest = [ch for ch in level1 if ch not in seen]
    rows = lambda chars: ["".join(chars[i:i + 64]) for i in range(0, len(chars), 64)]
    lines = ["# Written by scripts/warm-chars.py. The UI catalogs' Han characters (%d), most used first:" % len(ui)]
    lines += rows(ui)
    lines += ["# The rest of GB2312 level 1 (%d):" % len(rest)]
    lines += rows(rest)
    with open(os.path.join(repo, "paint", "src", "warm.txt"), "w", encoding="utf-8") as f:
        f.write("\n".join(lines) + "\n")
    print("%d characters, %d from the UI's catalogs" % (len(ui) + len(rest), len(ui)))


if __name__ == "__main__":
    main()
