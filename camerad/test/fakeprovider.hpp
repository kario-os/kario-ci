// A camera provider for the tests, serving ICameraProvider as a vendor's
// would: a back camera (SENSOR_ORIENTATION 90) and a front one (270), one
// YUV_420_888 stream each into the buffers camerad gives (halcam.hpp's
// Nv12), painted with a test pattern: upright, green along the top quarter,
// red below on the left, blue on the right. A camera's open asks the
// callback its version (AIDL's getInterfaceVersion, as a vendor's provider
// may) and is refused when it says none, or one below 1. The unit tests
// call it through a loopback; phone-hal-fakecamera (fakehal.cpp) serves it
// on the emulator's HAL host.
#pragma once

#include <atomic>
#include <functional>
#include <memory>
#include <string>

#include "parcel.hpp"

namespace fake {

struct Stats {
    std::atomic<int> sessions{0};  // open now
    std::atomic<int> requests{0};
    std::atomic<int> frames{0};
    // log, if set before the provider serves, hears a camera opened, its
    // first frame and why its session ended.
    std::function<void(const std::string&)> log;
};

// provider makes one; all its objects belong to process, so killing that
// takes them down.
std::shared_ptr<hal::Local> provider(std::shared_ptr<hal::Process> process, std::shared_ptr<Stats> stats);

}  // namespace fake
