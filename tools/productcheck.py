#!/usr/bin/env python3
"""The checks of a user image (make product, 27-usb-typec.md §4.2): what a
SKU's build with yocto/kas/product.yml left in its work directory.

    productcheck.py [--package] [--release] [--key PEM] [--bsp DIR] [--version VERSION] SKU WORK

Each check is printed with what it read. Refused, with every problem at
once:
- with --version (make product VERSION=), an image that does not carry
  it: IMAGE_VERSION in its /usr/lib/os-release (PHONE_VERSION, which
  About phone shows too); without it the version it carries is printed,
  none for a development build's;
- phone-bringup (any of its packages), the bring-up probe or its plan
  (phone-fw-boardprobe, phone-sku-boardprobe), a developer tool
  (phone-fw-cryptbench), the mark that lets the selftest add a CA for an
  app (phone-fw-testca), a test applet host (phone-fw-applettest,
  Feiqian's feiqian-applets), an SSH server
  (openssh-sshd, or dropbear but as phone-devssh's) or a package built
  from a placeholder delivery (a name ending in -demo) in the image's
  package manifest;
- an account without a password in the image's /etc/passwd and
  /etc/shadow (the deployed ext4, read with e2fsprogs' debugfs; QEMU's
  A/B build deploys it only as its slot image, .ext4.verity), root with
  one, or the developer account (dev) with one;
- in the image's units (with their drop-ins): an SSH server that is not
  masked and logs in root (no -w), takes passwords (no -s, or -B) or is
  openssh's; one started at boot; phone-devssh@ for more than the
  developer account (-G dev) on the cable's address (-p 10.71.0.1:PORT)
  and link (-l), with keys of its own (-D); a key in the image for an SSH
  server to take (an authorized_keys of -D's directories or of an
  account's home that is not empty); a developer account other than uid
  and gid 2000 in no group but its own;
- no system.conf of the system bus, or a policy of it (system.conf, the
  system.d directories) that lets anyone own a name or call a service
  but the bus and systemd's, which look at each caller (RAUC's and
  BlueZ's own did), or gives the developer account anything;
- a system service running as a user of its own that the image does not
  let open a socket, device node or bus name it must (tools/svcaccess.py's
  table, 17-app-sandbox.md §5.8: the file in the image, what it says and
  what the service's user needs; for a file of kario-bsp's, the commit
  yocto/kas/phone-fajita.yml pins it at);
- no "phone-modsig-check: PASS" in phone-image's do_image_qa log;
- the kernel's .config without CONFIG_LOCK_DOWN_KERNEL_FORCE_INTEGRITY=y
  (phone-lockdown.cfg: what refuses unsigned modules, MODULE_SIG_FORCE
  being unset);
- for a board with an A/B layout, a file tools/factorypkg.py flashes
  missing from the firmware package (tools/sku.py package) or not this
  build's; for a board whose coprocessors' firmware the image holds (its
  [firmware], which phone-fwcheck checks), no pass of phone-fwcheck in
  the do_image_qa log: its warning (a missing file let through), a file
  missing, or no listing (it did not run); for a board that keeps its
  coprocessors' firmware in its own partitions ([partitions] firmware,
  the 6T's), a package under a vendor's licence (CLOSED, or "proprietary"
  in its name in any case) in the image or its initramfs (Yocto's
  license.manifest of each): the image is handed
  on without it, and phone-initramfs links the phone's own at boot
  (39-oneplus-6t.md §10; yocto/kas/fajita-closedfw.yml's development
  images hold it);
- for a board whose bootloader checks vbmeta (Kario's ABL), an AVB key
  built into the build's LinuxLoader.efi other than --key (kario-bsp's
  scripts/abl_check.py --built, with the package's abl-unsigned.elf).

With --release (make product's, but with PRODUCT_DEV=1: an engineering
build, which the last line then names), refused too:
- a development key: RAUC's keyring in the image, the kernel's module
  signing certificate (certs/signing_key.x509 beside its .config) or the
  AVB key of a vbmeta or vbmeta_system deployed, whose subject says
  "(development)" or whose public key yocto/ota-keys.sh's record
  (development-keys.txt, in --key's directory and WORK/ota-keys) lists;
- RAUC's system.conf in the image without min-bundle-version (make product
  VERSION= sets it; with --version, another one);
- phone-storesrv or phone-pushgw starting at boot without the mark
  phone-services leaves where the product layer names the cloud's
  (/usr/share/phone/services/store, /push); Feiqian (the package
  feiqian) without the drop-in its recipe installs in a product's build
  alone, without which phone-paysrv runs its stand-ins
  (/usr/lib/systemd/system/phone-paysrv.service.d/no-stand-ins.conf);
- an example app's server (phone-chatsrv) starting at boot.

--package collects the firmware package first, as make sku does, where the
board has one; a whole phone has none (its flash script writes the
build's images). --key: the AVB public key the build signed with (default
WORK/ota-keys/avb.pub.pem). --bsp: the kario-bsp checkout (default
build/kario-bsp).
"""
import argparse
import base64
import binascii
import configparser
import glob
import hashlib
import os
import posixpath
import re
import shlex
import shutil
import struct
import subprocess
import sys
import tempfile

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import factorypkg  # noqa: E402
import sku  # noqa: E402
import svcaccess  # noqa: E402

