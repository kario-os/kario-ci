#!/usr/bin/env python3
"""The device key's public half for the factory reset's QEMU test
(qemu-wiperepair.sh, 31-lock-and-biometrics.md §11). keystore/device.key
holds the Ed25519 device key's seed in base64 (package keystore); its
public half is what the device's attestations carry and its device ID is
named after (PH- and the SHA-256's first 6 bytes in hex), so a reset that
keeps the identity keeps it. Plain Python, as kas-container has it (no
cryptography module): RFC 8032's arithmetic, its section 5.1.5.

    qemu-wiperepair.py pub <device.key>   prints "<public half in base64> <device ID>"

Exits 1 on a file that holds no 32-byte seed."""
import base64
import binascii
import hashlib
import sys

P = 2**255 - 19
D = -121665 * pow(121666, P - 2, P) % P


def add(a, b):
    """Two points in extended coordinates (X, Y, Z, T) added."""
    x = (a[1] - a[0]) * (b[1] - b[0]) % P
    y = (a[1] + a[0]) * (b[1] + b[0]) % P
    c = 2 * a[3] * b[3] * D % P
    d = 2 * a[2] * b[2] % P
    e, f, g, h = y - x, d - c, d + c, y + x
    return (e * f % P, g * h % P, f * g % P, e * h % P)


def mul(s, a):
    q = (0, 1, 1, 0)
    while s:
        if s & 1:
            q = add(q, a)
        a = add(a, a)
        s >>= 1
    return q


def base():
    y = 4 * pow(5, P - 2, P) % P
    xx = (y * y - 1) * pow(D * y * y + 1, P - 2, P) % P
    x = pow(xx, (P + 3) // 8, P)
    if (x * x - xx) % P:
        x = x * pow(2, (P - 1) // 4, P) % P
    if x & 1:
        x = P - x
    return (x, y, 1, x * y % P)


def public(seed):
    """The Ed25519 public half of a 32-byte seed."""
    h = hashlib.sha512(seed).digest()
    s = int.from_bytes(h[:32], "little")
    s = (s & ((1 << 254) - 8)) | (1 << 254)
    x, y, z, _ = mul(s, base())
    zi = pow(z, P - 2, P)
    x, y = x * zi % P, y * zi % P
    return (y | (x & 1) << 255).to_bytes(32, "little")


def device_id(pub):
    return "PH-" + hashlib.sha256(pub).hexdigest()[:12]


def main(argv):
    if len(argv) != 3 or argv[1] != "pub":
        print(__doc__, file=sys.stderr)
        return 2
    try:
        with open(argv[2], "rb") as f:
            seed = base64.b64decode(f.read().strip(), validate=True)
    except (OSError, binascii.Error) as e:
        print(f"qemu-wiperepair: {argv[2]}: {e}", file=sys.stderr)
        return 1
    if len(seed) != 32:
        print(f"qemu-wiperepair: {argv[2]}: a seed of {len(seed)} bytes, not 32", file=sys.stderr)
        return 1
    pub = public(seed)
    print(base64.b64encode(pub).decode(), device_id(pub))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
