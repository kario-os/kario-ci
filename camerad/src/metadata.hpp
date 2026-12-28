// Android's camera metadata as a camera provider passes it (the byte[] of
// CameraMetadata): system/media's camera_metadata_t, packed. A 48-byte
// header, 16-byte entries, then the data of entries longer than 4 bytes,
// each at a multiple of 8.
#pragma once

#include <cstdint>
#include <optional>
#include <span>
#include <vector>

namespace hal {

// The tags read or written here (camera_metadata_tags.h): section << 16
// | index.
namespace tag {
constexpr std::uint32_t control_capture_intent = 0x1000d;  // byte: 1 preview
constexpr std::uint32_t control_mode = 0x1000f;            // byte: 1 auto
constexpr std::uint32_t lens_facing = 0x80005;             // byte: 0 front, 1 back, 2 external
// int32[4n]: format, width, height, 0 output / 1 input
constexpr std::uint32_t scaler_stream_configurations = 0xd000a;
// int32: the degrees clockwise a picture is turned to be upright
constexpr std::uint32_t sensor_orientation = 0xe000e;
constexpr std::uint32_t sensor_timestamp = 0xe0010;  // int64
}  // namespace tag

enum class Type : std::uint8_t { Byte = 0, Int32 = 1, Float = 2, Int64 = 3, Double = 4, Rational = 5 };

class Metadata {
public:
    struct Entry {
        std::uint32_t tag;
        Type type;
        std::uint32_t count;
        std::vector<std::uint8_t> data;
    };

    // parse reads a packed buffer; nullopt for one that is malformed or
    // points outside itself.
    static std::optional<Metadata> parse(std::span<const std::uint8_t> b);
    std::vector<std::uint8_t> pack() const;

    void add_bytes(std::uint32_t tag, std::vector<std::uint8_t> v);
    void add_ints(std::uint32_t tag, const std::vector<std::int32_t>& v);
    void add_long(std::uint32_t tag, std::int64_t v);

    const Entry* find(std::uint32_t tag) const;
    // integer is the first value of a byte, int32 or int64 entry.
    std::optional<std::int64_t> integer(std::uint32_t tag) const;
    std::vector<std::int32_t> ints(std::uint32_t tag) const;
    const std::vector<Entry>& entries() const { return entries_; }

private:
    std::vector<Entry> entries_;
};

}  // namespace hal
