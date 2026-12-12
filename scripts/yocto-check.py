#!/usr/bin/env python3
"""Static checks of the Yocto layer, for CI, which builds no image
(docs/38-contributing.md): what bitbake would refuse, or silently skip.

- every recipe and append lies where its own layer's BBFILES finds it
  (meta-phone's, or meta-phone-webtest's for its QEMU append);
- every recipe has a LICENSE, and a LIC_FILES_CHKSUM unless it is an image
  or CLOSED;
- the classes inherited from this layer (phone-*) and the files a recipe
  requires beside it exist;
- the crate lists of phone-paint and phone-gui are those of their
  Cargo.lock (tools/cratesinc.py, as make yocto-src writes them);
- every Go package a recipe's GO_INSTALL names has a file besides its
  tests: go_list_packages hands go install each package by name, and go
  install refuses one of tests only (a fuzz target beside TypeScript);
- every patch in the layer says its Upstream-Status (bitbake's patch QA
  stops the build at do_patch without one);
- every patch beside a recipe is in the SRC_URI of a recipe or append
  there, and every patch they name is there: do_patch applies only what
  SRC_URI names, so a patch left out never reaches the image and nothing
  says so (a backport of ModemManager's location fixes, 39-oneplus-6t.md
  §14.30), and a name without its file stops do_fetch;
- what a recipe fetches over the network is pinned: a git repository to a
  commit (SRCREV, or SRCREV_<name>; AUTOREV is none), a download to its
  sha256sum: without it bitbake builds whatever the server has that day
  (git), or refuses at do_fetch (a download), neither of which CI sees;
- a recipe's S is where its sources unpack: a recipe of local files that
  leaves S at bitbake.conf's ${UNPACKDIR}/${BP}, which none of them makes,
  is warned of at every build, and S under WORKDIR stops it (do_qa_unpack);
- the kas files and the layer's configuration take a package's runtime
  dependencies (RDEPENDS:<package> and the like) out with :remove only:
  any other assignment sets the key a recipe's RDEPENDS:${PN}-x expands
  to, and bitbake warns at every parse that one replaces the other;
- kernels that sign their modules name the key in their configuration
  fragments, and phone-kernel.inc puts it there: the key a kernel
  generates for itself differs per build, and lockdown refused every
  module of an image whose kernel and modules the shared sstate took from
  two builds;
- the kas files have a header with a version;
- a unit that runs phone-shell kills what is left in its group when it
  stops (KillMode not process or none): the Shell's renderer left over
  keeps the display's DRM master, and the next Shell's cannot start;
- a unit that keeps the Shell's stops (ExecStopPost phone-lastboot
  shell-stopped) counts the Shell's status 143 on a stop's SIGTERM as
  clean (SuccessExitStatus): else every restart is kept as a failure and
  the next Shell says it restarted;
- the units of OFFLINE_UNITS keep their service off the network on every
  board (PrivateNetwork=yes, AF_UNIX sockets only): what one board needs
  beyond that is phone-sku's drop-in for that board (tools/sku.py);
- phone-sku fetches and uses the files tools/sku.py writes for some SKUs
  only (SKU_ONLY) under the kas overlay's variable that says they are
  there: fetched without it, do_fetch stops every other SKU's build;
- the unit running phone-shell on the display and the services it wants
  are never given up after failures (StartLimitIntervalSec=0, Restart=,
  RestartSec of a second at least): else a few quick failures leave the
  panel black, or the lock screen without its PIN, until a restart; none
  of them but the modem's own starts after the modem's chain;
- no .network file of the layer counts its link for networkd's online
  state (Unmanaged=yes or RequiredForOnline=no): the phone goes out by
  iwd's Wi-Fi and the Shell's mobile data, neither of which counts, so a
  link that counts can only hold the state at offline when it has no
  carrier, and systemd-timesyncd waits for that state (docs/28 §6.1: the
  USB console's dbg0 kept a freshly flashed 6T's clock months back);
- every long-running service of meta-phone has its place for the kernel's
  OOM killer (OOM_SCORES, docs/17 §5.6) in its OOMScoreAdjust: one left at
  0 is chosen by size beside the app in front, a large one before it; the
  upstream services it names (ModemManager, iwd, bluetoothd) get theirs
  from the layer's drop-ins, files at <unit>.service.d/<name>.conf; the
  drop-ins of RESTARTED_UPSTREAM's (bluetoothd, iwd) also start it again
  after a failure, never given up, as upstream's unit does not;
- the layer's Python compiles, and shellcheck finds no error in its shell
  scripts (warnings are printed; a script without a shebang is sourced by
  sh).

    scripts/yocto-check.py [repo]
    scripts/yocto-check.py --layer <layer> [kario]

--layer checks a BSP layer of another repository (kario-bsp's
meta-kario-*, 24-sku-framework.md §8.7.3) as it builds on kario's
meta-phone: the classes and files it requires from there, the module key
its kernel's fragments name; the checks of kario's own tree (its Go
packages, crate lists, kas files, its services' OOM places) are left out.
"""
import os
import re
import shutil
import subprocess
import sys

SHEBANG = re.compile(rb"^#!\s*\S*(?:/|env\s+)(?:sh|bash|dash|ksh)\b")


def bitbake_glob(pattern):
    return re.compile("".join("[^/]*" if c == "*" else re.escape(c) for c in pattern) + "$")


def value(text, var):
    """The value of var's assignments, continuation lines joined."""
    text = re.sub(r"\\\n", " ", text)
    return [m.group(1) for m in re.finditer(rf'^{var}\s*(?:\+|\?\?|\?|:)?=\s*"([^"]*)"', text, re.M)]


