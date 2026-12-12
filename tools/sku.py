#!/usr/bin/env python3
"""SKU generator (24-sku-framework.md).

A SKU names a board, a display, a keypad, a memory tier, a region and a
product (fw/sku/). This expands one into what an image needs:

  share/phone/sku.json            the variant, read by phone-shell
  share/phone/source.txt          the commit the image is built from (a phone
                                  test's kit.txt names it)
  share/phone/image-date.txt      that commit's date (now for a tree with
                                  changes): no clock is set before it
  profile.d/20-product.json       the product's composition layer (with the
                                  SKU's own [profile] over it)
  overlay.dts                     the displays and keypad in the board's
                                  device tree (real boards)
  partitions.conf                 the board's partitions by role and its
                                  rescue keys, for phone-initramfs
                                  (43-phone-partitions.md)
  watchdog.conf                   the board's hardware watchdog, a systemd
                                  system.conf drop-in
  nfcd-netlink.conf               phone-nfcd.service's drop-in, only for a
                                  board whose NFC is the kernel's subsystem
  yocto/kas/generated/sku.yml     the build: machine, QEMU's display, the
                                  slots RAUC writes, ...

  sku.py list                     the SKUs
  sku.py check                    expand every SKU (no files written)
         [--partition-xml <board> <file>]...
                                  and check the board's [partitions]
                                  against the vendor's partition.xml
                                  (43-phone-partitions.md §8.5)
  sku.py gen <sku> [--rev REV]    write the files for one (REV: what SRC=git builds)
  sku.py files <sku> <dir>        only its sku.json, profile.json and, for a
                                  whole phone, phone.env (tools/phone-chroot)
  sku.py package <sku> <images>   collect the firmware package from a build
  sku.py sims                     write the table kario run -sku simulates
                                  (cmd/kario/skus.json)
  sku.py partitions <board> [layout]
                                  the board's partitions, one a line: name,
                                  role, what a flash does to it, the image
                                  it writes (yocto/fajita-flash.sh reads it)
  sku.py parts <board>            the board's parts ([[part]]), one a line:
                                  kind, bus, compatible, mainline driver, name

KARIO_SKU_PATH=<dir>[:<dir>...] adds SKU trees laid out as sku/ is (a
private repository's products): every command sees their SKUs and modules
but sims, which writes only this tree's.

KARIO_BSP_LAYERS=<layer>[:<layer>...] are the BSP layers whose machines
the boards name (kario-bsp's meta-kario-*, a product's private layer):
the checks against a machine file run on theirs as on this layer's.
check and gen refuse a machine one of yocto/kas/*.yml builds when no layer
given has it (the Makefile gives kario-bsp's, scripts/kario-bsp.py).
"""
import functools
import hashlib
import importlib.util
import json
import os
import re
import shlex
import shutil
import subprocess
import sys
import time
import tomllib
import xml.etree.ElementTree as ET

FW = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SKUS = os.path.join(FW, "sku")
LAYER = os.path.join(FW, "yocto", "meta-phone")
FILES = os.path.join(LAYER, "recipes-phone", "phone-sku", "files")
KAS = os.path.join(FW, "yocto", "kas", "generated", "sku.yml")
KCONFIG = os.path.join(LAYER, "recipes-kernel", "linux", "files", "phone-qcom.cfg")
WKS = os.path.join(LAYER, "files", "wic", "phone-ab.wks.in")
RAUC_DIR = os.path.join(LAYER, "dynamic-layers", "rauc", "recipes-core", "rauc", "files")
OUT = os.path.join(FW, "build", "sku")
SIMS = os.path.join(FW, "cmd", "kario", "skus.json")
# More SKU trees, searched after this one (24-sku-framework.md §8.7.1):
# directories laid out as sku/ is (boards/, displays/, keypads/, products/,
# skus/), separated by ':'. A private repository's products (kario-internal's
# sku/) come in so; their ids are not this tree's, they bring no keys.toml,
# and they never go into this tree's git-tracked files (sims).
SKU_PATH = "KARIO_SKU_PATH"
# The BSP layers' directories (24-sku-framework.md §8.7.3), separated by
# ':', searched after this layer for a board's machine and its kernel.
BSP_LAYERS = "KARIO_BSP_LAYERS"
KAS_DIR = os.path.join(FW, "yocto", "kas")
# What phone-initramfs installs where the bootloader keeps the slot
# (slots = "abl"): no vendor's package, the BSP layer's recipe RPROVIDES it.
ABSLOT = "phone-abslot"

# The form factors of shell/device.go (sku_test.py compares).
DEVICES = {"bar-t9": (480, 640, "t9"), "bar-qwerty": (640, 480, "qwerty"), "communicator": (800, 352, "full")}
MEMORY = {"1g": 1024, "2g": 2048, "3g": 3072, "4g": 4096}
CHIPS = {"tca8418": ("ti,tca8418", "CONFIG_KEYBOARD_TCA8418")}
# The keys every keypad needs, and those of each kind (10 §1).
NEEDED = {"soft-left", "soft-right", "ok", "back", "clear", "call", "end", "up", "down", "left", "right"}
FORM_KEYS = {"t9": set("0123456789") | {"star", "pound"}, "qwerty": set("abcdefghijklmnopqrstuvwxyz") | {"space", "shift"}}

# A whole phone (class = "phone", 24-sku-framework.md §7.4) brings its own
# panel ([display]) and buttons ([input]); the keypad is a USB or Bluetooth
# keyboard, which phone-paint maps as on the developer machine.
PHONE_KEYPAD = {"id": "hid", "name": "USB / Bluetooth keyboard and the phone's buttons", "chip": "hid"}
# A whole phone with a keypad of its own (a KaiOS phone's matrix in its
# device tree) names it in a [keymap]: the code the kernel reports for each
# key -> the key's name in keys.toml. phone-paint reads the key as that
# name's code; codes not in the table are read as they are.
OWN_KEYPAD = {"id": "builtin", "name": "the phone's own keypad (board keymap)", "chip": "builtin"}
KEY_MAX = 0x2ff
PANEL_KEYS = {"id", "name", "panel", "width", "height", "width_mm", "height_mm", "scale", "inset", "touchscreen"}
# [input]: the phone's own buttons, its hardware sound-profile switch and
# its lid switch, each by its input device's name. The switch
# (sound_switch) is either a three-position slider whose device reports
# ABS_SND_PROFILE (silent, vibrate, ring) or a two-position mute switch
# whose device reports SW_MUTE_DEVICE (set: silent, else ring); the
# renderer reads it and the Shell sets the sound mode by it. The lid switch
# (lid) is a flip's Hall sensor, whose device reports SW_LID. A board that
# is not a whole phone has only the switches here (its keys are the
# keypad's), and keys: the keys of keys.toml its own buttons report besides
# the power key (power_key), which the line's test has pressed
# (factory_json). rescue_keys: the keys held together at power-on that
# start rescue mode (43-phone-partitions.md §8.4), of its own keys;
# RESCUE_KEYS without it, [] where the initramfs reads none of them.
INPUT_KEYS = {"buttons", "sound_switch", "lid", "keys", "rescue_keys"}
INPUT_DEVICES = {"sound_switch": "sound switch", "lid": "lid switch"}
RESCUE_KEYS = ["vol-down", "power"]
# The keys phone-rescue can look for (cmd/phone-rescue's keyNames, which
# the initramfs' rescue script takes only), by keys.toml's input constants.
RESCUE_NAMES = {"KEY_ESC": "esc", "KEY_BACKSPACE": "backspace", "KEY_ENTER": "enter", "KEY_HOME": "home",
                "KEY_UP": "up", "KEY_DOWN": "down", "KEY_VOLUMEDOWN": "volumedown", "KEY_VOLUMEUP": "volumeup",
                "KEY_POWER": "power", "KEY_MENU": "menu", "KEY_BACK": "back", "KEY_CAMERA": "camera",
                "KEY_OK": "ok", "KEY_SELECT": "select"}
# A display file. bus: how the SoC drives the panel (the overlay wires a
# main panel on DSI and an outer one on SPI); kind: what lights it and what
# holds its picture, which the Shell's use of it follows (an LCD's
# backlight and an OLED's pixels draw power while it shows anything; a
# memory LCD is reflective and holds its picture at microwatts; e-paper
# holds it unpowered); color: what a pixel shows (a mono panel is drawn
# without anti-aliasing); drm_driver: the kernel DRM driver of its device,
# by which the renderer tells two panels apart; vcom_hz: the [lowest,
# highest] rate of the VCOM inversion a memory LCD's datasheet allows, which
# the period of the board's outer_vcom PWM is held to.
DISPLAY_KEYS = {"id", "name", "compatible", "kconfig", "width", "height", "width_mm", "height_mm", "lanes", "virtual",
                "touchscreen", "bus", "kind", "color", "drm_driver", "spi_max_hz", "spi_cs_high", "vcom_hz"}
DISPLAY_KINDS = ("lcd", "oled", "memory-lcd", "e-paper")
DISPLAY_COLORS = ("rgb", "gray", "mono")
# A whole phone's own outer display ([outer_display] of its board).
OUTER_PANEL_KEYS = {"id", "name", "panel", "width", "height", "width_mm", "height_mm", "kind", "color", "drm_driver"}
# A board's sound card ([audio], 20-audio.md §10): the PCM phone-audiod
# plays media to, the card's ALSA UCM set-up for media and, with a call
# verb, the call's earpiece, speaker (each with the PCM it plays) and
# microphone. A Yocto machine passes the same values to the image's
# phone-audiod as these variables (phone-qcom-audio); check_audio holds
# them equal.
AUDIO = {
    "pcm": "PHONE_AUDIO_PCM", "card": "PHONE_AUDIO_UCM_CARD", "verb": "PHONE_AUDIO_UCM_VERB",
    "device": "PHONE_AUDIO_UCM_DEVICE", "call_verb": "PHONE_AUDIO_UCM_CALL_VERB",
    "earpiece": "PHONE_AUDIO_UCM_EARPIECE", "earpiece_pcm": "PHONE_AUDIO_EARPIECE_PCM",
    "call_speaker": "PHONE_AUDIO_UCM_CALL_SPEAKER", "call_speaker_pcm": "PHONE_AUDIO_CALL_SPEAKER_PCM",
    "call_mic": "PHONE_AUDIO_UCM_CALL_MIC",
}
# What each value needs beside it, as phone-audiod's flags do.
AUDIO_NEEDS = {"card": ("verb",), "verb": ("card",), "device": ("verb",), "call_verb": ("verb", "earpiece"),
               "earpiece": ("call_verb",), "earpiece_pcm": ("earpiece",), "call_speaker": ("call_verb",),
               "call_speaker_pcm": ("call_speaker",), "call_mic": ("call_verb",)}
# [audio]'s quiet_controls and quiet_level: what a test on the phone turns
# down before its media cases play through the speaker, and to what
# (tools/phone-chroot's selftest and pixel steps, which set the mixer back
# after the run): simple mixer controls of the card (named as UCM names
# are, phone.env joins them with |) and a level amixer takes. Not the
# machine's: only the kit reads them.
QUIET_LEVEL = re.compile(r"(100|[1-9]?[0-9])%")
PCM = re.compile(r"(plug)?hw:(\d+),\d+")
CARD = re.compile(r"hw:(\d+)")
# The drop-in quotes UCM names in a systemd unit and the recipe puts them in
# with sed: no quote, no |.
UCM_NAME = re.compile(r"[A-Za-z0-9][A-Za-z0-9 _.+-]*")
# phone-paint's GPU path by default (42-gpu-rendering.md §3; PHONE_PAINT_GPU
# overrides it): off, composing (L1) or rasterizing too (L2).
PAINT_GPU = ("off", "compose", "raster")
# A kernel DRM driver's name, as a render node reports it (gpu_render).
DRIVER = re.compile(r"[a-z][a-z0-9_-]{0,31}")
# How big one logical pixel may be on a whole phone's panel, in mm. The
# 2.8" 480x640 target at 2x has 42.7 mm / 240 = 0.178 mm; the least taken
# is a 2.4" 240x320 KaiOS phone at 1x (0.152 mm), the most twice the target.
LOGICAL_MM = (0.15, 0.36)
# The most pixels a whole phone's panel may have a side: the largest view
# phone-webview opens (webview/bounds.h VIEW_SIDE_MAX; the Shell's
# TestWebViewBounds compares).
PANEL_MAX = 4096

# A board's partitions ([partitions], 43-phone-partitions.md): each by its
# name (without the slot suffix where ab = true) and its role, which says
# what Kario does with it in either layout. "userdata": the root file
# system is all of the data partition (the 6T until now); "ab": it is in
# the root slots, the data partition holds the data. What a flash does:
# write an image, erase, keep (never written: Android's, and the A/B
# layout's data partition where ABL keeps the slot), efs (this phone's
# own calibration and modem data: never written; backed up, and written
# back only from that backup), logical (in the super partition: written
# with it, never by its own name).
LAYOUTS = ("userdata", "ab")
# Who keeps the A/B slot: the bootloader in the GPT attributes of boot_a
# and boot_b (abl: Qualcomm's ABL, phone-abslot), the bootloader in AOSP's
# bootloader_control in misc (bootctl: U-Boot's boot control, the
# emulator's kario_boot, phone-bootctl), or phone-initramfs in the state
# partition (state: the emulator's disk, 25-system-update.md).
SLOT_KEEPERS = ("abl", "bootctl", "state")
BOOTLOADER_KEEPERS = ("abl", "bootctl")
# bootctl's misc partition, by the name the bootloader and AOSP's boot
# control find it: bootloader_message_ab to 4 KiB (bootloader_control at
# 2 KiB in it), Kario's record of the bootloader rules after it
# (boot/policy's KBP_RECORD_OFFSET and KBP_RECORD_SIZE), both in what AOSP's
# bootloader_message.h leaves the bootloader, to 16 KiB.
MISC = "misc"
MISC_AOSP_END = 4096
MISC_RECORD = (4096, 16)
MISC_MIN = 16 * 1024
PART_ROLES = ("boot", "dtbo", "root", "data", "state", "super", "vbmeta", "vbmeta_system", "misc", "efs", "firmware",
              "android")
PART_SINGLE = ("boot", "dtbo", "root", "data", "state", "super", "vbmeta", "vbmeta_system", "misc")
PART_KEYS = {"name", "ab", "role", "size", "super"}
# Who checks Kario's vbmeta at boot ([boot] avb, 43-phone-partitions.md
# §7.1, §8.8.1): phone-initramfs alone (the default: the 6T's ABL, which
# Kario never relocks, 39-oneplus-6t.md §9, and QEMU's firmware check
# nothing of Kario's), or the bootloader, with Kario's AVB key built in
# (the reference phones' ABL): there the A/B layout writes each slot's
# vbmeta, and the vbmeta_system it chains to, with the slot.
AVB_CHECKERS = ("initramfs", "bootloader")
# Android's dynamic partitions (43-phone-partitions.md §7.2): the root pair
# (super = true) as logical partitions of the board's super partition,
# whose metadata the build writes (phone-lpmake.py) and phone-initramfs
# maps (slot-super). Before the first, the metadata (two slots and their
# backups) and its 1 MiB alignment.
SUPER_FIRST = 1 << 20
SUPER_ALIGN = 1 << 20
PART_NAME = re.compile(r"[A-Za-z][A-Za-z0-9_]{0,33}")
# Names no layout writes or erases, whatever a board file says: where
# Qualcomm, Unisoc and MediaTek phones keep one phone's own IMEI, modem
# data and calibration, the bootloader's own state and the board's data,
# and the firmware the SoC, the modem and the DSPs load. yocto/fajita-flash.sh
# keeps the same list (sku_test.py compares).
NEVER = frozenset((
    "persist persistbak modemst1 modemst2 fsg fsc oem_dycnvbk oem_stanvbk devinfo cdt ddr "
    "xbl xbl_config abl tz hyp aop devcfg keymaster cmnlib cmnlib64 qupfw storsec modem dsp bluetooth "
    "prodnv miscdata l_fixnv1 l_fixnv2 l_runtimenv1 l_runtimenv2 l_modem l_ldsp l_gdsp pm_sys "
    "uboot sml trustos teecfg wcnmodem "
    "nvram nvdata nvcfg protect1 protect2 proinfo seccfg preloader lk md1img").split())


class Bad(Exception):
    pass


def is_phone(board):
    return board.get("class") == "phone"


def kernel_src():
    """The kernel tree to check boards' device tree labels against, if any."""
    for d in (os.environ.get("PHONE_KERNEL_SRC", ""),
              os.path.expanduser("~/yocto/phone-work/build/tmp/work-shared/qemuarm64/kernel-source")):
        if d and os.path.isdir(os.path.join(d, "arch", "arm64", "boot", "dts")):
            return d
    return None


def dt_files(src, dtb, missing_ok=False):
    """The source files of a board's tree, following its #includes; None
    where the kernel tree has no such tree and missing_ok."""
    root = os.path.join(src, "arch", "arm64", "boot", "dts")
    trees = [p for p in (os.path.join(root, v, dtb[:-4] + ".dts") for v in os.listdir(root)) if os.path.exists(p)]
    if not trees:
        if missing_ok:
            return None
        raise Bad(f"{dtb}: no such tree in {root}")
    files, todo = [], [trees[0]]
    while todo:
        path = todo.pop()
        if path in files or not os.path.exists(path):
            continue
        files.append(path)
        with open(path) as f:
            text = f.read()
        for inc in re.findall(r'^#include\s+"([^"]+)"', text, re.M):
            todo.append(os.path.join(os.path.dirname(path), inc))
    return files


def dt_labels(src, dtb, missing_ok=False):
    """The labels a board's tree defines; None where the kernel tree has
    no such tree and missing_ok."""
    files = dt_files(src, dtb, missing_ok)
    if files is None:
        return None
    labels = set()
    for path in files:
        with open(path) as f:
            labels |= set(re.findall(r"^\s*([A-Za-z_][\w]*)\s*:\s*[\w@,.-]+\s*\{", f.read(), re.M))
    return labels


