// Android's camera HAL as a vendor's camera provider serves it: the AIDL
// interfaces android.hardware.camera.provider.ICameraProvider and
// android.hardware.camera.device.ICameraDevice, ICameraDeviceSession and
// ICameraDeviceCallback, version 1 (Android 13; later versions add
// methods at the end and fields a reader skips), and their parcelables as
// far as one YUV stream needs them.
#pragma once

#include <cstdint>
#include <string>
#include <vector>

#include "parcel.hpp"

namespace hal::camera {

inline constexpr char provider_iface[] = "android.hardware.camera.provider.ICameraProvider";
inline constexpr char device_iface[] = "android.hardware.camera.device.ICameraDevice";
inline constexpr char session_iface[] = "android.hardware.camera.device.ICameraDeviceSession";
inline constexpr char callback_iface[] = "android.hardware.camera.device.ICameraDeviceCallback";

// Transaction codes: each interface's methods in their frozen order, from 1.
enum ProviderCall : std::uint32_t { get_camera_id_list = 3, get_camera_device_interface = 4 };
enum DeviceCall : std::uint32_t { get_camera_characteristics = 1, open = 5 };
enum SessionCall : std::uint32_t {
    close = 1,
    configure_streams = 2,
    construct_default_request_settings = 3,
    flush = 4,
    process_capture_request = 8,
};
enum CallbackCall : std::uint32_t { notify = 1, process_capture_result = 2 };
// What camerad's callback answers to AIDL's meta transactions (aidl.hpp):
// version 1, whose frozen hash is this (AOSP's hardware/interfaces/camera/
// device/aidl/aidl_api/android.hardware.camera.device/1/.hash).
inline constexpr std::int32_t callback_version = 1;
inline constexpr char callback_hash[] = "ef5889d8da1473ff5dfc481b9ce32a3f173ea048";

// android.hardware.graphics.common and camera.device values used here.
constexpr std::int32_t format_ycbcr_420_888 = 0x23;
constexpr std::int64_t usage_cpu_read_often = 3;
constexpr std::int64_t usage_camera_output = 1 << 17;
constexpr std::int32_t dataspace_jfif = 0x8c20000;
constexpr std::int32_t stream_output = 0;
constexpr std::int64_t dynamic_range_standard = 1;
constexpr std::int32_t template_preview = 1;
constexpr std::int32_t buffer_ok = 0;
constexpr std::int32_t error_device = 1;
constexpr std::int32_t facing_front = 0, facing_back = 1, facing_external = 2;

// camera.common.Status: the codes of the HAL's ServiceSpecificExceptions.
enum Status : std::int32_t {
    illegal_argument = 1,
    camera_in_use = 2,
    max_cameras_in_use = 3,
    operation_not_supported = 4,
    camera_disconnected = 5,
    internal_error = 6,
};

struct NativeHandle {
    std::vector<Fd> fds;
    std::vector<std::int32_t> ints;
};

struct Stream {
    std::int32_t id = 0, type = stream_output, width = 0, height = 0, format = 0;
    std::int64_t usage = 0;
    std::int32_t dataspace = 0, rotation = 0;
    std::int32_t group = -1;
};

struct HalStream {
    std::int32_t id = 0, format = 0;
    std::int64_t producer_usage = 0, consumer_usage = 0;
    std::int32_t max_buffers = 0;
};

// bufferId 0 means none; a handle goes with a buffer's first request only,
// the provider keeps it until the session ends.
struct StreamBuffer {
    std::int32_t stream = -1;
    std::int64_t id = 0;
    NativeHandle buffer;
    std::int32_t status = buffer_ok;
    // In a result: a sync file to wait for before reading the buffer.
    NativeHandle release;
};

struct CaptureRequest {
    std::int32_t frame = 0;
    std::vector<std::uint8_t> settings;  // empty: the last request's
    std::vector<StreamBuffer> outputs;
};

struct CaptureResult {
    std::int32_t frame = 0;
    std::vector<std::uint8_t> metadata;
    std::vector<StreamBuffer> outputs;
    std::int32_t partial = 0;
};

// NotifyMsg, a union: an error or a shutter.
struct NotifyMsg {
    bool shutter = false;
    std::int32_t frame = 0;
    std::int64_t timestamp = 0;
    std::int32_t stream = -1, error = 0;
};

void write_metadata(Out& o, const std::vector<std::uint8_t>& m);
bool read_metadata(In& in, std::vector<std::uint8_t>& m);
// StreamConfiguration with streams in NORMAL_MODE.
void write_stream_configuration(Out& o, const std::vector<Stream>& streams);
bool read_stream_configuration(In& in, std::vector<Stream>& streams);
void write_hal_streams(Out& o, const std::vector<HalStream>& s);
bool read_hal_streams(In& in, std::vector<HalStream>& s);
void write_capture_requests(Out& o, const std::vector<CaptureRequest>& r);
bool read_capture_requests(In& in, std::vector<CaptureRequest>& r);
void write_capture_results(Out& o, const std::vector<CaptureResult>& r);
bool read_capture_results(In& in, std::vector<CaptureResult>& r);
void write_notify(Out& o, const std::vector<NotifyMsg>& m);
bool read_notify(In& in, std::vector<NotifyMsg>& m);
void write_strings(Out& o, const std::vector<std::string>& v);
bool read_strings(In& in, std::vector<std::string>& v);

}  // namespace hal::camera
