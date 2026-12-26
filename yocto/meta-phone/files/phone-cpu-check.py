#!/usr/bin/env python3
"""Instructions in an image that the board's processor does not have.

    phone-cpu-check.py [--objdump OBJDUMP] [--jobs N] ROOTFS FEATURE...

FEATURE: the words of the board's /proc/cpuinfo Features line (the board
file's [cpu] features, PHONE_CPU_FEATURES; 24-sku-framework.md §2).
Every AArch64 program and shared library under ROOTFS is disassembled
with objdump -d (binutils 2.41 or later: older ones print some of these
instructions as .inst, which the check finds out before it starts); one
that uses an extension the processor lacks fails the check, with its
first such instructions. A compiler tuned for a newer core than the
board's puts them anywhere: on the OnePlus 6T the browser's web process
died of SIGILL on libfontconfig's udot (DOTPROD, from
-mcpu=cortex-a75.cortex-a55; its Kryo 385 has none).

Not checked, for want of anything objdump could tell apart: LSE atomics
(GCC's outline atomics put them behind a run-time test in every program
built for Armv8.0), LSE2 (no instructions of its own: it makes existing
loads and stores single-copy atomic), FP16 arithmetic (the base
instructions on half-precision registers), SVE2 apart from SVE, and the
hint-space instructions (BTI, PACIASP: no-ops on older cores). Kernel
modules (relocatable objects) choose their code by the processor's
features themselves. A file in KNOWN chooses its code at run time; the
words a literal load reads are data (Go keeps its literal pools after
its functions).

Exit status 1 when a file uses what the processor lacks, 2 when the
check cannot run.
"""
import argparse
import concurrent.futures
import os
import re
import shutil
import struct
import subprocess
import sys
import tempfile

EM_AARCH64 = 183
# The code one objdump disassembles: WebKit's 80 MB take a minute in one.
CHUNK = 4 << 20
FIRST = 3

