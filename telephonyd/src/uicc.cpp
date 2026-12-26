#include "uicc.hpp"

#include <fcntl.h>
#include <sys/file.h>
#include <sys/stat.h>
#include <unistd.h>

#include <algorithm>
#include <cctype>
#include <cerrno>
#include <filesystem>
#include <print>
#include <set>

#include "modem.hpp"
#include "statefile.hpp"

namespace tel {

using namespace std::string_literals;

namespace {

constexpr std::string_view kOk = "\x90\x00"sv, kWrongLength = "\x67\x00"sv, kSecurity = "\x69\x82"sv, kNoIns = "\x6D\x00"sv,
                           kNoCla = "\x6E\x00"sv, kWrongP1P2 = "\x6A\x86"sv, kNoData = "\x6A\x88"sv, kNotFound = "\x6A\x82"sv,
                           kMemory = "\x65\x81"sv, kNoCurrentEf = "\x69\x86"sv, kWrongOffset = "\x6B\x00"sv, kEndOfFile = "\x62\x82"sv;
// GlobalPlatform's OID of the ARF's main file, 1.2.840.114283.200.1.1.
constexpr std::string_view kAcMainOid = "\x2A\x86\x48\x86\xFC\x6B\x81\x48\x01\x01"sv;
// The MF's file ID.
constexpr std::string_view kMf = "\x3F\x00"sv;
// What one answer carries at most (Le 00).
constexpr size_t kChunk = 256;

// A BER-TLV: tag (one or two bytes), length (definite: one byte below
// 0x80, else 0x81 or 0x82 and the length's bytes), value.
std::string tlv(std::string_view tag, std::string_view value) {
    std::string out(tag);
    size_t n = value.size();
    if (n < 0x80) out += static_cast<char>(n);
    else if (n <= 0xFF) out += "\x81"s + static_cast<char>(n);
    else out += "\x82"s + static_cast<char>(n >> 8) + static_cast<char>(n & 0xFF);
    return out + std::string(value);
}

std::string u32(int v) {
    auto u = static_cast<unsigned>(v);
    return {static_cast<char>(u >> 24), static_cast<char>(u >> 16 & 0xFF), static_cast<char>(u >> 8 & 0xFF), static_cast<char>(u & 0xFF)};
}

unsigned char at(std::string_view s, size_t i) { return static_cast<unsigned char>(s[i]); }

// Bytes as upper-case hex, as hal/se writes AIDs and rules in the file.
std::string upper_hex(std::string_view bytes) {
    std::string hex = to_hex(bytes);
    std::ranges::transform(hex, hex.begin(), [](unsigned char c) { return static_cast<char>(std::toupper(c)); });
    return hex;
}

// The refresh tag stays below what json::dump writes as an integer
// (hal/se's ARAMImage reads it as one).
constexpr long long kMaxRefresh = 999'999'999'999'999;
// What the ARA-M's rules take at most: GET DATA [All]'s 'FF40' has a
// length of two bytes at most (tlv).
constexpr size_t kMaxAllRules = 0xFFFF;

// REF-AR-DO 'E2': REF-DO 'E1' (AID-REF-DO '4F', empty for every applet;
// Hash-REF-DO 'C1', empty for every app) and AR-DO 'E3' (APDU-AR-DO 'D0',
// then NFC-AR-DO 'D1' when the rule has one), byte for byte as hal/se's
// encodeRule lays it out.
std::string encode(const SimCard::Rule& r) {
    std::string ar = tlv("\xD0", r.apdu) + (r.nfc.empty() ? "" : tlv("\xD1", r.nfc));
    return tlv("\xE2", tlv("\xE1", tlv("\x4F", r.aid) + tlv("\xC1", r.app)) + tlv("\xE3", ar));
}

// A PKCS#15 Path: SEQUENCE { path OCTET STRING }, file IDs from the
// PKCS#15 application.
std::string arf_path(std::string_view fids) { return tlv("\x30", tlv("\x04", fids)); }

// An ARF Condition (SEAC v1.1 §7.1.7) for r's app (none: every app): with
// no AccessRules for APDUs always and no NFC rule, as SEAC v1.0's cards
// have it; else its APDU permission or filters, then its NFC rule.
std::string arf_condition(const SimCard::Rule& r) {
    std::string out = r.app.empty() ? "" : tlv("\x04", r.app);
    if (r.apdu == "\x01"sv && r.nfc.empty()) return tlv("\x30", out);
    std::string apdu, filters;
    if (r.apdu.size() == 1) {
        apdu = tlv("\x80", r.apdu);
    } else {
        for (size_t i = 0; i + 8 <= r.apdu.size(); i += 8) filters += tlv("\x04", std::string_view(r.apdu).substr(i, 8));
        apdu = tlv("\xA1", filters);
    }
    std::string access = tlv("\xA0", apdu) + (r.nfc.empty() ? "" : tlv("\xA1", tlv("\x80", r.nfc)));
    return tlv("\x30", out + tlv("\xA0", access));
}

// b is one REF-AR-DO, whole: tag 'E2' and the length of what follows.
bool one_rule(std::string_view b) {
    if (b.size() < 2 || at(b, 0) != 0xE2) return false;
    size_t n = at(b, 1), head = 2;
    if (n == 0x81 || n == 0x82) {
        head += n - 0x80;
        if (b.size() < head) return false;
        n = n == 0x81 ? at(b, 2) : static_cast<size_t>(at(b, 2)) << 8 | at(b, 3);
    } else if (n > 0x7F) {
        return false;
    }
    return b.size() == head + n;
}

// Holds the card's file's lock while it lives: the flock of the file's
// directory, made 0700 if missing as nfcd makes it (a phone's image makes
// it for both at boot). None without a file.
class CardLock {
public:
    explicit CardLock(const std::string& file) {
        if (file.empty()) return;
        std::filesystem::path dir = std::filesystem::path(file).parent_path();
        if (dir.empty()) dir = ".";
        std::error_code ec;
        std::filesystem::create_directories(dir.parent_path(), ec);
        (void)::mkdir(dir.c_str(), 0700);
        fd_ = ::open(dir.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC);
        while (fd_ >= 0 && ::flock(fd_, LOCK_EX) != 0 && errno == EINTR) {
        }
    }
    ~CardLock() {
        if (fd_ >= 0) ::close(fd_);
    }
    CardLock(const CardLock&) = delete;
    CardLock& operator=(const CardLock&) = delete;

private:
    int fd_ = -1;
};

}  // namespace

unsigned char with_channel(unsigned char cla, int n) {
    if (n < 4) return static_cast<unsigned char>((cla & 0x9C) | n);
    return static_cast<unsigned char>((cla & 0x90) | 0x40 | (n - 4));
}

int channel_of(unsigned char cla) { return cla & 0x40 ? 4 + (cla & 0x0F) : cla & 0x03; }

bool channel_command(std::string_view apdu) {
    return apdu.size() >= 4 && (at(apdu, 1) == 0x70 || (at(apdu, 1) == 0xA4 && at(apdu, 2) == 0x04));
}

std::expected<UiccOpened, std::string> SimCard::open(std::string_view aid) {
    bool there = aid.empty() || (aid == kAramAid && aram_) || (aid == arf_aid_ && arf_ && arf_df_.empty());
    if (!there) {
        CardLock lock(file_);
        load();
        there = purses_.contains(std::string(aid));
    }
    if (!there) return std::unexpected(kUiccNoApplet);
    for (int n = 1; n <= kChannels; ++n)
        if (open_[n].empty()) {
            open_[n] = std::string(aid.empty() ? kMf : aid);
            rest_[n].clear();
            ef_[n].clear();
            in_df_[n] = false;
            return UiccOpened{n, std::string(kOk)};
        }
    return std::unexpected(kUiccNoChannel);
}

std::expected<std::string, std::string> SimCard::transmit(int number, std::string_view apdu) {
    if (number < 1 || number > kChannels || open_[number].empty() || apdu.size() < 4 || channel_of(at(apdu, 0)) != number)
        return std::unexpected(kUiccClosed);
    if (open_[number] == kMf) return mf(number, apdu);
    if (open_[number] == kAramAid) return aram(number, apdu);
    if (open_[number] == arf_aid_) return pkcs15(number, apdu);
    return purse(open_[number], apdu);
}

std::expected<std::vector<std::string>, std::string> SimCard::dir() const {
    if (!ef_dir_) return std::unexpected(kUiccNoDir);
    auto app = [](std::string_view aid, std::string_view label, std::string_view df = {}) {
        return tlv("\x61", tlv("\x4F", aid) + tlv("\x50", label) + (df.empty() ? "" : tlv("\x51", std::string(kMf) + std::string(df))));
    };
    std::vector<std::string> records{app(kSimUsimAid, "USIM")};
    if (arf_) records.push_back(app(arf_aid_, "PKCS#15", arf_df_));
    records.emplace_back();
    for (auto& r : records) r.resize(kDirRecord, '\xFF');
    return records;
}

std::expected<std::vector<std::string>, std::string> SimCard::ecc() const {
    if (!ecc_) return std::unexpected(kUiccNoEcc);
    return *ecc_;
}

void SimCard::close(int number) {
    if (number >= 1 && number <= kChannels) open_[number].clear(), rest_[number].clear(), ef_[number].clear(), in_df_[number] = false;
}

void SimCard::set_arf_rules(std::vector<Rule> rules) {
    if (rules == arf_rules_) return;
    arf_rules_ = std::move(rules);
    arf_refresh_ = arf_refresh_ < kMaxRefresh ? arf_refresh_ + 1 : 0;
}

std::map<std::string, std::string> SimCard::arf_files() const {
    std::map<std::string, std::string> files;
    files["\x50\x31"] = tlv("\xA7", arf_path("\x52\x07"));
    files["\x52\x07"] = tlv("\xA1", tlv("\x30", "") + tlv("\x30", tlv("\x0C", "GP SE Acc Ctl")) +
                                        tlv("\xA1", tlv("\x30", tlv("\x06", kAcMainOid) + arf_path("\x42\x00"sv))));
    std::string tag = u32(static_cast<int>(arf_refresh_ >> 32)) + u32(static_cast<int>(arf_refresh_ & 0xFFFFFFFF));
    files["\x42\x00"s] = tlv("\x30", tlv("\x04", tag) + arf_path("\x43\x00"sv));
    std::vector<std::string> aids;
    for (const auto& r : arf_rules_)
        if (std::ranges::find(aids, r.aid) == aids.end()) aids.push_back(r.aid);
    std::ranges::stable_partition(aids, [](const std::string& a) { return !a.empty(); });
    std::string rules;
    std::map<std::string, std::string> fids;
    for (const auto& aid : aids) {
        std::string conditions;
        const Rule* last = nullptr;
        int n = 0;
        for (const auto& r : arf_rules_) {
            if (r.aid != aid) continue;
            conditions += arf_condition(r);
            last = &r;
            ++n;
        }
        if (n == 1 && last->app.empty() && last->apdu == "\x00"sv && last->nfc != "\x01"sv) conditions.clear();
        auto [it, fresh] = fids.try_emplace(conditions, std::string{'\x43', static_cast<char>(0x10 + fids.size())});
        if (fresh) files[it->second] = conditions;
        rules += tlv("\x30", (aid.empty() ? tlv("\x82", "") : tlv("\xA0", tlv("\x04", aid))) + arf_path(it->second));
    }
    files["\x43\x00"s] = rules;
    for (auto& [fid, b] : files) b.resize(std::max<size_t>(16, (b.size() + 15) / 16 * 16), '\xFF');
    return files;
}

// The PKCS#15 application's files (arf_files), no DF below it: SELECT by
// file ID (P1 '00'; P2 '04' answers the FCP, '0C' nothing; Le or none)
// and READ BINARY of the file selected, an answer short of Le ending
// '6282'.
std::string SimCard::pkcs15(int number, std::string_view apdu) {
    if ((at(apdu, 0) & 0x80) != 0) return std::string(kNoCla);
    auto files = arf_files();
    if (at(apdu, 1) == 0xA4) {
        if (at(apdu, 2) != 0x00 || (at(apdu, 3) != 0x04 && at(apdu, 3) != 0x0C)) return std::string(kWrongP1P2);
        if (apdu.size() < 7 || apdu.size() > 8 || at(apdu, 4) != 2) return std::string(kWrongLength);
        std::string fid(apdu.substr(5, 2));
        auto it = files.find(fid);
        if (it == files.end()) return std::string(kNotFound);
        ef_[number] = fid;
        if (at(apdu, 3) == 0x0C) return std::string(kOk);
        size_t n = it->second.size();
        std::string size{static_cast<char>(n >> 8), static_cast<char>(n & 0xFF)};
        return tlv("\x62", tlv("\x82", "\x41\x21"sv) + tlv("\x83", fid) + tlv("\x80", size)) + std::string(kOk);
    }
    if (at(apdu, 1) != 0xB0) return std::string(kNoIns);
    if (apdu.size() != 5) return std::string(kWrongLength);
    if (at(apdu, 2) & 0x80) return std::string(kWrongP1P2);
    auto it = files.find(ef_[number]);
    if (it == files.end()) return std::string(kNoCurrentEf);
    size_t off = static_cast<size_t>(at(apdu, 2)) << 8 | at(apdu, 3), le = at(apdu, 4) ? at(apdu, 4) : 256;
    if (off >= it->second.size()) return std::string(kWrongOffset);
    std::string out = it->second.substr(off, le);
    return out + std::string(out.size() < le ? kEndOfFile : kOk);
}

// A channel to no applet: SELECT by file ID (P1 '00') of the MF from
// anywhere and, from the MF, of the PKCS#15 application's DF (P2 '04'
// answers a DF's FCP, '0C' nothing); in that DF everything else is as on
// a channel to the application (pkcs15). Any other file is not found.
std::string SimCard::mf(int number, std::string_view apdu) {
    if ((at(apdu, 0) & 0x80) != 0) return std::string(kNoCla);
    bool select = at(apdu, 1) == 0xA4 && at(apdu, 2) == 0x00 && apdu.size() >= 7 && apdu.size() <= 8 && at(apdu, 4) == 2;
    std::string_view fid = select ? apdu.substr(5, 2) : std::string_view{};
    bool df = select && (fid == kMf || (!in_df_[number] && arf_ && !arf_df_.empty() && fid == arf_df_));
    if (!df && in_df_[number]) return pkcs15(number, apdu);
    if (!df) return std::string(select ? kNotFound : at(apdu, 1) == 0xB0 ? kNoCurrentEf : at(apdu, 1) == 0xA4 ? kWrongP1P2 : kNoIns);
    if (at(apdu, 3) != 0x04 && at(apdu, 3) != 0x0C) return std::string(kWrongP1P2);
    in_df_[number] = fid != kMf;
    ef_[number].clear();
    if (at(apdu, 3) == 0x0C) return std::string(kOk);
    return tlv("\x62", tlv("\x82", "\x78\x21"sv) + tlv("\x83", fid)) + std::string(kOk);
}

void SimCard::reset() {
    for (int n = 1; n <= kChannels; ++n) close(n);
}

int SimCard::open_channels() const {
    return static_cast<int>(std::ranges::count_if(open_, [](const std::string& a) { return !a.empty(); }));
}

std::expected<void, std::string> SimCard::issue_rules(const std::vector<Rule>& rules) {
    std::vector<std::string> stored;
    for (auto it = rules.begin(); it != rules.end(); ++it) {
        auto same = std::ranges::find_if(rules.begin(), it, [&](const Rule& o) { return o.aid == it->aid && o.app == it->app; });
        if (same == it) stored.push_back(encode(*it));
        else if (encode(*same) != encode(*it)) return std::unexpected("rules: two for one applet and app that differ");
    }
    CardLock lock(file_);
    load();
    if (locked_) return std::unexpected("rules: the card's file not written");
    if (stored == rules_) return {};
    rules_ = std::move(stored);
    refresh_ = refresh_ < kMaxRefresh ? refresh_ + 1 : 0;
    if (file_.empty()) return {};
    json::Array hex;
    for (const auto& r : rules_) hex.push_back(upper_hex(r));
    json::Object image = image_.is_object() ? std::get<json::Object>(image_) : json::Object{};
    image["aram"] = json::Object{{"rules", std::move(hex)}, {"refresh", refresh_}};
    image_ = std::move(image);
    if (store()) return {};
    load();
    return std::unexpected("rules: the card's file not written");
}

std::string SimCard::all_rules() {
    CardLock lock(file_);
    load();
    std::string all;
    for (const auto& r : rules_) all += r;
    return tlv("\xFF\x40", all);
}

std::string SimCard::aram(int number, std::string_view apdu) {
    if ((at(apdu, 0) & 0x80) == 0) return std::string(kNoCla);
    if (at(apdu, 1) != 0xCA) return std::string(kNoIns);
    unsigned p1p2 = at(apdu, 2) << 8 | at(apdu, 3);
    std::string out;
    if (p1p2 == 0xDF20) {
        CardLock lock(file_);
        load();
        return tlv("\xDF\x20", u32(static_cast<int>(refresh_ >> 32)) + u32(static_cast<int>(refresh_ & 0xFFFFFFFF))) + std::string(kOk);
    }
    if (p1p2 == 0xFF40) {
        rest_[number] = all_rules();
    } else if (p1p2 != 0xFF60 || rest_[number].empty()) {
        return std::string(p1p2 == 0xFF60 ? kNoData : kWrongP1P2);
    }
    size_t n = std::min(kChunk, rest_[number].size());
    out = rest_[number].substr(0, n);
    rest_[number].erase(0, n);
    return out + std::string(kOk);
}

// A purse taken out (through nfcd) while its channel was open is not
// found; a top-up its file did not take is a memory failure, the balance
// as it was.
std::string SimCard::purse(const std::string& aid, std::string_view apdu) {
    if ((at(apdu, 0) & 0x80) == 0 || apdu.size() < 5) return std::string(kNoCla);
    CardLock lock(file_);
    load();
    auto it = purses_.find(aid);
    if (it == purses_.end()) return std::string(kNotFound);
    switch (at(apdu, 1)) {
    case 0x5C:
        if (at(apdu, 2) != 0x00 || at(apdu, 3) != 0x02) return std::string(kWrongP1P2);
        break;
    case 0x52: {
        if (apdu.size() < 9 || at(apdu, 4) != 4) return std::string(kWrongLength);
        long long cents = static_cast<long long>(at(apdu, 5)) << 24 | at(apdu, 6) << 16 | at(apdu, 7) << 8 | at(apdu, 8);
        if (it->second + cents > 0x7FFFFFFF) return std::string(kWrongP1P2);
        it->second += static_cast<int>(cents);
        if (!store()) {
            it->second -= static_cast<int>(cents);
            return std::string(kMemory);
        }
        break;
    }
    case 0x54:
        return std::string(kSecurity);
    default:
        return std::string(kNoIns);
    }
    return u32(it->second) + std::string(kOk);
}

int SimCard::balance() {
    CardLock lock(file_);
    load();
    auto it = purses_.find(std::string(kSimPurseAid));
    return it == purses_.end() ? -1 : it->second;
}

bool SimCard::set_balance(int cents) {
    CardLock lock(file_);
    load();
    if (locked_) return false;
    purses_[std::string(kSimPurseAid)] = cents;
    if (store()) return true;
    load();
    return false;
}

void SimCard::load() {
    if (file_.empty()) return;
    auto r = statefile::read(file_);
    locked_ = r.found == statefile::Found::kLocked;
    if (r.found == statefile::Found::kNone) {
        purses_ = {{std::string(kSimPurseAid), 0}};
        rules_.clear();
        refresh_ = 0;
        image_ = json::Value();
        return;
    }
    statefile::say(file_, r, locked_ ? "the SIM card's purses stay as they were, and nothing is written" : "the SIM card's purses stay as they were");
    if (r.found == statefile::Found::kDamaged || locked_) return;
    std::map<std::string, int> purses;
    if (const json::Value* applets = r.value.find("applets"); applets && applets->is_array())
        for (const auto& a : std::get<json::Array>(*applets)) {
            const json::Value* state = a.find("state");
            auto aid = from_hex(a.str("aid"), 16);
            auto cents = state ? json::integer(state->num("balance", -1), 0, 0x7FFFFFFF) : std::nullopt;
            if (a.str("kind") == "purse" && aid && aid->size() >= 5 && cents) purses[*aid] = static_cast<int>(*cents);
        }
    purses_ = std::move(purses);
    // An image without an ARA-M (none or null: an element's before it had
    // one) holds no rules, as hal/se's restore has it.
    auto none = [](const json::Value* v) { return !v || std::holds_alternative<std::nullptr_t>(*v); };
    std::vector<std::string> rules;
    std::optional<long long> refresh = 0;
    const json::Value* aram = r.value.find("aram");
    bool reads = none(aram);
    if (aram && aram->is_object()) {
        const json::Value* each = aram->find("rules");
        const json::Value* tag = aram->find("refresh");
        if (!none(tag)) refresh = std::holds_alternative<double>(*tag) ? json::integer(std::get<double>(*tag), 0, kMaxRefresh) : std::nullopt;
        reads = refresh && (none(each) || each->is_array());
        size_t all = 0;
        if (each && each->is_array())
            for (const auto& h : std::get<json::Array>(*each)) {
                auto rule = h.is_string() ? from_hex(std::get<std::string>(h), kMaxAllRules) : std::nullopt;
                all += rule ? rule->size() : 0;
                if (!rule || !one_rule(*rule) || all > kMaxAllRules) {
                    reads = false;
                    break;
                }
                rules.push_back(std::move(*rule));
            }
    }
    if (reads) {
        rules_ = std::move(rules);
        refresh_ = *refresh;
    } else {
        std::println(stderr, "phone-telephonyd: state: {}: the ARA-M's rules do not read; they stay as they were", file_);
    }
    image_ = std::move(r.value);
}

bool SimCard::store() {
    if (file_.empty()) return true;
    if (locked_) return false;
    json::Object image = image_.is_object() ? std::get<json::Object>(image_) : json::Object{};
    json::Array applets;
    std::set<std::string> kept;
    if (auto it = image.find("applets"); it != image.end() && it->second.is_array())
        for (json::Value a : std::get<json::Array>(it->second)) {
            auto aid = from_hex(a.str("aid"), 16);
            auto p = aid && a.is_object() && a.str("kind") == "purse" ? purses_.find(*aid) : purses_.end();
            if (p != purses_.end()) {
                std::get<json::Object>(a)["state"] = json::Object{{"balance", p->second}};
                kept.insert(p->first);
            }
            applets.push_back(std::move(a));
        }
    for (const auto& [aid, cents] : purses_) {
        if (kept.contains(aid)) continue;
        applets.push_back(json::Object{{"aid", upper_hex(aid)}, {"kind", "purse"}, {"state", json::Object{{"balance", cents}}}});
    }
    image["applets"] = std::move(applets);
    if (!statefile::write(file_, json::dump(image), kSimCardMode)) return false;
    image_ = std::move(image);
    return true;
}

}  // namespace tel