@functools.lru_cache(maxsize=64)
def dt_nodes(text):
    """A device tree source's nodes, nested: {"head": what stands before
    the brace (labels and name, or &label), "props": the node's own
    properties, "children": [...]} each. Shared between callers: not to
    be changed."""
    text = re.sub(r"/\*.*?\*/|//[^\n]*", " ", text, flags=re.S)
    text = re.sub(r"^\s*#\s*(include|define|undef|if|ifdef|ifndef|elif|else|endif)\b.*$", "", text, flags=re.M)
    text = re.sub(r"&\{[^}]*\}", "&path", text)
    top = {"head": "", "props": [], "children": []}
    stack, pos = [top], 0
    for m in re.finditer(r"[{}]", text):
        chunk, pos = text[pos:m.start()], m.end()
        if m.group() == "{":
            props, _, head = chunk.rpartition(";")
            stack[-1]["props"].append(props + ";")
            node = {"head": head.strip(), "props": [], "children": []}
            stack[-1]["children"].append(node)
            stack.append(node)
        else:
            stack[-1]["props"].append(chunk)
            if len(stack) > 1:
                stack.pop()
    for n in dt_walk(top["children"]):
        n["props"] = "".join(n["props"])
    return top["children"]


def dt_walk(nodes):
    for n in nodes:
        yield n
        yield from dt_walk(n["children"])


def dt_strings(props, name):
    """The strings of a node's property (compatible = "a", "b")."""
    m = re.search(rf"(?:^|;)\s*{re.escape(name)}\s*=\s*([^;]*);", props)
    return re.findall(r'"([^"]*)"', m.group(1)) if m else []


def dt_compatible(nodes, label):
    """The compatibles of the node a label names."""
    for n in dt_walk(nodes):
        if label in re.findall(r"([A-Za-z_]\w*)\s*:", n["head"]):
            return dt_strings(n["props"], "compatible")
    return []


# A node that wakes the system (wakeup-source; gpio-keys' older
# gpio-key,wakeup) and the line it names: a controller's label and the
# pin, the first cell of its GPIO or interrupt.
WAKEUP = re.compile(r"(?:^|;)\s*(?:wakeup-source|gpio-key,wakeup)\s*;")
WAKE_LINE = re.compile(r"(?:^|;)\s*(?:gpios|interrupts-extended)\s*=\s*<\s*&(\w+)\s+(\d+)")


def dt_wake_lines(nodes):
    """(node, controller label, pin) of each node that wakes the system."""
    out = []
    for n in dt_walk(nodes):
        m = WAKE_LINE.search(n["props"])
        if m and WAKEUP.search(n["props"]):
            out.append((n, m[1], int(m[2])))
    return out


def input_wake_keys(nodes, names):
    """(device, key, controller label, pin) of each waking key of the
    tree's gpio-keys devices whose input device names (the node's label,
    or gpio-keys) are in names."""
    out = []
    for n in dt_walk(nodes if names else []):
        if "gpio-keys" not in dt_strings(n["props"], "compatible"):
            continue
        name = (dt_strings(n["props"], "label") or ["gpio-keys"])[0]
        if name in names:
            out += [(name, key["head"], ctl, pin) for key, ctl, pin in dt_wake_lines(n["children"])]
    return out


@functools.lru_cache(maxsize=None)
def pinctrl_driver(src, compatible):
    """The pinctrl driver in the kernel tree whose match table has the
    compatible, or None; looked for once a process."""
    for d, _, fs in sorted(os.walk(os.path.join(src, "drivers", "pinctrl"))):
        for f in sorted(fs):
            path = os.path.join(d, f)
            if not f.endswith(".c"):
                continue
            with open(path, "rb") as fh:
                data = fh.read()
            if f'"{compatible}"'.encode() in data and \
                    re.search(rf'\.compatible\s*=\s*"{re.escape(compatible)}"'.encode(), data):
                return path
    return None


def wake_map(src, compatibles):
    """A GPIO controller's pinctrl driver (by the controller's compatibles)
    in the kernel tree: its file, and the name and the GPIOs of its wake
    map (wakeirq_map: the pins routed to the SoC's always-on wake
    controller, the PDC or the MPM), both None for a driver without one;
    None without a driver."""
    for c in compatibles:
        path = pinctrl_driver(src, c)
        if path is None:
            continue
        with open(path, errors="replace") as f:
            text = f.read()
        m = re.search(rf'\.compatible\s*=\s*"{re.escape(c)}"\s*(?:,\s*\.data\s*=\s*&(\w+))?', text)
        where, rel = text, os.path.relpath(path, src)
        if m[1]:
            soc = re.search(rf"\b{m[1]}\s*=\s*\{{(.*?)^\}};", text, re.S | re.M)
            where = soc[1] if soc else ""
        maps = sorted(set(re.findall(r"\.wakeirq_map\s*=\s*(\w+)", where)))
        if not maps:
            return rel, None, None
        if len(maps) > 1:
            raise Bad(f"{rel}: which of the wake maps {', '.join(maps)} is {c}'s")
        body = re.search(rf"\b{maps[0]}\[\]\s*=\s*\{{(.*?)\}};", text, re.S)
        return rel, maps[0], {int(g) for g in re.findall(r"\{\s*(\d+)\s*,\s*\d+\s*\}", body[1] if body else "")}
    return None


def dsi_out(w):
    """The DSI host's output endpoint: <panel_dsi>_out, unless the SoC's
    tree names it otherwise (SC7280's mdss_dsi has mdss_dsi0_out)."""
    return w.get("panel_dsi_out", w["panel_dsi"] + "_out")


def wiring_labels(w):
    """The labels a board's wiring makes the overlay refer to."""
    out = {w["keypad_bus"], w["panel_dsi"], dsi_out(w), w["panel_dsi"] + "_phy", "mdss",
           w["panel_vcc"], w["panel_iovcc"], w["dsi_vdda"]}
    for ref in (w["keypad_irq"], w["panel_reset"]):
        out.add(ref.split()[0])
    if "outer_spi" in w:
        out.add(w["outer_spi"])
    for k in ("outer_enable", "outer_vcom", "lid_gpio"):
        if k in w:
            out.add(w[k].split()[0])
    return out


def sku_dirs():
    """This tree's sku/, then the trees KARIO_SKU_PATH names."""
    dirs = [SKUS]
    for d in os.environ.get(SKU_PATH, "").split(":"):
        if not d:
            continue
        d = os.path.abspath(os.path.expanduser(d))
        if not os.path.isdir(d):
            raise Bad(f"{SKU_PATH}: {d} is no directory")
        if os.path.realpath(d) in {os.path.realpath(x) for x in dirs}:
            raise Bad(f"{SKU_PATH}: {d} is there twice (or is this tree's sku/)")
        if os.path.exists(os.path.join(d, "keys.toml")):
            raise Bad(f"{SKU_PATH}: {d}/keys.toml: the key names are this tree's (sku/keys.toml) alone")
        dirs.append(d)
    return dirs


def bsp_layers():
    """The layers KARIO_BSP_LAYERS names."""
    out = []
    for d in os.environ.get(BSP_LAYERS, "").split(":"):
        if not d:
            continue
        d = os.path.abspath(os.path.expanduser(d))
        if not os.path.isfile(os.path.join(d, "conf", "layer.conf")):
            raise Bad(f"{BSP_LAYERS}: {d} is no Yocto layer (no conf/layer.conf)")
        if os.path.realpath(d) in {os.path.realpath(x) for x in [LAYER] + out}:
            raise Bad(f"{BSP_LAYERS}: {d} is there twice (or is this tree's yocto/meta-phone)")
        out.append(d)
    return out


def layers():
    """This layer, then the BSP layers."""
    return [LAYER] + bsp_layers()


def layer_file(*rel):
    """A file by its path in a layer, of the first of layers() that has it."""
    for layer in layers():
        path = os.path.join(layer, *rel)
        if os.path.exists(path):
            return path
    raise Bad(f"{os.path.join(*rel)} is in no layer given (yocto/meta-phone, {BSP_LAYERS}: make test gives kario-bsp's)")


def shown(path):
    """A path as messages give it: from this tree, or whole."""
    rel = os.path.relpath(path, FW)
    return path if rel.startswith("..") else rel


def found(kind, dirs=None):
    """{id: path} of one kind's files in the SKU trees; an id in two is refused."""
    out = {}
    for d in dirs or sku_dirs():
        sub = os.path.join(d, kind)
        if not os.path.isdir(sub):
            continue
        for f in sorted(os.listdir(sub)):
            if f.endswith(".toml"):
                path = os.path.join(sub, f)
                if f[:-5] in out:
                    raise Bad(f"{kind[:-1]} {f[:-5]!r} is in {shown(out[f[:-5]])} and {shown(path)}")
                out[f[:-5]] = path
    return out


def load(kind, ident):
    path = found(kind).get(ident)
    if path is None:
        raise Bad(f"no {kind[:-1]} {ident!r} ({os.path.relpath(os.path.join(SKUS, kind, ident + '.toml'), FW)}"
                  f"{', ' + SKU_PATH if len(sku_dirs()) > 1 else ''})")
    with open(path, "rb") as f:
        data = tomllib.load(f)
    if data.get("id") != ident:
        raise Bad(f"{shown(path)}: id is {data.get('id')!r}")
    return data


def keys():
    with open(os.path.join(SKUS, "keys.toml"), "rb") as f:
        t = tomllib.load(f)
    return {**t["keys"], **t.get("unmapped", {})}


def names(kind, own=False):
    """The ids of one kind: of every SKU tree, or (own) of this one only."""
    return sorted(found(kind, [SKUS] if own else None))


def kconfig():
    try:
        with open(KCONFIG) as f:
            return {l.split("=")[0] for l in f if l.startswith("CONFIG_") and "=" in l}
    except FileNotFoundError:
        return set()


def resolve(ident):
    """The SKU with its modules, checked against each other."""
    sku = load("skus", ident)
    r = {"sku": sku}
    if "board" not in sku:
        raise Bad(f"{ident}: no board")
    r["board"] = load("boards", sku["board"])
    phone = is_phone(r["board"])
    for kind in ("product",) if phone else ("display", "keypad", "product"):
        if kind not in sku:
            raise Bad(f"{ident}: no {kind}")
        r[kind] = load(kind + "s", sku[kind])
    if phone:
        for kind in ("display", "keypad", "outer_display"):
            if kind in sku:
                raise Bad(f"{ident}: board {sku['board']} is a whole phone: its {kind} is its own (leave {kind} out)")
        r["display"] = check_phone(ident, r["board"])
        r["keypad"] = dict(OWN_KEYPAD if "keymap" in r["board"] else PHONE_KEYPAD)
        if "outer_display" in r["board"]:
            r["outer"] = check_phone_outer(ident, r["board"])
    else:
        if "keymap" in r["board"]:
            raise Bad(f"{ident}: board {sku['board']}: a keymap is a whole phone's (class = \"phone\"); "
                      "a keypad module's codes come from its matrix")
        if "outer_display" in r["board"]:
            raise Bad(f"{ident}: board {sku['board']}: an [outer_display] is a whole phone's; "
                      "a module board's SKU names its outer display (outer_display)")
        if "outer_display" in sku:
            r["outer"] = load("displays", sku["outer_display"])
    board, display, keypad = r["board"], r["display"], r["keypad"]
    if sku.get("memory") not in MEMORY:
        raise Bad(f"{ident}: memory must be one of {sorted(MEMORY)}")
    virtual = bool(board.get("virtual"))
    if virtual != bool(display.get("virtual")) or virtual != (keypad.get("chip") == "usb") or \
            ("outer" in r and virtual != bool(r["outer"].get("virtual"))):
        raise Bad(f"{ident}: QEMU's board takes QEMU's displays and keyboard, a real board real ones")
    if not phone:
        check_display(ident, display)
        if "outer" in r:
            check_display(ident, r["outer"], outer=True)
    device = sku.get("device") or {"t9": "bar-t9", "qwerty": "bar-qwerty"}.get(keypad.get("form", ""))
    if device not in DEVICES:
        raise Bad(f"{ident}: no form factor (device) for keypad {keypad['id']}")
    dw, dh, form = DEVICES[device]
    if keypad.get("form") and keypad["form"] != form:
        raise Bad(f"{ident}: a {keypad['form']} keypad in a {device}")
    rotate = sku.get("rotate", 0)
    if rotate not in (0, 90):
        raise Bad(f"{ident}: rotate is 0 or 90 (a quarter clockwise; the renderer turns frames)")
    if phone:
        check_keymap(ident, board, form)
        pw, ph = phone_screen(ident, display, rotate)
        # A whole phone's panel is not the form factor's size: the form
        # factor only has to face the same way (rotate turns it).
        if (pw > ph) != (dw > dh):
            raise Bad(f"{ident}: the panel shows {pw}x{ph}, a {device} is {dw}x{dh} (rotate = 90 turns it)")
    else:
        pw, ph = (display["height"], display["width"]) if rotate else (display["width"], display["height"])
        if (pw, ph) != (dw, dh):
            raise Bad(f"{ident}: the display shows {pw}x{ph}, a {device} is {dw}x{dh}")
    if not virtual and not phone:
        for need in ("dtb", "wiring"):
            if need not in board:
                raise Bad(f"{ident}: board {board['id']} has no {need}")
        if keypad.get("chip") not in CHIPS:
            raise Bad(f"{ident}: keypad chip {keypad.get('chip')!r} unknown")
        check_wiring_refs(ident, board)
        if "outer" in r:
            check_outer_wiring(ident, board, r["outer"])
        # The kario-qcom machine's kernel; a machine of another layer (a
        # BSP layer's, §8.2) configures its own.
        if machine_conf(board, own=True) is not None:
            have = kconfig()
            for cfg in (CHIPS[keypad["chip"]][1], display.get("kconfig"), r.get("outer", {}).get("kconfig")):
                if cfg and cfg not in have:
                    raise Bad(f"{ident}: {cfg} is not in {os.path.relpath(KCONFIG, FW)}")
        check_matrix(ident, keypad)
        src = kernel_src()
        # A machine of another layer may add the board's tree to its kernel
        # (a product's tree in a BSP layer, §8.7): that build checks it.
        labels = dt_labels(src, board["dtb"], missing_ok=machine_conf(board, own=True) is None) if src else None
        if labels is not None:
            missing = wiring_labels(board["wiring"]) - labels
            if missing:
                raise Bad(f"{ident}: {board['dtb']} has no {', '.join(sorted(missing))}")
    check_fingerprint_place(ident, keypad)
    check_leds(ident, board)
    check_gnss(ident, board)
    check_modem(ident, board)
    check_ims(ident, board)
    check_cpu(ident, board)
    check_audio(ident, board)
    check_boot(ident, board)
    check_partitions(ident, board)
    check_slot_program(ident, board)
    check_partition_files(ident, board)
    check_rtc(ident, board)
    check_usb(ident, board)
    check_usb_kconfig(ident, board)
    check_watchdog(ident, board)
    check_touch(ident, board, display)
    check_input_devices(ident, board)
    check_rescue_keys(ident, board)
    check_wake(ident, board)
    check_fingerprint_part(ident, board, keypad)
    check_fingerprint_size(ident, board, keypad)
    check_unverified(ident, board)
    check_parts(ident, board)
    check_factory(ident, sku)
    check_battery(ident, sku)
    r["paint_gpu"], r["gpu_render"] = check_gpu(ident, sku, board)
    r["web"], r["web_gpu"] = check_web(ident, sku, board)
    r["device"], r["rotate"], r["memory"] = device, rotate, MEMORY[sku["memory"]]
    return r


def check_web(ident, sku, board):
    """Whether the image carries the web view (web: the kas overlay
    includes yocto/kas/webview.yml) and whether pages render on the GPU
    (web_gpu, the board's gpu by default), which needs one."""
    web = sku.get("web", False)
    gpu = sku.get("web_gpu", board.get("gpu", False))
    for k, v in (("web", web), ("web_gpu", gpu)):
        if not isinstance(v, bool):
            raise Bad(f"{ident}: {k} is true or false, not {v!r}")
    if gpu and not board.get("gpu"):
        raise Bad(f"{ident}: board {board['id']} has no GPU (gpu = false): web_gpu must be false")
    return web, gpu


def check_gpu(ident, sku, board):
    """phone-paint's GPU path by default (paint_gpu, the SKU's over the
    board's) and the kernel driver of the GPU's render node where the
    display's device cannot render (gpu_render): both need a GPU. Where the
    display's device is the GPU's, gpu_driver is its kernel driver, which
    the image's check of Mesa's drivers goes by (kas)."""
    b = board["id"]
    paint = sku.get("paint_gpu", board.get("paint_gpu", "off"))
    if paint not in PAINT_GPU:
        raise Bad(f"{ident}: paint_gpu {paint!r} is not one of {', '.join(PAINT_GPU)}")
    render = board.get("gpu_render", "")
    if render and (not isinstance(render, str) or not DRIVER.fullmatch(render)):
        raise Bad(f"{ident}: board {b}: gpu_render {render!r} is not a kernel driver's name (panfrost, powervr, ...)")
    driver = board.get("gpu_driver", "")
    if driver and (not isinstance(driver, str) or not DRIVER.fullmatch(driver)):
        raise Bad(f"{ident}: board {b}: gpu_driver {driver!r} is not a kernel driver's name (msm, panfrost, ...)")
    if not board.get("gpu") and (paint != "off" or render or driver):
        raise Bad(f"{ident}: board {b} has no GPU (gpu = false): paint_gpu must be off, gpu_render and gpu_driver empty")
    if render and driver:
        raise Bad(f"{ident}: board {b}: gpu_render is the GPU's driver; gpu_driver is for a GPU on the display's device")
    if paint != "off" and not (render or driver):
        raise Bad(f"{ident}: board {b}: paint_gpu {paint!r} needs the GPU's kernel driver (gpu_driver, or gpu_render)")
    return paint, render


def class_name(s):
    return isinstance(s, str) and 0 < len(s) < 64 and "/" not in s and s.strip() == s


def positive(v):
    return isinstance(v, (int, float)) and not isinstance(v, bool) and v > 0


