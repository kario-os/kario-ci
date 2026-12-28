// MmModem drives the baseband through ModemManager (org.freedesktop.ModemManager1
// on the system bus). It follows ModemManager and the first modem it reports
// coming and going, enables a disabled modem, places and answers calls through
// the modem's Voice interface, sends SMS through Messaging and USSD through
// Modem3gpp.Ussd. A received message, including one that arrived while
// telephonyd was not running, stays in the modem's storage until phone-smsd
// has stored it (ack_sms); so do cell broadcasts (CellBroadcast: ModemManager
// 1.24 has it for modems it drives with AT commands, not for QMI ones such as
// the OnePlus 6T's). One ModemManager announced but could not give is asked
// for again, and so is a Delete it could not do. The journal gets a line for
// each received message as it comes and as it is deleted, by id,
// ModemManager's object and storage (no number, no text), and ModemManager's
// default storage. Of the modem's bearers it manages the data link and the
// MMS access point's, its own; those other programs bring up (81voltd's for
// IMS) it leaves alone (81voltd's unit deletes them as it stops:
// ims-bearers-release). Given the program that says the modem's IMS
// registration (ims.hpp), its status says what the program last said
// (Status::ims) and a call that 4G or 5G could not place for want of IMS
// fails saying so (Call::ims).
//
// IMS registered and then lost on 4G or 5G (81voltd stopped, crashed or
// not registering) leaves the network holding the phone's IMS registration:
// China Mobile's kept sending SMS to it, and held them until the phone
// attached again (report 019b). So once IMS read registered on this modem
// reads anything else for ims_down_wait (on the next reading, which then
// comes), the modem re-registers on the network: airplane mode's way down
// and up, once, in the journal (another minute while an IMS bearer is up
// again, 81voltd registering anew). Never with a call, a message being
// sent, a USSD session or an MMS transfer under way (asked again when they
// end), at most every kReregisterEvery; an emergency call dialled
// meanwhile brings the radio back at once.
//
// Messages go to ModemManager one at a time, in the order they came: the
// next one's Create waits for the last one's Send to be answered, which
// comes once the network has it (a modem that tries again on its own
// answers late, and the message after it overtook it in report 019b). One
// that cannot be sent within kSendWithin of its coming fails.
//
// ModemManager takes the modem away and makes it anew as a SIM card is
// inserted or taken out (it probes the modem again), and as it restarts.
// Calls end at once; the status keeps what the lost modem said of the SIM
// and the network until the next modem settles (it fails, asks for a PIN
// or is enabled) or for the modem grace at most, its switches and data
// links as they are. The journal gets one line for the lot, and one each
// time the settled modem's SIM state changes. A card taken out is said
// before that: Kario's ModemManager sets the modem's Sim to "/" as its
// card leaves (patch 0015), and from then on the modem has no SIM and is
// on no network, which is what the status holds while the next modem is
// made (failed for want of a SIM, seconds later).
//
// A modem whose Enable ModemManager refuses with Core.Retry three times in
// a row is held offline (QMI's offline mode): ModemManager's Modem.Reset
// leaves the OnePlus 6T's modem so, its processor never restarted under
// the mainline kernel, and nothing ModemManager does ends it. Given the
// file (modem_restart), telephonyd writes it, and root's
// phone-modem-restart.path restarts the modem's processor
// (modem-restart); the journal says so. It asks again 10 minutes after
// at the soonest, then twice as long each time up to 2 hours, until a
// modem is enabled.
//
// An emergency number dialled while there is no modem (ModemManager not
// running, probing one, or making the next after a card came or went), or
// while the modem's card leaves, is a call at once: it waits, dialing, for
// the next modem and goes out on it as soon as it can, for the modem grace
// at most (then it fails). Any other number is refused as before. An
// emergency call held back, for a modem or for its radio, says which
// (Call::waiting) until it goes to the modem. A modem without a SIM or
// with its SIM locked is never enabled: one in low power (airplane mode,
// or it came up so) is powered up for the call, a locked one only by
// Kario's ModemManager (patch 0028; without it the call fails at once).
//
// ModemManager lets a modem off the network place calls only to 112, 911,
// the SIM's numbers (EF_ECC) and without a SIM 000, 08, 110, 999, 118 and
// 119 (1.24, mm_iface_modem_voice_authorize_outgoing_call): the emergency
// numbers where the phone is (emergency.hpp) are kept in a file, one a
// line, which Kario's ModemManager reads as well (patch 0017, the file
// named by MM_EMERGENCY_NUMBERS_FILE). Off the network the modem says the
// networks within reach (GetCellInfo; without a SIM or with a locked one
// only with patch 0018), whose country chooses those numbers. The SIM's
// own (Sim.EmergencyNumbers) ModemManager reads through an AT port alone:
// while it says none, telephonyd asks the board's program for EF_ECC
// (uicc_link.hpp's ecc) once for the card, on a connection of its own,
// and takes its numbers (ecc_numbers) until ModemManager says some.
//
// The way to mobile service after telephonyd starts goes into the journal
// a stage a line, each with the boot's monotonic time: ModemManager on the
// bus, its modem, the SIM's state, Enable asked, enabled, registered and
// the first signal bars; each stage once, the first time it comes, and
// none after the first signal.
//
// The SIM's logical channels (uicc.hpp) go through the board's program
// (uicc_link.hpp): ModemManager has none; so does a reading of EF_DIR, on
// a connection of its own. They go with the card (its Sim "/"), the
// modem, and ModemManager; a modem made anew takes them too.
//
// Given the radio access technologies the board lets the modem use
// (sku.json's modem_modes: the QCM6490 boards' LTE and WCDMA, never 5G NR,
// whose idle costs their week of standby), it asks ModemManager for them
// (Modem.SetCurrentModes) once the modem is enabled, and again after each
// enable (airplane mode) and for each modem made anew (ModemManager or the
// modem restarted), never while a call is up, being read or waiting to go
// out: a new mode can take the modem off its cell. ModemManager (1.24)
// answers at once when the modem has them already, and a QMI modem keeps
// them in its own memory (a permanent change); a refusal goes into the
// journal, the modem keeping the modes it has. An emergency call is the
// modem's to place within them or not: ModemManager dials it as any other.
// Without them nothing is asked.
#pragma once

