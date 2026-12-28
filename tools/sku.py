#!/usr/bin/env python3
"""SKU generator (24-sku-framework.md).

A SKU names a board, a display, a keypad, a memory tier, a region and a
product (fw/sku/). This expands one into what an image needs:

  share/phone/sku.json            the variant, read by phone-shell
  share/phone/source.txt          the commit the image is built from (a phone
                                  test's kit.txt names it), then a line for
                                  each other repository of the build's kas
                                  files with its commit
  share/phone/image-date.txt      that commit's date (now for a tree with
                                  changes): no clock is set before it
  profile.d/20-product.json       the product's composition layer (with the
                                  SKU's own [profile] over it)
  overlay.dts                     the displays and keypad in the board's
                                  device tree, and where its coprocessors'
                                  firmware is (real boards)
  partitions.conf                 the board's partitions by role, its rescue
                                  keys and whether its user data is
                                  encrypted, for phone-initramfs
                                  (43-phone-partitions.md)
  watchdog.conf                   the board's hardware watchdog, a systemd
                                  system.conf drop-in
  boardprobe.json                 what phone-boardprobe checks the running
                                  board for (development images only,
                                  46-qcm6490-checklist.md §1.5)
  audiod-hal.conf                 phone-audiod.service's drop-in, only for a
                                  board whose cellular calls go through the
                                  audio HAL with no card to set up (the
                                  emulator's: call_route = "hal")
  outer.conf                      the outer display for rescue mode in
                                  phone-initramfs: its DRM driver, size and
                                  modules, only for a SKU with one
  sku.conf                        the build: machine, QEMU's display, the
                                  slots RAUC writes, ... (lines of
                                  local.conf)

gen writes them into the Yocto build directory, out of this tree (a build
at a commit takes it from git without them): phone-sku's files into
<work>/build/phone-sku/ (the recipe's FILESEXTRAPATHS, ${TOPDIR}/phone-sku),
sku.conf into <work>/build/conf/, which yocto/kas/sku.yml requires; a copy
of each into build/sku/<sku>/ here.

  sku.py list                     the SKUs
  sku.py check                    expand every SKU (no files written)
         [--partition-xml <board> <file>]...
                                  and check the board's [partitions]
                                  against the vendor's partition.xml
                                  (43-phone-partitions.md §8.5)
  sku.py gen <sku> --work DIR [--rev REV] [--kas FILES] [--mounts ARGS]
                                  write the files for one into the Yocto
                                  work directory DIR (the Makefile's WORK;
                                  REV: what SRC=git builds; FILES: the kas
                                  files the build gives kas, ':' between
                                  them, whose other repositories source.txt
                                  names; ARGS: kas-container's -v mounts,
                                  where their checkouts are)
  sku.py files <sku> <dir>        only its sku.json, profile.json and, for a
                                  whole phone, phone.env (tools/phone-chroot)
  sku.py boardprobe <sku>         print its boardprobe.json
  sku.py bsp <sku>                print the kas file its images build with
                                  where that pins kario-bsp and its board's
                                  machine is kario-bsp's (gen refuses it
                                  without kario-bsp's layers; make sku-gen
                                  fetches kario-bsp first); nothing for
                                  QEMU's, this layer's and other machines
  sku.py package <sku> <images> [--key PEM] [--bsp DIR]
                                  collect the firmware package from a build;
                                  with --key, first check that Kario's ABL
                                  in it carries that AVB public key
                                  (kario-bsp's abl_check.py --built; --bsp
                                  its checkout, default build/kario-bsp)
  sku.py kasfile <sku>            the kas file its images build with (the
                                  Makefile's KASFILE): the board's kas, else
                                  the one whose machine is the board's, else
                                  QEMU's
  sku.py kasextra <sku>           the kas files its images take between
                                  that one and yocto/kas/sku.yml (the
                                  Makefile's SKUEXTRA), ':' between them:
                                  yocto/kas/webview.yml for a web SKU
  sku.py sims                     write the table kario run -sku simulates
                                  (cmd/kario/skus.json)
  sku.py partitions <board> [layout]
                                  the board's partitions, one a line: name,
                                  role, what a flash does to it, the image
                                  it writes (yocto/fajita-flash.sh reads it)
  sku.py parts <board>            the board's parts ([[part]]), one a line:
                                  kind, bus (with its I2C address),
                                  compatible, mainline driver, name

KARIO_SKU_PATH=<dir>[:<dir>...] adds SKU trees laid out as sku/ is (a
private repository's products): every command sees their SKUs and modules
but sims, which writes only this tree's.

KARIO_BSP_LAYERS=<layer>[:<layer>...] are the BSP layers whose machines
the boards name (kario-bsp's meta-kario-*, a product's private layer):
the checks against a machine file run on theirs as on this layer's, each
read with the files it requires or includes from the layers given.
check, gen and boardprobe refuse a machine one of yocto/kas/*.yml builds,
or kario-bsp's (bsp), when no layer given has it (the Makefile gives
kario-bsp's, scripts/kario-bsp.py): a SKU's files never depend on whether
kario-bsp was fetched. A board's [audio] ucm is read from the layer whose
recipe installs it, and refused where the machine's layers are given
without it.

PHONE_KERNEL_SRC=<kernel tree> is the tree the boards' device tree labels,
wake GPIOs and part drivers are checked against (make sku-check gives
linux-yocto's with the device trees the boards' machines' kernel patches
add, tools/kernel-src.py), refused when it is none; without it,
the Yocto work directory's when there is one, else those are not checked.
"""
import fnmatch
import functools
import glob
import hashlib
import importlib.util
import json
import os
import re
import shlex
import shutil
import subprocess
import sys
import tempfile
import time
import tomllib
import xml.etree.ElementTree as ET

FW = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SKUS = os.path.join(FW, "sku")
LAYER = os.path.join(FW, "yocto", "meta-phone")
# What gen writes into the Yocto work directory: phone-sku's files and the
# SKU's lines of local.conf.
WORK_FILES = os.path.join("build", "phone-sku")
WORK_CONF = os.path.join("build", "conf", "sku.conf")
# Git-ignored places in this tree no build reads gen's files from: removed,
# so that a build still reading them fails instead of taking an older
# gen's SKU.
STALE = (os.path.join(LAYER, "recipes-phone", "phone-sku", "files"), os.path.join(FW, "yocto", "kas", "generated", "sku.yml"))
WEBVIEW = os.path.join("yocto", "kas", "webview.yml")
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
# The bitmap font phone-paint draws an outer display's text in
# (paint/src/outer.rs): in the images of SKUs with one only, the others'
# unchanged (24-sku-framework.md §9.10.14).
OUTER_FONT = "fusion-pixel-font"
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
# [audio]'s call_controls: the card's mixer controls phone-audiod logs at a
# cellular call's start and end (20-audio.md §10), named as UCM names are.
# sku.json's (audiod reads them there), not the machine's. call_mute: the
# control on call_mic's way phone-audiod puts at its floor while a call is
# muted (the codec's digital capture gain), likewise.
PCM = re.compile(r"(plug)?hw:(\d+),\d+")
CARD = re.compile(r"hw:(\d+)")
# The drop-in quotes UCM names in a systemd unit and the recipe puts them in
# with sed: no quote, no |.
UCM_NAME = re.compile(r"[A-Za-z0-9][A-Za-z0-9 _.+-]*")
# [audio]'s ucm: the card's UCM profile, its file as a path under ucm2/,
# where a recipe of a layer given installs it from its files/ucm2/ (a
# profile a recipe fetches is in no layer, and not read). check_audio holds
# the board's verbs, devices and PCMs to it. No machine variable: alsa-lib
# finds the profile by the card's driver and name (ucm2/conf.d/).
UCM_FILE = re.compile(r"[A-Za-z0-9][A-Za-z0-9_.+-]*(/[A-Za-z0-9][A-Za-z0-9_.+-]*)*\.conf")
UCM_TOKEN = re.compile(r'''\s+|#[^\n]*|"((?:[^"\\]|\\.)*)"|'((?:[^'\\]|\\.)*)'|([{}\[\]=,;])|([^\s{}\[\]"'#=,;]+)''')
UCM_PCM = re.compile(r"hw:(\$\{CardId\}|\d+),(\d+)")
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
# write an image, erase, keep (never written: Android's, the reserved one
# and the A/B layout's data partition where ABL keeps the slot), efs
# (this phone's own calibration and modem data: never written; backed up,
# and written back only from that backup), logical (in the super
# partition: written with it, never by its own name).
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
              "android", "reserved")
PART_SINGLE = ("boot", "dtbo", "root", "data", "state", "super", "vbmeta", "vbmeta_system", "misc")
PART_KEYS = {"name", "ab", "role", "size", "super"}
# What a table reserves for later (role reserved, 43-phone-partitions.md
# §8.8.3): no file system on it, never flashed, read by nothing; the
# bootloader wipes it with the data partition at every change of the lock
# state, finding it by its name (Kario's ABL, U-Boot's kario_fastboot.c):
# metadata, for the key of an encryption layer under the data partition
# (§11.2). Its size is the table's to keep: a shipped table cannot grow.
RESERVED = ("metadata",)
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
# RAUC's block hash index of a slot it installed adaptively (the bundles'
# block-hash-index): a SHA-256 hash, 32 bytes, per 4 KiB block of the
# image, 1/128 of it, in its data directory (system.conf's data-directory).
# One a slot; while RAUC installs, the target slot's old one stays beside
# its new one until the install ends (RAUC 1.15.2's install.c,
# update_handler.c): three of a full root slot at most.
RAUC_INDEX_SHARE = 128
RAUC_INDEXES = 3
# The state partition's own room besides RAUC's indexes (25-system-update.md
# §1, 43-phone-partitions.md §3.4): what ext4 takes of a 16 MiB partition
# for itself (journal, inode tables), the slots' state and descriptors, and
# the 4 MiB the Shell wants free there before an update (shell/update.go's
# updateSpace).
STATE_ROOM = 6 << 20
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
    """The kernel tree to check boards' device tree labels against, if any:
    PHONE_KERNEL_SRC's, refused when it is none (a typo would skip the
    checks), else the Yocto work directory's when there is one."""
    given = os.environ.get("PHONE_KERNEL_SRC", "")
    if given:
        if not os.path.isdir(os.path.join(given, "arch", "arm64", "boot", "dts")):
            raise Bad(f"PHONE_KERNEL_SRC={given} is no kernel tree (no arch/arm64/boot/dts in it)")
        return given
    d = os.path.expanduser("~/yocto/phone-work/build/tmp/work-shared/qemuarm64/kernel-source")
    return d if os.path.isdir(os.path.join(d, "arch", "arm64", "boot", "dts")) else None


# What the checks read of a kernel tree besides the parts' driver files: the
# boards' device trees and the pinctrl drivers' wake maps. tools/kernel-src.py
# fetches only kernel_paths().
KERNEL_DIRS = ("arch/arm64/boot/dts", "drivers/pinctrl")


def kernel_paths():
    """What the checks read of a kernel tree: KERNEL_DIRS and the driver
    files of every board's parts, sorted."""
    out = set(KERNEL_DIRS)
    for b in names("boards"):
        for p in load("boards", b).get("part", []):
            for d in (part_drivers(p) or []) if isinstance(p, dict) else []:
                if isinstance(d, str) and DRIVER_SOURCE.fullmatch(d) and \
                        not any(d.startswith(k + "/") for k in KERNEL_DIRS):
                    out.add(d)
    return sorted(out)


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


def dt_firmware(src, dtb):
    """{node: its firmware-name strings} of a board's tree, each node by
    its label or the label a reference to it gives (&label { ... }), else
    its name; the board's dts over the files it includes."""
    out = {}
    for path in reversed(dt_files(src, dtb)):
        with open(path) as f:
            nodes = dt_nodes(f.read())
        for n in dt_walk(nodes):
            names = dt_strings(n["props"], "firmware-name")
            if names:
                ref = re.fullmatch(r"&(\w+)", n["head"])
                labels = re.findall(r"([A-Za-z_]\w*)\s*:", n["head"])
                out[ref[1] if ref else labels[0] if labels else n["head"]] = names
    return out


DT_PROP = re.compile(r"(?:^|;)\s*(/delete-property/\s+)?([\w,.#+?-]+)\s*(?:=\s*([^;]*))?(?=;)")


def dt_labelled(files):
    """A tree's labelled nodes: {label: {property: its value as written}}
    with a reference's properties (&label { ... }, /delete-property/) over
    the node's own, a file's over those of the files it includes; and
    {label: the labels of its children}."""
    props, children = {}, {}
    for path in reversed(files):
        with open(path) as f:
            nodes = dt_nodes(f.read())
        for n in dt_walk(nodes):
            ref = re.fullmatch(r"&(\w+)", n["head"])
            for label in [ref[1]] if ref else re.findall(r"([A-Za-z_]\w*)\s*:", n["head"]):
                p = props.setdefault(label, {})
                for m in DT_PROP.finditer(n["props"]):
                    if m[1]:
                        p.pop(m[2], None)
                    else:
                        p[m[2]] = m[3] or ""
                children.setdefault(label, []).extend(
                    c for child in n["children"] for c in re.findall(r"([A-Za-z_]\w*)\s*:", child["head"]))
    return props, children


def dt_usb_phys(src, dtb, device):
    """[(phy name, the PHY's label, its compatibles)] that a board's tree
    gives the core of each USB controller of compatible device it enables:
    the controller's own node (dwc3-qcom.c's flattened one) or its
    snps,dwc3 child (dwc3-qcom-legacy.c), in phys and phy-names; None where
    the kernel tree has no such tree."""
    files = dt_files(src, dtb, missing_ok=True)
    if files is None:
        return None
    props, children = dt_labelled(files)

    def strings(label, name):
        return re.findall(r'"([^"]*)"', props.get(label, {}).get(name, ""))

    out = []
    for label in props:
        if device not in strings(label, "compatible") or strings(label, "status") not in ([], ["okay"], ["ok"]):
            continue
        for core in dict.fromkeys([label] + [c for c in children[label] if "snps,dwc3" in strings(c, "compatible")]):
            phys = re.findall(r"&(\w+)", props[core].get("phys", ""))
            out += [(name, phy, strings(phy, "compatible")) for name, phy in zip(strings(core, "phy-names"), phys)]
    return out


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


def fragment(path):
    """What a kernel configuration fragment sets ({CONFIG_X: value, "n" for
    not set}), a later line over an earlier one."""
    out = {}
    with open(path) as f:
        for line in f:
            if o := re.match(r"(CONFIG_\w+)=(.*)$", line.strip()):
                out[o.group(1)] = o.group(2)
            elif o := re.match(r"# (CONFIG_\w+) is not set$", line.strip()):
                out[o.group(1)] = "n"
    return out


def kconfig():
    """The options phone-qcom.cfg builds (=y or =m)."""
    try:
        return {k for k, v in fragment(KCONFIG).items() if v in ("y", "m")}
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
    check_firmware(ident, board)
    if not virtual and not phone:
        for need in ("dtb", "wiring"):
            if need not in board:
                raise Bad(f"{ident}: board {board['id']} has no {need}")
        if keypad.get("chip") not in CHIPS:
            raise Bad(f"{ident}: keypad chip {keypad.get('chip')!r} unknown")
        check_wiring_refs(ident, board)
        if "outer" in r:
            check_outer_wiring(ident, board, r["outer"])
        # The kario-qcom machine's kernel: phone-qcom.cfg on arm64's
        # defconfig.
        if machine_conf(board, own=True) is not None:
            have = kconfig()
            for cfg in (CHIPS[keypad["chip"]][1], display.get("kconfig"), r.get("outer", {}).get("kconfig")):
                if cfg and cfg not in have:
                    raise Bad(f"{ident}: {cfg} is not =y or =m in {os.path.relpath(KCONFIG, FW)}")
        check_keypad_panel_kconfig(ident, board, keypad, display)
        check_outer_kconfig(ident, board, r.get("outer"))
        check_matrix(ident, keypad)
        src = kernel_src()
        # A machine of another layer may add the board's tree to its kernel
        # (a product's tree in a BSP layer, §8.7): that build checks it.
        labels = dt_labels(src, board["dtb"], missing_ok=machine_conf(board, own=True) is None) if src else None
        if labels is not None:
            missing = (wiring_labels(board["wiring"]) | firmware_labels(board)) - labels
            if missing:
                raise Bad(f"{ident}: {board['dtb']} has no {', '.join(sorted(missing))}")
            check_firmware_tree(ident, board, src)
    check_fingerprint_place(ident, keypad)
    check_leds(ident, board)
    check_gnss(ident, board)
    check_modem(ident, board)
    check_modem_modes(ident, board)
    check_ims(ident, board)
    check_cpu(ident, board)
    check_audio(ident, board)
    check_boot(ident, board)
    check_partitions(ident, board)
    check_slot_program(ident, board)
    check_partition_files(ident, board)
    check_rauc_room(ident, board)
    check_rtc(ident, board)
    check_thermal(ident, board)
    check_usb(ident, board)
    check_usb_kconfig(ident, board)
    check_kernel_recipe(ident, board)
    check_kas(ident, board)
    check_watchdog(ident, board)
    check_storage(ident, board)
    check_touch(ident, board, display)
    check_input_devices(ident, board)
    check_rescue_keys(ident, board)
    check_wake(ident, board)
    check_fingerprint_part(ident, board, keypad)
    check_fingerprint_size(ident, board, keypad)
    check_unverified(ident, board)
    check_parts(ident, board)
    check_video_codec_kconfig(ident, board)
    check_keypad_address(ident, board, keypad)
    check_module(ident, board)
    check_factory(ident, sku)
    check_battery(ident, sku)
    r["paint_gpu"], r["gpu_render"] = check_gpu(ident, sku, board)
    r["web"], r["web_gpu"] = check_web(ident, sku, board)
    r["web_min"] = check_web_min(ident, sku)
    r["device"], r["rotate"], r["memory"] = device, rotate, MEMORY[sku["memory"]]
    return r


