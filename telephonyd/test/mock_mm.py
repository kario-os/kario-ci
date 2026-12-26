#!/usr/bin/env python3
"""A stand-in for ModemManager on a private bus, for mm_test.py.

It owns org.freedesktop.ModemManager1 and exports what telephonyd's backend
uses of ModemManager's D-Bus API (1.20+): the object manager with one modem
(Modem, Modem3gpp, Modem3gpp.Ussd, Voice, Messaging, CellBroadcast), Call, Sms
and Cbm objects with their properties and signals, the SIM's home network, SPN and GID1,
the network's time (Modem.Time), data bearers with their addresses (Simple), the LTE
attach settings (Modem3gpp's InitialEpsBearerSettings), and Modem.Command for the SIM's phone book. org.kario.MockModem on the root object lets the
test play the network: ring, answer or hang up remotely (or end the call
with an error), keep the SIM's call waiting service (Voice's
CallWaitingQuery and CallWaitingSetup; off, a caller during a call gets
busy), be busy (a number ending 000) or end a call before it rings
(ending 404), refuse the next request of a name (with an error of ModemManager's
choosing too) or answer it late, deliver SMS, cell
broadcasts or USSD,
end a USSD session, change the signal, roam to another country's network,
register roaming or at home, leave every network's reach and come back,
hold the modem's state short of registered after the registration,
take the modem away, take the SIM card out and put it back as ModemManager
1.24 handles that on the 6T's QMI modem (the modem disabled, removed and
made anew, in the probe's time as ModemManager takes it, with Kario's patch
0016 or without), start without a card or with one the modem sees only
after its unlock check (--card), bring up a bearer as
another program would (81voltd's IMS bearer), say the cells within reach
(GetCellInfo, without a SIM too as with Kario's patch 0018). Off the network
CreateCall refuses what ModemManager 1.24 refuses, but for the numbers
MM_EMERGENCY_NUMBERS_FILE lists (Kario's patch 0017, or without it). Log() returns the
requests telephonyd made, in order, with "terse" and "sync" for the SIGUSR1
and SIGUSR2 that Kario's ModemManager takes (patch 0009); with --no-terse
it does not catch them, as a ModemManager without the patch. SetPowerState
takes the states ModemManager 1.24 does (on in the locked state too, as
with Kario's patch 0028, or not), Enable too (a failed or locked modem is
never enabled), and a radio in low power places no call. SetCurrentModes
takes the modes a QMI modem of 2G, 3G and 4G supports, which the modem
keeps across its removal (Modes()). What the network
does to a call (ringing, answering, ending it) reaches ModemManager once
it has set up its Voice events: as it enables the modem, or as it makes a
failed or locked one with Kario's patch 0029 (without it, never: the call
stays dialing until hung up). Its network
is telephonyd's simulated one (sim-network.json): the same operator, USSD
menu and texts.

Messages are kept as ModemManager 1.24 keeps them: those in the modem's
storage (the SIM's, the modem's own) come on the bus, each announced by
Added, only as the modem is enabled (ModemManager reads the storages then);
disabling it drops every message object without Deleted and leaves
Messages as it was; the storage, which outlives the modem object, keeps
what was not deleted. The root object takes SetLogging as ModemManager's
(mmcli --set-logging), for phone-sms-diag.

With --systemd it is systemd's Manager instead (org.freedesktop.systemd1),
as far as telephonyd uses it: ResetFailedUnit, each call kept for Resets(),
the next one refused after Refuse() as polkit refuses a caller not root.
"""

import json
import os
import signal
import sys
import time

import dbus
import dbus.mainloop.glib
import dbus.service
from gi.repository import GLib

MM = "org.freedesktop.ModemManager1"
ROOT = "/org/freedesktop/ModemManager1"
MODEM = MM + ".Modem"
GPP = MM + ".Modem.Modem3gpp"
USSD = MM + ".Modem.Modem3gpp.Ussd"
VOICE = MM + ".Modem.Voice"
MESSAGING = MM + ".Modem.Messaging"
CELLBROADCAST = MM + ".Modem.CellBroadcast"
TIME = MM + ".Modem.Time"
SIMPLE = MM + ".Modem.Simple"
BEARER = MM + ".Bearer"
CALL = MM + ".Call"
SMS = MM + ".Sms"
CBM = MM + ".Cbm"
SIM = MM + ".Sim"
PROPS = "org.freedesktop.DBus.Properties"
OM = "org.freedesktop.DBus.ObjectManager"
CTL = "org.kario.MockModem"
SYSTEMD = "org.freedesktop.systemd1"
SYSTEMD_PATH = "/org/freedesktop/systemd1"
SYSTEMD_CTL = "org.kario.MockSystemd"

DIALING, RINGING_OUT, RINGING_IN, ACTIVE, HELD, WAITING, TERMINATED = 1, 2, 3, 4, 5, 6, 7
R_UNKNOWN, R_OUTGOING, R_INCOMING, R_ACCEPTED, R_TERMINATED, R_BUSY, R_ERROR, R_AUDIO = 0, 1, 2, 3, 4, 5, 6, 7
FAILED, LOCKED, DISABLED, DISABLING, ENABLING, ENABLED, SEARCHING, REGISTERED, CONNECTED = -1, 2, 3, 4, 5, 6, 7, 8, 11
FAILED_SIM_MISSING = 2
POWER_OFF, POWER_LOW, POWER_ON = 1, 2, 3
PORT_NET, PORT_QMI = 2, 6
LOCK_NONE, LOCK_PIN, LOCK_PUK = 1, 2, 4
LTE = 1 << 14
MODE_NONE, MODE_2G, MODE_3G, MODE_4G, MODE_5G = 0, 1 << 1, 1 << 2, 1 << 3, 1 << 4
# The allowed and preferred modes a QMI modem of 2G, 3G and 4G takes from
# ModemManager 1.24 with its system selection preference (mm-shared-qmi.c,
# load_supported_modes): one alone, two with either preferred, all three
# with none.
SUPPORTED_MODES = [(MODE_2G, MODE_NONE), (MODE_3G, MODE_NONE), (MODE_4G, MODE_NONE),
                   (MODE_2G | MODE_3G, MODE_2G), (MODE_2G | MODE_3G, MODE_3G),
                   (MODE_2G | MODE_4G, MODE_2G), (MODE_2G | MODE_4G, MODE_4G),
                   (MODE_3G | MODE_4G, MODE_3G), (MODE_3G | MODE_4G, MODE_4G),
                   (MODE_2G | MODE_3G | MODE_4G, MODE_NONE)]
USSD_IDLE, USSD_ACTIVE, USSD_USER_RESPONSE = 1, 2, 3
REG_HOME, REG_SEARCHING, REG_ROAMING = 1, 2, 5
IPV4, IPV6, IPV4V6 = 1, 2, 4
METHOD_STATIC = 2
APN_TYPE_MMS = 1 << 3
BEARER_DEFAULT, BEARER_DEFAULT_ATTACH = 1, 2
STORAGE_UNKNOWN, STORAGE_SM, STORAGE_ME = 0, 1, 2

# ModemManager 1.24 making the 6T's QMI modem, in its seconds (read from its
# code; INIT a few seconds there): after a SIM event the ports are probed
# again REPROBE s after the old modem is removed (REPROBE_SECS), the new
# modem is initialised up to its unlock check in INIT s, and without a card
# that check is asked again RETRIES times RETRY s apart
# (MAX_UNLOCK_REQUIRED_RETRIES_NO_SIM, UNLOAD_REQUIRED_RETRY_TIMEOUT_SECS)
# unless Kario's patch 0016 sees no card in any slot. --scale makes them the
# mock's seconds.
REPROBE, INIT, RETRY, RETRIES = 2, 2.5, 2, 7
SCALE = 0.05

# Each bearer's own network interface (multiplexed, as a QMI modem's) and
# the addresses the network gives on it: IPv4, its gateway and DNS, IPv6.
LINKS = {
    "wwan0": ("100.71.32.5", "100.71.32.6", ["100.71.0.53", "100.71.0.54"], "2001:db8:4600:71::5"),
    "wwan1": ("10.199.0.5", "10.199.0.6", [], "2001:db8:4600:ff::5"),
    "wwan2": ("10.120.5.9", "10.120.5.10", ["10.120.0.53"], "2001:db8:4600:72::9"),
    "wwan3": ("10.199.1.5", "10.199.1.6", [], "2001:db8:4600:fe::5"),
}

with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "sim-network.json"), encoding="utf-8") as f:
    NET = json.load(f)

log = []

# Refuse(): the next request of these names fails with the message (Failed,
# or RefuseAs's error); with `ends` the call ends first, as ModemManager ends
# a call it could not start (reason unknown) or answer (reason error) before
# it replies.
refusals = {}
# Slow(): the next reply to these names comes this many milliseconds late
# (Hangup: CallObj.Hangup); RingOut: the next call started rings at the
# other end that much later.
slow = {}


def refuse(method, call=None):
    if method not in refusals:
        return
    message, ends, error = refusals.pop(method)
    if ends and call:
        call.to(TERMINATED, R_ERROR if method == "Accept" else R_UNKNOWN)
    if error:
        raise dbus.DBusException(message, name=error)
    raise Failed(message)


# The network's time as Modem.Time gives it (NITZ).
NETWORK_TIME = "2026-11-09T10:20:30+08:00"


def zone(minutes):
    return dbus.Dictionary({"offset": dbus.Int32(minutes), "dst-offset": dbus.Int32(0), "leap-seconds": dbus.Int32(0)},
                           signature="sv")


def mode_names(mask):
    """A mode mask as the log has it: 3g|4g, none."""
    return "|".join(n for b, n in ((MODE_2G, "2g"), (MODE_3G, "3g"), (MODE_4G, "4g"), (MODE_5G, "5g")) if mask & b) or "none"


