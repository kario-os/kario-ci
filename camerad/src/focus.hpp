// Contrast autofocus for a lens libcamera does not drive (the simple
// pipeline has no focus algorithm): the lens steps through its range, then
// through the step around the sharpest position in finer steps, and stays
// at the sharpest. It sweeps again when asked (the scanner, finding no
// code), or when the picture keeps less than half the sharpness it was
// focused at (the scene changed).
#pragma once

#include <cstdint>
#include <optional>
#include <vector>

namespace cam {

class Focus {
public:
    enum class State { Idle, Sweeping, Focused };

    // Frames left alone after the lens moves (it travels, and a frame
    // already being exposed shows the old position).
    static constexpr int settle = 2;
    static constexpr int coarse_steps = 10;
    static constexpr int fine_steps = 7;
    // Frames after a sweep before a loss of sharpness sweeps again, and
    // how many frames in a row the loss must last.
    static constexpr int hold = 30;
    static constexpr int lost_frames = 8;

    Focus(int min, int max) : min_(min), max_(max > min ? max : min) {}

    // trigger starts a sweep; the next frame() moves the lens.
    void trigger() { want_ = true; }
    // frame takes the sharpness of a frame shot at the position last
    // returned, and returns where to move the lens, if anywhere.
    std::optional<int> frame(std::uint64_t sharpness);

    State state() const { return state_; }
    int position() const { return pos_; }
    // How many sweeps finished.
    int sweeps() const { return sweeps_; }

private:
    std::optional<int> start(std::vector<int> plan);
    std::optional<int> next();

    int min_, max_;
    State state_ = State::Idle;
    bool want_ = false;
    bool fine_ = false;
    int pos_ = -1;
    int wait_ = 0;
    std::vector<int> plan_;
    std::size_t at_ = 0;
    std::uint64_t best_ = 0;
    int best_pos_ = 0;
    std::uint64_t focused_ = 0;
    int since_ = 0;
    int lost_ = 0;
    int sweeps_ = 0;
};

}  // namespace cam
