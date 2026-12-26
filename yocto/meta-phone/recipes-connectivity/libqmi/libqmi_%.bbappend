# qmi-proxy, which ModemManager starts and which shares the modem's QMI
# channel with the boards' programs (qmicli -p), serves root alone unless
# built for another user: phone-telephonyd, a user of its own (docs/17
# §5.8), runs the board's ims-status and sim-phonebook, which ask through
# it for the IMS registration and the SIM's phone book. udevdir: where the
# rules a build for a user may install go, without udev.pc asked for.
EXTRA_OEMESON += "-Dqmi_username=phone-telephonyd -Dudevdir=${nonarch_base_libdir}/udev"
FILES:${PN} += "${nonarch_base_libdir}/udev"

# Voice's Dial Call took the number alone, so ModemManager could not say
# that a call is an emergency call; 0001 adds its Call Type and Emergency
# Category TLVs, and ModemManager's 0042 sets the call type for the
# emergency calls of a modem not registered (04-ui-language-telephonyd.md,
# the emergency call type on QMI modems; not tried on a phone; not
# upstream).
FILESEXTRAPATHS:prepend := "${THISDIR}/files:"
SRC_URI:append = " file://0001-voice-add-Call-Type-and-Emergency-Category-TLVs-in-Dial-Call.patch"
