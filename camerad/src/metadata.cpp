#include "metadata.hpp"

#include <algorithm>
#include <cstring>

namespace hal {

namespace {

constexpr std::size_t header_size = 48, entry_size = 16;
constexpr std::uint32_t version = 1;
constexpr std::uint64_t no_vendor = ~std::uint64_t(0);

constexpr std::size_t type_size(Type t) {
    switch (t) {
    case Type::Byte: return 1;
    case Type::Int32:
    case Type::Float: return 4;
    case Type::Int64:
    case Type::Double:
    case Type::Rational: return 8;
    }
    return 0;
}

constexpr std::size_t align8(std::size_t n) { return (n + 7) & ~std::size_t(7); }

std::uint32_t u32(const std::uint8_t* p) {
    std::uint32_t v;
    std::memcpy(&v, p, 4);
    return v;
}

void put32(std::uint8_t* p, std::uint32_t v) { std::memcpy(p, &v, 4); }

}  // namespace

std::optional<Metadata> Metadata::parse(std::span<const std::uint8_t> b) {
    if (b.size() < header_size)
        return std::nullopt;
    const std::uint32_t size = u32(&b[0]), entry_count = u32(&b[12]), entry_capacity = u32(&b[16]),
                        entries_start = u32(&b[20]), data_count = u32(&b[24]), data_capacity = u32(&b[28]),
                        data_start = u32(&b[32]);
    if (size < header_size || size > b.size() || u32(&b[4]) != version || entry_count > entry_capacity ||
        data_count > data_capacity || entries_start < header_size || entries_start % 4 || data_start % 8 ||
        entries_start > size || entry_count > (size - entries_start) / entry_size || data_start > size ||
        data_count > size - data_start)
        return std::nullopt;
    Metadata m;
    for (std::uint32_t i = 0; i < entry_count; ++i) {
        const std::uint8_t* e = &b[entries_start + i * entry_size];
        const auto type = Type(e[12]);
        const std::size_t ts = type_size(type);
        const std::uint32_t count = u32(e + 4);
        if (ts == 0 || count > size / ts)
            return std::nullopt;
        const std::size_t n = count * ts;
        Entry out{u32(e), type, count, {}};
        if (n <= 4) {
            out.data.assign(e + 8, e + 8 + n);
        } else {
            const std::uint32_t off = u32(e + 8);
            if (off % 8 || off > data_count || n > data_count - off)
                return std::nullopt;
            const std::uint8_t* d = &b[data_start + off];
            out.data.assign(d, d + n);
        }
        m.entries_.push_back(std::move(out));
    }
    return m;
}

std::vector<std::uint8_t> Metadata::pack() const {
    std::size_t data = 0;
    for (const auto& e : entries_)
        if (e.data.size() > 4)
            data += align8(e.data.size());
    const std::size_t data_start = align8(header_size + entries_.size() * entry_size);
    std::vector<std::uint8_t> b(align8(data_start + data), 0);
    put32(&b[0], std::uint32_t(b.size()));
    put32(&b[4], version);
    put32(&b[12], std::uint32_t(entries_.size()));
    put32(&b[16], std::uint32_t(entries_.size()));
    put32(&b[20], std::uint32_t(header_size));
    put32(&b[24], std::uint32_t(data));
    put32(&b[28], std::uint32_t(data));
    put32(&b[32], std::uint32_t(data_start));
    std::memcpy(&b[40], &no_vendor, 8);
    std::size_t off = 0;
    for (std::size_t i = 0; i < entries_.size(); ++i) {
        const Entry& e = entries_[i];
        std::uint8_t* p = &b[header_size + i * entry_size];
        put32(p, e.tag);
        put32(p + 4, e.count);
        p[12] = std::uint8_t(e.type);
        if (e.data.size() <= 4) {
            std::copy(e.data.begin(), e.data.end(), p + 8);
        } else {
            put32(p + 8, std::uint32_t(off));
            std::copy(e.data.begin(), e.data.end(), &b[data_start + off]);
            off += align8(e.data.size());
        }
    }
    return b;
}

void Metadata::add_bytes(std::uint32_t tag, std::vector<std::uint8_t> v) {
    const auto n = std::uint32_t(v.size());
    entries_.push_back({tag, Type::Byte, n, std::move(v)});
}

void Metadata::add_ints(std::uint32_t tag, const std::vector<std::int32_t>& v) {
    std::vector<std::uint8_t> d(v.size() * 4);
    if (!d.empty())
        std::memcpy(d.data(), v.data(), d.size());
    entries_.push_back({tag, Type::Int32, std::uint32_t(v.size()), std::move(d)});
}

void Metadata::add_long(std::uint32_t tag, std::int64_t v) {
    std::vector<std::uint8_t> d(8);
    std::memcpy(d.data(), &v, 8);
    entries_.push_back({tag, Type::Int64, 1, std::move(d)});
}

const Metadata::Entry* Metadata::find(std::uint32_t tag) const {
    for (const auto& e : entries_)
        if (e.tag == tag)
            return &e;
    return nullptr;
}

std::optional<std::int64_t> Metadata::integer(std::uint32_t tag) const {
    const Entry* e = find(tag);
    if (!e || e->count == 0)
        return std::nullopt;
    switch (e->type) {
    case Type::Byte: return e->data[0];
    case Type::Int32: {
        std::int32_t v;
        std::memcpy(&v, e->data.data(), 4);
        return v;
    }
    case Type::Int64: {
        std::int64_t v;
        std::memcpy(&v, e->data.data(), 8);
        return v;
    }
    default: return std::nullopt;
    }
}

std::vector<std::int32_t> Metadata::ints(std::uint32_t tag) const {
    const Entry* e = find(tag);
    if (!e || e->type != Type::Int32)
        return {};
    std::vector<std::int32_t> v(e->count);
    if (!v.empty())
        std::memcpy(v.data(), e->data.data(), v.size() * 4);
    return v;
}

}  // namespace hal
