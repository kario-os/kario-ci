SUMMARY = "phone-ota: A/B system slots for system updates"
DESCRIPTION = "What phone-initramfs does at boot (phone-ota-init): choose the slot, check its \
signed verity descriptor, open it through dm-verity, mount the state and data partitions, \
link the coprocessors' firmware from the phone's own partitions where the image has none. \
Also RAUC's boot loader backend over the same state, the health check that marks a slot \
good, and the steps of the QEMU update test (R37), of the full data partition test and of the \
move into encryption test."
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://${COMMON_LICENSE_DIR}/Apache-2.0;md5=89aea4e17d99a7cacdbeed46a0096b10"

# The update CA (yocto/ota-keys.sh, outside git) is what the initramfs checks
# slot verity descriptors against, as RAUC checks bundles; Kario's AVB key
# (avb.pub.pem) what it checks the slots' vbmeta images against; on a board
# whose vbmeta chains to vbmeta_system (PHONE_AVB_SYSTEM, phone-avb.bbclass)
# Kario's system AVB key (avb-system.pub.pem) what it checks that against.
PHONE_OTA_KEYS ??= "${TOPDIR}/../ota-keys"
PHONE_AVB_SYSTEM ??= ""
FILESEXTRAPATHS:prepend := "${PHONE_OTA_KEYS}:"
SRC_URI = "file://slot-init file://slot-choose file://slot-abl file://slot-super file://slot-avb file://rescue file://backup-read file://fw-parts file://rauc-boot file://ota-healthy file://ota-unhealthy file://ota-test file://ota.script file://ota-held.script file://ota-auto.script \
           file://ota-refused.script file://ota-retry.script file://devlink.script file://ota-left-failed.script file://ota-left-installed.script \
           file://cloud-test file://cloud.script \
           file://fulldata-test file://fulldata-apps.script file://fulldata-full.script file://fulldata-free.script \
           file://cryptmove-test file://cryptmove-fill.script file://cryptmove-restart.script \
           file://phone-ota-good.service file://phone-ota-unhealthy.service file://phone-ota-test.service file://phone-cloud-test.service file://phone-fulldata-test.service \
           file://phone-cryptmove-test.service \
           file://ca.cert.pem file://avb.pub.pem \
           ${@'file://avb-system.pub.pem' if d.getVar('PHONE_AVB_SYSTEM') else ''}"
S = "${UNPACKDIR}"

inherit systemd allarch

SYSTEMD_SERVICE:${PN} = "phone-ota-good.service phone-ota-test.service phone-cloud-test.service phone-fulldata-test.service phone-cryptmove-test.service"

do_install() {
    install -d ${D}${nonarch_libdir}/phone ${D}${systemd_system_unitdir}
    install -m 0755 ${S}/rauc-boot ${S}/ota-healthy ${S}/ota-unhealthy ${S}/ota-test ${S}/cloud-test ${S}/fulldata-test ${S}/cryptmove-test ${D}${nonarch_libdir}/phone/
    install -m 0644 ${S}/slot-choose ${S}/slot-abl ${S}/slot-super ${S}/slot-avb ${S}/rescue ${S}/backup-read ${S}/fw-parts ${D}${nonarch_libdir}/phone/
    install -d ${D}${datadir}/phone
    install -m 0644 ${S}/ota.script ${S}/ota-held.script ${S}/ota-auto.script ${S}/ota-refused.script ${S}/ota-retry.script ${S}/devlink.script ${S}/cloud.script ${D}${datadir}/phone/
    install -m 0644 ${S}/ota-left-failed.script ${S}/ota-left-installed.script ${D}${datadir}/phone/
    install -m 0644 ${S}/fulldata-apps.script ${S}/fulldata-full.script ${S}/fulldata-free.script ${D}${datadir}/phone/
    install -m 0644 ${S}/cryptmove-fill.script ${S}/cryptmove-restart.script ${D}${datadir}/phone/
    install -m 0644 ${S}/phone-ota-good.service ${S}/phone-ota-unhealthy.service ${S}/phone-ota-test.service ${S}/phone-cloud-test.service ${S}/phone-fulldata-test.service ${D}${systemd_system_unitdir}/
    install -m 0644 ${S}/phone-cryptmove-test.service ${D}${systemd_system_unitdir}/
    install -d ${D}${localstatedir}/lib/slots ${D}${localstatedir}/lib/phone
    install -m 0755 ${S}/slot-init ${D}/init
    install -d ${D}${sysconfdir}/phone
    install -m 0644 ${S}/ca.cert.pem ${D}${sysconfdir}/phone/update-ca.pem
    install -m 0644 ${S}/avb.pub.pem ${D}${sysconfdir}/phone/avb.pub.pem
    if [ -n "${PHONE_AVB_SYSTEM}" ]; then
        install -m 0644 ${S}/avb-system.pub.pem ${D}${sysconfdir}/phone/avb-system.pub.pem
    fi
}

