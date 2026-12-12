"""Tests of tools/kernel-contract.py on the sample configurations in
tools/testdata/kernel-contract/: a mainline kernel as Kario configures it,
an Android common kernel 5.10 as a vendor's layer would build it (no
Landlock), and a 4.14 vendor kernel below the floor. Also: the fragments
phone-kernel.inc adds to every kernel set what the contract needs, and its
task holds each kernel's configuration to it.

    python3 -m unittest tools/kernel_contract_test.py
"""
import contextlib
import importlib.util
import io
import os
import re
import subprocess
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
DATA = os.path.join(HERE, "testdata", "kernel-contract")
_spec = importlib.util.spec_from_file_location("kernel_contract", os.path.join(HERE, "kernel-contract.py"))
kc = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(kc)


def sample(name):
    with open(os.path.join(DATA, name + ".config"), encoding="utf-8") as f:
        return f.read()


def without(text, *opts):
    """text with the options named gone (as "is not set")."""
    out = []
    for line in text.splitlines():
        m = re.match(r"^(CONFIG_\w+)=", line)
        out.append(f"# {m.group(1)} is not set" if m and m.group(1)[7:] in opts else line)
    return "\n".join(out) + "\n"


def setting(text, opt, value):
    """text with CONFIG_opt=value, or "is not set" for "n"."""
    lines = [line for line in text.splitlines() if not re.match(rf"^(# )?CONFIG_{opt}[= ]", line)]
    return "\n".join(lines + [f"# CONFIG_{opt} is not set" if value == "n" else f"CONFIG_{opt}={value}"]) + "\n"


def at(text, version):
    return re.sub(r"^# Linux/arm64 \S+ Kernel Configuration$", f"# Linux/arm64 {version} Kernel Configuration",
                  text, count=1, flags=re.M)


def check(text, tier=1):
    return kc.check(kc.Config(text), tier)


LINUX = os.path.join(ROOT, "yocto", "meta-phone", "recipes-kernel", "linux")
GKITEST = os.path.join(ROOT, "yocto", "meta-phone-gkitest", "recipes-kernel", "linux")
# Of what phone-platform.cfg, phone-radio.cfg and the fragments for kernels
# before 5.17 and 6.2 set, what android12-5.10's gki_defconfig leaves off
# (Landlock is not in 5.10 at all; 24-sku-framework.md §8.10.2): IPC_NS as
# Kconfig drops it without SysV IPC.
GKI_LEAVES_OFF = ("FHANDLE", "DEVTMPFS", "PID_NS", "SYSVIPC", "IPC_NS", "CGROUP_PIDS", "NF_CONNTRACK_MARK", "NF_TABLES",
                  "NF_TABLES_INET", "NFT_CT", "NFT_REJECT", "NFT_NAT", "NFT_MASQ", "NFT_COUNTER", "NFT_OBJREF",
                  "CRYPTO_USER_API_AEAD")
# What it has that phone-platform.cfg takes away or a vendor's GKI kernel
# leaves out (yocto/meta-phone-gkitest's gki-android12-5.10.cfg).
GKI_HAS = {"STATIC_USERMODEHELPER": "y", "STATIC_USERMODEHELPER_PATH": '""',
           "CMDLINE": '"stack_depot_disable=on kasan.stacktrace=off kvm-arm.mode=protected cgroup_disable=pressure '
                      'cgroup.memory=nokmem"'}
# What the contract needs that no fragment of Kario's sets, left to the
# base configuration: on in linux-yocto's, Nura's sdm845 and Android's
# gki_defconfig (Kconfig's defaults, the board's drivers), and the rescue
# screen's fbcon over the display's fbdev emulation, which a vendor's
# display may lack (tier 2 then goes without it, 24-sku-framework.md
# §8.10.3).
BASE = {o: "y" for o in ("INOTIFY_USER", "SIGNALFD", "TIMERFD", "EPOLL", "UNIX", "SYSFS", "PROC_FS", "BLK_DEV_INITRD",
                         "TMPFS", "EXT4_FS", "DRM", "POWER_SUPPLY", "RTC_CLASS", "RTC_INTF_SYSFS", "SUSPEND", "PM_SLEEP",
                         "FRAMEBUFFER_CONSOLE", "DRM_FBDEV_EMULATION")}
# And what it only warns without, left to the base configuration too: on in
# the same three (a module in Nura's sdm845).
BASE_WARNS = {"CRYPTO_GCM": "y"}


def read(*path):
    with open(os.path.join(*path), encoding="utf-8") as f:
        return f.read()


def fragment(name, where=LINUX):
    """A fragment of phone-kernel.inc's files/ (or where's): {option:
    value}, without CONFIG_, "n" for "is not set"."""
    text = read(where, "files", name)
    return {**dict(re.findall(r"^CONFIG_(\w+)=(.*)$", text, re.M)),
            **{o: "n" for o in re.findall(r"^# CONFIG_(\w+) is not set$", text, re.M)}}


