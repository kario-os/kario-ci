// The libcamera backend: the camera through libcamera (the simple pipeline
// and the software ISP where Linux drives no ISP), its frames upright into
// the surface at most --fps a second, and the lens focused where the sensor
// has one.

#include <algorithm>
#include <cerrno>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <deque>
#include <map>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <vector>

#include <linux/dma-buf.h>
#include <poll.h>
#include <sys/eventfd.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <unistd.h>

#include <libcamera/libcamera.h>

#include "backend.hpp"
#include "convert.hpp"
#include "focus.hpp"
#include "lens.hpp"
#include "proto.hpp"
#include "surface.hpp"

using namespace libcamera;

namespace {

using cam::Args;
using cam::sock_fd;
// Frames before the first focus sweep: the exposure settles first.
constexpr int focus_after = 10;

std::string location(const Camera& c) {
    switch (c.properties().get(properties::Location).value_or(-1)) {
    case properties::LocationFront: return "front";
    case properties::LocationBack: return "back";
    case properties::LocationExternal: return "external";
    }
    return "unknown";
}

cam::Obj describe(const Camera& c) {
    cam::Obj o;
    o.str("id", c.id())
        .str("model", c.properties().get(properties::Model).value_or(c.id()))
        .str("location", location(c))
        .num("rotation", c.properties().get(properties::Rotation).value_or(0));
    return o;
}

bool send_all(const std::string& s) { return cam::send_all(sock_fd, s); }
bool send_with_fd(const std::string& line, int fd) { return cam::send_with_fd(sock_fd, line, fd); }
int fail(const std::string& why) { return cam::fail(sock_fd, why); }

void dma_sync(int fd, std::uint64_t flags) {
    dma_buf_sync s{flags};
    ioctl(fd, DMA_BUF_IOCTL_SYNC, &s);
}

class Runner {
public:
    Runner(std::shared_ptr<Camera> camera, const Args& args) : camera_(std::move(camera)), args_(args) {}
    ~Runner();
    int run();

private:
    struct Mapped {
        int fd;
        void* base;
        std::size_t len;
        const std::uint8_t* data;
    };

    std::string configure();
    void completed(Request* r);
    void gone();
    void frame(Request* r);

    std::shared_ptr<Camera> camera_;
    Args args_;
    bool acquired_ = false, started_ = false;
    std::unique_ptr<CameraConfiguration> config_;
    std::unique_ptr<FrameBufferAllocator> alloc_;
    std::vector<std::unique_ptr<Request>> requests_;
    std::map<const FrameBuffer*, Mapped> maps_;
    cam::Layout layout_ = cam::Layout::RGB;
    cam::Orient orient_;
    cam::Surface surf_;
    cam::Lens lens_;
    std::optional<cam::Focus> focus_;
    int reported_ = 0;
    std::uint32_t seq_ = 0;
    std::uint64_t frames_ = 0, last_ = 0;

