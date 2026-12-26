"""Tests of tools/kernel-contract.py on the sample configurations in
tools/testdata/kernel-contract/: a mainline kernel as Kario configures it,
an Android common kernel 5.10 as a vendor's layer would build it (no
Landlock), and a 4.14 vendor kernel below the floor. Also: the fragments
phone-kernel.inc adds to every kernel set what the contract needs and no
test driver (those are the emulator's), and its task holds each kernel's
configuration to it and to every option the recipe's fragments set, its
Kconfig naming what capped one; the emulator's, the QCM6490 phones', the
Qualcomm boards' and the 6T's kernels ask for the hardening items, which
phone-hardening.cfg sets, the others only hear of them, and every image
sets the baseline's sysctls; a kernel with the wireless extensions, a
vendor's GKI kernel,
hears that the apps' sandbox cannot keep their events out;
make kernel-contract holds the kernels a build directory has configured to
today's contract.

    python3 -m unittest tools/kernel_contract_test.py
"""
import contextlib
import importlib.util
import io
import os
import re
import subprocess
import tempfile
import textwrap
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


def check(text, tier=1, **kw):
    return kc.check(kc.Config(text), tier, **kw)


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
# gki_defconfig (Kconfig's defaults, the board's drivers: ALSA's PCM has no
# prompt, the sound card's driver selects it, a module on the QCM6490; the
# services' device policies' BPF in arm64's defconfig too, the QCM6490's),
# and the rescue screen's fbcon over the display's fbdev emulation, which a
# vendor's display may lack (tier 2 then goes without it,
# 24-sku-framework.md §8.10.3).
BASE = {o: "y" for o in ("INOTIFY_USER", "SIGNALFD", "TIMERFD", "EPOLL", "UNIX", "SYSFS", "PROC_FS", "BLK_DEV_INITRD",
                         "TMPFS", "EXT4_FS", "DRM", "POWER_SUPPLY", "RTC_CLASS", "RTC_INTF_SYSFS", "SUSPEND", "PM_SLEEP",
                         "FRAMEBUFFER_CONSOLE", "DRM_FBDEV_EMULATION", "BPF_SYSCALL", "CGROUP_BPF", "SND_PCM")}
# And what it only warns without, left to the base configuration too: on in
# the same three (GCM a module in Nura's sdm845); the modes fscrypt uses
# are what ext4 selects with it (FS_ENCRYPTION_ALGS), AES phone-radio.cfg's.
BASE_WARNS = {"CRYPTO_GCM": "y", "CRYPTO_XTS": "y", "CRYPTO_CTS": "y"}


def read(*path):
    with open(os.path.join(*path), encoding="utf-8") as f:
        return f.read()


def fragment(name, where=LINUX, machine=None, recipe=None):
    """A fragment as bitbake finds it for machine and recipe (in
    filesextrapaths; where's files/ outside LINUX): {option: value},
    without CONFIG_, "n" for "is not set"."""
    dirs = filesextrapaths(machine, recipe) if where == LINUX else ["files"]
    text = read(where, next((d for d in dirs if os.path.exists(os.path.join(where, d, name))), dirs[0]), name)
    return {**dict(re.findall(r"^CONFIG_(\w+)=(.*)$", text, re.M)),
            **{o: "n" for o in re.findall(r"^# CONFIG_(\w+) is not set$", text, re.M)}}


def overlay(text, settings):
    """text with settings merged over it, as a fragment over a base configuration."""
    for opt, value in settings.items():
        text = setting(text, opt, value)
    return text


def appended(machine, name, *files):
    """What files (phone-kernel.inc, linux-yocto_%.bbappend in LINUX)
    append to the variable name for machine, in their order."""
    return "".join(value for f in files
                   for value in re.findall(rf'^{name}:append:{machine} = "(.*)"$', read(LINUX, f), re.M))


# What a recipe requiring phone-kernel.inc reads after it: linux-yocto's
# bbappend (the emulator's and the Qualcomm boards' kernel).
AFTER = {"linux-yocto": ("linux-yocto_%.bbappend",)}


def filesextrapaths(machine=None, recipe=None):
    """The directories (in LINUX) phone-kernel.inc and recipe's bbappend
    put in FILESEXTRAPATHS for machine, the one searched first first."""
    dirs = []
    for f in ("phone-kernel.inc", *AFTER.get(recipe, ())):
        for override, d in re.findall(r'^FILESEXTRAPATHS:prepend(?::([\w-]+))? := "\$\{THISDIR\}/([\w-]+):"$',
                                      read(LINUX, f), re.M):
            if override in ("", machine):
                dirs.insert(0, d)
    return dirs


def fragments(machine=None, version=(6, 18), recipe=None):
    """The fragments phone-kernel.inc adds to every kernel, then those it
    adds to a kernel of version older than their PHONE_KERNEL_BEFORE, then
    those for machine, its own and recipe's bbappend's."""
    inc = read(LINUX, "phone-kernel.inc")
    out = re.findall(r'^SRC_URI \+= "file://(phone-[\w-]+\.cfg)"$', inc, re.M)
    before = re.search(r'^PHONE_KERNEL_BEFORE = "(.*)"$', inc, re.M)
    for v1, v2, name in re.findall(r"(\d+)\.(\d+):(phone-[\w-]+\.cfg)", before.group(1)) if before else ():
        if version < (int(v1), int(v2)):
            out.append(name)
    if machine:
        value = appended(machine, "SRC_URI", "phone-kernel.inc", *AFTER.get(recipe, ()))
        out += [uri[len("file://"):] for uri in value.split()]
    return out


def fragment_arguments(src_uri, unpackdir):
    """phone-kernel.inc's phone_kernel_fragments for a recipe whose SRC_URI
    is src_uri, unpacked in unpackdir."""
    inc = read(LINUX, "phone-kernel.inc")
    found = {}
    exec(re.search(r"^def phone_kernel_fragments\(d\):\n(?:    .*\n)+", inc, re.M).group(0), found)

    class D:
        def getVar(self, name):
            return {"SRC_URI": src_uri, "UNPACKDIR": unpackdir}.get(name)

    return found["phone_kernel_fragments"](D())


def contract_command(machine, thisdir, b, fragments=(), unpackdir="/unpack", s="/src", recipe=None, **override):
    """phone-kernel.inc's do_phone_kernel_contract, its variables expanded as
    bitbake would for machine and recipe (its bbappend's too, AFTER):
    phone-kernel.inc in thisdir, the kernel's build directory b, the
    recipe's fragments (in SRC_URI) unpacked in unpackdir, its source tree
    s."""
    inc = read(LINUX, "phone-kernel.inc")
    body = re.search(r"^do_phone_kernel_contract\(\) \{\n(.*?)\n\}$", inc, re.M | re.S).group(1)
    var = {name: value for name, value in re.findall(r'^(PHONE_KERNEL_\w+|PHONE_CRYPT) (?:\?\?=|:=) "(.*)"$', inc, re.M)}
    for name in list(var):
        var[name] += appended(machine, name, "phone-kernel.inc", *AFTER.get(recipe, ()))
    var["PHONE_KERNEL_CONTRACT"] = var["PHONE_KERNEL_CONTRACT"].replace("${THISDIR}", thisdir)
    var.update(override, B=b, S=s)
    src_uri = " ".join(["git://git.yoctoproject.org/linux-yocto.git;name=machine"] + [f"file://{f}" for f in fragments])
    body = body.replace("${@phone_kernel_fragments(d)}", fragment_arguments(src_uri, unpackdir))
    return re.sub(r"\$\{(\w+)\}", lambda m: var[m.group(1)], body)


# A kernel source tree's Kconfig as far as the tests need it: Linux 6.18's
# LED menus (drivers/leds/Kconfig, drivers/leds/flash/Kconfig) shortened,
# arm64 selecting OF, and an option of x86's that arm64 never reads.
KCONFIG_TREE = {
    "Kconfig": """\
        mainmenu "Linux/$(ARCH) $(KERNELVERSION) Kernel Configuration"

        source "scripts/Kconfig.include"

        source "arch/$(SRCARCH)/Kconfig"

        source "init/Kconfig"

        source "drivers/Kconfig"
        """,
    "scripts/Kconfig.include": """\
        cc-option = $(success,trap "rm -rf .tmp_$$" EXIT; mkdir .tmp_$$; $(CC) -Werror $(1) -c -x c /dev/null)
        """,
    "arch/arm64/Kconfig": """\
        config ARM64
            def_bool y
            select OF
            select ARCH_HAS_X if $(cc-option,-mfoo)
        """,
    "arch/x86/Kconfig": """\
        config X86_ONLY
            bool "Only on x86"
        """,
    "init/Kconfig": """\
        config EXPERT
            bool "Configure standard kernel features (expert users)"

        config COMPILE_TEST
            bool "Compile also drivers which will not load"
            depends on HAS_IOMEM
        """,
    "drivers/Kconfig": """\
        menu "Device Drivers"

        config OF
            bool

        config MFD_SPMI_PMIC
            tristate "Qualcomm SPMI PMICs"
            depends on OF

        source "drivers/leds/Kconfig"

        endmenu
        """,
    "drivers/leds/Kconfig": """\
        # SPDX-License-Identifier: GPL-2.0-only
        menuconfig NEW_LEDS
            bool "LED Support"
            help
              Say Y to enable Linux LED support. The line below is help text,
              not a dependency.
              depends on FOO

        if NEW_LEDS

        config LEDS_CLASS
            tristate "LED Class Support"

        config LEDS_CLASS_FLASH
            tristate "LED Flash Class Support"
            depends on LEDS_CLASS
            help
              This option enables the flash LED sysfs class in /sys/class/leds.

        config LEDS_GPIO
            tristate "LED Support for GPIO connected LEDs"
            depends on LEDS_CLASS && \\
                       GPIOLIB

        config LEDS_TRIGGERS
            bool "LED Trigger support"
            depends on LEDS_CLASS

        config LEDS_TRIGGER_TIMER
            tristate "LED Timer Trigger" if !EXPERT
            depends on LEDS_TRIGGERS
            select LEDS_TIMER_HELPER if LEDS_TRIGGERS

        config LEDS_TIMER_HELPER
            tristate

        comment "Flash and Torch LED drivers"
            depends on LEDS_CLASS_FLASH

        source "drivers/leds/flash/Kconfig"

        endif # NEW_LEDS
        """,
    "drivers/leds/flash/Kconfig": "# SPDX-License-Identifier: GPL-2.0\n\nif LEDS_CLASS_FLASH\n\n"
                                  "config LEDS_QCOM_FLASH\n"
                                  '\ttristate "LED support for flash module inside Qualcomm Technologies, Inc. PMIC"\n'
                                  "\tdepends on MFD_SPMI_PMIC || COMPILE_TEST\n"
                                  "\tdepends on LEDS_CLASS && OF\n"
                                  "\tdepends on V4L2_FLASH_LED_CLASS || !V4L2_FLASH_LED_CLASS\n"
                                  "\tselect REGMAP\n"
                                  "\thelp\n"
                                  "\t  This option enables support for the flash module found in Qualcomm\n"
                                  "\t  Technologies, Inc. PMICs.\n\n"
                                  "endif # LEDS_CLASS_FLASH\n",
}
# The LED options as the QCM6490's .config had them (job
# wt-evalproducts-6d97aa16dd): defconfig leaves LEDS_CLASS_FLASH off.
LEDS = {"ARM64": "y", "OF": "y", "MFD_SPMI_PMIC": "y", "NEW_LEDS": "y", "LEDS_CLASS": "y", "LEDS_TRIGGERS": "y",
        "LEDS_TRIGGER_TIMER": "y", "LEDS_TIMER_HELPER": "y"}