IMAGE = "phone-image"
BRINGUP = "phone-bringup"
# A board's bring-up probe and the SKU's plan it reads, which phone-fw and
# phone-sku only recommend: development images take them, product.yml's
# BAD_RECOMMENDATIONS leaves them out (46-qcm6490-checklist.md §1.5).
PROBE = ("phone-fw-boardprobe", "phone-sku-boardprobe")
# The developers' tools that phone-fw only recommends, likewise: the data
# encryption's checks and measurements, which wipe a partition and
# remount the data file system (43-phone-partitions.md §11.7, §11.8).
DEV_TOOLS = ("phone-fw-cryptbench",)
# The mark without which phone-sandbox binds no CA bundle over an app's
# system one (17-app-sandbox.md, the selftest's fetch-trust), likewise: a
# user image without it has no way to add a CA to an app.
TEST_CA = "phone-fw-testca"
# The test applet host (30-nfc.md §6.3.1), which only QEMU's images
# install: a phone's eSE is the chip's, whose applets nfcd hosts none of.
APPLET_TEST_HOST = "phone-fw-applettest"
# Feiqian's host of its stand-in e-CNY hard wallet in that simulated
# element, likewise: its layer adds it to QEMU's images alone (feiqian's
# phone-image.bbappend).
FEIQIAN_APPLETS = "feiqian-applets"
SSH_SERVERS = ("dropbear", "openssh-sshd")
# What a vendor has not delivered yet is stood in for by a placeholder
# delivery (24-sku-framework.md §8: the DEMO placeholders), whose
# packages' names end so; the rule is the suffix alone.
PLACEHOLDER = "-demo"
# The user image's one SSH server (27-usb-typec.md §4.2): dropbear for the
# developer account on the cable, which the Shell starts.
DEVSSH = "phone-devssh"
DEVSSH_UNIT = "phone-devssh@.service"
DEV_USER, DEV_ID, DEV_ADDR = "dev", "2000", "10.71.0.1"
UNIT_DIRS = ("/etc/systemd/system", "/usr/lib/systemd/system", "/lib/systemd/system")
# dropbear's options that take a value (svr-runopts.c): the rest of the
# word, or the next one; the other letters are flags and combine.
DROPBEAR_VALUES = set("bcdrDpPlGWKITA2")
MODSIG_PASS = "phone-modsig-check: PASS"
# phone-fwcheck.bbclass in the do_image_qa log: its note whenever it ran,
# with phone-fw-check.py's listing, whose last line counts the files; its
# warning where a missing file did not fail the build. product.yml's
# PHONE_FIRMWARE_STRICT = "1" is in local.conf, which a machine config,
# parsed after it, overrides.
FWCHECK_RAN = re.compile(r"(?m)^NOTE: phone-fwcheck: the firmware (\S+) names, and where the image has it:$")
FWCHECK_COUNT = re.compile(r"(?m)^(\d+) file\(s\) the enabled nodes of (\S+) load: (\d+) in the image, (\d+) missing ")
FWCHECK_WARNED = re.compile(r"(?m)^WARNING: the image lacks firmware that (\S+) names:$")
LOCKDOWN = "CONFIG_LOCK_DOWN_KERNEL_FORCE_INTEGRITY=y"
# os-release's own file; /etc/os-release links to it.
OS_RELEASE = "/usr/lib/os-release"
OK, FAIL, NOT_HERE = "ok", "FAIL", "-"
# The system bus's policies (17-app-sandbox.md §5.8): dbus-daemon reads
# system.conf and every file of the system.d directories. Every service's
# user and the developer account reach the bus, so a service that anyone
# may call is theirs to drive: meta-phone puts policies for root in place
# of ModemManager's, RAUC's and BlueZ's, which let anyone in; what a
# board's packages bring is seen here alone.
BUS_FILES = ("/usr/share/dbus-1/system.conf", "/etc/dbus-1/system.conf", "/etc/dbus-1/system-local.conf")
BUS_DIRS = ("/usr/share/dbus-1/system.d", "/etc/dbus-1/system.d")
# Those that look at each caller themselves: the bus, and systemd's
# services (polkit, or root alone where polkit is not built).
BUS_SELF_CHECKED = {"org.freedesktop.DBus"} | {f"org.freedesktop.{n}1" for n in (
    "systemd", "login", "hostname", "locale", "timedate", "resolve", "network", "timesync", "oom", "machine",
    "import", "portable", "home", "sysupdate")}
# What anyone may ask of any service: whether it is there, what it offers.
BUS_HARMLESS = {"org.freedesktop.DBus.Peer", "org.freedesktop.DBus.Introspectable"}
# yocto/ota-keys.sh's keys: their certificates' subjects say so, and its
# record beside them lists each one's public key by the SHA-256 of its DER
# SubjectPublicKeyInfo (openssl pkey -pubin -outform DER); an AVB key has
# no subject.
DEVELOPMENT = "(development)"
RECORD = "development-keys.txt"
# RAUC reads the first of these there is; its /run one is not an image's.
RAUC_CONFS = ("/etc/rauc/system.conf", "/usr/lib/rauc/system.conf")
# vbmeta holds an RSA key as its size in bits, a word for the verifier and
# the modulus; AVB's exponent is 65537. rsaEncryption's AlgorithmIdentifier
# starts its SubjectPublicKeyInfo.
AVB_EXPONENT = 65537
RSA_ALGORITHM = bytes.fromhex("300d06092a864886f70d0101010500")
NAME_TYPES = {b"\x55\x04\x03": "CN", b"\x55\x04\x06": "C", b"\x55\x04\x0a": "O", b"\x55\x04\x0b": "OU"}
# The stand-ins for the cloud's servers stand down where phone-services
# leaves the mark of the product's (11-platform-architecture.md §15).
SERVICE_MARKS = "/usr/share/phone/services"
STAND_INS = (("phone-storesrv.service", "store"), ("phone-pushgw.service", "push"))
# Feiqian's server runs stand-ins of its own (the partner paying demo
# codes, the e-CNY institution, the TSMs with the simulated element's
# test keys) but where its recipe installs this drop-in: in a product's
# build alone (feiqian's recipes-feiqian/feiqian/feiqian_0.1.bb).
FEIQIAN = "feiqian"
PAYSRV_NO_STAND_INS = "/usr/lib/systemd/system/phone-paysrv.service.d/no-stand-ins.conf"
# The example apps' servers, which development images alone take.
EXAMPLE_SERVERS = ("phone-chatsrv",)


class Fail(Exception):
    pass


def tool(name):
    """One of e2fsprogs: on PATH, in /sbin or /usr/sbin."""
    return shutil.which(name, path=os.pathsep.join((os.environ.get("PATH", ""), "/sbin", "/usr/sbin")))


def board_of(ident):
    s = sku.load("skus", ident)
    if "board" not in s:
        raise sku.Bad(f"{ident}: no board")
    board = sku.load("boards", s["board"])
    if "machine" not in board:
        raise sku.Bad(f"{ident}: board {board['id']} has no Yocto machine, so no image to check")
    return board


class Build:
    """Where a SKU's build in a work directory left what is checked."""

    def __init__(self, ident, work, key=None, bsp=None, version=None):
        self.ident, self.work, self.version = ident, os.path.abspath(work), version
        self.board = board_of(ident)
        self.machine = self.board["machine"]
        tmp = os.path.join(self.work, "build", "tmp")
        self.images = os.path.join(tmp, "deploy", "images")
        self.deploy = os.path.join(self.images, self.machine)
        self.image = os.path.join(self.deploy, f"{IMAGE}-{self.machine}.rootfs")
        # The image's work directory is by MACHINE_ARCH: the machine, - as _.
        self.qa_logs = os.path.join(tmp, "work", self.machine.replace("-", "_") + "-*", IMAGE, "*", "temp",
                                    "log.do_image_qa")
        self.config = os.path.join(tmp, "work-shared", self.machine, "kernel-build-artifacts", ".config")
        self.firmware = os.path.join(sku.OUT, ident, "firmware")
        self.key = os.path.abspath(key or os.path.join(self.work, "ota-keys", "avb.pub.pem"))
        self.bsp = os.path.abspath(bsp or os.path.join(sku.FW, "build", "kario-bsp"))

    def shown(self, path):
        rel = os.path.relpath(path, self.work)
        return sku.shown(path) if rel.startswith("..") else rel