def overlay(text, settings):
    """text with settings merged over it, as a fragment over a base configuration."""
    for opt, value in settings.items():
        text = setting(text, opt, value)
    return text


def fragments(machine=None, version=(6, 18)):
    """The fragments phone-kernel.inc adds to every kernel, then those it
    adds to a kernel of version older than their PHONE_KERNEL_BEFORE, then
    those for machine."""
    inc = read(LINUX, "phone-kernel.inc")
    out = re.findall(r'^SRC_URI \+= "file://(phone-[\w-]+\.cfg)"$', inc, re.M)
    before = re.search(r'^PHONE_KERNEL_BEFORE = "(.*)"$', inc, re.M)
    for v1, v2, name in re.findall(r"(\d+)\.(\d+):(phone-[\w-]+\.cfg)", before.group(1)) if before else ():
        if version < (int(v1), int(v2)):
            out.append(name)
    for value in re.findall(rf'^SRC_URI:append:{machine} = "(.*)"$', inc, re.M) if machine else ():
        out += [uri[len("file://"):] for uri in value.split()]
    return out


def names(lines):
    """The warnings' or errors' kind and name: "missing landlock", or the
    required part ("systemd")."""
    out = []
    for line in lines:
        head = line.split(":", 1)[0]
        out.append(head)
    return out


class Samples(unittest.TestCase):
    def test_a_mainline_kernel_holds_on_tier_1_with_nothing_lost(self):
        self.assertEqual(check(sample("mainline")), ([], []))
        self.assertEqual(check(sample("mainline"), tier=2), ([], []))

    def test_gki_5_10_holds_on_tier_2_and_says_what_kario_loses(self):
        errors, warnings = check(sample("gki-5.10"), tier=2)
        self.assertEqual(errors, [])
        self.assertEqual(names(warnings), ["missing landlock", "fallback cgroup-kill", "missing camera-buffers",
                                           "missing debugfs", "missing rescue-screen"])
        self.assertIn("missing landlock: Linux 5.10.198 < 5.13; CONFIG_SECURITY_LANDLOCK is not set: files are "
                      "guarded by the apps' uids alone", warnings)
        _, warnings = check(without(sample("gki-5.10"), "NF_TABLES"), tier=2)
        self.assertEqual(names(warnings), ["missing landlock", "fallback cgroup-kill", "missing traffic",
                                           "missing camera-buffers", "missing debugfs", "missing rescue-screen"])
        self.assertTrue(any("neither is the VPN's kill switch" in w for w in warnings), warnings)

    def test_gki_5_10_is_not_tier_1(self):
        errors, warnings = check(sample("gki-5.10"), tier=1)
        self.assertEqual(names(errors), ["missing landlock", "missing rescue-screen"])
        self.assertTrue(all(e.endswith("(required on tier 1)") for e in errors), errors)
        self.assertEqual(names(warnings), ["fallback cgroup-kill", "missing camera-buffers", "missing debugfs"])

    def test_gki_defconfig_lacks_what_phone_platform_cfg_adds(self):
        # android12-5.10 to android16-6.12's gki_defconfig turn these off.
        stock = overlay(without(sample("gki-5.10"), *GKI_LEAVES_OFF), GKI_HAS)
        errors, warnings = check(stock, tier=2)
        self.assertEqual(errors, [
            "systemd: CONFIG_DEVTMPFS is not set; CONFIG_FHANDLE is not set: systemd 259 needs it (its README's "
            "kernel options)",
            "sandbox: CONFIG_PID_NS is not set; CONFIG_IPC_NS is not set: the apps' namespaces: without them no app "
            "starts (kernel: missing namespaces)",
            "sandbox: CONFIG_SYSVIPC is not set and CONFIG_POSIX_MQUEUE is not set: the apps' IPC namespace exists "
            "only with SysV IPC or POSIX message queues: without it no app starts (kernel: missing namespaces)",
        ])
        self.assertEqual(names(warnings), ["missing landlock", "missing cgroup-kmem", "missing cgroup-pids",
                                           "fallback psi", "fallback cgroup-kill", "missing traffic",
                                           "missing hotspot", "missing wifi-aead", "missing camera-buffers",
                                           "missing debugfs", "missing rescue-screen"])
        # Kconfig drops what 5.10 does not have; what it has as options of
        # their own comes from the fragments for older kernels.
        platform = {o: v for o, v in fragment("phone-platform.cfg").items() if o != "SECURITY_LANDLOCK"}
        platform.update(fragment("phone-radio.cfg"))
        for name in sorted(set(fragments(version=(5, 10))) - set(fragments())):
            platform.update(fragment(name))
        errors, warnings = check(overlay(stock, platform), tier=2)
        self.assertEqual(errors, [])
        self.assertEqual(names(warnings), ["missing landlock", "missing cgroup-kmem", "fallback psi",
                                           "fallback cgroup-kill", "missing camera-buffers", "missing debugfs",
                                           "missing rescue-screen"])
        # The built-in command line, as a vendor's GKI kernel for Kario has it.
        ack = fragment("gki-android12-5.10.cfg", GKITEST)
        self.assertEqual(check(overlay(stock, {**platform, **ack}), tier=2), check(sample("gki-5.10"), tier=2))

    def test_4_14_is_below_the_floor(self):
        errors, warnings = check(sample("4.14"), tier=2)
        self.assertEqual(errors[0], "version: Linux 4.14.193 is below 5.4, systemd 259's floor: not supported "
                                    "(24-sku-framework.md §8.10)")
        self.assertIn("lockdown", names(errors))
        self.assertIn("fallback old-kernel", names(warnings))

    def test_5_4_to_5_9_is_case_by_case_on_tier_2(self):
        older = {}
        for name in sorted(set(fragments(version=(5, 4))) - set(fragments())):
            older.update(fragment(name))
        text = overlay(at(without(sample("mainline"), "SECURITY_LANDLOCK"), "5.4.200"), older)
        errors, warnings = check(text, tier=2)
        self.assertEqual(errors, [])
        self.assertEqual(warnings[0], "tier 2: Linux 5.4.200: vendor kernels 5.4 to 5.9 are case by case, "
                                      "supported from 5.10 (Android's GKI kernels)")
        self.assertEqual(names(warnings[1:]), ["missing landlock", "fallback clone-into-cgroup",
                                               "fallback cgroup-kill", "fallback old-kernel"])
        _, warnings = check(at(text, "5.10.0"), tier=2)
        self.assertNotIn("tier 2", names(warnings))
        # Tier 1 has no such band: Landlock (5.13) is what it holds 5.4 to.
        errors, warnings = check(text, tier=1)
        self.assertEqual(names(errors), ["missing landlock"])
        self.assertNotIn("tier 2", names(warnings))

    def test_landlock_versions(self):
        _, warnings = check(at(sample("mainline"), "6.6.60"))
        self.assertEqual(names(warnings), ["missing landlock-tcp", "missing landlock-scope"])
        _, warnings = check(at(sample("mainline"), "6.7.0"))
        self.assertEqual(names(warnings), ["missing landlock-scope"])
        _, warnings = check(at(sample("mainline"), "6.12.0"))
        self.assertEqual(warnings, [])