# The slot choice is shared by the initramfs (phone-ota-init) and the running
# system (RAUC's backend, the test); one package, as /lib is /usr/lib here.
PACKAGES =+ "${PN}-init ${PN}-choose ${PN}-raucboot"
FILES:${PN}-init = "/init ${sysconfdir}/phone/update-ca.pem ${sysconfdir}/phone/avb.pub.pem ${sysconfdir}/phone/avb-system.pub.pem \
                    ${nonarch_libdir}/phone/slot-abl ${nonarch_libdir}/phone/slot-super ${nonarch_libdir}/phone/slot-avb \
                    ${nonarch_libdir}/phone/rescue ${nonarch_libdir}/phone/backup-read ${nonarch_libdir}/phone/fw-parts"
FILES:${PN}-choose = "${nonarch_libdir}/phone/slot-choose"
# RAUC's backend over the state partition: the running system's, and rescue
# mode's in the initramfs (phone-initramfs.bb).
FILES:${PN}-raucboot = "${nonarch_libdir}/phone/rauc-boot"
RDEPENDS:${PN}-raucboot = "${PN}-choose"
# A factory reset makes the data partition anew before it is mounted
# (phone-wipe's data-wipe, docs/31 §11). dmsetup maps the logical root
# slots of a super partition (slot-super): meta-oe's lvm2 packs it into
# libdevmapper, which veritysetup needs anyway.
RDEPENDS:${PN}-init = "${PN}-choose cryptsetup openssl-bin phone-wipe e2fsprogs-mke2fs libdevmapper"
# The data partition's check after an unclean shutdown (slot-abl's
# data_check): e2fsck, and tune2fs to mark a check cut short for the next
# start (data_again), on the libraries mke2fs has brought.
RDEPENDS:${PN}-init += "e2fsprogs-e2fsck e2fsprogs-tune2fs"
# The vbmeta images' verifier (slot-avb), phone-fw's program.
RDEPENDS:${PN}-init += "phone-fw-avb"
# Rescue mode's screen and keys (rescue), phone-fw's program; its restart
# into the bootloader ends fajita-flash.sh backup's reads (backup-read).
RDEPENDS:${PN}-init += "phone-fw-rescue"
FILES:${PN} = "${nonarch_libdir}/phone ${systemd_system_unitdir} ${datadir}/phone/ota.script ${datadir}/phone/ota-held.script ${datadir}/phone/ota-auto.script ${datadir}/phone/ota-refused.script ${datadir}/phone/ota-retry.script ${datadir}/phone/devlink.script ${datadir}/phone/cloud.script \
               ${datadir}/phone/ota-left-failed.script ${datadir}/phone/ota-left-installed.script \
               ${datadir}/phone/fulldata-apps.script ${datadir}/phone/fulldata-full.script ${datadir}/phone/fulldata-free.script \
               ${datadir}/phone/cryptmove-fill.script ${datadir}/phone/cryptmove-restart.script \
               ${localstatedir}/lib/slots ${localstatedir}/lib/phone"
RDEPENDS:${PN} = "rauc ${PN}-choose ${PN}-raucboot"
