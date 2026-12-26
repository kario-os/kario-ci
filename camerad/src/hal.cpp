// The hal backend on the phone: the provider's calls through libgbinder
// (gbinder.hpp) on the HAL host's binder device.

#include <cstdio>
#include <memory>
#include <string>

#include "backend.hpp"
#include "gbinder.hpp"
#include "halcam.hpp"
#include "provider.hpp"

namespace hal {

namespace {

class Hal final : public cam::Backend {
public:
    explicit Hal(const cam::Args& a) : device_(a.hal_device), instance_(a.hal_instance) {}

    int list(std::FILE* out) override {
        std::string err;
        auto p = provider(err);
        if (!p) {
            std::fprintf(stderr, "phone-camerad: %s\n", err.c_str());
            return 0;
        }
        return cam::HalCameras(p).list(out);
    }

    int run(const cam::Args& args) override {
        std::string err;
        auto p = provider(err);
        if (!p)
            return cam::fail(cam::sock_fd, err);
        return cam::HalCameras(p).run(cam::sock_fd, args);
    }

private:
    std::shared_ptr<Remote> provider(std::string& err) {
        auto b = Binder::open(device_, err);
        if (!b)
            return nullptr;
        return b->service(std::string(camera::provider_iface) + "/" + instance_, camera::provider_iface, err);
    }

    std::string device_, instance_;
};

}  // namespace

}  // namespace hal

std::unique_ptr<cam::Backend> cam::hal_backend(const Args& args) { return std::make_unique<hal::Hal>(args); }
