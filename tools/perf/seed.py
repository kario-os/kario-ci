#!/usr/bin/env python3
"""A heavy user's data in a simulated phone's state, for the perf runs
(tools/perf/host.sh --seed, 37-motion.md §9): contacts, conversations and
photos in the numbers a phone of a few years holds, so that the runs open
lists of that size. The same arguments give the same data.

  tools/perf/seed.py [--contacts N] [--threads N] [--long N] [--photos N]
                     [--examples DIR] OUT

OUT gets the files of a Shell's state directory (phone-shell --sim-dir's
state/): shell/contacts.json (N contacts, a tenth with a second number),
smsd/snapshot.json (conversations with a few messages each, the newest one
--long messages long, with the first contact) and media/ (index.json and
--photos photos, copies of the sample photos in DIR's photos/, made into
thumbnails by the Shell when a grid first shows them).
"""
import argparse
import json
import os
import random
import shutil
import struct
import sys

# Common surnames and given-name characters with their pinyin, as the
# contacts store spells names (space between syllables).
SURNAMES = [
    ("\u5f20", "zhang"), ("\u738b", "wang"), ("\u674e", "li"), ("\u8d75", "zhao"), ("\u5218", "liu"),
    ("\u9648", "chen"), ("\u6768", "yang"), ("\u9ec4", "huang"), ("\u5468", "zhou"), ("\u5434", "wu"),
    ("\u5f90", "xu"), ("\u5b59", "sun"), ("\u9a6c", "ma"), ("\u6731", "zhu"), ("\u80e1", "hu"),
    ("\u90ed", "guo"), ("\u4f55", "he"), ("\u6797", "lin"), ("\u9ad8", "gao"), ("\u7f57", "luo"),
]
GIVEN = [
    ("\u4f1f", "wei"), ("\u82b3", "fang"), ("\u5a1c", "na"), ("\u654f", "min"), ("\u9759", "jing"),
    ("\u4e3d", "li"), ("\u5f3a", "qiang"), ("\u78ca", "lei"), ("\u519b", "jun"), ("\u6d0b", "yang"),
    ("\u52c7", "yong"), ("\u8273", "yan"), ("\u6770", "jie"), ("\u6d9b", "tao"), ("\u660e", "ming"),
    ("\u8d85", "chao"), ("\u79c0", "xiu"), ("\u971e", "xia"), ("\u5e73", "ping"), ("\u521a", "gang"),
    ("\u534e", "hua"), ("\u6587", "wen"), ("\u5efa", "jian"), ("\u56fd", "guo"), ("\u7389", "yu"),
    ("\u5170", "lan"), ("\u7ea2", "hong"), ("\u6885", "mei"), ("\u9e4f", "peng"), ("\u98de", "fei"),
]
# Phrases a conversation is made of: Chinese ones (UCS-2 texts) and Latin
# ones, short and long.
PHRASES = [
    "\u4f60\u597d", "\u660e\u5929\u89c1", "\u5403\u996d\u4e86\u5417", "\u5f00\u4f1a\u4e86",
    "\u5230\u5bb6\u4e86", "OK", "On my way, ten minutes", "Call me when you are free",
    "The meeting moved to three o'clock, room 402, bring the printed slides please",
]
SERVICES = ["10086", "10010", "95588", "95555", "106900000001"]
START = 1735689600  # 2025-01-01, the oldest message
END = 1797724800  # 2026-12-20, the newest


def mobile(rng, seen):
    while True:
        n = rng.choice(["13", "15", "18"]) + "".join(rng.choice("0123456789") for _ in range(9))
        if n not in seen:
            seen.add(n)
            return n


def contacts(rng, n):
    seen, out = set(), []
    for i in range(n):
        s = rng.choice(SURNAMES)
        given = [rng.choice(GIVEN) for _ in range(rng.choice([1, 2, 2]))]
        name = s[0] + "".join(g[0] for g in given)
        pinyin = " ".join([s[1]] + [g[1] for g in given])
        nums = [{"number": mobile(rng, seen), "label": "mobile"}]
        if i % 10 == 9:
            nums.append({"number": mobile(rng, seen), "label": "work"})
        out.append({"id": "c%d" % (i + 1), "name": name, "number": nums[0]["number"], "numbers": nums, "pinyin": pinyin})
    return out


