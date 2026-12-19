#!/usr/bin/env python3
"""Drive a phone.gui=1 QEMU boot through the human monitor: wait until the shell
reports PHONE-GUI-READY on the console, press keys on the emulated USB
keyboard (they reach the renderer through evdev), and screendump the
virtio-gpu scanout after each step (its report goes to <out-dir>/drive.txt
too); then keys that set things moving (the
focus gliding in grids, along candidates and down lists, pages pushed and
popped, a menu rising and sinking, the scan line running by itself);
then plug a USB mouse and keyboard in and out (PHONE-GUI-INPUT on the
console) and check the mouse's click and wheel change the screen. At the
end, what phone-paint's motion cost on the emulator's display, from its
PHONE_PAINT_TRACE lines (PHONE-GUI-MOTION; emulated, TCG), and how many
page flips it asked for.

With a QMP socket, a finger on the emulator's touchscreen too (QEMU's
virtio multitouch device, qemu_touch.py), read by the renderer as on a
phone: taps on the soft keys and a tile and swipes from the left and the
right edge change the screen (PHONE-GUI-TOUCH). Each edge swipe is Back
dragged: the renderer must follow it and the Shell go back once (the
Shell's log, shell.log, relayed by gui-console); a Back the Shell saw as
its own swipe fails the run (NOT followed). The one from the right edge
holds still half-way, screendumped: the page moved with the finger, the
page under it dimmed.

PHONE_GUI_PARTS: the parts that run, words of keys (STEPS and MOTION),
push, input (the mouse and the keyboard plugged in), touch and power;
all by default.

What the shell and the renderer say comes as one console file,
gui-<boot>.log, from gui-console (phone.gui-console on the kernel
command line, qemu-gui.sh): a kernel line landing inside one of its lines
is taken out (qemu-console.py), and one that cannot be mended, or a line
missing, is named at the end (PHONE-GUI-CONSOLE) and fails the run. An
image without gui-console printed them, and phone-paint its
PHONE_PAINT_STEPS lines, as plain lines, which are read as they are.

With PHONE_PAINT_GPU in PHONE_GUI_ENV (qemu-gui.sh) the renderer must
compose on the GPU (its feature gpu, PHONE-GUI-GPU), flip pages,
compose a transition's steps (where the keys part ran) and not give the
GPU up (neither it nor the Shell), drawing into buffers of its own all
along (with PHONE_PAINT_GPU_POOL=0 through a GBM surface;
42-gpu-rendering.md §4.8); with PHONE_PAINT_GPU_RENDER too, it must
render on that node and show the buffers on the display's card through
PRIME (42-gpu-rendering.md §4); with PHONE_PAINT_GPU_FAIL too, it must give
the GPU up mid-run and draw on the CPU from then on. PHONE_GUI_WAIT above
1: the renderer takes many seconds a frame (a software rasterizer under
TCG), so each screen waits until it has stopped changing for a few of its
frames (settle), at most that many times the usual time and ten minutes
more.

Usage: qemu-gui-drive.py <console-log> <monitor-socket> <out-dir> [<qmp-socket>]
"""
import atexit
import importlib.util
import json
import os
import re
import socket
import sys
import time

import qemu_touch

_spec = importlib.util.spec_from_file_location("qemu_console", os.path.join(os.path.dirname(os.path.abspath(__file__)), "qemu-console.py"))
console = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(console)

log, mon_path, out = sys.argv[1:4]
qmp = qemu_touch.QMP(sys.argv[4]) if len(sys.argv) > 4 else None
ENV = dict(kv.split("=", 1) for kv in os.environ.get("PHONE_GUI_ENV", "").split() if "=" in kv)
GPU = ENV.get("PHONE_PAINT_GPU") in ("1", "soft")
FAIL = GPU and bool(ENV.get("PHONE_PAINT_GPU_FAIL"))
POOL = GPU and ENV.get("PHONE_PAINT_GPU_POOL") != "0"
SPLIT = ENV.get("PHONE_PAINT_GPU_RENDER", "") if GPU else ""
WAIT = float(os.environ.get("PHONE_GUI_WAIT") or 1)
ALL_PARTS = ["keys", "push", "input", "touch", "power"]
PARTS = os.environ.get("PHONE_GUI_PARTS", "").split() or ALL_PARTS
if set(PARTS) - set(ALL_PARTS):
    sys.exit(f"PHONE_GUI_PARTS: no part {' '.join(sorted(set(PARTS) - set(ALL_PARTS)))} ({', '.join(ALL_PARTS)})")

STEPS = [
    ("01-idle", []),
    ("02-menu", ["ret"]),
    ("03-dialer", ["ret"]),
    ("04-options", ["tab"]),
    ("05-calc", ["esc", "f4", "ret", "7", "1", "2", "asterisk", "3", "0", "ret"]),
    ("06-sms", ["f4", "ret", "2"]),
    ("07-dial-from-idle", ["f4", "1", "0", "0", "8", "6", "ret"]),
]