def check_phone(ident, board):
    """A whole phone's own panel ([display]) and buttons ([input]); the
    panel as the SKU's display."""
    b, d = board["id"], board.get("display")
    if not isinstance(d, dict):
        raise Bad(f"{ident}: board {b} is a whole phone without a [display]")
    for k in d:
        if k not in PANEL_KEYS:
            raise Bad(f"{ident}: board {b} [display]: unknown {k!r}")
    for k in ("id", "name"):
        if not isinstance(d.get(k), str) or not d[k]:
            raise Bad(f"{ident}: board {b} [display] has no {k}")
    for k in ("width", "height"):
        if not isinstance(d.get(k), int) or isinstance(d[k], bool) or d[k] <= 0:
            raise Bad(f"{ident}: board {b} [display]: {k} is the panel's pixels")
        if d[k] > PANEL_MAX:
            raise Bad(f"{ident}: board {b} [display]: {k} {d[k]} is over {PANEL_MAX} pixels (web pages cannot draw)")
    for k in ("width_mm", "height_mm", "scale"):
        if not positive(d.get(k)):
            raise Bad(f"{ident}: board {b} [display]: {k} must be a positive number")
    if not 1 <= d["scale"] <= 8:
        raise Bad(f"{ident}: board {b} [display]: scale {d['scale']} is not 1..8 physical pixels per logical one")
    # The physical size is the pixels' shape: swapped or wrong millimetres
    # would pass the readability check below by accident.
    if abs(d["width_mm"] / d["height_mm"] / (d["width"] / d["height"]) - 1) > 0.05:
        raise Bad(f"{ident}: board {b} [display]: {d['width_mm']}x{d['height_mm']} mm is not the shape of {d['width']}x{d['height']}")
    mm = d["width_mm"] / d["width"] * d["scale"]
    if not LOGICAL_MM[0] <= mm <= LOGICAL_MM[1]:
        raise Bad(f"{ident}: board {b} [display]: at scale {d['scale']} a logical pixel is {mm:.3f} mm, "
                  f"not {LOGICAL_MM[0]}..{LOGICAL_MM[1]} mm (text {'well smaller than' if mm < LOGICAL_MM[0] else 'over twice as big as'} on the 2.8\" target)")
    inset = d.get("inset", 0)
    if not isinstance(inset, int) or isinstance(inset, bool) or inset < 0 or 2 * inset >= d["height"]:
        raise Bad(f"{ident}: board {b} [display]: inset {inset!r} is the rows left dark at the top and the bottom")
    for k in ("panel", "touchscreen"):
        if k in d and (not isinstance(d[k], str) or not d[k]):
            raise Bad(f"{ident}: board {b} [display]: {k} is a device tree compatible")
    if not isinstance(board.get("compatible"), str) or not board["compatible"]:
        raise Bad(f"{ident}: board {b}: compatible is the device tree's root compatible (tools/phone-chroot checks it)")
    inp = board.get("input", {})
    for k in inp:
        if k not in INPUT_KEYS:
            raise Bad(f"{ident}: board {b} [input]: unknown {k!r}")
    buttons = inp.get("buttons", [])
    if not isinstance(buttons, list) or not all(isinstance(n, str) and n for n in buttons):
        raise Bad(f"{ident}: board {b} [input]: buttons are input device names")
    return dict(d, virtual=False)


def check_display(ident, d, outer=False):
    """A display file: the main panel is on DSI (QEMU's is virtual), an
    outer one on SPI; an outer display names its DRM driver, which the
    renderer opens it by."""
    where = f"{ident}: display {d.get('id')}"
    for k in d:
        if k not in DISPLAY_KEYS:
            raise Bad(f"{where}: unknown {k!r}")
    for k in ("width", "height"):
        if not isinstance(d.get(k), int) or isinstance(d[k], bool) or d[k] <= 0:
            raise Bad(f"{where}: {k} is the panel's pixels")
    if ("width_mm" in d) != ("height_mm" in d) or not all(positive(d[k]) for k in ("width_mm", "height_mm") if k in d):
        raise Bad(f"{where}: width_mm and height_mm are the active area's millimetres, both or neither")
    if d.get("kind", "lcd") not in DISPLAY_KINDS:
        raise Bad(f"{where}: kind {d['kind']!r} is not one of {', '.join(DISPLAY_KINDS)}")
    if d.get("color", "rgb") not in DISPLAY_COLORS:
        raise Bad(f"{where}: color {d['color']!r} is not one of {', '.join(DISPLAY_COLORS)}")
    if "drm_driver" in d and (not isinstance(d["drm_driver"], str) or not DRIVER.fullmatch(d["drm_driver"])):
        raise Bad(f"{where}: drm_driver {d['drm_driver']!r} is a kernel DRM driver's name")
    if outer and "drm_driver" not in d:
        raise Bad(f"{where}: an outer display names its DRM driver (drm_driver), which the renderer opens it by")
    if outer and "touchscreen" in d:
        raise Bad(f"{where}: an outer display's touchscreen: nothing reads it")
    bus = d.get("bus", "dsi")
    if bus not in ("dsi", "spi"):
        raise Bad(f"{where}: bus {bus!r} is dsi or spi")
    if d.get("virtual"):
        return
    if bus != ("spi" if outer else "dsi"):
        raise Bad(f"{where}: the overlay wires {'an outer' if outer else 'the main'} panel on {'SPI' if outer else 'DSI'}, not {bus}")
    if not isinstance(d.get("compatible"), list) or not d["compatible"] or not all(isinstance(c, str) and COMPATIBLE.fullmatch(c) for c in d["compatible"]):
        raise Bad(f"{where}: compatible is the panel's device tree compatibles")
    if outer and d.get("kconfig") not in SPI_PANELS:
        raise Bad(f"{where}: kconfig {d.get('kconfig')!r}: the overlay wires {', '.join(sorted(SPI_PANELS))}")
    if bus == "dsi":
        for k in ("spi_max_hz", "spi_cs_high", "vcom_hz"):
            if k in d:
                raise Bad(f"{where}: {k} on a DSI panel")
    else:
        if "lanes" in d:
            raise Bad(f"{where}: lanes on an SPI panel")
        if not isinstance(d.get("spi_max_hz"), int) or isinstance(d["spi_max_hz"], bool) or not 0 < d["spi_max_hz"] <= 100_000_000:
            raise Bad(f"{where}: spi_max_hz is the panel's SPI clock (Hz)")
        if not isinstance(d.get("spi_cs_high", False), bool):
            raise Bad(f"{where}: spi_cs_high is true or false")
        v = d.get("vcom_hz")
        if (v is None and "outer_vcom" in SPI_PANELS[d["kconfig"]][0]) or (v is not None and not (
                isinstance(v, list) and len(v) == 2 and all(positive(x) for x in v) and v[0] <= v[1])):
            raise Bad(f"{where}: vcom_hz is the [lowest, highest] VCOM rate (Hz) its datasheet allows")


def check_phone_outer(ident, board):
    """A whole phone's own outer display ([outer_display]): its pixels,
    kind and DRM driver, as a display file has them."""
    b, d = board["id"], board["outer_display"]
    if not isinstance(d, dict):
        raise Bad(f"{ident}: board {b}: [outer_display] is a table")
    for k in d:
        if k not in OUTER_PANEL_KEYS:
            raise Bad(f"{ident}: board {b} [outer_display]: unknown {k!r}")
    for k in ("id", "name"):
        if not isinstance(d.get(k), str) or not d[k]:
            raise Bad(f"{ident}: board {b} [outer_display] has no {k}")
    check_display(ident, {k: v for k, v in d.items() if k != "panel"} | {"virtual": True}, outer=True)
    if "panel" in d and (not isinstance(d["panel"], str) or not COMPATIBLE.fullmatch(d["panel"])):
        raise Bad(f"{ident}: board {b} [outer_display]: panel is a device tree compatible")
    return dict(d, virtual=False)


def check_outer_wiring(ident, board, outer):
    """A module board's outer display: the SPI bus it is on, the [wiring]
    its driver needs (SPI_PANELS) and a VCOM period (the PWM's second cell,
    in ns) in the panel's vcom_hz."""
    w, b = board["wiring"], board["id"]
    for k in ("outer_spi",) + SPI_PANELS[outer["kconfig"]][0]:
        if k not in w:
            raise Bad(f"{ident}: board {b} [wiring] has no {k} for display {outer['id']}")
    if "vcom_hz" in outer and "outer_vcom" in w:
        cells = [int(c, 16) if c.startswith("0x") else int(c) for c in w["outer_vcom"].split()[1:]]
        lo, hi = outer["vcom_hz"]
        if len(cells) < 2 or not cells[1] or not lo <= 1e9 / cells[1] <= hi:
            raise Bad(f"{ident}: board {b} [wiring]: outer_vcom {w['outer_vcom']!r}: display {outer['id']} "
                      f"takes a VCOM of {lo}-{hi} Hz, a period of {1e9 / hi:.0f}-{1e9 / lo:.0f} ns")


def check_wiring_refs(ident, board):
    """The [wiring]'s references: keypad_irq and the optional outer_enable,
    outer_vcom and lid_gpio a label and its cells, outer_spi a controller's
    label; the lid's GPIO is the input device [input] lid names (the
    overlay's gpio-keys node is labelled so)."""
    w, b = board["wiring"], board["id"]
    if "outer_spi" in w and not (isinstance(w["outer_spi"], str) and re.fullmatch(r"[a-z_][a-z0-9_]*", w["outer_spi"])):
        raise Bad(f"{ident}: board {b} [wiring]: outer_spi {w['outer_spi']!r} is the SPI controller's label")
    for k in ("keypad_irq", "outer_enable", "outer_vcom", "lid_gpio"):
        if k in w and not (isinstance(w[k], str) and re.fullmatch(r"[a-z_][a-z0-9_]*( (0x[0-9a-f]+|[0-9]+))+", w[k])):
            raise Bad(f"{ident}: board {b} [wiring]: {k} {w[k]!r} is a phandle's label and its cells")
    if "lid_gpio" in w and "lid" not in board.get("input", {}):
        raise Bad(f"{ident}: board {b}: a lid_gpio without [input] lid, the name of its input device")


# The [wiring] whose line the overlay makes wake the phone (wakeup-source),
# with what it would not wake it from deep sleep by if the SoC cannot wake
# by the pin (sku_test.py holds it to the overlay).
WAKE_WIRING = {"keypad_irq": "a key press", "lid_gpio": "opening the lid"}


def check_wake(ident, board, src=None):
    """The GPIOs that wake the phone: the overlay's (WAKE_WIRING) on a
    board that is not a whole phone, and the waking keys of the gpio-keys
    devices [input] names in the board's tree (a whole phone's buttons and
    switches are its tree's). With a kernel tree (src: kernel_src()'s when
    None) each is in its controller's wake map, where the controller's
    pinctrl driver has one; a controller without (a PMIC's GPIOs, which
    wake by the PMIC's own interrupt) is not checked."""
    b = board["id"]
    src = kernel_src() if src is None else src
    if not src or board.get("virtual") or "dtb" not in board:
        return
    files = dt_files(src, board["dtb"], missing_ok=True)
    if files is None:
        return
    nodes = []
    for path in files:
        with open(path) as f:
            nodes += dt_nodes(f.read())
    lines = []
    for k, what in WAKE_WIRING.items() if not is_phone(board) else ():
        if k in board["wiring"]:
            ctl, pin = board["wiring"][k].split()[:2]
            lines.append((f"[wiring] {k}", what, ctl, int(pin, 16) if pin.startswith("0x") else int(pin)))
    inp = board.get("input", {})
    names = {n: "buttons" for n in inp.get("buttons", [])} | {inp[k]: k for k in INPUT_DEVICES if k in inp}
    lines += [(f"[input] {names[dev]}", f"{dev} ({key})", ctl, pin) for dev, key, ctl, pin in input_wake_keys(nodes, names)]
    for field, what, ctl, pin in lines:
        found = wake_map(src, dt_compatible(nodes, ctl))
        if not found or found[1] is None:
            continue
        path, name, pins = found
        if pin not in pins:
            raise Bad(f"{ident}: board {b} {field}: GPIO {pin} of {ctl} is not in {name} ({path}), the GPIOs that can "
                      f"wake the SoC from deep sleep: {what} would not wake the phone")


def check_fingerprint_part(ident, board, keypad):
    """A keypad with a fingerprint sensor (check_fingerprint_place) on a
    real board: the board lists the sensor's part."""
    if keypad.get("fingerprint") and not board.get("virtual") and \
            not any("fingerprint" in part_kinds(p) for p in board.get("part", [])):
        raise Bad(f"{ident}: keypad {keypad['id']} has a fingerprint sensor, board {board['id']} no fingerprint part")


def check_fingerprint_size(ident, board, keypad):
    """A keypad's fingerprint sensor in a key is the key cap's surface,
    read by a finger resting on it: its sensing area (fingerprint_mm) and
    the cap (fingerprint_cap_mm), [width, height] in millimetres, the area
    inside the cap. A real board's keypad gives both."""
    where = f"{ident}: keypad {keypad['id']}"
    area, cap = keypad.get("fingerprint_mm"), keypad.get("fingerprint_cap_mm")
    if area is None and cap is None:
        if keypad.get("fingerprint") and not board.get("virtual"):
            raise Bad(f"{where}: a fingerprint sensor without its size (fingerprint_mm, fingerprint_cap_mm)")
        return
    if not keypad.get("fingerprint"):
        raise Bad(f"{where}: fingerprint_mm and fingerprint_cap_mm without a fingerprint sensor (fingerprint)")
    for k, v in (("fingerprint_mm", area), ("fingerprint_cap_mm", cap)):
        if not (isinstance(v, list) and len(v) == 2 and all(positive(x) for x in v)):
            raise Bad(f"{where}: {k} is [width, height] in mm")
    if area[0] > cap[0] or area[1] > cap[1]:
        raise Bad(f"{where}: a {area[0]}x{area[1]} mm sensing area is larger than its {cap[0]}x{cap[1]} mm key cap")


def sound_switch(board):
    """The board's hardware sound-profile switch ([input] sound_switch), or ""."""
    return board.get("input", {}).get("sound_switch", "")


def check_input_devices(ident, board):
    """The sound switch and the lid switch are input devices' names as the
    kernel gives them (EVIOCGNAME: at most 79 bytes here), not one of the
    buttons nor each other."""
    inp, b = board.get("input", {}), board["id"]
    for k in inp:
        if k not in INPUT_KEYS:
            raise Bad(f"{ident}: board {b} [input]: unknown {k!r}")
    for k, what in INPUT_DEVICES.items():
        if k not in inp:
            continue
        s = inp[k]
        if not isinstance(s, str) or not s or s.strip() != s or len(s.encode()) > 79 or not s.isprintable() or "|" in s:
            raise Bad(f"{ident}: board {b} [input]: {k} {s!r} is an input device's name")
        if s in inp.get("buttons", []):
            raise Bad(f"{ident}: board {b} [input]: {s!r} is a button and the {what}")
    if "lid" in inp and inp["lid"] == inp.get("sound_switch"):
        raise Bad(f"{ident}: board {b} [input]: {inp['lid']!r} is the sound switch and the lid switch")
    own = inp.get("keys", [])
    if not isinstance(own, list) or len(set(own)) != len(own) or not all(k in keys() and k != "power" for k in own):
        raise Bad(f"{ident}: board {b} [input]: keys are keys.toml's names, once each, not power (power_key says that)")
    if not is_phone(board):
        for k in inp:
            if k not in INPUT_DEVICES and k not in ("keys", "rescue_keys"):
                raise Bad(f"{ident}: board {b} [input]: {k!r}: a board that is not a whole phone has only its sound_switch, lid, keys and rescue_keys here")


def check_rescue_keys(ident, board):
    """Rescue mode's keys ([input] rescue_keys, RESCUE_KEYS without it):
    only on a board with rescue mode (its [partitions]: an A/B disk), each
    one of the board's own keys ([input] keys, power with power_key; any
    key on the emulator, whose keys are the test's), two or more of them
    (one key alone is held in a pocket), each one phone-rescue looks for.
    An empty list: the initramfs reads none of the board's keys, and only
    the bootloader's word or the boot count bring rescue mode."""
    inp, b = board.get("input", {}), board["id"]
    if "rescue_keys" not in inp and "partitions" not in board:
        return
    if "partitions" not in board:
        raise Bad(f"{ident}: board {b} [input]: rescue_keys without [partitions]: rescue mode is the A/B disk's")
    want = inp.get("rescue_keys", RESCUE_KEYS)
    if not isinstance(want, list) or not all(isinstance(k, str) for k in want) or len(set(want)) != len(want):
        raise Bad(f"{ident}: board {b} [input]: rescue_keys are keys.toml's names, once each")
    if len(want) == 1:
        raise Bad(f"{ident}: board {b} [input]: rescue_keys {want[0]!r} alone: one key is held in a pocket; name two or more")
    table = keys()
    own = set(inp.get("keys", [])) | ({"power"} if board.get("power_key") else set())
    for k in want:
        if k not in table:
            raise Bad(f"{ident}: board {b} [input]: rescue_keys: no key {k!r} in keys.toml")
        if table[k][0] not in RESCUE_NAMES:
            raise Bad(f"{ident}: board {b} [input]: rescue_keys: {k!r} ({table[k][0]}) is no key phone-rescue looks for")
        if not board.get("virtual") and k not in own:
            raise Bad(f"{ident}: board {b} [input]: rescue_keys: {k!r} is not one of the board's own keys "
                      f"([input] keys, power with power_key)")


def rescue_names(board):
    """The board's rescue keys as phone-rescue names them (partitions.conf's
    rescue_keys=)."""
    table = keys()
    return [RESCUE_NAMES[table[k][0]] for k in board.get("input", {}).get("rescue_keys", RESCUE_KEYS)]


def check_keymap(ident, board, form):
    """A whole phone's [keymap]: input codes (decimal, 1..KEY_MAX) to keys
    of keys.toml. It lists every key of the phone's keypad, those whose
    code is already the key's too, so the keys the form factor needs must
    all be in it."""
    if "keymap" not in board:
        return
    b, km = board["id"], board["keymap"]
    if not isinstance(km, dict) or not km:
        raise Bad(f"{ident}: board {b}: keymap is a table of input codes to key names")
    table = keys_mapped()
    for code, key in km.items():
        if not re.fullmatch(r"[1-9][0-9]*", code) or int(code) > KEY_MAX:
            raise Bad(f"{ident}: board {b} [keymap]: {code!r} is not an input code (1..{KEY_MAX})")
        if key not in table:
            raise Bad(f"{ident}: board {b} [keymap]: {code} = {key!r} is no key in keys.toml")
    missing = (NEEDED | FORM_KEYS.get(form, set())) - set(km.values())
    if missing:
        raise Bad(f"{ident}: board {b} [keymap] lacks {', '.join(sorted(missing))}")


