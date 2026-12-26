#include "lens.hpp"

#include <cerrno>
#include <cstdint>
#include <cstring>
#include <filesystem>
#include <fstream>

#include <fcntl.h>
#include <linux/videodev2.h>
#include <sys/ioctl.h>
#include <unistd.h>

namespace cam {

namespace {

// A device tree cell (a phandle): 4 bytes, big endian.
std::optional<std::uint32_t> read_cell(const std::filesystem::path& p) {
    std::ifstream f(p, std::ios::binary);
    unsigned char b[4];
    if (!f.read(reinterpret_cast<char*>(b), 4))
        return std::nullopt;
    return std::uint32_t(b[0]) << 24 | std::uint32_t(b[1]) << 16 | std::uint32_t(b[2]) << 8 | b[3];
}

}  // namespace

std::optional<std::string> lens_node(const std::string& sys, const std::string& id) {
    if (!id.starts_with("/base/") || id.find("..") != std::string::npos)
        return std::nullopt;
    const auto lens = read_cell(std::filesystem::path(sys + "/firmware/devicetree" + id) / "lens-focus");
    if (!lens)
        return std::nullopt;
    std::error_code ec;
    for (const auto& e : std::filesystem::directory_iterator(sys + "/class/video4linux", ec)) {
        const std::string name = e.path().filename().string();
        if (!name.starts_with("v4l-subdev"))
            continue;
        if (read_cell(e.path() / "device" / "of_node" / "phandle") == lens)
            return "/dev/" + name;
    }
    return std::nullopt;
}

Lens& Lens::operator=(Lens&& o) noexcept {
    if (this != &o) {
        if (fd_ >= 0)
            close(fd_);
        fd_ = o.fd_, min_ = o.min_, max_ = o.max_;
        o.fd_ = -1;
    }
    return *this;
}

Lens::~Lens() {
    if (fd_ >= 0)
        close(fd_);
}

Lens Lens::open(const std::string& node, std::string& err) {
    Lens l;
    l.fd_ = ::open(node.c_str(), O_RDWR | O_CLOEXEC);
    if (l.fd_ < 0) {
        err = node + ": " + std::strerror(errno);
        return l;
    }
    v4l2_queryctrl q{};
    q.id = V4L2_CID_FOCUS_ABSOLUTE;
    if (ioctl(l.fd_, VIDIOC_QUERYCTRL, &q) != 0 || q.flags & V4L2_CTRL_FLAG_DISABLED || q.maximum <= q.minimum) {
        err = node + ": no focus control";
        return Lens();
    }
    l.min_ = q.minimum, l.max_ = q.maximum;
    return l;
}

bool Lens::set(int position) {
    v4l2_control c{};
    c.id = V4L2_CID_FOCUS_ABSOLUTE;
    c.value = position;
    return ioctl(fd_, VIDIOC_S_CTRL, &c) == 0;
}

}  // namespace cam
