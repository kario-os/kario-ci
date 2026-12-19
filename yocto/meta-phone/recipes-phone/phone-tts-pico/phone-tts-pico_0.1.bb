SUMMARY = "phone-tts-pico: phone-audiod's voice (SVOX Pico)"
DESCRIPTION = "Says a line with an SVOX Pico voice and writes the voice to \
phone-audiod as it is made, under a seccomp filter of its own once the voice \
is loaded (audio/tts/pico, 20-audio.md §11). phone-audiod runs one for each \
line where it finds this program and a voice, and logs which engine it \
speaks with; without them its simulated engine says nothing."
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://${@phone_dir(d, 'kario/LICENSE', 'LICENSE')};md5=89aea4e17d99a7cacdbeed46a0096b10"

# audio/tts/pico of the tarball `make yocto-src` packs for phone-fw (the
# working tree as kario/), or the commit (phone-src.bbclass).
FILESEXTRAPATHS:prepend := "${THISDIR}/../phone-fw/files:"
SRC_URI = "${@phone_src(d, 'file://phone-fw-src.tar.gz')}"
S = "${@phone_dir(d, 'kario', '')}"
B = "${WORKDIR}/build"

DEPENDS = "picotts"

inherit phone-src

# Its seccomp filter names the architecture's system calls.
COMPATIBLE_HOST = "(x86_64|aarch64).*-linux"

do_configure[noexec] = "1"

do_compile() {
    ${CC} ${CFLAGS} ${LDFLAGS} -std=c11 -Wall -Wextra -o ${B}/phone-tts-pico ${S}/audio/tts/pico/phone-tts-pico.c -lttspico
}
do_compile[cleandirs] = "${B}"

do_install() {
    install -d ${D}${libdir}/phone/bin
    install -m 0755 ${B}/phone-tts-pico ${D}${libdir}/phone/bin/
}

FILES:${PN} = "${libdir}/phone/bin/phone-tts-pico"
# The voices of the system languages Pico speaks: every SKU offers English
# and Spanish (i18n/languages.json). One that does not drops a voice
# (RDEPENDS:phone-tts-pico:remove = "picotts-voice-es-es").
RDEPENDS:${PN} = "picotts-voice-en-us picotts-voice-en-gb picotts-voice-es-es"
