#!/usr/bin/env python3
"""Test files/phone-svcusers-check.py (phone-svcusers.bbclass's image check)
on root file systems made up here, without an image build.

The bus is dbus-daemon as in Kario's images. The check must refuse
q6voiced's upstream unit (DynamicUser=yes: the 6T's image 007, whose
q6voiced the bus never took) and take it with meta-phone's drop-in and
the user q6voiced's recipe adds; refuse a User= missing from passwd, a
supplementary group missing from group (taken once a drop-in's empty
assignment drops it), an enabled socket's SocketGroup= or SocketUser=
missing, a later drop-in turning DynamicUser= back on, a
DynamicUser= service started
by an enabled socket or by D-Bus; take a masked or a not enabled one, one
whose name is a static user, and any of them with dbus-broker as the bus.
It must read the units a udev rule starts with a device (SYSTEMD_WANTS:
the QTEE supplicant with /dev/tee0, which nothing enables), an instance
named after the device as its template, and a device's .wants; and the
units the layers' udev rules start, with the layers' drop-ins and users.
q6voiced's recipe and the supplicant's rule are kario-bsp's:
KARIO_BSP_LAYERS names its layers (make test gives them, tools/sku.py).

The class's second check, tools/svcaccess.py (its warning service-access,
every image's): telephonyd refused kario-bsp's uicc socket while it is
root's alone, which the warning says with the commit kario-bsp is pinned
at, and taken with the group; phone-nfcd refused phone-nfcnetlink's
socket where sku.json's nfc is netlink and nothing enables it, and taken
with phone-sku's link; tools/productcheck_test.py tests its rows.

    svcusers-test.py
"""
import importlib.util
import os
import re
import shutil
import subprocess
import sys
import tempfile
import types
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(os.path.dirname(HERE), "tools"))
import sku  # noqa: E402

CHECK = os.path.join(HERE, "meta-phone", "files", "phone-svcusers-check.py")
_spec = importlib.util.spec_from_file_location("phone_svcusers_check", CHECK)
svcusers = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(svcusers)
SVCACCESS = os.path.join(os.path.dirname(HERE), "tools", "svcaccess.py")
CLASS = os.path.join(HERE, "meta-phone", "classes-recipe", "phone-svcusers.bbclass")
try:
    Q6 = os.path.dirname(sku.layer_file("recipes-bsp", "q6voiced", "q6voiced_0.3.1.bb"))
except sku.Bad as e:
    sys.exit(f"svcusers-test: {e}")

# q6voiced 0.3.1's own unit, as its package installs it.
UPSTREAM = """[Unit]
Description=q6voice call audio routing
Requires=dbus.service
ConditionPathExists=/usr/share/q6voiced/q6voiced.conf

[Service]
Environment=HOME=/
EnvironmentFile=/usr/share/q6voiced/q6voiced.conf
ExecStart=/usr/bin/q6voiced hw:${q6voice_card},${q6voice_device}
KillMode=process
Restart=always
RestartSec=1
DynamicUser=yes
Group=audio

[Install]
WantedBy=multi-user.target
"""

DBUS_DAEMON = """[Unit]
Requires=dbus.socket

[Service]
Type=notify
ExecStart=/usr/bin/dbus-daemon --system --address=systemd: --nofork --nopidfile --systemd-activation --syslog-only
User=messagebus
"""

DBUS_BROKER = """[Service]
Type=notify
ExecStart=/usr/bin/dbus-broker-launch --scope system --audit
"""

# kario-bsp's 99-qcomtee-udev.rules at pin-21a0a4f, which starts the QTEE
# supplicant with /dev/tee0 (here over two lines), and minkipc's own unit,
# root's.
TEE_RULE = ('SUBSYSTEM=="tee", KERNEL=="tee[0-9]*", GROUP="qteesupplicant", MODE="0660", \\\n'
            '  TAG+="systemd", ENV{SYSTEMD_WANTS}+="qteesupplicant.service"\n')
