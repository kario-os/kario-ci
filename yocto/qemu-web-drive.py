#!/usr/bin/env python3
"""Drive one boot of the web view's device test (yocto/qemu-web.sh, make
yocto-web-test, 40-testing.md §15): press keys on the emulated USB keyboard
through the human monitor, screendump the virtio-gpu display, and read
what the Shell and the web view say on the console (gui-console's file:
the Shell's lines, and webview.log's after "webview.log: ").

The pages are the image's own phone-chatsrv's (127.0.0.1:8791, no
network): /web-test/ (a block of WEB_PAGE's colour), /web-test/form/ (a
form and an image with a square of WEB_IMAGE's colour), the chat
sample's article (an ad in ARTICLE's colour at its top) and /web-test/kario-debug-crash/. A
page counts as shown when its colour covers enough of a screendump, and
the web view has said its first frame and the end of the load; any web
process that ended, but in the crash run, fails it.

Every run first holds the guest's processor to the 6T's: gui-console's
"cpu features: " line (/proc/cpuinfo's Features) must be, word for word,
the 6T board's [cpu] features (sku/boards/oneplus-fajita.toml, which
web-test.yml's image is checked against). A QEMU whose kryo385 has a
feature the phone lacks (asimddp: SDOT and UDOT, which killed the 6T's
web process with SIGILL) fails the run with both lines.

Runs (the fourth argument):
  cpu    the browser's two pages and the article in the chat sample;
         webview.log's first line must say the CPU path. With
         PHONE_WEB_SAME=1 also SAME_PAGES in the browser, their
         screendumps (same-<page>.png) kept for gpu-dmabuf
  gpu    the browser's two pages; the GPU path on Mesa's software
         rasterizer (PHONE_WEBVIEW_GPU=soft)
  gpu-dmabuf  the GPU path on QEMU's virgl (PHONE_WEBVIEW_GPU=1), frames
         handed to phone-paint in their buffers (PHONE_WEBVIEW_DEBUG=
         handover-copy: virgl shows a plain mapping the GPU's pixels only
         after GBM mapped the buffer, which phone-webview's copy does): the
         first line names the render node with frames by DMA-BUF and none
         says "no GPU path"; SAME_PAGES as the cpu run showed them
         (PHONE_WEB_CPU_SHOTS, its directory) within frameDiff's tolerance
         (shell/webgpu_test.go); the feed scrolled, every burst's line
         composed on the GPU (frames by DMA-BUF) on that node and handed
         over; then VIEWS views opened from the browser's history and
         closed, and gui-console's web-fds lines (phone.web-fds) must not
         grow (TestWebGPUNoLeaks' rule) while the Shell and phone-paint
         hold the shown view's buffers; no view's frames went back to
         copying, and phone-paint read handed-over frames. QEMU's virgl
         failing to start skips it
  crash  the browser on the crash page (PHONE_WEBVIEW_DEBUG=crash): three
         crashes within a minute, the page's message in the Shell's
         state (its log) and on the screen in place of the page
  other  a debug run: the browser's first page, its log; only the boot
         and the console are judged. PHONE_WEB_FIRST: article (the chat
         sample's article in the browser, for an image without /web-test/),
         chat (the article in the chat), url:<address> (a site, a screendump a
         minute)

Usage: qemu-web-drive.py <console-log> <monitor-socket> <out-dir> <run>
"""
import atexit
import importlib.util
import json
import os
import re
import socket
import sys
import time
import tomllib
import zlib

_spec = importlib.util.spec_from_file_location("qemu_console", os.path.join(os.path.dirname(os.path.abspath(__file__)), "qemu-console.py"))
console = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(console)

log, mon_path, out, run = sys.argv[1:5]
HERE = os.path.dirname(os.path.abspath(__file__))
SERVER = "http://127.0.0.1:8791"
# cmd/phone-chatsrv/webtest.go's webTestColours, and the text of the ad at
# the top of examples/chat-sample/bot's article (#a33: its image box is
# below the first screen of a small view).
WEB_PAGE = (0xE9, 0x1E, 0x63)
WEB_IMAGE = (0x00, 0x96, 0x88)
ARTICLE = (0xAA, 0x33, 0x33)
ARTICLE_LEAST = 1000
# The status bar's rows, never the page's.
STATUS_ROWS = 32
# How long a page may take under TCG (softpipe paints the GPU run, virgl
# reads every frame back from the host in gpu-dmabuf).
PAGE_TIME = 900 if run in ("gpu", "gpu-dmabuf") else 600
RELAY = re.compile(r"gui-[0-9a-f]{8}\.log\Z")
WEBLOG = "webview.log: "
CPU = "cpu features: "
BOARD = os.path.join("sku", "boards", "oneplus-fajita.toml")
# gpu-dmabuf's pages, each against the cpu run's screendump: the browser's
# first and three smoothness pages that hold still (the feed's banner
# slides, the animation moves). frameDiff's tolerance (shell/webgpu_test.go):
# a channel at most SAME_MEAN apart on average, at most SAME_SHARE of the
# pixels with a channel more than SAME_FAR apart.
SAME_PAGES = (("web-test", "/web-test/"), ("comments", "/web-test/smooth/comments"),
              ("news", "/web-test/smooth/news"), ("search", "/web-test/smooth/search"))
