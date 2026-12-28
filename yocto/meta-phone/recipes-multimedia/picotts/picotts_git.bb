SUMMARY = "SVOX Pico: libttspico and its voices, for phone-audiod's speech"
DESCRIPTION = "SVOX's small speech synthesiser from Android (external/svox), \
as Debian's package carries it: the library, its headers, and the voices of \
the system languages it speaks, American and British English and Spain's \
Spanish (20-audio.md §11). phone-tts-pico links it. Not pico2wave (popt), \
nor the German, French and Italian voices."
HOMEPAGE = "https://github.com/ihuguet/picotts"
SECTION = "libs"
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://lib/NOTICE;md5=6179a334459a5f177d7a9b9de7b96ff3"

# meta-oe has no picotts at the commit the build pins. Debian's changes
# since (svox 1.0+git20130326-14.1) are to its packaging and pico2wave.
SRC_URI = "git://github.com/ihuguet/picotts.git;protocol=https;branch=master"
SRCREV = "21089d223e177ba3cb7e385db8613a093dff74b5"
PV = "1.0+git"
S = "${UNPACKDIR}/${BP}/pico"
B = "${WORKDIR}/build"

do_configure[noexec] = "1"

# The library alone, lib/*.c as Makefile.am has it, without autotools:
# configure wants popt, for pico2wave.
do_compile() {
    ${CC} ${CFLAGS} ${LDFLAGS} -fPIC -shared -Wl,-soname,libttspico.so.0 -o ${B}/libttspico.so.0.0.0 ${S}/lib/*.c -lm
}
do_compile[cleandirs] = "${B}"

do_install() {
    install -d ${D}${libdir} ${D}${includedir} ${D}${datadir}/pico/lang
    install -m 0755 ${B}/libttspico.so.0.0.0 ${D}${libdir}/
    ln -s libttspico.so.0.0.0 ${D}${libdir}/libttspico.so.0
    ln -s libttspico.so.0.0.0 ${D}${libdir}/libttspico.so
    install -m 0644 ${S}/lib/*.h ${D}${includedir}/
    for f in en-US_ta en-US_lh0_sg en-GB_ta en-GB_kh0_sg es-ES_ta es-ES_zl0_sg; do
        install -m 0644 ${S}/lang/$f.bin ${D}${datadir}/pico/lang/
    done
}

# A voice for each language, which an image installs where its SKU offers
# the language (phone-tts-pico's RDEPENDS).
PACKAGES =+ "${PN}-voice-en-us ${PN}-voice-en-gb ${PN}-voice-es-es"
FILES:${PN}-voice-en-us = "${datadir}/pico/lang/en-US_*"
FILES:${PN}-voice-en-gb = "${datadir}/pico/lang/en-GB_*"
FILES:${PN}-voice-es-es = "${datadir}/pico/lang/es-ES_*"
