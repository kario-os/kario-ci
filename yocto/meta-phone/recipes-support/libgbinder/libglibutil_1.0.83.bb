SUMMARY = "libglibutil: GLib utilities libgbinder is built on"
DESCRIPTION = "Sailfish OS's small GLib helpers (logging, idle pools, weak references), \
which libgbinder needs. Neither poky nor meta-openembedded has a recipe for it."
HOMEPAGE = "https://github.com/sailfishos/libglibutil"
LICENSE = "BSD-3-Clause"
LIC_FILES_CHKSUM = "file://LICENSE;md5=84b6ba729d0490a306a608778fb69982"

SRC_URI = "git://github.com/sailfishos/libglibutil.git;protocol=https;branch=master"
SRCREV = "fa82adf84ba308626c4389c6e5b95bb4c12ce1d6"

DEPENDS = "glib-2.0"

inherit pkgconfig

# Its own Makefile: LIBDIR goes into the .pc file; Yocto strips and splits
# the debug information itself (an already stripped library fails QA).
EXTRA_OEMAKE = "LIBDIR=${libdir} KEEP_SYMBOLS=1"

do_compile() {
    oe_runmake release pkgconfig
}

do_install() {
    oe_runmake DESTDIR=${D} install-dev
}