def kernel_tree(root):
    """KCONFIG_TREE written under root; root."""
    for path, text in KCONFIG_TREE.items():
        os.makedirs(os.path.dirname(os.path.join(root, path)), exist_ok=True)
        with open(os.path.join(root, path), "w", encoding="utf-8") as f:
            f.write(textwrap.dedent(text))
    return root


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
                                           "missing debugfs", "missing rescue-screen", "hardening yama",
                                           "sandbox wext"])
        self.assertIn("missing landlock: Linux 5.10.198 < 5.13; CONFIG_SECURITY_LANDLOCK is not set: files are "
                      "guarded by the apps' uids alone", warnings)
        _, warnings = check(without(sample("gki-5.10"), "NF_TABLES"), tier=2)
        self.assertEqual(names(warnings), ["missing landlock", "fallback cgroup-kill", "missing traffic",
                                           "missing camera-buffers", "missing debugfs", "missing rescue-screen",
                                           "hardening yama", "sandbox wext"])
        self.assertTrue(any("neither is the VPN's kill switch" in w for w in warnings), warnings)

    def test_gki_5_10_is_not_tier_1(self):
        errors, warnings = check(sample("gki-5.10"), tier=1)
        self.assertEqual(names(errors), ["missing landlock", "missing rescue-screen"])
        self.assertTrue(all(e.endswith("(required on tier 1)") for e in errors), errors)
        self.assertEqual(names(warnings), ["fallback cgroup-kill", "missing camera-buffers", "missing debugfs",
                                           "hardening yama", "sandbox wext"])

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
            'sandbox: CONFIG_NFT_NAT is not set; CONFIG_NFT_MASQ is not set; CONFIG_NF_NAT=m and '
            'CONFIG_STATIC_USERMODEHELPER=y with CONFIG_STATIC_USERMODEHELPER_PATH="": the kernel runs nothing to load '
            "a module: the apps' own network namespaces (PHONE_APP_NETNS=1) reach the networks only masqueraded as the "
            "phone: without NAT no app that may use the network starts (app network namespaces: …)",
        ])
        self.assertEqual(names(warnings), ["missing landlock", "missing cgroup-kmem", "missing cgroup-pids",
                                           "fallback psi", "fallback cgroup-kill", "missing traffic",
                                           "missing hotspot", "missing wifi-aead", "missing camera-buffers",
                                           "missing debugfs", "missing rescue-screen", "hardening yama",
                                           "sandbox wext"])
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
                                           "missing rescue-screen", "hardening yama", "sandbox wext"])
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
                          ("PID_NS", "sandbox"), ("UTS_NS", "sandbox"), ("IPV6", "appnet"), ("VETH", "appnet vpn"),
                          ("DUMMY", "appnet"),
                          ("NF_NAT", "sandbox"), ("NFT_NAT", "sandbox"), ("NFT_MASQ", "sandbox"),
                          ("DRM", "display"), ("INPUT_EVDEV", "keys"),
                          ("SND_PCM", "sound"),
                          ("POWER_SUPPLY", "battery"), ("SUSPEND", "sleep"), ("RTC_CLASS", "sleep"),
                          ("DM_VERITY", "updates"), ("BLK_DEV_NBD", "updates"), ("SQUASHFS_ZSTD", "updates"),
                          ("USB_CONFIGFS_NCM", "usb"), ("SECURITY_LOCKDOWN_LSM", "lockdown"),
                          ("WIREGUARD", "vpn"), ("MMC_BLOCK", "rescue"), ("EXFAT_FS", "rescue"),
                          ("NLS_CODEPAGE_936", "usb"), ("PSTORE_RAM", "pstore"),
                          ("FRAMEBUFFER_CONSOLE_DEFERRED_TAKEOVER", "console")]:
            with self.subTest(opt=opt):
                errors, _ = check(without(sample("mainline"), opt), tier=2)
                self.assertEqual(names(errors), part.split())
                self.assertTrue(all(f"CONFIG_{opt} is not set" in e for e in errors), errors)

    # PHONE_APP_NETNS=1 (17-app-sandbox.md §4.1): the Shell refuses an app
    # with net whose namespace appnet.Make could not make, and it gives each
    # one IPv6 addresses. Every kernel gets IPv6 built in from
    # phone-platform.cfg: in the QCM6490 phones' linux-yocto 6.18 arm64's
    # defconfig makes it a module, and only linux-yocto's kernel-cache
    # (cfg/net/ipv6.cfg) built it in.
    def test_the_apps_own_network_namespaces(self):
        why = ("each app's own network namespace, a veth pair with IPv4 and IPv6 addresses (appnet.Make): without them "
               "no per-app network namespaces: with PHONE_APP_NETNS=1 apps with net do not start (refusing to start "
               "<app>: its network namespace: …)")
        self.assertEqual(check(without(sample("mainline"), "IPV6"), tier=2),
                         ([f"appnet: CONFIG_IPV6 is not set: {why}"], []))
        self.assertEqual(check(setting(sample("mainline"), "IPV6", "m")),
                         ([f"appnet: CONFIG_IPV6 is a module, not built in: {why}"], []))
        errors, _ = check(setting(sample("mainline"), "VETH", "m"))
        self.assertEqual(names(errors), ["appnet", "vpn"])
        errors, _ = check(setting(sample("mainline"), "DUMMY", "m"))
        self.assertEqual(errors, ["appnet: CONFIG_DUMMY is a module, not built in: the phone's service address for "
                                  "apps in their own network namespaces, their DNS among them, is on a dummy link "
                                  "(appnet.ServiceUp): without it, with PHONE_APP_NETNS=1, apps with net do not start "
                                  "(app network namespaces: the service address …)"])
        self.assertEqual(fragment("phone-platform.cfg")["IPV6"], "y")
        for machine in (None, "qemuarm64", "kario-qcm6490", "kario-qcom"):
            with self.subTest(machine=machine):
                frags = {}
                for name in fragments(machine, recipe="linux-yocto"):
                    frags.update(fragment(name, machine=machine, recipe="linux-yocto"))
                self.assertEqual({o: frags.get(o) for o in ("IPV6", "VETH", "DUMMY")},
                                 {"IPV6": "y", "VETH": "y", "DUMMY": "y"})

    # The Shell mounts USB sticks, FAT and exFAT, FAT with code page 936
    # (27-usb-typec.md §2.1). Every kernel gets them built in from
    # phone-rescue.cfg (the 6T's linux-sdm845 too, whose base, Nura's
    # configuration, has exFAT as a module and no code page 936); a vendor's
    # GKI kernel has them in gki_defconfig (android12-5.10 at 0beac9cd).
    def test_usb_sticks(self):
        errors, _ = check(without(sample("mainline"), "EXFAT_FS"), tier=2)
        self.assertEqual(errors, ["rescue: CONFIG_EXFAT_FS is not set: rescue mode finds USB storage and SD cards, FAT "
                                  "or exFAT, before any module loads (phone-kernel.inc), and the Shell mounts USB "
                                  "sticks of the same two (27-usb-typec.md §2.1)"])
        errors, _ = check(setting(sample("mainline"), "NLS_CODEPAGE_936", "m"), tier=2)
        self.assertEqual(errors, ["usb: CONFIG_NLS_CODEPAGE_936 is a module, not built in: the Shell mounts FAT USB "
                                  "sticks with code page 936, the one Chinese Windows writes short names in: without "
                                  "it no FAT stick mounts (27-usb-typec.md §2.1)"])
        sticks = ("USB_STORAGE", "BLK_DEV_SD", "VFAT_FS", "EXFAT_FS", "NLS", "NLS_CODEPAGE_936", "NLS_ISO8859_1")
        self.assertEqual({o: fragment("phone-rescue.cfg").get(o) for o in sticks}, {o: "y" for o in sticks})
        for machine in (None, "qemuarm64", "kario-qcm6490", "kario-qcom"):
            with self.subTest(machine=machine):
                frags = {}
                for name in fragments(machine, recipe="linux-yocto"):
                    frags.update(fragment(name, machine=machine, recipe="linux-yocto"))
                self.assertEqual({o: frags.get(o) for o in sticks}, {o: "y" for o in sticks})

    def test_memfd_needs_one_of_its_two_options(self):
        self.assertEqual(check(without(sample("mainline"), "MEMFD_CREATE"), tier=2), ([], []))
        errors, _ = check(without(sample("mainline"), "MEMFD_CREATE", "TMPFS"), tier=2)
        self.assertEqual(names(errors), ["memfd"])

    def test_a_module_where_it_must_be_built_in(self):
        errors, _ = check(setting(sample("mainline"), "INPUT_EVDEV", "m"), tier=2)
        self.assertEqual(errors, ["keys: CONFIG_INPUT_EVDEV is a module, not built in: phone-paint reads the keys and "
                                  "the touchscreen through evdev, rescue mode its keys before any module loads "
                                  "(phone-kernel.inc)"])
        errors, _ = check(setting(sample("mainline"), "USB_STORAGE", "m"), tier=2)
        self.assertEqual(errors, ["rescue: CONFIG_USB_STORAGE is a module, not built in: rescue mode finds USB storage "
                                  "and SD cards, FAT or exFAT, before any module loads (phone-kernel.inc), and the "
                                  "Shell mounts USB sticks of the same two (27-usb-typec.md §2.1)"])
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

    def test_lockdown_built_but_not_started(self):
        text = setting(without(sample("mainline"), "SECURITY_LOCKDOWN_LSM_EARLY"), "LSM", '"landlock,yama,bpf"')
        errors, warnings = check(text, tier=2)
        self.assertEqual(errors, ['lockdown: CONFIG_SECURITY_LOCKDOWN_LSM_EARLY is not set and CONFIG_LSM='
                                  '"landlock,yama,bpf" lacks lockdown (unless the command line\'s lsm= names it): '
                                  "lockdown (integrity) and modules signed with the build's key (phone-kernel.inc, "
                                  "phone-lockdown.cfg)"])
        self.assertEqual(warnings, [])
        self.assertEqual(check(setting(text, "SECURITY_LOCKDOWN_LSM_EARLY", "y")), ([], []))
        self.assertEqual(check(setting(text, "LSM", '"landlock,lockdown,yama,bpf"')), ([], []))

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
        # NAT the apps' network namespaces cannot go without.
        self.assertEqual(errors, [
            'sandbox: CONFIG_NF_NAT=m and CONFIG_STATIC_USERMODEHELPER=y with CONFIG_STATIC_USERMODEHELPER_PATH="": '
            "the kernel runs nothing to load a module: the apps' own network namespaces (PHONE_APP_NETNS=1) reach the "
            "networks only masqueraded as the phone: without NAT no app that may use the network starts (app network "
            "namespaces: …)",
        ])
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

    # The services' device policies (17-app-sandbox.md §5.8) are BPF
    # programs on their groups, which systemd skips where the kernel loads
    # none.
    def test_device_policy(self):
        warning = ("missing device-policy: CONFIG_CGROUP_BPF is not set: systemd skips the services' device policies "
                   "(DevicePolicy=, DeviceAllow=; 17-app-sandbox.md §5.8) and starts them all the same: phone-audiod, "
                   "phone-displayd, phone-mediad and the HAL host's services open every device node their users and "
                   "groups may")
        text = without(sample("mainline"), "CGROUP_BPF")
        self.assertEqual(check(text, tier=1), ([warning + " (required on tier 1)"], []))
        self.assertEqual(check(text, tier=2), ([], [warning]))
        # Kconfig drops it with the bpf() system call.
        errors, warnings = check(without(sample("mainline"), "BPF_SYSCALL"), tier=1)
        self.assertEqual((names(errors), warnings), (["missing device-policy"], []))
        self.assertIn(": CONFIG_BPF_SYSCALL is not set: ", errors[0])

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

    # BlueZ makes each connected headset's AVRCP buttons an input device
    # through /dev/uinput (20-audio.md §4.1).
    def test_a_headsets_buttons_need_uinput(self):
        loss = ("a Bluetooth headset's buttons (play, pause, next, previous, volume over AVRCP) do nothing: BlueZ makes "
                "them an input device through uinput (/dev/uinput)")
        warning = f"missing bt-buttons: CONFIG_INPUT_UINPUT is not set: {loss}"
        text = without(sample("mainline"), "INPUT_UINPUT")
        self.assertEqual(check(text, tier=1), ([], [warning]))
        self.assertEqual(check(text, tier=2), ([], [warning]))
        self.assertEqual(check(setting(text, "BT", "m")), ([], [warning]))
        # Without Bluetooth there is no headset to lose.
        _, warnings = check(without(text, "BT"))
        self.assertEqual(names(warnings), ["missing bluetooth"])
        # A module loads as /dev/uinput is opened, unless the kernel runs
        # nothing to load it.
        module = setting(sample("mainline"), "INPUT_UINPUT", "m")
        self.assertEqual(check(module), ([], []))
        static = setting(setting(module, "STATIC_USERMODEHELPER", "y"), "STATIC_USERMODEHELPER_PATH", '""')
        _, warnings = check(static)
        self.assertEqual(names(warnings), ["missing traffic", "missing hotspot", "missing bt-buttons"])
        self.assertEqual(warnings[-1], 'missing bt-buttons: CONFIG_INPUT_UINPUT=m and CONFIG_STATIC_USERMODEHELPER=y '
                                       'with CONFIG_STATIC_USERMODEHELPER_PATH="": the kernel runs nothing to load a '
                                       f"module: {loss}")

    def test_hardware_classes_are_warnings_on_either_tier(self):
        text = without(sample("mainline"), "GNSS", "IIO", "UCLAMP_TASK_GROUP", "CFG80211")
        errors, warnings = check(text, tier=1)
        self.assertEqual(errors, [])
        self.assertEqual(names(warnings), ["missing boost", "missing wifi", "missing gnss", "missing light-sensor"])

    # User data encryption (43-phone-partitions.md §11): a warning on either
    # tier, an error on tier 1 where the board's [storage] crypt is set.
    def test_fscrypt(self):
        text = without(sample("mainline"), "FS_ENCRYPTION")
        warning = ("missing fscrypt: CONFIG_FS_ENCRYPTION is not set: user data cannot be encrypted (fscrypt with "
                   "AES-256-XTS and AES-256-CTS, 43-phone-partitions.md §11): a board whose [storage] crypt is set "
                   "finds its data locked")
        self.assertEqual(check(text, tier=1), ([], [warning]))
        self.assertEqual(check(text, tier=2), ([], [warning]))
        for flag in kc.CRYPT:
            with self.subTest(crypt=flag):
                self.assertEqual(check(text, tier=1, crypt=flag),
                                 ([warning + f" (required on tier 1 with crypt {flag})"], []))
                self.assertEqual(check(text, tier=2, crypt=flag), ([], [warning]))
                self.assertEqual(check(sample("mainline"), tier=1, crypt=flag), ([], []))
                self.assertEqual(check(sample("gki-5.10"), tier=2, crypt=flag), check(sample("gki-5.10"), tier=2))
        # The modes: ext4 selects them with fscrypt; as modules the crypto
        # API loads them.
        for opt in ("CRYPTO_AES", "CRYPTO_XTS", "CRYPTO_CTS"):
            with self.subTest(opt=opt):
                errors, warnings = check(without(sample("mainline"), opt), tier=1, crypt="iv_ino_lblk_64")
                self.assertEqual((names(errors), warnings), (["missing fscrypt"], []))
                self.assertIn(f": CONFIG_{opt} is not set: ", errors[0])
                self.assertEqual(check(setting(sample("mainline"), opt, "m"), crypt="iv_ino_lblk_64"), ([], []))
        errors, _ = check(setting(sample("mainline"), "FS_ENCRYPTION", "m"), crypt="iv_ino_lblk_64")
        self.assertIn("missing fscrypt: CONFIG_FS_ENCRYPTION is a module, not built in: ", errors[0])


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
                                                                 "missing wifi-aead", "missing fscrypt",
                                                                 "missing bt-buttons"))]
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

    # phone-kernel.inc's own Python, with a stand-in for bitbake's d: the
    # fragments PHONE_KERNEL_BEFORE gives a recipe by its version. One whose
    # version does not read (a vendor's PV = "git") got none, unseen, and an
    # older kernel then lacked the counters (traffic is only a warning).
    def test_phone_kernel_before_reads_the_recipes_version(self):
        inc = read(LINUX, "phone-kernel.inc")
        body = textwrap.dedent(re.search(r"^python \(\) \{\n(.*?)^\}$", inc, re.M | re.S).group(1))
        before = re.search(r'^PHONE_KERNEL_BEFORE = "(.*)"$', inc, re.M).group(1)

        class Fatal(Exception):
            pass

        def fatal(msg):
            raise Fatal(msg)

        class D:
            def __init__(self, **v):
                self.v = {"FILE": "/layer/recipes-kernel/linux/linux-x_git.bb", "PHONE_KERNEL_BEFORE": before, **v}

            def getVar(self, name):
                return self.v.get(name)

            def appendVar(self, name, value):
                self.v[name] = self.v.get(name, "") + value

        def added(**v):
            d = D(**v)
            exec(body, {"d": d, "bb": type("bb", (), {"fatal": staticmethod(fatal)})})
            return [uri[len("file://"):] for uri in d.v.get("SRC_URI", "").split()]

        older = ["phone-nft-counter.cfg", "phone-nft-objref.cfg"]
        # The kernels built today: QEMU's linux-yocto, the GKI test layer's
        # linux-ack, the 6T's linux-sdm845 (kario-bsp).
        self.assertEqual(added(LINUX_VERSION="6.18.54", PV="6.18.54+git"), [])
        self.assertEqual(added(LINUX_VERSION="5.10.272", PV="5.10.272+git"), older)
        self.assertEqual(added(LINUX_VERSION="7.1-rc1", PV="7.1~rc1"), [])
        # PV where LINUX_VERSION is unset or does not read.
        self.assertEqual(added(PV="5.15+git"), older)
        self.assertEqual(added(LINUX_VERSION="android13", PV="6.1.75"), older[1:])
        for v in ({"PV": "git"}, {"LINUX_VERSION": "", "PV": "1+git"}, {"LINUX_VERSION": "v5.10", "PV": "git"}):
            with self.subTest(v=v), self.assertRaises(Fatal):
                added(**v)
        with self.assertRaises(Fatal) as e:
            added(PV="git")
        self.assertEqual(str(e.exception), "/layer/recipes-kernel/linux/linux-x_git.bb: neither LINUX_VERSION (None) "
                                           "nor PV ('git') starts with the kernel's version X.Y, which PHONE_KERNEL_BEFORE "
                                           "(phone-kernel.inc) needs: a kernel older than 5.17 or 6.2 gets fragments of "
                                           "its own; set LINUX_VERSION")
        # Nothing to give, nothing to read.
        self.assertEqual(added(PV="git", PHONE_KERNEL_BEFORE=""), [])

    def test_phone_qcom_cfg_is_the_qualcomm_boards_own(self):
        platform = fragment("phone-platform.cfg")
        self.assertEqual(sorted(set(fragment("phone-qcom.cfg")) & set(platform)), [])
        self.assertIn("phone-platform.cfg", fragments())
        self.assertNotIn("phone-qcom.cfg", fragments("qemuarm64"))

    # The kario-qcom boards' linux-yocto on arm64's defconfig had no
    # DMA-BUF heap and no udmabuf (job wt-qcomdmaheap-4bd5a9a06c):
    # libcamera's software ISP got no buffers there. phone-qcom.cfg sets
    # what the QCM6490's and the 6T's fragments in kario-bsp do.
    def test_the_kario_qcom_boards_kernel_has_the_dma_buf_heaps(self):
        heaps = {"DMABUF_HEAPS": "y", "DMABUF_HEAPS_SYSTEM": "y", "DMABUF_HEAPS_CMA": "y", "UDMABUF": "y"}
        frags = {}
        for name in fragments("kario-qcom", recipe="linux-yocto"):
            frags.update(fragment(name, machine="kario-qcom", recipe="linux-yocto"))
        self.assertEqual({o: frags.get(o) for o in heaps}, heaps)
        self.assertEqual({o: v for o, v in fragment("phone-qcom.cfg").items() if o in heaps}, heaps)
        defconfig = without(sample("mainline"), *heaps)
        self.assertEqual(names(check(defconfig)[1]), ["missing camera-buffers"])
        self.assertEqual(check(overlay(defconfig, {o: frags[o] for o in heaps})), ([], []))

    # fscrypt and inline encryption for every kernel, the block layer's
    # fallback for the emulator's (43-phone-partitions.md §11.7). The 6T's
    # .config does not change: in its config.queue only Nura's sdm845
    # defconfig sets these, to the same values, and leaves the fallback off
    # (job wt-datacryptkernel-42b0a3cbed).
    def test_user_data_encryption(self):
        crypt = fragment("phone-crypt.cfg")
        self.assertEqual(crypt, {"FS_ENCRYPTION": "y", "FS_ENCRYPTION_INLINE_CRYPT": "y", "BLK_INLINE_ENCRYPTION": "y"})
        self.assertEqual(fragment("phone-crypt-sim.cfg"), {"BLK_INLINE_ENCRYPTION_FALLBACK": "y"})
        self.assertIn("phone-crypt.cfg", fragments())
        self.assertNotIn("phone-crypt-sim.cfg", fragments())
        self.assertIn("phone-crypt-sim.cfg", fragments("qemuarm64"))
        nura = {"FS_ENCRYPTION": "y", "FS_ENCRYPTION_INLINE_CRYPT": "y", "BLK_INLINE_ENCRYPTION": "y",
                "BLK_INLINE_ENCRYPTION_FALLBACK": "n"}
        self.assertEqual({o: nura[o] for o in crypt}, crypt)
        errors, warnings = check(overlay(without(sample("mainline"), "FS_ENCRYPTION"), crypt), crypt="iv_ino_lblk_64")
        self.assertEqual((errors, warnings), ([], []))

    # zram for every kernel (17-app-sandbox.md §5.1): the SKU's memory tier
    # turns it on (phone-zram.service), so the QCM6490's and the 6T's
    # kernels have it too. QEMU's linux-yocto 6.18.54 had SWAP and none of
    # the rest (wt-evalmemory, 2026-12-16): that .config stops the build.
    def test_zram_in_every_kernel(self):
        zram = fragment("phone-zram.cfg")
        self.assertEqual(zram, {"SWAP": "y", "ZSMALLOC": "y", "ZRAM": "y", "ZRAM_BACKEND_ZSTD": "y",
                                "ZRAM_DEF_COMP_ZSTD": "y", "CRYPTO_ZSTD": "y"})
        for machine in (None, "qemuarm64", "kario-qcom"):
            self.assertIn("phone-zram.cfg", fragments(machine, recipe="linux-yocto"))
        self.assertIn("phone-zram.cfg", fragments(version=(7, 1)))
        with tempfile.TemporaryDirectory() as tmp:
            path = os.path.join(tmp, "phone-zram.cfg")
            with open(path, "w", encoding="utf-8") as f:
                f.write(read(LINUX, "files", "phone-zram.cfg"))
            frags = kc.read_fragments([path])
            before = overlay(sample("mainline"), {"SWAP": "y", **{o: "n" for o in zram if o != "SWAP"}})
            errors, _ = kc.check(kc.Config(before), 1, fragments=frags)
            self.assertEqual(sorted(errors), [f"fragment: CONFIG_{o}=y (phone-zram.cfg) did not land, it is not set"
                                              for o in sorted(zram) if o != "SWAP"])
            errors, _ = kc.check(kc.Config(overlay(sample("mainline"), zram)), 1, fragments=frags)
            self.assertEqual(errors, [])

    # uinput for every kernel: BlueZ makes a headset's AVRCP buttons an
    # input device through it (20-audio.md §4.1). The kernels configured
    # before phone-radio.cfg set it had it built in (job
    # wt-kerneluinput-6c7d8da1c8): the emulator's and the QCM6490 phones'
    # linux-yocto 6.18.54 from kernel-cache's qemuarm64-gfx.cfg, the
    # QCM6490's KMACHINE being qemuarm64, and the 6T's linux-sdm845 from
    # Nura's sdm845 configuration. arm64's defconfig has INPUT_MISC alone:
    # a board with a kernel-cache description of its own would lack it.
    def test_uinput_in_every_kernel(self):
        uinput = {"INPUT_MISC": "y", "INPUT_UINPUT": "y"}
        self.assertEqual({o: fragment("phone-radio.cfg").get(o) for o in uinput}, uinput)
        for machine in (None, "qemuarm64", "kario-qcm6490", "kario-qcom"):
            self.assertIn("phone-radio.cfg", fragments(machine, recipe="linux-yocto"))
        self.assertIn("phone-radio.cfg", fragments(version=(7, 1)))
        with tempfile.TemporaryDirectory() as tmp:
            path = os.path.join(tmp, "phone-radio.cfg")
            with open(path, "w", encoding="utf-8") as f:
                f.write(read(LINUX, "files", "phone-radio.cfg"))
            frags = {o: v for o, v in kc.read_fragments([path]).items() if o[len("CONFIG_"):] in uinput}
            before = without(sample("mainline"), "INPUT_UINPUT")
            errors, warnings = kc.check(kc.Config(before), 1, fragments=frags)
            self.assertEqual(errors, ["fragment: CONFIG_INPUT_UINPUT=y (phone-radio.cfg) did not land, it is not set"])
            self.assertEqual(names(warnings), ["missing bt-buttons"])
            self.assertEqual(kc.check(kc.Config(overlay(before, uinput)), 1, fragments=frags), ([], []))

    def test_fbcons_options_are_phone_console_cfgs_alone(self):
        # Without fbcon (FRAMEBUFFER_CONSOLE, which gki_defconfig leaves
        # off) Kconfig drops these, and the contract task stops the build
        # at each: a kernel without fbcon takes their one fragment out.
        fbcon = ["FONTS", "FONT_8x16", "FONT_TER16x32", "FRAMEBUFFER_CONSOLE_DEFERRED_TAKEOVER"]
        self.assertEqual(sorted(fragment("phone-console.cfg")), fbcon)
        self.assertIn("phone-console.cfg", fragments())
        for name in fragments("qemuarm64", version=(5, 10)):
            if name != "phone-console.cfg":
                self.assertEqual(sorted(set(fragment(name)) & set(fbcon)), [], name)

    def test_the_test_drivers_are_the_emulators_alone(self):
        # vivid makes a camera of its own at every boot, which mediad takes
        # when a phone's sensor fails to probe; no phone has QEMU's sound
        # card. A phone that wants them adds them itself (the 6T, in
        # kario-bsp). The contract's camera holds on every kernel.
        drivers = ("MEDIA_TEST_SUPPORT", "V4L_TEST_DRIVERS", "VIDEO_VIVID", "SND_VIRTIO")
        for machine in (None, "kario-qcom", "qemuarm64"):
            with self.subTest(machine=machine):
                frags = {}
                for name in fragments(machine, recipe="linux-yocto"):
                    frags.update(fragment(name, machine=machine, recipe="linux-yocto"))
                self.assertEqual({o: frags[o] for o in drivers if o in frags},
                                 {o: "y" for o in drivers} if machine == "qemuarm64" else {})
                _, warnings = check(overlay("# Linux/arm64 6.18.0 Kernel Configuration\n", frags), tier=2)
                self.assertNotIn("missing camera", names(warnings))
        # kario-bsp adds phone-qcom.cfg to the Qualcomm machines' kernels.
        self.assertEqual([o for o in drivers if o in fragment("phone-qcom.cfg")], [])
        # The GKI test layer's kernel is a qemuarm64 one and requires the
        # sound card.
        ack = re.search(r'^PHONE_KERNEL_KCONFIG:append = "(.*)"$', read(GKITEST, "linux-ack_5.10.bb"), re.M)
        self.assertIn("CONFIG_SND_VIRTIO=y", ack.group(1).split())

    def test_the_gki_test_layers_kernel_is_a_vendors(self):
        # yocto/meta-phone-gkitest: what its contract check says is what
        # Kario's fragments make of gki_defconfig, its own only add, and
        # fbcon's, which gki_defconfig has not, it leaves out.
        bb = read(GKITEST, "linux-ack_5.10.bb")
        self.assertRegex(bb, r"(?m)^require recipes-kernel/linux/phone-kernel\.inc$")
        self.assertRegex(bb, r'(?m)^PHONE_KERNEL_TIER = "2"$')
        self.assertRegex(bb, r'(?m)^KBUILD_DEFCONFIG = "gki_defconfig"$')
        removed = re.findall(r'^SRC_URI:remove = "file://([\w.-]+\.cfg)"$', bb, re.M)
        self.assertEqual(removed, ["phone-console.cfg"])
        self.assertIsNone(kc.Config(sample("gki-5.10")).get("FRAMEBUFFER_CONSOLE"))
        ours = re.findall(r"file://([\w.-]+\.cfg)", re.sub(r"(?m)^SRC_URI:remove = .*$", "", bb))
        self.assertEqual(ours, ["gki-qemu.cfg", "gki-android12-5.10.cfg"])
        phone = {}
        for name in fragments("qemuarm64", version=(5, 10)):
            if name not in removed:
                phone.update(fragment(name))
        for name in ours:
            self.assertEqual(sorted(set(fragment(name, GKITEST)) & set(phone)), [], name)
        for opt in fragment("phone-console.cfg"):
            self.assertNotIn(opt, phone)


