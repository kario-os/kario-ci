# The host key is made at the first connection, under /var/lib: on the A/B
# layout / is the read-only verity slot and /etc cannot take it, so dropbear
# started without a key and reset every connection (43-phone-partitions.md
# §3.3, 39-oneplus-6t.md §7). /var/lib is the data partition there and part
# of the root on the other layouts: one key per device, kept across system
# updates and slot switches. As oe-core's read-only-rootfs does it.
do_install:append() {
	echo "DROPBEAR_RSAKEY_DIR=/var/lib/dropbear" >> ${D}${sysconfdir}/default/dropbear
}
