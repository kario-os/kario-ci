// Reads what a modem says in text as phone-telephonyd does (tools/cfuzz):
// Sms.Timestamp and Time.GetNetworkTime's ISO 8601 times (mm::sms_time),
// the phone book's AT answers (cpbr_range, parse_cpbr with ucs2_decode,
// cscs_charset), the EF_ADN records the board's program prints
// (parse_adn, sim_book_reading), the IMS registration's (ims_reading)
// and ModemManager's /proc status (mm::catches). The input's first byte
// picks the reader (its low three
// bits) and how (the others); the rest is the modem's text, or for
// parse_adn the record's bytes, written as hex here. What is read is
// within what telephonyd promises: valid UTF-8 without NULs where the
// text was, numbers and indexes it accepts, times that name a real one.
// Built with KARIO_LIBFUZZER defined it is a libFuzzer target instead
// (make fuzz-libfuzzer).
#include <csignal>
#include <cstdint>
#include <cstdlib>
#include <format>
#include <iostream>
#include <iterator>
#include <string>
#include <string_view>
#include <vector>

#include "ims.hpp"
#include "mm_state.hpp"
#include "modem.hpp"

namespace {

// Whether s is UTF-8 as RFC 3629 has it: shortest forms, no surrogates,
// nothing past U+10FFFF.
bool utf8(std::string_view s) {
    for (size_t i = 0; i < s.size();) {
        auto c = static_cast<unsigned char>(s[i]);
        size_t n = c < 0x80 ? 1 : (c & 0xE0) == 0xC0 ? 2 : (c & 0xF0) == 0xE0 ? 3 : (c & 0xF8) == 0xF0 ? 4 : 0;
        if (!n || i + n > s.size()) return false;
        char32_t cp = n == 1 ? c : c & (0x7F >> n);
        for (size_t k = 1; k < n; ++k) {
            auto d = static_cast<unsigned char>(s[i + k]);
            if ((d & 0xC0) != 0x80) return false;
            cp = cp << 6 | (d & 0x3F);
        }
        constexpr char32_t least[] = {0, 0, 0x80, 0x800, 0x10000};
        if (cp < least[n] || cp > 0x10FFFF || (cp >= 0xD800 && cp <= 0xDFFF)) return false;
        i += n;
    }
    return true;
}

// s in quotes, every byte but printable ASCII as \\xNN.
std::string shown(std::string_view s) {
    std::string out = "\"";
    for (unsigned char c : s) {
        if (c >= 0x20 && c < 0x7F && c != '"' && c != '\\') out += static_cast<char>(c);
        else out += std::format("\\x{:02x}", c);
    }
    return out + "\"";
}

bool sim_number(std::string_view n) {
    if (n.empty() || n.size() > 40) return false;
    for (size_t i = 0; i < n.size(); ++i)
        if (!((n[i] >= '0' && n[i] <= '9') || n[i] == '*' || n[i] == '#' || (n[i] == '+' && i == 0))) return false;
    return true;
}

// UTF-8 back to UTF-16BE as upper-case hex, as a modem sends it.
std::string ucs2_hex(std::string_view s) {
    std::string out;
    auto unit = [&](char32_t u) { out += std::format("{:04X}", static_cast<unsigned>(u)); };
    for (size_t i = 0; i < s.size();) {
        auto c = static_cast<unsigned char>(s[i]);
        size_t n = c < 0x80 ? 1 : c < 0xE0 ? 2 : c < 0xF0 ? 3 : 4;
        char32_t cp = n == 1 ? c : c & (0x7F >> n);
        for (size_t k = 1; k < n; ++k) cp = cp << 6 | (static_cast<unsigned char>(s[i + k]) & 0x3F);
        if (cp >= 0x10000) {
            unit(0xD800 + ((cp - 0x10000) >> 10));
            unit(0xDC00 + ((cp - 0x10000) & 0x3FF));
        } else {
            unit(cp);
        }
        i += n;
    }
    return out;
}

std::string upper(std::string_view s) {
    std::string out(s);
    for (char& c : out)
        if (c >= 'a' && c <= 'z') c = static_cast<char>(c - 'a' + 'A');
    return out;
}

// What is wrong with a contact read from the SIM, "" if nothing is.
// `text`: whether its name must be UTF-8 without NULs (what it was read from was).
std::string check_contact(const tel::SimContact& c, bool text) {
    if (c.index < 1) return std::format("contact index {}", c.index);
    if (!sim_number(c.number)) return std::format("contact {}: number {}", c.index, shown(c.number));
    if (text && (!utf8(c.name) || c.name.contains('\0'))) return std::format("contact {}: name {} is not UTF-8 text", c.index, shown(c.name));
    return "";
}

std::string check_time(std::string_view s) {
    constexpr long long a = 1000000007, b = -3;
    long long t = tel::mm::sms_time(s, a), u = tel::mm::sms_time(s, b);
    if (t == a && u == b) return "";
    if (t != u) return std::format("sms_time {}: {} with one fallback, {} with the other", shown(s), t, u);
    // 19 characters YYYY-MM-DDTHH:MM:SS, each field a real one.
    auto field = [&](size_t at, int lo, int hi) {
        int v = 0;
        for (size_t i = at; i < at + (at ? 2 : 4); ++i) {
            if (s[i] < '0' || s[i] > '9') return false;
            v = v * 10 + (s[i] - '0');
        }
        return v >= lo && v <= hi;
    };
    if (s.size() < 19 || !field(0, 0, 9999) || !field(5, 1, 12) || !field(8, 1, 31) || !field(11, 0, 23) || !field(14, 0, 59) ||
        !field(17, 0, 60))
        return std::format("sms_time {}: read as {}, but it names no time", shown(s), t);
    // Then a fraction, and Z or an offset of at most 23:59.
    size_t i = 19;
    if (i < s.size() && s[i] == '.')
        for (++i; i < s.size() && s[i] >= '0' && s[i] <= '9'; ++i) {}
    if (i < s.size() && (s[i] == '+' || s[i] == '-')) {
        size_t m = i + 3 < s.size() && s[i + 3] == ':' ? i + 4 : i + 3;
        if (i + 3 > s.size() || !field(i + 1, 0, 23) || (m < s.size() && (m + 2 > s.size() || !field(m, 0, 59))))
            return std::format("sms_time {}: read as {}, but its offset is none", shown(s), t);
    }
    return "";
}

// serve says what went wrong, "" if nothing did.
std::string serve(std::string_view input) {
    if (input.empty()) return "";
    auto how = static_cast<unsigned char>(input[0]);
    std::string_view s = input.substr(1);
    bool text = utf8(s) && !s.contains('\0');
    std::string fault;
    switch (how & 7) {
    case 0: return check_time(s);
    case 1:
        if (auto r = tel::cpbr_range(s); r && !(r->first >= 1 && r->first <= r->second && r->second <= 2000))
            return std::format("cpbr_range {}: {}-{}", shown(s), r->first, r->second);
        return "";
    case 2: {
        size_t lines = 0;
        for (size_t at = s.find("+CPBR:"); at != std::string_view::npos; at = s.find("+CPBR:", at + 1)) ++lines;
        auto book = tel::parse_cpbr(s, how & 8);
        if (book.size() > lines) return std::format("parse_cpbr: {} contacts from {} lines", book.size(), lines);
        for (const auto& c : book)
            if (fault = check_contact(c, text); !fault.empty()) return "parse_cpbr: " + fault;
        return "";
    }
    case 3: {
        auto d = tel::ucs2_decode(s);
        if (!d) return "";
        if (!utf8(*d) || d->contains('\0')) return std::format("ucs2_decode {}: {} is not UTF-8 text", shown(s), shown(*d));
        if (ucs2_hex(*d) != upper(s)) return std::format("ucs2_decode {}: {}, which is {} again", shown(s), shown(*d), ucs2_hex(*d));
        return "";
    }
    case 4: {
        std::string cs = tel::cscs_charset(s);
        if (!cs.empty() && (cs.back() == '\r' || cs.back() == '\n' || cs.back() == ' '))
            return std::format("cscs_charset {}: {}", shown(s), shown(cs));
        if (text && !utf8(cs)) return std::format("cscs_charset {}: {} is not UTF-8", shown(s), shown(cs));
        return "";
    }
    case 5: {
        int index = 1 + (how >> 3);
        std::string hex = tel::to_hex(s);
        auto c = tel::parse_adn(index, hex);
        auto again = tel::parse_adn(index, upper(hex));
        if (c.has_value() != again.has_value() || (c && (c->name != again->name || c->number != again->number)))
            return std::format("parse_adn {}: upper-case hex reads otherwise", hex);
        if (c && c->index != index) return std::format("parse_adn {}: index {} for {}", hex, c->index, index);
        if (c && (fault = check_contact(*c, true), !fault.empty())) return std::format("parse_adn {}: {}", hex, fault);
        if (c && (c->name.ends_with(' '))) return std::format("parse_adn {}: name {} ends in a space", hex, shown(c->name));
        return "";
    }
    case 6: {
        auto book = tel::sim_book_reading(!(how & 8), s);
        if (!book) {
            if (book.error().empty() || book.error().contains('\n')) return std::format("sim_book_reading: why {}", shown(book.error()));
            return "";
        }
        for (const auto& c : *book)
            if (fault = check_contact(c, true); !fault.empty()) return "sim_book_reading: " + fault;
        return "";
    }
    default: {
        for (int sig = -1; sig <= 66; ++sig)
            if (tel::mm::catches(s, sig) && (sig < 1 || sig > 64)) return std::format("catches: signal {}", sig);
        auto ims = tel::ims_reading(!(how & 8), s);
        if (ims.state.empty() == ims.error.empty() || (!ims.state.empty() && !tel::valid_ims(ims.state)) || ims.error.contains('\n'))
            return std::format("ims_reading {}: state {}, why {}", shown(s), shown(ims.state), shown(ims.error));
        return "";
    }
    }
}

}  // namespace

#ifdef KARIO_LIBFUZZER
extern "C" int LLVMFuzzerTestOneInput(const uint8_t* data, size_t size) {
    if (auto fault = serve(std::string_view(reinterpret_cast<const char*>(data), size)); !fault.empty()) {
        std::cerr << fault << "\n";
        std::abort();
    }
    return 0;
}
#else
int main() {
    std::string input{std::istreambuf_iterator<char>(std::cin), std::istreambuf_iterator<char>()};
    if (auto fault = serve(input); !fault.empty()) {
        std::cerr << fault << "\n";
        return 3;
    }
}
#endif
