#ifndef KARIO_HAL_PARCEL_H
#define KARIO_HAL_PARCEL_H

#include <stddef.h>
#include <stdint.h>

/* Android's Parcel as the kernel's binder carries it: 4-byte aligned data,
   and the offsets of the binder objects in it. Only what the
   servicemanager reads and writes: int32, String16, flat binder objects
   (with the 4-byte stability AIDL appends since Android 11); and what the
   sensors bridge reads of a sensor list: int64, float, any String16,
   parcelables. */

/* Longest String16 the servicemanager takes, in UTF-16 units. */
#define PARCEL_STRING_MAX 255

struct parcel_reader {
	const uint8_t *data;
	size_t size, pos;
	const uint64_t *offsets;
	size_t noffsets;
};

struct parcel {
	uint8_t *data;
	size_t size, cap;
	uint64_t *offsets;
	size_t noffsets, offcap;
	int failed; /* out of memory: the parcel is not to be sent */
};

void parcel_reader_init(struct parcel_reader *r, const void *data, size_t size, const uint64_t *offsets,
			size_t noffsets);
int parcel_read_i32(struct parcel_reader *r, int32_t *v);
/* An ASCII String16 into out (PARCEL_STRING_MAX + 1 bytes); -1 for a null,
   a longer or a non-ASCII one, or a short parcel. */
int parcel_read_string16(struct parcel_reader *r, char *out);
/* A flat binder object listed in the offsets and its stability: its type
   and handle (for BINDER_TYPE_HANDLE) or pointer. */
int parcel_read_object(struct parcel_reader *r, uint32_t *type, uint64_t *value, int32_t *stability);
int parcel_read_i64(struct parcel_reader *r, int64_t *v);
int parcel_read_float(struct parcel_reader *r, float *v);
/* A String16 as UTF-8 into out ("" for a null one), cut at a character to
   fit cap bytes with its 0; an unpaired surrogate becomes U+FFFD. -1 only
   for a short parcel. */
int parcel_read_string16_utf8(struct parcel_reader *r, char *out, size_t cap);
/* A parcelable: Android's non-null marker, then its size; *end is where
   it ends. -1 for a null one or a size past the data. */
int parcel_read_begin(struct parcel_reader *r, size_t *end);
/* Past the parcelable, skipping fields a newer version appended: -1 when
   what was read ran past its size. */
int parcel_read_end(struct parcel_reader *r, size_t end);

void parcel_init(struct parcel *p);
void parcel_free(struct parcel *p);
void parcel_write_i32(struct parcel *p, int32_t v);
void parcel_write_i64(struct parcel *p, int64_t v);
void parcel_write_float(struct parcel *p, float v);
void parcel_write_string16(struct parcel *p, const char *ascii);
/* A handle of this process (0: the null binder) and its stability. */
void parcel_write_handle(struct parcel *p, uint32_t handle, int32_t stability);
/* A parcelable's marker and size, which parcel_write_end fills in once
   its fields are written: returns where the size is. */
size_t parcel_write_begin(struct parcel *p);
void parcel_write_end(struct parcel *p, size_t at);

#endif
