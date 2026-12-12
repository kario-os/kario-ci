"""Tests of tools/ucm-from-mixer.py on tools/testdata/ucm-from-mixer/ (a
small mixer paths file of our own and a board that maps its paths to
phone-audiod's verbs and devices) and on small files of each test's own.

The main check plays phone-audiod's alsaucm runs (20-audio.md §10: each run
sets up the set-up the card is in again, enables the new devices, then
disables the old ones) on a card that follows the written UCM files, and
holds the card's controls after every run to what Android's audio_route
would set for the same route: its values at start, then the verb's paths,
then each enabled device's paths. Both the UCM reader and the audio_route
model here are the test's own, not the tool's. Where alsa-lib is installed,
its own UCM parser reads the written files too.

    python3 -m unittest tools/ucm_from_mixer_test.py
"""
import contextlib
import ctypes
import ctypes.util
import importlib.util
import io
import os
import re
import subprocess
import sys
import tempfile
import unittest
import xml.etree.ElementTree as ET

HERE = os.path.dirname(os.path.abspath(__file__))
TOOL = os.path.join(HERE, "ucm-from-mixer.py")
DATA = os.path.join(HERE, "testdata", "ucm-from-mixer")
MIXER = os.path.join(DATA, "mixer_paths.xml")
BOARD = os.path.join(DATA, "board.toml")
_spec = importlib.util.spec_from_file_location("ucm_from_mixer", TOOL)
ufm = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(ufm)

# alsa-lib's own UCM parser, through ctypes in a process of its own (it reads
# ALSA_CONFIG_UCM2 and prints to stderr): the verbs and devices it lists, each
# with its comment, and one value per device.
ALSA_READ = r"""
import ctypes, sys
lib = ctypes.CDLL(sys.argv[1])
mgr = ctypes.c_void_p()
rc = lib.snd_use_case_mgr_open(ctypes.byref(mgr), sys.argv[2].encode())
if rc:
    sys.exit(f"snd_use_case_mgr_open: {rc}")
lst = ctypes.POINTER(ctypes.c_char_p)()
val = ctypes.c_char_p()
for ident in sys.argv[3:]:
    if ident.startswith("_"):
        n = lib.snd_use_case_get_list(mgr, ident.encode(), ctypes.byref(lst))
        print(ident, [lst[i].decode() for i in range(max(n, 0))])
    else:
        n = lib.snd_use_case_get(mgr, ident.encode(), ctypes.byref(val))
        print(ident, n, val.value.decode() if n == 0 else None)
lib.snd_use_case_mgr_close(mgr)
"""
TOKEN = re.compile(r'\s+|#[^\n]*|"((?:[^"\\]|\\.)*)"|([{}\[\]])|([^\s{}\[\]"#]+)')
CSET = re.compile(r"name='([^']+)' (.+)")


def read(path):
    with open(path, encoding="utf-8") as f:
        return f.read()


def tokens(text):
    out, pos = [], 0
    while pos < len(text):
        m = TOKEN.match(text, pos)
        if not m:
            raise ValueError(f"not UCM at {text[pos:pos + 30]!r}")
        pos = m.end()
        if m.group(1) is not None:
            out.append(("str", m.group(1)))
        elif m.group(2):
            out.append((m.group(2), m.group(2)))
        elif m.group(3):
            out.append(("word", m.group(3)))
    return out


def parse_ucm(text):
    """A UCM file as dicts: `SectionDevice."Mic"` is the key ("SectionDevice",
    "Mic"), a sequence a list of (command, argument)."""
    toks, i = tokens(text), 0

    def block(end):
        nonlocal i
        d = {}
        while i < len(toks) and toks[i][0] != end:
            kind, key = toks[i]
            i += 1
            if kind != "word":
                raise ValueError(f"a key, not {key!r}")
            if key.endswith("."):
                key = (key[:-1], toks[i][1])
                i += 1
            kind, val = toks[i]
            i += 1
            if kind == "{":
                val = block("}")
                i += 1
            elif kind == "[":
                val = []
                while toks[i][0] != "]":
                    val.append((toks[i][1], toks[i + 1][1]))
                    i += 2
                i += 1
            if key in d:
                raise ValueError(f"{key} twice")
            d[key] = val
        return d

    return block(None)


