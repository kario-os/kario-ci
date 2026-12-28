#include "service.hpp"

#include <algorithm>
#include <charconv>
#include <cstdlib>
#include <filesystem>
#include <map>
#include <optional>
#include <print>
#include <ranges>
#include <string>
#include <string_view>

#include "statefile.hpp"

namespace tel {

namespace fs = std::filesystem;

// max_pending: what phone-smsd has not taken while it is down; past it the
// oldest goes (a modem's own storage holds a few dozen). max_import: the
// entries one log.import takes (the switch protocol's batch).
constexpr size_t max_log = 200, max_pending = 1000, max_import = 500, max_sent_ids = 256;

// What numbers in requests and telephony.json may be: the simulated
// network's latencies (sim.slow), and integers a double holds exactly.
constexpr long long max_sim_latency_ms = 60'000, max_exact = 1LL << 53;

using json::integer;

namespace {

// The modem lets a message or broadcast go once phone-smsd has it.
void ack_modem(Modem* modem, const json::Value& ev) {
    if (!modem) return;
    if (const json::Value* c = ev.find("cb")) modem->ack_cb(c->str("id"));
    else if (const json::Value* s = ev.find("sms"); s && s->str("dir") == "in") modem->ack_sms(s->str("id"));
}

// A state file that read locked, read again: none while it still does.
std::optional<statefile::Read> reopened(const std::string& path, std::string_view damaged) {
    auto r = statefile::read(path);
    if (r.found == statefile::Found::kLocked) return std::nullopt;
    std::println("phone-telephonyd: state: {}: its directory's key is in the kernel now", path);
    std::fflush(stdout);
    statefile::say(path, r, damaged);
    return r;
}

}  // namespace

json::Value LogEntry::to_json() const {
    json::Object o{{"number", number}, {"dir", dir}, {"result", result}, {"at", at}, {"duration", duration}};
    if (imported) {
        o["id"] = id;
        o["imported"] = true;
    }
    return o;
}

Modem::Events Service::events() {
    return Modem::Events{
        .call = [this](const Call& c) { on_call(c); },
        .sms = [this](const Sms& s) { on_sms(s); },
        .cb = [this](const Cb& c) { on_cb(c); },
        .status = [this](const Status& s) { on_status(s); },
        .unlock = [this](const std::string& e) { emit_(json::Object{{"event", "unlock"}, {"ok", e.empty()}, {"err", e}}); },
        .pin = [this](const std::string& e) { emit_(json::Object{{"event", "pin"}, {"ok", e.empty()}, {"err", e}}); },
        .ussd = [this](const Ussd& u) { emit_(json::Object{{"event", "ussd"}, {"state", u.state}, {"text", u.text}}); },
        .uicc = [this] { on_uicc(); },
    };
}

// uicc.open {aid}: a logical channel to the SIM's applet aid (hex), named
// by a handle; the answer has it and the applet's answer to the SELECT
// (hex). With no aid, a channel to no applet, the MF its current DF, as
// phone-nfcd asks for one to read access rule files by their path.
// Opened after the card left meanwhile, it is not the new card's and is
// not handed out. The channel is the client's (uicc_).
void Service::uicc_open(const json::Value& p, Reply reply, std::uint64_t client) {
    auto aid = from_hex(p.str("aid"), 16);
    if (!aid || (!aid->empty() && aid->size() < 5)) return reply(std::unexpected("aid: 5 to 16 bytes in hex"));
    modem_->uicc_open(std::move(*aid), [this, client, gen = uicc_gen_, reply = std::move(reply)](std::expected<UiccOpened, std::string> r) {
        if (!r) return reply(std::unexpected(r.error()));
        if (gen != uicc_gen_) return reply(std::unexpected(kUiccClosed));
        std::string id = "u" + std::to_string(next_uicc_++);
        uicc_[id] = UiccChannel{.number = r->number, .client = client};
        reply(json::Object{{"channel", id}, {"select", to_hex(r->select)}});
    });
}

// uicc.transmit {channel, apdu}: the APDU (hex) on the channel, its class
// byte given the channel's number; the answer's bytes in hex (apdu). To
// another client than the one that opened it, the channel is not there.
void Service::uicc_transmit(const json::Value& p, Reply reply, std::uint64_t client) {
    std::string id = p.str("channel");
    auto it = uicc_.find(id);
    if (it == uicc_.end() || it->second.client != client) return reply(std::unexpected(kUiccClosed));
    auto apdu = from_hex(p.str("apdu"), 261);
    if (!apdu || apdu->size() < 4) return reply(std::unexpected("apdu: 4 to 261 bytes in hex"));
    if (channel_command(*apdu)) return reply(std::unexpected(kUiccNotOnChannel));
    int number = it->second.number;
    (*apdu)[0] = static_cast<char>(with_channel(static_cast<unsigned char>((*apdu)[0]), number));
    modem_->uicc_transmit(number, std::move(*apdu), [this, id, gen = uicc_gen_, reply = std::move(reply)](std::expected<std::string, std::string> r) {
        if (!r) {
            if (r.error() == kUiccClosed && gen == uicc_gen_) uicc_.erase(id);
            return reply(std::unexpected(r.error()));
        }
        reply(json::Object{{"apdu", to_hex(*r)}});
    });
}

// uicc.close {channel}: one of the client's own; any other handle is
// already closed to it. The handle goes before the backend closes the
// channel: a backend that loses its way to the card meanwhile closes them
// all (on_uicc).
void Service::uicc_close(const json::Value& p, std::uint64_t client) {
    auto it = uicc_.find(p.str("channel"));
    if (it == uicc_.end() || it->second.client != client) return;
    int number = it->second.number;
    uicc_.erase(it);
    modem_->uicc_close(number);
}

// uicc.dir: the card's EF_DIR as the modem reads it, through no channel
// (so a client reads nothing on one): its records, each in hex
// (records). Read as the card left, they are not handed out.
void Service::uicc_dir(Reply reply) {
    modem_->uicc_dir([this, gen = uicc_gen_, reply = std::move(reply)](std::expected<std::vector<std::string>, std::string> r) {
        if (!r) return reply(std::unexpected(r.error()));
        if (gen != uicc_gen_) return reply(std::unexpected(kUiccClosed));
        json::Array records;
        for (const auto& b : *r) records.push_back(to_hex(b));
        reply(json::Object{{"records", std::move(records)}});
    });
}

void Service::client_gone(std::uint64_t client) {
    std::vector<int> numbers;
    for (auto it = uicc_.begin(); it != uicc_.end();) {
        if (it->second.client != client) {
            ++it;
            continue;
        }
        numbers.push_back(it->second.number);
        it = uicc_.erase(it);
    }
    if (numbers.empty()) return;
    std::println("phone-telephonyd: a client went with {} logical channel(s) to the SIM open: closed", numbers.size());
    std::fflush(stdout);
    for (int number : numbers) modem_->uicc_close(number);
}

// sim.uicc's rules (name: rules or arf_rules), SimCard::Rules.
static std::expected<std::vector<SimCard::Rule>, std::string> card_rules(const json::Value& rules, std::string_view name) {
    std::string bad = std::string(name) + ": at most 16 of {aid (5 to 16 bytes or none), app (a SHA-1 or SHA-256 or none), apdu (always, never or "
                                          "8-byte filters) in hex, nfc (always, never or none)}";
    if (!rules.is_array() || std::get<json::Array>(rules).size() > SimCard::kMaxRules) return std::unexpected(bad);
    std::vector<SimCard::Rule> rs;
    for (const auto& r : std::get<json::Array>(rules)) {
        auto aid = from_hex(r.str("aid"), 16), app = from_hex(r.str("app"), 32);
        std::string access = r.str("apdu"), events = r.str("nfc");
        auto apdu = access.empty() || access == "always" ? std::optional<std::string>("\x01")
                  : access == "never"                    ? std::optional<std::string>(std::string(1, '\0'))
                                                         : from_hex(access, 8 * 8);
        auto nfc = events.empty()     ? std::optional<std::string>("")
                 : events == "always" ? std::optional<std::string>("\x01")
                 : events == "never"  ? std::optional<std::string>(std::string(1, '\0'))
                                      : std::nullopt;
        if (!aid || !app || !apdu || !nfc || (!aid->empty() && aid->size() < 5) || (!app->empty() && app->size() != 20 && app->size() != 32) ||
            (apdu->size() > 1 && apdu->size() % 8 != 0))
            return std::unexpected(bad);
        rs.push_back(SimCard::Rule{*aid, *app, *apdu, *nfc});
    }
    return rs;
}

std::expected<json::Value, std::string> Service::sim_uicc(const json::Value& p) {
    SimCard& card = sim_->uicc_card();
    if (const json::Value* rules = p.find("rules")) {
        auto rs = card_rules(*rules, "rules");
        if (!rs) return std::unexpected(rs.error());
        if (auto issued = card.issue_rules(*rs); !issued) return std::unexpected(issued.error());
    }
    if (const json::Value* aram = p.find("aram")) {
        if (!std::holds_alternative<bool>(*aram)) return std::unexpected("aram: true or false");
        card.set_aram(std::get<bool>(*aram));
    }
    if (const json::Value* rules = p.find("arf_rules")) {
        auto rs = card_rules(*rules, "arf_rules");
        if (!rs) return std::unexpected(rs.error());
        card.set_arf_rules(std::move(*rs));
    }
    if (const json::Value* arf = p.find("arf")) {
        if (!std::holds_alternative<bool>(*arf)) return std::unexpected("arf: true or false");
        card.set_arf(std::get<bool>(*arf));
    }
    if (p.find("arf_aid")) {
        auto aid = from_hex(p.str("arf_aid"), 16);
        if (!aid || aid->size() < 5) return std::unexpected("arf_aid: 5 to 16 bytes in hex");
        card.set_arf_aid(std::move(*aid));
    }
    if (p.find("arf_df")) {
        auto df = from_hex(p.str("arf_df"), 2);
        if (!df || df->size() == 1 || *df == "\x3F\x00"sv) return std::unexpected("arf_df: a file ID under the MF (2 bytes in hex) or none");
        card.set_arf_df(std::move(*df));
    }
    if (const json::Value* dir = p.find("ef_dir")) {
        if (!std::holds_alternative<bool>(*dir)) return std::unexpected("ef_dir: true or false");
        card.set_ef_dir(std::get<bool>(*dir));
    }
    if (const json::Value* ecc = p.find("ecc")) {
        constexpr std::string_view bad = "ecc: at most 16 numbers of 1 to 6 digits, or false for no EF_ECC";
        std::optional<std::vector<std::string>> numbers;
        if (ecc->is_array() && std::get<json::Array>(*ecc).size() <= SimCard::kMaxEcc) {
            numbers.emplace();
            for (const auto& n : std::get<json::Array>(*ecc)) {
                const std::string* digits = n.is_string() ? &std::get<std::string>(n) : nullptr;
                if (!digits || digits->empty() || digits->size() > 6 || !std::ranges::all_of(*digits, [](char c) { return c >= '0' && c <= '9'; }))
                    return std::unexpected(std::string(bad));
                numbers->push_back(*digits);
            }
        } else if (!std::holds_alternative<bool>(*ecc) || std::get<bool>(*ecc)) {
            return std::unexpected(std::string(bad));
        }
        sim_->set_ecc(std::move(numbers));
    }
    if (p.find("balance")) {
        auto cents = integer(p.num("balance"), 0, 0x7FFFFFFF);
        if (!cents) return std::unexpected("balance: 0 or more cents");
        if (!card.set_balance(static_cast<int>(*cents))) return std::unexpected("balance: the card's file not written");
    }
    return json::Object{{"balance", static_cast<long long>(card.balance())}, {"channels", static_cast<long long>(card.open_channels())}};
}

// The card's channels went (with the card, the modem, or the backend's
// way to them): their handles go, and the event names them (uicc {closed}).
void Service::on_uicc() {
    ++uicc_gen_;
    json::Array closed;
    for (const auto& [id, _] : uicc_) closed.push_back(id);
    uicc_.clear();
    std::println("phone-telephonyd: {} logical channel(s) to the SIM closed", closed.size());
    std::fflush(stdout);
    emit_(json::Object{{"event", "uicc"}, {"closed", std::move(closed)}});
}

void Service::on_call(const Call& c) {
    if (c.state == "ended") {
        bool blocked = std::erase(blocked_, c.id) > 0;
        std::string result = c.dir == "out" ? (c.reason == "busy" ? "busy" : "outgoing")
                           : c.connected ? "answered"
                           : blocked ? "blocked"
                           : c.reason == "missed" || c.reason == "failed" ? "missed" : "rejected";
        long long dur = c.connected ? c.ended - c.connected : 0;
        log_.insert(log_.begin(), LogEntry{c.number, c.dir, result, c.started, dur});
        if (log_.size() > max_log) log_.resize(max_log);
        save();
    }
    emit_(json::Object{{"event", "call"}, {"call", c.to_json()}});
    follow_quiet();
}

void Service::follow_quiet() {
    if (!modem_ || !screen_on_) return;
    bool quiet = !*screen_on_ && std::ranges::none_of(modem_->calls(), [](const Call& c) { return c.state != "ended"; });
    if (quiet == quiet_) return;
    quiet_ = quiet;
    modem_->set_quiet(quiet);
}

// smsd set "sending" itself; every later outcome waits for its sms.ack.
void Service::on_sms(const Sms& s) {
    json::Object ev{{"event", "sms"}, {"sms", s.to_json()}};
    if (s.dir == "in") ev["key"] = s.id;
    else if (s.state != "sending") ev["key"] = s.id + "@" + s.state;
    if (s.dir == "out" && s.state == "failed") std::erase(sent_ids_, s.id);
    if (ev.contains("key")) queue(ev);
    if (!unannounced_) emit_(ev);
}

void Service::on_cb(const Cb& c) {
    json::Object ev{{"event", "cb"}, {"key", c.id}, {"cb", c.to_json()}};
    queue(ev);
    emit_(ev);
}

void Service::on_status(const Status& backend) {
    Status s = backend;
    follow_emergency(s);
    check(s);
    emit_(json::Object{{"event", "status"}, {"status", s.to_json()}});
    sync_apn(s);
}

// While a network is in sight the time it was last seen moves with each
// status, and out of sight it is that of the first status without it;
// place.json gets it when the network changes and otherwise at most
// hourly, so a restart takes an hour-old time at worst.
bool Service::follow_emergency(Status& s) {
    long long now = clock_();
    std::string seen = s.registered ? s.net_mcc : s.cell_mcc;
    bool there = !seen.empty() && valid_mcc(seen);
    if (there || in_sight_) {
        bool moved = there && seen != last_mcc_;
        if (there) last_mcc_ = seen;
        last_seen_ = now, in_sight_ = there;
        if (moved || now - saved_seen_ >= 3600 || now < saved_seen_) save_place();
    }
    s.last_mcc = last_mcc_;
    s.located = located_;
    s.emergency = emergency_list(EmergencyClues{.sim = s.sim_emergency, .network = s.net_emergency, .net_mcc = s.registered ? s.net_mcc : "",
                                                .cell_mcc = s.cell_mcc, .last_mcc = last_mcc_, .last_seen = last_seen_, .located = located_,
                                                .located_at = located_at_, .now = now, .region = region_});
    if (loop_ && s.emergency.from == "located" && located_timer_ != located_at_) {
        located_timer_ = located_at_;
        loop_->after(std::chrono::seconds(std::max(located_at_ + kLocatedFor - now, 0LL)), [this, at = located_at_] {
            if (located_timer_ != at) return;
            located_timer_ = 0;
            refollow();
        });
    }
    if (s.emergency == emergency_) return false;
    emergency_ = s.emergency;
    if (modem_) modem_->set_emergency(emergency_.numbers);
    static const std::map<std::string, std::string, std::less<>> by{{"network", "the network"},
                                                                    {"cell", "a network within reach"},
                                                                    {"last-network", "the last network seen"},
                                                                    {"located", "the last fix"},
                                                                    {"region", "the region"}};
    auto from = by.find(emergency_.from);
    std::string numbers;
    for (const auto& n : emergency_.numbers) numbers += (numbers.empty() ? "" : " ") + n;
    std::println("phone-telephonyd: emergency numbers {} ({}{})", numbers, emergency_.country.empty() ? "no country's own" : emergency_.country + "'s",
                 from == by.end() ? ": nothing says where the phone is" : ", from " + from->second);
    std::fflush(stdout);
    return true;
}

void Service::refollow() {
    if (Status s = modem_->status(); follow_emergency(s)) {
        check(s);
        emit_(json::Object{{"event", "status"}, {"status", s.to_json()}});
    }
}

void Service::check(const Status& s) {
    for (auto& p : contract_problems(s))
        if (broken_.insert(p).second) std::println(stderr, "phone-telephonyd: the {} backend breaks the Modem contract: {}", s.backend, p);
}

// Every status may change the SIM or the roaming; the modem ignores a plan
// it has. Off the network the roaming of the last registration stays: a
// bearer ModemManager keeps up through a short loss would otherwise be
// connected again with the other IP type, and again once back.
void Service::sync_apn(const Status& s) {
    if (!modem_ || s.sim != "ready") return;
    if (s.registered) roaming_ = s.roaming;
    SimId id{s.sim_mcc, s.sim_mnc, s.spn, s.gid1};
    if (!s.registered && id.carrier().empty()) return;
    modem_->set_apn(apns_.list(db_, id).plan(roaming_));
}

// apn.list: the SIM's APNs; apn.set: op save (apn, with its id to change
// one), delete (id), select (id: the internet APN to use) or reset (the
// database's list again); both answer the list. apn.mms: the first of the
// SIM's MMS APNs with an MMSC, for phone-smsd.
std::expected<json::Value, std::string> Service::apn_call(const std::string& method, const json::Value& p) {
    Status s = modem_->status();
    SimId id{s.sim == "ready" ? s.sim_mcc : "", s.sim_mnc, s.spn, s.gid1};
    if (method == "apn.mms") {
        for (const auto& a : apns_.list(db_, id).apns)
            if (a.has("mms") && !a.mmsc.empty()) return a.to_json();
        return std::unexpected("no MMS APN for this SIM");
    }
    if (method == "apn.set") {
        std::string op = p.str("op");
        ApnStore::Done r;
        if (op == "save") {
            const json::Value* in = p.find("apn");
            if (!in) return std::unexpected("apn: missing");
            auto apn = Apn::from_json(*in);
            if (!apn) return std::unexpected(apn.error());
            auto saved = apns_.save(db_, id, *apn, in->find("password") != nullptr);
            if (!saved) r = std::unexpected(saved.error());
        } else if (op == "delete") {
            r = apns_.remove(db_, id, p.str("id"));
        } else if (op == "select") {
            r = apns_.select(db_, id, p.str("id"));
        } else if (op == "reset") {
            r = apns_.reset(id);
        } else {
            return std::unexpected("op: save, delete, select or reset");
        }
        if (!r) return std::unexpected(r.error());
        sync_apn(modem_->status());
    }
    json::Value out = apns_.list(db_, id).to_json();
    auto& o = std::get<json::Object>(out);
    o["mcc"] = id.mcc;
    o["mnc"] = id.mcc.empty() ? "" : id.mnc;
    o["spn"] = id.mcc.empty() ? "" : id.spn;
    return out;
}

// A message the modem reports again (ModemManager lists its storage after
// a restart, with the same id) is queued once.
void Service::queue(json::Object event) {
    const std::string key = std::get<std::string>(event.at("key"));
    if (std::ranges::any_of(pending_, [&](const json::Object& e) { return std::get<std::string>(e.at("key")) == key; })) return;
    pending_.push_back(std::move(event));
    if (pending_.size() > max_pending) pending_.erase(pending_.begin());
    save();
}

// Entries another phone kept (the switch receiver, docs/36): each goes in
// by its time, so the log stays newest first; one the log has (the same
// number, direction and time) is left out, and so is one past the cap,
// which still holds. Two digits are kept whatever the emergency list says
// now: only an emergency call has them (France's 15), and an entry is a
// record, not a dial. The answer gives each entry's id by place, "" for one
// left out.
std::expected<json::Value, std::string> Service::import_log(const json::Value* entries) {
    if (!entries || !entries->is_array()) return std::unexpected("entries: an array of calls");
    const auto& in = std::get<json::Array>(*entries);
    if (in.size() > max_import) return std::unexpected("at most " + std::to_string(max_import) + " entries an import");
    if (!reopen_log()) return std::unexpected(kLogLocked);
    std::vector<std::string> ids(in.size());
    bool changed = false;
    for (size_t i = 0; i < in.size(); ++i) {
        const json::Value& e = in[i];
        if (!e.is_object()) continue;
        auto at = integer(e.num("at"), 0, max_exact), duration = integer(e.num("duration"), 0, max_exact);
        if (!at || !duration) continue;
        LogEntry x{e.str("number"), e.str("dir"), e.str("result"), *at, *duration};
        bool in_call = x.dir == "in" && (x.result == "answered" || x.result == "missed" || x.result == "rejected");
        bool out_call = x.dir == "out" && (x.result == "outgoing" || x.result == "busy");
        if (!(valid_number(x.number) || two_digits(x.number)) || !(in_call || out_call) || x.at <= 0 || x.duration < 0) continue;
        if (std::ranges::any_of(log_, [&](const LogEntry& o) { return o.number == x.number && o.dir == x.dir && o.at == x.at; })) continue;
        x.id = "i" + std::to_string(next_import_++);
        x.imported = true;
        log_.insert(std::ranges::find_if(log_, [&](const LogEntry& o) { return o.at < x.at; }), x);
        ids[i] = x.id;
        changed = true;
    }
    if (log_.size() > max_log) log_.resize(max_log);
    json::Array out;
    for (auto& id : ids) {
        if (!id.empty() && std::ranges::none_of(log_, [&](const LogEntry& o) { return o.id == id; })) id.clear();
        out.push_back(id);
    }
    if (changed) save();
    return json::Object{{"ids", std::move(out)}};
}

// Deletes the imported entries among ids (an import undone).
json::Value Service::delete_log(const json::Value* ids) {
    size_t n = 0;
    if (ids && ids->is_array())
        for (const auto& id : std::get<json::Array>(*ids))
            if (id.is_string())
                n += std::erase_if(log_, [&](const LogEntry& e) { return e.imported && e.id == std::get<std::string>(id); });
    if (n) save();
    return json::Object{{"deleted", static_cast<long long>(n)}};
}

json::Value Service::ack(const json::Value& keys) {
    int n = 0;
    bool open = reopen_log();
    if (keys.is_array())
        for (const auto& k : std::get<json::Array>(keys)) {
            if (!k.is_string()) continue;
            auto it = std::ranges::find_if(pending_, [&](const json::Object& e) { return std::get<std::string>(e.at("key")) == std::get<std::string>(k); });
            if (it == pending_.end()) {
                if (!open && acked_locked_.size() < max_pending) acked_locked_.push_back(std::get<std::string>(k));
                continue;
            }
            const json::Value ev = *it;
            pending_.erase(it);
            ++n;
            ack_modem(modem_, ev);
        }
    if (n) save();
    return json::Object{{"acked", n}};
}

void Service::handle(const std::string& method, const json::Value& p, Reply reply, std::uint64_t client) {
    if (method == "phonebook.read")
        return modem_->sim_contacts([reply = std::move(reply)](std::expected<std::vector<SimContact>, std::string> r) {
            if (!r) return reply(std::unexpected(r.error()));
            json::Array a;
            for (const auto& c : *r) a.push_back(c.to_json());
            reply(json::Object{{"contacts", std::move(a)}});
        });
    if (method == "dial" && sim_ && sim_->dial_latency() > std::chrono::milliseconds::zero())
        return sim_->after(sim_->dial_latency(), [this, p, reply = std::move(reply)] { reply(call("dial", p)); });
    // mms.connect: phone-smsd brings up the MMS access point for a transfer
    // and lets it go with mms.disconnect. The answer is the link's
    // interface and addresses (as data_ip) with shared false, or shared
    // true alone when MMS goes over the data link.
    if (method == "mms.connect")
        return modem_->mms_connect([reply = std::move(reply)](std::expected<std::optional<DataLink>, std::string> r) {
            if (!r) return reply(std::unexpected(r.error()));
            json::Value link = *r ? (*r)->to_json() : json::Object{};
            auto& o = std::get<json::Object>(link);
            o["shared"] = !r->has_value();
            reply(std::move(link));
        });
    // callwaiting.get, callwaiting.set {on}: the network's call waiting
    // service, answered {on} as the network has it.
    if (method == "callwaiting.get")
        return modem_->call_waiting([reply = std::move(reply)](const std::expected<bool, std::string>& r) {
            if (!r) return reply(std::unexpected(r.error()));
            reply(json::Object{{"on", *r}});
        });
    if (method == "callwaiting.set") {
        const json::Value* on = p.find("on");
        if (!on || !std::holds_alternative<bool>(*on)) return reply(std::unexpected("on: true or false"));
        bool want = std::get<bool>(*on);
        return modem_->set_call_waiting(want, [reply = std::move(reply), want](const std::expected<bool, std::string>& r) {
            if (!r) {
                std::println(stderr, "phone-telephonyd: turning call waiting {} failed: {}", want ? "on" : "off", r.error());
                return reply(std::unexpected(r.error()));
            }
            std::println("phone-telephonyd: call waiting {}", *r ? "on" : "off");
            std::fflush(stdout);
            reply(json::Object{{"on", *r}});
        });
    }
    if (method == "uicc.open") return uicc_open(p, std::move(reply), client);
    if (method == "uicc.transmit") return uicc_transmit(p, std::move(reply), client);
    if (method == "uicc.dir") return uicc_dir(std::move(reply));
    if (method == "uicc.close") {
        uicc_close(p, client);
        return reply(json::Object{});
    }
    if (method != "ussd.initiate" && method != "ussd.respond") return reply(call(method, p));
    UssdReply done = [reply = std::move(reply)](std::expected<Ussd, std::string> r) {
        if (!r) return reply(std::unexpected(r.error()));
        reply(r->to_json());
    };
    if (method == "ussd.initiate") modem_->ussd_initiate(p.str("code"), std::move(done));
    else modem_->ussd_respond(p.str("text"), std::move(done));
}

std::expected<json::Value, std::string> Service::handle(const std::string& method, const json::Value& p, std::uint64_t client) {
    auto out = std::make_shared<std::expected<json::Value, std::string>>(std::unexpected("no answer yet"));
    handle(method, p, [out](std::expected<json::Value, std::string> r) { *out = std::move(r); }, client);
    return *out;
}

std::expected<json::Value, std::string> Service::call(const std::string& method, const json::Value& p) {
    auto ok = [](json::Value v = json::Object{}) -> std::expected<json::Value, std::string> { return v; };
    auto err = [](std::string e) -> std::expected<json::Value, std::string> { return std::unexpected(std::move(e)); };
    if (method == "status") {
        Status s = modem_->status();
        follow_emergency(s);
        check(s);
        return ok(s.to_json());
    }
    // region.set: the region the Shell's language and formats follow, the
    // last clue to the emergency numbers, and the country of the Shell's
    // last fix with its age in seconds, the clue before it (emergency.hpp);
    // told at each connection and change. Numbers that change go out in a
    // status event.
    if (method == "region.set") {
        std::string region = p.str("region"), located = p.str("located");
        if (!valid_region(region)) return err("region: two capital letters (ISO 3166), or \"\"");
        if (!valid_located(located)) return err("located: two capital letters (ISO 3166), CN-HK, CN-MO, CN-TW, or \"\"");
        auto age = located.empty() ? std::optional<long long>(0) : integer(p.num("located_age", -1), 0, max_exact);
        if (!age) return err("located_age: the fix's age in seconds, 0 or more");
        long long at = located.empty() ? 0 : clock_() - *age;
        region_told_ = true;
        if (region == region_ && located == located_ && at == located_at_) return ok();
        region_ = region, located_ = located, located_at_ = at;
        save_place();
        refollow();
        return ok();
    }
    if (method == "radio.set" || method == "data.set") {
        bool on = p.flag("on");
        Result r = method == "radio.set" ? modem_->set_radio(on) : modem_->set_data(on);
        if (!r) return err(r.error());
        (method == "radio.set" ? radio_on_ : data_on_) = on;
        save_radio();
        return ok();
    }
    // roaming.set: on, the data roaming switch; national (kept when not
    // given), the national roaming switch.
    if (method == "roaming.set") {
        bool on = p.flag("on"), national = p.flag("national", national_on_);
        if (Result r = modem_->set_data_roaming(on, national); !r) return err(r.error());
        roaming_on_ = on, national_on_ = national;
        save_radio();
        return ok();
    }
    // screen.set: the Shell's screen went on or off (and again at each
    // connection, as telephonyd may have restarted).
    if (method == "screen.set") {
        const json::Value* on = p.find("on");
        if (!on || !std::holds_alternative<bool>(*on)) return err("on: true or false");
        screen_on_ = std::get<bool>(*on);
        follow_quiet();
        return ok();
    }
    if (method == "apn.list" || method == "apn.set" || method == "apn.mms") return apn_call(method, p);
    if (method == "mms.disconnect") {
        modem_->mms_release();
        return ok();
    }
    // uicc.state: whether the card is in (card), and the channels open (all
    // clients'), refused by a backend without the SIM's channels.
    if (method == "uicc.state") {
        if (!modem_->uicc()) return err(kUiccUnavailable);
        Status s = modem_->status();
        return ok(json::Object{{"card", s.sim != "absent" && s.sim != "error"}, {"channels", static_cast<long long>(uicc_.size())}});
    }
    if (method == "calls") {
        json::Array a;
        for (const auto& c : modem_->calls()) a.push_back(c.to_json());
        return ok(std::move(a));
    }
    if (method == "dial") {
        auto id = modem_->dial(p.str("number"));
        if (!id) {
            // Not a number: the user's typing stays out of the journal.
            if (dialable(p.str("number"), emergency_.numbers)) std::println(stderr, "phone-telephonyd: dial refused: {}", id.error());
            return err(id.error());
        }
        return ok(json::Object{{"call_id", *id}});
    }
    if (method == "answer" || method == "hangup" || method == "hold" || method == "mute") {
        std::string id = p.str("call_id");
        // A ringing call from a number on the block list: declined, logged as blocked.
        if (method == "hangup" && p.flag("blocked")) {
            blocked_.push_back(id);
            if (blocked_.size() > 16) blocked_.erase(blocked_.begin());
        }
        Result r = method == "answer" ? modem_->answer(id)
                 : method == "hangup" ? modem_->hangup(id)
                 : method == "hold"   ? modem_->hold(id, p.flag("on"))
                                      : modem_->mute(id, p.flag("on"));
        if (!r) {
            if (method == "answer") std::println(stderr, "phone-telephonyd: answering call {} refused: {}", id, r.error());
            return err(r.error());
        }
        return ok();
    }
    if (method == "dtmf") {
        if (Result r = modem_->send_dtmf(p.str("call_id"), p.str("tones")); !r) return err(r.error());
        return ok();
    }
    if (method == "log") {
        json::Array a;
        for (const auto& e : log_) a.push_back(e.to_json());
        return ok(std::move(a));
    }
    if (method == "log.import") return import_log(p.find("entries"));
    if (method == "log.delete") {
        if (!reopen_log()) return err(kLogLocked);
        return ok(delete_log(p.find("ids")));
    }
    if (method == "sms.send") {
        std::string ref = p.str("id");
        if (!ref.empty()) {
            if (auto seen = std::ranges::find(sent_ids_, ref); seen != sent_ids_.end()) {
                if (!p.flag("again")) return ok(json::Object{{"id", ref}});
                sent_ids_.erase(seen);
            }
            // Before sending: the simulated modem reports a failure at once.
            sent_ids_.push_back(ref);
            if (sent_ids_.size() > max_sent_ids) sent_ids_.erase(sent_ids_.begin());
        }
        auto id = modem_->send_sms(p.str("to"), p.str("text"), ref);
        if (!id) {
            std::erase(sent_ids_, ref);
            return err(id.error());
        }
        return ok(json::Object{{"id", *id}});
    }
    if (method == "sms.pending") {
        json::Array a;
        for (const auto& e : pending_) a.push_back(e);
        return ok(std::move(a));
    }
    if (method == "sms.ack") {
        const json::Value* keys = p.find("keys");
        return ok(ack(keys ? *keys : json::Value{}));
    }
    if (method == "sms.legacy") return ok(legacy_);
    if (method == "sms.legacy_drop") {
        legacy_.clear();
        save();
        return ok();
    }
    if (method == "sim.unlock") {
        Result r = modem_->unlock(p.str("pin"), p.str("puk"));
        if (!r) return err(r.error());
        return ok();
    }
    if (method == "sim.pin_lock" || method == "sim.change_pin") {
        Result r = method == "sim.pin_lock" ? modem_->set_pin_lock(p.str("pin"), p.flag("on")) : modem_->change_pin(p.str("pin"), p.str("new_pin"));
        if (!r) return err(r.error());
        return ok();
    }
    if (method == "ussd.cancel") {
        Result r = modem_->ussd_cancel();
        if (!r) return err(r.error());
        return ok();
    }
    // Test hooks: only the simulated baseband can be told to ring.
    if (method == "sim.ring" || method == "sim.sms" || method == "sim.cb" || method == "sim.lock" || method == "sim.ussd" || method == "sim.network" ||
        method == "sim.hangup" || method == "sim.slow" || method == "sim.roam" || method == "sim.ims" || method == "sim.tray" ||
        method == "sim.coverage" || method == "sim.uicc") {
        if (!sim_) return err("not available with this modem backend");
        // sim.uicc: the card's ARA-M rules (rules: [{aid, app, apdu, nfc}],
        // aid and app in hex, "" for every applet or app, apdu always, never
        // or filters in hex, nfc always, never or none), written into the
        // card's file as its issuer writes them (SimCard::issue_rules), where
        // nfcd's side of the card reads them too; its ARA-M there or not on
        // the channels (aram); its PKCS#15 application with access rule
        // files there or not (arf, none at first), their rules (arf_rules,
        // as rules), its AID (arf_aid, hex) and the file ID of the DF under
        // the MF it is instead (arf_df, hex, "" none); its EF_DIR there or not
        // (ef_dir); its EF_ECC's numbers (ecc, false for none: SimCard::ecc);
        // these this process's alone (SimCard::set_arf); the balance of
        // the purse it comes with (cents; the purse installed if gone); the
        // answer: that balance (-1 without the purse) and the channels open.
        if (method == "sim.uicc") return sim_uicc(p);
        // sim.tray {in}: the SIM tray put in or pulled out; sim.coverage {on}: in
        // or out of every network's reach.
        if (method == "sim.tray" || method == "sim.coverage") {
            const json::Value* on = p.find(method == "sim.tray" ? "in" : "on");
            if (!on || !std::holds_alternative<bool>(*on)) return err(method == "sim.tray" ? "in: true or false" : "on: true or false");
            if (method == "sim.tray") sim_->set_card(std::get<bool>(*on));
            else sim_->set_coverage(std::get<bool>(*on));
            return ok();
        }
        if (method == "sim.hangup") {
            if (Result r = sim_->remote_hangup(p.str("number")); !r) return err(r.error());
            return ok();
        }
        if (method == "sim.slow") {
            auto dial = integer(p.num("dial_ms"), 0, max_sim_latency_ms);
            auto answer = p.find("answer_ms") ? integer(p.num("answer_ms"), 0, max_sim_latency_ms) : SimModem::answer_after.count();
            auto sms = p.find("sms_ms") ? integer(p.num("sms_ms"), 0, max_sim_latency_ms) : 0LL;
            auto setup = p.find("setup_ms") ? integer(p.num("setup_ms"), 0, max_sim_latency_ms) : SimModem::setup_after.count();
            auto hangup = p.find("hangup_ms") ? integer(p.num("hangup_ms"), 0, max_sim_latency_ms) : 0LL;
            if (!dial || !answer || !sms || !setup || !hangup)
                return err("dial_ms, answer_ms, sms_ms, setup_ms and hangup_ms: 0 to " + std::to_string(max_sim_latency_ms));
            sim_->set_latency(std::chrono::milliseconds(*dial), std::chrono::milliseconds(*answer), std::chrono::milliseconds(*sms),
                              std::chrono::milliseconds(*setup), std::chrono::milliseconds(*hangup));
            return ok();
        }
        if (method == "sim.cb") {
            auto channel = integer(p.num("channel"), 0, 0xffff), serial = integer(p.num("serial"), 0, 0xffff);
            if (!channel || !serial) return err("channel and serial are 16-bit");
            Result r = sim_->deliver_cb(static_cast<int>(*channel), static_cast<int>(*serial), p.str("text"), p.str("wac"));
            if (!r) return err(r.error());
            return ok();
        }
        if (method == "sim.network") {
            SimModem::Place place{.sim_mcc = p.str("sim_mcc"), .net_mcc = p.str("net_mcc")};
            if (p.find("nitz_offset")) {
                auto offset = integer(p.num("nitz_offset"), -kMaxZoneMinutes, kMaxZoneMinutes), dst = integer(p.num("nitz_dst"), -kMaxZoneMinutes, kMaxZoneMinutes);
                if (!offset || !dst) return err("nitz_offset and nitz_dst: minutes within a day");
                place.nitz = Nitz{.offset = static_cast<int>(*offset), .dst = static_cast<int>(*dst)};
            }
            for (auto [key, field] : {std::pair{"sim_mnc", &place.sim_mnc}, std::pair{"spn", &place.spn}, std::pair{"gid1", &place.gid1}})
                if (p.find(key)) *field = p.str(key);
            Result r = sim_->set_network(std::move(place));
            if (!r) return err(r.error());
            return ok();
        }
        if (method == "sim.roam") {
            Result r = sim_->roam(p.str("net_mcc"), p.str("net_mnc"), p.str("operator"));
            if (!r) return err(r.error());
            return ok();
        }
        if (method == "sim.ims") {
            if (Result r = sim_->set_ims(p.str("state")); !r) return err(r.error());
            return ok();
        }
        if (method == "sim.lock") {
            if (!valid_pin(p.str("pin"))) return err("a PIN is 4-8 digits");
            sim_->lock(p.str("pin"));
            return ok();
        }
        if (method == "sim.ussd") {
            Result r = sim_->network_ussd(p.str("text"), p.flag("request"));
            if (!r) return err(r.error());
            return ok();
        }
        if (method == "sim.sms") {
            auto cls = p.find("class") ? integer(p.num("class"), -1, 3) : -1;
            if (!cls) return err("class: 0-3, or -1 for none");
            unannounced_ = p.flag("held");
            Result r = sim_->deliver_sms(p.str("from"), p.str("text"), p.str("data"), static_cast<int>(*cls));
            unannounced_ = false;
            if (!r) return err(r.error());
            return ok();
        }
        auto id = sim_->ring(p.str("number"));
        if (!id) return err(id.error());
        return ok(json::Object{{"call_id", *id}});
    }
    return err("unknown method '" + method + "'");
}

void Service::load() {
    if (dir_.empty()) return;
    std::string place = (fs::path(dir_) / "place.json").string();
    auto where = statefile::read(place);
    place_locked_ = where.found == statefile::Found::kLocked;
    statefile::say(place, where,
                   place_locked_ ? "the emergency numbers from what the modem and the Shell say from now on, and nothing written there until it opens"
                                 : "the emergency numbers from what the modem and the Shell say from now on");
    if (where.found == statefile::Found::kWhole || where.found == statefile::Found::kCopy) {
        take_place(where.value, true, true);
        saved_seen_ = last_seen_;
    }
    std::string path = (fs::path(dir_) / "telephony.json").string();
    auto r = statefile::read(path);
    log_locked_ = r.found == statefile::Found::kLocked;
    statefile::say(path, r,
                   log_locked_ ? "the call log and the messages pending kept in memory, and nothing written there until it opens"
                               : "starting with no call log and nothing pending");
    if (r.found == statefile::Found::kWhole || r.found == statefile::Found::kCopy) take(r.value);
}

void Service::take(const json::Value& v) {
    const size_t own = log_.size();
    // An entry whose times no integer holds is damaged and left out; past
    // what the service keeps, the oldest go.
    if (auto* log = v.find("log"); log && log->is_array())
        for (const auto& e : std::get<json::Array>(*log)) {
            if (log_.size() == max_log) break;
            auto at = integer(e.num("at"), 0, max_exact), duration = integer(e.num("duration"), 0, max_exact);
            if (!at || !duration) continue;
            LogEntry x{e.str("number"), e.str("dir"), e.str("result"), *at, *duration, e.str("id"), e.flag("imported")};
            if (std::ranges::any_of(log_ | std::views::take(own), [&](const LogEntry& o) { return o.number == x.number && o.dir == x.dir && o.at == x.at; }))
                continue;
            log_.push_back(std::move(x));
            const std::string& id = log_.back().id;
            long long n = 0;
            if (id.size() > 1 && id[0] == 'i')
                if (auto [end, ec] = std::from_chars(id.data() + 1, id.data() + id.size(), n); ec == std::errc{} && end == id.data() + id.size() && n >= 0 && n < max_exact)
                    next_import_ = std::max(next_import_, n + 1);
        }
    if (auto* sms = v.find("sms"); sms && sms->is_array()) legacy_ = std::get<json::Array>(*sms);
    std::vector<json::Object> theirs;
    if (auto* pending = v.find("pending"); pending && pending->is_array())
        for (const auto& e : std::get<json::Array>(*pending)) {
            if (!e.is_object() || !e.find("key") || !e.find("key")->is_string()) continue;
            const std::string& key = std::get<std::string>(*e.find("key"));
            if (std::ranges::contains(acked_locked_, key)) {
                ack_modem(modem_, e);
                continue;
            }
            if (std::ranges::none_of(pending_, [&](const json::Object& o) { return std::get<std::string>(o.at("key")) == key; }))
                theirs.push_back(std::get<json::Object>(e));
        }
    pending_.insert(pending_.begin(), theirs.begin(), theirs.end());
    if (pending_.size() > max_pending) pending_.erase(pending_.begin(), pending_.end() - max_pending);
}

bool Service::reopen_log() {
    if (!log_locked_) return true;
    auto r = reopened((fs::path(dir_) / "telephony.json").string(), "keeping what came since the start");
    if (!r) return false;
    log_locked_ = false;
    if (r->found == statefile::Found::kWhole || r->found == statefile::Found::kCopy) take(r->value);
    acked_locked_.clear();
    return true;
}

// The switches the Shell sets at each connection (syncRadio) are what is
// written once radio.json opens.
bool Service::reopen_radio() {
    if (!radio_locked_) return true;
    if (!reopened((fs::path(dir_) / "radio.json").string(), "written as the switches are now")) return false;
    radio_locked_ = false;
    return true;
}

bool Service::reopen_place() {
    if (!place_locked_) return true;
    auto r = reopened((fs::path(dir_) / "place.json").string(), "written as this run has it");
    if (!r) return false;
    place_locked_ = false;
    if (r->found == statefile::Found::kWhole || r->found == statefile::Found::kCopy) take_place(r->value, last_mcc_.empty(), !region_told_);
    return true;
}

// place.json's last network seen (network) and what the Shell told
// (shell); a value damaged is left out, and a time with it.
void Service::take_place(const json::Value& v, bool network, bool shell) {
    if (std::string m = v.str("last_mcc"); network && valid_mcc(m)) {
        last_mcc_ = m;
        last_seen_ = integer(v.num("last_seen"), 0, max_exact).value_or(0);
    }
    if (!shell) return;
    if (std::string g = v.str("region"); valid_region(g)) region_ = g;
    auto at = integer(v.num("located_at"), 0, max_exact);
    if (std::string l = v.str("located"); !l.empty() && valid_located(l) && at) located_ = l, located_at_ = *at;
}

// A received message is only on disk here until phone-smsd acknowledges it.
void Service::save() {
    if (dir_.empty() || !reopen_log()) return;
    json::Array log, pending(pending_.begin(), pending_.end());
    for (const auto& e : log_) log.push_back(e.to_json());
    json::Object state{{"log", std::move(log)}, {"pending", std::move(pending)}};
    if (!legacy_.empty()) state["sms"] = legacy_;
    statefile::write((fs::path(dir_) / "telephony.json").string(), json::dump(state));
}

// Neither radio.json nor its copy whole, or the file locked: the radio
// stays off until the Shell sets it (syncRadio), as the switch kept may
// have been airplane mode; an emergency number still powers it up.
void Service::restore_radio() {
    if (!dir_.empty()) {
        std::string path = (fs::path(dir_) / "radio.json").string();
        auto r = statefile::read(path);
        radio_locked_ = r.found == statefile::Found::kLocked;
        statefile::say(path, r, radio_locked_ ? "the radio off until the Shell sets it, and nothing written there until it opens" : "the radio off until the Shell sets it");
        if (r.found == statefile::Found::kWhole || r.found == statefile::Found::kCopy) {
            radio_on_ = r.value.flag("radio", true);
            data_on_ = r.value.flag("data", true);
            roaming_on_ = r.value.flag("roaming", false);
            national_on_ = r.value.flag("national", true);
        } else if (r.found == statefile::Found::kDamaged || radio_locked_) {
            radio_on_ = false;
        }
    }
    if (!modem_) return;
    (void)modem_->set_data_roaming(roaming_on_, national_on_);
    (void)modem_->set_data(data_on_);
    (void)modem_->set_radio(radio_on_);
}

void Service::save_radio() {
    if (dir_.empty() || !reopen_radio()) return;
    statefile::write((fs::path(dir_) / "radio.json").string(),
                     json::dump(json::Object{{"radio", radio_on_}, {"data", data_on_}, {"roaming", roaming_on_}, {"national", national_on_}}));
}

void Service::save_place() {
    if (dir_.empty() || !reopen_place()) return;
    saved_seen_ = last_seen_;
    statefile::write((fs::path(dir_) / "place.json").string(), json::dump(json::Object{{"last_mcc", last_mcc_},
                                                                                       {"last_seen", last_seen_},
                                                                                       {"region", region_},
                                                                                       {"located", located_},
                                                                                       {"located_at", located_at_}}));
}

}  // namespace tel
