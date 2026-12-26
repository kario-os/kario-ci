// The telephony service: RPC methods over the modem, the call log, and
// events for subscribers (the shell, phone-smsd, and phone-audiod where it
// routes calls through a UCM profile). Messages are phone-smsd's
// (32-messaging.md): telephonyd only holds what smsd has not acknowledged.
#pragma once

#include <cstdint>
#include <expected>
#include <functional>
#include <map>
#include <memory>
#include <optional>
#include <set>
#include <string>
#include <vector>

#include "json.hpp"
#include "modem.hpp"

namespace tel {

// log.import's and log.delete's refusal while telephony.json reads locked
// (statefile::Found::kLocked): the entries they change are in the file.
inline constexpr const char* kLogLocked = "the call log is locked: its directory's key is not in the kernel";

struct LogEntry {
    std::string number, dir, result;  // result: answered | missed | rejected | blocked | busy | outgoing
    long long at = 0, duration = 0;
    // An entry another phone kept (log.import) has an id and is imported;
    // the phone's own have neither.
    std::string id;
    bool imported = false;
    json::Value to_json() const;
};

class Service {
public:
    using Emit = std::function<void(const json::Value& event)>;
    using Reply = std::function<void(std::expected<json::Value, std::string>)>;

    // state_dir may be empty (nothing persisted); apns: the carriers' APNs
    // (apns.json), the user's changes on top kept in state_dir.
    Service(std::string state_dir, Emit emit, ApnDb apns = {})
        : dir_(std::move(state_dir)), emit_(std::move(emit)), db_(std::move(apns)), apns_(dir_.empty() ? "" : dir_ + "/apns.json") {
        load();
    }

    // Hands the modem the radio, data and roaming switches kept from the
    // last run (radio.json), before it reaches the network: a phone in
    // airplane mode must not transmit while it starts; and the emergency
    // numbers.
    void attach(Modem* modem, SimModem* sim) {
        modem_ = modem, sim_ = sim;
        restore_radio();
        Status s = modem_->status();
        follow_emergency(s);
        sync_apn(s);
    }
    Modem::Events events();
    // The loop whose timer ends the last fix's time as the emergency
    // numbers' clue (kLocatedFor) while nothing else changes; without one
    // the next status does. Tests: the wall clock, in unix seconds.
    void set_loop(Loop& loop) { loop_ = &loop; }
    void set_clock(std::function<long long()> now) { clock_ = std::move(now); }

    // `reply` may run after this returns: USSD waits for the network.
    // `client` is the connection the request came on (0: none); the SIM's
    // channels it opens are its own, and go with it (client_gone).
    void handle(const std::string& method, const json::Value& params, Reply reply, std::uint64_t client = 0);
    // For requests answered at once, which with SimModem is all of them.
    std::expected<json::Value, std::string> handle(const std::string& method, const json::Value& params, std::uint64_t client = 0);
    // The client's connection ended: the channels it had open close.
    void client_gone(std::uint64_t client);

private:
    std::expected<json::Value, std::string> call(const std::string& method, const json::Value& params);
    void on_call(const Call& c);
    void on_sms(const Sms& s);
    void on_cb(const Cb& c);
    void on_status(const Status& s);
    // Says on stderr, once each, what a status breaks of the backend
    // contract (contract_problems); the status goes out as it is.
    void check(const Status& s);
    // Gives the modem the SIM's internet APN once the SIM is unlocked and
    // either known or on the network (the network's default APN for a SIM
    // the database lacks), with the IP types for the roaming of the last
    // registration (roaming_).
    void sync_apn(const Status& s);
    std::expected<json::Value, std::string> apn_call(const std::string& method, const json::Value& params);
    void queue(json::Object event);
    json::Value ack(const json::Value& keys);
    std::expected<json::Value, std::string> import_log(const json::Value* entries);
    json::Value delete_log(const json::Value* ids);
    void load();
    // telephony.json's log, messages pending and old messages (v) behind
    // what the service has: its own entries first, the file's pending
    // events before its own; what it has, and what phone-smsd acknowledged
    // meanwhile, left out of the file's.
    void take(const json::Value& v);
    void save();
    // A state file read locked is read again before a write: true once it
    // opens, and what this run has not had yet taken from it.
    bool reopen_log();
    bool reopen_radio();
    bool reopen_place();
    void take_place(const json::Value& v, bool network, bool shell);
    void restore_radio();
    void save_radio();
    // Fills in a backend's status the emergency numbers where the phone is
    // (emergency_list); the network it names is the last seen from then on
    // (place.json, last_mcc and when it was last in sight), and the modem
    // gets the numbers when they change, which it says (true) and the
    // journal too.
    bool follow_emergency(Status& s);
    // follow_emergency on the modem's status, which a change goes out in.
    void refollow();
    void save_place();
    // Modem::set_quiet while the screen is off (screen.set) and no call is
    // up; told at the first screen.set and at each change after.
    void follow_quiet();
    // uicc.open, uicc.transmit, uicc.close, uicc.dir; the card's channels gone (Events::uicc).
    void uicc_open(const json::Value& p, Reply reply, std::uint64_t client);
    void uicc_transmit(const json::Value& p, Reply reply, std::uint64_t client);
    void uicc_close(const json::Value& p, std::uint64_t client);
    void uicc_dir(Reply reply);
    void on_uicc();
    // sim.uicc: the simulated card's rules and purse.
    std::expected<json::Value, std::string> sim_uicc(const json::Value& p);

