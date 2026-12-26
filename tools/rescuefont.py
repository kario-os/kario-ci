#!/usr/bin/env python3
"""Rescue mode's glyphs for the Chinese languages (43-phone-partitions.md
§8.4): every character of phone-rescue's Chinese catalogs, from GNU
Unifont's BDF, doubled to 32x32, as a PSF2 console font with its Unicode
table, which phone-rescue loads into the VT. The build makes it from the
catalogs (the recipe phone-rescue-font), so a string cannot lack its glyph:
a character the font cannot take stops the build instead.

    tools/rescuefont.py [--notice FILE] <unifont.bdf[.gz]> <out.psf> <catalog.json>...

The glyphs: positions 0-127 are ASCII's (the VT clears the screen with glyph
0x20, and draws a character missing from the Unicode table below 128 with
the glyph at its code), the controls and DEL blank; then U+FFFD and every
other character of the catalogs' keys and values, by code point. A glyph 16
dots wide fills its cell, one 8 wide is centred in it.

Exit status 1, naming the characters, when one has no glyph in the BDF,
lies beyond the 16-bit codes the VT maps, or takes no cell of its own (a
control, a combining mark, a format character), or when the glyphs pass the
512 a console font holds (Linux's vt.c, max_font_glyphs); 2 when the
arguments or a file are wrong. --notice writes the copyright notice the
OFL asks every copy to carry: the BDF's own.
"""
import argparse
import gzip
import json
import os
import struct
import sys
import unicodedata

CELL = 32
SCALE = 2
MAX_GLYPHS = 512
PSF2_MAGIC = 0x864AB572
# Unifont's cells: 8 or 16 dots wide, 16 high, from 2 below the baseline.
SOURCE_HEIGHT, SOURCE_Y = 16, -2
NO_CELL = {"Cc", "Cf", "Cs", "Co", "Cn", "Mn", "Mc", "Me", "Zl", "Zp"}


class Refused(Exception):
    """A character or glyph the font cannot take."""


def read_bdf(path):
    """The BDF's glyphs by code point, each (width, height, x, y, rows): a
    row an integer whose highest of the row's bits is the leftmost dot; and
    its properties."""
    opener = gzip.open if path.endswith(".gz") else open
    glyphs, props = {}, {}
    cp = box = rows = None
    in_props = False
    with opener(path, "rt", encoding="utf-8") as f:
        for line in f:
            word = line.split(None, 1)
            if not word:
                continue
            key = word[0]
            if key == "STARTPROPERTIES":
                in_props = True
            elif key == "ENDPROPERTIES":
                in_props = False
            elif in_props:
                value = word[1].strip() if len(word) > 1 else ""
                if len(value) >= 2 and value[0] == value[-1] == '"':
                    value = value[1:-1].replace('""', '"')
                props[key] = value
            elif key == "ENCODING":
                cp = int(word[1])
            elif key == "BBX":
                box = tuple(int(n) for n in word[1].split())
            elif key == "BITMAP":
                rows = []
            elif key == "ENDCHAR":
                if cp is not None and cp >= 0 and box and rows is not None:
                    glyphs[cp] = box + (rows,)
                cp = box = rows = None
            elif rows is not None:
                rows.append(int(key, 16))
    return glyphs, props