def modes(pair):
    return dbus.Struct((dbus.UInt32(pair[0]), dbus.UInt32(pair[1])), signature="uu")


class Failed(dbus.DBusException):
    _dbus_error_name = MM + ".Error.Core.Failed"


class WrongState(dbus.DBusException):
    _dbus_error_name = MM + ".Error.Core.WrongState"


class Offline(dbus.DBusException):
    """A QMI modem held offline refusing to power up, as ModemManager 1.24
    answers it (mm-broadband-modem-qmi.c: InvalidTransition as Retry; its
    D-Bus message as report 019's journal has it)."""
    _dbus_error_name = MM + ".Error.Core.Retry"

    def __init__(self):
        super().__init__("Retry: Invalid transition")


class Aborted(dbus.DBusException):
    _dbus_error_name = MM + ".Error.Core.Aborted"


class Unsupported(dbus.DBusException):
    _dbus_error_name = MM + ".Error.Core.Unsupported"


class IncorrectPassword(dbus.DBusException):
    _dbus_error_name = MM + ".Error.MobileEquipment.IncorrectPassword"


class Unauthorized(dbus.DBusException):
    _dbus_error_name = MM + ".Error.Core.Unauthorized"


class CmeNotFound(dbus.DBusException):
    _dbus_error_name = MM + ".Error.MobileEquipment.NotFound"


class NotFound(dbus.DBusException):
    _dbus_error_name = MM + ".Error.Core.NotFound"


class AccessDenied(dbus.DBusException):
    _dbus_error_name = "org.freedesktop.DBus.Error.AccessDenied"


class Systemd(dbus.service.Object):
    def __init__(self, bus):
        super().__init__(bus, SYSTEMD_PATH)
        self.resets = []  # the units reset, in order
        self.refusing = False

    @dbus.service.method(SYSTEMD + ".Manager", in_signature="s")
    def ResetFailedUnit(self, unit):
        if self.refusing:
            self.refusing = False
            raise AccessDenied("Access denied")
        self.resets.append(str(unit))

    @dbus.service.method(SYSTEMD_CTL, out_signature="as")
    def Resets(self):
        return dbus.Array(self.resets, signature="s")

    @dbus.service.method(SYSTEMD_CTL)
    def Refuse(self):
        self.refusing = True


class Obj(dbus.service.Object):
    def __init__(self, bus, path, props):
        super().__init__(bus, path)
        self.path = dbus.ObjectPath(path)
        self.props = props

    @dbus.service.method(PROPS, in_signature="ss", out_signature="v")
    def Get(self, iface, name):
        return self.props[iface][name]

    @dbus.service.method(PROPS, in_signature="s", out_signature="a{sv}")
    def GetAll(self, iface):
        return dbus.Dictionary(self.props.get(iface, {}), signature="sv")

    @dbus.service.signal(PROPS, signature="sa{sv}as")
    def PropertiesChanged(self, iface, changed, invalidated):
        pass

    def set(self, iface, **changed):
        self.props[iface].update(changed)
        self.PropertiesChanged(iface, dbus.Dictionary(changed, signature="sv"), dbus.Array([], signature="s"))


class CallObj(Obj):
    def __init__(self, bus, path, modem, number, direction, state):
        super().__init__(bus, path, {CALL: {
            "State": dbus.Int32(state), "StateReason": dbus.Int32(0), "Direction": dbus.Int32(direction),
            "Number": dbus.String(number), "Multiparty": dbus.Boolean(False),
        }})
        self.modem = modem
        # ModemManager on QMI knows a call by the modem's index: one placed
        # (CreateCall's, state unknown) has it only from Start's answer.
        self.indexed = state != 0
        self.releasing = False

    @property
    def state(self):
        return int(self.props[CALL]["State"])

    def to(self, new, reason):
        old = self.state
        self.set(CALL, State=dbus.Int32(new), StateReason=dbus.Int32(reason))
        self.StateChanged(dbus.Int32(old), dbus.Int32(new), dbus.UInt32(reason))

    def network(self, new, reason):
        """A change the network makes. ModemManager 1.24 on a QMI modem
        hears of it only from the modem's All Call Status indications
        (mm-broadband-modem-qmi.c, all_call_status_indication_cb; it polls
        no call list, modem_voice_check_support), whose handler it connects
        and registers for as it enables the modem
        (common_voice_setup_cleanup_unsolicited_events and
        common_voice_enable_disable_unsolicited_events, from
        mm_iface_modem_voice_enable) and drops as it disables it. A failed
        or locked modem is never enabled; Kario's patch 0029 enables them
        as ModemManager makes it (mm-broadband-modem.c, initialize_step,
        INITIALIZE_STEP_IFACE_VOICE_LIMITED; Root.LimitedVoiceEvents)."""
        if self.modem.voice_events:
            self.to(new, reason)

    @dbus.service.signal(CALL, signature="iiu")
    def StateChanged(self, old, new, reason):
        pass

    @dbus.service.method(CALL, async_callbacks=("ok", "err"))
    def Start(self, ok, err):
        log.append("Start " + self.props[CALL]["Number"])
        if self.state != 0:
            raise Failed("call already started")
        if int(self.modem.props[MODEM]["PowerState"]) != POWER_ON:
            raise Failed("Couldn't start call: the radio is off (low power)")
        refuse("Start", self)
        self.to(DIALING, R_OUTGOING)
        number = str(self.props[CALL]["Number"])
        if number.endswith("404"):
            # The network ends it before it rings, as on 4G without IMS.
            GLib.timeout_add(300, lambda: self.state == DIALING and self.network(TERMINATED, R_TERMINATED) and False)
        else:
            GLib.timeout_add(100 + slow.pop("RingOut", 0), lambda: self.state == DIALING and self.network(RINGING_OUT, R_OUTGOING) and False)
        if number.endswith("000"):
            GLib.timeout_add(300, lambda: self.state == RINGING_OUT and self.network(TERMINATED, R_BUSY) and False)
        delay = slow.pop("Start", 0)
        if not delay:
            self.indexed = True
            ok()
            return

        # A slow modem: the reply comes late, an error if the call ended meanwhile.
        def answered():
            self.indexed = True
            if self.state == TERMINATED:
                err(Failed("call ended"))
            else:
                ok()
        GLib.timeout_add(delay, lambda: answered() and False)

    @dbus.service.method(CALL, in_signature="s")
    def SendDtmf(self, dtmf):
        log.append("SendDtmf " + str(dtmf))
        if self.state != ACTIVE:
            raise Failed("call not active")

    @dbus.service.method(CALL)
    def Accept(self):
        log.append("Accept " + self.props[CALL]["Number"])
        if self.state != RINGING_IN:
            raise Failed("not ringing")
        refuse("Accept", self)
        self.to(ACTIVE, R_ACCEPTED)

    # Slow("Hangup"): the modem answers End Call late, releasing the call
    # meanwhile (HoldAndAccept passes it over). ModemManager 1.24 ends the
    # call as the answer comes, whatever it is, then replies
    # (mm-base-call.c, handle_hangup_ready); it places other calls meanwhile.
    @dbus.service.method(CALL, async_callbacks=("ok", "err"))
    def Hangup(self, ok, err):
        log.append("Hangup " + self.props[CALL]["Number"])
        if self.state == TERMINATED:
            raise Failed("already ended")
        refuse("Hangup")

        def answered():
            if self.path in self.modem.calls and self.state != TERMINATED:
                self.to(TERMINATED, R_TERMINATED)
            if not self.indexed:
                # ModemManager ends it all the same, and the modem dials on.
                log.append("Dialling on " + self.props[CALL]["Number"])
                err(Failed("Couldn't hangup call: Invalid call index"))
            else:
                ok()
        delay = slow.pop("Hangup", 0)
        if not delay:
            answered()
            return
        self.releasing = True
        GLib.timeout_add(delay, lambda: answered() and False)


class SmsObj(Obj):
    """kept: its entry in the modem's storage (Root.stored), None for a
    message stored nowhere (one telephonyd sends)."""

    def __init__(self, bus, path, number, text, state, timestamp="", storage=STORAGE_UNKNOWN, kept=None):
        super().__init__(bus, path, {SMS: {
            "State": dbus.UInt32(state), "PduType": dbus.UInt32(1 if state in (2, 3) else 2),
            "Number": dbus.String(number), "Text": dbus.String(text), "Timestamp": dbus.String(timestamp),
            "Data": dbus.Array([], signature="y"), "Class": dbus.Int32(-1), "Storage": dbus.UInt32(storage),
        }})
        self.kept = kept

    @dbus.service.method(PROPS, in_signature="s", out_signature="a{sv}")
    def GetAll(self, iface):
        """Refuse("SmsGetAll", ...): the next read of a message fails, as
        ModemManager's does when it is busy."""
        if iface == SMS:
            refuse("SmsGetAll")
        return dbus.Dictionary(self.props.get(iface, {}), signature="sv")

    @dbus.service.method(SMS, async_callbacks=("ok", "err"))
    def Send(self, ok, err):
        """Slow("Send", ms): the network takes that long to take it."""
        log.append("Send " + self.props[SMS]["Number"])
        number = str(self.props[SMS]["Number"])

        def done():
            if number.endswith("999"):
                err(Failed("network rejected the message"))
                return False
            self.set(SMS, State=dbus.UInt32(4))
            self.set(SMS, State=dbus.UInt32(5))
            # The recipient's phone took it (a status report); 998 never does.
            if self.props[SMS].get("DeliveryReportRequest") and not number.endswith("998"):
                GLib.timeout_add(200, lambda: self.set(SMS, DeliveryState=dbus.UInt32(0)) and False)
            ok()
            return False
        delay = slow.pop("Send", 0)
        if delay:
            GLib.timeout_add(delay, done)
        else:
            done()


