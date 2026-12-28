#include "gbinder.hpp"

#include <condition_variable>
#include <deque>
#include <map>
#include <mutex>
#include <vector>

#include <gbinder.h>

namespace hal {

namespace {

class Loop {
public:
    Loop() {
        loop_ = g_main_loop_new(nullptr, FALSE);
        thread_ = g_thread_new(
            "phone-gbinder",
            +[](gpointer p) -> gpointer {
                g_main_loop_run(static_cast<GMainLoop*>(p));
                return nullptr;
            },
            loop_);
        // g_main_loop_quit before g_main_loop_run would not stop it.
        run([] {});
    }
    ~Loop() {
        g_main_loop_quit(loop_);
        // The last reference may go on the loop's own thread, which
        // cannot wait for itself: it ends once back in the loop.
        if (here())
            g_thread_unref(thread_);
        else
            g_thread_join(thread_);
        g_main_loop_unref(loop_);
    }
    Loop(const Loop&) = delete;
    Loop& operator=(const Loop&) = delete;

    bool here() const { return g_thread_self() == thread_; }

    // run calls fn on the loop's thread and waits for it.
    void run(const std::function<void()>& fn) {
        if (here()) {
            fn();
            return;
        }
        struct Job {
            const std::function<void()>& fn;
            std::mutex mu;
            std::condition_variable cv;
            bool done = false;
        } job{fn};
        GSource* s = g_idle_source_new();
        g_source_set_callback(
            s,
            +[](gpointer p) -> gboolean {
                auto* j = static_cast<Job*>(p);
                j->fn();
                std::lock_guard l(j->mu);
                j->done = true;
                j->cv.notify_all();
                return G_SOURCE_REMOVE;
            },
            &job, nullptr);
        g_source_attach(s, nullptr);
        g_source_unref(s);
        std::unique_lock l(job.mu);
        job.cv.wait(l, [&] { return job.done; });
    }

private:
    GMainLoop* loop_ = nullptr;
    GThread* thread_ = nullptr;
};

class GbBinder;

class GbOut final : public Out {
public:
    GbOut(GbBinder& b, GBinderWriter w) : b_(b) { stack_.push_back(w); }
    void i32(std::int32_t v) override { gbinder_writer_append_int32(top(), guint32(v)); }
    void i64(std::int64_t v) override { gbinder_writer_append_int64(top(), guint64(v)); }
    void str(std::string_view utf8) override {
        std::u16string u;
        if (!utf16_of(utf8, u)) {
            i32(-1);
            return;
        }
        gbinder_writer_append_string16_utf16(top(), reinterpret_cast<const gunichar2*>(u.data()), gssize(u.size()));
    }
    void bytes(std::span<const std::uint8_t> b) override {
        // libgbinder writes an empty array as a null one.
        if (b.empty())
            i32(0);
        else
            gbinder_writer_append_byte_array(top(), b.data(), gint32(b.size()));
    }
    void fd(int fd) override {
        i32(1);  // not null
        i32(0);  // no comm channel
        gbinder_writer_append_fd(top(), fd);
    }
    void local(const std::shared_ptr<Local>& obj) override;
    void begin() override {
        GBinderWriter sub;
        gbinder_writer_start_parcelable(top(), &sub);
        stack_.push_back(sub);
    }
    void end() override {
        gbinder_writer_finish_parcelable(&stack_.back());
        stack_.pop_back();
    }
    void raw(std::span<const std::uint8_t> data) override {
        gbinder_writer_append_bytes(top(), data.data(), data.size());
    }

private:
    GBinderWriter* top() { return &stack_.back(); }
    GbBinder& b_;
    std::vector<GBinderWriter> stack_;
};

class GbIn final : public In {
public:
    GbIn(std::shared_ptr<GbBinder> b, const GBinderReader& r) : b_(std::move(b)) { stack_.push_back(r); }
    bool i32(std::int32_t& v) override { return gbinder_reader_read_int32(top(), &v); }
    bool i64(std::int64_t& v) override {
        gint64 x;
        if (!gbinder_reader_read_int64(top(), &x))
            return false;
        v = x;
        return true;
    }
    bool opt_str(std::optional<std::string>& v) override {
        const gunichar2* u = nullptr;
        gsize len = 0;
        if (!gbinder_reader_read_nullable_string16_utf16(top(), &u, &len))
            return false;
        if (!u) {
            v.reset();
            return true;
        }
        std::string s;
        if (!utf8_of(std::u16string_view(reinterpret_cast<const char16_t*>(u), len), s))
            return false;
        v = std::move(s);
        return true;
    }
    bool bytes(std::vector<std::uint8_t>& v) override {
        gsize len = 0;
        const auto* p = static_cast<const std::uint8_t*>(gbinder_reader_read_byte_array(top(), &len));
        if (!p)
            return false;
        v.assign(p, p + len);
        return true;
    }
    bool fd(Fd& v) override {
        std::int32_t present, comm;
        if (!i32(present) || present != 1 || !i32(comm))
            return false;
        Fd f(gbinder_reader_read_dup_fd(top()));
        if (!f.ok())
            return false;
        if (comm && !Fd(gbinder_reader_read_dup_fd(top())).ok())
            return false;
        v = std::move(f);
        return true;
    }
    bool remote(std::shared_ptr<Remote>& v, std::string_view iface) override;
    bool begin() override {
        GBinderReader sub;
        gboolean non_null = FALSE;
        if (!gbinder_reader_start_parcelable(top(), &sub, &non_null) || !non_null)
            return false;
        stack_.push_back(sub);
        return true;
    }
    bool end() override {
        if (stack_.size() < 2)
            return false;
        gbinder_reader_finish_parcelable(&stack_.back());
        stack_.pop_back();
        return true;
    }
    std::size_t remaining() const override { return gbinder_reader_bytes_remaining(&stack_.back()); }

private:
    GBinderReader* top() { return &stack_.back(); }
    std::shared_ptr<GbBinder> b_;
    // A parcelable's reader points into its parent's, so they stay put.
    std::deque<GBinderReader> stack_;
};

// GbBinder is the connection to the binder device; everything libgbinder
// is done on its loop's thread.
class GbBinder final : public Binder, public std::enable_shared_from_this<GbBinder> {
public:
    ~GbBinder() override {
        loop.run([this] {
            if (presence_)
                gbinder_servicemanager_remove_handler(sm_, presence_);
            for (auto& [p, e] : locals_)
                gbinder_local_object_drop(e->obj);
            locals_.clear();
            if (sm_)
                gbinder_servicemanager_unref(sm_);
        });
    }

