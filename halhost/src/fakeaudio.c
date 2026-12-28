#include "fakeaudio.h"

#include <errno.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>

const struct fakeaudio_port fakeaudio_phone[] = {
	{1, "primary output", 0, "", 1},
	{2, "Telephony Rx", AUDIO_IN_TELEPHONY_RX, "", 1},
	{3, "Telephony Tx", AUDIO_OUT_TELEPHONY_TX, "", 1},
	{4, "Built-In Mic", AUDIO_IN_MICROPHONE, "", 1},
	{5, "Earpiece", AUDIO_OUT_SPEAKER_EARPIECE, "", 1},
	{6, "Speaker", AUDIO_OUT_SPEAKER, "", 2},
	{7, "Wired Headset", AUDIO_OUT_HEADSET, "analog", 1},
	{8, "Wired Headset Mic", AUDIO_IN_HEADSET, "analog", 1},
	{9, "USB Device Out", 133, "usb", 0},
};
const int fakeaudio_nphone = sizeof fakeaudio_phone / sizeof *fakeaudio_phone;

/* Its own writer and reader, apart from audiohal.c's. */

static size_t t_begin(struct parcel *p)
{
	parcel_write_i32(p, 1);
	size_t at = p->size;
	parcel_write_i32(p, 0);
	return at;
}

static void t_end(struct parcel *p, size_t at)
{
	if (p->failed)
		return;
	int32_t n = (int32_t)(p->size - at);
	memcpy(p->data + at, &n, 4);
}

/* A String16 of UTF-8 with at most 2-byte sequences. */
static void t_str16(struct parcel *p, const char *s)
{
	uint16_t u[64];
	int32_t n = 0;
	for (const unsigned char *c = (const unsigned char *)s; *c && n < 63; n++) {
		if (*c < 0x80) {
			u[n] = *c++;
		} else {
			u[n] = (uint16_t)(((c[0] & 0x1f) << 6) | (c[1] & 0x3f));
			c += c[1] ? 2 : 1;
		}
	}
	u[n] = 0;
	parcel_write_i32(p, n);
	for (int32_t i = 0; i <= n; i += 2) {
		uint32_t w = u[i] | (i + 1 <= n ? (uint32_t)u[i + 1] << 16 : 0);
		parcel_write_i32(p, (int32_t)w);
	}
}

struct rd {
	const uint8_t *d;
	size_t size, pos;
	int bad;
};

static int32_t rd_i32(struct rd *r)
{
	int32_t v = 0;
	if (r->pos + 4 > r->size) {
		r->bad = 1;
		return 0;
	}
	memcpy(&v, r->d + r->pos, 4);
	r->pos += 4;
	return v;
}

/* A parcelable's marker and size: where it ends. */
static size_t rd_parcelable(struct rd *r)
{
	if (rd_i32(r) != 1)
		r->bad = 1;
	size_t at = r->pos;
	int32_t size = rd_i32(r);
	if (size < 4 || at + (size_t)size > r->size)
		r->bad = 1;
	return r->bad ? r->size : at + (size_t)size;
}

static void logf_(struct fakeaudio *f, const char *fmt, ...)
{
	va_list ap;
	va_start(ap, fmt);
	int n = vsnprintf(f->log + f->len, sizeof f->log - f->len, fmt, ap);
	va_end(ap);
	if (n > 0 && (size_t)n < sizeof f->log - f->len)
		f->len += (size_t)n;
}

void fakeaudio_init(struct fakeaudio *f, const struct fakeaudio_port *ports, int n)
{
	memset(f, 0, sizeof *f);
	f->ports = ports;
	f->nports = n;
	f->telephony = 1;
	f->next_cfg = 100;
	f->next_patch = 1;
	f->volume = -1;
}

void fakeaudio_restart(struct fakeaudio *f)
{
	f->ncfg = f->npatch = 0;
	f->mode = f->tel_mode = f->muted = 0;
	f->volume = -1;
}

void fakeaudio_free(struct fakeaudio *f)
{
	for (int t = 0; t < 2; t++)
		for (int c = 0; c < 32; c++)
			parcel_free(&f->last[t][c]);
}

const struct fakeaudio_port *fakeaudio_port_by_id(const struct fakeaudio *f, int32_t id)
{
	for (int i = 0; i < f->nports; i++)
		if (f->ports[i].id == id)
			return &f->ports[i];
	return NULL;
}

static const struct fakeaudio_port *port_of_cfg(const struct fakeaudio *f, int32_t cfg)
{
	for (int i = 0; i < f->ncfg; i++)
		if (f->cfg[i].id == cfg)
			return fakeaudio_port_by_id(f, f->cfg[i].port);
	return NULL;
}

