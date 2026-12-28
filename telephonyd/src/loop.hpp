// Single-threaded event loop: readable and writable file descriptors and
// timers. All of telephonyd runs on it, so no state needs locking.
#pragma once

#include <chrono>
#include <cstdint>
#include <functional>
#include <map>
#include <queue>
#include <vector>

namespace tel {

class Loop {
public:
    using Clock = std::chrono::steady_clock;
    using Task = std::function<void()>;

    void watch(int fd, Task on_readable) { fds_[fd] = std::move(on_readable); }
    void unwatch_readable(int fd) { fds_.erase(fd); }
    void watch_writable(int fd, Task on_writable) { out_fds_[fd] = std::move(on_writable); }
    void unwatch_writable(int fd) { out_fds_.erase(fd); }
    // Both ways.
    void unwatch(int fd) {
        fds_.erase(fd);
        out_fds_.erase(fd);
    }
    void after(std::chrono::milliseconds delay, Task task);
    // task from the loop's own turn, with no timer or handler running: at
    // the first turn, then at the first turn in each later whole `every` of
    // the clock (since its epoch: the same moments in every process), the
    // loop waking for it when nothing else does. A timer or handler that
    // does not return holds it back with the loop; advance() runs none.
    // One at a time; an `every` of zero or less removes it.
    void beat(Clock::duration every, Task task);
    // Until stop(); it may run again after.
    void run();
    void stop() { stopped_ = true; }

    Clock::time_point now() const { return Clock::now() + skew_; }
    // Tests: move the clock forward and run whatever became due.
    void advance(std::chrono::milliseconds delay);
    // Tests: how many times it has waited for a descriptor or a timer.
    std::uint64_t turns() const { return turns_; }

private:
    struct Timer {
        Clock::time_point at;
        std::uint64_t seq;
        Task task;
        bool operator>(const Timer& o) const { return at != o.at ? at > o.at : seq > o.seq; }
    };
    void run_due();
    void run_beat();
    void run_until_stopped();

    std::priority_queue<Timer, std::vector<Timer>, std::greater<>> timers_;
    std::map<int, Task> fds_;
    std::map<int, Task> out_fds_;
    std::uint64_t seq_ = 0;
    std::uint64_t turns_ = 0;
    Clock::duration skew_{};
    bool stopped_ = false;
    Task beat_;
    Clock::duration beat_every_{};
    Clock::rep beat_at_ = -1;
};

}  // namespace tel
