#!/usr/bin/env python3
"""Fail when code writes a file other than through package statefile.

The phone's state (docs/11-platform-architecture.md section 17) is written
whole: a temporary file, fsync, a rename, fsync of the directory
(statefile.Write, statefile.WriteKeep), so a power cut leaves the old file
or the new one. A direct os.WriteFile, os.Create, os.CreateTemp, os.Rename
or os.OpenFile that writes can leave half a file, or a rename the next boot
does not see, and so can an os.Root's WriteFile, Create, Rename or OpenFile
(a name the file declares *os.Root or sets from os.OpenRoot, Root.OpenRoot
or a function of the same file returning one; file-wide, so a root kept in
another file's field is not seen). The same holds for the C and C++ programs (rename, an open
or fopen that writes, ofstream), the Rust ones (fs::write, File::create,
fs::rename, an OpenOptions that writes) and the shell scripts the phone
image carries (yocto/meta-phone/: a redirection, mv, cp, dd of=, tee or
install, except into /dev, /proc, /sys, /run or /tmp; a script's whole
write is the file, sync, mv, sync). Each one outside package statefile is
listed in scripts/statefile-allow.txt by the file, the top-level function
it is in ("-" outside any) and how many it has, with the kind of file it
writes, none of them state but slots:

  host     runs on a computer, not on the phone (developer tools, the
           factory station, the servers)
  test     a test's helper, the selftest and what it writes
  run      under /run, /tmp or the run directory: gone at every boot
  sys      sysfs, procfs, configfs, cgroupfs, a device node
  handoff  configuration handed to another program in its own directory
  staged   staged files checked (SHA-256, signature) or synced as a tree
           (statefile.SyncTree) before they are used
  journal  an append-only log whose reader drops a torn last line
  aside    a damaged file renamed out of the way
  whole    written whole by its own means (temporary file, fsync, rename,
           fsync of the directory)
  cache    rebuilt when it is missing or does not read
  erase    overwritten in place to destroy what it held, then removed (a
           factory reset's data keys)
  slots    state overwritten in place in two slots written in turn, each
           numbered, checksummed and synced, so that a write cut short
           leaves the other (a PIN's wrong tries, which a full disk must
           take)
  todo     state not yet written whole (docs/11 section 17 lists it); no
           new entry of this kind

A directory listed (with a trailing /) is that kind throughout; a function
that writes more than one kind is listed once for each. A function with
more direct writes than it is listed for fails, and so does an entry with
more than the code has (lower it), so the list stays the audit.

    scripts/statefile-check.py [repo]
"""
import os
import re
import subprocess
import sys

KINDS = {"host", "test", "run", "sys", "handoff", "staged", "journal", "aside", "whole", "cache", "erase", "slots", "todo"}
WRITE = re.compile(r"\b(?:os|ioutil)\.(WriteFile|Create|CreateTemp|TempFile|Rename|OpenFile)\(")
WRITE_FLAGS = re.compile(r"O_(?:WRONLY|RDWR|CREATE|TRUNC|APPEND)\b")
FUNC = re.compile(r"^func (?:\([^)]*\) )?(\w+)")
ROOT_WRITE = re.compile(r"\b(\w+)\.(WriteFile|Create|Rename|OpenFile)\(")
ROOT_TYPED = re.compile(r"\b(\w+)\s+\*os\.Root\b")
ROOT_FUNC = re.compile(r"^func (?:\([^)]*\) )?(\w+)\([^)]*\)\s*\(?\*os\.Root\b")
ROOT_SET = re.compile(r"\b(\w+)(?:\s*,\s*\w+)?\s*:?=\s*(?:[\w.]+\.)?(\w+)\(")
ALLOW = os.path.join("scripts", "statefile-allow.txt")