static void put_port(struct parcel *p, const struct fakeaudio_port *fp)
{
	size_t at = t_begin(p), sub;
	parcel_write_i32(p, fp->id);
	t_str16(p, fp->name);
	parcel_write_i32(p, fp->profiles);
	for (int i = 0; i < fp->profiles; i++) {
		sub = t_begin(p); /* an AudioProfile, skipped whole */
		t_str16(p, "");
		parcel_write_i32(p, 0);
		parcel_write_i32(p, 1);
		parcel_write_i32(p, 48000);
		t_end(p, sub);
	}
	parcel_write_i32(p, 1); /* flags: a union */
	parcel_write_i32(p, fp->type >= 128 ? 1 : 0);
	parcel_write_i32(p, 0);
	parcel_write_i32(p, 0); /* extra audio descriptors */
	parcel_write_i32(p, 1); /* gains: one */
	sub = t_begin(p);
	for (int i = 0; i < 6; i++)
		parcel_write_i32(p, -i);
	t_end(p, sub);
	parcel_write_i32(p, 1); /* ext */
	if (!fp->type) {
		parcel_write_i32(p, 2); /* mix */
		sub = t_begin(p);
		parcel_write_i32(p, 13);
		t_end(p, sub);
	} else {
		parcel_write_i32(p, AUDIO_EXT_DEVICE);
		size_t ext = t_begin(p), dev = t_begin(p), desc = t_begin(p);
		parcel_write_i32(p, fp->type);
		t_str16(p, fp->conn);
		t_end(p, desc);
		parcel_write_i32(p, 1); /* address: id "" */
		parcel_write_i32(p, 0);
		t_str16(p, "");
		t_end(p, dev);
		parcel_write_i32(p, fp->type == AUDIO_OUT_SPEAKER_EARPIECE ? 1 : 0); /* flags */
		parcel_write_i32(p, 0); /* encoded formats */
		parcel_write_i32(p, 0);
		parcel_write_i32(p, 0);
		t_end(p, ext);
	}
	parcel_write_i32(p, 0x7e57); /* a field of a newer version */
	t_end(p, at);
}

void fakeaudio_put_ports(const struct fakeaudio *f, struct parcel *p)
{
	parcel_write_i32(p, f->nports);
	for (int i = 0; i < f->nports; i++)
		put_port(p, &f->ports[i]);
}

void fakeaudio_put_config(struct parcel *p, int32_t id, const struct fakeaudio_port *fp)
{
	size_t at = t_begin(p), sub;
	parcel_write_i32(p, id);
	parcel_write_i32(p, fp->id);
	sub = t_begin(p); /* sampleRate */
	parcel_write_i32(p, 48000);
	t_end(p, sub);
	for (int i = 0; i < 4; i++) /* channelMask, format, gain, flags */
		parcel_write_i32(p, 0);
	parcel_write_i32(p, 1);
	parcel_write_i32(p, AUDIO_EXT_DEVICE);
	size_t ext = t_begin(p), dev = t_begin(p), desc = t_begin(p);
	parcel_write_i32(p, fp->type);
	t_str16(p, fp->conn);
	t_end(p, desc);
	parcel_write_i32(p, 1);
	parcel_write_i32(p, 0);
	t_str16(p, "");
	t_end(p, dev);
	parcel_write_i32(p, 0);
	parcel_write_i32(p, 0);
	parcel_write_i32(p, 0);
	parcel_write_i32(p, 0);
	t_end(p, ext);
	t_end(p, at);
}

static void put_patch(struct parcel *p, int32_t id, int32_t source, int32_t sink)
{
	size_t at = t_begin(p);
	parcel_write_i32(p, id);
	parcel_write_i32(p, 1);
	parcel_write_i32(p, source);
	parcel_write_i32(p, 1);
	parcel_write_i32(p, sink);
	parcel_write_i32(p, 960);
	parcel_write_i32(p, 1);
	parcel_write_i32(p, 20);
	t_end(p, at);
}

