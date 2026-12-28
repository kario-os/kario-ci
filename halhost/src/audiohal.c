#include "audiohal.h"

#include <errno.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>

#define ALIGN4(n) (((n) + 3) & ~(size_t)3)

/* AIDL's NDK layout (Android 11 and later): a non-null parcelable or
   union, as an argument, a result or a field, is the marker 1, then for
   a parcelable its size (the size's own 4 bytes included) and its
   fields, for a union its tag and its value. A newer version of a
   parcelable adds fields at its end, which its size skips. */

static size_t wr_begin(struct parcel *p)
{
	parcel_write_i32(p, 1);
	size_t at = p->size;
	parcel_write_i32(p, 0);
	return at;
}

static void wr_end(struct parcel *p, size_t at)
{
	if (p->failed)
		return;
	int32_t n = (int32_t)(p->size - at);
	memcpy(p->data + at, &n, 4);
}

static void wr_float(struct parcel *p, float f)
{
	int32_t v;
	memcpy(&v, &f, 4);
	parcel_write_i32(p, v);
}

static void wr_words(struct parcel *p, const uint8_t *d, size_t n)
{
	for (size_t i = 0; i + 4 <= n; i += 4) {
		int32_t v;
		memcpy(&v, d + i, 4);
		parcel_write_i32(p, v);
	}
}

/* A non-null parcelable: *end is where it ends. */
static int rd_enter(struct parcel_reader *r, size_t *end)
{
	int32_t marker, size;
	if (parcel_read_i32(r, &marker) < 0 || marker != 1)
		return -1;
	size_t at = r->pos;
	if (parcel_read_i32(r, &size) < 0 || size < 4 || (size_t)size > r->size - at)
		return -1;
	*end = at + (size_t)size;
	return 0;
}

/* A non-null union: its tag. */
static int rd_union(struct parcel_reader *r, int32_t *tag)
{
	int32_t marker;
	if (parcel_read_i32(r, &marker) < 0 || marker != 1)
		return -1;
	return parcel_read_i32(r, tag);
}

static int rd_skip_string16(struct parcel_reader *r)
{
	int32_t len;
	if (parcel_read_i32(r, &len) < 0 || len < -1)
		return -1;
	if (len == -1)
		return 0;
	size_t bytes = ALIGN4(((size_t)len + 1) * 2);
	if (r->size - r->pos < bytes)
		return -1;
	r->pos += bytes;
	return 0;
}

/* A String16 into out when it is ASCII and fits, else "?": -1 only for a
   short parcel. */
static int rd_ascii16(struct parcel_reader *r, char *out, size_t cap)
{
	size_t at = r->pos;
	int32_t len;
	if (rd_skip_string16(r) < 0)
		return -1;
	memcpy(&len, r->data + at, 4);
	strcpy(out, "?");
	if (len < 0 || (size_t)len >= cap)
		return 0;
	for (int32_t i = 0; i < len; i++) {
		uint16_t c;
		memcpy(&c, r->data + at + 4 + 2 * i, 2);
		if (c < 0x20 || c > 0x7e) {
			strcpy(out, "?");
			return 0;
		}
		out[i] = (char)c;
	}
	out[len] = 0;
	return 0;
}

/* An array of parcelables, skipped: *n its length. */
static int rd_skip_parcelables(struct parcel_reader *r, int32_t *n)
{
	if (parcel_read_i32(r, n) < 0 || *n < 0 || (size_t)*n > (r->size - r->pos) / 4)
		return -1;
	for (int32_t i = 0; i < *n; i++) {
		int32_t marker;
		size_t end;
		if (parcel_read_i32(r, &marker) < 0)
			return -1;
		if (marker == 0)
			continue;
		r->pos -= 4;
		if (rd_enter(r, &end) < 0)
			return -1;
		r->pos = end;
	}
	return 0;
}

void audio_write_port_config_request(struct parcel *p, int32_t port_id)
{
	size_t at = wr_begin(p);
	parcel_write_i32(p, 0); /* id: a new config */
	parcel_write_i32(p, port_id);
	/* sampleRate, channelMask, format, gain, flags: null, for the
	   module to suggest */
	for (int i = 0; i < 5; i++)
		parcel_write_i32(p, 0);
	/* ext: unspecified (false), the port's */
	parcel_write_i32(p, 1);
	parcel_write_i32(p, 0);
	parcel_write_i32(p, 0);
	wr_end(p, at);
}

