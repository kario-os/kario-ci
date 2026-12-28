"""Tests of scripts/yocto-check.py's look for packages of tests only, which
go install refuses by name, for Go programs in packages without the
ldflags QA skip go.bbclass gives ${PN} alone, for patches without an
Upstream-Status, for
patches no SRC_URI applies or named without their file, for
the key kernels sign their modules with, for units of the Shell that
leave its renderer running, wait for the modem, or are given up (with
the services it wants) after failures, for other long-running services
given up, for units whose program has its restarts counted again but
which let systemd take no message from it, for early units that run while
a factory reset empties what
they use, for units that reach the network on every
board (phone-nfcd's), for services without their place for the kernel's
OOM killer, for services systemd's watchdog does not watch, for services
that reach the device key or the factory identity or write /var/lib/phone
as a whole, for paths a unit names that nothing makes before it starts,
for services that run as root or as no user of their own (and the
numbers of the layer's users and groups, and boards' raw NCI nodes
phone-nfcd's udev rule does not give its group), for services with users
of their own that keep capabilities in their bounding set or the
kernel's tunables writable, that a setuid program raises, that may make
namespaces, or whose system calls or sockets' families no allow list
holds, for root's instances that start a helper through phone-sandbox
(phone-camerad@'s) whose system calls, namespaces or sockets' families
are more than the helper's or fewer, for drop-ins that give
CAP_NET_ADMIN with the devices open, for
units of
Go programs that leave the heap in huge pages, for phone-sku's files of
some SKUs fetched without
the variable that says so, for sources fetched without a commit or
checksum, for copies in the tree that are not what a recipe fetches
(paint/testdata's emoji font), for recipes whose S bitbake warns of, for configurations
that set a package's runtime dependencies other than with :remove, and
of a BSP layer of another repository (--layer); of the marks
phone-services leaves for the services services.env names, which a
unit's condition (in a layer outside kario too) must name; and of calls
of head in what the image runs that its busybox head refuses.

    python3 -m unittest scripts/yocto_check_test.py
"""
import importlib.util
import os
import re
import shutil
import subprocess
import sys
import tempfile
import tomllib
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
_spec = importlib.util.spec_from_file_location("yocto_check", os.path.join(HERE, "yocto-check.py"))
yc = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(yc)

MODULE = "github.com/kario-os/kario"
INSTALL = "${GO_IMPORT}/cmd/... ${GO_IMPORT}/apps/... ${GO_IMPORT}/cts/probe"


class TestOnlyPackages(unittest.TestCase):
    def check(self, *files):
        return yc.test_only_packages(INSTALL, MODULE, list(files))

    def test_a_typescript_app_with_a_fuzz_target(self):
        self.assertEqual(self.check("apps/calendar/fuzz_test.go", "apps/calendar/src/ics.ts",
                                    "apps/clock/main.go", "apps/clock/main_test.go"), ["apps/calendar"])

    def test_a_file_beside_the_tests(self):
        self.assertEqual(self.check("apps/calendar/fuzz_test.go", "apps/calendar/doc.go"), [])

    def test_outside_the_patterns(self):
        self.assertEqual(self.check("tools/cfuzz/cfuzz_test.go", "appstore/x_test.go",
                                    "cts/other/x_test.go", "cmdx/x_test.go"), [])
        self.assertEqual(self.check("cts/probe/x_test.go"), ["cts/probe"])

    def test_what_go_list_skips(self):
        self.assertEqual(self.check("apps/x/testdata/a_test.go", "apps/.x/a_test.go", "apps/_x/a_test.go",
                                    "apps/m/go.mod", "apps/m/a_test.go", "apps/m/sub/b_test.go"), [])


GO_RECIPE = '''LICENSE = "CLOSED"
GO_IMPORT = "example.com/x"
GO_INSTALL = "${GO_IMPORT}/app ${GO_IMPORT}/cmd/x-srv ${GO_IMPORT}/cmd/x-host"

inherit go-mod systemd

do_install() {
    install -d ${D}${libdir}/phone/bin ${D}${bindir}
    install -m 0755 ${B}/${GO_BUILD_BINDIR}/app ${D}${libdir}/phone/bin/phone-app-x
    install -m 0755 ${B}/${GO_BUILD_BINDIR}/x-srv ${D}${bindir}/x-srv
    install -m 0755 ${B}/${GO_BUILD_BINDIR}/x-host ${D}${bindir}/x-host
}

PACKAGES =+ "${PN}-host"
FILES:${PN} = "${libdir}/phone/bin/phone-app-x ${bindir}/x-srv"
FILES:${PN}-host = "${bindir}/x-host ${datadir}/phone/applet-hosts \\
                    ${systemd_system_unitdir}/x-host.socket"
FILES:${PN}-dev = ""
'''
LDFLAGS_SKIP = 'INSANE_SKIP:${PN}-host += "ldflags"\n'
PHONE_FW = os.path.join(HERE, "..", "yocto", "meta-phone", "recipes-phone", "phone-fw", "phone-fw_0.1.bb")


class GoSplitPackages(unittest.TestCase):
    BINARIES = {"app", "x-srv", "x-host"}

    def check(self, text):
        return yc.go_split_packages(text, "x", self.BINARIES)

    # Feiqian's applets' host, a Go program in feiqian-applets without the
    # skip, stopped every image with Feiqian: "File /usr/bin/feiqian-applets
    # in package feiqian-applets doesn't have GNU_HASH (didn't pass
    # LDFLAGS?) [ldflags]" (2026-12-20).
    def test_a_program_in_a_package_of_its_own(self):
        self.assertEqual(self.check(GO_RECIPE), ([("${PN}-host", "x-host", "${bindir}/x-host")], []))
        self.assertEqual(self.check(GO_RECIPE + LDFLAGS_SKIP), ([], []))
        for skip in ('INSANE_SKIP:x-host = "ldflags"\n', 'INSANE_SKIP:${PN}-host:append = " file-rdeps ldflags"\n',
                     'INSANE_SKIP += "ldflags"\n'):
            self.assertEqual(self.check(GO_RECIPE + skip), ([], []), skip)
        for skip in ('INSANE_SKIP:${PN}-host += "file-rdeps"\n', 'INSANE_SKIP:${PN} += "ldflags"\n',
                     'INSANE_SKIP:${PN}-host:remove = "ldflags"\n'):
            self.assertEqual(len(self.check(GO_RECIPE + skip)[0]), 1, skip)

    def test_where_do_install_puts_it(self):
        text = (GO_RECIPE.replace('PACKAGES =+ "${PN}-host"', 'PACKAGES =+ "${PN}-host ${PN}-app"') + LDFLAGS_SKIP
                + 'FILES:${PN}-app = "${libdir}/phone/bin/phone-app-x"\n')
        self.assertEqual(self.check(text)[0], [("${PN}-app", "x-app", "${libdir}/phone/bin/phone-app-x")])
        text = ("inherit go\ndo_install() {\n    install -m 0755 ${B}/${GO_BUILD_BINDIR}/tool ${B}/${GO_BUILD_BINDIR}/other \\\n"
                '        ${D}${libdir}/x/\n}\nPACKAGES =+ "${PN}-tools"\nFILES:${PN}-tools = "${libdir}/x"\n')
        self.assertEqual(self.check(text)[0], [("${PN}-tools", "x-tools", "${libdir}/x")])

    # phone-fw's stage.sh lays its programs out under their own names.
    def test_by_its_name(self):
        text = ("inherit go-mod\ndo_install() {\n    sh stage.sh ${B}/${GO_BUILD_BINDIR} ${D}${prefix}\n}\n"
                'PACKAGES =+ "${PN}-probe"\nFILES:${PN}-probe = "${libdir}/phone/x-host"\n')
        self.assertEqual(self.check(text)[0], [("${PN}-probe", "x-probe", "${libdir}/phone/x-host")])
        self.assertEqual(self.check(text.replace("x-host", "x-host.json")), ([], []))

    def test_anything_in_the_programs_directories(self):
        for files in ("${bindir}/x-check", "${sbindir}/x-tool", "${libexecdir}/x/x-helper.sh", "${bindir}/*"):
            text = f'inherit go-mod\nPACKAGES =+ "${{PN}}-tools"\nFILES:${{PN}}-tools = "{files}"\n'
            self.assertEqual(self.check(text)[0], [("${PN}-tools", "x-tools", files)], files)

    def test_what_needs_none(self):
        text = ('inherit go-mod\nPACKAGES = "${PN}-src ${PN}-dbg ${PN}-staticdev ${PN}-dev ${PN}-ptest ${PN}-data ${PN}-units ${PN}-mark ${PN}"\n'
                'FILES:${PN}-data = "${datadir}/x ${datadir}/phone/x-srv.json"\n'
                'FILES:${PN}-units = "${systemd_system_unitdir}/x-host.service"\n'
                'FILES:${PN}-mark = "${libdir}/phone/sandbox-test-ca ${libdir}/x/*"\n'
                'FILES:${PN}-dbg += "${bindir}/.debug/x-srv"\nFILES:${PN}-dev = "${bindir}/x-config"\n'
                'FILES:${PN}-ptest = "${libexecdir}/x/ptest"\nFILES:${PN}-staticdev = "${libdir}/x-host.a"\n'
                'FILES:${PN} += "${bindir}/x-srv"\nPACKAGES:remove = "${PN}-host"\nFILES:${PN}-host = "${bindir}/x-host"\n')
        self.assertEqual(self.check(text), ([], []))

    def test_what_python_makes(self):
        # phone-fw's phone-datakeys: a drop-in for each unit of a list.
        text = ('inherit go-mod\nUNITS = "a.service b.service"\nPACKAGES =+ "${PN}-keys"\n'
                'FILES:${PN}-keys = "${systemd_system_unitdir}/k.service \\\n'
                "    ${@' '.join('${systemd_system_unitdir}/%s.d/k.conf' % u for u in d.getVar('UNITS').split())}\"\n")
        self.assertEqual(self.check(text), ([], []))
        self.assertEqual(self.check(text.replace("${systemd_system_unitdir}/%s.d/k.conf", "${bindir}/%s"))[0],
                         [("${PN}-keys", "x-keys", "${bindir}/%s")])
        unclear = "inherit go-mod\nPACKAGES =+ \"${PN}-keys\"\nFILES:${PN}-keys = \"${@d.getVar('KEYS_FILES')}\"\n"
        self.assertEqual(self.check(unclear), ([], ["FILES:${PN}-keys is made in Python"]))
        self.assertEqual(self.check(unclear + 'INSANE_SKIP:${PN}-keys = "ldflags"\n'), ([], []))
        made = "inherit go-mod\nPACKAGES =+ \"${@' '.join('${PN}-' + p for p in d.getVar('PARTS').split())}\"\n"
        self.assertEqual(self.check(made), ([], ["PACKAGES is made in Python"]))
        split = ("inherit go-mod\npython populate_packages:prepend () {\n"
                 "    do_split_packages(d, d.expand('${bindir}'), r'^x-(.*)$', 'x-%s', 'x %s')\n}\n")
        self.assertEqual(self.check(split), ([], ["packages are split in Python (do_split_packages, populate_packages)"]))

    def test_the_programs_go_install_builds(self):
        files = {"cmd/a/main.go": "package main\n", "cmd/a/main_test.go": "package main\n", "cmd/b/lib.go": "// b\npackage b\n",
                 "cmd/c/c_test.go": "package main\n", "cmd/d/sub/main.go": "package main\n",
                 "cmd/testdata/e/main.go": "package main\n", "app/main.go": "package main\n", "main.go": "package main\n"}
        self.assertEqual(yc.go_binaries("example.com/x/cmd/... example.com/x/app example.org/y/cmd/z example.org/y/...",
                                        "example.com/x", list(files), files.__getitem__),
                         ({"a", "sub", "app", "z"}, ["example.org/y/..."]))
        self.assertEqual(yc.go_binaries("example.com/x/...", "example.com/x", list(files), files.__getitem__),
                         ({"x", "a", "sub", "app"}, []))
        self.assertEqual(yc.go_binaries("example.com/x/...", None, list(files), files.__getitem__), (set(), ["example.com/x/..."]))

    def test_through_a_class_of_the_layer(self):
        classes = {"x-go": "inherit go-mod\n", "x-app": "inherit x-go systemd\n", "x-loop": "inherit x-loop\n"}
        self.assertEqual(yc.inherited(["x-app"], classes), {"x-app", "x-go", "go-mod", "systemd"})
        self.assertEqual(yc.inherited(["x-loop", "cargo"], classes), {"x-loop", "cargo"})

    def test_the_layer_s_go_recipe(self):
        kario = os.path.dirname(HERE)

        def read(p):
            with open(os.path.join(kario, p), encoding="utf-8") as f:
                return f.read()
        with open(PHONE_FW, encoding="utf-8") as f:
            text = f.read()
        binaries, unlisted = yc.go_binaries(yc.expander(text)(" ".join(yc.value(text, "GO_INSTALL"))), MODULE,
                                            yc.tracked(kario, "."), read)
        self.assertEqual(unlisted, [])
        self.assertLessEqual({"phone-avb", "phone-rescue", "phone-chatsrv", "phone-boardprobe", "phone-cryptbench",
                              "phone-applet-testhost", "phone-shell", "kario-system"}, binaries)
        self.assertEqual(yc.go_split_packages(text, "phone-fw", binaries), ([], []))
        old = re.sub(r'^INSANE_SKIP:\$\{PN\}-[\w-]+ \+= "ldflags"\n', "", text, flags=re.M)
        self.assertEqual(sorted(n for _, n, _ in yc.go_split_packages(old, "phone-fw", binaries)[0]),
                         ["phone-fw-applettest", "phone-fw-avb", "phone-fw-boardprobe", "phone-fw-chatsrv",
                          "phone-fw-cryptbench", "phone-fw-rescue", "phone-fw-super"])


class UpstreamStatus(unittest.TestCase):
    def test_a_header_with_it(self):
        self.assertTrue(yc.upstream_status("A fix.\n\nUpstream-Status: Pending\n---\n"))
        self.assertTrue(yc.upstream_status("Upstream-Status: Inappropriate [Kario only]\n"))

    def test_a_header_without_it(self):
        self.assertFalse(yc.upstream_status("Kario's patch: debugger hooks.\n\n- JS_SetDebugHandler\n"))
        self.assertFalse(yc.upstream_status("Upstream-Status: maybe\n"))


MM_APPEND = '''FILESEXTRAPATHS:prepend := "${THISDIR}/files:"
SRC_URI:append = " \\
    file://0018-iface-modem-cell-info-without-a-SIM-or-with-it-locked.patch \\
    file://0019-shared-qmi-always-set-NMEA-types.patch \\
"
'''


class PatchGaps(unittest.TestCase):
    PATCHES = ["files/0018-iface-modem-cell-info-without-a-SIM-or-with-it-locked.patch",
               "files/0019-shared-qmi-always-set-NMEA-types.patch"]

    def test_applied(self):
        self.assertEqual(yc.patch_gaps([MM_APPEND], self.PATCHES), ([], []))

    # A backport added to files/ without its SRC_URI line builds, and the
    # image goes without it.
    def test_a_patch_left_out(self):
        patches = self.PATCHES + ["files/0020-shared-qmi-register-NMEA-types-indication-callbacks-earlier.patch"]
        self.assertEqual(yc.patch_gaps([MM_APPEND], patches),
                         (["files/0020-shared-qmi-register-NMEA-types-indication-callbacks-earlier.patch"], []))
        self.assertEqual(yc.patch_gaps([], ["0001-x.patch", "files/0002-y.diff"]), (["0001-x.patch", "files/0002-y.diff"], []))

    def test_a_name_without_its_file(self):
        self.assertEqual(yc.patch_gaps([MM_APPEND], self.PATCHES[:1]), ([], ["0019-shared-qmi-always-set-NMEA-types.patch"]))

    def test_how_recipes_name_them(self):
        recipe = ('SRC_URI = "git://example.org/q.git;branch=master;tag=v${PV} \\\n           file://kario-debugger.patch"\n'
                  'SRC_URI += "file://a.patch;striplevel=2 file://${BPN}-fix.patch"\n'
                  'SRC_URI:append:qemuarm64 = " file://sub/b.diff"\n'
                  'PATCHNAME = "c"\nSRC_URI:append = " file://${PATCHNAME}.patch ${@\'file://d.patch\' if True else \'\'}"\n')
        patches = ["files/kario-debugger.patch", "files/a.patch", "quickjs/quickjs-fix.patch", "files/sub/b.diff", "files/c.patch", "files/d.patch"]
        self.assertEqual(yc.patch_gaps([recipe], patches), ([], []))
        self.assertEqual(yc.patch_gaps([recipe, 'SRC_URI += "file://e.patch"\n'], patches[:1]),
                         ([], ["a.patch", "c.patch", "d.patch", "e.patch", "sub/b.diff"]))
        self.assertEqual(yc.patch_gaps([recipe.replace("file://d.patch", "file://d.cfg")], patches), (["files/d.patch"], []))

    def test_the_layer_s_recipes(self):
        found = 0
        for root, dirs, names in os.walk(LAYER):
            recipes = [n for n in names if n.endswith((".bb", ".bbappend"))]
            if not recipes:
                continue
            texts = []
            for n in recipes:
                with open(os.path.join(root, n), encoding="utf-8") as f:
                    text = f.read()
                # the requires beside it joined, as yocto-check joins them
                for req in re.findall(r"^require\s+([^\s/$]+)$", text, re.M):
                    with open(os.path.join(root, req), encoding="utf-8") as f:
                        text += "\n" + f.read()
                texts.append(text)
            patches = [os.path.relpath(os.path.join(d, n), root) for d, _, ns in os.walk(root) for n in ns if n.endswith(yc.PATCHES)]
            found += len(patches)
            self.assertEqual(yc.patch_gaps(texts, patches), ([], []), root)
        self.assertGreaterEqual(found, 22)

    # Nura's ModemManager (Alpine's main snapshot) has these location fixes
    # that 1.24.2 has not; the 6T's image is to match it (47-6t-checklist-part1.md
    # §14.30): each is backported and applied until OE's release has them.
    LOCATION_FIXES = ("90843b7a0d51f4422b7c51754c3282f0f6bb1280", "9c4aeeb33a1abdc513f315247bbd8120780675ed",
                      "81101b014755e98029aeb37593365fb52e4cd46b", "b529b69fb60b139222f1712957669b6da0e073bd",
                      "0d693047028e8abae3af473b8c1cdea7571ee1e1", "f51cc9488b94a53f411149b7cb5380c5839c3a27",
                      "0e1bfdb5b6c67475c01d8b60b38dff67173044b8", "efe507c240eab538d48a4e87a9e15f0d7187a0e8")

    def test_the_modemmanager_append_has_nura_s_location_fixes(self):
        here = os.path.join(LAYER, "recipes-connectivity", "modemmanager")
        appends = [n for n in os.listdir(here) if n.startswith("modemmanager_1.24") and n.endswith(".bbappend")]
        self.assertEqual(len(appends), 1, appends)
        with open(os.path.join(here, appends[0]), encoding="utf-8") as f:
            text = f.read()
        applied = {}
        names = sorted(n for n in os.listdir(os.path.join(here, "files")) if n.endswith(yc.PATCHES))
        for name in names:
            with open(os.path.join(here, "files", name), encoding="utf-8") as f:
                m = re.search(r"^Upstream-Status: Backport \[\S*/commit/([0-9a-f]{40})\]", f.read(), re.M)
            if m:
                applied[m.group(1)] = name
        for commit in self.LOCATION_FIXES:
            self.assertIn(commit, applied, f"no backport of ModemManager's {commit[:8]} in files/")
            self.assertTrue(f"file://{applied[commit]}" in text, f"{applied[commit]} is not in {appends[0]}'s SRC_URI")
        self.assertEqual(yc.patch_gaps([text], [f"files/{n}" for n in names]), ([], []))


class ShellUnitKillMode(unittest.TestCase):
    SHELL = "[Service]\nExecStart=/usr/bin/phone-shell --services system --gui auto\n"

    # KillMode=process left the panel's renderer running after the Shell on
    # the 6T (2026-11-24), and phone-display could not start again.
    def test_the_shell_s_group_is_killed(self):
        self.assertEqual(yc.shell_unit_kill_mode(self.SHELL + "KillMode=process\n"), "process")
        self.assertEqual(yc.shell_unit_kill_mode(self.SHELL + "KillMode=none\n"), "none")
        self.assertIsNone(yc.shell_unit_kill_mode(self.SHELL + "KillMode=mixed\n"))
        self.assertIsNone(yc.shell_unit_kill_mode(self.SHELL))

    def test_through_a_shell_and_other_units(self):
        self.assertEqual(yc.shell_unit_kill_mode("ExecStart=/bin/sh -c 'exec /usr/bin/phone-shell --script x'\nKillMode=process\n"), "process")
        self.assertIsNone(yc.shell_unit_kill_mode("ExecStart=/usr/bin/phone-audiod --run-dir /run/phone\nKillMode=process\n"))

    def test_the_layer_s_units(self):
        files = os.path.join(HERE, "..", "yocto", "meta-phone", "recipes-phone", "phone-fw", "files")
        for unit in ("phone-display.service", "phone-fdstore-check.service"):
            with open(os.path.join(files, unit), encoding="utf-8") as f:
                self.assertIsNone(yc.shell_unit_kill_mode(f.read()), unit)


class ShellStopKeptUnclean(unittest.TestCase):
    KEPT = "[Service]\nExecStart=/usr/bin/phone-shell --gui auto\nExecStopPost=-/usr/bin/phone-lastboot shell-stopped\n"

    # Without it a clean systemctl restart was kept as "exit-code (exited
    # 143)" on QEMU (yocto-shellwatchdog-test, 2026-12-12), and the next
    # Shell would say it restarted after a failure.
    def test_the_shell_s_143(self):
        self.assertTrue(yc.shell_stop_kept_unclean(self.KEPT))
        self.assertTrue(yc.shell_stop_kept_unclean(self.KEPT + "SuccessExitStatus=3 SIGTERM\n"))
        self.assertFalse(yc.shell_stop_kept_unclean(self.KEPT + "SuccessExitStatus=143\n"))
        self.assertFalse(yc.shell_stop_kept_unclean(self.KEPT + "SuccessExitStatus=3\nSuccessExitStatus=143 SIGUSR1\n"))

    def test_stops_not_kept(self):
        self.assertFalse(yc.shell_stop_kept_unclean("[Service]\nExecStart=/usr/bin/phone-shell --gui auto\n"))
        self.assertFalse(yc.shell_stop_kept_unclean("[Service]\nExecStopPost=/usr/bin/phone-lastboot show\n"))

    def test_the_layer_s_display_unit(self):
        path = os.path.join(HERE, "..", "yocto", "meta-phone", "recipes-phone", "phone-fw", "files", "phone-display.service")
        with open(path, encoding="utf-8") as f:
            self.assertFalse(yc.shell_stop_kept_unclean(f.read()))


class ShellUnitModemWaits(unittest.TestCase):
    GUI = "ExecStart=/usr/bin/phone-shell --services system --gui auto\n"

    # On the 6T's images 008 and 009 the Shell started 23 s after
    # basic.target, behind phone-telephonyd, ModemManager and the SIM's
    # session and carrier configuration (reports 008, 009).
    def test_after_the_modem_s_chain(self):
        unit = "[Unit]\nAfter=phone-imed.socket phone-telephonyd.service iwd.service\nAfter=ModemManager.service\n"
        self.assertEqual(yc.shell_unit_modem_waits(unit + "[Service]\n" + self.GUI), ["phone-telephonyd.service", "ModemManager.service"])
        self.assertEqual(yc.shell_unit_modem_waits("After=phone-qcom-pdc.service\n" + self.GUI), ["phone-qcom-pdc.service"])

    def test_wanted_only(self):
        self.assertEqual(yc.shell_unit_modem_waits("Wants=phone-telephonyd.service\nAfter=phone-pushd.service iwd.service\n" + self.GUI), [])

    def test_not_the_display_s_shell(self):
        self.assertEqual(yc.shell_unit_modem_waits("After=phone-telephonyd.service\nExecStart=/usr/bin/phone-shell --script x\n"), [])
        self.assertEqual(yc.shell_unit_modem_waits("After=phone-telephonyd.service\nExecStart=/usr/bin/phone-factory-test --serve\n"), [])

    def test_the_layer_s_display_unit(self):
        path = os.path.join(HERE, "..", "yocto", "meta-phone", "recipes-phone", "phone-fw", "files", "phone-display.service")
        with open(path, encoding="utf-8") as f:
            text = f.read()
        self.assertIn("Wants=", text)
        self.assertIn("phone-telephonyd.service", " ".join(re.findall(r"^Wants=(.*)$", text, re.M)))
        self.assertEqual(yc.shell_unit_modem_waits(text), [])


LAYER = os.path.join(HERE, "..", "yocto", "meta-phone")
# The drop-in tools/sku.py wrote for phone-nfcd on the 6T, which phone-sku
# installed, until phone-nfcnetlink took its capability (2026-12-23): the
# host's network namespace and CAP_NET_ADMIN.
OLD_NFCD_NETLINK = ("[Service]\nPrivateNetwork=no\nRestrictAddressFamilies=\nRestrictAddressFamilies=AF_UNIX AF_NETLINK AF_NFC\n"
                    "AmbientCapabilities=\nAmbientCapabilities=CAP_NET_ADMIN\nCapabilityBoundingSet=\n"
                    "CapabilityBoundingSet=CAP_NET_ADMIN\nDevicePolicy=closed\n")
OLD_SKU_INSTALL = ('    if [ "${PHONE_SKU_NFC_NETLINK}" = 1 ]; then\n'
                   "        install -D -m 0644 ${S}/nfcd-netlink.conf ${D}${systemd_system_unitdir}/phone-nfcd.service.d/netlink.conf\n"
                   "    fi\n")


class OfflineUnits(unittest.TestCase):
    NFCD = "[Service]\nExecStart=/usr/bin/phone-nfcd --run-dir /run/phone --state-dir /var/lib/phone\nCapabilityBoundingSet=\n"

    # For the 6T's NFC the shared phone-nfcd.service lost its private
    # network namespace on every board (wt-6tnfc, 2026-11-28).
    def test_the_6t_s_loosening_in_the_shared_unit(self):
        self.assertEqual(yc.offline_unit_problem(self.NFCD + "RestrictAddressFamilies=AF_UNIX AF_NETLINK AF_NFC\n"), "no PrivateNetwork=yes")
        self.assertEqual(yc.offline_unit_problem(self.NFCD + "PrivateNetwork=yes\nRestrictAddressFamilies=AF_UNIX AF_NETLINK AF_NFC\n"),
                         "address families besides AF_UNIX: AF_NETLINK AF_NFC")

    def test_offline(self):
        for unit in ("PrivateNetwork=yes\nRestrictAddressFamilies=AF_UNIX\n", "PrivateNetwork=true\nRestrictAddressFamilies=none\n",
                     "PrivateNetwork=yes\nRestrictAddressFamilies=AF_UNIX AF_NETLINK\nRestrictAddressFamilies=~AF_NETLINK\n"):
            self.assertIsNone(yc.offline_unit_problem(self.NFCD + unit), unit)

    # Later assignments (a drop-in's too) go over or into earlier ones.
    def test_merged_as_systemd_does(self):
        for unit, why in (
            ("PrivateNetwork=yes\nPrivateNetwork=no\nRestrictAddressFamilies=AF_UNIX\n", "no PrivateNetwork=yes"),
            ("PrivateNetwork=yes\n", "address families besides AF_UNIX: every one"),
            ("PrivateNetwork=yes\nRestrictAddressFamilies=~AF_INET AF_INET6\n", "address families besides AF_UNIX: every one but AF_INET AF_INET6"),
            ("PrivateNetwork=yes\nRestrictAddressFamilies=AF_UNIX\nRestrictAddressFamilies=AF_NETLINK\n", "address families besides AF_UNIX: AF_NETLINK"),
            ("PrivateNetwork=yes\nRestrictAddressFamilies=AF_UNIX\nRestrictAddressFamilies=\n", "address families besides AF_UNIX: every one"),
        ):
            self.assertEqual(yc.offline_unit_problem(self.NFCD + unit), why, unit)
        self.assertEqual(yc.unit_network("PrivateNetwork=yes\nRestrictAddressFamilies=AF_UNIX\n[Service]\nPrivateNetwork=no\n"
                                         "RestrictAddressFamilies=\nRestrictAddressFamilies=AF_UNIX AF_NFC\n"), (False, True, {"AF_UNIX", "AF_NFC"}))

    # The 6T's drop-in gave phone-nfcd CAP_NET_ADMIN for the kernel's NFC
    # commands (until 2026-12-23): phone-nfcnetlink's instances hold it now,
    # and phone-nfcd's unit none on any board.
    def test_capabilities(self):
        base = self.NFCD.replace("CapabilityBoundingSet=\n", "") + "PrivateNetwork=yes\nRestrictAddressFamilies=AF_UNIX\n"
        for unit, why in (
            ("", "a bounding set of every capability (no CapabilityBoundingSet=)"),
            ("CapabilityBoundingSet=\n", None),
            ("CapabilityBoundingSet=CAP_KILL\nCapabilityBoundingSet=~CAP_KILL\n", None),
            ("CapabilityBoundingSet=~CAP_SYS_ADMIN\n", "a bounding set of every capability but CAP_SYS_ADMIN"),
            ("CapabilityBoundingSet=\nCapabilityBoundingSet=CAP_NET_ADMIN\n", "a bounding set of CAP_NET_ADMIN"),
            ("CapabilityBoundingSet=\nAmbientCapabilities=CAP_NET_ADMIN\n", "ambient capabilities of CAP_NET_ADMIN"),
            ("CapabilityBoundingSet=\nAmbientCapabilities=~CAP_KILL\n", "ambient capabilities of every capability but CAP_KILL"),
            ("CapabilityBoundingSet=\nAmbientCapabilities=CAP_NET_ADMIN\nAmbientCapabilities=\n", None),
        ):
            self.assertEqual(yc.offline_unit_problem(base + unit), why, unit)
        caps = "".join(line + "\n" for line in OLD_NFCD_NETLINK.splitlines() if line.startswith(("[", "Ambient", "Capability")))
        self.assertEqual(yc.offline_unit_problem(self.NFCD + "PrivateNetwork=yes\nRestrictAddressFamilies=AF_UNIX\n" + caps),
                         "ambient capabilities of CAP_NET_ADMIN")
        self.assertEqual(yc.offline_unit_problem(self.NFCD + "PrivateNetwork=yes\nRestrictAddressFamilies=AF_UNIX\n" + OLD_NFCD_NETLINK),
                         "no PrivateNetwork=yes")

    # The unit's checks read it alone: phone-sku installed the 6T's drop-in
    # beside it (tools/sku.py's, until 2026-12-23).
    def test_drop_ins(self):
        old = "do_install() {\n" + OLD_SKU_INSTALL + '}\nFILES:${PN} = "${systemd_system_unitdir}/phone-nfcd.service.d"\n'
        sku = os.path.join("recipes-phone", "phone-sku", "phone-sku_0.1.bb")
        self.assertEqual(yc.offline_drop_ins({sku: old}, {}), [(sku, "phone-nfcd.service")])
        self.assertEqual(yc.offline_drop_ins({sku: "FILES:${PN} = \"${systemd_unitdir}/system/phone-nfcd.service.d\"\n"}, {}),
                         [(sku, "phone-nfcd.service")])
        conf = "recipes-phone/phone-fw/files/phone-nfcd.service.d/netlink.conf"
        self.assertEqual(yc.offline_drop_ins({}, {"phone-nfcd.service": [conf]}), [(conf, "phone-nfcd.service")])
        other = "install -D -m 0644 ${S}/a.conf ${D}${systemd_system_unitdir}/phone-audiod.service.d/hal-call.conf\n"
        self.assertEqual(yc.offline_drop_ins({sku: other + "# phone-nfcd.service.d\n"}, {"phone-smsd.service": ["a.conf"]}), [])

    def test_the_layer_s_units(self):
        for unit in yc.OFFLINE_UNITS:
            with open(os.path.join(LAYER, "recipes-phone", "phone-fw", "files", unit), encoding="utf-8") as f:
                self.assertIsNone(yc.offline_unit_problem(f.read()), unit)
        files = [os.path.relpath(os.path.join(d, n), LAYER) for d, _, names in os.walk(LAYER) for n in names]
        self.assertEqual(yc.offline_drop_ins(layer_recipes(), yc.unit_drop_ins(files)), [])


