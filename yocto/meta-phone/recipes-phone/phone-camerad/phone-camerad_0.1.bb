SUMMARY = "phone-camerad: phone-mediad's camera helper (C++23, libcamera)"
DESCRIPTION = "Runs one camera through libcamera (the simple pipeline and the \
software ISP where Linux drives no ISP), puts its frames upright into the \
surface phone-mediad shows and photographs, and focuses the lens. \
phone-mediad starts it through phone-sandbox only while the camera is \
looked at (24-sku-framework.md §8.4); a machine whose camera libcamera \
drives installs it (the OnePlus 6T's, in kario-bsp)."
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://${@phone_dir(d, 'kario/LICENSE', 'LICENSE')};md5=89aea4e17d99a7cacdbeed46a0096b10"

# camerad/ of the tarball `make yocto-src` packs for phone-fw (the working
# tree as kario/), or the commit (phone-src.bbclass).
FILESEXTRAPATHS:prepend := "${THISDIR}/../phone-fw/files:"
SRC_URI = "${@phone_src(d, 'file://phone-fw-src.tar.gz')} \
           file://60-phone-camerad.rules \
          "
S = "${@phone_dir(d, 'kario', '')}"
OECMAKE_SOURCEPATH = "${S}/camerad"

DEPENDS = "libcamera"

inherit cmake pkgconfig phone-src

EXTRA_OECMAKE = "-DCAMERAD_HELPER=ON"

do_install:append() {
    install -d ${D}${nonarch_base_libdir}/udev/rules.d
    install -m 0644 ${UNPACKDIR}/60-phone-camerad.rules ${D}${nonarch_base_libdir}/udev/rules.d/
}

FILES:${PN} += "${libdir}/phone/bin/phone-camerad ${nonarch_base_libdir}/udev/rules.d/60-phone-camerad.rules"
