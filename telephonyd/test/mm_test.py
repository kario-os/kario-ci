#!/usr/bin/env python3
"""telephonyd's ModemManager backend against mock_mm.py on a private bus.

    mm_test.py PHONE_TELEPHONYD

Starts a dbus-daemon, the mock and phone-telephonyd --modem modemmanager, then
drives telephonyd over its socket the way the shell does while the mock plays
the network. Prints MM-SELFTEST: PASS n/n (exit 0) or the failed cases.
"""

import json
import os
import re
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import threading
import time

import dbus

from mock_mm import INIT, MODE_3G, MODE_4G, REPROBE, RETRIES, RETRY, SCALE

HERE = os.path.dirname(os.path.abspath(__file__))
# telephonyd's simulated network, which the mock plays too.
with open(os.path.join(HERE, "..", "sim-network.json"), encoding="utf-8") as f:
    NET = json.load(f)
STORED = "A message kept on the SIM"
ROOT = "/org/freedesktop/ModemManager1"
DIAG = os.path.join(HERE, "..", "phone-sms-diag")
RELEASE = os.path.join(HERE, "..", "ims-bearers-release")
RESTART = os.path.join(HERE, "..", "modem-restart")
# phone-sms-diag's qmicli (its requests in the log), journalctl and
# systemctl: the 6T's answers, as libqmi 1.38 prints them, through
# qmi-proxy (EF_SMSS with its "memory capacity exceeded" flag set); journal
# lines with a number in them, none of ModemManager's unless MM_JOURNAL is
# set (report 018's image: its log went to busybox's syslog file).
QMICLI = r"""#!/bin/sh
echo "$*" >> '%s'
case " $* " in
*" --imsa-bind=0 "*) printf "[qrtr://0] IMSA bind successful\n[qrtr://0] Client ID not released:\n\tService: 'imsa'\n\t    CID: '7'\n" ;;
*" --imsa-get-ims-registration-status "*) printf "[qrtr://0] IMS registration:\n\t    Status: 'registered'\n\tTechnology: 'wwan'\n" ;;
*" --imsa-get-ims-services-status "*) printf "[qrtr://0] IMS services:\n\tSMS service\n\t\t    Status: 'available'\n\t\tTechnology: 'wwan'\n" ;;
*" --dms-get-revision "*) printf "[qrtr://0] Device revision retrieved:\n\tRevision: 'MPSS.AT.4.0.c2.9-00113-SDM845_GEN_PACK-1'\n" ;;
*" --wms-get-routes "*) printf "[qrtr://0] Got 2 SMS routes:\n  Route #1:\n      Message Type: point-to-point\n     Message Class: 0\n      Storage Type: nv\n    Receipt Action: store-and-notify\n  Route #2:\n      Message Type: point-to-point\n     Message Class: none\n      Storage Type: none\n    Receipt Action: transfer-only\n" ;;
*" --nas-get-system-info "*) printf "[qrtr://0] Successfully got system info:\n\tLTE service:\n\t\tStatus: 'available'\n\t\tCell ID: '123456'\n\t\tVoice support: 'no'\n\t\tIMS voice support: 'yes'\n" ;;
*" --uim-read-transparent=0x3F00,0x7FFF,0x6F43 "*) printf "[qrtr://0] Successfully read information from the SIM:\nCard result:\n\tSW1: '0x90'\n\tSW2: '0x00'\nRead result:\n\t05:FE\n" ;;
*) echo "error: unknown request" >&2; exit 1 ;;
esac
"""
JOURNALCTL = """#!/bin/sh
case " $* " in *" -u ModemManager "*) [ -n "${MM_JOURNAL:-}" ] || exit 0 ;; esac
echo "journal $*"
echo "2026-12-03T03:38:10+0000 phone-smsd[812]: +8613912345678 is in this line"
"""
# busybox's syslog file as report 018's image had it, ModemManager's lines
# among others'.
SYSLOG = """Dec 14 01:58:40 oneplus-fajita daemon.notice ModemManager[701]: <msg> [modem0] new MT message indications enabled
Dec 14 01:58:41 oneplus-fajita authpriv.info dropbear[810]: Child connection from 192.168.1.20:50112
"""
SYSLOG_MINUTE = ("Dec 14 02:10:20 oneplus-fajita daemon.notice ModemManager[701]: <msg> [modem0] "
                 "new MT message handed over unstored over IMS (3GPP, 30 bytes, acknowledgement needed)\n")
GSM, LTE, NR = 1 << 1, 1 << 14, 1 << 15
# How long telephonyd holds a lost modem's status for the next (--modem-grace).
GRACE = 2
# The minute a ModemManager keeps its bus name before its restarts are
# counted from naught again, this test's seconds; set for telephonyd too
# (PHONE_TELEPHONYD_MM_STEADY_MS), so that one which still asks systemd
# does so within modemmanager_restarts_left_to_the_shell.
STEADY = 2

BUS_CONFIG = """<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-BUS Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>system</type>
  <listen>unix:path=%s</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow user="*"/>
    <allow own="*"/>
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
  </policy>
</busconfig>
"""


class Telephonyd:
    def __init__(self, path):
        self.sock = socket.socket(socket.AF_UNIX)
        for _ in range(100):
            try:
                self.sock.connect(path)
                break
            except OSError:
                time.sleep(0.05)
        else:
            raise RuntimeError("telephonyd socket did not appear")
        self.buf = b""
        self.events = []
        self.next = 0
        self.rpc("subscribe")

    def _line(self, timeout):
        self.sock.settimeout(timeout)
        while b"\n" not in self.buf:
            chunk = self.sock.recv(65536)
            if not chunk:
                raise RuntimeError("telephonyd closed the socket")
            self.buf += chunk
        line, self.buf = self.buf.split(b"\n", 1)
        return json.loads(line)

    def rpc(self, method, **params):
        self.next += 1
        self.sock.sendall((json.dumps({"id": self.next, "method": method, "params": params}) + "\n").encode())
        while True:
            msg = self._line(5)
            if msg.get("event"):
                self.events.append(msg)
            elif msg.get("id") == self.next:
                return msg

    def ok(self, method, **params):
        r = self.rpc(method, **params)
        if not r.get("ok"):
            raise AssertionError("%s failed: %s" % (method, r.get("err")))
        return r.get("result")

    def wait(self, what, pred, timeout=5):
        deadline = time.time() + timeout
        while True:
            for i, ev in enumerate(self.events):
                if pred(ev):
                    del self.events[: i + 1]
                    return ev
            left = deadline - time.time()
            if left <= 0:
                raise AssertionError("no %s within %ss (events: %s)" % (what, timeout, self.events[-5:]))
            try:
                self.events.append(self._line(left))
            except socket.timeout:
                pass

    def call(self, call_id, state, timeout=5):
        return self.wait("call %s %s" % (call_id, state),
                         lambda e: e.get("event") == "call" and e["call"]["state"] == state
                         and (call_id is None or e["call"]["id"] == call_id), timeout)["call"]

    def status(self, pred, what, timeout=5):
        return self.wait("status " + what, lambda e: e.get("event") == "status" and pred(e["status"]), timeout)["status"]

    def sms(self, pred, what, timeout=5):
        return self.wait("sms " + what, lambda e: e.get("event") == "sms" and pred(e["sms"]), timeout)["sms"]


PURSE = "f04b4152494f5055525345"