class NetworkOnline(unittest.TestCase):
    CONSOLE = "[Match]\nName=dbg0\n\n[Network]\nAddress=172.16.42.1/24\nDHCPServer=yes\n"

    # The USB console's link counted for networkd's online state: with the
    # cable out the state was offline, and timesyncd left a freshly flashed
    # 6T's clock at 2026-03-13 on Wi-Fi and mobile data (report 011,
    # 2026-11-29).
    def test_the_console_link_of_bd0a31d(self):
        self.assertEqual(yc.network_online_problem(self.CONSOLE), "no RequiredForOnline=no")
        self.assertEqual(yc.network_online_problem(self.CONSOLE + "\n[Link]\nRequiredForOnline=yes\n"), "RequiredForOnline=yes")
        self.assertEqual(yc.network_online_problem(self.CONSOLE + "\n[Link]\nRequiredForOnline=no\nRequiredForOnline=carrier\n"),
                         "RequiredForOnline=carrier")
        self.assertEqual(yc.network_online_problem(self.CONSOLE.replace("[Network]", "[Network]\nRequiredForOnline=no")),
                         "no RequiredForOnline=no")

    def test_out_of_the_online_state(self):
        for link in ("RequiredForOnline=no\n", "RequiredForOnline=false\n", "Unmanaged=yes\n", "# comment\nUnmanaged=true\n"):
            self.assertIsNone(yc.network_online_problem(self.CONSOLE + "\n[Link]\n" + link), link)

    def test_the_layer_s_files(self):
        found = 0
        for root, _, files in os.walk(LAYER):
            for name in files:
                if name.endswith(".network"):
                    found += 1
                    with open(os.path.join(root, name), encoding="utf-8") as f:
                        self.assertIsNone(yc.network_online_problem(f.read()), name)
        self.assertGreaterEqual(found, 3)


class SkuOnlyFiles(unittest.TestCase):
    def recipe(self):
        with open(os.path.join(LAYER, "recipes-phone", "phone-sku", "phone-sku_0.1.bb"), encoding="utf-8") as f:
            return f.read()

    def test_the_layer_s_recipe(self):
        self.assertEqual(yc.sku_only_problems(self.recipe()), [])

    # A file of some SKUs fetched for every SKU: do_fetch stops the build of
    # each of the others (the 6T's drop-in for phone-nfcd was one).
    def test_fetched_for_every_sku(self):
        recipe = self.recipe().replace("file://source.txt", "file://source.txt file://audiod-hal.conf", 1)
        self.assertEqual(yc.sku_only_problems(recipe), ["fetches audiod-hal.conf without PHONE_SKU_AUDIOD_HAL: tools/sku.py writes it "
                                                        "for some SKUs only, and do_fetch stops the others"])
        recipe = self.recipe().replace("d.getVar('PHONE_SKU_DTB')", "True")
        self.assertIn("fetches overlay.dts without PHONE_SKU_DTB", yc.sku_only_problems(recipe)[0])

    def test_not_fetched_or_used_unguarded(self):
        recipe = re.sub(r" *\$\{@'file://audiod-hal\.conf'[^}]*\}", "", self.recipe())
        self.assertEqual(yc.sku_only_problems(recipe), ["does not fetch audiod-hal.conf, which tools/sku.py writes where it sets PHONE_SKU_AUDIOD_HAL"])
        recipe = self.recipe().replace('if [ "${PHONE_SKU_AUDIOD_HAL}" = 1 ]; then', 'if true; then')
        got = yc.sku_only_problems(recipe)
        self.assertEqual(len(got), 1)
        self.assertRegex(got[0], r"^line \d+ uses audiod-hal.conf outside an if on PHONE_SKU_AUDIOD_HAL$")


class SkuEnabledUnits(unittest.TestCase):
    SKU = os.path.join("recipes-phone", "phone-sku", "phone-sku_0.1.bb")
    FW = os.path.join("recipes-phone", "phone-fw", "phone-fw_0.1.bb")
    WHY = "which it enables where its kas overlay sets PHONE_SKU_NFC_NETLINK"

    def test_the_layer_s_recipes(self):
        recipes = layer_recipes()
        self.assertEqual(yc.sku_enabled_problems(recipes), [])
        self.assertIn(self.SKU, recipes)
        self.assertNotIn("phone-nfcd.service.d", recipes[self.SKU])

    # phone-nfcnetlink@'s instances hold CAP_NET_ADMIN: its socket is for a
    # board whose NFC is the kernel's subsystem alone (the 6T), which
    # before had phone-sku install phone-nfcd a drop-in giving it that
    # capability (until 2026-12-23).
    def test_enabled_for_every_sku(self):
        recipes = layer_recipes()
        sku, fw = recipes[self.SKU], recipes[self.FW]
        got = yc.sku_enabled_problems(dict(recipes, **{self.SKU: sku.replace('if [ "${PHONE_SKU_NFC_NETLINK}" = 1 ]; then',
                                                                             "if true; then")}))
        self.assertEqual(len(got), 1)
        self.assertEqual(got[0][0], self.SKU)
        self.assertRegex(got[0][1], r"^line \d+ enables phone-nfcnetlink.socket outside an if on PHONE_SKU_NFC_NETLINK$")
        every = 'SYSTEMD_SERVICE:${PN} += "phone-nfcnetlink.socket"\n'
        self.assertEqual(yc.sku_enabled_problems(dict(recipes, **{self.FW: fw + every})), [
            (self.FW, "enables phone-nfcnetlink.socket for every SKU (SYSTEMD_SERVICE), which phone-sku enables where its kas "
                      "overlay sets PHONE_SKU_NFC_NETLINK alone")])

    def test_not_enabled(self):
        recipes = layer_recipes()
        old = re.sub(r"(?m)^.*\bln -s \.\./phone-nfcnetlink\.socket .*\n", "", recipes[self.SKU])
        self.assertNotEqual(old, recipes[self.SKU])
        self.assertEqual(yc.sku_enabled_problems(dict(recipes, **{self.SKU: old})), [
            (self.SKU, f"does not enable phone-nfcnetlink.socket, {self.WHY}")])
        old = re.sub(r'(?s)    # Where the board.s NFC is the kernel.s subsystem.*?\n    fi\n', OLD_SKU_INSTALL, recipes[self.SKU])
        self.assertIn("phone-nfcd.service.d", old)
        self.assertEqual(yc.sku_enabled_problems(dict(recipes, **{self.SKU: old})), [
            (self.SKU, f"does not enable phone-nfcnetlink.socket, {self.WHY}")])
        self.assertEqual(yc.offline_drop_ins({self.SKU: old}, {}), [(self.SKU, "phone-nfcd.service")])


class ScreenUnitsGivenUp(unittest.TestCase):
    GUI = "ExecStart=/usr/bin/phone-shell --services system --gui auto\n"
    KEPT = "[Unit]\nStartLimitIntervalSec=0\n[Service]\nRestart=on-failure\nRestartSec=1\n"

    def test_systemd_s_defaults(self):
        # phone-keystored.service as it was: five crashes in half a second
        # and its socket closes until the phone restarts.
        self.assertEqual(yc.given_up("[Service]\nExecStart=/usr/bin/phone-keystored\nRestart=on-failure\n"), [
            "given up for good after 5 failures in 10 s (StartLimitIntervalSec=0 never does)",
            "started again 100 ms after a failure (RestartSec=1 at least, or one failing at once spins)"])
        self.assertEqual(yc.given_up("[Unit]\nStartLimitIntervalSec=0\n"), ["not started again when it fails (no Restart=)"])

    def test_never_given_up(self):
        self.assertEqual(yc.given_up(self.KEPT), [])
        self.assertEqual(yc.given_up("StartLimitBurst=0\nRestart=always\nRestartSec=2s\n"), [])
        self.assertEqual(yc.given_up("StartLimitIntervalSec=0\nRestart=always\nRestartSec=500ms\n"),
                         ["started again 100 ms after a failure (RestartSec=1 at least, or one failing at once spins)"])

    def test_the_shell_and_what_it_wants(self):
        units = {"phone-display.service": "[Unit]\nWants=phone-keystored.socket phone-x.service iwd.service\n[Service]\n" + self.GUI + "Restart=on-failure\nRestartSec=1\n",
                 "phone-keystored.service": self.KEPT, "phone-x.service": "Restart=no\n", "phone-other.service": "Restart=no\n"}
        got = yc.screen_units_given_up(units)
        self.assertEqual([u for u, _ in got], ["phone-display.service", "phone-x.service", "phone-x.service"])
        self.assertEqual(yc.screen_units_given_up({"phone-selftest.service": "ExecStart=/usr/bin/phone-shell --selftest\n"}), [])

    def test_a_wanted_service_after_the_modem(self):
        # phone-smsd.service as it was: the conversations came with the
        # modem, 23 s after the Shell on the 6T.
        units = {"phone-display.service": "Wants=phone-smsd.service phone-telephonyd.service\n" + self.GUI,
                 "phone-smsd.service": "After=systemd-tmpfiles-setup.service phone-telephonyd.service\n",
                 "phone-telephonyd.service": "After=ModemManager.service\n"}
        self.assertEqual(yc.wanted_modem_waits(units), [("phone-smsd.service", "phone-telephonyd.service")])
        units["phone-smsd.service"] = "After=systemd-tmpfiles-setup.service\n"
        self.assertEqual(yc.wanted_modem_waits(units), [])

    # wt-evalinit (2026-12-13): phone-nfcd, phone-displayd and phone-pushgw
    # were restarted 100 ms after a failure and given up after 5 in 10 s,
    # phone-factory and phone-charger given up the same: a few crashes on a
    # tag left the phone without NFC until a restart.
    def test_the_other_long_running_services(self):
        nfcd = "[Service]\nExecStart=/usr/bin/phone-nfcd --run-dir /run/phone\nOOMScoreAdjust=-200\nRestart=on-failure\n"
        units = {"phone-display.service": "Wants=phone-keystored.socket\n" + self.GUI,
                 "phone-keystored.service": "Restart=on-failure\n", "phone-nfcd.service": nfcd,
                 "phone-charger.service": "[Service]\nRestart=on-failure\nRestartSec=2\n",
                 "phone-wipe.service": "[Service]\nType=oneshot\n", "phone-new.service": "Restart=on-failure\n"}
        self.assertEqual(yc.services_given_up(units), [
            ("phone-charger.service", "given up for good after 5 failures in 10 s (StartLimitIntervalSec=0 never does)"),
            ("phone-nfcd.service", "given up for good after 5 failures in 10 s (StartLimitIntervalSec=0 never does)"),
            ("phone-nfcd.service", "started again 100 ms after a failure (RestartSec=1 at least, or one failing at once spins)")])
        units["phone-nfcd.service"] = nfcd.replace("[Service]", "[Unit]\nStartLimitIntervalSec=0\n[Service]") + "RestartSec=1\n"
        units["phone-charger.service"] = self.KEPT
        self.assertEqual(yc.services_given_up(units), [])

    # wt-svcusermediad (2026-12-15): phone-camerad@'s instances, one for
    # each of phone-mediad's connections to phone-camerad.socket
    # (Accept=yes), are never started again: an instance started again
    # would wait on the same connection for the request the one before read.
    def test_one_for_each_connection(self):
        inst = "[Service]\nExecStart=/usr/lib/phone/bin/phone-camerastart\nOOMScoreAdjust=-200\n"
        for restart in ("", "Restart=no\n", "Restart=on-failure\nRestart=no\n"):
            self.assertEqual(yc.services_given_up({"phone-camerad@.service": inst + restart}), [], restart)
        self.assertEqual(yc.services_given_up({"phone-camerad@.service": inst + "Restart=on-failure\n"}), [
            ("phone-camerad@.service", "Restart=on-failure, but PER_CONNECTION says an instance started again gets "
                                       "the connection whose request the one before read")])
        named = {n for names in yc.OOM_SCORES.values() for n in names}
        self.assertEqual(sorted(set(yc.PER_CONNECTION) - named), [])

    def test_the_layer_s_units(self):
        units = {}
        for d, _, names in os.walk(os.path.join(HERE, "..", "yocto", "meta-phone")):
            for n in names:
                if n.endswith(".service"):
                    with open(os.path.join(d, n), encoding="utf-8") as f:
                        units[n] = f.read()
        self.assertIn("phone-smsd.service", yc.screen_wants(units)["phone-display.service"])
        self.assertEqual(yc.screen_units_given_up(units), [])
        self.assertEqual(yc.wanted_modem_waits(units), [])
        self.assertIn("phone-nfcd.service", units)
        self.assertEqual(yc.services_given_up(units), [])


class WipeRaces(unittest.TestCase):
    WIPE = ("[Unit]\nDefaultDependencies=no\nRequiresMountsFor=/var/lib\nAfter=local-fs.target\n"
            "Before=sysinit.target systemd-tmpfiles-setup.service iwd.service bluetooth.service\n")
    LASTBOOT = ("[Unit]\nDefaultDependencies=no\nRequiresMountsFor=/var/lib/phone\n"
                "After=local-fs.target phone-clock.service\nBefore=phone-display.service systemd-pstore.service shutdown.target\n")

    # wt-evalinit (2026-12-13): phone-lastboot wrote its record under
    # /var/lib/phone while a factory reset's rm -rf emptied it, neither
    # started after the other.
    def test_lastboot_beside_the_wipe(self):
        units = {"phone-wipe.service": self.WIPE, "phone-lastboot.service": self.LASTBOOT,
                 "phone-clock.service": "[Unit]\nDefaultDependencies=no\nRequiresMountsFor=/var/lib/slots\nAfter=local-fs.target\n"}
        self.assertEqual(yc.wipe_races(units), ["phone-lastboot.service"])
        units["phone-wipe.service"] = self.WIPE.replace("bluetooth.service\n", "bluetooth.service phone-lastboot.service\n")
        self.assertEqual(yc.wipe_races(units), [])
        units["phone-wipe.service"] = self.WIPE
        units["phone-lastboot.service"] = self.LASTBOOT + "After=phone-wipe.service\n"
        self.assertEqual(yc.wipe_races(units), [])

    def test_through_what_lies_between(self):
        units = {"phone-wipe.service": self.WIPE,
                 "phone-x.service": "DefaultDependencies=no\nRequiresMountsFor=/var/lib/iwd/x\nAfter=systemd-tmpfiles-setup.service\n",
                 "phone-y.service": "DefaultDependencies=false\nRequiresMountsFor=/var/\nAfter=phone-z.service\n",
                 "phone-z.service": "After=sysinit.target\n",
                 "phone-v.service": "RequiresMountsFor=/var/lib/phone\n"}
        self.assertEqual(yc.wipe_races(units), [])
        units["phone-z.service"] = "After=local-fs.target\n"
        self.assertEqual(yc.wipe_races(units), ["phone-y.service"])
        self.assertEqual(yc.wipe_races({"phone-y.service": units["phone-y.service"]}), [])

    def test_what_data_wipe_empties(self):
        with open(os.path.join(LAYER, "recipes-phone", "phone-wipe", "files", "data-wipe"), encoding="utf-8") as f:
            dirs = re.search(r"^\tfor d in ([\w ]+); do$", f.read(), re.M).group(1).split()
        self.assertEqual(sorted(yc.WIPED), sorted("/var/lib/" + d for d in dirs))

    def test_the_layer_s_units(self):
        units = {}
        for d, _, names in os.walk(LAYER):
            for n in names:
                if n.endswith(".service"):
                    with open(os.path.join(d, n), encoding="utf-8") as f:
                        units[n] = f.read()
        self.assertIn("phone-lastboot.service", units)
        self.assertEqual(yc.wipe_races(units), [])


class RestartsReset(unittest.TestCase):
    TELEPHONYD = "[Service]\nExecStart=/usr/bin/phone-telephonyd\nRestart=on-failure\nRestartSec=1\n"

    # wt-telephonydrestartcount (2026-12-13): phone-telephonyd.service let
    # no message through, so systemd would have ignored telephonyd's
    # RESTART_RESET=1, its restarts staying 30 s apart after five in a boot.
    def test_what_systemd_takes(self):
        self.assertTrue(yc.restart_reset_unheard(self.TELEPHONYD))
        self.assertFalse(yc.restart_reset_unheard(self.TELEPHONYD + "NotifyAccess=main\n"))
        self.assertFalse(yc.restart_reset_unheard(self.TELEPHONYD + "NotifyAccess=all\n"))
        self.assertTrue(yc.restart_reset_unheard(self.TELEPHONYD + "NotifyAccess=main\nNotifyAccess=none\n"))

    def test_what_makes_main_the_default(self):
        self.assertFalse(yc.restart_reset_unheard(self.TELEPHONYD + "Type=notify\n"))
        self.assertFalse(yc.restart_reset_unheard(self.TELEPHONYD + "WatchdogSec=60s\n"))
        self.assertTrue(yc.restart_reset_unheard(self.TELEPHONYD + "WatchdogSec=0\n"))
        self.assertFalse(yc.restart_reset_unheard(self.TELEPHONYD + "FileDescriptorStoreMax=512\n"))

    def test_the_layer_s_units(self):
        units = {}
        for d, _, names in os.walk(LAYER):
            for n in names:
                if n.endswith(".service"):
                    with open(os.path.join(d, n), encoding="utf-8") as f:
                        units[n] = f.read()
        for u in yc.RESTARTS_RESET:
            self.assertIn(u, units)
            self.assertFalse(yc.restart_reset_unheard(units[u]), u)

    # 69f8521's phone-nfcd lengthened its restarts (RestartSteps=5, up to a
    # minute) and never had them counted from naught again: after five
    # crashes in a boot every later one left NFC off for a minute
    # (wt-nfcdrestartreset, 2026-12-14). Each unit of the layer that
    # lengthens its restarts has its program reset them (upstream daemons'
    # drop-ins are reset from outside: ModemManager's, iwd's and
    # bluetoothd's by the Shell, shell/radios.go), and a
    # Go service of programs/ does it through sdwatch.WatchSteady.
    def test_every_unit_that_lengthens_its_restarts(self):
        units = layer_units()
        steps = sorted(u for u, text in units.items() if re.search(r"^RestartSteps=", text, re.M))
        self.assertEqual(steps, ["phone-display.service", "phone-nfcd.service", "phone-telephonyd.service"])
        self.assertEqual(sorted(yc.RESTARTS_RESET), steps)
        for u in steps:
            d = os.path.join(HERE, "..", "programs", u.removeprefix("phone-").removesuffix(".service"))
            if not os.path.isdir(d):
                continue
            src = ""
            for f in os.listdir(d):
                if f.endswith(".go") and not f.endswith("_test.go"):
                    with open(os.path.join(d, f), encoding="utf-8") as fh:
                        src += fh.read()
            self.assertIn("sdwatch.WatchSteady(", src, u)


class OOMScores(unittest.TestCase):
    SMSD = "[Service]\nExecStart=/usr/bin/phone-smsd --run-dir /run/phone\nRestart=always\n"

    def units(self):
        units = {}
        for d, _, names in os.walk(LAYER):
            for n in names:
                if n.endswith(".service"):
                    with open(os.path.join(d, n), encoding="utf-8") as f:
                        units[n] = f.read()
        return units

    # wt-lowmem (2026-11-30) placed the Shell, its renderer and telephonyd;
    # every other service stayed at 0 beside the app in front.
    def test_left_at_0(self):
        self.assertEqual(yc.oom_score_problem("phone-smsd.service", self.SMSD),
                         "OOMScoreAdjust=unset (0), but its place in OOM_SCORES is -200 (docs/17 §5.6)")
        self.assertEqual(yc.oom_score_problem("phone-new.service", self.SMSD),
                         "no place for the kernel's OOM killer, so it stays at 0 beside the app in front: "
                         "give it one in OOM_SCORES and docs/17 §5.6")
        self.assertEqual(yc.oom_score_problem("phone-new.service", self.SMSD + "OOMScoreAdjust=-200\n"),
                         "no place for the kernel's OOM killer (OOMScoreAdjust=-200): give it one in OOM_SCORES and docs/17 §5.6")

    def test_the_last_assignment_counts(self):
        self.assertIsNone(yc.oom_score_problem("phone-smsd.service", self.SMSD + "OOMScoreAdjust=-200\n"))
        self.assertEqual(yc.oom_score_problem("phone-smsd.service", self.SMSD + "OOMScoreAdjust=-200\nOOMScoreAdjust=-900\n"),
                         "OOMScoreAdjust=-900, but its place in OOM_SCORES is -200 (docs/17 §5.6)")

    def test_needing_no_place(self):
        for name, text in (("phone-wipe.service", "[Service]\nType=oneshot\nExecStart=/usr/lib/phone/data-wipe\n"),
                           ("phone-display.service", "[Service]\nExecStart=/usr/bin/phone-shell --services system --gui auto\n"),
                           ("phone-fdstore-check.service", "[Service]\nExecStart=/bin/sh -c 'exec /usr/bin/phone-shell --script x'\n"),
                           ("phone-gui-console.service", "[Service]\nExecStart=/usr/libexec/phone/gui-console\n")):
            self.assertIsNone(yc.oom_score_problem(name, text), name)

    # wt-servicescores (2026-12-03) left ModemManager, which calls go
    # through, at upstream's 0, and iwd and bluetoothd with it.
    def test_an_upstream_unit_by_its_drop_in(self):
        files = ["recipes-connectivity/modemmanager/files/ModemManager.service.d/phone-oom.conf",
                 "recipes-connectivity/modemmanager/files/ModemManager.service.d/10-board.conf",
                 "dynamic-layers/rauc/recipes-core/rauc/files/phone-priority.conf",
                 "recipes-phone/phone-fw/files/phone-smsd.service"]
        self.assertEqual(yc.unit_drop_ins(files), {"ModemManager.service": files[1::-1]})
        found = [u for u, _ in yc.oom_problems({}, {"ModemManager.service": ["[Service]\nOOMScoreAdjust=-900\n"],
                                                    "rauc.service": ["[Service]\nNice=10\n"]})]
        self.assertNotIn("ModemManager.service", found)
        self.assertNotIn("rauc.service", found)
        self.assertIn(("ModemManager.service", None), yc.oom_problems({}, {}))
        self.assertIn(("ModemManager.service", "OOMScoreAdjust=-200, but its place in OOM_SCORES is -900 (docs/17 §5.6)"),
                      yc.oom_problems({}, {"ModemManager.service": ["OOMScoreAdjust=-900\n", "OOMScoreAdjust=-200\n"]}))

    # wt-btrestart (2026-12-04): upstream's bluetooth.service has its
    # Restart= commented out, and meta-phone's drop-in gave bluetoothd a
    # place only: once ended, it stayed gone.
    def test_an_upstream_unit_started_again(self):
        oom = "[Service]\nOOMScoreAdjust=-200\n"
        restart = "[Unit]\nStartLimitIntervalSec=0\n[Service]\nRestart=on-failure\nRestartSec=2\n"
        mm = {"ModemManager.service": [restart]}
        self.assertEqual(yc.upstream_given_up({"bluetooth.service": [oom], "iwd.service": [restart]} | mm), [
            ("bluetooth.service", "given up for good after 5 failures in 10 s (StartLimitIntervalSec=0 never does)"),
            ("bluetooth.service", "not started again when it fails (no Restart=)")])
        self.assertEqual(len(yc.upstream_given_up({})), 6)
        self.assertEqual(yc.upstream_given_up({"bluetooth.service": [oom, restart], "iwd.service": [oom, restart]} | mm), [])

    # wt-iwdrestart (2026-12-05): upstream's iwd.service restarts iwd, but
    # 100 ms after a failure and only 5 times in 10 s: a crash loop left
    # the phone without Wi-Fi. Its drop-ins alone must hold it up.
    def test_an_upstream_unit_restarted_too_soon(self):
        restart = "[Unit]\nStartLimitIntervalSec=0\n[Service]\nRestart=on-failure\nRestartSec=2\n"
        self.assertEqual(yc.upstream_given_up({"bluetooth.service": [restart], "iwd.service": ["[Service]\nRestart=on-failure\n"],
                                               "ModemManager.service": [restart]}), [
            ("iwd.service", "given up for good after 5 failures in 10 s (StartLimitIntervalSec=0 never does)"),
            ("iwd.service", "started again 100 ms after a failure (RestartSec=1 at least, or one failing at once spins)")])

    # wt-evalinit (2026-12-13): upstream's ModemManager.service restarts it
    # only after a signal (Restart=on-abort), 100 ms later and 5 times in
    # 10 s, and the layer's drop-ins gave it its place and the emergency
    # numbers only: a crash loop (its SIGSEGVs on the 6T) left the phone
    # without calls, emergency calls too, until a restart.
    def test_modemmanager_started_again(self):
        oom = "[Service]\nOOMScoreAdjust=-900\n"
        emergency = "[Service]\nEnvironment=MM_EMERGENCY_NUMBERS_FILE=/run/phone/telephony/emergency-numbers\n"
        restart = "[Unit]\nStartLimitIntervalSec=0\n[Service]\nRestart=on-failure\nRestartSec=1\n"
        kept = {"bluetooth.service": [restart], "iwd.service": [restart]}
        self.assertEqual(yc.upstream_given_up(kept | {"ModemManager.service": [oom, emergency]}), [
            ("ModemManager.service", "given up for good after 5 failures in 10 s (StartLimitIntervalSec=0 never does)"),
            ("ModemManager.service", "not started again when it fails (no Restart=)")])
        self.assertEqual(yc.upstream_given_up(kept | {"ModemManager.service": [oom, restart, emergency]}), [])

    def test_a_drop_in_after_its_unit(self):
        units = {"phone-smsd.service": self.SMSD + "OOMScoreAdjust=-200\n"}
        self.assertNotIn("phone-smsd.service", [u for u, _ in yc.oom_problems(units, {})])
        self.assertIn(("phone-smsd.service", "OOMScoreAdjust=-900, but its place in OOM_SCORES is -200 (docs/17 §5.6)"),
                      yc.oom_problems(units, {"phone-smsd.service": ["[Service]\nOOMScoreAdjust=-900\n"]}))

    def test_a_drop_in_no_recipe_installs(self):
        f = "recipes-connectivity/modemmanager/files/ModemManager.service.d/phone-oom.conf"
        fetch = 'SRC_URI += "file://ModemManager.service.d/phone-oom.conf"\n'
        install = ("\tinstall -m 0644 ${UNPACKDIR}/ModemManager.service.d/phone-oom.conf "
                   "${D}${systemd_system_unitdir}/ModemManager.service.d/phone-oom.conf\n")
        self.assertTrue(yc.drop_in_unused(f, []))
        self.assertTrue(yc.drop_in_unused(f, [fetch]))
        self.assertTrue(yc.drop_in_unused(f, [install]))
        self.assertFalse(yc.drop_in_unused(f, ["# patches\n", fetch + install]))

    def test_a_score_astray(self):
        self.assertTrue(yc.oom_score_astray("recipes-x/x/files/phone-oom.conf", "[Service]\nOOMScoreAdjust=-900\n"))
        self.assertFalse(yc.oom_score_astray("recipes-x/x/files/x.service.d/phone-oom.conf", "[Service]\nOOMScoreAdjust=-900\n"))
        self.assertFalse(yc.oom_score_astray("recipes-x/x/files/phone-priority.conf", "[Service]\nNice=10\n"))

    def test_the_layer_s_units(self):
        units = self.units()
        files = [os.path.relpath(os.path.join(d, n), LAYER) for d, _, names in os.walk(LAYER) for n in names]
        drop_ins = {}
        for u, fs in yc.unit_drop_ins(files).items():
            drop_ins[u] = []
            for f in fs:
                with open(os.path.join(LAYER, f), encoding="utf-8") as fh:
                    drop_ins[u].append(fh.read())
        self.assertEqual(yc.oom_problems(units, drop_ins), [])
        self.assertEqual(yc.upstream_given_up(drop_ins), [])
        astray = []
        for f in files:
            if f.endswith(".conf"):
                with open(os.path.join(LAYER, f), encoding="utf-8") as fh:
                    if yc.oom_score_astray(f, fh.read()):
                        astray.append(f)
        self.assertEqual(astray, [])
        named = [n for names in yc.OOM_SCORES.values() for n in names]
        self.assertEqual(len(named), len(set(named)))
        self.assertEqual(sorted(set(yc.OOM_UNSCORED) - set(units)), [])


class StopTimeouts(unittest.TestCase):
    # wt-stoptimeout (2026-12-13): the layer left systemd's 90 s stop
    # timeout, so a power-off or a restart waited 90 s for any one service
    # that ignored SIGTERM (yocto/qemu-stoptimeout.sh).
    def test_the_manager_s_default(self):
        self.assertEqual(yc.stop_default_problem({}),
                         "no system.conf.d drop-in of the layer sets DefaultTimeoutStopSec, so systemd's own 90 s holds")
        self.assertEqual(yc.stop_default_problem({"00-systemd-conf.conf": "[Manager]\nDefaultTimeoutStartSec=240s\n"}),
                         "no system.conf.d drop-in of the layer sets DefaultTimeoutStopSec, so systemd's own 90 s holds")
        self.assertIsNone(yc.stop_default_problem({"50-phone.conf": "[Manager]\nDefaultTimeoutStopSec=10s\n"}))
        for v in ("90s", "2min", "infinity", "0"):
            self.assertEqual(yc.stop_default_problem({"50-phone.conf": f"[Manager]\nDefaultTimeoutStopSec={v}\n"}),
                             f"DefaultTimeoutStopSec={v}, not below systemd's own 90 s", v)

    def test_the_last_drop_in_counts(self):
        self.assertEqual(yc.stop_default_problem({"50-phone.conf": "DefaultTimeoutStopSec=10s\n",
                                                  "90-x.conf": "DefaultTimeoutStopSec=90s\n"}),
                         "DefaultTimeoutStopSec=90s, not below systemd's own 90 s")
        self.assertIsNone(yc.stop_default_problem({"50-phone.conf": "DefaultTimeoutStopSec=10s\n",
                                                   "10-x.conf": "DefaultTimeoutStopSec=90s\n"}))

    def test_the_drop_ins_a_recipe_installs(self):
        recipe = ('SRC_URI += "file://phone-system.conf"\n'
                  "do_install:append() {\n"
                  "\tinstall -D -m0644 ${UNPACKDIR}/phone-system.conf ${D}${systemd_unitdir}/system.conf.d/50-phone.conf\n"
                  "\tinstall -D -m0644 ${UNPACKDIR}/phone-logind.conf ${D}${systemd_unitdir}/logind.conf.d/50-phone.conf\n"
                  "\tinstall -D -m 0644 ${S}/watchdog.conf ${D}${systemd_unitdir}/system.conf.d/50-phone-watchdog.conf\n}\n")
        self.assertEqual(yc.manager_drop_ins({"recipes-core/systemd/systemd-conf_%.bbappend": recipe}),
                         {"50-phone.conf": "recipes-core/systemd/files/phone-system.conf"})

    def test_a_unit_s_own(self):
        self.assertEqual(yc.long_stops({"phone-display.service": "[Service]\nTimeoutStopSec=40s\n",
                                        "phone-x.service": "[Service]\nTimeoutSec=infinity\n",
                                        "phone-y.service": "[Service]\nTimeoutStopSec=2min\nTimeoutSec=5s\n",
                                        "phone-z.service": "[Service]\nTimeoutStopSec=0\n"},
                                       {"ModemManager.service": ["[Service]\nTimeoutStopSec=25s\n"],
                                        "rauc.service": ["[Service]\nTimeoutStopSec=90s\n", "[Service]\nTimeoutStopSec=\n"],
                                        "phone-display.service": ["[Service]\nTimeoutStopSec=61s\n"]}),
                         [("phone-display.service", "61s"), ("phone-x.service", "infinity"), ("phone-z.service", "0")])

    def test_upstream_s_own_stop(self):
        self.assertEqual(yc.upstream_stops_cut({}), [("ModemManager.service", None), ("bluetooth.service", None)])
        self.assertEqual(yc.upstream_stops_cut({"ModemManager.service": ["[Service]\nOOMScoreAdjust=-900\n",
                                                                         "[Service]\nTimeoutStopSec=20s\n"],
                                                "bluetooth.service": ["[Service]\nTimeoutStopSec=15s\n"]}),
                         [("ModemManager.service", "20s")])
        self.assertEqual(yc.upstream_stops_cut({"ModemManager.service": ["[Service]\nTimeoutStopSec=25s\n"],
                                                "bluetooth.service": ["[Service]\nTimeoutStopSec=15s\n"]}), [])

    def test_the_layer_s_files(self):
        files = [os.path.relpath(os.path.join(d, n), LAYER) for d, _, names in os.walk(LAYER) for n in names]
        recipes = {}
        for f in files:
            if f.endswith((".bb", ".bbappend")):
                with open(os.path.join(LAYER, f), encoding="utf-8") as fh:
                    recipes[f] = fh.read()
        manager = {}
        for name, f in yc.manager_drop_ins(recipes).items():
            with open(os.path.join(LAYER, f), encoding="utf-8") as fh:
                manager[name] = fh.read()
        self.assertIsNone(yc.stop_default_problem(manager))
        units, drop_ins = {}, {}
        for f in files:
            if f.endswith(".service"):
                with open(os.path.join(LAYER, f), encoding="utf-8") as fh:
                    units[os.path.basename(f)] = fh.read()
        for u, fs in yc.unit_drop_ins(files).items():
            drop_ins[u] = []
            for f in fs:
                with open(os.path.join(LAYER, f), encoding="utf-8") as fh:
                    drop_ins[u].append(fh.read())
        self.assertEqual(yc.long_stops(units, drop_ins), [])
        self.assertEqual(yc.upstream_stops_cut(drop_ins), [])