def elements(value, count):
    """A cset's value as the card's elements: one value without a comma is
    every element's, elements left out are 0 (alsa-lib's
    snd_ctl_ascii_value_parse)."""
    if value.startswith("'") and value.endswith("'"):
        parts = [value[1:-1]]
    else:
        parts = value.split(",")
    if len(parts) == 1:
        return tuple(parts * count)
    return tuple(parts + ["0"] * (count - len(parts)))


class Card:
    """A sound card and alsaucm on it: the controls stay between runs, a
    run starts with no verb and no device (alsaucm forgets them)."""

    def __init__(self, ucm_dir, card_rel, counts, kernel):
        self.dir, self.counts, self.controls = ucm_dir, counts, dict(kernel)
        self.card = parse_ucm(read(os.path.join(ucm_dir, card_rel)))
        self.verbs = {}
        for key, uc in self.card.items():
            if isinstance(key, tuple) and key[0] == "SectionUseCase":
                self.verbs[key[1]] = parse_ucm(read(os.path.join(ucm_dir, uc["File"].lstrip("/"))))

    def play(self, sequence):
        for cmd, arg in sequence:
            if cmd != "cset":
                raise ValueError(f"{cmd} is not written here")
            m = CSET.fullmatch(arg)
            name, value = m.group(1), m.group(2)
            self.controls[name] = elements(value, self.counts.get(name, 1))

    def run(self, *commands):
        verb, devices = None, []
        for cmd, arg in commands:
            if cmd == "_boot":
                self.play(self.card.get("BootSequence", []))
            elif cmd == "_verb":
                if verb:
                    for d in reversed(devices):
                        self.play(self.verbs[verb][("SectionDevice", d)].get("DisableSequence", []))
                    self.play(self.verbs[verb]["SectionVerb"].get("DisableSequence", []))
                verb, devices = arg, []
                self.play(self.verbs[verb]["SectionVerb"].get("EnableSequence", []))
            elif cmd == "_enadev":
                if arg not in devices:
                    self.play(self.verbs[verb][("SectionDevice", arg)].get("EnableSequence", []))
                    devices.append(arg)
            elif cmd == "_disdev":
                devices.remove(arg)
                self.play(self.verbs[verb][("SectionDevice", arg)].get("DisableSequence", []))
        return verb, devices


class AudioRoute:
    """What Android's audio_route sets for a route: the values at start
    (the file's, else the board's reset, else 0), then the paths in order
    (a path's include adds the earlier path at its place; a later value
    wins; id sets one element)."""

    def __init__(self, xml_path, reset):
        root = ET.parse(xml_path).getroot()
        self.counts, self.start, self.paths = {}, {}, {}
        for el in root.iter("ctl"):
            if el.get("id") is not None:
                n = el.get("name")
                self.counts[n] = max(self.counts.get(n, 1), int(el.get("id")) + 1)
        for el in root:
            if el.tag == "ctl":
                self.set(self.start, el)
            else:
                steps = []
                for sub in el:
                    steps += self.paths[sub.get("name")] if sub.tag == "path" else [sub]
                self.paths[el.get("name")] = steps
        for n, v in reset.items():
            self.start[n] = tuple([str(v)] * self.counts.get(n, 1))

    def set(self, state, el):
        n, v = el.get("name"), el.get("value")
        count = self.counts.get(n, 1)
        if el.get("id") is None:
            state[n] = tuple([v] * count)
        else:
            cur = list(state.get(n, self.start.get(n, ("0",) * count)))
            cur[int(el.get("id"))] = v
            state[n] = tuple(cur)

    def route(self, paths):
        names = {el.get("name") for steps in self.paths.values() for el in steps} | set(self.start)
        state = {n: self.start.get(n, ("0",) * self.counts.get(n, 1)) for n in names}
        for p in paths:
            for el in self.paths[p]:
                self.set(state, el)
        return state


def write(mixer, board, out):
    err = io.StringIO()
    with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(err):
        rc = ufm.main(["write", mixer, board, "-o", out])
    return rc, err.getvalue()


