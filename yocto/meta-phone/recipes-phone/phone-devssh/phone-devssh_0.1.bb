SUMMARY = "phone-devssh: SSH for the developer account on the trusted USB cable (user image)"
DESCRIPTION = "dropbear for the developer account alone (docs/27-usb-typec.md §4.2): never root, \
never a password, the keys the person holding the phone allowed, on the cable's address only. \
The Shell starts phone-devssh@IFNAME.service in developer mode with a computer trusted; \
dropbear's own units, which listen on every address, are masked."
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://${COMMON_LICENSE_DIR}/Apache-2.0;md5=89aea4e17d99a7cacdbeed46a0096b10"

SRC_URI = "file://phone-devssh@.service"
S = "${UNPACKDIR}"

inherit allarch

do_install() {
    install -d ${D}${systemd_system_unitdir} ${D}${sysconfdir}/systemd/system
    install -m 0644 ${S}/phone-devssh@.service ${D}${systemd_system_unitdir}/
    ln -sf /dev/null ${D}${sysconfdir}/systemd/system/dropbear.socket
    ln -sf /dev/null ${D}${sysconfdir}/systemd/system/dropbear@.service
}

FILES:${PN} = "${systemd_system_unitdir}/phone-devssh@.service \
               ${sysconfdir}/systemd/system/dropbear.socket ${sysconfdir}/systemd/system/dropbear@.service"
RDEPENDS:${PN} = "dropbear"