    bool connect(const std::string& device) {
        loop.run([&] { sm_ = gbinder_servicemanager_new2(device.c_str(), "aidl3", "aidl3"); });
        return sm_ != nullptr;
    }

    std::shared_ptr<Remote> service(const std::string& name, std::string_view iface, std::string& err) override;

    bool add(const std::string& name, const std::shared_ptr<Local>& obj, int ms, std::string& err) override {
        bool present = false;
        int status = GBINDER_STATUS_FAILED;
        loop.run([&] {
            present = gbinder_servicemanager_wait(sm_, ms);
            if (present)
                status = gbinder_servicemanager_add_service_sync(sm_, name.c_str(), object(obj));
        });
        if (!present)
            err = "no servicemanager";
        else if (status != GBINDER_STATUS_OK)
            err = "adding " + name + ": status " + std::to_string(status);
        return present && status == GBINDER_STATUS_OK;
    }

    void on_manager_gone(std::function<void()> fn) override {
        loop.run([&] {
            gone_.push_back(std::move(fn));
            if (!presence_)
                presence_ = gbinder_servicemanager_add_presence_handler(sm_, presence, this);
        });
    }

    // object is obj's binder, made the first time it is sent.
    GBinderLocalObject* object(const std::shared_ptr<Local>& obj) {
        auto& e = locals_[obj.get()];
        if (!e) {
            e = std::make_unique<Served>(Served{obj, weak_from_this(), nullptr});
            e->obj = gbinder_servicemanager_new_local_object(sm_, obj->iface().c_str(), serve, e.get());
            gbinder_local_object_set_stability(e->obj, GBINDER_STABILITY_VINTF);
        }
        return e->obj;
    }

    Loop loop;

private:
    struct Served {
        std::shared_ptr<Local> local;
        std::weak_ptr<GbBinder> binder;
        GBinderLocalObject* obj;
    };

    static GBinderLocalReply* serve(GBinderLocalObject* obj, GBinderRemoteRequest* req, guint code, guint flags,
                                    int* status, void* data) {
        (void)flags;
        auto* e = static_cast<Served*>(data);
        auto b = e->binder.lock();
        if (!b || g_strcmp0(gbinder_remote_request_interface(req), e->local->iface().c_str())) {
            *status = GBINDER_STATUS_FAILED;
            return nullptr;
        }
        GBinderReader r;
        gbinder_remote_request_init_reader(req, &r);
        GBinderLocalReply* reply = gbinder_local_object_new_reply(obj);
        GBinderWriter w;
        gbinder_local_reply_init_writer(reply, &w);
        GbIn in(b, r);
        GbOut out(*b, w);
        if (!e->local->serve(code, in, out)) {
            gbinder_local_reply_unref(reply);
            *status = GBINDER_STATUS_FAILED;
            return nullptr;
        }
        *status = GBINDER_STATUS_OK;
        return reply;
    }

    static void presence(GBinderServiceManager* sm, void* p) {
        if (gbinder_servicemanager_is_present(sm))
            return;
        for (auto& fn : static_cast<GbBinder*>(p)->gone_)
            fn();
    }

    GBinderServiceManager* sm_ = nullptr;
    std::map<const Local*, std::unique_ptr<Served>> locals_;
    gulong presence_ = 0;
    std::vector<std::function<void()>> gone_;
};

class GbRemote final : public Remote {
public:
    // GbRemote takes a reference to obj, on the loop's thread.
    GbRemote(std::shared_ptr<GbBinder> b, GBinderRemoteObject* obj, std::string iface)
        : b_(std::move(b)), obj_(obj), iface_(std::move(iface)) {
        b_->loop.run([this] {
            client_ = gbinder_client_new(obj_, iface_.c_str());
            death_ = gbinder_remote_object_add_death_handler(obj_, died, this);
        });
    }

