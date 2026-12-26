// The android-radio backend: Android's radio HAL, the vendor's RIL as
// Android 13 and later serve it (stable AIDL android.hardware.radio.modem,
// .network, .voice, .messaging, .sim and .data, each an IRadio<Name>
// service of the SIM slot "slot1" with IRadio<Name>Response and
// IRadio<Name>Indication callbacks; docs/24-sku-framework.md §8.9). It is
// a version 1 client (Android 13): the transaction codes and parcelables
// below are version 1's, which versions 2 and 3 (Android 14, 15) keep,
// appending methods and fields a version 1 client never sees or skips.
//
// telephonyd links no binder library: the HAL host's radio relay (a
// process of its own on libgbinder, beside the vendor's services) owns the
// six services, gives each its Response and Indication objects
// (setResponseFunctions) whenever telephonyd connects, and passes the
// transactions' parcels (aidl_parcel.hpp) both ways unchanged on a Unix
// SOCK_SEQPACKET socket, a message each:
//
//   u8 kind, u8 service, u16 0, u32 code (little-endian), the parcel
//
// kind kCall: telephonyd's oneway transaction on IRadio<service>; kResponse
// and kIndication: the vendor's on its Response or Indication object;
// kUp: every service the vendor has answers and has telephonyd's
// callbacks, the parcel the version of each (int32, 0 for none, by
// Service), before anything the services send them (the vendor's RIL
// answers setResponseFunctions with rilConnected and radioStateChanged,
// as libril's onNewCommandConnect does); kDown: one of them died. code is
// the transaction's (kCall, kResponse, kIndication), else 0. The relay
// answers the callbacks' getInterfaceVersion and getInterfaceHash itself
// (version 1's).
#pragma once

#include <array>
#include <chrono>
#include <cstdint>
#include <deque>
#include <functional>
#include <map>
#include <memory>
#include <string>
#include <string_view>

#include "aidl_parcel.hpp"
#include "loop.hpp"
#include "modem.hpp"