def check_web(ident, sku, board):
    """Whether the image carries the web view (web: the Makefile's kas
    chain takes yocto/kas/webview.yml, kas_extra) and whether pages render on the GPU
    (web_gpu, the board's gpu by default), which needs one."""
    web = sku.get("web", False)
    gpu = sku.get("web_gpu", board.get("gpu", False))
    for k, v in (("web", web), ("web_gpu", gpu)):
        if not isinstance(v, bool):
            raise Bad(f"{ident}: {k} is true or false, not {v!r}")
    if gpu and not board.get("gpu"):
        raise Bad(f"{ident}: board {board['id']} has no GPU (gpu = false): web_gpu must be false")
    return web, gpu


def check_web_min(ident, sku):
    """The least MemTotal in MB apps' pages open with (web_min_mb, 0 for
    none: shell.SKU's WebMinMB), None for the Shell's default
    (17-app-sandbox.md §5.1)."""
    least = sku.get("web_min_mb")
    if least is not None and (isinstance(least, bool) or not isinstance(least, int) or least < 0):
        raise Bad(f"{ident}: web_min_mb is a number of MB, 0 or more, not {least!r}")
    return least


def check_gpu(ident, sku, board):
    """phone-paint's GPU path by default (paint_gpu, the SKU's over the
    board's) and the kernel driver of the GPU's render node where the
    display's device cannot render (gpu_render): both need a GPU. Where the
    display's device is the GPU's, gpu_driver is its kernel driver, which
    the image's check of Mesa's drivers goes by (conf)."""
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


# [firmware] (24-sku-framework.md §8.1): where the coprocessors of a board
# whose tree is a base the overlay goes onto load their signed firmware
# from. dir: a directory under /lib/firmware; files: the file each node
# loads, by the node's label in that tree. The overlay sets each node's
# firmware-name to dir/file: the base tree's point at the files of the
# phone it describes (the Fairphone 5's qcom/qcm6490/fairphone5/).
FIRMWARE_KEYS = {"dir", "files"}
FIRMWARE_DIR = re.compile(r"[A-Za-z0-9_+-][A-Za-z0-9_.+-]*(/[A-Za-z0-9_+-][A-Za-z0-9_.+-]*)*")
FIRMWARE_FILE = re.compile(r"[A-Za-z0-9_+-][A-Za-z0-9_.+-]*")
DT_LABEL = re.compile(r"[A-Za-z_]\w*")


def check_firmware(ident, board):
    """A board's [firmware] (FIRMWARE_KEYS)."""
    fw = board.get("firmware")
    if fw is None:
        return
    where = f"{ident}: board {board['id']} [firmware]"
    if not isinstance(fw, dict):
        raise Bad(f"{where}: is a table (dir, files)")
    if board.get("virtual") or is_phone(board):
        raise Bad(f"{where}: only a board whose tree the SKU's overlay goes onto: "
                  "a whole phone's own tree names its firmware, QEMU's board loads none")
    for k in fw:
        if k not in FIRMWARE_KEYS:
            raise Bad(f"{where}: unknown {k!r}")
    if not isinstance(fw.get("dir"), str) or not FIRMWARE_DIR.fullmatch(fw["dir"]):
        raise Bad(f"{where}: dir {fw.get('dir')!r} is a directory under /lib/firmware (qcom/qcm6490/<board>), "
                  "without a leading or trailing /")
    files = fw.get("files")
    if not isinstance(files, dict) or not files:
        raise Bad(f"{where}: files is the file each node loads, by its label in the board's tree "
                  "(remoteproc_mpss = \"modem.mbn\")")
    for label, name in files.items():
        if not DT_LABEL.fullmatch(label):
            raise Bad(f"{where}: files: {label!r} is not a device tree label")
        if not isinstance(name, str) or not FIRMWARE_FILE.fullmatch(name):
            raise Bad(f"{where}: files: {label} = {name!r} is not the name of a file in dir")
    twice = sorted({n for n in files.values() if list(files.values()).count(n) > 1})
    if twice:
        raise Bad(f"{where}: files: {', '.join(twice)} for two nodes")


def firmware_labels(board):
    """The labels the overlay's firmware-name lines refer to."""
    return set(board.get("firmware", {}).get("files", {}))


def check_firmware_tree(ident, board, src):
    """With the kernel tree: every node of the board's tree that names its
    firmware has a file in [firmware], else it would still load the files
    of the phone the tree describes."""
    if "firmware" not in board:
        return
    left = {n: names for n, names in dt_firmware(src, board["dtb"]).items() if n not in board["firmware"]["files"]}
    if left:
        raise Bad(f"{ident}: board {board['id']} [firmware]: {board['dtb']} names the firmware of "
                  + ", ".join(f"{n} ({', '.join(names)})" for n, names in sorted(left.items()))
                  + "; files has no file for it, so the overlay leaves it there")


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


def pc_keys():
    """keys.toml's [pc]: the code a PC keyboard reports for a key whose own
    code it has no key for, and whether shift is held with it."""
    with open(os.path.join(SKUS, "keys.toml"), "rb") as f:
        return {k: (v[1], v[2:] == ["shift"]) for k, v in tomllib.load(f).get("pc", {}).items()}


def phone_screen(ident, display, rotate):
    """What a whole phone's renderer draws, as the form factor sees it: the
    panel less its inset rows, which phone-paint leaves dark by centring the
    frame on the panel (kms::letterbox)."""
    inset = display.get("inset", 0)
    if rotate and inset:
        raise Bad(f"{ident}: a panel with inset rows cannot be turned (the renderer turns whole panels only)")
    w, h = display["width"], display["height"] - 2 * inset
    return (h, w) if rotate else (w, h)


def phone_screen_mm(display, rotate):
    """phone_screen's size in mm, by which the Shell lays web pages out."""
    rows = display["height"] - 2 * display.get("inset", 0)
    w, h = display["width_mm"], round(display["height_mm"] * rows / display["height"], 2)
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
PART_FIELDS = {"kind", "name", "bus", "compatible", "driver", "facing", "on", "address"}
FACINGS = ("front", "back")
# A part's address on its I2C bus (7 bits, the range Linux takes for a
# client): phone-boardprobe asks the chip there where the device tree has
# no node for it yet, or no driver binds it.
I2C_ADDRESSES = range(0x08, 0x78)
COMPATIBLE = re.compile(r"[a-z0-9][a-z0-9-]*(,[a-z0-9][a-z0-9.+_-]*)?")
DRIVER_SOURCE = re.compile(r"(drivers|sound)(/[A-Za-z0-9_+-][A-Za-z0-9_.+-]*)+\.c")
# The module a carrier board is built around ([module], 24-sku-framework.md
# §9.2.1): how many buses of each kind its pads bring out, as its catalog
# or datasheet says, and its name. A part's on names the bus it takes of
# each such kind (the controller's device tree label, or the I2S
# interface's): one with a [module] names the one of its own bus, and check
# refuses a board that takes more of a kind than the module has, counting
# its parts' with the [wiring]'s (WIRING_BUSES) and the USB-C port, which
# is one of the module's USB controllers.
MODULE_BUSES = ("i2c", "spi", "i2s", "usb")
WIRING_BUSES = {"keypad_bus": "i2c", "outer_spi": "spi"}
USB_PORT = "the USB-C port"
BUS_LABEL = re.compile(r"[a-z_][a-z0-9_]*")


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
        on = p.get("on", {})
        if not isinstance(on, dict) or not all(k in MODULE_BUSES and isinstance(v, str) and BUS_LABEL.fullmatch(v)
                                               for k, v in on.items()):
            raise Bad(f"{where} {name}: on {on!r} is a table of {', '.join(MODULE_BUSES)} to the label of the bus it is on")
        if "address" in p:
            a = p["address"]
            if p["bus"] != "i2c" and "i2c" not in on or not isinstance(a, int) or isinstance(a, bool) or a not in I2C_ADDRESSES:
                raise Bad(f"{where} {name}: address {a!r} is the 7-bit address (0x08 to 0x77) of a part on an I2C bus")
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
    taken = {}
    for p in parts:
        if "address" in p and "i2c" in p.get("on", {}):
            at = (p["on"]["i2c"], p["address"])
            if at in taken:
                raise Bad(f"{where}: {taken[at]} and {p['name']} are both at 0x{at[1]:02x} on {at[0]}")
            taken[at] = p["name"]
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


def check_keypad_address(ident, board, keypad):
    """No part of the board at the keypad's address on the keypad's bus."""
    bus = board.get("wiring", {}).get("keypad_bus")
    for p in board.get("part", []):
        if bus and "address" in p and p.get("on", {}).get("i2c") == bus and p["address"] == keypad.get("address"):
            raise Bad(f"{ident}: board {board['id']} [[part]] {p['name']} is at 0x{p['address']:02x} on {bus}, "
                      f"where keypad {keypad['id']} is")


def module_buses(board):
    """{kind: the buses of it the board takes} for MODULE_BUSES: its parts'
    (on), its [wiring]'s and the USB-C port."""
    out = {k: set() for k in MODULE_BUSES}
    for p in board.get("part", []):
        for k, v in p.get("on", {}).items():
            out[k].add(v)
    for field, k in WIRING_BUSES.items():
        if field in board.get("wiring", {}):
            out[k].add(board["wiring"][field])
    out["usb"].add(USB_PORT)
    return out


def check_module(ident, board):
    """A board's [module]: whole numbers of buses a kind, its name; the
    board takes no more of a kind than the module has."""
    b, m = board["id"], board.get("module")
    if m is None:
        return
    where = f"{ident}: board {b} [module]"
    if not isinstance(m, dict):
        raise Bad(f"{ident}: board {b}: module is a table")
    for k, v in m.items():
        if k == "name":
            if not isinstance(v, str) or not v or v.strip() != v:
                raise Bad(f"{where}: name is the module's name")
        elif k not in MODULE_BUSES:
            raise Bad(f"{where}: unknown {k!r}")
        elif not isinstance(v, int) or isinstance(v, bool) or v < 0:
            raise Bad(f"{where}: {k} is how many {k} buses the module brings out, a whole number")
    for p in board.get("part", []):
        if p.get("bus") in MODULE_BUSES and p["bus"] not in p.get("on", {}):
            raise Bad(f"{ident}: board {b} [[part]] {p['name']}: no {p['bus']} bus it is on "
                      f"(on = {{ {p['bus']} = \"<label>\" }}), which [module] counts")
    used = module_buses(board)
    module = f"its module {m['name']}" if "name" in m else "its module"
    for k in MODULE_BUSES:
        if k in m and len(used[k]) > m[k]:
            raise Bad(f"{ident}: board {b} takes {len(used[k])} {k} buses ({', '.join(sorted(used[k]))}), "
                      f"{module} has {m[k]} ([module])")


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
    """The board's parts, one a line: kinds (a camera's facing), bus (with
    its I2C address), compatible, driver files, name."""
    lines = []
    for p in board.get("part", []):
        kinds = ",".join(k + (f"({p['facing']})" if k == "camera" else "") for k in part_kinds(p))
        bus = p["bus"] + (f"@0x{p['address']:02x}" if "address" in p else "")
        lines.append(f"{kinds:28} {bus:9} {p.get('compatible', '-'):32} {' '.join(part_drivers(p)) or 'none'}  {p['name']}")
    return lines


# The board's NFC controller as phone-nfcd opens it (programs/nfcd): the
# simulated one, a raw NCI device, or a device of the kernel's NFC
# subsystem (the first one, or the one named).
NFC = re.compile(r"sim|nci:/dev/[\w./-]+|netlink(:nfc\d+)?")
# The board's eSE as phone-nfcd reaches it beside a raw NCI controller
# (programs/nfcd/ese.go): the node of NXP's eSE driver on its SPI (p73),
# whose power and cold reset go through that controller.
NFC_ESE = re.compile(r"spi:/dev/[\w./-]+")

# Where a cellular call's route goes: the card's UCM profile ([audio]'s
# call verb; none without one), or the vendor's audio HAL through
# phone-hal-audio on the HAL host (24-sku-framework.md §8.10.4). "hal" is
# for a board with no card to set up (the emulator's, whose fake audio HAL
# the selftest reads): phone-sku installs AUDIOD_HAL as phone-audiod's
# drop-in where the SKU's sku.conf says PHONE_SKU_AUDIOD_HAL, the shared
# unit's command with --hal-call, and the bridge's group, which its socket
# lets in (the HAL host's phone-hal group would open every vendor HAL's
# binder to audiod). A board with a card is to pass --hal-call in its
# machine's audiod drop-in, with its UCM flags; none does yet.
CALL_ROUTES = ("ucm", "hal")
AUDIOD_HAL = ("[Service]", "ExecStart=",
              "ExecStart=/usr/bin/phone-audiod --run-dir /run/phone --sink auto --hal-call /run/phone/hal-audio.sock",
              "SupplementaryGroups=phone-hal-audio")


# Where the Shell reads the board's sensors (hal/sensor's backends): the
# kernel's IIO devices, or a sensor program outside Kario that serves them
# on a socket (a vendor's sensor HAL in front of a sensor hub,
# 24-sku-framework.md §8.6.1).
SENSOR_BACKENDS = ("iio", "hub")

# How phone-camerad reaches the board's cameras (programs/mediad passes it
# on, camerad.Config.Backend): libcamera, or a vendor's camera provider
# on the HAL host through libgbinder (24-sku-framework.md §8.10.4).
CAMERA_BACKENDS = ("libcamera", "hal")


def check_leds(ident, board):
    """The board's notification LED, torch (the camera's flash LED in torch
    mode) and backlight: Linux class device names (hal/led, hal/backlight),
    a channel intensity each for a multicolor LED."""
    leds = board.get("leds", {})
    for k in leds:
        if k not in ("notify", "notify_color", "torch"):
            raise Bad(f"{ident}: board {board['id']} [leds]: unknown {k!r}")
    for k in ("notify", "torch"):
        if k in leds and not class_name(leds[k]):
            raise Bad(f"{ident}: board {board['id']}: {k} LED {leds[k]!r} is not an LED class name")
    color = leds.get("notify_color", [])
    if color and ("notify" not in leds or not all(isinstance(c, int) and 0 <= c <= 255 for c in color)):
        raise Bad(f"{ident}: board {board['id']}: notify_color is 0..255 per channel of the notify LED")
    for k in ("backlight", "keyboard_backlight", "light_sensor"):
        if k in board and not class_name(board[k]):
            raise Bad(f"{ident}: board {board['id']}: {k} {board[k]!r} is not a class name")
    if board.get("sensors", "iio") not in SENSOR_BACKENDS:
        raise Bad(f"{ident}: board {board['id']}: sensors {board['sensors']!r} is not one of {', '.join(SENSOR_BACKENDS)}")
    if board.get("camera", "libcamera") not in CAMERA_BACKENDS:
        raise Bad(f"{ident}: board {board['id']}: camera {board['camera']!r} is not one of {', '.join(CAMERA_BACKENDS)}")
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
    if "nfc_ese" in board:
        if not NFC_ESE.fullmatch(str(board["nfc_ese"])):
            raise Bad(f"{ident}: board {board['id']}: nfc_ese {board['nfc_ese']!r} is not spi:/dev/<node>")
        if not str(board.get("nfc", "")).startswith("nci:"):
            raise Bad(f"{ident}: board {board['id']}: nfc_ese without a raw NCI controller (nfc = \"nci:/dev/<node>\") to power it")
    if board.get("fingerprint", "none") not in ("sim", "none"):
        raise Bad(f"{ident}: board {board['id']}: fingerprint {board['fingerprint']!r} is not sim or none")
    # The emulator's accelerometer is simulated (shell/accel.go); a board's
    # own is one of its parts.
    if board.get("accelerometer", "none") not in ("sim", "none"):
        raise Bad(f"{ident}: board {board['id']}: accelerometer {board['accelerometer']!r} is not sim or none")
    if board.get("accelerometer") == "sim" and not board.get("virtual"):
        raise Bad(f"{ident}: board {board['id']}: a simulated accelerometer on a board that is not virtual")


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
# SIM slot) is the board's glue (24-sku-framework.md §8.8). android-radio
# speaks the vendor's radio HAL through the HAL host's radio relay
# (telephonyd/src/radio.hpp, §8.9), which only the emulator's image
# installs (phone-halhost, with a fake radio HAL behind it: the image with
# yocto/kas/radio-qemu.yml uses it): a phone's board naming it would have
# no modem yet.
MODEMS = ("sim", "modemmanager", "android-radio")


