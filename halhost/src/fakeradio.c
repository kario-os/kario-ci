#include "fakeradio.h"

#include <stdarg.h>
#include <stdio.h>
#include <string.h>

/* RadioState, RadioResponseType, RadioIndicationType, RegState,
   RadioTechnology, Call.STATE_*, LastCallFailCause and RadioError as
   version 1 has them. */
enum { RADIO_STATE_OFF = 0, RADIO_STATE_ON = 10 };
enum { SOLICITED = 0, UNSOLICITED = 0 };
enum { NOT_REG = 0, REG_HOME = 1, LTE = 14 };
enum { ACTIVE, HOLDING, DIALING, ALERTING, INCOMING, WAITING };
enum { NORMAL = 16, CALL_REJECTED = 21, RADIO_OFF = 247 };
enum { INVALID_CALL_ID = 47 };
#define NONE 0x7fffffff
#define RSRP 95

static const char *const operator_names[3] = {"Kario Mobile", "Kario", "46000"};
static const char *const state_names[] = {"active", "holding", "dialing", "alerting", "incoming", "waiting"};

static void logf_(struct fakeradio *f, const char *fmt, ...) __attribute__((format(printf, 2, 3)));

static void logf_(struct fakeradio *f, const char *fmt, ...)
{
	char msg[256];
	va_list ap;
	va_start(ap, fmt);
	vsnprintf(msg, sizeof msg, fmt, ap);
	va_end(ap);
	f->ops->log(f->ctx, msg);
}

void fakeradio_init(struct fakeradio *f, const struct fakeradio_ops *ops, void *ctx)
{
	memset(f, 0, sizeof *f);
	f->ops = ops;
	f->ctx = ctx;
	f->radio = RADIO_STATE_OFF;
	f->next_index = 1;
	f->cause = NORMAL;
}

static struct radio_writer response(int32_t serial, int32_t error)
{
	struct radio_writer w = {0};
	size_t at = radio_begin(&w);
	radio_put_i32(&w, SOLICITED);
	radio_put_i32(&w, serial);
	radio_put_i32(&w, error);
	radio_end(&w, at);
	return w;
}

static struct radio_writer indication(void)
{
	struct radio_writer w = {0};
	radio_put_i32(&w, UNSOLICITED);
	return w;
}

static void send_(struct fakeradio *f, int service, int kind, uint32_t code, struct radio_writer *w)
{
	if (w->failed)
		logf_(f, "%s: %u does not fit a message", radio_packages[service].name, code);
	else if (f->ops->send(f->ctx, service, kind, code, w->data, w->size) < 0)
		logf_(f, "%s: %s %u went nowhere", radio_packages[service].name,
		      kind == RADIO_RESPONSE ? "response" : "indication", code);
	radio_writer_free(w);
}

static void calls_changed(struct fakeradio *f)
{
	struct radio_writer w = indication();
	send_(f, RADIO_VOICE, RADIO_INDICATION, RADIO_VOICE_CALL_STATE_CHANGED, &w);
}

static void radio_changed(struct fakeradio *f)
{
	struct radio_writer w = indication();
	radio_put_i32(&w, f->radio);
	send_(f, RADIO_MODEM, RADIO_INDICATION, RADIO_MODEM_RADIO_STATE_CHANGED, &w);
}

void fakeradio_attached(struct fakeradio *f, int service)
{
	f->attached[service]++;
	memset(f->version[service], 0, sizeof f->version[service]);
	memset(f->hash_ok[service], 0, sizeof f->hash_ok[service]);
	if (service != RADIO_MODEM)
		return;
	struct radio_writer w = indication();
	send_(f, RADIO_MODEM, RADIO_INDICATION, RADIO_MODEM_RIL_CONNECTED, &w);
	radio_changed(f);
}

void fakeradio_callback(struct fakeradio *f, int service, int which, int32_t version, const char *hash)
{
	f->version[service][which] = version;
	f->hash_ok[service][which] = hash && !strcmp(hash, radio_packages[service].hash) ? 1 : -1;
}

static void drop_calls(struct fakeradio *f, int (*gone)(const struct fakeradio_call *))
{
	int n = 0;
	for (int i = 0; i < f->ncalls; i++)
		if (!gone(&f->calls[i]))
			f->calls[n++] = f->calls[i];
	f->ncalls = n;
}

static int any(const struct fakeradio_call *c)
{
	(void)c;
	return 1;
}

static int ringing(const struct fakeradio_call *c)
{
	return c->state == INCOMING || c->state == WAITING;
}