#include <systemd/sd-bus.h>

#include <chrono>
#include <cstdint>
#include <deque>
#include <map>
#include <optional>
#include <set>
#include <string>
#include <variant>
#include <vector>

#include "mm_state.hpp"
#include "modem.hpp"
#include "uicc_link.hpp"

namespace tel {

class MmModem : public Modem {
public:
    // ims_status: the program that says the modem's IMS registration
    // (ims.hpp), "" for none. modem_grace: how long a lost modem's status
    // is held for the next, and an emergency call dialled without a modem
    // waits for one (0: not at all). sim_phonebook: the program that
    // reads the SIM's phone book (sim_book_reading), "" for AT commands.
    // emergency_file: where the emergency numbers are kept for
    // ModemManager, "" nowhere. uicc_socket: the board's SIM channel
    // program's (uicc_link.hpp), "" for none. modes: the radio access
    // technologies the board lets the modem use, none to ask for none.
    // modem_restart: the file that asks root for the modem's restart, ""
    // for none. ims_down_wait: how long IMS is lost before the modem
    // re-registers on the network (0: never).
    MmModem(Loop& loop, Events events, std::string ims_status = {},
            std::chrono::milliseconds modem_grace = std::chrono::seconds(30), std::string sim_phonebook = {},
            std::string emergency_file = {}, std::string uicc_socket = {}, std::optional<mm::Modes> modes = {},
            std::string modem_restart = {}, std::chrono::milliseconds ims_down_wait = std::chrono::minutes(1));
    ~MmModem() override;
    MmModem(const MmModem&) = delete;
    MmModem& operator=(const MmModem&) = delete;

    // Connects to the system bus ($DBUS_SYSTEM_BUS_ADDRESS when set).
    Result start();
    // The bus connection broke; the loop has been stopped.
    bool failed() const { return failed_; }

