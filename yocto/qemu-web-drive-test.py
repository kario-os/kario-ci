#!/usr/bin/env python3
"""Test yocto/qemu-web-drive.py (make yocto-web-test's drive) on a made-up
machine, on a clock of its own: gui-console's file (the image's
console-file) with the Shell's and the web view's lines after "shell.log: "
and "webview.log: ", a kernel line cut into one of them, and a monitor whose
screendumps show what the test gives and which says, as the keys come, what
the Shell and phone-webview would have said.

- The console: the relayed lines read whole (the kernel line taken out of
  the one it cut, and kept among the kernel's), webview.log's alone.
- A page counts as shown only with enough of its colour (a near colour
  does not count), and not before its load finished; one never drawn
  fails at the page's time with what the screen had.
- The crash run passes with three crashes, the Shell's line with the
  page's message (webview/locale's zh-Hans) and a screen without the page;
  it fails without the Shell's line, and with the page on the screen.
- qemu-web.sh boots with phone.gui-console, names the debug runs' words,
  and gui-console relays both logs and writes cores only to the disk named.
- qemu-web.sh's selftest run selects the chat part's cases up to its last
  require-webview one and no other, each by the shortest start of its name
  no other case's has (metacharacters escaped); with runqemu's and
  qemu-selftest.sh's words the kernel keeps all of its command line, at the
  script's limit too, and an expression over the limit stops the run. Its
  summary lists the runner's case and failure lines, not the heartbeat's
  quotes of them.
- The guest's processor: gui-console prints the Features words of a 6T's
  /proc/cpuinfo once, and that line passes the drive's check; one with
  asimddp (QEMU's models with the dot product), one without a word of the
  board's, one in another order and none at all fail it, the failure with
  the guest's and the board's lines. Every run starts from the check.
- gpu-dmabuf: gui-console's web-fds line on a made-up /proc counts
  phone-webview's and the web processes' descriptors and DMA-BUFs (both
  kinds of link) with their bytes, the Shell's and phone-paint's DMA-BUFs
  alone (phone-paint by either name, "renderer" as the Shell starts it),
  and no other process; qemu-web.sh boots it with handover-copy, a
  word the Shell hands phone-webview; its virgl skips, saying why, a QEMU
  without virgl's device or egl-headless and one whose GL does not start,
  and otherwise gives the device last on the bus with egl-headless and the
  native Mesa's paths. A screendump read back is the one written; one a
  channel 1 apart from the cpu run's passes, another colour fails, as does
  one with no cpu run or no screendump of it. The frame lines pass with
  every burst composed on the GPU (frames by DMA-BUF) on the start line's
  node and handed over, one after input, and fail with one on the CPU, one
  on another node, one copied or partly copied, none after input, 4 buffers
  on the GPU or no start line. The handover passes where phone-webview
  hands frames over (as handover-copy asks too), every view's frames all
  handed over and phone-paint read some; it fails where phone-webview
  copies, says nothing of it, a view's frames were copied or went back to
  copying, the Shell or phone-paint refused or could not read a buffer, or
  phone-paint read none. 20 views opened from the history and closed pass
  where phone-webview's DMA-BUFs stay within a view's ring and the Shell
  and phone-paint hold the shown view's; where a closed view's stay with
  phone-webview or phone-paint they fail, saying what grew or was held; so
  do the Shell and phone-paint holding none, web processes' DMA-BUFs and
  descriptors growing, and another phone-webview.

    qemu-web-drive-test.py
"""
import json
import os
import re
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
DRIVE = os.path.join(HERE, "qemu-web-drive.py")
FW = os.path.join(HERE, "meta-phone", "recipes-phone", "phone-fw", "files")
# runqemu's words before the image's (QB_KERNEL_CMDLINE_APPEND, its leading
# space dropped) and between them and qemu-selftest.sh's (poky's qemuarm64's
# own), booting the web test's image (8 GiB; 473 bytes with the hex's name,
# 2026-12-19), and the bytes of a command line the kernel keeps (arm64's
# COMMAND_LINE_SIZE less the NUL).
RUNQEMU = "root=/dev/vda rw  mem=8192M ip=dhcp console=ttyAMA0 ", " swiotlb=0 "
CMDLINE_MAX = 2047
W, H = 40, 80
USB = b"[  412.118203] usb 1-1: new full-speed USB device number 3 using xhci-hcd"
with open(os.path.join(HERE, "..", "webview", "locale", "zh-Hans.json"), encoding="utf-8") as f:
    CAT = json.load(f)
MESSAGE = CAT["This page crashed repeatedly"] + CAT[": "] + CAT["Reloading stopped."]
# The guest's /proc/cpuinfo on QEMU's kryo385 (40-testing.md §15.3,
# 2026-12-10): eight processors with the 6T's Features (report 017b).
SIXT = "fp asimd evtstrm aes pmull sha1 sha2 crc32 atomics fphp asimdhp cpuid asimdrdm lrcpc dcpop"
CPUINFO = "".join(f"processor\t: {n}\nBogoMIPS\t: 125.00\nFeatures\t: {SIXT}\nCPU implementer\t: 0x51\nCPU architecture: 8\n"
                  f"CPU variant\t: 0x7\nCPU part\t: 0x803\nCPU revision\t: 12\n\n" for n in range(8))
# qemu-selftest.sh's log of the selftest run: the machine's log as it
# prints it, selftest-heartbeat.sh's lines quoting a case's and a failure's.
SELFTEST_LOG = ("[   54.900000] selftest-boot.sh[524]: phone-shell selftest: screen 40x80, services in /tmp/run\n"
                "[   55.000000] selftest-boot.sh[524]: PASS  a  (2.0s)\n"
                "[   85.000000] phone-heartbeat: up 85 s, MemAvailable: 1 kB, last: PASS  a  (2.0s)\n"
                "[   86.000000] selftest-boot.sh[524]: FAIL  b  (3.0s)\n"
                "[   86.100000] selftest-boot.sh[524]: PHONE-SELFTEST-FAILED: b: line 4\n"
                "[  115.000000] phone-heartbeat: up 115 s, MemAvailable: 1 kB, last: PHONE-SELFTEST-FAILED: b: line 4\n"
                "[  115.100000] selftest-boot.sh[524]: PHONE-SELFTEST-RESULT: FAIL (1/2 cases)\n"
                "PHONE-SELFTEST-RESULT: FAIL (1/2 cases)\n")