class CbmObj(Obj):
    def __init__(self, bus, path, channel, code, text):
        super().__init__(bus, path, {CBM: {
            "State": dbus.UInt32(2), "Text": dbus.String(text), "Channel": dbus.UInt32(channel),
            "MessageCode": dbus.UInt32(code), "Update": dbus.UInt32(0),
        }})

    @dbus.service.method(PROPS, in_signature="s", out_signature="a{sv}")
    def GetAll(self, iface):
        """Refuse("CbmGetAll", ...): the next read of a cell broadcast fails,
        as a message's does (SmsObj.GetAll)."""
        if iface == CBM:
            refuse("CbmGetAll")
        return dbus.Dictionary(self.props.get(iface, {}), signature="sv")


def ip_config(method, address, prefix, gateway, dns):
    c = {"method": dbus.UInt32(method), "mtu": dbus.UInt32(1400)}
    if address:
        c.update(address=dbus.String(address), prefix=dbus.UInt32(prefix))
    if gateway:
        c["gateway"] = dbus.String(gateway)
    for i, d in enumerate(dns, 1):
        c["dns%d" % i] = dbus.String(d)
    return dbus.Dictionary(c, signature="sv")


class BearerObj(Obj):
    """A bearer, up on its interface (LINKS) with the addresses a QMI modem
    reports for the IP type asked for: IPv4 static, IPv6 static with its /64
    and no gateway (router advertisements bring the route). The LTE attach's
    (BEARER_DEFAULT_ATTACH) has no interface. One of a modem's profile
    (profile-id: Modem.CreateBearer's, as 81voltd asks) is refused by
    Bearer.Connect while another of that profile is up, as a QMI modem
    refuses a second call on it (call-already-present: report 019)."""

    def __init__(self, bus, path, props, iface="wwan0", kind=BEARER_DEFAULT, modem=None):
        self.modem = modem
        family = int(props.get("ip-type", IPV4V6))
        none = ip_config(0, "", 0, "", [])
        a4, gw, dns, a6 = LINKS.get(iface, LINKS["wwan0"])
        v4 = ip_config(METHOD_STATIC, a4, 30, gw, dns)
        v6 = ip_config(METHOD_STATIC, a6, 64, "", ["2001:db8:4600::53"])
        super().__init__(bus, path, {BEARER: {
            "Connected": dbus.Boolean(True), "Interface": dbus.String(iface), "BearerType": dbus.UInt32(kind),
            "Ip4Config": v4 if family in (IPV4, IPV4V6) else none,
            "Ip6Config": v6 if family in (IPV6, IPV4V6) else none,
            "Properties": dbus.Dictionary(props, signature="sv"),
        }})

    def allows_roaming(self):
        return bool(self.props[BEARER]["Properties"].get("allow-roaming", True))

    def apn(self):
        return str(self.props[BEARER]["Properties"].get("apn", ""))

    def up(self):
        return bool(self.props[BEARER]["Connected"])

    def connect(self, on):
        if self.up() != on:
            self.set(BEARER, Connected=dbus.Boolean(on))

    def profile(self):
        return int(self.props[BEARER]["Properties"].get("profile-id", -1))

    @dbus.service.method(BEARER)
    def Connect(self):
        if self.modem:
            log.append("Bearer.Connect profile-id=%d" % self.profile())
            if self.profile() >= 0 and any(b is not self and b.up() and b.profile() == self.profile()
                                           for b in self.modem.bearers.values()):
                raise Failed("Couldn't start network: QMI protocol error (14): 'CallFailed': call-already-present")
        self.connect(True)
        if self.modem:
            self.modem.set(MODEM, State=dbus.Int32(CONNECTED))

    @dbus.service.method(BEARER)
    def Disconnect(self):
        self.connect(False)
        if self.modem:
            self.modem.settle()


class SimObj(Obj):
    """Asks for its PIN when locked: three tries, then the PUK 12345678 (ten
    tries). Its PIN is 1234 and its lock off until LockSim or EnablePin."""

    def __init__(self, bus, path, modem):
        super().__init__(bus, path, {SIM: {"SimIdentifier": dbus.String("89860000000000000000"),
                                           "OperatorIdentifier": dbus.String(NET["sim_mcc"] + NET["sim_mnc"]),
                                           "OperatorName": dbus.String(NET["spn"]),
                                           "Gid1": dbus.Array([], signature="y"),
                                           "EmergencyNumbers": dbus.Array(modem.root.sim_ecc, signature="s")}})
        self.modem = modem
        self.pin = None
        self.code = "1234"

    def tries(self, lock, left):
        self.modem.set(MODEM, UnlockRequired=dbus.UInt32(lock),
                       UnlockRetries=dbus.Dictionary({dbus.UInt32(lock): dbus.UInt32(left)}, signature="uu"))

    def unlocked(self):
        self.pin = None
        self.modem.set(MODEM, UnlockRequired=dbus.UInt32(LOCK_NONE),
                       UnlockRetries=dbus.Dictionary({}, signature="uu"))
        self.modem.set(MODEM, State=dbus.Int32(DISABLED))

    @dbus.service.method(SIM, in_signature="s")
    def SendPin(self, pin):
        log.append("SendPin")
        lock = int(self.modem.props[MODEM]["UnlockRequired"])
        if lock != LOCK_PIN:
            raise Failed("no PIN asked for")
        if pin == self.pin:
            return self.unlocked()
        left = int(self.modem.props[MODEM]["UnlockRetries"][dbus.UInt32(LOCK_PIN)]) - 1
        if left:
            self.tries(LOCK_PIN, left)
        else:
            self.tries(LOCK_PUK, 10)
        raise IncorrectPassword("Incorrect password")

    @dbus.service.method(SIM, in_signature="ss")
    def SendPuk(self, puk, pin):
        log.append("SendPuk")
        if puk != "12345678":
            raise IncorrectPassword("Incorrect password")
        self.code = str(pin)
        self.unlocked()

    def facility(self, on):
        self.modem.set(GPP, EnabledFacilityLocks=dbus.UInt32(1 if on else 0))

    @dbus.service.method(SIM, in_signature="sb")
    def EnablePin(self, pin, enabled):
        log.append("EnablePin %s" % bool(enabled))
        if pin != self.code:
            raise IncorrectPassword("Incorrect password")
        self.facility(enabled)

    @dbus.service.method(SIM, in_signature="ss")
    def ChangePin(self, old, new):
        log.append("ChangePin")
        if not int(self.modem.props[GPP]["EnabledFacilityLocks"]) & 1:
            raise Failed("the PIN lock is off")
        if old != self.code:
            raise IncorrectPassword("Incorrect password")
        self.code = str(new)


class CellBroadcastIface(dbus.service.Object):
    """The modem's CellBroadcast interface. Its List, Delete and Added share
    their names with Messaging's: dbus-python finds a method by its Python
    name, then the interface, along the class hierarchy."""

    @dbus.service.method(CELLBROADCAST, in_signature="a(uu)")
    def SetChannels(self, channels):
        log.append("SetChannels " + ",".join("%d-%d" % (int(a), int(b)) for a, b in channels))
        self.set(CELLBROADCAST, Channels=dbus.Array(channels, signature="(uu)"))

    @dbus.service.method(CELLBROADCAST, out_signature="ao")
    def List(self):
        return dbus.Array(list(self.cbms), signature="o")

    @dbus.service.method(CELLBROADCAST, in_signature="o")
    def Delete(self, path):
        """Refuse("DeleteCbm", ...): it fails, the cell broadcast kept. One
        it does not have is NotFound, as in ModemManager 1.24."""
        log.append("DeleteCbm " + str(self.cbms[path].props[CBM]["Text"]) if path in self.cbms else "DeleteCbm ?")
        refuse("DeleteCbm")
        if path not in self.cbms:
            raise NotFound("No CBM found with path '%s'" % path)
        self.cbms.pop(path).remove_from_connection()
        self.set(CELLBROADCAST, CellBroadcasts=dbus.Array(list(self.cbms), signature="o"))

    @dbus.service.signal(CELLBROADCAST, signature="o")
    def Added(self, path):
        pass