class FakeUicc:
    """The board's SIM channel program (telephonyd/src/uicc_link.hpp,
    kario-bsp's phone-qcom-uicc on the 6T) on the socket telephonyd looks
    for: a card with the purse applet and three logical channels. A
    connection's channels close as it ends, as the program closes them on
    the card. dir and ecc answer what self.dir and self.ecc say (None: that
    connection is hung up, as a program that does not know the line
    might); ecc once self.ecc_gate (a threading.Event), if any, is set."""

    def __init__(self, path):
        self.path = path
        self.listen()
        self.lines = []  # every request, as it came
        self.channels = {}  # the open ones: number -> AID
        self.owners = {}  # number -> the connection it was opened on
        self.dir = self.ecc = "ok"
        self.ecc_gate = None
        self.conns = self.ended = 0
        self.live = []  # the connections open

    def listen(self):
        self.sock = socket.socket(socket.AF_UNIX)
        self.sock.bind(self.path)
        self.sock.listen(4)
        threading.Thread(target=self.serve, args=(self.sock,), daemon=True).start()

    def serve(self, sock):
        while True:
            try:
                c, _ = sock.accept()
            except OSError:
                return
            self.conns += 1
            self.live.append(c)
            threading.Thread(target=self.talk, args=(c,), daemon=True).start()

    def talk(self, c):
        buf = b""
        up = True
        while up:
            try:
                data = c.recv(4096)
            except OSError:
                data = b""
            if not data:
                break
            buf += data
            while up and b"\n" in buf:
                line, buf = buf.split(b"\n", 1)
                self.lines.append(line.decode())
                a = self.answer(line.decode().split(), c)
                if a is None:
                    up = False
                else:
                    c.sendall((a + "\n").encode())
        for n in [n for n, o in self.owners.items() if o is c]:
            del self.channels[n], self.owners[n]
        c.close()
        self.live.remove(c)
        self.ended += 1

    def answer(self, w, c):
        if w[0] == "dir":
            return self.dir
        if w[0] == "ecc":
            gate = self.ecc_gate
            if gate:
                gate.wait(20)
            return self.ecc
        if w[0] == "open":
            free = [n for n in (1, 2, 3) if n not in self.channels]
            if w[1] != PURSE:
                return "err noapplet"
            if not free:
                return "err full"
            self.channels[free[0]], self.owners[free[0]] = w[1], c
            return "ok %d 6f%02x84%02x%s9000" % (free[0], len(PURSE) // 2 + 2, len(PURSE) // 2, PURSE)
        n = int(w[1])
        if n not in self.channels:
            return "err closed"
        if w[0] == "close":
            del self.channels[n], self.owners[n]
            return "ok"
        return "ok 000003e89000"

    # The program ends (it crashed, or the modem's qmi-proxy went): every
    # connection with it.
    def hang_up(self):
        for c in list(self.live):
            try:
                c.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass

    def gone(self, gone=True):
        if gone:
            self.sock.close()
            os.remove(self.path)
        else:
            self.listen()


class World:
    def __init__(self, telephonyd):
        self.tmp = tempfile.mkdtemp(prefix="mm-test-")
        cfg = os.path.join(self.tmp, "bus.conf")
        with open(cfg, "w") as f:
            f.write(BUS_CONFIG % os.path.join(self.tmp, "bus"))
        self.bus_proc = subprocess.Popen(["dbus-daemon", "--config-file=" + cfg, "--nofork", "--print-address"],
                                         stdout=subprocess.PIPE, text=True)
        self.address = self.bus_proc.stdout.readline().strip()
        os.environ["DBUS_SYSTEM_BUS_ADDRESS"] = self.address
        # Where telephonyd keeps its socket and the emergency numbers, as
        # its unit has it: its runtime directory, not --run-dir (--socket,
        # --emergency-file). The mock reads the numbers as Kario's
        # ModemManager does (phone-emergency.conf).
        os.mkdir(os.path.join(self.tmp, "telephony"))
        self.sock = os.path.join(self.tmp, "telephony", "telephonyd.sock")
        os.environ["MM_EMERGENCY_NUMBERS_FILE"] = os.path.join(self.tmp, "telephony", "emergency-numbers")
        # And the file that asks root for the modem's restart (--modem-restart).
        self.restart_file = os.path.join(self.tmp, "telephony", "modem-restart")
        os.environ["PHONE_TELEPHONYD_MM_STEADY_MS"] = str(STEADY * 1000)
        self.mock = None
        self.broken = []
        self.lines = []
        self.runs = []  # each telephonyd's lines, the first one's first
        # systemd's Manager, there across ModemManager's restarts.
        self.systemd = subprocess.Popen([sys.executable, os.path.join(HERE, "mock_mm.py"), "--systemd"],
                                        stdout=subprocess.PIPE, text=True)
        if "ready" not in self.systemd.stdout.readline():
            raise RuntimeError("mock systemd did not start")
        bus = dbus.bus.BusConnection(self.address)
        self.systemd_ctl = dbus.Interface(bus.get_object("org.freedesktop.systemd1", "/org/freedesktop/systemd1"),
                                          "org.kario.MockSystemd")
        self.start_mock()
        self.control().Store("10010", STORED)
        # Where telephonyd looks for it: --run-dir's uicc.sock.
        self.uicc = FakeUicc(os.path.join(self.tmp, "uicc.sock"))
        self.telephonyd = telephonyd
        self.start_tel()

    # No --state-dir but where a case gives one (state): what phone-smsd
    # has not acknowledged survives a restart in the modem's storage alone.
    # The IMS registration program says what ims() last set, and fails
    # before that. --sku: the board's device description, none but where a
    # case gives one; args: more options a case gives.
    def start_tel(self, sku=None, state=None, args=()):
        prog = os.path.join(self.tmp, "ims-status")
        with open(prog, "w") as f:
            f.write("#!/bin/sh\ncat '%s' 2>/dev/null || { echo 'no IMSA service' >&2; exit 1; }\n"
                    % os.path.join(self.tmp, "ims"))
        os.chmod(prog, 0o755)
        self.tel_proc = subprocess.Popen([self.telephonyd, "--run-dir", self.tmp, "--modem", "modemmanager",
                                          "--apns", os.path.join(HERE, "..", "apns.json"), "--ims-status", prog,
                                          "--modem-grace", str(GRACE), "--socket", self.sock,
                                          "--emergency-file", os.environ["MM_EMERGENCY_NUMBERS_FILE"],
                                          "--modem-restart", self.restart_file]
                                         + (["--sku", sku] if sku else []) + (["--state-dir", state] if state else []) + list(args),
                                         stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        self.runs.append([])
        threading.Thread(target=self.read_output, args=(self.tel_proc.stdout, sys.stdout, self.runs[-1]), daemon=True).start()
        threading.Thread(target=self.read_output, args=(self.tel_proc.stderr, sys.stderr, self.runs[-1]), daemon=True).start()
        self.tel = Telephonyd(self.sock)

    # telephonyd's output, passed on and kept (journal, and run's: this
    # telephonyd's); what it says the backend breaks of the Modem contract
    # (contract_problems) is kept for the last case.
    def read_output(self, stream, to, run):
        for line in stream:
            to.write(line)
            self.lines.append(line.strip())
            run.append(line.strip())
            if "breaks the Modem contract" in line:
                self.broken.append(line.strip())

    # telephonyd's journal since mark (len(self.lines) then).
    def journal(self, mark):
        return self.lines[mark:]

    def restart_tel(self, sku=None, state=None, args=()):
        self.tel_proc.kill()
        self.tel_proc.wait(5)
        os.remove(self.sock)
        self.start_tel(sku, state, args)
        return self.tel

    # The data partition full or not, as telephonyd meets it in its state
    # directory: what is there reads as before and nothing is written there.
    # Each state file's temporary is a directory with a file in it, which a
    # write can neither open nor, failing, remove.
    def fill(self, state, full):
        for name in ("telephony.json", "radio.json", "place.json", "apns.json"):
            for tmp in (name + ".tmp", name + ".bak.tmp"):
                path = os.path.join(state, "telephony", tmp)
                if full:
                    os.makedirs(path, exist_ok=True)
                    open(os.path.join(path, "full"), "w").close()
                else:
                    shutil.rmtree(path, ignore_errors=True)

    def start_mock(self, terse=True, args=()):
        self.mock = subprocess.Popen([sys.executable, os.path.join(HERE, "mock_mm.py")] + ([] if terse else ["--no-terse"]) + list(args),
                                     stdout=subprocess.PIPE, text=True)
        if "ready" not in self.mock.stdout.readline():
            raise RuntimeError("mock ModemManager did not start")

    def stop_mock(self):
        self.mock.send_signal(signal.SIGTERM)
        self.mock.wait(5)

    # Replaced, never rewritten in place: telephonyd may run the program
    # at any moment (asked again as the access technology changes), and a
    # file caught between truncate and write reads as an empty answer,
    # which a real IMS program never gives.
    def ims(self, state):
        path = os.path.join(self.tmp, "ims")
        with open(path + ".new", "w") as f:
            f.write(state + "\n")
        os.replace(path + ".new", path)

    def control(self):
        bus = dbus.bus.BusConnection(self.address)
        return dbus.Interface(bus.get_object("org.freedesktop.ModemManager1", ROOT), "org.kario.MockModem")

    def log(self):
        return [str(s) for s in self.control().Log()]

    def mm_calls(self):
        return [str(p) for p in self.control().Calls()]

    # The units telephonyd had systemd reset (ResetFailedUnit), in order.
    def resets(self):
        return [str(u) for u in self.systemd_ctl.Resets()]

    def close(self):
        for p in (self.tel_proc, self.mock, self.systemd, self.bus_proc):
            if p and p.poll() is None:
                p.terminate()
                p.wait(5)
        shutil.rmtree(self.tmp, ignore_errors=True)


def expect(cond, what):
    if not cond:
        raise AssertionError(what)


STAGE = re.compile(r"^phone-telephonyd: to service: (.*) at (\d+\.\d\d) s$")


# telephonyd's stages to mobile service in its journal lines: (what, when
# on CLOCK_MONOTONIC, which time.monotonic reads).
def stages(lines):
    return [(m.group(1), float(m.group(2))) for m in map(STAGE.match, lines) if m]


def until(get, pred, what, timeout=5):
    deadline = time.time() + timeout
    while True:
        v = get()
        if pred(v):
            return v
        if time.time() > deadline:
            raise AssertionError("no %s within %ss (last: %s)" % (what, timeout, v))
        time.sleep(0.05)


def main():
    started = time.monotonic()
    w = World(sys.argv[1])
    t, ctl = w.tel, w.control()
    cases = []

    def case(fn):
        cases.append(fn)
        return fn

    # The first two happen while the test connects, so they are polled.
    @case
    def enables_and_registers():
        st = until(lambda: t.ok("status"), lambda s: s["registered"], "registered")
        expect(st["operator"] == NET["operator"] and st["rat"] == "4G" and st["signal"] == 3, st)
        expect(st["own"] == "+8613012345678" and st["backend"] == "modemmanager", st)
        expect("Enable True" in w.log(), w.log())

    # The way to mobile service in the journal, a stage a line with the
    # boot's monotonic time, ModemManager on the bus before telephonyd
    # with its modem disabled: what the tester reads after a boot
    # (docs/45 §14.70).
    BOOT = ["ModemManager on the bus", "ModemManager's modem /org/freedesktop/ModemManager1/Modem/0 (disabled)", "SIM ready",
            "Enable asked", "enabled", "registered on 4G", "signal, 3 of 4 bars"]

    @case
    def stages_to_service():
        got = until(lambda: stages(w.runs[0]), lambda s: len(s) == len(BOOT), "the stages to the first signal")
        expect([what for what, _ in got] == BOOT, got)
        at = [when for _, when in got]
        expect(at == sorted(at) and started - 0.01 <= at[0] and at[-1] <= time.monotonic() + 0.01, (started, got))

    # China Mobile's cmnet is the LTE attach APN (type ia): set once with
    # Modem3gpp.SetInitialEpsBearerSettings, as the modem asks for none,
    # before the modem is enabled. Set on an enabled modem, ModemManager
    # takes the radio down and up to apply it and the phone registers twice,
    # at each boot of a 6T whose rmtfs keeps none of the modem's writes
    # (rmtfs -r, images up to 017b; 45-6t-checklist.md §14.72).
    # The data link waits for it rather than connecting twice.
    @case
    def attach_apn():
        want = "SetInitialEpsBearerSettings apn=cmnet ip-type=4"
        until(lambda: w.log(), lambda log: want in log, "the attach APN set")
        until(lambda: t.ok("status"), lambda s: s["registered"] and s["data_state"] == "connected", "registered, the data link up")
        log = w.log()
        connects = [i for i, e in enumerate(log) if e.startswith("Connect")]
        expect(log.count(want) == 1 and connects and log.index(want) < connects[0], log)
        expect(log.index(want) < log.index("Enable True"), log)
        regs = [e["status"]["registered"] for e in t.events if e.get("event") == "status"]
        expect(sum(1 for was, now in zip([False] + regs, regs) if now and not was) == 1, "registered: %s" % regs)
        expect(dict(ctl.EpsSettings()) == {"apn": "cmnet", "ip-type": 4}, ctl.EpsSettings())

    @case
    def country_and_network_time():
        st = until(lambda: t.ok("status"), lambda s: s["sim_mcc"] and s.get("nitz", {}).get("time"), "the SIM's country")
        expect(st["sim_mcc"] == NET["sim_mcc"] and st["net_mcc"] == NET["sim_mcc"], st)
        expect(st["nitz"]["offset"] == NET["nitz_offset"] and st["nitz"]["time"] == 1794190830, st)
        ctl.Roam("33402", -360, "2026-11-08T20:20:30-06:00")
        st = until(lambda: t.ok("status"), lambda s: s["net_mcc"] == "334", "roaming in Mexico")
        expect(st["sim_mcc"] == NET["sim_mcc"] and st["nitz"]["offset"] == -360 and st["nitz"]["time"] == 1794190830, st)
        ctl.Roam(NET["sim_mcc"] + "00", NET["nitz_offset"], "2026-11-09T10:20:30+08:00")
        until(lambda: t.ok("status"), lambda s: s["net_mcc"] == NET["sim_mcc"], "home again")

    def pending(pred):
        return [e for e in t.ok("sms.pending") if pred(e)]

    # A message on the SIM from before: ModemManager announces it as it
    # enables the modem. The journal says ModemManager's default storage,
    # and the message as it comes and as it goes, without its number or
    # text: report 017's journal could not say whether one ever came.
    @case
    def stored_sms_waits_for_smsd():
        msgs = until(lambda: pending(lambda e: e["sms"]["peer"] == "10010"), lambda m: m, "the SIM's message")
        s = msgs[0]["sms"]
        expect(len(msgs) == 1 and s["dir"] == "in" and msgs[0]["key"] == s["id"], msgs)
        expect(s["text"] == STORED and s["at"] == 1794190830, msgs)
        time.sleep(0.3)
        expect(len(ctl.Messages()) == 1 and "Delete " + STORED not in w.log(), w.log())
        expect(t.ok("sms.ack", keys=[s["id"]]) == {"acked": 1}, "acked")
        until(lambda: ctl.Messages(), lambda m: not m, "the SIM emptied")
        expect("Delete " + STORED in w.log() and not t.ok("sms.pending"), w.log())
        deleted = "phone-telephonyd: sms %s in: deleted from the modem" % s["id"]
        lines = until(lambda: w.journal(0), lambda j: any(l.startswith(deleted) for l in j), "the deletion in the journal")
        sms = [l for l in lines if l.startswith("phone-telephonyd: sms")]
        expect("phone-telephonyd: sms: ModemManager's default storage: me" in sms, sms)
        got = [l for l in sms if l.startswith("phone-telephonyd: sms %s in: received (%s/SMS/" % (s["id"], ROOT))]
        expect(len(got) == 1 and got[0].endswith(", storage sm)"), sms)
        expect(not [l for l in sms if "10010" in l or STORED in l], sms)
        t.ok("status")
        t.events.clear()

    # ModemManager failing to give a message it announced (busy): asked
    # again, and the message comes; it used to wait on the modem for the
    # next restart.
    @case
    def sms_read_again():
        mark = len(w.lines)
        ctl.Refuse("SmsGetAll", "the modem is busy", False)
        ctl.Receive("10010", "Read me again", False)
        s = t.sms(lambda s: s["text"] == "Read me again", "the message, read again")
        expect(any("cannot read it: the modem is busy; again in 1 s" in l for l in w.journal(mark)), w.journal(mark))
        t.ok("sms.ack", keys=[s["id"]])
        until(lambda: ctl.Stored(), lambda m: "Read me again" not in m, "the modem's copy deleted")

    @case
    def imei():
        expect(t.ok("status")["imei"] == "351234567890124", t.ok("status"))

    @case
    def outgoing_call():
        cid = t.ok("dial", number="10010")["call_id"]
        t.call(cid, "dialing")
        t.call(cid, "alerting")
        expect("CreateCall 10010" in w.log() and "Start 10010" in w.log(), w.log())
        ctl.Remote(w.mm_calls()[0], "answer")
        t.call(cid, "active")
        expect(t.ok("calls")[0]["state"] == "active", t.ok("calls"))
        # A second call holds the first (HoldAndAccept) before it goes out;
        # a third is refused while it is being set up.
        second = t.ok("dial", number="10086")["call_id"]
        t.call(cid, "held")
        t.call(second, "alerting")
        log = w.log()
        expect(log.index("HoldAndAccept") < log.index("CreateCall 10086"), log)
        expect(not t.rpc("dial", number="10087").get("ok"), "a third call while the second is set up")
        t.ok("hangup", call_id=second)
        t.call(second, "ended")
        t.ok("hold", call_id=cid, on=False)
        t.call(cid, "active")
        t.ok("hangup", call_id=cid)
        c = t.call(cid, "ended")
        expect(c["reason"] == "hangup" and c["connected"] > 0, c)
        time.sleep(0.3)
        expect(not w.mm_calls() and "DeleteCall" in w.log(), (w.mm_calls(), w.log()))
        expect(t.ok("log")[0]["result"] == "outgoing", t.ok("log")[0])

    @case
    def busy():
        cid = t.ok("dial", number="10086000")["call_id"]
        c = t.call(cid, "ended")
        expect(c["reason"] == "busy", c)
        expect(t.ok("log")[0]["result"] == "busy", t.ok("log")[0])

    @case
    def incoming_answered_then_remote_hangs_up():
        path = str(ctl.Ring("13900001111"))
        c = t.call(None, "incoming")
        expect(c["dir"] == "in" and c["number"] == "13900001111", c)
        t.ok("answer", call_id=c["id"])
        t.call(c["id"], "active")
        ctl.Remote(path, "hangup")
        c = t.call(c["id"], "ended")
        expect(c["reason"] == "remote", c)
        expect(t.ok("log")[0]["result"] == "answered", t.ok("log")[0])

    @case
    def incoming_rejected():
        ctl.Ring("13900002222")
        c = t.call(None, "incoming")
        t.ok("hangup", call_id=c["id"])
        expect(t.call(c["id"], "ended")["reason"] == "rejected", "rejected")
        expect(t.ok("log")[0]["result"] == "rejected", t.ok("log")[0])

    @case
    def incoming_missed():
        path = str(ctl.Ring("13900003333"))
        c = t.call(None, "incoming")
        ctl.Remote(path, "hangup")
        expect(t.call(c["id"], "ended")["reason"] == "missed", "missed")
        expect(t.ok("log")[0]["result"] == "missed", t.ok("log")[0])

    def ended_failed(cid, words):
        c = t.call(cid, "ended")
        expect(c["reason"] == "failed" and words in c.get("error", ""), c)
        until(lambda: w.mm_calls(), lambda calls: not calls, "the call deleted")
        return c

    # ModemManager ends a call it could not answer (reason error) before it
    # replies to Accept: the call failed with the modem's words, not missed.
    @case
    def answer_refused():
        ctl.Refuse("Accept", "Couldn't accept call: QMI protocol error (14): 'CallFailed'", True)
        ctl.Ring("13900005555")
        c = t.call(None, "incoming")
        t.ok("answer", call_id=c["id"])
        ended_failed(c["id"], "answering failed: Couldn't accept call")
        expect(t.ok("log")[0]["result"] == "missed", t.ok("log")[0])

    # A refused Accept that leaves the call ringing: telephonyd ends it rather
    # than leave the screen on a call that cannot be answered.
    @case
    def answer_refused_still_ringing():
        ctl.Refuse("Accept", "Couldn't accept call: modem busy", False)
        ctl.Ring("13900006666")
        c = t.call(None, "incoming")
        t.ok("answer", call_id=c["id"])
        ended_failed(c["id"], "modem busy")

    # ModemManager ends a call it could not start (reason unknown) before it
    # replies to Start: failed with the reason, not "the other side hung up".
    @case
    def dial_refused():
        ctl.Refuse("Start", "Couldn't start call: QMI protocol error (48): 'InvalidOperation'", True)
        cid = t.ok("dial", number="10010")["call_id"]
        ended_failed(cid, "the modem did not place the call: Couldn't start call")
        ctl.Refuse("CreateCall", "Cannot create call: not registered", False)
        cid = t.ok("dial", number="10010")["call_id"]
        ended_failed(cid, "ModemManager did not create the call: Cannot create call")
        expect(t.ok("log")[0]["result"] == "outgoing", t.ok("log")[0])

    # Hung up while Start is unanswered: ModemManager on QMI has no index
    # for the call until Start answers, and a Hangup before that fails, ends
    # the call in ModemManager and leaves the modem dialling ("Dialling on"
    # in the mock's log). The Hangup waits for Start's answer, and the call
    # ends as hung up, not failed.
    @case
    def hangup_while_starting():
        ctl.Slow("Start", 800)
        mark = len(w.log())
        cid = t.ok("dial", number="10010")["call_id"]
        t.call(cid, "alerting")
        t.ok("hangup", call_id=cid)
        c = t.call(cid, "ended")
        expect(c["reason"] == "hangup" and not c.get("error"), c)
        until(lambda: w.mm_calls(), lambda calls: not calls, "the call deleted")
        log = w.log()[mark:]
        expect("Hangup 10010" in log and "Dialling on 10010" not in log, log)

    @case
    def call_audio_failed():
        cid = t.ok("dial", number="10010")["call_id"]
        t.call(cid, "alerting")
        ctl.Remote(w.mm_calls()[0], "answer")
        t.call(cid, "active")
        ctl.Remote(w.mm_calls()[0], "audio-failed")
        ended_failed(cid, "audio")

    # A Hangup the modem refuses deletes the call, which hangs it up in
    # ModemManager; a call left would refuse every later dial.
    @case
    def hangup_refused():
        cid = t.ok("dial", number="10010")["call_id"]
        t.call(cid, "alerting")
        ctl.Refuse("Hangup", "Couldn't hangup call", False)
        t.ok("hangup", call_id=cid)
        expect(t.call(cid, "ended")["reason"] == "hangup", "hung up")
        until(lambda: w.mm_calls(), lambda calls: not calls, "the call deleted")
        cid = t.ok("dial", number="10010")["call_id"]
        t.call(cid, "alerting")
        t.ok("hangup", call_id=cid)
        t.call(cid, "ended")

    # Hung up in every state of a call (report 017 §9.1: on the 6T two calls
    # ended as the other party's, no hang-up having reached telephonyd): the
    # journal says so, ModemManager's Call.Hangup is called, and the call
    # ends as hung up on the phone. Before CreateCall answers there is no
    # call in ModemManager to hang up: it ends at once, and the one made
    # is deleted unstarted.
    @case
    def hangup_in_every_state():
        DIALING = 1

        def hang_up(cid, number, mark, made=True):
            t.ok("hangup", call_id=cid)
            c = t.call(cid, "ended")
            expect(c["reason"] == "hangup" and not c.get("error"), c)
            until(lambda: w.mm_calls(), lambda calls: not calls, "the call deleted")
            log = w.log()[mark[0]:]
            expect(("Hangup " + number in log) == made and "DeleteCall" in log, log)
            said = "phone-telephonyd: call %s: hanging up" % cid
            expect(any(line.startswith(said) for line in w.journal(mark[1])), w.journal(mark[1]))

        def mark():
            return len(w.log()), len(w.lines)

        m = mark()
        ctl.Slow("CreateCall", 500)
        cid = t.ok("dial", number="10010")["call_id"]
        t.call(cid, "dialing")
        hang_up(cid, "10010", m, made=False)
        expect("Start 10010" not in w.log()[m[0]:], w.log()[m[0]:])

        m = mark()
        ctl.Slow("RingOut", 3000)
        cid = t.ok("dial", number="10010")["call_id"]
        until(lambda: w.mm_calls(), lambda calls: calls and ctl.CallState(calls[0]) == DIALING, "the call started")
        hang_up(cid, "10010", m)

        m = mark()
        cid = t.ok("dial", number="10010")["call_id"]
        t.call(cid, "alerting")
        hang_up(cid, "10010", m)

        m = mark()
        cid = t.ok("dial", number="10010")["call_id"]
        t.call(cid, "alerting")
        ctl.Remote(w.mm_calls()[0], "answer")
        t.call(cid, "active")
        hang_up(cid, "10010", m)

        m = mark()
        cid = t.ok("dial", number="10010")["call_id"]
        t.call(cid, "alerting")
        ctl.Remote(w.mm_calls()[0], "answer")
        t.call(cid, "active")
        t.ok("hold", call_id=cid, on=True)
        t.call(cid, "held")
        hang_up(cid, "10010", m)

        m = mark()
        ctl.Ring("13900007777")
        c = t.call(None, "incoming")
        t.ok("answer", call_id=c["id"])
        t.call(c["id"], "active")
        hang_up(c["id"], "13900007777", m)
        expect(t.ok("log")[0]["result"] == "answered", t.ok("log")[0])

    @case
    def hold_and_resume():
        cid = t.ok("dial", number="10010")["call_id"]
        t.call(cid, "alerting")
        ctl.Remote(w.mm_calls()[0], "answer")
        t.call(cid, "active")
        t.ok("hold", call_id=cid, on=True)
        t.call(cid, "held")
        t.ok("hold", call_id=cid, on=False)
        t.call(cid, "active")
        t.ok("mute", call_id=cid, on=True)
        expect(t.wait("muted", lambda e: e.get("event") == "call" and e["call"]["muted"])["call"]["id"] == cid, "mute")
        t.ok("hangup", call_id=cid)
        t.call(cid, "ended")

    @case
    def dtmf():
        cid = t.ok("dial", number="10086")["call_id"]
        t.call(cid, "alerting")
        ctl.Remote(w.mm_calls()[0], "answer")
        t.call(cid, "active")
        t.ok("dtmf", call_id=cid, tones="1")
        t.ok("dtmf", call_id=cid, tones="0#")
        expect(t.wait("tones", lambda e: e.get("event") == "call" and e["call"].get("dtmf") == "10#")["call"]["id"] == cid, "dtmf state")
        expect("SendDtmf 1" in w.log() and "SendDtmf 0#" in w.log(), w.log())
        # The call keeps the last 64 tones (kMaxDtmf), however many were sent.
        menu = ["0123456789*#ABCD" * 2, "9" * 32, "#*" * 16]
        for tones in menu:
            t.ok("dtmf", call_id=cid, tones=tones)
        last = ("10#" + "".join(menu))[-64:]
        expect(t.wait("tones kept", lambda e: e.get("event") == "call" and e["call"].get("dtmf") == last)["call"]["id"] == cid, "dtmf kept")
        t.ok("hangup", call_id=cid)
        t.call(cid, "ended")

    @case
    def sim_contacts():
        r = t.rpc("phonebook.read")
        expect(not r["ok"] and "--debug" in r["err"], r)
        ctl.Debug(True, True)
        try:
            book = t.ok("phonebook.read")["contacts"]
            want = [(c["name"], c["number"]) for c in NET["sim_contacts"]]
            expect([(c["name"], c["number"]) for c in book] == want, book)
            expect([c["index"] for c in book] == list(range(1, len(want) + 1)), book)
            expect(ctl.Charset() == "GSM", "the character set back to GSM: " + ctl.Charset())
            expect('Command AT+CSCS="UCS2"' in w.log() and w.log()[-1] == 'Command AT+CSCS="GSM"', w.log())
            ctl.Debug(True, False)
            expect(t.ok("phonebook.read")["contacts"] == [], "an empty phone book")
        finally:
            ctl.Debug(False, True)

    @case
    def call_waiting():
        first = t.ok("dial", number="10010")["call_id"]
        t.call(first, "alerting")
        ctl.Remote(w.mm_calls()[0], "answer")
        t.call(first, "active")
        ctl.Ring("13900004444")
        second = t.call(None, "incoming")
        expect(second["id"] != first, second)
        t.ok("answer", call_id=second["id"])
        t.call(first, "held")
        t.call(second["id"], "active")
        expect("HoldAndAccept" in w.log(), w.log())
        t.ok("hangup", call_id=second["id"])
        t.call(second["id"], "ended")
        t.ok("hangup", call_id=first)
        t.call(first, "ended")

    # The calls a case leaves, hung up whatever their state.
    def hang_up_all():
        for c in t.ok("calls"):
            t.rpc("hangup", call_id=c["id"])
        until(lambda: t.ok("calls"), lambda calls: not calls, "no calls")
        until(lambda: w.mm_calls(), lambda calls: not calls, "the calls deleted")

    # An emergency number goes out whatever calls are up (make_room): the
    # calls in its way are hung up and it is placed once ModemManager has
    # ended them. A call ringing in is rejected, and logged so, not missed.
    @case
    def emergency_call_rejects_a_ringing_call():
        try:
            ctl.Ring("13900007777")
            ringing = t.call(None, "incoming")
            n = len(w.log())
            sos = t.ok("dial", number="112")["call_id"]
            expect(t.call(sos, "dialing")["emergency"], "an emergency call")
            expect(t.call(ringing["id"], "ended")["reason"] == "rejected", "rejected")
            t.call(sos, "alerting")
            log = since(n)
            expect("Hangup 13900007777" in log and "CreateCall 112" in log and
                   log.index("Hangup 13900007777") < log.index("CreateCall 112"), log)
            entry = t.ok("log")[0]
            expect(entry["number"] == "13900007777" and entry["result"] == "rejected", entry)
        finally:
            hang_up_all()

    # A call still being set up is hung up, after Start answers when it has
    # not yet (hangup_while_starting), and the emergency call goes out after.
    @case
    def emergency_call_ends_a_call_being_set_up():
        try:
            n = len(w.log())
            ctl.Slow("Start", 800)
            cid = t.ok("dial", number="10010")["call_id"]
            t.call(cid, "alerting")
            sos = t.ok("dial", number="112")["call_id"]
            expect(t.call(sos, "dialing")["emergency"], "an emergency call")
            c = t.call(cid, "ended")
            expect(c["reason"] == "hangup" and not c.get("error"), c)
            t.call(sos, "alerting")
            log = since(n)
            expect("Dialling on 10010" not in log and "Hangup 10010" in log and "CreateCall 112" in log and
                   log.index("Start 10010") < log.index("Hangup 10010") < log.index("CreateCall 112"), log)
        finally:
            hang_up_all()

    # Of two connected calls the held one is hung up and the other held
    # (HoldAndAccept) before the emergency call goes out, which no other
    # emergency number ends.
    @case
    def emergency_call_ends_the_held_call():
        try:
            first = t.ok("dial", number="10010")["call_id"]
            t.call(first, "alerting")
            ctl.Remote(w.mm_calls()[0], "answer")
            t.call(first, "active")
            second = t.ok("dial", number="10086")["call_id"]
            t.call(first, "held")
            t.call(second, "alerting")
            ctl.Remote(w.mm_calls()[-1], "answer")
            t.call(second, "active")
            n = len(w.log())
            sos = t.ok("dial", number="112")["call_id"]
            expect(t.call(sos, "dialing")["emergency"], "an emergency call")
            c = t.call(first, "ended")
            expect(c["reason"] == "hangup" and c["connected"] > 0, c)
            t.call(second, "held")
            t.call(sos, "alerting")
            log = since(n)
            expect("Hangup 10010" in log and "HoldAndAccept" in log and "CreateCall 112" in log and
                   log.index("Hangup 10010") < log.index("HoldAndAccept") < log.index("CreateCall 112"), log)
            r = t.rpc("dial", number="911")
            expect(not r["ok"] and r["err"] == "an emergency call is in progress", r)
            expect(sorted((c["id"], c["state"]) for c in t.ok("calls")) == sorted([(second, "held"), (sos, "alerting")]), t.ok("calls"))
        finally:
            hang_up_all()

    def states():
        return {c["id"]: c["state"] for c in t.ok("calls")}

    # A dial right after a hang-up the modem answers late (Slow("Hangup"):
    # ModemManager ends the call when the modem answers End Call): it goes
    # out at once, ModemManager placing calls meanwhile, and the call hung
    # up counts no more: the dial is not refused beside an emergency call,
    # a call ringing out or two calls, and the call is not held
    # (HoldAndAccept) as the connected one.
    def hang_up_slowly(cid):
        n = len(w.log())
        ctl.Slow("Hangup", 1500)
        t.ok("hangup", call_id=cid)
        return n

    def out_before_the_end(before, number, *left):
        cid = t.ok("dial", number=number)["call_id"]
        t.call(cid, "alerting")
        now = states()
        expect(now.get(before) and all(now.get(k) == v for k, v in left), now)
        expect(t.call(before, "ended")["reason"] == "hangup", "hung up")
        return cid

    def answered_out(number):
        cid = t.ok("dial", number=number)["call_id"]
        t.call(cid, "alerting")
        ctl.Remote(w.mm_calls()[-1], "answer")
        t.call(cid, "active")
        return cid

    @case
    def dial_as_the_emergency_call_ends():
        try:
            sos = answered_out("112")
            n = hang_up_slowly(sos)
            out_before_the_end(sos, "10010")
            log = since(n)
            expect(in_order(log, "Hangup 112", "CreateCall 10010", "Start 10010") and "HoldAndAccept" not in log, log)
        finally:
            hang_up_all()

    @case
    def dial_as_the_call_ringing_out_ends():
        try:
            first = t.ok("dial", number="10010")["call_id"]
            t.call(first, "alerting")
            n = hang_up_slowly(first)
            out_before_the_end(first, "10086")
            expect(in_order(since(n), "Hangup 10010", "CreateCall 10086") and "HoldAndAccept" not in since(n), since(n))
        finally:
            hang_up_all()

    @case
    def dial_as_the_connected_call_ends():
        try:
            first = answered_out("10010")
            n = hang_up_slowly(first)
            out_before_the_end(first, "10086")
            expect(in_order(since(n), "Hangup 10010", "CreateCall 10086") and "HoldAndAccept" not in since(n), since(n))
        finally:
            hang_up_all()

    # A redial of the number being hung up: two calls to one number, each
    # its own call object (ModemManager on a QMI modem tells the
    # modem's reports of the two apart by index: the layer's 0030 and
    # 0031); the new call rings out and connects, the old one ends hangup.
    @case
    def redial_as_the_call_ends():
        try:
            first = answered_out("10010")
            n = hang_up_slowly(first)
            again = out_before_the_end(first, "10010")
            now = {c["id"]: c for c in t.ok("calls")}
            expect(again != first and list(now) == [again] and now[again]["state"] == "alerting" and
                   now[again]["number"] == "10010", now)
            ctl.Remote(w.mm_calls()[-1], "answer")
            t.call(again, "active")
            log = since(n)
            expect(in_order(log, "Hangup 10010", "CreateCall 10010", "Start 10010") and "HoldAndAccept" not in log, log)
        finally:
            hang_up_all()

    @case
    def dial_as_the_connected_of_two_ends():
        try:
            held = answered_out("10010")
            second = t.ok("dial", number="10086")["call_id"]
            t.call(held, "held")
            t.call(second, "alerting")
            ctl.Remote(w.mm_calls()[-1], "answer")
            t.call(second, "active")
            n = hang_up_slowly(second)
            third = out_before_the_end(second, "10087", (held, "held"))
            expect(states() == {held: "held", third: "alerting"}, states())
            expect(in_order(since(n), "Hangup 10086", "CreateCall 10087") and "HoldAndAccept" not in since(n), since(n))
        finally:
            hang_up_all()

    # So for an emergency number with a call ringing in beside the call
    # hung up: the ringing one is rejected and the emergency call placed
    # once it has ended, without holding the call hung up first.
    @case
    def emergency_call_as_the_call_ends():
        try:
            first = answered_out("10010")
            ctl.Ring("13900007777")
            ringing = t.call(None, "incoming")
            n = hang_up_slowly(first)
            sos = t.ok("dial", number="112")["call_id"]
            expect(t.call(ringing["id"], "ended")["reason"] == "rejected", "rejected")
            t.call(sos, "alerting")
            expect(states().get(first) == "active", states())
            expect(t.call(first, "ended")["reason"] == "hangup", "hung up")
            log = since(n)
            expect(in_order(log, "Hangup 10010", "Hangup 13900007777", "CreateCall 112") and "HoldAndAccept" not in log, log)
        finally:
            hang_up_all()

    # The network's call waiting service (Voice.CallWaitingQuery and
    # CallWaitingSetup), which the network keeps for the SIM: off, a caller
    # during a call, connected or held, hears busy and telephonyd is told
    # nothing; on again, the second call rings. Asked only on the network,
    # the network's refusal said as it is, and nothing else waits for its
    # answer.
    @case
    def call_waiting_service():
        def answered(number):
            cid = t.ok("dial", number=number)["call_id"]
            t.call(cid, "alerting")
            ctl.Remote(w.mm_calls()[-1], "answer")
            t.call(cid, "active")
            return cid

        expect(t.ok("callwaiting.get") == {"on": True}, "on to begin with")
        r = t.rpc("callwaiting.set", on="off")
        expect(not r["ok"] and r["err"] == "on: true or false", r)
        n, mark = len(w.log()), len(w.lines)
        try:
            expect(t.ok("callwaiting.set", on=False) == {"on": False}, "turned off")
            expect(not ctl.CallWaiting() and t.ok("callwaiting.get") == {"on": False}, "off in the network")
            asked = [e for e in since(n) if e.startswith("CallWaiting")]
            expect(asked == ["CallWaitingSetup False", "CallWaitingQuery"], since(n))
            until(lambda: w.journal(mark), lambda j: "phone-telephonyd: call waiting off" in j, "the journal's line")
            first = answered("10010")
            expect(ctl.Ring("13900004444") == "/", "busy for the caller")
            t.ok("hold", call_id=first, on=True)
            t.call(first, "held")
            expect(ctl.Ring("13900004444") == "/", "busy beside a held call too")
            time.sleep(0.3)
            t.ok("status")
            expect(not [e for e in t.events if e.get("event") == "call" and e["call"]["id"] != first], t.events)
            expect(len(w.mm_calls()) == 1 and since(n).count("Busy 13900004444") == 2, since(n))
            t.ok("hangup", call_id=first)
            t.call(first, "ended")

            ctl.Refuse("CallWaitingSetup", "Couldn't setup call waiting: refused by the network", False)
            r = t.rpc("callwaiting.set", on=True)
            expect(not r["ok"] and r["err"] == "Couldn't setup call waiting: refused by the network", r)
            until(lambda: w.journal(mark), lambda j: "phone-telephonyd: turning call waiting on failed: "
                  "Couldn't setup call waiting: refused by the network" in j, "the refusal's line")
            expect(not ctl.CallWaiting(), "still off")
        finally:
            if not t.rpc("callwaiting.set", on=True)["ok"]:
                t.rpc("callwaiting.set", on=True)
        expect(ctl.CallWaiting() and t.ok("callwaiting.get") == {"on": True}, "on again")
        first = answered("10010")
        ctl.Ring("13900004444")
        second = t.call(None, "incoming")
        expect(second["id"] != first, second)
        t.ok("hangup", call_id=second["id"])
        t.call(second["id"], "ended")
        t.ok("hangup", call_id=first)
        t.call(first, "ended")

        def test(n):
            for method, params in (("callwaiting.get", {}), ("callwaiting.set", {"on": False})):
                r = t.rpc(method, **params)
                expect(not r["ok"] and r["err"] == "not registered on the network", (method, r))
            expect(not [e for e in since(n) if e.startswith("CallWaiting")], since(n))
        off_network(2, test)

        ctl.Slow("CallWaitingQuery", 1000)
        t.next += 1
        asked = t.next
        t.sock.sendall((json.dumps({"id": asked, "method": "callwaiting.get", "params": {}}) + "\n").encode())
        expect(t.ok("status")["registered"], "the status answered while the network has not")
        while True:
            msg = t._line(5)
            if not msg.get("event"):
                break
            t.events.append(msg)
        expect(msg.get("id") == asked and msg.get("ok") and msg.get("result") == {"on": True}, msg)

    @case
    def send_sms():
        sid = t.ok("sms.send", to="10010", text="What is my balance?", id="o1")["id"]
        expect(sid == "o1", sid)
        s = t.sms(lambda s: s["id"] == sid, "outgoing")
        expect(s["dir"] == "out" and s["read"] and s["state"] == "sending", s)
        t.sms(lambda s: s["id"] == sid and s["state"] == "sent", "sent")
        t.sms(lambda s: s["id"] == sid and s["state"] == "delivered", "delivered (a delivery report)")
        keys = [e["key"] for e in t.ok("sms.pending")]
        expect(keys == [sid + "@sent", sid + "@delivered"], keys)
        expect(t.ok("sms.ack", keys=keys) == {"acked": 2}, "acked")
        time.sleep(0.3)
        log = w.log()
        expect("Create 10010 What is my balance?" in log and "Send 10010" in log and "Delete What is my balance?" in log, log)
        expect(not ctl.Messages(), ctl.Messages())

    @case
    def send_sms_never_delivered():
        sid = t.ok("sms.send", to="10086998", text="Nobody home")["id"]
        t.sms(lambda s: s["id"] == sid and s["state"] == "sent", "sent")
        time.sleep(0.5)
        expect(len(ctl.Messages()) == 1 and "Delete Nobody home" not in w.log(), "kept for its report")
        t.ok("sms.ack", keys=[sid + "@sent"])

    # The journal says which message failed and why, not to whom: it used to
    # name the number.
    @case
    def send_sms_rejected_by_network():
        mark = len(w.lines)
        sid = t.ok("sms.send", to="10086999", text="This one fails")["id"]
        t.sms(lambda s: s["id"] == sid and s["state"] == "failed", "failed")
        time.sleep(0.3)
        log = w.log()
        expect("Send 10086999" in log and "Delete This one fails" in log and len(ctl.Messages()) == 1, log)
        expect(t.ok("sms.ack", keys=[sid + "@failed"]) == {"acked": 1}, "acked")
        said = [l for l in w.journal(mark) if " not sent: " in l]
        expect(len(said) == 1 and said[0].startswith("phone-telephonyd: SMS %s not sent: " % sid), said)
        expect(not [l for l in w.journal(mark) if "10086999" in l or "This one fails" in l], w.journal(mark))

    # Messages go to ModemManager one at a time, in the order they came
    # (report 019b: of two sent with IMS down, the second reached its
    # recipient first): the second's Create only once the first's Send is
    # answered, the network slow to take the first. The journal says the
    # wait, and each one's Send and answer.
    @case
    def sms_sent_in_order():
        mark, n = len(w.lines), len(w.log())
        ctl.Slow("Send", 1500)
        first = t.ok("sms.send", to="10010", text="First of two", id="o-first")["id"]
        second = t.ok("sms.send", to="10086", text="Second of two", id="o-second")["id"]
        try:
            s = t.sms(lambda s: s["id"] in (first, second) and s["state"] in ("sent", "failed"), "the first answer")
            expect(s["id"] == first and s["state"] == "sent", s)
            t.sms(lambda s: s["id"] == second and s["state"] == "sent", "the second sent")
        finally:
            keys = until(lambda: [e["key"] for e in t.ok("sms.pending") if e["key"].split("@")[0] in (first, second)],
                         lambda k: len(k) == 4, "both delivered")
            t.ok("sms.ack", keys=keys)
        log = [e for e in since(n) if e.startswith(("Create ", "Send "))]
        expect(log == ["Create 10010 First of two", "Send 10010", "Create 10086 Second of two", "Send 10086"], log)
        said = until(lambda: [l for l in w.journal(mark) if l.startswith("phone-telephonyd: sms o-")], lambda s: len(s) == 5,
                     "the journal lines")
        expect("phone-telephonyd: sms o-second out: waiting for o-first to be sent" in said, said)
        steps = [l for l in said if " out: sen" in l]
        pattern = [r"sms o-first out: sending \((/\S+)\)", r"sms o-first out: sent \((/\S+), 1 s\)",
                   r"sms o-second out: sending \((/\S+)\)", r"sms o-second out: sent \((/\S+), 0 s\)"]
        got = [re.fullmatch("phone-telephonyd: " + p, l) for p, l in zip(pattern, steps)]
        expect(len(steps) == 4 and all(got) and got[0][1] == got[1][1] != got[2][1] == got[3][1], said)

    # Off every network's reach (registration searching) or refused by it
    # but for emergency calls (denied, emergency only): a dial is refused
    # with the simulated modem's words, which the Shell says to the user,
    # rather than left to the modem; nothing reaches ModemManager.
    def off_network(reg, test):
        until(lambda: t.ok("status"), lambda s: s["registered"], "registered")
        n = len(w.log())
        try:
            ctl.Registration(reg)
            until(lambda: t.ok("status"), lambda s: not s["registered"], "off the network (registration %d)" % reg)
            test(n)
        finally:
            ctl.Registration(1)
        until(lambda: t.ok("status"), lambda s: s["registered"], "registered again")

    @case
    def dial_without_network():
        for reg, why in ((2, "not registered on the network"), (3, "emergency calls only"), (8, "emergency calls only")):
            def test(n):
                r = t.rpc("dial", number="10010")
                if r["ok"]:
                    t.ok("hangup", call_id=r["result"]["call_id"])
                expect(not r["ok"] and r["err"] == why, (reg, r))
                expect(not [e for e in since(n) if e.startswith("CreateCall")], since(n))
            off_network(reg, test)
        cid = t.ok("dial", number="10010")["call_id"]
        t.call(cid, "alerting")
        t.ok("hangup", call_id=cid)
        t.call(cid, "ended")

    # So is a message, stored as not sent by phone-smsd; the radio off
    # (airplane mode) refuses it too.
    @case
    def text_without_network():
        for reg, why in ((2, "not registered on the network"), (3, "emergency calls only")):
            def test(n):
                r = t.rpc("sms.send", to="10010", text="Anyone there?")
                expect(not r["ok"] and r["err"] == why, (reg, r))
                expect(not [e for e in since(n) if e.startswith(("Create ", "Send "))], since(n))
            off_network(reg, test)
        try:
            t.ok("radio.set", on=False)
            until(lambda: t.ok("status"), lambda s: not s["radio"], "the radio off")
            r = t.rpc("sms.send", to="10010", text="Anyone there?")
            expect(not r["ok"] and r["err"] == "the radio is off", r)
        finally:
            t.ok("radio.set", on=True)
        until(lambda: t.ok("status"), lambda s: s["registered"] and s["radio"], "registered again")
        n = len(w.log())
        sid = t.ok("sms.send", to="10010", text="Anyone there?")["id"]
        t.sms(lambda s: s["id"] == sid and s["state"] == "delivered", "delivered")
        keys = [e["key"] for e in t.ok("sms.pending")]
        expect(keys == [sid + "@sent", sid + "@delivered"], keys)
        t.ok("sms.ack", keys=keys)
        until(lambda: since(n), lambda log: "Delete Anyone there?" in log, "the message deleted")

    # ModemManager says the registration (Modem3gpp) and the modem's state
    # (Modem) in signals of their own, the state after. In between the
    # status used to say registered, with bars, while a dial, a message or
    # MMS was refused "not registered on the network" (and USSD went out):
    # text_without_network's send failed there. Registered as the radio
    # comes on and back in reach only once nothing is refused.
    @case
    def registered_only_once_it_can_send():
        def held(what, leave, come_back):
            until(lambda: t.ok("status"), lambda s: s["registered"], "registered")
            leave()
            until(lambda: t.ok("status"), lambda s: not s["registered"] and not s["operator"] and not s["rat"], "off the network " + what)
            n = len(w.log())
            ctl.HoldRegistered(True)
            try:
                come_back()
                st = until(lambda: t.ok("status"), lambda s: s["operator"] == NET["operator"] and s["rat"] == "4G",
                           "the registration but not the state " + what)
                expect(not st["registered"] and st["signal"] == 0, (what, st))
                for method, params in (("dial", {"number": "10010"}), ("sms.send", {"to": "10010", "text": "Anyone there?"}),
                                       ("ussd.initiate", {"code": "*100#"}), ("mms.connect", {})):
                    r = t.rpc(method, **params)
                    expect(not r["ok"] and r["err"] == "not registered on the network", (what, method, r))
                expect(not [e for e in since(n) if e.startswith(("CreateCall", "Create ", "Initiate", "Connect"))], since(n))
            finally:
                ctl.HoldRegistered(False)
                t.rpc("mms.disconnect")
            st = until(lambda: t.ok("status"), lambda s: s["registered"], "registered " + what)
            expect(st["signal"] == 3, st)
        held("(radio on)", lambda: t.ok("radio.set", on=False), lambda: t.ok("radio.set", on=True))
        held("(back in reach)", lambda: ctl.Registration(2), lambda: ctl.Registration(1))
        sid = t.ok("sms.send", to="10010", text="Anyone there?")["id"]
        t.sms(lambda s: s["id"] == sid and s["state"] == "delivered", "delivered")
        t.ok("sms.ack", keys=[sid + "@sent", sid + "@delivered"])
        until(lambda: t.ok("status"), lambda s: s["data_state"] == "connected", "the data link back")

    # Airplane mode on and straight off again: ModemManager takes the
    # Enable(false) late, the modem registered meanwhile, and goes off the
    # network as it takes it. The status says registered, with bars, only
    # once the modem is back, and nothing goes to it before: the status
    # used to say registered in between while a message was refused
    # (text_without_network's send failed there now and then).
    @case
    def radio_back_on_before_the_modem_went_off():
        until(lambda: t.ok("status"), lambda s: s["registered"] and s["data_state"] == "connected", "registered, the data link up")
        n = len(w.log())
        ctl.Slow("Enable", 1000)
        t.ok("radio.set", on=False)
        t.ok("radio.set", on=True)
        st = t.ok("status")
        expect(st["radio"] and not st["registered"] and st["signal"] == 0, st)
        for method, params in (("dial", {"number": "10010"}), ("sms.send", {"to": "10010", "text": "Anyone there?"}),
                               ("ussd.initiate", {"code": "*100#"})):
            r = t.rpc(method, **params)
            expect(not r["ok"] and r["err"] == "not registered on the network", (method, r))
        log = until(lambda: since(n), lambda log: "Enable True" in log, "enabled again")
        early = log[:log.index("Enable True")]
        expect(not [e for e in early if e.startswith(("CreateCall", "Create ", "Initiate", "Connect"))], log)
        until(lambda: t.ok("status"), lambda s: s["registered"] and s["data_state"] == "connected", "registered again, the data link up")
        sid = t.ok("sms.send", to="10010", text="Anyone there?")["id"]
        t.sms(lambda s: s["id"] == sid and s["state"] == "delivered", "delivered")
        t.ok("sms.ack", keys=[sid + "@sent", sid + "@delivered"])

    # An emergency number dialled as airplane mode goes on, before
    # ModemManager has taken the modem off: the call waits for the modem
    # to be enabled again rather than go out on one about to be disabled,
    # which would cut it off.
    @case
    def emergency_call_as_the_modem_goes_off():
        until(lambda: t.ok("status"), lambda s: s["registered"] and s["data_state"] == "connected", "registered, the data link up")
        n = len(w.log())
        ctl.Slow("Enable", 1000)
        t.ok("radio.set", on=False)
        sos = t.ok("dial", number="112")["call_id"]
        try:
            t.call(sos, "alerting")
            log = since(n)
            expect("Enable True" in log and "CreateCall 112" in log and log.index("Enable True") < log.index("CreateCall 112"), log)
        finally:
            t.ok("hangup", call_id=sos)
        t.call(sos, "ended")
        until(lambda: t.ok("status"), lambda s: s["registered"] and s["data_state"] == "connected", "registered again, the data link up")

    # An emergency call still goes to the modem off the network, which
    # tries every network within reach; one the modem fails there ends
    # with cause no-network, which the user is told in words, not the
    # modem's.
    @case
    def emergency_call_without_network():
        for reg in (2, 3):
            def test(n):
                sos = t.ok("dial", number="112")["call_id"]
                expect(t.call(sos, "dialing")["emergency"], "an emergency call")
                until(lambda: since(n), lambda log: "CreateCall 112" in log, "the emergency call placed (registration %d)" % reg)
                t.call(sos, "alerting")
                t.ok("hangup", call_id=sos)
                t.call(sos, "ended")
            off_network(reg, test)

        def failed(n):
            ctl.Refuse("Start", "no network within reach", False)
            sos = t.ok("dial", number="112")["call_id"]
            c = t.call(sos, "ended")
            expect(c["reason"] == "failed" and c["cause"] == "no-network" and c["emergency"], c)
        off_network(2, failed)
        ctl.Refuse("Start", "the modem gave up", False)
        cid = t.ok("dial", number="10010")["call_id"]
        c = t.call(cid, "ended")
        expect(c["reason"] == "failed" and c["cause"] == "modem", c)

    # A long Chinese message (UCS-2: four parts, which ModemManager makes)
    # goes to Messaging.Create whole; a call rings while Send waits on the
    # network and is answered, and the message is still sent and delivered.
    # One coming in parts arrives whole.
    @case
    def long_chinese_sms_and_a_call_meanwhile():
        text = "\u4eca\u665a\u4e03\u70b9\u5728\u5c0f\u533a\u95e8\u53e3\u89c1\uff0c\u522b\u5fd8\u4e86\u5e26\u4f1e\u3002" * 15
        expect(len(text) == 255, len(text))
        ctl.Slow("Send", 1500)
        sid = t.ok("sms.send", to="10010", text=text, id="o-long")["id"]
        t.sms(lambda s: s["id"] == sid and s["state"] == "sending", "sending")
        path = str(ctl.Ring("13900004444"))
        c = t.call(None, "incoming")
        t.ok("answer", call_id=c["id"])
        t.call(c["id"], "active")
        expect(not [e for e in t.events if e.get("event") == "sms" and e["sms"]["id"] == sid and e["sms"]["state"] != "sending"],
               "sent before the network took it")
        s = t.sms(lambda s: s["id"] == sid and s["state"] == "sent", "sent with the call up")
        expect(s["text"] == text, s)
        t.sms(lambda s: s["id"] == sid and s["state"] == "delivered", "delivered")
        expect("Create 10010 " + text in w.log(), w.log()[-5:])
        t.ok("sms.ack", keys=[sid + "@sent", sid + "@delivered"])
        expect([x["state"] for x in t.ok("calls")] == ["active"], t.ok("calls"))
        ctl.Remote(path, "hangup")
        t.call(c["id"], "ended")
        ctl.Receive("10086", text, True)
        s = t.sms(lambda s: s["dir"] == "in" and s["peer"] == "10086" and s["text"] == text, "a long Chinese message in parts")
        t.ok("sms.ack", keys=[s["id"]])
        until(lambda: ctl.Stored(), lambda m: text not in m, "the modem's copy deleted")

    @case
    def receive_sms_in_parts():
        ctl.Receive("10086", NET["sms_replies"]["10086"], True)
        s = t.sms(lambda s: s["dir"] == "in" and s["peer"] == "10086", "multipart")
        expect(s["text"] == NET["sms_replies"]["10086"], s)
        expect([e["key"] for e in pending(lambda e: e["event"] == "sms" and e["sms"]["dir"] == "in")] == [s["id"]], "pending")
        t.ok("sms.ack", keys=[s["id"]])
        until(lambda: ctl.Stored(), lambda m: NET["sms_replies"]["10086"] not in m, "the modem's copy deleted")
        expect(not [e for e in t.events if e.get("event") == "sms"], "delivered once")

    @case
    def unacknowledged_sms_survives_a_restart():
        nonlocal t
        ctl.Receive("10010", "Keep me", False)
        s = t.sms(lambda s: s["text"] == "Keep me", "received")
        before = len(w.log())
        t = w.restart_tel()
        again = until(lambda: pending(lambda e: e["key"] == s["id"]), lambda m: m, "the same message after the restart")
        expect(again[0]["sms"]["text"] == "Keep me", again)
        t.ok("sms.ack", keys=[s["id"]])
        until(lambda: w.log(), lambda log: "Delete Keep me" in log, "the modem's copy deleted")
        # The bearer up with the SIM's APN stays across the restart; the
        # modem's attach APN is the SIM's already.
        until(lambda: t.ok("status"), lambda st: st["data_state"] == "connected" and st["data_apn"] == "cmnet", "the data link")
        time.sleep(0.3)
        expect(not [e for e in w.log()[before:] if e.startswith(("Disconnect", "Connect", "SetInitialEpsBearerSettings"))], w.log()[before:])

    # The data partition full (19-core-apps.md §1.6): telephonyd's state
    # directory takes no write and phone-smsd, which cannot store a message
    # either, does not acknowledge it. telephonyd restarting before there is
    # room loses nothing: telephony.json never had the message, but the
    # modem's storage keeps it until smsd has it, and ModemManager lists it
    # again under the same id. Once there is room smsd takes it once and the
    # modem's copy goes.
    @case
    def held_sms_survives_a_restart_on_a_full_disk():
        nonlocal t
        state = os.path.join(w.tmp, "state")
        saved = os.path.join(state, "telephony", "telephony.json")
        text = "Held while the disk is full"
        try:
            t = w.restart_tel(state=state)
            until(lambda: t.ok("status"), lambda st: st["registered"], "registered")
            ctl.Receive("10010", "Before the disk filled", False)
            s = t.sms(lambda s: s["text"] == "Before the disk filled", "received with room")
            t.ok("sms.ack", keys=[s["id"]])
            until(lambda: ctl.Stored(), lambda m: "Before the disk filled" not in m, "the modem's copy deleted")
            w.fill(state, True)
            mark = len(w.lines)
            ctl.Receive("10086", text, False)
            s = t.sms(lambda s: s["text"] == text, "received on a full disk")
            refused = "phone-telephonyd: state: %s: not written: " % saved
            until(lambda: w.journal(mark), lambda j: any(l.startswith(refused) for l in j), "telephony.json not written")
            with open(saved, encoding="utf-8") as f:
                expect(json.load(f)["pending"] == [], "telephony.json as it was before the disk filled")
            t = w.restart_tel(state=state)
            again = until(lambda: pending(lambda e: e["key"] == s["id"]), lambda m: m, "the held message after the restart")
            expect(len(again) == 1 and again[0]["sms"]["text"] == text, again)
            got = [l for l in w.runs[-1] if l.startswith("phone-telephonyd: sms %s in: received (" % s["id"])]
            expect(len(got) == 1, w.runs[-1])
            w.fill(state, False)
            t.events.clear()
            expect(t.ok("sms.ack", keys=[s["id"]]) == {"acked": 1}, "acked")
            until(lambda: ctl.Stored(), lambda m: text not in m, "the modem's copy deleted")
            time.sleep(0.3)
            expect(not t.ok("sms.pending"), "nothing pending")
            expect(not [e for e in t.events if e.get("event") == "sms" and e["sms"]["id"] == s["id"]], "offered again: %s" % t.events)
        finally:
            w.fill(state, False)
            t = w.restart_tel()
        until(lambda: t.ok("status"), lambda st: st["registered"] and st["data_state"] == "connected", "registered, the data link up")

    # Airplane mode: ModemManager drops its message objects as it disables
    # the modem, and announces what the storage kept, under new paths, as
    # it enables it again. A message phone-smsd took meanwhile (its delete
    # finds nothing) is offered again with the same id, and deleted then.
    @case
    def received_sms_across_airplane_mode():
        ctl.Receive("10010", "Through airplane mode", False)
        s = t.sms(lambda s: s["text"] == "Through airplane mode", "received")
        first = [str(p) for p in ctl.Messages()]
        try:
            t.ok("radio.set", on=False)
            until(lambda: t.ok("status"), lambda st: not st["radio"] and not st["registered"], "the radio off")
            until(lambda: ctl.Messages(), lambda m: not m, "the message objects dropped")
            t.ok("sms.ack", keys=[s["id"]])
            time.sleep(0.3)
            expect("Through airplane mode" in ctl.Stored(), ctl.Stored())
        finally:
            t.ok("radio.set", on=True)
        until(lambda: t.ok("status"), lambda st: st["registered"], "registered again")
        again = until(lambda: pending(lambda e: e["key"] == s["id"]), lambda m: m, "the same message offered again")
        expect(again[0]["sms"]["text"] == "Through airplane mode" and [str(p) for p in ctl.Messages()] != first, again)
        t.ok("sms.ack", keys=[s["id"]])
        until(lambda: ctl.Stored(), lambda m: "Through airplane mode" not in m, "deleted under its new path")
        until(lambda: t.ok("status"), lambda st: st["data_state"] == "connected", "the data link back")

    # busybox and the directory of its tools the phone's scripts use, as
    # on the phone, to go ahead of the host's on PATH (mmcli the host's,
    # against the mock).
    def busybox():
        box = shutil.which("busybox")
        expect(box and shutil.which("mmcli"), "busybox and mmcli (make mm-selftest's container has them)")
        tools = os.path.join(w.tmp, "busybox")
        if not os.path.isdir(tools):
            os.makedirs(tools)
            for applet in ("sed", "grep", "tail", "head", "cut", "tr", "wc", "date", "sleep", "mktemp", "id", "pidof", "cat",
                           "rm", "mv"):
                os.symlink(box, os.path.join(tools, applet))
        return box, tools

    # The tester's report (phone-sms-diag), in busybox's shell with its
    # tools as on the phone, mmcli against the mock: ModemManager in DEBUG
    # for the minute and back to its MSG after it, also when interrupted;
    # with -t a text sent (and its object deleted); the storages and the
    # messages held, without numbers or texts; the IMSA client bound, asked
    # twice and let go; the routes; no cell identity; the SIM's "memory
    # capacity exceeded" flag; ModemManager's log from busybox's syslog file
    # when the journal has none of it (report 018: the minute's was empty),
    # since boot and for the minute alone.
    @case
    def sms_diag():
        fake = os.path.join(w.tmp, "diagbin")
        os.makedirs(fake, exist_ok=True)
        qmi_log = os.path.join(w.tmp, "qmicli.log")
        for name, body in (("qmicli", QMICLI % qmi_log), ("journalctl", JOURNALCTL), ("systemctl", "#!/bin/sh\necho active\n")):
            with open(os.path.join(fake, name), "w") as f:
                f.write(body)
            os.chmod(os.path.join(fake, name), 0o755)
        box, tools = busybox()
        smsd_log = os.path.join(w.tmp, "smsd.log")
        with open(smsd_log, "w") as f:
            f.write("op=add state=None n=1 dir=in at=03:38:10 text_len=3 peer=+8613912345678\n")
        syslog = os.path.join(w.tmp, "messages")
        with open(syslog, "w") as f:
            f.write(SYSLOG)
        env = dict(os.environ, PATH=fake + ":" + tools + ":" + os.environ["PATH"],
                   PHONE_SMS_DIAG_IMS_STATUS=os.path.join(w.tmp, "ims-status"), PHONE_SMS_DIAG_SMSD_LOG=smsd_log,
                   PHONE_SMS_DIAG_SYSLOG=syslog)
        w.ims("registered")

        def diag(report, secs, *more, **kw):
            return subprocess.Popen([box, "sh", DIAG, "-s", str(secs), "-o", report] + list(more),
                                    env=dict(env, **kw.pop("more_env", {})),
                                    stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, **kw)

        report = os.path.join(w.tmp, "sms-diag.txt")
        n = len(w.log())
        p = diag(report, 3, "-t", "13800000000")
        s = None
        try:
            until(lambda: w.log()[n:], lambda log: "SetLogging DEBUG" in log, "ModemManager in DEBUG")
            with open(syslog, "a") as f:
                f.write(SYSLOG_MINUTE)
            ctl.Receive("10010", "Sent during the minute", False)
            s = t.sms(lambda s: s["text"] == "Sent during the minute", "the text sent during the minute")
            _, err = p.communicate(timeout=60)
        finally:
            if p.poll() is None:
                p.kill()
            if s:
                t.ok("sms.ack", keys=[s["id"]])
        log = w.log()[n:]
        expect(p.returncode == 0 and "send a text to this phone now" in err, (p.returncode, err))
        expect(log.index("SetLogging DEBUG") < log.index("SetLogging MSG"), log)
        expect("Send 13800000000" in log and [e for e in log if e.startswith("Delete Kario phone-sms-diag")], log)
        with open(report, encoding="utf-8") as f:
            text = f.read()
        for want in ("supported storages: sm, me", "default storages: me", "state received, pdu-type deliver, storage me",
                     "number of 5 digits, text 22 bytes", "SMS service", "Status: 'available'", "Receipt Action: transfer-only",
                     "IMS voice support: 'yes'", "<number> is in this line", "peer=<number>", "registered",
                     "modem.3gpp.registration-state", "ModemManager's log level back to MSG"):
            expect(want in text, (want, text))
        for never in ("13800000000", "8613912345678", "Sent during the minute", "Cell ID", "10010", "dropbear"):
            expect(never not in text, (never, text))
        for want in ("memory capacity exceeded: set", "Revision: 'MPSS.AT.4.0", "ModemManager started as: (not running)",
                     "nothing from ModemManager in the journal since boot"):
            expect(want in text, (want, text))
        boot = text.split("\n== %s since boot: ModemManager" % syslog, 1)[-1].split("\n== ", 1)[0]
        minute = text.split("\n== the minute: ModemManager in %s\n" % syslog, 1)[-1].split("\n== ", 1)[0]
        expect("new MT message indications enabled" in boot and "handed over" not in boot, boot)
        expect("handed over unstored over IMS" in minute and "indications enabled" not in minute, minute)
        with open(qmi_log, encoding="utf-8") as f:
            imsa = [l.split() for l in f if "--imsa-" in l]
        expect(len(imsa) == 3 and "--client-no-release-cid" in imsa[0] and "--imsa-bind=0" in imsa[0], imsa)
        expect("--client-cid=7" in imsa[1] and "--client-no-release-cid" in imsa[1], imsa)
        expect("--client-cid=7" in imsa[2] and "--client-no-release-cid" not in imsa[2], imsa)
        until(lambda: ctl.Stored(), lambda m: "Sent during the minute" not in m, "the modem's copy deleted")

        # Ctrl-C during the minute (the whole process group, as a terminal),
        # ModemManager's log in the journal (phone-journal.conf).
        n = len(w.log())
        cut = os.path.join(w.tmp, "sms-diag-cut.txt")
        p = diag(cut, 30, start_new_session=True, more_env={"MM_JOURNAL": "1"})
        until(lambda: w.log()[n:], lambda log: "SetLogging DEBUG" in log, "ModemManager in DEBUG")
        time.sleep(0.5)
        os.killpg(p.pid, signal.SIGINT)
        _, err = p.communicate(timeout=20)
        log = w.log()[n:]
        expect(p.returncode == 130 and "SetLogging MSG" in log[log.index("SetLogging DEBUG"):], (p.returncode, log, err))
        with open(cut, encoding="utf-8") as f:
            text = f.read()
        expect("ModemManager's log level back to MSG" in text, "the cut report")
        expect("== journal since boot: ModemManager" in text and "nothing from ModemManager" not in text
               and "%s since boot" % syslog not in text, text)

        # Without -o the report goes into smsd/ (43-phone-partitions.md
        # §11.3). One the script left at the state directory's top before
        # goes there once, and the run's replaces it; with no smsd/ (or a
        # locked one) it stays at the top.
        state = os.path.join(w.tmp, "state")
        os.makedirs(state, exist_ok=True)
        old, new = os.path.join(state, "sms-diag.txt"), os.path.join(state, "smsd", "sms-diag.txt")
        with open(old, "w") as f:
            f.write("a report from before\n")
        places = dict(env, PHONE_SMS_DIAG_REPORT=new, PHONE_SMS_DIAG_REPORT_WAS=old)
        p = subprocess.run([box, "sh", DIAG, "-s", "0"], env=places, capture_output=True, text=True, timeout=60)
        expect("the report from before stays in %s" % old in p.stderr and os.path.exists(old) and not os.path.exists(new),
               (p.returncode, p.stderr))
        os.mkdir(os.path.dirname(new))
        p = subprocess.run([box, "sh", DIAG, "-s", "0"], env=places, capture_output=True, text=True, timeout=60)
        expect(p.returncode == 0 and "the report from before moved from %s to %s" % (old, new) in p.stderr
               and "written to %s" % new in p.stderr and not os.path.exists(old), (p.returncode, p.stderr))
        with open(new, encoding="utf-8") as f:
            text = f.read()
        expect(text.startswith("phone-sms-diag ") and "a report from before" not in text, text)

    @case
    def cell_broadcast():
        until(lambda: w.log(), lambda log: "SetChannels 4352-4359,4370-4400" in log, "the alert channels chosen")
        ctl.Broadcast(4370, 12, "Earthquake drill")
        ev = t.wait("cell broadcast", lambda e: e.get("event") == "cb")
        cb = ev["cb"]
        expect(cb["channel"] == 4370 and cb["serial"] == 12 << 4 and cb["text"] == "Earthquake drill" and ev["key"] == cb["id"], ev)
        expect(len(ctl.Broadcasts()) == 1 and [e["key"] for e in t.ok("sms.pending")] == [cb["id"]], "kept until smsd has it")
        t.ok("sms.ack", keys=[cb["id"]])
        until(lambda: ctl.Broadcasts(), lambda b: not b, "the modem's copy deleted")
        expect("DeleteCbm Earthquake drill" in w.log(), w.log())

    # ModemManager failing to give a cell broadcast it announced (busy):
    # asked again as a message is, and the alert comes. It used to be lost
    # for good: no storage keeps a cell broadcast for ModemManager to list
    # again. The journal names the object, not the text.
    @case
    def cell_broadcast_read_again():
        mark = len(w.lines)
        ctl.Refuse("CbmGetAll", "the modem is busy", False)
        ctl.Broadcast(4370, 13, "Read this alert again")
        cb = t.wait("the alert, read again", lambda e: e.get("event") == "cb" and e["cb"]["text"] == "Read this alert again")["cb"]
        said = [l for l in w.journal(mark) if "cannot read it" in l]
        line = r"phone-telephonyd: cell broadcast %s/CBM/\d+: cannot read it: the modem is busy; again in 1 s" % ROOT
        expect(len(said) == 1 and re.fullmatch(line, said[0]), w.journal(mark))
        expect(not [l for l in w.journal(mark) if "Read this alert again" in l], w.journal(mark))
        t.ok("sms.ack", keys=[cb["id"]])
        until(lambda: ctl.Broadcasts(), lambda b: not b, "the modem's copy deleted")

    # A Delete ModemManager could not do (the modem busy) is asked again
    # after 5 s, a received message's and a cell broadcast's alike. Both
    # used to stay: the message on the modem, filling its storage, until the
    # next enable listed it again; the cell broadcast in ModemManager.
    @case
    def delete_asked_again():
        ctl.Receive("10010", "Delete me again", False)
        s = t.sms(lambda s: s["text"] == "Delete me again", "the message")
        before = set(ctl.Broadcasts())
        ctl.Broadcast(4371, 14, "Delete this alert again")
        cb = t.wait("the alert", lambda e: e.get("event") == "cb" and e["cb"]["text"] == "Delete this alert again")["cb"]
        alert = set(ctl.Broadcasts()) - before
        expect(len(alert) == 1, alert)
        mark, n = len(w.lines), len(w.log())
        ctl.Refuse("Delete", "the modem is busy", False)
        ctl.Refuse("DeleteCbm", "the modem is busy", False)
        expect(t.ok("sms.ack", keys=[s["id"], cb["id"]]) == {"acked": 2}, "acked")
        asked = time.time()
        until(lambda: (list(ctl.Stored()), set(ctl.Broadcasts())),
              lambda got: "Delete me again" not in got[0] and not (got[1] & alert), "both deleted, asked again", timeout=10)
        waited = time.time() - asked
        log = since(n)
        expect(log.count("Delete Delete me again") == 2 and log.count("DeleteCbm Delete this alert again") == 2, log)
        expect(4.5 <= waited < 7, "deleted %.1f s after the refusal" % waited)
        said = [l for l in w.journal(mark) if l.endswith(" from the modem: the modem is busy; again in 5 s")]
        expect(len(said) == 2, w.journal(mark))
        deleted = "phone-telephonyd: sms %s in: deleted from the modem" % s["id"]
        j = until(lambda: w.journal(mark), lambda j: any(l.startswith(deleted) for l in j), "the deletion in the journal")
        expect(not [l for l in j if "10010" in l or "Delete me again" in l or "Delete this alert again" in l], j)

    @case
    def radio_changes():
        ctl.Radio(10, NR | LTE)
        st = t.status(lambda s: s["rat"] == "5G", "5G")
        expect(st["signal"] == 1, st)
        ctl.Radio(90, LTE)
        st = t.status(lambda s: s["signal"] == 4, "full signal")
        expect(st["rat"] == "4G" and t.ok("status")["signal"] == 4, st)

    # On 4G a call needs IMS (VoLTE) or a fallback to 2G or 3G. Without
    # IMS, one the network ends before it rings (the mock: a number ending
    # 404) or the modem will not start fails with the registration the IMS
    # program says, which the screens show; with IMS registered, on 2G, or
    # once it rang, its end is what it was.
    @case
    def volte_not_registered():
        w.ims("not-registered")
        cid = t.ok("dial", number="10086404")["call_id"]
        c = ended_failed(cid, "the network ended the call before it rang")
        expect(c.get("ims") == "not-registered", c)
        ctl.Refuse("Start", "Couldn't start call: QMI protocol error (48): 'InvalidOperation'", True)
        cid = t.ok("dial", number="10010")["call_id"]
        c = ended_failed(cid, "Couldn't start call")
        expect(c.get("ims") == "not-registered", c)
        cid = t.ok("dial", number="10010")["call_id"]
        t.call(cid, "alerting")
        ctl.Remote(w.mm_calls()[0], "hangup")
        c = t.call(cid, "ended")
        expect(c["reason"] == "remote" and "ims" not in c, c)
        until(lambda: w.mm_calls(), lambda calls: not calls, "the call deleted")
        w.ims("registered")
        cid = t.ok("dial", number="10086404")["call_id"]
        c = t.call(cid, "ended")
        expect(c["reason"] == "remote" and "ims" not in c, c)
        until(lambda: w.mm_calls(), lambda calls: not calls, "the call deleted")
        w.ims("not-registered")
        ctl.Radio(90, GSM)
        t.status(lambda s: s["rat"] == "2G", "on 2G")
        cid = t.ok("dial", number="10086404")["call_id"]
        c = t.call(cid, "ended")
        expect(c["reason"] == "remote" and "ims" not in c, c)
        until(lambda: w.mm_calls(), lambda calls: not calls, "the call deleted")
        os.remove(os.path.join(w.tmp, "ims"))
        ctl.Radio(90, LTE)
        t.status(lambda s: s["rat"] == "4G", "4G again")

    # The status says what the IMS program last said while registered on
    # 4G or 5G (the status bar's VoLTE mark and Settings show it): asked
    # when the access technology changes, and again while registering;
    # unknown when the program fails, and off 4G and 5G.
    @case
    def volte_status():
        expect(t.ok("status")["ims"] == "unknown", "the program fails")
        w.ims("registering")
        ctl.Radio(90, NR | LTE)
        st = t.status(lambda s: s["ims"] == "registering" and s["rat"] == "5G", "registering on 5G")
        expect(t.ok("status")["ims"] == "registering", st)
        w.ims("registered")
        t.status(lambda s: s["ims"] == "registered", "registered, asked again", timeout=10)
        ctl.Radio(90, GSM)
        st = t.status(lambda s: s["rat"] == "2G", "on 2G")
        expect(st["ims"] == "unknown", st)
        ctl.Radio(90, LTE)
        t.status(lambda s: s["rat"] == "4G" and s["ims"] == "registered", "registered on 4G")
        os.remove(os.path.join(w.tmp, "ims"))
        ctl.Radio(90, NR | LTE)
        t.status(lambda s: s["rat"] == "5G" and s["ims"] == "unknown", "unknown once the program fails")
        ctl.Radio(90, LTE)
        t.status(lambda s: s["rat"] == "4G", "4G again")

    def ussd_event(what):
        return t.wait("ussd " + what, lambda e: e.get("event") == "ussd")

    def no_ussd_events():
        time.sleep(0.2)
        t.ok("status")
        expect(not [e for e in t.events if e.get("event") == "ussd"], t.events)

    @case
    def ussd_done():
        r = t.ok("ussd.initiate", code="*100#")
        expect(r == {"state": "done", "text": NET["ussd_answers"]["*100#"]}, r)
        r = t.ok("ussd.initiate", code="*123#")
        expect(r == {"state": "done", "text": NET["ussd_unknown"]}, r)
        expect("Initiate *100#" in w.log() and "Initiate *123#" in w.log(), w.log())
        r = t.rpc("ussd.initiate", code="100#")
        expect(not r["ok"] and r["err"] == "invalid code", r)
        r = t.rpc("ussd.respond", text="1")
        expect(not r["ok"] and r["err"] == "no ussd session", r)
        no_ussd_events()

    @case
    def ussd_menu():
        r = t.ok("ussd.initiate", code="*101#")
        expect(r == {"state": "input", "text": NET["ussd_menu"]}, r)
        r = t.rpc("ussd.initiate", code="*100#")
        expect(not r["ok"] and r["err"] == "ussd session open", r)
        r = t.ok("ussd.respond", text="9")
        expect(r == {"state": "input", "text": NET["ussd_menu_retry"] + "\n" + NET["ussd_menu"]}, r)
        r = t.ok("ussd.respond", text="2")
        expect(r == {"state": "done", "text": NET["ussd_menu_answers"]["2"]}, r)
        expect("Respond 9" in w.log() and "Respond 2" in w.log(), w.log())
        no_ussd_events()

    @case
    def ussd_network():
        ctl.UssdNetwork("Your plan renews tomorrow.", False)
        ev = ussd_event("notification")
        expect(ev["state"] == "notify" and ev["text"] == "Your plan renews tomorrow.", ev)
        ctl.UssdNetwork("Reply 1 to renew your plan", True)
        ev = ussd_event("request")
        expect(ev["state"] == "input" and ev["text"] == "Reply 1 to renew your plan", ev)
        r = t.ok("ussd.respond", text="1")
        expect(r == {"state": "done", "text": NET["ussd_received"]}, r)
        expect("Respond 1" in w.log(), w.log())
        no_ussd_events()

    @case
    def ussd_cancel():
        expect(t.ok("ussd.initiate", code="*101#")["state"] == "input", "the menu")
        expect(t.ok("ussd.cancel") == {}, "cancel")
        until(lambda: w.log(), lambda log: "Cancel" in log, "Cancel on the modem")
        r = t.rpc("ussd.respond", text="1")
        expect(not r["ok"] and r["err"] == "no ussd session", r)
        expect(t.ok("ussd.cancel") == {}, "cancel without a session")
        expect(t.ok("ussd.initiate", code="*100#")["state"] == "done", "a new session")
        no_ussd_events()

    @case
    def ussd_ended_by_network():
        expect(t.ok("ussd.initiate", code="*101#")["state"] == "input", "the menu")
        ctl.UssdEnd()
        ev = ussd_event("end")
        expect(ev["state"] == "done" and ev["text"] == "", ev)
        r = t.rpc("ussd.respond", text="1")
        expect(not r["ok"] and r["err"] == "no ussd session", r)

    @case
    def sim_pin():
        ctl.LockSim("1234")
        st = t.status(lambda s: s["sim"] == "pin", "the SIM asking for its PIN")
        expect(st["sim_tries"] == 3 and not st["registered"], st)
        expect(not t.rpc("dial", number="10010").get("ok"), "dial with a locked SIM")
        sos = t.ok("dial", number="911")["call_id"]
        t.call(sos, "dialing")
        t.ok("hangup", call_id=sos)
        t.call(sos, "ended")
        expect(not t.rpc("sim.unlock", pin="12").get("ok"), "a two-digit PIN")
        t.ok("sim.unlock", pin="0000")
        ev = t.wait("unlock", lambda e: e.get("event") == "unlock")
        expect(not ev["ok"] and "Incorrect" in ev["err"], ev)
        expect(t.ok("status")["sim_tries"] == 2, t.ok("status"))
        t.ok("sim.unlock", pin="1234")
        expect(t.wait("unlock", lambda e: e.get("event") == "unlock")["ok"], "unlocked")
        st = t.status(lambda s: s["registered"], "registered after the PIN")
        expect(st["sim"] == "ready" and st["sim_tries"] == 0, st)
        # Already in that status, maybe: no status need follow it.
        st = until(lambda: t.ok("status"), lambda s: s.get("sim_emergency_numbers") == ["000"], "the SIM's emergency numbers")
        expect("000" in st["emergency_numbers"] and st["emergency_country"] == "CN", st)
        log = w.log()
        last_pin = len(log) - 1 - log[::-1].index("SendPin")
        expect("Enable True" in log[last_pin:], log)

    @case
    def sim_puk():
        ctl.LockSim("1234")
        t.status(lambda s: s["sim"] == "pin", "locked again")
        for _ in range(3):
            t.ok("sim.unlock", pin="0000")
            t.wait("unlock", lambda e: e.get("event") == "unlock")
        st = until(lambda: t.ok("status"), lambda s: s["sim"] == "puk", "the SIM asking for its PUK")
        expect(st["sim_tries"] == 10, st)
        t.ok("sim.unlock", puk="12345678", pin="4321")
        expect(t.wait("unlock", lambda e: e.get("event") == "unlock")["ok"], "PUK accepted")
        t.status(lambda s: s["registered"], "registered after the PUK")

    @case
    def sim_pin_settings():
        # Settings › SIM lock on ModemManager: Sim.EnablePin and Sim.ChangePin; the
        # lock's state is the 3GPP interface's EnabledFacilityLocks.
        until(lambda: t.ok("status"), lambda s: s["registered"] and s["pin_lock"], "the PIN lock on after the PUK")
        t.ok("sim.change_pin", pin="4321", new_pin="2468")
        expect(t.wait("changed", lambda e: e.get("event") == "pin")["ok"], "PIN changed")
        t.ok("sim.pin_lock", pin="4321", on=False)
        ev = t.wait("wrong PIN", lambda e: e.get("event") == "pin")
        expect(not ev["ok"] and "Incorrect" in ev["err"], ev)
        t.ok("sim.pin_lock", pin="2468", on=False)
        expect(t.wait("lock off", lambda e: e.get("event") == "pin")["ok"], "lock off")
        # The property change may come before the method's answer.
        until(lambda: t.ok("status"), lambda st: not st["pin_lock"], "the PIN lock off")
        expect(not t.rpc("sim.change_pin", pin="2468", new_pin="1357").get("ok"), "change with the lock off")
        expect("ChangePin" in w.log() and "EnablePin False" in w.log(), w.log())

    def connected(what, pred=lambda s: True):
        return until(lambda: t.ok("status"), lambda s: s["data_state"] == "connected" and "data_ip" in s and pred(s), what)

    def data_case(fn):
        """A data case leaves the data link as it found it (at home, the
        switches on, the database's APNs, no MMS link), also when it fails."""
        def run():
            try:
                fn()
            finally:
                ctl.Register(False, NET["sim_mcc"] + NET["sim_mnc"])
                for method, params in (("roaming.set", {"on": False, "national": True}), ("apn.set", {"op": "reset"}),
                                       ("mms.disconnect", {}), ("data.set", {"on": True})):
                    t.rpc(method, **params)
        run.__name__ = fn.__name__
        return case(run)

    # The SIM is China Mobile's (46000): the database's cmnet, IPv4 and
    # IPv6, through Simple.Connect; the bearer's addresses in the status.
    @data_case
    def mobile_data():
        st = connected("the data link up")
        expect(st["data"] and "wwan0" in st["data_ifaces"] and "cdc-wdm0" not in st["data_ifaces"], st)
        expect(st["data_apn"] == "cmnet" and st["sim_mnc"] == NET["sim_mnc"] and st["spn"] == NET["spn"], st)
        # The first bearer at start-up already has the SIM's APN.
        connects = [e for e in w.log() if e.startswith("Connect")]
        expect(connects and connects[0] == "Connect apn=cmnet ip-type=4 apn-type=2 allow-roaming=0", connects)
        ip = st["data_ip"]
        expect(ip["iface"] == "wwan0" and ip["mtu"] == 1400, ip)
        expect(ip["ipv4"] == {"method": "static", "address": "100.71.32.5", "prefix": 30, "gateway": "100.71.32.6",
                              "dns": ["100.71.0.53", "100.71.0.54"]}, ip)
        expect(ip["ipv6"] == {"method": "static", "address": "2001:db8:4600:71::5", "prefix": 64, "dns": ["2001:db8:4600::53"]}, ip)
        t.ok("data.set", on=False)
        st = until(lambda: t.ok("status"), lambda s: s["data_state"] == "off", "the data link down")
        until(lambda: w.log(), lambda log: "Disconnect cmnet" in log, "Simple.Disconnect of the data bearer")
        expect(st["registered"] and not st["data"] and "wwan0" in st["data_ifaces"] and "data_ip" not in st, st)
        t.ok("data.set", on=True)
        connected("the data link up again")

    def ims_bearers():
        """VoLTE's IMS bearers as 81voltd brings them up (an APN, one IP
        family each, a profile, no apn-type) and one ModemManager typed IMS."""
        return [str(ctl.AddBearer({"apn": "ims", "ip-type": dbus.UInt32(1), "profile-id": dbus.Int32(2)}, "wwan1")),
                str(ctl.AddBearer({"apn": "ims", "ip-type": dbus.UInt32(2), "apn-type": dbus.UInt32(4)}, "wwan3"))]

    def all_up(paths):
        return all(ctl.BearerConnected(p) for p in paths)

    # The IMS bearers are not the data link and stay up whatever mobile
    # data does: off (only the data bearer goes), on again (a data bearer
    # connects beside them), telephonyd restarting beside them.
    @data_case
    def ims_bearer_left_alone():
        nonlocal t
        connected("the data link")
        ims = ims_bearers()
        try:
            time.sleep(0.3)
            st = connected("the data link beside IMS")
            expect(st["data_ip"]["iface"] == "wwan0" and st["data_apn"] == "cmnet", st)
            expect("wwan1" not in st["data_ifaces"] and "wwan3" not in st["data_ifaces"], st["data_ifaces"])
            before = len(w.log())
            t.ok("data.set", on=False)
            until(lambda: t.ok("status"), lambda s: s["data_state"] == "off", "the data link down")
            until(lambda: w.log()[before:], lambda log: "Disconnect cmnet" in log, "the data bearer disconnected")
            time.sleep(0.3)
            expect(all_up(ims) and "Disconnect all" not in w.log() and w.log()[before:] == ["Disconnect cmnet"], w.log()[before:])
            t.ok("data.set", on=True)
            st = connected("a data bearer beside IMS", lambda s: s["data_ip"]["iface"] == "wwan0")
            expect(w.log()[-1] == "Connect apn=cmnet ip-type=4 apn-type=2 allow-roaming=0" and all_up(ims), w.log()[before:])
            before = len(w.log())
            t = w.restart_tel()
            st = connected("the data link after a restart beside IMS")
            time.sleep(0.3)
            st = t.ok("status")
            expect(st["data_ip"]["iface"] == "wwan0" and "wwan1" not in st["data_ifaces"] and all_up(ims), st)
            expect(not [e for e in since(before) if e.startswith(("Disconnect", "Connect", "SetInitialEpsBearerSettings"))], since(before))
        finally:
            for p in ims:
                ctl.DropBearer(p)

    # 81voltd's IMS bearer outlives it, connected (report 019): the network
    # kept the phone's IMS registration and sent SMS over IMS while 81voltd
    # was stopped, and the 81voltd started again was refused the PDN
    # (call-already-present), IMS never registered again. Its unit's
    # ExecStopPost (ims-bearers-release, in busybox's shell with mmcli
    # against the mock) deletes its bearers, the refused one, and the IMS
    # ones of the APN ims, never telephonyd's data bearer, and the bearer
    # 81voltd asks for once started again connects.
    @data_case
    def ims_bearers_released():
        connected("the data link")
        bus = dbus.bus.BusConnection(w.address)
        objects = dbus.Interface(bus.get_object("org.freedesktop.ModemManager1", ROOT), "org.freedesktop.DBus.ObjectManager")
        modem = dbus.Interface(bus.get_object("org.freedesktop.ModemManager1", str(next(iter(objects.GetManagedObjects())))),
                               "org.freedesktop.ModemManager1.Modem")

        def voltd():
            """81voltd's bearer for the modem's IMS: Modem.CreateBearer, then Bearer.Connect."""
            path = str(modem.CreateBearer({"apn": "ims", "ip-type": dbus.UInt32(2), "profile-id": dbus.Int32(1)}))
            bearer = dbus.Interface(bus.get_object("org.freedesktop.ModemManager1", path), "org.freedesktop.ModemManager1.Bearer")
            try:
                bearer.Connect()
                return path, None
            except dbus.DBusException as e:
                return path, str(e)

        made = []
        try:
            first, err = voltd()
            made.append(first)
            expect(err is None and ctl.BearerConnected(first), err)
            made += ims_bearers()
            refused, err = voltd()
            made.append(refused)
            expect(err and "call-already-present" in err and not ctl.BearerConnected(refused), err)
            box, tools = busybox()
            n = len(w.log())
            run = subprocess.run([box, "sh", RELEASE], env=dict(os.environ, PATH=tools + ":" + os.environ["PATH"]),
                                 capture_output=True, text=True, timeout=60)
            expect(run.returncode == 0, (run.returncode, run.stdout, run.stderr))
            deleted = [e.split()[1] for e in since(n) if e.startswith("DeleteBearer ")]
            expect(sorted(deleted) == sorted(made), (deleted, made, run.stdout))
            expect("ims-bearers-release: deleted %s (apn ims, profile 1, connected yes)" % first in run.stdout, run.stdout)
            expect(not [e for e in since(n) if e.startswith(("Disconnect", "Connect"))], since(n))
            st = connected("the data link left up")
            expect(st["data_ip"]["iface"] == "wwan0" and st["data_apn"] == "cmnet", st)
            again, err = voltd()
            made.append(again)
            expect(err is None and ctl.BearerConnected(again), err)
        finally:
            for p in made:
                try:
                    ctl.DropBearer(p)
                except dbus.DBusException:
                    pass

    # IMS (VoLTE) lost on 4G after it was registered (report 019b: 81voltd
    # stopped, its IMS bearers deleted): the network kept the phone's IMS
    # registration and held its SMS until the phone attached again. Lost
    # for --ims-down-wait (back within it, nothing), the modem re-registers
    # once as airplane mode goes (Enable False, low power, on, Enable True),
    # a call up holding it back until it ends; the journal says each step,
    # and the data link comes back. IMS still lost, not again; lost again
    # once registered anew, not within 10 minutes of the last.
    @data_case
    def ims_down_reregisters():
        nonlocal t
        wait = 3
        down = "phone-telephonyd: IMS (VoLTE) not-registered after it was registered: the modem re-registers on the network " \
               "in %d s unless IMS registers again" % wait
        ims = []

        def said(mark, pred, what, timeout=5):
            return until(lambda: [l for l in w.journal(mark) if pred(l)], lambda found: found, what, timeout)

        def radio_steps(n):
            return [e for e in since(n) if e.startswith(("Enable ", "SetPowerState "))]

        def ims_up():
            w.ims("registered")
            ims.append(str(ctl.AddBearer({"apn": "ims", "ip-type": dbus.UInt32(2), "apn-type": dbus.UInt32(4)}, "wwan3")))
            until(lambda: t.ok("status"), lambda s: s["ims"] == "registered", "IMS registered")

        def ims_lost(mark):
            w.ims("not-registered")
            while ims:
                ctl.DropBearer(ims.pop())
            said(mark, lambda l: l == down, "IMS lost said")

        t = w.restart_tel(args=["--ims-down-wait", str(wait)])
        try:
            connected("the data link")
            ims_up()
            mark, n = len(w.lines), len(w.log())
            ims_lost(mark)
            ims_up()
            time.sleep(wait + 1)
            expect(not radio_steps(n) and not [l for l in w.journal(mark) if "re-registering" in l or "re-registered" in l],
                   (radio_steps(n), w.journal(mark)))

            mark, n = len(w.lines), len(w.log())
            ims_lost(mark)
            cid = t.ok("dial", number="10010")["call_id"]
            t.call(cid, "alerting")
            said(mark, lambda l: l == "phone-telephonyd: IMS (VoLTE) still not-registered: re-registering once the calls end",
                 "held back by the call", timeout=wait + 3)
            expect(not radio_steps(n), radio_steps(n))
            t.ok("hangup", call_id=cid)
            t.call(cid, "ended")
            going = said(mark, lambda l: l.startswith("phone-telephonyd: IMS (VoLTE) not-registered for "), "the re-registration",
                         timeout=wait + 5)
            expect(len(going) == 1 and re.fullmatch(r"phone-telephonyd: IMS \(VoLTE\) not-registered for \d+ s: re-registering on "
                                                    r"the network \(the radio off and on once\), so that SMS come and go without IMS",
                                                    going[0]), going)
            said(mark, lambda l: l == "phone-telephonyd: re-registering: the radio on again", "the radio on again")
            back = said(mark, lambda l: l.startswith("phone-telephonyd: re-registered on the network"), "back on the network")
            expect(re.fullmatch(r"phone-telephonyd: re-registered on the network on 4G \d+ s after the radio came on again", back[0]), back)
            expect(radio_steps(n) == ["Enable False", "SetPowerState 2", "SetPowerState 3", "Enable True"], radio_steps(n))
            connected("the data link back")
            time.sleep(wait + 1)
            expect(radio_steps(n) == ["Enable False", "SetPowerState 2", "SetPowerState 3", "Enable True"], radio_steps(n))

            mark, n = len(w.lines), len(w.log())
            ims_up()
            ims_lost(mark)
            soon = said(mark, lambda l: "the last re-registration was less than" in l, "the next re-registration put off",
                        timeout=wait + 3)
            expect(re.fullmatch(r"phone-telephonyd: IMS \(VoLTE\) still not-registered: the last re-registration was less than "
                                r"10 min ago, the next in \d+ s at the soonest", soon[0]), soon)
            expect(not radio_steps(n), radio_steps(n))
        finally:
            for p in ims:
                try:
                    ctl.DropBearer(p)
                except dbus.DBusException:
                    pass
            if os.path.exists(os.path.join(w.tmp, "ims")):
                os.remove(os.path.join(w.tmp, "ims"))
            t = w.restart_tel()
        connected("the data link after the restart")

    def since(n):
        return w.log()[n:]

    def in_order(log, *want):
        i = 0
        for e in log:
            if i < len(want) and e == want[i]:
                i += 1
        return i == len(want)

    # Settings › Access point names: a changed APN connects again with it
    # (IPv4 only now), the database's comes back with reset; so does the
    # APN in use with only its IP type or its authentication changed. The
    # APN is the attach one (type ia) too: the modem attaches anew with it
    # first; a new name alone changes nothing.
    @data_case
    def apn_change():
        apns = t.ok("apn.list")
        expect(apns["carrier"] == NET["operator"] and apns["selected"] == "cmnet" and apns["mcc"] + apns["mnc"] == "46000", apns)
        cmnet = next(a for a in apns["apns"] if a["id"] == "cmnet")
        expect("password" not in cmnet and not cmnet["password_set"], cmnet)

        def changed(apn, what, attach, connect, pred=lambda s: True):
            n = len(w.log())
            t.ok("apn.set", **apn)
            until(lambda: w.log(), lambda log: log[-1] == connect and log[n:].count(connect) == 1, what)
            st = connected(what, pred)
            expect(in_order(since(n), attach, connect) and "Disconnect all" not in since(n), since(n))
            return st

        cmnet.update(apn="cmnet.test", ip_type="ipv4")
        st = changed({"op": "save", "apn": cmnet}, "the changed APN", "SetInitialEpsBearerSettings apn=cmnet.test ip-type=1",
                     "Connect apn=cmnet.test ip-type=1 apn-type=2 allow-roaming=0", lambda s: s["data_apn"] == "cmnet.test")
        expect("ipv6" not in st["data_ip"] and next(a for a in t.ok("apn.list")["apns"] if a["id"] == "cmnet")["edited"], st)
        changed({"op": "reset"}, "the database's APN again", "SetInitialEpsBearerSettings apn=cmnet ip-type=4",
                "Connect apn=cmnet ip-type=4 apn-type=2 allow-roaming=0", lambda s: s["data_apn"] == "cmnet" and "ipv6" in s["data_ip"])
        cmnet = next(a for a in t.ok("apn.list")["apns"] if a["id"] == "cmnet")
        cmnet.update(ip_type="ipv4")
        changed({"op": "save", "apn": cmnet}, "the same APN, IPv4 only", "SetInitialEpsBearerSettings apn=cmnet ip-type=1",
                "Connect apn=cmnet ip-type=1 apn-type=2 allow-roaming=0", lambda s: s["data_apn"] == "cmnet" and "ipv6" not in s["data_ip"])
        cmnet.update(auth="chap", user="kario", password="secret")
        chap = "Connect apn=cmnet ip-type=1 apn-type=2 allow-roaming=0 auth=4 user=kario"
        changed({"op": "save", "apn": cmnet}, "with CHAP", "SetInitialEpsBearerSettings apn=cmnet ip-type=1 auth=4 user=kario", chap)
        n = len(w.log())
        cmnet.update(name="CMNET (CHAP)")
        t.ok("apn.set", op="save", apn=cmnet)
        time.sleep(0.3)
        expect(not since(n), "a new name alone connected or attached again: %s" % since(n))
        changed({"op": "reset"}, "the database's APN once more", "SetInitialEpsBearerSettings apn=cmnet ip-type=4",
                "Connect apn=cmnet ip-type=4 apn-type=2 allow-roaming=0", lambda s: "ipv6" in s["data_ip"])

    # Data roaming: off, no bearer on another country's network (the one up
    # goes); on, connected allowing roaming; national roaming has its own
    # switch, on by default.
    @data_case
    def data_roaming():
        ctl.Register(True, "26202")
        st = until(lambda: t.ok("status"), lambda s: s["data_state"] == "roaming", "no data abroad")
        expect(st["roaming"] == "international" and st["registered"] and not st["data_roaming"] and "data_ip" not in st, st)
        time.sleep(0.3)
        expect(not w.log()[-1].startswith("Connect"), w.log()[-3:])
        t.ok("roaming.set", on=True)
        connected("data roaming on", lambda s: s["data_roaming"])
        expect(w.log()[-1] == "Connect apn=cmnet ip-type=4 apn-type=2 allow-roaming=1", w.log()[-3:])
        t.ok("roaming.set", on=False)
        until(lambda: t.ok("status"), lambda s: s["data_state"] == "roaming", "data roaming off")
        ctl.Register(True, "46001")
        st = connected("national roaming", lambda s: s["roaming"] == "national" and s["national_roaming"])
        expect(w.log()[-1] == "Connect apn=cmnet ip-type=4 apn-type=2 allow-roaming=1", w.log()[-3:])
        t.ok("roaming.set", on=False, national=False)
        st = until(lambda: t.ok("status"), lambda s: s["data_state"] == "roaming", "national roaming off")
        expect(st["roaming"] == "national" and not st["national_roaming"] and "data_ip" not in st, st)
        until(lambda: w.log(), lambda log: log[-1] == "Disconnect cmnet", "the national bearer down")
        t.ok("roaming.set", on=False, national=True)
        connected("national roaming on again", lambda s: s["national_roaming"])
        expect(w.log()[-1] == "Connect apn=cmnet ip-type=4 apn-type=2 allow-roaming=1", w.log()[-3:])
        ctl.Register(False, NET["sim_mcc"] + NET["sim_mnc"])
        until(lambda: t.ok("status"), lambda s: s["roaming"] == "" and s["data_state"] == "connected", "home again")

    # An APN with another IP type for roaming (roaming_ip_type, Android's
    # roaming_protocol): the data bearer, up through the move as roaming is
    # allowed, goes once and comes back with IPv4 as the phone roams in the
    # US, and on another network of its own country (as Android), and with
    # IPv4 and IPv6 back home; MMS's own bearer, held, goes too and comes
    # back with its roaming type at the next mms.connect. The attach APN
    # keeps its home type. Changed at home, or the same type both ways,
    # nothing connects again.
    @data_case
    def roaming_ip_type():
        home, abroad = ("Connect apn=cmnet ip-type=%d apn-type=2 allow-roaming=1" % f for f in (4, 1))
        start = len(w.log())
        t.ok("roaming.set", on=True)
        t.ok("data.set", on=False)
        until(lambda: t.ok("status"), lambda s: s["data_state"] == "off", "the data link down")
        t.ok("data.set", on=True)
        connected("the data link allowed to roam")
        until(lambda: w.log(), lambda log: log[-1] == home, "connected allowing roaming")

        def links(n):
            return [e for e in since(n) if e.startswith(("Connect", "Disconnect", "SetInitialEpsBearerSettings"))]

        def save(apn_id, roaming_type):
            a = next(a for a in t.ok("apn.list")["apns"] if a["id"] == apn_id)
            a["roaming_ip_type"] = roaming_type
            listed = next(a for a in t.ok("apn.set", op="save", apn=a)["apns"] if a["id"] == apn_id)
            expect(listed["roaming_ip_type"] == roaming_type and listed["ip_type"] == "ipv4v6", listed)

        n = len(w.log())
        save("cmnet", "ipv4")
        save("cmwap", "ipv4")
        time.sleep(0.3)
        expect(not links(n), "a roaming IP type changed at home connected or attached again: %s" % links(n))
        expect(t.ok("mms.connect")["iface"] == "wwan2", "the MMS link at home")
        expect(links(n) == ["Connect apn=cmwap ip-type=4 apn-type=8 allow-roaming=1"], links(n))

        def moved(roaming, code, kind, connect, v6, also=()):
            n = len(w.log())
            ctl.Register(roaming, code)
            st = connected(kind or "home", lambda s: s["roaming"] == kind and ("ipv6" in s["data_ip"]) == v6)
            time.sleep(0.3)
            expect(sorted(links(n)) == sorted(["Disconnect cmnet", connect] + list(also)), links(n))
            return st

        moved(True, "310260", "international", abroad, False, ["Disconnect cmwap"])
        st = t.ok("status")
        expect("mms_link" not in st and st["data_state"] == "connected", st)
        n = len(w.log())
        link = t.ok("mms.connect")
        expect(link["iface"] == "wwan2" and "ipv6" not in link, link)
        expect(links(n) == ["Connect apn=cmwap ip-type=1 apn-type=8 allow-roaming=1"], links(n))
        t.ok("mms.disconnect")
        until(lambda: w.log(), lambda log: log[-1] == "Disconnect cmwap", "the MMS bearer down")
        moved(False, NET["sim_mcc"] + NET["sim_mnc"], "", home, True)
        moved(True, "46001", "national", abroad, False)
        moved(False, NET["sim_mcc"] + NET["sim_mnc"], "", home, True)

        n = len(w.log())
        save("cmnet", "ipv4v6")
        ctl.Register(True, "310260")
        connected("roaming with the same type", lambda s: s["roaming"] == "international" and "ipv6" in s["data_ip"])
        ctl.Register(False, NET["sim_mcc"] + NET["sim_mnc"])
        connected("home with the same type", lambda s: s["roaming"] == "" and "ipv6" in s["data_ip"])
        time.sleep(0.3)
        expect(not links(n), "the same IP type both ways connected again: %s" % links(n))
        expect(not [e for e in since(start) if e.startswith("SetInitialEpsBearerSettings")], since(start))

    # A Simple.Connect that fails (the network has no room for now, the
    # modem is busy) is asked again after 5 s, then twice as long each time;
    # a switch turned meanwhile asks at once. The registration, the
    # switches and the APN may stay as they are for hours: mobile data used
    # to stay down until one of them changed.
    @data_case
    def data_connect_refused():
        refusal = "Couldn't connect: QMI protocol error (14): 'CallFailed'"
        connect = "Connect apn=cmnet ip-type=4 apn-type=2 allow-roaming=0"

        def said(mark, wait):
            line = "phone-telephonyd: mobile data: cannot connect: %s; trying again in %d s" % (refusal, wait)
            until(lambda: w.journal(mark), lambda j: line in j, "'%s' in the journal" % line, timeout=10)

        connected("the data link up")
        t.ok("data.set", on=False)
        until(lambda: t.ok("status"), lambda s: s["data_state"] == "off", "the data link down")
        mark, n = len(w.lines), len(w.log())
        ctl.Refuse("Connect", refusal, False)
        t.ok("data.set", on=True)
        said(mark, 5)
        refused = time.time()
        expect(t.ok("status")["data_state"] != "connected", t.ok("status"))
        until(lambda: t.ok("status"), lambda s: s["data_state"] == "connected" and "data_ip" in s, "the data link up, asked again", timeout=10)
        waited = time.time() - refused
        expect([e for e in since(n) if e.startswith("Connect")] == [connect] * 2 and 4.5 <= waited < 7, (since(n), waited))

        t.ok("data.set", on=False)
        until(lambda: t.ok("status"), lambda s: s["data_state"] == "off", "the data link down again")
        mark, n = len(w.lines), len(w.log())
        ctl.Refuse("Connect", refusal, False)
        t.ok("data.set", on=True)
        said(mark, 5)
        ctl.Refuse("Connect", refusal, False)
        said(mark, 10)
        t.ok("data.set", on=False)
        t.ok("data.set", on=True)
        connected("the data link up as the switch turned")
        expect([e for e in since(n) if e.startswith("Connect")] == [connect] * 3, since(n))

    # MMS on China Mobile's own access point (cmwap beside cmnet), as
    # phone-smsd sends one: mms.connect brings up a second bearer (apn-type
    # mms, on its own interface) and answers with its addresses, a second
    # transfer meanwhile gets the same one, mms.disconnect lets it go. The
    # data link and IMS stay up throughout; with mobile data off there is
    # no MMS link. Where the MMS APN is the internet one, MMS goes over the
    # data link (shared).
    @data_case
    def mms_bearer_around_a_send():
        mms = "Connect apn=cmwap ip-type=4 apn-type=8 allow-roaming=0"
        connected("the data link")
        ims = ims_bearers()
        try:
            n = len(w.log())
            link = t.ok("mms.connect")
            expect(link["shared"] is False and link["iface"] == "wwan2" and link["mtu"] == 1400, link)
            expect(link["ipv4"] == {"method": "static", "address": "10.120.5.9", "prefix": 30, "gateway": "10.120.5.10", "dns": ["10.120.0.53"]}, link)
            expect(since(n) == [mms], since(n))
            st = t.ok("status")
            expect(st["mms_link"]["iface"] == "wwan2" and st["data_ip"]["iface"] == "wwan0" and st["data_apn"] == "cmnet", st)
            expect("wwan2" in st["data_ifaces"] and "wwan1" not in st["data_ifaces"], st["data_ifaces"])
            expect(t.ok("mms.connect") == link and since(n) == [mms], since(n))
            t.ok("mms.disconnect")
            until(lambda: w.log(), lambda log: log[-1] == "Disconnect cmwap", "the MMS bearer down")
            st = until(lambda: t.ok("status"), lambda s: "mms_link" not in s, "no MMS link")
            expect(st["data_state"] == "connected" and st["data_ip"]["iface"] == "wwan0" and all_up(ims), st)
            expect(since(n) == [mms, "Disconnect cmwap"], since(n))

            expect(t.ok("mms.connect")["iface"] == "wwan2", "the MMS link again")
            t.ok("data.set", on=False)
            until(lambda: w.log()[n:], lambda log: log.count("Disconnect cmwap") == 2 and "Disconnect cmnet" in log, "both bearers down")
            r = t.rpc("mms.connect")
            expect(not r["ok"] and r["err"] == "mobile data is off", r)
            expect(all_up(ims) and "Disconnect all" not in w.log(), since(n))
            t.ok("data.set", on=True)
            connected("the data link again")

            cmwap = next(a for a in t.ok("apn.list")["apns"] if a["id"] == "cmwap")
            cmwap["apn"] = "CMNET"
            t.ok("apn.set", op="save", apn=cmwap)
            n = len(w.log())
            expect(t.ok("mms.connect") == {"shared": True}, "MMS over the data link")
            t.ok("mms.disconnect")
            t.ok("apn.set", op="reset")
            time.sleep(0.3)
            expect(not [e for e in since(n) if e.startswith(("Connect", "Disconnect", "SetInitialEpsBearerSettings"))], since(n))
        finally:
            for p in ims:
                ctl.DropBearer(p)

    # Out of the network's reach during a call (a lift, a basement): the
    # call ends cut off ("The call was cut off" in Phone), and the data
    # link goes; back in reach the phone registers, the data link comes
    # back by itself and a call goes out again. A call that began off the
    # network is not cut off (airplane_without_sim: the other end hangs up).
    @data_case
    def network_lost_mid_call():
        connected("the data link")
        cid = t.ok("dial", number="10010")["call_id"]
        t.call(cid, "alerting")
        ctl.Remote(w.mm_calls()[0], "answer")
        t.call(cid, "active")
        n = len(w.log())
        try:
            ctl.Coverage(False)
            c = t.call(cid, "ended")
            expect(c["reason"] == "dropped" and c["connected"] > 0, c)
            st = until(lambda: t.ok("status"), lambda s: not s["registered"] and "data_ip" not in s, "off the network")
            expect(st["signal"] == 0 and st["data_state"] == "idle" and st["radio"], st)
        finally:
            ctl.Coverage(True)
        st = connected("the data link back")
        expect(st["registered"] and st["signal"] == 3 and st["operator"] == NET["operator"], st)
        expect("Connect apn=cmnet ip-type=4 apn-type=2 allow-roaming=0" in since(n), since(n))
        cid = t.ok("dial", number="10010")["call_id"]
        t.call(cid, "alerting")
        t.ok("hangup", call_id=cid)
        t.call(cid, "ended")

    # The start of the wall clock's next second, which telephonyd's unix
    # seconds (a call's started) count.
    def next_second():
        time.sleep(1 - time.time() % 1 + 0.01)

    # The registration lost just before 112 is dialled, in the same second,
    # then the other end answering and hanging up: the call ends remote, as
    # one that began off the network. telephonyd compared the loss and the
    # call's start in whole unix seconds and said it dropped (Phone: "The
    # call was cut off"); they are told apart on the monotonic clock now.
    # Tried again until the two fall in one second of the wall clock.
    @case
    def network_lost_just_before_the_call():
        connected("the data link")
        try:
            for _ in range(5):
                next_second()
                second = int(time.time())
                ctl.Registration(2)
                polled(lambda s: not s["registered"], "off the network")
                sos = t.ok("dial", number="112")["call_id"]
                same = int(time.time()) == second
                if same:
                    break
                t.ok("hangup", call_id=sos)
                t.call(sos, "ended")
                ctl.Registration(1)
                polled(lambda s: s["registered"], "registered again")
            expect(same, "the registration lost and 112 dialled in one second, in 5 tries")
            t.call(sos, "alerting")
            path = w.mm_calls()[-1]
            ctl.Remote(path, "answer")
            t.call(sos, "active")
            ctl.Remote(path, "hangup")
            c = t.call(sos, "ended")
            expect(c["reason"] == "remote" and c["started"] == second and c["connected"] > 0, (second, c))
        finally:
            ctl.Registration(1)
        connected("the data link back")

    # The registration lost during the call, in the second the call began,
    # and the other end's hang-up after it: cut off (dropped), as before.
    @case
    def network_lost_in_the_second_the_call_began():
        connected("the data link")
        try:
            next_second()
            cid = t.ok("dial", number="10010")["call_id"]
            t.call(cid, "alerting")
            path = w.mm_calls()[-1]
            ctl.Remote(path, "answer")
            t.call(cid, "active")
            ctl.Registration(2)
            polled(lambda s: not s["registered"], "off the network")
            ctl.Remote(path, "hangup")
            c = t.call(cid, "ended")
            expect(c["reason"] == "dropped" and c["connected"] > 0, c)
        finally:
            ctl.Registration(1)
        connected("the data link back")

    # A call's events up to the one in `state` as (state, waiting), one the
    # same as the event before left out: what the call screen said of it
    # (an emergency call held back says what for), and that last event.
    def call_said(call_id, state, timeout=5):
        got = []
        while True:
            c = t.wait("call %s %s" % (call_id, state), lambda e: e.get("event") == "call" and e["call"]["id"] == call_id, timeout)["call"]
            if not got or got[-1] != (c["state"], c.get("waiting", "")):
                got.append((c["state"], c.get("waiting", "")))
            if c["state"] == state:
                return got, c

    # An emergency call's events from its dial to its ringing, held back
    # for the radio (powered up, enabled) and placed once it is on.
    FOR_THE_RADIO = [("dialing", "radio"), ("dialing", ""), ("alerting", "")]

    # Airplane mode: Enable(false) ends the call (cut off, as on the
    # simulated modem), then low power; only an
    # emergency number is placed, powering the modem up first (the call
    # screen saying so: waiting radio until it goes to CreateCall), and the
    # radio stays on during that call.
    @case
    def airplane_mode():
        cid = t.ok("dial", number="10010")["call_id"]
        got, _ = call_said(cid, "alerting")
        expect(got == [("dialing", ""), ("alerting", "")], got)
        n = len(w.log())
        try:
            t.ok("radio.set", on=False)
            c = t.call(cid, "ended")
            expect(c["reason"] == "dropped", c)
            until(lambda: t.ok("status"), lambda s: not s["registered"] and not s["radio"] and s["data_state"] == "off", "the radio off")
            until(lambda: since(n), lambda log: "SetPowerState 2" in log, "low power")
            log = since(n)
            expect(log.index("Enable False") < log.index("SetPowerState 2"), log)
            r = t.rpc("dial", number="10010")
            expect(not r["ok"] and r["err"] == "the radio is off", r)
            sos = t.ok("dial", number="112")["call_id"]
            got, c = call_said(sos, "alerting")
            expect(c["emergency"] and got == FOR_THE_RADIO, got)
            log = since(n)
            expect(log.index("SetPowerState 3") < log.index("CreateCall 112") and t.ok("status")["radio"], log)
            r = t.rpc("radio.set", on=False)
            expect(not r["ok"] and r["err"] == "an emergency call is in progress", r)
            t.ok("hangup", call_id=sos)
            t.call(sos, "ended")
        finally:
            # The emergency call turned the radio on and registered (events
            # the waits above passed over); the shell's radio.set changes
            # nothing.
            t.ok("radio.set", on=True)
        until(lambda: t.ok("status"), lambda s: s["registered"] and s["radio"], "registered again")

    enable_refusal = "Couldn't enable modem: QMI protocol error (52): 'DeviceNotReady'"

    # Airplane mode on and off again, ModemManager refusing the Enable that
    # follows: the modem stays disabled and telephonyd says when it asks
    # again. The answer: where the mock's log stood before that Enable.
    def enable_refused():
        until(lambda: t.ok("status"), lambda s: s["registered"], "registered")
        n = len(w.log())
        t.ok("radio.set", on=False)
        until(lambda: since(n), lambda log: "SetPowerState 2" in log, "low power")
        mark, n = len(w.lines), len(w.log())
        ctl.Refuse("Enable", enable_refusal, False)
        t.ok("radio.set", on=True)
        said = "phone-telephonyd: cannot enable the modem: %s; trying again in 5 s" % enable_refusal
        until(lambda: w.journal(mark), lambda j: said in j, "the refused Enable in the journal")
        st = t.ok("status")
        expect(since(n).count("Enable True") == 1 and not st["registered"], (since(n), st))
        return n

    # Airplane mode on and off: a modem left disabled is enabled again, for
    # the cases after.
    def radio_cycled():
        for c in t.ok("calls"):
            t.rpc("hangup", call_id=c["id"])
        n = len(w.log())
        t.rpc("radio.set", on=False)
        until(lambda: since(n), lambda log: "SetPowerState 2" in log, "low power")
        t.ok("radio.set", on=True)
        until(lambda: t.ok("status"), lambda s: s["registered"] and s["radio"], "registered again")

    # A modem ModemManager could not enable (busy, a QMI error) is asked
    # again after 5 s, then twice as long each time: it used to stay
    # disabled, without service, until airplane mode went on and off.
    @case
    def enable_refused_then_asked_again():
        try:
            n = enable_refused()
            until(lambda: t.ok("status"), lambda s: s["registered"], "registered once asked again", timeout=10)
            expect(since(n).count("Enable True") == 2, since(n))
        finally:
            radio_cycled()

    # An emergency number dialled while a refused Enable waits to be asked
    # again asks at once, and the call goes out once the modem is enabled:
    # ModemManager disables a modem into low power, its radio off, and the
    # call used to go to it at once. Meanwhile the call says it waits for
    # the radio.
    @case
    def emergency_call_while_the_modem_is_disabled():
        try:
            n = enable_refused()
            sos = t.ok("dial", number="112")["call_id"]
            got, c = call_said(sos, "alerting")
            expect(c["emergency"] and got == FOR_THE_RADIO, got)
            log = since(n)
            enables = [i for i, e in enumerate(log) if e == "Enable True"]
            expect(len(enables) == 2 and "CreateCall 112" in log and enables[1] < log.index("CreateCall 112"), log)
            t.ok("hangup", call_id=sos)
            t.call(sos, "ended")
        finally:
            radio_cycled()

    # The same with the Enable the call asks for refused too: the call ends
    # at once with why, said as the modem's failure (cause modem), as when
    # the radio cannot be powered up for it. It said no-network, which the
    # call screen words as no network within reach.
    @case
    def emergency_call_enable_refused():
        try:
            n = enable_refused()
            mark = len(w.lines)
            ctl.Refuse("Enable", enable_refusal, False)
            sos = t.ok("dial", number="112")["call_id"]
            c = t.call(sos, "ended")
            why = "the modem did not turn on for the call: " + enable_refusal
            expect(c["reason"] == "failed" and c["cause"] == "modem" and c["emergency"] and c.get("error") == why, c)
            log = since(n)
            expect(log.count("Enable True") == 2 and not [e for e in log if e.startswith("CreateCall")], log)
            said = "phone-telephonyd: call %s failed: %s" % (sos, why)
            until(lambda: w.journal(mark), lambda j: said in j, "why in the journal")
        finally:
            radio_cycled()

    offline_held = "the modem stays offline (Retry: Invalid transition, 3 times in a row)"
    offline_asked = "phone-telephonyd: %s: asking for its restart (%s), again in 10 min at the soonest"

    # A modem held offline (report 019: ModemManager's Modem.Reset, which
    # the 6T's kernel never carried out, then ModemManager restarted):
    # every power-up refused with Core.Retry, which no Enable asked again
    # ends. After the third refusal in a row telephonyd asks root for the
    # modem's restart (--modem-restart, the file phone-modem-restart.path
    # watches) and says so; the modem made anew after the restart is
    # enabled. Held offline again within 10 minutes, it is not asked
    # again. It used to ask Enable again, at last every 10 minutes, the
    # phone without service until it restarted.
    @case
    def offline_modem_restarted():
        until(lambda: t.ok("status"), lambda s: s["registered"], "registered")
        try:
            mark, n = len(w.lines), len(w.log())
            ctl.HoldOffline()
            said = offline_asked % (offline_held, w.restart_file)
            until(lambda: w.journal(mark), lambda j: said in j, "the restart asked", timeout=40)
            expect(since(n).count("Enable True") == 3, since(n))
            refused = "phone-telephonyd: cannot enable the modem: Retry: Invalid transition; trying again in %d s"
            expect(all(refused % s in w.journal(mark) for s in (5, 10, 20)), w.journal(mark))
            with open(w.restart_file, encoding="utf-8") as f:
                expect(f.read() == offline_held + "\n", "the ask's text")
            os.remove(w.restart_file)
            ctl.RestartProcessor(300)
            until(lambda: t.ok("status"), lambda s: s["registered"], "registered after the restart", timeout=10)

            mark = len(w.lines)
            ctl.HoldOffline()
            until(lambda: w.journal(mark), lambda j: refused % 20 in j, "refused three times again", timeout=40)
            time.sleep(0.3)
            expect(not os.path.exists(w.restart_file) and not [l for l in w.journal(mark) if "asking for its restart" in l],
                   w.journal(mark))
        finally:
            ctl.RestartProcessor(0)
        until(lambda: t.ok("status"), lambda s: s["registered"], "registered again", timeout=10)

    # Root's restart of the modem's processor (modem-restart, which
    # phone-modem-restart.service runs on telephonyd's ask) in busybox's
    # shell, on a made-up sysfs as the 6T's: the ask said and taken away,
    # the modem's remoteproc (qcom,sdm845-mss-pil) stopped and started,
    # the audio DSP's left alone; with no modem's, said, and it fails.
    @case
    def modem_restart_program():
        box, tools = busybox()
        sysfs = os.path.join(w.tmp, "remoteproc")

        def proc(n, name, compat, state):
            d = os.path.join(sysfs, "remoteproc%d" % n)
            os.makedirs(os.path.join(d, "device", "of_node"))
            for f, v in (("name", name + "\n"), ("state", state + "\n"), ("device/of_node/compatible", compat + "\0")):
                with open(os.path.join(d, f), "w", encoding="utf-8") as fh:
                    fh.write(v)
            return d

        def state(d):
            with open(os.path.join(d, "state"), encoding="utf-8") as f:
                return f.read()
        adsp = proc(0, "adsp", "qcom,sdm845-adsp-pas", "running")
        mss = proc(3, "4080000.remoteproc", "qcom,sdm845-mss-pil", "running")
        ask = os.path.join(w.tmp, "modem-restart-ask")
        with open(ask, "w", encoding="utf-8") as f:
            f.write(offline_held + "\n")
        env = dict(os.environ, PATH=tools + ":" + os.environ["PATH"], PHONE_REMOTEPROC=sysfs)
        run = subprocess.run([box, "sh", RESTART, ask], env=env, capture_output=True, text=True, timeout=30)
        expect(run.returncode == 0 and not os.path.exists(ask), (run.returncode, run.stdout, run.stderr))
        for want in ("modem-restart: asked: " + offline_held,
                     "modem-restart: 4080000.remoteproc (qcom,sdm845-mss-pil) is running: restarting it",
                     "modem-restart: 4080000.remoteproc is start"):
            expect(want in run.stdout.splitlines(), (want, run.stdout))
        expect(state(mss) == "start\n" and state(adsp) == "running\n", (state(mss), state(adsp)))
        shutil.rmtree(mss)
        run = subprocess.run([box, "sh", RESTART], env=env, capture_output=True, text=True, timeout=30)
        expect(run.returncode == 1 and "modem-restart: no modem restarted in %s" % sysfs in run.stdout.splitlines(),
               (run.returncode, run.stdout))
        expect(state(adsp) == "running\n", state(adsp))

    disable_refusal = "Couldn't disable modem: QMI protocol error (52): 'DeviceNotReady'"
    disable_said = "phone-telephonyd: cannot disable the modem: %s; trying again in 5 s" % disable_refusal

    # Airplane mode turned on with mobile data off, ModemManager refusing
    # the Enable(false): with data on, the bearer going down came along
    # and asked again at once; off, as on a phone lying still, nothing
    # does. The answer: where the journal and the mock's log stood before.
    def disable_refused():
        connected("registered, the data link up")
        n = len(w.log())
        t.ok("data.set", on=False)
        until(lambda: since(n), lambda log: "Disconnect cmnet" in log, "the data bearer down")
        time.sleep(0.3)
        mark, n = len(w.lines), len(w.log())
        ctl.Refuse("Enable", disable_refusal, False)
        t.ok("radio.set", on=False)
        until(lambda: since(n), lambda log: "Enable False" in log, "the Enable(false) asked")
        return mark, n

    def disable_cleared():
        t.rpc("radio.set", on=True)
        t.rpc("data.set", on=True)
        connected("registered, the data link up again")

    # A refused Enable(false) is asked again after 5 s, and the modem goes
    # to low power after it: it used to stay enabled, its radio on through
    # airplane mode, until something else asked.
    @case
    def airplane_mode_disable_refused():
        try:
            mark, n = disable_refused()
            until(lambda: int(ctl.PowerState()), lambda p: p == 2, "low power once asked again", timeout=10)
            log, st = since(n), t.ok("status")
            disables = [i for i, e in enumerate(log) if e == "Enable False"]
            expect(len(disables) == 2 and disables[1] < log.index("SetPowerState 2"), log)
            expect(not st["registered"] and not st["radio"], st)
            expect(disable_said in w.journal(mark), w.journal(mark))
        finally:
            disable_cleared()

    # An emergency number dialled while the refused Enable(false) waits:
    # the radio is on for the call, which goes out on the modem still
    # enabled, and the disable is not asked again under it.
    @case
    def emergency_call_while_the_disable_waits():
        try:
            mark, n = disable_refused()
            until(lambda: w.journal(mark), lambda j: [l for l in j if l.startswith(disable_said.split(";")[0])],
                  "the refused disable in the journal")
            refused = time.time()
            sos = t.ok("dial", number="112")["call_id"]
            expect(t.call(sos, "dialing")["emergency"], "an emergency call")
            t.call(sos, "alerting")
            time.sleep(max(0, refused + 5.5 - time.time()))
            log, st = since(n), t.ok("status")
            expect(log.count("Enable False") == 1 and "SetPowerState 2" not in log and "CreateCall 112" in log, log)
            expect(st["radio"] and st["registered"], st)
            t.ok("hangup", call_id=sos)
            t.call(sos, "ended")
        finally:
            disable_cleared()

    # The modem gone for good: the call ends at once, the status says
    # what the modem said until the grace is over, then unregistered.
    # (The modem is back before anything is checked, for the cases after.)
    @case
    def modem_removed_mid_call_and_back():
        cid = t.ok("dial", number="10010")["call_id"]
        t.call(cid, "alerting")
        mark = len(w.lines)
        t.events.clear()
        gone = time.time()
        ctl.RemoveModem()
        c = t.call(cid, "ended")
        held = t.ok("status")
        dialled = t.rpc("dial", number="10010")
        t.status(lambda s: not s["registered"], "unregistered", timeout=GRACE + 3)
        waited = time.time() - gone
        ctl.AddModem()
        t.status(lambda s: s["registered"], "registered again")
        expect(c["reason"] == "dropped", c)
        expect(held["registered"], "the status held through the grace")
        expect(not dialled.get("ok"), "dial without a modem")
        expect(waited >= GRACE - 0.3, "unregistered after %.1f s, before the grace" % waited)
        expect(any("and no other has come since" in l for l in w.journal(mark)), w.journal(mark))
        expect(w.log().count("Enable True") >= 2, w.log())

    def flips():
        return [e["status"] for e in t.events
                if e.get("event") == "status" and (not e["status"]["registered"] or e["status"]["sim"] != "ready")]

    # ModemManager probes the modem again (a SIM inserted or taken out
    # elsewhere): the modem goes and another comes. The status holds what
    # the first said until the next is registered; one line in the journal.
    @case
    def modem_replaced_quietly():
        until(lambda: t.ok("status"), lambda s: s["registered"], "registered")
        mark = len(w.lines)
        t.events.clear()
        enables = w.log().count("Enable True")
        ctl.RemoveModem()
        time.sleep(0.3)
        held = t.ok("status")
        ctl.AddModem()
        until(lambda: w.log().count("Enable True"), lambda n: n > enables, "the new modem enabled")
        until(lambda: t.ok("status"), lambda s: s["registered"] and s["data_state"] == "connected", "the data link up again")
        expect(held["registered"] and held["operator"] == NET["operator"] and held["data_state"] == "off", held)
        expect(not flips(), flips())
        lines = w.journal(mark)
        expect(len([l for l in lines if "in place of" in l]) == 1, lines)
        expect(not [l for l in lines if "in place of" not in l and ("was removed" in l or "no modem yet" in l or "no other" in l)],
               lines)

    # The modem made anew again and again (report 008's ModemManager): no
    # status says unregistered, the journal a line each time.
    @case
    def modem_flapping():
        until(lambda: t.ok("status"), lambda s: s["registered"], "registered")
        mark = len(w.lines)
        t.events.clear()
        for _ in range(4):
            ctl.RemoveModem()
            time.sleep(0.2)
            ctl.AddModem()
            time.sleep(0.2)
        until(lambda: t.ok("status"), lambda s: s["registered"] and s["data_state"] == "connected", "registered, the data link up")
        time.sleep(GRACE + 0.5)
        t.ok("status")
        expect(not flips(), flips())
        lines = w.journal(mark)
        replaced = [l for l in lines if "in place of" in l]
        expect(len(replaced) == 4, lines)
        expect(not [l for l in lines if "in place of" not in l and ("was removed" in l or "no modem yet" in l or "cannot enable" in l)],
               lines)

    # A SIM taken out: the next modem fails for want of it, which the
    # status says as soon as it does, not after the grace; put back, the
    # SIM is ready again. The journal says the SIM's state each time.
    @case
    def sim_taken_out_and_back():
        until(lambda: t.ok("status"), lambda s: s["registered"], "registered")
        mark = len(w.lines)
        t.events.clear()
        ctl.RemoveModem()
        time.sleep(0.2)
        ctl.AddModemWithoutSim()
        added = time.time()
        st = t.status(lambda s: s["sim"] == "absent", "no SIM", timeout=GRACE + 3)
        took = time.time() - added
        ctl.RemoveModem()
        time.sleep(0.2)
        ctl.AddModem()
        t.status(lambda s: s["registered"] and s["sim"] == "ready", "the SIM back")
        expect(took < GRACE - 0.5, "no SIM said after %.1f s, at the grace's end" % took)
        expect(not st["registered"] and st["signal"] == 0, st)
        time.sleep(0.3)
        lines = w.journal(mark)
        sims = [l for l in lines if "SIM:" in l]
        expect(sims == ["phone-telephonyd: SIM: absent", "phone-telephonyd: SIM: ready"], lines)
        expect(len([l for l in lines if "in place of" in l]) == 2, lines)

    # The status events read so far (t.ok reads them, t.status drops those
    # it passes over).
    def shown():
        t.ok("status")
        return [e["status"] for e in t.events if e.get("event") == "status"]

    def polled(pred, what, timeout=5):
        return until(lambda: t.ok("status"), pred, what, timeout)

    # The card back after a case failed with it out, for the cases after.
    def sim_back():
        ctl.PutSim(300)
        polled(lambda s: s["registered"] and s["sim"] == "ready", "the SIM back")

    # The SIM card taken out on the 6T, where the status bar said "no
    # service" only long after (owner, 2026-12-04): ModemManager disables
    # the modem, removes it and probes it anew, failed for want of a SIM
    # some 20 s later (PROBE here, below the grace as there). Kario's
    # ModemManager sets the modem's Sim to "/" first (patch 0015): no SIM
    # and no network are said at once, and held until the failed modem
    # comes; the modem ModemManager disables is not enabled again. Put
    # back, the next modem has the SIM and registers.
    PROBE = 1.4

    @case
    def sim_out_said_at_once():
        polled(lambda s: s["registered"] and s["data_state"] == "connected", "registered, the data link up")
        mark, n = len(w.lines), len(w.log())
        t.events.clear()
        out = time.time()
        ctl.TakeSim(True, int(PROBE * 1000))
        try:
            st = polled(lambda s: s["sim"] == "absent", "no SIM", timeout=PROBE + GRACE)
            took = time.time() - out
            expect(took < 0.5, "no SIM said %.1f s after the card left, not at once" % took)
            expect(not st["registered"] and st["signal"] == 0, st)
            until(lambda: w.journal(mark), lambda j: any("in place of" in l for l in j), "the failed modem", timeout=PROBE + 3)
            time.sleep(0.3)
            expect(all(s["sim"] == "absent" and not s["registered"] for s in shown()), shown())
            expect(t.ok("status")["sim"] == "absent", "no SIM on the failed modem")
            lines = w.journal(mark)
            expect([l for l in lines if "SIM:" in l] == ["phone-telephonyd: SIM: absent"], lines)
            expect(not [l for l in lines if "cannot" in l], lines)
            expect("Enable True" not in since(n), since(n))
        except Exception:
            sim_back()
            raise
        mark = len(w.lines)
        t.events.clear()
        back = time.time()
        ctl.PutSim(300)
        polled(lambda s: s["registered"] and s["data_state"] == "connected", "the SIM back, the data link up")
        took = time.time() - back
        expect(took < 3, "registered %.1f s after the card came back" % took)
        before = [s for s in shown() if not s["registered"]]
        expect(before and all(s["sim"] == "absent" for s in before), before)
        lines = w.journal(mark)
        expect([l for l in lines if "SIM:" in l] == ["phone-telephonyd: SIM: ready"], lines)
        expect(len([l for l in lines if "in place of" in l]) == 1 and not [l for l in lines if "cannot" in l], lines)

    # The same with a ModemManager without patch 0015: nothing says the SIM
    # went before the failed modem, but the modem being disabled is off the
    # network at once, and the status held is that, never the registration.
    @case
    def sim_out_without_the_patch():
        polled(lambda s: s["registered"], "registered")
        t.events.clear()
        out = time.time()
        ctl.TakeSim(False, int(PROBE * 1000))
        try:
            polled(lambda s: not s["registered"], "off the network")
            took = time.time() - out
            expect(took < 0.7, "off the network %.1f s after the card left" % took)
            polled(lambda s: s["sim"] == "absent", "no SIM", timeout=PROBE + GRACE)
            expect(not [s for s in shown() if s["registered"]], shown())
        finally:
            sim_back()

    # A probe slower than the grace: the status gives up the lost modem's
    # network, not the card taken out, and the failed modem says the same.
    @case
    def sim_out_probe_past_the_grace():
        polled(lambda s: s["registered"], "registered")
        mark = len(w.lines)
        ctl.TakeSim(True, int((GRACE + 1) * 1000))
        try:
            polled(lambda s: s["sim"] == "absent", "no SIM")
            until(lambda: w.journal(mark), lambda j: any("no other has come since" in l for l in j), "the grace over",
                  timeout=GRACE + 2)
            t.events.clear()
            came = lambda j: [l for l in j if l.startswith("phone-telephonyd: modem /") and len(l.split()) == 3]
            st = t.ok("status")
            expect(not came(w.journal(mark)), "the failed modem came before the grace was over")
            expect(st["sim"] == "absent" and not st["registered"], st)
            until(lambda: w.journal(mark), came, "the failed modem", timeout=3)
            time.sleep(0.3)
            expect(all(s["sim"] == "absent" for s in shown()), shown())
        finally:
            sim_back()

    # The probe as ModemManager 1.24 makes it on the 6T (the mock at 1/20 of
    # its speed, its seconds below): with the card out the new modem failed
    # only after its unlock check was asked again 7 times 2 s apart; with
    # Kario's patch 0016, which sees no card in any slot, at once.
    @case
    def sim_out_probe_timed():
        took = {}
        try:
            for retry in (True, False):
                polled(lambda s: s["registered"], "registered")
                ctl.RetryWithoutCard(retry)
                mark = len(w.lines)
                ctl.TakeSim(True, 0)
                until(lambda: w.journal(mark), lambda j: [l for l in j if "in place of" in l], "the failed modem",
                      timeout=(REPROBE + INIT + RETRIES * RETRY) * SCALE + 3)
                took[retry] = float(ctl.LastProbe())
                polled(lambda s: s["sim"] == "absent", "no SIM on the failed modem")
                sim_back()
        finally:
            ctl.RetryWithoutCard(False)
            if not t.ok("status")["registered"]:
                sim_back()
        print("     the card out, the modem's removal to the failed modem: %.1f s with the unlock retries, %.1f s with patch 0016"
              % (took[True], took[False]), flush=True)
        expect(REPROBE + INIT - 0.5 <= took[False] < REPROBE + INIT + 3, took)
        expect(RETRIES * RETRY - 0.5 <= took[True] - took[False] < RETRIES * RETRY + 4, took)

    # An emergency number dialled as the card leaves (the modem being
    # disabled and removed, ModemManager then making the next): a call at
    # once, dialing, that waits for the failed modem and goes out on it as
    # it comes. It used to go out on the modem being disabled, which ended
    # it, or be refused once that modem was gone. Any other number is
    # refused as before. Until it goes out it says it waits for the modem.
    @case
    def emergency_call_as_the_card_leaves():
        polled(lambda s: s["registered"], "registered")
        mark, n = len(w.lines), len(w.log())
        t.events.clear()
        ctl.TakeSim(True, int(GRACE * 1000 / 3))
        try:
            polled(lambda s: s["sim"] == "absent", "no SIM")
            sos = t.ok("dial", number="112")["call_id"]
            until(lambda: bool(ctl.HasModem()), lambda has: not has, "the modem removed")
            time.sleep(0.2)
            expect([(c["id"], c["state"], c.get("waiting")) for c in t.ok("calls")] == [(sos, "dialing", "modem")], t.ok("calls"))
            r = t.rpc("dial", number="10010")
            expect(not r["ok"] and r["err"] == "ModemManager has no modem yet", r)
            r = t.rpc("dial", number="110")
            expect(not r["ok"] and r["err"] == "an emergency call is in progress", r)
            expect(not [e for e in since(n) if e.startswith("CreateCall")], since(n))
            until(lambda: since(n), lambda log: "CreateCall 112" in log, "the call placed on the failed modem", timeout=GRACE + 1)
            got, c = call_said(sos, "alerting")
            expect(c["emergency"] and got == [("dialing", "modem"), ("dialing", ""), ("alerting", "")], got)
            lines = until(lambda: w.journal(mark), lambda j: [l for l in j if l.startswith("phone-telephonyd: call %s: modem /" % sos)],
                          "the modem the call waited for")
            waits = [i for i, l in enumerate(lines) if l == "phone-telephonyd: call %s: no modem, waiting for one (%d s at most)" % (sos, GRACE)]
            came = [i for i, l in enumerate(lines) if l.startswith("phone-telephonyd: call %s: modem /" % sos)]
            failed = [i for i, l in enumerate(lines) if "in place of" in l]
            expect(len(waits) == 1 and len(came) == 1 and failed and waits[0] < failed[0] < came[0], lines)
            expect(t.ok("status")["sim"] == "absent", t.ok("status"))
            t.ok("hangup", call_id=sos)
            c = t.call(sos, "ended")
            expect(c["reason"] == "hangup", c)
        finally:
            sim_back()

    # No modem comes (ModemManager has none for longer than the grace): an
    # emergency call waits that long, then fails, said as the modem's
    # failure; nothing goes to ModemManager. One hung up while it waits ends
    # at once and leaves the next its whole wait. Each says it waits for
    # the modem until it ends.
    @case
    def emergency_call_waits_at_most_the_grace():
        polled(lambda s: s["registered"], "registered")
        mark, n = len(w.lines), len(w.log())
        ctl.RemoveModem()
        try:
            r = t.rpc("dial", number="10010")
            expect(not r["ok"] and r["err"] == "ModemManager has no modem yet", r)
            first = t.ok("dial", number="112")["call_id"]
            t.ok("hangup", call_id=first)
            got, c = call_said(first, "ended")
            expect(c["reason"] == "hangup" and got == [("dialing", "modem"), ("ended", "")], (got, c))
            time.sleep(GRACE / 2)
            dialled = time.time()
            sos = t.ok("dial", number="112")["call_id"]
            got, c = call_said(sos, "ended", timeout=GRACE + 3)
            waited = time.time() - dialled
            expect(c["reason"] == "failed" and c["cause"] == "modem" and c["emergency"], c)
            expect(got == [("dialing", "modem"), ("ended", "")], got)
            expect(GRACE - 0.2 <= waited < GRACE + 1, "failed %.1f s after it was dialled" % waited)
            why = "phone-telephonyd: call %s failed: no modem came within %d s" % (sos, GRACE)
            until(lambda: w.journal(mark), lambda j: why in j, "why in the journal")
            expect(not [e for e in since(n) if e.startswith(("CreateCall", "Enable", "SetPowerState"))], since(n))
        finally:
            ctl.AddModem()
        polled(lambda s: s["registered"], "registered again")

    # No SIM: ModemManager leaves the modem failed, never enabled, with its
    # Voice interface for emergency calls alone. Any other number is
    # refused with why; an emergency number goes out at once, in airplane
    # mode too (a failed modem has nothing to enable; the call used to wait
    # for that forever, dialling).
    @case
    def emergency_without_sim():
        until(lambda: t.ok("status"), lambda s: s["registered"], "registered")
        ctl.RemoveModem()
        time.sleep(0.2)
        ctl.AddModemWithoutSim()
        t.status(lambda s: s["sim"] == "absent", "no SIM", timeout=GRACE + 3)
        try:
            r = t.rpc("dial", number="10010")
            expect(not r["ok"] and r["err"] == "no SIM card", r)
            r = t.rpc("sms.send", to="10010", text="hi")
            expect(not r["ok"] and r["err"] == "no SIM card", r)
            for airplane in (False, True):
                t.ok("radio.set", on=not airplane)
                n = len(w.log())
                sos = t.ok("dial", number="112")["call_id"]
                expect(t.call(sos, "dialing")["emergency"], "an emergency call")
                until(lambda: w.log()[n:], lambda log: "CreateCall 112" in log, "the emergency call placed" + (" in airplane mode" if airplane else ""))
                t.call(sos, "alerting")
                t.ok("hangup", call_id=sos)
                t.call(sos, "ended")
                expect(t.ok("status")["radio"], "the radio on for the emergency call")
        finally:
            t.ok("radio.set", on=True)
            ctl.RemoveModem()
            time.sleep(0.2)
            ctl.AddModem()
        t.status(lambda s: s["registered"] and s["sim"] == "ready", "the SIM back")

    # Airplane mode without a SIM: the failed modem cannot be disabled but
    # goes to low power (its radio off), and back on when airplane mode
    # ends; it used to stay on at full power. An emergency call in airplane
    # mode powers it on first (a radio in low power places no call), and
    # the other end hanging up is that, not a dropped call.
    @case
    def airplane_without_sim():
        until(lambda: t.ok("status"), lambda s: s["registered"], "registered")
        ctl.RemoveModem()
        time.sleep(0.2)
        ctl.AddModemWithoutSim()
        t.status(lambda s: s["sim"] == "absent", "no SIM", timeout=GRACE + 3)
        power = lambda: int(ctl.PowerState())
        try:
            n = len(w.log())
            t.ok("radio.set", on=False)
            until(power, lambda p: p == 2, "the radio off without a SIM")
            expect(since(n) == ["SetPowerState 2"], since(n))
            sos = t.ok("dial", number="112")["call_id"]
            t.call(sos, "alerting")
            log = since(n)
            expect(log.index("SetPowerState 3") < log.index("CreateCall 112") and power() == 3, log)
            ctl.Remote(w.mm_calls()[0], "answer")
            t.call(sos, "active")
            ctl.Remote(w.mm_calls()[0], "hangup")
            c = t.call(sos, "ended")
            expect(c["reason"] == "remote", c)
            t.ok("radio.set", on=False)
            until(power, lambda p: p == 2, "the radio off again")
            n = len(w.log())
            t.ok("radio.set", on=True)
            until(power, lambda p: p == 3, "the radio on after airplane mode")
            time.sleep(0.3)
            st = t.ok("status")
            expect(since(n) == ["SetPowerState 3"] and st["radio"] and st["sim"] == "absent", (since(n), st))
        finally:
            t.ok("radio.set", on=True)
            ctl.RemoveModem()
            time.sleep(0.2)
            ctl.AddModem()
        t.status(lambda s: s["registered"] and s["sim"] == "ready", "the SIM back")

    power_refusal = "Couldn't set operating mode: QMI protocol error (52): 'DeviceNotReady'"

    # The failed modem ModemManager makes without a SIM in place of the
    # registered one; put back with the SIM after the case, the radio on.
    def failed_modem():
        until(lambda: t.ok("status"), lambda s: s["registered"], "registered")
        ctl.RemoveModem()
        time.sleep(0.2)
        ctl.AddModemWithoutSim()
        t.status(lambda s: s["sim"] == "absent", "no SIM", timeout=GRACE + 3)

    def sim_modem():
        t.rpc("radio.set", on=True)
        ctl.RemoveModem()
        time.sleep(0.2)
        ctl.AddModem()

    # Airplane mode without a SIM, ModemManager refusing the
    # SetPowerState(low) once: asked again after 5 s, the radio off then.
    # telephonyd took the radio for off and never asked again: the failed
    # modem's radio stayed at full power through airplane mode.
    @case
    def airplane_without_sim_power_refused():
        failed_modem()
        try:
            mark, n = len(w.lines), len(w.log())
            ctl.Refuse("SetPowerState", power_refusal, False)
            t.ok("radio.set", on=False)
            until(lambda: int(ctl.PowerState()), lambda p: p == 2, "low power once asked again", timeout=10)
            expect(since(n) == ["SetPowerState 2", "SetPowerState 2"], since(n))
            said = "phone-telephonyd: powering the radio down: %s; trying again in 5 s" % power_refusal
            expect(said in w.journal(mark), w.journal(mark))
        finally:
            sim_modem()
        t.status(lambda s: s["registered"] and s["sim"] == "ready", "the SIM back")

    # The same with the SetPowerState(on) that ends airplane mode: asked
    # again after 5 s, the radio on again (an emergency call on a failed
    # modem goes out only with it).
    @case
    def airplane_without_sim_power_up_refused():
        failed_modem()
        try:
            t.ok("radio.set", on=False)
            until(lambda: int(ctl.PowerState()), lambda p: p == 2, "the radio off without a SIM")
            mark, n = len(w.lines), len(w.log())
            ctl.Refuse("SetPowerState", power_refusal, False)
            t.ok("radio.set", on=True)
            until(lambda: int(ctl.PowerState()), lambda p: p == 3, "the radio on once asked again", timeout=10)
            st = t.ok("status")
            expect(since(n) == ["SetPowerState 3", "SetPowerState 3"] and st["radio"], (since(n), st))
            said = "phone-telephonyd: powering the radio up: %s; trying again in 5 s" % power_refusal
            expect(said in w.journal(mark), w.journal(mark))
        finally:
            sim_modem()
        t.status(lambda s: s["registered"] and s["sim"] == "ready", "the SIM back")

    power_up_said = "phone-telephonyd: powering the radio up: %s; trying again in 5 s" % power_refusal

    # What the mock was asked of the radio and the call.
    def radio_and_call(log):
        return [e for e in log if e.startswith(("SetPowerState", "CreateCall", "Start"))]

    # The failed modem in airplane mode, its radio in low power.
    def failed_modem_off():
        t.ok("radio.set", on=False)
        until(lambda: int(ctl.PowerState()), lambda p: p == 2, "the radio off without a SIM")

    # An emergency number dialled in airplane mode without a SIM,
    # ModemManager refusing the SetPowerState(on) for it once: the call
    # waits, dialing, for the retry 5 s later and goes out once the radio
    # is on. It used to go to CreateCall at once, on the modem in low
    # power, which cannot place it (the mock's Start refuses it). The call
    # screen says the radio is being turned on throughout (owner,
    # 2026-12-14): it used to say "Calling 112...".
    @case
    def emergency_call_waits_for_the_radio():
        failed_modem()
        try:
            failed_modem_off()
            mark, n = len(w.lines), len(w.log())
            ctl.Refuse("SetPowerState", power_refusal, False)
            sos = t.ok("dial", number="112")["call_id"]
            until(lambda: w.journal(mark), lambda j: power_up_said in j, "the refused power-on in the journal")
            time.sleep(1)
            expect([(c["id"], c["state"], c.get("waiting")) for c in t.ok("calls")] == [(sos, "dialing", "radio")], t.ok("calls"))
            expect(radio_and_call(since(n)) == ["SetPowerState 3"] and int(ctl.PowerState()) == 2, since(n))
            got, c = call_said(sos, "alerting", timeout=10)
            expect(c["emergency"] and got == FOR_THE_RADIO, got)
            log = radio_and_call(since(n))
            expect(log == ["SetPowerState 3", "SetPowerState 3", "CreateCall 112", "Start 112"] and int(ctl.PowerState()) == 3, log)
            t.ok("hangup", call_id=sos)
            c = t.call(sos, "ended")
            expect(c["reason"] == "hangup", c)
        finally:
            sim_modem()
        t.status(lambda s: s["registered"] and s["sim"] == "ready", "the SIM back")

    # An emergency number dialled with the radio on while the failed modem
    # is left in low power (its power-on refused as airplane mode ended,
    # the retry waiting): the power-on is asked again at once and the call
    # goes out once it is taken; the retry asks nothing more. It used to go
    # to CreateCall at once, on the modem in low power.
    @case
    def emergency_call_on_a_failed_modem_left_low():
        failed_modem()
        try:
            failed_modem_off()
            mark, n = len(w.lines), len(w.log())
            ctl.Refuse("SetPowerState", power_refusal, False)
            t.ok("radio.set", on=True)
            until(lambda: w.journal(mark), lambda j: power_up_said in j, "the refused power-on in the journal")
            refused = time.time()
            sos = t.ok("dial", number="112")["call_id"]
            got, c = call_said(sos, "alerting", timeout=3)
            expect(c["emergency"] and got == FOR_THE_RADIO, got)
            time.sleep(max(0, refused + 5.5 - time.time()))
            log = radio_and_call(since(n))
            expect(log == ["SetPowerState 3", "SetPowerState 3", "CreateCall 112", "Start 112"] and int(ctl.PowerState()) == 3, log)
            t.ok("hangup", call_id=sos)
            t.call(sos, "ended")
        finally:
            sim_modem()
        t.status(lambda s: s["registered"] and s["sim"] == "ready", "the SIM back")

    unsupported = "Requested power transition is not supported by this modem"

    # The same in airplane mode, ModemManager answering that the modem
    # cannot be powered up (Core.Unsupported), which no retry changes: the
    # call ends at once with why, as one whose Enable failed, and nothing
    # goes to CreateCall. It used to go out on the modem in low power and
    # fail there.
    @case
    def emergency_call_radio_cannot_turn_on():
        failed_modem()
        try:
            failed_modem_off()
            mark, n = len(w.lines), len(w.log())
            ctl.RefuseAs("SetPowerState", "Core.Unsupported", unsupported)
            sos = t.ok("dial", number="112")["call_id"]
            c = t.call(sos, "ended")
            why = "the modem did not turn on for the call: " + unsupported
            expect(c["reason"] == "failed" and c["cause"] == "modem" and c["emergency"] and c.get("error") == why, c)
            expect(radio_and_call(since(n)) == ["SetPowerState 3"], since(n))
            said = "phone-telephonyd: call %s failed: %s" % (sos, why)
            until(lambda: w.journal(mark), lambda j: said in j, "why in the journal")
        finally:
            sim_modem()
        t.status(lambda s: s["registered"] and s["sim"] == "ready", "the SIM back")

    # An emergency call on a modem ModemManager never enabled, ringing,
    # then answered and hung up by the other end: the call screen follows
    # it, from dialing to ended by the other end.
    def answered_then_ended(sos):
        got, c = call_said(sos, "alerting")
        path = w.mm_calls()[-1]
        ctl.Remote(path, "answer")
        more, _ = call_said(sos, "active")
        ctl.Remote(path, "hangup")
        rest, end = call_said(sos, "ended")
        got += more + rest
        expect(c["emergency"] and got == [("dialing", ""), ("alerting", ""), ("active", ""), ("ended", "")], got)
        expect(end["reason"] == "remote", end)

    # Without a SIM (the failed modem). On a QMI modem ModemManager 1.24
    # hears what the network does to a call only once it has set up its
    # Voice events, which it does as it enables the modem; Kario's patch
    # 0029 sets them up for a failed or locked one too. Without it the
    # call said dialing throughout (the case after).
    @case
    def emergency_call_answered_without_sim():
        failed_modem()
        try:
            answered_then_ended(t.ok("dial", number="112")["call_id"])
        finally:
            sim_modem()
        t.status(lambda s: s["registered"] and s["sim"] == "ready", "the SIM back")

    # The same with a ModemManager without patch 0029: the call says dialing
    # whatever the other end does, and hanging it up still ends it.
    @case
    def emergency_call_without_the_voice_events_patch():
        polled(lambda s: s["registered"], "registered")
        ctl.LimitedVoiceEvents(False)
        try:
            ctl.RemoveModem()
            time.sleep(0.2)
            ctl.AddModemWithoutSim()
            t.status(lambda s: s["sim"] == "absent", "no SIM", timeout=GRACE + 3)
            n = len(w.log())
            sos = t.ok("dial", number="112")["call_id"]
            until(lambda: since(n), lambda log: "Start 112" in log, "the emergency call started")
            ctl.Remote(w.mm_calls()[-1], "answer")
            time.sleep(0.5)
            calls = t.ok("calls")
            expect([(c["id"], c["state"]) for c in calls] == [(sos, "dialing")], calls)
            t.ok("hangup", call_id=sos)
            c = t.call(sos, "ended")
            expect(c["reason"] == "hangup", c)
        finally:
            ctl.LimitedVoiceEvents(True)
            sim_modem()
        t.status(lambda s: s["registered"] and s["sim"] == "ready", "the SIM back")

    # The SIM asking for its PIN, as ModemManager makes the modem after a
    # restart with a PIN-protected SIM; after the case unlocked, its PIN
    # lock off and the radio on, ModemManager with patch 0028 again.
    def locked_sim():
        polled(lambda s: s["registered"], "registered")
        ctl.LockSim("1234")
        polled(lambda s: s["sim"] == "pin", "the SIM asking for its PIN")

    def unlocked_sim():
        for c in t.ok("calls"):
            t.rpc("hangup", call_id=c["id"])
        t.rpc("radio.set", on=True)
        ctl.LockedPowerUp(True)
        if not ctl.HasModem():
            ctl.AddModemLocked("1234", 3)
        polled(lambda s: s["sim"] == "pin", "the SIM asking for its PIN", timeout=GRACE + 3)
        t.ok("sim.unlock", pin="1234")
        expect(t.wait("unlock", lambda e: e.get("event") == "unlock")["ok"], "unlocked")
        polled(lambda s: s["registered"] and s["sim"] == "ready", "registered after the PIN")
        t.ok("sim.pin_lock", pin="1234", on=False)
        expect(t.wait("lock off", lambda e: e.get("event") == "pin")["ok"], "lock off")
        polled(lambda s: not s["pin_lock"], "the PIN lock off")

    # The SIM locked (the modem is never enabled before the PIN) in airplane
    # mode, which leaves the locked modem in low power: an emergency number
    # powers it up (SetPowerState(on), which Kario's ModemManager takes in
    # the locked state, patch 0028) and goes out on it as it is, the call
    # screen saying the radio is being turned on until then. Airplane mode
    # ends with the call, as with the SIM unlocked; switched on again, it
    # takes the locked modem back to low power, and off again powers it up
    # (without the patch it stayed in low power until the PIN). The call
    # used to stay dialing until hung up: nothing powered a locked modem up.
    @case
    def emergency_call_locked_in_airplane_mode():
        locked_sim()
        power = lambda: int(ctl.PowerState())
        try:
            n = len(w.log())
            t.ok("radio.set", on=False)
            until(power, lambda p: p == 2, "the locked modem in low power")
            sos = t.ok("dial", number="112")["call_id"]
            got, c = call_said(sos, "alerting")
            expect(c["emergency"] and got == FOR_THE_RADIO, got)
            log = radio_and_call(since(n))
            expect(log == ["SetPowerState 2", "SetPowerState 3", "CreateCall 112", "Start 112"] and power() == 3, log)
            r = t.rpc("radio.set", on=False)
            expect(not r["ok"] and r["err"] == "an emergency call is in progress", r)
            t.ok("hangup", call_id=sos)
            c = t.call(sos, "ended")
            expect(c["reason"] == "hangup", c)
            st = t.ok("status")
            expect(st["radio"] and st["sim"] == "pin" and power() == 3, (st, power()))
            n = len(w.log())
            t.ok("radio.set", on=False)
            until(power, lambda p: p == 2, "the locked modem in low power again")
            time.sleep(0.3)
            st = t.ok("status")
            expect(radio_and_call(since(n)) == ["SetPowerState 2"] and not st["radio"] and st["sim"] == "pin", (since(n), st))
            n = len(w.log())
            t.ok("radio.set", on=True)
            until(power, lambda p: p == 3, "the locked modem powered up as airplane mode ends")
            st = t.ok("status")
            expect(radio_and_call(since(n)) == ["SetPowerState 3"] and st["radio"] and st["sim"] == "pin", (since(n), st))
        finally:
            unlocked_sim()

    # The same with a ModemManager without Kario's patch 0028, which powers
    # a locked modem up only once its PIN is entered (Core.WrongState): the
    # call ends at once with why, said as the modem's failure, and nothing
    # goes to CreateCall. It used to stay dialing until hung up.
    @case
    def emergency_call_locked_radio_cannot_turn_on():
        locked_sim()
        ctl.LockedPowerUp(False)
        try:
            t.ok("radio.set", on=False)
            until(lambda: int(ctl.PowerState()), lambda p: p == 2, "the locked modem in low power")
            mark, n = len(w.lines), len(w.log())
            sos = t.ok("dial", number="112")["call_id"]
            c = t.call(sos, "ended")
            why = "the modem did not turn on for the call: Must be in disabled or failed state"
            expect(c["reason"] == "failed" and c["cause"] == "modem" and c["emergency"] and c.get("error") == why, c)
            expect(radio_and_call(since(n)) == ["SetPowerState 3"] and int(ctl.PowerState()) == 2, since(n))
            said = "phone-telephonyd: call %s failed: %s" % (sos, why)
            until(lambda: w.journal(mark), lambda j: said in j, "why in the journal")
        finally:
            unlocked_sim()

    # An emergency number dialled with the radio on while the locked modem
    # is left in low power (its power-on refused once as airplane mode
    # ended; the retry asks a locked modem nothing): the power-on is asked
    # again at once and the call goes out once it is taken. It used to go
    # to CreateCall at once, on the modem in low power, and fail there.
    @case
    def emergency_call_on_a_locked_modem_left_low():
        locked_sim()
        try:
            t.ok("radio.set", on=False)
            until(lambda: int(ctl.PowerState()), lambda p: p == 2, "the locked modem in low power")
            mark, n = len(w.lines), len(w.log())
            ctl.Refuse("SetPowerState", power_refusal, False)
            t.ok("radio.set", on=True)
            until(lambda: w.journal(mark), lambda j: power_up_said in j, "the refused power-on in the journal")
            refused = time.time()
            sos = t.ok("dial", number="112")["call_id"]
            got, c = call_said(sos, "alerting", timeout=3)
            expect(c["emergency"] and got == FOR_THE_RADIO, got)
            time.sleep(max(0, refused + 5.5 - time.time()))
            log = radio_and_call(since(n))
            expect(log == ["SetPowerState 3", "SetPowerState 3", "CreateCall 112", "Start 112"] and int(ctl.PowerState()) == 3, log)
            t.ok("hangup", call_id=sos)
            t.call(sos, "ended")
        finally:
            unlocked_sim()

    # ModemManager making the modem anew with the SIM locked (it restarted,
    # the card came back) in airplane mode, the modem in low power: an
    # emergency number dialled while there is no modem waits for it, then
    # powers it up and goes out on it. It used to stay dialing once the
    # modem came: a locked modem in low power was never powered up.
    @case
    def emergency_call_as_a_locked_modem_comes_low():
        polled(lambda s: s["registered"], "registered")
        try:
            t.ok("radio.set", on=False)
            until(lambda: int(ctl.PowerState()), lambda p: p == 2, "the radio off")
            ctl.RemoveModem()
            n = len(w.log())
            sos = t.ok("dial", number="112")["call_id"]
            expect(t.ok("status")["radio"], "the radio on for the emergency call")
            ctl.AddModemLocked("1234", 2)
            got, c = call_said(sos, "alerting", timeout=GRACE + 3)
            expect(c["emergency"] and got == [("dialing", "modem")] + FOR_THE_RADIO, got)
            log = radio_and_call(since(n))
            expect(log == ["SetPowerState 3", "CreateCall 112", "Start 112"] and int(ctl.PowerState()) == 3, log)
            t.ok("hangup", call_id=sos)
            t.call(sos, "ended")
        finally:
            unlocked_sim()

    # The emergency call the other end answers and hangs up, as without a
    # SIM (emergency_call_answered_without_sim), on the modem ModemManager
    # makes with the SIM locked (it restarted): without patch 0029 the call
    # said dialing throughout.
    @case
    def emergency_call_answered_locked():
        polled(lambda s: s["registered"], "registered")
        try:
            ctl.RemoveModem()
            time.sleep(0.2)
            ctl.AddModemLocked("1234", 3)
            polled(lambda s: s["sim"] == "pin", "the SIM asking for its PIN", timeout=GRACE + 3)
            answered_then_ended(t.ok("dial", number="112")["call_id"])
            expect(t.ok("status")["sim"] == "pin", "the SIM still locked")
        finally:
            unlocked_sim()

    # 112 on a modem ModemManager never enabled, ringing, then ended by the
    # network with an error: failed, with that cause.
    def network_error(cause):
        sos = t.ok("dial", number="112")["call_id"]
        t.call(sos, "alerting")
        ctl.Remote(w.mm_calls()[-1], "error")
        c = t.call(sos, "ended")
        expect(c["reason"] == "failed" and c["emergency"] and c.get("cause") == cause, c)
        expect(c.get("error") == "the network or the modem ended the call with an error", c)

    # On the locked modem, and on the failed one without a SIM: the
    # modem's or the network's error (cause modem), as on a modem
    # ModemManager enabled. On the locked one it said no-network (Phone:
    # "no network within reach"): ModemManager does not register a locked
    # modem, whose registration it leaves idle.
    @case
    def emergency_call_locked_network_error():
        locked_sim()
        try:
            network_error("modem")
        finally:
            unlocked_sim()
        failed_modem()
        try:
            network_error("modem")
        finally:
            sim_modem()
        t.status(lambda s: s["registered"] and s["sim"] == "ready", "the SIM back")

    # The same with no cell within reach, as the modem answers GetCellInfo
    # (Kario's patch 0018): off every network (cause no-network), locked
    # or without a SIM. Without a SIM it said modem (the modem failed).
    @case
    def emergency_call_out_of_reach_network_error():
        ctl.Cells([])
        try:
            locked_sim()
            try:
                network_error("no-network")
            finally:
                unlocked_sim()
            failed_modem()
            try:
                network_error("no-network")
            finally:
                sim_modem()
        finally:
            ctl.Cells([NET["sim_mcc"] + "00"])
        t.status(lambda s: s["registered"] and s["sim"] == "ready", "the SIM back")

    # Emergency numbers go by the country (owner, 2026-12-05). Without a
    # SIM the failed modem's cell names it (GetCellInfo, Kario's patch
    # 0018): under China's network 120 is an emergency call, which
    # telephonyd lists in the file ModemManager reads (patch 0017) and
    # ModemManager places, as without the patch it would not (only
    # emergency calls allowed); under a United States network 120 is an
    # ordinary number, refused without a SIM, and 911 goes out. telephonyd
    # used to take 120 for an emergency number everywhere and list nothing.
    # status's last_mcc follows the network registered on and the cell, and
    # in airplane mode, with neither, it is the clue.
    @case
    def country_emergency_numbers_without_sim():
        st = until(lambda: t.ok("status"), lambda s: s["registered"], "registered")
        expect(st.get("last_mcc") == NET["sim_mcc"], st)
        listed = lambda: open(os.environ["MM_EMERGENCY_NUMBERS_FILE"], encoding="utf-8").read().split()

        def without_sim(mcc):
            ctl.RemoveModem()
            time.sleep(0.2)
            ctl.AddModemWithoutSim()
            return t.status(lambda s: s["sim"] == "absent" and s.get("cell_mcc") == mcc, "no SIM, the network %s within reach" % mcc,
                            timeout=GRACE + 3)

        def placed(number):
            n = len(w.log())
            call = t.ok("dial", number=number)["call_id"]
            expect(t.call(call, "dialing")["emergency"], "%s an emergency call" % number)
            until(lambda: w.log()[n:], lambda log: "CreateCall " + number in log, "%s placed" % number)
            t.call(call, "alerting")
            t.ok("hangup", call_id=call)
            t.call(call, "ended")
        try:
            st = without_sim(NET["sim_mcc"])
            expect(st["emergency_country"] == "CN" and st["emergency_from"] == "cell" and "120" in st["emergency_numbers"], st)
            expect("120" in listed() and "122" in listed(), listed())
            placed("120")
            ctl.ListedNumbers(False)
            call = t.ok("dial", number="120")["call_id"]
            c = t.call(call, "ended")
            expect(c["reason"] == "failed" and "only emergency calls allowed" in c.get("error", ""), c)
            ctl.ListedNumbers(True)

            ctl.Cells(["310260"])
            st = without_sim("310")
            expect(st["emergency_country"] == "" and st["emergency_from"] == "cell" and st["emergency_numbers"] == ["112", "911"], st)
            expect(st.get("last_mcc") == "310", st)
            expect("120" not in listed(), listed())
            r = t.rpc("dial", number="120")
            expect(not r["ok"] and r["err"] == "no SIM card", r)
            placed("911")
            t.events.clear()
            t.ok("radio.set", on=False)
            st = t.status(lambda s: not s["radio"] and "cell_mcc" not in s, "airplane mode, no cell", timeout=GRACE + 3)
            expect(st["emergency_from"] == "last-network" and st["emergency_country"] == "" and st.get("last_mcc") == "310", st)
        finally:
            t.ok("radio.set", on=True)
            ctl.ListedNumbers(True)
            ctl.Cells([NET["sim_mcc"] + "00"])
            ctl.RemoveModem()
            time.sleep(0.2)
            ctl.AddModem()
        st = t.status(lambda s: s["registered"] and s["sim"] == "ready", "the SIM back")
        expect("cell_mcc" not in st and st["emergency_from"] == "network" and st.get("last_mcc") == NET["sim_mcc"], st)

    def two_digits_placed(number):
        n = len(w.log())
        call = t.ok("dial", number=number)["call_id"]
        expect(t.call(call, "dialing")["emergency"], "%s an emergency call" % number)
        until(lambda: w.log()[n:], lambda log: "CreateCall " + number in log, "%s placed" % number)
        t.call(call, "alerting")
        t.ok("hangup", call_id=call)
        t.call(call, "ended")

    def two_digits_refused(number):
        n = len(w.log())
        r = t.rpc("dial", number=number)
        expect(not r["ok"] and r["err"] == "invalid number '%s'" % number, r)
        expect(not [e for e in w.log()[n:] if e.startswith("CreateCall")], w.log()[n:])

    # Two-digit emergency numbers (France's 15, 17 and 18) go out as
    # emergency calls where they are emergency numbers: telephonyd lists
    # them for ModemManager (patch 0017), which places them without a SIM
    # too. Here a French network within reach of a modem without a SIM says
    # where the phone is (the region saying it: telephonyd_test). Under
    # China's 15, and 99 anywhere, are refused as typos; no message goes to
    # 15. telephonyd used to dial nothing under three digits.
    @case
    def two_digit_emergency_numbers():
        listed = lambda: open(os.environ["MM_EMERGENCY_NUMBERS_FILE"], encoding="utf-8").read().split()

        def without_sim(mcc):
            ctl.RemoveModem()
            time.sleep(0.2)
            ctl.AddModemWithoutSim()
            return t.status(lambda s: s["sim"] == "absent" and s.get("cell_mcc") == mcc, "no SIM, the network %s within reach" % mcc,
                            timeout=GRACE + 3)
        try:
            ctl.Cells(["20801"])
            st = without_sim("208")
            expect(st["emergency_country"] == "FR" and st["emergency_from"] == "cell", st)
            expect(st["emergency_numbers"] == ["112", "911", "15", "17", "18"], st)
            expect({"15", "17", "18"} <= set(listed()), listed())
            two_digits_placed("15")
            two_digits_refused("99")
            r = t.rpc("sms.send", to="15", text="help")
            expect(not r["ok"] and r["err"] == "invalid number '15'", r)
            ctl.Cells([NET["sim_mcc"] + "00"])
            st = without_sim(NET["sim_mcc"])
            expect(st["emergency_country"] == "CN" and "15" not in st["emergency_numbers"] and "15" not in listed(), (st, listed()))
            two_digits_refused("15")
        finally:
            ctl.Cells([NET["sim_mcc"] + "00"])
            ctl.RemoveModem()
            time.sleep(0.2)
            ctl.AddModem()
        t.status(lambda s: s["registered"] and s["sim"] == "ready", "the SIM back")

    # A SIM's own emergency number of two digits (EF_ECC; ModemManager reads
    # it so) is one in China too, where the country's table has none of two
    # digits: placed as an emergency call; 18 stays refused.
    @case
    def sim_two_digit_emergency_number():
        try:
            ctl.SimEmergencyNumbers(["000", "17"])
            ctl.RemoveModem()
            time.sleep(0.2)
            ctl.AddModem()
            st = polled(lambda s: s["registered"] and s.get("sim_emergency_numbers") == ["000", "17"], "the SIM's 17")
            expect(st["emergency_country"] == "CN" and "17" in st["emergency_numbers"], st)
            two_digits_placed("17")
            two_digits_refused("18")
        finally:
            ctl.SimEmergencyNumbers(["000"])
            ctl.RemoveModem()
            time.sleep(0.2)
            ctl.AddModem()
        polled(lambda s: s["registered"] and s.get("sim_emergency_numbers") == ["000"], "the SIM back")

    # The SIM as a secure element (docs/30 §6.2): uicc.* through the board's
    # program. telephonyd writes the channel into the class byte (0x80 on
    # channel 1: 0x81), refuses what the program refuses in its own words,
    # and closes the channel on the card as nfcd closes it.
    uicc = w.uicc

    def uicc_event(what):
        return t.wait(what, lambda e: e.get("event") == "uicc", timeout=GRACE + 3)

    @case
    def sim_channels():
        polled(lambda s: s["registered"], "registered")
        expect(t.ok("uicc.state") == {"card": True, "channels": 0}, t.ok("uicc.state"))
        r = t.ok("uicc.open", aid=PURSE)
        ch, n = r["channel"], len(uicc.lines)
        expect(r["select"].endswith(PURSE + "9000") and uicc.lines[-1] == "open " + PURSE, (r, uicc.lines))
        expect(t.ok("uicc.transmit", channel=ch, apdu="805C000204")["apdu"] == "000003e89000", uicc.lines)
        expect(uicc.lines[n:] == ["transmit 1 815c000204"], uicc.lines[n:])
        expect(t.ok("uicc.state")["channels"] == 1 and list(uicc.channels) == [1], uicc.channels)
        r = t.rpc("uicc.open", aid="a000000151000000")
        expect(not r["ok"] and r["err"] == "no such applet on the SIM", r)
        t.ok("uicc.close", channel=ch)
        until(lambda: dict(uicc.channels), lambda c: not c, "the channel closed on the card")
        r = t.rpc("uicc.transmit", channel=ch, apdu="805C000204")
        expect(not r["ok"] and r["err"] == "the SIM's channel is closed", r)
        expect(uicc.lines[-1] == "close 1" and uicc.conns == 1 and t.ok("uicc.state")["channels"] == 0, uicc.lines)

    # The card taken out with a channel open (Kario's ModemManager sets the
    # modem's Sim "/" at once): one uicc event names it, telephonyd lets
    # the program go (which closes it on the card), and the channel stays
    # closed; with the card back a new one opens.
    @case
    def sim_channels_card_out():
        ch = t.ok("uicc.open", aid=PURSE)["channel"]
        ended = uicc.ended
        t.events.clear()
        ctl.TakeSim(True, int(PROBE * 1000))
        try:
            ev = uicc_event("the channel gone with the card")
            expect(ev["closed"] == [ch], ev)
            until(lambda: uicc.ended, lambda e: e > ended, "the program's connection closed")
            r = t.rpc("uicc.transmit", channel=ch, apdu="805C000204")
            expect(not r["ok"] and r["err"] == "the SIM's channel is closed", r)
            r = t.rpc("uicc.open", aid=PURSE)
            expect(not r["ok"] and r["err"] == "no SIM card", r)
            expect(not t.ok("uicc.state")["card"], t.ok("uicc.state"))
            polled(lambda s: s["sim"] == "absent", "no SIM", timeout=PROBE + GRACE)
            time.sleep(0.3)
            expect(not [e for e in t.events if e.get("event") == "uicc"], "a second uicc event")
        finally:
            sim_back()
        back = t.ok("uicc.open", aid=PURSE)["channel"]
        expect(back != ch and t.ok("uicc.transmit", channel=back, apdu="805C000204")["apdu"] == "000003e89000", back)
        t.ok("uicc.close", channel=back)

    # The program goes (it crashed, or lost the modem) with a channel open:
    # the channel is gone, said once; the next open starts it again.
    @case
    def sim_channels_program_gone():
        ch = t.ok("uicc.open", aid=PURSE)["channel"]
        conns = uicc.conns
        t.events.clear()
        uicc.hang_up()
        ev = uicc_event("the channel gone with the program")
        expect(ev["closed"] == [ch] and t.ok("uicc.state")["channels"] == 0, ev)
        again = t.ok("uicc.open", aid=PURSE)["channel"]
        expect(uicc.conns == conns + 1, uicc.conns)
        t.ok("uicc.close", channel=again)

    # ModemManager goes with a channel open: the channel too.
    @case
    def sim_channels_modemmanager_gone():
        ch = t.ok("uicc.open", aid=PURSE)["channel"]
        t.events.clear()
        w.stop_mock()
        try:
            ev = uicc_event("the channel gone with ModemManager")
            expect(ev["closed"] == [ch], ev)
        finally:
            w.start_mock()
        t.status(lambda s: s["registered"], "ModemManager back")
        t.ok("uicc.close", channel=t.ok("uicc.open", aid=PURSE)["channel"])

    # A client goes with channels open (phone-nfcd died): telephonyd closes
    # each on the card, and another client's stays open; a handle is only
    # its own client's to use or close.
    @case
    def sim_channels_client_gone():
        mine = t.ok("uicc.open", aid=PURSE)["channel"]
        other = Telephonyd(w.sock)
        other.ok("uicc.open", aid=PURSE)
        other.ok("uicc.open", aid=PURSE)
        expect(sorted(uicc.channels) == [1, 2, 3], uicc.channels)
        n = len(uicc.lines)
        other.sock.close()
        until(lambda: sorted(uicc.channels), lambda c: c == [1], "the gone client's two channels closed on the card")
        expect(sorted(uicc.lines[n:]) == ["close 2", "close 3"], uicc.lines[n:])
        expect(t.ok("uicc.state")["channels"] == 1, t.ok("uicc.state"))
        expect(t.ok("uicc.transmit", channel=mine, apdu="805C000204")["apdu"] == "000003e89000", uicc.lines)
        other = Telephonyd(w.sock)
        try:
            r = other.rpc("uicc.transmit", channel=mine, apdu="805C000204")
            expect(not r["ok"] and r["err"] == "the SIM's channel is closed", r)
            other.ok("uicc.close", channel=mine)
            expect(sorted(uicc.channels) == [1] and t.ok("uicc.state")["channels"] == 1, uicc.lines)
        finally:
            other.sock.close()
        t.ok("uicc.close", channel=mine)
        until(lambda: dict(uicc.channels), lambda c: not c, "the channel closed on the card")

    # EF_DIR through the program (dir), on a connection of its own: its
    # records, in hex as the program sent them; nofile as no EF_DIR; a
    # program that does not know the line, refusing it or hanging up, says
    # no and leaves the channel open on the other connection alone.
    @case
    def sim_channels_dir():
        usim = "61184f10a0000000871002ff86ffff89ffffffff50045553494d" + "ff" * 6
        unused = "ff" * 32
        ch = t.ok("uicc.open", aid=PURSE)["channel"]
        conns, n = uicc.conns, len(uicc.lines)
        t.events.clear()
        try:
            uicc.dir = "ok %s %s" % (usim.upper(), unused.upper())
            r = t.ok("uicc.dir")
            expect(r == {"records": [usim, unused]}, r)
            expect(uicc.lines[n:] == ["dir"] and uicc.conns == conns + 1, (uicc.lines[n:], uicc.conns))
            for says, err in (("err nofile", "the SIM has no EF_DIR"),
                              ("err failed unknown request", "unknown request"),
                              (None, "the SIM's channel is closed")):
                uicc.dir = says
                r = t.rpc("uicc.dir")
                expect(not r["ok"] and r["err"] == err, (says, r))
        finally:
            uicc.dir = "ok"
        expect(t.ok("uicc.transmit", channel=ch, apdu="805C000204")["apdu"] == "000003e89000", uicc.lines)
        expect(len(uicc.channels) == 1 and t.ok("uicc.state")["channels"] == 1, uicc.channels)
        time.sleep(0.3)
        expect(not [e for e in t.events if e.get("event") == "uicc"], "a uicc event")
        t.ok("uicc.close", channel=ch)
        until(lambda: dict(uicc.channels), lambda c: not c, "the channel closed on the card")

    # A board without the program: no channels and no EF_DIR, as with the
    # backend before. (The idle connections the cases above left go first.)
    @case
    def sim_channels_without_the_program():
        uicc.hang_up()
        uicc.gone()
        time.sleep(0.3)
        try:
            r = t.rpc("uicc.state")
            expect(not r["ok"] and r["err"] == "the SIM's logical channels are not available with this modem backend", r)
            r = t.rpc("uicc.open", aid=PURSE)
            expect(not r["ok"] and r["err"] == "the SIM's logical channels are not available with this modem backend", r)
            r = t.rpc("uicc.dir")
            expect(not r["ok"] and r["err"] == "the SIM's logical channels are not available with this modem backend", r)
        finally:
            uicc.gone(False)
        expect(t.ok("uicc.state")["card"], "the program back")

    # The SIM's emergency numbers ModemManager does not say (a QMI modem
    # without an AT port: Sim.EmergencyNumbers empty) come from the board's
    # program (ecc, docs/30 §6.2.1). A card ModemManager makes with these.
    def new_sim(numbers):
        m = w.control()
        m.SimEmergencyNumbers(numbers)
        m.RemoveModem()
        time.sleep(0.2)
        m.AddModem()

    def file_numbers():
        return open(os.environ["MM_EMERGENCY_NUMBERS_FILE"], encoding="utf-8").read().split()

    def ecc_said(mark):
        return [l for l in w.journal(mark) if "the SIM's emergency numbers from its EF_ECC" in l]

    # The card the other cases have (ModemManager says its 000), the
    # program as they have it.
    def ecc_card_back():
        if uicc.ecc_gate:
            uicc.ecc_gate.set()
        uicc.ecc, uicc.ecc_gate = "ok", None
        m = w.control()
        m.SimEmergencyNumbers(["000"])
        m.PutSim(300)
        polled(lambda s: s["registered"] and s["sim"] == "ready" and s.get("sim_emergency_numbers") == ["000"], "the SIM back",
               timeout=GRACE + 3)

    # telephonyd asks the program for EF_ECC once, on a connection of its
    # own, and takes its numbers of 2 to 6 digits, each once, their
    # categories ignored: in the status, the emergency list and the file
    # ModemManager reads (patch 0017), so a number of the SIM alone (123)
    # goes out off the network; said in a journal line. A call placed while
    # the program has not answered goes by what is known: 112 at once, 123
    # refused. telephonyd used to take none: 123 refused off the network.
    @case
    def sim_ecc_through_the_program():
        conns, n, mark = uicc.conns, len(uicc.lines), len(w.lines)
        gate = uicc.ecc_gate = threading.Event()
        uicc.ecc = "ok 123/00 08/1f 1/00 123/02"
        try:
            new_sim([])
            until(lambda: uicc.lines[n:], lambda l: l == ["ecc"], "EF_ECC asked of the program")
            polled(lambda s: s["registered"], "registered")
            w.control().Registration(2)
            st = polled(lambda s: not s["registered"], "off the network")
            expect("sim_emergency_numbers" not in st, st)
            r = t.rpc("dial", number="123")
            expect(not r["ok"] and r["err"] == "not registered on the network", r)
            two_digits_placed("112")
            gate.set()
            st = polled(lambda s: s.get("sim_emergency_numbers") == ["123", "08"], "the SIM's EF_ECC through the program")
            expect({"123", "08"} <= set(st["emergency_numbers"]) and {"123", "08"} <= set(file_numbers()), (st, file_numbers()))
            said = until(lambda: ecc_said(mark), lambda s: s, "the numbers said")
            expect(said == ["phone-telephonyd: the SIM's emergency numbers from its EF_ECC through the board's program: 123 08 (left out: 1)"], said)
            two_digits_placed("123")
            expect(uicc.lines[n:] == ["ecc"] and uicc.conns == conns + 1, (uicc.lines[n:], uicc.conns))
        finally:
            ecc_card_back()

    # Asked again for each card: one taken out and put back (ModemManager
    # makes the modem anew) and another, whose numbers replace the first's
    # in the file too; a card whose numbers ModemManager says is not asked,
    # and has those alone.
    @case
    def sim_ecc_for_each_card():
        n = len(uicc.lines)
        try:
            uicc.ecc = "ok 123/00"
            new_sim([])
            polled(lambda s: s["registered"] and s.get("sim_emergency_numbers") == ["123"], "the card's EF_ECC")
            uicc.ecc = "ok 999999/04 17/00"
            m = w.control()
            m.TakeSim(True, int(PROBE * 1000))
            polled(lambda s: s["sim"] == "absent", "no SIM", timeout=PROBE + GRACE)
            m.PutSim(300)
            st = polled(lambda s: s["registered"] and s.get("sim_emergency_numbers") == ["999999", "17"], "the card put back asked again",
                        timeout=GRACE + 3)
            expect("123" not in st["emergency_numbers"] and "123" not in file_numbers() and "999999" in file_numbers(), (st, file_numbers()))
            expect(uicc.lines[n:] == ["ecc", "ecc"], uicc.lines[n:])
            new_sim(["000", "17"])
            polled(lambda s: s["registered"] and s.get("sim_emergency_numbers") == ["000", "17"], "ModemManager's numbers")
            time.sleep(0.3)
            expect(uicc.lines[n:] == ["ecc", "ecc"] and "999999" not in file_numbers(), (uicc.lines[n:], file_numbers()))
        finally:
            ecc_card_back()

    # The program saying no (one from before ecc, a card without EF_ECC,
    # the card out as it says, the modem's refusal), hanging up, or none on
    # the board: no numbers, nothing else changes (the emergency list,
    # uicc events), a journal line says why.
    @case
    def sim_ecc_refused():
        base = [x for x in polled(lambda s: s["registered"], "registered")["emergency_numbers"] if x != "000"]
        try:
            for says, why in (("err failed unknown request", "unknown request"), ("err nofile", "the SIM has no EF_ECC"),
                              ("err nocard", "no SIM card"),
                              ("err failed QMI protocol error (16): 'NotSupported'", "QMI protocol error (16): 'NotSupported'"),
                              (None, "the SIM's channel is closed"), ("gone", "no such program on this board")):
                mark, n = len(w.lines), len(uicc.lines)
                t.events.clear()
                if says == "gone":
                    uicc.gone()
                else:
                    uicc.ecc = says
                try:
                    new_sim([])
                    line = "phone-telephonyd: the SIM's emergency numbers from its EF_ECC through the board's program: none (%s)" % why
                    until(lambda: ecc_said(mark), lambda s: s == [line], "%r said" % why)
                    st = polled(lambda s: s["registered"] and "sim_emergency_numbers" not in s, "the card without numbers",
                                timeout=GRACE + 3)
                    expect(st["emergency_numbers"] == base, (says, st, base))
                    expect(uicc.lines[n:] == ([] if says == "gone" else ["ecc"]), (says, uicc.lines[n:]))
                    expect(not [e for e in t.events if e.get("event") == "uicc"], "a uicc event")
                finally:
                    if says == "gone":
                        uicc.gone(False)
        finally:
            ecc_card_back()

    @case
    def modemmanager_restarts():
        w.stop_mock()
        t.status(lambda s: not s["registered"], "ModemManager gone")
        w.start_mock()
        t.status(lambda s: s["registered"] and s["operator"] == NET["operator"], "ModemManager back")

    # systemd counts ModemManager's automatic restarts over the whole boot,
    # and its unit's steps keep every one after the 5th of a boot 30 s
    # apart, without calls. The Shell has them counted from naught again
    # once a ModemManager has kept its bus name a minute (shell/radios.go):
    # without polkit systemd takes ResetFailedUnit from root alone, and
    # telephonyd is a user of its own (docs/17 §5.8). telephonyd asks systemd
    # nothing, past the minute (STEADY here) after a ModemManager came,
    # came again within it, or was there as telephonyd started.
    @case
    def modemmanager_restarts_left_to_the_shell():
        nonlocal t
        n = len(w.resets())
        w.stop_mock()
        w.start_mock()
        time.sleep(STEADY / 2)
        w.stop_mock()
        w.start_mock()
        time.sleep(STEADY + 1)
        t = w.restart_tel()
        polled(lambda s: s["registered"], "registered")
        time.sleep(STEADY + 1)
        expect(w.resets()[n:] == [], w.resets()[n:])
        t.events.clear()

    # ModemManager after telephonyd (the 6T's boot): a dial says what it
    # waits for, and once the modem is there a call rings and is answered.
    @case
    def modemmanager_late():
        w.stop_mock()
        t.status(lambda s: not s["registered"], "ModemManager gone")
        r = t.rpc("dial", number="10010")
        expect(not r["ok"] and r["err"] == "ModemManager is not running", r)
        w.start_mock()
        late = w.control()
        late.RemoveModem()
        time.sleep(0.5)
        r = t.rpc("dial", number="10010")
        expect(not r["ok"] and r["err"] == "ModemManager has no modem yet", r)
        late.AddModem()
        t.status(lambda s: s["registered"], "the modem up")
        late.Ring("13900007777")
        c = t.call(None, "incoming")
        t.ok("answer", call_id=c["id"])
        t.call(c["id"], "active")
        t.ok("hangup", call_id=c["id"])
        t.call(c["id"], "ended")

    def mm_log(m):
        return [str(e) for e in m.Log()]

    # ModemManager gone (telephonyd waits for no more than its stop, the
    # status held for the grace) and not back yet.
    def mm_gone(mark):
        until(lambda: w.journal(mark), lambda j: [l for l in j if "went away with ModemManager" in l and "no other has come since" in l],
              "ModemManager gone", timeout=GRACE + 3)

    # ModemManager not running (the 6T's boot, a restart) in airplane mode:
    # an emergency number is a call at once, the radio on for it; it goes
    # out once ModemManager's modem is enabled. It used to be refused. It
    # says it waits for the modem, then for its radio while it is enabled.
    @case
    def emergency_call_before_modemmanager():
        polled(lambda s: s["registered"], "registered")
        mark = len(w.lines)
        w.stop_mock()
        try:
            mm_gone(mark)
            t.ok("radio.set", on=False)
            r = t.rpc("dial", number="10010")
            expect(not r["ok"] and r["err"] == "the radio is off", r)
            t.ok("radio.set", on=True)
            r = t.rpc("dial", number="10010")
            expect(not r["ok"] and r["err"] == "ModemManager is not running", r)
            t.ok("radio.set", on=False)
            sos = t.ok("dial", number="112")["call_id"]
            expect(t.ok("status")["radio"], "the radio on for the emergency call")
            w.start_mock()
            m = w.control()
            log = until(lambda: mm_log(m), lambda log: "CreateCall 112" in log, "the call placed", timeout=GRACE + 1)
            expect(log.index("Enable True") < log.index("CreateCall 112"), log)
            got, c = call_said(sos, "alerting")
            expect(c["emergency"] and got == [("dialing", "modem")] + FOR_THE_RADIO, got)
            t.ok("hangup", call_id=sos)
            t.call(sos, "ended")
        finally:
            t.ok("radio.set", on=True)
            if w.mock.poll() is not None:
                w.start_mock()
        polled(lambda s: s["registered"] and s["radio"], "registered")

    # ModemManager starting without a card (the 6T booted without one), at
    # 1/20 of its speed, its seconds below: its modem fails after the unlock
    # retries, or at once with patch 0016. An emergency number dialled as it
    # starts waits and goes out on the failed modem as it comes.
    @case
    def boot_without_a_card():
        took = {}
        polled(lambda s: s["registered"], "registered")
        try:
            for retry in (True, False):
                mark = len(w.lines)
                w.stop_mock()
                mm_gone(mark)
                w.start_mock(args=["--card", "absent"] + (["--retry-without-card"] if retry else []))
                sos = t.ok("dial", number="112")["call_id"]
                expect(t.call(sos, "dialing")["emergency"], "an emergency call")
                m = w.control()
                until(lambda: mm_log(m), lambda log: "CreateCall 112" in log, "the call placed on the failed modem", timeout=GRACE + 1)
                took[retry] = float(m.MadeAt())
                t.call(sos, "alerting")
                expect(t.ok("status")["sim"] == "absent", t.ok("status"))
                t.ok("hangup", call_id=sos)
                t.call(sos, "ended")
                if retry:
                    waited = "phone-telephonyd: call %s: no modem, waiting for one (%d s at most)" % (sos, GRACE)
                    expect(waited in w.journal(mark), w.journal(mark))
        finally:
            w.stop_mock()
            w.start_mock()
        print("     ModemManager's start to the modem failed without a card: %.1f s with the unlock retries, %.1f s with patch 0016"
              % (took[True], took[False]), flush=True)
        expect(INIT - 0.5 <= took[False] < INIT + 3, took)
        expect(RETRIES * RETRY - 0.5 <= took[True] - took[False] < RETRIES * RETRY + 4, took)
        polled(lambda s: s["registered"] and s["sim"] == "ready", "registered with the card")

    # A card the modem sees only after its unlock check at power-on (one
    # reporting none for a moment): with patch 0016 the modem fails for want
    # of it, and the card's slot status indication has ModemManager probe it
    # again, with the card; the unlock retries found it in the same probe.
    # Either way the SIM is ready and registered.
    LATE = 6

    @case
    def card_late_at_power_on():
        took = {}
        polled(lambda s: s["registered"], "registered")
        made = lambda j: [l for l in j if l.startswith("phone-telephonyd: modem /")]
        try:
            for retry in (False, True):
                mark = len(w.lines)
                w.stop_mock()
                w.start_mock(args=["--card", "late:%d" % LATE] + (["--retry-without-card"] if retry else []))
                polled(lambda s: s["registered"] and s["sim"] == "ready" and s["data_state"] == "connected", "registered with the card",
                       timeout=(LATE + REPROBE + INIT) * SCALE + 5)
                took[retry] = float(w.control().MadeAt())
                modems = 1 if retry else 2
                until(lambda: w.journal(mark), lambda j: len(made(j)) >= modems, "the modems")
                time.sleep(0.2)
                lines = w.journal(mark)
                sims = [l for l in lines if "SIM:" in l]
                expect(len(made(lines)) == modems, lines)
                if retry:
                    expect("phone-telephonyd: SIM: absent" not in sims, lines)
                else:
                    expect(sims[-2:] == ["phone-telephonyd: SIM: absent", "phone-telephonyd: SIM: ready"], lines)
        finally:
            w.stop_mock()
            w.start_mock()
        print("     a card seen %d s after ModemManager's start: the modem with it at %.1f s with patch 0016 (failed first, probed "
              "again), %.1f s with the unlock retries" % (LATE, took[False], took[True]), flush=True)
        expect(LATE + REPROBE + INIT - 0.5 <= took[False] < LATE + REPROBE + INIT + 3, took)
        expect(INIT + 2 * RETRY - 0.5 <= took[True] < INIT + 2 * RETRY + 3, took)
        polled(lambda s: s["registered"], "registered")

    # The 6T's boot: ModemManager is on the bus seconds before its modem (it
    # probes the QRTR port first). telephonyd asks Enable as the modem comes,
    # and the stages say what each step took. Each telephonyd so far said
    # its stages up to its first signal and none after, through the
    # airplane mode, the SIM taken out and the restarts of the cases above.
    @case
    def stages_with_the_modem_late():
        nonlocal t
        expect([what for what, _ in stages(w.runs[0])] == BOOT, stages(w.runs[0]))
        for run in w.runs:
            said = [what for what, _ in stages(run)]
            expect(said and said[-1].startswith("signal") and len(set(said)) == len(said), said)
        m = w.control()
        m.RemoveModem()
        t = w.restart_tel()
        run = w.runs[-1]
        until(lambda: stages(run), lambda s: s, "ModemManager on the bus")
        time.sleep(0.5)
        m.AddModem()
        got = until(lambda: stages(run), lambda s: s[-1][0].startswith("signal"), "the first signal")
        what, at = [s[0] for s in got], [s[1] for s in got]
        expect(what[0] == "ModemManager on the bus" and re.fullmatch(r"ModemManager's modem \S+ \(disabled\)", what[1]) and what[2:] == BOOT[2:], got)
        expect(at == sorted(at) and at[1] - at[0] >= 0.45, got)
        expect(at[3] - at[1] < 0.5, "Enable asked %.2f s after the modem came" % (at[3] - at[1]))
        print("     the stages: " + ", ".join("%s +%.2f s" % (w_, a - at[0]) for w_, a in got), flush=True)

    def signals():
        return [e for e in w.log() if e in ("terse", "sync")]

    # The screen off with no call up: ModemManager's terse state (SIGUSR1);
    # a call and the screen on undo it (SIGUSR2). Each change is said once.
    @case
    def quiet_screen_off():
        until(lambda: t.ok("status"), lambda s: s["registered"], "registered")
        n = len(signals())
        t.ok("screen.set", on=False)
        until(signals, lambda s: s[n:] == ["terse"], "terse")
        t.ok("screen.set", on=False)
        w.control().Ring("13900007777")
        c = t.call(None, "incoming")
        until(signals, lambda s: s[n:] == ["terse", "sync"], "synced for the call")
        t.ok("hangup", call_id=c["id"])
        t.call(c["id"], "ended")
        until(signals, lambda s: s[n:] == ["terse", "sync", "terse"], "terse after the call")
        t.ok("screen.set", on=True)
        until(signals, lambda s: s[n:] == ["terse", "sync", "terse", "sync"], "synced at screen on")
        time.sleep(0.3)
        expect(signals()[n:] == ["terse", "sync", "terse", "sync"], signals())
        r = t.rpc("screen.set")
        expect(not r["ok"] and r["err"] == "on: true or false", r)

    # A new ModemManager's modem is not terse: told again once it is
    # enabled.
    @case
    def quiet_across_a_modemmanager_restart():
        t.ok("screen.set", on=False)
        until(signals, lambda s: s[-1:] == ["terse"], "terse")
        w.stop_mock()
        t.status(lambda s: not s["registered"], "ModemManager gone")
        w.start_mock()
        t.status(lambda s: s["registered"], "ModemManager back")
        until(signals, lambda s: s == ["terse"], "the new ModemManager terse")
        log = w.log()
        expect(log.index("Enable True") < log.index("terse"), log)
        t.ok("screen.set", on=True)
        until(signals, lambda s: s == ["terse", "sync"], "synced")

    # A ModemManager without Kario's patch would die of SIGUSR1: it gets
    # none, and the journal says so once.
    @case
    def quiet_needs_the_patch():
        w.stop_mock()
        t.status(lambda s: not s["registered"], "ModemManager gone")
        w.start_mock(terse=False)
        t.status(lambda s: s["registered"], "ModemManager back")
        mark = len(w.lines)
        warned = lambda j: [l for l in j if "does not take SIGUSR1" in l]
        t.ok("screen.set", on=False)
        until(lambda: w.journal(mark), warned, "the warning")
        for on in (True, False, True):
            t.ok("screen.set", on=on)
        time.sleep(0.3)
        expect(w.mock.poll() is None, "ModemManager signalled")
        expect(len(warned(w.journal(mark))) == 1, w.journal(mark))
        w.stop_mock()
        t.status(lambda s: not s["registered"], "ModemManager gone")
        w.start_mock()
        t.status(lambda s: s["registered"], "ModemManager back")

    # The board's modes (sku.json's modem_modes: the QCM6490 boards' LTE,
    # looked for first, and WCDMA), which telephonyd asks of ModemManager
    # (Modem.SetCurrentModes) and the journal says.
    MODES = "SetCurrentModes 3g|4g preferred=4g"
    SAID = "phone-telephonyd: the modem's modes: 3G 4G, 4G preferred"

    def board_sku():
        path = os.path.join(w.tmp, "sku.json")
        with open(path, "w") as f:
            json.dump({"modem": "modemmanager", "modem_modes": {"allowed": ["3g", "4g"], "preferred": "4g"}}, f)
        return path

    def modes_asked(n):
        return [e for e in since(n) if e.startswith("SetCurrentModes")]

    def modes_said(mark):
        return [l for l in w.journal(mark) if "the modem's modes" in l]

    def airplane_mode_round(n):
        t.ok("radio.set", on=False)
        until(lambda: since(n), lambda log: "SetPowerState 2" in log, "low power")
        t.ok("radio.set", on=True)
        until(lambda: since(n), lambda log: "Enable True" in log, "enabled again")
        polled(lambda s: s["registered"], "registered again")

    # Without them nothing is asked, airplane mode or not. With them they
    # are asked of the enabled modem telephonyd finds, again after each
    # enable and of a modem made anew, once each (ModemManager answering at
    # once for the modes the modem keeps).
    @case
    def modes_after_each_enable():
        nonlocal t
        polled(lambda s: s["registered"], "registered")
        m = w.control()
        airplane_mode_round(len(w.log()))
        time.sleep(0.3)
        expect(not modes_asked(0), w.log())
        mark, n = len(w.lines), len(w.log())
        t = w.restart_tel(board_sku())
        until(lambda: modes_asked(n), lambda a: a == [MODES], "the board's modes asked")
        until(lambda: modes_said(mark), lambda s: len(s) == 2, "the modes said")
        expect(modes_said(mark) == ["phone-telephonyd: the modem's modes from the board: 3G 4G, 4G preferred",
                                    SAID + " (were 2G 3G 4G)"], modes_said(mark))
        expect(tuple(int(x) for x in m.Modes()) == (MODE_3G | MODE_4G, MODE_4G), m.Modes())

        def modem_anew(n):
            m.RemoveModem()
            time.sleep(0.2)
            m.AddModem()
        for what, again in (("after airplane mode", airplane_mode_round), ("of the modem made anew", modem_anew)):
            mark, n = len(w.lines), len(w.log())
            again(n)
            until(lambda: modes_asked(n), lambda a: a == [MODES], "the modes asked " + what)
            log = since(n)
            expect(log.index("Enable True") < log.index(MODES), log)
            polled(lambda s: s["registered"], "registered")
            until(lambda: modes_said(mark), lambda s: s, "the modes said " + what)
            time.sleep(0.3)
            expect(modes_asked(n) == [MODES] and modes_said(mark) == [SAID + " (as they were)"], (what, since(n), modes_said(mark)))

    # An emergency number dialled in airplane mode turns the radio on: the
    # modes wait for the call to end (a new mode can take the modem off its
    # cell). ModemManager places an emergency call as any other, with no
    # modes of its own for it.
    @case
    def modes_wait_for_an_emergency_call():
        polled(lambda s: s["registered"], "registered")
        n = len(w.log())
        t.ok("radio.set", on=False)
        until(lambda: since(n), lambda log: "SetPowerState 2" in log, "low power")
        sos = t.ok("dial", number="112")["call_id"]
        try:
            t.call(sos, "alerting")
            time.sleep(0.3)
            expect("Enable True" in since(n) and not modes_asked(n), since(n))
        finally:
            t.ok("hangup", call_id=sos)
        t.call(sos, "ended")
        until(lambda: modes_asked(n), lambda a: a == [MODES], "the modes asked after the call")
        log = since(n)
        expect(log.index("CreateCall 112") < log.index(MODES), log)
        t.ok("radio.set", on=True)
        polled(lambda s: s["registered"] and s["radio"], "registered")

    # telephonyd restarted with a call up: the modes wait for the calls
    # ModemManager has, read after the modem, to end.
    @case
    def modes_wait_for_a_call_up_at_a_restart():
        nonlocal t
        polled(lambda s: s["registered"], "registered")
        m = w.control()
        path = str(m.Ring("13900005555"))
        c = t.call(None, "incoming")
        t.ok("answer", call_id=c["id"])
        t.call(c["id"], "active")
        n = len(w.log())
        t = w.restart_tel(board_sku())
        until(lambda: t.ok("calls"), lambda cs: [x["state"] for x in cs] == ["active"], "the call read")
        time.sleep(0.3)
        expect(not modes_asked(n), since(n))
        m.Remote(path, "hangup")
        t.call(None, "ended")
        until(lambda: modes_asked(n), lambda a: a == [MODES], "the modes asked after the call")

    # ModemManager refusing them (a modem without those modes): the journal
    # says so, the modem keeps its own and service goes on, nothing asked
    # again before the next enable. Last of these: telephonyd without
    # them again.
    @case
    def modes_refused():
        nonlocal t
        polled(lambda s: s["registered"], "registered")
        m = w.control()
        mark, n = len(w.lines), len(w.log())
        m.RefuseAs("SetCurrentModes", "Core.Unsupported", "The given combination of allowed and preferred modes is not supported")
        try:
            airplane_mode_round(n)
            until(lambda: modes_asked(n), lambda a: a == [MODES], "the modes asked")
            refused = "phone-telephonyd: cannot set the modem's modes to 3G 4G, 4G preferred: The given combination of allowed " \
                      "and preferred modes is not supported; it keeps 3G 4G, 4G preferred"
            until(lambda: modes_said(mark), lambda s: s == [refused], "the refusal said")
            polled(lambda s: s["registered"] and s["data_state"] == "connected", "service going on")
            time.sleep(0.3)
            expect(modes_asked(n) == [MODES], since(n))
        finally:
            t = w.restart_tel()
        polled(lambda s: s["registered"], "registered")

    @case
    def errors():
        expect(not t.rpc("answer", call_id="c999").get("ok"), "answer unknown")
        expect(not t.rpc("dial", number="12").get("ok"), "invalid number")
        expect(not t.rpc("sms.send", to="10010", text="").get("ok"), "empty SMS")
        r = t.rpc("sim.ring", number="10010")
        expect(not r.get("ok") and "not available" in r.get("err", ""), r)
        r = t.rpc("sim.ussd", text="notice", request=False)
        expect(not r.get("ok") and "not available" in r.get("err", ""), r)

    # Last: every status of the cases above kept what the Shell relies on
    # whatever the backend (docs/24-sku-framework.md §8.8).
    @case
    def backend_contract():
        expect(not w.broken, "; ".join(w.broken))

    passed, failed = 0, []
    try:
        for fn in cases:
            try:
                fn()
                passed += 1
                print("ok   " + fn.__name__, flush=True)
            except Exception as e:
                failed.append(fn.__name__)
                print("FAIL %s: %s" % (fn.__name__, e), flush=True)
        expect(w.tel_proc.poll() is None, "telephonyd still running")
    finally:
        w.close()
    print("MM-SELFTEST: %s %d/%d" % ("PASS" if not failed else "FAIL", passed, len(cases)))
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
