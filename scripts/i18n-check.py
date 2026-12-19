#!/usr/bin/env python3
"""Check the message catalogs against the code (package i18n).

For every directory with a locale/zh-Hans.json, the code beside it (and,
for a Rust crate, under its src/) is searched for translation calls with a
literal message: tr.T("...") in Go, t("...") in Rust, T("...") in Python,
tr("...") in C, C++ and TypeScript apps, phone.t("...") in mini-programs.
Each must have a zh-Hans translation. Every catalog of the directory
(locale/<lang>.json, English being the source has none) must keep each message's format verbs
in order and hold only messages still used: their English appears as a
string literal in that code (in a call, or in a table whose entries reach
the call later).

The other languages (zh-Hant, es) are translated catalog by catalog: what
they lack falls back at run time (zh-Hant to zh-Hans, everything to
English), so a missing message is reported, with each catalog's
completeness, but fails only for a language named with --strict (make test
and CI name both). Catalogs under a testdata directory are fixtures of that
fallback and lack messages on purpose: --strict leaves them out.

A few words the user meets in many of the system's apps (ALIKE) must read
the same in every catalog under shell/ and apps/ that has them: "Call"
translated one way on one app's soft key and another way on the next
app's fails.

--soft-keys prints, as JSON, the labels the soft keys can show and how each
language shows them, for phone-paint's tests to measure on the narrowest
screen (each key has a third of its width) and the Shell's on the text UI's
narrowest row: under "labels", by its key
("slot": 0 the left, 1 the centre, OK, 2 the right), the label of a Go or
TypeScript action literal that is primary (Primary: true or an
expression, or x.Primary = true on its variable) or of sdk.Button and
sdk.Open (centre), of the action a page's Center or an input's Submit
(centre) or a page's Right (right) names by an id (a literal or a
constant) in the same file, of karioui's act() given as a page's center or
right, an onOk, a Button's action or with primary: true, the Shell's words
in a [3]string or given to Soft[0] (left), and those of its softLabels and
submitLabel (centre). A Go label is followed through a variable or a
parameter of its function (what is assigned to it, what each call in the
file passes), another action variable's Label, a later x.Label = on its
own variable and x.Actions[i].Label = on a node variable's literal; a
karioui act through the name it is bound to, its label through the
translated literals in it. What cannot be followed is listed under
"missed" ("<file>: <expression>"). A label with format verbs is left out:
what fills them is not known here.

    scripts/i18n-check.py [-v] [--strict LANG]... [--soft-keys] [repo]

-v lists the missing messages.
"""
import argparse
import json
import os
import re
import sys

