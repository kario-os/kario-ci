#!/usr/bin/env python3
"""Kario's kernel contract (24-sku-framework.md §8.10) held against a
kernel's .config: what every Kario kernel must have, an error without it,
and what Kario does without, one warning each naming what is lost, under
the name the Shell logs it as (`kernel: missing <name>`, `kernel: fallback
<name>`) or the line of the part that goes without (`boost: off`,
`traffic: off`).

    tools/kernel-contract.py check <.config> [--tier 1|2] [--version X.Y[.Z]]
                                           [--require "CONFIG_X=v ..."] [--crypt <flag>]
                                           [--fragment <.cfg> ...] [--kconfig <source tree>]
    tools/kernel-contract.py built <build dir>

Tier 1 (the default) is a mainline kernel Kario configures itself (QEMU,
the OnePlus 6T, the reference phones): there the sandbox's degradable
layers are errors too. Tier 2 is a vendor kernel: supported from 5.10
(Android's GKI kernels), 5.4 to 5.9 case by case. Below 5.4, systemd
259's floor, is an error on either. The version comes from the .config's
header line (`# Linux/arm64 5.10.198 Kernel Configuration`) or --version.
What depends on the version alone is the Shell's estimate too: it probes
the running kernel, and a vendor may have backported a feature. --require
adds what one build needs besides the contract (the emulator's dummy_hcd,
phone-kernel.inc's PHONE_KERNEL_KCONFIG), an error each where it lacks:
=y built in, =m a module or built in, any other value exactly. --crypt
is the board's [storage] crypt, the fscrypt policy flag its data is
encrypted with (phone-kernel.inc's PHONE_CRYPT; empty: not encrypted):
fscrypt, a warning without, is then an error on tier 1.

The kernel's own hardening (KASLR, hardened usercopy, Yama, no
/proc/kcore, no kexec, unprivileged BPF off by default, no user
namespaces, the shadow call stack, stack variables zeroed,
init_on_alloc; 24-sku-framework.md
§8.10.8) is a warning each, on either tier; the --require item
"hardening" (the PHONE_KERNEL_KCONFIG of the emulator's, the QCM6490
phones', the Qualcomm boards' and the 6T's kernels) makes each an error
on tier 1. What the apps' sandbox cannot close on a kernel that has it
(the wireless extensions' events, 17-app-sandbox.md §4.1) is a warning
each, on either tier.

--fragment, given each of the kernel recipe's configuration fragments in
the order its build merged them, holds the .config to every option they
set, the last fragment setting it winning, in the same way ("is not set":
neither built in nor a module): an error each that did not land, naming
the fragment; Kconfig drops a value whose dependency is off without a
word, and kernel-yocto's own audit (do_kernel_configcheck, at its
default level) did not report the QCM6490's flash LED. With --kconfig, the
kernel's source tree, the line says what Kconfig capped it with: the
dependency that is off, what selects an option a fragment turns off, or
an option without a prompt. On tier 2 an option the kernel's Kconfig
does not have at all is only a warning: Kario's fragments set what a
later kernel has (Landlock, 5.13), and the contract says what is lost.

built runs check on each kernel a Yocto build directory has configured
(make kernel-contract WORK=...), as today's contract has it: the task of
phone-kernel.inc leaves the command it ran, expanded, in the kernel's
tmp/work/<machine>/<recipe>/<version>/temp/run.do_phone_kernel_contract,
and its .config and fragments (under that directory here, whatever path
kas-container gave it), its source tree (under the build's
tmp/work-shared), tier, --require and --crypt are read from there; of a
recipe configured in several versions for one machine, the last. The task's signature
leaves the contract out, so a build holds a kernel it has already
configured to a stricter contract only when it configures it again.

Exit status: 0 the contract holds (warnings or not; built: on every
kernel), 1 an error, 2 the arguments or the file are wrong (built: no
kernel configured, or one could not be checked).
"""
import argparse
import glob
import os
import re
import shlex
import sys

FLOOR = (5, 4)
TIER2_OFFICIAL = (5, 10)
# systemd 259's README: below it "significant gaps", taint old-kernel.
SYSTEMD_RECOMMENDED = (5, 7)


def vstr(v):
    return ".".join(str(n) for n in v)


class Config:
    """A .config: each option's value ("y", "m", a number or a quoted
    string); an option absent or "is not set" has none."""

    def __init__(self, text, version=None):
        self.opts = {}
        self.version = version
        self.header = None
        self.arch = None
        for line in text.splitlines():
            line = line.strip()
            m = re.match(r"^# Linux/(\S+) (\d+)\.(\d+)(?:\.(\d+))?\S* Kernel Configuration$", line)
            if m and self.header is None:
                self.arch = m.group(1)
                self.header = tuple(int(n or 0) for n in m.groups()[1:])
                continue
            m = re.match(r"^(CONFIG_\w+)=(.*)$", line)
            if m:
                self.opts[m.group(1)] = m.group(2)
        if self.version is None:
            self.version = self.header

    def get(self, opt):
        return self.opts.get("CONFIG_" + opt)


# A test looks at a Config and says what is lacking, None when nothing is.

def opt(name, want="ym"):
    """CONFIG_name set: built in or a module ("ym"), built in ("y"), or
    exactly want (a number, a quoted string)."""
    def test(c):
        got = c.get(name)
        if want == "ym" and got in ("y", "m"):
            return None
        if got == want:
            return None
        if got is None:
            return f"CONFIG_{name} is not set"
        if want == "y" and got == "m":
            return f"CONFIG_{name} is a module, not built in"
        return f"CONFIG_{name}={got}, not {want}"
    return test


def off(name):
    def test(c):
        got = c.get(name)
        return f"CONFIG_{name}={got}" if got in ("y", "m") else None
    return test


def every(*tests):
    def test(c):
        lacking = [w for w in (t(c) for t in tests) if w]
        return "; ".join(lacking) if lacking else None
    return test


def either(*tests):
    def test(c):
        lacking = [t(c) for t in tests]
        return None if None in lacking else " and ".join(lacking)
    return test


def since(*v):
    def test(c):
        return f"Linux {vstr(c.version)} < {vstr(v)}" if c.version < v else None
    return test


def below(*v):
    """Holds on a kernel older than v (a condition for given)."""
    def test(c):
        return None if c.version < v else f"Linux {vstr(c.version)} >= {vstr(v)}"
    return test


def given(cond, then):
    """then, where cond holds (nothing is lacking where it does not)."""
    def test(c):
        return then(c) if cond(c) is None else None
    return test


