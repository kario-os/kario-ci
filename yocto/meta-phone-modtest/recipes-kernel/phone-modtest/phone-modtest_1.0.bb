SUMMARY = "phone-modtest: an out-of-tree kernel module, signed by phone-module.bbclass"
LICENSE = "GPL-2.0-only"
LIC_FILES_CHKSUM = "file://${COMMON_LICENSE_DIR}/GPL-2.0-only;md5=801f80980d171dd6425610833a22dbe6"

inherit phone-module

SRC_URI = "file://Makefile file://phone-modtest.c"
S = "${UNPACKDIR}"
