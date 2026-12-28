#!/usr/bin/env python3
"""Relative links in docs/ and docs/en/ resolve, and section numbers hold
(make test, CI). A DOCS without en/ (kario-internal's strategy/) is checked
alone.

A link is [text](target) outside code: fenced blocks and inline code are
left out, so a C++ lambda like [](kario::module &m) in an example is no link.

A heading that starts with a number ("## 9. Charger mode", "### 8.2 When it
does not come up") gives that section number, and one file gives each number
once. A link to a document followed by section numbers ("[39](39-oneplus-6t.md)
§8.2", more numbers joined by the Chinese enumeration comma, ", " or " and ")
names sections that document's headings give.

Code cites a section as "docs/40-testing.md §10.4", "40-testing.md §10.4" or
"docs/40 §10.4" (a comment may wrap before the §; more numbers may follow as
above). When DOCS is this repository's docs/, each citation in the
repository's code (--code TREE: in TREE's) must name a document of DOCS and
a section its headings give.
Documents of kario-internal are cited by their path there
("kario-internal's strategy/60-repositories.md §1"), which is not checked.

    scripts/docs-links.py [DOCS] [--code TREE]
"""
import argparse
import os
import re
import subprocess
import sys

FENCE = re.compile(r"^(```|~~~).*?^\1[^\n]*$", re.M | re.S)
INLINE = re.compile(r"(`+)(?:(?!\1).)+?\1", re.S)
LINK = re.compile(r"\]\(([^)#\s]+)")
NUMBER = r"\d+(?:\.\d+)*"
HEADING = re.compile(rf"^#{{1,6}}[ \t]+({NUMBER})\.?(?=\s)", re.M)
# "...md) §8.2", "...md)'s §8.2" or with the Chinese possessive particle.
SECTION_REF = re.compile(rf"\]\(([^)#\s]+\.md)\)(?:'s|\s*\u7684)?\s*§\s?({NUMBER})"
                         rf"((?:(?:\u3001|, | and )§\s?{NUMBER})*)")
MORE = re.compile(rf"§\s?({NUMBER})")
CITE = re.compile(rf"(?<![\w/.-])(docs/(?:en/)?)?(\d\d(?:-[\w-]+\.md)?)[\s/#*\\]*§\s?({NUMBER})"
                  rf"((?:(?:\u3001|, | and )§\s?{NUMBER})*)")
# Code as scripts/no-chinese.py has it, and scripts without an extension.
CODE_EXT = {".go", ".rs", ".c", ".h", ".cc", ".cpp", ".hpp", ".py", ".js", ".mjs", ".ts", ".tsx", ".sh", ".slint",
            ".html", ".css", ".bb", ".bbappend", ".bbclass", ".inc", ".conf", ".cfg", ".service", ".socket",
            ".timer", ".yml", ".yaml", ".cmake", ".toml", ".wks", ".dts", ".dtsi"}
CODE_NAMES = {"Makefile", "CMakeLists.txt", "Containerfile", "Dockerfile"}
REPO = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def prose(text):
    """text with fenced blocks and inline code blanked, keeping its lines."""
    def blank(m):
        return "\n" * m.group(0).count("\n")
    return INLINE.sub(blank, FENCE.sub(blank, text))


def line_of(text, pos):
    return text.count("\n", 0, pos) + 1


def links(text):
    return LINK.findall(prose(text))


def sections(text):
    """The section numbers the headings give, each with its line."""
    text = prose(text)
    return [(m.group(1), line_of(text, m.start())) for m in HEADING.finditer(text)]


def section_refs(text):
    """(target, section number, line) for each section a link names."""
    text = prose(text)
    out = []
    for m in SECTION_REF.finditer(text):
        line = line_of(text, m.start())
        for n in [m.group(2)] + MORE.findall(m.group(3)):
            out.append((m.group(1), n, line))
    return out


def languages(root):
    """root, and root/en when there is one."""
    en = os.path.join(root, "en")
    return [root, en] if os.path.isdir(en) else [root]


