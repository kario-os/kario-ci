#include "fakeprovider.hpp"

#include <chrono>
#include <condition_variable>
#include <deque>
#include <map>
#include <mutex>
#include <string>
#include <thread>

#include <sys/mman.h>
#include <sys/stat.h>

#include "aidl.hpp"
#include "halcam.hpp"
#include "metadata.hpp"
#include "provider.hpp"

namespace fake {

namespace {

namespace hc = hal::camera;

constexpr int fps = 60;
constexpr int max_buffers = 3;

struct Config {
    std::string name;
    int orientation;
    std::int32_t facing;
};

// The YUV of the pattern's colours, full-range BT.601.
struct Yuv {
    std::uint8_t y, cb, cr;
};
constexpr Yuv green{150, 44, 21}, red{76, 85, 255}, blue{29, 255, 107};

// color is the pattern at (x, y) of a w×h buffer that is upright once
// turned orientation degrees clockwise (SENSOR_ORIENTATION's meaning).
Yuv color(int x, int y, int w, int h, int orientation) {
    int u = x, v = y, uw = w, uh = h;
    switch (orientation) {
    case 90: u = h - 1 - y, v = x, uw = h, uh = w; break;
    case 180: u = w - 1 - x, v = h - 1 - y; break;
    case 270: u = y, v = w - 1 - x, uw = h, uh = w; break;
    }
    if (v < uh / 4)
        return green;
    return u < uw / 2 ? red : blue;
}

void paint(std::uint8_t* base, const cam::Nv12& n, int orientation) {
    for (int y = 0; y < n.h; ++y)
        for (int x = 0; x < n.w; ++x)
            base[std::size_t(y) * n.stride + x] = color(x, y, n.w, n.h, orientation).y;
    for (int y = 0; y < n.h / 2; ++y)
        for (int x = 0; x < n.w / 2; ++x) {
            const Yuv c = color(2 * x, 2 * y, n.w, n.h, orientation);
            std::uint8_t* p = base + n.uv + std::size_t(y) * n.stride + 2 * x;
            p[0] = c.cb;
            p[1] = c.cr;
        }
}

struct Mapped {
    void* base = MAP_FAILED;
    cam::Nv12 layout;
    // The pattern does not change: a buffer is painted once (an emulator
    // paints 1600×1200 a frame slowly).
    bool painted = false;
};

class Session final : public hal::Local, public std::enable_shared_from_this<Session> {
public:
    Session(std::shared_ptr<hal::Process> p, std::shared_ptr<Stats> stats, std::shared_ptr<std::atomic<bool>> open,
            std::shared_ptr<hal::Remote> cb, Config cfg)
        : Local(hc::session_iface, std::move(p)), stats_(std::move(stats)), open_(std::move(open)),
          cb_(std::move(cb)), cfg_(std::move(cfg)) {
        ++stats_->sessions;
    }

    ~Session() override {
        stop("ended");
        for (auto& [id, m] : buffers_)
            munmap(m.base, m.layout.len);
    }

    // start runs the frames' thread, which holds the session until it ends.
    void start() {
        std::thread([s = shared_from_this()] { s->frames(); }).detach();
    }

    // stop ends the session without waiting for the frames' thread: a close
    // or a death comes on the thread that serves the provider (libgbinder's
    // loop), which the frames' thread may be waiting for in a callback.
    void stop(const char* why) {
        std::shared_ptr<hal::Remote> cb;
        int frames;
        {
            std::lock_guard l(mu_);
            if (stopped_)
                return;
            stopped_ = true;
            cb.swap(cb_);
            frames = frames_;
        }
        cv_.notify_all();
        --stats_->sessions;
        *open_ = false;
        if (stats_->log)
            stats_->log(cfg_.name + ": " + why + " after " + std::to_string(frames) + " frames");
    }

    bool serve(std::uint32_t code, hal::In& in, hal::Out& out) override {
        switch (code) {
        case hc::configure_streams: {
            std::vector<hc::Stream> s;
            if (!hc::read_stream_configuration(in, s))
                return false;
            if (s.size() != 1 || s[0].type != hc::stream_output || s[0].format != hc::format_ycbcr_420_888 ||
                !supported(s[0].width, s[0].height)) {
                hal::reply_error(out, hc::illegal_argument);
                return true;
            }
            std::lock_guard l(mu_);
            stream_ = s[0];
            hal::reply_ok(out);
            hc::write_hal_streams(
                out, {{stream_.id, hc::format_ycbcr_420_888, hc::usage_camera_output, stream_.usage, max_buffers}});
            return true;
        }
        case hc::construct_default_request_settings: {
            std::int32_t t;
            if (!in.i32(t))
                return false;
            hal::Metadata m;
            m.add_bytes(hal::tag::control_capture_intent, {std::uint8_t(t)});
            m.add_bytes(hal::tag::control_mode, {1});
            hal::reply_ok(out);
            hc::write_metadata(out, m.pack());
            return true;
        }
        case hc::process_capture_request: return request(in, out);
        case hc::flush: hal::reply_ok(out); return true;
        case hc::close:
            stop("closed");
            hal::reply_ok(out);
            return true;
        }
        return false;
    }

private:
    static bool supported(int w, int h) { return (w == 1600 && h == 1200) || (w == 640 && h == 480); }

