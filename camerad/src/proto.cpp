#include "proto.hpp"

#include <charconv>
#include <cstdio>

namespace cam {

std::string json_string(std::string_view s) {
    std::string out = "\"";
    for (unsigned char c : s) {
        switch (c) {
        case '"': out += "\\\""; break;
        case '\\': out += "\\\\"; break;
        case '\n': out += "\\n"; break;
        case '\r': out += "\\r"; break;
        case '\t': out += "\\t"; break;
        default:
            if (c < 0x20) {
                char buf[8];
                std::snprintf(buf, sizeof buf, "\\u%04x", c);
                out += buf;
            } else {
                out += char(c);
            }
        }
    }
    return out + "\"";
}

void Obj::key(std::string_view k) {
    if (!body_.empty())
        body_ += ",";
    body_ += json_string(k) + ":";
}

Obj& Obj::str(std::string_view k, std::string_view v) {
    key(k);
    body_ += json_string(v);
    return *this;
}

Obj& Obj::num(std::string_view k, long v) {
    key(k);
    body_ += std::to_string(v);
    return *this;
}

Obj& Obj::flag(std::string_view k, bool v) {
    key(k);
    body_ += v ? "true" : "false";
    return *this;
}

Obj& Obj::raw(std::string_view k, std::string_view json) {
    key(k);
    body_ += json;
    return *this;
}

std::optional<Size> parse_size(std::string_view s) {
    const auto x = s.find('x');
    if (x == std::string_view::npos)
        return std::nullopt;
    Size z;
    const auto a = std::from_chars(s.data(), s.data() + x, z.w);
    const auto b = std::from_chars(s.data() + x + 1, s.data() + s.size(), z.h);
    if (a.ec != std::errc() || a.ptr != s.data() + x || b.ec != std::errc() || b.ptr != s.data() + s.size() ||
        z.w <= 0 || z.h <= 0)
        return std::nullopt;
    return z;
}

std::vector<std::string> Lines::feed(std::string_view data) {
    std::vector<std::string> out;
    for (char c : data) {
        if (c == '\n') {
            if (!skipping_)
                out.push_back(part_);
            part_.clear();
            skipping_ = false;
            continue;
        }
        if (skipping_)
            continue;
        if (part_.size() >= max) {
            part_.clear();
            skipping_ = true;
            continue;
        }
        part_ += c;
    }
    return out;
}

}  // namespace cam
