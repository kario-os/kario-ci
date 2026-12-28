// Frames from libcamera to the surface's RGB: the pixel layouts the software
// ISP writes, the orientation libcamera leaves to the application, and the
// size mediad asked for.
#pragma once

#include <cstdint>
#include <optional>

namespace cam {

// A pixel's bytes in memory, 3 or 4 of them (the fourth unused).
enum class Layout { RGB, BGR, RGBX, BGRX };

// The layout of a DRM fourcc (what libcamera's PixelFormat holds): BGR888
// is R, G, B in memory, XRGB8888 B, G, R, X. nullopt for a format that is
// not packed 8-bit RGB.
std::optional<Layout> layout_of(std::uint32_t fourcc);
int bytes_per_pixel(Layout l);

// An orientation as libcamera's Orientation (EXIF's tag 274) describes a
// buffer: the upright picture turned degrees clockwise, then mirrored.
struct Orient {
    int degrees = 0;
    bool mirror = false;
};
std::optional<Orient> orient_of_exif(int value);

struct Size {
    int w = 0, h = 0;
    bool operator==(const Size&) const = default;
};

// The upright picture's size in a w×h buffer, and the buffer to ask for to
// get an upright w×h.
Size upright(Size buffer, Orient o);
Size buffer_for(Size upright, Orient o);

struct Image {
    const std::uint8_t* data = nullptr;
    int w = 0, h = 0, stride = 0;
    Layout layout = Layout::RGB;
};

// to_rgb fills dst (w×h, 3 bytes a pixel, rows packed) with src upright:
// mirrored back, turned back, then scaled to cover dst (the middle of the
// picture, cropped to dst's shape, nearest pixel).
void to_rgb(const Image& src, Orient o, std::uint8_t* dst, int w, int h);

// A YUV 4:2:0 frame with its chroma interleaved at half the resolution:
// Cb then Cr (NV12), Cr then Cb when vu (NV21). Full-range BT.601, as JFIF
// has it.
struct Yuv {
    const std::uint8_t* y = nullptr;
    const std::uint8_t* uv = nullptr;
    int w = 0, h = 0, stride = 0, uv_stride = 0;
    bool vu = false;
};

// yuv_to_rgb is to_rgb for a YUV frame.
void yuv_to_rgb(const Yuv& src, Orient o, std::uint8_t* dst, int w, int h);

// The focus measure of a buffer: the squared differences of horizontally
// neighbouring green values over the middle third of each side. Larger is
// sharper; it depends on the scene, so only values of one scene compare.
std::uint64_t sharpness(const Image& src);

}  // namespace cam