class Clock:
    def __init__(self):
        self.now = 1000.0

    def time(self):
        return self.now

    def sleep(self, s):
        self.now += s


class Machine:
    """The monitor: sendkey types (and on Enter the Shell and the web view
    say what the address brings), screendump writes picture(t)'s colour
    below the status bar, with a band of text-like pixels."""

    def __init__(self, clock, tmp, crash_said=True, page_on_screen=False, leak=0, held=0):
        self.clock, self.tmp, self.typed, self.typing = clock, tmp, "", False
        self.said = [b"PHONE-GUI-READY bar-t9 phone-paint 0.1.0 [kms keys shm]"]
        self.picture, self.start = lambda t: (255, 255, 255), clock.now
        self.crash_said, self.page_on_screen = crash_said, page_on_screen
        # gpu-dmabuf's views: the page open, the browser's history focused,
        # the views closed, and DMA-BUFs phone-webview (leak) and phone-paint
        # (held) keep a closed view.
        self.url, self.page, self.history, self.closes, self.leak, self.held = "", False, False, 0, leak, held
        self.write()

    def fds(self, shown):
        bufs = 2 * shown + self.leak * self.closes
        # The Shell and phone-paint hold the shown view's two buffers.
        paint = 2 * shown + self.held * self.closes
        # WebKit's two web processes take turns with the views, the one
        # showing the page holding 4 descriptors more.
        a, b = (4 * shown, 0) if self.closes % 2 else (0, 4 * shown)
        return (f"web-fds: phone-shell 300: {2 * shown} DMA-BUFs, {2 * shown * 933888} bytes; "
                f"renderer 320: {paint} DMA-BUFs, {paint * 933888} bytes; "
                f"phone-webview 412: {30 + bufs} fds, {bufs} DMA-BUFs, {bufs * 933888} bytes; "
                f"WPEWebProcess 455: {25 + a} fds, 0 DMA-BUFs, 0 bytes; WPEWebProcess 470: {28 + b} fds, 0 DMA-BUFs, 0 bytes")

    def write(self):
        relay = relayed(self.tmp, self.said)
        # A kernel line printed inside the second relayed line, its rest after it.
        if len(relay) > 1:
            relay[1:2] = [relay[1][:30] + USB, relay[1][30:]]
        with open(os.path.join(self.tmp, "console.log"), "wb") as f:
            f.write(b"".join(l + b"\r\n" for l in relay))

    def say(self, *lines):
        self.said += [l.encode() for l in lines]
        self.write()

    def cmd(self, line):
        parts = line.split()
        if parts[0] == "sendkey":
            key = parts[1]
            # The browser's address field keeps what was typed while its
            # first screen stays, a page opened and closed over it; with a
            # page open the browser comes back to the page, not the field.
            if key == "f4":
                self.typing = False
            elif key == "9" and not self.typing:
                self.typing = not self.page
                self.say("shell.log: shell: 10:00:00.000000 foreground: com.phone.browser")
            elif key == "backspace" and self.typing:
                self.typed = self.typed[:-1]
            elif key == "esc" and self.page:
                self.page, self.closes = False, self.closes + 1
                self.say("shell.log: shell: 10:00:02.000000 web process for com.phone.browser: frozen without a page", self.fds(False))
            elif key == "down" and not self.typing and not self.page:
                self.history = True
            elif key == "ret" and self.history and self.url:
                self.page, self.history = True, False
                self.say(f"shell.log: shell: 10:00:03.000000 web view com.phone.browser/page/p{self.closes + 1}: {self.url}",
                         "webview.log: phone-webview: view 1: load finished", self.fds(True))
            elif key == "ret" and self.typing and self.typed:
                url, self.typing = self.typed, False
                self.url, self.page = url, True
                self.say(f"shell.log: shell: 10:00:01.000000 web view com.phone.browser/page/p{self.closes + 1}: {url}",
                         "webview.log: phone-webview: WPE WebKit 2.52.6, pages drawn on the CPU (composed by Mesa's software rasterizer), memory limit 307 MB, cache browser")
                if "kario-debug-crash" in url:
                    self.say(*["webview.log: phone-webview: view 1: the web process ended: it crashed (0)"] * 3,
                             "webview.log: phone-webview: view 1: not reloaded: the web process ended 3 times within a minute")
                    if self.crash_said:
                        self.say(f"shell.log: shell: 10:00:09.000000 web view com.phone.browser/page/page: its web process ended; in place of the page: {MESSAGE} (memory peak 120 MB of 512 MB)")
                else:
                    self.say("webview.log: phone-webview: view 1: load finished", "webview.log: phone-webview: view 1: first frame (456x512)")
            elif self.typing and key != "ret":
                self.typed += {"shift-semicolon": ":", "slash": "/", "dot": ".", "minus": "-", "shift-minus": "_", "spc": " "}.get(key, key)
        elif parts[0] == "screendump":
            r, g, b = self.picture(self.clock.now - self.start)
            px = bytearray(bytes((r, g, b)) * (W * H))
            for x in range(W):
                px[(40 * W + x) * 3:(40 * W + x) * 3 + 3] = bytes((x * 6 % 256, 30, 30))
            with open(parts[1], "wb") as f:
                f.write(b"P6\n%d %d\n255\n" % (W, H) + bytes(px))
        return b"(qemu) "


def relayed(tmp, said):
    """said as gui-console prints it: console-file's lines of a growing file."""
    path = os.path.join(tmp, "said")
    with open(path, "wb") as f:
        f.write(b"".join(l + b"\n" for l in said))
    p = subprocess.run(["sh", os.path.join(FW, "console-file"), "gui-8c0f0b5e.log", path, "1"], capture_output=True, check=True)
    return p.stdout.split(b"\n")[:-1]