SAME_MEAN, SAME_FAR, SAME_SHARE = 2, 48, 0.02
START = re.compile(r"pages drawn on the GPU \(composed by the GPU: (\S+) on (/dev/dri/renderD\d+), frames by DMA-BUF \(XR24, linear\)\)")
BURST = re.compile(r"view \d+: (after|without) input, \d+ frames? in .*; (?:copy [\d.]+ ms a frame|nothing copied); (composed .*)\Z")
GPU_BURST = "composed on the GPU (frames by DMA-BUF), handed over: "
# A view's count of its frames: how they went on (all handed over; or
# copied, some or all) and its buffers on the GPU.
BUFFERS = re.compile(r"view \d+: \d+ frames, (.+), (\d+) buffers on the GPU\Z")
# webview/view.c's RING: the most buffers a view's frames are handed over
# in at once, so the most a view has.
RING = 3
# Whether phone-webview hands frames over (webview/phone-webview.c's start
# lines), a view gone back to copying (view.c's view_panel), and the
# Shell's and phone-paint's refusals and reads of buffers handed over
# (shell/webview.go, paint/src/surfaces.rs).
HANDING = "phone-webview: frames handed over in their buffers where the shell takes them so"
COPYING = re.compile(r"phone-webview: frames copied, never handed over: (.*)\Z")
DEBUG_COPY = " (handed over and copied all the same: PHONE_WEBVIEW_DEBUG)"
BACK = re.compile(r"view \d+: frames copied from frame \d+")
REFUSED = re.compile(r"web view \S+: buffer \d+ refused: |phone-paint: \S+: buffer \d+( refused: |: .*; its frames not shown)")
PAINT_READ = re.compile(r"phone-paint: \S+: (\d+) handed-over frames copied, ([\d.]+) ms a frame, at most ([\d.]+) \((\d+x\d+), ")
# gpu-dmabuf's views: each opened within the Shell's webIdle (30 s) of the
# last one's close, so one web process takes them all (40 §15.4).
VIEWS = 20
FDS = "web-fds: "
# gui-console writes the Shell's and phone-paint's DMA-BUFs alone.
FDS_PROC = re.compile(r"(phone-webview|WPEWebProcess|phone-shell|phone-paint|renderer) (\d+): (?:(\d+) fds, )?(\d+) DMA-BUFs, (\d+) bytes")
# The processes that hold a shown view's buffers handed over, by their
# names: phone-paint is "renderer" where the Shell starts it by its
# lib/phone/renderer (shell/gui.go's DefaultRenderer), a link to it.
HOLDERS = ((("phone-shell",), "the Shell"), (("phone-paint", "renderer"), "phone-paint"))
HELD = {c for comms, _ in HOLDERS for c in comms}


def say(line):
    """A line of the report, on stdout and in <out-dir>/drive.txt."""
    print(line, flush=True)
    with open(os.path.join(out, "drive.txt"), "a") as f:
        f.write(line + "\n")


_heard = (None, None)


def hear():
    """gui-console's lines so far (relayed, mended where a kernel line cut
    one), the console's other lines (the kernel's), and what is wrong with
    gui-console's file."""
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
    relayed, plain, wrong = [], [], []
    c = console.Console(log, wrong.append, False)
    for ev in console.read(lines):
        if ev[0] == "other":
            plain.append(ev[2].decode(errors="replace"))
        elif ev[0] == "damaged":
            if ev[2][0] is None or RELAY.match(ev[2][1]):
                c.damaged(ev[2], ev[1], lines[ev[1]])
        else:
            p, at, _, taken = ev
            if p[0] == "line" and RELAY.match(p[1]):
                c.line(p[1], p[2], p[4], at)
                relayed.append(p[4].decode(errors="replace"))
            plain.extend(t.decode(errors="replace") for t in taken)
    c.close()
    _heard = (raw, (relayed, plain, wrong))
    return _heard[1]


def said():
    return hear()[0]


def kernel_lines():
    return hear()[1]


def web_lines():
    """webview.log's lines so far."""
    return [l.split(WEBLOG, 1)[1] for l in said() if WEBLOG in l]


def count(lines, text):
    return sum(text in l for l in lines)


# The Shell's line for each browser page it opens: each page is a node of
# the browser's "page" screen of its own (apps/browser/pages.go's nodeID).
BROWSER_OPEN = re.compile(r"web view com\.phone\.browser/page/[^ :]+: \S+$")


def browser_opens():
    """The Shell's lines opening a browser page so far, in turn."""
    return [l for l in said() if BROWSER_OPEN.search(l)]


def wait(what, timeout, lines=said, n=0):
    """Until more than n of the lines have what in them."""
    end = time.time() + timeout
    while time.time() < end:
        if count(lines(), what) > n:
            return True
        time.sleep(1)
    return False


