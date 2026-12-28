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
app's fails. The glossary (i18n/glossary.json) holds the words agreed for
those catalogs: each message under "terms" must be translated as it says,
and no word under "avoid" may appear (under "en", in the English
messages), the agreed one beside it; "short" lists the short forms agreed
for a soft key or a title the whole wording does not fit, for people.

--soft-keys prints, as JSON, the labels the soft keys can show and how each
language shows them, for phone-paint's tests to measure on each phone's
screen with soft keys (each key has a third of its width) and the Shell's
on the text UI's narrowest row: under "labels", by its key
("slot": 0 the left, 1 the centre, OK, 2 the right), the label of a Go or
TypeScript action literal that is primary (Primary: true or an
expression, or x.Primary = true on its variable) or of sdk.Button and
sdk.Open (centre), of the action a page's Center or an input's Submit
(centre) or a page's Right (right) names by an id (a literal or a
constant) in the same file, of karioui's act() given as a page's center or
right, an onOk, a Button's action or with primary: true, the words of a
frame's three keys as the Shell and the data locked screen set them (in
Soft: [3]string{...}, x.Soft = [3]string{...} or x.Soft[i] =, through
V.F where V is given a struct literal in the same function), and the
Shell's softLabels and submitLabel (centre). A Go label is followed through a variable or a
parameter of its function (what is assigned to it, what each call
passes: in the function around a closure, in the package for a function
or a method), another action variable's Label, a later x.Label = on its
own variable and x.Actions[i].Label = on a node variable's literal (one a
closure of the function makes too), what a function of the package
returns (or a field of the literal it returns; where it returns a
parameter, or a value of its variadic one, what this call passes), and a
table: V.F where V
ranges over or indexes a slice of structs (a function's result, a
variable's literal, another package's: guide.Topics), F in every literal
of that struct in its package, keyed or in its place, a message of the
other package's catalog shown as that catalog has it. A karioui act is
followed through the name it is bound to, an arrow function making it
(its label a parameter), and NAME[0] of an array of them; its label
through the translated literals in it, an object it indexes (NAME[k]) and
the strings of the array a .map() over it runs on. What cannot be
followed is listed under "missed" ("<file>: <expression>"). A label with
format verbs is left out: what fills them is not known here.

