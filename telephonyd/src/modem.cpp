#include "modem.hpp"

#include <algorithm>
#include <cctype>
#include <chrono>
#include <format>
#include <fstream>
#include <sstream>
#include <utility>

#include "ims.hpp"

namespace tel {

using namespace std::chrono_literals;

long long unix_now() {
    return std::chrono::duration_cast<std::chrono::seconds>(std::chrono::system_clock::now().time_since_epoch()).count();
}

bool valid_number(std::string_view n) {
    if (n.size() < 3 || n.size() > 20) return false;
    for (size_t i = 0; i < n.size(); ++i) {
        char c = n[i];
        bool ok = (c >= '0' && c <= '9') || c == '*' || c == '#' || (c == '+' && i == 0);
        if (!ok) return false;
    }
    return true;
}

std::expected<std::string, std::string> second_call(const std::vector<Call>& calls) {
    std::string active;
    int connected = 0;
    for (const auto& c : calls) {
        if (c.state == "dialing" || c.state == "alerting") return std::unexpected("another call is being set up");
        if (c.state == "incoming") return std::unexpected("a call is ringing");
        if (c.state == "active" && c.emergency) return std::unexpected("an emergency call is in progress");
        if (c.state == "active") active = c.id;
        if (c.state == "active" || c.state == "held") ++connected;
    }
    if (connected >= 2) return std::unexpected("two calls already");
    return active;
}

std::expected<std::vector<std::string>, std::string> make_room(const std::vector<Call>& calls) {
    std::string keep;
    for (const auto& c : calls)
        if (c.state == "held" && keep.empty()) keep = c.id;
    for (const auto& c : calls)
        if (c.state == "active") keep = c.id;
    std::vector<std::string> room;
    for (const auto& c : calls) {
        if (c.emergency) return std::unexpected("an emergency call is in progress");
        if (c.id != keep) room.push_back(c.id);
    }
    return room;
}

namespace {

// A phone book number: digits, * and #, + first, as many as an ADN record
// with its extension records holds.
bool valid_sim_number(std::string_view n) {
    if (n.empty() || n.size() > 40) return false;
    for (size_t i = 0; i < n.size(); ++i) {
        char c = n[i];
        if (!((c >= '0' && c <= '9') || c == '*' || c == '#' || (c == '+' && i == 0))) return false;
    }
    return true;
}

}  // namespace

bool two_digits(std::string_view n) {
    return n.size() == 2 && std::ranges::all_of(n, [](char c) { return c >= '0' && c <= '9'; });
}

std::vector<std::string> ecc_numbers(const std::vector<std::string>& codes) {
    std::vector<std::string> out;
    for (const auto& n : codes)
        if (n.size() >= 2 && n.size() <= 6 && std::ranges::all_of(n, [](char c) { return c >= '0' && c <= '9'; }) &&
            std::ranges::find(out, n) == out.end())
            out.push_back(n);
    return out;
}

bool valid_dtmf(std::string_view tones) {
    if (tones.empty() || tones.size() > 32) return false;
    for (char c : tones)
        if (!((c >= '0' && c <= '9') || c == '*' || c == '#' || (c >= 'A' && c <= 'D'))) return false;
    return true;
}

bool emergency_number(std::string_view n, const std::vector<std::string>& listed) {
    return n == "112" || n == "911" || std::ranges::find(listed, n) != listed.end();
}

bool dialable(std::string_view n, const std::vector<std::string>& emergency) {
    return valid_number(n) || (two_digits(n) && emergency_number(n, emergency));
}

bool valid_ussd(std::string_view c) {
    if (c.size() < 3 || c.size() > 32 || (c[0] != '*' && c[0] != '#') || c.back() != '#') return false;
    return std::ranges::all_of(c, [](char x) { return (x >= '0' && x <= '9') || x == '*' || x == '#'; });
}

void Call::add_dtmf(std::string_view tones) {
    dtmf += tones;
    if (dtmf.size() > kMaxDtmf) dtmf.erase(0, dtmf.size() - kMaxDtmf);
}

json::Value Call::to_json() const {
    json::Object o{{"id", id}, {"number", number}, {"dir", dir}, {"state", state}, {"reason", reason},
                   {"started", started}, {"connected", connected}, {"ended", ended}, {"muted", muted}, {"emergency", emergency}};
    if (!dtmf.empty()) o["dtmf"] = dtmf;
    if (!error.empty()) o["error"] = error;
    if (!ims.empty()) o["ims"] = ims;
    if (!cause.empty()) o["cause"] = cause;
    if (!waiting.empty()) o["waiting"] = waiting;
    return o;
}

json::Value Sms::to_json() const {
    json::Object o{{"id", id}, {"peer", peer}, {"dir", dir}, {"text", text}, {"at", at}, {"read", read}};
    if (!state.empty()) o["state"] = state;
    if (!data.empty()) o["data"] = data;
    if (sms_class >= 0) o["class"] = sms_class;
    return o;
}

json::Value Cb::to_json() const {
    json::Object o{{"id", id}, {"channel", channel}, {"serial", serial}, {"text", text}, {"at", at}};
    if (!wac.empty()) o["wac"] = wac;
    return o;
}

bool valid_hex(std::string_view hex, size_t max_bytes) {
    return hex.size() % 2 == 0 && hex.size() / 2 <= max_bytes && std::ranges::all_of(hex, [](char c) {
        return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F');
    });
}

std::string to_hex(std::string_view bytes) {
    static constexpr char digits[] = "0123456789abcdef";
    std::string out;
    out.reserve(bytes.size() * 2);
    for (unsigned char c : bytes) {
        out += digits[c >> 4];
        out += digits[c & 0xf];
    }
    return out;
}

std::optional<std::string> from_hex(std::string_view hex, size_t max_bytes) {
    if (!valid_hex(hex, max_bytes)) return std::nullopt;
    std::string out;
    for (size_t i = 0; i < hex.size(); i += 2) {
        auto nibble = [](char c) { return c <= '9' ? c - '0' : (c | 0x20) - 'a' + 10; };
        out += static_cast<char>(nibble(hex[i]) << 4 | nibble(hex[i + 1]));
    }
    return out;
}

bool valid_pin(std::string_view pin) {
    return pin.size() >= 4 && pin.size() <= 8 && std::ranges::all_of(pin, [](char c) { return c >= '0' && c <= '9'; });
}

bool valid_mcc(std::string_view mcc) {
    return mcc.empty() || (mcc.size() == 3 && std::ranges::all_of(mcc, [](char c) { return c >= '0' && c <= '9'; }));
}

bool valid_mnc(std::string_view mnc) {
    return mnc.empty() || ((mnc.size() == 2 || mnc.size() == 3) && std::ranges::all_of(mnc, [](char c) { return c >= '0' && c <= '9'; }));
}

bool same_country(std::string_view a, std::string_view b) {
    if (a.empty() || b.empty()) return false;
    if (a == b) return true;
    struct Range {
        std::string_view lo, hi;
    };
    for (auto [lo, hi] : {Range{"310", "316"}, Range{"404", "406"}, Range{"440", "441"}, Range{"234", "235"}})
        if (a >= lo && a <= hi && b >= lo && b <= hi) return true;
    return false;
}

std::string roaming_kind(bool roaming, std::string_view sim_mcc, std::string_view net_mcc) {
    if (!roaming) return "";
    return same_country(sim_mcc, net_mcc) ? "national" : "international";
}

bool roaming_allowed(std::string_view kind, bool data_roaming, bool national_roaming) {
    if (kind == "national") return national_roaming;
    return kind.empty() || data_roaming;
}

bool valid_iface(std::string_view name) {
    return !name.empty() && name.size() <= 15 && name[0] != '.' && std::ranges::all_of(name, [](unsigned char c) {
        return std::isalnum(c) || c == '_' || c == '.' || c == '-';
    });
}

namespace {

void link_problems(std::vector<std::string>& out, const char* what, const DataLink& l, const std::vector<std::string>& ifaces) {
    if (!valid_iface(l.iface)) out.push_back(std::format("{}: interface '{}' is not a network interface name", what, l.iface));
    else if (std::ranges::find(ifaces, l.iface) == ifaces.end()) out.push_back(std::format("{}: interface {} is not in data_ifaces", what, l.iface));
    for (const auto* ip : {&l.ipv4, &l.ipv6}) {
        if (!*ip) continue;
        const IpConfig& c = **ip;
        if (c.method != "static" && c.method != "dhcp" && c.method != "ppp") out.push_back(std::format("{}: method '{}'", what, c.method));
        int max = ip == &l.ipv4 ? 32 : 128;
        if (c.method == "static" && (c.address.empty() || c.prefix < 1 || c.prefix > max))
            out.push_back(std::format("{}: static without an address and a prefix of 1-{}", what, max));
    }
}

}  // namespace

std::vector<std::string> contract_problems(const Status& s) {
    std::vector<std::string> out;
    if (s.backend.empty()) out.push_back("backend: not named");
    static constexpr std::string_view sims[] = {"ready", "pin", "puk", "locked", "absent", "error"};
    if (std::ranges::find(sims, s.sim) == std::end(sims)) out.push_back(std::format("sim: '{}'", s.sim));
    if (s.sim_tries != 0 && s.sim != "pin" && s.sim != "puk") out.push_back("sim_tries: while the SIM asks for no PIN or PUK");
    if (s.signal < 0 || s.signal > 4) out.push_back(std::format("signal: {} bars", s.signal));
    if (!s.registered && s.signal != 0) out.push_back("signal: while not registered");
    if (s.roaming != "" && s.roaming != "national" && s.roaming != "international") out.push_back(std::format("roaming: '{}'", s.roaming));
    if (!s.roaming.empty() && !s.registered) out.push_back("roaming: while not registered");
    static constexpr std::string_view states[] = {"connected", "idle", "roaming", "off"};
    if (std::ranges::find(states, s.data_state) == std::end(states)) out.push_back(std::format("data_state: '{}'", s.data_state));
    if (s.data_state != "off" && (!s.radio || !s.data)) out.push_back(std::format("data_state: {} with the radio {} and data {}", s.data_state, s.radio ? "on" : "off", s.data ? "on" : "off"));
    if (s.data_state == "roaming" && roaming_allowed(s.roaming, s.data_roaming, s.national_roaming))
        out.push_back("data_state: roaming where the roaming switches allow the link");
    if ((s.data_state == "connected") != s.data_link.has_value()) out.push_back(std::format("data_ip: {} while data_state is {}", s.data_link ? "given" : "none", s.data_state));
    for (const auto& i : s.data_ifaces)
        if (!valid_iface(i)) out.push_back(std::format("data_ifaces: '{}' is not a network interface name", i));
    if (s.data_link) link_problems(out, "data_ip", *s.data_link, s.data_ifaces);
    if (s.mms_link) link_problems(out, "mms_link", *s.mms_link, s.data_ifaces);
    if (!valid_ims(s.ims)) out.push_back(std::format("ims: '{}'", s.ims));
    else if (s.ims != "unknown" && !(s.registered && (s.rat == "4G" || s.rat == "5G")))
        out.push_back(std::format("ims: {} while not registered on 4G or 5G", s.ims));
    if (!valid_mcc(s.cell_mcc)) out.push_back(std::format("cell_mcc: '{}'", s.cell_mcc));
    else if (!s.cell_mcc.empty() && s.registered) out.push_back("cell_mcc: while registered");
    return out;
}

json::Value IpConfig::to_json() const {
    json::Array d;
    for (const auto& x : dns) d.push_back(x);
    json::Object o{{"method", method}, {"dns", std::move(d)}};
    if (!address.empty()) {
        o["address"] = address;
        o["prefix"] = prefix;
    }
    if (!gateway.empty()) o["gateway"] = gateway;
    return o;
}

json::Value DataLink::to_json() const {
    json::Object o{{"iface", iface}, {"mtu", mtu}};
    if (ipv4) o["ipv4"] = ipv4->to_json();
    if (ipv6) o["ipv6"] = ipv6->to_json();
    return o;
}

DataLink sim_link(std::string_view ip_type) {
    DataLink l{.iface = kSimDataIface, .mtu = 1400};
    if (ip_type != "ipv6")
        l.ipv4 = IpConfig{.method = "static", .address = "100.80.12.34", .gateway = "100.80.12.33", .prefix = 30, .dns = {"100.80.0.53", "100.80.0.54"}};
    if (ip_type != "ipv4")
        l.ipv6 = IpConfig{.method = "static", .address = "2001:db8:4600:12::34", .gateway = "fe80::1", .prefix = 64, .dns = {"2001:db8:4600::53"}};
    return l;
}

json::Value Nitz::to_json() const {
    return json::Object{{"offset", offset}, {"dst", dst}, {"time", time}, {"received", received}};
}

json::Value Status::to_json() const {
    json::Object o{{"registered", registered}, {"operator", op}, {"rat", rat}, {"own", own},
                   {"backend", backend}, {"signal", signal}, {"sim", sim}, {"sim_tries", sim_tries}, {"pin_lock", pin_lock},
                   {"imei", imei}, {"sim_mcc", sim_mcc}, {"net_mcc", net_mcc}, {"sim_mnc", sim_mnc}, {"net_mnc", net_mnc},
                   {"spn", spn}, {"gid1", gid1}, {"roaming", roaming}, {"ims", ims}};
    if (nitz) o["nitz"] = nitz->to_json();
    json::Array ifaces;
    for (const auto& i : data_ifaces) ifaces.push_back(i);
    o["radio"] = radio;
    o["data"] = data;
    o["data_roaming"] = data_roaming;
    o["national_roaming"] = national_roaming;
    o["data_state"] = data_state;
    o["data_ifaces"] = std::move(ifaces);
    o["data_apn"] = data_apn;
    if (data_link) o["data_ip"] = data_link->to_json();
    if (mms_link) o["mms_link"] = mms_link->to_json();
    auto numbers = [&](const char* key, const std::vector<std::string>& list) {
        if (list.empty()) return;
        json::Array a;
        for (const auto& n : list) a.push_back(n);
        o[key] = std::move(a);
    };
    numbers("sim_emergency_numbers", sim_emergency);
    numbers("network_emergency_numbers", net_emergency);
    if (!cell_mcc.empty()) o["cell_mcc"] = cell_mcc;
    if (!last_mcc.empty()) o["last_mcc"] = last_mcc;
    if (!located.empty()) o["located"] = located;
    if (!emergency.numbers.empty()) {
        numbers("emergency_numbers", emergency.numbers);
        o["emergency_country"] = emergency.country;
        o["emergency_from"] = emergency.from;
    }
    return o;
}

json::Value Ussd::to_json() const {
    return json::Object{{"state", state}, {"text", text}};
}

std::expected<SimNetwork, std::string> SimNetwork::parse(std::string_view text) {
    auto v = json::parse(text);
    if (!v) return std::unexpected(v.error());
    if (!v->is_object()) return std::unexpected("not a JSON object");
    SimNetwork n;
    const std::map<std::string_view, std::string*> strings{
        {"operator", &n.op},
        {"sms_echo", &n.sms_echo},
        {"ussd_menu_code", &n.ussd_menu_code},
        {"ussd_menu", &n.ussd_menu},
        {"ussd_menu_retry", &n.ussd_menu_retry},
        {"ussd_unknown", &n.ussd_unknown},
        {"ussd_received", &n.ussd_received},
        {"sim_mcc", &n.sim_mcc},
        {"net_mcc", &n.net_mcc},
        {"sim_mnc", &n.sim_mnc},
        {"net_mnc", &n.net_mnc},
        {"spn", &n.spn},
        {"gid1", &n.gid1},
    };
    const std::map<std::string_view, int Nitz::*> zone{{"nitz_offset", &Nitz::offset}, {"nitz_dst", &Nitz::dst}};
    const std::map<std::string_view, Texts*> tables{
        {"sms_replies", &n.sms_replies},
        {"ussd_answers", &n.ussd_answers},
        {"ussd_menu_answers", &n.ussd_menu_answers},
    };
    for (const auto& [key, val] : std::get<json::Object>(*v)) {
        if (auto s = strings.find(key); s != strings.end()) {
            if (!val.is_string()) return std::unexpected(std::format("{}: not a string", key));
            *s->second = std::get<std::string>(val);
        } else if (auto t = tables.find(key); t != tables.end()) {
            if (!val.is_object()) return std::unexpected(std::format("{}: not an object", key));
            Texts texts;
            for (const auto& [k, s] : std::get<json::Object>(val)) {
                if (!s.is_string()) return std::unexpected(std::format("{}.{}: not a string", key, k));
                texts.emplace(k, std::get<std::string>(s));
            }
            *t->second = std::move(texts);
        } else if (key == "emergency_numbers" || key == "network_emergency_numbers") {
            if (!val.is_array()) return std::unexpected(std::format("{}: not an array", key));
            auto& list = key == "emergency_numbers" ? n.emergency : n.network_emergency;
            for (const auto& e : std::get<json::Array>(val)) {
                if (!e.is_string() || !(valid_number(std::get<std::string>(e)) || two_digits(std::get<std::string>(e))))
                    return std::unexpected(std::format("{}: numbers of 2 to 20 digits", key));
                list.push_back(std::get<std::string>(e));
            }
        } else if (key == "sim_contacts") {
            if (!val.is_array()) return std::unexpected("sim_contacts: not an array");
            n.contacts.clear();
            for (const auto& e : std::get<json::Array>(val)) {
                if (!e.is_object() || !e.find("name") || !e.find("number") || !e.find("name")->is_string() ||
                    !valid_sim_number(e.str("number")))
                    return std::unexpected("sim_contacts: objects with a name and a number");
                n.contacts.push_back(SimContact{static_cast<int>(n.contacts.size()) + 1, e.str("name"), e.str("number")});
            }
        } else if (auto z = zone.find(key); z != zone.end()) {
            if (!std::holds_alternative<double>(val)) return std::unexpected(std::format("{}: not a number", key));
            auto minutes = json::integer(std::get<double>(val), -kMaxZoneMinutes, kMaxZoneMinutes);
            if (!minutes) return std::unexpected(std::format("{}: minutes within a day", key));
            if (!n.nitz) n.nitz = Nitz{};
            (*n.nitz).*(z->second) = static_cast<int>(*minutes);
        } else {
            return std::unexpected(std::format("unknown member '{}'", key));
        }
    }
    if (!valid_mcc(n.sim_mcc) || !valid_mcc(n.net_mcc)) return std::unexpected("sim_mcc, net_mcc: three digits");
    if (!valid_mnc(n.sim_mnc) || !valid_mnc(n.net_mnc)) return std::unexpected("sim_mnc, net_mnc: two or three digits");
    if (!std::ranges::all_of(n.gid1, [](unsigned char c) { return std::isxdigit(c); })) return std::unexpected("gid1: hex");
    return n;
}

std::expected<SimNetwork, std::string> SimNetwork::load(const std::string& path) {
    std::ifstream in(path);
    if (!in) return std::unexpected(std::format("{}: cannot read it", path));
    std::stringstream ss;
    ss << in.rdbuf();
    auto n = parse(ss.str());
    if (!n) return std::unexpected(std::format("{}: {}", path, n.error()));
    return n;
}

// A test IMEI: TAC 86012345, serial 678901, Luhn check digit 4.
constexpr const char* kSimImei = "860123456789014";

Status SimModem::status() const {
    Status s;
    if (!card_) {
        s = Status{.backend = "sim", .sim = "absent", .imei = kSimImei};
    } else if (!pin_.empty()) {
        s = Status{.backend = "sim", .sim = puk_ ? "puk" : "pin", .sim_tries = tries_, .pin_lock = lock_on_, .imei = kSimImei};
    } else if (!radio_ || !coverage_) {
        s = Status{.own = "13800138000", .backend = "sim", .pin_lock = lock_on_, .imei = kSimImei, .sim_mcc = net_.sim_mcc,
                   .sim_mnc = net_.sim_mnc, .spn = net_.spn, .gid1 = net_.gid1};
    } else {
        s = Status{.registered = true, .op = net_.op, .rat = "4G", .own = "13800138000", .backend = "sim", .signal = 3,
                   .pin_lock = lock_on_, .imei = kSimImei, .sim_mcc = net_.sim_mcc,
                   .net_mcc = net_.net_mcc.empty() ? net_.sim_mcc : net_.net_mcc, .sim_mnc = net_.sim_mnc,
                   .net_mnc = net_.net_mnc.empty() ? net_.sim_mnc : net_.net_mnc, .spn = net_.spn, .gid1 = net_.gid1, .nitz = net_.nitz};
        if (s.nitz && s.nitz->time == 0) s.nitz->time = s.nitz->received = boot_;
        s.roaming = roaming_kind(roaming_, s.sim_mcc, s.net_mcc);
        if (roaming_) s.op = roaming_op_.empty() ? s.net_mcc + s.net_mnc : roaming_op_;
        s.ims = ims_;
    }
    s.radio = radio_;
    s.data = data_;
    s.data_roaming = data_roaming_;
    s.national_roaming = national_;
    s.data_state = !radio_ || !data_                                     ? "off"
                 : !s.registered                                         ? "idle"
                 : !roaming_allowed(s.roaming, data_roaming_, national_) ? "roaming"
                 : !apn_                                                 ? "idle"
                                                                         : "connected";
    s.data_ifaces = {kSimDataIface};
    if (apn_) s.data_apn = apn_->apn;
    if (s.data_state == "connected") s.data_link = sim_link(apn_->ip_type);
    s.sim_emergency = sim_emergency();
    if (s.registered) s.net_emergency = net_.network_emergency;
    // Not registered (no SIM, a locked one), the network is still within reach.
    else if (radio_ && coverage_) s.cell_mcc = net_.net_mcc.empty() ? net_.sim_mcc : net_.net_mcc;
    return s;
}

Result SimModem::set_data_roaming(bool on, bool national) {
    if (on == data_roaming_ && national == national_) return {};
    data_roaming_ = on;
    national_ = national;
    if (ev_.status) ev_.status(status());
    return {};
}

void SimModem::set_apn(const ApnPlan& plan) {
    if (apn_ && *apn_ == plan.internet) return;
    apn_ = plan.internet;
    if (ev_.status) ev_.status(status());
}

Result SimModem::roam(std::string_view net_mcc, std::string_view net_mnc, std::string_view name) {
    if (!valid_mcc(net_mcc) || !valid_mnc(net_mnc) || net_mcc.empty() != net_mnc.empty())
        return std::unexpected("a network is its mobile country code (three digits) and network code (two or three)");
    roaming_ = !net_mcc.empty();
    net_.net_mcc = net_mcc;
    net_.net_mnc = net_mnc;
    roaming_op_ = name;
    if (ev_.status) ev_.status(status());
    return {};
}

Result SimModem::set_ims(std::string_view state) {
    if (!valid_ims(state)) return std::unexpected("an IMS registration is registered, registering, not-registered, limited-registered or unknown");
    if (state == ims_) return {};
    ims_ = state;
    if (ev_.status) ev_.status(status());
    return {};
}

Result SimModem::set_radio(bool on) {
    if (on == radio_) return {};
    if (on) {
        radio_on();
        return {};
    }
    for (const auto& [_, c] : calls_)
        if (c.emergency) return std::unexpected("an emergency call is in progress");
    drop_calls(true);
    end_ussd();
    radio_ = false;
    if (ev_.status) ev_.status(status());
    return {};
}

void SimModem::radio_on() {
    radio_ = true;
    if (ev_.status) ev_.status(status());
    for (auto& [_, c] : calls_)
        if (!c.waiting.empty()) {
            c.waiting.clear();
            if (ev_.call) ev_.call(c);
        }
}

void SimModem::drop_calls(bool emergency_too) {
    std::vector<std::string> ids;
    for (const auto& [id, c] : calls_)
        if (emergency_too || !c.emergency) ids.push_back(id);
    for (const auto& id : ids)
        if (Call* c = find(id)) set_state(*c, "ended", c->dir == "in" && !c->connected ? "missed" : "dropped");
}

void SimModem::set_card(bool in) {
    if (in == card_) return;
    card_ = in;
    if (!in) {
        drop_calls(false);
        end_ussd();
        uicc_.reset();
        if (ev_.uicc) ev_.uicc();
    } else if (lock_on_ && pin_.empty()) {
        pin_ = code_;
        tries_ = 3;
        puk_ = false;
    }
    if (ev_.status) ev_.status(status());
}

void SimModem::uicc_open(std::string aid, UiccReply done) {
    if (!card_) return done(std::unexpected(kNoSim));
    done(uicc_.open(aid));
}

void SimModem::uicc_transmit(int number, std::string apdu, ApduReply done) {
    if (!card_) return done(std::unexpected(kUiccClosed));
    done(uicc_.transmit(number, apdu));
}

void SimModem::uicc_dir(RecordsReply done) {
    if (!card_) return done(std::unexpected(kNoSim));
    done(uicc_.dir());
}

void SimModem::set_ecc(std::optional<std::vector<std::string>> numbers) {
    uicc_.set_ecc(std::move(numbers));
    if (ev_.status) ev_.status(status());
}

std::vector<std::string> SimModem::sim_emergency() const {
    if (!card_) return {};
    if (!net_.emergency.empty()) return net_.emergency;
    auto ecc = uicc_.ecc();
    return ecc ? ecc_numbers(*ecc) : std::vector<std::string>{};
}

void SimModem::set_coverage(bool on) {
    if (on == coverage_) return;
    coverage_ = on;
    if (!on) {
        drop_calls(true);
        end_ussd();
    }
    if (ev_.status) ev_.status(status());
}

Result SimModem::set_data(bool on) {
    if (on == data_) return {};
    data_ = on;
    if (ev_.status) ev_.status(status());
    return {};
}

Result SimModem::set_network(Place p) {
    if (!valid_mcc(p.sim_mcc) || !valid_mcc(p.net_mcc)) return std::unexpected("a mobile country code is three digits");
    if (p.sim_mnc && !valid_mnc(*p.sim_mnc)) return std::unexpected("a mobile network code is two or three digits");
    if (p.gid1 && !std::ranges::all_of(*p.gid1, [](unsigned char c) { return std::isxdigit(c); })) return std::unexpected("gid1 is hex");
    net_.sim_mcc = p.sim_mcc;
    net_.net_mcc = p.net_mcc;
    if (p.sim_mnc) net_.sim_mnc = *p.sim_mnc;
    if (p.spn) net_.spn = *p.spn;
    if (p.gid1) net_.gid1 = *p.gid1;
    if (p.nitz) p.nitz->time = p.nitz->received = unix_now();
    net_.nitz = p.nitz;
    if (ev_.status) ev_.status(status());
    return {};
}

void SimModem::lock(std::string_view pin) {
    pin_ = code_ = pin;
    lock_on_ = true;
    tries_ = 3;
    puk_ = false;
    end_ussd();
    if (ev_.status) ev_.status(status());
}

Result SimModem::unlock(std::string_view pin, std::string_view puk) {
    if (!card_) return std::unexpected(kNoSim);
    if (pin_.empty()) return std::unexpected("the SIM is not locked");
    if (!valid_pin(pin) || (puk_ && (puk.size() != 8 || !valid_pin(puk)))) return std::unexpected("a PIN is 4-8 digits, a PUK 8");
    if (tries_ == 0) return std::unexpected("the SIM is blocked");
    bool ok = puk_ ? puk == "12345678" : pin == pin_;
    if (ok) {
        if (puk_) code_ = pin;  // the PUK sets a new PIN
        pin_.clear();
        puk_ = false;
        checks_ = 3;
    } else if (--tries_ == 0 && !puk_) {
        puk_ = true;
        tries_ = 10;
    }
    loop_.after(200ms, [this, ok] {
        if (ev_.unlock) ev_.unlock(ok ? "" : "incorrect PIN or PUK");
        if (ev_.status) ev_.status(status());
    });
    return {};
}

bool SimModem::check(std::string_view pin) {
    if (pin == code_) {
        checks_ = 3;
        return true;
    }
    if (--checks_ == 0) {
        // Out of tries: the SIM locks itself and wants its PUK.
        pin_ = code_;
        puk_ = true;
        tries_ = 10;
    }
    return false;
}

void SimModem::settle_pin(bool ok) {
    loop_.after(200ms, [this, ok] {
        if (ev_.pin) ev_.pin(ok ? "" : "incorrect PIN");
        if (ev_.status) ev_.status(status());
    });
}

Result SimModem::set_pin_lock(std::string_view pin, bool on) {
    if (!card_) return std::unexpected(kNoSim);
    if (!pin_.empty()) return std::unexpected(kSimLocked);
    if (!valid_pin(pin)) return std::unexpected("a PIN is 4-8 digits");
    bool ok = check(pin);
    if (ok) lock_on_ = on;
    settle_pin(ok);
    return {};
}

Result SimModem::change_pin(std::string_view pin, std::string_view new_pin) {
    if (!card_) return std::unexpected(kNoSim);
    if (!pin_.empty()) return std::unexpected(kSimLocked);
    if (!lock_on_) return std::unexpected("turn the PIN lock on first");
    if (!valid_pin(pin) || !valid_pin(new_pin)) return std::unexpected("a PIN is 4-8 digits");
    bool ok = check(pin);
    if (ok) code_ = new_pin;
    settle_pin(ok);
    return {};
}

std::vector<Call> SimModem::calls() const {
    std::vector<Call> out;
    for (const auto& [_, c] : calls_)
        if (c.state != "ended") out.push_back(c);
    return out;
}

Call* SimModem::find(std::string_view id) {
    auto it = calls_.find(std::string(id));
    return it == calls_.end() || it->second.state == "ended" ? nullptr : &it->second;
}

void SimModem::set_state(Call& c, std::string state, std::string reason) {
    c.state = std::move(state);
    if (c.state != "dialing") c.waiting.clear();
    if (c.state == "active" && c.connected == 0) c.connected = unix_now();
    if (c.state != "ended") {
        if (ev_.call) ev_.call(c);
        return;
    }
    c.ended = unix_now();
    c.reason = std::move(reason);
    Call done = std::move(c);
    calls_.erase(done.id);
    hung_up_.erase(done.id);
    if (ev_.call) ev_.call(done);
}

void SimModem::end_hung_up(Call& c) { set_state(c, "ended", c.state == "incoming" ? "rejected" : "hangup"); }

std::vector<Call> SimModem::standing() const {
    std::vector<Call> out;
    for (const auto& c : calls())
        if (!hung_up_.contains(c.id)) out.push_back(c);
    return out;
}

std::expected<std::string, std::string> SimModem::dial(std::string_view number) {
    if (!dialable(number, emergency_)) return std::unexpected(std::format("invalid number '{}'", number));
    bool sos = emergency_number(number, emergency_);
    if (!card_ && !sos) return std::unexpected(kNoSim);
    if (!pin_.empty() && !sos) return std::unexpected(kSimLocked);
    if (!radio_ && !sos) return std::unexpected(kRadioOff);
    if (!coverage_ && !sos) return std::unexpected(kNoNetwork);
    if (sos) {
        auto room = make_room(standing());
        if (!room) return std::unexpected(room.error());
        for (const auto& other : *room)
            if (Call* c = find(other)) end_hung_up(*c);
    }
    auto hold = second_call(standing());
    if (!hold) return std::unexpected(hold.error());
    if (Call* other = find(*hold)) set_state(*other, "held");
    std::string id = std::format("c{}", ++next_call_);
    Call& c = calls_[id] = Call{.id = id, .number = std::string(number), .dir = "out", .state = "dialing", .started = unix_now(),
                                .emergency = sos};
    std::chrono::milliseconds up{0};
    if (!radio_) {
        up = 500ms;
        c.waiting = kWaitRadio;
        loop_.after(up, [this] {
            if (!radio_) radio_on();
        });
    }
    if (ev_.call) ev_.call(c);
    bool busy = number.ends_with("000") && !sos;
    loop_.after(up + setup_latency_, [this, id] {
        Call* c = find(id);
        if (!c || c->state != "dialing") return;
        if (coverage_) return set_state(*c, "alerting");
        c->error = "no network within reach";
        c->cause = kCauseNoNetwork;
        set_state(*c, "ended", "failed");
    });
    loop_.after(up + setup_latency_ + answer_latency_, [this, id, busy] {
        Call* c = find(id);
        if (!c || c->state != "alerting") return;
        if (busy) set_state(*c, "ended", "busy");
        else set_state(*c, "active");
    });
    return id;
}

void SimModem::set_latency(std::chrono::milliseconds dial, std::chrono::milliseconds answer, std::chrono::milliseconds sms,
                           std::chrono::milliseconds setup, std::chrono::milliseconds hangup) {
    dial_latency_ = std::max(dial, 0ms);
    answer_latency_ = std::max(answer, 0ms);
    sms_latency_ = std::max(sms, 0ms);
    setup_latency_ = std::max(setup, 0ms);
    hangup_latency_ = std::max(hangup, 0ms);
}

Result SimModem::remote_hangup(std::string_view number) {
    for (auto& [_, c] : calls_)
        if (c.number == number && c.state != "ended") {
            set_state(c, "ended", c.state == "incoming" ? "missed" : "remote");
            return {};
        }
    return std::unexpected("no call with that number");
}

std::expected<std::string, std::string> SimModem::ring(std::string_view number) {
    if (!valid_number(number)) return std::unexpected(std::format("invalid number '{}'", number));
    if (!radio_) return std::unexpected(kRadioOff);
    if (!card_ || !coverage_) return std::unexpected(kNoNetwork);
    if (!call_waiting_ && std::ranges::any_of(calls_, [](const auto& c) { return c.second.state == "active" || c.second.state == "held"; }))
        return std::unexpected(kCallerBusy);
    std::string id = std::format("c{}", ++next_call_);
    Call& c = calls_[id] = Call{.id = id, .number = std::string(number), .dir = "in", .state = "incoming", .started = unix_now()};
    if (ev_.call) ev_.call(c);
    // Unanswered calls stop ringing after 30 s, like a network would.
    loop_.after(30s, [this, id] {
        if (Call* c = find(id); c && c->state == "incoming") set_state(*c, "ended", "missed");
    });
    return id;
}

Result SimModem::answer(std::string_view id) {
    Call* c = find(id);
    if (!c || c->state != "incoming") return std::unexpected("no incoming call with that id");
    hold_active(id);
    set_state(*c, "active");
    return {};
}

void SimModem::hold_active(std::string_view except) {
    for (auto& [k, o] : calls_)
        if (k != except && o.state == "active") set_state(o, "held");
}

Result SimModem::hangup(std::string_view id) {
    Call* c = find(id);
    if (!c) return std::unexpected("no such call");
    if (hangup_latency_ == 0ms) {
        end_hung_up(*c);
        return {};
    }
    if (hung_up_.insert(c->id).second)
        loop_.after(hangup_latency_, [this, id = c->id] {
            if (Call* c = find(id)) end_hung_up(*c);
        });
    return {};
}

Result SimModem::hold(std::string_view id, bool on) {
    Call* c = find(id);
    if (!c || (c->state != "active" && c->state != "held")) return std::unexpected("call is not connected");
    if (on == (c->state == "held")) return {};
    if (!on) hold_active(id);
    set_state(*c, on ? "held" : "active");
    return {};
}

Result SimModem::mute(std::string_view id, bool on) {
    Call* c = find(id);
    if (!c) return std::unexpected("no such call");
    c->muted = on;
    if (ev_.call) ev_.call(*c);
    return {};
}

Result SimModem::send_dtmf(std::string_view id, std::string_view tones) {
    if (!valid_dtmf(tones)) return std::unexpected(std::format("invalid DTMF '{}'", tones));
    Call* c = find(id);
    if (!c || c->state != "active") return std::unexpected("call is not connected");
    c->add_dtmf(tones);
    if (ev_.call) ev_.call(*c);
    return {};
}

std::expected<std::string, std::string> SimModem::send_sms(std::string_view to, std::string_view text, std::string_view ref) {
    if (!valid_number(to)) return std::unexpected(std::format("invalid number '{}'", to));
    if (!card_) return std::unexpected(kNoSim);
    if (!pin_.empty()) return std::unexpected(kSimLocked);
    if (!radio_) return std::unexpected(kRadioOff);
    if (!coverage_) return std::unexpected(kNoNetwork);
    if (text.empty()) return std::unexpected("empty message");
    std::string id = ref.empty() ? std::format("s{}-{}", boot_, ++next_sms_) : std::string(ref);
    bool fails = to.ends_with("999");
    Sms out{.id = id, .peer = std::string(to), .dir = "out", .text = std::string(text), .at = unix_now(), .read = true,
            .state = fails ? "failed" : "sent"};
    if (sms_latency_ == 0ms) {
        if (ev_.sms) ev_.sms(out);
    } else {
        loop_.after(sms_latency_, [this, out] {
            if (ev_.sms) ev_.sms(out);
        });
    }
    if (fails) return id;
    if (!to.ends_with("998"))
        loop_.after(sms_latency_ + 500ms, [this, out]() mutable {
            out.state = "delivered";
            if (ev_.sms) ev_.sms(out);
        });
    auto canned = net_.sms_replies.find(to);
    std::string reply = canned != net_.sms_replies.end() ? canned->second : net_.sms_echo + std::string(text);
    loop_.after(sms_latency_ + 800ms, [this, peer = std::string(to), reply] { (void)deliver_sms(peer, reply); });
    return id;
}

// A WAP push of several concatenated parts stays well under this.
constexpr size_t max_sms_data = 4096, max_wac = 1024;

Result SimModem::deliver_sms(std::string_view from, std::string_view text, std::string_view data, int sms_class) {
    if (!valid_hex(data, max_sms_data)) return std::unexpected("data: hex, at most 4096 bytes");
    if (sms_class < -1 || sms_class > 3) return std::unexpected("class: 0-3, or -1 for none");
    std::string id = std::format("s{}-{}", boot_, ++next_sms_);
    if (ev_.sms)
        ev_.sms(Sms{.id = id, .peer = std::string(from), .dir = "in", .text = std::string(text), .at = unix_now(), .data = std::string(data),
                    .sms_class = sms_class});
    return {};
}

Result SimModem::deliver_cb(int channel, int serial, std::string_view text, std::string_view wac) {
    if (channel < 0 || channel > 0xffff || serial < 0 || serial > 0xffff) return std::unexpected("channel and serial are 16-bit");
    if (text.empty()) return std::unexpected("empty message");
    if (!valid_hex(wac, max_wac)) return std::unexpected("wac: hex, at most 1024 bytes");
    if (ev_.cb)
        ev_.cb(Cb{.id = std::format("b{}-{}", boot_, ++next_cb_), .channel = channel, .serial = serial, .text = std::string(text),
                  .at = unix_now(), .wac = std::string(wac)});
    return {};
}

void SimModem::ussd_initiate(std::string_view code, UssdReply done) {
    if (!valid_ussd(code)) return done(std::unexpected("invalid code"));
    if (!card_) return done(std::unexpected(kNoSim));
    if (!pin_.empty()) return done(std::unexpected(kSimLocked));
    if (!radio_) return done(std::unexpected(kRadioOff));
    if (!coverage_) return done(std::unexpected(kNoNetwork));
    if (!ussd_.empty()) return done(std::unexpected("ussd session open"));
    if (auto a = net_.ussd_answers.find(code); a != net_.ussd_answers.end()) return done(Ussd{"done", a->second});
    if (code == net_.ussd_menu_code) {
        ussd_ = "menu";
        return done(Ussd{"input", net_.ussd_menu});
    }
    done(Ussd{"done", net_.ussd_unknown});
}

void SimModem::ussd_respond(std::string_view text, UssdReply done) {
    if (ussd_.empty()) return done(std::unexpected("no ussd session"));
    std::string session = std::exchange(ussd_, {});
    if (session == "network") return done(Ussd{"done", net_.ussd_received});
    if (auto a = net_.ussd_menu_answers.find(text); a != net_.ussd_menu_answers.end()) return done(Ussd{"done", a->second});
    ussd_ = session;
    done(Ussd{"input", net_.ussd_menu_retry + "\n" + net_.ussd_menu});
}

Result SimModem::ussd_cancel() {
    ussd_.clear();
    return {};
}

void SimModem::sim_contacts(SimContactsReply done) {
    if (!card_) return done(std::unexpected(kNoSim));
    if (!pin_.empty()) return done(std::unexpected(kSimLocked));
    done(net_.contacts);
}

std::string_view SimModem::no_service() const {
    if (!card_) return kNoSim;
    if (!pin_.empty()) return kSimLocked;
    if (!radio_) return kRadioOff;
    if (!coverage_) return kNoNetwork;
    return {};
}

void SimModem::call_waiting(SwitchReply done) {
    if (auto why = no_service(); !why.empty()) return done(std::unexpected(std::string(why)));
    done(call_waiting_);
}

void SimModem::set_call_waiting(bool on, SwitchReply done) {
    if (auto why = no_service(); !why.empty()) return done(std::unexpected(std::string(why)));
    call_waiting_ = on;
    done(on);
}

json::Value SimContact::to_json() const {
    return json::Object{{"index", index}, {"name", name}, {"number", number}};
}

namespace {

void append_utf8(std::string& out, char32_t c) {
    if (c < 0x80) {
        out += static_cast<char>(c);
    } else if (c < 0x800) {
        out += static_cast<char>(0xC0 | (c >> 6));
        out += static_cast<char>(0x80 | (c & 0x3F));
    } else if (c < 0x10000) {
        out += static_cast<char>(0xE0 | (c >> 12));
        out += static_cast<char>(0x80 | ((c >> 6) & 0x3F));
        out += static_cast<char>(0x80 | (c & 0x3F));
    } else {
        out += static_cast<char>(0xF0 | (c >> 18));
        out += static_cast<char>(0x80 | ((c >> 12) & 0x3F));
        out += static_cast<char>(0x80 | ((c >> 6) & 0x3F));
        out += static_cast<char>(0x80 | (c & 0x3F));
    }
}

// The fields of "+CPBR: 1,"10086",129,"Name"": numbers as they are, quoted
// strings without their quotes (a quote inside one is doubled or escaped as \22).
std::vector<std::string> at_fields(std::string_view s) {
    std::vector<std::string> out;
    size_t i = 0;
    while (i <= s.size()) {
        while (i < s.size() && s[i] == ' ') ++i;
        std::string f;
        if (i < s.size() && s[i] == '"') {
            for (++i; i < s.size(); ++i) {
                if (s[i] == '"' && i + 1 < s.size() && s[i + 1] == '"') {
                    f += '"';
                    ++i;
                } else if (s[i] == '"') {
                    ++i;
                    break;
                } else if (s[i] == '\\' && i + 2 < s.size() && s.substr(i + 1, 2) == "22") {
                    f += '"';
                    i += 2;
                } else {
                    f += s[i];
                }
            }
            while (i < s.size() && s[i] != ',') ++i;
        } else {
            size_t end = s.find(',', i);
            if (end == std::string_view::npos) end = s.size();
            f = std::string(s.substr(i, end - i));
            while (!f.empty() && (f.back() == ' ' || f.back() == '\r')) f.pop_back();
            i = end;
        }
        out.push_back(std::move(f));
        if (i >= s.size()) break;
        ++i;
    }
    return out;
}

}  // namespace

std::optional<std::string> ucs2_decode(std::string_view hex) {
    if (hex.empty() || hex.size() % 4) return std::nullopt;
    auto unit = [&](size_t at) -> std::optional<char32_t> {
        char32_t v = 0;
        for (size_t k = at; k < at + 4; ++k) {
            char c = hex[k];
            int d = c >= '0' && c <= '9' ? c - '0' : c >= 'a' && c <= 'f' ? c - 'a' + 10 : c >= 'A' && c <= 'F' ? c - 'A' + 10 : -1;
            if (d < 0) return std::nullopt;
            v = v << 4 | static_cast<char32_t>(d);
        }
        return v;
    };
    std::string out;
    for (size_t i = 0; i < hex.size(); i += 4) {
        auto u = unit(i);
        if (!u) return std::nullopt;
        char32_t c = *u;
        if (c >= 0xD800 && c <= 0xDBFF) {
            if (i + 8 > hex.size()) return std::nullopt;
            auto lo = unit(i + 4);
            if (!lo || *lo < 0xDC00 || *lo > 0xDFFF) return std::nullopt;
            c = 0x10000 + ((c - 0xD800) << 10) + (*lo - 0xDC00);
            i += 4;
        } else if (c >= 0xDC00 && c <= 0xDFFF) {
            return std::nullopt;
        }
        if (c == 0) return std::nullopt;
        append_utf8(out, c);
    }
    return out;
}

std::optional<std::pair<int, int>> cpbr_range(std::string_view reply) {
    size_t at = reply.find("+CPBR:");
    if (at == std::string_view::npos) return std::nullopt;
    size_t open = reply.find('(', at), dash = reply.find('-', at), close = reply.find(')', at);
    if (open == std::string_view::npos || dash == std::string_view::npos || close == std::string_view::npos || !(open < dash && dash < close))
        return std::nullopt;
    try {
        int lo = std::stoi(std::string(reply.substr(open + 1, dash - open - 1)));
        int hi = std::stoi(std::string(reply.substr(dash + 1, close - dash - 1)));
        if (lo < 1 || hi < lo || hi > 2000) return std::nullopt;
        return std::pair{lo, hi};
    } catch (...) {
        return std::nullopt;
    }
}

std::vector<SimContact> parse_cpbr(std::string_view reply, bool ucs2) {
    std::vector<SimContact> out;
    size_t pos = 0;
    while (pos < reply.size()) {
        size_t end = reply.find('\n', pos);
        if (end == std::string_view::npos) end = reply.size();
        std::string_view line = reply.substr(pos, end - pos);
        pos = end + 1;
        size_t at = line.find("+CPBR:");
        if (at == std::string_view::npos) continue;
        auto f = at_fields(line.substr(at + 6));
        if (f.size() < 4) continue;
        SimContact c;
        try {
            c.index = std::stoi(f[0]);
        } catch (...) {
            continue;
        }
        std::string number = f[1], name = f[3];
        // Some modems send the number in UCS2 too, which is all hex digits:
        // a plain number decodes to no number.
        if (ucs2) {
            if (auto n = ucs2_decode(number); n && valid_sim_number(*n)) number = *n;
            if (auto n = ucs2_decode(name)) name = *n;
        }
        if (f[2] == "145" && !number.empty() && number[0] != '+') number = "+" + number;
        if (!valid_sim_number(number) || c.index < 1) continue;
        c.number = std::move(number);
        c.name = std::move(name);
        out.push_back(std::move(c));
    }
    return out;
}

std::string cscs_charset(std::string_view reply) {
    size_t at = reply.find("+CSCS:");
    if (at == std::string_view::npos) return {};
    auto f = at_fields(reply.substr(at + 6));
    if (f.empty()) return {};
    std::string cs = f[0];
    while (!cs.empty() && (cs.back() == '\n' || cs.back() == '\r' || cs.back() == ' ')) cs.pop_back();
    return cs;
}

namespace {

// The GSM 7-bit default alphabet (3GPP TS 23.038 §6.2.1); 0x1B escapes to
// the extension table.
constexpr char32_t kGsm7[128] = {
    0x40, 0xA3, 0x24, 0xA5, 0xE8, 0xE9, 0xF9, 0xEC, 0xF2, 0xC7, 0x0A, 0xD8, 0xF8, 0x0D, 0xC5, 0xE5,
    0x394, 0x5F, 0x3A6, 0x393, 0x39B, 0x3A9, 0x3A0, 0x3A8, 0x3A3, 0x398, 0x39E, 0x1B, 0xC6, 0xE6, 0xDF, 0xC9,
    0x20, 0x21, 0x22, 0x23, 0xA4, 0x25, 0x26, 0x27, 0x28, 0x29, 0x2A, 0x2B, 0x2C, 0x2D, 0x2E, 0x2F,
    0x30, 0x31, 0x32, 0x33, 0x34, 0x35, 0x36, 0x37, 0x38, 0x39, 0x3A, 0x3B, 0x3C, 0x3D, 0x3E, 0x3F,
    0xA1, 0x41, 0x42, 0x43, 0x44, 0x45, 0x46, 0x47, 0x48, 0x49, 0x4A, 0x4B, 0x4C, 0x4D, 0x4E, 0x4F,
    0x50, 0x51, 0x52, 0x53, 0x54, 0x55, 0x56, 0x57, 0x58, 0x59, 0x5A, 0xC4, 0xD6, 0xD1, 0xDC, 0xA7,
    0xBF, 0x61, 0x62, 0x63, 0x64, 0x65, 0x66, 0x67, 0x68, 0x69, 0x6A, 0x6B, 0x6C, 0x6D, 0x6E, 0x6F,
    0x70, 0x71, 0x72, 0x73, 0x74, 0x75, 0x76, 0x77, 0x78, 0x79, 0x7A, 0xE4, 0xF6, 0xF1, 0xFC, 0xE0,
};

char32_t gsm7_extension(unsigned char c) {
    switch (c) {
    case 0x14: return U'^';
    case 0x28: return U'{';
    case 0x29: return U'}';
    case 0x2F: return U'\\';
    case 0x3C: return U'[';
    case 0x3D: return U'~';
    case 0x3E: return U']';
    case 0x40: return U'|';
    case 0x65: return 0x20AC;
    default: return kGsm7[c & 0x7F];
    }
}

// GSM default alphabet septets, one a byte, until 0xFF.
void append_gsm7(std::string& out, std::string_view b) {
    for (size_t i = 0; i < b.size(); ++i) {
        auto c = static_cast<unsigned char>(b[i]);
        if (c == 0xFF) return;
        if (c == 0x1B && i + 1 < b.size() && static_cast<unsigned char>(b[i + 1]) < 0x80) {
            append_utf8(out, gsm7_extension(static_cast<unsigned char>(b[++i])));
            continue;
        }
        append_utf8(out, kGsm7[c & 0x7F]);
    }
}

// An alpha identifier (TS 31.101 Annex A): GSM default alphabet, or UCS2
// as 0x80 and UTF-16BE, or 0x81 and 0x82 with a count, a base and one
// byte a character (a GSM one, or with bit 8 set the base plus its low 7).
std::string adn_alpha(std::string_view b) {
    std::string out;
    if (b.empty()) return out;
    auto at = [&](size_t i) { return static_cast<unsigned char>(b[i]); };
    // A NUL or a lone surrogate is no character of the name.
    auto ucs2 = [&](char32_t u) {
        if (u != 0 && (u < 0xD800 || u > 0xDFFF)) append_utf8(out, u);
    };
    auto offsets = [&](size_t n, size_t from, char32_t base) {
        for (size_t i = from; i < from + n && i < b.size(); ++i) {
            if (at(i) & 0x80) ucs2(base + (at(i) & 0x7F));
            else append_utf8(out, kGsm7[at(i)]);
        }
    };
    switch (at(0)) {
    case 0x80:
        for (size_t i = 1; i + 1 < b.size(); i += 2) {
            char32_t u = static_cast<char32_t>(at(i)) << 8 | at(i + 1);
            if (u == 0xFFFF) break;
            ucs2(u);
        }
        break;
    case 0x81:
        if (b.size() >= 3) offsets(at(1), 3, static_cast<char32_t>(at(2)) << 7);
        break;
    case 0x82:
        if (b.size() >= 4) offsets(at(1), 4, static_cast<char32_t>(at(2)) << 8 | at(3));
        break;
    default: append_gsm7(out, b);
    }
    while (!out.empty() && out.back() == ' ') out.pop_back();
    return out;
}

std::optional<std::string> unhex(std::string_view hex) { return from_hex(hex, 255); }

}  // namespace

std::optional<SimContact> parse_adn(int index, std::string_view hex) {
    auto bytes = unhex(hex);
    if (!bytes || bytes->size() < 14 || index < 1) return std::nullopt;
    std::string_view b = *bytes;
    size_t x = b.size() - 14;
    auto len = static_cast<unsigned char>(b[x]);
    if (len < 2 || len == 0xFF) return std::nullopt;
    std::string number;
    for (size_t i = 0; i < std::min<size_t>(len - 1, 10); ++i) {
        auto c = static_cast<unsigned char>(b[x + 2 + i]);
        int lo = c & 0x0F, hi = c >> 4;
        auto digit = [&](int d) {
            if (d <= 9) number += static_cast<char>('0' + d);
            else if (d == 0xA) number += '*';
            else if (d == 0xB) number += '#';
            return d <= 0xB;
        };
        if (!digit(lo) || !digit(hi)) break;
    }
    if (!number.empty() && (static_cast<unsigned char>(b[x + 1]) & 0x70) == 0x10) number = "+" + number;
    if (!valid_sim_number(number)) return std::nullopt;
    return SimContact{.index = index, .name = adn_alpha(b.substr(0, x)), .number = std::move(number)};
}

std::expected<std::vector<SimContact>, std::string> sim_book_reading(bool ok, std::string_view output) {
    if (!ok) {
        std::string_view first = output.substr(0, output.find('\n'));
        while (!first.empty() && (first.back() == '\r' || first.back() == ' ')) first.remove_suffix(1);
        return std::unexpected(first.empty() ? std::string("it failed") : std::string(first));
    }
    std::vector<SimContact> out;
    size_t pos = 0;
    while (pos < output.size()) {
        size_t end = output.find('\n', pos);
        if (end == std::string_view::npos) end = output.size();
        std::string_view line = output.substr(pos, end - pos);
        pos = end + 1;
        size_t sp = line.find(' ');
        if (sp == std::string_view::npos || sp == 0 || sp > 5) continue;
        int index = 0;
        for (char c : line.substr(0, sp)) index = c >= '0' && c <= '9' && index >= 0 ? index * 10 + (c - '0') : -1;
        std::string_view hex = line.substr(sp + 1);
        while (!hex.empty() && (hex.back() == '\r' || hex.back() == ' ')) hex.remove_suffix(1);
        if (auto c = parse_adn(index, hex)) out.push_back(std::move(*c));
    }
    return out;
}

Result SimModem::network_ussd(std::string_view text, bool request) {
    if (!pin_.empty()) return std::unexpected(kSimLocked);
    if (request && !ussd_.empty()) return std::unexpected("ussd session open");
    if (request) ussd_ = "network";
    if (ev_.ussd) ev_.ussd(Ussd{request ? "input" : "notify", std::string(text)});
    return {};
}

void SimModem::end_ussd() {
    if (ussd_.empty()) return;
    ussd_.clear();
    if (ev_.ussd) ev_.ussd(Ussd{"done", ""});
}

}  // namespace tel
