#include "parcel.hpp"

#include <cstring>
#include <utility>

#include <unistd.h>

namespace hal {

namespace {

// flat_binder_object's types (linux/android/binder.h).
constexpr std::uint32_t type_binder = 0x73622a85;
constexpr std::uint32_t type_fd = 0x66642a85;
constexpr std::size_t object_size = 24;
constexpr std::uint32_t accepts_fds = 0x100;
// binder::Status's exception codes.
constexpr std::int32_t ex_service_specific = -8;

}  // namespace

Fd& Fd::operator=(Fd&& o) noexcept {
    if (this != &o) {
        if (fd_ >= 0)
            close(fd_);
        fd_ = o.release();
    }
    return *this;
}

Fd::~Fd() {
    if (fd_ >= 0)
        close(fd_);
}

int Fd::release() { return std::exchange(fd_, -1); }

bool In::str(std::string& v) {
    std::optional<std::string> o;
    if (!opt_str(o) || !o)
        return false;
    v = std::move(*o);
    return true;
}

bool In::boolean(bool& v) {
    std::int32_t i;
    if (!i32(i))
        return false;
    v = i != 0;
    return true;
}

bool In::count(std::size_t& n, std::size_t min_size) {
    std::int32_t i;
    if (!i32(i) || i < 0 || std::size_t(i) > remaining() / (min_size ? min_size : 1))
        return false;
    n = std::size_t(i);
    return true;
}

void reply_ok(Out& out) { out.i32(0); }

void reply_error(Out& out, std::int32_t code) {
    out.i32(ex_service_specific);
    out.str("");
    out.i32(0);  // no remote stack trace header
    out.i32(code);
}

int read_status(In& in) {
    std::int32_t ex, header, code;
    std::optional<std::string> message;
    if (!in.i32(ex))
        return call_bad_reply;
    if (ex == 0)
        return 0;
    if (ex != ex_service_specific)
        return call_exception;
    if (!in.opt_str(message) || !in.i32(header) || header != 0 || !in.i32(code))
        return call_bad_reply;
    return code > 0 ? code : call_exception;
}

bool utf16_of(std::string_view s, std::u16string& out) {
    out.clear();
    for (std::size_t i = 0; i < s.size();) {
        const auto b = std::uint8_t(s[i]);
        char32_t c;
        std::size_t n;
        if (b < 0x80)
            c = b, n = 1;
        else if ((b & 0xe0) == 0xc0)
            c = b & 0x1f, n = 2;
        else if ((b & 0xf0) == 0xe0)
            c = b & 0x0f, n = 3;
        else if ((b & 0xf8) == 0xf0)
            c = b & 0x07, n = 4;
        else
            return false;
        if (i + n > s.size())
            return false;
        for (std::size_t k = 1; k < n; ++k) {
            const auto t = std::uint8_t(s[i + k]);
            if ((t & 0xc0) != 0x80)
                return false;
            c = c << 6 | (t & 0x3f);
        }
        static constexpr char32_t least[] = {0, 0, 0x80, 0x800, 0x10000};
        if (c < least[n] || c > 0x10ffff || (c >= 0xd800 && c < 0xe000))
            return false;
        if (c >= 0x10000) {
            out.push_back(char16_t(0xd800 + ((c - 0x10000) >> 10)));
            out.push_back(char16_t(0xdc00 + ((c - 0x10000) & 0x3ff)));
        } else {
            out.push_back(char16_t(c));
        }
        i += n;
    }
    return true;
}

bool utf8_of(std::u16string_view u, std::string& out) {
    out.clear();
    for (std::size_t i = 0; i < u.size(); ++i) {
        char32_t c = u[i];
        if (c >= 0xd800 && c < 0xdc00) {
            if (i + 1 == u.size() || u[i + 1] < 0xdc00 || u[i + 1] >= 0xe000)
                return false;
            c = 0x10000 + ((c - 0xd800) << 10) + (u[++i] - 0xdc00);
        } else if (c >= 0xdc00 && c < 0xe000) {
            return false;
        }
        if (c < 0x80) {
            out.push_back(char(c));
        } else if (c < 0x800) {
            out.push_back(char(0xc0 | c >> 6));
            out.push_back(char(0x80 | (c & 0x3f)));
        } else if (c < 0x10000) {
            out.push_back(char(0xe0 | c >> 12));
            out.push_back(char(0x80 | (c >> 6 & 0x3f)));
            out.push_back(char(0x80 | (c & 0x3f)));
        } else {
            out.push_back(char(0xf0 | c >> 18));
            out.push_back(char(0x80 | (c >> 12 & 0x3f)));
            out.push_back(char(0x80 | (c >> 6 & 0x3f)));
            out.push_back(char(0x80 | (c & 0x3f)));
        }
    }
    return true;
}

void Process::kill() {
    std::vector<std::function<void()>> deaths;
    {
        std::lock_guard l(mu_);
        if (!alive_)
            return;
        alive_ = false;
        deaths.swap(deaths_);
    }
    for (auto& fn : deaths)
        fn();
}

bool Process::alive() const {
    std::lock_guard l(mu_);
    return alive_;
}

void Process::on_death(std::function<void()> fn) {
    {
        std::lock_guard l(mu_);
        if (alive_) {
            deaths_.push_back(std::move(fn));
            return;
        }
    }
    fn();
}

Local::Local(std::string iface, std::shared_ptr<Process> process)
    : iface_(std::move(iface)), process_(process ? std::move(process) : std::make_shared<Process>()) {}

class ParcelOut final : public Out {
public:
    explicit ParcelOut(Parcel& p) : p_(p) {}