# The hardening options as the kernels were built before
# phone-hardening.cfg: the emulator's linux-yocto 6.18.54 (GCC 15.3) (job
# wt-hardeningqemu-582d9c2db1), and the 6T's linux-sdm845 7.1-rc1 on
# Nura's sdm845 configuration (job wt-hardeningqemu-bbd06a6955); user
# namespaces as both base configurations have them (24-sku-framework.md
# §8.10.2). And the QCM6490 phones' linux-yocto 6.18.54 on arm64's
# defconfig before phone-hardening.cfg (job wt-hardeningqcm6490-ccac55c59a).
QEMU_TODAY = {"RANDOMIZE_BASE": "n", "HARDENED_USERCOPY": "n", "SECURITY_YAMA": "n",
              "LSM": '"landlock,lockdown,yama,loadpin,safesetid,ipe,bpf"', "PROC_KCORE": "y", "KEXEC": "n",
              "KEXEC_FILE": "n", "BPF_SYSCALL": "y", "BPF_UNPRIV_DEFAULT_OFF": "y", "USER_NS": "y",
              "SHADOW_CALL_STACK": "n", "INIT_STACK_ALL_ZERO": "y", "INIT_ON_ALLOC_DEFAULT_ON": "n"}
SDM845_TODAY = {"RANDOMIZE_BASE": "y", "HARDENED_USERCOPY": "n", "SECURITY_YAMA": "y",
                "LSM": '"landlock,lockdown,yama,loadpin,safesetid,selinux,smack,tomoyo,ipe,bpf"', "PROC_KCORE": "n",
                "KEXEC": "y", "KEXEC_FILE": "y", "BPF_SYSCALL": "y", "BPF_UNPRIV_DEFAULT_OFF": "y", "USER_NS": "y",
                "SHADOW_CALL_STACK": "y", "INIT_STACK_ALL_ZERO": "y", "INIT_ON_ALLOC_DEFAULT_ON": "n"}