/* The calls' handlers: 0, or -1 when the arguments are not the call's
   (nothing is answered, as a vendor's RIL would not). */
static int set_radio_power(struct fakeradio *f, int32_t serial, struct radio_reader *r)
{
	int on = radio_get_bool(r);
	radio_get_bool(r);
	radio_get_bool(r);
	if (!radio_reader_done(r))
		return -1;
	struct radio_writer w = response(serial, 0);
	send_(f, RADIO_MODEM, RADIO_RESPONSE, RADIO_MODEM_SET_RADIO_POWER_RESPONSE, &w);
	int state = on ? RADIO_STATE_ON : RADIO_STATE_OFF;
	if (state == f->radio)
		return 0;
	f->radio = state;
	if (!on && f->ncalls) {
		drop_calls(f, any);
		f->cause = RADIO_OFF;
		calls_changed(f);
	}
	radio_changed(f);
	return 0;
}

static void no_union(struct radio_writer *w)
{
	radio_put_i32(w, 1);
	radio_put_i32(w, 0);
	radio_put_bool(w, 0);
}

static int registration(struct fakeradio *f, int32_t serial, uint32_t code, struct radio_reader *r)
{
	if (!radio_reader_done(r))
		return -1;
	int on = f->radio == RADIO_STATE_ON;
	struct radio_writer w = response(serial, 0);
	size_t at = radio_begin(&w);
	radio_put_i32(&w, on ? REG_HOME : NOT_REG);
	radio_put_i32(&w, on ? LTE : 0);
	radio_put_i32(&w, 0);
	no_union(&w);
	radio_put_string(&w, on ? operator_names[2] : "");
	no_union(&w);
	radio_end(&w, at);
	send_(f, RADIO_NETWORK, RADIO_RESPONSE, code, &w);
	return 0;
}

static int get_operator(struct fakeradio *f, int32_t serial, struct radio_reader *r)
{
	if (!radio_reader_done(r))
		return -1;
	struct radio_writer w = response(serial, 0);
	for (int i = 0; i < 3; i++)
		radio_put_string(&w, f->radio == RADIO_STATE_ON ? operator_names[i] : "");
	send_(f, RADIO_NETWORK, RADIO_RESPONSE, RADIO_NETWORK_GET_OPERATOR_RESPONSE, &w);
	return 0;
}

static void ints(struct radio_writer *w, int n, const int32_t *v)
{
	size_t at = radio_begin(w);
	for (int i = 0; i < n; i++)
		radio_put_i32(w, v[i]);
	radio_end(w, at);
}

/* SignalStrength: GSM, CDMA, EVDO, LTE (its RSRP), TD-SCDMA, WCDMA, NR. */
static void signal_strength(struct fakeradio *f, struct radio_writer *w)
{
	int32_t rsrp = f->radio == RADIO_STATE_ON ? RSRP : NONE;
	size_t at = radio_begin(w);
	ints(w, 3, (const int32_t[]){99, NONE, NONE});
	ints(w, 2, (const int32_t[]){NONE, NONE});
	ints(w, 3, (const int32_t[]){NONE, NONE, NONE});
	ints(w, 7, (const int32_t[]){99, rsrp, NONE, NONE, NONE, NONE, NONE});
	ints(w, 3, (const int32_t[]){NONE, NONE, NONE});
	ints(w, 4, (const int32_t[]){99, 99, 255, 255});
	ints(w, 8, (const int32_t[]){NONE, NONE, NONE, NONE, NONE, NONE, NONE, -1});
	radio_end(w, at);
}

static int get_signal_strength(struct fakeradio *f, int32_t serial, struct radio_reader *r)
{
	if (!radio_reader_done(r))
		return -1;
	struct radio_writer w = response(serial, 0);
	signal_strength(f, &w);
	send_(f, RADIO_NETWORK, RADIO_RESPONSE, RADIO_NETWORK_GET_SIGNAL_STRENGTH_RESPONSE, &w);
	return 0;
}

