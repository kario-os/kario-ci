#!/usr/bin/env python3
"""Test yocto/qemu-gui-drive.py's waiting for a slow renderer's screen to
settle (PHONE_GUI_WAIT above 1) on a made-up console and screendumps, on a
clock of its own: frames of half a minute (softpipe under TCG); a still
screen, a blinking cursor and a clock left out in its box settle after four
frames, changes push that on, a clock not left out runs into the cap, a
screen that changes all over waits ten frames; PHONE_GUI_WAIT 1 waits the
given time. The status bar's rows change all along and never count.

On that clock too, its power button pressed again and again (power_key)
through a made-up monitor of the virt machine's button (QEMU's 100 ms on
the line, a press taken while it is up only making it longer): on time,
the bursts' presses go 150 ms apart and the report says when; with a
burst's first press taken 120 ms late by the monitor, or the drive
waking 120 ms late after it, the guest still sees every press, each sent
150 ms after the one before at least, and the report names the press
that waited or went late. Before, the presses were timed from the
burst's start and the next one went while the line was still up: the
guest saw 9 of 10 and 4 of 5. After the presses, OK must change the
screen below the status bar, standby's clock left out, within ANSWER
seconds: a menu 7 s late is answered, a screen where only standby's clock
moved is not; before, the drive looked once, 4 s after OK, at the whole
screen below the status bar, and said the opposite of both.

Also its reading of the console: the shell's and the renderer's lines as
gui-console relays them (the image's console-file, phone.gui-console,
which its generator turns on), with kernel lines printed inside
PHONE-GUI-READY, a PHONE-GUI-INPUT line, a power key line and a
PHONE_PAINT_STEPS line, are read whole and the mended ones named
(PHONE-GUI-CONSOLE); a line damaged otherwise or missing is named and
fails the run; an older image's plain lines are read as they are.

And its touch checks: a Back swiped from an edge passes only when the
Shell's log (relayed by gui-console) says the renderer followed it and it
went through once; the Shell's own swipe (the old GPU path's), a drag let
go back, or nothing said fails it. A page held mid-drag is found moved as
far as it was, either way, past the shadow at its edge, with the page
under it dimmed; one that did not move is not.

And a GPU boot's start: the ready's features and the renderer's gpu:
line (a shadowed name made reading them an error), and which buffers
that line says it draws into against what the boot asks for (its own, or
with PHONE_PAINT_GPU_POOL=0 a GBM surface's); a boot drawing into its own
buffers as asked whose renderer the Shell ended on the GPU path is seen
giving the GPU up all the same. Its transition steps are asked for only
where the keys part ran. An unknown PHONE_GUI_PARTS stops the drive
before it waits for the boot.

    qemu-gui-drive-test.py
"""
import os
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
DRIVE = os.path.join(HERE, "qemu-gui-drive.py")
FW = os.path.join(HERE, "meta-phone", "recipes-phone", "phone-fw", "files")
W, H = 8, 48
BOX = (2, 36, 6, 44)
# What phone-display's shell and renderer said (the journal's messages,
# as gui-console takes them), from a run on 2026-11-25.
SAID = [
    b"PHONE-GUI-READY bar-t9 phone-paint 0.1.0 \xc2\xb7 Apache-2.0 [kms keys images patch anim layout power mouse pointer phase rate touch shm sandboxed landlock seccomp]",
    b"PHONE-GUI-INPUT mouse added QEMU QEMU USB Tablet",
    b"PHONE-GUI-INPUT touchscreen added QEMU Virtio MultiTouch",
    b'{"draw":[147.14849853515625],"flips":[1,0],"gap":[],"present":[59.19776153564453],"transition":[]}',
    b"phone-paint: power key down",
    b"phone-paint: power key up: short press (99 ms)",
    b"phone-shell: power key: from the renderer: short press (held 99 ms)",
    b"phone-shell: screen off (power key)",
    b"phone-shell: power key: short press (held 99 ms): screen off (the panel on; not asked to turn it off yet: the backlight has not faded out)",
    b"PHONE-GUI-INPUT mouse added QEMU QEMU USB Mouse",
    b'{"draw":[5.43993616104126],"flips":[2,1],"gap":[],"present":[52.496177673339844],"transition":[3.1,2.9]}',
    b"phone-paint: motion: 2 draws (p50 5.4 ms, p95 147.1 ms); so far: 2 draws, 2 transition steps, 2 page flips, 1 completed",
]
POWER = [l.decode() for l in SAID if b"power key" in l or b"screen off" in l]
BOOT = [b"[    0.000000] Booting Linux on physical CPU 0x0000000000 [0x000f0510]",
        b"\x1b[0;32m  OK  \x1b[0m] Started \x1b[0;1;39mphone-gui-console.service\x1b[0m."]
