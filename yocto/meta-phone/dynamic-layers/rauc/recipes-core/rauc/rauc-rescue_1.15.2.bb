# RAUC for rescue mode in phone-initramfs (phone-ota's rescue,
# 43-phone-partitions.md §8.4): the same release as the system's, with its
# patches (rauc-patches.inc), built without its D-Bus service, so `rauc
# install` runs in the initramfs, which has no D-Bus, and told the slot it
# boots from (--override-boot-slot). It installs a bundle file only: no
# streaming, no network. The system's
# system.conf and keyring (rauc-conf) check the bundle's signature as the
# running system does.
require recipes-core/rauc/rauc.inc
require recipes-core/rauc/rauc-1.15.2.inc
require rauc-patches.inc
SUMMARY = "RAUC without its service, for phone-initramfs's rescue mode"
LICENSE = "LGPL-2.1-or-later"
LIC_FILES_CHKSUM = "file://COPYING;md5=4bf661c1e3793e55c8d1051bc5e0ae21"

S = "${UNPACKDIR}/rauc-${PV}"
PACKAGECONFIG = "nocreate"

# One program, named apart from the system's rauc; the rest of the install
# (units, D-Bus files) is the service's.
do_install() {
	install -d ${D}${bindir}
	install -m 0755 ${B}/rauc ${D}${bindir}/rauc-rescue
}
FILES:${PN} = "${bindir}/rauc-rescue"