static int dial(struct fakeradio *f, int32_t serial, struct radio_reader *r, int emergency)
{
	char number[FAKERADIO_NUMBER], urn[FAKERADIO_NUMBER];
	size_t end = radio_enter(r);
	radio_get_string(r, number, sizeof number);
	radio_get_i32(r);
	int32_t uus = radio_get_i32(r);
	radio_leave(r, end);
	if (emergency) {
		radio_get_i32(r);
		int32_t urns = radio_get_i32(r);
		for (int32_t i = 0; i < urns && !r->bad; i++)
			radio_get_string(r, urn, sizeof urn);
		radio_get_i32(r);
		radio_get_bool(r);
		radio_get_bool(r);
	}
	if (!radio_reader_done(r) || (uus != 0 && uus != -1))
		return -1;
	if (f->ndialled < FAKERADIO_DIALLED)
		strcpy(f->dialled[f->ndialled++], number);
	int full = f->ncalls == FAKERADIO_CALLS;
	struct radio_writer w = response(serial, full ? INVALID_CALL_ID : 0);
	send_(f, RADIO_VOICE, RADIO_RESPONSE, emergency ? RADIO_VOICE_EMERGENCY_DIAL_RESPONSE : RADIO_VOICE_DIAL_RESPONSE,
	      &w);
	if (full)
		return 0;
	struct fakeradio_call *c = &f->calls[f->ncalls++];
	*c = (struct fakeradio_call){.index = f->next_index++, .state = DIALING};
	strcpy(c->number, number);
	calls_changed(f);
	return 0;
}

static int accept_call(struct fakeradio *f, int32_t serial, struct radio_reader *r)
{
	if (!radio_reader_done(r))
		return -1;
	int found = 0;
	for (int i = 0; i < f->ncalls; i++) {
		if (ringing(&f->calls[i])) {
			f->calls[i].state = ACTIVE;
			found = 1;
		}
	}
	f->answered += (unsigned)found;
	struct radio_writer w = response(serial, found ? 0 : INVALID_CALL_ID);
	send_(f, RADIO_VOICE, RADIO_RESPONSE, RADIO_VOICE_ACCEPT_CALL_RESPONSE, &w);
	calls_changed(f);
	return 0;
}

static int hangup(struct fakeradio *f, int32_t serial, struct radio_reader *r)
{
	int32_t index = radio_get_i32(r);
	if (!radio_reader_done(r))
		return -1;
	int n = 0, found = 0;
	for (int i = 0; i < f->ncalls; i++) {
		if (f->calls[i].index == index)
			found = 1;
		else
			f->calls[n++] = f->calls[i];
	}
	f->ncalls = n;
	if (found) {
		f->cause = NORMAL;
		f->hung_up++;
	}
	struct radio_writer w = response(serial, found ? 0 : INVALID_CALL_ID);
	send_(f, RADIO_VOICE, RADIO_RESPONSE, RADIO_VOICE_HANGUP_CONNECTION_RESPONSE, &w);
	calls_changed(f);
	return 0;
}

static int reject_call(struct fakeradio *f, int32_t serial, struct radio_reader *r)
{
	if (!radio_reader_done(r))
		return -1;
	drop_calls(f, ringing);
	f->cause = CALL_REJECTED;
	f->rejected++;
	struct radio_writer w = response(serial, 0);
	send_(f, RADIO_VOICE, RADIO_RESPONSE, RADIO_VOICE_REJECT_CALL_RESPONSE, &w);
	calls_changed(f);
	return 0;
}

static int get_current_calls(struct fakeradio *f, int32_t serial, struct radio_reader *r)
{
	if (!radio_reader_done(r))
		return -1;
	struct radio_writer w = response(serial, 0);
	radio_put_i32(&w, f->ncalls);
	for (int i = 0; i < f->ncalls; i++) {
		const struct fakeradio_call *c = &f->calls[i];
		size_t at = radio_begin(&w);
		radio_put_i32(&w, c->state);
		radio_put_i32(&w, c->index);
		radio_put_i32(&w, 129);
		radio_put_bool(&w, 0);
		radio_put_bool(&w, c->mt);
		radio_put_i32(&w, 0);
		radio_put_bool(&w, 1);
		radio_put_bool(&w, 0);
		radio_put_string(&w, c->number);
		radio_put_i32(&w, 0);
		radio_put_string(&w, "");
		radio_put_i32(&w, 2);
		radio_put_i32(&w, -1);
		radio_put_i32(&w, 1);
		radio_put_string(&w, "");
		radio_end(&w, at);
	}
	send_(f, RADIO_VOICE, RADIO_RESPONSE, RADIO_VOICE_GET_CURRENT_CALLS_RESPONSE, &w);
	return 0;
}

static int get_last_call_fail_cause(struct fakeradio *f, int32_t serial, struct radio_reader *r)
{
	if (!radio_reader_done(r))
		return -1;
	struct radio_writer w = response(serial, 0);
	size_t at = radio_begin(&w);
	radio_put_i32(&w, f->cause);
	radio_put_string(&w, "");
	radio_end(&w, at);
	send_(f, RADIO_VOICE, RADIO_RESPONSE, RADIO_VOICE_GET_LAST_CALL_FAIL_CAUSE_RESPONSE, &w);
	return 0;
}