# The main menu is phone, messages, contacts, chat, wallet, gallery,
# camera, music, browser, the Tools folder (calculator, clock, calendar),
# Apps, the store, cards, settings, three a row; on the 9-key form factor
# a digit opens tiles 1-9, * the tenth. Each starts from standby (the end
# key twice: the call 07 dialled ends first).
HOME = ["f4", "f4"]
MOTION = [
    ("11-menu-glide", HOME + ["ret", "right", "right", "down", "left", "down", "down", "down", "up", "up", "up", "up"]),
    ("12-calendar-glide", ["asterisk", "3", "right", "right", "down", "down", "left", "up"]),
    ("13-calc-glide", HOME + ["ret", "asterisk", "1", "right", "down", "right", "up", "left"]),
    ("14-settings-scroll", HOME + ["ret", "down", "down", "down", "down", "right", "ret"] + ["down"] * 10 + ["up", "up"]),
    ("15-options-rise", ["tab", "down", "esc", "esc"]),
    ("16-chat-candidates", HOME + ["ret", "4", "ret"] + ["down"] * 12 + ["9", "4", "6", "6", "4", "right", "right", "left", "down", "right", "right", "left"]),
    ("17-scan-line", HOME + ["ret", "5", "f2", "ret"]),
]
# The status bar's rows (its clock), left out when telling whether the
# screen still changes.
STATUS_ROWS = 32
# What changes by itself on a screendump's screen or follows the time of the
# run, also left out: a box (x0, y0, x1, y1) around a clock (standby's time
# and date, a call's time), the text on the camera's made-up picture, a
# demo message's time (the chat's, its start less twenty minutes) or a list
# flung by the finger (where it stops follows the finger's speed as the
# guest's clock had it, which a busy emulator bunches: 49 to 56 rows); None,
# all of it (the scan line). gui-compare.py takes them from the
# PHONE-GUI-VOLATILE lines.
STANDBY = (100, 110, 380, 250)
MOVING = {
    "01-idle": STANDBY,
    "05-calc": (16, 80, 336, 216),
    "07-dial-from-idle": (60, 150, 200, 192),
    "08-mouse-before": STANDBY,
    "15-options-rise": STANDBY,
    "16-chat-candidates": (140, 122, 262, 146),
    "17-scan-line": None,
    "20-touch-before": STANDBY,
    "22-touch-drag": (0, 76, 480, 600),
    "23-touch-title-back": STANDBY,
}


def say(line):
    """A line of the report, on stdout and in <out-dir>/drive.txt."""
    print(line, flush=True)
    with open(os.path.join(out, "drive.txt"), "a") as f:
        f.write(line + "\n")


# gui-console's file: the boot's id in its name.
RELAY = re.compile(r"gui-[0-9a-f]{8}\.log\Z")
# The journal's prefix on a plain line (an image without gui-console).
PREFIX = re.compile(rb"\[ *[0-9]+\.[0-9]{6}\] [^\s\[\]:]+\[[0-9]+\]: ")
# The rest of a line cut by a kernel line follows that line at once; the
# emulator lags behind on a busy machine.
SETTLE = 10
_heard = (None, None)


def hear():
    """The console so far, to its last whole line: (gui-console's lines,
    the other lines, what is wrong with gui-console's file, what was
    mended in it, its names)."""
    global _heard
    try:
        with open(log, "rb") as f:
            raw = f.read()
    except FileNotFoundError:
        raw = b""
    raw = raw[:raw.rfind(b"\n") + 1]
    if _heard[0] == raw:
        return _heard[1]
    lines = console.console_lines(raw)
    relayed, plain, wrong, mended, names = [], [], [], [], set()
    c = console.Console(log, wrong.append, False)
    for ev in console.read(lines):
        if ev[0] == "other":
            plain.append(ev[2])
        elif ev[0] == "damaged":
            if ev[2][0] is None or RELAY.match(ev[2][1]):
                c.damaged(ev[2], ev[1], lines[ev[1]])
            else:
                plain.append(lines[ev[1]])
        else:
            p, at, end, taken = ev
            if p[0] == "line" and RELAY.match(p[1]):
                c.line(p[1], p[2], p[4], at)
                relayed.append(p[4])
                names.add(p[1])
                if taken:
                    mended.append(f"line {at + 1}: {p[1]} line {p[2]} mended, {len(taken)} kernel line"
                                  f"{'s' if len(taken) > 1 else ''} taken out of it: {console.show(taken[0])}")
            else:
                plain.append(lines[at])
            plain.extend(taken)
    c.close()
    _heard = (raw, (relayed, plain, wrong, mended, sorted(names)))
    return _heard[1]


def said():
    """What the shell and the renderer said on the console so far, a line
    each: gui-console's lines, or, from an image without it, the plain
    lines, the journal's prefix taken off."""
    relayed, plain = hear()[:2]
    return [l.decode(errors="replace") for l in relayed] if relayed else \
        [PREFIX.split(l, 1)[-1].decode(errors="replace") for l in plain]


