// The parcels' transport on a binder device through libgbinder ("aidl3", as
// halhost/ speaks): the hal backend's calls to a vendor's camera provider
// (hal.cpp), and the fake provider's service on the emulator's HAL host
// (test/fakehal.cpp). A thread of its own runs GLib's default main context,
// where libgbinder delivers replies, the other side's calls and deaths, and
// touches every libgbinder object. A call is sent from that thread and
// waited for on the caller's, so the other side can call back while one is
// pending (a provider's processCaptureRequest may wait until a result was
// taken). A Local's serve runs on that thread: it must not wait for a call
// another thread makes.
#pragma once

#include <functional>
#include <memory>
#include <string>
#include <string_view>

#include "parcel.hpp"

namespace hal {

class Binder {
public:
    virtual ~Binder() = default;
    // open connects to the servicemanager of device; nullptr, and why in
    // err, without one.
    static std::shared_ptr<Binder> open(const std::string& device, std::string& err);
    // service is the object registered as name, called as iface; nullptr
    // and err without one.
    virtual std::shared_ptr<Remote> service(const std::string& name, std::string_view iface, std::string& err) = 0;
    // add registers obj as name once the servicemanager is there, waiting
    // up to ms for it; false and err when it was not, or refused.
    virtual bool add(const std::string& name, const std::shared_ptr<Local>& obj, int ms, std::string& err) = 0;
    // on_manager_gone calls fn, on the loop's thread, when the
    // servicemanager goes away: what was registered went with it.
    virtual void on_manager_gone(std::function<void()> fn) = 0;
};

}  // namespace hal