void fakeradio_request(struct fakeradio *f, int service, uint32_t code, const uint8_t *parcel, size_t len)
{
	const char *name = radio_packages[service].name;
	if (code == radio_packages[service].response_acknowledgement)
		return;
	struct radio_reader r;
	radio_reader_init(&r, parcel, len);
	int32_t serial = radio_get_i32(&r);
	int ret;
	switch (r.bad ? 0 : service << 16 | code) {
	case RADIO_MODEM << 16 | RADIO_MODEM_SET_RADIO_POWER:
		ret = set_radio_power(f, serial, &r);
		break;
	case RADIO_NETWORK << 16 | RADIO_NETWORK_GET_VOICE_REGISTRATION_STATE:
		ret = registration(f, serial, RADIO_NETWORK_GET_VOICE_REGISTRATION_STATE_RESPONSE, &r);
		break;
	case RADIO_NETWORK << 16 | RADIO_NETWORK_GET_DATA_REGISTRATION_STATE:
		ret = registration(f, serial, RADIO_NETWORK_GET_DATA_REGISTRATION_STATE_RESPONSE, &r);
		break;
	case RADIO_NETWORK << 16 | RADIO_NETWORK_GET_OPERATOR:
		ret = get_operator(f, serial, &r);
		break;
	case RADIO_NETWORK << 16 | RADIO_NETWORK_GET_SIGNAL_STRENGTH:
		ret = get_signal_strength(f, serial, &r);
		break;
	case RADIO_VOICE << 16 | RADIO_VOICE_DIAL:
		ret = dial(f, serial, &r, 0);
		break;
	case RADIO_VOICE << 16 | RADIO_VOICE_EMERGENCY_DIAL:
		ret = dial(f, serial, &r, 1);
		break;
	case RADIO_VOICE << 16 | RADIO_VOICE_ACCEPT_CALL:
		ret = accept_call(f, serial, &r);
		break;
	case RADIO_VOICE << 16 | RADIO_VOICE_HANGUP:
		ret = hangup(f, serial, &r);
		break;
	case RADIO_VOICE << 16 | RADIO_VOICE_REJECT_CALL:
		ret = reject_call(f, serial, &r);
		break;
	case RADIO_VOICE << 16 | RADIO_VOICE_GET_CURRENT_CALLS:
		ret = get_current_calls(f, serial, &r);
		break;
	case RADIO_VOICE << 16 | RADIO_VOICE_GET_LAST_CALL_FAIL_CAUSE:
		ret = get_last_call_fail_cause(f, serial, &r);
		break;
	case 0:
		logf_(f, "%s: call %u without its serial", name, code);
		return;
	default:
		logf_(f, "%s: call %u is not one it plays", name, code);
		return;
	}
	if (ret < 0)
		logf_(f, "%s: call %u with arguments not its own", name, code);
}

int fakeradio_dialling(const struct fakeradio *f)
{
	for (int i = 0; i < f->ncalls; i++)
		if (!f->calls[i].mt && (f->calls[i].state == DIALING || f->calls[i].state == ALERTING))
			return 1;
	return 0;
}

void fakeradio_progress(struct fakeradio *f)
{
	int changed = 0;
	for (int i = 0; i < f->ncalls; i++) {
		struct fakeradio_call *c = &f->calls[i];
		if (!c->mt && (c->state == DIALING || c->state == ALERTING)) {
			c->state = c->state == DIALING ? ALERTING : ACTIVE;
			changed = 1;
		}
	}
	if (changed)
		calls_changed(f);
}

static int ring(struct fakeradio *f, const char *number)
{
	if (f->radio != RADIO_STATE_ON || f->ncalls == FAKERADIO_CALLS)
		return -1;
	struct fakeradio_call *c = &f->calls[f->ncalls++];
	*c = (struct fakeradio_call){.index = f->next_index++, .state = f->ncalls > 1 ? WAITING : INCOMING, .mt = 1};
	strcpy(c->number, number);
	struct radio_writer w = indication();
	radio_put_bool(&w, 1);
	size_t at = radio_begin(&w);
	radio_put_bool(&w, 0);
	radio_put_i32(&w, 0);
	radio_put_i32(&w, 0);
	radio_put_i32(&w, 0);
	radio_end(&w, at);
	send_(f, RADIO_VOICE, RADIO_INDICATION, RADIO_VOICE_CALL_RING, &w);
	calls_changed(f);
	return c->index;
}

