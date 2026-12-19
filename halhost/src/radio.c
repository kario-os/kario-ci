#include "radio.h"

#include <stdlib.h>
#include <string.h>

#define PACKAGE(pkg, Name, srf, ack, h)                                                                        \
	{                                                                                                      \
		pkg, "android.hardware.radio." pkg ".IRadio" Name,                                             \
			"android.hardware.radio." pkg ".IRadio" Name "Response",                               \
			"android.hardware.radio." pkg ".IRadio" Name "Indication",                             \
			"android.hardware.radio." pkg ".IRadio" Name "/" RADIO_INSTANCE, srf, ack, h           \
	}

const struct radio_package radio_packages[RADIO_SERVICES] = {
	PACKAGE("modem", "Modem", 17, 13, "9dee2319b599d654955c05268c1eed6ca4373b58"),
	PACKAGE("network", "Network", 28, 16, "57e8e923513d80a26102e450d335e89b4346be66"),
	PACKAGE("voice", "Voice", 34, 23, "e9ffc70247a89e6c1e526c6334c37da46f33ebea"),
	PACKAGE("messaging", "Messaging", 20, 10, "5237ec5f500627b6b844b155e356e603157f9ba6"),
	PACKAGE("sim", "Sim", 28, 20, "01cea196fdf8f5e41fda8dc41125f1cc2b96f757"),
	PACKAGE("data", "Data", 12, 7, "6d7a86008ea4fe79ced2a86b526a92618eb4c84a"),
};

#define ALIGN4(n) (((n) + 3) & ~(size_t)3)

void radio_writer_free(struct radio_writer *w)
{
	free(w->data);
	memset(w, 0, sizeof *w);
}

static uint8_t *grow(struct radio_writer *w, size_t n)
{
	if (w->failed)
		return NULL;
	if (n > RADIO_MAX_MESSAGE || w->size + n > RADIO_MAX_MESSAGE) {
		w->failed = 1;
		return NULL;
	}
	if (w->size + n > w->cap) {
		size_t cap = w->cap ? w->cap * 2 : 256;
		while (cap < w->size + n)
			cap *= 2;
		uint8_t *d = realloc(w->data, cap);
		if (!d) {
			w->failed = 1;
			return NULL;
		}
		w->data = d;
		w->cap = cap;
	}
	uint8_t *at = w->data + w->size;
	memset(at, 0, n);
	w->size += n;
	return at;
}

static void put_u32(uint8_t *at, uint32_t v)
{
	at[0] = (uint8_t)v;
	at[1] = (uint8_t)(v >> 8);
	at[2] = (uint8_t)(v >> 16);
	at[3] = (uint8_t)(v >> 24);
}

void radio_put_i32(struct radio_writer *w, int32_t v)
{
	uint8_t *at = grow(w, 4);
	if (at)
		put_u32(at, (uint32_t)v);
}

void radio_put_bool(struct radio_writer *w, int v)
{
	radio_put_i32(w, v ? 1 : 0);
}

/* The next code point of UTF-8 at *s, or -1 when it is not UTF-8. */
static long next_utf8(const unsigned char **s)
{
	const unsigned char *p = *s;
	long c;
	int more;
	if (p[0] < 0x80) {
		c = p[0];
		more = 0;
	} else if ((p[0] & 0xe0) == 0xc0) {
		c = p[0] & 0x1f;
		more = 1;
	} else if ((p[0] & 0xf0) == 0xe0) {
		c = p[0] & 0x0f;
		more = 2;
	} else if ((p[0] & 0xf8) == 0xf0) {
		c = p[0] & 0x07;
		more = 3;
	} else {
		return -1;
	}
	for (int i = 1; i <= more; i++) {
		if ((p[i] & 0xc0) != 0x80)
			return -1;
		c = (c << 6) | (p[i] & 0x3f);
	}
	static const long least[] = {0, 0x80, 0x800, 0x10000};
	if (c < least[more] || c > 0x10ffff || (c >= 0xd800 && c <= 0xdfff))
		return -1;
	*s = p + more + 1;
	return c;
}

void radio_put_string(struct radio_writer *w, const char *utf8)
{
	if (!utf8) {
		radio_put_i32(w, -1);
		return;
	}
	size_t units = 0;
	for (const unsigned char *p = (const unsigned char *)utf8; *p;) {
		long c = next_utf8(&p);
		if (c < 0) {
			w->failed = 1;
			return;
		}
		units += c > 0xffff ? 2 : 1;
	}
	radio_put_i32(w, (int32_t)units);
	uint8_t *at = grow(w, ALIGN4((units + 1) * 2));
	if (!at)
		return;
	for (const unsigned char *p = (const unsigned char *)utf8; *p;) {
		long c = next_utf8(&p);
		if (c > 0xffff) {
			c -= 0x10000;
			long hi = 0xd800 + (c >> 10), lo = 0xdc00 + (c & 0x3ff);
			*at++ = (uint8_t)hi;
			*at++ = (uint8_t)(hi >> 8);
			c = lo;
		}
		*at++ = (uint8_t)c;
		*at++ = (uint8_t)(c >> 8);
	}
}

