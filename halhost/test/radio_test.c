/* The radio relay's parts that need no binder device: the AIDL parcel,
   the relay's side towards telephonyd on socketpairs, the fake radio. */
#include "fakeradio.h"
#include "radio.h"
#include "relay.h"

#include <errno.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <unistd.h>

static int failures;

#define CHECK(cond)                                                                                        \
	do {                                                                                               \
		if (!(cond)) {                                                                             \
			fprintf(stderr, "%s:%d: CHECK(%s) failed\n", __FILE__, __LINE__, #cond);           \
			failures++;                                                                        \
		}                                                                                          \
	} while (0)

#define INTS(...) (const int32_t[]){__VA_ARGS__}, sizeof((const int32_t[]){__VA_ARGS__}) / sizeof(int32_t)

static int32_t le32(const uint8_t *p)
{
	return (int32_t)((uint32_t)p[0] | (uint32_t)p[1] << 8 | (uint32_t)p[2] << 16 | (uint32_t)p[3] << 24);
}

static int same_ints(const uint8_t *p, size_t n, const int32_t *want, size_t count)
{
	if (n != 4 * count)
		return 0;
	for (size_t i = 0; i < count; i++)
		if (le32(p + 4 * i) != want[i])
			return 0;
	return 1;
}

static void test_parcel(void)
{
	struct radio_writer w = {0};
	radio_put_i32(&w, -2);
	radio_put_bool(&w, 7);
	radio_put_string(&w, "ab");
	radio_put_string(&w, "");
	radio_put_string(&w, NULL);
	size_t at = radio_begin(&w);
	radio_put_i32(&w, 7);
	radio_end(&w, at);
	CHECK(!w.failed);
	CHECK(same_ints(w.data, w.size, INTS(-2, 1, 2, 0x00620061, 0, 0, 0, -1, 1, 8, 7)));

	struct radio_reader r;
	char s[16];
	radio_reader_init(&r, w.data, w.size);
	CHECK(radio_get_i32(&r) == -2);
	CHECK(radio_get_bool(&r) == 1);
	CHECK(radio_get_string(&r, s, sizeof s) == 0 && !strcmp(s, "ab"));
	CHECK(radio_get_string(&r, s, sizeof s) == 0 && !strcmp(s, ""));
	CHECK(radio_get_string(&r, s, sizeof s) == 1 && !strcmp(s, ""));
	size_t end = radio_enter(&r);
	CHECK(radio_get_i32(&r) == 7);
	radio_leave(&r, end);
	CHECK(radio_reader_done(&r));
	radio_get_i32(&r);
	CHECK(r.bad);
	radio_writer_free(&w);

	/* UTF-8 to UTF-16 and back, a pair of surrogates included. */
	radio_put_string(&w, "\xc3\xa9\xf0\x9f\x98\x80");
	CHECK(!w.failed && same_ints(w.data, w.size, INTS(3, (int32_t)0xd83d00e9u, 0x0000de00)));
	radio_reader_init(&r, w.data, w.size);
	CHECK(radio_get_string(&r, s, sizeof s) == 0 && !strcmp(s, "\xc3\xa9\xf0\x9f\x98\x80") && radio_reader_done(&r));
	radio_reader_init(&r, w.data, w.size);
	radio_get_string(&r, s, 4);
	CHECK(r.bad);
	radio_writer_free(&w);
	radio_put_string(&w, "\xff");
	CHECK(w.failed);
	radio_writer_free(&w);
	radio_put_string(&w, "\xed\xa0\x80");
	CHECK(w.failed);
	radio_writer_free(&w);

	/* What is not there, or not what it says. */
	static const int32_t bad_bool[] = {2};
	radio_reader_init(&r, bad_bool, sizeof bad_bool);
	radio_get_bool(&r);
	CHECK(r.bad);
	static const int32_t no_zero[] = {1, 0x00410041};
	radio_reader_init(&r, no_zero, sizeof no_zero);
	radio_get_string(&r, s, sizeof s);
	CHECK(r.bad);
	static const int32_t lone_surrogate[] = {1, 0x0000d800};
	radio_reader_init(&r, lone_surrogate, sizeof lone_surrogate);
	radio_get_string(&r, s, sizeof s);
	CHECK(r.bad);
	static const int32_t too_long[] = {0x40000000, 0};
	radio_reader_init(&r, too_long, sizeof too_long);
	radio_get_string(&r, s, sizeof s);
	CHECK(r.bad);
	static const int32_t past_end[] = {1, 12, 5};
	radio_reader_init(&r, past_end, sizeof past_end);
	radio_enter(&r);
	CHECK(r.bad);
	static const int32_t null_parcelable[] = {0};
	radio_reader_init(&r, null_parcelable, sizeof null_parcelable);
	radio_enter(&r);
	CHECK(r.bad);
	/* A newer version's fields past those read are skipped. */
	static const int32_t newer[] = {1, 12, 5, 6, 9};
	radio_reader_init(&r, newer, sizeof newer);
	end = radio_enter(&r);
	CHECK(radio_get_i32(&r) == 5);
	radio_leave(&r, end);
	CHECK(!r.bad && radio_get_i32(&r) == 9 && radio_reader_done(&r));
	static const int32_t left_over[] = {5, 6};
	radio_reader_init(&r, left_over, sizeof left_over);
	radio_get_i32(&r);
	CHECK(!radio_reader_done(&r));
}

static void test_packages(void)
{
	CHECK(!strcmp(radio_packages[RADIO_VOICE].iface, "android.hardware.radio.voice.IRadioVoice"));
	CHECK(!strcmp(radio_packages[RADIO_VOICE].response, "android.hardware.radio.voice.IRadioVoiceResponse"));
	CHECK(!strcmp(radio_packages[RADIO_VOICE].indication, "android.hardware.radio.voice.IRadioVoiceIndication"));
	CHECK(!strcmp(radio_packages[RADIO_DATA].service, "android.hardware.radio.data.IRadioData/slot1"));
	static const uint32_t srf[RADIO_SERVICES] = {17, 28, 34, 20, 28, 12};
	for (int s = 0; s < RADIO_SERVICES; s++) {
		CHECK(radio_packages[s].set_response_functions == srf[s]);
		CHECK(strlen(radio_packages[s].hash) == 40);
	}
}

/* The relay's binder side, recorded. */
struct rec {
	char log[2048];
	size_t len;
	char msg[256];
	unsigned fail_attach; /* by service */
	int fail_call;
	uint8_t parcel[64];
	size_t parcel_len;
};

static void logf_(struct rec *r, const char *fmt, ...) __attribute__((format(printf, 2, 3)));

static void logf_(struct rec *r, const char *fmt, ...)
{
	va_list ap;
	va_start(ap, fmt);
	int n = vsnprintf(r->log + r->len, sizeof r->log - r->len, fmt, ap);
	va_end(ap);
	if (n > 0 && (size_t)n < sizeof r->log - r->len)
		r->len += (size_t)n;
}

static void clear(struct rec *r)
{
	r->len = 0;
	r->log[0] = 0;
	r->msg[0] = 0;
}

static int rec_attach(void *ctx, int service, unsigned generation)
{
	struct rec *r = ctx;
	logf_(r, "attach %d %u\n", service, generation);
	return r->fail_attach >> service & 1 ? -1 : 0;
}

static int rec_call(void *ctx, int service, uint32_t code, const uint8_t *parcel, size_t len)
{
	struct rec *r = ctx;
	logf_(r, "call %d %u %zu\n", service, code, len);
	r->parcel_len = len < sizeof r->parcel ? len : sizeof r->parcel;
	memcpy(r->parcel, parcel, r->parcel_len);
	return r->fail_call ? -1 : 0;
}

static void rec_detach(void *ctx, unsigned generation)
{
	logf_(ctx, "detach %u\n", generation);
}

static void rec_closed(void *ctx)
{
	logf_(ctx, "closed\n");
}

static void rec_log(void *ctx, const char *msg)
{
	struct rec *r = ctx;
	snprintf(r->msg, sizeof r->msg, "%s", msg);
}

static const struct relay_ops rec_ops = {rec_attach, rec_call, rec_detach, rec_closed, rec_log};

static struct relay relay;
static uint8_t got[RADIO_MAX_MESSAGE + 16];

static void pair(int sv[2])
{
	if (socketpair(AF_UNIX, SOCK_SEQPACKET | SOCK_CLOEXEC, 0, sv) < 0) {
		perror("socketpair");
		exit(1);
	}
}

/* What telephonyd's end has, or -1 (nothing). */
static ssize_t take(int fd)
{
	return recv(fd, got, sizeof got, MSG_DONTWAIT);
}

static void say(int fd, int kind, int service, uint32_t code, const void *parcel, size_t len)
{
	uint8_t *m = calloc(1, RADIO_HEADER + len);
	m[0] = (uint8_t)kind;
	m[1] = (uint8_t)service;
	for (int i = 0; i < 4; i++)
		m[4 + i] = (uint8_t)(code >> (8 * i));
	if (len)
		memcpy(m + RADIO_HEADER, parcel, len);
	CHECK(send(fd, m, RADIO_HEADER + len, 0) == (ssize_t)(RADIO_HEADER + len));
	free(m);
}

static int is_up(ssize_t n, const int32_t v[RADIO_SERVICES])
{
	static const uint8_t head[RADIO_HEADER] = {RADIO_UP, 0, 0, 0, 0, 0, 0, 0};
	return n == RADIO_HEADER + 4 * RADIO_SERVICES && !memcmp(got, head, RADIO_HEADER) &&
	       same_ints(got + RADIO_HEADER, 4 * RADIO_SERVICES, v, RADIO_SERVICES);
}

static int is_down(ssize_t n, int service)
{
	const uint8_t head[RADIO_HEADER] = {RADIO_DOWN, (uint8_t)service, 0, 0, 0, 0, 0, 0};
	return n == RADIO_HEADER && !memcmp(got, head, RADIO_HEADER);
}

/* A relay with all six services at version 1 and telephonyd's
   connection, told so: sv[1] is telephonyd's end. */
static void connected(struct rec *rec, int sv[2])
{
	memset(rec, 0, sizeof *rec);
	relay_init(&relay, &rec_ops, rec, getuid());
	for (int s = 0; s < RADIO_SERVICES; s++)
		relay_service(&relay, s, 1);
	pair(sv);
	CHECK(relay_accept(&relay, sv[0]) == 0);
	CHECK(is_up(take(sv[1]), (const int32_t[]){1, 1, 1, 1, 1, 1}));
	CHECK(!strcmp(rec->log, "attach 0 1\nattach 1 1\nattach 2 1\nattach 3 1\nattach 4 1\nattach 5 1\n"));
	clear(rec);
}

static void test_relay_refuses_other_users(void)
{
	struct rec rec = {0};
	int sv[2];
	relay_init(&relay, &rec_ops, &rec, getuid() + 1);
	pair(sv);
	CHECK(relay_accept(&relay, sv[0]) == -1);
	CHECK(take(sv[1]) == 0);
	CHECK(strstr(rec.msg, "refusing a connection from user"));
	CHECK(!rec.len);
	close(sv[1]);
}

static void test_relay_up_when_settled(void)
{
	struct rec rec = {0};
	int sv[2];
	relay_init(&relay, &rec_ops, &rec, getuid());
	relay_service(&relay, RADIO_MODEM, 1);
	relay_service(&relay, RADIO_NETWORK, 2);
	relay_settle(&relay);
	CHECK(!rec.len);
	relay_service(&relay, RADIO_VOICE, 1);
	pair(sv);
	CHECK(relay_accept(&relay, sv[0]) == 0);
	/* Not all six, and the others may yet come. */
	CHECK(take(sv[1]) < 0 && errno == EAGAIN);
	CHECK(!rec.len);
	relay_settle(&relay);
	CHECK(!strcmp(rec.log, "attach 0 1\nattach 1 1\nattach 2 1\n"));
	CHECK(is_up(take(sv[1]), (const int32_t[]){1, 2, 1, 0, 0, 0}));
	clear(&rec);

	/* A call on a service telephonyd was not told of goes nowhere. */
	static const int32_t serial[] = {3};
	say(sv[1], RADIO_CALL, RADIO_SIM, 9, serial, sizeof serial);
	CHECK(relay_readable(&relay) == 0);
	CHECK(!rec.len && strstr(rec.msg, "not there"));

	/* One coming late is told after the settling, with fresh callbacks. */
	relay_service(&relay, RADIO_SIM, 1);
	CHECK(take(sv[1]) < 0);
	relay_settle(&relay);
	CHECK(!strcmp(rec.log, "attach 0 2\nattach 1 2\nattach 2 2\nattach 4 2\n"));
	CHECK(is_up(take(sv[1]), (const int32_t[]){1, 2, 1, 0, 1, 0}));
	relay_close(&relay);
	close(sv[1]);
}

static void test_relay_passes_calls_and_callbacks(void)
{
	struct rec rec;
	int sv[2];
	connected(&rec, sv);
	static const int32_t dial[] = {9, 1, 20, 5, 0x00300031, 0x00310030, 0x00000030, 0, -1};
	say(sv[1], RADIO_CALL, RADIO_VOICE, RADIO_VOICE_DIAL, dial, sizeof dial);
	CHECK(relay_readable(&relay) == 0);
	CHECK(!strcmp(rec.log, "call 2 4 36\n"));
	CHECK(rec.parcel_len == sizeof dial && !memcmp(rec.parcel, dial, sizeof dial));
	clear(&rec);
	say(sv[1], RADIO_CALL, RADIO_MODEM, RADIO_MODEM_SET_RADIO_POWER, NULL, 0);
	CHECK(relay_readable(&relay) == 0);
	CHECK(!strcmp(rec.log, "call 0 16 0\n"));
	clear(&rec);
	/* A call that does not go (its service dying) keeps the connection. */
	rec.fail_call = 1;
	say(sv[1], RADIO_CALL, RADIO_VOICE, RADIO_VOICE_HANGUP, dial, 8);
	CHECK(relay_readable(&relay) == 0);
	CHECK(strstr(rec.msg, "did not go"));
	clear(&rec);

	static const int32_t response[] = {1, 16, 0, 9, 0};
	relay_send(&relay, 1, RADIO_RESPONSE, RADIO_VOICE, RADIO_VOICE_DIAL_RESPONSE, (const uint8_t *)response,
		   sizeof response);
	ssize_t n = take(sv[1]);
	static const uint8_t head[RADIO_HEADER] = {RADIO_RESPONSE, RADIO_VOICE, 0, 0, RADIO_VOICE_DIAL_RESPONSE, 0, 0, 0};
	CHECK(n == RADIO_HEADER + (ssize_t)sizeof response && !memcmp(got, head, RADIO_HEADER) &&
	      !memcmp(got + RADIO_HEADER, response, sizeof response));
	static const int32_t indication[] = {0};
	relay_send(&relay, 1, RADIO_INDICATION, RADIO_VOICE, RADIO_VOICE_CALL_STATE_CHANGED, (const uint8_t *)indication,
		   sizeof indication);
	n = take(sv[1]);
	CHECK(n == RADIO_HEADER + 4 && got[0] == RADIO_INDICATION && got[1] == RADIO_VOICE &&
	      got[4] == RADIO_VOICE_CALL_STATE_CHANGED);
	/* An older connection's callbacks are not this one's. */
	relay_send(&relay, 0, RADIO_INDICATION, RADIO_VOICE, RADIO_VOICE_CALL_STATE_CHANGED, (const uint8_t *)indication,
		   sizeof indication);
	CHECK(take(sv[1]) < 0);
	/* Nor does a message too big for telephonyd's go. */
	static uint8_t big[RADIO_MAX_MESSAGE];
	relay_send(&relay, 1, RADIO_RESPONSE, RADIO_VOICE, RADIO_VOICE_GET_CURRENT_CALLS_RESPONSE, big,
		   RADIO_MAX_MESSAGE - RADIO_HEADER + 1);
	CHECK(take(sv[1]) < 0 && strstr(rec.msg, "more than a message holds"));
	relay_send(&relay, 1, RADIO_RESPONSE, RADIO_VOICE, RADIO_VOICE_GET_CURRENT_CALLS_RESPONSE, big,
		   RADIO_MAX_MESSAGE - RADIO_HEADER);
	CHECK(take(sv[1]) == RADIO_MAX_MESSAGE);
	CHECK(!strstr(rec.log, "closed"));
	relay_close(&relay);
	close(sv[1]);
}

static void test_relay_down_and_up(void)
{
	struct rec rec;
	int sv[2];
	connected(&rec, sv);
	relay_service(&relay, RADIO_VOICE, 0);
	CHECK(is_down(take(sv[1]), RADIO_VOICE));
	CHECK(take(sv[1]) < 0);
	static const int32_t indication[] = {0};
	relay_send(&relay, 1, RADIO_INDICATION, RADIO_MODEM, RADIO_MODEM_RIL_CONNECTED, (const uint8_t *)indication,
		   sizeof indication);
	CHECK(take(sv[1]) < 0);
	say(sv[1], RADIO_CALL, RADIO_MODEM, RADIO_MODEM_SET_RADIO_POWER, NULL, 0);
	CHECK(relay_readable(&relay) == 0 && !rec.len && strstr(rec.msg, "not up"));
	/* Without voice there is no up, settled or not. */
	relay_settle(&relay);
	CHECK(take(sv[1]) < 0 && !rec.len);
	/* Back, all six are there: telephonyd is told at once, with callbacks
	   it has not had. */
	relay_service(&relay, RADIO_VOICE, 1);
	CHECK(!strcmp(rec.log, "attach 0 2\nattach 1 2\nattach 2 2\nattach 3 2\nattach 4 2\nattach 5 2\n"));
	CHECK(is_up(take(sv[1]), (const int32_t[]){1, 1, 1, 1, 1, 1}));
	clear(&rec);

	/* A service telephonyd does without: down, and up without it once
	   the rest settle. */
	relay_service(&relay, RADIO_DATA, 0);
	CHECK(is_down(take(sv[1]), RADIO_DATA));
	relay_settle(&relay);
	CHECK(!strcmp(rec.log, "attach 0 3\nattach 1 3\nattach 2 3\nattach 3 3\nattach 4 3\n"));
	CHECK(is_up(take(sv[1]), (const int32_t[]){1, 1, 1, 1, 1, 0}));
	relay_close(&relay);
	close(sv[1]);
}

static void test_relay_attach_fails(void)
{
	struct rec rec = {0};
	int sv[2];
	relay_init(&relay, &rec_ops, &rec, getuid());
	for (int s = 0; s < RADIO_SERVICES; s++)
		relay_service(&relay, s, 1);
	rec.fail_attach = 1u << RADIO_VOICE;
	pair(sv);
	CHECK(relay_accept(&relay, sv[0]) == 0);
	CHECK(!strcmp(rec.log, "attach 0 1\nattach 1 1\nattach 2 1\nattach 3 1\nattach 4 1\nattach 5 1\ndetach 1\n"));
	CHECK(take(sv[1]) < 0);
	clear(&rec);
	rec.fail_attach = 0;
	relay_service(&relay, RADIO_VOICE, 1);
	CHECK(is_up(take(sv[1]), (const int32_t[]){1, 1, 1, 1, 1, 1}));
	clear(&rec);
	/* Gone while telephonyd has it: down first, then up without it. */
	rec.fail_attach = 1u << RADIO_SIM;
	relay_service(&relay, RADIO_MESSAGING, 2);
	CHECK(is_down(take(sv[1]), RADIO_SIM));
	CHECK(is_up(take(sv[1]), (const int32_t[]){1, 1, 1, 2, 0, 1}));
	relay_close(&relay);
	close(sv[1]);
}

static void test_relay_drops_what_is_no_call(void)
{
	static const struct {
		uint8_t head[RADIO_HEADER];
		size_t len;
		const char *why;
	} bad[] = {
		{{RADIO_CALL, 0, 0, 0, 1, 0, 0, 0}, 5, "shorter than its header"},
		{{RADIO_RESPONSE, 0, 0, 0, 1, 0, 0, 0}, 8, "kind 2"},
		{{RADIO_UP, 0, 0, 0, 0, 0, 0, 0}, 8, "kind 4"},
		{{RADIO_CALL, RADIO_SERVICES, 0, 0, 1, 0, 0, 0}, 8, "service 6"},
		{{RADIO_CALL, 0, 1, 0, 1, 0, 0, 0}, 8, "service 0 that is not one"},
		{{RADIO_CALL, 0, 0, 0, 0, 0, 0, 0}, 8, "code 0"},
		{{RADIO_CALL, 0, 0, 0, 0xfe, 0xff, 0xff, 0}, 8, "code 16777214"},
		{{RADIO_CALL, 0, 0, 0, 0xff, 0xff, 0xff, 0}, 8, "code 16777215"},
		{{RADIO_CALL, 0, 0, 0, 1, 0, 0, 0}, RADIO_MAX_MESSAGE + 1, "a message of 65537 bytes"},
	};
	static uint8_t m[RADIO_MAX_MESSAGE + 1];
	for (size_t i = 0; i < sizeof bad / sizeof bad[0]; i++) {
		struct rec rec;
		int sv[2];
		connected(&rec, sv);
		memcpy(m, bad[i].head, bad[i].len < RADIO_HEADER ? bad[i].len : RADIO_HEADER);
		CHECK(send(sv[1], m, bad[i].len, 0) == (ssize_t)bad[i].len);
		CHECK(relay_readable(&relay) == -1);
		CHECK(!strcmp(rec.log, "detach 1\nclosed\n"));
		CHECK(strstr(rec.msg, bad[i].why));
		CHECK(take(sv[1]) == 0);
		CHECK(relay.fd < 0);
		close(sv[1]);
	}
}

static void test_relay_connections(void)
{
	struct rec rec;
	int a[2], b[2];
	connected(&rec, a);
	/* A new connection is telephonyd's again: the one before goes. */
	pair(b);
	CHECK(relay_accept(&relay, b[0]) == 0);
	CHECK(take(a[1]) == 0);
	CHECK(!strcmp(rec.log, "detach 1\nclosed\nattach 0 2\nattach 1 2\nattach 2 2\nattach 3 2\nattach 4 2\nattach 5 2\n"));
	CHECK(is_up(take(b[1]), (const int32_t[]){1, 1, 1, 1, 1, 1}));
	clear(&rec);
	close(a[1]);
	/* telephonyd goes. */
	close(b[1]);
	CHECK(relay_readable(&relay) == -1);
	CHECK(!strcmp(rec.log, "detach 2\nclosed\n"));
	CHECK(strstr(rec.msg, "ended: closed"));
	/* A telephonyd that reads nothing is let go rather than waited for. */
	connected(&rec, a);
	static const int32_t indication[] = {0};
	for (int i = 0; i < 100000 && relay.fd >= 0; i++)
		relay_send(&relay, 1, RADIO_INDICATION, RADIO_NETWORK, RADIO_NETWORK_CURRENT_SIGNAL_STRENGTH,
			   (const uint8_t *)indication, sizeof indication);
	CHECK(relay.fd < 0 && strstr(rec.msg, "it reads nothing"));
	CHECK(!strcmp(rec.log, "detach 1\nclosed\n"));
	close(a[1]);
}

/* The fake radio's binder side, recorded. */
struct sent {
	int service, kind;
	uint32_t code;
	uint8_t p[1024];
	size_t n;
};

struct frec {
	struct sent s[16];
	int n;
	char msg[256];
};

static int frec_send(void *ctx, int service, int kind, uint32_t code, const uint8_t *parcel, size_t len)
{
	struct frec *r = ctx;
	if (r->n == 16 || len > sizeof r->s[0].p)
		return -1;
	struct sent *s = &r->s[r->n++];
	s->service = service;
	s->kind = kind;
	s->code = code;
	memcpy(s->p, parcel, len);
	s->n = len;
	return 0;
}

static void frec_log(void *ctx, const char *msg)
{
	struct frec *r = ctx;
	snprintf(r->msg, sizeof r->msg, "%s", msg);
}

static const struct fakeradio_ops frec_ops = {frec_send, frec_log};

static int sent_is(const struct sent *s, int service, int kind, uint32_t code, const int32_t *want, size_t count)
{
	return s->service == service && s->kind == kind && s->code == code && same_ints(s->p, s->n, want, count);
}

static void request(struct fakeradio *f, int service, uint32_t code, struct radio_writer *w)
{
	CHECK(!w->failed);
	fakeradio_request(f, service, code, w->data, w->size);
	radio_writer_free(w);
}

static void ask(struct fakeradio *f, int service, uint32_t code, int32_t serial)
{
	struct radio_writer w = {0};
	radio_put_i32(&w, serial);
	request(f, service, code, &w);
}

static void power(struct fakeradio *f, int32_t serial, int on)
{
	struct radio_writer w = {0};
	radio_put_i32(&w, serial);
	radio_put_bool(&w, on);
	radio_put_bool(&w, 0);
	radio_put_bool(&w, 0);
	request(f, RADIO_MODEM, RADIO_MODEM_SET_RADIO_POWER, &w);
}

static void dial(struct fakeradio *f, int32_t serial, const char *number)
{
	struct radio_writer w = {0};
	radio_put_i32(&w, serial);
	size_t at = radio_begin(&w);
	radio_put_string(&w, number);
	radio_put_i32(&w, 0);
	radio_put_i32(&w, -1);
	radio_end(&w, at);
	request(f, RADIO_VOICE, RADIO_VOICE_DIAL, &w);
}

static void control(struct fakeradio *f, const char *line, char *out, size_t cap)
{
	struct jbuf b = {0};
	fakeradio_control(f, line, &b);
	CHECK(!b.failed);
	snprintf(out, cap, "%.*s", (int)b.len, b.data ? b.data : "");
	jbuf_free(&b);
}

static void test_fakeradio_registers(void)
{
	struct frec rec = {0};
	struct fakeradio f;
	fakeradio_init(&f, &frec_ops, &rec);
	fakeradio_attached(&f, RADIO_MODEM);
	CHECK(rec.n == 2);
	CHECK(sent_is(&rec.s[0], RADIO_MODEM, RADIO_INDICATION, RADIO_MODEM_RIL_CONNECTED, INTS(0)));
	CHECK(sent_is(&rec.s[1], RADIO_MODEM, RADIO_INDICATION, RADIO_MODEM_RADIO_STATE_CHANGED, INTS(0, 0)));
	rec.n = 0;
	fakeradio_attached(&f, RADIO_NETWORK);
	CHECK(rec.n == 0);

	/* Off: not registered, no operator, no signal. */
	ask(&f, RADIO_NETWORK, RADIO_NETWORK_GET_VOICE_REGISTRATION_STATE, 4);
	CHECK(rec.n == 1 && sent_is(&rec.s[0], RADIO_NETWORK, RADIO_RESPONSE,
				    RADIO_NETWORK_GET_VOICE_REGISTRATION_STATE_RESPONSE,
				    INTS(1, 16, 0, 4, 0, 1, 48, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 0)));
	rec.n = 0;

	power(&f, 7, 1);
	CHECK(rec.n == 2);
	CHECK(sent_is(&rec.s[0], RADIO_MODEM, RADIO_RESPONSE, RADIO_MODEM_SET_RADIO_POWER_RESPONSE, INTS(1, 16, 0, 7, 0)));
	CHECK(sent_is(&rec.s[1], RADIO_MODEM, RADIO_INDICATION, RADIO_MODEM_RADIO_STATE_CHANGED, INTS(0, 10)));
	rec.n = 0;
	power(&f, 8, 1);
	CHECK(rec.n == 1);
	rec.n = 0;

	ask(&f, RADIO_NETWORK, RADIO_NETWORK_GET_VOICE_REGISTRATION_STATE, 9);
	ask(&f, RADIO_NETWORK, RADIO_NETWORK_GET_DATA_REGISTRATION_STATE, 10);
	CHECK(rec.n == 2);
	CHECK(sent_is(&rec.s[0], RADIO_NETWORK, RADIO_RESPONSE, RADIO_NETWORK_GET_VOICE_REGISTRATION_STATE_RESPONSE,
		      INTS(1, 16, 0, 9, 0, 1, 56, 1, 14, 0, 1, 0, 0, 5, 0x00360034, 0x00300030, 0x00000030, 1, 0, 0)));
	CHECK(sent_is(&rec.s[1], RADIO_NETWORK, RADIO_RESPONSE, RADIO_NETWORK_GET_DATA_REGISTRATION_STATE_RESPONSE,
		      INTS(1, 16, 0, 10, 0, 1, 56, 1, 14, 0, 1, 0, 0, 5, 0x00360034, 0x00300030, 0x00000030, 1, 0, 0)));
	rec.n = 0;

	ask(&f, RADIO_NETWORK, RADIO_NETWORK_GET_OPERATOR, 11);
	CHECK(rec.n == 1 && rec.s[0].code == RADIO_NETWORK_GET_OPERATOR_RESPONSE);
	struct radio_reader r;
	char s[3][32];
	radio_reader_init(&r, rec.s[0].p, rec.s[0].n);
	size_t end = radio_enter(&r);
	CHECK(radio_get_i32(&r) == 0 && radio_get_i32(&r) == 11 && radio_get_i32(&r) == 0);
	radio_leave(&r, end);
	for (int i = 0; i < 3; i++)
		radio_get_string(&r, s[i], sizeof s[i]);
	CHECK(radio_reader_done(&r));
	CHECK(!strcmp(s[0], "Kario Mobile") && !strcmp(s[1], "Kario") && !strcmp(s[2], "46000"));
	rec.n = 0;

	ask(&f, RADIO_NETWORK, RADIO_NETWORK_GET_SIGNAL_STRENGTH, 12);
	CHECK(rec.n == 1 && rec.s[0].code == RADIO_NETWORK_GET_SIGNAL_STRENGTH_RESPONSE);
	radio_reader_init(&r, rec.s[0].p, rec.s[0].n);
	radio_leave(&r, radio_enter(&r));
	size_t outer = radio_enter(&r);
	for (int part = 0; part < 7; part++) {
		end = radio_enter(&r);
		if (part == 3)
			CHECK(radio_get_i32(&r) == 99 && radio_get_i32(&r) == 95);
		radio_leave(&r, end);
	}
	radio_leave(&r, outer);
	CHECK(radio_reader_done(&r));
}

static void test_fakeradio_calls(void)
{
	struct frec rec = {0};
	struct fakeradio f;
	char out[512];
	fakeradio_init(&f, &frec_ops, &rec);
	control(&f, "{\"id\":1,\"method\":\"ring\",\"params\":{\"number\":\"13900001234\"}}", out, sizeof out);
	CHECK(!strcmp(out, "{\"id\":1,\"err\":\"ring: the radio is off\"}\n"));
	power(&f, 1, 1);
	rec.n = 0;

	dial(&f, 2, "10010");
	CHECK(rec.n == 2);
	CHECK(sent_is(&rec.s[0], RADIO_VOICE, RADIO_RESPONSE, RADIO_VOICE_DIAL_RESPONSE, INTS(1, 16, 0, 2, 0)));
	CHECK(sent_is(&rec.s[1], RADIO_VOICE, RADIO_INDICATION, RADIO_VOICE_CALL_STATE_CHANGED, INTS(0)));
	CHECK(fakeradio_dialling(&f));
	rec.n = 0;
	ask(&f, RADIO_VOICE, RADIO_VOICE_GET_CURRENT_CALLS, 3);
	CHECK(rec.n == 1 && sent_is(&rec.s[0], RADIO_VOICE, RADIO_RESPONSE, RADIO_VOICE_GET_CURRENT_CALLS_RESPONSE,
				    INTS(1, 16, 0, 3, 0, 1, 1, 84, 2, 1, 129, 0, 0, 0, 1, 0, 5, 0x00300031, 0x00310030,
					 0x00000030, 0, 0, 0, 2, -1, 1, 0, 0)));
	rec.n = 0;
	fakeradio_progress(&f);
	CHECK(f.calls[0].state == 3 && rec.n == 1);
	fakeradio_progress(&f);
	CHECK(f.calls[0].state == 0 && rec.n == 2 && !fakeradio_dialling(&f));
	rec.n = 0;
	fakeradio_progress(&f);
	CHECK(rec.n == 0);

	struct radio_writer w = {0};
	radio_put_i32(&w, 4);
	radio_put_i32(&w, 1);
	request(&f, RADIO_VOICE, RADIO_VOICE_HANGUP, &w);
	CHECK(rec.n == 2 && f.ncalls == 0 && f.hung_up == 1);
	CHECK(sent_is(&rec.s[0], RADIO_VOICE, RADIO_RESPONSE, RADIO_VOICE_HANGUP_CONNECTION_RESPONSE, INTS(1, 16, 0, 4, 0)));
	rec.n = 0;
	ask(&f, RADIO_VOICE, RADIO_VOICE_GET_LAST_CALL_FAIL_CAUSE, 5);
	CHECK(rec.n == 1 && sent_is(&rec.s[0], RADIO_VOICE, RADIO_RESPONSE, RADIO_VOICE_GET_LAST_CALL_FAIL_CAUSE_RESPONSE,
				    INTS(1, 16, 0, 5, 0, 1, 16, 16, 0, 0)));
	rec.n = 0;
	radio_put_i32(&w, 6);
	radio_put_i32(&w, 1);
	request(&f, RADIO_VOICE, RADIO_VOICE_HANGUP, &w);
	CHECK(rec.n == 2 && sent_is(&rec.s[0], RADIO_VOICE, RADIO_RESPONSE, RADIO_VOICE_HANGUP_CONNECTION_RESPONSE,
				    INTS(1, 16, 0, 6, 47)));
	rec.n = 0;

	/* A call comes in, is answered, and the other end hangs up. */
	control(&f, "{\"id\":2,\"method\":\"ring\",\"params\":{\"number\":\"13900001234\"}}", out, sizeof out);
	CHECK(!strcmp(out, "{\"id\":2,\"ok\":true,\"result\":{\"index\":2}}\n"));
	CHECK(rec.n == 2);
	CHECK(sent_is(&rec.s[0], RADIO_VOICE, RADIO_INDICATION, RADIO_VOICE_CALL_RING, INTS(0, 1, 1, 20, 0, 0, 0, 0)));
	CHECK(sent_is(&rec.s[1], RADIO_VOICE, RADIO_INDICATION, RADIO_VOICE_CALL_STATE_CHANGED, INTS(0)));
	CHECK(f.calls[0].state == 4 && f.calls[0].mt && !fakeradio_dialling(&f));
	rec.n = 0;
	ask(&f, RADIO_VOICE, RADIO_VOICE_ACCEPT_CALL, 7);
	CHECK(rec.n == 2 && sent_is(&rec.s[0], RADIO_VOICE, RADIO_RESPONSE, RADIO_VOICE_ACCEPT_CALL_RESPONSE,
				    INTS(1, 16, 0, 7, 0)));
	CHECK(f.calls[0].state == 0 && f.answered == 1);
	rec.n = 0;
	control(&f, "{\"id\":3,\"method\":\"hangup\"}", out, sizeof out);
	CHECK(!strcmp(out, "{\"id\":3,\"ok\":true,\"result\":{\"ended\":1}}\n"));
	CHECK(rec.n == 1 && f.ncalls == 0 && f.cause == 16);
	rec.n = 0;

	/* Rejected. */
	control(&f, "{\"id\":4,\"method\":\"ring\",\"params\":{\"number\":\"10086\"}}", out, sizeof out);
	rec.n = 0;
	ask(&f, RADIO_VOICE, RADIO_VOICE_REJECT_CALL, 8);
	CHECK(rec.n == 2 && sent_is(&rec.s[0], RADIO_VOICE, RADIO_RESPONSE, RADIO_VOICE_REJECT_CALL_RESPONSE,
				    INTS(1, 16, 0, 8, 0)));
	CHECK(f.ncalls == 0 && f.cause == 21 && f.rejected == 1);
	rec.n = 0;

	/* The radio off ends the calls. */
	dial(&f, 9, "10010");
	rec.n = 0;
	power(&f, 10, 0);
	CHECK(rec.n == 3 && f.ncalls == 0 && f.cause == 247);
	CHECK(sent_is(&rec.s[1], RADIO_VOICE, RADIO_INDICATION, RADIO_VOICE_CALL_STATE_CHANGED, INTS(0)));
	CHECK(sent_is(&rec.s[2], RADIO_MODEM, RADIO_INDICATION, RADIO_MODEM_RADIO_STATE_CHANGED, INTS(0, 0)));
	CHECK(f.ndialled == 2 && !strcmp(f.dialled[0], "10010"));
}

static void test_fakeradio_refuses(void)
{
	struct frec rec = {0};
	struct fakeradio f;
	fakeradio_init(&f, &frec_ops, &rec);
	struct radio_writer w = {0};
	radio_put_i32(&w, 1);
	size_t at = radio_begin(&w);
	radio_put_string(&w, "10010");
	radio_end(&w, at);
	request(&f, RADIO_VOICE, RADIO_VOICE_DIAL, &w);
	CHECK(rec.n == 0 && f.ndialled == 0 && strstr(rec.msg, "arguments not its own"));
	ask(&f, RADIO_VOICE, 40, 2);
	CHECK(rec.n == 0 && strstr(rec.msg, "is not one it plays"));
	rec.msg[0] = 0;
	ask(&f, RADIO_VOICE, radio_packages[RADIO_VOICE].response_acknowledgement, 3);
	CHECK(rec.n == 0 && !rec.msg[0]);
	fakeradio_request(&f, RADIO_MODEM, RADIO_MODEM_SET_RADIO_POWER, NULL, 0);
	CHECK(rec.n == 0 && strstr(rec.msg, "without its serial"));
	power(&f, 4, 1);
	rec.n = 0;
	/* Extra bytes after the arguments are not the call's either. */
	radio_put_i32(&w, 5);
	radio_put_i32(&w, 0);
	request(&f, RADIO_NETWORK, RADIO_NETWORK_GET_OPERATOR, &w);
	CHECK(rec.n == 0);
}

static void test_fakeradio_state(void)
{
	struct frec rec = {0};
	struct fakeradio f;
	char out[1024];
	fakeradio_init(&f, &frec_ops, &rec);
	control(&f, "{\"id\":1,\"method\":\"state\"}", out, sizeof out);
	CHECK(!strcmp(out, "{\"id\":1,\"ok\":true,\"result\":{\"radio\":\"off\",\"attached\":0,\"callbacks\":\"modem: no "
			   "setResponseFunctions\",\"calls\":[],\"dialled\":[],\"answered\":0,\"hung_up\":0,"
			   "\"rejected\":0,\"cause\":16}}\n"));
	for (int s = 0; s < RADIO_SERVICES; s++) {
		fakeradio_attached(&f, s);
		fakeradio_callback(&f, s, 0, 1, radio_packages[s].hash);
		fakeradio_callback(&f, s, 1, 1, radio_packages[s].hash);
	}
	power(&f, 1, 1);
	dial(&f, 2, "10\"010");
	control(&f, "{\"id\":2,\"method\":\"state\"}", out, sizeof out);
	CHECK(!strcmp(out, "{\"id\":2,\"ok\":true,\"result\":{\"radio\":\"on\",\"attached\":6,\"callbacks\":\"ok\","
			   "\"calls\":[{\"index\":1,\"state\":\"dialing\",\"incoming\":false,\"number\":\"10\\\"010\"}],"
			   "\"dialled\":[\"10\\\"010\"],\"answered\":0,\"hung_up\":0,\"rejected\":0,\"cause\":16}}\n"));
	/* Callbacks taken anew are asked anew. */
	fakeradio_attached(&f, RADIO_VOICE);
	fakeradio_callback(&f, RADIO_VOICE, 0, 1, radio_packages[RADIO_VOICE].hash);
	control(&f, "{\"id\":3,\"method\":\"state\"}", out, sizeof out);
	CHECK(strstr(out, "\"callbacks\":\"voice Indication: version 0, hash not told\""));
	fakeradio_callback(&f, RADIO_VOICE, 1, 1, radio_packages[RADIO_MODEM].hash);
	control(&f, "{\"id\":4,\"method\":\"state\"}", out, sizeof out);
	CHECK(strstr(out, "\"callbacks\":\"voice Indication: version 1, hash wrong\""));
	fakeradio_callback(&f, RADIO_VOICE, 1, 2, radio_packages[RADIO_VOICE].hash);
	control(&f, "{\"id\":5,\"method\":\"state\"}", out, sizeof out);
	CHECK(strstr(out, "\"callbacks\":\"voice Indication: version 2, hash right\""));

	control(&f, "{\"id\":6,\"method\":\"dance\"}", out, sizeof out);
	CHECK(!strcmp(out, "{\"id\":6,\"err\":\"unknown method dance\"}\n"));
	control(&f, "{\"id\":7}", out, sizeof out);
	CHECK(!strcmp(out, "{\"id\":7,\"err\":\"no method\"}\n"));
	control(&f, "{\"id\":8,\"method\":\"ring\",\"params\":{}}", out, sizeof out);
	CHECK(strstr(out, "\"err\":\"ring: params"));
}

int main(void)
{
	test_parcel();
	test_packages();
	test_relay_refuses_other_users();
	test_relay_up_when_settled();
	test_relay_passes_calls_and_callbacks();
	test_relay_down_and_up();
	test_relay_attach_fails();
	test_relay_drops_what_is_no_call();
	test_relay_connections();
	test_fakeradio_registers();
	test_fakeradio_calls();
	test_fakeradio_refuses();
	test_fakeradio_state();
	if (failures) {
		fprintf(stderr, "radio_test: %d failed\n", failures);
		return 1;
	}
	printf("radio_test: ok\n");
	return 0;
}