class CoreFiles(unittest.TestCase):
    # wt-servicecores (2026-12-15): every service had systemd's own core
    # limit, so telephonyd's watchdog abort (SIGABRT, no handler) could
    # leave a core with the numbers and messages it held where nothing
    # collects or removes it (docs/17 §5.6).
    def test_the_manager_s_default(self):
        self.assertEqual(yc.core_default_problem({}), "no system.conf.d drop-in of the layer sets DefaultLimitCORE")
        self.assertEqual(yc.core_default_problem({"50-phone.conf": "[Manager]\nDefaultTimeoutStopSec=10s\n"}),
                         "no system.conf.d drop-in of the layer sets DefaultLimitCORE")
        for v in ("0", "0:0"):
            self.assertIsNone(yc.core_default_problem({"50-phone.conf": f"[Manager]\nDefaultLimitCORE={v}\n"}), v)
        for v in ("infinity", "0:infinity", "1M", ""):
            self.assertEqual(yc.core_default_problem({"50-phone.conf": f"[Manager]\nDefaultLimitCORE={v}\n"}),
                             f"DefaultLimitCORE={v}, not 0", v)

    def test_the_last_drop_in_counts(self):
        self.assertEqual(yc.core_default_problem({"50-phone.conf": "DefaultLimitCORE=0\n",
                                                  "90-x.conf": "DefaultLimitCORE=infinity\n"}),
                         "DefaultLimitCORE=infinity, not 0")
        self.assertIsNone(yc.core_default_problem({"50-phone.conf": "DefaultLimitCORE=0\n",
                                                   "10-x.conf": "DefaultLimitCORE=infinity\n"}))

    def test_a_unit_s_own(self):
        self.assertEqual(yc.core_limits({"phone-telephonyd.service": "[Service]\nLimitCORE=infinity\n",
                                         "phone-x.service": "[Service]\nLimitCORE=infinity\nLimitCORE=0\n",
                                         "phone-y.service": "[Service]\nLimitCORE=0:infinity\n",
                                         "phone-z.service": "[Service]\nLimitNOFILE=4096\n"},
                                        {"ModemManager.service": ["[Service]\nLimitCORE=8M\n"],
                                         "iwd.service": ["[Service]\nLimitCORE=infinity\n", "[Service]\nLimitCORE=\n"],
                                         "phone-z.service": ["[Service]\nLimitCORE=0:0\n"]}),
                         [("ModemManager.service", "8M"), ("phone-telephonyd.service", "infinity"), ("phone-y.service", "0:infinity")])

    def test_the_layer_s_files(self):
        files = [os.path.relpath(os.path.join(d, n), LAYER) for d, _, names in os.walk(LAYER) for n in names]
        recipes = {}
        for f in files:
            if f.endswith((".bb", ".bbappend")):
                with open(os.path.join(LAYER, f), encoding="utf-8") as fh:
                    recipes[f] = fh.read()
        manager = {}
        for name, f in yc.manager_drop_ins(recipes).items():
            with open(os.path.join(LAYER, f), encoding="utf-8") as fh:
                manager[name] = fh.read()
        self.assertIsNone(yc.core_default_problem(manager))
        self.assertEqual(yc.core_limits(layer_units(), layer_drop_ins()), [])


class JournalFiles(unittest.TestCase):
    # wt-kernellogjournal (2026-12-17): the layer left the journal's file
    # size to oe-core's RuntimeMaxUse (an eighth of 64M); one above 8M
    # grows while journalctl reads it, and systemd 259's journalctl takes
    # one grown since it looked at its size for a truncated file and
    # leaves it out (docs/40 §13.8).
    def test_the_file_size(self):
        self.assertEqual(yc.journal_file_problem({}), "no journald.conf.d drop-in of the layer sets RuntimeMaxFileSize, "
                                                      "so it is an eighth of RuntimeMaxUse")
        self.assertEqual(yc.journal_file_problem({"00-systemd-conf.conf": "[Journal]\nRuntimeMaxUse=64M\n"}),
                         "no journald.conf.d drop-in of the layer sets RuntimeMaxFileSize, so it is an eighth of RuntimeMaxUse")
        for v in ("8M", "4M", "8192K", "8388608"):
            self.assertIsNone(yc.journal_file_problem({"50-phone.conf": f"[Journal]\nRuntimeMaxFileSize={v}\n"}), v)
        for v in ("9M", "16M", "1G", "8388609", "", "8 M", "infinity"):
            self.assertEqual(yc.journal_file_problem({"50-phone.conf": f"[Journal]\nRuntimeMaxFileSize={v}\n"}),
                             f"RuntimeMaxFileSize={v.strip()}, not 8M or less", v)

    def test_the_last_drop_in_counts(self):
        self.assertEqual(yc.journal_file_problem({"50-phone.conf": "RuntimeMaxFileSize=8M\n",
                                                  "90-x.conf": "RuntimeMaxFileSize=32M\n"}),
                         "RuntimeMaxFileSize=32M, not 8M or less")
        self.assertIsNone(yc.journal_file_problem({"50-phone.conf": "RuntimeMaxFileSize=8M\n",
                                                   "10-x.conf": "RuntimeMaxFileSize=32M\n"}))

    def test_the_drop_ins_a_recipe_installs(self):
        recipe = ('SRC_URI += "file://phone-system.conf file://phone-journald.conf"\n'
                  "do_install:append() {\n"
                  "\tinstall -D -m0644 ${UNPACKDIR}/phone-system.conf ${D}${systemd_unitdir}/system.conf.d/50-phone.conf\n"
                  "\tinstall -D -m0644 ${UNPACKDIR}/phone-journald.conf ${D}${systemd_unitdir}/journald.conf.d/50-phone.conf\n}\n")
        self.assertEqual(yc.manager_drop_ins({"recipes-core/systemd/systemd-conf_%.bbappend": recipe}, yc.JOURNAL_DROP_IN),
                         {"50-phone.conf": "recipes-core/systemd/files/phone-journald.conf"})
        self.assertEqual(yc.manager_drop_ins({"recipes-core/systemd/systemd-conf_%.bbappend": recipe}),
                         {"50-phone.conf": "recipes-core/systemd/files/phone-system.conf"})

    def test_the_layer_s_files(self):
        recipes = {}
        for d, _, names in os.walk(LAYER):
            for n in names:
                if n.endswith((".bb", ".bbappend")):
                    with open(os.path.join(d, n), encoding="utf-8") as fh:
                        recipes[os.path.relpath(os.path.join(d, n), LAYER)] = fh.read()
        journal = {}
        for name, f in yc.manager_drop_ins(recipes, yc.JOURNAL_DROP_IN).items():
            with open(os.path.join(LAYER, f), encoding="utf-8") as fh:
                journal[name] = fh.read()
        self.assertIsNone(yc.journal_file_problem(journal))


def layer_units():
    units = {}
    for d, _, names in os.walk(LAYER):
        for n in names:
            if n.endswith(".service"):
                with open(os.path.join(d, n), encoding="utf-8") as f:
                    units[n] = f.read()
    return units


class Watchdogs(unittest.TestCase):
    SMSD = ("[Unit]\nStartLimitIntervalSec=0\n[Service]\nExecStart=/usr/bin/phone-smsd --run-dir /run/phone\n"
            "OOMScoreAdjust=-200\nRestart=always\nRestartSec=1\nWatchdogSec=60s\nNotifyAccess=main\nTimeoutAbortSec=10s\n")
    NONE = "no watchdog (WatchdogSec=): held up, it stays so until the phone restarts"

    # wt-servicewatchdog (2026-12-13): only the Shell's unit had a
    # watchdog; a service held up (a deadlock, a call into the TEE that
    # never returns) kept its socket, taking requests nobody answered,
    # until the phone restarted.
    def test_a_service_without_one(self):
        self.assertEqual(yc.unwatched({"phone-smsd.service": self.SMSD.replace("WatchdogSec=60s\n", "")}),
                         [("phone-smsd.service", self.NONE)])
        self.assertEqual(yc.unwatched({"phone-smsd.service": self.SMSD + "WatchdogSec=0\n"}), [("phone-smsd.service", self.NONE)])
        self.assertEqual(yc.unwatched({"phone-smsd.service": self.SMSD}), [])

    def test_short_not_aborted_or_not_started_again(self):
        text = self.SMSD.replace("WatchdogSec=60s", "WatchdogSec=20s").replace("TimeoutAbortSec=10s\n", "")
        self.assertEqual(yc.unwatched({"phone-smsd.service": text.replace("Restart=always", "Restart=on-abort")}), [
            ("phone-smsd.service", "WatchdogSec=20s: under 60 s ends a service that is only slow "
                                   "(a synced write on a busy disk, a phone under load)"),
            ("phone-smsd.service", "no TimeoutAbortSec: one the watchdog aborts is killed only after the manager's default "
                                   "(90 s without the layer's system.conf.d drop-in), down all that time"),
            ("phone-smsd.service", "Restart=on-abort: not started again once the watchdog ends it")])
        self.assertEqual(yc.unwatched({"phone-smsd.service": self.SMSD.replace("WatchdogSec=60s", "WatchdogSec=2min") + "NotifyAccess=none\n"}),
                         [("phone-smsd.service", "NotifyAccess=none: systemd takes none of its pets")])

    def test_the_shell_on_the_display_and_what_needs_none(self):
        units = {"phone-display.service": "[Service]\nExecStart=/usr/bin/phone-shell --services system --gui auto\nRestart=on-failure\n",
                 "phone-wipe.service": "[Service]\nType=oneshot\nExecStart=/usr/lib/phone/data-wipe\n",
                 "phone-gui-console.service": "[Service]\nExecStart=/usr/libexec/phone/gui-console\n"}
        self.assertEqual(yc.unwatched(units), [("phone-display.service", self.NONE)])

    def test_the_exceptions(self):
        hal = "[Service]\nExecStart=/usr/bin/phone-hal-fake /run/phone/hal/binderfs/hal\nOOMScoreAdjust=-200\nRestart=always\n"
        self.assertEqual(yc.unwatched({"phone-hal-fake.service": hal}), [])
        self.assertEqual(yc.unwatched({"phone-hal-fake.service": hal + "WatchdogSec=60s\n"}),
                         [("phone-hal-fake.service", "WatchdogSec=60s, but UNWATCHED says nothing pets it")])
        # The camera helper's instances wait for the helper alone, which
        # phone-mediad ends once nothing looks at the camera.
        inst = "[Service]\nExecStart=/usr/lib/phone/bin/phone-camerastart\nOOMScoreAdjust=-200\nRestart=no\n"
        self.assertEqual(yc.unwatched({"phone-camerad@.service": inst}), [])
        named = {n for score, names in yc.OOM_SCORES.items() if score < 0 for n in names}
        self.assertEqual(sorted(set(yc.UNWATCHED) - named), [])

    # wt-modewatchdog (2026-12-15): charger and factory mode were
    # exceptions, each its mode's only screen or link: a charger held up
    # showed a frozen picture while plugged in (its start at a low battery
    # never came), a test runner held up kept the station waiting.
    def test_charger_and_factory_mode_are_watched(self):
        for u, run in (("phone-charger.service", "/usr/bin/phone-charger"),
                       ("phone-factory.service", "/usr/bin/phone-factory-test --serve")):
            text = f"[Service]\nExecStart={run}\nOOMScoreAdjust=-900\nRestart=on-failure\n"
            self.assertNotIn(u, yc.UNWATCHED)
            self.assertEqual(yc.unwatched({u: text}), [(u, self.NONE)])
            self.assertEqual(yc.unwatched({u: text + "WatchdogSec=60s\nNotifyAccess=main\nTimeoutAbortSec=10s\n"}), [])

    # wt-telephonydwatchdog (2026-12-14): telephonyd was an exception, so a
    # telephonyd held up had no calls, emergency calls too, until the phone
    # restarted; it pets from its event loop now.
    def test_telephonyd_is_watched(self):
        tel = "[Service]\nExecStart=/usr/bin/phone-telephonyd\nOOMScoreAdjust=-900\nRestart=on-failure\nNotifyAccess=main\n"
        self.assertNotIn("phone-telephonyd.service", yc.UNWATCHED)
        self.assertEqual(yc.unwatched({"phone-telephonyd.service": tel}), [("phone-telephonyd.service", self.NONE)])
        self.assertEqual(yc.unwatched({"phone-telephonyd.service": tel + "WatchdogSec=60s\nTimeoutAbortSec=10s\n"}), [])

    # The OOM killer ends the stand-ins for cloud servers (500) before the
    # foreground app: the phone does without them, held up or not.
    def test_what_the_phone_does_without(self):
        pushgw = "[Service]\nExecStart=/usr/bin/phone-pushgw --listen :8790\nOOMScoreAdjust=500\nRestart=on-failure\n"
        self.assertEqual(yc.unwatched({"phone-pushgw.service": pushgw}), [])
        self.assertIn("phone-pushgw.service", yc.OOM_SCORES[500])

    # A unit with a watchdog whose program does not pet it would be ended
    # every minute: each watched Go program (its package by kario-system's
    # table) calls sdwatch.Watch (or WatchSteady), and telephonyd's main
    # turns on its pets (tel::pet_watchdog, telephonyd/src/systemd.hpp).
    def test_the_layer_s_units(self):
        units = layer_units()
        self.assertEqual(yc.unwatched(units), [])
        self.assertEqual(sorted(set(yc.UNWATCHED) - set(units)), [])
        named = {n for score, names in yc.OOM_SCORES.items() if score < 0 for n in names}
        watched = sorted(u for u in units.keys() & named if u not in yc.UNWATCHED)
        self.assertEqual(watched, ["phone-audiod.service", "phone-charger.service", "phone-datalocked.service", "phone-datamoving.service",
                                   "phone-displayd.service", "phone-factory.service", "phone-imed.service", "phone-keystored.service", "phone-mediad.service",
                                   "phone-nfcd.service", "phone-pushd.service", "phone-smsd.service", "phone-telephonyd.service"])
        with open(os.path.join(HERE, "..", "telephonyd", "src", "main.cpp"), encoding="utf-8") as fh:
            self.assertRegex(fh.read(), r"tel::pet_watchdog\(loop\);")
        with open(os.path.join(HERE, "..", "cmd", "kario-system", "main.go"), encoding="utf-8") as fh:
            packages = dict(re.findall(r'^\s*"([\w-]+)":\s*(\w+)\.Main,', fh.read(), re.M))
        for u in watched:
            if u == "phone-telephonyd.service":
                continue
            prog = re.search(r"^ExecStart=/usr/bin/(\S+)", units[u], re.M).group(1)
            d = os.path.join(HERE, "..", "programs", packages[prog])
            src = ""
            for f in os.listdir(d):
                if f.endswith(".go") and not f.endswith("_test.go"):
                    with open(os.path.join(d, f), encoding="utf-8") as fh:
                        src += fh.read()
            self.assertRegex(src, r"sdwatch\.Watch(Steady)?\(", u)


class GoHugePages(unittest.TestCase):
    PROGRAMS = {"phone-charger", "phone-smsd", "phone-shell", "phone-pushgw", "phone-clock"}

    # 6039406's phone-charger.service: charger mode's screen, a Go
    # program, kept its heap in transparent huge pages (wt-evalinit,
    # 2026-12-13).
    def test_the_charger_of_6039406(self):
        charger = "[Service]\nExecStart=/usr/bin/phone-charger\nOOMScoreAdjust=-900\nRestart=on-failure\n"
        self.assertEqual(yc.go_hugepages({"phone-charger.service": charger}, self.PROGRAMS),
                         [("phone-charger.service", "phone-charger")])
        fixed = charger.replace("[Service]\n", "[Service]\nEnvironment=GODEBUG=disablethp=1\n")
        self.assertEqual(yc.go_hugepages({"phone-charger.service": fixed}, self.PROGRAMS), [])

    def test_how_it_is_set(self):
        unit = "[Service]\nExecStart=/usr/bin/phone-smsd --run-dir /run/phone\n"
        for env, ok in (('Environment="GODEBUG=madvdontneed=1,disablethp=1"\n', True),
                        ("Environment=GOGC=50 GODEBUG=disablethp=1\n", True),
                        ("Environment=GODEBUG=disablethp=1\nEnvironment=GODEBUG=madvdontneed=1\n", False),
                        ("Environment=GODEBUG=disablethp=0\n", False)):
            self.assertEqual(yc.go_hugepages({"phone-smsd.service": unit + env}, self.PROGRAMS) == [], ok, env)

    def test_what_needs_none(self):
        units = {"phone-display.service": "[Service]\nExecStart=/usr/bin/phone-shell --services system --gui auto\n",
                 "phone-fdstore-check.service": "[Service]\nExecStart=/bin/sh -c 'exec /usr/bin/phone-shell --script x'\n",
                 "phone-clock.service": "[Service]\nType=oneshot\nExecStart=/usr/bin/phone-clock restore\n",
                 "phone-telephonyd.service": "[Service]\nExecStart=/usr/bin/phone-telephonyd --run-dir /run/phone\n",
                 "phone-x.service": "[Service]\nExecStart=/bin/sh -c 'exec /usr/bin/phone-pushgw --listen :1'\n"}
        self.assertEqual(yc.go_hugepages(units, self.PROGRAMS), [("phone-x.service", "phone-pushgw")])

    def test_kario_s_programs(self):
        programs = yc.go_programs(os.path.join(HERE, ".."))
        for p in ("phone-shell", "phone-smsd", "phone-nfcd", "phone-displayd", "phone-charger", "phone-pushgw", "phone-factory-test"):
            self.assertIn(p, programs)
        self.assertNotIn("phone-telephonyd", programs)

    def test_the_layer_s_units(self):
        self.assertEqual(yc.go_hugepages(layer_units(), yc.go_programs(os.path.join(HERE, ".."))), [])


def layer_drop_ins():
    files = [os.path.relpath(os.path.join(d, n), LAYER) for d, _, names in os.walk(LAYER) for n in names]
    drop_ins = {}
    for u, fs in yc.unit_drop_ins(files).items():
        drop_ins[u] = []
        for f in fs:
            with open(os.path.join(LAYER, f), encoding="utf-8") as fh:
                drop_ins[u].append(fh.read())
    return drop_ins


class ServicePaths(unittest.TestCase):
    # wt-servicepaths (2026-12-14): phone-smsd, phone-imed and phone-nfcd
    # had ProtectSystem=strict with the whole state directory writable,
    # and no long-running service had keystore/ (the device key, the PIN's
    # files) or factory/ (the certificate, the trust root) out of reach.
    OLD_SMSD = ("[Service]\nExecStart=/usr/bin/phone-smsd --run-dir /run/phone --state-dir /var/lib/phone\n"
                "PrivateNetwork=yes\nPrivateDevices=yes\nProtectSystem=strict\nProtectHome=yes\n"
                "ReadWritePaths=/var/lib/phone /run/phone\nNoNewPrivileges=yes\n")
    SMSD = ("[Service]\nExecStart=/usr/bin/phone-smsd --run-dir /run/phone --state-dir /var/lib/phone\n"
            "ProtectSystem=strict\nStateDirectory=phone/smsd\nReadWritePaths=/run/phone\n"
            "InaccessiblePaths=/var/lib/phone/keystore /var/lib/phone/factory\n")
    TELEPHONYD = "[Service]\nExecStart=/usr/bin/phone-telephonyd --run-dir /run/phone --state-dir /var/lib/phone\n"
    HIDDEN = "InaccessiblePaths=/var/lib/phone/keystore /var/lib/phone/factory\n"
    KEYS = ("keystore/ is writable for it (the device key, the lock screen PIN's files): a bug in its paths reads "
            "the device key (InaccessiblePaths=)")
    FACTORY = "factory/ is writable for it (the device's certificate, the trust root) (InaccessiblePaths=)"
    WHOLE = ("it writes /var/lib/phone as a whole, keystore/ and factory/ beside it: ProtectSystem=strict with "
             "ReadWritePaths= of its own directories (or StateDirectory=)")

    def test_the_old_units(self):
        self.assertEqual(yc.service_paths({"phone-smsd.service": self.OLD_SMSD}, {}), [
            ("phone-smsd.service", self.KEYS), ("phone-smsd.service", self.FACTORY), ("phone-smsd.service", self.WHOLE)])
        # STATE_WRITERS let phone-telephonyd write the whole directory until
        # wt-unithardening (2026-12-16).
        self.assertEqual(yc.service_paths({"phone-telephonyd.service": self.TELEPHONYD}, {}), [
            ("phone-telephonyd.service", self.KEYS), ("phone-telephonyd.service", self.FACTORY),
            ("phone-telephonyd.service", self.WHOLE)])
        mm = ["[Service]\nOOMScoreAdjust=-900\n", "[Service]\nTimeoutStopSec=25s\n"]
        self.assertEqual(yc.service_paths({}, {"ModemManager.service": mm}), [
            ("ModemManager.service", self.KEYS), ("ModemManager.service", self.FACTORY),
            ("ModemManager.service", self.WHOLE)])

    def test_narrowed(self):
        self.assertEqual(yc.service_paths({"phone-smsd.service": self.SMSD}, {}), [])
        self.assertEqual(yc.service_paths({"phone-telephonyd.service": self.TELEPHONYD + self.HIDDEN}, {}), [
            ("phone-telephonyd.service", self.WHOLE)])
        self.assertEqual(yc.service_paths({"phone-telephonyd.service": self.TELEPHONYD + self.HIDDEN + "ProtectSystem=strict\n"
                                           "StateDirectory=phone/telephony\nReadWritePaths=-/var/lib/phone/sim-card\n"}, {}), [])
        mm = ["[Service]\nOOMScoreAdjust=-900\n", "[Service]\nInaccessiblePaths=/var/lib/phone\n"]
        self.assertEqual(yc.service_paths({}, {"ModemManager.service": mm}), [])
        # Only the long-running services of OOM_SCORES.
        self.assertEqual(yc.service_paths({"phone-selftest.service": self.TELEPHONYD}, {}), [])

    def test_the_state_directory_as_a_whole(self):
        for extra in ("ReadWritePaths=/var/lib/phone\n", "ReadWritePaths=-/var/\n", "StateDirectory=phone\n",
                      "BindPaths=/data:/var/lib/phone\n", "ProtectSystem=full\n", "ReadWritePaths=/\n"):
            self.assertIn(("phone-smsd.service", self.WHOLE), yc.service_paths({"phone-smsd.service": self.SMSD + extra}, {}),
                          extra)
        for extra in ("ReadWritePaths=/var/lib/phone/x\n", "ReadOnlyPaths=/var/lib/phone\n", "StateDirectory=phone/smsd:sms\n",
                      "ReadWritePaths=/var/lib/phone\nReadWritePaths=\nReadWritePaths=/run/phone\n"):
            self.assertEqual(yc.service_paths({"phone-smsd.service": self.SMSD + extra}, {}), [], extra)

    def test_reopened_under_one(self):
        self.assertEqual(yc.service_paths({"phone-smsd.service": self.SMSD + "BindReadOnlyPaths=/var/lib/phone/keystore/data.salt\n"
                                                                             "ReadWritePaths=/var/lib/phone/factory/stores\n"}, {}),
                         [("phone-smsd.service", "/var/lib/phone/keystore/data.salt is readable for it, under keystore/"),
                          ("phone-smsd.service", "/var/lib/phone/factory/stores is writable for it, under factory/")])
        # Of two settings at one path systemd keeps the stricter.
        self.assertEqual(yc.service_paths({"phone-smsd.service": self.SMSD + "ReadWritePaths=/var/lib/phone/keystore/\n"}, {}), [])
        self.assertEqual(yc.service_paths({"phone-smsd.service": self.SMSD.replace("InaccessiblePaths=", "ReadOnlyPaths=")}, {}), [
            ("phone-smsd.service", self.KEYS.replace("writable", "readable")),
            ("phone-smsd.service", self.FACTORY.replace("writable", "readable"))])
        # An empty assignment empties the list before it.
        self.assertEqual(yc.service_paths({"phone-smsd.service": self.SMSD + "InaccessiblePaths=\n"}, {}), [
            ("phone-smsd.service", self.KEYS.replace("writable", "readable")),
            ("phone-smsd.service", self.FACTORY.replace("writable", "readable"))])

    def test_the_factory_s_readers(self):
        ro = ("[Service]\nProtectSystem=strict\nReadWritePaths=/var/lib/phone/pushgw\nReadOnlyPaths=/var/lib/phone/factory\n"
              "InaccessiblePaths=/var/lib/phone/keystore -/var/lib/phone/factory/root.key -/var/lib/phone/factory/root-sm2.key\n")
        took_out = ("phone-pushgw.service", "it no longer writes /var/lib/phone as a whole, but STATE_WRITERS says it does: "
                                            "take it out")
        self.assertEqual(yc.service_paths({"phone-pushgw.service": ro}, {}), [took_out])
        root_pub = ("[Service]\nProtectSystem=strict\nTemporaryFileSystem=/var/lib/phone/factory:ro\n"
                    "BindReadOnlyPaths=/var/lib/phone/factory/root.pub\nInaccessiblePaths=/var/lib/phone/keystore\n")
        self.assertEqual(yc.service_paths({"phone-pushgw.service": root_pub}, {}), [took_out])
        self.assertEqual(yc.service_paths({"phone-pushgw.service": "[Service]\n" + self.HIDDEN}, {}), [
            ("phone-pushgw.service", "nothing in factory/ is there for it, which FACTORY_READERS has read it: take it out")])
        self.assertEqual(yc.service_paths({"phone-pushgw.service": "[Service]\nInaccessiblePaths=/var/lib/phone/keystore\n"}, {}), [
            ("phone-pushgw.service", "factory/ is writable for it, which FACTORY_READERS has read it only (ReadOnlyPaths=)"),
            ("phone-pushgw.service", "/var/lib/phone/factory/root.key is writable for it: the development CA's private key "
                                     "(InaccessiblePaths=-/var/lib/phone/factory/root.key)"),
            ("phone-pushgw.service", "/var/lib/phone/factory/root-sm2.key is writable for it: the development CA's private key "
                                     "(InaccessiblePaths=-/var/lib/phone/factory/root-sm2.key)")])
        store = ("[Service]\nReadOnlyPaths=/var/lib/phone/factory\nReadWritePaths=/var/lib/phone/factory/stores "
                 "/var/lib/phone/factory/certs\n"
                 "InaccessiblePaths=/var/lib/phone/keystore -/var/lib/phone/factory/root.key -/var/lib/phone/factory/root-sm2.key\n")
        self.assertEqual(yc.service_paths({"phone-storesrv.service": store}, {}), [
            ("phone-storesrv.service", "/var/lib/phone/factory/certs is writable for it: FACTORY_READERS has it write only "
                                       "/var/lib/phone/factory/stores in factory/")])
        self.assertEqual(yc.service_paths({"phone-storesrv.service": store.replace(" /var/lib/phone/factory/certs", "")}, {}), [])

    def test_keystored_and_factory_mode(self):
        self.assertEqual(yc.service_paths({"phone-keystored.service": "[Service]\nExecStart=/usr/bin/phone-keystored\n"
                                                                      "ProtectSystem=strict\nStateDirectory=phone/keystore\n",
                                           "phone-factory.service": "[Service]\nExecStart=/usr/bin/phone-factory-test --serve\n"},
                                          {}), [])
        # wt-svcuserkeystored (2026-12-19): keystored wrote the state
        # directory as a whole, factory/ among it, as root.
        self.assertEqual(yc.service_paths({"phone-keystored.service": ServiceUsers.OLD_KEYSTORED}, {}), [
            ("phone-keystored.service", "it writes /var/lib/phone as a whole, keystore/ and factory/ beside it: "
                                        "ProtectSystem=strict with ReadWritePaths= of its own directories (or "
                                        "StateDirectory=)")])

    def test_the_lists_name_long_running_services(self):
        saved = dict(yc.STATE_WRITERS)
        try:
            yc.STATE_WRITERS["phone-gone.service"] = "nothing"
            self.assertEqual(yc.service_paths({}, {}), [
                ("phone-gone.service", "KEYS_REACHED, FACTORY_READERS or STATE_WRITERS names it, but it is no long-running "
                                       "service of OOM_SCORES")])
        finally:
            yc.STATE_WRITERS.clear()
            yc.STATE_WRITERS.update(saved)

    def test_unit_paths(self):
        self.assertEqual(yc.unit_paths("ProtectSystem=strict\nProtectSystem=full\nStateDirectory=phone/a phone/b:c\n"
                                       "BindReadOnlyPaths=-/srv/x:/var/lib/phone/x:rbind\nTemporaryFileSystem=/var/lib/phone/y:ro\n"
                                       "InaccessiblePaths=-/var/lib/phone/z/\n"),
                         ("full", {"/var/lib/phone/a": "write", "/var/lib/phone/b": "write", "/var/lib/phone/x": "read",
                                   "/var/lib/phone/y": "none", "/var/lib/phone/z": "none"}))
        self.assertEqual(yc.reach("strict", {}, "/var/lib/phone"), "read")
        for protect in ("", "yes", "full", "no"):
            self.assertEqual(yc.reach(protect, {}, "/var/lib/phone"), "write", protect)
        self.assertEqual(yc.reach("strict", {"/var": "write", "/var/lib/phone/keystore": "none"}, "/var/lib/phone/keystore/x"), "none")
        self.assertEqual(yc.reach("strict", {"/var/lib/phone/keystore": "none"}, "/var/lib/phone/keystore2"), "read")

    # A path a unit names that is not there at its start fails it, again
    # and again (StartLimitIntervalSec=0): keystore/ and factory/ were made
    # only at keystored's first start, after the services'.
    def test_paths_made_before_the_start(self):
        made = yc.tmpfiles_dirs(["d /run/phone 0755 root root -\nd /var/lib/phone/keystore 0700 root root -\n# d /var/lib/phone/x\n"])
        self.assertEqual(made, {"/run", "/run/phone", "/var", "/var/lib", "/var/lib/phone", "/var/lib/phone/keystore"})
        smsd = self.SMSD + "ReadOnlyPaths=-/var/lib/phone/apps /proc/sys\nReadWritePaths=/var/lib/phone/smsd\n"
        self.assertEqual(yc.unmade_paths({"phone-smsd.service": smsd}, {"bluetooth.service": ["InaccessiblePaths=/var/lib/phone\n"]},
                                         made), [("phone-smsd.service", "/var/lib/phone/factory")])

    def test_the_layer_s_units(self):
        units, drop_ins = layer_units(), layer_drop_ins()
        self.assertEqual(yc.service_paths(units, drop_ins), [])
        with open(os.path.join(LAYER, "recipes-phone", "phone-fw", "files", "phone-tmpfiles.conf"), encoding="utf-8") as f:
            self.assertEqual(yc.unmade_paths(units, drop_ins, yc.tmpfiles_dirs([f.read()])), [])
        for u, writes in (("phone-smsd.service", ["/var/lib/phone/smsd"]),
                          ("phone-imed.service", ["/var/lib/phone/ime"]),
                          ("phone-nfcd.service", ["/var/lib/phone/nfc", "/var/lib/phone/sim-card"]),
                          ("phone-pushd.service", ["/var/lib/phone/pushd"]),
                          ("phone-keystored.service", ["/var/lib/phone/keystore"])):
            protect, paths = yc.unit_paths(units[u])
            self.assertEqual((protect, sorted(p for p, how in paths.items() if how == "write")), ("strict", writes), u)
            self.assertEqual(re.findall(r"^CapabilityBoundingSet=(.*)$", units[u], re.M), [""], u)
        # wt-unithardening (2026-12-16): phone-telephonyd (its directory, the
        # simulated SIM card's) and phone-audiod (its runtime directory
        # alone) wrote the whole state directory before.
        for u, writes in (("phone-telephonyd.service", ["/var/lib/phone/sim-card", "/var/lib/phone/telephony"]),
                          ("phone-audiod.service", [])):
            protect, paths = yc.unit_paths(units[u])
            self.assertEqual((protect, sorted(p for p, how in paths.items() if how == "write")), ("strict", writes), u)

    def test_the_emulator_s_test_has_them_all(self):
        named = sorted(n for names in yc.OOM_SCORES.values() for n in names)
        for path in (os.path.join(LAYER, "recipes-phone", "phone-fw", "files", "servicepaths-test.sh"),
                     os.path.join(HERE, "..", "yocto", "qemu-servicepaths.sh")):
            with open(path, encoding="utf-8") as f:
                self.assertEqual(sorted(re.search(r'^units="([^"]*)"', f.read(), re.M).group(1).split()), named, path)


def layer_recipes():
    recipes = {}
    for d, _, names in os.walk(LAYER):
        for n in names:
            if n.endswith((".bb", ".bbappend")):
                with open(os.path.join(d, n), encoding="utf-8") as f:
                    recipes[os.path.relpath(os.path.join(d, n), LAYER)] = f.read()
    return recipes


