SUMMARY = "phone-midi: phone-audiod's MIDI synthesizer (Sonivox EAS)"
DESCRIPTION = "Renders the MIDI file handed to it as fd 3 (Standard MIDI \
File types 0 and 1, RMID, Mobile XMF, and the ringtone formats RTTTL, RTX, \
iMelody and OTA) into PCM on its standard output, for \
the music phone-audiod plays and the ringtones and notification sounds \
chosen from it (audio/midi, audio/hifi, 11-platform-architecture.md §18.1). \
It runs in the decoders' sandbox as ffmpeg does: phone-decoders@ starts it \
by its name on PATH."
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://${@phone_dir(d, 'kario/LICENSE', 'LICENSE')};md5=89aea4e17d99a7cacdbeed46a0096b10"

# audio/midi of the tarball `make yocto-src` packs for phone-fw (the
# working tree as kario/), or the commit (phone-src.bbclass).
FILESEXTRAPATHS:prepend := "${THISDIR}/../phone-fw/files:"
SRC_URI = "${@phone_src(d, 'file://phone-fw-src.tar.gz')}"
S = "${@phone_dir(d, 'kario', '')}"
B = "${WORKDIR}/build"

DEPENDS = "sonivox"

inherit phone-src pkgconfig

do_configure[noexec] = "1"

do_compile() {
    ${CC} ${CFLAGS} ${LDFLAGS} -std=c11 -Wall -Wextra -o ${B}/phone-midi ${S}/audio/midi/phone-midi.c \
        $(pkg-config --cflags --libs sonivox)
}
do_compile[cleandirs] = "${B}"

do_install() {
    install -d ${D}${bindir}
    install -m 0755 ${B}/phone-midi ${D}${bindir}/
}

FILES:${PN} = "${bindir}/phone-midi"