C_EXT = (".c", ".cc", ".cpp", ".h", ".hpp")
C_WRITE = re.compile(r"(?<![\w.>])(?:std::filesystem::|fs::|::)?(rename(?:at2?)?|creat|mkstemp|mkostemp|freopen|fopen|open|openat)\s*\("
                     r"|\b(?:std::)?(o?fstream)\b(?!\s*[&*>])")
C_WRITE_FLAGS = re.compile(r"O_(?:WRONLY|RDWR|CREAT|TRUNC|APPEND)\b")
C_FUNC = re.compile(r"^(?=[A-Za-z_])(?!typedef\b|struct\b|class\b|union\b|enum\b|namespace\b|extern\b|template\b|return\b)"
                    r"[^;=]*?\b(\w+)\s*\([^;]*$")
RS_WRITE = re.compile(r"\b(?:fs::)?(File::create|fs::write|fs::rename|fs::copy|OpenOptions::new)\s*\(")
RS_WRITE_FLAGS = re.compile(r"\.(?:write|append|create|create_new|truncate)\(\s*true\s*\)")
RS_FUNC = re.compile(r"^\s*(?:pub(?:\([^)]*\))?\s+)?(?:(?:const|async|unsafe|extern\s+\"[^\"]*\")\s+)*fn\s+(\w+)")
SH_DIR = "yocto/meta-phone/"
SH_SHEBANG = re.compile(rb"#!\s*\S*/(?:env\s+)?(?:sh|bash|ash|dash)\b")
SH_FUNC = re.compile(r"^\s*([A-Za-z_][\w-]*)\s*\(\)\s*(?:\{|$)")
SH_DEFINES = re.compile(r"^[A-Za-z_][\w-]*\s*\(\)\s*\{", re.M)
SH_WRITERS = {"mv", "cp", "dd", "tee", "install"}
SH_PREFIX = {"then", "do", "else", "elif", "if", "while", "until", "!", "exec", "command", "time", "nice"}
SH_FREE = ("/dev/", "/proc/", "/sys/", "/run/", "/tmp/")


def is_shell(path, head):
    if not path.startswith(SH_DIR):
        return False
    name = path.rsplit("/", 1)[-1]
    if name.endswith(".sh") or SH_SHEBANG.match(head):
        return True
    # A script sourced by others (slot-choose, slot-abl...) has no #! line.
    return "." not in name and head.startswith(b"#") and bool(SH_DEFINES.search(head.decode("utf-8", "replace")))


def code_files(repo):
    """(path, language) of each file whose writes are checked."""
    out = subprocess.run(["git", "-C", repo, "ls-files", "--cached", "--others", "--exclude-standard"],
                         capture_output=True, text=True, check=True).stdout
    for f in sorted(set(out.split())):
        parts = f.split("/")
        if parts[0] == "vendor" or "testdata" in parts[:-1]:
            continue
        if f.endswith(".go"):
            if not f.endswith("_test.go"):
                yield f, "go"
            continue
        tests = {"test", "tests"} & set(parts[:-1]) or re.search(r"_test\.\w+$", f)
        if f.endswith(C_EXT):
            if not tests:
                yield f, "c"
        elif f.endswith(".rs"):
            if not tests and "target" not in parts[:-1]:
                yield f, "rust"
        elif f.startswith(SH_DIR):
            try:
                with open(os.path.join(repo, f), "rb") as fh:
                    head = fh.read(64 << 10)
            except OSError:
                continue
            if b"\0" not in head and is_shell(f, head):
                yield f, "sh"


def go_roots(codes):
    """The names a Go file's code lines bind to an os.Root."""
    funcs = {"OpenRoot"} | {m.group(1) for m in map(ROOT_FUNC.match, codes) if m}
    names = set()
    for code in codes:
        names.update(m.group(1) for m in ROOT_TYPED.finditer(code))
        names.update(m.group(1) for m in ROOT_SET.finditer(code) if m.group(2) in funcs)
    return names - {"os", "ioutil"}


