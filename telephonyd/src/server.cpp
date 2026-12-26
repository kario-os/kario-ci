#include "server.hpp"

#include <pwd.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <unistd.h>

#include <algorithm>
#include <cerrno>
#include <chrono>
#include <cstring>
#include <format>
#include <print>
#include <span>
#include <vector>

namespace tel {

namespace {

// What each service in telephonyd's group calls and hears (programs/smsd,
// programs/nfcd, programs/audiod, by svc's names); sim.sms is the
// simulated modem's alone, which smsd's simulated MMSC delivers through.
constexpr std::string_view smsd_calls[] = {"subscribe", "status", "sms.send", "sms.pending", "sms.ack", "sms.legacy",
                                           "sms.legacy_drop", "apn.mms", "mms.connect", "mms.disconnect", "sim.sms"};
constexpr std::string_view smsd_hears[] = {"status", "sms", "cb"};
constexpr std::string_view nfcd_calls[] = {"subscribe", "uicc.open", "uicc.transmit", "uicc.close", "uicc.state", "uicc.dir"};
constexpr std::string_view nfcd_hears[] = {"uicc"};
constexpr std::string_view audiod_calls[] = {"subscribe", "calls"};
constexpr std::string_view audiod_hears[] = {"call"};

bool listed(std::span<const std::string_view> list, std::string_view name) { return std::ranges::find(list, name) != list.end(); }

}  // namespace

Callers Callers::of_system() {
    auto uid = [](const char* name) {
        const passwd* p = ::getpwnam(name);
        return p ? p->pw_uid : nobody;
    };
    Callers c;
    c.smsd = uid("phone-smsd");
    c.nfcd = uid("phone-nfcd");
    c.audiod = uid("phone-audiod");
    return c;
}

bool Callers::may_call(uid_t uid, std::string_view method) const {
    if (uid == nobody) return false;
    if (uid == root || uid == self) return true;
    if (uid == smsd) return listed(smsd_calls, method);
    if (uid == nfcd) return listed(nfcd_calls, method);
    if (uid == audiod) return listed(audiod_calls, method);
    return false;
}

bool Callers::may_hear(uid_t uid, std::string_view event) const {
    if (uid == nobody) return false;
    if (uid == root || uid == self) return true;
    if (uid == smsd) return listed(smsd_hears, event);
    if (uid == nfcd) return listed(nfcd_hears, event);
    if (uid == audiod) return listed(audiod_hears, event);
    return false;
}

constexpr size_t max_line = 1 << 20;
// A client's next request waits while this much of its answers does.
constexpr size_t pause_at = 64 << 10;
constexpr size_t max_pending = 4 << 20;
constexpr std::chrono::milliseconds accept_pause{100};

Server::~Server() {
    for (const auto& [fd, _] : clients_) ::close(fd);
    if (listen_fd_ >= 0) {
        ::close(listen_fd_);
        ::unlink(path_.c_str());
    }
}

std::expected<void, std::string> Server::listen(const std::string& path) {
    sockaddr_un addr{};
    if (path.size() >= sizeof(addr.sun_path)) return std::unexpected("socket path too long");
    addr.sun_family = AF_UNIX;
    std::memcpy(addr.sun_path, path.c_str(), path.size() + 1);
    ::unlink(path.c_str());
    listen_fd_ = ::socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0);
    if (listen_fd_ < 0) return std::unexpected(std::format("socket: {}", std::strerror(errno)));
    if (::bind(listen_fd_, reinterpret_cast<sockaddr*>(&addr), sizeof(addr)) < 0)
        return std::unexpected(std::format("bind {}: {}", path, std::strerror(errno)));
    // Only the shell (root), telephonyd's own user and the services in its
    // group may connect, each to call what Callers gives it; apps, in no
    // such group, reach telephonyd through the shell's broker.
    ::chmod(path.c_str(), 0660);
    if (::listen(listen_fd_, 16) < 0) return std::unexpected(std::format("listen: {}", std::strerror(errno)));
    path_ = path;
    loop_.watch(listen_fd_, [this] { accept_one(); });
    return {};
}

void Server::accept_one() {
    int fd = ::accept4(listen_fd_, nullptr, nullptr, SOCK_CLOEXEC | SOCK_NONBLOCK);
    if (fd < 0) {
        int err = errno;
        if (err == EINTR || err == ECONNABORTED || err == EAGAIN || err == EWOULDBLOCK) return;
        // EMFILE, ENFILE, ENOBUFS, ENOMEM (and whatever else lasts): the
        // connection stays queued and the socket readable, and the loop
        // would turn at full speed on it.
        if (!accept_failing_)
            std::println(stderr, "phone-telephonyd: cannot accept connections: {}; trying again every {} ms", std::strerror(err),
                         accept_pause.count());
        accept_failing_ = true;
        loop_.unwatch_readable(listen_fd_);
        loop_.after(accept_pause, [this] { loop_.watch(listen_fd_, [this] { accept_one(); }); });
        return;
    }
    accept_failing_ = false;
    ucred peer{};
    socklen_t len = sizeof(peer);
    if (::getsockopt(fd, SOL_SOCKET, SO_PEERCRED, &peer, &len) != 0 || len != sizeof(peer)) {
        ::close(fd);
        return;
    }
    clients_[fd] = Client{.serial = ++next_serial_, .uid = peer.uid};
    loop_.watch(fd, [this, fd] { read_from(fd); });
}

