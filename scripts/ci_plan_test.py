"""Tests of scripts/ci-plan.py: synthetic changes against a synthetic package
graph (go list -json, mocked), and checks of the rules against the
files make publish would push from this tree, tracked or not yet.

    python3 -m unittest scripts/ci_plan_test.py
"""
import importlib.util
import io
import json
import os
import re
import shutil
import subprocess
import tempfile
import unittest
from unittest import mock

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
_spec = importlib.util.spec_from_file_location("ci_plan", os.path.join(HERE, "ci-plan.py"))
cp = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(cp)

MODULE = "github.com/kario-os/kario"


def golist(*pkgs):
    """What go list -json=... prints for (dir, imports, test imports, embeds)."""
    out = []
    for d, imports, test_imports, embeds in pkgs:
        out.append(json.dumps({
            "ImportPath": MODULE if d == "." else f"{MODULE}/{d}",
            "Imports": ["fmt"] + [f"{MODULE}/{i}" for i in imports] + ["github.com/godbus/dbus/v5"],
            "TestImports": ["testing"] + [f"{MODULE}/{i}" for i in test_imports],
            "EmbedFiles": embeds,
        }, indent="\t"))
    return "\n".join(out) + "\n"


GOLIST = golist(
    ("ui", [], [], []),
    ("wire", ["ui"], [], []),
    ("svc", ["wire"], [], []),
    ("i18n", [], [], ["languages.json"]),
    ("obex", [], [], []),
    ("jsrt", ["ui", "wire"], ["jsrt/nativetest"], []),
    ("jsrt/nativetest", [], [], []),
    ("shell", ["ui", "wire", "svc", "jsrt", "i18n", "obex"], ["jsrt/nativetest"],
     ["selftest.script", "locale/zh-Hans.json", "mermaid/lovely-mermaid.iife.js"]),
    ("programs/shellcmd", ["shell"], [], ["preview.html"]),
    ("cmd/phone-shell", ["programs/shellcmd"], [], []),
    ("cmd/kario", ["jsrt", "sdk/ts", "sdk/c/include"], [], ["template/src/main.ts"]),
    ("sdk/ts", [], [], ["index.d.ts", "ui.d.ts", "node/run.mjs"]),
    ("sdk/c/include", [], [], ["kario_native.h"]),
    ("examples/chat-sample", ["ui", "i18n"], [], ["manifest.json", "locale/zh-Hans.json"]),
    ("apps/miniapp", ["jsrt", "ui"], [], ["programs/notes/app.tsx"]),
    ("audio", [], [], []),
    ("audio/flac", ["audio"], [], []),
    ("audio/musicfile", [], [], []),
    ("audio/hifi", ["audio/musicfile"], [], []),
    ("cts", [], ["shell"], []),
    ("tools/tsgen", ["i18n"], [], []),
    ("tools/cfuzz", [], [], []),
    ("ota", [], [], []),
    ("ota/bootstate", [], [], []),
    ("cmd/phone-ota-delta", ["ota"], [], []),
    ("programs/mediad", ["audio"], [], []),
    ("cmd/kario-system", ["programs/mediad", "svc"], [], []),
)

TREE = {
    "go.mod": b"module github.com/kario-os/kario\n",
    "Makefile": b"all:\n",
    "chat": b"\x7fELF",
    "docs/05-implementation.md": b"# x\n",
    "docs/en/05-implementation.md": b"# x\n",
    "docs/22-developer-api.md": b"# x\n",
    "shell/core.go": b"package shell\n",
    "shell/core_test.go": b"package shell\n",
    "shell/selftest.script": b"",
    "shell/mermaid/LICENSE.lovely-mermaid": b"",
    "ui/names.go": b"package ui\n",
    "paint/src/canvas.rs": b"",
    "paint/Cargo.lock": b"",
    "gui/src/main.rs": b"",
    "telephonyd/src/mm.cpp": b"",
    "telephonyd/src/backend.cpp": b"",
    "telephonyd/src/modem.cpp": b"",
    "telephonyd/src/server.cpp": b"",
    "telephonyd/test/telephonyd_test.cpp": b"",
    "sdk/ts/ui.d.ts": b"",
    "sdk/ts/node/run.mjs": b"",
    "sdk/c/phoneui.c": b"",
    "ide/vscode/tsconfig.json": b"{}",
    "ide/vscode/src/extension.ts": b"",
    "apps/calc/tsconfig.json": b"{}",
    "apps/calc/src/main.ts": b"",
    "examples/chat-sample/locale/zh-Hans.json": b"{}",
    "apps/miniapp/testdata/fuzz/FuzzProgram/82fb": b"",
    "audio/testdata/tone440.mp3": b"",
    "jsrt/src/kario.c": b"",
    "sku/skus/qemu-t9.toml": b"",
    "yocto/qemu-ota.sh": b"#!/bin/sh\n",
    "yocto/meta-phone/conf/machine/kario-qcom.conf": b"",
    "yocto/kas/phone-fajita.yml": b"",
    "yocto/meta-phone/recipes-phone/phone-ota/files/slot-choose": b"# sourced\n",
    "yocto/meta-phone/recipes-phone/phone-ota/files/ota-test": b"#!/bin/sh\nset -eu\n",
    "tools/snap2png/go.mod": b"module x\n",
    "tools/snap2png/main.go": b"package main\n",
    "webview/nav.js": b"",
    "scripts/no-chinese.py": b"#!/usr/bin/env python3\n",
    "scripts/new-tool.sh": b"#!/usr/bin/env bash\n",
    ".github/workflows/ci.yml": b"name: platform\n",
}


class FakeRepo:
    def __init__(self, tree=TREE):
        self.tree = tree

    def files(self):
        return sorted(self.tree)

    def exists(self, path):
        return path in self.tree

    def head_bytes(self, path, n=128):
        return self.tree.get(path, b"")[:n]


def run(*paths, event="pull_request", graph="default", status="M", full=False):
    files = [p if isinstance(p, tuple) else (status, p) for p in paths]
    g = cp.GoGraph.parse(MODULE, GOLIST) if graph == "default" else graph
    return cp.plan(files, FakeRepo(), g, event, full)


def on(p):
    return {a for a, v in p.areas.items() if v}


def job_runs(workflow):
    """Each job of a workflow with the lines its steps run (shell comments
    left out)."""
    jobs, job, block = {}, None, None
    for line in workflow.split("\njobs:\n", 1)[1].splitlines():
        m = re.match(r"^  ([a-z0-9-]+):$", line)
        if m:
            job, block = m.group(1), None
            jobs[job] = []
            continue
        indent = len(line) - len(line.lstrip())
        if block is not None and (not line.strip() or indent > block):
            if not line.strip().startswith("#"):
                jobs[job].append(line.strip())
            continue
        block = None
        m = re.match(r"^( *)(?:- )?run: (.*)$", line)
        if m and job:
            if m.group(2) in ("|", ">"):
                block = len(m.group(1))
            else:
                jobs[job].append(m.group(2))
    return jobs


def top_level_tests(pkg):
    """The tests, fuzz targets and examples of a package's test files, the
    names go test's -run and -skip choose among."""
    names = []
    for f in sorted(os.listdir(os.path.join(ROOT, pkg))):
        if f.endswith("_test.go"):
            with open(os.path.join(ROOT, pkg, f), encoding="utf-8") as src:
                text = src.read()
            names += [m.group(1) for m in re.finditer(r"^func ((Test|Fuzz)(?![a-z])\w*)\((?:\w+ )?\*testing\.([TF])\)",
                                                      text, re.M) if m.group(2)[0] == m.group(3)]
            names += re.findall(r"^func (Example(?![a-z])\w*)\(\)", text, re.M)
    return names