def messages(rng, people, threads, long):
    """Oldest first, as smsd keeps them; the long conversation is the
    newest, so it heads the list."""
    msgs = []
    peers = [p["number"] for p in people[1:threads]] + SERVICES
    for peer in peers[:max(threads - 1, 0)]:
        for _ in range(rng.randint(1, 12)):
            msgs.append((rng.randint(START, END - 86400), peer))
    if people and long > 0:
        step = (END - START) // long
        for k in range(long):
            msgs.append((END - (long - 1 - k) * step, people[0]["number"]))
    msgs.sort()
    out = []
    for i, (at, peer) in enumerate(msgs):
        out_dir = (i % 3 == 0) and peer not in SERVICES
        m = {"id": "s%d" % (i + 1), "peer": peer, "dir": "out" if out_dir else "in",
             "text": rng.choice(PHRASES), "at": at, "read": True}
        if out_dir:
            m["state"] = "sent"
        out.append(m)
    return out


def jpeg_size(raw):
    """The width and height in a JPEG's start of frame."""
    i = 2
    while i + 9 < len(raw):
        if raw[i] != 0xFF:
            i += 1
            continue
        marker, length = raw[i + 1], struct.unpack(">H", raw[i + 2:i + 4])[0]
        if marker in (0xC0, 0xC1, 0xC2):
            h, w = struct.unpack(">HH", raw[i + 5:i + 9])
            return w, h
        i += 2 + length
    raise ValueError("no start of frame")


def photos(examples, n, media):
    src = sorted(os.path.join(examples, "photos", f) for f in os.listdir(os.path.join(examples, "photos")) if f.endswith(".jpg"))
    if not src:
        raise SystemExit("seed: no sample photos in %s/photos" % examples)
    os.makedirs(os.path.join(media, "thumbs"), mode=0o700, exist_ok=True)
    items = []
    for i in range(n):
        path = src[i % len(src)]
        with open(path, "rb") as f:
            raw = f.read()
        w, h = jpeg_size(raw)
        pid = "p%d" % (i + 1)
        shutil.copyfile(path, os.path.join(media, pid + ".jpg"))
        items.append({"id": pid, "name": "IMG_%04d" % (i + 1), "w": w, "h": h, "at": END - (n - i) * 3600, "size": len(raw), "ext": "jpg"})
    write(os.path.join(media, "index.json"), items)
    # The samples are in: the Shell adds none of its own over these.
    with open(os.path.join(media, "samples"), "w") as f:
        f.write("2")


def write(path, data):
    os.makedirs(os.path.dirname(path), mode=0o700, exist_ok=True)
    with open(path, "w", encoding="utf-8") as f:
        json.dump(data, f, ensure_ascii=False)


def main(argv):
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--contacts", type=int, default=3000)
    ap.add_argument("--threads", type=int, default=300)
    ap.add_argument("--long", type=int, default=3000)
    ap.add_argument("--photos", type=int, default=500)
    ap.add_argument("--examples", default="")
    ap.add_argument("out")
    a = ap.parse_args(argv)
    rng = random.Random(37)
    people = contacts(rng, a.contacts)
    write(os.path.join(a.out, "shell", "contacts.json"), people)
    # Past the setup wizard, which a product's fresh state starts with
    # (19-core-apps.md §1.7): the sequence begins at standby.
    write(os.path.join(a.out, "shell", "setup.json"), {"done": True})
    msgs = messages(rng, people, a.threads, a.long)
    write(os.path.join(a.out, "smsd", "snapshot.json"),
          {"seq": 0, "messages": msgs, "alerts": [], "blocked": [], "seen": [], "notify": []})
    if a.photos > 0:
        if not a.examples:
            raise SystemExit("seed: --photos needs --examples (the tree's examples/, whose photos/ it copies)")
        photos(a.examples, a.photos, os.path.join(a.out, "media"))
    print("seed: %d contacts, %d messages in %d conversations (the newest %d long), %d photos in %s" % (
        len(people), len(msgs), len({m["peer"] for m in msgs}), a.long, a.photos, a.out))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