class ServiceUsers(unittest.TestCase):
    # wt-serviceusers (2026-12-14): every long-running service of the layer
    # ran as root, phone-smsd and phone-imed too, which parse the messages
    # the network brings and the keys typed.
    OLD_SMSD = ServicePaths.SMSD
    OLD_IMED = ("[Service]\nExecStart=/usr/bin/phone-imed --run-dir /run/phone --state-dir /var/lib/phone\n"
                "ProtectSystem=strict\nStateDirectory=phone/ime\n")
    # wt-svcusernfcd (2026-12-15): phone-nfcd, which parses every tag held
    # to the phone, still ran as root, writing its socket in /run/phone.
    OLD_NFCD = ("[Service]\nExecStart=/usr/bin/phone-nfcd --run-dir /run/phone --state-dir /var/lib/phone\n"
                "ProtectSystem=strict\nStateDirectory=phone/nfc\nReadWritePaths=/run/phone\n"
                "CapabilityBoundingSet=CAP_NET_ADMIN\n")
    # wt-svcuseraudiod (2026-12-15): phone-audiod, which parses the music
    # it plays (MP3, Ogg, WAV in Go; the rest through ffmpeg), ran as root.
    OLD_AUDIOD = ("[Service]\nExecStart=/usr/bin/phone-audiod --run-dir /run/phone --sink auto\nOOMScoreAdjust=-200\n"
                  "InaccessiblePaths=/var/lib/phone/keystore /var/lib/phone/factory\n")
    # wt-svcusertelephonyd (2026-12-15): phone-telephonyd, which parses what
    # the network sends through the modem (messages, USSD, cell broadcasts),
    # ran as root, of its socket's group only.
    OLD_TELEPHONYD = ("[Service]\nExecStart=/usr/bin/phone-telephonyd --run-dir /run/phone --state-dir /var/lib/phone\n"
                      "Group=phone-telephonyd\nOOMScoreAdjust=-900\n")
    # wt-svcuserdisplayd (2026-12-15): phone-displayd, which reads the DRM
    # card's modes and answers the Shell, ran as root, making its socket
    # in /run/phone itself.
    OLD_DISPLAYD = ("[Service]\nExecStart=/usr/bin/phone-displayd --run-dir /run/phone --panel auto\nOOMScoreAdjust=-200\n"
                    "ProtectSystem=strict\nReadWritePaths=/run/phone\n"
                    "InaccessiblePaths=/var/lib/phone/keystore /var/lib/phone/factory\n")
    # wt-svcuserpushd (2026-12-15): phone-pushd, which parses what the push
    # gateway sends, ran as root, writing the state directory as a whole
    # and its socket in /run/phone.
    OLD_PUSHD = ("[Service]\nExecStart=/usr/bin/phone-pushd --run-dir /run/phone --state-dir /var/lib/phone "
                 "--gateway ${PHONE_PUSH_GATEWAY} --gateway-cert ${PHONE_PUSH_GATEWAY_CERT}\nOOMScoreAdjust=-200\n"
                 "InaccessiblePaths=/var/lib/phone/keystore /var/lib/phone/factory\n")

    # wt-svcusermediad (2026-12-15): phone-mediad, which parses the frames
    # of every camera and code held up to it and probes the videos it
    # plays, ran as root, for the camera's helper it started through
    # phone-sandbox.
    OLD_MEDIAD = ("[Service]\nExecStart=/usr/bin/phone-mediad --run-dir /run/phone\nOOMScoreAdjust=-200\n"
                  "InaccessiblePaths=/var/lib/phone/keystore /var/lib/phone/factory\n")
    # wt-svcuserkeystored (2026-12-19): phone-keystored, which holds the
    # device key and answers whoever its socket lets in, ran as root,
    # writing the state directory as a whole (factory/ among it).
    OLD_KEYSTORED = ("[Service]\nExecStart=/usr/bin/phone-keystored --run-dir /run/phone --state-dir /var/lib/phone\n"
                     "OOMScoreAdjust=-200\n")
    # wt-svcuserhalhost (2026-12-16): the HAL host's servicemanager, its
    # fake HAL service and the bridge, where vendor HAL services are to
    # run, ran as root, as the binderfs device binderfs makes is root's.
    OLD_HAL = {
        "phone-hal-servicemanager.service": ("[Service]\nType=notify\nExecStart=/usr/bin/phone-hal-servicemanager "
                                             "/run/phone/hal/binderfs/hal\nOOMScoreAdjust=-200\n"),
        "phone-hal-fake.service": "[Service]\nExecStart=/usr/bin/phone-hal-fake /run/phone/hal/binderfs/hal\nOOMScoreAdjust=-200\n",
        "phone-hal-bridge.service": ("[Service]\nExecStart=/usr/bin/phone-hal-bridge --device /run/phone/hal/binderfs/hal "
                                     "--socket /run/phone/hal-bridge.sock\nOOMScoreAdjust=-200\n"),
    }
    SMSD = OLD_SMSD + "User=phone-smsd\nSupplementaryGroups=phone-telephonyd\n"
    USERS = {"dev": ("fw.bb", 2000), "phone-smsd": ("fw.bb", 9800), "phone-imed": ("fw.bb", 9801)}
    OWNED = {"/var/lib/phone/smsd": "phone-smsd", "/var/lib/phone/ime": "phone-imed", "/var/lib/phone/nfc": "phone-nfcd",
             "/var/lib/phone/telephony": "phone-telephonyd", "/var/lib/phone/pushd": "phone-pushd",
             "/var/lib/phone/keystore": "phone-keystored"}
    ROOT = ("it runs as root, every file, socket and device of the phone open to a bug in it: a user of its own "
            "(User=), which a recipe of the layer adds with a number of 9800-9899")

    def users(self, units, drop_ins=None):
        return yc.service_users(units, drop_ins or {}, self.USERS, self.OWNED)

    def test_the_old_units(self):
        self.assertEqual(self.users({"phone-smsd.service": self.OLD_SMSD, "phone-imed.service": self.OLD_IMED,
                                     "phone-nfcd.service": self.OLD_NFCD, "phone-audiod.service": self.OLD_AUDIOD,
                                     "phone-telephonyd.service": self.OLD_TELEPHONYD,
                                     "phone-displayd.service": self.OLD_DISPLAYD,
                                     "phone-pushd.service": self.OLD_PUSHD,
                                     "phone-mediad.service": self.OLD_MEDIAD, **self.OLD_HAL,
                                     "phone-keystored.service": self.OLD_KEYSTORED}),
                         [("phone-audiod.service", self.ROOT), ("phone-displayd.service", self.ROOT),
                          ("phone-hal-bridge.service", self.ROOT), ("phone-hal-fake.service", self.ROOT),
                          ("phone-hal-servicemanager.service", self.ROOT),
                          ("phone-imed.service", self.ROOT), ("phone-keystored.service", self.ROOT),
                          ("phone-mediad.service", self.ROOT),
                          ("phone-nfcd.service", self.ROOT), ("phone-pushd.service", self.ROOT),
                          ("phone-smsd.service", self.ROOT), ("phone-telephonyd.service", self.ROOT)])
        # It wrote the state directory as a whole, keystore/ and factory/
        # beside it.
        self.assertEqual(yc.service_paths({"phone-pushd.service": self.OLD_PUSHD}, {}), [
            ("phone-pushd.service", "it writes /var/lib/phone as a whole, keystore/ and factory/ beside it: "
                                    "ProtectSystem=strict with ReadWritePaths= of its own directories (or StateDirectory=)")])

    def test_users_of_their_own(self):
        users = dict(self.USERS, **{"phone-nfcd": ("fw.bb", 9803), "phone-audiod": ("fw.bb", 9804),
                                    "phone-telephonyd": ("tel.bb", 9802), "phone-displayd": ("fw.bb", 9805),
                                    "phone-pushd": ("fw.bb", 9806), "phone-mediad": ("fw.bb", 9807),
                                    "phone-hal-servicemanager": ("hal.bb", 9808), "phone-hal-fake": ("hal.bb", 9809),
                                    "phone-hal-bridge": ("hal.bb", 9810), "phone-keystored": ("fw.bb", 9821)})
        hal = {u: text + f"User={u.removesuffix('.service')}\nSupplementaryGroups=phone-hal\n"
               for u, text in self.OLD_HAL.items()}
        self.assertEqual(yc.service_users(hal, {}, users, self.OWNED), [])
        self.assertEqual(yc.service_users({"phone-smsd.service": self.SMSD,
                                           "phone-imed.service": self.OLD_IMED + "User=phone-imed\n",
                                           "phone-nfcd.service": self.OLD_NFCD + "User=phone-nfcd\n",
                                           "phone-audiod.service": self.OLD_AUDIOD + "User=phone-audiod\n",
                                           "phone-telephonyd.service": self.OLD_TELEPHONYD + "User=phone-telephonyd\n"
                                                                       "StateDirectory=phone/telephony\n",
                                           "phone-displayd.service": self.OLD_DISPLAYD + "User=phone-displayd\n",
                                           "phone-pushd.service": self.OLD_PUSHD + "User=phone-pushd\n"
                                                                  "StateDirectory=phone/pushd\n",
                                           "phone-mediad.service": self.OLD_MEDIAD + "User=phone-mediad\n",
                                           "phone-keystored.service": self.OLD_KEYSTORED + "User=phone-keystored\n"
                                                                      "StateDirectory=phone/keystore\n"},
                                          {}, users, self.OWNED), [])
        # The last User= counts, a drop-in's after the unit's; an empty one
        # is root again.
        self.assertEqual(self.users({"phone-smsd.service": self.SMSD + "User=\n"}), [("phone-smsd.service", self.ROOT)])
        self.assertEqual(self.users({"phone-smsd.service": self.OLD_SMSD},
                                    {"phone-smsd.service": ["[Service]\nUser=phone-smsd\n"]}), [])
        for user in ("root", "0"):
            self.assertEqual(self.users({"phone-smsd.service": self.OLD_SMSD + f"User={user}\n"}),
                             [("phone-smsd.service", self.ROOT)], user)
        # Only the long-running services of OOM_SCORES.
        self.assertEqual(self.users({"phone-wipe.service": self.OLD_SMSD}), [])

    def test_not_dynamic_nor_one_the_layer_does_not_add(self):
        self.assertEqual(self.users({"phone-smsd.service": self.OLD_SMSD + "DynamicUser=yes\n"}), [
            ("phone-smsd.service", "DynamicUser=: dbus-daemon refuses its users, no other unit can join its group, and "
                                   "the number its files are owned by is not kept: a user of its own, which a recipe of "
                                   "the layer adds")])
        self.assertEqual(self.users({"phone-smsd.service": self.OLD_SMSD + "User=nobody\n"}),
                         [("phone-smsd.service", "User=nobody, which no recipe of the layer adds (USERADD_PARAM)")])
        self.assertEqual(self.users({"phone-smsd.service": self.OLD_SMSD + "User=dev\n"}),
                         [("phone-smsd.service", "User=dev is 2000, not one of the services' numbers (9800-9899)")])

    # systemd hands a state directory over only when its top is not the
    # user's: what an image from before StateDirectory= (root, every
    # capability) leaves in it after the phone went back to that image
    # stays root's, and the service cannot open it.
    def test_its_directory_given_whole_at_boot(self):
        self.assertEqual(yc.service_users({"phone-smsd.service": self.SMSD}, {}, self.USERS, {}), [
            ("phone-smsd.service", "/var/lib/phone/smsd: the boot's tmpfiles.d does not give it to phone-smsd whole "
                                   "(Z /var/lib/phone/smsd - phone-smsd phone-smsd -): an image from before "
                                   "StateDirectory= that the phone went back to leaves root's files in it, under a top "
                                   "systemd takes for handed over")])
        self.assertEqual(yc.tmpfiles_owned(["d /var/lib/phone 0711 root root -\nZ /var/lib/phone/smsd/ - phone-smsd phone-smsd -\n"
                                            "z /var/lib/phone/ime - phone-imed phone-imed -\n"]),
                         {"/var/lib/phone/smsd": "phone-smsd"})
        self.assertEqual(yc.state_dirs("StateDirectory=phone/a phone/b:c\nStateDirectory=\nStateDirectory=phone/smsd/\n"),
                         ["/var/lib/phone/smsd"])

    def test_the_exceptions(self):
        factory = "[Service]\nExecStart=/usr/bin/phone-factory-test --serve\n"
        self.assertEqual(self.users({"phone-factory.service": factory}), [])
        self.assertEqual(self.users({"phone-factory.service": factory + "User=phone-factory\n"}), [
            ("phone-factory.service", "it no longer runs as root (User=phone-factory), but ROOT_SERVICES says it "
                                      "does: take it out")])
        # The camera helper's instances, root for phone-sandbox.
        inst = "[Service]\nExecStart=/usr/lib/phone/bin/phone-camerastart\n"
        self.assertEqual(self.users({"phone-camerad@.service": inst}), [])
        # Upstream's by the layer's drop-ins alone.
        self.assertEqual(self.users({}, {"ModemManager.service": ["[Service]\nOOMScoreAdjust=-900\n"]}), [])
        saved = dict(yc.ROOT_SERVICES)
        try:
            yc.ROOT_SERVICES["phone-gone.service"] = "nothing"
            self.assertEqual(self.users({}), [
                ("phone-gone.service", "ROOT_SERVICES names it, but it is no long-running service of OOM_SCORES")])
        finally:
            yc.ROOT_SERVICES.clear()
            yc.ROOT_SERVICES.update(saved)

    def test_the_numbers(self):
        fw = ('USERADD_PACKAGES = "${PN}"\nGROUPADD_PARAM:${PN} = "--system --gid 2000 dev"\n'
              'GROUPADD_PARAM:${PN} += "; --system --gid 9800 phone-smsd; -g 9801 phone-imed"\n'
              'USERADD_PARAM:${PN} = "--system --uid 2000 --gid 2000 dev; \\\n    --system --uid=9800 --gid 9800 phone-smsd"\n'
              'USERADD_PARAM:${PN} += "; -r -u 9801 -g 9801 phone-imed"\n')
        users, groups = yc.accounts({"fw.bb": fw})
        self.assertEqual(users, self.USERS)
        self.assertEqual(groups, self.USERS)
        self.assertEqual(yc.account_problems(users, groups), [])
        # kario-bsp's q6voiced has useradd pick its number: it owns no file
        # that outlives the image, but the layer's users do.
        users, groups = yc.accounts({
            "fw.bb": fw, "app.bb": 'USERADD_PARAM:${PN} = "--system --uid 10000 app"\n',
            "q6.bb": 'USERADD_PARAM:${PN} = "--system --no-create-home --home-dir / --shell /bin/false --user-group q6voiced"\n',
            "tel.bb": 'GROUPADD_PARAM:${PN} = "--system --gid 9801 phone-telephonyd"\n'})
        self.assertEqual(yc.account_problems(users, groups), [
            ("app.bb", "the user app is 10000: from 9900 on the numbers are the camera helper's and the apps' "
                       "(shell/sandbox.go)"),
            ("q6.bb", "the user q6voiced has no fixed number (--uid): useradd picks one at each build, and what it owns "
                      "in /var/lib/phone outlives the image"),
            ("tel.bb", "the group phone-telephonyd is 9801, as the group phone-imed is")])
        # A number the layer's conf gives (phone-keystored's: Kario's TA is
        # built to answer it); one it does not give is none.
        ks = ('GROUPADD_PARAM:${PN} += "; --system --gid ${KS_ID} ks"\n'
              'USERADD_PARAM:${PN} += "; --system --uid ${KS_ID} --gid ${KS_ID} ks; --system --uid ${NONE} other"\n')
        self.assertEqual(yc.layer_variables('PHONE_FW_SRCDIR := "${@x}"\nKS_ID = "9821"\nX ?= "a ${B}"\n'), {"KS_ID": "9821"})
        users, groups = yc.accounts({"ks.bb": ks}, {"KS_ID": "9821"})
        self.assertEqual((users, groups), ({"ks": ("ks.bb", 9821), "other": ("ks.bb", None)}, {"ks": ("ks.bb", 9821)}))

    def test_the_tas_keystored(self):
        # Kario's TA answers phone-keystored's user (docs/31 §12.7): its
        # number is written once, in the layer's conf, which phone-fw makes
        # the user and the group with and phone-tee builds the TA with.
        with open(os.path.join(LAYER, "conf", "layer.conf"), encoding="utf-8") as f:
            ks = yc.layer_variables(f.read())["PHONE_KEYSTORED_ID"]
        users, groups = yc.accounts(layer_recipes(), {"PHONE_KEYSTORED_ID": ks})
        self.assertEqual((users["phone-keystored"][1], groups["phone-keystored"][1]), (int(ks), int(ks)))
        users, groups = yc.accounts(layer_recipes())
        self.assertEqual((users["phone-keystored"][1], groups["phone-keystored"][1]), (None, None))
        tee = os.path.join(LAYER, "dynamic-layers", "meta-arm", "recipes-security", "phone-tee", "phone-tee_0.1.bb")
        with open(tee, encoding="utf-8") as f:
            self.assertIn("KARIO_TA_KEYSTORED_UID=${PHONE_KEYSTORED_ID}", f.read())

    def test_the_tee_clients_group(self):
        # phone-keystored opens /dev/tee0 by the group phone-tee's drop-in
        # names, which optee-client's udev rule must give it: meta-arm's
        # names it "tee" unless the layer says otherwise.
        sec = os.path.join(LAYER, "dynamic-layers", "meta-arm", "recipes-security")
        with open(os.path.join(sec, "phone-tee", "files", "phone-keystored-tee.conf"), encoding="utf-8") as f:
            group = re.search(r"(?m)^SupplementaryGroups=(\S+)$", f.read()).group(1)
        with open(os.path.join(sec, "optee", "optee-client_%.bbappend"), encoding="utf-8") as f:
            self.assertEqual(yc.layer_variables(f.read()).get("TEE_GROUP_NAME"), group)

    def test_the_layer_s_units(self):
        units, drop_ins = layer_units(), layer_drop_ins()
        with open(os.path.join(LAYER, "conf", "layer.conf"), encoding="utf-8") as f:
            users, groups = yc.accounts(layer_recipes(), yc.layer_variables(f.read()))
        with open(os.path.join(LAYER, "recipes-phone", "phone-fw", "files", "phone-tmpfiles.conf"), encoding="utf-8") as f:
            owned = yc.tmpfiles_owned([f.read()])
        self.assertEqual(yc.account_problems(users, groups), [])
        self.assertEqual(yc.service_users(units, drop_ins, users, owned), [])
        self.assertEqual(sorted(set(yc.ROOT_SERVICES) - set(units) - set(drop_ins)), [])
        self.assertTrue(all(why.strip() for why in yc.ROOT_SERVICES.values()))
        named = {n for names in yc.OOM_SCORES.values() for n in names}
        self.assertEqual(sorted(named - set(yc.ROOT_SERVICES)),
                         ["bluealsa.service", "phone-applet-testhost.service", "phone-audiod.service", "phone-displayd.service",
                          "phone-hal-audio.service",
                          "phone-hal-bridge.service", "phone-hal-fake-audio.service",
                          "phone-hal-fake-sensors.service", "phone-hal-fake.service", "phone-hal-fakecamera.service",
                          "phone-hal-fakeradio.service", "phone-hal-radio.service", "phone-hal-sensors.service",
                          "phone-hal-servicemanager.service",
                          "phone-imed.service", "phone-keystored.service", "phone-mediad.service", "phone-nfcd.service",
                          "phone-nfcnetlink@.service", "phone-pushd.service", "phone-smsd.service", "phone-telephonyd.service"])
        ids = {"phone-smsd": 9800, "phone-imed": 9801, "phone-telephonyd": 9802, "phone-nfcd": 9803, "phone-audiod": 9804,
               "phone-displayd": 9805, "phone-pushd": 9806, "phone-mediad": 9807, "phone-hal-servicemanager": 9808,
               "phone-hal-fake": 9809, "phone-hal-bridge": 9810, "phone-hal-radio": 9813, "phone-hal-fakeradio": 9814,
                   "phone-hal-sensors": 9815, "phone-hal-fake-sensors": 9816, "phone-hal-fakecamera": 9817,
                   "phone-hal-audio": 9818, "phone-hal-fake-audio": 9819, "phone-keystored": 9821,
                   "phone-applet-testhost": 9822, "phone-nfcnetlink": 9823, "bluealsa": 9830}
        self.assertEqual({n: users[n][1] for n in ids}, ids)
        self.assertEqual({n: groups[n][1] for n in ids}, ids)
        # The binderfs device's group, of no user.
        self.assertEqual(groups["phone-hal"], (os.path.join("recipes-phone", "phone-halhost", "phone-halhost_0.1.bb"), 9811))
        self.assertNotIn("phone-hal", users)
        sockets = {}
        for d, _, names in os.walk(LAYER):
            for n in names:
                if n.endswith(".socket"):
                    with open(os.path.join(d, n), encoding="utf-8") as f:
                        sockets[n] = f.read()
        self.assertEqual(yc.run_dir_sockets(units, drop_ins, sockets), [])
        # phone-displayd: the DRM cards by the video group, no capability
        # (it opens a card only to read its modes, and drops a master it
        # became by opening it), nothing writable; its socket systemd's,
        # root's alone (the Shell is its only client), started at boot.
        displayd = units["phone-displayd.service"]
        self.assertEqual(re.findall(r"^SupplementaryGroups=(.*)$", displayd, re.M), ["video"])
        self.assertNotRegex(displayd, r"(?m)^(StateDirectory|RuntimeDirectory|ReadWritePaths|AmbientCapabilities)=")
        self.assertEqual(re.findall(r"^CapabilityBoundingSet=(.*)$", displayd, re.M), [""])
        self.assertEqual(yc.unit_paths(displayd)[0], "strict")
        self.assertIn("Requires=phone-displayd.socket", displayd)
        self.assertRegex(sockets["phone-displayd.socket"], r"(?m)^ListenStream=/run/phone/displayd\.sock$")
        self.assertRegex(sockets["phone-displayd.socket"], r"(?m)^SocketMode=0600$")
        self.assertNotRegex(sockets["phone-displayd.socket"], r"(?m)^Socket(User|Group)=")
        fw_enabled = " ".join(re.findall(r'^SYSTEMD_SERVICE:\$\{PN\}\s*\+?=\s*"([^"]*)"',
                                         layer_recipes()[os.path.join("recipes-phone", "phone-fw", "phone-fw_0.1.bb")],
                                         re.M)).split()
        self.assertIn("phone-displayd.socket", fw_enabled)
        self.assertIn("phone-displayd.service", fw_enabled)
        # phone-mediad: the V4L2 cameras and udmabuf by the video group, no
        # capability, nothing writable but its runtime directory, which
        # holds its frames socket (/run/phone is root's), under its old name
        # too; its socket systemd's, root's alone.
        mediad = units["phone-mediad.service"]
        self.assertEqual(re.findall(r"^SupplementaryGroups=(.*)$", mediad, re.M), ["video", "phone-decoders"])
        self.assertEqual(re.findall(r"^RuntimeDirectory(?:Preserve)?=(.*)$", mediad, re.M), ["phone/mediad", "yes"])
        self.assertNotRegex(mediad, r"(?m)^(StateDirectory|ReadWritePaths|AmbientCapabilities)=")
        self.assertEqual(re.findall(r"^CapabilityBoundingSet=(.*)$", mediad, re.M), [""])
        self.assertEqual(yc.unit_paths(mediad)[0], "strict")
        self.assertIn("Requires=phone-mediad.socket", mediad)
        self.assertRegex(sockets["phone-mediad.socket"], r"(?m)^SocketMode=0600$")
        with open(os.path.join(LAYER, "recipes-phone", "phone-fw", "files", "phone-tmpfiles.conf"), encoding="utf-8") as f:
            self.assertRegex(f.read(), r"(?m)^L /run/phone/mediad-frames\.sock - - - - mediad/mediad-frames\.sock$")
        with open(os.path.join(LAYER, "recipes-phone", "phone-fw", "files", "60-phone-mediad.rules"), encoding="utf-8") as f:
            rules = [line for line in f.read().splitlines() if line and not line.startswith("#")]
        self.assertEqual(rules, ['SUBSYSTEM=="misc", KERNEL=="udmabuf", GROUP="video", MODE="0660"'])
        # The camera's helper: an instance of phone-camerad@ as root for each
        # of mediad's connections (Accept=yes), on the socket mediad asks,
        # which lets in root and mediad's group alone, where the image has
        # the helper; phone-sandbox's capabilities and the helper's kill
        # (root signals the helper's own user only with CAP_KILL), no system
        # call filter of systemd's the helper would inherit (ConfinedStarters
        # holds it to systemd's others), never started again, a failed
        # one collected (CollectMode= is [Unit]'s: systemd ignores it in
        # [Service], saying so in the journal alone).
        camerad = sockets["phone-camerad.socket"]
        listen = re.findall(r"^ListenStream=(.*)$", camerad, re.M)
        self.assertEqual(listen, ["/run/phone/camerad.sock"])
        self.assertRegex(mediad, rf"(?m)^ExecStart=/usr/bin/phone-mediad --run-dir /run/phone --camera-socket {listen[0]}$")
        self.assertEqual(re.findall(r"^(?:Accept|SocketGroup|SocketMode|SocketUser)=(.*)$", camerad, re.M),
                         ["phone-mediad", "0660", "yes"])
        self.assertRegex(camerad, r"(?m)^ConditionPathExists=/usr/lib/phone/bin/phone-camerad$")
        inst = units["phone-camerad@.service"]
        self.assertRegex(inst, r"(?m)^ExecStart=/usr/lib/phone/bin/phone-camerastart$")
        self.assertNotRegex(inst, r"(?m)^(User|Group|DynamicUser|SystemCallFilter|PrivateNetwork|AmbientCapabilities)=")
        self.assertEqual(re.findall(r"^CapabilityBoundingSet=(.*)$", inst, re.M),
                         ["CAP_KILL CAP_SYS_ADMIN CAP_SETUID CAP_SETGID"])
        self.assertEqual(re.findall(r"^Restart=(.*)$", inst, re.M), ["no"])
        self.assertRegex(inst.split("[Service]")[0], r"(?m)^CollectMode=inactive-or-failed$")
        self.assertEqual(yc.unit_paths(inst)[0], "strict")
        self.assertIn("phone-camerad.socket", fw_enabled)
        self.assertNotIn("phone-camerad@.service", fw_enabled)
        # The decoders: an instance of phone-decoders@ as root for each
        # connection (Accept=yes) of the socket media/decoder dials, which
        # lets in root and the decoders' group alone (9812, of no user),
        # phone-audiod's and phone-mediad's; phone-sandbox's capabilities
        # and the decoder's kill, no seccomp filter of systemd's the
        # decoder would inherit but the one PrivateDevices= adds (@raw-io),
        # neither the state directory nor the services' sockets there; the
        # OOM killer's first, a few tasks; never started again, a failed
        # one collected.
        with open(os.path.join(HERE, "..", "media", "decoder", "decoder.go"), encoding="utf-8") as f:
            dialed = re.search(r'^const Socket = "([^"]+)"$', f.read(), re.M).group(1)
        decoders = sockets["phone-decoders.socket"]
        self.assertEqual(re.findall(r"^ListenSequentialPacket=(.*)$", decoders, re.M), [dialed])
        self.assertEqual(re.findall(r"^(?:Accept|SocketGroup|SocketMode|SocketUser)=(.*)$", decoders, re.M),
                         ["phone-decoders", "0660", "yes"])
        self.assertEqual(groups["phone-decoders"][1], 9812)
        self.assertNotIn("phone-decoders", users)
        inst = units["phone-decoders@.service"]
        self.assertRegex(inst, r"(?m)^ExecStart=/usr/lib/phone/bin/phone-decoderstart$")
        self.assertNotRegex(inst, r"(?m)^(User|Group|DynamicUser|SystemCallFilter|RestrictNamespaces|"
                                  r"AmbientCapabilities)=")
        self.assertEqual(re.findall(r"^CapabilityBoundingSet=(.*)$", inst, re.M),
                         ["CAP_KILL CAP_SYS_ADMIN CAP_SETUID CAP_SETGID"])
        self.assertEqual(re.findall(r"^(?:Restart|OOMScoreAdjust|TasksMax|PrivateDevices)=(.*)$", inst, re.M),
                         ["no", "1000", "64", "yes"])
        self.assertRegex(inst.split("[Service]")[0], r"(?m)^CollectMode=inactive-or-failed$")
        self.assertEqual(yc.unit_paths(inst), ("strict", {"/var/lib/phone": "none", "/run/phone": "none"}))
        self.assertIn("phone-decoders.socket", fw_enabled)
        self.assertNotIn("phone-decoders@.service", fw_enabled)
        for u in ("phone-audiod.service", "phone-mediad.service"):
            self.assertIn("phone-decoders", " ".join(re.findall(r"^SupplementaryGroups=(.*)$", units[u], re.M)).split(), u)
        # phone-keystored's socket lets in root (the Shell) and phone-pushd's
        # group (9806, made before its user), which keystored gives the push
        # identity's attestation alone (programs/keystored's callers).
        self.assertEqual(re.findall(r"^Socket(?:User|Group|Mode)=(.*)$", sockets["phone-keystored.socket"], re.M),
                         ["phone-pushd", "0660"])
        self.assertEqual(groups["phone-pushd"][1], 9806)
        # phone-pushd: of that group as its own (no supplementary one), no
        # capability, nothing writable but its directory; what a pushd that
        # ran as root left at the state directory's top moved in by root
        # ("+") before each start; its socket systemd's, root's alone (the
        # Shell is its only client), started at boot; the simulated
        # gateway's certificate within its group's reach.
        pushd = units["phone-pushd.service"]
        self.assertEqual(re.findall(r"^(?:User|Group|SupplementaryGroups)=(.*)$", pushd, re.M), ["phone-pushd"])
        self.assertEqual(re.findall(r"^CapabilityBoundingSet=(.*)$", pushd, re.M), [""])
        self.assertNotRegex(pushd, r"(?m)^(AmbientCapabilities|ReadWritePaths|RuntimeDirectory)=")
        self.assertEqual(yc.unit_paths(pushd), ("strict", {"/var/lib/phone/keystore": "none", "/var/lib/phone/factory": "none",
                                                           "/var/lib/phone/pushd": "write", "/sys/kernel": "read"}))
        self.assertEqual(re.findall(r"^StateDirectory(?:Mode)?=(.*)$", pushd, re.M), ["phone/pushd", "0700"])
        self.assertEqual(re.findall(r"^ExecStartPre=(.*)$", pushd, re.M),
                         ["+/usr/bin/phone-pushd --state-dir /var/lib/phone --move-state"])
        self.assertIn("Requires=phone-pushd.socket", pushd)
        self.assertRegex(sockets["phone-pushd.socket"], r"(?m)^ListenStream=/run/phone/pushd\.sock$")
        self.assertRegex(sockets["phone-pushd.socket"], r"(?m)^SocketMode=0600$")
        self.assertNotRegex(sockets["phone-pushd.socket"], r"(?m)^Socket(User|Group)=")
        self.assertIn("phone-pushd.socket", fw_enabled)
        self.assertIn("phone-pushd.service", fw_enabled)
        with open(os.path.join(LAYER, "recipes-phone", "phone-fw", "files", "phone-tmpfiles.conf"), encoding="utf-8") as f:
            self.assertRegex(f.read(), r"(?m)^d /var/lib/phone/pushgw-tls 0750 root phone-pushd -$")
        repo = os.path.join(HERE, "..")

        def read(p):
            with open(os.path.join(repo, p), encoding="utf-8") as f:
                return f.read()
        self.assertEqual(yc.unchecked_callers(units, drop_ins, sockets, yc.go_packages(repo),
                                              lambda d: yc.go_source(os.path.join(repo, d)), read), [])
        # phone-audiod: the sound card by the audio group, telephonyd's
        # calls by its group; the card's set-up, which a restart mid-call
        # carries on from, in a runtime directory of its own kept until
        # the reboot (/run/phone is root's), under its old name too; its
        # socket systemd's; the jack's input node, and no other, its
        # group's to read.
        audiod = units["phone-audiod.service"]
        self.assertEqual(re.findall(r"^SupplementaryGroups=(.*)$", audiod, re.M), ["audio phone-telephonyd", "phone-decoders"])
        self.assertEqual(re.findall(r"^RuntimeDirectory(?:Preserve)?=(.*)$", audiod, re.M), ["phone/audiod", "yes"])
        self.assertNotRegex(audiod, r"(?m)^(StateDirectory|ReadWritePaths|AmbientCapabilities)=")
        with open(os.path.join(LAYER, "recipes-phone", "phone-fw", "files", "phone-tmpfiles.conf"), encoding="utf-8") as f:
            self.assertRegex(f.read(), r"(?m)^L /run/phone/audiod-ucm\.json - - - - audiod/audiod-ucm\.json$")
        with open(os.path.join(LAYER, "recipes-phone", "phone-fw", "files", "phone-audiod.socket"), encoding="utf-8") as f:
            socket = f.read()
        self.assertRegex(socket, r"(?m)^ListenStream=/run/phone/audiod\.sock$")
        self.assertRegex(socket, r"(?m)^SocketMode=0600$")
        with open(os.path.join(LAYER, "recipes-phone", "phone-fw", "files", "60-phone-audiod.rules"), encoding="utf-8") as f:
            rules = [line for line in f.read().splitlines() if line and not line.startswith("#")]
        self.assertEqual(rules, ['SUBSYSTEM=="input", KERNEL=="event*", ATTRS{phys}=="ALSA", GROUP="phone-audiod", '
                                 'MODE="0640"'])
        # phone-smsd and phone-nfcd (SIM1) reach telephonyd's socket by its
        # group, which telephonyd's unit makes the socket's (0660,
        # telephonyd/src/server.cpp).
        for u in ("phone-smsd.service", "phone-nfcd.service"):
            self.assertEqual(re.findall(r"^SupplementaryGroups=(.*)$", units[u], re.M), ["phone-telephonyd"], u)
        tel = units["phone-telephonyd.service"]
        self.assertEqual(re.findall(r"^(?:User|Group)=(.*)$", tel, re.M), ["phone-telephonyd", "phone-telephonyd"])
        # telephonyd keeps CAP_KILL alone, for ModemManager's terse state
        # (SIGUSR1 and SIGUSR2 to root's process), and no supplementary
        # group; its runtime directory, kept while it restarts, holds its
        # socket and the emergency numbers (telephonyd_paths).
        for key in ("AmbientCapabilities", "CapabilityBoundingSet"):
            self.assertEqual(re.findall(rf"^{key}=(.*)$", tel, re.M), ["CAP_KILL"], key)
        self.assertNotRegex(tel, r"(?m)^(SupplementaryGroups|Sockets)=")
        # Under ProtectSystem=strict (wt-unithardening, 2026-12-16) it writes
        # the simulated SIM card's directory beside its own, never
        # /run/phone.
        self.assertEqual(re.findall(r"^ReadWritePaths=(.*)$", tel, re.M), ["-/var/lib/phone/sim-card"])
        self.assertEqual(re.findall(r"^RuntimeDirectory(?:Mode|Preserve)?=(.*)$", tel, re.M),
                         ["phone/telephony", "0755", "yes"])
        self.assertEqual(re.findall(r"^StateDirectory(?:Mode)?=(.*)$", tel, re.M), ["phone/telephony", "0700"])
        self.assertFalse(os.path.exists(os.path.join(LAYER, "recipes-phone", "phone-telephonyd", "files",
                                                     "phone-telephonyd.socket")))
        with open(os.path.join(LAYER, "recipes-phone", "phone-fw", "files", "phone-tmpfiles.conf"), encoding="utf-8") as f:
            tmpfiles = f.read()
        self.assertRegex(tmpfiles, r"(?m)^L /run/phone/telephonyd\.sock - - - - telephony/telephonyd\.sock$")
        self.assertEqual(yc.telephonyd_paths(units, drop_ins, [tmpfiles]), [])
        # The simulated SIM card's directory, telephonyd's group's, setgid,
        # which phone-nfcd (in that group) writes as well, where it is; the
        # others in that group, for telephonyd's socket alone, do not reach
        # it (before, the card was in nfcd's own directory).
        self.assertRegex(tmpfiles, r"(?m)^d /var/lib/phone/sim-card 2770 phone-telephonyd phone-telephonyd -$")
        self.assertEqual(re.findall(r"^ReadWritePaths=(.*)$", units["phone-nfcd.service"], re.M),
                         ["-/var/lib/phone/sim-card"])
        joined = sorted(u for u, text in units.items()
                        if "phone-telephonyd" in " ".join(re.findall(r"^SupplementaryGroups=(.*)$", text, re.M)).split())
        self.assertEqual(joined, ["phone-audiod.service", "phone-nfcd.service", "phone-smsd.service"])
        self.assertEqual({u: yc.reach(*yc.unit_paths(units[u] + "".join(drop_ins.get(u, []))), "/var/lib/phone/sim-card")
                          for u in joined},
                         {"phone-audiod.service": "none", "phone-nfcd.service": "write", "phone-smsd.service": "none"})
        # phone-nfcd keeps no capability on any board (the simulated
        # controller, a raw NCI node of its group's); the 6T's kernel NFC
        # commands' CAP_NET_ADMIN is phone-nfcnetlink@'s instances'
        # (tools/sku_test.py).
        nfcd = units["phone-nfcd.service"]
        merged = nfcd + "".join(drop_ins.get("phone-nfcd.service", []))
        self.assertEqual(re.findall(r"^CapabilityBoundingSet=(.*)$", merged, re.M), [""])
        self.assertNotRegex(merged, r"(?m)^AmbientCapabilities=")
        # The sockets are systemd's: /run/phone is root's.
        fw = os.path.join(LAYER, "recipes-phone", "phone-fw")
        for u in ("phone-smsd", "phone-imed", "phone-nfcd"):
            with open(os.path.join(fw, "files", u + ".socket"), encoding="utf-8") as f:
                socket = f.read()
            self.assertRegex(socket, rf"(?m)^ListenStream=/run/phone/{u.removeprefix('phone-')}\.sock$", u)
            self.assertRegex(socket, r"(?m)^SocketMode=0600$", u)
        for u in ("phone-smsd", "phone-imed"):
            self.assertIn(f"Requires={u}.socket", units[u + ".service"], u)
        # phone-nfcd's listens only where the board names a controller
        # (phone-sku, by sku.json's nfc): elsewhere nfcd exits at once, and
        # a socket would tell the Shell there is NFC. So phone-fw does not
        # enable it, and nfcd's unit neither wants nor requires it; nor
        # phone-nfcnetlink's, which phone-sku enables on the 6T alone.
        self.assertRegex(nfcd, r"(?m)^After=phone-nfcd\.socket phone-nfcnetlink\.socket$")
        self.assertNotRegex(nfcd, r"(?m)^(Wants|Requires|BindsTo)=.*phone-nfc(d|netlink)\.socket")
        recipes = layer_recipes()
        fw_recipe = recipes[os.path.join("recipes-phone", "phone-fw", "phone-fw_0.1.bb")]
        enabled = re.findall(r'^SYSTEMD_SERVICE:\$\{PN\}\s*\+?=\s*"([^"]*)"', fw_recipe, re.M)
        self.assertIn("phone-nfcd.service", " ".join(enabled).split())
        self.assertNotIn("phone-nfcd.socket", " ".join(enabled).split())
        sku = recipes[os.path.join("recipes-phone", "phone-sku", "phone-sku_0.1.bb")]
        self.assertIn("json.loads(text).get('nfc')", sku)
        self.assertRegex(sku, r"ln -s \.\./phone-nfcd\.socket \$\{D\}\$\{systemd_system_unitdir\}/sockets\.target\.wants/")
        # The HAL host: a user each, of the phone-hal group, which the
        # servicemanager's unit gives the binderfs device to as root before
        # each start; no capability, nothing writable but the bridges' and
        # the fake radio HAL's runtime directories, which hold their sockets:
        # phone-hal-bridge's and the fake radio HAL's root's alone (the Shell
        # is their only client) under names in /run/phone too,
        # phone-hal-sensors' its group's (Group=, for the services that read
        # sensors) where hal/sensor dials it, phone-hal-audio's likewise
        # (phone-audiod joins it where calls go through the audio HAL).
        # The fake camera provider (phone-camerad's) is one of them.
        hal = os.path.join(LAYER, "recipes-phone", "phone-halhost")
        for u in ("phone-hal-servicemanager", "phone-hal-fake", "phone-hal-bridge", "phone-hal-radio", "phone-hal-fakeradio",
                  "phone-hal-sensors", "phone-hal-fake-sensors", "phone-hal-fakecamera", "phone-hal-audio",
                  "phone-hal-fake-audio"):
            text = units[u + ".service"]
            want = [u, u, "phone-hal"] if u in ("phone-hal-sensors", "phone-hal-audio") else [u, "phone-hal"]
            self.assertEqual(re.findall(r"^(?:User|Group|SupplementaryGroups)=(.*)$", text, re.M), want, u)
            self.assertEqual(re.findall(r"^CapabilityBoundingSet=(.*)$", text, re.M), [""], u)
            self.assertNotRegex(text, r"(?m)^(AmbientCapabilities|StateDirectory|ReadWritePaths)=")
            self.assertEqual(yc.unit_paths(text), ("strict", {"/var/lib/phone/keystore": "none",
                                                              "/var/lib/phone/factory": "none"}), u)
            self.assertRegex(text, r"(?m)^NoNewPrivileges=yes$")
            self.assertRegex(text, rf"(?m)^ExecStart=/usr/bin/{u} (.* )?{yc.HAL_BINDERFS}/hal( |$)", u)
        self.assertEqual(re.findall(r"^ExecStartPre=(.*)$", units["phone-hal-servicemanager.service"], re.M),
                         [f"+/usr/bin/phone-hal-servicemanager --make phone-hal {yc.HAL_BINDERFS}/hal"])
        self.assertEqual(yc.hal_binder_groups(units, drop_ins), [])
        # Under /dev: phone-sandbox gives its helpers devices only there,
        # and an empty /run.
        self.assertEqual(yc.HAL_BINDERFS, "/dev/binderfs")
        with open(os.path.join(hal, "files", "dev-binderfs.mount"), encoding="utf-8") as f:
            mount = f.read()
        self.assertRegex(mount, rf"(?m)^Where={yc.HAL_BINDERFS}$")
        self.assertEqual(re.findall(r"^Options=(.*)$", mount, re.M), ["nosuid,noexec"])
        bridge = units["phone-hal-bridge.service"]
        self.assertRegex(bridge, r"(?m)^ExecStart=.* --socket /run/phone/hal-bridge/hal-bridge\.sock$")
        self.assertEqual(re.findall(r"^RuntimeDirectory(?:Mode|Preserve)?=(.*)$", bridge, re.M), ["phone/hal-bridge"])
        sensors = units["phone-hal-sensors.service"]
        self.assertRegex(sensors, r"(?m)^ExecStart=.* --socket /run/phone-sensors/sensors\.sock$")
        self.assertEqual(re.findall(r"^RuntimeDirectory(?:Mode|Preserve)?=(.*)$", sensors, re.M), ["phone-sensors", "0750"])
        with open(os.path.join(HERE, "..", "hal", "sensor", "hub.go"), encoding="utf-8") as f:
            self.assertRegex(f.read(), r'HubSock\s*=\s*"/run/phone-sensors/sensors\.sock"')
        for u in ("phone-hal-servicemanager", "phone-hal-fake", "phone-hal-fake-sensors", "phone-hal-fakecamera",
                  "phone-hal-fake-audio"):
            self.assertNotRegex(units[u + ".service"], r"(?m)^RuntimeDirectory=", u)
        with open(os.path.join(hal, "files", "phone-halhost-tmpfiles.conf"), encoding="utf-8") as f:
            tmpfiles = f.read()
        # phone-hal-audio's in a runtime directory of its group's, under its
        # old name, where phone-audiod dials it (--hal-call: phone-sku's
        # drop-in, tools/sku.py's AUDIOD_HAL).
        audio = units["phone-hal-audio.service"]
        self.assertRegex(audio, r"(?m)^ExecStart=.* --socket /run/phone/hal-audio/hal-audio\.sock$")
        self.assertEqual(re.findall(r"^RuntimeDirectory(?:Mode|Preserve)?=(.*)$", audio, re.M), ["phone/hal-audio", "0750"])
        self.assertRegex(tmpfiles, r"(?m)^L /run/phone/hal-audio\.sock - - - - hal-audio/hal-audio\.sock$")
        with open(os.path.join(HERE, "..", "halhost", "src", "audiobridge.c"), encoding="utf-8") as f:
            self.assertRegex(f.read(), r'#define DEFAULT_SOCKET "/run/phone/hal-audio\.sock"')
        with open(os.path.join(HERE, "..", "shell", "audiohal_headless.go"), encoding="utf-8") as f:
            self.assertRegex(f.read(), r'halAudioPath\s*=\s*"/run/phone/hal-audio\.sock"')
        for u, go, var in (("bridge", "halhost_headless.go", "halBridgePath"), ("fakeradio", "halradio_headless.go", "halRadioPath")):
            text = units[f"phone-hal-{u}.service"]
            self.assertRegex(text, rf"(?m)^ExecStart=.* --socket /run/phone/hal-{u}/hal-{u}\.sock$")
            self.assertEqual(re.findall(r"^RuntimeDirectory(?:Mode|Preserve)?=(.*)$", text, re.M), [f"phone/hal-{u}"])
            self.assertRegex(tmpfiles, rf"(?m)^L /run/phone/hal-{u}\.sock - - - - hal-{u}/hal-{u}\.sock$")
            with open(os.path.join(HERE, "..", "shell", go), encoding="utf-8") as f:
                self.assertRegex(f.read(), rf'{var}\s*=\s*"/run/phone/hal-{u}\.sock"')
        for u in ("phone-hal-servicemanager", "phone-hal-fake", "phone-hal-radio"):
            self.assertNotRegex(units[u + ".service"], r"(?m)^RuntimeDirectory=", u)
        # The radio relay's socket systemd's, where telephonyd dials
        # (hal-radio.sock in its --run-dir), and its user's alone, not its
        # group's; the relay takes that user's connections alone too
        # (--peer, by SO_PEERCRED: PEER_CHECKED).
        relay = units["phone-hal-radio.service"]
        self.assertRegex(relay, r"(?m)^ExecStart=/usr/bin/phone-hal-radio .*--peer phone-telephonyd$")
        self.assertIn("Requires=phone-hal-radio.socket", relay)
        self.assertEqual(re.findall(r"^(ListenSequentialPacket|SocketUser|SocketGroup|SocketMode)=(.*)$",
                                    sockets["phone-hal-radio.socket"], re.M),
                         [("ListenSequentialPacket", "/run/phone/hal-radio.sock"), ("SocketUser", "phone-telephonyd"),
                          ("SocketMode", "0600")])
        self.assertEqual(yc.socket_openers(sockets["phone-hal-radio.socket"]), "the user phone-telephonyd")
        self.assertRegex(units["phone-telephonyd.service"], r"(?m)^ExecStart=/usr/bin/phone-telephonyd --run-dir /run/phone ")
        self.assertNotIn("--radio-socket", units["phone-telephonyd.service"])
        with open(os.path.join(HERE, "..", "telephonyd", "src", "main.cpp"), encoding="utf-8") as f:
            self.assertIn('radio = (std::filesystem::path(run_dir) / "hal-radio.sock").string();', f.read())
        self.assertEqual(yc.PEER_CHECKED, {"phone-hal-radio": "halhost/src/relay.c"})
        halhost = recipes[os.path.join("recipes-phone", "phone-halhost", "phone-halhost_0.1.bb")]
        self.assertIn("phone-halhost-tmpfiles.conf ${D}${nonarch_libdir}/tmpfiles.d/phone-halhost.conf", halhost)
        self.assertLessEqual({"phone-hal-radio.socket", "phone-hal-radio.service", "phone-hal-fakeradio.service"},
                             set(" ".join(re.findall(r'^SYSTEMD_SERVICE:\$\{PN\}\s*\+?=\s*"([^"]*)"', halhost, re.M)).split()))

    # The raw NCI node and the eSE's SPI node a board names were root's;
    # phone-nfcd opens them as a user of its own, by its group, which only
    # phone-nfcd's udev rule gives.
    def test_the_boards_nfc_nodes(self):
        rules = ('# KERNEL=="pn544", GROUP="phone-nfcd"\nKERNEL=="nxp-nci|sn1*", GROUP="phone-nfcd", MODE="0660"\n'
                 'KERNEL=="pn553", GROUP="radio"\nKERNEL=="p73", GROUP="phone-nfcd", MODE="0660"\n')
        boards = {"a": {"nfc": "nci:/dev/nxp-nci"}, "b": {"nfc": "nci:/dev/sn100"}, "c": {"nfc": "nci:/dev/pn544"},
                  "d": {"nfc": "nci:/dev/pn553"}, "e": {"nfc": "sim"}, "f": {"nfc": "netlink:nfc0"}, "g": {},
                  "h": {"nfc": "nci:/dev/nxp-nci", "nfc_ese": "spi:/dev/p73"},
                  "i": {"nfc": "nci:/dev/nxp-nci", "nfc_ese": "spi:/dev/p61"}}
        self.assertEqual(yc.unruled_nfc_nodes(boards, rules),
                         [("c", "nfc", "/dev/pn544"), ("d", "nfc", "/dev/pn553"), ("i", "nfc_ese", "/dev/p61")])
        boards = {}
        for n in os.listdir(os.path.join(HERE, "..", "sku", "boards")):
            with open(os.path.join(HERE, "..", "sku", "boards", n), "rb") as f:
                boards[n.removesuffix(".toml")] = tomllib.load(f)
        # The QCM6490 candybars' SN220 (NXP's nxpnfc) and its eSE (p73);
        # the emulator's is simulated, in nfcd itself, and the 6T's the
        # kernel's subsystem, neither with an eSE nfcd reaches.
        self.assertEqual({b: (boards[b].get("nfc"), boards[b].get("nfc_ese")) for b in ("qcm6490-ref", "qemuarm64", "oneplus-fajita")},
                         {"qcm6490-ref": ("nci:/dev/nxp-nci", "spi:/dev/p73"), "qemuarm64": ("sim", None),
                          "oneplus-fajita": ("netlink", None)})
        with open(os.path.join(LAYER, yc.NFCD_RULES), encoding="utf-8") as f:
            self.assertEqual(yc.unruled_nfc_nodes(boards, f.read()), [])


