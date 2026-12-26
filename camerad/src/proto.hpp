// What phone-camerad says to mediad: one JSON object a line on its socket
// (the first, the hello, carries the surface's memfd), and with --list one
// a camera on standard output. What it reads: one command a line.
#pragma once

#include <cstddef>
#include <optional>
#include <string>
#include <string_view>
#include <vector>

#include "convert.hpp"

namespace cam {

std::string json_string(std::string_view s);

// Obj writes a JSON object, its members in the order added.
class Obj {
public:
    Obj& str(std::string_view key, std::string_view value);
    Obj& num(std::string_view key, long value);
    Obj& flag(std::string_view key, bool value);
    Obj& raw(std::string_view key, std::string_view json);
    std::string json() const { return "{" + body_ + "}"; }
    std::string line() const { return json() + "\n"; }

private:
    void key(std::string_view k);
    std::string body_;
};

// parse_size reads "WxH".
std::optional<Size> parse_size(std::string_view s);

// Lines splits what arrives on the socket into lines; a line longer than
// max is dropped whole.
class Lines {
public:
    static constexpr std::size_t max = 256;
    std::vector<std::string> feed(std::string_view data);

private:
    std::string part_;
    bool skipping_ = false;
};

}  // namespace cam
