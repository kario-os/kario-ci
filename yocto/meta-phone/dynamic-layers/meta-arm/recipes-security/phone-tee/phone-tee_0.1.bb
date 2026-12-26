SUMMARY = "phone-tee: Kario's trusted application on OP-TEE, and its test client"
DESCRIPTION = "Kario's TA (tee/ta/kario: the device key, ECDSA P-256 and Ed25519, \
generated in the TA and kept in the TEE's persistent storage; the user data's keys, \
wrapped there, 43-phone-partitions.md section 11.5) and phone-tee-test, the client \
the selftest's tee-ta step runs (31-lock-and-biometrics.md section 12.7), with \
tee-supplicant ordered before phone-datakeys. Only yocto/kas/tee-qemu.yml's image \
takes it."
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://${PHONE_KARIO_LICENSE};md5=89aea4e17d99a7cacdbeed46a0096b10"

# tee/: the tarball `make yocto-src` packs (with the LICENSE), or the
# commit (phone-src.bbclass).
SRC_URI = "${@phone_src(d, 'file://phone-tee-src.tar.gz')}"
SRC_URI += "file://phone-keystored-tee.conf"
# The drop-ins: tee-supplicant, with its storage, before phone-datakeys
# (a board whose data is encrypted), which has the TA wrap the data keys.
SRC_URI += "file://phone-datakeys-tee.conf file://tee-supplicant-phone.conf"
S = "${@phone_dir(d, 'tee', 'tee')}"
B = "${WORKDIR}/build"

# The TA dev kit signs the TA with its key (sign_encrypt.py, on
# python3-cryptography); meta-arm's optee.inc says where the dev kit is
# and how OP-TEE's builds take the toolchain, as for optee-examples.
DEPENDS = "optee-client optee-os-tadevkit python3-cryptography-native"

# The TA links the dev kit's libraries (libutee, libutils) in whole: their
# licence and text are the TA's too (phone-licenses.bbclass); the dev kit's
# licence directory is the machine's.
PHONE_LICENSES_LINKED = "optee-os-tadevkit"
PHONE_LICENSES_LINKED_LICENSE[optee-os-tadevkit] = "BSD-2-Clause"
PHONE_LICENSES_LINKED_FILES[optee-os-tadevkit] = "LICENSE;md5=c1f21c4f72f372ef38a5a4aee55ec173"
PHONE_LICENSES_LINKED_ARCH[optee-os-tadevkit] = "${MACHINE_ARCH}"

inherit python3native phone-src

require recipes-security/optee/optee.inc

# The TA links with the dev kit's flags only.
LDFLAGS[unexport] = "1"
CPPFLAGS[unexport] = "1"
AS[unexport] = "1"
LD[unexport] = "1"

# The TA answers root and phone-keystored's user alone: the user phone-fw
# adds, its number the layer's.
do_compile() {
    oe_runmake -C ${S}/ta/kario TA_DEV_KIT_DIR=${TA_DEV_KIT_DIR} CROSS_COMPILE=${HOST_PREFIX} \
        KARIO_TA_KEYSTORED_UID=${PHONE_KEYSTORED_ID} O=${B}/ta
    ${CC} ${CFLAGS} ${LDFLAGS} -I${S}/ta/kario/include -o ${B}/phone-tee-test ${S}/client/phone-tee-test.c -lteec
}
do_compile[cleandirs] = "${B}"

do_install() {
    install -d ${D}${nonarch_base_libdir}/optee_armtz
    install -m 0444 ${B}/ta/*.ta ${D}${nonarch_base_libdir}/optee_armtz/
    install -D -m 0755 ${B}/phone-tee-test ${D}${bindir}/phone-tee-test
    install -D -m 0644 ${UNPACKDIR}/phone-keystored-tee.conf ${D}${systemd_system_unitdir}/phone-keystored.service.d/phone-tee.conf
    install -D -m 0644 ${UNPACKDIR}/phone-datakeys-tee.conf ${D}${systemd_system_unitdir}/phone-datakeys.service.d/phone-tee.conf
    install -D -m 0644 ${UNPACKDIR}/tee-supplicant-phone.conf ${D}${systemd_system_unitdir}/tee-supplicant@.service.d/phone-tee.conf
}

FILES:${PN} += "${nonarch_base_libdir}/optee_armtz/ \
    ${systemd_system_unitdir}/phone-keystored.service.d/ \
    ${systemd_system_unitdir}/phone-datakeys.service.d/ \
    ${systemd_system_unitdir}/tee-supplicant@.service.d/"
RDEPENDS:${PN} = "optee-client"

# The TA dev kit is the machine's.
PACKAGE_ARCH = "${MACHINE_ARCH}"