DQ = r'"(?:[^"\\\n]|\\.)*"'
SQ = r"'(?:[^'\\\n]|\\.)*'"
BQ = r"`[^`]*`"
LANGS = {
    ".go": (r"\btr\.T\(", [DQ, BQ]),
    ".rs": (r"(?<![\w.])(?:i18n::)?t\(", [DQ]),
    ".py": (r"(?<![\w.])T\(", [DQ, SQ]),
    ".js": (r"\bphone\.t\(", [DQ, SQ, BQ]),
    ".mjs": (r"\bphone\.t\(", [DQ, SQ, BQ]),
    # Mini-programs call phone.t, TypeScript apps tr from "kario".
    ".ts": (r"(?:\bphone\.t|(?<![\w.])tr)\(", [DQ, SQ, BQ]),
    ".tsx": (r"(?:\bphone\.t|(?<![\w.])tr)\(", [DQ, SQ, BQ]),
    ".c": (r"(?<![\w.])tr\(", [DQ]),
    ".cpp": (r"(?<![\w.])tr\(", [DQ]),
    ".html": (None, [DQ, SQ]),
}
VERB = re.compile(r"%[-+# 0]*(?:\[[0-9]+\])?[0-9*]*(?:\.[0-9*]+)?[vTtbcdoOqxXUeEfFgGsp%]")
BASE = "zh-Hans"
OTHERS = ["zh-Hant", "es"]
# Where each language's messages come from, as i18n.Chain: English, the
# source, has no catalog.
CHAIN = {"en": [], "zh-Hans": ["zh-Hans"], "zh-Hant": ["zh-Hant", "zh-Hans"], "es": ["es"]}
ALIKE = ["Call", "Details", "Found (%d)", "Open", "Paused", "Playing", "Rename", "Turn on"]
ALIKE_UNDER = ("shell", "apps")
GO_TR = r"\btr\.T\(\s*(" + DQ + r")\s*\)"
TS_TR = r"(?<![\w.])tr\(\s*(" + DQ + "|" + SQ + r")\s*\)"
# The soft keys' labels (--soft-keys), by language: a translated literal,
# an action's label, its primary flag and its id, and the fields naming an
# action by its id with the key each gives it.
SOFT = {
    ".go": (GO_TR, r"\bLabel:\s*", r"\bPrimary:\s*(?!false\b)\S", r"\bID:\s*",
            [(1, r"\bCenter:\s*|\.Center\s*=(?!=)\s*"), (1, r"\bSubmit:\s*"), (2, r"\bRight:\s*|\.Right\s*=(?!=)\s*")]),
    ".ts": (TS_TR, r"\blabel:\s*", r"\bprimary:\s*true\b", r"\bid:\s*",
            [(1, r"\bcenter:\s*"), (1, r"\bsubmit:\s*"), (2, r"\bright:\s*")]),
}
SOFT[".tsx"] = SOFT[".ts"]
SHELL_LEFT = re.compile(r"(?:\bSoft\[0\]\s*=\s*|\[3\]string\{\s*)" + GO_TR)
SHELL_CENTER = re.compile(r"^func (?:\([^)]*\) )?(?:softLabels|submitLabel)\(.*?^}", re.M | re.S)
GO_HELPER = re.compile(r"\bsdk\.(?:Button\([^,()]+,|Open\()\s*")
GO_ASSIGN = re.compile(r"^[ \t]*(?:var[ \t]+)?([\w.\[\]]+(?:[ \t]*,[ \t]*[\w.\[\]]+)*)[ \t]*:?=(?!=)[ \t]*", re.M)
GO_FUNC = re.compile(r"(?:^func[ \t]+(?:\([^)]*\)[ \t]*)?(\w+)|(\w+)[ \t]*:?=[ \t]*func)\(([^)]*)\)", re.M)
GO_BY_INDEX = re.compile(r"(\w+)\.Actions\[(\d+)\]\.Label")
# karioui's act(id, label, run, options).
TS_ACT = r"(?<![\w.])act\("
IDENT = r"[A-Za-z_]\w*"


def unquote(lit):
    body = lit[1:-1]
    if lit[0] == "`":
        return body
    if lit[0] == "'":
        body = body.replace("\\'", "'").replace('"', '\\"')
    body = re.sub(r"\\u\{([0-9a-fA-F]+)\}", lambda m: chr(int(m.group(1), 16)), body)
    try:
        return json.loads('"' + body + '"')
    except ValueError:
        return body


def sources(d):
    for name in sorted(os.listdir(d)):
        if os.path.splitext(name)[1] in LANGS:
            yield os.path.join(d, name)
    if os.path.isfile(os.path.join(d, "Cargo.toml")):
        for root, _, names in os.walk(os.path.join(d, "src")):
            for name in sorted(names):
                if name.endswith(".rs"):
                    yield os.path.join(root, name)


def verbs(s):
    return [v for v in VERB.findall(s) if v != "%%"]


def opening(src, i):
    """Where the { of the innermost {...} of src around position i is, or -1."""
    depth, a = 0, i
    while a > 0:
        a -= 1
        if src[a] == "}":
            depth += 1
        elif src[a] == "{":
            if depth == 0:
                return a
            depth -= 1
    return -1


def group(src, i):
    """The innermost {...} of src around position i, without the groups
    nested in it, or "" outside any."""
    a = opening(src, i)
    if a < 0:
        return ""
    out, depth = [], 0
    for c in src[a + 1:]:
        if c == "{":
            depth += 1
        elif c == "}":
            if depth == 0:
                return "".join(out)
            depth -= 1
        elif depth == 0:
            out.append(c)
    return ""


