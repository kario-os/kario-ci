# The Android common kernel android12-5.10, the oldest GKI branch (no
# Landlock, no cgroup.kill), as the emulator's kernel: a vendor's GKI
# kernel as Kario builds it (24-sku-framework.md §8.10.5), the tree as
# published with gki_defconfig, phone-kernel.inc's fragments and the
# contract's tier 2, plus what QEMU's virt machine needs (gki-qemu.cfg)
# and its sound card's driver from 5.15.
SUMMARY = "Android common kernel android12-5.10 for the emulator"
LICENSE = "GPL-2.0-only"
LIC_FILES_CHKSUM = "file://COPYING;md5=6bc538ed5bd9a7fc9398086aedcd7e46"

KBRANCH = "android12-5.10"
SRC_URI = "git://android.googlesource.com/kernel/common;protocol=https;branch=${KBRANCH};name=machine"
# The branch's head on 2026-12-11 (5.10.272).
SRCREV_machine = "0beac9cddc472e40ec52687ba35337c00f9061b7"
# One commit: the repository holds every Android branch's history.
BB_GIT_SHALLOW = "1"
LINUX_VERSION = "5.10.272"
PV = "${LINUX_VERSION}+git"

require recipes-kernel/linux/phone-kernel.inc
PHONE_KERNEL_TIER = "2"
SRC_URI += "file://gki-qemu.cfg \
            file://gki-android12-5.10.cfg \
            file://0001-ALSA-virtio-the-virtio-sound-driver-of-Linux-5.15.patch"
# GKI's hardware tag-based KASAN, which does nothing on a processor
# without MTE (QEMU's Cortex-A57): where Kconfig dropped it, KASAN would
# fall back to its generic mode and make the emulator several times
# slower. The sound card is the backport's.
PHONE_KERNEL_KCONFIG:append = " CONFIG_KASAN_HW_TAGS=y CONFIG_SND_VIRTIO=y"

KBUILD_DEFCONFIG = "gki_defconfig"
KCONFIG_MODE = "alldefconfig"
COMPATIBLE_MACHINE = "qemuarm64"
# The module signing tools and the GCC plugins, as linux-yocto's.
DEPENDS += "openssl-native util-linux-native gmp-native libmpc-native"

inherit kernel kernel-yocto