def read(path):
    try:
        with open(path, encoding="utf-8", errors="replace") as f:
            return f.read()
    except OSError as e:
        raise Fail(f"cannot read {path}: {e.strerror}")


def same(a, b):
    """Whether two files hold the same bytes (sku.package links or copies)."""
    try:
        return os.path.samefile(a, b) or (os.path.getsize(a) == os.path.getsize(b) and sku.sha256(a) == sku.sha256(b))
    except OSError:
        return False


def packages_of(b):
    """The image's package manifest and the names it lists."""
    path = b.image + ".manifest"
    return path, [line.split()[0] for line in read(path).splitlines() if line.strip()]


def check_packages(b):
    path, names = packages_of(b)
    devssh = DEVSSH in names
    bad = sorted({n for n in names if n == BRINGUP or n.startswith(BRINGUP + "-") or n in PROBE or n in DEV_TOOLS
                  or n in (TEST_CA, APPLET_TEST_HOST, FEIQIAN_APPLETS)
                  or n in SSH_SERVERS and not (n == "dropbear" and devssh)})
    demo = sorted({n for n in names if n.endswith(PLACEHOLDER)})
    said = [", ".join(bad)] if bad else []
    if demo:
        said.append(f"{', '.join(demo)} (of a placeholder delivery: *{PLACEHOLDER})")
    if said:
        raise Fail(f"{b.shown(path)} has {'; '.join(said)}")
    placeholder = f"no package of a placeholder delivery (*{PLACEHOLDER})"
    probe = (f"no bring-up probe ({', '.join(PROBE)}), no developer tool ({', '.join(DEV_TOOLS)}), "
             f"no test CA's mark ({TEST_CA}), no test applet host ({APPLET_TEST_HOST}, {FEIQIAN_APPLETS})")
    if devssh and "dropbear" in names:
        return f"{len(names)} in {b.shown(path)}, no {BRINGUP}, {probe}, no SSH server but {DEVSSH}'s dropbear, {placeholder}"
    return f"{len(names)} in {b.shown(path)}, no {BRINGUP}, {probe}, no SSH server ({', '.join(SSH_SERVERS)}), {placeholder}"


def image_file(debugfs, img, path):
    """A file of an ext4 image, or None when it has none."""
    r = subprocess.run([debugfs, "-R", f"cat {path}", img], capture_output=True, text=True, errors="replace")
    if "File not found" in r.stderr:
        return None
    if r.returncode != 0 or "while trying to open" in r.stderr or "not open" in r.stderr:
        last = r.stderr.strip().splitlines()[-1:] or [f"exit {r.returncode}"]
        raise Fail(f"debugfs cannot read {img}: {last[0]}")
    return r.stdout


def password_fields(text):
    for line in text.splitlines():
        parts = line.split(":")
        if len(parts) > 1 and parts[0]:
            yield parts[0], parts[1]


def image_tree(debugfs, img, path, dest):
    """Copies a directory of an ext4 image into dest (debugfs rdump, links
    as links); its copy, or None when the image has none."""
    os.makedirs(dest, exist_ok=True)
    subprocess.run([debugfs, "-R", f"rdump {path} {dest}", img], capture_output=True, text=True, errors="replace")
    # The copies take the image's modes, which could keep them from being
    # listed or removed. Their links point into the image, not here: never
    # followed.
    for d, subs, _ in os.walk(dest):
        for s in subs:
            if not os.path.islink(os.path.join(d, s)):
                os.chmod(os.path.join(d, s), 0o755)
    top = os.path.join(dest, os.path.basename(path))
    return top if os.path.isdir(top) and not os.path.islink(top) else None


def image_ext4(b):
    """The deployed ext4, or the slot image (phone-verity: the same file
    system with its hash tree after it) where it is all there is."""
    img = b.image + ".ext4"
    if not os.path.isfile(img) and os.path.isfile(img + ".verity"):
        img += ".verity"
    if not os.path.isfile(img):
        raise Fail(f"no {b.shown(img)}")
    debugfs = tool("debugfs")
    if not debugfs:
        raise Fail("no debugfs (e2fsprogs) here to read the image's files")
    return debugfs, img


def accounts_of(debugfs, img, shown):
    """{account: password field} of the image, the field from /etc/shadow
    where /etc/passwd says "x" ("*" when it lacks the account, which then
    cannot log in), and /etc/passwd's lines split."""
    passwd = image_file(debugfs, img, "/etc/passwd")
    if passwd is None:
        raise Fail(f"{shown} has no /etc/passwd")
    shadow = dict(password_fields(image_file(debugfs, img, "/etc/shadow") or ""))
    accounts = {name: shadow.get(name, "*") if pw == "x" else pw for name, pw in password_fields(passwd)}
    return accounts, [line.split(":") for line in passwd.splitlines() if line.count(":") >= 6]


def locked(pw):
    """A password field no password matches: none ("*") or locked ("!")."""
    return pw[:1] in ("*", "!")


def check_passwords(b):
    debugfs, img = image_ext4(b)
    accounts, _ = accounts_of(debugfs, img, b.shown(img))
    empty = sorted(n for n, pw in accounts.items() if pw == "")
    if empty:
        raise Fail(f"{b.shown(img)}: no password for {', '.join(empty)}")
    with_one = [n for n in ("root", DEV_USER) if n in accounts and not locked(accounts[n])]
    if with_one:
        raise Fail(f"{b.shown(img)}: a password for {', '.join(with_one)} (root is locked, and the developer account "
                   "logs in with keys only)")
    said = "no root" if "root" not in accounts else "root locked"
    if DEV_USER in accounts:
        said += f", {DEV_USER} locked"
    return f"{said}, none of the {len(accounts)} accounts without a password ({b.shown(img)}: /etc/passwd, /etc/shadow)"


def env_file(text):
    """An EnvironmentFile's variables (/etc/default/dropbear's)."""
    out = {}
    for line in (text or "").splitlines():
        m = re.match(r"\s*([A-Za-z_]\w*)=(.*)$", line)
        if m:
            v = m.group(2).strip()
            if len(v) >= 2 and v[0] == v[-1] and v[0] in "\"'":
                v = v[1:-1]
            out[m.group(1)] = v
    return out


def check_version(b):
    debugfs, img = image_ext4(b)
    where = f"IMAGE_VERSION in {b.shown(img)}: {OS_RELEASE}"
    carried = env_file(image_file(debugfs, img, OS_RELEASE)).get("IMAGE_VERSION", "")
    if b.version:
        if carried != b.version:
            raise Fail(f"{carried or 'none'}, not {b.version} (--version) ({where})")
        return f"{carried}, as asked ({where})"
    if carried:
        return f"{carried} ({where})"
    return f"none: a development build's (no {where}; make product VERSION= builds a release's)"