namespace tel {

namespace radio {

enum Kind : std::uint8_t { kCall = 1, kResponse = 2, kIndication = 3, kUp = 4, kDown = 5 };
enum Service : std::uint8_t { kModem = 0, kNetwork = 1, kVoice = 2, kMessaging = 3, kSim = 4, kData = 5 };
inline constexpr size_t kServices = 6, kHeader = 8;
// The longest message either end sends; a longer one ends the connection.
inline constexpr size_t kMaxMessage = 64 * 1024;

std::string message(Kind kind, Service service, std::uint32_t code, std::string_view parcel = {});

// Version 1's transaction codes: each method's place in its interface,
// from 1.
namespace modem {
inline constexpr std::uint32_t responseAcknowledgement = 13, setRadioPower = 16;
inline constexpr std::uint32_t acknowledgeRequest = 1, setRadioPowerResponse = 16;
inline constexpr std::uint32_t modemReset = 2, radioStateChanged = 4, rilConnected = 5;
}  // namespace modem
namespace network {
inline constexpr std::uint32_t getDataRegistrationState = 7, getOperator = 10, getSignalStrength = 11,
                               getVoiceRegistrationState = 14, responseAcknowledgement = 16;
inline constexpr std::uint32_t acknowledgeRequest = 1, getDataRegistrationStateResponse = 8, getOperatorResponse = 11,
                               getSignalStrengthResponse = 12, getVoiceRegistrationStateResponse = 15;
inline constexpr std::uint32_t currentSignalStrength = 6, networkStateChanged = 9, voiceRadioTechChanged = 14;
}  // namespace network
namespace voice {
inline constexpr std::uint32_t acceptCall = 1, dial = 4, emergencyDial = 5, getCurrentCalls = 12, getLastCallFailCause = 13,
                               hangup = 18, rejectCall = 22, responseAcknowledgement = 23;
inline constexpr std::uint32_t acceptCallResponse = 1, acknowledgeRequest = 2, dialResponse = 5, emergencyDialResponse = 6,
                               getCurrentCallsResponse = 13, getLastCallFailCauseResponse = 14, hangupConnectionResponse = 19,
                               rejectCallResponse = 23;
inline constexpr std::uint32_t callRing = 1, callStateChanged = 2;
}  // namespace voice
// Each service's responseAcknowledgement, and its Response's
// acknowledgeRequest (the modem took a request it answers later), by Service.
inline constexpr std::array<std::uint32_t, kServices> kResponseAcknowledgement{
    modem::responseAcknowledgement, network::responseAcknowledgement, voice::responseAcknowledgement, 10, 20, 7};
inline constexpr std::array<std::uint32_t, kServices> kAcknowledgeRequest{
    modem::acknowledgeRequest, network::acknowledgeRequest, voice::acknowledgeRequest, 4, 1, 1};

// RadioState, RegState, RadioResponseType, RadioIndicationType, Call.STATE_*.
inline constexpr int kStateOff = 0, kStateUnavailable = 1, kStateOn = 10;
inline constexpr int kRegHome = 1, kRegRoaming = 5;
// RegState's emergency-only ones: not registered, emergency calls possible.
inline constexpr int kRegEmergencyLeast = 10;
inline constexpr int kSolicitedAckExp = 2, kUnsolicitedAckExp = 1;
inline constexpr int kCallActive = 0, kCallHolding = 1, kCallDialing = 2, kCallAlerting = 3, kCallIncoming = 4, kCallWaiting = 5;
// LastCallFailCause, those told apart below.
inline constexpr int kCauseNormal = 16, kCauseBusy = 17;

// What a signal report says, each technology's as the HAL gives it
// (SignalStrength): the GSM and WCDMA signal strengths in ASU (0-31: -113
// dBm up in steps of 2, 99 unknown), the WCDMA and TD-SCDMA RSCP (0-96:
// -120 dBm up, 255 unknown), the CDMA and EVDO RSSI, LTE's RSRP and NR's
// SS-RSRP in dBm times -1 (INT_MAX unknown).
struct Signal {
    int gsm = 99, wcdma = 99, wcdma_rscp = 255, tdscdma_rscp = 255;
    int cdma = 0x7FFFFFFF, evdo = 0x7FFFFFFF, lte_rsrp = 0x7FFFFFFF, nr_rsrp = 0x7FFFFFFF;
};
// SignalStrength's parcel.
Signal read_signal(aidl::Reader& r);
// Status::rat of a RadioTechnology: 2G, 3G, 4G or 5G, "" for none.
std::string rat_name(int rat);
// Bars, 0-4, of the technology of rat (rat_name's), else of the best one
// that says: Android's default thresholds (CarrierConfigManager and the
// CellSignalStrength classes: LTE RSRP -128/-118/-108/-98 dBm, NR SS-RSRP
// -110/-90/-80/-65, WCDMA RSSI -112/-106/-102/-97 and without it RSCP
// -115/-105/-95/-85, TD-SCDMA RSCP -110/-97/-73/-49, CDMA RSSI
// -100/-95/-85/-75, EVDO -105/-90/-75/-65, GSM RSSI -107/-103/-97/-89).
int bars(const Signal& s, std::string_view rat);
// A RadioError as the journal and a failed call's error say it.
std::string error_name(int error);
// Why a call the modem no longer lists ended (Call::reason), as
// mm::end_reason decides it, from the LastCallFailCause (a cause it does
// not tell apart: remote once connected, failed before); with failed, the
// cause words for Call::cause.
std::string end_reason(std::string_view dir, bool connected, bool hung_up, int cause);
std::string end_cause(int cause);

}  // namespace radio

// telephonyd's refusals: what this backend does not do yet, and anything
// while the relay or the vendor's services are not up.
inline constexpr char kRadioNotYet[] = "the android-radio backend does not do that yet",
                      kRadioDown[] = "the modem's radio HAL is not up";

// The backend on the relay's socket. Until the relay is there, and again
// after it went, telephonyd looks for it after a second, then less often,
// up to a minute apart; while it is not up the phone has no modem (as
// with ModemManager gone: nothing registered, no calls). What it does so
// far: the radio's power (airplane mode; an emergency number powers it up
// and goes out once it is on), the registration (voice or data, home or
// roaming), its technology, the signal, the operator; one call at a time,
// dialled (emergency numbers through emergencyDial), answered, hung up or
// rejected, its end's reason from the last call's fail cause. The SIM is
// taken as ready and data as off. The rest is refused (kRadioNotYet).
// A dial while a call hung up is still listed is taken but held back
// until the modem lists that call no more, kHangupWait at most: the modem
// may give the new call the index it releases, and telephonyd, as
// Android's GsmCdmaCallTracker, knows the listed calls by their index.
class RadioModem : public Modem {
public:
    RadioModem(Loop& loop, Events events, std::string socket);
    ~RadioModem() override;
    RadioModem(const RadioModem&) = delete;
    RadioModem& operator=(const RadioModem&) = delete;
    void start();
    bool connected() const { return fd_ >= 0; }
    bool up() const { return up_; }
    static constexpr std::chrono::milliseconds kRetryFirst{1000}, kRetryMost{60'000};
    // As long as ModemManager waits for a QMI modem's answer to End Call.
    static constexpr std::chrono::milliseconds kHangupWait{5000};

    Status status() const override;
    std::vector<Call> calls() const override;
    std::expected<std::string, std::string> dial(std::string_view number) override;
    Result answer(std::string_view id) override;
    Result hangup(std::string_view id) override;
    Result hold(std::string_view, bool) override { return std::unexpected(kRadioNotYet); }
    Result mute(std::string_view id, bool on) override;
    Result send_dtmf(std::string_view, std::string_view) override { return std::unexpected(kRadioNotYet); }
    std::expected<std::string, std::string> send_sms(std::string_view, std::string_view, std::string_view) override {
        return std::unexpected(kRadioNotYet);
    }
    Result unlock(std::string_view, std::string_view) override { return std::unexpected(kRadioNotYet); }
    Result set_pin_lock(std::string_view, bool) override { return std::unexpected(kRadioNotYet); }
    Result change_pin(std::string_view, std::string_view) override { return std::unexpected(kRadioNotYet); }
    void ussd_initiate(std::string_view, UssdReply done) override { done(std::unexpected(kRadioNotYet)); }
    void ussd_respond(std::string_view, UssdReply done) override { done(std::unexpected(kRadioNotYet)); }
    Result ussd_cancel() override { return std::unexpected(kRadioNotYet); }
    void sim_contacts(SimContactsReply done) override { done(std::unexpected(kRadioNotYet)); }
    void call_waiting(SwitchReply done) override { done(std::unexpected(kRadioNotYet)); }
    void set_call_waiting(bool, SwitchReply done) override { done(std::unexpected(kRadioNotYet)); }
    Result set_radio(bool on) override;
    Result set_data(bool on) override;
    Result set_data_roaming(bool on, bool national) override;
    void set_apn(const ApnPlan&) override {}
    void mms_connect(MmsReply done) override { done(std::unexpected(kRadioNotYet)); }

private:
    struct Line {
        Call call;
        int index = 0;         // the modem's, 0 until it lists the call
        bool sent = false;     // dialled: the modem has the dial
        bool placed = false;   // and answered it, so a list without it means it ended
        bool hung_up = false;  // telephonyd asked
        bool asked = false;    // and the modem was told
        bool gone = false;     // no longer listed: its end waits for the fail cause
        bool behind = false;   // not sent while a call hung up is still listed
    };
    using Handler = std::function<void(int error, aidl::Reader& r)>;
    struct Waiting {
        radio::Service service;
        std::uint32_t code;
        Handler done;
    };

    void after(std::chrono::milliseconds delay, std::function<void()> task);
    void connect();
    void retry();
    void readable();
    void flush();
    void lost(const std::string& why);
    // The connection is no good: it ends once the message being read is
    // done with (a handler may be in the middle of the calls).
    void malformed(std::string why);
    void receive(std::string_view msg);
    void response(radio::Service service, std::uint32_t code, aidl::Reader& r);
    void indication(radio::Service service, std::uint32_t code, aidl::Reader& r);
    void went_up(aidl::Reader& r);
    void went_down();
    void send(radio::Kind kind, radio::Service service, std::uint32_t code, const std::string& parcel);
    // A request with a serial: args writes what follows it; done gets the
    // RadioResponseInfo's error and the rest of the response (code).
    void request(radio::Service service, std::uint32_t code, std::uint32_t response, const std::function<void(aidl::Writer&)>& args,
                 Handler done = {});
    void power(bool on, bool emergency);
    void poll_network();
    void poll_calls();
    void calls_listed(aidl::Reader& r);
    void ask_cause();
    // Dials the call, or holds it back (Line::behind) while a call hung up
    // is still listed.
    void place(const std::string& id);
    void dial_out(Line& l);
    // The calls held back: dialled once no call hung up is left, or when
    // overdue (kHangupWait) with one still listed; failed beside a call up
    // (its hang-up refused, or one ringing in).
    void follow_behind(bool overdue = false);
    // The emergency calls waiting for the radio, once it is on.
    void place_waiting();
    void tell_hangup(Line& l);
    void end(const std::string& id, std::string reason, std::string error = {}, std::string cause = {});
    void radio_state(int state);
    void emit_status();
    void emit_call(const Line& l);
    Line* find(std::string_view id);
    bool on() const { return up_ && radio_state_ == radio::kStateOn; }
    bool registered() const;
    bool emergency_only() const;

    Loop& loop_;
    Events ev_;
    std::string path_;
    int fd_ = -1;
    std::string in_;
    std::deque<std::string> out_;
    std::string bad_;
    std::chrono::milliseconds retry_in_ = kRetryFirst;
    // Timers hold it weakly: the modem may go before the loop does.
    std::shared_ptr<int> alive_ = std::make_shared<int>(0);
    bool warned_ = false, up_ = false;
    std::int32_t serial_ = 0;
    std::map<std::int32_t, Waiting> waiting_;

    bool radio_ = true, data_ = true, data_roaming_ = false, national_ = true;
    bool powering_ = false;
    int radio_state_ = -1;
    int voice_reg_ = 0, data_reg_ = 0, voice_rat_ = 0, data_rat_ = 0;
    std::string op_long_, op_short_, op_numeric_;
    radio::Signal signal_;
    std::string last_status_;

    std::map<std::string, Line> lines_;
    int next_call_ = 0;
    bool polling_calls_ = false, poll_again_ = false, asking_cause_ = false;
};

}  // namespace tel
