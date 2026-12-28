# ModemManager 1.24 died of SIGSEGV on the OnePlus 6T as its bearers
# connected (at boot, the IMS and data bearers at once; after airplane
# mode): on the reply to a netlink request (the data link up, its MTU) it
# called the request's callback after freeing the request (0001). And it
# aborts as it stops
# with a bearer connected on a modem of multiplexed bearers only, as the
# 6T's IPA modem is: the bearers counted outgrow the maximum it computes
# (0002). As SIM cards come and go the modem object is torn down and made
# anew, and signal handlers of the old one could run on freed memory (0003,
# 0004). These are on ModemManager's main branch after 1.24.2
# (47-6t-checklist-part1.md §14.20, §14.26). Not upstream: with a card in each of
# the 6T's slots, both active, the second slot's SIM was taken for the
# modem's while the session read the first's, and the modem was probed
# again every few seconds (0005, issue 664); a QRTR port was reset through
# a /dev file it does not have (0006). 0001 to 0004, 0010 to 0012 and
# 0019 to 0023 go with OE's move to a release that has them; 0005 and
# 0006 stay until upstream mends the same.
# With the screen off every message on the 6T's QRTR channel is a wake-up
# event, so the modem should send only what matters (calls, SMS): the
# terse state of quick suspend/resume, extended to the bearers' WDS event
# reports (0007, 0008: merge request 1511, from a OnePlus 6), and set by
# phone-telephonyd at screen off through SIGUSR1, undone through SIGUSR2
# (0009, Kario's own; needs the systemd PACKAGECONFIG's suspend/resume
# support, phone-telephonyd checks that the signals are caught, and sends
# them with the CAP_KILL its unit leaves it).
# The 6T's modem starts with its GNSS engine locked, and 1.24 never
# unlocks it: no NMEA, no fix, and no XTRA servers to read; upstream
# unlocks it at the modem's start (0010, 0011) and gives the engine the
# time when it asks (0012), as the main snapshot Nura runs does
# (47-6t-checklist-part1.md §14.30).
# A message the 6T's modem hands over unstored after it came over IMS
# (VoLTE) was acknowledged on the default domain, and the IMS network
# never got its acknowledgement; 0013 acknowledges it over IMS, as
# Qualcomm's RIL does, and says when the modem refuses an acknowledgement
# (39-oneplus-6t.md §11.1, 45-6t-checklist.md §14.66; not upstream).
# Each start, SIM change and modem restart waited at least 4 s before the
# modem was made, the time a USB modem takes to show its ports; a QRTR
# modem with its IPA network port has all it will have, and 0014 probes
# it at once (45-6t-checklist.md §14.70; not upstream).
# A SIM card taken out has the modem disabled, removed and probed again,
# failed for want of a SIM some 20 s later, and until then the old modem
# still had its SIM: the status bar showed the network all that time
# (owner, 2026-12-04). 0015 sets the modem's Sim to "/" as its card leaves,
# before the probe, which phone-telephonyd shows as no SIM at once
# (47-6t-checklist-part1.md §14.26; not upstream).
# The new modem without a card failed only after its unlock check was asked
# 7 times 2 s apart (at boot without a card too), and placed no emergency
# call meanwhile; 0016 fails it at once when the slot status says no slot
# has a card and the card status agrees, keeping the retries for a card
# present but not ready (47-6t-checklist-part1.md §14.26; not upstream).
# Off the network ModemManager allows calls only to 112, 911, the SIM's
# EF_ECC and without a SIM 000, 08, 110, 999, 118 and 119: China's 120 and
# 122 were refused without a SIM (owner, 2026-12-05). Emergency numbers go
# by the country, which phone-telephonyd works out and lists in
# /run/phone/telephony/emergency-numbers (phone-emergency.conf); 0017 allows those
# too, and 0018 lets a modem without a SIM or with it locked say its cell
# (GetCellInfo), whose network names the country (04-ui-language-telephonyd.md,
# emergency numbers; Kario's own).
# As the GPS is turned on, 1.24 set the engine's NMEA sentence types only
# when the engine said one of GGA, GSA and GSV was off, and an engine can
# say all three are on and still send none of them (0019); it listened for
# the indication of setting them only once the request was answered, so an
# early one was missed and the engine started 10 s later with the types
# perhaps unset (0020). phone-qcom-gnss sets them at boot, not after the
# modem restarts. A SUPL server given as an IP address reached a QMI modem
# in the wrong byte order (0021), one given as a host name as 0.0.0.0
# (0022). And when the unlock of 0011 or the registration of 0012 failed,
# the warning took the QMI client for the modem's log object and crashed
# (0023). All five are on the main branch after 1.24.2 and in the snapshot
# Nura runs (47-6t-checklist-part1.md §14.30).
# When the unlock request of 0011 got no answer (it timed out, or the modem
# went away as it restarted), the error was freed, then read and freed
# again: ModemManager could crash as the modem came back. 0024 frees it once,
# and the one a "no permission" answer left too (47-6t-checklist-part1.md §14.30,
# yocto/mm-loc-unlock-test.py). Main has the same code: 0024 stays past
# OE's move until upstream takes it.
# A text with a character outside the GSM 7-bit alphabet (Chinese, an
# emoji) goes as UCS-2, its user data converted to UTF-16BE through
# glibc's iconv, whose UTF-16 is a gconv module (glibc-gconv-utf-16) a
# phone's image did not have (QEMU's has it, for libmtp): the conversion
# failed, ModemManager took its empty result for the text, and every
# Chinese text the 6T sent arrived empty (report 018 §4.4). The module now
# goes with ModemManager (RDEPENDS below), which decodes the UCS-2 texts
# it receives through it too (without it, it dropped them); and 0027
# fails a message whose text did not convert instead of sending it empty
# (45-6t-checklist.md §14.109, yocto/mm-sms-pdu-test.py; main has the same
# code; not upstream).
# The 6T received no message, with VoLTE registered or not, and nothing in
# the log said why: whether the modem took the request for new message
# indications, each indication, an acknowledgement refused or a PDU that
# did not parse were debug lines. 0025 says them at the default level,
# without numbers or texts. Messages of class 3 and none, most of them,
# were handed over unstored and waited for ModemManager's acknowledgement,
# and one the network never got held back the ones after it; 0026 has them
# stored in the default storage and announced, as classes 0 and 1, so the
# modem acknowledges them itself (39-oneplus-6t.md §11.1, 45-6t-checklist.md
# §14.66, yocto/mm-sms-test.py; Kario's own).
# A modem with its SIM locked is never enabled but places emergency calls
# once its radio is on, and 1.24 powers it up only once the PIN is
# entered: left in low power by airplane mode, or coming up so, it placed
# none (an emergency call stayed "dialing"). 0028 takes SetPowerState(on)
# in the locked state too, which phone-telephonyd asks for as such a call
# is dialled (04-ui-language-telephonyd.md, emergency calls; not tried on a
# phone; upstream main refuses it the same).
# Such a modem, and a failed one (no SIM), never has its Voice events set
# up, which enabling does: on QMI a call's states come only from the
# modem's indications, so an emergency call placed on it said "dialing"
# until hung up, whether the other end answered or hung up. 0029 enables
# them as ModemManager makes a locked or failed modem
# (04-ui-language-telephonyd.md, emergency calls; 47-6t-checklist-part1.md
# §14.20; not tried on a phone; upstream main sets them up only as it
# enables the modem too).
# phone-telephonyd dials while the call before is still being hung up
# (04-ui-language-telephonyd.md, calls), and a QMI modem lists that call as
# disconnecting or ended, with its index, next to the new one. ModemManager
# matched a report to a call by index, by direction and state, or by the
# number alone, the last even when the indexes differ: a redial of the
# number being hung up took the old call's end and was ended while the
# modem dialled on, nothing left to follow or hang it up. 0030 matches by
# the number only calls the indexes do not tell apart and never ends a
# call on the number alone. A call list also ended every call it did not
# name, one created but not started yet and one whose Dial Call the modem
# had not answered: the old call's report coming in between ended the new
# call, whatever its number. 0031 leaves those to their start
# (yocto/mm-call-match-test.py; not tried on a phone; upstream main has the
# same code; not upstream).
# Emergency alerts (cell broadcasts) came through AT modems only: 1.24's
# QMI modem has no CellBroadcast interface, so the 6T, the QCM6490 SKUs
# (SG560D-CE's modem) and every other QMI modem got none. 0032 to 0037
# add it as the main branch after 1.24.2 has it (WMS broadcast config and
# activation, the pages from WMS event reports; libqmi 1.38 has the
# requests). A page in an encoding the parser does not handle (8-bit,
# reserved) hit an assertion and ModemManager died, on AT modems too
# (CVE-2026-95622); 0038 fails the page instead. Messaging's handler of
# WMS event reports and the new interface's each took the other's
# messages too: a page was acknowledged twice and warned of as an
# unhandled format, and after a disable an SMS over IMS was acknowledged
# first on the default domain, undoing 0013; 0039 leaves each handler
# its own and logs a page as a message is. A modem that answered the
# channel list without it, or with a range ending before it starts, never
# finished loading the channels and never finished enabling; 0040 returns
# the error (32-messaging.md §7, 39-oneplus-6t.md §11.1,
# yocto/mm-cbm-test.py; not tried on a phone). 0032 to 0038 go with OE's
# move to a release that has them; 0039 and 0040 are Kario's own (main
# has the same code; not upstream).
# Broadcasts were activated only as the modem was enabled, and
# phone-telephonyd sets the channels as the interface appears: channels
# set on an enabled modem (telephonyd restarted) may not take effect
# until activated again, which Android's framework does after every
# change. 0041 activates them after setting channels on an enabled modem
# (39-oneplus-6t.md §11.1, yocto/mm-cbm-test.py; not tried on a phone;
# Kario's own, main the same; not upstream).
# A modem that is not registered places only emergency calls, but QMI's
# Dial Call carried the number alone, and the modem took a number it did
# not know for an emergency number (a country's own without a SIM) for
# a normal call, which it cannot place without service. 0042 gives such
# a call the call type emergency (libqmi's 0001 adds the TLV), and dials
# the number alone again if the modem refuses it; a registered modem is
# told nothing, as before (04-ui-language-telephonyd.md, the emergency
# call type on QMI modems; yocto/mm-emergency-dial-test.py; not tried on
# a phone; not upstream).
FILESEXTRAPATHS:prepend := "${THISDIR}/files:"
SRC_URI:append = " \
    file://0001-netlink-fix-use-after-free-calling-completion_fn-on-.patch \
    file://0002-base-manager-fix-cleanup-of-multiplexed-bearers.patch \
    file://0003-ifaces-fix-UAFs-in-signal-handlers-when-hot-unplugging.patch \
    file://0004-shared-qmi-fix-UAF-on-duplicate-list-configs-indications.patch \
    file://0005-shared-qmi-take-the-first-active-slot-as-the-primary-one.patch \
    file://0006-port-qmi-reset-a-QRTR-port-through-its-node.patch \
    file://0007-base-bearer-broadband-modem-add-terse-state-to-bearers.patch \
    file://0008-bearer-qmi-disable-WDS-event-reports-in-terse-state.patch \
    file://0009-main-set-the-modems-terse-on-SIGUSR1-sync-them-on-SIGUSR2.patch \
    file://0010-shared-qmi-lock-and-unlock-GPS-engine-when-starting-and-stopping.patch \
    file://0011-shared-qmi-unlock-location-engine-at-modem-start.patch \
    file://0012-shared-qmi-handle-inject-time-requests-from-the-modem.patch \
    file://0013-broadband-modem-qmi-acknowledge-MT-messages-over-IMS.patch \
    file://0014-plugin-manager-probe-a-QRTR-modem-without-waiting-for-more-ports.patch \
    file://0015-shared-qmi-say-the-SIM-left-before-probing-the-modem-again.patch \
    file://0016-broadband-modem-qmi-no-unlock-retries-when-no-slot-has-a-card.patch \
    file://0017-iface-modem-voice-allow-the-emergency-numbers-listed-where-the-phone-is.patch \
    file://0018-iface-modem-cell-info-without-a-SIM-or-with-it-locked.patch \
    file://0019-shared-qmi-always-set-NMEA-types.patch \
    file://0020-shared-qmi-register-NMEA-types-indication-callbacks-earlier.patch \
    file://0021-shared-qmi-fix-byteorder-for-supl-server-IP.patch \
    file://0022-shared-qmi-fix-setting-URL-to-supl-server.patch \
    file://0023-qmi-shared-fix-crash-when-passing-a-wrong-log-object.patch \
    file://0024-shared-qmi-fix-UAF-when-the-location-engine-unlock-request-fails.patch \
    file://0025-broadband-modem-qmi-log-MT-messages-and-their-indications.patch \
    file://0026-broadband-modem-qmi-store-messages-of-class-3-and-none.patch \
    file://0027-sms-part-3gpp-fail-a-submit-PDU-whose-text-did-not-convert.patch \
    file://0028-iface-modem-power-a-locked-modem-up.patch \
    file://0029-broadband-modem-enable-voice-events-of-a-locked-or-failed-modem.patch \
    file://0030-iface-modem-voice-don-t-match-a-call-by-number-to-another-call-s-info.patch \
    file://0031-iface-modem-voice-don-t-terminate-calls-the-modem-cannot-list-yet.patch \
    file://0032-broadband-modem-qmi-Add-initial-interface-bits.patch \
    file://0033-broadband-modem-qmi-Add-support-for-setting-channels.patch \
    file://0034-broadband-modem-qmi-Add-support-for-loading-channels.patch \
    file://0035-broadband-modem-qmi-Enable-Cell-Broadcast.patch \
    file://0036-broadband-modem-qmi-cellbroadcast-Return-on-failure.patch \
    file://0037-broadband-modem-qmi-cellbroadcast-Allow-for-G_MAXUINT16.patch \
    file://0038-cbm-don-t-assert-handling-unsupported-encodings.patch \
    file://0039-broadband-modem-qmi-leave-each-event-report-to-its-interface.patch \
    file://0040-broadband-modem-qmi-end-the-cell-broadcast-channels-load-on-every-error.patch \
    file://0041-broadband-modem-qmi-activate-cell-broadcasts-again-after-setting-channels.patch \
    file://0042-call-qmi-tell-a-modem-not-registered-that-its-call-is-an-emergency-call.patch \
"