USB = b"[  412.118203] usb 1-1: new full-speed USB device number 3 using xhci-hcd"


class Clock:
    def __init__(self):
        self.now = 1000.0

    def time(self):
        return self.now

    def sleep(self, s):
        self.now += s


class Display:
    """The monitor: screendump writes the picture fn gives for the time
    since start, (outside BOX, inside it), the status bar's rows the time."""

    def __init__(self, clock):
        self.clock, self.start, self.fn = clock, clock.now, lambda t: (0, 0)

    def cmd(self, line):
        parts = line.split()
        if parts[0] == "screendump":
            outside, inside = self.fn(self.clock.now - self.start)
            px = bytearray([outside % 256] * (W * H * 3))
            px[:W * 32 * 3] = bytes([int(self.clock.now) % 256]) * (W * 32 * 3)
            x0, y0, x1, y1 = BOX
            for y in range(y0, y1):
                px[(y * W + x0) * 3:(y * W + x1) * 3] = bytes([inside % 256]) * ((x1 - x0) * 3)
            with open(parts[1], "wb") as f:
                f.write(b"P6\n%d %d\n255\n" % (W, H) + bytes(px))
        return b"(qemu) "


class Late(Clock):
    """The clock, its next sleep ending late seconds late (a busy host)."""

    def __init__(self):
        super().__init__()
        self.late = 0

    def monotonic(self):
        return self.now

    def sleep(self, s):
        self.now += s + self.late
        self.late = 0


class Button(Display):
    """The monitor of the virt machine's power button too: QEMU takes
    system_powerdown 2 ms after it was sent, press k of burst b
    late[(b, k)] seconds after (a burst: presses less than a second apart,
    burst 0 the hold), and answers then; from then on the line is up for
    100 ms, and a press taken meanwhile only makes it longer (QEMU's
    gpio-key). wake[(b, k)]: the drive's sleep after that press ends that
    much late."""

    def __init__(self, clock, late, wake):
        super().__init__(clock)
        self.late, self.wake = late, wake
        # Each burst's presses as sent, and as the guest saw them: [up, down].
        self.sent, self.seen = [], []

    def cmd(self, line):
        if line != "system_powerdown":
            return super().cmd(line)
        if not self.sent or self.clock.now - self.sent[-1][-1] >= 1:
            self.sent.append([])
            self.seen.append([])
        b, k = len(self.sent) - 1, len(self.sent[-1])
        self.sent[-1].append(self.clock.now)
        self.clock.now += self.late.get((b, k), 0.002)
        self.clock.late = self.wake.get((b, k), 0)
        now, seen = self.clock.now, self.seen[-1]
        if seen and now < seen[-1][1]:
            seen[-1][1] = now + 0.1
        else:
            seen.append([now, now + 0.1])
        return b"(qemu) "