def scan(src, i, stops=",;\n"):
    """Where the expression of src from position i ends: at the first of
    stops, or a closing bracket, outside brackets, strings and comments."""
    depth, j = 0, i
    while j < len(src):
        c = src[j]
        if src.startswith("//", j):
            if depth == 0 and "\n" in stops:
                return j
            j = src.find("\n", j)
            if j < 0:
                return len(src)
            continue
        if src.startswith("/*", j):
            k = src.find("*/", j + 2)
            if k < 0:
                return len(src)
            j = k + 2
            continue
        if c in "\"'`":
            k = j + 1
            while k < len(src) and src[k] != c:
                k += 2 if src[k] == "\\" and c != "`" else 1
            j = k + 1
            continue
        if c in "([{":
            depth += 1
        elif c in ")]}":
            if depth == 0:
                return j
            depth -= 1
        elif depth == 0 and c in stops:
            return j
        j += 1
    return j


def expr(src, i):
    """The expression of src from position i (to a comma, a semicolon, the
    end of the line or a closing bracket)."""
    return src[i:scan(src, i)].strip()


def split(src, i, j):
    """src[i:j] at its commas outside brackets: [(part, its position)]."""
    out = []
    while i < j:
        k = min(scan(src, i, ","), j)
        part = src[i:k]
        if part.strip():
            out.append((part.strip(), i + len(part) - len(part.lstrip())))
        i = k + 1
    return out


def call_args(src, i):
    """The arguments of the call whose ( is just before position i."""
    return split(src, i, scan(src, i, ""))


def func_span(src, i):
    """Where the top-level Go function around position i of src is (all of
    src outside any)."""
    a = src.rfind("\nfunc ", 0, i) + 1
    b = src.find("\n}", a)
    if a == 0 or b < i:
        return 0, len(src)
    return a, b + 2


def assigns(src, a, b):
    """The Go assignments in src[a:b]: [(target, value, its position)]."""
    out = []
    for m in GO_ASSIGN.finditer(src, a, b):
        names = [n.strip() for n in m.group(1).split(",")]
        vals = split(src, m.end(), scan(src, m.end(), ";\n"))
        if len(names) == len(vals):
            out += [(n, v, at) for n, (v, at) in zip(names, vals)]
    return out


def go_values(src, i, e, depth=0):
    """The messages Go expression e at position i of src can hold, as far
    as its function shows: a translated literal; a variable, from what is
    assigned to it; a parameter, from what each call in the file passes;
    an action variable's Label."""
    m = re.fullmatch(GO_TR, e) or re.match(r"tr\.T\(\s*(" + DQ + r")\s*,", e)
    if m:
        return {unquote(m.group(1))}
    out = set()
    if depth > 3:
        return out
    a, b = func_span(src, i)
    if re.fullmatch(IDENT, e):
        out |= {x for name, v, at in assigns(src, a, b) if name == e for x in go_values(src, at, v, depth + 1)}
        for f in GO_FUNC.finditer(src, a, b):
            params = [re.match(r"\s*(\w*)", p).group(1) for p in f.group(3).split(",")]
            if e not in params:
                continue
            k = params.index(e)
            ca, cb = (0, len(src)) if f.group(1) else (a, b)
            for c in re.finditer(r"(?<![\w.])(?<!func )" + (f.group(1) or f.group(2)) + r"\(", src[:cb]):
                args = call_args(src, c.end())
                if c.start() >= ca and k < len(args):
                    out |= go_values(src, args[k][1], args[k][0], depth + 1)
    m = re.fullmatch(r"(" + IDENT + r")\.Label", e)
    if m:
        out |= action_labels(src, a, b, m.group(1), depth)
    return out


def action_labels(src, a, b, var, depth=0):
    """The labels Go action variable var takes in src[a:b]: its literal's
    Label and each var.Label = after it."""
    out = set()
    for name, v, at in assigns(src, a, b):
        lit = re.match(r"&?ui\.Action\{", v)
        if name == var + ".Label":
            out |= go_values(src, at, v, depth + 1)
        elif name == var and lit:
            g = group(src, at + lit.end())
            label = re.search(SOFT[".go"][1], g)
            if label:
                out |= go_values(src, at, expr(g, label.end()), depth + 1)
    return out


