SUMMARY = "phone-codecs: the patented media formats the image decodes"
DESCRIPTION = "/usr/share/phone/codecs, one line: the patented formats the image's FFmpeg \
and web view decode (PHONE_PATENTED_CODECS, which yocto/kas/phone-qemuarm64.yml's \
phone-patented section sets beside FFmpeg's decoders of them and \
yocto/kas/no-patented-codecs.yml empties with them), or none. The Shell reads it to say \
why a file does not play and what the selftest's media cases must play \
(docs/11-platform-architecture.md §18.1)."
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://${COMMON_LICENSE_DIR}/Apache-2.0;md5=89aea4e17d99a7cacdbeed46a0096b10"

PHONE_PATENTED_CODECS ??= ""

S = "${UNPACKDIR}"

inherit allarch

do_install() {
    install -d ${D}${datadir}/phone
    echo "patented: ${PHONE_PATENTED_CODECS}" > ${D}${datadir}/phone/codecs
}
do_install[vardeps] += "PHONE_PATENTED_CODECS"

FILES:${PN} = "${datadir}/phone/codecs"