def keys_mapped():
    """The keys phone-paint maps (a keymap may name no other)."""
    with open(os.path.join(SKUS, "keys.toml"), "rb") as f:
        return tomllib.load(f)["keys"]


def phone_screen(ident, display, rotate):
    """What a whole phone's renderer draws, as the form factor sees it: the
    panel less its inset rows, which phone-paint leaves dark by centring the
    frame on the panel (kms::letterbox)."""
    inset = display.get("inset", 0)
    if rotate and inset:
        raise Bad(f"{ident}: a panel with inset rows cannot be turned (the renderer turns whole panels only)")
    w, h = display["width"], display["height"] - 2 * inset
    return (h, w) if rotate else (w, h)


def check_unverified(ident, board):
    """unverified lists the board's values still to confirm on the device,
    as field or table.field."""
    marks = board.get("unverified", [])
    if not isinstance(marks, list):
        raise Bad(f"{ident}: board {board['id']}: unverified is a list of fields")
    for m in marks:
        table, _, key = m.rpartition(".") if isinstance(m, str) else ("", "", "")
        where = board.get(table) if table else board
        if not key or not isinstance(where, dict) or key not in where:
            raise Bad(f"{ident}: board {board['id']}: unverified {m!r} is not one of its values")


# A board's hardware beyond what its other fields say ([[part]],
# 24-sku-framework.md §9): each part by what it is (kind, one or a list),
# its name, the bus it is on and the mainline driver that binds it: the
# device tree compatible and the kernel source file(s) that match it, or
# driver = "none" where mainline has none; on a virtual board (QEMU) a part
# on the virtual bus is a device the kernel makes itself (mac80211_hwsim,
# vivid), with its driver's source and no compatible. It is the board's
# bill of materials for a builder (sku.py parts); at run time only the line's
# hardware test reads it, as the kinds sku.json's factory lists (factory_json).
PART_KINDS = (
    "gpu", "display", "video-codec", "modem", "mobile-data", "wifi", "bluetooth", "gnss",
    "sound-card", "codec", "amplifier", "headphone-jack", "fm-radio",
    "camera", "camera-receiver", "isp", "focus", "flash",
    "light", "proximity", "accelerometer", "gyroscope", "magnetometer", "haptics", "fingerprint", "nfc",
    "charger", "fuel-gauge", "typec", "rtc", "watchdog", "led", "keyboard-backlight", "backlight", "buttons",
    "lid", "usb-host", "power-switch",
)
PART_BUSES = ("soc", "i2c", "spi", "uart", "spmi", "soundwire", "i2s", "csi", "dsi", "usb", "pcie", "sdio", "gpio", "pwm", "virtual")
PART_FIELDS = {"kind", "name", "bus", "compatible", "driver", "facing"}
FACINGS = ("front", "back")
COMPATIBLE = re.compile(r"[a-z0-9][a-z0-9-]*(,[a-z0-9][a-z0-9.+_-]*)?")
DRIVER_SOURCE = re.compile(r"(drivers|sound)(/[A-Za-z0-9_+-][A-Za-z0-9_.+-]*)+\.c")


def part_kinds(p):
    k = p.get("kind")
    return [k] if isinstance(k, str) else k


def part_drivers(p):
    """A part's driver source files, [] for driver = "none"."""
    d = p.get("driver")
    if d == "none":
        return []
    return [d] if isinstance(d, str) else d


def check_parts(ident, board, src=None):
    """The board's [[part]] table; with a kernel tree (src: kernel_src()'s
    when None) each driver file exists and one of them matches the
    compatible."""
    b, parts = board["id"], board.get("part", [])
    where = f"{ident}: board {b} [[part]]"
    if not isinstance(parts, list) or not all(isinstance(p, dict) for p in parts):
        raise Bad(f"{where}: is a list of tables")
    for p in parts:
        name = p.get("name")
        if not isinstance(name, str) or not name or name.strip() != name:
            raise Bad(f"{where}: {p} has no name")
        for k in p:
            if k not in PART_FIELDS:
                raise Bad(f"{where} {name}: unknown {k!r}")
        kinds = part_kinds(p)
        if not isinstance(kinds, list) or not kinds or len(set(kinds)) != len(kinds) or \
                not all(isinstance(k, str) and k in PART_KINDS for k in kinds):
            raise Bad(f"{where} {name}: kind {p.get('kind')!r} is not one or more of {', '.join(PART_KINDS)}")
        if p.get("bus") not in PART_BUSES:
            raise Bad(f"{where} {name}: bus {p.get('bus')!r} is not one of {', '.join(PART_BUSES)}")
        if ("camera" in kinds) != ("facing" in p) or p.get("facing", "front") not in FACINGS:
            raise Bad(f"{where} {name}: a camera, and only a camera, faces front or back (facing)")
        drivers = part_drivers(p)
        if p.get("driver") == "none":
            if "compatible" in p:
                raise Bad(f"{where} {name}: no mainline driver (driver = \"none\") binds a compatible")
            continue
        if not isinstance(drivers, list) or not drivers or \
                not all(isinstance(d, str) and DRIVER_SOURCE.fullmatch(d) for d in drivers):
            raise Bad(f"{where} {name}: driver {p.get('driver')!r} is not \"none\" or kernel source files (drivers/....c, sound/....c)")
        if (p["bus"] == "virtual") != bool(board.get("virtual")):
            raise Bad(f"{where} {name}: the virtual bus is a virtual board's, and a virtual board's parts are on it")
        if p["bus"] == "virtual":
            if "compatible" in p:
                raise Bad(f"{where} {name}: a virtual device is in no device tree (no compatible)")
            continue
        c = p.get("compatible")
        if not isinstance(c, str) or not COMPATIBLE.fullmatch(c):
            raise Bad(f"{where} {name}: compatible {c!r} is not a device tree compatible")
    src = kernel_src() if src is None else src
    if not src:
        return
    for p in parts:
        texts = []
        for d in part_drivers(p):
            path = os.path.join(src, d)
            if not os.path.isfile(path):
                raise Bad(f"{where} {p['name']}: {d} is not in the kernel tree {src}")
            with open(path, errors="replace") as f:
                texts.append(f.read())
        if texts and "compatible" in p and not any(f'"{p["compatible"]}"' in t for t in texts):
            raise Bad(f"{where} {p['name']}: {', '.join(part_drivers(p))} does not match {p['compatible']!r} in {src}")


# The line's hardware test (40-testing.md §10): its checks by id, as
# factory/plan.go has them, which an SKU's [factory] optional names (the
# checks whose failure does not fail the unit; "kind.*" for every check of
# a kind); storage_gb: the least the internal disks hold together, in GB
# (10^9 bytes), checked when given.
FACTORY_CHECKS = (
    "input.keypad", "input.buttons", "input.sound-switch", "input.lid", "input.touch", "display.mode",
    "audio.card", "audio.ucm", "vibrator", "sensor.light", "sensor.proximity", "sensor.accelerometer",
    "sensor.gyroscope", "sensor.magnetometer", "battery", "rtc", "storage", "memory", "wifi", "bluetooth",
    "modem", "sim", "keystore",
    "keys", "display.patterns", "touch", "speaker", "microphone", "vibrator.felt", "camera.back", "camera.front",
)
FACTORY_KEYS = {"optional", "storage_gb"}


def check_factory(ident, sku):
    f = sku.get("factory", {})
    if not isinstance(f, dict):
        raise Bad(f"{ident}: [factory] is a table")
    for k in f:
        if k not in FACTORY_KEYS:
            raise Bad(f"{ident}: [factory]: unknown {k!r}")
    kinds = {c.split(".")[0] for c in FACTORY_CHECKS if "." in c}
    opt = f.get("optional", [])
    if not isinstance(opt, list) or not all(isinstance(c, str) for c in opt) or \
            not all(c in FACTORY_CHECKS or c.endswith(".*") and c[:-2] in kinds for c in opt):
        raise Bad(f"{ident}: [factory]: optional names checks of the line's test ({', '.join(FACTORY_CHECKS)}) or kind.*")
    if "storage_gb" in f and not (isinstance(f["storage_gb"], int) and not isinstance(f["storage_gb"], bool) and f["storage_gb"] > 0):
        raise Bad(f"{ident}: [factory]: storage_gb is a whole number of GB")


# An SKU's [battery] (28-battery.md §13.1): the cell's capacity in mAh (the
# least the phone's design takes, 24-sku-framework.md §9.6) and the days
# it is made to last on it, with only standby and in light use, if it has
# a target. sku.json carries it; the standby report and phone-powerlog
# report measure a night against it (hal/powerlog's Budget, which counts
# on the same share of the capacity and the same light use a day).
BATTERY_KEYS = {"capacity_mah", "standby_target_days", "use_target_days"}
BATTERY_USABLE, LIGHT_USE_MAH = 0.9, 155


def check_battery(ident, sku):
    b = sku.get("battery")
    if b is None:
        return
    if not isinstance(b, dict):
        raise Bad(f"{ident}: [battery] is a table")
    for k in b:
        if k not in BATTERY_KEYS:
            raise Bad(f"{ident}: [battery]: unknown {k!r}")

    def whole(v, lo, hi):
        return isinstance(v, int) and not isinstance(v, bool) and lo <= v <= hi

    cap = b.get("capacity_mah")
    if not whole(cap, 100, 20000):
        raise Bad(f"{ident}: [battery]: capacity_mah is the cell's capacity, a whole number of mAh from 100 to 20000")
    for k in ("standby_target_days", "use_target_days"):
        if k in b and not whole(b[k], 1, 60):
            raise Bad(f"{ident}: [battery]: {k} is a whole number of days from 1 to 60")
    if b.get("standby_target_days", 60) < b.get("use_target_days", 1):
        raise Bad(f"{ident}: [battery]: standby_target_days is fewer than use_target_days (light use takes more than standby)")
    if "use_target_days" in b and BATTERY_USABLE * cap / b["use_target_days"] <= LIGHT_USE_MAH:
        raise Bad(f"{ident}: [battery]: {cap} mAh cannot last {b['use_target_days']} days of light use: "
                  f"{LIGHT_USE_MAH} mAh a day of {BATTERY_USABLE:.0%} of it leave nothing for standby (28-battery.md §13.1)")


def factory_json(r):
    """sku.json's factory: what the line's hardware test checks beyond the
    rest of sku.json (factory/sku.go). keys: each key the operator presses
    once; keypad: the keypad of the phone's own, its chip and the codes its
    input device reports (none for a USB keyboard; absent for a whole
    phone's Bluetooth or USB keyboard, which is not the phone's); buttons:
    the board's button devices; parts: the [[part]] kinds, a camera as
    camera-<facing>; panel: the main panel's pixels."""
    sku, board, keypad, display = r["sku"], r["board"], r["keypad"], r["display"]
    table, inp = keys(), board.get("input", {})
    names, pad = set(), None
    if "matrix" in keypad:
        names = set(keypad["matrix"].values())
        pad = {"chip": keypad["chip"], "codes": sorted({table[k][1] for k in names})}
    elif "keymap" in board:
        names = set(board["keymap"].values())
        pad = {"chip": keypad["chip"], "codes": sorted(int(c) for c in board["keymap"])}
    elif keypad.get("chip") == "usb":
        names = NEEDED | FORM_KEYS.get(DEVICES[r["device"]][2], set())
        pad = {"chip": "usb"}
    names |= set(inp.get("keys", []))
    if board.get("power_key"):
        names.add("power")
    parts = set()
    for p in board.get("part", []):
        parts |= {f"camera-{p['facing']}" if k == "camera" else k for k in part_kinds(p)}
    out = {"keys": sorted(names), "panel": [display["width"], display["height"]], "parts": sorted(parts)}
    if pad:
        out["keypad"] = pad
    if inp.get("buttons"):
        out["buttons"] = inp["buttons"]
    out |= {k: v for k, v in sku.get("factory", {}).items() if k in FACTORY_KEYS}
    return out


def parts_table(board):
    """The board's parts, one a line: kinds (a camera's facing), bus,
    compatible, driver files, name."""
    lines = []
    for p in board.get("part", []):
        kinds = ",".join(k + (f"({p['facing']})" if k == "camera" else "") for k in part_kinds(p))
        lines.append(f"{kinds:28} {p['bus']:9} {p.get('compatible', '-'):32} {' '.join(part_drivers(p)) or 'none'}  {p['name']}")
    return lines


# The board's NFC controller as phone-nfcd opens it (programs/nfcd): the
# simulated one, a raw NCI device, or a device of the kernel's NFC
# subsystem (the first one, or the one named).
NFC = re.compile(r"sim|nci:/dev/[\w./-]+|netlink(:nfc\d+)?")
# What phone-nfcd.service (phone-fw) gives up on a board whose controller is
# the kernel's NFC subsystem: the shared unit keeps nfcd, which parses
# whatever tag is held to the phone, in an empty network namespace with
# AF_UNIX sockets only, and the subsystem exists only in the initial one
# (generic netlink, AF_NFC). phone-sku installs it as the unit's drop-in
# where the kas overlay says PHONE_SKU_NFC_NETLINK; still no IP sockets.
NFCD_NETLINK = ("[Service]", "PrivateNetwork=no", "RestrictAddressFamilies=",
                "RestrictAddressFamilies=AF_UNIX AF_NETLINK AF_NFC")


# Where the Shell reads the board's sensors (hal/sensor's backends): the
# kernel's IIO devices, or a sensor program outside Kario that serves them
# on a socket (a vendor's sensor HAL in front of a sensor hub,
# 24-sku-framework.md §8.6.1).
SENSOR_BACKENDS = ("iio", "hub")


def check_leds(ident, board):
    """The board's notification LED and backlight: Linux class device names
    (hal/led, hal/backlight), a channel intensity each for a multicolor LED."""
    leds = board.get("leds", {})
    for k in leds:
        if k not in ("notify", "notify_color"):
            raise Bad(f"{ident}: board {board['id']} [leds]: unknown {k!r}")
    if "notify" in leds and not class_name(leds["notify"]):
        raise Bad(f"{ident}: board {board['id']}: notify LED {leds['notify']!r} is not an LED class name")
    color = leds.get("notify_color", [])
    if color and ("notify" not in leds or not all(isinstance(c, int) and 0 <= c <= 255 for c in color)):
        raise Bad(f"{ident}: board {board['id']}: notify_color is 0..255 per channel of the notify LED")
    for k in ("backlight", "keyboard_backlight", "light_sensor"):
        if k in board and not class_name(board[k]):
            raise Bad(f"{ident}: board {board['id']}: {k} {board[k]!r} is not a class name")
    if board.get("sensors", "iio") not in SENSOR_BACKENDS:
        raise Bad(f"{ident}: board {board['id']}: sensors {board['sensors']!r} is not one of {', '.join(SENSOR_BACKENDS)}")
    # The proximity sensor's raw count from which it is near, for a driver
    # without in_proximity_nearlevel (hal/sensor/proximity.go).
    if "proximity_near" in board:
        near = board["proximity_near"]
        if isinstance(near, bool) or not isinstance(near, int) or near <= 0:
            raise Bad(f"{ident}: board {board['id']}: proximity_near {near!r} is not a raw count above 0")
        if not any("proximity" in part_kinds(p) for p in board.get("part", [])):
            raise Bad(f"{ident}: board {board['id']}: proximity_near without a proximity sensor among its parts")
    if not NFC.fullmatch(str(board.get("nfc", "sim"))):
        raise Bad(f"{ident}: board {board['id']}: nfc {board['nfc']!r} is not sim, nci:/dev/<node> or netlink[:nfc<n>]")
    if board.get("fingerprint", "none") not in ("sim", "none"):
        raise Bad(f"{ident}: board {board['id']}: fingerprint {board['fingerprint']!r} is not sim or none")


# Where a keypad carries the fingerprint sensor (its fingerprint). "ok-key"
# is short for FINGERPRINT_OK_KEY: an area sensor on the surface of the OK
# key, under its cap and as large as the cap allows, that reads a finger
# resting on it without a press; keystored powers it only for the system's
# payment and security prompts (31-lock-and-biometrics.md §4.5). A sensor
# read only by pressing the key would make OK a fingerprint key, and is
# refused. Left out, the board's sensor, if it has one, is a sensor of its
# own.
FINGERPRINT_PLACES = ("ok-key",)
FINGERPRINT_OK_KEY = {"at": "ok-key", "sensor": "area", "read": "touch"}


def fingerprint_at(keypad):
    """sku.json's fingerprint_at: where the keypad's sensor is, "" if it has none."""
    place = keypad.get("fingerprint") or ""
    return place.get("at", "") if isinstance(place, dict) else place


def check_fingerprint_place(ident, keypad):
    place = keypad.get("fingerprint")
    if place is None:
        return
    what = f"{ident}: keypad {keypad['id']}: fingerprint"
    if isinstance(place, dict):
        if set(place) != set(FINGERPRINT_OK_KEY):
            raise Bad(f"{what} names {', '.join(sorted(FINGERPRINT_OK_KEY))}, not {', '.join(sorted(place)) or 'nothing'}")
        if place["sensor"] != "area":
            raise Bad(f"{what}: sensor {place['sensor']!r} is not area (an area sensor under the key's cap)")
        if place["read"] != "touch":
            raise Bad(f"{what}: read {place['read']!r} is not touch (pressing OK must stay OK, not a fingerprint)")
        place = place["at"]
    if place not in FINGERPRINT_PLACES:
        raise Bad(f"{what} {place!r} is not one of {', '.join(FINGERPRINT_PLACES)}")
    if "matrix" in keypad and "ok" not in keypad["matrix"].values():
        raise Bad(f"{what}: a sensor on the OK key, but no ok key")


def check_gnss(ident, board):
    """The board's location receiver, as location.ParseSpec reads it: sim,
    modemmanager, nmea:/dev/<node>[@<baud>], or fifo:<name> (in the Shell's
    run directory) or fifo:/<path>."""
    if "gnss" not in board:
        return
    g = board["gnss"]
    kind, _, rest = g.partition(":") if isinstance(g, str) else ("", "", "")
    path, _, baud = rest.partition("@")
    ok = {
        "sim": rest == "",
        "modemmanager": rest == "",
        "nmea": path.startswith("/dev/") and ".." not in path and (baud == "" or baud in BAUDS),
        "fifo": "@" not in rest and ".." not in path and (re.fullmatch(r"[\w.-]+", path) is not None or path.startswith("/")),
    }.get(kind, False)
    if not ok:
        raise Bad(f"{ident}: board {board['id']}: gnss {g!r} is not sim, modemmanager, nmea:/dev/<node>[@<baud>] or fifo:<name>")