def in_lsm(name):
    """name in CONFIG_LSM, the security modules started without lsm= on the
    command line (the option exists from 5.1)."""
    def test(c):
        lsm = c.get("LSM")
        if lsm is None or name in lsm.strip('"').split(","):
            return None
        return f"CONFIG_LSM={lsm} lacks {name} (unless the command line's lsm= names it)"
    return test


def not_on_cmdline(param):
    """param, "key=value", not on the built-in command line (CONFIG_CMDLINE;
    value one of a comma-separated list there) where the boot loader's
    extends it or it replaces the boot loader's, as gki_defconfig's does
    (otherwise it counts only where the boot loader passes none, which no
    phone's does). The boot loader's own is not seen here."""
    key, value = param.split("=", 1)
    def test(c):
        cmdline = (c.get("CMDLINE") or '""').strip('"')
        found = [w for w in cmdline.split() if w.startswith(key + "=") and value in w[len(key) + 1:].split(",")]
        how = next((o for o in ("CMDLINE_EXTEND", "CMDLINE_FORCE") if c.get(o) == "y"), None)
        return f"CONFIG_CMDLINE has {found[0]} (CONFIG_{how}=y)" if found and how else None
    return test


def loads(*names):
    """Those of the options named that are modules load when a rule needs
    them: the kernel runs modprobe, or with a static usermode helper the
    one program it names, and with an empty name, gki_defconfig's, none (a
    vendor's program is not seen here)."""
    def test(c):
        mods = [n for n in names if c.get(n) == "m"]
        runs_none = c.get("STATIC_USERMODEHELPER") == "y" and c.get("STATIC_USERMODEHELPER_PATH") in (None, '""')
        if not mods or not runs_none:
            return None
        return (f'CONFIG_{mods[0]}=m and CONFIG_STATIC_USERMODEHELPER=y with CONFIG_STATIC_USERMODEHELPER_PATH="": '
                "the kernel runs nothing to load a module")
    return test


# NAT in nf_tables: the hotspot's clients, and the apps' own network
# namespaces (17-app-sandbox.md §4.1), reach the networks masqueraded as
# the phone.
NAT = ("NF_NAT", "NFT_NAT", "NFT_MASQ")

# What every Kario kernel must have: (part, test, why).
REQUIRED = [
    # systemd 259's README, "Kernel Config Options" (258 removed cgroup v1).
    ("systemd", every(*(opt(o) for o in ("DEVTMPFS", "INOTIFY_USER", "SIGNALFD", "TIMERFD", "EPOLL", "UNIX",
                                          "SYSFS", "PROC_FS", "FHANDLE"))),
     "systemd 259 needs it (its README's kernel options)"),
    ("cgroups", opt("CGROUPS"),
     "cgroup v2: systemd mounts nothing else since 258, and the apps' groups are in it (kernel: missing cgroups)"),
    ("systemd", off("SYSFS_DEPRECATED"), "udev does not work with the old sysfs layout"),
    ("systemd", opt("NET_NS"), "PrivateNetwork= of systemd's and Kario's services"),
    ("initramfs", opt("BLK_DEV_INITRD", "y"), "phone-initramfs chooses and verifies the system slot"),
    # The layers the launcher has no stand-in for (shell/kernel.go refuses
    # every app without them): kernel: missing seccomp, namespaces.
    ("sandbox", every(opt("SECCOMP"), opt("SECCOMP_FILTER")),
     "seccomp filters: without them no app starts (kernel: missing seccomp)"),
    ("sandbox", every(opt("NAMESPACES"), opt("PID_NS"), opt("IPC_NS"), opt("UTS_NS"), opt("NET_NS")),
     "the apps' namespaces: without them no app starts (kernel: missing namespaces)"),
    # Kconfig drops IPC_NS without either, saying nothing: gki_defconfig
    # has neither.
    ("sandbox", either(opt("SYSVIPC"), opt("POSIX_MQUEUE")),
     "the apps' IPC namespace exists only with SysV IPC or POSIX message queues: without it no app starts "
     "(kernel: missing namespaces)"),
    ("appnet", every(opt("VETH", "y"), opt("IPV6", "y")),
     "each app's own network namespace, a veth pair with IPv4 and IPv6 addresses (appnet.Make): without them no "
     "per-app network namespaces: with PHONE_APP_NETNS=1 apps with net do not start (refusing to start <app>: its "
     "network namespace: …)"),
    ("appnet", opt("DUMMY", "y"),
     "the phone's service address for apps in their own network namespaces, their DNS among them, is on a dummy "
     "link (appnet.ServiceUp): without it, with PHONE_APP_NETNS=1, apps with net do not start (app network "
     "namespaces: the service address …)"),
    # An app whose network namespace the firewall cannot join to the
    # phone's links does not start (shell/appnet.go).
    ("sandbox", every(*(opt(o) for o in NAT), loads(*NAT)),
     "the apps' own network namespaces (PHONE_APP_NETNS=1) reach the networks only masqueraded as the phone: "
     "without NAT no app that may use the network starts (app network namespaces: …)"),
    ("memfd", either(opt("MEMFD_CREATE"), opt("TMPFS")),
     "sealed memfd: the sound rings, video and camera frames, web pages' surfaces (kernel: missing memfd-seal)"),
    ("display", opt("DRM"), "phone-paint draws into a DRM/KMS dumb buffer (the first of /dev/dri/card0..card7 with a panel)"),
    ("keys", opt("INPUT_EVDEV", "y"),
     "phone-paint reads the keys and the touchscreen through evdev, rescue mode its keys before any module loads "
     "(phone-kernel.inc)"),
    ("sound", every(opt("SND"), opt("SND_PCM")), "phone-audiod plays through ALSA"),
    ("battery", opt("POWER_SUPPLY"), "hal/power reads the battery and the chargers from the power supply class"),
    ("sleep", every(opt("PM_SLEEP"), opt("SUSPEND")),
     "hal/pm suspends through /sys/power/state with the wakeup_count handshake"),
    ("sleep", every(opt("RTC_CLASS"), opt("RTC_INTF_SYSFS")),
     "hal/pm sleeps only with an RTC wake alarm (/sys/class/rtc/rtc*/wakealarm): alarms and jobs wake the phone"),
    # phone-ota.cfg: RAUC's bundles (squashfs on a loop device, dm-verity,
    # nbd to stream them); the slots are ext4 under dm-verity.
    ("updates", every(*(opt(o) for o in ("BLK_DEV_DM", "DM_VERITY", "EXT4_FS", "BLK_DEV_LOOP", "BLK_DEV_NBD",
                                          "SQUASHFS", "SQUASHFS_ZLIB", "SQUASHFS_XZ", "SQUASHFS_ZSTD"))),
     "system updates: ext4 slots under dm-verity, RAUC's squashfs bundles streamed over nbd"),
    ("usb", every(opt("USB_GADGET"), opt("USB_CONFIGFS"), opt("USB_CONFIGFS_NCM")),
     "hal/usbgadget: the phone as a USB device (configfs, file sharing over CDC-NCM)"),
    # The rest is what phone-kernel.inc's own fragments are for. Without
    # MODULE_SIG_FORCE it is lockdown that refuses an unsigned module: built
    # in but started neither early nor by CONFIG_LSM, it refuses nothing.
    ("lockdown", every(opt("MODULE_SIG", "y"), opt("MODULE_SIG_ALL", "y"),
                       opt("MODULE_SIG_KEY", '"certs/kario-modules.pem"'), opt("SECURITY_LOCKDOWN_LSM", "y"),
                       given(opt("SECURITY_LOCKDOWN_LSM", "y"),
                             either(opt("SECURITY_LOCKDOWN_LSM_EARLY", "y"), in_lsm("lockdown"))),
                       opt("LOCK_DOWN_KERNEL_FORCE_INTEGRITY", "y"), opt("SECURITYFS", "y")),
     "lockdown (integrity) and modules signed with the build's key (phone-kernel.inc, phone-lockdown.cfg)"),
    ("usb", opt("USB_CONFIGFS_F_FS", "y"), "file transfer over MTP (FunctionFS; phone-kernel.inc)"),
    ("vpn", every(opt("WIREGUARD", "y"), opt("IP_MULTIPLE_TABLES", "y"), opt("VETH", "y")),
     "the VPN: WireGuard and the full tunnel's policy routing (phone-kernel.inc)"),
    ("rescue", every(*(opt(o, "y") for o in ("BLK_DEV_SD", "USB_STORAGE", "MMC_BLOCK", "VFAT_FS", "EXFAT_FS",
                                              "NLS_CODEPAGE_437", "NLS_ISO8859_1"))),
     "rescue mode finds USB storage and SD cards, FAT or exFAT, before any module loads (phone-kernel.inc), and the "
     "Shell mounts USB sticks of the same two (27-usb-typec.md §2.1)"),
    # The kernel refuses a FAT mount whose code page it lacks.
    ("usb", opt("NLS_CODEPAGE_936", "y"),
     "the Shell mounts FAT USB sticks with code page 936, the one Chinese Windows writes short names in: without it "
     "no FAT stick mounts (27-usb-typec.md §2.1)"),
    ("pstore", every(opt("PSTORE", "y"), opt("PSTORE_RAM", "y"), opt("PSTORE_CONSOLE", "y"),
                     opt("PANIC_TIMEOUT", "5")),
     "the last crash's log across the restart: without it every panic reads as a power loss (phone-kernel.inc)"),
    ("console", given(opt("FRAMEBUFFER_CONSOLE", "y"), opt("FRAMEBUFFER_CONSOLE_DEFERRED_TAKEOVER", "y")),
     "fbcon would paint over the bootloader's picture before the Shell draws (phone-kernel.inc)"),
]

