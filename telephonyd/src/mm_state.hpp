// ModemManager's values (ModemManager-enums.h, the D-Bus API of 1.20+) in
// telephonyd's terms. Kept apart from the D-Bus code so the host tests cover
// them without libsystemd.
#pragma once

#include <chrono>
#include <cstdint>
#include <expected>
#include <map>
#include <optional>
#include <string>
#include <string_view>
#include <variant>
#include <vector>

#include "json.hpp"
#include "modem.hpp"

namespace tel::mm {

enum ModemState : std::int64_t {
    ModemFailed = -1, ModemLocked = 2, ModemDisabled = 3, ModemDisabling = 4, ModemEnabling = 5, ModemEnabled = 6, ModemRegistered = 8
};
enum PowerState : std::int64_t { PowerLow = 2, PowerOn = 3 };
enum PortType : std::int64_t { PortNet = 2 };
enum ModemLock : std::int64_t { LockNone = 1, LockSimPin = 2, LockSimPuk = 4 };
enum FailedReason : std::int64_t { FailedSimMissing = 2, FailedSimError = 3 };
enum CallState : std::int64_t {
    CallUnknown = 0, CallDialing, CallRingingOut, CallRingingIn, CallActive, CallHeld, CallWaiting, CallTerminated
};
enum CallReason : std::int64_t { ReasonRefusedOrBusy = 5, ReasonError = 6, ReasonAudioSetupFailed = 7 };
enum CallDirection : std::int64_t { DirIncoming = 1, DirOutgoing = 2 };
enum SmsState : std::int64_t { SmsReceiving = 2, SmsReceived = 3 };
enum SmsPduType : std::int64_t { PduStatusReport = 3 };
enum CbmState : std::int64_t { CbmReceiving = 1, CbmReceived = 2 };
enum UssdState : std::int64_t { UssdIdle = 1, UssdActive = 2, UssdUserResponse = 3 };
enum BearerApnType : std::uint32_t {
    ApnTypeInitial = 1u << 0, ApnTypeDefault = 1u << 1, ApnTypeIms = 1u << 2, ApnTypeMms = 1u << 3, ApnTypeEmergency = 1u << 6
};
enum BearerType : std::int64_t { BearerDefaultAttach = 2 };

// An a{sv} of integers and strings (Bearer.Ip4Config, Bearer.Properties,
// Time.NetworkTimezone); its other members are left out.
using Dict = std::map<std::string, std::variant<long long, std::string>>;

// "2G" / "3G" / "4G" / "5G" from Modem.AccessTechnologies, "" when unknown.
std::string rat(std::uint64_t access);
// Signal bars 0-4 from Modem.SignalQuality (percent).
int bars(std::int64_t quality);
// Whether Modem3gpp.RegistrationState means the network takes calls or SMS.
bool registered(std::int64_t reg);
// Whether a modem in `state`, registered so, is on the network: registered,
// and its state registered or beyond, and not `leaving` it (an Enable(false)
// ModemManager has not answered: it takes the modem off as it takes the
// request, whatever it said last). ModemManager says the two in signals
// of their own; Status::registered and every refusal for want of a network
// read this, so the status never says registered while a call or a message
// is refused for want of one.
bool on_network(std::int64_t state, std::int64_t reg, bool leaving = false);
// Whether it is a roaming registration (roaming, SMS only or CSFB not preferred).
bool roaming(std::int64_t reg);
// Why a modem in `state`, registered so (Modem3gpp.RegistrationState),
// places no call or SMS but an emergency call: kEmergencyOnly (the network
// refuses the SIM: denied, or emergency only), kNoNetwork (on no network,
// still looking for one, or leaving it as on_network), "" when it can.
std::string_view off_network(std::int64_t state, std::int64_t reg, bool leaving = false);
// Simple.Connect's ip-type (MMBearerIpFamily) for an APN's IP type and
// allowed-auth (MMBearerAllowedAuth) for its authentication.
std::uint32_t ip_family(std::string_view ip_type);
std::uint32_t allowed_auth(std::string_view auth);
// Whether a bearer's Properties are what Simple.Connect asks for the APN:
// its APN and, where the bearer says, the IP type, the authentication and
// the user (Properties hold no password worth comparing).
bool bearer_matches(const Dict& props, const Apn& a);
// What a bearer telephonyd did not make is for. The LTE attach's
// (BearerType), else what its Properties' apn-type says (IMS or emergency
// first), else its APN: data for the internet APN, IMS for the plan's IMS
// and emergency APNs and the well-known ims and sos (GSMA IR.92, 3GPP TS
// 23.003), MMS for the plan's MMS APN; else other with a profile-id, data
// without. ModemManager leaves apn-type out where none was asked for, and
// 81voltd asks for none.
enum class BearerRole { Data, Ims, Mms, Attach, Other };
BearerRole bearer_role(const Dict& props, std::int64_t bearer_type, const ApnPlan& plan);
// Whether an existing APN is the one asked for: any case, and with the
// operator identifier (".mnc000.mcc460.gprs") some networks report after it.
bool apn_named(std::string_view asked, std::string_view existing);
// Whether Modem3gpp.InitialEpsBearerSettings, or the initial EPS bearer's
// Properties, are what SetInitialEpsBearerSettings asks for the attach
// APN: the APN (apn_named) and, where they say, the IP type, the
// authentication and the user.
bool eps_matches(const Dict& settings, const Apn& a);
// A bearer's Ip4Config or Ip6Config (MMBearerIpMethod; dns1 to dns3), none
// while its method is unknown (that family is not up); ip_mtu its "mtu", 0
// without.
std::optional<IpConfig> ip_config(const Dict& d);
int ip_mtu(const Dict& d);
long long dict_num(const Dict& d, const std::string& key, long long def = 0);
std::string dict_text(const Dict& d, const std::string& key);
// The mobile country code of the networks within reach from
// Modem.GetCellInfo's cells (MMCellInfo: "operator-id", MCC and MNC;
// "serving"): the serving cell's, else the first cell's that says one, ""
// for none.
std::string cell_mcc(const std::vector<Dict>& cells);
// Status.sim from Modem.State, UnlockRequired and StateFailedReason.
std::string sim_state(std::int64_t state, std::int64_t lock, std::int64_t failed_reason);
// Modem.State as mmcli names it (failed, locked, disabled ... connected),
// "unknown" for what it does not know.
std::string state_name(std::int64_t state);
// The journal's line for a stage of the way to mobile service: what came
// and when, `since_boot` on CLOCK_MONOTONIC, the clock of the kernel's log
// and of journalctl -o short-monotonic.
std::string service_stage(std::string_view what, std::chrono::nanoseconds since_boot);
// telephonyd's call state, "" for states it does not show (unknown).
std::string call_state(std::int64_t state);
// Why a call ended: hangup | rejected | busy | missed | failed | remote |
// dropped. `answering`: the user answered the incoming call, which then
// failed rather than went unanswered. `cut_off`: the modem lost the network
// during the call and has not found it again, which ModemManager (1.24 on
// QMI) does not tell apart from the other party hanging up: both end with
// reason unknown.
std::string end_reason(std::string_view dir, bool connected, bool hung_up, std::int64_t reason,
                       bool answering = false, bool cut_off = false);
// Call.error for a call ModemManager ended with `reason`, "" for reasons
// that are not failures.
std::string end_error(std::int64_t reason);
// Unix seconds from an ISO 8601 time with an optional offset (Sms.Timestamp,
// Time.GetNetworkTime); `fallback` when it does not parse or names no time
// (a month 13, a sign among the digits, an offset past 23:59).
long long sms_time(std::string_view iso, long long fallback);
// An outgoing message's state from its delivery report (Sms.DeliveryState):
// delivered, failed, or "" while the network still tries.
std::string delivery(std::int64_t state);
// A message storage (MMSmsStorage: Sms.Storage, Messaging.DefaultStorage)
// as mmcli names it: sm (the SIM), me (the modem), mt (both), sr, bm, ta;
// "none" for a message the modem handed over without keeping it.
std::string sms_storage(std::int64_t storage);
// An id for a message from what it says: ModemManager numbers its objects
// anew when it or telephonyd restarts, and phone-smsd must recognise a
// message it already stored when the modem reports it again.
std::string stable_id(char prefix, std::string_view what);
// Whether a process catches the signal, from its /proc/PID/status (SigCgt):
// ModemManager catches SIGUSR1 and SIGUSR2 only with Kario's patch, and
// their default action would end it.
bool catches(std::string_view proc_status, int sig);
// The radio access technologies of Modem.CurrentModes and SetCurrentModes
// (MMModemMode): a mask of those allowed and the one preferred among
// them, 0 for none (the modem's choice).
enum ModemMode : std::uint32_t { ModeCs = 1u << 0, Mode2g = 1u << 1, Mode3g = 1u << 2, Mode4g = 1u << 3, Mode5g = 1u << 4, ModeAny = 0xffffffffu };
struct Modes {
    std::uint32_t allowed = 0, preferred = 0;
    bool operator==(const Modes&) const = default;
};
// The modes a board lets its modem use, from sku.json's modem_modes
// ({"allowed": ["4g", "3g"], "preferred": "4g"}, tools/sku.py
// check_modem_modes): none without it, an error for what tools/sku.py
// refuses.
std::expected<std::optional<Modes>, std::string> board_modes(const json::Value& sku);
// Modes for the journal: "3G 4G, 4G preferred", "any", "none".
std::string modes_text(Modes m);

}  // namespace tel::mm
