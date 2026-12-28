#!/usr/bin/env python3
"""A product's own selftest parts on the emulator (make yocto-selftest
SELFTEST_EXTRA=, yocto/qemu-selftest.sh): their files' text one after
another, each ending in a newline, on a disk of its own, GPT with 512-byte
sectors (qemu-super.py's), in one partition named selftest-extra, zero
after the text. Every machine of the run gets the disk (snapshot keeps it
as it is); the image's selftest-boot.sh finds the partition by that name
where the kernel command line has phone.selftest-extra=1, and hands the
text without the zeros to phone-shell --extra.

    qemu-extra.py make <image> <file>...   the disk
    qemu-extra.py text <image>             the text, as the image reads it
"""
import importlib.util
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location("qemu_super", os.path.join(HERE, "qemu-super.py"))
qsuper = importlib.util.module_from_spec(spec)
spec.loader.exec_module(qsuper)

NAME = "selftest-extra"


def make(path, files):
    data = b""
    for name in files:
        with open(name, "rb") as f:
            raw = f.read()
        if b"\0" in raw:
            sys.exit(f"{name}: a zero byte: the image reads the text up to the zeros after it")
        data += raw if raw.endswith(b"\n") else raw + b"\n"
    at, _ = qsuper.gpt(path, [(NAME, max(1, len(data)))])[NAME]
    with open(path, "r+b") as f:
        f.seek(at)
        f.write(data)


def text(path):
    at, size = qsuper.gpt_parts(path)[NAME]
    with open(path, "rb") as f:
        f.seek(at)
        return f.read(size).replace(b"\0", b"").decode("utf-8")


def main(argv):
    if len(argv) >= 3 and argv[0] == "make":
        make(argv[1], argv[2:])
    elif len(argv) == 2 and argv[0] == "text":
        sys.stdout.write(text(argv[1]))
    else:
        sys.exit(__doc__)


if __name__ == "__main__":
    main(sys.argv[1:])