def indexed_action(src, i, var, n):
    """The n-th action literal in the literal of node variable var in the
    function around position i of src, or ""."""
    a, b = func_span(src, i)
    for name, v, at in assigns(src, a, b):
        lit = re.match(r"&?ui\.Node\{", v)
        if name != var or not lit:
            continue
        brace = at + lit.end() - 1
        acts = re.compile(r"\bActions:\s*\[\]ui\.Action\{").search(src, brace)
        if acts and opening(src, acts.start()) == brace:
            items = call_args(src, acts.end())
            if n < len(items) and items[n][0].startswith("{"):
                return items[n][0]
    return ""


def go_soft(src, found, missed):
    """Adds the soft key labels of Go source src to found ({(slot,
    message)}), and the label expressions it cannot follow to missed."""
    _, label, primary, ident, pages = SOFT[".go"]
    ids = [(slot, expr(src, m.end())) for slot, pat in pages for m in re.finditer(pat, src)]
    for m in re.finditer(label, src):
        a = opening(src, m.start())
        if a < 0:
            continue
        g = group(src, m.start())
        slots = {1} if re.search(primary, g) else set()
        i = re.search(ident, g)
        if i:
            slots |= {slot for slot, id_ in ids if id_ == expr(g, i.end())}
        fa, fb = func_span(src, a)
        bound = re.search(r"(?<![\w.])(" + IDENT + r")\s*:?=\s*&?(?:ui\.Action)?$", src[max(fa, a - 80):a])
        var = bound.group(1) if bound else ""
        if var and re.search(r"(?<![\w.])" + var + r"\.Primary\s*=\s*true\b", src[fa:fb]):
            slots.add(1)
        if not slots:
            continue
        e = expr(src, m.end())
        msgs = go_values(src, m.start(), e) | (action_labels(src, fa, fb, var) if var else set())
        found |= {(slot, msg) for slot in slots for msg in msgs}
        if not msgs:
            missed.add(e)
    for m in GO_HELPER.finditer(src):
        e = expr(src, m.end())
        msgs = go_values(src, m.start(), e)
        found |= {(1, msg) for msg in msgs}
        if not msgs:
            missed.add(e)
    for name, v, at in assigns(src, 0, len(src)):
        m = GO_BY_INDEX.fullmatch(name)
        if not m:
            continue
        g = indexed_action(src, at, m.group(1), int(m.group(2)))
        msgs = go_values(src, at, v) if re.search(primary, g) else set()
        found |= {(1, msg) for msg in msgs}
        if not g or (re.search(primary, g) and not msgs):
            missed.add(name)
    found |= {(0, unquote(m.group(1))) for m in SHELL_LEFT.finditer(src)}
    for f in SHELL_CENTER.finditer(src):
        found |= {(1, unquote(m.group(1))) for m in re.finditer(GO_TR, f.group(0))}