# The serial speeds a GNSS receiver may be read at (location/stream.go).
BAUDS = {"4800", "9600", "19200", "38400", "57600", "115200", "230400", "460800", "921600"}

# telephonyd's built-in backends (telephonyd/src/backend.cpp), one of which
# a board's modem names; sku.json's default is sim. What is particular to
# the SoC beside it (IMS, the carrier's configuration, the voice path, the
# SIM slot) is the board's glue (24-sku-framework.md §8.8).
MODEMS = ("sim", "modemmanager")


def check_modem(ident, board):
    m = board.get("modem", "sim")
    if m not in MODEMS:
        raise Bad(f"{ident}: board {board['id']}: modem {m!r} is not one of {', '.join(MODEMS)}")


# What serves a board's modem when it asks the system for its IMS (VoLTE)
# bearers (ims), and the backend it opens them through: 81voltd answers
# QMI's IMS data service on QRTR and opens them through ModemManager. The
# SKU's kas overlay sets PHONE_IMS, from which the board's Yocto machine
# installs it.
IMS = {"81voltd": "modemmanager"}


def check_ims(ident, board, conf=None):
    """The board's ims: a daemon of IMS, beside the modem backend it opens
    the bearers through; the board's machine (conf: (path, text), the
    machine's file when None) installs it from PHONE_IMS and never by
    itself."""
    b, v = board["id"], board.get("ims")
    if v is not None:
        if v not in IMS:
            raise Bad(f"{ident}: board {b}: ims {v!r} is not one of {', '.join(IMS)}")
        if board.get("modem") != IMS[v]:
            raise Bad(f"{ident}: board {b}: ims {v} opens the bearers through the {IMS[v]} backend: modem is {IMS[v]}")
    conf = conf or machine_conf(board)
    if conf is None:
        return
    path, text = conf
    where = shown(path)
    code = [l for l in re.sub(r"\\\n", " ", text).splitlines() if not l.lstrip().startswith("#")]
    if v is not None and not any(re.search(r"\bPHONE_IMS\b", l) for l in code):
        raise Bad(f"{ident}: board {b} has ims = {v!r}, {where} does not install it from PHONE_IMS")
    for d in IMS:
        if any(re.search(rf"(?<![\w-]){d}(?![\w-])", l) and "PHONE_IMS" not in l for l in code):
            raise Bad(f"{ident}: {where} installs {d} whatever the SKU: install it from PHONE_IMS (the board's ims)")


# A board's processor ([cpu], 24-sku-framework.md §2): features, the
# words of its /proc/cpuinfo Features line. The SKU's kas overlay hands
# them to the image check (phone-cpucheck.bbclass, files/phone-cpu-check.py),
# which fails a build whose programs use an extension the list lacks.
# Without [cpu] nothing is checked.
CPU_KEYS = {"features"}
CPU_CHECK = os.path.join(LAYER, "files", "phone-cpu-check.py")


@functools.cache
def cpu_check():
    """files/phone-cpu-check.py, for the words it knows."""
    spec = importlib.util.spec_from_file_location("phone_cpu_check", CPU_CHECK)
    m = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(m)
    return m


def check_cpu(ident, board):
    b, c = board["id"], board.get("cpu")
    if c is None:
        return
    if not isinstance(c, dict):
        raise Bad(f"{ident}: board {b}: cpu is a table")
    for k in c:
        if k not in CPU_KEYS:
            raise Bad(f"{ident}: board {b} [cpu]: unknown {k!r}")
    f = c.get("features")
    if not isinstance(f, list) or not f or not all(isinstance(w, str) for w in f):
        raise Bad(f"{ident}: board {b} [cpu]: features is a list of the words of /proc/cpuinfo's Features")
    if len(set(f)) != len(f):
        raise Bad(f"{ident}: board {b} [cpu]: features names a word twice")
    if bad := cpu_check().unknown(f):
        raise Bad(f"{ident}: board {b} [cpu]: {' '.join(bad)}: not words of /proc/cpuinfo's Features")
    for need in ("fp", "asimd"):
        if need not in f:
            raise Bad(f"{ident}: board {b} [cpu]: features without {need}, which every AArch64 processor has")


# A board's real-time clock ([rtc], hal/rtc): read_only (setting it fails,
# so setting the time does not write it), offset (the system time is kept
# as an offset from the read-only RTC and set from both at boot), alarm
# (the wake alarm: "relative", "+N" seconds from the RTC's own time, right
# on any RTC; "absolute", the wake time itself, right only on an RTC that
# runs on the system's clock). Without [rtc]: settable, relative alarms.
RTC = {"read_only": False, "offset": False, "alarm": "relative"}
ALARMS = ("relative", "absolute")


def rtc(board):
    """The board's [rtc] with the defaults filled in."""
    return {**RTC, **board.get("rtc", {})}


def check_rtc(ident, board):
    b, r = board["id"], board.get("rtc", {})
    if not isinstance(r, dict):
        raise Bad(f"{ident}: board {b}: rtc is a table")
    for k, v in r.items():
        if k not in RTC:
            raise Bad(f"{ident}: board {b} [rtc]: unknown {k!r}")
        if k in ("read_only", "offset") and not isinstance(v, bool):
            raise Bad(f"{ident}: board {b} [rtc]: {k} is true or false")
    r = rtc(board)
    if r["alarm"] not in ALARMS:
        raise Bad(f"{ident}: board {b} [rtc]: alarm {r['alarm']!r} is relative or absolute")
    if r["offset"] and not r["read_only"]:
        raise Bad(f"{ident}: board {b} [rtc]: an offset is kept from a read-only RTC only (a settable one is set)")
    if r["read_only"] and r["alarm"] == "absolute":
        raise Bad(f"{ident}: board {b} [rtc]: a read-only RTC's time is not the system's: its alarm is relative")


# A board's USB-C port as a USB host ([usb], hal/usbhost, 27-usb-typec.md
# §2): host (it can be a host, OTG: keyboards, mice and hubs; the kernel's
# Type-C driver or a host controller of its own makes it one), vbus_ma
# (what the phone gives the devices on VBUS when it powers them: 500 for
# Type-C's default USB 2 current, up to 3000; a device that would draw
# more is left unconfigured), controller (the port's host controller, a
# word of its sysfs path such as "a600000.usb", where the board has
# another one inside, a fingerprint sensor's: only the port's devices wait
# for the Shell and count against vbus_ma; empty: every host controller).
# Without [usb]: a USB device only.
USB = {"host": False, "vbus_ma": 500, "controller": ""}
VBUS_MAX = 3000
CONTROLLER = re.compile(r"^[0-9a-z][0-9a-z_.:@-]{0,63}$")
# [usb] keys only the build reads (not in sku.json): device, the port's
# device controller (its device tree node's SoC compatible), and phy, its
# high-speed PHY's; their drivers must be built into the machine's kernel
# (slot-init's debug hold and the USB console come up in the initramfs,
# before any module can load). A board with a machine names both, or
# device = "none" (and no phy) when its kernel has no device controller.
USB_BUILD = ("device", "phy")
# The kernel options each one's driver needs (drivers/usb/dwc3 and
# drivers/phy/qualcomm of 6.18 and sdm845-7.1-rc1): a tuple inside is one
# of them (the controller in dual-role or gadget-only mode).
DWC3_QCOM = ("CONFIG_USB_DWC3", "CONFIG_USB_DWC3_QCOM", ("CONFIG_USB_DWC3_DUAL_ROLE", "CONFIG_USB_DWC3_GADGET"))
USB_DEVICE_CONTROLLERS = {
    # "qcom,dwc3": dwc3-qcom-legacy.c, with a "snps,dwc3" child
    "qcom,sdm845-dwc3": DWC3_QCOM,
    "qcom,sm6115-dwc3": DWC3_QCOM,
    # "qcom,snps-dwc3": dwc3-qcom.c, one flattened node
    "qcom,sc7280-dwc3": DWC3_QCOM,
}
USB_PHYS = {
    "qcom,sdm845-qusb2-phy": ("CONFIG_PHY_QCOM_QUSB2",),
    "qcom,sm6115-qusb2-phy": ("CONFIG_PHY_QCOM_QUSB2",),
    # "qcom,usb-snps-hs-7nm-phy": phy-qcom-snps-femto-v2.c
    "qcom,sc7280-usb-hs-phy": ("CONFIG_PHY_QCOM_USB_SNPS_FEMTO_V2",),
}


def usb(board):
    """The board's [usb] with the defaults filled in."""
    return {**USB, **board.get("usb", {})}


def check_usb(ident, board):
    b, u = board["id"], board.get("usb", {})
    if not isinstance(u, dict):
        raise Bad(f"{ident}: board {b}: usb is a table")
    for k, v in u.items():
        if k not in USB and k not in USB_BUILD:
            raise Bad(f"{ident}: board {b} [usb]: unknown {k!r}")
        if k == "device" and v != "none" and v not in USB_DEVICE_CONTROLLERS:
            raise Bad(f"{ident}: board {b} [usb]: no kernel options known for device controller {v!r} "
                      f"(tools/sku.py USB_DEVICE_CONTROLLERS), or \"none\"")
        if k == "phy" and v not in USB_PHYS:
            raise Bad(f"{ident}: board {b} [usb]: no kernel options known for PHY {v!r} (tools/sku.py USB_PHYS)")
        if k == "host" and not isinstance(v, bool):
            raise Bad(f"{ident}: board {b} [usb]: host is true or false")
        if k == "vbus_ma" and (not isinstance(v, int) or isinstance(v, bool) or not 100 <= v <= VBUS_MAX):
            raise Bad(f"{ident}: board {b} [usb]: vbus_ma is 100 to {VBUS_MAX} mA")
        if k == "controller" and (not isinstance(v, str) or not CONTROLLER.match(v)):
            raise Bad(f"{ident}: board {b} [usb]: controller {v!r} is not a word of a sysfs path")
    if ("vbus_ma" in u or "controller" in u) and not usb(board)["host"]:
        raise Bad(f"{ident}: board {b} [usb]: vbus_ma or controller without host: a device powers nothing")
    if "machine" in board and "device" not in u:
        raise Bad(f"{ident}: board {b} [usb]: a board with a machine names its device controller (device, or \"none\")")
    if ("phy" in u) != (u.get("device", "none") != "none"):
        raise Bad(f"{ident}: board {b} [usb]: phy goes with a device controller, and a device controller with its phy")


def check_usb_kconfig(ident, board, kconfig=None):
    """The board's USB device controller and PHY drivers built into its
    machine's kernel (kconfig: the options set, the machine's fragments'
    when None)."""
    u = board.get("usb", {})
    if u.get("device", "none") == "none":
        return
    have = machine_kconfig(board) if kconfig is None else kconfig
    if have is None:
        return
    need = USB_DEVICE_CONTROLLERS[u["device"]] + USB_PHYS[u["phy"]]
    missing = [" or ".join(o) if isinstance(o, tuple) else o for o in need
               if not any(have.get(x) == "y" for x in (o if isinstance(o, tuple) else (o,)))]
    if missing:
        raise Bad(f"{ident}: board {board['id']}: its machine's kernel does not build {', '.join(missing)} in "
                  f"(USB device controller {u['device']}, PHY {u['phy']}; the kernel recipe's fragments)")


# A board's hardware watchdog as systemd arms it ([watchdog]): runtime
# (RuntimeWatchdogSec: PID 1 pings it while the system runs), reboot
# (RebootWatchdogSec: armed when PID 1 hands a reboot over to
# systemd-shutdown, which pings it and leaves it armed through the final
# reboot()), kexec (KExecWatchdogSec), each "off", "default" (the timeout
# the hardware has) or a time in s, min or h; pretimeout
# (RuntimeWatchdogPreSec: how long before the reset the driver's interrupt
# comes, where the kernel's governor panics into pstore), "off" or a time
# shorter than runtime (the kernel refuses one that is not); max_timeout:
# the longest timeout the board's driver takes, in seconds (above it
# WDIOC_SETTIMEOUT fails with EINVAL, and systemd disarms the watchdog).
# What a board leaves out is systemd's own. phone-sku installs it as a
# system.conf drop-in (watchdog.conf).
WATCHDOG = {"runtime": "RuntimeWatchdogSec", "pretimeout": "RuntimeWatchdogPreSec", "reboot": "RebootWatchdogSec",
            "kexec": "KExecWatchdogSec"}
SYSTEMD_WATCHDOG = {"runtime": "off", "pretimeout": "off", "reboot": "10min", "kexec": "off"}
WATCHDOG_TIME = re.compile(r"off|default|([1-9][0-9]*)(s|min|h)")
WATCHDOG_UNITS = {"s": 1, "min": 60, "h": 3600}


def check_watchdog(ident, board):
    b, w = board["id"], board.get("watchdog", {})
    where = f"{ident}: board {b} [watchdog]"
    if not isinstance(w, dict):
        raise Bad(f"{ident}: board {b}: watchdog is a table")
    for k, v in w.items():
        if k == "max_timeout":
            if not isinstance(v, int) or isinstance(v, bool) or v <= 0:
                raise Bad(f"{where}: max_timeout is the longest timeout the driver takes, in whole seconds")
        elif k not in WATCHDOG:
            raise Bad(f"{where}: unknown {k!r}")
        elif not isinstance(v, str) or not WATCHDOG_TIME.fullmatch(v):
            raise Bad(f"{where}: {k} = {v!r} is not off, default or a time (30s, 2min, 1h)")
    pre = WATCHDOG_TIME.fullmatch(w.get("pretimeout", "off"))
    if pre.group(0) == "default":
        raise Bad(f"{where}: pretimeout = 'default' is not off or a time (10s)")
    if pre.group(1):
        run = WATCHDOG_TIME.fullmatch(w.get("runtime", "off"))
        if not run.group(1):
            raise Bad(f"{where}: pretimeout {pre.group(0)} needs a runtime time: it is counted back from that timeout")
        if int(pre.group(1)) * WATCHDOG_UNITS[pre.group(2)] >= int(run.group(1)) * WATCHDOG_UNITS[run.group(2)]:
            raise Bad(f"{where}: pretimeout {pre.group(0)} is not shorter than runtime {run.group(0)}: the kernel refuses it")
    if "max_timeout" not in w:
        return
    for k in WATCHDOG:
        v = w.get(k, SYSTEMD_WATCHDOG[k])
        m = WATCHDOG_TIME.fullmatch(v)
        if m.group(1) and int(m.group(1)) * WATCHDOG_UNITS[m.group(2)] > w["max_timeout"]:
            raise Bad(f"{where}: {k} {v}{'' if k in w else ' (systemd default)'} is more than the watchdog takes "
                      f"({w['max_timeout']} s): its driver refuses it and systemd disarms the watchdog")


def watchdog_conf(board):
    """The board's [watchdog] as a systemd system.conf drop-in (only its
    comment where the board leaves systemd's own)."""
    w = board.get("watchdog", {})
    head = f"# The board {board['id']}'s hardware watchdog for systemd (tools/sku.py, sku/boards/{board['id']}.toml [watchdog]).\n"
    keys = [k for k in WATCHDOG if k in w]
    if not keys:
        return head + "# None given: systemd's own.\n"
    return head + "[Manager]\n" + "".join(f"{WATCHDOG[k]}={w[k]}\n" for k in keys)


def nfc_netlink(board):
    """Whether phone-nfcd reaches the board's NFC controller through the
    kernel's NFC subsystem (nfc = "netlink" or "netlink:nfc<n>")."""
    return str(board.get("nfc", "")).split(":")[0] == "netlink"


def nfcd_netlink_conf(board):
    """phone-nfcd.service's drop-in for a board whose NFC is the kernel's
    subsystem (NFCD_NETLINK); None for every other board."""
    if not nfc_netlink(board):
        return None
    return (f"# The board {board['id']}'s NFC controller is the kernel's NFC subsystem (tools/sku.py, "
            f"sku/boards/{board['id']}.toml nfc),\n# which exists only in the initial network namespace.\n"
            + "".join(line + "\n" for line in NFCD_NETLINK))


def machine_conf(board, own=False):
    """The board's Yocto machine configuration (path, text): this layer's
    or (unless own) a BSP layer's; None without a machine or with one no
    layer given has (QEMU's, a BSP layer's left out)."""
    if "machine" not in board:
        return None
    paths = [p for p in (os.path.join(l, "conf", "machine", board["machine"] + ".conf")
                         for l in ([LAYER] if own else layers())) if os.path.exists(p)]
    if len(paths) > 1:
        raise Bad(f"machine {board['machine']} is in {shown(paths[0])} and {shown(paths[1])}")
    if not paths:
        return None
    with open(paths[0]) as f:
        return paths[0], f.read()


# A display's touchscreen ([display] touchscreen, its device tree
# compatible) and what its driver needs in the kernel: built in, the
# touches are there from the start, and under lockdown no module of it has
# to be signed and loaded (phone-lockdown.cfg). A board with a Yocto
# machine of this layer has them =y in its kernel's fragments. QEMU's
# virtual displays name QEMU's device, which the emulator's kernel drives
# with its virtio_input module (phone-qemuarm64.yml installs it).
TOUCHSCREENS = {"syna,rmi4-i2c": ("CONFIG_RMI4_CORE", "CONFIG_RMI4_I2C", "CONFIG_RMI4_F12")}
QEMU_TOUCHSCREENS = ("virtio-multitouch-pci",)


def machine_kconfig(board):
    """What the configuration fragments of the board's machine's kernel set
    ({CONFIG_X: value, "n" for not set}), in the order its recipe lists
    them; None without a machine and kernel recipe in the layers given. A
    fragment is the recipe's own (its files/) or meta-phone's
    (phone-kernel.inc adds those)."""
    conf = machine_conf(board)
    m = conf and re.search(r'^PREFERRED_PROVIDER_virtual/kernel\s*=\s*"([^"]+)"', conf[1], re.M)
    if not m:
        return None
    kdirs = [os.path.join(l, "recipes-kernel", "linux") for l in layers()]
    recipes = sorted(os.path.join(d, f) for d in kdirs if os.path.isdir(d) for f in os.listdir(d)
                     if f.startswith(m.group(1) + "_") and f.endswith(".bb"))
    if not recipes:
        return None
    with open(recipes[0]) as f:
        frags = re.findall(r"file://([\w.-]+\.cfg)", f.read())
    have = {}
    for frag in frags:
        paths = [p for p in (os.path.join(d, "files", frag) for d in (os.path.dirname(recipes[0]), kdirs[0]))
                 if os.path.exists(p)]
        if not paths:
            raise Bad(f"{shown(recipes[0])}: {frag} is neither beside it nor meta-phone's")
        with open(paths[0]) as f:
            for line in f:
                if o := re.match(r"(CONFIG_\w+)=(.*)$", line.strip()):
                    have[o.group(1)] = o.group(2)
                elif o := re.match(r"# (CONFIG_\w+) is not set$", line.strip()):
                    have[o.group(1)] = "n"
    return have


