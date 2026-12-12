# The super partition of a board whose root slots are logical partitions
# (Android's dynamic partitions, 43-phone-partitions.md §7.2): the whole
# partition, its metadata in AOSP liblp's format (files/phone-lpmake.py)
# and both root slots in it, each this image's slot image (phone-verity),
# as the A/B disk's slots start. phone-initramfs maps them from the
# metadata (slot-super), RAUC writes the one not running through its
# dm-linear device (rauc-conf.bbappend). Each slot's group may hold up to
# half of what the metadata leaves (phone-lpmake.py), room for its
# partition to grow; the extents stay as built, an update never resizes
# them yet.
#
#   IMAGE_CLASSES += "phone-super"
#   IMAGE_FSTYPES += "super.sparse"
#
# PHONE_SUPER (the partition's name), PHONE_SUPER_SIZE (its bytes) and
# PHONE_SUPER_SLOT_SIZE (each root slot's) are the board file's, which
# tools/sku.py writes into the SKU's kas overlay with PHONE_ROOT_SLOTS;
# PHONE_SUPER_GROUP_SIZE, where the overlay sets it, is each group's
# maximum (phone-lpmake.py's own half otherwise, which it may not exceed).

inherit phone-verity phone-sparse

PHONE_SUPER ??= ""
PHONE_SUPER_SIZE ??= ""
PHONE_SUPER_SLOT_SIZE ??= ""
PHONE_SUPER_GROUP_SIZE ??= ""
PHONE_ROOT_SLOTS ??= "rootfs_a rootfs_b"
PHONE_LPMAKE = "${@bb.utils.which(d.getVar('BBPATH'), 'files/phone-lpmake.py')}"

IMAGE_TYPES += "super"
IMAGE_TYPEDEP:super = "ext4.verity"
do_image_super[file-checksums] += "${PHONE_LPMAKE}:True"
do_image_super[vardeps] += "PHONE_SUPER PHONE_SUPER_SIZE PHONE_SUPER_SLOT_SIZE PHONE_SUPER_GROUP_SIZE PHONE_ROOT_SLOTS"

IMAGE_CMD:super() {
	set -- ${PHONE_ROOT_SLOTS}
	if [ -z "${PHONE_SUPER}" ] || [ -z "${PHONE_SUPER_SIZE}" ] || [ -z "${PHONE_SUPER_SLOT_SIZE}" ] || [ $# != 2 ]; then
		bbfatal "phone-super: PHONE_SUPER, PHONE_SUPER_SIZE, PHONE_SUPER_SLOT_SIZE and two PHONE_ROOT_SLOTS are the board's (tools/sku.py gen)"
	fi
	slot=${IMGDEPLOYDIR}/${IMAGE_NAME}.ext4.verity
	group=${PHONE_SUPER_GROUP_SIZE}
	python3 ${PHONE_LPMAKE} make ${IMGDEPLOYDIR}/${IMAGE_NAME}.super --super-name ${PHONE_SUPER} --size ${PHONE_SUPER_SIZE} \
		${group:+--group-size $group} --partition $1:${PHONE_SUPER_SLOT_SIZE}:$slot --partition $2:${PHONE_SUPER_SLOT_SIZE}:$slot
	python3 ${PHONE_LPMAKE} dump ${IMGDEPLOYDIR}/${IMAGE_NAME}.super
}
