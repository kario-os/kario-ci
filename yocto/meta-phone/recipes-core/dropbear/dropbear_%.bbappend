# The host key is made at the first connection, under /var/lib: on the A/B
# layout / is the read-only verity slot and /etc cannot take it, so dropbear
# started without a key and reset every connection (43-phone-partitions.md
# §3.3, 39-oneplus-6t.md §7). /var/lib is the data partition there and part
# of the root on the other layouts: one key per device, kept across system
# updates and slot switches. As oe-core's read-only-rootfs does it.
#
# The keys of every account are the ones the Shell keeps for the computers
# the person holding the phone allowed (-D, 27-usb-typec.md §4.2), so the
# developer account logs in on a development image as on a user image
# (phone-devssh); root still logs in as the image allows.
do_install:append() {
	echo "DROPBEAR_RSAKEY_DIR=/var/lib/dropbear" >> ${D}${sysconfdir}/default/dropbear
	sed -i 's|^DROPBEAR_EXTRA_ARGS="\([^"]*\)"|DROPBEAR_EXTRA_ARGS="\1 -D /var/lib/phone/devkeys"|' ${D}${sysconfdir}/default/dropbear
	grep -q '^DROPBEAR_EXTRA_ARGS=".* -D /var/lib/phone/devkeys"$' ${D}${sysconfdir}/default/dropbear || \
		bbfatal "no DROPBEAR_EXTRA_ARGS line in ${sysconfdir}/default/dropbear to add -D to"
}
