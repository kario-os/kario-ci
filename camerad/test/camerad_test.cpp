// Unit tests for phone-camerad's parts that need no camera: pixel layouts
// and orientations, the surface, focusing, finding the lens, the protocol.
// Run by `go test ./camerad` (and ctest).

#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <filesystem>
#include <fstream>
#include <print>
#include <string>
#include <vector>

#include <fcntl.h>
#include <sys/mman.h>
#include <unistd.h>

#include "convert.hpp"
#include "focus.hpp"
#include "lens.hpp"
#include "proto.hpp"
#include "surface.hpp"

static int failures = 0;

#define CHECK(cond)                                                                     \
    do {                                                                                \
        if (!(cond)) {                                                                  \
            std::println(stderr, "{}:{}: CHECK failed: {}", __FILE__, __LINE__, #cond); \
            ++failures;                                                                 \
        }                                                                               \
    } while (0)

namespace {

constexpr std::uint32_t fourcc(char a, char b, char c, char d) {
    return std::uint32_t(std::uint8_t(a)) | std::uint32_t(std::uint8_t(b)) << 8 |
           std::uint32_t(std::uint8_t(c)) << 16 | std::uint32_t(std::uint8_t(d)) << 24;
}

// An RGB picture, 3 bytes a pixel, rows packed.
struct Pic {
    int w, h;
    std::vector<std::uint8_t> px;
    const std::uint8_t* at(int x, int y) const { return &px[(std::size_t(y) * w + x) * 3]; }
};

Pic numbered(int w, int h) {
    Pic p{w, h, std::vector<std::uint8_t>(std::size_t(w) * h * 3)};
    for (int y = 0; y < h; ++y)
        for (int x = 0; x < w; ++x) {
            std::uint8_t* q = &p.px[(std::size_t(y) * w + x) * 3];
            q[0] = std::uint8_t(10 + x), q[1] = std::uint8_t(100 + y), q[2] = std::uint8_t(x * 16 + y);
        }
    return p;
}

// One quarter turn clockwise: the top-left corner goes to the top right.
Pic turn(const Pic& n) {
    Pic r{n.h, n.w, std::vector<std::uint8_t>(n.px.size())};
    for (int y = 0; y < r.h; ++y)
        for (int x = 0; x < r.w; ++x)
            std::memcpy(&r.px[(std::size_t(y) * r.w + x) * 3], n.at(y, n.h - 1 - x), 3);
    return r;
}

Pic mirror(const Pic& n) {
    Pic m = n;
    for (int y = 0; y < n.h; ++y)
        for (int x = 0; x < n.w; ++x)
            std::memcpy(&m.px[(std::size_t(y) * n.w + x) * 3], n.at(n.w - 1 - x, y), 3);
    return m;
}

// The buffer libcamera would hand over: p turned and mirrored as o says,
// in layout l, each row padded to stride bytes.
std::vector<std::uint8_t> buffer(Pic p, cam::Orient o, cam::Layout l, int stride, int& bw, int& bh) {
    for (int i = 0; i < o.degrees / 90; ++i)
        p = turn(p);
    if (o.mirror)
        p = mirror(p);
    bw = p.w, bh = p.h;
    const int bpp = cam::bytes_per_pixel(l);
    const bool bgr = l == cam::Layout::BGR || l == cam::Layout::BGRX;
    std::vector<std::uint8_t> b(std::size_t(stride) * p.h, 0xee);
    for (int y = 0; y < p.h; ++y)
        for (int x = 0; x < p.w; ++x) {
            const std::uint8_t* s = p.at(x, y);
            std::uint8_t* d = &b[std::size_t(y) * stride + x * bpp];
            d[0] = bgr ? s[2] : s[0], d[1] = s[1], d[2] = bgr ? s[0] : s[2];
        }
    return b;
}

void test_layouts() {
    CHECK(cam::layout_of(fourcc('B', 'G', '2', '4')) == cam::Layout::RGB);
    CHECK(cam::layout_of(fourcc('R', 'G', '2', '4')) == cam::Layout::BGR);
    CHECK(cam::layout_of(fourcc('X', 'B', '2', '4')) == cam::Layout::RGBX);
    CHECK(cam::layout_of(fourcc('A', 'B', '2', '4')) == cam::Layout::RGBX);
    CHECK(cam::layout_of(fourcc('X', 'R', '2', '4')) == cam::Layout::BGRX);
    CHECK(cam::layout_of(fourcc('A', 'R', '2', '4')) == cam::Layout::BGRX);
    CHECK(!cam::layout_of(fourcc('N', 'V', '1', '2')));
    CHECK(cam::bytes_per_pixel(cam::Layout::BGR) == 3 && cam::bytes_per_pixel(cam::Layout::RGBX) == 4);
}

void test_orientations() {
    // EXIF's numbers, libcamera's names: Rotate90 is 8, Rotate270 is 6.
    CHECK(cam::orient_of_exif(8)->degrees == 90 && !cam::orient_of_exif(8)->mirror);
    CHECK(cam::orient_of_exif(6)->degrees == 270 && !cam::orient_of_exif(6)->mirror);
    CHECK(cam::orient_of_exif(5)->degrees == 90 && cam::orient_of_exif(5)->mirror);
    CHECK(cam::orient_of_exif(2)->degrees == 0 && cam::orient_of_exif(2)->mirror);
    CHECK(!cam::orient_of_exif(0) && !cam::orient_of_exif(9));
    CHECK((cam::upright({1600, 1200}, {270, false}) == cam::Size{1200, 1600}));
    CHECK((cam::upright({1600, 1200}, {180, true}) == cam::Size{1600, 1200}));
    CHECK((cam::buffer_for({1200, 1600}, {90, false}) == cam::Size{1600, 1200}));

    // Rotate90: the upright picture turned a quarter clockwise, so a row
    // A B is a column with A on top; turned back it is A B again.
    const std::uint8_t col[] = {1, 2, 3, 4, 5, 6};
    std::uint8_t out[6] = {};
    cam::to_rgb({col, 1, 2, 3, cam::Layout::RGB}, {90, false}, out, 2, 1);
    CHECK(out[0] == 1 && out[3] == 4);
    cam::to_rgb({col, 1, 2, 3, cam::Layout::RGB}, {270, false}, out, 2, 1);
    CHECK(out[0] == 4 && out[3] == 1);

    const Pic up = numbered(5, 3);
    for (int exif = 1; exif <= 8; ++exif) {
        const cam::Orient o = *cam::orient_of_exif(exif);
        for (cam::Layout l : {cam::Layout::RGB, cam::Layout::BGR, cam::Layout::RGBX, cam::Layout::BGRX}) {
            int bw, bh;
            const int stride = 6 * cam::bytes_per_pixel(l) + 4;
            const auto b = buffer(up, o, l, stride, bw, bh);
            std::vector<std::uint8_t> got(up.px.size());
            cam::to_rgb({b.data(), bw, bh, stride, l}, o, got.data(), up.w, up.h);
            if (got != up.px) {
                std::println(stderr, "orientation {} layout {}: not turned back upright", exif, int(l));
                ++failures;
            }
        }
    }
}

void test_cover() {
    // A wide picture into a square: its middle columns, all of its rows.
    const Pic wide = numbered(4, 2);
    std::vector<std::uint8_t> sq(2 * 2 * 3);
    cam::to_rgb({wide.px.data(), 4, 2, 12, cam::Layout::RGB}, {}, sq.data(), 2, 2);
    CHECK(sq[0] == 10 + 1 && sq[1] == 100 + 0);
    CHECK(sq[3] == 10 + 2 && sq[4] == 100 + 0);
    CHECK(sq[6] == 10 + 1 && sq[7] == 100 + 1);
    // A tall one into a wide strip: the middle row.
    const Pic tall = numbered(2, 4);
    std::vector<std::uint8_t> strip(2 * 1 * 3);
    cam::to_rgb({tall.px.data(), 2, 4, 6, cam::Layout::RGB}, {}, strip.data(), 2, 1);
    CHECK(strip[0] == 10 && strip[1] == 101 && strip[3] == 11 && strip[4] == 101);
    // Halving takes every other pixel, from the middle of each pair.
    const Pic big = numbered(8, 8);
    std::vector<std::uint8_t> half(4 * 4 * 3);
    cam::to_rgb({big.px.data(), 8, 8, 24, cam::Layout::RGB}, {}, half.data(), 4, 4);
    CHECK(half[0] == 10 + 1 && half[1] == 100 + 1);
    CHECK(half[(3 * 4 + 3) * 3] == 10 + 7 && half[(3 * 4 + 3) * 3 + 1] == 100 + 7);
}

std::vector<std::uint8_t> stripes(int w, int h, int period, int contrast) {
    std::vector<std::uint8_t> b(std::size_t(w) * h * 3);
    for (int y = 0; y < h; ++y)
        for (int x = 0; x < w; ++x)
            b[(std::size_t(y) * w + x) * 3 + 1] = std::uint8_t(128 + ((x / period) % 2 ? contrast : -contrast));
    return b;
}

void test_sharpness() {
    std::vector<std::uint8_t> flat(30 * 30 * 3, 90);
    CHECK(cam::sharpness({flat.data(), 30, 30, 90, cam::Layout::RGB}) == 0);
    const auto crisp = stripes(30, 30, 2, 60), soft = stripes(30, 30, 2, 15);
    CHECK(cam::sharpness({crisp.data(), 30, 30, 90, cam::Layout::RGB}) >
          cam::sharpness({soft.data(), 30, 30, 90, cam::Layout::RGB}));
    // Only the middle third counts: stripes at the edges do not.
    auto edges = flat;
    for (int y = 0; y < 30; ++y)
        edges[(std::size_t(y) * 30 + 2) * 3 + 1] = 250;
    CHECK(cam::sharpness({edges.data(), 30, 30, 90, cam::Layout::RGB}) == 0);
}

// A lens whose frames show where it was settle frames ago, focused best at
// peak; the focus loop must end near peak.
struct FakeLens {
    int peak;
    std::vector<int> shown;
    std::uint64_t sharp(int at) const {
        const long d = at - peak;
        return std::uint64_t(std::max(0L, 4000000L - d * d));
    }
};

// run_focus feeds f frames until it focuses, at most frames of them.
int run_focus(cam::Focus& f, FakeLens& lens, int frames, int start) {
    std::vector<int> history(cam::Focus::settle + 1, start);
    int pos = start;
    for (int i = 0; i < frames; ++i) {
        const int seen = history.front();
        history.erase(history.begin());
        if (auto p = f.frame(lens.sharp(seen)))
            pos = *p;
        history.push_back(pos);
        if (f.state() == cam::Focus::State::Focused)
            break;
    }
    return pos;
}

void test_focus() {
    for (int peak : {0, 300, 1024, 1500, 2047}) {
        cam::Focus f(0, 2047);
        FakeLens lens{peak, {}};
        CHECK(!f.frame(5));
        CHECK(f.state() == cam::Focus::State::Idle);
        f.trigger();
        const int pos = run_focus(f, lens, 200, 1000);
        CHECK(f.state() == cam::Focus::State::Focused);
        CHECK(f.sweeps() == 1);
        CHECK(std::abs(pos - peak) <= 2047 / 9 / 3 + 1);
        CHECK(f.position() == pos);
    }
    // Focused, the picture loses most of its sharpness for long enough: it
    // sweeps again; a short loss or one within the hold does nothing.
    cam::Focus f(0, 1000);
    f.trigger();
    FakeLens lens{500, {}};
    run_focus(f, lens, 200, 0);
    CHECK(f.state() == cam::Focus::State::Focused);
    for (int i = 0; i < cam::Focus::hold; ++i)
        f.frame(1);
    CHECK(f.state() == cam::Focus::State::Focused);
    for (int i = 0; i < 3; ++i)
        f.frame(1);
    f.frame(lens.sharp(500));
    for (int i = 0; i < cam::Focus::lost_frames - 1; ++i)
        f.frame(1);
    CHECK(f.state() == cam::Focus::State::Focused);
    f.frame(1);
    f.frame(1);
    CHECK(f.state() == cam::Focus::State::Sweeping);
    // A lens with no range stays put.
    cam::Focus fixed(7, 7);
    fixed.trigger();
    for (int i = 0; i < 100; ++i)
        if (auto p = fixed.frame(1))
            CHECK(*p == 7);
    CHECK(fixed.state() == cam::Focus::State::Focused);
}

std::uint32_t le32(const std::uint8_t* p) { return p[0] | p[1] << 8 | p[2] << 16 | std::uint32_t(p[3]) << 24; }

void test_surface() {
    std::string err;
    CHECK(!cam::Surface::create(0, 4, err).ok() && !err.empty());
    CHECK(!cam::Surface::create(1921, 1080, err).ok());
    cam::Surface s = cam::Surface::create(4, 2, err);
    CHECK(s.ok());
    if (!s.ok())
        return;
    CHECK(fcntl(s.fd(), F_GET_SEALS) == (F_SEAL_SHRINK | F_SEAL_GROW | F_SEAL_SEAL));
    CHECK(ftruncate(s.fd(), 8) != 0);
    const std::size_t len = 32 + 2 * 4 * 2 * 3;
    auto* m = static_cast<std::uint8_t*>(mmap(nullptr, len, PROT_READ, MAP_SHARED, s.fd(), 0));
    CHECK(m != MAP_FAILED);
    if (m == MAP_FAILED)
        return;
    CHECK(std::memcmp(m, "PHSURF1\0", 8) == 0 && le32(m + 8) == 4 && le32(m + 12) == 2);
    CHECK(le32(m + 16) == 0);
    std::memset(s.back(), 7, 24);
    s.publish(1);
    CHECK(le32(m + 16) == 1 && le32(m + 24) == 1 && m[32 + 24] == 7);
    std::memset(s.back(), 9, 24);
    s.publish(2);
    CHECK(le32(m + 16) == 0 && le32(m + 20) == 2 && m[32] == 9 && m[32 + 24] == 7);
    munmap(m, len);
    cam::Surface moved = std::move(s);
    CHECK(moved.ok() && !s.ok());
}

void put_cell(const std::filesystem::path& p, std::uint32_t v) {
    std::filesystem::create_directories(p.parent_path());
    std::ofstream f(p, std::ios::binary);
    const unsigned char b[4] = {std::uint8_t(v >> 24), std::uint8_t(v >> 16), std::uint8_t(v >> 8), std::uint8_t(v)};
    f.write(reinterpret_cast<const char*>(b), 4);
}

void test_lens_node() {
    char tmpl[] = "/tmp/camerad-sys-XXXXXX";
    const char* dir = mkdtemp(tmpl);
    CHECK(dir != nullptr);
    if (!dir)
        return;
    const std::filesystem::path sys = dir;
    const std::string id = "/base/soc@0/cci@ac4a000/i2c-bus@1/camera@1a";
    put_cell(sys / ("firmware/devicetree" + id) / "lens-focus", 0x2a);
    put_cell(sys / "class/video4linux/v4l-subdev2/device/of_node/phandle", 0x07);
    put_cell(sys / "class/video4linux/v4l-subdev3/device/of_node/phandle", 0x2a);
    put_cell(sys / "class/video4linux/video0/device/of_node/phandle", 0x2a);
    std::filesystem::create_directories(sys / "firmware/devicetree/base/soc@0/camera@10");
    CHECK(cam::lens_node(sys, id) == "/dev/v4l-subdev3");
    CHECK(!cam::lens_node(sys, "/base/soc@0/camera@10"));
    CHECK(!cam::lens_node(sys, "\\_SB_.PCI0.CAM0"));
    CHECK(!cam::lens_node(sys, "/base/../../etc"));
    std::filesystem::remove_all(sys);
}

void test_proto() {
    CHECK(cam::json_string("a\"b\\c\n\x01") == "\"a\\\"b\\\\c\\n\\u0001\"");
    CHECK(cam::Obj().str("model", "imx519").num("rotation", 270).flag("lens", true).line() ==
          "{\"model\":\"imx519\",\"rotation\":270,\"lens\":true}\n");
    CHECK(cam::Obj().raw("hello", cam::Obj().num("w", 1).json()).json() == "{\"hello\":{\"w\":1}}");
    CHECK((cam::parse_size("1200x1600") == cam::Size{1200, 1600}));
    CHECK(!cam::parse_size("1200") && !cam::parse_size("x5") && !cam::parse_size("5x") && !cam::parse_size("0x5") &&
          !cam::parse_size("5x5x") && !cam::parse_size("-5x5"));
    cam::Lines l;
    CHECK(l.feed("foc").empty());
    auto got = l.feed("us\nfocus\nst");
    CHECK(got.size() == 2 && got[0] == "focus" && got[1] == "focus");
    got = l.feed(std::string(cam::Lines::max + 10, 'x') + "\nfocus\n");
    CHECK(got.size() == 1 && got[0] == "focus");
}

}  // namespace

int main() {
    test_layouts();
    test_orientations();
    test_cover();
    test_sharpness();
    test_focus();
    test_surface();
    test_lens_node();
    test_proto();
    if (failures) {
        std::println(stderr, "{} checks failed", failures);
        return EXIT_FAILURE;
    }
    std::println("camerad_test: ok");
    return EXIT_SUCCESS;
}
