#!/usr/bin/env python3
"""Fail when code keeps something at the state directory's top that no
directory of datacrypt/classes.txt holds.

The user data's classes (docs/43-phone-partitions.md section 11.3) go by
directory: the state directory's top is never encrypted, and each
directory under it that datacrypt/classes.txt lists has its class there
(phone-datakeys applies it on a board whose data is encrypted). A file at
the top, or a directory the list does not have, stays unencrypted on such
a board. Each name the code keeps at the top is in the list, or in
scripts/statedir-allow.txt with its kind:

  dir          a directory the list does not have yet (section 11.3's
               table gives its class; the list takes it with the step that
               moves its readers)
  file         a file at the top, still to go into a listed directory; no
               new entry of this kind
  moved <dir>  a file the code moved into <dir>, a listed directory, named
               at the top only where it was, until every phone has moved
               it (statefile.Moved)

The code's names are those Go joins to the state directory (filepath.Join
of an expression ending in StateDir, stateDir, State or state and a string
or a constant), the C++ ones (state_dir / "name") and the state
directory's absolute paths written out anywhere but in the docs and the
tests. A name the code computes is not seen. An entry no code names fails,
and so does one for a name the list has.

The keystore's class files (keystore/layout.go's classFiles) are reached
through inClass, which finds the class's directory, never joined to the
keystore's top; its classes are the list's keystore/<class> lines.

    scripts/statedir-check.py [repo]
"""
import os
import re
import subprocess
import sys

ALLOW = "scripts/statedir-allow.txt"
CLASSES = "datacrypt/classes.txt"
LAYOUT = "keystore/layout.go"
SELF = {"scripts/statedir-check.py", "scripts/statedir_check_test.py", ALLOW}
MODULE = "github.com/kario-os/kario/"
KINDS = {"dir", "file", "moved"}
FILE_EXT = (".json", ".jsonl", ".txt", ".key", ".pem", ".pub", ".bin", ".log")

STATE = re.compile(r"^\*?(?:\w+\.)*(?:StateDir|stateDir|State|state)$")
KEYSTORE = re.compile(r"^keystoreDir\(.*\)$", re.S)
JOIN = re.compile(r"\bfilepath\.Join\(")
GO_STRING = re.compile(r'^"((?:[^"\\]|\\.)*)"$|^`([^`]*)`$')
IDENT = re.compile(r"^(?:(\w+)\.)?([A-Za-z_]\w*)$")
IMPORT = re.compile(r'^\s*(?:import\s+)?(?:(\w+)\s+)?"' + re.escape(MODULE) + r'([^"]+)"\s*$', re.M)
CONST_ONE = re.compile(r'^(?:const|var) ([A-Za-z_]\w*)(?: [\w.]+)? *= *"([^"\\]*)" *$')
CONST_IN = re.compile(r'^\t([A-Za-z_]\w*)(?: +[\w.]+)? *= *"([^"\\]*)" *$')
CPP = re.compile(r"\bstate_dir\b\)?\s*/\s*\"([^\"]+)\"")
CPP_EXT = (".c", ".cc", ".cpp", ".h", ".hpp")
LITERAL = re.compile(r"/var/lib/phone/([A-Za-z0-9_.@+/-]+)")
TOKEN = re.compile(r"//|/\*|[\"'`]")


def code_files(repo):
    """The repository's files whose names are read: all but the docs, the
    tests and vendor/."""
    out = subprocess.run(["git", "-C", repo, "ls-files", "--cached", "--others", "--exclude-standard"],
                         capture_output=True, text=True, check=True).stdout
    for f in sorted(set(out.split())):
        parts = f.split("/")
        if (parts[0] in ("vendor", "docs") or f.endswith(".md") or f in SELF or "testdata" in parts[:-1]
                or {"test", "tests"} & set(parts[:-1]) or re.search(r"_test\.\w+$", parts[-1])):
            continue
        yield f


def skip_string(text, i):
    """The end of the Go literal (string, raw string, rune) that starts at i."""
    q, j, n = text[i], i + 1, len(text)
    while j < n:
        c = text[j]
        if c == "\\" and q != "`":
            j += 2
            continue
        if c == q:
            return j + 1
        if c == "\n" and q != "`":
            return j
        j += 1
    return n


