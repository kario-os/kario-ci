// Unit tests for phone-camerad's hal backend without a phone: the binder
// parcels as AIDL lays them out, AIDL's meta transactions, camera metadata,
// the camera HAL's parcelables, YUV conversion, and the backend against the
// fake provider (fakeprovider.hpp) through a loopback, mediad's socket a
// socketpair.
// Run by `go test ./camerad` (and ctest).

#include <chrono>
#include <condition_variable>
#include <csignal>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <mutex>
#include <print>
#include <string>
#include <thread>
#include <vector>

#include <fcntl.h>
#include <poll.h>
#include <sys/mman.h>
#include <sys/socket.h>
#include <unistd.h>

#include "aidl.hpp"
#include "backend.hpp"
#include "convert.hpp"
#include "fakeprovider.hpp"
#include "halcam.hpp"
#include "metadata.hpp"
#include "parcel.hpp"
#include "provider.hpp"

static int failures = 0;

#define CHECK(cond)                                                                     \
    do {                                                                                \
        if (!(cond)) {                                                                  \
            std::println(stderr, "{}:{}: CHECK failed: {}", __FILE__, __LINE__, #cond); \
            ++failures;                                                                 \
        }                                                                               \
    } while (0)

namespace {

namespace hc = hal::camera;

std::vector<std::int32_t> words(const hal::Parcel& p) {
    std::vector<std::int32_t> w(p.data().size() / 4);
    std::memcpy(w.data(), p.data().data(), w.size() * 4);
    return w;
}

class Echo final : public hal::Local {
public:
    explicit Echo(std::shared_ptr<hal::Process> p = nullptr) : Local("test.IEcho", std::move(p)) {}
    bool serve(std::uint32_t code, hal::In& in, hal::Out& out) override {
        std::int32_t v;
        if (code != 1 || !in.i32(v))
            return false;
        if (v < 0) {
            hal::reply_error(out, -v);
            return true;
        }
        hal::reply_ok(out);
        out.i32(v * 2);
        return true;
    }
};

void test_parcel_layout() {
    hal::Parcel p;
    {
        auto o = p.writer();
        o->str("ab");
        o->str("");
        o->str("\xff");
        o->begin();
        o->i32(7);
        o->end();
        o->bytes(std::vector<std::uint8_t>{1, 2, 3, 4, 5});
        o->i64(-2);
    }
    const std::vector<std::int32_t> want = {2, 'a' | 'b' << 16, 0, 0, 0, -1, 1, 8, 7, 5, 0x04030201, 5, -2, -1};
    CHECK(words(p) == want);

    hal::Parcel q;
    const int fd = open("/dev/null", O_RDONLY | O_CLOEXEC);
    auto obj = std::make_shared<Echo>();
    {
        auto o = q.writer();
        o->fd(fd);
        o->local(obj);
        o->local(nullptr);
    }
    close(fd);
    const auto w = words(q);
    CHECK(w.size() == 2 + 6 + 6 + 1 + 6 + 1);
    CHECK(w[0] == 1 && w[1] == 0 && std::uint32_t(w[2]) == 0x66642a85);
    CHECK(std::uint32_t(w[8]) == 0x73622a85 && w[14] == hal::stability_vintf);
    CHECK(std::uint32_t(w[15]) == 0x73622a85 && w[17] == 0 && w[18] == 0 && w[21] == 0);
    CHECK(q.objects().size() == 2 && q.objects()[0].at == 8 && q.objects()[0].fd.ok() && q.objects()[1].at == 32);

    auto in = q.reader();
    hal::Fd got;
    std::shared_ptr<hal::Remote> r1, r2;
    CHECK(in->fd(got) && got.ok() && got.get() != q.objects()[0].fd.get());
    CHECK(in->remote(r1, "test.IEcho") && r1 && in->remote(r2, "test.IEcho") && !r2 && in->remaining() == 0);
    std::int32_t doubled = 0;
    CHECK(r1->call(1, [](hal::Out& o) { o.i32(21); }, [&](hal::In& i) { return i.i32(doubled); }) == 0 &&
          doubled == 42);
    auto wrong = q.reader();
    hal::Fd skip;
    CHECK(wrong->fd(skip) && !wrong->remote(r1, "test.IOther"));
    // Plain data never reads across an object.
    auto across = q.reader();
    std::int32_t a, b, c;
    CHECK(across->i32(a) && across->i32(b) && !across->i32(c));
}

void test_parcel_reads() {
    hal::Parcel p;
    {
        auto o = p.writer();
        o->begin();
        o->i32(1);
        o->str("newer");
        o->i64(3);
        o->end();
        o->i32(99);
        o->str("\xf0\x9f\x98\x80 \xc3\xa9");
    }
    auto in = p.reader();
    std::int32_t v;
    std::string s;
    CHECK(in->begin() && in->i32(v) && v == 1 && in->end());
    CHECK(in->i32(v) && v == 99 && in->str(s) && s == "\xf0\x9f\x98\x80 \xc3\xa9");
    CHECK(!in->i32(v));

    for (std::size_t cut = 0; cut < p.data().size(); cut += 4) {
        hal::Parcel t;
        {
            auto o = t.writer();
            for (std::size_t i = 0; i < cut; i += 4) {
                std::int32_t x;
                std::memcpy(&x, &p.data()[i], 4);
                o->i32(x);
            }
        }
        auto r = t.reader();
        std::int32_t x;
        std::string y;
        const bool ok = r->begin() && r->i32(x) && r->end() && r->i32(x) && r->str(y);
        CHECK(!ok);
    }

    hal::Parcel big;
    {
        auto o = big.writer();
        o->i32(1);
        o->i32(1000);
        o->i32(0x7fffffff);
    }
    auto r = big.reader();
    std::size_t n;
    CHECK(!r->begin());
    auto r2 = big.reader();
    std::int32_t x;
    CHECK(r2->i32(x) && !r2->count(n, 4));

    std::u16string u;
    std::string back;
    CHECK(hal::utf16_of("\xf0\x9f\x98\x80", u) && u.size() == 2 && u[0] == 0xd83d && u[1] == 0xde00);
    CHECK(hal::utf8_of(u, back) && back == "\xf0\x9f\x98\x80");
    CHECK(!hal::utf16_of("\xc0\xaf", u) && !hal::utf16_of("\xed\xa0\x80", u) && !hal::utf16_of("\xe2\x82", u));
    CHECK(!hal::utf8_of(std::u16string(1, char16_t(0xd800)), back));
}

void test_status_and_loopback() {
    auto proc = std::make_shared<hal::Process>();
    auto echo = hal::loopback(std::make_shared<Echo>(proc));
    std::int32_t v = 0;
    CHECK(echo->call(1, [](hal::Out& o) { o.i32(4); }, [&](hal::In& i) { return i.i32(v); }) == 0 && v == 8);
    CHECK(echo->call(1, [](hal::Out& o) { o.i32(-2); }, nullptr) == 2);
    CHECK(echo->call(2, nullptr, nullptr) == hal::call_failed);
    CHECK(echo->call(1, [](hal::Out& o) { o.i32(4); }, [](hal::In& i) {
        std::string s;
        return i.str(s);
    }) == hal::call_bad_reply);
    int deaths = 0;
    echo->on_death([&] { ++deaths; });
    proc->kill();
    proc->kill();
    CHECK(deaths == 1 && !proc->alive());
    echo->on_death([&] { ++deaths; });
    CHECK(deaths == 2);
    CHECK(echo->call(1, [](hal::Out& o) { o.i32(4); }, nullptr) == hal::call_dead);

    hal::Parcel p;
    {
        auto o = p.writer();
        o->i32(-3);
    }
    CHECK(hal::read_status(*p.reader()) == hal::call_exception);
    CHECK(hal::read_status(*hal::Parcel().reader()) == hal::call_bad_reply);
}

void test_metadata() {
    hal::Metadata m;
    m.add_bytes(hal::tag::lens_facing, {1});
    m.add_ints(hal::tag::sensor_orientation, {90});
    m.add_ints(hal::tag::scaler_stream_configurations, {0x23, 640, 480, 0, 0x23, 1600, 1200, 0});
    m.add_long(hal::tag::sensor_timestamp, 1234567890123LL);
    const auto b = m.pack();
    CHECK(b.size() % 8 == 0);
    std::uint32_t hdr[12];
    std::memcpy(hdr, b.data(), sizeof hdr);
    CHECK(hdr[0] == b.size() && hdr[1] == 1 && hdr[3] == 4 && hdr[5] == 48 && hdr[8] == 48 + 4 * 16);
    CHECK(hdr[6] == 32 + 8 && hdr[10] == 0xffffffffu && hdr[11] == 0xffffffffu);
    const auto p = hal::Metadata::parse(b);
    CHECK(p && p->entries().size() == 4);
    if (p) {
        CHECK(p->integer(hal::tag::lens_facing) == 1 && p->integer(hal::tag::sensor_orientation) == 90);
        CHECK(p->integer(hal::tag::sensor_timestamp) == 1234567890123LL);
        CHECK(p->ints(hal::tag::scaler_stream_configurations).size() == 8 && !p->integer(0x12345));
        CHECK(p->ints(hal::tag::lens_facing).empty());
    }
    auto bad = [&](std::size_t at, std::uint32_t v) {
        auto c = b;
        std::memcpy(&c[at], &v, 4);
        return !hal::Metadata::parse(c);
    };
    CHECK(bad(0, std::uint32_t(b.size() + 8)));  // larger than the buffer
    CHECK(bad(4, 2));                             // version
    CHECK(bad(12, 5));                            // more entries than room
    CHECK(bad(20, 50));                           // entries misaligned
    CHECK(bad(48 + 2 * 16 + 8, 64));              // data outside
    CHECK(bad(48 + 2 * 16 + 4, 0x40000000));      // count too large
    CHECK(!hal::Metadata::parse(std::span(b).first(40)));
    CHECK(hal::Metadata::parse(hal::Metadata().pack()));
}

void test_codecs() {
    hal::Parcel p;
    const int fd = open("/dev/null", O_RDONLY | O_CLOEXEC);
    {
        auto o = p.writer();
        hc::Stream s;
        s.width = 640, s.height = 480, s.format = hc::format_ycbcr_420_888, s.usage = 3,
        s.dataspace = hc::dataspace_jfif;
        hc::write_stream_configuration(*o, {s});
        hc::write_hal_streams(*o, {{0, 0x23, 1 << 17, 3, 4}});
        hc::CaptureRequest r;
        r.frame = 5;
        r.settings = {1, 2, 3};
        hc::StreamBuffer sb;
        sb.stream = 0, sb.id = 1;
        sb.buffer.fds.push_back(hal::Fd(dup(fd)));
        sb.buffer.ints = {640, 480, 640, 307200};
        r.outputs.push_back(std::move(sb));
        std::vector<hc::CaptureRequest> rs;
        rs.push_back(std::move(r));
        hc::write_capture_requests(*o, rs);
        hc::CaptureResult res;
        res.frame = 5, res.partial = 1;
        hc::StreamBuffer out;
        out.stream = 0, out.id = 1;
        res.outputs.push_back(std::move(out));
        std::vector<hc::CaptureResult> results;
        results.push_back(std::move(res));
        hc::write_capture_results(*o, results);
        hc::write_notify(*o, {{true, 5, 777, -1, 0}, {false, 6, 0, 0, hc::error_device}});
        hc::write_strings(*o, {"device@1.1/internal/0"});
    }
    close(fd);
    auto in = p.reader();
    std::vector<hc::Stream> streams;
    std::vector<hc::HalStream> hal_streams;
    std::vector<hc::CaptureRequest> requests;
    std::vector<hc::CaptureResult> results;
    std::vector<hc::NotifyMsg> notes;
    std::vector<std::string> names;
    CHECK(hc::read_stream_configuration(*in, streams) && streams.size() == 1 && streams[0].width == 640 &&
          streams[0].dataspace == hc::dataspace_jfif && streams[0].group == -1);
    CHECK(hc::read_hal_streams(*in, hal_streams) && hal_streams.size() == 1 && hal_streams[0].max_buffers == 4);
    CHECK(hc::read_capture_requests(*in, requests) && requests.size() == 1 && requests[0].frame == 5 &&
          requests[0].settings == (std::vector<std::uint8_t>{1, 2, 3}) && requests[0].outputs.size() == 1 &&
          requests[0].outputs[0].buffer.fds.size() == 1 && requests[0].outputs[0].buffer.fds[0].ok() &&
          requests[0].outputs[0].buffer.ints.size() == 4);
    CHECK(hc::read_capture_results(*in, results) && results.size() == 1 && results[0].outputs.size() == 1 &&
          results[0].outputs[0].id == 1 && results[0].outputs[0].status == hc::buffer_ok);
    CHECK(hc::read_notify(*in, notes) && notes.size() == 2 && notes[0].shutter && notes[0].timestamp == 777 &&
          !notes[1].shutter && notes[1].frame == 6 && notes[1].error == hc::error_device);
    CHECK(hc::read_strings(*in, names) && names == std::vector<std::string>{"device@1.1/internal/0"});
    CHECK(in->remaining() == 0);

    // A NotifyMsg as AIDL lays it out: the array's length, the union's
    // marker and tag, then ShutterMsg as a parcelable.
    hal::Parcel n;
    hc::write_notify(*n.writer(), {{true, 3, 0x100000002LL, -1, 0}});
    CHECK(words(n) == (std::vector<std::int32_t>{1, 1, 1, 1, 24, 3, 2, 1, 2, 1}));
}

void test_yuv() {
    // A 4x2 frame: Y counting up, neutral chroma, against to_rgb on the
    // same grey picture, in every orientation and covering shape.
    const int w = 4, h = 2, stride = 8;
    std::vector<std::uint8_t> nv(stride * h + stride * h / 2, 128), rgb(w * h * 3);
    for (int y = 0; y < h; ++y)
        for (int x = 0; x < w; ++x) {
            const auto v = std::uint8_t(20 + 30 * (y * w + x));
            nv[y * stride + x] = v;
            std::memset(&rgb[(y * w + x) * 3], v, 3);
        }
    const cam::Yuv yuv{nv.data(), nv.data() + stride * h, w, h, stride, stride, false};
    const cam::Image img{rgb.data(), w, h, w * 3, cam::Layout::RGB};
    for (int deg : {0, 90, 180, 270})
        for (bool mirror : {false, true})
            for (auto [dw, dh] : {std::pair{4, 2}, {2, 4}, {3, 3}, {8, 2}}) {
                std::vector<std::uint8_t> a(dw * dh * 3), b(dw * dh * 3);
                cam::yuv_to_rgb(yuv, {deg, mirror}, a.data(), dw, dh);
                cam::to_rgb(img, {deg, mirror}, b.data(), dw, dh);
                CHECK(a == b);
            }
    // The pattern's colours through full-range BT.601.
    struct Case {
        std::uint8_t y, cb, cr;
        int r, g, b;
    };
    for (const Case c : {Case{150, 44, 21, 0, 255, 0}, Case{76, 85, 255, 255, 0, 0}, Case{29, 255, 107, 0, 0, 255},
                         Case{128, 128, 128, 128, 128, 128}}) {
        std::vector<std::uint8_t> f = {c.y, c.y, c.y, c.y, c.cb, c.cr};
        std::uint8_t out[3];
        cam::yuv_to_rgb({f.data(), f.data() + 4, 2, 2, 2, 2, false}, {}, out, 1, 1);
        CHECK(std::abs(out[0] - c.r) <= 2 && std::abs(out[1] - c.g) <= 2 && std::abs(out[2] - c.b) <= 2);
        std::vector<std::uint8_t> g = {c.y, c.y, c.y, c.y, c.cr, c.cb};
        cam::yuv_to_rgb({g.data(), g.data() + 4, 2, 2, 2, 2, true}, {}, out, 1, 1);
        CHECK(std::abs(out[0] - c.r) <= 2 && std::abs(out[2] - c.b) <= 2);
    }
}

void test_choices() {
    const std::vector<std::int32_t> cfg = {0x21, 4000, 3000, 0, 0x23, 640, 480, 0, 0x23, 1600, 1200, 0,
                                           0x23, 4000, 3000, 1, 0x23, 1280, 960, 0};
    CHECK(cam::choose_size(cfg, {1000, 700}) == cam::Size(1280, 960));
    CHECK(cam::choose_size(cfg, {1600, 1200}) == cam::Size(1600, 1200));
    CHECK(cam::choose_size(cfg, {320, 240}) == cam::Size(640, 480));
    CHECK(cam::choose_size(cfg, {3000, 2000}) == cam::Size(1600, 1200));
    CHECK(!cam::choose_size({0x21, 4000, 3000, 0}, {320, 240}));
    CHECK(cam::orient_of_sensor(90).degrees == 270 && cam::orient_of_sensor(270).degrees == 90);
    CHECK(cam::orient_of_sensor(0).degrees == 0 && cam::orient_of_sensor(45).degrees == 0);
    for (int e = 1; e <= 8; ++e) {
        const auto o = cam::orient_of_exif(e);
        CHECK(o && cam::exif_of(*o) == e);
    }
    const auto n = cam::Nv12::of(1000, 750);
    CHECK(n.stride == 1024 && n.uv == 1024u * 750 && n.len == 1024u * 750 + 1024u * 375);
    CHECK(cam::Nv12::from(n.ints(), n.len) && !cam::Nv12::from(n.ints(), n.len - 1));
    CHECK(!cam::Nv12::from(std::vector<std::int32_t>{1000, 750, 999, 768000}, 1 << 24));
    CHECK(!cam::Nv12::from(std::vector<std::int32_t>{1000, 750, 1024, 1000}, 1 << 24));

    std::vector<std::string> argv = {"phone-camerad", "--backend", "hal", "--hal-device", "/x/hal", "--hal-instance",
                                     "legacy/0", "--camera", "front"};
    std::vector<char*> ptrs;
    for (auto& a : argv)
        ptrs.push_back(a.data());
    auto a = cam::parse_args(int(ptrs.size()), ptrs.data());
    CHECK(a && a->backend == "hal" && a->hal_device == "/x/hal" && a->hal_instance == "legacy/0" &&
          a->camera == "front");
    auto d = cam::parse_args(1, ptrs.data());
    CHECK(d && d->backend == "libcamera" && d->hal_device == "/dev/binderfs/hal");
    argv[2] = "v4l2";
    ptrs[2] = argv[2].data();
    CHECK(!cam::parse_args(3, ptrs.data()));
}

// A run of the backend in a thread of its own, mediad's end of the socket
// here.
struct Run {
    int sock = -1;
    int status = -1;
    std::thread t;

    Run(std::shared_ptr<hal::Remote> provider, cam::Args args) {
        int sv[2];
        socketpair(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0, sv);
        sock = sv[0];
        t = std::thread([=, this] {
            status = cam::HalCameras(provider).run(sv[1], args);
            close(sv[1]);
        });
    }
    ~Run() {
        finish();
    }
    int finish() {
        if (sock >= 0) {
            close(sock);
            sock = -1;
        }
        if (t.joinable())
            t.join();
        return status;
    }

    // line reads a line; fd gets what came with its first byte.
    std::string line(int* fd = nullptr) {
        std::string s;
        for (;;) {
            pollfd p{sock, POLLIN, 0};
            if (poll(&p, 1, 5000) != 1)
                return s;
            char c;
            char control[CMSG_SPACE(sizeof(int))] = {};
            iovec iov{&c, 1};
            msghdr m{};
            m.msg_iov = &iov;
            m.msg_iovlen = 1;
            m.msg_control = control;
            m.msg_controllen = sizeof control;
            if (recvmsg(sock, &m, MSG_CMSG_CLOEXEC) != 1)
                return s;
            if (cmsghdr* h = CMSG_FIRSTHDR(&m); h && h->cmsg_type == SCM_RIGHTS && fd)
                std::memcpy(fd, CMSG_DATA(h), sizeof(int));
            if (c == '\n')
                return s;
            s += c;
        }
    }
};

std::uint32_t le32(const std::uint8_t* p) {
    std::uint32_t v;
    std::memcpy(&v, p, 4);
    return v;
}

// shows reads the surface's latest frame after at least min frames.
bool shows(int fd, int w, int h, std::uint32_t min, std::vector<std::uint8_t>& px) {
    const std::size_t len = 32 + 2 * std::size_t(w) * h * 3;
    auto* m = static_cast<std::uint8_t*>(mmap(nullptr, len, PROT_READ, MAP_SHARED, fd, 0));
    if (m == MAP_FAILED)
        return false;
    bool ok = false;
    for (auto end = std::chrono::steady_clock::now() + std::chrono::seconds(5);
         std::chrono::steady_clock::now() < end; std::this_thread::sleep_for(std::chrono::milliseconds(10))) {
        const std::uint32_t slot = le32(m + 16);
        if (le32(m + 8) == std::uint32_t(w) && le32(m + 12) == std::uint32_t(h) && slot < 2 &&
            le32(m + 20 + 4 * slot) >= min) {
            const std::uint8_t* s = m + 32 + slot * std::size_t(w) * h * 3;
            px.assign(s, s + std::size_t(w) * h * 3);
            ok = true;
            break;
        }
    }
    munmap(m, len);
    return ok;
}

bool near(const std::vector<std::uint8_t>& px, int w, int x, int y, int r, int g, int b) {
    const std::uint8_t* p = &px[(std::size_t(y) * w + x) * 3];
    return std::abs(p[0] - r) <= 8 && std::abs(p[1] - g) <= 8 && std::abs(p[2] - b) <= 8;
}

void test_backend() {
    auto proc = std::make_shared<hal::Process>();
    auto stats = std::make_shared<fake::Stats>();
    auto provider = hal::loopback(fake::provider(proc, stats));

    char* listed = nullptr;
    std::size_t listed_len = 0;
    std::FILE* out = open_memstream(&listed, &listed_len);
    CHECK(cam::HalCameras(provider).list(out) == 0);
    std::fclose(out);
    const std::string l(listed, listed_len);
    std::free(listed);
    CHECK(l == "{\"id\":\"device@1.1/internal/0\",\"model\":\"internal/0\",\"location\":\"back\",\"rotation\":270}\n"
               "{\"id\":\"device@1.1/internal/1\",\"model\":\"internal/1\",\"location\":\"front\",\"rotation\":90}\n");

    for (const char* where : {"back", "front"}) {
        cam::Args args;
        args.camera = where;
        args.size = {120, 160};
        args.fps = 30;
        Run run(provider, args);
        int fd = -1;
        const std::string hello = run.line(&fd);
        CHECK(hello.starts_with("{\"hello\":{\"id\":\"device@1.1/internal/"));
        CHECK(hello.contains("\"w\":120,\"h\":160,\"format\":\"NV12\",\"buffer\":\"640x480\""));
        CHECK(hello.contains(where == std::string("back") ? "\"orientation\":6" : "\"orientation\":8"));
        CHECK(fd >= 0);
        std::vector<std::uint8_t> px;
        CHECK(fd >= 0 && shows(fd, 120, 160, 3, px));
        if (!px.empty()) {
            CHECK(near(px, 120, 60, 10, 0, 255, 0));
            CHECK(near(px, 120, 20, 100, 255, 0, 0));
            CHECK(near(px, 120, 100, 100, 0, 0, 255));
        }
        if (fd >= 0)
            close(fd);
        CHECK(stats->sessions == 1);
        CHECK(run.finish() == 0);
        CHECK(stats->sessions == 0);
    }
    CHECK(stats->frames >= 6);

    {
        cam::Args args;
        args.size = {120, 160};
        Run first(provider, args);
        int fd = -1;
        CHECK(first.line(&fd).starts_with("{\"hello\":"));
        if (fd >= 0)
            close(fd);
        Run second(provider, args);
        CHECK(second.line() == "{\"error\":\"the camera is in use\"}");
        CHECK(second.finish() == 1);
        CHECK(first.finish() == 0);
    }
    {
        cam::Args args;
        args.camera = "external";
        Run run(provider, args);
        CHECK(run.line() == "{\"error\":\"no external camera\"}");
        CHECK(run.finish() == 1);
    }
    {
        cam::Args args;
        args.size = {120, 160};
        Run run(provider, args);
        int fd = -1;
        CHECK(run.line(&fd).starts_with("{\"hello\":"));
        if (fd >= 0)
            close(fd);
        proc->kill();
        CHECK(run.line() == "{\"error\":\"the camera went away\"}");
        CHECK(run.finish() == 1);
        CHECK(stats->sessions == 0);
    }
    {
        cam::Args args;
        Run run(provider, args);
        CHECK(run.line() == "{\"error\":\"the camera provider did not answer\"}");
        CHECK(run.finish() == 1);
    }
}

// AIDL's meta transactions as camerad's objects answer them, through the
// HAL host's aidl_meta_reply: the two codes, the replies' bytes, and no
// other code answered.
void test_aidl_meta() {
    CHECK(hal::get_interface_version == 0x00ffffff && hal::get_interface_hash == 0x00fffffe);
    hal::Parcel p;
    {
        auto o = p.writer();
        CHECK(hal::aidl_meta(*o, 0x00ffffff, 3, "ab"));
        CHECK(hal::aidl_meta(*o, 0x00fffffe, 3, "ab"));
        for (std::uint32_t code : {0x00fffffdu, 0x01000000u, 0u, std::uint32_t(hc::notify)})
            CHECK(!hal::aidl_meta(*o, code, 3, "ab"));
    }
    CHECK(words(p) == (std::vector<std::int32_t>{0, 3, 0, 2, 'a' | 'b' << 16, 0}));
}

// A camera that, opened, asks the callback it is given AIDL's meta
// transactions as a vendor's provider may, keeps the answers, and does not
// open.
class Asking final : public hal::Local {
public:
    Asking() : Local(hc::device_iface) {}
    bool serve(std::uint32_t code, hal::In& in, hal::Out& out) override {
        if (code == hc::get_camera_characteristics) {
            hal::Metadata m;
            m.add_bytes(hal::tag::lens_facing, {std::uint8_t(hc::facing_back)});
            hal::reply_ok(out);
            hc::write_metadata(out, m.pack());
            return true;
        }
        std::shared_ptr<hal::Remote> cb;
        if (code != hc::open || !in.remote(cb, hc::callback_iface) || !cb)
            return false;
        version_status = cb->call(hal::get_interface_version, nullptr,
                                  [&](hal::In& i) { return i.i32(version) && i.remaining() == 0; });
        hash_status =
            cb->call(hal::get_interface_hash, nullptr, [&](hal::In& i) { return i.str(hash) && i.remaining() == 0; });
        other_status = cb->call(0x00fffffd, nullptr, nullptr);
        hal::reply_error(out, hc::internal_error);
        return true;
    }

    int version_status = 1, hash_status = 1, other_status = 0;
    std::int32_t version = 0;
    std::string hash;
};

// A provider of one camera.
class One final : public hal::Local {
public:
    explicit One(std::shared_ptr<hal::Local> device) : Local(hc::provider_iface), device_(std::move(device)) {}
    bool serve(std::uint32_t code, hal::In& in, hal::Out& out) override {
        std::string name;
        if (code == hc::get_camera_id_list) {
            hal::reply_ok(out);
            hc::write_strings(out, {"device@1.1/internal/0"});
            return true;
        }
        if (code != hc::get_camera_device_interface || !in.str(name))
            return false;
        hal::reply_ok(out);
        out.local(device_);
        return true;
    }

private:
    std::shared_ptr<hal::Local> device_;
};

// The callback a session gives the camera says its version and hash, AIDL's
// meta transactions, and nothing else: 0x00fffffd (the hash's code one too
// low) fails as any unknown code does.
void test_callback_meta() {
    auto device = std::make_shared<Asking>();
    cam::Args args;
    Run run(hal::loopback(std::make_shared<One>(device)), args);
    CHECK(run.line() == "{\"error\":\"the camera did not open (6)\"}");
    CHECK(run.finish() == 1);
    CHECK(device->version_status == 0 && device->version == 1);
    CHECK(device->hash_status == 0 && device->hash == "ef5889d8da1473ff5dfc481b9ce32a3f173ea048");
    CHECK(device->other_status == hal::call_failed);
}

// A camera's callback that holds the provider's frame until let go.
class Held final : public hal::Local {
public:
    explicit Held(std::shared_ptr<hal::Process> p = nullptr) : Local(hc::callback_iface, std::move(p)) {}
    bool serve(std::uint32_t code, hal::In&, hal::Out& out) override {
        if (hal::aidl_meta(out, code, hc::callback_version, hc::callback_hash))
            return true;
        std::unique_lock l(mu_);
        entered_ = true;
        cv_.notify_all();
        cv_.wait_for(l, std::chrono::seconds(3), [&] { return let_go_; });
        hal::reply_ok(out);
        return true;
    }
    void let_go() {
        {
            std::lock_guard l(mu_);
            let_go_ = true;
        }
        cv_.notify_all();
    }
    bool entered() {
        std::unique_lock l(mu_);
        return cv_.wait_for(l, std::chrono::seconds(3), [&] { return entered_; });
    }

private:
    std::mutex mu_;
    std::condition_variable cv_;
    bool entered_ = false, let_go_ = false;
};

// The back camera opened with cb as its callback, a 640×480 stream and one
// request for a buffer of the session's.
struct Opened {
    std::shared_ptr<hal::Remote> device, session;
    hal::Fd buffer;
};

Opened open_back(const std::shared_ptr<hal::Remote>& provider, const std::shared_ptr<hal::Local>& cb) {
    Opened o;
    provider->call(
        hc::get_camera_device_interface, [](hal::Out& out) { out.str("device@1.1/internal/0"); },
        [&](hal::In& in) { return in.remote(o.device, hc::device_iface) && o.device; });
    if (!o.device)
        return o;
    o.device->call(
        hc::open, [&](hal::Out& out) { out.local(cb); },
        [&](hal::In& in) { return in.remote(o.session, hc::session_iface) && o.session; });
    if (!o.session)
        return o;
    hc::Stream s;
    s.width = 640, s.height = 480, s.format = hc::format_ycbcr_420_888, s.usage = hc::usage_cpu_read_often;
    const auto n = cam::Nv12::of(640, 480);
    o.buffer = hal::Fd(memfd_create("hal_test", MFD_CLOEXEC));
    hc::CaptureRequest r;
    r.settings = hal::Metadata().pack();
    hc::StreamBuffer b;
    b.stream = s.id, b.id = 1;
    b.buffer.fds.push_back(hal::Fd(dup(o.buffer.get())));
    b.buffer.ints = n.ints();
    r.outputs.push_back(std::move(b));
    std::vector<hc::CaptureRequest> rs;
    rs.push_back(std::move(r));
    std::vector<hc::HalStream> got;
    std::int32_t taken = 0;
    if (!o.buffer.ok() || ftruncate(o.buffer.get(), off_t(n.len)) != 0 ||
        o.session->call(
            hc::configure_streams, [&](hal::Out& out) { hc::write_stream_configuration(out, {s}); },
            [&](hal::In& in) { return hc::read_hal_streams(in, got); }) != 0 ||
        o.session->call(
            hc::process_capture_request,
            [&](hal::Out& out) {
                hc::write_capture_requests(out, rs);
                out.i32(0);
            },
            [&](hal::In& in) { return in.i32(taken); }) != 0 ||
        taken != 1)
        o.session = nullptr;
    return o;
}

// A close while the session's frame waits in the camera's callback ends the
// session at once. Through libgbinder the close comes on the one thread
// that serves the provider, which that callback's reply also needs: a
// close that waited for the frame there would never return.
void test_close_in_callback() {
    auto stats = std::make_shared<fake::Stats>();
    auto provider = hal::loopback(fake::provider(std::make_shared<hal::Process>(), stats));
    auto cb = std::make_shared<Held>();
    auto o = open_back(provider, cb);
    CHECK(o.session && cb->entered());
    if (!o.session)
        return;
    const auto t0 = std::chrono::steady_clock::now();
    CHECK(o.session->call(hc::close, nullptr, nullptr) == 0);
    CHECK(std::chrono::steady_clock::now() - t0 < std::chrono::seconds(1));
    CHECK(stats->sessions == 0);
    cb->let_go();
    std::shared_ptr<hal::Remote> again;
    CHECK(o.device->call(
              hc::open, [&](hal::Out& out) { out.local(cb); },
              [&](hal::In& in) { return in.remote(again, hc::session_iface) && again; }) == 0);
    if (again)
        CHECK(again->call(hc::close, nullptr, nullptr) == 0);
}

// A camera whose process died never closes its session: the provider ends
// it once the callback's process is gone, else the camera stays in use.
void test_callback_death() {
    auto stats = std::make_shared<fake::Stats>();
    auto provider = hal::loopback(fake::provider(std::make_shared<hal::Process>(), stats));
    auto camera = std::make_shared<hal::Process>();
    auto cb = std::make_shared<Held>(camera);
    cb->let_go();
    auto o = open_back(provider, cb);
    CHECK(o.session && cb->entered());
    if (!o.session)
        return;
    camera->kill();
    for (auto end = std::chrono::steady_clock::now() + std::chrono::seconds(2);
         stats->sessions != 0 && std::chrono::steady_clock::now() < end;)
        std::this_thread::sleep_for(std::chrono::milliseconds(10));
    CHECK(stats->sessions == 0);
    std::shared_ptr<hal::Remote> again;
    CHECK(o.device->call(
              hc::open, [&](hal::Out& out) { out.local(std::make_shared<Held>()); },
              [&](hal::In& in) { return in.remote(again, hc::session_iface) && again; }) == 0);
    if (again)
        CHECK(again->call(hc::close, nullptr, nullptr) == 0);
}

// A camera's callback that says it is version v (no version when v < 0)
// and takes no frame.
class Versioned final : public hal::Local {
public:
    explicit Versioned(std::int32_t v) : Local(hc::callback_iface), v_(v) {}
    bool serve(std::uint32_t code, hal::In&, hal::Out& out) override {
        return v_ >= 0 && hal::aidl_meta(out, code, v_, hc::callback_hash);
    }

private:
    std::int32_t v_;
};

// The fake provider asks a camera's callback its version at open, and
// refuses a callback that says none or one below 1: the camera stays free.
void test_open_asks_version() {
    auto stats = std::make_shared<fake::Stats>();
    auto provider = hal::loopback(fake::provider(std::make_shared<hal::Process>(), stats));
    std::shared_ptr<hal::Remote> device, session;
    provider->call(
        hc::get_camera_device_interface, [](hal::Out& out) { out.str("device@1.1/internal/0"); },
        [&](hal::In& in) { return in.remote(device, hc::device_iface) && device; });
    CHECK(device);
    if (!device)
        return;
    for (std::int32_t v : {-1, 0})
        CHECK(device->call(hc::open, [&](hal::Out& out) { out.local(std::make_shared<Versioned>(v)); }, nullptr) ==
              hc::illegal_argument);
    CHECK(stats->sessions == 0);
    CHECK(device->call(
              hc::open, [](hal::Out& out) { out.local(std::make_shared<Versioned>(1)); },
              [&](hal::In& in) { return in.remote(session, hc::session_iface) && session; }) == 0);
    CHECK(stats->sessions == 1);
    if (session)
        CHECK(session->call(hc::close, nullptr, nullptr) == 0);
    CHECK(stats->sessions == 0);
}

}  // namespace

int main() {
    signal(SIGPIPE, SIG_IGN);
    test_parcel_layout();
    test_parcel_reads();
    test_status_and_loopback();
    test_metadata();
    test_codecs();
    test_yuv();
    test_choices();
    test_backend();
    test_aidl_meta();
    test_callback_meta();
    test_close_in_callback();
    test_callback_death();
    test_open_asks_version();
    if (failures) {
        std::println(stderr, "{} checks failed", failures);
        return EXIT_FAILURE;
    }
    std::println("hal_test: ok");
    return EXIT_SUCCESS;
}
