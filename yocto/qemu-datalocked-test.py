#!/usr/bin/env python3
"""Test qemu-datalocked.py without QEMU. A fake serial console stands in
for the guest: it logs root in, echoes each line typed as a terminal does,
answers the driver's commands from a simulated phone and prints journal
lines and an earlier command's late line between them. A QMP server stands
in for the emulator: its keys work the simulated data locked screen (in the
back boot, the Shell's screen) and its screen dumps note what was shown.
The test checks the console's tagging (a command's answer is its own
tagged lines only, never the echo, the journal or another command's), the
status polling (a key pressed again until the status file passes, a FAIL
naming it), and each boot's waits: the Shell's call volumes saved for the
locked boot, phone-hal-audio's socket and phone-audiod on it before 112 is
dialled, the far end made to ring long enough to restart phone-audiod
meanwhile and the ringback played again on its new run, the ringback
while it rang and the voice once answered, the call on the fake audio HAL
at the saved call volumes, Speaker, the mute, the volume keys (the call's
volume, not media's) and a keypad tone, no call tone left after it; the
emergency service calling back, rung at the saved ring volume and
answered, a second call declined beside it, the far end hanging up; 112
dialled in the boot where phone-datakeys failed (a refused call reported,
not dialled again) and its call back declined, and the Shell's screen lit
before its picture. A screen that gets them wrong (nothing given again to
a phone-audiod that restarted, the volume keys on media's volume, a mute
that does nothing, no ringback, no call ringing in shown) fails the checks
for them."""
import contextlib
import importlib.util
import io
import json
import os
import re
import socket
import tempfile
import threading
import time
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
WHY = "shell: not encrypted and not empty, listed as de"
FAILED_HOW = "exit-code, status 2"
HAL_SOCK = "/run/phone/hal-audio.sock"
CONNECTED = f"phone-audiod: phone-hal-audio on {HAL_SOCK}: connected"
LOCKED_LOG = "phone-telephonyd: state: /var/lib/phone/telephony/log: locked, its directory's key not in the kernel (Required key not available); not read"
AUDIOD_ARGS = "/usr/bin/phone-audiod --run-dir /run/phone --sink auto --hal-call /run/phone/hal-audio.sock"
# The call volumes and the ring volume the Shell saved, as the shell boot
# must leave them for the locked boot's screen.
SAVED = {"earpiece": 0.3, "speaker": 0.5}
SAVED_RING = 0.6
# The screen subscribes to a phone-audiod that came up this long after it.
REPLAY = 0.5
PROMPT = "root@qemuarm64:~# "
# The line Guest.run types: { <command>; } 2>&1 | sed "s/^/@@$((<n>)): /"; printf '@@%s\n' <n>-end
RUN = re.compile(r"^\{ (.*); \} 2>&1 \| sed \"s/\^/@@\$\(\((\d+)\)\): /\"; printf '@@%s\\n' (\d+)-end$")
RESULT = re.compile(r"^PHONE-DATALOCKED: (.+?): (PASS|FAIL|INFO) \((.*)\)$", re.M)


