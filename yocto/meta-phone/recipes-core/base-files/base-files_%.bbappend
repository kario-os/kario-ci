# phone-initramfs mounts the root file system: read-only through dm-verity on
# an A/B disk, read-write on a single-root one. Without a "/" line systemd
# leaves it as mounted instead of remounting it read-write (25-system-update.md).
#
# machine-info: the phone is a handset to WebKit, which has no DMI or ACPI
# here to tell and takes it for a desktop otherwise; the user agents it
# gives sites it knows (bilibili.com's) follow it (14 §5).
do_install:append() {
    sed -i '\#^/dev/root[[:space:]]#d' ${D}${sysconfdir}/fstab
    echo CHASSIS=handset > ${D}${sysconfdir}/machine-info
}