    bool request(hal::In& in, hal::Out& out) {
        std::vector<hc::CaptureRequest> rs;
        std::size_t drop;
        if (!hc::read_capture_requests(in, rs) || !in.count(drop, 8))
            return false;
        std::unique_lock l(mu_);
        if (stopped_) {
            hal::reply_error(out, hc::camera_disconnected);
            return true;
        }
        for (const auto& r : rs) {
            ++stats_->requests;
            if (stream_.width == 0 || (!have_settings_ && r.settings.empty()) || r.outputs.size() != 1 ||
                r.outputs[0].stream != stream_.id || !take(r.outputs[0])) {
                hal::reply_error(out, hc::illegal_argument);
                return true;
            }
            have_settings_ = true;
            pending_.push_back({r.frame, r.outputs[0].id});
        }
        l.unlock();
        cv_.notify_all();
        hal::reply_ok(out);
        out.i32(std::int32_t(rs.size()));
        return true;
    }

    // take keeps a buffer's handle the first time it comes.
    bool take(const hc::StreamBuffer& b) {
        if (b.buffer.fds.empty())
            return buffers_.contains(b.id);
        struct stat st{};
        if (b.id < 1 || buffers_.contains(b.id) || b.buffer.fds.size() != 1 ||
            fstat(b.buffer.fds[0].get(), &st) != 0)
            return false;
        auto n = cam::Nv12::from(b.buffer.ints, std::size_t(st.st_size));
        if (!n || n->w != stream_.width || n->h != stream_.height)
            return false;
        void* base = mmap(nullptr, n->len, PROT_READ | PROT_WRITE, MAP_SHARED, b.buffer.fds[0].get(), 0);
        if (base == MAP_FAILED)
            return false;
        buffers_[b.id] = {base, *n};
        return true;
    }

    void frames() {
        std::unique_lock l(mu_);
        for (;;) {
            cv_.wait(l, [&] { return stopped_ || !pending_.empty(); });
            if (stopped_)
                break;
            if (cv_.wait_for(l, std::chrono::milliseconds(1000 / fps), [&] { return stopped_; }))
                break;
            const auto [frame, id] = pending_.front();
            pending_.pop_front();
            Mapped& m = buffers_[id];
            if (!m.painted) {
                paint(static_cast<std::uint8_t*>(m.base), m.layout, cfg_.orientation);
                m.painted = true;
            }
            auto cb = cb_;
            const bool first = frames_++ == 0;
            l.unlock();
            if (first && stats_->log)
                stats_->log(cfg_.name + ": the first frame, " + std::to_string(m.layout.w) + "x" +
                            std::to_string(m.layout.h));
            send(*cb, frame, id);
            ++stats_->frames;
            // The last reference to the callback may go here, never under mu_.
            cb.reset();
            l.lock();
        }
        for (auto& [id, m] : buffers_)
            munmap(m.base, m.layout.len);
        buffers_.clear();
    }

    static void send(hal::Remote& cb, std::int32_t frame, std::int64_t id) {
        const auto ts =
            std::chrono::duration_cast<std::chrono::nanoseconds>(std::chrono::steady_clock::now().time_since_epoch())
                .count();
        hc::NotifyMsg shutter{true, frame, ts, -1, 0};
        cb.call(hc::notify, [&](hal::Out& o) { hc::write_notify(o, {shutter}); }, nullptr);
        hal::Metadata md;
        md.add_long(hal::tag::sensor_timestamp, ts);
        hc::CaptureResult r;
        r.frame = frame;
        r.metadata = md.pack();
        r.partial = 1;
        hc::StreamBuffer b;
        b.stream = 0;
        b.id = id;
        r.outputs.push_back(std::move(b));
        std::vector<hc::CaptureResult> rs;
        rs.push_back(std::move(r));
        cb.call(hc::process_capture_result, [&](hal::Out& o) { hc::write_capture_results(o, rs); }, nullptr);
    }