# What Kario goes without: (kind, name, test, loss, an error on tier 1:
# True, False, or "crypt" where the board's data is encrypted, --crypt).
# kind and name are the Shell's (kernel.go) where it logs the item.
BY_VERSION = " (by version: the Shell probes the running kernel)"
LANDLOCK = opt("SECURITY_LANDLOCK")
TRAFFIC = ("NF_TABLES", "NF_TABLES_INET", "NF_CONNTRACK", "NF_CONNTRACK_MARK", "NFT_CT", "NFT_REJECT")
# The per-app counters and the rules that count into them: options of
# their own before 5.17 and 6.2 (built in later), built in as the image
# carries no module of theirs (phone-kernel.inc's PHONE_KERNEL_BEFORE).
NFT_OBJECTS = every(given(below(5, 17), opt("NFT_COUNTER", "y")), given(below(6, 2), opt("NFT_OBJREF", "y")))
HOTSPOT = NAT
# The fscrypt policy flags a board's [storage] crypt may name (tools/sku.py
# CRYPT, 43-phone-partitions.md §11.2): v2 policies, which the floor has.
CRYPT = ("iv_ino_lblk_64", "iv_ino_lblk_32")
DEGRADABLE = [
    ("missing", "landlock", every(since(5, 13), LANDLOCK),
     "files are guarded by the apps' uids alone", True),
    ("missing", "landlock", given(LANDLOCK, in_lsm("landlock")),
     "Landlock is built but not enabled at boot: files are guarded by the apps' uids alone", False),
    ("missing", "landlock-tcp", given(LANDLOCK, since(6, 7)),
     "an app with the network may listen on TCP ports (Landlock ABI 4)" + BY_VERSION, False),
    ("missing", "landlock-scope", given(LANDLOCK, since(6, 12)),
     "an app with the network may reach abstract sockets outside its sandbox, and signals are limited by uid "
     "alone (Landlock ABI 6)" + BY_VERSION, False),
    ("missing", "cgroup-memory", opt("MEMCG"), "no per-app memory limit", True),
    ("missing", "cgroup-kmem", given(opt("MEMCG"), not_on_cmdline("cgroup.memory=nokmem")),
     "the kernel memory an app takes (page tables, pipe buffers, kernel objects) does not count against its memory "
     "limit", True),
    ("missing", "cgroup-pids", opt("CGROUP_PIDS"), "no per-app process limit (the per-uid one of 256 stays)", True),
    ("missing", "cgroup-cpu", every(opt("CGROUP_SCHED"), opt("FAIR_GROUP_SCHED")),
     "the app on the screen gets no larger share of the CPU", True),
    ("missing", "cgroup-freezer", since(5, 2), "background apps stop with SIGSTOP to their process group", False),
    # On cgroup v2 a device policy is a BPF program on the unit's group.
    ("missing", "device-policy", every(opt("BPF_SYSCALL"), opt("CGROUP_BPF")),
     "systemd skips the services' device policies (DevicePolicy=, DeviceAllow=; 17-app-sandbox.md §5.8) and starts "
     "them all the same: phone-audiod, phone-displayd, phone-mediad and the HAL host's services open every device "
     "node their users and groups may", True),
    ("fallback", "psi", opt("PSI"),
     "low memory is judged by available memory alone, and an app stalled at its memory limit waits for the "
     "kernel's OOM killer", True),
    ("fallback", "psi", given(opt("PSI"), off("PSI_DEFAULT_DISABLED")),
     "PSI is off unless the command line has psi=1: low memory is judged by available memory alone", False),
    ("fallback", "psi", given(opt("PSI"), not_on_cmdline("cgroup_disable=pressure")),
     "the apps' groups have no memory.pressure: an app stalled at its memory limit waits for the kernel's OOM killer",
     True),
    ("fallback", "psi-trigger", since(5, 2),
     "an app stalled at its memory limit is noticed by the housekeeping, every 5 s with the screen off" + BY_VERSION,
     False),
    ("fallback", "clone-into-cgroup", since(5, 7),
     "a new process waits in the launcher until the Shell has moved it into its group" + BY_VERSION, False),
    ("fallback", "cgroup-kill", since(5, 14), "the Shell kills a group's processes one by one" + BY_VERSION, False),
    ("fallback", "pidfd", since(5, 3), "processes are signalled by pid" + BY_VERSION, False),
    ("fallback", "seccomp-tsync", since(3, 17),
     "the USB sharing helper cannot filter its own threads and does not start" + BY_VERSION, False),
    ("fallback", "seccomp-kill-process", since(4, 14),
     "a call of another architecture ends its thread, not the whole app" + BY_VERSION, False),
    ("fallback", "mem-available", since(3, 14),
     "available memory is estimated from MemFree, Buffers and Cached" + BY_VERSION, False),
    ("fallback", "old-kernel", since(*SYSTEMD_RECOMMENDED),
     "systemd 259 marks itself tainted old-kernel (below its recommended 5.7: limited upstream support)", False),
    ("missing", "boost", opt("UCLAMP_TASK_GROUP"),
     "no CPU floor on a key, a touch or an animation (cpu.uclamp.min; the Shell logs boost: off)", False),
    ("missing", "uclamp-max", opt("UCLAMP_TASK"),
     "the renderer's glyph warm-up may raise a clock (phone-paint: glyph warm-up without uclamp_max)", False),
    ("missing", "traffic", every(*(opt(o) for o in TRAFFIC), loads(*TRAFFIC), NFT_OBJECTS),
     "no per-app firewall (traffic: off): data usage by network only; Wi-Fi only, background data and the apps' "
     "own limits are not enforced, and neither is the VPN's kill switch", False),
    ("missing", "hotspot", every(*(opt(o) for o in HOTSPOT), loads(*HOTSPOT)),
     "the personal hotspot's clients get no connection (hotspot: firewall: …)", False),
    ("missing", "wifi", every(*(opt(o) for o in ("CFG80211", "RFKILL", "CRYPTO_USER_API_HASH",
                                                  "CRYPTO_USER_API_SKCIPHER", "KEY_DH_OPERATIONS"))),
     "no Wi-Fi through iwd (nl80211, rfkill, the kernel crypto it uses through AF_ALG and keyctl)", False),
    ("missing", "wifi-aead", every(opt("CRYPTO_USER_API_AEAD"), opt("CRYPTO_GCM")),
     "iwd's TLS (802.1X networks) offers CBC cipher suites alone, no AES-GCM: a RADIUS server that takes only AEAD "
     "suites turns the phone away", False),
    ("missing", "bluetooth", every(opt("BT"), opt("BT_BREDR"), opt("BT_LE"), opt("BT_RFCOMM")),
     "no Bluetooth through BlueZ, or no file push and phone book over RFCOMM", False),
    # A uinput module loads as /dev/uinput is opened (its char-major alias).
    ("missing", "bt-buttons", given(opt("BT"), every(opt("INPUT_UINPUT"), loads("INPUT_UINPUT"))),
     "a Bluetooth headset's buttons (play, pause, next, previous, volume over AVRCP) do nothing: BlueZ makes them "
     "an input device through uinput (/dev/uinput)", False),
    ("missing", "camera", opt("VIDEO_DEV"), "no camera (V4L2: phone-mediad, libcamera in phone-camerad)", False),
    # DMABUF_HEAPS alone makes no heap (gki_defconfig's: vendors' modules
    # bring theirs).
    ("missing", "camera-buffers", either(every(opt("DMABUF_HEAPS"), either(opt("DMABUF_HEAPS_SYSTEM"),
                                                                            opt("DMABUF_HEAPS_CMA"))), opt("UDMABUF")),
     "libcamera's software ISP gets no buffers (phone-camerad opens /dev/dma_heap/* or /dev/udmabuf)", False),
    ("missing", "gnss", opt("GNSS"), "a board whose gnss is nmea:/dev/gnssN has no receiver", False),
    ("missing", "light-sensor", opt("IIO"),
     "no ambient light sensor (hal/sensor reads IIO): no automatic brightness", False),
    ("missing", "nfc", opt("NFC"), "a board whose nfc is netlink has no NFC (AF_NFC)", False),
    ("missing", "leds", every(opt("LEDS_CLASS"), opt("LEDS_TRIGGER_TIMER")),
     "no notification light, or one the CPU blinks (hal/led)", False),
    ("fallback", "backlight", opt("BACKLIGHT_CLASS_DEVICE"),
     "hal/backlight looks for an LED class lcd-backlight instead", False),
    ("missing", "usb-c", every(opt("TYPEC"), opt("USB_ROLE_SWITCH")),
     "the USB-C port's data role and partner are not known (hal/usbhost)", False),
    ("missing", "wake-irq", every(opt("PM_DEBUG"), opt("PM_SLEEP")),
     "what woke the phone is named by its wake-up sources only, not its interrupt (/sys/power/pm_wakeup_irq)", False),
    ("missing", "watchdog-reason", opt("WATCHDOG_SYSFS"),
     "a watchdog's reset reads as a reset of unknown cause (hal/lastboot reads bootstatus)", False),
    ("missing", "watchdog-panic", opt("WATCHDOG_PRETIMEOUT_GOV_PANIC"),
     "a hung phone leaves a bare reset instead of a panic's record", False),
    ("missing", "debugfs", opt("DEBUG_FS"),
     "the power log has no SoC sleep counters (qcom_stats) and no debugfs wakeup_sources (hal/powerlog)", False),
    ("missing", "rescue-screen", every(opt("VT"), opt("VT_CONSOLE"), opt("FRAMEBUFFER_CONSOLE"),
                                       given(opt("DRM"), opt("DRM_FBDEV_EMULATION"))),
     "rescue mode draws nothing: phone-rescue writes text to /dev/tty1", True),
    ("missing", "fscrypt", every(opt("FS_ENCRYPTION", "y"), opt("CRYPTO_AES"), opt("CRYPTO_XTS"), opt("CRYPTO_CTS")),
     "user data cannot be encrypted (fscrypt with AES-256-XTS and AES-256-CTS, 43-phone-partitions.md §11): a "
     "board whose [storage] crypt is set finds its data locked", "crypt"),
]


