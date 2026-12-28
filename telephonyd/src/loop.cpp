#include "loop.hpp"

#include <poll.h>

#include <cerrno>
#include <optional>

namespace tel {

void Loop::after(std::chrono::milliseconds delay, Task task) {
    timers_.push(Timer{now() + delay, seq_++, std::move(task)});
}

void Loop::run_due() {
    while (!timers_.empty() && timers_.top().at <= now()) {
        Task t = timers_.top().task;
        timers_.pop();
        t();
    }
}

void Loop::beat(Clock::duration every, Task task) {
    beat_every_ = every;
    beat_ = every > Clock::duration::zero() ? std::move(task) : nullptr;
    beat_at_ = -1;
}

void Loop::run_beat() {
    if (!beat_) return;
    auto at = now().time_since_epoch() / beat_every_;
    if (at == beat_at_) return;
    beat_at_ = at;
    Task t = beat_;
    t();
}

void Loop::advance(std::chrono::milliseconds delay) {
    skew_ += delay;
    run_due();
}

void Loop::run() {
    run_until_stopped();
    stopped_ = false;
}

void Loop::run_until_stopped() {
    while (!stopped_) {
        run_beat();
        run_due();
        if (stopped_) return;
        std::optional<Clock::time_point> wake;
        if (!timers_.empty()) wake = timers_.top().at;
        if (beat_) {
            Clock::time_point next((now().time_since_epoch() / beat_every_ + 1) * beat_every_);
            if (!wake || next < *wake) wake = next;
        }
        int timeout = -1;
        if (wake) {
            // Up: rounded down, the last millisecond before a timer would be
            // spent polling.
            auto wait = std::chrono::ceil<std::chrono::milliseconds>(*wake - now()).count();
            timeout = static_cast<int>(std::max<long long>(0, wait));
        }
        std::map<int, short> events;
        for (const auto& [fd, _] : fds_) events[fd] |= POLLIN;
        for (const auto& [fd, _] : out_fds_) events[fd] |= POLLOUT;
        std::vector<pollfd> pfds;
        for (const auto& [fd, ev] : events) pfds.push_back(pollfd{fd, ev, 0});
        int n = ::poll(pfds.data(), pfds.size(), timeout);
        ++turns_;
        if (n < 0 && errno != EINTR) return;
        for (const auto& p : pfds) {
            // A handler may unwatch other descriptors; look each one up again.
            if (p.revents & ~POLLOUT) {
                if (auto it = fds_.find(p.fd); it != fds_.end()) {
                    Task t = it->second;
                    t();
                }
            }
            if (p.revents & (POLLOUT | POLLERR | POLLHUP)) {
                if (auto it = out_fds_.find(p.fd); it != out_fds_.end()) {
                    Task t = it->second;
                    t();
                }
            }
        }
    }
}

}  // namespace tel