def qemu_error():
    """runqemu's line saying why QEMU did not start, or ""."""
    return next((l.strip() for l in kernel_lines() if "runqemu - ERROR" in l), "")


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


KEYS = {":": "shift-semicolon", "/": "slash", ".": "dot", "-": "minus", "_": "shift-minus", " ": "spc"}


def press(*keys, gap=1.5):
    for k in keys:
        m.cmd(f"sendkey {k}")
        time.sleep(gap)


def type_text(text, gap=0.3):
    """text on the USB keyboard, a key at a time: what a person types on a
    9-key phone's keyboard (the Shell takes its letters as typed). The
    keyboard's digits are the 9-key pad's (a digit pressed types its
    letters), so each is held for the long press, which types the digit."""
    for ch in text:
        m.cmd(f"sendkey {KEYS.get(ch, ch)}" + (" 1500" if ch.isdigit() else ""))
        time.sleep(2 if ch.isdigit() else gap)
    time.sleep(1)


def settle(seconds=60, still=3):
    """Until the screen below the status bar has stayed the same for still
    seconds (a screen change under TCG takes seconds, a slide's frame may
    stay up for several), at most seconds."""
    end, last = time.time() + seconds, None
    while time.time() < end:
        w, h, px = screendump("settle")
        now = px[STATUS_ROWS * w * 3:]
        if now == last:
            break
        last = now
        time.sleep(still)
    for name in ("settle.png", "settle.ppm"):
        if os.path.exists(os.path.join(out, name)):
            os.remove(os.path.join(out, name))


def screendump(name):
    """(width, height, RGB bytes) of the display, also kept as name.png."""
    path = os.path.join(out, name + ".ppm")
    if os.path.exists(path):
        os.remove(path)
    m.cmd(f"screendump {path}")
    for _ in range(40):
        if os.path.exists(path) and os.path.getsize(path) > 0:
            break
        time.sleep(0.5)
    time.sleep(0.5)
    with open(path, "rb") as f:
        data = f.read()
    os.remove(path)
    head = data.split(maxsplit=3)
    w, h = int(head[1]), int(head[2])
    px = data[-w * h * 3:]
    rows = b"".join(b"\0" + px[y * w * 3:(y + 1) * w * 3] for y in range(h))
    chunk = lambda t, d: len(d).to_bytes(4, "big") + t + d + zlib.crc32(t + d).to_bytes(4, "big")
    with open(os.path.join(out, name + ".png"), "wb") as f:
        f.write(b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", w.to_bytes(4, "big") + h.to_bytes(4, "big") + b"\x08\x02\0\0\0")
                + chunk(b"IDAT", zlib.compress(rows, 6)) + chunk(b"IEND", b""))
    return w, h, px


def coloured(shot, rgb, slack=6):
    """How many pixels below the status bar are within slack of rgb."""
    w, h, px = shot
    n = 0
    for i in range(STATUS_ROWS * w * 3, len(px), 3):
        if abs(px[i] - rgb[0]) <= slack and abs(px[i + 1] - rgb[1]) <= slack and abs(px[i + 2] - rgb[2]) <= slack:
            n += 1
    return n


def colours(shot):
    """The different colours below the status bar (a blank screen has one or two)."""
    w, h, px = shot
    return len({px[i:i + 3] for i in range(STATUS_ROWS * w * 3, len(px), 3 * 7)})


def shown(name, rgb, least, loads_before):
    """Waits until the page's load finished (after loads_before) and a
    screendump has at least `least` pixels of rgb: (shown, why not)."""
    end = time.time() + PAGE_TIME
    if not wait("load finished", PAGE_TIME, web_lines, loads_before):
        shot = screendump(name)
        return False, f"no load finished in {PAGE_TIME} s; {coloured(shot, rgb)} pixels of its colour"
    n, start, told = 0, time.time(), 0
    while True:
        shot = screendump(name)
        n = coloured(shot, rgb)
        if n >= least:
            return True, f"{n} pixels of #{bytes(rgb).hex()} after {time.time() - start:.0f} s"
        if time.time() > end:
            return False, f"{n} pixels of #{bytes(rgb).hex()} (want {least}), {colours(shot)} colours on the screen"
        if time.time() - start >= 60 * (told + 1):
            told += 1
            say(f"PHONE-WEB: {run}: {name}: {told} min after the load: {n} pixels of its colour, {colours(shot)} colours on the screen")
        time.sleep(10)


def ended():
    """webview.log's lines of web processes that ended (not the line that
    says the view stopped reloading)."""
    return [l for l in web_lines() if "the web process ended: " in l]


def result(name, ok, why):
    say(f"PHONE-WEB: {run}: {name}: {'ok' if ok else 'FAILED'}: {why}")
    return ok