void audio_write_patch(struct parcel *p, int32_t id, int32_t source, int32_t sink)
{
	size_t at = wr_begin(p);
	parcel_write_i32(p, id);
	parcel_write_i32(p, 1);
	parcel_write_i32(p, source);
	parcel_write_i32(p, 1);
	parcel_write_i32(p, sink);
	parcel_write_i32(p, 0); /* minimumStreamBufferSizeFrames: the module's */
	parcel_write_i32(p, 0); /* latenciesMs: none */
	wr_end(p, at);
}

void audio_write_telecom_config(struct parcel *p, float volume)
{
	size_t at = wr_begin(p);
	size_t vol = wr_begin(p); /* voiceVolume, a Float */
	wr_float(p, volume);
	wr_end(p, vol);
	parcel_write_i32(p, -1); /* ttyMode: UNSPECIFIED, left as it is */
	parcel_write_i32(p, 0);  /* isHacEnabled: null, left as it is */
	wr_end(p, at);
}

static const struct {
	enum audio_port port;
	int32_t type;
	const char *connection;
} kinds[] = {
	{AUDIO_RX, AUDIO_IN_TELEPHONY_RX, ""},
	{AUDIO_TX, AUDIO_OUT_TELEPHONY_TX, ""},
	{AUDIO_MIC, AUDIO_IN_MICROPHONE, ""},
	{AUDIO_HEADSET_MIC, AUDIO_IN_HEADSET, "analog"},
	{AUDIO_EARPIECE, AUDIO_OUT_SPEAKER_EARPIECE, ""},
	{AUDIO_SPEAKER, AUDIO_OUT_SPEAKER, ""},
	{AUDIO_HEADSET, AUDIO_OUT_HEADSET, "analog"},
};

int audio_read_ports(const struct parcel *reply, int32_t port[AUDIO_NPORTS])
{
	struct parcel_reader r;
	int32_t count;
	for (int i = 0; i < AUDIO_NPORTS; i++)
		port[i] = -1;
	parcel_reader_init(&r, reply->data, reply->size, NULL, 0);
	if (parcel_read_i32(&r, &count) < 0 || count < 0 || (size_t)count > reply->size / 8)
		return -1;
	for (int32_t i = 0; i < count; i++) {
		size_t end, ext, dev, desc;
		int32_t id, profiles, n, tag, v, type;
		char conn[16];
		/* AudioPort: id, name, profiles, flags (a union), extra audio
		   descriptors, gains, ext (a union) */
		if (rd_enter(&r, &end) < 0 || parcel_read_i32(&r, &id) < 0 || rd_skip_string16(&r) < 0 ||
		    rd_skip_parcelables(&r, &profiles) < 0 || rd_union(&r, &tag) < 0 || parcel_read_i32(&r, &v) < 0 ||
		    rd_skip_parcelables(&r, &n) < 0 || rd_skip_parcelables(&r, &n) < 0 || rd_union(&r, &tag) < 0)
			return -1;
		if (tag == AUDIO_EXT_DEVICE) {
			/* AudioPortDeviceExt's AudioDevice's AudioDeviceDescription:
			   type, connection */
			if (rd_enter(&r, &ext) < 0 || rd_enter(&r, &dev) < 0 || rd_enter(&r, &desc) < 0 ||
			    parcel_read_i32(&r, &type) < 0 || rd_ascii16(&r, conn, sizeof conn) < 0 || r.pos > desc ||
			    desc > dev || dev > ext || ext > end)
				return -1;
			/* A port with no profiles is a template for an external
			   device, which connectExternalDevice makes a port of. */
			for (size_t k = 0; profiles && k < sizeof kinds / sizeof *kinds; k++)
				if (port[kinds[k].port] < 0 && type == kinds[k].type && !strcmp(conn, kinds[k].connection))
					port[kinds[k].port] = id;
		}
		if (r.pos > end)
			return -1;
		r.pos = end;
	}
	return 0;
}

