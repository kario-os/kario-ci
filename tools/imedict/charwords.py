#!/usr/bin/env python3
"""Build ime/data/charwords.tsv from ime/data/zh.tsv.gz and the hand-checked
ime/data/charwords-extra.tsv: for each common character (GB 2312 level 1,
3755 characters) a word holding it, which the screen reader says after the
character so homophones can be told apart (shell/reader.go).

A character of charwords-extra.tsv takes the word given there (it may also
name a GB 2312 level-2 character): a word holding it; for a financial
numeral the word "capital" (CAPITAL: the reader says "U+58F9, capital's
U+58F9", as the words holding it sound like the plain numeral's); or - for
none (a character whose only words are persons' names). Any other takes a
word of the IME's own
list: the most frequent two-character word holding it, else the most
frequent longer one, among the words that read it as its most frequent
single-character entry does (U+957F read chang, not zhang) and, when there
are none, among all. Entries with the particles de and le (X de, X le:
phrases, not words) are left out. Derived from AOSP PinyinIME's list
(Apache-2.0, ime/data/NOTICE.PinyinIME) and Kario's own charwords-extra.tsv:
no other source. ime's TestCharWords checks the file by the same rules.

Usage: charwords.py [<zh.tsv.gz> [<charwords.tsv> [<charwords-extra.tsv>]]]   (defaults: ime/data/)
"""
import gzip
import os
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
src = sys.argv[1] if len(sys.argv) > 1 else os.path.join(ROOT, "ime/data/zh.tsv.gz")
out = sys.argv[2] if len(sys.argv) > 2 else os.path.join(ROOT, "ime/data/charwords.tsv")
extra_src = sys.argv[3] if len(sys.argv) > 3 else os.path.join(ROOT, "ime/data/charwords-extra.tsv")
PARTICLES = {("\u7684", "de"), ("\u4e86", "le")}
CAPITAL = "\u5927\u5199"


def gb2312_rows(first, last):
    cs = []
    for hi in range(first, last + 1):
        for lo in range(0xA1, 0xFF):
            try:
                cs.append(bytes([hi, lo]).decode("gb2312"))
            except UnicodeDecodeError:
                pass
    return cs


# Level 1 is rows 16-55 of GB 2312 (bytes B0-D7), in pinyin order; row 55
# stops at D7F9. Level 2 is rows 56-87 (D8-F7), by radical.
level1 = gb2312_rows(0xB0, 0xD7)
level2 = gb2312_rows(0xD8, 0xF7)
assert len(level1) == 3755 and len(level2) == 3008, (len(level1), len(level2))
common = set(level1)

extra = {}
with open(extra_src, encoding="utf-8") as f:
    for line in f:
        if line.startswith("#"):
            continue
        c, w = line.rstrip("\n").split("\t")
        assert (c in common or c in level2) and c not in extra, line
        assert w in ("-", CAPITAL) or (c in w and len(w) > 1), line
        extra[c] = w

with gzip.open(src, "rt", encoding="utf-8") as f:
    entries = [(w, pinyin.split()) for w, _, pinyin in (line.rstrip("\n").split("\t") for line in f)]

# zh.tsv.gz is sorted by frequency (build.py): a character's first
# single-character entry is its commonest reading, a word's first entry its
# reading (some words come again, read otherwise), and the first word seen
# of each kind wins. Kinds, best first: two characters with that reading,
# longer with it, two characters read otherwise, longer read otherwise.
reading = {}
for w, syls in entries:
    if len(w) == 1:
        reading.setdefault(w, syls[0])
best, seen = {}, set()
for w, syls in entries:
    if w in seen:
        continue
    seen.add(w)
    if len(w) < 2 or len(syls) != len(w) or PARTICLES & set(zip(w, syls)):
        continue
    for c, s in zip(w, syls):
        if c in common:
            kinds = best.setdefault(c, [None] * 4)
            kind = 2 * (s != reading.get(c)) + (len(w) > 2)
            if kinds[kind] is None:
                kinds[kind] = w

words = {}
for c in level1 + level2:
    if c in extra:
        if extra[c] != "-":
            words[c] = extra[c]
    elif c in best:
        words[c] = next(w for w in best[c] if w)

with open(out, "w", encoding="utf-8") as f:
    f.write("# For each common character (GB 2312 level 1, and a few level-2 surnames) a\n"
            "# word holding it, which the screen reader says after a single-character\n"
            "# candidate: the word of the hand-checked charwords-extra.tsv, else of\n"
            "# zh.tsv.gz the most frequent two-character word, else the most frequent\n"
            "# longer one, among the words reading the character as its commonest\n"
            "# single-character entry does if any; phrases with the particles de and le\n"
            "# left out. Built by tools/imedict/charwords.py; TestCharWords checks it by\n"
            "# the same rules.\n")
    for c in level1 + level2:
        if c in words:
            f.write(f"{c}\t{words[c]}\n")

missing = [c for c in level1 if c not in words]
other = [c for c in level1 if c not in extra and c in best and not (best[c][0] or best[c][1])]
print(f"charwords: {len(words)} words, {sum(w != '-' for w in extra.values())} of them from charwords-extra.tsv"
      f" ({len(set(extra) - common)} for level-2 characters); {len(other)} characters only in words"
      f" reading them otherwise; level-1 characters without a word ({len(missing)}): {' '.join(missing) or 'none'}")
