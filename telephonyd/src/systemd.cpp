#include "systemd.hpp"

#include <systemd/sd-daemon.h>

#include <algorithm>
#include <chrono>
#include <cstdint>
#include <cstring>
#include <memory>
#include <print>
#include <utility>

namespace tel {

namespace {

constexpr std::chrono::milliseconds kSteady = std::chrono::minutes(1);

}  // namespace

void reset_restarts_when_steady(Loop& loop) {
    loop.after(kSteady, [] {
        if (int r = sd_notify(0, "RESTART_RESET=1"); r < 0)
            std::println(stderr, "phone-telephonyd: systemd: cannot have the restarts counted again: {}", std::strerror(-r));
    });
}

void pet_watchdog(Loop& loop) {
    std::uint64_t usec = 0;
    if (sd_watchdog_enabled(0, &usec) <= 0) return;
    auto said = std::make_shared<bool>(false);
    loop.beat(std::chrono::microseconds(std::max<std::uint64_t>(usec / 4, 1)), [said] {
        if (int r = sd_notify(0, "WATCHDOG=1"); r < 0 && !std::exchange(*said, true))
            std::println(stderr, "phone-telephonyd: systemd: cannot pet the watchdog: {}; not said again", std::strerror(-r));
    });
}

}  // namespace tel