def exec_starts(texts):
    """The ExecStart= lines of a unit and its drop-ins in order, an empty
    one dropping those before it."""
    out = []
    for text in texts:
        for m in re.finditer(r"(?m)^\s*ExecStart\s*=(.*)$", re.sub(r"\\\n", " ", text)):
            out = out + [m.group(1).strip()] if m.group(1).strip() else []
    return out


def command(line, env):
    """A command line's words, its prefixes (-@:+!) off and $VAR, ${VAR}
    standing alone split from env, as systemd does for $VAR."""
    out = []
    try:
        words = shlex.split(line.lstrip("-@:+!"))
    except ValueError:
        words = line.lstrip("-@:+!").split()
    for w in words:
        m = re.fullmatch(r"\$\{?(\w+)\}?", w)
        out += env.get(m.group(1), "").split() if m else [w]
    return out


def dropbear_options(args):
    """dropbear's flags and its options' values ({letter: [value]})."""
    flags, values, i = set(), {}, 0
    while i < len(args):
        w, i = args[i], i + 1
        if not w.startswith("-"):
            continue
        for j, c in enumerate(w[1:], 1):
            if c in DROPBEAR_VALUES:
                v = w[j + 1:]
                if not v and i < len(args):
                    v, i = args[i], i + 1
                values.setdefault(c, []).append(v)
                break
            flags.add(c)
    return flags, values


def units_of(debugfs, img, tmp):
    """The image's units as systemd takes them: {name: text with its
    drop-ins} of those not masked, the masked names, and the names the
    .wants, .requires and .upholds directories start."""
    def copied(path, image_dir):
        """A copied file's text; a link's from the image, None for one to
        /dev/null (a mask)."""
        if not os.path.islink(path):
            return read(path) if os.path.isfile(path) else ""
        target = os.readlink(path)
        if target == "/dev/null":
            return None
        return image_file(debugfs, img, target if target.startswith("/") else f"{image_dir}/{target}") or ""

    found, drop_ins, started = {}, {}, set()
    for n, unit_dir in enumerate(UNIT_DIRS):
        top = image_tree(debugfs, img, unit_dir, os.path.join(tmp, str(n)))
        if top is None:
            continue
        for name in sorted(os.listdir(top)):
            path = os.path.join(top, name)
            if os.path.isdir(path) and not os.path.islink(path):
                if name.endswith((".wants", ".requires", ".upholds")):
                    started |= set(os.listdir(path))
                elif name.endswith(".d"):
                    for conf in sorted(os.listdir(path)):
                        if conf.endswith(".conf"):
                            drop_ins.setdefault(name[:-2], {}).setdefault(
                                conf, copied(os.path.join(path, conf), f"{unit_dir}/{name}") or "")
                continue
            if name not in found and name.endswith((".service", ".socket")):
                found[name] = copied(path, unit_dir)
    units = {name: [t] + [drop_ins.get(name, {})[c] for c in sorted(drop_ins.get(name, {}))]
             for name, t in found.items() if t is not None}
    return units, {name for name, t in found.items() if t is None}, started


def template(name):
    """The unit a name stands for: an instance's template (a@b.service:
    a@.service)."""
    base, at, rest = name.partition("@")
    return f"{base}@{rest[rest.rfind('.'):]}" if at else name


def check_ssh(b):
    debugfs, img = image_ext4(b)
    shown = b.shown(img)
    env = env_file(image_file(debugfs, img, "/etc/default/dropbear"))
    with tempfile.TemporaryDirectory() as tmp:
        units, masked, started = units_of(debugfs, img, tmp)
    bad, servers, key_dirs = [], {}, []
    for name, texts in sorted(units.items()):
        for line in exec_starts(texts):
            args = command(line, env)
            prog = os.path.basename(args[0]) if args else ""
            if prog == "sshd":
                bad.append(f"{name} runs openssh's sshd")
            if prog != "dropbear":
                continue
            flags, values = dropbear_options(args[1:])
            servers[name] = " ".join(args[1:])
            key_dirs += values.get("D", [])
            for flag, why in (("w", "without -w (root logs in)"), ("s", "without -s (passwords log in)")):
                if flag not in flags:
                    bad.append(f"{name}: dropbear {why}")
            if "B" in flags:
                bad.append(f"{name}: dropbear with -B (a blank password logs in)")
            if name == DEVSSH_UNIT:
                if values.get("G") != [DEV_USER]:
                    bad.append(f"{name}: not for the developer account alone (-G {DEV_USER})")
                if not values.get("D"):
                    bad.append(f"{name}: keys from the accounts' homes, not the Shell's (-D)")
                if not values.get("p") or any(not p.startswith(DEV_ADDR + ":") for p in values["p"]):
                    bad.append(f"{name}: listens beyond the cable's address (-p {DEV_ADDR}:PORT)")
                if not values.get("l"):
                    bad.append(f"{name}: not bound to the cable's link (-l)")
    for name in sorted(started):
        unit = template(name)
        if name.endswith(".socket"):
            unit = next((u for u in (name[:-7] + "@.service", name[:-7] + ".service") if u in units), unit)
        if unit in servers:
            bad.append(f"{name} starts at boot" + (" (the Shell starts it)" if unit == DEVSSH_UNIT else ""))
    _, passwd = accounts_of(debugfs, img, shown)
    keys = [f"{d.rstrip('/')}/authorized_keys" for d in key_dirs]
    keys += [f"{f[5].rstrip('/')}/.ssh/{k}" for f in passwd if f[5].startswith("/")
             for k in ("authorized_keys", "authorized_keys2")]
    bad += [f"{path} has keys" for path in sorted(set(keys)) if (image_file(debugfs, img, path) or "").strip()]
    if DEVSSH_UNIT in units:
        dev = next((f for f in passwd if f[0] == DEV_USER), None)
        groups = [line.split(":") for line in (image_file(debugfs, img, "/etc/group") or "").splitlines()
                  if line.count(":") >= 3]
        others = sorted(g[0] for g in groups if DEV_USER in g[3].split(",") and g[0] != DEV_USER)
        if dev is None or dev[2:4] != [DEV_ID, DEV_ID]:
            bad.append(f"no developer account {DEV_USER} of uid and gid {DEV_ID}" +
                       (f" ({':'.join(dev[2:4])})" if dev else ""))
        elif not any(g[0] == DEV_USER and g[2] == DEV_ID for g in groups):
            bad.append(f"no group {DEV_USER} of gid {DEV_ID}")
        if others:
            bad.append(f"{DEV_USER} is in {', '.join(others)}")
    if bad:
        raise Fail(f"{shown}: {'; '.join(bad)}")
    gone = ", ".join(sorted(n for n in masked if "dropbear" in n or "ssh" in n))
    if not servers:
        return f"no SSH server in the units of {shown}" + (f" ({gone} masked)" if gone else "")
    said = "; ".join(f"{n}: dropbear {a}" for n, a in sorted(servers.items()))
    return (f"{said}; none started at boot" + (f"; {gone} masked" if gone else "") + "; no keys in the image" +
            (f"; {DEV_USER} ({DEV_ID}) in no other group" if DEVSSH_UNIT in units else ""))


