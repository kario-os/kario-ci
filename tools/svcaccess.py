#!/usr/bin/env python3
"""What the system services that run as users of their own must open, and
whether an image lets each of them in (17-app-sandbox.md §5.8): for each
service, each socket, device node and bus name, with the group and mode
that let its user in. tools/productcheck.py checks a user image with it
(its services check), phone-svcusers.bbclass every image as it is built
(the QA warning service-access).

    svcaccess.py ROOTFS

Read from the image as systemd, udev and dbus-daemon take it:
- the service's user and groups: its unit with its drop-ins (User=,
  Group=, SupplementaryGroups=) and the user's groups in /etc/group, which
  systemd adds;
- a socket unit's SocketUser=, SocketGroup= and SocketMode= (0666 when
  unset), where it listens: not where a ConditionPathExists= of it on a
  file of the image's /usr fails; one a SKU's recipe enables
  (phone-nfcnetlink's: phone-sku, where sku.json's nfc is netlink) must
  also be there, listening and enabled (a link in a .wants directory), on
  an image whose sku.json says so; a socket a service makes itself
  (telephonyd's) by the table's mode, in that service's group and runtime
  directory;
- a device node's owner, group and mode by the udev rules (the files by
  name, /etc's in the place of one of the same name in /usr/lib, a later
  assignment winning unless one before was :=; 0660 with a group and 0600
  without where no MODE= says; a rule asking a program or whether a file
  is there is not taken), and the unit's device policy (PrivateDevices=,
  DevicePolicy=, DeviceAllow=);
- the system bus's policy (system.conf and what it includes, in
  dbus-daemon's order: the default context, the user's groups', the
  user's, mandatory; the last rule for a method call to the name wins).
A row whose service, socket, bus name or node the image lacks (the uicc
socket on a board without it, as QEMU's; the camera helper's socket,
which listens only where the image has the helper; no ModemManager; no
audio HAL bridge, which only QEMU's images have; sku.json naming no raw
NCI node; phone-nfcnetlink's socket where sku.json's nfc is not netlink)
is skipped, and said so.

A failure names the file in the image, what it says and what the service's
user needs; a file of kario-bsp's also the commit yocto/kas/phone-fajita.yml
pins kario-bsp at, as the fix is kario-bsp published with the change and
repinned (scripts/kario-bsp.py repin).

Exit status 1 when a service cannot open one.
"""
import dataclasses
import fnmatch
import importlib.util
import json
import os
import re
import sys
import xml.etree.ElementTree as ET

FW = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def _load(name, *path):
    spec = importlib.util.spec_from_file_location(name, os.path.join(FW, *path))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


# The units as systemd reads them and the rules as udev does: the image
# check's own readers.
svcusers = _load("phone_svcusers_check", "yocto", "meta-phone", "files", "phone-svcusers-check.py")

SOCKET, MADE, BUS, DEVICE = "socket", "made", "bus", "device"
OK, FAIL, SKIP = "ok", "FAIL", "-"
DBUS_CONFS = ("/usr/share/dbus-1/system.conf", "/etc/dbus-1/system.conf")
SKU_JSON = "/usr/share/phone/sku.json"
# keystored opens the TEE driver's node only where the image has Kario's TA
# (keystore.SelectBackend, 31-lock-and-biometrics.md §12.7).
KARIO_TA = "/lib/optee_armtz/e2b73337-c3da-4c34-b5f6-e09ee4b620b5.ta"
# What check() reads of an image: productcheck.py copies these out of the
# ext4, and then the files condition_files() names.
DIRS = svcusers.UNIT_DIRS + svcusers.UDEV_DIRS + ("/usr/share/dbus-1", "/etc/dbus-1")
FILES = ("/etc/passwd", "/etc/group", SKU_JSON, KARIO_TA)
TELEPHONYD_SOCKET = "/run/phone/telephony/telephonyd.sock"
# DeviceAllow=char-<name> is looked up in /proc/devices: the names of these
# rows' majors.
MAJORS = {"alsa": 116, "input": 13, "drm": 226, "video4linux": 81, "misc": 10}
# A match key of a parent device also matches the device's own.
PARENTS = {"KERNELS": "KERNEL", "SUBSYSTEMS": "SUBSYSTEM", "DRIVERS": "DRIVER", "ATTRS": "ATTR"}
BITS = {"r": 4, "w": 2, "x": 1}
VERBS = {"w": "connect to {}", "r": "read {}", "rw": "open {} for reading and writing"}


