SUMMARY = "phone-codecs: the patented media formats the image decodes and records"
DESCRIPTION = "/usr/share/phone/codecs, two lines: the patented formats the image's FFmpeg \
and web view decode (PHONE_PATENTED_CODECS) and those it records (PHONE_PATENTED_ENCODERS: \
AMR-NB, phone-amrenc), which yocto/kas/phone-qemuarm64.yml's phone-patented section sets \
beside FFmpeg's decoders and phone-amrenc and yocto/kas/no-patented-codecs.yml empties \
with them, or none. The Shell reads it to say why a file does not play or a voice note \
cannot be recorded, and what the selftest's media cases must do \
(docs/11-platform-architecture.md §18.1)."
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://${COMMON_LICENSE_DIR}/Apache-2.0;md5=89aea4e17d99a7cacdbeed46a0096b10"

PHONE_PATENTED_CODECS ??= ""
PHONE_PATENTED_ENCODERS ??= ""

S = "${UNPACKDIR}"

inherit allarch

do_install() {
    install -d ${D}${datadir}/phone
    printf 'patented: %s\npatented-encoders: %s\n' "${PHONE_PATENTED_CODECS}" "${PHONE_PATENTED_ENCODERS}" > ${D}${datadir}/phone/codecs
}
do_install[vardeps] += "PHONE_PATENTED_CODECS PHONE_PATENTED_ENCODERS"

FILES:${PN} = "${datadir}/phone/codecs"