def check_modem(ident, board):
    m = board.get("modem", "sim")
    if m not in MODEMS:
        raise Bad(f"{ident}: board {board['id']}: modem {m!r} is not one of {', '.join(MODEMS)}")


# The radio access technologies a board lets its modem use ([modem_modes]):
# allowed, those of ModemManager's MMModemMode it may camp and connect on,
# and preferred, the one of them it looks for first (none: the modem's
# choice). telephonyd hands them to ModemManager's SetCurrentModes after
# each enable (sku.json's modem_modes, telephonyd/src/mm.hpp), so they need
# the modemmanager backend; ModemManager takes a preference only beside
# another mode. Without [modem_modes] the modem keeps the modes it has.
MODEM_MODES = ("2g", "3g", "4g", "5g")
MODEM_MODES_KEYS = {"allowed", "preferred"}


def check_modem_modes(ident, board):
    b, m = board["id"], board.get("modem_modes")
    if m is None:
        return
    if not isinstance(m, dict):
        raise Bad(f"{ident}: board {b}: modem_modes is a table")
    for k in m:
        if k not in MODEM_MODES_KEYS:
            raise Bad(f"{ident}: board {b} [modem_modes]: unknown {k!r}")
    allowed, preferred = m.get("allowed"), m.get("preferred")
    if not isinstance(allowed, list) or not allowed:
        raise Bad(f"{ident}: board {b} [modem_modes]: allowed is a list of {', '.join(MODEM_MODES)}")
    for a in allowed:
        if a not in MODEM_MODES:
            raise Bad(f"{ident}: board {b} [modem_modes]: allowed {a!r} is not one of {', '.join(MODEM_MODES)}")
    if len(set(allowed)) != len(allowed):
        raise Bad(f"{ident}: board {b} [modem_modes]: allowed names a mode twice")
    if preferred is not None and preferred not in allowed:
        raise Bad(f"{ident}: board {b} [modem_modes]: preferred {preferred!r} is not one of allowed")
    if preferred is not None and len(allowed) == 1:
        raise Bad(f"{ident}: board {b} [modem_modes]: a preferred mode needs another one allowed")
    if board.get("modem") != "modemmanager":
        raise Bad(f"{ident}: board {b}: modem_modes go to the modem through ModemManager: modem is modemmanager")


def modem_modes(board):
    """sku.json's modem_modes: the board's allowed in MODEM_MODES' order, and
    its preferred where it names one."""
    m = board["modem_modes"]
    return {"allowed": [a for a in MODEM_MODES if a in m["allowed"]], **({"preferred": m["preferred"]} if "preferred" in m else {})}


# What serves a board's modem when it asks the system for its IMS (VoLTE)
# bearers (ims), and the backend it opens them through: 81voltd answers
# QMI's IMS data service on QRTR and opens them through ModemManager. The
# SKU's sku.conf sets PHONE_IMS, from which the board's Yocto machine
# installs it.
IMS = {"81voltd": "modemmanager"}


def check_ims(ident, board, conf=None):
    """The board's ims: a daemon of IMS, beside the modem backend it opens
    the bearers through; the board's machine (conf: (path, text) of one
    file, the machine's file and those it requires or includes when None)
    installs it from PHONE_IMS and never by itself."""
    b, v = board["id"], board.get("ims")
    if v is not None:
        if v not in IMS:
            raise Bad(f"{ident}: board {b}: ims {v!r} is not one of {', '.join(IMS)}")
        if board.get("modem") != IMS[v]:
            raise Bad(f"{ident}: board {b}: ims {v} opens the bearers through the {IMS[v]} backend: modem is {IMS[v]}")
    parts = [conf] if conf else machine_reading(board)
    if not parts:
        return
    code = [(p, l) for p, text in parts for l in re.sub(r"\\\n", " ", text).splitlines() if not l.lstrip().startswith("#")]
    if v is not None and not any(re.search(r"\bPHONE_IMS\b", l) for _, l in code):
        raise Bad(f"{ident}: board {b} has ims = {v!r}, {shown(parts[0][0])} does not install it from PHONE_IMS")
    for d in IMS:
        for p, l in code:
            if re.search(rf"(?<![\w-]){d}(?![\w-])", l) and "PHONE_IMS" not in l:
                raise Bad(f"{ident}: {shown(p)} installs {d} whatever the SKU: install it from PHONE_IMS (the board's ims)")


# A board's processor ([cpu], 24-sku-framework.md §2): features, the
# words of its /proc/cpuinfo Features line. The SKU's sku.conf hands
# them to the image check (phone-cpucheck.bbclass, files/phone-cpu-check.py),
# which fails a build whose programs use an extension the list lacks.
# Without [cpu] nothing is checked.
CPU_KEYS = {"features"}
CPU_CHECK = os.path.join(LAYER, "files", "phone-cpu-check.py")


@functools.cache
def cpu_check():
    """files/phone-cpu-check.py, for the words it knows. No bytecode of it
    in the layer: gen leaves yocto/ as git has it."""
    spec = importlib.util.spec_from_file_location("phone_cpu_check", CPU_CHECK)
    m = importlib.util.module_from_spec(spec)
    dont, sys.dont_write_bytecode = sys.dont_write_bytecode, True
    try:
        spec.loader.exec_module(m)
    finally:
        sys.dont_write_bytecode = dont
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


# The board's thermal zones as the Shell counts them ([thermal],
# shell/thermal.go, 28-battery.md §12): zones maps a zone's type (its
# /sys/class/thermal type: a device tree zone's node name, a power
# supply's name) or a glob of types (* and ?) to its kind, or to "ignore"
# for a zone the Shell leaves to the kernel whatever its name; an exact
# type goes before a glob, a longer glob before a shorter. cpu, gpu,
# battery, skin: that kind's warm, hot and critical limits in degrees,
# over the Shell's own (THERMAL_LIMITS). A zone no entry names goes by its
# name; without [thermal], every zone does, at the Shell's own limits.
# The kinds, limits, range and the form of a type are shell/thermal.go's
# (sku_test.py compares).
THERMAL_KINDS = ("cpu", "gpu", "battery", "skin")
THERMAL_IGNORE = "ignore"
THERMAL_LIMITS = {"cpu": (80, 90, 105), "gpu": (80, 90, 105), "battery": (42, 47, 60), "skin": (40, 44, 55)}
THERMAL_RANGE = (-40, 150)
THERMAL_ZONE = re.compile(r"[A-Za-z0-9_.*?-]+")
# The longest type the kernel keeps (THERMAL_NAME_LENGTH, 20 with its NUL).
THERMAL_NAME_MAX = 19


def thermal_before(a, b):
    """Of two of [thermal]'s zones that name a type, a goes first (shell
    globBefore): exact before a glob, a longer glob before a shorter, then
    by their text."""
    ga, gb = any(c in a for c in "*?"), any(c in b for c in "*?")
    if ga != gb:
        return not ga
    if len(a) != len(b):
        return len(a) > len(b)
    return a < b


def thermal_kind(zones, typ):
    """The kind [thermal]'s zones give a zone's type, None where none
    names it."""
    best = None
    for pat in zones:
        if fnmatch.fnmatchcase(typ, pat) and (best is None or thermal_before(pat, best)):
            best = pat
    return None if best is None else zones[best]


def check_thermal(ident, board, src=None):
    """The board's [thermal]; with a kernel tree (src: kernel_src()'s when
    None) that has the board's tree, check_thermal_tree too."""
    b, t = board["id"], board.get("thermal")
    if t is None:
        return
    where = f"{ident}: board {b} [thermal]"
    if not isinstance(t, dict):
        raise Bad(f"{ident}: board {b}: thermal is a table")
    for k in t:
        if k != "zones" and k not in THERMAL_KINDS:
            raise Bad(f"{where}: unknown {k!r} (zones, or a kind's limits: {', '.join(THERMAL_KINDS)})")
    zones = t.get("zones", {})
    if not isinstance(zones, dict):
        raise Bad(f"{where}: zones is a table of zone types, or globs of them, to their kinds")
    if not zones and not any(k in t for k in THERMAL_KINDS):
        raise Bad(f"{where}: says nothing: without it every zone goes by its name at the Shell's own limits")
    for pat, kind in zones.items():
        if not THERMAL_ZONE.fullmatch(pat):
            raise Bad(f"{where}: zone {pat!r} is not a zone's type or a glob of types (letters, digits, _ . -, * and ?)")
        if not any(c in pat for c in "*?") and len(pat) > THERMAL_NAME_MAX:
            raise Bad(f"{where}: zone {pat}: longer than the {THERMAL_NAME_MAX} characters the kernel keeps of a type")
        if kind not in THERMAL_KINDS and kind != THERMAL_IGNORE:
            raise Bad(f"{where}: zone {pat}: kind {kind!r} is not {', '.join(THERMAL_KINDS)} or {THERMAL_IGNORE}")
    lo, hi = THERMAL_RANGE
    for kind in THERMAL_KINDS:
        lim = t.get(kind)
        if lim is None:
            continue
        if not (isinstance(lim, list) and len(lim) == 3 and
                all(isinstance(x, (int, float)) and not isinstance(x, bool) for x in lim) and
                lo <= lim[0] < lim[1] < lim[2] <= hi):
            raise Bad(f"{where}: {kind} = {lim!r} is not [warm, hot, critical] degrees, rising, within {lo}..{hi}")
    check_thermal_tree(ident, board, src)


def check_thermal_tree(ident, board, src=None):
    """With a kernel tree that has the board's tree: each of [thermal]'s
    zones that is a device tree zone's (a type ending in -thermal, as the
    binding names them) is one of the tree's thermal zones, and the
    critical limit of each tree zone's kind, where [thermal] names the
    zone, is under the zone's critical trip: the Shell warns and powers
    the phone off before the kernel does. Power supplies' zones (their
    names) are not in the tree and not checked, nor is a tree with no
    thermal zones at all (one cut down to what other checks read)."""
    b, t = board["id"], board["thermal"]
    src = kernel_src() if src is None else src
    if not src or board.get("virtual") or "dtb" not in board:
        return
    tree = dt_thermal_zones(src, board["dtb"])
    if not tree:
        return
    where = f"{ident}: board {b} [thermal]"
    zones = t.get("zones", {})
    for pat in zones:
        if pat.endswith("-thermal") and not any(fnmatch.fnmatchcase(z, pat) for z in tree):
            raise Bad(f"{where}: zone {pat} is none of {board['dtb']}'s thermal zones ({', '.join(sorted(tree)) or 'none'})")
    for z, trips in sorted(tree.items()):
        kind = thermal_kind(zones, z)
        if kind in (None, THERMAL_IGNORE) or not trips:
            continue
        crit = t.get(kind, THERMAL_LIMITS[kind])[2]
        if crit >= min(trips):
            raise Bad(f"{where}: {kind}'s critical limit {crit:g} is not under {board['dtb']}'s critical trip of {z} "
                      f"({min(trips):g} degrees): the kernel would power the phone off before the Shell")


def dt_thermal_zones(src, dtb):
    """{zone: its critical trips in degrees} of a board's tree: the
    children of its thermal-zones node and of the references to that
    node's labels (&thermal_zones { ... }, a PMIC's file adding its own);
    None where the kernel tree has no such tree."""
    files = dt_files(src, dtb, missing_ok=True)
    if files is None:
        return None
    nodes = []
    for path in files:
        with open(path) as f:
            nodes += dt_nodes(f.read())
    top = re.compile(r"(?:[A-Za-z_]\w*\s*:\s*)*thermal-zones")
    labels = {lb for n in dt_walk(nodes) if top.fullmatch(n["head"]) for lb in re.findall(r"([A-Za-z_]\w*)\s*:", n["head"])}
    out = {}
    for n in dt_walk(nodes):
        ref = re.fullmatch(r"&(\w+)", n["head"])
        if not top.fullmatch(n["head"]) and not (ref and ref[1] in labels):
            continue
        for z in n["children"]:
            trips = out.setdefault(re.sub(r"^(?:[A-Za-z_]\w*\s*:\s*)*", "", z["head"]), [])
            for trip in dt_walk(z["children"]):
                m = re.search(r"(?:^|;)\s*temperature\s*=\s*<\s*(-?\d+)\s*>", trip["props"])
                if m and dt_strings(trip["props"], "type") == ["critical"]:
                    trips.append(int(m[1]) / 1000)
    return out