def test_only_packages(go_install, module, files):
    """The directories of the module's packages that GO_INSTALL's patterns
    match, as go list does, and that have no Go file but tests."""
    prefixes = []
    for p in go_install.split():
        p = p.replace("${GO_IMPORT}", module)
        if p == module or p.startswith(module + "/"):
            p = p[len(module):].lstrip("/")
            prefixes.append((p.removesuffix("...").rstrip("/"), p.endswith("...")))
    modules = {os.path.dirname(f) for f in files if os.path.basename(f) == "go.mod"} - {""}
    dirs = {}
    for f in files:
        d, name = os.path.split(f)
        if not name.endswith(".go"):
            continue
        parts = d.split("/") if d else []
        if any(c in ("testdata", "vendor") or c.startswith((".", "_")) for c in parts):
            continue
        if any(d == m or d.startswith(m + "/") for m in modules):
            continue
        if not any(d == p or (tree and (p == "" or d.startswith(p + "/"))) for p, tree in prefixes):
            continue
        dirs.setdefault(d, []).append(name)
    return sorted(d for d, names in dirs.items() if all(n.endswith("_test.go") for n in names))


def upstream_status(text):
    """Whether a patch's header says its Upstream-Status, as the patch QA wants."""
    return re.search(r"^Upstream-Status: *(Pending|Submitted|Accepted|Backport|Denied|Inactive-Upstream|Inappropriate)\b", text, re.M) is not None


FETCHED = re.compile(r"(git|gitsm|https?|ftp)://")
SRC_URI = re.compile(r'^SRC_URI(?::[\w-]+)*\s*(?:\+|\?\?|\?|:|\.)?=\s*"([^"]*)"', re.M)


def expander(text, pv=""):
    """Expands ${VAR} by the recipe's own assignments (continuation lines
    joined); what it does not assign is left as it is."""
    assigned = {"PV": pv, **dict(re.findall(r'^([A-Za-z_]\w*)\s*(?:\?\?|\?|:)?=\s*"([^"]*)"', text, re.M))}

    def expand(s):
        for _ in range(5):
            s = re.sub(r"\$\{(\w+)\}", lambda m: assigned.get(m.group(1), m.group(0)), s)
        return s
    return expand


def unpinned_sources(text, pv=""):
    """What a recipe's text (its requires joined) fetches over the network
    without pinning it: a git repository without a commit in SRCREV (or
    SRCREV_<name> for one with name=), a download without its sha256sum.
    Entries inline Python makes (phone_src) are left out, and so are the
    crate and Go module lists, which tools/cratesinc.py and gomodinc.py
    write with their checksums."""
    text = re.sub(r"\\\n", " ", text)
    assigned = {"PV": pv, **dict(re.findall(r'^([A-Za-z_]\w*)\s*(?:\?\?|\?|:)?=\s*"([^"]*)"', text, re.M))}
    expand = expander(text, pv)

    out = []
    for v in SRC_URI.findall(text):
        for entry in re.sub(r"\$\{@[^}]*\}", " ", v).split():
            url = expand(entry)
            scheme = FETCHED.match(url)
            if not scheme:
                continue
            name = dict(p.split("=", 1) for p in url.split(";")[1:] if "=" in p).get("name")
            where = url.split(";")[0]
            if scheme.group(1).startswith("git"):
                var = f"SRCREV_{name}" if name else "SRCREV"
                rev = assigned.get(var, "")
                if not re.fullmatch(r"[0-9a-f]{40}", rev):
                    out.append(f"{where}: no commit in {var}" + (f" (it is {rev})" if rev else ""))
            else:
                flag = f"{name}.sha256sum" if name else "sha256sum"
                if not re.search(rf'^SRC_URI\[{re.escape(flag)}\]\s*=\s*"[0-9a-f]{{64}}"', text, re.M):
                    out.append(f"{where}: no SRC_URI[{flag}]")
    return out


PATCHES = (".patch", ".diff")


def patch_gaps(recipes, patches):
    """The patches of one directory of recipes that bitbake leaves out or
    cannot find, given the texts of its recipes and appends (their requires
    joined) and the patches under it (paths from there): (those no SRC_URI
    names, those named that are not there). A name a variable the recipes
    do not assign leaves open stands for every patch it can be; a name in
    inline Python counts whatever its condition (u-boot's patches, applied
    with PHONE_UBOOT_KARIO only)."""
    text = re.sub(r"\\\n", " ", "\n".join(recipes))
    expand = expander(text)
    named = []
    for v in SRC_URI.findall(text):
        v = re.sub(r"\$\{@[^}]*\}", lambda m: " ".join(re.findall(r"file://[^\s'\"]+", m.group(0))), v)
        for entry in v.split():
            path = expand(entry).split(";")[0]
            if path.startswith("file://") and path.endswith(PATCHES):
                named.append(path.removeprefix("file://"))
    pattern = {n: re.compile("(?:.*/)?" + "[^/]*".join(map(re.escape, re.split(r"\$\{\w+\}", n))) + "$") for n in named}
    left_out = sorted(p for p in patches if not any(r.match(p) for r in pattern.values()))
    missing = sorted(n for n, r in pattern.items() if "${" not in n and not any(r.match(p) for p in patches))
    return left_out, missing


# Classes of other layers that set S themselves: meta-rauc's bundle.
SETS_S = {"bundle"}