    std::shared_ptr<Stats> stats_;
    std::shared_ptr<std::atomic<bool>> open_;
    std::shared_ptr<hal::Remote> cb_;
    Config cfg_;
    std::mutex mu_;
    std::condition_variable cv_;
    bool stopped_ = false, have_settings_ = false;
    int frames_ = 0;
    hc::Stream stream_;
    std::map<std::int64_t, Mapped> buffers_;
    std::deque<std::pair<std::int32_t, std::int64_t>> pending_;
};

class Device final : public hal::Local {
public:
    Device(std::shared_ptr<hal::Process> p, std::shared_ptr<Stats> stats, Config cfg)
        : Local(hc::device_iface, std::move(p)), stats_(std::move(stats)), cfg_(std::move(cfg)) {}

    bool serve(std::uint32_t code, hal::In& in, hal::Out& out) override {
        if (code == hc::get_camera_characteristics) {
            hal::Metadata m;
            m.add_bytes(hal::tag::lens_facing, {std::uint8_t(cfg_.facing)});
            m.add_ints(hal::tag::sensor_orientation, {cfg_.orientation});
            m.add_ints(hal::tag::scaler_stream_configurations,
                       {0x21, 4000, 3000, 0, hc::format_ycbcr_420_888, 640, 480, 0, hc::format_ycbcr_420_888, 1600,
                        1200, 0, hc::format_ycbcr_420_888, 1600, 1200, 1});
            hal::reply_ok(out);
            hc::write_metadata(out, m.pack());
            return true;
        }
        if (code == hc::open) {
            std::shared_ptr<hal::Remote> cb;
            if (!in.remote(cb, hc::callback_iface))
                return false;
            if (!cb) {
                hal::reply_error(out, hc::illegal_argument);
                return true;
            }
            std::int32_t version = 0;
            const int st =
                cb->call(hal::get_interface_version, nullptr, [&](hal::In& i) { return i.i32(version); });
            if (st != 0 || version < hc::callback_version) {
                if (stats_->log)
                    stats_->log(cfg_.name + ": the callback said no version (" + std::to_string(st) + ", " +
                                std::to_string(version) + ")");
                hal::reply_error(out, hc::illegal_argument);
                return true;
            }
            if (open_->exchange(true)) {
                hal::reply_error(out, hc::camera_in_use);
                return true;
            }
            if (stats_->log)
                stats_->log(cfg_.name + ": opened, the callback at version " + std::to_string(version));
            auto s = std::make_shared<Session>(process(), stats_, open_, cb, cfg_);
            // A camera whose process died never closes its session: the
            // camera would stay in use.
            cb->on_death([w = std::weak_ptr<Session>(s)] {
                if (auto s = w.lock())
                    s->stop("the camera's callback died");
            });
            process()->on_death([w = std::weak_ptr<Session>(s)] {
                if (auto s = w.lock())
                    s->stop("the provider died");
            });
            s->start();
            hal::reply_ok(out);
            out.local(s);
            return true;
        }
        return false;
    }

private:
    std::shared_ptr<Stats> stats_;
    Config cfg_;
    std::shared_ptr<std::atomic<bool>> open_ = std::make_shared<std::atomic<bool>>(false);
};

class Provider final : public hal::Local {
public:
    Provider(std::shared_ptr<hal::Process> p, std::shared_ptr<Stats> stats) : Local(hc::provider_iface, p) {
        for (const Config& c : {Config{"device@1.1/internal/0", 90, hc::facing_back},
                                Config{"device@1.1/internal/1", 270, hc::facing_front}})
            devices_[c.name] = std::make_shared<Device>(p, stats, c);
    }

    bool serve(std::uint32_t code, hal::In& in, hal::Out& out) override {
        if (code == hc::get_camera_id_list) {
            std::vector<std::string> names;
            for (const auto& [name, d] : devices_)
                names.push_back(name);
            hal::reply_ok(out);
            hc::write_strings(out, names);
            return true;
        }
        if (code == hc::get_camera_device_interface) {
            std::string name;
            if (!in.str(name))
                return false;
            const auto d = devices_.find(name);
            if (d == devices_.end()) {
                hal::reply_error(out, hc::illegal_argument);
                return true;
            }
            hal::reply_ok(out);
            out.local(d->second);
            return true;
        }
        return false;
    }

private:
    std::map<std::string, std::shared_ptr<hal::Local>> devices_;
};

}  // namespace

std::shared_ptr<hal::Local> provider(std::shared_ptr<hal::Process> process, std::shared_ptr<Stats> stats) {
    return std::make_shared<Provider>(std::move(process), std::move(stats));
}

}  // namespace fake
