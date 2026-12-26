# The TEE driver's clients' group is teeclnt on Kario's images (docs/17
# §5.8): phone-tee's drop-in puts phone-keystored in it, and the image's
# checks (tools/svcaccess.py) want /dev/tee0 the group's. meta-arm's
# optee-client names it tee unless told otherwise, and its udev rule gives
# /dev/tee0 to that group.
TEE_GROUP_NAME = "teeclnt"

# QEMU's TEE machine (yocto/kas/tee-qemu.yml), whose OP-TEE keeps Kario's
# TA's objects in RPMB through tee-supplicant's emulation of one: kept in
# a file of its own, which outlives tee-supplicant (upstream's is in its
# memory) and which no factory reset reaches, as a phone's RPMB: in the
# persistent area (/var/lib/slots), the A/B disk's state partition. Never a
# product's: a phone's RPMB is its storage's.
FILESEXTRAPATHS:prepend:qemuarm64-secureboot := "${THISDIR}/files:"
SRC_URI:append:qemuarm64-secureboot = " file://0001-tee-supplicant-keep-the-emulated-RPMB-in-a-file.patch file://tee-supplicant-rpmb.conf"
do_install:append:qemuarm64-secureboot() {
    install -D -m 0644 ${UNPACKDIR}/tee-supplicant-rpmb.conf ${D}${systemd_system_unitdir}/tee-supplicant@.service.d/rpmb-emu.conf
}
FILES:${PN}:append:qemuarm64-secureboot = " ${systemd_system_unitdir}/tee-supplicant@.service.d/"
