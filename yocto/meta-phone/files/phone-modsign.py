#!/usr/bin/env python3
"""Sign the kernel modules a recipe installed, as the kernel signs its own
when it is installed (phone-module.bbclass).

    phone-modsign.py --kernel-build DIR --key PEM --strip STRIP [--libdir LIB] ROOT

DIR is the kernel's build directory as OE shares it with module recipes
(STAGING_KERNEL_BUILDDIR): the kernel's release (include/config/
kernel.release), the hash it signs with (CONFIG_MODULE_SIG_HASH of its
.config), its certificate (certs/signing_key.x509; never the key, which
PEM is: the build directory's, phone-kernel.inc's) and scripts/sign-file,
which make-mod-scripts builds there and which finds libcrypto in LIB.
Every .ko under ROOT must be an ELF module built for that release (its
vermagic), or the kernel would refuse it: one that is not, or one
compressed, stops this before any module is changed. Then each is
stripped of its debug information (STRIP --strip-debug, as
INSTALL_MOD_STRIP=1 strips the kernel's own: a strip after signing would
drop the signature) and signed with sign-file; a signature it has already
(a vendor's, or this step's before) is cut off first. Exit status 1 when a
module is not signed.
"""
import argparse
import os
import re
import struct
import subprocess
import sys

MARKER = b"~Module signature appended~\n"
# struct module_signature, as phone-modsig-check.py reads it.
SIGINFO = struct.Struct(">BBBBB3xI")
MODULE = re.compile(r"\.ko(\.\w+)?$")
# By ELF class (32, 64-bit): where the header keeps the section headers'
# offset (and its type), where their entry size, count and the index of
# their names follow, and a section header's fields up to its size (name,
# type, flags, address, offset, size).
ELF = {1: (0x20, "I", 0x2E, "IIIIII"), 2: (0x28, "Q", 0x3A, "IIQQQQ")}


class Bad(Exception):
    pass


def read(path):
    with open(path, "rb") as f:
        return f.read()


def unsigned(data):
    """data without the signature sign-file appended to it, if any."""
    if not data.endswith(MARKER):
        return data
    end = len(data) - len(MARKER) - SIGINFO.size
    size = SIGINFO.unpack_from(data, end)[5] if end >= 0 else None
    if size is None or size > end:
        raise Bad("a signature marker without a whole signature before it")
    return data[:end - size]


def vermagic(data):
    """The vermagic in the .modinfo section of an ELF kernel module."""
    if data[:4] != b"\x7fELF" or data[4:5] not in (b"\1", b"\2") or data[5:6] not in (b"\1", b"\2"):
        raise Bad("not an ELF file")
    order = "<" if data[5] == 1 else ">"
    at_shoff, shoff_type, at_shentsize, fields = ELF[data[4]]
    try:
        shoff = struct.unpack_from(order + shoff_type, data, at_shoff)[0]
        shentsize, shnum, shstrndx = struct.unpack_from(order + "HHH", data, at_shentsize)
        header = struct.Struct(order + fields)
        sections = [header.unpack_from(data, shoff + k * shentsize) for k in range(shnum)]
        names = data[sections[shstrndx][4]:sections[shstrndx][4] + sections[shstrndx][5]]
        for name, _, _, _, offset, size in sections:
            if names[name:names.index(b"\0", name)] == b".modinfo":
                for item in data[offset:offset + size].split(b"\0"):
                    if item.startswith(b"vermagic="):
                        return item[len(b"vermagic="):].decode("utf-8", "replace")
                raise Bad("no vermagic in its .modinfo section")
    except (struct.error, IndexError, ValueError):
        raise Bad("a broken ELF file") from None
    raise Bad("no .modinfo section: not a kernel module")


def run(args, env=None):
    r = subprocess.run(args, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, env=env)
    if r.returncode != 0:
        raise Bad(f"{' '.join(args)}: exit status {r.returncode}\n{r.stdout.rstrip()}")


def kernel(build):
    """The release, hash, certificate and sign-file of the kernel built in build."""
    def need(rel, why):
        path = os.path.join(build, rel)
        if not os.path.exists(path):
            raise Bad(f"no {path} ({why})")
        return path
    release = read(need("include/config/kernel.release", "the kernel's do_shared_workdir copies it")).decode().strip()
    config = read(need(".config", "the kernel's do_shared_workdir copies it")).decode("utf-8", "replace")
    m = re.search(r'^CONFIG_MODULE_SIG_HASH="([^"]+)"$', config, re.M)
    if not m:
        raise Bad(f"{build}/.config has no CONFIG_MODULE_SIG_HASH: the kernel checks no module signatures "
                  "(phone-lockdown.cfg)")
    cert = need("certs/signing_key.x509", "the kernel's do_shared_workdir copies it from a kernel that signs modules")
    sign_file = need("scripts/sign-file", "make-mod-scripts builds it")
    return release, m.group(1), cert, sign_file


def sign(build, key, strip, libdir, root, out=print):
    release, hash_, cert, sign_file = kernel(build)
    if not os.path.exists(key):
        raise Bad(f"no kernel module signing key {key}: yocto/ota-keys.sh makes it (make ota-keys, "
                  "which make yocto-build runs)")
    modules, problems = {}, []
    for top, dirs, files in os.walk(root):
        dirs.sort()
        for name in sorted(files):
            if not MODULE.search(name):
                continue
            path = os.path.join(top, name)
            rel = os.path.relpath(path, root)
            if not name.endswith(".ko"):
                problems.append(f"{rel}: compressed: sign-file signs a module before it is compressed")
                continue
            try:
                body = unsigned(read(path))
                magic = vermagic(body)
            except Bad as e:
                problems.append(f"{rel}: {e}")
                continue
            if (magic.split() or [""])[0] != release:
                problems.append(f"{rel}: built for Linux {(magic.split() or ['?'])[0]} (vermagic {magic!r}), "
                                f"the kernel is {release}")
                continue
            modules[path] = body
    if problems:
        raise Bad("\n".join(problems))
    if not modules:
        out(f"phone-modsign: no kernel modules under {root}")
        return
    env = dict(os.environ)
    if libdir:
        env["LD_LIBRARY_PATH"] = os.pathsep.join(p for p in (libdir, env.get("LD_LIBRARY_PATH")) if p)
    for path, body in modules.items():
        if len(body) != os.path.getsize(path):
            with open(path, "wb") as f:
                f.write(body)
        run([strip, "--strip-debug", path])
        run([sign_file, hash_, key, cert, path], env=env)
        if not read(path).endswith(MARKER):
            raise Bad(f"{os.path.relpath(path, root)}: sign-file appended no signature")
        out(f"phone-modsign: {os.path.relpath(path, root)}: signed ({hash_}) for Linux {release}")


def main():
    p = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    p.add_argument("--kernel-build", required=True)
    p.add_argument("--key", required=True)
    p.add_argument("--strip", required=True)
    p.add_argument("--libdir")
    p.add_argument("root")
    a = p.parse_args()
    try:
        sign(a.kernel_build, a.key, a.strip, a.libdir, a.root)
    except (Bad, OSError) as e:
        for line in str(e).splitlines():
            print(f"phone-modsign: {line}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