def source_dir_problem(text, inherits=()):
    """What bitbake's do_qa_unpack says of a recipe's S, given its text (its
    requires joined) and the classes it inherits; None when nothing. S
    under WORKDIR, or ${UNPACKDIR}/git, stops the build; a recipe of local
    files (file://, inline Python's too) without S has bitbake.conf's
    ${UNPACKDIR}/${BP}, which none of them makes unless unpacked there, and
    is warned of at every build. What a download or a checkout unpacks to
    cannot be told here."""
    text = re.sub(r"\\\n", " ", text)
    s = re.findall(r'^S\s*(?:\?\?|\?|:)?=\s*"([^"]*)"', text, re.M)
    if s:
        if "${WORKDIR}" in s[-1]:
            return f'S = "{s[-1]}": S lies under UNPACKDIR now, and do_qa_unpack stops the build'
        if s[-1] == "${UNPACKDIR}/git":
            return 'S = "${UNPACKDIR}/git": bitbake.conf\'s S is the checkout now, and do_qa_unpack stops the build'
        return None
    if set(inherits) & SETS_S:
        return None
    uris = expander(text)(" ".join(SRC_URI.findall(text)))
    if "file://" not in uris or FETCHED.search(uris) or re.search(r"(?:subdir|destsuffix)=\$\{BP\}", uris):
        return None
    return ("local files and no S: S is bitbake.conf's ${UNPACKDIR}/${BP}, which none of them makes, "
            'and do_qa_unpack warns at every build (S = "${UNPACKDIR}", or where they unpack)')


RUNTIME_KEYS = ("RDEPENDS", "RRECOMMENDS", "RSUGGESTS", "RPROVIDES", "RREPLACES", "RCONFLICTS")


def package_key_assignments(text):
    """The keys of a package's runtime dependencies (RDEPENDS:<package> and
    the like) that a configuration (a kas file, the layer's conf) sets other
    than with :remove: a recipe's RDEPENDS:${PN}-x becomes that key at
    parse time, and bitbake warns at every parse that one replaces the
    other, keeping one of the two."""
    out = []
    for m in re.finditer(rf'^\s*((?:{"|".join(RUNTIME_KEYS)}):([\w.+-]+)((?::[\w-]+)*))\s*(?:\+|\?\?|\?|:|\.)?=', text, re.M):
        if m.group(2) not in ("append", "prepend", "remove") and m.group(3).split(":")[-1] != "remove":
            out.append(m.group(1))
    return out


def shell_unit_kill_mode(text):
    """A unit's KillMode when it runs phone-shell and leaves processes of
    its group running after it stops; None otherwise (systemd's default
    is control-group)."""
    if not re.search(r"^ExecStart=.*\bphone-shell\b", text, re.M):
        return None
    modes = re.findall(r"^KillMode=(\S+)", text, re.M)
    mode = modes[-1] if modes else "control-group"
    return mode if mode in ("process", "none") else None


def shell_stop_kept_unclean(text):
    """Whether a unit keeps the Shell's stops (ExecStopPost phone-lastboot
    shell-stopped) but takes the Shell's status 143 on a stop's SIGTERM for
    a failure (no 143 in SuccessExitStatus)."""
    if not re.search(r"^ExecStopPost=.*\bphone-lastboot\s+shell-stopped\b", text, re.M):
        return False
    return "143" not in " ".join(re.findall(r"^SuccessExitStatus=(.*)$", text, re.M)).split()


MODEM_UNITS = re.compile(r"^(phone-telephonyd|ModemManager|q6voiced|81voltd|rmtfs|tqftpserv|phone-qcom-[\w-]+)\.service$")


def shell_unit_modem_waits(text):
    """The units a unit running phone-shell on the display starts after
    that wait for the modem: the panel stays black until the modem's chain
    is done or fails."""
    if not re.search(r"^ExecStart=.*\bphone-shell\b.*--gui\b", text, re.M):
        return []
    after = " ".join(re.findall(r"^After=(.*)$", text, re.M)).split()
    return [u for u in after if MODEM_UNITS.match(u)]


# Units whose service needs no network on any board: phone-nfcd parses
# whatever tag is held to the phone. A board whose NFC is the kernel's
# subsystem (nfc = "netlink"), which exists only in the initial network
# namespace, gets phone-sku's drop-in phone-nfcd.service.d/netlink.conf.
OFFLINE_UNITS = ("phone-nfcd.service",)


def unit_network(text):
    """What a unit (its drop-ins appended) lets its service reach, merged as
    systemd merges the assignments: the last PrivateNetwork counts;
    RestrictAddressFamilies adds to the first list, a ~ list takes away
    from an allow list, an empty one resets. (private network namespace,
    allow, families): allow True, only those families; False, every one
    but those; None, every one."""
    private = re.findall(r"^PrivateNetwork=(.*)$", text, re.M)
    allow, families = None, set()
    for v in re.findall(r"^RestrictAddressFamilies=(.*)$", text, re.M):
        v = v.strip()
        if not v:
            allow, families = None, set()
            continue
        deny = v.startswith("~")
        names = set(v.removeprefix("~").split()) - {"none"}
        if allow is None:
            allow = not deny
        families = families | names if deny != allow else families - names
    return bool(private) and private[-1].strip().lower() in ("yes", "true", "on", "1"), allow, families


def offline_unit_problem(text):
    """What lets a unit's service reach a network: no PrivateNetwork=yes,
    or address families besides AF_UNIX; None when neither."""
    private, allow, families = unit_network(text)
    if not private:
        return "no PrivateNetwork=yes"
    if not allow:
        return "address families besides AF_UNIX: every one" + (f" but {' '.join(sorted(families))}" if families else "")
    if families - {"AF_UNIX"}:
        return f"address families besides AF_UNIX: {' '.join(sorted(families - {'AF_UNIX'}))}"
    return None