def go_writes(text):
    lines = text.splitlines()
    codes = [re.sub(r"`[^`]*`|\"(?:[^\"\\]|\\.)*\"", '""', line).split("//", 1)[0] for line in lines]
    roots = go_roots(codes) if "os.Root" in text or "OpenRoot(" in text else set()
    func = "-"
    for n, (line, code) in enumerate(zip(lines, codes), 1):
        m = FUNC.match(line)
        if m:
            func = m.group(1)
        calls = ["os." + c.group(1) for c in WRITE.finditer(code)]
        calls += ["root." + c.group(2) for c in ROOT_WRITE.finditer(code) if c.group(1) in roots]
        for call in calls:
            if call.endswith(".OpenFile") and "O_RDONLY" in code and not WRITE_FLAGS.search(code):
                continue
            yield n, func, call


CHAR = re.compile(r"'(?:\\[^']{1,8}|[^'\\\n])'")


def strip_c(text):
    """text (C, C++ or Rust) with comments blanked (newlines kept) and
    string literals emptied, and each literal by the offset of its "":
    (code, {offset: literal})."""
    out, lits, i, n, at = [], {}, 0, len(text), 0
    while i < n:
        c = text[i]
        if text.startswith("//", i):
            j = text.find("\n", i)
            i = n if j < 0 else j
        elif text.startswith("/*", i):
            j = text.find("*/", i + 2)
            j = n if j < 0 else j + 2
            out.append(re.sub(r"[^\n]", " ", text[i:j]))
            at += j - i
            i = j
        elif c == '"' or (c == "'" and CHAR.match(text, i)):
            j = i + 1
            while j < n and text[j] != c and text[j] != "\n":
                j += 2 if text[j] == "\\" else 1
            lits[at] = text[i + 1:j]
            out.append(c + c)
            at += 2
            i = j + 1
        else:
            out.append(c)
            at += 1
            i += 1
    return "".join(out), lits


def argument(call, k):
    """Where the k-th argument (from 0) starts in call's text, or -1."""
    depth, arg, i = 0, 0, call.find("(")
    if i < 0:
        return -1
    if k == 0:
        return i + 1
    for j in range(i + 1, len(call)):
        if call[j] in "([{":
            depth += 1
        elif call[j] in ")]}":
            depth -= 1
        elif call[j] == "," and depth == 0:
            arg += 1
            if arg == k:
                return j + 1
    return -1


def call_text(code, start, limit=400):
    """The text of the call whose name starts at start, to its closing
    parenthesis (or the end of the statement)."""
    depth, i, end = 0, code.find("(", start), min(len(code), start + limit)
    while 0 <= i < end:
        if code[i] == "(":
            depth += 1
        elif code[i] == ")":
            depth -= 1
            if depth == 0:
                return code[start:i + 1]
        elif code[i] == ";":
            break
        i += 1
    return code[start:end]


def c_writes(text):
    code, lits = strip_c(text)
    lines = code.splitlines(keepends=True)
    starts, at = [], 0
    for line in lines:
        starts.append(at)
        at += len(line)
    func = "-"
    for n, line in enumerate(lines, 1):
        m = C_FUNC.match(line)
        if m and m.group(1) not in {"if", "for", "while", "switch", "sizeof", "defined"}:
            func = m.group(1)
        for c in C_WRITE.finditer(line):
            call = c.group(1) or c.group(2)
            pos = starts[n - 1] + c.start()
            if call in ("open", "openat"):
                if not C_WRITE_FLAGS.search(call_text(code, pos)):
                    continue
            elif call == "fopen":
                here = call_text(code, pos)
                k = argument(here, 1)
                lead = len(here[k:]) - len(here[k:].lstrip()) if k >= 0 else 0
                mode = lits.get(pos + k + lead) if k >= 0 else None
                if mode is not None and not re.search(r"[wa+]", mode):
                    continue
            elif call == "fstream" and "out" not in call_text(code, pos):
                continue
            yield n, func, call


