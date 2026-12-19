#!/usr/bin/env python3
"""Whether an image has the firmware its device tree names.

    phone-fw-check.py ROOTFS TREE.dtb

Each node of the tree with a firmware-name (a remoteproc's, the GPU's
zap shader, IPA's, Venus') names the files its driver loads, relative to
the firmware directories; a node that is not enabled (its status, or a
parent's, neither okay nor ok) loads none, and is listed without being
counted. The kernel's loader (drivers/base/firmware_loader/main.c,
fw_path) looks in /lib/firmware/updates/<release>, /lib/firmware/updates,
/lib/firmware/<release> and /lib/firmware, <release> each of the image's
lib/modules; for the exact name only (CONFIG_FW_LOADER_COMPRESS off).

Lists each name and where the image has it. Exit status 1 when a file an
enabled node loads is missing, 2 when the tree cannot be read.
"""
import os
import struct
import sys

FDT_MAGIC = 0xD00DFEED
BEGIN_NODE, END_NODE, PROP, NOP, END = 1, 2, 3, 4, 9
FIRMWARE = "/lib/firmware"


def real(root, path):
    """The path an absolute path of the image names, symlinks followed
    inside the image (absolute ones too); None for a loop."""
    parts = [p for p in path.split("/") if p]
    out = []
    hops = 0
    while parts:
        name = parts.pop(0)
        if name == ".":
            continue
        if name == "..":
            if out:
                out.pop()
            continue
        full = os.path.join(root, *out, name)
        if os.path.islink(full):
            hops += 1
            if hops > 40:
                return None
            target = os.readlink(full)
            if target.startswith("/"):
                out = []
            parts = [p for p in target.split("/") if p] + parts
            continue
        out.append(name)
    return "/" + "/".join(out)


def file(root, path):
    """The image's path of its regular file at path, or None."""
    p = real(root, path)
    if p is None or not os.path.isfile(os.path.join(root, p.lstrip("/"))):
        return None
    return p


def releases(root):
    """The kernel releases the image has modules for."""
    p = real(root, "/lib/modules")
    d = os.path.join(root, p.lstrip("/")) if p else ""
    return sorted(n for n in os.listdir(d) if os.path.isdir(os.path.join(d, n))) if d and os.path.isdir(d) else []


def search_path(root):
    rel = releases(root)
    return ([f"{FIRMWARE}/updates/{r}" for r in rel] + [f"{FIRMWARE}/updates"]
            + [f"{FIRMWARE}/{r}" for r in rel] + [FIRMWARE])


def nodes(data):
    """A flattened device tree's nodes in order: (path, {property: value},
    parent's index or None)."""
    if len(data) < 40:
        raise ValueError("shorter than a device tree's header")
    magic, total, off_struct, off_strings, _, version, _, _, size_strings, size_struct = struct.unpack(">10I", data[:40])
    if magic != FDT_MAGIC:
        raise ValueError("not a flattened device tree")
    if total > len(data):
        raise ValueError(f"cut short: {len(data)} of {total} bytes")
    strings = data[off_strings:off_strings + size_strings]
    end = off_struct + size_struct if version >= 17 else total
    out, stack, pos = [], [], off_struct

    def word(at):
        return struct.unpack_from(">I", data, at)[0]

    while pos < end:
        token, pos = word(pos), pos + 4
        if token == BEGIN_NODE:
            nul = data.index(b"\0", pos)
            name = data[pos:nul].decode()
            pos = (nul + 4) & ~3
            parent = stack[-1] if stack else None
            path = "/" if parent is None else out[parent][0].rstrip("/") + "/" + name
            out.append((path, {}, parent))
            stack.append(len(out) - 1)
        elif token == END_NODE:
            if not stack:
                raise ValueError(f"an end of node at {pos - 4} outside any node")
            stack.pop()
        elif token == PROP:
            if not stack:
                raise ValueError(f"a property at {pos - 4} outside any node")
            length, nameoff = word(pos), word(pos + 4)
            pos += 8
            name = strings[nameoff:strings.index(b"\0", nameoff)].decode()
            out[stack[-1]][1][name] = data[pos:pos + length]
            pos = (pos + length + 3) & ~3
        elif token == NOP:
            continue
        elif token == END:
            break
        else:
            raise ValueError(f"token {token} at {pos - 4}")
    if not out:
        raise ValueError("no root node")
    return out


def strings(value):
    return [s.decode() for s in value[:-1].split(b"\0")] if value.endswith(b"\0") else [value.decode()]


def enabled(tree, i):
    while i is not None:
        path, props, parent = tree[i]
        if "status" in props and strings(props["status"])[0] not in ("okay", "ok"):
            return False
        i = parent
    return True


def check(root, dtb):
    """(lines, missing): one line per firmware-name string."""
    with open(dtb, "rb") as f:
        tree = nodes(f.read())
    symbols = next((props for path, props, _ in tree if path == "/__symbols__"), {})
    labels = {}
    for label, value in symbols.items():
        labels.setdefault(strings(value)[0], []).append(label)
    where = search_path(root)
    lines, missing, loaded = [], 0, 0
    for i, (path, props, _) in enumerate(tree):
        if path.startswith("/__") or "firmware-name" not in props:
            continue
        node = f"{path} ({', '.join(sorted(labels[path]))})" if path in labels else path
        on = enabled(tree, i)
        for name in strings(props["firmware-name"]):
            if not on:
                lines.append(f"disabled {node}: {name}")
                continue
            loaded += 1
            found = next((f for f in (file(root, f"{d}/{name}") for d in where) if f), None)
            if found:
                lines.append(f"present  {node}: {name} = {found}")
            else:
                missing += 1
                lines.append(f"MISSING  {node}: {name}")
    lines.append(f"{loaded} file(s) the enabled nodes of {os.path.basename(dtb)} load: "
                 f"{loaded - missing} in the image, {missing} missing (looked in {', '.join(where)})")
    return lines, missing


def main():
    if len(sys.argv) != 3:
        print(__doc__.strip().splitlines()[2].strip(), file=sys.stderr)
        return 2
    try:
        lines, missing = check(sys.argv[1], sys.argv[2])
    except (OSError, ValueError, IndexError, struct.error, UnicodeDecodeError) as e:
        print(f"{sys.argv[2]}: {e}")
        return 2
    print("\n".join(lines))
    return 1 if missing else 0


if __name__ == "__main__":
    sys.exit(main())