class Options(unittest.TestCase):
    def test_each_required_option_is_an_error(self):
        for opt, part in [("FHANDLE", "systemd"), ("DEVTMPFS", "systemd"), ("CGROUPS", "cgroups"),
                          ("NET_NS", "systemd sandbox"), ("BLK_DEV_INITRD", "initramfs"), ("SECCOMP_FILTER", "sandbox"),
                          ("PID_NS", "sandbox"), ("UTS_NS", "sandbox"), ("DRM", "display"), ("SND_PCM", "sound"),
                          ("POWER_SUPPLY", "battery"), ("SUSPEND", "sleep"), ("RTC_CLASS", "sleep"),
                          ("DM_VERITY", "updates"), ("BLK_DEV_NBD", "updates"), ("SQUASHFS_ZSTD", "updates"),
                          ("USB_CONFIGFS_NCM", "usb"), ("SECURITY_LOCKDOWN_LSM", "lockdown"),
                          ("WIREGUARD", "vpn"), ("MMC_BLOCK", "rescue"), ("PSTORE_RAM", "pstore"),
                          ("FRAMEBUFFER_CONSOLE_DEFERRED_TAKEOVER", "console")]:
            with self.subTest(opt=opt):
                errors, _ = check(without(sample("mainline"), opt), tier=2)
                self.assertEqual(names(errors), part.split())
                self.assertTrue(all(f"CONFIG_{opt} is not set" in e for e in errors), errors)

    def test_memfd_needs_one_of_its_two_options(self):
        self.assertEqual(check(without(sample("mainline"), "MEMFD_CREATE"), tier=2), ([], []))
        errors, _ = check(without(sample("mainline"), "MEMFD_CREATE", "TMPFS"), tier=2)
        self.assertEqual(names(errors), ["memfd"])

    def test_a_module_where_it_must_be_built_in(self):
        errors, _ = check(setting(sample("mainline"), "INPUT_EVDEV", "m"), tier=2)
        self.assertEqual(errors, ["rescue: CONFIG_INPUT_EVDEV is a module, not built in: rescue mode reads its keys "
                                  "and finds USB storage and SD cards before any module loads (phone-kernel.inc)"])
        self.assertEqual(check(setting(sample("mainline"), "DRM", "m")), ([], []))

    def test_values_and_options_that_must_be_off(self):
        errors, _ = check(setting(sample("mainline"), "MODULE_SIG_KEY", '"certs/signing_key.pem"'))
        self.assertEqual(names(errors), ["lockdown"])
        self.assertIn('CONFIG_MODULE_SIG_KEY="certs/signing_key.pem", not "certs/kario-modules.pem"', errors[0])
        errors, _ = check(setting(sample("mainline"), "PANIC_TIMEOUT", "0"))
        self.assertIn("CONFIG_PANIC_TIMEOUT=0, not 5", errors[0])
        errors, _ = check(setting(sample("mainline"), "SYSFS_DEPRECATED", "y"))
        self.assertEqual(errors[0].split(": ")[:2], ["systemd", "CONFIG_SYSFS_DEPRECATED=y"])

    def test_the_console_matters_only_with_fbcon(self):
        text = without(sample("mainline"), "FRAMEBUFFER_CONSOLE", "FRAMEBUFFER_CONSOLE_DEFERRED_TAKEOVER")
        errors, warnings = check(text, tier=2)
        self.assertEqual(errors, [])
        self.assertEqual(names(warnings), ["missing rescue-screen"])

    def test_landlock_built_but_not_started(self):
        text = setting(sample("mainline"), "LSM", '"lockdown,yama,bpf"')
        errors, warnings = check(text, tier=1)
        self.assertEqual(errors, [])
        self.assertEqual(warnings, ['missing landlock: CONFIG_LSM="lockdown,yama,bpf" lacks landlock (unless the '
                                    "command line's lsm= names it): Landlock is built but not enabled at boot: "
                                    "files are guarded by the apps' uids alone"])

    def test_psi(self):
        errors, _ = check(without(sample("mainline"), "PSI"), tier=1)
        self.assertEqual(names(errors), ["fallback psi"])
        _, warnings = check(without(sample("mainline"), "PSI"), tier=2)
        self.assertEqual(names(warnings), ["fallback psi"])
        _, warnings = check(setting(sample("mainline"), "PSI_DEFAULT_DISABLED", "y"), tier=1)
        self.assertEqual(names(warnings), ["fallback psi"])
        self.assertIn("psi=1", warnings[0])

    def test_the_ipc_namespace_needs_sysv_ipc_or_posix_message_queues(self):
        self.assertEqual(check(setting(sample("mainline"), "POSIX_MQUEUE", "y"), tier=1), ([], []))
        text = without(sample("mainline"), "SYSVIPC")
        errors, _ = check(text, tier=2)
        self.assertEqual(errors, ["sandbox: CONFIG_SYSVIPC is not set and CONFIG_POSIX_MQUEUE is not set: the apps' "
                                  "IPC namespace exists only with SysV IPC or POSIX message queues: without it no app "
                                  "starts (kernel: missing namespaces)"])
        self.assertEqual(check(setting(text, "POSIX_MQUEUE", "y"), tier=1), ([], []))

    def test_firewall_modules_that_never_load(self):
        text = setting(setting(sample("mainline"), "STATIC_USERMODEHELPER", "y"), "STATIC_USERMODEHELPER_PATH", '""')
        errors, warnings = check(text, tier=1)
        self.assertEqual(errors, [])
        self.assertEqual(warnings, [
            'missing traffic: CONFIG_NF_CONNTRACK=m and CONFIG_STATIC_USERMODEHELPER=y with '
            'CONFIG_STATIC_USERMODEHELPER_PATH="": the kernel runs nothing to load a module: no per-app firewall '
            "(traffic: off): data usage by network only; Wi-Fi only, background data and the apps' own limits are not "
            "enforced, and neither is the VPN's kill switch",
            'missing hotspot: CONFIG_NF_NAT=m and CONFIG_STATIC_USERMODEHELPER=y with '
            'CONFIG_STATIC_USERMODEHELPER_PATH="": the kernel runs nothing to load a module: the personal hotspot\'s '
            "clients get no connection (hotspot: firewall: …)",
        ])
        # A vendor's helper may run modprobe; built in, nothing needs loading.
        self.assertEqual(check(setting(text, "STATIC_USERMODEHELPER_PATH", '"/system/bin/umh"')), ([], []))
        for o in ("NF_CONNTRACK", "NFT_CT", "NFT_REJECT", "NF_NAT", "NFT_NAT", "NFT_MASQ"):
            text = setting(text, o, "y")
        self.assertEqual(check(text), ([], []))

    def test_nftables_counters_and_object_references_before_they_were_built_in(self):
        def traffic(text):
            return [w.split(": no per-app firewall", 1)[0] for w in check(text, tier=2)[1]
                    if w.startswith("missing traffic")]
        text = without(sample("gki-5.10"), "NFT_COUNTER", "NFT_OBJREF")
        self.assertIn("missing traffic: CONFIG_NFT_COUNTER is not set; CONFIG_NFT_OBJREF is not set: no per-app "
                      "firewall (traffic: off): data usage by network only; Wi-Fi only, background data and the apps' "
                      "own limits are not enforced, and neither is the VPN's kill switch", check(text, tier=2)[1])
        # The image carries no module of theirs.
        self.assertEqual(traffic(setting(setting(text, "NFT_COUNTER", "m"), "NFT_OBJREF", "y")),
                         ["missing traffic: CONFIG_NFT_COUNTER is a module, not built in"])
        # 5.17 builds the counters into nf_tables, 6.2 the object references.
        self.assertEqual(traffic(at(text, "5.16.20")),
                         ["missing traffic: CONFIG_NFT_COUNTER is not set; CONFIG_NFT_OBJREF is not set"])
        self.assertEqual(traffic(at(text, "5.17.0")), ["missing traffic: CONFIG_NFT_OBJREF is not set"])
        self.assertEqual(traffic(at(text, "6.1.100")), ["missing traffic: CONFIG_NFT_OBJREF is not set"])
        self.assertEqual(traffic(at(text, "6.2.0")), [])

    def test_the_built_in_command_line(self):
        cmdline = setting(sample("mainline"), "CMDLINE", '"cgroup_disable=pressure cgroup.memory=nosocket,nokmem"')
        # Without either the boot loader's replaces it.
        self.assertEqual(check(cmdline), ([], []))
        for how in ("CMDLINE_EXTEND", "CMDLINE_FORCE"):
            with self.subTest(how=how):
                errors, warnings = check(setting(cmdline, how, "y"), tier=1)
                self.assertEqual(errors, [
                    f"missing cgroup-kmem: CONFIG_CMDLINE has cgroup.memory=nosocket,nokmem (CONFIG_{how}=y): the "
                    "kernel memory an app takes (page tables, pipe buffers, kernel objects) does not count against "
                    "its memory limit (required on tier 1)",
                    f"fallback psi: CONFIG_CMDLINE has cgroup_disable=pressure (CONFIG_{how}=y): the apps' groups "
                    "have no memory.pressure: an app stalled at its memory limit waits for the kernel's OOM killer "
                    "(required on tier 1)",
                ])
                self.assertEqual(warnings, [])
                _, warnings = check(setting(cmdline, how, "y"), tier=2)
                self.assertEqual(names(warnings), ["missing cgroup-kmem", "fallback psi"])
        text = setting(sample("mainline"), "CMDLINE_EXTEND", "y")
        self.assertEqual(check(setting(text, "CMDLINE", '"cgroup.memory=nosocket kvm-arm.mode=protected"')), ([], []))

    def test_dma_buf_heaps_without_a_heap(self):
        text = without(sample("mainline"), "UDMABUF")
        _, warnings = check(text)
        self.assertEqual(warnings, [
            "missing camera-buffers: CONFIG_DMABUF_HEAPS_SYSTEM is not set and CONFIG_DMABUF_HEAPS_CMA is not set "
            "and CONFIG_UDMABUF is not set: libcamera's software ISP gets no buffers (phone-camerad opens "
            "/dev/dma_heap/* or /dev/udmabuf)"])
        for heap in ("DMABUF_HEAPS_SYSTEM", "DMABUF_HEAPS_CMA"):
            self.assertEqual(check(setting(text, heap, "y")), ([], []))
        _, warnings = check(without(text, "DMABUF_HEAPS"))
        self.assertEqual(names(warnings), ["missing camera-buffers"])
        self.assertIn(": CONFIG_DMABUF_HEAPS is not set; ", warnings[0])

    def test_802_1x_without_aes_gcm(self):
        # android12-5.10's gki_defconfig: "AEAD cipher algorithm not supported by the kernel", iwd said on the emulator.
        for opt in ("CRYPTO_USER_API_AEAD", "CRYPTO_GCM"):
            errors, warnings = check(without(sample("mainline"), opt), tier=1)
            self.assertEqual(errors, [])
            self.assertEqual(names(warnings), ["missing wifi-aead"])
            self.assertIn(f"CONFIG_{opt} is not set: iwd's TLS (802.1X networks) offers CBC cipher suites alone",
                          warnings[0])
        self.assertEqual(check(setting(sample("mainline"), "CRYPTO_USER_API_AEAD", "m")), ([], []))

    def test_hardware_classes_are_warnings_on_either_tier(self):
        text = without(sample("mainline"), "GNSS", "IIO", "UCLAMP_TASK_GROUP", "CFG80211")
        errors, warnings = check(text, tier=1)
        self.assertEqual(errors, [])
        self.assertEqual(names(warnings), ["missing boost", "missing wifi", "missing gnss", "missing light-sensor"])


