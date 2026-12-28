#include "backend.hpp"

#include <cerrno>
#include <cstdlib>
#include <cstring>

#include <sys/socket.h>

#include "proto.hpp"
#include "surface.hpp"

namespace cam {

std::optional<Args> parse_args(int argc, char** argv) {
    Args a;
    for (int i = 1; i < argc; ++i) {
        const std::string arg = argv[i];
        const bool more = i + 1 < argc;
        if (arg == "--list") {
            a.list = true;
        } else if (arg == "--camera" && more) {
            a.camera = argv[++i];
        } else if (arg == "--size" && more) {
            auto s = parse_size(argv[++i]);
            if (!s || long(s->w) * s->h > Surface::max_pixels)
                return std::nullopt;
            a.size = *s;
        } else if (arg == "--fps" && more) {
            a.fps = std::atoi(argv[++i]);
            if (a.fps < 1 || a.fps > 60)
                return std::nullopt;
        } else if (arg == "--backend" && more) {
            a.backend = argv[++i];
            if (a.backend != "libcamera" && a.backend != "hal")
                return std::nullopt;
        } else if (arg == "--hal-device" && more) {
            a.hal_device = argv[++i];
        } else if (arg == "--hal-instance" && more) {
            a.hal_instance = argv[++i];
        } else {
            return std::nullopt;
        }
    }
    return a;
}

bool send_all(int sock, const std::string& s) {
    for (std::size_t at = 0; at < s.size();) {
        const ssize_t n = send(sock, s.data() + at, s.size() - at, MSG_NOSIGNAL);
        if (n < 0 && errno == EINTR)
            continue;
        if (n <= 0)
            return false;
        at += std::size_t(n);
    }
    return true;
}

bool send_with_fd(int sock, const std::string& line, int fd) {
    char control[CMSG_SPACE(sizeof(int))] = {};
    iovec iov{const_cast<char*>(line.data()), 1};
    msghdr m{};
    m.msg_iov = &iov;
    m.msg_iovlen = 1;
    m.msg_control = control;
    m.msg_controllen = sizeof control;
    cmsghdr* c = CMSG_FIRSTHDR(&m);
    c->cmsg_level = SOL_SOCKET;
    c->cmsg_type = SCM_RIGHTS;
    c->cmsg_len = CMSG_LEN(sizeof(int));
    std::memcpy(CMSG_DATA(c), &fd, sizeof fd);
    ssize_t n;
    do {
        n = sendmsg(sock, &m, MSG_NOSIGNAL);
    } while (n < 0 && errno == EINTR);
    return n == 1 && send_all(sock, line.substr(1));
}

int fail(int sock, const std::string& why) {
    std::fprintf(stderr, "phone-camerad: %s\n", why.c_str());
    send_all(sock, Obj().str("error", why).line());
    return 1;
}

}  // namespace cam
