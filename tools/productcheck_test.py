"""Tests for tools/productcheck.py and make product (27-usb-typec.md §4.2):
the checks of a user image on a fake work directory, each refusal and the
builds that pass; the overlay make product builds with, last."""
import base64
import contextlib
import hashlib
import io
import json
import os
import re
import shutil
import struct
import subprocess
import sys
import tempfile
import textwrap
import types
import unittest
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import factorypkg  # noqa: E402
import productcheck  # noqa: E402
import sku  # noqa: E402
import svcaccess  # noqa: E402

AB, PHONE = "ref-t9-qcm6490-4g", "oneplus-fajita-t9"
MANIFEST = "base-files kario_qcm6490 3.0.14\nbusybox armv8a 1.37.0\nphone-fw armv8a 0.1\nrauc armv8a 1.15\n"
PASSWD = "root:x:0:0:root:/home/root:/bin/sh\nmessagebus:x:998:998::/var/lib/dbus:/bin/false\n"
SHADOW = "root:*:20000:0:99999:7:::\nmessagebus:!:20000::::::\n"
QA = "NOTE: Executing phone_modsig_check ...\nNOTE: phone-modsig-check: 1534 modules\nphone-modsig-check: PASS\n"
CONFIG = "CONFIG_MODULE_SIG=y\nCONFIG_SECURITY_LOCKDOWN_LSM=y\nCONFIG_LOCK_DOWN_KERNEL_FORCE_INTEGRITY=y\n"
KEY = "-----BEGIN PUBLIC KEY-----\nthe build's AVB key\n-----END PUBLIC KEY-----\n"
# kario-bsp's scripts/abl_check.py --built as this test needs it: the key
# built into LinuxLoader.efi or not.
FAKE_ABL_CHECK = """import os, sys
a = sys.argv[1:]
built, key = a[a.index("--built") + 1], a[a.index("--key") + 1]
efi = open(os.path.join(built, "LinuxLoader.efi"), "rb").read()
elf = open(os.path.join(built, "abl.elf"), "rb").read()
if open(key, "rb").read() not in efi:
    sys.exit("abl-check: LinuxLoader.efi: the AVB public key is not built in")
print(f"abl-check: OK: LinuxLoader.efi {len(efi)} bytes, abl.elf {len(elf)} bytes; built only, not run")
"""
HEADER_KEY = re.compile(r"(?m)^  ([\w-]+): \|")
FWCHECK_CLASS = os.path.join(sku.LAYER, "classes-recipe", "phone-fwcheck.bbclass")
FWCHECK = os.path.join(sku.LAYER, "files", "phone-fw-check.py")
QA_LOG = r"build/tmp/work/kario_qcm6490-poky-linux/phone-image/1\.0/temp/log\.do_image_qa"
# How the last line of a run without --release ends.
ENG = re.escape("; an engineering build (not checked as a release: no --release)")


def read(*path):
    with open(os.path.join(*path)) as f:
        return f.read()


def write(path, text):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w") as f:
        f.write(text)


def license_manifest(listing, licences=None):
    """Yocto's license.manifest of an image's package listing: each package
    of its own recipe, MIT but where licences says."""
    out = ""
    for line in listing.splitlines():
        if line.strip():
            name, _, version = line.split()[:3]
            out += (f"PACKAGE NAME: {name}\nPACKAGE VERSION: {version}\nRECIPE NAME: {name}\n"
                    f"LICENSE: {(licences or {}).get(name, 'MIT')}\n\n")
    return out


def tree(names):
    """A flattened device tree (version 17) with an enabled node loading
    each of names: what phone-fw-check.py reads of the SKU's tree."""
    def pad(b):
        return b + b"\0" * (-len(b) % 4)

    body = struct.pack(">I", 1) + pad(b"\0")
    for i, name in enumerate(names):
        value = name.encode() + b"\0"
        body += (struct.pack(">I", 1) + pad(f"n{i}\0".encode()) + struct.pack(">III", 3, len(value), 0) + pad(value)
                 + struct.pack(">I", 2))
    body += struct.pack(">II", 2, 9)
    strings, start = b"firmware-name\0", 40 + 16
    return (struct.pack(">10I", 0xD00DFEED, start + len(body) + len(strings), start, start + len(body), 40, 17, 16, 0,
                        len(strings), len(body)) + bytes(16) + body + strings)


def fwcheck_log(work, ident, left_out=(), strict="1", data=None):
    """phone-fwcheck.bbclass's lines in phone-image's do_image_qa log, as
    bitbake writes them (a message's first line after its level): the
    class's function run on a root file system with the board's
    [firmware] files but those of left_out's labels, against a tree whose
    nodes load them all (data: the tree's bytes instead)."""
    fw = productcheck.board_of(ident)["firmware"]
    names = {label: f"{fw['dir']}/{f}" for label, f in fw["files"].items()}
    root, deploy = os.path.join(work, "fwroot"), os.path.join(work, "fwdeploy")
    shutil.rmtree(root, ignore_errors=True)
    for label, name in names.items():
        if label not in left_out:
            write(os.path.join(root, "lib", "firmware", name), "signed\n")
    dtb = f"phone-sku-{ident}.dtb"
    os.makedirs(deploy, exist_ok=True)
    with open(os.path.join(deploy, dtb), "wb") as f:
        f.write(tree(sorted(names.values())) if data is None else data)
    body = re.search(r"(?ms)^python phone_fw_check\(\) \{\n(.*?)^\}", read(FWCHECK_CLASS))[1]
    lines = []
    bb = types.SimpleNamespace(note=lambda m: lines.append(f"NOTE: {m}"), warn=lambda m: lines.append(f"WARNING: {m}"))
    # firmware-files is in ERROR_QA: oe.qa's error, and the task fails.
    oe = types.SimpleNamespace(qa=types.SimpleNamespace(
        handle_error=lambda qa, m, d: lines.append(f"ERROR: QA Issue: {m} [{qa}]")))
    values = {"PHONE_FIRMWARE_DTB": dtb, "DEPLOY_DIR_IMAGE": deploy, "IMAGE_ROOTFS": root, "PHONE_FW_CHECK": FWCHECK,
              "PHONE_FIRMWARE_STRICT": strict}
    g = {"bb": bb, "oe": oe, "os": os}
    exec("def phone_fw_check(d):\n" + textwrap.indent(textwrap.dedent(body), "    "), g)
    g["phone_fw_check"](types.SimpleNamespace(getVar=lambda v: values.get(v, "")))
    return "".join(f"{line}\n" for line in lines)


# The developer account's SSH on a user image (27-usb-typec.md §4.2), as
# phone-fw, dropbear and phone-devssh install it: phone-devssh's unit is
# the layer's.
UNITS, MASKS = "usr/lib/systemd/system", "etc/systemd/system"
DEVSSH_MANIFEST = MANIFEST + "dropbear armv8a 2025.89\nphone-devssh all 0.1\n"
DEV_PASSWD = PASSWD + "dev:x:2000:2000::/var/lib/phone/dev:/bin/sh\n"
DEV_SHADOW = SHADOW + "dev:!:20000::::::\n"
DEVSSH_UNIT = read(sku.LAYER, "recipes-phone", "phone-devssh", "files", "phone-devssh@.service")
DEVSSH_FILES = {
    "etc/default/dropbear": 'DROPBEAR_RSAKEY_DIR=/var/lib/dropbear\n'
                            'DROPBEAR_EXTRA_ARGS="-w -D /var/lib/phone/devkeys"\n',
    "etc/group": "root:x:0:\nvideo:x:44:\nmessagebus:x:998:\ndev:x:2000:\n",
    f"{UNITS}/dropbear@.service": "[Service]\nEnvironmentFile=-/etc/default/dropbear\nExecStart=-/usr/sbin/dropbear -i "
                                  "-r ${DROPBEAR_RSAKEY_DIR}/dropbear_rsa_host_key $DROPBEAR_EXTRA_ARGS\n"
                                  "StandardInput=socket\n",
    f"{UNITS}/dropbear.socket": "[Socket]\nListenStream=22\nAccept=yes\n",
    f"{UNITS}/dropbearkey.service": "[Service]\nExecStart=/usr/sbin/dropbearkey -t rsa -f "
                                    "/var/lib/dropbear/dropbear_rsa_host_key\n",
    f"{UNITS}/phone-devssh@.service": DEVSSH_UNIT,
    f"{UNITS}/multi-user.target.wants/phone-fw.service": "",
    "var/lib/phone/devkeys/authorized_keys": "",
}
DEVSSH_LINKS = {f"{MASKS}/dropbear.socket": "/dev/null", f"{MASKS}/dropbear@.service": "/dev/null"}

# The system bus (17-app-sandbox.md §5.8): its own configuration as dbus
# installs it (the default policy; the limits and comments left out), and
# policies of the services: RAUC's and BlueZ's own (what anyone may call,
# their rules for root shortened), systemd's hostnamed's and iwd's.
BUS_CONF, BUS_DIR = "usr/share/dbus-1/system.conf", "usr/share/dbus-1/system.d"
SYSTEM_CONF = """<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>system</type>
  <user>messagebus</user>
  <listen>unix:path=/run/dbus/system_bus_socket</listen>
  <policy context="default">
    <allow user="*"/>
    <deny own="*"/>
    <deny send_type="method_call"/>
    <allow send_type="signal"/>
    <allow send_requested_reply="true" send_type="method_return"/>
    <allow send_requested_reply="true" send_type="error"/>
    <allow receive_type="method_call"/>
    <allow receive_type="signal"/>
    <allow send_destination="org.freedesktop.DBus" send_interface="org.freedesktop.DBus"/>
    <allow send_destination="org.freedesktop.DBus" send_interface="org.freedesktop.DBus.Introspectable"/>
    <deny send_destination="org.freedesktop.DBus" send_interface="org.freedesktop.DBus"
          send_member="UpdateActivationEnvironment"/>
  </policy>
  <policy user="root">
    <allow send_destination="org.freedesktop.DBus" send_interface="org.freedesktop.systemd1.Activator"/>
  </policy>
  <includedir>system.d</includedir>
  <includedir>/etc/dbus-1/system.d</includedir>
  <include ignore_missing="yes">/etc/dbus-1/system-local.conf</include>
</busconfig>
"""
RAUC_POLICY = """<busconfig>
  <!-- This config allows anyone to control rauc -->
  <policy context="default">
    <allow send_destination="de.pengutronix.rauc"/>
  </policy>
  <policy user="root">
    <allow own="de.pengutronix.rauc"/>
  </policy>
</busconfig>
"""
BLUEZ_POLICY = """<busconfig>
  <policy user="root">
    <allow own="org.bluez"/>
    <allow send_destination="org.bluez"/>
    <allow send_interface="org.bluez.Agent1"/>
  </policy>
  <policy context="default">
    <allow send_destination="org.bluez"/>
  </policy>
</busconfig>
"""
HOSTNAMED_POLICY = """<busconfig>
  <policy user="root">
    <allow own="org.freedesktop.hostname1"/>
    <allow send_destination="org.freedesktop.hostname1"/>
    <allow receive_sender="org.freedesktop.hostname1"/>
  </policy>
  <policy context="default">
    <allow send_destination="org.freedesktop.hostname1"/>
    <allow receive_sender="org.freedesktop.hostname1"/>
  </policy>
</busconfig>
"""
IWD_POLICY = """<busconfig>
  <policy user="root">
    <allow own="net.connman.iwd"/>
    <allow send_destination="net.connman.iwd"/>
    <allow send_interface="net.connman.iwd.Agent"/>
  </policy>
  <policy group="netdev">
    <allow send_destination="net.connman.iwd"/>
  </policy>
  <policy group="wheel">
    <allow send_destination="net.connman.iwd"/>
  </policy>
  <policy context="default">
    <deny send_destination="net.connman.iwd"/>
  </policy>
</busconfig>
"""

# The system services that run as users of their own and what they open
# (tools/svcaccess.py, 17-app-sandbox.md §5.8): their units and udev rules
# as meta-phone installs them, the users and groups its recipes add, the
# lines of systemd's 50-udev-default.rules and dbus's system.conf these
# nodes and calls meet; on the 6T also ModemManager, kario-bsp's uicc
# socket and the camera's helper, which phone-camerad.socket listens only
# beside; on a board whose nfc is netlink (the 6T) phone-sku's link
# enabling phone-nfcnetlink.socket, which phone-fw installs on every one.
FW_FILES = os.path.join(sku.LAYER, "recipes-phone", "phone-fw", "files")
TEL_FILES = os.path.join(sku.LAYER, "recipes-phone", "phone-telephonyd", "files")
HAL_FILES = os.path.join(sku.LAYER, "recipes-phone", "phone-halhost", "files")
UDEV = "usr/lib/udev/rules.d"
MM_POLICY = "usr/share/dbus-1/system.d/org.freedesktop.ModemManager1.conf"
CAMERAD = "usr/lib/phone/bin/phone-camerad"
SERVICE_USERS = (("phone-smsd", 9800), ("phone-telephonyd", 9802), ("phone-nfcd", 9803), ("phone-audiod", 9804),
                 ("phone-displayd", 9805), ("phone-pushd", 9806), ("phone-mediad", 9807))
SERVICE_GROUPS = ("audio:x:29:\nvideo:x:44:\ninput:x:101:\nphone-decoders:x:9812:\n" +
                  "".join(f"{n}:x:{i}:\n" for n, i in SERVICE_USERS))
SERVICE_PASSWD = "".join(f"{n}:x:{i}:{i}::/:/bin/false\n" for n, i in SERVICE_USERS)
UDEV_DEFAULT = """ACTION!="add", GOTO="default_end"

SUBSYSTEM=="input", GROUP="input"
SUBSYSTEM=="input", KERNEL=="js[0-9]*", MODE="0664"

SUBSYSTEM=="video4linux", GROUP="video"
SUBSYSTEM=="graphics", GROUP="video"
SUBSYSTEM=="drm", KERNEL!="renderD*", GROUP="video"

SUBSYSTEM=="drm", KERNEL=="renderD*", GROUP="render", MODE="0666"

SUBSYSTEM=="sound", GROUP="audio", \\
  OPTIONS+="static_node=snd/seq", OPTIONS+="static_node=snd/timer"

KERNEL=="udmabuf", GROUP="kvm"

LABEL="default_end"
"""
DBUS_SYSTEM = """<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>system</type>
  <policy context="default">
    <allow user="*"/>
    <deny own="*"/>
    <deny send_type="method_call"/>
    <allow send_type="signal"/>
    <allow send_requested_reply="true" send_type="method_return"/>
    <allow receive_type="method_call"/>
    <allow send_destination="org.freedesktop.DBus" send_interface="org.freedesktop.DBus" />
  </policy>
  <includedir>system.d</includedir>
  <includedir>/etc/dbus-1/system.d</includedir>
  <include ignore_missing="yes">/etc/dbus-1/system-local.conf</include>
</busconfig>
"""
SERVICE_FILES = {
    **{f"{UNITS}/{n}": read(FW_FILES, n) for n in ("phone-smsd.service", "phone-nfcd.service", "phone-audiod.service",
                                                    "phone-displayd.service", "phone-pushd.service",
                                                    "phone-mediad.service", "phone-keystored.socket",
                                                    "phone-decoders.socket", "phone-camerad.socket",
                                                    "phone-nfcnetlink.socket")},
    f"{UNITS}/phone-telephonyd.service": read(TEL_FILES, "phone-telephonyd.service"),
    **{f"{UDEV}/{n}": read(FW_FILES, n) for n in ("60-phone-audiod.rules", "60-phone-nfcd.rules",
                                                   "60-phone-mediad.rules")},
    f"{UDEV}/50-udev-default.rules": UDEV_DEFAULT,
    "usr/share/dbus-1/system.conf": DBUS_SYSTEM,
    MM_POLICY: read(TEL_FILES, "org.freedesktop.ModemManager1.conf"),
}
# kario-bsp's phone-qcom-uicc.socket as kario's yocto/kas/phone-fajita.yml
# pinned it on 2026-12-16 (pin-57fc099: root's alone), and with the group
# phone-telephonyd needs.
UICC_PINNED = """[Unit]
Description=The SIM's logical channels for phone-telephonyd (the SIM as a secure element)

[Socket]
ListenStream=/run/phone/uicc.sock
SocketMode=0600

[Install]
WantedBy=sockets.target
"""
UICC = UICC_PINNED.replace("SocketMode=0600\n", "SocketGroup=phone-telephonyd\nSocketMode=0660\n")
PHONE_FILES = {f"{UNITS}/ModemManager.service": "[Service]\nType=dbus\nBusName=org.freedesktop.ModemManager1\n"
                                                "ExecStart=/usr/sbin/ModemManager\n",
               f"{UNITS}/phone-qcom-uicc.socket": UICC,
               CAMERAD: "\x7fELF the camera's helper\n"}
NFCNETLINK_WANTS = f"{UNITS}/sockets.target.wants/phone-nfcnetlink.socket"


