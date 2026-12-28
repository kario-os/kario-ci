// The ways phone-camerad reaches a camera, behind Backend: libcamera
// (libcamera.cpp) and a vendor's camera provider on the HAL host (hal.cpp,
// through libgbinder: gbinder.cpp). The board picks one: sku.json's
// "camera", which mediad passes as --backend.
#pragma once

#include <cstdio>
#include <memory>
#include <optional>
#include <string>

#include "convert.hpp"

namespace cam {

// The socket to mediad.
constexpr int sock_fd = 3;

struct Args {
    bool list = false;
    std::string camera = "back";
    Size size{1200, 1600};
    int fps = 15;
    std::string backend = "libcamera";
    // Where the provider is: the HAL host's binder device (under /dev, where
    // phone-sandbox lets the helper open a device; its /run is empty) and
    // the ICameraProvider's instance.
    std::string hal_device = "/dev/binderfs/hal";
    std::string hal_instance = "internal/0";
};

std::optional<Args> parse_args(int argc, char** argv);

class Backend {
public:
    virtual ~Backend() = default;
    // list prints the cameras to out, one JSON object a line; the exit
    // status. A backend that cannot start lists none.
    virtual int list(std::FILE* out) = 0;
    // run runs args.camera until sock_fd closes; the exit status.
    virtual int run(const Args& args) = 0;
};

std::unique_ptr<Backend> libcamera_backend();
std::unique_ptr<Backend> hal_backend(const Args& args);

bool send_all(int sock, const std::string& s);
// send_with_fd sends the first byte of line with fd attached, then the rest.
bool send_with_fd(int sock, const std::string& line, int fd);
// fail logs why and sends it as an error line; it returns the exit status.
int fail(int sock, const std::string& why);

}  // namespace cam
