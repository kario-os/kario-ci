"""Tests for tools/perf/seed.py and tools/perf/apps.py (37-motion.md §9): the
heavy user's data, the same for the same arguments; the report of runs from
this machine (host.sh) and from a phone (the kit's perf step, the memory
written by sh); the memory of a process tree."""
import importlib.util
import json
import os
import shutil
import struct
import subprocess
import sys
import tempfile
import unittest

FW = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SEED = os.path.join(FW, "tools", "perf", "seed.py")
APPS = os.path.join(FW, "tools", "perf", "apps.py")
spec = importlib.util.spec_from_file_location("apps", APPS)
apps = importlib.util.module_from_spec(spec)
spec.loader.exec_module(apps)


def jpeg(w, h):
    """The bytes of a JPEG as far as its start of frame."""
    app0 = b"\xff\xe0" + struct.pack(">H", 16) + b"JFIF\x00\x01\x01\x00\x00\x01\x00\x01\x00\x00"
    sof = b"\xff\xc0" + struct.pack(">HBHHB", 17, 8, h, w, 3) + b"\x01\x22\x00\x02\x11\x01\x03\x11\x01"
    return b"\xff\xd8" + app0 + sof + b"\xff\xd9"


class SeedTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        os.makedirs(os.path.join(self.tmp, "examples", "photos"))
        for name, (w, h) in (("a.jpg", (640, 480)), ("b.jpg", (300, 400))):
            with open(os.path.join(self.tmp, "examples", "photos", name), "wb") as f:
                f.write(jpeg(w, h))

    def tearDown(self):
        shutil.rmtree(self.tmp)

    def seed(self, out):
        subprocess.run([sys.executable, SEED, "--contacts", "40", "--threads", "6", "--long", "50", "--photos", "3",
                        "--examples", os.path.join(self.tmp, "examples"), out], check=True, capture_output=True)

    def read(self, *path):
        with open(os.path.join(*path), encoding="utf-8") as f:
            return json.load(f)

    def test_the_state_of_a_heavy_user(self):
        out = os.path.join(self.tmp, "seed")
        self.seed(out)
        people = self.read(out, "shell", "contacts.json")
        self.assertEqual(len(people), 40)
        numbers = [n["number"] for p in people for n in p["numbers"]]
        self.assertEqual(len(numbers), len(set(numbers)), "a number twice")
        self.assertEqual(sum(len(p["numbers"]) == 2 for p in people), 4)
        for p in people:
            self.assertEqual(p["number"], p["numbers"][0]["number"])
            self.assertTrue(p["pinyin"] and p["pinyin"] == p["pinyin"].lower())
        self.assertEqual(self.read(out, "shell", "setup.json"), {"done": True})
        snap = self.read(out, "smsd", "snapshot.json")
        msgs = snap["messages"]
        self.assertEqual([m["at"] for m in msgs], sorted(m["at"] for m in msgs), "not oldest first")
        self.assertEqual(sum(m["peer"] == people[0]["number"] for m in msgs), 50)
        self.assertEqual(msgs[-1]["peer"], people[0]["number"], "the long conversation is not the newest")
        self.assertEqual(len({m["id"] for m in msgs}), len(msgs))
        self.assertTrue(all(m.get("state") == "sent" for m in msgs if m["dir"] == "out"))
        index = self.read(out, "media", "index.json")
        self.assertEqual([(i["id"], i["w"], i["h"]) for i in index], [("p1", 640, 480), ("p2", 300, 400), ("p3", 640, 480)])
        self.assertTrue(os.path.isdir(os.path.join(out, "media", "thumbs")))
        with open(os.path.join(out, "media", "samples")) as f:
            self.assertEqual(f.read(), "2")
        again = os.path.join(self.tmp, "again")
        self.seed(again)
        for path in (("shell", "contacts.json"), ("smsd", "snapshot.json"), ("media", "index.json")):
            self.assertEqual(self.read(out, *path), self.read(again, *path), "not the same data: %s" % "/".join(path))


class ReportTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp()

    def tearDown(self):
        shutil.rmtree(self.tmp)

    def run_files(self, d, base, log, mem):
        os.makedirs(d, exist_ok=True)
        stats = {"start": [{"app": "com.phone.contacts", "ms": 151.0}, {"app": "com.phone.dialer", "ms": 118.0},
                           {"app": "com.phone.contacts", "ms": 40.0}],
                 "play": {"state": "done"}}
        with open(os.path.join(d, base + ".json"), "w") as f:
            json.dump(stats, f)
        lines = [{"ms": 31.5, "scene": "contacts-key", "app": 1.0},
                 {"ms": 20.0, "scene": "contacts-scroll", "app": 2.0, "shell_frame": 3.0, "show": 10.0},
                 {"ms": 30.0, "scene": "contacts-scroll", "app": 4.0, "shell_frame": 5.0, "show": 12.0},
                 {"ms": 90.0},
                 {"ms": 12.0, "scene": "warm-contacts"}, {"ms": 41.0, "scene": "warm-contacts"}]
        with open(os.path.join(d, base + ".inputs.jsonl"), "w") as f:
            f.write("".join(json.dumps(x) + "\n" for x in lines))
        with open(os.path.join(d, base + log), "w") as f:
            f.write("12:00:01 com.phone.contacts ready 34.2ms after start\n"
                    "12:00:01 com.phone.contacts ready 9ms after start\n"
                    "12:00:02 com.phone.dialer first page shown 1.2s after start\n")
        with open(os.path.join(d, base + mem[0]), "w") as f:
            f.write(mem[1])

    def report(self, *dirs):
        out = []

        class W:
            def write(self, s):
                out.append(s)
        apps.report(list(dirs), "", W())
        return "".join(out)

    def test_a_run_of_this_machine(self):
        mem = json.dumps({"shell": 10, "procs": {"10": {"pss": 86016, "comm": "phone-shell"},
                                                 "11": {"pss": 29082, "comm": "phone-app-conta", "app": "com.phone.contacts"},
                                                 "12": {"pss": 2048, "comm": "phone-paint"}, "13": {"pss": 1024, "comm": "phone-paint"}}})
        d = os.path.join(self.tmp, "run1")
        self.run_files(d, "cpu-full", ".shell.log", (".mem.json", mem))
        text = self.report(d)
        self.assertIn("cpu-full: done", text)
        self.assertRegex(text, r"contacts\s+1\s+151\s+151\s+34\.2\s+31\.5")
        self.assertRegex(text, r"dialer\s+1\s+118\s+118\s+-\s+-")
        self.assertRegex(text, r"contacts\s+1\s+41\.0\s+41\.0")
        self.assertRegex(text, r"contacts-scroll\s+2\s+25\.0\s+30\.0\s+30\.0\s+3\.0\s+4\.0\s+11\.0")
        self.assertNotIn("contacts-key ", text)
        self.assertRegex(text, r"shell\s+84\.0")
        self.assertRegex(text, r"com\.phone\.contacts\s+28\.4")
        self.assertRegex(text, r"phone-paint\s+3\.0")

    def test_a_run_of_the_phone(self):
        d = os.path.join(self.tmp, "phone")
        self.run_files(d, "perf-cpu-full", ".log", (".mem.txt", "501 phone-shell 120000 150000\n502 phone-paint 200000 260000\n"
                                                    "503 phone-app-conta 30720 41000\nbad line\n"))
        with open(os.path.join(d, "perf-cpu-full.dump.json"), "w") as f:
            json.dump({"apps": [{"ID": "com.phone.contacts", "PID": 503}, {"ID": "com.phone.gone", "PID": 0}]}, f)
        text = self.report(d)
        self.assertIn("perf-cpu-full: done", text)
        self.assertRegex(text, r"contacts\s+1\s+151\s+151\s+34\.2\s+31\.5")
        self.assertRegex(text, r"phone-paint\s+195\.3")
        self.assertRegex(text, r"shell\s+117\.2")
        self.assertRegex(text, r"com\.phone\.contacts\s+30\.0")
        self.assertNotIn("phone-app-conta", text)

    def test_the_answers_of_a_live_field(self):
        d = os.path.join(self.tmp, "answers")
        self.run_files(d, "cpu-full", ".shell.log", (".mem.json", json.dumps({"shell": 10, "procs": {}})))
        with open(os.path.join(d, "cpu-full.inputs.jsonl"), "a") as f:
            for x in ({"kind": "key", "ms": 21.0, "scene": "contacts-search", "app": 0.0},
                      {"kind": "key", "answer": 36.0, "scene": "contacts-search", "app": 9.0, "shell_frame": 6.0, "show": 12.0},
                      {"kind": "key", "ms": 23.0, "scene": "contacts-search", "app": 0.0},
                      {"kind": "key", "answer": 48.0, "scene": "contacts-search", "app": 15.0, "shell_frame": 8.0, "show": 14.0}):
                f.write(json.dumps(x) + "\n")
        text = self.report(d)
        keys, _, answers = text.partition("\nanswers of live fields")
        self.assertRegex(keys, r"contacts-search\s+2\s+22\.0\s+23\.0\s+23\.0\s+0\.0\s+-\s+-")
        self.assertRegex(keys, r"contacts-scroll\s+2\s+25\.0\s+30\.0\s+30\.0\s+3\.0\s+4\.0\s+11\.0")
        self.assertRegex(answers, r"contacts-search\s+2\s+42\.0\s+48\.0\s+48\.0\s+12\.0\s+7\.0\s+13\.0")
        self.assertNotIn("contacts-scroll", answers)
        plain = os.path.join(self.tmp, "plain")
        self.run_files(plain, "cpu-full", ".shell.log", (".mem.json", json.dumps({"shell": 10, "procs": {}})))
        self.assertNotIn("answers of live fields", self.report(plain))

    def test_a_sequence_that_stopped(self):
        d = os.path.join(self.tmp, "failed")
        os.makedirs(d)
        with open(os.path.join(d, "cpu-full.json"), "w") as f:
            json.dump({"play": {"state": "failed", "line": 256, "error": "no screen"}}, f)
        with open(os.path.join(d, "cpu-full.inputs.jsonl"), "w") as f:
            f.write("")
        self.assertIn("cpu-full: failed at line 256: no screen", self.report(d))


class MemTest(unittest.TestCase):
    @unittest.skipUnless(os.path.exists("/proc/self/smaps_rollup") and os.path.exists("/proc/%d/task/%d/children" % (os.getpid(), os.getpid())),
                         "no smaps_rollup or task children")
    def test_a_process_tree(self):
        tmp = tempfile.mkdtemp()
        try:
            child = subprocess.Popen(["sleep", "30"])
            try:
                dump = os.path.join(tmp, "dump.json")
                with open(dump, "w") as f:
                    json.dump({"apps": [{"ID": "com.phone.test", "PID": child.pid}, {"ID": "com.phone.gone", "PID": 0}]}, f)
                m = apps.mem(dump, os.getpid())
            finally:
                child.kill()
                child.wait()
        finally:
            shutil.rmtree(tmp)
        self.assertEqual(m["shell"], os.getpid())
        me, kid = m["procs"][str(os.getpid())], m["procs"][str(child.pid)]
        self.assertGreater(me["pss"], 0)
        self.assertEqual(kid["app"], "com.phone.test")
        self.assertEqual(kid["comm"], "sleep")


if __name__ == "__main__":
    unittest.main()
