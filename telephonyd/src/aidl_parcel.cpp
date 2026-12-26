#include "aidl_parcel.hpp"

namespace tel::aidl {

namespace {

constexpr char32_t kReplacement = 0xFFFD;

size_t padded(size_t n) {
    return (n + 3) & ~size_t{3};
}

// The next code point of s from at, U+FFFD for a byte that does not start
// a well-formed UTF-8 sequence (overlong, a surrogate, past U+10FFFF).
char32_t next_utf8(std::string_view s, size_t& at) {
    auto b = [&](size_t i) { return static_cast<unsigned char>(s[i]); };
    unsigned char c = b(at);
    if (c < 0x80) {
        ++at;
        return c;
    }
    size_t n = c >= 0xC2 && c <= 0xDF ? 1 : c >= 0xE0 && c <= 0xEF ? 2 : c >= 0xF0 && c <= 0xF4 ? 3 : 0;
    if (n == 0 || n >= s.size() - at) {
        ++at;
        return kReplacement;
    }
    char32_t cp = c & (0x3F >> n);
    for (size_t i = 1; i <= n; ++i) {
        if ((b(at + i) & 0xC0) != 0x80) {
            ++at;
            return kReplacement;
        }
        cp = (cp << 6) | (b(at + i) & 0x3F);
    }
    static constexpr char32_t least[] = {0, 0x80, 0x800, 0x10000};
    if (cp < least[n] || cp > 0x10FFFF || (cp >= 0xD800 && cp <= 0xDFFF)) {
        ++at;
        return kReplacement;
    }
    at += n + 1;
    return cp;
}

void put_utf8(std::string& out, char32_t cp) {
    if (cp < 0x80) {
        out += static_cast<char>(cp);
    } else if (cp < 0x800) {
        out += static_cast<char>(0xC0 | (cp >> 6));
        out += static_cast<char>(0x80 | (cp & 0x3F));
    } else if (cp < 0x10000) {
        out += static_cast<char>(0xE0 | (cp >> 12));
        out += static_cast<char>(0x80 | ((cp >> 6) & 0x3F));
        out += static_cast<char>(0x80 | (cp & 0x3F));
    } else {
        out += static_cast<char>(0xF0 | (cp >> 18));
        out += static_cast<char>(0x80 | ((cp >> 12) & 0x3F));
        out += static_cast<char>(0x80 | ((cp >> 6) & 0x3F));
        out += static_cast<char>(0x80 | (cp & 0x3F));
    }
}

void put_le(std::string& out, std::uint64_t v, int bytes) {
    for (int i = 0; i < bytes; ++i) out += static_cast<char>((v >> (8 * i)) & 0xFF);
}

std::uint64_t get_le(std::string_view s, size_t at, int bytes) {
    std::uint64_t v = 0;
    for (int i = 0; i < bytes; ++i) v |= std::uint64_t{static_cast<unsigned char>(s[at + i])} << (8 * i);
    return v;
}

}  // namespace

void Writer::i32(std::int32_t v) {
    put_le(buf_, static_cast<std::uint32_t>(v), 4);
}

void Writer::i64(std::int64_t v) {
    put_le(buf_, static_cast<std::uint64_t>(v), 8);
}

void Writer::str(std::string_view utf8) {
    std::u16string units;
    for (size_t at = 0; at < utf8.size();) {
        char32_t cp = next_utf8(utf8, at);
        if (cp >= 0x10000) {
            cp -= 0x10000;
            units += static_cast<char16_t>(0xD800 + (cp >> 10));
            units += static_cast<char16_t>(0xDC00 + (cp & 0x3FF));
        } else {
            units += static_cast<char16_t>(cp);
        }
    }
    i32(static_cast<std::int32_t>(units.size()));
    size_t start = buf_.size();
    for (char16_t u : units) put_le(buf_, u, 2);
    put_le(buf_, 0, 2);
    buf_.resize(start + padded(buf_.size() - start), '\0');
}

size_t Writer::begin() {
    i32(1);
    size_t at = buf_.size();
    i32(0);
    return at;
}

void Writer::end(size_t at) {
    auto size = static_cast<std::uint32_t>(buf_.size() - at);
    for (int i = 0; i < 4; ++i) buf_[at + i] = static_cast<char>((size >> (8 * i)) & 0xFF);
}

bool Reader::take(size_t n) {
    if (!ok_ || n > data_.size() - pos_) {
        ok_ = false;
        return false;
    }
    return true;
}

std::int32_t Reader::i32() {
    if (!take(4)) return 0;
    auto v = static_cast<std::int32_t>(static_cast<std::uint32_t>(get_le(data_, pos_, 4)));
    pos_ += 4;
    return v;
}

std::int64_t Reader::i64() {
    if (!take(8)) return 0;
    auto v = static_cast<std::int64_t>(get_le(data_, pos_, 8));
    pos_ += 8;
    return v;
}

std::string Reader::str() {
    std::int32_t n = i32();
    if (!ok_ || n == -1) return "";
    if (n < 0 || static_cast<size_t>(n) > (data_.size() - pos_) / 2 || !take(padded((static_cast<size_t>(n) + 1) * 2))) {
        ok_ = false;
        return "";
    }
    auto unit = [&](size_t i) { return static_cast<char16_t>(get_le(data_, pos_ + 2 * i, 2)); };
    if (unit(static_cast<size_t>(n)) != 0) {
        ok_ = false;
        return "";
    }
    std::string out;
    for (size_t i = 0; i < static_cast<size_t>(n); ++i) {
        char32_t u = unit(i);
        if (u >= 0xD800 && u <= 0xDBFF && i + 1 < static_cast<size_t>(n) && unit(i + 1) >= 0xDC00 && unit(i + 1) <= 0xDFFF) {
            put_utf8(out, 0x10000 + ((u - 0xD800) << 10) + (unit(i + 1) - 0xDC00));
            ++i;
        } else {
            put_utf8(out, u >= 0xD800 && u <= 0xDFFF ? kReplacement : u);
        }
    }
    pos_ += padded((static_cast<size_t>(n) + 1) * 2);
    return out;
}

size_t Reader::begin() {
    if (i32() != 1) ok_ = false;
    size_t start = pos_;
    std::int32_t size = i32();
    if (!ok_ || size < 4 || static_cast<size_t>(size) > data_.size() - start) {
        ok_ = false;
        return pos_;
    }
    return start + static_cast<size_t>(size);
}

void Reader::done(size_t end) {
    if (!ok_) return;
    if (pos_ > end) {
        ok_ = false;
        return;
    }
    pos_ = end;
}

void Reader::skip() {
    done(begin());
}

std::int32_t Reader::count(size_t least_bytes) {
    std::int32_t n = i32();
    if (!ok_ || n == -1) return 0;
    if (n < 0 || static_cast<size_t>(n) > (data_.size() - pos_) / (least_bytes ? least_bytes : 1)) {
        ok_ = false;
        return 0;
    }
    return n;
}

}  // namespace tel::aidl
