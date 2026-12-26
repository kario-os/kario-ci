SUMMARY = "Rescue mode's glyphs for the Chinese languages: the characters of phone-rescue's Chinese catalogs, from GNU Unifont, at 32x32"
DESCRIPTION = "A PSF2 console font with its Unicode table, made at build time from \
phone-rescue's catalogs by tools/rescuefont.py, which phone-rescue loads into the VT \
for zh-Hans and zh-Hant (43-phone-partitions.md §8.4). A character of the catalogs \
the font cannot take stops the build."
HOMEPAGE = "https://unifoundry.com/unifont/"
LICENSE = "OFL-1.1"
LIC_FILES_CHKSUM = "file://${UNPACKDIR}/unifont-${PV}.bdf;beginline=6;endline=6;md5=a21d334adf385200e7e0216952431079"

# Unifont's BMP font (OFL-1.1, or GPL-2.0+ with the font embedding
# exception: used under the OFL), and phone-rescue's Chinese catalogs and
# the generator from the working tree, or the commit (phone-src.bbclass).
FILESEXTRAPATHS:prepend := "${THISDIR}/../../../../cmd/phone-rescue:${THISDIR}/../../../../tools:"
SRC_URI = "${GNU_MIRROR}/unifont/unifont-${PV}/unifont-${PV}.bdf.gz;name=unifont \
           ${@phone_src(d, 'file://locale/zh-Hans.json file://locale/zh-Hant.json file://rescuefont.py')}"
SRC_URI[unifont.sha256sum] = "3d73068bacf35522cd5f6d13bdc7491f933e320a7c04662162b61b05700085aa"
S = "${UNPACKDIR}"

RESCUE_LOCALE = "${@phone_dir(d, 'locale', 'cmd/phone-rescue/locale')}"
RESCUE_FONTGEN = "${@phone_dir(d, 'rescuefont.py', 'tools/rescuefont.py')}"

inherit allarch phone-src python3native

do_configure[noexec] = "1"

do_compile() {
    ${PYTHON} ${RESCUE_FONTGEN} --notice ${B}/NOTICE ${UNPACKDIR}/unifont-${PV}.bdf ${B}/zh.psf \
        ${RESCUE_LOCALE}/zh-Hans.json ${RESCUE_LOCALE}/zh-Hant.json
}

# The OFL asks every copy to carry the copyright notice and the licence.
do_install() {
    install -d ${D}${datadir}/phone-rescue
    install -m 0644 ${B}/zh.psf ${B}/NOTICE ${D}${datadir}/phone-rescue/
    install -m 0644 ${COMMON_LICENSE_DIR}/OFL-1.1 ${D}${datadir}/phone-rescue/OFL-1.1.txt
}

FILES:${PN} = "${datadir}/phone-rescue"