def rust_writes(text):
    code, _ = strip_c(text)
    lines = code.splitlines(keepends=True)
    func, at = "-", 0
    for n, line in enumerate(lines, 1):
        m = RS_FUNC.match(line)
        if m:
            func = m.group(1)
        for c in RS_WRITE.finditer(line):
            call = c.group(1)
            if call == "OpenOptions::new":
                chain = code[at + c.start():].split(";", 1)[0]
                if not RS_WRITE_FLAGS.search(chain):
                    continue
            yield n, func, call
        at += len(line)


def sh_quote(line, quote):
    """The quote still open at the end of line, given the one open at its
    start (None for none)."""
    i, n = 0, len(line)
    while i < n:
        c = line[i]
        if quote:
            if c == "\\" and quote == '"':
                i += 1
            elif c == quote:
                quote = None
        elif c == "\\":
            i += 1
        elif c in "'\"":
            quote = c
        elif c == "#" and (i == 0 or line[i - 1] in " \t;&|("):
            break
        i += 1
    return quote


def sh_lines(text):
    """(line number, text) of each command line of a shell script, the
    lines a quote or a backslash runs on into joined to it."""
    buf, quote, start = [], None, 0
    for n, line in enumerate(text.splitlines(), 1):
        if not buf:
            start = n
        buf.append(line)
        quote = sh_quote(line, quote)
        if quote is None and not line.endswith("\\"):
            yield start, "\n".join(buf)
            buf = []
    if buf:
        yield start, "\n".join(buf)


def sh_end(line, i, quote):
    """Where the quote opened at line[i] closes."""
    j = i + 1
    while j < len(line) and line[j] != quote:
        j += 2 if quote == '"' and line[j] == "\\" else 1
    return min(j, len(line))


def sh_words(line):
    """A line of shell: its words outside comments, quotes taken out, with
    the operators (; && || | & ( ) { } > >>) as words of their own."""
    words, cur, quoted, i, n = [], "", False, 0, len(line)
    while i < n:
        c = line[i]
        if c in "'\"":
            j = sh_end(line, i, c)
            cur, quoted, i = cur + line[i + 1:j], True, j + 1
        elif c == "\\" and i + 1 < n:
            cur, i = cur + ("" if line[i + 1] == "\n" else line[i + 1]), i + 2
        elif c == "#" and not cur and not quoted:
            break
        elif line.startswith("$((", i):
            j = line.find("))", i)
            j = n if j < 0 else j + 2
            cur, i = cur + "0", j
        elif line.startswith("$(", i):
            if cur or quoted:
                words.append(cur)
            words.append("(")
            cur, quoted, i = "", False, i + 2
        elif c in " \t\n":
            if cur or quoted:
                words.append(cur)
            cur, quoted, i = "", False, i + 1
        else:
            op = next((o for o in (">>", "&&", "||", ">|", ">&", ">", ";", "|", "&", "(", ")", "{", "}", "`") if line.startswith(o, i)), None)
            if op is None:
                cur, i = cur + c, i + 1
                continue
            if op in (">", ">>", ">|", ">&") and cur.isdigit() and not quoted:
                cur = ""
            if cur or quoted:
                words.append(cur)
            words.append(op)
            cur, quoted, i = "", False, i + len(op)
    if cur or quoted:
        words.append(cur)
    return words


def free(path):
    return path.startswith(SH_FREE) or path in ("/dev/null", "-")


