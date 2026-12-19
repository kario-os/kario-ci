FILESEXTRAPATHS:prepend := "${THISDIR}/files:"

# logind leaves the keys and the lid switch to the Shell (phone-logind.conf);
# a service's stop waits 10 s, not 90 s, and no service leaves a core file
# (phone-system.conf); the journal's files stay at 8M (phone-journald.conf).
# Each after oe-core's own drop-ins (00-systemd-conf.conf, 01- on QEMU), so
# it wins.
SRC_URI += "file://phone-logind.conf file://phone-system.conf file://phone-journald.conf"

do_install:append() {
	install -D -m0644 ${UNPACKDIR}/phone-logind.conf ${D}${systemd_unitdir}/logind.conf.d/50-phone.conf
	install -D -m0644 ${UNPACKDIR}/phone-system.conf ${D}${systemd_unitdir}/system.conf.d/50-phone.conf
	install -D -m0644 ${UNPACKDIR}/phone-journald.conf ${D}${systemd_unitdir}/journald.conf.d/50-phone.conf
}

# The kernel hardening baseline's sysctls (phone-hardening.conf, applied by
# systemd-sysctl at boot), the emulator's alone until the owner chooses
# how the phones get them (24-sku-framework.md §8.10.8).
SRC_URI:append:qemuarm64 = " file://phone-hardening.conf"
do_install:append:qemuarm64() {
	install -D -m0644 ${UNPACKDIR}/phone-hardening.conf ${D}${nonarch_libdir}/sysctl.d/50-phone-hardening.conf
}
FILES:${PN}:append:qemuarm64 = " ${nonarch_libdir}/sysctl.d/"