# feature (the kernel's word in /proc/cpuinfo): what it is, its mnemonics,
# a regular expression its operands match where the mnemonic alone does
# not tell, and one instruction (its word as objdump prints it) for the
# probe. Operands of SVE's and SME's registers decide before mnemonics:
# SVE's sdot is SVE's, not DOTPROD's.
EXTENSIONS = {
    "asimddp": ("dot product (DOTPROD)", r"[su]dot", None, 0x6E9B97BF),
    "i8mm": ("int8 matrix multiply (I8MM)", r"usdot|sudot|[su]mmla|usmmla", None, 0x4E829C20),
    "bf16": ("BFloat16 (BF16)", r"bfdot|bfmmla|bfmlal[bt]|bfcvtn?2?", None, 0x6E42FC20),
    "sve": ("scalable vectors (SVE)", r"rdvl|addvl|addpl|cnt[bhwd]|(sq|uq)?(inc|dec)[bhwd]|setffr", None, 0xA5E0A000),
    "sme": ("scalable matrices (SME)", r"smstart|smstop", None, 0xD503477F),
    "sha3": ("SHA-3", r"eor3|bcax|rax1|xar", None, 0xCE020C20),
    "sha512": ("SHA-512", r"sha512(h2?|su[01])", None, 0xCE628020),
    "sm3": ("SM3", r"sm3(ss1|tt[12][ab]|partw[12])", None, 0xCE420C20),
    "sm4": ("SM4", r"sm4ekey|sm4e", None, 0xCEC08420),
    "asimdfhm": ("FP16 multiply-add long (FHM)", r"fml[as]l2?", None, 0x4E22EC20),
    "fcma": ("complex numbers (FCMA)", r"fcmla|fcadd", None, 0x6E82CC20),
    "jscvt": ("JavaScript conversion (JSCVT)", r"fjcvtzs", None, 0x1E7E0020),
    "frint": ("rounding to 32/64-bit integers (FRINTTS)", r"frint(32|64)[xz]", None, 0x4E21E820),
    "flagm": ("flag manipulation (FlagM)", r"cfinv|rmif|setf(8|16)", None, 0xD500401F),
    "flagm2": ("flag format conversion (FlagM2)", r"axflag|xaflag", None, 0xD500405F),
    "lrcpc": ("RCpc loads (LRCPC)", r"ldapr[bh]?", None, 0xF8BFC020),
    "ilrcpc": ("RCpc loads and stores with offsets (LRCPC2)", r"ldapur(s?[bh]|sw)?|stlur[bh]?", None, 0xD9408020),
    "lrcpc3": ("RCpc pairs (LRCPC3)", r"ldiapp|stilp|ldap1|stl1", None, 0xD9411840),
    "lse128": ("128-bit atomics (LSE128)", r"(ldclrp|ldsetp|swpp)(a|al|l)?", None, 0x19211040),
    "paca": ("pointer authentication (PAuth)",
             r"reta[ab]|bra[ab]z?|blra[ab]z?|ereta[ab]|ldra[ab]|(pac|aut)[id]z?[ab]|xpac[id]", None, 0xDAC10020),
    "pacg": ("generic pointer authentication (PAuth)", r"pacga", None, 0x9AC23020),
    "mte": ("memory tagging (MTE)", r"irg|gmi|addg|subg|subps?|cmpp|stz?2?g|stgp|ldgm?|stz?gm", None, 0x9ADF1020),
    "rng": ("random numbers (RNG)", r"mrs", r"\brndr(rs)?\b", 0xD53B2400),
    "mops": ("memory copy and set (MOPS)", r"cpyf?[pme][a-z]*|setg?[pme](n|t|nt)?", None, 0x19010440),
    "cssc": ("scalar ABS, CNT, CTZ, MIN, MAX (CSSC)", r"abs|cnt|ctz|[su]max|[su]min", r"^[wx]\d", 0x5AC01C20),
    "crc32": ("CRC32", r"crc32c?[bhwx]", None, 0x9AC25C20),
    "aes": ("AES", r"aes(e|d|mc|imc)", None, 0x4E284820),
    "pmull": ("64-bit polynomial multiply (PMULL)", r"pmull2?", r"\.1q\b", 0x0EE2E020),
    "sha1": ("SHA-1", r"sha1(c|h|m|p|su0|su1)", None, 0x5E020020),
    "sha2": ("SHA-256", r"sha256(h2?|su[01])", None, 0x5E024020),
    "asimdrdm": ("rounding doubling multiply-accumulate (RDM)", r"sqrdml[as]h", None, 0x6E828420),
    "dcpop": ("cache clean to persistence (DC CVAP)", r"dc", r"^cvap\b", 0xD50B7C20),
    "dcpodp": ("cache clean to deep persistence (DC CVADP)", r"dc", r"^cvadp\b", 0xD50B7D20),
    "sb": ("speculation barrier (SB)", r"sb", None, 0xD50330FF),
    "wfxt": ("WFE and WFI with timeouts (WFxT)", r"wf[ei]t", None, 0xD5031000),
}
# The kernel's other words (arch/arm64/kernel/cpuinfo.c): a board may
# list them, nothing here checks them.
OTHER = {"fp", "asimd", "evtstrm", "atomics", "fphp", "asimdhp", "cpuid", "dit", "uscat", "ssbs", "sve2", "sveaes",
         "svepmull", "svebitperm", "svesha3", "svesm4", "svei8mm", "svef32mm", "svef64mm", "svebf16", "dgh", "bti",
         "mte3", "ecv", "afp", "rpres", "ebf16", "sveebf16", "rprfm", "sve2p1", "sme2", "sme2p1", "smei16i64",
         "smef64f64", "smei8i32", "smef16f32", "smeb16f32", "smef32f32", "smefa64", "smei16i32", "smebi32i32",
         "smeb16b16", "smef16f16", "hbc", "sveb16b16", "fpmr", "lut", "faminmax", "f8cvt", "f8fma", "f8dp4", "f8dp2",
         "f8e4m3", "f8e5m2", "smelutv2", "smef8f16", "smef8f32", "smesf8fma", "smesf8dp4", "smesf8dp2", "poe"}
SME_OPERAND = re.compile(r"(?:^|[\s,{])(?:za\d*[hv]?|zt0)(?=[\s,.}\[]|$)")
SVE_OPERAND = re.compile(r"(?:^|[\s,{])(?:z\d{1,2}|p\d{1,2})(?=[\s,.}\[/]|$)")
MNEMONICS = {f: re.compile(f"(?:{e[1]})") for f, e in EXTENSIONS.items()}
OPERANDS = {f: re.compile(e[2]) for f, e in EXTENSIONS.items() if e[2]}
LINE = re.compile(r"^\s*([0-9a-f]+):\t(\S+)(?:\t(.*))?$")
HEAD = re.compile(r"^([0-9a-f]+) <(.*)>:$")
# A load from a literal pool, whose words objdump prints as instructions
# too (Go's pools follow their functions): the register's size is the
# literal's. objdump prints its address as 0x<addr> in a file without
# symbols and as <addr> <symbol+offset> in one with them (a cgo program's
# dynamic symbols).
LITERAL = re.compile(r"^([wxsdq])\d+, (?:0x)?([0-9a-f]+)\b")
LITERAL_GREP = "\tldr(sw)?\t[wxsdq][0-9]+, (0x)?[0-9a-f]+( |$)"
SIZE = {"w": 4, "s": 4, "x": 8, "d": 8, "q": 16}

