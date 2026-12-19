#!/usr/bin/env python3
"""Check the OnePlus 6T's U-Boot boot image (39-oneplus-6t.md §5.1), the one
OnePlus's ABL starts: u-boot-oneplus-fajita.img, which bitbake u-boot
deploys with yocto/kas/fajita-uboot.yml (make yocto-fajita-uboot).

What ABL needs of it: an Android boot image of header version 0 at the
machine's page size and offsets, no command line (ABL's words reach U-Boot
in /chosen/bootargs; a root= would be the system's), a gzip-compressed
arm64 Image as the kernel with the device tree appended at its end, whose
compatible, msm-id and board-id are the 6T's (ABL picks the appended tree
by them), a cpio archive as the ramdisk, all within the 64 MiB boot
partition. What Kario's chain needs of it: the board name kario-u-boot
(kario_boot refuses a boot partition holding it), U-Boot 2026.01 or later,
kario-fajita.env as the default environment, the panel as a simple
framebuffer in /chosen with its memory reserved but mapped (U-Boot draws
into it), and with --key the build's AVB key built in, in avbtool's public
key format (avbtool extract_public_key).

    fajita-uboot.py check IMAGE [--key avb.pub.pem]

Exit status 0 when the image passes, 1 with each problem on its own line.
"""
import argparse
import base64
import os
import re
import struct
import sys
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))
ENV = os.path.join(HERE, "meta-phone", "recipes-bsp", "u-boot", "files", "kario-fajita.env")

HEADER = 1632
PAGE = 4096
BASE = 0x00000000
KERNEL_OFFSET = 0x00008000
RAMDISK_OFFSET = 0x01000000
SECOND_OFFSET = 0x00F00000
TAGS_OFFSET = 0x00000100
BOARD = "kario-u-boot"
LIMIT = 64 << 20
UBOOT = (2026, 1)
COMPATIBLE = ["oneplus,fajita", "qcom,sdm845"]
MSM_ID = [0x141, 0x20001]
BOARD_ID = [8, 0, 18801, 41]
FRAMEBUFFER = 0x9D400000
WIDTH, HEIGHT = 1080, 2340
FORMAT = "a8r8g8b8"


def pages(n, page):
    return (n + page - 1) // page * page


def fdt(blob):
    """The nodes of a flattened device tree: {path: {property: value}}."""
    if len(blob) < 40:
        raise ValueError("too short for a device tree")
    magic, total, off_struct, off_strings = struct.unpack_from(">4I", blob)
    if magic != 0xD00DFEED or total > len(blob):
        raise ValueError("no device tree header")
    nodes, path, p = {}, [], off_struct
    while True:
        (tok,) = struct.unpack_from(">I", blob, p)
        p += 4
        if tok == 1:
            end = blob.index(b"\0", p)
            path.append(blob[p:end].decode())
            nodes["/" + "/".join(path[1:])] = {}
            p = (end + 4) & ~3
        elif tok == 2:
            path.pop()
        elif tok == 3:
            size, nameoff = struct.unpack_from(">II", blob, p)
            s = off_strings + nameoff
            nodes["/" + "/".join(path[1:])][blob[s:blob.index(b"\0", s)].decode()] = blob[p + 8:p + 8 + size]
            p = (p + 8 + size + 3) & ~3
        elif tok == 4:
            continue
        elif tok == 9:
            return nodes
        else:
            raise ValueError(f"token {tok} at {p - 4}")


def cells(v):
    return list(struct.unpack(f">{len(v) // 4}I", v)) if v is not None and len(v) % 4 == 0 else None


def strings(v):
    return v.rstrip(b"\0").decode(errors="replace").split("\0") if v else []


def cpio_names(b):
    """The names in a newc cpio archive, up to its trailer."""
    names, p = [], 0
    while True:
        if b[p:p + 6] not in (b"070701", b"070702"):
            raise ValueError(f"no newc header at {p}")
        size, namesize = int(b[p + 54:p + 62], 16), int(b[p + 94:p + 102], 16)
        name = b[p + 110:p + 110 + namesize - 1].decode()
        p = pages(pages(p + 110 + namesize, 4) + size, 4)
        names.append(name)
        if name == "TRAILER!!!":
            return names


def der(b, p):
    """The DER element at p: (tag, start of its content, its end)."""
    tag, n = b[p], b[p + 1]
    p += 2
    if n & 0x80:
        k = n & 0x7F
        n = int.from_bytes(b[p:p + k], "big")
        p += k
    return tag, p, p + n