class Sample(unittest.TestCase):
    """The sample file and board, as phone-audiod uses them."""

    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.TemporaryDirectory()
        cls.out = cls.tmp.name
        cls.rc, cls.err = write(MIXER, BOARD, cls.out)
        cls.files = {}
        for root, _, names in os.walk(cls.out):
            for n in names:
                p = os.path.join(root, n)
                cls.files[os.path.relpath(p, cls.out)] = read(p)

    @classmethod
    def tearDownClass(cls):
        cls.tmp.cleanup()

    def ucm(self, rel):
        return parse_ucm(self.files[rel])

    def test_writes_the_card_and_one_file_per_verb(self):
        self.assertEqual(self.rc, 0, self.err)
        self.assertEqual(sorted(self.files), ["Kario/example/HiFi.conf", "Kario/example/VoiceCall.conf",
                                              "Kario/example/kario-example.conf"])
        card = self.ucm("Kario/example/kario-example.conf")
        self.assertEqual(card["Syntax"], "3")
        self.assertEqual(card[("SectionUseCase", "HiFi")], {"File": "/Kario/example/HiFi.conf", "Comment": "Media"})
        self.assertEqual(card[("SectionUseCase", "Voice Call")]["File"], "/Kario/example/VoiceCall.conf")
        self.assertEqual(self.ucm("Kario/example/VoiceCall.conf")["SectionVerb"]["Value"], {"TQ": "Voice"})
        dev = self.ucm("Kario/example/VoiceCall.conf")[("SectionDevice", "Speaker1")]
        self.assertEqual(dev["Comment"], "Speaker")
        self.assertEqual(dev["Value"], {"PlaybackPCM": "hw:${CardId},2", "PlaybackPriority": "100"})

    def test_the_start_is_the_boot_sequence(self):
        boot = self.ucm("Kario/example/kario-example.conf")["BootSequence"]
        root = ET.parse(MIXER).getroot()
        self.assertEqual([CSET.fullmatch(a).group(1) for _, a in boot],
                         list(dict.fromkeys(el.get("name") for el in root if el.tag == "ctl")))
        self.assertIn(("cset", "name='Voice Rx Gain' 0,0"), boot)

    def test_audiods_runs_set_what_audio_route_sets(self):
        model = AudioRoute(MIXER, {"Speaker Mode": "Off"})
        kernel = {n: ("?",) * model.counts.get(n, 1) for n in model.route([])}
        kernel["Speaker Mode"] = ("Off",)
        card = Card(self.out, "Kario/example/kario-example.conf", model.counts, kernel)
        verb_paths = {"HiFi": ["deep-buffer-playback"], "Voice Call": ["voice-call"]}
        dev_paths = {"Speaker": ["speaker"], "Mic": ["handset-mic"], "Earpiece": ["handset"],
                     "Speaker1": ["voice-speaker"]}
        hifi = [("_verb", "HiFi"), ("_enadev", "Speaker")]
        call = [("_verb", "Voice Call"), ("_enadev", "Earpiece"), ("_enadev", "Mic")]
        on_speaker = [("_verb", "Voice Call"), ("_enadev", "Speaker1"), ("_enadev", "Mic")]
        runs = [
            ("first start", [("_boot", ""), ("_verb", "Voice Call")] + hifi),
            ("a call", hifi + call),
            ("speaker on", call + [("_enadev", "Speaker1"), ("_disdev", "Earpiece")]),
            ("mute", on_speaker + [("_disdev", "Mic")]),
            ("unmute", [("_verb", "Voice Call"), ("_enadev", "Speaker1"), ("_enadev", "Mic")]),
            ("speaker off", on_speaker + [("_enadev", "Earpiece"), ("_disdev", "Speaker1")]),
            ("hang up", call + hifi),
        ]
        for what, cmds in runs:
            verb, devices = card.run(*cmds)
            want = model.route(verb_paths[verb] + [p for d in devices for p in dev_paths[d]])
            self.assertEqual({n: card.controls[n] for n in want}, want, what)
        self.assertEqual(card.controls["SLIMBUS_0_RX Voice Mixer VoiceMMode1"], ("0",))
        self.assertEqual(card.controls["QUAT_MI2S_RX Audio Mixer MultiMedia3"], ("1",))

    def test_the_call_on_the_speaker_keeps_the_shared_route(self):
        # Speaker on: phone-audiod enables Speaker1, then disables Earpiece.
        # Both pass slim-rx0: Earpiece's reset would undo it under Speaker1.
        call = self.ucm("Kario/example/VoiceCall.conf")
        undo = lambda d: [CSET.fullmatch(a).group(1) for _, a in call[("SectionDevice", d)]["DisableSequence"]]
        for d in ("Earpiece", "Speaker1"):
            self.assertNotIn("SLIM RX0 MUX", undo(d), d)
            self.assertNotIn("RX INT0 DEM MUX", undo(d), d)
        verb_undo = [a for _, a in call["SectionVerb"]["DisableSequence"]]
        self.assertIn("name='SLIM RX0 MUX' ZERO", verb_undo)
        self.assertIn("name='RX INT0 DEM MUX' NORMAL_DSM_OUT", verb_undo)

    def test_a_device_puts_back_its_verbs_value(self):
        # Speaker1 moves the voice off SLIMBUS_0_RX; off again, the voice goes
        # back to the verb's port, not to the value at start (0, no voice).
        dev = self.ucm("Kario/example/VoiceCall.conf")[("SectionDevice", "Speaker1")]
        self.assertIn(("cset", "name='SLIMBUS_0_RX Voice Mixer VoiceMMode1' 1"), dev["DisableSequence"])
        self.assertIn(("cset", "name='Speaker Mode' Off"), dev["DisableSequence"])
        self.assertIn(("cset", "name='Speaker Mode' 'Voice Mode'"), dev["EnableSequence"])

    def test_a_step_that_changes_nothing_is_left_out(self):
        dev = self.ucm("Kario/example/VoiceCall.conf")[("SectionDevice", "Earpiece")]
        self.assertIn(("cset", "name='RX0 Digital Volume' 84"), dev["EnableSequence"])
        self.assertEqual(dev["DisableSequence"], [("cset", "name='RX INT0_1 MIX1 INP0' ZERO")])

    def test_every_control_is_the_files(self):
        root = ET.parse(MIXER).getroot()
        known = {el.get("name") for el in root.iter("ctl")}
        for rel, text in self.files.items():
            for name in re.findall(r"cset \"name='([^']+)'", text):
                self.assertIn(name, known, rel)

    def test_elements_set_by_id_are_named_in_a_warning(self):
        self.assertIn("control 'Voice Rx Gain' is set by element (id)", self.err)
        verb = self.ucm("Kario/example/VoiceCall.conf")["SectionVerb"]
        self.assertIn(("cset", "name='Voice Rx Gain' 0,2"), verb["EnableSequence"])

    def test_alsa_lib_reads_it(self):
        lib = ctypes.util.find_library("asound")
        if not lib:
            self.skipTest("no alsa-lib on this machine")
        version = ctypes.CDLL(lib).snd_asoundlib_version
        version.restype = ctypes.c_char_p
        if tuple(int(x) for x in re.findall(r"\d+", version().decode())[:3]) < (1, 2, 10):
            self.skipTest(f"alsa-lib {version().decode()}: older than the 1.2.10 this test was written on")
        with tempfile.TemporaryDirectory() as d:
            for rel, text in self.files.items():
                os.makedirs(os.path.dirname(os.path.join(d, rel)), exist_ok=True)
                with open(os.path.join(d, rel), "w", encoding="utf-8") as f:
                    f.write(text.replace("${CardId}", "0"))  # only a real card has its number
            with open(os.path.join(d, "ucm.conf"), "w", encoding="utf-8") as f:
                f.write('Syntax 4\nUseCasePath.test {\n\tDirectory "Kario/example"\n\tFile "${OpenName}.conf"\n}\n')
            r = subprocess.run([sys.executable, "-c", ALSA_READ, lib, "kario-example", "_verbs", "_devices/HiFi",
                                "_devices/Voice Call", "PlaybackPCM/Speaker1/Voice Call", "CapturePCM/Mic/HiFi",
                                "TQ//Voice Call"], env=dict(os.environ, ALSA_CONFIG_UCM2=d), capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(r.stdout.splitlines(), [
            "_verbs ['HiFi', 'Media', 'Voice Call', 'A call']",
            "_devices/HiFi ['Speaker', 'Speaker', 'Mic', 'Mic']",
            "_devices/Voice Call ['Earpiece', 'Earpiece', 'Speaker1', 'Speaker', 'Mic', 'Mic']",
            "PlaybackPCM/Speaker1/Voice Call 0 hw:0,2", "CapturePCM/Mic/HiFi 0 hw:0,1", "TQ//Voice Call 0 Voice"])

    def test_written_again_is_the_same(self):
        with tempfile.TemporaryDirectory() as out:
            self.assertEqual(write(MIXER, BOARD, out)[0], 0)
            for rel, text in self.files.items():
                self.assertEqual(read(os.path.join(out, rel)), text, rel)


class Files(unittest.TestCase):
    """Mixer paths files and boards of the test's own."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)

    def file(self, name, text):
        p = os.path.join(self.tmp.name, name)
        with open(p, "w", encoding="utf-8") as f:
            f.write(text)
        return p

    def mixer(self, body):
        return ufm.read_mixer(self.file("m.xml", f"<mixer>{body}</mixer>"))

    def board(self, text, body):
        return write(self.file("m.xml", f"<mixer>{body}</mixer>"), self.file("b.toml", text),
                     os.path.join(self.tmp.name, "out"))

    def test_an_include_keeps_its_place_and_a_later_value_wins(self):
        m = self.mixer('<path name="a"><ctl name="X" value="1"/><ctl name="Y" value="1"/></path>'
                       '<path name="b"><ctl name="Z" value="1"/><path name="a"/><ctl name="X" value="2"/>'
                       '<ctl name="G" id="1" value="5"/></path>')
        self.assertEqual(list(m.paths["b"]), ["Z", "X", "Y", "G"])
        self.assertEqual(m.paths["b"]["X"], ufm.Val("2"))
        self.assertEqual(m.paths["b"]["G"], ufm.Val(None, {1: "5"}))
        self.assertEqual(m.warnings, [])

    def test_an_include_not_defined_before_is_left_out(self):
        m = self.mixer('<path name="b"><path name="a"/><ctl name="X" value="1"/></path>'
                       '<path name="a"><ctl name="Y" value="1"/></path>')
        self.assertEqual(list(m.paths["b"]), ["X"])
        self.assertEqual(len(m.warnings), 1)
        self.assertIn("includes 'a', which is not defined before it", m.warnings[0])

    def test_wrong_files(self):
        for body, want in [('<path name="a"/><path name="a"/>', "path 'a' is defined twice"),
                           ('<route name="a"/>', "<route> is neither"),
                           ('<path name="a"><ctl name="X"/></path>', "<ctl name='X'> without a value"),
                           ('<ctl name="it\'s" value="1"/>', "a quote or backslash"),
                           ('<ctl name="X" id="one" value="1"/>', "not an element number")]:
            with self.assertRaises(ufm.Bad) as e:
                self.mixer(body)
            self.assertIn(want, str(e.exception))
        with self.assertRaises(ufm.Bad) as e:
            ufm.read_mixer(self.file("n.xml", "<mixer><ctl"))
        self.assertIn("n.xml", str(e.exception))

    def test_a_control_without_a_value_at_start(self):
        body = '<path name="p"><ctl name="Mux" value="AIF1_PB"/><ctl name="Gain" value="3"/><ctl name="Sel" value="DMIC"/></path>'
        verb = '[verb.HiFi]\npaths = ["p"]\n'
        rc, err = self.board('card = "c"\n' + verb, body)
        self.assertEqual(rc, 1)
        self.assertIn("no value at start for 'Mux', 'Sel': give each in the board's [reset]", err)
        rc, err = self.board('card = "c"\n[reset]\nMux = "ZERO"\nSel = "ZERO"\n' + verb, body)
        self.assertEqual(rc, 0, err)
        self.assertIn("control 'Gain' has no value at start", err)
        text = read(os.path.join(self.tmp.name, "out", "c", "HiFi.conf"))
        self.assertIn("cset \"name='Gain' 0\"", text)
        self.assertIn("cset \"name='Mux' ZERO\"", text)

    def test_wrong_boards(self):
        body = '<ctl name="X" value="0"/><path name="p"><ctl name="X" value="1"/></path>'
        for text, want in [
                ('card = "c"\n[verb.HiFi]\npaths = ["q"]\n', "verb 'HiFi': no path 'q' in the mixer file"),
                ('card = "c"\ncolour = 1\n[verb.HiFi]\npaths = ["p"]\n', "unknown key 'colour'"),
                ('card = "c"\n[verb.HiFi]\npaths = ["p"]\nvolume = 3\n', "verb 'HiFi': unknown key 'volume'"),
                ('card = "c"\n[verb."Hi|Fi"]\npaths = ["p"]\n', "not a UCM name"),
                ('card = "c/d"\n[verb.HiFi]\npaths = ["p"]\n', "is not a file name"),
                ('card = "c"\n[verb.HiFi]\npaths = "p"\n', "paths is a list"),
                ('card = "c"\n[verb.A]\npaths = ["p"]\nfile = "x.conf"\n[verb.B]\npaths = ["p"]\nfile = "x.conf"\n',
                 "file 'x.conf' is verb 'A''s too"),
                ('card = "c"\n[reset]\nX = "1"\n[verb.HiFi]\npaths = ["p"]\n', "the mixer file sets it at start already"),
                ('card = "c"\n[verb.HiFi]\npaths = ["p"]\n[verb.HiFi.device.S]\npaths = ["p"]\nvalue = { PCM = true }\n',
                 "neither a string nor a number"),
                ('card = "c"\n', "no [verb.<name>]")]:
            rc, err = self.board(text, body)
            self.assertEqual(rc, 1, text)
            self.assertIn(want, err, text)

    def test_two_devices_that_set_a_control_differently(self):
        body = ('<ctl name="M" value="ZERO"/><path name="a"><ctl name="M" value="A"/></path>'
                '<path name="b"><ctl name="M" value="B"/></path>')
        rc, err = self.board('card = "c"\n[verb.V]\npaths = []\n[verb.V.device.A]\npaths = ["a"]\n'
                             '[verb.V.device.B]\npaths = ["b"]\n', body)
        self.assertEqual(rc, 0, err)
        self.assertIn("devices A, B set control 'M' differently: the one enabled last wins", err)
        verb = parse_ucm(read(os.path.join(self.tmp.name, "out", "c", "V.conf")))
        self.assertNotIn("EnableSequence", verb["SectionVerb"])
        self.assertEqual(verb["SectionVerb"]["DisableSequence"], [("cset", "name='M' ZERO")])
        self.assertNotIn("DisableSequence", verb[("SectionDevice", "A")])

    def test_values_as_cset_takes_them(self):
        self.assertEqual(ufm.literal("1"), "1")
        self.assertEqual(ufm.literal("-12"), "-12")
        self.assertEqual(ufm.literal("Music Mode"), "'Music Mode'")
        self.assertEqual(ufm.literal("0x01 0x02 0xff"), "0x01,0x02,0xff")
        self.assertEqual(ufm.cset("G", ufm.Val("1", {2: "4"}), ufm.Val("0")), "cset \"name='G' 1,1,4\"")
        self.assertEqual(ufm.cset("G", ufm.Val(None, {1: "4"}), ufm.Val(None, {0: "7", 1: "0"})),
                         "cset \"name='G' 7,4\"")


class Command(unittest.TestCase):
    def run_tool(self, *args):
        return subprocess.run([sys.executable, TOOL, *args], capture_output=True, text=True)

    def test_write(self):
        with tempfile.TemporaryDirectory() as out:
            r = self.run_tool("write", MIXER, BOARD, "-o", out)
            self.assertEqual(r.returncode, 0, r.stderr)
            self.assertEqual(r.stdout.split(), [os.path.join(out, "Kario/example", f) for f in
                                                ("kario-example.conf", "HiFi.conf", "VoiceCall.conf")])
            r = self.run_tool("write", MIXER, os.path.join(out, "none.toml"), "-o", out)
            self.assertEqual(r.returncode, 1)
            self.assertIn("none.toml", r.stderr)

    def test_paths(self):
        r = self.run_tool("paths", MIXER)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("handset\n\tcset \"name='SLIM RX0 MUX' AIF1_PB\"\n", r.stdout)

    def test_arguments(self):
        self.assertEqual(self.run_tool("write", MIXER).returncode, 2)
        self.assertEqual(self.run_tool().returncode, 2)


if __name__ == "__main__":
    unittest.main()
