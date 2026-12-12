#!/usr/bin/env python3
"""An ALSA UCM configuration from an Android audio HAL's mixer paths
(24-sku-framework.md §8.10.4, 20-audio.md §10). On a vendor kernel the
sound card is still an ASoC card, but its routes are written in the audio
HAL's mixer paths file (Qualcomm's mixer_paths.xml). phone-audiod switches
UCM verbs and devices (20-audio.md §10), so a board says which of the
file's paths make each verb and device, and this writes the UCM files the
card's alsaucm reads.

    tools/ucm-from-mixer.py write <mixer_paths.xml> <board.toml> -o <dir>
    tools/ucm-from-mixer.py paths <mixer_paths.xml>

`write` puts <dir>/<board dir>/<card>.conf (the use cases and the
BootSequence) and one file per verb there; `paths` prints each path of the
file with the controls it sets, includes resolved, to write the board's
file from. The board's file:

    card = "kario-example"          # <card>.conf
    dir = "Kario/example"           # under ucm2/ (default: the card)
    [reset]                         # what the kernel sets at start, for
    "SLIM RX0 MUX" = "ZERO"         # controls the file's start leaves out
    [verb.HiFi]
    paths = ["deep-buffer-playback"]
    value = { TQ = "HiFi" }
    [verb.HiFi.device.Speaker]
    paths = ["speaker"]
    value = { PlaybackPCM = "hw:${CardId},0", PlaybackPriority = 100 }

The file is read as Android's audio_route library reads it: the controls
outside any path are the card's settings at start (audio_route sets them
first; here the BootSequence, which phone-audiod runs at its first start);
a `<path name>` inside a path adds that path's controls at that place, and
only a path defined before it (audio_route leaves out any other, so does
this, with a warning); a control set again in one path keeps its place and
takes the later value; `id` sets one element of a control.

A verb's EnableSequence sets its paths' controls, its DisableSequence puts
them back to their values at start (audio_route's reset), last first. A
device's EnableSequence sets its paths' controls, its DisableSequence puts
each back to what its verb sets, else to its value at start. A control that
two devices of one verb set is left out of both devices' DisableSequences
and put back by the verb's: phone-audiod enables the new device before it
disables the old one, so the old one's reset would undo the new one. A
step that would put back the value the control already has is left out.

A control's value at start is the file's setting, else the board's [reset],
else 0 where every value the paths give it is a number (with a warning);
without any of these it is an error.

Exit status: 0 written (warnings or not), 1 the file or the board is
wrong, 2 the arguments are.
"""
import argparse
import os
import re
import sys
import tomllib
import xml.etree.ElementTree as ET

# Verb and device names as phone-audiod's flags carry them (tools/sku.py's
# UCM_NAME: the drop-in quotes them in a systemd unit).
UCM_NAME = re.compile(r"[A-Za-z0-9][A-Za-z0-9 _.+-]*")
FILE_NAME = re.compile(r"[A-Za-z0-9][A-Za-z0-9_.+-]*")
VALUE_KEY = re.compile(r"[A-Za-z][A-Za-z0-9]*")
NUMBER = re.compile(r"-?\d+")
HEX = re.compile(r"0[xX][0-9a-fA-F]+")
BOARD_KEYS = {"card", "dir", "comment", "reset", "verb"}
VERB_KEYS = {"paths", "file", "comment", "value", "device"}
DEVICE_KEYS = {"paths", "comment", "value"}


class Bad(Exception):
    pass


class Val:
    """A control's value as a path sets it: the whole control (base),
    elements by id over it, or both."""

    def __init__(self, base=None, ids=None):
        self.base, self.ids = base, dict(ids or {})

    def put(self, value, idx):
        if idx is None:
            self.base, self.ids = value, {}
        else:
            self.ids[idx] = value

    def over(self, other):
        v = Val(self.base, self.ids)
        if other.base is not None:
            v.base, v.ids = other.base, {}
        v.ids.update(other.ids)
        return v

    def numbers(self):
        return all(NUMBER.fullmatch(x) for x in self.parts())

    def parts(self):
        return ([self.base] if self.base is not None else []) + list(self.ids.values())

    def __eq__(self, other):
        return isinstance(other, Val) and (self.base, self.ids) == (other.base, other.ids)

    def __repr__(self):
        return f"Val({self.base!r}, {self.ids!r})"


class Mixer:
    """A mixer paths file: the settings at start and each path's controls in
    order (ctl name -> Val), includes resolved."""

    def __init__(self, start, paths, warnings):
        self.start, self.paths, self.warnings = start, paths, warnings