def check_touch(ident, board, display, kconfig=None):
    """The display's touchscreen: QEMU's device on a virtual display; on a
    board with a machine, its driver built into the machine's kernel
    (kconfig: the options set, the machine's fragments' when None)."""
    t = display.get("touchscreen")
    if t is None:
        return
    if display.get("virtual"):
        if t not in QEMU_TOUCHSCREENS:
            raise Bad(f"{ident}: display {display['id']}: touchscreen {t!r} is not QEMU's ({', '.join(QEMU_TOUCHSCREENS)})")
        return
    have = machine_kconfig(board) if kconfig is None else kconfig
    if have is None:
        return
    if t not in TOUCHSCREENS:
        raise Bad(f"{ident}: board {board['id']}: no kernel options known for touchscreen {t!r} (tools/sku.py TOUCHSCREENS)")
    missing = [o for o in TOUCHSCREENS[t] if have.get(o) != "y"]
    if missing:
        raise Bad(f"{ident}: board {board['id']}: its machine's kernel does not build {', '.join(missing)} in "
                  f"(touchscreen {t}; the kernel recipe's fragments)")


def check_audio(ident, board, conf=None):
    """The board's [audio], and the machine's PHONE_AUDIO_* (conf: (path,
    text), the machine's file when None) equal to it."""
    b, a = board["id"], board.get("audio", {})
    if not isinstance(a, dict):
        raise Bad(f"{ident}: board {b}: audio is a table")
    for k, v in a.items():
        if k == "quiet_controls":
            if not isinstance(v, list) or not v or not all(isinstance(c, str) and UCM_NAME.fullmatch(c) for c in v):
                raise Bad(f"{ident}: board {b} [audio]: quiet_controls are the card's mixer controls (names)")
            for need in ("card", "quiet_level"):
                if need not in a:
                    raise Bad(f"{ident}: board {b} [audio]: quiet_controls needs {need}")
            continue
        if k == "quiet_level":
            if not isinstance(v, str) or not QUIET_LEVEL.fullmatch(v):
                raise Bad(f"{ident}: board {b} [audio]: quiet_level = {v!r} is not a level (0% to 100%)")
            if "quiet_controls" not in a:
                raise Bad(f"{ident}: board {b} [audio]: quiet_level needs quiet_controls")
            continue
        if k not in AUDIO:
            raise Bad(f"{ident}: board {b} [audio]: unknown {k!r}")
        if k.endswith("pcm"):
            pattern, what = PCM, "an ALSA PCM (plughw:<card>,<device>)"
        elif k == "card":
            pattern, what = CARD, "a sound card (hw:<n>)"
        else:
            pattern, what = UCM_NAME, "a UCM verb or device"
        if not isinstance(v, str) or not pattern.fullmatch(v):
            raise Bad(f"{ident}: board {b} [audio]: {k} = {v!r} is not {what}")
        for need in AUDIO_NEEDS.get(k, ()):
            if need not in a:
                raise Bad(f"{ident}: board {b} [audio]: {k} needs {need}")
    if a and "pcm" not in a:
        raise Bad(f"{ident}: board {b} [audio]: no pcm (where phone-audiod plays media)")
    if "card" in a:
        for k in ("pcm", "earpiece_pcm", "call_speaker_pcm"):
            if k in a and PCM.fullmatch(a[k]).group(2) != CARD.fullmatch(a["card"]).group(1):
                raise Bad(f"{ident}: board {b} [audio]: {k} {a[k]} is not on card {a['card']}")
    conf = conf or machine_conf(board)
    if conf is None:
        return
    path, text = conf
    have = dict(re.findall(r'^(PHONE_AUDIO_\w+)\s*\??\??=\s*"([^"]*)"', re.sub(r"\\\n", " ", text), re.M))
    want = {AUDIO[k]: v for k, v in a.items() if k in AUDIO}
    key = {var: k for k, var in AUDIO.items()}
    where = shown(path)
    if have and not a:
        raise Bad(f"{ident}: board {b} has no [audio], {where} sets {', '.join(sorted(have))}: "
                  "the board file is the source, give it those values")
    for var in sorted(set(have) | set(want)):
        if var not in key:
            raise Bad(f"{ident}: {where}: {var} is none of the board's [audio] values ({', '.join(AUDIO.values())})")
        if have.get(var) != want.get(var):
            raise Bad(f"{ident}: board {b} [audio] {key[var]} is {want.get(var)!r}, {where} has {var} = {have.get(var)!r}: "
                      "the board file is the source, make the machine's the same")


def never(name):
    """Whether a partition's name (with or without its slot suffix) is one
    no flash writes."""
    n = name.lower()
    return n in NEVER or (n[-2:] in ("_a", "_b") and n[:-2] in NEVER)


def avb_checker(board):
    """Who checks the board's vbmeta: one of AVB_CHECKERS."""
    return board.get("boot", {}).get("avb", "initramfs")


def part_action(role, layout, keeper, avb="initramfs"):
    """What a flash in the layout does to a partition of the role: write
    (and the image), erase, keep or efs; avb is who checks the vbmeta."""
    if role in ("vbmeta", "vbmeta_system"):
        return ("write", role) if layout == "ab" and avb == "bootloader" else ("keep", "")
    if role == "boot":
        return "write", "boot" if layout == "userdata" else "abboot"
    if role == "dtbo":
        return "erase", ""
    if role == "root":
        return ("write", "slot") if layout == "ab" else ("keep", "")
    if role == "data":
        # The initramfs makes the data file system on a blank partition
        # (the emulator's disk image brings it). Where the bootloader keeps
        # the slot a flash writes one slot and leaves the other as it is,
        # whose system needs the data partition as it is too: on the 6T
        # OxygenOS's /data, or the userdata layout's root file system
        # (39-oneplus-6t.md §8.2).
        if layout == "userdata":
            return "write", "rootfs"
        return ("keep", "") if keeper in BOOTLOADER_KEEPERS else ("write", "data")
    if role == "state":
        if layout == "userdata":
            return "keep", ""
        return ("erase", "") if keeper in BOOTLOADER_KEEPERS else ("write", "state")
    if role == "super":
        return ("write", "super") if layout == "ab" else ("keep", "")
    if role == "efs":
        return "efs", ""
    return "keep", ""


def layouts(p):
    """The layouts a board's partitions allow."""
    roles = {q["role"]: q for q in p["part"]}
    out = []
    if "boot" in roles and "data" in roles and p["slots"] == "abl":
        out.append("userdata")
    if roles.get("root", {}).get("ab") and "data" in roles:
        out.append("ab")
    return out


def check_partitions(ident, board):
    """The board's [partitions]: the slot keeper, the default layout and
    one entry per partition, each a name and a role."""
    if "partitions" not in board:
        return
    b, p = board["id"], board["partitions"]
    where = f"{ident}: board {b} [partitions]"
    if not isinstance(p, dict):
        raise Bad(f"{where}: is a table")
    for k in p:
        if k not in ("layout", "slots", "part"):
            raise Bad(f"{where}: unknown {k!r}")
    if p.get("slots") not in SLOT_KEEPERS:
        raise Bad(f"{where}: slots {p.get('slots')!r} is not one of {', '.join(SLOT_KEEPERS)}")
    parts = p.get("part")
    if not isinstance(parts, list) or not parts or not all(isinstance(q, dict) for q in parts):
        raise Bad(f"{where}: part is a list of {{ name, role }} tables")
    seen, roles = set(), {}
    for q in parts:
        for k in q:
            if k not in PART_KEYS:
                raise Bad(f"{where}: unknown {k!r} in {q}")
        name, role, ab = q.get("name"), q.get("role"), q.get("ab", False)
        if not isinstance(name, str) or not PART_NAME.fullmatch(name):
            raise Bad(f"{where}: {name!r} is not a partition name")
        if role not in PART_ROLES:
            raise Bad(f"{where}: {name}: role {role!r} is not one of {', '.join(PART_ROLES)}")
        if not isinstance(ab, bool):
            raise Bad(f"{where}: {name}: ab is true or false")
        if ab and name[-2:] in ("_a", "_b"):
            raise Bad(f"{where}: {name}: an A/B pair is named without its slot suffix")
        if "size" in q and (not isinstance(q["size"], int) or isinstance(q["size"], bool) or q["size"] <= 0 or q["size"] % 4096):
            raise Bad(f"{where}: {name}: size is the partition's bytes, a multiple of 4096")
        for full in ([name + "_a", name + "_b"] if ab else [name]):
            if full in seen:
                raise Bad(f"{where}: {full} twice")
            seen.add(full)
        if role in PART_SINGLE and role in roles:
            raise Bad(f"{where}: {name} and {roles[role]['name']} are both the {role}")
        roles.setdefault(role, q)
        if role == "efs" and not never(name):
            raise Bad(f"{where}: {name}: a phone's own partition (efs) is one no flash writes: add it to NEVER "
                      "(tools/sku.py, yocto/fajita-flash.sh)")
        for layout in LAYOUTS:
            if never(name) and part_action(role, layout, p["slots"], avb_checker(board))[0] in ("write", "erase"):
                raise Bad(f"{where}: {name} holds what no flash may write (a phone's own data, the bootloader's or "
                          f"the firmware's): it cannot be the {role}")
    if "root" in roles and not roles["root"].get("ab"):
        raise Bad(f"{where}: the root is an A/B pair (ab = true)")
    if p["slots"] == "abl" and not roles.get("boot", {}).get("ab"):
        raise Bad(f"{where}: slots = \"abl\" keeps the slot in boot_a and boot_b: no boot pair (ab = true)")
    if p["slots"] == "bootctl":
        check_bootctl(where, roles)
    if p["slots"] == "state" and "state" not in roles:
        raise Bad(f"{where}: slots = \"state\" keeps the slot in the state partition: none")
    if "vbmeta_system" in roles and "vbmeta" not in roles:
        raise Bad(f"{where}: {roles['vbmeta_system']['name']}: the vbmeta_system is chained from the vbmeta: none")
    if avb_checker(board) == "bootloader":
        if not roles.get("vbmeta", {}).get("ab"):
            raise Bad(f"{where}: [boot] avb = \"bootloader\" checks the vbmeta of the slot it boots: no vbmeta pair (ab = true)")
        if "vbmeta_system" in roles and not roles["vbmeta_system"].get("ab"):
            raise Bad(f"{where}: {roles['vbmeta_system']['name']}: [boot] avb = \"bootloader\" checks the vbmeta_system "
                      "of the slot it boots: an A/B pair (ab = true)")
    check_super(where, parts)
    have = layouts(p)
    if p.get("layout") not in have:
        raise Bad(f"{where}: layout {p.get('layout')!r} is not one this board's partitions allow ({', '.join(have) or 'none'})")


def check_bootctl(where, roles):
    """slots = "bootctl": the bootloader starts boot_a or boot_b by AOSP's
    bootloader_control in the one partition named misc, which holds AOSP's
    structures and Kario's record after them (MISC_MIN)."""
    if not roles.get("boot", {}).get("ab"):
        raise Bad(f"{where}: slots = \"bootctl\": the bootloader starts boot_a or boot_b: no boot pair (ab = true)")
    misc = roles.get("misc")
    if not misc:
        raise Bad(f"{where}: slots = \"bootctl\" keeps the slot in AOSP's bootloader_control in misc: no misc partition")
    if misc["name"] != MISC or misc.get("ab"):
        raise Bad(f"{where}: {misc['name']}{'_a, _b' if misc.get('ab') else ''}: slots = \"bootctl\": the bootloader and "
                  f"AOSP's boot control find bootloader_control in the one partition named {MISC}")
    if misc.get("size", 0) < MISC_MIN:
        raise Bad(f"{where}: {MISC}: slots = \"bootctl\": its size, at least {MISC_MIN} bytes (size = <bytes>): AOSP's "
                  f"bootloader_message and bootloader_control to {MISC_AOSP_END}, Kario's record after them "
                  f"({MISC_RECORD[1]} bytes at {MISC_RECORD[0]}), in the bootloader's space AOSP leaves to {MISC_MIN}")


def check_boot(ident, board):
    """The board's [boot]: who checks Kario's vbmeta (avb). The bootloader
    checks it on a board with a partition table only."""
    b = board.get("boot", {})
    where = f"{ident}: board {board['id']} [boot]"
    if not isinstance(b, dict):
        raise Bad(f"{where}: is a table")
    for k in b:
        if k != "avb":
            raise Bad(f"{where}: unknown {k!r}")
    if b.get("avb", "initramfs") not in AVB_CHECKERS:
        raise Bad(f"{where}: avb {b['avb']!r} is not one of {', '.join(AVB_CHECKERS)}")
    if b.get("avb") == "bootloader" and "partitions" not in board:
        raise Bad(f"{where}: avb = \"bootloader\" checks the vbmeta of each slot: no [partitions]")


def check_super(where, parts):
    """Dynamic partitions: one super partition of a known size holds the
    root pair (super = true), each slot a logical partition of a size in
    whole MiB, both with the metadata; nothing else is logical. One super
    for both slots, as phones launched with Android 10 and later have it;
    a super per slot (Android's retrofit) is refused."""
    sup = [q for q in parts if q["role"] == "super"]
    logical = [q for q in parts if q.get("super", False) is not False]
    for q in logical:
        if q["super"] is not True:
            raise Bad(f"{where}: {q['name']}: super is true or false")
        if q["role"] != "root":
            raise Bad(f"{where}: {q['name']}: only the root pair is a logical partition in super (super = true)")
    if not sup:
        if logical:
            raise Bad(f"{where}: {logical[0]['name']}: super = true, and no partition is the super")
        return
    s = sup[0]
    if s.get("ab"):
        raise Bad(f"{where}: {s['name']}: one super partition for both slots (ab = false); a super per slot is not supported")
    if "size" not in s:
        raise Bad(f"{where}: {s['name']}: the super partition's size, which its metadata names (size = <bytes>)")
    if not logical:
        raise Bad(f"{where}: {s['name']} is the super partition, and the root pair is not in it (super = true)")
    root = logical[0]
    if root["name"] == "root":
        raise Bad(f"{where}: a root pair in super is not named root: root_a and root_b are its dm-verity devices")
    if root.get("size", 0) % SUPER_ALIGN or not root.get("size"):
        raise Bad(f"{where}: {root['name']}: a logical partition's size, each slot's, is a multiple of 1 MiB (size = <bytes>)")
    if SUPER_FIRST + 2 * root["size"] > s["size"]:
        raise Bad(f"{where}: {root['name']}_a and {root['name']}_b ({root['size']} bytes each) and the metadata "
                  f"({SUPER_FIRST}) need {SUPER_FIRST + 2 * root['size']} bytes, {s['name']} has {s['size']}")


def super_parts(board):
    """The board's super partition and its root pair's entry, or (None,
    None) where the root is not in a super partition."""
    parts = board.get("partitions", {}).get("part", [])
    sup = next((q for q in parts if q["role"] == "super"), None)
    root = next((q for q in parts if q["role"] == "root" and q.get("super")), None)
    return (sup, root) if sup and root else (None, None)


def super_group_size(sup):
    """The most a slot's group in the super partition sup may hold
    (43-phone-partitions.md §8.8.3): half of what the metadata leaves, in
    whole MiB, so a slot grows into its own half and never the other's."""
    return (sup["size"] - SUPER_FIRST) // 2 // SUPER_ALIGN * SUPER_ALIGN


def plan(board, layout=None):
    """The board's partitions in its order, slot suffixes added: (name,
    role, action, image) each, for the layout (the board's default when
    None). A logical partition (in super) is never written by its own
    name: its action is logical."""
    p = board.get("partitions")
    if not p:
        raise Bad(f"board {board['id']} has no [partitions]")
    layout = layout or p["layout"]
    if layout not in layouts(p):
        raise Bad(f"board {board['id']}: layout {layout!r} is not one its partitions allow ({', '.join(layouts(p))})")
    out = []
    for q in p["part"]:
        action, image = ("logical", "") if q.get("super") else part_action(q["role"], layout, p["slots"], avb_checker(board))
        for name in ([q["name"] + "_a", q["name"] + "_b"] if q.get("ab") else [q["name"]]):
            out.append((name, q["role"], action, image or "-"))
    return out


def part_names(board, role):
    """The partitions of a role, slot suffixes added."""
    return [n for n, r, _, _ in plan(board, board["partitions"]["layout"]) if r == role]


def partitions_conf(board):
    """What phone-initramfs reads of the board's partitions
    (/etc/phone/partitions.conf): who keeps the slot, the names of the root
    pair, the data and the state partition, where the bootloader checks the
    vbmeta, its pairs' names (the chain the initramfs checks again), and
    the keys that start rescue mode (rescue_keys=, phone-rescue's names;
    empty for none). Empty without [partitions]: the initramfs then takes
    the emulator's disk's names and keys."""
    p = board.get("partitions")
    if not p:
        return ""
    roles = {q["role"]: q["name"] for q in p["part"]}
    sup, _ = super_parts(board)
    avb = ""
    if avb_checker(board) == "bootloader":
        avb = "avb=bootloader\n" + "".join(f"{role}={roles[role]}\n" for role in ("vbmeta", "vbmeta_system") if role in roles)
    return (f"# The board {board['id']}'s partitions by role (tools/sku.py, sku/boards/{board['id']}.toml).\n"
            f"slots={p['slots']}\nroot={roles.get('root', '')}\ndata={roles.get('data', '')}\nstate={roles.get('state', '')}\n"
            + (f"super={sup['name']}\n" if sup else "") + avb + f"rescue_keys={' '.join(rescue_names(board))}\n")