    Status status() const override;
    std::vector<Call> calls() const override;
    std::expected<std::string, std::string> dial(std::string_view number) override;
    Result answer(std::string_view id) override;
    Result hangup(std::string_view id) override;
    Result hold(std::string_view id, bool on) override;
    Result mute(std::string_view id, bool on) override;
    Result send_dtmf(std::string_view id, std::string_view tones) override;
    std::expected<std::string, std::string> send_sms(std::string_view to, std::string_view text, std::string_view id) override;
    void ack_sms(std::string_view id) override;
    void ack_cb(std::string_view id) override;
    Result unlock(std::string_view pin, std::string_view puk) override;
    Result set_pin_lock(std::string_view pin, bool on) override;
    Result change_pin(std::string_view pin, std::string_view new_pin) override;
    void ussd_initiate(std::string_view code, UssdReply done) override;
    void ussd_respond(std::string_view response, UssdReply done) override;
    Result ussd_cancel() override;
    // ModemManager has no phone book interface: the board's program, else
    // AT commands through Modem.Command, which it takes only when it runs
    // with --debug.
    void sim_contacts(SimContactsReply done) override;
    // Voice.CallWaitingQuery and CallWaitingSetup, which ModemManager (1.24)
    // hands to the modem without looking at its state: off the network
    // they are refused here, as a dial is.
    void call_waiting(SwitchReply done) override;
    void set_call_waiting(bool on, SwitchReply done) override;
    // Radio off: Modem.Enable(false), then SetPowerState(low); on:
    // SetPowerState(on), then Enable. An emergency call on a failed or
    // locked modem goes out once its SetPowerState(on) has been taken:
    // through the retries of a refused one it waits, dialing. Data on: Simple.Connect with the
    // internet APN (set_apn) once registered, unless roaming where the
    // switches keep it down; off: Simple.Disconnect of that bearer alone.
    // Another APN (or the same with other settings), or roaming where it
    // may not be up, disconnects first. Bearers others brought up for IMS
    // or emergency calls (mm::bearer_role) are neither the data link nor
    // disconnected. The plan's attach APN goes to
    // Modem3gpp.SetInitialEpsBearerSettings where the modem's differs,
    // before the modem is enabled where it can.
    Result set_radio(bool on) override;
    Result set_data(bool on) override;
    Result set_data_roaming(bool on, bool national) override;
    void set_apn(const ApnPlan& plan) override;
    // A second bearer, Simple.Connect on the MMS APN with apn-type mms.
    void mms_connect(MmsReply done) override;
    void mms_release() override;
    // Quiet: ModemManager's terse state (SIGUSR1, Kario's patch 0009), the
    // modem's indications down to calls, messages and USSD; not quiet, its
    // sync (SIGUSR2), which also reads again what went unreported. Sent
    // once the modem is enabled (enabling sets its indications up anew),
    // and only to a ModemManager that catches both (mm::catches). Root's
    // ModemManager takes them from telephonyd, a user of its own, through
    // the CAP_KILL its unit leaves it.
    void set_quiet(bool on) override;
    // Kept in emergency_file too, replaced whole.
    void set_emergency(std::vector<std::string> numbers) override;
    // Through the board's program, while its socket is there; a card
    // ModemManager says is out is refused without asking it. EF_DIR on
    // uicc_dir_.
    bool uicc() const override { return uicc_.available(); }
    void uicc_open(std::string aid, UiccReply done) override;
    void uicc_transmit(int number, std::string apdu, ApduReply done) override { uicc_.transmit(number, std::move(apdu), std::move(done)); }
    void uicc_close(int number) override { uicc_.close(number); }
    void uicc_dir(RecordsReply done) override;

