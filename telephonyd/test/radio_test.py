#!/usr/bin/env python3
"""telephonyd's android-radio backend against fake_radio.py on the HAL
host's radio relay socket.

    radio_test.py PHONE_TELEPHONYD

Starts the fake (the relay with a vendor's radio HAL behind it) and
phone-telephonyd --modem android-radio, then drives telephonyd over its
socket the way the Shell does while the fake plays the radio and the
network. Prints RADIO-SELFTEST: PASS n/n (exit 0) or the failed cases.
"""

import json
import os
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time

from fake_radio import (ACTIVE, ALERTING, BUSY, MODEM, MODEM_ERR, NO_NETWORK_FOUND, NOT_REG, NOT_REG_EM, OFF, ON,
                        RADIO_LINK_FAILURE, REG_HOME, REG_ROAMING, SERVICES, SOLICITED, SOLICITED_ACK_EXP, VOICE,
                        FakeRadio)

HOME = ("Kario Mobile", "Kario", "46000")
NOT_YET = "the android-radio backend does not do that yet"
HAL_DOWN = "the modem's radio HAL is not up"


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


class World:
    def __init__(self, telephonyd):
        self.tmp = tempfile.mkdtemp(prefix="radio-test-")
        # Where telephonyd looks for the relay without --radio-socket:
        # --run-dir's hal-radio.sock.
        self.radio = FakeRadio(os.path.join(self.tmp, "hal-radio.sock"))
        self.sock = os.path.join(self.tmp, "telephonyd.sock")
        self.lines, self.broken = [], []
        self.tel_proc = subprocess.Popen([telephonyd, "--run-dir", self.tmp, "--modem", "android-radio", "--socket", self.sock,
                                          "--emergency-file", os.path.join(self.tmp, "emergency-numbers")],
                                         stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        for stream, to in ((self.tel_proc.stdout, sys.stdout), (self.tel_proc.stderr, sys.stderr)):
            threading.Thread(target=self.read_output, args=(stream, to), daemon=True).start()
        self.tel = Telephonyd(self.sock)

    # telephonyd's output, passed on and kept; what it says the backend
    # breaks of the Modem contract (contract_problems) is kept for the
    # last case.
    def read_output(self, stream, to):
        for line in stream:
            to.write(line)
            self.lines.append(line.strip())
            if "breaks the Modem contract" in line:
                self.broken.append(line.strip())

    # The output comes through these threads, possibly after the events on
    # the socket: wait for words with until.
    def said(self, words):
        return any(words in line for line in list(self.lines))

    def close(self):
        if self.tel_proc.poll() is None:
            self.tel_proc.terminate()
            self.tel_proc.wait(5)
        self.radio.close()
        shutil.rmtree(self.tmp, ignore_errors=True)


def expect(cond, what):
    if not cond:
        raise AssertionError(what)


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
    w = World(sys.argv[1])
    t, radio = w.tel, w.radio
    cases = []

    def case(fn):
        cases.append(fn)
        return fn

    def registered(pred=lambda s: True, what="registered"):
        return until(lambda: t.ok("status"), lambda s: s["registered"] and pred(s), what)

    def ended(call_id, reason):
        c = t.call(call_id, "ended")
        expect(c["reason"] == reason, c)
        return c

    def dial(number):
        return t.ok("dial", number=number)["call_id"]

    def refused(method, err, **params):
        r = t.rpc(method, **params)
        expect(not r.get("ok") and r.get("err") == err, r)

    def modem_calls(n):
        return until(lambda: list(radio.calls), lambda calls: len(calls) == n, "%d call(s) on the modem" % n)

    # The relay greets telephonyd as it connects (rilConnected, the radio's
    # state): telephonyd powers the radio up and reads the registration,
    # the operator, the signal and the calls.
    @case
    def powers_up_and_registers():
        st = registered()
        expect(st["operator"] == "Kario Mobile" and st["rat"] == "4G" and st["signal"] == 4 and st["backend"] == "android-radio", st)
        expect(st["net_mcc"] == "460" and st["net_mnc"] == "00" and st["roaming"] == "" and st["radio"] and st["sim"] == "ready", st)
        expect(radio.power[:1] == [(True, False)] and radio.radio == ON, radio.power)
        for name in ("getVoiceRegistrationState", "getDataRegistrationState", "getOperator", "getSignalStrength", "getCurrentCalls"):
            expect(radio.requests(name), "no %s in %s" % (name, radio.log))
        until(lambda: w.said("the radio HAL through %s" % radio.path), bool, "the relay's socket in the journal")

    @case
    def signal_follows_the_modem():
        radio.set_signal(125)
        t.status(lambda s: s["signal"] == 1, "one bar")
        radio.set_signal(95)
        t.status(lambda s: s["signal"] == 4, "four bars")

    @case
    def roaming():
        radio.set_network(reg=REG_ROAMING, operator=("Vodafone.de", "Vodafone", "26202"))
        st = t.status(lambda s: s["roaming"] == "international" and s["operator"] == "Vodafone.de", "roaming")
        expect(st["registered"] and st["net_mcc"] == "262" and st["net_mnc"] == "02", st)
        radio.set_network(reg=REG_HOME, operator=HOME)
        t.status(lambda s: s["roaming"] == "" and s["operator"] == "Kario Mobile", "home")

    # Off the network a call is refused in the user's words; where the
    # modem says emergency calls only, those.
    @case
    def off_the_network():
        radio.set_network(reg=NOT_REG)
        st = t.status(lambda s: not s["registered"], "off the network")
        expect(st["signal"] == 0 and st["roaming"] == "" and st["operator"] == "", st)
        refused("dial", "not registered on the network", number="10086")
        radio.set_network(reg=NOT_REG_EM + 2)
        until(lambda: t.rpc("dial", number="10086"), lambda r: r.get("err") == "emergency calls only", "emergency calls only")
        radio.set_network(reg=REG_HOME)
        registered()

    @case
    def outgoing_call():
        cid = dial("10086")
        c = t.call(cid, "dialing")
        expect(c["dir"] == "out" and c["number"] == "10086" and not c["emergency"], c)
        modem_calls(1)
        expect(radio.dialled[-1][:2] == ("10086", "dial"), radio.dialled)
        radio.progress(ALERTING)
        t.call(cid, "alerting")
        radio.progress(ACTIVE)
        expect(t.call(cid, "active")["connected"] > 0, "connected")
        refused("dial", NOT_YET, number="10010")
        n = len(radio.requests("hangup"))
        t.ok("hangup", call_id=cid)
        ended(cid, "hangup")
        expect(len(radio.requests("hangup")) == n + 1 and not radio.calls, radio.log[-5:])

    @case
    def busy():
        cid = dial("10086")
        modem_calls(1)
        radio.remote_end(BUSY)
        ended(cid, "busy")

    @case
    def incoming_answered_then_remote_hangs_up():
        radio.ring("13800138000")
        c = t.call(None, "incoming")
        expect(c["dir"] == "in" and c["number"] == "13800138000", c)
        t.ok("answer", call_id=c["id"])
        t.call(c["id"], "active")
        radio.remote_end()
        ended(c["id"], "remote")

    @case
    def incoming_rejected():
        radio.ring("13800138000")
        c = t.call(None, "incoming")
        t.ok("hangup", call_id=c["id"])
        ended(c["id"], "rejected")
        expect(radio.requests("rejectCall") and not radio.calls, radio.log[-5:])

    @case
    def incoming_missed():
        radio.ring("13800138000")
        c = t.call(None, "incoming")
        radio.remote_end()
        ended(c["id"], "missed")

    @case
    def network_lost_mid_call():
        cid = dial("10086")
        modem_calls(1)
        radio.progress(ACTIVE)
        t.call(cid, "active")
        radio.remote_end(RADIO_LINK_FAILURE)
        ended(cid, "dropped")

    # The modem's refusal of the dial: failed, put down to the modem, or to
    # the network when it says there is none.
    @case
    def dial_refused_by_the_modem():
        radio.refuse_dials(MODEM_ERR)
        try:
            c = ended(dial("10086"), "failed")
            expect(c.get("cause") == "modem" and "MODEM_ERR" in c.get("error", ""), c)
            radio.refuse_dials(NO_NETWORK_FOUND)
            c = ended(dial("10086"), "failed")
            expect(c.get("cause") == "no-network", c)
        finally:
            radio.refuse_dials(0)

    @case
    def hangup_before_the_modem_lists_the_call():
        cid = dial("10086")
        t.ok("hangup", call_id=cid)
        ended(cid, "hangup")
        modem_calls(0)

    # A dial right after a hang-up the modem has answered but not released
    # (the call still listed): taken at once, held back until the modem
    # lists that call no more, and dialled then, the modem giving it the
    # index it released; a third call is refused meanwhile.
    @case
    def dial_as_the_call_ends():
        radio.hold_hangups(True, reuse=True)
        try:
            cid = dial("10086")
            modem_calls(1)
            radio.progress(ACTIVE)
            t.call(cid, "active")
            index = radio.calls[0]["index"]
            n = len(radio.requests("hangup"))
            t.ok("hangup", call_id=cid)
            until(lambda: radio.requests("hangup"), lambda h: len(h) == n + 1, "the hang-up asked")
            second = dial("10010")
            refused("dial", NOT_YET, number="10011")
            radio.settle()
            expect(radio.dialled[-1][0] == "10086" and [c["number"] for c in radio.calls] == ["10086"], (radio.dialled, radio.calls))
            expect(sorted(c["id"] for c in t.ok("calls")) == sorted([cid, second]), t.ok("calls"))
            radio.release_hangups()
            ended(cid, "hangup")
            calls = modem_calls(1)
            expect(calls[0]["number"] == "10010" and calls[0]["index"] == index, calls)
            radio.progress(ACTIVE)
            t.call(second, "active")
            expect([c["id"] for c in t.ok("calls")] == [second], t.ok("calls"))
        finally:
            radio.hold_hangups(False)
        t.ok("hangup", call_id=second)
        ended(second, "hangup")

    # The emergency numbers where the phone is (China's, from the
    # network's country) go out through emergencyDial.
    @case
    def country_emergency_number():
        cid = dial("110")
        expect(t.call(cid, "dialing")["emergency"], "an emergency call")
        modem_calls(1)
        expect(radio.dialled[-1] == ("110", "emergencyDial", (0, [], 0, True, False)), radio.dialled[-1:])
        radio.progress(ACTIVE)
        t.call(cid, "active")
        t.ok("hangup", call_id=cid)
        ended(cid, "hangup")

    # Airplane mode: the radio off, calls refused; an emergency number
    # powers it up for the call, which waits for it, and keeps it on.
    @case
    def airplane_mode_and_an_emergency_call():
        t.ok("radio.set", on=False)
        t.status(lambda s: not s["radio"] and not s["registered"], "radio off")
        until(lambda: radio.radio, lambda r: r == OFF, "the modem's radio off")
        refused("dial", "the radio is off", number="10086")
        n = len(radio.power)
        cid = dial("112")
        c = t.call(cid, "dialing")
        expect(c["emergency"] and c.get("waiting") == "radio" and t.ok("status")["radio"], c)
        t.wait("call %s placed" % cid, lambda e: e.get("event") == "call" and e["call"]["id"] == cid and not e["call"].get("waiting"))
        refused("radio.set", "an emergency call is in progress", on=False)
        # telephonyd says the call is placed, then sends the dial: the fake
        # has it once it lists the call.
        modem_calls(1)
        expect(radio.power[n:n + 1] == [(True, True)] and radio.dialled[-1][:2] == ("112", "emergencyDial"),
               (radio.power, radio.dialled[-1:]))
        radio.progress(ACTIVE)
        t.call(cid, "active")
        t.ok("hangup", call_id=cid)
        ended(cid, "hangup")
        registered()

    def acknowledged():
        with radio.lock:
            return {s for s, n in radio.log if n == "responseAcknowledgement"}

    # A response or an indication whose type asks for it gets
    # responseAcknowledgement on its service, each of the six.
    @case
    def acknowledgements_the_modem_asks_for():
        expect(not acknowledged(), radio.log)
        radio.respond_as(SOLICITED_ACK_EXP)
        try:
            for name in ("networkStateChanged", "callStateChanged", "simSmsStorageFull", "simStatusChanged", "rilConnected"):
                radio.indicate(name, ack=True)
            radio.indicate("dataCallListChanged", lambda w: w.i32(0), ack=True)
            until(acknowledged, lambda got: got == set(SERVICES), "an acknowledgement on every service")
            until(lambda: len(radio.requests("responseAcknowledgement", "IRadioNetwork")), lambda n: n == 5,
                  "the network indication's and its four responses'")
        finally:
            radio.respond_as(SOLICITED)

    # The relay restarting: no modem, a ringing call missed; telephonyd
    # connects again after a second.
    @case
    def relay_restarts():
        radio.ring("13800138000")
        c = t.call(None, "incoming")
        n = radio.accepted
        # telephonyd says the call rings, then asks for the calls again:
        # closed before that request, the relay is lost to a failed send
        # (Broken pipe), not to its end.
        radio.settle()
        with radio.lock:
            radio.drop_client()
            radio.calls = []
        ended(c["id"], "missed")
        t.status(lambda s: not s["registered"], "no modem")
        registered()
        expect(radio.accepted == n + 1, radio.accepted)
        until(lambda: w.said("lost the relay (the relay closed the connection)"), bool, "the journal saying why")

    # A service dying: no modem until the relay says it is up again, on
    # the same connection.
    @case
    def a_service_dies():
        radio.ring("13800138000")
        c = t.call(None, "incoming")
        n = radio.accepted
        with radio.lock:
            radio.die(VOICE)
            radio.calls = []
        ended(c["id"], "missed")
        t.status(lambda s: not s["registered"], "no modem")
        refused("dial", HAL_DOWN, number="112")
        radio.revive()
        registered()
        expect(radio.accepted == n, radio.accepted)
        until(lambda: w.said("IRadioVoice died"), bool, "the journal saying which service died")

    # What cannot be the relay's message ends the connection; telephonyd
    # connects again.
    @case
    def what_is_not_a_message():
        n = radio.accepted
        radio.garbage(bytes([3, MODEM, 0, 0, 4, 0, 0, 0, 1]))
        until(lambda: radio.accepted, lambda a: a == n + 1, "connected again")
        registered()
        until(lambda: w.said("lost the relay (indication 4 of IRadioModem without its type)"), bool, "the journal saying why")

    @case
    def not_done_yet():
        refused("hold", NOT_YET, call_id="r1", on=True)

    @case
    def backend_contract():
        expect(not w.broken, "; ".join(w.broken))

    passed, failed = 0, []
    try:
        for fn in cases:
            try:
                # A case starts once the one before is over: nothing on its
                # way between telephonyd and the fake, and telephonyd's
                # events about it read and dropped.
                radio.settle()
                t.ok("status")
                del t.events[:]
                fn()
                passed += 1
                print("ok   " + fn.__name__, flush=True)
            except Exception as e:
                failed.append(fn.__name__)
                print("FAIL %s: %s" % (fn.__name__, e), flush=True)
        expect(w.tel_proc.poll() is None, "telephonyd still running")
    finally:
        w.close()
    print("RADIO-SELFTEST: %s %d/%d" % ("PASS" if not failed else "FAIL", passed, len(cases)))
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
