SUMMARY = "phone-bundle: a system update of phone-image (a signed RAUC bundle)"
DESCRIPTION = "The system slot image (ext4 plus its dm-verity hash tree, phone-verity.bbclass) \
as a verity-format RAUC bundle, signed with the update key (yocto/ota-keys.sh; products sign \
in an HSM). The machine's phones accept it only if their keyring trusts the key and its \
compatible matches; a hook puts the slot's signed verity descriptor into the boot state (R37). \
Adaptive: an install downloads only the blocks neither slot holds (R40)."
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://${COMMON_LICENSE_DIR}/Apache-2.0;md5=89aea4e17d99a7cacdbeed46a0096b10"

inherit bundle

PHONE_OTA_KEYS ??= "${TOPDIR}/../ota-keys"
PHONE_UPDATE_KEY ??= "dev"

RAUC_BUNDLE_COMPATIBLE = "kario-${MACHINE}"
PHONE_VERSION ??= ""
RAUC_BUNDLE_VERSION = "${@d.getVar('PHONE_VERSION') or d.getVar('DISTRO_VERSION')}"
RAUC_BUNDLE_DESCRIPTION = "Kario system update"
RAUC_BUNDLE_FORMAT = "verity"
RAUC_BUNDLE_SLOTS = "rootfs ${PHONE_BUNDLE_BOOT} ${PHONE_BUNDLE_VBMETA}"
RAUC_SLOT_rootfs = "phone-image"
RAUC_SLOT_rootfs[fstype] = "ext4.verity"
RAUC_SLOT_rootfs[rename] = "rootfs.img"
RAUC_SLOT_rootfs[hooks] = "pre-install;post-install"
# Adaptive updates: the bundle carries a hash per 4 KiB block of the slot
# image; streaming an install, RAUC takes the blocks either slot already
# holds from the disk and downloads only the rest (R40).
RAUC_SLOT_rootfs[adaptive] = "block-hash-index"
SRC_URI = "file://verity-hook"
RAUC_BUNDLE_HOOKS[file] = "verity-hook"
PHONE_SLOT_IMAGE = "phone-image${IMAGE_MACHINE_SUFFIX}${IMAGE_NAME_SUFFIX}.ext4.verity"
RAUC_BUNDLE_EXTRA_FILES = "${PHONE_SLOT_IMAGE}.desc ${PHONE_SLOT_IMAGE}.desc.sig ${PHONE_SLOT_VBMETA}"
# The slot's vbmeta image (phone-avb.bbclass, where the build has it),
# which the hook puts beside the descriptor, where phone-initramfs keeps
# the slot; the bootloader's slots take none (the OnePlus 6T's keeps the
# stock vbmeta, 43-phone-partitions.md §7.1).
PHONE_SLOT_VBMETA ??= "${@'phone-image${IMAGE_MACHINE_SUFFIX}${IMAGE_NAME_SUFFIX}.vbmeta' if d.getVar('PHONE_SLOT_KEEPER') == 'state' and 'phone-avb' in (d.getVar('IMAGE_CLASSES') or '').split() else ''}"
RAUC_KEY_FILE = "${PHONE_OTA_KEYS}/${PHONE_UPDATE_KEY}.key.pem"
RAUC_CERT_FILE = "${PHONE_OTA_KEYS}/${PHONE_UPDATE_KEY}.cert.pem"

# Where the bootloader keeps the A/B slot (43-phone-partitions.md) the boot
# slot goes with the root slot: its kernel is the one the root's modules
# are signed for, its initramfs carries the root's verity descriptor
# (phone-abboot.bbclass). RAUC writes it raw (system-abl.conf.in).
PHONE_SLOT_KEEPER ??= "state"
PHONE_BUNDLE_BOOT = "${@'boot' if d.getVar('PHONE_SLOT_KEEPER') in ('abl', 'bootctl') else ''}"
RAUC_SLOT_boot = "phone-image"
RAUC_SLOT_boot[type] = "file"
RAUC_SLOT_boot[file] = "phone-image${IMAGE_MACHINE_SUFFIX}${IMAGE_NAME_SUFFIX}.abboot"
RAUC_SLOT_boot[rename] = "boot.img"
RAUC_SLOT_boot[depends] = "phone-image:do_image_complete"

# Where the bootloader verifies the slot (tools/sku.py's PHONE_VBMETA_SLOTS
# and PHONE_VBMETA_SYSTEM_SLOTS, rauc-conf.bbappend) the slot's vbmeta and
# the vbmeta_system it chains to go with it (phone-avb.bbclass), whole.
PHONE_VBMETA_SLOTS ??= ""
PHONE_VBMETA_SYSTEM_SLOTS ??= ""
PHONE_BUNDLE_VBMETA = "${@' '.join(c for c, v in (('vbmeta', 'PHONE_VBMETA_SLOTS'), ('vbmeta_system', 'PHONE_VBMETA_SYSTEM_SLOTS')) if d.getVar(v))}"
RAUC_SLOT_vbmeta = "phone-image"
RAUC_SLOT_vbmeta[type] = "file"
RAUC_SLOT_vbmeta[file] = "phone-image${IMAGE_MACHINE_SUFFIX}${IMAGE_NAME_SUFFIX}.vbmeta"
RAUC_SLOT_vbmeta[rename] = "vbmeta.img"
RAUC_SLOT_vbmeta[depends] = "phone-image:do_image_complete"
RAUC_SLOT_vbmeta_system = "phone-image"
RAUC_SLOT_vbmeta_system[type] = "file"
RAUC_SLOT_vbmeta_system[file] = "phone-image${IMAGE_MACHINE_SUFFIX}${IMAGE_NAME_SUFFIX}.vbmeta_system"
RAUC_SLOT_vbmeta_system[rename] = "vbmeta_system.img"
RAUC_SLOT_vbmeta_system[depends] = "phone-image:do_image_complete"