    // D-Bus property values telephonyd reads: integers (and booleans),
    // strings and object paths (byte arrays as hex), string and path
    // lists, integer maps (a{uu}) and pairs ((uu), as a map of one),
    // dictionaries of integers and strings (a{sv}, its other members left
    // out), and the modem's ports (a(su): name -> type, as an integer map).
    using Pairs = std::vector<std::pair<long long, long long>>;
    using Ints = std::map<std::string, long long>;
    using Prop = std::variant<std::monostate, long long, std::string, std::vector<std::string>, Pairs, Ints, mm::Dict>;
    using Props = std::map<std::string, Prop>;
    using Ifaces = std::map<std::string, Props>;
    using Reply = std::function<void(sd_bus_message* reply, const sd_bus_error* error)>;
    using Args = std::function<int(sd_bus_message* m)>;

private:
    struct Device {
        std::string path;
        long long state = 0, quality = 0, access = 0, reg = 0;
        // When the registration was last lost, on the loop's clock: whole
        // seconds cannot tell a loss just before a call (Tracked::began)
        // from one during it.
        Loop::Clock::time_point off_network{};
        long long lock = 0, failed_reason = 0;
        long long facility_locks = 0;  // Modem3gpp EnabledFacilityLocks: bit 0, the SIM's PIN
        Pairs retries;
        std::string op, sim, imei;
        std::vector<std::string> own;
        bool voice = false, messaging = false, ussd = false, cell_broadcast = false;
        long long sms_storage = 0;  // Messaging.DefaultStorage (MMSmsStorage), 0 until known
        // An Enable waiting for its answer; one that failed, asked again
        // after enable_wait (the timer of enable_gen), at once for an
        // emergency call or a change of the radio.
        bool enabling = false, gave_up = false;
        std::chrono::milliseconds enable_wait{};
        int enable_gen = 0;
        int offline = 0;  // Enables refused in a row with Core.Retry
        // Airplane mode's Enable(false) or SetPowerState(low), or the
        // SetPowerState(on) that ends it, failed: asked again after
        // radio_wait (the timer of radio_gen), at once when the radio is
        // switched again or an emergency number is dialled on a failed or
        // locked modem left in low power.
        bool radio_failed = false;
        std::chrono::milliseconds radio_wait{};
        int radio_gen = 0;
        // IMS read registered since the modem was made or last
        // re-registered; IMS lost since ims_down_since (the timer of
        // ims_down_gen), the wait over (due), once more for an IMS bearer
        // up (more), what holds the re-registration back as last said;
        // the re-registration going down and up, and since when it waits
        // for the network.
        bool ims_seen = false, ims_down = false, ims_down_due = false, ims_down_more = false;
        Loop::Clock::time_point ims_down_since{};
        int ims_down_gen = 0;
        std::string ims_down_held;
        bool reregistering = false;
        std::optional<Loop::Clock::time_point> reregistered;
        // Sim went from a SIM to "/": the card was taken out and the modem
        // is being disabled and removed. Never enabled or powered again.
        bool sim_left = false;
        long long ussd_state = 0;
        bool ussd_busy = false;     // an Initiate or Respond is waiting for the network
        bool ussd_waiting = false;  // the network waits for a Respond
        // The SIM's home network (Sim.OperatorIdentifier, read once it is
        // unlocked), its SPN and GID1 (Sim.OperatorName, Sim.Gid1), the
        // network's (Modem3gpp.OperatorCode), the network's zone and time
        // (Modem.Time).
        std::string sim_mcc, net_mcc, sim_mnc, net_mnc, spn, gid1;
        std::vector<std::string> sim_emergency;  // Sim.EmergencyNumbers
        bool sim_asked = false, sim_read = false;
        // EF_ECC's numbers as the board's program read them (ask_ecc), and
        // whether it was asked for this card.
        std::vector<std::string> sim_ecc;
        bool ecc_asked = false;
        // Off the network: the country of the networks within reach
        // (GetCellInfo, mm::cell_mcc), whether the last answer named no
        // cell at all, a request waiting for its answer, and when it was
        // last asked; a refusal said once.
        std::string cell_mcc;
        bool no_cells = false, cell_asking = false, cell_warned = false;
        Loop::Clock::time_point cell_at{};
        std::optional<Nitz> nitz;
        // Modem.PowerState (power: as SetPowerState last asked for it,
        // until ModemManager says otherwise or the request fails; said: as
        // ModemManager last said it), the SetPowerState requests waiting
        // for their answer, and Ports; its bearers (Bearer.Connected,
        // BearerType, Interface, Ip4Config, Ip6Config and Properties, by
        // path; known once read); a Disable, Connect or Disconnect waiting
        // for its answer; a Connect that failed (tried again after
        // connect_wait, the timer of connect_gen, and at once when the
        // registration, a switch or the APN changes).
        long long power = 0, power_said = 0;
        int powering = 0;
        Ints ports;
        struct Bearer {
            bool known = false, connected = false;
            long long type = 0;
            std::string iface;
            mm::Dict props;
            std::optional<IpConfig> ip4, ip6;
            int mtu = 0;
        };
        std::map<std::string, Bearer> bearers;
        bool disabling = false, connecting = false, disconnecting = false, connect_failed = false;
        std::chrono::milliseconds connect_wait{};
        int connect_gen = 0;
        // The bearer telephonyd's last Simple.Connect made and the APN it
        // asked with: what that bearer is, whatever its Properties say.
        std::string own_bearer;
        Apn own_apn;
        // The same for the MMS bearer, with its Connect or Disconnect
        // waiting for an answer.
        std::string mms_bearer;
        Apn mms_apn;
        bool mms_connecting = false, mms_disconnecting = false;
        // Modem3gpp.InitialEpsBearerSettings (none before it is read or
        // without LTE) and the initial EPS bearer (InitialEpsBearer), with
        // its Properties once read; a SetInitialEpsBearerSettings waiting
        // for its answer and the APN it last asked with, not asked again.
        std::optional<mm::Dict> eps, eps_props;
        std::string eps_bearer;
        bool eps_reading = false, attaching = false;
        std::optional<Apn> eps_asked;
        // Modem.CurrentModes as ModemManager last said them; whether the
        // board's were asked for since the modem was last enabled; the
        // calls it announced (or had as it came) still being read.
        std::optional<mm::Modes> modes;
        bool modes_asked = false;
        int calls_reading = 0;
    };
    struct Tracked {
        Call call;
        std::string path;  // empty until CreateCall answers
        Loop::Clock::time_point began{};  // call.started on the clock of Device::off_network
        bool hung_up = false;
        bool answering = false;
        // Start, Accept or HoldAndAccept sent for this call, not yet answered,
        // and the reason of the end ModemManager announced before its reply.
        bool replying = false;
        std::optional<std::int64_t> ended_by;
        bool alerted = false;  // rang at the other end
        // Start sent, not answered: ModemManager on QMI learns the call's
        // index from the dial's answer, and a Hangup before it fails, ends
        // the call in ModemManager and leaves the modem dialling.
        bool starting = false;
    };

