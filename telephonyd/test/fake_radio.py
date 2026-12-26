#!/usr/bin/env python3
"""A vendor's radio HAL behind the HAL host's radio relay, faked for
telephonyd's android-radio backend (telephonyd/src/radio.hpp).

    fake_radio.py SOCKET

Listens on SOCKET (SOCK_SEQPACKET) as the relay does and plays the six
IRadio services of version 1 (Android 13): a network to register on and
calls to place, ring, connect and end. radio_test.py drives it in its own
process (FakeRadio); run alone it serves until killed, saying each request,
for a phone-telephonyd --modem android-radio --radio-socket SOCKET by hand.
Its Parcel codec and transaction codes are its own, written from the frozen
AIDL files (aidl_api/android.hardware.radio.*/1), not telephonyd's.
"""

import os
import socket
import struct
import sys
import threading
import time

SERVICES = ("IRadioModem", "IRadioNetwork", "IRadioVoice", "IRadioMessaging", "IRadioSim", "IRadioData")
MODEM, NETWORK, VOICE, MESSAGING, SIM, DATA = range(6)
# The relay's message kinds and header: kind, service, 0, code.
CALL, RESPONSE, INDICATION, UP, DOWN = 1, 2, 3, 4, 5
HEADER = struct.Struct("<BBHI")

# Each method's place in its interface, from 1: the requests telephonyd
# sends, the responses and indications this fake sends.
REQUESTS = {
    (MODEM, 13): "responseAcknowledgement", (MODEM, 16): "setRadioPower",
    (NETWORK, 7): "getDataRegistrationState", (NETWORK, 10): "getOperator", (NETWORK, 11): "getSignalStrength",
    (NETWORK, 14): "getVoiceRegistrationState", (NETWORK, 16): "responseAcknowledgement",
    (VOICE, 1): "acceptCall", (VOICE, 4): "dial", (VOICE, 5): "emergencyDial", (VOICE, 12): "getCurrentCalls",
    (VOICE, 13): "getLastCallFailCause", (VOICE, 18): "hangup", (VOICE, 22): "rejectCall",
    (VOICE, 23): "responseAcknowledgement",
    (MESSAGING, 10): "responseAcknowledgement", (SIM, 20): "responseAcknowledgement", (DATA, 7): "responseAcknowledgement",
}
RESPONSES = {
    "setRadioPower": (MODEM, 16),
    "getDataRegistrationState": (NETWORK, 8), "getOperator": (NETWORK, 11), "getSignalStrength": (NETWORK, 12),
    "getVoiceRegistrationState": (NETWORK, 15),
    "acceptCall": (VOICE, 1), "dial": (VOICE, 5), "emergencyDial": (VOICE, 6), "getCurrentCalls": (VOICE, 13),
    "getLastCallFailCause": (VOICE, 14), "hangup": (VOICE, 19), "rejectCall": (VOICE, 23),
    "getIccCardStatus": (SIM, 10),
}
INDICATIONS = {
    "modemReset": (MODEM, 2), "radioStateChanged": (MODEM, 4), "rilConnected": (MODEM, 5),
    "currentSignalStrength": (NETWORK, 6), "networkStateChanged": (NETWORK, 9), "voiceRadioTechChanged": (NETWORK, 14),
    "callRing": (VOICE, 1), "callStateChanged": (VOICE, 2),
    "simSmsStorageFull": (MESSAGING, 7), "simStatusChanged": (SIM, 6), "dataCallListChanged": (DATA, 1),
}

# RadioState, RegState, RadioTechnology, RadioResponseType,
# RadioIndicationType, Call.STATE_*, LastCallFailCause, RadioError.
OFF, UNAVAILABLE, ON = 0, 1, 10
NOT_REG, REG_HOME, REG_ROAMING, NOT_REG_EM = 0, 1, 5, 10
LTE = 14
SOLICITED, SOLICITED_ACK_EXP = 0, 2
UNSOLICITED, UNSOLICITED_ACK_EXP = 0, 1
ACTIVE, HOLDING, DIALING, ALERTING, INCOMING, WAITING = range(6)
NORMAL, BUSY, CALL_REJECTED, RADIO_OFF, RADIO_LINK_FAILURE = 16, 17, 21, 247, 254
INVALID_CALL_ID, MODEM_ERR, NO_NETWORK_FOUND = 47, 40, 63
NONE = 0x7FFFFFFF