class RunDirSockets(unittest.TestCase):
    # wt-svcuserdisplayd (2026-12-15): phone-displayd made its socket in
    # /run/phone itself, as root; as phone-displayd it can make nothing
    # there, and without a socket unit it would fail at every start.
    DISPLAYD = ServiceUsers.OLD_DISPLAYD + "User=phone-displayd\n"
    SOCKET = "[Socket]\nListenStream=/run/phone/displayd.sock\nSocketMode=0600\n"
    AFTER = "[Unit]\nRequires=phone-displayd.socket\nAfter=phone-displayd.socket\n"

    def sockets(self, unit, sockets=None, drop_ins=()):
        return yc.run_dir_sockets({"phone-displayd.service": unit}, {"phone-displayd.service": list(drop_ins)},
                                  {"phone-displayd.socket": self.SOCKET} if sockets is None else sockets)

    def test_a_user_of_its_own_without_a_socket_unit(self):
        self.assertEqual(self.sockets(self.DISPLAYD, {}), [
            ("phone-displayd.service", "it serves on /run/phone/displayd.sock as phone-displayd, but no "
                                       "phone-displayd.socket of the layer listens there: /run/phone is root's, and it "
                                       "cannot make its socket there")])
        self.assertEqual(self.sockets(self.DISPLAYD, {"phone-displayd.socket": "[Socket]\nListenStream=/run/displayd.sock\n"}),
                         self.sockets(self.DISPLAYD, {}))
        self.assertEqual(self.sockets(self.DISPLAYD), [
            ("phone-displayd.service", "not after phone-displayd.socket (After=): started before it listens, it gets "
                                       "no socket from systemd and cannot make one in /run/phone")])
        self.assertEqual(self.sockets(self.AFTER + self.DISPLAYD), [])
        self.assertEqual(self.sockets(self.DISPLAYD, drop_ins=[self.AFTER]), [])

    def test_what_it_leaves(self):
        # Root, as before, makes its socket; a dynamic user is service_users'.
        self.assertEqual(self.sockets(ServiceUsers.OLD_DISPLAYD, {}), [])
        self.assertEqual(self.sockets(self.DISPLAYD + "User=root\n", {}), [])
        # Elsewhere than the Shell's directory, or a socket of its own.
        self.assertEqual(self.sockets(self.DISPLAYD.replace("--run-dir /run/phone", "--run-dir /tmp/run"), {}), [])
        self.assertEqual(yc.run_dir_sockets({"phone-telephonyd.service": TelephonydPaths.TEL}, {}, {}), [])
        self.assertEqual(self.sockets(self.DISPLAYD.replace("--run-dir /run/phone", "--run-dir=/run/phone"), {}),
                         self.sockets(self.DISPLAYD, {}))
        # Only the long-running services of OOM_SCORES.
        self.assertEqual(yc.run_dir_sockets({"phone-wipe.service": self.DISPLAYD}, {}, {}), [])

    # wt-svcuserhalhost (2026-12-16): phone-hal-bridge made its socket in
    # /run/phone itself (--socket), as root.
    def test_a_socket_of_its_own(self):
        old = ServiceUsers.OLD_HAL["phone-hal-bridge.service"]
        self.assertEqual(yc.run_dir_sockets({"phone-hal-bridge.service": old}, {}, {}), [])
        user = old + "User=phone-hal-bridge\n"
        why = [("phone-hal-bridge.service", "it makes its socket /run/phone/hal-bridge.sock as phone-hal-bridge, but "
                                            "/run/phone is root's: in its RuntimeDirectory=, a tmpfiles.d L line at "
                                            "the name its clients dial")]
        self.assertEqual(yc.run_dir_sockets({"phone-hal-bridge.service": user}, {}, {}), why)
        self.assertEqual(yc.run_dir_sockets({"phone-hal-bridge.service": user.replace("--socket ", "--socket=")}, {}, {}),
                         why)
        moved = user.replace("/run/phone/hal-bridge.sock", "/run/phone/hal-bridge/hal-bridge.sock")
        self.assertEqual(yc.run_dir_sockets({"phone-hal-bridge.service": moved + "RuntimeDirectory=phone/hal-bridge\n"},
                                            {}, {}), [])


class HalBinderGroups(unittest.TestCase):
    # wt-svcuserhalhost (2026-12-16): the HAL host's three services ran as
    # root, as binderfs makes its devices root's and 0600, takes no owner or
    # mode at the mount and tells udev nothing of them. Their device was
    # under /run/phone/hal until wt-camerahalqemu (2026-12-17).
    OLD = {u: text.replace("/run/phone/hal/binderfs", yc.HAL_BINDERFS) for u, text in ServiceUsers.OLD_HAL.items()}
    MAKE = f"ExecStartPre=+/usr/bin/phone-hal-servicemanager --make phone-hal {yc.HAL_BINDERFS}/hal\n"

    def units(self, extra="SupplementaryGroups=phone-hal\n", make=MAKE):
        out = {u: text + f"User={u.removesuffix('.service')}\n" + extra for u, text in self.OLD.items()}
        out["phone-hal-servicemanager.service"] += make
        return out

    def test_users_of_their_own(self):
        self.assertEqual(yc.hal_binder_groups(self.units(), {}), [])
        # Group= does as well; a drop-in's after the unit's.
        self.assertEqual(yc.hal_binder_groups(self.units("Group=phone-hal\n"), {}), [])
        self.assertEqual(yc.hal_binder_groups(self.units(""), {u: ["[Service]\nSupplementaryGroups=phone-hal\n"]
                                                              for u in self.OLD}), [])

    def test_not_of_the_group(self):
        def why(u):
            return (u, f"it opens {yc.HAL_BINDERFS}/hal as {u.removesuffix('.service')}, not of phone-hal "
                       "(SupplementaryGroups=): the device is root's and phone-hal's alone (0660)")
        self.assertEqual(yc.hal_binder_groups(self.units(""), {}),
                         [why("phone-hal-bridge.service"), why("phone-hal-fake.service"),
                          why("phone-hal-servicemanager.service")])
        units = self.units()
        units["phone-hal-fake.service"] += "SupplementaryGroups=\nSupplementaryGroups=video\n"
        self.assertEqual(yc.hal_binder_groups(units, {}), [why("phone-hal-fake.service")])

    def test_the_device_made_and_given_by_root(self):
        why = [("phone-hal-servicemanager.service",
                "phone-hal-bridge.service phone-hal-fake.service phone-hal-servicemanager.service open "
                f"{yc.HAL_BINDERFS}/hal as users of their own, but no step of its unit run as root "
                f"(ExecStartPre=+... --make phone-hal {yc.HAL_BINDERFS}/hal) gives it to phone-hal: binderfs makes "
                "it root's and 0600, and binder-control is root's alone")]
        self.assertEqual(yc.hal_binder_groups(self.units(make=""), {}), why)
        # "!" runs it as root, but with the unit's empty bounding set: no
        # CAP_CHOWN for a group root is not of.
        self.assertEqual(yc.hal_binder_groups(self.units(make=self.MAKE.replace("=+", "=!")), {}), why)
        self.assertEqual(yc.hal_binder_groups(self.units(make=self.MAKE.replace("phone-hal ", "video ")), {}), why)
        self.assertEqual(yc.hal_binder_groups(self.units(make=self.MAKE + "ExecStartPre=\n"), {}), why)
        self.assertEqual(yc.hal_binder_groups(self.units(make=self.MAKE.replace("=+", "=-+")), {}), [])
        # The fake and the bridge as users need it with the servicemanager
        # as root too.
        units = self.units(make="")
        units["phone-hal-servicemanager.service"] = self.OLD["phone-hal-servicemanager.service"]
        self.assertEqual(yc.hal_binder_groups(units, {}), [
            ("phone-hal-servicemanager.service", why[0][1].replace(" phone-hal-servicemanager.service", ""))])

    def test_what_it_leaves(self):
        # Root opens the device as binderfs makes it.
        self.assertEqual(yc.hal_binder_groups(self.OLD, {}), [])
        self.assertEqual(yc.hal_binder_groups({u: text + "User=root\n" for u, text in self.units("", "").items()}, {}), [])
        # Only the long-running services of OOM_SCORES.
        self.assertEqual(yc.hal_binder_groups({"phone-selftest.service": self.OLD["phone-hal-fake.service"]
                                               + "User=nobody\n"}, {}), [])


class UncheckedCallers(unittest.TestCase):
    # wt-keystoredpeercred (2026-12-15): keystored answered whoever opened its
    # socket, every method (wire.Serve), so the socket could let in root
    # alone; phone-pushd's group in, it would have had what root has.
    KEYSTORED = "[Service]\nExecStart=/usr/bin/phone-keystored --run-dir /run/phone --state-dir /var/lib/phone\n"
    SOCKET = "[Socket]\nListenStream=/run/phone/keystored.sock\nSocketGroup=phone-pushd\nSocketMode=0660\n"
    SERVE = 'log.Fatal(wire.Serve(filepath.Join(*runDir, svc.KeystoredSock), handler(ks, sim)))\n'
    GATED = 'log.Fatal(wire.ServeGated(filepath.Join(*runDir, svc.KeystoredSock), who.gate, handler(ks, sim)))\n'
    UNCHECKED = ("lets the group phone-pushd connect, but phone-keystored (programs/keystored) does not look at who is "
                 "calling (wire.ServeGated): each of them may call whatever root may")

    def callers(self, socket, source, units=None, name="phone-keystored.socket"):
        return yc.unchecked_callers({"phone-keystored.service": self.KEYSTORED} if units is None else units, {}, {name: socket},
                                    yc.go_packages(os.path.join(HERE, "..")), lambda d: source)

    def test_a_group_let_in_unchecked(self):
        self.assertEqual(self.callers(self.SOCKET, self.SERVE), [("phone-keystored.socket", self.UNCHECKED)])
        self.assertEqual(self.callers(self.SOCKET, self.GATED), [])
        # Root's alone, as before: nothing to check.
        self.assertEqual(self.callers(self.SOCKET.replace("SocketGroup=phone-pushd\nSocketMode=0660", "SocketMode=0600"),
                                      self.SERVE), [])

    def test_who_a_socket_lets_in(self):
        listen = "[Socket]\nListenStream=/run/phone/x.sock\n"
        for extra, who in (("SocketMode=0600\n", ""), ("SocketMode=0660\nSocketGroup=phone-pushd\n", "the group phone-pushd"),
                           ("SocketMode=0640\nSocketGroup=phone-pushd\n", ""),
                           ("", "the group root and everyone"), ("SocketMode=0600\nSocketMode=\n", "the group root and everyone"),
                           ("SocketMode=0600\nSocketUser=phone-pushd\n", "the user phone-pushd"),
                           ("SocketMode=0606\n", "everyone"), ("SocketMode=rw\n", "whoever SocketMode=rw (no octal mode) lets")):
            self.assertEqual(yc.socket_openers(listen + extra), who, extra)
        self.assertEqual(yc.socket_openers("[Socket]\nListenStream=@phone-x\nSocketMode=0600\n"),
                         "everyone (an abstract socket has no file mode)")
        self.assertEqual(yc.socket_openers("[Socket]\nListenStream=0.0.0.0:22\nAccept=yes\n"), "")

    def test_the_service_behind_it(self):
        # The program of another unit (Service=), of an instance (Accept=yes),
        # or one that is not kario's (C++, upstream's): all told.
        other = {"phone-x.service": "[Service]\nExecStart=-/usr/bin/phone-keystored --run-dir /run/phone\n"}
        self.assertEqual(self.callers(self.SOCKET + "Service=phone-x.service\n", self.SERVE, other),
                         [("phone-keystored.socket", self.UNCHECKED)])
        self.assertEqual(self.callers(self.SOCKET + "Service=phone-x.service\n", self.GATED, other), [])
        inst = {"phone-keystored@.service": self.KEYSTORED}
        self.assertEqual(self.callers(self.SOCKET + "Accept=yes\n", self.SERVE, inst), [("phone-keystored.socket", self.UNCHECKED)])
        # wt-svcusermediad (2026-12-15): an instance's program, started for
        # one connection, reads who opened it.
        self.assertEqual(self.callers(self.SOCKET + "Accept=yes\n", "peer, err := wire.PeerOfFile(conn)\n", inst), [])
        tel = {"phone-telephonyd.service": "[Service]\nExecStart=/usr/bin/phone-telephonyd --run-dir /run/phone\n"}
        self.assertEqual(self.callers(self.SOCKET, self.GATED, tel, "phone-telephonyd.socket"), [
            ("phone-telephonyd.socket", "lets the group phone-pushd connect, but phone-telephonyd.service runs "
                                        "phone-telephonyd, none of kario's Go programs, which answer by who is calling "
                                        "(wire.ServeGated): each of them may call whatever root may")])
        self.assertEqual(self.callers(self.SOCKET, self.GATED, {}, "phone-gone.socket")[0][1].split(", none")[0],
                         "lets the group phone-pushd connect, but phone-gone.service runs nothing the layer has")

    def test_kario_s_programs(self):
        packages = yc.go_packages(os.path.join(HERE, ".."))
        self.assertEqual({p: packages[p] for p in ("phone-keystored", "phone-pushd", "phone-shell", "phone-provision",
                                                   "phone-camerastart")},
                         {"phone-keystored": "programs/keystored", "phone-pushd": "programs/pushd",
                          "phone-shell": "programs/shellcmd", "phone-provision": "cmd/phone-provision",
                          "phone-camerastart": "programs/camerastart"})
        for d in ("keystored", "camerastart"):
            self.assertRegex(yc.go_source(os.path.join(HERE, "..", "programs", d)), yc.GATED_SERVE, d)

    # wt-radiorelay (2026-12-17): the HAL host's radio relay, in C, lets
    # telephonyd's user in by its socket's SocketUser=, and refuses every
    # other user by SO_PEERCRED itself (halhost/src/relay.c relay_accept).
    def test_a_program_in_c(self):
        relay = {"phone-hal-radio.service": "[Service]\nExecStart=/usr/bin/phone-hal-radio --device "
                                            "/run/phone/hal/binderfs/hal --peer phone-telephonyd\n"}
        socket = "[Socket]\nListenSequentialPacket=/run/phone/hal-radio.sock\nSocketUser=phone-telephonyd\nSocketMode=0600\n"

        def callers(source):
            return yc.unchecked_callers(relay, {}, {"phone-hal-radio.socket": socket}, yc.go_packages(os.path.join(HERE, "..")),
                                        lambda d: "", None if source is None else {"halhost/src/relay.c": source}.__getitem__)
        self.assertEqual(callers("if (getsockopt(fd, SOL_SOCKET, SO_PEERCRED, &cred, &len) < 0)\n"), [])
        self.assertEqual(callers("int fd = accept(listener, NULL, NULL);\n"), [
            ("phone-hal-radio.socket", "lets the user phone-telephonyd connect, but phone-hal-radio (halhost/src/relay.c) "
                                       "does not read who is calling (SO_PEERCRED): each of them may call whatever root may")])
        # Read nothing: none taken on its word.
        self.assertEqual(callers(None)[0][1].split(", none")[0],
                         "lets the user phone-telephonyd connect, but phone-hal-radio.service runs phone-hal-radio")
        with open(os.path.join(HERE, "..", "halhost", "src", "relay.c"), encoding="utf-8") as f:
            self.assertRegex(f.read(), yc.PEER_CRED)