def cpu_features():
    """gui-console's line of the guest's /proc/cpuinfo Features, word for
    word the board's [cpu] features."""
    with open(os.path.join(HERE, "..", BOARD), "rb") as f:
        want = tomllib.load(f)["cpu"]["features"]
    board = f"the board's ({BOARD}): {' '.join(want)}"
    if not wait(CPU, 60):
        return result("cpu features", False, f"no \"{CPU.strip()}\" line on the console (an image whose gui-console does not print it, "
                      f"one before 2026-12-12); {board}")
    got = next(l for l in said() if CPU in l).split(CPU, 1)[1].split()
    if got == want:
        return result("cpu features", True, f"{' '.join(got)} (the board's, {BOARD})")
    why = [f"the guest's: {' '.join(got)}", board]
    more, less = [w for w in got if w not in want], [w for w in want if w not in got]
    if more:
        why.append(f"the guest has {' '.join(more)}, the board does not")
    if less:
        why.append(f"the board has {' '.join(less)}, the guest does not")
    if not more and not less:
        why.append("the same words in another order")
    return result("cpu features", False, "; ".join(why))


def home():
    press("f4", "f4")
    time.sleep(3)


# What the drive typed last into the browser's address field, which keeps it
# while the browser's first screen stays (a page opened and closed over it).
field = ""


def browser_open(url):
    """Opens url from the browser's address bar, its last address
    backspaced away first; once more, typed slower, when the Shell opened
    another address (a key lost under TCG), that page closed first."""
    global field
    for gap in (0.3, 0.8):
        home()
        before = count(said(), "foreground: com.phone.browser")
        press("ret", gap=4)
        press("9", gap=4)
        if not wait("foreground: com.phone.browser", 120, n=before):
            return False
        settle()
        press(*["backspace"] * len(field), gap=0.3)
        opened = len(browser_opens())
        type_text(url, gap)
        field = url
        press("ret")
        if not wait("web view", 120, browser_opens, n=opened):
            return False
        now = browser_opens()[opened:]
        if any(l.endswith(f": {url}") for l in now):
            return True
        say(f"PHONE-WEB: {run}: the browser opened {now[-1].rsplit(': ', 1)[-1]}, not {url}: typed again")
        close_page()
    return False


def browser_pages():
    ok = True
    loads = count(web_lines(), "load finished")
    if not browser_open(SERVER + "/web-test/"):
        return result("browser page", False, "the browser did not open the address")
    got, why = shown("browser-page", WEB_PAGE, 20000, loads)
    ok = result("browser page", got, why) and ok
    loads = count(web_lines(), "load finished")
    # The page's one link, then OK on it.
    press("down", gap=5)
    press("ret")
    got, why = shown("browser-form", WEB_IMAGE, 4000, loads)
    return result("browser form and image", got, why) and ok


def chat_article():
    """Zhang San is sent the article's address, which he says back (a
    keyboard's letters go in as they are, not through pinyin, on a 9-key
    machine), and the link in his reply is opened in the chat's web view
    (w)."""
    home()
    before = count(said(), "foreground: com.example.chat")
    press("ret", gap=4)
    press("4", gap=4)
    if not wait("foreground: com.example.chat", 120, n=before):
        return result("chat article", False, "the chat did not open")
    settle(90, 8)
    press("down", gap=5)
    settle(30, 8)
    list_shown = screendump("chat-0-list")[2]
    press("ret", gap=10)
    settle(120, 8)
    if screendump("chat-1-chat")[2] == list_shown:
        return result("chat article", False, "Zhang San's chat did not open (chat-*.png)")
    type_text(SERVER + "/article", 0.6)
    settle(30, 8)
    screendump("chat-2-typed")
    press("ret")
    # The reply comes back through the push gateway.
    time.sleep(30)
    settle(90, 8)
    screendump("chat-3-reply")
    loads = count(web_lines(), "load finished")
    press("up", gap=5)
    settle(30, 8)
    press("w")
    if not wait("/article", 120, lambda: [l for l in said() if "web view com.example.chat/" in l]):
        screendump("chat-4-no-web-view")
        return result("chat article", False, "no web view of the article opened (chat-*.png)")
    got, why = shown("chat-article", ARTICLE, ARTICLE_LEAST, loads)
    return result("chat article", got, why)


def crash_page():
    """Three crashes within a minute, then the page's message, in the
    device's language (webview/locale), in place of the page."""
    with open(os.path.join(HERE, "..", "webview", "locale", "zh-Hans.json")) as f:
        cat = json.load(f)
    message = cat["This page crashed repeatedly"] + cat[": "] + cat["Reloading stopped."]
    url = SERVER + "/web-test/kario-debug-crash/"
    if not browser_open(url):
        return result("crash page", False, "the browser did not open the address")
    if not wait("not reloaded: the web process ended 3 times within a minute", 300, web_lines):
        return result("crash page", False, f"no third crash in 300 s ({len(ended())} web processes ended)")
    told = wait(f"in place of the page: {message}", 60)
    time.sleep(20)
    shot = screendump("crash-message")
    page, kinds = coloured(shot, WEB_PAGE), colours(shot)
    crashes = len(ended())
    ok = told and crashes == 3 and page == 0 and kinds > 2
    return result("crash page", ok, f"{crashes} crashes; the Shell {'shows' if told else 'does NOT show'} the message in place of the page; "
                  f"the screen has {page} pixels of the page and {kinds} colours")