    void i32(std::int32_t v) override { put(&v, 4); }
    void i64(std::int64_t v) override { put(&v, 8); }

    void str(std::string_view utf8) override {
        std::u16string u;
        if (!utf16_of(utf8, u)) {
            i32(-1);
            return;
        }
        i32(std::int32_t(u.size()));
        u.push_back(0);
        put(u.data(), u.size() * 2);
        pad();
    }

    void bytes(std::span<const std::uint8_t> b) override {
        i32(std::int32_t(b.size()));
        put(b.data(), b.size());
        pad();
    }

    void fd(int fd) override {
        i32(1);  // not null
        i32(0);  // no comm channel
        const std::size_t at = p_.data_.size();
        object(type_fd, 0, std::uint64_t(fd), 1);
        p_.objects_.push_back({at, Fd(dup(fd)), nullptr});
    }

    void local(const std::shared_ptr<Local>& obj) override {
        if (!obj) {
            object(type_binder, 0, 0, 0);
            i32(0);
            return;
        }
        const std::size_t at = p_.data_.size();
        object(type_binder, accepts_fds, p_.objects_.size() + 1, 0);
        p_.objects_.push_back({at, Fd(), obj});
        i32(stability_vintf);
    }

    void begin() override {
        i32(1);
        starts_.push_back(p_.data_.size());
        i32(0);
    }

    void end() override {
        const std::size_t at = starts_.back();
        starts_.pop_back();
        const auto size = std::int32_t(p_.data_.size() - at);
        std::memcpy(&p_.data_[at], &size, 4);
    }

    void raw(std::span<const std::uint8_t> data) override {
        put(data.data(), data.size());
        pad();
    }

private:
    void put(const void* b, std::size_t n) {
        const auto* c = static_cast<const std::uint8_t*>(b);
        if (n)
            p_.data_.insert(p_.data_.end(), c, c + n);
    }
    void pad() { p_.data_.resize((p_.data_.size() + 3) & ~std::size_t(3)); }
    void object(std::uint32_t type, std::uint32_t flags, std::uint64_t value, std::uint64_t cookie) {
        put(&type, 4);
        put(&flags, 4);
        put(&value, 8);
        put(&cookie, 8);
    }

    Parcel& p_;
    std::vector<std::size_t> starts_;
};

class ParcelIn final : public In {
public:
    explicit ParcelIn(const Parcel& p) : p_(p) {}

    bool i32(std::int32_t& v) override { return get(&v, 4); }
    bool i64(std::int64_t& v) override { return get(&v, 8); }

    bool opt_str(std::optional<std::string>& v) override {
        std::int32_t n;
        if (!i32(n))
            return false;
        if (n == -1) {
            v.reset();
            return true;
        }
        if (n < 0 || std::size_t(n) >= remaining() / 2)
            return false;
        std::u16string u(std::size_t(n) + 1, 0);
        if (!get(u.data(), u.size() * 2) || u.back() != 0 || !skip_pad())
            return false;
        u.pop_back();
        std::string s;
        if (!utf8_of(u, s))
            return false;
        v = std::move(s);
        return true;
    }