class Malformed(Exception):
    pass


class Writer:
    def __init__(self):
        self.b = bytearray()

    def i32(self, v):
        self.b += struct.pack("<i", v)
        return self

    def boolean(self, v):
        return self.i32(1 if v else 0)

    def str(self, s):
        if s is None:
            return self.i32(-1)
        units = s.encode("utf-16-le")
        self.i32(len(units) // 2)
        self.b += units + b"\0\0"
        self.b += b"\0" * (-len(self.b) % 4)
        return self

    # Non-null: 1, the size from the size field to the end, the fields.
    def parcelable(self, fill):
        self.i32(1)
        at = len(self.b)
        self.i32(0)
        fill(self)
        struct.pack_into("<i", self.b, at, len(self.b) - at)
        return self

    def union(self, tag, fill):
        self.i32(1).i32(tag)
        fill(self)
        return self


class Reader:
    def __init__(self, b):
        self.b, self.p = bytes(b), 0

    def i32(self):
        if self.p + 4 > len(self.b):
            raise Malformed("cut short")
        v = struct.unpack_from("<i", self.b, self.p)[0]
        self.p += 4
        return v

    def boolean(self):
        v = self.i32()
        if v not in (0, 1):
            raise Malformed("boolean %d" % v)
        return v == 1

    def str(self):
        n = self.i32()
        if n == -1:
            return None
        end = self.p + 2 * n
        if n < 0 or end + 2 > len(self.b) or self.b[end:end + 2] != b"\0\0":
            raise Malformed("string")
        s = self.b[self.p:end].decode("utf-16-le")
        self.p = (end + 2 + 3) & ~3
        return s

    def parcelable(self):
        if self.i32() != 1:
            raise Malformed("null parcelable")
        start = self.p
        size = self.i32()
        if size < 4 or start + size > len(self.b):
            raise Malformed("parcelable size %d" % size)
        return start + size

    def done(self, end):
        if self.p > end:
            raise Malformed("past its parcelable")
        self.p = end

    def finished(self):
        if self.p != len(self.b):
            raise Malformed("%d bytes left" % (len(self.b) - self.p))


def message(kind, service, code, parcel=b""):
    return HEADER.pack(kind, service, 0, code) + bytes(parcel)


# Closed while a thread waits in recv or accept on it, a socket stays open
# under that call: shut down first, the peer sees the end and the call returns.
def hang_up(s):
    try:
        s.shutdown(socket.SHUT_RDWR)
    except OSError:
        pass
    s.close()


class FakeRadio:
    """The relay on path with the vendor's services behind it. Every
    request telephonyd sends is in log as (service, method), except the
    acknowledgements settle asks for; dialled has (number, method,
    emergency arguments) of each dial, power (on, forEmergencyCall) of each
    setRadioPower. Requests are handled under lock, and what the test
    changes is changed under it too."""

    def __init__(self, path, verbose=False):
        self.path, self.verbose = path, verbose
        self.lock = threading.RLock()
        self.acked = threading.Condition(self.lock)
        self.pings = self.pongs = 0
        self.conn = None
        self.accepted = 0
        self.log, self.dialled, self.power = [], [], []
        self.radio = OFF
        self.reg, self.rat = REG_HOME, LTE
        self.operator = ("Kario Mobile", "Kario", "46000")
        self.rsrp = 95
        self.calls = []
        self.next_index = 1
        self.reuse = False
        self.releasing = None
        self.cause = NORMAL
        self.dial_error = 0
        self.response_type = SOLICITED
        self.listener = socket.socket(socket.AF_UNIX, socket.SOCK_SEQPACKET)
        self.listener.bind(path)
        self.listener.listen(4)
        threading.Thread(target=self._accept, daemon=True).start()

    def close(self):
        with self.lock:
            hang_up(self.listener)
            self.drop_client()
        try:
            os.unlink(self.path)
        except FileNotFoundError:
            pass

    def _accept(self):
        while True:
            try:
                c, _ = self.listener.accept()
            except OSError:
                return
            with self.lock:
                self.drop_client()
                self.conn = c
                self.accepted += 1
                self.greet()
            threading.Thread(target=self._serve, args=(c,), daemon=True).start()

    def _serve(self, c):
        while True:
            try:
                m = c.recv(1 << 17)
            except OSError:
                m = b""
            with self.lock:
                if self.conn is not c:
                    return
                if not m:
                    self.conn = None
                    return
                self._request(m)

    def send(self, kind, service, code, parcel=b""):
        with self.lock:
            if self.conn:
                try:
                    self.conn.send(message(kind, service, code, parcel))
                except OSError:
                    pass

    # What telephonyd's connection gets first: every service up, and what
    # the vendor's RIL says once it has the callbacks.
    def greet(self, versions=(1, 1, 1, 1, 1, 1)):
        with self.lock:
            self.send(UP, MODEM, 0, b"".join(struct.pack("<i", v) for v in versions))
            self.indicate("rilConnected")
            self.indicate("radioStateChanged", lambda w: w.i32(self.radio))

    def indicate(self, name, fill=None, ack=False):
        service, code = INDICATIONS[name]
        w = Writer().i32(UNSOLICITED_ACK_EXP if ack else UNSOLICITED)
        if fill:
            fill(w)
        self.send(INDICATION, service, code, w.b)

    def respond(self, name, serial, error=0, fill=None, response_type=None):
        service, code = RESPONSES[name]
        kind = self.response_type if response_type is None else response_type
        w = Writer().parcelable(lambda p: p.i32(kind).i32(serial).i32(error))
        if fill:
            fill(w)
        self.send(RESPONSE, service, code, w.b)

    def _request(self, m):
        if len(m) < HEADER.size:
            self.log.append(("?", "a message of %d bytes" % len(m)))
            return
        kind, service, _, code = HEADER.unpack_from(m)
        name = REQUESTS.get((service, code), "code %d" % code)
        where = SERVICES[service] if service < len(SERVICES) else "service %d" % service
        if kind == CALL and service == SIM and name == "responseAcknowledgement" and self.pongs < self.pings:
            self.pongs += 1
            self.acked.notify_all()
            return
        self.log.append((where, name if kind == CALL else "kind %d" % kind))
        if self.verbose:
            print("fake_radio: %s.%s" % (where, name), flush=True)
        if kind != CALL or name == "responseAcknowledgement":
            return
        r = Reader(m[HEADER.size:])
        try:
            serial = r.i32()
            handler = getattr(self, "_" + name, None)
            if handler:
                handler(serial, r)
        except Malformed as e:
            self.log.append((where, "malformed %s: %s" % (name, e)))

    def _setRadioPower(self, serial, r):
        on, emergency, _preferred = r.boolean(), r.boolean(), r.boolean()
        r.finished()
        self.power.append((on, emergency))
        self.respond("setRadioPower", serial)
        state = ON if on else OFF
        if state == self.radio:
            return
        self.radio = state
        if not on and self.calls:
            self.calls, self.cause = [], RADIO_OFF
            self.indicate("callStateChanged")
        self.indicate("radioStateChanged", lambda w: w.i32(state))

    def _registration(self, name, serial, r):
        r.finished()
        on = self.radio == ON

        def result(p):
            p.i32(self.reg if on else NOT_REG).i32(self.rat if on else 0).i32(0)
            p.union(0, lambda u: u.boolean(False))
            p.str(self.operator[2] if on else "")
            p.union(0, lambda u: u.boolean(False))

        self.respond(name, serial, 0, lambda w: w.parcelable(result))

    def _getVoiceRegistrationState(self, serial, r):
        self._registration("getVoiceRegistrationState", serial, r)

    def _getDataRegistrationState(self, serial, r):
        self._registration("getDataRegistrationState", serial, r)

    def _getOperator(self, serial, r):
        r.finished()
        on = self.radio == ON

        def names(w):
            for s in self.operator:
                w.str(s if on else "")

        self.respond("getOperator", serial, 0, names)

    def _getSignalStrength(self, serial, r):
        r.finished()
        self.respond("getSignalStrength", serial, 0, self.signal)

    # SignalStrength: GSM, CDMA, EVDO, LTE (its RSRP), TD-SCDMA, WCDMA, NR.
    def signal(self, w):
        rsrp = self.rsrp if self.radio == ON else NONE

        def ints(*v):
            def fill(p):
                for x in v:
                    p.i32(x)
            return fill

        def nr(p):
            ints(*[NONE] * 7)(p)
            p.i32(-1)

        def parts(p):
            p.parcelable(ints(99, NONE, NONE))
            p.parcelable(ints(NONE, NONE))
            p.parcelable(ints(NONE, NONE, NONE))
            p.parcelable(ints(99, rsrp, NONE, NONE, NONE, NONE, NONE))
            p.parcelable(ints(NONE, NONE, NONE))
            p.parcelable(ints(99, 99, 255, 255))
            p.parcelable(nr)

        w.parcelable(parts)

    def _dial(self, serial, r, name="dial"):
        end = r.parcelable()
        number, _clir, uus = r.str(), r.i32(), r.i32()
        r.done(end)
        extra = None
        if name == "emergencyDial":
            categories, urns = r.i32(), [r.str() for _ in range(max(r.i32(), 0))]
            extra = (categories, urns, r.i32(), r.boolean(), r.boolean())
        r.finished()
        if uus not in (0, -1):
            raise Malformed("uusInfo %d" % uus)
        self.dialled.append((number, name, extra))
        error = self.dial_error
        self.respond(name, serial, error)
        if error:
            return
        self.calls.append({"state": DIALING, "index": self.new_index(), "mt": False, "number": number})
        self.indicate("callStateChanged")

    def new_index(self):
        if self.reuse:
            taken = {c["index"] for c in self.calls}
            return min(i for i in range(1, len(taken) + 2) if i not in taken)
        self.next_index += 1
        return self.next_index - 1

    def _emergencyDial(self, serial, r):
        self._dial(serial, r, "emergencyDial")

    def _acceptCall(self, serial, r):
        r.finished()
        ringing = [c for c in self.calls if c["state"] in (INCOMING, WAITING)]
        for c in ringing:
            c["state"] = ACTIVE
        self.respond("acceptCall", serial, 0 if ringing else INVALID_CALL_ID)
        self.indicate("callStateChanged")

    def _hangup(self, serial, r):
        index = r.i32()
        r.finished()
        kept = [c for c in self.calls if c["index"] != index]
        found = len(kept) != len(self.calls)
        if found and self.releasing is not None:
            self.releasing.append(index)
            self.respond("hangup", serial)
            return
        self.calls = kept
        if found:
            self.cause = NORMAL
        self.respond("hangup", serial, 0 if found else INVALID_CALL_ID)
        self.indicate("callStateChanged")

    def _rejectCall(self, serial, r):
        r.finished()
        self.calls = [c for c in self.calls if c["state"] not in (INCOMING, WAITING)]
        self.cause = CALL_REJECTED
        self.respond("rejectCall", serial)
        self.indicate("callStateChanged")

    def _getCurrentCalls(self, serial, r):
        r.finished()

        def calls(w):
            w.i32(len(self.calls))
            for c in self.calls:
                def call(p, c=c):
                    p.i32(c["state"]).i32(c["index"]).i32(129).boolean(False).boolean(c["mt"]).i32(0)
                    p.boolean(True).boolean(False).str(c["number"]).i32(0).str("").i32(2)
                    p.i32(-1).i32(1).str("")
                w.parcelable(call)

        self.respond("getCurrentCalls", serial, 0, calls)

    def _getLastCallFailCause(self, serial, r):
        r.finished()
        self.respond("getLastCallFailCause", serial, 0, lambda w: w.parcelable(lambda p: p.i32(self.cause).str("")))

    # The network and the other end, as the test plays them.
    def ring(self, number):
        with self.lock:
            self.calls.append({"state": INCOMING, "index": self.new_index(), "mt": True, "number": number})
            self.indicate("callRing", lambda w: w.boolean(True).parcelable(lambda p: p.boolean(False).i32(0).i32(0).i32(0)))
            self.indicate("callStateChanged")

    def progress(self, state):
        with self.lock:
            for c in self.calls:
                if not c["mt"]:
                    c["state"] = state
            self.indicate("callStateChanged")

    def remote_end(self, cause=NORMAL):
        with self.lock:
            self.calls, self.cause = [], cause
            self.indicate("callStateChanged")

    def set_network(self, reg=None, operator=None, rat=None):
        with self.lock:
            if reg is not None:
                self.reg = reg
            if operator is not None:
                self.operator = operator
            if rat is not None:
                self.rat = rat
            self.indicate("networkStateChanged")

    def set_signal(self, rsrp):
        with self.lock:
            self.rsrp = rsrp
            self.indicate("currentSignalStrength", self.signal)

    # The vendor's RIL from now on: every dial refused with this RadioError
    # (0: none), every response of this RadioResponseType.
    def refuse_dials(self, error):
        with self.lock:
            self.dial_error = error

    def respond_as(self, response_type):
        with self.lock:
            self.response_type = response_type

    # The vendor's RIL from now on: a hangup answered at once and its call
    # still listed until release_hangups, the network slow to release it;
    # with reuse, a new call takes the lowest index free (a modem may give
    # it the one of a call it has just released). Off, the calls held go.
    def hold_hangups(self, on, reuse=False):
        with self.lock:
            if not on:
                self.release_hangups()
            self.releasing = [] if on else None
            self.reuse = reuse

    def release_hangups(self):
        with self.lock:
            gone = self.releasing or []
            if not gone:
                return
            self.releasing = []
            self.calls = [c for c in self.calls if c["index"] not in gone]
            self.cause = NORMAL
            self.indicate("callStateChanged")

    # Returns once nothing is on its way between telephonyd and the fake.
    # Each round sends a response asking for responseAcknowledgement to
    # serial 0, which no request of telephonyd's has, so the acknowledgement
    # is all telephonyd does with it. telephonyd acknowledges it only after
    # it has read everything sent before it and sent whatever that called
    # for, and the fake handles all that first; the round that brings
    # nothing else is the last. Nothing else asks for an acknowledgement on
    # IRadioSim meanwhile.
    def settle(self, timeout=5):
        deadline = time.monotonic() + timeout
        with self.lock:
            while self.conn:
                seen = len(self.log)
                self.pings += 1
                self.respond("getIccCardStatus", 0, response_type=SOLICITED_ACK_EXP)
                if not self.acked.wait_for(lambda: self.pongs == self.pings, deadline - time.monotonic()):
                    self.pings = self.pongs
                    raise AssertionError("telephonyd did not settle within %ss (log: %s)" % (timeout, self.log[-5:]))
                if len(self.log) == seen:
                    return

    # The relay says a service died, or every one is up again.
    def die(self, service=VOICE):
        self.send(DOWN, service, 0)

    def revive(self):
        self.greet()

    # The relay restarting: telephonyd's connection closed.
    def drop_client(self):
        with self.lock:
            if self.conn:
                hang_up(self.conn)
                self.conn = None

    def garbage(self, raw):
        with self.lock:
            if self.conn:
                self.conn.send(raw)

    def requests(self, name=None, service=None):
        with self.lock:
            return [n for s, n in self.log if (name is None or n == name) and (service is None or s == service)]


def main():
    if len(sys.argv) != 2:
        print(__doc__.strip(), file=sys.stderr)
        return 2
    radio = FakeRadio(sys.argv[1], verbose=True)
    print("fake_radio: the relay on %s" % sys.argv[1], flush=True)
    try:
        threading.Event().wait()
    except KeyboardInterrupt:
        pass
    finally:
        radio.close()
    return 0


if __name__ == "__main__":
    sys.exit(main())
