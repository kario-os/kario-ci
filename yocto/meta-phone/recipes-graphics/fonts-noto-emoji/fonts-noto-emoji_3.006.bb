SUMMARY = "Noto Emoji 3.006, monochrome: the outline emoji phone-paint and phone-gui draw after Noto Sans CJK"
DESCRIPTION = "Google Fonts' static Regular instance of Noto Emoji (one TTF of plain glyf \
outlines, no colour tables), which phone-paint reads from ${datadir}/fonts/noto-emoji \
(paint/src/canvas.rs), with the OFL beside it."
HOMEPAGE = "https://fonts.google.com/noto/specimen/Noto+Emoji"
LICENSE = "OFL-1.1"
LIC_FILES_CHKSUM = "file://${UNPACKDIR}/noto-emoji-OFL.txt;md5=cdc5040ed1e8cf5d3516f5285fd7b636"

# The static TTF Google Fonts serves for the family's version v65 (the font
# says "Version 3.006"), 0.9 MB where google/fonts' variable one is 2 MB; the
# licence from google/fonts at the commit that last changed it. The release
# the family's METADATA.pb names (googlefonts/emoji-bw) is no longer there.
# paint/testdata has the same two files (scripts/yocto-check.py).
SRC_URI = "https://fonts.gstatic.com/s/notoemoji/v65/bMrnmSyK7YY-MEu6aWjPDs-ar6uWaGWuob-r0jwv.ttf;name=font;downloadfilename=NotoEmoji-Regular-${PV}.ttf \
           https://github.com/google/fonts/raw/b979dba422e445492b0eb9951ac52ee0b4d648c3/ofl/notoemoji/OFL.txt;name=license;downloadfilename=noto-emoji-OFL.txt"
SRC_URI[font.sha256sum] = "988621dc5c9a75eb6144f28faae30317a8e3421b68b28740747b3d739e2326b8"
SRC_URI[license.sha256sum] = "500bb1ccf43df7bbb522112f9133a52b16e1c35e809632f5d8609b179152de5b"

S = "${UNPACKDIR}"

inherit allarch

do_configure[noexec] = "1"
do_compile[noexec] = "1"

# The OFL asks every copy to carry the copyright notice (in the font's name
# table) and the licence.
do_install() {
    install -d ${D}${datadir}/fonts/noto-emoji
    install -m 0644 ${UNPACKDIR}/NotoEmoji-Regular-${PV}.ttf ${D}${datadir}/fonts/noto-emoji/NotoEmoji-Regular.ttf
    install -m 0644 ${UNPACKDIR}/noto-emoji-OFL.txt ${D}${datadir}/fonts/noto-emoji/OFL.txt
}

FILES:${PN} = "${datadir}/fonts/noto-emoji"