def console_report():
    """PHONE-GUI-CONSOLE: how the shell's and the renderer's lines came;
    False when one of gui-console's is damaged or missing."""
    if hear()[2]:
        time.sleep(SETTLE)
    relayed, _, wrong, mended, names = hear()
    if not relayed:
        say("PHONE-GUI-CONSOLE: no gui-console file (an image without it): the plain lines read as they are")
        return not wrong
    say(f"PHONE-GUI-CONSOLE: {' '.join(names)}: {len(relayed)} lines, {len(mended)} mended, {len(wrong)} wrong")
    for m in mended + wrong:
        say(f"PHONE-GUI-CONSOLE: {m}")
    return not wrong


def wait_for(text, timeout):
    end = time.time() + timeout
    while time.time() < end:
        if any(text in l for l in said()):
            return True
        time.sleep(1)
    return False


def count(text):
    return sum(l.count(text) for l in said())


def more(text, n, timeout):
    """Wait until text appears more than n times (devices there at boot
    report the same lines: the tablet is a mouse too)."""
    end = time.time() + timeout
    while time.time() < end:
        if count(text) > n:
            return True
        time.sleep(1)
    return False


class Monitor:
    def __init__(self, path):
        for _ in range(120):
            try:
                self.s = socket.socket(socket.AF_UNIX)
                self.s.connect(path)
                break
            except OSError:
                time.sleep(1)
        else:
            sys.exit("monitor socket did not appear")
        self.s.settimeout(5)
        self.read()

    def read(self):
        buf = b""
        try:
            while not buf.endswith(b"(qemu) "):
                chunk = self.s.recv(4096)
                if not chunk:
                    break
                buf += chunk
        except socket.timeout:
            pass
        return buf

    def cmd(self, line):
        self.s.sendall(line.encode() + b"\n")
        return self.read()


def motion_sums():
    """The last sums phone-paint printed (PHONE_PAINT_TRACE), or None."""
    sums = [l.split("so far: ", 1)[1].strip() for l in said() if "phone-paint:" in l and "so far: " in l]
    return sums[-1] if sums else None


def q(v, p):
    v = sorted(v)
    return v[round((len(v) - 1) * p)] if v else 0.0


def motion_kinds():
    """phone-paint's step times on the console (PHONE_PAINT_STEPS), a line
    a burst, summed by kind: a page or panel moving (transition steps),
    something easing (a glide, a scroll, a banner: more than one draw),
    and frames that set nothing moving."""
    kinds = {"transitions": [], "easing": [], "still frames": []}
    for b in bursts():
        kinds["transitions" if b.get("transition") else "easing" if len(b.get("draw", [])) > 1 else "still frames"].append(b)
    out = []
    for name, these in kinds.items():
        if not these:
            continue
        cat = lambda k: [x for b in these for x in b.get(k) or []]
        d, t, p, g = cat("draw"), cat("transition"), cat("present"), cat("gap")
        late = sum(1 for x in g if x > 25)
        out.append(f"{name}: {len(these)} bursts, {len(d)} draws (p50 {q(d, .5):.1f} ms, p95 {q(d, .95):.1f} ms), "
                   f"{len(t)} transition steps (p50 {q(t, .5):.1f} ms, p95 {q(t, .95):.1f} ms), "
                   f"handed over p50 {q(p, .5):.1f} ms, p95 {q(p, .95):.1f} ms, a frame every p50 {q(g, .5):.1f} ms, p95 {q(g, .95):.1f} ms, {late} gaps over 25 ms")
    return out


def renderer_lines(what):
    """phone-paint's lines on the console that say what."""
    return [l.split("phone-paint: ", 1)[1].strip() for l in said() if "phone-paint: " in l and what in l]


def slid_enough(slid):
    """Whether a GPU boot composed transition steps enough: some, where the
    keys part ran; without it none is asked for, as softpipe draws only the
    last of the frames that came while it drew and merges a lone push's
    slide away (0 steps with push and touch alone, 2026-12-12)."""
    return slid > 0 or "keys" not in PARTS


def gave_up():
    """The lines that say the GPU was given up: the renderer's own, or the
    Shell's, which starts its renderers on the CPU after one ended on the
    GPU path (shell/gpuguard.go: a crash, its watchdog)."""
    return renderer_lines("drawing on the CPU from now on") + [
        l[l.index("renderer: "):].strip() for l in said() if "the renderers from now on draw on the CPU" in l]


def gpu_started():
    """Whether the renderer composes on the GPU (its ready's features, as
    the shell's PHONE-GUI-READY line lists them), and what it said."""
    feats = None
    for _ in range(30):
        ready = [l for l in said() if "PHONE-GUI-READY" in l]
        feats = re.search(r"PHONE-GUI-READY [^\[]*\[([^\]]*)\]", ready[-1]) if ready else None
        if feats:
            break
        time.sleep(1)
    told = renderer_lines("gpu:")
    return bool(feats) and "gpu" in feats.group(1).split(), told[0] if told else "nothing"