--titles prints, as JSON, the pages' titles and how each language shows
them, for phone-paint's test to measure on the bar phones' title bars:
under "titles", what a Go ui.Screen literal's Title holds and what x.Title =
gives a screen variable of its function (followed as a label is; an
untranslated literal, a name like "Wi-Fi", reads the same everywhere), the
translated literals in a TypeScript page's title (an object without a kind,
not a notification's), and each system app's name in its manifest (the
title while the app starts); "spin" when a spinner shares the bar (a Busy
page, an app starting). Titles from data (a contact's name) are listed
under "missed", left unmeasured.

--rows prints, as JSON, for phone-paint's tests to measure on the bar
phones: under "menus", the entries an Options menu can list (each Go
action literal's and karioui act's label that is not hidden, with its key
as the Shell names it and the tick of the value in force, and the Shell's
menuEntry labels and group headers); under "items", the list rows' titles
(a Go KindItem literal's Title, or Text, not a tile's or a chat bubble's;
karioui's Item())
with what ends the row (an icon, a switch, the texts the trailing text
and the badge can be) and whether it wraps; under "dialogs", what a dialog
shows (an action's Confirm, the Shell's "Confirm %s?" for a danger one
without, the Shell's confirmOverlay with its choices, its text also a
sum of strings each followed to one message or literal, a FrameOverlay of a
dialog's kind with its title, lines, choices, footer, note and PIN), each
part the texts it can be. A literal whose fields are parameters of the
function around it counts once per call, each field from what that call
passes. Format verbs are filled (STAND_IN); what cannot be followed is
listed under "missed" ("<file>: <menu|item|dialog>: <expression>").

    scripts/i18n-check.py [-v] [--strict LANG]... [--soft-keys] [--titles] [--rows] [repo]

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
GLOSSARY = os.path.join("i18n", "glossary.json")
GO_TR = r"\btr\.T\(\s*(" + DQ + r")\s*\)"
TS_TR = r"(?<![\w.])tr\(\s*(" + DQ + "|" + SQ + r")\s*\)"
TS_TR_ANY = r"(?<![\w.])tr\(\s*(" + DQ + "|" + SQ + r")\s*[,)]"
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
# A frame's soft keys as the Shell and the data locked screen set them:
# Soft: [3]string{left, centre, right} in a literal, x.Soft = [3]string{...},
# and x.Soft[i] = (alone or among other targets).
FRAME_SOFT = re.compile(r"\bSoft:\s*\[3\]string\{")
FRAME_SOFT_ALL = re.compile(r"(?:\w+\.)*Soft")
FRAME_SOFT_ONE = re.compile(r"(?:\w+\.)*Soft\[([0-2])\]")
SHELL_CENTER = re.compile(r"^func (?:\([^)]*\) )?(?:softLabels|submitLabel)\(.*?^}", re.M | re.S)
GO_HELPER = re.compile(r"\bsdk\.(?:Button\([^,()]+,|Open\()\s*")
GO_ASSIGN = re.compile(r"^[ \t]*(?:var[ \t]+)?([\w.\[\]]+(?:[ \t]*,[ \t]*[\w.\[\]]+)*)[ \t]*:?=(?!=)[ \t]*", re.M)
GO_FUNC = re.compile(r"(?:^func[ \t]+(?:\([^)]*\)[ \t]*)?(\w+)|(\w+)[ \t]*:?=[ \t]*func)\(([^)]*)\)", re.M)
GO_BY_INDEX = re.compile(r"(\w+)\.Actions\[(\d+)\]\.Label")
# karioui's act(id, label, run, options).
TS_ACT = r"(?<![\w.])act\("
IDENT = r"[A-Za-z_]\w*"
# The pages' titles (--titles): a Go screen literal and its spinner, a
# TypeScript page's; an app's name by language, as i18n.Chain.
GO_SCREEN = r"\bui\.Screen\{"
GO_BUSY = r"\bBusy:\s*(?!false\b)\S"
TS_BUSY = r"\bbusy:\s*(?!false\b)\S"
APP_CHAIN = {"en": ["en"], "zh-Hans": ["zh-Hans", "en"], "zh-Hant": ["zh-Hant", "zh-Hans", "en"], "es": ["es", "en"]}
# A table's rows read from another package of this module (guide.Topics),
# found under the checked tree (REPO[0], main sets it).
MODULE = "github.com/kario-os/kario"
REPO = [os.path.dirname(os.path.dirname(os.path.abspath(__file__)))]
# The rows (--rows): the overlays phone-paint does not draw as a dialog
# (paint.rs's overlay()), the keys the Shell names otherwise in a menu
# (keyLabel), and what stands in for a format verb in what is measured: a
# name (an app's, a person's) for a string, 12 for a number.
NOT_DIALOGS = ("menu", "symbols", "scan", "capture", "picker", "incoming", "alarm")
KEY_LABEL = {"left": "←", "right": "→"}
STAND_IN = {"s": "Calendar", "q": "\"Calendar\"", "d": 12, "f": 12.5}


class Foreign(str):
    """A message of another package's catalog (where: its directory), as a
    table's rows read from that package bring it."""

    def __new__(cls, msg, where):
        s = super().__new__(cls, msg)
        s.where = where
        return s

    def __eq__(self, other):
        return str.__eq__(self, other) and getattr(other, "where", None) == self.where

    def __hash__(self):
        return hash((str(self), self.where))


PACKAGES, HOME, CATALOGS = {}, {}, {}


def package(d):
    """The Go files of directory d but its tests: {path: source}; HOME
    tells each source's directory."""
    if d not in PACKAGES:
        files = {}
        for name in sorted(os.listdir(d)) if os.path.isdir(d) else []:
            if name.endswith(".go") and not name.endswith("_test.go"):
                with open(os.path.join(d, name), encoding="utf-8") as f:
                    files[os.path.join(d, name)] = f.read()
        PACKAGES[d] = files
        HOME.update({id(s): d for s in files.values()})
    return PACKAGES[d]


def source(path):
    """The text of source file path (a Go file's as package() has it)."""
    if path.endswith(".go") and not path.endswith("_test.go"):
        return package(os.path.dirname(path))[path]
    with open(path, encoding="utf-8") as f:
        return f.read()


def catalogs_of(d):
    """The catalogs of directory d's code: {lang: {message: translation}}."""
    if d not in CATALOGS:
        CATALOGS[d] = {}
        for lang in [BASE] + OTHERS:
            p = os.path.join(d, "locale", lang + ".json")
            if os.path.isfile(p):
                with open(p, encoding="utf-8") as f:
                    CATALOGS[d][lang] = json.load(f)
    return CATALOGS[d]


def shown(d, msg):
    """How each language shows message msg of d's code (of its own
    package, for a Foreign one)."""
    cats, m = catalogs_of(getattr(msg, "where", d)), str(msg)
    return {lang: next((cats[c][m] for c in chain if m in cats.get(c, {})), m) for lang, chain in CHAIN.items()}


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


def go_values(src, i, e, depth=0, translated=False):
    """The messages Go expression e at position i of src can hold, as far
    as its package shows: a translated literal (any literal under tr.T); a
    variable, from what is assigned to it; a parameter, from what each call
    passes (go_calls); an action variable's Label; what a
    function of the package returns, or the field of the literal it
    returns; a field of a table's rows (table_values)."""
    m = re.fullmatch(GO_TR, e) or re.match(r"tr\.T\(\s*(" + DQ + r")\s*,", e)
    if m:
        return {unquote(m.group(1))}
    if translated and re.fullmatch(DQ, e):
        return plain(e)
    out = set()
    if depth > 3:
        return out
    call = call_of(e)
    if call and call[0] == "T" and e.startswith("tr.T(") and not call[1]:
        arg = e[len("tr.T("):-1].strip()
        return table_values(src, i, arg, depth, True) or go_values(src, i, arg, depth + 1, True)
    rows = table_values(src, i, e, depth, translated)
    if rows is not None:
        return rows
    rows = indexed_values(src, i, e, depth, translated)
    if rows:
        return rows
    a, b = func_span(src, i)
    if re.fullmatch(IDENT, e):
        out |= {x for name, v, at in assigns(src, a, b) if name == e for x in go_values(src, at, v, depth + 1, translated)}
        for f in GO_FUNC.finditer(src, a, b):
            params = [re.match(r"\s*(\w*)", p).group(1) for p in f.group(3).split(",")]
            if e not in params:
                continue
            k = params.index(e)
            for s, args in go_calls(src, f, a, b):
                if k < len(args):
                    out |= go_values(s, args[k][1], args[k][0], depth + 1, translated)
    m = re.fullmatch(r"(" + IDENT + r")\.Label", e)
    if m:
        out |= action_labels(src, a, b, m.group(1), depth)
    if call and not out:
        name, rest, args = call
        field = re.fullmatch(r"\.(" + IDENT + r")", rest)
        if not rest:
            out |= go_results(src, name, depth, translated, (src, i, args))
        elif field:
            out |= go_result_field(src, name, field.group(1), depth, translated)
    return out


def indexed_values(src, i, e, depth, translated=False):
    """For Go expression e = X[k] at position i of src, X a slice, array or
    map literal of strings or a variable given one: what its values hold
    (followed as go_values does, a literal kept as it is)."""
    ix = re.fullmatch(r"(.+?)\[[^\[\]]*\]", e, re.S)
    lit = r"(?:map\[[^\]]*\]|\[[^\]]*\])\w+\{"
    if not ix:
        return set()
    s, at = (e, 0) if re.match(lit, ix.group(1)) else (re.fullmatch(IDENT, ix.group(1)) and go_decl(src, i, ix.group(1))) or (None, 0)
    m = s and re.match(lit, s[at:])
    out = set()
    for item, p in call_args(s, at + m.end()) if m else []:
        c = scan(item, 0, ":")
        v = item[c + 1:].strip() if c < len(item) else item
        out |= go_values(src if s is e else s, i if s is e else p, v, depth + 1, translated) or plain(v)
    return out


def go_calls(src, f, a, b):
    """The arguments of each call of the function GO_FUNC matched as f in
    src (a closure's in src[a:b], the function around it; a function's or
    a method's in its package): [(the call's source, [(argument, its
    position)])]."""
    method = re.match(r"func[ \t]+\(", src[f.start():])
    call = re.compile((r"(?:(?<=\.)|(?<![\w.]))" if method else r"(?<![\w.])") + r"(?<!func )" + (f.group(1) or f.group(2)) + r"\(")
    files = [(src, a, b)]
    if f.group(1):
        files = [(src, 0, len(src))] + [(s, 0, len(s)) for s in package(HOME[id(src)]).values() if s is not src] if id(src) in HOME else [(src, 0, len(src))]
    for s, lo, hi in files:
        for c in call.finditer(s, lo, hi):
            if not s[s.rfind("\n", 0, c.start()) + 1:c.start()].lstrip().startswith("func"):
                yield s, call_args(s, c.end())


def call_of(e):
    """Where Go expression e is a call: the name of the function it calls,
    what follows the call (".F", a field of its result) and its
    arguments; else None."""
    m = re.match(r"(?:" + IDENT + r"\.)*(" + IDENT + r")\(", e)
    if not m:
        return None
    j = scan(e, m.end(), "")
    if j >= len(e) or e[j] != ")":
        return None
    return m.group(1), e[j + 1:].strip(), [a for a, _ in call_args(e, m.end())]


def go_func(src, name):
    """Function name of src's package, or a method so named, src's own
    file first: (its file's source, where it starts, where it ends); None."""
    files = package(HOME[id(src)]).values() if id(src) in HOME else []
    for s in [src] + [f for f in files if f is not src]:
        m = re.search(r"^func[ \t]+(?:\([^)]*\)[ \t]*)?" + name + r"\(", s, re.M)
        if m:
            return s, m.start(), func_span(s, m.end())[1]
    return None


def go_results(src, name, depth, translated=False, call=None):
    """What function name returns first, as go_values follows it (an
    untranslated literal too); a parameter it returns (or a value of its
    variadic one it ranges over), from what call ((source, position,
    arguments)) passes."""
    f = go_func(src, name)
    out = set()
    if not f:
        return out
    s, a, b = f
    params = [re.match(r"\s*(\w*)\s*(\.\.\.)?", p).groups() for p in GO_FUNC.match(s, a).group(3).split(",")] if GO_FUNC.match(s, a) else []
    names = [p for p, _ in params]
    for r in re.compile(r"\breturn[ \t]+").finditer(s, a, b):
        e = expr(s, r.end())
        over = re.search(r"\bfor[ \t]+\w+[ \t]*,[ \t]*" + e + r"[ \t]*:=[ \t]*range[ \t]+(\w+)[ \t]*\{", s[a:r.start()]) if re.fullmatch(IDENT, e) else None
        k = names.index(e) if e in names else names.index(over.group(1)) if over and over.group(1) in names else -1
        if call and k >= 0:
            cs, at, args = call
            given = args[k:] if params[k][1] or over else args[k:k + 1]
            out |= set().union(*(go_values(cs, at, x, depth + 1, translated) or plain(x) for x in given))
        elif k < 0:
            out |= go_values(s, r.start(), e, depth + 1, translated) or plain(e)
    return out


def go_result_field(src, name, field, depth, translated=False):
    """What field holds in the literals function name returns."""
    f = go_func(src, name)
    out = set()
    if f:
        s, a, b = f
        for r in re.compile(r"\breturn[ \t]+").finditer(s, a, b):
            lit = re.match(r"&?[\w.]+\{", s[r.end():])
            g = group(s, r.end() + lit.end()) if lit else ""
            m = re.search(r"\b" + field + r":\s*", g)
            if m:
                e = expr(g, m.end())
                out |= go_values(s, r.end(), e, depth + 1, translated) or plain(e)
    return out


def go_import(src, pkg):
    """The directory of package pkg of this module that src imports, or None."""
    for m in re.finditer(r"(?:^|[(\s])(?:(\w+)[ \t]+)?\"" + re.escape(MODULE) + r"/([^\"]+)\"", src):
        if (m.group(1) or m.group(2).rsplit("/", 1)[-1]) == pkg:
            return os.path.join(REPO[0], m.group(2))
    return None


def struct_fields(body):
    """The names of a struct type's fields, in order, from its body."""
    names = []
    for decl in re.split(r"[;\n]", re.sub(r"//[^\n]*|`[^`]*`", "", body)):
        m = re.match(r"\s*(" + IDENT + r"(?:\s*,\s*" + IDENT + r")*)\s+[^\s,]", decl)
        if m:
            names += [n.strip() for n in m.group(1).split(",")]
        elif re.search(IDENT, decl):
            names.append(re.findall(IDENT, decl)[-1])
    return names


def rows_in(src, brace, n):
    """The literals n tables deep in the literal whose { is at position
    brace of src (the rows of a []T, n = 1, elided): their {s' positions."""
    if n == 0:
        return [brace]
    return [r for item, at in call_args(src, brace + 1) if item.startswith("{") for r in rows_in(src, at, n - 1)]


def table_type(src, i, x, depth=0):
    """The rows of the table Go expression x at position i of src is:
    (the directory of their struct's package, its field names, [(source,
    the position of a row's {)]), or None: a function's or variable's
    literal of []T (a struct type of the package that has the function, all
    its literals of T rows), of []struct{...} (the literal's rows)."""
    if depth > 2:
        return None
    here = HOME.get(id(src))
    m = re.fullmatch(r"(?:(" + IDENT + r")\.)?(" + IDENT + r")\(.*\)", x, re.S)
    if m:
        d = go_import(src, m.group(1)) if m.group(1) else None
        files = list(package(d).values()) if d else [src]
        f = None
        for s in files:
            f = f or (re.search(r"^func[ \t]+(?:\([^)]*\)[ \t]*)?" + m.group(2) + r"\(", s, re.M) and s)
        if not f:
            f = go_func(src, m.group(2))
            f = f and f[0]
        sig = f and re.search(r"^func[ \t]+(?:\([^)]*\)[ \t]*)?" + m.group(2) + r"\([^)]*\)[ \t]*((?:\[\])+)(?:(" + IDENT + r")\.)?(" + IDENT + r")[ \t]*\{", f, re.M)
        if not sig:
            return None
        d = go_import(f, sig.group(2)) if sig.group(2) else (d or HOME.get(id(f), here))
        return struct_table(d, sig.group(3)) if d else None
    if not re.fullmatch(IDENT, x):
        return None
    decl = go_decl(src, i, x)
    if not decl:
        return None
    s, at = decl
    if re.match(r"(?:\[\])+", s[at:]):
        return literal_table(s, at, here)
    return table_type(s, at, expr(s, at), depth + 1)


def go_decl(src, i, x):
    """Where what variable x at position i of src is given starts: (its
    source, the position), a local of the function around i first, then
    one of the package; None."""
    a, _ = func_span(src, i)
    here = HOME.get(id(src))
    for s, lo, hi in [(src, a, i)] + ([(s, 0, len(s)) for s in package(here).values()] if here else []):
        decl = None
        for decl in re.finditer(r"(?:\bvar[ \t]+|^[ \t]*)" + x + r"[ \t]*:?=[ \t]*", s[:hi], re.M):
            pass
        if decl and decl.start() >= lo:
            return s, decl.end()
    return None


def literal_table(s, j, d):
    """The rows of the slice literal at position j of s, []struct{...}{...}
    (its own) or []T{...} (every literal of T, a struct of directory d's
    package): (d, field names, rows) as table_type, or None."""
    lit = re.match(r"((?:\[\])+)struct[ \t]*\{", s[j:])
    if lit:
        close = scan(s, j + lit.end(), "")
        if s[close + 1:close + 2] != "{":
            return None
        return d, struct_fields(s[j + lit.end():close]), [(s, r) for r in rows_in(s, close + 1, lit.group(1).count("[]"))]
    lit = re.match(r"((?:\[\])+)(" + IDENT + r")\{", s[j:])
    return struct_table(d, lit.group(2)) if lit else None


def struct_table(d, name):
    """Struct type name of directory d's package as a table: (d, its field
    names, every literal of it in the package as a row), or None."""
    files = package(d).values()
    for s in files:
        t = re.search(r"\btype[ \t]+" + name + r"[ \t]+struct[ \t]*\{", s)
        if t:
            fields = struct_fields(s[t.end():scan(s, t.end(), "")])
            break
    else:
        return None
    rows = []
    for s in files:
        for m in re.finditer(r"(?<![\w.])((?:\[\])*)" + name + r"\{", s):
            rows += [(s, r) for r in rows_in(s, m.end() - 1, m.group(1).count("[]"))]
    return d, fields, rows


def table_values(src, i, e, depth, translated=False):
    """The values field F of a table's rows takes, for Go expression e =
    V.F at position i of src (V a row of the table: ranging over it, a
    literal's or another's, indexing it, or a parameter of its struct
    type) or V[k].F (V the table): F in each row of the table, keyed or in
    its place (table_type), followed in the package that has them as
    go_values follows an expression, a literal kept as it is (translated:
    under tr.T); None where e is neither."""
    m = re.fullmatch(r"(" + IDENT + r")(\[[^\]]*\])?\.(" + IDENT + r")", e)
    if not m or depth > 3:
        return None
    v, index, field = m.groups()
    here, (a, _) = HOME.get(id(src)), func_span(src, i)
    rows, last = table_type(src, i, v) if index else None, -1
    for r in re.compile(r"\bfor[ \t]+(?:\w+[ \t]*,[ \t]*)?" + v + r"[ \t]*:=[ \t]*range[ \t]+").finditer(src, a, i) if not index else []:
        x = re.match(r"([^\n{]+?)[ \t]*\{", src[r.end():])
        lit = re.match(r"(?:\[\])+", src[r.end():])
        rows, last = literal_table(src, r.end(), here) if lit else x and table_type(src, r.start(), x.group(1)), r.start()
    for name, x, pos in assigns(src, a, i) if not index else []:
        ix = re.fullmatch(r"(.+)\[[^\]]*\]", x)
        if name == v and ix and pos > last:
            rows, last = table_type(src, pos, ix.group(1)), pos
    if not index and last < 0:
        t = param_type(src, i, v)
        rows = t and here and struct_table(here, t)
    if not rows:
        return None
    d, fields, lits = rows
    if field not in fields:
        return None
    k, out = fields.index(field), set()
    for s, brace in lits:
        items = call_args(s, brace + 1)
        if items and re.match(IDENT + r"\s*:(?!=)", items[0][0]):
            item = next(((x, p) for x, p in items if re.match(field + r"\s*:", x)), None)
            if item:
                c = item[0].index(":") + 1
                item = (item[0][c:].strip(), item[1] + c)
        else:
            item = items[k] if k < len(items) else None
        if item:
            out |= go_values(s, item[1], item[0], depth + 1, translated) or plain(item[0])
    if d != HOME.get(id(src)):
        out = {Foreign(x, d) for x in out}
    return out


def param_type(src, i, v):
    """The type parameter v of the function around position i of src is
    declared with (T of a *T), or None."""
    a, _ = func_span(src, i)
    out = None
    for f in GO_FUNC.finditer(src, a, i):
        body = src.find("{", f.end())
        if body < 0 or body > i or scan(src, body + 1, "") < i:
            continue
        names = []
        for p in f.group(3).split(","):
            m = re.match(r"\s*(\w+)(?:\s+\*?(\w+))?\s*$", p)
            names = names + [m.group(1)] if m else []
            if m and m.group(2):
                out = m.group(2) if v in names else out
                names = []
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
        made = call_of(v) if name == var and not lit else None
        # A node a helper of the function makes (n := item(...)): its literal.
        helper = made and re.compile(r"(?<![\w.])" + made[0] + r"[ \t]*:?=[ \t]*func\(").search(src, a, at)
        node = helper and re.compile(r"&?ui\.Node\{").search(src, helper.end(), at)
        if name != var or not (lit or node):
            continue
        brace = at + lit.end() - 1 if lit else node.end() - 1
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
    frame_soft(src, found, missed)
    for f in SHELL_CENTER.finditer(src):
        found |= {(1, unquote(m.group(1))) for m in re.finditer(GO_TR, f.group(0))}


def frame_soft(src, found, missed):
    """Adds the soft keys Go source src gives a frame (FRAME_SOFT: each of
    the three, the right one too) to found, each followed as an action's
    label is or, for V.F, through the literal V is given (literal_field);
    a copy of another frame's key (p.Soft[1]) is measured where that one is
    set. What cannot be followed goes into missed."""
    keys = [(i, e, at) for m in FRAME_SOFT.finditer(src) for i, (e, at) in enumerate(call_args(src, m.end()))]
    for name, v, at in assigns(src, 0, len(src)):
        lit = re.match(r"\[3\]string\{", v)
        if lit and FRAME_SOFT_ALL.fullmatch(name):
            keys += [(i, e, at + p) for i, (e, p) in enumerate(call_args(v, lit.end()))]
        one = FRAME_SOFT_ONE.fullmatch(name)
        if one:
            keys.append((int(one.group(1)), v, at))
    for slot, e, at in keys:
        if e == '""' or FRAME_SOFT_ONE.fullmatch(e):
            continue
        msgs = go_values(src, at, e) or literal_field(src, at, e)
        found |= {(slot, msg) for msg in msgs}
        if not msgs:
            missed.add(e)


def literal_field(src, i, e):
    """For Go expression e = V.F at position i of src, V a variable of the
    function around i given a struct literal (node := shell.FrameNode{...}):
    what F holds there, followed as go_values follows it."""
    m = re.fullmatch(r"(" + IDENT + r")\.(" + IDENT + r")", e)
    out = set()
    if not m:
        return out
    a, b = func_span(src, i)
    for name, v, at in assigns(src, a, b):
        lit = re.match(r"&?[\w.]+\{", v)
        if name != m.group(1) or not lit:
            continue
        g = group(src, at + lit.end())
        f = re.search(r"(?<![\w.])" + m.group(2) + r":\s*", g)
        if f:
            out |= go_values(src, at, expr(g, f.end()))
    return out


def ts_soft(src, found, missed):
    """go_soft for TypeScript: action literals, and karioui's acts."""
    tr_, label, primary, ident, pages = SOFT[".ts"]
    string = DQ + "|" + SQ

    def act_labels(text, i, at):
        """The messages of the label of the act( whose ( is just before
        position i of text (at, in src): ts_values."""
        args = call_args(text, i)
        return ts_values(src, args[1][0], at) if len(args) > 1 else set()

    bound = [(m.start(), m.group(1), act_labels(src, m.end(), m.start())) for m in re.finditer(r"\b(?:const|let)\s+(\w+)\s*=\s*" + TS_ACT, src)]
    helpers = {h: k for h, (k, _, _) in ts_helpers(src).items()}

    def acts(e, at, depth=0):
        """The labels of the acts expression e before position at can be:
        an act, a name bound to one, a helper's act, the first of an array
        of them a name holds (NAME[0])."""
        out = set().union(*(act_labels(e, m.end(), at) for m in re.finditer(TS_ACT, e)))
        for name in re.findall(r"(?<![\w.$])" + IDENT, e):
            labels = [l for p, n, l in bound if n == name and p < at]
            out |= labels[-1] if labels else set()
        for h, k in helpers.items():
            for m in re.finditer(r"(?<![\w.$])" + h + r"\(", e):
                args = call_args(e, m.end())
                out |= ts_values(src, args[k][0], at) if k < len(args) else set()
        for m in re.finditer(r"(?<![\w.$])(" + IDENT + r")\[0\]", e):
            decl = [d for d in re.finditer(r"\b(?:const|let)\s+" + m.group(1) + r"\s*=\s*", src) if d.start() < at]
            if not decl or depth > 1:
                continue
            j = decl[-1].end()
            end = scan(src, j, ";")
            while j < end:
                if src[j] == "[":
                    first = call_args(src, j + 1)
                    out |= acts(first[0][0], at, depth + 1) if first else set()
                    j = scan(src, j + 1, "")
                elif src[j] in "({":
                    j = scan(src, j + 1, "")
                elif src[j] in "\"'`":
                    q, j = src[j], j + 1
                    while j < end and src[j] != q:
                        j += 2 if src[j] == "\\" else 1
                j += 1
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
            found |= {(1, l) for l in act_labels(src, m.end(), m.start())}


def ts_helpers(src):
    """The arrow functions of TypeScript src making a karioui act with a
    label they are given: {name: (that parameter's place, where its act(
    is, the place of the one it gives as the act's key or None)}."""
    out = {}
    for m in re.finditer(r"\bconst\s+(" + IDENT + r")\s*=\s*\(([^)]*)\)\s*(?::[^=]*)?=>\s*" + TS_ACT, src):
        params, args = [p.split(":")[0].strip() for p in m.group(2).split(",")], call_args(src, m.end())
        if len(args) > 1 and args[1][0] in params:
            key = re.search(r"[{,]\s*key\s*(?::\s*(" + IDENT + r"))?\s*[,}]", args[3][0]) if len(args) > 3 else None
            key = key and (key.group(1) or "key")
            out[m.group(1)] = (params.index(args[1][0]), m.end() - len("act("), params.index(key) if key in params else None)
    return out


def ts_values(src, e, at):
    """The messages TypeScript label expression e, before position at of
    src, can be: its translated literals, those of an object it indexes
    (a table: NAME[k]), and for a parameter of a .map() it is in, the
    strings of the array that runs over (kept as they are)."""
    out = {unquote(t.group(1)) for t in re.finditer(TS_TR_ANY, e)}
    for m in re.finditer(r"(?<![\w.$])(" + IDENT + r")\s*\[", e):
        d = re.search(r"\b(?:const|let)\s+" + m.group(1) + r"\b(?:[^=;\n]|=>)*=\s*\{", src)
        if d:
            out |= {unquote(t.group(1)) for t in re.finditer(TS_TR_ANY, src[d.end():scan(src, d.end(), "")])}
    bare = re.sub(DQ + "|" + SQ + "|" + BQ, '""', e)
    for name in set(re.findall(r"(?<![\w.$])(" + IDENT + r")(?![\w(])", bare)):
        maps = list(re.finditer(r"\b(" + IDENT + r")\.map\(\s*\(?\s*" + name + r"\b", src[:at]))
        d = maps and re.search(r"\b(?:const|let)\s+" + maps[-1].group(1) + r"\s*=\s*\[", src)
        if d:
            out |= {unquote(x) for x, _ in call_args(src, d.end()) if re.fullmatch(DQ + "|" + SQ, x)}
    return out


def soft_labels(d, missed=None):
    """The soft key labels of the code beside d's catalogs: {(slot,
    message)}; what cannot be followed goes into missed ({(path, expression)})."""
    found = set()
    for path in sources(d):
        ext = os.path.splitext(path)[1]
        if ext not in SOFT or path.endswith("_test.go"):
            continue
        src = source(path)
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
        for slot, msg in sorted(soft_labels(root, missed)):
            out.append({"where": rel(root), "slot": slot, "msg": msg, "text": shown(root, msg)})
    return {"labels": out, "missed": sorted(f"{rel(p)}: {e}" for p, e in missed)}


def plain(e):
    """An untranslated Go string literal (a name like "Wi-Fi"), which reads
    the same in every language, as a set of the one message."""
    return {unquote(e)} if re.fullmatch(DQ, e) and e != '""' else set()


def go_titles(src, found, missed):
    """Adds the page titles of Go source src to found ({(spins,
    message)}): a screen literal's Title and x.Title = on a screen variable
    of its function, followed as a soft key's label, or an untranslated
    literal; what cannot be followed goes into missed."""
    for m in re.finditer(GO_SCREEN, src):
        g = group(src, m.end())
        t = re.search(r"\bTitle:\s*", g)
        if not t:
            continue
        e = expr(g, t.end())
        msgs = go_values(src, m.start(), e) or plain(e)
        found |= {(bool(re.search(GO_BUSY, g)), msg) for msg in msgs}
        if not msgs:
            missed.add(e)
    for name, v, at in assigns(src, 0, len(src)):
        m = re.fullmatch(r"(" + IDENT + r")\.Title", name)
        if not m:
            continue
        a, b = func_span(src, at)
        lit = re.search(r"(?<![\w.])" + m.group(1) + r"\s*:?=\s*&?" + GO_SCREEN, src[a:b])
        if not lit and not re.search(r"(?<![\w.])" + m.group(1) + r"\s+\*?ui\.Screen\b", src[a:b]):
            continue
        busy = bool(lit and re.search(GO_BUSY, group(src, a + lit.end())))
        msgs = go_values(src, at, v) or plain(v)
        found |= {(busy, msg) for msg in msgs}
        if not msgs:
            missed.add(v)


def ts_titles(src, found):
    """go_titles for TypeScript: the translated literals in a page's
    title, an object without a kind that is not a notification's."""
    for m in re.finditer(r"\btitle:\s*", src):
        a = opening(src, m.start())
        g = group(src, m.start())
        if a < 0 or re.search(r"\bnotify\(\s*$", src[max(0, a - 20):a]) or re.search(r"\bkind:", g):
            continue
        busy = bool(re.search(TS_BUSY, g))
        found |= {(busy, unquote(t.group(1))) for t in re.finditer(TS_TR, expr(src, m.end()))}


def titles(d, missed):
    """The page titles of the code beside d's catalogs: {(spins,
    message)}; what cannot be followed goes into missed ({(path,
    expression)})."""
    found = set()
    for path in sources(d):
        ext = os.path.splitext(path)[1]
        if ext not in SOFT or path.endswith("_test.go"):
            continue
        src = source(path)
        lost = set()
        if ext == ".go":
            go_titles(src, found, lost)
        else:
            ts_titles(src, found)
        missed |= {(path, " ".join(e.split())) for e in lost}
    return {(spin, msg) for spin, msg in found if not verbs(msg)}


def app_name(m, lang):
    """A manifest's name in lang, as the system picks it."""
    base = m.get("lang") or BASE
    for l in APP_CHAIN[lang]:
        if l == base:
            return m["name"]
        name = m.get("locales", {}).get(l, {}).get("name")
        if name:
            return name
    return m["name"]


def title_report(repo, rel):
    """--titles: each page title and how each language shows it, and
    what could not be followed."""
    out, missed = [], set()
    for root, subdirs, names in os.walk(repo):
        subdirs[:] = sorted(s for s in subdirs if s not in (".git", "build", "vendor", "target", "node_modules", "testdata"))
        if not os.path.isfile(os.path.join(root, "locale", BASE + ".json")):
            continue
        for spin, msg in sorted(titles(root, missed)):
            out.append({"where": rel(root), "msg": msg, "spin": spin, "text": shown(root, msg)})
    apps = os.path.join(repo, "apps")
    for name in sorted(os.listdir(apps)) if os.path.isdir(apps) else []:
        path = os.path.join(apps, name, "manifest.json")
        if not os.path.isfile(path):
            continue
        with open(path, encoding="utf-8") as f:
            m = json.load(f)
        out.append({"where": rel(path), "msg": app_name(m, "en"), "spin": True, "text": {lang: app_name(m, lang) for lang in CHAIN}})
    return {"titles": out, "missed": sorted(f"{rel(p)}: {e}" for p, e in missed)}


def fill(text, *given):
    """text with its format verbs filled: by given ({lang: text} each, in
    order, for language lang) where given, the rest as STAND_IN says."""
    given = list(given)

    def one(m):
        v = re.sub(r"\[[0-9]+\]", "", m.group(0)).replace("*", "")
        if v == "%%":
            return "%"
        if given:
            return given.pop(0)
        if v[-1] in "dxXobcU":
            return (v[:-1] + "d") % STAND_IN["d"]
        if v[-1] in "eEfFgG":
            return (v[:-1] + "f") % STAND_IN["f"]
        return STAND_IN["q" if v[-1] == "q" else "s"]

    return VERB.sub(one, text)


def texts(d, msg, *given):
    """How each language shows message msg of d's code, its verbs filled
    (fill; given by language)."""
    return {lang: fill(t, *(g[lang] for g in given)) for lang, t in shown(d, msg).items()}


def go_fields(src, brace):
    """The keyed fields of the Go literal whose { is at position brace of
    src: {name: (expression, its position)}."""
    out = {}
    for item, at in call_args(src, brace + 1):
        m = re.match(r"(" + IDENT + r")\s*:(?!=)\s*", item)
        if m:
            out[m.group(1)] = (item[m.end():].strip(), at + m.end())
    return out


def go_instances(src, brace, names):
    """The fields names of the Go literal whose { is at position brace of
    src as each use of it fills them: [{name: (source, position,
    expression)}], one per call of the function around it where some are
    its parameters (each from what that call passes), else the one."""
    fields = {n: (src, p, e) for n, (e, p) in go_fields(src, brace).items() if n in names}
    a, b = func_span(src, brace)
    around = None
    for f in GO_FUNC.finditer(src, a, brace):
        body = src.find("{", f.end())
        if 0 <= body < brace and scan(src, body + 1, "") > brace:
            around = f
    params = [re.match(r"\s*(\w*)", p).group(1) for p in around.group(3).split(",")] if around else []
    given = {n: params.index(e) for n, (_, _, e) in fields.items() if e and e in params}
    if not given:
        return [fields]
    out = []
    for s, args in go_calls(src, around, a, b):
        one = dict(fields)
        for n, k in given.items():
            if k < len(args):
                one[n] = (s, args[k][1], args[k][0])
        out.append(one)
    return out or [fields]


def joined(d, src, at, e):
    """Go expression e (at position at of src, d's code) as a sum of
    strings each followed to one message or literal: how each language
    shows it; None where it is not one."""
    parts, i = [], 0
    while i < len(e):
        k = scan(e, i, "+")
        parts.append(e[i:k].strip())
        i = k + 1
    shows = []
    for p in parts if len(parts) > 1 else []:
        v = go_values(src, at, p) or plain(p)
        if len(v) != 1:
            return None
        shows.append(texts(d, next(iter(v))))
    return {lang: "".join(t[lang] for t in shows) for lang in shows[0]} if shows else None


def go_texts(use, name):
    """The messages field name of a literal's use holds (go_values, or an
    untranslated literal)."""
    if name not in use:
        return set()
    s, at, e = use[name]
    return go_values(s, at, e) or plain(e)


def set_(use, name):
    """Whether field name of a literal's use is given something but "",
    nil or false."""
    return name in use and use[name][2] not in ('""', "nil", "false")


def go_list(use, name):
    """Field name of a literal's use given as a []string{...}: the
    messages each of its strings holds; None where it is not, or one of
    them cannot be followed."""
    if not set_(use, name):
        return []
    s, at, e = use[name]
    if not e.startswith("[]string{"):
        return None
    out = [go_values(s, p, x) or plain(x) for x, p in call_args(s, s.index("{", at) + 1)]
    return None if any(not x for x in out) else out


def go_literals(src, t):
    """Where the { of each Go literal of type t (a pattern) in src is: a
    t{...}, and each element of a []t{...}."""
    out = [m.end() - 1 for m in re.finditer(r"(?<![\]\w.])" + t + r"\{", src)]
    for m in re.finditer(r"\[\]" + t + r"\{", src):
        out += [at for item, at in call_args(src, m.end()) if item.startswith("{")]
    return out


def go_rows(src, d, rows, missed):
    """Adds the menu entries, list rows and dialogs of Go source src (of
    d's code) to rows; what cannot be followed to missed ({(kind,
    expression)})."""
    shell = os.path.join(REPO[0], "shell")
    for brace in go_literals(src, r"ui\.Action"):
        for use in go_instances(src, brace, ("Label", "Key", "Hidden", "Checked", "Confirm", "Group")):
            if "Label" not in use or set_(use, "Hidden"):
                continue
            labels = go_texts(use, "Label")
            if not labels:
                missed.add(("menu", use["Label"][2]))
            key = use.get("Key", (0, 0, '""'))[2]
            key = KEY_LABEL.get(unquote(key), unquote(key)) if re.fullmatch(DQ, key) else ""
            for msg in labels:
                add_menu(rows, d, msg, key, set_(use, "Checked"))
            if set_(use, "Confirm"):
                asks = go_texts(use, "Confirm")
                for msg in asks:
                    add_dialog(rows, d, "confirm", msg, [], [[texts(d, msg)]], [[texts(shell, "Confirm")], [texts(shell, "Cancel")]])
                if not asks:
                    missed.add(("dialog", use["Confirm"][2]))
            elif "Danger" in use.get("Group", (0, 0, ""))[2]:
                for msg in labels:
                    add_dialog(rows, d, "confirm", msg, [], [[texts(shell, "Confirm %s?", texts(d, msg))]], [[texts(shell, "Confirm")], [texts(shell, "Cancel")]])
    for brace in go_literals(src, "menuEntry"):
        for use in go_instances(src, brace, ("label", "key", "group")):
            key = use.get("key", (0, 0, '""'))
            keys = [unquote(key[2])] if re.fullmatch(DQ, key[2]) else [unquote(v) for n, v, _ in assigns(src, *func_span(src, key[1])) if n == key[2] and re.fullmatch(DQ, v)]
            for msg in go_texts(use, "label"):
                add_menu(rows, d, msg, max(keys, key=len, default=""), False)
            for msg in go_texts(use, "group"):
                add_menu(rows, d, msg, "", False, True)
    for m in re.finditer(r"\bKind:\s*ui\.KindItem\b", src):
        brace = opening(src, m.start())
        names = ("Title", "Text", "Icon", "IconImage", "Image", "Wifi", "Switch", "Badge", "Trailing", "Wrap", "Style")
        for use in go_instances(src, brace, names) if brace >= 0 else []:
            title = "Title" if set_(use, "Title") else "Text"
            if title not in use or re.search(r"(?i)tile|bubble", use.get("Style", (0, 0, ""))[2]):
                continue
            msgs = go_texts(use, title)
            if not msgs:
                missed.add(("item", use[title][2]))
            ends = {k: [texts(d, x) for x in sorted(go_texts(use, k))] for k in ("Trailing", "Badge")}
            for msg in msgs:
                add_item(rows, d, msg, any(set_(use, k) for k in ("Icon", "IconImage", "Image", "Wifi")), set_(use, "Switch"), set_(use, "Wrap"), ends["Trailing"], ends["Badge"])
    for m in re.finditer(r"\bconfirmOverlay\{", src):
        for use in go_instances(src, m.end() - 1, ("text", "yes", "no")):
            if "text" not in use:
                continue
            choices = [[texts(d, x) for x in sorted(go_texts(use, k))] or [texts(shell, default)] for k, default in (("yes", "Confirm"), ("no", "Cancel"))]
            bodies = go_texts(use, "text")
            for msg in bodies:
                add_dialog(rows, d, "confirm", msg, [], [[texts(d, msg)]], choices)
            whole = None if bodies else joined(d, *use["text"])
            if whole:
                add_dialog(rows, d, "confirm", whole["en"].split("\n")[0], [], [[whole]], choices)
            elif not bodies:
                missed.add(("dialog", use["text"][2]))
    for m in re.finditer(r"\bFrameOverlay\{", src):
        kind = go_fields(src, m.end() - 1).get("Kind", ("", 0))[0]
        if not re.fullmatch(DQ, kind) or unquote(kind) in NOT_DIALOGS:
            continue
        for use in go_instances(src, m.end() - 1, ("Title", "Lines", "Choices", "Footer", "Note", "PIN")):
            title = go_texts(use, "Title")
            if set_(use, "Title") and not title:
                missed.add(("dialog", use["Title"][2]))
            lists = {k: go_list(use, k) for k in ("Lines", "Choices", "Footer")}
            missed |= {("dialog", use[k][2]) for k, v in lists.items() if v is None}
            lists = {k: [[texts(d, x) for x in sorted(alts)] for alts in v or []] for k, v in lists.items()}
            note = [texts(d, x) for x in sorted(go_texts(use, "Note"))]
            if not title and not lists["Lines"]:
                continue
            for msg in sorted(title) or [""]:
                add_dialog(rows, d, unquote(kind), msg or "(" + unquote(kind) + ")", [texts(d, msg)] if msg else [], lists["Lines"], lists["Choices"], lists["Footer"], note, set_(use, "PIN"))


def ts_rows(src, d, rows, missed):
    """go_rows for TypeScript: karioui's act()s (their confirm and danger
    group), and its Item()s."""
    shell = os.path.join(REPO[0], "shell")

    def option(opts, name):
        m = re.search(r"\b" + name + r":\s*", opts)
        return expr(opts, m.end()) if m else ""

    helpers = ts_helpers(src)
    inside = {at for _, at, _ in helpers.values()}
    calls = [(m, 1, None) for m in re.finditer(TS_ACT, src) if m.start() not in inside]
    calls += [(m, k, key) for h, (k, _, key) in helpers.items() for m in re.finditer(r"(?<![\w.$])" + h + r"\(", src)]
    for m, k, given in calls:
        args = call_args(src, m.end())
        opts = args[3][0] if m.group(0) == "act(" and len(args) > 3 else ""
        if len(args) <= k or option(opts, "hidden") == "true":
            continue
        labels = ts_values(src, args[k][0], m.start())
        if not labels:
            missed.add(("menu", args[k][0]))
        key = args[given][0] if given is not None and given < len(args) else option(opts, "key")
        key = unquote(key) if re.fullmatch(DQ + "|" + SQ, key) else ""
        for msg in labels:
            add_menu(rows, d, msg, KEY_LABEL.get(key, key), False)
        ask = option(opts, "confirm")
        if ask:
            for msg in ts_values(src, ask, m.start()):
                add_dialog(rows, d, "confirm", msg, [], [[texts(d, msg)]], [[texts(shell, "Confirm")], [texts(shell, "Cancel")]])
        elif "danger" in option(opts, "group"):
            for msg in labels:
                add_dialog(rows, d, "confirm", msg, [], [[texts(shell, "Confirm %s?", texts(d, msg))]], [[texts(shell, "Confirm")], [texts(shell, "Cancel")]])
    for m in re.finditer(r"(?<![\w.])Item\(", src):
        args = call_args(src, m.end())
        if not args:
            continue
        opts = args[1][0] if len(args) > 1 else ""
        msgs = ts_values(src, args[0][0], m.start())
        if not msgs:
            missed.add(("item", args[0][0]))
        ends = {k: [texts(d, x) for x in sorted(ts_values(src, option(opts, k), m.start()))] for k in ("trailing", "badge")}
        icon = any(option(opts, k) not in ("", '""', "undefined") for k in ("icon", "src", "thumb"))
        for msg in msgs:
            add_item(rows, d, msg, icon, False, False, ends["trailing"], ends["badge"])


def add_menu(rows, d, msg, key, checked, header=False):
    """A menu's entry: message msg of d's code, beside key, ticked where
    it is the value in force (the Shell's actionLabel); or a header."""
    text = {lang: ("✓ " if checked else "") + t for lang, t in texts(d, msg).items()}
    row = {"where": d, "msg": msg, "key": key, "header": header, "text": text}
    rows["menus"].setdefault(json.dumps(row, sort_keys=True), row)


def add_item(rows, d, msg, icon, switch, wrap, trailing, badge):
    """A list row titled msg of d's code; what else it has (an icon, a
    switch, the texts its trailing text and badge can be) and whether it
    wraps."""
    row = {"where": d, "msg": msg, "text": texts(d, msg), "icon": icon, "switch": switch, "wrap": wrap, "trailing": trailing, "badge": badge}
    rows["items"].setdefault(json.dumps(row, sort_keys=True), row)


def add_dialog(rows, d, kind, msg, title, lines, choices, footer=(), note=(), pin=False):
    """A dialog of d's code (msg names it): its title, lines, choices and
    footer's lines, each the texts it can be ([{lang: text}]), and its
    note's, and whether a PIN's dots show."""
    row = {"where": d, "kind": kind, "msg": msg, "title": title, "lines": lines, "choices": choices, "footer": list(footer), "note": list(note), "pin": pin}
    rows["dialogs"].setdefault(json.dumps(row, sort_keys=True), row)


def rows_report(repo, rel):
    """--rows: the menus' entries, the list rows and the dialogs, with how
    each language shows them, and what could not be followed."""
    rows, missed = {"menus": {}, "items": {}, "dialogs": {}}, set()
    for root, subdirs, names in os.walk(repo):
        subdirs[:] = sorted(s for s in subdirs if s not in (".git", "build", "vendor", "target", "node_modules", "testdata"))
        if not os.path.isfile(os.path.join(root, "locale", BASE + ".json")):
            continue
        for path in sources(root):
            ext = os.path.splitext(path)[1]
            if ext not in SOFT or path.endswith("_test.go"):
                continue
            lost = set()
            (go_rows if ext == ".go" else ts_rows)(source(path), root, rows, lost)
            missed |= {f"{rel(path)}: {kind}: {' '.join(e.split())}" for kind, e in lost}
    out = {k: [dict(r, where=rel(r["where"]), msg=str(r["msg"])) for r in v.values()] for k, v in rows.items()}
    out["missed"] = sorted(missed)
    return out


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


def avoided(word):
    """A word of the glossary's avoid list as a pattern: a whole word where
    it begins or ends with a Latin letter, anywhere in Chinese."""
    edge = lambda c: c.isalpha() and ord(c) < 0x2E80
    return (r"(?<!\w)" if edge(word[0]) else "") + re.escape(word) + (r"(?!\w)" if edge(word[-1]) else "")


def glossary_problems(glossary, where, lang, catalog):
    """What a catalog under shell/ or apps/ says against the glossary; the
    English messages are read in the base catalog."""
    problems = []
    for msg, tr in catalog.items():
        want = glossary.get("terms", {}).get(msg, {}).get(lang)
        if want is not None and tr != want:
            problems.append(f"{where}: {msg!r} is {tr!r}, the glossary's is {want!r}")
        for l, text in [(lang, tr)] + ([("en", msg)] if lang == BASE else []):
            for word, prefer in glossary.get("avoid", {}).get(l, {}).items():
                if re.search(avoided(word), text):
                    problems.append(f"{where}: {msg!r} says {word!r}, the glossary's is {prefer!r}")
    return problems


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("-v", action="store_true", help="list the missing messages")
    ap.add_argument("--strict", action="append", default=[], metavar="LANG", help="fail on messages LANG lacks")
    ap.add_argument("--soft-keys", action="store_true", help="print the soft keys' labels as JSON")
    ap.add_argument("--titles", action="store_true", help="print the pages' titles as JSON")
    ap.add_argument("--rows", action="store_true", help="print the menus' entries, list rows and dialogs as JSON")
    ap.add_argument("repo", nargs="?", default=os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
    args = ap.parse_args()
    repo = args.repo.rstrip("/")
    REPO[0] = repo
    rel = lambda p: p[len(repo) + 1:] if p.startswith(repo + "/") else p
    if args.soft_keys or args.titles or args.rows:
        report = soft_report if args.soft_keys else title_report if args.titles else rows_report
        json.dump(report(repo, rel), sys.stdout, indent=1)
        print()
        return 0
    problems, dirs, msgs = [], 0, 0
    complete = {lang: 0 for lang in OTHERS}
    lacking = {lang: 0 for lang in OTHERS}
    report = []
    alike = {}
    glossary = {}
    if os.path.isfile(os.path.join(repo, GLOSSARY)):
        with open(os.path.join(repo, GLOSSARY), encoding="utf-8") as f:
            glossary = json.load(f)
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
                problems += glossary_problems(glossary, path, lang, catalog)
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