# The kernel's own hardening (24-sku-framework.md §8.10.8): (name, test,
# what is open without it). A build asks with the --require item
# "hardening" in phone-kernel.inc's PHONE_KERNEL_KCONFIG, which the kernels
# taking phone-hardening.cfg append it to (the emulator's, the QCM6490
# phones' and the kario-qcom boards' linux-yocto in linux-yocto_%.bbappend,
# the 6T's linux-sdm845 in kario-bsp's recipe): each is then an error on
# tier 1; on tier 2 and without asking, each is a warning.
HARDEN = "hardening"
HARDENING = [
    ("kaslr", opt("RANDOMIZE_BASE", "y"),
     "the kernel lies at the same address at every boot: one address that leaks locates all of it"),
    ("usercopy", opt("HARDENED_USERCOPY", "y"),
     "copies between the kernel and a process are not held to the bounds of the kernel object"),
    ("yama", every(opt("SECURITY_YAMA", "y"), in_lsm("yama")),
     "a process may trace any other of its uid and read its memory (Yama's kernel.yama.ptrace_scope)"),
    ("kcore", off("PROC_KCORE"), "/proc/kcore shows root the kernel's memory"),
    ("kexec", every(off("KEXEC"), off("KEXEC_FILE")),
     "root may start another kernel without the boot loader (lockdown refuses only an unsigned one)"),
    # The option exists from 5.13; before, the sysctl alone turns it off.
    ("bpf-unprivileged", given(every(opt("BPF_SYSCALL"), since(5, 13)), opt("BPF_UNPRIV_DEFAULT_OFF", "y")),
     "any process may load BPF programs until kernel.unprivileged_bpf_disabled is set"),
    # None of Kario's sandboxes makes one: the apps', phone-paint's and
    # phone-gui's seccomp refuse CLONE_NEWUSER, and the services with users
    # of their own have RestrictNamespaces=yes (17-app-sandbox.md §5.8). The
    # simulated store's runtime review (appreview), which watches an app's
    # network in one, takes a recording proxy without it.
    ("user-ns", off("USER_NS"),
     "a process outside Kario's sandboxes (the developer's shell over SSH) may make a user namespace and hold every "
     "capability in it: kernel code otherwise root's alone (nftables, network devices, the mounts some filesystems "
     "allow) is open to it"),
    ("shadow-call-stack", opt("SHADOW_CALL_STACK", "y"),
     "a return address overwritten on the stack redirects the kernel (no second copy to return through)"),
    ("stack-zero", opt("INIT_STACK_ALL_ZERO", "y"),
     "the kernel's stack variables start with what was there before, which one left uninitialized leaks"),
    ("init-on-alloc", opt("INIT_ON_ALLOC_DEFAULT_ON", "y"),
     "memory the kernel allocates holds what it held before, unless the command line has init_on_alloc=1"),
]