def network_online_problem(text):
    """Why a .network file's link counts for networkd's online state (its
    [Link] has neither Unmanaged=yes nor RequiredForOnline=no; the last
    assignment counts, as networkd reads them); None when it does not."""
    section, link = None, {}
    for line in text.splitlines():
        s = line.strip()
        if s.startswith("["):
            section = s
        elif section == "[Link]" and "=" in s and not s.startswith(("#", ";")):
            key, v = s.split("=", 1)
            link[key.strip()] = v.strip().lower()
    no = ("no", "false", "off", "0")
    if link.get("Unmanaged") in ("yes", "true", "on", "1") or link.get("RequiredForOnline") in no:
        return None
    return "RequiredForOnline=" + link["RequiredForOnline"] if "RequiredForOnline" in link else "no RequiredForOnline=no"


# What tools/sku.py writes into phone-sku's files for some SKUs only, with
# the variable its kas overlay sets for those.
SKU_ONLY = {"overlay.dts": "PHONE_SKU_DTB", "nfcd-netlink.conf": "PHONE_SKU_NFC_NETLINK"}


def sku_only_problems(recipe):
    """Where phone-sku fetches or uses a file of SKU_ONLY without its
    variable: do_fetch stops at it for every other SKU (a file used in a
    task outside an if on the variable fails there)."""
    out = []
    uris = " ".join(SRC_URI.findall(re.sub(r"\\\n", " ", recipe)))
    inline = re.findall(r"\$\{@[^}]*\}", uris)
    for name, var in SKU_ONLY.items():
        entry = f"file://{name}"
        if entry in re.sub(r"\$\{@[^}]*\}", " ", uris) or any(entry in e and var not in e for e in inline):
            out.append(f"fetches {name} without {var}: tools/sku.py writes it for some SKUs only, and do_fetch stops the others")
        elif not any(entry in e for e in inline):
            out.append(f"does not fetch {name}, which tools/sku.py writes where it sets {var}")
    conditions = []
    for n, line in enumerate(recipe.splitlines(), 1):
        s = line.strip()
        if re.match(r"if\b", s):
            conditions.append(s)
        elif re.match(r"fi\b", s) and conditions:
            conditions.pop()
        for name, var in SKU_ONLY.items():
            if re.search(rf"\$\{{(?:S|UNPACKDIR)\}}/{re.escape(name)}\b", s) and not any(f"${{{var}}}" in c for c in conditions):
                out.append(f"line {n} uses {name} outside an if on {var}")
    return out


def seconds(span):
    """A systemd time span (1, 1s, 500ms, 2min 30s) in seconds."""
    scale = {"": 1, "s": 1, "sec": 1, "ms": 0.001, "us": 1e-6, "m": 60, "min": 60, "h": 3600}
    return sum(float(n) * scale.get(u, 1) for n, u in re.findall(r"([\d.]+)\s*([a-z]*)", span))


def given_up(text):
    """Why systemd leaves a unit down after it failed: by default it gives
    up on one started 5 times in 10 s, for good until the phone restarts,
    and restarts one only with Restart=. One never given up waits a second
    between tries (the default 100 ms spins on a unit that fails at once)."""
    def last(key):
        found = re.findall(rf"^{key}=(.*)$", text, re.M)
        return found[-1].strip() if found else None
    out = []
    if last("StartLimitIntervalSec") not in ("0", "infinity") and last("StartLimitBurst") != "0":
        out.append("given up for good after 5 failures in 10 s (StartLimitIntervalSec=0 never does)")
    if last("Restart") in (None, "", "no"):
        out.append("not started again when it fails (no Restart=)")
    elif seconds(last("RestartSec") or "100ms") < 1:
        out.append("started again 100 ms after a failure (RestartSec=1 at least, or one failing at once spins)")
    return out


def screen_wants(units):
    """For each unit running phone-shell on the display, of units ({file
    name: text}): it and the services it wants, a socket standing for its
    service, those of the layer only."""
    out = {}
    for name, text in sorted(units.items()):
        if re.search(r"^ExecStart=.*\bphone-shell\b.*--gui\b", text, re.M):
            wants = " ".join(re.findall(r"^Wants=(.*)$", text, re.M)).split()
            out[name] = [u for u in (re.sub(r"\.socket$", ".service", w) for w in wants) if u in units]
    return out


def wanted_modem_waits(units):
    """The services the Shell on the display wants, but the modem's own,
    that start after the modem's chain: the Shell has them only once the
    modem is up (phone-smsd: the conversations); [(unit, after)]."""
    out = []
    for wanted in screen_wants(units).values():
        for u in wanted:
            if not MODEM_UNITS.match(u):
                after = " ".join(re.findall(r"^After=(.*)$", units[u], re.M)).split()
                out += [(u, a) for a in after if MODEM_UNITS.match(a)]
    return out


def screen_units_given_up(units):
    """The units the screen depends on, of units ({file name: text}), that
    systemd can leave down: a unit running phone-shell on the display (the
    panel stays black) and the services it wants (the lock screen's PIN
    goes through phone-keystored, typing through phone-imed), a socket
    standing for its service; [(unit, why)]."""
    out = []
    for name, wanted in screen_wants(units).items():
        for u in [name] + wanted:
            out += [(u, why) for why in given_up(units[u])]
    return out


