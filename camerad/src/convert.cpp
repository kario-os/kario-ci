#include "convert.hpp"

#include <vector>

namespace cam {

namespace {

constexpr std::uint32_t fourcc(char a, char b, char c, char d) {
    return std::uint32_t(std::uint8_t(a)) | std::uint32_t(std::uint8_t(b)) << 8 |
           std::uint32_t(std::uint8_t(c)) << 16 | std::uint32_t(std::uint8_t(d)) << 24;
}

// Where red, green and blue are in a pixel.
struct Offsets {
    int r, g, b;
};

Offsets offsets(Layout l) {
    switch (l) {
    case Layout::RGB:
    case Layout::RGBX:
        return {0, 1, 2};
    case Layout::BGR:
    case Layout::BGRX:
        return {2, 1, 0};
    }
    return {0, 1, 2};
}

}  // namespace

std::optional<Layout> layout_of(std::uint32_t f) {
    if (f == fourcc('B', 'G', '2', '4'))
        return Layout::RGB;
    if (f == fourcc('R', 'G', '2', '4'))
        return Layout::BGR;
    if (f == fourcc('X', 'B', '2', '4') || f == fourcc('A', 'B', '2', '4'))
        return Layout::RGBX;
    if (f == fourcc('X', 'R', '2', '4') || f == fourcc('A', 'R', '2', '4'))
        return Layout::BGRX;
    return std::nullopt;
}

int bytes_per_pixel(Layout l) { return l == Layout::RGB || l == Layout::BGR ? 3 : 4; }

std::optional<Orient> orient_of_exif(int v) {
    switch (v) {
    case 1: return Orient{0, false};
    case 2: return Orient{0, true};
    case 3: return Orient{180, false};
    case 4: return Orient{180, true};
    case 5: return Orient{90, true};
    case 6: return Orient{270, false};
    case 7: return Orient{270, true};
    case 8: return Orient{90, false};
    }
    return std::nullopt;
}

Size upright(Size b, Orient o) { return o.degrees % 180 ? Size{b.h, b.w} : b; }
Size buffer_for(Size u, Orient o) { return o.degrees % 180 ? Size{u.h, u.w} : u; }

void to_rgb(const Image& src, Orient o, std::uint8_t* dst, int w, int h) {
    const Size n = upright({src.w, src.h}, o);
    if (n.w <= 0 || n.h <= 0 || w <= 0 || h <= 0)
        return;
    // The part of the upright picture that covers dst: all of one side,
    // the middle of the other.
    long vw = n.w, vh = n.h;
    if (long(w) * n.h > long(h) * n.w)
        vh = long(h) * n.w / w;
    else
        vw = long(w) * n.h / h;
    const long ox = (n.w - vw) / 2, oy = (n.h - vh) / 2;
    const int bpp = bytes_per_pixel(src.layout);
    // A buffer pixel's offset is a column's part plus a row's: each upright
    // coordinate moves along one axis of the buffer.
    auto at = [&](long u, long v) -> long {
        long x, y;
        switch (o.degrees) {
        case 90: x = n.h - 1 - v, y = u; break;
        case 180: x = n.w - 1 - u, y = n.h - 1 - v; break;
        case 270: x = v, y = n.w - 1 - u; break;
        default: x = u, y = v; break;
        }
        if (o.mirror)
            x = src.w - 1 - x;
        return y * src.stride + x * bpp;
    };
    std::vector<long> col(w), row(h);
    for (int dx = 0; dx < w; ++dx)
        col[dx] = at(ox + (2L * dx + 1) * vw / (2L * w), 0) - at(0, 0);
    for (int dy = 0; dy < h; ++dy)
        row[dy] = at(0, oy + (2L * dy + 1) * vh / (2L * h));
    const Offsets off = offsets(src.layout);
    for (int dy = 0; dy < h; ++dy) {
        const std::uint8_t* line = src.data + row[dy];
        std::uint8_t* out = dst + std::size_t(dy) * w * 3;
        for (int dx = 0; dx < w; ++dx) {
            const std::uint8_t* p = line + col[dx];
            out[0] = p[off.r];
            out[1] = p[off.g];
            out[2] = p[off.b];
            out += 3;
        }
    }
}

void yuv_to_rgb(const Yuv& src, Orient o, std::uint8_t* dst, int w, int h) {
    const Size n = upright({src.w, src.h}, o);
    if (n.w <= 0 || n.h <= 0 || w <= 0 || h <= 0)
        return;
    long vw = n.w, vh = n.h;
    if (long(w) * n.h > long(h) * n.w)
        vh = long(h) * n.w / w;
    else
        vw = long(w) * n.h / h;
    const long ox = (n.w - vw) / 2, oy = (n.h - vh) / 2;
    struct Point {
        long x, y;
    };
    auto at = [&](long u, long v) -> Point {
        long x, y;
        switch (o.degrees) {
        case 90: x = n.h - 1 - v, y = u; break;
        case 180: x = n.w - 1 - u, y = n.h - 1 - v; break;
        case 270: x = v, y = n.w - 1 - u; break;
        default: x = u, y = v; break;
        }
        if (o.mirror)
            x = src.w - 1 - x;
        return {x, y};
    };
    const Point base = at(0, 0);
    std::vector<Point> col(w), row(h);
    for (int dx = 0; dx < w; ++dx) {
        const Point p = at(ox + (2L * dx + 1) * vw / (2L * w), 0);
        col[dx] = {p.x - base.x, p.y - base.y};
    }
    for (int dy = 0; dy < h; ++dy)
        row[dy] = at(0, oy + (2L * dy + 1) * vh / (2L * h));
    const int cb = src.vu ? 1 : 0, cr = 1 - cb;
    auto clamp = [](long v) { return std::uint8_t(v < 0 ? 0 : v > 255 ? 255 : v); };
    for (int dy = 0; dy < h; ++dy) {
        std::uint8_t* out = dst + std::size_t(dy) * w * 3;
        for (int dx = 0; dx < w; ++dx) {
            const long x = col[dx].x + row[dy].x, y = col[dx].y + row[dy].y;
            const long l = src.y[y * src.stride + x];
            const std::uint8_t* c = src.uv + (y / 2) * src.uv_stride + (x / 2) * 2;
            const long u = c[cb] - 128, v = c[cr] - 128;
            // 1.402, 0.344136, 0.714136 and 1.772 in 16.16 fixed point.
            out[0] = clamp(l + ((91881 * v + 32768) >> 16));
            out[1] = clamp(l - ((22554 * u + 46802 * v + 32768) >> 16));
            out[2] = clamp(l + ((116130 * u + 32768) >> 16));
            out += 3;
        }
    }
}

std::uint64_t sharpness(const Image& src) {
    const int bpp = bytes_per_pixel(src.layout);
    const int g = offsets(src.layout).g;
    std::uint64_t sum = 0;
    for (int y = src.h / 3; y < 2 * src.h / 3; y += 2) {
        const std::uint8_t* p = src.data + std::size_t(y) * src.stride;
        for (int x = src.w / 3; x + 1 < 2 * src.w / 3; ++x) {
            const int d = int(p[(x + 1) * bpp + g]) - int(p[x * bpp + g]);
            sum += std::uint64_t(d * d);
        }
    }
    return sum;
}

}  // namespace cam