QCM6490_TODAY = {"RANDOMIZE_BASE": "y", "HARDENED_USERCOPY": "n", "SECURITY_YAMA": "n",
                 "LSM": '"landlock,lockdown,yama,loadpin,safesetid,ipe,bpf"', "PROC_KCORE": "y", "KEXEC": "y",
                 "KEXEC_FILE": "y", "BPF_SYSCALL": "y", "BPF_UNPRIV_DEFAULT_OFF": "y", "USER_NS": "y",
                 "SHADOW_CALL_STACK": "n", "INIT_STACK_ALL_ZERO": "y", "INIT_ON_ALLOC_DEFAULT_ON": "n"}
INIT_ON_ALLOC = ("hardening init-on-alloc: CONFIG_INIT_ON_ALLOC_DEFAULT_ON is not set: memory the kernel allocates "
                 "holds what it held before, unless the command line has init_on_alloc=1")
USER_NS = ("hardening user-ns: CONFIG_USER_NS=y: a process outside Kario's sandboxes (the developer's shell over SSH) "
           "may make a user namespace and hold every capability in it: kernel code otherwise root's alone (nftables, "
           "network devices, the mounts some filesystems allow) is open to it")


def hardening(lines):
    return [line for line in lines if line.startswith("hardening ")]


class Hardening(unittest.TestCase):
    """The kernel's own hardening (24-sku-framework.md §8.10.8): errors on
    tier 1 where the build asks for it (the emulator's, the QCM6490
    phones' and the kario-qcom boards' linux-yocto, the 6T's
    linux-sdm845), warnings elsewhere (the GKI test layer's linux-ack, a
    vendor's kernel)."""

    def test_todays_emulator_kernel_fails_the_check_it_asks_for(self):
        today = overlay(sample("mainline"), QEMU_TODAY)
        errors, warnings = check(today, require=[kc.HARDEN])
        self.assertEqual(names(errors), ["hardening kaslr", "hardening usercopy", "hardening yama", "hardening kcore",
                                         "hardening user-ns", "hardening shadow-call-stack", "hardening init-on-alloc"])
        self.assertEqual(errors[0], "hardening kaslr: CONFIG_RANDOMIZE_BASE is not set: the kernel lies at the same "
                                    "address at every boot: one address that leaks locates all of it (this build "
                                    "asks for it: --require hardening)")
        self.assertIn("hardening kcore: CONFIG_PROC_KCORE=y: /proc/kcore shows root the kernel's memory (this build "
                      "asks for it: --require hardening)", errors)
        self.assertEqual(errors[-1], INIT_ON_ALLOC + " (this build asks for it: --require hardening)")
        self.assertEqual(warnings, [])

    def test_meta_phone_gives_the_fragment_to_each_machines_linux_yocto_alone(self):
        # kernel-yocto puts each FILESEXTRAPATHS directory's checksum into
        # do_kernel_metadata's signature: in phone-kernel.inc's files/, the
        # fragment changed the 6T's kernel (job wt-hardeningqemu-15b36c0885).
        # The 6T's linux-sdm845 takes it in kario-bsp's recipe, from
        # files-hardening/ (kario-bsp's tests/hardening-test.py); from
        # phone-kernel.inc as well it would be taken twice. The kario-qcom
        # boards' takes it after phone-qcom.cfg.
        for machine in ("qemuarm64", "kario-qcm6490", "kario-qcom"):
            self.assertEqual(filesextrapaths(machine, "linux-yocto"), ["files-hardening", "files"], machine)
            self.assertEqual(fragments(machine, recipe="linux-yocto")[-1:], ["phone-hardening.cfg"], machine)
        self.assertEqual(fragments("kario-qcom", recipe="linux-yocto"),
                         fragments() + ["phone-qcom.cfg", "phone-hardening.cfg"])
        for machine, recipe in (("oneplus-fajita", None), ("kario-qcom", None), ("qemuarm64", None),
                                ("kario-qcm6490", None)):
            dirs = filesextrapaths(machine, recipe)
            self.assertEqual(dirs, ["files"], machine)
            self.assertNotIn("phone-hardening.cfg", os.listdir(os.path.join(LINUX, *dirs)), machine)
            self.assertNotIn("phone-hardening.cfg", fragments(machine, recipe=recipe), machine)

    def test_every_image_sets_the_sysctls(self):
        # systemd-conf's package is the machine's: an override would leave
        # the phones' images without them, as before 2026-12-19.
        systemd = os.path.join(ROOT, "yocto", "meta-phone", "recipes-core", "systemd")
        bbappend = read(systemd, "systemd-conf_%.bbappend")
        self.assertNotRegex(bbappend, r"(?m)^\S+:(qemuarm64|kario-qcm6490|oneplus-fajita|kario-qcom)\b")
        self.assertRegex(bbappend, r'(?m)^SRC_URI \+= ".*\bfile://phone-hardening\.conf\b')
        self.assertRegex(bbappend, r"(?m)^\tinstall -D -m0644 \$\{UNPACKDIR\}/phone-hardening\.conf "
                                   r"\$\{D\}\$\{nonarch_libdir\}/sysctl\.d/50-phone-hardening\.conf$")
        self.assertRegex(bbappend, r'(?m)^FILES:\$\{PN\} \+= "\$\{nonarch_libdir\}/sysctl\.d/"$')
        settings = re.findall(r"^(-?)([\w.]+) = (\S+)$", read(systemd, "files", "phone-hardening.conf"), re.M)
        self.assertEqual(settings, [("", "kernel.dmesg_restrict", "1"), ("", "kernel.kptr_restrict", "1"),
                                    ("", "kernel.unprivileged_bpf_disabled", "1"),
                                    ("-", "kernel.yama.ptrace_scope", "1")])

    def test_phone_hardening_cfg_makes_it_hold(self):
        cfg = fragment("phone-hardening.cfg", machine="qemuarm64", recipe="linux-yocto")
        today = overlay(sample("mainline"), QEMU_TODAY)
        self.assertEqual(check(overlay(today, cfg), require=[kc.HARDEN]), ([], []))
        # Each item asked for, whatever the base configuration has.
        worst = overlay(sample("mainline"), {"RANDOMIZE_BASE": "n", "HARDENED_USERCOPY": "n", "SECURITY_YAMA": "n",
                                             "PROC_KCORE": "y", "KEXEC": "y", "KEXEC_FILE": "y",
                                             "BPF_UNPRIV_DEFAULT_OFF": "n", "USER_NS": "y", "SHADOW_CALL_STACK": "n",
                                             "INIT_STACK_ALL_ZERO": "n", "INIT_ON_ALLOC_DEFAULT_ON": "n"})
        errors, _ = check(worst, require=[kc.HARDEN])
        self.assertEqual(names(errors), [f"hardening {name}" for name, _, _ in kc.HARDENING])
        self.assertEqual(check(overlay(worst, cfg), require=[kc.HARDEN]), ([], []))
        # The LSMs started are left to the default.
        self.assertNotIn("LSM", cfg)

    def test_a_kernel_that_does_not_ask_gets_warnings_only(self):
        today = overlay(sample("mainline"), QEMU_TODAY)
        errors, warnings = check(today)
        self.assertEqual(errors, [])
        self.assertEqual(names(warnings), ["hardening kaslr", "hardening usercopy", "hardening yama",
                                           "hardening kcore", "hardening user-ns", "hardening shadow-call-stack",
                                           "hardening init-on-alloc"])
        # The 6T's kernel before it took phone-hardening.cfg: what Nura's
        # configuration leaves out.
        errors, warnings = check(at(overlay(sample("mainline"), SDM845_TODAY), "7.1.0-rc1"))
        self.assertEqual(errors, [])
        self.assertEqual(warnings, [
            "hardening usercopy: CONFIG_HARDENED_USERCOPY is not set: copies between the kernel and a process are not "
            "held to the bounds of the kernel object",
            "hardening kexec: CONFIG_KEXEC=y; CONFIG_KEXEC_FILE=y: root may start another kernel without the boot "
            "loader (lockdown refuses only an unsigned one)",
            USER_NS, INIT_ON_ALLOC])
        # A vendor's kernel hears of them, asking or not (§8.10.8, option A).
        self.assertEqual(check(today, tier=2), check(today))
        self.assertEqual(check(today, tier=2, require=[kc.HARDEN]), check(today))

    def test_the_6ts_kernel_asks_for_it(self):
        # kario-bsp's linux-sdm845 asks since pin-da596a0: Nura's
        # configuration fails it on the four items it leaves out, and the
        # fragment (the one file the emulator's linux-yocto takes) closes them.
        today = at(overlay(sample("mainline"), SDM845_TODAY), "7.1.0-rc1")
        errors, warnings = check(today, require=[kc.HARDEN])
        self.assertEqual((names(errors), warnings), (["hardening usercopy", "hardening kexec", "hardening user-ns",
                                                      "hardening init-on-alloc"], []))
        self.assertEqual(errors[-1], INIT_ON_ALLOC + " (this build asks for it: --require hardening)")
        cfg = fragment("phone-hardening.cfg", machine="qemuarm64", recipe="linux-yocto")
        self.assertEqual(check(overlay(today, cfg), require=[kc.HARDEN]), ([], []))

    def test_what_each_item_reads(self):
        text = sample("mainline")
        # Yama built but not started.
        errors, _ = check(setting(text, "LSM", '"landlock,lockdown,bpf"'), require=[kc.HARDEN])
        self.assertEqual(errors, ['hardening yama: CONFIG_LSM="landlock,lockdown,bpf" lacks yama (unless the command '
                                  "line's lsm= names it): a process may trace any other of its uid and read its memory "
                                  "(Yama's kernel.yama.ptrace_scope) (this build asks for it: --require hardening)"])
        # Either kexec call.
        errors, _ = check(setting(text, "KEXEC_FILE", "y"), require=[kc.HARDEN])
        self.assertEqual(names(errors), ["hardening kexec"])
        # User namespaces, built in (no module of their own).
        self.assertEqual(check(setting(text, "USER_NS", "y"), require=[kc.HARDEN]),
                         ([USER_NS + " (this build asks for it: --require hardening)"], []))
        self.assertEqual(check(setting(text, "USER_NS", "y")), ([], [USER_NS]))
        # Without bpf() nothing to turn off; before 5.13, no such option,
        # the sysctl alone.
        unpriv = setting(text, "BPF_UNPRIV_DEFAULT_OFF", "n")
        self.assertEqual(names(check(unpriv, require=[kc.HARDEN])[0]), ["hardening bpf-unprivileged"])
        errors, warnings = check(without(unpriv, "BPF_SYSCALL"), require=[kc.HARDEN])
        self.assertEqual((hardening(errors + warnings), names(errors), warnings), ([], ["missing device-policy"], []))
        errors, warnings = check(at(unpriv, "5.10.198"), require=[kc.HARDEN])
        self.assertEqual(hardening(errors + warnings), [])
        # init_on_alloc as the others: an error where asked for on tier 1.
        noinit = without(text, "INIT_ON_ALLOC_DEFAULT_ON")
        self.assertEqual(check(noinit, require=[kc.HARDEN]),
                         ([INIT_ON_ALLOC + " (this build asks for it: --require hardening)"], []))
        self.assertEqual(check(noinit), ([], [INIT_ON_ALLOC]))
        self.assertEqual(check(noinit, tier=2, require=[kc.HARDEN]), ([], [INIT_ON_ALLOC]))