def thermal_json(t):
    """sku.json's "thermal" (shell.SKUThermal): the board's [thermal]."""
    out = {}
    if t.get("zones"):
        out["zones"] = {p: t["zones"][p] for p in sorted(t["zones"])}
    limits = {k: t[k] for k in THERMAL_KINDS if k in t}
    if limits:
        out["limits"] = limits
    return out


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
# The USB 3 PHYs a board's tree gives the controller's core (usb3-phy),
# which [usb] does not name: the dwc3 core waits for them as for the
# high-speed one (check_usb_kconfig).
USB3_PHYS = {
    # USB 3 and DisplayPort: phy-qcom-qmp-combo.c
    "qcom,sdm845-qmp-usb3-dp-phy": ("CONFIG_PHY_QCOM_QMP_COMBO",),
    "qcom,sc7280-qmp-usb3-dp-phy": ("CONFIG_PHY_QCOM_QMP_COMBO",),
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


def check_usb_kconfig(ident, board, kconfig=None, src=None):
    """The board's USB device controller and PHY drivers built into its
    machine's kernel (kconfig: the options set, the machine's fragments'
    when None); with a kernel tree (src: kernel_src()'s when None) that has
    the board's tree, also the driver of every PHY the tree gives the
    controller's core (dt_usb_phys): the dwc3 core defers its probe until
    each has probed (devm_phy_get), so a usb3-phy whose driver is a module
    leaves the port dead in the initramfs."""
    u = board.get("usb", {})
    if u.get("device", "none") == "none":
        return
    have = machine_kconfig(board) if kconfig is None else kconfig
    if have is None:
        return
    need = list(USB_DEVICE_CONTROLLERS[u["device"]] + USB_PHYS[u["phy"]])
    why = f"USB device controller {u['device']}, PHY {u['phy']}"
    src = kernel_src() if src is None else src
    phys = dt_usb_phys(src, board["dtb"], u["device"]) if src and "dtb" in board else None
    options = {**USB_PHYS, **USB3_PHYS}
    for name, label, compatibles in phys or []:
        known = [c for c in compatibles if c in options]
        if not known:
            raise Bad(f"{ident}: board {board['id']}: no kernel options known for {board['dtb']}'s {name} {label} "
                      f"({', '.join(compatibles) or 'no compatible'}) of its USB device controller "
                      f"(tools/sku.py USB_PHYS, USB3_PHYS)")
        more = [o for o in options[known[0]] if o not in need]
        if more:
            need += more
            why += f"; {board['dtb']} gives the controller {name} {label} ({known[0]}), which dwc3 waits for"
    missing = [" or ".join(o) if isinstance(o, tuple) else o for o in need
               if not any(have.get(x) == "y" for x in (o if isinstance(o, tuple) else (o,)))]
    if missing:
        raise Bad(f"{ident}: board {board['id']}: its machine's kernel does not build {', '.join(missing)} in "
                  f"({why}; the kernel recipe's fragments, the machine's PHONE_KERNEL_KCONFIG)")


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


# A board's storage ([storage], 43-phone-partitions.md §11): crypt, the
# fscrypt policy flag its user data is encrypted with, by its storage's
# inline encryption engine (§11.2): "iv_ino_lblk_64" for UFS, whose engines
# take 64-bit IVs (the data is laid out alike whether the CPU or the engine
# encrypts it), "iv_ino_lblk_32" for eMMC with an engine. Without crypt
# the data is not encrypted (every board today). Not in sku.json: the
# kernel contract requires fscrypt on tier 1 (PHONE_CRYPT,
# phone-kernel.inc), and the data file systems the build makes, and those
# phone-initramfs makes from partitions.conf's crypt=, take encrypted
# directories, which both flags need stable_inodes for (inode numbers that
# never change: the file system cannot shrink).
STORAGE = ("crypt",)
CRYPT = ("iv_ino_lblk_64", "iv_ino_lblk_32")
CRYPT_EXT4 = "encrypt,stable_inodes"
# What wic's partition.py gives mkfs.ext4 for an empty partition, which
# --mkfs-extraopts replaces.
WIC_EXT4 = "-i 8192"


def check_storage(ident, board):
    b, s = board["id"], board.get("storage", {})
    if not isinstance(s, dict):
        raise Bad(f"{ident}: board {b}: storage is a table")
    for k, v in s.items():
        if k not in STORAGE:
            raise Bad(f"{ident}: board {b} [storage]: unknown {k!r}")
        if k == "crypt" and v not in CRYPT:
            raise Bad(f"{ident}: board {b} [storage]: crypt {v!r} is not one of {', '.join(CRYPT)} "
                      "(43-phone-partitions.md §11.2)")


def nfc_netlink(board):
    """Whether phone-nfcd reaches the board's NFC controller through the
    kernel's NFC subsystem (nfc = "netlink" or "netlink:nfc<n>"): through
    phone-nfcnetlink's socket, which phone-sku enables for it, phone-nfcd's
    own unit staying every board's (no network, no capability)."""
    return str(board.get("nfc", "")).split(":")[0] == "netlink"


def audiod_hal(board):
    """Whether phone-audiod takes the board's cellular calls to the audio
    HAL with no card to set up (call_route = "hal")."""
    return board.get("call_route", "ucm") == "hal"


def audiod_hal_conf(board):
    """phone-audiod.service's drop-in for such a board (AUDIOD_HAL); None
    for every other board."""
    if not audiod_hal(board):
        return None
    return (f"# The board {board['id']}'s cellular calls go through the vendor's audio HAL (tools/sku.py, "
            f"sku/boards/{board['id']}.toml call_route):\n# phone-audiod takes their route to phone-hal-audio, "
            "whose socket its group lets in.\n"
            + "".join(line + "\n" for line in AUDIOD_HAL))


def machine_conf(board, own=False):
    """The board's Yocto machine configuration (path, text): this layer's
    or (unless own) a BSP layer's, its text with the files it requires or
    includes where bitbake reads them (machine_reading); None without a
    machine or with one no layer given has (QEMU's, a BSP layer's left
    out)."""
    read = machine_reading(board, own)
    return None if read is None else (read[0][0], "".join(text for _, text in read))


def machine_reading(board, own=False):
    """The board's Yocto machine file as machine_files reads it, found as
    machine_conf finds it; None where machine_conf is."""
    if "machine" not in board:
        return None
    paths = [p for p in (os.path.join(l, "conf", "machine", board["machine"] + ".conf")
                         for l in ([LAYER] if own else layers())) if os.path.exists(p)]
    if len(paths) > 1:
        raise Bad(f"machine {board['machine']} is in {shown(paths[0])} and {shown(paths[1])}")
    if not paths:
        return None
    return machine_files(paths[0])


# A machine file's require and include lines (bitbake's: one or more
# files, not on a line a backslash continues). oe-core's machine includes
# (the tunes under conf/machine/include/) are in no layer given and set
# nothing read here: a require of one there is left out, as an include of
# a file no layer given has.
MACHINE_INCLUDE = re.compile(r"(require|include)[ \t]+(.+?)[ \t]*$")
OE_MACHINE_INCLUDES = "conf/machine/include/"


def machine_files(path, chain=()):
    """A machine file (path) as bitbake reads it: [(path, text)] in order,
    its text cut after each line requiring or including a file and that
    file's own reading put there, so that what the including file sets
    after the line wins. Each file is found beside the one naming it,
    then in each layer given (BBPATH, layers()' order); a require of one
    in no layer given is refused (but oe-core's, OE_MACHINE_INCLUDES), and
    so is a file requiring or including itself, also through others."""
    chain += (os.path.realpath(path),)
    with open(path) as f:
        lines = f.read().splitlines(keepends=True)
    out, text, continued = [], "", False
    for line in lines:
        text += line if line.endswith("\n") else line + "\n"
        m = None if continued else MACHINE_INCLUDE.match(line)
        continued = line.rstrip("\r\n").endswith("\\")
        if not m:
            continue
        kind = m.group(1)
        for name in m.group(2).split():
            found = [q for q in (os.path.join(d, name) for d in [os.path.dirname(path)] + layers()) if os.path.isfile(q)]
            if not found:
                if kind == "require" and not name.startswith(OE_MACHINE_INCLUDES):
                    raise Bad(f"{shown(path)} requires {name}, which is in no layer given (yocto/meta-phone, "
                              f"{BSP_LAYERS}): what it sets would not be checked")
                continue
            if os.path.realpath(found[0]) in chain:
                loop = chain[chain.index(os.path.realpath(found[0])):]
                raise Bad(f"{shown(path)}: {kind} {name}: a loop ({', '.join(shown(p) for p in loop)}, "
                          f"then {shown(found[0])} again)")
            if text:
                out.append((path, text))
            text = ""
            out += machine_files(found[0], chain)
    if text or not out:
        out.append((path, text))
    return out


# A display's touchscreen ([display] touchscreen, its device tree
# compatible) and what its driver needs in the kernel: built in, the
# touches are there from the start, and under lockdown no module of it has
# to be signed and loaded (phone-lockdown.cfg). A board with a Yocto
# machine of this layer has them =y in its kernel's fragments. QEMU's
# virtual displays name QEMU's device, which the emulator's kernel drives
# with its virtio_input module (phone-qemuarm64.yml installs it).
TOUCHSCREENS = {"syna,rmi4-i2c": ("CONFIG_RMI4_CORE", "CONFIG_RMI4_I2C", "CONFIG_RMI4_F12")}
QEMU_TOUCHSCREENS = ("virtio-multitouch-pci",)


def required_kconfig(conf):
    """What a machine file's PHONE_KERNEL_KCONFIG requires ({CONFIG_X:
    value}): phone-kernel.inc's contract task holds the kernel's .config to
    it before the kernel is compiled."""
    out = {}
    text = re.sub(r"\\\n", " ", conf)
    for m in re.finditer(r'^PHONE_KERNEL_KCONFIG(?::append)?\s*(?:\?\?=|\?=|\+=|\.=|=)\s*"([^"]*)"', text, re.M):
        for item in m.group(1).split():
            if o := re.fullmatch(r"(CONFIG_\w+)=(\S+)", item):
                out[o.group(1)] = o.group(2)
    return out


def machine_kconfig(board):
    """What the configuration fragments of the board's machine's kernel set
    ({CONFIG_X: value, "n" for not set}) and what the machine's
    PHONE_KERNEL_KCONFIG requires over them (machine_settings'); None where
    machine_settings is."""
    read = machine_settings(board)
    return None if read is None else {o: "n" if v is None else v for o, (v, _) in read[0].items()}


CONTRACT = os.path.join(FW, "tools", "kernel-contract.py")


@functools.cache
def contract():
    """tools/kernel-contract.py, for its reading of a kernel's fragments
    (read_fragments), which phone-kernel.inc's contract task holds the
    .config to."""
    spec = importlib.util.spec_from_file_location("kernel_contract", CONTRACT)
    m = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(m)
    return m


def machine_settings(board):
    """What the configuration fragments of the board's machine's kernel
    set, merged in the order its build merges them as the kernel contract
    task reads them (the last fragment setting an option winning), with
    what the machine's PHONE_KERNEL_KCONFIG requires over them (in its
    file and those it requires or includes): ({CONFIG_X: (value, None for
    not set; the fragment's name, or that of the machine's file requiring
    it with PHONE_KERNEL_KCONFIG)}, what was read in that order, for a
    message). The fragments are its recipe's in the layers given, then
    those the BSP layers' appends of it add for the machine (kario-bsp's
    meta-kario-qcm6490 configures oe-core's linux-yocto so); not
    meta-phone's linux-yocto_%.bbappend's, the kario-qcom boards', whose
    phone-qcom.cfg is on a defconfig not read here. A fragment is in a
    directory of kario's its recipe or append puts into FILESEXTRAPATHS
    (fw_extra_paths: kario-bsp's linux-sdm845 takes phone-hardening.cfg
    so), searched first as bitbake does, else beside it (in files/) or
    meta-phone's (phone-kernel.inc adds those). None without a machine,
    and with neither a recipe, an append's fragment nor a requirement."""
    parts = machine_reading(board)
    if not parts:
        return None
    required, setters = {}, []
    for p, text in parts:
        if req := required_kconfig(text):
            required.update({o: (v, p) for o, v in req.items()})
            if p not in setters:
                setters.append(p)
    pn = kernel_provider("".join(text for _, text in parts))
    recipes, appends = kernel_files(pn) if pn else ([], [])
    listed = []
    if recipes:
        with open(recipes[0]) as f:
            listed = [(frag, recipes[0]) for frag in re.findall(r"file://([\w.-]+\.cfg)", f.read())]
    bsp = [a for a in appends if not a.startswith(os.path.join(LAYER, "")) and (not recipes or applies(a, recipes[0]))]
    overrides = machine_overrides(board["machine"], parts[0][0])
    listed += appended_fragments(bsp, overrides)
    if not recipes and not listed and not required:
        return None
    paths, chain = [], []
    for frag, where in listed:
        extra = fw_extra_paths(where, overrides)
        found = [p for p in [os.path.join(FW, e, frag) for e in extra] +
                 [os.path.join(os.path.dirname(where), "files", frag),
                  os.path.join(LAYER, "recipes-kernel", "linux", "files", frag)] if os.path.exists(p)]
        if not found:
            named = f"kario's {', '.join(extra)} (its FILESEXTRAPATHS)" if extra else "a directory of kario's its FILESEXTRAPATHS names"
            raise Bad(f"{shown(where)}: {frag} is neither in {named}, beside it nor meta-phone's")
        paths.append(found[0])
        if chain and chain[-1][0] == where:
            chain[-1][1].append(frag)
        else:
            chain.append((where, [frag]))
    by = " and ".join(f"{os.path.basename(p)}'s" for p in setters or [parts[0][0]]) + " PHONE_KERNEL_KCONFIG"
    settings = contract().read_fragments(paths)
    settings.update({o: (v, f"{os.path.basename(p)}'s PHONE_KERNEL_KCONFIG") for o, (v, p) in required.items()})
    files = "; ".join(f"{shown(w)}: {', '.join(frags)}" for w, frags in chain)
    return settings, f"{files}; then {by}" if files else by


def machine_overrides(machine, path):
    """The overrides a machine's settings take: its name and what its file
    (path) and the files it requires or includes (machine_files) add to
    MACHINEOVERRIDES."""
    out = {machine}
    for _, text in machine_files(path):
        text = re.sub(r"\\\n", " ", text)
        for m in re.finditer(r'^MACHINEOVERRIDES\s*(?:=\.|\.=|\?\?=|\?=|\+=|=)\s*"([^"]*)"', text, re.M):
            out |= {w for w in re.split(r"[:\s]+", m.group(1)) if w and "$" not in w}
    return out


# A recipe or append taking files from the kario checkout meta-phone is
# taken from: meta-phone's layer.conf sets PHONE_FW_SRCDIR to its root.
FW_EXTRA_PATHS = re.compile(r'^FILESEXTRAPATHS:prepend((?::[\w-]+)*)[ \t]*:?=[ \t]*"([^"]*)"', re.M)
FW_SRCDIR = "${PHONE_FW_SRCDIR}/"


def fw_extra_paths(path, overrides):
    """The directories of kario (from its root) a recipe or append (path)
    prepends to FILESEXTRAPATHS as ${PHONE_FW_SRCDIR}/<dir> for a machine
    (overrides: machine_overrides'), the one bitbake searches first (the
    last prepended) first."""
    with open(path) as f:
        text = re.sub(r"\\\n", " ", f.read())
    out = []
    for m in FW_EXTRA_PATHS.finditer(text):
        if all(w in overrides for w in m.group(1).split(":")[1:]):
            out = [d.strip()[len(FW_SRCDIR):] for d in m.group(2).split(":") if d.strip().startswith(FW_SRCDIR)] + out
    return out


# How an append adds to its recipe's SRC_URI: "+=" and ".=" after what is
# there when it is read (the recipe's, an earlier append's), each
# ":append" after all of that, for a machine with the overrides it names
# (none, or each the machine's). An override alone replaces SRC_URI, and
# ":prepend", ":remove" and the plain assignments put a fragment where
# appended_fragments does not follow it.
SRC_URI_SET = re.compile(r'^SRC_URI((?::[\w-]+)*)[ \t]*(\?\?=|\?=|:=|\+=|=\+|\.=|=\.|=)[ \t]*"([^"]*)"', re.M)
SRC_URI_OPS = {"append", "prepend", "remove"}


def appended_fragments(appends, overrides, entry=r"file://([\w.-]+\.cfg)", what="configuration fragments"):
    """The configuration fragments (file://*.cfg; or what entry, a pattern
    of one group, finds: tools/kernel-src.py's patches) the appends of a
    kernel add to its SRC_URI for a machine (overrides:
    machine_overrides'), each (name, the append), in the order bitbake puts
    them; one put another way is refused."""
    added, appended = [], []
    for path in appends:
        with open(path) as f:
            text = re.sub(r"\\\n", " ", f.read())
        for m in SRC_URI_SET.finditer(text):
            frags = re.findall(entry, m.group(3))
            words = m.group(1).split(":")[1:]
            if not frags or any(w not in overrides | SRC_URI_OPS for w in words):
                continue
            if "append" in words and not SRC_URI_OPS & set(words) - {"append"}:
                appended += [(frag, path) for frag in frags]
            elif not words and m.group(2) in ("+=", ".="):
                added += [(frag, path) for frag in frags]
            else:
                raise Bad(f"{shown(path)}: {m.group(0)}: tools/sku.py reads a kernel append's {what} "
                          "only as SRC_URI +=, .= or :append add them")
    return added + appended


def kernel_provider(conf):
    """The recipe a machine file's text names as its kernel
    (PREFERRED_PROVIDER_virtual/kernel; set again, as after a require,
    the last), None without one."""
    found = re.findall(r'^PREFERRED_PROVIDER_virtual/kernel\s*(?:\?\?=|\?=|:=|=)\s*"([^"]+)"', conf, re.M)
    return found[-1] if found else None


def kernel_files(pn):
    """The recipes (.bb) and appends (.bbappend) of pn in the layers given,
    in any recipes-*/*/ (Kario's layers' BBFILES), by any version:
    (recipes, appends)."""
    recipes, appends = [], []
    for layer in layers():
        for path in sorted(glob.glob(os.path.join(layer, "recipes-*", "*", pn + "*.bb*"))):
            stem, ext = os.path.splitext(os.path.basename(path))
            if stem.split("_")[0] == pn and ext in (".bb", ".bbappend"):
                (recipes if ext == ".bb" else appends).append(path)
    return recipes, appends


def required_files(path):
    """path and the files it requires, and they require, each once, found
    as bitbake finds them: beside the file, then in each layer given
    (BBPATH); one in no layer given (oe-core's) is left out."""
    out, todo = [], [path]
    while todo:
        p = todo.pop(0)
        if p in out:
            continue
        out.append(p)
        with open(p) as f:
            names = re.findall(r"^require[ \t]+(\S+)[ \t]*$", f.read(), re.M)
        for name in names:
            found = [q for q in (os.path.join(d, name) for d in [os.path.dirname(p)] + layers()) if os.path.isfile(q)]
            todo += found[:1]
    return out


def applies(append, recipe):
    """Whether bitbake gives the append (a path) to the recipe: the same
    name and version, or a version % matches."""
    a, r = (os.path.splitext(os.path.basename(p))[0] for p in (append, recipe))
    return a == r or ("%" in a and r.startswith(a[:a.index("%")]))


# A machine's kernel gets the kernel contract (24-sku-framework.md §8.7.3,
# §8.10.2) only through phone-kernel.inc: the contract task,
# phone-lockdown.cfg, Kario's module key. A kernel recipe without it is
# built without all three, and nothing in the build says so.
KERNEL_INC = re.compile(r"^require (recipes-kernel/linux/)?phone-kernel\.inc[ \t]*$", re.M)


def check_kernel_recipe(ident, board):
    """The kernel of the board's machine (in a layer given) requires
    phone-kernel.inc: each recipe of it in the layers given, itself,
    through a file it requires or through an append of it; a kernel with
    no recipe there (oe-core's linux-yocto), an append of it there."""
    conf = machine_conf(board)
    if conf is None:
        return
    where = f"{ident}: board {board['id']}: machine {board['machine']} ({shown(conf[0])})"
    pn = kernel_provider(conf[1])
    if pn is None:
        raise Bad(f"{where} names no kernel (PREFERRED_PROVIDER_virtual/kernel): whether it requires "
                  "phone-kernel.inc cannot be checked")
    recipes, appends = kernel_files(pn)

    def carries(paths):
        for f in (f for p in paths for f in required_files(p)):
            with open(f) as fh:
                if KERNEL_INC.search(fh.read()):
                    return True
        return False

    why = ("it would be built without the kernel contract (do_phone_kernel_contract), phone-lockdown.cfg and "
           "Kario's module key")
    for r in recipes:
        if not carries([r] + [a for a in appends if applies(a, r)]):
            raise Bad(f"{where}: its kernel {shown(r)} requires no phone-kernel.inc (\"require "
                      f"recipes-kernel/linux/phone-kernel.inc\" in it, a file it requires or an append of it): {why}")
    if not recipes and not carries(appends):
        raise Bad(f"{where}: no recipe or append of its kernel {pn} in the layers given (yocto/meta-phone, "
                  f"{BSP_LAYERS}) requires phone-kernel.inc: {why}")


def check_keypad_panel_kconfig(ident, board, keypad, display, kconfig=None):
    """The keypad chip's and the panel's drivers built into the board's
    machine's kernel, this layer's or a BSP layer's (kconfig: the options
    set, machine_kconfig's when None; nothing where it is None, as for
    kario-qcom, whose phone-qcom.cfg builds the panel as a module):
    rescue mode's keys and screen come up in the initramfs, which loads no
    module for them. An outer panel's driver may be a module: rescue mode
    loads it (outer_modules)."""
    have = machine_kconfig(board) if kconfig is None else kconfig
    if have is None:
        return
    missing = [o for o in (CHIPS[keypad["chip"]][1], display.get("kconfig")) if o and have.get(o) != "y"]
    if missing:
        raise Bad(f"{ident}: board {board['id']}: its machine's kernel does not build {', '.join(missing)} in "
                  f"(keypad chip {keypad['chip']}, display {display['id']}: rescue mode's keys and screen come up "
                  f"in the initramfs, which loads no module; the kernel recipe's fragments, the machine's "
                  f"PHONE_KERNEL_KCONFIG)")


# What a flip's outer display and lid take in its machine's kernel besides
# the panel's own driver (the display file's kconfig): the drivers of the
# SPI controller the panel is on and of the PWM its VCOM comes from, known
# by their compatibles in the board's tree (another module brings another
# SoC: these grow with it), and gpio-keys for the lid's Hall switch. Built
# in or modules: the root loads them, rescue mode in the initramfs those of
# the display (OUTER_MODULES), and the PWM runs on with the SoC asleep
# either way.
SPI_CONTROLLERS = {"qcom,geni-spi": ("CONFIG_QCOM_GENI_SE", "CONFIG_SPI_QCOM_GENI")}
PWM_CONTROLLERS = {"qcom,pm8350c-pwm": ("CONFIG_PWM", "CONFIG_LEDS_QCOM_LPG")}
LID_KCONFIG = ("CONFIG_KEYBOARD_GPIO",)
# The modules, by their kernel option, of the outer display's panel and of
# the SPI controllers and VCOM PWMs above, as modprobe and their packages
# (kernel-module-<name>) name them: those the machine's kernel builds as
# modules rescue mode loads in the initramfs to say it is on there
# (outer_modules).
OUTER_MODULES = {"CONFIG_QCOM_GENI_SE": "qcom-geni-se", "CONFIG_SPI_QCOM_GENI": "spi-geni-qcom",
                 "CONFIG_LEDS_QCOM_LPG": "leds-qcom-lpg", "CONFIG_TINYDRM_SHARP_MEMORY": "sharp-memory"}


def outer_modules(r):
    """The modules rescue mode loads for the SKU's outer display, in that
    order: of the SPI controllers' and VCOM PWMs' options (all those the
    tables know: which the board's tree takes is known only with a kernel
    tree) and then its panel's, those its machine's kernel builds as
    modules (machine_settings). None without an outer display or for the
    emulator's, whose virtio-gpu is built in. Bad where the machine's
    settings are not read here or an option built as a module has no
    module known (OUTER_MODULES)."""
    if "outer" not in r or r["outer"].get("virtual"):
        return []
    board, o = r["board"], r["outer"]
    read = machine_settings(board)
    if read is None:
        raise Bad(f"{r['sku']['id']}: board {board['id']}: its machine's kernel settings are not read here "
                  f"({BSP_LAYERS}): which of its outer display's drivers rescue mode loads is not known")
    options = [opt for t in (SPI_CONTROLLERS, PWM_CONTROLLERS) for opts in t.values() for opt in opts] + [o["kconfig"]]
    out = []
    for opt in dict.fromkeys(options):
        v, by = read[0].get(opt, (None, None))
        if v != "m":
            continue
        if opt not in OUTER_MODULES:
            raise Bad(f"{r['sku']['id']}: board {board['id']}: {opt}=m in {by}: no module known for it "
                      "(tools/sku.py OUTER_MODULES), which rescue mode loads for the outer display")
        out.append(OUTER_MODULES[opt])
    return out


def outer_conf(r):
    """What rescue mode reads of the SKU's outer display (rescue_outer): its
    DRM driver, its size and the modules to load first; None without
    one."""
    if "outer" not in r:
        return None
    o = r["outer"]
    return (f"# SKU {r['sku']['id']}'s outer display {o['id']}, for rescue mode in phone-initramfs (tools/sku.py, "
            "43-phone-partitions.md §8.4):\n# its DRM driver, its size, and the modules that bring it up, "
            "loaded in that order.\n"
            f"drm_driver={o['drm_driver']}\nsize={o['width']}x{o['height']}\nmodules={' '.join(outer_modules(r))}\n")


def check_outer_kconfig(ident, board, outer, kconfig=None, src=None):
    """A flip's outer display (outer: its display file, None without one)
    and lid ([wiring] lid_gpio) in the board's machine's kernel (kconfig:
    the options set, machine_settings' when None, which the refusal then
    names with the fragment that left an option out; nothing where it is
    None): the panel's driver, gpio-keys and, with a kernel tree that has
    the board's tree (src: kernel_src()'s when None), the drivers of the
    SPI controller and the PWM the [wiring] names, by their compatibles
    there."""
    w = board.get("wiring", {})
    if outer is None and "lid_gpio" not in w:
        return
    read = machine_settings(board) if kconfig is None else ({o: (v, None) for o, v in kconfig.items()}, None)
    if read is None:
        return
    settings, chain = read
    need = [(o, "the lid's gpio-keys") for o in LID_KCONFIG] if "lid_gpio" in w else []
    if outer is not None:
        need.append((outer["kconfig"], f"display {outer['id']}"))
        src = kernel_src() if src is None else src
        files = dt_files(src, board["dtb"], missing_ok=True) if src and "dtb" in board else None
        props = dt_labelled(files)[0] if files else {}
        for key, table, what in (("outer_spi", SPI_CONTROLLERS, "SPI controller"), ("outer_vcom", PWM_CONTROLLERS, "VCOM PWM")):
            if key not in w or not files:
                continue
            label = w[key].split()[0]
            compatibles = re.findall(r'"([^"]*)"', props.get(label, {}).get("compatible", ""))
            known = [c for c in compatibles if c in table]
            if not known:
                raise Bad(f"{ident}: board {board['id']}: no kernel options known for {board['dtb']}'s {label} "
                          f"({', '.join(compatibles) or 'no compatible'}), the outer display's {what} "
                          f"(tools/sku.py SPI_CONTROLLERS, PWM_CONTROLLERS)")
            need += [(o, f"{label}, the outer display's {what}") for o in table[known[0]]]
    missing = []
    for o, why in need:
        v, by = settings.get(o, (None, None))
        if v not in ("y", "m"):
            missing.append(f"{o} ({why}" + (f"; {'not set' if v is None else '=' + v} in {by})" if by else ")"))
    if missing:
        where = (f"its kernel's fragments, the last setting an option winning: {chain}" if chain else
                 "the kernel recipe's fragments, the machine's PHONE_KERNEL_KCONFIG")
        raise Bad(f"{ident}: board {board['id']}: its machine's kernel builds neither in nor as a module "
                  f"{', '.join(missing)} ({where})")


# What a board's video codec ([[part]] of kind video-codec, by its
# driver's source) takes in its machine's kernel: the stateful V4L2
# memory-to-memory driver that decodes a page's H.264 and HEVC for the
# web view (14-tui-route-and-app-framework.md §5), built in or a module
# (the root loads it, with the board's firmware). Another SoC's codec
# brings its driver here.
VIDEO_CODEC_KCONFIG = {
    "drivers/media/platform/qcom/venus/core.c": ("CONFIG_V4L_MEM2MEM_DRIVERS", "CONFIG_VIDEO_QCOM_VENUS"),
    "drivers/media/platform/qcom/iris/iris_probe.c": ("CONFIG_V4L_MEM2MEM_DRIVERS", "CONFIG_VIDEO_QCOM_IRIS"),
}


def check_video_codec_kconfig(ident, board, settings=None):
    """The board's video codecs (its [[part]]s of kind video-codec with a
    driver) in its machine's kernel (settings: {CONFIG_X: value}, else
    machine_settings', which the refusal then names with the fragment that
    left an option out, or for this layer's machine phone-qcom.cfg's;
    nothing where there is none): their drivers' options
    (VIDEO_CODEC_KCONFIG); a driver whose options are not known there is
    refused."""
    codecs = [p for p in board.get("part", []) if "video-codec" in part_kinds(p) and part_drivers(p)]
    if not codecs:
        return
    if settings is not None:
        read = ({o: (v, None) for o, v in settings.items()}, None)
    elif machine_conf(board, own=True) is not None:
        read = ({o: ("y", shown(KCONFIG)) for o in kconfig()}, shown(KCONFIG))
    else:
        read = machine_settings(board)
    if read is None:
        return
    have, chain = read
    missing = []
    for p in codecs:
        known = [d for d in part_drivers(p) if d in VIDEO_CODEC_KCONFIG]
        if not known:
            raise Bad(f"{ident}: board {board['id']}: no kernel options known for its video codec {p['name']} "
                      f"({', '.join(part_drivers(p))}; tools/sku.py VIDEO_CODEC_KCONFIG)")
        for o in VIDEO_CODEC_KCONFIG[known[0]]:
            v, by = have.get(o, (None, None))
            if v not in ("y", "m"):
                missing.append(f"{o} ({p['name']}" + (f"; {'not set' if v is None else '=' + v} in {by})" if by else ")"))
    if missing:
        where = (f"its kernel's fragments, the last setting an option winning: {chain}" if chain else
                 "the kernel recipe's fragments, the machine's PHONE_KERNEL_KCONFIG")
        raise Bad(f"{ident}: board {board['id']}: its machine's kernel builds neither in nor as a module "
                  f"{', '.join(missing)}: a page's H.264 and HEVC would not play ({where})")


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
                  f"(touchscreen {t}; the kernel recipe's fragments, the machine's PHONE_KERNEL_KCONFIG)")