size_t radio_begin(struct radio_writer *w)
{
	radio_put_i32(w, 1);
	size_t at = w->size;
	radio_put_i32(w, 0);
	return at;
}

void radio_end(struct radio_writer *w, size_t at)
{
	if (!w->failed)
		put_u32(w->data + at, (uint32_t)(w->size - at));
}

void radio_reader_init(struct radio_reader *r, const void *data, size_t size)
{
	r->data = data;
	r->size = size;
	r->pos = 0;
	r->bad = 0;
}

int32_t radio_get_i32(struct radio_reader *r)
{
	if (r->bad || r->size - r->pos < 4) {
		r->bad = 1;
		return 0;
	}
	const uint8_t *p = r->data + r->pos;
	r->pos += 4;
	return (int32_t)((uint32_t)p[0] | (uint32_t)p[1] << 8 | (uint32_t)p[2] << 16 | (uint32_t)p[3] << 24);
}

int radio_get_bool(struct radio_reader *r)
{
	int32_t v = radio_get_i32(r);
	if (v != 0 && v != 1)
		r->bad = 1;
	return v == 1;
}

static int put_utf8(char *out, size_t cap, size_t *len, long c)
{
	char b[4];
	size_t n;
	if (c < 0x80) {
		b[0] = (char)c;
		n = 1;
	} else if (c < 0x800) {
		b[0] = (char)(0xc0 | (c >> 6));
		b[1] = (char)(0x80 | (c & 0x3f));
		n = 2;
	} else if (c < 0x10000) {
		b[0] = (char)(0xe0 | (c >> 12));
		b[1] = (char)(0x80 | ((c >> 6) & 0x3f));
		b[2] = (char)(0x80 | (c & 0x3f));
		n = 3;
	} else {
		b[0] = (char)(0xf0 | (c >> 18));
		b[1] = (char)(0x80 | ((c >> 12) & 0x3f));
		b[2] = (char)(0x80 | ((c >> 6) & 0x3f));
		b[3] = (char)(0x80 | (c & 0x3f));
		n = 4;
	}
	if (*len + n >= cap)
		return -1;
	memcpy(out + *len, b, n);
	*len += n;
	return 0;
}

int radio_get_string(struct radio_reader *r, char *out, size_t cap)
{
	if (cap)
		out[0] = 0;
	int32_t units = radio_get_i32(r);
	if (r->bad)
		return 0;
	if (units == -1)
		return 1;
	if (units < 0 || (size_t)units > (r->size - r->pos) / 2) {
		r->bad = 1;
		return 0;
	}
	size_t bytes = ALIGN4(((size_t)units + 1) * 2);
	const uint8_t *p = r->data + r->pos;
	if (r->size - r->pos < bytes || p[2 * units] || p[2 * units + 1]) {
		r->bad = 1;
		return 0;
	}
	size_t len = 0;
	for (int32_t i = 0; i < units; i++) {
		long c = p[2 * i] | p[2 * i + 1] << 8;
		if (c >= 0xd800 && c <= 0xdbff && i + 1 < units) {
			long lo = p[2 * i + 2] | p[2 * i + 3] << 8;
			if (lo >= 0xdc00 && lo <= 0xdfff) {
				c = 0x10000 + ((c - 0xd800) << 10) + (lo - 0xdc00);
				i++;
			}
		}
		if ((c >= 0xd800 && c <= 0xdfff) || !c || put_utf8(out, cap, &len, c) < 0) {
			r->bad = 1;
			return 0;
		}
	}
	if (cap)
		out[len] = 0;
	r->pos += bytes;
	return 0;
}

size_t radio_enter(struct radio_reader *r)
{
	if (radio_get_i32(r) != 1)
		r->bad = 1;
	size_t start = r->pos;
	int32_t size = radio_get_i32(r);
	if (r->bad || size < 4 || (size_t)size > r->size - start) {
		r->bad = 1;
		return r->pos;
	}
	return start + (size_t)size;
}

void radio_leave(struct radio_reader *r, size_t end)
{
	if (r->pos > end)
		r->bad = 1;
	else if (!r->bad)
		r->pos = end;
}

int radio_reader_done(const struct radio_reader *r)
{
	return !r->bad && r->pos == r->size;
}
