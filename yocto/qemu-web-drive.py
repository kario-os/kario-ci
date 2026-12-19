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
         webview.log's first line must say the CPU path
  gpu    the browser's two pages; the GPU path on Mesa's software
         rasterizer (PHONE_WEBVIEW_GPU=soft)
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
# How long a page may take under TCG (softpipe paints the GPU run).
PAGE_TIME = 900 if run == "gpu" else 600
RELAY = re.compile(r"gui-[0-9a-f]{8}\.log\Z")
WEBLOG = "webview.log: "
CPU = "cpu features: "
BOARD = os.path.join("sku", "boards", "oneplus-fajita.toml")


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


def wait(what, timeout, lines=said, n=0):
    """Until more than n of the lines have what in them."""
    end = time.time() + timeout
    while time.time() < end:
        if count(lines(), what) > n:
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


def browser_open(url):
    """Opens url from the browser's address bar; once more, typed slower,
    when the Shell opened another address (a key lost under TCG)."""
    for gap in (0.3, 0.8):
        home()
        before = count(said(), "foreground: com.phone.browser")
        press("ret", gap=4)
        press("9", gap=4)
        if not wait("foreground: com.phone.browser", 120, n=before):
            return False
        settle()
        opened = count(said(), "web view com.phone.browser/page/page: ")
        type_text(url, gap)
        press("ret")
        if not wait("web view com.phone.browser/page/page: ", 120, n=opened):
            return False
        if any(l.endswith(f"web view com.phone.browser/page/page: {url}") for l in said()):
            return True
        say(f"PHONE-WEB: {run}: the browser opened {[l for l in said() if 'web view com.phone.browser/page/page: ' in l][-1].rsplit(': ', 1)[-1]}, not {url}: typed again")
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


if not wait("PHONE-GUI-READY", 1200):
    say(f"PHONE-WEB-RESULT: {run}: FAIL: PHONE-GUI-READY not seen on the console")
    sys.exit(1)
m = Monitor(mon_path)
# qemu-web.sh waits for QEMU: it must quit however this script ends.
atexit.register(m.cmd, "quit")
time.sleep(10)
ok = cpu_features()
if run == "cpu":
    ok = browser_pages() and ok
    ok = chat_article() and ok
elif run == "gpu":
    ok = browser_pages() and ok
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
if run not in ("cpu", "gpu", "crash"):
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
if run != "crash":
    for l in ended():
        say(f"PHONE-WEB: {run}: {l}")
    if run in ("cpu", "gpu") and ended():
        ok = False
for l in web_lines():
    if "debug" in l or "core" in l or "MESA" in l or "EGL" in l or "error" in l.lower():
        say(f"PHONE-WEB: {run}: webview.log: {l}")
wrong = hear()[2]
for w in wrong:
    say(f"PHONE-WEB: {run}: console: {w}")
say(f"PHONE-WEB-RESULT: {run}: {'PASS' if ok and not wrong else 'FAIL'}")
sys.exit(0 if ok and not wrong else 1)