def check_audio(ident, board, conf=None):
    """The board's [audio], its UCM profile (check_ucm) and the machine's
    PHONE_AUDIO_* (conf: (path, text) of one file, the machine's file and
    those it requires or includes when None) equal to it, the last file
    setting one naming it."""
    b, a = board["id"], board.get("audio", {})
    if not isinstance(a, dict):
        raise Bad(f"{ident}: board {b}: audio is a table")
    route = board.get("call_route", "ucm")
    if route not in CALL_ROUTES:
        raise Bad(f"{ident}: board {b}: call_route {route!r} is not one of {', '.join(CALL_ROUTES)}")
    if route == "hal" and a:
        raise Bad(f"{ident}: board {b}: call_route hal is for a board with no card to set up (no [audio]); "
                  "a card's machine passes --hal-call in its own audiod drop-in")
    for k, v in a.items():
        if k == "ucm":
            if not isinstance(v, str) or not UCM_FILE.fullmatch(v):
                raise Bad(f"{ident}: board {b} [audio]: ucm = {v!r} is not a UCM file (a path under ucm2/)")
            if "verb" not in a:
                raise Bad(f"{ident}: board {b} [audio]: ucm needs verb")
            continue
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
        if k == "call_controls":
            if not isinstance(v, list) or not v or not all(isinstance(c, str) and UCM_NAME.fullmatch(c) for c in v):
                raise Bad(f"{ident}: board {b} [audio]: call_controls are the card's mixer controls (names)")
            if "call_verb" not in a:
                raise Bad(f"{ident}: board {b} [audio]: call_controls needs call_verb")
            continue
        if k == "call_mute":
            if not isinstance(v, str) or not UCM_NAME.fullmatch(v):
                raise Bad(f"{ident}: board {b} [audio]: call_mute = {v!r} is not a mixer control of the card (a name)")
            if "call_mic" not in a:
                raise Bad(f"{ident}: board {b} [audio]: call_mute needs call_mic")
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
    parts = [conf] if conf else machine_reading(board)
    check_ucm(ident, board, parts[0] if parts else None)
    if not parts:
        return
    path = parts[0][0]
    by = {}
    for p, text in parts:
        for var, v in re.findall(r'^(PHONE_AUDIO_\w+)\s*\??\??=\s*"([^"]*)"', re.sub(r"\\\n", " ", text), re.M):
            by[var] = (v, p)
    have = {var: v for var, (v, _) in by.items()}
    want = {AUDIO[k]: v for k, v in a.items() if k in AUDIO}
    key = {var: k for k, var in AUDIO.items()}
    if have and not a:
        files = {}
        for var in sorted(by):
            files.setdefault(by[var][1], []).append(var)
        raise Bad(f"{ident}: board {b} has no [audio], " + "; ".join(f"{shown(p)} sets {', '.join(vs)}" for p, vs in files.items())
                  + ": the board file is the source, give it those values")
    for var in sorted(set(have) | set(want)):
        where = shown(by[var][1] if var in by else path)
        if var not in key:
            raise Bad(f"{ident}: {where}: {var} is none of the board's [audio] values ({', '.join(AUDIO.values())})")
        if have.get(var) != want.get(var):
            raise Bad(f"{ident}: board {b} [audio] {key[var]} is {want.get(var)!r}, {where} has {var} = {have.get(var)!r}: "
                      "the board file is the source, make the machine's the same")


def ucm_profile(board):
    """Where a recipe of a layer given installs the board's UCM profile
    ([audio] ucm) from its files/ucm2/; None without ucm or without a layer
    that has it."""
    a = board.get("audio")
    rel = a.get("ucm") if isinstance(a, dict) else None
    if not isinstance(rel, str) or not UCM_FILE.fullmatch(rel):
        return None
    found = sorted(p for layer in layers()
                   for p in glob.glob(os.path.join(glob.escape(layer), "recipes-*", "*", "files", "ucm2", rel)))
    if len(found) > 1:
        raise Bad(f"board {board['id']} [audio]: ucm {rel} is in {shown(found[0])} and {shown(found[1])}: "
                  "one recipe installs a card's profile")
    return found[0] if found else None


def ucm_parse(path):
    """A UCM file as alsa-lib reads its configuration syntax: a list of
    (key, value), the key the tuple of its parts (SectionDevice."Mic" is
    ("SectionDevice", "Mic")), a compound value such a list, a sequence the
    list of its words. Include and If are not followed: a use case or a
    device only they give is not seen."""
    with open(path, encoding="utf-8") as f:
        text = f.read()
    toks, pos = [], 0
    while pos < len(text):
        m = UCM_TOKEN.match(text, pos)
        if m is None:
            raise Bad(f"{shown(path)}: not UCM at {text[pos:pos + 20]!r}")
        pos = m.end()
        if m.group(1) is not None or m.group(2) is not None:
            toks.append(("str", m.group(1) if m.group(1) is not None else m.group(2)))
        elif m.group(3):
            toks.append((m.group(3), m.group(3)))
        elif m.group(4):
            toks.append(("word", m.group(4)))
    i = 0

    def compound(kind, v):
        if kind == "{":
            return block("}")
        if kind == "[":
            return block("]")
        if kind in ("str", "word"):
            return v
        raise Bad(f"{shown(path)}: not UCM: a value expected, {v!r} found")

    def block(end):
        nonlocal i
        out = []
        while True:
            if i == len(toks):
                if end:
                    raise Bad(f"{shown(path)}: not UCM: a {{ or [ is not closed")
                return out
            kind, v = toks[i]
            i += 1
            if kind == end:
                return out
            if kind in ("=", ",", ";"):
                continue
            if end == "]":
                out.append(compound(kind, v))
                continue
            if kind not in ("str", "word"):
                raise Bad(f"{shown(path)}: not UCM: a key expected, {v!r} found")
            key, more = ([v], False) if kind == "str" else ([p for p in v.split(".") if p], v.endswith("."))
            while i < len(toks) and (more and toks[i][0] in ("str", "word") or
                                     toks[i][0] == "word" and toks[i][1].startswith(".")):
                kind, v = toks[i]
                i += 1
                key += [v] if kind == "str" else [p for p in v.split(".") if p]
                more = kind == "word" and v.endswith(".")
            if not key:
                raise Bad(f"{shown(path)}: not UCM: a key expected, {v!r} found")
            while i < len(toks) and toks[i][0] == "=":
                i += 1
            if i == len(toks):
                raise Bad(f"{shown(path)}: not UCM: {'.'.join(key)} has no value")
            kind, v = toks[i]
            i += 1
            out.append((tuple(key), compound(kind, v)))

    return block(None)


