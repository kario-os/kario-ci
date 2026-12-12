#!/usr/bin/env python3
"""What CI runs for a change (.github/workflows/ci.yml, docs/38-contributing.md).

The files changed between a base and a head map to areas, each area to a
job or a step of one. The Go packages tested are those changed and every
package whose tests depend on them (go list); a change to what make build
stages for the selftest runs the selftest, the compatibility run, the
pixel selftest and the Shell's end-to-end tests. A file no rule knows, or
one of the build's own (Makefile, go.mod, go.sum, scripts/, .github/), runs
everything; so do pushes to main, the nightly run and --all.

    scripts/ci-plan.py [--base REF] [--head REF] [--event NAME] [--all]
                       [--files-from FILE] [--github-output FILE] [--summary FILE]

--base defaults to origin/main. Without --head the working tree (commits,
uncommitted changes, untracked files) is compared with the merge base.
--files-from reads "<status><TAB><path>" lines (or bare paths) instead of
asking git. Without --github-output the outputs (key=value) are printed
before the summary.
"""
import argparse
import fnmatch
import json
import os
import re
import subprocess
import sys
import uuid

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))

AREAS = ["go", "selftest", "cts", "pixel", "telephonyd", "mm", "capi", "jsrt", "paint", "gui", "ts", "node", "sku",
         "yocto", "docs", "workflows"]
# The job of ci.yml each area needs; docs and workflows are steps of checks.
JOB = {"go": "go", "selftest": "selftest", "cts": "selftest", "pixel": "pixel", "telephonyd": "telephonyd",
       "mm": "mm", "capi": "capi", "jsrt": "go", "paint": "paint", "gui": "gui", "ts": "ts", "node": "node-newest",
       "sku": "sku", "yocto": "yocto", "docs": "checks", "workflows": "checks"}
# The jobs running these packages' tests again under -race, those of them the
# go job runs: the shell's in RACE_SHELL, the others in RACE, each on a runner
# of its own. Every package with tests is race-clean or in RACE_LEFT_OUT,
# which says why not (docs/40-testing.md §7).
RACE = "race"
RACE_SHELL = "race-shell"
SHELL_PKG = "./shell"
RACE_PKGS = (
    "./account", "./antitheft", "./apps/browser", "./apps/calendar", "./apps/cards", "./apps/clock", "./apps/contacts",
    "./apps/dialer", "./apps/gallery", "./apps/messages", "./apps/miniapp", "./apps/music", "./apps/settings",
    "./apps/snake", "./apps/store", "./apps/weather", "./appstore", "./audio", "./audio/cue",
    "./audio/dsd", "./audio/flac", "./audio/hifi", "./audio/internal/textenc", "./audio/musicfile", "./audio/route",
    "./audio/tags", "./audio/tts", "./audio/ucm", "./audio/vorbisfile", "./backup", "./caldav", "./camerad", "./canvas",
    "./carddav", "./cmd/kario", "./cmd/phone-avb", "./cmd/phone-chatsrv", "./cmd/phone-ota-delta", "./cmd/phone-rescue",
    "./contacts", "./cts", "./cts/probe", "./devctl", "./examples/notes", "./examples/pay-sample", "./factory", "./family", "./gm", "./hal",
    "./hal/backlight", "./hal/fingerprint", "./hal/input", "./hal/lastboot", "./hal/led", "./hal/nfc", "./hal/pm",
    "./hal/power", "./hal/powerlog", "./hal/rtc", "./hal/se", "./hal/se/tsm", "./hal/sensor", "./hal/usbgadget",
    "./hal/usbhost", "./hal/vibrator",
    "./i18n", "./ime", "./jsrt", "./keyset", "./keystore", "./location", "./media", "./media/qrscan", "./media/thumbhash",
    "./metered", "./mms", "./netclock", "./netfw", "./obex", "./obex/btphone", "./ota", "./ota/avb", "./ota/bootstate", "./ota/delta",
    "./ota/delta/bsdiff", "./ota/delta/ext4", "./ota/delta/squashfs", "./ota/delta/xz", "./ota/verity", "./phonenum",
    "./pkg", "./programs/abcopycmd", "./programs/audiod", "./programs/btbridge", "./programs/chargercmd",
    "./programs/clockcmd",
    "./programs/devcmd", "./programs/displayd", "./programs/factorytest", "./programs/imed", "./programs/keystored",
    "./programs/lastbootcmd", "./programs/mediad", "./programs/nfcd", "./programs/oemunlockcmd", "./programs/powerlogcmd",
    "./programs/pushd", "./programs/shellcmd", "./programs/smsd", "./programs/statecutcmd", "./programs/usbshared", "./push",
    "./pushgw", "./sandbox",
    "./sdk", "./shell", "./smsbackup", "./statefile", "./statefile/statefiletest", "./subproc", "./svc", "./switchrecv",
    "./tools/cfuzz", "./tools/covflush", "./tools/prebuilt", "./tools/tsgen", "./ui", "./usbshare", "./usbshare/mtp",
    "./vpn", "./web/reader", "./wipe", "./wire", "./wire/rpcfuzz",
)
RACE_LEFT_OUT = {
    "./audio/opusfile": "opus-go, Go translated from C, stops at -race's pointer checks (checkptr)",
    "./audio/voice": "opus-go, Go translated from C, stops at -race's pointer checks (checkptr)",
    "./examples/chat-sample": "its voice messages go through audio/voice: opus-go's checkptr",
    "./audio/internal/opusdec": "its tests encode their packets with opus-go: its checkptr",
}
# The job running kario-jsrt's tests again against its builds with
# AddressSanitizer and UBSan and with ThreadSanitizer, when the go job runs
# them (docs/40-testing.md §8).
SANITIZE, SANITIZE_PKG = "jsrt-sanitize", "./jsrt"
# The jobs every run has, whatever changed: the repository checks, and each
# libFuzzer target over its committed seeds (docs/17-app-sandbox.md §9.2).
ALWAYS = ("checks", "libfuzzer-replay")
FULL_EVENTS = {"push", "schedule", "workflow_dispatch", "merge_group"}
INFRA = ("Makefile", "go.mod", "go.sum", "scripts/", ".github/")
# What make build compiles (./cmd/... ./apps/... ./cts/... ./examples/...):
# a source change in a package these link is a change to the system.
PROGRAM_ROOTS = ("cmd/", "apps/", "cts/", "examples/")
# A change to the system runs the selftest, the compatibility run, the pixel
# selftest and the Shell's end-to-end tests (they build every program and
# stage them as make build does), and the check that every program writes
# its counters in a coverage build (tools/covflush).
SYSTEM = "system"
SYSTEM_AREAS = ("selftest", "cts", "pixel")
SYSTEM_TESTS = ("shell", "tools/covflush")
# What make builds for the Go tests that run it (make test builds all of it
# first), and the packages whose tests do: kario-jsrt's harnesses, and the
# Shell's end-to-end stack, which stages telephonyd, the C SDK's sample app
# and the native module sample (scripts/stage.sh).
GO_MAKE = {
    "jsrt": ("jsrt", "apps/miniapp", "cmd/kario", "shell"),
    "native-example": ("shell",),
    "telephonyd": ("shell", "programs/nfcd"),
    "capi": ("shell",),
}

