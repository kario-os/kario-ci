#!/usr/bin/env python3
"""One boot of the data locked screen's QEMU test (qemu-datalocked.sh,
43-phone-partitions.md §11.6): logs in as root on the boot's console (the
development image's empty password) through the FIFO QEMU reads it from,
runs the checks there, and works the screen through QMP as a user would
(qemu-rescue.py's QMP: f5 the call key, f4 the end key, ret OK, down, f9
and f8 the volume keys) and dumps it (screendump, PPM).

    shell   the Shell runs, the screen does not; shell/ swapped for a plain
            directory holding settings.json (the language, the call
            volumes and the ring volume the Shell saves), the encrypted
            one kept beside it (shell.de); rebooted
    locked  phone-datakeys held the Shell back, saying why;
            phone-display.service skipped on its condition,
            phone-datalocked.service and phone-telephonyd active,
            /run/phone/datalocked's look; phone-hal-audio's socket there
            and phone-audiod connected to it; the screen dumped; 112
            dialled from it on telephonyd's simulated modem, whose far end
            rings RING_MS: the saved earpiece volume on the fake audio HAL
            (phone-hal-audio's state, the fake's route), phone-audiod
            restarted and the ringback played again on its new run; once
            answered, the ringback stopped (the status file, the screen's
            journal) and the far end's voice playing, the call on the HAL's
            earpiece, Speaker turned on (the HAL's speaker, at the saved
            speaker volume the new phone-audiod was given), muted and
            unmuted (telephonyd's call, the status file, the HAL's
            microphone), the volume keys stepping the call volume (the
            screen's word, the HAL's; media's as it was) and the keypad's
            5 sent (telephonyd's call has the tone), then hung up with the
            end key, the HAL left with no call and the call's tones
            stopped; the emergency service calling back (telephonyd's
            sim.ring): the call shown ringing, its number, phone-audiod's
            ringtone at the saved ring volume, the screen dumped; the call
            key answers it (telephonyd's call active, the call page, the
            ringtone stopped, the voice, the call on the HAL's earpiece);
            a second call ringing in meanwhile declined, the call kept;
            the far end hanging up (sim.hangup): the numbers' page saying
            the call ended, no tone, the HAL with no call, the caller's
            number nowhere in the screen's journal; shell/ swapped back;
            rebooted
    back    the Shell runs again, the screen does not; the Shell drawn
            and its screen lit, then dumped; a drop-in that makes
            phone-datakeys.service fail (--crypt broken: exit status 2);
            rebooted
    failed  phone-datakeys.service failed and left no held directory;
            phone-display.service not started (its drop-in's Requires=),
            phone-datalocked.service, phone-telephonyd and phone-audiod
            active, /run/phone/datalocked saying that phone-datakeys
            failed and how, connected to telephonyd; the de class's key
            not in the kernel (phone-datakeys status), so telephonyd's
            telephony/ locked; the screen dumped; 112 dialled from it,
            its ringback and voice, and hung up as in locked; the call
            back shown ringing as in locked (the Shell's default ring
            volume: its settings are locked) and declined with the end
            key (telephonyd's call ended rejected, the numbers' page saying
            so, the ringtone stopped); the drop-in removed; rebooted
    restored  the Shell runs, the screen does not, phone-datakeys left
            its held directory; powered off

Usage: qemu-datalocked.py <console-log> <console-in> <qmp-socket> <qemu-pid> <dir> <shell|locked|back|failed|restored>
Prints PHONE-DATALOCKED: <check>: PASS|FAIL|INFO (<what>) lines; exits 1
after a FAIL."""
import importlib
import json
import os
import re
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
rescue = importlib.import_module("qemu-rescue")

BOOT = 1200
ANSI = re.compile(rb"\x1b\[[0-9;?]*[A-Za-z]")
PROMPT = re.compile(rb"root@[^:\s]*:[^#\s]*# ")
WHY = "shell: not encrypted and not empty, listed as de"
# phone-datakeys made to fail: its own start with a crypt it refuses.
BROKEN = "/etc/systemd/system/phone-datakeys.service.d/zz-broken.conf"
BROKEN_LINES = ["[Service]", "ExecStart=", "ExecStart=/usr/bin/phone-datakeys start --crypt broken"]
FAILED_HOW = "exit-code, status 2"
# phone-datakeys status with the board's flag, the unit's own: the
# drop-in's broken one follows it in systemctl cat.
KEY_STATUS = ("c=$(systemctl cat phone-datakeys.service | grep -o -e '--crypt iv_[a-z0-9_]*' | head -n 1); "
              "/usr/bin/phone-datakeys status $c | grep -e ' key' -e crypt")