def go_split(pattern):
    """testing's splitRegexp: the alternatives at the pattern's top-level |,
    each split into its elements (one per subtest level) at the top-level /."""
    alts, elems, brackets, parens, start, i = [], [], 0, 0, 0, 0
    while i < len(pattern):
        c = pattern[i]
        if c == "[":
            brackets += 1
        elif c == "]":
            brackets = max(brackets - 1, 0)
        elif c in "()" and brackets == 0:
            parens += 1 if c == "(" else -1
        elif c == "\\":
            i += 1
        elif c in "/|" and brackets == 0 and parens == 0:
            elems.append(pattern[start:i])
            start = i + 1
            if c == "|":
                alts.append(elems)
                elems = []
        i += 1
    alts.append(elems + [pattern[start:]])
    return alts


def go_test_runs(flag, pattern, name):
    """Whether go test -run pattern (flag "-run") or -skip pattern runs the
    top-level test name (testing's matcher.fullName): the first alternative
    whose first element matches decides; -skip skips the test only when that
    alternative has no more elements (with more it is a partial match, and
    the test runs to skip its subtests)."""
    first = next((len(a) for a in go_split(pattern) if re.search(a[0], name)), None)
    return first is not None if flag == "-run" else first != 1


def scripts_run(text):
    return set(re.findall(r"\bpython3 ((?:[\w.-]+/)+[\w.-]+\.py)\b", text))


def scripts_named(text):
    return set(re.findall(r"(?<![\w/.-])((?:[\w.-]+/)+[\w.-]+\.py)\b", text))


def make_targets(text):
    return {t for m in re.findall(r"\bmake((?: [a-z{][\w{}-]*)+)", text) for t in m.split()}