@dataclasses.dataclass(frozen=True)
class Row:
    service: str
    kind: str
    # The path it opens, or the bus name.
    target: str
    what: str
    # What lets its user in: the target's group and mode.
    group: str = ""
    mode: int = 0o660
    access: str = "w"
    # A node: its udev properties, its major and minor (-1: any); or the
    # sku.json key that names it.
    device: tuple = ()
    major: int = 0
    minor: int = -1
    nfc: str = ""
    # A major the kernel numbers at boot, by its name in /proc/devices
    # (DeviceAllow=char-<name>).
    chrdev: str = ""
    # A file of the image the row is for: skipped where it has none.
    needs: str = ""
    # A sku.json key and the kind of its value the row is for ("netlink":
    # "netlink" or "netlink:<name>"): skipped on an image whose sku.json
    # says otherwise. A socket's unit is a SKU's to enable, so where the
    # row is for the image the image must have it and enable it.
    sku: tuple = ()
    # A socket that service makes itself, with the mode above.
    by: str = ""
    # A bus name: the unit that owns it, the file that lets the user in.
    unit: str = ""
    policy: str = ""
    # The target's unit as kario-bsp has it.
    bsp: str = ""


ROWS = (
    Row("phone-telephonyd", SOCKET, "/run/phone/uicc.sock",
        "the SIM's logical channels: the SIM as a secure element, OMAPI and NFC on SIM1",
        group="phone-telephonyd", bsp="meta-kario-qcom/recipes-bsp/phone-qcom/files/phone-qcom-uicc.socket"),
    Row("phone-telephonyd", BUS, "org.freedesktop.ModemManager1", "the modem: calls, messages, the SIM",
        unit="ModemManager.service", policy="/usr/share/dbus-1/system.d/org.freedesktop.ModemManager1.conf"),
    Row("phone-smsd", MADE, TELEPHONYD_SOCKET, "telephonyd's socket: the messages", by="phone-telephonyd"),
    Row("phone-nfcd", MADE, TELEPHONYD_SOCKET, "telephonyd's socket: the cards in the SIM", by="phone-telephonyd"),
    Row("phone-audiod", MADE, TELEPHONYD_SOCKET, "telephonyd's socket: the calls' sound", by="phone-telephonyd"),
    Row("phone-audiod", MADE, "/run/phone/hal-audio/hal-audio.sock",
        "phone-hal-audio's socket: a call's route through the vendor's audio HAL", by="phone-hal-audio"),
    Row("phone-audiod", BUS, "org.bluealsa", "bluealsa: the Bluetooth headsets it plays to",
        unit="bluealsa.service", policy="/usr/share/dbus-1/system.d/bluealsa.conf"),
    Row("phone-pushd", SOCKET, "/run/phone/keystored.sock", "keystored: pushd's attestation", group="phone-pushd"),
    Row("phone-audiod", DEVICE, "/dev/snd/controlC0", "the sound card's controls", group="audio", access="rw",
        device=(("SUBSYSTEM", "sound"), ("KERNEL", "controlC0")), major=116),
    Row("phone-audiod", DEVICE, "/dev/snd/pcmC0D0p", "the sound card's playback", group="audio", access="rw",
        device=(("SUBSYSTEM", "sound"), ("KERNEL", "pcmC0D0p")), major=116),
    Row("phone-audiod", DEVICE, "/dev/input/event0", "the headset jack, where the board has one", group="phone-audiod",
        mode=0o640, access="r", device=(("SUBSYSTEM", "input"), ("KERNEL", "event0"), ("ATTRS{phys}", "ALSA")),
        major=13),
    Row("phone-displayd", DEVICE, "/dev/dri/card0", "the panel's modes", group="video", access="rw",
        device=(("SUBSYSTEM", "drm"), ("KERNEL", "card0")), major=226, minor=0),
    Row("phone-nfcd", DEVICE, "", "the NFC controller (raw NCI)", group="phone-nfcd", access="rw", nfc="nfc"),
    Row("phone-nfcd", DEVICE, "", "the eSE's SPI", group="phone-nfcd", access="rw", nfc="nfc_ese"),
    Row("phone-nfcd", SOCKET, "/run/phone/nfcnetlink.sock", "phone-nfcnetlink: the kernel's NFC subsystem's commands, "
        "which an instance of phone-nfcnetlink@ sends for each connection", group="phone-nfcd", sku=("nfc", "netlink")),
    Row("phone-audiod", SOCKET, "/run/phone/decoders.sock", "the decoders' instances: the hi-fi path's ffmpeg",
        group="phone-decoders"),
    Row("phone-mediad", SOCKET, "/run/phone/decoders.sock", "the decoders' instances: ffprobe and ffmpeg",
        group="phone-decoders"),
    Row("phone-mediad", SOCKET, "/run/phone/camerad.sock", "the camera's helper, where the image has one: an instance "
        "of phone-camerad@ runs it as root for each connection", group="phone-mediad"),
    Row("phone-mediad", DEVICE, "/dev/video0", "the V4L2 cameras it opens itself: the emulator's vivid, a board's "
        "without the helper", group="video", access="rw", device=(("SUBSYSTEM", "video4linux"), ("KERNEL", "video0")),
        major=81),
    Row("phone-mediad", DEVICE, "/dev/udmabuf", "udmabuf: its video frames as dmabufs", group="video", access="rw",
        device=(("SUBSYSTEM", "misc"), ("KERNEL", "udmabuf")), major=10),
    Row("phone-keystored", DEVICE, "/dev/tee0", "the TEE driver's node: Kario's TA, which holds the device key "
        "(OP-TEE's clients' group, teeclnt; a QTEE image's its own)", group="teeclnt", access="rw",
        device=(("SUBSYSTEM", "tee"), ("KERNEL", "tee0")), chrdev="tee", needs=KARIO_TA),
)