def check(root):
    """The broken links, the repeated section numbers and the links to
    sections that do not exist in root and root/en, one line each."""
    missing, repeated, unknown = [], [], []
    given = {}

    def numbers(path):
        if path not in given:
            with open(path, encoding="utf-8") as fh:
                given[path] = {n for n, _ in sections(fh.read())}
        return given[path]

    for d in languages(root):
        for f in sorted(os.listdir(d)):
            if not f.endswith(".md"):
                continue
            with open(os.path.join(d, f), encoding="utf-8") as fh:
                text = fh.read()
            for target in links(text):
                if "://" in target or target.startswith("mailto:"):
                    continue
                if not os.path.exists(os.path.join(d, target)):
                    missing.append(f"{d}/{f}: missing {target}")
            first = {}
            for n, line in sections(text):
                if n in first:
                    repeated.append(f"{d}/{f}:{line}: section {n} again (first at line {first[n]})")
                else:
                    first[n] = line
            for target, n, line in section_refs(text):
                path = os.path.normpath(os.path.join(d, target))
                if os.path.isfile(path) and n not in numbers(path):
                    unknown.append(f"{d}/{f}:{line}: {target} has no section {n}")
    return missing, repeated, unknown


def citations(text):
    """(docs/ or docs/en/ or None, document, section number, line) for each
    section text cites."""
    out = []
    for m in CITE.finditer(text):
        if "-" not in m.group(2) and not m.group(1):
            continue
        line = line_of(text, m.start())
        for n in [m.group(3)] + MORE.findall(m.group(4)):
            out.append((m.group(1), m.group(2), n, line))
    return out


def code_files(tree):
    """The files of tree (git's, untracked ones too) that are code, outside
    the documents and test data."""
    out = subprocess.run(["git", "-C", tree, "ls-files", "-z", "--cached", "--others", "--exclude-standard"],
                         capture_output=True, text=True, check=True).stdout
    files = []
    for f in sorted(set(out.split("\0")) - {""}):
        parts = f.split("/")
        if parts[0] in ("docs", "vendor") or "testdata" in parts[:-1] or not os.path.isfile(os.path.join(tree, f)):
            continue
        name = parts[-1]
        ext = os.path.splitext(name)[1]
        if ext in CODE_EXT or name in CODE_NAMES:
            files.append(f)
        elif not ext:
            with open(os.path.join(tree, f), "rb") as fh:
                if fh.read(2) == b"#!":
                    files.append(f)
    return files


def check_code(tree, root):
    """The citations in tree's code, and those of them of documents root
    lacks or of sections their headings do not give, one line each."""
    by_number, given = {}, {}
    for d in languages(root):
        for f in os.listdir(d):
            if re.match(r"\d\d-.*\.md$", f):
                by_number.setdefault((d, f[:2]), []).append(f)
    cited, bad = 0, []
    for f in code_files(tree):
        try:
            with open(os.path.join(tree, f), encoding="utf-8") as fh:
                text = fh.read()
        except UnicodeDecodeError:
            continue
        for prefix, doc, n, line in citations(text):
            cited += 1
            d = os.path.join(root, "en") if prefix == "docs/en/" else root
            names = [doc] if "-" in doc else by_number.get((d, doc), [])
            path = os.path.join(d, names[0]) if len(names) == 1 else ""
            if not os.path.isfile(path):
                bad.append(f"{f}:{line}: {doc} is not a document of {d}")
                continue
            if path not in given:
                with open(path, encoding="utf-8") as fh:
                    given[path] = {s for s, _ in sections(fh.read())}
            if n not in given[path]:
                bad.append(f"{f}:{line}: {names[0]} has no section {n}")
    return cited, bad


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("docs", nargs="?", default="docs")
    ap.add_argument("--code", help="the tree whose code cites DOCS (default: the one DOCS belongs to)")
    args = ap.parse_args(argv)
    root = args.docs
    missing, repeated, unknown = check(root)
    for line in missing + repeated + unknown:
        print(line)
    print(f"docs-links: {len(missing)} broken links, {len(repeated)} repeated section numbers, "
          f"{len(unknown)} links to sections that do not exist")
    tree = args.code
    if tree is None and os.path.samefile(os.path.dirname(os.path.abspath(root)), REPO):
        tree = REPO
    bad = []
    if tree is not None:
        cited, bad = check_code(tree, root)
        for line in bad:
            print(line)
        print(f"docs-links: {cited} sections cited in code, {len(bad)} of them not there")
    return 1 if missing or repeated or unknown or bad else 0


if __name__ == "__main__":
    sys.exit(main())
