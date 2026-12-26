SUMMARY = "libgbinder: binder IPC from GLib programs, without Android's libbinder"
DESCRIPTION = "Speaks the binder protocols of Android's AIDL and HIDL services (the \
servicemanager's and the RPC header of each Android release) on any binder device. \
The HAL host's fake vendor service and Kario's client library are built on it \
(phone-halhost, 24-sku-framework.md section 8.10.4)."
HOMEPAGE = "https://github.com/mer-hybris/libgbinder"
LICENSE = "BSD-3-Clause"
LIC_FILES_CHKSUM = "file://LICENSE;md5=6b4103b77e6fa766a75a1c2c3ba715c8"

SRC_URI = "git://github.com/mer-hybris/libgbinder.git;protocol=https;branch=master"
SRCREV = "75bb35c210f705a8ecd767f341d6dfae5ed529b9"

DEPENDS = "glib-2.0 libglibutil"

inherit pkgconfig

EXTRA_OEMAKE = "LIBDIR=${libdir} KEEP_SYMBOLS=1"

do_compile() {
    oe_runmake release pkgconfig
}

do_install() {
    oe_runmake DESTDIR=${D} install-dev
}