def bus_openings(files, passwd, groups):
    """What the system bus lets others than root do by the policies of
    files ({path: text}): (problems, grants), each "<who> may call <name>
    (<path>)" or "<who> may own <name> (<path>)". A problem is open to
    anyone (the default and mandatory contexts, at_console, user or group
    "*"): owning any name, or calling a service but those of
    BUS_SELF_CHECKED; or given to the developer account, by its name or
    a group of its. A grant names another user or a group with others
    than root in it (ModemManager's for phone-telephonyd). In a policy
    the last rule for a name counts; a deny there names the whole
    service. passwd and groups: /etc/passwd's and /etc/group's lines
    split."""
    import xml.etree.ElementTree as ET
    gids = {g[0]: g[2] for g in groups}
    problems, grants = [], []
    for path, text in sorted(files.items()):
        try:
            config = ET.fromstring(text)
        except ET.ParseError as e:
            problems.append(f"{path} is not a policy the bus reads ({e})")
            continue
        for policy in config.iter("policy"):
            a = policy.attrib
            anyone = (a.get("context") in ("default", "mandatory") or "at_console" in a
                      or "*" in (a.get("user"), a.get("group")))
            if anyone:
                who, members = "anyone", []
            elif a.get("user") in ("root", "0") or "user" not in a and "group" not in a:
                continue
            elif "user" in a:
                who, members = a["user"], [a["user"]]
            else:
                members = sorted({f[0] for f in passwd if len(f) > 3 and f[3] == gids.get(a["group"])} |
                                 {m for g in groups if g[0] == a["group"] for m in g[3].split(",") if m})
                members = [m for m in members if m != "root"]
                if not members:
                    continue
                who = f"group {a['group']} ({', '.join(members)})"
            refused = anyone or DEV_USER in members
            calls, owns = {}, {}
            for rule in policy:
                r, allow = rule.attrib, rule.tag == "allow"
                if "own" in r:
                    owns[r["own"]] = allow
                if "own_prefix" in r:
                    owns[r["own_prefix"] + ".*"] = allow
                name = r.get("send_destination")
                if "send_destination_prefix" in r:
                    name = r["send_destination_prefix"] + ".*"
                if name is None and allow and r.get("send_type") == "method_call" and "send_interface" not in r:
                    name = "*"
                if name is None:
                    continue
                whole = {k for k in r if k.startswith("send_")} <= {"send_destination", "send_destination_prefix",
                                                                     "send_type"}
                if allow and r.get("send_interface") not in BUS_HARMLESS:
                    calls[name] = True
                elif not allow and whole and r.get("send_type", "method_call") == "method_call":
                    calls[name] = False
            said = [f"{who} may call {n} ({path})" for n in sorted(n for n, on in calls.items()
                                                                     if on and not (anyone and n in BUS_SELF_CHECKED))]
            said += [f"{who} may own {n} ({path})" for n in sorted(n for n, on in owns.items() if on)]
            (problems if refused else grants).extend(said)
    return problems, grants


def check_bus(b):
    debugfs, img = image_ext4(b)
    shown = b.shown(img)
    files = {}
    for path in BUS_FILES:
        text = image_file(debugfs, img, path)
        if text is not None:
            files[path] = text
    if not any(path in files for path in BUS_FILES[:2]):
        raise Fail(f"{shown} has no system.conf of the system bus ({', '.join(BUS_FILES[:2])})")
    with tempfile.TemporaryDirectory() as tmp:
        for n, bus_dir in enumerate(BUS_DIRS):
            top = image_tree(debugfs, img, bus_dir, os.path.join(tmp, str(n)))
            for name in sorted(os.listdir(top)) if top else ():
                path = os.path.join(top, name)
                if not name.endswith(".conf"):
                    continue
                if os.path.islink(path):
                    target = os.readlink(path)
                    files[f"{bus_dir}/{name}"] = image_file(debugfs, img, target if target.startswith("/")
                                                            else f"{bus_dir}/{target}") or ""
                elif os.path.isfile(path):
                    files[f"{bus_dir}/{name}"] = read(path)
    _, passwd = accounts_of(debugfs, img, shown)
    groups = [line.split(":") for line in (image_file(debugfs, img, "/etc/group") or "").splitlines()
              if line.count(":") >= 3]
    problems, grants = bus_openings(files, passwd, groups)
    if problems:
        raise Fail(f"{shown}: {'; '.join(problems)}")
    return (f"{len(files)} policy file{'' if len(files) == 1 else 's'} of the system bus in {shown}: anyone may call "
            f"no service but the bus and systemd's, which look at each caller, and own no name" +
            "".join(f"; {g}" for g in grants))


def check_services(b):
    debugfs, img = image_ext4(b)
    with tempfile.TemporaryDirectory() as tmp:
        # What svcaccess.py reads, at its paths under tmp: the files its
        # socket units' conditions name once the units are there.
        for path in svcaccess.DIRS:
            image_tree(debugfs, img, path, tmp + os.path.dirname(path))
        for path in svcaccess.FILES + svcaccess.condition_files(tmp):
            got = image_file(debugfs, img, path)
            if got is not None:
                os.makedirs(tmp + os.path.dirname(path), exist_ok=True)
                with open(tmp + path, "w", encoding="utf-8") as f:
                    f.write(got)
        results = svcaccess.check(tmp)
    failed = [said for _, status, said in results if status == svcaccess.FAIL]
    if failed:
        raise Fail("; ".join(failed))
    held = [said for _, status, said in results if status == svcaccess.OK]
    skipped = [said for _, status, said in results if status == svcaccess.SKIP]
    if not held:
        return NOT_HERE, f"none of tools/svcaccess.py's services in {b.shown(img)}"
    return (f"{len(held)} of the {len(results)} rows of tools/svcaccess.py hold in {b.shown(img)}: {'; '.join(held)}" +
            (f"; not for this image: {'; '.join(skipped)}" if skipped else ""))


def qa_log(b):
    """The image's latest do_image_qa log and its text."""
    logs = sorted(glob.glob(b.qa_logs), key=os.path.getmtime)
    if not logs:
        raise Fail(f"no do_image_qa log of {IMAGE} ({b.shown(b.qa_logs)})")
    return logs[-1], read(logs[-1])


def check_modules(b):
    log, text = qa_log(b)
    if MODSIG_PASS not in text:
        raise Fail(f'no "{MODSIG_PASS}" in {b.shown(log)}')
    return f'"{MODSIG_PASS}" in {b.shown(log)}'