class Fragments(unittest.TestCase):
    """What the contract needs comes from the fragments phone-kernel.inc
    adds to every kernel, a vendor's too, or from the base configuration
    (BASE)."""

    def test_the_contract_is_set_by_the_fragments_every_kernel_gets(self):
        frags = {}
        for name in fragments():
            frags.update(fragment(name))
        left = {**BASE, **BASE_WARNS}
        self.assertEqual(sorted(set(left) & set(frags)), [], "in a fragment and left to the base configuration")
        base = "# Linux/arm64 6.18.0 Kernel Configuration\n" + "".join(f"CONFIG_{o}={v}\n" for o, v in left.items())
        errors, warnings = check(overlay(base, frags), tier=1)
        lacking = errors + [w for w in warnings if w.startswith(("missing traffic", "missing hotspot",
                                                                 "missing wifi-aead"))]
        self.assertEqual(sorted(set(re.findall(r"CONFIG_(\w+) is not set", " ".join(lacking)))), [])
        self.assertEqual(lacking, [])
        for opt in BASE:
            with self.subTest(opt=opt):
                errors, _ = check(overlay(without(base, opt), frags), tier=1)
                self.assertTrue(errors, f"{opt}: the contract does not need it")
        for opt in BASE_WARNS:
            with self.subTest(opt=opt):
                _, warnings = check(overlay(without(base, opt), frags), tier=1)
                self.assertTrue([w for w in warnings if f"CONFIG_{opt} is not set" in w],
                                f"{opt}: the contract does not ask for it")

    def test_older_kernels_get_what_they_have_as_options_of_their_own(self):
        # Only those: a later kernel has no such options, and kario-bsp's
        # linux-sdm845 (7.1) fails on an item of a fragment not in its .config.
        base = "".join(f"CONFIG_{o}={v}\n" for o, v in BASE.items())
        for version, older in (((5, 10), ["phone-nft-counter.cfg", "phone-nft-objref.cfg"]),
                               ((5, 16), ["phone-nft-counter.cfg", "phone-nft-objref.cfg"]),
                               ((5, 17), ["phone-nft-objref.cfg"]), ((6, 1), ["phone-nft-objref.cfg"]),
                               ((6, 2), []), ((7, 1), [])):
            with self.subTest(version=version):
                self.assertEqual(sorted(set(fragments(version=version)) - set(fragments())), older)
                frags = {}
                for name in fragments(version=version):
                    frags.update(fragment(name))
                text = f"# Linux/arm64 {version[0]}.{version[1]}.0 Kernel Configuration\n" + base
                _, warnings = check(overlay(text, frags), tier=2)
                self.assertEqual([w for w in warnings if w.startswith(("missing traffic", "missing hotspot"))], [])

    def test_phone_qcom_cfg_is_the_qualcomm_boards_own(self):
        platform = fragment("phone-platform.cfg")
        self.assertEqual(sorted(set(fragment("phone-qcom.cfg")) & set(platform)), [])
        self.assertIn("phone-platform.cfg", fragments())
        self.assertNotIn("phone-qcom.cfg", fragments("qemuarm64"))

    def test_the_gki_test_layers_kernel_is_a_vendors(self):
        # yocto/meta-phone-gkitest: what its contract check says is what
        # Kario's fragments make of gki_defconfig, its own only add.
        bb = read(GKITEST, "linux-ack_5.10.bb")
        self.assertRegex(bb, r"(?m)^require recipes-kernel/linux/phone-kernel\.inc$")
        self.assertRegex(bb, r'(?m)^PHONE_KERNEL_TIER = "2"$')
        self.assertRegex(bb, r'(?m)^KBUILD_DEFCONFIG = "gki_defconfig"$')
        ours = re.findall(r"file://([\w.-]+\.cfg)", bb)
        self.assertEqual(ours, ["gki-qemu.cfg", "gki-android12-5.10.cfg"])
        phone = {}
        for name in fragments("qemuarm64", version=(5, 10)):
            phone.update(fragment(name))
        for name in ours:
            self.assertEqual(sorted(set(fragment(name, GKITEST)) & set(phone)), [], name)