def load(tmp, run, **machine):
    """The drive's functions on a machine of its own, before it waits for the boot."""
    with open(DRIVE, encoding="utf-8") as f:
        src = f.read()
    head = src[:src.index('if not wait("PHONE-GUI-READY"')]
    out = os.path.join(tmp, run)
    os.makedirs(out, exist_ok=True)
    argv, sys.argv = sys.argv, ["qemu-web-drive.py", os.path.join(tmp, "console.log"), os.path.join(tmp, "monitor"), out, run]
    g = {"__name__": "qemu_web_drive", "__file__": DRIVE}
    clock = Clock()
    m = Machine(clock, tmp, **machine)
    try:
        exec(compile(head, DRIVE, "exec"), g)
    finally:
        sys.argv = argv
    g["time"], g["m"] = clock, m
    return g, m, clock


def web_cases(sh, scripts):
    """qemu-web.sh's selftest expression for these scripts: its exit code, the
    expression in hex and decoded, what it said."""
    code = re.search(r"<<-'EOF'\n(.*?)\n\t*EOF\n", sh, re.S).group(1)
    code = "\n".join(l.lstrip("\t") for l in code.split("\n"))
    p = subprocess.run([sys.executable, "-", *scripts], input=code, capture_output=True, text=True)
    out = p.stdout.strip()
    return p.returncode, out, bytes.fromhex(out).decode() if p.returncode == 0 else "", code, p.stderr


def selection(failures):
    """The selftest run's cases and its kernel command line (qemu-web.sh)."""
    with open(os.path.join(HERE, "qemu-web.sh"), encoding="utf-8") as f:
        sh = f.read()
    scripts = [os.path.join(HERE, "..", "shell", n) for n in ("selftest.script", "cts.script", "fdstore.script")]
    names, chat, part, last = [], [], None, 0
    for i, path in enumerate(scripts):
        with open(path, encoding="utf-8") as f:
            for line in f.read().split("\n"):
                if line.startswith("#part "):
                    part = line.split()[1]
                elif line.startswith("== "):
                    names.append(line[3:])
                    if i == 0 and part == "chat":
                        chat.append(line[3:])
                elif i == 0 and part == "chat" and line.strip() == "require-webview":
                    last = len(chat)
    rc, hexed, expr, code, said = web_cases(sh, scripts)
    if rc != 0:
        failures.append(f"qemu-web.sh's selftest expression: exit {rc}: {said}")
        return
    picked = {n for n in names if re.match(expr, n)}
    if not last or picked != set(chat[:last]):
        failures.append(f"qemu-web.sh's selftest expression {expr!r}: also {sorted(picked - set(chat[:last]))}, "
                        f"not {sorted(set(chat[:last]) - picked)}")
    with open(os.path.join(HERE, "qemu-selftest.sh"), encoding="utf-8") as f:
        params = re.search(r'params="([^"$]*)\$\{only:\+ phone\.selftest-only=\$only\}', f.read()).group(1)
    with open(os.path.join(HERE, "kas", "phone-qemuarm64.yml"), encoding="utf-8") as f:
        append = re.search(r'QB_KERNEL_CMDLINE_APPEND:append:qemuarm64 = "([^"]*)"', f.read()).group(1)
    words = len(f"{RUNQEMU[0]}{append.strip()}{RUNQEMU[1]}{params} phone.selftest-only=".encode())
    limit = re.search(r"^LIMIT = (\d+)$", code, re.M)
    if words + len(hexed) > CMDLINE_MAX or not limit or words + int(limit.group(1)) > CMDLINE_MAX:
        failures.append(f"the selftest run's kernel command line: {words} bytes and the expression's {len(hexed)}, "
                        f"at most {limit and limit.group(1)}; the kernel keeps {CMDLINE_MAX}")
    with tempfile.TemporaryDirectory() as tmp:
        made = [os.path.join(tmp, n) for n in ("selftest.script", "cts.script", "fdstore.script")]

        def run(selftest):
            with open(made[0], "w", encoding="utf-8") as f:
                f.write(selftest)
            for path in made[1:]:
                with open(path, "w", encoding="utf-8") as f:
                    f.write("#part cts\n== alpha three\n")
            return web_cases(sh, made)

        rc, _, expr, _, said = run("#part chat\n== alpha one\n== alpha two\nrequire-webview\n== beta\nrequire-webview\n"
                                   "== x(1)\nrequire-webview\n== gamma\n#part other\n== x(2)\n")
        if rc != 0 or expr != r"^alpha o|^alpha tw|^b|^x\(1":
            failures.append(f"a made-up selftest's web cases: exit {rc}, {expr!r} {said}")
        long = "a" * 60
        rc, hexed, _, _, said = run("#part chat\n" + "".join(f"== {long}{i:02d}y\nrequire-webview\n" for i in range(20))
                                    + "#part other\n" + "".join(f"== {long}{i:02d}z\n" for i in range(20)))
        if rc == 0 or hexed or "hex characters, over " not in said:
            failures.append(f"an expression over the limit: exit {rc}, {len(hexed)} hex characters, {said!r}")


# gpu-dmabuf's lines as phone-webview writes them (webview/gpu.c, view.c,
# framestats.h, phone-webview.c) with QEMU's virgl as the second
# virtio-gpu, frames handed over as handover-copy asks; phone-paint's and
# the Shell's of the buffers (paint/src/surfaces.rs, shell/webview.go).
NODE = "/dev/dri/renderD129"
START_LINE = (f"phone-webview: WPE WebKit 2.52.6, pages drawn on the GPU (composed by the GPU: virtio_gpu on {NODE}, "
              "frames by DMA-BUF (XR24, linear)), memory limit 307 MB, cache browser; debug: handover-copy")
ON_GPU = f"composed on the GPU (frames by DMA-BUF), handed over: WPEWebProcess 455 has {NODE} open (virtio_gpu, which counts no GPU time)"
COPIED = ON_GPU.replace(", handed over: ", ", copied: ")
UNSEEN = "a CPU mapping of a buffer shows #000000 and #000000, not the red and blue the GPU drew"
HANDS = f"phone-webview: frames copied, never handed over: {UNSEEN} (handed over and copied all the same: PHONE_WEBVIEW_DEBUG)"
COUNTS = "phone-webview: view 3: 10 frames, all handed over, 2 buffers on the GPU"
READ = ("phone-paint: web:com.phone.browser/page/page: {} handed-over frames copied, {} ms a frame, at most {} "
        "(456x512, read between DMA_BUF_IOCTL_SYNC's start and end)")