int audio_read_port_configs(const struct parcel *reply, struct audio_config_ids *out, int max)
{
	struct parcel_reader r;
	int32_t count;
	parcel_reader_init(&r, reply->data, reply->size, NULL, 0);
	if (parcel_read_i32(&r, &count) < 0 || count < 0 || (size_t)count > reply->size / 8)
		return -1;
	if (count > max)
		return -2;
	for (int32_t i = 0; i < count; i++) {
		/* AudioPortConfig: id, portId, then what is skipped */
		size_t end;
		if (rd_enter(&r, &end) < 0 || parcel_read_i32(&r, &out[i].id) < 0 || parcel_read_i32(&r, &out[i].port) < 0 ||
		    r.pos > end)
			return -1;
		r.pos = end;
	}
	return count;
}

/* An int[] of at most AUDIO_PATCH_ENDS: 0, -1 when malformed, -2 when
   longer. */
static int rd_ends(struct parcel_reader *r, int32_t *out, int *n)
{
	int32_t count;
	if (parcel_read_i32(r, &count) < 0 || count < -1 || (count > 0 && (size_t)count > (r->size - r->pos) / 4))
		return -1;
	if (count > AUDIO_PATCH_ENDS)
		return -2;
	*n = count < 0 ? 0 : count;
	for (int i = 0; i < *n; i++)
		if (parcel_read_i32(r, &out[i]) < 0)
			return -1;
	return 0;
}

int audio_read_patches(const struct parcel *reply, struct audio_patch_ids *out, int max)
{
	struct parcel_reader r;
	int32_t count;
	parcel_reader_init(&r, reply->data, reply->size, NULL, 0);
	if (parcel_read_i32(&r, &count) < 0 || count < 0 || (size_t)count > reply->size / 8)
		return -1;
	if (count > max)
		return -2;
	for (int32_t i = 0; i < count; i++) {
		/* AudioPatch: id, sourcePortConfigIds, sinkPortConfigIds, then
		   what is skipped */
		size_t end;
		int ret;
		if (rd_enter(&r, &end) < 0 || parcel_read_i32(&r, &out[i].id) < 0)
			return -1;
		if ((ret = rd_ends(&r, out[i].source, &out[i].nsources)) || (ret = rd_ends(&r, out[i].sink, &out[i].nsinks)))
			return ret;
		if (r.pos > end)
			return -1;
		r.pos = end;
	}
	return count;
}

/* setAudioPortConfig's reply: applied, then the suggested config, whose
   id and bytes (marker on) go to *id and suggested. */
static int read_port_config(const struct parcel *reply, int32_t *applied, int32_t *id, struct parcel *suggested)
{
	struct parcel_reader r;
	size_t start, end;
	parcel_reader_init(&r, reply->data, reply->size, NULL, 0);
	if (parcel_read_i32(&r, applied) < 0)
		return -1;
	start = r.pos;
	if (rd_enter(&r, &end) < 0 || parcel_read_i32(&r, id) < 0 || (end - start) % 4)
		return -1;
	wr_words(suggested, reply->data + start, end - start);
	return 0;
}

const char *audio_port_name(enum audio_port p)
{
	static const char *names[AUDIO_NPORTS] = {
		"Telephony Rx (IN_TELEPHONY_RX)", "Telephony Tx (OUT_TELEPHONY_TX)", "microphone (IN_MICROPHONE)",
		"headset microphone (IN_HEADSET)", "earpiece (OUT_SPEAKER_EARPIECE)",  "speaker (OUT_SPEAKER)",
		"wired headset (OUT_HEADSET)",
	};
	return p >= 0 && p < AUDIO_NPORTS ? names[p] : "?";
}

static const char *call_error(int ret)
{
	switch (ret) {
	case -ENOTCONN: return "the module is down";
	case -EIO: return "the transaction failed";
	case -EREMOTEIO: return "the HAL raised an exception";
	case -EPROTO: return "malformed reply";
	case -ENOENT: return "the module has no ITelephony";
	case -ENOMEM: return "out of memory";
	default: return strerror(-ret);
	}
}

static int fail(char *err, size_t errlen, const char *what, int ret)
{
	snprintf(err, errlen, "%s: %s", what, call_error(ret));
	return ret;
}