def ctl_of(el, where):
    name, value = el.get("name"), el.get("value")
    if not name:
        raise Bad(f"{where}: a <ctl> without a name")
    if value is None:
        raise Bad(f"{where}: <ctl name={name!r}> without a value")
    if "'" in name or '"' in name or "\\" in name:
        raise Bad(f"{where}: control {name!r}: a quote or backslash cannot go into a UCM cset")
    if "'" in value or '"' in value or "\\" in value:
        raise Bad(f"{where}: control {name!r}: value {value!r} has a quote or backslash")
    idx = el.get("id")
    if idx is not None:
        if not idx.isdigit():
            raise Bad(f"{where}: control {name!r}: id {idx!r} is not an element number")
        idx = int(idx)
    return name, value.strip(), idx


def read_mixer(path):
    try:
        root = ET.parse(path).getroot()
    except (ET.ParseError, OSError) as e:
        raise Bad(f"{path}: {e}")
    if root.tag != "mixer":
        raise Bad(f"{path}: the root element is <{root.tag}>, not <mixer>")
    start, paths, warnings = {}, {}, []
    for el in root:
        if el.tag == "ctl":
            name, value, idx = ctl_of(el, path)
            start.setdefault(name, Val()).put(value, idx)
        elif el.tag == "path":
            pname = el.get("name")
            if not pname:
                raise Bad(f"{path}: a <path> without a name")
            if pname in paths:
                raise Bad(f"{path}: path {pname!r} is defined twice")
            route = {}
            for sub in el:
                where = f"{path}: path {pname!r}"
                if sub.tag == "ctl":
                    name, value, idx = ctl_of(sub, where)
                    route.setdefault(name, Val()).put(value, idx)
                elif sub.tag == "path":
                    ref = sub.get("name")
                    if ref not in paths:
                        warnings.append(f"{where} includes {ref!r}, which is not defined before it: "
                                        "left out, as audio_route does")
                        continue
                    for name, v in paths[ref].items():
                        route[name] = route[name].over(v) if name in route else Val(v.base, v.ids)
                else:
                    raise Bad(f"{where}: <{sub.tag}> is neither <ctl> nor <path>")
            paths[pname] = route
        else:
            raise Bad(f"{path}: <{el.tag}> is neither <ctl> nor <path>")
    return Mixer(start, paths, warnings)


def read_board(path):
    try:
        with open(path, "rb") as f:
            board = tomllib.load(f)
    except (tomllib.TOMLDecodeError, OSError) as e:
        raise Bad(f"{path}: {e}")
    for k in board:
        if k not in BOARD_KEYS:
            raise Bad(f"{path}: unknown key {k!r}")
    card = board.get("card")
    if not isinstance(card, str) or not FILE_NAME.fullmatch(card):
        raise Bad(f"{path}: card = {card!r} is not a file name")
    d = board.get("dir", card)
    if not isinstance(d, str) or not all(FILE_NAME.fullmatch(p) for p in d.split("/")):
        raise Bad(f"{path}: dir = {d!r} is not a directory under ucm2/ (names joined with /)")
    verbs = board.get("verb")
    if not isinstance(verbs, dict) or not verbs:
        raise Bad(f"{path}: no [verb.<name>]")
    files = {}
    for vname, verb in verbs.items():
        where = f"{path}: verb {vname!r}"
        check_section(where, vname, verb, VERB_KEYS)
        f = verb_file(vname, verb)
        if not isinstance(f, str) or not FILE_NAME.fullmatch(f) or f == card + ".conf":
            raise Bad(f"{where}: file = {f!r} is not a file name beside {card}.conf")
        if f in files:
            raise Bad(f"{where}: file {f!r} is verb {files[f]!r}'s too")
        files[f] = vname
        devices = verb.get("device", {})
        if not isinstance(devices, dict):
            raise Bad(f"{where}: device is a table of devices")
        for dname, dev in devices.items():
            check_section(f"{where} device {dname!r}", dname, dev, DEVICE_KEYS)
    reset = board.get("reset", {})
    if not isinstance(reset, dict):
        raise Bad(f"{path}: reset is a table of controls")
    for name, v in reset.items():
        if isinstance(v, bool) or not isinstance(v, (str, int, list)) or (
                isinstance(v, list) and not all(isinstance(x, (str, int)) and not isinstance(x, bool) for x in v)):
            raise Bad(f"{path}: reset {name!r} = {v!r} is not a value (a string, a number or a list of them)")
    return board