def rsa_public(pem):
    """n and e of an RSA public key in PEM, as SubjectPublicKeyInfo (openssl
    rsa -pubout, yocto/ota-keys.sh) or PKCS#1."""
    m = re.search(r"-----BEGIN (RSA )?PUBLIC KEY-----(.*?)-----END", pem, re.S)
    if not m:
        raise ValueError("no PEM public key")
    b = base64.b64decode("".join(m.group(2).split()))
    _, p, _ = der(b, 0)
    if not m.group(1):
        _, _, end = der(b, p)
        tag, q, end = der(b, end)
        if tag != 3:
            raise ValueError("no BIT STRING in SubjectPublicKeyInfo")
        b = b[q + 1:end]
        _, p, _ = der(b, 0)
    _, q, end = der(b, p)
    n = int.from_bytes(b[q:end], "big")
    _, q, end2 = der(b, end)
    return n, int.from_bytes(b[q:end2], "big")


def avb_key(n):
    """n in avbtool's public key format: AvbRSAPublicKeyHeader (key bits,
    n0inv = -1/n mod 2^32), n, then r^2 mod n with r = 2^bits."""
    bits = (n.bit_length() + 7) // 8 * 8
    n0inv = 2**32 - pow(n, -1, 2**32)
    rr = pow(2, 2 * n.bit_length(), n)
    return struct.pack(">II", bits, n0inv) + n.to_bytes(bits // 8, "big") + rr.to_bytes(bits // 8, "big")


def env_lines(path=ENV):
    with open(path) as f:
        return [line.rstrip("\n") for line in f if line.strip() and not line.startswith("#")]


def check(img, key=None, env=None):
    """The problems of the image (bytes), [] when it passes; key: the text of
    the build's avb.pub.pem."""
    problems = []
    if len(img) < HEADER or img[:8] != b"ANDROID!":
        return ["not an Android boot image (no ANDROID! header)"]
    (kernel_size, kernel_addr, ramdisk_size, ramdisk_addr, second_size, second_addr, tags_addr, page, version,
     _os) = struct.unpack_from("<10I", img, 8)
    name = img[48:64].split(b"\0")[0].decode(errors="replace")
    cmdline = (img[64:576].split(b"\0")[0] + img[608:HEADER].split(b"\0")[0]).decode(errors="replace")
    if version != 0:
        problems.append(f"header version {version}, not 0")
    if page != PAGE:
        problems.append(f"page size {page}, not {PAGE}")
    for what, got, want in (("kernel", kernel_addr, BASE + KERNEL_OFFSET), ("ramdisk", ramdisk_addr, BASE + RAMDISK_OFFSET),
                            ("tags", tags_addr, BASE + TAGS_OFFSET)):
        if got != want:
            problems.append(f"{what} address {got:#010x}, not {want:#010x}")
    # mkbootimg writes 0 for a second stage there is none of.
    if second_addr not in (0, BASE + SECOND_OFFSET):
        problems.append(f"second address {second_addr:#010x}, not {BASE + SECOND_OFFSET:#010x} or 0")
    if second_size:
        problems.append(f"a second stage of {second_size} bytes")
    if name != BOARD:
        problems.append(f"board name {name!r}, not {BOARD!r}")
    if "root=" in cmdline:
        problems.append(f"root= on the command line ({cmdline!r}): ABL's words come through /chosen/bootargs")
    elif cmdline:
        problems.append(f"a command line ({cmdline!r}): ABL's words come through /chosen/bootargs")
    if len(img) > LIMIT:
        problems.append(f"{len(img)} bytes, larger than the 64 MiB boot partition")
    if page < 2048 or page & (page - 1):
        return problems
    size = page + pages(kernel_size, page) + pages(ramdisk_size, page) + pages(second_size, page)
    if size > len(img):
        return problems + [f"its parts reach to byte {size}, beyond the image's {len(img)}"]

    kernel = img[page:page + kernel_size]
    ramdisk = img[page + pages(kernel_size, page):page + pages(kernel_size, page) + ramdisk_size]
    if kernel[:2] != b"\x1f\x8b":
        problems.append("the kernel is not gzip")
        uboot, dtb = b"", b""
    else:
        z = zlib.decompressobj(16 + zlib.MAX_WBITS)
        try:
            uboot = z.decompress(kernel)
        except zlib.error as e:
            uboot = b""
            problems.append(f"the kernel's gzip stream is broken ({e})")
        if uboot and not z.eof:
            problems.append("the kernel's gzip stream does not end")
        dtb = z.unused_data
    if uboot:
        if len(uboot) < 64 or uboot[56:60] != b"ARM\x64":
            problems.append("the kernel is not an arm64 Image (no ARM\\x64 magic at 56)")
        m = re.search(rb"U-Boot (20\d\d)\.(\d\d)", uboot)
        if not m:
            problems.append("no U-Boot version string in the kernel")
        elif (int(m.group(1)), int(m.group(2))) < UBOOT:
            problems.append(f"U-Boot {m.group(1).decode()}.{m.group(2).decode()}, older than "
                            f"{UBOOT[0]}.{UBOOT[1]:02d} (the 6T's upstream support)")
        for line in env if env is not None else env_lines():
            if line.encode() + b"\0" not in uboot:
                problems.append(f"the default environment lacks {line!r} (kario-fajita.env)")
        if key is not None:
            try:
                n, e = rsa_public(key)
            except (ValueError, IndexError) as err:
                problems.append(f"the AVB key is not an RSA public key in PEM ({err})")
            else:
                if e != 65537:
                    problems.append(f"the AVB key's exponent is {e}: avbtool takes only 65537")
                elif avb_key(n) not in uboot:
                    problems.append("U-Boot does not carry the AVB key in avbtool's public key format")
    problems += check_dtb(dtb)
    try:
        names = cpio_names(ramdisk)
        if set(names) - {".", "TRAILER!!!"}:
            problems.append(f"the ramdisk holds {sorted(set(names) - {'.', 'TRAILER!!!'})}, not nothing")
    except (ValueError, IndexError) as err:
        problems.append(f"the ramdisk is not a cpio archive ({err})")
    return problems


def check_dtb(dtb):
    if not dtb:
        return ["no device tree at the kernel's end"]
    if len(dtb) < 40 or struct.unpack_from(">II", dtb) != (0xD00DFEED, len(dtb)):
        return [f"no device tree at the kernel's end (the {len(dtb)} bytes after the gzip stream are not one)"]
    try:
        nodes = fdt(dtb)
    except (ValueError, IndexError, struct.error) as err:
        return [f"the appended device tree does not parse ({err})"]
    problems = []
    root = nodes.get("/", {})
    if strings(root.get("compatible")) != COMPATIBLE:
        problems.append(f"compatible {strings(root.get('compatible'))}, not {COMPATIBLE}")
    if cells(root.get("qcom,msm-id")) != MSM_ID:
        problems.append(f"qcom,msm-id {cells(root.get('qcom,msm-id'))}, not {MSM_ID}")
    if cells(root.get("qcom,board-id")) != BOARD_ID:
        problems.append(f"qcom,board-id {cells(root.get('qcom,board-id'))}, not {BOARD_ID}")
    fb_size = WIDTH * HEIGHT * 4
    fb = nodes.get(f"/chosen/framebuffer@{FRAMEBUFFER:x}")
    if fb is None:
        problems.append(f"no /chosen/framebuffer@{FRAMEBUFFER:x}")
    else:
        for prop, want in (("compatible", ["simple-framebuffer"]), ("format", [FORMAT])):
            if strings(fb.get(prop)) != want:
                problems.append(f"the framebuffer's {prop} {strings(fb.get(prop))}, not {want}")
        for prop, want in (("reg", [0, FRAMEBUFFER, 0, fb_size]), ("width", [WIDTH]), ("height", [HEIGHT]),
                           ("stride", [WIDTH * 4])):
            if cells(fb.get(prop)) != want:
                problems.append(f"the framebuffer's {prop} {cells(fb.get(prop))}, not {want}")
    splash = []
    for path, props in nodes.items():
        r = cells(props.get("reg"))
        if path.startswith("/reserved-memory/") and r and len(r) == 4:
            at, size = r[0] << 32 | r[1], r[2] << 32 | r[3]
            if at <= FRAMEBUFFER and FRAMEBUFFER + fb_size <= at + size:
                splash.append((path, props))
    if not splash:
        problems.append(f"no reserved memory covers the framebuffer at {FRAMEBUFFER:#x}")
    for path, props in splash:
        if "no-map" in props:
            problems.append(f"{path} is no-map: U-Boot could not draw into the framebuffer")
    return problems


def main(argv=None):
    ap = argparse.ArgumentParser(prog="fajita-uboot.py", description=__doc__.splitlines()[0])
    sub = ap.add_subparsers(dest="cmd", required=True)
    c = sub.add_parser("check", help="check u-boot-oneplus-fajita.img")
    c.add_argument("image")
    c.add_argument("--key", help="the build's avb.pub.pem")
    args = ap.parse_args(argv)
    try:
        with open(args.image, "rb") as f:
            img = f.read()
        key = None
        if args.key:
            with open(args.key) as f:
                key = f.read()
    except OSError as e:
        print(f"fajita-uboot: {e}", file=sys.stderr)
        return 1
    problems = check(img, key)
    for p in problems:
        print(f"fajita-uboot: {args.image}: {p}")
    if problems:
        return 1
    m = re.search(rb"U-Boot 20\d\d\.\d\d[^\0]*", zlib.decompressobj(16 + zlib.MAX_WBITS).decompress(
        img[PAGE:PAGE + struct.unpack_from("<I", img, 8)[0]]))
    print(f"fajita-uboot: {args.image}: ok ({len(img)} bytes, {m.group(0).decode(errors='replace')}"
          f"{', the AVB key built in' if key else ''})")
    return 0


if __name__ == "__main__":
    sys.exit(main())