def on_buffers(told):
    """PHONE-GUI-GPU: whether the renderer draws into buffers of its own,
    or with PHONE_PAINT_GPU_POOL=0 through a GBM surface, as its gpu: line
    (gpu_started's) says; False when not as asked."""
    m = re.search(r"own buffers (yes|no \((.*)\)), buffer age", told)
    if not m:
        say(f"PHONE-GUI-GPU: does not say which buffers it draws into ({told})")
        return False
    own, why = m.group(1) == "yes", m.group(2)
    if POOL:
        say("PHONE-GUI-GPU: drawing into buffers of its own" if own else f"PHONE-GUI-GPU: NOT drawing into buffers of its own: {why}")
        return own
    say("PHONE-GUI-GPU: NOT through a GBM surface" if own else f"PHONE-GUI-GPU: through a GBM surface ({why})")
    return not own


def bursts():
    """phone-paint's PHONE_PAINT_STEPS lines on the console so far."""
    out = []
    for l in said():
        at = l.find('{"draw"')
        if at >= 0:
            try:
                out.append(json.loads(l[at:]))
            except ValueError:
                pass
    return out


def dump(path):
    """The display screendumped to path: the file's bytes, b"" if none came."""
    m.cmd(f"screendump {path}")
    for _ in range(20):
        if os.path.exists(path) and os.path.getsize(path) > 0:
            break
        time.sleep(0.5)
    try:
        with open(path, "rb") as f:
            return f.read()
    except FileNotFoundError:
        return b""


def below_status(path, box):
    """A digest of the screen below the status bar without box, or None."""
    if os.path.exists(path):
        os.remove(path)
    data = dump(path)
    head = data.split(maxsplit=3)
    if len(head) < 4:
        return None
    w, h = int(head[1]), int(head[2])
    px = bytearray(data[-h * w * 3:])
    if box:
        x0, y0, x1, y1 = box
        for y in range(y0, y1):
            px[(y * w + x0) * 3:(y * w + x1) * 3] = bytes((x1 - x0) * 3)
    return hash(bytes(px[STATUS_ROWS * w * 3:]))


def settle(seconds, moving=()):
    """Gives the screen time to settle: `seconds`. With PHONE_GUI_WAIT above
    1 (a renderer that takes many seconds a frame and draws only the last
    of the frames that came meanwhile) until the screen
    below the status bar, but for the box that changes by itself (moving,
    MOVING's), has not changed, or only blinked between two pictures (a
    text cursor), for four of its frames; a screen that changes all over
    (moving None), ten of its frames. At most PHONE_GUI_WAIT times
    `seconds` or twenty of its frames, and ten minutes more."""
    if WAIT <= 1:
        time.sleep(seconds)
        return
    end = time.time() + seconds * WAIT + 600
    while not bursts() and time.time() < end:
        time.sleep(2)
    frame = frame_time(bursts())
    end = max(end, time.time() + 20 * frame + 600)
    if moving is None:
        time.sleep(max(0, min(10 * frame + 10, end - time.time())))
        return
    quiet, start, seen = max(seconds, 4 * frame + 10), time.time(), []
    tmp = os.path.join(out, "settle.tmp")
    while time.time() < end:
        now = time.time()
        seen.append((now, below_status(tmp, moving)))
        first = max((i for i, (t, _) in enumerate(seen) if t < now - quiet), default=0)
        window = [d for _, d in seen[first:]]
        runs = [d for i, d in enumerate(window) if i == 0 or d != window[i - 1]]
        if now - start >= quiet and (len(set(runs)) == 1 or (len(set(runs)) == 2 and len(runs) >= 3)):
            break
        time.sleep(5)
    if os.path.exists(tmp):
        os.remove(tmp)


def frame_time(bs):
    """The longest frame of the last few bursts (drawn, a transition step,
    handed to the panel), in seconds."""
    took = [max(b.get("draw") or [0]) + max(b.get("transition") or [0]) + max(b.get("present") or [0]) for b in bs[-5:]]
    return max(took, default=0) / 1000


def flips():
    """The panel's page flips so far, asked for and completed, from the
    last burst's line, or None."""
    got = [b["flips"] for b in bursts() if len(b.get("flips") or []) == 2]
    return tuple(got[-1]) if got else None


# The Shell logs each press as it arrives and again once handled; a press
# is counted by the second.
RECEIVED = "phone-shell: power key: from the renderer"
POWER_LINE = re.compile(r"phone-(shell|paint): (power key|screen (on|off)|panel)")


def power_lines():
    """The Shell's and the renderer's lines about the power key, the
    screen and the panel on the console so far (docs/45 §14.10)."""
    return [l[l.find("phone-"):].strip() for l in said() if POWER_LINE.search(l)]


def power_quiet(before, timeout=30):
    """The power lines after the first `before`, once no new one has come
    for three seconds (each press, screen and panel change says so)."""
    end, last, seen = time.time() + timeout * WAIT, time.time(), len(power_lines())
    while time.time() < end and time.time() - last < 3:
        time.sleep(0.5)
        if len(power_lines()) != seen:
            seen, last = len(power_lines()), time.time()
    return power_lines()[before:]