def load(tmp):
    """The drive script's functions, before it waits for the boot."""
    log = os.path.join(tmp, "console.log")
    with open(log, "w") as f:
        f.write('[   40.1] phone-paint: {"draw":[3.1],"flips":[9,9],"gap":[],"present":[29000.0],"transition":[]}\n')
        f.write('[   70.2] phone-paint: {"draw":[2.0],"flips":[10,10],"gap":[],"present":[29998.0],"transition":[]}\n')
    with open(DRIVE, encoding="utf-8") as f:
        src = f.read()
    head = src[:src.index('if not wait_for("PHONE-GUI-READY"')]
    argv, sys.argv = sys.argv, ["qemu-gui-drive.py", log, os.path.join(tmp, "monitor"), tmp]
    os.environ["PHONE_GUI_WAIT"] = "10"
    g = {"__name__": "qemu_gui_drive", "__file__": DRIVE}
    try:
        exec(compile(head, DRIVE, "exec"), g)
    finally:
        sys.argv = argv
    clock = Clock()
    g["time"], g["m"] = clock, Display(clock)
    return g


def relayed(tmp, said):
    """said as gui-console prints it: console-file's lines of a file
    growing as they come, no end."""
    path = os.path.join(tmp, "said")
    with open(path, "wb") as f:
        f.write(b"".join(l + b"\n" for l in said))
    p = subprocess.run(["sh", os.path.join(FW, "console-file"), "gui-8c0f0b5e.log", path, "1"], capture_output=True, check=True)
    return p.stdout.split(b"\n")[:-1]


def splice(lines, which, at):
    """lines with a kernel line printed at byte at of line which, its rest
    on the line after it."""
    out = list(lines)
    out[which:which + 1] = [out[which][:at] + USB, out[which][at:]]
    return out


def reading(g, tmp, failures):
    """The drive reading consoles."""
    log = g["log"] = os.path.join(tmp, "relay.log")
    out = os.path.join(tmp, "drive.txt")

    def say(line):
        with open(out, "a") as f:
            f.write(line + "\n")
    g["say"] = say

    def read(what, lines, report, says=(), said=SAID):
        with open(log, "wb") as f:
            f.write(b"".join(l + b"\r\n" for l in lines))
        if os.path.exists(out):
            os.remove(out)
        got = {
            "ready": g["wait_for"]("PHONE-GUI-READY", 5),
            "mice": g["count"]("PHONE-GUI-INPUT mouse added"),
            "touchscreen": g["wait_for"]("PHONE-GUI-INPUT touchscreen added", 5),
            "power": g["power_lines"](),
            "bursts": len(g["bursts"]()),
            "flips": g["flips"](),
            "sums": g["motion_sums"](),
            "report": g["console_report"](),
        }
        want = {
            "ready": SAID[0] in said, "mice": sum(l.startswith(b"PHONE-GUI-INPUT mouse added") for l in said),
            "touchscreen": SAID[2] in said, "power": [p for p in POWER if p.encode() in said],
            "bursts": sum(l.startswith(b'{"draw"') for l in said), "flips": (2, 1) if SAID[10] in said else (1, 0),
            "sums": "2 draws, 2 transition steps, 2 page flips, 1 completed", "report": report,
        }
        for k in want:
            if got[k] != want[k]:
                failures.append(f"console, {what}: {k}: {got[k]!r}, not {want[k]!r}")
        with open(out) as f:
            told = f.read()
        for s in says:
            if s not in told:
                failures.append(f"console, {what}: the report does not say {s!r}:\n{told}")

    relay = BOOT + relayed(tmp, SAID)
    read("relayed", relay, True, ["PHONE-GUI-CONSOLE: gui-8c0f0b5e.log: 12 lines, 0 mended, 0 wrong"])
    cut = relay
    for n, at in ((1, 12), (2, 20), (9, 30), (11, 25)):
        i = next(i for i, l in enumerate(cut) if l.startswith(b"PHONE-FILE gui-8c0f0b5e.log %d " % n))
        cut = splice(cut, i, cut[i].index(SAID[n - 1][:12]) + at)
    read("kernel lines inside the ready, a mouse, a power key and a steps line (the old drive missed them)", cut, True,
         ["12 lines, 4 mended, 0 wrong", "gui-8c0f0b5e.log line 1 mended, 1 kernel line taken out of it: [  412.118203] usb 1-1"])
    bad = [l.replace(b"short press (held 99 ms): screen", b"short press (held 98 ms): screen") for l in relay]
    read("a power key line damaged otherwise", bad, False, ["gui-8c0f0b5e.log line 9 damaged"], SAID[:8] + SAID[9:])
    gone = [l for l in relay if not l.startswith(b"PHONE-FILE gui-8c0f0b5e.log 10 ")]
    read("a line missing", gone, False, ["gui-8c0f0b5e.log: line 10 missing"], SAID[:9] + SAID[10:])
    old = BOOT + [l if l.startswith(b"{") else b"[  360.349428] phone-shell[446]: " + l for l in SAID]
    read("an older image's plain lines", old, True, ["PHONE-GUI-CONSOLE: no gui-console file"])


