SUMMARY = "Fusion Pixel 12 px proportional (BDF): the bitmap font phone-paint draws the outer display's text in"
DESCRIPTION = "The Simplified (zh_hans) and Taiwan Traditional (zh_tw) forms of Fusion Pixel, \
which phone-paint reads from ${datadir}/fonts/fusion-pixel by the UI language \
(paint/src/outer.rs), with the font's copyright notices and licences beside them. \
Only the images of SKUs with an outer display install it (tools/sku.py, \
24-sku-framework.md §9.10.14)."
HOMEPAGE = "https://github.com/TakWolf/fusion-pixel-font"
# Fusion Pixel and the fonts its 12 px glyphs come from (Ark Pixel, Cubic 11,
# Galmuri), each OFL-1.1; Cubic 11's file also carries the notices of the M+
# bitmap fonts it was drawn from, whose licence grants unlimited use.
LICENSE = "OFL-1.1"
LIC_FILES_CHKSUM = "file://OFL.txt;md5=ceb7c734d5bbe1225f75cbc21bd60479 \
                    file://LICENSES/ark-pixel/OFL.txt;md5=8047fc8ae2399b059a70aa577a3636a8 \
                    file://LICENSES/cubic-11/OFL.txt;md5=4a88c7f4c2ab759d884b5641f0e2cbd7 \
                    file://LICENSES/galmuri/LICENSE.txt;md5=154d3ae85863f6fd699eb7f31299b034"

SRC_URI = "https://github.com/TakWolf/fusion-pixel-font/releases/download/${PV}/fusion-pixel-font-12px-proportional-bdf-v${PV}.zip"
SRC_URI[sha256sum] = "a578bd89ef70f7b17dd8208046de12e70925a4fbda7142242c03de6d8334a275"

S = "${UNPACKDIR}"

# The zip has seven forms of about 5.4 MB each (latin, zh_hans, zh_hant,
# zh_hk, zh_tw, ja, ko); phone-paint takes Hong Kong's from Taiwan's when
# zh_hk is not there, and every other language from zh_hans.
FUSION_PIXEL_FORMS = "zh_hans zh_tw"
FUSION_PIXEL_LICENSES = "ark-pixel/OFL.txt cubic-11/OFL.txt galmuri/LICENSE.txt"

inherit allarch

do_configure[noexec] = "1"
do_compile[noexec] = "1"

# The OFL asks every copy to carry the copyright notices and the licence.
do_install() {
    install -d ${D}${datadir}/fonts/fusion-pixel
    for form in ${FUSION_PIXEL_FORMS}; do
        install -m 0644 ${S}/fusion-pixel-12px-proportional-$form.bdf ${D}${datadir}/fonts/fusion-pixel/
    done
    install -m 0644 ${S}/OFL.txt ${D}${datadir}/fonts/fusion-pixel/OFL.txt
    for f in ${FUSION_PIXEL_LICENSES}; do
        install -D -m 0644 ${S}/LICENSES/$f ${D}${datadir}/fonts/fusion-pixel/LICENSES/$f
    done
}

FILES:${PN} = "${datadir}/fonts/fusion-pixel"