def burst(after, composed, copy=None):
    return (f"phone-webview: view 3: {'after' if after else 'without'} input, 12 frames in 1.50 s: 7.3 a second, 41.7% of gaps "
            "within 1.5 refresh periods (25 ms), median 110.2 ms, 95th 201.0 ms, worst 230.4 ms; "
            + (f"copy {copy} ms a frame; " if copy else "nothing copied; ") + composed)


def gpu_dmabuf(failures):
    def check(what, got, want):
        if got != want:
            failures.append(f"{what}: {got!r}, not {want!r}")

    with open(os.path.join(FW, "gui-console")) as f:
        relay = f.read()
    func = re.search(r"^webfds\(\) \{\n.*?^\}\n", relay, re.M | re.S)
    if not func or "phone\\.web-fds" not in relay:
        failures.append("gui-console has no webfds() behind phone.web-fds")
    else:
        with tempfile.TemporaryDirectory() as tmp:
            for pid, comm, fds in ((412, "phone-webview", {"0": "/dev/null", "5": "socket:[77]", "9": "/dmabuf:", "10": "/dmabuf:"}),
                                   (455, "WPEWebProcess", {"3": "anon_inode:dmabuf", "4": NODE}),
                                   (300, "phone-shell", {"6": "socket:[80]", "7": "/dmabuf:"}),
                                   (320, "renderer", {"2": "pipe:[81]", "8": "anon_inode:dmabuf", "11": "/dmabuf:"}),
                                   (330, "phone-paint", {"4": "/dmabuf:"}),
                                   (200, "phone-audiod", {"7": "/dmabuf:"})):
                d = os.path.join(tmp, "proc", str(pid))
                os.makedirs(os.path.join(d, "fd"))
                os.makedirs(os.path.join(d, "fdinfo"))
                with open(os.path.join(d, "comm"), "w") as f:
                    f.write(comm + "\n")
                for n, target in fds.items():
                    os.symlink(target, os.path.join(d, "fd", n))
                    with open(os.path.join(d, "fdinfo", n), "w") as f:
                        f.write("pos:\t0\nflags:\t02\n" + ("size:\t933888\ncount:\t1\nexp_name:\tvirtio_gpu\n" if "dmabuf" in target else ""))
            os.makedirs(os.path.join(tmp, "proc", "self"))
            got = subprocess.run(["sh", "-c", func.group(0).replace("/proc/[0-9]*", tmp + "/proc/[0-9]*") + "webfds\n"],
                                 capture_output=True, text=True).stdout
            check("gui-console's web-fds of a made-up /proc", got,
                  "phone-shell 300: 1 DMA-BUFs, 933888 bytes; renderer 320: 2 DMA-BUFs, 1867776 bytes; phone-paint 330: 1 DMA-BUFs, 933888 bytes; "
                  "phone-webview 412: 4 fds, 2 DMA-BUFs, 1867776 bytes; WPEWebProcess 455: 2 fds, 1 DMA-BUFs, 933888 bytes\n")

    with open(os.path.join(HERE, "qemu-web.sh")) as f:
        sh = f.read()
    func = re.search(r"^virgl\(\) \{\n.*?^\}\n", sh, re.M | re.S)
    if not func:
        failures.append("qemu-web.sh has no virgl()")
    else:
        with tempfile.TemporaryDirectory() as tmp:
            images = os.path.join(tmp, "tmp", "deploy", "images", "qemuarm64")
            bindir = os.path.join(tmp, "sysroot", "usr", "bin")
            os.makedirs(images)
            os.makedirs(bindir)
            conf = os.path.join(images, "phone-image-qemuarm64.qemuboot.conf")
            qemu = os.path.join(bindir, "qemu-system-aarch64")

            def virgl(device, display, starts):
                with open(qemu, "w") as f:
                    f.write("#!/bin/sh\ncase \"$*\" in\n"
                            f"'-device help') echo 'name \"{device}\", bus PCI' ;;\n"
                            f"'-display help') printf 'Available display backend types:\\nnone\\n{display}\\n' ;;\n"
                            "*) cat > /dev/null; " + ("exit 0" if starts else "echo 'qemu-system-aarch64: egl: render node init failed' >&2; exit 1")
                            + " ;;\nesac\n")
                os.chmod(qemu, 0o755)
                p = subprocess.run(["sh", "-c", func.group(0) + 'virgl; printf "%s\\n%s\\n%s\\n%s\\n%s\\n" "$noGL" "$gl" "$glenv" "$glon" "$dpy"'],
                                   cwd=tmp, capture_output=True, text=True)
                return (p.stdout.split("\n") + [""] * 5)[:5]

            no = virgl("virtio-gpu-gl-pci", "egl-headless", True)[0]
            check("virgl without a qemuboot.conf", no, "no QEMU at the staging_bindir_native of a qemuboot.conf")
            with open(conf, "w") as f:
                f.write(f"[config_bsp]\nqb_system_name = qemu-system-aarch64\nstaging_bindir_native = {bindir}\n")
            for what, args, told in (
                ("a QEMU without virgl's device", ("virtio-gpu-pci", "egl-headless", True), f"{qemu} has no virtio-gpu-gl-pci"),
                ("a QEMU without egl-headless", ("virtio-gpu-gl-pci", "sdl", True), f"{qemu} has no egl-headless display"),
                ("GL that does not start", ("virtio-gpu-gl-pci", "egl-headless", False), ": qemu-system-aarch64: egl: render node init failed"),
            ):
                no = virgl(*args)[0]
                if told not in no or "GL" in what and not no.startswith("QEMU's virgl does not start on "):
                    failures.append(f"virgl with {what}: {no!r}, want {told!r}")
            no, gl, glenv, glon, dpy = virgl("virtio-gpu-gl-pci", "egl-headless", True)
            check("virgl with a QEMU that has it: why not", no, "")
            check("virgl's device", gl, "-device virtio-gpu-gl-pci,addr=1f.0,xres=480,yres=640")
            if not dpy.startswith("-display egl-headless,rendernode=") or not glon:
                failures.append(f"virgl's display: {dpy!r} on {glon!r}")
            check("virgl's environment", glenv, f"LIBGL_DRIVERS_PATH={bindir}/../lib/dri GBM_BACKENDS_PATH={bindir}/../lib/gbm LP_NUM_THREADS=4")
            # The build writes it relative to the qemuboot.conf's directory.
            with open(conf, "w") as f:
                f.write("[config_bsp]\nqb_system_name = qemu-system-aarch64\nstaging_bindir_native = ../../../../sysroot/usr/bin\nqb_machine = -machine virt\n")
            no, _, glenv, _, _ = virgl("virtio-gpu-gl-pci", "egl-headless", True)
            check("virgl with a relative staging_bindir_native", (no, glenv),
                  ("", f"LIBGL_DRIVERS_PATH={bindir}/../lib/dri GBM_BACKENDS_PATH={bindir}/../lib/gbm LP_NUM_THREADS=4"))

            boot = re.search(r"^glboot\(\) \{\n.*?^\}\n", sh, re.M | re.S)
            if not boot:
                failures.append("qemu-web.sh has no glboot()")
            else:
                # runqemu's nographic and the display's 2D device come after
                # qemuparams; the GL device and its display after them all.
                with open(qemu, "w") as f:
                    f.write("#!/bin/sh\ncase \"$*\" in\n'-device help') echo 'name \"virtio-gpu-gl-pci\", bus PCI' ;;\n"
                            "'-display help') printf 'none\\negl-headless\\n' ;;\n*) echo \"$*\" ;;\nesac\n")
                with open(os.path.join(bindir, "tunctl"), "w") as f:
                    f.write("#!/bin/sh\n")
                wrap = os.path.join(tmp, "web-shots-gpu-dmabuf", "qemu")
                p = subprocess.run(["sh", "-c", func.group(0) + boot.group(0) + f'virgl; glboot {wrap}; echo "$boot"; echo "$dpy"; '
                                    f'{wrap}/qemu-system-aarch64 -kernel k -nographic -device virtio-gpu-pci; {wrap}/qemu-system-aarch64 -version'],
                                   cwd=tmp, capture_output=True, text=True)
                said = p.stdout.split("\n") + [""] * 4
                where, dpy = said[0], said[1]
                check("glboot's qemuboot.conf", where, os.path.join(images, "gpu-dmabuf.qemuboot.conf"))
                if not dpy.startswith("-display egl-headless,rendernode="):
                    failures.append(f"glboot's display: {dpy!r}")
                check("glboot's QEMU on a boot and on anything else", said[2:4],
                      [f"-kernel k -nographic -device virtio-gpu-pci -device virtio-gpu-gl-pci,addr=1f.0,xres=480,yres=640 {dpy}", "-version"])
                if os.path.exists(where):
                    with open(where) as f:
                        check("glboot's qemuboot.conf's lines", f.read(),
                              f"[config_bsp]\nqb_system_name = qemu-system-aarch64\nstaging_bindir_native = {wrap}\nqb_machine = -machine virt\n")
                    # runqemu with no qemuboot.conf named takes the newest.
                    if os.path.getmtime(where) >= os.path.getmtime(conf):
                        failures.append("glboot's qemuboot.conf is newer than the image's: runqemu would boot it next")
                check("glboot's other tools", os.path.realpath(os.path.join(wrap, "tunctl")), os.path.realpath(os.path.join(bindir, "tunctl")))
                if p.returncode:
                    failures.append(f"glboot: exit {p.returncode}: {p.stderr!r}")
        reset = re.search(r"^\tparams='' .*$", sh, re.M)
        each = set(re.findall(r"(\w+)=''", reset.group(0))) if reset else set()
        for name in sorted(set(re.findall(r"(\w+)=''", func.group(0).split("\n")[1])) - {"noGL"} - each):
            failures.append(f"qemu-web.sh: ${name}, set by virgl() for gpu-dmabuf alone, is not reset for each run (set -u stops the others on it)")
    for want in ("gpu-dmabuf) env='PHONE_WEBVIEW_GPU=1 PHONE_WEBVIEW_DEBUG=handover-copy'", 'params=" phone.web-fds"',
                 'qemuparams="-monitor unix:$mon,server,nowait$disk"', 'echo "PHONE-WEB-RESULT: $run: SKIP: $noGL"',
                 "PHONE_WEB_CPU_SHOTS=$cpuShots", 'glboot "$out/qemu"', "target=$boot", "runqemu $target nographic"):
        if want not in sh:
            failures.append(f"qemu-web.sh lacks {want}")
    # The Shell hands phone-webview only the debug words it knows as
    # phone-webview's own; any other is not understood and dropped.
    with open(os.path.join(HERE, "..", "shell", "webdebug.go")) as f:
        own = re.search(r"var webDebugOwn = \[\]string\{([^}]*)\}", f.read())
    asked = re.search(r"gpu-dmabuf\) env='[^']*PHONE_WEBVIEW_DEBUG=([^' ]+)", sh)
    if not asked:
        failures.append("qemu-web.sh's gpu-dmabuf boots with no PHONE_WEBVIEW_DEBUG words")
    for word in asked.group(1).split(",") if asked else []:
        if not own or f'"{word}"' not in own.group(1):
            failures.append(f"gpu-dmabuf's debug word {word!r} is not one the Shell hands phone-webview (shell/webdebug.go's webDebugOwn)")

    with tempfile.TemporaryDirectory() as tmp:
        g, m, clock = load(tmp, "cpu")
        m.picture = lambda t: (100, 100, 100)
        g["screendump"]("same-web-test")
        g, m, clock = load(tmp, "gpu-dmabuf")
        m.picture = lambda t: (101, 100, 100)
        shot = g["screendump"]("same-web-test")
        check("a screendump read back", g["read_png"](os.path.join(tmp, "gpu-dmabuf", "same-web-test.png")) == shot, True)
        got, why = g["same"]("web-test", shot)
        if "no cpu run before this one" not in why or got:
            failures.append(f"the same pixels without a cpu run: {got}, {why}")
        os.environ["PHONE_WEB_CPU_SHOTS"] = os.path.join(tmp, "cpu")
        try:
            got, why = g["same"]("web-test", shot)
            check(f"a page a channel 1 apart from the cpu run's ({why})", got, True)
            m.picture = lambda t: (200, 100, 100)
            got, why = g["same"]("web-test", g["screendump"]("other"))
            check(f"a page of another colour ({why})", got, False)
            got, why = g["same"]("news", shot)
            if got or "kept no" not in why:
                failures.append(f"the same pixels with no screendump of the cpu run's: {got}, {why}")
        finally:
            del os.environ["PHONE_WEB_CPU_SHOTS"]

        verdict = g["frames_verdict"]
        lines = [START_LINE, burst(False, ON_GPU), burst(True, ON_GPU), "phone-webview: view 3: 10 frames, all handed over, 3 buffers on the GPU"]
        got, why = verdict(lines)
        check(f"the frame lines on the GPU, handed over ({why})", got, True)
        off = f"1 not composed on the GPU (frames by DMA-BUF) and handed over on {NODE}"
        for what, lines, told in (
            ("a burst composed on the CPU", [START_LINE, burst(True, ON_GPU), burst(False, "composed on the CPU: no web process has a GPU device open", 3.1)], off),
            ("a burst on another node", [START_LINE, burst(True, ON_GPU.replace(NODE, "/dev/dri/renderD128"))], off),
            ("a burst copied", [START_LINE, burst(True, ON_GPU), burst(False, COPIED, 12.1)], off),
            ("a burst partly copied", [START_LINE, burst(True, ON_GPU.replace(", handed over: ", ", 3 of 12 handed over: "), 12.1)], off),
            ("no burst after input", [START_LINE, burst(False, ON_GPU)], "none after input"),
            ("4 buffers on the GPU", [START_LINE, burst(True, ON_GPU), "phone-webview: view 3: 100 frames, all handed over, 4 buffers on the GPU"],
             "at most 4 buffers on the GPU a view"),
            ("no GPU path", ["phone-webview: no GPU path, frames through shared memory as without the GPU: Mesa renders on no GPU here (kms_swrast)",
                             "phone-webview: WPE WebKit 2.52.6, pages drawn on the CPU (composed by Mesa's software rasterizer), cache browser"],
             "no start line names a render node"),
        ):
            got, why = verdict(lines)
            if got or told not in why:
                failures.append(f"the frame lines with {what}: {got}, {why!r}, want {told!r}")

        handover = g.get("handover_verdict")
        if not handover:
            failures.append("the drive does not judge whether the frames were handed over")
        else:
            web, said = [START_LINE, HANDS, COUNTS], [READ.format(1, "0.91", "0.91"), READ.format(10, "0.52", "1.30")]
            got, why = handover(web, said)
            check(f"frames handed over as handover-copy asks ({why})", (got, f"as handover-copy asks ({UNSEEN})" in why,
                                                                       "the most 10 in a view, 0.52 ms a frame, at most 1.30 (456x512)" in why), (True, True, True))
            got, why = handover([START_LINE, "phone-webview: frames handed over in their buffers where the shell takes them so", COUNTS], said)
            check(f"frames handed over where a mapping sees them ({why})", got, True)
            for what, web, said, told in (
                ("phone-webview copying", [START_LINE, f"phone-webview: frames copied, never handed over: {UNSEEN}", COUNTS], said,
                 f"phone-webview copies its frames, never hands them over: {UNSEEN}"),
                ("no word of handing over", [START_LINE, COUNTS], said, "no line of phone-webview's says whether it hands frames over"),
                ("a view's frames copied", web + ["phone-webview: view 4: 10 frames, 12.3 ms a frame to copy, 1 buffers on the GPU"], said,
                 "1 of 2 views' counts of frames not all handed over, the first: view 4: 10 frames, 12.3 ms"),
                ("a view's frames partly copied", web + ["phone-webview: view 4: 10 frames, 3 handed over, 12.0 ms a frame to copy the others, 2 buffers on the GPU"],
                 said, "1 of 2 views' counts of frames not all handed over"),
                ("a view back to copying", web + ["phone-webview: view 3: frames copied from frame 12"], said, "1 views went back to copying"),
                ("a buffer the Shell refused", web, said + ["shell.log: shell: 10:00:05.000000 web view com.phone.browser/page/page: buffer 4 refused: more than 8"],
                 "1 buffers refused or not read, the first: shell.log: shell: 10:00:05.000000 web view com.phone.browser/page/page: buffer 4 refused"),
                ("a buffer phone-paint refused", web, said + ["phone-paint: web:com.phone.browser/page/page: buffer 2 refused: its descriptor is not a dmabuf"],
                 "1 buffers refused or not read"),
                ("a buffer phone-paint does not read", web,
                 said + ["phone-paint: web:com.phone.browser/page/page: buffer 2: modifier 0x100000000000001, not linear: the CPU reads none; its frames not shown"],
                 "1 buffers refused or not read"),
                ("no frame read by phone-paint", web, [], "phone-paint read no handed-over frame"),
            ):
                got, why = handover(web, said)
                if got or told not in why:
                    failures.append(f"the handover with {what}: {got}, {why!r}, want {told!r}")

        leak = g["leak_verdict"]
        holders = {("phone-shell", 300): (0, 2, 1867776), ("renderer", 320): (0, 2, 1867776)}
        base = {("phone-webview", 412): (32, 2, 1867776), ("WPEWebProcess", 455): (25, 0, 0), **holders}
        got, why = leak(base, {("phone-webview", 412): (34, 2, 1867776), ("WPEWebProcess", 455): (27, 0, 0), **holders}, [])
        check(f"2 descriptors more ({why})", got, True)
        ring = {("phone-shell", 300): (0, 3, 2801664), ("phone-paint", 320): (0, 3, 2801664)}
        got, why = leak(base, {("phone-webview", 412): (33, 3, 2801664), ("WPEWebProcess", 455): (25, 0, 0), **ring}, [])
        check(f"the last views' frames handed over in 3 buffers, the first's in 2 ({why})", got, True)
        for what, final, told in (
            ("another phone-webview", {("phone-webview", 413): (32, 2, 1867776), ("WPEWebProcess", 455): (25, 0, 0), **holders}, "not one process throughout"),
            ("a web process's descriptors", {("phone-webview", 412): (32, 2, 1867776), ("WPEWebProcess", 455): (29, 0, 0), **holders},
             "web process 455's descriptors 25 to 29"),
            ("the web processes' DMA-BUFs", {("phone-webview", 412): (32, 2, 1867776), ("WPEWebProcess", 455): (25, 0, 0), ("WPEWebProcess", 470): (20, 2, 1867776),
                                             **holders}, "the web processes' DMA-BUFs 0 to 2 (1 processes first, 2 last)"),
            ("phone-webview's DMA-BUFs past a view's", {("phone-webview", 412): (36, 4, 3735552), ("WPEWebProcess", 455): (25, 0, 0), **holders},
             "grew: phone-webview's DMA-BUFs (its GBM buffers) 2 to 4"),
            ("phone-paint keeping closed views' buffers", {("phone-webview", 412): (32, 2, 1867776), ("WPEWebProcess", 455): (25, 0, 0),
                                                           ("phone-shell", 300): (0, 2, 1867776), ("renderer", 320): (0, 40, 37355520)},
             "phone-paint held 2 DMA-BUFs with views 2 and 3 shown and 40 with views 20 and 21, not the shown view's 1 to 3 handed over"),
            ("frames not handed over", {("phone-webview", 412): (32, 2, 1867776), ("WPEWebProcess", 455): (25, 0, 0),
                                        ("phone-shell", 300): (0, 0, 0), ("renderer", 320): (0, 0, 0)},
             "the Shell held 2 DMA-BUFs with views 2 and 3 shown and 0 with views 20 and 21"),
        ):
            got, why = leak(base, final, [])
            if got or told not in why:
                failures.append(f"no leak with {what}: {got}, {why!r}, want {told!r}")

    for what, machine, want, told in (
        ("20 views", {}, True, "views 20 and 21: phone-webview 412: 32 fds, 2 DMA-BUFs, 1867776 bytes; WPEWebProcess 455: 29 fds, 0 DMA-BUFs, 0 bytes; "
         "WPEWebProcess 470: 32 fds, 0 DMA-BUFs, 0 bytes; phone-shell 300: 2 DMA-BUFs, 1867776 bytes; renderer 320: 2 DMA-BUFs, 1867776 bytes"),
        ("a closed view's buffers kept", {"leak": 1}, False, "grew: phone-webview's DMA-BUFs (its GBM buffers) 4 to 22"),
        ("a closed view's buffers kept by phone-paint", {"held": 1}, False,
         "phone-paint held 4 DMA-BUFs with views 2 and 3 shown and 22 with views 20 and 21, not the shown view's 1 to 3 handed over"),
    ):
        with tempfile.TemporaryDirectory() as tmp:
            g, m, clock = load(tmp, "gpu-dmabuf", **machine)
            check(what, g["views"](), want)
            with open(os.path.join(tmp, "gpu-dmabuf", "drive.txt")) as f:
                report = f.read()
            if told not in report or report.count("PHONE-WEB: gpu-dmabuf: view ") != 20:
                failures.append(f"{what}: {told!r} or a line a view not in its report {report!r}")

    with tempfile.TemporaryDirectory() as tmp:
        g, m, clock = load(tmp, "gpu-dmabuf")
        check("QEMU started", g["qemu_error"](), "")
        line = ("runqemu - ERROR - Failed to run qemu: qemu-system-aarch64: -device virtio-gpu-gl-pci,addr=1f.0,xres=480,yres=640: "
                "The display backend does not have OpenGL support enabled")
        with open(os.path.join(tmp, "console.log"), "ab") as f:
            f.write(line.encode() + b"\r\n")
        check("QEMU that did not start", g["qemu_error"](), line)

    # same_pages() opens one address after another in the same field.
    with tempfile.TemporaryDirectory() as tmp:
        g, m, clock = load(tmp, "cpu")
        paths = ("/web-test/", "/web-test/smooth/comments", "/web-test/")
        opened = []
        for path in paths:
            opened.append((g["browser_open"](g["SERVER"] + path), m.url))
            g["close_page"]()
        check("three addresses one after another", opened, [(True, g["SERVER"] + p) for p in paths])

    # A page whose screendump is an earlier page's: phone-paint drew an
    # earlier view's frame in its place (its cache, before 2026-12-21).
    with tempfile.TemporaryDirectory() as tmp:
        g, m, clock = load(tmp, "cpu")
        shades = {"/web-test/": 250, "/web-test/smooth/comments": 240, "/web-test/smooth/news": 230}
        m.picture = lambda t: (shades.get(m.url[len(g["SERVER"]):], 240),) * 3
        check("the same pages, the last the screen of an earlier one", g["same_pages"](), False)
        with open(os.path.join(tmp, "cpu", "drive.txt")) as f:
            report = f.read()
        kept = sorted(f for f in os.listdir(os.path.join(tmp, "cpu")) if f.startswith("same-"))
        if "page search: FAILED: the screen still shows the comments page" not in report or "page news: ok" not in report:
            failures.append(f"the same pages with an earlier page's screen: {report!r}")
        check("the same pages kept", kept, ["same-comments.png", "same-news.png", "same-web-test.png"])