# phone-hal-audio, where phone-audiod hands a cellular call to the fake
# audio HAL (the emulator's board: call_route hal), and phone-audiod's
# line for each connection to it. On QEMU it came up after the screen's
# call had connected.
HAL_SOCK = "/run/phone/hal-audio.sock"
HAL_CONNECTED = f"phone-hal-audio on {HAL_SOCK}: connected"
HAL_WAIT = 300
HAL_FOLLOW = 30
FAKE_ROUTE = "journalctl -b --no-pager -o cat -u phone-hal-fake-audio.service | grep -F 'route: ' | tail -n 1"
PORTS = {"earpiece": "Telephony Rx -> Earpiece", "speaker": "Telephony Rx -> Speaker"}
TEL_SOCK = "/run/phone/telephonyd.sock"
AUDIOD_SOCK = "/run/phone/audiod.sock"
SERVICE_CALL = "/usr/bin/phone-shell --service-call"
SCREEN_JOURNAL = "journalctl -b --no-pager -o cat -u phone-datalocked.service"
# The call's tones the screen asks phone-audiod for (callctl.go), and how
# long they may take to follow the call.
TONES = ("ringback", "voice")
TONE_WAIT = 30
# phone-audiod's command line: with --hal-call and no card of its own
# (the emulator's board) the modem is simulated and tone:voice the far
# end it plays; elsewhere silence (programs/audiod's modemVoice).
AUDIOD_ARGS = "tr '\\0' ' ' < /proc/$(systemctl show -p MainPID --value phone-audiod.service)/cmdline; echo"
# The Shell's call volumes and ring volume, saved in the shell boot's
# plain shell/: the screen starts the volume keys from the call volumes
# and gives them to each phone-audiod that comes up (without them the
# category's default, 0.8), and rings a call ringing in at the ring
# volume (without it the Shell's default, phone-audiod's too).
CALL_VOLUMES = {"earpiece": 0.3, "speaker": 0.5}
RING_VOLUME = 0.6
DEFAULT_RING_VOLUME = 0.9
SETTINGS = json.dumps({"language": "en", "call_volumes": CALL_VOLUMES, "ring_volume": RING_VOLUME}, separators=(",", ":"))
VOLUME_NOTE = re.compile(r"Call volume (\d+)%")
# telephonyd's simulated modem (sim.slow): the dial answered at once and
# the call ringing out SETUP_MS later, the screen knowing its call by
# then; the far end answering RING_MS after that in the locked boot,
# which restarts phone-audiod meanwhile, RING_FAILED_MS in the failed one.
SETUP_MS = 1500
RING_MS = 45000
RING_FAILED_MS = 5000
CALL_WAIT = 120
# The emergency service calling back once its call is over (callback.go),
# on telephonyd's simulated network (sim.ring), which gives up on a call
# nobody answers after 30 s; SECOND rings in while that call is in
# progress.
CALLBACK = "+441632960123"
SECOND = "+441632960999"
RING_WAIT = 20
SHELL_READY = "journalctl -b --no-pager -o cat -u phone-display.service | grep -a PHONE-GUI-READY | tail -n 1"
SHELL_SCREEN = ("journalctl -b --no-pager -o cat -u phone-display.service | "
                "grep -e 'phone-shell: screen on' -e 'phone-shell: screen off' | tail -n 1")


class Guest:
    def __init__(self, log, fifo, pid):
        self.con = rescue.Console(log, pid)
        self.fifo = open(fifo, "w")
        self.n = 0
        self.failed = False

    def type(self, line):
        self.fifo.write(line + "\n")
        self.fifo.flush()

    def wait(self, test, secs):
        deadline = time.time() + secs
        while time.time() < deadline:
            for line in self.con.lines():
                got = test(ANSI.sub(b"", line).rstrip(b"\r").decode(errors="replace"))
                if got:
                    return got
            if not self.con.alive():
                return None
            time.sleep(0.2)
        return None

    def since(self, at):
        """The console's text from byte at on, a line not ended yet (a
        prompt) too."""
        try:
            with open(self.con.path, "rb") as f:
                f.seek(at)
                return ANSI.sub(b"", f.read())
        except FileNotFoundError:
            return b""

    def login(self):
        """Logged in: root typed until a root shell's prompt shows, then a
        command answers. Nothing else is typed before the prompt: getty
        drops what came before it ran, and a line typed at "login:" is
        taken for a name, whose password the next root would then be."""
        deadline = time.time() + BOOT
        while time.time() < deadline and self.con.alive():
            at = os.path.getsize(self.con.path) if os.path.exists(self.con.path) else 0
            self.type("root")
            end = time.time() + 10
            while time.time() < end and not PROMPT.search(self.since(at)):
                time.sleep(0.5)
            if PROMPT.search(self.since(at)):
                self.type("printf '@@%s\\n' ready")
                if self.wait(lambda l: l == "@@ready", 20):
                    return True
        return False

    def run(self, cmd, secs=120):
        """cmd's output lines (stdout and stderr), each tagged so that the
        console's echo of the line typed and the journal's lines between
        them are told apart."""
        self.n += 1
        n = self.n
        self.type(f"{{ {cmd}; }} 2>&1 | sed \"s/^/@@$(({n})): /\"; printf '@@%s\\n' {n}-end")
        out = []

        def line(l):
            if l == f"@@{n}-end":
                return True
            if l.startswith(f"@@{n}: "):
                out.append(l[len(f"@@{n}: "):])
            return False

        if not self.wait(line, secs):
            out.append(f"(no end within {secs} s)")
        return out

    def status(self):
        got = self.run("cat /run/phone/datalocked")
        try:
            return json.loads("".join(got))
        except ValueError:
            return {}

    def result(self, name, verdict, what):
        print(f"PHONE-DATALOCKED: {name}: {verdict} ({what})", flush=True)
        self.failed = self.failed or verdict == "FAIL"

    def check(self, name, ok, what):
        self.result(name, "PASS" if ok else "FAIL", what)
        return ok


