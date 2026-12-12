#include "focus.hpp"

#include <algorithm>

namespace cam {

namespace {

std::vector<int> spread(int lo, int hi, int n) {
    std::vector<int> v;
    for (int i = 0; i < n; ++i)
        v.push_back(lo + int(long(hi - lo) * i / (n - 1)));
    return v;
}

}  // namespace

std::optional<int> Focus::frame(std::uint64_t s) {
    if (want_) {
        want_ = false;
        fine_ = false;
        best_ = 0;
        best_pos_ = min_;
        return start(spread(min_, max_, coarse_steps));
    }
    switch (state_) {
    case State::Idle:
        return std::nullopt;
    case State::Focused:
        ++since_;
        if (since_ > hold && s * 2 < focused_) {
            if (++lost_ >= lost_frames)
                want_ = true;
        } else {
            lost_ = 0;
        }
        return std::nullopt;
    case State::Sweeping:
        break;
    }
    if (wait_ > 0) {
        --wait_;
        return std::nullopt;
    }
    if (s > best_) {
        best_ = s;
        best_pos_ = plan_[at_];
    }
    if (++at_ < plan_.size())
        return next();
    if (!fine_) {
        fine_ = true;
        const int step = (max_ - min_) / (coarse_steps - 1);
        return start(spread(std::max(min_, best_pos_ - step), std::min(max_, best_pos_ + step), fine_steps));
    }
    state_ = State::Focused;
    focused_ = best_;
    since_ = lost_ = 0;
    ++sweeps_;
    if (pos_ == best_pos_)
        return std::nullopt;
    pos_ = best_pos_;
    return pos_;
}

std::optional<int> Focus::start(std::vector<int> plan) {
    plan_ = std::move(plan);
    at_ = 0;
    state_ = State::Sweeping;
    return next();
}

std::optional<int> Focus::next() {
    wait_ = settle;
    const int p = plan_[at_];
    if (p == pos_)
        return std::nullopt;
    pos_ = p;
    return p;
}

}  // namespace cam