class ModemObj(Obj, CellBroadcastIface):
    def __init__(self, bus, path, root):
        super().__init__(bus, path, {
            MODEM: {"State": dbus.Int32(DISABLED), "SignalQuality": dbus.Struct((dbus.UInt32(0), True), signature="ub"),
                    "AccessTechnologies": dbus.UInt32(0), "OwnNumbers": dbus.Array(["+8613012345678"], signature="s"),
                    "Manufacturer": dbus.String("Kario mock"), "UnlockRequired": dbus.UInt32(LOCK_NONE),
                    "UnlockRetries": dbus.Dictionary({}, signature="uu"), "StateFailedReason": dbus.UInt32(0),
                    "Sim": dbus.ObjectPath(path.replace("/Modem/", "/SIM/")),
                    "EquipmentIdentifier": dbus.String("351234567890124"), "PowerState": dbus.UInt32(POWER_ON),
                    "Ports": dbus.Array([("cdc-wdm0", dbus.UInt32(PORT_QMI)), ("wwan0", dbus.UInt32(PORT_NET))], signature="(su)"),
                    "Bearers": dbus.Array([], signature="o"),
                    "SupportedModes": dbus.Array([modes(p) for p in SUPPORTED_MODES], signature="(uu)"),
                    "CurrentModes": modes(root.modes)},
            GPP: {"RegistrationState": dbus.UInt32(0), "OperatorName": dbus.String(""), "EnabledFacilityLocks": dbus.UInt32(0),
                  "InitialEpsBearer": dbus.ObjectPath("/"), "InitialEpsBearerSettings": dbus.Dictionary(root.eps, signature="sv")},
            USSD: {"State": dbus.UInt32(USSD_IDLE), "NetworkNotification": dbus.String(""),
                   "NetworkRequest": dbus.String("")},
            VOICE: {"Calls": dbus.Array([], signature="o"), "EmergencyOnly": dbus.Boolean(False)},
            MESSAGING: {"Messages": dbus.Array([], signature="o"),
                        "SupportedStorages": dbus.Array([STORAGE_SM, STORAGE_ME], signature="u"),
                        "DefaultStorage": dbus.UInt32(STORAGE_ME)},
            CELLBROADCAST: {"CellBroadcasts": dbus.Array([], signature="o"),
                            "Channels": dbus.Array([], signature="(uu)")},
            TIME: {"NetworkTimezone": zone(NET["nitz_offset"])},
        })
        self.root = root
        self.calls = {}
        self.sms = {}
        self.listed = False  # ModemManager's SMS list made (the modem enabled)
        self.voice_events = False  # ModemManager hears what the network does to calls (CallObj.network)
        self.cbms = {}
        self.sim = SimObj(bus, path.replace("/Modem/", "/SIM/"), self)
        self.ussd = None  # the session waiting for Respond: None | "menu" | "network"
        self.bearers = {}
        self.attach = None  # the initial EPS bearer
        self.cscs, self.cpbs = "GSM", "ME"
        # Disabled for a SIM card taken out, then removed (Root.TakeSim):
        # ModemManager's override lock refuses any other request meanwhile
        # (mm-base-modem.c, mm_base_modem_operation_lock).
        self.going = False

    def state(self):
        return int(self.props[MODEM]["State"])

    def set(self, iface, **changed):
        """While the test holds it (Root.HoldRegistered), Modem.State stops
        short of registered; the rest of the change goes out."""
        if iface == MODEM and self.root.holding and int(changed.get("State", 0)) >= REGISTERED > self.state():
            self.root.held = changed.pop("State")
            if not changed:
                return
        super().set(iface, **changed)

    @dbus.service.method(MODEM, in_signature="su", out_signature="s")
    def Command(self, cmd, timeout):
        """The AT commands telephonyd sends, answered like a modem behind
        ModemManager --debug (the final OK left out): the character set and
        the SIM's phone book (sim_contacts), numbers and names in UCS2 hex
        after AT+CSCS="UCS2" as some modems send them."""
        cmd = str(cmd)
        log.append("Command " + cmd)
        if not self.root.debug:
            raise Unauthorized("Cannot send AT command to modem: operation only allowed in debug mode")
        if cmd == "AT+CSCS?":
            return '+CSCS: "%s"' % self.cscs
        if cmd.startswith('AT+CSCS="') and cmd.endswith('"'):
            self.cscs = cmd[len('AT+CSCS="'):-1]
            return ""
        if cmd == 'AT+CPBS="SM"':
            if self.state() == LOCKED:
                raise Failed("SIM PIN required")
            self.cpbs = "SM"
            return ""
        if cmd == "AT+CPBR=?":
            return "+CPBR: (1-250),40,14"
        if cmd.startswith("AT+CPBR=") and self.cpbs == "SM":
            book = self.root.sim_book
            if not book:
                raise CmeNotFound("Not found")

            def enc(s):
                return s.encode("utf-16-be").hex().upper() if self.cscs == "UCS2" else s
            lines = []
            for i, c in enumerate(book, 1):
                number = c["number"]
                kind = 145 if number.startswith("+") else 129
                lines.append('+CPBR: %d,"%s",%d,"%s"' % (i, enc(number.lstrip("+")), kind, enc(c["name"])))
            return "\r\n".join(lines)
        raise Failed("unknown AT command " + cmd)

    @dbus.service.method(MODEM, in_signature="b", async_callbacks=("ok", "err"))
    def Enable(self, on, ok, err):
        """Slow("Enable", ms): ModemManager takes the request that late (its
        authorization, a busy modem), the modem as it was meanwhile;
        Refuse("Enable"): it fails, the modem left as it was. As ModemManager
        1.24, a failed modem takes neither (mm-iface-modem.c,
        handle_enable_auth_ready), and a locked one is never enabled
        (mm-broadband-modem.c, enable) but takes Enable(false), doing
        nothing (disabling_wait_for_final_state_ready). Held offline
        (HoldOffline), Enable(true) is refused with Core.Retry."""
        log.append("Enable %s" % bool(on))
        if self.going:
            raise Aborted("Operation aborted")
        refuse("Enable")
        if on and self.root.offline:
            raise Offline()
        if self.state() == FAILED:
            raise WrongState("modem in failed state")
        if self.state() == LOCKED:
            if on:
                raise WrongState("Cannot enable modem: device locked")
            ok()
            return

        def run():
            self.enable(on)
            ok()
            return False
        delay = slow.pop("Enable", 0)
        if delay:
            GLib.timeout_add(delay, run)
        else:
            run()

    def enable(self, on):
        if not on:
            self.disable()
            return
        self.set(MODEM, State=dbus.Int32(ENABLING), PowerState=dbus.UInt32(POWER_ON))
        self.voice_events = True
        if not self.listed:
            self.list_storage()

        def registered():
            self.set(GPP, RegistrationState=dbus.UInt32(1), OperatorName=dbus.String(NET["operator"]),
                     OperatorCode=dbus.String(NET["sim_mcc"] + "00"))
            self.set(MODEM, State=dbus.Int32(REGISTERED), AccessTechnologies=dbus.UInt32(LTE),
                     SignalQuality=dbus.Struct((dbus.UInt32(70), True), signature="ub"))
            return False
        GLib.timeout_add(100, registered)

    def disable(self):
        """Like ModemManager: disabling ends the calls and the bearers."""
        for c in list(self.calls.values()):
            if c.state != TERMINATED:
                c.to(TERMINATED, R_TERMINATED)
        self.voice_events = False
        self.disconnect()
        self.drop_list()
        self.set(GPP, RegistrationState=dbus.UInt32(0), OperatorName=dbus.String(""))
        self.set(MODEM, State=dbus.Int32(DISABLED), AccessTechnologies=dbus.UInt32(0),
                 SignalQuality=dbus.Struct((dbus.UInt32(0), True), signature="ub"))

    def keep(self, number, text, state, timestamp, storage):
        """A message the modem keeps in its storage, the SIM's (sm) or its
        own (me), until it is deleted."""
        entry = {"number": number, "text": text, "state": state, "timestamp": timestamp, "storage": storage}
        self.root.stored.append(entry)
        return entry

    def list_storage(self):
        """ModemManager enabling the modem: a new SMS list, every stored
        message announced under a new path (a received one as received)."""
        self.listed = True
        for e in self.root.stored:
            self.new_sms(e["number"], e["text"], e["state"], e["timestamp"], received=e["state"] in (2, 3),
                         storage=e["storage"], kept=e)

    def drop_list(self):
        """ModemManager disabling the modem: its message objects go, with no
        Deleted and Messages left as it was; the storage keeps them."""
        self.listed = False
        for path in list(self.sms):
            self.sms.pop(path).remove_from_connection()

    @dbus.service.method(MODEM, in_signature="u")
    def SetPowerState(self, state):
        """As ModemManager 1.24 (handle_set_power_state_auth_ready in
        mm-iface-modem.c): low in any state, an enabled modem disabled
        after; on only disabled or failed (no SIM), and locked with Kario's
        patch 0028 (Root.LockedPowerUp); off only failed, locked or
        disabled. Refuse("SetPowerState"): it fails, the power state left
        as it was; held offline (HoldOffline), any is refused with
        Core.Retry."""
        log.append("SetPowerState %d" % int(state))
        if self.going:
            raise Aborted("Operation aborted")
        refuse("SetPowerState")
        if self.root.offline:
            raise Offline()
        st = self.state()
        if state == POWER_ON and self.root.locked_power and st not in (DISABLED, FAILED, LOCKED):
            raise WrongState("Must be in locked, disabled or failed state")
        if state == POWER_ON and not self.root.locked_power and st not in (DISABLED, FAILED):
            raise WrongState("Must be in disabled or failed state")
        if state == POWER_OFF and st not in (FAILED, LOCKED, DISABLED):
            raise WrongState("Modem either enabled or initializing")
        self.set(MODEM, PowerState=dbus.UInt32(state))
        if state == POWER_LOW and st > DISABLED:
            self.disable()

    @dbus.service.method(MODEM, in_signature="(uu)")
    def SetCurrentModes(self, pair):
        """As ModemManager 1.24 (mm-iface-modem.c,
        handle_set_current_modes_auth_ready, mm_iface_modem_set_current_modes):
        refused below disabled (a failed or locked modem) and for modes the
        modem does not support (SupportedModes), the modes it has already
        answered at once, and the modem keeps the new ones in its own memory
        (Root.modes: a QMI modem's permanent system selection preference),
        across its removal too. Refuse("SetCurrentModes"): it fails, the
        modes left as they were."""
        want = (int(pair[0]), int(pair[1]))
        log.append("SetCurrentModes %s preferred=%s" % (mode_names(want[0]), mode_names(want[1])))
        if self.going:
            raise Aborted("Operation aborted")
        refuse("SetCurrentModes")
        if self.state() < DISABLED:
            raise WrongState("modem in %s state" % ("failed" if self.state() == FAILED else "locked"))
        if want not in SUPPORTED_MODES:
            raise Unsupported("The given combination of allowed and preferred modes is not supported")
        if want == self.root.modes:
            return
        self.root.modes = want
        self.set(MODEM, CurrentModes=modes(want))

    @dbus.service.method(SIMPLE, in_signature="a{sv}", out_signature="o")
    def Connect(self, props):
        """Like ModemManager: a bearer that may not roam is refused while
        roaming; a bearer with the same properties is connected again rather
        than made anew. An MMS bearer has an interface of its own.
        Refuse("Connect"): the network refuses the connection."""
        entry = "Connect apn=%s ip-type=%s apn-type=%s allow-roaming=%d" % (
            props.get("apn", "-"), int(props.get("ip-type", 0)), int(props.get("apn-type", 0)), bool(props.get("allow-roaming", True)))
        if "allowed-auth" in props:
            entry += " auth=%d user=%s" % (int(props["allowed-auth"]), props.get("user", ""))
        log.append(entry)
        refuse("Connect")
        if self.state() < REGISTERED:
            raise WrongState("not registered")
        if int(self.props[GPP]["RegistrationState"]) == REG_ROAMING and not props.get("allow-roaming", True):
            raise Failed("Roaming not allowed")
        same = [b for b in self.bearers.values() if dict(b.props[BEARER]["Properties"]) == dict(props)]
        if same:
            same[0].connect(True)
            self.set(MODEM, State=dbus.Int32(CONNECTED))
            return same[0].path
        iface = "wwan2" if int(props.get("apn-type", 0)) & APN_TYPE_MMS else "wwan0"
        return self.add_bearer(props, iface)

    def add_bearer(self, props, iface):
        path = "%s/Bearer/%d" % (ROOT, self.root.next_id())
        self.bearers[path] = BearerObj(self.connection, path, props, iface)
        self.set(MODEM, Bearers=dbus.Array(list(self.bearers), signature="o"), State=dbus.Int32(CONNECTED))
        return dbus.ObjectPath(path)

    @dbus.service.method(MODEM, in_signature="a{sv}", out_signature="o")
    def CreateBearer(self, props):
        """As 81voltd asks for its IMS bearer (an APN, one IP family, the
        modem's profile): one of its own, down until Bearer.Connect."""
        log.append("CreateBearer apn=%s ip-type=%d profile-id=%d" % (
            props.get("apn", "-"), int(props.get("ip-type", 0)), int(props.get("profile-id", -1))))
        path = "%s/Bearer/%d" % (ROOT, self.root.next_id())
        b = BearerObj(self.connection, path, props, "wwan1", modem=self)
        b.props[BEARER]["Connected"] = dbus.Boolean(False)
        self.bearers[path] = b
        self.set(MODEM, Bearers=dbus.Array(list(self.bearers), signature="o"))
        return dbus.ObjectPath(path)

    @dbus.service.method(MODEM, in_signature="o")
    def DeleteBearer(self, path):
        """Like ModemManager: disconnected if up, and gone."""
        log.append("DeleteBearer " + path)
        if path not in self.bearers:
            raise Failed("no such bearer")
        self.bearers.pop(path).remove_from_connection()
        self.set(MODEM, Bearers=dbus.Array(list(self.bearers), signature="o"))
        self.settle()

    def settle(self):
        if self.state() == CONNECTED and not any(b.up() for b in self.bearers.values()):
            self.set(MODEM, State=dbus.Int32(REGISTERED))

    def disconnect(self):
        for b in self.bearers.values():
            b.connect(False)
        self.settle()

    @dbus.service.method(SIMPLE, in_signature="o")
    def Disconnect(self, path):
        """"/" disconnects every bearer, a bearer's path that one alone."""
        if path == "/":
            log.append("Disconnect all")
            self.disconnect()
            return
        if path not in self.bearers:
            raise Failed("no such bearer")
        b = self.bearers[path]
        log.append("Disconnect " + b.apn())
        b.connect(False)
        self.settle()

    @dbus.service.method(GPP, in_signature="a{sv}")
    def SetInitialEpsBearerSettings(self, settings):
        """Like ModemManager: on an enabled modem the radio goes down and up
        again to apply them, the phone attaches anew (its bearers drop) with
        the new initial EPS bearer; a disabled one's radio is off already,
        and it stays as it is. The settings stay in the modem (Root.eps)."""
        entry = "SetInitialEpsBearerSettings apn=%s ip-type=%d" % (settings.get("apn", ""), int(settings.get("ip-type", 0)))
        if "allowed-auth" in settings:
            entry += " auth=%d user=%s" % (int(settings["allowed-auth"]), settings.get("user", ""))
        log.append(entry)
        enabled = self.state() >= ENABLED
        reg, code = self.props[GPP]["RegistrationState"], self.props[GPP].get("OperatorCode", dbus.String(""))
        if enabled:
            self.disconnect()
            self.set(GPP, RegistrationState=dbus.UInt32(0))
            self.set(MODEM, State=dbus.Int32(ENABLED))
        self.root.eps = {k: v for k, v in settings.items() if k != "password"}
        if self.attach:
            self.attach.remove_from_connection()
        path = "%s/Bearer/%d" % (ROOT, self.root.next_id())
        self.attach = BearerObj(self.connection, path, self.root.eps, "", BEARER_DEFAULT_ATTACH)
        self.set(GPP, InitialEpsBearerSettings=dbus.Dictionary(self.root.eps, signature="sv"), InitialEpsBearer=dbus.ObjectPath(path))
        if not enabled:
            return

        def attached():
            self.set(GPP, RegistrationState=reg, OperatorCode=code)
            self.set(MODEM, State=dbus.Int32(REGISTERED))
            return False
        GLib.timeout_add(300, attached)

    @dbus.service.method(TIME, out_signature="s")
    def GetNetworkTime(self):
        return NETWORK_TIME

    @dbus.service.signal(TIME, signature="s")
    def NetworkTimeChanged(self, time):
        pass

    def new_call(self, number, direction, state):
        path = "%s/Call/%d" % (ROOT, self.root.next_id())
        c = CallObj(self.connection, path, self, number, direction, state)
        self.calls[path] = c
        self.set(VOICE, Calls=dbus.Array(list(self.calls), signature="o"))
        self.CallAdded(c.path)
        return c

    def drop_call(self, path):
        c = self.calls.pop(path)
        c.remove_from_connection()
        self.set(VOICE, Calls=dbus.Array(list(self.calls), signature="o"))
        self.CallDeleted(c.path)

    def authorize(self, number):
        """As ModemManager 1.24 (mm_iface_modem_voice_authorize_outgoing_call):
        below registered (EmergencyOnly) only 112, 911, the SIM's
        EmergencyNumbers and, without a SIM, 000, 08, 110, 999, 118 and 119
        are called; with Kario's patch 0017 (Root.listed) the numbers
        MM_EMERGENCY_NUMBERS_FILE lists too."""
        if self.state() >= REGISTERED or number in ("112", "911"):
            return
        path = os.environ.get("MM_EMERGENCY_NUMBERS_FILE")
        if self.root.listed and path and os.path.exists(path):
            with open(path, encoding="utf-8") as f:
                if number in f.read().split():
                    return
        no_sim = self.props[MODEM]["Sim"] == "/" or (
            self.state() == FAILED and int(self.props[MODEM]["StateFailedReason"]) == FAILED_SIM_MISSING)
        if number in (("000", "08", "110", "999", "118", "119") if no_sim else self.sim.props[SIM]["EmergencyNumbers"]):
            return
        raise Unauthorized("only emergency calls allowed")

    @dbus.service.method(MODEM, out_signature="aa{sv}")
    def GetCellInfo(self):
        """The cells within reach (Root.cells, the first serving), as
        ModemManager 1.24 answers only an enabled modem and, with Kario's
        patch 0018, one failed for want of a SIM or locked. Not in Log():
        telephonyd asks whenever a modem settles off the network."""
        st = self.state()
        if st < ENABLED and st != LOCKED and not (st == FAILED and int(self.props[MODEM]["StateFailedReason"]) == FAILED_SIM_MISSING):
            raise WrongState("modem in a state below enabled")
        return dbus.Array([dbus.Dictionary({"cell-type": dbus.UInt32(5), "serving": dbus.Boolean(i == 0), "operator-id": dbus.String(op)},
                                           signature="sv") for i, op in enumerate(self.root.cells)], signature="a{sv}")

    @dbus.service.method(VOICE, in_signature="a{sv}", out_signature="o", async_callbacks=("ok", "err"))
    def CreateCall(self, props, ok, err):
        log.append("CreateCall " + props["number"])
        refuse("CreateCall")
        self.authorize(str(props["number"]))
        path = self.new_call(str(props["number"]), 2, 0).path
        delay = slow.pop("CreateCall", 0)
        if not delay:
            ok(path)
            return
        GLib.timeout_add(delay, lambda: ok(path) and False)

    @dbus.service.method(VOICE, in_signature="o")
    def DeleteCall(self, path):
        log.append("DeleteCall")
        if path not in self.calls:
            raise Failed("no such call")
        self.drop_call(path)

    @dbus.service.method(VOICE, out_signature="ao")
    def ListCalls(self):
        return dbus.Array(list(self.calls), signature="o")

    @dbus.service.method(VOICE)
    def HoldAndAccept(self):
        log.append("HoldAndAccept")
        refuse("HoldAndAccept")
        calls = [c for c in self.calls.values() if not c.releasing]
        active = [c for c in calls if c.state == ACTIVE]
        rest = [c for c in calls if c.state == WAITING] + [c for c in calls if c.state == HELD]
        for c in active:
            c.to(HELD, R_ACCEPTED)
        if rest:
            rest[0].to(ACTIVE, R_ACCEPTED)

    def ask_network(self, what):
        """ModemManager 1.24 hands these to the modem whatever its state
        (handle_call_waiting_query, handle_call_waiting_setup); the modem
        asks the network, which answers a registered phone only."""
        if self.state() < REGISTERED:
            raise Failed("Couldn't %s: no network" % what)

    @dbus.service.method(VOICE, out_signature="b", async_callbacks=("ok", "err"))
    def CallWaitingQuery(self, ok, err):
        log.append("CallWaitingQuery")
        refuse("CallWaitingQuery")
        self.ask_network("query call waiting")
        on = dbus.Boolean(self.root.call_waiting)
        delay = slow.pop("CallWaitingQuery", 0)
        if not delay:
            ok(on)
            return
        GLib.timeout_add(delay, lambda: ok(on) and False)

    @dbus.service.method(VOICE, in_signature="b")
    def CallWaitingSetup(self, enable):
        log.append("CallWaitingSetup %s" % bool(enable))
        refuse("CallWaitingSetup")
        self.ask_network("setup call waiting")
        self.root.call_waiting = bool(enable)

    @dbus.service.signal(VOICE, signature="o")
    def CallAdded(self, path):
        pass

    @dbus.service.signal(VOICE, signature="o")
    def CallDeleted(self, path):
        pass

    def new_sms(self, number, text, state, timestamp="", announce=True, received=False, storage=STORAGE_UNKNOWN, kept=None):
        path = "%s/SMS/%d" % (ROOT, self.root.next_id())
        s = SmsObj(self.connection, path, number, text, state, timestamp, storage, kept)
        self.sms[path] = s
        self.set(MESSAGING, Messages=dbus.Array(list(self.sms), signature="o"))
        if announce:
            self.Added(s.path, received)
        return s

    @dbus.service.method(MESSAGING, in_signature="a{sv}", out_signature="o")
    def Create(self, props):
        log.append("Create %s %s" % (props["number"], props["text"]))
        s = self.new_sms(str(props["number"]), str(props["text"]), 0)
        s.props[SMS]["DeliveryReportRequest"] = dbus.Boolean(bool(props.get("delivery-report-request", False)))
        return s.path

    @dbus.service.method(MESSAGING, in_signature="o")
    def Delete(self, path):
        """Refuse("Delete", ...): it fails, the message kept (the modem busy).
        One it does not have (deleted, or dropped with the list as the modem
        was disabled) is NotFound, as in ModemManager 1.24."""
        log.append("Delete " + str(self.sms[path].props[SMS]["Text"]) if path in self.sms else "Delete ?")
        refuse("Delete")
        if path not in self.sms:
            raise NotFound("No SMS found with path '%s'" % path)
        s = self.sms.pop(path)
        s.remove_from_connection()
        self.root.stored[:] = [e for e in self.root.stored if e is not s.kept]
        self.set(MESSAGING, Messages=dbus.Array(list(self.sms), signature="o"))
        self.Deleted(dbus.ObjectPath(path))

    @dbus.service.method(MESSAGING, out_signature="ao")
    def List(self):
        return dbus.Array(list(self.sms), signature="o")

    @dbus.service.signal(MESSAGING, signature="ob")
    def Added(self, path, received):
        pass

    @dbus.service.signal(MESSAGING, signature="o")
    def Deleted(self, path):
        pass

    def new_cbm(self, channel, code, text):
        path = "%s/CBM/%d" % (ROOT, self.root.next_id())
        c = CbmObj(self.connection, path, channel, code, text)
        self.cbms[path] = c
        self.set(CELLBROADCAST, CellBroadcasts=dbus.Array(list(self.cbms), signature="o"))
        CellBroadcastIface.Added(self, c.path)

    def ussd_state(self):
        return int(self.props[USSD]["State"])

    def ussd_answer(self, text, session):
        """Like ModemManager: the session's State changes before the call returns."""
        self.ussd = session
        self.set(USSD, State=dbus.UInt32(USSD_USER_RESPONSE if session else USSD_IDLE))
        return dbus.String(text)

    @dbus.service.method(USSD, in_signature="s", out_signature="s")
    def Initiate(self, command):
        log.append("Initiate " + command)
        if self.ussd_state() != USSD_IDLE:
            raise WrongState("a USSD session is already active")
        self.set(USSD, State=dbus.UInt32(USSD_ACTIVE))
        if command in NET["ussd_answers"]:
            return self.ussd_answer(NET["ussd_answers"][command], None)
        if command == NET["ussd_menu_code"]:
            return self.ussd_answer(NET["ussd_menu"], "menu")
        return self.ussd_answer(NET["ussd_unknown"], None)

    @dbus.service.method(USSD, in_signature="s", out_signature="s")
    def Respond(self, response):
        log.append("Respond " + response)
        if self.ussd_state() != USSD_USER_RESPONSE:
            raise WrongState("the network is not waiting for a response")
        session = self.ussd
        self.set(USSD, State=dbus.UInt32(USSD_ACTIVE))
        if session == "network":
            return self.ussd_answer(NET["ussd_received"], None)
        if response in NET["ussd_menu_answers"]:
            return self.ussd_answer(NET["ussd_menu_answers"][response], None)
        return self.ussd_answer(NET["ussd_menu_retry"] + "\n" + NET["ussd_menu"], session)

    @dbus.service.method(USSD)
    def Cancel(self):
        log.append("Cancel")
        self.ussd = None
        self.set(USSD, State=dbus.UInt32(USSD_IDLE))


