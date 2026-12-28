// Binder parcels as AIDL's NDK backend lays them out (Android 11 and later,
// libgbinder's "aidl3"), behind Out and In, and the objects calls go to:
// Remote (the other side's) and Local (ours). The libgbinder transport
// (gbinder.cpp) and Parcel, an in-memory one (the tests, the fake
// provider's loopback), lay them out alike.
#pragma once

#include <cstddef>
#include <cstdint>
#include <functional>
#include <memory>
#include <mutex>
#include <optional>
#include <span>
#include <string>
#include <string_view>
#include <vector>

namespace hal {

// Fd owns a file descriptor.
class Fd {
public:
    Fd() = default;
    explicit Fd(int fd) : fd_(fd) {}
    Fd(const Fd&) = delete;
    Fd& operator=(const Fd&) = delete;
    Fd(Fd&& o) noexcept : fd_(o.release()) {}
    Fd& operator=(Fd&& o) noexcept;
    ~Fd();
    int get() const { return fd_; }
    int release();
    bool ok() const { return fd_ >= 0; }

private:
    int fd_ = -1;
};

class Local;
class Remote;

// Out writes a parcel's values in order.
class Out {
public:
    virtual ~Out() = default;
    virtual void i32(std::int32_t v) = 0;
    virtual void i64(std::int64_t v) = 0;
    // A String, UTF-16 on the wire.
    virtual void str(std::string_view utf8) = 0;
    // A byte[].
    virtual void bytes(std::span<const std::uint8_t> b) = 0;
    // A non-null ParcelFileDescriptor: the parcel holds a duplicate.
    virtual void fd(int fd) = 0;
    // An interface of ours; nullptr writes a null binder.
    virtual void local(const std::shared_ptr<Local>& obj) = 0;
    // begin and end bracket a non-null parcelable: its marker and size.
    virtual void begin() = 0;
    virtual void end() = 0;
    // What a parcel of the HAL host's holds (halhost/src/parcel.h): plain
    // data, 4-byte aligned, no objects.
    virtual void raw(std::span<const std::uint8_t> data) = 0;
    void boolean(bool v) { i32(v ? 1 : 0); }
};

// In reads them; each read is false on a short or malformed parcel.
class In {
public:
    virtual ~In() = default;
    virtual bool i32(std::int32_t& v) = 0;
    virtual bool i64(std::int64_t& v) = 0;
    // A String, nullopt for a null one.
    virtual bool opt_str(std::optional<std::string>& v) = 0;
    // A non-null String.
    bool str(std::string& v);
    // A non-null byte[].
    virtual bool bytes(std::vector<std::uint8_t>& v) = 0;
    // A non-null ParcelFileDescriptor, duplicated for the caller.
    virtual bool fd(Fd& v) = 0;
    // A binder serving iface (calls carry its name): nullptr for a null one.
    virtual bool remote(std::shared_ptr<Remote>& v, std::string_view iface) = 0;
    // begin fails on a null parcelable; end skips the fields a newer
    // version of it added.
    virtual bool begin() = 0;
    virtual bool end() = 0;
    bool boolean(bool& v);
    // count reads an array's length, refusing one that cannot fit in what
    // is left at min_size bytes an element.
    bool count(std::size_t& n, std::size_t min_size);
    virtual std::size_t remaining() const = 0;
};

// What Remote::call returns besides 0 and a ServiceSpecificException's
// code (positive): negative errnos.
enum : int {
    call_dead = -32,       // -EPIPE: the object's process is gone
    call_failed = -5,      // -EIO: the transaction failed
    call_bad_reply = -71,  // -EPROTO
    call_exception = -121, // -EREMOTEIO: an exception but a service-specific one
};

// Remote is an object of the other side.
class Remote {
public:
    virtual ~Remote() = default;
    // call is a two-way call: write writes the arguments, read reads the
    // results after the reply's status. 0, the code of a
    // ServiceSpecificException, or one of call_*.
    virtual int call(std::uint32_t code, const std::function<void(Out&)>& write,
                     const std::function<bool(In&)>& read) = 0;
    // on_death is called once, on some thread, when the object's process
    // dies (at once if it has).
    virtual void on_death(std::function<void()> fn) = 0;
};

// Process is where Locals live, for the loopback: once killed, calls to
// its objects fail and their deaths are told.
class Process {
public:
    void kill();
    bool alive() const;
    void on_death(std::function<void()> fn);

private:
    mutable std::mutex mu_;
    bool alive_ = true;
    std::vector<std::function<void()>> deaths_;
};

// Local is an object of ours the other side calls.
class Local {
public:
    explicit Local(std::string iface, std::shared_ptr<Process> process = nullptr);
    virtual ~Local() = default;
    const std::string& iface() const { return iface_; }
    const std::shared_ptr<Process>& process() const { return process_; }
    // serve answers a call, the status first (reply_ok, reply_error);
    // false fails the transaction (an unknown code, a malformed request).
    virtual bool serve(std::uint32_t code, In& in, Out& out) = 0;

private:
    std::string iface_;
    std::shared_ptr<Process> process_;
};

void reply_ok(Out& out);
// A ServiceSpecificException with code.
void reply_error(Out& out, std::int32_t code);
// read_status reads a reply's status: 0, a ServiceSpecificException's
// code, or call_exception / call_bad_reply.
int read_status(In& in);

bool utf16_of(std::string_view utf8, std::u16string& out);
bool utf8_of(std::u16string_view utf16, std::string& out);

// Parcel is a parcel in memory as the kernel's binder carries one: 4-byte
// aligned little-endian data, and its objects (flat_binder_object, 24
// bytes) listed by offset. A binder written is a Local; read back it is a
// Remote calling that Local in this process (loopback).
class Parcel {
public:
    struct Object {
        std::size_t at;
        Fd fd;
        std::shared_ptr<Local> local;
    };

    std::unique_ptr<Out> writer();
    std::unique_ptr<In> reader() const;
    const std::vector<std::uint8_t>& data() const { return data_; }
    const std::vector<Object>& objects() const { return objects_; }

private:
    friend class ParcelOut;
    friend class ParcelIn;
    std::vector<std::uint8_t> data_;
    std::vector<Object> objects_;
};

// The stability AIDL writes after each binder since Android 11: what a
// vendor process asks of the objects it calls.
constexpr std::int32_t stability_vintf = 0x3f;

// loopback is a Remote whose calls go to obj through Parcels, dead once
// obj's process is killed.
std::shared_ptr<Remote> loopback(std::shared_ptr<Local> obj);

}  // namespace hal