def cell(cp, glyph):
    """The glyph in a CELL x CELL cell: CELL rows of CELL / 8 bytes."""
    w, h, x0, y0, rows = glyph
    if w not in (8, 16) or (h, x0, y0) != (SOURCE_HEIGHT, 0, SOURCE_Y) or len(rows) != h:
        raise Refused(f"U+{cp:04X}: a {w}x{h} glyph at {x0} {y0}, not 8 or 16 by {SOURCE_HEIGHT} at 0 {SOURCE_Y}")
    bits = (w + 7) // 8 * 8
    left = (CELL - SCALE * w) // 2
    out = bytearray()
    for r in rows:
        v = 0
        for x in range(w):
            if r >> (bits - 1 - x) & 1:
                for s in range(SCALE):
                    v |= 1 << (CELL - 1 - (left + SCALE * x + s))
        out += v.to_bytes(CELL // 8, "big") * SCALE
    return bytes(out)


def characters(catalogs):
    """Every character of the catalogs' keys and values."""
    chars = set()
    for path in catalogs:
        with open(path, encoding="utf-8") as f:
            cat = json.load(f)
        if not isinstance(cat, dict) or not all(isinstance(k, str) and isinstance(v, str) for k, v in cat.items()):
            raise ValueError(f"{path}: not a catalog of strings")
        for k, v in cat.items():
            chars.update(k, v)
    return chars


def layout(glyphs, chars):
    """The font's positions: a code point each, None for a blank."""
    order = [c if 0x20 <= c < 0x7F else None for c in range(128)]
    rest = sorted({ord(c) for c in chars if ord(c) >= 0x80} | {0xFFFD})
    bad = [f"U+{ord(c):04X} is a control" for c in sorted(chars) if ord(c) < 0x20 or ord(c) == 0x7F]
    for c in rest:
        cat = unicodedata.category(chr(c))
        if c > 0xFFFF:
            bad.append(f"U+{c:04X} lies beyond the 16-bit codes the VT maps")
        elif cat in NO_CELL:
            bad.append(f"U+{c:04X} takes no cell of its own ({cat})")
        elif c not in glyphs:
            bad.append(f"U+{c:04X} has no glyph in the font")
    for c in range(0x20, 0x7F):
        if c not in glyphs:
            bad.append(f"U+{c:04X} (ASCII) has no glyph in the font")
    if bad:
        raise Refused("; ".join(bad))
    order += rest
    if len(order) > MAX_GLYPHS:
        raise Refused(f"{len(order)} glyphs: a console font holds {MAX_GLYPHS}")
    return order


def psf2(glyphs, order):
    """The PSF2 font: header, glyphs, and each glyph's character in UTF-8
    ended by 0xFF (a blank's entry empty)."""
    data, table = bytearray(), bytearray()
    for c in order:
        if c is None:
            data += bytes(CELL * CELL // 8)
        else:
            data += cell(c, glyphs[c])
            table += chr(c).encode("utf-8")
        table += b"\xff"
    head = struct.pack("<8I", PSF2_MAGIC, 0, 32, 1, len(order), CELL * CELL // 8, CELL, CELL)
    return head + bytes(data) + bytes(table)


def notice(props, n):
    if not props.get("COPYRIGHT"):
        raise Refused("the BDF has no COPYRIGHT: the notice the OFL asks for")
    return (f"phone-rescue's glyphs for the Chinese languages: {n} glyphs of GNU Unifont "
            f"{props.get('FONT_VERSION', '')}, doubled to {CELL}x{CELL} (Kario's tools/rescuefont.py).\n\n"
            f"{props['COPYRIGHT']}\n\n"
            "This font is used under the SIL Open Font License 1.1, in OFL-1.1.txt beside it.\n")


def main(argv=None):
    ap = argparse.ArgumentParser(description="Rescue mode's glyphs for the Chinese languages, from GNU Unifont.")
    ap.add_argument("--notice", help="write the font's copyright notice here")
    ap.add_argument("bdf")
    ap.add_argument("out")
    ap.add_argument("catalogs", nargs="+")
    a = ap.parse_args(argv)
    try:
        glyphs, props = read_bdf(a.bdf)
        order = layout(glyphs, characters(a.catalogs))
        font = psf2(glyphs, order)
        text = notice(props, len(order)) if a.notice else None
    except Refused as e:
        print(f"rescuefont: {e}", file=sys.stderr)
        return 1
    except (OSError, ValueError) as e:
        print(f"rescuefont: {e}", file=sys.stderr)
        return 2
    with open(a.out + ".new", "wb") as f:
        f.write(font)
    os.replace(a.out + ".new", a.out)
    if text is not None:
        with open(a.notice, "w", encoding="utf-8") as f:
            f.write(text)
    han = sum(1 for c in order if c is not None and unicodedata.name(chr(c), "").startswith("CJK UNIFIED"))
    print(f"rescuefont: {len(order)} glyphs ({han} Han characters), {len(font)} bytes: {a.out}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