def started_buffers(g, tmp, failures):
    """A GPU boot's start (gpu_started, on_buffers)."""
    g["log"] = os.path.join(tmp, "started.log")
    told = []
    g["say"] = told.append
    ready = SAID[0].replace(b" seccomp]", b" seccomp gpu]")
    caps = b", buffer age yes, fences no, native fence fds no, dmabuf import no, external textures no"
    own = b"phone-paint: gpu: composing with softpipe; own buffers yes" + caps
    why = b"an EGLImage of a GBM buffer: EGL_BAD_ALLOC (0x3003)"
    for what, said, pool, on, ok, says in (
        ("its own", [ready, own], True, True, True, "PHONE-GUI-GPU: drawing into buffers of its own"),
        ("a surface's, its own asked for", [ready, b"phone-paint: gpu: composing with softpipe; own buffers no (" + why + b")" + caps],
         True, True, False, "PHONE-GUI-GPU: NOT drawing into buffers of its own: " + why.decode()),
        ("a surface's, asked for", [ready, b"phone-paint: gpu: composing with softpipe; own buffers no (PHONE_PAINT_GPU_POOL=0)" + caps],
         False, True, True, "PHONE-GUI-GPU: through a GBM surface (PHONE_PAINT_GPU_POOL=0)"),
        ("its own, a surface's asked for", [ready, own], False, True, False, "PHONE-GUI-GPU: NOT through a GBM surface"),
        ("not said", [ready, b"phone-paint: gpu: composing with softpipe"], True, True, False,
         "PHONE-GUI-GPU: does not say which buffers it draws into (gpu: composing with softpipe)"),
        ("on the CPU", [SAID[0], b"phone-paint: gpu: no libEGL.so.1; drawing on the CPU"], True, False, False,
         "PHONE-GUI-GPU: does not say which buffers it draws into (gpu: no libEGL.so.1; drawing on the CPU)"),
    ):
        with open(g["log"], "wb") as f:
            f.write(b"".join(l + b"\r\n" for l in BOOT + relayed(tmp, said)))
        told.clear()
        g["POOL"] = pool
        try:
            got_on, line = g["gpu_started"]()
            got_ok = g["on_buffers"](line)
        except Exception as e:
            failures.append(f"a GPU boot, {what}: {e!r}")
            continue
        if (got_on, got_ok, told) != (on, ok, [says]):
            failures.append(f"a GPU boot, {what}: on the GPU {got_on}, as asked {got_ok}, said {told}; not {on}, {ok}, {[says]}")


PAGE = "com.phone.messages/list"
# The Shell's log on two Backs dragged from an edge (shell/drag.go), the
# first one's before the check.
EARLIER = [f"shell.log: shell: 12:00:00.100000 touch: the renderer follows the finger: back drag 1 on {PAGE}",
           f"shell.log: shell: 12:00:01.300000 touch: back drag 1 went through on {PAGE}: esc"]
FOLLOWS = f"shell.log: shell: 12:00:09.100000 touch: the renderer follows the finger: back drag 2 on {PAGE}"
WENT = f"shell.log: shell: 12:00:10.400000 touch: back drag 2 went through on {PAGE}: esc"
CANCELLED = f"shell.log: shell: 12:00:10.400000 touch: back drag 2 on {PAGE} went back where it was: nothing"
DARK = f"shell.log: shell: 12:00:10.400000 touch: back drag 2 went through on {PAGE} with the screen dark: nothing"
# The Shell's own swipe (shell/touch.go): the 6T's every Back (report 017).
OWN = "shell.log: shell: 12:00:09.900000 touch: swipe +96 \u00d7 +5 px in 412 ms from the body: Back"


