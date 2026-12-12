"""Tests of scripts/yocto-check.py's look for packages of tests only, which
go install refuses by name, for patches without an Upstream-Status, for
patches no SRC_URI applies or named without their file, for
the key kernels sign their modules with, for units of the Shell that
leave its renderer running, wait for the modem, or are given up (with
the services it wants) after failures, for units that reach the network on every
board (phone-nfcd's), for services without their place for the kernel's
OOM killer, for phone-sku's files of some SKUs fetched without
the variable that says so, for sources fetched without a commit or
checksum, for recipes whose S bitbake warns of, for configurations
that set a package's runtime dependencies other than with :remove, and
of a BSP layer of another repository (--layer).

    python3 -m unittest scripts/yocto_check_test.py
"""
import importlib.util
import os
import re
import shutil
import subprocess
import sys
import tempfile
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
                    texts.append(f.read())
            patches = [os.path.relpath(os.path.join(d, n), root) for d, _, ns in os.walk(root) for n in ns if n.endswith(yc.PATCHES)]
            found += len(patches)
            self.assertEqual(yc.patch_gaps(texts, patches), ([], []), root)
        self.assertGreaterEqual(found, 22)

    # Nura's ModemManager (Alpine's main snapshot) has these location fixes
    # that 1.24.2 has not; the 6T's image is to match it (39-oneplus-6t.md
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


class OfflineUnits(unittest.TestCase):
    NFCD = "[Service]\nExecStart=/usr/bin/phone-nfcd --run-dir /run/phone --state-dir /var/lib/phone\n"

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

    def test_the_layer_s_units(self):
        for unit in yc.OFFLINE_UNITS:
            with open(os.path.join(LAYER, "recipes-phone", "phone-fw", "files", unit), encoding="utf-8") as f:
                self.assertIsNone(yc.offline_unit_problem(f.read()), unit)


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

    # The 6T's drop-in fetched for every SKU: do_fetch stops the build of
    # each SKU whose board has another NFC, or none.
    def test_fetched_for_every_sku(self):
        recipe = self.recipe().replace("file://source.txt", "file://source.txt file://nfcd-netlink.conf", 1)
        self.assertEqual(yc.sku_only_problems(recipe), ["fetches nfcd-netlink.conf without PHONE_SKU_NFC_NETLINK: tools/sku.py writes it "
                                                        "for some SKUs only, and do_fetch stops the others"])
        recipe = self.recipe().replace("d.getVar('PHONE_SKU_DTB')", "True")
        self.assertIn("fetches overlay.dts without PHONE_SKU_DTB", yc.sku_only_problems(recipe)[0])

    def test_not_fetched_or_used_unguarded(self):
        recipe = re.sub(r" *\$\{@'file://nfcd-netlink\.conf'[^}]*\}", "", self.recipe())
        self.assertEqual(yc.sku_only_problems(recipe), ["does not fetch nfcd-netlink.conf, which tools/sku.py writes where it sets PHONE_SKU_NFC_NETLINK"])
        recipe = self.recipe().replace('if [ "${PHONE_SKU_NFC_NETLINK}" = 1 ]; then', 'if true; then')
        got = yc.sku_only_problems(recipe)
        self.assertEqual(len(got), 1)
        self.assertRegex(got[0], r"^line \d+ uses nfcd-netlink.conf outside an if on PHONE_SKU_NFC_NETLINK$")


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
        self.assertEqual(yc.upstream_given_up({"bluetooth.service": [oom], "iwd.service": [restart]}), [
            ("bluetooth.service", "given up for good after 5 failures in 10 s (StartLimitIntervalSec=0 never does)"),
            ("bluetooth.service", "not started again when it fails (no Restart=)")])
        self.assertEqual(len(yc.upstream_given_up({})), 4)
        self.assertEqual(yc.upstream_given_up({"bluetooth.service": [oom, restart], "iwd.service": [oom, restart]}), [])

    # wt-iwdrestart (2026-12-05): upstream's iwd.service restarts iwd, but
    # 100 ms after a failure and only 5 times in 10 s: a crash loop left
    # the phone without Wi-Fi. Its drop-ins alone must hold it up.
    def test_an_upstream_unit_restarted_too_soon(self):
        restart = "[Unit]\nStartLimitIntervalSec=0\n[Service]\nRestart=on-failure\nRestartSec=2\n"
        self.assertEqual(yc.upstream_given_up({"bluetooth.service": [restart], "iwd.service": ["[Service]\nRestart=on-failure\n"]}), [
            ("iwd.service", "given up for good after 5 failures in 10 s (StartLimitIntervalSec=0 never does)"),
            ("iwd.service", "started again 100 ms after a failure (RestartSec=1 at least, or one failing at once spins)")])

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
                        ("recipes-graphics/fonts-noto-cjk/fonts-noto-cjk_2.004.bb", "2.004")):
            with open(os.path.join(layer, rel), encoding="utf-8") as f:
                self.assertEqual(yc.unpinned_sources(f.read(), pv), [], rel)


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

    def test_no_layer(self):
        rc, out = self.check("--layer", self.tmp)
        self.assertEqual((rc, "is no Yocto layer" in out), (2, True))


if __name__ == "__main__":
    unittest.main()