def text(host):
    with open(host, encoding="utf-8", errors="replace") as f:
        return f.read()


def shown(img, host):
    """The image's path of a file of its copy."""
    return "/" + os.path.relpath(host, img.root)


def present(img, path):
    return img.file(path) not in (None, "masked")


def entries(img, path):
    """The names in a directory of the image."""
    p = svcusers.real(img.root, path)
    full = os.path.join(img.root, p.lstrip("/")) if p else ""
    return sorted(os.listdir(full)) if os.path.isdir(full) else []


def listed(lines, key, split=True):
    """A list setting's values, an empty assignment dropping those before
    it."""
    out = []
    for s, k, v in lines:
        if s == "Service" and k == key:
            out = out + (v.split() if split else [v]) if v else []
    return out


def octal(v, default):
    try:
        return int(v, 8)
    except (TypeError, ValueError):
        return default


def either(words):
    return words[0] if len(words) == 1 else f"{', '.join(words[:-1])} or {words[-1]}"


class Accounts:
    """The image's users {name: (uid, gid)} and groups {name: (gid,
    members)}."""

    def __init__(self, img):
        def rows(path):
            if not present(img, path):
                return []
            return [line.split(":") for line in text(img.file(path)).splitlines() if line.count(":") >= 3]

        self.users = {r[0]: (r[2], r[3]) for r in rows("/etc/passwd")}
        self.groups = {r[0]: (r[2], [m for m in r[3].split(",") if m]) for r in rows("/etc/group")}

    def user(self, v):
        return next((n for n, (uid, _) in self.users.items() if uid == v), v) if v.isdigit() else v

    def group(self, v):
        return next((n for n, (gid, _) in self.groups.items() if gid == v), v) if v.isdigit() else v

    def primary(self, user):
        return self.group(self.users[user][1]) if user in self.users else user