def service_files(ident, files, passwd):
    """A build's files and passwd with the services' (the given files
    first, None leaving one out): their units, rules and bus policy, the
    board's sku.json keys naming NFC nodes, their users and groups."""
    board = productcheck.board_of(ident)
    out = {**SERVICE_FILES, **(PHONE_FILES if sku.is_phone(board) else {}),
           "usr/share/phone/sku.json": json.dumps({k: board[k] for k in ("nfc", "nfc_ese") if k in board}),
           **files}
    group = out.get("etc/group") or "root:x:0:\nmessagebus:x:998:\n"
    names = {line.split(":")[0] for line in group.splitlines()}
    out["etc/group"] = group + "".join(line + "\n" for line in SERVICE_GROUPS.splitlines()
                                       if line.split(":")[0] not in names)
    return out, passwd + SERVICE_PASSWD


def service_links(ident, links):
    """A build's links with phone-sku's enabling phone-nfcnetlink.socket
    where the board's nfc is netlink (the given first, None leaving one
    out)."""
    board = productcheck.board_of(ident)
    return {**({NFCNETLINK_WANTS: "../phone-nfcnetlink.socket"} if sku.nfc_netlink(board) else {}), **links}


BSP_PIN = svcaccess._load("kario_bsp", "scripts", "kario-bsp.py").pin()


def edited(name, old, new):
    """A file of the services' with old replaced by new, as build's files."""
    files = {**SERVICE_FILES, **PHONE_FILES}
    path = next(p for p in files if p.endswith("/" + name))
    if old not in files[path]:
        raise AssertionError(f"{old!r} is not in {path} any more")
    return {path: files[path].replace(old, new)}


OTA_KEYS = os.path.join(sku.FW, "yocto", "ota-keys.sh")
# RAUC's system.conf as rauc-conf leaves it in the T9's image built with
# make product VERSION=0.6.0: its keyring beside it.
RAUC_DIR = "usr/lib/rauc"
RAUC_CONF = read(sku.LAYER, "dynamic-layers", "rauc", "recipes-core", "rauc", "files", "system.conf").replace(
    "compatible=@COMPATIBLE@\n", "compatible=kario-kario-qcm6490\nmin-bundle-version=0.6.0\n")
WANTS = "etc/systemd/system/multi-user.target.wants"
MARKS = "usr/share/phone/services"
STAND_INS = ("phone-storesrv.service", "phone-pushgw.service")
CHAT = "phone-chatsrv.service"
# Feiqian's server as its recipe installs it, as far as the release check
# reads it: the unit, enabled, and the drop-in of a product's build.
PAYSRV = "phone-paysrv.service"
PAYSRV_UNIT = "[Service]\nExecStart=/usr/bin/phone-paysrv --state /var/lib/phone-paysrv $PHONE_PAYSRV_STAND_INS\n"
PAYSRV_NO_STAND_INS = f"{UNITS}/{PAYSRV}.d/no-stand-ins.conf"
OS_RELEASE = 'ID=kario\nNAME="Kario"\nVERSION="0.1"\nIMAGE_VERSION="0.6.0"\n'
EXT4 = "build/tmp/deploy/images/kario-qcm6490/phone-image-kario-qcm6490.rootfs.ext4"
MODSIG = "build/tmp/work-shared/kario-qcm6490/kernel-build-artifacts/certs/signing_key.x509"
KEYS = {}


def openssl(*args):
    return subprocess.run(["openssl", *args], check=True, capture_output=True, text=True).stdout


def keys():
    """A directory with yocto/ota-keys.sh's development keys in dev/ and a
    product's own in product/ (an update CA, a module signing certificate,
    the AVB keys), made the first time a test asks."""
    if "dir" not in KEYS:
        if not shutil.which("openssl"):
            raise unittest.SkipTest("no openssl")
        tmp = tempfile.TemporaryDirectory()
        unittest.addModuleCleanup(tmp.cleanup)
        subprocess.run(["sh", OTA_KEYS, os.path.join(tmp.name, "dev")], check=True, capture_output=True, timeout=600)
        product = os.path.join(tmp.name, "product")
        os.makedirs(product)
        for name, subject in (("ca.cert.pem", "Product update CA"), ("kernel-modules.pem", "Product kernel modules")):
            openssl("req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", os.path.join(product, name + ".key"),
                    "-subj", f"/O=Example/CN={subject}", "-days", "1", "-out", os.path.join(product, name))
        for name in ("avb", "avb-system"):
            openssl("genrsa", "-out", os.path.join(product, f"{name}.key.pem"), "2048")
            openssl("rsa", "-in", os.path.join(product, f"{name}.key.pem"), "-pubout",
                    "-out", os.path.join(product, f"{name}.pub.pem"))
        KEYS["dir"] = tmp.name
    return KEYS["dir"]


def pem(path, label):
    """The DER of a file's first PEM block of label."""
    body = re.search(rf"-----BEGIN {label}-----(.*?)-----END {label}-----", read(path), re.S)[1]
    return base64.b64decode("".join(body.split()))


def fingerprint(path):
    """The SHA-256 of a certificate's or a public key's (*.pub.pem)
    SubjectPublicKeyInfo, by openssl, as yocto/ota-keys.sh records it."""
    if path.endswith(".pub.pem"):
        return hashlib.sha256(pem(path, "PUBLIC KEY")).hexdigest()
    pub = openssl("x509", "-in", path, "-noout", "-pubkey")
    body = re.search(r"-----BEGIN PUBLIC KEY-----(.*?)-----END PUBLIC KEY-----", pub, re.S)[1]
    return hashlib.sha256(base64.b64decode("".join(body.split()))).hexdigest()