def screen_state(lines):
    """The Shell's last word on the screen and on the panel in lines: the
    renderer's answers, or what a press found the panel at (presses that
    never got to turn it leave no answer)."""
    screen = panel = None
    for l in lines:
        if m := re.match(r"phone-shell: screen (on|off)\b", l):
            screen = m.group(1)
        elif m := re.match(r"phone-shell: panel: (on|off)\b", l) or re.search(r"phone-shell: power key: .*\(the panel (on|off)\b", l):
            panel = m.group(1)
    return screen, panel


# system_powerdown's 100 ms on the line start at QEMU's turn after the
# monitor answered, and a press sent meanwhile only makes them longer: a
# press that follows another goes no sooner than this after the monitor
# answered that one, the pulse and a margin for a busy main loop (as
# qemu-buttons.py's bursts).
FALLEN = 0.14
# A press that went or waited this much past its gap is named.
LATE = 0.01


def power_presses(n, gap):
    """The power button pressed n times through the monitor, each gap
    seconds after the one before as sent and FALLEN after the monitor
    answered it, however late either came on a busy host; when each went,
    the slowest answer, and each press that waited for an answer or was
    sent late."""
    sent, notes, slowest, answered = [], [], 0, None
    for i in range(n):
        if sent:
            due = max(sent[-1] + gap, answered + FALLEN)
            time.sleep(max(0, due - time.monotonic()))
        t = time.monotonic()
        if sent:
            if due - sent[-1] - gap > LATE:
                notes.append(f"press {i + 1} waited {(due - sent[-1] - gap) * 1000:.0f} ms more: "
                             f"the monitor answered press {i} after {(answered - sent[-1]) * 1000:.0f} ms")
            if t - due > LATE:
                notes.append(f"press {i + 1} sent {(t - due) * 1000:.0f} ms late")
        m.cmd("system_powerdown")
        answered = time.monotonic()
        slowest = max(slowest, answered - t)
        sent.append(t)
    at = " ".join(f"{(s - sent[0]) * 1000:.0f}" for s in sent)
    return f"sent at {at} ms, the slowest answer {slowest * 1000:.0f} ms" + "".join(f"; {x}" for x in notes)


def power_key():
    """The power button held, then pressed again and again as the owner
    pressed the 6T's (docs/45 §14.10), through the monitor: system_powerdown
    holds the virt machine's gpio-keys line down for 100 ms, and again from
    each new command. Held 0.9 s: one long press, the power menu. Ten
    presses 150 ms apart, then five, then one: each a short press (the
    Shell saw every one, once), the screen and the panel on after the ten,
    off after the five, on after the last, no power menu; then the Shell
    answers a key: after OK the screen changes within ANSWER seconds."""
    good = True
    m.cmd("sendkey f4")
    settle(3, STANDBY)
    before = len(power_lines())
    t0 = time.monotonic()
    while time.monotonic() - t0 < 0.9:
        m.cmd("system_powerdown")
        time.sleep(0.05)
    lines = power_quiet(before)
    for l in lines:
        say(f"power held: {l}")
    presses = [l for l in lines if l.startswith("phone-shell: power key:") and not l.startswith(RECEIVED)]
    held = len(presses) == 1 and "long press" in presses[0] and "power menu" in presses[0]
    say(f"PHONE-GUI-POWER: held 0.9 s: {presses[0] if presses else 'no press reached the Shell'}")
    good = good and held
    m.cmd("sendkey esc")
    settle(3, STANDBY)
    for n, want in ((10, "on"), (5, "off"), (1, "on")):
        before = len(power_lines())
        say(f"power x{n}: {power_presses(n, 0.15)}")
        lines = power_quiet(before)
        for l in lines:
            say(f"power x{n}: {l}")
        presses = [l for l in lines if l.startswith("phone-shell: power key:") and not l.startswith(RECEIVED)]
        screen, panel = screen_state(power_lines())
        path = os.path.join(out, f"19-power-x{n}.ppm")
        data = dump(path)
        size = tuple(int(v) for v in data.split(maxsplit=3)[1:3]) if data else None
        right = len(presses) == n and not any("long press" in l for l in presses) and screen == want and panel == want
        say(f"PHONE-GUI-POWER: {n} presses 150 ms apart: {len(presses)} reached the Shell, "
            f"{sum('long press' in l for l in presses)} long; screen {screen}, panel {panel} (want {want}); "
            f"display {'x'.join(map(str, size)) if size else 'no screendump'}: {'ok' if right else 'WRONG'}")
        good = good and right
    m.cmd("sendkey f4")
    settle(3, STANDBY)
    shot("19-power-after")
    before = below_status(os.path.join(out, "answer.tmp"), STANDBY)
    m.cmd("sendkey ret")
    took = answered_in(before, ANSWER)
    settle(4)
    shot("19-power-key")
    m.cmd("sendkey f4")
    settle(3, STANDBY)
    say("PHONE-GUI-POWER: a key after them " + (f"answered after {took:.1f} s" if took is not None else f"NOT answered in {ANSWER} s"))
    return good and took is not None