def ucm_values(entries, section="Value"):
    """{name: value} of a UCM section's Value (section { … } or
    section.<name> "…")."""
    out = {}
    for k, v in entries:
        if k[0] == section and len(k) == 1 and isinstance(v, list):
            out.update((n[0], x) for n, x in v if len(n) == 1 and isinstance(x, str))
        elif k[0] == section and len(k) == 2 and isinstance(v, str):
            out[k[1]] = v
    return out


def ucm_verbs(path, rel):
    """{use case: {device: {value: what}}} of the UCM profile at path (rel:
    its path under ucm2/): each SectionUseCase's File (under ucm2/ when it
    starts with /, else beside the profile), the SectionDevices in it and
    their values, the use case's (SectionVerb's) and the profile's
    (ValueDefaults) where the device has none, as alsa-lib looks them up."""
    root, out = path[:-len(rel)], {}
    entries = ucm_parse(path)
    defaults = ucm_values(entries, "ValueDefaults")
    for key, body in entries:
        if key[0] != "SectionUseCase":
            continue
        files = [v for k, v in body if k == ("File",)] if len(key) == 2 and isinstance(body, list) else []
        if len(files) != 1 or not isinstance(files[0], str):
            raise Bad(f"{shown(path)}: {'.'.join(key)} names no File")
        f = files[0]
        file = os.path.join(root, f.lstrip("/")) if f.startswith("/") else os.path.join(os.path.dirname(path), f)
        if not os.path.isfile(file):
            raise Bad(f"{shown(path)}: use case {key[1]!r}: its File {f} is not in {shown(root)}")
        sections = ucm_parse(file)
        common = dict(defaults)
        for k, v in sections:
            if k == ("SectionVerb",) and isinstance(v, list):
                common.update(ucm_values(v))
        out[key[1]] = {k[1]: {**common, **ucm_values(v)} for k, v in sections
                       if len(k) == 2 and k[0] == "SectionDevice" and isinstance(v, list)}
    return out


# A mixer control a UCM sequence sets (cset "name='…' value").
UCM_CONTROL = re.compile(r"""\bname=(?:'([^']+)'|"([^"]+)")""")


def ucm_controls(path, rel):
    """The card's mixer controls the UCM profile at path (rel: its path
    under ucm2/) and its use cases' files set, in the order first set; none
    named through a variable."""
    root, files, out = path[:-len(rel)], [path], []
    for key, body in ucm_parse(path):
        if key[0] == "SectionUseCase" and len(key) == 2 and isinstance(body, list):
            files += [os.path.join(root, f.lstrip("/")) if f.startswith("/") else os.path.join(os.path.dirname(path), f)
                      for k, f in body if k == ("File",) and isinstance(f, str)]

    def walk(v):
        if isinstance(v, str):
            out.extend(n for m in UCM_CONTROL.findall(v) for n in m if n and "${" not in n)
        elif isinstance(v, tuple):
            walk(v[1])
        elif isinstance(v, list):
            for x in v:
                walk(x)

    for f in files:
        walk(ucm_parse(f))
    return list(dict.fromkeys(out))


def check_ucm(ident, board, conf):
    """The board's [audio] against its UCM profile where a layer given has
    it (ucm_profile): verb and call_verb are its use cases, device is the
    verb's and earpiece, call_speaker, call_mic the call verb's, each PCM
    is the one its device plays (PlaybackPCM, on ${CardId} or the card's
    number). Given the machine's file (conf), the machine's layers are
    given and one of them installs the profile."""
    b, a = board["id"], board.get("audio", {})
    if "ucm" not in a:
        return
    path = ucm_profile(board)
    if path is None:
        if conf is not None:
            raise Bad(f"{ident}: board {b} [audio] ucm {a['ucm']} is in no layer given, its machine is "
                      f"({shown(conf[0])}): a recipe of the machine's layers installs it from its files/ucm2/")
        return
    verbs, where = ucm_verbs(path, a["ucm"]), shown(path)
    for k in ("verb", "call_verb"):
        if k in a and a[k] not in verbs:
            raise Bad(f"{ident}: board {b} [audio] {k} {a[k]!r} is not a use case of {where} "
                      f"({', '.join(verbs) or 'none'})")
    card = CARD.fullmatch(a["card"]).group(1)
    for k, verb, pcm in (("device", "verb", "pcm"), ("earpiece", "call_verb", "earpiece_pcm"),
                         ("call_speaker", "call_verb", "call_speaker_pcm"), ("call_mic", "call_verb", None)):
        if k not in a:
            continue
        devices = verbs[a[verb]]
        if a[k] not in devices:
            raise Bad(f"{ident}: board {b} [audio] {k} {a[k]!r} is not a device of {a[verb]!r} in {where} "
                      f"({', '.join(devices) or 'none'})")
        if pcm and pcm in a:
            have = devices[a[k]].get("PlaybackPCM")
            m = UCM_PCM.fullmatch(have or "")
            if not m or m.group(1) not in ("${CardId}", card) or m.group(2) != a[pcm].rsplit(",", 1)[1]:
                raise Bad(f"{ident}: board {b} [audio] {pcm} {a[pcm]} is not where {a[verb]!r} plays {a[k]!r} in "
                          f"{where} ({f'PlaybackPCM {have}' if have else 'no PlaybackPCM'})")


def checked_ucm():
    """{board: its UCM profile} of the boards whose [audio] ucm a layer
    given has."""
    out = {}
    for b in names("boards"):
        if path := ucm_profile(load("boards", b)):
            out[b] = path
    return out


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
        if k not in ("layout", "slots", "part", "firmware"):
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
        if role == "reserved" and (name not in RESERVED or ab):
            raise Bad(f"{where}: {name}{'_a, _b' if ab else ''}: a reserved partition is one the bootloader wipes with "
                      f"the data partition by its name ({', '.join(RESERVED)}), not a pair")
        if role == "reserved" and "size" not in q:
            raise Bad(f"{where}: {name}: reserved, its size is what the table keeps for it (size = <bytes>)")
        for layout in LAYOUTS:
            if never(name) and part_action(role, layout, p["slots"], avb_checker(board))[0] in ("write", "erase"):
                raise Bad(f"{where}: {name} holds what no flash may write (a phone's own data, the bootloader's or "
                          f"the firmware's): it cannot be the {role}")
    if "root" in roles and not roles["root"].get("ab"):
        raise Bad(f"{where}: the root is an A/B pair (ab = true)")
    if "reserved" in roles and "data" not in roles:
        raise Bad(f"{where}: {roles['reserved']['name']} is reserved, wiped with the data partition: none")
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
    check_firmware_parts(where, p)
    have = layouts(p)
    if p.get("layout") not in have:
        raise Bad(f"{where}: layout {p.get('layout')!r} is not one this board's partitions allow ({', '.join(have) or 'none'})")


# [partitions] firmware (24-sku-framework.md §8.1, 39-oneplus-6t.md §10):
# where the phone keeps its coprocessors' firmware, which phone-initramfs
# links into the kernel's firmware path at boot in an image built without
# it (PHONE_FIRMWARE_PARTS, fw-parts). Each source: a partition of the
# table no flash writes (firmware or android; the slot started's where it
# is a pair), the directory in it, the directory under /lib/firmware its
# files go into (the device tree's firmware-name's; "." for /lib/firmware
# itself) and, optionally, the files it takes alone (a split image's
# segments come with its .mdt). In order: of two files of one name the
# first source's is taken, and an image whose root file system has files
# in the first source's directory, which is not ".", carries the firmware
# itself.
FIRMWARE_PART_KEYS = {"part", "dir", "into", "files"}
FIRMWARE_PART_ROLES = ("firmware", "android")


def check_firmware_parts(where, p):
    """The board's [partitions] firmware (FIRMWARE_PART_KEYS)."""
    fw = p.get("firmware")
    if fw is None:
        return
    if not isinstance(fw, list) or not fw or not all(isinstance(s, dict) for s in fw):
        raise Bad(f"{where}: firmware is a list of {{ part, dir, into[, files] }} tables")
    roles = {q.get("name"): q.get("role") for q in p.get("part", [])}
    seen = set()
    for i, s in enumerate(fw):
        for k in s:
            if k not in FIRMWARE_PART_KEYS:
                raise Bad(f"{where}: firmware: unknown {k!r} in {s}")
        name = s.get("part")
        if not isinstance(name, str) or roles.get(name) not in FIRMWARE_PART_ROLES:
            raise Bad(f"{where}: firmware: part {name!r} is not a partition of the table with the role "
                      f"{' or '.join(FIRMWARE_PART_ROLES)} (one no flash writes)")
        for k in ("dir", "into"):
            if k == "into" and s.get(k) == "." and i:
                continue
            if not isinstance(s.get(k), str) or not FIRMWARE_DIR.fullmatch(s[k]):
                raise Bad(f"{where}: firmware: {name}: {k} {s.get(k)!r} is a directory below where it starts "
                          "(no leading or trailing /, no part starting with .)"
                          + ("; the first source's into is not \".\": an image with files there carries the firmware"
                             if k == "into" and s.get(k) == "." else ""))
        files = s.get("files", [])
        if (not isinstance(files, list) or "files" in s and not files
                or not all(isinstance(f, str) and FIRMWARE_FILE.fullmatch(f) for f in files)):
            raise Bad(f"{where}: firmware: {name}: files {files!r} is a list of file names, not empty where given")
        if (name, s["dir"], s["into"]) in seen:
            raise Bad(f"{where}: firmware: {name}'s {s['dir']} into {s['into']} twice")
        seen.add((name, s["dir"], s["into"]))


def firmware_conf(board):
    """What phone-initramfs reads of where the board keeps its coprocessors'
    firmware (/etc/phone/firmware.conf, from [partitions] firmware): a line
    per source in order, "firmware=<partition> <ab|single> <dir> <into>
    [<file>...]", ab where the partition is a pair. phone-sku installs it
    only in an image built without the firmware (PHONE_FIRMWARE_PARTS).
    Empty for a board without sources."""
    p = board.get("partitions") or {}
    if not p.get("firmware"):
        return ""
    ab = {q["name"]: q.get("ab", False) for q in p["part"]}
    return (f"# The board {board['id']}'s coprocessor firmware in its own partitions "
            f"(tools/sku.py, sku/boards/{board['id']}.toml).\n"
            + "".join(" ".join([f"firmware={s['part']}", "ab" if ab[s['part']] else "single", s["dir"], s["into"],
                                *s.get("files", [])]) + "\n" for s in p["firmware"]))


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
    vbmeta, its pairs' names (the chain the initramfs checks again), the
    keys that start rescue mode (rescue_keys=, phone-rescue's names; empty
    for none), and the board's [storage] crypt (crypt=, only where it has
    one: the data partition the initramfs makes anew takes encrypted
    directories). Where the board has partitions of the phone's own (role
    efs), first what a backup takes (backup=: those, then both slots' boot
    and dtbo), the only partitions phone.backup=read serves
    (backup-read, 39-oneplus-6t.md §3.5). Empty without [partitions]: the
    initramfs then takes the emulator's disk's names and keys, and makes no
    data partition on such a board (it mounts root= read-write)."""
    p = board.get("partitions")
    if not p:
        return ""
    roles = {q["role"]: q["name"] for q in p["part"]}
    sup, _ = super_parts(board)
    avb = ""
    if avb_checker(board) == "bootloader":
        avb = "avb=bootloader\n" + "".join(f"{role}={roles[role]}\n" for role in ("vbmeta", "vbmeta_system") if role in roles)
    crypt = board.get("storage", {}).get("crypt")
    backup = [n for role in ("efs", "boot", "dtbo") for n in part_names(board, role)] if "efs" in roles else []
    return (f"# The board {board['id']}'s partitions by role (tools/sku.py, sku/boards/{board['id']}.toml).\n"
            + (f"backup={' '.join(backup)}\n" if backup else "")
            + f"slots={p['slots']}\nroot={roles.get('root', '')}\ndata={roles.get('data', '')}\nstate={roles.get('state', '')}\n"
            + (f"super={sup['name']}\n" if sup else "") + avb + f"rescue_keys={' '.join(rescue_names(board))}\n"
            + (f"crypt={crypt}\n" if crypt else ""))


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


def wks_sizes():
    """The emulator's A/B disk (phone-ab.wks.in): the bytes of each
    partition it gives a size (--fixed-size or --size, in MiB unless K or
    G follows)."""
    out = {}
    with open(WKS) as f:
        for line in f:
            name = re.search(r"--part-name (\S+)", line)
            size = re.search(r"--(?:fixed-)?size (\d+)([KMG]?)\b", line)
            if name and size:
                out[name.group(1)] = int(size.group(1)) << {"K": 10, "G": 30}.get(size.group(2), 20)
    return out


def part_size(board, role):
    """The bytes of the board's partition of a role, one slot's for a
    pair: its size in [partitions], or the emulator's A/B disk's for a
    board held to that disk (check_partition_files); None where neither
    gives it."""
    p = board["partitions"]
    q = next((q for q in p["part"] if q["role"] == role), None)
    if q is None:
        return None
    if "size" in q:
        return q["size"]
    if p["slots"] == "state" and not super_parts(board)[0]:
        return wks_sizes().get(part_names(board, role)[0])
    return None


def mib(n):
    """n bytes as the checks' messages give them."""
    return f"{n / (1 << 20):g} MiB"