def check_partition_files(ident, board):
    """A board whose slots phone-initramfs keeps is the emulator's A/B disk:
    its partitions are the disk's (phone-ab.wks.in) and RAUC's slots
    (system.conf). One with a super partition is the super disk's of
    yocto/qemu-super.py, which takes its partitions from the board."""
    p = board.get("partitions")
    if not p or p["slots"] != "state" or super_parts(board)[0]:
        return
    with open(WKS) as f:
        wks = set(re.findall(r"--part-name (\S+)", f.read()))
    with open(os.path.join(RAUC_DIR, "system.conf")) as f:
        rauc = re.findall(r"^device=/dev/disk/by-partlabel/(\S+)$", f.read(), re.M)
    names = [n for n, *_ in plan(board, "ab")]
    if set(names) != wks:
        raise Bad(f"{ident}: board {board['id']} [partitions] has {', '.join(sorted(names))}, "
                  f"{os.path.relpath(WKS, FW)} {', '.join(sorted(wks))}")
    if rauc != part_names(board, "root"):
        raise Bad(f"{ident}: RAUC's slots are {', '.join(rauc)}, the board's root pair {', '.join(part_names(board, 'root'))}")


def partition_xml(path):
    """A Qualcomm partition.xml, the input of the vendor's ptool.py: under
    <configuration>, one <physical_partition> per LUN in LUN order, each
    <partition> a label and its size_in_kb. {label: [(lun, bytes), ...]},
    bytes None where the file gives no size (0 or none: the flash tool
    sizes it, as it grows the last partition of a LUN)."""
    try:
        root = ET.parse(path).getroot()
    except (OSError, ET.ParseError) as e:
        raise Bad(f"{shown(path)}: {e}")
    if root.tag != "configuration":
        raise Bad(f"{shown(path)}: <{root.tag}>, a partition.xml is a <configuration>")
    out = {}
    for lun, phys in enumerate(root.iter("physical_partition")):
        for q in phys.iter("partition"):
            label, kb = q.get("label", ""), q.get("size_in_kb", "0").strip() or "0"
            if not label:
                raise Bad(f"{shown(path)}: LUN {lun}: a partition without a label")
            if not re.fullmatch(r"\d+(\.0*)?", kb):
                raise Bad(f"{shown(path)}: LUN {lun}: {label}: size_in_kb {kb!r} is not a whole number of KiB")
            size = int(float(kb)) * 1024
            out.setdefault(label, []).append((lun, size or None))
    if not out:
        raise Bad(f"{shown(path)}: no partition in a <physical_partition>")
    return out


# The roles of the partitions Kario lays out itself on a board whose
# table it makes (43-phone-partitions.md §8.5): the vendor's table plus
# these rows, all on the LUN of the data partition. The rest of a board's
# [partitions] names the vendor's rows Kario reads or keeps.
KARIO_ROLES = ("boot", "dtbo", "root", "data", "state", "super", "vbmeta", "vbmeta_system")


def check_partition_xml(ident, board, path):
    """The board's [partitions] against the vendor's partition.xml for the
    board (43-phone-partitions.md §8.5): every partition there with the
    board's size where it gives one, both halves of each A/B pair; none on
    the NEVER list added or resized by the board; Kario's own on the LUN
    of the data partition; a logical partition (in super) not in the GPT.
    Returns how many of the table's partitions the board names."""
    p = board.get("partitions")
    where = f"{ident}: board {board['id']} against {shown(path)}"
    if not p:
        raise Bad(f"{where}: the board has no [partitions]")
    table = partition_xml(path)
    bad, named, kario = [], set(), []
    sup = next((q["name"] for q in p["part"] if q["role"] == "super"), "super")
    for q in p["part"]:
        names = [q["name"] + "_a", q["name"] + "_b"] if q.get("ab") else [q["name"]]
        if q.get("super"):
            bad += [f"{n} is a logical partition in {sup}, not one of the GPT" for n in names if n in table]
            continue
        sizes = []
        for n in names:
            rows = table.get(n, [])
            if not rows:
                if never(n):
                    bad.append(f"{n}: on the NEVER list and not in the vendor's table: the board cannot add it")
                elif q.get("ab") and any(m in table for m in names):
                    bad.append(f"{n}: not in the table, its other half is: an A/B pair has both")
                else:
                    bad.append(f"{n}: not in the table")
                continue
            if len(rows) > 1:
                bad.append(f"{n}: {len(rows)} times in the table (LUNs {', '.join(str(lun) for lun, _ in rows)})")
                continue
            lun, size = rows[0]
            named.add(n)
            sizes.append(size)
            if q["role"] in KARIO_ROLES:
                kario.append((n, q["role"], lun))
            if "size" in q and size != q["size"]:
                given = f"{size} bytes" if size else "no size"
                if never(n):
                    bad.append(f"{n}: on the NEVER list: the board gives {q['size']} bytes, the vendor's table {given}: "
                               "the board cannot resize it")
                else:
                    bad.append(f"{n}: the board gives {q['size']} bytes, the table {given}")
        if "size" not in q and len(sizes) == 2 and sizes[0] != sizes[1]:
            bad.append(f"{names[0]} and {names[1]} are not the same size ({sizes[0]} and {sizes[1]} bytes)")
    data = next(((n, lun) for n, role, lun in kario if role == "data"), None)
    if data:
        bad += [f"{n}: on LUN {lun}, Kario's partitions are on LUN {data[1]} with {data[0]}"
                for n, role, lun in kario if lun != data[1]]
    if bad:
        raise Bad(f"{where}:\n  " + "\n  ".join(bad))
    return len(named)


def check_matrix(ident, keypad):
    table, seen, used = keys(), {}, set()
    for pos, key in keypad.get("matrix", {}).items():
        row, col = (int(x) for x in pos.split(","))
        if not (0 <= row < keypad["rows"] and 0 <= col < keypad["cols"]):
            raise Bad(f"{ident}: {keypad['id']} {pos} is outside its {keypad['rows']}x{keypad['cols']} matrix")
        if key not in table:
            raise Bad(f"{ident}: {keypad['id']} {pos}: no key {key!r} in keys.toml")
        if key in seen:
            raise Bad(f"{ident}: {keypad['id']}: {key} at {seen[key]} and {pos}")
        seen[key] = pos
        used.add(key)
    missing = (NEEDED | FORM_KEYS.get(keypad["form"], set())) - used
    if missing:
        raise Bad(f"{ident}: {keypad['id']} lacks {', '.join(sorted(missing))}")
    layer = keypad.get("fn", {})
    if layer and "fn" not in used:
        raise Bad(f"{ident}: {keypad['id']} has an Fn layer but no fn key")
    for key, ch in layer.items():
        if key not in used or key not in FN_KEYS:
            raise Bad(f"{ident}: {keypad['id']} Fn layer: {key!r} is not a character key of its matrix")
        if not isinstance(ch, str) or len(ch) != 1 or not ch.isprintable():
            raise Bad(f"{ident}: {keypad['id']} Fn layer: {key} types {ch!r}, not one character")
    check_ctrl(ident, keypad, used)


def check_ctrl(ident, keypad, used):
    """A keypad's ctrl: what stands in for a Ctrl key it lacks, a modifier
    then a key (fn+sym: Fn, then Sym, as on the E71), both on the matrix."""
    ctrl = keypad.get("ctrl")
    if ctrl is None:
        return
    first, _, second = ctrl.partition("+") if isinstance(ctrl, str) else ("", "", "")
    if first not in CTRL_MODIFIERS or not second or second in CTRL_MODIFIERS:
        raise Bad(f"{ident}: {keypad['id']} ctrl {ctrl!r} is not <{'|'.join(sorted(CTRL_MODIFIERS))}>+<key>")
    for key in (first, second):
        if key not in used:
            raise Bad(f"{ident}: {keypad['id']} ctrl {ctrl!r}: no {key} key on its matrix")
    if "ctrl" in used:
        raise Bad(f"{ident}: {keypad['id']} has a ctrl key and a ctrl {ctrl!r} for it")


# The modifiers phone-paint lets stand first in a keypad's ctrl.
CTRL_MODIFIERS = {"fn"}


# The character keys an Fn layer may give a second character, by the
# character the renderer reads from them.
FN_KEYS = {**{c: c for c in "abcdefghijklmnopqrstuvwxyz"}, "comma": ",", "dot": "."}


def sku_json(r):
    sku, board, display = r["sku"], r["board"], r["display"]
    out = {
        "id": sku["id"], "board": board["id"], "device": r["device"],
        "display": display["id"], "keypad": r["keypad"]["id"], "memory_mb": r["memory"],
        "web_gpu": r["web_gpu"],
        "modem": board.get("modem", "sim"), "region": sku.get("region", ""), "product": r["product"]["id"],
    }
    if r["paint_gpu"] != "off":
        out["paint_gpu"] = r["paint_gpu"]
    if r["gpu_render"]:
        out["gpu_render"] = r["gpu_render"]
    if is_phone(board):
        # The panel as drawn (shell.SKU's width, height, scale): the Shell
        # lays pages out for it and tells the renderer.
        out["width"], out["height"] = phone_screen(sku["id"], display, r["rotate"])
        out["scale"] = display["scale"]
        if "keymap" in board:
            out["keymap"] = {code: board["keymap"][code] for code in sorted(board["keymap"], key=int)}
    if r["rotate"]:
        out["rotate"] = r["rotate"]
    # The renderer reads a touchscreen only where the display has one.
    if display.get("touchscreen"):
        out["touch"] = True
    if sound_switch(board):
        out["sound_switch"] = sound_switch(board)
    if board.get("input", {}).get("lid"):
        out["lid"] = board["input"]["lid"]
    if "outer" in r:
        o = r["outer"]
        out["outer"] = {"display": o["id"], "width": o["width"], "height": o["height"], "kind": o.get("kind", "lcd"),
                        "color": o.get("color", "rgb"), "drm_driver": o["drm_driver"]}
        if "width_mm" in o:
            out["outer"]["width_mm"], out["outer"]["height_mm"] = o["width_mm"], o["height_mm"]
    if r["keypad"].get("fn"):
        out["fn"] = {FN_KEYS[k]: ch for k, ch in sorted(r["keypad"]["fn"].items())}
    if r["keypad"].get("ctrl"):
        out["ctrl"] = r["keypad"]["ctrl"]
    leds = board.get("leds", {})
    if "notify" in leds:
        out["leds"] = {"notify": {"name": leds["notify"], **({"color": leds["notify_color"]} if leds.get("notify_color") else {})}}
    for k in ("backlight", "keyboard_backlight", "light_sensor"):
        if k in board:
            out[k] = board[k]
    if board.get("sensors", "iio") != "iio":
        out["sensors"] = board["sensors"]
    # A proximity sensor the board names as a part: the Shell reads it in a
    # call to tell the ear from a hand (shell/callprox.go).
    if any("proximity" in part_kinds(p) for p in board.get("part", [])):
        out["proximity"] = True
    if "proximity_near" in board:
        out["proximity_near"] = board["proximity_near"]
    if board.get("fingerprint", "none") != "none":
        out["fingerprint"] = board["fingerprint"]
    if fingerprint_at(r["keypad"]):
        out["fingerprint_at"] = fingerprint_at(r["keypad"])
    # Virtual boards (the emulator) cannot be woken from suspend: neither
    # their keys nor their RTC wake them, so they never suspend.
    if board.get("suspend", not board.get("virtual")):
        out["suspend"] = True
    if board.get("power_key"):
        out["power_key"] = True
    if board.get("nfc"):
        out["nfc"] = board["nfc"]
    if board.get("gnss"):
        out["gnss"] = board["gnss"]
    if board.get("audio"):
        out["audio"] = {k: board["audio"][k] for k in AUDIO if k in board["audio"]}
    if "rtc" in board:
        out["rtc"] = rtc(board)
    if usb(board)["host"]:
        out["usb"] = {k: v for k, v in usb(board).items() if k in USB and v != ""}
    if "battery" in sku:
        out["battery"] = {k: sku["battery"][k] for k in sorted(sku["battery"])}
    out["factory"] = factory_json(r)
    return out


def sim(r):
    """What the developer machine's Shell simulates of a SKU (kario run
    -sku): the form factor, the keypad and its Fn layer, the memory tier,
    the region. No id: an SKU id is what tells the Shell it runs on a phone
    (it would power the machine off), and no LEDs, backlight, modem, NFC,
    fingerprint or location backends, which name the board's hardware."""
    sku = r["sku"]
    dw, dh, form = DEVICES[r["device"]]
    shell = {"board": r["board"]["id"], "device": r["device"], "display": r["display"]["id"],
             "keypad": r["keypad"]["id"], "memory_mb": r["memory"], "region": sku.get("region", ""),
             "product": r["product"]["id"]}
    if r["keypad"].get("fn"):
        shell["fn"] = {FN_KEYS[k]: ch for k, ch in sorted(r["keypad"]["fn"].items())}
    if r["keypad"].get("ctrl"):
        shell["ctrl"] = r["keypad"]["ctrl"]
    if fingerprint_at(r["keypad"]):
        shell["fingerprint_at"] = fingerprint_at(r["keypad"])
    return {"id": sku["id"], "form": form, "width": dw, "height": dh, "emulator": bool(r["board"].get("virtual")),
            "shell": shell}


def sims_json():
    """The products' SKUs and the emulator's, of this tree only (git
    tracks the table; KARIO_SKU_PATH's are private); whole phones are test
    devices, not something an app is written for."""
    rs = [resolve(s) for s in names("skus", own=True)]
    return json.dumps([sim(r) for r in rs if not is_phone(r["board"])], indent=2) + "\n"


def keymap(keypad):
    """linux,keymap cells: MATRIX_KEY(row, col, code) = row << 24 | col << 16 | code."""
    table = keys()
    cells = []
    for pos, key in sorted(keypad["matrix"].items(), key=lambda kv: tuple(int(x) for x in kv[0].split(","))):
        row, col = (int(x) for x in pos.split(","))
        cells.append(f"0x{row << 24 | col << 16 | table[key][1]:08x}")
    return cells


def sharp_memory(w):
    """A Sharp memory LCD's own properties and nodes: VCOM (the inversion
    its liquid crystal needs, at the rate of the panel's vcom_hz) from a
    PWM, which runs while the SoC sleeps; the driver's software VCOM would
    wake it."""
    ctl = w["outer_vcom"].split()[0]
    return ['sharp,vcom-mode = "pwm";', f"pwms = <&{w['outer_vcom']}>;"], f'\n&{ctl} {{\n\tstatus = "okay";\n}};\n'


# The SPI panels the overlay wires, by kernel option: the [wiring] they
# need besides outer_spi, and their properties (sharp_memory).
SPI_PANELS = {"CONFIG_TINYDRM_SHARP_MEMORY": (("outer_vcom",), sharp_memory)}


def outer_overlay(r):
    """The outer display's node on its SPI bus, "" without one."""
    if "outer" not in r:
        return ""
    o, w = r["outer"], r["board"]["wiring"]
    props, nodes = SPI_PANELS[o["kconfig"]][1](w)
    compat = ", ".join(f'"{c}"' for c in o["compatible"])
    props = [f"compatible = {compat};", "reg = <0>;", f"spi-max-frequency = <{o['spi_max_hz']}>;"] + \
        (["spi-cs-high;"] if o.get("spi_cs_high") else []) + \
        ([f"enable-gpios = <&{w['outer_enable']}>;"] if "outer_enable" in w else []) + props
    body = "".join(f"\t\t{p}\n" for p in props)
    return f"""
&{w['outer_spi']} {{
\tstatus = "okay";
\t#address-cells = <1>;
\t#size-cells = <0>;

\tsku_outer: display@0 {{
{body}\t}};
}};
{nodes}"""


def lid_overlay(r):
    """The lid's Hall switch as gpio-keys (lid_gpio, active while the lid
    is shut): an SW_LID switch that wakes the phone, its input device named
    [input] lid; "" without one."""
    w = r["board"]["wiring"]
    if "lid_gpio" not in w:
        return ""
    return f"""
&{{/}} {{
\tsku_lid: lid {{
\t\tcompatible = "gpio-keys";
\t\tlabel = "{r['board']['input']['lid']}";

\t\tevent-lid {{
\t\t\tlabel = "Lid";
\t\t\tgpios = <&{w['lid_gpio']}>;
\t\t\tlinux,input-type = <5>;\t/* EV_SW */
\t\t\tlinux,code = <0>;\t\t/* SW_LID */
\t\t\tdebounce-interval = <15>;
\t\t\twakeup-source;
\t\t}};
\t}};
}};
"""


def overlay(r):
    """The displays and the keypad as a device tree overlay on the board's tree."""
    board, display, keypad, w = r["board"], r["display"], r["keypad"], r["board"]["wiring"]
    compat = ", ".join(f'"{c}"' for c in display["compatible"])
    cells = keymap(keypad)
    rows = "\n".join("\t\t\t\t" + " ".join(cells[i:i + 4]) for i in range(0, len(cells), 4))
    chip = CHIPS[keypad["chip"]][0]
    outer = f", {r['outer']['name']}" if "outer" in r else ""
    return f"""// SKU {r['sku']['id']}: {display['name']}{outer} and {keypad['name']} on {board['name']}.
// Generated by tools/sku.py from fw/sku/; do not edit.
/dts-v1/;
/plugin/;

&{w['panel_dsi']} {{
\tvdda-supply = <&{w['dsi_vdda']}>;
\tstatus = "okay";
\t#address-cells = <1>;
\t#size-cells = <0>;

\tpanel@0 {{
\t\tcompatible = {compat};
\t\treg = <0>;
\t\treset-gpios = <&{w['panel_reset']}>;
\t\tVCC-supply = <&{w['panel_vcc']}>;
\t\tIOVCC-supply = <&{w['panel_iovcc']}>;
{f'\t\trotation = <{r["rotate"]}>;\n' if r["rotate"] else ''}
\t\tport {{
\t\t\tsku_panel_in: endpoint {{
\t\t\t\tremote-endpoint = <&{dsi_out(w)}>;
\t\t\t}};
\t\t}};
\t}};
}};

&{dsi_out(w)} {{
\tdata-lanes = <{' '.join(str(i) for i in range(display.get('lanes', 4)))}>;
\tremote-endpoint = <&sku_panel_in>;
}};

&{w['panel_dsi']}_phy {{
\tstatus = "okay";
}};

&mdss {{
\tstatus = "okay";
}};

&{w['keypad_bus']} {{
\tstatus = "okay";
\t#address-cells = <1>;
\t#size-cells = <0>;

\tkeypad@{keypad['address']:x} {{
\t\tcompatible = "{chip}";
\t\treg = <0x{keypad['address']:x}>;
\t\tinterrupts-extended = <&{w['keypad_irq']}>;
\t\tkeypad,num-rows = <{keypad['rows']}>;
\t\tkeypad,num-columns = <{keypad['cols']}>;
\t\tlinux,keymap = <
{rows}
\t\t\t>;
\t\twakeup-source;
\t}};
}};
{outer_overlay(r)}{lid_overlay(r)}"""