class NarrowedUsers(unittest.TestCase):
    # wt-svcusernarrow (2026-12-15): of the services with users of their
    # own, phone-audiod and phone-displayd kept every capability in their
    # bounding sets, and they and phone-telephonyd had the kernel's tunables
    # and helpers (core_pattern, modprobe) writable by permissions alone.
    OLD_AUDIOD = ServiceUsers.OLD_AUDIOD + "User=phone-audiod\nSupplementaryGroups=audio phone-telephonyd\n"
    OLD_DISPLAYD = ServiceUsers.OLD_DISPLAYD + "User=phone-displayd\nSupplementaryGroups=video\nNoNewPrivileges=yes\n"
    OLD_TELEPHONYD = (ServiceUsers.OLD_TELEPHONYD + "User=phone-telephonyd\nAmbientCapabilities=CAP_KILL\n"
                      "CapabilityBoundingSet=CAP_KILL\n")
    NFCD = ("[Service]\nUser=phone-nfcd\nStateDirectory=phone/nfc\nReadWritePaths=-/var/lib/phone/sim-card\n"
            "CapabilityBoundingSet=\nReadOnlyPaths=/proc/sys /sys/kernel\nNoNewPrivileges=yes\n")
    SMSD = ServiceUsers.SMSD + "PrivateNetwork=yes\nPrivateDevices=yes\nCapabilityBoundingSet=\nProtectKernelTunables=yes\n"
    NARROW = "CapabilityBoundingSet=\nProtectKernelTunables=yes\n"
    SYSFS = "ReadOnlyPaths=/sys/kernel\n"
    BOUNDING = ("it keeps every capability in its bounding set (no CapabilityBoundingSet=), for a program it runs that "
                "has file capabilities or is setuid: CapabilityBoundingSet= with what AmbientCapabilities= gives it alone")
    TUNABLES = ("the kernel's tunables and helpers (core_pattern, modprobe), which run what is written there outside "
                "every sandbox, are writable for it by permissions alone (ProtectKernelTunables=yes)")
    SYS_KERNEL = ("/sys/kernel is writable for it by permissions alone: ProtectKernelTunables=yes makes /sys read-only "
                  "only in a network namespace of its own (PrivateNetwork=yes, for which systemd mounts sysfs anew), a "
                  "read-only root (ProtectSystem=strict) or not, and leaves it as it was otherwise "
                  "(ReadOnlyPaths=/sys/kernel)")

    def test_the_old_units(self):
        self.assertEqual(yc.unnarrowed_users({"phone-audiod.service": self.OLD_AUDIOD,
                                              "phone-displayd.service": self.OLD_DISPLAYD,
                                              "phone-telephonyd.service": self.OLD_TELEPHONYD,
                                              "phone-nfcd.service": self.NFCD, "phone-smsd.service": self.SMSD}, {}), [
            ("phone-audiod.service", self.BOUNDING), ("phone-audiod.service", self.TUNABLES),
            ("phone-displayd.service", self.BOUNDING), ("phone-displayd.service", self.TUNABLES),
            ("phone-telephonyd.service", self.TUNABLES)])

    def test_narrowed(self):
        self.assertEqual(yc.unnarrowed_users({"phone-audiod.service": self.OLD_AUDIOD + self.NARROW + self.SYSFS,
                                              "phone-displayd.service": self.OLD_DISPLAYD + "PrivateNetwork=yes\n" + self.NARROW,
                                              "phone-telephonyd.service": (self.OLD_TELEPHONYD + "ProtectKernelTunables=yes\n"
                                                                           + self.SYSFS)},
                                             {}), [])
        # A drop-in's after the unit's.
        self.assertEqual(yc.unnarrowed_users({"phone-audiod.service": self.OLD_AUDIOD},
                                             {"phone-audiod.service": ["[Service]\n" + self.NARROW + self.SYSFS]}), [])
        self.assertEqual(yc.unnarrowed_users({"phone-audiod.service": self.OLD_AUDIOD + self.NARROW + self.SYSFS},
                                             {"phone-audiod.service": ["[Service]\nProtectKernelTunables=no\n"]}),
                         [("phone-audiod.service", self.TUNABLES)])

    def test_sys_kernel(self):
        # wt-svcnarrowsys (2026-12-16): systemd 259 makes /sys read-only
        # under ProtectKernelTunables=yes only where it mounts sysfs anew,
        # for a network namespace of the service's own. phone-audiod,
        # phone-telephonyd, phone-mediad and phone-pushd (the last two under
        # a read-only root) had /sys/kernel writable by permissions alone
        # (QEMU's servicepaths-test: "/sys/kernel rw").
        units = layer_units()
        for u in ("phone-pushd.service", "phone-telephonyd.service"):
            old = units[u].replace(self.SYSFS, "")
            self.assertNotEqual(old, units[u], u)
            self.assertEqual(yc.unnarrowed_users({u: old}, {}), [(u, self.SYS_KERNEL)], u)
            self.assertEqual(yc.unnarrowed_users({u: old}, {u: ["[Service]\n" + self.SYSFS]}), [], u)
        # wt-unithardening (2026-12-16): phone-audiod and phone-mediad have a
        # network namespace of their own, and all of /sys read-only with it.
        for u in ("phone-audiod.service", "phone-mediad.service"):
            self.assertNotIn(self.SYSFS, units[u], u)
            self.assertEqual(yc.unnarrowed_users({u: units[u]}, {}), [], u)
            self.assertEqual(yc.unnarrowed_users({u: units[u].replace("PrivateNetwork=yes\n", "")}, {}),
                             [(u, self.SYS_KERNEL)], u)

        def pushd(extra, drop_in=None):
            unit = ServiceUsers.OLD_PUSHD + "User=phone-pushd\nProtectSystem=strict\n" + self.NARROW + extra
            return yc.unnarrowed_users({"phone-pushd.service": unit},
                                       {"phone-pushd.service": ["[Service]\n" + drop_in]} if drop_in else {})
        self.assertEqual(pushd(""), [("phone-pushd.service", self.SYS_KERNEL)])
        for extra in (self.SYSFS, "ReadOnlyPaths=-/sys/kernel/\n", "ReadOnlyPaths=/sys\n", "InaccessiblePaths=/sys/kernel\n",
                      "TemporaryFileSystem=/sys\n", "PrivateNetwork=yes\n", "PrivateNetwork=true\n"):
            self.assertEqual(pushd(extra), [], extra)
        for extra in ("ReadOnlyPaths=/sys/kernel/mm\n", "ReadOnlyPaths=/proc/sys\n", "ReadOnlyPaths=/sys/kernel\nReadOnlyPaths=\n",
                      "PrivateNetwork=yes\nPrivateNetwork=no\n", "ProtectSystem=full\n"):
            self.assertEqual(pushd(extra), [("phone-pushd.service", self.SYS_KERNEL)], extra)
        self.assertEqual(pushd("PrivateNetwork=yes\n", "PrivateNetwork=no\n"), [("phone-pushd.service", self.SYS_KERNEL)])
        self.assertEqual(pushd(self.SYSFS, "ReadOnlyPaths=\n"), [("phone-pushd.service", self.SYS_KERNEL)])
        self.assertEqual(pushd("", "PrivateNetwork=yes\n"), [])
        self.assertEqual(pushd(self.SYSFS, "ReadWritePaths=/sys/kernel/debug\n"), [
            ("phone-pushd.service", "/sys/kernel/debug is writable for it, the kernel's tunables and helpers with it "
                                    "(ReadWritePaths=, BindPaths=)")])

    def test_capability_sets(self):
        cs = yc.capability_set
        self.assertIsNone(cs("AmbientCapabilities=CAP_KILL\n", "CapabilityBoundingSet"))
        self.assertEqual(cs("CapabilityBoundingSet=\n", "CapabilityBoundingSet"), (False, frozenset()))
        self.assertEqual(cs("CapabilityBoundingSet=CAP_KILL CAP_NET_ADMIN\nCapabilityBoundingSet=~CAP_NET_ADMIN\n",
                            "CapabilityBoundingSet"), (False, {"CAP_KILL"}))
        self.assertEqual(cs("CapabilityBoundingSet=~CAP_SYS_ADMIN\nCapabilityBoundingSet=CAP_SYS_ADMIN\n",
                            "CapabilityBoundingSet"), (True, frozenset()))
        self.assertEqual(cs("CapabilityBoundingSet=CAP_KILL\nCapabilityBoundingSet=\nCapabilityBoundingSet=CAP_NET_ADMIN\n",
                            "CapabilityBoundingSet"), (False, {"CAP_NET_ADMIN"}))
        self.assertEqual(cs("CapabilityBoundingSet=\nCapabilityBoundingSet=~CAP_KILL\n", "CapabilityBoundingSet"),
                         (False, frozenset()))
        # An empty ambient set is its default, which a list replaces.
        self.assertEqual(cs("AmbientCapabilities=\nAmbientCapabilities=~CAP_KILL\n", "AmbientCapabilities"),
                         (True, {"CAP_KILL"}))
        tel = self.OLD_TELEPHONYD + "ProtectKernelTunables=yes\n" + self.SYSFS
        self.assertEqual(yc.unnarrowed_users({"phone-telephonyd.service": tel + "CapabilityBoundingSet=CAP_SYS_ADMIN\n"}, {}), [
            ("phone-telephonyd.service", "its bounding set (CAP_KILL CAP_SYS_ADMIN) is not what AmbientCapabilities= gives "
                                         "it (CAP_KILL): CapabilityBoundingSet= with those alone")])
        self.assertEqual(yc.unnarrowed_users({"phone-audiod.service": self.OLD_AUDIOD + "CapabilityBoundingSet=~CAP_SYS_ADMIN\n"
                                                                                       "ProtectKernelTunables=yes\n"
                                                                                       + self.SYSFS}, {}), [
            ("phone-audiod.service", "its bounding set (every capability but CAP_SYS_ADMIN) is not what "
                                     "AmbientCapabilities= gives it (none): CapabilityBoundingSet= with those alone")])
        # phone-nfcnetlink@'s instances hold CAP_NET_ADMIN for phone-nfcd's
        # kernel NFC commands, and their bounding set that alone; the 6T's
        # netlink drop-in gave it phone-nfcd itself until 2026-12-23.
        units = layer_units()
        helper, nfcd = units["phone-nfcnetlink@.service"], units["phone-nfcd.service"]
        self.assertEqual(yc.unnarrowed_users({"phone-nfcnetlink@.service": helper}, {}), [])
        for key in ("AmbientCapabilities", "CapabilityBoundingSet"):
            self.assertEqual(cs(helper, key), (False, {"CAP_NET_ADMIN"}), key)
            self.assertEqual(cs(nfcd + OLD_NFCD_NETLINK, key), (False, {"CAP_NET_ADMIN"}), key)
        self.assertEqual(yc.unnarrowed_users({"phone-nfcnetlink@.service": helper + "CapabilityBoundingSet=CAP_SYS_ADMIN\n"}, {}), [
            ("phone-nfcnetlink@.service", "its bounding set (CAP_NET_ADMIN CAP_SYS_ADMIN) is not what AmbientCapabilities= "
                                          "gives it (CAP_NET_ADMIN): CapabilityBoundingSet= with those alone")])
        self.assertEqual(yc.unnarrowed_users({"phone-nfcd.service": nfcd},
                                             {"phone-nfcd.service": ["[Service]\nAmbientCapabilities=CAP_NET_ADMIN\n"]}), [
            ("phone-nfcd.service", "its bounding set (none) is not what AmbientCapabilities= gives it (CAP_NET_ADMIN): "
                                   "CapabilityBoundingSet= with those alone")])

    def test_the_tunables(self):
        def kept(text):
            return yc.unnarrowed_users({"phone-nfcd.service": text}, {})
        self.assertEqual(kept(self.NFCD), [])
        self.assertEqual(kept(self.NFCD + "ReadOnlyPaths=\n"), [
            ("phone-nfcd.service", f"{t} is writable for it by permissions alone: TUNABLES_KEPT keeps "
                                   f"ProtectKernelTunables= off for it, {t} read-only all the same (ReadOnlyPaths={t})")
            for t in ("/proc/sys", "/sys/kernel")])
        self.assertEqual(kept(self.NFCD.replace("/proc/sys ", "/proc ")), [])
        self.assertEqual(kept(self.NFCD + "ProtectKernelTunables=yes\n"), [
            ("phone-nfcd.service", "ProtectKernelTunables=yes, but TUNABLES_KEPT says it keeps it off: take it out")])
        # What would make nfcd's wake-up write work under
        # ProtectKernelTunables=yes is no tunable.
        self.assertEqual(kept(self.NFCD + "ReadWritePaths=/sys/devices\n"), [])

        def smsd(extra):
            return yc.unnarrowed_users({"phone-smsd.service": self.SMSD + extra}, {})
        self.assertEqual(smsd(""), [])
        for extra, path in (("ReadWritePaths=/sys\n", "/sys"), ("ReadWritePaths=-/\n", "/"),
                            ("BindPaths=/srv/x:/proc/sys/kernel/core_pattern\n", "/proc/sys/kernel/core_pattern"),
                            ("ReadWritePaths=/sys/kernel/\n", "/sys/kernel")):
            self.assertEqual(smsd(extra), [("phone-smsd.service", f"{path} is writable for it, the kernel's tunables and "
                                                                  "helpers with it (ReadWritePaths=, BindPaths=)")], extra)
        for extra in ("ReadWritePaths=/sys/devices /proc/self\n", "ReadOnlyPaths=/sys\n", "ReadWritePaths=/system\n"):
            self.assertEqual(smsd(extra), [], extra)

    def test_what_it_leaves(self):
        # Root (ROOT_SERVICES' are service_users'), a dynamic user, and what
        # is no long-running service of OOM_SCORES.
        factory = "[Service]\nExecStart=/usr/bin/phone-factory-test --serve\n"
        self.assertEqual(yc.unnarrowed_users({"phone-factory.service": factory}, {}), [])
        self.assertEqual(yc.unnarrowed_users({"phone-audiod.service": self.OLD_AUDIOD + "User=root\n"}, {}), [])
        self.assertEqual(yc.unnarrowed_users({"phone-audiod.service": ServiceUsers.OLD_AUDIOD + "DynamicUser=yes\n"}, {}), [])
        self.assertEqual(yc.unnarrowed_users({"phone-wipe.service": self.OLD_AUDIOD}, {}), [])
        self.assertEqual(yc.unnarrowed_users({}, {"ModemManager.service": ["[Service]\nOOMScoreAdjust=-900\n"]}), [])
        self.assertEqual(yc.unnarrowed_users({"phone-nfcd.service": self.NFCD.replace("User=phone-nfcd\n", "")}, {}), [
            ("phone-nfcd.service", "it runs as root, but TUNABLES_KEPT names it: take it out")])
        saved = dict(yc.TUNABLES_KEPT)
        try:
            yc.TUNABLES_KEPT["phone-gone.service"] = "nothing"
            self.assertEqual(yc.unnarrowed_users({}, {}), [
                ("phone-gone.service", "TUNABLES_KEPT names it, but it is no long-running service of OOM_SCORES")])
        finally:
            yc.TUNABLES_KEPT.clear()
            yc.TUNABLES_KEPT.update(saved)

    def test_the_layer_s_units(self):
        units, drop_ins = layer_units(), layer_drop_ins()
        self.assertEqual(yc.unnarrowed_users(units, drop_ins), [])
        self.assertEqual(sorted(yc.TUNABLES_KEPT), ["phone-nfcd.service"])
        self.assertTrue(all(why.strip() for why in yc.TUNABLES_KEPT.values()))
        own = {}
        for u in sorted({n for names in yc.OOM_SCORES.values() for n in names} - set(yc.ROOT_SERVICES)):
            text = units[u] + "".join(drop_ins.get(u, []))
            own[u] = tuple(re.findall(rf"^{key}=(.*)$", text, re.M)
                           for key in ("ProtectKernelTunables", "PrivateDevices", "DevicePolicy", "DeviceAllow"))
        # The devices each opens, by number where PrivateDevices= would hide
        # them: phone-displayd the DRM cards it tries (programs/displayd
        # kmsCards, DRM's major 226), not the render nodes; phone-audiod
        # ALSA's major (116) and, to read, the jack's input node (13);
        # phone-mediad V4L2's major (81) and udmabuf, which it exports video
        # frames through (60-phone-mediad.rules); phone-keystored the TEE's
        # driver (/dev/tee0, OP-TEE's or QTEE's, of the tee major);
        # phone-telephonyd, phone-smsd, phone-imed and phone-pushd (sockets,
        # its files, a timerfd) none; the HAL host's services and the fake camera
        # provider their binderfs device, whose
        # major the kernel picks at boot (the region binderfs names binder;
        # binder-control, which the servicemanager's root step opens, is of
        # it too). phone-nfcd's unit is as kario-bsp's
        # tests/qcm6490-nfc-test.py holds it, its nodes' major the driver's
        # at its probe.
        hal = (["yes"], [], ["closed"], ["char-binder rw"])
        self.assertEqual(own, {
            "bluealsa.service": (["yes"], ["yes"], [], []),
            "phone-applet-testhost.service": (["yes"], ["yes"], [], []),
            "phone-audiod.service": (["yes"], [], ["closed"], ["char-116 rw", "char-13 r"]),
            "phone-displayd.service": (["yes"], [], ["closed"], [f"/dev/char/226:{n} rw" for n in range(8)]),
            "phone-hal-audio.service": hal,
            "phone-hal-bridge.service": hal,
            "phone-hal-fake-audio.service": hal,
            "phone-hal-fake-sensors.service": hal,
            "phone-hal-fake.service": hal,
            "phone-hal-fakeradio.service": hal,
            "phone-hal-radio.service": hal,
            "phone-hal-sensors.service": hal,
            "phone-hal-fakecamera.service": hal,
            "phone-hal-servicemanager.service": hal,
            "phone-imed.service": (["yes"], ["yes"], [], []),
            "phone-keystored.service": (["yes"], [], ["closed"], ["char-tee rw"]),
            "phone-mediad.service": (["yes"], [], ["closed"], ["char-81 rw", "/dev/udmabuf rw"]),
            "phone-nfcd.service": ([], [], [], []),
            "phone-nfcnetlink@.service": (["yes"], ["yes"], ["closed"], []),
            "phone-pushd.service": (["yes"], ["yes"], [], []),
            "phone-smsd.service": (["yes"], ["yes"], [], []),
            "phone-telephonyd.service": (["yes"], ["yes"], [], []),
        })
        # Those whose /sys systemd leaves as it was, /sys/kernel read-only
        # by path: yocto/qemu-servicepaths.sh holds the last two to
        # "/sys/devices rw".
        self.assertEqual(sorted(u for u in own if not yc.unit_network(units[u] + "".join(drop_ins.get(u, [])))[0]),
                         ["bluealsa.service", "phone-nfcnetlink@.service", "phone-pushd.service", "phone-telephonyd.service"])
        with open(os.path.join(HERE, "..", "programs", "displayd", "panel.go"), encoding="utf-8") as f:
            self.assertEqual(re.findall(r'"/dev/dri/card(\d+)"', re.search(r"(?m)^var kmsCards = .*$", f.read()).group(0)),
                             [str(n) for n in range(8)])
        self.assertRegex(units["phone-displayd.service"], r"(?m)^ExecStart=.* --panel auto$")


class ConfinedUsers(unittest.TestCase):
    # wt-unithardening (2026-12-16): of the services with users of their
    # own, phone-audiod and phone-telephonyd ran without NoNewPrivileges= (a
    # setuid-root program they ran had uid 0, which keystored takes for
    # root), none had RestrictNamespaces= or a system call filter, and
    # phone-audiod, phone-telephonyd, phone-mediad, phone-pushd,
    # phone-displayd and the HAL host's three opened sockets of every
    # family: what the checks read of each, as it was.
    OLD = {u: "[Service]\nUser=" + u.removesuffix(".service") + "\n" + extra for u, extra in {
        "phone-audiod.service": "",
        "phone-displayd.service": "PrivateNetwork=yes\nNoNewPrivileges=yes\n",
        "phone-hal-bridge.service": "NoNewPrivileges=yes\nPrivateNetwork=yes\n",
        "phone-hal-fake.service": "NoNewPrivileges=yes\nPrivateNetwork=yes\n",
        "phone-hal-servicemanager.service": "NoNewPrivileges=yes\nPrivateNetwork=yes\n",
        "phone-imed.service": "PrivateNetwork=yes\nNoNewPrivileges=yes\nSystemCallArchitectures=native\n"
                              "RestrictAddressFamilies=AF_UNIX\n",
        "phone-mediad.service": "NoNewPrivileges=yes\n",
        "phone-nfcd.service": "PrivateNetwork=yes\nRestrictAddressFamilies=AF_UNIX\nNoNewPrivileges=yes\n"
                              "SystemCallArchitectures=native\n",
        "phone-pushd.service": "NoNewPrivileges=yes\n",
        "phone-smsd.service": "PrivateNetwork=yes\nNoNewPrivileges=yes\nSystemCallArchitectures=native\n"
                              "RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK\n",
        "phone-telephonyd.service": "",
    }.items()}
    # Those with users of their own that came later, confined from their
    # first unit on (wt-radiorelay, 2026-12-17: the radio relay and the
    # fake radio HAL; wt-sensorhalqemu, 2026-12-17: the sensors HAL's
    # bridge and the fake sensors HAL; wt-camerahalqemu, 2026-12-17: the
    # fake camera provider; wt-audiohalqemu, 2026-12-17: the audio HAL's
    # bridge and the fake audio HAL; wt-svcuserkeystored, 2026-12-19: the
    # key service; wt-nfcapplethostqemu, 2026-12-20: the test applet host;
    # wt-btaudioout, 2026-12-23: bluez-alsa's daemon).
    LATER = ("bluealsa.service", "phone-applet-testhost.service", "phone-hal-audio.service", "phone-hal-fake-audio.service",
             "phone-hal-fake-sensors.service", "phone-hal-fakecamera.service", "phone-hal-fakeradio.service",
             "phone-hal-radio.service", "phone-hal-sensors.service", "phone-keystored.service", "phone-nfcnetlink@.service")
    CONFINED = "NoNewPrivileges=yes\nRestrictNamespaces=yes\nSystemCallArchitectures=native\n"
    NNP = ("a setuid-root program it runs has uid 0, which keystored and the other services take for root, and root's "
           "files with it; a program with file capabilities has those its bounding set keeps (NoNewPrivileges=yes)")
    ARCHS = ("its system calls may be those of every architecture the kernel takes (32-bit ARM's on the phones' arm64), "
             "the kernel's compatibility code the least used (SystemCallArchitectures=native)")
    FAMILIES = ("its sockets may be of every address family (no RestrictAddressFamilies= allow list), the kernel's least "
                "used protocols among them: RestrictAddressFamilies=AF_UNIX, with what NETWORK_USERS gives it")

    @staticmethod
    def namespaces(types="cgroup ipc mnt net pid time user uts"):
        return (f"it may make or join namespaces ({types}): in a user namespace of its own it holds every capability, "
                "and reaches the kernel code that asks for one there, root's alone outside (RestrictNamespaces=yes)")

    @staticmethod
    def no_filter(beyond=""):
        return ("every system call is open to it, the kernel's least used among them (no SystemCallFilter= allow "
                f"list): SystemCallFilter=@system-service{beyond}, with what SYSCALLS_BEYOND gives it")

    def test_the_old_units(self):
        want = []
        for u in sorted(self.OLD):
            if u in ("phone-audiod.service", "phone-telephonyd.service"):
                want.append((u, self.NNP))
            want.append((u, self.namespaces()))
            if u not in ("phone-imed.service", "phone-nfcd.service", "phone-smsd.service"):
                want.append((u, self.ARCHS))
            want.append((u, self.no_filter(" @sandbox" if u in ("phone-audiod.service", "phone-mediad.service") else "")))
        self.assertEqual(yc.unconfined_users(self.OLD, {}), want)
        self.assertEqual(yc.unrestricted_families(self.OLD, {}), [(u, self.FAMILIES) for u in (
            "phone-audiod.service", "phone-displayd.service", "phone-hal-bridge.service", "phone-hal-fake.service",
            "phone-hal-servicemanager.service", "phone-mediad.service", "phone-pushd.service", "phone-telephonyd.service")])

    def test_namespaces(self):
        na, every = yc.namespaces_allowed, yc.NAMESPACES
        self.assertEqual(na(""), every)
        for v, want in (("yes", set()), ("true", set()), ("no", every), ("net ipc", {"ipc", "net"}),
                        ("~user", every - {"user"}), ("yes\nRestrictNamespaces=net", {"net"}),
                        ("net\nRestrictNamespaces=~net ipc", set()), ("~user\nRestrictNamespaces=user", every),
                        ("yes\nRestrictNamespaces=", every), ("yes\nRestrictNamespaces=\nRestrictNamespaces=~user", every - {"user"}),
                        # One naming a type systemd does not know is ignored, all of it.
                        ("yes\nRestrictNamespaces=net bogus", set())):
            self.assertEqual(na(f"RestrictNamespaces={v}\n"), want, v)

        def audiod(drop_in):
            unit = self.OLD["phone-audiod.service"] + self.CONFINED + "SystemCallFilter=@system-service @sandbox\n"
            return yc.unconfined_users({"phone-audiod.service": unit}, {"phone-audiod.service": ["[Service]\n" + drop_in]})
        self.assertEqual(audiod(""), [])
        self.assertEqual(audiod("RestrictNamespaces=user\n"), [("phone-audiod.service", self.namespaces("user"))])
        self.assertEqual(audiod("RestrictNamespaces=\n"), [("phone-audiod.service", self.namespaces())])
        self.assertEqual(audiod("NoNewPrivileges=no\n"), [("phone-audiod.service", self.NNP)])

    def test_system_calls(self):
        sf = yc.syscall_filter
        self.assertIsNone(sf(""))
        self.assertIsNone(sf("SystemCallFilter=@system-service\nSystemCallFilter=\n"))
        for text, want in (("@system-service", (True, {"@system-service"})), ("~@mount", (False, {"@mount"})),
                           ("@system-service\nSystemCallFilter=~@resources @privileged", (True, {"@system-service"})),
                           ("@system-service\nSystemCallFilter=@sandbox:EPERM", (True, {"@system-service", "@sandbox"})),
                           ("~@mount\nSystemCallFilter=\nSystemCallFilter=@system-service", (True, {"@system-service"})),
                           ("~@mount\nSystemCallFilter=@mount", (False, {"@mount"}))):
            self.assertEqual(sf(f"SystemCallFilter={text}\n"), want, text)

        def displayd(extra, drop_in=None):
            unit = self.OLD["phone-displayd.service"] + self.CONFINED + extra
            return yc.unconfined_users({"phone-displayd.service": unit},
                                       {"phone-displayd.service": ["[Service]\n" + drop_in]} if drop_in else {})
        service = "SystemCallFilter=@system-service\n"
        self.assertEqual(displayd(service), [])
        self.assertEqual(displayd(service, "SystemCallFilter=~@resources\n"), [])
        for extra, drop_in in (("", None), ("SystemCallFilter=~@mount @module\n", None), (service, "SystemCallFilter=\n")):
            self.assertEqual(displayd(extra, drop_in), [("phone-displayd.service", self.no_filter())], (extra, drop_in))
        self.assertEqual(displayd("SystemCallFilter=@system-service @sandbox\n"), [
            ("phone-displayd.service", "its system call filter names @sandbox besides @system-service, which "
                                       "SYSCALLS_BEYOND does not give it")])
        self.assertEqual(displayd(service, "SystemCallFilter=mount ptrace\n"), [
            ("phone-displayd.service", "its system call filter names mount ptrace besides @system-service, which "
                                       "SYSCALLS_BEYOND does not give it")])
        self.assertEqual(displayd(service + "SystemCallArchitectures=arm\n"), [
            ("phone-displayd.service", "its system calls may be those of arm native, the kernel's compatibility code the "
                                       "least used (SystemCallArchitectures=native)")])
        self.assertEqual(displayd(service, "SystemCallArchitectures=\n"), [("phone-displayd.service", self.ARCHS)])
        # phone-sandbox, which phone-audiod's and phone-mediad's decoders run
        # under, fails where seccomp(2) is refused, and goes on without
        # Landlock where landlock_create_ruleset is.
        audiod = self.OLD["phone-audiod.service"] + self.CONFINED
        self.assertEqual(yc.unconfined_users({"phone-audiod.service": audiod + service}, {}), [
            ("phone-audiod.service", "SYSCALLS_BEYOND gives it @sandbox, which its system call filter does not name: "
                                     "take it out")])
        self.assertEqual(yc.unconfined_users({"phone-audiod.service": audiod + "SystemCallFilter=@system-service @sandbox\n"},
                                             {}), [])
        self.assertEqual(yc.unconfined_users({"phone-audiod.service": "[Service]\n" + self.CONFINED}, {}), [
            ("phone-audiod.service", "it runs as root, but SYSCALLS_BEYOND names it: take it out")])
        saved = dict(yc.SYSCALLS_BEYOND)
        try:
            yc.SYSCALLS_BEYOND["phone-gone.service"] = ("@sandbox", "nothing")
            self.assertEqual(yc.unconfined_users({}, {}), [
                ("phone-gone.service", "SYSCALLS_BEYOND names it, but it is no long-running service of OOM_SCORES")])
        finally:
            yc.SYSCALLS_BEYOND.clear()
            yc.SYSCALLS_BEYOND.update(saved)

    def test_what_it_leaves(self):
        # Root's services (service_users holds them to ROOT_SERVICES), and
        # what is no long-running service of OOM_SCORES: unconfined_users';
        # unrestricted_families takes every service of a user of its own.
        factory = "[Service]\nExecStart=/usr/bin/phone-factory-test --serve\n"
        for check in (yc.unconfined_users, yc.unrestricted_families):
            self.assertEqual(check({"phone-factory.service": factory}, {}), [], check)
            self.assertEqual(check({"phone-displayd.service": self.OLD["phone-displayd.service"] + "User=root\n"}, {}), [],
                             check)
            self.assertEqual(check({}, {"ModemManager.service": ["[Service]\nOOMScoreAdjust=-900\n"]}), [], check)
        self.assertEqual(yc.unconfined_users({"phone-selftest.service": self.OLD["phone-audiod.service"]}, {}), [])
        self.assertEqual(yc.unrestricted_families({"phone-selftest.service": self.OLD["phone-audiod.service"]}, {}),
                         [("phone-selftest.service", self.FAMILIES)])

    def test_families(self):
        def families(u, extra, drop_in=None):
            return yc.unrestricted_families({u: self.OLD[u] + extra}, {u: ["[Service]\n" + drop_in]} if drop_in else {})
        audiod = "phone-audiod.service"
        for extra in ("RestrictAddressFamilies=AF_UNIX\n", "RestrictAddressFamilies=none\n",
                      "RestrictAddressFamilies=AF_UNIX AF_INET\nRestrictAddressFamilies=~AF_INET\n"):
            self.assertEqual(families(audiod, extra), [], extra)
        self.assertEqual(families(audiod, "RestrictAddressFamilies=~AF_INET AF_INET6\n"), [
            (audiod, self.FAMILIES.replace("every address family", "every address family but AF_INET AF_INET6"))])
        self.assertEqual(families(audiod, "RestrictAddressFamilies=AF_UNIX\n", "RestrictAddressFamilies=\n"),
                         [(audiod, self.FAMILIES)])
        self.assertEqual(families(audiod, "RestrictAddressFamilies=AF_UNIX AF_NETLINK\n"), [
            (audiod, "its sockets may be of AF_NETLINK besides AF_UNIX, which NETWORK_USERS does not give it")])
        self.assertEqual(families(audiod, "RestrictAddressFamilies=AF_UNIX\n", "RestrictAddressFamilies=AF_INET\n"), [
            (audiod, "its sockets may be of AF_INET besides AF_UNIX, which NETWORK_USERS does not give it")])
        pushd = "phone-pushd.service"
        self.assertEqual(families(pushd, "RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6\n"), [])
        self.assertEqual(families(pushd, ""), [(pushd, self.FAMILIES)])
        self.assertEqual(families(pushd, "RestrictAddressFamilies=AF_UNIX\n"), [
            (pushd, "its sockets are AF_UNIX alone, but NETWORK_USERS gives it more: take it out")])
        self.assertEqual(yc.unrestricted_families({pushd: "[Service]\nRestrictAddressFamilies=AF_UNIX AF_INET\n"}, {}), [
            (pushd, "it runs as root, but NETWORK_USERS names it: take it out")])

    def test_net_admin_drop_ins(self):
        # The 6T's netlink drop-in (phone-sku) gave phone-nfcd CAP_NET_ADMIN
        # in the host's network namespace with every device its user may
        # open (the shared unit sets no DevicePolicy=).
        netlink = OLD_NFCD_NETLINK
        old = netlink.replace("DevicePolicy=closed\n", "")
        self.assertNotEqual(old, netlink)
        why = ("it gives CAP_NET_ADMIN with no DevicePolicy=: every device node its user may open is open to it, "
               "/dev/net/tun (0666) for interfaces that take the phone's traffic: DevicePolicy=closed, and DeviceAllow= "
               "for the nodes it opens")
        self.assertEqual(yc.open_devices(old), why)
        self.assertIsNone(yc.open_devices(netlink))
        self.assertIsNone(yc.open_devices(old + "DevicePolicy=strict\n"))
        self.assertEqual(yc.open_devices(netlink + "DevicePolicy=auto\n"), why.replace("no DevicePolicy=", "DevicePolicy=auto"))
        for text in ("", "[Service]\nCapabilityBoundingSet=CAP_NET_ADMIN\n", "[Service]\nAmbientCapabilities=CAP_KILL\n",
                     "[Service]\nAmbientCapabilities=CAP_NET_ADMIN CAP_KILL\nAmbientCapabilities=~CAP_NET_ADMIN\n",
                     "[Service]\nAmbientCapabilities=CAP_NET_ADMIN\nAmbientCapabilities=\n"):
            self.assertIsNone(yc.open_devices(text), text)
        for text in ("[Service]\nAmbientCapabilities=CAP_NET_ADMIN\n", "[Service]\nAmbientCapabilities=~CAP_KILL\n"):
            self.assertEqual(yc.open_devices(text), why, text)
        # yocto-check reads the layer's units too: phone-nfcnetlink@'s is the
        # one that gives CAP_NET_ADMIN (for phone-nfcd, on the 6T), with the
        # devices closed.
        units = layer_units()
        self.assertEqual(sorted(u for u, t in units.items() if yc.open_devices(re.sub(r"(?m)^DevicePolicy=.*\n", "", t))),
                         ["phone-nfcnetlink@.service"])
        self.assertEqual({u: yc.open_devices(t) for u, t in units.items() if yc.open_devices(t)}, {})
        self.assertEqual([yc.open_devices(t) for t in layer_drop_ins_texts()], [None] * len(layer_drop_ins_texts()))

    def test_the_layer_s_units(self):
        units, drop_ins = layer_units(), layer_drop_ins()
        self.assertEqual(yc.unconfined_users(units, drop_ins), [])
        self.assertEqual(yc.unrestricted_families(units, drop_ins), [])
        self.assertTrue(all(why.strip() for why in yc.NETWORK_USERS.values()))
        self.assertTrue(all(why.strip() for _, why in yc.SYSCALLS_BEYOND.values()))
        own = {}
        for u in sorted([*self.OLD, *self.LATER]):
            text = units[u] + "".join(drop_ins.get(u, []))
            private, _, families = yc.unit_network(text)
            own[u] = (private, " ".join(sorted(families)), " ".join(sorted(yc.syscall_filter(text)[1])),
                      yc.setting(text, "SystemCallErrorNumber"))
        # What each opens sockets for: phone-pushd the push gateway (TLS on
        # TCP, its name resolved); phone-smsd MMS; phone-telephonyd the
        # modem, over QRTR by the boards' glue programs, and ModemManager's
        # qmi-proxy, abstract (so in the host's network namespace);
        # phone-nfcnetlink@'s the kernel's NFC subsystem for phone-nfcd, in
        # the host's network namespace; the rest nothing but AF_UNIX, in a
        # network namespace of their own. phone-sandbox (phone-audiod's,
        # phone-mediad's decoders) and phone-nfcnetlink's own filter need
        # @sandbox, named though systemd 259's @system-service has it (255's
        # had not). A call refused fails with EPERM, as upstream's units
        # have it, rather than killing the service.
        unix, service, sandbox = "AF_UNIX", "@system-service", "@sandbox @system-service"
        self.assertEqual(own, {
            "bluealsa.service": (False, "AF_BLUETOOTH AF_UNIX", service, "EPERM"),
            "phone-applet-testhost.service": (True, unix, service, "EPERM"),
            "phone-audiod.service": (True, unix, sandbox, "EPERM"),
            "phone-displayd.service": (True, unix, service, "EPERM"),
            "phone-hal-audio.service": (True, unix, service, "EPERM"),
            "phone-hal-bridge.service": (True, unix, service, "EPERM"),
            "phone-hal-fake-audio.service": (True, unix, service, "EPERM"),
            "phone-hal-fake-sensors.service": (True, unix, service, "EPERM"),
            "phone-hal-fake.service": (True, unix, service, "EPERM"),
            "phone-hal-fakeradio.service": (True, unix, service, "EPERM"),
            "phone-hal-radio.service": (True, unix, service, "EPERM"),
            "phone-hal-sensors.service": (True, unix, service, "EPERM"),
            "phone-hal-fakecamera.service": (True, unix, service, "EPERM"),
            "phone-hal-servicemanager.service": (True, unix, service, "EPERM"),
            "phone-imed.service": (True, unix, service, "EPERM"),
            "phone-keystored.service": (True, unix, service, "EPERM"),
            "phone-mediad.service": (True, unix, sandbox, "EPERM"),
            "phone-nfcd.service": (True, unix, service, "EPERM"),
            "phone-nfcnetlink@.service": (False, "AF_NETLINK AF_NFC", sandbox, "EPERM"),
            "phone-pushd.service": (False, "AF_INET AF_INET6 AF_UNIX", service, "EPERM"),
            "phone-smsd.service": (True, "AF_INET AF_INET6 AF_NETLINK AF_UNIX", service, "EPERM"),
            "phone-telephonyd.service": (False, "AF_QIPCRTR AF_UNIX", service, "EPERM"),
        })
        self.assertEqual(sorted(u for u in units if yc.setting(units[u], "User") not in ("", "root", "0")),
                         sorted([*self.OLD, *self.LATER]))
        self.assertEqual(sorted(yc.NETWORK_USERS),
                         ["bluealsa.service", "phone-nfcnetlink@.service", "phone-pushd.service", "phone-smsd.service",
                          "phone-telephonyd.service"])
        self.assertEqual(sorted(yc.SYSCALLS_BEYOND), ["phone-audiod.service", "phone-mediad.service", "phone-nfcnetlink@.service"])