class Root(dbus.service.Object):
    """card: in; absent (ModemManager starts without one); late:S (the modem
    sees it S of ModemManager's seconds after the start, after its unlock
    check). retry_without_card: a ModemManager without patch 0016."""

    def __init__(self, bus, card="in", scale=SCALE, retry_without_card=False):
        super().__init__(bus, ROOT)
        self.bus = bus
        self.ids = 0
        self.modems = 0
        self.modem = None
        self.debug = False
        self.sim_book = NET["sim_contacts"]
        self.eps = {}  # the LTE attach settings, kept in the modem across its removal
        self.stored = []  # the messages in the modem's storage, kept across its removal too
        self.modes = (MODE_2G | MODE_3G | MODE_4G, MODE_NONE)  # Modem.CurrentModes, kept across its removal too
        self.holding = False  # HoldRegistered
        self.held = None  # the Modem.State it holds back
        self.probing = None  # a probe under way: its timer
        self.scale = scale
        self.retry_without_card = retry_without_card
        self.card = card == "in"  # a card in a slot, as the modem sees it
        self.last_probe = 0.0  # ModemManager's seconds the last probe (probe()) took
        self.started = time.monotonic()
        self.made_at = 0.0  # ModemManager's seconds from its start to the last modem made
        self.listed = True  # Kario's patch 0017 (ListedNumbers)
        self.locked_power = True  # Kario's patch 0028 (LockedPowerUp)
        self.limited_voice = True  # Kario's patch 0029 (LimitedVoiceEvents)
        self.cells = [NET["sim_mcc"] + "00"]  # the networks within reach (Cells)
        self.sim_ecc = ["000"]  # the SIM's emergency numbers, EF_ECC (SimEmergencyNumbers)
        self.call_waiting = True  # the network's call waiting service for the SIM
        self.offline = False  # the modem's processor held offline (HoldOffline), across its removal too
        if self.card:
            self.add_modem()
            return
        self.probe(0)
        if card.startswith("late:"):
            self.after(float(card[len("late:"):]), self.card_in)

    def next_id(self):
        self.ids += 1
        return self.ids

    def after(self, secs, fn):
        """fn, once, `secs` of ModemManager's seconds from now."""
        return GLib.timeout_add(max(1, round(secs * 1000 * self.scale)), lambda: fn() and False)

    def probe(self, wait):
        """ModemManager making the modem `wait` s from now: initialised up to
        its unlock check, which finds the card (the modem disabled, to be
        enabled) or not; without one it is asked again RETRIES times RETRY s
        apart (retry_without_card) or, with patch 0016, not, and the modem
        fails for want of a SIM. A card that comes meanwhile is found at the
        next check."""
        start = time.monotonic()
        tries = [0]

        def check():
            if not self.card and self.retry_without_card and tries[0] < RETRIES:
                tries[0] += 1
                self.probing = self.after(RETRY, check)
                return
            self.probing = None
            self.last_probe = (time.monotonic() - start) / self.scale
            self.add_modem(sim=self.card)
        self.probing = self.after(wait + INIT, check)

    def card_in(self):
        """The modem sees a card: a probe under way finds it; a modem failed
        for want of a SIM is removed at once and probed again (the slot status
        indication of an active slot)."""
        self.card = True
        if self.probing:
            return
        if self.modem:
            self.RemoveModem()
        self.probe(REPROBE)

    def add_modem(self, sim=True, pin=None, power=POWER_ON):
        """The modem as ModemManager makes it: failed without a SIM, locked
        with a SIM asking for its PIN, in the power state the modem is in
        (ModemManager reads it as it makes the modem: mm-iface-modem.c,
        INITIALIZATION_STEP_POWER_STATE)."""
        path = "%s/Modem/%d" % (ROOT, self.modems)
        self.modems += 1
        self.modem = ModemObj(self.bus, path, self)
        self.modem.voice_events = self.limited_voice and (not sim or bool(pin))
        if not sim:
            self.modem.props[MODEM].update(State=dbus.Int32(FAILED), StateFailedReason=dbus.UInt32(FAILED_SIM_MISSING))
        if pin:
            self.modem.sim.pin = self.modem.sim.code = pin
            self.modem.props[GPP]["EnabledFacilityLocks"] = dbus.UInt32(1)
            self.modem.props[MODEM].update(State=dbus.Int32(LOCKED), UnlockRequired=dbus.UInt32(LOCK_PIN),
                                           UnlockRetries=dbus.Dictionary({dbus.UInt32(LOCK_PIN): dbus.UInt32(3)}, signature="uu"))
        self.modem.props[MODEM]["PowerState"] = dbus.UInt32(power)
        self.made_at = (time.monotonic() - self.started) / self.scale
        self.InterfacesAdded(self.modem.path, self.modem.props)

    @dbus.service.method(MM, in_signature="s")
    def SetLogging(self, level):
        log.append("SetLogging " + str(level))

    @dbus.service.method(OM, out_signature="a{oa{sa{sv}}}")
    def GetManagedObjects(self):
        if not self.modem:
            return dbus.Dictionary({}, signature="oa{sa{sv}}")
        return dbus.Dictionary({self.modem.path: self.modem.props}, signature="oa{sa{sv}}")

    @dbus.service.signal(OM, signature="oa{sa{sv}}")
    def InterfacesAdded(self, path, ifaces):
        pass

    @dbus.service.signal(OM, signature="oas")
    def InterfacesRemoved(self, path, ifaces):
        pass

    def call(self, path):
        if path not in self.modem.calls:
            raise Failed("no such call " + path)
        return self.modem.calls[path]

    @dbus.service.method(CTL, in_signature="s", out_signature="o")
    def Ring(self, number):
        """A call to the phone: "/" when the network gives the caller busy
        (a call up and call waiting off), nothing reaching the modem."""
        busy = any(c.state in (ACTIVE, HELD) for c in self.modem.calls.values())
        if busy and not self.call_waiting:
            log.append("Busy " + number)
            return dbus.ObjectPath("/")
        return self.modem.new_call(number, 1, WAITING if busy else RINGING_IN).path

    @dbus.service.method(CTL, out_signature="b")
    def CallWaiting(self):
        return dbus.Boolean(self.call_waiting)

    @dbus.service.method(CTL, in_signature="os")
    def Remote(self, path, what):
        c = self.call(path)
        if what == "answer":
            c.network(ACTIVE, R_ACCEPTED)
        elif what == "hangup":
            c.network(TERMINATED, R_TERMINATED)
        elif what == "error":
            c.network(TERMINATED, R_ERROR)
        elif what == "audio-failed":
            c.network(TERMINATED, R_AUDIO)
        else:
            raise Failed("unknown remote action " + what)

    @dbus.service.method(CTL, in_signature="ssb")
    def Refuse(self, method, message, ends):
        refusals[str(method)] = (str(message), bool(ends), None)

    @dbus.service.method(CTL, in_signature="sss")
    def RefuseAs(self, method, error, message):
        """Refuse() with ModemManager's error of that name: Core.Unsupported
        for a power state the modem's plugin cannot set, say."""
        refusals[str(method)] = (str(message), False, MM + ".Error." + str(error))

    @dbus.service.method(CTL, in_signature="su")
    def Slow(self, method, ms):
        slow[str(method)] = int(ms)

    @dbus.service.method(CTL, in_signature="b")
    def HoldRegistered(self, on):
        """ModemManager says the registration (Modem3gpp) and the modem's
        state (Modem) in signals of their own, the state after. Held, the
        state stops short of registered whatever registers the modem
        (Enable, Registration, Coverage); let go, it gets there."""
        self.holding = bool(on)
        if not on and self.held is not None:
            held, self.held = self.held, None
            self.modem.set(MODEM, State=held)

    @dbus.service.method(CTL, out_signature="ao")
    def Calls(self):
        return dbus.Array(list(self.modem.calls), signature="o")

    @dbus.service.method(CTL, in_signature="o", out_signature="i")
    def CallState(self, path):
        return self.call(path).state

    @dbus.service.method(CTL, out_signature="u")
    def PowerState(self):
        return self.modem.props[MODEM]["PowerState"]

    @dbus.service.method(CTL, out_signature="(uu)")
    def Modes(self):
        """The allowed and preferred modes the modem keeps."""
        return modes(self.modes)

    @dbus.service.method(CTL, out_signature="ao")
    def Messages(self):
        return dbus.Array(list(self.modem.sms), signature="o")

    @dbus.service.method(CTL, in_signature="ssb")
    def Receive(self, number, text, multipart):
        """The network delivers a message: the modem keeps it in its own
        storage and ModemManager announces it, in parts or whole."""
        ts = "2026-11-09T10:20:30+08:00"
        m = self.modem
        kept = m.keep(number, text, 3, ts, STORAGE_ME)
        if not m.listed:
            return
        if not multipart:
            m.new_sms(number, text, 3, ts, received=True, storage=STORAGE_ME, kept=kept)
            return
        half = len(text) // 2
        s = m.new_sms(number, text[:half], 2, ts, received=True, storage=STORAGE_ME, kept=kept)

        def rest():
            s.set(SMS, Text=dbus.String(text), State=dbus.UInt32(3))
            return False
        GLib.timeout_add(200, rest)

    @dbus.service.method(CTL, in_signature="ss")
    def Store(self, number, text):
        """A received message on the SIM from before: announced as the modem
        is next enabled."""
        self.modem.keep(number, text, 3, "2026-11-09T10:20:30+08:00", STORAGE_SM)

    @dbus.service.method(CTL, out_signature="as")
    def Stored(self):
        """The texts of the messages in the modem's storage."""
        return dbus.Array([e["text"] for e in self.stored], signature="s")

    @dbus.service.method(CTL, in_signature="uus")
    def Broadcast(self, channel, code, text):
        """A cell broadcast (an emergency alert) on a channel."""
        self.modem.new_cbm(channel, code, text)

    @dbus.service.method(CTL, out_signature="ao")
    def Broadcasts(self):
        return dbus.Array(list(self.modem.cbms), signature="o")

    @dbus.service.method(CTL, in_signature="sb")
    def UssdNetwork(self, text, request):
        """Network-initiated USSD: a notification, or a request waiting for Respond."""
        m = self.modem
        if not request:
            m.set(USSD, NetworkNotification=dbus.String(text))
            return
        m.ussd = "network"
        m.set(USSD, NetworkRequest=dbus.String(text), State=dbus.UInt32(USSD_USER_RESPONSE))

    @dbus.service.method(CTL)
    def UssdEnd(self):
        """The network releases the session (a timeout, say)."""
        m = self.modem
        m.ussd = None
        m.set(USSD, State=dbus.UInt32(USSD_IDLE))

    @dbus.service.method(CTL, in_signature="uu")
    def Radio(self, quality, access):
        self.modem.set(MODEM, SignalQuality=dbus.Struct((dbus.UInt32(quality), True), signature="ub"),
                       AccessTechnologies=dbus.UInt32(access))

    @dbus.service.method(CTL, in_signature="bb")
    def Debug(self, on, book):
        """ModemManager run with --debug (AT commands allowed) or not; the
        SIM's phone book full (sim_contacts) or empty."""
        self.debug = bool(on)
        self.sim_book = NET["sim_contacts"] if book else []

    @dbus.service.method(CTL, out_signature="s")
    def Charset(self):
        return self.modem.cscs

    @dbus.service.method(CTL, in_signature="s")
    def LockSim(self, pin):
        """Like a restart with a PIN-protected SIM: locked, off the network."""
        m = self.modem
        m.voice_events = self.limited_voice
        m.sim.pin = m.sim.code = pin
        m.sim.facility(True)
        m.set(GPP, RegistrationState=dbus.UInt32(0), OperatorName=dbus.String(""))
        m.set(MODEM, State=dbus.Int32(LOCKED), AccessTechnologies=dbus.UInt32(0),
              SignalQuality=dbus.Struct((dbus.UInt32(0), True), signature="ub"))
        m.sim.tries(LOCK_PIN, 3)

    @dbus.service.method(CTL, in_signature="u")
    def Registration(self, reg):
        """The 3GPP registration as ModemManager reports it: 1 registered at
        home; 2 searching (out of every network's reach), its bearers down
        and no signal; 3 denied or 8 emergency only (the network refuses the
        SIM but for emergency calls), a cell within reach. Off the network
        ModemManager places only emergency numbers (ModemObj.authorize)."""
        m = self.modem
        if reg == REG_HOME:
            m.set(GPP, RegistrationState=dbus.UInt32(REG_HOME), OperatorName=dbus.String(NET["operator"]))
            m.set(MODEM, State=dbus.Int32(REGISTERED), AccessTechnologies=dbus.UInt32(LTE),
                  SignalQuality=dbus.Struct((dbus.UInt32(70), True), signature="ub"))
            return
        for b in m.bearers.values():
            b.connect(False)
        quality = 0 if reg == 2 else 40
        m.set(GPP, RegistrationState=dbus.UInt32(reg), OperatorName=dbus.String(""))
        m.set(MODEM, State=dbus.Int32(7 if reg == 2 else ENABLED), AccessTechnologies=dbus.UInt32(0),
              SignalQuality=dbus.Struct((dbus.UInt32(quality), True), signature="ub"))

    @dbus.service.method(CTL, in_signature="sis")
    def Roam(self, code, minutes, time):
        """On another country's network: its code (MCC and MNC), zone and time."""
        m = self.modem
        m.set(GPP, OperatorCode=dbus.String(code))
        m.set(TIME, NetworkTimezone=zone(minutes))
        m.NetworkTimeChanged(time)

    @dbus.service.method(CTL, in_signature="bs")
    def Register(self, roaming, code):
        """Registered roaming or at home, on the network of that code. Like
        ModemManager, a bearer that may not roam goes down when roaming."""
        m = self.modem
        m.set(GPP, RegistrationState=dbus.UInt32(REG_ROAMING if roaming else REG_HOME), OperatorCode=dbus.String(code))
        if roaming:
            for b in m.bearers.values():
                if b.props[BEARER]["Connected"] and not b.allows_roaming():
                    b.set(BEARER, Connected=dbus.Boolean(False))
            if not any(b.props[BEARER]["Connected"] for b in m.bearers.values()) and m.state() == CONNECTED:
                m.set(MODEM, State=dbus.Int32(REGISTERED))

    @dbus.service.method(CTL, in_signature="b")
    def Coverage(self, on):
        """Out of every network's reach (a lift, a basement) and back in.
        Out: the bearers down, the registration searching, the modem
        searching with no signal, then the calls ended with reason unknown,
        which ModemManager 1.24 on a QMI modem gives a call the network
        drops as it does one the other party hangs up (mm-iface-modem-voice.c,
        mm_iface_modem_voice_report_call). A phone may end the call before
        ModemManager hears that the network is gone. In: registered at home."""
        m = self.modem
        if on:
            m.set(GPP, RegistrationState=dbus.UInt32(REG_HOME), OperatorName=dbus.String(NET["operator"]),
                  OperatorCode=dbus.String(NET["sim_mcc"] + "00"))
            m.set(MODEM, State=dbus.Int32(REGISTERED), AccessTechnologies=dbus.UInt32(LTE),
                  SignalQuality=dbus.Struct((dbus.UInt32(70), True), signature="ub"))
            return
        for b in m.bearers.values():
            b.connect(False)
        m.set(GPP, RegistrationState=dbus.UInt32(REG_SEARCHING), OperatorName=dbus.String(""))
        m.set(MODEM, State=dbus.Int32(SEARCHING), AccessTechnologies=dbus.UInt32(0),
              SignalQuality=dbus.Struct((dbus.UInt32(0), True), signature="ub"))
        for c in list(m.calls.values()):
            if c.state != TERMINATED:
                c.network(TERMINATED, R_UNKNOWN)

    @dbus.service.method(CTL)
    def RemoveModem(self):
        m, self.modem = self.modem, None
        for path in list(m.calls):
            m.calls.pop(path).remove_from_connection()
        for path in list(m.sms):
            m.sms.pop(path).remove_from_connection()
        for path in list(m.cbms):
            m.cbms.pop(path).remove_from_connection()
        for path in list(m.bearers):
            m.bearers.pop(path).remove_from_connection()
        if m.attach:
            m.attach.remove_from_connection()
        m.sim.remove_from_connection()
        self.InterfacesRemoved(m.path, dbus.Array(list(m.props), signature="s"))
        m.remove_from_connection()

    @dbus.service.method(CTL)
    def AddModem(self):
        self.add_modem()

    @dbus.service.method(CTL)
    def HoldOffline(self):
        """The modem's processor held offline (QMI's offline mode), as
        report 019's 6T was: ModemManager's Modem.Reset sets it offline and
        then reset, which the mainline kernel never carries out; restarted,
        ModemManager makes the modem anew, disabled in power state off, and
        is refused every power-up (Enable, SetPowerState) with Core.Retry
        until the processor restarts (RestartProcessor)."""
        self.offline = True
        if self.modem:
            self.RemoveModem()
        self.add_modem(power=POWER_OFF)

    @dbus.service.method(CTL, in_signature="u")
    def RestartProcessor(self, ms):
        """The modem's processor restarted (its remoteproc stopped and
        started, phone-modem-restart.service): the modem goes and is made
        anew `ms` later, disabled, and powers up again."""
        self.offline = False
        if self.modem:
            self.RemoveModem()
        GLib.timeout_add(int(ms), lambda: self.add_modem() and False)

    @dbus.service.method(CTL)
    def AddModemWithoutSim(self):
        """The modem as ModemManager probes it with no SIM in it: failed."""
        self.add_modem(sim=False)

    @dbus.service.method(CTL, in_signature="su")
    def AddModemLocked(self, pin, power):
        """The modem as ModemManager probes it with a SIM asking for its
        PIN: locked, its radio in that power state (low where airplane mode
        left it, or the modem started so)."""
        self.add_modem(pin=str(pin), power=int(power))

    @dbus.service.method(CTL, in_signature="bu")
    def TakeSim(self, tell, probe):
        """The SIM card taken out, as ModemManager 1.24 takes it on the 6T's
        QMI modem (mm-shared-qmi.c, uim_slot_status_indication_cb, then
        mm_iface_modem_process_sim_event): the modem's slot status
        indication has it disable the modem (Modem.State disabling, then the
        calls and bearers end and the registration goes; an Enable or
        SetPowerState meanwhile is refused), remove it and probe it anew,
        which without a SIM ends failed after the unlock checks: `probe` ms
        from the removal to the failed modem (about 20 s on the 6T), or 0 for
        the probe as ModemManager makes it (probe(REPROBE)). With `tell`,
        Kario's patch 0015: the modem's Sim is "/" at once."""
        m = self.modem
        m.going = True
        self.card = False
        if tell:
            m.set(MODEM, Sim=dbus.ObjectPath("/"))

        def disabling():
            if self.modem is m:
                m.set(MODEM, State=dbus.Int32(DISABLING))
                GLib.timeout_add(300, disabled)
            return False

        def failed():
            self.probing = None
            self.add_modem(sim=False)
            return False

        def disabled():
            if self.modem is m:
                m.disable()
                self.RemoveModem()
                if probe:
                    self.probing = GLib.timeout_add(int(probe), failed)
                else:
                    self.probe(REPROBE)
            return False
        GLib.timeout_add(50, disabling)

    @dbus.service.method(CTL, in_signature="u")
    def PutSim(self, probe):
        """A SIM card put into the failed modem's slot: ModemManager removes
        the modem at once (a failed one has nothing to disable) and probes it
        anew, `probe` ms later (2 s and the probe on the 6T, the SIM's session
        opened meanwhile by phone-qcom-uim-watch), with its SIM: disabled, to
        be enabled. Put back before the failed modem came, the probe under
        way ends with the SIM instead. 0: as ModemManager probes (card_in)."""
        if not probe:
            self.card_in()
            return
        self.card = True
        if self.probing:
            GLib.source_remove(self.probing)
            self.probing = None
        if self.modem:
            self.RemoveModem()
        GLib.timeout_add(int(probe), lambda: self.add_modem() and False)

    @dbus.service.method(CTL, in_signature="b")
    def ListedNumbers(self, on):
        """A ModemManager with patch 0017 (on) or without it."""
        self.listed = bool(on)

    @dbus.service.method(CTL, in_signature="b")
    def LockedPowerUp(self, on):
        """A ModemManager with patch 0028 (on: SetPowerState(on) taken in the
        locked state too) or without it."""
        self.locked_power = bool(on)

    @dbus.service.method(CTL, in_signature="b")
    def LimitedVoiceEvents(self, on):
        """A ModemManager with patch 0029 (on: a failed or locked modem
        made from now on hears what the network does to its calls) or
        without it."""
        self.limited_voice = bool(on)

    @dbus.service.method(CTL, in_signature="as")
    def Cells(self, operators):
        """The networks within reach (MCC and MNC each), the first serving."""
        self.cells = [str(o) for o in operators]

    @dbus.service.method(CTL, in_signature="as")
    def SimEmergencyNumbers(self, numbers):
        """The emergency numbers (EF_ECC) of the SIM in the modems made from
        now on, as ModemManager 1.24 reads them: each code's BCD digits to
        the first F, so of two digits too (mm_3gpp_parse_emergency_numbers)."""
        self.sim_ecc = [str(n) for n in numbers]

    @dbus.service.method(CTL, in_signature="b")
    def RetryWithoutCard(self, on):
        """A ModemManager without patch 0016 (on) or with it, for the probes
        to come."""
        self.retry_without_card = bool(on)

    @dbus.service.method(CTL, out_signature="d")
    def LastProbe(self):
        """ModemManager's seconds the last probe took, from its start (the
        old modem's removal, or ModemManager's own) to the new modem."""
        return self.last_probe

    @dbus.service.method(CTL, out_signature="d")
    def MadeAt(self):
        """ModemManager's seconds from its start to the last modem it made."""
        return self.made_at

    @dbus.service.method(CTL, out_signature="b")
    def HasModem(self):
        return self.modem is not None

    @dbus.service.method(CTL, in_signature="a{sv}s", out_signature="o")
    def AddBearer(self, props, iface):
        """A bearer another program brings up on the interface, as 81voltd
        does for IMS: Modem.CreateBearer, then Bearer.Connect."""
        return self.modem.add_bearer(props, str(iface))

    @dbus.service.method(CTL, in_signature="o")
    def DropBearer(self, path):
        """Modem.DeleteBearer: disconnected and gone."""
        m = self.modem
        m.bearers.pop(path).remove_from_connection()
        m.set(MODEM, Bearers=dbus.Array(list(m.bearers), signature="o"))
        m.settle()

    @dbus.service.method(CTL, in_signature="o", out_signature="b")
    def BearerConnected(self, path):
        return self.modem.bearers[path].up()

    @dbus.service.method(CTL, out_signature="a{sv}")
    def EpsSettings(self):
        return dbus.Dictionary(self.eps, signature="sv")

    @dbus.service.method(CTL, out_signature="as")
    def Log(self):
        return dbus.Array(log, signature="s")


def main():
    dbus.mainloop.glib.DBusGMainLoop(set_as_default=True)
    bus = dbus.SystemBus()
    args = sys.argv[1:]
    if "--systemd" in args:
        manager = Systemd(bus)
        name = dbus.service.BusName(SYSTEMD, bus)  # owned while referenced
        print("mock systemd ready", flush=True)
        GLib.MainLoop().run()
        return

    def opt(name, default):
        return args[args.index(name) + 1] if name in args else default
    root = Root(bus, card=opt("--card", "in"), scale=float(opt("--scale", SCALE)),
                retry_without_card="--retry-without-card" in args)
    if "--no-terse" not in sys.argv[1:]:
        for signum, what in ((signal.SIGUSR1, "terse"), (signal.SIGUSR2, "sync")):
            GLib.unix_signal_add(GLib.PRIORITY_DEFAULT, signum, lambda what=what: log.append(what) or GLib.SOURCE_CONTINUE)
    name = dbus.service.BusName(MM, bus)  # owned while referenced
    print("mock ModemManager ready", flush=True)
    GLib.MainLoop().run()


if __name__ == "__main__":
    sys.exit(main())
