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
# (39-oneplus-6t.md §14.20, §14.26). Not upstream: with a card in each of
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
# support, phone-telephonyd checks that the signals are caught).
# The 6T's modem starts with its GNSS engine locked, and 1.24 never
# unlocks it: no NMEA, no fix, and no XTRA servers to read; upstream
# unlocks it at the modem's start (0010, 0011) and gives the engine the
# time when it asks (0012), as the main snapshot Nura runs does
# (39-oneplus-6t.md §14.30).
# A message the 6T's modem hands over unstored after it came over IMS
# (VoLTE) was acknowledged on the default domain, and the IMS network
# never got its acknowledgement; 0013 acknowledges it over IMS, as
# Qualcomm's RIL does, and says when the modem refuses an acknowledgement
# (39-oneplus-6t.md §11.1, §14.66; not upstream).
# Each start, SIM change and modem restart waited at least 4 s before the
# modem was made, the time a USB modem takes to show its ports; a QRTR
# modem with its IPA network port has all it will have, and 0014 probes
# it at once (39-oneplus-6t.md §14.70; not upstream).
# A SIM card taken out has the modem disabled, removed and probed again,
# failed for want of a SIM some 20 s later, and until then the old modem
# still had its SIM: the status bar showed the network all that time
# (owner, 2026-12-04). 0015 sets the modem's Sim to "/" as its card leaves,
# before the probe, which phone-telephonyd shows as no SIM at once
# (39-oneplus-6t.md §14.26; not upstream).
# The new modem without a card failed only after its unlock check was asked
# 7 times 2 s apart (at boot without a card too), and placed no emergency
# call meanwhile; 0016 fails it at once when the slot status says no slot
# has a card and the card status agrees, keeping the retries for a card
# present but not ready (39-oneplus-6t.md §14.26; not upstream).
# Off the network ModemManager allows calls only to 112, 911, the SIM's
# EF_ECC and without a SIM 000, 08, 110, 999, 118 and 119: China's 120 and
# 122 were refused without a SIM (owner, 2026-12-05). Emergency numbers go
# by the country, which phone-telephonyd works out and lists in
# /run/phone/emergency-numbers (phone-emergency.conf); 0017 allows those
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
# Nura runs (39-oneplus-6t.md §14.30).
# When the unlock request of 0011 got no answer (it timed out, or the modem
# went away as it restarted), the error was freed, then read and freed
# again: ModemManager could crash as the modem came back. 0024 frees it once,
# and the one a "no permission" answer left too (39-oneplus-6t.md §14.30,
# yocto/mm-loc-unlock-test.py). Main has the same code: 0024 stays past
# OE's move until upstream takes it.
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
"

# Its place for the kernel's OOM killer, with telephonyd's (docs/17 §5.6),
# and the emergency numbers' file (0017).
SRC_URI += "file://ModemManager.service.d/phone-oom.conf file://ModemManager.service.d/phone-emergency.conf"

do_install:append() {
	install -d ${D}${systemd_system_unitdir}/ModemManager.service.d
	install -m 0644 ${UNPACKDIR}/ModemManager.service.d/phone-oom.conf ${D}${systemd_system_unitdir}/ModemManager.service.d/phone-oom.conf
	install -m 0644 ${UNPACKDIR}/ModemManager.service.d/phone-emergency.conf ${D}${systemd_system_unitdir}/ModemManager.service.d/phone-emergency.conf
}

FILES:${PN} += "${systemd_system_unitdir}/ModemManager.service.d"