WEXT = ("wireless events (SIOCGIWAP with the access point's MAC as the phone associates) reach every app with net on "
        "rtnetlink's link group, which seccomp cannot refuse; only a network namespace of the app's own keeps them out "
        "(17-app-sandbox.md §4.1)")


class SandboxGaps(unittest.TestCase):
    """What the apps' sandbox cannot close on a kernel that has it
    (17-app-sandbox.md §4.1): a warning on either tier, whatever the build
    asks for."""

    def test_wireless_extensions(self):
        # android12-5.10's gki_defconfig turns them on for the vendors'
        # modules (GKI_LEGACY_WEXT_ALLCONFIG).
        gki = sample("gki-5.10")
        errors, warnings = check(gki, tier=2)
        self.assertEqual(errors, [])
        self.assertIn("sandbox wext: CONFIG_WEXT_CORE=y; CONFIG_WIRELESS_EXT=y: " + WEXT, warnings)
        self.assertEqual(check(without(gki, "WEXT_CORE", "WIRELESS_EXT"), tier=2),
                         ([], [w for w in warnings if not w.startswith("sandbox wext: ")]))
        # cfg80211's compatibility, which selects the core: every cfg80211
        # driver's association sends the event.
        text = overlay(sample("mainline"), {"WEXT_CORE": "y", "CFG80211_WEXT": "y"})
        warning = "sandbox wext: CONFIG_WEXT_CORE=y; CONFIG_CFG80211_WEXT=y: " + WEXT
        for tier in (1, 2):
            with self.subTest(tier=tier):
                self.assertEqual(check(text, tier=tier), ([], [warning]))
                self.assertEqual(check(text, tier=tier, require=[kc.HARDEN]), ([], [warning]))
        # cfg80211's compatibility off, as every mainline kernel configured
        # today has it.
        self.assertEqual(check(setting(sample("mainline"), "CFG80211_WEXT", "n")), ([], []))


