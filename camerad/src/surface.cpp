#include "surface.hpp"

#include <atomic>
#include <cerrno>
#include <cstring>

#include <fcntl.h>
#include <sys/mman.h>
#include <unistd.h>

namespace cam {

namespace {

constexpr std::size_t header = 32;

void put32(std::uint8_t* p, std::uint32_t v) {
    for (int i = 0; i < 4; ++i)
        p[i] = std::uint8_t(v >> (8 * i));
}

std::atomic_ref<std::uint32_t> word(std::uint8_t* mem, std::size_t at) {
    return std::atomic_ref<std::uint32_t>(*reinterpret_cast<std::uint32_t*>(mem + at));
}

}  // namespace

Surface& Surface::operator=(Surface&& o) noexcept {
    if (this != &o) {
        reset();
        fd_ = o.fd_, w_ = o.w_, h_ = o.h_, mem_ = o.mem_, len_ = o.len_;
        o.fd_ = -1, o.mem_ = nullptr, o.len_ = 0;
    }
    return *this;
}

Surface::~Surface() { reset(); }

void Surface::reset() {
    if (mem_)
        munmap(mem_, len_);
    if (fd_ >= 0)
        close(fd_);
    mem_ = nullptr, fd_ = -1, len_ = 0;
}

Surface Surface::create(int w, int h, std::string& err) {
    Surface s;
    if (w <= 0 || h <= 0 || long(w) * h > max_pixels) {
        err = "bad surface size " + std::to_string(w) + "x" + std::to_string(h);
        return s;
    }
    s.w_ = w, s.h_ = h;
    s.len_ = header + 2 * std::size_t(w) * h * 3;
    s.fd_ = memfd_create("phone-surface", MFD_CLOEXEC | MFD_ALLOW_SEALING);
    if (s.fd_ < 0 || ftruncate(s.fd_, off_t(s.len_)) != 0 ||
        fcntl(s.fd_, F_ADD_SEALS, F_SEAL_SHRINK | F_SEAL_GROW | F_SEAL_SEAL) != 0) {
        err = std::string("surface: ") + std::strerror(errno);
        return Surface();
    }
    void* m = mmap(nullptr, s.len_, PROT_READ | PROT_WRITE, MAP_SHARED, s.fd_, 0);
    if (m == MAP_FAILED) {
        err = std::string("surface: ") + std::strerror(errno);
        return Surface();
    }
    s.mem_ = static_cast<std::uint8_t*>(m);
    std::memcpy(s.mem_, "PHSURF1\0", 8);
    put32(s.mem_ + 8, std::uint32_t(w));
    put32(s.mem_ + 12, std::uint32_t(h));
    return s;
}

std::uint8_t* Surface::back() {
    const std::uint32_t next = 1 - (word(mem_, 16).load(std::memory_order_acquire) & 1);
    return mem_ + header + next * std::size_t(w_) * h_ * 3;
}

void Surface::publish(std::uint32_t seq) {
    const std::uint32_t next = 1 - (word(mem_, 16).load(std::memory_order_acquire) & 1);
    word(mem_, 20 + 4 * next).store(seq, std::memory_order_release);
    word(mem_, 16).store(next, std::memory_order_release);
}

}  // namespace cam
