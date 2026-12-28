// The hal backend's cameras: those of a vendor's camera provider
// (provider.hpp), whatever carries its calls (libgbinder on the phone,
// hal.cpp; a loopback in the tests). One YUV_420_888 stream into buffers
// of camerad's own, turned into the surface's RGB like libcamera's frames.
#pragma once

#include <cstdint>
#include <cstdio>
#include <memory>
#include <optional>
#include <span>
#include <string>
#include <vector>

#include "backend.hpp"
#include "convert.hpp"
#include "metadata.hpp"
#include "parcel.hpp"

namespace cam {

// The buffers camerad gives the provider: a memfd each, NV12 (h rows of
// stride bytes of Y, then the rows of CbCr), the handle's ints {width,
// height, stride, CbCr offset}. A vendor's provider wants its gralloc's
// buffers instead (24-sku-framework.md §8.10.4).
struct Nv12 {
    int w = 0, h = 0, stride = 0;
    std::size_t uv = 0, len = 0;

    static Nv12 of(int w, int h);
    // from reads a handle's ints for a memfd of size bytes.
    static std::optional<Nv12> from(std::span<const std::int32_t> ints, std::size_t size);
    std::vector<std::int32_t> ints() const;
};

// choose_size picks from SCALER_AVAILABLE_STREAM_CONFIGURATIONS the
// smallest YUV_420_888 output at least want, else the largest.
std::optional<Size> choose_size(const std::vector<std::int32_t>& configs, Size want);
// The buffer's orientation of a camera of SENSOR_ORIENTATION degrees.
Orient orient_of_sensor(std::int64_t degrees);
int exif_of(Orient o);

class HalCameras {
public:
    explicit HalCameras(std::shared_ptr<hal::Remote> provider) : provider_(std::move(provider)) {}
    int list(std::FILE* out);
    int run(int sock, const Args& args);

private:
    struct Found {
        std::string name;
        std::shared_ptr<hal::Remote> device;
        hal::Metadata chars;
    };
    std::optional<std::vector<std::string>> names();
    std::optional<Found> find(const std::string& name);

    std::shared_ptr<hal::Remote> provider_;
};

}  // namespace cam