FROZEN = "web process for com.phone.browser: frozen without a page"


def close_page():
    """Back until the browser's page closed, which the Shell's line of its
    web process frozen without a page says; a page with a history goes
    back in it first."""
    for _ in range(3):
        frozen = count(said(), FROZEN)
        press("esc", gap=3)
        if wait(FROZEN, 30, n=frozen):
            return True
    return result("page closed", False, "Back three times, and the Shell did not freeze the browser's web process")


def read_png(path):
    """(width, height, RGB bytes) of a screendump's PNG (screendump():
    8-bit RGB, no row filtered)."""
    with open(path, "rb") as f:
        data = f.read()
    pos, w, h, idat = 8, 0, 0, b""
    while pos + 8 <= len(data):
        n = int.from_bytes(data[pos:pos + 4], "big")
        kind, body = data[pos + 4:pos + 8], data[pos + 8:pos + 8 + n]
        if kind == b"IHDR":
            w, h = int.from_bytes(body[:4], "big"), int.from_bytes(body[4:8], "big")
        elif kind == b"IDAT":
            idat += body
        pos += 12 + n
    rows, row = zlib.decompress(idat), w * 3 + 1
    return w, h, b"".join(rows[y * row + 1:(y + 1) * row] for y in range(h))


def frame_diff(a, b):
    """shell/webgpu_test.go's frameDiff of two screendumps below the status
    bar: a channel's mean difference, the share of pixels with a channel
    more than SAME_FAR apart, the largest difference."""
    w = a[0]
    pa, pb = a[2][STATUS_ROWS * w * 3:], b[2][STATUS_ROWS * w * 3:]
    total = far = most = 0
    for i in range(0, len(pa) - 2, 3):
        d0, d1, d2 = abs(pa[i] - pb[i]), abs(pa[i + 1] - pb[i + 1]), abs(pa[i + 2] - pb[i + 2])
        total += d0 + d1 + d2
        worst = max(d0, d1, d2)
        far += worst > SAME_FAR
        most = max(most, worst)
    px = len(pa) // 3
    return total / (3 * px), far / px, most


def same(name, shot):
    """(ok, why): shot against the cpu run's screendump of page name."""
    ref = os.environ.get("PHONE_WEB_CPU_SHOTS", "")
    if not ref:
        return False, "no cpu run before this one to compare with (WEB_RUNS='cpu gpu-dmabuf')"
    path = os.path.join(ref, f"same-{name}.png")
    if not os.path.exists(path):
        return False, f"the cpu run kept no {path}"
    cpu = read_png(path)
    if cpu[:2] != shot[:2]:
        return False, f"the cpu run's screen is {cpu[0]}x{cpu[1]}, this one {shot[0]}x{shot[1]}"
    mean, share, most = frame_diff(cpu, shot)
    return mean <= SAME_MEAN and share <= SAME_SHARE, (
        f"against the cpu run's: a channel {mean:.2f} apart on average (at most {SAME_MEAN}), {100 * share:.2f}% of pixels "
        f"more than {SAME_FAR} apart (at most {100 * SAME_SHARE:.0f}%), {most} at most")


def same_pages():
    """SAME_PAGES in the browser, each screendumped once its load finished
    and the screen held still, as same-<page>.png, then closed: the cpu
    run's kept for gpu-dmabuf, gpu-dmabuf's against them. A screendump
    with the pixels of an earlier page's is not that page (phone-paint
    drew an earlier view's frame in its place): it fails and is not kept."""
    ok, seen = True, {}
    for name, path in SAME_PAGES:
        loads = count(web_lines(), "load finished")
        if not browser_open(SERVER + path):
            ok = result(f"page {name}", False, "the browser did not open the address") and ok
            continue
        if not wait("load finished", PAGE_TIME, web_lines, loads):
            ok = result(f"page {name}", False, f"no load finished in {PAGE_TIME} s") and ok
        else:
            # The pictures come after the load.
            time.sleep(20)
            settle(120, 8)
            shot = screendump("same-" + name)
            earlier = seen.setdefault(shot[2], name)
            if earlier != name:
                os.remove(os.path.join(out, f"same-{name}.png"))
                ok = result(f"page {name}", False, f"the screen still shows the {earlier} page (the same pixels)") and ok
            elif run == "cpu":
                ok = result(f"page {name}", colours(shot) > 2, f"kept for gpu-dmabuf; {colours(shot)} colours on the screen") and ok
            else:
                ok = result(f"same pixels: {name}", *same(name, shot)) and ok
        ok = close_page() and ok
    return ok


