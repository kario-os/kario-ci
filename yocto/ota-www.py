#!/usr/bin/env python3
"""Serves a directory over HTTP with byte ranges, for the system update test
(qemu-ota.sh): RAUC streams a bundle with range requests, which
`python3 -m http.server` does not answer. Each request is logged as
"SENT <path> <bytes> <first byte>", so the test can tell how much of a
bundle an (adaptive) install downloaded, and which parts it read twice. POST /report keeps phones' install reports in
reports.jsonl as sent (phone-ota-verify checks them); with OTA_REPORT_TO it
hands them to that update server instead.

A file .outage in DIR, "<path> <bytes> <seconds>", is a network outage:
once that many bytes of <path> were sent after the file was written, the
connection drops in the middle of a response, and every request for the
path gets no answer for that many seconds (logged "OUTAGE <path>").
"<path> @<offset> <seconds>" drops it once a response reaches that byte
of <path> instead, whatever was sent before: the applier's own read of the
payload, where the bundle's other reads come first or lie elsewhere.
"<path> @<offset> <seconds> asked <n>" waits for a request for
/.outage<path> (ota-test's install-canapply, as the hook is about to ask
can-apply for the payload's format; logged "ASKED <path>"), then drops the
n-th response from then on to reach that byte: can-apply's read of the
payload's header, where its read of the image's superblock may reach the
same byte first.

A request for /.stall<path> (ota-test's install-stall) is a server gone
silent: the next range of <path> to send a piece within ASKED seconds
sends nothing more, its connection kept open until the client closes it
(logged "STALL <path>", with the time); the ranges after it are answered
as ever. /.hold<path> has that range wait HOLD seconds instead, then go on
(logged "HOLD <path>"): a response under way while the phone's address
changes. /.mute<path> has that range and every one of <path> after it go
silent as a stalled one does, for MUTE seconds from the first (each logged
"MUTE <path>"), then answered as ever: a server silent for longer than the
kernel's timeout for a network block device's request (300 s as RAUC sets
it), back before the Shell's retry (its question 15 s, then 30 s).
OTA_RATE=<bytes a second> sends each range no faster, so that the phone
sees a download under way.

    [OTA_REPORT_TO=http://host:port] [OTA_RATE=n] ota-www.py PORT DIR
"""

import http.server
import os
import re
import select
import sys
import threading
import time
import urllib.error
import urllib.request

REPORT_TO = os.environ.get("OTA_REPORT_TO")
RATE = int(os.environ.get("OTA_RATE", "0"))
HOLD = 10
ASKED = 30
MUTE = 330
# The update server is on this machine; a proxy from the environment must not see it.
DIRECT = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def forward(body):
    req = urllib.request.Request(REPORT_TO + "/report", data=body, headers={"Content-Type": "application/json"})
    try:
        with DIRECT.open(req, timeout=10) as res:
            print("REPORT %d" % res.status, flush=True)
            return res.status
    except urllib.error.HTTPError as e:
        print("REPORT %d %s" % (e.code, e.read().decode(errors="replace").strip()), flush=True)
        return e.code
    except OSError as e:
        print("REPORT unreachable: %s" % e, flush=True)
        return 502


class Outage:
    """The outage .outage describes: bytes sent since it was written (or
    the byte of the file it comes at), and when the network went; for one
    that waits to be asked, whether it was and how many responses reached
    the byte since."""

    lock = threading.Lock()
    key = None
    sent = 0
    since = None
    asked = False
    reached = 0

    @classmethod
    def spec(cls, root, path):
        """(bytes or offset, seconds, whether it is an offset, the response
        to reach the offset that drops, 0 for the first without asking)."""
        try:
            f = os.path.join(root, ".outage")
            words = open(f).read().split()
            key = (os.stat(f).st_mtime_ns, words[0])
            at = words[1].startswith("@")
            after, seconds = int(words[1].lstrip("@")), int(words[2])
            nth = 0
            if len(words) > 3:
                if words[3] != "asked" or not at:
                    return None
                nth = int(words[4])
        except (OSError, IndexError, ValueError):
            return None
        if words[0] != path:
            return None
        with cls.lock:
            if cls.key != key:
                cls.key, cls.sent, cls.since, cls.asked, cls.reached = key, 0, None, False, 0
        return after, seconds, at, nth

    @classmethod
    def ask(cls, root, path):
        """The phone's request for /.outage<path>: an outage that waits for
        it counts the responses that reach its byte from now on."""
        s = cls.spec(root, path)
        if s is None or not s[3]:
            return
        with cls.lock:
            cls.asked, cls.reached = True, 0
        print("ASKED %s" % path, flush=True)

    @classmethod
    def down(cls, root, path):
        s = cls.spec(root, path)
        with cls.lock:
            return s is not None and cls.since is not None and time.monotonic() - cls.since < s[1]

    @classmethod
    def room(cls, root, path, off, n):
        """How much of the n bytes at off goes out before the network goes."""
        s = cls.spec(root, path)
        if s is None:
            return n
        after, seconds, at, nth = s
        with cls.lock:
            if cls.since is not None:
                return n if time.monotonic() - cls.since >= seconds else 0
            if at:
                if not off <= after < off + n:
                    return n
                if nth:
                    if not cls.asked:
                        return n
                    cls.reached += 1
                    if cls.reached < nth:
                        return n
                k = after - off
            elif cls.sent + n < after:
                cls.sent += n
                return n
            else:
                k = max(0, after - cls.sent)
            cls.sent, cls.since = after, time.monotonic()
            return k