def check_section(where, name, sec, keys):
    if not UCM_NAME.fullmatch(name):
        raise Bad(f"{where}: not a UCM name phone-audiod can take")
    if not isinstance(sec, dict):
        raise Bad(f"{where}: is a table")
    for k in sec:
        if k not in keys:
            raise Bad(f"{where}: unknown key {k!r}")
    paths = sec.get("paths")
    if not isinstance(paths, list) or not all(isinstance(p, str) for p in paths):
        raise Bad(f"{where}: paths is a list of the mixer file's path names")
    if "comment" in sec and (not isinstance(sec["comment"], str) or '"' in sec["comment"] or "\\" in sec["comment"]):
        raise Bad(f"{where}: comment is a string without quotes or backslashes")
    for k, v in sec.get("value", {}).items():
        if not VALUE_KEY.fullmatch(k):
            raise Bad(f"{where}: value {k!r} is not a UCM value name")
        if isinstance(v, bool) or not isinstance(v, (str, int)):
            raise Bad(f"{where}: value {k} = {v!r} is neither a string nor a number")
        if isinstance(v, str) and ('"' in v or "\\" in v):
            raise Bad(f"{where}: value {k} = {v!r} has a quote or backslash")


def route_of(mixer, names, where):
    route = {}
    for n in names:
        if n not in mixer.paths:
            raise Bad(f"{where}: no path {n!r} in the mixer file")
        for name, v in mixer.paths[n].items():
            route[name] = route[name].over(v) if name in route else Val(v.base, v.ids)
    return route


def board_reset(v):
    if isinstance(v, list):
        return Val(None, {i: str(x) for i, x in enumerate(v)})
    return Val(str(v))


class Built:
    def __init__(self):
        self.files = {}
        self.warnings = []


def literal(value):
    """A value as cset takes it: numbers as they are, a list of hex bytes
    joined with commas, an enumerated item quoted when it has a space."""
    parts = value.split()
    if len(parts) > 1 and all(HEX.fullmatch(p) or NUMBER.fullmatch(p) for p in parts):
        return ",".join(parts)
    if " " in value or "," in value:
        return f"'{value}'"
    return value


def element(v, i, at_start):
    for x in (v.ids.get(i), v.base, at_start.ids.get(i), at_start.base):
        if x is not None:
            return x
    return "0"


def cset(name, v, at_start):
    """The cset line setting control name to v; elements v leaves out come
    from the control's value at start."""
    if v.ids:
        text = ",".join(literal(element(v, i, at_start)) for i in range(max(v.ids) + 1))
    else:
        text = literal(v.base)
    return f"cset \"name='{name}' {text}\""


def verb_file(name, verb):
    return verb.get("file", name.replace(" ", "") + ".conf")