static int serve_config(struct fakeaudio *f, struct rd *r, struct parcel *reply)
{
	size_t end = rd_parcelable(r);
	int32_t id = rd_i32(r), port = rd_i32(r), rate = 0;
	if (rd_i32(r) == 1) { /* sampleRate */
		if (rd_i32(r) != 8)
			r->bad = 1;
		rate = rd_i32(r);
	}
	for (int i = 0; i < 4; i++)
		if (rd_i32(r) != 0)
			r->bad = 1;
	if (rd_i32(r) != 1)
		r->bad = 1;
	int32_t tag = rd_i32(r);
	if (tag == 0)
		rd_i32(r);
	else if (tag == AUDIO_EXT_DEVICE)
		r->pos = rd_parcelable(r);
	else
		r->bad = 1;
	if (r->bad || r->pos != end || id != 0)
		return -EIO;
	const struct fakeaudio_port *fp = fakeaudio_port_by_id(f, port);
	if (!fp || !fp->type || !fp->profiles)
		return -EREMOTEIO;
	if (rate != 48000 || f->never_applies) {
		logf_(f, "config %s suggested;", fp->name);
		parcel_write_i32(reply, 0);
		fakeaudio_put_config(reply, 0, fp);
		return 0;
	}
	if (f->ncfg == FAKEAUDIO_MAX)
		return -EREMOTEIO;
	f->cfg[f->ncfg].id = f->next_cfg++;
	f->cfg[f->ncfg].port = port;
	logf_(f, "config %s -> %d;", fp->name, f->cfg[f->ncfg].id);
	parcel_write_i32(reply, 1);
	fakeaudio_put_config(reply, f->cfg[f->ncfg++].id, fp);
	return 0;
}

static int routable(const struct fakeaudio_port *from, const struct fakeaudio_port *to)
{
	if (from->type == AUDIO_IN_TELEPHONY_RX)
		return to->type == AUDIO_OUT_SPEAKER_EARPIECE || to->type == AUDIO_OUT_SPEAKER ||
		       to->type == AUDIO_OUT_HEADSET;
	return (from->type == AUDIO_IN_MICROPHONE || from->type == AUDIO_IN_HEADSET) &&
	       to->type == AUDIO_OUT_TELEPHONY_TX;
}

static int serve_patch(struct fakeaudio *f, struct rd *r, struct parcel *reply)
{
	size_t end = rd_parcelable(r);
	int32_t id = rd_i32(r);
	int32_t nsrc = rd_i32(r), src = rd_i32(r), nsink = rd_i32(r), sink = rd_i32(r);
	int32_t minbuf = rd_i32(r), nlat = rd_i32(r);
	if (r->bad || r->pos != end || nsrc != 1 || nsink != 1 || minbuf != 0 || nlat != 0)
		return -EIO;
	const struct fakeaudio_port *from = port_of_cfg(f, src), *to = port_of_cfg(f, sink);
	if (!from || !to || !routable(from, to))
		return -EREMOTEIO;
	int i = 0;
	if (id) {
		while (i < f->npatch && f->patch[i].id != id)
			i++;
		if (i == f->npatch)
			return -EREMOTEIO;
	} else {
		if (f->npatch == FAKEAUDIO_MAX)
			return -EREMOTEIO;
		i = f->npatch++;
		f->patch[i].id = f->next_patch++;
	}
	f->patch[i].source = src;
	f->patch[i].sink = sink;
	logf_(f, "patch %d %s -> %s;", f->patch[i].id, from->name, to->name);
	put_patch(reply, f->patch[i].id, src, sink);
	return 0;
}

static int serve_module(struct fakeaudio *f, uint32_t code, struct rd *r, struct parcel *reply)
{
	int32_t v;
	switch (code) {
	case AUDIO_GET_PATCHES:
		logf_(f, "patches;");
		parcel_write_i32(reply, f->npatch);
		for (int i = 0; i < f->npatch; i++)
			put_patch(reply, f->patch[i].id, f->patch[i].source, f->patch[i].sink);
		return 0;
	case AUDIO_GET_PORT_CONFIGS:
		logf_(f, "configs;");
		parcel_write_i32(reply, f->ncfg);
		for (int i = 0; i < f->ncfg; i++)
			fakeaudio_put_config(reply, f->cfg[i].id, fakeaudio_port_by_id(f, f->cfg[i].port));
		return 0;
	case AUDIO_GET_PORTS:
		logf_(f, "ports;");
		fakeaudio_put_ports(f, reply);
		return 0;
	case AUDIO_SET_PORT_CONFIG:
		return serve_config(f, r, reply);
	case AUDIO_SET_PATCH:
		return serve_patch(f, r, reply);
	case AUDIO_RESET_PATCH:
		v = rd_i32(r);
		for (int i = 0; i < f->npatch; i++) {
			if (f->patch[i].id == v) {
				f->patch[i] = f->patch[--f->npatch];
				logf_(f, "reset patch %d;", v);
				return 0;
			}
		}
		return -EREMOTEIO;
	case AUDIO_RESET_PORT_CONFIG:
		v = rd_i32(r);
		for (int i = 0; i < f->npatch; i++)
			if (f->patch[i].source == v || f->patch[i].sink == v)
				return -EREMOTEIO;
		for (int i = 0; i < f->ncfg; i++) {
			if (f->cfg[i].id == v) {
				f->cfg[i] = f->cfg[--f->ncfg];
				logf_(f, "reset config %d;", v);
				return 0;
			}
		}
		return -EREMOTEIO;
	case AUDIO_SET_MIC_MUTE:
		f->muted = rd_i32(r);
		logf_(f, "mute %d;", f->muted);
		return 0;
	case AUDIO_UPDATE_MODE:
		f->mode = rd_i32(r);
		logf_(f, "module mode %d;", f->mode);
		return 0;
	}
	return -ENOSYS;
}