    std::string dir_;
    Emit emit_;
    Modem* modem_ = nullptr;
    SimModem* sim_ = nullptr;
    // Newest first, at most max_log; next_import_ numbers imported entries.
    std::vector<LogEntry> log_;
    long long next_import_ = 1;
    // The events phone-smsd must not miss, oldest first, each with its
    // "key", until smsd acknowledges them (sms.ack): received messages and
    // cell broadcasts, outgoing messages' outcomes. Kept across restarts;
    // after one of either side, smsd gets them again (sms.pending).
    std::vector<json::Object> pending_;
    // The messages telephonyd kept before phone-smsd, until smsd has taken
    // them over (sms.legacy, sms.legacy_drop).
    json::Array legacy_;
    // The ids of the messages smsd handed over (sms.send), the newest
    // max_sent_ids: smsd restarted before the answer hands one over again,
    // not knowing whether this process had it, and it goes out once. One
    // that failed, or that smsd sends again for the user ("again": smsd
    // fails one left sending without telling telephonyd), goes again. In
    // memory only.
    std::vector<std::string> sent_ids_;
    // sim.sms "held": the message is queued but not announced, as if
    // telephonyd had died between storing it and telling anyone.
    bool unannounced_ = false;
    bool radio_on_ = true, data_on_ = true, roaming_on_ = false, national_on_ = true;
    std::optional<bool> screen_on_, quiet_;
    // The last network seen (its mobile country code) and when it was last
    // in sight (unix s; saved_seen_ the time place.json has), the Shell's
    // region and the country of its last fix with when it was taken
    // (region.set), kept across restarts; the emergency numbers the modem
    // has. in_sight_: the last status had a network registered on or
    // within reach. located_timer_: the fix whose end a timer waits for.
    std::string last_mcc_, region_, located_;
    long long last_seen_ = 0, saved_seen_ = 0, located_at_ = 0, located_timer_ = 0;
    bool in_sight_ = false, region_told_ = false;
    Loop* loop_ = nullptr;
    std::function<long long()> clock_ = unix_now;
    // The state files that read locked (their directory's key not in the
    // kernel, 43-phone-partitions.md §11.3), not written until a read finds
    // them open: an empty call log or the defaults would go over the
    // user's. The keys phone-smsd acknowledged meanwhile that only the
    // file may hold.
    bool log_locked_ = false, radio_locked_ = false, place_locked_ = false;
    std::vector<std::string> acked_locked_;
    EmergencyList emergency_;
    ApnDb db_;
    ApnStore apns_;
    // roaming_kind of the last status registered.
    std::string roaming_;
    // Calls the shell declined for the block list (hangup "blocked"): the
    // log says blocked rather than rejected.
    std::vector<std::string> blocked_;
    std::set<std::string> broken_;
    // The SIM's logical channels open, by handle ("u1", "u2", ...; never
    // given twice), each its number on the card and the client that opened
    // it, the only one that may use it; the card's generation, one more
    // each time its channels went with it.
    struct UiccChannel {
        int number;
        std::uint64_t client;
    };
    std::map<std::string, UiccChannel> uicc_;
    long long next_uicc_ = 1;
    int uicc_gen_ = 0;
};

}  // namespace tel