    template <void (MmModem::*F)(sd_bus_message*)>
    static int on_signal(sd_bus_message* m, void* self, sd_bus_error*);

    // dest: ModemManager when null.
    void invoke(const std::string& path, const char* iface, const char* member, const Args& args, Reply done,
                std::uint64_t timeout_usec = 0, const char* dest = nullptr);
    Reply logged(std::string what);
    void pump();
    void tick();
    void fail(const std::string& why);

    void discover();
    void adopt(const std::string& path, const Ifaces& ifaces);
    void apply(const std::string& iface, const Props& props, bool initial);
    // keep: a call not on the modem (the emergency call waiting), left be.
    void drop_calls(const std::string& why, const std::string& keep = {});
    void drop_modem(const std::string& why);
    // The modem is gone, or going with its card: no call can go out on it.
    bool no_modem() const { return !modem_ || modem_->sim_left; }
    // The emergency call waiting (sos_) has no modem: it waits for the
    // next for the modem grace at most, then fails.
    void wait_for_modem();
    // The modem says what it will go on saying: failed, locked, enabled,
    // or disabled where it is to stay so.
    bool settled() const;
    // The modem failed for want of a SIM: emergency calls only.
    bool sim_absent() const;
    // Why the modem places no call or SMS but an emergency call now (failed,
    // off the network, emergency calls only), "" when it can or is gone.
    std::string_view refusal() const;
    // Whether a failed call's cause is no network (kCauseNoNetwork): as
    // refusal() has it for a modem ModemManager registers; one it never
    // enabled (failed, locked) keeps the registration it was made with, and
    // is out of reach only when its last answer of the cells within reach
    // named none.
    bool out_of_reach() const;
    // mm::on_network of the modem; false without one.
    bool on_network() const;
    // Why a request of the network's call services (call waiting) cannot
    // go to the modem now, "" when it can.
    std::string service_refusal() const;
    void end_hold();
    void give_up_hold();
    Status live_status() const;
    // What decides the attach APN of a modem with LTE is being read (the
    // SIM's identity, which chooses the APNs, and the attach bearer's
    // settings) or the APN is being set: its Enable waits.
    bool attach_pending() const;
    void maybe_enable();
    // The modem held offline (Device::offline): writes modem_restart_,
    // at most as often as kRestartFirst and kRestartMax allow.
    void ask_restart(const std::string& why);
    void follow_radio();
    // The re-registration's radio: down as airplane mode takes it, then up
    // once the modem is disabled in low power, or at once for an emergency
    // call; nothing while a request of it waits for its answer.
    void follow_reregister();
    // Places the emergency call waiting (sos_) once the modem can and
    // room_for_sos says it has room.
    void maybe_place_sos();
    // What the emergency call waiting (sos_) waits for, said to the user
    // (Call::waiting): a modem (none, or the one there going with its
    // card), or its radio (airplane mode ending, a SetPowerState(on), a
    // disabled modem's Enable); "" for neither (the calls it ends).
    std::string_view sos_waits() const;
    // Sets each call's waiting, sos_waits for the emergency call waiting
    // and "" for the others, with a call event for each one that changed.
    void follow_waits();
    // Hangs up the calls make_room names beside the emergency call waiting
    // (once each) and says whether they are gone: it goes out only once
    // ModemManager has ended them (HoldAndAccept would resume a held one
    // still there).
    bool room_for_sos();
    // The calls a dial counts (second_call, make_room, the call to hold):
    // not those hung up once their Hangup is with ModemManager, which
    // places a call meanwhile (1.24: CreateCall and Start look at no other
    // call) and ends the call hung up as the modem answers End Call; those
    // whose Hangup waits for Start's answer are still being dialled.
    std::vector<Call> standing() const;
    void power_down();
    // A refused SetPowerState(on) of a failed or locked modem ends the
    // emergency call waiting on it only where asking again cannot help
    // (Unsupported, Unauthorized, AccessDenied, and WrongState for a locked
    // one); otherwise the call waits for the retry.
    void set_power(long long to);
    // Journals a failed request of airplane mode (on: of its end) with
    // the wait and asks again after it (radio_failed); one the radio was
    // switched away from meanwhile is only journaled.
    void radio_refused(const std::string& what, bool on);
    void maybe_connect();
    void maybe_attach();
    void maybe_mms();
    // Why the MMS bearer may not be up now, "" when it may.
    std::string mms_blocked() const;
    void mms_answer(const std::expected<std::optional<DataLink>, std::string>& r);
    // Simple.Disconnect of one bearer; busy is the Device's flag for it.
    void disconnect(const std::string& bearer, bool Device::*busy, std::string what);
    // What the bearer at path is for: the data link and the MMS bearer
    // telephonyd made, else mm::bearer_role.
    mm::BearerRole role(const std::string& path, const Device::Bearer& b) const;
    // Whether the bearer at path is the link the APN asks for (set_apn).
    bool current(const std::string& path, const Device::Bearer& b) const;
    void fetch_bearer(const std::string& path);
    void fetch_eps_bearer();
    void bearer_props(Device::Bearer& b, const Props& p);
    void sim_props(const Props& p);
    // roaming_kind of the registration.
    std::string roaming() const;
    void place(const std::string& id);
    // Places the call once the connected one is held: with no call waiting
    // or held, HoldAndAccept only holds it.
    void hold_and_place(const std::string& id);
    void hang_up(Tracked& t);
    void send_hangup(const Tracked& t);
    void publish();