# Each long-running service's place for the kernel's OOM killer (docs/17
# §5.6), against the apps' places the Shell writes (0 in front to 990): the
# screen and calls last, as the Shell; the other services after every app;
# the stand-ins for cloud servers after the apps the low-memory killer ends
# (700 and up), before those it keeps. Upstream's units get theirs from a
# drop-in of the layer (unit_drop_ins).
OOM_SCORES = {
    -900: ("phone-telephonyd.service", "phone-charger.service", "phone-factory.service", "ModemManager.service"),
    -200: ("phone-audiod.service", "phone-displayd.service", "phone-imed.service", "phone-keystored.service",
           "phone-mediad.service", "phone-nfcd.service", "phone-pushd.service", "phone-smsd.service",
           "iwd.service", "bluetooth.service"),
    500: ("phone-pushgw.service", "phone-chatsrv.service", "phone-storesrv.service"),
}
# Long-running units without a place: they run on bring-up or test boots
# only. A unit running phone-shell needs none: the Shell gives itself its
# own (shell/oomscore.go).
OOM_UNSCORED = ("phone-bringup-awake.service", "phone-gui-console.service")
# Upstream's units the layer's drop-ins start again after a failure, never
# given up: upstream's bluetooth.service has its Restart= commented out,
# iwd.service gives up after 5 failures in 10 s, 100 ms apart.
RESTARTED_UPSTREAM = ("bluetooth.service", "iwd.service")


def oom_score_problem(name, text):
    """What is wrong with a unit's OOMScoreAdjust (the last one counts)
    against its place in OOM_SCORES; None when it is right or the unit
    needs no place (a oneshot, one running phone-shell, OOM_UNSCORED)."""
    want = next((s for s, names in OOM_SCORES.items() if name in names), None)
    types = re.findall(r"^Type=(\S+)", text, re.M)
    if want is None and (types[-1:] == ["oneshot"] or name in OOM_UNSCORED
                         or re.search(r"^ExecStart=.*\bphone-shell\b", text, re.M)):
        return None
    got = [v.strip() for v in re.findall(r"^OOMScoreAdjust=(.*)$", text, re.M)]
    if want is None:
        return (f"no place for the kernel's OOM killer (OOMScoreAdjust={got[-1]})" if got else
                "no place for the kernel's OOM killer, so it stays at 0 beside the app in front") + \
            ": give it one in OOM_SCORES and docs/17 §5.6"
    if got[-1:] != [str(want)]:
        return f"OOMScoreAdjust={got[-1] if got else 'unset (0)'}, but its place in OOM_SCORES is {want} (docs/17 §5.6)"
    return None


def unit_drop_ins(files):
    """The layer's drop-ins by the unit they change, in the order systemd
    reads them (by name): the files a recipe fetches as
    file://<unit>.service.d/<name>.conf and installs under that name."""
    out = {}
    for f in sorted(files, key=os.path.basename):
        d = os.path.basename(os.path.dirname(f))
        if f.endswith(".conf") and d.endswith(".service.d"):
            out.setdefault(d.removesuffix(".d"), []).append(f)
    return out


def oom_problems(units, drop_ins):
    """oom_score_problem of each of the layer's units and of each upstream
    unit OOM_SCORES names that the layer changes by drop-ins, read after
    the unit ({unit: text}, {unit: [drop-in text]}); (name, None) for a
    name of OOM_SCORES that is neither."""
    named = {n for names in OOM_SCORES.values() for n in names}
    out = []
    for u in sorted(units.keys() | (drop_ins.keys() & named)):
        problem = oom_score_problem(u, units.get(u, "") + "".join(drop_ins.get(u, ())))
        if problem:
            out.append((u, problem))
    return out + [(u, None) for u in sorted(named - units.keys() - drop_ins.keys())]


def upstream_given_up(drop_ins):
    """given_up of each unit of RESTARTED_UPSTREAM by its drop-ins alone
    ({unit: [drop-in text]}): what upstream's unit says is not counted on."""
    return [(u, why) for u in RESTARTED_UPSTREAM for why in given_up("".join(drop_ins.get(u, ())))]


def drop_in_unused(path, recipes):
    """A drop-in (unit_drop_ins) that none of the recipes beside its files/
    directory fetches and installs under its name, so it never reaches the
    image ([recipe text])."""
    rel = "/".join(path.split("/")[-2:])
    return not any(f"file://{rel}" in r and "${systemd_system_unitdir}/" + rel in r for r in recipes)


def oom_score_astray(path, text):
    """A configuration file that sets OOMScoreAdjust outside a
    <unit>.service.d directory, which no unit's check reads."""
    return (path.endswith(".conf") and not os.path.dirname(path).endswith(".service.d")
            and re.search(r"^OOMScoreAdjust=", text, re.M) is not None)


AUTOGENERATED_KEY = "certs/signing_key.pem"


def module_key_problems(fragments, inc):
    """What is wrong with the key kernels sign their modules with, given the
    kernel configuration fragments ({name: text}) and phone-kernel.inc: the
    key the kernel generates for itself differs from build to build, and the
    shared sstate then pairs one build's kernel with another's modules,
    which lockdown refuses; a key the include does not put in place fails
    the build later."""
    signing = sorted(n for n, t in fragments.items() if re.search(r"^CONFIG_MODULE_SIG=y$", t, re.M))
    if not signing:
        return []
    keys = {}
    for n, t in fragments.items():
        for k in re.findall(r'^CONFIG_MODULE_SIG_KEY="([^"]*)"$', t, re.M):
            keys.setdefault(k, []).append(n)
    if not keys:
        return [f"{', '.join(signing)} sign modules with the key the kernel generates in each build "
                f"(no CONFIG_MODULE_SIG_KEY): the shared sstate can pair one build's kernel with another's modules"]
    out = []
    for k, names in sorted(keys.items()):
        if k == AUTOGENERATED_KEY:
            out.append(f"{', '.join(names)}: CONFIG_MODULE_SIG_KEY is {k}, the key the kernel generates in each build")
        elif k not in inc:
            out.append(f"{', '.join(names)}: CONFIG_MODULE_SIG_KEY is {k}, which phone-kernel.inc does not put in place")
    return out