# Files that choose their code by the processor's features at run time
# (ifuncs, getauxval's HWCAP): their name (their path in the image where
# the pattern starts with /), the extensions allowed there, and how they
# choose. Some keep constant tables in .text, which objdump prints as
# instructions of any extension.
KNOWN = [
    (r"libc\.so\.6|ldconfig|sln", {"sve", "sme", "mops", "mte"},
     "glibc: string functions by ifunc, SME state and memory tagging only where HWCAP2 has them"),
    (r"libmvec\.so\.1", {"sve"}, "glibc: SVE vector math, called only by code built for SVE"),
    (r"libgcc_s\.so\.1", {"sve", "sme"}, "libgcc: unwinding SVE frames and SME's lazy save, only on processors with them"),
    (r"libatomic\.so\.1(\.\d+)*", {"lse128", "lrcpc3"}, "libatomic: 16-byte atomics by ifunc"),
    (r"libcrypto\.so\.\d+", {"sve", "sme", "sha3", "sha512", "sm3", "sm4", "rng", "paca"},
     "OpenSSL: its assembly by OPENSSL_armcap (HWCAP), constant tables in .text"),
    # The provider modules link their own copy of OpenSSL's CPU probes.
    (r"/usr/lib(64)?/ossl-modules/(legacy|fips)\.so", {"sve", "sme", "sha3", "sha512", "sm3", "sm4", "rng", "paca"},
     "OpenSSL's provider module: its own OPENSSL_armcap probes (HWCAP)"),
    (r"libgnutls\.so\.\d+(\.\d+)*", {"sve", "sme", "sha512", "fcma", "ilrcpc"},
     "GnuTLS: its assembly by _gnutls_arm_cpuid_s (HWCAP), constant tables in .text"),
    (r"lib(avcodec|swscale)\.so\.\d+(\.\d+)*", {"asimddp", "i8mm"},
     "FFmpeg: its dotprod and i8mm assembly by av_get_cpu_flags (HWCAP)"),
    (r"libavutil\.so\.\d+(\.\d+)*", {"sve"}, "FFmpeg: the SVE vector length read only where HWCAP has SVE"),
    (r"libdav1d\.so\.\d+(\.\d+)*", {"asimddp", "i8mm", "sve"},
     "dav1d: its dotprod, i8mm and SVE2 assembly by dav1d_get_cpu_flags (HWCAP, HWCAP2)"),
    (r"libavif\.so\.\d+(\.\d+)*", {"asimddp", "i8mm", "sve", "sme"},
     "libavif: the libyuv it has built in, its dotprod, i8mm, SVE2 and SME code by AArch64CpuCaps (HWCAP, HWCAP2)"),
]
# Go's compiler uses none of these (GOARM64 v8.0); Go's assembly (sha3,
# sha512) and golang.org/x/sys/cpu users (emmansun/gmsm's sm3, sm4) check
# the processor first.
GO = ({"sha3", "sha512", "sm3", "sm4"}, "Go: assembly chosen by internal/cpu or golang.org/x/sys/cpu")


def unknown(features):
    return sorted(set(features) - set(EXTENSIONS) - OTHER)


def extension(mnemonic, operands):
    """The extension (its feature word) an instruction belongs to, of
    those checked, or None."""
    ops = re.split(r"\s*(?://|<)", operands, maxsplit=1)[0]
    if SME_OPERAND.search(ops):
        return "sme"
    if SVE_OPERAND.search(ops):
        return "sve"
    for f, m in MNEMONICS.items():
        if m.fullmatch(mnemonic) and (f not in OPERANDS or OPERANDS[f].search(ops)):
            return f
    return None


