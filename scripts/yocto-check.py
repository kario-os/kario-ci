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
- every package of a recipe that builds Go programs (inherits go or
  go-mod, itself or through a class of the layer) that takes one of
  them (by the name go install gives it, or where do_install puts it) or
  anything in ${bindir}, ${sbindir} or ${libexecdir} has ldflags in its
  INSANE_SKIP, but ${PN} and bitbake.conf's (GO_UNSPLIT): go.bbclass
  skips that QA check for ${PN} alone, and do_package_qa stopped every
  image with Feiqian on feiqian-applets, a Go program without GNU_HASH
  (2026-12-20); a package list or FILES Python makes is warned of;
- every patch in the layer says its Upstream-Status (bitbake's patch QA
  stops the build at do_patch without one);
- every patch beside a recipe is in the SRC_URI of a recipe or append
  there, and every patch they name is there: do_patch applies only what
  SRC_URI names, so a patch left out never reaches the image and nothing
  says so (a backport of ModemManager's location fixes, 47-6t-checklist-part1.md
  §14.30), and a name without its file stops do_fetch;
- what a recipe fetches over the network is pinned: a git repository to a
  commit (SRCREV, or SRCREV_<name>; AUTOREV is none), a download to its
  sha256sum: without it bitbake builds whatever the server has that day
  (git), or refuses at do_fetch (a download), neither of which CI sees;
- a file of the tree that stands for one a recipe fetches (FETCHED_COPIES:
  paint/testdata's Noto Emoji, which phone-paint's tests draw with) is
  that file, its sha256 the recipe's SRC_URI[<name>.sha256sum]: the tests
  would otherwise pass on another font than the image's;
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
- the units of OFFLINE_UNITS keep their service off the network and
  without capabilities on every board (PrivateNetwork=yes, AF_UNIX
  sockets only, an empty bounding set), and no recipe or file of the
  layer gives them a drop-in: what one board needs beyond that is a
  helper phone-sku enables for that board alone (SKU_ENABLED; the 6T's
  drop-in gave phone-nfcd the host's network and CAP_NET_ADMIN until
  2026-12-23);
- phone-sku fetches and uses the files tools/sku.py writes for some SKUs
  only (SKU_ONLY) under the kas overlay's variable that says they are
  there: fetched without it, do_fetch stops every other SKU's build; it
  enables the units of SKU_ENABLED under their variable alone, and no
  recipe enables them for every SKU (SYSTEMD_SERVICE);
- the unit running phone-shell on the display and the services it wants
  are never given up after failures (StartLimitIntervalSec=0, Restart=,
  RestartSec of a second at least): else a few quick failures leave the
  panel black, or the lock screen without its PIN, until a restart; none
  of them but the modem's own starts after the modem's chain; nor is any
  other long-running service of meta-phone (its place in OOM_SCORES):
  phone-nfcd given up after a few crashes on a tag left the phone without
  NFC until a restart; but those PER_CONNECTION names with why, never
  started again (an instance of an Accept=yes socket started again gets
  the same connection);
- the units whose program has systemd count its restarts from naught
  again once it has run a minute (RESTARTS_RESET: the Shell's,
  telephonyd's, nfcd's) let that message through (NotifyAccess=main, or what makes
  it the default): systemd ignores RESTART_RESET=1 from a service it takes
  no message from, and RestartSteps= keeps every restart after a few
  crashes in a boot at its longest, however far apart;
- a unit without the default dependencies that needs a directory a
  factory reset empties (WIPED) mounted is ordered after phone-wipe.service:
  phone-lastboot writing under /var/lib/phone while the wipe's rm -rf
  empties it could fail the wipe, the phone starting with its data half
  gone until the next boot tried again;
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
  drop-ins of RESTARTED_UPSTREAM's (bluetoothd, iwd, ModemManager) also
  start it again after a failure, never given up, as upstream's unit does
  not;
- a service's stop waits less than systemd's own 90 s for it to end after
  SIGTERM (DefaultTimeoutStopSec, in a system.conf.d drop-in a recipe of
  the layer installs), no unit of the layer, with its drop-ins, longer
  than STOP_MAX, and upstream's units of UPSTREAM_STOPS (ModemManager,
  bluetoothd) more than their own stop takes, by the layer's drop-ins: a
  power-off or a restart waited 90 s for any one service that ignored
  SIGTERM, and a shorter default kills those two while they power their
  hardware down (docs/11 §5);
- no service leaves a core file: a system.conf.d drop-in of the layer
  sets DefaultLimitCORE=0, and no unit of the layer, nor upstream's by the
  layer's drop-ins, a LimitCORE= above it: a core is the process's memory
  (telephonyd's numbers and messages, iwd's Wi-Fi passwords), and the image
  has nothing that collects or removes one (docs/17 §5.6);
- the journal's files stay at 8M at most (RuntimeMaxFileSize, in a
  journald.conf.d drop-in a recipe of the layer installs): journald gives
  one of 8M its whole size as it starts it and grows a larger one while
  journalctl reads it, and systemd 259's journalctl takes a file grown
  since it looked at its size for a truncated one and leaves it out
  (docs/40 §13.8);
- the unit running phone-shell on the display and every long-running
  service of meta-phone OOM_SCORES places after every app have systemd's
  watchdog (a WatchdogSec of a minute at least, TimeoutAbortSec, a
  Restart= after it), charger mode's screen and factory mode's test
  runner too, but those UNWATCHED names with why (the HAL host, the
  camera helper's instances): one held
  up, by a deadlock or a call into the TEE that never returns, stays so,
  its socket taking requests nobody answers, until the phone restarts;
- no long-running service of meta-phone (OOM_SCORES; upstream's by the
  layer's drop-ins) reaches keystore/ (the device key, the lock screen
  PIN's files) or factory/ (the device's certificate, the trust root) in
  /var/lib/phone, but KEYS_REACHED's (keystored, factory mode); those of
  FACTORY_READERS read factory/ but its development CA's keys and write
  only their own directories in it; nor does one write /var/lib/phone as
  a whole, but STATE_WRITERS', each with what it writes there: phone-smsd,
  phone-imed and phone-nfcd, which parse what the network, the keys and
  the tags in reach bring, could write the device key until 2026-12-14
  (docs/17 §5.7); and whatever a unit hides, or makes read-only or
  writable, under /var/lib/phone or /run/phone is made before it starts
  (the layer's tmpfiles.d, the unit's StateDirectory=), else systemd
  fails its start, again and again until something makes it;
- every long-running service of meta-phone (OOM_SCORES; upstream's by the
  layer's drop-ins) runs as a user of its own, but those ROOT_SERVICES
  names with why, and never as a dynamic one (DynamicUser=: dbus-daemon
  refuses those, no other unit can join its group, and its number is not
  kept); a user one of the layer's recipes adds with a number of
  SERVICE_IDS, its state directories given to it whole at boot by the
  layer's tmpfiles.d (Z: an image from before StateDirectory= that the
  phone went back to leaves root's files under a top systemd takes for
  handed over); and every user and group the layer adds has a fixed
  number, none twice, none of the camera helper's or the apps' (9900 on):
  what they own in /var/lib/phone outlives the image (docs/17 §5.8); and
  phone-nfcd's udev rules give its group the raw NCI node every board of
  sku/boards names (nfc = "nci:/dev/<node>"), which root opened before;
- phone-telephonyd, a user of its own, keeps its socket and the emergency
  numbers ModemManager allows off the network (--socket,
  --emergency-file) in its runtime directory, kept while it restarts
  and searchable by all (ModemManager, root without CAP_DAC_OVERRIDE,
  reads the numbers), not in /run/phone, which is root's; ModemManager's
  MM_EMERGENCY_NUMBERS_FILE is that file (else, off the network, it
  refuses the country's numbers), and the layer's tmpfiles.d links
  /run/phone/telephonyd.sock, the name its clients dial, to that socket;
- every other long-running service of meta-phone with a user of its own
  that serves in /run/phone (--run-dir: phone-<name> on <name>.sock) has a
  socket unit of the layer listen there for it and starts after it, and
  none makes a socket of its own there (--socket; in its runtime directory
  instead): /run/phone is root's (phone-displayd and phone-pushd made
  their sockets themselves as root until 2026-12-15, phone-hal-bridge
  until 2026-12-16);
- every long-running service of meta-phone with a user of its own that
  opens a device of the HAL host's binderfs (/dev/binderfs, under
  /run/phone/hal until 2026-12-17, where phone-sandbox's helpers do not
  reach) is of the phone-hal group, and
  phone-hal-servicemanager's unit makes that device and gives it to the
  group as root before it starts (ExecStartPre=+): binderfs makes its
  devices root's and 0600, takes no owner or mode at the mount and tells
  udev nothing of them, and binder-control is root's alone (the HAL host's
  three services ran as root until 2026-12-16);
- a socket unit of the layer that lets others than root connect
  (SocketUser=, a SocketMode= with the group's or the others' write,
  systemd's 0666 when none is set, an abstract socket) is answered by one
  of kario's Go programs that looks at who is calling (wire.ServeGated,
  which reads each connection's SO_PEERCRED; wire.PeerOfFile in one
  started for a connection), or by one of PEER_CHECKED, kario's programs
  in C whose source reads SO_PEERCRED: else each of them may call
  whatever root may (keystored's socket lets phone-pushd's group in, for
  the push identity's attestation alone, since 2026-12-15;
  phone-camerad.socket phone-mediad's, for the camera's helper;
  phone-decoders.socket phone-decoders', phone-audiod's and
  phone-mediad's, for a decoder; phone-hal-radio.socket telephonyd's
  user, for the radio HAL);
- every long-running service of meta-phone with a user of its own keeps
  in its bounding set what AmbientCapabilities= gives it alone
  (CapabilityBoundingSet=), and has the kernel's tunables and helpers
  (core_pattern, modprobe) read-only (ProtectKernelTunables=yes: /proc/sys,
  and all of /sys only with PrivateNetwork=yes, so /sys/kernel by
  ReadOnlyPaths= without it; those TUNABLES_KEPT names with why, /proc/sys
  and /sys/kernel by ReadOnlyPaths=), no writable path reopening them: a
  program it runs that has file capabilities took up the rest, and file
  permissions alone kept phone-audiod and phone-displayd from what the
  kernel runs outside every sandbox until 2026-12-15, and phone-audiod,
  phone-telephonyd, phone-mediad and phone-pushd from /sys/kernel until
  2026-12-16;