def check_lockdown(b):
    if LOCKDOWN not in read(b.config).splitlines():
        raise Fail(f"no {LOCKDOWN} in {b.shown(b.config)}: nothing refuses an unsigned module")
    return f"{LOCKDOWN} in {b.shown(b.config)}"


def flashed(board):
    """{package name: deploy suffix} of what tools/factorypkg.py writes of
    the board's A/B layout."""
    return {factorypkg.IMAGES[kind][1]: factorypkg.IMAGES[kind][0]
            for _, _, action, kind in sku.plan(board, "ab") if action == "write" and kind in factorypkg.IMAGES}


def firmware_package(b):
    """The firmware package of a board with an A/B layout; None for
    another."""
    p = b.board.get("partitions")
    if sku.is_phone(b.board) or not p or "ab" not in sku.layouts(p):
        return None
    want = flashed(b.board)
    missing = [name for name in sorted(want) if not os.path.isfile(os.path.join(b.firmware, name))]
    if missing:
        raise Fail(f"{b.shown(b.firmware)} lacks {', '.join(missing)}")
    other = [f"{name} is not {b.shown(f'{b.image}.{suffix}')}" for name, suffix in sorted(want.items())
             if not same(os.path.join(b.firmware, name), f"{b.image}.{suffix}")]
    if other:
        raise Fail(f"{b.shown(b.firmware)}: {'; '.join(other)}")
    return f"{', '.join(sorted(want))} in {b.shown(b.firmware)}, this build's"


def coprocessor_firmware(b):
    """phone-fwcheck's verdict, for a board whose coprocessors the SKU's
    overlay points at its [firmware]: the files the image must hold, which
    phone-fwcheck lists. None for another board (the 6T's, QEMU's)."""
    if not sku.firmware_labels(b.board):
        return None
    log, text = qa_log(b)
    ran = FWCHECK_RAN.search(text)
    if not ran:
        raise Fail(f"no listing of phone-fwcheck in {b.shown(log)}: the image's firmware check did not run")
    counts = FWCHECK_COUNT.findall(text, ran.end())
    short = [c for c in counts if c[3] != "0"]
    warned = FWCHECK_WARNED.search(text)
    if counts and not short and not warned:
        loaded, dtb, found, _ = counts[0]
        return f"phone-fwcheck passed in {b.shown(log)}: {found} of the {loaded} files {dtb} names in the image"
    why = 'warned instead of passing (PHONE_FIRMWARE_STRICT not "1")' if warned else "did not pass"
    c = (short or counts or [None])[0]
    said = f"{c[3]} of the {c[0]} files {c[1]} names not in the image" if c else f"no count of the files {ran[1]} names"
    raise Fail(f"phone-fwcheck {why} in {b.shown(log)}: {said}")


def closed_firmware(b):
    """For a board that keeps its coprocessors' firmware in its own
    partitions ([partitions] firmware): no package under a vendor's
    licence (sourcepkg.closed) in the image or its initramfs, by Yocto's
    licence manifest of each. None for another board."""
    if not (b.board.get("partitions") or {}).get("firmware"):
        return None
    import sourcepkg  # it imports this module, which may run as __main__: its Fail is another class
    try:
        images = sourcepkg.images_of(sourcepkg.Build(b.ident, b.work))
    except sourcepkg.Fail as e:
        raise Fail(str(e))
    held = []
    for image in images:
        bad = [f"{e.get('PACKAGE NAME', '?')} ({e['LICENSE']})" for e in image.entries
               if sourcepkg.closed(e.get("LICENSE", ""))]
        if bad:
            held.append(f"{b.shown(image.manifest)} has {', '.join(bad)}")
    own = "the coprocessors' firmware is the phone's own, linked from its partitions at boot ([partitions] firmware)"
    if held:
        raise Fail(f"{'; '.join(held)}: {own}, not the image's")
    return f"no package under {sourcepkg.CLOSED_SAID} in {', '.join(b.shown(i.manifest) for i in images)}: {own}"


def check_firmware(b):
    said, bad = [], []
    for part in (firmware_package, coprocessor_firmware, closed_firmware):
        try:
            got = part(b)
        except Fail as e:
            bad.append(str(e))
            continue
        if got:
            said.append(got)
    if bad:
        raise Fail("; ".join(bad))
    if said:
        return "; ".join(said)
    if sku.is_phone(b.board):
        return NOT_HERE, f"none: a whole phone's images are flashed as they are ({b.board.get('flash', 'no flash script yet')})"
    return NOT_HERE, "no A/B layout, of which tools/factorypkg.py flashes the images"


def check_abl(b):
    avb = sku.avb_checker(b.board)
    if avb != "bootloader":
        return NOT_HERE, f'the bootloader checks no vbmeta ([boot] avb = "{avb}"): no key built into it'
    elf = os.path.join(b.firmware, "abl-unsigned.elf")
    efi = os.path.join(b.deploy, "LinuxLoader.efi")
    script = os.path.join(b.bsp, "scripts", "abl_check.py")
    for path, what in ((elf, "abl-unsigned.elf in the firmware package"), (efi, "LinuxLoader.efi in the build"),
                       (b.key, "AVB public key (--key)"), (script, "scripts/abl_check.py in kario-bsp (--bsp)")):
        if not os.path.isfile(path):
            raise Fail(f"no {what}: {b.shown(path)}")
    if not same(elf, os.path.join(b.deploy, "abl-unsigned.elf")):
        raise Fail(f"{b.shown(elf)} is not {b.shown(os.path.join(b.deploy, 'abl-unsigned.elf'))}")
    return f"{sku.abl_check(efi, elf, b.key, b.bsp)} (key {b.key})"


def der_at(data, i):
    """The DER element at data[i]: its tag, where its contents start and
    where it ends."""
    if i + 2 > len(data):
        raise ValueError("cut short")
    tag, n, i = data[i], data[i + 1], i + 2
    if n & 0x80:
        k = n & 0x7F
        n, i = int.from_bytes(data[i:i + k], "big"), i + k
    if i + n > len(data):
        raise ValueError("cut short")
    return tag, i, i + n


def der_items(data, start, end):
    """The elements from start to end, each (tag, its contents' start, its
    end, its own start)."""
    out = []
    while start < end:
        tag, s, e = der_at(data, start)
        out.append((tag, s, e, start))
        start = e
    return out