def no_machine(r):
    if is_phone(r["board"]) and "machine" not in r["board"]:
        raise Bad(f"{r['sku']['id']}: board {r['board']['id']} is a whole phone without a Yocto machine yet: "
                  "tools/phone-chroot/kario-phone.sh runs the image's root file system on it (24-sku-framework.md §6.2)")


def kas(r):
    no_machine(r)
    sku, board, display = r["sku"], r["board"], r["display"]
    lines = [f'PHONE_SKU = "{sku["id"]}"']
    if board.get("virtual"):
        touch = f" -device {display['touchscreen']}" if display.get("touchscreen") else ""
        # The outer display as a second virtio-gpu device of its own size,
        # a DRM device of its own as on the phone.
        outer = f" -device virtio-gpu-pci,xres={r['outer']['width']},yres={r['outer']['height']}" if "outer" in r else ""
        lines.append(f'QB_GRAPHICS:forcevariable = "-device virtio-gpu-pci,xres={display["width"]},yres={display["height"]}{touch}{outer}"')
        lines.append(f'QB_MEM:forcevariable = "-m {r["memory"]}"')
    elif not is_phone(board):
        lines.append(f'PHONE_SKU_DTB = "{board["dtb"]}"')
    if board.get("ims"):
        lines.append(f'PHONE_IMS = "{board["ims"]}"')
    if board.get("cpu"):
        lines += [f'PHONE_CPU_FEATURES = "{" ".join(board["cpu"]["features"])}"', 'IMAGE_CLASSES += "phone-cpucheck"']
    if board.get("gpu"):
        # What lets phone-sku's PHONE_PAINT_GPU_DEFAULT (yocto/kas/paint-gpu.yml)
        # put phone-paint on the GPU, as check_gpu lets paint_gpu; the GPU's
        # kernel driver, which phone-gpu.bbclass checks Mesa has a driver for.
        lines.append('PHONE_SKU_GPU = "1"')
        if board.get("gpu_render") or board.get("gpu_driver"):
            lines.append(f'PHONE_SKU_GPU_DRIVER = "{board.get("gpu_render") or board["gpu_driver"]}"')
    if nfc_netlink(board):
        # phone-sku fetches and installs nfcd-netlink.conf by it: gen
        # writes that file for these boards only.
        lines.append('PHONE_SKU_NFC_NETLINK = "1"')
    if board.get("partitions"):
        # RAUC's slots and its boot loader backend (rauc-conf.bbappend), the
        # update bundle's slots (phone-bundle.bb).
        lines.append(f'PHONE_SLOT_KEEPER = "{board["partitions"]["slots"]}"')
        lines.append(f'PHONE_ROOT_SLOTS = "{" ".join(part_names(board, "root"))}"')
        lines.append(f'PHONE_BOOT_SLOTS = "{" ".join(part_names(board, "boot"))}"')
        sup, root = super_parts(board)
        if sup:
            # The super image (phone-super.bbclass) and RAUC's root slots
            # through their dm-linear devices (rauc-conf.bbappend); the
            # most a slot's group may grow to (super_group_size).
            lines += [f'PHONE_SUPER = "{sup["name"]}"', f'PHONE_SUPER_SIZE = "{sup["size"]}"',
                      f'PHONE_SUPER_SLOT_SIZE = "{root["size"]}"', f'PHONE_SUPER_GROUP_SIZE = "{super_group_size(sup)}"',
                      'IMAGE_CLASSES += "phone-super"', 'IMAGE_FSTYPES:append:pn-phone-image = " super.sparse"']
        system = [q["name"] for q in board["partitions"]["part"] if q["role"] == "vbmeta_system"]
        if system and avb_checker(board) == "bootloader":
            # vbmeta chained to it (phone-avb.bbclass), its public key in
            # the initramfs (phone-ota).
            lines.append(f'PHONE_AVB_SYSTEM = "{system[0]}"')
        if board["partitions"]["slots"] in ("abl", "bootctl"):
            # The vbmeta pairs the layout writes: RAUC's child slots of the
            # root slots (rauc-conf.bbappend), images of the bundles.
            rows = plan(board, board["partitions"]["layout"])
            for role, var in (("vbmeta", "PHONE_VBMETA_SLOTS"), ("vbmeta_system", "PHONE_VBMETA_SYSTEM_SLOTS")):
                names = [n for n, r, action, _ in rows if r == role and action == "write"]
                if names:
                    lines.append(f'{var} = "{" ".join(names)}"')
    conf = "\n".join("    " + l for l in lines)
    # By the repository's name: the internal workspace keeps a copy of this
    # file in its own repository, where a path would be its.
    includes = "\n  includes:\n    - repo: kario\n      file: yocto/kas/webview.yml" if r["web"] else ""
    return f"""# Generated by tools/sku.py for SKU {sku['id']}; do not edit.
header:
  version: 14{includes}

machine: {board['machine']}

local_conf_header:
  zzz-sku: |
{conf}
"""


def write(path, text):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w") as f:
        f.write(text)


def kas_machines():
    """{machine: kas file} of the machines this tree's kas files build."""
    out = {}
    for f in sorted(os.listdir(KAS_DIR)):
        if f.endswith(".yml"):
            with open(os.path.join(KAS_DIR, f)) as fh:
                if m := re.search(r"^machine:\s*(\S+)", fh.read(), re.M):
                    out.setdefault(m.group(1), os.path.join(KAS_DIR, f))
    return out


def given_machine(board, built=None):
    """machine_conf(board), refusing a board whose machine this tree's kas
    files (built: kas_machines()) build and no layer given has: its checks
    would not run."""
    conf = machine_conf(board)
    built = kas_machines() if built is None else built
    if conf is None and board.get("machine") in built and not board.get("virtual"):
        raise Bad(f"board {board['id']}: machine {board['machine']} ({shown(built[board['machine']])}) is in no layer "
                  f"given, so its checks would not run: give its BSP layers in {BSP_LAYERS} (the Makefile gives "
                  f"kario-bsp's: make bsp-fetch, or KARIO_BSP=<a checkout of kario-bsp>)")
    return conf


def checked_machines():
    """{machine: its file} of the boards' machines the checks against a
    machine file run on; refused as given_machine refuses."""
    built = kas_machines()
    out = {}
    for b in names("boards"):
        board = load("boards", b)
        if conf := given_machine(board, built):
            out[board["machine"]] = conf[0]
    return out


@functools.cache
def provided(dirs):
    """The runtime names the recipes of the layers (dirs, a tuple) RPROVIDE."""
    out = set()
    for layer in dirs:
        for root, _, files in os.walk(layer):
            for f in files:
                if f.endswith((".bb", ".bbappend")):
                    with open(os.path.join(root, f), encoding="utf-8") as fh:
                        for m in re.finditer(r'^RPROVIDES:[^=]*=\s*"([^"]*)"', fh.read(), re.M):
                            out.update(m.group(1).split())
    return out


def check_slot_program(ident, board):
    """A board whose bootloader keeps the slot (slots = "abl") and whose
    machine is in a layer given: a recipe there RPROVIDES ABSLOT, which
    phone-initramfs installs."""
    if board.get("partitions", {}).get("slots") != "abl" or machine_conf(board) is None:
        return
    given = tuple(layers())
    if ABSLOT not in provided(given):
        raise Bad(f"{ident}: board {board['id']}: the bootloader keeps the slot (slots = \"abl\"), and no recipe of "
                  f"{', '.join(shown(l) for l in given)} RPROVIDES {ABSLOT}, which phone-initramfs installs")


def generic_machines():
    """The Yocto machines whose images are not one phone's (the boards that
    are not whole phones), of those this build has (this layer's, QEMU's):
    their root file system runs on any of them. Another layer's machine
    may tune for a newer core."""
    boards = [load("boards", b) for b in names("boards")]
    phones = {b.get("machine") for b in boards if is_phone(b)}
    return sorted({b["machine"] for b in boards if "machine" in b and (b.get("virtual") or machine_conf(b, own=True))} - phones)


def phone_env(r):
    """What tools/phone-chroot reads of a whole phone's board, as shell
    assignments: the sound card's values are sku.json's audio; the board's
    own Yocto machine (none yet for some) and the generic ones, whose
    images the kit also takes."""
    board, audio = r["board"], sku_json(r).get("audio", {})
    env = {
        "KARIO_SKU": r["sku"]["id"], "KARIO_BOARD": board["id"], "KARIO_COMPATIBLE": board["compatible"],
        "KARIO_MACHINE": board.get("machine", ""), "KARIO_GENERIC_MACHINES": " ".join(generic_machines()),
        "KARIO_NURA": board.get("nura", ""), "KARIO_MEMORY_MB": str(r["memory"]),
        "KARIO_BUTTONS": "|".join(board.get("input", {}).get("buttons", [])),
        "KARIO_SOUND_SWITCH": sound_switch(board),
        "KARIO_UNVERIFIED": " ".join(board.get("unverified", [])),
        "KARIO_AUDIO_PCM": audio.get("pcm", ""), "KARIO_AUDIO_CARD": audio.get("card", ""),
        "KARIO_AUDIO_VERB": audio.get("verb", ""), "KARIO_AUDIO_DEVICE": audio.get("device", ""),
        "KARIO_AUDIO_QUIET": "|".join(board.get("audio", {}).get("quiet_controls", [])),
        "KARIO_AUDIO_QUIET_LEVEL": board.get("audio", {}).get("quiet_level", ""),
        "KARIO_PARTITIONS": " ".join(f"{n}:{role}" for n, role, action, _ in plan(board) if action != "logical")
                            if board.get("partitions") else "",
    }
    return "".join(f"{k}={shlex.quote(v)}\n" for k, v in env.items())


def merged(base, over):
    """over merged into base table by table, as the Shell merges its
    composition layers (RFC 7386, without null: TOML has none)."""
    out = dict(base)
    for k, v in over.items():
        out[k] = merged(out[k], v) if isinstance(v, dict) and isinstance(out.get(k), dict) else v
    return out


def profile_json(r):
    """The product's composition layer: its [profile], with the SKU's own
    [profile] over it (what one SKU's phones alone are set up with)."""
    p = merged(r["product"].get("profile", {}), r["sku"].get("profile", {}))
    return json.dumps(p, ensure_ascii=False, indent=2) + "\n"


def files(ident, out):
    """Only the SKU's own files, into out: what tools/phone-chroot puts into
    an image built for another SKU (the binaries are the same for all)."""
    r = resolve(ident)
    texts = {
        "sku.json": json.dumps(sku_json(r), ensure_ascii=False, indent=2) + "\n",
        "profile.json": profile_json(r),
    }
    if is_phone(r["board"]):
        texts["phone.env"] = phone_env(r)
    for name, text in texts.items():
        write(os.path.join(out, name), text)
    return sorted(texts)


def source_note(rev=None):
    """What the image is built from, its share/phone/source.txt: this tree's
    commit and changes, or the commit rev names (SRC=git)."""
    note = os.path.join(FW, "tools", "phone-chroot", "tree-note.sh")
    return subprocess.run(["sh", note, *([rev] if rev else [])], capture_output=True, text=True, check=True).stdout


def image_date(note, now=None):
    """The image's date, its share/phone/image-date.txt (hal/rtc), from its
    source_note: the commit's, when the image is a commit without changes
    (the same for every build of it), else now (a tree with changes, or no
    git tree). No clock on the phone is set before it."""
    t = now if now is not None else time.time()
    m = re.match(r"([0-9a-f]{40}), no changes\n", note)
    if m:
        out = subprocess.run(["git", "-C", FW, "log", "-1", "--format=%ct", m.group(1)], capture_output=True, text=True, check=True)
        t = int(out.stdout)
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(t)) + "\n"


def gen(ident, rev=None):
    r = resolve(ident)
    no_machine(r)
    given_machine(r["board"])
    out = os.path.join(OUT, ident)
    files = {
        "sku.json": json.dumps(sku_json(r), ensure_ascii=False, indent=2) + "\n",
        "profile.json": profile_json(r),
        "partitions.conf": partitions_conf(r["board"]),
        "watchdog.conf": watchdog_conf(r["board"]),
    }
    if not r["board"].get("virtual") and not is_phone(r["board"]):
        files["overlay.dts"] = overlay(r)
    if nfc_netlink(r["board"]):
        files["nfcd-netlink.conf"] = nfcd_netlink_conf(r["board"])
    shutil.rmtree(FILES, ignore_errors=True)
    shutil.rmtree(out, ignore_errors=True)
    for name, text in files.items():
        write(os.path.join(out, name), text)
        write(os.path.join(FILES, name), text)
    note = source_note(rev)
    write(os.path.join(FILES, "source.txt"), note)
    write(os.path.join(FILES, "image-date.txt"), image_date(note))
    write(os.path.join(out, "sku.yml"), kas(r))
    write(KAS, kas(r))
    print(f"SKU {ident}: {r['board']['name']}, {r['display']['name']}, {r['keypad']['name']}, "
          f"{r['device']}, {r['memory']} MB -> {os.path.relpath(out, FW)}")


def sha256(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for block in iter(lambda: f.read(1 << 20), b""):
            h.update(block)
    return h.hexdigest()


def package(ident, images):
    """The firmware package: the kernel, the device tree, the root file
    system and the SKU, with a manifest of their hashes (images: the
    build's deploy/images)."""
    r = resolve(ident)
    no_machine(r)
    board, machine = r["board"], r["board"]["machine"]
    if is_phone(board):
        raise Bad(f"{ident}: a whole phone has no firmware package: its build's boot and userdata images are "
                  f"flashed as they are ({board.get('flash', 'no flash script yet')})")
    deploy = os.path.join(images, machine)
    # The kernel carries phone-initramfs, which mounts the root file system.
    kernel = "Image" if board.get("virtual") else "Image.gz"
    want = {"rootfs.ext4": f"phone-image-{machine}.rootfs.ext4", kernel: f"{kernel}-initramfs-{machine}.bin"}
    if not board.get("virtual"):
        want["sku.dtb"] = f"phone-sku-{ident}.dtb"
    paths = {name: os.path.realpath(os.path.join(deploy, src)) for name, src in want.items()}
    for name, path in paths.items():
        if not os.path.exists(path):
            raise Bad(f"{ident}: {want[name]} is not in {deploy} (built for this SKU?)")
    out = os.path.join(OUT, ident, "firmware")
    shutil.rmtree(out, ignore_errors=True)
    os.makedirs(out)
    manifest = {"sku": sku_json(r), "board": board["id"], "machine": machine, "files": {}}
    for name, path in paths.items():
        dst = os.path.join(out, name)
        try:
            os.link(path, dst)
        except OSError:
            shutil.copy2(path, dst)
        manifest["files"][name] = {"sha256": sha256(dst), "size": os.path.getsize(dst)}
    shutil.copy2(os.path.join(OUT, ident, "sku.json"), os.path.join(out, "sku.json"))
    write(os.path.join(out, "manifest.json"), json.dumps(manifest, ensure_ascii=False, indent=2) + "\n")
    print(f"firmware for {ident}: {os.path.relpath(out, FW)} ({', '.join(manifest['files'])})")


def main(argv):
    try:
        if argv[:1] == ["list"]:
            for s in names("skus"):
                r = resolve(s)
                print(f"{s:24} {r['board']['name']} · {r['display']['name']} · {r['keypad']['name']} · {r['sku']['memory']}")
        elif argv[:1] == ["check"]:
            xmls = argv[1:]
            if len(xmls) % 3 or any(o != "--partition-xml" for o in xmls[::3]):
                print(__doc__.strip(), file=sys.stderr)
                return 2
            for s in names("skus"):
                r = resolve(s)
                if not r["board"].get("virtual") and not is_phone(r["board"]):
                    overlay(r)
            machines = checked_machines()
            src = kernel_src()
            print(f"{len(names('skus'))} SKUs check out" + (f" against the kernel tree {src}" if src else
                  "; no kernel tree (PHONE_KERNEL_SRC): device tree labels, part drivers and wake GPIOs not checked"))
            print("machine files checked (touchscreen, USB device, [audio], ims, slots): " +
                  (", ".join(f"{m} ({shown(p)})" for m, p in sorted(machines.items())) or "none"))
            for b, path in zip(xmls[1::3], xmls[2::3]):
                board = load("boards", b)
                check_boot(b, board)
                check_partitions(b, board)
                n = check_partition_xml(b, board, path)
                print(f"board {b}: {shown(path)} has its {n} partitions, Kario's on one LUN with the data partition")
        elif len(argv) == 2 and argv[0] == "gen":
            gen(argv[1])
        elif len(argv) == 4 and argv[0] == "gen" and argv[2] == "--rev":
            gen(argv[1], argv[3])
        elif len(argv) == 3 and argv[0] == "files":
            print(f"SKU {argv[1]}: {', '.join(files(argv[1], argv[2]))} -> {argv[2]}")
        elif len(argv) == 3 and argv[0] == "package":
            package(argv[1], argv[2])
        elif argv == ["sims"]:
            write(SIMS, sims_json())
            print(f"{len(names('skus', own=True))} SKUs -> {os.path.relpath(SIMS, FW)}")
        elif argv[:1] == ["partitions"] and len(argv) in (2, 3):
            board = load("boards", argv[1])
            check_boot(argv[1], board)
            check_partitions(argv[1], board)
            layout = argv[2] if len(argv) == 3 else board.get("partitions", {}).get("layout")
            rows = plan(board, layout)
            print(f"# {argv[1]}: layout {layout}, slots {board['partitions']['slots']}")
            for row in rows:
                print(" ".join(row))
        elif len(argv) == 2 and argv[0] == "parts":
            board = load("boards", argv[1])
            check_parts(argv[1], board)
            print(f"# {argv[1]}: kind, bus, compatible, mainline driver, part")
            for line in parts_table(board):
                print(line)
        else:
            print(__doc__.strip(), file=sys.stderr)
            return 2
    except Bad as e:
        print("sku:", e, file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