def unhashed_keys(text):
    """The files of the build directory's key set (PHONE_OTA_KEYS, its own in
    each build directory) a task lists in file-checksums as False, also
    through variables the text assigns (abl-kario's PHONE_AVB_PUBKEY): bitbake
    hashes only the entries marked True, so the shared sstate can hand this
    build directory what another built with its keys (r118's U-Boot trusted
    another build directory's AVB key). A variable named *_KEY is a private
    key, which may be a token's URI and not a file: it stays unexpanded (its
    public half is the one to hash)."""
    text = text.replace("\\\n", " ")
    expand = expander(re.sub(r"^(?:PHONE_OTA_KEYS|\w+_KEY)\s*(?:\?\?|\?|:)?=.*$", "", text, flags=re.M))
    out = []
    for line in re.findall(r"^\S+\[file-checksums\].*$", text, re.M):
        for path in re.findall(r"PHONE_OTA_KEYS(?:\}|'\)\s*\+\s*')(/[^\s:'\"]*):False", expand(line)):
            out.append(f"PHONE_OTA_KEYS{path} is in file-checksums as False, which bitbake does not hash: "
                       f"the shared sstate can hand this build directory what another built with its keys")
    return out


KARIO = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def layer_globs(layer):
    """The patterns of a layer's BBFILES and BBFILES_DYNAMIC, relative to
    the layer."""
    conf = open(os.path.join(layer, "conf", "layer.conf"), encoding="utf-8").read()
    globs = []
    for v in value(conf, "BBFILES") + value(conf, "BBFILES_DYNAMIC"):
        for item in v.split():
            item = item.split(":", 1)[1] if ":" in item.split("/", 1)[0] else item
            globs.append(bitbake_glob(item.replace("${LAYERDIR}/", "")))
    return globs


def unparsed(repo, files, layer):
    """The recipes and appends among files (paths in repo) that their
    layer's BBFILES does not find: their layer is the nearest directory
    above them with a conf/layer.conf (yocto/meta-phone-webtest's QEMU
    append is not meta-phone's), or layer."""
    globs, out = {}, []
    for f in files:
        if not f.endswith((".bb", ".bbappend")):
            continue
        own = os.path.dirname(os.path.join(repo, f))
        while own.startswith(repo + os.sep) and not os.path.isfile(os.path.join(own, "conf", "layer.conf")):
            own = os.path.dirname(own)
        if not os.path.isfile(os.path.join(own, "conf", "layer.conf")):
            own = layer
        if own not in globs:
            globs[own] = layer_globs(own)
        if not any(g.match(os.path.relpath(os.path.join(repo, f), own)) for g in globs[own]):
            out.append(f)
    return out


def tracked(repo, sub):
    """What a commit of the tree would hold under sub: files not added yet
    are checked too."""
    return [f for f in subprocess.run(["git", "-C", repo, "ls-files", "--cached", "--others", "--exclude-standard", sub],
                                      capture_output=True, text=True, check=True).stdout.split()
            if os.path.exists(os.path.join(repo, f))]


