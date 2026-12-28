#include "parcel.h"

#include <linux/android/binder.h>
#include <stdlib.h>
#include <string.h>

#define ALIGN4(n) (((n) + 3) & ~(size_t)3)

void parcel_reader_init(struct parcel_reader *r, const void *data, size_t size, const uint64_t *offsets,
			size_t noffsets)
{
	r->data = data;
	r->size = size;
	r->pos = 0;
	r->offsets = offsets;
	r->noffsets = noffsets;
}

int parcel_read_i32(struct parcel_reader *r, int32_t *v)
{
	if (r->size - r->pos < 4 || r->pos > r->size)
		return -1;
	memcpy(v, r->data + r->pos, 4);
	r->pos += 4;
	return 0;
}

int parcel_read_string16(struct parcel_reader *r, char *out)
{
	int32_t len;
	if (parcel_read_i32(r, &len) < 0 || len < 0 || len > PARCEL_STRING_MAX)
		return -1;
	size_t bytes = ALIGN4(((size_t)len + 1) * 2);
	if (r->size - r->pos < bytes)
		return -1;
	const uint8_t *s = r->data + r->pos;
	for (int32_t i = 0; i < len; i++) {
		uint16_t c;
		memcpy(&c, s + 2 * i, 2);
		if (c < 0x20 || c > 0x7e)
			return -1;
		out[i] = (char)c;
	}
	out[len] = 0;
	r->pos += bytes;
	return 0;
}

int parcel_read_object(struct parcel_reader *r, uint32_t *type, uint64_t *value, int32_t *stability)
{
	struct flat_binder_object obj;
	size_t i;
	for (i = 0; i < r->noffsets && r->offsets[i] != r->pos; i++)
		;
	if (i == r->noffsets || r->size - r->pos < sizeof obj + 4)
		return -1;
	memcpy(&obj, r->data + r->pos, sizeof obj);
	r->pos += sizeof obj;
	*type = obj.hdr.type;
	*value = obj.hdr.type == BINDER_TYPE_HANDLE ? obj.handle : obj.binder;
	return parcel_read_i32(r, stability);
}

static int take(struct parcel_reader *r, void *v, size_t n)
{
	if (r->pos > r->size || r->size - r->pos < n)
		return -1;
	memcpy(v, r->data + r->pos, n);
	r->pos += n;
	return 0;
}

int parcel_read_i64(struct parcel_reader *r, int64_t *v)
{
	return take(r, v, 8);
}

int parcel_read_float(struct parcel_reader *r, float *v)
{
	return take(r, v, 4);
}

static size_t utf8(uint32_t u, char *enc)
{
	if (u < 0x80) {
		enc[0] = (char)u;
		return 1;
	}
	if (u < 0x800) {
		enc[0] = (char)(0xc0 | (u >> 6));
		enc[1] = (char)(0x80 | (u & 0x3f));
		return 2;
	}
	if (u < 0x10000) {
		enc[0] = (char)(0xe0 | (u >> 12));
		enc[1] = (char)(0x80 | ((u >> 6) & 0x3f));
		enc[2] = (char)(0x80 | (u & 0x3f));
		return 3;
	}
	enc[0] = (char)(0xf0 | (u >> 18));
	enc[1] = (char)(0x80 | ((u >> 12) & 0x3f));
	enc[2] = (char)(0x80 | ((u >> 6) & 0x3f));
	enc[3] = (char)(0x80 | (u & 0x3f));
	return 4;
}

int parcel_read_string16_utf8(struct parcel_reader *r, char *out, size_t cap)
{
	int32_t len;
	out[0] = 0;
	if (parcel_read_i32(r, &len) < 0)
		return -1;
	if (len == -1)
		return 0;
	if (len < 0 || (size_t)len > (r->size - r->pos) / 2)
		return -1;
	size_t bytes = ALIGN4(((size_t)len + 1) * 2);
	if (r->size - r->pos < bytes)
		return -1;
	const uint8_t *s = r->data + r->pos;
	size_t n = 0;
	for (int32_t i = 0; i < len; i++) {
		uint16_t c, lo = 0;
		uint32_t u;
		char enc[4];
		memcpy(&c, s + 2 * i, 2);
		if (i + 1 < len)
			memcpy(&lo, s + 2 * (i + 1), 2);
		if (c >= 0xd800 && c < 0xdc00 && lo >= 0xdc00 && lo < 0xe000) {
			u = 0x10000 + ((uint32_t)(c - 0xd800) << 10) + (uint32_t)(lo - 0xdc00);
			i++;
		} else if ((c >= 0xd800 && c < 0xe000) || c == 0) {
			u = 0xfffd;
		} else {
			u = c;
		}
		size_t k = utf8(u, enc);
		if (n + k >= cap)
			break;
		memcpy(out + n, enc, k);
		n += k;
	}
	out[n] = 0;
	r->pos += bytes;
	return 0;
}