# UTF-16 for the UCS-2 texts, sent and received (above).
RDEPENDS:${PN}:append:libc-glibc = " glibc-gconv-utf-16"

# Built without polkit, ModemManager installs a D-Bus policy that lets
# anyone on the system bus control it (calls, messages, the SIM, the
# modem's power, its log); phone-telephonyd's recipe has the one in its
# place: root and phone-telephonyd alone (docs/17 §5.8). The build stops
# if ModemManager's ever says otherwise (polkit, a new release): what it
# lets in is to be looked at again.
RDEPENDS:${PN} += "phone-telephonyd-mm-policy"

# Its place for the kernel's OOM killer, with telephonyd's (docs/17 §5.6),
# its restarts after a failure, the emergency numbers' file (0017), the
# time its stop takes (docs/11 §5), Kario's state out of its reach
# (docs/17 §5.7), and its log in the journal (phone-journal.conf).
SRC_URI += "file://ModemManager.service.d/phone-oom.conf file://ModemManager.service.d/phone-restart.conf \
            file://ModemManager.service.d/phone-emergency.conf file://ModemManager.service.d/phone-stop.conf \
            file://ModemManager.service.d/phone-paths.conf file://ModemManager.service.d/phone-journal.conf"

do_install:append() {
	grep -qx 'ExecStart=${sbindir}/ModemManager' ${D}${systemd_system_unitdir}/ModemManager.service || \
		bbfatal "ModemManager.service starts it otherwise than phone-journal.conf's ExecStart= replaces"
	grep -q log-journal ${D}${sbindir}/ModemManager || \
		bbfatal "ModemManager has no --log-journal (phone-journal.conf starts it with it): its systemd journal support is off"
	grep -q 'This config allows anyone to control ModemManager' ${D}${sysconfdir}/dbus-1/system.d/org.freedesktop.ModemManager1.conf || \
		bbfatal "ModemManager's D-Bus policy is not the one without polkit that phone-telephonyd-mm-policy replaces"
	rm ${D}${sysconfdir}/dbus-1/system.d/org.freedesktop.ModemManager1.conf
	install -d ${D}${systemd_system_unitdir}/ModemManager.service.d
	install -m 0644 ${UNPACKDIR}/ModemManager.service.d/phone-oom.conf ${D}${systemd_system_unitdir}/ModemManager.service.d/phone-oom.conf
	install -m 0644 ${UNPACKDIR}/ModemManager.service.d/phone-restart.conf ${D}${systemd_system_unitdir}/ModemManager.service.d/phone-restart.conf
	install -m 0644 ${UNPACKDIR}/ModemManager.service.d/phone-emergency.conf ${D}${systemd_system_unitdir}/ModemManager.service.d/phone-emergency.conf
	install -m 0644 ${UNPACKDIR}/ModemManager.service.d/phone-stop.conf ${D}${systemd_system_unitdir}/ModemManager.service.d/phone-stop.conf
	install -m 0644 ${UNPACKDIR}/ModemManager.service.d/phone-paths.conf ${D}${systemd_system_unitdir}/ModemManager.service.d/phone-paths.conf
	install -m 0644 ${UNPACKDIR}/ModemManager.service.d/phone-journal.conf ${D}${systemd_system_unitdir}/ModemManager.service.d/phone-journal.conf
}

FILES:${PN} += "${systemd_system_unitdir}/ModemManager.service.d"
