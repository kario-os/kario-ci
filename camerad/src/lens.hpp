// A camera's focus motor: the V4L2 subdevice of the device tree node the
// sensor's node names in lens-focus, moved by its FOCUS_ABSOLUTE control.
// Its driver may power the motor only while the subdevice is open (the
// OnePlus 6T's lc898217xc does), so the helper holds it open only while it
// runs.
#pragma once

#include <optional>
#include <string>

namespace cam {

// lens_node is the device node (/dev/v4l-subdevN) of the lens of the camera
// libcamera names id (its sensor's device tree path, "/base/..."), looked
// up under sys (/sys but in tests); nullopt where there is none.
std::optional<std::string> lens_node(const std::string& sys, const std::string& id);

class Lens {
public:
    Lens() = default;
    Lens(const Lens&) = delete;
    Lens& operator=(const Lens&) = delete;
    Lens(Lens&& o) noexcept { *this = static_cast<Lens&&>(o); }
    Lens& operator=(Lens&& o) noexcept;
    ~Lens();

    // open takes the node's focus control; on failure the lens is closed
    // and err says why.
    static Lens open(const std::string& node, std::string& err);

    bool ok() const { return fd_ >= 0; }
    int min() const { return min_; }
    int max() const { return max_; }
    bool set(int position);

private:
    int fd_ = -1;
    int min_ = 0, max_ = 0;
};

}  // namespace cam