def strip_go(text):
    """text with Go's comments blanked, newlines kept, literals as they are."""
    out, i = [], 0
    while True:
        m = TOKEN.search(text, i)
        if not m:
            out.append(text[i:])
            return "".join(out)
        s = m.start()
        out.append(text[i:s])
        if m.group() == "//":
            j = text.find("\n", s)
            i = len(text) if j < 0 else j
        elif m.group() == "/*":
            j = text.find("*/", s + 2)
            j = len(text) if j < 0 else j + 2
            out.append(re.sub(r"[^\n]", " ", text[s:j]))
            i = j
        else:
            i = skip_string(text, s)
            out.append(text[s:i])


def call_args(code, i):
    """The arguments' source of the call whose "(" is at i."""
    args, depth, start, j, n = [], 0, i + 1, i + 1, len(code)
    while j < n:
        c = code[j]
        if c in "\"'`":
            j = skip_string(code, j)
            continue
        if c in "([{":
            depth += 1
        elif c in ")]}":
            if depth == 0:
                args.append(code[start:j].strip())
                break
            depth -= 1
        elif c == "," and depth == 0:
            args.append(code[start:j].strip())
            start = j + 1
        j += 1
    return [a for a in args if a]


def go_consts(code):
    """{name: value} of the package-level string constants and variables
    set to a string in code; a name set twice maps to None."""
    out, block = {}, False
    for line in code.splitlines():
        line = line.rstrip()
        if line in ("const (", "var ("):
            block = True
            continue
        if block and line.startswith(")"):
            block = False
            continue
        m = CONST_ONE.match(line) or (block and CONST_IN.match(line))
        if m:
            name, value = m.groups()
            out[name] = value if out.get(name, value) == value else None
    return out


class Repo:
    def __init__(self, repo, files):
        self.repo, self.consts = repo, {}
        self.go = {}
        for f in files:
            if f.endswith(".go"):
                self.go.setdefault(os.path.dirname(f), []).append(f)

    def read(self, f):
        try:
            with open(os.path.join(self.repo, f), encoding="utf-8") as fh:
                return fh.read()
        except (OSError, UnicodeDecodeError):
            return None

    def consts_of(self, d):
        if d not in self.consts:
            out = {}
            for f in self.go.get(d, []):
                for name, value in go_consts(strip_go(self.read(f) or "")).items():
                    out[name] = value if out.get(name, value) == value else None
            self.consts[d] = out
        return self.consts[d]

    def resolve(self, arg, d, imports):
        m = GO_STRING.match(arg)
        if m:
            return m.group(1) if m.group(1) is not None else m.group(2)
        m = IDENT.match(arg)
        if not m:
            return None
        pkg, name = m.groups()
        if pkg is None:
            return self.consts_of(d).get(name)
        if pkg in imports:
            return self.consts_of(imports[pkg]).get(name)
        return None


def split(path):
    """path's names, or None for one that leaves the state directory."""
    names = [p for p in path.split("/") if p and p != "."]
    return None if not names or ".." in names else names


def go_names(r, f, text):
    """(line, names) of each path under the state directory f joins."""
    code = strip_go(text)
    if "filepath.Join(" not in code:
        return
    d = os.path.dirname(f)
    imports = {(alias or path.rsplit("/", 1)[-1]): path for alias, path in IMPORT.findall(code)}
    for m in JOIN.finditer(code):
        args = call_args(code, m.end() - 1)
        if not args:
            continue
        base = " ".join(args[0].split())
        if STATE.match(base):
            names = []
        elif KEYSTORE.match(base):
            names = ["keystore"]
        else:
            continue
        for a in args[1:]:
            v = r.resolve(a, d, imports)
            if v is None:
                break
            names += v.split("/")
        names = split("/".join(names))
        if names:
            yield code.count("\n", 0, m.start()) + 1, names


def names(repo):
    """(file:line, names) of each path under the state directory the code
    names."""
    files = list(code_files(repo))
    r = Repo(repo, files)
    for f in files:
        text = r.read(f)
        if text is None or "\0" in text:
            continue
        if f.endswith(".go"):
            for n, ns in go_names(r, f, text):
                yield f"{f}:{n}", ns
        if f.endswith(CPP_EXT):
            for m in CPP.finditer(text):
                ns = split(m.group(1))
                if ns:
                    yield f"{f}:{text.count(chr(10), 0, m.start()) + 1}", ns
        for m in LITERAL.finditer(text):
            ns = split(m.group(1).rstrip("."))
            if ns:
                yield f"{f}:{text.count(chr(10), 0, m.start()) + 1}", ns