def ts_soft(src, found, missed):
    """go_soft for TypeScript: action literals, and karioui's acts."""
    tr_, label, primary, ident, pages = SOFT[".ts"]
    string = DQ + "|" + SQ

    def act_labels(text, i):
        """The translated literals in the label of the act( whose ( is just
        before position i of text."""
        args = call_args(text, i)
        return {unquote(t.group(1)) for t in re.finditer(tr_, args[1][0])} if len(args) > 1 else set()

    bound = [(m.start(), m.group(1), act_labels(src, m.end())) for m in re.finditer(r"\b(?:const|let)\s+(\w+)\s*=\s*" + TS_ACT, src)]

    def acts(e, at):
        """The labels of the acts expression e before position at can be."""
        out = set().union(*(act_labels(e, m.end()) for m in re.finditer(TS_ACT, e)))
        for name in re.findall(r"(?<![\w.$])" + IDENT, e):
            labels = [l for p, n, l in bound if n == name and p < at]
            out |= labels[-1] if labels else set()
        return out

    def handler(e):
        """Whether e is a function: inline, or a name defined as one."""
        return "=>" in e or e.startswith("function") or bool(re.fullmatch(IDENT, e) and re.search(
            r"\bfunction\s+" + e + r"\b|\b(?:const|let)\s+" + e + r"\s*=\s*(?:async\s+)?(?:function\b|\([^()]*\)[^=;]*=>|\w+\s*=>)", src))

    ids = []
    for slot, pat in pages:
        for m in re.finditer(pat, src):
            e = expr(src, m.end())
            if re.fullmatch(string, e):
                ids.append((slot, unquote(e)))
                continue
            labels = acts(e, m.start())
            found |= {(slot, l) for l in labels}
            if not labels and re.search(r"[A-Za-z_]", e) and e not in ("undefined", "null"):
                missed.add(e)
    for m in re.finditer(label, src):
        g = group(src, m.start())
        i = re.search(ident, g)
        slots = {1} if re.search(primary, g) else set()
        id_ = expr(g, i.end()) if i else ""
        if re.fullmatch(string, id_):
            slots |= {slot for slot, x in ids if x == unquote(id_)}
        if not slots:
            continue
        e = expr(src, m.end())
        t = re.fullmatch(tr_, e)
        found |= {(slot, unquote(t.group(1))) for slot in slots} if t else set()
        if not t:
            missed.add(e)
    for m in re.finditer(r"\bonOk:\s*", src):
        e = expr(src, m.end())
        labels = acts(e, m.start())
        found |= {(1, l) for l in labels}
        if not labels and re.search(TS_ACT, e):
            missed.add(e)
    for m in re.finditer(r"(?<![\w.])Button\(", src):
        args = [a for a, _ in call_args(src, m.end())]
        if len(args) < 2:
            continue
        t = re.fullmatch(tr_, args[0])
        labels = set() if "=>" in args[1] else acts(args[1], m.start())
        fn = not labels and handler(args[1])
        if fn and t:
            labels = {unquote(t.group(1))}
        found |= {(1, l) for l in labels}
        if not labels:
            missed.add(args[0] if fn else args[1])
    for m in re.finditer(TS_ACT, src):
        args = call_args(src, m.end())
        if any(re.search(primary, a) for a, _ in args[2:]):
            found |= {(1, l) for l in act_labels(src, m.end())}


def soft_labels(d, missed=None):
    """The soft key labels of the code beside d's catalogs: {(slot,
    message)}; what cannot be followed goes into missed ({(path, expression)})."""
    found = set()
    for path in sources(d):
        ext = os.path.splitext(path)[1]
        if ext not in SOFT or path.endswith("_test.go"):
            continue
        src = open(path, encoding="utf-8").read()
        lost = set()
        (go_soft if ext == ".go" else ts_soft)(src, found, lost)
        if missed is not None:
            missed |= {(path, " ".join(e.split())) for e in lost}
    return {(slot, msg) for slot, msg in found if not verbs(msg)}


def soft_report(repo, rel):
    """--soft-keys: each soft key label and how each language shows it,
    and what could not be followed."""
    out, missed = [], set()
    for root, subdirs, names in os.walk(repo):
        subdirs[:] = sorted(s for s in subdirs if s not in (".git", "build", "vendor", "target", "node_modules", "testdata"))
        if not os.path.isfile(os.path.join(root, "locale", BASE + ".json")):
            continue
        catalogs = {}
        for lang in [BASE] + OTHERS:
            p = os.path.join(root, "locale", lang + ".json")
            if os.path.isfile(p):
                with open(p, encoding="utf-8") as f:
                    catalogs[lang] = json.load(f)
        for slot, msg in sorted(soft_labels(root, missed)):
            text = {}
            for lang, chain in CHAIN.items():
                text[lang] = next((catalogs[c][msg] for c in chain if msg in catalogs.get(c, {})), msg)
            out.append({"where": rel(root), "slot": slot, "msg": msg, "text": text})
    return {"labels": out, "missed": sorted(f"{rel(p)}: {e}" for p, e in missed)}