# How long the screen may take to answer a key, in seconds, PHONE_GUI_WAIT
# or not: the Shell's screen timeout (30 s after the key) darkens the
# emulator's display, which would differ too.
ANSWER = 20


def answered_in(before, seconds):
    """The seconds until the screen below the status bar, standby's clock
    left out, differed from before (below_status's digest), screendumped
    every half second; None when it had not after seconds."""
    tmp = os.path.join(out, "answer.tmp")
    start = time.monotonic()
    try:
        while True:
            if below_status(tmp, STANDBY) != before:
                return time.monotonic() - start
            if time.monotonic() - start >= seconds:
                return None
            time.sleep(0.5)
    finally:
        if os.path.exists(tmp):
            os.remove(tmp)


# A Back swiped from an edge as the Shell logs it: the renderer took the
# finger, then the page went through (shell/drag.go), or the Shell saw
# the swipe itself (shell/touch.go), as every Back on the 6T's GPU path
# before phone-paint stepped drags there (report 017 §4.4).
FOLLOWED = re.compile(r"touch: the renderer follows the finger: back drag (\d+) on (\S+)$")
SWIPED = re.compile(r"touch: swipe .*: Back$")


def touch_lines():
    """The Shell's touch lines on the console so far, whole: each starts
    with its time, so no two are the same."""
    return [l.strip() for l in said() if "touch: " in l]


def back_dragged(seen, timeout):
    """What became of a Back swiped after the Shell's touch lines seen,
    once it went back or the swipe was its own, at most timeout seconds:
    (whether the renderer followed it and the Shell went back once, what
    to say of it)."""
    end = time.time() + timeout
    while True:
        new = [l[l.index("touch: "):] for l in touch_lines() if l not in seen]
        drags = [m.groups() for m in map(FOLLOWED.match, new) if m]
        went = [l for l in new for n, s in drags if l.startswith(f"touch: back drag {n} went through on {s}: ")]
        own = [l for l in new if SWIPED.match(l)]
        if went or own or time.time() >= end:
            break
        time.sleep(1)
    if own:
        return False, f"NOT followed: the Shell's own swipe ({own[0]})"
    if len(drags) != 1:
        return False, f"NOT followed: {len(drags)} back drags of the renderer's" + (f" ({'; '.join(new)})" if new else ", the Shell said nothing of it")
    n, s = drags[0]
    if len(went) != 1:
        return False, f"followed (back drag {n} on {s}) but went through {len(went)} times" + (f" ({'; '.join(new)})" if new else "")
    return True, f"followed: back drag {n} on {s} went through once: {went[0].rsplit(': ', 1)[1]}"