class Command(unittest.TestCase):
    def run_main(self, text, *args):
        with tempfile.NamedTemporaryFile("w", suffix=".config", delete=False) as f:
            f.write(text)
        self.addCleanup(os.unlink, f.name)
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            try:
                code = kc.main(["check", f.name, *args])
            except SystemExit as e:
                code = e.code
        return code, out.getvalue().replace(f.name, "CONFIG"), err.getvalue().replace(f.name, "CONFIG")

    def test_exit_status_and_lines(self):
        code, out, _ = self.run_main(sample("mainline"))
        self.assertEqual((code, out), (0, "CONFIG: Linux 6.18.0, tier 1\n"
                                          "0 errors, 0 warnings: the contract holds (24-sku-framework.md §8.10)\n"))
        code, out, _ = self.run_main(sample("gki-5.10"), "--tier", "2")
        self.assertEqual(code, 0)
        self.assertEqual(len([line for line in out.splitlines() if line.startswith("warning: ")]), 5)
        code, out, _ = self.run_main(sample("gki-5.10"))
        self.assertEqual(code, 1)
        self.assertTrue(out.splitlines()[-1].startswith("2 errors, 3 warnings: the contract does not hold"), out)
        code, out, _ = self.run_main(sample("4.14"), "--tier", "2")
        self.assertEqual(code, 1)
        self.assertIn("error: version: Linux 4.14.193 is below 5.4", out)

    def test_the_version(self):
        headless = "\n".join(line for line in sample("mainline").splitlines() if "Kernel Configuration" not in line)
        code, _, err = self.run_main(headless)
        self.assertEqual(code, 2)
        self.assertIn("no version", err)
        code, out, _ = self.run_main(headless, "--version", "6.12")
        self.assertEqual((code, out.splitlines()[0]), (0, "CONFIG: Linux 6.12.0, tier 1"))
        # --version wins over the header (a kernel whose header was not regenerated).
        code, out, _ = self.run_main(sample("mainline"), "--version", "5.3.18")
        self.assertEqual(code, 1)
        self.assertIn("error: version: Linux 5.3.18 is below 5.4", out)
        code, _, err = self.run_main(sample("mainline"), "--version", "six")
        self.assertEqual(code, 2)
        self.assertEqual(kc.Config("# Linux/arm64 7.1.0-rc1 Kernel Configuration\nCONFIG_X=y\n").version, (7, 1, 0))

    def test_require(self):
        self.assertEqual(self.run_main(sample("mainline"), "--require", "")[0], 0)
        code, out, _ = self.run_main(sample("mainline"), "--require", "CONFIG_USB_DUMMY_HCD=y CONFIG_DRM=m",
                                     "--require", "CONFIG_PANIC_TIMEOUT=10")
        self.assertEqual(code, 1)
        self.assertEqual([line for line in out.splitlines() if line.startswith("error: ")], [
            "error: build: CONFIG_USB_DUMMY_HCD is not set: this build needs it besides the contract (--require)",
            "error: build: CONFIG_PANIC_TIMEOUT=5, not 10: this build needs it besides the contract (--require)",
        ])
        self.assertEqual(out.splitlines()[-1], "2 errors, 0 warnings: the contract holds, this build needs more "
                                               "(--require) (24-sku-framework.md §8.10)")
        _, out, _ = self.run_main(without(sample("mainline"), "FHANDLE"), "--require", "CONFIG_USB_DUMMY_HCD=y")
        self.assertEqual(out.splitlines()[-1], "2 errors, 0 warnings: the contract does not hold, this build needs "
                                               "more (--require) (24-sku-framework.md §8.10)")
        code, out, _ = self.run_main(setting(sample("mainline"), "USB_DUMMY_HCD", "m"), "--require",
                                     "CONFIG_USB_DUMMY_HCD=y")
        self.assertIn("error: build: CONFIG_USB_DUMMY_HCD is a module, not built in", out)
        code, _, err = self.run_main(sample("mainline"), "--require", "USB_DUMMY_HCD=y")
        self.assertEqual(code, 2)
        self.assertIn("--require USB_DUMMY_HCD=y: not CONFIG_X=value", err)

    def test_not_a_config(self):
        code, _, err = self.run_main("# Linux/arm64 6.18.0 Kernel Configuration\nhello\n")
        self.assertEqual(code, 2)
        self.assertIn("no CONFIG_ options", err)
        code, _, err = self.run_main(sample("mainline"), "--tier", "3")
        self.assertEqual(code, 2)