class Landing(unittest.TestCase):
    """Every option the recipe's fragments set must land in the .config,
    the last fragment setting it winning; the kernel's Kconfig says what
    capped one."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.dir = tmp.name
        self.tree = kernel_tree(os.path.join(self.dir, "src"))

    def landing(self, settings, *frags, tier=1, kconfig=True):
        """check on the mainline sample with LEDS and settings over it, the
        fragments ((name, text), in their order) given; with KCONFIG_TREE."""
        paths = []
        for name, text in frags:
            paths.append(os.path.join(self.dir, name))
            with open(paths[-1], "w", encoding="utf-8") as f:
                f.write(text)
        cfg = kc.Config(overlay(sample("mainline"), {**LEDS, **settings}))
        return kc.check(cfg, tier, fragments=kc.read_fragments(paths), kconfig=self.tree if kconfig else None)

    def why(self, settings, line):
        errors, _ = self.landing(settings, ("f.cfg", line + "\n"))
        self.assertEqual(len(errors), 1, errors)
        return errors[0].split(" did not land, ", 1)[1]

    def test_a_module_the_config_lacks(self):
        flash = ("phone-qcm6490.cfg", "CONFIG_LEDS_QCOM_FLASH=m\n")
        self.assertEqual(self.landing({}, flash, kconfig=False),
                         (["fragment: CONFIG_LEDS_QCOM_FLASH=m (phone-qcm6490.cfg) did not land, it is not set"], []))
        self.assertEqual(self.landing({}, flash), (["fragment: CONFIG_LEDS_QCOM_FLASH=m (phone-qcm6490.cfg) did not "
                                                    "land, it is not set: depends on LEDS_CLASS_FLASH [=n]"], []))
        both = ("phone-qcm6490.cfg", "CONFIG_LEDS_CLASS_FLASH=m\nCONFIG_LEDS_QCOM_FLASH=m\n")
        self.assertEqual(self.landing({"LEDS_CLASS_FLASH": "m", "LEDS_QCOM_FLASH": "m"}, both), ([], []))

    def test_built_in_where_the_config_has_a_module(self):
        self.assertEqual(self.landing({"DRM": "m"}, ("phone-x.cfg", "CONFIG_DRM=y\n"), kconfig=False),
                         (["fragment: CONFIG_DRM=y (phone-x.cfg) did not land, it is a module"], []))
        errors, _ = self.landing({"LEDS_CLASS": "m", "LEDS_CLASS_FLASH": "m", "LEDS_QCOM_FLASH": "m"},
                                 ("phone-qcm6490.cfg", "CONFIG_LEDS_QCOM_FLASH=y\n"))
        self.assertEqual(errors, ["fragment: CONFIG_LEDS_QCOM_FLASH=y (phone-qcm6490.cfg) did not land, it is a "
                                  "module: depends on LEDS_CLASS_FLASH [=m]; depends on LEDS_CLASS [=m] && OF [=y]"])
        # A module may land built in, as --require's =m.
        self.assertEqual(self.landing({}, ("phone-x.cfg", "CONFIG_DRM=m\n")), ([], []))

    def test_not_set_against_unset_is_fine(self):
        off = ("phone-x.cfg", "# CONFIG_LEDS_QCOM_FLASH is not set\n")
        self.assertEqual(self.landing({}, off), ([], []))
        self.assertEqual(self.landing({"LEDS_QCOM_FLASH": "n"}, off), ([], []))
        self.assertEqual(self.landing({}, ("phone-x.cfg", "CONFIG_LEDS_QCOM_FLASH=n\n")), ([], []))
        errors, _ = self.landing({}, ("phone-x.cfg", "# CONFIG_LEDS_TIMER_HELPER is not set\n"))
        self.assertEqual(errors, ["fragment: CONFIG_LEDS_TIMER_HELPER=n (phone-x.cfg) did not land, it is built in: "
                                  "selected by LEDS_TRIGGER_TIMER [=y]"])

    def test_other_values_exactly(self):
        errors, _ = self.landing({}, ("phone-pstore.cfg", "CONFIG_PANIC_TIMEOUT=10\n"), kconfig=False)
        self.assertEqual(errors, ["fragment: CONFIG_PANIC_TIMEOUT=10 (phone-pstore.cfg) did not land, it is 5"])
        lsm = 'CONFIG_LSM="landlock,lockdown,yama,loadpin,safesetid,bpf"\n'
        self.assertEqual(self.landing({}, ("phone-lsm.cfg", lsm)), ([], []))
        errors, _ = self.landing({}, ("phone-lsm.cfg", lsm.replace("loadpin,", "")), kconfig=False)
        self.assertEqual(errors, ['fragment: CONFIG_LSM="landlock,lockdown,yama,safesetid,bpf" (phone-lsm.cfg) did not '
                                  'land, it is "landlock,lockdown,yama,loadpin,safesetid,bpf"'])

    def test_the_sound_fragment_lands_where_the_sound_card_is_a_module(self):
        # The QCM6490's: its sound card's drivers select PCM and the timer
        # as modules, and no fragment can raise an option without a prompt.
        cfg = kc.Config(overlay(sample("mainline"), {"SND_PCM": "m", "SND_TIMER": "m"}))
        path = os.path.join(LINUX, "files", "phone-sound.cfg")
        errors, _ = kc.check(cfg, 1, fragments=kc.read_fragments([path]))
        self.assertEqual([e for e in errors if e.startswith("fragment:")], [])

    def test_the_last_fragment_setting_an_option_wins(self):
        # The QCM6490's: phone-qcom.cfg's module, raised by the machine's own.
        first = ("phone-qcom.cfg", "CONFIG_DRM_PANEL_SITRONIX_ST7701=m\n")
        last = ("phone-qcm6490.cfg", "CONFIG_DRM_PANEL_SITRONIX_ST7701=y\n")
        self.assertEqual(self.landing({"DRM_PANEL_SITRONIX_ST7701": "y"}, first, last), ([], []))
        errors, _ = self.landing({"DRM_PANEL_SITRONIX_ST7701": "m"}, first, last, kconfig=False)
        self.assertEqual(errors, ["fragment: CONFIG_DRM_PANEL_SITRONIX_ST7701=y (phone-qcm6490.cfg) did not land, it "
                                  "is a module"])
        on, off = ("a.cfg", "CONFIG_LEDS_GPIO=m\n"), ("b.cfg", "# CONFIG_LEDS_GPIO is not set\n")
        self.assertEqual(self.landing({}, on, off), ([], []))
        errors, _ = self.landing({}, off, on, kconfig=False)
        self.assertEqual(errors, ["fragment: CONFIG_LEDS_GPIO=m (a.cfg) did not land, it is not set"])

    def test_what_kconfig_capped_a_value_with(self):
        self.assertEqual(self.why({"MFD_SPMI_PMIC": "n"}, "CONFIG_LEDS_QCOM_FLASH=m"),
                         "it is not set: depends on LEDS_CLASS_FLASH [=n]; depends on MFD_SPMI_PMIC [=n] || "
                         "COMPILE_TEST [=n]")
        # A dependency over two lines; a help text's words are none.
        self.assertEqual(self.why({}, "CONFIG_LEDS_GPIO=y"), "it is not set: depends on LEDS_CLASS [=y] && GPIOLIB [=n]")
        self.assertEqual(self.why({"NEW_LEDS": "n"}, "CONFIG_NEW_LEDS=y"), "it is not set")
        # A bool whose dependency is a module can be built in; it has no m.
        self.assertEqual(self.why({"LEDS_CLASS": "m", "LEDS_TRIGGERS": "n"}, "CONFIG_LEDS_TRIGGERS=y"), "it is not set")
        self.assertEqual(self.why({"LEDS_TRIGGERS": "n"}, "CONFIG_LEDS_TRIGGERS=m"), "it is not set: a bool has no m")
        self.assertEqual(self.why({"EXPERT": "y", "LEDS_TRIGGER_TIMER": "n"}, "CONFIG_LEDS_TRIGGER_TIMER=y"),
                         "it is not set: its prompt shows only if !EXPERT [=y]")
        # As NAMESPACES (bool "Namespaces support" if EXPERT, default y).
        self.assertEqual(self.why({"EXPERT": "y"}, "# CONFIG_LEDS_TRIGGER_TIMER is not set"),
                         "it is built in: its prompt shows only if !EXPERT [=y]")
        self.assertEqual(self.why({"LEDS_TRIGGER_TIMER": "n", "LEDS_TIMER_HELPER": "n"}, "CONFIG_LEDS_TIMER_HELPER=y"),
                         "it is not set: it has no prompt: only a select or its default sets it")
        self.assertEqual(self.why({}, "# CONFIG_OF is not set"), "it is built in: selected by ARM64 [=y]")

    def test_an_option_the_kernel_does_not_have(self):
        frag = ("phone-platform.cfg", "CONFIG_X86_ONLY=y\n")
        line = ("fragment: CONFIG_X86_ONLY=y (phone-platform.cfg) did not land, it is not set: not an option of this "
                "kernel (no config X86_ONLY in its Kconfig)")
        self.assertEqual(self.landing({}, frag), ([line], []))
        # A vendor's kernel older than what Kario's fragments set (Landlock
        # on 5.10): the contract says what is lost.
        self.assertEqual(self.landing({}, frag, tier=2), ([], [line]))
        errors, _ = self.landing({}, frag, tier=2, kconfig=False)
        self.assertEqual(errors, ["fragment: CONFIG_X86_ONLY=y (phone-platform.cfg) did not land, it is not set"])

    def test_kconfig_is_read_only_where_a_value_did_not_land(self):
        cfg = kc.Config(overlay(sample("mainline"), LEDS))
        lines, note = kc.landing(cfg, {"CONFIG_LEDS_QCOM_FLASH": ("m", "phone-qcm6490.cfg")}, self.dir)
        self.assertEqual(lines, [("fragment: CONFIG_LEDS_QCOM_FLASH=m (phone-qcm6490.cfg) did not land, it is not set",
                                  False)])
        self.assertEqual(note, f"fragment: {self.dir}: no Kconfig there: what capped each value is not named "
                               "(--kconfig)")
        self.assertEqual(kc.landing(cfg, {"CONFIG_DRM": ("y", "a.cfg")}, self.dir), ([], None))

    def test_kconfig_expressions(self):
        cfg = kc.Config('CONFIG_A=y\nCONFIG_B=m\nCONFIG_S="abc"\nCONFIG_N=5\n')
        for expr, value in (("A", 2), ("B", 1), ("C", 0), ("!B", 1), ("A && B", 1), ("C || B", 1), ("!(A && C)", 2),
                            ('S = "abc"', 2), ('S != "abc"', 0), ("N >= 5", 2), ("N < 0x4", 0), ("B = m", 2),
                            ("y", 2), ("A && $(cc-option,-mfoo)", None), ("A &&", None), ("(A", None)):
            with self.subTest(expr=expr):
                self.assertEqual(kc.evaluate(expr, cfg), value)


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
        self.assertEqual(len([line for line in out.splitlines() if line.startswith("warning: ")]), 7)
        code, out, _ = self.run_main(sample("gki-5.10"))
        self.assertEqual(code, 1)
        self.assertTrue(out.splitlines()[-1].startswith("2 errors, 5 warnings: the contract does not hold"), out)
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

    def test_require_hardening(self):
        today = setting(overlay(sample("mainline"), QEMU_TODAY), "USB_DUMMY_HCD", "y")
        code, out, _ = self.run_main(today, "--require", " CONFIG_USB_DUMMY_HCD=y hardening")
        self.assertEqual(code, 1)
        self.assertEqual(len(re.findall(r"(?m)^error: hardening ", out)), 7)
        self.assertEqual(out.splitlines()[-1], "7 errors, 0 warnings: the contract holds, this build needs more "
                                               "(--require) (24-sku-framework.md §8.10)")
        code, out, _ = self.run_main(today, "--require", "CONFIG_USB_DUMMY_HCD=y")
        self.assertEqual((code, out.splitlines()[-1]), (0, "0 errors, 7 warnings: the contract holds "
                                                           "(24-sku-framework.md §8.10)"))
        code, _, err = self.run_main(today, "--require", "hardened")
        self.assertEqual(code, 2)
        self.assertIn("--require hardened: not CONFIG_X=value or hardening", err)

    def test_crypt(self):
        text = without(sample("mainline"), "FS_ENCRYPTION")
        code, out, _ = self.run_main(text, "--crypt", "iv_ino_lblk_64")
        self.assertEqual(code, 1)
        self.assertEqual(out.splitlines()[0], "CONFIG: Linux 6.18.0, tier 1, crypt iv_ino_lblk_64")
        self.assertTrue(out.splitlines()[1].startswith("error: missing fscrypt: CONFIG_FS_ENCRYPTION is not set: "), out)
        self.assertTrue(out.splitlines()[1].endswith(" (required on tier 1 with crypt iv_ino_lblk_64)"), out)
        self.assertEqual(out.splitlines()[-1], "1 errors, 0 warnings: the contract does not hold (24-sku-framework.md §8.10)")
        for args in (("--crypt", ""), ("--tier", "2", "--crypt", "iv_ino_lblk_32"), ()):
            with self.subTest(args=args):
                code, out, _ = self.run_main(text, *args)
                self.assertEqual(code, 0)
                self.assertTrue(out.splitlines()[1].startswith("warning: missing fscrypt: "), out)
        self.assertEqual(self.run_main(sample("mainline"), "--crypt", "iv_ino_lblk_32")[0], 0)
        # The board file's spelling, not the kernel's flag.
        code, _, err = self.run_main(sample("mainline"), "--crypt", "IV_INO_LBLK_64")
        self.assertEqual(code, 2)
        self.assertIn("argument --crypt: invalid choice: 'IV_INO_LBLK_64'", err)

    def test_fragments(self):
        with tempfile.TemporaryDirectory() as d:
            tree = kernel_tree(os.path.join(d, "src"))
            args = []
            for name, text in (("phone-platform.cfg", "CONFIG_FHANDLE=y\n# CONFIG_LEDS_QCOM_FLASH is not set\n"),
                               ("phone-qcm6490.cfg", "CONFIG_LEDS_QCOM_FLASH=m\n")):
                args += ["--fragment", os.path.join(d, name)]
                with open(args[-1], "w", encoding="utf-8") as f:
                    f.write(text)
            text = overlay(sample("mainline"), LEDS)
            code, out, _ = self.run_main(text, *args, "--kconfig", tree)
            self.assertEqual((code, out.splitlines()[1:]), (1, [
                "error: fragment: CONFIG_LEDS_QCOM_FLASH=m (phone-qcm6490.cfg) did not land, it is not set: depends on "
                "LEDS_CLASS_FLASH [=n]",
                "1 errors, 0 warnings: the contract holds, this build needs more (its fragments) "
                "(24-sku-framework.md §8.10)"]))
            code, out, _ = self.run_main(text, *args, "--require", "CONFIG_USB_DUMMY_HCD=y")
            self.assertEqual(out.splitlines()[-1], "2 errors, 0 warnings: the contract holds, this build needs more "
                                                   "(--require, its fragments) (24-sku-framework.md §8.10)")
            self.assertEqual(self.run_main(text, *args[:2], "--kconfig", tree)[0], 0)
            code, _, err = self.run_main(text, "--fragment", os.path.join(d, "gone.cfg"))
            self.assertEqual(code, 2)
            self.assertIn("gone.cfg", err)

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

    def contract_task(self, text, machine=None, fragments=(), tree=False, recipe=None, **override):
        """phone-kernel.inc's do_phone_kernel_contract run on a .config of
        text, its variables expanded as bitbake would for machine and
        recipe, the recipe's SRC_URI listing fragments ((name, text)),
        unpacked; tree: its source tree KCONFIG_TREE's: (exit status,
        output)."""
        with tempfile.TemporaryDirectory() as b:
            with open(os.path.join(b, ".config"), "w", encoding="utf-8") as f:
                f.write(text)
            unpack = os.path.join(b, "sources")
            os.makedirs(unpack)
            for name, body in fragments:
                with open(os.path.join(unpack, name), "w", encoding="utf-8") as f:
                    f.write(body)
            s = kernel_tree(os.path.join(b, "src")) if tree else "/src"
            cmd = contract_command(machine, LINUX, b, [name for name, _ in fragments], unpack, s, recipe, **override)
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

    # The board's [storage] crypt, which tools/sku.py writes into the SKU's
    # kas file as PHONE_CRYPT (none today).
    def test_the_boards_crypt(self):
        inc = read(LINUX, "phone-kernel.inc")
        self.assertRegex(inc, r'(?m)^PHONE_CRYPT \?\?= ""$')
        text = without(sample("mainline"), "FS_ENCRYPTION")
        code, out = self.contract_task(text)
        self.assertEqual(code, 0)
        self.assertIn("\nwarning: missing fscrypt: CONFIG_FS_ENCRYPTION is not set: ", out)
        code, out = self.contract_task(text, PHONE_CRYPT="iv_ino_lblk_64")
        self.assertEqual(code, 1)
        self.assertTrue(out.startswith("B/.config: Linux 6.18.0, tier 1, crypt iv_ino_lblk_64\n"
                                       "error: missing fscrypt: CONFIG_FS_ENCRYPTION is not set: "), out)
        self.assertEqual(self.contract_task(sample("mainline"), PHONE_CRYPT="iv_ino_lblk_64")[0], 0)
        code, out = self.contract_task(text, PHONE_CRYPT="iv_ino_lblk_32", PHONE_KERNEL_TIER="2")
        self.assertEqual(code, 0)
        self.assertIn("\nwarning: missing fscrypt: ", out)

    def test_the_emulators_own_needs(self):
        code, out = self.contract_task(sample("mainline"), "qemuarm64")
        self.assertEqual(code, 1)
        self.assertIn("error: build: CONFIG_USB_DUMMY_HCD is not set: this build needs it besides the contract", out)
        self.assertEqual(self.contract_task(setting(sample("mainline"), "USB_DUMMY_HCD", "y"), "qemuarm64")[0], 0)
        # Each is set by a fragment the machine gets; the hardening items
        # by phone-hardening.cfg (Hardening), which its linux-yocto alone
        # gets.
        frags = {}
        for name in fragments("qemuarm64", recipe="linux-yocto"):
            frags.update(fragment(name, machine="qemuarm64", recipe="linux-yocto"))
        items = {}
        for f in ("phone-kernel.inc", *AFTER["linux-yocto"]):
            for machine, value in re.findall(r'^PHONE_KERNEL_KCONFIG:append:([\w-]+) = "(.*)"$', read(LINUX, f), re.M):
                items.setdefault(machine, []).extend(value.split())
        # The QCM6490's own needs are its machine's (kario-bsp).
        self.assertEqual(items, {"qemuarm64": ["CONFIG_USB_DUMMY_HCD=y", kc.HARDEN], "kario-qcm6490": [kc.HARDEN],
                                 "kario-qcom": [kc.HARDEN]})
        items = items["qemuarm64"]
        for item in items[:-1]:
            opt, want = item[len("CONFIG_"):].split("=", 1)
            self.assertEqual(frags.get(opt), want, item)
        self.assertEqual(fragments("qemuarm64", recipe="linux-yocto"), fragments("qemuarm64") + ["phone-hardening.cfg"])

    def test_the_emulators_kernel_asks_for_the_hardening(self):
        # linux-yocto on qemuarm64 as configured before phone-hardening.cfg.
        today = setting(overlay(sample("mainline"), QEMU_TODAY), "USB_DUMMY_HCD", "y")
        code, out = self.contract_task(today, "qemuarm64", recipe="linux-yocto")
        self.assertEqual(code, 1)
        self.assertIn("\nerror: hardening kaslr: CONFIG_RANDOMIZE_BASE is not set: ", out)
        self.assertEqual(out.splitlines()[-1], "7 errors, 0 warnings: the contract holds, this build needs more "
                                               "(--require) (24-sku-framework.md §8.10)")
        # With the fragment in SRC_URI, each of its values landed.
        frag = ("phone-hardening.cfg", read(LINUX, "files-hardening", "phone-hardening.cfg"))
        cfg = fragment("phone-hardening.cfg", machine="qemuarm64", recipe="linux-yocto")
        code, out = self.contract_task(overlay(today, cfg), "qemuarm64", fragments=[frag], recipe="linux-yocto")
        self.assertEqual((code, out.splitlines()[1:]), (0, ["0 errors, 0 warnings: the contract holds "
                                                            "(24-sku-framework.md §8.10)"]))
        # The GKI test layer's linux-ack on the same machine: warnings only.
        code, out = self.contract_task(today, "qemuarm64")
        self.assertEqual((code, len(re.findall(r"(?m)^warning: hardening ", out))), (0, 7))

    def test_the_6ts_kernel_asks_for_the_hardening(self):
        # kario-bsp's linux-sdm845 (7.1-rc1 on Nura's sdm845 configuration)
        # as configured before it took phone-hardening.cfg. Its own recipe
        # asks (PHONE_KERNEL_KCONFIG:append = " hardening", kario-bsp's
        # pin-da596a0) and takes the fragment last, not meta-phone's files.
        today = at(overlay(sample("mainline"), SDM845_TODAY), "7.1.0-rc1")
        asks = {"PHONE_KERNEL_KCONFIG": " " + kc.HARDEN}
        code, out = self.contract_task(today, "oneplus-fajita", **asks)
        self.assertEqual(code, 1)
        self.assertEqual(re.findall(r"(?m)^error: (hardening [\w-]+): ", out),
                         ["hardening usercopy", "hardening kexec", "hardening user-ns", "hardening init-on-alloc"])
        self.assertEqual(out.splitlines()[-1], "4 errors, 0 warnings: the contract holds, this build needs more "
                                               "(--require) (24-sku-framework.md §8.10)")
        # With the fragment in SRC_URI, each of its values landed.
        frag = ("phone-hardening.cfg", read(LINUX, "files-hardening", "phone-hardening.cfg"))
        cfg = fragment("phone-hardening.cfg", machine="qemuarm64", recipe="linux-yocto")
        code, out = self.contract_task(overlay(today, cfg), "oneplus-fajita", fragments=[frag], **asks)
        self.assertEqual((code, out.splitlines()[1:]), (0, ["0 errors, 0 warnings: the contract holds "
                                                            "(24-sku-framework.md §8.10)"]))
        # Without its recipe's line it only heard of them.
        code, out = self.contract_task(today, "oneplus-fajita")
        self.assertEqual((code, out.splitlines()[-1]), (0, "0 errors, 4 warnings: the contract holds "
                                                           "(24-sku-framework.md §8.10)"))

    def test_the_qcm6490s_kernel_asks_for_the_hardening(self):
        # kario-bsp's kario-qcm6490 (the reference phones): linux-yocto on
        # arm64's defconfig as configured before
        # phone-hardening.cfg, kexec_file_load starting an unsigned kernel
        # past lockdown; the machine's own needs (kario-bsp's
        # PHONE_KERNEL_KCONFIG) left out.
        today = overlay(sample("mainline"), QCM6490_TODAY)
        code, out = self.contract_task(today, "kario-qcm6490", recipe="linux-yocto")
        self.assertEqual(code, 1)
        self.assertEqual(re.findall(r"(?m)^error: (hardening [\w-]+): ", out),
                         ["hardening usercopy", "hardening yama", "hardening kcore", "hardening kexec",
                          "hardening user-ns", "hardening shadow-call-stack", "hardening init-on-alloc"])
        self.assertIn("\nerror: hardening kexec: CONFIG_KEXEC=y; CONFIG_KEXEC_FILE=y: root may start another kernel "
                      "without the boot loader (lockdown refuses only an unsigned one) (this build asks for it: "
                      "--require hardening)\n", out)
        self.assertEqual(out.splitlines()[-1], "7 errors, 0 warnings: the contract holds, this build needs more "
                                               "(--require) (24-sku-framework.md §8.10)")
        # With the fragment in SRC_URI, each of its values landed.
        self.assertEqual(fragments("kario-qcm6490", recipe="linux-yocto"), fragments() + ["phone-hardening.cfg"])
        frag = ("phone-hardening.cfg", read(LINUX, "files-hardening", "phone-hardening.cfg"))
        cfg = fragment("phone-hardening.cfg", machine="kario-qcm6490", recipe="linux-yocto")
        code, out = self.contract_task(overlay(today, cfg), "kario-qcm6490", fragments=[frag], recipe="linux-yocto")
        self.assertEqual((code, out.splitlines()[1:]), (0, ["0 errors, 0 warnings: the contract holds "
                                                            "(24-sku-framework.md §8.10)"]))
        # Without meta-phone's bbappend's lines it only heard of them.
        code, out = self.contract_task(today, "kario-qcm6490")
        self.assertEqual((code, len(re.findall(r"(?m)^warning: hardening ", out))), (0, 7))

    def test_the_kario_qcom_boards_kernel_asks_for_the_hardening(self):
        # The kario-qcom boards (F(x)tec Pro1 X, OnePlus Nord N100):
        # linux-yocto on arm64's defconfig and phone-qcom.cfg as configured
        # before phone-hardening.cfg, with the QCM6490's hardening values
        # (job wt-hardeningqcom-1d4c6192b1): no Yama, /proc/kcore, user
        # namespaces, kexec_file_load starting an unsigned kernel past
        # lockdown.
        today = overlay(sample("mainline"), QCM6490_TODAY)
        code, out = self.contract_task(today, "kario-qcom", recipe="linux-yocto")
        self.assertEqual(code, 1)
        self.assertEqual(re.findall(r"(?m)^error: (hardening [\w-]+): ", out),
                         ["hardening usercopy", "hardening yama", "hardening kcore", "hardening kexec",
                          "hardening user-ns", "hardening shadow-call-stack", "hardening init-on-alloc"])
        self.assertEqual(out.splitlines()[-1], "7 errors, 0 warnings: the contract holds, this build needs more "
                                               "(--require) (24-sku-framework.md §8.10)")
        # With the fragment in SRC_URI, each of its values landed.
        frag = ("phone-hardening.cfg", read(LINUX, "files-hardening", "phone-hardening.cfg"))
        cfg = fragment("phone-hardening.cfg", machine="kario-qcom", recipe="linux-yocto")
        code, out = self.contract_task(overlay(today, cfg), "kario-qcom", fragments=[frag], recipe="linux-yocto")
        self.assertEqual((code, out.splitlines()[1:]), (0, ["0 errors, 0 warnings: the contract holds "
                                                            "(24-sku-framework.md §8.10)"]))
        # Without meta-phone's bbappend's lines it only heard of them.
        code, out = self.contract_task(today, "kario-qcom")
        self.assertEqual((code, len(re.findall(r"(?m)^warning: hardening ", out))), (0, 7))

    def test_the_fragments_are_the_recipes_in_src_uri_order(self):
        # The QCM6490's linux-yocto: the git trees, kernel-cache, a patch and
        # a defconfig are no fragments.
        src_uri = ("git://git.yoctoproject.org/linux-yocto.git;name=machine;branch=v6.18/standard/base "
                   "git://git.yoctoproject.org/yocto-kernel-cache;type=kmeta;name=meta;destsuffix=kernel-meta "
                   "file://phone-platform.cfg file://phone-usb-console.cfg file://0001-arm64-dts-qcom-kario.patch "
                   "https://example.org/kario/defconfig;name=defconfig file://phone-qcom.cfg "
                   "file://boards/phone-qcm6490.cfg;subdir=bsp")
        self.assertEqual(fragment_arguments(src_uri, "/w/sources"),
                         "--fragment /w/sources/phone-platform.cfg --fragment /w/sources/phone-usb-console.cfg "
                         "--fragment /w/sources/phone-qcom.cfg --fragment /w/sources/bsp/boards/phone-qcm6490.cfg")
        self.assertEqual(fragment_arguments("git://example.org/linux.git;name=machine", "/w/sources"), "")

    def test_a_fragments_value_that_did_not_land_fails_the_task(self):
        # The QCM6490 in job wt-evalproducts-6d97aa16dd: defconfig leaves
        # LEDS_CLASS_FLASH off, so the flash LED's module never built.
        flash = "CONFIG_LEDS_QCOM_FLASH=m\n"
        qcom = ("phone-qcom.cfg", "CONFIG_DRM=y\n# CONFIG_LEDS_QCOM_FLASH is not set\n")
        code, out = self.contract_task(overlay(sample("mainline"), LEDS), fragments=(qcom, ("phone-qcm6490.cfg", flash)),
                                       tree=True)
        self.assertEqual((code, out), (1, "B/.config: Linux 6.18.0, tier 1\n"
                                          "error: fragment: CONFIG_LEDS_QCOM_FLASH=m (phone-qcm6490.cfg) did not land, it "
                                          "is not set: depends on LEDS_CLASS_FLASH [=n]\n"
                                          "1 errors, 0 warnings: the contract holds, this build needs more (its "
                                          "fragments) (24-sku-framework.md §8.10)\n"))
        landed = overlay(sample("mainline"), {**LEDS, "LEDS_CLASS_FLASH": "m", "LEDS_QCOM_FLASH": "m"})
        self.assertEqual(self.contract_task(landed, fragments=(qcom, ("phone-qcm6490.cfg", "CONFIG_LEDS_CLASS_FLASH=m\n"
                                                                                            + flash))), (
            0, "B/.config: Linux 6.18.0, tier 1\n0 errors, 0 warnings: the contract holds (24-sku-framework.md §8.10)\n"))


# bitbake's run file of a shell task, as the build machine's kernels have
# it: the task expanded, then run in B.
RUNFILE = """#!/bin/sh