class PlanTest(unittest.TestCase):
    def test_documents_only(self):
        p = run("docs/05-implementation.md", "docs/en/05-implementation.md")
        self.assertEqual(on(p), {"docs"})
        self.assertFalse(p.all)
        self.assertEqual(p.go_packages, [])
        self.assertEqual(json.loads(p.outputs("pull_request")["jobs"]), ["checks", "dco", "libfuzzer-replay"])
        self.assertIn("Only documents changed", cp.summary(p, "pull_request", "", ""))

    def test_a_document_the_shell_tests_read(self):
        p = run("docs/22-developer-api.md")
        self.assertEqual(on(p), {"docs", "go", "tutorials"})
        self.assertEqual(p.go_packages, ["./shell"])
        self.assertEqual(p.go_make, ["jsrt", "native-example", "telephonyd", "capi"])

    def test_renderer_only(self):
        p = run("paint/src/main.rs")
        self.assertEqual(on(p), {"paint", "pixel"})
        self.assertEqual(json.loads(p.outputs("pull_request")["jobs"]),
                         ["checks", "dco", "libfuzzer-replay", "paint", "pixel"])

    def test_lockfile_of_a_renderer_checks_the_recipe_crate_list(self):
        self.assertEqual(on(run("paint/Cargo.lock")), {"paint", "pixel", "yocto"})

    def test_shell_source_is_a_change_to_the_system(self):
        p = run("shell/core.go")
        self.assertEqual(on(p), {"go", "selftest", "cts", "pixel"})
        self.assertEqual(p.go_packages, ["./cmd/phone-shell", "./cts", "./programs/shellcmd", "./shell"])
        self.assertEqual(p.why["selftest"], ["shell/core.go"])
        self.assertEqual(p.go_make, ["jsrt", "native-example", "telephonyd", "capi"])

    def test_a_change_to_the_system_checks_that_every_program_writes_its_counters(self):
        g = cp.GoGraph.parse(MODULE, GOLIST + golist(("tools/covflush", [], [], [])))
        self.assertIn("./tools/covflush", run("shell/core.go", graph=g).go_packages)
        self.assertIn("./tools/covflush", run("examples/chat-sample/locale/zh-Hans.json", graph=g).go_packages)
        self.assertNotIn("./tools/covflush", run("audio/flac/flac.go", graph=g).go_packages)

    def test_a_test_file_runs_its_package_only(self):
        p = run("shell/core_test.go")
        self.assertEqual(on(p), {"go"})
        self.assertEqual(p.go_packages, ["./shell"])

    def test_reverse_dependencies_and_test_imports(self):
        p = run("ui/names.go")
        # wire imports ui, svc wire, shell svc; cts only in its tests imports
        # shell; tools/tsgen reads ui's source.
        for pkg in ("./ui", "./wire", "./svc", "./jsrt", "./shell", "./cts", "./examples/chat-sample", "./apps/miniapp",
                    "./cmd/kario", "./cmd/kario-system", "./tools/tsgen"):
            self.assertIn(pkg, p.go_packages)
        for pkg in ("./audio", "./ota", "./tools/cfuzz", "./sdk/ts"):
            self.assertNotIn(pkg, p.go_packages)
        self.assertTrue(p.areas["selftest"])

    def test_a_leaf_package(self):
        p = run("audio/flac/flac.go")
        self.assertEqual(p.go_packages, ["./audio/flac"])
        self.assertFalse(p.areas["selftest"])
        self.assertEqual(p.go_make, [])

    def test_the_amr_encoder_is_built_for_the_tests_that_run_it(self):
        g = cp.GoGraph.parse(MODULE, GOLIST + golist(("audio/amr", [], [], [])))
        p = run("audio/amr/amrenc/phone-amrenc.c", graph=g)
        self.assertTrue(p.areas["yocto"])
        self.assertEqual(p.go_packages, ["./audio/amr", "./audio/hifi"])
        self.assertEqual(p.go_make, ["amrenc"])
        self.assertEqual(run("audio/flac/flac.go", graph=g).go_make, [])

    def test_a_deleted_package_tests_its_importers(self):
        g = cp.GoGraph.parse(MODULE, GOLIST)
        del g.pkgs["obex"]
        p = run(("D", "obex/obex.go"), graph=g)
        self.assertIn("./shell", p.go_packages)
        self.assertNotIn("./obex", p.go_packages)
        self.assertEqual(p.go_files, [])

    def test_embedded_and_nested_files(self):
        p = run("examples/chat-sample/locale/zh-Hans.json")
        self.assertIn("./examples/chat-sample", p.go_packages)
        self.assertTrue(p.areas["selftest"])
        p = run("shell/mermaid/LICENSE.lovely-mermaid")
        self.assertIn("./shell", p.go_packages)
        self.assertEqual(p.unknown, [])

    def test_testdata_runs_the_owner_tests_only(self):
        p = run("apps/miniapp/testdata/fuzz/FuzzProgram/82fb")
        self.assertEqual(on(p), {"go"})
        self.assertEqual(p.go_packages, ["./apps/miniapp"])
        # The race job runs the race-clean packages only, the sanitizers jsrt's.
        self.assertEqual(p.outputs("pull_request")["race_packages"], "./apps/miniapp")
        self.assertNotIn("jsrt-sanitize", json.loads(p.outputs("pull_request")["jobs"]))
        self.assertEqual(p.outputs("pull_request")["jsrt_sanitize"], "false")
        p = run("examples/chat-sample/testdata/voice.opus")
        self.assertEqual(p.go_packages, ["./examples/chat-sample"])
        self.assertIn("race", json.loads(p.outputs("pull_request")["jobs"]))
        self.assertEqual(p.outputs("pull_request")["race_packages"], "./examples/chat-sample")

    def test_race_packages(self):
        # Those of the race-clean packages the go job runs, all of them when
        # it runs everything.
        g = cp.GoGraph.parse(MODULE, golist(("ui", [], [], []), ("sdk", ["ui"], [], []), ("shell", ["ui"], ["sdk"], []),
                                            ("audio/voice", [], [], []), ("audio/unraced", [], [], [])))
        out = run("sdk/clock.go", graph=g).outputs("pull_request")
        self.assertEqual((out["race_packages"], out["race_shell"]), ("./sdk", "true"))
        out = run("shell/core.go", graph=g).outputs("pull_request")
        self.assertEqual((out["race"], out["race_packages"], out["race_shell"]), ("false", "", "true"))
        out = run("audio/voice/voice.go", graph=g).outputs("pull_request")
        self.assertEqual((out["race"], out["race_packages"], out["race_shell"]), ("true", "./audio/voice", "false"))
        # A package neither in RACE_PKGS nor in RACE_LEFT_OUT (the test of
        # every package with tests below fails on it) is not run under -race.
        out = run("audio/unraced/x.go", graph=g).outputs("pull_request")
        self.assertEqual((out["race"], out["race_packages"], out["race_shell"]), ("false", "", "false"))
        self.assertEqual(run(event="push").outputs("push")["race_packages"],
                         " ".join(p for p in cp.RACE_PKGS if p != "./shell"))

    def test_the_shells_tests_run_in_go_shell_the_others_in_go(self):
        # go runs the planned packages but the shell, and is left out when
        # the shell is all there is to test; go-shell's two parts run only
        # when the shell is planned, both left out when it is not.
        for path, rest, shell in (("shell/core_test.go", False, True), ("shell/core.go", True, True),
                                  ("jsrt/src/kario.c", True, True), ("audio/flac/x.go", True, False),
                                  ("docs/05-implementation.md", False, False)):
            with self.subTest(path=path):
                out = run(path).outputs("pull_request")
                jobs = json.loads(out["jobs"])
                self.assertEqual((out["go_rest"], out["go_shell"]), (str(rest).lower(), str(shell).lower()))
                self.assertEqual(("go" in jobs, "go-shell" in jobs), (rest, shell))
        self.assertEqual(run("shell/core_test.go").outputs("pull_request")["go"], "true")
        out = run(event="push").outputs("push")
        self.assertEqual((out["go_rest"], out["go_shell"]), ("true", "true"))

    def test_snapshot_baselines_run_the_selftests(self):
        p = run("shell/testdata/snapshots/text/bar-qwerty/01-idle.txt")
        self.assertEqual(on(p), {"go", "selftest", "pixel", "yocto"})
        self.assertEqual(p.go_packages, ["./shell"])
        self.assertEqual((p.outputs("pull_request")["race"], p.outputs("pull_request")["race_shell"]), ("false", "true"))

    def test_race_runs_the_race_clean_packages_among_them(self):
        g = cp.GoGraph.parse(MODULE, GOLIST + golist(("apps/settings", ["ui"], [], []), ("audio/voice", [], [], [])))
        # A test of Settings: its package alone, under -race too, without the
        # shell's.
        out = run("apps/settings/apn_test.go", graph=g).outputs("pull_request")
        self.assertEqual(out["go_packages"], "./apps/settings")
        self.assertEqual((out["race"], out["race_packages"], out["race_shell"]), ("true", "./apps/settings", "false"))
        self.assertIn("race", json.loads(out["jobs"]))
        self.assertNotIn("race-shell", json.loads(out["jobs"]))
        # Settings' code is in the system, so the shell's tests run too, in
        # their own job.
        out = run("apps/settings/apn.go", graph=g).outputs("pull_request")
        self.assertEqual((out["race_packages"], out["race_shell"]), ("./apps/settings", "true"))
        self.assertTrue({"race", "race-shell"} <= set(json.loads(out["jobs"])))
        out = run("shell/core_test.go", graph=g).outputs("pull_request")
        self.assertEqual((out["race"], out["race_packages"], out["race_shell"]), ("false", "", "true"))
        # Voice messages, opus-go's encoder and decoder, race too (with
        # checkptr off for opus-go alone, the test after next).
        out = run("audio/voice/voice.go", graph=g).outputs("pull_request")
        self.assertEqual((out["race"], out["race_packages"], out["race_shell"]), ("true", "./audio/voice", "false"))
        self.assertEqual(run(event="push", graph=g).outputs("push")["race_packages"],
                         " ".join(p for p in cp.RACE_PKGS if p != "./shell"))

    def test_the_race_runs_keep_checkptr_off_for_opus_go_alone(self):
        # Under -race checkptr stops opus-go at its first access whatever the
        # memory (docs/40-testing.md §7): CI's race jobs and make race turn it
        # off for opus-go's packages and keep it for every other one.
        with open(os.path.join(ROOT, ".github/workflows/ci.yml"), encoding="utf-8") as f:
            ci = f.read()
        with open(os.path.join(ROOT, "Makefile"), encoding="utf-8") as f:
            mk = f.read()
        self.assertEqual(cp.RACE_GCFLAGS, "github.com/kazzmir/opus-go/...=-d=checkptr=0")
        self.assertIn("\n  RACE_GCFLAGS: " + cp.RACE_GCFLAGS + "\n", ci)
        self.assertIn("\nRACE_GCFLAGS ?= " + cp.RACE_GCFLAGS + "\n", mk)
        runs = [line for line in ci.splitlines() + mk.splitlines()
                if "test -race" in line and not line.lstrip().startswith("#")]
        self.assertEqual(len(runs), 4)
        for line in runs:
            self.assertRegex(line, r"test -race -gcflags=(\"\$RACE_GCFLAGS\"|'\$\(RACE_GCFLAGS\)') ")

    def test_the_shell_races_on_a_runner_of_its_own(self):
        # Under -race the shell's scenario takes a runner's cores for over ten
        # minutes; beside it the other packages' timed tests starve, so it is
        # never in the race job's list, and only it is in race-shell.
        self.assertIn("./shell", cp.RACE_PKGS)
        for event in ("push", "pull_request"):
            out = run("shell/core.go", "sdk/clock.go", event=event, full=event == "push").outputs(event)
            self.assertNotIn("./shell", out["race_packages"].split())
            self.assertEqual(out["race_shell"], "true")

    def test_the_shells_tests_run_in_two_parts_that_run_each_test_once(self):
        # Whole, the shell's tests come near their 30-minute -timeout on a
        # runner, and under -race outlast it: go-shell and race-shell each
        # run them in two parts, part 1 the tests one regexp names, part 2
        # the others, each part a good share. A new top-level test that
        # would run in neither part or in both fails here.
        with open(os.path.join(ROOT, ".github/workflows/ci.yml"), encoding="utf-8") as f:
            ci = f.read()
        part1 = re.findall(r"^  SHELL_PART1: '([^']+)'$", ci.split("\njobs:\n", 1)[0], re.M)
        self.assertEqual(len(part1), 1)
        regexp = part1[0]
        # Go's regexp and Python's read it alike: no escapes, no POSIX classes.
        self.assertNotRegex(regexp, r"\\|\[:")
        jobs = job_runs(ci)
        for job in (cp.GO_SHELL, cp.RACE_SHELL):
            with self.subTest(job=job):
                block = re.split(r"\n  [a-z0-9-]+:\n", ci.split(f"\n  {job}:\n", 1)[1])[0]
                self.assertIn("\n        part: [1, 2]\n", block)
                ran = jobs[job]
                self.assertIn('if [ "$PART" = 1 ]; then by=-run; else by=-skip; fi', ran)
                tests = [line for line in ran if re.search(r"\bgo test\b", line)]
                self.assertEqual(len(tests), 1)
                self.assertTrue(tests[0].endswith(' "$by" "$SHELL_PART1" ./shell'), tests[0])
                self.assertNotRegex(tests[0], r" -(run|skip)\b")
                # A hung test ends at the -timeout with its stacks, before the
                # job's limit cancels it: besides the tests the job's setup,
                # make and the build of the test binary took up to 7 minutes
                # on a runner (2026-12-22).
                limit = int(re.search(r"\n    timeout-minutes: (\d+)\n", block).group(1))
                timeout = int(re.search(r" -timeout (\d+)m ", tests[0]).group(1))
                self.assertLessEqual(timeout + 9, limit)
        self.assertNotRegex("\n".join(jobs["go"]), r"\./shell\b")
        names = top_level_tests("shell")
        self.assertIn("TestSelftestScenario", names)
        self.assertIn("FuzzScreen", names)
        parts = {n: [p for p, by in ((1, "-run"), (2, "-skip")) if go_test_runs(by, regexp, n)] for n in names}
        self.assertEqual({n: p for n, p in parts.items() if len(p) != 1}, {})
        first = [n for n, p in parts.items() if p == [1]]
        self.assertIn("TestSelftestScenario", first)
        self.assertGreater(len(first), len(names) / 3)
        self.assertGreater(len(names) - len(first), len(names) / 3)

    def test_go_test_runs_as_testings_matcher(self):
        # -run and -skip of one regexp run each top-level test once, unless a
        # top-level / makes -skip a partial match: then a test both match runs
        # in both, part 2 skipping only its subtests.
        names = ["TestAlpha", "TestNu", "FuzzDoc", "Test"]
        for regexp, both in (("^(TestSelftestScenario$|Test[A-M])", []), ("^TestA|^Fuzz", []),
                             ("^TestAlpha/sub", ["TestAlpha"]), ("^TestNu|^TestAlpha/x", ["TestAlpha"]),
                             ("^(TestAlpha/x|Fuzz)", []), ("[/]|TestNu", []), ("^TestAlpha/x|^TestAlpha", ["TestAlpha"])):
            with self.subTest(regexp=regexp):
                runs = {n: sum(go_test_runs(by, regexp, n) for by in ("-run", "-skip")) for n in names}
                self.assertEqual(sorted(n for n, k in runs.items() if k == 2), both)
                self.assertEqual([n for n, k in runs.items() if k == 0], [])
        self.assertEqual(go_split("^a/b|c[/|]d|(e/f|g)"), [["^a", "b"], ["c[/|]d"], ["(e/f|g)"]])

    def test_every_go_test_runs_in_a_random_order(self):
        # Every package's tests, the shell's too: each sets what it reads
        # itself (the language through i18n/i18ntest) and puts back what it
        # changed, and -shuffle on fails one that leans on another.
        with open(os.path.join(ROOT, ".github/workflows/ci.yml"), encoding="utf-8") as f:
            jobs = job_runs(f.read())
        tests = [line for job in ("go", cp.GO_SHELL) for line in jobs[job] if re.search(r"\bgo test\b", line)]
        self.assertEqual(tests, ['[ ${#rest[@]} -eq 0 ] || go test -count=1 -timeout 30m -shuffle on "${rest[@]}"',
                                 'go test -count=1 -timeout 30m -shuffle on "$by" "$SHELL_PART1" ./shell'])
        self.assertIn('[ "$p" = github.com/kario-os/kario/shell ] || rest+=("$p")', jobs["go"])
        self.assertIn("go test -shuffle on", cp.COMMANDS["go"])
        self.assertNotIn("go_shuffled", run(event="push").outputs("push"))

    def test_paint_fonts_run_the_shell_tests(self):
        p = run("paint/src/canvas.rs")
        self.assertEqual(on(p), {"go", "paint", "pixel"})
        self.assertEqual(p.go_packages, ["./shell"])

    def test_the_shells_themes_run_the_gui_tests(self):
        # Go source runs the Go tests only; phone-gui's test reads this file.
        p = run("shell/settings.go")
        self.assertIn("gui", on(p))
        self.assertEqual(p.why["gui"], ["shell/settings.go"])
        self.assertIn("./shell", p.go_packages)
        self.assertNotIn("gui", on(run("shell/core.go")))

    def test_the_symbol_tables_emoji_run_the_paint_tests(self):
        # phone-paint's tests draw each emoji of the symbol table.
        p = run("shell/symbols.go")
        self.assertEqual(p.why["paint"], ["shell/symbols.go"])
        self.assertIn("./shell", p.go_packages)

    def test_the_boardprobe_plan_runs_the_sku_tests(self):
        # tools/sku_test.py reads plan.go's fields and the plans in testdata/,
        # which the package's fake boards are made of.
        p = run("boardprobe/plan.go")
        self.assertEqual(p.why["sku"], ["boardprobe/plan.go"])
        self.assertNotIn("sku", on(run("boardprobe/checks.go")))
        g = cp.GoGraph.parse(MODULE, GOLIST + golist(("boardprobe", [], [], ["testdata/qemu-t9.json"])))
        p = run("boardprobe/testdata/qemu-t9.json", graph=g)
        self.assertEqual(p.why["sku"], ["boardprobe/testdata/qemu-t9.json"])
        self.assertEqual(p.go_packages, ["./boardprobe"])

    def test_a_catalog_runs_the_soft_key_fit(self):
        for path in ("shell/locale/es.json", "examples/chat-sample/locale/zh-Hans.json", "cts/probe/locale/es.json"):
            p = run(path)
            self.assertFalse(p.all, path)
            self.assertIn("paint", on(p), path)
            self.assertIn("./shell", p.go_packages, path)

    def test_a_source_of_soft_key_labels_runs_the_soft_key_fit(self):
        # A Go-only change can make a message a soft key's label (Primary:
        # true, a page's Right) without touching a catalog.
        for path in ("examples/chat-sample/main.go", ("D", "examples/chat-sample/call.go"), "examples/chat-sample/view.ts"):
            p = run(path)
            name = path if isinstance(path, str) else path[1]
            self.assertFalse(p.all, name)
            self.assertIn("paint", on(p), name)
            self.assertEqual(p.why["paint"], [name])
        for path in ("examples/chat-sample/main_test.go", "examples/chat-sample/testdata/fixture.go", "ui/names.go",
                     "apps/calc/src/main.ts"):
            self.assertNotIn("paint", on(run(path)), path)
        spec = importlib.util.spec_from_file_location("i18n_check", os.path.join(HERE, "i18n-check.py"))
        ic = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(ic)
        self.assertEqual(set(cp.SOFT_KEY_SOURCES), set(ic.SOFT))

    def test_an_app_name_runs_the_title_fit(self):
        p = run("apps/weather/manifest.json")
        self.assertFalse(p.all)
        self.assertIn("paint", on(p))
        self.assertEqual(p.why["paint"], ["apps/weather/manifest.json"])

    def test_staged_testdata_is_a_change_to_the_system(self):
        p = run("audio/testdata/tone440.mp3")
        self.assertTrue(p.areas["selftest"])
        self.assertIn("./audio", p.go_packages)
        self.assertIn("./audio/flac", p.go_packages)
        self.assertIn("./shell", p.go_packages)

    def test_testdata_another_package_reads(self):
        for path in ("audio/hifi/testdata/tone24.ape", "audio/hifi/testdata/README.md"):
            p = run(path)
            self.assertEqual(on(p), {"go"}, path)
            self.assertEqual(p.go_packages, ["./audio/hifi", "./audio/musicfile"], path)

    def test_telephonyd(self):
        p = run("telephonyd/src/mm.cpp")
        self.assertEqual(on(p), {"telephonyd", "mm", "selftest", "cts", "pixel", "go"})
        self.assertEqual(p.go_packages, ["./shell", "./svc"])
        self.assertIn("telephonyd", p.go_make)
        self.assertNotIn("mm", on(run("telephonyd/src/server.cpp")))
        for f in ("telephonyd/src/backend.cpp", "telephonyd/src/modem.cpp"):
            self.assertIn("mm", on(run(f)), f)
        self.assertEqual(on(run("telephonyd/test/telephonyd_test.cpp")), {"telephonyd"})

    def test_halhost(self):
        for f in ("halhost/src/svcmgr.c", "halhost/CMakeLists.txt", "halhost/include/kario_hal.h"):
            self.assertEqual(on(run(f)), {"telephonyd"}, f)

    def test_typescript(self):
        p = run("ide/vscode/src/extension.ts")
        self.assertEqual(on(p), {"ts"})
        self.assertEqual(p.codeql, ["javascript-typescript"])
        p = run("apps/calc/src/main.ts")
        self.assertTrue({"ts", "selftest"} <= on(p))
        self.assertIn("./cmd/kario", p.go_packages)
        p = run("sdk/ts/ui.d.ts")
        self.assertTrue({"ts", "go", "selftest"} <= on(p))
        self.assertIn("./tools/tsgen", p.go_packages)
        self.assertIn("./cmd/kario", p.go_packages)
        p = run("sdk/ts/node/run.mjs")
        self.assertIn("./jsrt", p.go_packages)

    def test_jsrt_and_capi(self):
        p = run("jsrt/src/kario.c")
        self.assertTrue({"jsrt", "go", "selftest"} <= on(p))
        self.assertEqual(p.go_make[0], "jsrt")
        self.assertIn("./apps/miniapp", p.go_packages)
        self.assertIn("jsrt-sanitize", json.loads(p.outputs("pull_request")["jobs"]))
        self.assertEqual(p.outputs("pull_request")["jsrt_sanitize"], "true")
        # The harness passes the sanitizers' options: its tests run under them too.
        self.assertEqual(run("jsrt/harness_test.go").outputs("pull_request")["jsrt_sanitize"], "true")
        p = run("sdk/c/phoneui.c")
        self.assertTrue({"capi", "selftest"} <= on(p))
        self.assertEqual(p.go_packages, ["./shell"])
        self.assertEqual(p.outputs("pull_request")["jsrt_sanitize"], "false")

    def test_the_engine_patch_is_kario_jsrts_source(self):
        # make jsrt applies the layer's patch to QuickJS-ng: a change to it
        # alone is one to kario-jsrt, as one to its C sources is.
        with open(os.path.join(ROOT, "Makefile"), encoding="utf-8") as f:
            m = re.search(r"^QJS_PATCH +:= (\S+)$", f.read(), re.M)
        self.assertIsNotNone(m)
        p = run(m.group(1))
        self.assertEqual(on(p), {"jsrt", "go", "selftest", "cts", "pixel", "yocto"})
        self.assertEqual(p.go_make[0], "jsrt")
        self.assertIn("./jsrt", p.go_packages)
        self.assertIn("./apps/miniapp", p.go_packages)
        self.assertEqual(p.outputs("pull_request")["jsrt_sanitize"], "true")

    def test_the_node_runtime_on_the_newest_node(self):
        for path in ("sdk/ts/node/run.mjs", "jsrt/src/kario.c", "jsrt/node_test.go", "jsrt/testdata/fetch/main.js",
                     "cmd/kario/run.go", "cmd/kario/template/src/main.ts", "sdk/ts/embed.go",
                     "sdk/c/include/kario_native.h"):
            p = run(path)
            self.assertFalse(p.all, path)
            self.assertIn("node", on(p), path)
            self.assertEqual(p.why["node"], [path])
            out = p.outputs("pull_request")
            self.assertEqual(out["node"], "true", path)
            self.assertIn("node-newest", json.loads(out["jobs"]), path)
        self.assertIn("go test -run 'Node\\|Fetch' ./jsrt", cp.summary(p, "pull_request", "", ""))
        # kario_native.hpp is a module's, not the addon's.
        for path in ("shell/core.go", "sdk/ts/ui.d.ts", "cmd/kario-system/main.go", "ide/vscode/src/extension.ts",
                     "docs/05-implementation.md", "sdk/c/include/kario_native.hpp"):
            p = run(path)
            self.assertFalse(p.all, path)
            self.assertNotIn("node", on(p), path)
            self.assertNotIn("node-newest", json.loads(p.outputs("pull_request")["jobs"]), path)

    def test_the_tutorials(self):
        for path in ("docs/34-app-tutorial.md", "docs/en/35-quickstart.md", "docs/en/22-developer-api.md",
                     "examples/karioui-notes/src/previews.ts", "examples/gems/src/main.ts",
                     "cmd/kario/tutorial_test.go", "cmd/phone-storesrv/main.go", "sdk/c/phoneui.c",
                     "pkg/pkg.go", "tools/prebuilt/prebuilt.go"):
            p = run(path)
            self.assertFalse(p.all, path)
            self.assertEqual(p.why["tutorials"], [path])
            out = p.outputs("pull_request")
            self.assertEqual(out["tutorials"], "true", path)
            self.assertIn("tutorials", json.loads(out["jobs"]), path)
        self.assertIn("make tutorials", cp.summary(p, "pull_request", "", ""))
        for path in ("docs/05-implementation.md", "docs/en/38-contributing.md", "shell/core.go",
                     "cmd/kario-system/main.go", "examples/notes/main.go"):
            p = run(path)
            self.assertNotIn("tutorials", on(p), path)
            self.assertNotIn("tutorials", json.loads(p.outputs("pull_request")["jobs"]), path)

    def test_sku_and_yocto(self):
        self.assertEqual(on(run("sku/skus/qemu-t9.toml")), {"sku"})
        p = run("yocto/qemu-ota.sh")
        self.assertEqual(on(p), {"yocto"})
        self.assertEqual(p.shell_scripts, ["yocto/qemu-ota.sh"])
        # A QEMU driver's change runs its own test in the yocto job.
        for path in ("yocto/qemu-datalocked.py", "yocto/qemu-datalocked-test.py"):
            self.assertEqual(on(run(path)), {"yocto"}, path)
        self.assertIn("python3 yocto/qemu-datalocked-test.py", cp.COMMANDS["yocto"])
        for path in ("yocto/qemu-setupwizard.py", "yocto/qemu-setupwizard.sh", "yocto/qemu-setupwizard-test.py"):
            self.assertEqual(on(run(path)), {"yocto"}, path)
        self.assertIn("python3 yocto/qemu-setupwizard-test.py", cp.COMMANDS["yocto"])
        self.assertEqual(on(run("yocto/meta-phone/conf/machine/kario-qcom.conf")), {"yocto", "sku"})
        self.assertEqual(on(run("yocto/kas/phone-fajita.yml")), {"yocto", "sku"})
        self.assertEqual(on(run("tools/productcheck.py")), {"sku"})
        self.assertEqual(on(run("tools/svcaccess.py")), {"sku", "yocto"})
        for path in ("tools/version-conf.py", "tools/version_conf_test.py"):
            self.assertEqual(on(run(path)), {"sku"}, path)
        self.assertEqual(on(run("yocto/meta-phone/recipes-core/os-release/os-release.bbappend")), {"yocto", "sku"})
        self.assertEqual(on(run("tools/sourcepkg.py")), {"sku"})
        self.assertEqual(on(run("tools/sourcepkg_test.py")), {"sku"})
        # sourcepkg_test runs the licences' generator on a vendor's licence.
        self.assertIn("sku", on(run("yocto/meta-phone/files/phone-licenses.py")))
        for path in ("yocto/meta-phone/classes-recipe/phone-fwcheck.bbclass",
                     "yocto/meta-phone/classes-global/phone-sources.bbclass",
                     "yocto/meta-phone/files/phone-fw-check.py",
                     "yocto/meta-phone/files/phone-svcusers-check.py",
                     "yocto/meta-phone/recipes-phone/phone-fw/files/60-phone-nfcd.rules",
                     "yocto/meta-phone/recipes-phone/phone-fw/files/60-phone-mediad.rules",
                     "yocto/meta-phone/recipes-phone/phone-fw/files/phone-decoders.socket",
                     "yocto/meta-phone/recipes-phone/phone-fw/files/phone-camerad.socket",
                     "yocto/meta-phone/recipes-phone/phone-telephonyd/files/org.freedesktop.ModemManager1.conf",
                     "yocto/meta-phone/recipes-phone/phone-fw/files/phone-display.service.d/phone-chatsrv.conf",
                     "yocto/ota-keys.sh"):
            self.assertEqual(on(run(path)), {"yocto", "sku"}, path)
        for path in ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-storesrv.service",
                     "yocto/meta-phone/recipes-phone/phone-fw/files/phone-pushgw.service",
                     "yocto/meta-phone/recipes-phone/phone-fw/files/phone-chatsrv.service",
                     "yocto/meta-phone/recipes-phone/phone-fw/files/phone-mediad.service",
                     "yocto/meta-phone/recipes-phone/phone-fw/phone-fw_0.1.bb"):
            self.assertLessEqual({"yocto", "sku"}, on(run(path)), path)
        self.assertEqual(on(run("yocto/kas/product.yml")), {"yocto", "sku"})
        for path in ("yocto/meta-phone/recipes-phone/phone-sku/phone-sku_0.1.bb", "yocto/kas/paint-gpu.yml", "yocto/kas/radio-qemu.yml",
                     "yocto/kas/camerahal-qemu.yml", "yocto/kas/sku.yml", "yocto/kas/tee-qemu.yml"):
            self.assertEqual(on(run(path)), {"yocto", "sku"}, path)
        self.assertEqual(on(run("yocto/meta-phone/recipes-core/images/phone-image.bb")), {"yocto", "sku"})
        self.assertEqual(on(run("tools/phone-chroot/tree-note.sh")), {"sku", "yocto"})
        p = run("yocto/meta-phone/recipes-phone/phone-ota/files/slot-choose")
        self.assertEqual(on(p), {"yocto", "go", "sku"})
        self.assertEqual(p.go_packages, ["./cmd/phone-ota-delta", "./ota/bootstate"])
        self.assertEqual(p.shell_scripts, [])
        self.assertEqual(on(run("yocto/meta-phone/recipes-phone/phone-ota/files/rescue")), {"yocto", "sku"})

    def test_layer_files_go_tests_read(self):
        # A unit, recipe or append of the layer a Go test reads runs that
        # test when nothing else changed (RepositoryTest finds them in the
        # tests).
        g = cp.GoGraph.parse(MODULE, GOLIST + golist(("programs/clockcmd", [], [], []),
                                                     ("programs/datakeyscmd", [], [], [])))
        fw = "yocto/meta-phone/recipes-phone/phone-fw/"
        for path, pkg in ((fw + "files/phone-clock.service", "./programs/clockcmd"),
                          (fw + "phone-fw_0.1.bb", "./programs/clockcmd"),
                          (fw + "phone-fw_0.1.bb", "./programs/datakeyscmd"),
                          ("yocto/meta-phone/recipes-phone/phone-devssh/files/phone-devssh@.service",
                           "./programs/datakeyscmd"),
                          ("yocto/meta-phone/dynamic-layers/openembedded-layer/recipes-connectivity/iwd/iwd_%.bbappend",
                           "./programs/datakeyscmd"),
                          ("yocto/meta-phone/recipes-connectivity/bluez5/bluez5_%.bbappend", "./programs/datakeyscmd")):
            p = run(path, graph=g)
            self.assertFalse(p.all, path)
            self.assertIn("go", on(p), path)
            self.assertIn(pkg, p.go_packages, path)

    def test_nested_module_and_the_web_view(self):
        p = run("tools/snap2png/main.go", "webview/nav.js")
        self.assertEqual(on(p), {"websandbox"})
        self.assertEqual(p.go_files, ["tools/snap2png/main.go"])
        self.assertEqual(p.unknown, [])
        self.assertEqual(p.codeql, ["go", "javascript-typescript"])

    def test_the_web_view_in_its_sandbox(self):
        # make web-sandbox-test runs phone-webview under phone-sandbox as
        # the Shell starts it on the 6T; nothing else in CI runs either.
        g = cp.GoGraph.parse(MODULE, GOLIST + golist(("sandbox", ["ui", "svc", "i18n"], [], ["locale/zh-Hans.json"]),
                                                     ("programs/sandboxcmd", ["sandbox"], [], []),
                                                     ("cmd/phone-sandbox", ["programs/sandboxcmd"], [], []),
                                                     ("cmd/phone-chatsrv", [], [],
                                                      ["testdata/clip.webm", "testdata/clip-vp9.webm",
                                                       "testdata/tone660.ogg"])))
        for path in ("webview/view.c", "webview/touch.js", "webview/sandbox.Containerfile", "webview/dev.Containerfile",
                     "cmd/phone-sandbox/main.go", "programs/sandboxcmd/main.go", "sandbox/landlock_linux.go",
                     "sandbox/seccomp_amd64.go", "sandbox/locale/zh-Hans.json", "shell/sandbox.go",
                     "shell/sandboxread.go", "shell/webview.go", "shell/websandbox_test.go", "shell/webdecode.go",
                     "shell/webdecode_test.go", "shell/webmp4_test.go",
                     "shell/webmapsandbox_test.go", "shell/webtouchsandbox_test.go",
                     "shell/webframemsgsandbox_test.go", "shell/webhintsandbox_test.go",
                     "shell/webopenersandbox_test.go", "shell/webhintframesandbox_test.go"):
            p = run(path, graph=g)
            self.assertFalse(p.all, path)
            self.assertIn("websandbox", on(p), path)
            self.assertEqual(p.why["websandbox"], [path])
            out = p.outputs("pull_request")
            self.assertEqual(out["websandbox"], "true", path)
            self.assertIn("web-sandbox", json.loads(out["jobs"]), path)
        self.assertIn("make web-sandbox-test", cp.summary(p, "pull_request", "", ""))
        self.assertEqual(p.go_packages, ["./shell"])
        # The clips and the tone the test plays, which phone-chatsrv embeds.
        for path in ("cmd/phone-chatsrv/testdata/clip.webm", "cmd/phone-chatsrv/testdata/clip-vp9.webm",
                     "cmd/phone-chatsrv/testdata/tone660.ogg"):
            p = run(path, graph=g)
            self.assertFalse(p.all, path)
            self.assertEqual(p.why["websandbox"], [path])
            self.assertIn("./cmd/phone-chatsrv", p.go_packages, path)
        # The Opus tone it plays, the decoders' tests'.
        p = run("audio/testdata/tone520.opus", graph=g)
        self.assertFalse(p.all)
        self.assertEqual(p.why["websandbox"], ["audio/testdata/tone520.opus"])
        # The MP4 pages' clips.
        p = run("web/videopages/clips/dash.mpd", graph=g)
        self.assertFalse(p.all)
        self.assertEqual(p.why["websandbox"], ["web/videopages/clips/dash.mpd"])
        # The editor library a test types into, its licence beside it.
        for path in ("shell/testdata/quill/quill.core.js", "shell/testdata/quill/LICENSE"):
            p = run(path, graph=g)
            self.assertFalse(p.all, path)
            self.assertEqual(p.why["websandbox"], [path])
        # What phone-sandbox imports changes too often to run it each time.
        for path in ("ui/names.go", "shell/core.go", "shell/webview_test.go", "shell/webviewcache.go",
                     "examples/chat-sample/locale/zh-Hans.json", "docs/17-app-sandbox.md", "telephonyd/src/mm.cpp"):
            p = run(path, graph=g)
            self.assertNotIn("websandbox", on(p), path)
            self.assertNotIn("web-sandbox", json.loads(p.outputs("pull_request")["jobs"]), path)
        self.assertTrue(run(event="push").areas["websandbox"])
        self.assertTrue(run("Makefile").areas["websandbox"])

    def test_build_files_run_everything(self):
        for path in ("go.mod", "go.sum", "Makefile", "scripts/no-chinese.py", ".github/workflows/ci.yml",
                     ".github/workflows/fuzz-weekly.yml", "scripts/fuzz-weekly.py", "scripts/fuzz_weekly_test.py",
                     "scripts/ci-apt.sh", "scripts/ci_apt_test.py"):
            p = run(path)
            self.assertTrue(p.all, path)
            self.assertEqual(on(p), set(cp.AREAS), path)
            self.assertEqual(p.go_packages, ["./..."])
            self.assertEqual(p.infra, [path])
        p = run(".github/workflows/ci.yml")
        self.assertEqual(p.codeql, ["actions", "go", "javascript-typescript"])
        self.assertIn("yocto/qemu-ota.sh", p.shell_scripts)
        self.assertIn("shell/core.go", p.go_files)

    def test_the_issue_forms_and_the_release_key_are_documents(self):
        p = run(".github/ISSUE_TEMPLATE/bug_report.yml", ".github/ISSUE_TEMPLATE/config.yml", "SECURITY.md",
                "allowed_signers")
        self.assertFalse(p.all)
        self.assertEqual(on(p), {"docs"})
        self.assertEqual(p.infra, [])
        self.assertEqual(p.codeql, [])
        self.assertEqual(json.loads(p.outputs("pull_request")["jobs"]), ["checks", "dco", "libfuzzer-replay"])
        self.assertTrue(run(".github/ISSUE_TEMPLATE/bug_report.yml", ".github/workflows/release.yml").all)

    def test_unknown_files_run_everything(self):
        p = run("chat", "docs/05-implementation.md")
        self.assertTrue(p.all)
        self.assertEqual(p.unknown, ["chat"])
        p = run("docs/a\nb.md")
        self.assertTrue(p.all)

    def test_events_that_run_everything(self):
        for event in ("push", "schedule", "workflow_dispatch"):
            p = run(event=event)
            self.assertTrue(p.all)
            self.assertEqual(json.loads(p.outputs(event)["jobs"]),
                             ["capi", "checks", "go", "go-shell", "gui", "jsrt-sanitize", "libfuzzer-replay", "mm",
                              "node-newest", "paint", "pixel", "race", "race-shell", "selftest", "sku", "telephonyd",
                              "ts", "tutorials", "web-sandbox", "yocto"])
        self.assertTrue(run("docs/05-implementation.md", full=True).all)

    def test_without_go_list(self):
        p = run("shell/core_test.go", graph=None)
        self.assertEqual(p.go_packages, ["./..."])
        self.assertTrue(p.notes)
        self.assertTrue(run("shell/selftest.script", graph=None).all)

    def test_new_shell_scripts(self):
        p = run(("A", "scripts/new-tool.sh"), "yocto/meta-phone/recipes-phone/phone-ota/files/ota-test")
        self.assertIn("scripts/new-tool.sh", p.shell_scripts_new)
        self.assertNotIn("yocto/meta-phone/recipes-phone/phone-ota/files/ota-test", p.shell_scripts_new)
        self.assertIn("yocto/meta-phone/recipes-phone/phone-ota/files/ota-test", p.shell_scripts)

    def test_outputs(self):
        p = run("shell/core.go", "yocto/qemu-ota.sh")
        buf = io.StringIO()
        cp.write_outputs(buf, p.outputs("pull_request"))
        parsed, lines = {}, buf.getvalue().split("\n")
        i = 0
        while i < len(lines) and lines[i]:
            if "<<" in lines[i]:
                k, delim = lines[i].split("<<", 1)
                end = lines.index(delim, i + 1)
                parsed[k] = "\n".join(lines[i + 1:end])
                i = end + 1
            else:
                k, v = lines[i].split("=", 1)
                parsed[k] = v
                i += 1
        self.assertEqual(parsed["go"], "true")
        self.assertEqual(parsed["paint"], "false")
        self.assertEqual(parsed["go_packages"], "./cmd/phone-shell ./cts ./programs/shellcmd ./shell")
        self.assertEqual(parsed["go_files"], "shell/core.go")
        self.assertEqual(parsed["shell_scripts"], "yocto/qemu-ota.sh")
        self.assertEqual(json.loads(parsed["jobs"]),
                         ["checks", "dco", "go", "go-shell", "libfuzzer-replay", "pixel", "race", "race-shell",
                          "selftest", "yocto"])
        text = cp.summary(p, "pull_request", "a" * 40, "b" * 40)
        self.assertIn("| selftest | yes | `shell/core.go` |", text)
        self.assertIn("make selftest", text)
        self.assertIn("make fuzz-libfuzzer-replay", text)

    def test_the_jobs_are_those_of_ci_yml(self):
        with open(os.path.join(ROOT, ".github/workflows/ci.yml"), encoding="utf-8") as f:
            text = f.read()
        workflow = set(re.findall(r"^  ([a-z0-9-]+):$", text.split("\njobs:\n", 1)[1], re.M))
        gate = re.search(r"^  pr-ok:\n(?:    .*\n)*?    needs: \[(.*)\]$", text, re.M)
        planned = set(cp.JOB.values()) | {cp.GO_SHELL, cp.RACE, cp.RACE_SHELL, cp.SANITIZE, "dco"} | set(cp.ALWAYS)
        self.assertEqual(workflow - {"plan", "pr-ok", "prune"}, planned)
        self.assertIsNotNone(gate)
        self.assertEqual(set(gate.group(1).split(", ")), planned | {"plan"})

    def test_the_outputs_ci_yml_reads_are_planned(self):
        # One the plan job does not pass on is empty, silently: the race job
        # would test nothing.
        with open(os.path.join(ROOT, ".github/workflows/ci.yml"), encoding="utf-8") as f:
            text = f.read()
        read = set(re.findall(r"needs\.plan\.outputs\.([a-z_]+)", text))
        passed = dict(re.findall(r"^      ([a-z_]+): \$\{\{ steps\.plan\.outputs\.([a-z_]+) \}\}$", text, re.M))
        self.assertEqual(read - set(passed), set())
        self.assertEqual({k for k, v in passed.items() if k != v}, set())
        self.assertEqual(set(passed) - set(run("shell/core.go").outputs("pull_request")), set())

    def test_the_scripts_ci_yml_runs_are_planned(self):
        # The summary's commands are what to run locally for each job: a
        # script or make target a job runs that they leave out is not run
        # there, and a script they name that no job runs is run there only.
        with open(os.path.join(ROOT, ".github/workflows/ci.yml"), encoding="utf-8") as f:
            jobs = {j: "\n".join(lines) for j, lines in job_runs(f.read()).items()}
        always = [line for line in cp.summary(run("docs/x.md"), "", "", None).splitlines()
                  if line.startswith("- always:")]
        self.assertEqual(len(always), 1)
        for job, ran in jobs.items():
            if job in ("plan", "dco", "pr-ok", "prune"):
                continue
            areas = [a for a, j in cp.JOB.items() if j == job] + (
                ["go"] if job in (cp.GO_SHELL, cp.RACE, cp.RACE_SHELL, cp.SANITIZE) else [])
            planned = "\n".join([cp.COMMANDS[a] for a in areas] + (always if job in cp.ALWAYS else []))
            with self.subTest(job=job):
                self.assertEqual(scripts_run(ran) - scripts_named(planned), set())
                self.assertEqual(make_targets(ran) - make_targets(planned), set())
        for area, cmd in cp.COMMANDS.items():
            with self.subTest(area=area):
                self.assertEqual(scripts_run(cmd) - scripts_run(jobs[cp.JOB[area]]), set())

    def test_unsafe_package_paths_fall_back_to_all(self):
        g = cp.GoGraph.parse(MODULE, golist(("a b", [], [], []), ("ui", [], [], [])))
        p = run("a b/x.go", graph=g)
        self.assertEqual(p.go_packages, ["./..."])