class ConfinedStarters(unittest.TestCase):
    # wt-camerahardening (2026-12-16): phone-camerad@'s instances, root with
    # CAP_SYS_ADMIN, made any architecture's system calls, any namespace
    # and sockets of every family, and so could the helper they start
    # through phone-sandbox but for its own filter: what the check reads
    # of the unit, as it was.
    CAMERAD = "phone-camerad@.service"
    OLD = ("[Service]\nExecStart=/usr/lib/phone/bin/phone-camerastart\n"
           "CapabilityBoundingSet=CAP_KILL CAP_SYS_ADMIN CAP_SETUID CAP_SETGID\nNoNewPrivileges=yes\nProtectSystem=strict\n"
           "ProtectHome=yes\nInaccessiblePaths=/var/lib/phone/keystore /var/lib/phone/factory\n")
    NEW = OLD + "SystemCallArchitectures=native\nRestrictNamespaces=mnt pid ipc uts net\nRestrictAddressFamilies=AF_UNIX\n"
    # camerad.Config's, as root.
    SOURCE = ("\t\t\tattr.Cloneflags = syscall.CLONE_NEWNS | syscall.CLONE_NEWPID | syscall.CLONE_NEWIPC | "
              "syscall.CLONE_NEWUTS | syscall.CLONE_NEWNET\n")
    ARCHS = ("its system calls may be those of every architecture the kernel takes (32-bit ARM's on the phones' arm64), "
             "root's with CAP_SYS_ADMIN into the kernel's compatibility code, the least used "
             "(SystemCallArchitectures=native)")
    MADE = "RestrictNamespaces=ipc mnt net pid uts, as camerad's Cloneflags make them"
    FAMILIES = ("its sockets, and its helper's, may be of every address family (no RestrictAddressFamilies= allow list), "
                "the kernel's least used protocols among them: RestrictAddressFamilies=AF_UNIX, as SANDBOX_STARTERS "
                "gives it")

    def starters(self, unit, drop_in=None, source=None):
        return yc.unconfined_starters({self.CAMERAD: unit}, {self.CAMERAD: ["[Service]\n" + drop_in]} if drop_in else {},
                                      lambda d: {"camerad": self.SOURCE if source is None else source}[d])

    def beyond(self, types, made=None):
        return (self.CAMERAD, f"it may make or join namespaces phone-sandbox makes its helper none of ({types}): kernel "
                              "code neither needs" + ("; in a user namespace a process holds every capability"
                                                      if "user" in types.split() else "") + f" ({made or self.MADE})")

    def short(self, types, made=None):
        return (self.CAMERAD, f"it may not make namespaces phone-sandbox makes its helper ({types}): the helper's start "
                              f"fails with EPERM ({made or self.MADE})")

    def test_the_old_unit(self):
        self.assertEqual(self.starters(self.OLD), [(self.CAMERAD, self.ARCHS), self.beyond("cgroup time user"),
                                                   (self.CAMERAD, self.FAMILIES)])
        self.assertEqual(self.starters(self.NEW), [])

    def test_clone_namespaces(self):
        cn = yc.clone_namespaces
        self.assertEqual(cn(self.SOURCE), {"ipc", "mnt", "net", "pid", "uts"})
        self.assertEqual(cn(""), set())
        self.assertEqual(cn("\tcmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: unix.CLONE_NEWUSER | unix.CLONE_NEWNET,\n"
                            "\t\tPdeathsig: syscall.SIGKILL}\n"), {"net", "user"})
        self.assertEqual(cn(self.SOURCE + "\tother.Cloneflags = syscall.CLONE_NEWCGROUP\n"),
                         {"cgroup", "ipc", "mnt", "net", "pid", "uts"})
        self.assertEqual(cn("\tattr.Cloneflags = syscall.CLONE_NEWNS\n\t// CLONE_NEWNET would do too\n"), {"mnt"})

    def test_namespaces(self):
        # Merged as systemd merges RestrictNamespaces= (namespaces_allowed).
        self.assertEqual(self.starters(self.NEW, "RestrictNamespaces=user\n"), [self.beyond("user")])
        self.assertEqual(self.starters(self.NEW, "RestrictNamespaces=\n"), [self.beyond("cgroup time user")])
        self.assertEqual(self.starters(self.NEW.replace("=mnt pid ipc uts net", "=~user")), [self.beyond("cgroup time")])
        self.assertEqual(self.starters(self.NEW, "RestrictNamespaces=~net\n"), [self.short("net")])
        self.assertEqual(self.starters(self.NEW.replace("=mnt pid ipc uts net", "=yes")), [self.short("ipc mnt net pid uts")])
        self.assertEqual(self.starters(self.NEW.replace("=mnt pid ipc uts net", "=net uts ipc pid mnt")), [])
        # What the unit lets it make is what the code makes for the helper.
        more = self.SOURCE.replace("CLONE_NEWNET", "CLONE_NEWNET | syscall.CLONE_NEWCGROUP")
        self.assertEqual(self.starters(self.NEW, source=more), [
            self.short("cgroup", "RestrictNamespaces=cgroup ipc mnt net pid uts, as camerad's Cloneflags make them")])
        fewer = self.SOURCE.replace(" | syscall.CLONE_NEWNET", "")
        self.assertEqual(self.starters(self.NEW, source=fewer), [
            self.beyond("net", "RestrictNamespaces=ipc mnt pid uts, as camerad's Cloneflags make them")])
        none = (self.CAMERAD, "camerad, where SANDBOX_STARTERS says its helper's namespaces are made, makes none (no "
                              "Cloneflags, or no such package): name the package that makes them")
        self.assertEqual(self.starters(self.NEW, source=""), [none])
        self.assertEqual(yc.unconfined_starters({self.CAMERAD: self.NEW}, {},
                                                lambda d: yc.go_source(os.path.join(HERE, "no-such-directory", d))), [none])

    def test_archs(self):
        self.assertEqual(self.starters(self.NEW, "SystemCallArchitectures=\n"), [(self.CAMERAD, self.ARCHS)])
        self.assertEqual(self.starters(self.NEW.replace("SystemCallArchitectures=native\n", "")), [(self.CAMERAD, self.ARCHS)])
        self.assertEqual(self.starters(self.NEW, "SystemCallArchitectures=arm\n"), [
            (self.CAMERAD, self.ARCHS.replace("every architecture the kernel takes (32-bit ARM's on the phones' arm64)",
                                              "arm native"))])

    def test_families(self):
        self.assertEqual(self.starters(self.NEW, "RestrictAddressFamilies=AF_INET\nRestrictAddressFamilies=~AF_INET\n"), [])
        self.assertEqual(self.starters(self.NEW, "RestrictAddressFamilies=\n"), [(self.CAMERAD, self.FAMILIES)])
        self.assertEqual(self.starters(self.NEW.replace("=AF_UNIX", "=~AF_INET AF_INET6")), [
            (self.CAMERAD, self.FAMILIES.replace("every address family", "every address family but AF_INET AF_INET6"))])
        self.assertEqual(self.starters(self.NEW, "RestrictAddressFamilies=AF_NETLINK\n"), [
            (self.CAMERAD, "its sockets, and its helper's, may be of AF_NETLINK besides AF_UNIX, which SANDBOX_STARTERS "
                           "does not give it")])
        self.assertEqual(self.starters(self.NEW.replace("=AF_UNIX", "=none")), [
            (self.CAMERAD, "SANDBOX_STARTERS gives it AF_UNIX, which its RestrictAddressFamilies= leaves out: take it "
                           "out of one, or put it in the other")])

    def test_what_it_leaves(self):
        # A user of its own is unconfined_users'; root's others (the
        # decoders' instances) are not named; a unit the layer lacks,
        # main says so.
        self.assertEqual(self.starters(self.NEW + "User=phone-camerad\n"), [
            (self.CAMERAD, "it runs as a user of its own, which unconfined_users holds to RestrictNamespaces=yes, but "
                           "SANDBOX_STARTERS names it: take it out")])
        self.assertEqual(yc.unconfined_starters({"phone-decoders@.service": self.OLD}, {}, lambda d: self.SOURCE), [])
        self.assertEqual(yc.unconfined_starters({}, {}, lambda d: self.SOURCE), [])
        saved = dict(yc.SANDBOX_STARTERS)
        try:
            yc.SANDBOX_STARTERS["phone-gone@.service"] = ("camerad", "AF_UNIX", "nothing")
            self.assertEqual(yc.unconfined_starters({}, {}, lambda d: self.SOURCE), [
                ("phone-gone@.service", "SANDBOX_STARTERS names it, but it is no long-running service of OOM_SCORES")])
        finally:
            yc.SANDBOX_STARTERS.clear()
            yc.SANDBOX_STARTERS.update(saved)

    def test_the_layer_s_units(self):
        units, drop_ins = layer_units(), layer_drop_ins()

        def source(d):
            return yc.go_source(os.path.join(HERE, "..", d))
        self.assertEqual(yc.unconfined_starters(units, drop_ins, source), [])
        self.assertEqual(sorted(yc.SANDBOX_STARTERS), [self.CAMERAD])
        self.assertTrue(all(why.strip() for _, _, why in yc.SANDBOX_STARTERS.values()))
        # The namespaces phone-sandbox runs the helper in (camerad.Config,
        # as root): no user namespace.
        self.assertEqual(yc.clone_namespaces(source("camerad")), {"ipc", "mnt", "net", "pid", "uts"})
        inst = units[self.CAMERAD] + "".join(drop_ins.get(self.CAMERAD, []))
        self.assertEqual((yc.syscall_archs(inst), yc.namespaces_allowed(inst), yc.unit_network(inst)),
                         ({"native"}, {"ipc", "mnt", "net", "pid", "uts"}, (False, True, {"AF_UNIX"})))
        # No system call filter: it would hold the helper too, libcamera and
        # Mesa on the 6T, whose calls are still to be found there.
        self.assertIsNone(yc.syscall_filter(inst))


def layer_drop_ins_texts():
    return [t for texts in layer_drop_ins().values() for t in texts]


class TelephonydPaths(unittest.TestCase):
    # wt-svcusertelephonyd (2026-12-15): telephonyd, root, made its socket and
    # wrote the emergency numbers ModemManager reads in /run/phone, which is
    # root's: as a user of its own it could do neither there.
    TEL = ("[Service]\nExecStart=/usr/bin/phone-telephonyd --run-dir /run/phone --state-dir /var/lib/phone "
           "--socket /run/phone/telephony/telephonyd.sock --emergency-file /run/phone/telephony/emergency-numbers\n"
           "User=phone-telephonyd\nRuntimeDirectory=phone/telephony\nRuntimeDirectoryPreserve=yes\n")
    MM = {"ModemManager.service": ["[Service]\nEnvironment=MM_EMERGENCY_NUMBERS_FILE=/run/phone/telephony/emergency-numbers\n"]}
    LINK = "L /run/phone/telephonyd.sock - - - - telephony/telephonyd.sock\n"

    def paths(self, tel, mm=None, tmpfiles=None, drop_ins=()):
        mm = self.MM if mm is None else mm
        return yc.telephonyd_paths({"phone-telephonyd.service": tel}, dict(mm, **{"phone-telephonyd.service": list(drop_ins)}),
                                   [self.LINK] if tmpfiles is None else tmpfiles)

    def test_the_old_unit(self):
        old_mm = {"ModemManager.service": ["[Service]\nEnvironment=MM_EMERGENCY_NUMBERS_FILE=/run/phone/emergency-numbers\n"]}
        self.assertEqual(self.paths(ServiceUsers.OLD_TELEPHONYD, old_mm, []), [
            f"ExecStart= has no {flag}: telephonyd puts it in --run-dir (/run/phone), which is root's, and "
            "phone-telephonyd is not" for flag in ("--socket", "--emergency-file")])
        self.assertEqual(yc.telephonyd_paths({}, old_mm, []), [])

    def test_its_runtime_directory(self):
        self.assertEqual(self.paths(self.TEL), [])
        self.assertEqual(self.paths(self.TEL.replace("--socket /run/phone/telephony/", "--socket /run/phone/")), [
            "--socket /run/phone/telephonyd.sock is not in its RuntimeDirectory= (/run/phone/telephony): /run/phone is "
            "root's, and phone-telephonyd is not"])
        gone = ("its runtime directory goes as it stops (RuntimeDirectoryPreserve=yes): while it restarts ModemManager "
                "has no emergency numbers of the country, and refuses an emergency call off the network to a number "
                "only they list")
        self.assertEqual(self.paths(self.TEL.replace("RuntimeDirectoryPreserve=yes\n", "")), [gone])
        self.assertEqual(self.paths(self.TEL, drop_ins=["[Service]\nRuntimeDirectoryPreserve=no\n"]), [gone])
        self.assertEqual(self.paths(self.TEL + "RuntimeDirectoryMode=0750\n"), [
            "RuntimeDirectoryMode=0750: ModemManager (root without CAP_DAC_OVERRIDE) cannot reach the emergency numbers "
            "in it"])
        self.assertEqual(self.paths(self.TEL + "RuntimeDirectoryMode=0711\nUMask=0077\n"), [
            "UMask=0077: the emergency numbers' file is not readable by ModemManager (root without CAP_DAC_OVERRIDE)"])

    def test_modemmanager_reads_the_numbers_it_writes(self):
        self.assertEqual(self.paths(self.TEL, {}), [
            "ModemManager reads the emergency numbers from nowhere (MM_EMERGENCY_NUMBERS_FILE), telephonyd writes them "
            "to /run/phone/telephony/emergency-numbers: off the network it refuses the country's numbers (patch 0017)"])
        old = {"ModemManager.service": ["[Service]\nEnvironment=MM_EMERGENCY_NUMBERS_FILE=/run/phone/emergency-numbers\n"]}
        self.assertEqual(self.paths(self.TEL, old), [
            "ModemManager reads the emergency numbers from /run/phone/emergency-numbers (MM_EMERGENCY_NUMBERS_FILE), "
            "telephonyd writes them to /run/phone/telephony/emergency-numbers: off the network it refuses the "
            "country's numbers (patch 0017)"])
        # The last assignment counts.
        self.assertEqual(self.paths(self.TEL, {"ModemManager.service": old["ModemManager.service"] + self.MM["ModemManager.service"]}), [])

    def test_its_clients_dial_it_by_its_old_name(self):
        lost = ("no tmpfiles.d L line links /run/phone/telephonyd.sock, which its clients dial, to "
                "/run/phone/telephony/telephonyd.sock")
        self.assertEqual(self.paths(self.TEL, tmpfiles=[]), [lost])
        self.assertEqual(self.paths(self.TEL, tmpfiles=["L /run/phone/telephonyd.sock - - - - audiod/audiod.sock\n"]), [lost])
        self.assertEqual(self.paths(self.TEL, tmpfiles=["d /run/phone 0755 root root -\n",
                                                        "L+ /run/phone/telephonyd.sock - - - - /run/phone/telephony/telephonyd.sock\n"]), [])


class ModemManagerPolicy(unittest.TestCase):
    # wt-svcusertelephonyd (2026-12-15), wt-evalsecurity's gap 8: ModemManager,
    # built without polkit, came with its policy for that, which let anyone
    # on the system bus control it: an app's process could place calls, send
    # messages and read the SIM, bypassing telephonyd and the Shell.
    def test_root_and_telephonyd_alone(self):
        import xml.etree.ElementTree as ET
        conf = os.path.join(LAYER, "recipes-phone", "phone-telephonyd", "files", "org.freedesktop.ModemManager1.conf")
        rules = [(dict(p.attrib), r.tag, dict(r.attrib)) for p in ET.parse(conf).getroot().iter("policy") for r in p]
        self.assertEqual(rules, [
            ({"user": "root"}, "allow", {"own": "org.freedesktop.ModemManager1"}),
            ({"user": "root"}, "allow", {"send_destination": "org.freedesktop.ModemManager1"}),
            ({"user": "phone-telephonyd"}, "allow", {"send_destination": "org.freedesktop.ModemManager1"})])
        recipes = layer_recipes()
        tel = recipes[os.path.join("recipes-phone", "phone-telephonyd", "phone-telephonyd_0.1.bb")]
        self.assertIn('FILES:${PN}-mm-policy = "${datadir}/dbus-1/system.d/org.freedesktop.ModemManager1.conf"', tel)
        self.assertIn('RDEPENDS:${PN} += "${PN}-mm-policy"', tel)
        # ModemManager's own goes, once the build has seen it is the one
        # that lets anyone in; the image has the layer's in its place.
        mm = recipes[os.path.join("recipes-connectivity", "modemmanager", "modemmanager_1.24.%.bbappend")]
        self.assertIn("This config allows anyone to control ModemManager", mm)
        self.assertRegex(mm, r"(?m)^\trm \$\{D\}\$\{sysconfdir\}/dbus-1/system\.d/org\.freedesktop\.ModemManager1\.conf$")
        self.assertIn('RDEPENDS:${PN} += "phone-telephonyd-mm-policy"', mm)
        # qmi-proxy serves root and that user alone (ims-status and
        # sim-phonebook, which telephonyd runs, are its clients).
        qmi = recipes[os.path.join("recipes-connectivity", "libqmi", "libqmi_%.bbappend")]
        self.assertIn("-Dqmi_username=phone-telephonyd", qmi)


# What RAUC 1.15.2 and BlueZ 5.86 install as their D-Bus policies.
RAUC_POLICY = '''<!DOCTYPE busconfig PUBLIC
 "-//freedesktop//DTD D-BUS Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <!-- This config allows anyone to control rauc -->
  <!-- It is usually installed to /usr/share/dbus-1/system.d -->

  <policy context="default">
    <allow send_destination="de.pengutronix.rauc"/>
  </policy>

  <policy user="root">
    <allow own="de.pengutronix.rauc"/>
  </policy>
</busconfig>
'''
BLUEZ_ROOT = '''  <policy user="root">
    <allow own="org.bluez"/>
    <allow send_destination="org.bluez"/>
    <allow send_interface="org.bluez.AdvertisementMonitor1"/>
    <allow send_interface="org.bluez.Agent1"/>
    <allow send_interface="org.bluez.MediaEndpoint1"/>
    <allow send_interface="org.bluez.MediaPlayer1"/>
    <allow send_interface="org.bluez.Profile1"/>
    <allow send_interface="org.bluez.GattCharacteristic1"/>
    <allow send_interface="org.bluez.GattDescriptor1"/>
    <allow send_interface="org.bluez.LEAdvertisement1"/>
    <allow send_interface="org.freedesktop.DBus.ObjectManager"/>
    <allow send_interface="org.freedesktop.DBus.Properties"/>
    <allow send_interface="org.mpris.MediaPlayer2.Player"/>
  </policy>
'''
BLUEZ_ANYONE = '''  <policy context="default">
    <allow send_destination="org.bluez"/>
  </policy>
'''
BLUEZ_POLICY = '''<!-- This configuration file specifies the required security policies
     for Bluetooth core daemon to work. -->

<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-BUS Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>

  <!-- ../system.conf have denied everything, so we just punch some holes -->

''' + BLUEZ_ROOT + "\n" + BLUEZ_ANYONE + "\n</busconfig>\n"


class BusPolicies(unittest.TestCase):
    # wt-evalsecurity2 (2026-12-16): RAUC's and BlueZ's own policies let
    # anyone on the system bus call them, and every service's user and the
    # developer account reach the bus: RAUC marked the other slot active or
    # this one bad (the phone back to the release before, or to no slot)
    # and installed bundles; bluetoothd paired and trusted a device, gave
    # the pairing agent away, advertised and served GATT (a way out for
    # phone-imed, which sees every key typed and has no network). The
    # layer's policies take their places: root alone.
    RAUC = os.path.join("dynamic-layers", "rauc", "recipes-core", "rauc")
    BLUEZ = os.path.join("recipes-connectivity", "bluez5")

    @staticmethod
    def rules(path):
        import xml.etree.ElementTree as ET
        return [(dict(p.attrib), r.tag, dict(r.attrib)) for p in ET.parse(path).getroot().iter("policy") for r in p]

    def install(self, recipe, policy, name):
        """Runs the recipe's do_install:append() in sh, as bitbake does
        (set -e, bbfatal stopping it), on an image whose policy file is
        policy: its exit status, what it said, and the policy file then."""
        body = re.search(r"(?ms)^do_install:append\(\) \{\n(.*?)^\}", layer_recipes()[os.path.join(recipe, os.path.basename(recipe) + "_%.bbappend")])[1]
        with tempfile.TemporaryDirectory() as tmp:
            d, b = os.path.join(tmp, "image"), os.path.join(tmp, "build")
            values = {"D": d, "B": b, "UNPACKDIR": os.path.join(LAYER, recipe, "files"), "datadir": "/usr/share",
                      "systemd_system_unitdir": "/usr/lib/systemd/system", "nonarch_libdir": "/usr/lib",
                      "nonarch_base_libdir": "/usr/lib"}
            conf = os.path.join(d, "usr", "share", "dbus-1", "system.d", name)
            os.makedirs(os.path.dirname(conf))
            os.makedirs(b)
            with open(conf, "w") as f:
                f.write(policy)
            script = re.sub(r"\$\{(\w+)\}", lambda m: values[m[1]], body)
            r = subprocess.run(["sh", "-e", "-c", 'bbfatal() { echo "bbfatal: $*"; exit 1; }\n' + script],
                               capture_output=True, text=True)
            with open(conf) as f:
                return r.returncode, r.stdout + r.stderr, f.read()

    def test_rauc_root_alone(self):
        conf = os.path.join(LAYER, self.RAUC, "files", "de.pengutronix.rauc.conf")
        self.assertEqual(self.rules(conf), [
            ({"user": "root"}, "allow", {"own": "de.pengutronix.rauc"}),
            ({"user": "root"}, "allow", {"send_destination": "de.pengutronix.rauc"})])
        with open(conf) as f:
            ours = f.read()
        self.assertEqual(self.install(self.RAUC, RAUC_POLICY, "de.pengutronix.rauc.conf"), (0, "", ours))
        # A policy of RAUC's that says otherwise (polkit, a new release)
        # stops the build: what it lets in is to be looked at again.
        rc, said, left = self.install(self.RAUC, RAUC_POLICY.replace("This config allows anyone to control rauc", "polkit"),
                                      "de.pengutronix.rauc.conf")
        self.assertEqual(rc, 1)
        self.assertIn("bbfatal: RAUC's D-Bus policy is not the one letting anyone in", said)

    def test_bluez_root_alone(self):
        conf = os.path.join(LAYER, self.BLUEZ, "files", "bluetooth.conf")
        rules = self.rules(conf)
        self.assertEqual({p["user"] for p, _, _ in rules if "user" in p}, {"root"})
        self.assertEqual([p for p, _, _ in rules if "user" not in p], [])
        self.assertEqual([r for _, _, r in rules if "send_destination" in r], [{"send_destination": "org.bluez"}])
        with open(conf) as f:
            ours = f.read()
        self.assertIn(BLUEZ_ROOT, ours)
        self.assertEqual(self.install(self.BLUEZ, BLUEZ_POLICY, "bluetooth.conf"), (0, "", ours))
        # Root's rules indented otherwise are the same rules.
        self.assertEqual(self.install(self.BLUEZ, BLUEZ_POLICY.replace("    <allow", "\t<allow"), "bluetooth.conf")[0], 0)
        for other in (BLUEZ_POLICY.replace(BLUEZ_ANYONE, ""),
                      BLUEZ_POLICY.replace(BLUEZ_ANYONE, BLUEZ_ANYONE + '  <policy group="bluetooth">\n'
                                                         '    <allow send_destination="org.bluez"/>\n  </policy>\n'),
                      BLUEZ_POLICY.replace(BLUEZ_ANYONE, BLUEZ_ANYONE.replace('"org.bluez"', '"org.bluez.mesh"'))):
            rc, said, _ = self.install(self.BLUEZ, other, "bluetooth.conf")
            self.assertEqual(rc, 1, other)
            self.assertIn("bbfatal: BlueZ's D-Bus policy is not root's rules and anyone's call", said)
        rc, said, _ = self.install(self.BLUEZ, BLUEZ_POLICY.replace(
            '"org.bluez.Agent1"/>\n', '"org.bluez.Agent1"/>\n    <allow send_interface="org.bluez.BatteryProvider1"/>\n'),
            "bluetooth.conf")
        self.assertEqual(rc, 1)
        self.assertIn("bbfatal: BlueZ's D-Bus policy gives root other rules than files/bluetooth.conf", said)


INC = 'install -D -m 0600 "${PHONE_MODULE_KEY}" ${B}/certs/kario-modules.pem\n'


class ModuleKey(unittest.TestCase):
    def test_the_fragments_of_d4856a3(self):
        # The 6T's fragment turned signing on and left the kernel its own key.
        got = yc.module_key_problems({"phone-fajita.cfg": "CONFIG_MODULE_SIG=y\n# CONFIG_MODULE_COMPRESS is not set\n",
                                      "phone-vpn.cfg": "CONFIG_WIREGUARD=y\n"}, "do_install:prepend() {\n}\n")
        self.assertEqual(len(got), 1)
        self.assertIn("phone-fajita.cfg sign modules with the key the kernel generates", got[0])

    def test_the_key_put_in_place(self):
        self.assertEqual(yc.module_key_problems({"phone-lockdown.cfg": 'CONFIG_MODULE_SIG=y\nCONFIG_MODULE_SIG_KEY="certs/kario-modules.pem"\n'}, INC), [])

    def test_the_autogenerated_key_named(self):
        got = yc.module_key_problems({"a.cfg": 'CONFIG_MODULE_SIG=y\nCONFIG_MODULE_SIG_KEY="certs/signing_key.pem"\n'}, INC)
        self.assertEqual(got, ["a.cfg: CONFIG_MODULE_SIG_KEY is certs/signing_key.pem, the key the kernel generates in each build"])

    def test_a_key_nothing_puts_there(self):
        got = yc.module_key_problems({"a.cfg": "CONFIG_MODULE_SIG=y\n", "b.cfg": 'CONFIG_MODULE_SIG_KEY="certs/other.pem"\n'}, INC)
        self.assertEqual(got, ["b.cfg: CONFIG_MODULE_SIG_KEY is certs/other.pem, which phone-kernel.inc does not put in place"])

    def test_no_signing(self):
        self.assertEqual(yc.module_key_problems({"a.cfg": "# CONFIG_MODULE_SIG is not set\n"}, ""), [])


REV = "7c0cd9442d71b55260c9917c89ebc4bd20e283a8"
SUM = "3ad5a18d99f322f635de3c9f31b54836b2995527e01d813e8acb557ea7374aed"


