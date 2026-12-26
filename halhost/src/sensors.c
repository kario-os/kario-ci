#include "sensors.h"

#include <string.h>

/* SensorInfo's fields, in order: int sensorHandle, String name, String
   vendor, int version, SensorType type, String typeAsString, float
   maxRange, float resolution, float power, int minDelayUs, int
   fifoReservedEventCount, int fifoMaxEventCount, String
   requiredPermission, int maxDelayUs, int flags. */
static int read_info(struct parcel_reader *r, struct sensor_info *s)
{
	char skip[8];
	int32_t version, fifo_reserved, fifo_max;
	float power;
	size_t end;
	if (parcel_read_begin(r, &end) || parcel_read_i32(r, &s->handle) ||
	    parcel_read_string16_utf8(r, s->name, sizeof s->name) || parcel_read_string16_utf8(r, skip, sizeof skip) ||
	    parcel_read_i32(r, &version) || parcel_read_i32(r, &s->type) ||
	    parcel_read_string16_utf8(r, skip, sizeof skip) || parcel_read_float(r, &s->max_range) ||
	    parcel_read_float(r, &s->resolution) || parcel_read_float(r, &power) ||
	    parcel_read_i32(r, &s->min_delay_us) || parcel_read_i32(r, &fifo_reserved) ||
	    parcel_read_i32(r, &fifo_max) || parcel_read_string16_utf8(r, skip, sizeof skip) ||
	    parcel_read_i32(r, &s->max_delay_us) || parcel_read_i32(r, &s->flags) || parcel_read_end(r, end))
		return -1;
	return 0;
}

int sensors_read_list(struct parcel_reader *r, struct sensor_info *out, int cap)
{
	int32_t n;
	/* Each takes at least its marker and size. */
	if (parcel_read_i32(r, &n) < 0 || n < 0 || (size_t)n > (r->size - r->pos) / 8)
		return -1;
	int kept = 0;
	for (int32_t i = 0; i < n; i++) {
		struct sensor_info s;
		memset(&s, 0, sizeof s);
		if (read_info(r, &s) < 0)
			return -1;
		if (kept < cap)
			out[kept++] = s;
	}
	return kept;
}

void sensors_write_list(struct parcel *p, const struct sensor_info *in, int n)
{
	parcel_write_i32(p, n);
	for (int i = 0; i < n; i++) {
		const struct sensor_info *s = &in[i];
		size_t at = parcel_write_begin(p);
		parcel_write_i32(p, s->handle);
		parcel_write_string16(p, s->name);
		parcel_write_string16(p, "Kario");
		parcel_write_i32(p, 1);
		parcel_write_i32(p, s->type);
		parcel_write_string16(p, "");
		parcel_write_float(p, s->max_range);
		parcel_write_float(p, s->resolution);
		parcel_write_float(p, 0.1f);
		parcel_write_i32(p, s->min_delay_us);
		parcel_write_i32(p, 0);
		parcel_write_i32(p, 0);
		parcel_write_string16(p, "");
		parcel_write_i32(p, s->max_delay_us);
		parcel_write_i32(p, s->flags);
		parcel_write_end(p, at);
	}
}

void sensors_event_decode(const uint8_t *in, struct sensor_event *e)
{
	memcpy(&e->timestamp, in, 8);
	memcpy(&e->handle, in + 8, 4);
	memcpy(&e->type, in + 12, 4);
	e->tag = in[SENSORS_EVENT_TAG];
	memcpy(e->value, in + SENSORS_EVENT_VALUE, sizeof e->value);
}

void sensors_event_encode(uint8_t *out, const struct sensor_event *e)
{
	memset(out, 0, SENSORS_EVENT_SIZE);
	memcpy(out, &e->timestamp, 8);
	memcpy(out + 8, &e->handle, 4);
	memcpy(out + 12, &e->type, 4);
	out[SENSORS_EVENT_TAG] = e->tag;
	memcpy(out + SENSORS_EVENT_VALUE, e->value, sizeof e->value);
}