def published(root=ROOT):
    """What make publish's git add -A commits: the tracked files still there
    and the untracked ones git does not ignore."""
    try:
        out = subprocess.run(["git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard"],
                             capture_output=True, check=True).stdout
    except (OSError, subprocess.CalledProcessError):
        return None
    return sorted({f for f in out.decode("utf-8", "surrogateescape").split("\0")
                   if f and os.path.lexists(os.path.join(root, f))})


def unknown(files, repo, graph):
    """The files below the root no rule knows."""
    p = cp.plan([("M", f) for f in files], repo, graph, "pull_request")
    return [f for f in p.unknown if "/" in f]


def real_graph():
    if shutil.which("go") is None:
        return None
    try:
        return cp.GoGraph.load(ROOT)
    except (OSError, subprocess.CalledProcessError):
        return None


LIT = r'"((?:[^"\\\n]|\\.)*)"'


def relative_reads(src):
    """Paths a Go test names relative to its package: "../x" literals and
    filepath.Join("..", ...) of literals."""
    for m in re.finditer(r"filepath\.Join\(\s*(" + LIT + r"(?:\s*,\s*" + LIT + r")*)", src):
        parts = re.findall(LIT, m.group(1))
        if parts and parts[0] == "..":
            yield "/".join(parts)
    for m in re.finditer(LIT, src):
        if m.group(1).startswith("../") and m.group(1).strip("./"):
            yield m.group(1)