def frames_verdict(lines):
    """(ok, why) of webview.log's lines: the start line names a render node
    with frames by DMA-BUF; every burst's line says composed on the GPU
    (frames by DMA-BUF) and handed over, with a web process holding that
    node, one of them after input; no view had more than RING buffers on
    the GPU."""
    start = next((m for m in map(START.search, lines) if m), None)
    if not start:
        return False, "no start line names a render node with frames by DMA-BUF"
    node = start.group(2)
    bursts = [m for m in map(BURST.search, lines) if m]
    off = [m.group(0) for m in bursts if not m.group(2).startswith(GPU_BURST) or f" has {node} open (" not in m.group(2)]
    after = [m for m in bursts if m.group(1) == "after"]
    most = max((int(m.group(2)) for m in map(BUFFERS.search, lines) if m), default=0)
    why = [f"{len(bursts)} bursts' lines, {len(after)} after input, on {node}"]
    if off:
        why.append(f"{len(off)} not composed on the GPU (frames by DMA-BUF) and handed over on {node}, the first: {off[0]}")
    elif after:
        why.append(f"the last after input: {after[-1].group(0)}")
    if not after:
        why.append("none after input")
    why.append(f"at most {most} buffers on the GPU a view (at most {RING})")
    return bool(bursts) and not off and bool(after) and most <= RING, "; ".join(why)


def handover_verdict(web, said):
    """(ok, why) of gpu-dmabuf's whole run, webview.log's lines and the
    Shell's and phone-paint's: every phone-webview hands its frames over
    (or, where a plain mapping of a buffer does not show the GPU's pixels,
    as handover-copy asks); every view's count of its frames says all
    handed over; none went back to copying; neither the Shell nor
    phone-paint refused or could not read a buffer; phone-paint read
    handed-over frames."""
    wrong = []
    starts = [l for l in web if HANDING in l or COPYING.search(l)]
    if not starts:
        wrong.append("no line of phone-webview's says whether it hands frames over")
    for l in starts:
        if HANDING not in l and not l.endswith(DEBUG_COPY):
            wrong.append(f"phone-webview copies its frames, never hands them over: {COPYING.search(l).group(1)}")
    counts = [m for m in map(BUFFERS.search, web) if m]
    copied = [m.group(0) for m in counts if m.group(1) != "all handed over"]
    if copied:
        wrong.append(f"{len(copied)} of {len(counts)} views' counts of frames not all handed over, the first: {copied[0]}")
    back = [l for l in web if BACK.search(l)]
    if back:
        wrong.append(f"{len(back)} views went back to copying, the first: {back[0]}")
    refused = [l for l in said if REFUSED.search(l)]
    if refused:
        wrong.append(f"{len(refused)} buffers refused or not read, the first: {refused[0]}")
    reads = [m for m in map(PAINT_READ.search, said) if m]
    if not reads:
        wrong.append("phone-paint read no handed-over frame")
    why = []
    if starts and not wrong:
        why.append("phone-webview hands frames over" if HANDING in starts[0] else
                   f"phone-webview hands frames over as handover-copy asks ({COPYING.search(starts[0]).group(1)[:-len(DEBUG_COPY)]})")
    why.append(f"{len(counts)} views' counts of frames, {len(counts) - len(copied)} all handed over")
    if reads:
        top = max(reads, key=lambda m: int(m.group(1)))
        why.append(f"phone-paint read handed-over frames in {len(reads)} lines, the most {top.group(1)} in a view, {top.group(2)} ms a frame, "
                   f"at most {max(float(m.group(3)) for m in reads):.2f} ({top.group(4)})")
    return not wrong, "; ".join(wrong + why)


def frame_lines():
    """The feed (its banner slides) after its load, then scrolled with the
    keys: frames_verdict on webview.log so far."""
    loads = count(web_lines(), "load finished")
    if not browser_open(SERVER + "/web-test/smooth/feed"):
        return result("frame lines", False, "the browser did not open the feed")
    if not wait("load finished", PAGE_TIME, web_lines, loads):
        got, why = False, f"the feed: no load finished in {PAGE_TIME} s"
    else:
        time.sleep(30)
        press("down", "down", "down", "down", "down", gap=3)
        time.sleep(30)
        got, why = frames_verdict(web_lines())
    closed = close_page()
    return result("frame lines", got, why) and closed


def web_fds():
    """gui-console's last web-fds line (phone.web-fds): {(comm, pid):
    (descriptors, DMA-BUFs, their bytes)}, the Shell's and phone-paint's
    descriptors 0 (not written)."""
    last = [l.split(FDS, 1)[1] for l in said() if FDS in l]
    return {(m.group(1), int(m.group(2))): (int(m.group(3) or 0), int(m.group(4)), int(m.group(5)))
            for m in FDS_PROC.finditer(last[-1] if last else "")}


def fds_text(sample):
    order = ("phone-webview", "WPEWebProcess", "phone-shell", "phone-paint", "renderer")
    return "; ".join(f"{c} {pid}: " + (f"{n} fds, " if c not in HELD else "") + f"{d} DMA-BUFs, {b} bytes"
                     for (c, pid), (n, d, b) in sorted(sample.items(), key=lambda kv: (order.index(kv[0][0]), kv[0][1]))) or "none"