SUPPLICANT = "[Service]\nExecStart=/usr/bin/qtee_supplicant\nUser=root\nGroup=root\n"
WANTS = re.compile(r'ENV\{SYSTEMD_WANTS\}\s*(?:\+=|:=|=)\s*"([^"]*)"')
ACCOUNT = re.compile(r'^(USERADD|GROUPADD)_PARAM:[^=\s]*\s*\+?=\s*"([^"]*)"', re.M)

PASSWD = "root:x:0:0:root:/root:/bin/sh\nmessagebus:x:999:998::/var/lib/dbus:/bin/false\n"
GROUP = "root:x:0:\naudio:x:29:\nmessagebus:x:998:\n"

# kario-bsp's phone-qcom-uicc.socket at pin-57fc099, root's alone.
UICC = """[Socket]
ListenStream=/run/phone/uicc.sock
SocketMode=0600

[Install]
WantedBy=sockets.target
"""


def recipe_user():
    """The user q6voiced's recipe adds (USERADD_PARAM's last word)."""
    with open(os.path.join(Q6, "q6voiced_0.3.1.bb"), encoding="utf-8") as f:
        m = re.search(r'^USERADD_PARAM:\$\{PN\} = "([^"]*)"', f.read(), re.M)
    return m.group(1).split()[-1]


def read(path):
    with open(path, encoding="utf-8", errors="replace") as f:
        return f.read()


def layer_files():
    """Every file of the layers: this one's, then KARIO_BSP_LAYERS'."""
    for layer in sku.layers():
        for top, dirs, names in os.walk(layer):
            dirs[:] = sorted(d for d in dirs if not d.startswith("."))
            yield from (os.path.join(top, n) for n in sorted(names))


def wanted_unit(word):
    """The unit a word of SYSTEMD_WANTS names: an instance udev names after
    the device ($kernel, %k) is its template's."""
    base, at, rest = word.partition("@")
    return f"{base}@.{rest.rpartition('.')[2]}" if at and re.search(r"[$%]", rest) else word


class Rootfs:
    def __init__(self, base):
        self.root = os.path.join(base, "rootfs")
        os.makedirs(os.path.join(self.root, "usr/lib/systemd/system"))
        os.makedirs(os.path.join(self.root, "etc/systemd/system/multi-user.target.wants"))
        # merged /usr, as in Kario's images
        os.symlink("usr/lib", os.path.join(self.root, "lib"))
        self.write("etc/passwd", PASSWD)
        self.write("etc/group", GROUP)
        self.write("usr/lib/systemd/system/dbus.service", DBUS_DAEMON)

    def write(self, path, text):
        full = os.path.join(self.root, path)
        os.makedirs(os.path.dirname(full), exist_ok=True)
        with open(full, "w", encoding="utf-8") as f:
            f.write(text)

    def link(self, path, target):
        full = os.path.join(self.root, path)
        os.makedirs(os.path.dirname(full), exist_ok=True)
        os.symlink(target, full)

    def unit(self, name, text, wanted_by="multi-user.target"):
        self.write("usr/lib/systemd/system/" + name, text)
        if wanted_by:
            self.link(f"etc/systemd/system/{wanted_by}.wants/{name}", "/usr/lib/systemd/system/" + name)

    def add_user(self, name, uid=995):
        with open(os.path.join(self.root, "etc/passwd"), "a", encoding="utf-8") as f:
            f.write(f"{name}:x:{uid}:{uid}::/:/bin/false\n")

    def add_group(self, name, gid=995):
        with open(os.path.join(self.root, "etc/group"), "a", encoding="utf-8") as f:
            f.write(f"{name}:x:{gid}:\n")

    def q6voiced(self, kario=True):
        self.unit("q6voiced.service", UPSTREAM)
        if kario:
            with open(os.path.join(Q6, "files", "10-kario.conf"), encoding="utf-8") as f:
                self.write("usr/lib/systemd/system/q6voiced.service.d/10-kario.conf", f.read())
            self.add_user(recipe_user())

    def check(self):
        r = subprocess.run([sys.executable, CHECK, self.root], capture_output=True, text=True)
        return r.returncode, r.stdout

    def started(self):
        """The services the check reads."""
        return svcusers.Image(self.root).started()


class SvcUsersTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="svcusers-test-")
        self.fs = Rootfs(self.tmp)

    def tearDown(self):
        shutil.rmtree(self.tmp)

    def refused(self, *words):
        rc, out = self.fs.check()
        self.assertEqual(rc, 1, out)
        for w in words:
            self.assertIn(w, out)
        return out

    def taken(self):
        rc, out = self.fs.check()
        self.assertEqual(rc, 0, out)

    def test_upstream_q6voiced_refused(self):
        self.fs.q6voiced(kario=False)
        self.refused("q6voiced.service: DynamicUser=", "dbus-daemon")

    def test_q6voiced_with_kario_dropin_taken(self):
        self.fs.q6voiced()
        self.taken()

    def test_user_missing_from_passwd(self):
        self.fs.q6voiced(kario=False)
        with open(os.path.join(Q6, "files", "10-kario.conf"), encoding="utf-8") as f:
            self.fs.write("usr/lib/systemd/system/q6voiced.service.d/10-kario.conf", f.read())
        self.refused(f"q6voiced.service: User={recipe_user()} is not in the image's /etc/passwd")

    def test_group_missing_from_group(self):
        self.fs.unit("radio.service", "[Service]\nExecStart=/bin/true\nUser=messagebus\nGroup=radio\n")
        self.refused("radio.service: Group=radio is not in the image's /etc/group")

    # phone-smsd's phone-telephonyd (docs/17 §5.8): systemd starts no
    # service with a supplementary group the image lacks.
    def test_supplementary_group_missing_from_group(self):
        self.fs.unit("sms.service", "[Service]\nExecStart=/bin/true\nUser=messagebus\nSupplementaryGroups=audio radio\n")
        out = self.refused("sms.service: SupplementaryGroups=radio is not in the image's /etc/group")
        self.assertNotIn("SupplementaryGroups=audio", out)
        self.fs.write("etc/systemd/system/sms.service.d/10-local.conf", "[Service]\nSupplementaryGroups=\nSupplementaryGroups=audio\n")
        self.taken()

    # phone-keystored.socket's phone-pushd (docs/17 §5.8): systemd listens
    # on no socket whose owner it cannot find, and keystored never starts.
    def test_socket_owner_missing(self):
        self.fs.unit("keys.socket", "[Socket]\nListenStream=/run/keys.sock\nSocketGroup=phone-pushd\nSocketMode=0660\n",
                     wanted_by="sockets.target")
        self.fs.unit("keys.service", "[Service]\nExecStart=/bin/true\n", wanted_by=None)
        self.refused("keys.socket: SocketGroup=phone-pushd is not in the image's /etc/group")
        self.fs.write("etc/systemd/system/keys.socket.d/10-local.conf", "[Socket]\nSocketUser=keys\n")
        out = self.refused("keys.socket: SocketUser=keys is not in the image's /etc/passwd")
        self.assertIn("SocketGroup=phone-pushd", out)
        with open(os.path.join(self.fs.root, "etc/group"), "a", encoding="utf-8") as f:
            f.write("phone-pushd:x:9806:\n")
        self.fs.add_user("keys")
        self.taken()

    def test_later_dropin_turns_dynamic_user_back_on(self):
        self.fs.q6voiced()
        self.fs.write("etc/systemd/system/q6voiced.service.d/50-local.conf", "[Service]\nDynamicUser=yes\nUser=q6voice-dyn\n")
        self.refused("q6voiced.service: DynamicUser=")

    def test_dropin_resets_dynamic_user(self):
        self.fs.unit("worker.service", UPSTREAM.replace("q6voiced", "worker"))
        self.fs.write("etc/systemd/system/worker.service.d/10-static.conf", "[Service]\nDynamicUser=\nUser=messagebus\n")
        self.taken()

    def test_etc_dropin_replaces_one_of_the_same_name(self):
        self.fs.unit("worker.service", UPSTREAM.replace("q6voiced", "worker"))
        self.fs.write("usr/lib/systemd/system/worker.service.d/10-static.conf", "[Service]\nDynamicUser=no\nUser=messagebus\n")
        self.taken()
        self.fs.write("etc/systemd/system/worker.service.d/10-static.conf", "[Service]\nRestartSec=5\n")
        self.refused("worker.service: DynamicUser=")

    def test_masked_and_not_enabled_taken(self):
        self.fs.q6voiced(kario=False)
        self.fs.link("etc/systemd/system/q6voiced.service", "/dev/null")
        self.fs.unit("capsule@.service", "[Service]\nExecStart=/bin/true\nDynamicUser=yes\n", wanted_by=None)
        self.taken()

    # systemd runs a DynamicUser= service as the static user of its name
    # where there is one (dynamic_user_realize).
    def test_static_user_of_the_name_taken(self):
        self.fs.q6voiced(kario=False)
        self.fs.add_user("q6voiced")
        self.taken()

    def test_started_by_socket(self):
        self.fs.unit("relay.socket", "[Socket]\nListenStream=/run/relay\n", wanted_by="sockets.target")
        self.fs.unit("relay.service", "[Service]\nExecStart=/bin/true\nDynamicUser=yes\n", wanted_by=None)
        self.refused("relay.service: DynamicUser=")

    def test_started_by_socket_accepting(self):
        self.fs.unit("relay.socket", "[Socket]\nListenStream=/run/relay\nAccept=yes\n", wanted_by="sockets.target")
        self.fs.unit("relay@.service", "[Service]\nExecStart=/bin/true\nDynamicUser=yes\n", wanted_by=None)
        self.refused("relay@.service: DynamicUser=")

    def test_started_by_dbus(self):
        self.fs.write("usr/share/dbus-1/system-services/org.example.Relay.service",
                      "[D-BUS Service]\nName=org.example.Relay\nExec=/bin/false\nUser=root\nSystemdService=relay.service\n")
        self.fs.unit("relay.service", "[Service]\nExecStart=/bin/true\nDynamicUser=yes\n", wanted_by=None)
        self.refused("relay.service: DynamicUser=")

    def test_dbus_broker_takes_dynamic_users(self):
        self.fs.q6voiced(kario=False)
        self.fs.unit("dbus-broker.service", DBUS_BROKER, wanted_by=None)
        os.remove(os.path.join(self.fs.root, "usr/lib/systemd/system/dbus.service"))
        self.fs.link("usr/lib/systemd/system/dbus.service", "dbus-broker.service")
        self.taken()

    # A unit a udev rule starts with a device and nothing enables (the QTEE
    # supplicant with /dev/tee0): root's as upstream has it, then a user of
    # its own by a drop-in, which the image must have.
    def test_started_by_udev(self):
        self.fs.write("usr/lib/udev/rules.d/99-qcomtee-udev.rules", TEE_RULE)
        self.fs.unit("qteesupplicant.service", SUPPLICANT, wanted_by=None)
        self.assertIn("qteesupplicant.service", self.fs.started())
        self.taken()
        self.fs.write("usr/lib/systemd/system/qteesupplicant.service.d/10-kario.conf",
                      "[Service]\nUser=qteesupplicant\nGroup=qteesupplicant\n")
        self.refused("qteesupplicant.service: User=qteesupplicant is not in the image's /etc/passwd",
                     "qteesupplicant.service: Group=qteesupplicant is not in the image's /etc/group")
        self.fs.add_user("qteesupplicant")
        self.fs.add_group("qteesupplicant")
        self.taken()

    def test_started_by_udev_as_instance(self):
        self.fs.write("usr/lib/udev/rules.d/60-port.rules",
                      'SUBSYSTEM=="wwan", TAG+="systemd", ENV{SYSTEMD_WANTS}+="port@%k.service port@$name.service"\n')
        self.fs.unit("port@.service", "[Service]\nExecStart=/bin/true\nDynamicUser=yes\n", wanted_by=None)
        out = self.refused("port@.service: DynamicUser=")
        self.assertEqual(out.count("port@"), 1, out)

    def test_started_by_udev_socket(self):
        self.fs.write("usr/lib/udev/rules.d/60-radio.rules",
                      'SUBSYSTEM=="misc", KERNEL=="radio", TAG+="systemd", ENV{SYSTEMD_WANTS}="radio.socket"\n')
        self.fs.unit("radio.socket", "[Socket]\nListenStream=/run/radio\nSocketGroup=radio\n", wanted_by=None)
        self.fs.unit("radio.service", "[Service]\nExecStart=/bin/true\nDynamicUser=yes\n", wanted_by=None)
        self.refused("radio.socket: SocketGroup=radio is not in the image's /etc/group", "radio.service: DynamicUser=")

    # A device's .wants directory: a unit enabled with WantedBy=dev-tee0.device.
    def test_started_by_device_wants(self):
        self.fs.unit("worker.service", "[Service]\nExecStart=/bin/true\nDynamicUser=yes\n", wanted_by="dev-tee0.device")
        self.refused("worker.service: DynamicUser=")

    # udev reads a rules file in /etc in the place of one of the name in
    # /usr/lib (/dev/null: none); the user manager starts SYSTEMD_USER_WANTS.
    def test_udev_rules_that_start_nothing(self):
        self.fs.unit("worker.service", "[Service]\nExecStart=/bin/true\nDynamicUser=yes\n", wanted_by=None)
        self.fs.write("usr/lib/udev/rules.d/60-worker.rules", 'KERNEL=="worker", ENV{SYSTEMD_WANTS}+="worker.service"\n')
        self.refused("worker.service: DynamicUser=")
        self.fs.link("etc/udev/rules.d/60-worker.rules", "/dev/null")
        self.fs.write("usr/lib/udev/rules.d/70-worker.rules",
                      '# KERNEL=="worker", ENV{SYSTEMD_WANTS}+="worker.service"\n'
                      'KERNEL=="worker", TAG+="systemd", ENV{SYSTEMD_USER_WANTS}+="worker.service"\n')
        self.taken()

    # The units the layers' udev rules start (kario-bsp's QTEE supplicant on
    # the QCM6490 phones): each read with the layers' drop-ins, upstream's
    # unit (none of the layers') root's; refused without the users the
    # layers' recipes add, taken with them.
    def test_the_layers_udev_units(self):
        files = list(layer_files())
        wanted = set()
        for f in files:
            if f.endswith((".rules", ".rules.in")):
                self.fs.write("usr/lib/udev/rules.d/" + os.path.basename(f).removesuffix(".in"), read(f))
                wanted.update(wanted_unit(w) for v in WANTS.findall(read(f)) for w in v.split())
        self.assertIn("qteesupplicant.service", wanted)
        for name in sorted(wanted):
            unit = next((f for f in files if os.path.basename(f) == name), None)
            self.fs.unit(name, read(unit) if unit else "[Service]\nExecStart=/bin/true\n", wanted_by=None)
            for f in files:
                if os.path.basename(os.path.dirname(f)) == name + ".d" and f.endswith(".conf"):
                    self.fs.write(f"usr/lib/systemd/system/{name}.d/{os.path.basename(f)}", read(f))
        self.assertLessEqual(wanted, set(self.fs.started()))
        self.refused("qteesupplicant.service: User=qteesupplicant is not in the image's /etc/passwd")
        users, groups = set(), set()
        for f in files:
            if f.endswith((".bb", ".bbappend", ".inc")):
                for kind, params in ACCOUNT.findall(read(f).replace("\\\n", " ")):
                    for words in (p.split() for p in params.split(";") if p.split()):
                        (users if kind == "USERADD" else groups).add(words[-1])
                        if kind == "USERADD" and ("--user-group" in words or "-U" in words):
                            groups.add(words[-1])
        for n, user in enumerate(sorted(users)):
            self.fs.add_user(user, 9000 + n)
        for n, group in enumerate(sorted(groups)):
            self.fs.add_group(group, 9000 + n)
        self.taken()


class SvcAccessTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="svcaccess-test-")
        self.addCleanup(shutil.rmtree, self.tmp)
        self.fs = Rootfs(self.tmp)
        with open(os.path.join(HERE, "meta-phone", "recipes-phone", "phone-telephonyd", "files",
                               "phone-telephonyd.service"), encoding="utf-8") as f:
            self.fs.unit("phone-telephonyd.service", f.read())
        self.fs.add_user("phone-telephonyd", 9802)
        with open(os.path.join(self.fs.root, "etc/group"), "a", encoding="utf-8") as f:
            f.write("phone-telephonyd:x:9802:\n")

    def check(self):
        r = subprocess.run([sys.executable, SVCACCESS, self.fs.root], capture_output=True, text=True)
        return r.returncode, r.stdout

    def test_telephonyd_and_the_uicc_socket(self):
        self.fs.unit("phone-qcom-uicc.socket", UICC, wanted_by="sockets.target")
        rc, out = self.check()
        self.assertEqual(rc, 1, out)
        self.assertRegex(out, r"(?m)^  FAIL  phone-telephonyd cannot connect to /run/phone/uicc\.sock .*: "
                              r"/usr/lib/systemd/system/phone-qcom-uicc\.socket says SocketMode=0600 and no "
                              r"SocketUser= or SocketGroup= \(root:root 0600\); .*; that file is kario-bsp's "
                              r"meta-kario-qcom/recipes-bsp/phone-qcom/files/phone-qcom-uicc\.socket, and "
                              r"yocto/kas/phone-fajita\.yml pins kario-bsp at pin-[0-9a-f]+ \([0-9a-f]{12}\): publish "
                              r"kario-bsp with the change and repin")
        self.assertRegex(out, r"(?m)^svcaccess: 0 of the 21 rows hold, 1 fail, 20 not for this image$")
        self.fs.write("usr/lib/systemd/system/phone-qcom-uicc.socket",
                      UICC.replace("SocketMode=0600", "SocketGroup=phone-telephonyd\nSocketMode=0660"))
        rc, out = self.check()
        self.assertEqual(rc, 0, out)
        self.assertRegex(out, r"(?m)^  ok    phone-telephonyd: /run/phone/uicc\.sock \(phone-qcom-uicc\.socket: "
                              r"root:phone-telephonyd 0660\)$")
        self.assertRegex(out, r"(?m)^svcaccess: 1 of the 21 rows hold, 0 fail, 20 not for this image$")

    # wt-svcuserkeystored (2026-12-19): keystored runs as its user, and opens
    # the TEE driver's node only where the image has Kario's TA; OP-TEE's
    # udev rule gives the node to its clients' group, which the TEE layer's
    # drop-in makes keystored's.
    def test_keystored_and_the_tee(self):
        fw = os.path.join(HERE, "meta-phone", "recipes-phone", "phone-fw", "files")
        with open(os.path.join(fw, "phone-keystored.service"), encoding="utf-8") as f:
            self.fs.unit("phone-keystored.service", f.read(), wanted_by=None)
        self.fs.add_user("phone-keystored", 9821)
        self.fs.add_group("phone-keystored", 9821)
        self.fs.add_group("teeclnt", 990)
        self.fs.write("usr/lib/udev/rules.d/optee.rules",
                      'KERNEL=="tee[0-9]*", MODE="0660", OWNER="root", GROUP="teeclnt", TAG+="systemd"\n')
        rc, out = self.check()
        self.assertEqual(rc, 0, out)
        self.assertRegex(out, r"(?m)^  -     phone-keystored: /dev/tee0: the image has no "
                              r"/lib/optee_armtz/e2b73337-c3da-4c34-b5f6-e09ee4b620b5\.ta$")
        self.fs.write("usr/lib/optee_armtz/e2b73337-c3da-4c34-b5f6-e09ee4b620b5.ta", "ta")
        rc, out = self.check()
        self.assertEqual(rc, 1, out)
        self.assertRegex(out, r"(?m)^  FAIL  phone-keystored cannot open /dev/tee0 for reading and writing .*: the "
                              r"image's udev rules make it root:teeclnt 0660 .*and needs it in group teeclnt with "
                              r"mode 0660 \(a udev rule's GROUP= and MODE=\) and teeclnt among its groups$")
        tee = os.path.join(HERE, "meta-phone", "dynamic-layers", "meta-arm", "recipes-security", "phone-tee", "files")
        with open(os.path.join(tee, "phone-keystored-tee.conf"), encoding="utf-8") as f:
            self.fs.write("usr/lib/systemd/system/phone-keystored.service.d/phone-tee.conf", f.read())
        rc, out = self.check()
        self.assertEqual(rc, 0, out)
        self.assertRegex(out, r"(?m)^  ok    phone-keystored: /dev/tee0 rw \(root:teeclnt 0660 by optee\.rules\)$")
        self.fs.write("usr/lib/systemd/system/phone-keystored.service.d/zz.conf", "[Service]\nDeviceAllow=\n")
        rc, out = self.check()
        self.assertEqual(rc, 1, out)
        self.assertRegex(out, r"(?m)^  FAIL  phone-keystored cannot open /dev/tee0 .*: "
                              r"/usr/lib/systemd/system/phone-keystored\.service with .*: DevicePolicy=closed shut "
                              r"/dev/tee0 out$")

    # wt-svcaccessnfcnetlink (2026-12-25): phone-nfcd reaches the kernel's
    # NFC subsystem through phone-nfcnetlink's socket, which phone-fw
    # installs on every image and phone-sku enables where sku.json's nfc
    # is netlink (the 6T): meta-phone's units, refused there until the
    # image enables the socket as phone-sku does.
    def test_nfcd_and_the_nfcnetlink_socket(self):
        fw = os.path.join(HERE, "meta-phone", "recipes-phone", "phone-fw", "files")
        for name in ("phone-nfcd.service", "phone-nfcnetlink.socket"):
            with open(os.path.join(fw, name), encoding="utf-8") as f:
                self.fs.unit(name, f.read(), wanted_by=None)
        self.fs.add_user("phone-nfcd", 9803)
        self.fs.add_group("phone-nfcd", 9803)
        self.fs.write("usr/share/phone/sku.json", '{"nfc": "sim"}')
        rc, out = self.check()
        self.assertEqual(rc, 0, out)
        self.assertRegex(out, r"(?m)^  -     phone-nfcd: /run/phone/nfcnetlink\.sock: sku\.json's nfc is not netlink "
                              r"\(sim\)$")
        self.fs.write("usr/share/phone/sku.json", '{"nfc": "netlink"}')
        rc, out = self.check()
        self.assertEqual(rc, 1, out)
        self.assertRegex(out, r"(?m)^  FAIL  phone-nfcd cannot connect to /run/phone/nfcnetlink\.sock \(.*\): nothing "
                              r"in the image enables phone-nfcnetlink\.socket \(no link to it in a \.wants directory\), "
                              r"and sku\.json's nfc is netlink$")
        self.fs.link("usr/lib/systemd/system/sockets.target.wants/phone-nfcnetlink.socket", "../phone-nfcnetlink.socket")
        rc, out = self.check()
        self.assertEqual(rc, 0, out)
        self.assertRegex(out, r"(?m)^  ok    phone-nfcd: /run/phone/nfcnetlink\.sock \(phone-nfcnetlink\.socket: "
                              r"root:phone-nfcd 0660\)$")

    # Every image has the check (phone-image.bb), a warning; its script
    # found from the class's other, which BBPATH finds.
    def test_every_image_warns(self):
        with open(CLASS, encoding="utf-8") as f:
            text = f.read()
        self.assertRegex(text, r'(?m)^WARN_QA:append = " service-access"$')
        self.assertRegex(text, r'(?m)^IMAGE_QA_COMMANDS \+= ".*\bphone_svcaccess_check\b')
        self.assertRegex(text, r"(?m)^do_image_qa\[file-checksums\] \+= .*\$\{PHONE_SVCACCESS\}:True")
        self.assertIn('oe.qa.handle_error("service-access", ', text)
        expr = re.search(r'(?m)^PHONE_SVCACCESS = "\$\{@(.*)\}"$', text)[1]
        d = types.SimpleNamespace(getVar={"PHONE_SVCUSERS_CHECK": CHECK}.get)
        self.assertEqual(eval(expr, {"os": os, "d": d}), SVCACCESS)
        with open(os.path.join(HERE, "meta-phone", "recipes-core", "images", "phone-image.bb"), encoding="utf-8") as f:
            self.assertRegex(f.read(), r"(?m)^inherit .*\bphone-svcusers\b")


if __name__ == "__main__":
    unittest.main()