def layer_reads(d, src, files):
    """The files of the Yocto layer a Go test of package d names in a
    string literal: by their path from d ("../../yocto/..."), from the
    root (which a helper joins to "../.."), or from a directory the test
    joins from ".." (filepath.Join("..", "yocto", "meta-phone", p)); for
    a glob, every file it matches."""
    if "yocto" not in src:
        return set()
    bases = {d, "."} | {os.path.normpath(os.path.join(d, r)) for r in relative_reads(src)}
    out = set()
    for lit in set(re.findall(LIT, src)):
        for b in bases:
            t = os.path.normpath(os.path.join(b, lit))
            if not t.startswith("yocto/"):
                continue
            if "*" in t:
                glob = re.compile(re.escape(t).replace(r"\*", "[^/]*"))
                out.update(f for f in files if glob.fullmatch(f))
            elif t in files:
                out.add(t)
    return out


class LayerReadsTest(unittest.TestCase):
    def test_the_ways_a_go_test_names_a_layer_file(self):
        fw = "yocto/meta-phone/recipes-phone/phone-fw/"
        wipe = "yocto/meta-phone/recipes-phone/phone-wipe/files/data-wipe"
        files = {fw + "phone-fw_0.1.bb", fw + "files/phone-clock.service", fw + "files/phone-imed.service", wipe}
        for src, want in (
                ('os.ReadFile("../../' + wipe + '")', {wipe}),
                ('read := func(p string) string { return load(filepath.Join("..", "..", p)) }\n'
                 'unit := read("' + fw + 'files/phone-clock.service")', {fw + "files/phone-clock.service"}),
                ('os.ReadFile(filepath.Join("..", "..", "yocto", "meta-phone", "recipes-phone", p))\n'
                 'recipe("phone-fw/phone-fw_0.1.bb")', {fw + "phone-fw_0.1.bb"}),
                ('filepath.Glob("../../yocto/meta-phone/recipes-phone/*/files/*.service")',
                 {fw + "files/phone-clock.service", fw + "files/phone-imed.service"}),
                # A unit's name alone is no read of the layer's.
                ('// as yocto/ has it\nwrite(filepath.Join(root, "phone-clock.service"))', set())):
            self.assertEqual(layer_reads("programs/clockcmd", src, files), want, src)


