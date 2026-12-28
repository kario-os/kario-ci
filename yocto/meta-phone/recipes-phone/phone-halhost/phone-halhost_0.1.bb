SUMMARY = "phone-halhost: the HAL host, vendor HAL services on a binder of their own"
DESCRIPTION = "The servicemanager of the HAL host's own binderfs instance, the client \
library Kario's services reach vendor HAL services with (libkariohal, on libgbinder), \
the bridge Kario's Go programs use it through, the sensors HAL's bridge to Kario's \
sensor protocol, fake HAL services (an echo, sensors) for the tests \
(24-sku-framework.md section 8.10.4), the radio relay from a vendor's radio HAL to \
telephonyd and a fake radio HAL for the tests (section 8.9), the bridge from \
phone-audiod to the audio HAL that takes a cellular call's route and a fake audio \
HAL for the tests (section 8.10.4). Only the emulator's image takes it for now."
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://${PHONE_KARIO_LICENSE};md5=89aea4e17d99a7cacdbeed46a0096b10"

# halhost/: the tarball `make yocto-src` packs (with the LICENSE), or the
# commit (phone-src.bbclass).
SRC_URI = "${@phone_src(d, 'file://phone-halhost-src.tar.gz')} \
           file://dev-binderfs.mount \
           file://phone-hal-servicemanager.service \
           file://phone-hal-fake.service \
           file://phone-hal-bridge.service \
           file://phone-hal-radio.socket \
           file://phone-hal-radio.service \
           file://phone-hal-fakeradio.service \
           file://phone-hal-sensors.service \
           file://phone-hal-fake-sensors.service \
           file://phone-hal-audio.service \
           file://phone-hal-fake-audio.service \
           file://phone-halhost-tmpfiles.conf \
          "
S = "${@phone_dir(d, 'halhost', 'halhost')}"

DEPENDS = "libgbinder glib-2.0"

inherit cmake pkgconfig systemd phone-src useradd

EXTRA_OECMAKE = "-DHAL_GBINDER=ON"

# The services' users (docs/17 §5.8), one each with a group of its own name
# and number (phone-fw's numbers go on), and phone-hal, the group the
# binderfs device is given to, which each of them and every client of the
# HAL host's binder joins (phone-camerad's helper with its hal backend has
# it as its group).
USERADD_PACKAGES = "${PN}"
GROUPADD_PARAM:${PN} = "--system --gid 9808 phone-hal-servicemanager; --system --gid 9809 phone-hal-fake"
GROUPADD_PARAM:${PN} += "; --system --gid 9810 phone-hal-bridge; --system --gid 9811 phone-hal"
GROUPADD_PARAM:${PN} += "; --system --gid 9813 phone-hal-radio; --system --gid 9814 phone-hal-fakeradio"
GROUPADD_PARAM:${PN} += "; --system --gid 9815 phone-hal-sensors; --system --gid 9816 phone-hal-fake-sensors"
GROUPADD_PARAM:${PN} += "; --system --gid 9818 phone-hal-audio; --system --gid 9819 phone-hal-fake-audio"
USERADD_PARAM:${PN} = "--system --uid 9808 --gid 9808 --home-dir / --no-create-home --shell /bin/false phone-hal-servicemanager"
USERADD_PARAM:${PN} += "; --system --uid 9809 --gid 9809 --home-dir / --no-create-home --shell /bin/false phone-hal-fake"
USERADD_PARAM:${PN} += "; --system --uid 9810 --gid 9810 --home-dir / --no-create-home --shell /bin/false phone-hal-bridge"
USERADD_PARAM:${PN} += "; --system --uid 9813 --gid 9813 --home-dir / --no-create-home --shell /bin/false phone-hal-radio"
USERADD_PARAM:${PN} += "; --system --uid 9814 --gid 9814 --home-dir / --no-create-home --shell /bin/false phone-hal-fakeradio"
USERADD_PARAM:${PN} += "; --system --uid 9815 --gid 9815 --home-dir / --no-create-home --shell /bin/false phone-hal-sensors"
USERADD_PARAM:${PN} += "; --system --uid 9816 --gid 9816 --home-dir / --no-create-home --shell /bin/false phone-hal-fake-sensors"
USERADD_PARAM:${PN} += "; --system --uid 9818 --gid 9818 --home-dir / --no-create-home --shell /bin/false phone-hal-audio"
USERADD_PARAM:${PN} += "; --system --uid 9819 --gid 9819 --home-dir / --no-create-home --shell /bin/false phone-hal-fake-audio"

do_install:append() {
    install -d ${D}${systemd_system_unitdir} ${D}${nonarch_libdir}/tmpfiles.d
    for u in dev-binderfs.mount phone-hal-servicemanager.service phone-hal-fake.service phone-hal-bridge.service \
             phone-hal-radio.socket phone-hal-radio.service phone-hal-fakeradio.service \
             phone-hal-sensors.service phone-hal-fake-sensors.service \
             phone-hal-audio.service phone-hal-fake-audio.service; do
        install -m 0644 ${UNPACKDIR}/$u ${D}${systemd_system_unitdir}/
    done
    install -m 0644 ${UNPACKDIR}/phone-halhost-tmpfiles.conf ${D}${nonarch_libdir}/tmpfiles.d/phone-halhost.conf
}

SYSTEMD_SERVICE:${PN} = "phone-hal-servicemanager.service phone-hal-fake.service phone-hal-bridge.service"
SYSTEMD_SERVICE:${PN} += "phone-hal-radio.socket phone-hal-radio.service phone-hal-fakeradio.service"
SYSTEMD_SERVICE:${PN} += "phone-hal-sensors.service phone-hal-fake-sensors.service"
SYSTEMD_SERVICE:${PN} += "phone-hal-audio.service phone-hal-fake-audio.service"
# Pulled in by the servicemanager (RequiresMountsFor), not enabled itself.
FILES:${PN} += "${systemd_system_unitdir}/dev-binderfs.mount ${nonarch_libdir}/tmpfiles.d"
# The relay's socket is telephonyd's user's (phone-hal-radio.socket).
RDEPENDS:${PN} += "phone-telephonyd"