def credentials(acc, lines):
    """The user a unit's service runs as and its groups, the primary one
    first, as systemd gives them."""
    user = acc.user(svcusers.effective(lines, "User") or "root")
    group = acc.group(svcusers.effective(lines, "Group")) or acc.primary(user)
    groups = [group] + [acc.group(g) for g in listed(lines, "SupplementaryGroups")]
    groups += [g for g, (_, members) in acc.groups.items() if user in members]
    return user, list(dict.fromkeys(groups))


def lets_in(owner, group, mode, user, groups, access):
    want = sum(BITS[c] for c in access)
    shift = 6 if owner == user else 3 if group in groups else 0
    return (mode >> shift) & want == want


def unit_said(img, name):
    """A unit's file in the image, with its drop-ins."""
    drop_ins = [shown(img, d) for d in img.dropins(name)]
    return shown(img, img.unit_file(name)) + (f" with {', '.join(drop_ins)}" if drop_ins else "")


def runs_as(img, row, user, groups):
    return f"{row.service} runs as {user} in {', '.join(groups)} ({unit_said(img, row.service + '.service')})"


def pinned():
    """How yocto/kas/phone-fajita.yml pins kario-bsp."""
    said = "yocto/kas/phone-fajita.yml pins kario-bsp"
    try:
        bsp = _load("kario_bsp", "scripts", "kario-bsp.py")
    except OSError:
        return said
    try:
        p = bsp.pin()
    except (OSError, bsp.Bad) as e:
        return f"{said} ({e})"
    return f"{said} at {p['tag'] or p['branch']} ({p['commit'][:12]})"


def path_conditions(lines):
    """A unit's ConditionPathExists= the image decides: on a file of its
    /usr (what a running system makes elsewhere is not known here), not a
    trigger (|) nor with a specifier; an empty condition of any kind drops
    those before it, as in systemd."""
    out = []
    for s, k, v in lines:
        if s == "Unit" and k.startswith("Condition"):
            if not v:
                out = []
            elif k == "ConditionPathExists" and re.fullmatch(r"!?/usr/[^%]*", v):
                out.append(v)
    return out


def exists(img, path):
    p = svcusers.real(img.root, path)
    return p is not None and os.path.exists(os.path.join(img.root, p.lstrip("/")))


def condition_files(root):
    """The files of the image its socket units' path conditions name."""
    img = svcusers.Image(root)
    return tuple(sorted({c.lstrip("!") for d in svcusers.UNIT_DIRS for n in entries(img, d) if n.endswith(".socket")
                         for c in path_conditions(img.settings(n) or [])}))


def socket_row(img, acc, row, user, groups, lines, sku):
    cannot = f"{row.service} cannot {VERBS[row.access].format(row.target)} ({row.what}): "
    says_sku = f"sku.json's {row.sku[0]} is {sku.get(row.sku[0])}" if row.sku else ""
    name = next((n for d in svcusers.UNIT_DIRS for n in entries(img, d) if n.endswith(".socket") and row.target in
                 [v for s, k, v in img.settings(n) or [] if s == "Socket" and k.startswith("Listen")]), None)
    if name is None:
        if row.sku:
            return FAIL, cannot + f"no socket unit of the image listens on it, and {says_sku}"
        return SKIP, "no socket unit of the image listens on it (a board without it)"
    sock = img.settings(name)
    off = next((c for c in path_conditions(sock) if exists(img, c.lstrip("!")) == c.startswith("!")), None)
    if off:
        neg = off.startswith("!")
        only = (f"{name} listens only where the image {'lacks' if neg else 'has'} {off.lstrip('!')} "
                f"(ConditionPathExists={'!' if neg else ''})")
        if row.sku:
            return FAIL, cannot + f"{only}, and {says_sku}"
        return SKIP, f"{only}: a board {'with' if neg else 'without'} it"
    said = {k: svcusers.effective(sock, k, section="Socket") for k in ("SocketUser", "SocketGroup", "SocketMode")}
    owner = acc.user(said["SocketUser"] or "root")
    group = acc.group(said["SocketGroup"]) or (acc.primary(owner) if said["SocketUser"] else "root")
    mode = octal(said["SocketMode"], 0o666)
    made = f"{owner}:{group} {mode:04o}"
    bad = []
    if not lets_in(owner, group, mode, user, groups, row.access):
        has = [f"{k}={v}" for k, v in said.items() if v]
        lacks = [f"{k}=" for k, v in said.items() if not v]
        says = " and ".join(filter(None, (", ".join(has), lacks and "no " + either(lacks))))
        bad.append(f"{unit_said(img, name)} says {says} ({made}); {runs_as(img, row, user, groups)} and needs "
                   f"SocketGroup={row.group} and SocketMode={row.mode:04o}" +
                   ("" if row.group in groups else f" with {row.group} among its groups"))
    if row.sku and name not in img.wanted():
        bad.append(f"nothing in the image enables {name} (no link to it in a .wants directory), and {says_sku}")
    if not bad:
        return OK, f"{row.target} ({name}: {made})"
    out = cannot + "; ".join(bad)
    if row.bsp and os.path.basename(row.bsp) == name:
        out += (f"; that file is kario-bsp's {row.bsp}, and {pinned()}: publish kario-bsp with the change and repin "
                "(scripts/kario-bsp.py repin)")
    return FAIL, out