class Stall:
    """The paths whose next range goes silent (/.stall<path>) or waits a
    while (/.hold<path>), if it comes within ASKED seconds; whose ranges
    from the next one go silent for MUTE seconds (/.mute<path>)."""

    lock = threading.Lock()
    asked = {}
    muted = {}

    @classmethod
    def ask(cls, path, how):
        with cls.lock:
            cls.asked[path] = how, time.monotonic()

    @classmethod
    def take(cls, path):
        now = time.monotonic()
        with cls.lock:
            how, at = cls.asked.pop(path, (None, 0))
            if now - at >= ASKED:
                how = None
            if how == "mute":
                cls.muted[path] = now
            elif path in cls.muted and now - cls.muted[path] < MUTE:
                how = "mute"
        return how


class Handler(http.server.SimpleHTTPRequestHandler):
    protocol_version = "HTTP/1.1"  # keep-alive: a streamed install makes many small requests
    left = None  # bytes of the range still to send; None: the whole body
    first = 0

    def send_head(self):
        if self.path.startswith(("/.stall/", "/.hold/", "/.mute/", "/.outage/")):
            how, path = self.path[2:].split("/", 1)
            if how == "outage":
                Outage.ask(self.directory, "/" + path)
            else:
                Stall.ask("/" + path, how)
            self.send_response(204)
            self.send_header("Content-Length", "0")
            self.end_headers()
            return None
        if Outage.down(self.directory, self.path):
            print("OUTAGE %s" % self.path, flush=True)
            self.close_connection = True
            return None
        path = self.translate_path(self.path)
        if os.path.isdir(path):
            return super().send_head()
        try:
            f = open(path, "rb")
        except OSError:
            self.send_error(404)
            return None
        size = os.fstat(f.fileno()).st_size
        m = re.fullmatch(r"bytes=(\d*)-(\d*)", self.headers.get("Range", ""))
        start, end = 0, size - 1
        if m and m.group(1):
            start = int(m.group(1))
            end = min(int(m.group(2)), size - 1) if m.group(2) else size - 1
        elif m and m.group(2):
            start = max(0, size - int(m.group(2)))
        if m and (start > end or start >= size):
            f.close()
            self.send_response(416)
            self.send_header("Content-Range", "bytes */%d" % size)
            self.end_headers()
            return None
        self.send_response(206 if m else 200)
        self.send_header("Content-Type", self.guess_type(path))
        self.send_header("Content-Length", str(end - start + 1))
        self.send_header("Accept-Ranges", "bytes")
        if m:
            self.send_header("Content-Range", "bytes %d-%d/%d" % (start, end, size))
        self.end_headers()
        f.seek(start)
        self.left, self.first = end - start + 1, start
        return f

    def copyfile(self, src, dst):
        sent = 0
        if self.left is None:
            while chunk := src.read(1 << 16):
                dst.write(chunk)
                sent += len(chunk)
        else:
            while self.left > 0:
                how = Stall.take(self.path)
                if how == "hold":
                    self.log_message("HOLD %s after %d bytes of the range from %d", self.path, sent, self.first)
                    time.sleep(HOLD)
                elif how:
                    print("SENT %s %d %d" % (self.path, sent, self.first), flush=True)
                    self.log_message("%s %s after %d bytes of the range from %d", how.upper(), self.path, sent, self.first)
                    self.close_connection = True
                    select.select([self.connection], [], [], 3600)
                    raise ConnectionAbortedError("the server went silent")
                chunk = src.read(min(self.left, 1 << 16))
                if not chunk:
                    break
                k = Outage.room(self.directory, self.path, self.first + sent, len(chunk))
                dst.write(chunk[:k])
                self.left -= k
                sent += k
                if RATE:
                    time.sleep(k / RATE)
                if k < len(chunk):
                    print("SENT %s %d %d" % (self.path, sent, self.first), flush=True)
                    print("OUTAGE %s" % self.path, flush=True)
                    self.close_connection = True
                    raise ConnectionAbortedError("the network went")
        print("SENT %s %d %d" % (self.path, sent, self.first), flush=True)


class ReportHandler(Handler):
    """POST /report: a phone's outcome of an install, kept one per line in
    reports.jsonl."""

    def do_POST(self):
        if self.path.rstrip("/").endswith("/report"):
            body = self.rfile.read(min(int(self.headers.get("Content-Length", 0)), 8192))
            if REPORT_TO:
                code = forward(body)
            else:
                with open(os.path.join(self.directory, "reports.jsonl"), "ab") as fh:
                    fh.write(body.strip() + b"\n")
                code = 204
            self.send_response(code)
            self.send_header("Content-Length", "0")
            self.end_headers()
            return
        self.send_error(404)


class Server(http.server.ThreadingHTTPServer):
    def handle_error(self, request, client_address):
        if not isinstance(sys.exc_info()[1], ConnectionAbortedError):
            super().handle_error(request, client_address)


def main():
    port, root = int(sys.argv[1]), sys.argv[2]
    server = Server(("", port), lambda *a: ReportHandler(*a, directory=root))
    server.serve_forever()


if __name__ == "__main__":
    main()
