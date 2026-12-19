# btvirt (BlueZ's controller emulator, in bluez5-noinst-tools) for the
# emulator's selftest: two virtual controllers, the phone's and the device
# it pairs with. No readline (GPLv3): no bluetoothctl. No obexd: the shell
# speaks OBEX itself (file push, phone book access) on the sockets BlueZ
# hands it; obexd needs libical, and libical ICU (39 MB in the image).
PACKAGECONFIG:append = " testing"
PACKAGECONFIG:remove = "readline obex-profiles"
NOINST_TOOLS_TESTING = "emulator/btvirt"
# btvirt's fixes (13-prototype.md, yocto/btvirt-test.py): its main loop ran
# callbacks of timers already removed and so died of SIGBUS on QEMU at the
# end of an inquiry (0001-0003, from BlueZ after 5.86), and a second
# pairing of the same two controllers left the kernel's connection
# reference one short (0004, ours).
FILESEXTRAPATHS:prepend := "${THISDIR}/files:"
SRC_URI:append = " \
    file://0001-emulator-btdev-fix-inquiry_timeout-inquiry-destroy.patch \
    file://0002-shared-mainloop-Skip-removed-mainloop-events.patch \
    file://0003-shared-timeout-Fix-use-after-free-when-a-timeout-rem.patch \
    file://0004-emulator-btdev-Ask-for-the-IO-capability-on-every-pairing.patch \
"

# bluetoothd's place for the kernel's OOM killer, its restart after it
# ends (docs/17 §5.6), the time its stop takes (docs/11 §5), and Kario's
# state out of its reach (docs/17 §5.7).
SRC_URI += "file://bluetooth.service.d/phone-oom.conf file://bluetooth.service.d/phone-restart.conf \
            file://bluetooth.service.d/phone-stop.conf file://bluetooth.service.d/phone-paths.conf"

# BlueZ's D-Bus policy ends by letting anyone on the system bus call
# bluetoothd (pair and trust a device, take the pairing agent, advertise,
# serve GATT): every service's user and the developer account could.
# files/bluetooth.conf takes its place: root's rules alone (docs/17
# §5.8). The build stops if BlueZ's has other policies or gives root
# other rules: what it lets in is to be looked at again.
SRC_URI += "file://bluetooth.conf"

do_install:append() {
	conf=${D}${datadir}/dbus-1/system.d/bluetooth.conf
	if [ "$(grep -c '<policy' $conf)" != 2 ] || \
		! tr -d ' \t\n' < $conf | grep -q '<policycontext="default"><allowsend_destination="org.bluez"/></policy>'; then
		bbfatal "BlueZ's D-Bus policy is not root's rules and anyone's call that files/bluetooth.conf replaces"
	fi
	sed -n '/<policy user="root">/,/<\/policy>/p' $conf | tr -d ' \t' > ${B}/bluetooth-root.conf
	sed -n '/<policy user="root">/,/<\/policy>/p' ${UNPACKDIR}/bluetooth.conf | tr -d ' \t' | cmp -s - ${B}/bluetooth-root.conf || \
		bbfatal "BlueZ's D-Bus policy gives root other rules than files/bluetooth.conf"
	install -m 0644 ${UNPACKDIR}/bluetooth.conf $conf
	install -d ${D}${systemd_system_unitdir}/bluetooth.service.d
	install -m 0644 ${UNPACKDIR}/bluetooth.service.d/phone-oom.conf ${D}${systemd_system_unitdir}/bluetooth.service.d/phone-oom.conf
	install -m 0644 ${UNPACKDIR}/bluetooth.service.d/phone-restart.conf ${D}${systemd_system_unitdir}/bluetooth.service.d/phone-restart.conf
	install -m 0644 ${UNPACKDIR}/bluetooth.service.d/phone-stop.conf ${D}${systemd_system_unitdir}/bluetooth.service.d/phone-stop.conf
	install -m 0644 ${UNPACKDIR}/bluetooth.service.d/phone-paths.conf ${D}${systemd_system_unitdir}/bluetooth.service.d/phone-paths.conf
}

FILES:${PN} += "${systemd_system_unitdir}/bluetooth.service.d"