- every long-running service of meta-phone with a user of its own gains
  nothing by a setuid program (NoNewPrivileges=yes), makes or joins no
  namespace (RestrictNamespaces=yes) and makes the native architecture's
  system calls alone, those of an allow list (SystemCallFilter=) of
  @system-service and what SYSCALLS_BEYOND gives it with why
  (phone-sandbox's @sandbox); every service of the layer with a user of
  its own has an allow list of address families
  (RestrictAddressFamilies=), AF_UNIX alone but what NETWORK_USERS gives
  it with why; and a unit or a drop-in of the layer that gives
  CAP_NET_ADMIN closes the devices (DevicePolicy=closed): a
  setuid-root program phone-audiod or phone-telephonyd ran had uid 0,
  which keystored takes for root, and none of them had a system call
  filter, until 2026-12-16 (docs/17 §5.8);
- the root instances of SANDBOX_STARTERS, which start a helper through
  phone-sandbox (phone-camerad@'s), make the native architecture's system
  calls alone, make or join the namespaces the Cloneflags of the Go
  package it names make for the helper and no other
  (RestrictNamespaces=), and make sockets of the families it gives them
  with why alone (RestrictAddressFamilies=); the helper keeps all three
  under phone-sandbox's own filter: phone-camerad@'s had none of them
  until 2026-12-16 (docs/17 §5.8);
- every long-running unit running one of kario's Go programs (cmd/ and
  kario-system's table) sets GODEBUG=disablethp=1 (docs/11 §5), but
  phone-shell's, which turns huge pages off itself: phone-charger ran
  without it until 2026-12-13;
- a unit's or drop-in's ConditionPathExists on /usr/share/phone/services/<x>
  names a mark meta-phone's phone-services leaves for a service
  services.env names: on one it never leaves, a stand-in that skips itself
  for the product's own server always starts (Hongyan's did before
  phone-services left services/messaging);
- what the layer's files/ hold that the image runs (scripts, the
  initramfs' sourced files, units) calls head as the image's busybox takes
  it, -n N: oe-core's defconfig leaves FEATURE_FANCY_HEAD and INCLUDE_SUSv2
  out, so head -30 is an invalid option there and what the line was to
  print is lost (a failed fd store check's status in selftest-boot.sh, a
  failed cloud test's screen, until 2026-12-16);
- the layer's Python compiles, and shellcheck finds no error in its shell
  scripts (warnings are printed; a script without a shebang is sourced by
  sh).

    scripts/yocto-check.py [repo]
    scripts/yocto-check.py --layer <layer> [kario]

--layer checks a BSP layer of another repository (kario-bsp's
meta-kario-*, 24-sku-framework.md §8.7.3) as it builds on kario's
meta-phone: the classes and files it requires from there, the module key
its kernel's fragments name, the service marks its units' conditions
name, its files' calls of head, its Go programs' packages' INSANE_SKIP
(the programs of a pattern with ... from go.mod's module of the layer's
repository); the checks of kario's own tree (its Go
packages, crate lists, kas files, its services' OOM places, watchdogs and
huge pages) are left out.
"""
import fnmatch
import hashlib
import os
import re
import shutil
import subprocess
import sys
import tomllib

SHEBANG = re.compile(rb"^#!\s*\S*(?:/|env\s+)(?:sh|bash|dash|ksh)\b")


def bitbake_glob(pattern):
    return re.compile("".join("[^/]*" if c == "*" else re.escape(c) for c in pattern) + "$")


def value(text, var):
    """The value of var's assignments, continuation lines joined."""
    text = re.sub(r"\\\n", " ", text)
    return [m.group(1) for m in re.finditer(rf'^{var}\s*(?:\+|\?\?|\?|:)?=\s*"([^"]*)"', text, re.M)]


def go_package_dirs(go_install, module, files):
    """{directory: its Go files} of the module's packages that GO_INSTALL's
    patterns match, as go list does, given the paths of its tree."""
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
    return dirs


def test_only_packages(go_install, module, files):
    """The directories of the module's packages that GO_INSTALL's patterns
    match, as go list does, and that have no Go file but tests."""
    return sorted(d for d, names in go_package_dirs(go_install, module, files).items()
                  if all(n.endswith("_test.go") for n in names))


# The classes that build Go programs; go.bbclass skips the ldflags QA check
# for ${PN} alone, as the Go linker sets its own flags.
GO_CLASSES = {"go", "go-mod"}
# bitbake.conf's packages of every recipe that take none of its programs.
GO_UNSPLIT = ("-dev", "-dbg", "-src", "-ptest", "-staticdev")
BIN_DIRS = ("${bindir}", "${sbindir}", "${libexecdir}")


def go_binaries(go_install, module, files, read):
    """The names go install gives the programs of GO_INSTALL (its patterns
    expanded), and the patterns with ... it cannot list: those of a module
    other than module, whose tree's paths files holds (read gives a
    file's text)."""
    names, unlisted = set(), []
    for p in go_install.split():
        if not p.endswith("..."):
            names.add(p.rstrip("/").rsplit("/", 1)[-1])
        elif module and (p == module + "/..." or p.startswith(module + "/")):
            for d, gofiles in go_package_dirs(p, module, files).items():
                if any(not n.endswith("_test.go") and re.search(r"^package\s+main\b", read(f"{d}/{n}" if d else n), re.M)
                       for n in gofiles):
                    names.add(os.path.basename(d) or module.rsplit("/", 1)[-1])
        else:
            unlisted.append(p)
    return names, unlisted


def inherited(inherits, classes):
    """The classes of inherits and those they inherit in turn, by the texts
    of the classes ({name: text}) at hand."""
    seen, todo = set(), list(inherits)
    while todo:
        c = todo.pop()
        if c not in seen:
            seen.add(c)
            todo += " ".join(re.findall(r"^inherit\s+(.+)$", classes.get(c, ""), re.M)).split()
    return seen


def inline_python(s):
    """s without its inline Python (${@...}, its braces counted), and the
    Python's texts."""
    out, parts, i = "", [], 0
    while (j := s.find("${@", i)) >= 0:
        depth, k = 1, j + 3
        while k < len(s) and depth:
            depth += {"{": 1, "}": -1}.get(s[k], 0)
            k += 1
        out += s[i:j] + " "
        parts.append(s[j + 3:k - 1])
        i = k
    return out + s[i:], parts


def keyed(text, var):
    """[(the overrides after var, value)] of var's assignments, continuation
    lines joined: [(":${PN}-x:append", "...")] for FILES:${PN}-x:append."""
    text = re.sub(r"\\\n", " ", text)
    return re.findall(rf'^{var}((?::[\w${{}}.+-]+)*)\s*(?:\+|\?\?|\?|:|\.)?=(?:\+|\.)?\s*"([^"]*)"', text, re.M)


def go_split_packages(text, pn, binaries):
    """The packages of a recipe that builds Go programs that do_package_qa's
    ldflags check stops, given its text (its requires and appends joined),
    its PN and the names of GO_INSTALL's programs: [(the package as the
    recipe names it, its name, the entry of its FILES that takes one of the
    programs, by its name or where do_install puts it from
    ${B}/${GO_BUILD_BINDIR}, or anything in BIN_DIRS)] for each package but
    ${PN} and GO_UNSPLIT's without ldflags in its INSANE_SKIP; and what it
    cannot tell (a package list or FILES Python makes)."""
    expand = expander(re.sub(r"\\\n", " ", text))

    def name(p):
        return expand(p).replace("${PN}", pn).replace("${BPN}", pn)
    packages, unknown = [], []
    for var in ("PACKAGES", "PACKAGE_BEFORE_PN"):
        for over, v in keyed(text, var):
            if over.endswith(":remove"):
                continue
            literal, python = inline_python(v)
            if python:
                unknown.append(f"{var}{over} is made in Python")
            packages += literal.split()
    if re.search(r"\bdo_split_packages\b|^PACKAGESPLITFUNCS\b|^python\s+populate_packages\b", text, re.M):
        unknown.append("packages are split in Python (do_split_packages, populate_packages)")
    files, skips = {}, {}
    for over, v in keyed(text, "FILES"):
        keys = over.split(":")[1:]
        if keys and keys[-1] != "remove":
            files.setdefault(name(keys[0]), []).append(expand(v))
    for over, v in keyed(text, "INSANE_SKIP"):
        keys = over.split(":")[1:]
        if not keys or keys[-1] != "remove":
            skips.setdefault(name(keys[0]) if keys else "", set()).update(v.split())
    made = []
    for line in re.sub(r"\\\n", " ", text).splitlines():
        words = line.split()
        sources = [w.rsplit("/", 1)[1] for w in words if "${GO_BUILD_BINDIR}/" in w]
        if sources and words[-1].startswith("${D}") and "${GO_BUILD_BINDIR}/" not in words[-1]:
            dest = words[-1].removeprefix("${D}")
            made += [dest.rstrip("/") + "/" + s for s in sources]
            if len(sources) == 1 and not dest.endswith("/"):
                made.append(dest)

    def takes(entry):
        last = entry.rstrip("/").rsplit("/", 1)[-1]
        return (any(entry == d or entry.startswith(d + "/") for d in BIN_DIRS)
                or ("*" not in last and last in binaries)
                or any(m == entry or m.startswith(entry.rstrip("/") + "/") or fnmatch.fnmatchcase(m, entry)
                       or fnmatch.fnmatchcase(entry, m) for m in made))
    out, seen = [], {pn} | {pn + s for s in GO_UNSPLIT}
    for p in packages:
        n = name(p)
        if n in seen or "ldflags" in skips.get(n, set()) | skips.get("", set()):
            continue
        seen.add(n)
        entries, unclear = [], False
        for v in files.get(n, []):
            literal, python = inline_python(v)
            entries += literal.split()
            for code in python:
                paths = [w for a, b in re.findall(r"'([^']*)'|\"([^\"]*)\"", code) for w in (a or b).split() if "/" in w]
                entries += paths
                unclear |= not paths
        held = next((e for e in entries if takes(e)), None)
        if held:
            out.append((p, n, held))
        elif unclear:
            unknown.append(f"FILES:{p} is made in Python")
    return out, unknown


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


# The tree's copies of what a directory's recipes fetch: by each download's
# name=, the file that stands for it.
FETCHED_COPIES = {
    "yocto/meta-phone/recipes-graphics/fonts-noto-emoji": {
        "font": "paint/testdata/NotoEmoji-Regular.ttf",
        "license": "paint/testdata/NotoEmoji-OFL.txt",
    },
}


def copy_problems(text, copies, digest):
    """Where a copy differs from what the recipe's text fetches under its
    name= (SRC_URI[<name>.sha256sum]); digest gives a file's sha256, None
    for no file."""
    out = []
    for name, path in sorted(copies.items()):
        m = re.search(rf'^SRC_URI\[{re.escape(name)}\.sha256sum\]\s*=\s*"([0-9a-f]{{64}})"', text, re.M)
        got = digest(path)
        if not m:
            out.append(f"no SRC_URI[{name}.sha256sum] for {path}")
        elif got is None:
            out.append(f"no {path}, the copy of its {name}")
        elif got != m.group(1):
            out.append(f"{path} is not the {name} it fetches (sha256 {got}, SRC_URI[{name}.sha256sum] "
                       f"{m.group(1)}): the tests would draw with another file than the image")
    return out


def sha256_of(path):
    try:
        with open(path, "rb") as f:
            return hashlib.sha256(f.read()).hexdigest()
    except FileNotFoundError:
        return None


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


# Units whose service needs no network and no capability on any board:
# phone-nfcd parses whatever tag is held to the phone. A board whose NFC is
# the kernel's subsystem (nfc = "netlink"), which exists only in the
# initial network namespace and asks CAP_NET_ADMIN of the task sending its
# commands, has phone-nfcd reach it through phone-nfcnetlink's socket
# (SKU_ENABLED); none of these units gets a drop-in.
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
    """What lets a unit's service reach a network or hold a capability: no
    PrivateNetwork=yes, address families besides AF_UNIX, ambient
    capabilities, or a bounding set not empty (capability_set); None when
    none of them."""
    private, allow, families = unit_network(text)
    if not private:
        return "no PrivateNetwork=yes"
    if not allow:
        return "address families besides AF_UNIX: every one" + (f" but {' '.join(sorted(families))}" if families else "")
    if families - {"AF_UNIX"}:
        return f"address families besides AF_UNIX: {' '.join(sorted(families - {'AF_UNIX'}))}"
    for key, what in (("AmbientCapabilities", "ambient capabilities"), ("CapabilityBoundingSet", "a bounding set")):
        got = capability_set(text, key)
        if got is None and key == "CapabilityBoundingSet":
            return "a bounding set of every capability (no CapabilityBoundingSet=)"
        if got and got[0]:
            return f"{what} of every capability" + (f" but {' '.join(sorted(got[1]))}" if got[1] else "")
        if got and got[1]:
            return f"{what} of {' '.join(sorted(got[1]))}"
    return None


def offline_drop_ins(recipes, drop_ins):
    """The drop-ins given a unit of OFFLINE_UNITS: the layer's own files
    (drop_ins: {unit: [path]}) and those a recipe installs ({path: text}:
    ${systemd_system_unitdir}/<unit>.d, as phone-sku did tools/sku.py's
    for phone-nfcd on the 6T); [(path, unit)]."""
    out = [(p, u) for u in OFFLINE_UNITS for p in drop_ins.get(u, ())]
    for path, text in sorted(recipes.items()):
        for u in OFFLINE_UNITS:
            if re.search(rf"\$\{{systemd_(?:system_)?unitdir\}}(?:/system)?/{re.escape(u)}\.d\b", text):
                out.append((path, u))
    return out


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
SKU_ONLY = {"overlay.dts": "PHONE_SKU_DTB", "audiod-hal.conf": "PHONE_SKU_AUDIOD_HAL"}
# Units of other recipes phone-sku enables for some SKUs only, with the
# variable its kas overlay sets for those: phone-nfcnetlink.socket, whose
# instances hold CAP_NET_ADMIN for phone-nfcd, where the board's NFC is the
# kernel's subsystem (tools/sku.py nfc_netlink, the 6T).
SKU_ENABLED = {"phone-nfcnetlink.socket": "PHONE_SKU_NFC_NETLINK"}


def recipe_lines(recipe):
    """Each line of a recipe's text, stripped, with its number and the
    shell ifs it is in (the line of each): (number, line, [if])."""
    conditions = []
    for n, line in enumerate(recipe.splitlines(), 1):
        s = line.strip()
        if re.match(r"if\b", s):
            conditions.append(s)
        elif re.match(r"fi\b", s) and conditions:
            conditions.pop()
        yield n, s, list(conditions)


def sku_enabled_problems(recipes):
    """Where the recipes ({path: text}) enable a unit of SKU_ENABLED for
    every SKU: phone-sku's links it into a .wants directory outside an if
    on its variable (or does not link it at all), or a recipe names it in
    SYSTEMD_SERVICE; [(path, why)]."""
    out = []
    sku = sorted(p for p in recipes if os.path.basename(p).startswith("phone-sku_") and p.endswith(".bb"))
    for unit, var in SKU_ENABLED.items():
        link = re.compile(rf"\bln\s.*\.\./{re.escape(unit)}\s+\S+\.wants/")
        for p in sku:
            found = [(n, c) for n, s, c in recipe_lines(recipes[p]) if link.search(s)]
            if not found:
                out.append((p, f"does not enable {unit}, which it enables where its kas overlay sets {var}"))
            out += [(p, f"line {n} enables {unit} outside an if on {var}")
                    for n, c in found if not any(f"${{{var}}}" in i for i in c)]
        for p, text in sorted(recipes.items()):
            if unit in " ".join(re.findall(r'^SYSTEMD_SERVICE:[^=]*=\s*"([^"]*)"', text, re.M)).split():
                out.append((p, f"enables {unit} for every SKU (SYSTEMD_SERVICE), which phone-sku enables where its "
                               f"kas overlay sets {var} alone"))
    return out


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
    for n, s, conditions in recipe_lines(recipe):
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


def services_given_up(units):
    """The other long-running services of the layer, of units ({file name:
    text}), that systemd can leave down: those with a place in OOM_SCORES
    the screen does not depend on (screen_units_given_up says those), as
    phone-nfcd (no NFC), phone-displayd (the panel kept at its rate) or
    charger and factory mode's only screens; [(unit, why)]. PER_CONNECTION's
    are never started again (Restart=), and have no Restart= that would."""
    screen = {u for name, wanted in screen_wants(units).items() for u in [name] + wanted}
    named = {n for names in OOM_SCORES.values() for n in names}
    out = []
    for u in sorted(units.keys() & named - screen):
        if u not in PER_CONNECTION:
            out += [(u, why) for why in given_up(units[u])]
            continue
        restart = (re.findall(r"^Restart=(.*)$", units[u], re.M) or ["no"])[-1].strip()
        if restart not in ("", "no"):
            out.append((u, f"Restart={restart}, but PER_CONNECTION says an instance started again gets the "
                           "connection whose request the one before read"))
    return out


def unwatched(units):
    """The long-running services of the layer, of units ({file name:
    text}), that systemd's watchdog does not end and start again when they
    are held up: the unit running phone-shell on the display and those
    OOM_SCORES places after every app, but UNWATCHED's, need a WatchdogSec
    of WATCHDOG_MIN at least, a TimeoutAbortSec (else the aborted service
    is waited for the manager's default, 90 s without the layer's
    drop-in, before the kill) and a Restart= that starts them again after
    it; UNWATCHED's need none, and have none.
    Those it places before the foreground app need none: the phone does
    without them; [(unit, why)]."""
    def last(text, key):
        found = re.findall(rf"^{key}=(.*)$", text, re.M)
        return found[-1].strip() if found else None
    named = {n for score, names in OOM_SCORES.items() if score < 0 for n in names} | set(screen_wants(units))
    out = []
    for u in sorted(units.keys() & named):
        text = units[u]
        watchdog = last(text, "WatchdogSec")
        if u in UNWATCHED:
            if seconds(watchdog or "0"):
                out.append((u, f"WatchdogSec={watchdog}, but UNWATCHED says nothing pets it"))
            continue
        if not seconds(watchdog or "0"):
            out.append((u, "no watchdog (WatchdogSec=): held up, it stays so until the phone restarts"))
            continue
        if seconds(watchdog) < WATCHDOG_MIN:
            out.append((u, f"WatchdogSec={watchdog}: under {WATCHDOG_MIN} s ends a service that is only slow "
                           "(a synced write on a busy disk, a phone under load)"))
        if last(text, "TimeoutAbortSec") is None:
            out.append((u, "no TimeoutAbortSec: one the watchdog aborts is killed only after the manager's default "
                           "(90 s without the layer's system.conf.d drop-in), down all that time"))
        if last(text, "NotifyAccess") == "none":
            out.append((u, "NotifyAccess=none: systemd takes none of its pets"))
        if last(text, "Restart") not in ("on-failure", "on-abnormal", "on-watchdog", "always"):
            out.append((u, f"Restart={last(text, 'Restart') or 'no'}: not started again once the watchdog ends it"))
    return out


def go_programs(repo):
    """The names of kario's Go programs in repo: the commands of cmd/ and
    the names kario-system runs (its table in cmd/kario-system/main.go)."""
    cmd = os.path.join(repo, "cmd")
    names = {d for d in os.listdir(cmd) if os.path.isdir(os.path.join(cmd, d))}
    with open(os.path.join(cmd, "kario-system", "main.go"), encoding="utf-8") as f:
        names |= set(re.findall(r'^\s*"([\w-]+)":\s*[\w.]+,', f.read(), re.M))
    return names


def go_hugepages(units, programs):
    """The long-running units, of units ({file name: text}), that run one
    of programs, kario's Go programs, without GODEBUG=disablethp=1: the
    runtime then leaves a heap of a few MB in transparent huge pages, 2 MB
    each, barely used (docs/11 §5); phone-shell turns them off itself
    (DisableHugePages); [(unit, program)]."""
    out = []
    for name, text in sorted(units.items()):
        execs = re.findall(r"^ExecStart=(.*)$", text, re.M)
        if not execs or re.findall(r"^Type=(\S+)", text, re.M)[-1:] == ["oneshot"]:
            continue
        prog = next((p for p in (os.path.basename(w) for w in re.findall(r"[\w./-]+", execs[-1])) if p in programs), None)
        if prog is None or prog == "phone-shell":
            continue
        godebug = [v for e in re.findall(r"^Environment=(.*)$", text, re.M) for v in re.findall(r"\bGODEBUG=([^\s\"']*)", e)]
        if not godebug or "disablethp=1" not in godebug[-1].split(","):
            out.append((name, prog))
    return out


def ordered_after(units, first, then):
    """Whether units ({file name: text}) start then after first, by their
    After= and Before=, through any units or targets between."""
    edges = {}
    for name, text in units.items():
        for u in " ".join(re.findall(r"^After=(.*)$", text, re.M)).split():
            edges.setdefault(u, set()).add(name)
        edges.setdefault(name, set()).update(" ".join(re.findall(r"^Before=(.*)$", text, re.M)).split())
    seen, todo = set(), [first]
    while todo:
        for u in edges.get(todo.pop(), ()):
            if u not in seen:
                seen.add(u)
                todo.append(u)
    return then in seen


def wipe_races(units):
    """The units, of units ({file name: text}), that may run while a
    factory reset's phone-wipe.service empties what WIPED names: those
    without the default dependencies (which order a unit after
    sysinit.target, so after the wipe) that need such a directory, one in
    it or one holding it mounted (RequiresMountsFor=), and that nothing
    starts after the wipe; [unit]."""
    if "phone-wipe.service" not in units:
        return []
    out = []
    for name, text in sorted(units.items()):
        if name == "phone-wipe.service" or not re.search(r"^DefaultDependencies=(?:no|false|off|0)\s*$", text, re.M):
            continue
        needs = [p.rstrip("/") for p in " ".join(re.findall(r"^RequiresMountsFor=(.*)$", text, re.M)).split()]
        if any(p == w or p.startswith(w + "/") or w.startswith(p + "/") for p in needs for w in WIPED) \
                and not ordered_after(units, "phone-wipe.service", name):
            out.append(name)
    return out


# Each long-running service's place for the kernel's OOM killer (docs/17
# §5.6), against the apps' places the Shell writes (0 in front to 990): the
# screen and calls last, as the Shell; the other services after every app;
# the stand-ins for cloud servers after the apps the low-memory killer ends
# (700 and up), before those it keeps; the decoders' instances before every
# app (media/decoder.OOMScore): a decoder a file blew up, not the app in
# front. Upstream's units get theirs from a drop-in of the layer
# (unit_drop_ins).
OOM_SCORES = {
    -900: ("phone-telephonyd.service", "phone-charger.service", "phone-datalocked.service", "phone-datamoving.service",
           "phone-factory.service", "ModemManager.service", "phone-hal-radio.service"),
    -200: ("phone-audiod.service", "phone-displayd.service", "phone-imed.service", "phone-keystored.service",
           "phone-mediad.service", "phone-nfcd.service", "phone-pushd.service", "phone-smsd.service",
           "iwd.service", "bluetooth.service", "bluealsa.service",
           "phone-hal-servicemanager.service", "phone-hal-fake.service", "phone-hal-bridge.service",
           "phone-hal-fakeradio.service", "phone-hal-sensors.service", "phone-hal-fake-sensors.service",
           "phone-hal-fakecamera.service", "phone-hal-audio.service", "phone-hal-fake-audio.service",
           "phone-camerad@.service", "phone-applet-testhost.service", "phone-nfcnetlink@.service"),
    500: ("phone-pushgw.service", "phone-chatsrv.service", "phone-storesrv.service", "phone-devssh@.service"),
    1000: ("phone-decoders@.service",),
}
# Long-running units without a place: they run on bring-up or test boots
# only. A unit running phone-shell needs none: the Shell gives itself its
# own (shell/oomscore.go).
OOM_UNSCORED = ("phone-bringup-awake.service", "phone-gui-console.service")
# Upstream's units the layer's drop-ins start again after a failure, never
# given up: upstream's bluetooth.service has its Restart= commented out,
# iwd.service gives up after 5 failures in 10 s, 100 ms apart, and
# ModemManager.service restarts only after a signal and gives up the same.
RESTARTED_UPSTREAM = ("bluetooth.service", "iwd.service", "ModemManager.service")
# The units whose program has systemd count its automatic restarts from
# naught again once it has run a minute (RESTART_RESET=1: the Shell's,
# shell/loopwatch.go; telephonyd's, telephonyd/src/systemd.hpp; nfcd's,
# sdwatch.WatchSteady): systemd counts them over the whole boot, so
# RestartSteps= keeps every restart after the last step at its longest,
# however far apart.
RESTARTS_RESET = ("phone-display.service", "phone-nfcd.service", "phone-telephonyd.service")
# What a factory reset's phone-wipe.service empties or removes (data-wipe's
# wipe_empty).
WIPED = ("/var/lib/phone", "/var/lib/iwd", "/var/lib/bluetooth")
# systemd's own wait for a service to end after SIGTERM, at a power-off or
# a restart, which a system.conf.d drop-in of the layer brings down (docs/11
# §5); and the longest any one unit of the layer may hold either up with a
# TimeoutStopSec of its own (the Shell's, 40 s, is the longest).
SYSTEMD_STOP = 90
STOP_MAX = 60
# Upstream's units whose own stop at SIGTERM takes longer than the layer's
# default, in seconds: ModemManager powers the modems down (20 s at most,
# MAX_SHUTDOWN_TIME_SECS), bluetoothd the adapters (10 s at most,
# SHUTDOWN_GRACE_SECONDS); each needs a TimeoutStopSec above it from the
# layer's drop-ins, or the default kills it in the middle.
UPSTREAM_STOPS = {"ModemManager.service": 20, "bluetooth.service": 10}
# The core limits that leave no core file and let no process raise its
# own (soft limit, hard): the layer's DefaultLimitCORE and a unit's
# LimitCORE= (docs/17 §5.6).
NO_CORE = ("0", "0:0")
MANAGER_DROP_IN = re.compile(r"\$\{UNPACKDIR\}/(\S+)\s+\$\{D\}\$\{systemd_unitdir\}/system\.conf\.d/(\S+\.conf)")
JOURNAL_DROP_IN = re.compile(r"\$\{UNPACKDIR\}/(\S+)\s+\$\{D\}\$\{systemd_unitdir\}/journald\.conf\.d/(\S+\.conf)")
# The largest journal file journald makes whole as it starts it (it grows
# a file 8 MiB at a time): a larger one grows while journalctl reads it
# (docs/40 §13.8).
JOURNAL_FILE_MAX = 8 << 20
# The long-running services OOM_SCORES places after every app that
# systemd's watchdog does not watch, and why; every other pets it where its
# requests or its loop pass (sdwatch.Watch, docs/17 §5.6).
UNWATCHED = {
    "phone-hal-servicemanager.service": "the HAL host (C, QEMU only for now) does not pet it yet",
    "phone-hal-fake.service": "the HAL host (C, QEMU only for now) does not pet it yet",
    "phone-hal-bridge.service": "the HAL host (C, QEMU only for now) does not pet it yet",
    "phone-hal-radio.service": "the HAL host (C, QEMU only for now) does not pet it yet",
    "phone-hal-fakeradio.service": "the HAL host (C, QEMU only for now) does not pet it yet",
    "phone-hal-sensors.service": "the HAL host (C, QEMU only for now) does not pet it yet",
    "phone-hal-fake-sensors.service": "the HAL host (C, QEMU only for now) does not pet it yet",
    "phone-hal-audio.service": "the HAL host (C, QEMU only for now) does not pet it yet",
    "phone-hal-fake-audio.service": "the HAL host (C, QEMU only for now) does not pet it yet",
    "phone-hal-fakecamera.service": "a test's fake camera provider on the HAL host (QEMU only), which pets nothing",
    "phone-applet-testhost.service": "the test applet host (QEMU only), which keeps nothing: nfcd's element waits "
                                     "1.3 s for each answer, and a host that gives none is a mute card",
    "phone-camerad@.service": "it only waits for the camera's helper it runs for one of phone-mediad's connections: "
                              "mediad shuts the connection once nothing looks at the camera, and the instance kills a "
                              "helper still there 3 s later, as mediad did its own",
    "bluealsa.service": "bluez-alsa's daemon (C), which does not pet it: held up, a headset takes no sound, and "
                        "phone-audiod's write to it fails within 2 s (stallAfter), as to a card that stopped",
    "phone-nfcnetlink@.service": "it only relays the kernel's NFC subsystem for one of phone-nfcd's connections: held "
                                 "up, phone-nfcd's own watchdog aborts phone-nfcd, and the connection goes with it",
}
# The long-running services of OOM_SCORES that run once for each connection
# of a socket of theirs (Accept=yes), and why none is started again when it
# fails (Restart=): the instance started again gets the same connection.
PER_CONNECTION = {
    "phone-camerad@.service": "phone-camerad.socket's: an instance started again would wait for the request the one "
                              "before read; phone-mediad asks again on a new connection",
    "phone-decoders@.service": "phone-decoders.socket's: an instance started again would wait for the request the one "
                               "before read; phone-audiod and phone-mediad start a decoder again on a new connection",
    "phone-nfcnetlink@.service": "phone-nfcnetlink.socket's: an instance started again would wait for the request the "
                                 "one before read; phone-nfcd, whose controller went with the connection, ends and "
                                 "connects again as systemd starts it again",
}
# A watchdog shorter than this ends a service that is only slow: a synced
# write on a busy disk, a phone under load (the Shell's is a minute too).
WATCHDOG_MIN = 60
# The state directory, and what in it the long-running services of
# OOM_SCORES may not reach (docs/17 §5.7): keystore/, the device key and
# the lock screen PIN's files, and factory/, the device's certificate and
# the trust root.
STATE_DIR = "/var/lib/phone"
KEYSTORE_DIR = STATE_DIR + "/keystore"
FACTORY_DIR = STATE_DIR + "/factory"
# The development CA's private keys keystored's unit makes in factory/ (its
# step as root) on a phone the factory has not certified.
FACTORY_CA_KEYS = (FACTORY_DIR + "/root.key", FACTORY_DIR + "/root-sm2.key")
# The long-running services that reach keystore/ and factory/, and why.
KEYS_REACHED = {
    "phone-keystored.service": "the keystore: keystore/ is its own, and it reads factory/'s trust root and certificate "
                               "(root's: its unit's step as root makes the development root, the factory runner writes "
                               "the station's certificates)",
    "phone-factory.service": "factory mode's test runner, which the factory station provisions the phone through: it "
                             "writes the certificates into factory/ once keystored checked them",
}
# The long-running services that read factory/ (but its development CA's
# keys), the directories in it each writes, and why.
FACTORY_READERS = {
    "phone-pushgw.service": ((), "the simulated push gateway reads the trust root, which keystored's unit writes at its "
                                 "first start, perhaps after the gateway's"),
    "phone-storesrv.service": (("stores",), "the simulated store puts the store's root in stores/, as the factory would"),
}
# The long-running services that still write the state directory as a
# whole, without ProtectSystem=strict and their own ReadWritePaths= yet,
# and what each writes there.
STATE_WRITERS = {
    "phone-factory.service": "factory/'s certificates, once keystored checked them: factory mode's runner, the "
                             "station's to confine",
    "phone-charger.service": "nothing: it reads the Shell's settings.json",
    "phone-datalocked.service": "nothing: it is phone-charger, which reads the Shell's settings.json",
    "phone-datamoving.service": "nothing: it is phone-charger, which reads the Shell's settings.json",
    "phone-pushgw.service": "pushgw/ (its state where it was, in the state directory's own root, on a board whose data "
                            "is not encrypted) and pushgw-tls/",
    "phone-chatsrv.service": "the pay sample's merchants.json under apps/",
    "phone-storesrv.service": "factory/stores/ (its own data is in /var/lib/phone-storesrv)",
    "phone-devssh@.service": "the developer account's home, dev/",
}
# The long-running services of OOM_SCORES that still run as root, and what
# keeps each there; every other runs as a user of its own (docs/17 §5.8).
ROOT_SERVICES = {
    "phone-charger.service": "charger mode's screen, alone on the phone then: the display's, the keys' and the battery's "
                             "nodes for a user are to be tried",
    "phone-datalocked.service": "phone-charger's data locked screen, the display's only one then: as phone-charger.service, "
                                "and it restarts or powers the phone off, and places emergency calls on phone-telephonyd's "
                                "socket (its user's and group's, 0660), which lets root call it all, as the Shell",
    "phone-datamoving.service": "phone-charger's screen of the move into encryption at boot, the display's only one then: "
                                "as phone-charger.service",
    "phone-factory.service": "factory mode's test runner: the factory station provisions the phone through it, and it "
                             "writes factory/, which is root's",
    "ModemManager.service": "upstream's daemon, which drives the modem's nodes as upstream's unit has it",
    "phone-camerad@.service": "it runs the camera's helper for phone-mediad through phone-sandbox, which the helper's own "
                              "user (9900), the video group and its namespaces take root for, one connection at a time",
    "phone-decoders@.service": "it starts a decoder for phone-audiod or phone-mediad through phone-sandbox, which the "
                               "decoders' own user (9901) without groups and their namespaces take root for, one "
                               "connection at a time",
    "iwd.service": "upstream's daemon, with the capabilities upstream's unit leaves it",
    "bluetooth.service": "upstream's daemon, with the capabilities upstream's unit leaves it",
    "phone-pushgw.service": "the simulated push gateway's files in pushgw/ and pushgw-tls/",
    "phone-chatsrv.service": "the simulated chat server writes the pay sample's merchants.json under apps/",
    "phone-storesrv.service": "the simulated store writes factory/stores/, which is root's",
    "phone-devssh@.service": "SSH for the developer account: the server changes to dev for each session",
}
# The numbers of the services' users and groups, each user's group of its
# name and number: fixed, as what they own in /var/lib/phone outlives the
# image; below the camera's helper's (9900) and the apps' (10000 on).
# 9700-9799 are for the services of layers outside kario (feiqian-applets
# 9700), never kario's (docs/17 section 5.8).
SERVICE_IDS = range(9800, 9900)
# Where the kernel's tunables and helpers are (core_pattern, modprobe,
# uevent_helper): what is written there the kernel runs outside every
# sandbox.
KERNEL_TUNABLES = ("/proc/sys", "/sys/kernel")
# The long-running services with users of their own that keep
# ProtectKernelTunables= off, and why: each has KERNEL_TUNABLES read-only
# all the same (ReadOnlyPaths=).
TUNABLES_KEPT = {
    "phone-nfcd.service": "it makes a raw NCI controller a wake-up source (power/wakeup under /sys/devices, hal/nfc's "
                          "WakeSource), which ProtectKernelTunables=yes makes read-only; kario-bsp's "
                          "tests/qcm6490-nfc-test.py holds its unit to ReadOnlyPaths=/proc/sys /sys/kernel",
}
# The services with users of their own whose sockets may be of families
# besides AF_UNIX (RestrictAddressFamilies=), and why: every other has
# AF_UNIX alone (docs/17 §5.8).
NETWORK_USERS = {
    "phone-pushd.service": "the push gateway, over TLS on TCP (IPv4 or IPv6), by its name or its address",
    "phone-smsd.service": "MMS (32-messaging.md §11): its HTTP client, the simulated MMSC on a loopback port, the MMS "
                          "bearer's interface over netlink",
    "phone-telephonyd.service": "the modem over QRTR (AF_QIPCRTR), which the boards' glue programs it runs reach it by, "
                                "as the qmi-proxy they may start there does",
    "bluealsa.service": "the headsets' A2DP links, Bluetooth sockets bluetoothd hands it, and the controllers' details "
                        "over raw HCI (AF_BLUETOOTH; Bluetooth sockets work in the host's network namespace alone)",
    "phone-nfcnetlink@.service": "the kernel's NFC subsystem for phone-nfcd: its generic netlink family (AF_NETLINK) and "
                                 "a target's raw socket (AF_NFC), both in the host's network namespace alone; its "
                                 "own seccomp filter lets netlink sockets be generic netlink's alone",
}
# The long-running services with users of their own whose system call
# filter names more than a service's calls (SystemCallFilter=
# @system-service), and why. A group @system-service takes in on some
# systemd is named all the same: systemd 259's has @sandbox (in @default),
# 255's had not.
SYSCALLS_BEYOND = {
    "phone-audiod.service": ("@sandbox", "phone-sandbox, which the hi-fi path's ffmpeg runs under, sets up seccomp and "
                                         "Landlock: refused seccomp(2), it fails, refused landlock_create_ruleset, it "
                                         "goes on without Landlock"),
    "phone-mediad.service": ("@sandbox", "phone-sandbox, which ffprobe and ffmpeg run under, sets up seccomp and "
                                         "Landlock: refused seccomp(2), it fails, refused landlock_create_ruleset, it "
                                         "goes on without Landlock"),
    "phone-nfcnetlink@.service": ("@sandbox", "it adds a seccomp filter of its own once it has its netlink sockets "
                                              "(sandbox.GenericNetlinkOnly): refused seccomp(2), it fails"),
}
# The long-running services of OOM_SCORES that run as root to start a
# helper through phone-sandbox, whose own filter the helper keeps
# systemd's under: the Go package whose Cloneflags make the helper's
# namespaces (RestrictNamespaces= those alone), the families of sockets
# either makes (RestrictAddressFamilies=), and why. No system call filter
# yet: it would hold the helper too, whose calls on the phones are still
# to be found (docs/17 §5.8).
SANDBOX_STARTERS = {
    "phone-camerad@.service": ("camerad", "AF_UNIX",
                               "neither phone-camerastart nor phone-sandbox makes a socket (the connection is "
                               "systemd's fd 3, the groups come from /etc/group), nor does the helper: it sends on "
                               "that connection, libcamera enumerates sysfs without udev (no uevent netlink), Mesa and "
                               "the hal backend's binder open device nodes"),
}
# The namespace types systemd's RestrictNamespaces= knows.
NAMESPACES = frozenset(("cgroup", "ipc", "mnt", "net", "pid", "time", "user", "uts"))
# The clone(2) flag of each (the mount namespace's is CLONE_NEWNS).
CLONE_NAMESPACES = {"CLONE_NEWCGROUP": "cgroup", "CLONE_NEWIPC": "ipc", "CLONE_NEWNS": "mnt", "CLONE_NEWNET": "net",
                    "CLONE_NEWPID": "pid", "CLONE_NEWTIME": "time", "CLONE_NEWUSER": "user", "CLONE_NEWUTS": "uts"}
YES = ("yes", "y", "true", "t", "on", "1")
NO = ("no", "n", "false", "f", "off", "0")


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


def restart_reset_unheard(text):
    """Whether systemd ignores RESTART_RESET=1 from a unit's main process:
    it takes it with NotifyAccess= main, exec or all (the last one counts);
    with none, or none set, only when Type=notify or notify-reload,
    WatchdogSec= or FileDescriptorStoreMax= make main the default (systemd
    259's service_add_extras), and without them it does not even give the
    service NOTIFY_SOCKET."""
    def last(key):
        found = re.findall(rf"^{key}=(.*)$", text, re.M)
        return found[-1].strip() if found else ""
    if last("NotifyAccess") in ("main", "exec", "all"):
        return False
    return not (last("Type") in ("notify", "notify-reload") or seconds(last("WatchdogSec") or "0") > 0
                or last("FileDescriptorStoreMax") not in ("", "0"))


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


def manager_drop_ins(recipes, pattern=MANAGER_DROP_IN):
    """The system.conf.d drop-ins (or pattern's: JOURNAL_DROP_IN's
    journald.conf.d) the recipes ({path: text}) install from their own
    files: {name installed under: the file's path, in files/ beside the
    recipe}."""
    out = {}
    for path, text in recipes.items():
        for src, name in pattern.findall(text):
            out[name] = os.path.join(os.path.dirname(path), "files", src)
    return out


def journal_file_problem(drop_ins):
    """What is wrong with the RuntimeMaxFileSize the layer's
    journald.conf.d drop-ins set ({name: text}, the last one counting);
    None when it is JOURNAL_FILE_MAX at most."""
    got = None
    for name in sorted(drop_ins):
        found = re.findall(r"^RuntimeMaxFileSize=(.*)$", drop_ins[name], re.M)
        if found:
            got = found[-1].strip()
    if got is None:
        return "no journald.conf.d drop-in of the layer sets RuntimeMaxFileSize, so it is an eighth of RuntimeMaxUse"
    m = re.fullmatch(r"(\d+)([KMGTPE]?)", got)
    if not m or int(m.group(1)) << (10 * " KMGTPE".index(m.group(2) or " ")) > JOURNAL_FILE_MAX:
        return f"RuntimeMaxFileSize={got}, not 8M or less"
    return None


def stop_default_problem(drop_ins):
    """What is wrong with the DefaultTimeoutStopSec the layer's
    system.conf.d drop-ins set ({name: text}; systemd reads them by name,
    the last one counts); None when it is below systemd's own."""
    got = None
    for name in sorted(drop_ins):
        found = re.findall(r"^DefaultTimeoutStopSec=(.*)$", drop_ins[name], re.M)
        if found:
            got = found[-1].strip()
    if got is None:
        return f"no system.conf.d drop-in of the layer sets DefaultTimeoutStopSec, so systemd's own {SYSTEMD_STOP} s holds"
    if got in ("", "infinity", "0") or seconds(got) >= SYSTEMD_STOP:
        return f"DefaultTimeoutStopSec={got}, not below systemd's own {SYSTEMD_STOP} s"
    return None


def core_default_problem(drop_ins):
    """What is wrong with the DefaultLimitCORE the layer's system.conf.d
    drop-ins set ({name: text}, the last one counting); None when it is 0,
    soft limit and hard."""
    got = None
    for name in sorted(drop_ins):
        found = re.findall(r"^DefaultLimitCORE=(.*)$", drop_ins[name], re.M)
        if found:
            got = found[-1].strip()
    if got is None:
        return "no system.conf.d drop-in of the layer sets DefaultLimitCORE"
    if got not in NO_CORE:
        return f"DefaultLimitCORE={got}, not 0"
    return None


def core_limits(units, drop_ins):
    """The layer's units, and upstream's it changes by drop-ins, read after
    the unit ({unit: text}, {unit: [drop-in text]}), whose LimitCORE= is
    above the manager's 0 (an empty one is the manager's); [(unit, value)]."""
    out = []
    for u in sorted(units.keys() | drop_ins.keys()):
        found = re.findall(r"^LimitCORE=(.*)$", units.get(u, "") + "".join(drop_ins.get(u, ())), re.M)
        if found and found[-1].strip() not in NO_CORE + ("",):
            out.append((u, found[-1].strip()))
    return out


def stop_timeout(text):
    """The TimeoutStopSec a unit's text (with its drop-ins after it) sets,
    by TimeoutStopSec= or TimeoutSec=, the last one counting; None for the
    manager's default."""
    found = re.findall(r"^(?:TimeoutStopSec|TimeoutSec)=(.*)$", text, re.M)
    return (found[-1].strip() or None) if found else None


def long_stops(units, drop_ins):
    """The layer's units, and upstream's it changes by drop-ins, read after
    the unit ({unit: text}, {unit: [drop-in text]}), that may take longer
    than STOP_MAX to stop, or forever (infinity, 0); [(unit, value)]."""
    out = []
    for u in sorted(units.keys() | drop_ins.keys()):
        got = stop_timeout(units.get(u, "") + "".join(drop_ins.get(u, ())))
        if got is not None and (got in ("infinity", "0") or seconds(got) > STOP_MAX):
            out.append((u, got))
    return out


def upstream_stops_cut(drop_ins):
    """The units of UPSTREAM_STOPS whose drop-ins ({unit: [drop-in text]})
    give them no TimeoutStopSec above their own stop: [(unit, value or
    None)]."""
    out = []
    for u, own in UPSTREAM_STOPS.items():
        got = stop_timeout("".join(drop_ins.get(u, ())))
        if got is None or (got not in ("infinity", "0") and seconds(got) <= own):
            out.append((u, got))
    return out


PATH_SETTINGS = re.compile(r"^(InaccessiblePaths|TemporaryFileSystem|ReadOnlyPaths|BindReadOnlyPaths|ReadWritePaths|"
                           r"BindPaths|StateDirectory)=(.*)$", re.M)
REACH = ("none", "read", "write")
REACHED = {"read": "readable", "write": "writable"}


def path_lists(text):
    """The path settings of a unit (its drop-ins appended), each list added
    to by each assignment and emptied by an empty one, as systemd does:
    {setting: [value as written]}."""
    lists = {}
    for key, value in PATH_SETTINGS.findall(text):
        lists[key] = lists.get(key, []) + value.split() if value.strip() else []
    return lists


def bare_path(value):
    """A path setting's path without its leading - or + and trailing /."""
    return "/" + value.lstrip("-+").strip("/")


def unit_paths(text):
    """What a unit (its drop-ins appended) has systemd mount for its service:
    (ProtectSystem's last value, {path: "none", "read" or "write"}), from
    InaccessiblePaths= and TemporaryFileSystem= (none), ReadOnlyPaths= and
    BindReadOnlyPaths= (read), ReadWritePaths=, BindPaths= and
    StateDirectory= (write, under /var/lib) (path_lists); of two at one path
    the stricter counts, as systemd keeps only that one."""
    protect = [v.strip().lower() for v in re.findall(r"^ProtectSystem=(.*)$", text, re.M)]
    how_of = {"InaccessiblePaths": "none", "TemporaryFileSystem": "none", "ReadOnlyPaths": "read",
              "BindReadOnlyPaths": "read", "ReadWritePaths": "write", "BindPaths": "write", "StateDirectory": "write"}
    paths = {}
    for key, values in path_lists(text).items():
        for v in values:
            if key == "StateDirectory":
                v = "/var/lib/" + v.split(":")[0]
            elif key in ("BindPaths", "BindReadOnlyPaths"):
                v = (v.split(":")[1:2] or [v])[0]
            elif key == "TemporaryFileSystem":
                v = v.split(":")[0]
            p, how = bare_path(v), how_of[key]
            if p not in paths or REACH.index(how) < REACH.index(paths[p]):
                paths[p] = how
    return (protect[-1] if protect else ""), paths


# Where the layer's tmpfiles.d makes the directories its units name.
MADE_UNDER = ("/var/lib/phone", "/run/phone")


def tmpfiles_dirs(texts):
    """The directories tmpfiles.d files (their texts) make at boot, d and D
    lines, with the parents systemd-tmpfiles makes for them."""
    out = set()
    for text in texts:
        for path in re.findall(r"^[dD]!?\s+(\S+)", text, re.M):
            while path not in ("", "/"):
                out.add(path.rstrip("/"))
                path = os.path.dirname(path.rstrip("/"))
    return out


def unmade_paths(units, drop_ins, made):
    """The paths under MADE_UNDER the layer's units (their drop-ins after
    them: {unit: text}, {unit: [drop-in text]}) have systemd mount, by
    InaccessiblePaths=, ReadOnlyPaths= or ReadWritePaths= without a leading
    -, that nothing makes before they start: neither the layer's tmpfiles.d
    (made, tmpfiles_dirs) nor the unit's own StateDirectory=; [(unit,
    path)]."""
    out = []
    for u in sorted(units.keys() | drop_ins.keys()):
        lists = path_lists(units.get(u, "") + "".join(drop_ins.get(u, ())))
        own = {bare_path("/var/lib/" + v.split(":")[0]) for v in lists.get("StateDirectory", ())}
        for key in ("InaccessiblePaths", "ReadOnlyPaths", "ReadWritePaths"):
            for v in lists.get(key, ()):
                p = bare_path(v)
                if not v.lstrip("+").startswith("-") and any(p == d or p.startswith(d + "/") for d in MADE_UNDER) \
                        and p not in made and p not in own:
                    out.append((u, p))
    return out


def reach(protect, paths, path):
    """How a service reaches path, under /var, by its unit's paths
    (unit_paths): as the deepest of them at or above it says; else read-only
    under ProtectSystem=strict, writable otherwise (yes and full leave /var
    writable)."""
    above = [p for p in paths if p == "/" or path == p or path.startswith(p + "/")]
    if above:
        return paths[max(above, key=len)]
    return "read" if protect == "strict" else "write"


def opened(paths, d):
    """The paths of a unit (unit_paths) under the directory d that its
    service reaches."""
    return sorted(p for p in paths if p.startswith(d + "/") and paths[p] != "none")


def service_paths(units, drop_ins):
    """The long-running services of OOM_SCORES, read as the layer has them
    (its units, upstream's by its drop-ins alone, after the unit: {unit:
    text}, {unit: [drop-in text]}), that reach keystore/ or factory/ (but
    KEYS_REACHED's; FACTORY_READERS' read factory/ but its development CA's
    keys and write only their own directories in it), or that write the
    state directory as a whole (but STATE_WRITERS'); and the names of those
    three that are not long-running services of OOM_SCORES; [(unit, why)]."""
    named = {n for names in OOM_SCORES.values() for n in names}
    out = []
    for u in sorted(named & (units.keys() | drop_ins.keys())):
        protect, paths = unit_paths(units.get(u, "") + "".join(drop_ins.get(u, ())))
        if u not in KEYS_REACHED:
            how = reach(protect, paths, KEYSTORE_DIR)
            if how != "none":
                out.append((u, f"keystore/ is {REACHED[how]} for it (the device key, the lock screen PIN's files): "
                               "a bug in its paths reads the device key (InaccessiblePaths=)"))
            out += [(u, f"{p} is {REACHED[paths[p]]} for it, under keystore/") for p in opened(paths, KEYSTORE_DIR)]
        if u in FACTORY_READERS:
            dirs = [FACTORY_DIR + "/" + d for d in FACTORY_READERS[u][0]]
            how = reach(protect, paths, FACTORY_DIR)
            if how == "write":
                out.append((u, "factory/ is writable for it, which FACTORY_READERS has read it only (ReadOnlyPaths=)"))
            out += [(u, f"{k} is {REACHED[reach(protect, paths, k)]} for it: the development CA's private key "
                        f"(InaccessiblePaths=-{k})") for k in FACTORY_CA_KEYS if reach(protect, paths, k) != "none"]
            out += [(u, f"{p} is writable for it: FACTORY_READERS has it write only "
                        f"{', '.join(dirs) or 'nothing'} in factory/") for p in opened(paths, FACTORY_DIR)
                    if paths[p] == "write" and not any(p == d or p.startswith(d + "/") for d in dirs)]
            if how == "none" and not opened(paths, FACTORY_DIR):
                out.append((u, "nothing in factory/ is there for it, which FACTORY_READERS has read it: take it out"))
        elif u not in KEYS_REACHED:
            how = reach(protect, paths, FACTORY_DIR)
            if how != "none":
                out.append((u, f"factory/ is {REACHED[how]} for it (the device's certificate, the trust root) "
                               "(InaccessiblePaths=)"))
            out += [(u, f"{p} is {REACHED[paths[p]]} for it, under factory/") for p in opened(paths, FACTORY_DIR)]
        whole = reach(protect, paths, STATE_DIR) == "write"
        if whole and u not in STATE_WRITERS:
            out.append((u, f"it writes {STATE_DIR} as a whole, keystore/ and factory/ beside it: ProtectSystem=strict "
                           "with ReadWritePaths= of its own directories (or StateDirectory=)"))
        elif not whole and u in STATE_WRITERS:
            out.append((u, f"it no longer writes {STATE_DIR} as a whole, but STATE_WRITERS says it does: take it out"))
    for u in sorted((KEYS_REACHED.keys() | FACTORY_READERS.keys() | STATE_WRITERS.keys()) - named):
        out.append((u, "KEYS_REACHED, FACTORY_READERS or STATE_WRITERS names it, but it is no long-running service "
                       "of OOM_SCORES"))
    return out


ACCOUNT_PARAM = re.compile(r'^(USERADD|GROUPADD)_PARAM(?::[\w${}-]+)*\s*(?:\+|\?\?|\?|:|\.)?=\s*"([^"]*)"', re.M)


def layer_variables(conf):
    """The plain assignments (NAME = "value", no reference in the value) of
    a layer.conf's text, which every recipe of a build with the layer
    sees: {name: value}."""
    return dict(re.findall(r'^([A-Z][A-Z0-9_]*)\s*\??=\s*"([^"$]*)"\s*$', conf, re.M))


def accounts(recipes, variables=None):
    """The users and the groups recipes ({path: text}) add, by their
    USERADD_PARAM and GROUPADD_PARAM (useradd.bbclass: each a list of
    useradd or groupadd arguments split by ;, the name last), ${NAME} read
    from variables (layer_variables'): {name: (path, number)} each, a
    user's number its --uid, a group's its --gid, None where it has none."""
    users, groups = {}, {}
    for path, text in sorted(recipes.items()):
        for kind, params in ACCOUNT_PARAM.findall(text.replace("\\\n", " ")):
            params = re.sub(r"\$\{(\w+)\}", lambda m: (variables or {}).get(m.group(1), m.group(0)), params)
            flags = ("--uid", "-u") if kind == "USERADD" else ("--gid", "-g")
            for one in params.split(";"):
                words = one.split()
                if not words:
                    continue
                number = None
                for w, after in zip(words, words[1:]):
                    if w in flags and after.isdigit():
                        number = int(after)
                    elif w.startswith(flags[0] + "=") and w.partition("=")[2].isdigit():
                        number = int(w.partition("=")[2])
                (users if kind == "USERADD" else groups)[words[-1]] = (path, number)
    return users, groups


def account_problems(users, groups):
    """The users and groups of accounts (the layer's recipes') without a
    fixed number (useradd picks one at each build), with the number of
    another, or with one of the camera helper's or the apps' (from
    SERVICE_IDS' end, shell/sandbox.go); [(path, why)]."""
    out = []
    for kind, table in (("user", users), ("group", groups)):
        seen = {}
        for name, (path, number) in sorted(table.items(), key=lambda kv: (kv[1][1] is None, kv[1][1] or 0, kv[0])):
            if number is None:
                out.append((path, f"the {kind} {name} has no fixed number (--{'uid' if kind == 'user' else 'gid'}): "
                                  "useradd picks one at each build, and what it owns in /var/lib/phone outlives the image"))
            elif number >= SERVICE_IDS.stop:
                out.append((path, f"the {kind} {name} is {number}: from {SERVICE_IDS.stop} on the numbers are the "
                                  "camera helper's and the apps' (shell/sandbox.go)"))
            elif number in seen:
                out.append((path, f"the {kind} {name} is {number}, as the {kind} {seen[number]} is"))
            else:
                seen[number] = name
    return out


def tmpfiles_owned(texts):
    """The paths tmpfiles.d files (their texts) give a user whole at boot,
    Z lines: {path: user}."""
    return {p.rstrip("/"): user for text in texts for p, user in re.findall(r"^Z\s+(\S+)\s+\S+\s+(\S+)", text, re.M)}


def state_dirs(text):
    """The directories a unit's StateDirectory= has systemd make, as
    paths (an empty assignment empties the list)."""
    out = []
    for v in re.findall(r"^StateDirectory=(.*)$", text, re.M):
        out = (out if v.strip() else []) + ["/var/lib/" + w.split(":")[0].strip("/") for w in v.split()]
    return out


def service_users(units, drop_ins, users, owned):
    """The long-running services of OOM_SCORES, read as the layer has them
    (its units, upstream's by its drop-ins alone, after the unit: {unit:
    text}, {unit: [drop-in text]}), that run as root (no User=, User=root
    or 0) but ROOT_SERVICES', as a dynamic user (DynamicUser=), or as a
    user that none of the layer's recipes adds with a number of SERVICE_IDS
    (users: accounts' users), or whose StateDirectory= the layer's
    tmpfiles.d does not give that user whole at boot (owned:
    tmpfiles_owned's); those of ROOT_SERVICES that no longer run as root;
    and the names of ROOT_SERVICES that are no long-running service of
    OOM_SCORES; [(unit, why)]."""
    def last(text, key):
        found = re.findall(rf"^{key}=(.*)$", text, re.M)
        return found[-1].strip() if found else ""
    named = {n for names in OOM_SCORES.values() for n in names}
    out = []
    for u in sorted(named & (units.keys() | drop_ins.keys())):
        text = units.get(u, "") + "".join(drop_ins.get(u, ()))
        user = last(text, "User")
        dynamic = last(text, "DynamicUser").lower() in ("yes", "y", "true", "t", "on", "1")
        root = not dynamic and user in ("", "root", "0")
        if u in ROOT_SERVICES:
            if not root:
                how = "DynamicUser=" + last(text, "DynamicUser") if dynamic else "User=" + user
                out.append((u, f"it no longer runs as root ({how}), but ROOT_SERVICES says it does: take it out"))
        elif dynamic:
            out.append((u, "DynamicUser=: dbus-daemon refuses its users, no other unit can join its group, and the "
                           "number its files are owned by is not kept: a user of its own, which a recipe of the layer adds"))
        elif root:
            out.append((u, "it runs as root, every file, socket and device of the phone open to a bug in it: a user of "
                           f"its own (User=), which a recipe of the layer adds with a number of {SERVICE_IDS.start}-"
                           f"{SERVICE_IDS.stop - 1}"))
        elif user not in users:
            out.append((u, f"User={user}, which no recipe of the layer adds (USERADD_PARAM)"))
        elif users[user][1] is not None and users[user][1] not in SERVICE_IDS:
            out.append((u, f"User={user} is {users[user][1]}, not one of the services' numbers "
                           f"({SERVICE_IDS.start}-{SERVICE_IDS.stop - 1})"))
        else:
            out += [(u, f"{d}: the boot's tmpfiles.d does not give it to {user} whole (Z {d} - {user} {user} -): "
                        "an image from before StateDirectory= that the phone went back to leaves root's files in it, "
                        "under a top systemd takes for handed over") for d in state_dirs(text) if owned.get(d) != user]
    for u in sorted(ROOT_SERVICES.keys() - named):
        out.append((u, "ROOT_SERVICES names it, but it is no long-running service of OOM_SCORES"))
    return out


TELEPHONYD = "phone-telephonyd.service"
# The name telephonyd's clients dial (svc.TelephonydSock in the run
# directory): the Shell, phone-smsd, phone-nfcd, phone-audiod.
TELEPHONYD_DIALED = "/run/phone/telephonyd.sock"


def telephonyd_paths(units, drop_ins, tmpfiles):
    """What keeps phone-telephonyd, a user of its own, on the paths ModemManager
    and its clients take (its unit and ModemManager's drop-ins: {unit: text},
    {unit: [drop-in text]}; tmpfiles: the layer's tmpfiles.d texts): its
    socket and its emergency numbers' file (--socket, --emergency-file) in
    its RuntimeDirectory=, kept as it restarts (RuntimeDirectoryPreserve=yes)
    and searchable by all (RuntimeDirectoryMode=), the numbers readable by
    all (UMask=); ModemManager's MM_EMERGENCY_NUMBERS_FILE that file; a
    tmpfiles.d L line linking TELEPHONYD_DIALED to the socket; [why]."""
    text = units.get(TELEPHONYD)
    if text is None:
        return []
    text += "".join(drop_ins.get(TELEPHONYD, ()))

    def last(key, default=""):
        found = re.findall(rf"^{key}=(.*)$", text, re.M)
        return found[-1].strip() if found else default

    out = []
    args = last("ExecStart").split()
    flags = {k: v for k, v in zip(args, args[1:]) if k in ("--socket", "--emergency-file")}
    run_dirs = ["/run/" + w.strip("/") for w in last("RuntimeDirectory").split()]
    for flag in ("--socket", "--emergency-file"):
        path = flags.get(flag)
        if path is None:
            out.append(f"ExecStart= has no {flag}: telephonyd puts it in --run-dir (/run/phone), which is root's, "
                       "and phone-telephonyd is not")
        elif os.path.dirname(path) not in run_dirs:
            out.append(f"{flag} {path} is not in its RuntimeDirectory= ({', '.join(run_dirs) or 'none'}): "
                       "/run/phone is root's, and phone-telephonyd is not")
    if not run_dirs:
        return out
    if last("RuntimeDirectoryPreserve").lower() not in ("yes", "restart"):
        out.append("its runtime directory goes as it stops (RuntimeDirectoryPreserve=yes): while it restarts "
                   "ModemManager has no emergency numbers of the country, and refuses an emergency call off the "
                   "network to a number only they list")
    if int(last("RuntimeDirectoryMode", "0755"), 8) & 0o001 == 0:
        out.append(f"RuntimeDirectoryMode={last('RuntimeDirectoryMode')}: ModemManager (root without "
                   "CAP_DAC_OVERRIDE) cannot reach the emergency numbers in it")
    if int(last("UMask", "0022"), 8) & 0o004:
        out.append(f"UMask={last('UMask')}: the emergency numbers' file is not readable by ModemManager (root "
                   "without CAP_DAC_OVERRIDE)")
    emergency = flags.get("--emergency-file")
    mm = re.findall(r"^Environment=.*\bMM_EMERGENCY_NUMBERS_FILE=(\S+)", "".join(drop_ins.get("ModemManager.service", ())),
                    re.M)
    if emergency and (mm[-1:] or [None])[0] != emergency:
        out.append(f"ModemManager reads the emergency numbers from {mm[-1] if mm else 'nowhere'} "
                   f"(MM_EMERGENCY_NUMBERS_FILE), telephonyd writes them to {emergency}: off the network it refuses "
                   "the country's numbers (patch 0017)")
    sock = flags.get("--socket")
    links = {link.rstrip("/"): os.path.normpath(os.path.join(os.path.dirname(link), target))
             for t in tmpfiles for link, target in re.findall(r"^L\+?\s+(\S+)\s+\S+\s+\S+\s+\S+\s+\S+\s+(\S+)", t, re.M)}
    if sock and sock != TELEPHONYD_DIALED and links.get(TELEPHONYD_DIALED) != sock:
        out.append(f"no tmpfiles.d L line links {TELEPHONYD_DIALED}, which its clients dial, to {sock}")
    return out


# Where kario's Go services serve, phone-<name> on <name>.sock (--run-dir,
# wire's listen), and where the Shell finds them.
RUN_DIR = "/run/phone"


def run_dir_sockets(units, drop_ins, sockets):
    """The long-running services of OOM_SCORES of the layer ({unit: text},
    {unit: [drop-in text]}) that run as a user of their own (User=, not
    root) and serve in RUN_DIR: on a --socket of their own there, or on
    --run-dir RUN_DIR (no --socket) without a socket unit of the layer
    (sockets: {unit: text}), phone-<name>.socket listening on
    RUN_DIR/<name>.sock, that makes their socket before they start
    (After=): RUN_DIR is root's, and they cannot make it there; [(unit,
    why)]."""
    named = {n for names in OOM_SCORES.values() for n in names}
    out = []
    for u in sorted(named & units.keys()):
        text = units[u] + "".join(drop_ins.get(u, ()))
        user = (re.findall(r"^User=(.*)$", text, re.M) or [""])[-1].strip()
        args = (re.findall(r"^ExecStart=(.*)$", text, re.M) or [""])[-1].split()
        if user in ("", "root", "0"):
            continue
        if any(a.split("=")[0] == "--socket" for a in args):
            own = [b for a, b in zip(args, args[1:]) if a == "--socket"] + [
                a.partition("=")[2] for a in args if a.startswith("--socket=")]
            if own and os.path.dirname(own[-1]) == RUN_DIR:
                out.append((u, f"it makes its socket {own[-1]} as {user}, but {RUN_DIR} is root's: in its "
                               "RuntimeDirectory=, a tmpfiles.d L line at the name its clients dial"))
            continue
        here = f"--run-dir={RUN_DIR}" in args or any(a == "--run-dir" and b == RUN_DIR for a, b in zip(args, args[1:]))
        if not here:
            continue
        name = u.removesuffix(".service")
        path = f"{RUN_DIR}/{name.removeprefix('phone-')}.sock"
        listens = [v.strip() for v in re.findall(r"^ListenStream=(.*)$", sockets.get(name + ".socket", ""), re.M)]
        if path not in listens:
            out.append((u, f"it serves on {path} as {user}, but no {name}.socket of the layer listens there: "
                           f"{RUN_DIR} is root's, and it cannot make its socket there"))
        elif name + ".socket" not in " ".join(re.findall(r"^After=(.*)$", text, re.M)).split():
            out.append((u, f"not after {name}.socket (After=): started before it listens, it gets no socket from "
                           f"systemd and cannot make one in {RUN_DIR}"))
    return out


# The HAL host's binderfs (dev-binderfs.mount), the group its device is
# given to, and the unit that gives it: binderfs makes its nodes root's and
# 0600 (binder-control's BINDER_CTL_ADD), takes no owner or mode at the
# mount (max= and stats= alone) and tells udev nothing of them.
HAL_BINDERFS = "/dev/binderfs"
HAL_GROUP = "phone-hal"
HAL_SERVICEMANAGER = "phone-hal-servicemanager.service"


def hal_binder_groups(units, drop_ins):
    """The long-running services of OOM_SCORES of the layer ({unit: text},
    {unit: [drop-in text]}) that run as a user of their own and open a
    device of HAL_BINDERFS (their ExecStart= names it) but are not of
    HAL_GROUP (Group=, SupplementaryGroups=); and HAL_SERVICEMANAGER, when
    such a service opens a device that no step of its unit run as root
    (ExecStartPre=+) makes and gives to HAL_GROUP (--make HAL_GROUP
    <device>): binder-control and what it makes are root's alone; [(unit,
    why)]."""
    named = {n for names in OOM_SCORES.values() for n in names}
    out, opened = [], {}
    for u in sorted(named & units.keys()):
        text = units[u] + "".join(drop_ins.get(u, ()))
        user = (re.findall(r"^User=(.*)$", text, re.M) or [""])[-1].strip()
        args = (re.findall(r"^ExecStart=(.*)$", text, re.M) or [""])[-1].split()
        devices = [a for a in args if a.startswith(HAL_BINDERFS + "/")]
        if user in ("", "root", "0") or not devices:
            continue
        opened.setdefault(devices[0], []).append(u)
        supplementary = []
        for v in re.findall(r"^SupplementaryGroups=(.*)$", text, re.M):
            supplementary = supplementary + v.split() if v.strip() else []
        group = (re.findall(r"^Group=(.*)$", text, re.M) or [""])[-1].strip()
        if HAL_GROUP not in supplementary + [group]:
            out.append((u, f"it opens {devices[0]} as {user}, not of {HAL_GROUP} (SupplementaryGroups=): the device "
                           f"is root's and {HAL_GROUP}'s alone (0660)"))
    made = set()
    sm = units.get(HAL_SERVICEMANAGER, "") + "".join(drop_ins.get(HAL_SERVICEMANAGER, ()))
    for line in re.findall(r"^ExecStartPre=(.*)$", sm, re.M):
        prefix = re.match(r"[-@:+!|]*", line).group(0)
        words = line[len(prefix):].split()
        if not words:
            made = set()
        elif "+" in prefix and len(words) == 4 and words[1:3] == ["--make", HAL_GROUP]:
            made.add(words[3])
    for d, us in sorted(opened.items()):
        if d not in made:
            out.append((HAL_SERVICEMANAGER, f"{' '.join(us)} open {d} as users of their own, but no step of its unit "
                                            f"run as root (ExecStartPre=+... --make {HAL_GROUP} {d}) gives it to "
                                            f"{HAL_GROUP}: binderfs makes it root's and 0600, and binder-control is "
                                            "root's alone"))
    return out


# How one of kario's Go programs answers each caller by who it is: wire's
# ServeGated reads who opened each connection (SO_PEERCRED) and asks the
# program's gate before every request; a program systemd starts for one
# connection (Accept=yes) reads who opened it with wire.PeerOfFile.
GATED_SERVE = re.compile(r"\bwire\.(?:ServeGated|PeerOfFile)\(")
# kario's programs in C that answer by who is calling too, and the file
# that shows it: it reads who opened each connection (SO_PEERCRED) and
# refuses all but the user its unit names. The HAL host's radio relay
# takes telephonyd's connections alone (docs/17 §5.8).
PEER_CHECKED = {"phone-hal-radio": "halhost/src/relay.c"}
PEER_CRED = re.compile(r"\bSO_PEERCRED\b")


def socket_openers(text):
    """Whom but root a socket unit (its text, drop-ins after it) lets
    connect: a SocketUser= other than root, the group of a SocketMode= with
    the group's write, everyone with the others' write (connect() asks for
    write; systemd's mode when none is set is 0666), everyone to an
    abstract socket (no file mode); "" for nobody, or for a socket of no
    file (a port)."""
    listens = [v.strip() for v in re.findall(r"^Listen(?:Stream|SequentialPacket|Datagram)=(.*)$", text, re.M)]

    def last(key, default):
        found = re.findall(rf"^{key}=(.*)$", text, re.M)
        return (found[-1].strip() or default) if found else default
    if any(v.startswith("@") for v in listens):
        return "everyone (an abstract socket has no file mode)"
    if not any(v.startswith("/") for v in listens):
        return ""
    user, group, mode = last("SocketUser", "root"), last("SocketGroup", "root"), last("SocketMode", "0666")
    try:
        bits = int(mode, 8)
    except ValueError:
        return f"whoever SocketMode={mode} (no octal mode) lets"
    who = []
    if user not in ("root", "0") and bits & 0o200:
        who.append(f"the user {user}")
    if bits & 0o020:
        who.append(f"the group {group}")
    if bits & 0o002:
        who.append("everyone")
    return " and ".join(who)


def go_packages(repo):
    """{program: its package's directory in repo} for kario's Go programs:
    the commands of cmd/ and the programs kario-system's table runs."""
    cmd = os.path.join(repo, "cmd")
    out = {d: "cmd/" + d for d in os.listdir(cmd) if os.path.isdir(os.path.join(cmd, d))}
    with open(os.path.join(cmd, "kario-system", "main.go"), encoding="utf-8") as f:
        text = f.read()
    dirs = {p.rsplit("/", 1)[-1]: p for p in re.findall(r'"github\.com/kario-os/kario/([\w/-]+)"', text)}
    for prog, pkg in re.findall(r'^\s*"([\w-]+)":\s*(\w+)\.Main,', text, re.M):
        if pkg in dirs:
            out[prog] = dirs[pkg]
    return out


def go_source(d):
    """The Go files of the package in directory d, its tests left out, as
    one text."""
    text = ""
    for n in sorted(os.listdir(d)):
        if n.endswith(".go") and not n.endswith("_test.go"):
            with open(os.path.join(d, n), encoding="utf-8") as f:
                text += f.read()
    return text


def unchecked_callers(units, drop_ins, sockets, packages, source, read=None):
    """The socket units of the layer (sockets: {unit: text}) that let others
    than root connect (socket_openers) to a service (the socket's Service=,
    else the service of its name; units: {unit: text}, drop_ins: {unit:
    [drop-in text]}) running none of kario's Go programs (packages:
    {program: its package's directory}) that serves with wire.ServeGated,
    or reads who opened the one connection it is started for
    (wire.PeerOfFile; GATED_SERVE; source: the Go files of a directory,
    its tests left out), and none of PEER_CHECKED whose file reads
    SO_PEERCRED (read: a file of the repository's text; None, none
    taken): else each of them may call whatever root may (keystored's
    socket lets phone-pushd's group in, for the push identity's
    attestation alone); [(socket, why)]."""
    out = []
    for s in sorted(sockets):
        text = sockets[s] + "".join(drop_ins.get(s, ()))
        who = socket_openers(text)
        if not who:
            continue
        accept = (re.findall(r"^Accept=(.*)$", text, re.M) or ["no"])[-1].strip().lower() in ("yes", "true", "on", "1")
        name = s.removesuffix(".socket")
        service = (re.findall(r"^Service=(.*)$", text, re.M) or [name + ("@.service" if accept else ".service")])[-1].strip()
        start = (re.findall(r"^ExecStart=(.*)$", units.get(service, "") + "".join(drop_ins.get(service, ())), re.M)
                 or [""])[-1].split()
        prog = os.path.basename(start[0].lstrip("-@:+!")) if start else ""
        if prog in PEER_CHECKED and read is not None:
            if not PEER_CRED.search(read(PEER_CHECKED[prog])):
                out.append((s, f"lets {who} connect, but {prog} ({PEER_CHECKED[prog]}) does not read who is calling "
                               "(SO_PEERCRED): each of them may call whatever root may"))
        elif prog not in packages:
            out.append((s, f"lets {who} connect, but {service} runs {prog or 'nothing the layer has'}, none of kario's "
                           "Go programs, which answer by who is calling (wire.ServeGated): each of them may call "
                           "whatever root may"))
        elif not GATED_SERVE.search(source(packages[prog])):
            out.append((s, f"lets {who} connect, but {prog} ({packages[prog]}) does not look at who is calling "
                           "(wire.ServeGated): each of them may call whatever root may"))
    return out


def capability_set(text, key):
    """A capability setting of a unit (its drop-ins appended), merged as
    systemd does: an empty assignment, a ~ alone, or the first list (of
    AmbientCapabilities= also any while it is empty) replaces what is
    there, a later list adds to it, or with ~ takes from it; (every
    capability but the names, the names), or None when it is not set."""
    got = None
    for v in re.findall(rf"^{key}=(.*)$", text, re.M):
        invert, names = v.strip().startswith("~"), frozenset(v.strip().lstrip("~").split())
        if not names or got is None or (key == "AmbientCapabilities" and got == (False, frozenset())):
            got = (invert, names)
        elif got[0]:
            got = (True, got[1] | names) if invert else (True, got[1] - names)
        else:
            got = (False, got[1] - names) if invert else (False, got[1] | names)
    return got


def unnarrowed_users(units, drop_ins):
    """The long-running services of OOM_SCORES that run as a user of their
    own (User=, not root), read as the layer has them ({unit: text}, {unit:
    [drop-in text]}), whose bounding set is not what they are given
    (CapabilityBoundingSet=, AmbientCapabilities=: capability_set), or
    whose kernel's tunables and helpers are writable by permissions alone:
    no ProtectKernelTunables=yes, but TUNABLES_KEPT's, which have
    KERNEL_TUNABLES read-only (ReadOnlyPaths=); those of KERNEL_TUNABLES
    under /sys not read-only (ReadOnlyPaths=) where ProtectKernelTunables=
    yes meets no PrivateNetwork=yes, which leaves /sys as it was (systemd
    259); or a writable path at, under or above one of KERNEL_TUNABLES;
    those of TUNABLES_KEPT with
    ProtectKernelTunables=yes or running as root; and the names of
    TUNABLES_KEPT that are no long-running service of OOM_SCORES; [(unit,
    why)]."""
    def show(caps):
        return (("every capability but " if caps[0] else "") + " ".join(sorted(caps[1]))) or "none"
    named = {n for names in OOM_SCORES.values() for n in names}
    out = []
    for u in sorted(named & (units.keys() | drop_ins.keys())):
        text = units.get(u, "") + "".join(drop_ins.get(u, ()))
        user = (re.findall(r"^User=(.*)$", text, re.M) or [""])[-1].strip()
        if user in ("", "root", "0"):
            if u in TUNABLES_KEPT:
                out.append((u, "it runs as root, but TUNABLES_KEPT names it: take it out"))
            continue
        bounding = capability_set(text, "CapabilityBoundingSet")
        given = capability_set(text, "AmbientCapabilities") or (False, frozenset())
        if bounding is None:
            out.append((u, "it keeps every capability in its bounding set (no CapabilityBoundingSet=), for a program "
                           "it runs that has file capabilities or is setuid: CapabilityBoundingSet= with what "
                           "AmbientCapabilities= gives it alone"))
        elif bounding != given:
            out.append((u, f"its bounding set ({show(bounding)}) is not what AmbientCapabilities= gives it "
                           f"({show(given)}): CapabilityBoundingSet= with those alone"))
        protect = (re.findall(r"^ProtectKernelTunables=(.*)$", text, re.M) or [""])[-1].strip().lower()
        protected = protect in ("yes", "y", "true", "t", "on", "1")
        _, paths = unit_paths(text)
        if protected and u in TUNABLES_KEPT:
            out.append((u, "ProtectKernelTunables=yes, but TUNABLES_KEPT says it keeps it off: take it out"))
        elif not protected and u not in TUNABLES_KEPT:
            out.append((u, "the kernel's tunables and helpers (core_pattern, modprobe), which run what is written "
                           "there outside every sandbox, are writable for it by permissions alone "
                           "(ProtectKernelTunables=yes)"))
        elif not protected:
            out += [(u, f"{t} is writable for it by permissions alone: TUNABLES_KEPT keeps ProtectKernelTunables= "
                        f"off for it, {t} read-only all the same (ReadOnlyPaths={t})")
                    for t in KERNEL_TUNABLES if reach("", paths, t) == "write"]
        elif not unit_network(text)[0]:
            out += [(u, f"{t} is writable for it by permissions alone: ProtectKernelTunables=yes makes /sys "
                        "read-only only in a network namespace of its own (PrivateNetwork=yes, for which systemd "
                        "mounts sysfs anew), a read-only root (ProtectSystem=strict) or not, and leaves it as it "
                        f"was otherwise (ReadOnlyPaths={t})")
                    for t in KERNEL_TUNABLES if t.startswith("/sys/") and reach("", paths, t) == "write"]
        out += [(u, f"{p} is writable for it, the kernel's tunables and helpers with it (ReadWritePaths=, "
                    "BindPaths=)") for p in sorted(paths) if paths[p] == "write"
                and any(p == t or p.startswith(t + "/") or t.startswith(p.rstrip("/") + "/") for t in KERNEL_TUNABLES)]
    for u in sorted(TUNABLES_KEPT.keys() - named):
        out.append((u, "TUNABLES_KEPT names it, but it is no long-running service of OOM_SCORES"))
    return out


def setting(text, key):
    """The last value a unit (its drop-ins appended) gives key, or ""."""
    found = re.findall(rf"^{key}=(.*)$", text, re.M)
    return found[-1].strip() if found else ""


def namespaces_allowed(text):
    """The namespace types a unit (its drop-ins appended) lets its service
    make or join, merged as systemd merges RestrictNamespaces=: yes none,
    no every one, an empty assignment every one until the next list, the
    first list those it names (~: every one but those), a later list adds
    them (~: takes them away); one naming a type systemd does not know is
    ignored."""
    allowed = None
    for v in re.findall(r"^RestrictNamespaces=(.*)$", text, re.M):
        v = v.strip()
        invert, names = v.startswith("~"), frozenset(v.lstrip("~").split())
        if v.lower() in YES:
            allowed = frozenset()
        elif v.lower() in NO:
            allowed = NAMESPACES
        elif not v:
            allowed = None
        elif names <= NAMESPACES:
            if allowed is None:
                allowed = NAMESPACES - names if invert else names
            else:
                allowed = allowed - names if invert else allowed | names
    return NAMESPACES if allowed is None else allowed


def syscall_filter(text):
    """A unit's system call filter (its drop-ins appended), merged as
    systemd merges SystemCallFilter=: an empty assignment resets it, the
    first list says whether only what it names passes (an allow list) or
    all but that (~), a later one adds to that list or takes from it;
    (allow list or not, the names it adds, without their :errno), or None
    when there is none."""
    got = None
    for v in re.findall(r"^SystemCallFilter=(.*)$", text, re.M):
        v = v.strip()
        if not v:
            got = None
            continue
        invert, names = v.startswith("~"), frozenset(n.split(":")[0] for n in v.lstrip("~").split())
        if got is None:
            got = (not invert, names)
        elif got[0] != invert:
            got = (got[0], got[1] | names)
    return got


def syscall_archs(text):
    """The architectures whose system calls a unit (its drop-ins appended)
    lets its service make, merged as systemd merges
    SystemCallArchitectures=: an empty assignment resets them, a list adds
    to them; empty, every one the kernel takes."""
    archs = set()
    for v in re.findall(r"^SystemCallArchitectures=(.*)$", text, re.M):
        archs = archs | set(v.split()) if v.strip() else set()
    return archs


def clone_namespaces(source):
    """The namespace types Go source (one text) starts a process in: the
    CLONE_NEW flags of its Cloneflags assignments."""
    return frozenset(CLONE_NAMESPACES[f] for line in re.findall(r"\bCloneflags\s*[:=]\s*(.*)", source)
                     for f in re.findall(r"\bCLONE_NEW[A-Z]+\b", line) if f in CLONE_NAMESPACES)


def unconfined_users(units, drop_ins):
    """The long-running services of OOM_SCORES that run as a user of their
    own (User=, not root), read as the layer has them ({unit: text}, {unit:
    [drop-in text]}), that a setuid program they run raises (no
    NoNewPrivileges=yes), that may make or join namespaces
    (namespaces_allowed: RestrictNamespaces=yes), whose system calls may be
    another architecture's (SystemCallArchitectures=native alone), or that
    have no allow list of system calls (syscall_filter: SystemCallFilter=)
    or one naming more than @system-service and what SYSCALLS_BEYOND gives
    them; those of SYSCALLS_BEYOND whose filter names less than it says,
    or that run as root; and the names of SYSCALLS_BEYOND that are no
    long-running service of OOM_SCORES; [(unit, why)]."""
    named = {n for names in OOM_SCORES.values() for n in names}
    out = []
    for u in sorted(named & (units.keys() | drop_ins.keys())):
        text = units.get(u, "") + "".join(drop_ins.get(u, ()))
        if setting(text, "User") in ("", "root", "0"):
            if u in SYSCALLS_BEYOND:
                out.append((u, "it runs as root, but SYSCALLS_BEYOND names it: take it out"))
            continue
        if setting(text, "NoNewPrivileges").lower() not in YES:
            out.append((u, "a setuid-root program it runs has uid 0, which keystored and the other services take for "
                           "root, and root's files with it; a program with file capabilities has those its bounding "
                           "set keeps (NoNewPrivileges=yes)"))
        allowed = namespaces_allowed(text)
        if allowed:
            out.append((u, f"it may make or join namespaces ({' '.join(sorted(allowed))}): in a user namespace of its "
                           "own it holds every capability, and reaches the kernel code that asks for one there, "
                           "root's alone outside (RestrictNamespaces=yes)"))
        archs = syscall_archs(text)
        if archs != {"native"}:
            out.append((u, "its system calls may be those of " + (" ".join(sorted(archs)) if archs else
                           "every architecture the kernel takes (32-bit ARM's on the phones' arm64)") +
                           ", the kernel's compatibility code the least used (SystemCallArchitectures=native)"))
        beyond = frozenset(SYSCALLS_BEYOND.get(u, ("",))[0].split())
        f = syscall_filter(text)
        if not f or not f[0]:
            out.append((u, "every system call is open to it, the kernel's least used among them (no "
                           "SystemCallFilter= allow list): SystemCallFilter=@system-service" +
                           "".join(" " + n for n in sorted(beyond)) + ", with what SYSCALLS_BEYOND gives it"))
            continue
        if f[1] - {"@system-service"} - beyond:
            out.append((u, f"its system call filter names {' '.join(sorted(f[1] - {'@system-service'} - beyond))} "
                           "besides @system-service, which SYSCALLS_BEYOND does not give it"))
        if beyond - f[1]:
            out.append((u, f"SYSCALLS_BEYOND gives it {' '.join(sorted(beyond - f[1]))}, which its system call "
                           "filter does not name: take it out"))
    for u in sorted(SYSCALLS_BEYOND.keys() - named):
        out.append((u, "SYSCALLS_BEYOND names it, but it is no long-running service of OOM_SCORES"))
    return out


def unconfined_starters(units, drop_ins, source):
    """The long-running services of SANDBOX_STARTERS, read as the layer has
    them ({unit: text}, {unit: [drop-in text]}), whose system calls may be
    another architecture's (syscall_archs: SystemCallArchitectures=native
    alone), that may make or join namespaces the Cloneflags of the Go
    package it names do not make for the helper, or not all of those
    (namespaces_allowed, clone_namespaces; source: the Go files of a
    directory, its tests left out), or whose sockets may be of families
    it does not give them, or not of all it gives (unit_network:
    RestrictAddressFamilies=); those of it whose package makes no
    namespace, or that run as a user of their own (unconfined_users'); and
    its names that are no long-running service of OOM_SCORES; [(unit,
    why)]."""
    named = {n for names in OOM_SCORES.values() for n in names}
    out = []
    for u in sorted(SANDBOX_STARTERS.keys() & named & (units.keys() | drop_ins.keys())):
        text = units.get(u, "") + "".join(drop_ins.get(u, ()))
        if setting(text, "User") not in ("", "root", "0"):
            out.append((u, "it runs as a user of its own, which unconfined_users holds to RestrictNamespaces=yes, but "
                           "SANDBOX_STARTERS names it: take it out"))
            continue
        package, families, _ = SANDBOX_STARTERS[u]
        archs = syscall_archs(text)
        if archs != {"native"}:
            out.append((u, "its system calls may be those of " + (" ".join(sorted(archs)) if archs else
                           "every architecture the kernel takes (32-bit ARM's on the phones' arm64)") +
                           ", root's with CAP_SYS_ADMIN into the kernel's compatibility code, the least used "
                           "(SystemCallArchitectures=native)"))
        try:
            want = clone_namespaces(source(package))
        except FileNotFoundError:
            want = frozenset()
        allowed = namespaces_allowed(text)
        made = f"RestrictNamespaces={' '.join(sorted(want))}, as {package}'s Cloneflags make them"
        if not want:
            out.append((u, f"{package}, where SANDBOX_STARTERS says its helper's namespaces are made, makes none (no "
                           "Cloneflags, or no such package): name the package that makes them"))
        elif allowed - want:
            extra = allowed - want
            out.append((u, f"it may make or join namespaces phone-sandbox makes its helper none of "
                           f"({' '.join(sorted(extra))}): kernel code neither needs" +
                           ("; in a user namespace a process holds every capability" if "user" in extra else "") +
                           f" ({made})"))
        if want - allowed:
            out.append((u, "it may not make namespaces phone-sandbox makes its helper "
                           f"({' '.join(sorted(want - allowed))}): the helper's start fails with EPERM ({made})"))
        given = frozenset(families.split())
        _, allow, got = unit_network(text)
        if not allow:
            out.append((u, "its sockets, and its helper's, may be of every address family" +
                           (f" but {' '.join(sorted(got))}" if got else "") +
                           " (no RestrictAddressFamilies= allow list), the kernel's least used protocols among them: "
                           f"RestrictAddressFamilies={' '.join(sorted(given))}, as SANDBOX_STARTERS gives it"))
            continue
        if got - given:
            out.append((u, f"its sockets, and its helper's, may be of {' '.join(sorted(got - given))} besides "
                           f"{' '.join(sorted(given))}, which SANDBOX_STARTERS does not give it"))
        if given - got:
            out.append((u, f"SANDBOX_STARTERS gives it {' '.join(sorted(given - got))}, which its "
                           "RestrictAddressFamilies= leaves out: take it out of one, or put it in the other"))
    for u in sorted(SANDBOX_STARTERS.keys() - named):
        out.append((u, "SANDBOX_STARTERS names it, but it is no long-running service of OOM_SCORES"))
    return out


def unrestricted_families(units, drop_ins):
    """The layer's services that run as a user of their own (User=, not
    root), read as the layer has them ({unit: text}, {unit: [drop-in
    text]}), whose sockets may be of every address family (no
    RestrictAddressFamilies= allow list: unit_network), or of families
    besides AF_UNIX that NETWORK_USERS does not give them; and those of
    NETWORK_USERS whose sockets are AF_UNIX alone, or that run as root;
    [(unit, why)]."""
    out = []
    for u in sorted(units.keys() | drop_ins.keys()):
        text = units.get(u, "") + "".join(drop_ins.get(u, ()))
        if setting(text, "User") in ("", "root", "0"):
            if u in NETWORK_USERS:
                out.append((u, "it runs as root, but NETWORK_USERS names it: take it out"))
            continue
        _, allow, families = unit_network(text)
        if not allow:
            out.append((u, "its sockets may be of every address family" +
                           (f" but {' '.join(sorted(families))}" if families else "") +
                           " (no RestrictAddressFamilies= allow list), the kernel's least used protocols among them: "
                           "RestrictAddressFamilies=AF_UNIX, with what NETWORK_USERS gives it"))
        elif families - {"AF_UNIX"} and u not in NETWORK_USERS:
            out.append((u, f"its sockets may be of {' '.join(sorted(families - {'AF_UNIX'}))} besides AF_UNIX, which "
                           "NETWORK_USERS does not give it"))
        elif not families - {"AF_UNIX"} and u in NETWORK_USERS:
            out.append((u, "its sockets are AF_UNIX alone, but NETWORK_USERS gives it more: take it out"))
    return out


def open_devices(text):
    """Why a unit or a drop-in (its text alone) that gives its service
    CAP_NET_ADMIN (AmbientCapabilities=: capability_set) leaves the devices
    open to it: no DevicePolicy=closed (or strict) of its own; None when it
    gives no CAP_NET_ADMIN or closes them."""
    given = capability_set(text, "AmbientCapabilities")
    if not given or given[0] == ("CAP_NET_ADMIN" in given[1]):
        return None
    policy = setting(text, "DevicePolicy")
    if policy in ("closed", "strict"):
        return None
    return (f"it gives CAP_NET_ADMIN with {'DevicePolicy=' + policy if policy else 'no DevicePolicy='}: every "
            "device node its user may open is open to it, /dev/net/tun (0666) for interfaces that take the phone's "
            "traffic: DevicePolicy=closed, and DeviceAllow= for the nodes it opens")


# phone-nfcd's udev rules, in its recipe's files (phone-fw).
NFCD_RULES = os.path.join("recipes-phone", "phone-fw", "files", "60-phone-nfcd.rules")


def unruled_nfc_nodes(boards, rules):
    """The device nodes phone-nfcd opens that boards name ({board id: its
    table}: the raw NCI controller, nfc = "nci:/dev/<node>", and the eSE's
    SPI, nfc_ese = "spi:/dev/<node>") that no line of rules (phone-nfcd's
    udev rules, their text) gives phone-nfcd's group by the node's kernel
    name (KERNEL==, a glob, | between alternatives); [(board id, key,
    node)]."""
    names = []
    for line in rules.splitlines():
        if not line.lstrip().startswith("#") and re.search(r'\bGROUP="phone-nfcd"', line):
            names += [p for k in re.findall(r'\bKERNEL=="([^"]*)"', line) for p in k.split("|")]
    out = []
    for board, table in sorted(boards.items()):
        for key, prefix in (("nfc", "nci:"), ("nfc_ese", "spi:")):
            spec = table.get(key)
            node = spec.removeprefix(prefix) if isinstance(spec, str) and spec.startswith(prefix) else ""
            if node and not any(fnmatch.fnmatchcase(os.path.basename(node), n) for n in names):
                out.append((board, key, node))
    return out


SERVICES = "/usr/share/phone/services/"
UNIT_FILE = re.compile(r"\.(?:service|socket|timer|path|mount|target)(?:\.d/[^/]+\.conf)?$")


def service_marks(recipe):
    """The marks phone-services' do_install leaves under SERVICES, one for
    each service services.env names: the <variable>:<mark> words of its
    loop that touches ${s##*:} there."""
    out = set()
    for var, words, body in re.findall(r"^\s*for (\w+) in ([^;\n]*); do\n(.*?)^\s*done$", recipe, re.M | re.S):
        if f"/phone/services/${{{var}##*:}}" in body:
            out |= {w.rsplit(":", 1)[-1] for w in words.split()}
    return out


def service_mark_conditions(text):
    """The marks under SERVICES a unit's (or drop-in's) ConditionPathExists
    names, and whether it skips itself on the mark (!) or without it:
    [(mark, negated)]. The files there with an extension are the product's
    certificates and keys (*.pem, *.pub), not marks."""
    return [(m.group(2), m.group(1) == "!") for m in
            re.finditer(rf"^ConditionPathExists=\|?(!?){re.escape(SERVICES)}([\w-]+)\s*$", text, re.M)]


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


# oe-core's busybox defconfig, the image's, leaves FEATURE_FANCY_HEAD and
# INCLUDE_SUSv2 out: its head takes -n N alone (its tail, with
# FEATURE_FANCY_TAIL, takes -NUM as well).
SHELL_COMMAND = r"(?:^|[|;&(`{!]|\b(?:if|elif|while|until|then|do|else|exec|xargs|command)[ \t]|^Exec\w*=[-@:+!]*)[ \t]*(?:[\w./-]*/)?"
HEAD_CALL = re.compile(SHELL_COMMAND + r"head((?:[ \t]+-[^\s|;&)`]*)*)")
HEAD_TAKES = re.compile(r"-n(?:[^-]\S*)?|-")
# What a layer's files/ hold that the image's shell does not run: patches
# (upstream's code), C and Python, kernel and U-Boot configuration, device
# trees, a module's Makefile.
NOT_RUN = PATCHES + (".c", ".h", ".py", ".cfg", ".dts", ".dtsi")


def installed(files):
    """The files of a layer's files/ directories (paths in the repository)
    the image may run as shell: scripts, the initramfs' sourced files,
    units' Exec lines, udev rules."""
    return [f for f in files if "files" in f.split("/")[:-1] and not f.endswith(NOT_RUN)
            and os.path.basename(f) != "Makefile"]


def head_refused(text):
    """The calls of head in a file the image runs that its busybox head
    refuses (the old -NUM, -c, -q, -v, a count from the end, -n -N, a long
    option): [(line number, the call)]."""
    out = []
    for n, line in enumerate(text.splitlines(), 1):
        if line.lstrip().startswith("#"):
            continue
        for m in HEAD_CALL.finditer(line):
            opts = m.group(1).split()
            opts = opts[:opts.index("--")] if "--" in opts else opts
            if not all(HEAD_TAKES.fullmatch(o) for o in opts):
                out.append((n, "head" + m.group(1)))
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
    recipe_texts = {}
    class_texts = {}
    warnings = []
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
        if f.endswith(".bbclass"):
            class_texts[name.removesuffix(".bbclass")] = text
        if f.endswith((".bb", ".bbappend")):
            recipe_dirs.setdefault(os.path.dirname(f), []).append(text)
            recipe_texts[f] = text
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
            if not kario and os.path.dirname(f) in FETCHED_COPIES:
                for p in copy_problems(text, FETCHED_COPIES[os.path.dirname(f)], lambda p: sha256_of(os.path.join(repo, p))):
                    bad.append(f"{f}: {p}")
    if not kario:
        for d in sorted(FETCHED_COPIES.keys() - {os.path.dirname(f) for f in recipe_texts if f.endswith(".bb")}):
            bad.append(f"scripts/yocto-check.py: FETCHED_COPIES names {d}, which has no recipe")
    if kario:
        for c in sorted(os.listdir(os.path.join(phone, "classes-recipe"))):
            if c.endswith(".bbclass"):
                with open(os.path.join(phone, "classes-recipe", c), encoding="utf-8") as fh:
                    class_texts.setdefault(c.removesuffix(".bbclass"), fh.read())
    tree_module = module
    if tree_module is None and os.path.isfile(os.path.join(repo, "go.mod")):
        with open(os.path.join(repo, "go.mod"), encoding="utf-8") as fh:
            m = re.search(r"^module\s+(\S+)", fh.read(), re.M)
        tree_module = m.group(1) if m else None
    for f, text in recipe_texts.items():
        if not f.endswith(".bb"):
            continue
        stem = os.path.basename(f).removesuffix(".bb")
        for a, more in recipe_texts.items():
            astem = os.path.basename(a).removesuffix(".bbappend")
            if a.endswith(".bbappend") and (astem == stem or ("%" in astem and stem.startswith(astem.split("%")[0]))):
                text += "\n" + more
        if not inherited(" ".join(re.findall(r"^inherit\s+(.+)$", text, re.M)).split(), class_texts) & GO_CLASSES:
            continue
        go_install = expander(text)(" ".join(value(text, "GO_INSTALL")) or "${GO_IMPORT}/...")
        if tree is None and tree_module and "..." in go_install:
            tree = tracked(repo, ".")
        binaries, unlisted = go_binaries(go_install, tree_module, tree or [],
                                         lambda p: open(os.path.join(repo, p), encoding="utf-8").read())
        for p in unlisted:
            warnings.append(f"{f}: GO_INSTALL's {p} is not of this tree, so the names of its programs are not known here: "
                            "only what goes into ${bindir}, ${sbindir}, ${libexecdir} or where do_install copies a program "
                            "is checked for INSANE_SKIP's ldflags")
        problems, unknown = go_split_packages(text, stem.split("_")[0], binaries)
        for p, n, held in problems:
            bad.append(f'{f}: package {n} takes {held} (FILES:{p}) without INSANE_SKIP:{p} += "ldflags": go.bbclass skips '
                       "that QA check for ${PN} alone, and do_package_qa stops the build on a Go program there without "
                       "GNU_HASH (the Go linker sets its own flags)")
        for why in unknown:
            warnings.append(f"{f}: {why}: yocto-check cannot tell whether a Go program goes into a package without "
                            'INSANE_SKIP:<package> += "ldflags"')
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
                bad.append(f"{f}: {problem}: every board's service would have it; what one board needs beyond that "
                           "goes into a helper phone-sku enables for it (SKU_ENABLED, docs/17 §5.8)")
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
    for u, why in services_given_up(units):
        bad.append(f"{unit_files[u]}: {why}: once given up, the phone goes without it until it restarts (docs/17 §5.6)")
    for u in wipe_races(units):
        bad.append(f"{unit_files[u]}: needs what a factory reset empties, without the default dependencies, and nothing "
                   "starts it after phone-wipe.service: the two run at once, and a wipe that fails leaves the data half "
                   "gone until the next boot (After=phone-wipe.service, or the wipe's Before=, docs/31 §11)")
    for u, a in wanted_modem_waits(units):
        bad.append(f"{unit_files[u]}: After={a}: the Shell on the screen wants it and has it only once the modem is up "
                   "(it connects to telephonyd whenever that comes, docs/39 §16.13)")
    if not kario:
        for u in RESTARTS_RESET:
            if u not in units:
                bad.append(f"yocto: no {u}, which RESTARTS_RESET names")
            elif restart_reset_unheard(units[u]):
                bad.append(f"{unit_files[u]}: systemd ignores the RESTART_RESET=1 its program sends once it has run a "
                           "minute, so RestartSteps= keeps every restart after a few crashes in a boot at its longest "
                           "(NotifyAccess=main, docs/17 §5.6)")
    services = os.path.join(phone, "recipes-phone", "phone-services")
    recipe = sorted(n for n in os.listdir(services) if n.startswith("phone-services_") and n.endswith(".bb"))[-1:]
    marks = service_marks(open(os.path.join(services, recipe[0]), encoding="utf-8").read()) if recipe else set()
    for f in files:
        if UNIT_FILE.search(f):
            for mark, negated in service_mark_conditions(open(os.path.join(repo, f), encoding="utf-8").read()):
                if mark not in marks:
                    then = "starts beside the product's own server too" if negated else "never starts"
                    bad.append(f"{f}: ConditionPathExists={'!' if negated else ''}{SERVICES}{mark}: phone-services writes no "
                               f"such mark (only {', '.join(sorted(marks)) or 'none'}), so the unit {then} (docs/11 §15)")
    for f in list(unit_files.values()) + [f for fs in unit_drop_ins(files).values() for f in fs]:
        problem = open_devices(open(os.path.join(repo, f), encoding="utf-8").read())
        if problem:
            bad.append(f"{f}: {problem} (docs/17 §5.8)")
    if not kario:
        drop_ins = unit_drop_ins(files)
        for f, u in offline_drop_ins(recipe_texts, drop_ins):
            bad.append(f"{f}: a drop-in for {u}, which OFFLINE_UNITS keeps off the network and without capabilities on "
                       "every board: what one board needs beyond that goes into a helper phone-sku enables for it "
                       "(SKU_ENABLED, docs/17 §5.8)")
        for f, why in sku_enabled_problems(recipe_texts):
            bad.append(f"{f}: {why} (docs/17 §5.8)")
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
        manager = {}
        for name, f in manager_drop_ins({f: open(os.path.join(repo, f), encoding="utf-8").read() for f in files
                                         if f.endswith((".bb", ".bbappend"))}).items():
            if f in files:
                manager[name] = open(os.path.join(repo, f), encoding="utf-8").read()
            else:
                bad.append(f"{f}: installed as system.conf.d/{name}, but not there")
        problem = stop_default_problem(manager)
        if problem:
            bad.append(f"yocto: {problem}: a power-off or a restart waits that long for any one service that does not "
                       "end on SIGTERM (docs/11 §5)")
        problem = core_default_problem(manager)
        if problem:
            bad.append(f"yocto: {problem}: a service's crash or watchdog abort may leave a core file with the numbers, "
                       "messages or keys it held, which nothing collects or removes (docs/17 §5.6)")
        journal = {}
        for name, f in manager_drop_ins({f: open(os.path.join(repo, f), encoding="utf-8").read() for f in files
                                         if f.endswith((".bb", ".bbappend"))}, JOURNAL_DROP_IN).items():
            if f in files:
                journal[name] = open(os.path.join(repo, f), encoding="utf-8").read()
            else:
                bad.append(f"{f}: installed as journald.conf.d/{name}, but not there")
        problem = journal_file_problem(journal)
        if problem:
            bad.append(f"yocto: {problem}: a journal file above 8M grows while journalctl reads it, and systemd 259's "
                       "journalctl takes one grown since it looked at its size for a truncated file and leaves it out "
                       "(docs/40 §13.8)")
        for u, got in core_limits(units, texts):
            bad.append(f"{unit_files.get(u) or drop_ins[u][-1]}: LimitCORE={got}: its crash or watchdog abort may leave "
                       "a core file with what it held, which nothing collects or removes (docs/17 §5.6)")
        for u, got in long_stops(units, texts):
            bad.append(f"{unit_files.get(u) or drop_ins[u][-1]}: stops in up to {got}: a power-off or a restart waits "
                       f"that long for it (STOP_MAX {STOP_MAX} s, docs/11 §5)")
        for u, got in upstream_stops_cut(texts):
            bad.append(f"{(drop_ins.get(u) or [u + '.d'])[-1]}: TimeoutStopSec={got or 'the default'}, not above its own "
                       f"stop ({UPSTREAM_STOPS[u]} s): the manager kills it in the middle (UPSTREAM_STOPS, docs/11 §5)")
        for u, why in unwatched(units):
            bad.append(f"{unit_files[u]}: {why} (UNWATCHED, docs/17 §5.6)")
        for u in sorted(UNWATCHED.keys() - units.keys()):
            bad.append(f"yocto: no {u}, which UNWATCHED names")
        for u, why in service_paths(units, texts):
            bad.append(f"{unit_files.get(u) or (drop_ins.get(u) or ['yocto'])[-1]}: {why} (docs/17 §5.7)")
        tmpfiles = [open(os.path.join(repo, f), encoding="utf-8").read() for f in files
                    if f.endswith(".conf") and "tmpfiles" in os.path.basename(f)]
        with open(os.path.join(phone, "conf", "layer.conf"), encoding="utf-8") as f:
            users, groups = accounts(recipe_texts, layer_variables(f.read()))
        for f, why in account_problems(users, groups):
            bad.append(f"{f}: {why} (docs/17 §5.8)")
        for u, why in service_users(units, texts, users, tmpfiles_owned(tmpfiles)):
            bad.append(f"{unit_files.get(u) or (drop_ins.get(u) or ['yocto'])[-1]}: {why} (docs/17 §5.8)")
        for why in telephonyd_paths(units, texts, tmpfiles):
            bad.append(f"{unit_files[TELEPHONYD]}: {why} (docs/17 §5.8)")
        sockets = {os.path.basename(f): open(os.path.join(repo, f), encoding="utf-8").read() for f in files
                   if f.endswith(".socket")}
        for u, why in run_dir_sockets(units, texts, sockets):
            bad.append(f"{unit_files[u]}: {why} (docs/17 §5.8)")
        for u, why in hal_binder_groups(units, texts):
            bad.append(f"{unit_files.get(u, 'yocto')}: {why} (docs/17 §5.8)")
        socket_files = {os.path.basename(f): f for f in files if f.endswith(".socket")}
        for s, why in unchecked_callers(units, texts, sockets, go_packages(repo),
                                        lambda d: go_source(os.path.join(repo, d)),
                                        lambda p: open(os.path.join(repo, p), encoding="utf-8").read()):
            bad.append(f"{socket_files[s]}: {why} (docs/17 §5.8)")
        for u, why in unnarrowed_users(units, texts):
            bad.append(f"{unit_files.get(u) or (drop_ins.get(u) or ['yocto'])[-1]}: {why} (docs/17 §5.8)")
        for u, why in unconfined_users(units, texts) + unrestricted_families(units, texts):
            bad.append(f"{unit_files.get(u) or (drop_ins.get(u) or ['yocto'])[-1]}: {why} (docs/17 §5.8)")
        for u in sorted(NETWORK_USERS.keys() - units.keys() - texts.keys()):
            bad.append(f"yocto: no {u}, which NETWORK_USERS names")
        for u, why in unconfined_starters(units, texts, lambda d: go_source(os.path.join(repo, d))):
            bad.append(f"{unit_files.get(u) or (drop_ins.get(u) or ['yocto'])[-1]}: {why} (docs/17 §5.8)")
        for u in sorted(SANDBOX_STARTERS.keys() - units.keys() - texts.keys()):
            bad.append(f"yocto: no {u}, which SANDBOX_STARTERS names")
        boards = {}
        for n in sorted(os.listdir(os.path.join(repo, "sku", "boards"))):
            if n.endswith(".toml"):
                with open(os.path.join(repo, "sku", "boards", n), "rb") as f:
                    boards[n.removesuffix(".toml")] = tomllib.load(f)
        try:
            with open(os.path.join(layer, NFCD_RULES), encoding="utf-8") as f:
                rules = f.read()
        except FileNotFoundError:
            rules = ""
        for b, key, node in unruled_nfc_nodes(boards, rules):
            bad.append(f"sku/boards/{b}.toml: {key} names {node}, which no line of yocto/meta-phone/{NFCD_RULES} gives "
                       "phone-nfcd's group (KERNEL==): phone-nfcd, a user of its own, cannot open it (docs/17 §5.8)")
        made = tmpfiles_dirs(tmpfiles)
        for u, p in unmade_paths(units, texts, made):
            bad.append(f"{unit_files.get(u) or drop_ins[u][-1]}: {p}: nothing makes it before the unit starts (the "
                       "layer's tmpfiles.d, its StateDirectory=), and systemd fails the start of a unit whose path is "
                       "missing, again and again until something makes it (docs/17 §5.7)")
        for u, prog in go_hugepages(units, go_programs(repo)):
            bad.append(f"{unit_files[u]}: runs {prog}, a Go program, without Environment=GODEBUG=disablethp=1: its heap "
                       "of a few MB is left in transparent huge pages of 2 MB, barely used (docs/11 §5)")
    for f in installed(files):
        with open(os.path.join(repo, f), encoding="utf-8", errors="replace") as fh:
            text = fh.read()
        for n, call in head_refused(text):
            bad.append(f"{f}:{n}: {call}: the image's busybox head takes -n N alone (oe-core's defconfig has no "
                       "FEATURE_FANCY_HEAD) and refuses this, so what the line was to print is lost")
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
    for w in warnings:
        print("yocto-check: warning:", w)
    for b in bad:
        print("yocto-check:", b)
    print(f"yocto-check: {recipes} recipes and appends, {len(bad)} problems")
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
