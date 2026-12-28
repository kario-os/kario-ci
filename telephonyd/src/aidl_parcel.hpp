// Android's Parcel as the stable AIDL HALs write it (libbinder_ndk, the
// NDK backend a vendor's VINTF services are built with), for the radio
// HAL's arguments (radio.hpp). Every value is 4-byte aligned and
// little-endian: int, boolean, byte and an enum backed by one of them as an
// int32, long as an int64; a String as UTF-16: its length in code units
// (-1 for null), the units and a zero unit, padded; a parcelable as int32 1
// (0: null), then int32 size, counted from that int32 to its end, and its
// fields in order, so a reader stops at the size, takes the fields a newer
// version leaves out as their defaults and skips those it appended; an
// array as int32 count (-1 for null), then the elements, each parcelable
// one with its own 1. The interface token before the arguments is the
// radio relay's (radio.hpp), not part of these bytes.
#pragma once

#include <cstddef>
#include <cstdint>
#include <string>
#include <string_view>

namespace tel::aidl {

class Writer {
public:
    void i32(std::int32_t v);
    void i64(std::int64_t v);
    void boolean(bool v) { i32(v ? 1 : 0); }
    // UTF-8 in (a byte that is not UTF-8 as U+FFFD), UTF-16 out.
    void str(std::string_view utf8);
    // A parcelable: begin writes its 1 and a size end() fills in.
    size_t begin();
    void end(size_t at);
    const std::string& data() const { return buf_; }

private:
    std::string buf_;
};

// Reads what a Writer (or the HAL) wrote. A read past the end, or a value
// that cannot be what it says, fails the reader for good: every read after
// gives 0 or "", and ok() says so.
class Reader {
public:
    explicit Reader(std::string_view data) : data_(data) {}
    std::int32_t i32();
    std::int64_t i64();
    bool boolean() { return i32() != 0; }
    // UTF-8 (an unpaired surrogate as U+FFFD); null as "".
    std::string str();
    // A parcelable that may not be null: where it ends. Its fields are read
    // while more(end); done(end) skips what is left of it.
    size_t begin();
    bool more(size_t end) const { return ok_ && pos_ < end; }
    void done(size_t end);
    // A parcelable not read at all.
    void skip();
    // An array's count, null as 0; fails beyond what the rest of the bytes
    // could hold at least_bytes an element.
    std::int32_t count(size_t least_bytes);
    bool ok() const { return ok_; }
    // Everything read and nothing left.
    bool finished() const { return ok_ && pos_ == data_.size(); }

private:
    bool take(size_t n);
    std::string_view data_;
    size_t pos_ = 0;
    bool ok_ = true;
};

}  // namespace tel::aidl