def vbmeta(pub):
    """A vbmeta image as avbtool lays it out, signed with pub's RSA key:
    its authentication block (hash, signature) zeros, the key after a
    descriptor's room in the auxiliary block (AvbRSAPublicKeyHeader, the
    modulus, its rr)."""
    n = bytes.fromhex(openssl("rsa", "-pubin", "-in", pub, "-noout", "-modulus").strip().split("=", 1)[1])
    key = struct.pack(">II", len(n) * 8, 0) + n + bytes(len(n))
    auth = bytes(-(-(32 + len(n)) // 64) * 64)
    aux = bytes(64) + key
    aux += bytes(-len(aux) % 64)
    head = struct.pack(">4sIIQQIQQQQQQ", b"AVB0", 1, 0, len(auth), len(aux), 1 if len(n) == 256 else 2,
                       0, 32, 32, len(n), 64, len(key))
    return head + bytes(256 - len(head)) + auth + aux


class ProductCheckTest(unittest.TestCase):
    """A SKU's build as make product leaves it: the QCM6490 T9 (A/B, its
    firmware package, Kario's ABL) and the 6T (a whole phone)."""

    def setUp(self):
        if not productcheck.tool("mke2fs") or not productcheck.tool("debugfs"):
            self.skipTest("no mke2fs and debugfs (e2fsprogs)")
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.tmp = tmp.name
        self.work = os.path.join(self.tmp, "work")
        out = mock.patch.object(sku, "OUT", os.path.join(self.tmp, "sku"))
        out.start()
        self.addCleanup(out.stop)
        self.bsp = os.path.join(self.tmp, "kario-bsp")
        write(os.path.join(self.bsp, "scripts", "abl_check.py"), FAKE_ABL_CHECK)
        self.key = os.path.join(self.work, "ota-keys", "avb.pub.pem")
        write(self.key, KEY)

    def build(self, ident, manifest=MANIFEST, passwd=PASSWD, shadow=SHADOW, qa=None, config=CONFIG,
              efi=f"MZ...{KEY}...kario.factory=1", files=None, links=None, licences=None, initramfs=None):
        """A build's work directory; qa: the image's do_image_qa log (the
        module check's pass, and phone-fwcheck's strict pass on a board
        with [firmware]); files: the image's files besides /etc/passwd,
        /etc/shadow and the system bus's system.conf (None: left out); its
        image has the services of tools/svcaccess.py, files changing theirs;
        its licence manifest each package's licence, MIT but where licences
        says; initramfs: an initramfs of those packages, {name: licence}."""
        files = {BUS_CONF: SYSTEM_CONF, **(files or {})}
        machine = productcheck.board_of(ident)["machine"]
        if qa is None:
            qa = QA + (fwcheck_log(self.tmp, ident) if sku.firmware_labels(productcheck.board_of(ident)) else "")
        tmp = os.path.join(self.work, "build", "tmp")
        deploy = os.path.join(tmp, "deploy", "images", machine)
        image = os.path.join(deploy, f"phone-image-{machine}.rootfs")
        write(image + ".manifest", manifest)
        lic = os.path.join(tmp, "deploy", "licenses", machine.replace("-", "_"))
        write(os.path.join(lic, f"phone-image-{machine}.rootfs", "license.manifest"), license_manifest(manifest, licences))
        if initramfs is not None:
            listing = "".join(f"{name} armv8a 1.0\n" for name in initramfs)
            write(os.path.join(deploy, f"phone-initramfs-{machine}.manifest"), listing)
            write(os.path.join(lic, f"phone-initramfs-{machine}", "license.manifest"), license_manifest(listing, initramfs))
        else:
            with contextlib.suppress(FileNotFoundError):
                os.remove(os.path.join(deploy, f"phone-initramfs-{machine}.manifest"))
        root = os.path.join(self.tmp, "rootfs")
        shutil.rmtree(root, ignore_errors=True)
        files, passwd = service_files(ident, files or {}, passwd)
        write(os.path.join(root, "etc", "passwd"), passwd)
        if shadow is not None:
            write(os.path.join(root, "etc", "shadow"), shadow)
        for path, text in files.items():
            if text is not None:
                write(os.path.join(root, path), text)
        for path, target in service_links(ident, links or {}).items():
            if target is not None:
                os.makedirs(os.path.dirname(os.path.join(root, path)), exist_ok=True)
                os.symlink(target, os.path.join(root, path))
        with open(image + ".ext4", "wb") as f:
            f.truncate(8 << 20)
        subprocess.run([productcheck.tool("mke2fs"), "-q", "-F", "-t", "ext4", "-d", root, image + ".ext4"],
                       check=True, capture_output=True)
        write(os.path.join(tmp, "work", machine.replace("-", "_") + "-poky-linux", "phone-image", "1.0", "temp",
                           "log.do_image_qa"), qa)
        write(os.path.join(tmp, "work-shared", machine, "kernel-build-artifacts", ".config"), config)
        if ident == AB:
            for suffix, _ in factorypkg.IMAGES.values():
                write(f"{image}.{suffix}", f"{suffix} of this build\n")
            write(os.path.join(deploy, f"phone-sku-{ident}.dtb"), "the SKU's tree\n")
            write(os.path.join(deploy, "abl-unsigned.elf"), "\x7fELF of this build\n")
            write(os.path.join(deploy, "LinuxLoader.efi"), efi)
            write(os.path.join(sku.OUT, ident, "sku.json"), "{}\n")
        return image

    def check(self, ident, *args):
        out = io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(out):
            rc = productcheck.main([*args, "--key", self.key, "--bsp", self.bsp, ident, self.work])
        return rc, out.getvalue()

    def refused(self, ident, name, why, *args, **build):
        self.build(ident, **build)
        rc, out = self.check(ident, *args)
        self.assertEqual(rc, 1, out)
        self.assertRegex(out, rf"(?m)^  FAIL  {name}: {why}")
        return out

    def test_a_clean_build_passes(self):
        self.build(AB)
        rc, out = self.check(AB, "--package")
        self.assertEqual(rc, 0, out)
        self.assertIn(f"firmware for {AB}: ", out)
        for name, said in (
                ("version", "none: a development build's (no IMAGE_VERSION in "
                            "build/tmp/deploy/images/kario-qcm6490/phone-image-kario-qcm6490.rootfs.ext4: "
                            "/usr/lib/os-release; make product VERSION= builds a release's)"),
                ("packages", "4 in build/tmp/deploy/images/kario-qcm6490/phone-image-kario-qcm6490.rootfs.manifest, "
                             "no phone-bringup, no bring-up probe (phone-fw-boardprobe, phone-sku-boardprobe), "
                             "no developer tool (phone-fw-cryptbench), no test CA's mark (phone-fw-testca), "
                             "no test applet host (phone-fw-applettest, feiqian-applets), "
                             "no SSH server (dropbear, openssh-sshd), "
                             "no package of a placeholder delivery (*-demo)"),
                ("passwords", "root locked, none of the 9 accounts without a password "
                              "(build/tmp/deploy/images/kario-qcm6490/phone-image-kario-qcm6490.rootfs.ext4: "
                              "/etc/passwd, /etc/shadow)"),
                ("ssh", "no SSH server in the units of "
                        "build/tmp/deploy/images/kario-qcm6490/phone-image-kario-qcm6490.rootfs.ext4"),
                ("services", "14 of the 21 rows of tools/svcaccess.py hold in "
                             "build/tmp/deploy/images/kario-qcm6490/phone-image-kario-qcm6490.rootfs.ext4: "
                             "phone-smsd: /run/phone/telephony/telephonyd.sock (made by phone-telephonyd as "
                             "phone-telephonyd:phone-telephonyd 0660); "),
                ("modules", '"phone-modsig-check: PASS" in '
                            "build/tmp/work/kario_qcm6490-poky-linux/phone-image/1.0/temp/log.do_image_qa"),
                ("lockdown", "CONFIG_LOCK_DOWN_KERNEL_FORCE_INTEGRITY=y in "
                             "build/tmp/work-shared/kario-qcm6490/kernel-build-artifacts/.config"),
                ("firmware", "boot.img, super.img, vbmeta.img, vbmeta_system.img in "),
                ("abl", "abl-check: OK: ")):
            self.assertRegex(out, rf"(?m)^  ok    {name}: {re.escape(said)}")
        self.assertRegex(out, rf"(?m)^productcheck: {AB} passes 10 checks{ENG}$")
        # Neither kario-bsp's uicc socket, ModemManager, the audio HAL's
        # bridge nor the camera's helper in this image; the raw NCI
        # controller and the eSE's SPI its board names, not the kernel's
        # NFC subsystem.
        self.assertRegex(out, r"(?m)^  ok    services: .*; not for this image: phone-telephonyd: /run/phone/uicc\.sock: "
                              r"no socket unit of the image listens on it \(a board without it\); phone-telephonyd: "
                              r"org\.freedesktop\.ModemManager1: no ModemManager\.service in the image; phone-audiod: "
                              r"/run/phone/hal-audio/hal-audio\.sock: no phone-hal-audio\.service in the image; "
                              r"phone-audiod: org\.bluealsa: no bluealsa\.service in the image; "
                              r"phone-nfcd: /run/phone/nfcnetlink\.sock: sku\.json's nfc is not netlink "
                              r"\(nci:/dev/nxp-nci\); "
                              r"phone-mediad: /run/phone/camerad\.sock: phone-camerad\.socket listens only where the "
                              r"image has /usr/lib/phone/bin/phone-camerad \(ConditionPathExists=\): a board without it; "
                              r"phone-keystored: /dev/tee0: no phone-keystored\.service in the image$")
        self.assertIn("; phone-nfcd: /dev/nxp-nci rw (root:phone-nfcd 0660 by 60-phone-nfcd.rules); "
                      "phone-nfcd: /dev/p73 rw (root:phone-nfcd 0660 by 60-phone-nfcd.rules); ", out)
        self.assertIn("; phone-mediad: /dev/video0 rw (root:video 0660 by 50-udev-default.rules); "
                      "phone-mediad: /dev/udmabuf rw (root:video 0660 by 60-phone-mediad.rules); not for this image: ",
                      out)

    # The 6T: OnePlus's ABL, its images flashed by yocto/fajita-flash.sh.
    def test_a_whole_phone_has_no_package_and_no_abl_of_ours(self):
        self.build(PHONE)
        rc, out = self.check(PHONE, "--package")
        self.assertEqual(rc, 0, out)
        self.assertRegex(out, r"(?m)^  ok    services: 16 of the 21 rows of tools/svcaccess\.py hold in \S+: "
                              r"phone-telephonyd: /run/phone/uicc\.sock \(phone-qcom-uicc\.socket: "
                              r"root:phone-telephonyd 0660\); phone-telephonyd: org\.freedesktop\.ModemManager1 ")
        self.assertRegex(out, r"(?m)^  ok    services: .*; not for this image: phone-audiod: "
                              r"/run/phone/hal-audio/hal-audio\.sock: no phone-hal-audio\.service in the image; "
                              r"phone-audiod: org\.bluealsa: no bluealsa\.service in the image; "
                              r"phone-nfcd: the NFC controller \(raw NCI\): sku\.json's nfc names no node \(netlink\); "
                              r"phone-nfcd: the eSE's SPI: sku\.json's nfc_ese names no node \(none\); "
                              r"phone-keystored: /dev/tee0: no phone-keystored\.service in the image$")
        self.assertRegex(out, r"(?m)^  ok    firmware: no package under a vendor's licence \(CLOSED, or proprietary in "
                              r"its name\) in build/tmp/deploy/licenses/oneplus_fajita/phone-image-oneplus-fajita\.rootfs/"
                              r"license\.manifest: the coprocessors' firmware is the phone's own, linked from its "
                              r"partitions at boot \(\[partitions\] firmware\)$")
        self.assertRegex(out, r'(?m)^  -     abl: the bootloader checks no vbmeta \(\[boot\] avb = "initramfs"\)')
        self.assertRegex(out, rf"(?m)^productcheck: {PHONE} passes 9 checks \(1 not for this board\){ENG}$")
        self.assertFalse(os.path.exists(os.path.join(sku.OUT, PHONE)))
        # No [firmware], no phone-fwcheck in its images: not asked for.
        self.assertNotIn("phone-fwcheck", out)

    # The 6T's image is handed on without its coprocessors' firmware, which
    # phone-initramfs links from the phone's own partitions at boot
    # (39-oneplus-6t.md §10): no package under a vendor's licence (CLOSED,
    # or proprietary in its name) in it or in its initramfs, the zap
    # shader's old place.
    def test_closed_firmware_in_the_6ts_image_is_refused(self):
        sdm845 = {"firmware-oneplus-sdm845": "CLOSED"}
        self.build(PHONE, initramfs={"busybox": "GPL-2.0-only", "phone-ota-init": "MIT"})
        rc, out = self.check(PHONE)
        self.assertEqual(rc, 0, out)
        self.assertRegex(out, r"(?m)^  ok    firmware: no package under a vendor's licence \(CLOSED, or proprietary in "
                              r"its name\) in \S+/phone-image-"
                              r"oneplus-fajita\.rootfs/license\.manifest, build/tmp/deploy/licenses/oneplus_fajita/"
                              r"phone-initramfs-oneplus-fajita/license\.manifest: ")
        for case, build, why in (
                ("in the image", {"manifest": MANIFEST + "firmware-oneplus-sdm845 all 19\n", "licences": sdm845},
                 r"build/tmp/deploy/licenses/oneplus_fajita/phone-image-oneplus-fajita\.rootfs/license\.manifest has "
                 r"firmware-oneplus-sdm845 \(CLOSED\)"),
                ("in the initramfs", {"initramfs": {"busybox": "GPL-2.0-only", **sdm845}},
                 r"\S+/phone-initramfs-oneplus-fajita/license\.manifest has firmware-oneplus-sdm845 \(CLOSED\)"),
                ("in both", {"manifest": MANIFEST + "firmware-oneplus-sdm845 all 19\n", "licences": sdm845,
                             "initramfs": sdm845},
                 r"\S+\.rootfs/license\.manifest has firmware-oneplus-sdm845 \(CLOSED\); \S+/phone-initramfs-"
                 r"oneplus-fajita/license\.manifest has firmware-oneplus-sdm845 \(CLOSED\)"),
                ("Proprietary, with another", {"manifest": MANIFEST + "vendor-blobs armv8a 1\n",
                                              "licences": {"vendor-blobs": "Proprietary & MIT"}},
                 r"\S+ has vendor-blobs \(Proprietary & MIT\)"),
                # A vendor's licence by its name (the private BSP repository's DEMO).
                ("a vendor's by name", {"manifest": MANIFEST + "vendor-blobs armv8a 1\n",
                                        "licences": {"vendor-blobs": "Qualcomm-DEMO-Proprietary"}},
                 r"\S+ has vendor-blobs \(Qualcomm-DEMO-Proprietary\)")):
            with self.subTest(case=case):
                out = self.refused(PHONE, "firmware", why + r": the coprocessors' firmware is the phone's own, "
                                   r"linked from its partitions at boot \(\[partitions\] firmware\), not the image's$",
                                   **build)
                self.assertRegex(out, rf"(?m)^productcheck: {PHONE} fails 1 of 9 checks{ENG}$")
        # A name alone is no licence.
        self.build(PHONE, manifest=MANIFEST + "closed-captions armv8a 1\n", licences={"closed-captions": "MIT"})
        self.assertEqual(self.check(PHONE)[0], 0)
        # A board whose image holds its coprocessors' firmware (the
        # QCM6490's [firmware]) keeps its vendor's packages.
        self.build(AB, manifest=MANIFEST + "firmware-qcm6490 all 1\n", licences={"firmware-qcm6490": "CLOSED"})
        rc, out = self.check(AB, "--package")
        self.assertEqual(rc, 0, out)
        self.assertNotIn("CLOSED", out)
        # No licence manifest: refused, not passed.
        self.build(PHONE)
        os.remove(os.path.join(self.work, "build/tmp/deploy/licenses/oneplus_fajita/phone-image-oneplus-fajita.rootfs/"
                                          "license.manifest"))
        rc, out = self.check(PHONE)
        self.assertEqual(rc, 1, out)
        self.assertRegex(out, r"(?m)^  FAIL  firmware: cannot read \S+/license\.manifest: ")

    # make product VERSION= (tools/version-conf.py): os-release's
    # IMAGE_VERSION, from PHONE_VERSION as About phone's version is.
    def test_the_version_asked_is_the_one_the_image_carries(self):
        self.build(PHONE, files={"usr/lib/os-release": 'ID=kario\nNAME="Kario"\nVERSION="0.1"\nIMAGE_VERSION="0.6.0"\n'})
        rc, out = self.check(PHONE, "--version", "0.6.0")
        self.assertEqual(rc, 0, out)
        self.assertRegex(out, r"(?m)^  ok    version: 0\.6\.0, as asked \(IMAGE_VERSION in "
                              r"build/tmp/deploy/images/oneplus-fajita/phone-image-oneplus-fajita\.rootfs\.ext4: "
                              r"/usr/lib/os-release\)$")
        self.assertRegex(out, rf"(?m)^productcheck: {PHONE} passes 9 checks \(1 not for this board\){ENG}$")
        rc, out = self.check(PHONE)
        self.assertEqual(rc, 0, out)
        self.assertRegex(out, r"(?m)^  ok    version: 0\.6\.0 \(IMAGE_VERSION in \S+\.rootfs\.ext4: /usr/lib/os-release\)$")

    def test_another_version_or_none_is_refused(self):
        for case, files, carried in (
                ("another", {"usr/lib/os-release": 'NAME="Kario"\nIMAGE_VERSION="0.5.0"\n'}, r"0\.5\.0"),
                ("its pre-release", {"usr/lib/os-release": 'IMAGE_VERSION="0.6.0-rc1"\n'}, r"0\.6\.0-rc1"),
                ("a development build's", {"usr/lib/os-release": 'NAME="Kario"\nVERSION="0.1"\n'}, "none"),
                ("no os-release", {}, "none")):
            with self.subTest(case=case):
                out = self.refused(PHONE, "version", rf"{carried}, not 0\.6\.0 \(--version\) \(IMAGE_VERSION in "
                                   r"\S+\.rootfs\.ext4: /usr/lib/os-release\)$", "--version", "0.6.0", files=files)
                self.assertRegex(out, rf"(?m)^productcheck: {PHONE} fails 1 of 9 checks{ENG}$")

    # QEMU's A/B build deploys its ext4 only as the slot image.
    def test_the_slot_image_is_read_where_there_is_no_plain_ext4(self):
        image = self.build(PHONE, files={"usr/lib/os-release": 'IMAGE_VERSION="0.6.0"\n'})
        os.rename(image + ".ext4", image + ".ext4.verity")
        with open(image + ".ext4.verity", "ab") as f:
            f.write(b"\xa5" * 3 * 4096)
        rc, out = self.check(PHONE, "--version", "0.6.0")
        self.assertEqual(rc, 0, out)
        for name in ("version", "passwords", "ssh"):
            self.assertRegex(out, rf"(?m)^  ok    {name}: .*\.rootfs\.ext4\.verity\b")
        os.remove(image + ".ext4.verity")
        rc, out = self.check(PHONE)
        self.assertEqual(rc, 1, out)
        self.assertRegex(out, r"(?m)^  FAIL  version: no \S+/phone-image-oneplus-fajita\.rootfs\.ext4$")

    # A machine config, parsed after local.conf, can undo product.yml's
    # PHONE_FIRMWARE_STRICT = "1": a coprocessor's firmware missing is then
    # phone-fwcheck's warning, and the build goes on.
    def test_a_firmware_check_that_warned_is_refused(self):
        every = sku.firmware_labels(productcheck.board_of(AB))
        qa = QA + fwcheck_log(self.tmp, AB, every, strict="0")
        self.assertIn("\nWARNING: the image lacks firmware that phone-sku-ref-t9-qcm6490-4g.dtb names:\n", qa)
        why = rf'phone-fwcheck warned instead of passing \(PHONE_FIRMWARE_STRICT not "1"\) in {QA_LOG}: '
        out = self.refused(AB, "firmware", rf"{why}7 of the 7 files phone-sku-ref-t9-qcm6490-4g\.dtb names not in the "
                           r"image$", "--package", qa=qa)
        self.assertRegex(out, rf"(?m)^productcheck: {AB} fails 1 of 10 checks{ENG}$")
        self.refused(AB, "firmware", rf"{why}1 of the 7 files \S+ names not in the image$", "--package",
                     qa=QA + fwcheck_log(self.tmp, AB, ("venus",), strict="0"))
        # Every problem at once: the firmware package's too.
        os.remove(os.path.join(sku.OUT, AB, "firmware", "vbmeta.img"))
        rc, out = self.check(AB)
        self.assertEqual(rc, 1, out)
        self.assertRegex(out, rf"(?m)^  FAIL  firmware: \S+ lacks vbmeta\.img; {why}1 of the 7 ")

    def test_a_firmware_check_that_did_not_pass_or_run_is_refused(self):
        for case, qa, why in (
                ("strict, the build failed", QA + fwcheck_log(self.tmp, AB, ("ipa",)),
                 r"phone-fwcheck did not pass in \S+: 1 of the 7 files \S+ names not in the image$"),
                ("an unreadable tree", QA + fwcheck_log(self.tmp, AB, data=b"\0" * 64),
                 rf"phone-fwcheck did not pass in {QA_LOG}: no count of the files phone-sku-ref-t9-qcm6490-4g\.dtb "
                 r"names$"),
                ("not run", QA, rf"no listing of phone-fwcheck in {QA_LOG}: the image's firmware check did not run$")):
            with self.subTest(case=case):
                out = self.refused(AB, "firmware", why, "--package", qa=qa)
                self.assertRegex(out, rf"(?m)^productcheck: {AB} fails 1 of 10 checks{ENG}$")

    # Strict or not, every file there is a pass.
    def test_a_firmware_check_that_passed_passes(self):
        for strict in ("1", "0"):
            with self.subTest(strict=strict):
                self.build(AB, qa=QA + fwcheck_log(self.tmp, AB, strict=strict))
                rc, out = self.check(AB, "--package")
                self.assertEqual(rc, 0, out)
                self.assertRegex(out, r"(?m)^  ok    firmware: boot\.img, super\.img, vbmeta\.img, vbmeta_system\.img "
                                      rf"in \S+, this build's; phone-fwcheck passed in {QA_LOG}: 7 of the 7 files "
                                      r"phone-sku-ref-t9-qcm6490-4g\.dtb names in the image$")
                self.assertRegex(out, rf"(?m)^productcheck: {AB} passes 10 checks{ENG}$")

    def test_bring_up_is_refused(self):
        for pkg in ("phone-bringup", "phone-bringup-network"):
            with self.subTest(pkg=pkg):
                out = self.refused(PHONE, "packages", rf"\S+/phone-image-oneplus-fajita\.rootfs\.manifest has {pkg}$",
                                   manifest=MANIFEST + f"{pkg} armv8a 0.1\n")
                self.assertRegex(out, rf"(?m)^productcheck: {PHONE} fails 1 of 9 checks{ENG}$")

    def test_the_bring_up_probe_is_refused(self):
        for pkg in ("phone-fw-boardprobe", "phone-sku-boardprobe"):
            with self.subTest(pkg=pkg):
                self.refused(PHONE, "packages", rf"\S+\.manifest has {pkg}$", manifest=MANIFEST + f"{pkg} armv8a 0.1\n")
        self.refused(AB, "packages", r"\S+\.manifest has phone-fw-boardprobe, phone-sku-boardprobe$", "--package",
                     manifest=MANIFEST + "phone-sku-boardprobe kario_qcm6490 0.1\nphone-fw-boardprobe armv8a 0.1\n")

    def test_a_developer_tool_is_refused(self):
        self.refused(PHONE, "packages", r"\S+\.manifest has phone-fw-cryptbench$",
                     manifest=MANIFEST + "phone-fw-cryptbench armv8a 0.1\n")

    # With the mark phone-sandbox would bind a CA bundle the selftest made
    # over an app's system one: a user image never has it.
    def test_the_test_ca_mark_is_refused(self):
        self.refused(PHONE, "packages", r"\S+\.manifest has phone-fw-testca$",
                     manifest=MANIFEST + "phone-fw-testca armv8a 0.1\n")
        self.refused(PHONE, "packages", r"\S+\.manifest has phone-fw-testca$",
                     manifest=DEVSSH_MANIFEST + "phone-fw-testca armv8a 0.1\n")

    # A phone's eSE is the chip's: nfcd hosts none of its applets, and the
    # test applet hosts are QEMU's alone, Feiqian's too (its layer's
    # phone-image.bbappend adds it on qemuall only).
    def test_the_test_applet_host_is_refused(self):
        self.refused(PHONE, "packages", r"\S+\.manifest has phone-fw-applettest$",
                     manifest=MANIFEST + "phone-fw-applettest armv8a 0.1\n")
        self.refused(PHONE, "packages", r"\S+\.manifest has feiqian-applets$",
                     manifest=MANIFEST + "feiqian armv8a 0.1\nfeiqian-applets armv8a 0.1\n")
        out = self.refused(AB, "packages", r"\S+\.manifest has feiqian-applets, phone-fw-applettest$", "--package",
                           manifest=MANIFEST + "feiqian-applets armv8a 0.1\nphone-fw-applettest armv8a 0.1\n")
        self.assertRegex(out, rf"(?m)^productcheck: {AB} fails 1 of 10 checks{ENG}$")

    def test_an_ssh_server_is_refused(self):
        for pkg in ("dropbear", "openssh-sshd"):
            with self.subTest(pkg=pkg):
                self.refused(PHONE, "packages", rf"\S+\.manifest has {pkg}$", manifest=MANIFEST + f"{pkg} armv8a 2025.88\n")
        self.refused(PHONE, "packages", r"\S+\.manifest has dropbear, phone-bringup$",
                     manifest=MANIFEST + "phone-bringup armv8a 0.1\ndropbear armv8a 2025.88\n")
        self.refused(PHONE, "packages", r"\S+\.manifest has openssh-sshd$",
                     manifest=DEVSSH_MANIFEST + "openssh-sshd armv8a 9.9\n")

    # Stand-ins for a vendor's files not delivered yet never ship, whatever
    # they stand in for: the name's suffix says so.
    def test_a_placeholder_delivery_is_refused(self):
        why = r" \(of a placeholder delivery: \*-demo\)$"
        out = self.refused(AB, "packages", rf"\S+/phone-image-kario-qcm6490\.rootfs\.manifest has "
                           rf"firmware-example-demo{why}", "--package",
                           manifest=MANIFEST + "firmware-example-demo kario_qcm6490 0.1\n")
        self.assertRegex(out, rf"(?m)^productcheck: {AB} fails 1 of 10 checks{ENG}$")
        self.refused(PHONE, "packages", rf"\S+\.manifest has firmware-example-demo, phone-example-demo{why}",
                     manifest=MANIFEST + "phone-example-demo armv8a 1.0\nfirmware-example-demo armv8a 0.1\n")
        self.refused(PHONE, "packages", rf"\S+\.manifest has dropbear; firmware-example-demo{why}",
                     manifest=MANIFEST + "firmware-example-demo armv8a 0.1\ndropbear armv8a 2025.88\n")
        # Only the suffix.
        self.build(AB, manifest=MANIFEST + "demo-data all 1.0\nlibdemo1 armv8a 1.0\nmesa-demos armv8a 9.0\n"
                                           "phone-demo-tools armv8a 0.1\n")
        rc, out = self.check(AB, "--package")
        self.assertEqual(rc, 0, out)
        self.assertRegex(out, r"(?m)^  ok    packages: 8 in \S+, .*, no package of a placeholder delivery \(\*-demo\)$")

    @staticmethod
    def devssh(files=(), links=(), **build):
        """A user image with the developer account's SSH, as build's
        arguments; files and links changed (None: left out)."""
        return {"manifest": DEVSSH_MANIFEST, "passwd": DEV_PASSWD, "shadow": DEV_SHADOW, **build,
                "files": {**DEVSSH_FILES, **dict(files)}, "links": {**DEVSSH_LINKS, **dict(links)}}

    def test_the_developer_accounts_ssh_passes(self):
        self.build(PHONE, **self.devssh())
        rc, out = self.check(PHONE)
        self.assertEqual(rc, 0, out)
        args = re.search(r"(?m)^ExecStart=/usr/sbin/dropbear (.*)$", DEVSSH_UNIT)[1]
        for name, said in (
                ("packages", "6 in build/tmp/deploy/images/oneplus-fajita/phone-image-oneplus-fajita.rootfs.manifest, "
                             "no phone-bringup, no bring-up probe (phone-fw-boardprobe, phone-sku-boardprobe), "
                             "no developer tool (phone-fw-cryptbench), no test CA's mark (phone-fw-testca), "
                             "no test applet host (phone-fw-applettest, feiqian-applets), "
                             "no SSH server but phone-devssh's dropbear, "
                             "no package of a placeholder delivery (*-demo)"),
                ("passwords", "root locked, dev locked, none of the 10 accounts without a password "),
                ("ssh", f"phone-devssh@.service: dropbear {args}; none started at boot; dropbear.socket, "
                        "dropbear@.service masked; no keys in the image; dev (2000) in no other group")):
            self.assertRegex(out, rf"(?m)^  ok    {name}: {re.escape(said)}")
        self.assertRegex(out, rf"(?m)^productcheck: {PHONE} passes 9 checks")
        line = re.search(r"(?m)^ExecStart=.*$", DEVSSH_UNIT)[0]
        unit = f"{UNITS}/phone-devssh@.service"
        for case, files in (
                ("flags together", {unit: DEVSSH_UNIT.replace(line, line.replace(" -w -s", " -ws"))}),
                ("values in the word", {unit: DEVSSH_UNIT.replace(
                    line, line.replace("-G dev", "-Gdev").replace("-p 10.71.0.1:22", "-p10.71.0.1:22"))}),
                ("no key file", {"var/lib/phone/devkeys/authorized_keys": None})):
            with self.subTest(case=case):
                self.build(PHONE, **self.devssh(files))
                rc, out = self.check(PHONE)
                self.assertEqual(rc, 0, out)

    def test_a_weaker_ssh_is_refused(self):
        line = re.search(r"(?m)^ExecStart=.*$", DEVSSH_UNIT)[0]

        def unit(new):
            return {f"{UNITS}/phone-devssh@.service": DEVSSH_UNIT.replace(line, new)}

        key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOVhcdTKM+KkcEdvUxa2d4cUwOtSn7HvnaldTWMIRsWd someone@somewhere\n"
        group = DEVSSH_FILES["etc/group"]
        for case, build, why in (
                ("root logs in", self.devssh(unit(line.replace(" -w", ""))),
                 r"phone-devssh@\.service: dropbear without -w \(root logs in\)"),
                ("passwords", self.devssh(unit(line.replace(" -s", ""))),
                 r"phone-devssh@\.service: dropbear without -s \(passwords log in\)"),
                ("a blank password", self.devssh(unit(line + " -B")),
                 r"phone-devssh@\.service: dropbear with -B \(a blank password logs in\)"),
                ("another group", self.devssh(unit(line.replace("-G dev", "-G video"))),
                 r"phone-devssh@\.service: not for the developer account alone \(-G dev\)"),
                ("any account", self.devssh(unit(line.replace(" -G dev", ""))),
                 r"phone-devssh@\.service: not for the developer account alone \(-G dev\)"),
                ("keys from the homes", self.devssh(unit(line.replace(" -D /var/lib/phone/devkeys", ""))),
                 r"phone-devssh@\.service: keys from the accounts' homes, not the Shell's \(-D\)"),
                ("every address", self.devssh(unit(line.replace("-p 10.71.0.1:22", "-p 22"))),
                 r"phone-devssh@\.service: listens beyond the cable's address \(-p 10\.71\.0\.1:PORT\)"),
                ("one more address", self.devssh(unit(line + " -p 2222")),
                 r"phone-devssh@\.service: listens beyond the cable's address \(-p 10\.71\.0\.1:PORT\)"),
                ("any link", self.devssh(unit(line.replace(" -l %i", ""))),
                 r"phone-devssh@\.service: not bound to the cable's link \(-l\)"),
                ("a drop-in", self.devssh({f"{MASKS}/phone-devssh@.service.d/50-more.conf":
                                           "[Service]\nExecStart=\nExecStart=/usr/sbin/dropbear -F -w -G dev "
                                           "-D /var/lib/phone/devkeys -p 10.71.0.1:22 -l %i\n"}),
                 r"phone-devssh@\.service: dropbear without -s \(passwords log in\)"),
                ("dropbear's own", self.devssh(links={f"{MASKS}/dropbear@.service": None}),
                 r"dropbear@\.service: dropbear without -s \(passwords log in\)"),
                ("dropbear's own at boot", self.devssh(
                    {"etc/default/dropbear": 'DROPBEAR_EXTRA_ARGS="-w -s -D /var/lib/phone/devkeys"\n'},
                    {f"{MASKS}/dropbear@.service": None, f"{MASKS}/dropbear.socket": None,
                     f"{MASKS}/sockets.target.wants/dropbear.socket": f"/{UNITS}/dropbear.socket"}),
                 r"dropbear\.socket starts at boot"),
                ("the developer account's at boot", self.devssh(links={
                    f"{MASKS}/multi-user.target.wants/phone-devssh@usb0.service": f"/{UNITS}/phone-devssh@.service"}),
                 r"phone-devssh@usb0\.service starts at boot \(the Shell starts it\)"),
                ("openssh's", self.devssh({f"{UNITS}/sshd@.service": "[Service]\nExecStart=-/usr/sbin/sshd -i\n"}),
                 r"sshd@\.service runs openssh's sshd"),
                ("a key for the developer account", self.devssh({"var/lib/phone/devkeys/authorized_keys": key}),
                 r"/var/lib/phone/devkeys/authorized_keys has keys"),
                ("a key for root", self.devssh({"home/root/.ssh/authorized_keys": key}),
                 r"/home/root/\.ssh/authorized_keys has keys"),
                ("root's account", self.devssh(passwd=DEV_PASSWD.replace("dev:x:2000:2000", "dev:x:0:2000")),
                 r"no developer account dev of uid and gid 2000 \(0:2000\)"),
                ("no account", self.devssh(passwd=PASSWD), r"no developer account dev of uid and gid 2000"),
                ("no group", self.devssh({"etc/group": group.replace("dev:x:2000:\n", "")}),
                 r"no group dev of gid 2000"),
                ("in a group of the system's",
                 self.devssh({"etc/group": group.replace("video:x:44:", "video:x:44:dev")}), r"dev is in video")):
            with self.subTest(case=case):
                self.refused(PHONE, "ssh", rf"\S+/phone-image-oneplus-fajita\.rootfs\.ext4: (.*; )?{why}(;|$)", **build)

    def test_an_account_without_a_password_is_refused(self):
        for case, passwd, shadow, who in (
                ("root's in /etc/shadow", PASSWD, SHADOW.replace("root:*:", "root::"), "root"),
                ("root's in /etc/passwd", PASSWD.replace("root:x:", "root::"), SHADOW, "root"),
                ("no /etc/shadow", PASSWD.replace("root:x:", "root::"), None, "root"),
                ("another account's", PASSWD + "dev:x:2000:2000::/home/dev:/bin/sh\n", SHADOW + "dev::20000::::::\n",
                 "dev")):
            with self.subTest(case=case):
                self.refused(PHONE, "passwords", rf"\S+/phone-image-oneplus-fajita\.rootfs\.ext4: no password for {who}$",
                             passwd=passwd, shadow=shadow)

    def test_root_or_the_developer_account_with_a_password_is_refused(self):
        root, dev = ("root:*:", "root:$6$salt$hash:"), ("dev:!:", "dev:$6$salt$hash:")
        for who, shadow in (("root", DEV_SHADOW.replace(*root)), ("dev", DEV_SHADOW.replace(*dev)),
                            ("root, dev", DEV_SHADOW.replace(*root).replace(*dev))):
            with self.subTest(who=who):
                self.refused(PHONE, "passwords", rf"\S+\.rootfs\.ext4: a password for {who} \(root is locked, ",
                             **self.devssh(shadow=shadow))

    # wt-evalsecurity2 (2026-12-16): RAUC's and BlueZ's own policies let
    # anyone on the system bus call them, and every service's user and the
    # developer account reach the bus; the images had them until then.
    def test_a_bus_service_anyone_may_call_is_refused(self):
        img = r"\S+/phone-image-oneplus-fajita\.rootfs\.ext4: "
        self.refused(PHONE, "bus", img + r"anyone may call org\.bluez \(/usr/share/dbus-1/system\.d/bluetooth\.conf\); "
                     r"anyone may call de\.pengutronix\.rauc \(/usr/share/dbus-1/system\.d/de\.pengutronix\.rauc\.conf\)$",
                     files={f"{BUS_DIR}/bluetooth.conf": BLUEZ_POLICY, f"{BUS_DIR}/de.pengutronix.rauc.conf": RAUC_POLICY})
        # A link in /etc's directory is read where it points.
        self.refused(PHONE, "bus", img + r"anyone may call de\.pengutronix\.rauc \(/etc/dbus-1/system\.d/rauc\.conf\)$",
                     files={"usr/share/phone/rauc.conf": RAUC_POLICY},
                     links={"etc/dbus-1/system.d/rauc.conf": "/usr/share/phone/rauc.conf"})
        self.refused(PHONE, "bus", img + r"anyone may own org\.example \(/etc/dbus-1/system-local\.conf\)$",
                     files={"etc/dbus-1/system-local.conf":
                            '<busconfig><policy context="default"><allow own="org.example"/></policy></busconfig>'})
        self.refused(PHONE, "bus", r"\S+\.rootfs\.ext4 has no system\.conf of the system bus "
                     r"\(/usr/share/dbus-1/system\.conf, /etc/dbus-1/system\.conf\)$", files={BUS_CONF: None})

    def test_the_layers_bus_policies_pass(self):
        layer = sku.LAYER
        self.build(PHONE, files={
            f"{BUS_DIR}/org.freedesktop.ModemManager1.conf":
                read(layer, "recipes-phone", "phone-telephonyd", "files", "org.freedesktop.ModemManager1.conf"),
            f"{BUS_DIR}/de.pengutronix.rauc.conf":
                read(layer, "dynamic-layers", "rauc", "recipes-core", "rauc", "files", "de.pengutronix.rauc.conf"),
            f"{BUS_DIR}/bluetooth.conf": read(layer, "recipes-connectivity", "bluez5", "files", "bluetooth.conf"),
            f"{BUS_DIR}/bluealsa.conf": read(layer, "recipes-multimedia", "bluealsa", "files", "bluealsa.conf"),
            f"{BUS_DIR}/org.freedesktop.hostname1.conf": HOSTNAMED_POLICY,
            f"{BUS_DIR}/iwd-dbus.conf": IWD_POLICY,
            "etc/group": "root:x:0:\nwheel:x:10:root\nnetdev:x:28:\nphone-telephonyd:x:9802:\n"})
        rc, out = self.check(PHONE)
        self.assertEqual(rc, 0, out)
        bluealsa = r" \(/usr/share/dbus-1/system\.d/bluealsa\.conf\); "
        self.assertRegex(out, r"(?m)^  ok    bus: 7 policy files of the system bus in \S+\.rootfs\.ext4: anyone may call "
                              r"no service but the bus and systemd's, which look at each caller, and own no name; "
                              r"bluealsa may call org\.bluealsa" + bluealsa + r"bluealsa may call org\.bluez" + bluealsa +
                              r"bluealsa may own org\.bluealsa" + bluealsa + r"phone-audiod may call org\.bluealsa" +
                              bluealsa + r"phone-audiod may call org\.bluez" + bluealsa +
                              r"phone-telephonyd may call org\.freedesktop\.ModemManager1 "
                              r"\(/usr/share/dbus-1/system\.d/org\.freedesktop\.ModemManager1\.conf\)$")

    # tools/svcaccess.py's rows (17-app-sandbox.md §5.8), a test each: a
    # service running as a user of its own the image does not let open
    # what it must is refused, by the file in the image, what it says and
    # what the user needs.
    def services(self, ident, status, **build):
        """The services check's line of a build, of the status given (ok,
        FAIL or -): what it says."""
        self.build(ident, **build)
        rc, out = self.check(ident, "--package")
        m = re.search(r"(?m)^  (ok|FAIL|-) +services: (.*)$", out)
        self.assertIsNotNone(m, out)
        self.assertEqual((m[1], rc), (status, int(status == "FAIL")), out)
        return m[2]

    def test_the_uicc_socket_lets_telephonyd_in(self):
        uicc = f"{UNITS}/phone-qcom-uicc.socket"
        said = self.services(PHONE, "FAIL", files={uicc: UICC_PINNED})
        self.assertEqual(said, "phone-telephonyd cannot connect to /run/phone/uicc.sock (the SIM's logical channels: the "
                               "SIM as a secure element, OMAPI and NFC on SIM1): /usr/lib/systemd/system/"
                               "phone-qcom-uicc.socket says SocketMode=0600 and no SocketUser= or SocketGroup= (root:root "
                               "0600); phone-telephonyd runs as phone-telephonyd in phone-telephonyd (/usr/lib/systemd/"
                               "system/phone-telephonyd.service) and needs SocketGroup=phone-telephonyd and "
                               "SocketMode=0660; that file is kario-bsp's meta-kario-qcom/recipes-bsp/phone-qcom/files/"
                               "phone-qcom-uicc.socket, and yocto/kas/phone-fajita.yml pins kario-bsp at "
                               f"{BSP_PIN['tag']} ({BSP_PIN['commit'][:12]}): publish kario-bsp with the change and "
                               "repin (scripts/kario-bsp.py repin)")
        self.assertRegex(self.check(PHONE)[1], rf"(?m)^productcheck: {PHONE} fails 1 of 9 checks{ENG}$")
        said = self.services(PHONE, "FAIL", files={uicc: UICC.replace("SocketMode=0660", "SocketMode=0600")})
        self.assertIn("phone-qcom-uicc.socket says SocketGroup=phone-telephonyd, SocketMode=0600 and no SocketUser= "
                      "(root:phone-telephonyd 0600); ", said)
        for case, files, held in (
                ("a drop-in", {uicc: UICC_PINNED, f"{MASKS}/phone-qcom-uicc.socket.d/50-group.conf":
                               "[Socket]\nSocketGroup=phone-telephonyd\nSocketMode=0660\n"},
                 "root:phone-telephonyd 0660"),
                ("its owner", {uicc: UICC_PINNED.replace("SocketMode=", "SocketUser=phone-telephonyd\nSocketMode=")},
                 "phone-telephonyd:phone-telephonyd 0600")):
            with self.subTest(case=case):
                said = self.services(PHONE, "ok", files=files)
                self.assertIn(f"phone-telephonyd: /run/phone/uicc.sock (phone-qcom-uicc.socket: {held}); ", said)
        # A board without the socket (QEMU's, the QCM6490's).
        said = self.services(PHONE, "ok", files={uicc: None})
        self.assertIn("; not for this image: phone-telephonyd: /run/phone/uicc.sock: no socket unit of the image "
                      "listens on it (a board without it)", said)

    def test_modemmanager_takes_telephonyds_calls(self):
        said = self.services(PHONE, "ok")
        self.assertIn('; phone-telephonyd: org.freedesktop.ModemManager1 (<allow send_destination="org.freedesktop.'
                      'ModemManager1"/> for user phone-telephonyd in /usr/share/dbus-1/system.d/org.freedesktop.'
                      'ModemManager1.conf); ', said)
        said = self.services(PHONE, "FAIL", files={MM_POLICY: None})
        self.assertEqual(said, "phone-telephonyd cannot call org.freedesktop.ModemManager1 (the modem: calls, messages, "
                               'the SIM): on the system bus the last rule for it is <deny send_type="method_call"/> for '
                               "context default in /usr/share/dbus-1/system.conf; it runs as phone-telephonyd and needs "
                               '<allow send_destination="org.freedesktop.ModemManager1"/> in a <policy '
                               'user="phone-telephonyd"> (/usr/share/dbus-1/system.d/org.freedesktop.ModemManager1.conf, '
                               "which the image lacks)")
        root_only = edited("org.freedesktop.ModemManager1.conf", '  <policy user="phone-telephonyd">\n    <allow '
                           'send_destination="org.freedesktop.ModemManager1"/>\n  </policy>\n', "")
        said = self.services(PHONE, "FAIL", files=root_only)
        self.assertTrue(said.endswith("(/usr/share/dbus-1/system.d/org.freedesktop.ModemManager1.conf)"), said)
        said = self.services(PHONE, "FAIL", files={"etc/dbus-1/system.d/50-local.conf": (
            '<busconfig><policy context="mandatory"><deny send_destination="org.freedesktop.ModemManager1"/>'
            "</policy></busconfig>\n")})
        self.assertIn('the last rule for it is <deny send_destination="org.freedesktop.ModemManager1"/> for context '
                      "mandatory in /etc/dbus-1/system.d/50-local.conf; ", said)
        said = self.services(PHONE, "ok", files=edited("org.freedesktop.ModemManager1.conf",
                                                       '<policy user="phone-telephonyd">',
                                                       '<policy group="phone-telephonyd">'))
        self.assertIn("for group phone-telephonyd in ", said)

    def test_smsd_reaches_telephonyds_socket(self):
        no_group = edited("phone-smsd.service", "SupplementaryGroups=phone-telephonyd\n", "")
        why = ("phone-smsd cannot connect to /run/phone/telephony/telephonyd.sock (telephonyd's socket: the messages): "
               "phone-telephonyd makes it phone-telephonyd:phone-telephonyd 0660 (/usr/lib/systemd/system/"
               "phone-telephonyd.service); phone-smsd runs as phone-smsd in phone-smsd (/usr/lib/systemd/system/"
               "phone-smsd.service{}) and needs phone-telephonyd among its groups (SupplementaryGroups=phone-telephonyd)")
        self.assertEqual(self.services(PHONE, "FAIL", files=no_group), why.format(""))
        drop_in = f"{MASKS}/phone-smsd.service.d/50-local.conf"
        self.assertEqual(self.services(PHONE, "FAIL", files={drop_in: "[Service]\nSupplementaryGroups=\n"}),
                         why.format(f" with /{drop_in}"))
        # A member of the group in /etc/group: systemd gives the user its
        # groups.
        said = self.services(PHONE, "ok", files={**no_group, "etc/group": "root:x:0:\nphone-telephonyd:x:9802:phone-smsd\n"})
        self.assertIn("phone-smsd: /run/phone/telephony/telephonyd.sock (made by phone-telephonyd as "
                      "phone-telephonyd:phone-telephonyd 0660)", said)

    def test_nfcd_reaches_telephonyds_socket(self):
        said = self.services(PHONE, "FAIL", files=edited("phone-nfcd.service", "SupplementaryGroups=phone-telephonyd\n",
                                                         ""))
        self.assertTrue(said.startswith("phone-nfcd cannot connect to /run/phone/telephony/telephonyd.sock "
                                        "(telephonyd's socket: the cards in the SIM): phone-telephonyd makes it "), said)
        closed = edited("phone-telephonyd.service", "RuntimeDirectoryMode=0755", "RuntimeDirectoryMode=0700")
        said = self.services(PHONE, "FAIL", files=closed)
        self.assertIn("phone-nfcd cannot connect to /run/phone/telephony/telephonyd.sock (telephonyd's socket: the cards "
                      "in the SIM): /usr/lib/systemd/system/phone-telephonyd.service makes /run/phone/telephony "
                      "phone-telephonyd:phone-telephonyd 0700 (RuntimeDirectoryMode=), which phone-nfcd (phone-nfcd in "
                      "phone-nfcd, phone-telephonyd) cannot pass through", said)
        self.services(PHONE, "ok", files=edited("phone-telephonyd.service", "RuntimeDirectoryMode=0755",
                                                "RuntimeDirectoryMode=0750"))

    def test_audiod_reaches_telephonyds_socket(self):
        said = self.services(PHONE, "FAIL", files=edited("phone-audiod.service", "SupplementaryGroups=audio "
                                                         "phone-telephonyd\n", "SupplementaryGroups=audio\n"))
        self.assertEqual(said, "phone-audiod cannot connect to /run/phone/telephony/telephonyd.sock (telephonyd's "
                               "socket: the calls' sound): phone-telephonyd makes it phone-telephonyd:phone-telephonyd "
                               "0660 (/usr/lib/systemd/system/phone-telephonyd.service); phone-audiod runs as "
                               "phone-audiod in phone-audiod, audio, phone-decoders (/usr/lib/systemd/system/"
                               "phone-audiod.service) and needs phone-telephonyd among its groups "
                               "(SupplementaryGroups=phone-telephonyd)")

    def test_audiod_reaches_the_audio_hal_bridges_socket(self):
        # Only the emulator's images have the bridge (phone-halhost), and
        # phone-sku's drop-in giving audiod --hal-call and the bridge's group
        # (tools/sku.py's call_route = "hal").
        self.assertIn("; not for this image: phone-audiod: /run/phone/hal-audio/hal-audio.sock: no "
                      "phone-hal-audio.service in the image; ", self.services(PHONE, "ok"))
        unit = f"{UNITS}/phone-hal-audio.service"
        bridge = read(HAL_FILES, "phone-hal-audio.service")
        drop_in = {f"{UNITS}/phone-audiod.service.d/hal-call.conf": sku.audiod_hal_conf(sku.load("boards", "qemuarm64"))}
        said = self.services(PHONE, "ok", files={unit: bridge, **drop_in})
        self.assertIn("; phone-audiod: /run/phone/hal-audio/hal-audio.sock (made by phone-hal-audio as "
                      "phone-hal-audio:phone-hal-audio 0660); ", said)
        why = ("phone-audiod cannot connect to /run/phone/hal-audio/hal-audio.sock (phone-hal-audio's socket: a call's "
               "route through the vendor's audio HAL): ")
        groups = "phone-audiod, audio, phone-telephonyd, phone-decoders"
        # The bridge beside an audiod without the drop-in (a board whose
        # calls go through UCM): neither the socket nor its directory.
        self.assertEqual(self.services(PHONE, "FAIL", files={unit: bridge}),
                         why + "phone-hal-audio makes it phone-hal-audio:phone-hal-audio 0660 (/usr/lib/systemd/system/"
                         f"phone-hal-audio.service); phone-audiod runs as phone-audiod in {groups} (/usr/lib/systemd/"
                         "system/phone-audiod.service) and needs phone-hal-audio among its groups "
                         "(SupplementaryGroups=phone-hal-audio); /usr/lib/systemd/system/phone-hal-audio.service makes "
                         "/run/phone/hal-audio phone-hal-audio:phone-hal-audio 0750 (RuntimeDirectoryMode=), which "
                         f"phone-audiod (phone-audiod in {groups}) cannot pass through")
        closed = bridge.replace("RuntimeDirectoryMode=0750", "RuntimeDirectoryMode=0700")
        self.assertNotEqual(closed, bridge)
        self.assertEqual(self.services(PHONE, "FAIL", files={unit: closed, **drop_in}),
                         why + "/usr/lib/systemd/system/phone-hal-audio.service makes /run/phone/hal-audio "
                         "phone-hal-audio:phone-hal-audio 0700 (RuntimeDirectoryMode=), which phone-audiod (phone-audiod "
                         f"in {groups}, phone-hal-audio) cannot pass through")

    def test_audiod_reaches_bluealsa(self):
        # The images with Bluetooth headsets (phone-qemuarm64.yml's
        # phone-bluetooth-audio): bluealsa's unit and policy as meta-phone
        # installs them.
        files = os.path.join(sku.LAYER, "recipes-multimedia", "bluealsa", "files")
        unit, policy = f"{UNITS}/bluealsa.service", f"{BUS_DIR}/bluealsa.conf"
        said = self.services(PHONE, "ok", files={unit: read(files, "bluealsa.service"),
                                                 policy: read(files, "bluealsa.conf")})
        self.assertIn('; phone-audiod: org.bluealsa (<allow send_destination="org.bluealsa"/> for user phone-audiod in '
                      "/usr/share/dbus-1/system.d/bluealsa.conf); ", said)
        self.assertEqual(self.services(PHONE, "FAIL", files={unit: read(files, "bluealsa.service")}),
                         "phone-audiod cannot call org.bluealsa (bluealsa: the Bluetooth headsets it plays to): on the "
                         'system bus the last rule for it is <deny send_type="method_call"/> for context default in '
                         "/usr/share/dbus-1/system.conf; it runs as phone-audiod and needs <allow "
                         'send_destination="org.bluealsa"/> in a <policy user="phone-audiod"> '
                         "(/usr/share/dbus-1/system.d/bluealsa.conf, which the image lacks)")

    def test_pushd_reaches_keystoreds_socket(self):
        said = self.services(PHONE, "ok")
        self.assertIn("; phone-pushd: /run/phone/keystored.sock (phone-keystored.socket: root:phone-pushd 0660); ", said)
        why = ("phone-pushd cannot connect to /run/phone/keystored.sock (keystored: pushd's attestation): /usr/lib/"
               "systemd/system/phone-keystored.socket{} says {}; phone-pushd runs as phone-pushd in {} (/usr/lib/systemd/"
               "system/phone-pushd.service{}) and needs SocketGroup=phone-pushd and SocketMode=0660{}")
        drop_in = f"{MASKS}/phone-pushd.service.d/50-local.conf"
        for case, files, says in (
                ("no group", edited("phone-keystored.socket", "SocketGroup=phone-pushd\n", ""),
                 ("", "SocketMode=0660 and no SocketUser= or SocketGroup= (root:root 0660)", "phone-pushd", "", "")),
                ("its mode", {f"{MASKS}/phone-keystored.socket.d/50-local.conf": "[Socket]\nSocketMode=0600\n"},
                 (f" with /{MASKS}/phone-keystored.socket.d/50-local.conf",
                  "SocketGroup=phone-pushd, SocketMode=0600 and no SocketUser= (root:phone-pushd 0600)", "phone-pushd",
                  "", "")),
                ("another group", {drop_in: "[Service]\nGroup=phone-smsd\n"},
                 ("", "SocketGroup=phone-pushd, SocketMode=0660 and no SocketUser= (root:phone-pushd 0660)",
                  "phone-smsd", f" with /{drop_in}", " with phone-pushd among its groups"))):
            with self.subTest(case=case):
                self.assertEqual(self.services(PHONE, "FAIL", files=files), why.format(*says))

    def test_audiod_opens_the_sound_cards_controls(self):
        said = self.services(PHONE, "ok")
        self.assertIn("; phone-audiod: /dev/snd/controlC0 rw (root:audio 0660 by 50-udev-default.rules); ", said)
        runs = ("phone-audiod runs as phone-audiod in {} (/usr/lib/systemd/system/phone-audiod.service) and needs it "
                "in group audio with mode 0660 (a udev rule's GROUP= and MODE=)")
        for case, build, why in (
                ("no rule", {"links": {"etc/udev/rules.d/50-udev-default.rules": "/dev/null"}},
                 "the image's udev rules make it root:root 0600 (no rule sets its group or mode); " +
                 runs.format("phone-audiod, audio, phone-telephonyd, phone-decoders")),
                ("not in audio", {"files": edited("phone-audiod.service", "SupplementaryGroups=audio ",
                                                  "SupplementaryGroups=")},
                 'the image\'s udev rules make it root:audio 0660 (GROUP="audio" at /usr/lib/udev/rules.d/'
                 "50-udev-default.rules:12); " + runs.format("phone-audiod, phone-telephonyd, phone-decoders") +
                 " and audio among its groups"),
                ("its device policy", {"files": edited("phone-audiod.service", "DeviceAllow=char-116 rw\n", "")},
                 "/usr/lib/systemd/system/phone-audiod.service: DevicePolicy=closed, DeviceAllow=char-13 r shut "
                 "/dev/snd/controlC0 out")):
            with self.subTest(case=case):
                said = self.services(PHONE, "FAIL", **build)
                self.assertIn("phone-audiod cannot open /dev/snd/controlC0 for reading and writing (the sound card's "
                              f"controls): {why}", said)
        # The major by the name /proc/devices gives it.
        self.services(PHONE, "ok", files=edited("phone-audiod.service", "DeviceAllow=char-116 rw",
                                                "DeviceAllow=char-alsa rw"))

    def test_audiod_opens_the_sound_cards_playback(self):
        local = "etc/udev/rules.d/90-local.rules"
        said = self.services(PHONE, "FAIL", files={local: 'SUBSYSTEM=="sound", KERNEL=="pcm*", MODE="0600"\n'})
        self.assertIn("phone-audiod cannot open /dev/snd/pcmC0D0p for reading and writing (the sound card's playback): "
                      'the image\'s udev rules make it root:audio 0600 (GROUP="audio" at /usr/lib/udev/rules.d/'
                      f'50-udev-default.rules:12; MODE="0600" at /{local}:1); ', said)
        self.assertNotIn("controlC0", said)
        # A := before it is final.
        said = self.services(PHONE, "ok", files={local: 'SUBSYSTEM=="sound", KERNEL=="pcm*", MODE="0600"\n',
                                                 "etc/udev/rules.d/49-local.rules": 'SUBSYSTEM=="sound", MODE:="0660"\n'})
        self.assertIn("phone-audiod: /dev/snd/pcmC0D0p rw (root:audio 0660 by 50-udev-default.rules, 49-local.rules)",
                      said)

    def test_audiod_reads_the_headset_jack(self):
        said = self.services(PHONE, "ok")
        self.assertIn("; phone-audiod: /dev/input/event0 r (root:phone-audiod 0640 by 60-phone-audiod.rules); ", said)
        said = self.services(PHONE, "FAIL", files={f"{UDEV}/60-phone-audiod.rules": None})
        self.assertEqual(said, "phone-audiod cannot read /dev/input/event0 (the headset jack, where the board has one): "
                               'the image\'s udev rules make it root:input 0660 (GROUP="input" at /usr/lib/udev/rules.d/'
                               "50-udev-default.rules:3); phone-audiod runs as phone-audiod in phone-audiod, audio, "
                               "phone-telephonyd, phone-decoders (/usr/lib/systemd/system/phone-audiod.service) and "
                               "needs it in group "
                               "phone-audiod with mode 0640 (a udev rule's GROUP= and MODE=)")
        said = self.services(PHONE, "FAIL", files=edited("phone-audiod.service", "DeviceAllow=char-13 r\n", ""))
        self.assertIn("phone-audiod.service: DevicePolicy=closed, DeviceAllow=char-116 rw shut /dev/input/event0 out",
                      said)

    def test_displayd_opens_the_panel(self):
        said = self.services(PHONE, "ok")
        self.assertIn("; phone-displayd: /dev/dri/card0 rw (root:video 0660 by 50-udev-default.rules); ", said)
        said = self.services(PHONE, "FAIL", files=edited("phone-displayd.service", "SupplementaryGroups=video\n", ""))
        self.assertEqual(said, "phone-displayd cannot open /dev/dri/card0 for reading and writing (the panel's modes): "
                               'the image\'s udev rules make it root:video 0660 (GROUP="video" at /usr/lib/udev/rules.d/'
                               "50-udev-default.rules:8); phone-displayd runs as phone-displayd in phone-displayd "
                               "(/usr/lib/systemd/system/phone-displayd.service) and needs it in group video with mode "
                               "0660 (a udev rule's GROUP= and MODE=) and video among its groups")
        for case, files, why in (
                ("not its minor", edited("phone-displayd.service", "DeviceAllow=/dev/char/226:0 rw\n", ""),
                 "DeviceAllow=/dev/char/226:7 rw shut /dev/dri/card0 out"),
                ("its own /dev", {f"{MASKS}/phone-displayd.service.d/50-local.conf": "[Service]\nPrivateDevices=yes\n"},
                 "PrivateDevices=yes: its own /dev has no /dev/dri/card0")):
            with self.subTest(case=case):
                self.assertIn(why, self.services(PHONE, "FAIL", files=files))

    def test_nfcd_opens_the_nfc_controller(self):
        nci = 'KERNEL=="nxp-nci", GROUP="phone-nfcd", MODE="0660"\n'
        said = self.services(AB, "FAIL", files=edited("60-phone-nfcd.rules", nci, ""))
        self.assertEqual(said, "phone-nfcd cannot open /dev/nxp-nci for reading and writing (the NFC controller (raw "
                               "NCI)): the image's udev rules make it root:root 0600 (no rule sets its group or mode); "
                               "phone-nfcd runs as phone-nfcd in phone-nfcd, phone-telephonyd (/usr/lib/systemd/system/"
                               "phone-nfcd.service) and needs it in group phone-nfcd with mode 0660 (a udev rule's "
                               "GROUP= and MODE=)")
        # The NFC of the SIM (QEMU's) or the kernel's netlink (the 6T's): no
        # node.
        said = self.services(AB, "ok", files={"usr/share/phone/sku.json": '{"nfc": "sim"}'})
        self.assertIn("; phone-nfcd: the NFC controller (raw NCI): sku.json's nfc names no node (sim); ", said)

    def test_nfcd_opens_the_ese(self):
        ese = 'KERNEL=="p73", GROUP="phone-nfcd", MODE="0660"\n'
        said = self.services(AB, "FAIL", files=edited("60-phone-nfcd.rules", ese, ""))
        self.assertTrue(said.startswith("phone-nfcd cannot open /dev/p73 for reading and writing (the eSE's SPI): the "
                                        "image's udev rules make it root:root 0600 (no rule sets its group or mode); "),
                        said)
        said = self.services(AB, "ok", files=edited("60-phone-nfcd.rules", ese, ese.replace("0660", "0600") +
                                                    'KERNEL=="p73", MODE="0660"\n'))
        self.assertIn("phone-nfcd: /dev/p73 rw (root:phone-nfcd 0660 by 60-phone-nfcd.rules)", said)

    # The kernel's NFC subsystem (nfc = "netlink", the 6T) phone-nfcd
    # reaches through phone-nfcnetlink's socket: phone-fw's unit, which
    # phone-sku enables on such a board alone.
    def test_nfcd_reaches_the_nfc_helpers_socket(self):
        held = "; phone-nfcd: /run/phone/nfcnetlink.sock (phone-nfcnetlink.socket: root:phone-nfcd 0660); "
        self.assertIn(held, self.services(PHONE, "ok"))
        why = ("phone-nfcd cannot connect to /run/phone/nfcnetlink.sock (phone-nfcnetlink: the kernel's NFC subsystem's "
               "commands, which an instance of phone-nfcnetlink@ sends for each connection): ")
        socket = f"/{UNITS}/phone-nfcnetlink.socket"
        runs = ("; phone-nfcd runs as phone-nfcd in {} (/usr/lib/systemd/system/phone-nfcd.service{}) and needs "
                "SocketGroup=phone-nfcd and SocketMode=0660{}")
        drop_in = f"{MASKS}/phone-nfcd.service.d/50-local.conf"
        for case, build, says in (
                ("no group", {"files": edited("phone-nfcnetlink.socket", "SocketGroup=phone-nfcd\n", "")},
                 f"{socket} says SocketMode=0660 and no SocketUser= or SocketGroup= (root:root 0660)" +
                 runs.format("phone-nfcd, phone-telephonyd", "", "")),
                ("its mode", {"files": {f"{MASKS}/phone-nfcnetlink.socket.d/50-local.conf": "[Socket]\nSocketMode=0600\n"}},
                 f"{socket} with /{MASKS}/phone-nfcnetlink.socket.d/50-local.conf says SocketGroup=phone-nfcd, "
                 "SocketMode=0600 and no SocketUser= (root:phone-nfcd 0600)" +
                 runs.format("phone-nfcd, phone-telephonyd", "", "")),
                ("another group", {"files": {drop_in: "[Service]\nGroup=phone-smsd\n"}},
                 f"{socket} says SocketGroup=phone-nfcd, SocketMode=0660 and no SocketUser= (root:phone-nfcd 0660)" +
                 runs.format("phone-smsd, phone-telephonyd", f" with /{drop_in}", " with phone-nfcd among its groups")),
                ("not enabled", {"links": {NFCNETLINK_WANTS: None}},
                 "nothing in the image enables phone-nfcnetlink.socket (no link to it in a .wants directory), and "
                 "sku.json's nfc is netlink"),
                ("no socket", {"files": {f"{UNITS}/phone-nfcnetlink.socket": None}},
                 "no socket unit of the image listens on it, and sku.json's nfc is netlink"),
                ("masked", {"links": {f"{MASKS}/phone-nfcnetlink.socket": "/dev/null"}},
                 "no socket unit of the image listens on it, and sku.json's nfc is netlink"),
                ("a condition", {"files": {f"{MASKS}/phone-nfcnetlink.socket.d/50-local.conf":
                                           "[Unit]\nConditionPathExists=/usr/lib/phone/bin/phone-nfcnetlink\n"}},
                 "phone-nfcnetlink.socket listens only where the image has /usr/lib/phone/bin/phone-nfcnetlink "
                 "(ConditionPathExists=), and sku.json's nfc is netlink")):
            with self.subTest(case=case):
                self.assertEqual(self.services(PHONE, "FAIL", **build), why + says)
        for case, build in (
                ("a controller the subsystem numbers", {"files": {"usr/share/phone/sku.json": '{"nfc": "netlink:nfc1"}'}}),
                ("enabled in /etc", {"links": {NFCNETLINK_WANTS: None, f"{MASKS}/sockets.target.wants/"
                                               "phone-nfcnetlink.socket": f"/{UNITS}/phone-nfcnetlink.socket"}})):
            with self.subTest(case=case):
                self.assertIn(held, self.services(PHONE, "ok", **build))
        # Where phone-nfcd opens a raw NCI node (the QCM6490's), simulates
        # one (QEMU's) or has none: phone-fw's socket, not enabled, is not
        # for the image.
        self.assertIn("; phone-nfcd: /run/phone/nfcnetlink.sock: sku.json's nfc is not netlink (nci:/dev/nxp-nci); ",
                      self.services(AB, "ok"))
        for nfc, said in (('{"nfc": "sim"}', "sim"), ("{}", "none")):
            with self.subTest(nfc=nfc):
                self.assertIn(f"; phone-nfcd: /run/phone/nfcnetlink.sock: sku.json's nfc is not netlink ({said})",
                              self.services(PHONE, "ok", files={"usr/share/phone/sku.json": nfc},
                                            links={NFCNETLINK_WANTS: None}))

    def test_audiod_reaches_the_decoders_socket(self):
        said = self.services(PHONE, "ok")
        self.assertIn("; phone-audiod: /run/phone/decoders.sock (phone-decoders.socket: root:phone-decoders 0660); ",
                      said)
        said = self.services(PHONE, "FAIL", files=edited("phone-audiod.service", "SupplementaryGroups=phone-decoders\n",
                                                         ""))
        self.assertEqual(said, "phone-audiod cannot connect to /run/phone/decoders.sock (the decoders' instances: the "
                               "hi-fi path's ffmpeg): /usr/lib/systemd/system/phone-decoders.socket says "
                               "SocketGroup=phone-decoders, SocketMode=0660 and no SocketUser= (root:phone-decoders "
                               "0660); phone-audiod runs as phone-audiod in phone-audiod, audio, phone-telephonyd "
                               "(/usr/lib/systemd/system/phone-audiod.service) and needs SocketGroup=phone-decoders and "
                               "SocketMode=0660 with phone-decoders among its groups")

    def test_mediad_reaches_the_decoders_socket(self):
        said = self.services(PHONE, "ok")
        self.assertIn("; phone-mediad: /run/phone/decoders.sock (phone-decoders.socket: root:phone-decoders 0660); ",
                      said)
        said = self.services(PHONE, "FAIL", files=edited("phone-mediad.service", "SupplementaryGroups=phone-decoders\n",
                                                         ""))
        self.assertEqual(said, "phone-mediad cannot connect to /run/phone/decoders.sock (the decoders' instances: "
                               "ffprobe and ffmpeg): /usr/lib/systemd/system/phone-decoders.socket says "
                               "SocketGroup=phone-decoders, SocketMode=0660 and no SocketUser= (root:phone-decoders "
                               "0660); phone-mediad runs as phone-mediad in phone-mediad, video (/usr/lib/systemd/system/"
                               "phone-mediad.service) and needs SocketGroup=phone-decoders and SocketMode=0660 with "
                               "phone-decoders among its groups")

    def test_mediad_reaches_the_camera_helpers_socket(self):
        said = self.services(PHONE, "ok")
        self.assertIn("; phone-mediad: /run/phone/camerad.sock (phone-camerad.socket: root:phone-mediad 0660); ", said)
        why = ("phone-mediad cannot connect to /run/phone/camerad.sock (the camera's helper, where the image has one: an "
               "instance of phone-camerad@ runs it as root for each connection): /usr/lib/systemd/system/"
               "phone-camerad.socket{} says {}; phone-mediad runs as phone-mediad in {} (/usr/lib/systemd/system/"
               "phone-mediad.service{}) and needs SocketGroup=phone-mediad and SocketMode=0660{}")
        socket_drop_in = f"{MASKS}/phone-camerad.socket.d/50-local.conf"
        drop_in = f"{MASKS}/phone-mediad.service.d/50-local.conf"
        for case, files, says in (
                ("no group", edited("phone-camerad.socket", "SocketGroup=phone-mediad\n", ""),
                 ("", "SocketMode=0660 and no SocketUser= or SocketGroup= (root:root 0660)",
                  "phone-mediad, video, phone-decoders", "", "")),
                ("its mode", {socket_drop_in: "[Socket]\nSocketMode=0600\n"},
                 (f" with /{socket_drop_in}",
                  "SocketGroup=phone-mediad, SocketMode=0600 and no SocketUser= (root:phone-mediad 0600)",
                  "phone-mediad, video, phone-decoders", "", "")),
                ("another group", {drop_in: "[Service]\nGroup=phone-smsd\n"},
                 ("", "SocketGroup=phone-mediad, SocketMode=0660 and no SocketUser= (root:phone-mediad 0660)",
                  "phone-smsd, video, phone-decoders", f" with /{drop_in}", " with phone-mediad among its groups"))):
            with self.subTest(case=case):
                self.assertEqual(self.services(PHONE, "FAIL", files=files), why.format(*says))
        # An image without the helper (QEMU's, the QCM6490's): the socket
        # does not listen (ConditionPathExists=), mediad opens the V4L2
        # cameras itself.
        held = "; phone-mediad: /run/phone/camerad.sock (phone-camerad.socket: root:phone-mediad 0660); "
        said = self.services(PHONE, "ok", files={CAMERAD: None})
        self.assertNotIn(held, said)
        self.assertIn("; phone-mediad: /run/phone/camerad.sock: phone-camerad.socket listens only where the image has "
                      "/usr/lib/phone/bin/phone-camerad (ConditionPathExists=): a board without it; ", said)
        said = self.services(PHONE, "ok", files=edited("phone-camerad.socket", "ConditionPathExists=",
                                                       "ConditionPathExists=!"))
        self.assertIn("; phone-mediad: /run/phone/camerad.sock: phone-camerad.socket listens only where the image lacks "
                      "/usr/lib/phone/bin/phone-camerad (ConditionPathExists=!): a board with it; ", said)
        # Its condition dropped by a drop-in, as the service paths test does
        # on QEMU (servicepaths-test.sh): it listens. One on what a running
        # system makes is not known here.
        for case, ident, conf in (("dropped", AB, "[Unit]\nConditionPathExists=\n"),
                                  ("at run time", PHONE, "[Unit]\nConditionPathExists=/run/phone/camera\n")):
            with self.subTest(case=case):
                self.assertIn(held, self.services(ident, "ok", files={socket_drop_in: conf}))

    def test_mediad_opens_the_cameras(self):
        said = self.services(PHONE, "ok")
        self.assertIn("; phone-mediad: /dev/video0 rw (root:video 0660 by 50-udev-default.rules); ", said)
        runs = ("phone-mediad runs as phone-mediad in {} (/usr/lib/systemd/system/phone-mediad.service) and needs it in "
                "group video with mode 0660 (a udev rule's GROUP= and MODE=)")
        for case, build, why in (
                ("not in video", {"files": edited("phone-mediad.service", "SupplementaryGroups=video\n", "")},
                 'the image\'s udev rules make it root:video 0660 (GROUP="video" at /usr/lib/udev/rules.d/'
                 "50-udev-default.rules:6); " + runs.format("phone-mediad, phone-decoders") +
                 " and video among its groups"),
                ("no rule", {"links": {"etc/udev/rules.d/50-udev-default.rules": "/dev/null"}},
                 "the image's udev rules make it root:root 0600 (no rule sets its group or mode); " +
                 runs.format("phone-mediad, video, phone-decoders")),
                ("its device policy", {"files": edited("phone-mediad.service", "DeviceAllow=char-81 rw\n", "")},
                 "/usr/lib/systemd/system/phone-mediad.service: DevicePolicy=closed, DeviceAllow=/dev/udmabuf rw shut "
                 "/dev/video0 out")):
            with self.subTest(case=case):
                said = self.services(PHONE, "FAIL", **build)
                self.assertIn("phone-mediad cannot open /dev/video0 for reading and writing (the V4L2 cameras it opens "
                              f"itself: the emulator's vivid, a board's without the helper): {why}", said)
        # Every board's: QEMU's vivid, and where the helper finds none.
        self.assertIn("; phone-mediad: /dev/video0 rw (root:video 0660 by 50-udev-default.rules); ",
                      self.services(AB, "ok"))
        # The major by the name /proc/devices gives it.
        self.services(PHONE, "ok", files=edited("phone-mediad.service", "DeviceAllow=char-81 rw",
                                                "DeviceAllow=char-video4linux rw"))

    def test_mediad_opens_udmabuf(self):
        said = self.services(PHONE, "ok")
        self.assertIn("; phone-mediad: /dev/udmabuf rw (root:video 0660 by 60-phone-mediad.rules); ", said)
        said = self.services(PHONE, "FAIL", files={f"{UDEV}/60-phone-mediad.rules": None})
        self.assertEqual(said, "phone-mediad cannot open /dev/udmabuf for reading and writing (udmabuf: its video frames "
                               'as dmabufs): the image\'s udev rules make it root:kvm 0660 (GROUP="kvm" at /usr/lib/udev/'
                               "rules.d/50-udev-default.rules:15); phone-mediad runs as phone-mediad in phone-mediad, "
                               "video, phone-decoders (/usr/lib/systemd/system/phone-mediad.service) and needs it in "
                               "group video with mode 0660 (a udev rule's GROUP= and MODE=)")
        said = self.services(PHONE, "FAIL", files=edited("phone-mediad.service", "DeviceAllow=/dev/udmabuf rw\n", ""))
        self.assertTrue(said.endswith("phone-mediad.service: DevicePolicy=closed, DeviceAllow=char-81 rw shut "
                                      "/dev/udmabuf out"), said)
        # misc's major, which /proc/devices names: every misc node.
        self.services(PHONE, "ok", files=edited("phone-mediad.service", "DeviceAllow=/dev/udmabuf rw",
                                                "DeviceAllow=char-misc rw"))

    def test_no_pass_of_the_module_check_is_refused(self):
        for qa in ("NOTE: phone-modsig-check: FAIL\n", "NOTE: Executing phone_modsig_check ...\n"):
            with self.subTest(qa=qa):
                self.refused(PHONE, "modules", r'no "phone-modsig-check: PASS" in '
                             r"build/tmp/work/oneplus_fajita-poky-linux/phone-image/1\.0/temp/log\.do_image_qa$", qa=qa)
        os.remove(os.path.join(self.work, "build/tmp/work/oneplus_fajita-poky-linux/phone-image/1.0/temp/log.do_image_qa"))
        rc, out = self.check(PHONE)
        self.assertEqual(rc, 1, out)
        self.assertRegex(out, r"(?m)^  FAIL  modules: no do_image_qa log of phone-image ")

    def test_a_kernel_without_lockdown_is_refused(self):
        out = self.refused(PHONE, "lockdown", r"no CONFIG_LOCK_DOWN_KERNEL_FORCE_INTEGRITY=y in "
                           r"build/tmp/work-shared/oneplus-fajita/kernel-build-artifacts/\.config: "
                           r"nothing refuses an unsigned module$",
                           config=CONFIG.replace("CONFIG_LOCK_DOWN_KERNEL_FORCE_INTEGRITY=y",
                                                 "# CONFIG_LOCK_DOWN_KERNEL_FORCE_INTEGRITY is not set"),
                           manifest=MANIFEST + "dropbear armv8a 2025.88\n")
        # Every problem at once.
        self.assertRegex(out, r"(?m)^  FAIL  packages: ")
        self.assertRegex(out, rf"(?m)^productcheck: {PHONE} fails 2 of 9 checks{ENG}$")

    def test_a_package_short_of_a_flashed_image_is_refused(self):
        image = self.build(AB)
        self.assertEqual(self.check(AB, "--package")[0], 0)
        firmware = os.path.join(sku.OUT, AB, "firmware")
        os.remove(os.path.join(firmware, "vbmeta.img"))
        rc, out = self.check(AB)
        self.assertEqual(rc, 1, out)
        self.assertRegex(out, r"(?m)^  FAIL  firmware: \S+ lacks vbmeta\.img$")
        self.assertRegex(out, rf"(?m)^productcheck: {AB} fails 1 of 10 checks{ENG}$")
        # Another build's image under a name the factory package flashes.
        self.assertEqual(self.check(AB, "--package")[0], 0)
        os.remove(os.path.join(firmware, "super.img"))
        write(os.path.join(firmware, "super.img"), "super.sparse of another build\n")
        rc, out = self.check(AB)
        self.assertEqual(rc, 1, out)
        self.assertIn(f"super.img is not {os.path.relpath(image, self.work)}.super.sparse", out)

    def test_an_abl_with_another_key_is_refused(self):
        self.refused(AB, "abl", r"abl-check: LinuxLoader\.efi: the AVB public key is not built in$", "--package",
                     efi="MZ...another build's AVB key...kario.factory=1")
        os.remove(os.path.join(self.bsp, "scripts", "abl_check.py"))
        rc, out = self.check(AB)
        self.assertEqual(rc, 1, out)
        self.assertRegex(out, r"(?m)^  FAIL  abl: no scripts/abl_check\.py in kario-bsp \(--bsp\): ")

    def release(self, ident, ring="product/ca.cert.pem", modules="product/kernel-modules.pem", avb="product",
                conf=RAUC_CONF, marks=("store", "push"), files=None, links=None, **build):
        """A release as make product VERSION=0.6.0 leaves it (keys()'s
        files: ring, RAUC's keyring on the T9; modules, the module signing
        certificate; avb, the directory of the T9's vbmeta images' keys;
        None leaving one out), conf its RAUC system.conf on the T9, the
        stand-ins enabled with marks of the product layer (PHONE_SERVICES),
        ota-keys.sh's record in the build's key directory; files and links
        change the image's."""
        k = keys()
        image = {**{f"{UNITS}/{u}": read(FW_FILES, u) for u in STAND_INS}, **{f"{MARKS}/{m}": "" for m in marks}}
        if ident == AB:
            image.update({"usr/lib/os-release": OS_RELEASE, f"{RAUC_DIR}/system.conf": conf,
                          f"{RAUC_DIR}/ca.cert.pem": ring and read(k, ring)})
        image.update(files or {})
        img = self.build(ident, files=image,
                         links={**{f"{WANTS}/{u}": f"/{UNITS}/{u}" for u in STAND_INS}, **(links or {})}, **build)
        machine = productcheck.board_of(ident)["machine"]
        certs = os.path.join(self.work, "build", "tmp", "work-shared", machine, "kernel-build-artifacts", "certs")
        shutil.rmtree(certs, ignore_errors=True)
        if modules:
            os.makedirs(certs)
            with open(os.path.join(certs, "signing_key.x509"), "wb") as f:
                f.write(pem(os.path.join(k, modules), "CERTIFICATE"))
        if ident == AB and avb:
            for suffix, pub in (("vbmeta", "avb.pub.pem"), ("vbmeta_system", "avb-system.pub.pem")):
                with open(f"{img}.{suffix}", "wb") as f:
                    f.write(vbmeta(os.path.join(k, avb, pub)))
        shutil.copy(os.path.join(k, "dev", "development-keys.txt"), os.path.dirname(self.key))
        return img

    def release_check(self, ident, *args):
        return self.check(ident, *(("--package", "--version", "0.6.0") if ident == AB else ()), "--release", *args)

    def release_refused(self, ident, name, why, *args, **release):
        self.release(ident, **release)
        rc, out = self.release_check(ident, *args)
        self.assertEqual(rc, 1, out)
        self.assertRegex(out, rf"(?m)^  FAIL  {name}: {re.escape(why)}$")
        return out

    # make product's check of a release: the product's keys, none
    # yocto/ota-keys.sh made, a rollback floor, the stand-ins standing down
    # for the product's servers, no example app's server; a line each.
    def test_a_release_passes(self):
        k = keys()
        self.release(AB)
        rc, out = self.release_check(AB)
        self.assertEqual(rc, 0, out)
        img = EXT4.removesuffix(".ext4")
        for name, said in (
                ("keys", f"RAUC's keyring /usr/lib/rauc/ca.cert.pem (O=Example, CN=Product update CA, SHA-256 "
                         f"{fingerprint(os.path.join(k, 'product', 'ca.cert.pem'))[:16]}); "
                         f"the module signing certificate {MODSIG} (O=Example, CN=Product kernel modules, SHA-256 "
                         f"{fingerprint(os.path.join(k, 'product', 'kernel-modules.pem'))[:16]}); "
                         f"the AVB key of {img}.vbmeta (RSA-2048, SHA-256 "
                         f"{fingerprint(os.path.join(k, 'product', 'avb.pub.pem'))[:16]}); "
                         f"the AVB key of {img}.vbmeta_system (RSA-2048, SHA-256 "
                         f"{fingerprint(os.path.join(k, 'product', 'avb-system.pub.pem'))[:16]}): "
                         'none a development one ("(development)" in its subject, or among the 7 keys '
                         "yocto/ota-keys.sh recorded)"),
                ("rollback", f"min-bundle-version=0.6.0 in {EXT4}: /usr/lib/rauc/system.conf: no older bundle installs"),
                ("cloud", "phone-storesrv.service stands down (/usr/share/phone/services/store); "
                          f"phone-pushgw.service stands down (/usr/share/phone/services/push) ({EXT4})"),
                ("examples", f"no example app's server (phone-chatsrv) in {EXT4}")):
            self.assertRegex(out, rf"(?m)^  ok    {name}: {re.escape(said)}$")
        self.assertRegex(out, rf"(?m)^productcheck: {AB} passes 14 checks$")
        # The 6T: no RAUC, nor vbmeta of the build's (OnePlus's ABL).
        self.release(PHONE)
        rc, out = self.release_check(PHONE)
        self.assertEqual(rc, 0, out)
        self.assertRegex(out, r"(?m)^  ok    keys: no RAUC in the image; the module signing certificate "
                              r"build/tmp/work-shared/oneplus-fajita/kernel-build-artifacts/certs/signing_key\.x509 "
                              r"\(O=Example, CN=Product kernel modules, SHA-256 [0-9a-f]{16}\); no vbmeta deployed: ")
        self.assertRegex(out, r"(?m)^  -     rollback: no RAUC in \S+ \(/etc/rauc/system\.conf, "
                              r"/usr/lib/rauc/system\.conf\): no update bundle installs$")
        self.assertRegex(out, rf"(?m)^productcheck: {PHONE} passes 12 checks \(2 not for this board\)$")

    def test_development_keys_are_refused(self):
        img = EXT4.removesuffix(".ext4")
        for release, why in (
                ({"ring": "dev/ca.cert.pem"},
                 "RAUC's keyring /usr/lib/rauc/ca.cert.pem is a development one "
                 "(O=Kario, CN=Kario update CA (development))"),
                ({"modules": "dev/kernel-modules.pem"},
                 f"the module signing certificate {MODSIG} is a development one "
                 "(O=Kario, CN=Kario kernel modules (development))"),
                # Known by ota-keys.sh's record alone: a key has no subject.
                ({"avb": "dev"},
                 f"the AVB key of {img}.vbmeta is a development one: ota-keys/avb.pub.pem, which yocto/ota-keys.sh "
                 f"made; the AVB key of {img}.vbmeta_system is a development one: ota-keys/avb-system.pub.pem, "
                 "which yocto/ota-keys.sh made"),
                ({"ring": "dev/untrusted.cert.pem"},
                 "RAUC's keyring /usr/lib/rauc/ca.cert.pem is a development one: ota-keys/untrusted.cert.pem, "
                 "which yocto/ota-keys.sh made"),
                ({"modules": None},
                 f"no {MODSIG}, the kernel's module signing certificate (kernel.bbclass leaves it beside the "
                 "kernel's .config)"),
                ({"avb": None}, f"the AVB key of {img}.vbmeta: not a vbmeta image; "
                                f"the AVB key of {img}.vbmeta_system: not a vbmeta image"),
                ({"ring": None}, "no /usr/lib/rauc/ca.cert.pem, RAUC's keyring (/usr/lib/rauc/system.conf)")):
            with self.subTest(release=release):
                self.release_refused(AB, "keys", why, **release)
        # One of a keyring's certificates is enough.
        k = keys()
        ring = read(k, "product", "ca.cert.pem") + read(k, "dev", "ca.cert.pem")
        out = self.release_refused(AB, "keys", "RAUC's keyring /usr/lib/rauc/ca.cert.pem is a development one "
                                               "(O=Kario, CN=Kario update CA (development))",
                                   files={f"{RAUC_DIR}/ca.cert.pem": ring})
        self.assertRegex(out, rf"(?m)^productcheck: {AB} fails 1 of 14 checks$")
        self.release_refused(PHONE, "keys", "the module signing certificate build/tmp/work-shared/oneplus-fajita/"
                                            "kernel-build-artifacts/certs/signing_key.x509 is a development one "
                                            "(O=Kario, CN=Kario kernel modules (development))",
                             modules="dev/kernel-modules.pem")

    # make product VERSION= sets the floor (rauc-conf): an image without
    # it was built without, and is refused rather than given one here.
    def test_an_image_without_a_rollback_floor_is_refused(self):
        self.release_refused(AB, "rollback", f"no min-bundle-version in {EXT4}: /usr/lib/rauc/system.conf: any older "
                                             "bundle installs (make product VERSION= sets it)",
                             conf=RAUC_CONF.replace("min-bundle-version=0.6.0\n", ""))
        self.release_refused(AB, "rollback", f"min-bundle-version=0.5.0 in {EXT4}: /usr/lib/rauc/system.conf, "
                                             "not 0.6.0 (--version)",
                             conf=RAUC_CONF.replace("min-bundle-version=0.6.0", "min-bundle-version=0.5.0"))

    def test_the_stand_ins_without_the_products_servers_are_refused(self):
        store, push = (f"{u} starts at boot: no /usr/share/phone/services/{m} (PHONE_SERVICES naming the product's "
                       "server)" for u, m in zip(STAND_INS, ("store", "push")))
        for marks, why in (((), f"{store}; {push}"), (("store",), push), (("push",), store)):
            with self.subTest(marks=marks):
                self.release_refused(AB, "cloud", f"{EXT4}: {why}", marks=marks)
        unit = read(FW_FILES, STAND_INS[0]).replace("ConditionPathExists=!/usr/share/phone/services/store\n", "")
        self.release_refused(AB, "cloud", f"{EXT4}: phone-storesrv.service starts at boot whatever the product layer "
                                          "names (no ConditionPathExists=!/usr/share/phone/services/store)",
                             files={f"{UNITS}/{STAND_INS[0]}": unit})
        # Not enabled, but a unit of the image wants it.
        shell = "[Unit]\nWants=phone-storesrv.service\n[Service]\nExecStart=/usr/bin/phone-shell --gui auto\n"
        self.release_refused(AB, "cloud", f"{EXT4}: {store}", marks=("push",),
                             files={f"{UNITS}/phone-display.service": shell},
                             links={f"{WANTS}/{STAND_INS[0]}": None})
        # Masked, or not in the image: nothing to stand down.
        self.release(AB, marks=(), files={f"{UNITS}/{STAND_INS[1]}": None}, links={
            f"{WANTS}/{STAND_INS[1]}": None, f"{MASKS}/{STAND_INS[0]}": "/dev/null"})
        rc, out = self.release_check(AB)
        self.assertEqual(rc, 0, out)
        self.assertRegex(out, rf"(?m)^  ok    cloud: phone-storesrv\.service masked; phone-pushgw\.service not in "
                              rf"the image \({re.escape(EXT4)}\)$")

    # Feiqian's recipe has phone-paysrv run none of its stand-ins by a
    # drop-in it installs in a product's build alone: a release with
    # Feiqian holds it, on the QCM6490 products and the 6T alike.
    def test_feiqian_without_its_products_drop_in_is_refused(self):
        feiqian = {"manifest": MANIFEST + "feiqian armv8a 0.1\n",
                   "files": {f"{UNITS}/{PAYSRV}": PAYSRV_UNIT}, "links": {f"{WANTS}/{PAYSRV}": f"/{UNITS}/{PAYSRV}"}}
        why = ("feiqian without /usr/lib/systemd/system/phone-paysrv.service.d/no-stand-ins.conf: phone-paysrv runs "
               "its stand-ins (Feiqian's recipe installs it in a product's build)")
        out = self.release_refused(AB, "cloud", f"{EXT4}: {why}", **feiqian)
        self.assertRegex(out, rf"(?m)^productcheck: {AB} fails 1 of 14 checks$")
        self.release_refused(PHONE, "cloud", f"{EXT4.replace('kario-qcm6490', 'oneplus-fajita')}: {why}", **feiqian)
        # Every problem at once.
        self.release_refused(AB, "cloud", f"{EXT4}: phone-storesrv.service starts at boot: no "
                                          "/usr/share/phone/services/store (PHONE_SERVICES naming the product's "
                                          f"server); {why}", marks=("push",), **feiqian)
        stands_down = ("phone-storesrv.service stands down (/usr/share/phone/services/store); "
                       "phone-pushgw.service stands down (/usr/share/phone/services/push)")
        dropped = {**feiqian, "files": {**feiqian["files"], PAYSRV_NO_STAND_INS:
                                        '[Service]\nEnvironment="PHONE_PAYSRV_STAND_INS=--ecny=false --tsms=false"\n'}}
        self.release(AB, **dropped)
        rc, out = self.release_check(AB)
        self.assertEqual(rc, 0, out)
        self.assertRegex(out, rf"(?m)^  ok    cloud: {re.escape(stands_down)}; phone-paysrv runs none of its "
                              rf"stand-ins \(/usr/lib/systemd/system/phone-paysrv\.service\.d/no-stand-ins\.conf\) "
                              rf"\({re.escape(EXT4)}\)$")
        # An engineering build is not checked as a release.
        self.release(AB, **feiqian)
        rc, out = self.check(AB, "--package")
        self.assertEqual(rc, 0, out)
        # An image without Feiqian is as before.
        self.release(AB)
        rc, out = self.release_check(AB)
        self.assertEqual(rc, 0, out)
        self.assertRegex(out, rf"(?m)^  ok    cloud: {re.escape(stands_down)} \({re.escape(EXT4)}\)$")

    def test_an_example_server_is_refused(self):
        chat = {f"{UNITS}/{CHAT}": read(FW_FILES, CHAT)}
        why = f"{EXT4}: {CHAT} starts at boot (phone-chatsrv): an example app's server, which development images alone take"
        self.release_refused(AB, "examples", why, files=chat, links={f"{WANTS}/{CHAT}": f"/{UNITS}/{CHAT}"})
        # A development image's: phone-fw-chatsrv's drop-in has the Shell want it.
        shell = {f"{UNITS}/phone-display.service": "[Service]\nExecStart=/usr/bin/phone-shell --gui auto\n",
                 f"{UNITS}/phone-display.service.d/phone-chatsrv.conf":
                     read(FW_FILES, "phone-display.service.d", "phone-chatsrv.conf")}
        self.release_refused(AB, "examples", why, files={**chat, **shell})
        self.release(AB, files=chat)
        rc, out = self.release_check(AB)
        self.assertEqual(rc, 0, out)
        self.assertRegex(out, rf"(?m)^  ok    examples: {re.escape(f'{CHAT} in {EXT4}, not started')}$")

    # Without --release (make product PRODUCT_DEV=1): an engineering build,
    # none of the release's checks, and its last line says so.
    def test_without_release_the_build_is_an_engineering_one(self):
        self.release(AB, ring="dev/ca.cert.pem", conf=RAUC_CONF.replace("min-bundle-version=0.6.0\n", ""), marks=(),
                     files={f"{UNITS}/{CHAT}": read(FW_FILES, CHAT)}, links={f"{WANTS}/{CHAT}": f"/{UNITS}/{CHAT}"})
        rc, out = self.check(AB, "--package")
        self.assertEqual(rc, 0, out)
        self.assertNotRegex(out, r"(?m)^  \S+ +(keys|rollback|cloud|examples): ")
        self.assertRegex(out, rf"(?m)^productcheck: {AB} passes 10 checks{ENG}$")
        rc, out = self.release_check(AB)
        self.assertEqual(rc, 1, out)
        for name in ("keys", "rollback", "cloud", "examples"):
            self.assertRegex(out, rf"(?m)^  FAIL  {name}: ")
        self.assertRegex(out, rf"(?m)^productcheck: {AB} fails 4 of 14 checks$")


class BusOpeningsTest(unittest.TestCase):
    """What the system bus's policies let others than root do, on the
    policies alone."""
    PASSWD = [line.split(":") for line in (DEV_PASSWD + "phone-audiod:x:9804:9804::/:/bin/false\n").splitlines()]
    GROUPS = [["audio", "x", "29", "phone-audiod"], ["netdev", "x", "28", ""], ["dev", "x", "2000", ""]]
    WHERE = " (/etc/dbus-1/system.d/x.conf)"

    def openings(self, policy):
        return productcheck.bus_openings({"/etc/dbus-1/system.d/x.conf": f"<busconfig>{policy}</busconfig>"},
                                         self.PASSWD, self.GROUPS)

    def test_what_anyone_or_the_developer_account_may_do_is_refused(self):
        example = '<allow send_destination="org.example"/>'
        for policy, problems in (
                (f'<policy context="default">{example}</policy>', ["anyone may call org.example"]),
                (f'<policy context="mandatory">{example}</policy>', ["anyone may call org.example"]),
                (f'<policy at_console="true">{example}</policy>', ["anyone may call org.example"]),
                (f'<policy user="*">{example}</policy>', ["anyone may call org.example"]),
                ('<policy group="*"><allow send_destination_prefix="org.example"/></policy>',
                 ["anyone may call org.example.*"]),
                ('<policy context="default"><allow send_type="method_call"/></policy>', ["anyone may call *"]),
                ('<policy context="default"><allow send_destination="org.example" send_interface="org.example.Admin"/>'
                 '</policy>', ["anyone may call org.example"]),
                ('<policy context="default"><allow own="org.example"/></policy>', ["anyone may own org.example"]),
                ('<policy context="default"><allow own_prefix="org.example"/></policy>', ["anyone may own org.example.*"]),
                # In a policy the last rule counts, and a deny closes the
                # service only when it names the whole of it.
                (f'<policy context="default">{example}<deny send_destination="org.example"/></policy>', []),
                (f'<policy context="default"><deny send_destination="org.example"/>{example}</policy>',
                 ["anyone may call org.example"]),
                (f'<policy context="default">{example}<deny send_destination="org.example" send_member="Reboot"/>'
                 '</policy>', ["anyone may call org.example"]),
                # Whether a service is there and what it offers.
                ('<policy context="default"><allow send_destination="org.example" '
                 'send_interface="org.freedesktop.DBus.Introspectable"/></policy>', []),
                # systemd's services look at each caller; their names are
                # still not anyone's to take.
                ('<policy context="default"><allow send_destination="org.freedesktop.login1"/></policy>', []),
                ('<policy context="default"><allow own="org.freedesktop.login1"/></policy>',
                 ["anyone may own org.freedesktop.login1"]),
                (f'<policy user="root">{example}<allow own="org.example"/></policy>', []),
                ('<policy user="0"><allow own="org.example"/></policy>', []),
                # The developer account gets nothing of its own.
                ('<policy user="dev"><allow send_destination="org.freedesktop.login1"/></policy>',
                 ["dev may call org.freedesktop.login1"]),
                (f'<policy group="dev">{example}</policy>', ["group dev (dev) may call org.example"])):
            with self.subTest(policy=policy):
                self.assertEqual(self.openings(policy), ([p + self.WHERE for p in problems], []))

    def test_what_a_user_or_a_group_is_given_is_told(self):
        for policy, grants in (
                ('<policy user="phone-telephonyd"><allow send_destination="org.freedesktop.ModemManager1"/></policy>',
                 ["phone-telephonyd may call org.freedesktop.ModemManager1"]),
                ('<policy group="audio"><allow send_destination="org.example"/></policy>',
                 ["group audio (phone-audiod) may call org.example"]),
                # A group no one but root is in gives nothing.
                ('<policy group="netdev"><allow send_destination="net.connman.iwd"/></policy>', []),
                ('<policy group="nogroup"><allow send_destination="org.example"/></policy>', [])):
            with self.subTest(policy=policy):
                self.assertEqual(self.openings(policy), ([], [g + self.WHERE for g in grants]))

    def test_a_file_that_is_no_policy_is_refused(self):
        problems, grants = productcheck.bus_openings({"/etc/dbus-1/system.d/x.conf": "<busconfig>"}, [], [])
        self.assertEqual(grants, [])
        self.assertEqual(len(problems), 1)
        self.assertRegex(problems[0], r"^/etc/dbus-1/system\.d/x\.conf is not a policy the bus reads \(")


class FirmwareCheckTest(unittest.TestCase):
    # productcheck.py asks phone-fwcheck's verdict of a board with
    # [firmware]: those are the boards whose kas file gives their images the
    # class (no other kas file has it: yocto/fw-check-test.py's Wiring).
    def test_the_boards_with_firmware_are_those_whose_images_have_the_check(self):
        given = re.compile(r'(?m)^\s*IMAGE_CLASSES \+= "phone-fwcheck"$')
        with_firmware = []
        for ident in sorted(sku.found("boards")):
            board = sku.load("boards", ident)
            kas = sku.kas_file(board)
            with self.subTest(board=ident):
                self.assertEqual(bool(sku.firmware_labels(board)), bool(given.search(read(kas))), kas)
            if sku.firmware_labels(board):
                with_firmware.append(ident)
        self.assertLessEqual({"qcm6490-flip", "qcm6490-ref"}, set(with_firmware))
        self.assertFalse({"oneplus-fajita", "qemuarm64"} & set(with_firmware))


class MakefileTest(unittest.TestCase):
    """make product as make -n prints it: the build with the overlay after
    every other, then the checks."""

    def commands(self, target, *args, env=None):
        env = {**{k: v for k, v in os.environ.items() if k not in (
            "MAKEFLAGS", "MFLAGS", "MAKELEVEL", "MAKEOVERRIDES", "KASFILE", "KASEXTRA", "KAS_PRODUCT", "KARIO_BSP",
            "OTAKEYS", "SKU", "SKUYML", "SKUEXTRA", "SRC", "WORK", "VERSION", "VERSIONYML", "PRODUCT_DEV")}, **(env or {})}
        r = subprocess.run(["make", "-n", "--no-print-directory", "-C", sku.FW, target, "KAS=kas-container", *args],
                           capture_output=True, text=True, env=env, timeout=300)
        self.assertEqual(r.returncode, 0, r.stderr)
        return r.stdout.splitlines()

    def productcheck(self, *args, env=None):
        """make product's productcheck line, the options before --key."""
        lines = [line for line in self.commands("product", f"SKU={PHONE}", "WORK=/w", *args, env=env)
                 if "tools/productcheck.py" in line]
        self.assertEqual(len(lines), 1, lines)
        return re.search(r"tools/productcheck\.py (.*?) --key ", lines[0])[1]

    # Checked as a release, but with PRODUCT_DEV=1 on the command line: an
    # engineering build, which productcheck's last line names. Not one in
    # the environment, which would turn the checks off for every build.
    def test_make_product_checks_a_release_but_with_product_dev(self):
        self.assertEqual(self.productcheck(), "--package --release")
        self.assertEqual(self.productcheck("PRODUCT_DEV=1"), "--package")
        for args, env in ((("PRODUCT_DEV=0",), None), (("PRODUCT_DEV=",), None), ((), {"PRODUCT_DEV": "1"})):
            with self.subTest(args=args, env=env):
                self.assertEqual(self.productcheck(*args, env=env), "--package --release")

    def test_make_product_builds_with_the_overlay_last_then_checks(self):
        chain = "yocto/kas/phone-fajita.yml:yocto/kas/webview.yml:yocto/kas/sku.yml"
        for extra, conf in (("", f"{chain}:yocto/kas/product.yml"),
                            ("yocto/kas/paint-gpu.yml", f"{chain}:yocto/kas/paint-gpu.yml:yocto/kas/product.yml")):
            with self.subTest(kasextra=extra):
                lines = self.commands("product", f"SKU={PHONE}", "WORK=/w", f"KASEXTRA={extra}")
                builds = [i for i, line in enumerate(lines) if re.search(r"\bkas-container\b.* build \S+$", line)]
                self.assertEqual(len(builds), 1, lines)
                self.assertTrue(lines[builds[0]].endswith(f" build {conf}"), lines[builds[0]])
                checks = [i for i, line in enumerate(lines) if re.search(
                    rf"python3 tools/productcheck\.py --package --release --key /w/ota-keys/avb\.pub\.pem "
                    rf"--bsp \S+/build/kario-bsp {PHONE} /w$", line)]
                self.assertEqual(len(checks), 1, lines)
                self.assertGreater(checks[0], builds[0])

    def test_development_builds_do_not_take_the_overlay(self):
        for target in ("yocto-build", "sku"):
            with self.subTest(target=target):
                lines = self.commands(target, f"SKU={PHONE}", "WORK=/w", "KASEXTRA=")
                builds = [line for line in lines if re.search(r"\bkas-container\b.* build \S+$", line)]
                self.assertEqual(len(builds), 1, lines)
                self.assertTrue(builds[0].endswith(" build yocto/kas/phone-fajita.yml:yocto/kas/webview.yml:yocto/kas/sku.yml"),
                                builds[0])
                self.assertFalse([line for line in lines if "product.yml" in line or "productcheck" in line], lines)

    def test_the_overlay_comes_last_and_leaves_out_what_development_images_add(self):
        text = read(sku.KAS_DIR, "product.yml")
        self.assertEqual(HEADER_KEY.findall(text), ["zzzz-product"])
        keys = set()
        for f in os.listdir(sku.KAS_DIR):
            if f.endswith(".yml"):
                keys |= set(HEADER_KEY.findall(read(sku.KAS_DIR, f)))
        self.assertIn("zzz-sku", keys)
        self.assertEqual(max(keys), "zzzz-product")
        for line in ('PHONE_BRINGUP = "0"', 'PHONE_BOOT_LOG = "0"', 'PHONE_ABBOOT_CMDLINE:remove = "phone.debug=hold"'):
            self.assertRegex(text, rf"(?m)^    {re.escape(line)}$")
        # The SSH server and the empty root password stay in the development
        # images; the overlay takes out all of what they add.
        removed = re.search(r'(?m)^    IMAGE_FEATURES:remove:pn-phone-image = "([^"]*)"$', text)[1].split()
        added = re.search(r'(?m)^IMAGE_FEATURES \+= "([^"]*)"$',
                          read(sku.LAYER, "recipes-core", "images", "phone-image.bb"))[1].split()
        added += re.search(r'(?m)^    EXTRA_IMAGE_FEATURES \+= "([^"]*)"$', read(sku.KAS_DIR, "phone-qemuarm64.yml"))[1].split()
        self.assertEqual(sorted(removed), sorted(added))
        self.assertEqual(sorted(added), ["allow-empty-password", "allow-root-login", "empty-root-password",
                                         "ssh-server-dropbear"])

    # A product image without its coprocessors' firmware fails to build
    # (phone-fwcheck.bbclass), even where the machine names no firmware
    # package: a plain assignment, which phone-qcm6490.yml's ?= leaves be.
    # Only the QCM6490's images have the check (yocto/fw-check-test.py's
    # Wiring), so the 6T's and QEMU's do not read it. The archiver's lines are
    # tools/sourcepkg_test.py's.
    def test_the_overlay_makes_the_firmware_check_strict_and_nothing_else(self):
        section = re.search(r"(?m)^  zzzz-product: \|\n((?:    .*\n?)+)", read(sku.KAS_DIR, "product.yml"))[1]
        self.assertEqual([line.strip() for line in section.splitlines() if line.strip()[:1] not in ("", "#")], [
            'PHONE_BRINGUP = "0"',
            'PHONE_BOOT_LOG = "0"',
            'IMAGE_FEATURES:remove:pn-phone-image = "ssh-server-dropbear allow-empty-password empty-root-password '
            'allow-root-login"',
            'PHONE_IMAGE_PACKAGES:append = " phone-devssh"',
            'SYSTEMD_AUTO_ENABLE:pn-dropbear = "disable"',
            'PHONE_ABBOOT_CMDLINE:remove = "phone.debug=hold"',
            'PHONE_FIRMWARE_STRICT = "1"',
            'BAD_RECOMMENDATIONS += "phone-fw-chatsrv phone-fw-boardprobe phone-sku-boardprobe phone-fw-cryptbench '
            'phone-fw-testca"',
            'INHERIT += "archiver phone-sources"',
            'ARCHIVER_MODE[src] = "original"',
            'ARCHIVER_MODE[recipe] = "1"',
            'COPYLEFT_LICENSE_INCLUDE = "GPL* LGPL*"',
            'COPYLEFT_LICENSE_EXCLUDE = "CLOSED *[Pp][Rr][Oo][Pp][Rr][Ii][Ee][Tt][Aa][Rr][Yy]*"',
            'COPYLEFT_RECIPE_TYPES = "target"',
            'COPYLEFT_PN_EXCLUDE = "linux-firmware"'])
        self.assertRegex(read(sku.KAS_DIR, "phone-qcm6490.yml"), r'(?m)^    PHONE_FIRMWARE_STRICT \?= "')

    # The chat sample's server, an example's, is a package of its own that
    # phone-fw only recommends and the overlay leaves out, with the Shell's
    # drop-in that wants it and hands its address to the chat sample: on a
    # user image neither is there, and nothing else names the server.
    def test_the_overlay_leaves_out_the_example_server(self):
        recipe = read(sku.LAYER, "recipes-phone", "phone-fw", "phone-fw_0.1.bb")
        self.assertRegex(recipe, r'(?m)^RRECOMMENDS:\$\{PN\} \+= "\$\{PN\}-chatsrv"$')
        files = re.search(r'(?m)^FILES:\$\{PN\}-chatsrv = "((?:[^"\\]|\\\n)*)"', recipe)[1].split()
        self.assertEqual(sorted(f for f in files if f != "\\"), sorted([
            "${bindir}/phone-chatsrv", "${systemd_system_unitdir}/phone-chatsrv.service",
            "${systemd_system_unitdir}/phone-display.service.d/phone-chatsrv.conf"]))
        self.assertRegex(recipe, r'(?m)^SYSTEMD_SERVICE:\$\{PN\}-chatsrv = "phone-chatsrv\.service"$')
        main = " ".join(re.findall(r'(?m)^SYSTEMD_SERVICE:\$\{PN\} \+?= "([^"]*)"', recipe))
        self.assertNotIn("phone-chatsrv", main)
        display = read(FW_FILES, "phone-display.service")
        self.assertNotIn("chatsrv", display)
        self.assertNotIn("PHONE_CHAT_SERVER", display)
        drop_in = read(FW_FILES, "phone-display.service.d", "phone-chatsrv.conf")
        for line in ("After=phone-chatsrv.service", "Wants=phone-chatsrv.service",
                     "Environment=PHONE_CHAT_SERVER=http://127.0.0.1:8791",
                     "Environment=PHONE_MERCHANT_SERVER=http://127.0.0.1:8791"):
            self.assertRegex(drop_in, rf"(?m)^{re.escape(line)}$")

    # The bring-up probe and the plan it reads likewise: packages of their
    # own that phone-fw and phone-sku only recommend, which the overlay
    # leaves out and the packages check refuses.
    def test_the_overlay_leaves_out_the_bring_up_probe(self):
        fw = read(sku.LAYER, "recipes-phone", "phone-fw", "phone-fw_0.1.bb")
        self.assertRegex(fw, r'(?m)^RRECOMMENDS:\$\{PN\} \+= "\$\{PN\}-boardprobe"$')
        self.assertRegex(fw, r'(?m)^FILES:\$\{PN\}-boardprobe = "\$\{bindir\}/phone-boardprobe"$')
        recipe = read(sku.LAYER, "recipes-phone", "phone-sku", "phone-sku_0.1.bb")
        self.assertRegex(recipe, r'(?m)^RRECOMMENDS:\$\{PN\} \+= "\$\{PN\}-boardprobe"$')
        self.assertRegex(recipe, r'(?m)^FILES:\$\{PN\}-boardprobe = "\$\{datadir\}/phone/boardprobe\.json"$')
        self.assertNotIn("boardprobe", re.search(r'(?m)^FILES:\$\{PN\} = "((?:[^"\\]|\\\n)*)"', recipe)[1])
        self.assertEqual(productcheck.PROBE, ("phone-fw-boardprobe", "phone-sku-boardprobe"))

    # phone-cryptbench likewise: phone-fw only recommends it, the overlay
    # leaves it out, the packages check refuses it.
    def test_the_overlay_leaves_out_the_developer_tools(self):
        fw = read(sku.LAYER, "recipes-phone", "phone-fw", "phone-fw_0.1.bb")
        self.assertRegex(fw, r'(?m)^RRECOMMENDS:\$\{PN\} \+= "\$\{PN\}-cryptbench"$')
        self.assertRegex(fw, r'(?m)^FILES:\$\{PN\}-cryptbench = "\$\{bindir\}/phone-cryptbench \S+/phone-cryptbench-inline\.service"$')
        self.assertNotRegex(fw, r'(?m)^(RDEPENDS|FILES):\$\{PN\} \+?= ".*cryptbench')
        self.assertEqual(productcheck.DEV_TOOLS, ("phone-fw-cryptbench",))
        self.assertRegex(read(sku.KAS_DIR, "product.yml"), r'(?m)^    BAD_RECOMMENDATIONS \+= ".*\bphone-fw-cryptbench\b')

    # The test CA's mark likewise: its file is phone-sandbox's
    # (sandbox.testCAMark) and in no other package of phone-fw's.
    def test_the_overlay_leaves_out_the_test_ca_mark(self):
        fw = read(sku.LAYER, "recipes-phone", "phone-fw", "phone-fw_0.1.bb")
        self.assertRegex(fw, r'(?m)^PACKAGES =\+ "\$\{PN\}-testca"$')
        self.assertRegex(fw, r'(?m)^RRECOMMENDS:\$\{PN\} \+= "\$\{PN\}-testca"$')
        self.assertRegex(fw, r'(?m)^FILES:\$\{PN\}-testca = "\$\{libdir\}/phone/sandbox-test-ca"$')
        self.assertNotRegex(fw, r'(?m)^(RDEPENDS|FILES):\$\{PN\} \+?= ".*testca')
        policy = read(sku.FW, "sandbox", "policy.go")
        self.assertRegex(policy, r'(?m)^var testCAMark = "/usr/lib/phone/sandbox-test-ca"$')
        self.assertEqual(productcheck.TEST_CA, "phone-fw-testca")
        self.assertRegex(read(sku.KAS_DIR, "product.yml"), r'(?m)^    BAD_RECOMMENDATIONS \+= ".*\bphone-fw-testca\b')

    # The test applet host is not even recommended: QEMU's kas file alone
    # installs it, and no other file of kas/ names it.
    def test_only_qemu_installs_the_test_applet_host(self):
        fw = read(sku.LAYER, "recipes-phone", "phone-fw", "phone-fw_0.1.bb")
        self.assertRegex(fw, r'(?m)^PACKAGES =\+ "\$\{PN\}-applettest"$')
        self.assertNotRegex(fw, r'(?m)^(RRECOMMENDS|RDEPENDS):\$\{PN\} \+?= ".*applettest')
        self.assertRegex(fw, r'(?m)^FILES:\$\{PN\}-applettest = "\$\{bindir\}/phone-applet-testhost ')
        self.assertEqual(productcheck.APPLET_TEST_HOST, "phone-fw-applettest")
        named = sorted(n for n in os.listdir(sku.KAS_DIR) if n.endswith(".yml") and "applettest" in read(sku.KAS_DIR, n))
        self.assertEqual(named, ["phone-qemuarm64.yml"])
        self.assertRegex(read(sku.KAS_DIR, "phone-qemuarm64.yml"),
                         r'(?m)^    PHONE_IMAGE_PACKAGES:append:qemuarm64 = " phone-fw-applettest"$')


if __name__ == "__main__":
    unittest.main()