def check_dir(d):
    """Returns the problems and, for each other language, the messages it lacks."""
    problems = []
    catalogs = {}
    for name in sorted(os.listdir(os.path.join(d, "locale"))):
        lang, ext = os.path.splitext(name)
        if ext == ".json":
            with open(os.path.join(d, "locale", name), encoding="utf-8") as f:
                catalogs[lang] = json.load(f)
    base = catalogs[BASE]
    used = set()
    for path in sources(d):
        call, kinds = LANGS[os.path.splitext(path)[1]]
        literal = "|".join(kinds)
        src = open(path, encoding="utf-8").read()
        for m in re.finditer(literal, src):
            used.add(unquote(m.group(0)))
        if call is None:
            continue
        for m in re.finditer(call + r"\s*(" + literal + ")", src):
            msg = unquote(m.group(1))
            if msg not in base:
                problems.append(f"{path}: no translation for {msg!r}")
    for lang, catalog in catalogs.items():
        where = f"{d}/locale/{lang}.json"
        if lang not in [BASE] + OTHERS:
            problems.append(f"{where}: {lang} is not a language the system offers ({', '.join([BASE] + OTHERS)})")
        for msg, tr in catalog.items():
            if msg not in used:
                problems.append(f"{where}: {msg!r} is not used")
            if verbs(msg) != verbs(tr):
                problems.append(f"{where}: {msg!r} and its translation have different verbs")
    missing = {lang: sorted(m for m in base if m not in catalogs.get(lang, {})) for lang in OTHERS}
    return problems, len(base), missing


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("-v", action="store_true", help="list the missing messages")
    ap.add_argument("--strict", action="append", default=[], metavar="LANG", help="fail on messages LANG lacks")
    ap.add_argument("--soft-keys", action="store_true", help="print the soft keys' labels as JSON")
    ap.add_argument("repo", nargs="?", default=os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
    args = ap.parse_args()
    repo = args.repo.rstrip("/")
    rel = lambda p: p[len(repo) + 1:] if p.startswith(repo + "/") else p
    if args.soft_keys:
        json.dump(soft_report(repo, rel), sys.stdout, indent=1)
        print()
        return 0
    problems, dirs, msgs = [], 0, 0
    complete = {lang: 0 for lang in OTHERS}
    lacking = {lang: 0 for lang in OTHERS}
    report = []
    alike = {}
    for root, subdirs, names in os.walk(repo):
        subdirs[:] = sorted(s for s in subdirs if s not in (".git", "build", "vendor", "target", "node_modules"))
        if not os.path.isfile(os.path.join(root, "locale", BASE + ".json")):
            continue
        p, n, missing = check_dir(root)
        problems += p
        parts = rel(root).split("/")
        if parts[0] in ALIKE_UNDER and "testdata" not in parts:
            for lang in [BASE] + OTHERS:
                path = os.path.join(root, "locale", lang + ".json")
                if not os.path.isfile(path):
                    continue
                with open(path, encoding="utf-8") as f:
                    catalog = json.load(f)
                for msg in ALIKE:
                    if msg in catalog:
                        alike.setdefault((lang, msg), {}).setdefault(catalog[msg], []).append(rel(root))
        dirs, msgs = dirs + 1, msgs + n
        parts = []
        for lang in OTHERS:
            lack = missing[lang]
            lacking[lang] += len(lack)
            if not lack:
                complete[lang] += 1
            parts.append(f"{lang} {n - len(lack)}/{n}")
            if lang in args.strict and "testdata" not in rel(root).split("/"):
                problems += [f"{root}/locale/{lang}.json: no translation for {m!r}" for m in lack]
        report.append(f"{rel(root)}: " + ", ".join(parts))
        if args.v:
            for lang in OTHERS:
                report += [f"  {lang} lacks {m!r}" for m in missing[lang]]
    for (lang, msg), seen in sorted(alike.items()):
        if len(seen) > 1:
            ways = "; ".join(f"{t!r} in {', '.join(ds)}" for t, ds in sorted(seen.items()))
            problems.append(f"{lang}: {msg!r} is translated differently: {ways}")
    for line in report:
        print("i18n-check:", line)
    for p in problems:
        print("i18n-check:", rel(p))
    for lang in OTHERS:
        print(f"i18n-check: {lang}: {complete[lang]} of {dirs} catalogs complete, {lacking[lang]} messages missing (they fall back)")
    print(f"i18n-check: {dirs} catalogs, {msgs} messages, {len(problems)} problems")
    return 1 if problems else 0


if __name__ == "__main__":
    sys.exit(main())