static int call(struct audio_hal *ah, enum audio_target to, uint32_t code, struct parcel *req, struct parcel *reply)
{
	return req->failed ? -ENOMEM : ah->ops->call(ah->ctx, to, code, req, reply);
}

static int call_int(struct audio_hal *ah, enum audio_target to, uint32_t code, int32_t v)
{
	struct parcel req, reply;
	parcel_init(&req);
	parcel_init(&reply);
	parcel_write_i32(&req, v);
	int ret = call(ah, to, code, &req, &reply);
	parcel_free(&req);
	parcel_free(&reply);
	return ret;
}

void audio_hal_init(struct audio_hal *ah, const struct audio_hal_ops *ops, void *ctx)
{
	memset(ah, 0, sizeof *ah);
	ah->ops = ops;
	ah->ctx = ctx;
	audio_hal_lost(ah);
	ah->unknown = 1;
}

void audio_hal_lost(struct audio_hal *ah)
{
	for (int i = 0; i < AUDIO_NPORTS; i++) {
		ah->port[i] = -1;
		ah->config[i] = 0;
	}
	ah->ports_known = 0;
	ah->unknown = 0;
	ah->mode = AUDIO_MODE_NORMAL;
	ah->rx_patch = ah->tx_patch = 0;
	ah->muted = 0;
	ah->volume = -1;
}

static int ports(struct audio_hal *ah, char *err, size_t errlen)
{
	struct parcel req, reply;
	parcel_init(&req);
	parcel_init(&reply);
	int ret = call(ah, AUDIO_TO_MODULE, AUDIO_GET_PORTS, &req, &reply);
	if (!ret && audio_read_ports(&reply, ah->port) < 0)
		ret = -EPROTO;
	parcel_free(&req);
	parcel_free(&reply);
	if (ret)
		return fail(err, errlen, "getAudioPorts", ret);
	if (ah->port[AUDIO_RX] < 0) {
		snprintf(err, errlen, "getAudioPorts: no %s device port: the module does not route calls",
			 audio_port_name(AUDIO_RX));
		return -ENODEV;
	}
	ah->ports_known = 1;
	return 0;
}

static int read_configs(struct audio_hal *ah, struct audio_config_ids *cfg, int *n, char *err, size_t errlen)
{
	struct parcel req, reply;
	parcel_init(&req);
	parcel_init(&reply);
	int ret = call(ah, AUDIO_TO_MODULE, AUDIO_GET_PORT_CONFIGS, &req, &reply);
	if (!ret)
		*n = audio_read_port_configs(&reply, cfg, AUDIO_MAX_CONFIGS);
	parcel_free(&req);
	parcel_free(&reply);
	if (ret)
		return fail(err, errlen, "getAudioPortConfigs", ret);
	if (*n == -2) {
		snprintf(err, errlen, "getAudioPortConfigs: more than %d port configs", AUDIO_MAX_CONFIGS);
		return -E2BIG;
	}
	return *n < 0 ? fail(err, errlen, "getAudioPortConfigs", -EPROTO) : 0;
}

static int read_patches(struct audio_hal *ah, struct audio_patch_ids *patches, int *n, char *err, size_t errlen)
{
	struct parcel req, reply;
	parcel_init(&req);
	parcel_init(&reply);
	int ret = call(ah, AUDIO_TO_MODULE, AUDIO_GET_PATCHES, &req, &reply);
	if (!ret)
		*n = audio_read_patches(&reply, patches, AUDIO_MAX_PATCHES);
	parcel_free(&req);
	parcel_free(&reply);
	if (ret)
		return fail(err, errlen, "getAudioPatches", ret);
	if (*n == -2) {
		snprintf(err, errlen, "getAudioPatches: more than %d patches, or one with more than %d ends",
			 AUDIO_MAX_PATCHES, AUDIO_PATCH_ENDS);
		return -E2BIG;
	}
	return *n < 0 ? fail(err, errlen, "getAudioPatches", -EPROTO) : 0;
}

