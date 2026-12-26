SUMMARY = "phone-amrenc: the AMR-NB encoder of MMS voice notes"
DESCRIPTION = "Codes 8 kHz mono PCM on its standard input into an AMR file on its \
standard output with opencore-amr's encoder, under a seccomp filter of its own once the \
encoder is set up (audio/amr, 11-platform-architecture.md §18.1). A program of its own \
because FFmpeg built with opencore-amr is LGPL-3.0. Started as the decoders are, by \
phone-decoders.socket's instances in their sandbox, by the name the socket looks up \
on its PATH. Only in images with the patented formats (yocto/kas/phone-qemuarm64.yml's \
phone-patented section)."
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://${@phone_dir(d, 'kario/LICENSE', 'LICENSE')};md5=89aea4e17d99a7cacdbeed46a0096b10"

# audio/amr of the tarball `make yocto-src` packs for phone-fw (the
# working tree as kario/), or the commit (phone-src.bbclass).
FILESEXTRAPATHS:prepend := "${THISDIR}/../phone-fw/files:"
SRC_URI = "${@phone_src(d, 'file://phone-fw-src.tar.gz')}"
S = "${@phone_dir(d, 'kario', '')}"
B = "${WORKDIR}/build"

DEPENDS = "opencore-amr"

inherit phone-src

# Its seccomp filter names the architecture's system calls.
COMPATIBLE_HOST = "(x86_64|aarch64).*-linux"

do_configure[noexec] = "1"

do_compile() {
    ${CC} ${CFLAGS} ${LDFLAGS} -std=c11 -Wall -Wextra -o ${B}/phone-amrenc ${S}/audio/amr/amrenc/phone-amrenc.c -lopencore-amrnb
}
do_compile[cleandirs] = "${B}"

do_install() {
    install -d ${D}${bindir}
    install -m 0755 ${B}/phone-amrenc ${D}${bindir}/
}

FILES:${PN} = "${bindir}/phone-amrenc"
