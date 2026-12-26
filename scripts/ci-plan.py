#!/usr/bin/env python3
"""What CI runs for a change (.github/workflows/ci.yml, docs/38-contributing.md).

The files changed between a base and a head map to areas, each area to a
job or a step of one. The Go packages tested are those changed and every
package whose tests depend on them (go list); a change to what make build
stages for the selftest runs the selftest, the compatibility run, the
pixel selftest and the Shell's end-to-end tests. A file no rule knows, or
one of the build's own (Makefile, go.mod, go.sum, scripts/, .github/ but its
issue forms), runs everything; so do pushes to main, the nightly run and --all.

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

AREAS = ["go", "selftest", "cts", "pixel", "telephonyd", "mm", "websandbox", "capi", "jsrt", "paint", "gui", "ts",
         "node", "tutorials", "sku", "yocto", "docs", "workflows"]
# The job of ci.yml each area needs; docs and workflows are steps of checks.
JOB = {"go": "go", "selftest": "selftest", "cts": "selftest", "pixel": "pixel", "telephonyd": "telephonyd",
       "mm": "mm", "websandbox": "web-sandbox", "capi": "capi", "jsrt": "go", "paint": "paint", "gui": "gui",
       "ts": "ts", "node": "node-newest", "tutorials": "tutorials", "sku": "sku", "yocto": "yocto", "docs": "checks",
       "workflows": "checks"}
# The go job runs the packages' tests but the shell's, which GO_SHELL runs in
# two parts on runners of their own (ci.yml's SHELL_PART1).
GO_SHELL = "go-shell"
# The jobs running these packages' tests again under -race, those of them the
# go jobs run: the shell's in RACE_SHELL, the others in RACE, each on a runner
# of its own. Every package with tests is race-clean or in RACE_LEFT_OUT,
# which says why not (docs/40-testing.md §7).
RACE = "race"
RACE_SHELL = "race-shell"
SHELL_PKG = "./shell"
RACE_PKGS = (
    "./account", "./adscan", "./antitheft", "./appnet", "./appreview", "./apps/browser", "./apps/calendar", "./apps/cards", "./apps/clock", "./apps/contacts",
    "./apps/dialer", "./apps/gallery", "./apps/messages", "./apps/miniapp", "./apps/music", "./apps/settings",
    "./apps/settings/guide", "./apps/snake", "./apps/store", "./apps/weather", "./appstore", "./audio", "./audio/amr", "./audio/cue",
    "./audio/dsd", "./audio/flac", "./audio/hifi", "./audio/internal/opusdec", "./audio/internal/textenc",
    "./audio/musicfile", "./audio/opusfile", "./audio/route", "./audio/tags", "./audio/tts", "./audio/ucm",
    "./audio/voice", "./audio/vorbisfile", "./backup", "./boardprobe", "./caldav", "./camerad", "./canvas",
    "./carddav", "./cmd/kario", "./cmd/phone-applet-testhost", "./cmd/phone-avb", "./cmd/phone-chatsrv", "./cmd/phone-ota-delta", "./cmd/phone-pkg", "./cmd/phone-pushgw",
    "./cmd/phone-rescue", "./cmd/phone-storesrv", "./cmd/phone-super", "./contacts", "./cryptbench", "./cts", "./cts/probe", "./datacrypt", "./devctl", "./examples/chat-sample", "./examples/notes",
    "./examples/pay-sample", "./examples/websites", "./factory", "./family", "./gm", "./hal",
    "./hal/backlight", "./hal/fingerprint", "./hal/input", "./hal/lastboot", "./hal/led", "./hal/nfc", "./hal/pm",
    "./hal/power", "./hal/powerlog", "./hal/rtc", "./hal/se", "./hal/se/testhost", "./hal/se/tsm", "./hal/sensor", "./hal/usbgadget",
    "./hal/usbhost", "./hal/vibrator",
    "./i18n", "./i18n/i18ntest", "./ime", "./jsrt", "./keyset", "./keystore", "./keystore/ta", "./keystore/ta/tatest", "./licence", "./location", "./media", "./media/codecs", "./media/decoder", "./media/imgfmt", "./media/jpegscale", "./media/qrscan",
    "./media/testmedia", "./media/thumbhash",
    "./metered", "./mms", "./netclock", "./netfw", "./obex", "./obex/btphone", "./ota", "./ota/avb", "./ota/bootstate", "./ota/delta",
    "./ota/delta/bsdiff", "./ota/delta/ext4", "./ota/delta/squashfs", "./ota/delta/xz", "./ota/lp", "./ota/verity", "./pay",
    "./pay/merchant", "./phonenum",
    "./pkg", "./programs/abcopycmd", "./programs/audiod", "./programs/btbridge", "./programs/camerastart", "./programs/chargercmd",
    "./programs/clockcmd", "./programs/datakeyscmd", "./programs/decoderstart",
    "./programs/devcmd", "./programs/displayd", "./programs/factorytest", "./programs/imed", "./programs/keystored",
    "./programs/lastbootcmd", "./programs/mediad", "./programs/nfcd", "./programs/nfcnetlink", "./programs/oemunlockcmd",
    "./programs/powerlogcmd",
    "./programs/pushd", "./programs/shellcmd", "./programs/smsd", "./programs/statecutcmd", "./programs/usbshared", "./push",
    "./pushgw", "./rtnl", "./sandbox",
    "./sdk", "./sdk/sdktest", "./sdk/ts", "./sdwatch", "./shell", "./smsbackup", "./statefile", "./statefile/statefiletest", "./storedev", "./subproc", "./svc", "./switchrecv",
    "./tools/adlist", "./tools/cfuzz", "./tools/covflush", "./tools/prebuilt", "./tools/tsgen", "./ui", "./usbshare", "./usbshare/mtp",
    "./vpn", "./web/formatpage", "./web/reader", "./web/smooth", "./web/videopages", "./wipe", "./wire", "./wire/rpcfuzz",
)
RACE_LEFT_OUT = {}
# -race turns on checkptr in every package; opus-go (libopus translated to Go)
# keeps each C pointer in a uintptr, which checkptr refuses at the first access
# of any encoder or decoder whether the memory is live or not, so the race jobs
# (ci.yml's RACE_GCFLAGS, make race) turn it off for opus-go alone.
RACE_GCFLAGS = "github.com/kazzmir/opus-go/...=-d=checkptr=0"
# The job running kario-jsrt's tests again against its builds with
# AddressSanitizer and UBSan and with ThreadSanitizer, when the go job runs
# them (docs/40-testing.md §8).
SANITIZE, SANITIZE_PKG = "jsrt-sanitize", "./jsrt"
# The jobs every run has, whatever changed: the repository checks, and each
# libFuzzer target over its committed seeds (docs/17-app-sandbox.md §9.2).
ALWAYS = ("checks", "libfuzzer-replay")
FULL_EVENTS = {"push", "schedule", "workflow_dispatch", "merge_group"}
# Every job's apt step runs scripts/ci-apt.sh: a change below scripts/ runs
# them all.
INFRA = ("Makefile", "go.mod", "go.sum", "scripts/", ".github/")
# What of .github/ GitHub shows people and CI never reads: the issue forms.
NOT_INFRA = (".github/ISSUE_TEMPLATE/",)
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
    "jsrt": ("jsrt", "apps/miniapp", "appreview", "cmd/kario", "shell"),
    "native-example": ("shell",),
    "telephonyd": ("shell", "programs/nfcd"),
    "capi": ("shell",),
    # phone-amrenc, against the runner's libopencore-amrnb-dev: its tests
    # and the recordings' decoded through FFmpeg (PHONE_AMRENC_REQUIRE).
    "amrenc": ("audio/amr", "audio/hifi"),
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
    # The issue forms, and the release key's line the owner commits
    # (docs/38-contributing.md §12): the checks job's release_test reads both.
    (".github/ISSUE_TEMPLATE/", {"docs"}),
    ("allowed_signers", {"docs"}),
    # The bootloader's rules: the checks job (every run) runs make bootpolicy-test;
    # the emulator's U-Boot builds them in, and the yocto job's
    # qemu-uboot-test.py checks the records it writes for them against them.
    ("boot/policy/", {"yocto"}),
    ("docs/22-developer-api.md", {"docs"}, (), ("shell",)),
    ("docs/23-renderer-protocol.md", {"docs"}, (), ("shell",)),
    # The Mermaid kinds and the small screens' table, against the bundle.
    ("docs/14-tui-route-and-app-framework.md", {"docs"}, (), ("shell",)),
    ("docs/en/14-tui-route-and-app-framework.md", {"docs"}, (), ("shell",)),
    ("docs/en/22-developer-api.md", {"docs"}, (), ("shell",)),
    # Every built-in diagram fits the bar phones' 32 columns (shell/builtindocs_test.go).
    ("docs/34-app-tutorial.md", {"docs"}, (), ("shell",)),
    ("docs/en/34-app-tutorial.md", {"docs"}, (), ("shell",)),
    ("apps/miniapp/programs/notice/", set(), (), ("shell",)),
    (".gitignore", set()),
    # What scripts/stage.sh installs for the selftest besides the Go programs.
    ("brand.json", {SYSTEM}),
    ("icons/", {SYSTEM}),
    ("profile.d/", {SYSTEM}),
    ("bench/", {SYSTEM}),
    # make build's licences file, which the selftest opens a text of, from
    # the licence files of the modules phone-fw's recipe names.
    ("yocto/meta-phone/files/phone-licenses.py", {SYSTEM}),
    ("yocto/meta-phone/recipes-phone/phone-fw/phone-fw-licenses.inc", {SYSTEM}),
    # yocto/qemu-console-test.py drives bench.py's semantic route over the
    # Shell's screens as the text baselines have them.
    ("bench/bench.py", {"yocto"}),
    ("shell/testdata/snapshots/text/bar-qwerty/", {"yocto"}),
    ("web/", {SYSTEM}),
    ("apps/", {SYSTEM}),
    ("examples/", {SYSTEM}),
    ("audio/testdata/", {SYSTEM}, (), ("audio/cue", "audio/flac", "audio/hifi", "audio/musicfile", "audio/opusfile",
                                       "audio/vorbisfile")),
    # The APE samples audio/hifi decodes; audio/musicfile reads their headers;
    # programs/audiod plays one through the decoders' launcher.
    ("audio/hifi/testdata/", set(), (), ("audio/musicfile", "programs/audiod")),
    # phone-audiod's voice: the image builds it (phone-tts-pico's recipe);
    # audio/tts's tests run it where make tts-pico built it.
    ("audio/tts/pico/", {"yocto"}, (), ("audio/tts",)),
    # The AMR-NB encoder: the image builds it (phone-amrenc's recipe);
    # audio/amr's and audio/hifi's tests run it where make amrenc built it.
    ("audio/amr/amrenc/", {"yocto"}, (), ("audio/amr", "audio/hifi")),
    # phone-audiod's MIDI synthesizer: the image builds it (phone-midi's
    # recipe, on Sonivox's); audio/hifi's tests run it where make midi
    # built it.
    ("audio/midi/", {"yocto"}, (), ("audio/hifi",)),
    # Kario's patches to Sonivox (its ringtone parsers, a file's read
    # position), which make midi applies as Yocto's sonivox recipe does.
    ("yocto/meta-phone/recipes-multimedia/sonivox/files/", {"yocto"}, (), ("audio/hifi",)),
    ("examples/mp-counter/", set(), (), ("apps/miniapp",)),
    ("examples/notes/", set(), (), ("cmd/kario",)),
    ("examples/karioui-notes/", set(), (), ("cmd/kario",)),
    ("examples/imgproc/", set(), (), ("cmd/kario",)),
    ("examples/keepalive-ts/", set(), (), ("cmd/kario",)),
    ("examples/gems/", set(), (), ("cmd/kario",)),
    ("examples/hello-ts/", set(), (), ("cmd/kario",)),
    ("examples/call-ts/", set(), (), ("cmd/kario",)),
    # The app built to misbehave, which the store's runtime review drives.
    ("examples/reviewbad/", set(), (), ("appreview",)),
    # Kario Studio's example: its tests and previews (TestRepoApps), its
    # .vscode files and settings (the extension's tests).
    ("examples/studio-tour/", {"ts"}, (), ("cmd/kario",)),
    # The sample video: mediad's tests, and the Shell's TypeScript app
    # that streams it to phone-mediad (TestTSAppVideoFromAMemFile).
    ("examples/videos/", set(), (), ("programs/mediad", "shell")),
    # The sample photos, progressive JPEGs the reduced decoder's tests read.
    ("examples/photos/", set(), (), ("media/jpegscale",)),
    ("apps/calc/", set(), (), ("cmd/kario",)),
    # The mini-program host's privacy label, on its page in Settings
    # (apps/settings/privacy_test.go).
    ("apps/miniapp/manifest.json", set(), (), ("apps/settings",)),
    # kario-jsrt, the runtime of TypeScript apps (C, on QuickJS-ng).
    ("jsrt/src/", {"jsrt", SYSTEM}, ("jsrt",)),
    ("jsrt/CMakeLists.txt", {"jsrt", SYSTEM}, ("jsrt",)),
    # Kario's patch to QuickJS-ng, which make jsrt applies as Yocto's
    # quickjs recipe does.
    ("yocto/meta-phone/recipes-phone/quickjs/files/kario-debugger.patch", {"jsrt", SYSTEM}, ("jsrt",)),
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
    # Root's helpers its units run: mm_test.py runs them against the mock
    # and a made-up sysfs.
    ("telephonyd/ims-bearers-release", {"mm"}),
    ("telephonyd/modem-restart", {"mm"}),
    # Run by hand; the table it writes (src/emergency_table.hpp) is committed.
    ("telephonyd/emergency_table.py", set()),
    # Run by hand too; what it writes (borders.txt) is committed and embedded.
    ("location/borders.py", set()),
    # The HAL host (C): built and unit-tested in telephonyd's job; only the
    # emulator's image runs it, the host's selftest does not.
    ("halhost/", {"telephonyd"}),
    # The emulator's audio HAL case reads the fake HAL's route lines as
    # audiohal_test.c pins them (shell/audiohal_headless_test.go).
    ("halhost/test/audiohal_test.c", set(), (), ("shell",)),
    # Kario's TA and its client (C, on OP-TEE): only yocto/kas/tee-qemu.yml's
    # image builds them; keystore/ta holds its protocol to the TA's header,
    # keystore/ta/tatest its data keys' labels.
    ("tee/", {"yocto"}, (), ("keystore/ta", "keystore/ta/tatest")),
    # phone-camerad (C++23, libcamera): package camerad's tests build it.
    ("camerad/", set(), (), ("camerad",)),
    # It answers AIDL's meta transactions through the HAL host's aidl.c,
    # over its parcel.c (camerad/CMakeLists.txt's halaidl).
    ("halhost/src/aidl.*", set(), (), ("camerad",)),
    ("halhost/src/parcel.*", set(), (), ("camerad",)),
    # The renderers; the recipes fetch the crates their lockfiles name.
    ("paint/", {"paint", "pixel"}),
    # Where phone-paint finds its fonts: the pixel baselines are kept per set.
    ("paint/src/canvas.rs", set(), (), ("shell",)),
    # phone-paint breaks lines by the text renderer's lists of marks (a test
    # in paint/src/canvas.rs reads them).
    ("canvas/no-line-*", {"paint"}),
    # The touch-form lint reads the design's sizes (shell/touchform_test.go).
    ("paint/src/design.rs", set(), (), ("shell",)),
    # The drag tests check the renderer's gesture constants (shell/drag_test.go).
    ("paint/src/gesture.rs", set(), (), ("shell",)),
    # phone-paint's tests and the Shell's text UI measure the soft keys'
    # labels in every catalog (scripts/i18n-check.py --soft-keys).
    ("*/locale/*.json", {"paint"}, (), ("shell",)),
    # phone-paint's title test measures each system app's name in its
    # manifest (scripts/i18n-check.py --titles).
    ("apps/*/manifest.json", {"paint"}),
    ("gui/", {"gui"}),
    ("gui/tests/testdata/", {"gui"}),
    ("paint/Cargo.lock", {"yocto"}),
    ("gui/Cargo.lock", {"yocto"}),
    ("sku/", {"sku"}),
    # factory checks its check ids against sku.py's and its report's fields
    # against 40-testing.md; programs/factorytest plans from factory's SKU,
    # and the Shell's menu frame marks the reference SKUs' keys (shell/overlay_test.go).
    ("tools/sku.py", {"sku"}, (), ("factory", "shell")),
    ("docs/40-testing.md", {"docs"}, (), ("factory",)),
    # The test media's counts in the 6T's and QCM6490's checklists
    # (media/testmedia's TestChecklists).
    ("docs/45-6t-checklist.md", {"docs"}, (), ("media/testmedia",)),
    ("docs/en/45-6t-checklist.md", {"docs"}, (), ("media/testmedia",)),
    ("docs/46-qcm6490-checklist.md", {"docs"}, (), ("media/testmedia",)),
    ("docs/en/46-qcm6490-checklist.md", {"docs"}, (), ("media/testmedia",)),
    # The Appearance preview's colours, against the design system's tables
    # (apps/settings/preview_test.go).
    ("docs/26-design-system.md", {"docs"}, (), ("apps/settings",)),
    ("docs/en/26-design-system.md", {"docs"}, (), ("apps/settings",)),
    ("factory/testdata/", set(), (), ("programs/factorytest", "shell")),
    # phone-boardprobe's fake boards are of the plans tools/sku.py writes
    # for its SKUs, which tools/sku_test.py compares with these.
    ("boardprobe/testdata/", {"sku"}, (), ("boardprobe",)),
    ("tools/sku_test.py", {"sku"}),
    # The kernel tree make sku-check checks the boards against.
    ("tools/kernel-src.py", {"sku"}),
    ("tools/kernel_src_test.py", {"sku"}),
    ("tools/testdata/", {"sku"}),
    # The factory package reads boards and partition.xml through sku.py
    # (43-phone-partitions.md §8.5).
    ("tools/factorypkg.py", {"sku"}),
    ("tools/factorypkg_test.py", {"sku"}),
    ("tools/slots_test.py", {"sku"}),
    # make product's checks (27-usb-typec.md §4.2) read the firmware package
    # through sku.py and what factorypkg.py flashes.
    ("tools/productcheck.py", {"sku"}),
    ("tools/productcheck_test.py", {"sku"}),
    # Its services check and phone-svcusers.bbclass's warning
    # (yocto/svcusers-test.py) share tools/svcaccess.py's table
    # (17-app-sandbox.md §5.8), which reads units with the image check's
    # reader; its test reads the services' units, udev rules and bus
    # policy as the layer has them.
    ("tools/svcaccess.py", {"sku", "yocto"}),
    ("yocto/meta-phone/files/phone-svcusers-check.py", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-smsd.service", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-nfcd.service", {"sku"}),
    # The 6T's way from phone-nfcd to the kernel's NFC subsystem, and the
    # QEMU check of it (tools/sku_test.py).
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-nfcnetlink.socket", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-nfcnetlink@.service", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/servicepaths-test.sh", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-audiod.service", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-displayd.service", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-pushd.service", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-mediad.service", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-keystored.socket", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-decoders.socket", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-camerad.socket", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/60-phone-audiod.rules", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/60-phone-nfcd.rules", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/60-phone-mediad.rules", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-telephonyd/files/phone-telephonyd.service", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-telephonyd/files/org.freedesktop.ModemManager1.conf", {"sku"}),
    ("yocto/meta-phone/recipes-multimedia/bluealsa/files/", {"sku"}),
    # Its --release checks: the test enables the stand-ins and the chat
    # sample's server as phone-fw has them, checks that phone-fw-chatsrv
    # takes the server and the Shell's drop-in that wants it, and refuses
    # the keys ota-keys.sh makes.
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-storesrv.service", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-pushgw.service", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-chatsrv.service", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-display.service", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-display.service.d/", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-fw/phone-fw_0.1.bb", {"sku"}),
    ("yocto/ota-keys.sh", {"sku"}),
    # Its test runs the image's firmware check, whose verdict productcheck.py
    # reads in the do_image_qa log.
    ("yocto/meta-phone/classes-recipe/phone-fwcheck.bbclass", {"sku"}),
    ("yocto/meta-phone/files/phone-fw-check.py", {"sku"}),
    # make product's licence material (24-sku-framework.md §8.5) reads the
    # board through productcheck.py, and the index phone-sources.bbclass
    # writes, whose name and wiring its test checks; its NOTICE check reads
    # what phone-licenses.bbclass keeps of each recipe, and its test runs
    # phone-licenses.py on a vendor's licence.
    ("tools/sourcepkg.py", {"sku"}),
    ("tools/sourcepkg_test.py", {"sku"}),
    ("yocto/meta-phone/classes-global/phone-sources.bbclass", {"sku"}),
    ("yocto/meta-phone/classes-global/phone-licenses.bbclass", {"sku"}),
    ("yocto/meta-phone/files/phone-licenses.py", {"sku"}),
    # Its test checks the developer account's SSH unit as the layer has it.
    ("yocto/meta-phone/recipes-phone/phone-devssh/", {"sku"}),
    # make product VERSION='s overlay; its test checks the versions it takes
    # against phone-avb.py's rollback index and os-release's append.
    ("tools/version-conf.py", {"sku"}),
    ("tools/version_conf_test.py", {"sku"}),
    ("yocto/meta-phone/recipes-core/os-release/", {"sku"}),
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
    # The coprocessors' firmware from the phone's own partitions
    # (39-oneplus-6t.md §10): fwparts_test.py runs it with slot-abl and
    # tools/sku.py's firmware.conf, slots_test.py all of slot-init with it.
    ("yocto/meta-phone/recipes-phone/phone-ota/files/fw-parts", {"sku"}),
    ("tools/fwparts_test.py", {"sku"}),
    # fajita-flash.sh backup's reader (39-oneplus-6t.md §3.5): slots_test.py
    # runs it; yocto/fajita-flash-test.py serves its simulated phone with it.
    ("yocto/meta-phone/recipes-phone/phone-ota/files/backup-read", {"sku"}),
    ("yocto/meta-phone/files/phone-avb.py", {"sku"}),
    # tools/sku.py checks a board's [cpu] features against the image check's
    # words; the check's test compares the 6T's with the web test's.
    ("yocto/meta-phone/files/phone-cpu-check.py", {"sku"}),
    ("sku/boards/oneplus-fajita.toml", {"yocto"}),
    # yocto/fw-check-test.py checks the image against the firmware-name the
    # SKU's overlay gives a QCM6490 board's nodes (its [firmware]).
    ("sku/boards/qcm6490-*.toml", {"yocto"}),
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
    # The outer display's bitmap font: sku_test.py checks which SKUs' images
    # install it, phone-paint's tests that its files are those it looks for.
    ("yocto/meta-phone/recipes-graphics/fusion-pixel-font/", {"sku", "paint"}),
    # The emoji font: phone-paint's tests draw with paint/testdata's copy,
    # which scripts/yocto-check.py holds to the recipe's checksums.
    ("yocto/meta-phone/recipes-graphics/fonts-noto-emoji/", {"paint"}),
    ("paint/testdata/", {"yocto"}),
    ("yocto/meta-phone/recipes-phone/phone-ota/files/slot-choose", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-wipe/files/data-wipe", {"sku"}),
    ("tools/phone-chroot/", {"sku"}),
    # yocto/qemu-ota-delta.sh labels its builds with what it says.
    ("tools/phone-chroot/tree-note.sh", {"yocto"}),
    ("tools/phone_chroot_test.py", {"sku"}),
    # The kit stages the perf gate's sequence and runs host.sh; the comparison
    # with Android drives the kit (40-testing.md §9).
    ("tools/perf/", {"sku"}),
    ("tools/perf_apps_test.py", {"sku"}),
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
    # tools/sku.py checks a board's parts against the options its machine's
    # kernel builds, these fragments' among them (the video codec's).
    ("yocto/meta-phone/recipes-kernel/linux/files/*.cfg", {"sku"}),
    # The kario-bsp commit make sku-check fetches and checks the 6T's
    # machine in (scripts/kario-bsp.py); the QCM6490 phones' file pins the
    # same commit and gives their layers (tools/sku.py kasfile).
    ("yocto/kas/phone-fajita.yml", {"sku"}),
    ("yocto/kas/phone-qcm6490.yml", {"sku"}),
    # make product's overlay takes out all that phone-image.bb and the QEMU
    # file add for development (tools/productcheck_test.py).
    ("yocto/kas/product.yml", {"sku"}),
    ("yocto/kas/phone-qemuarm64.yml", {"sku"}),
    # What requires the SKU's sku.conf gen writes into the build, and the
    # overlay that sets its own machine after it (tools/sku_test.py).
    ("yocto/kas/sku.yml", {"sku"}),
    ("yocto/kas/tee-qemu.yml", {"sku"}),
    # The emulator's and the 6T's overlays with a crypt board's lines, and
    # the emulator's on a data partition made before (tools/sku_test.py).
    ("yocto/kas/crypt-qemu.yml", {"sku"}),
    ("yocto/kas/crypt-fajita.yml", {"sku"}),
    ("yocto/kas/crypt-olddisk-qemu.yml", {"sku"}),
    # The image's sku.json over the SKU's: tools/sku_test.py runs the
    # recipe's Python, and holds the overlays' lines to it.
    ("yocto/meta-phone/recipes-phone/phone-sku/", {"sku"}),
    ("yocto/kas/paint-gpu.yml", {"sku"}),
    ("yocto/kas/radio-qemu.yml", {"sku"}),
    ("yocto/kas/camerahal-qemu.yml", {"sku"}),
    ("yocto/meta-phone/recipes-core/images/phone-image.bb", {"sku"}),
    ("yocto/meta-phone/dynamic-layers/rauc/recipes-phone/phone-bundle/files/", set(), (), ("cmd/phone-ota-delta",)),
    # The super images ota/lp's and phone-super's tests read and grow are
    # phone-lpmake.py's, and it maps their slots as slot-super does.
    ("yocto/meta-phone/files/phone-lpmake.py", set(), (), ("ota/lp", "cmd/phone-super")),
    # phone-super's TestInstalled: phone-fw packages it, a board with
    # super's rauc-conf pulls it in, the bundles' hooks run it.
    ("yocto/meta-phone/recipes-phone/phone-fw/phone-fw_0.1.bb", set(), (), ("cmd/phone-super",)),
    ("yocto/meta-phone/dynamic-layers/rauc/recipes-core/rauc/rauc-conf.bbappend", set(), (), ("cmd/phone-super",)),
    ("yocto/meta-phone/dynamic-layers/rauc/recipes-phone/phone-bundle/files/", set(), (), ("cmd/phone-super",)),
    # hal/pm's own wake lock is the one the bring-up image's script takes.
    ("yocto/meta-phone/recipes-bsp/phone-bringup/files/bringup-awake", set(), (), ("hal/pm",)),
    # tools/slots_test.py runs the boot state's reader and writers too, and
    # ota/bootstate holds its Format to what slot-choose writes and reads
    # the data check's record slot-abl writes (data_told); the Shell's copy
    # of the language is read back with slot-abl's persist_lang; package
    # wipe runs data-wipe's wipe_format with slot-abl's data_repair, and the
    # Shell's device-wipe step runs data-wipe (TestDeviceWipeDestroysTheDataKeys).
    ("yocto/meta-phone/recipes-phone/phone-ota/files/slot-choose", {"sku"}, (), ("cmd/phone-ota-delta", "ota/bootstate")),
    ("yocto/meta-phone/recipes-phone/phone-ota/files/slot-abl", {"sku"}, (), ("ota/bootstate", "shell", "wipe")),
    ("yocto/meta-phone/recipes-phone/phone-ota/files/rauc-boot", {"sku"}, (), ("cmd/phone-ota-delta",)),
    ("yocto/meta-phone/recipes-phone/phone-ota/files/slot-init", set(), (), ("cmd/phone-ota-delta",)),
    # tools/slots_test.py runs phone-ota-good.service as systemd would, the
    # scripts it starts with it, and reads the units and the recipe that
    # ships them; the Shell takes the restart of a slot on trial that failed
    # the check by the names the scripts use (shell/updatetrial.go).
    ("yocto/meta-phone/recipes-phone/phone-ota/files/ota-healthy", {"sku"}, (), ("shell",)),
    ("yocto/meta-phone/recipes-phone/phone-ota/files/ota-unhealthy", {"sku"}, (), ("shell",)),
    ("yocto/meta-phone/recipes-phone/phone-ota/files/phone-ota-*.service", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-ota/phone-ota_0.1.bb", {"sku"}),
    ("yocto/meta-phone/recipes-phone/phone-wipe/files/data-wipe", set(), (), ("shell", "wipe")),
    # The Shell's own services in the selftest take their units' places for
    # the kernel's OOM killer (programs/shellcmd's serviceOOMScores).
    ("yocto/meta-phone/recipes-phone/*.service", set(), (), ("programs/shellcmd",)),
    # The Shell's and phone-imed's units wait as long as their stops, which
    # their tests work out from their constants (docs/11 §5).
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-display.service", set(), (), ("shell",)),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-imed.service", set(), (), ("programs/imed",)),
    # phone-camerastart's test runs it as root in its unit's bounding set.
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-camerad@.service", set(), (), ("programs/camerastart",)),
    # jsrt's TestFetchSystemCAs: phone-fw brings kario-jsrt into every image,
    # kario-jsrt the system's CAs.
    ("yocto/meta-phone/recipes-phone/kario-jsrt/kario-jsrt_0.1.bb", set(), (), ("jsrt",)),
    ("yocto/meta-phone/recipes-phone/phone-fw/phone-fw_0.1.bb", set(), (), ("jsrt",)),
    # phone-datakeys' test checks its unit, its drop-in and the recipe's
    # units against datacrypt's list, and the image installing them on a
    # board with crypt only (docs/43 §11.3); the data locked screen's unit
    # against the drop-in and the Shell's unit (§11.6), the move's screen's
    # against the file phone-datakeys keeps and the Shell's unit (§11.9).
    ("yocto/meta-phone/recipes-phone/phone-fw/phone-fw_0.1.bb", set(), (), ("programs/datakeyscmd",)),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-datakeys.*", set(), (), ("programs/datakeyscmd",)),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-datalocked.service", set(), (), ("programs/datakeyscmd",)),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-datamoving.service", set(), (), ("programs/datakeyscmd",)),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-display.service", set(), (), ("programs/datakeyscmd",)),
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-keystored.*", set(), (), ("programs/datakeyscmd",)),
    ("yocto/meta-phone/recipes-core/images/phone-image.bb", set(), (), ("programs/datakeyscmd",)),
    # It finds each unit of the list in the layer: phone-fw's, the
    # developer account's SSH unit, and iwd's and BlueZ's through the
    # appends of their recipes.
    ("yocto/meta-phone/recipes-phone/phone-devssh/files/phone-devssh@.service", set(), (), ("programs/datakeyscmd",)),
    ("yocto/meta-phone/dynamic-layers/openembedded-layer/recipes-connectivity/iwd/iwd_%.bbappend", set(), (),
     ("programs/datakeyscmd",)),
    ("yocto/meta-phone/recipes-connectivity/bluez5/bluez5_%.bbappend", set(), (), ("programs/datakeyscmd",)),
    # And phone-tee's drop-ins: tee-supplicant, its storage made, before
    # phone-datakeys, whose keys the TA wraps (docs/43 §11.5).
    ("yocto/meta-phone/dynamic-layers/meta-arm/recipes-security/phone-tee/", set(), (), ("programs/datakeyscmd",)),
    # phone-clock's test checks its unit's order at boot and shutdown, and
    # phone-fw installing and enabling it.
    ("yocto/meta-phone/recipes-phone/phone-fw/files/phone-clock.service", set(), (), ("programs/clockcmd",)),
    ("yocto/meta-phone/recipes-phone/phone-fw/phone-fw_0.1.bb", set(), (), ("programs/clockcmd",)),
    # Package codecs' lists are the image's: FFmpeg's decoders in the kas
    # file's phone and phone-patented sections, the list phone-codecs
    # writes and the switch that empties it (docs/11 §18.1).
    ("yocto/kas/phone-qemuarm64.yml", set(), (), ("media/codecs",)),
    ("yocto/kas/no-patented-codecs.yml", set(), (), ("media/codecs",)),
    ("yocto/meta-phone/recipes-phone/phone-codecs/phone-codecs_0.1.bb", set(), (), ("media/codecs",)),
    ("tools/gomodinc.py", {"yocto"}),
    ("tools/gomodinc_test.py", {"yocto"}),
    # The crates' licences of phone-paint and phone-gui: the checks job
    # (every run) runs its test and --check; yocto/licenses-test.py reads
    # the includes with it, make product's notices check (tools/sourcepkg.py)
    # compares them with the image's licence file.
    ("tools/cratelicenses.py", {"yocto", "sku"}),
    ("tools/cratelicenses_test.py", set()),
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
    # The web view builds in a container (make webview-dev), in CI only in
    # the web-sandbox job (WEB_SANDBOX); the Shell's web view tests read its
    # view bounds and compile their tests, the frame timing's and the sound
    # ring's too, and match the page's geolocation to the broker's words and
    # to call.js's for frames.
    ("webview/", set()),
    ("webview/bounds.h", set(), (), ("shell",)),
    ("webview/bridge.js", set(), (), ("shell",)),
    ("webview/call.js", set(), (), ("shell",)),
    ("webview/bounds_test.c", set(), (), ("shell",)),
    ("webview/framestats.h", set(), (), ("shell",)),
    ("webview/framestats_test.c", set(), (), ("shell",)),
    ("webview/soundring.h", set(), (), ("shell",)),
    ("webview/soundring_test.c", set(), (), ("shell",)),
]
# Files, Go source among them, that other packages' tests read rather than
# import: tools/tsgen writes the TypeScript types from package ui's
# declarations; cmd/kario's tests build the calendar, a TypeScript app whose
# directory is also the Go package of its fuzz target; adscan's tests scan
# every built-in app and example for advertising and tracking and compare
# the browser's content blocking with its list; svc's tests hold what
# telephonyd answers each service in its group to the calls and events that
# service's code names; shell's hold the fields its boardprobe step reads to
# phone-boardprobe's report, which it does not link; sdk/sdktest's find the
# apps', examples' and probe's tests that start an app past it.
SOURCE_READERS = [("ui/", ("tools/tsgen",)), ("apps/calendar/", ("cmd/kario",)), ("apps/", ("adscan", "sdk/sdktest")),
                  ("examples/", ("adscan", "sdk/sdktest")), ("cts/", ("sdk/sdktest",)), ("web/blocklist.json", ("adscan",)),
                  ("programs/smsd/", ("svc",)), ("programs/nfcd/", ("svc",)), ("programs/audiod/", ("svc",)),
                  ("boardprobe/report.go", ("shell",))]
# Go source a Rust crate's or a Python suite's tests read (patterns as in
# RULES), and the job that runs them: phone-gui's finds a palette for every
# theme of Settings (shell/settings.go's themes); phone-paint's draws each
# emoji of the symbol table from the emoji font (shell/symbols.go's
# emojiTop); tools/sku_test.py finds each field of phone-boardprobe's plan
# in boardprobe/plan.go.
CRATE_READERS = [("shell/settings.go", "gui"), ("shell/symbols.go", "paint"), ("boardprobe/plan.go", "sku")]
# The Node.js runtime of TypeScript apps and the packages whose tests start
# it (patterns as in RULES): a change to them, Go source too, runs those
# tests again on the newest Node.js major, the go job's being on the oldest
# kario supports. embed.go writes the runtime out, has node's options and
# builds the addon the runtime loads native modules through, with
# kario_native.h.
NODE_RUNTIME = ("sdk/ts/node/", "sdk/ts/embed.go", "sdk/c/include/kario_native.h", "jsrt/", "cmd/kario/")
# What make tutorials follows as a reader would, and what those steps run
# (patterns as in RULES, Go source too): docs/35's quick start, docs/34's
# notes app against the sample's tests (and docs/34 §7.3's fragments of the
# gems sample), docs/22 §10's script, §9.2's commands and §12's Go code
# (built against pkg), the SDKs, kario, and the local store docs/34 §11
# publishes to (cmd/kario/tutorial_test.go).
TUTORIALS = ("docs/22-developer-api.md", "docs/en/22-developer-api.md", "docs/34-app-tutorial.md",
             "docs/en/34-app-tutorial.md", "docs/35-quickstart.md", "docs/en/35-quickstart.md", "sdk/", "cmd/kario/",
             "examples/karioui-notes/", "examples/gems/", "cmd/phone-storesrv/", "cmd/phone-pkg/", "appstore/",
             "pkg/", "tools/prebuilt/")
# What make web-sandbox-test runs, the web view in the Shell's 6T sandbox
# (patterns as in RULES, Go source too): phone-webview and its containers,
# phone-sandbox and the sandbox it applies, the Shell's sandbox policy and
# how it starts a web process (webPolicy, webArgs, webEnv, the video
# decoder it gives one), and the tests with the clips, tones, MP4 pages and
# editor library (Quill) they play or type into. Not the packages
# phone-sandbox imports: ui, svc and i18n are in nearly every change.
WEB_SANDBOX = ("webview/", "cmd/phone-sandbox/", "programs/sandboxcmd/", "sandbox/", "shell/sandbox*.go",
               "shell/webview.go", "shell/websandbox_test.go", "shell/webmapsandbox_test.go",
               "shell/webtouchsandbox_test.go", "shell/webframemsgsandbox_test.go", "shell/webdecode*.go",
               "shell/webmp4_test.go", "shell/webvideosandbox_test.go", "shell/webhintsandbox_test.go",
               "shell/webopenersandbox_test.go", "shell/webhintframesandbox_test.go",
               "web/videopages/", "shell/testdata/quill/",
               "cmd/phone-chatsrv/testdata/clip*.webm",
               "cmd/phone-chatsrv/testdata/tone660.ogg", "audio/testdata/tone520.opus")
# What scripts/i18n-check.py --soft-keys reads for the soft keys' labels
# (its SOFT): the sources beside a catalog, not Go tests, outside these
# directories. phone-paint's test measures the labels, and only the paint
# job has the fonts: a change to one may make a message a soft key's.
SOFT_KEY_SOURCES = (".go", ".ts", ".tsx")
SOFT_KEY_SKIPPED = {".git", "build", "vendor", "target", "node_modules", "testdata"}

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


def soft_key_source(repo, path):
    """A file i18n-check.py --soft-keys reads (SOFT_KEY_SOURCES)."""
    return (os.path.splitext(path)[1] in SOFT_KEY_SOURCES and not path.endswith("_test.go")
            and not SOFT_KEY_SKIPPED & set(path.split("/")[:-1])
            and repo.exists(os.path.join(os.path.dirname(path), "locale", "zh-Hans.json")))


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

    def go_rest(self):
        return self.go_packages == ["./..."] or any(p != SHELL_PKG for p in self.go_packages)

    def go_shell(self):
        return self.go_packages == ["./..."] or SHELL_PKG in self.go_packages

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
        if not self.go_rest():
            jobs.discard(JOB["go"])
        if self.go_shell():
            jobs.add(GO_SHELL)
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
        out["go_rest"] = str(self.go_rest()).lower()
        out["go_shell"] = str(self.go_shell()).lower()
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
        infra = any(matches(i, path) for i in INFRA) and not any(matches(n, path) for n in NOT_INFRA)
        if infra:
            p.infra.append(path)
        lang = codeql_language(path)
        if lang and lang not in p.codeql:
            p.codeql.append(lang)
        if path.startswith(".github/workflows/"):
            p.mark("workflows", path)
        if any(matches(n, path) for n in NODE_RUNTIME):
            p.mark("node", path)
        if any(matches(n, path) for n in TUTORIALS):
            p.mark("tutorials", path)
        if any(matches(w, path) for w in WEB_SANDBOX):
            p.mark("websandbox", path)
        if status != "D" and not path.startswith("vendor/") and is_shell(repo, path):
            p.shell_scripts.append(path)
            if status == "A":
                p.shell_scripts_new.append(path)
        parts = path.split("/")
        testdata = parts.index("testdata") if "testdata" in parts[:-1] else -1
        for prefix, readers in SOURCE_READERS:
            if path.startswith(prefix):
                tests.update(readers)
        for pattern, area in CRATE_READERS:
            if matches(pattern, path):
                p.mark(area, path)
        if soft_key_source(repo, path):
            p.mark("paint", path)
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
    "go": "make {go_make}; go vet -composites=false {pkgs}; go test -shuffle on {pkgs}; "
          "go test -race -gcflags='" + RACE_GCFLAGS + "' on those of them in RACE_PKGS"
          + (" (all but " + " ".join(sorted(RACE_LEFT_OUT)) + ")" if RACE_LEFT_OUT else "") + "; "
          "with ./jsrt among them make jsrt-asan jsrt-tsan",
    "selftest": "make selftest",
    "cts": "make cts",
    "pixel": "make pixel-selftest PIXEL_NO_BASELINES=1",
    "telephonyd": "make telephonyd; make halhost; make radio-selftest",
    "mm": "make mm-selftest",
    "websandbox": "make web-sandbox-test (Podman, on a kernel with Landlock)",
    "capi": "make capi",
    "jsrt": "make jsrt (the go job builds it, and its tests must not skip)",
    "paint": "cd paint && cargo clippy --locked --all-targets && cargo test --release --locked",
    "gui": "cd gui && cargo clippy --locked --all-targets && cargo test --release --locked",
    "ts": "cd ide/vscode && npm ci && npm test; then tsc -p for each tsconfig.json project",
    "node": "with the newest Node.js major first on PATH: go test -run 'Node|Fetch' ./jsrt && go test ./cmd/kario",
    "tutorials": "make tutorials",
    "sku": "make sku-check",
    "yocto": "python3 scripts/yocto-check.py && python3 yocto/bringup-awake-test.py && python3 yocto/fajita-flash-test.py && python3 yocto/modsig-test.py && make bsp-fetch && KARIO_BSP_LAYERS=$(python3 scripts/kario-bsp.py layers build/kario-bsp) python3 yocto/svcusers-test.py && KARIO_BSP_LAYERS=$(python3 scripts/kario-bsp.py layers build/kario-bsp) python3 yocto/gpu-check-test.py && python3 yocto/fw-check-test.py && python3 yocto/licenses-test.py && python3 yocto/cpu-check-test.py && KARIO_BSP_LAYERS=$(python3 scripts/kario-bsp.py layers build/kario-bsp) python3 yocto/initramfs-firmware-test.py && python3 yocto/verity-pad-test.py && python3 yocto/super-test.py && python3 yocto/avb-test.py && python3 yocto/ota-keys-test.py && python3 yocto/qemu-ota-delta-test.py && python3 yocto/qemu-ota-test.py && python3 yocto/qemu-boot-test.py && python3 yocto/gui-compare-test.py && python3 yocto/qemu-gui-drive-test.py && python3 yocto/qemu-setupwizard-test.py && python3 yocto/selftest-plan-test.py && python3 yocto/qemu-selftest-test.py && python3 yocto/qemu-buttons-test.py && python3 yocto/qemu-console-test.py && python3 yocto/stress-boot-test.py && python3 yocto/zram-test.py && python3 yocto/btvirt-test.py && python3 yocto/mm-loc-unlock-test.py && python3 yocto/mm-sms-pdu-test.py && python3 yocto/mm-sms-test.py && python3 yocto/mm-cbm-test.py && python3 yocto/mm-call-match-test.py && python3 yocto/mm-emergency-dial-test.py && python3 yocto/qemu-rescue-test.py && python3 yocto/qemu-datalocked-test.py && python3 yocto/qemu-wiperepair-test.py && python3 yocto/qemu-uboot-test.py && KARIO_BSP_LAYERS=$(python3 scripts/kario-bsp.py layers build/kario-bsp) python3 yocto/fajita-uboot-test.py",
    "docs": "python3 scripts/docs-links.py docs && python3 scripts/docs-en-check.py && python3 scripts/docs-busybox-check.py",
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
                 "scripts/docs-busybox-check.py, "
                 "scripts/binary-check.py, scripts/statefile-check.py, scripts/statedir-check.py, "
                 "tools/gomodinc.py --check, tools/cratelicenses.py --check), gofmt, "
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