/* "ok" when every service took callbacks that answer as version 1's,
   else the first that does not. */
static void callbacks(const struct fakeradio *f, char *out, size_t cap)
{
	static const char *const which[2] = {"Response", "Indication"};
	for (int s = 0; s < RADIO_SERVICES; s++) {
		const char *name = radio_packages[s].name;
		if (!f->attached[s]) {
			snprintf(out, cap, "%s: no setResponseFunctions", name);
			return;
		}
		for (int i = 0; i < 2; i++) {
			if (f->version[s][i] != RADIO_CALLBACK_VERSION || f->hash_ok[s][i] != 1) {
				snprintf(out, cap, "%s %s: version %d, hash %s", name, which[i], (int)f->version[s][i],
					 f->hash_ok[s][i] > 0 ? "right" : f->hash_ok[s][i] < 0 ? "wrong" : "not told");
				return;
			}
		}
	}
	snprintf(out, cap, "ok");
}

static void state(struct fakeradio *f, struct jbuf *out)
{
	char cb[128];
	unsigned attached = 0;
	for (int s = 0; s < RADIO_SERVICES; s++)
		attached += f->attached[s] ? 1 : 0;
	callbacks(f, cb, sizeof cb);
	jbuf_printf(out, "\"ok\":true,\"result\":{\"radio\":\"%s\",\"attached\":%u,\"callbacks\":",
		    f->radio == RADIO_STATE_ON ? "on" : "off", attached);
	jbuf_put_string(out, cb);
	jbuf_printf(out, ",\"calls\":[");
	for (int i = 0; i < f->ncalls; i++) {
		const struct fakeradio_call *c = &f->calls[i];
		jbuf_printf(out, "%s{\"index\":%d,\"state\":\"%s\",\"incoming\":%s,\"number\":", i ? "," : "", c->index,
			    state_names[c->state], c->mt ? "true" : "false");
		jbuf_put_string(out, c->number);
		jbuf_printf(out, "}");
	}
	jbuf_printf(out, "],\"dialled\":[");
	for (int i = 0; i < f->ndialled; i++) {
		jbuf_printf(out, "%s", i ? "," : "");
		jbuf_put_string(out, f->dialled[i]);
	}
	jbuf_printf(out, "],\"answered\":%u,\"hung_up\":%u,\"rejected\":%u,\"cause\":%d}}\n", f->answered, f->hung_up,
		    f->rejected, f->cause);
}

void fakeradio_control(struct fakeradio *f, const char *line, struct jbuf *out)
{
	long long id = 0;
	char method[32];
	const char *v = json_find(line, "id");
	if (v)
		json_int(v, &id);
	jbuf_printf(out, "{\"id\":%lld,", id);
	v = json_find(line, "method");
	if (!v || json_string(v, method, sizeof method) < 0) {
		jbuf_printf(out, "\"err\":\"no method\"}\n");
		return;
	}
	if (!strcmp(method, "state")) {
		state(f, out);
		return;
	}
	if (!strcmp(method, "ring")) {
		char number[FAKERADIO_NUMBER];
		const char *params = json_find(line, "params");
		const char *n = params ? json_find(params, "number") : NULL;
		if (!n || json_string(n, number, sizeof number) < 0 || !number[0]) {
			jbuf_printf(out, "\"err\":\"ring: params {\\\"number\\\": at most %d bytes}\"}\n",
				    FAKERADIO_NUMBER - 1);
			return;
		}
		int index = ring(f, number);
		if (index < 0)
			jbuf_printf(out, "\"err\":\"ring: %s\"}\n", f->radio != RADIO_STATE_ON ? "the radio is off" : "no line free");
		else
			jbuf_printf(out, "\"ok\":true,\"result\":{\"index\":%d}}\n", index);
		return;
	}
	if (!strcmp(method, "hangup")) {
		int ended = f->ncalls;
		if (ended) {
			drop_calls(f, any);
			f->cause = NORMAL;
			calls_changed(f);
		}
		jbuf_printf(out, "\"ok\":true,\"result\":{\"ended\":%d}}\n", ended);
		return;
	}
	char err[64];
	snprintf(err, sizeof err, "unknown method %s", method);
	jbuf_printf(out, "\"err\":");
	jbuf_put_string(out, err);
	jbuf_printf(out, "}\n");
}
