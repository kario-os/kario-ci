#!/usr/bin/env python3
"""fajita-flash.sh backup's copy (39-oneplus-6t.md §3.5): the partitions of
a phone started once with phone.backup=read, read over the USB serial port
its initramfs then brings up (backup-read, whose protocol this speaks).

    fajita-backup.py PORT SERIAL DIR NAME=BYTES...

PORT: the phone's serial port (udev's /dev/serial/by-id/usb-Kario_Kario_
backup_<serial>-if00). SERIAL: the serial number fastboot gave. DIR: where
each NAME goes, as NAME.img (gpt-<disk>: gpt-<disk>.bin), written once it
checks out. BYTES: its size as the bootloader reports it (24576 for a GPT).
The phone must say this serial number, serve every NAME, and send each one
whole, BYTES bytes, with the SHA-256 of a second read on the phone, which
the copy must have; one that falls short or differs is asked for again
(each request with a new token: what is left of an earlier answer is
passed over), three times at most. Whatever happens once the phone has
answered, it is then asked to restart into the bootloader and its answer
waited for. A line on standard output for each copy; exit status 1, with
why, when not every NAME was copied.
"""
import errno
import fcntl
import hashlib
import os
import re
import secrets
import select
import sys
import termios
import time

TRIES = 3
# Seconds: the port opened at last (ModemManager may hold it while it
# probes it for a modem); the phone answering hello; the longest a phone
# sending nothing is waited for; the longest anything is.
OPEN_WAIT = 60
HELLO_WAIT = 10
QUIET = 30
LONGEST = 900


class Bad(Exception):
    pass


class Port:
    """The phone's end of the cable: raw (no echo, no CR LF, no flow
    control), lines and bytes read as they come."""

    def __init__(self, path):
        self.path = path
        deadline = time.monotonic() + OPEN_WAIT
        while True:
            try:
                self.fd = os.open(path, os.O_RDWR | os.O_NOCTTY | os.O_NONBLOCK)
                break
            except OSError as e:
                if e.errno == errno.EACCES:
                    raise Bad(f"{path}: permission denied (the group dialout opens it: sudo usermod -aG dialout $USER, "
                              "then log in again)") from None
                if e.errno != errno.EBUSY or time.monotonic() > deadline:
                    raise Bad(f"{path}: {e.strerror}" + (" (ModemManager probing it? sudo systemctl stop ModemManager "
                                                         "while the backup runs)" if e.errno == errno.EBUSY else "")) from None
                time.sleep(1)
        try:
            fcntl.ioctl(self.fd, termios.TIOCEXCL)
        except OSError:
            pass
        a = termios.tcgetattr(self.fd)
        a[0] = 0
        a[1] = 0
        a[2] = (a[2] & ~(termios.CSIZE | termios.PARENB | termios.CSTOPB | termios.CRTSCTS)) | termios.CS8 | termios.CREAD | termios.CLOCAL
        a[3] = 0
        a[6][termios.VMIN] = 1
        a[6][termios.VTIME] = 0
        termios.tcsetattr(self.fd, termios.TCSANOW, a)
        fcntl.fcntl(self.fd, fcntl.F_SETFL, fcntl.fcntl(self.fd, fcntl.F_GETFL) & ~os.O_NONBLOCK)
        termios.tcflush(self.fd, termios.TCIOFLUSH)
        self.buf = bytearray()

    def send(self, line):
        """A request, after a newline that ends whatever came before it."""
        os.write(self.fd, b"\n" + line.encode() + b"\n")

    def fill(self, wait):
        """More bytes into buf; False after wait seconds without any."""
        if not select.select([self.fd], [], [], wait)[0]:
            return False
        try:
            data = os.read(self.fd, 1 << 16)
        except OSError as e:
            raise Bad(f"{self.path}: {e.strerror} (the cable pulled? the phone restarted?)") from None
        if not data:
            raise Bad(f"{self.path}: the phone hung up (the cable pulled? the phone restarted?)")
        self.buf += data
        return True

    def line(self, pattern, wait=QUIET):
        """The first whole line matching pattern, those before it passed
        over; None once wait seconds passed without a byte, or LONGEST."""
        rx = re.compile(pattern.encode())
        start = time.monotonic()
        while True:
            while True:
                i = self.buf.find(b"\n")
                if i < 0:
                    break
                ln = bytes(self.buf[:i])
                del self.buf[:i + 1]
                m = rx.fullmatch(ln)
                if m:
                    return [g.decode() if g is not None else None for g in m.groups()]
            if time.monotonic() - start > LONGEST or not self.fill(wait):
                return None

    def take(self, n, ends):
        """n bytes, or fewer where one of ends (the phone's end or fail
        line) comes before them, or the phone stops sending: the bytes and
        whether they are all."""
        data = bytearray()
        while len(data) < n:
            if not self.buf and not self.fill(QUIET):
                return data, False
            k = min(n - len(data), len(self.buf))
            at = len(data)
            data += self.buf[:k]
            del self.buf[:k]
            for end in ends:
                p = data.find(end, max(0, at - len(end)))
                if p >= 0:
                    self.buf[:0] = data[p:]
                    return data[:p], False
        return data, True

    def close(self):
        os.close(self.fd)