def made_row(img, acc, row, user, groups, lines, sku):
    unit = row.by + ".service"
    by = img.settings(unit)
    if by is None:
        return SKIP, f"no {unit} in the image"
    owner, owner_groups = credentials(acc, by)
    group = owner_groups[0]
    made = f"{owner}:{group} {row.mode:04o}"
    bad = []
    if not lets_in(owner, group, row.mode, user, groups, row.access):
        bad.append(f"{row.by} makes it {made} ({unit_said(img, unit)}); {runs_as(img, row, user, groups)} and needs "
                   f"{group} among its groups (SupplementaryGroups={group})")
    parent = os.path.dirname(row.target)
    if parent in ["/run/" + d for d in listed(by, "RuntimeDirectory")]:
        dmode = octal(svcusers.effective(by, "RuntimeDirectoryMode"), 0o755)
        if not lets_in(owner, group, dmode, user, groups, "x"):
            bad.append(f"{unit_said(img, unit)} makes {parent} {owner}:{group} {dmode:04o} (RuntimeDirectoryMode=), "
                       f"which {row.service} ({user} in {', '.join(groups)}) cannot pass through")
    if bad:
        return FAIL, f"{row.service} cannot {VERBS[row.access].format(row.target)} ({row.what}): {'; '.join(bad)}"
    return OK, f"{row.target} (made by {row.by} as {made})"


def udev_matches(props, key, attr, op, value):
    """Whether a match key holds for the node; None when it asks what is
    not known here (a program, whether a file is there)."""
    if key in ("TEST", "PROGRAM", "RESULT"):
        return None
    if key == "ACTION":
        have = "add"
    else:
        have = props.get(key if attr is None else f"{key}{{{attr}}}")
        if have is None and key in PARENTS:
            have = props.get(PARENTS[key] if attr is None else f"{PARENTS[key]}{{{attr}}}")
        have = have or ""
    hit = any(fnmatch.fnmatchcase(have, p) for p in value.split("|")) if value else have == ""
    return hit if op == "==" else not hit


def udev_node(img, acc, props):
    """The owner, group and mode the rules give a node at its add, and
    where each assignment that counted is: [(assignment, file, line)]."""
    props = dict(props)
    got, final, where = {}, set(), {}
    for host in img.udev_rules():
        rules = svcusers.udev_lines(host)
        labels = {v for _, keys in rules for k, _, _, v in keys if k == "LABEL"}
        goto = None
        for at, keys in rules:
            if goto is not None:
                if ("LABEL", None, "=", goto) not in keys:
                    continue
                goto = None
            if not all(udev_matches(props, k, a, op, v) is True for k, a, op, v in keys if op in ("==", "!=")):
                continue
            for k, a, op, v in keys:
                if k == "ENV" and op in ("=", ":="):
                    props[f"ENV{{{a}}}"] = v
                elif k in ("OWNER", "GROUP", "MODE") and op in ("=", ":=") and k not in final:
                    if k == "MODE" and octal(v, None) is None:
                        continue
                    got[k], where[k] = v, (f'{k}="{v}"', shown(img, host), at)
                    if op == ":=":
                        final.add(k)
                elif k == "GOTO" and v in labels:
                    goto = v
    group = acc.group(got.get("GROUP", "root"))
    mode = octal(got.get("MODE"), 0o660 if group not in ("root", "0") else 0o600)
    return acc.user(got.get("OWNER", "root")), group, mode, [where[k] for k in ("OWNER", "GROUP", "MODE") if k in where]