def build(mixer, board, sources):
    out = Built()
    out.warnings += mixer.warnings
    verbs = board["verb"]
    routes = {}
    for vname, verb in verbs.items():
        where = f"verb {vname!r}"
        devices = {d: route_of(mixer, dev["paths"], f"{where} device {d!r}") for d, dev in verb.get("device", {}).items()}
        routes[vname] = (route_of(mixer, verb["paths"], where), devices)

    reset = {k: board_reset(v) for k, v in board.get("reset", {}).items()}
    for name in reset:
        if name in mixer.start:
            raise Bad(f"board: reset {name!r}: the mixer file sets it at start already")
    used = {}
    for vroute, devices in routes.values():
        for route in (vroute, *devices.values()):
            for name, v in route.items():
                used.setdefault(name, []).append(v)
    at_start, missing = {}, []
    for name, vals in used.items():
        if name in mixer.start:
            at_start[name] = mixer.start[name]
        elif name in reset:
            at_start[name] = reset[name]
        elif all(v.numbers() for v in vals):
            at_start[name] = Val("0")
            out.warnings.append(f"control {name!r} has no value at start (neither the file's nor the board's "
                                "[reset]): put back to 0")
        else:
            missing.append(name)
    if missing:
        raise Bad("no value at start for " + ", ".join(repr(n) for n in missing) +
                  ": give each in the board's [reset] (what the kernel sets it to)")
    for name, vals in used.items():
        if any(v.ids for v in vals):
            out.warnings.append(f"control {name!r} is set by element (id): written up to the highest element "
                                "named, ALSA sets any element after it to 0")

    card, d = board["card"], board.get("dir", board["card"])
    head = f"# Written by tools/ucm-from-mixer.py from {sources[0]} and {sources[1]}: change those and write it again.\n"
    lines = [head, "Syntax 3\n"]
    for vname, verb in verbs.items():
        f = verb_file(vname, verb)
        lines += [f'\nSectionUseCase."{vname}" {{\n', f'\tFile "/{d}/{f}"\n',
                  f'\tComment "{verb.get("comment", vname)}"\n', "}\n"]
    if mixer.start:
        lines.append("\nBootSequence [\n")
        lines += [f"\t{cset(name, v, v)}\n" for name, v in mixer.start.items()]
        lines.append("]\n")
    out.files[f"{d}/{card}.conf"] = "".join(lines)

    for vname, verb in verbs.items():
        vroute, devices = routes[vname]
        seen = {}
        for droute in devices.values():
            for name in droute:
                seen[name] = seen.get(name, 0) + 1
        shared = [n for n in seen if seen[n] > 1]
        for n in shared:
            vals = [droute[n] for droute in devices.values() if n in droute]
            if any(v != vals[0] for v in vals):
                names = [dn for dn, droute in devices.items() if n in droute]
                out.warnings.append(f"verb {vname!r}: devices {', '.join(names)} set control {n!r} differently: "
                                    "the one enabled last wins")
        lines = [head, "\nSectionVerb {\n"]
        lines += seq("EnableSequence", [cset(n, v, at_start[n]) for n, v in vroute.items()])
        back = [n for n in vroute if vroute[n] != at_start[n]] + [n for n in shared if n not in vroute]
        lines += seq("DisableSequence", [cset(n, at_start[n], at_start[n]) for n in reversed(back)])
        lines += values(verb)
        lines.append("}\n")
        for dname, dev in verb.get("device", {}).items():
            droute = devices[dname]
            undo = []
            for n in reversed(droute):
                to = vroute.get(n, at_start[n])
                if n not in shared and to != droute[n]:
                    undo.append(cset(n, to, at_start[n]))
            lines += [f'\nSectionDevice."{dname}" {{\n', f'\tComment "{dev.get("comment", dname)}"\n']
            lines += seq("EnableSequence", [cset(n, v, at_start[n]) for n, v in droute.items()])
            lines += seq("DisableSequence", undo)
            lines += values(dev)
            lines.append("}\n")
        out.files[f"{d}/{verb_file(vname, verb)}"] = "".join(lines)
    return out


def seq(name, items):
    if not items:
        return []
    return [f"\n\t{name} [\n"] + [f"\t\t{i}\n" for i in items] + ["\t]\n"]


def values(sec):
    v = sec.get("value", {})
    if not v:
        return []
    return ["\n\tValue {\n"] + [f'\t\t{k} {x}\n' if isinstance(x, int) else f'\t\t{k} "{x}"\n'
                                for k, x in v.items()] + ["\t}\n"]


def main(argv):
    ap = argparse.ArgumentParser(prog="ucm-from-mixer.py", description="An ALSA UCM configuration from an "
                                 "Android audio HAL's mixer paths file.")
    sub = ap.add_subparsers(dest="cmd", required=True)
    w = sub.add_parser("write", help="write the UCM files")
    w.add_argument("mixer")
    w.add_argument("board")
    w.add_argument("-o", "--out", required=True, help="the ucm2 directory to write under")
    p = sub.add_parser("paths", help="print each path's controls, includes resolved")
    p.add_argument("mixer")
    args = ap.parse_args(argv)
    try:
        mixer = read_mixer(args.mixer)
        if args.cmd == "paths":
            for w_ in mixer.warnings:
                print(f"ucm-from-mixer: warning: {w_}", file=sys.stderr)
            for name, route in mixer.paths.items():
                print(name)
                for c, v in route.items():
                    print(f"\t{cset(c, v, mixer.start.get(c, Val('0')))}")
            return 0
        board = read_board(args.board)
        built = build(mixer, board, (os.path.basename(args.mixer), os.path.basename(args.board)))
    except Bad as e:
        print(f"ucm-from-mixer: {e}", file=sys.stderr)
        return 1
    for w_ in built.warnings:
        print(f"ucm-from-mixer: warning: {w_}", file=sys.stderr)
    for rel, text in built.files.items():
        dest = os.path.join(args.out, rel)
        os.makedirs(os.path.dirname(dest), exist_ok=True)
        with open(dest, "w", encoding="utf-8") as f:
            f.write(text)
        print(dest)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
