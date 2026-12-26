#!/usr/bin/env python3
"""The English documents (docs/en/) follow the Chinese ones (docs/): every
document has its translation, which points back to the original and has the
same structure (headings, table rows, code fences), so a section or a table
row added in Chinese and not in English shows up here. The repository's
README.md (in the parent of docs) and its README.en.md are held to the same.
None of these documents may keep a placeholder left for a result to be filled
in later: `@QEMU@`, `{{PROOF}}`, `SP_ROW_RESULTS_ZH`, `TODO_...`, and in prose
(outside code) `QEMU_HAL_RESULT`.

    scripts/docs-en-check.py [docs]
"""
import os
import re
import sys

PLACEHOLDER = re.compile(r"@[A-Z][A-Z0-9_]*@|\{\{ *[A-Z][A-Z0-9_ ]*\}\}|\b[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)*_(?:ZH|EN)\b"
                         r"|\b(?:TODO|XXX|TBD|FIXME)_[A-Z0-9_]+\b", re.ASCII)
# Only in prose: systemd's `$SERVICE_RESULT` is quoted as code.
RESULT_WORD = re.compile(r"\b[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)*_RESULTS?\b", re.ASCII)


def shape(path):
    heads = rows = fences = 0
    with open(path, encoding="utf-8") as fh:
        for line in fh:
            s = line.lstrip()
            if s.startswith("```"):
                fences += 1
            elif re.match(r"#{1,6} ", line):
                heads += 1
            elif s.startswith("|"):
                rows += 1
    return heads, rows, fences


def differs(zh, e):
    a, b = shape(zh), shape(e)
    return ", ".join(f"{k} {x} vs {y}" for k, x, y in zip(("headings", "table rows", "code fences"), a, b) if x != y)


def first_line(path):
    with open(path, encoding="utf-8") as fh:
        return fh.readline()


def placeholders(path, name):
    found, fenced = [], False
    with open(path, encoding="utf-8") as fh:
        for i, line in enumerate(fh, 1):
            if line.lstrip().startswith("```"):
                fenced = not fenced
                continue
            words = PLACEHOLDER.findall(line)
            if not fenced:
                words += RESULT_WORD.findall(re.sub(r"(`+).+?\1", "", line))
            found += [f"{name}:{i}: placeholder {w} left in" for w in words]
    return found


def check(docs):
    en = os.path.join(docs, "en")
    names = sorted(n for n in os.listdir(docs) if n.endswith(".md") and (re.match(r"\d\d-", n) or n == "README.md"))
    bad = []
    for n in names:
        bad += placeholders(os.path.join(docs, n), n)
        tr = os.path.join(en, n)
        if not os.path.exists(tr):
            bad.append(f"{n}: no English translation in docs/en/")
            continue
        bad += placeholders(tr, f"en/{n}")
        if f"(../{n})" not in first_line(tr):
            bad.append(f"en/{n}: the first line does not point to ../{n}")
        what = differs(os.path.join(docs, n), tr)
        if n != "README.md" and what:
            bad.append(f"{n}: the English file differs: {what}")
    for n in sorted(os.listdir(en)):
        if n.endswith(".md") and n not in names:
            bad.append(f"en/{n}: no Chinese original")
    root = os.path.dirname(os.path.abspath(docs))
    zh, tr = os.path.join(root, "README.md"), os.path.join(root, "README.en.md")
    if os.path.exists(zh):
        names.append("../README.md")
        bad += placeholders(zh, "../README.md")
        if not os.path.exists(tr):
            bad.append("../README.md: no English translation README.en.md beside it")
        else:
            bad += placeholders(tr, "../README.en.md")
            if "(README.md)" not in first_line(tr):
                bad.append("../README.en.md: the first line does not point to README.md")
            what = differs(zh, tr)
            if what:
                bad.append(f"../README.md: README.en.md differs: {what}")
    return len(names), bad


def main():
    docs = sys.argv[1] if len(sys.argv) > 1 else os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "docs")
    n, bad = check(docs)
    for b in bad:
        print("docs-en-check:", b)
    print(f"docs-en-check: {n} documents, {len(bad)} problems")
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