# What the apps' sandbox cannot close on a kernel that has it
# (17-app-sandbox.md §4.1): (name, test, what an app gets), a warning each
# on either tier. WEXT_CORE has no prompt: cfg80211's compatibility
# (CFG80211_WEXT) selects it, a driver with wireless extensions of its own
# turns it on through WIRELESS_EXT, and GKI's gki_defconfig has both for
# the vendors' modules (GKI_HACKS_TO_FIX selects GKI_LEGACY_WEXT_ALLCONFIG).
SANDBOX_GAPS = [
    ("wext", every(off("WEXT_CORE"), off("CFG80211_WEXT"), off("WIRELESS_EXT")),
     "wireless events (SIOCGIWAP with the access point's MAC as the phone associates) reach every app with net on "
     "rtnetlink's link group, which seccomp cannot refuse; only a network namespace of the app's own keeps them out "
     "(17-app-sandbox.md §4.1)"),
]


def requirement(item):
    """A --require item, "CONFIG_X=v", as a test; None if it is not one
    (HARDEN is not)."""
    m = re.fullmatch(r"CONFIG_(\w+)=(\S+)", item)
    if not m:
        return None
    return opt(m.group(1), "ym" if m.group(2) == "m" else m.group(2))


def read_fragments(paths):
    """What the fragments at paths set, merged in their order:
    {CONFIG_X: (value, the fragment's name)}, value None for "is not set";
    in the order of the settings that win."""
    settings = {}
    for path in paths:
        with open(path, encoding="utf-8", errors="replace") as f:
            for line in f:
                line = line.strip()
                m = re.match(r"^(CONFIG_\w+)=(.*)$", line)
                setting = (m.group(1), m.group(2)) if m else None
                m = re.match(r"^# (CONFIG_\w+) is not set$", line)
                setting = (m.group(1), None) if m else setting
                if setting:
                    settings.pop(setting[0], None)
                    settings[setting[0]] = (None if setting[1] == "n" else setting[1], os.path.basename(path))
    return settings


TRISTATE = {"y": 2, "m": 1}
NUMBER = re.compile(r"-?(0x[0-9a-fA-F]+|\d+)")
TOKEN = re.compile(r"\s*(&&|\|\||!=|<=|>=|[!()=<>]|\"[^\"]*\"|'[^']*'|\$\([^)]*\)|[\w.+-]+)")


def kconfig_value(cfg, word):
    """A word of a Kconfig expression as a string: a symbol's value in cfg
    ("n" unset), a constant as it is."""
    if word[0] in "\"'":
        return word[1:-1]
    if word in ("y", "m", "n") or NUMBER.fullmatch(word):
        return word
    value = cfg.opts.get("CONFIG_" + word, "n")
    return value[1:-1] if len(value) > 1 and value[0] == value[-1] == '"' else value


