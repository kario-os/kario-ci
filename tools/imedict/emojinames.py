#!/usr/bin/env python3
"""Write ime/data/emoji-names.tsv: for each emoji of one code point the
Unicode CLDR short name (annotations, type tts) in English, Spanish,
Simplified and Traditional Chinese, which the screen reader says for it
(shell/readerwords.go).

Every file comes from the CLDR repository at one release tag (Unicode
License v3, ime/data/NOTICE.CLDR, a copy of the tag's LICENSE): the names
from common/annotations/{en,es,zh,zh_Hant}.xml, which characters are emoji
from the emoji-test.txt of the Unicode emoji release the tag goes with
(kept among its tools), the CLDR version from common/dtd/ldml.dtd. An emoji
is a line of emoji-test.txt fully qualified (or a component: the skin
tones) that is one code point, U+FE0F after it or not: no keycap, flag,
modifier or ZWJ sequence. It is written as emoji-test.txt writes it, so one
shown as text by default has U+FE0F after it. Names of the approved and
contributed levels are taken, as CLDR's own releases take them; an emoji
with no name in a language has an empty column. The header names the tag,
the versions and each file's sha256. Run it again after a CLDR release:

    tag=release-49
    for f in LICENSE common/dtd/ldml.dtd common/annotations/en.xml common/annotations/es.xml \\
        common/annotations/zh.xml common/annotations/zh_Hant.xml \\
        tools/cldr-code/src/main/resources/org/unicode/cldr/util/data/emoji/emoji-test.txt; do
        curl -fsSLO https://raw.githubusercontent.com/unicode-org/cldr/$tag/$f
    done
    python3 tools/imedict/emojinames.py . $tag > ime/data/emoji-names.tsv
    cp LICENSE ime/data/NOTICE.CLDR

ime's TestEmojiNames checks the file and its notice.
"""
import hashlib
import os
import re
import sys
import xml.etree.ElementTree as ET

# The columns after the emoji: the system's languages (i18n) and the
# annotation file of each.
LANGS = [("en", "en.xml"), ("es", "es.xml"), ("zh-Hans", "zh.xml"), ("zh-Hant", "zh_Hant.xml")]
TEST = "emoji-test.txt"
DTD = "ldml.dtd"
LICENSE = "LICENSE"
VS16 = 0xFE0F
TAKEN = {None, "approved", "contributed"}
# CLDR's mark for a value its parent locale gives.
INHERIT = "\u2191\u2191\u2191"


def emoji(path):
    """Each emoji of one code point, as emoji-test.txt writes it, by its code point."""
    out = {}
    with open(path, encoding="utf-8") as f:
        for line in f:
            m = re.match(r"^([0-9A-F ]+?)\s*;\s*(fully-qualified|component)\s*#", line)
            if not m:
                continue
            cps = [int(x, 16) for x in m.group(1).split()]
            base = [c for c in cps if c != VS16]
            if len(base) == 1 and cps[0] == base[0]:
                out[base[0]] = "".join(map(chr, cps))
    return out


def names(path):
    """The tts names of the annotation file, by the characters they name (U+FE0F left out)."""
    out = {}
    for a in ET.parse(path).getroot().iter("annotation"):
        text = " ".join((a.text or "").split())
        if a.get("type") != "tts" or a.get("draft") not in TAKEN or text in ("", INHERIT):
            continue
        out[a.get("cp").replace(chr(VS16), "")] = text
    return out


def sha256(path):
    with open(path, "rb") as f:
        return hashlib.sha256(f.read()).hexdigest()


def version(path, pattern):
    with open(path, encoding="utf-8") as f:
        m = re.search(pattern, f.read(), re.M)
    if not m:
        sys.exit(f"emojinames: no version in {path}")
    return m.group(1)


def main():
    if len(sys.argv) != 3 or not re.fullmatch(r"release-[0-9][0-9-]*", sys.argv[2]):
        sys.exit("usage: emojinames.py DIR TAG (DIR: the files at the CLDR release TAG, release-NN[-N])")
    d, tag = sys.argv[1], sys.argv[2]
    files = [LICENSE, DTD, TEST] + [f for _, f in LANGS]
    cldr = version(os.path.join(d, DTD), r'cldrVersion CDATA #FIXED "([^"]+)"')
    uni = version(os.path.join(d, TEST), r"^# Version: (\S+)")
    em = emoji(os.path.join(d, TEST))
    by_lang = [names(os.path.join(d, f)) for _, f in LANGS]
    rows, size, missing = [], [0] * len(LANGS), [0] * len(LANGS)
    for cp in sorted(em):
        cols = [n.get(chr(cp), "") for n in by_lang]
        if not any(cols):
            continue
        for i, c in enumerate(cols):
            size[i] += len(c.encode()) + 1
            missing[i] += not c
        rows.append("\t".join([em[cp]] + cols))
    print("# The Unicode CLDR short names (annotations, type tts) of the emoji of one")
    print("# code point, as Unicode's emoji-test.txt writes each (U+FE0F after one")
    print("# shown as text by default), in the languages of the columns; an emoji")
    print("# without a name in one has its column empty. The screen reader says them")
    print("# (shell/readerwords.go).")
    print(f"# CLDR {cldr} (unicode-org/cldr, tag {tag}), Unicode emoji {uni}.")
    print("# Unicode License v3: ime/data/NOTICE.CLDR, the tag's LICENSE.")
    for f in files:
        print(f"# sha256 {sha256(os.path.join(d, f))} {f}")
    print("# Written by tools/imedict/emojinames.py; do not edit.")
    print("# emoji\t" + "\t".join(lang for lang, _ in LANGS))
    print("\n".join(rows))
    for (lang, _), n, m in zip(LANGS, size, missing):
        print(f"emojinames: {lang}: {n} bytes of names, {m} of the {len(rows)} emoji without one", file=sys.stderr)
    print(f"emojinames: {len(em)} emoji of one code point in {TEST}, {len(em) - len(rows)} named in no language", file=sys.stderr)


if __name__ == "__main__":
    main()