    ~GbRemote() override {
        b_->loop.run([this] {
            gbinder_remote_object_remove_handler(obj_, death_);
            gbinder_client_unref(client_);
            gbinder_remote_object_unref(obj_);
        });
    }

    int call(std::uint32_t code, const std::function<void(Out&)>& write,
             const std::function<bool(In&)>& read) override {
        Wait w{this, &read};
        b_->loop.run([&] {
            GBinderLocalRequest* req = gbinder_client_new_request2(client_, code);
            GBinderWriter wr;
            gbinder_local_request_init_writer(req, &wr);
            if (write) {
                GbOut out(*b_, wr);
                write(out);
            }
            if (!w.waits) {
                // A call from the loop's own thread (a Local serving) cannot
                // wait for the loop.
                int status = 0;
                GBinderRemoteReply* reply = gbinder_client_transact_sync_reply(client_, code, req, &status);
                finish(&w, reply, status);
                if (reply)
                    gbinder_remote_reply_unref(reply);
            } else if (!gbinder_client_transact(
                           client_, code, 0, req,
                           +[](GBinderClient*, GBinderRemoteReply* reply, int status, void* p) {
                               finish(static_cast<Wait*>(p), reply, status);
                           },
                           nullptr, &w)) {
                finish(&w, nullptr, GBINDER_STATUS_FAILED);
            }
            gbinder_local_request_unref(req);
        });
        std::unique_lock l(w.mu);
        w.cv.wait(l, [&] { return w.done; });
        return w.result;
    }

    void on_death(std::function<void()> fn) override {
        std::unique_lock l(mu_);
        if (!dead_) {
            deaths_.push_back(std::move(fn));
            return;
        }
        l.unlock();
        fn();
    }

private:
    struct Wait {
        GbRemote* self;
        const std::function<bool(In&)>* read;
        bool waits = !self->b_->loop.here();
        std::mutex mu;
        std::condition_variable cv;
        bool done = false;
        int result = call_failed;
    };

    // finish reads the reply, on the loop's thread, while the caller waits.
    static void finish(Wait* w, GBinderRemoteReply* reply, int status) {
        int r;
        if (status != GBINDER_STATUS_OK || !reply) {
            r = gbinder_remote_object_is_dead(w->self->obj_) ? call_dead : call_failed;
        } else {
            GBinderReader rd;
            gbinder_remote_reply_init_reader(reply, &rd);
            GbIn in(w->self->b_, rd);
            r = read_status(in);
            if (r == 0 && *w->read && !(*w->read)(in))
                r = call_bad_reply;
        }
        std::lock_guard l(w->mu);
        w->result = r;
        w->done = true;
        w->cv.notify_all();
    }

    static void died(GBinderRemoteObject*, void* p) {
        auto* self = static_cast<GbRemote*>(p);
        std::vector<std::function<void()>> deaths;
        {
            std::lock_guard l(self->mu_);
            self->dead_ = true;
            deaths.swap(self->deaths_);
        }
        for (auto& fn : deaths)
            fn();
    }

    std::shared_ptr<GbBinder> b_;
    GBinderRemoteObject* obj_;
    std::string iface_;
    GBinderClient* client_ = nullptr;
    gulong death_ = 0;
    std::mutex mu_;
    bool dead_ = false;
    std::vector<std::function<void()>> deaths_;
};

void GbOut::local(const std::shared_ptr<Local>& obj) {
    gbinder_writer_append_local_object(top(), obj ? b_.object(obj) : nullptr);
}

bool GbIn::remote(std::shared_ptr<Remote>& v, std::string_view iface) {
    GBinderRemoteObject* obj = nullptr;
    if (!gbinder_reader_read_nullable_object(top(), &obj))
        return false;
    v = obj ? std::make_shared<GbRemote>(b_, obj, std::string(iface)) : nullptr;
    return true;
}

std::shared_ptr<Remote> GbBinder::service(const std::string& name, std::string_view iface, std::string& err) {
    GBinderRemoteObject* obj = nullptr;
    loop.run([&] {
        int status = 0;
        obj = gbinder_servicemanager_get_service_sync(sm_, name.c_str(), &status);
        if (obj && gbinder_remote_object_is_dead(obj))
            obj = nullptr;
        if (obj)
            gbinder_remote_object_ref(obj);
    });
    if (!obj) {
        err = "no " + name;
        return nullptr;
    }
    return std::make_shared<GbRemote>(shared_from_this(), obj, std::string(iface));
}

}  // namespace

std::shared_ptr<Binder> Binder::open(const std::string& device, std::string& err) {
    auto b = std::make_shared<GbBinder>();
    if (!b->connect(device)) {
        err = device + ": not a binder device";
        return nullptr;
    }
    return b;
}

}  // namespace hal