def check_rauc_room(ident, board):
    """Where RAUC keeps its block hash indexes (system.conf's
    data-directory) and its status (statusfile), 25-system-update.md §1.
    The indexes of a full root slot (RAUC_INDEXES) fit in the partition
    the data directory is on, with the state partition's own room
    (STATE_ROOM) where that is the state partition; a partition whose
    size neither the board nor the emulator's disk gives is not checked.
    RAUC's status is on the state partition where there is one: an install
    fails where RAUC cannot write it, and the data partition may be full
    or not mount."""
    p = board.get("partitions")
    if not p:
        return
    conf = os.path.join(RAUC_DIR, "system.conf" if p["slots"] == "state" else "system-abl.conf.in")
    with open(conf) as f:
        keys = dict(re.findall(r"^(data-directory|statusfile)=(\S+)$", f.read(), re.M))
    state = any(q["role"] == "state" for q in p["part"])

    def on(path):
        if state and (path + "/").startswith("/var/lib/slots/"):
            return "state"
        return "data" if path.startswith("/var/lib/") else None

    where = f"{ident}: board {board['id']}: {os.path.relpath(conf, FW)}"
    data_dir = keys.get("data-directory", "")
    if not on(data_dir):
        raise Bad(f"{where}: data-directory {data_dir or '(none)'}: RAUC's block hash indexes go on the state partition "
                  "(/var/lib/slots) or the data partition (/var/lib)")
    status = keys.get("statusfile", data_dir + "/central.raucs")
    if state and on(status) != "state":
        raise Bad(f"{where}: RAUC's status {status} is not on the state partition (statusfile under /var/lib/slots): "
                  "an install fails where RAUC cannot write it, and the data partition may be full or not mount")
    root = part_size(board, "root")
    for role in ("state", "data"):
        have, needs = part_size(board, role), []
        if role == "state" and state:
            needs.append((STATE_ROOM, f"its own {mib(STATE_ROOM)}"))
        if role == on(data_dir) and root:
            index = root // RAUC_INDEX_SHARE
            needs.append((RAUC_INDEXES * index, f"RAUC's block hash indexes (data-directory {data_dir}): {RAUC_INDEXES} of "
                          f"{mib(index)}, 1/{RAUC_INDEX_SHARE} of a full {mib(root)} root slot (both slots' and, while "
                          "RAUC installs, the target's old one)"))
        need = sum(n for n, _ in needs)
        if have and need > have:
            raise Bad(f"{where}: the {role} partition ({mib(have)}) has no room for {' and '.join(w for _, w in needs)}: "
                      f"{mib(need)} in all")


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
KARIO_ROLES = ("boot", "dtbo", "root", "data", "state", "super", "vbmeta", "vbmeta_system", "reserved")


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
    if r.get("web_min") is not None:
        out["web_min_mb"] = r["web_min"]
    if r["gpu_render"]:
        out["gpu_render"] = r["gpu_render"]
    if is_phone(board):
        # The panel as drawn (shell.SKU's width, height, scale, width_mm,
        # height_mm): the Shell lays pages out for it and tells the renderer.
        out["width"], out["height"] = phone_screen(sku["id"], display, r["rotate"])
        out["scale"] = display["scale"]
        out["width_mm"], out["height_mm"] = phone_screen_mm(display, r["rotate"])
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
    if "torch" in leds:
        out.setdefault("leds", {})["torch"] = {"name": leds["torch"]}
    for k in ("backlight", "keyboard_backlight", "light_sensor"):
        if k in board:
            out[k] = board[k]
    if board.get("sensors", "iio") != "iio":
        out["sensors"] = board["sensors"]
    if board.get("camera", "libcamera") != "libcamera":
        out["camera"] = board["camera"]
    # A proximity sensor the board names as a part: the Shell reads it in a
    # call to tell the ear from a hand (shell/callprox.go).
    if any("proximity" in part_kinds(p) for p in board.get("part", [])):
        out["proximity"] = True
    if "proximity_near" in board:
        out["proximity_near"] = board["proximity_near"]
    # An accelerometer among the board's parts, read through IIO (a
    # sensor program serves none, 24-sku-framework.md §8.6.1), or the
    # emulator's simulated one: which way up the phone is held, its steps
    # and lift to wake (shell/accel.go).
    if board.get("accelerometer", "none") != "none":
        out["accelerometer"] = board["accelerometer"]
    elif board.get("sensors", "iio") == "iio" and any("accelerometer" in part_kinds(p) for p in board.get("part", [])):
        out["accelerometer"] = "iio"
    if board.get("fingerprint", "none") != "none":
        out["fingerprint"] = board["fingerprint"]
    if fingerprint_at(r["keypad"]):
        out["fingerprint_at"] = fingerprint_at(r["keypad"])
    # Virtual boards (the emulator) never suspend: their RTC wakes them, but
    # the resume hangs in QEMU's xHCI, and none of their keys wakes them
    # (docs/28-battery.md §5).
    if board.get("suspend", not board.get("virtual")):
        out["suspend"] = True
    if board.get("power_key"):
        out["power_key"] = True
    if board.get("nfc"):
        out["nfc"] = board["nfc"]
    if board.get("nfc_ese"):
        out["nfc_ese"] = board["nfc_ese"]
    if board.get("gnss"):
        out["gnss"] = board["gnss"]
    if "modem_modes" in board:
        out["modem_modes"] = modem_modes(board)
    if board.get("audio"):
        out["audio"] = {k: board["audio"][k] for k in AUDIO if k in board["audio"]}
        for k in ("call_controls", "call_mute"):
            if k in board["audio"]:
                out["audio"][k] = board["audio"][k]
    if "rtc" in board:
        out["rtc"] = rtc(board)
    if "thermal" in board:
        out["thermal"] = thermal_json(board["thermal"])
    if usb(board)["host"]:
        out["usb"] = {k: v for k, v in usb(board).items() if k in USB and v != ""}
    if "battery" in sku:
        out["battery"] = {k: sku["battery"][k] for k in sorted(sku["battery"])}
    out["factory"] = factory_json(r)
    return out


def boardprobe_json(r):
    """phone-boardprobe's plan (boardprobe/plan.go, 46-qcm6490-checklist.md
    §1.5), its share/phone/boardprobe.json: what the board, its display,
    keypad and keys files say the running board has, which the probe looks
    for in the device tree and sysfs. overlay: the labels the SKU's overlay
    adds; keys: each key pressed once in its keys mode, on a USB keyboard
    (the emulator's) by the code a PC keyboard reports for it (keys.toml's
    [pc]); switches: the input devices the board's kernel makes, not the
    emulator's lid, which the selftest makes; audio's controls: the board's
    and those its UCM profile sets, where a layer given has it."""
    sku, board, keypad, display = r["sku"], r["board"], r["keypad"], r["display"]
    table, inp, w = keys(), board.get("input", {}), board.get("wiring", {})
    module = not board.get("virtual") and not is_phone(board)
    out = {"sku": sku["id"], "board": board["id"], "name": board["name"], "modem": board.get("modem", "sim")}
    if board.get("virtual"):
        out["virtual"] = True
    if is_phone(board):
        out["compatible"] = board["compatible"]
    if "dtb" in board:
        out["dtb"] = board["dtb"]
    if module:
        out["overlay"] = ["sku_panel_in"] + (["sku_outer"] if "outer" in r else []) + (["sku_lid"] if "lid_gpio" in w else [])
    out["parts"] = [{"kind": part_kinds(p), "name": p["name"], "bus": p["bus"],
                     **{k: p[k] for k in ("compatible", "on", "address", "facing") if k in p},
                     "drivers": part_drivers(p)} for p in board.get("part", [])]
    if module:
        out["keypad"] = {"chip": keypad["chip"], "compatible": CHIPS[keypad["chip"]][0], "bus": w["keypad_bus"],
                         "address": keypad["address"], "codes": sorted({table[k][1] for k in keypad["matrix"].values()})}
    elif "keymap" in board:
        out["keypad"] = {"chip": keypad["chip"], "codes": sorted(int(c) for c in board["keymap"])}
    pc = pc_keys() if keypad.get("chip") == "usb" else {}
    out["keys"] = []
    for k in factory_json(r)["keys"]:
        code, shift = pc.get(k, (table[k][1], False))
        out["keys"].append({"key": k, "code": code, **({"shift": True} if shift else {})})
    if inp.get("buttons"):
        out["buttons"] = inp["buttons"]
    lid = None if board.get("virtual") else inp.get("lid")
    switches = {k: v for k, v in (("lid", lid), ("sound", sound_switch(board))) if v}
    if switches:
        out["switches"] = switches
    out["display"] = {"width": display["width"], "height": display["height"]}
    compat = display.get("compatible") or ([display["panel"]] if display.get("panel") else [])
    if compat:
        out["display"]["compatible"] = compat
    if display.get("touchscreen"):
        out["display"]["touchscreen"] = display["touchscreen"]
    if "outer" in r:
        o = r["outer"]
        out["outer"] = {"width": o["width"], "height": o["height"], "drm_driver": o["drm_driver"]}
        if o.get("compatible"):
            out["outer"]["compatible"] = o["compatible"]
    for k in ("backlight", "light_sensor"):
        if k in board:
            out[k] = board[k]
    leds = {k: board["leds"][k] for k in ("notify", "torch") if k in board.get("leds", {})}
    if "keyboard_backlight" in board:
        leds["keyboard"] = board["keyboard_backlight"]
    if leds:
        out["leds"] = leds
    if "firmware" in board:
        out["firmware"] = {"dir": board["firmware"]["dir"], "files": dict(board["firmware"]["files"])}
    a = board.get("audio", {})
    if a:
        audio = {k: a[k] for k in ("card", "verb") if k in a}
        pcms = list(dict.fromkeys(a[k] for k in ("pcm", "earpiece_pcm", "call_speaker_pcm") if k in a))
        controls = a.get("quiet_controls", []) + a.get("call_controls", []) + ([a["call_mute"]] if "call_mute" in a else [])
        path = ucm_profile(board)
        if path:
            controls += ucm_controls(path, a["ucm"])
        if pcms:
            audio["pcms"] = pcms
        if controls:
            audio["controls"] = list(dict.fromkeys(controls))
        out["audio"] = audio
    u = usb(board)
    out["usb"] = {k: u[k] for k in ("host", "device", "phy", "controller") if u.get(k)}
    out["rtc"] = {"read_only": rtc(board)["read_only"]}
    if "watchdog" in board:
        out["watchdog"] = {k: board["watchdog"][k] for k in ("max_timeout", "runtime", "pretimeout") if k in board["watchdog"]}
    for k in ("nfc", "nfc_ese"):
        if board.get(k):
            out[k] = board[k]
    if board.get("suspend", not board.get("virtual")):
        out["suspend"] = True
    if board.get("unverified"):
        out["unverified"] = board["unverified"]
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


def firmware_overlay(r):
    """Each node of [firmware] pointed at its file in the board's
    directory; "" without one."""
    fw = r["board"].get("firmware")
    if not fw:
        return ""
    return "".join(f'\n&{label} {{\n\tfirmware-name = "{fw["dir"]}/{name}";\n}};\n' for label, name in fw["files"].items())


def overlay(r):
    """The displays and the keypad as a device tree overlay on the board's
    tree, with the firmware its coprocessors load ([firmware])."""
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
{outer_overlay(r)}{lid_overlay(r)}{firmware_overlay(r)}"""


def no_machine(r):
    if is_phone(r["board"]) and "machine" not in r["board"]:
        raise Bad(f"{r['sku']['id']}: board {r['board']['id']} is a whole phone without a Yocto machine yet: "
                  "tools/phone-chroot/kario-phone.sh runs the image's root file system on it (24-sku-framework.md §6.2)")


def conf(r):
    """The SKU's sku.conf: local.conf requires it where kas writes
    yocto/kas/sku.yml's zzz-sku, after every other kas file's lines but
    product.yml's. Its MACHINE beats the MACHINE ??= kas writes for the
    kas files' machine:."""
    no_machine(r)
    sku, board, display = r["sku"], r["board"], r["display"]
    lines = [f'MACHINE = "{board["machine"]}"', f'PHONE_SKU = "{sku["id"]}"']
    if board.get("virtual"):
        touch = f" -device {display['touchscreen']}" if display.get("touchscreen") else ""
        # The outer display as a second virtio-gpu device of its own size,
        # a DRM device of its own as on the phone. Without EDID: QEMU's EDID
        # gives a mode under 200 lines a vertical sync of 0 lines, Linux drops
        # it and the connector prefers 5120x2160; without EDID the driver
        # prefers the size QEMU reports. Its id is what the rescue test
        # dumps it by (yocto/qemu-rescue.py).
        outer = f" -device virtio-gpu-pci,xres={r['outer']['width']},yres={r['outer']['height']},edid=off,id=outer" if "outer" in r else ""
        lines.append(f'QB_GRAPHICS:forcevariable = "-device virtio-gpu-pci,xres={display["width"]},yres={display["height"]}{touch}{outer}"')
        lines.append(f'QB_MEM:forcevariable = "-m {r["memory"]}"')
    elif not is_phone(board):
        lines.append(f'PHONE_SKU_DTB = "{board["dtb"]}"')
    if "outer" in r:
        lines.append(f'PHONE_IMAGE_PACKAGES:append = " {OUTER_FONT}"')
        # phone-sku fetches and installs outer.conf by it (gen writes it
        # for these SKUs only); phone-initramfs takes that and the modules
        # it loads, for rescue mode on the outer display.
        lines.append('PHONE_SKU_OUTER = "1"')
        lines.append(f'PHONE_INITRAMFS_OUTER = "{" ".join(["phone-sku-outer"] + ["kernel-module-" + m for m in outer_modules(r)])}"')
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
        # phone-sku enables phone-fw's phone-nfcnetlink.socket by it.
        lines.append('PHONE_SKU_NFC_NETLINK = "1"')
    if audiod_hal(board):
        # phone-sku fetches and installs audiod-hal.conf by it, likewise.
        lines.append('PHONE_SKU_AUDIOD_HAL = "1"')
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
    if crypt := board.get("storage", {}).get("crypt"):
        # The kernel contract's fscrypt (phone-kernel.inc); the features on
        # the root image (all of the data partition in the userdata layout,
        # nothing to the read-only root of the A/B one) and on the A/B
        # disk's data partition (phone-ab.wks.in).
        lines += [f'PHONE_CRYPT = "{crypt}"', f'EXTRA_IMAGECMD:ext4:append:pn-phone-image = " -O {CRYPT_EXT4}"',
                  f"PHONE_DATA_WKS = \"--mkfs-extraopts '{WIC_EXT4} -O {CRYPT_EXT4}'\""]
    return f"# Generated by tools/sku.py for SKU {sku['id']}; do not edit.\n" + "".join(l + "\n" for l in lines)


def kas_extra(sku):
    """The kas files a SKU's images take between its kas file (kas_file)
    and yocto/kas/sku.yml, from its sku/skus file: the web view's for a
    web SKU (check_web)."""
    return [WEBVIEW] if sku.get("web", False) else []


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


def kas_file(board, built=None):
    """The kas file a board's images build with: the one its kas names (a
    file whose machine the SKU's sku.conf names: the QCM6490 phones'), else
    the one whose machine: is the board's (built: kas_machines(); QEMU's,
    the 6T's), else QEMU's, whose distribution yocto/meta-phone's own
    machines (kario-qcom) build with."""
    if board.get("kas"):
        return os.path.join(KAS_DIR, board["kas"])
    built = kas_machines() if built is None else built
    return built.get(board.get("machine"), os.path.join(KAS_DIR, "phone-qemuarm64.yml"))


def check_kas(ident, board):
    """kas: the file of yocto/kas that builds a board whose machine no kas
    file names (make yocto-build takes it, tools/sku.py kasfile)."""
    k = board.get("kas")
    if k is None:
        return
    where = f"{ident}: board {board['id']}"
    if not isinstance(k, str) or not re.fullmatch(r"[\w-]+\.yml", k) or not os.path.isfile(os.path.join(KAS_DIR, k)):
        raise Bad(f"{where}: kas {k!r} is not a file of yocto/kas")
    if board.get("virtual") or "machine" not in board:
        raise Bad(f"{where}: kas is the build of a board with a machine of its own")
    with open(os.path.join(KAS_DIR, k)) as f:
        m = re.search(r"^machine:\s*(\S+)", f.read(), re.M)
    if m and m.group(1) != board["machine"]:
        raise Bad(f"{where}: kas {k} builds machine {m.group(1)}, the board's is {board['machine']}")


@functools.cache
def kario_bsp():
    """scripts/kario-bsp.py, which knows the kas files that pin kario-bsp.
    No bytecode of it in scripts/: yocto-src's tarball takes the tree."""
    spec = importlib.util.spec_from_file_location("kario_bsp", os.path.join(FW, "scripts", "kario-bsp.py"))
    m = importlib.util.module_from_spec(spec)
    dont, sys.dont_write_bytecode = sys.dont_write_bytecode, True
    try:
        spec.loader.exec_module(m)
    finally:
        sys.dont_write_bytecode = dont
    return m


def bsp_kas(board, built=None):
    """The kas file a board's images build with (kas_file; built:
    kas_machines()) where its machine is kario-bsp's: that file pins
    kario-bsp, the machine is neither this layer's nor QEMU's, and one of
    this tree's boards builds it so (the 6T's, the QCM6490 phones'). None
    for any other board: a product's own machine, in its private layer,
    is the product's to give, whichever kas file it builds with."""
    if board.get("virtual") or "machine" not in board:
        return None
    path, pinned = kas_file(board, built), kario_bsp().pinned(KAS_DIR)
    if path not in pinned or machine_conf(board, own=True) is not None:
        return None
    ours = (load("boards", b) for b in names("boards", own=True))
    return path if any(b.get("machine") == board["machine"] and not b.get("virtual") and kas_file(b, built) in pinned
                       for b in ours) else None


def given_machine(board, built=None):
    """machine_conf(board), refusing a board whose machine this tree's kas
    files (built: kas_machines()) build, or kario-bsp's (bsp_kas), and no
    layer given has: its checks would not run, and gen would write files
    without what its layers give (its UCM profile's controls), others than
    with them."""
    conf = machine_conf(board)
    built = kas_machines() if built is None else built
    kas = None if conf is not None or board.get("virtual") else built.get(board.get("machine")) or bsp_kas(board, built)
    if kas:
        raise Bad(f"board {board['id']}: machine {board['machine']} ({shown(kas)}) is in no layer given, so its checks "
                  f"would not run and gen's files would lack what its layers give: give its BSP layers in {BSP_LAYERS} "
                  f"(the Makefile gives kario-bsp's: make bsp-fetch, which make sku-gen runs first for such a SKU, "
                  f"or KARIO_BSP=<a checkout of kario-bsp>)")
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


def machine_shown(path):
    """A machine file as check lists it: with the other files its reading
    has (machine_files)."""
    more = list(dict.fromkeys(p for p, _ in machine_files(path)))[1:]
    return shown(path) + (f" with {', '.join(shown(p) for p in more)}" if more else "")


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


def tree_note(*args):
    """tools/phone-chroot/tree-note.sh's note (args: its)."""
    note = os.path.join(FW, "tools", "phone-chroot", "tree-note.sh")
    return subprocess.run(["sh", note, *args], capture_output=True, text=True, check=True).stdout


def kas_scalar(value):
    """A kas file's plain value: quotes and a comment off; None for null."""
    value = re.sub(r"\s+#.*$", "", value).strip()
    if len(value) >= 2 and value[0] == value[-1] and value[0] in "\"'":
        value = value[1:-1]
    return None if value in ("", "null", "~") else value


