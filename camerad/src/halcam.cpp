#include "halcam.hpp"

#include <algorithm>
#include <cerrno>
#include <cstring>
#include <deque>
#include <map>
#include <mutex>
#include <time.h>

#include <fcntl.h>
#include <poll.h>
#include <sys/eventfd.h>
#include <sys/mman.h>
#include <unistd.h>

#include "aidl.hpp"
#include "proto.hpp"
#include "provider.hpp"
#include "surface.hpp"

namespace cam {

namespace hc = hal::camera;

Nv12 Nv12::of(int w, int h) {
    Nv12 n{w, h, (w + 63) & ~63, 0, 0};
    n.uv = std::size_t(n.stride) * std::size_t(h);
    n.len = n.uv + std::size_t(n.stride) * std::size_t((h + 1) / 2);
    return n;
}

std::optional<Nv12> Nv12::from(std::span<const std::int32_t> v, std::size_t size) {
    if (v.size() != 4 || v[0] <= 0 || v[1] <= 0 || v[2] < v[0] || v[3] < 0)
        return std::nullopt;
    Nv12 n{v[0], v[1], v[2], std::size_t(v[3]), 0};
    if (n.uv < std::size_t(n.stride) * std::size_t(n.h))
        return std::nullopt;
    n.len = n.uv + std::size_t(n.stride) * std::size_t((n.h + 1) / 2);
    if (n.len > size)
        return std::nullopt;
    return n;
}

std::vector<std::int32_t> Nv12::ints() const { return {w, h, stride, std::int32_t(uv)}; }

std::optional<Size> choose_size(const std::vector<std::int32_t>& c, Size want) {
    std::optional<Size> above, largest;
    auto area = [](Size s) { return long(s.w) * s.h; };
    for (std::size_t i = 0; i + 3 < c.size(); i += 4) {
        if (c[i] != hc::format_ycbcr_420_888 || c[i + 3] != 0 || c[i + 1] <= 0 || c[i + 2] <= 0)
            continue;
        const Size s{c[i + 1], c[i + 2]};
        if (long(s.w) * s.h > Surface::max_pixels * 16)
            continue;
        if (s.w >= want.w && s.h >= want.h && (!above || area(s) < area(*above)))
            above = s;
        if (!largest || area(s) > area(*largest))
            largest = s;
    }
    return above ? above : largest;
}

Orient orient_of_sensor(std::int64_t d) {
    if (d != 90 && d != 180 && d != 270)
        return {};
    return {int(360 - d), false};
}

int exif_of(Orient o) {
    switch (o.degrees) {
    case 90: return o.mirror ? 5 : 8;
    case 180: return o.mirror ? 4 : 3;
    case 270: return o.mirror ? 7 : 6;
    }
    return o.mirror ? 2 : 1;
}

namespace {

constexpr int max_buffers = 4;
constexpr int fence_wait_ms = 1000;

std::string location(const hal::Metadata& chars) {
    switch (chars.integer(hal::tag::lens_facing).value_or(-1)) {
    case hc::facing_front: return "front";
    case hc::facing_back: return "back";
    case hc::facing_external: return "external";
    }
    return "unknown";
}

// The model of a device name ("device@1.1/internal/0"): what follows the
// version.
std::string model_of(const std::string& name) {
    const auto slash = name.find('/');
    return slash == std::string::npos ? name : name.substr(slash + 1);
}

Obj describe(const std::string& name, const hal::Metadata& chars) {
    const Orient o = orient_of_sensor(chars.integer(hal::tag::sensor_orientation).value_or(0));
    Obj j;
    j.str("id", name).str("model", model_of(name)).str("location", location(chars)).num("rotation", o.degrees);
    return j;
}

std::uint64_t now_ns() {
    timespec t{};
    clock_gettime(CLOCK_BOOTTIME, &t);
    return std::uint64_t(t.tv_sec) * 1000000000ull + std::uint64_t(t.tv_nsec);
}

// What the provider's callbacks bring, for the session's loop; its eventfd
// lives as long as anything that may still write to it.
struct Events {
    std::mutex mu;
    std::deque<hc::NotifyMsg> notes;
    std::deque<hc::CaptureResult> results;
    bool lost = false;
    int efd = eventfd(0, EFD_CLOEXEC | EFD_NONBLOCK);

