SUMMARY = "phone-telephonyd: calls, SMS and network status for the shell (C++23)"
DESCRIPTION = "Telephony daemon behind the shell's tel.* and sms.* capabilities. \
Two backends: the simulated baseband and ModemManager (D-Bus, through sd-bus); \
the SKU's sku.json (phone-sku) picks one."
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://${PHONE_KARIO_LICENSE};md5=89aea4e17d99a7cacdbeed46a0096b10"

# telephonyd/: the tarball `make yocto-src` packs (with the LICENSE), or the
# commit (phone-src.bbclass).
SRC_URI = "${@phone_src(d, 'file://phone-telephonyd-src.tar.gz')} \
           file://phone-telephonyd.service \
           file://org.freedesktop.ModemManager1.conf \
           file://phone-modem-restart.path \
           file://phone-modem-restart.service \
           file://81voltd.service.d/phone-ims-bearers.conf \
          "
S = "${@phone_dir(d, 'telephonyd', 'telephonyd')}"

DEPENDS = "systemd"

inherit cmake pkgconfig systemd phone-src useradd

EXTRA_OECMAKE = "-DTEL_MODEMMANAGER=ON"

# telephonyd's user and the group of its socket, which phone-smsd,
# phone-nfcd and phone-audiod join (docs/17 §5.8: the services' numbers
# are fixed, 9800-9899).
USERADD_PACKAGES = "${PN}"
GROUPADD_PARAM:${PN} = "--system --gid 9802 phone-telephonyd"
USERADD_PARAM:${PN} = "--system --uid 9802 --gid 9802 --home-dir / --no-create-home --shell /bin/false phone-telephonyd"

# Who may call ModemManager on the system bus: root and telephonyd. A
# package of its own, which ModemManager's bbappend puts in place of the
# policy it comes with (anyone may control it) and which telephonyd
# brings to the emulator too, where yocto/qemu-servicepaths.sh tries it.
PACKAGES =+ "${PN}-mm-policy"
FILES:${PN}-mm-policy = "${datadir}/dbus-1/system.d/org.freedesktop.ModemManager1.conf"
RDEPENDS:${PN} += "${PN}-mm-policy"

do_install:append() {
    install -d ${D}${systemd_system_unitdir}
    install -m 0644 ${UNPACKDIR}/phone-telephonyd.service ${D}${systemd_system_unitdir}/
    install -m 0644 ${UNPACKDIR}/phone-modem-restart.path ${UNPACKDIR}/phone-modem-restart.service ${D}${systemd_system_unitdir}/
    install -d ${D}${systemd_system_unitdir}/81voltd.service.d
    install -m 0644 ${UNPACKDIR}/81voltd.service.d/phone-ims-bearers.conf ${D}${systemd_system_unitdir}/81voltd.service.d/phone-ims-bearers.conf
    install -d ${D}${datadir}/dbus-1/system.d
    install -m 0644 ${UNPACKDIR}/org.freedesktop.ModemManager1.conf ${D}${datadir}/dbus-1/system.d/
}

# The simulated network's operator, messages and USSD menus, and the
# carriers' APNs (data, not code).
FILES:${PN} += "${datadir}/phone/sim-network.json ${datadir}/phone/apns.json"
# The restart of a modem held offline, which telephonyd asks root for, and
# the drop-in that has 81voltd's unit (kario-bsp's boards) delete the IMS
# bearers 81voltd left; on a board without 81voltd it changes nothing.
FILES:${PN} += "${systemd_system_unitdir}/phone-modem-restart.service ${systemd_system_unitdir}/81voltd.service.d"

SYSTEMD_SERVICE:${PN} = "phone-telephonyd.service phone-modem-restart.path"
