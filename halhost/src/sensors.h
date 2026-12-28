#ifndef KARIO_HAL_SENSORS_H
#define KARIO_HAL_SENSORS_H

#include "parcel.h"

#include <stdint.h>

/* The vendor's sensors HAL: AIDL android.hardware.sensors, whose ISensors
   calls, Event and SensorInfo are the same in versions 1 (Android 13)
   and 2 and in the current one (hardware/interfaces' aidl_api). */
#define SENSORS_IFACE "android.hardware.sensors.ISensors"
#define SENSORS_NAME SENSORS_IFACE "/default"
#define SENSORS_CALLBACK_IFACE "android.hardware.sensors.ISensorsCallback"
/* The callback is version 1's, whose hash is this
   (aidl_api/android.hardware.sensors/1/.hash). */
#define SENSORS_VERSION 1
#define SENSORS_HASH_V1 "c38c6b75e592ba5a6400b6348ad7f27db3064410"

/* ISensors' transactions: FIRST_CALL_TRANSACTION plus the method's place. */
enum {
	SENSORS_ACTIVATE = 1,         /* (int sensorHandle, boolean enabled) */
	SENSORS_BATCH = 2,            /* (int sensorHandle, long samplingPeriodNs, long maxReportLatencyNs) */
	SENSORS_GET_SENSORS_LIST = 5, /* -> SensorInfo[] */
	SENSORS_INITIALIZE = 6,       /* (MQDescriptor events, MQDescriptor wakeLock, ISensorsCallback) */
};
/* ISensorsCallback's. */
enum {
	SENSORS_CB_DYNAMIC_CONNECTED = 1,    /* (SensorInfo[]) */
	SENSORS_CB_DYNAMIC_DISCONNECTED = 2, /* (int[]) */
};

/* The event queue's flag bits and the wake-lock queue's (ISensors). */
#define SENSORS_EVENTS_READ_AND_PROCESS 1u
#define SENSORS_EVENTS_READ 2u
#define SENSORS_WAKE_LOCK_DATA_WRITTEN 1u
/* Items in each queue, as Android's sensor service makes them
   (SensorEventQueue::MAX_RECEIVE_BUFFER_EVENT_COUNT). */
#define SENSORS_QUEUE_LEN 256

/* An Event in the event queue is the NDK backend's struct of the
   @FixedSize parcelable (system/tools/aidl, aidl_to_cpp_common.cpp's
   SizeOfDefinedType): long timestamp, int sensorHandle, int sensorType,
   then the EventPayload union at 16: its one-byte tag, padded to the
   union's alignment (8, for stepCount), then its value at 24, as long as
   the largest member, AdditionalInfo (68 bytes, padded to 72). The HAL's
   queue takes only a descriptor whose quantum is that size. */
#define SENSORS_EVENT_SIZE 96
#define SENSORS_EVENT_TAG 16
#define SENSORS_EVENT_VALUE 24
/* EventPayload's tag of a one-float reading (light, proximity). */
#define SENSORS_PAYLOAD_SCALAR 4

/* SensorType. */
#define SENSOR_TYPE_LIGHT 5
#define SENSOR_TYPE_PROXIMITY 8
/* SensorInfo.flags. */
#define SENSOR_FLAG_WAKE_UP 1
#define SENSOR_FLAG_ON_CHANGE_MODE 2

#define SENSOR_NAME_MAX 96

/* What the bridge keeps of a SensorInfo. */
struct sensor_info {
	int32_t handle;
	char name[SENSOR_NAME_MAX];
	int32_t type;
	float max_range, resolution;
	int32_t min_delay_us, max_delay_us, flags;
};

struct sensor_event {
	int64_t timestamp; /* CLOCK_BOOTTIME, ns */
	int32_t handle, type;
	uint8_t tag;
	float value[16]; /* the union's value as floats */
};

/* getSensorsList's result, after the reply's status: up to cap of the
   sensors into out (the rest read and dropped): how many, or -1 when it
   is no such array. */
int sensors_read_list(struct parcel_reader *r, struct sensor_info *out, int cap);
/* The same as a HAL writes it: the fake's answer and the tests'. */
void sensors_write_list(struct parcel *p, const struct sensor_info *in, int n);

void sensors_event_decode(const uint8_t *in, struct sensor_event *e);
void sensors_event_encode(uint8_t *out, const struct sensor_event *e);

#endif