def evaluate(expr, cfg):
    """A Kconfig expression's tristate value by cfg (2 y, 1 m, 0 n); None
    where it uses a macro or does not read."""
    tokens, pos, expr = [], 0, expr.strip()
    while pos < len(expr):
        m = TOKEN.match(expr, pos)
        if not m or m.group(1).startswith("$("):
            return None
        tokens.append(m.group(1))
        pos = m.end()
    at = [0]

    def peek():
        return tokens[at[0]] if at[0] < len(tokens) else None

    def take():
        at[0] += 1
        return tokens[at[0] - 1]

    def either():
        v = both()
        while peek() == "||":
            take()
            v = max(v, both())
        return v

    def both():
        v = unary()
        while peek() == "&&":
            take()
            v = min(v, unary())
        return v

    def unary():
        if peek() == "!":
            take()
            return 2 - unary()
        if peek() == "(":
            take()
            v = either()
            if take() != ")":
                raise ValueError(expr)
            return v
        left = take()
        if left in ("(", ")", "!", "&&", "||", "=", "!=", "<", ">", "<=", ">="):
            raise ValueError(expr)
        a = kconfig_value(cfg, left)
        if peek() not in ("=", "!=", "<", ">", "<=", ">="):
            return TRISTATE.get(a, 0)
        op, b = take(), kconfig_value(cfg, take())
        if op in ("=", "!="):
            return 2 if (a == b) == (op == "=") else 0
        try:
            a, b = int(a, 0), int(b, 0)
        except ValueError:
            pass
        return 2 if {"<": a < b, ">": a > b, "<=": a <= b, ">=": a >= b}[op] else 0

    try:
        v = either()
    except (IndexError, ValueError, TypeError):
        return None
    return v if at[0] == len(tokens) else None


def annotate(expr, cfg):
    """expr with each symbol's value after it, as menuconfig shows a
    dependency: LEDS_CLASS_FLASH [=n]."""
    def one(m):
        word = m.group(0)
        if word[0] in "\"'$" or word in ("y", "m", "n") or NUMBER.fullmatch(word):
            return word
        return f"{word} [={kconfig_value(cfg, word)}]"
    return re.sub(r"\"[^\"]*\"|'[^']*'|\$\([^)]*\)|\b\w+\b", one, " ".join(expr.split()))


def uncomment(line):
    """line without a # comment outside quotes."""
    quote = None
    for i, c in enumerate(line):
        if quote:
            quote = None if c == quote else quote
        elif c in "\"'":
            quote = c
        elif c == "#":
            return line[:i].rstrip()
    return line


class Kconfig:
    """The kernel's Kconfig files under srctree, read as far as saying why
    an option did not take a value: each symbol's definitions (its type,
    its prompts and their conditions, its dependencies: its own `depends
    on`, the `if` blocks, menus and choices around it and around the
    `source` lines that read its file) and what selects it. Of the macros
    only $(SRCARCH) and $(ARCH) are expanded: a `source` naming another is
    not followed, a dependency using one is not judged."""

    SRCARCH = {"x86_64": "x86", "i386": "x86", "sparc64": "sparc"}

    def __init__(self, srctree, arch):
        if not os.path.isfile(os.path.join(srctree, "Kconfig")):
            raise OSError(f"{srctree}: no Kconfig there")
        self.srctree = srctree
        self.macros = {"$(ARCH)": arch or "", "$(SRCARCH)": self.SRCARCH.get(arch, arch or "")}
        self.defs = {}
        self.selects = {}
        self.read("Kconfig", [], ())

    def lines(self, path):
        with open(os.path.join(self.srctree, path), encoding="utf-8", errors="replace") as f:
            text = f.read()
        return re.sub(r"\\\n", " ", text).split("\n")

    def read(self, path, around, reading):
        stack, blocks, entry, help_indent = list(around), [], None, None
        for line in self.lines(path):
            line = line.expandtabs(8)
            words = uncomment(line.strip())
            if help_indent is not None:
                indent = len(line) - len(line.lstrip())
                if not line.strip():
                    continue
                if help_indent == 0 and indent > 0:
                    help_indent = indent
                if indent > 0 and indent >= help_indent:
                    continue
                help_indent = None
            if not words:
                continue
            word, _, rest = words.partition(" ")
            rest = rest.strip()
            if word in ("config", "menuconfig"):
                entry = {"name": rest.split()[0], "deps": list(stack), "type": None, "prompts": []}
                self.defs.setdefault(entry["name"], []).append(entry)
            elif word in ("menu", "choice"):
                blocks.append(0)
                entry = "block"
            elif word == "if":
                stack.append(rest)
                blocks.append(1)
                entry = None
            elif word in ("endif", "endmenu", "endchoice"):
                if blocks:
                    del stack[len(stack) - blocks.pop():]
                entry = None
            elif word in ("source", "rsource", "osource", "orsource"):
                self.source(word, rest.strip("\"'"), path, stack, reading)
                entry = None
            elif word in ("comment", "mainmenu"):
                entry = None
            elif word == "depends" and rest.startswith("on "):
                expr = rest[3:].strip()
                if entry == "block":
                    stack.append(expr)
                    blocks[-1] += 1
                elif isinstance(entry, dict):
                    entry["deps"].append(expr)
            elif word in ("help", "---help---"):
                help_indent = 0
            elif not isinstance(entry, dict):
                continue
            elif word == "select":
                m = re.match(r"(\w+)(?:\s+if\s+(.*))?$", rest)
                if m:
                    self.selects.setdefault(m.group(1), []).append((entry["name"], m.group(2)))
            elif word in ("bool", "boolean", "tristate", "string", "int", "hex", "def_bool", "def_tristate",
                          "prompt"):
                if word != "prompt":
                    entry["type"] = {"boolean": "bool", "def_bool": "bool", "def_tristate": "tristate"}.get(word, word)
                m = re.match(r"(\"[^\"]*\"|'[^']*')\s*(?:if\s+(.*))?$", rest)
                if m and not word.startswith("def_"):
                    entry["prompts"].append(m.group(2))

    def source(self, word, target, path, stack, reading):
        for macro, value in self.macros.items():
            target = target.replace(macro, value)
        if "$(" in target:
            return
        if word in ("rsource", "orsource"):
            target = os.path.join(os.path.dirname(path), target)
        found = sorted(glob.glob(os.path.join(glob.escape(self.srctree), target)))
        for full in found:
            rel = os.path.relpath(full, self.srctree)
            if rel not in reading and os.path.isfile(full):
                self.read(rel, stack, reading + (path,))

    def why(self, name, want, cfg):
        """What kept the option name from the value want (None: off), as
        lines; None if no Kconfig file defines it."""
        defs = self.defs.get(name)
        if not defs:
            return None
        reasons = []
        if want is None:
            for by, cond in self.selects.get(name, ()):
                got = cfg.opts.get("CONFIG_" + by)
                if got in ("y", "m") and (cond is None or evaluate(cond, cfg) != 0):
                    reasons.append(f"selected by {by} [={got}]")
        elif want == "m" and all(d["type"] == "bool" for d in defs):
            reasons.append("a bool has no m")
        else:
            # A bool whose dependency is m can still be y.
            unmet = []
            for d in defs:
                need = 2 if want == "y" and d["type"] in ("tristate", None) else 1
                values = [(e, evaluate(e, cfg)) for e in d["deps"]]
                unmet.append([e for e, v in values if v is not None and v < need])
            if all(unmet):
                for e in (e for exprs in unmet for e in exprs):
                    line = "depends on " + annotate(e, cfg)
                    if line not in reasons:
                        reasons.append(line)
        conds = [c for d in defs for c in d["prompts"]]
        if not reasons and not conds:
            reasons.append("it has no prompt: only a select or its default sets it")
        elif not reasons and all(c is not None and evaluate(c, cfg) == 0 for c in conds):
            reasons += [f"its prompt shows only if {annotate(c, cfg)}" for c in conds]
        return reasons