export PATH="/work/build/tmp/sysroots-uninative/x86_64-linux/usr/bin:/usr/bin:/bin"
# line: 114, file: /work/build/../../repo/yocto/meta-phone/recipes-kernel/linux/phone-kernel.inc
do_phone_kernel_contract() {{
{body}
}}

cd '{b}'
do_phone_kernel_contract

# cleanup
ret=$?
trap '' 0
exit $ret
"""
# phone-kernel.inc's directory in kas-container (the work directory /work,
# this tree /repo).
INSIDE = "/work/build/../../repo/yocto/meta-phone/recipes-kernel/linux"


class Built(unittest.TestCase):
    """make kernel-contract (kernel-contract.py built): today's contract on
    the kernels a build directory has configured, each checked as its build
    checked it; the task's signature leaves the contract out."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.work = tmp.name
        self.build = os.path.join(self.work, "build")

    def kernel(self, machine, recipe, version, b, text, old=False, fragments=(), source=False, **override):
        """A kernel configured as bitbake leaves it in tmp/work/: its .config
        in b, the recipe's fragments ((name, text)) in sources/, S there a
        link to the source tree in tmp/work-shared/ (KCONFIG_TREE's if
        source), and phone-kernel.inc's task's run file for machine and
        recipe, its paths kas-container's; old: configured long ago. Its
        work directory."""
        arch = machine.replace("-", "_") + "-poky-linux"
        work = os.path.join(self.build, "tmp", "work", arch, recipe, version)
        os.makedirs(os.path.join(work, b))
        os.makedirs(os.path.join(work, "temp"))
        os.makedirs(os.path.join(work, "sources"))
        with open(os.path.join(work, b, ".config"), "w", encoding="utf-8") as f:
            f.write(text)
        for name, body in fragments:
            with open(os.path.join(work, "sources", name), "w", encoding="utf-8") as f:
                f.write(body)
        os.symlink(f"/work/build/tmp/work-shared/{machine}/kernel-source", os.path.join(work, "sources", "git"))
        if source:
            kernel_tree(os.path.join(self.build, "tmp", "work-shared", machine, "kernel-source"))
        inside = f"/work/build/tmp/work/{arch}/{recipe}/{version}"
        body = contract_command(machine, INSIDE, f"{inside}/{b}", [name for name, _ in fragments], f"{inside}/sources",
                                f"{inside}/sources/git", recipe, **override)
        run = os.path.join(work, "temp", "run.do_phone_kernel_contract.4242")
        with open(run, "w", encoding="utf-8") as f:
            f.write(RUNFILE.format(body=body, b=f"{inside}/{b}"))
        os.symlink(os.path.basename(run), os.path.join(work, "temp", "run.do_phone_kernel_contract"))
        if old:
            os.utime(run, (1_000_000_000, 1_000_000_000))
        return work

    def built(self):
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            code = kc.main(["built", self.build])
        return code, out.getvalue().replace(self.work, "W"), err.getvalue().replace(self.work, "W")

    def make(self, *args, target="kernel-contract"):
        env = {k: v for k, v in os.environ.items() if k not in (
            "MAKEFLAGS", "MFLAGS", "MAKELEVEL", "MAKEOVERRIDES", "WORK", "CONFIGURE", "KAS", "KASFILE", "KASEXTRA", "SKU",
            "SKUYML", "SKUEXTRA", "SRC")}
        return subprocess.run(["make", "--no-print-directory", "-C", ROOT, target, *args],
                              capture_output=True, text=True, env=env, timeout=300)

    def test_the_6t_and_qemu_one_failing(self):
        # The 6T's kernel (kario-bsp's linux-sdm845: B is build/, no needs of
        # its own) with lockdown built but not started, which the contract
        # refuses since 2026-12-13; QEMU's with the emulator's dummy_hcd.
        lockdown = setting(without(sample("mainline"), "SECURITY_LOCKDOWN_LSM_EARLY"), "LSM", '"landlock,yama,bpf"')
        self.kernel("oneplus-fajita", "linux-sdm845", "7.1~rc1", "build", at(lockdown, "7.1.0-rc1"))
        self.kernel("qemuarm64", "linux-yocto", "6.18.54+git", "linux-qemuarm64-standard-build",
                    setting(sample("mainline"), "USB_DUMMY_HCD", "y"))
        r = self.make("-s", f"WORK={self.work}")
        self.assertNotEqual(r.returncode, 0)
        sdm845 = "tmp/work/oneplus_fajita-poky-linux/linux-sdm845/7.1~rc1"
        yocto = "tmp/work/qemuarm64-poky-linux/linux-yocto/6.18.54+git"
        self.assertEqual(r.stdout.replace(self.work, "W").splitlines(), [
            f"{sdm845}: --tier 1 --require '' --crypt '' (temp/run.do_phone_kernel_contract.4242)",
            f"W/build/{sdm845}/build/.config: Linux 7.1.0, tier 1",
            'error: lockdown: CONFIG_SECURITY_LOCKDOWN_LSM_EARLY is not set and CONFIG_LSM="landlock,yama,bpf" lacks '
            "lockdown (unless the command line's lsm= names it): lockdown (integrity) and modules signed with the "
            "build's key (phone-kernel.inc, phone-lockdown.cfg)",
            "1 errors, 0 warnings: the contract does not hold (24-sku-framework.md §8.10)",
            f"{yocto}: --tier 1 --require ' CONFIG_USB_DUMMY_HCD=y hardening' --crypt '' "
            "(temp/run.do_phone_kernel_contract.4242)",
            f"W/build/{yocto}/linux-qemuarm64-standard-build/.config: Linux 6.18.0, tier 1",
            "0 errors, 0 warnings: the contract holds (24-sku-framework.md §8.10)",
            f"2 kernels configured in W/build: today's check fails on 1 ({sdm845}) (24-sku-framework.md §8.10.2)",
        ])

    def test_the_tier_and_needs_its_build_gave_it(self):
        # The GKI test layer's vendor kernel: tier 2, the emulator's dummy_hcd.
        work = self.kernel("qemuarm64", "linux-ack", "5.10.272+git", "linux-qemuarm64-standard-build",
                           setting(sample("gki-5.10"), "USB_DUMMY_HCD", "y"), PHONE_KERNEL_TIER="2")
        code, out, _ = self.built()
        self.assertEqual(code, 0, out)
        self.assertIn("/linux-qemuarm64-standard-build/.config: Linux 5.10.198, tier 2\n", out)
        self.assertEqual(len(re.findall(r"(?m)^warning: ", out)), 7)
        with open(os.path.join(work, "linux-qemuarm64-standard-build", ".config"), "w", encoding="utf-8") as f:
            f.write(without(sample("gki-5.10"), "USB_DUMMY_HCD"))
        code, out, _ = self.built()
        self.assertEqual(code, 1)
        self.assertIn("\nerror: build: CONFIG_USB_DUMMY_HCD is not set: this build needs it besides the contract", out)

    def test_the_crypt_its_build_gave_it(self):
        # A board whose data is encrypted (PHONE_CRYPT); a run file from
        # before --crypt reads as one whose data is not.
        text = setting(without(sample("mainline"), "FS_ENCRYPTION"), "USB_DUMMY_HCD", "y")
        work = self.kernel("qemuarm64", "linux-yocto", "6.18.54+git", "linux-qemuarm64-standard-build", text,
                           PHONE_CRYPT="iv_ino_lblk_64")
        yocto = "tmp/work/qemuarm64-poky-linux/linux-yocto/6.18.54+git"
        code, out, _ = self.built()
        self.assertEqual(code, 1, out)
        self.assertEqual(out.splitlines()[:2], [
            f"{yocto}: --tier 1 --require ' CONFIG_USB_DUMMY_HCD=y hardening' --crypt iv_ino_lblk_64 "
            "(temp/run.do_phone_kernel_contract.4242)",
            f"W/build/{yocto}/linux-qemuarm64-standard-build/.config: Linux 6.18.0, tier 1, crypt iv_ino_lblk_64"])
        self.assertIn("\nerror: missing fscrypt: CONFIG_FS_ENCRYPTION is not set: ", out)
        run = os.path.join(work, "temp", "run.do_phone_kernel_contract.4242")
        with open(run, encoding="utf-8") as f:
            body = f.read()
        self.assertIn(' --crypt "iv_ino_lblk_64" ', body)
        with open(run, "w", encoding="utf-8") as f:
            f.write(body.replace(' --crypt "iv_ino_lblk_64"', ""))
        code, out, _ = self.built()
        self.assertEqual(code, 0, out)
        self.assertIn("\nwarning: missing fscrypt: CONFIG_FS_ENCRYPTION is not set: ", out)

    def test_the_fragments_and_source_tree_its_task_gave_it(self):
        flash = ("phone-qcm6490.cfg", "CONFIG_LEDS_QCOM_FLASH=m\n")
        hardened = fragment("phone-hardening.cfg", machine="kario-qcm6490", recipe="linux-yocto")
        work = self.kernel("kario-qcm6490", "linux-yocto", "6.18.54+git", "linux-kario_qcm6490-standard-build",
                           overlay(overlay(sample("mainline"), LEDS), hardened),
                           fragments=(("phone-qcom.cfg", "CONFIG_DRM=y\n"), flash), source=True)
        yocto = "tmp/work/kario_qcm6490-poky-linux/linux-yocto/6.18.54+git"
        code, out, _ = self.built()
        self.assertEqual((code, out.splitlines()), (1, [
            f"{yocto}: --tier 1 --require ' hardening' --crypt '' with 2 fragments "
            "(temp/run.do_phone_kernel_contract.4242)",
            f"W/build/{yocto}/linux-kario_qcm6490-standard-build/.config: Linux 6.18.0, tier 1",
            "error: fragment: CONFIG_LEDS_QCOM_FLASH=m (phone-qcm6490.cfg) did not land, it is not set: depends on "
            "LEDS_CLASS_FLASH [=n]",
            "1 errors, 0 warnings: the contract holds, this build needs more (its fragments) (24-sku-framework.md §8.10)",
            f"1 kernels configured in W/build: today's check fails on 1 ({yocto}) (24-sku-framework.md §8.10.2)",
        ]))
        os.unlink(os.path.join(work, "sources", "phone-qcom.cfg"))
        code, out, err = self.built()
        self.assertEqual(code, 2)
        self.assertIn("/sources/phone-qcom.cfg", err)
        self.assertEqual(out.splitlines()[-1], f"1 kernels configured in W/build: 1 not checked ({yocto}) "
                                               "(24-sku-framework.md §8.10.2)")

    def test_older_versions_a_config_gone_and_no_kernel(self):
        code, out, err = self.built()
        self.assertEqual((code, out), (2, ""))
        self.assertIn("W/build: no kernel configured here (no tmp/work/*/*/*/temp/run.do_phone_kernel_contract", err)
        # An upgrade leaves the older version's work directory behind.
        self.kernel("qemuarm64", "linux-yocto", "6.12.40+git", "linux-qemuarm64-standard-build",
                    without(sample("mainline"), "FHANDLE"), old=True)
        work = self.kernel("qemuarm64", "linux-yocto", "6.18.54+git", "linux-qemuarm64-standard-build",
                           setting(sample("mainline"), "USB_DUMMY_HCD", "y"))
        code, out, _ = self.built()
        self.assertEqual(code, 0, out)
        older, latest = "tmp/work/qemuarm64-poky-linux/linux-yocto/6.12.40+git", work.replace(self.build + "/", "")
        self.assertEqual(out.splitlines()[0], f"{older}: passed over, {latest} configured later")
        self.assertEqual(out.splitlines()[-1], "1 kernels configured in W/build: today's check holds on each "
                                               "(24-sku-framework.md §8.10.2)")
        os.unlink(os.path.join(work, "linux-qemuarm64-standard-build", ".config"))
        code, out, err = self.built()
        self.assertEqual(code, 2)
        self.assertIn("No such file or directory", err)
        self.assertEqual(out.splitlines()[-1], f"1 kernels configured in W/build: 1 not checked ({latest}) "
                                               "(24-sku-framework.md §8.10.2)")

    def test_a_kernel_from_the_shared_state_is_configured_first(self):
        r = self.make("-n", "WORK=/w")
        self.assertEqual((r.returncode, r.stdout), (0, "python3 tools/kernel-contract.py built /w/build\n"), r.stderr)
        # The 6T's as the night chain builds it. bitbake parses every recipe:
        # without yocto-src's files it finds no conf/sku.conf and no source
        # tarball, and another SKU's sku.conf names another machine.
        six = ("WORK=/w", "KAS=kas-container", "KASFILE=yocto/kas/phone-fajita.yml", "SKU=oneplus-fajita-t9",
               "KASEXTRA=yocto/kas/generated/hostlocal.yml")
        src = self.make("-n", *six, target="yocto-src")
        self.assertEqual(src.returncode, 0, src.stderr)
        self.assertIn(" tools/sku.py gen oneplus-fajita-t9 --work /w ", src.stdout)
        self.assertIn("\nsh yocto/ota-keys.sh /w/ota-keys\n", src.stdout)
        self.assertIn(" -cf yocto/meta-phone/recipes-phone/phone-fw/files/phone-fw-src.tar.gz .\n", src.stdout)
        r = self.make("-n", "CONFIGURE=1", *six)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertTrue(r.stdout.startswith(src.stdout), r.stdout)
        kas, check = r.stdout[len(src.stdout):].splitlines()
        self.assertRegex(kas, r"^KAS_CONTAINER_ENGINE=\S+ KAS_WORK_DIR=/w ")
        self.assertRegex(kas, r" kas-container (--runtime-args \"[^\"]*\" )?shell yocto/kas/phone-fajita\.yml:"
                              r"yocto/kas/webview\.yml:yocto/kas/sku\.yml:yocto/kas/generated/hostlocal\.yml "
                              r"-c 'bitbake -c phone_kernel_contract virtual/kernel'$")
        self.assertEqual(check, "python3 tools/kernel-contract.py built /w/build")


if __name__ == "__main__":
    unittest.main()