static int serve_telephony(struct fakeaudio *f, uint32_t code, struct rd *r, struct parcel *reply)
{
	size_t end, vol;
	float volume;
	int32_t bits;
	switch (code) {
	case AUDIO_TEL_SWITCH_MODE:
		f->tel_mode = rd_i32(r);
		logf_(f, "telephony mode %d;", f->tel_mode);
		return 0;
	case AUDIO_TEL_SET_CONFIG:
		end = rd_parcelable(r);
		vol = rd_parcelable(r);
		bits = rd_i32(r);
		if (r->pos != vol || rd_i32(r) != -1 || rd_i32(r) != 0 || r->bad || r->pos != end)
			return -EIO;
		memcpy(&volume, &bits, 4);
		f->volume = volume;
		logf_(f, "volume %.2f;", volume);
		end = t_begin(reply);
		vol = t_begin(reply);
		parcel_write_i32(reply, bits);
		t_end(reply, vol);
		parcel_write_i32(reply, 0); /* TTY off */
		vol = t_begin(reply);
		parcel_write_i32(reply, 0);
		t_end(reply, vol);
		t_end(reply, end);
		return 0;
	}
	return -ENOSYS;
}

int fakeaudio_call(void *ctx, enum audio_target to, uint32_t code, const struct parcel *req, struct parcel *reply)
{
	struct fakeaudio *f = ctx;
	if (code < 32) {
		struct parcel *last = &f->last[to][code];
		parcel_free(last);
		for (size_t i = 0; i + 4 <= req->size; i += 4) {
			int32_t w;
			memcpy(&w, req->data + i, 4);
			parcel_write_i32(last, w);
		}
	}
	if (to == AUDIO_TO_TELEPHONY && !f->telephony)
		return -ENOENT;
	if (to == AUDIO_TO_MODULE && code == f->fail)
		return -EREMOTEIO;
	struct rd r = {req->data, req->size, 0, 0};
	int ret = to == AUDIO_TO_MODULE ? serve_module(f, code, &r, reply) : serve_telephony(f, code, &r, reply);
	if (!ret && (r.bad || r.pos != req->size))
		ret = -EIO;
	return ret;
}

static const char *mode_name(int mode, char *buf, size_t n)
{
	if (mode == AUDIO_MODE_NORMAL)
		return "normal";
	if (mode == AUDIO_MODE_IN_CALL)
		return "in call";
	snprintf(buf, n, "mode %d", mode);
	return buf;
}

void fakeaudio_route(const struct fakeaudio *f, char *buf, size_t n)
{
	char m1[16], m2[16];
	size_t len = 0;
	int w = snprintf(buf, n, "module %s, telephony %s", mode_name(f->mode, m1, sizeof m1),
			 mode_name(f->tel_mode, m2, sizeof m2));
	int32_t last = 0;
	for (int k = 0; k < f->npatch; k++) {
		int next = -1;
		for (int i = 0; i < f->npatch; i++)
			if (f->patch[i].id > last && (next < 0 || f->patch[i].id < f->patch[next].id))
				next = i;
		const struct fakeaudio_port *from = port_of_cfg(f, f->patch[next].source);
		const struct fakeaudio_port *to = port_of_cfg(f, f->patch[next].sink);
		len = w > 0 && (size_t)w < n ? (size_t)w : n - 1;
		w = (int)len + snprintf(buf + len, n - len, ", %s -> %s", from ? from->name : "?", to ? to->name : "?");
		last = f->patch[next].id;
	}
	len = w > 0 && (size_t)w < n ? (size_t)w : n - 1;
	w = (int)len + snprintf(buf + len, n - len, "%s, %d configs, mic %s", f->npatch ? "" : ", no patch", f->ncfg,
				f->muted ? "muted" : "unmuted");
	len = w > 0 && (size_t)w < n ? (size_t)w : n - 1;
	if (f->volume < 0)
		snprintf(buf + len, n - len, ", voice volume unset");
	else
		snprintf(buf + len, n - len, ", voice volume %.2f", f->volume);
}