class AgreesWithTheCode(unittest.TestCase):
    """The contract says what the Shell and the build say."""

    def test_every_name_the_shell_logs_is_the_contracts(self):
        with open(os.path.join(ROOT, "shell", "kernel.go"), encoding="utf-8") as f:
            logged = set(re.findall(r'\b(?:miss|fall)\("([\w-]+)"', f.read()))
        self.assertGreater(len(logged), 15)
        known = {name for _, name, _, _, _ in kc.DEGRADABLE}
        # Required by the contract: the Shell's name is in the reason.
        required = {name for name in logged if any(f"kernel: missing {name})" in why for _, _, why in kc.REQUIRED)}
        # The developer machine's (no root), and no_new_privs: 3.5, no option.
        exempt = {"uid", "no-new-privs"}
        self.assertEqual(logged - known - required - exempt, set())
        self.assertEqual(required, {"seccomp", "namespaces", "memfd-seal", "cgroups"})
        kinds = {name: kind for kind, name, _, _, _ in kc.DEGRADABLE}
        with open(os.path.join(ROOT, "shell", "kernel.go"), encoding="utf-8") as f:
            for kind, name in re.findall(r'\b(miss|fall)\("([\w-]+)"', f.read()):
                if name in kinds:
                    self.assertEqual(kinds[name], {"miss": "missing", "fall": "fallback"}[kind], name)

    def contract_task(self, text, machine=None, **override):
        """phone-kernel.inc's do_phone_kernel_contract run on a .config of
        text, its variables expanded as bitbake would for machine:
        (exit status, output)."""
        inc = read(LINUX, "phone-kernel.inc")
        body = re.search(r"^do_phone_kernel_contract\(\) \{\n(.*?)\n\}$", inc, re.M | re.S).group(1)
        var = {name: value for name, value in re.findall(r'^(PHONE_KERNEL_\w+) (?:\?\?=|:=) "(.*)"$', inc, re.M)}
        for name, value in re.findall(rf'^(PHONE_KERNEL_\w+):append:{machine} = "(.*)"$', inc, re.M):
            var[name] += value
        var["PHONE_KERNEL_CONTRACT"] = var["PHONE_KERNEL_CONTRACT"].replace("${THISDIR}", LINUX)
        var.update(override)
        with tempfile.TemporaryDirectory() as b:
            with open(os.path.join(b, ".config"), "w", encoding="utf-8") as f:
                f.write(text)
            var["B"] = b
            cmd = re.sub(r"\$\{(\w+)\}", lambda m: var[m.group(1)], body)
            self.assertNotIn("${", cmd)
            r = subprocess.run(["sh", "-e", "-c", cmd], capture_output=True, text=True)
            return r.returncode, r.stdout.replace(b, "B") + r.stderr

    def test_phone_kernel_inc_holds_every_kernel_to_the_contract(self):
        inc = read(LINUX, "phone-kernel.inc")
        self.assertEqual(re.findall(r"^addtask (\w+)(.*)$", inc, re.M),
                         [("phone_kernel_contract", " after do_configure before do_compile")])
        self.assertNotRegex(inc, r"(?m)^python do_phone_")
        # A vendor kernel's recipe sets 2 (24-sku-framework.md §8.10.5).
        self.assertRegex(inc, r'(?m)^PHONE_KERNEL_TIER \?\?= "1"$')
        # The path differs between workspaces: the sstate would not be shared.
        self.assertRegex(inc, r'(?m)^do_phone_kernel_contract\[vardepsexclude\] \+= "PHONE_KERNEL_CONTRACT"$')
        tool = re.search(r'^PHONE_KERNEL_CONTRACT := "\$\{THISDIR\}/(.*)"$', inc, re.M).group(1)
        self.assertEqual(os.path.normpath(os.path.join(LINUX, tool)), os.path.join(HERE, "kernel-contract.py"))

        self.assertEqual(self.contract_task(sample("mainline")),
                         (0, "B/.config: Linux 6.18.0, tier 1\n"
                             "0 errors, 0 warnings: the contract holds (24-sku-framework.md §8.10)\n"))
        code, out = self.contract_task(without(sample("mainline"), "FHANDLE"))
        self.assertEqual(code, 1)
        self.assertIn("error: systemd: CONFIG_FHANDLE is not set: systemd 259 needs it", out)
        code, out = self.contract_task(sample("gki-5.10"))
        self.assertEqual(code, 1)
        self.assertIn("error: missing landlock: ", out)
        code, out = self.contract_task(sample("gki-5.10"), PHONE_KERNEL_TIER="2")
        self.assertEqual(code, 0)
        self.assertIn("B/.config: Linux 5.10.198, tier 2\nwarning: missing landlock: ", out)

    def test_the_emulators_own_needs(self):
        code, out = self.contract_task(sample("mainline"), "qemuarm64")
        self.assertEqual(code, 1)
        self.assertIn("error: build: CONFIG_USB_DUMMY_HCD is not set: this build needs it besides the contract", out)
        self.assertEqual(self.contract_task(setting(sample("mainline"), "USB_DUMMY_HCD", "y"), "qemuarm64")[0], 0)
        # Each is set by a fragment the machine gets.
        inc = read(LINUX, "phone-kernel.inc")
        frags = {}
        for name in fragments("qemuarm64"):
            frags.update(fragment(name))
        for machine, value in re.findall(r'^PHONE_KERNEL_KCONFIG:append:(\w+) = "(.*)"$', inc, re.M):
            self.assertEqual(machine, "qemuarm64")
            for item in value.split():
                opt, want = item[len("CONFIG_"):].split("=", 1)
                self.assertEqual(frags.get(opt), want, item)


if __name__ == "__main__":
    unittest.main()
