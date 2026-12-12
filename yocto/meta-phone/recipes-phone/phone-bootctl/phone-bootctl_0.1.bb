SUMMARY = "phone-bootctl: the A/B boot slots in AOSP's bootloader_control (misc), and RAUC's backend over them"
DESCRIPTION = "Where the bootloader keeps the A/B slot in AOSP's bootloader_control in the \
misc partition (U-Boot's boot control; the board file's slots = \"bootctl\", \
43-phone-partitions.md): phone-bootctl reads and changes it as AOSP's boot control does, \
with the commands of kario-bsp's phone-abslot, for phone-initramfs and the health mark, \
and leaves the bootloader its message for the next start (next-boot, the Shell's \
restart into rescue mode or fastboot); phone-bootctl-rauc is RAUC's boot loader \
backend over it (rauc-bootctl)."
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://${COMMON_LICENSE_DIR}/Apache-2.0;md5=89aea4e17d99a7cacdbeed46a0096b10"

SRC_URI = "file://bootctl.c file://rauc-bootctl"
S = "${UNPACKDIR}"

do_compile() {
    ${CC} ${CFLAGS} ${LDFLAGS} -std=c11 -Wall -Wextra -o ${B}/phone-bootctl ${S}/bootctl.c
}

do_install() {
    install -d ${D}${bindir} ${D}${nonarch_libdir}/phone
    install -m 0755 ${B}/phone-bootctl ${D}${bindir}/
    install -m 0755 ${S}/rauc-bootctl ${D}${nonarch_libdir}/phone/
}

PACKAGES =+ "${PN}-rauc"
FILES:${PN} = "${bindir}/phone-bootctl"
FILES:${PN}-rauc = "${nonarch_libdir}/phone/rauc-bootctl"
# rauc-bootctl reads and writes the boot state with phone-ota's slot-choose.
RDEPENDS:${PN}-rauc = "${PN} phone-ota-choose"