int parcel_read_begin(struct parcel_reader *r, size_t *end)
{
	int32_t present, size;
	if (parcel_read_i32(r, &present) < 0 || present != 1)
		return -1;
	size_t at = r->pos;
	if (parcel_read_i32(r, &size) < 0 || size < 4 || (size_t)size > r->size - at)
		return -1;
	*end = at + (size_t)size;
	return 0;
}

int parcel_read_end(struct parcel_reader *r, size_t end)
{
	if (r->pos > end)
		return -1;
	r->pos = end;
	return 0;
}

void parcel_init(struct parcel *p)
{
	memset(p, 0, sizeof *p);
}

void parcel_free(struct parcel *p)
{
	free(p->data);
	free(p->offsets);
	parcel_init(p);
}

static uint8_t *grow(struct parcel *p, size_t n)
{
	if (p->failed)
		return NULL;
	if (p->size + n > p->cap) {
		size_t cap = p->cap ? p->cap * 2 : 256;
		while (cap < p->size + n)
			cap *= 2;
		uint8_t *d = realloc(p->data, cap);
		if (!d) {
			p->failed = 1;
			return NULL;
		}
		p->data = d;
		p->cap = cap;
	}
	uint8_t *at = p->data + p->size;
	memset(at, 0, n);
	p->size += n;
	return at;
}

void parcel_write_i32(struct parcel *p, int32_t v)
{
	uint8_t *at = grow(p, 4);
	if (at)
		memcpy(at, &v, 4);
}

void parcel_write_i64(struct parcel *p, int64_t v)
{
	uint8_t *at = grow(p, 8);
	if (at)
		memcpy(at, &v, 8);
}

void parcel_write_float(struct parcel *p, float v)
{
	uint8_t *at = grow(p, 4);
	if (at)
		memcpy(at, &v, 4);
}

size_t parcel_write_begin(struct parcel *p)
{
	parcel_write_i32(p, 1);
	size_t at = p->size;
	parcel_write_i32(p, 0);
	return at;
}

void parcel_write_end(struct parcel *p, size_t at)
{
	if (p->failed)
		return;
	int32_t size = (int32_t)(p->size - at);
	memcpy(p->data + at, &size, 4);
}

void parcel_write_string16(struct parcel *p, const char *ascii)
{
	size_t len = strlen(ascii);
	parcel_write_i32(p, (int32_t)len);
	uint8_t *at = grow(p, ALIGN4((len + 1) * 2));
	if (!at)
		return;
	for (size_t i = 0; i < len; i++) {
		uint16_t c = (uint8_t)ascii[i];
		memcpy(at + 2 * i, &c, 2);
	}
}

void parcel_write_handle(struct parcel *p, uint32_t handle, int32_t stability)
{
	struct flat_binder_object obj;
	memset(&obj, 0, sizeof obj);
	size_t at = p->size;
	if (handle) {
		obj.hdr.type = BINDER_TYPE_HANDLE;
		obj.handle = handle;
	} else {
		obj.hdr.type = BINDER_TYPE_BINDER;
	}
	uint8_t *d = grow(p, sizeof obj);
	if (!d)
		return;
	memcpy(d, &obj, sizeof obj);
	parcel_write_i32(p, stability);
	/* As Android's Parcel: a null binder is not an object the kernel
	   translates, so it is not in the offsets. */
	if (!handle || p->failed)
		return;
	if (p->noffsets == p->offcap) {
		size_t cap = p->offcap ? p->offcap * 2 : 4;
		uint64_t *o = realloc(p->offsets, cap * sizeof *o);
		if (!o) {
			p->failed = 1;
			return;
		}
		p->offsets = o;
		p->offcap = cap;
	}
	p->offsets[p->noffsets++] = at;
}