def allowed_by(spec, row, path):
    """Whether a DeviceAllow= entry names the row's node."""
    if spec == path:
        return True
    if spec.startswith("char-"):
        name = spec[5:]
        if row.chrdev:
            return name == row.chrdev
        return bool(row.major) and (int(name) if name.isdigit() else MAJORS.get(name)) == row.major
    m = re.fullmatch(r"/dev/char/(\d+):(\d+)", spec)
    return bool(m and row.major and int(m[1]) == row.major and row.minor >= 0 and int(m[2]) == row.minor)


def device_policy(lines, row, path):
    """What of the unit's device policy shuts the node out, or None."""
    if svcusers.effective(lines, "PrivateDevices", "no").lower() in svcusers.BOOLEAN_TRUE:
        return f"PrivateDevices=yes: its own /dev has no {path}"
    allows = listed(lines, "DeviceAllow", split=False)
    policy = svcusers.effective(lines, "DevicePolicy", "auto")
    if policy == "auto" and not allows:
        return None
    for a in allows:
        spec, access = (a.split(None, 1) + ["rwm"])[:2]
        if allowed_by(spec, row, path) and all(c in access for c in row.access):
            return None
    return f"DevicePolicy={policy}" + "".join(f", DeviceAllow={a}" for a in allows) + f" shut {path} out"


def device_row(img, acc, row, user, groups, lines, sku):
    path, props = row.target, row.device
    if row.needs and not exists(img, row.needs):
        return SKIP, f"the image has no {row.needs}"
    if row.nfc:
        v = str(sku.get(row.nfc, ""))
        m = re.fullmatch(r"(?:nci|spi):(/dev/(\S+))", v)
        if not m:
            return SKIP, f"sku.json's {row.nfc} names no node ({v or 'none'})"
        path, props = m[1], (("KERNEL", m[2]),)
    owner, group, mode, where = udev_node(img, acc, props)
    made = f"{owner}:{group} {mode:04o}"
    bad = []
    if not lets_in(owner, group, mode, user, groups, row.access):
        said = "; ".join(f"{a} at {f}:{n}" for a, f, n in where) or "no rule sets its group or mode"
        bad.append(f"the image's udev rules make it {made} ({said}); {runs_as(img, row, user, groups)} and needs it "
                   f"in group {row.group} with mode {row.mode:04o} (a udev rule's GROUP= and MODE=)" +
                   ("" if row.group in groups else f" and {row.group} among its groups"))
    shut = device_policy(lines, row, path)
    if shut:
        bad.append(f"{unit_said(img, row.service + '.service')}: {shut}")
    if bad:
        return FAIL, f"{row.service} cannot {VERBS[row.access].format(path)} ({row.what}): {'; '.join(bad)}"
    rules = ", ".join(dict.fromkeys(os.path.basename(f) for _, f, _ in where))
    return OK, f"{path} {row.access} ({made}{' by ' + rules if rules else ''})"


def bus_policies(img, path, seen):
    """The <policy> elements of a bus configuration and of the files it
    includes, in order, each with its file."""
    if not present(img, path) or path in seen:
        return []
    seen.add(path)
    try:
        root = ET.fromstring(text(img.file(path)))
    except ET.ParseError:
        return []
    out = []
    for el in root:
        if el.tag == "policy":
            out.append((el, path))
        elif el.tag in ("include", "includedir"):
            name = os.path.normpath(os.path.join(os.path.dirname(path), (el.text or "").strip()))
            names = [name] if el.tag == "include" else [f"{name}/{f}" for f in entries(img, name) if f.endswith(".conf")]
            for n in names:
                out += bus_policies(img, n, seen)
    return out