/* The call's device port a port config is of; AUDIO_NPORTS for none. */
static enum audio_port config_port(const struct audio_hal *ah, const struct audio_config_ids *cfg, int ncfg,
				   int32_t id)
{
	for (int i = 0; i < ncfg; i++) {
		if (cfg[i].id != id)
			continue;
		for (int p = 0; p < AUDIO_NPORTS; p++)
			if (ah->port[p] >= 0 && ah->port[p] == cfg[i].port)
				return (enum audio_port)p;
		break;
	}
	return AUDIO_NPORTS;
}

struct line {
	char buf[1024];
	size_t len;
};

static void say(struct line *l, const char *fmt, ...)
{
	va_list ap;
	va_start(ap, fmt);
	int n = vsnprintf(l->buf + l->len, sizeof l->buf - l->len, fmt, ap);
	va_end(ap);
	if (n > 0)
		l->len = (size_t)n < sizeof l->buf - l->len ? l->len + (size_t)n : sizeof l->buf - 1;
}

static int is_output(enum audio_port p)
{
	return p == AUDIO_EARPIECE || p == AUDIO_SPEAKER || p == AUDIO_HEADSET;
}

int audio_hal_take_over(struct audio_hal *ah, char *err, size_t errlen)
{
	struct audio_config_ids cfg[AUDIO_MAX_CONFIGS];
	struct audio_patch_ids patches[AUDIO_MAX_PATCHES];
	int ncfg = 0, npatch = 0, ret;
	struct line l = {.len = 0};
	err[0] = 0;
	if (!ah->unknown)
		return 0;
	if ((!ah->ports_known && (ret = ports(ah, err, errlen))) || (ret = read_configs(ah, cfg, &ncfg, err, errlen)) ||
	    (ret = read_patches(ah, patches, &npatch, err, errlen)))
		return ret;
	for (int p = 0; p < AUDIO_NPORTS; p++)
		ah->config[p] = 0;
	ah->rx_patch = ah->tx_patch = 0;
	for (int i = 0; i < npatch; i++) {
		struct audio_patch_ids *pt = &patches[i];
		int ours = 0;
		for (int k = 0; k < pt->nsources; k++)
			ours |= config_port(ah, cfg, ncfg, pt->source[k]) == AUDIO_RX;
		for (int k = 0; k < pt->nsinks; k++)
			ours |= config_port(ah, cfg, ncfg, pt->sink[k]) == AUDIO_TX;
		if (!ours)
			continue;
		enum audio_port from = pt->nsources == 1 ? config_port(ah, cfg, ncfg, pt->source[0]) : AUDIO_NPORTS;
		enum audio_port to = pt->nsinks == 1 ? config_port(ah, cfg, ncfg, pt->sink[0]) : AUDIO_NPORTS;
		if (from == AUDIO_RX && is_output(to) && !ah->rx_patch) {
			ah->rx_patch = pt->id;
			ah->sink = to;
		} else if ((from == AUDIO_MIC || from == AUDIO_HEADSET_MIC) && to == AUDIO_TX && !ah->tx_patch) {
			ah->tx_patch = pt->id;
			ah->source = from;
		} else {
			if ((ret = call_int(ah, AUDIO_TO_MODULE, AUDIO_RESET_PATCH, pt->id))) {
				say(&l, "%scould not reset patch %d: %s", l.len ? "; " : "", pt->id, call_error(ret));
				continue;
			}
			say(&l, "%sreset patch %d", l.len ? "; " : "", pt->id);
			pt->nsources = pt->nsinks = 0;
			continue;
		}
		ah->config[from] = pt->source[0];
		ah->config[to] = pt->sink[0];
		say(&l, "%skept patch %d from %s to %s", l.len ? "; " : "", pt->id, audio_port_name(from),
		    audio_port_name(to));
	}
	for (int i = 0; i < ncfg; i++) {
		enum audio_port p = config_port(ah, cfg, ncfg, cfg[i].id);
		int used = p == AUDIO_NPORTS || ah->config[p] == cfg[i].id;
		for (int k = 0; k < npatch && !used; k++) {
			for (int e = 0; e < patches[k].nsources; e++)
				used |= patches[k].source[e] == cfg[i].id;
			for (int e = 0; e < patches[k].nsinks; e++)
				used |= patches[k].sink[e] == cfg[i].id;
		}
		if (used)
			continue;
		if ((ret = call_int(ah, AUDIO_TO_MODULE, AUDIO_RESET_PORT_CONFIG, cfg[i].id)))
			say(&l, "%scould not reset config %d of the %s: %s", l.len ? "; " : "", cfg[i].id, audio_port_name(p),
			    call_error(ret));
		else
			say(&l, "%sreset config %d of the %s", l.len ? "; " : "", cfg[i].id, audio_port_name(p));
	}
	ah->unknown = 0;
	ah->mode = -1;
	ah->muted = -1;
	if (ah->ops->log) {
		char line[sizeof l.buf + 64];
		snprintf(line, sizeof line, "take-over: %s", l.len ? l.buf : "nothing of an earlier bridge's");
		ah->ops->log(ah->ctx, line);
	}
	return 0;
}