class PublishedTest(unittest.TestCase):
    """RepositoryTest's files on a temporary repository: a new file counts
    before a publish commits it."""

    def setUp(self):
        self.root = tempfile.mkdtemp(prefix="ci-plan-")
        self.addCleanup(shutil.rmtree, self.root)
        env = mock.patch.dict(os.environ, GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1")
        env.start()
        self.addCleanup(env.stop)
        self.git("init", "-q")
        self.write("tools/perf/gate.play")
        self.git("add", ".")

    def git(self, *args):
        subprocess.run(["git", "-C", self.root, *args], capture_output=True, check=True)

    def write(self, path, text="x\n"):
        p = os.path.join(self.root, path)
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, "w", encoding="utf-8") as f:
            f.write(text)

    def test_a_new_file_no_rule_knows_is_reported(self):
        self.write("tools/unmapped/new.play")
        files = published(self.root)
        self.assertEqual(files, ["tools/perf/gate.play", "tools/unmapped/new.play"])
        self.assertEqual(unknown(files, cp.Repo(self.root), None), ["tools/unmapped/new.play"])

    def test_what_publish_leaves_out_is_not(self):
        self.write("tools/perf/gone_test.go", "package perf\n")
        self.git("add", ".")
        os.remove(os.path.join(self.root, "tools/perf/gone_test.go"))
        self.write(".gitignore", "/build/\n")
        self.write("build/out.play")
        files = published(self.root)
        self.assertEqual(files, [".gitignore", "tools/perf/gate.play"])
        self.assertEqual(unknown(files, cp.Repo(self.root), None), [])