def kas_parts(path):
    """What source_note reads of a kas file, in the block YAML kas files
    are written in: its includes (a path, or {"repo": ..., "file": ...})
    and its repos ({name: {key: value}} of each one's own keys, None for
    one left empty or null). A repository written on its line ({...}) is
    refused: it would be read as none."""
    includes, repos, stack = [], {}, []
    with open(path) as f:
        for line in f:
            text = line.rstrip()
            if not text.strip() or text.lstrip().startswith("#"):
                continue
            indent, item = len(text) - len(text.lstrip(" ")), text.strip()
            listed = item.startswith("- ")
            while stack and (stack[-1][0] > indent or stack[-1][0] == indent and (not listed or stack[-1][1] == "-")):
                stack.pop()
            keys = [k for _, k in stack]
            if listed:
                if keys == ["header", "includes"]:
                    m = re.fullmatch(r"(repo|file):\s*(.*)", item[2:])
                    includes.append({m[1]: kas_scalar(m[2])} if m else kas_scalar(item[2:]))
                stack.append((indent, "-"))
                continue
            key, _, value = item.partition(":")
            key = key.strip()
            if keys == ["header", "includes", "-"] and isinstance(includes[-1], dict):
                includes[-1][key] = kas_scalar(value)
            elif keys == ["repos"]:
                if kas_scalar(value) is not None:
                    raise Bad(f"{path}: repos.{key}: {value.strip()!r} is not read here: give its keys on lines of their own")
                repos[key] = None
            elif len(keys) == 2 and keys[0] == "repos":
                repos[keys[1]] = {**(repos[keys[1]] or {}), key: kas_scalar(value)}
            stack.append((indent, key))
    return includes, repos


def repo_root(d):
    """The checkout d is in, as kas finds a kas file's repository: d where
    it is in none."""
    r = subprocess.run(["git", "-C", d, "rev-parse", "--show-toplevel"], capture_output=True, text=True)
    return r.stdout.strip() if r.returncode == 0 and r.stdout.strip() else d


def kas_mounts(args, top, work):
    """[(path in kas-container, path here)] of its mounts, the longest
    first: its own (the top repository at /repo, the work directory at
    /work) and those of args, the Makefile's KASMOUNTS (-v here:there[:options])."""
    out, words = [("/repo", top), ("/work", work)], shlex.split(args or "")
    for i, w in enumerate(words):
        spec = words[i + 1] if w in ("-v", "--volume") and i + 1 < len(words) else w[2:] if w.startswith("-v") and len(w) > 2 \
            else w.split("=", 1)[1] if w.startswith("--volume=") else None
        if spec and spec.count(":") >= 1 and spec.split(":")[1].startswith("/"):
            here, there = spec.split(":")[:2]
            out.append((there.rstrip("/") or "/", here))
    return sorted((m for m in out if m[1]), key=lambda m: -len(m[0]))


def kas_repos(files, mounts="", work=None):
    """The repositories a build's kas files name (files: the chain kas is
    given, every one in the first's repository, the top one), with their
    includes, merged as kas merges them: {name: {key: value}} in the order
    kas meets them, an include before the file naming it, a later file's
    keys over an earlier's (a null one, or a repository left empty, drops
    what came before); and a {name: directory here} of those taken from a
    checkout (no url): its path, in kas-container (mounts: kas_mounts'
    args) or under the work directory where relative, else the top
    repository. Not read: a file that is not there when gen runs (SRC=git's
    overlay, written after it; none names a repository), an include in a
    repository kas fetches."""
    top = repo_root(os.path.dirname(os.path.abspath(files[0])))
    mapped = kas_mounts(mounts, top, work and os.path.abspath(work))
    repos, seen = {}, set()

    def where(name, r):
        if name == "kario":
            return FW
        path = (r or {}).get("path")
        if (r or {}).get("url"):
            return None
        if path is None:
            return top
        if not path.startswith("/"):
            return os.path.join(os.path.abspath(work or "."), path)
        for there, here in mapped:
            if path == there or path.startswith(there.rstrip("/") + "/"):
                return here + path[len(there.rstrip("/")):]
        return path

    def merge(old, new):
        return {**old, **new} if isinstance(old, dict) and isinstance(new, dict) else new

    def read(path, root):
        path = os.path.normpath(path)
        if path in seen or not os.path.isfile(path):
            return
        seen.add(path)
        includes, own = kas_parts(path)
        for inc in includes:
            if isinstance(inc, str):
                read(os.path.join(root, inc), root)
            elif inc.get("file"):
                name = inc.get("repo")
                d = root if name is None else where(name, merge(repos.get(name), own.get(name)))
                if d:
                    read(os.path.join(d, inc["file"]), d)
        for name, r in own.items():
            repos[name] = merge(repos.get(name), r)

    for f in files:
        read(os.path.abspath(f), top)
    return repos, {name: where(name, r) for name, r in repos.items() if not (r or {}).get("url")}


def repos_note(files, mounts="", work=None):
    """source_note's lines for the repositories other than kario's that a
    build's kas files name (kas_repos): one each, "<name>: <commit>,
    pinned (<url>)" for one kas fetches at a commit (the URL without
    credentials), "<name>: no commit pinned (...)" for one it fetches at a
    branch or tag, and tree-note.sh's of a checkout (its commit, and its
    changes as kario's)."""
    repos, dirs = kas_repos(files, mounts, work)
    out = []
    for name, r in repos.items():
        r = r or {}
        if name == "kario":
            continue
        if name in dirs:
            out.append(f"{name}: " + tree_note("-C", dirs[name]))
            continue
        url = re.sub(r"^([\w+.-]+://)[^/@]*@", r"\1", r["url"])
        if r.get("commit"):
            out.append(f"{name}: {r['commit']}, pinned ({url})\n")
        else:
            ref = f"tag {r['tag']}" if r.get("tag") else f"branch {r['branch']}" if r.get("branch") else "its default branch"
            out.append(f"{name}: no commit pinned ({url}, {ref})\n")
    return "".join(out)


def source_note(rev=None, kas=None, mounts="", work=None):
    """What the image is built from, its share/phone/source.txt: this tree's
    commit and changes, or the commit rev names (SRC=git); then a line for
    each other repository of the build's kas files (kas: the chain
    make yocto-build gives kas; mounts, work: repos_note's)."""
    return tree_note(*([rev] if rev else [])) + (repos_note(kas, mounts, work) if kas else "")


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


def gen(ident, work, rev=None, kas=None, mounts=""):
    """The SKU's files into the Yocto work directory work (WORK_FILES,
    WORK_CONF) and build/sku/<ident>/ here; kas, mounts: source_note's."""
    r = resolve(ident)
    no_machine(r)
    given_machine(r["board"])
    out = os.path.join(OUT, ident)
    files = {
        "sku.json": json.dumps(sku_json(r), ensure_ascii=False, indent=2) + "\n",
        "profile.json": profile_json(r),
        "partitions.conf": partitions_conf(r["board"]),
        "firmware.conf": firmware_conf(r["board"]),
        "watchdog.conf": watchdog_conf(r["board"]),
        "boardprobe.json": json.dumps(boardprobe_json(r), ensure_ascii=False, indent=2) + "\n",
    }
    if not r["board"].get("virtual") and not is_phone(r["board"]):
        files["overlay.dts"] = overlay(r)
    if audiod_hal(r["board"]):
        files["audiod-hal.conf"] = audiod_hal_conf(r["board"])
    if "outer" in r:
        files["outer.conf"] = outer_conf(r)
    dst = os.path.join(work, WORK_FILES)
    for d in (dst, out, STALE[0]):
        shutil.rmtree(d, ignore_errors=True)
    if os.path.exists(STALE[1]):
        os.remove(STALE[1])
    for name, text in files.items():
        write(os.path.join(out, name), text)
        write(os.path.join(dst, name), text)
    note = source_note(rev, kas, mounts, work)
    write(os.path.join(dst, "source.txt"), note)
    write(os.path.join(dst, "image-date.txt"), image_date(note))
    write(os.path.join(out, "sku.conf"), conf(r))
    write(os.path.join(work, WORK_CONF), conf(r))
    print(f"SKU {ident}: {r['board']['name']}, {r['display']['name']}, {r['keypad']['name']}, "
          f"{r['device']}, {r['memory']} MB -> {os.path.relpath(out, FW)}, {os.path.join(work, 'build')}")


def sha256(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for block in iter(lambda: f.read(1 << 20), b""):
            h.update(block)
    return h.hexdigest()


def abl_check(efi, elf, key, bsp):
    """kario-bsp's scripts/abl_check.py --built (bsp: its checkout) on a
    build's LinuxLoader.efi and Kario's ABL, which the deploy names
    abl-unsigned.elf and the script reads as abl.elf: its last line. Bad
    when it refuses them, an AVB public key built into the ABL other than
    key's among its reasons."""
    script = os.path.join(bsp, "scripts", "abl_check.py")
    for path, what in ((key, "AVB public key"), (script, "scripts/abl_check.py in kario-bsp")):
        if not os.path.isfile(path):
            raise Bad(f"no {what}: {path}")
    with tempfile.TemporaryDirectory() as d:
        os.symlink(os.path.abspath(efi), os.path.join(d, "LinuxLoader.efi"))
        os.symlink(os.path.abspath(elf), os.path.join(d, "abl.elf"))
        r = subprocess.run([sys.executable, script, "--built", d, "--key", key], capture_output=True, text=True)
    said = (r.stdout + r.stderr).strip().splitlines()
    if r.returncode != 0:
        raise Bad("; ".join(said) or f"{script} exited {r.returncode}")
    return said[-1] if said else "abl-check passed"


def package(ident, images, key=None, bsp=None):
    """The firmware package: the kernel, the device tree, the root file
    system and the SKU, with a manifest of their hashes (images: the
    build's deploy/images). A board with a partition table: the images its
    A/B layout writes, by the names tools/factorypkg.py gives them (the
    boot image with the SKU's tree in it, vbmeta, vbmeta_system, the sparse
    super), the SKU's tree, and Kario's ABL unsigned where its bootloader
    checks vbmeta (the product's private side signs it), with the build's
    LinuxLoader.efi when the deploy has it: the AVB key built into the ABL
    is found there (kario-bsp's abl_check.py --built), abl.elf's volume
    is compressed. With key (the build's AVB public key; make sku's), that
    check runs first (abl_check, bsp: kario-bsp's checkout, default
    build/kario-bsp), and an ABL it refuses leaves no package; a deploy
    without LinuxLoader.efi (a kario-bsp whose abl-kario deploys none) is
    said and packed unchecked. Without key the caller checks the ABL
    (tools/productcheck.py's abl)."""
    r = resolve(ident)
    no_machine(r)
    board, machine = r["board"], r["board"]["machine"]
    if is_phone(board):
        raise Bad(f"{ident}: a whole phone has no firmware package: its build's boot and userdata images are "
                  f"flashed as they are ({board.get('flash', 'no flash script yet')})")
    deploy = os.path.join(images, machine)
    image = f"phone-image-{machine}.rootfs"
    if board.get("partitions"):
        roles = {q["role"] for q in board["partitions"]["part"]}
        want = {"boot.img": f"{image}.abboot", "vbmeta.img": f"{image}.vbmeta"}
        if "vbmeta_system" in roles and avb_checker(board) == "bootloader":
            want["vbmeta_system.img"] = f"{image}.vbmeta_system"
        if super_parts(board)[0]:
            want["super.img"] = f"{image}.super.sparse"
        else:
            want["system.img"] = f"{image}.ext4.verity"
        want["sku.dtb"] = f"phone-sku-{ident}.dtb"
        if avb_checker(board) == "bootloader":
            want["abl-unsigned.elf"] = "abl-unsigned.elf"
            if os.path.exists(os.path.join(deploy, "LinuxLoader.efi")):
                want["LinuxLoader.efi"] = "LinuxLoader.efi"
    else:
        # The kernel carries phone-initramfs, which mounts the root file system.
        kernel = "Image" if board.get("virtual") else "Image.gz"
        want = {"rootfs.ext4": f"{image}.ext4", kernel: f"{kernel}-initramfs-{machine}.bin"}
        if not board.get("virtual"):
            want["sku.dtb"] = f"phone-sku-{ident}.dtb"
    paths = {name: os.path.realpath(os.path.join(deploy, src)) for name, src in want.items()}
    for name, path in paths.items():
        if not os.path.exists(path):
            raise Bad(f"{ident}: {want[name]} is not in {deploy} (built for this SKU?)")
    out = os.path.join(OUT, ident, "firmware")
    shutil.rmtree(out, ignore_errors=True)
    abl = None
    if "abl-unsigned.elf" in want and key is not None:
        if "LinuxLoader.efi" not in want:
            abl = (f"not checked: no LinuxLoader.efi in {deploy} (a kario-bsp whose abl-kario deploys none), "
                   f"in which the key built into the ABL is found")
        else:
            bsp = bsp or os.path.join(FW, "build", "kario-bsp")
            try:
                abl = f"{abl_check(paths['LinuxLoader.efi'], paths['abl-unsigned.elf'], key, bsp)} (key {key})"
            except Bad as e:
                raise Bad(f"{ident}: no firmware package: Kario's ABL in {deploy} does not pass kario-bsp's check "
                          f"against the AVB key {key}: {e}") from None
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
    if abl:
        print(f"the AVB key built into Kario's ABL for {ident}: {abl}")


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
            outer = []
            for s in names("skus"):
                r = resolve(s)
                if not r["board"].get("virtual") and not is_phone(r["board"]):
                    overlay(r)
                    read = machine_settings(r["board"]) if "outer" in r else None
                    if read:
                        v, by = read[0][r["outer"]["kconfig"]]
                        outer.append(f"{s} ({r['outer']['id']}: {r['outer']['kconfig']}={v} in {by})")
            machines = checked_machines()
            src = kernel_src()
            print(f"{len(names('skus'))} SKUs check out" + (f" against the kernel tree {src}" if src else
                  "; no kernel tree (PHONE_KERNEL_SRC): device tree labels, part drivers and wake GPIOs not checked"))
            print("machine files checked (phone-kernel.inc, keypad and panel, outer display and lid, touchscreen, USB device, "
                  "[audio], ims, slots): " +
                  (", ".join(f"{m} ({machine_shown(p)})" for m, p in sorted(machines.items())) or "none"))
            print("outer displays checked in their machine's kernel (built in or a module): " + (", ".join(outer) or "none"))
            print("UCM profiles checked ([audio] ucm): " +
                  (", ".join(f"{b} ({shown(p)})" for b, p in sorted(checked_ucm().items())) or "none"))
            for b, path in zip(xmls[1::3], xmls[2::3]):
                board = load("boards", b)
                check_boot(b, board)
                check_partitions(b, board)
                n = check_partition_xml(b, board, path)
                print(f"board {b}: {shown(path)} has its {n} partitions, Kario's on one LUN with the data partition")
        elif (argv[:1] == ["gen"] and len(argv) >= 4 and len(argv) % 2 == 0 and "--work" in argv[2::2] and
              len(set(argv[2::2])) == len(argv[2::2]) and set(argv[2::2]) <= {"--work", "--rev", "--kas", "--mounts"}):
            opts = dict(zip(argv[2::2], argv[3::2]))
            kas = [f for f in opts.get("--kas", "").split(":") if f]
            gen(argv[1], opts["--work"], opts.get("--rev"), kas or None, opts.get("--mounts", ""))
        elif len(argv) == 3 and argv[0] == "files":
            print(f"SKU {argv[1]}: {', '.join(files(argv[1], argv[2]))} -> {argv[2]}")
        elif len(argv) == 2 and argv[0] == "boardprobe":
            r = resolve(argv[1])
            given_machine(r["board"])
            print(json.dumps(boardprobe_json(r), ensure_ascii=False, indent=2))
        elif len(argv) == 2 and argv[0] == "bsp":
            if path := bsp_kas(load("boards", load("skus", argv[1])["board"])):
                print(os.path.relpath(path, FW))
        elif (argv[:1] == ["package"] and len(argv) in (3, 5, 7) and
              sorted(argv[3::2]) in ([], ["--key"], ["--bsp"], ["--bsp", "--key"])):
            opts = dict(zip(argv[3::2], argv[4::2]))
            package(argv[1], argv[2], opts.get("--key"), opts.get("--bsp"))
        elif len(argv) == 2 and argv[0] == "kasfile":
            print(os.path.relpath(kas_file(load("boards", load("skus", argv[1])["board"])), FW))
        elif len(argv) == 2 and argv[0] == "kasextra":
            print(":".join(kas_extra(load("skus", argv[1]))))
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
            print(f"# {argv[1]}: kind, bus[@I2C address], compatible, mainline driver, part")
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