    void on_owner(sd_bus_message* m);
    void on_added(sd_bus_message* m);
    void on_removed(sd_bus_message* m);
    void on_props(sd_bus_message* m);
    void on_call_added(sd_bus_message* m);
    void on_call_deleted(sd_bus_message* m);
    void on_call_state(sd_bus_message* m);
    void on_sms_added(sd_bus_message* m);
    void on_cbm_added(sd_bus_message* m);
    void on_network_time(sd_bus_message* m);
    void fetch_sim();
    void fetch_network_time();
    void network_time(std::string_view iso);

    Tracked* find(std::string_view id);
    void fetch_call(const std::string& path);
    // fetch_call's answer: the call at path, tracked unless it ended.
    void take_call(const std::string& path, sd_bus_message* m, const sd_bus_error* e);
    // id by value: callers pass the call's own id (calls_, sos_), which ending it erases.
    // A failed call's cause is `cause` when given, else as out_of_reach() has it.
    void end(std::string id, const std::string& reason, bool delete_on_modem, const std::string& error = {}, const char* cause = nullptr);
    // Ends the call as failed with why, which also goes into the journal.
    void fail_call(const std::string& id, const std::string& why, bool delete_on_modem, const char* cause = nullptr);
    // The reply to the call's Start, Accept or HoldAndAccept: `what` failed
    // when e is set.
    void settle_call(const std::string& id, std::string_view what, const sd_bus_error* e);
    void call_ended(const std::string& id, std::int64_t reason, bool delete_on_modem);
    void emit(const Call& c);
    void fetch_sms(const std::string& path);
    // A message ModemManager announced could not be read: asked for again,
    // less often each time, unless it is gone (no longer exported).
    void sms_unread(const std::string& path, const std::string& why, bool gone);
    // id: a received message's, which the journal then gets once it is deleted.
    void delete_sms(const std::string& path, const std::string& id = {});
    // A Delete of the object at path on that modem failed with e: again
    // asks for it once more later, unless ModemManager does not have it.
    void delete_failed(const std::string& path, const std::string& modem, const sd_bus_error* e, std::function<void()> again);
    void delivery_report(const std::string& path, const Props& props);
    void fetch_cbm(const std::string& path);
    // A cell broadcast ModemManager announced could not be read: asked for
    // again until it is read or gone.
    void cbm_unread(const std::string& path, const std::string& why, bool gone);
    void delete_cbm(const std::string& path);
    void set_cb_channels();
    void ussd_request(const char* member, std::string arg, UssdReply done);
    using AtReply = std::function<void(std::expected<std::string, std::string>)>;
    void at(const std::string& path, std::string command, unsigned seconds, AtReply done);
    void ussd_changed(const Props& p);
    void ussd_ended();
    // What the IMS registration follows: the registration on 4G or 5G and
    // the IMS bearers up; "" off 4G and 5G.
    std::string ims_key() const;
    void follow_ims();
    void ask_ims();
    // After each IMS reading: IMS lost since it was registered starts the
    // wait, registered or off 4G and 5G ends it; past the wait, still lost,
    // the modem re-registers when nothing holds it back (reregister_held).
    void follow_ims_down();
    void ims_down_after(std::chrono::milliseconds wait);
    void ims_down_end();
    // What the re-registration waits for, "" for nothing.
    std::string reregister_held() const;
    void reregister();
    // The re-registered modem back on the network: a journal line.
    void follow_reregistered();
    // The modem re-registering, or back on for less than kReregisterHold
    // and not yet on the network: messages wait rather than fail.
    bool reregistering() const;
    // The next message waiting (outbox_) to ModemManager once none is
    // being sent; one that cannot go any more fails.
    void send_next();
    // A message sent (why "") or failed: its event, and why in the journal.
    void sms_out(Sms out, const std::string& why);
    void follow_quiet();
    // Asks for the board's modes (modes_) once the modem is enabled, once
    // until it is enabled again; held back while a call is up, being read
    // or waiting to go out.
    void follow_modes();
    // Asks the modem off the network for the networks within reach: as it
    // leaves the network or settles off it, then at most every kCellEvery
    // while it stays off, never while quiet (each request wakes the phone).
    // With its radio off none is within reach.
    void follow_cells();
    void find_mm_pid();
    // key: the stage (stages_), what: its line.
    void stage(const std::string& key, std::string_view what);
    void follow_stages();
    // The card, the modem or ModemManager went: the SIM's channels with it.
    void uicc_gone();
    // The SIM read and ModemManager naming none of its emergency numbers:
    // the board's program asked for EF_ECC, once for the card; its answer,
    // or why there is none, a journal line. An answer for a card gone
    // since (ecc_gen_) is dropped.
    void ask_ecc();