def booted(g, name):
    if not g.login():
        g.result(f"{name}-login", "FAIL", "no root shell on the console")
        return False
    # The image's shell is busybox's, without timeout(1): polled instead
    # of systemctl's --wait.
    state = []
    for _ in range(120):
        state = g.run("systemctl is-system-running")
        if state and state[0] not in ("initializing", "starting"):
            break
        time.sleep(5)
    g.result(f"{name}-boot", "INFO", f"the system: {' '.join(state)}")
    return True


def shell_runs(g, name):
    display = g.run("systemctl is-active phone-display.service")
    locked = g.run("systemctl show -p ActiveState -p ConditionResult phone-datalocked.service")
    held = g.run("ls /run/phone/datakeys/held 2>/dev/null")
    g.check(f"{name}-shell", display == ["active"] and "ActiveState=inactive" in locked and "ConditionResult=no" in locked and not held,
            f"phone-display.service {' '.join(display)}; phone-datalocked.service {' '.join(locked)}; held {' '.join(held) or 'nothing'}")


def shell_boot(g):
    shell_runs(g, "shell")
    swap = g.run("systemctl stop phone-display.service && cd /var/lib/phone && mv shell shell.de && mkdir -m 0700 shell && "
                 f"printf '%s\\n' '{SETTINGS}' > shell/settings.json && sync && ls -d shell shell.de && ls shell; cd /")
    g.check("swap", swap == ["shell", "shell.de", "settings.json"],
            f"shell/ plain with settings.json ({SETTINGS}), the encrypted one beside it: {' '.join(swap)}")
    g.type("systemctl reboot")


