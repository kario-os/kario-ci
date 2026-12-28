// phone-hal-fakecamera [device]: the tests' camera provider (fakeprovider.hpp)
// as a service of the HAL host's binder, standing in for a vendor's on the
// emulator (yocto/kas/camerahal-qemu.yml): it registers
// android.hardware.camera.provider.ICameraProvider/internal/0 with the
// servicemanager through libgbinder (gbinder.hpp) and serves it until the
// servicemanager goes (systemd starts it again, to register with the next)
// or SIGTERM.

#include <cstdio>
#include <memory>
#include <string>

#include <pthread.h>
#include <signal.h>
#include <unistd.h>

#include "backend.hpp"
#include "fakeprovider.hpp"
#include "gbinder.hpp"
#include "provider.hpp"

int main(int argc, char** argv) {
    const cam::Args defaults;
    const std::string device = argc > 1 ? argv[1] : defaults.hal_device;
    const std::string name = std::string(hal::camera::provider_iface) + "/" + defaults.hal_instance;
    // Blocked before any thread starts, so that every thread has them
    // blocked and sigwait takes them.
    sigset_t set;
    sigemptyset(&set);
    sigaddset(&set, SIGTERM);
    sigaddset(&set, SIGINT);
    sigaddset(&set, SIGUSR1);
    pthread_sigmask(SIG_BLOCK, &set, nullptr);
    signal(SIGPIPE, SIG_IGN);
    std::string err;
    auto b = hal::Binder::open(device, err);
    if (!b) {
        std::fprintf(stderr, "phone-hal-fakecamera: %s\n", err.c_str());
        return 1;
    }
    auto process = std::make_shared<hal::Process>();
    auto stats = std::make_shared<fake::Stats>();
    stats->log = [](const std::string& s) { std::fprintf(stderr, "phone-hal-fakecamera: %s\n", s.c_str()); };
    if (!b->add(name, fake::provider(process, stats), 5000, err)) {
        std::fprintf(stderr, "phone-hal-fakecamera: %s: %s\n", device.c_str(), err.c_str());
        return 1;
    }
    b->on_manager_gone([] { kill(getpid(), SIGUSR1); });
    std::fprintf(stderr, "phone-hal-fakecamera: %s on %s (process %d)\n", name.c_str(), device.c_str(), int(getpid()));
    int sig = 0;
    sigwait(&set, &sig);
    if (sig == SIGUSR1)
        std::fprintf(stderr, "phone-hal-fakecamera: the servicemanager went\n");
    process->kill();
    return sig == SIGUSR1 ? 1 : 0;
}