void Server::drop(int fd) {
    auto it = clients_.find(fd);
    if (it == clients_.end()) return;
    std::uint64_t serial = it->second.serial;
    loop_.unwatch(fd);
    clients_.erase(it);
    ::close(fd);
    if (gone_) gone_(serial);
}

// False when the client is to be dropped: gone, or max_pending behind.
bool Server::write_line(int fd, const json::Value& v) {
    auto it = clients_.find(fd);
    if (it == clients_.end()) return false;
    Client& c = it->second;
    bool waiting = !c.out.empty();
    c.out += json::dump(v);
    c.out += '\n';
    if (c.out.size() > max_pending) return false;
    return waiting || flush(fd);
}

// Writes what the socket takes now; the rest goes when it is writable.
bool Server::flush(int fd) {
    Client& c = clients_[fd];
    size_t off = 0;
    while (off < c.out.size()) {
        ssize_t n = ::send(fd, c.out.data() + off, c.out.size() - off, MSG_NOSIGNAL);
        if (n < 0 && errno == EINTR) continue;
        if (n < 0 && (errno == EAGAIN || errno == EWOULDBLOCK)) break;
        if (n <= 0) return false;
        off += static_cast<size_t>(n);
    }
    c.out.erase(0, off);
    if (c.out.empty()) loop_.unwatch_writable(fd);
    else loop_.watch_writable(fd, [this, fd] { on_writable(fd); });
    return true;
}

void Server::on_writable(int fd) {
    if (!flush(fd)) {
        drop(fd);
        return;
    }
    Client& c = clients_[fd];
    if (c.paused && c.out.size() < pause_at) {
        c.paused = false;
        loop_.watch(fd, [this, fd] { read_from(fd); });
        serve_lines(fd);
    }
}

bool Server::connected(int fd, std::uint64_t serial) const {
    auto it = clients_.find(fd);
    return it != clients_.end() && it->second.serial == serial;
}

void Server::respond(int fd, std::uint64_t serial, const json::Value& v) {
    if (connected(fd, serial) && !write_line(fd, v)) drop(fd);
}

void Server::read_from(int fd) {
    char buf[8192];
    ssize_t n = ::read(fd, buf, sizeof(buf));
    if (n < 0 && (errno == EAGAIN || errno == EWOULDBLOCK || errno == EINTR)) return;
    if (n <= 0) {
        drop(fd);
        return;
    }
    Client& c = clients_[fd];
    c.in.append(buf, static_cast<size_t>(n));
    if (c.in.size() > max_line) {
        drop(fd);
        return;
    }
    serve_lines(fd);
}

void Server::serve_lines(int fd) {
    std::uint64_t serial = clients_[fd].serial;
    size_t nl;
    // Writing a reply or an event can drop the client.
    while (connected(fd, serial) && (nl = clients_[fd].in.find('\n')) != std::string::npos) {
        if (clients_[fd].out.size() >= pause_at) {
            clients_[fd].paused = true;
            loop_.unwatch_readable(fd);
            return;
        }
        std::string line = clients_[fd].in.substr(0, nl);
        clients_[fd].in.erase(0, nl + 1);
        auto req = json::parse(line);
        if (!req || !req->is_object()) {
            respond(fd, serial, json::Object{{"ok", false}, {"err", req ? std::string("request is not an object") : req.error()}});
            continue;
        }
        json::Value id = req->num("id");
        std::string method = req->str("method");
        json::Value params = req->find("params") ? *req->find("params") : json::Value(json::Object{});
        if (uid_t uid = clients_[fd].uid; !callers_.may_call(uid, method)) {
            std::println(stderr, "phone-telephonyd: uid {} may not call {}", uid, method);
            respond(fd, serial, json::Object{{"id", id}, {"ok", false}, {"err", std::format("{} is not for this caller", method)}});
            continue;
        }
        if (method == "subscribe") {
            clients_[fd].subscribed = true;
            respond(fd, serial, json::Object{{"id", id}, {"ok", true}});
            continue;
        }
        handler_(method, params, [this, fd, serial, id](std::expected<json::Value, std::string> r) {
            json::Object resp{{"id", id}, {"ok", r.has_value()}};
            if (r) resp["result"] = std::move(*r);
            else resp["err"] = r.error();
            respond(fd, serial, resp);
        }, serial);
    }
}

void Server::broadcast(const json::Value& event) {
    std::string name = event.str("event");
    std::vector<int> dead;
    for (auto& [fd, c] : clients_)
        if (c.subscribed && callers_.may_hear(c.uid, name) && !write_line(fd, event)) dead.push_back(fd);
    for (int fd : dead) drop(fd);
}

}  // namespace tel
