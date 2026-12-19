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
  script's limit too, and an expression over the limit stops the run.
- The guest's processor: gui-console prints the Features words of a 6T's
  /proc/cpuinfo once, and that line passes the drive's check; one with
  asimddp (QEMU's models with the dot product), one without a word of the
  board's, one in another order and none at all fail it, the failure with
  the guest's and the board's lines. Every run starts from the check.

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

    def __init__(self, clock, tmp, crash_said=True, page_on_screen=False):
        self.clock, self.tmp, self.typed, self.typing = clock, tmp, "", False
        self.said = [b"PHONE-GUI-READY bar-t9 phone-paint 0.1.0 [kms keys shm]"]
        self.picture, self.start = lambda t: (255, 255, 255), clock.now
        self.crash_said, self.page_on_screen = crash_said, page_on_screen
        self.write()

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
            if key == "f4":
                self.typing = False
            elif key == "9" and not self.typing:
                self.typing = True
                self.say("shell.log: shell: 10:00:00.000000 foreground: com.phone.browser")
            elif key == "ret" and self.typed:
                url, self.typed, self.typing = self.typed, "", False
                self.say(f"shell.log: shell: 10:00:01.000000 web view com.phone.browser/page/page: {url}",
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


def main():
    failures = []
    selection(failures)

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
