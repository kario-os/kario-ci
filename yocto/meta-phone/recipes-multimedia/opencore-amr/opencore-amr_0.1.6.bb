# AMR-NB's encoder for MMS voice notes (11-platform-architecture.md
# §18.1): phone-amrenc links it, a program of its own, because FFmpeg
# built with opencore-amr is LGPL-3.0, which the image refuses (FFmpeg
# decodes AMR with its own decoders). Only in images with the patented
# formats: yocto/kas/phone-qemuarm64.yml's phone-patented section brings
# phone-amrenc, yocto/kas/no-patented-codecs.yml empties it.
# The encoder alone: not the AMR-NB decoder, nor the examples; the AMR-WB
# decoder the tarball always builds is not installed. Release 0.1.6's
# LICENSE is Apache-2.0, and so are the sources' headers (PacketVideo's
# OpenCORE code, as Android had it); OpenCORE's opencore/NOTICE goes onto
# the phone with the licences (phone-licenses.bbclass). GPL text is only
# in the autotools scripts it is built with.
SUMMARY = "opencore-amr: the AMR-NB speech encoder of Android's OpenCORE"
HOMEPAGE = "https://opencore-amr.sourceforge.io"
SECTION = "libs"
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://LICENSE;md5=dd2c2486aca02190153cf399e508c7e7"

SRC_URI = "${SOURCEFORGE_MIRROR}/opencore-amr/opencore-amr/${BP}.tar.gz"
SRC_URI[sha256sum] = "483eb4061088e2b34b358e47540b5d495a96cd468e361050fae615b1809dc4a1"

inherit autotools pkgconfig

EXTRA_OECONF = "--enable-amrnb-encoder --disable-amrnb-decoder --disable-examples"

do_install:append() {
    rm -rf ${D}${libdir}/libopencore-amrwb* ${D}${libdir}/pkgconfig/opencore-amrwb.pc ${D}${includedir}/opencore-amrwb
}
