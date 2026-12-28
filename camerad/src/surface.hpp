// The writer's side of a Kario surface (media/surface.go): a memfd holding a
// 32-byte header ("PHSURF1\0", width, height, the latest slot, the two
// slots' frame numbers, little endian) and two slots of width × height × 3
// bytes of RGB. The writer fills the slot not shown, then flips. The size is
// sealed, so the reader's mapping stays valid whatever the writer does.
#pragma once

#include <cstddef>
#include <cstdint>
#include <string>

namespace cam {

class Surface {
public:
    // The most pixels a surface holds (media.NewSurface's bound).
    static constexpr long max_pixels = 1920L * 1080L;

    Surface() = default;
    Surface(const Surface&) = delete;
    Surface& operator=(const Surface&) = delete;
    Surface(Surface&& o) noexcept { *this = static_cast<Surface&&>(o); }
    Surface& operator=(Surface&& o) noexcept;
    ~Surface();

    // create makes a w×h surface; on failure the surface is empty and err
    // says why.
    static Surface create(int w, int h, std::string& err);

    bool ok() const { return mem_ != nullptr; }
    int fd() const { return fd_; }
    int w() const { return w_; }
    int h() const { return h_; }
    // The slot to fill next.
    std::uint8_t* back();
    // publish makes the slot back() returned the latest, as frame seq.
    void publish(std::uint32_t seq);

private:
    void reset();

    int fd_ = -1;
    int w_ = 0, h_ = 0;
    std::uint8_t* mem_ = nullptr;
    std::size_t len_ = 0;
};

}  // namespace cam
