"""Tests of tools/rescuefont.py: the PSF2 font it makes from a small BDF
(positions, doubled and centred glyphs, the Unicode table, the notice), the
characters and glyphs that stop it, and that phone-rescue's Chinese
catalogs fit a console font and are all the recipe passes it.

    python3 -m unittest tools/rescuefont_test.py
"""
import contextlib
import glob
import importlib.util
import io
import json
import os
import re
import struct
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
LOCALE = os.path.join(ROOT, "cmd", "phone-rescue", "locale")
RECIPE = os.path.join(ROOT, "yocto", "meta-phone", "recipes-phone", "phone-rescue-font")
_spec = importlib.util.spec_from_file_location("rescuefont", os.path.join(HERE, "rescuefont.py"))
rf = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(rf)

COPYRIGHT = 'Copyright (C) 1998-2026 Roman Czyborra, Paul Hardy, et al. License: SIL Open Font License version 1.1 and GPLv2+.'


def glyph(cp, rows, width=16, box=None):
    digits = width // 4
    lines = [f"STARTCHAR U+{cp:04X}", f"ENCODING {cp}", f"DWIDTH {width} 0",
             f"BBX {box or f'{width} 16 0 -2'}", "BITMAP"]
    lines += [f"{r:0{digits}X}" for r in rows]
    return "\n".join(lines + ["ENDCHAR"])


def bdf(extra=(), copyright=COPYRIGHT):
    """A BDF with ASCII (8 dots wide, each row its code), U+4E00 (Unifont's:
    one stroke in row 7), U+FF0C, U+FFFD, and the extra glyphs."""
    chars = [glyph(c, [c] * 16, 8) for c in range(0x20, 0x7F)]
    chars.append(glyph(0x4E00, [0] * 7 + [0xFFFE] + [0] * 8))
    chars.append(glyph(0xFF0C, [0] * 12 + [0x0180, 0x0100, 0x0200, 0]))
    chars.append(glyph(0xFFFD, [0xFFFF] * 16))
    chars += extra
    props = [f'COPYRIGHT "{copyright}"'] if copyright else []
    props.append('FONT_VERSION "18.0.02"')
    return "\n".join(["STARTFONT 2.1", f"STARTPROPERTIES {len(props)}", *props, "ENDPROPERTIES",
                      f"CHARS {len(chars)}", *chars, "ENDFONT"]) + "\n"


def parse(font):
    magic, version, head, flags, n, size, h, w = struct.unpack_from("<8I", font)
    cells = [font[head + i * size:head + (i + 1) * size] for i in range(n)]
    entries = font[head + n * size:].split(b"\xff")[:n]
    return (magic, flags, n, size, h, w), cells, [e.decode() for e in entries]


def row(cellbytes, y):
    return int.from_bytes(cellbytes[4 * y:4 * y + 4], "big")