class RepositoryTest(unittest.TestCase):
    """The rules against the files make publish would push from this tree."""

    @classmethod
    def setUpClass(cls):
        cls.files = published()
        cls.graph = real_graph()
        if cls.files is None or cls.graph is None:
            raise unittest.SkipTest("needs git and go")
        cls.repo = cp.Repo(ROOT)

    def test_every_file_below_the_root_is_known(self):
        self.assertEqual(unknown(self.files, self.repo, self.graph), [])

    def test_every_package_with_tests_runs_under_race_or_says_why_not(self):
        # A new package's first test puts it in RACE_PKGS, or in RACE_LEFT_OUT
        # with the reason (docs/40-testing.md §7): none is left out silently.
        tested = {"./" + os.path.dirname(f) for f in self.files
                  if f.endswith("_test.go") and os.path.dirname(f) in self.graph.pkgs}
        self.assertEqual(sorted(tested - set(cp.RACE_PKGS) - set(cp.RACE_LEFT_OUT)), [])
        self.assertEqual(sorted((set(cp.RACE_PKGS) | set(cp.RACE_LEFT_OUT)) - tested), [])
        self.assertEqual(set(cp.RACE_PKGS) & set(cp.RACE_LEFT_OUT), set())

    def test_files_a_go_test_reads_outside_its_package_are_mapped(self):
        missing = []
        for f in self.files:
            if not f.endswith("_test.go") or f.startswith("vendor/"):
                continue
            d = os.path.dirname(f)
            if d not in self.graph.pkgs:
                continue
            with open(os.path.join(ROOT, f), encoding="utf-8") as fh:
                src = fh.read()
            for ref in set(relative_reads(src)):
                target = os.path.normpath(os.path.join(d, ref))
                if target.startswith("..") or target.split("/")[0] == "build" or target == d \
                        or target.startswith(d + "/"):
                    continue
                hits = [t for t in self.files if t == target or t.startswith(target + "/")
                        or ("*" in target and re.fullmatch(re.escape(target).replace(r"\*", "[^/]*"), t))]
                for t in hits[:1]:
                    p = cp.plan([("M", t)], self.repo, self.graph, "pull_request")
                    if not p.all and f"./{d}" not in p.go_packages:
                        missing.append(f"{f} reads {ref} ({t}): plan for {t} lacks ./{d}")
        self.assertEqual(missing, [])

    def test_layer_files_a_go_test_reads_run_it(self):
        # A unit, rule, recipe or script of the layer a Go test reads, from
        # wherever it names it (layer_reads): a change to that file alone
        # runs the test's package.
        files, missing = set(self.files), []
        for f in self.files:
            d = os.path.dirname(f)
            if not f.endswith("_test.go") or f.startswith("vendor/") or d not in self.graph.pkgs:
                continue
            with open(os.path.join(ROOT, f), encoding="utf-8") as fh:
                reads = layer_reads(d, fh.read(), files)
            for t in sorted(reads):
                p = cp.plan([("M", t)], self.repo, self.graph, "pull_request")
                if not p.all and f"./{d}" not in p.go_packages:
                    missing.append(f"{f} reads {t}: plan for {t} lacks ./{d}")
        self.assertEqual(missing, [])


if __name__ == "__main__":
    unittest.main()