def sh_writes(text):
    func = "-"
    for n, line in sh_lines(text):
        m = SH_FUNC.match(line)
        if m:
            func = m.group(1)
        elif line.startswith("}"):
            func = "-"
        words = sh_words(line)
        cmd = []
        for k, w in enumerate(words):
            if w in (">", ">>", ">|"):
                target = words[k + 1] if k + 1 < len(words) else ""
                if target and target != "&" and not free(target):
                    yield n, func, "redirect"
                continue
            if w == ">&" or (k and words[k - 1] in (">", ">>", ">|", ">&")):
                continue
            if w in (";", "&&", "||", "|", "&", "(", ")", "{", "}", "`"):
                cmd = []
                continue
            if not cmd and (w in SH_PREFIX or re.match(r"^[A-Za-z_]\w*=", w)):
                continue
            cmd.append(w)
            if len(cmd) > 1:
                continue
            if w in SH_WRITERS and words[k + 1:k + 2] not in ([")"], ["|"]):
                rest = []
                for x in words[k + 1:]:
                    if x in (";", "&&", "||", "|", "&", ")", "}", "`", ">", ">>", ">|", ">&"):
                        break
                    rest.append(x)
                args = [x for x in rest if not x.startswith("-")]
                if w == "dd":
                    args = [x[3:] for x in args if x.startswith("of=")]
                elif w in ("mv", "cp", "install"):
                    args = args[-1:]
                if args and all(free(a) for a in args):
                    continue
                if w == "dd" and not args:
                    continue
                yield n, func, w


def writes(text, lang="go"):
    """(line number, top-level function, call) of each direct write."""
    return {"go": go_writes, "c": c_writes, "rust": rust_writes, "sh": sh_writes}[lang](text)


def load_allow(text):
    """{dir/: kind} and {(path, func): count} from the list's text (a
    function listed once per kind it writes), and the lines it could not
    read."""
    dirs, funcs, bad = {}, {}, []
    for n, line in enumerate(text.splitlines(), 1):
        line = line.split("#", 1)[0].strip()
        if not line:
            continue
        f = line.split()
        if len(f) == 2 and f[0].endswith("/") and f[1] in KINDS:
            dirs[f[0]] = f[1]
        elif len(f) == 3 and ":" in f[0] and f[1].isdigit() and f[2] in KINDS:
            path, func = f[0].rsplit(":", 1)
            funcs[(path, func)] = funcs.get((path, func), 0) + int(f[1])
        else:
            bad.append(f"{ALLOW}:{n}: not 'dir/ kind' or 'path:function count kind': {line}")
    return dirs, funcs, bad


HOW = {"go": "write state with statefile.Write or WriteKeep",
       "c": "write state whole (a temporary file, fsync, rename, fsync of the directory: telephonyd/src/statefile.cpp)",
       "rust": "write state whole (a temporary file, sync_all, rename, fsync of the directory)",
       "sh": "write state whole (the file, sync, mv, sync)"}


def check(repo, allow_text):
    dirs, funcs, bad = load_allow(allow_text)
    found, langs = {}, {}
    for f, lang in code_files(repo):
        if any(f.startswith(d) for d in dirs):
            continue
        try:
            with open(os.path.join(repo, f), encoding="utf-8") as fh:
                text = fh.read()
        except (OSError, UnicodeDecodeError):
            continue
        langs[f] = lang
        for n, func, call in writes(text, lang):
            found.setdefault((f, func), []).append((n, call))
    for key, sites in sorted(found.items()):
        allowed = funcs.get(key, 0)
        if len(sites) > allowed:
            for n, call in sites:
                bad.append(f"{key[0]}:{n}: {key[1]}: {call} writes past package statefile ({len(sites)} in "
                           f"{key[1]}, {allowed} listed): {HOW[langs[key[0]]]}, or list "
                           f"'{key[0]}:{key[1]} {len(sites)} <kind>' in {ALLOW}")
    for key, count in sorted(funcs.items()):
        have = len(found.get(key, []))
        if have < count:
            bad.append(f"{ALLOW}: {key[0]}:{key[1]} lists {count} direct writes, the code has {have}: "
                       + ("lower it" if have else "remove it"))
    return bad


def main():
    repo = sys.argv[1] if len(sys.argv) > 1 else os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
    with open(os.path.join(repo, ALLOW), encoding="utf-8") as f:
        bad = check(repo, f.read())
    for b in bad:
        print("statefile-check:", b)
    print(f"statefile-check: {len(bad)} problems")
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