def bus_rule(el, name):
    """Whether an <allow> or <deny> is about every method call to name."""
    a = el.attrib
    keys = set(a) - {"log"}
    if not keys or not keys <= {"send_destination", "send_destination_prefix", "send_type"}:
        return False
    prefix = a.get("send_destination_prefix")
    return (a.get("send_type", "*") in ("*", "method_call") and a.get("send_destination", "*") in ("*", name)
            and (prefix is None or name == prefix or name.startswith(prefix + ".")))


def rule_said(el):
    return f"<{el.tag} " + " ".join(f'{k}="{v}"' for k, v in sorted(el.attrib.items())) + "/>"


def bus_row(img, acc, row, user, groups, lines, sku):
    if img.settings(row.unit) is None:
        return SKIP, f"no {row.unit} in the image"
    conf = next((c for c in DBUS_CONFS if present(img, c)), None)
    if conf is None:
        return FAIL, f"{row.service} cannot call {row.target} ({row.what}): the image has no {DBUS_CONFS[0]}"
    order = {"default": [], "group": [], "user": [], "mandatory": []}
    for el, path in bus_policies(img, conf, set()):
        a = el.attrib
        if a.get("context") in ("default", "mandatory"):
            place, who = a["context"], f"context {a['context']}"
        elif "user" in a and acc.user(a["user"]) == user:
            place, who = "user", f"user {a['user']}"
        elif "group" in a and acc.group(a["group"]) in groups:
            place, who = "group", f"group {a['group']}"
        else:
            continue
        order[place] += [(r, path, who) for r in el if r.tag in ("allow", "deny")]
    last = None
    for r, path, who in order["default"] + order["group"] + order["user"] + order["mandatory"]:
        if bus_rule(r, row.target):
            last = (r, path, who)
    if last and last[0].tag == "allow":
        return OK, f"{row.target} ({rule_said(last[0])} for {last[2]} in {last[1]})"
    said = (f"the last rule for it is {rule_said(last[0])} for {last[2]} in {last[1]}" if last
            else f"no rule of {conf} or the files it includes lets it")
    return FAIL, (f"{row.service} cannot call {row.target} ({row.what}): on the system bus {said}; it runs as {user} "
                  f"and needs <allow send_destination=\"{row.target}\"/> in a <policy user=\"{user}\"> "
                  f"({row.policy}{'' if present(img, row.policy) else ', which the image lacks'})")


KINDS = {SOCKET: socket_row, MADE: made_row, BUS: bus_row, DEVICE: device_row}


def sku_json(img):
    try:
        return json.loads(text(img.file(SKU_JSON))) if present(img, SKU_JSON) else {}
    except ValueError:
        return {}


def sku_is(sku, key, kind):
    """Whether sku.json's key is of the kind: the kind alone or with a name
    after a colon."""
    return str(sku.get(key, "")).split(":")[0] == kind


def check(root, rows=ROWS):
    """[(row, status, what was found)] of an image's root file system."""
    img = svcusers.Image(root)
    acc = Accounts(img)
    sku = sku_json(img)
    out = []
    for row in rows:
        lines = img.settings(row.service + ".service")
        if lines is None:
            status, said = SKIP, f"no {row.service}.service in the image"
        elif row.sku and not sku_is(sku, *row.sku):
            status, said = SKIP, f"sku.json's {row.sku[0]} is not {row.sku[1]} ({sku.get(row.sku[0]) or 'none'})"
        else:
            user, groups = credentials(acc, lines)
            status, said = KINDS[row.kind](img, acc, row, user, groups, lines, sku)
        out.append((row, status, said if status == FAIL else
                    f"{row.service}: {said}" if status == OK else f"{row.service}: {row.target or row.what}: {said}"))
    return out


def main(argv):
    if len(argv) != 1:
        print("usage: svcaccess.py ROOTFS", file=sys.stderr)
        return 2
    results = check(argv[0])
    for _, status, said in results:
        print(f"  {status:<4}  {said}")
    failed = sum(status == FAIL for _, status, _ in results)
    skipped = sum(status == SKIP for _, status, _ in results)
    print(f"svcaccess: {len(results) - failed - skipped} of the {len(results)} rows hold, {failed} fail, "
          f"{skipped} not for this image")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