/* As Android's audio framework sets a mode: ITelephony's switch where
   the module has one, then the module's update. */
static int set_mode(struct audio_hal *ah, int mode, char *err, size_t errlen)
{
	int ret = call_int(ah, AUDIO_TO_TELEPHONY, AUDIO_TEL_SWITCH_MODE, mode);
	if (ret && ret != -ENOENT)
		return fail(err, errlen, "switchAudioMode", ret);
	if ((ret = call_int(ah, AUDIO_TO_MODULE, AUDIO_UPDATE_MODE, mode)))
		return fail(err, errlen, "updateAudioMode", ret);
	ah->mode = mode;
	return 0;
}

/* A config of p's device port: the module's suggestion for it, taken
   back as Android's framework does when the first try is not applied. */
static int config(struct audio_hal *ah, enum audio_port p, char *err, size_t errlen)
{
	struct parcel req, reply;
	int32_t applied = 0, id = 0;
	int ret = 0;
	if (ah->config[p])
		return 0;
	if (ah->port[p] < 0) {
		snprintf(err, errlen, "no %s device port", audio_port_name(p));
		return -ENODEV;
	}
	parcel_init(&req);
	audio_write_port_config_request(&req, ah->port[p]);
	for (int tries = 0; tries < 2 && !ret && !applied; tries++) {
		struct parcel suggested;
		parcel_init(&reply);
		parcel_init(&suggested);
		ret = call(ah, AUDIO_TO_MODULE, AUDIO_SET_PORT_CONFIG, &req, &reply);
		if (!ret && read_port_config(&reply, &applied, &id, &suggested) < 0)
			ret = -EPROTO;
		parcel_free(&reply);
		parcel_free(&req);
		req = suggested;
	}
	parcel_free(&req);
	if (ret) {
		char what[96];
		snprintf(what, sizeof what, "setAudioPortConfig %s", audio_port_name(p));
		return fail(err, errlen, what, ret);
	}
	if (!applied || id <= 0) {
		snprintf(err, errlen, "setAudioPortConfig %s: the module applied neither a config nor its own suggestion",
			 audio_port_name(p));
		return -EINVAL;
	}
	ah->config[p] = id;
	return 0;
}

/* *id (0: a new one) as the patch from source's device port to sink's. */
static int patch(struct audio_hal *ah, int32_t *id, enum audio_port source, enum audio_port sink, char *err,
		 size_t errlen)
{
	struct parcel req, reply;
	struct parcel_reader r;
	size_t end;
	int32_t got = 0;
	int ret = config(ah, source, err, errlen);
	if (ret || (ret = config(ah, sink, err, errlen)))
		return ret;
	parcel_init(&req);
	parcel_init(&reply);
	audio_write_patch(&req, *id, ah->config[source], ah->config[sink]);
	ret = call(ah, AUDIO_TO_MODULE, AUDIO_SET_PATCH, &req, &reply);
	parcel_reader_init(&r, reply.data, reply.size, NULL, 0);
	if (!ret && (rd_enter(&r, &end) < 0 || parcel_read_i32(&r, &got) < 0 || got <= 0))
		ret = -EPROTO;
	parcel_free(&req);
	parcel_free(&reply);
	if (ret) {
		char what[128];
		snprintf(what, sizeof what, "setAudioPatch %s to %s", audio_port_name(source), audio_port_name(sink));
		return fail(err, errlen, what, ret);
	}
	*id = got;
	return 0;
}