    bool bytes(std::vector<std::uint8_t>& v) override {
        std::int32_t n;
        if (!i32(n) || n < 0 || std::size_t(n) > remaining())
            return false;
        v.resize(std::size_t(n));
        return get(v.data(), v.size()) && skip_pad();
    }

    bool fd(Fd& v) override {
        std::int32_t present, comm;
        if (!i32(present) || present != 1 || !i32(comm))
            return false;
        const Parcel::Object* o = object(type_fd);
        if (!o || !o->fd.ok())
            return false;
        if (comm && !object(type_fd))
            return false;
        v = Fd(dup(o->fd.get()));
        return v.ok();
    }

    bool remote(std::shared_ptr<Remote>& v, std::string_view iface) override {
        std::int32_t stability;
        if (const Parcel::Object* o = at_object()) {
            if (!o->local || o->local->iface() != iface || !object(type_binder))
                return false;
            v = loopback(o->local);
        } else {
            std::uint32_t type;
            std::uint64_t rest[2] = {1, 1};
            std::uint32_t flags;
            if (!get(&type, 4) || !get(&flags, 4) || !get(rest, 16) || type != type_binder || rest[0] != 0)
                return false;
            v = nullptr;
        }
        return i32(stability);
    }

    bool begin() override {
        std::int32_t present, size;
        if (!i32(present) || present != 1)
            return false;
        const std::size_t at = pos_;
        if (!i32(size) || size < 4 || std::size_t(size) > limit() - at)
            return false;
        ends_.push_back(at + std::size_t(size));
        return true;
    }

    bool end() override {
        if (ends_.empty() || pos_ > ends_.back())
            return false;
        pos_ = ends_.back();
        ends_.pop_back();
        return true;
    }

    std::size_t remaining() const override { return limit() - pos_; }

private:
    std::size_t limit() const { return ends_.empty() ? p_.data_.size() : ends_.back(); }

    // get reads plain data, never across an object.
    bool get(void* out, std::size_t n) {
        if (n > remaining())
            return false;
        if (n == 0)
            return true;
        for (const auto& o : p_.objects_)
            if (o.at < pos_ + n && pos_ < o.at + object_size)
                return false;
        std::memcpy(out, p_.data_.data() + pos_, n);
        pos_ += n;
        return true;
    }

    bool skip_pad() {
        const std::size_t to = (pos_ + 3) & ~std::size_t(3);
        if (to > limit())
            return false;
        pos_ = to;
        return true;
    }

    const Parcel::Object* at_object() const {
        for (const auto& o : p_.objects_)
            if (o.at == pos_)
                return &o;
        return nullptr;
    }

    // object reads the object at the position, of type.
    const Parcel::Object* object(std::uint32_t type) {
        const Parcel::Object* o = at_object();
        if (!o || object_size > remaining())
            return nullptr;
        std::uint32_t t;
        std::memcpy(&t, p_.data_.data() + pos_, 4);
        if (t != type)
            return nullptr;
        pos_ += object_size;
        return o;
    }

    const Parcel& p_;
    std::size_t pos_ = 0;
    std::vector<std::size_t> ends_;
};

std::unique_ptr<Out> Parcel::writer() { return std::make_unique<ParcelOut>(*this); }
std::unique_ptr<In> Parcel::reader() const { return std::make_unique<ParcelIn>(*this); }

namespace {

class LoopRemote final : public Remote {
public:
    explicit LoopRemote(std::shared_ptr<Local> obj) : obj_(std::move(obj)) {}

    int call(std::uint32_t code, const std::function<void(Out&)>& write,
             const std::function<bool(In&)>& read) override {
        const auto& proc = obj_->process();
        if (!proc->alive())
            return call_dead;
        Parcel req, rep;
        if (write)
            write(*req.writer());
        const bool served = obj_->serve(code, *req.reader(), *rep.writer());
        if (!proc->alive())
            return call_dead;
        if (!served)
            return call_failed;
        auto in = rep.reader();
        if (int st = read_status(*in); st != 0)
            return st;
        if (read && !read(*in))
            return call_bad_reply;
        return 0;
    }

    void on_death(std::function<void()> fn) override { obj_->process()->on_death(std::move(fn)); }

private:
    std::shared_ptr<Local> obj_;
};

}  // namespace

std::shared_ptr<Remote> loopback(std::shared_ptr<Local> obj) { return std::make_shared<LoopRemote>(std::move(obj)); }

}  // namespace hal