    ~Events() {
        if (efd >= 0)
            close(efd);
    }
    void wake() {
        const std::uint64_t one = 1;
        [[maybe_unused]] ssize_t n = write(efd, &one, sizeof one);
    }
};

class Callback final : public hal::Local {
public:
    explicit Callback(std::shared_ptr<Events> ev) : Local(hc::callback_iface), ev_(std::move(ev)) {}

    bool serve(std::uint32_t code, hal::In& in, hal::Out& out) override {
        if (hal::aidl_meta(out, code, hc::callback_version, hc::callback_hash))
            return true;
        if (code == hc::notify) {
            std::vector<hc::NotifyMsg> m;
            if (!hc::read_notify(in, m))
                return false;
            std::lock_guard l(ev_->mu);
            ev_->notes.insert(ev_->notes.end(), m.begin(), m.end());
        } else if (code == hc::process_capture_result) {
            std::vector<hc::CaptureResult> r;
            if (!hc::read_capture_results(in, r))
                return false;
            std::lock_guard l(ev_->mu);
            for (auto& c : r)
                ev_->results.push_back(std::move(c));
        } else {
            return false;
        }
        ev_->wake();
        hal::reply_ok(out);
        return true;
    }

private:
    std::shared_ptr<Events> ev_;
};

class Session {
public:
    Session(int sock, const Args& args, std::string name, std::shared_ptr<hal::Remote> device, hal::Metadata chars)
        : sock_(sock), args_(args), name_(std::move(name)), device_(std::move(device)), chars_(std::move(chars)) {}
    ~Session();
    int run();

private:
    struct Buffer {
        hal::Fd fd;
        void* map = MAP_FAILED;
        bool given = false;
    };

    std::string configure();
    // submit gives the camera a buffer to fill; what the call returned,
    // call_failed when the camera did not take it.
    int submit(std::size_t buffer, const std::vector<std::uint8_t>& settings);
    // frame shows a result's buffer and gives it back.
    int frame(const hc::CaptureResult& r, const hc::StreamBuffer& b);