def landing(cfg, settings, srctree=None):
    """The fragments' settings (read_fragments') cfg does not have: (line,
    whether the kernel has no such option at all) each; srctree's Kconfig,
    when given, says why; and a line to warn with if it cannot be read."""
    out, kconfig, note = [], None, None
    for name, (want, fragment) in settings.items():
        got = cfg.opts.get(name)
        if want == got or (want == "m" and got == "y"):
            continue
        if srctree and kconfig is None and note is None:
            try:
                kconfig = Kconfig(srctree, cfg.arch)
            except OSError as e:
                note = f"fragment: {e}: what capped each value is not named (--kconfig)"
        state = {None: "not set", "y": "built in", "m": "a module"}.get(got, got)
        line = f"fragment: {name}={want or 'n'} ({fragment}) did not land, it is {state}"
        reasons = kconfig.why(name[len("CONFIG_"):], want, cfg) if kconfig else []
        if reasons is None:
            line += f": not an option of this kernel (no config {name[len('CONFIG_'):]} in its Kconfig)"
        elif reasons:
            line += ": " + "; ".join(reasons)
        out.append((line, reasons is None))
    return out, note


def check(cfg, tier, require=(), fragments=None, kconfig=None, crypt=""):
    """The errors and the warnings, each a line; require: --require's
    items (HARDEN among them: the hardening items are errors); fragments:
    read_fragments' settings, kconfig the kernel's source tree; crypt:
    --crypt's flag, "" where the data is not encrypted."""
    errors, warnings = [], []
    v = cfg.version
    if v < FLOOR:
        errors.append(f"version: Linux {vstr(v)} is below {vstr(FLOOR)}, systemd 259's floor: not supported "
                      "(24-sku-framework.md §8.10)")
    elif tier == 2 and v < TIER2_OFFICIAL:
        warnings.append(f"tier 2: Linux {vstr(v)}: vendor kernels 5.4 to 5.9 are case by case, supported from "
                        f"{vstr(TIER2_OFFICIAL)} (Android's GKI kernels)")
    for part, test, why in REQUIRED:
        lacking = test(cfg)
        if lacking:
            errors.append(f"{part}: {lacking}: {why}")
    for item in require:
        if item == HARDEN:
            continue
        lacking = requirement(item)(cfg)
        if lacking:
            errors.append(f"build: {lacking}: this build needs it besides the contract (--require)")
    lines, note = landing(cfg, fragments or {}, kconfig)
    for line, unknown in lines:
        (warnings if unknown and tier == 2 else errors).append(line)
    if note:
        warnings.append(note)
    for kind, name, test, loss, tier1 in DEGRADABLE:
        lacking = test(cfg)
        if not lacking:
            continue
        line = f"{kind} {name}: {lacking}: {loss}"
        if tier == 1 and tier1 is True:
            errors.append(line + " (required on tier 1)")
        elif tier == 1 and tier1 == "crypt" and crypt:
            errors.append(line + f" (required on tier 1 with crypt {crypt})")
        else:
            warnings.append(line)
    for name, test, loss in HARDENING:
        lacking = test(cfg)
        if not lacking:
            continue
        line = f"hardening {name}: {lacking}: {loss}"
        if HARDEN in require and tier == 1:
            errors.append(line + f" (this build asks for it: --require {HARDEN})")
        else:
            warnings.append(line)
    for name, test, gets in SANDBOX_GAPS:
        found = test(cfg)
        if found:
            warnings.append(f"sandbox {name}: {found}: {gets}")
    return errors, warnings


RUN = "run.do_phone_kernel_contract"


def configured(build):
    """The run files of the kernels build has configured: of each recipe for
    each machine (tmp/work/<machine>/<recipe>/), its version configured
    last; and (run file, the later one) for each version passed over."""
    by_recipe = {}
    for run in glob.glob(os.path.join(glob.escape(build), "tmp", "work", "*", "*", "*", "temp", RUN)):
        by_recipe.setdefault(os.path.dirname(os.path.dirname(os.path.dirname(run))), []).append(run)
    runs, older = [], []
    for recipe in sorted(by_recipe):
        found = sorted(by_recipe[recipe], key=lambda r: os.path.getmtime(r) if os.path.exists(r) else 0, reverse=True)
        runs.append(found[0])
        older += [(run, found[0]) for run in found[1:]]
    return runs, older


def task_arguments(run):
    """What the task gave check in its run file: [the .config, --tier, ...];
    None if it ran no check."""
    with open(run, encoding="utf-8", errors="replace") as f:
        for line in f:
            if "kernel-contract.py" not in line:
                continue
            words = shlex.split(line)
            for i, word in enumerate(words[:-1]):
                if os.path.basename(word) == "kernel-contract.py" and words[i + 1] == "check":
                    return words[i + 2:]
    return None


def local(path, workdir, build=None):
    """path as the build named it (kas-container's /work/build/tmp/work/...)
    under workdir, the recipe's work directory found here, or under build's
    tmp/work-shared (the kernel's source tree)."""
    tail = "/" + "/".join(os.path.normpath(workdir).split("/")[-3:]) + "/"
    _, found, rest = path.partition(tail)
    if found:
        return os.path.join(workdir, rest)
    _, found, rest = path.partition("/tmp/work-shared/")
    return os.path.join(build, "tmp", "work-shared", rest) if found and build else path


