# The keyring (ca.cert.pem) comes from the update keys, outside git.
FILESEXTRAPATHS:prepend := "${THISDIR}/files:${PHONE_OTA_KEYS}:"

# A release's version (make product VERSION=, kario-internal's make
# release): its image refuses bundles older than itself, whatever an update
# server offers. So a release that has to undo a bad one goes out under a
# higher version number.
PHONE_VERSION ??= ""

# Who keeps the A/B slot and the slots' partitions, from the board file
# (tools/sku.py writes them into the SKU's kas overlay): phone-initramfs in
# the state partition (system.conf, the emulator's disk), or the bootloader
# (system-abl.conf.in, 43-phone-partitions.md): ABL in the GPT attributes
# (abl: kario-bsp's rauc-abl), or AOSP's bootloader_control in misc
# (bootctl: phone-bootctl's rauc-bootctl, which the configuration needs).
PHONE_SLOT_KEEPER ??= "state"
PHONE_ROOT_SLOTS ??= "rootfs_a rootfs_b"
PHONE_BOOT_SLOTS ??= ""
# Root slots that are logical partitions of the super partition PHONE_SUPER
# names (43-phone-partitions.md §7.2): written through the dm-linear
# devices phone-initramfs maps (slot-super); an update whose image is
# bigger than its slot grows the slot in super first (phone-super, which
# the bundles' hooks run).
PHONE_SUPER ??= ""
# Where the bootloader verifies the slot's vbmeta (tools/sku.py, [boot] avb =
# "bootloader"), the vbmeta pair and the vbmeta_system pair it chains to,
# each written raw with its root slot as a child slot (43-phone-partitions.md
# §8.8.3): the first release's system.conf must name these slot classes, as
# RAUC refuses a bundle with an image for one it lacks.
PHONE_VBMETA_SLOTS ??= ""
PHONE_VBMETA_SYSTEM_SLOTS ??= ""
SRC_URI += "file://system-abl.conf.in"

# Bundles are compatible per machine: an update for one board never installs
# on another.
do_install:append() {
    if [ "${PHONE_SLOT_KEEPER}" = abl ] || [ "${PHONE_SLOT_KEEPER}" = bootctl ]; then
        set -- ${PHONE_ROOT_SLOTS} ${PHONE_BOOT_SLOTS}
        if [ $# != 4 ]; then
            bbfatal "the bootloader keeps the slot: PHONE_ROOT_SLOTS and PHONE_BOOT_SLOTS name two partitions each (tools/sku.py gen)"
        fi
        sed -e "s/@ROOT_A@/$1/" -e "s/@ROOT_B@/$2/" -e "s/@BOOT_A@/$3/" -e "s/@BOOT_B@/$4/" \
            -e "s/@BACKEND@/rauc-${PHONE_SLOT_KEEPER}/" \
            ${UNPACKDIR}/system-abl.conf.in > ${D}${nonarch_libdir}/rauc/system.conf
        for class in vbmeta vbmeta_system; do
            if [ $class = vbmeta ]; then
                set -- ${PHONE_VBMETA_SLOTS}
            else
                set -- ${PHONE_VBMETA_SYSTEM_SLOTS}
            fi
            [ $# != 0 ] || continue
            if [ $# != 2 ]; then
                bbfatal "the $class slots name two partitions, not '$*' (tools/sku.py gen)"
            fi
            printf '\n[slot.%s.0]\ndevice=/dev/disk/by-partlabel/%s\ntype=raw\nparent=rootfs.0\n\n[slot.%s.1]\ndevice=/dev/disk/by-partlabel/%s\ntype=raw\nparent=rootfs.1\n' \
                $class "$1" $class "$2" >> ${D}${nonarch_libdir}/rauc/system.conf
        done
        if [ -n "${PHONE_VBMETA_SYSTEM_SLOTS}" ] && [ -z "${PHONE_VBMETA_SLOTS}" ]; then
            bbfatal "vbmeta_system slots without the vbmeta slots that chain to them (tools/sku.py gen)"
        fi
    elif [ "${PHONE_SLOT_KEEPER}" != state ]; then
        bbfatal "PHONE_SLOT_KEEPER is state, abl or bootctl (tools/sku.py gen), not ${PHONE_SLOT_KEEPER}"
    elif [ -n "${PHONE_VBMETA_SLOTS}${PHONE_VBMETA_SYSTEM_SLOTS}" ]; then
        bbfatal "vbmeta slots where phone-initramfs keeps the slot: the state partition keeps the vbmeta (tools/sku.py gen)"
    fi
    if [ -n "${PHONE_SUPER}" ]; then
        for s in ${PHONE_ROOT_SLOTS}; do
            sed -i "s|^device=/dev/disk/by-partlabel/$s\$|device=/dev/mapper/$s|" ${D}${nonarch_libdir}/rauc/system.conf
        done
        if [ "$(grep -c '^device=/dev/mapper/' ${D}${nonarch_libdir}/rauc/system.conf)" != 2 ]; then
            bbfatal "PHONE_ROOT_SLOTS (${PHONE_ROOT_SLOTS}) are not the two root slots of system.conf"
        fi
    fi
    sed -i 's/@COMPATIBLE@/kario-${MACHINE}/' ${D}${nonarch_libdir}/rauc/system.conf
    if [ -n "${PHONE_VERSION}" ]; then
        sed -i '/^compatible=/a min-bundle-version=${PHONE_VERSION}' ${D}${nonarch_libdir}/rauc/system.conf
    fi
    # RAUC's data directory (system.conf) on the root too: where the data
    # partition does not mount, /var/lib is the root's, read-only, and RAUC
    # does not start without the directory.
    install -d -m 0700 ${D}${localstatedir}/lib/rauc
}
do_install[vardeps] += "PHONE_SLOT_KEEPER PHONE_ROOT_SLOTS PHONE_BOOT_SLOTS PHONE_SUPER PHONE_VBMETA_SLOTS PHONE_VBMETA_SYSTEM_SLOTS"
FILES:${PN} += "${localstatedir}/lib/rauc"
PACKAGE_ARCH = "${MACHINE_ARCH}"
RDEPENDS:${PN} += "${@'phone-bootctl-rauc' if d.getVar('PHONE_SLOT_KEEPER') == 'bootctl' else ''}"
RDEPENDS:${PN} += "${@'phone-fw-super' if d.getVar('PHONE_SUPER') else ''}"