def touches(g, tmp, failures):
    """The drive's checks of a Back swiped from an edge, on the Shell's
    lines as gui-console relays them."""
    g["log"] = os.path.join(tmp, "touch.log")
    told = lambda l: l[l.index("touch: "):]

    def check(what, lines, want_ok, want_say):
        with open(g["log"], "wb") as f:
            f.write(b"".join(l + b"\r\n" for l in BOOT + relayed(tmp, [l.encode() for l in lines])))
        got = g["back_dragged"](set(EARLIER), 30)
        if got != (want_ok, want_say):
            failures.append(f"touch, {what}: {got!r}, not {(want_ok, want_say)!r}")

    check("followed", EARLIER + [FOLLOWS, WENT], True, f"followed: back drag 2 on {PAGE} went through once: esc")
    check("the Shell's own swipe (the old GPU path)", EARLIER + [OWN], False, f"NOT followed: the Shell's own swipe ({told(OWN)})")
    check("let go back", EARLIER + [FOLLOWS, CANCELLED], False,
          f"followed (back drag 2 on {PAGE}) but went through 0 times ({told(FOLLOWS)}; {told(CANCELLED)})")
    check("gone through with the screen dark", EARLIER + [FOLLOWS, DARK], False,
          f"followed (back drag 2 on {PAGE}) but went through 0 times ({told(FOLLOWS)}; {told(DARK)})")
    check("nothing said", EARLIER, False, "NOT followed: 0 back drags of the renderer's, the Shell said nothing of it")
    check("gone through, its start not heard", EARLIER + [WENT], False, f"NOT followed: 0 back drags of the renderer's ({told(WENT)})")

    # A page 64 px wide moved 20 px with the finger over the page under
    # it, dimmed as phone-paint dims it (motion.rs: 184/256), a shadow
    # at its edge; every fifth row all one colour.
    w, h = 64, 40
    before = bytearray(w * h * 3)
    under = bytearray(w * h * 3)
    for y in range(h):
        for x in range(w):
            v = 20 if y % 5 == 0 else (x * 7 + y * 13) % 200 + 30
            before[(y * w + x) * 3:(y * w + x + 1) * 3] = bytes([v, v // 2, 255 - v])
            under[(y * w + x) * 3:(y * w + x + 1) * 3] = bytes([100 + x % 50, 120, 140])

    def dragged(s):
        held = bytearray(under[i] * 184 >> 8 for i in range(len(under)))
        for y in range(h):
            for x in range(w):
                if 0 <= x - s < w:
                    v = before[(y * w + x - s) * 3:(y * w + x - s + 1) * 3]
                    edge = x - s >= w - 4 if s < 0 else x - s < 4
                    held[(y * w + x) * 3:(y * w + x + 1) * 3] = bytes(c // 2 for c in v) if edge else v
        return bytes(held)

    for s in (-20, 20):
        moved, rows, of, lit = g["dragged_page"](bytes(before), dragged(s), bytes(under), w)
        ok, said = g["held_report"]("held", moved, rows, of, lit)
        if (moved, rows, of) != (s, 10, 10) or not 0.68 < lit < 0.74 or not ok or "(dimmed)" not in said:
            failures.append(f"a page held {s:+d} px: found {moved:+d} px in {rows} of {of} rows, the page under at {lit}: {said}")
    moved, rows, of, lit = g["dragged_page"](bytes(before), bytes(before), bytes(under), w)
    ok, said = g["held_report"]("held", moved, rows, of, lit)
    if ok or said != "held: the page did NOT move with the finger (0 of 0 rows that changed moved +0 px)":
        failures.append(f"a page that did not move: {ok}, {said}")


def started_gave_up(g, tmp, failures):
    """The drive telling a GPU boot drawing into buffers of its own from its
    ready's features and its gpu: line, as gui-console relays them, and one
    whose renderer the Shell ended on the GPU path (its watchdog), the Shell
    drawing on the CPU from then on while the renderer says nothing of it
    (shell/gpuguard.go): its buffers as asked do not hide that."""
    g["log"] = os.path.join(tmp, "gpu.log")
    g["POOL"], g["say"] = True, lambda line: None
    ready = SAID[0].replace(b" seccomp]", b" seccomp gpu]")
    gpu = "gpu: composing with softpipe; own buffers yes, buffer age yes, fences no, native fence fds no, dmabuf import no, external textures no"
    ended = "renderer: the renderer died on the GPU path (signal: killed); the renderers from now on draw on the CPU"

    def boot(lines):
        with open(g["log"], "wb") as f:
            f.write(b"".join(l + b"\r\n" for l in BOOT + relayed(tmp, [ready, b"phone-paint: " + gpu.encode()] + lines)))
        try:
            on = g["gpu_started"]()
            return on, g["on_buffers"](on[1]), g["gave_up"]()
        except Exception as e:
            return repr(e)

    for what, lines, want in (("kept on", [], []),
                              ("given up by the Shell", [b"shell.log: shell: 16:35:09.223512 " + ended.encode()], [ended])):
        got = boot(lines)
        if got != ((True, gpu), True, want):
            failures.append(f"a GPU boot {what}: {got!r}, not {((True, gpu), True, want)!r}")


def slides(g, failures):
    """A GPU boot's transition steps: some asked for where the keys part
    ran, none without it."""
    for parts, slid, want in ((g["ALL_PARTS"], 0, False), (g["ALL_PARTS"], 9, True), (["push", "touch"], 0, True)):
        g["PARTS"] = parts
        if g["slid_enough"](slid) != want:
            failures.append(f"{slid} transition steps with the parts {' '.join(parts)}: {'enough' if not want else 'not enough'}")
    g["PARTS"] = g["ALL_PARTS"]


def parts(failures):
    """An unknown part of PHONE_GUI_PARTS stops the drive at once."""
    with tempfile.TemporaryDirectory() as tmp:
        r = subprocess.run([sys.executable, DRIVE, os.path.join(tmp, "console.log"), os.path.join(tmp, "monitor"), tmp],
                           env=dict(os.environ, PHONE_GUI_PARTS="touch taps"), capture_output=True, text=True, timeout=30)
        if r.returncode != 1 or "PHONE_GUI_PARTS: no part taps (keys, push, input, touch, power)" not in r.stderr:
            failures.append(f"PHONE_GUI_PARTS=touch taps: exit {r.returncode}, {r.stderr.strip()!r}")


def generator(failures):
    """phone-gui-console-generator with and without phone.gui-console."""
    cmdline = "root=/dev/vda rw console=ttyAMA0 phone.gui=1 phone.gui-console systemd.setenv=PHONE_PAINT_STEPS=/dev/console"
    with open(os.path.join(FW, "gui-console")) as f:
        steps = next(l.split("=", 1)[1].strip() for l in f if l.startswith("steps="))
    for line, on in ((cmdline, True), (cmdline.replace(" phone.gui-console", ""), False)):
        with tempfile.TemporaryDirectory() as tmp:
            out = [os.path.join(tmp, d) for d in ("normal", "early", "late")]
            r = subprocess.run(["sh", os.path.join(FW, "phone-gui-console-generator")] + out,
                               env=dict(os.environ, SYSTEMD_PROC_CMDLINE=line), capture_output=True, text=True)
            found = sorted(os.path.relpath(os.path.join(root, f), tmp) for root, _, fs in os.walk(tmp) for f in fs)
            want = ["normal/multi-user.target.wants/phone-gui-console.service", "normal/phone-display.service.d/gui-console.conf"] if on else []
            if r.returncode != 0 or found != want:
                failures.append(f"generator {'with' if on else 'without'} phone.gui-console: exit {r.returncode}, wrote {found}, not {want}")
                continue
            if not on:
                continue
            link = os.readlink(os.path.join(tmp, want[0]))
            with open(os.path.join(tmp, want[1])) as f:
                conf = f.read().split("\n")
            if link != "/usr/lib/systemd/system/phone-gui-console.service" or f"Environment=PHONE_PAINT_STEPS={steps}" not in conf \
                    or "StandardOutput=journal" not in conf or "StandardError=journal" not in conf:
                failures.append(f"generator: {link}, {conf}")
    with open(os.path.join(HERE, "qemu-gui.sh")) as f:
        if "bootparams=\"phone.gui=1 phone.gui-console " not in f.read():
            failures.append("qemu-gui.sh does not boot with phone.gui-console")


def power(failures):
    """power_key's presses against Button: the hold one press, then 10, 5
    and 1 presses each seen by the guest, each sent 150 ms after the one
    before at least (on time: exactly), the report saying when they went
    and which press waited or went late."""
    first = lambda s: {(b, 0): s for b in (1, 2, 3)}
    for what, late, wake, said in (
        ("on time", {}, {}, ["power x10: sent at 0 150 300 450 600 750 900 1050 1200 1350 ms, the slowest answer 2 ms",
                             "power x5: sent at 0 150 300 450 600 ms, the slowest answer 2 ms",
                             "power x1: sent at 0 ms, the slowest answer 2 ms"]),
        ("a burst's first press taken 120 ms late", first(0.12), {},
         ["power x10: sent at 0 260 410 560 710 860 1010 1160 1310 1460 ms, the slowest answer 120 ms; "
          "press 2 waited 110 ms more: the monitor answered press 1 after 120 ms",
          "power x5: sent at 0 260 410 560 710 ms, the slowest answer 120 ms; press 2 waited 110 ms more: the monitor answered press 1 after 120 ms",
          "power x1: sent at 0 ms, the slowest answer 120 ms"]),
        ("the drive 120 ms late after a burst's first press", {}, first(0.12),
         ["power x10: sent at 0 270 420 570 720 870 1020 1170 1320 1470 ms, the slowest answer 2 ms; press 2 sent 120 ms late",
          "power x5: sent at 0 270 420 570 720 ms, the slowest answer 2 ms; press 2 sent 120 ms late",
          "power x1: sent at 0 ms, the slowest answer 2 ms"]),
    ):
        with tempfile.TemporaryDirectory() as tmp:
            g = load(tmp)
            clock = g["time"] = Late()
            button = g["m"] = Button(clock, late, wake)
            told = []
            g["say"] = told.append
            g["settle"] = lambda seconds, moving=(): clock.sleep(seconds)
            # The drive defines shot after its wait for the boot.
            g["shot"] = lambda name: b""
            g["power_key"]()
        sent = [len(s) for s in button.sent]
        seen = [len(s) for s in button.seen]
        if sent[1:] != [10, 5, 1] or seen != [1, 10, 5, 1]:
            failures.append(f"power, {what}: sent {sent}, the guest saw {seen}: not the hold as one and every press of 10, 5, 1")
        for n, at in zip((10, 5, 1), button.sent[1:]):
            gaps = [round((b - a) * 1000) for a, b in zip(at, at[1:])]
            if min(gaps, default=150) < 150 or (not late and not wake and gaps != [150] * (n - 1)):
                failures.append(f"power, {what}: {n} presses sent {gaps} ms apart")
        timing = [l for l in told if l.startswith("power x") and ": sent at " in l]
        if timing != said:
            failures.append(f"power, {what}: said {timing}, not {said}")


class Menu(Button):
    """The button's monitor, its screen showing the menu delay seconds
    after OK (None: never) until End, standby's clock in BOX ticking where
    clock is set."""

    def __init__(self, clock, delay, ticking):
        super().__init__(clock, {}, {})
        self.delay, self.opened = delay, None
        self.fn = lambda t: (2 if self.opened is not None and self.delay is not None and self.clock.now - self.opened >= self.delay else 1,
                             int(self.clock.now) if ticking else 0)

    def cmd(self, line):
        if line == "sendkey ret":
            self.opened = self.clock.now
        elif line == "sendkey f4":
            self.opened = None
        return super().cmd(line)


def answer(failures):
    """power_key's last step against Menu: the screen below the status bar,
    standby's clock left out, is screendumped every half second after OK
    until it differs, for ANSWER seconds, PHONE_GUI_WAIT (10 here) or not:
    the screen timeout does not wait for a slow renderer. A menu that takes
    7 s to come is answered (the old drive looked once, after 4 s: NOT
    answered), one at once too; a screen that never changes is not, nor one
    where only standby's clock moved (the old drive: answered)."""
    for what, delay, ticking, want in (
        ("the menu at once", 0, False, "PHONE-GUI-POWER: a key after them answered after 0.0 s"),
        ("the menu after 7 s", 7, False, "PHONE-GUI-POWER: a key after them answered after 7.0 s"),
        ("no menu", None, False, "PHONE-GUI-POWER: a key after them NOT answered in 20 s"),
        ("no menu, standby's clock moving", None, True, "PHONE-GUI-POWER: a key after them NOT answered in 20 s"),
    ):
        with tempfile.TemporaryDirectory() as tmp:
            g = load(tmp)
            clock = g["time"] = Late()
            g["m"] = Menu(clock, delay, ticking)
            g["STANDBY"] = BOX
            told = []
            g["say"] = told.append
            g["settle"] = lambda seconds, moving=(): clock.sleep(seconds)
            g["shot"] = lambda name: g["dump"](os.path.join(tmp, name + ".ppm"))[-(H - 32) * W * 3:]
            g["power_key"]()
            left = os.path.exists(os.path.join(tmp, "answer.tmp"))
        said = [l for l in told if l.startswith("PHONE-GUI-POWER: a key after them")]
        if said != [want]:
            failures.append(f"answer, {what}: said {said}, not {[want]}")
        if left:
            failures.append(f"answer, {what}: answer.tmp left behind")


def main():
    failures = []
    power(failures)
    answer(failures)
    with tempfile.TemporaryDirectory() as tmp:
        g = load(tmp)
        clock, display = g["time"], g["m"]

        def took(what, fn, want, seconds=6, moving=()):
            display.fn, display.start = fn, clock.now
            g["settle"](seconds, moving)
            got = clock.now - display.start
            if got != want:
                failures.append(f"{what}: settled after {got:.0f} s, not {want} s")

        if g["frame_time"](g["bursts"]()) != 30:
            failures.append(f"the frame: {g['frame_time'](g['bursts']())} s, not 30 s")
        # A frame of 30 s: four frames and 10 s quiet (130 s), a sample every 5 s;
        # the cap, 20 frames and ten minutes (1200 s).
        took("still", lambda t: (1, 1), 130)
        took("a blinking cursor", lambda t: (1 + int(t / 30) % 2, 1), 130)
        took("changing until 180 s", lambda t: (10 + min(int(t / 30), 6), 1), 315)
        took("one change at 100 s", lambda t: (1 if t < 100 else 2, 1), 235)
        took("a clock in its box", lambda t: (1, int(t)), 130, moving=BOX)
        took("a clock in its box, the rest changing until 180 s", lambda t: (10 + min(int(t / 30), 6), int(t)), 315, moving=BOX)
        took("a clock not left out", lambda t: (1, int(t)), 1200)
        took("changing all over", lambda t: (int(t), int(t)), 310, moving=None)
        g["WAIT"] = 1
        took("PHONE_GUI_WAIT 1", lambda t: (int(t), int(t)), 6)
        if os.path.exists(os.path.join(tmp, "settle.tmp")):
            failures.append("settle.tmp left behind")
        reading(g, tmp, failures)
        touches(g, tmp, failures)
        started_buffers(g, tmp, failures)
        started_gave_up(g, tmp, failures)
        slides(g, failures)
    generator(failures)
    parts(failures)
    for f in failures:
        print("FAIL:", f)
    print("qemu-gui-drive-test: " + ("ok" if not failures else f"{len(failures)} failed"))
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