def highest(samples):
    """web-fds samples as one: each process's highest counts in them."""
    out = {}
    for s in samples:
        for k, v in s.items():
            out[k] = tuple(map(max, out.get(k, v), v))
    return out


def leak_verdict(base, final, lines):
    """(ok, why): TestWebGPUNoLeaks' rule on web-fds with a page shown, base
    at the start and final at the end: the same one phone-webview, its
    DMA-BUFs (its GBM buffers, one each) not more unless within a view's
    RING (a view's frames are handed over in 1 to RING buffers, so views
    differ), the web processes' together not more, the descriptors of it
    and of each web process in both at most 3 more; no view had more than
    RING buffers on the GPU. The Shell and phone-paint hold the shown
    view's buffers, 1 to RING of them, at the start and at the end. why has
    both and what is wrong."""
    def of(sample, *comms):
        return {pid: v for (c, pid), v in sample.items() if c in comms}

    grew, held = [], []
    bv, fv = of(base, "phone-webview"), of(final, "phone-webview")
    if len(bv) != 1 or bv.keys() != fv.keys():
        grew.append(f"phone-webview {sorted(bv)} first, {sorted(fv)} last: not one process throughout")
    for pid in bv.keys() & fv.keys():
        (n0, d0, b0), (n1, d1, b1) = bv[pid], fv[pid]
        if d1 > max(d0, RING):
            grew.append(f"phone-webview's DMA-BUFs (its GBM buffers) {d0} to {d1}, {b0} to {b1} bytes")
        if n1 > n0 + 3:
            grew.append(f"phone-webview's descriptors {n0} to {n1}")
    bw, fw = of(base, "WPEWebProcess"), of(final, "WPEWebProcess")
    d0, d1 = sum(v[1] for v in bw.values()), sum(v[1] for v in fw.values())
    if d1 > d0:
        grew.append(f"the web processes' DMA-BUFs {d0} to {d1} ({len(bw)} processes first, {len(fw)} last)")
    for pid in sorted(bw.keys() & fw.keys()):
        if fw[pid][0] > bw[pid][0] + 3:
            grew.append(f"web process {pid}'s descriptors {bw[pid][0]} to {fw[pid][0]}")
    for comms, who in HOLDERS:
        h0, h1 = sum(v[1] for v in of(base, *comms).values()), sum(v[1] for v in of(final, *comms).values())
        if not 1 <= h0 <= RING or not 1 <= h1 <= RING:
            held.append(f"{who} held {h0} DMA-BUFs with views 2 and 3 shown and {h1} with views {VIEWS} and {VIEWS + 1}, "
                        f"not the shown view's 1 to {RING} handed over")
    most = max((int(m.group(2)) for m in map(BUFFERS.search, lines) if m), default=None)
    if most is not None and most > RING:
        grew.append(f"a view had {most} buffers on the GPU")
    why = (f"views 2 and 3 shown, each process's highest: {fds_text(base)}; views {VIEWS} and {VIEWS + 1}: {fds_text(final)}; "
           + (f"at most {most} buffers on the GPU a view" if most is not None else "no view's buffer line"))
    if not bw.keys() & fw.keys():
        why += "; no web process in both"
    return not grew and not held, (f"grew: {'; '.join(grew)}; " if grew else "") + "".join(f"{h}; " for h in held) + why


def views():
    """VIEWS views of /web-test/ closed (Back) and each opened again from
    the browser's history (its first item), within the Shell's webIdle:
    web-fds after each close and with each next page shown, and
    leak_verdict on the first two and the last two with a page shown, each
    process's highest in them: WebKit's web processes take turns with the
    views, the one showing the page holding a few descriptors more."""
    loads = count(web_lines(), "load finished")
    if not browser_open(SERVER + "/web-test/"):
        return result("views", False, "the browser did not open the address")
    if not wait("load finished", PAGE_TIME, web_lines, loads):
        return result("views", False, f"no load finished in {PAGE_TIME} s")
    time.sleep(10)
    shown, closed = [], []
    for k in range(1, VIEWS + 1):
        if not close_page():
            return result("views", False, f"view {k} did not close")
        time.sleep(6)
        closed.append(web_fds())
        opened, loads = len(browser_opens()), count(web_lines(), "load finished")
        press("down", gap=2)
        press("ret")
        if not wait("web view", 60, browser_opens, n=opened) or not wait("load finished", PAGE_TIME, web_lines, loads):
            return result("views", False, f"view {k + 1} did not open from the history")
        time.sleep(10)
        shown.append(web_fds())
        say(f"PHONE-WEB: {run}: view {k} closed: {fds_text(closed[-1])}; view {k + 1} shown: {fds_text(shown[-1])}")
    got, why = leak_verdict(highest(shown[:2]), highest(shown[-2:]), web_lines())
    return result(f"{VIEWS} views opened and closed", got, f"{why}; right after the first close: {fds_text(closed[0])}, the last: {fds_text(closed[-1])}")