# (pattern, areas, seeds, tests). A pattern ending in "/" is a directory, one
# with "*" a glob ("*" crosses "/"), anything else one file. Every rule a file
# matches applies. seeds are Go packages to treat as changed (their
# importers' tests run too); tests are packages whose tests read the file.
# Rules apply to files other than Go source, and to a path in testdata/ only
# when the pattern names testdata; Go files map through the package graph.
RULES = [
    ("docs/", {"docs"}),
    ("*.md", {"docs"}),
    ("LICENSE", {"docs"}),
    # The bootloader's rules: the checks job (every run) runs make bootpolicy-test;
    # the emulator's U-Boot builds them in, and the yocto job's
    # qemu-uboot-test.py checks the records it writes for them against them.
    ("boot/policy/", {"yocto"}),
    ("docs/22-developer-api.md", {"docs"}, (), ("shell",)),
    ("docs/23-renderer-protocol.md", {"docs"}, (), ("shell",)),
    (".gitignore", set()),
    # What scripts/stage.sh installs for the selftest besides the Go programs.
    ("brand.json", {SYSTEM}),
    ("icons/", {SYSTEM}),
    ("profile.d/", {SYSTEM}),
    ("bench/", {SYSTEM}),
    # yocto/qemu-console-test.py drives bench.py's semantic route over the
    # Shell's screens as the text baselines have them.
    ("bench/bench.py", {"yocto"}),
    ("shell/testdata/snapshots/text/bar-qwerty/", {"yocto"}),
    ("web/", {SYSTEM}),
    ("apps/", {SYSTEM}),
    ("examples/", {SYSTEM}),
    ("audio/testdata/", {SYSTEM}, (), ("audio/cue", "audio/flac", "audio/hifi", "audio/musicfile", "audio/opusfile",
                                       "audio/vorbisfile")),
    # The APE samples audio/hifi decodes; audio/musicfile reads their headers.
    ("audio/hifi/testdata/", set(), (), ("audio/musicfile",)),
    ("examples/mp-counter/", set(), (), ("apps/miniapp",)),
    ("examples/notes/", set(), (), ("cmd/kario",)),
    ("examples/karioui-notes/", set(), (), ("cmd/kario",)),
    ("examples/imgproc/", set(), (), ("cmd/kario",)),
    ("examples/keepalive-ts/", set(), (), ("cmd/kario",)),
    # Kario Studio's example: its tests and previews (TestRepoApps), its
    # .vscode files and settings (the extension's tests).
    ("examples/studio-tour/", {"ts"}, (), ("cmd/kario",)),
    ("examples/videos/", set(), (), ("programs/mediad",)),
    ("apps/calc/", set(), (), ("cmd/kario",)),
    # kario-jsrt, the runtime of TypeScript apps (C, on QuickJS-ng).
    ("jsrt/src/", {"jsrt", SYSTEM}, ("jsrt",)),
    ("jsrt/CMakeLists.txt", {"jsrt", SYSTEM}, ("jsrt",)),
    ("jsrt/src/languages.h", set(), (), ("tools/tsgen",)),
    ("jsrt/testdata/", set(), (), ("shell",)),
    # The snapshots' baselines: the selftest and the pixel selftest compare.
    ("shell/testdata/snapshots/", {"selftest", "pixel"}),
    # TypeScript: @kario/sdk, the runtime under Node.js, Kario Studio.
    ("sdk/ts/", {"ts"}),
    ("sdk/ts/node/", set(), (), ("jsrt",)),
    ("sdk/ts/ui.d.ts", set(), (), ("tools/tsgen",)),
    ("sdk/ts/node/languages.mjs", set(), (), ("tools/tsgen",)),
    ("ide/", {"ts"}),
    # The C SDK (libphoneui), its C++ sample app, the native module header.
    ("sdk/c/", {"capi", SYSTEM}),
    ("sdk/c/include/", set(), (), ("jsrt", "cmd/kario")),
    ("sdk/rust/kario-native/", set(), ("jsrt/nativetest",)),
    # telephonyd (C++23) and its ModemManager backend's D-Bus test.
    ("telephonyd/src/", {"telephonyd", SYSTEM}),
    ("telephonyd/CMakeLists.txt", {"telephonyd", "mm", SYSTEM}),
    ("telephonyd/sim-network.json", {"telephonyd", SYSTEM}),
    ("telephonyd/apns.json", {"telephonyd", "mm", SYSTEM}),
    ("telephonyd/test/", {"telephonyd"}),
    # svc's test checks the refusals' words against telephonyd's sources (svc/svc_test.go);
    # nfcd's reaches the SIM through the simulated baseband's telephonyd (programs/nfcd/uicc_test.go).
    ("telephonyd/src/", set(), (), ("svc", "programs/nfcd")),
    ("telephonyd/src/uicc*", {"mm"}),
    ("telephonyd/src/mm*", {"mm"}),
    ("telephonyd/src/apn*", {"mm"}),
    # Settings words each apn.set refusal by the literals apn.hpp holds,
    # and the Shell's own refusals by the Shell's catalogs.
    ("telephonyd/src/apn.hpp", set(), (), ("apps/settings",)),
    ("shell/locale/", set(), (), ("apps/settings",)),
    # Which backend --modem picks, and the contract mm_test.py holds it to.
    ("telephonyd/src/backend*", {"mm"}),
    ("telephonyd/src/modem*", {"mm"}),
    ("telephonyd/test/mm_test.py", {"mm"}),
    ("telephonyd/test/mock_mm.py", {"mm"}),
    ("telephonyd/test/Containerfile", {"mm"}),
    # The tester's SMS report, run by mm_test.py against the mock.
    ("telephonyd/phone-sms-diag", {"mm"}),
    # Run by hand; the table it writes (src/emergency_table.hpp) is committed.
    ("telephonyd/emergency_table.py", set()),
    # phone-camerad (C++23, libcamera): package camerad's tests build it.
    ("camerad/", set(), (), ("camerad",)),
    # The renderers; the recipes fetch the crates their lockfiles name.
    ("paint/", {"paint", "pixel"}),
    # Where phone-paint finds its fonts: the pixel baselines are kept per set.
    ("paint/src/canvas.rs", set(), (), ("shell",)),
    # The touch-form lint reads the design's sizes (shell/touchform_test.go).
    ("paint/src/design.rs", set(), (), ("shell",)),
    # The drag tests check the renderer's gesture constants (shell/drag_test.go).
    ("paint/src/gesture.rs", set(), (), ("shell",)),
    ("gui/", {"gui"}),
    ("gui/tests/testdata/", {"gui"}),
    ("paint/Cargo.lock", {"yocto"}),
    ("gui/Cargo.lock", {"yocto"}),
    ("sku/", {"sku"}),
    # factory checks its check ids against sku.py's and its report's fields
    # against 40-testing.md; programs/factorytest plans from factory's SKU.
    ("tools/sku.py", {"sku"}, (), ("factory", "shell")),
    ("docs/40-testing.md", {"docs"}, (), ("factory",)),
    ("factory/testdata/", set(), (), ("programs/factorytest",)),
    ("tools/sku_test.py", {"sku"}),
    ("tools/testdata/", {"sku"}),
    # The factory package reads boards and partition.xml through sku.py
    # (43-phone-partitions.md §8.5).
    ("tools/factorypkg.py", {"sku"}),
    ("tools/factorypkg_test.py", {"sku"}),
    ("tools/slots_test.py", {"sku"}),
    # Where U-Boot keeps the slot (43-phone-partitions.md §5): slots_test.py
    # builds phone-bootctl and runs rauc-bootctl on misc as qemu-uboot.py
    # lays it out; sku_test.py checks the record's place against the
    # bootloader rules' header and what the build takes by the slot keeper.
    ("yocto/meta-phone/recipes-phone/phone-bootctl/", {"sku"}),
    ("yocto/qemu-uboot.py", {"sku"}),
    ("boot/policy/kario_bootpolicy.h", {"sku"}),
    # slots_test.py checks next-boot's bootloader message against the rules'
    # kbp_rescue; the Shell's restart into rescue mode runs phone-bootctl.
    ("boot/policy/kario_bootpolicy.c", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-bootctl/files/bootctl.c", set(), (), ("shell",)),
    ("yocto/meta-phone/recipes-core/images/phone-initramfs.bb", {"sku"}),
    ("yocto/meta-phone/dynamic-layers/rauc/recipes-core/rauc/", {"sku"}),
    ("yocto/meta-phone/dynamic-layers/rauc/recipes-phone/phone-bundle/phone-bundle*.bb", {"sku"}),
    # The initramfs' vbmeta check runs slot-init's open_slot, slot-avb and
    # the build's phone-avb.py (43-phone-partitions.md §7.1).
    ("tools/slot_avb_test.py", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-ota/files/slot-init", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-ota/files/slot-avb", {"sku"}),
    ("yocto/meta-phone/files/phone-avb.py", {"sku"}),
    # tools/sku.py checks a board's [cpu] features against the image check's
    # words; the check's test compares the 6T's with the web test's.
    ("yocto/meta-phone/files/phone-cpu-check.py", {"sku"}),
    ("sku/boards/oneplus-fajita.toml", {"yocto"}),
    ("yocto/meta-phone/recipes-devtools/avbtool/files/", {"sku"}, (), ("ota/avb", "cmd/phone-avb")),
    # Rescue mode's script runs with slot-abl, slot-choose and data-wipe
    # (43-phone-partitions.md §8.4).
    ("tools/rescue_test.py", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-ota/files/rescue", {"sku"}),
    # It also reads the Shell's copy of each language the system offers.
    ("i18n/languages.json", {"sku"}),
    # Rescue mode's Chinese glyphs: the generator's tests read the Chinese
    # catalogs and the recipe; phone-rescue's tests run the generator.
    ("tools/rescuefont.py", {"sku"}, (), ("cmd/phone-rescue",)),
    ("tools/rescuefont_test.py", {"sku"}),
    ("cmd/phone-rescue/locale/", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-rescue-font/", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-ota/files/slot-choose", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-wipe/files/data-wipe", {"sku"}),
    ("tools/phone-chroot/", {"sku"}),
    # yocto/qemu-ota-delta.sh labels its builds with what it says.
    ("tools/phone-chroot/tree-note.sh", {"yocto"}),
    ("tools/phone_chroot_test.py", {"sku"}),
    # The kit stages the perf gate's sequence and runs host.sh; the comparison
    # with Android drives the kit (40-testing.md §9).
    ("tools/perf/", {"sku"}),
    ("tools/perf_gc_test.py", {"sku"}),
    ("tools/perf_idle_test.py", {"sku"}),
    ("tools/android-compare/", {"sku"}),
    ("tools/android_compare_test.py", {"sku"}),
    # The Yocto layer: static checks only (no image build in CI); the update
    # applier's tests run five of its scripts, the wipe's tests its script.
    ("yocto/", {"yocto"}),
    # yocto/soak-boot-test.py judges the limits on a measured run.
    ("yocto/testdata/", {"yocto"}),
    # A machine's PHONE_AUDIO_* are its board's [audio] (tools/sku.py checks).
    ("yocto/meta-phone/conf/machine/", {"sku"}),
    # The kario-bsp commit make sku-check fetches and checks the 6T's
    # machine in (scripts/kario-bsp.py).
    ("yocto/kas/phone-fajita.yml", {"sku"}),
    ("yocto/meta-phone/dynamic-layers/rauc/recipes-phone/phone-bundle/files/", set(), (), ("cmd/phone-ota-delta",)),
    # tools/slots_test.py runs the boot state's reader and writers too, and
    # ota/bootstate holds its Format to what slot-choose writes and reads
    # the data check's record slot-abl writes (data_told); the Shell's copy
    # of the language is read back with slot-abl's persist_lang.
    ("yocto/meta-phone/recipes-phone/phone-ota/files/slot-choose", {"sku"}, (), ("cmd/phone-ota-delta", "ota/bootstate")),
    ("yocto/meta-phone/recipes-phone/phone-ota/files/slot-abl", {"sku"}, (), ("ota/bootstate", "shell")),
    ("yocto/meta-phone/recipes-phone/phone-ota/files/rauc-boot", {"sku"}, (), ("cmd/phone-ota-delta",)),
    ("yocto/meta-phone/recipes-phone/phone-ota/files/slot-init", set(), (), ("cmd/phone-ota-delta",)),
    ("yocto/meta-phone/recipes-phone/phone-wipe/files/data-wipe", set(), (), ("wipe",)),
    # The Shell's own services in the selftest take their units' places for
    # the kernel's OOM killer (programs/shellcmd's serviceOOMScores).
    ("yocto/meta-phone/recipes-phone/*.service", set(), (), ("programs/shellcmd",)),
    # jsrt's TestFetchSystemCAs: phone-fw brings kario-jsrt into every image,
    # kario-jsrt the system's CAs.
    ("yocto/meta-phone/recipes-phone/kario-jsrt/kario-jsrt_0.1.bb", set(), (), ("jsrt",)),
    ("yocto/meta-phone/recipes-phone/phone-fw/phone-fw_0.1.bb", set(), (), ("jsrt",)),
    ("tools/gomodinc.py", {"yocto"}),
    ("tools/gomodinc_test.py", {"yocto"}),
    # The kernel contract's checker: the checks job (every run) runs its test.
    ("tools/kernel-contract.py", set()),
    ("tools/kernel_contract_test.py", set()),
    ("tools/testdata/kernel-contract/", set()),
    # Mixer paths to UCM (20-audio.md §10): the checks job runs its test.
    ("tools/ucm-from-mixer.py", set()),
    ("tools/ucm_from_mixer_test.py", set()),
    ("tools/testdata/ucm-from-mixer/", set()),
    ("tools/cratesinc.py", {"yocto"}),
    # Run by hand; what they write is committed and checked where it is used.
    ("tools/icons.py", set()),
    ("tools/samples.py", set()),
    ("tools/samples.json", set()),
    ("tools/strokes-from-cnchar.py", set()),
    ("tools/imedict/", set()),
    # A module of its own (documentation snapshots), outside ./...
    ("tools/snap2png/", set()),
    # The web view builds in a container (make webview-dev), not in CI;
    # the Shell's web view tests read its view bounds and compile their test.
    ("webview/", set()),
    ("webview/bounds.h", set(), (), ("shell",)),
    ("webview/bounds_test.c", set(), (), ("shell",)),
]
# Go source that other packages' tests read as files rather than import:
# tools/tsgen writes the TypeScript types from package ui's declarations;
# cmd/kario's tests build the calendar, a TypeScript app whose directory is
# also the Go package of its fuzz target.
SOURCE_READERS = [("ui/", ("tools/tsgen",)), ("apps/calendar/", ("cmd/kario",))]
# The Node.js runtime of TypeScript apps and the packages whose tests start
# it (patterns as in RULES): a change to them, Go source too, runs those
# tests again on the newest Node.js major, the go job's being on the oldest
# kario supports. embed.go writes the runtime out, has node's options and
# builds the addon the runtime loads native modules through, with
# kario_native.h.
NODE_RUNTIME = ("sdk/ts/node/", "sdk/ts/embed.go", "sdk/c/include/kario_native.h", "jsrt/", "cmd/kario/")

SHEBANG = re.compile(rb"^#!\s*\S*(?:/|env\s+)(?:sh|bash|dash|ksh)\b")
JS_EXT = {".js", ".mjs", ".cjs", ".jsx", ".ts", ".tsx", ".mts", ".cts", ".html", ".htm", ".vue"}
SAFE_PKG = re.compile(r"^[A-Za-z0-9_.+~/-]+$")


def matches(pattern, path):
    if pattern.endswith("/"):
        return path.startswith(pattern)
    if "*" in pattern:
        return fnmatch.fnmatchcase(path, pattern)
    return path == pattern


def rel_of(module, importpath):
    if importpath == module:
        return "."
    if importpath.startswith(module + "/"):
        return importpath[len(module) + 1:]
    return None


class GoGraph:
    """The root module's packages (by directory): what each imports, what
    its tests import, the files it embeds; from go list -json."""

    def __init__(self, packages):
        self.pkgs = packages
        self.embeds = {}
        for d, p in packages.items():
            for e in p["embeds"]:
                self.embeds.setdefault(os.path.normpath(os.path.join(d, e)), d)

    @classmethod
    def parse(cls, module, text):
        dec, i, pkgs = json.JSONDecoder(), 0, {}
        while True:
            while i < len(text) and text[i].isspace():
                i += 1
            if i >= len(text):
                break
            obj, i = dec.raw_decode(text, i)
            d = rel_of(module, obj.get("ImportPath", ""))
            if d is None:
                continue

            def local(key):
                return {r for r in (rel_of(module, x) for x in obj.get(key) or []) if r is not None}

            pkgs[d] = {"imports": local("Imports"),
                       "test_imports": local("TestImports") | local("XTestImports"),
                       "embeds": set(sum((obj.get(k) or [] for k in ("EmbedFiles", "TestEmbedFiles",
                                                                       "XTestEmbedFiles")), []))}
        return cls(pkgs)

    @classmethod
    def load(cls, root):
        vendored = os.path.isfile(os.path.join(root, "vendor", "modules.txt"))
        env = dict(os.environ, GOPROXY="off", GOFLAGS="-mod=vendor" if vendored else "-mod=readonly")
        out = subprocess.run(["go", "list", "-e", "-json=ImportPath,Imports,TestImports,XTestImports,EmbedFiles,"
                              "TestEmbedFiles,XTestEmbedFiles", "./..."],
                             cwd=root, env=env, capture_output=True, text=True, check=True).stdout
        return cls.parse(read_module(root), out)

    def tested_by(self, seeds):
        """The packages whose tests depend on a seed: its importers, theirs
        and so on, and the packages whose tests import one of those."""
        rev = {}
        for d, p in self.pkgs.items():
            for i in p["imports"]:
                rev.setdefault(i, set()).add(d)
        reach, stack = set(seeds), list(seeds)
        while stack:
            for d in rev.get(stack.pop(), ()):
                if d not in reach:
                    reach.add(d)
                    stack.append(d)
        return {d for d, p in self.pkgs.items() if d in reach or p["test_imports"] & reach}

    def programs(self):
        """The packages make build links."""
        seen, stack = set(), [d for d in self.pkgs if d.startswith(PROGRAM_ROOTS)]
        while stack:
            d = stack.pop()
            if d not in seen:
                seen.add(d)
                stack.extend(i for i in self.pkgs[d]["imports"] if i in self.pkgs)
        return seen

    def owner(self, path, ancestors):
        """The package a file other than Go source belongs to: the one that
        embeds it or has its sources beside it; with ancestors, the closest
        package above it."""
        if path in self.embeds:
            return self.embeds[path]
        d = os.path.dirname(path) or "."
        if d in self.pkgs:
            return d
        while ancestors and d != ".":
            d = os.path.dirname(d) or "."
            if d in self.pkgs:
                return d
        return None


def read_module(root):
    with open(os.path.join(root, "go.mod"), encoding="utf-8") as f:
        for line in f:
            if line.startswith("module "):
                return line.split()[1]
    raise SystemExit("ci-plan: no module line in go.mod")


class Repo:
    """The tree planned: the working tree (head None) or a commit."""

    def __init__(self, root, head=None):
        self.root, self.head = root, head
        self._files = None
        self._set = None
        self._batch = None

    def git(self, *args):
        return subprocess.run(["git", "-C", self.root, *args], capture_output=True, check=True).stdout

    def files(self):
        if self._files is None:
            if self.head:
                out = self.git("ls-tree", "-r", "-z", "--name-only", self.head)
            else:
                out = self.git("ls-files", "-z", "--cached", "--others", "--exclude-standard")
            self._files = sorted({f for f in out.decode("utf-8", "surrogateescape").split("\0") if f})
            self._set = set(self._files)
        return self._files

    def exists(self, path):
        if self.head:
            self.files()
            return path in self._set
        return os.path.isfile(os.path.join(self.root, path))

    def head_bytes(self, path, n=128):
        if not self.head:
            try:
                with open(os.path.join(self.root, path), "rb") as f:
                    return f.read(n)
            except OSError:
                return b""
        if self._batch is None:
            self._batch = subprocess.Popen(["git", "-C", self.root, "cat-file", "--batch"],
                                           stdin=subprocess.PIPE, stdout=subprocess.PIPE)
        self._batch.stdin.write(f"{self.head}:{path}\n".encode("utf-8", "surrogateescape"))
        self._batch.stdin.flush()
        header = self._batch.stdout.readline().split()
        if len(header) != 3:
            return b""
        data = self._batch.stdout.read(int(header[2]) + 1)
        return data[:n] if header[1] == b"blob" else b""


def is_shell(repo, path):
    return path.endswith(".sh") or bool(SHEBANG.match(repo.head_bytes(path)))


def tsproject(repo, path):
    """A file of a TypeScript project (below a directory with a tsconfig.json)."""
    d = os.path.dirname(path)
    while d:
        if repo.exists(d + "/tsconfig.json"):
            return True
        d = os.path.dirname(d)
    return False


def changed_files(root, base, head):
    """The merge base and (status, path) of every file changed since it;
    deleted and renamed files under their old path too."""

    def git(*args):
        return subprocess.run(["git", "-C", root, *args], capture_output=True, check=True).stdout

    mb = git("merge-base", base, head or "HEAD").decode().strip()
    parts = git("diff", "--name-status", "--no-renames", "-z", mb, *([head] if head else [])) \
        .decode("utf-8", "surrogateescape").split("\0")
    out = [(parts[i][0], parts[i + 1]) for i in range(0, len(parts) - 1, 2)]
    if not head:
        untracked = git("ls-files", "-z", "--others", "--exclude-standard").decode("utf-8", "surrogateescape")
        out += [("A", f) for f in untracked.split("\0") if f]
    return mb, out


class Plan:
    def __init__(self, files):
        self.files = files
        self.all = False
        self.reason = ""
        self.areas = {a: False for a in AREAS}
        self.why = {a: [] for a in AREAS}
        self.go_packages, self.go_make, self.go_files = [], [], []
        self.shell_scripts, self.shell_scripts_new = [], []
        self.codeql, self.infra, self.unknown, self.notes = [], [], [], []

    def mark(self, area, path):
        self.areas[area] = True
        if len(self.why[area]) < 3 and path not in self.why[area]:
            self.why[area].append(path)

    def race_clean(self):
        if self.go_packages == ["./..."]:
            return list(RACE_PKGS)
        return [p for p in RACE_PKGS if p in self.go_packages]

    def race_packages(self):
        return [p for p in self.race_clean() if p != SHELL_PKG]

    def race(self):
        return bool(self.race_packages())

    def race_shell(self):
        return SHELL_PKG in self.race_clean()

    def sanitize(self):
        return self.go_packages == ["./..."] or SANITIZE_PKG in self.go_packages

    def jobs(self, event):
        jobs = set(ALWAYS) | {JOB[a] for a, on in self.areas.items() if on}
        if self.race():
            jobs.add(RACE)
        if self.race_shell():
            jobs.add(RACE_SHELL)
        if self.sanitize():
            jobs.add(SANITIZE)
        if event == "pull_request":
            jobs.add("dco")
        return sorted(jobs)

    def outputs(self, event):
        out = {"all": str(self.all).lower()}
        out.update({a: str(on).lower() for a, on in self.areas.items()})
        out["race"] = str(self.race()).lower()
        out["race_packages"] = " ".join(self.race_packages())
        out["race_shell"] = str(self.race_shell()).lower()
        out["jsrt_sanitize"] = str(self.sanitize()).lower()
        out["go_packages"] = " ".join(self.go_packages)
        out["go_make"] = " ".join(self.go_make)
        out["go_files"] = "\n".join(self.go_files)
        out["shell_scripts"] = "\n".join(self.shell_scripts)
        out["shell_scripts_new"] = "\n".join(self.shell_scripts_new)
        out["codeql"] = json.dumps(self.codeql)
        out["jobs"] = json.dumps(self.jobs(event))
        return out


def codeql_language(path):
    if path.startswith("vendor/"):
        return None
    if path.endswith(".go") or path in ("go.mod", "go.sum"):
        return "go"
    if os.path.splitext(path)[1] in JS_EXT:
        return "javascript-typescript"
    if re.fullmatch(r"\.github/workflows/[^/]+\.ya?ml", path) or os.path.basename(path) in ("action.yml", "action.yaml"):
        return "actions"
    return None


def plan(files, repo, graph, event="", full=False):
    """The plan for (status, path) changes. graph is a GoGraph, or None when
    go list is not available: then any Go change tests ./..."""
    p = Plan(files)
    nested = {os.path.dirname(f) for f in repo.files() if f.endswith("/go.mod")}
    seeds, tests, system = {}, set(), []
    go_everything = False
    for status, path in files:
        if "\n" in path or "\r" in path:
            p.unknown.append(path.replace("\n", "\\n").replace("\r", "\\r"))
            continue
        infra = any(matches(i, path) for i in INFRA)
        if infra:
            p.infra.append(path)
        lang = codeql_language(path)
        if lang and lang not in p.codeql:
            p.codeql.append(lang)
        if path.startswith(".github/workflows/"):
            p.mark("workflows", path)
        if any(matches(n, path) for n in NODE_RUNTIME):
            p.mark("node", path)
        if status != "D" and not path.startswith("vendor/") and is_shell(repo, path):
            p.shell_scripts.append(path)
            if status == "A":
                p.shell_scripts_new.append(path)
        parts = path.split("/")
        testdata = parts.index("testdata") if "testdata" in parts[:-1] else -1
        for prefix, readers in SOURCE_READERS:
            if path.startswith(prefix):
                tests.update(readers)
        if path.endswith(".go"):
            if status != "D" and not path.startswith("vendor/"):
                p.go_files.append(path)
            d = os.path.dirname(path) or "."
            if path.startswith("vendor/") or any(d == m or d.startswith(m + "/") for m in nested):
                continue
            p.mark("go", path)
            if graph is None:
                go_everything = True
            elif testdata >= 0:
                tests.add("/".join(parts[:testdata]) or ".")
            elif path.endswith("_test.go"):
                tests.add(d)
            else:
                seeds.setdefault(d, path)
            continue
        known = infra
        for rule in RULES:
            pattern, areas = rule[0], rule[1]
            if (testdata >= 0 and "testdata" not in pattern) or not matches(pattern, path):
                continue
            known = True
            for a in areas:
                if a == SYSTEM:
                    system.append(path)
                else:
                    p.mark(a, path)
            rseeds, rtests = (rule[2] if len(rule) > 2 else ()), (rule[3] if len(rule) > 3 else ())
            for s in rseeds:
                seeds.setdefault(s, path)
            tests.update(rtests)
            if rseeds or rtests:
                p.mark("go", path)
        if not path.startswith("vendor/") and tsproject(repo, path):
            p.mark("ts", path)
            known = True
        if graph is not None and not path.startswith("vendor/"):
            owner = graph.owner(path, ancestors=not known)
            if testdata >= 0 and owner is None:
                owner = graph.owner("/".join(parts[:testdata]) + "/x", ancestors=True)
            if owner is not None:
                known = True
                p.mark("go", path)
                if testdata >= 0:
                    tests.add(owner)
                else:
                    seeds.setdefault(owner, path)
        if not known:
            p.unknown.append(path)
    if full or event in FULL_EVENTS:
        p.reason = "--all" if full and event not in FULL_EVENTS else f"a {event} event runs everything"
    elif p.infra:
        p.reason = "the build itself changed"
    elif p.unknown:
        p.reason = "a file no rule knows changed"
    if p.reason:
        return everything(p, repo)
    if go_everything:
        p.go_packages = ["./..."]
        p.notes.append("go list was not available: every Go package is tested")
    elif graph is not None:
        programs = graph.programs()
        system += [f for d, f in sorted(seeds.items()) if d in programs]
        if system:
            tests.update(SYSTEM_TESTS)
        pkgs = (graph.tested_by(set(seeds)) | tests) & set(graph.pkgs)
        if pkgs == set(graph.pkgs):
            p.go_packages = ["./..."]
        else:
            p.go_packages = ["./" + d if d != "." else "." for d in sorted(pkgs)]
        if any(not SAFE_PKG.match(x) for x in p.go_packages):
            p.go_packages = ["./..."]
            p.notes.append("a package path with unusual characters: every Go package is tested")
        p.go_make = [t for t, users in GO_MAKE.items() if pkgs & set(users) or p.go_packages == ["./..."]]
    for f in system:
        for a in SYSTEM_AREAS:
            p.mark(a, f)
    if p.areas["jsrt"] and "jsrt" not in p.go_make:
        p.go_make.insert(0, "jsrt")
    p.areas["go"] = bool(p.go_packages)
    if not p.areas["go"]:
        p.why["go"] = []
    p.codeql.sort()
    return p


def everything(p, repo):
    p.all = True
    for a in AREAS:
        p.areas[a] = True
    p.go_packages = ["./..."]
    p.go_make = list(GO_MAKE)
    p.codeql = ["actions", "go", "javascript-typescript"]
    code = [f for f in repo.files() if not f.startswith("vendor/")]
    p.go_files = [f for f in code if f.endswith(".go")]
    p.shell_scripts = [f for f in code if is_shell(repo, f)]
    scripts = set(p.shell_scripts)
    p.shell_scripts_new = [path for status, path in p.files if status == "A" and path in scripts]
    return p


def write_outputs(f, outputs):
    for k, v in outputs.items():
        if "\n" in v:
            delim = "EOF_" + uuid.uuid4().hex
            f.write(f"{k}<<{delim}\n{v}\n{delim}\n")
        else:
            f.write(f"{k}={v}\n")


def md(s):
    return s.replace("|", "\\|").replace("`", "'").replace("<", "&lt;")


COMMANDS = {
    "go": "make {go_make}; go vet -composites=false {pkgs}; go test {pkgs}; "
          "go test -race on those of them in RACE_PKGS (all but " + " ".join(sorted(RACE_LEFT_OUT)) + "); "
          "with ./jsrt among them make jsrt-asan jsrt-tsan",
    "selftest": "make selftest",
    "cts": "make cts",
    "pixel": "make pixel-selftest PIXEL_NO_BASELINES=1",
    "telephonyd": "make telephonyd",
    "mm": "make mm-selftest",
    "capi": "make capi",
    "jsrt": "make jsrt (the go job builds it, and its tests must not skip)",
    "paint": "cd paint && cargo clippy --locked --all-targets && cargo test --release --locked",
    "gui": "cd gui && cargo clippy --locked --all-targets && cargo test --release --locked",
    "ts": "cd ide/vscode && npm ci && npm test; then tsc -p for each tsconfig.json project",
    "node": "with the newest Node.js major first on PATH: go test -run 'Node|Fetch' ./jsrt && go test ./cmd/kario",
    "sku": "make sku-check",
    "yocto": "python3 scripts/yocto-check.py && python3 yocto/bringup-awake-test.py && python3 yocto/fajita-flash-test.py && python3 yocto/modsig-test.py && make bsp-fetch && KARIO_BSP_LAYERS=$(python3 scripts/kario-bsp.py layers build/kario-bsp) python3 yocto/svcusers-test.py && python3 yocto/gpu-check-test.py && python3 yocto/cpu-check-test.py && KARIO_BSP_LAYERS=$(python3 scripts/kario-bsp.py layers build/kario-bsp) python3 yocto/initramfs-firmware-test.py && python3 yocto/verity-pad-test.py && python3 yocto/super-test.py && python3 yocto/avb-test.py && python3 yocto/qemu-ota-delta-test.py && python3 yocto/gui-compare-test.py && python3 yocto/qemu-gui-drive-test.py && python3 yocto/selftest-plan-test.py && python3 yocto/qemu-selftest-test.py && python3 yocto/qemu-buttons-test.py && python3 yocto/qemu-console-test.py && python3 yocto/btvirt-test.py && python3 yocto/mm-loc-unlock-test.py && python3 yocto/qemu-rescue-test.py && python3 yocto/qemu-uboot-test.py && KARIO_BSP_LAYERS=$(python3 scripts/kario-bsp.py layers build/kario-bsp) python3 yocto/fajita-uboot-test.py",
    "docs": "python3 scripts/docs-links.py docs && python3 scripts/docs-en-check.py",
    "workflows": "actionlint",
}


def summary(p, event, base, head):
    span = f" ({base[:12]}...{head[:12] if head else 'working tree'})" if base else ""
    n = len(p.files)
    lines = ["### CI plan", "", f"Event: {event or 'local'}; {n} file{'' if n == 1 else 's'} changed{span}."]
    if p.all:
        lines.append(f"**Everything runs**: {p.reason}.")
        for title, items in (("build files", p.infra), ("files no rule knows", p.unknown)):
            if items:
                more = f" and {len(items) - 10} more" if len(items) > 10 else ""
                lines.append(f"- {title}: " + ", ".join(f"`{md(x)}`" for x in items[:10]) + more)
    elif not any(p.areas.values()):
        lines.append("Only the repository checks and the libFuzzer seed replay run: "
                     "nothing a build or test covers changed.")
    elif [a for a, on in p.areas.items() if on] == ["docs"]:
        lines.append("Only documents changed: the repository checks and the libFuzzer seed replay run, "
                     "no other build or test.")
    lines += ["", "| Area | Runs | Why (a few of the files) |", "|------|------|------|"]
    for a in AREAS:
        why = "" if p.all else ", ".join(f"`{md(x)}`" for x in p.why[a])
        lines.append(f"| {a} | {'yes' if p.areas[a] else 'no'} | {why} |")
    lines.append("")
    if p.areas["go"]:
        n = "all" if p.go_packages == ["./..."] else len(p.go_packages)
        shown = " ".join(p.go_packages[:40]) + (" ..." if len(p.go_packages) > 40 else "")
        lines.append(f"Go packages ({n}): `{md(shown)}`")
        if p.go_make:
            lines.append(f"Built first for their tests: `make {' '.join(p.go_make)}`")
    if p.codeql:
        lines.append(f"CodeQL languages: {', '.join(p.codeql)}")
    lines += [f"Note: {n}" for n in p.notes]
    lines += ["", "The same on your machine (after `make vendor`):", ""]
    for a in AREAS:
        if p.areas[a]:
            cmd = COMMANDS[a].format(go_make=" ".join(p.go_make), pkgs=" ".join(p.go_packages))
            lines.append(f"- {a}: `{md(cmd)}`")
    lines.append("- always: the repository checks make test runs (scripts/no-chinese.py, scripts/i18n-check.py, "
                 "scripts/const-check.py, scripts/license-check.py, scripts/docs-links.py, scripts/docs-en-check.py, "
                 "scripts/binary-check.py, scripts/statefile-check.py, tools/gomodinc.py --check), gofmt, "
                 "shellcheck; `make bootpolicy-test`; `make fuzz-libfuzzer-replay` (clang 19)")
    return "\n".join(lines) + "\n"


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--base", default="origin/main")
    ap.add_argument("--head")
    ap.add_argument("--event", default="")
    ap.add_argument("--all", action="store_true")
    ap.add_argument("--files-from")
    ap.add_argument("--github-output")
    ap.add_argument("--summary")
    ap.add_argument("--repo", default=ROOT)
    args = ap.parse_args(argv)
    repo = Repo(args.repo, args.head)
    base, files = "", []
    full = args.all
    if args.files_from:
        with open(args.files_from, encoding="utf-8") as f:
            files = [tuple(line.rstrip("\n").split("\t", 1)) if "\t" in line else ("M", line.strip())
                     for line in f if line.strip()]
    elif args.event not in FULL_EVENTS and not full:
        try:
            base, files = changed_files(args.repo, args.base, args.head)
        except subprocess.CalledProcessError as e:
            print(f"ci-plan: git failed ({e.stderr.decode(errors='replace').strip()}): planning everything",
                  file=sys.stderr)
            full = True
    graph = None
    if files and not full:
        try:
            graph = GoGraph.load(args.repo)
        except (OSError, subprocess.CalledProcessError, ValueError) as e:
            print(f"ci-plan: go list failed ({e}): every Go package is tested", file=sys.stderr)
    p = plan(files, repo, graph, args.event, full)
    outputs = p.outputs(args.event)
    text = summary(p, args.event, base, args.head)
    if args.github_output:
        with open(args.github_output, "a", encoding="utf-8") as f:
            write_outputs(f, outputs)
    else:
        write_outputs(sys.stdout, outputs)
        print()
    if args.summary:
        with open(args.summary, "a", encoding="utf-8") as f:
            f.write(text)
    print(text, end="")
    return 0


if __name__ == "__main__":
    sys.exit(main())