def driver():
    """qemu-datalocked.py loaded afresh, its waits cut for the fakes."""
    spec = importlib.util.spec_from_file_location("qemu_datalocked", os.path.join(HERE, "qemu-datalocked.py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    mod.BOOT, mod.HAL_WAIT, mod.HAL_FOLLOW, mod.TONE_WAIT = 60, 20, 5, 3
    mod.SETUP_MS, mod.RING_MS, mod.RING_FAILED_MS = 300, 10000, 1500
    mod.rescue.SETTLE = 0.1
    return mod


def route(port=None, muted=False, volume=None):
    """The fake audio HAL's line for its route: no call, or the call on
    port; its microphone muted or not, its voice volume (None: unset)."""
    vol = "unset" if volume is None else f"{volume:.2f}"
    if port is None:
        return f"phone-hal-fake-audio: route: module normal, telephony normal, no patch, 0 configs, mic unmuted, voice volume {vol}"
    return (f"phone-hal-fake-audio: route: module in call, telephony in call, Telephony Rx -> {port}, "
            f"Built-In Mic -> Telephony Tx, 4 configs, mic {'muted' if muted else 'unmuted'}, voice volume {vol}")


class Phone:
    """The guest as the driver reaches it: the data locked screen worked by
    QMP's keys, its status file and journal; telephonyd's simulated call,
    dialing setup seconds, then ringing out ring seconds (sim.slow sets
    both for the next dial); phone-audiod, its run, the call's tones it
    plays, the call volumes it was given and media's volume, restarted by
    systemctl; phone-hal-audio (its socket there hal_after seconds after
    the start; None: never) with the fake audio HAL behind it; in the back
    boot the Shell's screen, dark at the start. refuse: telephonyd refuses
    every dial. saved: the call volumes the Shell saved, which the screen
    starts from and gives phone-audiod; ring_volume, the ring volume it
    saved (None: the default). Calls ringing in (sim.ring) are shown, rung
    with phone-audiod's ringtone and answered or declined by the keys, one
    beside the screen's call declined; sim.hangup ends one from its far
    end. A screen that gets it wrong: replay False, nothing given again to
    a phone-audiod that restarted; media_keys, the volume keys set media's
    volume; mute False, Mute does nothing; ringback False, no ringback;
    callback False, no call ringing in shown (the screen before
    callback.go)."""

    ACTS = ["reboot", "poweroff", "sos"]

    def __init__(self, mode, hal_after=0.0, refuse=False, saved=None, replay=True, media_keys=False, mute=True, ringback=True, ring_volume=None,
                 callback=True):
        self.mode, self.hal_after, self.refuse = mode, hal_after, refuse
        self.replay, self.media_keys, self.mutes, self.rings = replay, media_keys, mute, ringback
        self.ring_volume, self.callback = ring_volume or 0.9, callback
        # telephonyd's calls ringing in by id (the emergency call is c1),
        # the one the screen shows, the page and focus it rang over;
        # phone-audiod's ring volume.
        self.tel, self.next_id, self.back, self.over, self.ring_given = {}, 1, None, None, 0.9
        self.t0 = time.monotonic()
        self.mu = threading.RLock()
        self.on, self.page, self.focus, self.note, self.call = False, "locked", 0, "", None
        self.numbers = ["112", "911", "110", "120", "119", "122"] if mode == "locked" else ["112", "911"]
        # Each key as (qcode, page, phone-hal-audio there), each dial as
        # (number, phone-hal-audio there), each dump as (file, what showed).
        self.keys, self.dials, self.dumps = [], [], []
        self.unknown, self.typed = [], []
        # drop: keys lost before the screen; torn: the status file half written.
        self.shell_on, self.drop, self.torn = False, 0, False
        # telephonyd's simulated modem and each sim.slow asked of it.
        self.setup, self.ring, self.slow = 0.3, 0.7, []
        # The screen's call volumes by output; phone-audiod's run, when it
        # last restarted, when the screen comes back to it and the streams
        # the run before had; the call volumes it has, media's volume there.
        self.vols = dict(saved or {})
        self.run, self.restarted, self.back_at, self.lost = "r1", None, None, []
        self.given, self.media = dict(self.vols), 0.7
        # The fake audio HAL's voice volume, kept from call to call; the
        # screen's journal as (time, line); the command run last; the
        # shell boot's swap.
        self.voice_volume, self.said, self.last, self.swapped = None, [], "", ""

    def now(self):
        return time.monotonic() - self.t0

    def hal(self):
        return self.hal_after is not None and self.now() >= self.hal_after

    def log(self, line):
        self.said.append((self.now(), line))

    def state(self):
        age = self.now() - self.call["at"]
        return "dialing" if age < self.call["setup"] else "alerting" if age < self.call["setup"] + self.call["ring"] else "active"

    def in_call(self):
        return self.call is not None and self.state() == "active"

    def rows(self):
        return ["hangup", "speaker"] + (["mute"] if self.in_call() else [])

    def focused(self):
        if self.page == "sos":
            return self.numbers[self.focus]
        if self.page == "ring":
            return ["answer", "decline"][self.focus]
        if self.page == "call":
            return self.rows()[min(self.focus, len(self.rows()) - 1)]
        return self.ACTS[self.focus] if self.focus >= 0 else ""

    def status(self):
        st = {"look": "datalocked", "screen": "on" if self.on else "off", "panel": "on" if self.on else "off",
              "why": FAILED_HOW if self.mode == "failed" else WHY, "failed": self.mode == "failed", "focus": self.focused(),
              "leaving": "", "page": self.page, "tel": True, "numbers": self.numbers, "note": self.note,
              "country": "CN" if self.mode == "locked" else "", "sound": "ring"}
        if self.call:
            s = self.state()
            st["call"] = {"id": "c1", "number": self.call["number"], "dir": "out", "state": s, "ending": False, "answering": False,
                          "ringing": False, "muted": self.call["muted"], "speaker": self.call["speaker"],
                          "ringback": s == "alerting" and self.rings, "voice": s == "active"}
        elif self.back:
            s = self.back["state"]
            st["call"] = {"id": self.back["id"], "number": self.back["number"], "dir": "in", "state": s, "ending": False, "answering": False,
                          "ringing": s == "incoming", "muted": False, "speaker": False, "ringback": False, "voice": s == "active"}
        text = json.dumps(st)
        return text[:len(text) // 2] if self.torn else text

    def key(self, name):
        with self.mu:
            self.keys.append((name, self.page, self.hal()))
            if self.mode == "back":
                self.shell_on = True
                return
            if self.drop:
                self.drop -= 1
                return
            if not self.on:
                self.on = True
                return
            self.note = ""
            step = {"down": 1, "up": -1}.get(name, 0)
            if self.back:
                c = self.back
                if self.page == "ring" and name in ("f5", "ret"):
                    self.log(f"incoming call {c['id']}: answering")
                    self.log(f"incoming call {c['id']}: active")
                    c["state"], self.page, self.focus = "active", "call", 0
                elif self.page == "ring" and name in ("f4", "esc"):
                    self.log(f"incoming call {c['id']}: declining")
                    self.end_back("rejected", "Declined")
                elif self.page == "call" and name == "f4":
                    self.log(f"incoming call {c['id']}: hanging up")
                    self.end_back("hangup", "Call ended")
                return
            if self.page == "sos":
                if step:
                    self.focus = max(0, min(len(self.numbers) - 1, self.focus + step))
                elif name in ("ret", "f5"):
                    self.dial(self.numbers[self.focus])
                elif name in ("esc", "f4"):
                    self.page, self.focus = "locked", 2
            elif self.page == "call":
                rows = self.rows()
                row = rows[min(self.focus, len(rows) - 1)]
                if step:
                    self.focus = max(0, min(len(rows) - 1, self.focus + step))
                elif name == "f4" or name == "ret" and row == "hangup":
                    self.hang_up()
                elif name == "ret" and row == "speaker":
                    self.call["speaker"] = not self.call["speaker"]
                elif name == "ret" and row == "mute" and self.mutes:
                    self.call["muted"] = not self.call["muted"]
                    self.log(f"emergency call c1: mute {'on' if self.call['muted'] else 'off'}")
                elif name in ("f9", "f8"):
                    self.volume_key(name == "f9")
                elif len(name) == 1 and name.isdigit() and self.in_call():
                    self.call["dtmf"] += name
            elif name == "f5" or name == "ret" and self.focus == 2:
                self.page, self.focus = "sos", 0
            elif step:
                self.focus = max(-1, min(2, self.focus + step))

    def dial(self, number):
        self.dials.append((number, self.hal()))
        if self.refuse:
            self.note = "Emergency call failed: The modem did not place the call"
            return
        self.log(f"emergency call {number} from the data locked screen")
        self.log(f"emergency call {number}: call c1")
        self.call = {"number": number, "at": self.now(), "setup": self.setup, "ring": self.ring, "speaker": False, "muted": False, "dtmf": ""}
        self.page, self.focus = "call", 0

    def transitions(self):
        """The screen's journal lines for the call's states so far."""
        c = self.call
        rang, answered = c["at"] + c["setup"], c["at"] + c["setup"] + c["ring"]
        lines = [(rang, "emergency call c1: alerting")] + ([(rang, "ringback tone: on")] if self.rings else [])
        lines += [(answered, "emergency call c1: active")] + ([(answered, "ringback tone: off")] if self.rings else [])
        lines += [(answered, "voice tone: on")]
        return [(t, l) for t, l in lines if t <= self.now()]

    def hang_up(self):
        self.said += self.transitions()
        self.log("emergency call c1: hanging up")
        if self.state() == "active":
            self.log("voice tone: off")
        elif self.state() == "alerting" and self.rings:
            self.log("ringback tone: off")
        self.log("emergency call c1: ended hangup")
        self.page, self.focus = "sos", self.numbers.index(self.call["number"])
        self.call, self.note = None, "Call ended"

    def sim_ring(self, cmd):
        """A call ringing in: shown and rung, or declined beside the
        screen's call; telephonyd's answer, its id."""
        number = json.loads(re.search(r"sim\.ring '(\{.*\})'", cmd).group(1))["number"]
        self.next_id += 1
        c = self.tel[f"c{self.next_id}"] = {"id": f"c{self.next_id}", "number": number, "state": "incoming"}
        if self.callback and (self.call or self.back):
            self.log(f"incoming call {c['id']}: declined beside call {self.back['id'] if self.back else 'c1'}")
            c["state"], c["reason"] = "ended", "rejected"
        elif self.callback:
            self.log(f"incoming call {c['id']}")
            self.back, self.over, self.ring_given = c, (self.page, self.focus), self.ring_volume
            self.page, self.focus, self.on, self.note = "ring", 0, True, ""
        return [json.dumps({"call_id": c["id"]})]

    def sim_hangup(self, cmd):
        """The far end of the call with that number hangs up."""
        number = json.loads(re.search(r"sim\.hangup '(\{.*\})'", cmd).group(1))["number"]
        c = next((c for c in self.tel.values() if c["number"] == number and c["state"] != "ended"), None)
        if c is None:
            return ["no call with that number"]
        reason = "missed" if c["state"] == "incoming" else "remote"
        if c is self.back:
            self.end_back(reason, "Missed call" if reason == "missed" else "Call ended")
        else:
            c["state"], c["reason"] = "ended", reason
        return ["{}"]

    def end_back(self, reason, note):
        """The call that rang in is over: the page it rang over again."""
        c = self.back
        c["state"], c["reason"] = "ended", reason
        self.log(f"incoming call {c['id']}: ended {reason}")
        (self.page, self.focus), self.back, self.note = self.over, None, note

    def journal(self):
        lines = self.said + (self.transitions() if self.call else [])
        return ["phone-charger: " + l for _, l in sorted(lines, key=lambda x: x[0])]

    def volume_key(self, up):
        out = "speaker" if self.call["speaker"] else "earpiece"
        v = max(0.1, min(1.0, round(self.vols.get(out, 0.8) + (0.1 if up else -0.1), 1)))
        self.vols[out] = v
        if self.media_keys:
            self.media = round(self.media + (0.1 if up else -0.1), 1)
        else:
            self.given[out] = v
        self.note = f"Call volume {round(v * 100)}%" + (" · Phone speaker" if out == "speaker" else "")

    def tones(self):
        """The call's tones phone-audiod plays, as (name, stream ID): each
        started on the run up when it was first wanted, played again on a
        run that came up later once the screen came back to it."""
        c = self.call
        if not c:
            return []
        s, out = self.state(), []
        for n, name, since, wanted in ((1, "ringback", c["at"] + c["setup"], s == "alerting" and self.rings),
                                       (2, "voice", c["at"] + c["setup"] + c["ring"], s == "active")):
            if wanted and (self.restarted is None or since >= self.restarted or self.replay and self.now() >= self.restarted + REPLAY):
                out.append((name, f"a{n}.{self.run}"))
        return out

    def tick(self):
        """The screen back to a phone-audiod that restarted: the call
        volumes given again and the streams of the run before forgotten."""
        if self.back_at is not None and self.now() >= self.back_at:
            self.back_at = None
            if self.replay:
                self.given = dict(self.vols)
                for name, sid in self.lost:
                    self.log(f"{name} tone: stream {sid} went with its phone-audiod")

    def restart(self):
        self.tick()
        self.lost = self.tones()
        self.run = f"r{int(self.run[1:]) + 1}"
        self.restarted, self.given = self.now(), {}
        self.back_at = self.restarted + REPLAY
        return []

    def audiod(self):
        self.tick()
        streams = [{"id": sid, "app": "system", "name": name, "category": "call", "state": "playing", "pos_ms": 0, "len_ms": 0}
                   for name, sid in self.tones()]
        if self.back and self.back["state"] in ("incoming", "active"):
            name, category = ("ringtone", "ring") if self.back["state"] == "incoming" else ("voice", "call")
            streams.append({"id": f"a3.{self.run}", "app": "system", "name": name, "category": category, "state": "playing", "pos_ms": 0,
                            "len_ms": 0})
        outputs = {"outputs": [{"id": "earpiece", "kind": "earpiece", "key": "earpiece"}, {"id": "speaker", "kind": "speaker", "key": "speaker"}],
                   "modem_call": "earpiece", "volume": self.media, "call_volume": ["earpiece", "speaker", "wired"]}
        return json.dumps({"streams": streams, "route": "earpiece", "sink": "alsa", "frames": 1, "mono": False, "balance": 0,
                           "run": self.run, "volumes": {"call": 0.8, "media": 0.7, "notify": 0.6, "ring": self.ring_given}, "outputs": outputs})

    def sim_slow(self, cmd):
        p = json.loads(re.search(r"sim\.slow '(\{.*\})'", cmd).group(1))
        self.slow.append(p)
        self.setup, self.ring = p.get("setup_ms", 300) / 1000, p.get("answer_ms", 900) / 1000
        return ["{}"]

    def swap(self, cmd):
        self.swapped = cmd
        return ["shell", "shell.de", "settings.json"]

    def dumped(self, name):
        with self.mu:
            shown = ("on" if self.shell_on else "off") if self.mode == "back" else f"{self.page} {'on' if self.on else 'off'}"
            self.dumps.append((name, shown))

    def calls(self):
        out = [{"id": c["id"], "number": c["number"], "dir": "in", "state": c["state"], "muted": False} for c in self.tel.values()
               if c["state"] != "ended"]
        if not self.call:
            return json.dumps(out)
        c = {"id": "c1", "number": self.call["number"], "dir": "out", "state": self.state(), "emergency": True, "muted": self.call["muted"]}
        if self.call["dtmf"]:
            c["dtmf"] = self.call["dtmf"]
        return json.dumps([c] + out)

    def bridge_view(self):
        """phone-hal-audio's state: the call phone-audiod gave it from the
        moment it rings out, or once a call ringing in is answered, at the
        call volume that phone-audiod has for its output; None while its
        socket is not there."""
        self.tick()
        if not self.hal():
            return None
        c = self.call
        in_call = c is not None or self.back is not None and self.back["state"] == "active"
        out = "speaker" if c and c["speaker"] else "earpiece"
        v = {"name": "android.hardware.audio.core.IModule/default", "up": True, "arrivals": 1, "deaths": 0,
             "in_call": in_call, "output": out, "muted": bool(c and c["muted"])}
        if in_call and out in self.given:
            v["volume"] = self.voice_volume = self.given[out]
        v["error"] = ""
        return v

    def bridge(self):
        v = self.bridge_view()
        return json.dumps(v) if v else f"not connected: dial unix {HAL_SOCK}: connect: no such file or directory"

    def fake_route(self):
        v = self.bridge_view()
        if not v or not v["in_call"]:
            return route(volume=self.voice_volume)
        return route(v["output"].capitalize(), v["muted"], self.voice_volume)

    def answers(self):
        """What the guest's shell prints for a command, by a piece of it;
        the first that matches."""
        failed = self.mode == "failed"
        return [
            (f"test -S {HAL_SOCK}", lambda: ["socket", CONNECTED] if self.hal() else []),
            ("hal-audio.sock state", lambda: [self.bridge()]),
            ("audiod.sock state", lambda: [self.audiod()]),
            ("telephonyd.sock calls", lambda: [self.calls()]),
            ("telephonyd.sock sim.slow", lambda: self.sim_slow(self.last)),
            ("telephonyd.sock sim.ring", lambda: self.sim_ring(self.last)),
            ("telephonyd.sock sim.hangup", lambda: self.sim_hangup(self.last)),
            ("systemctl restart phone-audiod.service", self.restart),
            ("phone-audiod.service)/cmdline", [AUDIOD_ARGS + " "]),
            ("-u phone-hal-fake-audio.service", lambda: [self.fake_route()]),
            ("cat /run/phone/datalocked", lambda: [self.status()]),
            ("systemctl is-system-running", ["degraded" if failed else "running"]),
            ("cat /run/phone/datakeys/held/phone-display.service", [WHY]),
            ("phone-datakeys status", ["phone-datakeys: the de key 5d1c0e8a: absent",
                                       "phone-datakeys: the de key 5d1c0e8a: wrapped by the software backend",
                                       "phone-datakeys: the ce key 77ab01f2: absent"]),
            ("-p ExecMainStatus phone-datakeys.service", ["ActiveState=failed", "Result=exit-code", "ExecMainCode=1", "ExecMainStatus=2"]),
            ("test -d /run/phone/datakeys/held", ["none"]),
            ("ConditionResult phone-display.service", ["ActiveState=inactive", "ConditionResult=no"]),
            ("ConditionResult phone-datalocked.service", ["ActiveState=inactive", "ConditionResult=no"]),
            ("systemctl is-active phone-datalocked.service", ["active"] * 3),
            ("systemctl is-active phone-display.service", ["active"]),
            ("ls /run/phone/datakeys/held", []),
            ("PHONE-GUI-READY", ["PHONE-GUI-READY t9 virtio-gpu [gles2]"]),
            ("phone-shell: screen on", lambda: [f"phone-shell: screen {'on (key)' if self.shell_on else 'off (timeout)'}"]),
            ("mkdir -p /etc/systemd/system/phone-datakeys.service.d", ["[Service]", "ExecStart=",
                                                                      "ExecStart=/usr/bin/phone-datakeys start --crypt broken"]),
            ("rm -f /etc/systemd/system/phone-datakeys.service.d", []),
            ("mv shell shell.de", lambda: self.swap(self.last)),
            ("mv shell.de shell", ["shell"]),
            ("-u phone-datakeys.service -u phone-display.service", ["phone-datakeys.service: Failed with result 'exit-code'."]),
            ("-u phone-datalocked.service |", self.journal),
            ("-u phone-audiod.service |", lambda: [CONNECTED] if self.hal() else []),
            ("-u phone-telephonyd.service |", [LOCKED_LOG]),
        ]

    def sh(self, cmd):
        with self.mu:
            self.last = cmd
            for piece, out in self.answers():
                if piece in cmd:
                    return out() if callable(out) else out
            self.unknown.append(cmd)
            return []


class Console:
    """The guest's serial line: the FIFO the driver types into, the file
    QEMU writes the console to. quiet: pieces of commands never answered."""

    def __init__(self, path, fifo, phone, quiet=()):
        self.path, self.fifo, self.phone, self.quiet, self.logged_in = path, fifo, phone, quiet, False

    def write(self, text):
        with open(self.path, "ab") as f:
            f.write(text.encode())

    def serve(self):
        with open(self.fifo) as f:
            for line in f:
                self.typed(line.rstrip("\n"))

    def typed(self, line):
        self.write(line + "\r\n")
        if not self.logged_in:
            self.logged_in = line == "root"
            self.write(PROMPT if self.logged_in else "qemuarm64 login: ")
            return
        m = RUN.match(line)
        if m and any(q in m.group(1) for q in self.quiet):
            return
        if m:
            n = int(m.group(2))
            out = self.phone.sh(m.group(1))
            self.write(f"\x1b[0;32m[{self.phone.now():9.3f}] phone-charger[612]: @@{n}: data locked: not the command's\x1b[0m\r\n")
            if n > 1:
                self.write(f"@@{n - 1}: late\r\n")
            for o in out:
                self.write(f"\x1b[0m@@{n}: {o}\r\n")
            self.write(f"@@{n}-end\r\n{PROMPT}")
        elif line == "printf '@@%s\\n' ready":
            self.write("@@ready\r\n" + PROMPT)
        else:
            self.phone.typed.append(line)
            self.write(PROMPT)


def serve(path, phone):
    """QMP on path: keys pressed go to the phone, dumps are written and noted."""
    srv = socket.socket(socket.AF_UNIX)
    srv.bind(path)
    srv.listen(1)

    def run():
        while True:
            conn, _ = srv.accept()
            f = conn.makefile("rwb")
            f.write(b'{"QMP": {"version": {}}}\n')
            f.flush()
            for line in f:
                msg = json.loads(line)
                if msg["execute"] == "input-send-event":
                    for e in msg["arguments"]["events"]:
                        if e["data"]["down"]:
                            phone.key(e["data"]["key"]["data"])
                elif msg["execute"] == "screendump":
                    with open(msg["arguments"]["filename"], "wb") as out:
                        out.write(b"P6\n1 1\n255\n\0\0\0")
                    phone.dumped(os.path.basename(msg["arguments"]["filename"]))
                f.write(b'{"event": "X"}\n{"return": {}}\n')
                f.flush()
            conn.close()

    threading.Thread(target=run, daemon=True).start()


def verdicts(out):
    """Each check's verdicts in the driver's lines."""
    v = {}
    for name, verdict, _ in RESULT.findall(out):
        v.setdefault(name, []).append(verdict)
    return v


class Driver(unittest.TestCase):
    def setUp(self):
        self.mod = driver()

    def guest(self, phone, quiet=()):
        """The fake guest's console, its FIFO and QMP's socket, in a new
        directory."""
        d = tempfile.mkdtemp()
        con, fifo, qmp = (os.path.join(d, n) for n in ("console.log", "console.in", "qmp.sock"))
        open(con, "w").close()
        os.mkfifo(fifo)
        self.console = threading.Thread(target=Console(con, fifo, phone, quiet).serve, daemon=True)
        self.console.start()
        serve(qmp, phone)
        return d, con, fifo, qmp

    def boot(self, mode, phone):
        d, con, fifo, qmp = self.guest(phone)
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            rc = self.mod.main(["qemu-datalocked.py", con, fifo, qmp, str(os.getpid()), d, mode])
        # The driver's FIFO closed with it: the console has read the last
        # line typed (the reboot) once it ends.
        self.console.join(10)
        return rc, out.getvalue()

    def passed(self, out, *names):
        v = verdicts(out)
        for name in names:
            self.assertEqual(v.get(name), ["PASS"], f"{name}\n{out}")
        self.assertNotIn("FAIL", [x for vs in v.values() for x in vs], out)

    def verdict(self, out, verdict, *names):
        v = verdicts(out)
        for name in names:
            self.assertEqual(v.get(name), [verdict], f"{name}\n{out}")

    def test_a_command_s_answer_is_its_own_tagged_lines(self):
        phone = Phone("locked")
        _, con, fifo, _ = self.guest(phone, quiet=("sleep",))
        g = self.mod.Guest(con, fifo, os.getpid())
        self.assertTrue(g.login())
        self.assertEqual(g.run("systemctl is-active phone-datalocked.service phone-telephonyd.service phone-audiod.service"),
                         ["active"] * 3)
        self.assertEqual(g.run("ls /run/phone/datakeys/held 2>/dev/null"), [])
        self.assertEqual(g.run("sleep 600", 2), ["(no end within 2 s)"])
        # The next command's answer, past the one never answered.
        self.assertEqual(g.run("systemctl is-active phone-display.service"), ["active"])
        with open(con, "rb") as f:
            seen = f.read().decode()
        # What the answers had to be told from: the echo, the journal
        # between, an earlier command's late line, colours.
        for there in ('sed "s/^/@@$((4)): /"', "phone-charger[612]: @@4: data locked", "@@3: late", "\x1b[0m@@4: active"):
            self.assertIn(there, seen)
        self.assertEqual(phone.unknown, [])

    def test_status_polling(self):
        phone = Phone("locked")
        _, con, fifo, qmp = self.guest(phone)
        g = self.mod.Guest(con, fifo, os.getpid())
        self.assertTrue(g.login())
        self.assertEqual(g.status()["why"], WHY)
        q = self.mod.rescue.QMP(qmp)
        out = io.StringIO()
        # A key lost: pressed again 5 s later, until the status file passes.
        phone.drop = 1
        with contextlib.redirect_stdout(out):
            st = self.mod.press(g, q, "up", lambda s: s.get("screen") == "on", "a key did not light the screen")
        self.assertEqual(st["screen"], "on")
        self.assertEqual([k for k, _, _ in phone.keys], ["up", "up"])
        self.assertEqual(out.getvalue(), "")
        self.assertFalse(g.failed)
        # Never: a FAIL that names the key and what the status file said.
        with contextlib.redirect_stdout(out):
            st = self.mod.press(g, q, "f4", lambda s: s.get("page") == "call", "the end key did nothing", 5)
        self.assertIsNone(st)
        self.assertEqual([k for k, _, _ in phone.keys], ["up", "up", "f4"])
        self.assertIn('PHONE-DATALOCKED: key f4: FAIL (the end key did nothing: the status file says {"look": "datalocked"', out.getvalue())
        self.assertTrue(g.failed)
        # A status file half written is no status.
        phone.torn = True
        self.assertEqual(g.status(), {})

    def test_shell_boot_saves_the_call_volumes(self):
        phone = Phone("shell")
        rc, out = self.boot("shell", phone)
        self.assertEqual(rc, 0, out)
        self.passed(out, "shell-shell", "swap")
        # The plain shell/'s settings.json: the language and the Shell's
        # call and ring volumes, which the locked boot's screen reads.
        m = re.search(r"'(\{.*\})' > shell/settings\.json", phone.swapped)
        self.assertIsNotNone(m, phone.swapped)
        self.assertEqual(json.loads(m.group(1)), {"language": "en", "call_volumes": SAVED, "ring_volume": SAVED_RING})
        self.assertEqual(phone.unknown, [])
        self.assertEqual(phone.typed, ["systemctl reboot"])

    def test_locked_boot(self):
        # phone-hal-audio comes up a while after the screen, as on QEMU.
        phone = Phone("locked", hal_after=6, saved=SAVED, ring_volume=SAVED_RING)
        rc, out = self.boot("locked", phone)
        self.assertEqual(rc, 0, out)
        # 112 dialled once, after phone-hal-audio's socket came and
        # phone-audiod said it was connected to it, the far end ringing
        # long enough for phone-audiod's restart.
        self.assertEqual(phone.dials, [("112", True)], out)
        self.assertEqual(phone.slow, [{"dial_ms": 0, "setup_ms": 300, "answer_ms": 10000}])
        self.passed(out, "held", "shell-skipped", "units", "look", "telephonyd", "hal-audio", "slow", "shot-locked", "shot-sos", "focus",
                    "call-volume", "audiod-restart", "call", "shot-call", "ringback", "voice", "hal-call", "speaker", "restart-volume",
                    "mute", "unmute", "volume-up", "volume-down", "dtmf", "hangup", "hal-hangup", "tones-end", "call-back", "call-back-shown",
                    "ringtone", "shot-ring", "call-back-answered", "call-back-hal", "second-call", "call-back-ended", "call-back-hal-end",
                    "no-number", "swap-back")
        self.assertRegex(out, rf"hal-audio: PASS \({HAL_SOCK} there after [1-9]\d* s; {re.escape(CONNECTED)}\)")
        # Lit, the numbers, OK; on the call page down to Speaker and OK
        # once (a toggle), down to Mute and OK twice, volume up and down,
        # the keypad's 5, the end key; the call back answered with the
        # call key, once.
        self.assertEqual([(k, p) for k, p, _ in phone.keys],
                         [("up", "locked"), ("f5", "locked"), ("ret", "sos"), ("down", "call"), ("ret", "call"), ("down", "call"),
                          ("ret", "call"), ("ret", "call"), ("f9", "call"), ("f8", "call"), ("5", "call"), ("f4", "call"), ("f5", "ring")])
        # The call back: rung at the saved ring volume, answered (the
        # ringtone stopped, the voice), the second call declined beside
        # it, the numbers' page back once its far end hung up.
        self.assertIn("call-back: PASS (telephonyd's simulated network calls in from +441632960123: {'call_id': 'c2'})", out)
        self.assertIn("ringtone: PASS (phone-audiod's run 'r2': ringtone ring a3.r2 playing, ring volume 0.6; the Shell's 0.6)", out)
        self.assertIn("call-back-answered: PASS (telephonyd's call 'c2': active; phone-audiod's run 'r2': no ringtone, ring volume 0.6; "
                      "phone-audiod's run 'r2': voice a3.r2 playing)", out)
        self.assertIn("phone-charger: incoming call c3: declined beside call c2", out)
        self.assertRegex(out, r"second-call: PASS \(sim\.ring from \+441632960999: \{'call_id': 'c3'\}; .*telephonyd's call: \[\]; "
                              r"the status file: page 'call', call \{\"id\": \"c2\"")
        self.assertRegex(out, r"call-back-ended: PASS \(sim\.hangup: \{\}; the status file: \{.*\"page\": \"sos\".*\"note\": \"Call ended\".*\}; "
                              r"phone-audiod's run 'r2': no call tone\)")
        # While it rang: the saved earpiece volume on the HAL, and the
        # ringback again on phone-audiod's next run, once.
        self.assertIn(route("Earpiece", volume=0.3) + ")", out)
        self.assertIn("audiod-restart: PASS (phone-audiod's run 'r1': ringback a1.r1 playing; systemctl restart: done; "
                      "phone-audiod's run 'r2': ringback a1.r2 playing; the call 'alerting'; "
                      "phone-charger: ringback tone: stream a1.r1 went with its phone-audiod)", out)
        self.assertIn("ringback: PASS (the status file: ringback True while alerting, False once active; the screen's journal: "
                      "emergency call c1: alerting | ringback tone: on | emergency call c1: active | ringback tone: off)", out)
        self.assertIn(f"voice: PASS (phone-audiod's run 'r2': voice a2.r2 playing; the status file: voice True once active; {AUDIOD_ARGS})",
                      out)
        self.assertIn('hal-call: PASS (phone-hal-audio: {"name"', out)
        # Speaker at the saved speaker volume the restarted phone-audiod
        # was given; muted and unmuted; the volume keys a step each way.
        self.assertIn(route("Speaker", volume=0.5) + ")", out)
        self.assertIn(route("Speaker", muted=True, volume=0.5) + ")", out)
        self.assertIn("mute: PASS (telephonyd's call 'c1': muted True; the status file: muted True; ", out)
        self.assertIn("unmute: PASS (telephonyd's call 'c1': muted False; the status file: muted False; ", out)
        self.assertIn("volume-up: PASS (the screen: 'Call volume 60% · Phone speaker'; phone-hal-audio: ", out)
        self.assertIn(route("Speaker", volume=0.6) + "; media's volume on phone-audiod (0.7, 0.7), before the key (0.7, 0.7))", out)
        self.assertIn("volume-down: PASS (the screen: 'Call volume 50% · Phone speaker'; phone-hal-audio: ", out)
        self.assertIn("hal-hangup: PASS (phone-hal-audio: ", out)
        self.assertIn("tones-end: PASS (phone-audiod's run 'r2': no call tone)", out)
        self.assertIn("dtmf: PASS (telephonyd's call 'c1': tones '5')", out)
        self.assertIn(f"audiod: INFO ({CONNECTED})", out)
        self.assertEqual(phone.dumps, [("locked.ppm", "locked on"), ("sos.ppm", "sos on"), ("call.ppm", "call on"), ("ring.ppm", "ring on")])
        self.assertEqual(phone.unknown, [])
        self.assertEqual(phone.typed, ["systemctl reboot"])

    def test_no_bridge(self):
        # Never there: said, and the call is still dialled and hung up,
        # the call back answered.
        self.mod.HAL_WAIT, self.mod.HAL_FOLLOW = 2, 1
        phone = Phone("locked", hal_after=None, saved=SAVED, ring_volume=SAVED_RING)
        rc, out = self.boot("locked", phone)
        self.assertEqual(rc, 1, out)
        self.assertIn(f"hal-audio: FAIL ({HAL_SOCK} missing after ", out)
        self.assertIn("s; phone-audiod not connected to it)", out)
        self.verdict(out, "PASS", "call", "audiod-restart", "ringback", "voice", "dtmf", "hangup", "tones-end", "call-back-shown", "ringtone",
                     "call-back-answered", "second-call", "call-back-ended")
        self.verdict(out, "FAIL", "call-volume", "hal-call", "speaker", "restart-volume", "mute", "unmute", "volume-up", "volume-down",
                     "hal-hangup", "call-back-hal", "call-back-hal-end")
        self.assertIn(f"hal-call: FAIL (phone-hal-audio: not connected: dial unix {HAL_SOCK}", out)
        # The mute reached telephonyd, not the HAL; unmute not tried.
        self.assertIn("mute: FAIL (telephonyd's call 'c1': muted True; the status file: muted True; phone-hal-audio: not connected", out)
        self.assertIn("unmute: FAIL (telephonyd's call 'c1': muted None; the status file: muted None; not asked of telephonyd)", out)
        self.assertEqual(phone.dials, [("112", False)])

    def test_a_screen_that_gets_the_call_wrong(self):
        # Nothing given again to the phone-audiod that came up during the
        # ring, the volume keys on media's volume, a Mute that does
        # nothing: each fails its check, the rest still pass.
        self.mod.HAL_FOLLOW = 1
        phone = Phone("locked", saved=SAVED, ring_volume=SAVED_RING, replay=False, media_keys=True, mute=False)
        rc, out = self.boot("locked", phone)
        self.assertEqual(rc, 1, out)
        self.verdict(out, "PASS", "call-volume", "call", "ringback", "voice", "hal-call", "speaker", "dtmf", "hangup", "hal-hangup",
                     "tones-end")
        self.verdict(out, "FAIL", "audiod-restart", "restart-volume", "mute", "unmute", "volume-up", "volume-down")
        self.assertIn("audiod-restart: FAIL (phone-audiod's run 'r1': ringback a1.r1 playing; systemctl restart: done; "
                      "phone-audiod's run 'r2': no call tone; the call 'alerting'; the screen said nothing of the stream before)", out)
        # The speaker's call volume never given to the new phone-audiod.
        self.assertRegex(out, r'restart-volume: FAIL \(phone-hal-audio: \{[^}]*"output": "speaker", "muted": false, "error": ""\}')
        self.assertIn("key ret: FAIL (OK on Mute did not mute telephonyd's call: the answer says ", out)
        self.assertIn("media's volume on phone-audiod (0.8, 0.7), before the key (0.7, 0.7))", out)
        self.assertIn("media's volume on phone-audiod (0.7, 0.7), before the key (0.8, 0.7))", out)
        # Mute pressed once, unmute never.
        self.assertEqual([k for k, _, _ in phone.keys], ["up", "f5", "ret", "down", "ret", "down", "ret", "f9", "f8", "5", "f4", "f5"])

    def test_a_screen_without_call_backs(self):
        # The screen before callback.go: the call back rings in telephonyd
        # with nothing shown and nothing rung; nothing answers it, and the
        # call key is not pressed on the numbers' page (it would dial).
        self.mod.RING_WAIT = 2
        phone = Phone("locked", saved=SAVED, ring_volume=SAVED_RING, callback=False)
        rc, out = self.boot("locked", phone)
        self.assertEqual(rc, 1, out)
        self.verdict(out, "PASS", "call", "hangup", "tones-end", "call-back")
        self.verdict(out, "FAIL", "call-back-shown", "ringtone")
        self.assertIn("ringtone: FAIL (phone-audiod's run 'r2': no ringtone, ring volume 0.9; the Shell's 0.6)", out)
        v = verdicts(out)
        for name in ("shot-ring", "call-back-answered", "second-call", "call-back-ended", "no-number"):
            self.assertNotIn(name, v, out)
        self.assertEqual([k for k, _, _ in phone.keys][-1], "f4")
        self.assertEqual(phone.dials, [("112", True)])

    def test_failed_boot(self):
        phone = Phone("failed", hal_after=6)
        rc, out = self.boot("failed", phone)
        self.assertEqual(rc, 0, out)
        self.assertEqual(phone.dials, [("112", True)], out)
        self.assertEqual(phone.slow, [{"dial_ms": 0, "setup_ms": 300, "answer_ms": 1500}])
        self.passed(out, "keys-failed", "no-held", "shell-not-started", "units", "look", "telephonyd", "de-key", "hal-audio", "slow",
                    "shot-failed", "shot-sos", "focus", "call", "shot-call", "ringback", "voice", "hal-call", "hangup", "hal-hangup",
                    "tones-end", "call-back", "call-back-shown", "ringtone", "shot-ring", "call-back-declined", "restore")
        self.assertIn("de-key: PASS (phone-datakeys status: phone-datakeys: the de key 5d1c0e8a: absent | ", out)
        # No controls in this boot: lit, the numbers, OK, the end key; the
        # call back declined with the end key, rung at the Shell's default
        # ring volume (its settings locked).
        self.assertEqual([(k, p) for k, p, _ in phone.keys], [("up", "locked"), ("f5", "locked"), ("ret", "sos"), ("f4", "call"), ("f4", "ring")])
        self.assertIn("ringtone: PASS (phone-audiod's run 'r1': ringtone ring a3.r1 playing, ring volume 0.9; the Shell's 0.9)", out)
        self.assertRegex(out, r"call-back-declined: PASS \(the status file: \{.*\"note\": \"Declined\".*\}; the screen's journal: .*"
                              r"phone-charger: incoming call c2: ended rejected.*; phone-audiod's run 'r1': no ringtone, ring volume 0\.9\)")
        self.assertIn(f"telephonyd-journal: INFO ({LOCKED_LOG})", out)
        self.assertEqual(phone.dumps, [("failed.ppm", "locked on"), ("sos.ppm", "sos on"), ("call.ppm", "call on"), ("ring.ppm", "ring on")])
        self.assertEqual(phone.unknown, [])
        self.assertEqual(phone.typed, ["systemctl reboot"])

    def test_failed_boot_without_a_ringback(self):
        phone = Phone("failed", ringback=False)
        rc, out = self.boot("failed", phone)
        self.assertEqual(rc, 1, out)
        self.verdict(out, "FAIL", "ringback")
        self.verdict(out, "PASS", "call", "voice", "hal-call", "hangup", "tones-end")
        self.assertIn("ringback: FAIL (the status file: ringback False while alerting, False once active; the screen's journal: "
                      "emergency call c1: alerting | emergency call c1: active)", out)

    def test_failed_boot_s_refused_call_is_reported(self):
        # telephonyd cannot place it: a finding, not tried again.
        phone = Phone("failed", refuse=True)
        rc, out = self.boot("failed", phone)
        self.assertEqual(rc, 1, out)
        self.assertIn("call: FAIL (112 from the screen: states none; page 'sos', note 'Emergency call failed: The modem did not place the call')",
                      out)
        self.assertEqual(phone.dials, [("112", True)])
        v = verdicts(out)
        for name in ("ringback", "voice", "hal-call", "hangup", "hal-hangup", "tones-end"):
            self.assertNotIn(name, v, out)
        self.assertEqual(v.get("restore"), ["PASS"], out)
        self.assertEqual(phone.typed, ["systemctl reboot"])

    def test_back_boot_lights_the_shell(self):
        phone = Phone("back")
        rc, out = self.boot("back", phone)
        self.assertEqual(rc, 0, out)
        # The end key lit it before the picture, which shows it lit.
        self.assertEqual(phone.dumps, [("back.ppm", "on")], out)
        self.assertEqual([k for k, _, _ in phone.keys], ["f4"])
        self.passed(out, "back-shell", "back-screen", "shot-back", "break")
        self.assertIn("back-screen: PASS (PHONE-GUI-READY t9 virtio-gpu [gles2]; phone-shell: screen on (key))", out)
        self.assertEqual(phone.unknown, [])
        self.assertEqual(phone.typed, ["systemctl reboot"])


if __name__ == "__main__":
    unittest.main()