def press(g, qmp, key, until, what, secs=20, look=None, once=False):
    """key pressed (again every 5 s, but once: a key that toggles) until
    look's answer, the status file's by default, passes until."""
    st = {}
    tries, window = (1, secs) if once else (max(1, secs // 5), 5)
    for _ in range(tries):
        qmp.press(key)
        deadline = time.time() + window
        while time.time() < deadline:
            st = look() if look else g.status()
            if until(st):
                return st
            time.sleep(0.5)
    g.result(f"key {key}", "FAIL", f"{what}: {'the answer' if look else 'the status file'} says {json.dumps(st)}")
    return None


def wait_for(look, ok, secs, every=1):
    """look's answer once ok takes it, or its last after secs."""
    deadline = time.time() + secs
    while True:
        got = look()
        if ok(got) or time.time() >= deadline:
            return got
        time.sleep(every)


def poll(g, cmd, ok, secs, every=1):
    """cmd's output once ok takes it, or its last after secs."""
    return wait_for(lambda: g.run(cmd), ok, secs, every)


def answer(g, sock, method, params=None):
    """A service's answer (phone-shell --service-call), parsed; its words
    when they are no JSON (not connected, refused)."""
    got = g.run(f"{SERVICE_CALL} {sock} {method}" + ("" if params is None else f" '{json.dumps(params)}'"))
    try:
        return json.loads("".join(got))
    except ValueError:
        return " ".join(got)


def audiod_state(g):
    return answer(g, AUDIOD_SOCK, "state")


def playing(st):
    """How many streams of each of the call's tones phone-audiod's state
    has playing on its run; None where it did not answer."""
    if not isinstance(st, dict) or not st.get("run"):
        return None
    n = {}
    for s in st.get("streams") or []:
        if (isinstance(s, dict) and s.get("app") == "system" and s.get("category") == "call" and s.get("name") in TONES
                and s.get("state") == "playing" and str(s.get("id", "")).endswith("." + st["run"])):
            n[s["name"]] = n.get(s["name"], 0) + 1
    return n


def tones(st):
    """The call's tones in phone-audiod's state, in words."""
    if not isinstance(st, dict):
        return f"phone-audiod: {st}"
    said = [f"{s.get('name')} {s.get('id')} {s.get('state')}" for s in st.get("streams") or []
            if isinstance(s, dict) and s.get("name") in TONES]
    return f"phone-audiod's run {st.get('run')!r}: {', '.join(said) or 'no call tone'}"


def ringtones(st):
    """How many ringtones (the screen's for a call ringing in: tone:ringtone
    in the ring category) phone-audiod's state has playing on its run;
    None where it did not answer."""
    if not isinstance(st, dict) or not st.get("run"):
        return None
    return sum(1 for s in st.get("streams") or [] if isinstance(s, dict) and s.get("app") == "system" and s.get("name") == "ringtone"
               and s.get("category") == "ring" and s.get("state") == "playing" and str(s.get("id", "")).endswith("." + st["run"]))


def rings(st):
    """The ringtones in phone-audiod's state and the ring category's
    volume, in words."""
    if not isinstance(st, dict):
        return f"phone-audiod: {st}"
    said = [f"{s.get('name')} {s.get('category')} {s.get('id')} {s.get('state')}" for s in st.get("streams") or []
            if isinstance(s, dict) and s.get("name") == "ringtone"]
    return f"phone-audiod's run {st.get('run')!r}: {', '.join(said) or 'no ringtone'}, ring volume {(st.get('volumes') or {}).get('ring')}"


def media_volume(st):
    """Media's volume on phone-audiod: its output's and its mixer's."""
    if not isinstance(st, dict):
        return (None, None)
    return ((st.get("outputs") or {}).get("volume"), (st.get("volumes") or {}).get("media"))


def audio_ready(g):
    """phone-hal-audio's socket there and phone-audiod connected to it,
    awaited before a call is dialled."""
    t0 = time.time()
    out = poll(g, f"test -S {HAL_SOCK} && echo socket; journalctl -b --no-pager -o cat -u phone-audiod.service | "
               f"grep -F '{HAL_CONNECTED}' | tail -n 1",
               lambda o: o[:1] == ["socket"] and any(HAL_CONNECTED in l for l in o), HAL_WAIT)
    said = [l for l in out if HAL_CONNECTED in l]
    g.check("hal-audio", out[:1] == ["socket"] and bool(said),
            f"{HAL_SOCK} {'there' if out[:1] == ['socket'] else 'missing'} after {time.time() - t0:.0f} s; "
            f"{said[0] if said else 'phone-audiod not connected to it'}")


def hal_has(g, output, volume=None, muted=None):
    """Whether, within HAL_FOLLOW seconds, phone-hal-audio was asked for
    the call on output (None: for no call), at that call volume and with
    the microphone muted or not where they are given, and the fake audio
    HAL's last route has it; what both said."""
    deadline = time.time() + HAL_FOLLOW
    while True:
        st, route = answer(g, HAL_SOCK, "state"), " ".join(g.run(FAKE_ROUTE))
        asked = isinstance(st, dict) and st.get("in_call") is (output is not None) and (output is None or st.get("output") == output)
        held = "module normal" in route if output is None else "module in call" in route and PORTS[output] in route
        if volume is not None:
            v = st.get("volume") if isinstance(st, dict) else None
            asked = asked and isinstance(v, (int, float)) and abs(v - volume) < 0.001
            held = held and f"voice volume {volume:.2f}" in route
        if muted is not None:
            asked = asked and st.get("muted") is muted
            held = held and f"mic {'muted' if muted else 'unmuted'}" in route
        if asked and held or time.time() >= deadline:
            said = json.dumps(st) if isinstance(st, dict) else st
            return asked and held, f"phone-hal-audio: {said}; {route or 'no route from the fake audio HAL'}"
        time.sleep(1)


def sos_call(g, qmp, d, ring_ms, controls=False):
    """112 dialled from the screen, its far end ringing ring_ms: the call
    key opens the numbers, down to 112, OK; with controls, while it rings,
    the saved earpiece volume on the HAL and phone-audiod restarted; the
    call followed until it is in progress, its ringback while it rang, the
    far end's voice and the call on the fake audio HAL's earpiece; with
    controls, Speaker, the mute, the volume keys and the keypad's 5; hung
    up with the end key, the HAL left with no call and no call tone
    playing."""
    slow = answer(g, TEL_SOCK, "sim.slow", {"dial_ms": 0, "setup_ms": SETUP_MS, "answer_ms": ring_ms})
    g.check("slow", slow == {}, f"telephonyd's simulated modem: rings out after {SETUP_MS} ms, answered {ring_ms} ms later: {slow}")
    st = press(g, qmp, "f5", lambda s: s.get("page") == "sos", "the call key did not open the emergency numbers")
    if st is None:
        return
    shot(g, qmp, d, "sos")
    numbers = st.get("numbers") or []
    if "112" not in numbers:
        g.result("dial", "FAIL", f"112 is not among the numbers {numbers}")
        return
    for i in range(numbers.index("112")):
        if press(g, qmp, "down", lambda s: s.get("focus") == numbers[i + 1], "down did not move along the numbers", 5) is None:
            return
    st = g.status()
    if not g.check("focus", st.get("focus") == "112", f"focused {st.get('focus')!r}"):
        return
    qmp.press("ret")
    seen = {"states": [], "first": {}, "dumped": False}
    deadline = time.time() + (SETUP_MS + ring_ms) / 1000 + CALL_WAIT
    last = follow(g, qmp, d, seen, ("alerting", "active"), deadline)
    if controls:
        if (last.get("call") or {}).get("state") == "alerting":
            g.check("call-volume", *hal_has(g, "earpiece", volume=CALL_VOLUMES["earpiece"]))
            audiod_restart(g)
        else:
            g.result("audiod-restart", "FAIL", f"the call never rang out: states {' '.join(seen['states']) or 'none'}")
    last = follow(g, qmp, d, seen, ("active",), deadline)
    if not seen["dumped"] and last.get("page") == "call":
        shot(g, qmp, d, "call")
    states = seen["states"]
    g.check("call", "active" in states, f"112 from the screen: states {' '.join(states) or 'none'}; page {last.get('page')!r}, note {last.get('note')!r}")
    connected = "active" in states and last.get("page") == "call"
    call_id = (last.get("call") or {}).get("id", "")
    if connected:
        ringback(g, seen, call_id)
        voice(g, seen)
        g.check("hal-call", *hal_has(g, "earpiece"))
        if controls:
            call_controls(g, qmp, call_id)
    if last.get("page") == "call":
        st = press(g, qmp, "f4", lambda s: s.get("page") == "sos" and not s.get("call"), "the end key did not end the call", 30)
        g.check("hangup", st is not None, f"the end key: {json.dumps(st)}")
        if st is not None and connected:
            g.check("hal-hangup", *hal_has(g, None))
            ended = wait_for(lambda: audiod_state(g), lambda s: playing(s) == {}, TONE_WAIT)
            g.check("tones-end", playing(ended) == {}, tones(ended))


def follow(g, qmp, d, seen, until, deadline):
    """The status file read until its call is in one of the states until,
    or the call page is gone; seen keeps the states it went through, the
    call as it first showed each, and whether the page was dumped."""
    last = {}
    while time.time() < deadline:
        last = g.status()
        call = last.get("call") or {}
        s = call.get("state")
        if s and (not seen["states"] or seen["states"][-1] != s):
            seen["states"].append(s)
        if s and s not in seen["first"]:
            seen["first"][s] = call
        if s in ("alerting", "active") and not seen["dumped"]:
            shot(g, qmp, d, "call")
            seen["dumped"] = True
        if s in until or last.get("page") != "call":
            break
        time.sleep(0.5)
    return last


def ringback(g, seen, call_id):
    """The local ringback while the far end rang and not once it
    answered: the status file as it first showed each state, and the
    screen's journal saying so in that order."""
    want = [f"emergency call {call_id}: alerting", "ringback tone: on", f"emergency call {call_id}: active", "ringback tone: off"]
    said = [l.removeprefix("phone-charger: ") for l in g.run(f"{SCREEN_JOURNAL} | grep -e 'emergency call ' -e 'ringback tone: o'")]
    said = [l for l in said if l in want]
    n = 0
    for l in said:
        if n < len(want) and l == want[n]:
            n += 1
    rang, answered = seen["first"].get("alerting") or {}, seen["first"].get("active") or {}
    g.check("ringback", n == len(want) and rang.get("ringback") is True and answered.get("ringback") is False,
            f"the status file: ringback {rang.get('ringback')} while alerting, {answered.get('ringback')} once active; "
            f"the screen's journal: {' | '.join(said) or 'nothing'}")


def voice(g, seen):
    """Once answered, the ringback stopped and the far end's voice
    (tone:voice) playing on phone-audiod, once: the tone, not silence,
    where phone-audiod's modem is simulated (--hal-call, no card)."""
    st = wait_for(lambda: audiod_state(g), lambda s: playing(s) == {"voice": 1}, TONE_WAIT)
    args = " ".join(g.run(AUDIOD_ARGS)).replace("\0", " ").strip()
    shown = (seen["first"].get("active") or {}).get("voice")
    g.check("voice", playing(st) == {"voice": 1} and shown is True and "--hal-call" in args and "--ucm-card" not in args,
            f"{tones(st)}; the status file: voice {shown} once active; {args or 'no phone-audiod command line'}")


def audiod_restart(g):
    """phone-audiod restarted while the far end rings (phone-audiod.socket
    kept): the screen's ringback, playing on the run before, plays again
    on the new run, once, the call still ringing."""
    before = wait_for(lambda: audiod_state(g), lambda s: playing(s) == {"ringback": 1}, TONE_WAIT)
    old = before.get("run") if isinstance(before, dict) else None
    out = g.run("systemctl restart phone-audiod.service")
    after = wait_for(lambda: audiod_state(g), lambda s: isinstance(s, dict) and s.get("run") != old and playing(s) == {"ringback": 1},
                     TONE_WAIT)
    call = g.status().get("call") or {}
    went = [l for l in g.run(f"{SCREEN_JOURNAL} | grep -F 'went with its phone-audiod'") if "went with its phone-audiod" in l]
    ok = playing(before) == {"ringback": 1} and isinstance(after, dict) and after.get("run") != old and playing(after) == {"ringback": 1}
    g.check("audiod-restart", ok and call.get("state") == "alerting",
            f"{tones(before)}; systemctl restart: {' '.join(out) or 'done'}; {tones(after)}; the call {call.get('state')!r}; "
            f"{went[-1] if went else 'the screen said nothing of the stream before'}")


def call_controls(g, qmp, call_id):
    """Down to Speaker and OK: the call on the HAL's speaker, at the saved
    speaker volume the screen gave the phone-audiod that came up during
    the ring. Down to Mute and OK, twice: telephonyd's call muted and
    unmuted. The volume keys. The keypad's 5: telephonyd's call has the
    tone (neither it nor the screen logs tones)."""
    st = press(g, qmp, "down", lambda s: s.get("focus") == "speaker", "down did not reach Speaker", 10)
    if st is not None:
        st = press(g, qmp, "ret", lambda s: (s.get("call") or {}).get("speaker") is True, "OK on Speaker did not turn it on", 15, once=True)
    g.check("speaker", *(hal_has(g, "speaker") if st is not None else (False, "Speaker not on")))
    g.check("restart-volume", *(hal_has(g, "speaker", volume=CALL_VOLUMES["speaker"]) if st is not None else (False, "Speaker not on")))
    mute(g, qmp, call_id, "speaker")
    volume_keys(g, qmp, "speaker")

    def toned(calls):
        return isinstance(calls, list) and any(isinstance(c, dict) and c.get("id") == call_id and "5" in (c.get("dtmf") or "") for c in calls)

    calls = press(g, qmp, "5", toned, "the keypad's 5 sent no tone into the call", 15, look=lambda: answer(g, TEL_SOCK, "calls"))
    sent = [c.get("dtmf") for c in calls or [] if c.get("id") == call_id]
    g.check("dtmf", calls is not None, f"telephonyd's call {call_id!r}: tones {sent[0] if sent else None!r}")


def mute(g, qmp, call_id, output):
    """Down to Mute, OK: telephonyd's call muted, which the status file
    shows and phone-audiod gives the HAL (its microphone muted); OK again
    (a toggle, pressed once each time): unmuted."""
    def muted(calls):
        return next((c.get("muted") for c in calls if isinstance(c, dict) and c.get("id") == call_id), None) if isinstance(calls, list) else None

    go = press(g, qmp, "down", lambda s: s.get("focus") == "mute", "down did not reach Mute", 10) is not None
    for on in (True, False):
        name = "mute" if on else "unmute"
        calls = None
        if go:
            calls = press(g, qmp, "ret", lambda c: muted(c) is on, f"OK on Mute did not {name} telephonyd's call", 15,
                          look=lambda: answer(g, TEL_SOCK, "calls"), once=True)
        st = wait_for(g.status, lambda s: (s.get("call") or {}).get("muted") is on, 10) if calls is not None else {}
        shown = (st.get("call") or {}).get("muted")
        ok, hal = hal_has(g, output, muted=on) if calls is not None else (False, "not asked of telephonyd")
        go = g.check(name, calls is not None and shown is on and ok,
                     f"telephonyd's call {call_id!r}: muted {muted(calls)}; the status file: muted {shown}; {hal}")


def volume_keys(g, qmp, output):
    """Volume up, then down, each pressed once: the call volume on output
    a step from the Shell's saved one, as the screen says and the HAL
    takes it; media's volume on phone-audiod as it was before the key."""
    v = CALL_VOLUMES[output]
    for key, name, step in (("f9", "volume-up", 0.1), ("f8", "volume-down", -0.1)):
        v = round(v + step, 1)
        pct = round(v * 100)

        def says(s):
            m = VOLUME_NOTE.search(s.get("note") or "")
            return m is not None and int(m.group(1)) == pct

        media = media_volume(audiod_state(g))
        st = press(g, qmp, key, says, f"{name} did not say {pct}%", 15, once=True)
        ok, hal = hal_has(g, output, volume=v) if st is not None else (False, "not set on the screen")
        now = media_volume(audiod_state(g))
        g.check(name, st is not None and ok and now == media and None not in media,
                f"the screen: {(st or {}).get('note')!r}; {hal}; media's volume on phone-audiod {now}, before the key {media}")


def call_back(g, qmp, d, take, volume):
    """The emergency service calls back once its call is over (sim.ring
    from CALLBACK): the screen lit with the call ringing, its number as
    telephonyd gives it, and phone-audiod playing the ringtone once at the
    ring volume volume. With take, the call key answers it (take_call);
    without, the end key declines it: telephonyd's call ended rejected,
    the numbers' page back saying so (in the language the screen found:
    the boot where phone-datakeys failed cannot read the Shell's), no
    ringtone left."""
    rang = answer(g, TEL_SOCK, "sim.ring", {"number": CALLBACK})
    call_id = rang.get("call_id") if isinstance(rang, dict) else None
    if not g.check("call-back", bool(call_id), f"telephonyd's simulated network calls in from {CALLBACK}: {rang}"):
        return
    st = wait_for(g.status, lambda s: s.get("page") == "ring" and (s.get("call") or {}).get("id") == call_id, RING_WAIT)
    call = st.get("call") or {}
    shown = (st.get("page") == "ring" and st.get("screen") == "on" and st.get("sound") == "ring" and call.get("number") == CALLBACK
             and call.get("dir") == "in" and call.get("state") == "incoming" and call.get("ringing") is True)
    g.check("call-back-shown", shown, f"the status file: {json.dumps(st)}")
    tone = wait_for(lambda: audiod_state(g), lambda s: ringtones(s) == 1, TONE_WAIT)
    level = (tone.get("volumes") or {}).get("ring") if isinstance(tone, dict) else None
    g.check("ringtone", ringtones(tone) == 1 and isinstance(level, (int, float)) and abs(level - volume) < 0.001,
            f"{rings(tone)}; the Shell's {volume}")
    if not shown:
        return
    shot(g, qmp, d, "ring")
    if take:
        take_call(g, qmp, call_id)
        return
    st = press(g, qmp, "f4", lambda s: s.get("page") == "sos" and not s.get("call"), "the end key did not decline the call", 15, once=True)
    want = f"incoming call {call_id}: ended rejected"
    said = poll(g, f"{SCREEN_JOURNAL} | grep -F 'incoming call {call_id}'", lambda o: any(want in l for l in o), 10)
    quiet = wait_for(lambda: audiod_state(g), lambda s: ringtones(s) == 0, TONE_WAIT)
    g.check("call-back-declined", st is not None and bool(st.get("note")) and any(want in l for l in said) and ringtones(quiet) == 0,
            f"the status file: {json.dumps(st)}; the screen's journal: {' | '.join(said) or 'nothing'}; {rings(quiet)}")


def take_call(g, qmp, call_id):
    """The call key, pressed once (on the numbers' page it would dial),
    answers the call ringing in: telephonyd's call active, the call page
    with it, the ringtone stopped, the far end's voice playing and the
    call on the fake audio HAL. A second call ringing in meanwhile
    (SECOND) is declined, the call going on. The far end hangs up
    (sim.hangup): the numbers' page back saying the call ended, no tone
    left, the HAL with no call. The screen's journal never has the
    caller's number."""
    st = press(g, qmp, "f5", lambda s: s.get("page") == "call" and (s.get("call") or {}).get("state") == "active",
               "the call key did not answer the call", 15, once=True)
    calls = answer(g, TEL_SOCK, "calls")
    state = next((c.get("state") for c in calls if isinstance(c, dict) and c.get("id") == call_id), None) if isinstance(calls, list) else None
    sound = wait_for(lambda: audiod_state(g), lambda s: ringtones(s) == 0 and playing(s) == {"voice": 1}, TONE_WAIT)
    if not g.check("call-back-answered", st is not None and state == "active" and ringtones(sound) == 0 and playing(sound) == {"voice": 1},
                   f"telephonyd's call {call_id!r}: {state}; {rings(sound)}; {tones(sound)}"):
        return
    g.check("call-back-hal", *hal_has(g, "earpiece"))
    second = answer(g, TEL_SOCK, "sim.ring", {"number": SECOND})
    second_id = second.get("call_id") if isinstance(second, dict) else None
    want = f"incoming call {second_id}: declined beside call {call_id}"
    said = poll(g, f"{SCREEN_JOURNAL} | grep -F 'declined beside'", lambda o: any(want in l for l in o), RING_WAIT)
    calls = answer(g, TEL_SOCK, "calls")
    left = [c.get("state") for c in calls if isinstance(c, dict) and c.get("id") == second_id] if isinstance(calls, list) else None
    st = g.status()
    call = st.get("call") or {}
    g.check("second-call", bool(second_id) and any(want in l for l in said) and left is not None and "incoming" not in left
            and st.get("page") == "call" and call.get("id") == call_id and call.get("state") == "active",
            f"sim.ring from {SECOND}: {second}; the screen's journal: {' | '.join(said) or 'nothing'}; telephonyd's call: {left}; "
            f"the status file: page {st.get('page')!r}, call {json.dumps(call)}")
    gone = answer(g, TEL_SOCK, "sim.hangup", {"number": CALLBACK})
    st = wait_for(g.status, lambda s: s.get("page") == "sos" and not s.get("call"), RING_WAIT)
    quiet = wait_for(lambda: audiod_state(g), lambda s: playing(s) == {} and ringtones(s) == 0, TONE_WAIT)
    g.check("call-back-ended", gone == {} and st.get("page") == "sos" and not st.get("call") and st.get("note") == "Call ended"
            and playing(quiet) == {} and ringtones(quiet) == 0, f"sim.hangup: {gone}; the status file: {json.dumps(st)}; {tones(quiet)}")
    g.check("call-back-hal-end", *hal_has(g, None))
    said = g.run(f"{SCREEN_JOURNAL} | grep -F -e 'incoming call' -e '{CALLBACK}'")
    g.check("no-number", bool(said) and not any(CALLBACK in l for l in said), f"the screen's journal: {' | '.join(said[-6:]) or 'nothing'}")


def shell_lit(g, qmp):
    """The Shell drawn and its screen lit before its picture: it goes dark
    after its timeout, which the boot outlasts. A key on a dark screen only
    lights it, and the end key on a lit one goes home."""
    ready = poll(g, SHELL_READY, lambda o: any("PHONE-GUI-READY" in l for l in o), 300, 2)
    ready = [l for l in ready if "PHONE-GUI-READY" in l]
    lit = press(g, qmp, "f4", lambda l: not l or l[-1].startswith("phone-shell: screen on"), "the end key did not light the Shell's screen",
                look=lambda: g.run(SHELL_SCREEN))
    g.check("back-screen", bool(ready) and lit is not None,
            f"{ready[0] if ready else 'no PHONE-GUI-READY'}; {lit[-1] if lit else 'never dark' if lit == [] else 'still dark'}")


def locked_boot(g, qmp, d):
    held = g.run("cat /run/phone/datakeys/held/phone-display.service")
    g.check("held", held[:1] == [WHY], f"held/phone-display.service: {' | '.join(held)}")
    shown = g.run("systemctl show -p ActiveState -p ConditionResult phone-display.service")
    g.check("shell-skipped", "ActiveState=inactive" in shown and "ConditionResult=no" in shown, f"phone-display.service: {' '.join(shown)}")
    active = g.run("systemctl is-active phone-datalocked.service phone-telephonyd.service phone-audiod.service")
    g.check("units", active == ["active", "active", "active"],
            f"phone-datalocked.service, phone-telephonyd.service, phone-audiod.service: {' '.join(active)}")
    st = {}
    for _ in range(60):
        st = g.status()
        if st.get("tel"):
            break
        time.sleep(1)
    g.check("look", st.get("look") == "datalocked" and st.get("why") == WHY,
            f"/run/phone/datalocked: {json.dumps(st)}")
    g.check("telephonyd", st.get("tel") is True, f"the screen connected to phone-telephonyd: numbers {st.get('numbers')}, country {st.get('country')!r}")
    audio_ready(g)
    # The screen goes off a minute after its last key, and the boot took
    # about that long: up, at the first row already, lights it.
    press(g, qmp, "up", lambda s: s.get("screen") == "on", "a key did not light the screen")
    shot(g, qmp, d, "locked")
    sos_call(g, qmp, d, RING_MS, controls=True)
    call_back(g, qmp, d, True, RING_VOLUME)
    call_journal(g)
    back = g.run("cd /var/lib/phone && rm -rf shell && mv shell.de shell && sync && ls -d shell*; cd /")
    g.check("swap-back", back == ["shell"], f"shell/ the encrypted one again: {' '.join(back)}")
    g.type("systemctl reboot")


def call_journal(g):
    for line in g.run(f"{SCREEN_JOURNAL} | grep -e 'emergency' -e 'incoming' -e ringing -e telephonyd -e ' tone' -e volume | tail -n 40"):
        g.result("journal", "INFO", line)
    for line in g.run("journalctl -b --no-pager -o cat -u phone-audiod.service | grep -i -e call -e ucm -e hal -e ringback | tail -n 12"):
        g.result("audiod", "INFO", line)
    for line in g.run("journalctl -b --no-pager -o cat -u phone-hal-fake-audio.service | grep -F 'route: ' | tail -n 6"):
        g.result("fake-hal", "INFO", line)


def break_keys(g):
    """A drop-in that makes phone-datakeys.service fail at the next boot."""
    printf = "\\n".join(BROKEN_LINES)
    out = g.run(f"mkdir -p {os.path.dirname(BROKEN)} && printf '{printf}\\n' > {BROKEN} && sync && cat {BROKEN}")
    g.check("break", out == BROKEN_LINES, f"{BROKEN}: {' | '.join(out)}")
    g.type("systemctl reboot")


def failed_boot(g, qmp, d):
    keys = g.run("systemctl show -p ActiveState -p Result -p ExecMainCode -p ExecMainStatus phone-datakeys.service")
    g.check("keys-failed", "ActiveState=failed" in keys and "Result=exit-code" in keys and "ExecMainStatus=2" in keys,
            f"phone-datakeys.service: {' '.join(keys)}")
    held = g.run("test -d /run/phone/datakeys/held && echo there || echo none")
    g.check("no-held", held == ["none"], f"/run/phone/datakeys/held: {' '.join(held)}")
    shown = g.run("systemctl show -p ActiveState -p ConditionResult phone-display.service")
    g.check("shell-not-started", "ActiveState=inactive" in shown, f"phone-display.service: {' '.join(shown)}")
    active = g.run("systemctl is-active phone-datalocked.service phone-telephonyd.service phone-audiod.service")
    g.check("units", active == ["active", "active", "active"],
            f"phone-datalocked.service, phone-telephonyd.service, phone-audiod.service: {' '.join(active)}")
    st = {}
    for _ in range(60):
        st = g.status()
        if st.get("tel"):
            break
        time.sleep(1)
    g.check("look", st.get("look") == "datalocked" and st.get("failed") is True and st.get("why") == FAILED_HOW,
            f"/run/phone/datalocked: {json.dumps(st)}")
    g.check("telephonyd", st.get("tel") is True, f"the screen connected to phone-telephonyd: numbers {st.get('numbers')}, country {st.get('country')!r}")
    keys = g.run(KEY_STATUS)
    g.check("de-key", any(re.search(r"the de key \S+: absent", l) for l in keys), f"phone-datakeys status: {' | '.join(keys) or 'nothing'}")
    audio_ready(g)
    press(g, qmp, "up", lambda s: s.get("screen") == "on", "a key did not light the screen")
    shot(g, qmp, d, "failed")
    sos_call(g, qmp, d, RING_FAILED_MS)
    call_back(g, qmp, d, False, DEFAULT_RING_VOLUME)
    for line in g.run("journalctl -b --no-pager -o cat -u phone-datakeys.service -u phone-display.service -u phone-datalocked.service | "
                      "grep -e 'crypt' -e 'data locked' -e 'Dependency' -e 'Failed' | tail -n 12"):
        g.result("journal", "INFO", line)
    call_journal(g)
    for line in g.run("journalctl -b --no-pager -o cat -u phone-telephonyd.service | "
                      "grep -e 'locked' -e 'emergency' -e 'refused' -e 'state:' | tail -n 12"):
        g.result("telephonyd-journal", "INFO", line)
    gone = g.run(f"rm -f {BROKEN} && sync && ls {os.path.dirname(BROKEN)}")
    g.check("restore", gone == [], f"{os.path.dirname(BROKEN)}: {' '.join(gone) or 'empty'}")
    g.type("systemctl reboot")


def restored_boot(g):
    shell_runs(g, "restored")
    keys = g.run("systemctl is-active phone-datakeys.service; test -d /run/phone/datakeys/held && echo there || echo none")
    g.check("keys-restored", keys == ["active", "there"], f"phone-datakeys.service, /run/phone/datakeys/held: {' '.join(keys)}")


def shot(g, qmp, d, name):
    time.sleep(rescue.SETTLE)
    path = os.path.join(d, name + ".ppm")
    qmp.error = None
    ok = qmp.cmd("screendump", {"filename": path}) and os.path.isfile(path)
    g.check(f"shot-{name}", ok, path if ok else f"no screen dump: {qmp.error or 'no file'}")


def main(argv):
    if len(argv) != 7 or argv[6] not in ("shell", "locked", "back", "failed", "restored"):
        print(__doc__, file=sys.stderr)
        return 2
    g, qmp, d, mode = Guest(argv[1], argv[2], int(argv[4])), rescue.QMP(argv[3]), argv[5], argv[6]
    try:
        if booted(g, mode):
            if mode == "shell":
                shell_boot(g)
            elif mode == "locked":
                locked_boot(g, qmp, d)
            elif mode == "back":
                shell_runs(g, "back")
                shell_lit(g, qmp)
                shot(g, qmp, d, "back")
                break_keys(g)
            elif mode == "failed":
                failed_boot(g, qmp, d)
            else:
                restored_boot(g)
                g.type("systemctl poweroff")
    except rescue.QMPError as e:
        g.result("keys", "FAIL", f"QEMU refused a key: {e}")
    return 1 if g.failed else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