def der(tag, body):
    if len(body) < 0x80:
        return bytes([tag, len(body)]) + body
    size = len(body).to_bytes((len(body).bit_length() + 7) // 8, "big")
    return bytes([tag, 0x80 | len(size)]) + size + body


def certificate(data):
    """A DER certificate's subject (O=..., CN=...) and its
    SubjectPublicKeyInfo."""
    try:
        _, s, e = der_at(data, 0)
        _, s, e = der_at(data, s)
        fields = der_items(data, s, e)
        # [0] version, serial number, signature, issuer, validity, subject.
        k = 1 if fields[0][0] == 0xA0 else 0
        subject, spki = fields[k + 4], fields[k + 5]
        names = []
        for rdn in der_items(data, subject[1], subject[2]):
            for attr in der_items(data, rdn[1], rdn[2]):
                kind, value = der_items(data, attr[1], attr[2])[:2]
                text = data[value[1]:value[2]].decode("utf-8", "replace")
                name = NAME_TYPES.get(bytes(data[kind[1]:kind[2]]))
                names.append(f"{name}={text}" if name else text)
    except (ValueError, IndexError):
        raise ValueError("not a DER certificate")
    return ", ".join(names), bytes(data[spki[3]:spki[2]])


def pem_blocks(text, label):
    """The DER of each PEM block of label in text."""
    try:
        return [base64.b64decode("".join(m.group(1).split()), validate=True)
                for m in re.finditer(rf"-----BEGIN {label}-----(.*?)-----END {label}-----", text, re.S)]
    except binascii.Error:
        raise ValueError(f"a {label} that is not base64")


def vbmeta_key(path):
    """The public key a vbmeta image is signed with: its kind (RSA-4096)
    and its SubjectPublicKeyInfo."""
    with open(path, "rb") as f:
        head = f.read(256)
        if len(head) < 256 or head[:4] != b"AVB0":
            raise ValueError("not a vbmeta image")
        auth, = struct.unpack_from(">Q", head, 12)
        offset, size = struct.unpack_from(">QQ", head, 64)
        if size == 0:
            raise ValueError("unsigned: no public key in it")
        f.seek(256 + auth + offset)
        key = f.read(min(size, 1 << 14))
    bits = struct.unpack_from(">I", key)[0] if len(key) >= 8 else 0
    if not bits or bits % 8 or len(key) < 8 + bits // 8:
        raise ValueError("a public key that does not read")
    n = int.from_bytes(key[8:8 + bits // 8], "big")
    ints = b"".join(der(0x02, v.to_bytes(v.bit_length() // 8 + 1, "big")) for v in (n, AVB_EXPONENT))
    return f"RSA-{bits}", der(0x30, RSA_ALGORITHM + der(0x03, b"\0" + der(0x30, ints)))


def development_keys(b):
    """{SHA-256 of a public key: its file} of the keys yocto/ota-keys.sh
    made, from its records in the build's key directories (--key's and
    WORK/ota-keys), and those of the directories that have none."""
    made, without = {}, []
    for d in sorted({os.path.dirname(b.key), os.path.join(b.work, "ota-keys")}):
        path = os.path.join(d, RECORD)
        if not os.path.isfile(path):
            if os.path.isdir(d):
                without.append(b.shown(d))
            continue
        for line in read(path).splitlines():
            words = line.split()
            if len(words) == 2 and re.fullmatch(r"[0-9a-f]{64}", words[0]):
                made.setdefault(words[0], f"{b.shown(d)}/{words[1]}")
    return made, without


def rauc_conf(debugfs, img):
    """RAUC's system.conf in the image, its path and its sections; (None,
    None) without one."""
    for path in RAUC_CONFS:
        text = image_file(debugfs, img, path)
        if text is not None:
            conf = configparser.ConfigParser(interpolation=None, strict=False)
            try:
                conf.read_string(text)
            except configparser.Error as e:
                raise Fail(f"{path} does not read: {str(e).splitlines()[0]}")
            return path, conf
    return None, None


def keyring(debugfs, img, path, conf, tmp):
    """{file: its certificates (DER)} of RAUC's keyring (system.conf's path
    or directory, from its own directory)."""
    base, out = posixpath.dirname(path), {}
    ring = conf.get("keyring", "path", fallback="").strip()
    if ring:
        ring = posixpath.join(base, ring)
        text = image_file(debugfs, img, ring)
        if text is None:
            raise Fail(f"no {ring}, RAUC's keyring ({path})")
        out[ring] = pem_blocks(text, "CERTIFICATE")
    ring_dir = conf.get("keyring", "directory", fallback="").strip()
    if ring_dir:
        ring_dir = posixpath.join(base, ring_dir)
        top = image_tree(debugfs, img, ring_dir, tmp)
        for name in sorted(os.listdir(top)) if top else []:
            if os.path.isfile(os.path.join(top, name)) and not os.path.islink(os.path.join(top, name)):
                out[f"{ring_dir}/{name}"] = pem_blocks(read(os.path.join(top, name)), "CERTIFICATE")
    return out


def check_keys(b):
    made, without = development_keys(b)
    debugfs, img = image_ext4(b)
    said, bad = [], []

    def judge(what, read_key, source):
        try:
            subject, spki = read_key(source)
        except (ValueError, OSError) as e:
            bad.append(f"{what}: {e}")
            return
        fp = hashlib.sha256(spki).hexdigest()
        if DEVELOPMENT in subject:
            bad.append(f"{what} is a development one ({subject})")
        elif fp in made:
            bad.append(f"{what} is a development one: {made[fp]}, which yocto/ota-keys.sh made")
        else:
            said.append(f"{what} ({subject}, SHA-256 {fp[:16]})")

    path, conf = rauc_conf(debugfs, img)
    ring = {}
    if path is None:
        said.append("no RAUC in the image")
    else:
        with tempfile.TemporaryDirectory() as tmp:
            try:
                ring = keyring(debugfs, img, path, conf, tmp)
                if not ring:
                    bad.append(f"{path} names no keyring")
            except Fail as e:
                bad.append(str(e))
            except ValueError as e:
                bad.append(f"RAUC's keyring ({path}): {e}")
    for f, certs in ring.items():
        if not certs:
            bad.append(f"{f}, RAUC's keyring, holds no certificate")
        for cert in certs:
            judge(f"RAUC's keyring {f}", certificate, cert)
    modsig = os.path.join(os.path.dirname(b.config), "certs", "signing_key.x509")
    if os.path.isfile(modsig):
        with open(modsig, "rb") as f:
            data = f.read()
        judge(f"the module signing certificate {b.shown(modsig)}", certificate, data)
    else:
        bad.append(f"no {b.shown(modsig)}, the kernel's module signing certificate (kernel.bbclass leaves it beside "
                   "the kernel's .config)")
    vbmetas = [p for p in (f"{b.image}.vbmeta", f"{b.image}.vbmeta_system") if os.path.isfile(p)]
    for p in vbmetas:
        judge(f"the AVB key of {b.shown(p)}", vbmeta_key, p)
    if not vbmetas:
        said.append("no vbmeta deployed")
    if bad:
        raise Fail("; ".join(bad))
    by = f'none a development one ("{DEVELOPMENT}" in its subject, or among the {len(made)} keys yocto/ota-keys.sh recorded)'
    if without:
        by += f"; no {RECORD} in {', '.join(without)}: keys ota-keys.sh made before 2026-12-16 are known by their subjects alone"
    return f"{'; '.join(said)}: {by}"


def check_rollback(b):
    debugfs, img = image_ext4(b)
    path, conf = rauc_conf(debugfs, img)
    if path is None:
        return NOT_HERE, f"no RAUC in {b.shown(img)} ({', '.join(RAUC_CONFS)}): no update bundle installs"
    where = f"{b.shown(img)}: {path}"
    floor = conf.get("system", "min-bundle-version", fallback="").strip()
    if not floor:
        raise Fail(f"no min-bundle-version in {where}: any older bundle installs (make product VERSION= sets it)")
    if b.version and floor != b.version:
        raise Fail(f"min-bundle-version={floor} in {where}, not {b.version} (--version)")
    return f"min-bundle-version={floor} in {where}: no older bundle installs"


def starting(units, started):
    """The units that start at boot: those the .wants, .requires and
    .upholds directories name, and those a unit of the image wants."""
    out = set(started)
    for texts in units.values():
        for text in texts:
            for m in re.finditer(r"(?m)^\s*(?:Wants|Requires|Requisite|BindsTo|Upholds)\s*=(.*)$", text):
                out.update(m.group(1).split())
    return out


def settings(texts, key):
    """A unit's values of a list setting (a condition), its drop-ins' after
    its own, an empty one dropping those before it."""
    out = []
    for text in texts:
        for m in re.finditer(rf"(?m)^\s*{key}\s*=(.*)$", text):
            out = out + [m.group(1).strip()] if m.group(1).strip() else []
    return out


def check_cloud(b):
    debugfs, img = image_ext4(b)
    with tempfile.TemporaryDirectory() as tmp:
        units, masked, started = units_of(debugfs, img, tmp)
    starts = starting(units, started)
    said, bad = [], []
    for unit, mark in STAND_INS:
        path = f"{SERVICE_MARKS}/{mark}"
        if unit not in units or unit not in starts:
            said.append(f"{unit} {'masked' if unit in masked else 'not in the image' if unit not in units else 'not started'}")
        elif f"!{path}" not in settings(units[unit], "ConditionPathExists"):
            bad.append(f"{unit} starts at boot whatever the product layer names (no ConditionPathExists=!{path})")
        elif image_file(debugfs, img, path) is None:
            bad.append(f"{unit} starts at boot: no {path} (PHONE_SERVICES naming the product's server)")
        else:
            said.append(f"{unit} stands down ({path})")
    if FEIQIAN in packages_of(b)[1]:
        if image_file(debugfs, img, PAYSRV_NO_STAND_INS) is None:
            bad.append(f"{FEIQIAN} without {PAYSRV_NO_STAND_INS}: phone-paysrv runs its stand-ins (Feiqian's recipe "
                       "installs it in a product's build)")
        else:
            said.append(f"phone-paysrv runs none of its stand-ins ({PAYSRV_NO_STAND_INS})")
    if bad:
        raise Fail(f"{b.shown(img)}: {'; '.join(bad)}")
    return f"{'; '.join(said)} ({b.shown(img)})"


def check_examples(b):
    debugfs, img = image_ext4(b)
    with tempfile.TemporaryDirectory() as tmp:
        units, _, started = units_of(debugfs, img, tmp)
    starts = starting(units, started)
    servers = {}
    for name, texts in units.items():
        runs = {os.path.basename(args[0]) for args in (command(line, {}) for line in exec_starts(texts)) if args}
        runs.add(name.split("@")[0].rsplit(".", 1)[0])
        if runs & set(EXAMPLE_SERVERS):
            servers[name] = ", ".join(sorted(runs & set(EXAMPLE_SERVERS)))
    bad = [f"{name} starts at boot ({prog})" for name, prog in sorted(servers.items()) if name in starts]
    if bad:
        raise Fail(f"{b.shown(img)}: {'; '.join(bad)}: an example app's server, which development images alone take")
    if servers:
        return f"{', '.join(sorted(servers))} in {b.shown(img)}, not started"
    return f"no example app's server ({', '.join(EXAMPLE_SERVERS)}) in {b.shown(img)}"


CHECKS = (("version", check_version), ("packages", check_packages), ("passwords", check_passwords), ("ssh", check_ssh), ("bus", check_bus),
          ("services", check_services), ("modules", check_modules), ("lockdown", check_lockdown),
          ("firmware", check_firmware), ("abl", check_abl))
RELEASE_CHECKS = (("keys", check_keys), ("rollback", check_rollback), ("cloud", check_cloud), ("examples", check_examples))
ENGINEERING = "; an engineering build (not checked as a release: no --release)"


def main(argv):
    ap = argparse.ArgumentParser(prog="productcheck.py", description=__doc__.split("\n\n")[0])
    ap.add_argument("--package", action="store_true", help="collect the firmware package first (make sku's)")
    ap.add_argument("--release", action="store_true",
                    help="check it as a release: no development keys, a rollback floor, no stand-in or example servers")
    ap.add_argument("--key", help="the build's AVB public key (default WORK/ota-keys/avb.pub.pem)")
    ap.add_argument("--bsp", help="the kario-bsp checkout (default build/kario-bsp)")
    ap.add_argument("--version", help="the release's version the image must carry (make product VERSION=)")
    ap.add_argument("sku")
    ap.add_argument("work")
    a = ap.parse_args(argv)
    try:
        b = Build(a.sku, a.work, a.key, a.bsp, a.version)
    except sku.Bad as e:
        print(f"productcheck: {e}", file=sys.stderr)
        return 1
    print(f"productcheck: {a.sku} (board {b.board['id']}, machine {b.machine}) in {b.work}")
    rows = []
    if a.package and not sku.is_phone(b.board):
        try:
            sku.package(a.sku, b.images)
        except sku.Bad as e:
            rows.append((FAIL, "package", str(e)))
    for name, check in CHECKS + (RELEASE_CHECKS if a.release else ()):
        try:
            got = check(b)
            status, text = got if isinstance(got, tuple) else (OK, got)
        except (Fail, sku.Bad) as e:
            status, text = FAIL, str(e)
        rows.append((status, name, text))
    for status, name, text in rows:
        print(f"  {status:<4}  {name}: {text}")
    failed = sum(r[0] == FAIL for r in rows)
    here = sum(r[0] != NOT_HERE for r in rows)
    end = "" if a.release else ENGINEERING
    if failed:
        print(f"productcheck: {a.sku} fails {failed} of {here} checks{end}")
        return 1
    print(f"productcheck: {a.sku} passes {here} checks" +
          (f" ({len(rows) - here} not for this board)" if len(rows) > here else "") + end)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
