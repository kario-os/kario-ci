# dbus-test-tool in a package of its own (OE leaves it in dbus-dev): on
# the emulator, which has no ModemManager, it takes ModemManager's bus
# name for yocto/qemu-servicepaths.sh to try who may call it.
PACKAGES =+ "${PN}-test-tool"
FILES:${PN}-test-tool = "${bindir}/dbus-test-tool"