def token():
    return secrets.token_hex(8)


def hello(port, serial):
    """The names the phone serves, once it said it is this phone."""
    for _ in range(TRIES + 2):
        t = token()
        port.send("hello " + t)
        m = port.line(rf"kario-backup {t} (\S+) (\S+)((?: \S+)*)", HELLO_WAIT)
        if m:
            break
    else:
        raise Bad(f"no answer on {port.path} (another program holding it, ModemManager?): nothing copied")
    version, said, names = m[0], m[1], m[2].split()
    if version != "1":
        raise Bad(f"the phone's reader speaks version {version}, this script 1: take the script and the image of one build")
    if said != serial:
        raise Bad(f"the phone on {port.path} says it is {said}, fastboot said {serial}: not the phone that was started; nothing copied")
    return names


def copy(port, name, size, path):
    """One partition into path, once whole and as the phone hashed it."""
    why = ""
    for _ in range(TRIES):
        t = token()
        port.send(f"read {name} {t}")
        m = port.line(rf"(data|no) {re.escape(name)} {t}(?: (\d+))?")
        if m is None:
            why = "no answer"
            continue
        if m[0] == "no" or m[1] is None:
            raise Bad(f"the phone does not serve {name}")
        n = int(m[1])
        if n != size:
            raise Bad(f"{name}: the phone's kernel says {n} bytes, its bootloader {size}: nothing kept")
        data, whole = port.take(n, [f"\nend {name} {t} ".encode(), f"\nfail {name} {t} ".encode()])
        end = port.line(rf"(end|fail) {re.escape(name)} {t} (.+)")
        if end is not None and end[0] == "fail":
            why = f"the phone could not read it to its end ({end[1]}; {len(data)} of {n} bytes came)"
            continue
        if not whole:
            why = f"a short copy: {len(data)} of {n} bytes came"
            continue
        if end is None:
            why = "no SHA-256 after the bytes"
            continue
        got = hashlib.sha256(data).hexdigest()
        if got != end[1]:
            why = f"the copy differs from the phone ({got}, the phone {end[1]})"
            continue
        with open(path, "wb") as f:
            f.write(data)
        return
    raise Bad(f"{name}: {why} ({TRIES} tries); nothing kept")


def restart(port):
    """The phone asked to restart into the bootloader; whether it said it
    will (an answer still being sent passed over)."""
    t = token()
    port.send("reboot " + t)
    return port.line(rf"bye ({t})") is not None


def main(argv):
    if len(argv) < 4 or any("=" not in a for a in argv[3:]):
        print(__doc__.strip().split("\n\n")[1], file=sys.stderr)
        return 2
    path, serial, into = argv[:3]
    want = []
    for a in argv[3:]:
        name, _, size = a.partition("=")
        if not re.fullmatch(r"[A-Za-z][A-Za-z0-9_]{0,35}|gpt-sd[a-z]", name) or not size.isdigit():
            print(f"fajita-backup: not NAME=BYTES: {a}", file=sys.stderr)
            return 2
        want.append((name, int(size)))
    port = None
    try:
        port = Port(path)
        names = hello(port, serial)
        lacks = [n for n, _ in want if n not in names]
        if lacks:
            raise Bad(f"the phone serves no {', '.join(lacks)} (it serves {' '.join(names)}): nothing copied")
        for name, size in want:
            copy(port, name, size, os.path.join(into, name + (".bin" if name.startswith("gpt-") else ".img")))
            print(f"fajita-backup: {name} {size} bytes, as the phone hashed them")
    except (Bad, OSError, termios.error) as e:
        print(f"fajita-backup: {e}", file=sys.stderr)
        return 1
    finally:
        if port is not None:
            try:
                if not restart(port):
                    print("fajita-backup: the phone did not say it restarts into the bootloader: hold Volume up and Power "
                          "until it is in fastboot mode", file=sys.stderr)
            except (Bad, OSError, termios.error) as e:
                print(f"fajita-backup: the phone was not asked to restart ({e}): hold Volume up and Power until it is in "
                      "fastboot mode", file=sys.stderr)
            port.close()
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
