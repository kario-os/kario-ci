SUMMARY = "phone-camerad: phone-mediad's camera helper (C++23, libcamera)"
DESCRIPTION = "Runs one camera through libcamera (the simple pipeline and the \
software ISP where Linux drives no ISP), puts its frames upright into the \
surface phone-mediad shows and photographs, and focuses the lens. \
It runs only while the camera is looked at, started through phone-sandbox \
for phone-mediad by an instance of phone-fw's phone-camerad@.service, \
one for each of mediad's connections to phone-camerad.socket \
(24-sku-framework.md §8.4, 17-app-sandbox.md §5.8); a machine whose camera libcamera \
drives installs it (the OnePlus 6T's, in kario-bsp)."
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://${@phone_dir(d, 'kario/LICENSE', 'LICENSE')};md5=89aea4e17d99a7cacdbeed46a0096b10"

# camerad/ of the tarball `make yocto-src` packs for phone-fw (the working
# tree as kario/), or the commit (phone-src.bbclass); beside it halhost/,
# whose aidl.c and parcel.c it links (CMakeLists.txt's halaidl): in the
# commit, or phone-halhost's tarball unpacked into kario/.
FILESEXTRAPATHS:prepend := "${THISDIR}/../phone-fw/files:${THISDIR}/../phone-halhost/files:"
SRC_URI = "${@phone_src(d, 'file://phone-fw-src.tar.gz')} \
           ${@'' if phone_git(d) else 'file://phone-halhost-src.tar.gz;subdir=kario'} \
           file://60-phone-camerad.rules \
           file://phone-hal-fakecamera.service \
          "
S = "${@phone_dir(d, 'kario', '')}"
OECMAKE_SOURCEPATH = "${S}/camerad"

DEPENDS = "libcamera"

inherit cmake pkgconfig phone-src

EXTRA_OECMAKE = "-DCAMERAD_HELPER=ON"

# hal: the backend for a vendor's camera provider on the HAL host
# (libgbinder; a board whose sku.json says "camera": "hal"). A vendor
# board's layer turns it on; so does the emulator's camerahal-qemu.yml,
# which installs ${PN}-fakehal too: the tests' fake provider as a service
# of the HAL host's binder (24-sku-framework.md §8.10.4).
PACKAGECONFIG ??= ""
PACKAGECONFIG[hal] = "-DCAMERAD_HAL=ON,-DCAMERAD_HAL=OFF,libgbinder glib-2.0"
# Deferred: a board's bbappend may turn hal on after this line.
inherit_defer ${@bb.utils.contains('PACKAGECONFIG', 'hal', 'systemd useradd', '', d)}

do_install:append() {
    install -d ${D}${nonarch_base_libdir}/udev/rules.d
    install -m 0644 ${UNPACKDIR}/60-phone-camerad.rules ${D}${nonarch_base_libdir}/udev/rules.d/
    if ${@bb.utils.contains('PACKAGECONFIG', 'hal', 'true', 'false', d)}; then
        install -d ${D}${systemd_system_unitdir}
        install -m 0644 ${UNPACKDIR}/phone-hal-fakecamera.service ${D}${systemd_system_unitdir}/
    fi
}

FILES:${PN} += "${libdir}/phone/bin/phone-camerad ${nonarch_base_libdir}/udev/rules.d/60-phone-camerad.rules"

PACKAGES =+ "${PN}-fakehal"
FILES:${PN}-fakehal = "${bindir}/phone-hal-fakecamera ${systemd_system_unitdir}/phone-hal-fakecamera.service"
RDEPENDS:${PN}-fakehal = "phone-halhost"
SYSTEMD_PACKAGES = "${PN}-fakehal"
SYSTEMD_SERVICE:${PN}-fakehal = "phone-hal-fakecamera.service"
# Its user (docs/17 §5.8), with a group of its own name and number
# (phone-halhost's numbers go on); the unit puts it in phone-hal.
USERADD_PACKAGES = "${PN}-fakehal"
GROUPADD_PARAM:${PN}-fakehal = "--system --gid 9817 phone-hal-fakecamera"
USERADD_PARAM:${PN}-fakehal = "--system --uid 9817 --gid 9817 --home-dir / --no-create-home --shell /bin/false phone-hal-fakecamera"