class UnhashedKeys(unittest.TestCase):
    def test_r118s_uboot_and_vbmeta(self):
        # As they were: r118's U-Boot test got U-Boot with another build directory's AVB key from the sstate.
        uboot = "do_configure[file-checksums] += \"${@d.getVar('PHONE_OTA_KEYS') + '/avb.pub.pem:False' if d.getVar('PHONE_UBOOT_KARIO') == '1' else ''}\"\n"
        avb = 'do_image_vbmeta[file-checksums] += "${PHONE_AVB_SCRIPT}:True ${PHONE_AVB_KEY}:False ${PHONE_OTA_KEYS}/avb.pub.pem:False"\n'
        for text in (uboot, avb):
            got = yc.unhashed_keys(text)
            self.assertEqual(len(got), 1, text)
            self.assertIn("PHONE_OTA_KEYS/avb.pub.pem is in file-checksums as False, which bitbake does not hash", got[0])
        self.assertEqual(yc.unhashed_keys(uboot.replace(":False", ":True")), [])

    def test_a_line_continued(self):
        text = ('do_image_vbmeta[file-checksums] += "${PHONE_AVB_SCRIPT}:True ${PHONE_OTA_KEYS}/avb.pub.pem:True \\\n'
                '    ${PHONE_AVB_SYSTEM_KEY}:False ${PHONE_OTA_KEYS}/avb-system.pub.pem:False"\n')
        got = yc.unhashed_keys(text)
        self.assertEqual(len(got), 1)
        self.assertIn("PHONE_OTA_KEYS/avb-system.pub.pem is in file-checksums as False", got[0])

    def test_a_private_key_that_may_be_in_a_token(self):
        self.assertEqual(yc.unhashed_keys('do_image_vbmeta[file-checksums] += "${PHONE_AVB_KEY}:False ${PHONE_OTA_KEYS}/avb.pub.pem:True"\n'), [])
        # As phone-avb.bbclass: the class names the private key's default file, and it still is not expanded.
        self.assertEqual(yc.unhashed_keys('PHONE_AVB_KEY ??= "${PHONE_OTA_KEYS}/avb.key.pem"\n'
                                          'do_image_vbmeta[file-checksums] += "${PHONE_AVB_KEY}:False ${PHONE_OTA_KEYS}/avb.pub.pem:True"\n'), [])

    def test_a_key_through_a_variable(self):
        # As kario-bsp's abl-kario recipe was before wtb-ablpublic: yocto-check --layer passed it.
        abl = ('PHONE_OTA_KEYS ??= "${TOPDIR}/../ota-keys"\n'
               'PHONE_AVB_PUBKEY ??= "${PHONE_OTA_KEYS}/avb.pub.pem"\n'
               'do_configure[file-checksums] += "${PHONE_AVB_PUBKEY}:False"\n')
        got = yc.unhashed_keys(abl)
        self.assertEqual(len(got), 1)
        self.assertIn("PHONE_OTA_KEYS/avb.pub.pem is in file-checksums as False", got[0])
        self.assertEqual(yc.unhashed_keys(abl.replace(":False", ":True")), [])

    def test_a_key_through_the_recipes_own_variables(self):
        text = ('OEM_KEYS = "${PHONE_OTA_KEYS}/oem"\n'
                'OEM_CERT := "${OEM_KEYS}/oem.cert.pem"\n'
                'do_compile[file-checksums] += "${THISDIR}/files/sign.sh:True ${OEM_CERT}:False"\n')
        got = yc.unhashed_keys(text)
        self.assertEqual(len(got), 1)
        self.assertIn("PHONE_OTA_KEYS/oem/oem.cert.pem is in file-checksums as False", got[0])

    def test_the_tree(self):
        for f in ("yocto/meta-phone/recipes-bsp/u-boot/u-boot_%.bbappend", "yocto/meta-phone/classes-recipe/phone-avb.bbclass"):
            with open(os.path.join(yc.KARIO, f), encoding="utf-8") as fh:
                self.assertEqual(yc.unhashed_keys(fh.read()), [], f)


class PinnedSources(unittest.TestCase):
    def test_a_git_repository_at_a_commit(self):
        recipe = f'SRC_URI = "git://gitlab.nura.eco/modem/81voltd.git;protocol=https;branch=main;tag=v${{PV}} \\\n           file://81voltd.service"\nSRCREV = "{REV}"\n'
        self.assertEqual(yc.unpinned_sources(recipe, "1.2.0"), [])
        self.assertEqual(yc.unpinned_sources(recipe.replace(f'SRCREV = "{REV}"\n', ""), "1.2.0"),
                         ["git://gitlab.nura.eco/modem/81voltd.git: no commit in SRCREV"])
        self.assertEqual(yc.unpinned_sources(recipe.replace(REV, "${AUTOREV}")),
                         ["git://gitlab.nura.eco/modem/81voltd.git: no commit in SRCREV (it is ${AUTOREV})"])
        self.assertEqual(len(yc.unpinned_sources(recipe.replace(REV, REV[:12]))), 1)

    def test_named_sources(self):
        recipe = (f'SRC_URI = "git://gitlab.com/sdm845-mainline/linux.git;protocol=https;nobranch=1;tag=${{TAG}};name=machine \\\n'
                  f'           https://example.org/config;name=defconfig;downloadfilename=defconfig"\n'
                  f'SRCREV_machine = "{REV}"\nSRC_URI[defconfig.sha256sum] = "{SUM}"\n')
        self.assertEqual(yc.unpinned_sources(recipe), [])
        self.assertEqual(yc.unpinned_sources(recipe.replace("SRCREV_machine", "SRCREV")),
                         ["git://gitlab.com/sdm845-mainline/linux.git: no commit in SRCREV_machine"])
        self.assertEqual(yc.unpinned_sources(recipe.replace("[defconfig.sha256sum]", "[sha256sum]")),
                         ["https://example.org/config: no SRC_URI[defconfig.sha256sum]"])

    def test_a_download_through_a_variable(self):
        recipe = f'BASE = "https://github.com/x/y/raw/v1"\nSRC_URI = "${{BASE}}/LICENSE"\nSRC_URI[sha256sum] = "{SUM}"\n'
        self.assertEqual(yc.unpinned_sources(recipe), [])
        self.assertEqual(yc.unpinned_sources(recipe.replace(SUM, "")), ["https://github.com/x/y/raw/v1/LICENSE: no SRC_URI[sha256sum]"])
        self.assertEqual(yc.unpinned_sources('SRC_URI:append = " ftp://example.org/a.tar.gz"\n'), ["ftp://example.org/a.tar.gz: no SRC_URI[sha256sum]"])

    def test_what_is_left_out(self):
        self.assertEqual(yc.unpinned_sources('SRC_URI = "${@phone_src(d, \'file://phone-gui-src.tar.gz\')}"\n'
                                             'SRC_URI += "crate://crates.io/ab_glyph/0.2.32 file://a.cfg ${UNKNOWN}/x"\n'
                                             'SRC_URI:append:qemuarm64 = " file://b.cfg"\n'), [])

    def test_the_layer_s_recipes(self):
        layer = os.path.join(HERE, "..", "yocto", "meta-phone")
        for rel, pv in (("recipes-phone/quickjs/quickjs_0.18.0.bb", "0.18.0"), ("recipes-devtools/mkbootimg/mkbootimg-native_git.bb", ""),
                        ("recipes-graphics/fonts-noto-cjk/fonts-noto-cjk_2.004.bb", "2.004"),
                        ("recipes-graphics/fonts-noto-emoji/fonts-noto-emoji_3.006.bb", "3.006")):
            with open(os.path.join(layer, rel), encoding="utf-8") as f:
                self.assertEqual(yc.unpinned_sources(f.read(), pv), [], rel)


class FetchedCopies(unittest.TestCase):
    RECIPE = f'SRC_URI = "https://example.org/a.ttf;name=font"\nSRC_URI[font.sha256sum] = "{"1" * 64}"\n'

    def test_a_copy_is_what_the_recipe_fetches(self):
        copies = {"font": "paint/testdata/a.ttf"}
        self.assertEqual(yc.copy_problems(self.RECIPE, copies, lambda p: "1" * 64), [])
        self.assertIn("is not the font it fetches", yc.copy_problems(self.RECIPE, copies, lambda p: "2" * 64)[0])
        self.assertEqual(yc.copy_problems(self.RECIPE, copies, lambda p: None), ["no paint/testdata/a.ttf, the copy of its font"])
        self.assertEqual(yc.copy_problems(self.RECIPE, {"license": "paint/testdata/OFL.txt"}, lambda p: "1" * 64),
                         ["no SRC_URI[license.sha256sum] for paint/testdata/OFL.txt"])

    # phone-paint's tests draw emoji with paint/testdata's Noto Emoji, the
    # file the image's fonts-noto-emoji installs.
    def test_the_layer_s_copies(self):
        root = os.path.join(HERE, "..")
        for d, copies in yc.FETCHED_COPIES.items():
            recipes = [n for n in os.listdir(os.path.join(root, d)) if n.endswith(".bb")]
            self.assertEqual(len(recipes), 1, d)
            with open(os.path.join(root, d, recipes[0]), encoding="utf-8") as f:
                self.assertEqual(yc.copy_problems(f.read(), copies, lambda p: yc.sha256_of(os.path.join(root, p))), [], d)


class SourceDir(unittest.TestCase):
    SERVICES = "SRC_URI = \"${@'file://%s;subdir=services' % d.getVar('PHONE_SERVICES') if d.getVar('PHONE_SERVICES') else ''}\"\n"

    # phone-services left S at ${UNPACKDIR}/${BP}, and every build with
    # PHONE_SERVICES warned at do_unpack (2026-11-25).
    def test_local_files_without_s(self):
        self.assertIn("local files and no S", yc.source_dir_problem(self.SERVICES))
        self.assertIn("local files and no S", yc.source_dir_problem('SRC_URI = "file://a.conf \\\n           file://b.service"\n'))
        self.assertIsNone(yc.source_dir_problem(self.SERVICES + 'S = "${UNPACKDIR}"\n'))

    def test_where_s_is_found_otherwise(self):
        self.assertIsNone(yc.source_dir_problem('SRC_URI = "file://verity-hook"\n', {"bundle"}))
        self.assertIsNone(yc.source_dir_problem("SRC_URI = \"${@phone_src(d, 'file://phone-fw-src.tar.gz;subdir=${BP}/src')}\"\n"))
        self.assertIsNone(yc.source_dir_problem('SRC_URI = "git://gitlab.nura.eco/nura/q6voiced.git;branch=master file://q6voiced.service"\n'))
        self.assertIsNone(yc.source_dir_problem('BASE = "https://example.org/fonts"\nSRC_URI = "${BASE}/a.ttc file://LICENSE"\n'))
        self.assertIsNone(yc.source_dir_problem('SUMMARY = "The image"\ninherit core-image\n'))

    def test_s_bitbake_refuses(self):
        self.assertIn("stops the build", yc.source_dir_problem('SRC_URI = "file://a"\nS = "${WORKDIR}"\n'))
        self.assertIn("stops the build", yc.source_dir_problem('SRC_URI = "git://x/y.git;branch=main"\nS = "${UNPACKDIR}/git"\n'))

    def test_the_layer_s_recipes(self):
        for root, _, names in os.walk(os.path.join(HERE, "..", "yocto", "meta-phone")):
            for name in names:
                if name.endswith(".bb"):
                    with open(os.path.join(root, name), encoding="utf-8") as f:
                        text = f.read()
                    inherits = set(" ".join(re.findall(r"^inherit\s+(.+)$", text, re.M)).split())
                    self.assertIsNone(yc.source_dir_problem(text, inherits), name)


PHONE_SERVICES = os.path.join(HERE, "..", "yocto", "meta-phone", "recipes-phone", "phone-services", "phone-services_0.1.bb")


class ServiceMarks(unittest.TestCase):
    """phone-services' do_install, run as bitbake runs it: the mark it leaves
    under /usr/share/phone/services/ for each service services.env names,
    on which the device's stand-in for that service skips itself."""
    EVERY = ("PHONE_STORE_SERVER=https://store.example.com\nPHONE_PUSH_GATEWAY=https://push.example.com:8790\n"
             "PHONE_PUSH_GATEWAY_CERT=/usr/share/phone/services/push-gateway.pem\nPHONE_UPDATE_URL=https://update.example.com\n"
             "PHONE_MESSAGING_SERVER=https://im.example.com\n")

    def marks(self, env):
        with open(PHONE_SERVICES, encoding="utf-8") as f:
            body = re.search(r"^do_install\(\) \{\n(.*?)\n\}$", f.read(), re.M | re.S).group(1)
        tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, tmp)
        os.makedirs(os.path.join(tmp, "services", "cloud"))
        with open(os.path.join(tmp, "services", "cloud", "services.env"), "w", encoding="utf-8") as f:
            f.write(env)
        var = {"UNPACKDIR": tmp, "PHONE_SERVICES": "cloud", "D": os.path.join(tmp, "image"), "datadir": "/usr/share"}
        script = re.sub(r"\$\{(\w+)\}", lambda m: var[m.group(1)], body)
        r = subprocess.run(["sh", "-e", "-c", 'bbfatal() { echo "$*" >&2; exit 1; }\ndo_install() {\n' + script + "\n}\ndo_install\n"],
                           capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)
        return sorted(os.listdir(os.path.join(var["D"] + var["datadir"], "phone", "services")))

    def test_every_service(self):
        self.assertEqual(self.marks(self.EVERY), ["messaging", "push", "store", "update"])

    # A product naming its own messaging server left no mark, so the stand-in
    # of the app that talks to that server started and ran unused (2026-12-13).
    def test_the_messaging_server(self):
        self.assertEqual(self.marks("PHONE_MESSAGING_SERVER=https://im.example.com\n"), ["messaging"])
        self.assertEqual(self.marks("PHONE_STORE_SERVER=https://store.example.com\nPHONE_MESSAGING_SERVER=https://im.example.com\n"),
                         ["messaging", "store"])

    def test_without_it(self):
        self.assertEqual(self.marks("PHONE_STORE_SERVER=https://store.example.com\nPHONE_CHAT_SERVER=https://chat.example.com\n"
                                    "#PHONE_MESSAGING_SERVER=https://im.example.com\n"), ["store"])
        self.assertEqual(self.marks("PHONE_PUSH_GATEWAY_CERT=/usr/share/phone/services/push-gateway.pem\n"
                                    "PHONE_ACCOUNT_SERVER=https://account.example.com\n"), [])

    def test_what_the_layer_s_units_skip_on(self):
        skip = set()
        for root, _, names in os.walk(os.path.join(HERE, "..", "yocto", "meta-phone")):
            for name in names:
                if name.endswith(".service") or root.endswith(".service.d"):
                    with open(os.path.join(root, name), encoding="utf-8") as f:
                        skip |= set(re.findall(r"^ConditionPathExists=!/usr/share/phone/services/(\w+)$", f.read(), re.M))
        self.assertGreaterEqual(skip, {"push", "store"})
        self.assertLessEqual(skip, set(self.marks(self.EVERY)))

    def test_the_marks_yocto_check_reads(self):
        with open(PHONE_SERVICES, encoding="utf-8") as f:
            self.assertEqual(yc.service_marks(f.read()), set(self.marks(self.EVERY)))

    def test_the_conditions_on_them(self):
        unit = ("[Unit]\nConditionPathExists=!/usr/share/phone/services/messaging\n"
                "ConditionPathExists=|/usr/share/phone/services/store\nConditionPathExists=|!/usr/share/phone/services/chat-v2\n"
                "ConditionPathExists=/usr/share/phone/services/push-gateway.pem\nConditionPathExists=!/run/phone/factory/on\n"
                "ConditionPathExists=/usr/share/phone/services.env\n# ConditionPathExists=!/usr/share/phone/services/old\n")
        self.assertEqual(yc.service_mark_conditions(unit), [("messaging", True), ("store", False), ("chat-v2", True)])


class PackageKeys(unittest.TestCase):
    # The kas file cleared two packages' dependencies with :forcevariable,
    # and every parse warned "Variable key RDEPENDS:${PN}-misc (perl)
    # replaces original key RDEPENDS:openssl-misc ()" (2026-11-25).
    def test_set_other_than_with_remove(self):
        conf = ('    RDEPENDS:systemd-ukify:forcevariable = ""\n    RDEPENDS:openssl-misc:forcevariable = ""\n'
                '    RRECOMMENDS:foo += "bar"\n    RDEPENDS:glib-2.0-utils:append = " x"\n')
        self.assertEqual(yc.package_key_assignments(conf), ["RDEPENDS:systemd-ukify:forcevariable", "RDEPENDS:openssl-misc:forcevariable",
                                                            "RRECOMMENDS:foo", "RDEPENDS:glib-2.0-utils:append"])

    def test_taken_out_with_remove(self):
        conf = ('    RDEPENDS:openssl-misc:remove = "perl"\n    RRECOMMENDS:systemd-container:remove = "tar"\n'
                '    CODEGEN_PYTHON_RDEPENDS:forcevariable = ""\nMACHINE_ESSENTIAL_EXTRA_RDEPENDS += "x"\n'
                '    RDEPENDS:append:pn-foo = " bar"\n')
        self.assertEqual(yc.package_key_assignments(conf), [])

    def test_the_kas_files(self):
        kas = os.path.join(HERE, "..", "yocto", "kas")
        for name in sorted(os.listdir(kas)):
            if name.endswith(".yml"):
                with open(os.path.join(kas, name), encoding="utf-8") as f:
                    self.assertEqual(yc.package_key_assignments(f.read()), [], name)


class LayersOfTheTree(unittest.TestCase):
    # Each recipe and append is found by its own layer's BBFILES: the web
    # test's layer (yocto/meta-phone-webtest) appends to QEMU, which
    # meta-phone's BBFILES does not reach and its own must.
    def test_each_by_its_own_layer(self):
        tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, tmp)
        phone, webtest = os.path.join(tmp, "yocto", "meta-phone"), os.path.join(tmp, "yocto", "meta-phone-webtest")
        files = {"yocto/meta-phone/conf/layer.conf": LAYER_CONF,
                 "yocto/meta-phone/recipes-x/x/x_1.0.bb": 'LICENSE = "MIT"\n',
                 "yocto/meta-phone-webtest/conf/layer.conf": 'BBPATH =. "${LAYERDIR}:"\n',
                 "yocto/meta-phone-webtest/recipes-devtools/qemu/qemu-system-native_%.bbappend": 'SRC_URI += "file://a.patch"\n'}
        for rel, text in files.items():
            os.makedirs(os.path.dirname(os.path.join(tmp, rel)), exist_ok=True)
            with open(os.path.join(tmp, rel), "w", encoding="utf-8") as f:
                f.write(text)
        self.assertEqual(yc.unparsed(tmp, list(files), phone), ["yocto/meta-phone-webtest/recipes-devtools/qemu/qemu-system-native_%.bbappend"])
        with open(os.path.join(webtest, "conf", "layer.conf"), "a", encoding="utf-8") as f:
            f.write('BBFILES += "${LAYERDIR}/recipes-*/*/*.bbappend"\n')
        self.assertEqual(yc.unparsed(tmp, list(files), phone), [])

    def test_this_tree(self):
        kario = os.path.dirname(HERE)
        self.assertEqual(yc.unparsed(kario, yc.tracked(kario, "yocto"), os.path.join(kario, "yocto", "meta-phone")), [])


class BusyboxHead(unittest.TestCase):
    # The image's busybox head said "invalid option -- '3'" to head -30, and
    # a failure's output went with it: a failed fd store check's status
    # (selftest-boot.sh), a failed cloud test's screen (cloud-test), a
    # failed stress run's processes (stress-boot.sh, night pass 449).
    def test_the_old_lines(self):
        self.assertEqual(yc.head_refused("\tsystemctl status --no-pager phone-fdstore-check 2>&1 | "
                                         "sed 's/^/phone-fdstore-status: /' | head -30\n"), [(1, "head -30")])
        self.assertEqual(yc.head_refused("x\n\tsed -n '/screen:/,/PHONE-SELFTEST-RESULT/p' /tmp/cloud.log | head -30 | "
                                         "sed 's/^/PHONE-CLOUD-SCREEN: /' | tell\n"), [(2, "head -30")])
        self.assertEqual(yc.head_refused("\tdone | sort -rn | head -12\n"), [(1, "head -12")])

    # Without FEATURE_FANCY_HEAD the applet's getopt has n: alone.
    def test_what_else_it_refuses(self):
        for line, call in (("n=$(head -1 /proc/cmdline)", "head -1"), ("head -c 4 /dev/zero", "head -c"),
                           ("head -c4 x", "head -c4"), ("head -q a b", "head -q"), ("head -v x", "head -v"),
                           ("head -n -5 x", "head -n -5"), ("head -n-5 x", "head -n-5"),
                           ("head --lines=5 x", "head --lines=5"), ("x=`head -2 y`", "head -2"),
                           ("if head -3 x | grep -q y; then", "head -3"), ("{ head -1; }", "head -1"),
                           ('head -"$n" x', 'head -"$n"'), ("cat x | /usr/bin/head -5", "head -5"),
                           ("a && head -5 x", "head -5"), ('while read -r l; do head -2 "$l"; done', "head -2"),
                           ("ExecStart=/usr/bin/head -1 /etc/x", "head -1"),
                           ("ExecStart=/bin/sh -c 'dmesg | head -20 > /dev/console'", "head -20")):
            self.assertEqual(yc.head_refused(line + "\n"), [(1, call)], line)

    def test_what_it_takes(self):
        for line in ("top -b -n 1 | head -n 12 | sed 's/^/x/'", "head -n1 x", 'head -n "$n" x', "head -n$((n + 1)) x",
                     "head x", "head - < x", "head -- -x", "tail -n +2 x | head -n 5", "head",
                     # Not head, or not a command: the image's tail takes -NUM.
                     "tail -30 x", "# head -30 lost the status", "\t# so head -30 printed nothing", "echo 'head -30' > x",
                     'grep "head -1" x', "ahead -1", "header -5", "x=head", "y=${head} -1", "head_lines=5"):
            self.assertEqual(yc.head_refused(line + "\n"), [], line)

    def test_what_the_image_runs(self):
        files = ["yocto/meta-phone/recipes-phone/phone-fw/files/selftest-boot.sh",
                 "yocto/meta-phone/recipes-phone/phone-ota/files/slot-choose",
                 "yocto/meta-phone/recipes-phone/phone-fw/files/phone-display.service",
                 "yocto/meta-phone/recipes-connectivity/modemmanager/files/ModemManager.service.d/phone-stop.conf",
                 "yocto/meta-phone/recipes-connectivity/modemmanager/files/0018-x.patch",
                 "yocto/meta-phone/recipes-bsp/u-boot/files/kario_boot.c", "yocto/meta-phone/files/phone-avb.py",
                 "yocto/meta-phone/recipes-kernel/linux/files/phone-radio.cfg",
                 "yocto/meta-phone-modtest/recipes-kernel/phone-modtest/files/Makefile",
                 "yocto/meta-phone/recipes-phone/phone-fw/phone-fw_0.1.bb", "yocto/qemu-selftest.sh"]
        self.assertEqual(yc.installed(files), files[:4])

    def test_the_layer_s_files(self):
        kario = os.path.dirname(HERE)
        files = yc.installed(yc.tracked(kario, "yocto"))
        for want in ("phone-fw/files/selftest-boot.sh", "phone-ota/files/cloud-test", "phone-ota/files/slot-choose",
                     "phone-fw/files/stress-boot.sh", "phone-fw/files/phone-display.service"):
            self.assertTrue(any(f.endswith(want) for f in files), want)
        refused = []
        for f in files:
            with open(os.path.join(kario, f), encoding="utf-8", errors="replace") as fh:
                refused += [f"{f}:{n}: {call}" for n, call in yc.head_refused(fh.read())]
        self.assertEqual(refused, [])
        self.assertGreaterEqual(len(files), 120)


LAYER_CONF = '''BBPATH .= ":${LAYERDIR}"
BBFILES += "${LAYERDIR}/recipes-*/*/*.bb"
BBFILE_COLLECTIONS += "kario-x"
'''
KERNEL = '''SUMMARY = "A board's kernel"
LICENSE = "GPL-2.0-only"
LIC_FILES_CHKSUM = "file://COPYING;md5=6bc538ed5bd9a7fc9398086aedcd7e46"
SRC_URI = "git://example.org/linux.git;protocol=https;branch=main"
SRCREV = "7c0cd9442d71b55260c9917c89ebc4bd20e283a8"
require recipes-kernel/linux/phone-kernel.inc
SRC_URI += "file://phone-x.cfg"
inherit kernel phone-bootimg
'''


class BspLayer(unittest.TestCase):
    """--layer: a BSP layer of another repository, which builds on kario's
    meta-phone (24-sku-framework.md §8.7.3)."""

    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp)
        self.layer = os.path.join(self.tmp, "meta-kario-x")
        subprocess.run(["git", "init", "-q", self.tmp], check=True)
        self.write("conf/layer.conf", LAYER_CONF)
        self.write("recipes-kernel/linux/linux-x_1.0.bb", KERNEL)
        self.write("recipes-kernel/linux/files/phone-x.cfg", "CONFIG_X=y\n")

    def write(self, rel, text):
        path = os.path.join(self.layer, rel)
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as f:
            f.write(text)

    def check(self, *args):
        r = subprocess.run([sys.executable, os.path.join(HERE, "yocto-check.py"), *args], capture_output=True, text=True)
        return r.returncode, r.stdout + r.stderr

    def test_what_it_takes_from_meta_phone(self):
        rc, out = self.check("--layer", self.layer)
        self.assertEqual(rc, 0, out)
        self.assertIn("yocto-check: 1 recipes and appends, 0 problems", out)

    def test_what_neither_has(self):
        self.write("recipes-kernel/linux/linux-x_1.0.bb", KERNEL.replace("phone-kernel.inc", "phone-kernel-x.inc")
                   .replace("phone-bootimg", "phone-abimg") + 'SRC_URI += "git://example.org/x.git;branch=main;name=x"\n')
        self.write("recipes-bsp/y/sub/y_1.0.bb", 'LICENSE = "MIT"\n')
        self.write("recipes-kernel/linux/files/phone-x.cfg", 'CONFIG_MODULE_SIG=y\nCONFIG_MODULE_SIG_KEY="certs/signing_key.pem"\n')
        rc, out = self.check("--layer", self.layer)
        self.assertEqual(rc, 1)
        for why in ("requires recipes-kernel/linux/phone-kernel-x.inc, which neither the layer nor meta-phone has",
                    "inherits phone-abimg, which has no phone-abimg.bbclass",
                    "git://example.org/x.git: no commit in SRCREV_x",
                    "y_1.0.bb: not where layer.conf's BBFILES looks",
                    "phone-x.cfg: CONFIG_MODULE_SIG_KEY is certs/signing_key.pem"):
            self.assertIn(why, out)

    # Not only the last of the layer's files.
    def test_python_that_does_not_compile(self):
        self.write("recipes-bsp/y/files/a.py", "def a(:\n")
        self.write("recipes-bsp/y/files/b.py", "b = 1\n")
        rc, out = self.check("--layer", self.layer)
        self.assertEqual(rc, 1, out)
        self.assertIn("recipes-bsp/y/files/a.py:1: ", out)

    def test_a_patch_left_out_and_one_not_there(self):
        self.write("recipes-kernel/linux/files/0001-fix.patch", "Upstream-Status: Backport\n---\n")
        rc, out = self.check("--layer", self.layer)
        self.assertEqual(rc, 1, out)
        self.assertIn("meta-kario-x/recipes-kernel/linux/files/0001-fix.patch: in no SRC_URI of the recipes beside it", out)
        self.write("recipes-kernel/linux/linux-x_1.0.bb", KERNEL + 'SRC_URI += "file://0001-fix.patch file://0002-gone.patch"\n')
        self.write("0003-stray.patch", "Upstream-Status: Pending\n---\n")
        rc, out = self.check("--layer", self.layer)
        self.assertEqual(rc, 1, out)
        self.assertNotIn("0001-fix.patch", out)
        self.assertIn("meta-kario-x/recipes-kernel/linux: SRC_URI names 0002-gone.patch, which is not there", out)
        self.assertIn("meta-kario-x/0003-stray.patch: no recipe in a directory above it", out)

    # Hongyan's stand-in server skipped itself on services/messaging
    # before phone-services left that mark, and nothing said so (2026-12-13).
    def test_a_unit_on_a_mark_phone_services_never_leaves(self):
        self.write("recipes-x/x-srv/files/x-srv.service", "[Unit]\nConditionPathExists=!/usr/share/phone/services/chat\n")
        self.write("recipes-x/x-srv/files/phone-pushgw.service.d/x.conf",
                   "[Unit]\nConditionPathExists=|/usr/share/phone/services/pushes\n")
        rc, out = self.check("--layer", self.layer)
        self.assertEqual(rc, 1, out)
        self.assertIn("meta-kario-x/recipes-x/x-srv/files/x-srv.service: ConditionPathExists=!/usr/share/phone/services/chat: "
                      "phone-services writes no such mark", out)
        self.assertIn("meta-kario-x/recipes-x/x-srv/files/phone-pushgw.service.d/x.conf: "
                      "ConditionPathExists=/usr/share/phone/services/pushes: phone-services writes no such mark", out)
        self.assertIn("yocto-check: 1 recipes and appends, 2 problems", out)

    def test_a_head_its_busybox_refuses(self):
        self.write("recipes-x/x/files/x-check", "#!/bin/sh\n# head -5 here would print nothing\ndmesg | head -5\n")
        self.write("recipes-x/x/files/x-ok", "#!/bin/sh\ndmesg | head -n 5\n")
        self.write("recipes-x/x/files/x.c", "/* head -5 */\n")
        rc, out = self.check("--layer", self.layer)
        self.assertEqual(rc, 1, out)
        self.assertIn("meta-kario-x/recipes-x/x/files/x-check:3: head -5: the image's busybox head takes -n N alone", out)
        self.assertIn("yocto-check: 1 recipes and appends, 1 problems", out)

    # Feiqian's Go program in a package of its own stopped every
    # image with it at do_package_qa, and only a whole image's build said so
    # (feiqian-applets, 2026-12-20).
    def test_a_go_program_in_a_package_of_its_own(self):
        recipe = GO_RECIPE.replace("inherit go-mod systemd", "inherit x-go systemd")
        self.write("classes-recipe/x-go.bbclass", "inherit go-mod\n")
        self.write("recipes-x/x/x_0.1.bb", recipe)
        rc, out = self.check("--layer", self.layer)
        self.assertEqual(rc, 1, out)
        self.assertIn('yocto-check: meta-kario-x/recipes-x/x/x_0.1.bb: package x-host takes ${bindir}/x-host (FILES:${PN}-host) '
                      'without INSANE_SKIP:${PN}-host += "ldflags": go.bbclass skips that QA check for ${PN} alone', out)
        self.assertIn("yocto-check: 2 recipes and appends, 1 problems", out)
        self.write("recipes-x/x/x_0.1.bb", recipe + LDFLAGS_SKIP)
        rc, out = self.check("--layer", self.layer)
        self.assertEqual(rc, 0, out)
        self.assertNotIn("warning", out)
        self.write("conf/layer.conf", LAYER_CONF + 'BBFILES += "${LAYERDIR}/recipes-*/*/*.bbappend"\n')
        self.write("recipes-x/x/x_0.1.bb", recipe)
        self.write("recipes-x/x/x_%.bbappend", LDFLAGS_SKIP)
        rc, out = self.check("--layer", self.layer)
        self.assertEqual(rc, 0, out)

    def test_packages_python_makes(self):
        self.write("recipes-x/x/x_0.1.bb", GO_RECIPE + LDFLAGS_SKIP + 'PACKAGES =+ "${PN}-keys"\n'
                   "FILES:${PN}-keys = \"${@d.getVar('KEYS_FILES')}\"\n")
        rc, out = self.check("--layer", self.layer)
        self.assertEqual(rc, 0, out)
        self.assertIn("yocto-check: warning: meta-kario-x/recipes-x/x/x_0.1.bb: FILES:${PN}-keys is made in Python: "
                      "yocto-check cannot tell whether a Go program goes into a package without", out)

    def test_a_unit_on_a_mark_it_leaves(self):
        self.write("recipes-x/x-srv/files/x-srv.service", "[Unit]\nConditionPathExists=!/usr/share/phone/services/messaging\n")
        self.write("recipes-x/x-srv/files/phone-pushgw.service.d/x.conf",
                   "[Unit]\nConditionPathExists=|/usr/share/phone/services/push\n")
        rc, out = self.check("--layer", self.layer)
        self.assertEqual(rc, 0, out)

    def test_the_marks_of_the_kario_it_names(self):
        kario = os.path.join(self.tmp, "kario")
        shutil.copytree(os.path.join(HERE, "..", "yocto", "meta-phone"), os.path.join(kario, "yocto", "meta-phone"))
        recipe = os.path.join(kario, "yocto", "meta-phone", "recipes-phone", "phone-services", "phone-services_0.1.bb")
        with open(recipe, encoding="utf-8") as f:
            text = f.read()
        self.assertIn(" MESSAGING_SERVER:messaging;", text)
        with open(recipe, "w", encoding="utf-8") as f:
            f.write(text.replace(" MESSAGING_SERVER:messaging;", " CHAT_SERVER:chat;"))
        self.write("recipes-x/x-srv/files/x-srv.service", "[Unit]\nConditionPathExists=!/usr/share/phone/services/chat\n"
                   "ConditionPathExists=!/usr/share/phone/services/messaging\n")
        rc, out = self.check("--layer", self.layer, kario)
        self.assertEqual(rc, 1, out)
        self.assertIn("services/messaging: phone-services writes no such mark", out)
        self.assertNotIn("services/chat:", out)
        rc, out = self.check("--layer", self.layer)
        self.assertEqual(rc, 1, out)
        self.assertIn("services/chat: phone-services writes no such mark", out)
        self.assertNotIn("services/messaging:", out)

    def test_no_layer(self):
        rc, out = self.check("--layer", self.tmp)
        self.assertEqual((rc, "is no Yocto layer" in out), (2, True))


if __name__ == "__main__":
    unittest.main()