def main(argv):
    if argv[:1] == ["--layer"] and len(argv) in (2, 3):
        layer = os.path.abspath(argv[1])
        kario = os.path.abspath(argv[2]) if len(argv) == 3 else KARIO
        if not os.path.isfile(os.path.join(layer, "conf", "layer.conf")):
            print(f"yocto-check: {layer} is no Yocto layer (no conf/layer.conf)", file=sys.stderr)
            return 2
        repo = subprocess.run(["git", "-C", layer, "rev-parse", "--show-toplevel"],
                              capture_output=True, text=True, check=True).stdout.strip()
        files = tracked(repo, os.path.relpath(layer, repo))
    elif len(argv) <= 1 and argv[:1] != ["--layer"]:
        repo = argv[0] if argv else KARIO
        kario = None
        layer = os.path.join(repo, "yocto", "meta-phone")
        files = tracked(repo, "yocto")
    else:
        print(__doc__.strip(), file=sys.stderr)
        return 2
    # meta-phone, under a BSP layer: BBPATH finds what it requires there.
    phone = os.path.join(kario, "yocto", "meta-phone") if kario else layer
    bad = []
    missing = set(unparsed(repo, files, layer))
    classes = {os.path.splitext(os.path.basename(f))[0] for f in files if f.endswith(".bbclass")}
    if kario:
        classes |= {os.path.splitext(c)[0] for c in os.listdir(os.path.join(phone, "classes-recipe")) if c.endswith(".bbclass")}
        module = None
    else:
        module = re.search(r"^module\s+(\S+)", open(os.path.join(repo, "go.mod"), encoding="utf-8").read(), re.M).group(1)
    tree = None
    recipes = 0
    recipe_dirs = {}
    for f in files:
        name = os.path.basename(f)
        if f.endswith((".bb", ".bbappend")):
            recipes += 1
            if f in missing:
                bad.append(f"{f}: not where layer.conf's BBFILES looks, so bitbake never parses it")
        if not f.endswith((".bb", ".bbappend", ".bbclass", ".inc")):
            continue
        text = open(os.path.join(repo, f), encoding="utf-8").read()
        bpn = name.split("_")[0].removesuffix(".bb")
        for req in re.findall(r"^require\s+(\S+)", text, re.M):
            req = req.replace("${BPN}", bpn).replace("${PN}", bpn)
            if "$" in req or ("/" in req and not kario):
                continue
            if "/" in req:
                paths = [p for p in (os.path.join(layer, req), os.path.join(phone, req)) if os.path.exists(p)]
                if paths:
                    text += "\n" + open(paths[0], encoding="utf-8").read()
                else:
                    bad.append(f"{f}: requires {req}, which neither the layer nor meta-phone has")
                continue
            path = os.path.join(repo, os.path.dirname(f), req)
            if os.path.exists(path):
                text += "\n" + open(path, encoding="utf-8").read()
            else:
                bad.append(f"{f}: requires {req}, which is not beside it")
        inherits = set(" ".join(re.findall(r"^inherit\s+(.+)$", text, re.M)).split())
        for p in unhashed_keys(text):
            bad.append(f"{f}: {p}")
        for c in sorted(inherits):
            if c.startswith("phone-") and c not in classes:
                bad.append(f"{f}: inherits {c}, which has no {c}.bbclass in the layer")
        if f.endswith((".bb", ".bbappend")):
            recipe_dirs.setdefault(os.path.dirname(f), []).append(text)
            pv = name.removesuffix(".bb").split("_")[1] if "_" in name and f.endswith(".bb") else ""
            for p in unpinned_sources(text, pv):
                bad.append(f"{f}: {p}")
        if f.endswith(".bb"):
            lic = value(text, "LICENSE")
            if not lic:
                bad.append(f"{f}: no LICENSE")
            elif lic[0] != "CLOSED" and not inherits & {"image", "core-image"} and not value(text, "LIC_FILES_CHKSUM"):
                bad.append(f"{f}: LICENSE {lic[0]} without LIC_FILES_CHKSUM")
            problem = source_dir_problem(text, inherits)
            if problem:
                bad.append(f"{f}: {problem}")
            if bpn == "phone-sku":
                for p in sku_only_problems(text):
                    bad.append(f"{f}: {p}")
            if module and value(text, "GO_IMPORT") == [module]:
                if tree is None:
                    tree = [p for p in subprocess.run(
                        ["git", "-C", repo, "ls-files", "--cached", "--others", "--exclude-standard"],
                        capture_output=True, text=True, check=True).stdout.split()
                        if os.path.exists(os.path.join(repo, p))]
                for d in test_only_packages(" ".join(value(text, "GO_INSTALL")), module, tree):
                    bad.append(f"{f}: GO_INSTALL names {d}, which has only tests, and go install "
                               "refuses it (give the package a file that is not a test)")
    patches = {}
    for f in files:
        if f.endswith(PATCHES):
            d = os.path.dirname(f)
            while d and d not in recipe_dirs:
                d = os.path.dirname(d)
            if d:
                patches.setdefault(d, []).append(os.path.relpath(f, d))
            else:
                bad.append(f"{f}: no recipe in a directory above it, so nothing applies it")
    for d, texts in sorted(recipe_dirs.items()):
        left_out, missing = patch_gaps(texts, patches.get(d, []))
        for p in left_out:
            bad.append(f"{d}/{p}: in no SRC_URI of the recipes beside it, so do_patch never applies it")
        for p in missing:
            bad.append(f"{d}: SRC_URI names {p}, which is not there (do_fetch stops)")
    kernel = os.path.relpath(os.path.join(layer, "recipes-kernel", "linux"), repo) + "/"
    fragments = {os.path.basename(f): open(os.path.join(repo, f), encoding="utf-8").read()
                 for f in files if f.startswith(kernel + "files/") and f.endswith(".cfg")}
    phone_kernel = os.path.join(phone, "recipes-kernel", "linux")
    if kario:
        for c in os.listdir(os.path.join(phone_kernel, "files")):
            if c.endswith(".cfg"):
                fragments.setdefault(c, open(os.path.join(phone_kernel, "files", c), encoding="utf-8").read())
    inc = open(os.path.join(phone_kernel, "phone-kernel.inc"), encoding="utf-8").read()
    for p in module_key_problems(fragments, inc):
        bad.append(f"{kernel}files/{p}")
    for crate in () if kario else ("paint", "gui"):
        inc = f"yocto/meta-phone/recipes-phone/phone-{crate}/phone-{crate}-crates.inc"
        want = subprocess.run([sys.executable, "tools/cratesinc.py", f"{crate}/Cargo.lock"], cwd=repo,
                              capture_output=True, text=True, check=True).stdout
        if open(os.path.join(repo, inc), encoding="utf-8").read() != want:
            bad.append(f"{inc}: not the crates of {crate}/Cargo.lock (python3 tools/cratesinc.py "
                       f"{crate}/Cargo.lock > {inc}, or make yocto-src)")
    for f in files:
        if f.startswith("yocto/kas/") and f.endswith(".yml"):
            if not re.search(r"^header:\s*\n\s+version:\s*\d+", open(os.path.join(repo, f), encoding="utf-8").read(), re.M):
                bad.append(f"{f}: no header with a version")
        conf_dir = os.path.relpath(os.path.join(layer, "conf"), repo) + "/"
        if (f.startswith("yocto/kas/") and f.endswith(".yml")) or (f.startswith(conf_dir) and f.endswith(".conf")):
            for key in package_key_assignments(open(os.path.join(repo, f), encoding="utf-8").read()):
                bad.append(f"{f}: {key}: a recipe's {key.split(':')[0]}:${{PN}}... expands to this key, and bitbake warns at "
                           "every parse that one replaces the other (take values out with :remove, add them in a bbappend)")
        if f.endswith(".patch") and not upstream_status(open(os.path.join(repo, f), encoding="utf-8", errors="replace").read()):
            bad.append(f"{f}: no Upstream-Status line (do_patch's QA stops the build)")
        if f.endswith(".service"):
            mode = shell_unit_kill_mode(open(os.path.join(repo, f), encoding="utf-8").read())
            if mode:
                bad.append(f"{f}: KillMode={mode} leaves the Shell's renderer running after the Shell, holding the display "
                           "(KillMode=mixed: the Shell alone is signalled and ends its apps, what is left is killed)")
            if shell_stop_kept_unclean(open(os.path.join(repo, f), encoding="utf-8").read()):
                bad.append(f"{f}: keeps the Shell's stops without SuccessExitStatus=143: the Shell ends with 143 on a stop's "
                           "SIGTERM, so every restart is kept as a failure and the next Shell says it restarted (docs/17 §5.2)")
            for u in shell_unit_modem_waits(open(os.path.join(repo, f), encoding="utf-8").read()):
                bad.append(f"{f}: After={u} keeps the screen black until the modem is up (Wants= alone: "
                           "the Shell connects whenever the service comes, docs/39 §16.13)")
        if f.endswith(".network"):
            problem = network_online_problem(open(os.path.join(repo, f), encoding="utf-8").read())
            if problem:
                bad.append(f"{f}: {problem}: networkd counts the link for its online state, offline while it has no carrier, "
                           "and systemd-timesyncd waits for that state (docs/28 §6.1)")
        if os.path.basename(f) in OFFLINE_UNITS:
            problem = offline_unit_problem(open(os.path.join(repo, f), encoding="utf-8").read())
            if problem:
                bad.append(f"{f}: {problem}: every board's service would reach the network; what one board needs "
                           "goes into phone-sku's drop-in for it (tools/sku.py)")
        if f.endswith(".py"):
            try:
                compile(open(os.path.join(repo, f), encoding="utf-8").read(), f, "exec")
            except SyntaxError as e:
                bad.append(f"{f}:{e.lineno}: {e.msg}")
    if not kario:
        for unit in OFFLINE_UNITS:
            if not any(os.path.basename(f) == unit for f in files):
                bad.append(f"yocto: no {unit}, which OFFLINE_UNITS names")
    unit_files = {os.path.basename(f): f for f in files if f.endswith(".service")}
    units = {n: open(os.path.join(repo, f), encoding="utf-8").read() for n, f in unit_files.items()}
    for u, why in screen_units_given_up(units):
        bad.append(f"{unit_files[u]}: {why}: the Shell on the screen goes without it until the phone restarts (docs/39 §16.13)")
    for u, a in wanted_modem_waits(units):
        bad.append(f"{unit_files[u]}: After={a}: the Shell on the screen wants it and has it only once the modem is up "
                   "(it connects to telephonyd whenever that comes, docs/39 §16.13)")
    if not kario:
        drop_ins = unit_drop_ins(files)
        texts = {u: [open(os.path.join(repo, f), encoding="utf-8").read() for f in fs] for u, fs in drop_ins.items()}
        for u, problem in oom_problems(units, texts):
            if problem:
                bad.append(f"{unit_files.get(u) or drop_ins[u][-1]}: {problem}")
            else:
                bad.append(f"yocto: no {u} nor a drop-in {u}.d/<name>.conf, which OOM_SCORES names")
        for u, why in upstream_given_up(texts):
            bad.append(f"{(drop_ins.get(u) or [u + '.d'])[-1]}: {why}: once ended, the phone goes without it until it "
                       "restarts (RESTARTED_UPSTREAM, docs/17 §5.6)")
        for f in (f for fs in drop_ins.values() for f in fs):
            here = os.path.dirname(os.path.dirname(os.path.dirname(f)))
            beside = [open(os.path.join(repo, r), encoding="utf-8").read() for r in files
                      if os.path.dirname(r) == here and r.endswith((".bb", ".bbappend"))]
            if drop_in_unused(f, beside):
                bad.append(f"{f}: no recipe beside it fetches it and installs it as "
                           "${systemd_system_unitdir}/" + "/".join(f.split("/")[-2:]))
        for f in files:
            if f.endswith(".conf") and oom_score_astray(f, open(os.path.join(repo, f), encoding="utf-8").read()):
                bad.append(f"{f}: sets OOMScoreAdjust, but not as a drop-in yocto-check reads with its unit "
                           "(fetch it as file://<unit>.service.d/<name>.conf)")
    scripts = []
    for f in files:
        with open(os.path.join(repo, f), "rb") as fh:
            head = fh.read(128)
        if f.endswith(".sh") or SHEBANG.match(head):
            scripts.append((f, head.startswith(b"#!")))
    if shutil.which("shellcheck") is None:
        print(f"yocto-check: no shellcheck here: {len(scripts)} shell scripts not checked")
    else:
        for f, shebang in scripts:
            args = ["shellcheck", "--format=gcc"] + ([] if shebang else ["--shell=sh"]) + [f]
            warn = subprocess.run(args + ["--severity=warning"], cwd=repo, capture_output=True, text=True)
            for line in warn.stdout.splitlines():
                print("yocto-check: shellcheck:", line)
            if subprocess.run(args + ["--severity=error"], cwd=repo, capture_output=True).returncode != 0:
                bad.append(f"{f}: shellcheck finds errors")
    for b in bad:
        print("yocto-check:", b)
    print(f"yocto-check: {recipes} recipes and appends, {len(bad)} problems")
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