PATHS = ("--kconfig", "--fragment")


def local_arguments(args, workdir, build):
    """check's arguments as the task gave them, with the paths (the
    .config, --kconfig, --fragment) found here; a source tree whose link
    points into kas-container followed here."""
    out = [local(args[0], workdir, build)]
    for i, arg in enumerate(args[1:], 1):
        if args[i - 1] not in PATHS:
            out.append(arg)
            continue
        path = local(arg, workdir, build)
        if os.path.islink(path) and not os.path.exists(path):
            path = local(os.readlink(path), workdir, build)
        out.append(path)
    return out


def built(build):
    """check on each kernel build has configured; built's exit status."""
    runs, older = configured(build)

    def name(run):
        return os.path.relpath(os.path.dirname(os.path.dirname(run)), build)

    for run, later in older:
        print(f"{name(run)}: passed over, {name(later)} configured later")
    if not runs:
        print(f"kernel-contract: {build}: no kernel configured here (no tmp/work/*/*/*/temp/{RUN}, which "
              "phone-kernel.inc's task leaves in each kernel it checks)", file=sys.stderr)
        return 2
    failed = {}
    for run in runs:
        try:
            args, why = task_arguments(run), "no kernel-contract.py check in it"
        except (OSError, ValueError) as e:
            args, why = None, e
        if not args:
            print(f"kernel-contract: {run}: {why}", file=sys.stderr)
            failed[name(run)] = 2
            continue
        shown = [arg for i, arg in enumerate(args[1:], 1) if arg not in PATHS and args[i - 1] not in PATHS]
        fragments = sum(1 for arg in args[1:] if arg == "--fragment")
        print(f"{name(run)}: {shlex.join(shown)}{f' with {fragments} fragments' if fragments else ''} "
              f"(temp/{os.path.basename(os.path.realpath(run))})")
        try:
            code = main(["check", *local_arguments(args, os.path.dirname(os.path.dirname(run)), build)])
        except SystemExit as e:
            code = e.code
        if code:
            failed[name(run)] = code
    fails = [n for n, code in failed.items() if code == 1]
    unchecked = [n for n, code in failed.items() if code != 1]
    parts = [f"today's check fails on {len(fails)} ({', '.join(fails)})"] if fails else []
    parts += [f"{len(unchecked)} not checked ({', '.join(unchecked)})"] if unchecked else []
    said = "; ".join(parts) or "today's check holds on each"
    print(f"{len(runs)} kernels configured in {build}: {said} (24-sku-framework.md §8.10.2)")
    return 1 if fails else 2 if unchecked else 0


def main(argv=None):
    ap = argparse.ArgumentParser(prog="kernel-contract.py", description=__doc__.split("\n\n")[0])
    sub = ap.add_subparsers(dest="cmd", required=True)
    c = sub.add_parser("check", help="hold a kernel's .config against the contract")
    c.add_argument("config", help="the kernel's .config")
    c.add_argument("--tier", type=int, choices=(1, 2), default=1,
                   help="1: a mainline kernel Kario configures (the default); 2: a vendor kernel")
    c.add_argument("--version", help="the kernel's version, X.Y[.Z], where the .config's header lacks it")
    c.add_argument("--require", action="append", default=[], metavar='"CONFIG_X=v ..."',
                   help="options this build needs besides the contract, white-space separated (may be empty); "
                        f"{HARDEN}: the kernel's hardening items, errors then on tier 1")
    c.add_argument("--crypt", default="", choices=("",) + CRYPT, metavar="FLAG",
                   help=f"the board's [storage] crypt ({', '.join(CRYPT)}; empty, the default: its data is not "
                        "encrypted): fscrypt is then required on tier 1")
    c.add_argument("--fragment", action="append", default=[], metavar="CFG",
                   help="a configuration fragment of the kernel's recipe, in the order its build merged them: "
                        "each option the last one setting it sets must be in the .config")
    c.add_argument("--kconfig", metavar="DIR", help="the kernel's source tree: its Kconfig says why an option "
                                                    "did not take a fragment's value")
    b = sub.add_parser("built", help="check each kernel a Yocto build directory has configured, as its build did")
    b.add_argument("build", help="the build directory (its tmp/work/)")
    a = ap.parse_args(argv)
    if a.cmd == "built":
        return built(a.build)
    require = [item for arg in a.require for item in arg.split()]
    for item in require:
        if item != HARDEN and requirement(item) is None:
            ap.error(f"--require {item}: not CONFIG_X=value or {HARDEN}")
    version = None
    if a.version:
        m = re.fullmatch(r"(\d+)\.(\d+)(?:\.(\d+))?", a.version)
        if not m:
            ap.error(f"--version {a.version}: not X.Y or X.Y.Z")
        version = tuple(int(n or 0) for n in m.groups())
    try:
        with open(a.config, encoding="utf-8", errors="replace") as f:
            cfg = Config(f.read(), version)
        fragments = read_fragments(a.fragment)
    except OSError as e:
        print(f"kernel-contract: {e}", file=sys.stderr)
        return 2
    if cfg.version is None:
        print(f"kernel-contract: {a.config}: no version (its header line `# Linux/<arch> X.Y.Z Kernel Configuration`): "
              "give --version", file=sys.stderr)
        return 2
    if not cfg.opts:
        print(f"kernel-contract: {a.config}: no CONFIG_ options", file=sys.stderr)
        return 2
    errors, warnings = check(cfg, a.tier, require, fragments, a.kconfig, a.crypt)
    print(f"{a.config}: Linux {vstr(cfg.version)}, tier {a.tier}{f', crypt {a.crypt}' if a.crypt else ''}")
    for e in errors:
        print("error: " + e)
    for w in warnings:
        print("warning: " + w)
    own = ", ".join(what for what, prefixes in (("--require", ("build: ", "hardening ")),
                                                ("its fragments", ("fragment: ",)))
                    if any(e.startswith(prefixes) for e in errors))
    broken = [e for e in errors if not e.startswith(("build: ", "hardening ", "fragment: "))]
    print(f"{len(errors)} errors, {len(warnings)} warnings: the contract {'does not hold' if broken else 'holds'}"
          f"{', this build needs more (' + own + ')' if own else ''} (24-sku-framework.md §8.10)")
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