    Loop& loop_;
    Events ev_;
    sd_bus* bus_ = nullptr;
    bool failed_ = false, warned_absent_ = false;
    bool mm_running_ = false;  // ModemManager answered or owns its name
    std::optional<Device> modem_;
    // The modem last lost while its status is held: its path, why and
    // when; the status held; the hold's timer (its generation).
    struct Lost {
        std::string path, why;
        Loop::Clock::time_point at;
    };
    std::optional<Lost> lost_;
    std::optional<Status> held_;
    std::chrono::milliseconds modem_grace_;
    int hold_gen_ = 0;
    // The last modem went with its card taken out (sim_left) and none has
    // come since: the SIM is absent, held or not.
    bool card_out_ = false;
    std::string last_sim_;  // the settled modem's SIM state the journal last got
    std::map<std::string, Tracked> calls_;
    std::map<std::string, std::string> by_path_;
    std::set<std::string> receiving_, delivered_;
    std::map<std::string, int> sms_tries_;  // messages not read yet: the tries so far
    std::map<std::string, std::chrono::milliseconds> cbm_waits_;  // cell broadcasts not read yet: the last wait
    // Received messages and cell broadcasts phone-smsd has not
    // acknowledged: id -> object path, deleted on the modem on its ack.
    std::map<std::string, std::string> unacked_sms_, unacked_cbm_;
    std::set<std::string> cbm_receiving_, cbm_seen_;
    // Deletes ModemManager could not do, by object path: the last wait and
    // the generation of the timer that asks again.
    struct Deleting {
        std::chrono::milliseconds wait{};
        int gen = 0;
    };
    std::map<std::string, Deleting> deleting_;
    int delete_gen_ = 0;
    // Sent messages waiting for their delivery report, by object path.
    std::map<std::string, Sms> reports_;
    // Messages to send after the one being sent (sending_, its id; "" for
    // none), each with the time it must have gone by.
    struct Outgoing {
        Sms sms;
        Loop::Clock::time_point until;
    };
    std::deque<Outgoing> outbox_;
    std::string sending_;
    std::string last_status_;
    long long boot_ = unix_now();
    int next_call_ = 0, next_sms_ = 0;
    bool radio_ = true, data_ = true, data_roaming_ = false, national_ = true;
    // The APNs to connect with; none until the service chose them for the
    // SIM in the modem.
    std::optional<ApnPlan> plan_;
    // An emergency call waiting for the radio to come up, for a modem or for
    // the calls it ends (room_for_sos), not yet asked of ModemManager; its
    // wait for a modem (the timer's generation, 0 while it waits for none)
    // and since when.
    std::string sos_;
    int sos_wait_ = 0, sos_gen_ = 0;
    Loop::Clock::time_point sos_since_{};
    // mms.connect: what waits for the MMS bearer, and until when it is held.
    std::vector<MmsReply> mms_waiting_;
    Loop::Clock::time_point mms_until_{};
    // The IMS registration the program last said, and why it said none; ""
    // off 4G and 5G. Asked when ims_key changes, at each call placed on 4G
    // or 5G, and again while it is registering, less often each time.
    std::string ims_program_, ims_, ims_error_, ims_key_;
    bool ims_asking_ = false, ims_again_ = false;
    std::chrono::milliseconds ims_retry_{};
    // set_quiet's last word, none before it; what ModemManager was last
    // told of its modem, none when that is unknown (telephonyd restarted
    // under a running ModemManager). Its process: 0 until asked, -1 when
    // it cannot be signalled; asked again for each ModemManager that comes
    // (owner_gen_).
    std::optional<bool> quiet_, terse_;
    int mm_pid_ = 0, owner_gen_ = 0;
    bool pid_asking_ = false;
    std::string book_program_;
    std::set<std::string> stages_;  // the stages the journal has had
    std::string emergency_file_;
    // uicc_dir_: a connection to the board's program for EF_DIR alone, so
    // that a program from before `dir`, whatever it does with the line
    // (closing the connection, an answer out of turn), touches no channel;
    // uicc_ecc_ one for EF_ECC alone, so too, and so that its answer, as
    // late as the program's 9 s, holds back no `dir` past its own.
    UiccLink uicc_;
    UiccLink uicc_dir_;
    UiccLink uicc_ecc_;
    int ecc_gen_ = 0;
    std::optional<mm::Modes> modes_;
    // The modem's restart: the file that asks for it, the wait before the
    // next ask and its time.
    std::string modem_restart_;
    std::chrono::milliseconds restart_wait_{};
    Loop::Clock::time_point restart_next_{};
    // How long IMS is lost before the modem re-registers (0: never), and
    // the soonest the next re-registration may come.
    std::chrono::milliseconds ims_down_wait_;
    Loop::Clock::time_point reregister_next_{};
};

}  // namespace tel