    int sock_;
    Args args_;
    std::string name_;
    std::shared_ptr<hal::Remote> device_;
    hal::Metadata chars_;
    std::shared_ptr<Events> ev_ = std::make_shared<Events>();
    std::shared_ptr<hal::Remote> session_;
    Orient orient_;
    Nv12 layout_;
    std::vector<Buffer> buffers_;
    Surface surf_;
    std::int32_t next_frame_ = 0;
    std::map<std::int32_t, std::uint64_t> shutters_;
    std::uint32_t seq_ = 0;
    std::uint64_t last_ = 0;
};

Session::~Session() {
    if (session_)
        session_->call(hc::close, nullptr, nullptr);
    for (auto& b : buffers_)
        if (b.map != MAP_FAILED)
            munmap(b.map, layout_.len);
}

std::string Session::configure() {
    auto cb = std::make_shared<Callback>(ev_);
    const int st = device_->call(
        hc::open, [&](hal::Out& o) { o.local(cb); }, [&](hal::In& in) { return in.remote(session_, hc::session_iface) && session_; });
    if (st == hc::camera_in_use || st == hc::max_cameras_in_use)
        return "the camera is in use";
    if (st != 0)
        return "the camera did not open (" + std::to_string(st) + ")";
    session_->on_death([ev = ev_] {
        {
            std::lock_guard l(ev->mu);
            ev->lost = true;
        }
        ev->wake();
    });
    orient_ = orient_of_sensor(chars_.integer(hal::tag::sensor_orientation).value_or(0));
    const auto size = choose_size(chars_.ints(hal::tag::scaler_stream_configurations), buffer_for(args_.size, orient_));
    if (!size)
        return "the camera has no YUV 4:2:0 stream";
    hc::Stream stream;
    stream.width = size->w;
    stream.height = size->h;
    stream.format = hc::format_ycbcr_420_888;
    stream.usage = hc::usage_cpu_read_often;
    stream.dataspace = hc::dataspace_jfif;
    std::vector<hc::HalStream> got;
    if (session_->call(
            hc::configure_streams, [&](hal::Out& o) { hc::write_stream_configuration(o, {stream}); },
            [&](hal::In& in) { return hc::read_hal_streams(in, got); }) != 0 ||
        got.size() != 1 || got[0].id != stream.id || got[0].format != hc::format_ycbcr_420_888)
        return "the camera did not take its configuration";
    layout_ = Nv12::of(size->w, size->h);
    const int count = std::clamp(got[0].max_buffers, 1, max_buffers);
    for (int i = 0; i < count; ++i) {
        Buffer b;
        b.fd = hal::Fd(memfd_create("phone-camerad-frame", MFD_CLOEXEC | MFD_ALLOW_SEALING));
        if (!b.fd.ok() || ftruncate(b.fd.get(), off_t(layout_.len)) != 0 ||
            fcntl(b.fd.get(), F_ADD_SEALS, F_SEAL_SHRINK | F_SEAL_GROW | F_SEAL_SEAL) != 0)
            return std::string("a buffer for the camera: ") + std::strerror(errno);
        b.map = mmap(nullptr, layout_.len, PROT_READ, MAP_SHARED, b.fd.get(), 0);
        if (b.map == MAP_FAILED)
            return std::string("mapping a buffer: ") + std::strerror(errno);
        buffers_.push_back(std::move(b));
    }
    std::string err;
    surf_ = Surface::create(args_.size.w, args_.size.h, err);
    if (!surf_.ok())
        return err;
    std::vector<std::uint8_t> settings;
    if (session_->call(
            hc::construct_default_request_settings, [](hal::Out& o) { o.i32(hc::template_preview); },
            [&](hal::In& in) { return hc::read_metadata(in, settings); }) != 0 ||
        settings.empty())
        return "the camera has no preview settings";
    for (std::size_t i = 0; i < buffers_.size(); ++i) {
        if (submit(i, i == 0 ? settings : std::vector<std::uint8_t>{}) != 0)
            return "the camera took no request";
    }
    return "";
}

int Session::submit(std::size_t i, const std::vector<std::uint8_t>& settings) {
    Buffer& b = buffers_[i];
    hc::CaptureRequest r;
    r.frame = next_frame_++;
    r.settings = settings;
    hc::StreamBuffer out;
    out.stream = 0;
    out.id = std::int64_t(i) + 1;
    if (!b.given) {
        out.buffer.fds.push_back(hal::Fd(dup(b.fd.get())));
        out.buffer.ints = layout_.ints();
    }
    r.outputs.push_back(std::move(out));
    std::int32_t taken = 0;
    const int st = session_->call(
        hc::process_capture_request,
        [&](hal::Out& o) {
            std::vector<hc::CaptureRequest> rs;
            rs.push_back(std::move(r));
            hc::write_capture_requests(o, rs);
            o.i32(0);  // cachesToRemove
        },
        [&](hal::In& in) { return in.i32(taken); });
    if (st != 0)
        return st;
    if (taken != 1)
        return hal::call_failed;
    b.given = true;
    return 0;
}

int Session::frame(const hc::CaptureResult& r, const hc::StreamBuffer& b) {
    if (b.stream != 0 || b.id < 1 || std::size_t(b.id) > buffers_.size())
        return 0;
    const std::size_t i = std::size_t(b.id - 1);
    if (b.status == hc::buffer_ok) {
        bool ready = true;
        if (!b.release.fds.empty()) {
            pollfd p{b.release.fds[0].get(), POLLIN, 0};
            ready = poll(&p, 1, fence_wait_ms) == 1;
        }
        const std::uint64_t period = 1000000000ull / std::uint64_t(args_.fps);
        const auto shutter = shutters_.find(r.frame);
        const std::uint64_t ts = shutter != shutters_.end() ? shutter->second : now_ns();
        if (ready && (seq_ == 0 || ts - last_ >= period - period / 4)) {
            last_ = ts;
            const auto* base = static_cast<const std::uint8_t*>(buffers_[i].map);
            const Yuv yuv{base, base + layout_.uv, layout_.w, layout_.h, layout_.stride, layout_.stride, false};
            yuv_to_rgb(yuv, orient_, surf_.back(), surf_.w(), surf_.h());
            surf_.publish(++seq_);
        }
    }
    shutters_.erase(shutters_.begin(), shutters_.upper_bound(r.frame));
    return submit(i, {});
}

int Session::run() {
    if (ev_->efd < 0)
        return fail(sock_, std::string("eventfd: ") + std::strerror(errno));
    if (std::string why = configure(); !why.empty())
        return fail(sock_, why);
    Obj hello = describe(name_, chars_);
    hello.num("w", surf_.w())
        .num("h", surf_.h())
        .str("format", "NV12")
        .str("buffer", std::to_string(layout_.w) + "x" + std::to_string(layout_.h))
        .num("orientation", exif_of(orient_))
        .flag("lens", false);
    if (!send_with_fd(sock_, Obj().raw("hello", hello.json()).line(), surf_.fd()))
        return 1;
    Lines lines;
    pollfd fds[2] = {{sock_, POLLIN, 0}, {ev_->efd, POLLIN, 0}};
    for (;;) {
        if (poll(fds, 2, -1) < 0) {
            if (errno == EINTR)
                continue;
            return fail(sock_, std::string("poll: ") + std::strerror(errno));
        }
        if (fds[0].revents) {
            char buf[256];
            const ssize_t n = read(sock_, buf, sizeof buf);
            if (n < 0 && errno == EINTR)
                continue;
            if (n <= 0)
                return 0;
            // "focus": the provider's lens is not driven yet.
            lines.feed(std::string_view(buf, std::size_t(n)));
        }
        if (fds[1].revents) {
            std::uint64_t count;
            [[maybe_unused]] ssize_t n = read(ev_->efd, &count, sizeof count);
            std::deque<hc::NotifyMsg> notes;
            std::deque<hc::CaptureResult> results;
            bool lost;
            {
                std::lock_guard l(ev_->mu);
                notes.swap(ev_->notes);
                results.swap(ev_->results);
                lost = ev_->lost;
            }
            if (lost)
                return fail(sock_, "the camera went away");
            for (const auto& m : notes) {
                if (m.shutter)
                    shutters_[m.frame] = std::uint64_t(m.timestamp);
                else if (m.error == hc::error_device)
                    return fail(sock_, "the camera went away");
            }
            for (const auto& r : results) {
                for (const auto& b : r.outputs) {
                    if (const int st = frame(r, b); st == hal::call_dead)
                        return fail(sock_, "the camera went away");
                    else if (st != 0)
                        return fail(sock_, "the camera took no request");
                }
            }
        }
    }
}

}  // namespace

std::optional<std::vector<std::string>> HalCameras::names() {
    std::vector<std::string> v;
    if (provider_->call(hc::get_camera_id_list, nullptr, [&](hal::In& in) { return hc::read_strings(in, v); }) != 0)
        return std::nullopt;
    return v;
}

std::optional<HalCameras::Found> HalCameras::find(const std::string& name) {
    Found f{name, nullptr, {}};
    if (provider_->call(
            hc::get_camera_device_interface, [&](hal::Out& o) { o.str(name); },
            [&](hal::In& in) { return in.remote(f.device, hc::device_iface) && f.device; }) != 0)
        return std::nullopt;
    std::vector<std::uint8_t> blob;
    if (f.device->call(hc::get_camera_characteristics, nullptr,
                       [&](hal::In& in) { return hc::read_metadata(in, blob); }) != 0)
        return std::nullopt;
    auto m = hal::Metadata::parse(blob);
    if (!m)
        return std::nullopt;
    f.chars = std::move(*m);
    return f;
}

int HalCameras::list(std::FILE* out) {
    for (const auto& name : names().value_or(std::vector<std::string>{})) {
        if (auto f = find(name))
            std::fputs(describe(name, f->chars).line().c_str(), out);
    }
    return 0;
}

int HalCameras::run(int sock, const Args& args) {
    const auto all = names();
    if (!all)
        return fail(sock, "the camera provider did not answer");
    for (const auto& name : *all) {
        auto f = find(name);
        if (f && (name == args.camera || location(f->chars) == args.camera)) {
            Session s(sock, args, name, std::move(f->device), std::move(f->chars));
            return s.run();
        }
    }
    return fail(sock, "no " + args.camera + " camera");
}

}  // namespace cam