static int set_volume(struct audio_hal *ah, float volume, char *err, size_t errlen)
{
	struct parcel req, reply;
	parcel_init(&req);
	parcel_init(&reply);
	audio_write_telecom_config(&req, volume);
	int ret = call(ah, AUDIO_TO_TELEPHONY, AUDIO_TEL_SET_CONFIG, &req, &reply);
	parcel_free(&req);
	parcel_free(&reply);
	if (ret)
		return fail(err, errlen, "setTelecomConfig", ret);
	ah->volume = volume;
	return 0;
}

/* The call's end, in the order Android's framework takes: the mode, then
   the patches, then the configs they used. */
static int hang_up(struct audio_hal *ah, char *err, size_t errlen)
{
	int ret;
	if (ah->mode != AUDIO_MODE_NORMAL && (ret = set_mode(ah, AUDIO_MODE_NORMAL, err, errlen)))
		return ret;
	int32_t *patches[] = {&ah->rx_patch, &ah->tx_patch};
	for (size_t i = 0; i < 2; i++) {
		if (*patches[i] && (ret = call_int(ah, AUDIO_TO_MODULE, AUDIO_RESET_PATCH, *patches[i])))
			return fail(err, errlen, "resetAudioPatch", ret);
		*patches[i] = 0;
	}
	for (int p = 0; p < AUDIO_NPORTS; p++) {
		if (ah->config[p] && (ret = call_int(ah, AUDIO_TO_MODULE, AUDIO_RESET_PORT_CONFIG, ah->config[p])))
			return fail(err, errlen, "resetAudioPortConfig", ret);
		ah->config[p] = 0;
	}
	if (ah->muted && (ret = call_int(ah, AUDIO_TO_MODULE, AUDIO_SET_MIC_MUTE, 0)))
		return fail(err, errlen, "setMicMute", ret);
	ah->muted = 0;
	return 0;
}

int audio_hal_set(struct audio_hal *ah, const struct audio_call *want, char *err, size_t errlen)
{
	int ret;
	err[0] = 0;
	if (want->in_call && !is_output(want->output)) {
		snprintf(err, errlen, "%s is no call output", audio_port_name(want->output));
		return -EINVAL;
	}
	if (ah->unknown && (ret = audio_hal_take_over(ah, err, errlen))) {
		/* A module that routes no calls holds none. */
		if (ret != -ENODEV || want->in_call)
			return ret;
		err[0] = 0;
		ah->unknown = 0;
	}
	if (!want->in_call)
		return hang_up(ah, err, errlen);
	if (!ah->ports_known && (ret = ports(ah, err, errlen)))
		return ret;
	if (ah->mode != AUDIO_MODE_IN_CALL && (ret = set_mode(ah, AUDIO_MODE_IN_CALL, err, errlen)))
		return ret;
	enum audio_port sink = want->output, source = AUDIO_MIC;
	if (sink == AUDIO_HEADSET && ah->port[AUDIO_HEADSET_MIC] >= 0)
		source = AUDIO_HEADSET_MIC;
	if (!ah->rx_patch || ah->sink != sink) {
		if ((ret = patch(ah, &ah->rx_patch, AUDIO_RX, sink, err, errlen)))
			return ret;
		ah->sink = sink;
	}
	/* A module without Telephony Tx takes the microphone in its DSP. */
	if (ah->port[AUDIO_TX] >= 0 && ah->port[source] >= 0 && (!ah->tx_patch || ah->source != source)) {
		if ((ret = patch(ah, &ah->tx_patch, source, AUDIO_TX, err, errlen)))
			return ret;
		ah->source = source;
	}
	if (ah->muted < 0 || !want->muted != !ah->muted) {
		if ((ret = call_int(ah, AUDIO_TO_MODULE, AUDIO_SET_MIC_MUTE, want->muted ? 1 : 0)))
			return fail(err, errlen, "setMicMute", ret);
		ah->muted = want->muted;
	}
	float volume = want->volume > 1 ? 1 : want->volume;
	if (volume >= 0 && volume != ah->volume)
		return set_volume(ah, volume, err, errlen);
	return 0;
}
