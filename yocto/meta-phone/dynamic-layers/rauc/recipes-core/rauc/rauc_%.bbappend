FILESEXTRAPATHS:prepend := "${THISDIR}/files:"

require rauc-patches.inc

# rauc.service at a low CPU and I/O priority (files/phone-priority.conf):
# updates install in the background (the shell's automatic updates). And
# the network block device a streamed install reads its bundle through is
# not probed by udev (files/59-rauc-nbd.rules). A build before 2026-12-14
# left RAUC's data directory in /var/lib/slots: it goes as rauc.service
# starts, its status kept (files/phone-olddir.conf, files/rauc-olddir).
SRC_URI += "file://phone-priority.conf file://59-rauc-nbd.rules file://phone-olddir.conf file://rauc-olddir"

# RAUC's D-Bus policy lets anyone on the system bus control it (mark a
# slot bad or the other one active, install a bundle): every service's
# user and the developer account could take the phone back to the
# release before. files/de.pengutronix.rauc.conf takes its place: root
# alone (docs/17 §5.8). The build stops if RAUC's ever says otherwise:
# what it lets in is to be looked at again.
SRC_URI += "file://de.pengutronix.rauc.conf"

do_install:append() {
	grep -q 'This config allows anyone to control rauc' ${D}${datadir}/dbus-1/system.d/de.pengutronix.rauc.conf || \
		bbfatal "RAUC's D-Bus policy is not the one letting anyone in that files/de.pengutronix.rauc.conf replaces"
	install -m 0644 ${UNPACKDIR}/de.pengutronix.rauc.conf ${D}${datadir}/dbus-1/system.d/de.pengutronix.rauc.conf
	install -d ${D}${systemd_system_unitdir}/rauc.service.d
	install -m 0644 ${UNPACKDIR}/phone-priority.conf ${D}${systemd_system_unitdir}/rauc.service.d/phone-priority.conf
	install -m 0644 ${UNPACKDIR}/phone-olddir.conf ${D}${systemd_system_unitdir}/rauc.service.d/phone-olddir.conf
	install -d ${D}${nonarch_libdir}/phone
	install -m 0755 ${UNPACKDIR}/rauc-olddir ${D}${nonarch_libdir}/phone/rauc-olddir
	install -d ${D}${nonarch_base_libdir}/udev/rules.d
	install -m 0644 ${UNPACKDIR}/59-rauc-nbd.rules ${D}${nonarch_base_libdir}/udev/rules.d/59-rauc-nbd.rules
}

FILES:${PN}-service += "${systemd_system_unitdir}/rauc.service.d ${nonarch_libdir}/phone/rauc-olddir"
FILES:${PN} += "${nonarch_base_libdir}/udev/rules.d/59-rauc-nbd.rules"