    int efd_ = -1;
    std::mutex mu_;
    std::deque<Request*> done_;
    bool lost_ = false;
};

Runner::~Runner() {
    if (started_)
        camera_->stop();
    camera_->requestCompleted.disconnect(this);
    camera_->disconnected.disconnect(this);
    requests_.clear();
    for (auto& [fb, m] : maps_)
        munmap(m.base, m.len);
    alloc_.reset();
    if (acquired_)
        camera_->release();
    if (efd_ >= 0)
        close(efd_);
}

// configure sets the camera up; it returns why it could not.
std::string Runner::configure() {
    if (camera_->acquire() != 0)
        return "the camera is in use";
    acquired_ = true;
    config_ = camera_->generateConfiguration({StreamRole::Viewfinder});
    if (!config_ || config_->empty())
        return "the camera has no viewfinder stream";
    StreamConfiguration& sc = config_->at(0);
    const auto have = sc.formats().pixelformats();
    for (PixelFormat p : {formats::XBGR8888, formats::BGR888, formats::XRGB8888, formats::RGB888, formats::ABGR8888,
                          formats::ARGB8888}) {
        if (std::find(have.begin(), have.end(), p) != have.end()) {
            sc.pixelFormat = p;
            break;
        }
    }
    // The orientation libcamera cannot give (it rotates only by flipping
    // the sensor) is known once a configuration is validated; the buffer
    // is then asked for in the shape that turns into the size wanted.
    config_->orientation = Orientation::Rotate0;
    sc.size = Size(args_.size.w, args_.size.h);
    if (config_->validate() == CameraConfiguration::Invalid)
        return "no configuration of the camera works";
    auto o = cam::orient_of_exif(int(config_->orientation));
    const cam::Size want = cam::buffer_for(args_.size, o.value_or(cam::Orient{}));
    sc.size = Size(want.w, want.h);
    if (config_->validate() == CameraConfiguration::Invalid)
        return "no configuration of the camera works";
    o = cam::orient_of_exif(int(config_->orientation));
    auto layout = cam::layout_of(sc.pixelFormat.fourcc());
    if (!o || !layout)
        return "the camera gives " + sc.pixelFormat.toString() + ", not packed RGB";
    orient_ = *o;
    layout_ = *layout;
    if (camera_->configure(config_.get()) != 0)
        return "the camera did not take its configuration";
    alloc_ = std::make_unique<FrameBufferAllocator>(camera_);
    if (alloc_->allocate(sc.stream()) <= 0)
        return "no buffers for the camera";
    for (const auto& b : alloc_->buffers(sc.stream())) {
        const FrameBuffer::Plane& p = b->planes()[0];
        const off_t end = lseek(p.fd.get(), 0, SEEK_END);
        const std::size_t len = end > 0 ? std::size_t(end) : p.offset + p.length;
        void* base = mmap(nullptr, len, PROT_READ, MAP_SHARED, p.fd.get(), 0);
        if (base == MAP_FAILED)
            return std::string("mapping a buffer: ") + std::strerror(errno);
        maps_[b.get()] = {p.fd.get(), base, len, static_cast<const std::uint8_t*>(base) + p.offset};
        auto r = camera_->createRequest();
        if (!r || r->addBuffer(sc.stream(), b.get()) != 0)
            return "no requests for the camera";
        requests_.push_back(std::move(r));
    }
    std::string err;
    surf_ = cam::Surface::create(args_.size.w, args_.size.h, err);
    if (!surf_.ok())
        return err;
    if (auto node = cam::lens_node("/sys", camera_->id())) {
        lens_ = cam::Lens::open(*node, err);
        if (lens_.ok())
            focus_.emplace(lens_.min(), lens_.max());
        else
            std::fprintf(stderr, "phone-camerad: the lens: %s\n", err.c_str());
    }
    return "";
}

void Runner::completed(Request* r) {
    std::lock_guard l(mu_);
    done_.push_back(r);
    const std::uint64_t one = 1;
    [[maybe_unused]] ssize_t n = write(efd_, &one, sizeof one);
}

void Runner::gone() {
    std::lock_guard l(mu_);
    lost_ = true;
    const std::uint64_t one = 1;
    [[maybe_unused]] ssize_t n = write(efd_, &one, sizeof one);
}

void Runner::frame(Request* r) {
    if (r->status() == Request::RequestCancelled)
        return;
    FrameBuffer* fb = r->buffers().begin()->second;
    const StreamConfiguration& sc = config_->at(0);
    if (fb->metadata().status == FrameMetadata::FrameSuccess) {
        const Mapped& m = maps_[fb];
        dma_sync(m.fd, DMA_BUF_SYNC_START | DMA_BUF_SYNC_READ);
        const cam::Image img{m.data, int(sc.size.width), int(sc.size.height), int(sc.stride), layout_};
        if (focus_) {
            if (++frames_ == focus_after)
                focus_->trigger();
            if (auto p = focus_->frame(cam::sharpness(img)))
                lens_.set(*p);
            if (focus_->sweeps() != reported_) {
                reported_ = focus_->sweeps();
                send_all(cam::Obj().raw("focus", cam::Obj().num("position", focus_->position()).json()).line());
            }
        }
        const std::uint64_t period = 1000000000ull / std::uint64_t(args_.fps);
        const std::uint64_t ts = fb->metadata().timestamp;
        if (seq_ == 0 || ts - last_ >= period - period / 4) {
            last_ = ts;
            cam::to_rgb(img, orient_, surf_.back(), surf_.w(), surf_.h());
            surf_.publish(++seq_);
        }
        dma_sync(m.fd, DMA_BUF_SYNC_END | DMA_BUF_SYNC_READ);
    }
    r->reuse(Request::ReuseBuffers);
    camera_->queueRequest(r);
}

int Runner::run() {
    efd_ = eventfd(0, EFD_CLOEXEC | EFD_NONBLOCK);
    if (efd_ < 0)
        return fail(std::string("eventfd: ") + std::strerror(errno));
    if (std::string why = configure(); !why.empty())
        return fail(why);
    camera_->requestCompleted.connect(this, &Runner::completed);
    camera_->disconnected.connect(this, &Runner::gone);
    if (camera_->start() != 0)
        return fail("the camera did not start");
    started_ = true;
    for (auto& r : requests_) {
        if (camera_->queueRequest(r.get()) != 0)
            return fail("the camera took no request");
    }
    const StreamConfiguration& sc = config_->at(0);
    cam::Obj hello = describe(*camera_);
    hello.num("w", surf_.w())
        .num("h", surf_.h())
        .str("format", sc.pixelFormat.toString())
        .str("buffer", sc.size.toString())
        .num("orientation", int(config_->orientation))
        .flag("lens", focus_.has_value());
    if (!send_with_fd(cam::Obj().raw("hello", hello.json()).line(), surf_.fd()))
        return 1;
    cam::Lines lines;
    pollfd fds[2] = {{sock_fd, POLLIN, 0}, {efd_, POLLIN, 0}};
    for (;;) {
        if (poll(fds, 2, -1) < 0) {
            if (errno == EINTR)
                continue;
            return fail(std::string("poll: ") + std::strerror(errno));
        }
        if (fds[0].revents) {
            char buf[256];
            const ssize_t n = read(sock_fd, buf, sizeof buf);
            if (n < 0 && errno == EINTR)
                continue;
            if (n <= 0)
                return 0;
            for (const std::string& l : lines.feed(std::string_view(buf, std::size_t(n)))) {
                if (l == "focus" && focus_)
                    focus_->trigger();
            }
        }
        if (fds[1].revents) {
            std::uint64_t count;
            [[maybe_unused]] ssize_t n = read(efd_, &count, sizeof count);
            std::deque<Request*> done;
            bool lost;
            {
                std::lock_guard l(mu_);
                done.swap(done_);
                lost = lost_;
            }
            if (lost)
                return fail("the camera went away");
            for (Request* r : done)
                frame(r);
        }
    }
}

class Libcamera final : public cam::Backend {
public:
    int list(std::FILE* out) override {
        auto cm = std::make_unique<CameraManager>();
        if (cm->start() != 0)
            return 0;
        for (const auto& c : cm->cameras())
            std::fputs(describe(*c).line().c_str(), out);
        cm->stop();
        return 0;
    }

    int run(const Args& args) override {
        auto cm = std::make_unique<CameraManager>();
        if (cm->start() != 0)
            return fail("libcamera did not start");
        int status = 0;
        std::shared_ptr<Camera> camera;
        for (const auto& c : cm->cameras()) {
            if (c->id() == args.camera || location(*c) == args.camera) {
                camera = c;
                break;
            }
        }
        if (!camera) {
            status = fail("no " + args.camera + " camera");
        } else {
            Runner r(std::move(camera), args);
            status = r.run();
        }
        cm->stop();
        return status;
    }
};

}  // namespace

std::unique_ptr<cam::Backend> cam::libcamera_backend() { return std::make_unique<Libcamera>(); }