def grep_pattern(missing):
    """An extended regular expression for grep that every line of
    objdump's output naming an instruction of the missing extensions
    matches (extension() decides), and every function's heading."""
    alts = [EXTENSIONS[f][1] for f in sorted(missing)]
    parts = ["^[0-9a-f]+ <.*>:$", "\t(" + "|".join(alts) + ")(\t|$)", LITERAL_GREP]
    if "sve" in missing or "sme" in missing:
        parts.append("\t[^<]*[\t ,{](z[0-9]|p[0-9]|za)")
    return "|".join(parts)


def elf_code(path):
    """(the executable sections' (address, size), whether it is a Go
    program) of an AArch64 program or shared library, or None for any
    other file."""
    try:
        with open(path, "rb") as f:
            h = f.read(64)
            if len(h) < 64 or h[:4] != b"\x7fELF" or h[4] != 2 or h[5] != 1:
                return None
            e_type, e_machine = struct.unpack_from("<HH", h, 16)
            if e_type not in (2, 3) or e_machine != EM_AARCH64:
                return None
            shoff, = struct.unpack_from("<Q", h, 0x28)
            shentsize, shnum, shstrndx = struct.unpack_from("<HHH", h, 0x3A)
            f.seek(shoff)
            table = f.read(shentsize * shnum)
            secs = [struct.unpack_from("<IIQQQQ", table, i * shentsize) for i in range(len(table) // shentsize)] \
                if shentsize else []
            names = b""
            if shstrndx < len(secs):
                f.seek(secs[shstrndx][4])
                names = f.read(secs[shstrndx][5])
    except (OSError, struct.error):
        return None
    code, go = [], False
    for name, typ, flags, addr, _, size in secs:
        n = names[name:names.find(b"\0", name)] if name < len(names) else b""
        go = go or n in (b".go.buildinfo", b".note.go.buildid")
        if typ == 1 and flags & 4 and size:
            code.append((addr, size))
    return code, go


def jobs(root):
    """({path: whether it is a Go program}, [(path, start, stop)] for each
    piece of code to disassemble: whole files, big sections in pieces of
    CHUNK)."""
    files, out = {}, []
    for d, dirs, names in os.walk(root):
        dirs.sort()
        for n in sorted(names):
            p = os.path.join(d, n)
            if os.path.islink(p) or not os.path.isfile(p):
                continue
            elf = elf_code(p)
            if not elf or not elf[0]:
                continue
            code, files[p] = elf
            if sum(s for _, s in code) <= CHUNK:
                out.append((p, None, None))
                continue
            for addr, size in code:
                for start in range(addr, addr + size, CHUNK):
                    out.append((p, start, min(start + CHUNK, addr + size)))
    return files, out


def disassemble(objdump, pattern, path, start, stop):
    """([(address, function, mnemonic, operands)] of the lines grep keeps,
    the addresses literal loads read)."""
    cmd = [objdump, "-d", "-w", "--no-show-raw-insn"]
    if start is not None:
        cmd += [f"--start-address={start:#x}", f"--stop-address={stop:#x}"]
    env = {**os.environ, "LC_ALL": "C"}
    od = subprocess.Popen(cmd + [path], stdout=subprocess.PIPE, stderr=subprocess.PIPE, env=env)
    gr = subprocess.run(["grep", "-E", pattern], stdin=od.stdout, stdout=subprocess.PIPE, env=env)
    od.stdout.close()
    with od.stderr:
        err = od.stderr.read().decode(errors="replace")
    if od.wait() != 0 or gr.returncode > 1:
        raise RuntimeError(f"{objdump} failed on {path}: {err.strip()}")
    out, literals, func = [], set(), ""
    for line in gr.stdout.decode(errors="replace").splitlines():
        if m := HEAD.match(line):
            func = m[2]
        elif m := LINE.match(line):
            mn, ops = m[2], m[3] or ""
            if mn in ("ldr", "ldrsw") and (lit := LITERAL.match(ops)):
                at = int(lit[2], 16)
                literals.update(range(at, at + (4 if mn == "ldrsw" else SIZE[lit[1]]), 4))
            else:
                out.append((int(m[1], 16), func, mn, ops))
    return out, literals


def known(path, go):
    """(the extensions a file may use, why), or None."""
    name = os.path.basename(path)
    for pattern, allowed, why in KNOWN:
        if re.fullmatch(pattern, path if pattern.startswith("/") else name):
            return allowed, why
    return GO if go else None


def scan(root, features, objdump, njobs):
    """({image path: {feature: [(address, function, instruction)]}} of the
    files using extensions the features lack, {image path: (features, why)}
    of those KNOWN or Go that use only what they may)."""
    missing = set(EXTENSIONS) - set(features)
    if not missing:
        return {}, {}
    pattern = grep_pattern(missing)
    files, work = jobs(root)
    hits, literals = {}, {}
    with concurrent.futures.ThreadPoolExecutor(max_workers=njobs) as ex:
        futs = {ex.submit(disassemble, objdump, pattern, *j): j[0] for j in work}
        for fut in concurrent.futures.as_completed(futs):
            got, lit = fut.result()
            hits.setdefault(futs[fut], []).extend(got)
            literals.setdefault(futs[fut], set()).update(lit)
    found, allowed = {}, {}
    for p in sorted(hits):
        uses = {}
        for addr, func, mn, ops in sorted(hits[p]):
            f = extension(mn, ops)
            if f in missing and addr not in literals[p]:
                uses.setdefault(f, []).append((addr, func, f"{mn} {ops}".strip()))
        if not uses:
            continue
        path = "/" + os.path.relpath(p, root)
        k = known(path, files[p])
        if k and set(uses) <= k[0]:
            allowed[path] = (sorted(uses), k[1])
        else:
            found[path] = {f: v for f, v in uses.items() if not k or f not in k[0]}
    return found, allowed


def elf(words):
    """A minimal AArch64 shared object whose .text holds the words."""
    text = b"".join(struct.pack("<I", w) for w in words)
    names = b"\0.text\0.shstrtab\0"
    text_off = 64
    names_off = text_off + len(text)
    sh_off = (names_off + len(names) + 7) & ~7
    head = struct.pack("<4sBBBBB7xHHIQQQIHHHHHH", b"\x7fELF", 2, 1, 1, 0, 0, 3, EM_AARCH64, 1, 0, 0, sh_off,
                       0, 64, 0, 0, 64, 3, 2)
    null = bytes(64)
    sec_text = struct.pack("<IIQQQQIIQQ", 1, 1, 6, 0x1000, text_off, len(text), 0, 0, 4, 0)
    sec_names = struct.pack("<IIQQQQIIQQ", 7, 3, 0, 0, names_off, len(names), 0, 0, 1, 0)
    body = head + text + names
    return body + bytes(sh_off - len(body)) + null + sec_text + sec_names


def probe(objdump):
    """Why objdump cannot do this check (it does not know AArch64, or
    prints some extension's instructions as .inst), or None."""
    if not shutil.which(objdump):
        return f"{objdump}: not found"
    with tempfile.TemporaryDirectory() as tmp:
        lib = os.path.join(tmp, "probe.so")
        with open(lib, "wb") as f:
            f.write(elf([e[3] for e in EXTENSIONS.values()]))
        try:
            got = [extension(mn, ops) for _, _, mn, ops in disassemble(objdump, "\t", lib, None, None)[0]]
        except RuntimeError as e:
            return str(e)
    lost = [f for f, g in zip(EXTENSIONS, got + [None] * len(EXTENSIONS)) if g != f]
    if lost:
        return f"{objdump} does not tell these extensions' instructions (binutils 2.41 or later does): {', '.join(lost)}"
    return None


def report(found, allowed, features):
    lines = [f"{path}: allowed, {why}: {' '.join(uses)}" for path, (uses, why) in sorted(allowed.items())]
    for path in sorted(found):
        for f in sorted(found[path]):
            hits = found[path][f]
            first = "; ".join(f"{a:#x}{f' <{fn}>' if fn else ''}: {ins}" for a, fn, ins in hits[:FIRST])
            lines.append(f"{path}: {EXTENSIONS[f][0]}, {len(hits)} instructions: {first}")
    if found:
        lines.append(f"{len(found)} files use instructions this processor does not have "
                     f"(its features: {' '.join(features)})")
    return lines


def main():
    ap = argparse.ArgumentParser(description=__doc__.strip().splitlines()[0])
    ap.add_argument("--objdump", default="objdump")
    ap.add_argument("--jobs", type=int, default=os.cpu_count() or 1)
    ap.add_argument("rootfs")
    ap.add_argument("features", nargs="+")
    a = ap.parse_args()
    if bad := unknown(a.features):
        print(f"not words of /proc/cpuinfo's Features: {' '.join(bad)}")
        return 2
    if why := probe(a.objdump):
        print(why)
        return 2
    found, allowed = scan(a.rootfs, a.features, a.objdump, max(1, a.jobs))
    for line in report(found, allowed, a.features):
        print(line)
    return 1 if found else 0


if __name__ == "__main__":
    sys.exit(main())