def main():
    failures = []
    selection(failures)
    gpu_dmabuf(failures)

    def check(what, got, want):
        if got != want:
            failures.append(f"{what}: {got!r}, not {want!r}")

    with tempfile.TemporaryDirectory() as tmp:
        g, m, clock = load(tmp, "cpu")
        m.say("shell.log: shell: 09:59:59.000000 foreground: com.example.chat", "webview.log: == 2026-12-03 com.example.chat: phone-webview")
        check("the relayed lines", [l.split(": ", 1)[0] for l in g["said"]()], ["PHONE-GUI-READY bar-t9 phone-paint 0.1.0 [kms keys shm]", "shell.log", "webview.log"])
        check("webview.log's lines", g["web_lines"](), ["== 2026-12-03 com.example.chat: phone-webview"])
        check("the kernel line cut into a relayed one", [l for l in g["kernel_lines"]() if "usb 1-1" in l], [USB.decode()])
        check("no damaged relayed line", g["hear"]()[2], [])
        # The browser's first page: drawn after 95 s; a near colour first.
        m.picture = lambda t: (0xE9, 0x1E, 0x63) if t >= 95 else (0xE0, 0x10, 0x50)
        ok = g["browser_open"](g["SERVER"] + "/web-test/")
        check("the browser opened the address", ok, True)
        m.start = clock.now
        got, why = g["shown"]("browser-page", g["WEB_PAGE"], 1000, 0)
        check("the page shown", got, True)
        if "after 9" not in why and "after 10" not in why:
            failures.append(f"the page shown after {why}, want about 100 s")
        check("its screendump kept", os.path.exists(os.path.join(tmp, "cpu", "browser-page.png")), True)
        # One never drawn: white with text, at the page's time.
        m.picture, m.start = (lambda t: (255, 255, 255)), clock.now
        start = clock.now
        got, why = g["shown"]("browser-form", g["WEB_IMAGE"], 1000, 0)
        check("a page never drawn", got, False)
        if clock.now - start < g["PAGE_TIME"] or "colours on the screen" not in why:
            failures.append(f"a page never drawn: failed after {clock.now - start:.0f} s: {why}")
        with open(os.path.join(tmp, "cpu", "drive.txt")) as f:
            if "1 min after the load" not in f.read():
                failures.append("no line a minute while it waited")

    for what, machine, want in (("the crash run", {}, True), ("without the Shell's line", {"crash_said": False}, False)):
        with tempfile.TemporaryDirectory() as tmp:
            g, m, clock = load(tmp, "crash", **machine)
            check(what, g["crash_page"](), want)
    with tempfile.TemporaryDirectory() as tmp:
        g, m, clock = load(tmp, "crash")
        m.picture = lambda t: (0xE9, 0x1E, 0x63)
        check("the crash run with the page on the screen", g["crash_page"](), False)

    with open(os.path.join(FW, "gui-console")) as f:
        reader = next((l for l in f if "/proc/cpuinfo" in l and not l.startswith("#")), None)
    printed = ""
    if reader is None:
        failures.append("gui-console does not print the guest's cpu features")
    else:
        with tempfile.TemporaryDirectory() as tmp:
            path = os.path.join(tmp, "cpuinfo")
            with open(path, "w") as f:
                f.write(CPUINFO)
            printed = subprocess.run(["sh", "-c", reader.replace("/proc/cpuinfo", path)], capture_output=True, text=True, check=True).stdout
        check("gui-console's cpu features line", printed, f"cpu features: {SIXT}\n")
    board = f"the board's (sku/boards/oneplus-fajita.toml): {SIXT}"
    for what, line, want, told in (
        ("the 6T's", printed.rstrip("\n"), True, [f"cpu features: ok: {SIXT} (the board's"]),
        ("with asimddp", f"cpu features: {SIXT} asimddp", False,
         [f"cpu features: FAILED: the guest's: {SIXT} asimddp; {board}; the guest has asimddp, the board does not"]),
        ("without dcpop", "cpu features: " + SIXT.replace(" dcpop", ""), False, [board, "the board has dcpop, the guest does not"]),
        ("in another order", "cpu features: " + " ".join(reversed(SIXT.split())), False, ["the same words in another order"]),
        ("not printed", "", False, ['no "cpu features:" line on the console', board]),
    ):
        with tempfile.TemporaryDirectory() as tmp:
            g, m, clock = load(tmp, "cpu")
            if line:
                m.said.insert(0, line.encode())
                m.write()
            check(f"the cpu features {what}", g["cpu_features"]() if "cpu_features" in g else "not checked", want)
            report = ""
            if os.path.exists(os.path.join(tmp, "cpu", "drive.txt")):
                with open(os.path.join(tmp, "cpu", "drive.txt")) as f:
                    report = f.read()
            for t in told:
                if t not in report:
                    failures.append(f"the cpu features {what}: {t!r} not in its report {report!r}")
    with open(DRIVE, encoding="utf-8") as f:
        runs = f.read().split('if not wait("PHONE-GUI-READY"', 1)[1]
    sets = re.findall(r"(?m)^\s*ok = (.+)$", runs)
    if not sets or sets[0] != "cpu_features()" or not all(s.endswith(" and ok") or s == "False" for s in sets[1:]):
        failures.append(f"not every run starts from the cpu features check and keeps its failure: ok = {sets}")

    with open(os.path.join(HERE, "qemu-web.sh")) as f:
        sh = f.read()
    for want in ("phone.gui=1 phone.gui-console", "PHONE_WEBVIEW_DEBUG=$(echo \"${run#d-}\" | tr + ,)", "serial=webcores", "phone.web-cores=/dev/disk/by-id/virtio-webcores"):
        if want not in sh:
            failures.append(f"qemu-web.sh lacks {want}")
    summary = next((l for l in sh.split("\n") if "/work/build/qemu-web-selftest.log | grep" in l), None)
    listed = []
    if summary is None:
        failures.append("qemu-web.sh lists no cases of the selftest run")
    else:
        with tempfile.TemporaryDirectory() as tmp:
            log = os.path.join(tmp, "qemu-web-selftest.log")
            with open(log, "w", encoding="utf-8") as f:
                f.write(SELFTEST_LOG)
            listed = subprocess.run(["sh", "-c", summary.replace("/work/build/qemu-web-selftest.log", log)],
                                    capture_output=True, text=True).stdout.splitlines()
    check("the selftest run's cases, the runner's lines alone", sorted(listed),
          ["FAIL  b  (3.0s)", "PASS  a  (2.0s)", "PHONE-SELFTEST-FAILED: b: line 4"])
    with open(os.path.join(FW, "gui-console")) as f:
        relay = f.read()
    for want in ("for f in shell.log webview.log", 'echo "$f: $line"', '[ -b "$disk" ]', "s/^phone\\.web-cores=//p"):
        if want not in relay:
            failures.append(f"gui-console lacks {want}")
    for f in failures:
        print("FAIL:", f)
    print("qemu-web-drive-test: " + ("ok" if not failures else f"{len(failures)} failed"))
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