def load_classes(text):
    """{path: class} of datacrypt/classes.txt's lines."""
    out = {}
    for line in text.splitlines():
        f = line.split("#", 1)[0].split()
        if len(f) >= 2:
            out[f[0]] = f[1]
    return out


def load_layout(text):
    """{class: [names]} of keystore/layout.go's classFiles, or None."""
    m = re.search(r"\bclassFiles = map\[string\]\[\]string\{(.*?)\n\}", text or "", re.S)
    if not m:
        return None
    return {c.lower(): re.findall(r'"([^"]+)"', names)
            for c, names in re.findall(r"datacrypt\.(\w+):\s*\{([^}]*)\}", m.group(1))}


def load_allow(text):
    """{name: (kind, directory or None, line)} of the list, and the lines
    it could not read."""
    entries, bad = {}, []
    for n, line in enumerate(text.splitlines(), 1):
        line = line.split("#", 1)[0].strip()
        if not line:
            continue
        f = line.split()
        if (len(f) == 2 and f[1] in ("dir", "file") or len(f) == 3 and f[1] == "moved") and "/" not in f[0] \
                and f[0] not in entries:
            entries[f[0]] = (f[1], f[2] if len(f) == 3 else None, n)
        else:
            bad.append(f"{ALLOW}:{n}: not 'name dir', 'name file' or 'name moved directory', once each: {line}")
    return entries, bad


def check(repo, allow_text):
    allow, bad = load_allow(allow_text)
    with open(os.path.join(repo, CLASSES), encoding="utf-8") as f:
        listed = load_classes(f.read())
    tops = {p.split("/")[0] for p in listed if not p.startswith("../")}
    found = {}
    for where, ns in names(repo):
        found.setdefault(ns[0], []).append((where, ns))

    for name, sites in sorted(found.items()):
        if name in tops or name in allow:
            continue
        for where, _ in sites:
            bad.append(f"{where}: {name} at the state directory's top is in no directory {CLASSES} lists: keep it in "
                       f"one (docs/43-phone-partitions.md section 11.3), or list '{name} dir' in {ALLOW} for a "
                       f"directory the list does not have yet")
    for name, (kind, into, n) in sorted(allow.items()):
        at = f"{ALLOW}:{n}: {name}"
        if name in tops:
            bad.append(f"{at}: {CLASSES} has it: remove it")
        elif name not in found:
            bad.append(f"{at}: no code names it: remove it")
        elif kind == "dir" and name.endswith(FILE_EXT):
            bad.append(f"{at}: a file's name, listed as a directory")
        elif kind == "moved" and into not in listed:
            bad.append(f"{at}: moved into {into}, which {CLASSES} does not list")
        elif kind == "moved" and not any(ns[:len(into.split("/")) + 1] == into.split("/") + [name]
                                         for _, ns in found.get(into.split("/")[0], [])):
            bad.append(f"{at}: moved into {into}, where no code names it")

    try:
        with open(os.path.join(repo, LAYOUT), encoding="utf-8") as f:
            layout = load_layout(f.read())
    except OSError:
        layout = None
    if not layout:
        return bad + [f"{LAYOUT}: no classFiles (the keystore's class files by class) read"]
    kept = {name for ns in layout.values() for name in ns}
    for where, ns in found.get("keystore", []):
        if len(ns) > 1 and ns[1] in kept:
            bad.append(f"{where}: keystore/{ns[1]} is one of a class's files ({LAYOUT}'s classFiles), not at the "
                       f"keystore's top: reach it through inClass")
    ks = {p.split("/", 1)[1]: c for p, c in listed.items() if p.startswith("keystore/") and c != "none"}
    for c in sorted(set(layout) | set(ks)):
        if c not in layout:
            bad.append(f"{CLASSES}: keystore/{c}, a class's directory, is not a class of {LAYOUT}'s classFiles")
        elif ks.get(c) != c:
            bad.append(f"{CLASSES}: no 'keystore/{c} {c}' line for {LAYOUT}'s class {c}")
    return bad


def main():
    repo = sys.argv[1] if len(sys.argv) > 1 else os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
    with open(os.path.join(repo, ALLOW), encoding="utf-8") as f:
        bad = check(repo, f.read())
    for b in bad:
        print("statedir-check:", b)
    print(f"statedir-check: {len(bad)} problems")
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
