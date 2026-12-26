FILESEXTRAPATHS:prepend := "${THISDIR}/files:"

# No iwctl: it needs readline, which is GPLv3; the shell speaks D-Bus.
PACKAGECONFIG:remove = "client"

# iwd configures the addresses itself (DHCP as a station, a DHCP server as
# an access point); systemd-networkd keeps off the Wi-Fi interfaces. Its
# place for the kernel's OOM killer, its restart after it ends (docs/17
# §5.6), and Kario's state out of its reach (docs/17 §5.7).
SRC_URI += "file://main.conf file://05-kario-wlan.network file://iwd.service.d/phone-oom.conf \
    file://iwd.service.d/phone-restart.conf file://iwd.service.d/phone-paths.conf"

do_install:append() {
	install -d ${D}${sysconfdir}/iwd
	install -m 0644 ${UNPACKDIR}/main.conf ${D}${sysconfdir}/iwd/main.conf
	install -d ${D}${systemd_unitdir}/network
	install -m 0644 ${UNPACKDIR}/05-kario-wlan.network ${D}${systemd_unitdir}/network/05-kario-wlan.network
	install -d ${D}${systemd_system_unitdir}/iwd.service.d
	install -m 0644 ${UNPACKDIR}/iwd.service.d/phone-oom.conf ${D}${systemd_system_unitdir}/iwd.service.d/phone-oom.conf
	install -m 0644 ${UNPACKDIR}/iwd.service.d/phone-restart.conf ${D}${systemd_system_unitdir}/iwd.service.d/phone-restart.conf
	install -m 0644 ${UNPACKDIR}/iwd.service.d/phone-paths.conf ${D}${systemd_system_unitdir}/iwd.service.d/phone-paths.conf
}

FILES:${PN} += "${sysconfdir}/iwd/main.conf ${systemd_unitdir}/network/05-kario-wlan.network ${systemd_system_unitdir}/iwd.service.d"

# iwd's faults on the Shell's paths (ours): the BSS objects of a station's
# networks outlived the station (the device powered off) with their data
# freed, and the Shell's GetManagedObjects read them (0001); a
# GetDiagnostics (the Shell's Wi-Fi bar) answered after the station
# disconnected, as forgetting the network it is on does, read a NULL BSS
# and killed iwd (0002).
SRC_URI += "file://0001-station-Unregister-the-BSS-objects-when-the-station-goes.patch \
    file://0002-station-GetDiagnostics-answered-after-the-station-disconnected.patch"

# The emulator: iwd leaves the third simulated radio to the selftest's
# hostapd (its 802.1X access point), and systemd-networkd the radios'
# monitor.
SRC_URI:append:qemuarm64 = " file://phone-hwsim.conf file://05-kario-hwsim.network"

do_install:append:qemuarm64() {
	install -d ${D}${systemd_system_unitdir}/iwd.service.d
	install -m 0644 ${UNPACKDIR}/phone-hwsim.conf ${D}${systemd_system_unitdir}/iwd.service.d/phone-hwsim.conf
	install -d ${D}${systemd_unitdir}/network
	install -m 0644 ${UNPACKDIR}/05-kario-hwsim.network ${D}${systemd_unitdir}/network/05-kario-hwsim.network
}

FILES:${PN}:append:qemuarm64 = " ${systemd_system_unitdir}/iwd.service.d ${systemd_unitdir}/network/05-kario-hwsim.network"
