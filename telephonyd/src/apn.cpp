#include "apn.hpp"

#include <algorithm>
#include <cctype>
#include <cerrno>
#include <cstdio>
#include <format>
#include <fstream>
#include <print>
#include <set>
#include <sstream>

#include "statefile.hpp"

namespace tel {

namespace {

const std::set<std::string_view> kTypes{"default", "mms", "ims", "ia", "supl", "xcap", "emergency"};
const std::set<std::string_view> kIpTypes{"ipv4", "ipv6", "ipv4v6"};
const std::set<std::string_view> kAuth{"none", "pap", "chap", "pap-chap"};
constexpr const char* kBadId = "id: lower-case letters, digits and hyphens";
constexpr const char* kBadIpType = "ip_type: ipv4, ipv6 or ipv4v6";
constexpr const char* kBadRoamingIpType = "roaming_ip_type: ipv4, ipv6 or ipv4v6";
constexpr const char* kBadAuth = "auth: none, pap, chap or pap-chap";
// The numbers of the ids the user's APNs get (u1, u2, ...) start again at 1
// here, the ids taken skipped: a number read back past it, or one counted
// up to it, would overflow the count.
constexpr int kMaxNext = 1 << 30;

bool printable(std::string_view s) {
    return std::ranges::none_of(s, [](unsigned char c) { return c < 0x20 || c == 0x7f; });
}

// An APN network identifier (3GPP TS 23.003 §9.1): labels of letters,
// digits and hyphens, dot-separated, 100 octets at most.
bool valid_apn(std::string_view a) {
    if (a.empty() || a.size() > 100) return false;
    size_t label = 0;
    for (char c : a) {
        if (c == '.') {
            if (label == 0) return false;
            label = 0;
        } else if (std::isalnum(static_cast<unsigned char>(c)) || c == '-') {
            if (++label > 63) return false;
        } else {
            return false;
        }
    }
    return label > 0;
}

bool valid_id(std::string_view id) {
    return !id.empty() && id.size() <= 32 &&
           std::ranges::all_of(id, [](char c) { return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-'; });
}

bool digits(std::string_view s, size_t lo, size_t hi) {
    return s.size() >= lo && s.size() <= hi && std::ranges::all_of(s, [](char c) { return c >= '0' && c <= '9'; });
}

std::string lower(std::string_view s) {
    std::string out(s);
    std::ranges::transform(out, out.begin(), [](unsigned char c) { return std::tolower(c); });
    return out;
}

std::expected<std::string, std::string> read_file(const std::string& path) {
    std::ifstream in(path);
    if (!in) return std::unexpected(std::format("{}: cannot read it", path));
    std::stringstream ss;
    ss << in.rdbuf();
    return ss.str();
}

}  // namespace

bool Apn::has(std::string_view type) const {
    return std::ranges::find(types, type) != types.end();
}

const std::string& Apn::ip_type_on(std::string_view roaming) const {
    return roaming.empty() || roaming_ip_type.empty() ? ip_type : roaming_ip_type;
}

bool Apn::same_link(const Apn& o) const {
    return apn == o.apn && ip_type == o.ip_type && ip_type_on("international") == o.ip_type_on("international") && auth == o.auth &&
           user == o.user && password == o.password;
}

json::Value Apn::to_json(bool password) const {
    json::Array t;
    for (const auto& x : types) t.push_back(x);
    json::Object o{{"id", id}, {"name", name}, {"apn", apn}, {"types", std::move(t)}, {"ip_type", ip_type}, {"auth", auth}, {"user", user}};
    if (!roaming_ip_type.empty()) o["roaming_ip_type"] = roaming_ip_type;
    if (password) o["password"] = this->password;
    else o["password_set"] = !this->password.empty();
    if (!mmsc.empty()) o["mmsc"] = mmsc;
    if (!mms_proxy.empty()) o["mms_proxy"] = mms_proxy;
    if (mms_port) o["mms_port"] = mms_port;
    if (edited) o["edited"] = true;
    return o;
}

std::expected<Apn, std::string> Apn::from_json(const json::Value& v) {
    if (!v.is_object()) return std::unexpected("an APN is an object");
    Apn a;
    struct Text {
        std::string* to;
        size_t most;
        const char* longer;  // the refusal of a longer one
    };
    const std::map<std::string_view, Text> strings{
        {"id", {&a.id, 32, kBadId}},
        {"name", {&a.name, 64, refused::kNameLong}},
        {"apn", {&a.apn, 100, refused::kBadApn}},
        {"ip_type", {&a.ip_type, 8, kBadIpType}},
        {"roaming_ip_type", {&a.roaming_ip_type, 8, kBadRoamingIpType}},
        {"auth", {&a.auth, 8, kBadAuth}},
        {"user", {&a.user, 64, refused::kUserLong}},
        {"password", {&a.password, 64, refused::kPasswordLong}},
        {"mmsc", {&a.mmsc, 256, refused::kMmscLong}},
        {"mms_proxy", {&a.mms_proxy, 255, refused::kMmsProxyLong}},
    };
    for (const auto& [key, val] : std::get<json::Object>(v)) {
        if (auto s = strings.find(key); s != strings.end()) {
            if (!val.is_string()) return std::unexpected(std::format("{}: not a string", key));
            const auto& str = std::get<std::string>(val);
            if (str.size() > s->second.most) return std::unexpected(s->second.longer);
            if (!printable(str)) return std::unexpected(std::format("{}: {}", key, refused::kControl));
            *s->second.to = str;
        } else if (key == "types") {
            if (!val.is_array()) return std::unexpected("types: not an array");
            for (const auto& t : std::get<json::Array>(val)) {
                if (!t.is_string() || !kTypes.contains(std::get<std::string>(t)) || a.has(std::get<std::string>(t)))
                    return std::unexpected("types: default, mms, ims, ia, supl, xcap or emergency, each once");
                a.types.push_back(std::get<std::string>(t));
            }
        } else if (key == "mms_port") {
            if (!std::holds_alternative<double>(val)) return std::unexpected("mms_port: not a number");
            double p = std::get<double>(val);
            auto port = json::integer(p, 0, 65535);
            if (!port || *port != p) return std::unexpected("mms_port: 0 to 65535");
            a.mms_port = static_cast<int>(*port);
        } else if (key != "edited" && key != "password_set") {
            return std::unexpected(std::format("unknown member '{}'", key));
        }
    }
    if (!a.id.empty() && !valid_id(a.id)) return std::unexpected(kBadId);
    if (a.name.empty()) return std::unexpected(refused::kNoName);
    if (!valid_apn(a.apn)) return std::unexpected(refused::kBadApn);
    if (a.types.empty()) return std::unexpected("types: at least one");
    if (!kIpTypes.contains(a.ip_type)) return std::unexpected(kBadIpType);
    if (!a.roaming_ip_type.empty() && !kIpTypes.contains(a.roaming_ip_type)) return std::unexpected(kBadRoamingIpType);
    if (!kAuth.contains(a.auth)) return std::unexpected(kBadAuth);
    if (a.auth != "none" && a.user.empty()) return std::unexpected(refused::kNeedsUser);
    return a;
}

std::expected<ApnDb, std::string> ApnDb::parse(std::string_view text) {
    auto v = json::parse(text);
    if (!v) return std::unexpected(v.error());
    const json::Value* list = v->find("carriers");
    if (!v->is_object() || std::get<json::Object>(*v).size() != 1 || !list || !list->is_array())
        return std::unexpected("an object with the carriers array alone");
    ApnDb db;
    for (const auto& e : std::get<json::Array>(*list)) {
        if (!e.is_object()) return std::unexpected("a carrier is an object");
        Carrier c;
        for (const auto& [key, val] : std::get<json::Object>(e)) {
            if (key == "name" || key == "mcc" || key == "spn" || key == "gid1") {
                if (!val.is_string()) return std::unexpected(std::format("carrier {}: not a string", key));
                std::string s = std::get<std::string>(val);
                (key == "name" ? c.name : key == "mcc" ? c.mcc : key == "spn" ? c.spn : c.gid1) = s;
            } else if (key == "mnc") {
                if (!val.is_array()) return std::unexpected("carrier mnc: not an array");
                for (const auto& m : std::get<json::Array>(val)) {
                    if (!m.is_string() || !digits(std::get<std::string>(m), 2, 3)) return std::unexpected("carrier mnc: two or three digits");
                    c.mnc.push_back(std::get<std::string>(m));
                }
            } else if (key == "apns") {
                if (!val.is_array()) return std::unexpected("carrier apns: not an array");
                for (const auto& a : std::get<json::Array>(val)) {
                    auto apn = Apn::from_json(a);
                    if (!apn) return std::unexpected(std::format("{} {}: {}", c.name, a.str("id"), apn.error()));
                    if (apn->id.empty() || std::ranges::any_of(c.apns, [&](const Apn& x) { return x.id == apn->id; }))
                        return std::unexpected(std::format("{}: every APN needs an id of its own", c.name));
                    c.apns.push_back(std::move(*apn));
                }
            } else {
                return std::unexpected(std::format("carrier: unknown member '{}'", key));
            }
        }
        if (c.name.empty() || !digits(c.mcc, 3, 3) || c.mnc.empty() || c.apns.empty())
            return std::unexpected(std::format("carrier '{}': a name, an MCC, MNCs and APNs", c.name));
        if (!c.gid1.empty() && !std::ranges::all_of(c.gid1, [](unsigned char x) { return std::isxdigit(x); }))
            return std::unexpected(std::format("carrier '{}': gid1 in hex", c.name));
        c.gid1 = lower(c.gid1);
        db.carriers_.push_back(std::move(c));
    }
    return db;
}

std::expected<ApnDb, std::string> ApnDb::load(const std::string& path) {
    auto text = read_file(path);
    if (!text) return std::unexpected(text.error());
    auto db = parse(*text);
    if (!db) return std::unexpected(std::format("{}: {}", path, db.error()));
    return db;
}

const ApnDb::Carrier* ApnDb::find(const SimId& sim) const {
    if (sim.carrier().empty()) return nullptr;
    const Carrier* own = nullptr;
    std::string gid1 = lower(sim.gid1);
    for (const auto& c : carriers_) {
        if (c.mcc != sim.mcc || std::ranges::find(c.mnc, sim.mnc) == c.mnc.end()) continue;
        bool mvno = !c.spn.empty() || !c.gid1.empty();
        if (!mvno) {
            if (!own) own = &c;
            continue;
        }
        bool spn = !c.spn.empty() && !sim.spn.empty() && lower(c.spn) == lower(sim.spn);
        bool gid = !c.gid1.empty() && gid1.starts_with(c.gid1);
        if (spn || gid) return &c;
    }
    return own;
}

const Apn* ApnList::internet() const {
    for (const auto& a : apns)
        if (a.id == selected) return &a;
    return nullptr;
}

ApnPlan ApnList::plan(std::string_view roaming) const {
    ApnPlan p;
    const Apn* in = internet();
    if (in) p.internet = *in;
    if (in && in->has("ia")) p.attach = *in;
    std::string net = lower(p.internet.apn);
    for (const auto& a : apns) {
        if (!p.attach && a.has("ia")) p.attach = a;
        if (!p.mms && a.has("mms") && !a.mmsc.empty()) p.mms = a;
        if ((a.has("ims") || a.has("emergency")) && lower(a.apn) != net) p.ims.push_back(lower(a.apn));
    }
    // One access point carries both: the network would refuse a second
    // connection to it.
    if (p.mms && !net.empty() && lower(p.mms->apn) == net) p.mms.reset();
    for (Apn* a : {&p.internet, p.mms ? &*p.mms : nullptr}) {
        if (!a) continue;
        a->ip_type = a->ip_type_on(roaming);
        a->roaming_ip_type.clear();
    }
    return p;
}

json::Value ApnList::to_json() const {
    json::Array a;
    for (const auto& x : apns) a.push_back(x.to_json());
    return json::Object{{"carrier", carrier}, {"apns", std::move(a)}, {"selected", selected}, {"edited", edited}};
}

ApnStore::ApnStore(std::string path) : path_(std::move(path)) { load(); }

ApnList ApnStore::list(const ApnDb& db, const SimId& sim) const {
    ApnList out;
    const auto* c = db.find(sim);
    if (c) out.carrier = c->name;
    auto it = carriers_.find(sim.carrier());
    const Record* r = sim.carrier().empty() || it == carriers_.end() ? nullptr : &it->second;
    if (r && r->apns) {
        out.apns = *r->apns;
        out.edited = true;
    } else if (c) {
        out.apns = c->apns;
    }
    auto usable = [&](std::string_view id) {
        return std::ranges::any_of(out.apns, [&](const Apn& a) { return a.id == id && a.has("default"); });
    };
    if (r && usable(r->selected)) {
        out.selected = r->selected;
    } else {
        for (const auto& a : out.apns)
            if (a.has("default")) {
                out.selected = a.id;
                break;
            }
    }
    return out;
}

ApnStore::Record* ApnStore::own(const ApnDb& db, const SimId& sim) {
    if (sim.carrier().empty()) return nullptr;
    Record& r = carriers_[sim.carrier()];
    if (!r.apns) r.apns = list(db, sim).apns;
    return &r;
}

std::expected<std::string, std::string> ApnStore::save(const ApnDb& db, const SimId& sim, Apn apn, bool password) {
    if (sim.carrier().empty()) return std::unexpected(refused::kSimUnknown);
    if (!opened()) return std::unexpected(refused::kLocked);
    std::string id = apn.id;
    auto before = list(db, sim).apns;
    if (id.empty() && before.size() >= kMaxApns) return std::unexpected(refused::kFull);
    if (!id.empty() && std::ranges::none_of(before, [&](const Apn& a) { return a.id == id; })) return std::unexpected(refused::kGone);
    auto was = carriers_;
    Record* r = own(db, sim);
    apn.edited = true;
    if (id.empty()) {
        do {
            if (r->next >= kMaxNext) r->next = 1;
            id = std::format("u{}", r->next++);
        } while (std::ranges::any_of(*r->apns, [&](const Apn& a) { return a.id == id; }));
        apn.id = id;
        r->apns->push_back(std::move(apn));
    } else {
        auto it = std::ranges::find_if(*r->apns, [&](const Apn& a) { return a.id == id; });
        if (!password) apn.password = it->password;
        *it = std::move(apn);
    }
    if (auto done = commit(std::move(was)); !done) return std::unexpected(done.error());
    return id;
}

ApnStore::Done ApnStore::remove(const ApnDb& db, const SimId& sim, std::string_view id) {
    if (sim.carrier().empty()) return std::unexpected(refused::kSimUnknown);
    if (!opened()) return std::unexpected(refused::kLocked);
    auto before = list(db, sim);
    if (std::ranges::none_of(before.apns, [&](const Apn& a) { return a.id == id; })) return std::unexpected(refused::kGone);
    auto was = carriers_;
    Record* r = own(db, sim);
    std::erase_if(*r->apns, [&](const Apn& a) { return a.id == id; });
    return commit(std::move(was));
}

ApnStore::Done ApnStore::select(const ApnDb& db, const SimId& sim, std::string_view id) {
    if (sim.carrier().empty()) return std::unexpected(refused::kSimUnknown);
    if (!opened()) return std::unexpected(refused::kLocked);
    auto l = list(db, sim);
    auto it = std::ranges::find_if(l.apns, [&](const Apn& a) { return a.id == id; });
    if (it == l.apns.end()) return std::unexpected(refused::kGone);
    if (!it->has("default")) return std::unexpected(refused::kNotInternet);
    auto was = carriers_;
    carriers_[sim.carrier()].selected = id;
    return commit(std::move(was));
}

ApnStore::Done ApnStore::reset(const SimId& sim) {
    if (sim.carrier().empty()) return std::unexpected(refused::kSimUnknown);
    if (!opened()) return std::unexpected(refused::kLocked);
    auto was = carriers_;
    carriers_.erase(sim.carrier());
    return commit(std::move(was));
}

void ApnStore::load() {
    if (path_.empty()) return;
    auto r = statefile::read(path_);
    locked_ = r.found == statefile::Found::kLocked;
    statefile::say(path_, r, locked_ ? "the carriers' APNs from the database, and no change made until it opens" : "the carriers' APNs from the database");
    if (r.found != statefile::Found::kWhole && r.found != statefile::Found::kCopy) return;
    const json::Value* cs = r.value.find("carriers");
    if (!cs || !cs->is_object()) return;
    for (const auto& [key, e] : std::get<json::Object>(*cs)) {
        if (!digits(key, 5, 6) || !e.is_object()) continue;
        Record r{.selected = e.str("selected"), .next = static_cast<int>(json::integer(e.num("next", 1), 1, kMaxNext).value_or(1))};
        if (const json::Value* apns = e.find("apns"); apns && apns->is_array()) {
            r.apns.emplace();
            for (const auto& a : std::get<json::Array>(*apns))
                if (auto apn = Apn::from_json(a); apn && !apn->id.empty()) {
                    apn->edited = a.flag("edited");
                    r.apns->push_back(std::move(*apn));
                }
        }
        carriers_[key] = std::move(r);
    }
}

bool ApnStore::opened() {
    if (!locked_) return true;
    load();
    if (locked_) return false;
    std::println("phone-telephonyd: state: {}: its directory's key is in the kernel now", path_);
    std::fflush(stdout);
    return true;
}

ApnStore::Done ApnStore::commit(std::map<std::string, Record> was) {
    auto written = persist();
    if (written) return {};
    carriers_ = std::move(was);
    bool full = written.error() == ENOSPC || written.error() == EDQUOT;
    return std::unexpected(full ? refused::kStorageFull : refused::kNotWritten);
}

std::expected<void, int> ApnStore::persist() const {
    if (path_.empty()) return {};
    json::Object cs;
    for (const auto& [key, r] : carriers_) {
        json::Object o{{"selected", r.selected}, {"next", r.next}};
        if (r.apns) {
            json::Array a;
            for (const auto& x : *r.apns) a.push_back(x.to_json(true));
            o["apns"] = std::move(a);
        }
        cs[key] = std::move(o);
    }
    return statefile::write(path_, json::dump(json::Object{{"carriers", std::move(cs)}}));
}

}  // namespace tel
