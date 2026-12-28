#!/usr/bin/env python3
"""Test the image's zram setup (zram.sh, phone-zram.service) outside the
image: a made-up root (PHONE_ZRAM_ROOT) with the kernel command line,
meminfo, the SKU's sku.json and zram0's files, mkswap and swapon made up
(busybox's awk, sed and head where there is busybox, as the image's are).
A 2 GB or 1 GB memory tier gets zram of half the memory, the tier's or
the phone's own where that is less, zstd, priority 100, swappiness 150 and
page-cluster 0; a 4 GB tier, phone.zram=0, a kernel without zram and a
sku.json without memory_mb get none and say why; a kernel whose zram has
no zstd keeps its own and says which.

    zram-test.py
"""
import os
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
ZRAM = os.path.join(HERE, "meta-phone", "recipes-phone", "phone-fw", "files", "zram.sh")

# mkswap and swapon: their arguments into $FAKE_DIR/calls.
TOOL = """#!/bin/sh
echo "$(basename "$0") $*" >> "$FAKE_DIR/calls"
"""
# zram's comp_algorithm refuses what it does not list: a read-only file
# stands in for a kernel without zstd (root writes it all the same).
NO_ZSTD = "lzo [lzo-rle] lz4\n"


def write(path, text):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8") as f:
        f.write(text)


def read(path):
    try:
        with open(path, encoding="utf-8") as f:
            return f.read().strip()
    except OSError:
        return None


def main():
    failures = []

    def check(what, cond, out=""):
        if not cond:
            failures.append(f"{what}\n{out}")

    with tempfile.TemporaryDirectory() as d:
        bindir = os.path.join(d, "bin")
        os.makedirs(bindir)
        for tool in ("mkswap", "swapon"):
            write(os.path.join(bindir, tool), TOOL)
            os.chmod(os.path.join(bindir, tool), 0o755)
        busybox = shutil.which("busybox")
        if busybox:
            for applet in ("awk", "sed", "head", "cat"):
                os.symlink(busybox, os.path.join(bindir, applet))

        def run(tier, mem_mb, cmdline="console=ttyAMA0", zram=True, zstd=True):
            root = os.path.join(d, "root")
            shutil.rmtree(root, ignore_errors=True)
            calls = os.path.join(d, "calls")
            if os.path.exists(calls):
                os.remove(calls)
            write(os.path.join(root, "proc", "cmdline"), cmdline + "\n")
            write(os.path.join(root, "proc", "meminfo"), f"MemTotal:       {mem_mb * 1024} kB\nMemFree:        1000 kB\n")
            write(os.path.join(root, "proc", "sys", "vm", "swappiness"), "60\n")
            write(os.path.join(root, "proc", "sys", "vm", "page-cluster"), "3\n")
            sku = '{\n  "id": "x",\n' + (f'  "memory_mb": {tier},\n' if tier else "") + '  "region": "cn"\n}\n'
            write(os.path.join(root, "usr", "share", "phone", "sku.json"), sku)
            if zram:
                block = os.path.join(root, "sys", "block", "zram0")
                write(os.path.join(block, "disksize"), "0\n")
                write(os.path.join(block, "comp_algorithm"), "lzo lzo-rle lz4 [zstd]\n" if zstd else NO_ZSTD)
                if not zstd:
                    os.chmod(os.path.join(block, "comp_algorithm"), 0o444)
            env = dict(os.environ, PATH=bindir + os.pathsep + os.environ["PATH"], PHONE_ZRAM_ROOT=root, FAKE_DIR=d)
            p = subprocess.run(["sh", ZRAM], env=env, capture_output=True, text=True)
            out = p.stdout + p.stderr
            return p.returncode, out, root, (read(calls) or "").splitlines()

        def vm(root, name):
            return read(os.path.join(root, "proc", "sys", "vm", name))

        def disksize(root):
            return read(os.path.join(root, "sys", "block", "zram0", "disksize"))

        rc, out, root, calls = run(2048, 1500)
        dev = os.path.join(root, "dev", "zram0")
        check("2 GB tier in 1500 MB: exit 0", rc == 0, out)
        check("2 GB tier in 1500 MB: half the phone's memory", disksize(root) == "750M", out)
        check("2 GB tier in 1500 MB: zstd", read(os.path.join(root, "sys", "block", "zram0", "comp_algorithm")) == "zstd", out)
        check("2 GB tier in 1500 MB: mkswap, then swapon at priority 100",
              calls == [f"mkswap {dev}", f"swapon -p 100 {dev}"], "\n".join(calls) + "\n" + out)
        check("2 GB tier in 1500 MB: swappiness 150, page-cluster 0",
              (vm(root, "swappiness"), vm(root, "page-cluster")) == ("150", "0"), out)
        check("2 GB tier in 1500 MB: one line saying what it did",
              out == "phone-zram: 750 MB (zstd) for the 2048 MB memory tier in 1500 MB; swappiness 150, page-cluster 0\n", out)

        rc, out, root, calls = run(2048, 7480)
        check("2 GB tier on an 8 GB phone (the 6T): half the tier's", rc == 0 and disksize(root) == "1024M", out)
        rc, out, root, calls = run(1024, 968)
        check("1 GB tier in QEMU's 968 MB: half of that", rc == 0 and disksize(root) == "484M", out)
        rc, out, root, calls = run(2048, 968)
        check("2 GB image booted in 1 GB (SOAK_MEM=1024): half the phone's", rc == 0 and disksize(root) == "484M", out)

        for what, args, says in (("4 GB tier", (4096, 3700),
                                  "none for the 4096 MB memory tier (zram is for 2048 MB and less)"),
                                 ("phone.zram=0", (2048, 1500, "console=ttyAMA0 phone.zram=0 quiet"), "off (phone.zram=0)"),
                                 ("a kernel without zram", (2048, 1500, "console=ttyAMA0", False),
                                  "the kernel has no zram (CONFIG_ZRAM): none for the 2048 MB memory tier"),
                                 ("no memory_mb", (0, 1500),
                                  "none for the unknown MB memory tier (zram is for 2048 MB and less)")):
            rc, out, root, calls = run(*args)
            check(f"{what}: exit 0, nothing set up", rc == 0 and calls == [] and vm(root, "swappiness") == "60"
                  and disksize(root) in (None, "0"), out)
            check(f"{what}: says why", out == f"phone-zram: {says}\n", out)

        if os.geteuid() != 0:
            rc, out, root, calls = run(2048, 1500, zstd=False)
            check("no zstd: the kernel's own, said", rc == 0 and disksize(root) == "750M" and out ==
                  "phone-zram: the kernel's zram has no zstd; lzo-rle\n"
                  "phone-zram: 750 MB (lzo-rle) for the 2048 MB memory tier in 1500 MB; swappiness 150, page-cluster 0\n",
                  out)

    for f in failures:
        print("FAIL:", f)
    print(f"zram-test: {'FAIL' if failures else 'PASS'}")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
