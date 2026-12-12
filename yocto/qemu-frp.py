#!/usr/bin/env python3
"""The emulator's frp partition (43-phone-partitions.md §8.2): a disk of
its own, GPT with 512-byte sectors (qemu-super.py's), holding one 1 MiB
partition named frp, all zero but the last byte, whose lowest bit is
"Allow OEM unlocking". phone-oemunlock finds the partition by that name
on any disk: the selftest's machines (qemu-selftest.sh) and rescue mode's
test (qemu-rescue.sh) get it as a second virtio disk; the U-Boot test's
disk has an frp of its own (qemu-uboot.py).

    qemu-frp.py make <image> [0|1]   the disk, the bit as given (0)
    qemu-frp.py bit <image>          the bit, 0 or 1
"""
import importlib.util
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location("qemu_super", os.path.join(HERE, "qemu-super.py"))
qsuper = importlib.util.module_from_spec(spec)
spec.loader.exec_module(qsuper)

SIZE = qsuper.MIB


def make(path, bit):
    spans = qsuper.gpt(path, [("frp", SIZE)])
    at, size = spans["frp"]
    with open(path, "r+b") as f:
        f.seek(at + size - 1)
        f.write(bytes([bit]))


def bit(path):
    at, size = qsuper.gpt_parts(path)["frp"]
    with open(path, "rb") as f:
        f.seek(at + size - 1)
        return f.read(1)[0] & 1


def main(argv):
    if len(argv) in (2, 3) and argv[0] == "make" and argv[2:] in ([], ["0"], ["1"]):
        make(argv[1], int(argv[2]) if argv[2:] else 0)
    elif len(argv) == 2 and argv[0] == "bit":
        print(bit(argv[1]))
    else:
        sys.exit(__doc__)


if __name__ == "__main__":
    main(sys.argv[1:])