def dragged_page(before, held, after, w):
    """A page held still mid-drag (screendumps below the status bar, w
    pixels wide): how far it moved from where it was before (pixels, to
    the right positive; 0, nowhere), in how many of the rows that changed
    it shows moved that far, of how many, and how bright the page under
    it shows where the page uncovered it, a share of what after shows
    there. Every fourth row; a page's edges may cast a shadow, so the
    shifted rows are compared from MARGIN within them."""
    MARGIN = 16
    row = w * 3
    rows = [y for y in range(0, len(before) // row, 4) if before[y * row:(y + 1) * row] != held[y * row:(y + 1) * row]]
    best, most = 0, 0
    for s in range(2 * MARGIN + 1 - w, w - 2 * MARGIN):
        if s == 0:
            continue
        a0, a1 = max(0, s) + MARGIN, w + min(0, s) - MARGIN
        n = sum(held[y * row + a0 * 3:y * row + a1 * 3] == before[y * row + (a0 - s) * 3:y * row + (a1 - s) * 3] for y in rows)
        if n > most:
            best, most = s, n
    x0, x1 = (0, best) if best > 0 else (w + best, w)
    lit = lambda px: sum(sum(px[y * row + x0 * 3:y * row + x1 * 3]) for y in rows)
    return best, most, len(rows), lit(held) / lit(after) if best and lit(after) else None


def held_report(name, moved, rows, of, under):
    """What dragged_page found of the screendump name: (whether the page
    moved with the finger, what to say of it)."""
    if not moved or rows * 2 < of:
        return False, f"{name}: the page did NOT move with the finger ({rows} of {of} rows that changed moved {moved:+d} px)"
    dim = f"the page under it at {under:.0%} of its brightness ({'dimmed' if under < 0.9 else 'NOT dimmed'})" if under is not None else "the page under it black"
    return True, f"{name}: the page moved {moved:+d} px with the finger ({rows} of {of} rows that changed), {dim}"


def touch_screen():
    """A finger on the touchscreen through QMP, as a person's on a phone
    (points in ten-thousandths of the 480x640 screen): standby's middle
    soft key (OK) opens the main menu, a drag up there moves the focus a
    row down, a tap on its title goes back to standby; the menu again, a
    tap on its second tile opens Messages, a swipe from the left edge
    goes back to the menu; Messages again, and a finger from the right
    edge held still half-way, then lifted, goes back too. Each must change
    the screen; each edge swipe must be a Back the renderer followed
    (back_dragged), and held half-way the page must have moved with the
    finger (dragged_page). Messages, not the phone app: the dialer's
    number field has the focus, and Back from a field is the field's,
    no page to drag (shell/drag.go backPage)."""
    if qmp is None:
        say("PHONE-GUI-TOUCH: no QMP socket, not touched")
        return False
    if not wait_for("PHONE-GUI-INPUT touchscreen added", 30):
        say("PHONE-GUI-TOUCH: the renderer did not find the touchscreen")
        return False
    # A key first: a touch on a dark screen does nothing.
    m.cmd("sendkey f4")
    settle(3, MOVING["20-touch-before"])
    before, good, shots, seen, lift = shot("20-touch-before"), True, {}, set(), []
    for n, (name, kind, nums) in enumerate([
        ("21-touch-soft-ok", "tap", [5000, 9810]),
        ("22-touch-drag", "swipe", [5000, 6000, 5000, 5000, 400]),
        ("23-touch-title-back", "tap", [5000, 800]),
        ("24-touch-soft-ok", "tap", [5000, 9810]),
        ("25-touch-tile", "tap", [5000, 2200]),
        ("26-touch-edge-back", "swipe", [60, 5000, 4000, 5100, 400]),
        ("27-touch-tile", "tap", [5000, 2200]),
        ("28-touch-right-edge-held", "hold", [9940, 5000, 5000, 5100, 800]),
        ("29-touch-right-edge-back", "lift", []),
    ]):
        if kind == "lift":
            reports = lift
        else:
            seen = set(touch_lines())
            reports = qemu_touch.gesture("swipe" if kind == "hold" else kind, nums, n + 1)
        if kind == "hold":
            reports, lift = reports[:-1], reports[-1:]
        done = qemu_touch.play(qmp, reports)
        settle(4, MOVING.get(name, ()))
        after = shots[name] = shot(name)
        changed = done and after != before
        say(f"PHONE-GUI-TOUCH: {name}: {' '.join(map(str, [kind] + nums))}: {'changed the screen' if changed else 'did NOT change it' if done else 'QMP refused it'}")
        good, before = good and changed, after
        if "edge-back" in name:
            right, what = back_dragged(seen, 30 * WAIT)
            say(f"PHONE-GUI-TOUCH: {name}: {what}")
            good = good and right
        if kind == "lift":
            moved, what = held_report("28-touch-right-edge-held", *dragged_page(
                shots["27-touch-tile"], shots["28-touch-right-edge-held"], after, ppm_width("28-touch-right-edge-held")))
            say(f"PHONE-GUI-TOUCH: {what}")
            good = good and moved
    return good


def ppm_width(name):
    """The width of the screendump name."""
    with open(os.path.join(out, name + ".ppm"), "rb") as f:
        return int(f.read(64).split()[1])


if not wait_for("PHONE-GUI-READY", 900):
    console_report()
    sys.exit("PHONE-GUI-READY not seen on the console")
ok = True
for name, box in MOVING.items():
    say(f"PHONE-GUI-VOLATILE: {name}" + (":%d,%d-%d,%d" % box if box else ""))
if GPU:
    on, told = gpu_started()
    say(f"PHONE-GUI-GPU: {'composing on the GPU' if on else 'NOT on the GPU'} ({told})")
    ok = on
    if SPLIT:
        split = f" on {SPLIT} (" in told and "through PRIME" in told
        say(f"PHONE-GUI-GPU: {'rendering on ' + SPLIT + ', shown on the display through PRIME' if split else 'NOT rendering on ' + SPLIT}")
        ok = ok and split
    ok = on_buffers(told) and ok
m = Monitor(mon_path)
# qemu-gui.sh waits for QEMU: it must quit however this script ends.
atexit.register(m.cmd, "quit")
settle(8, STANDBY)
if "keys" in PARTS:
    for name, keys in STEPS + MOTION:
        for k in keys:
            m.cmd(f"sendkey {k}")
            time.sleep(1.5)
        settle(6, MOVING.get(name, ()))
        path = os.path.join(out, name + ".ppm")
        say(f"{name}: {'ok' if dump(path) else 'missing'} ({' '.join(keys) or 'boot'})")
    # The scan line ran by itself meanwhile; leave the viewfinder.
    m.cmd("sendkey esc")
    settle(3)
if "push" in PARTS:
    # A page pushed in, screendumped as fast as the monitor answers: each
    # picture a whole frame of the slide (a torn one would show two). A slow
    # renderer's slide has a step or two, each many seconds on the screen:
    # the screendumps spread over three of its frames.
    m.cmd("sendkey f4")
    settle(4, STANDBY)
    pause = 0.04 if WAIT <= 1 else (3 * frame_time(bursts()) + 10) / 30
    m.cmd("sendkey ret")
    t0 = time.time()
    for i in range(30):
        m.cmd(f"screendump {os.path.join(out, f'18-push-{i:02d}.ppm')}")
        time.sleep(pause)
    took = time.time() - t0
    settle(4)
    pictures = set()
    for i in range(30):
        try:
            with open(os.path.join(out, f"18-push-{i:02d}.ppm"), "rb") as f:
                pictures.add(hash(f.read()))
        except FileNotFoundError:
            pass
    say(f"push: 30 screendumps in {took:.1f} s, {len(pictures)} different pictures")


def shot(name):
    """The screen below the status bar, screendumped as name."""
    data = dump(os.path.join(out, name + ".ppm"))
    w, h = (int(v) for v in data.split(maxsplit=3)[1:3])
    return data[-(h - STATUS_ROWS) * w * 3:]


if "input" in PARTS:
    # A USB mouse and keyboard plugged in after start (the renderer's input
    # helper opens them): the wheel moves the focus and the left button is OK,
    # with no pointer; unplugged, both go away again.
    m.cmd("sendkey f4")
    settle(3, STANDBY)
    n = count("PHONE-GUI-INPUT mouse added")
    m.cmd("device_add usb-mouse,id=hotmouse")
    if not more("PHONE-GUI-INPUT mouse added", n, 30):
        say("hotplug: the renderer did not pick up the mouse")
        ok = False
    else:
        mice = m.cmd("info mice").decode(errors="replace")
        idx = [l.split("Mouse #")[1].split(":")[0] for l in mice.splitlines() if "Mouse #" in l and "QEMU USB Mouse" in l]
        if idx:
            m.cmd(f"mouse_set {idx[0]}")
        # A key first: the screen may have timed out while the mouse came up,
        # and a click on a dark screen only lights it.
        m.cmd("sendkey f4")
        settle(3, MOVING["08-mouse-before"])
        before = shot("08-mouse-before")
        m.cmd("mouse_button 1")
        time.sleep(0.3)
        m.cmd("mouse_button 0")
        settle(4)
        clicked = shot("09-mouse-click")
        # The wheel turned towards the user: down, off the menu's first item.
        m.cmd("mouse_move 0 0 -1")
        settle(4)
        wheeled = shot("10-mouse-wheel")
        say(f"mouse: click {'changed' if clicked != before else 'did nothing'}, wheel {'moved' if wheeled != clicked else 'did nothing'}")
        ok = ok and clicked != before and wheeled != clicked
        n = count("PHONE-GUI-INPUT mouse removed")
        m.cmd("device_del hotmouse")
        if not more("PHONE-GUI-INPUT mouse removed", n, 30):
            say("hotplug: the renderer did not see the mouse go")
            ok = False
    n, r = count("PHONE-GUI-INPUT keyboard added"), count("PHONE-GUI-INPUT keyboard removed")
    m.cmd("device_add usb-kbd,id=hotkbd")
    kbd = more("PHONE-GUI-INPUT keyboard added", n, 30)
    m.cmd("device_del hotkbd")
    kbd = kbd and more("PHONE-GUI-INPUT keyboard removed", r, 30)
    say(f"keyboard: {'plugged in and out' if kbd else 'not seen'}")
    ok = ok and kbd
if "touch" in PARTS:
    ok = touch_screen() and ok
if "power" in PARTS:
    ok = power_key() and ok
sums = motion_sums()
say(f"PHONE-GUI-MOTION: {sums or 'nothing timed (PHONE_PAINT_TRACE not set?)'}; the emulator's display (TCG), not a phone's")
for k in motion_kinds():
    say(f"PHONE-GUI-MOTION: {k}")
flipped = flips()
if flipped is None:
    summed = re.search(r"(\d+) page flips, (\d+) completed", sums or "")
    flipped = (int(summed.group(1)), int(summed.group(2))) if summed else None
say(f"PHONE-GUI-FLIPS: {'%d page flips, %d completed' % flipped if flipped else 'not reported'}")
if GPU and not FAIL:
    ok = ok and bool(flipped) and flipped[0] > 0
    slid = sum(len(b.get("transition") or []) for b in bursts())
    say(f"PHONE-GUI-GPU: {slid} transition steps composed" + ("" if "keys" in PARTS else " (none asked for without the keys part)"))
    ok = ok and slid_enough(slid)
    lost = gave_up()
    if lost:
        say(f"PHONE-GUI-GPU: gave up: {lost[0]}")
        ok = False
if FAIL:
    lost = gave_up()
    say(f"PHONE-GUI-GPU: {'fell back to the CPU: ' + lost[0] if lost else 'did NOT fall back to the CPU'}")
    ok = ok and bool(lost)
if POOL:
    left = renderer_lines("through a GBM surface from now on")
    if left:
        say(f"PHONE-GUI-GPU: left its own buffers: {left[0]}")
        ok = False
ok = console_report() and ok
sys.exit(0 if ok else 1)