class Font(unittest.TestCase):
    def setUp(self):
        self.d = tempfile.mkdtemp()

    def run_tool(self, text, catalog, *flags):
        src = os.path.join(self.d, "font.bdf")
        with open(src, "w", encoding="utf-8") as f:
            f.write(text)
        cat = os.path.join(self.d, "zh-Hans.json")
        with open(cat, "w", encoding="utf-8") as f:
            json.dump(catalog, f, ensure_ascii=False)
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            rc = rf.main([*flags, src, os.path.join(self.d, "zh.psf"), cat])
        return rc, err.getvalue()

    def font(self):
        with open(os.path.join(self.d, "zh.psf"), "rb") as f:
            return f.read()

    def test_positions_cells_and_table(self):
        rc, err = self.run_tool(bdf(), {"One.": "\u4e00\uff0c"})
        self.assertEqual(rc, 0, err)
        head, cells, entries = parse(self.font())
        self.assertEqual(head, (rf.PSF2_MAGIC, 1, 131, 128, 32, 32))
        # ASCII at its own code, the controls and DEL blank and unmapped.
        self.assertEqual(entries[0x41], "A")
        self.assertEqual(entries[0x20], " ")
        for i in list(range(0x20)) + [0x7F]:
            self.assertEqual(entries[i], "")
            self.assertEqual(cells[i], bytes(128))
        # Then the rest by code point, U+FFFD always.
        self.assertEqual(entries[128:], ["\u4e00", "\uff0c", "\ufffd"])
        # An 8-dot glyph doubled and centred: 0x41 = 01000001, 8 blank dots each side.
        self.assertEqual(row(cells[0x41], 0), 0x00300300)
        self.assertEqual(row(cells[0x41], 0), row(cells[0x41], 1))
        # A 16-dot glyph doubled to fill its cell: row 7 is rows 14 and 15.
        self.assertEqual([y for y in range(32) if row(cells[128], y)], [14, 15])
        self.assertEqual(row(cells[128], 14), 0xFFFFFFFC)

    def test_a_character_without_a_glyph_stops_it(self):
        rc, err = self.run_tool(bdf(), {"Two": "\u4e8c"})
        self.assertEqual(rc, 1)
        self.assertIn("U+4E8C has no glyph in the font", err)
        self.assertFalse(os.path.exists(os.path.join(self.d, "zh.psf")))

    def test_characters_without_a_cell_stop_it(self):
        rc, err = self.run_tool(bdf(), {"a": "e\u0301", "b": "\u200b", "c": "\u4e00\ufe0f", "d": "x\ny"})
        self.assertEqual(rc, 1)
        for want in ("U+0301 takes no cell of its own (Mn)", "U+200B takes no cell of its own (Cf)",
                     "U+FE0F takes no cell of its own (Mn)", "U+000A is a control"):
            self.assertIn(want, err)

    def test_beyond_the_vts_codes_stops_it(self):
        rc, err = self.run_tool(bdf(), {"smile": "\U0001F600"})
        self.assertEqual(rc, 1)
        self.assertIn("U+1F600 lies beyond the 16-bit codes the VT maps", err)

    def test_more_than_a_console_font_stops_it(self):
        han = [0x4E00 + 1 + i for i in range(384)]
        rc, err = self.run_tool(bdf([glyph(c, [c & 0xFFFF] * 16) for c in han]),
                                {"many": "".join(chr(c) for c in han)})
        self.assertEqual(rc, 1)
        self.assertIn("513 glyphs: a console font holds 512", err)

    def test_a_glyph_unlike_unifonts_stops_it(self):
        rc, err = self.run_tool(bdf([glyph(0x4E8C, [1] * 14, box="16 14 0 0")]), {"Two": "\u4e8c"})
        self.assertEqual(rc, 1)
        self.assertIn("U+4E8C: a 16x14 glyph at 0 0", err)

    def test_the_notice(self):
        notice = os.path.join(self.d, "NOTICE")
        rc, err = self.run_tool(bdf(), {"One.": "\u4e00"}, "--notice", notice)
        self.assertEqual(rc, 0, err)
        with open(notice, encoding="utf-8") as f:
            text = f.read()
        self.assertIn("130 glyphs of GNU Unifont 18.0.02, doubled to 32x32", text)
        self.assertIn(COPYRIGHT, text)
        self.assertIn("SIL Open Font License 1.1, in OFL-1.1.txt", text)
        rc, err = self.run_tool(bdf(copyright=None), {"One.": "\u4e00"}, "--notice", notice)
        self.assertEqual(rc, 1)
        self.assertIn("no COPYRIGHT", err)

    def test_wrong_files(self):
        with contextlib.redirect_stderr(io.StringIO()):
            self.assertEqual(rf.main([os.path.join(self.d, "none.bdf"), os.path.join(self.d, "o.psf"), "x.json"]), 2)
        bad = os.path.join(self.d, "bad.json")
        with open(bad, "w") as f:
            f.write('{"a": 1}')
        src = os.path.join(self.d, "font.bdf")
        with open(src, "w") as f:
            f.write(bdf())
        with contextlib.redirect_stderr(io.StringIO()):
            self.assertEqual(rf.main([src, os.path.join(self.d, "o.psf"), bad]), 2)


class EveryCharacter(dict):
    """A font with a glyph for every code point."""

    def __contains__(self, cp):
        return True


class Catalogs(unittest.TestCase):
    def test_the_chinese_catalogs_fit_a_console_font(self):
        cats = sorted(glob.glob(os.path.join(LOCALE, "zh-*.json")))
        self.assertTrue(cats)
        order = rf.layout(EveryCharacter(), rf.characters(cats))
        self.assertLessEqual(len(order), rf.MAX_GLYPHS)

    def test_the_recipe_passes_every_chinese_catalog(self):
        with open(glob.glob(os.path.join(RECIPE, "phone-rescue-font_*.bb"))[0], encoding="utf-8") as f:
            recipe = f.read()
        fetched = set(re.findall(r"file://locale/(zh-[A-Za-z]+\.json)", recipe))
        passed = set(re.findall(r"\$\{RESCUE_LOCALE\}/(zh-[A-Za-z]+\.json)", recipe))
        have = {os.path.basename(p) for p in glob.glob(os.path.join(LOCALE, "zh-*.json"))}
        self.assertEqual(fetched, have)
        self.assertEqual(passed, have)


if __name__ == "__main__":
    unittest.main()
