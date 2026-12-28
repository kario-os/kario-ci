#include "provider.hpp"

namespace hal::camera {

namespace {

// An array's elements take at least this many bytes each: a parcelable's
// marker and size.
constexpr std::size_t min_parcelable = 8;

template <class T, class Fn>
void write_array(Out& o, const std::vector<T>& v, Fn write) {
    o.i32(std::int32_t(v.size()));
    for (const T& e : v)
        write(o, e);
}

template <class T, class Fn>
bool read_array(In& in, std::vector<T>& v, Fn read) {
    std::size_t n;
    if (!in.count(n, min_parcelable))
        return false;
    v.clear();
    v.resize(n);
    for (T& e : v)
        if (!read(in, e))
            return false;
    return true;
}

// skip_array skips an array of parcelables.
bool skip_array(In& in) {
    std::size_t n;
    if (!in.count(n, min_parcelable))
        return false;
    for (std::size_t i = 0; i < n; ++i)
        if (!in.begin() || !in.end())
            return false;
    return true;
}

void write_handle(Out& o, const NativeHandle& h) {
    o.begin();
    o.i32(std::int32_t(h.fds.size()));
    for (const Fd& f : h.fds)
        o.fd(f.get());
    o.i32(std::int32_t(h.ints.size()));
    for (std::int32_t i : h.ints)
        o.i32(i);
    o.end();
}

bool read_handle(In& in, NativeHandle& h) {
    std::size_t n;
    if (!in.begin() || !in.count(n, 8))
        return false;
    h.fds.clear();
    for (std::size_t i = 0; i < n; ++i) {
        Fd f;
        if (!in.fd(f))
            return false;
        h.fds.push_back(std::move(f));
    }
    if (!in.count(n, 4))
        return false;
    h.ints.assign(n, 0);
    for (std::int32_t& i : h.ints)
        if (!in.i32(i))
            return false;
    return in.end();
}

void write_buffer(Out& o, const StreamBuffer& b) {
    o.begin();
    o.i32(b.stream);
    o.i64(b.id);
    write_handle(o, b.buffer);
    o.i32(b.status);
    write_handle(o, {});
    write_handle(o, b.release);
    o.end();
}

bool read_buffer(In& in, StreamBuffer& b) {
    NativeHandle acquire;
    return in.begin() && in.i32(b.stream) && in.i64(b.id) && read_handle(in, b.buffer) && in.i32(b.status) &&
           read_handle(in, acquire) && read_handle(in, b.release) && in.end();
}

void write_stream(Out& o, const Stream& s) {
    o.begin();
    o.i32(s.id);
    o.i32(s.type);
    o.i32(s.width);
    o.i32(s.height);
    o.i32(s.format);
    o.i64(s.usage);
    o.i32(s.dataspace);
    o.i32(s.rotation);
    o.str("");  // physicalCameraId
    o.i32(0);   // bufferSize
    o.i32(s.group);
    o.i32(1);  // sensorPixelModesUsed: DEFAULT
    o.i32(0);
    o.i64(dynamic_range_standard);
    o.i64(0);  // useCase: DEFAULT
    o.end();
}

bool read_stream(In& in, Stream& s) {
    std::string physical;
    std::int32_t buffer_size;
    std::size_t modes;
    std::int64_t range, use;
    if (!in.begin() || !in.i32(s.id) || !in.i32(s.type) || !in.i32(s.width) || !in.i32(s.height) ||
        !in.i32(s.format) || !in.i64(s.usage) || !in.i32(s.dataspace) || !in.i32(s.rotation) || !in.str(physical) ||
        !in.i32(buffer_size) || !in.i32(s.group) || !in.count(modes, 4))
        return false;
    for (std::size_t i = 0; i < modes; ++i) {
        std::int32_t m;
        if (!in.i32(m))
            return false;
    }
    return in.i64(range) && in.i64(use) && in.end();
}

}  // namespace

void write_metadata(Out& o, const std::vector<std::uint8_t>& m) {
    o.begin();
    o.bytes(m);
    o.end();
}

bool read_metadata(In& in, std::vector<std::uint8_t>& m) { return in.begin() && in.bytes(m) && in.end(); }

void write_stream_configuration(Out& o, const std::vector<Stream>& streams) {
    o.begin();
    write_array(o, streams, write_stream);
    o.i32(0);  // operationMode: NORMAL_MODE
    write_metadata(o, {});
    o.i32(0);  // streamConfigCounter
    o.boolean(false);
    o.end();
}

bool read_stream_configuration(In& in, std::vector<Stream>& streams) {
    std::int32_t mode, counter;
    std::vector<std::uint8_t> params;
    bool multi;
    return in.begin() && read_array(in, streams, read_stream) && in.i32(mode) && read_metadata(in, params) &&
           in.i32(counter) && in.boolean(multi) && in.end();
}

void write_hal_streams(Out& o, const std::vector<HalStream>& s) {
    write_array(o, s, [](Out& o, const HalStream& h) {
        o.begin();
        o.i32(h.id);
        o.i32(h.format);
        o.i64(h.producer_usage);
        o.i64(h.consumer_usage);
        o.i32(h.max_buffers);
        o.i32(dataspace_jfif);
        o.str("");  // physicalCameraId
        o.boolean(false);
        o.end();
    });
}

bool read_hal_streams(In& in, std::vector<HalStream>& s) {
    return read_array(in, s, [](In& in, HalStream& h) {
        std::int32_t dataspace;
        std::string physical;
        bool offline;
        return in.begin() && in.i32(h.id) && in.i32(h.format) && in.i64(h.producer_usage) &&
               in.i64(h.consumer_usage) && in.i32(h.max_buffers) && in.i32(dataspace) && in.str(physical) &&
               in.boolean(offline) && in.end();
    });
}

void write_capture_requests(Out& o, const std::vector<CaptureRequest>& r) {
    write_array(o, r, [](Out& o, const CaptureRequest& c) {
        o.begin();
        o.i32(c.frame);
        o.i64(0);  // fmqSettingsSize: the settings are in the parcel
        write_metadata(o, c.settings);
        write_buffer(o, {});  // no input buffer (stream -1)
        o.i32(0);
        o.i32(0);
        write_array(o, c.outputs, write_buffer);
        o.i32(0);  // physicalCameraSettings
        o.end();
    });
}

bool read_capture_requests(In& in, std::vector<CaptureRequest>& r) {
    return read_array(in, r, [](In& in, CaptureRequest& c) {
        std::int64_t fmq;
        StreamBuffer input;
        std::int32_t w, h;
        return in.begin() && in.i32(c.frame) && in.i64(fmq) && fmq == 0 && read_metadata(in, c.settings) &&
               read_buffer(in, input) && in.i32(w) && in.i32(h) && read_array(in, c.outputs, read_buffer) &&
               skip_array(in) && in.end();
    });
}

void write_capture_results(Out& o, const std::vector<CaptureResult>& r) {
    write_array(o, r, [](Out& o, const CaptureResult& c) {
        o.begin();
        o.i32(c.frame);
        o.i64(0);  // fmqResultSize
        write_metadata(o, c.metadata);
        write_array(o, c.outputs, write_buffer);
        write_buffer(o, {});
        o.i32(c.partial);
        o.i32(0);  // physicalCameraMetadata
        o.end();
    });
}

bool read_capture_results(In& in, std::vector<CaptureResult>& r) {
    return read_array(in, r, [](In& in, CaptureResult& c) {
        std::int64_t fmq;
        StreamBuffer input;
        // A result's metadata may come through the FMQ instead (fmq > 0):
        // it is not read here, the buffers are.
        return in.begin() && in.i32(c.frame) && in.i64(fmq) && read_metadata(in, c.metadata) &&
               read_array(in, c.outputs, read_buffer) && read_buffer(in, input) && in.i32(c.partial) &&
               skip_array(in) && in.end();
    });
}

void write_notify(Out& o, const std::vector<NotifyMsg>& m) {
    o.i32(std::int32_t(m.size()));
    for (const NotifyMsg& n : m) {
        o.i32(1);                  // not null
        o.i32(n.shutter ? 1 : 0);  // the union's tag: error, shutter
        o.begin();
        o.i32(n.frame);
        if (n.shutter) {
            o.i64(n.timestamp);
            o.i64(n.timestamp);  // readoutTimestamp
        } else {
            o.i32(n.stream);
            o.i32(n.error);
        }
        o.end();
    }
}

bool read_notify(In& in, std::vector<NotifyMsg>& m) {
    std::size_t n;
    if (!in.count(n, 16))
        return false;
    m.assign(n, {});
    for (NotifyMsg& msg : m) {
        std::int32_t present, tag;
        if (!in.i32(present) || present != 1 || !in.i32(tag) || (tag != 0 && tag != 1) || !in.begin() ||
            !in.i32(msg.frame))
            return false;
        msg.shutter = tag == 1;
        const bool ok = msg.shutter ? in.i64(msg.timestamp) : in.i32(msg.stream) && in.i32(msg.error);
        if (!ok || !in.end())
            return false;
    }
    return true;
}

void write_strings(Out& o, const std::vector<std::string>& v) {
    o.i32(std::int32_t(v.size()));
    for (const auto& s : v)
        o.str(s);
}

bool read_strings(In& in, std::vector<std::string>& v) {
    std::size_t n;
    if (!in.count(n, 8))
        return false;
    v.assign(n, {});
    for (auto& s : v)
        if (!in.str(s))
            return false;
    return true;
}

}  // namespace hal::camera