if not wait("PHONE-GUI-READY", 1200, lambda: said() + ["PHONE-GUI-READY"] * bool(qemu_error())) or qemu_error():
    say(f"PHONE-WEB-RESULT: {run}: FAIL: {qemu_error() or 'PHONE-GUI-READY not seen on the console'}")
    sys.exit(1)
m = Monitor(mon_path)
# qemu-web.sh waits for QEMU: it must quit however this script ends.
atexit.register(m.cmd, "quit")
time.sleep(10)
ok = cpu_features()
if run == "cpu":
    ok = browser_pages() and ok
    if os.environ.get("PHONE_WEB_SAME"):
        ok = close_page() and ok
        ok = same_pages() and ok
    ok = chat_article() and ok
elif run == "gpu":
    ok = browser_pages() and ok
elif run == "gpu-dmabuf":
    stopped = [l.strip() for l in kernel_lines() if "virgl could not be initialized" in l]
    if stopped:
        say(f"PHONE-WEB-RESULT: {run}: SKIP: QEMU's virgl did not start on {os.environ.get('PHONE_WEB_GL') or 'the host'}: {stopped[0]}")
        sys.exit(0)
    say(f"PHONE-WEB: {run}: GL on {os.environ.get('PHONE_WEB_GL') or 'the host'}")
    for l in kernel_lines():
        if "virtio_gpu" in l or "[drm] features:" in l:
            say(f"PHONE-WEB: {run}: kernel: {l.strip()}")
    ok = same_pages() and ok
    ok = frame_lines() and ok
    ok = views() and ok
elif run == "crash":
    ok = crash_page() and ok
elif os.environ.get("PHONE_WEB_FIRST") == "chat":
    got = chat_article()
elif os.environ.get("PHONE_WEB_FIRST", "").startswith("url:"):
    # A site of the web (a debug run whose machine reaches it): its first
    # minutes, a screendump a minute.
    address = os.environ["PHONE_WEB_FIRST"][4:]
    browser_open(address)
    for minute in range(1, 11):
        time.sleep(60)
        shot = screendump(f"site-{minute}")
        say(f"PHONE-WEB: {run}: {address}: {minute} min: {colours(shot)} colours on the screen; "
            f"{count(web_lines(), 'load finished')} loads finished, {len(ended())} web processes ended")
        if count(web_lines(), "not reloaded"):
            break
else:
    # PHONE_WEB_FIRST=article: the article in the browser, for an image whose
    # phone-chatsrv has no /web-test/ (one before 2026-12-03).
    path, rgb, least = ("/article", ARTICLE, ARTICLE_LEAST) if os.environ.get("PHONE_WEB_FIRST") == "article" else ("/web-test/", WEB_PAGE, 20000)
    loads = count(web_lines(), "load finished")
    browser_open(SERVER + path)
    got, why = shown("browser-page", rgb, least, loads)
    say(f"PHONE-WEB: {run}: browser page: {'shown' if got else 'not shown'}: {why}")
if run not in ("cpu", "gpu", "gpu-dmabuf", "crash"):
    # A crash's core takes a while to be written, then to come out.
    if ended() and "core" in os.environ.get("PHONE_WEB_ENV", ""):
        wait("web-cores: on ", 300)
    for l in said():
        if "web-cores: " in l:
            say(f"PHONE-WEB: {run}: {l}")
    for l in kernel_lines():
        if "fatal signal" in l or "unhandled" in l or " pc : " in l or " lr : " in l:
            say(f"PHONE-WEB: {run}: kernel: {l.strip()}")
first = next((l for l in web_lines() if "pages drawn on the" in l), "")
say(f"PHONE-WEB: {run}: {first or 'no phone-webview line in webview.log'}")
want = {"cpu": "pages drawn on the CPU (composed by Mesa's software rasterizer)",
        "gpu": "pages drawn on the GPU (composed by Mesa's software rasterizer)"}.get(run)
if want:
    ok = result("path", want in first, want) and ok
if run == "gpu-dmabuf":
    nogpu = [l for l in web_lines() if "no GPU path" in l]
    why = nogpu[0] if nogpu else "pages drawn on the GPU (composed by the GPU: <driver> on <render node>, frames by DMA-BUF (XR24, linear))"
    ok = result("path", bool(START.search(first)) and not nogpu, why) and ok
    ok = result("handover", *handover_verdict(web_lines(), said())) and ok
if run != "crash":
    for l in ended():
        say(f"PHONE-WEB: {run}: {l}")
    if run in ("cpu", "gpu", "gpu-dmabuf") and ended():
        ok = False
for l in web_lines():
    if "debug" in l or "core" in l or "MESA" in l or "EGL" in l or "error" in l.lower() or "GPU path" in l:
        say(f"PHONE-WEB: {run}: webview.log: {l}")
wrong = hear()[2]
for w in wrong:
    say(f"PHONE-WEB: {run}: console: {w}")
say(f"PHONE-WEB-RESULT: {run}: {'PASS' if ok and not wrong else 'FAIL'}")
sys.exit(0 if ok and not wrong else 1)
