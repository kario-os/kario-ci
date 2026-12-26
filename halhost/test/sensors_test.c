/* The sensors bridge's parts that need no binder device: the queues it
   shares with the vendor's HAL, ISensors' Event and SensorInfo, the
   answers to AIDL's meta transactions, Kario's sensor protocol in front of
   a fake HAL, and the way from the event queue to a client's socket. */
#define _GNU_SOURCE
#include "aidl.h"
#include "check.h"
#include "fmq.h"
#include "parcel.h"
#include "sensorhub.h"
#include "sensorq.h"
#include "sensors.h"

#include <errno.h>
#include <fcntl.h>
#include <math.h>
#include <poll.h>
#include <pthread.h>
#include <signal.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

/* The 6T's light and proximity sensors as its sensors HAL might list
   them, with an accelerometer the protocol has no type for and a second
   light sensor of the same name that wakes the phone. */
static const struct sensor_info phone[] = {
	{1, "stk3x1x Light", SENSOR_TYPE_LIGHT, 10000, 0.5f, 0, 0, SENSOR_FLAG_ON_CHANGE_MODE},
	{2, "stk3x1x Proximity Wakeup", SENSOR_TYPE_PROXIMITY, 5, 5, 0, 0,
	 SENSOR_FLAG_WAKE_UP | SENSOR_FLAG_ON_CHANGE_MODE},
	{3, "stk3x1x Proximity", SENSOR_TYPE_PROXIMITY, 5, 5, 0, 0, SENSOR_FLAG_ON_CHANGE_MODE},
	{4, "bmi160 Accelerometer", 1, 39.2f, 0.01f, 5000, 200000, 0},
	{5, "stk3x1x Light", SENSOR_TYPE_LIGHT, 10000, 0.5f, 100000, 1000000, SENSOR_FLAG_WAKE_UP},
};
#define NPHONE ((int)(sizeof phone / sizeof phone[0]))

static long ms_since(const struct timespec *t0)
{
	struct timespec t;
	clock_gettime(CLOCK_MONOTONIC, &t);
	return (t.tv_sec - t0->tv_sec) * 1000 + (t.tv_nsec - t0->tv_nsec) / 1000000;
}

static void test_fmq_queue(void)
{
	struct fmq q, v;
	struct stat st;
	uint8_t in[256 * 4], out[256 * 4];
	long page = sysconf(_SC_PAGESIZE);

	CHECK(fmq_create(&q, 4, 0) == -EINVAL);
	CHECK(fmq_create(&q, 0, 4) == -EINVAL);
	CHECK(fmq_create(&q, SENSORS_EVENT_SIZE, SENSORS_QUEUE_LEN) == 0);
	/* libfmq's layout: the HAL finds each part where its own queue has it. */
	CHECK(q.grantor[FMQ_READ_PTR].offset == 0 && q.grantor[FMQ_READ_PTR].extent == 8);
	CHECK(q.grantor[FMQ_WRITE_PTR].offset == 8 && q.grantor[FMQ_WRITE_PTR].extent == 8);
	CHECK(q.grantor[FMQ_DATA].offset == 16 && q.grantor[FMQ_DATA].extent == 96 * 256);
	CHECK(q.grantor[FMQ_EVENT_FLAG].offset == 16 + 96 * 256 && q.grantor[FMQ_EVENT_FLAG].extent == 4);
	CHECK(fstat(q.fd, &st) == 0 && st.st_size % page == 0 && st.st_size >= 16 + 96 * 256 + 4);
	/* Sealed: the HAL cannot shrink it under the bridge's mapping. */
	CHECK(ftruncate(q.fd, 0) < 0 && errno == EPERM);
	fmq_close(&q);
	/* The flag word at the next 8 bytes after a ring of 12. */
	CHECK(fmq_create(&q, 4, 3) == 0 && q.grantor[FMQ_EVENT_FLAG].offset == 32);
	fmq_close(&q);

	CHECK(fmq_create(&q, 4, 256) == 0);
	CHECK(fmq_attach(&v, dup(q.fd), q.grantor, FMQ_GRANTORS, 4, 0) == 0);
	for (size_t i = 0; i < sizeof in; i++)
		in[i] = (uint8_t)(i * 7 + 1);
	CHECK(fmq_available_to_write(&q) == 256 && fmq_available_to_read(&v) == 0);
	CHECK(fmq_read(&v, out, 1) == -EAGAIN);
	CHECK(fmq_write(&q, in, 200) == 0);
	CHECK(fmq_available_to_read(&v) == 200 && fmq_available_to_write(&q) == 56);
	CHECK(fmq_write(&q, in, 57) == -EAGAIN);
	CHECK(fmq_read(&v, out, 200) == 0 && !memcmp(out, in, 200 * 4));
	/* Across the end of the ring. */
	CHECK(fmq_write(&q, in, 100) == 0);
	memset(out, 0, sizeof out);
	CHECK(fmq_read(&v, out, 100) == 0 && !memcmp(out, in, 100 * 4));
	CHECK(atomic_load(v.read_ptr) == 300 * 4 && atomic_load(q.write_ptr) == 300 * 4);
	CHECK(fmq_write(&q, in, 256) == 0 && fmq_write(&q, in, 1) == -EAGAIN);
	CHECK(fmq_read(&v, out, 257) == -EAGAIN);
	CHECK(fmq_read(&v, out, 256) == 0 && !memcmp(out, in, 256 * 4));

	/* Counters the other process scribbled over: nothing read from past
	   the ring; flushing mends a write counter too far ahead. */
	atomic_store(q.write_ptr, atomic_load(q.read_ptr) + 257 * 4);
	CHECK(fmq_broken(&v) && fmq_available_to_read(&v) == 0 && fmq_available_to_write(&q) == 0);
	CHECK(fmq_read(&v, out, 1) == -EIO && fmq_write(&q, in, 1) == -EIO);
	fmq_flush(&v);
	CHECK(!fmq_broken(&v) && fmq_write(&q, in, 1) == 0 && fmq_read(&v, out, 1) == 0);
	atomic_store(q.write_ptr, atomic_load(q.read_ptr) + 2);
	CHECK(fmq_read(&v, out, 1) == -EIO);
	atomic_store(q.write_ptr, atomic_load(q.read_ptr) - 4);
	CHECK(fmq_read(&v, out, 1) == -EIO);
	/* Attaching as libfmq does zeroes them. */
	fmq_close(&v);
	CHECK(fmq_attach(&v, dup(q.fd), q.grantor, FMQ_GRANTORS, 4, 1) == 0);
	CHECK(atomic_load(q.read_ptr) == 0 && atomic_load(q.write_ptr) == 0 && !fmq_broken(&q));
	fmq_close(&v);

	/* Descriptors of no such queue: refused, their fd closed. */
	static const struct {
		int i;
		struct fmq_grantor g;
	} bad[] = {
		{FMQ_DATA, {1, 16, 1024}},          /* in another fd */
		{FMQ_DATA, {0, 12, 1024}},          /* not on a word */
		{FMQ_DATA, {0, -8, 1024}},          /* before the memory */
		{FMQ_DATA, {0, 16, 1022}},          /* no whole number of items */
		{FMQ_DATA, {0, 16, 1 << 20}},       /* past the memory */
		{FMQ_EVENT_FLAG, {0, 1 << 20, 4}},  /* past the memory */
		{FMQ_READ_PTR, {0, 0, 4}},          /* no counter */
		{FMQ_EVENT_FLAG, {0, 1040, 8}},     /* no flag word */
	};
	for (size_t k = 0; k < sizeof bad / sizeof bad[0]; k++) {
		struct fmq_grantor g[FMQ_GRANTORS];
		memcpy(g, q.grantor, sizeof g);
		g[bad[k].i] = bad[k].g;
		int fd = dup(q.fd);
		if (fmq_attach(&v, fd, g, FMQ_GRANTORS, 4, 0) != -EINVAL) {
			fprintf(stderr, "sensors_test: bad descriptor %zu taken\n", k);
			failures++;
			fmq_close(&v);
			continue;
		}
		CHECK(fcntl(fd, F_GETFD) < 0 && errno == EBADF);
	}
	CHECK(fmq_attach(&v, dup(q.fd), q.grantor, FMQ_GRANTORS - 1, 4, 0) == -EINVAL);
	CHECK(fmq_attach(&v, dup(q.fd), q.grantor, FMQ_GRANTORS, 3, 0) == -EINVAL);
	CHECK(fmq_attach(&v, -1, q.grantor, FMQ_GRANTORS, 4, 0) == -EINVAL);
	fmq_close(&q);
}

struct waiter {
	struct fmq *q;
	uint32_t bits, got;
	int ret;
};

static void *wait_thread(void *arg)
{
	struct waiter *w = arg;
	w->ret = fmq_wait(w->q, w->bits, 5000, &w->got);
	return NULL;
}

static void test_fmq_flag(void)
{
	struct fmq q, v;
	struct timespec t0;
	uint32_t got;

	CHECK(fmq_create(&q, 4, 16) == 0);
	CHECK(fmq_attach(&v, dup(q.fd), q.grantor, FMQ_GRANTORS, 4, 0) == 0);
	clock_gettime(CLOCK_MONOTONIC, &t0);
	CHECK(fmq_wait(&q, 1, 50, &got) == -ETIMEDOUT && got == 0);
	CHECK(ms_since(&t0) >= 49);
	/* Woken before it waits: at once, and the bit is cleared. */
	CHECK(fmq_wake(&v, 2) == 0);
	CHECK(fmq_wait(&q, 1 | 2, 0, &got) == 0 && got == 2);
	CHECK(fmq_wait(&q, 2, 0, &got) == -ETIMEDOUT);
	/* A bit it does not wait for stays for whoever does. */
	CHECK(fmq_wake(&v, 4) == 0);
	CHECK(fmq_wait(&q, 1, 0, &got) == -ETIMEDOUT);
	CHECK(fmq_wait(&q, 4, 0, &got) == 0 && got == 4);

	/* Woken through another mapping of the word: the futex is shared. */
	struct waiter w = {&q, 1, 0, -1};
	pthread_t t;
	CHECK(pthread_create(&t, NULL, wait_thread, &w) == 0);
	usleep(20000);
	CHECK(fmq_wake(&v, 1) == 0);
	pthread_join(t, NULL);
	CHECK(w.ret == 0 && w.got == 1);

	/* Another process with only the fd and the grantors, as the HAL. */
	int fd = dup(q.fd);
	pid_t pid = fork();
	if (pid == 0) {
		struct fmq c;
		uint32_t items[3] = {7, 8, 9}, bits;
		if (fmq_attach(&c, fd, q.grantor, FMQ_GRANTORS, 4, 0) || fmq_write(&c, items, 3) ||
		    fmq_wake(&c, SENSORS_EVENTS_READ_AND_PROCESS))
			_exit(1);
		_exit(fmq_wait(&c, SENSORS_EVENTS_READ, 5000, &bits) == 0 ? 0 : 2);
	}
	close(fd);
	CHECK(pid > 0);
	if (pid > 0) {
		uint32_t items[3] = {0};
		int status = -1;
		CHECK(fmq_wait(&q, SENSORS_EVENTS_READ_AND_PROCESS, 5000, &got) == 0);
		CHECK(fmq_read(&q, items, 3) == 0 && items[0] == 7 && items[2] == 9);
		CHECK(fmq_wake(&q, SENSORS_EVENTS_READ) == 0);
		CHECK(waitpid(pid, &status, 0) == pid && WIFEXITED(status) && WEXITSTATUS(status) == 0);
	}
	fmq_close(&v);
	fmq_close(&q);
}

/* A String16 of n UTF-16 units, as a Parcel holds it. */
static void string16(struct parcel *p, const uint16_t *s, int32_t n)
{
	parcel_write_i32(p, n);
	for (int32_t i = 0; i <= n; i += 2) {
		uint16_t pair[2] = {i < n ? s[i] : 0, i + 1 < n ? s[i + 1] : 0};
		int32_t word;
		memcpy(&word, pair, 4);
		parcel_write_i32(p, word);
	}
}

static void test_parcel_more(void)
{
	struct parcel p;
	struct parcel_reader r;
	int64_t l;
	float f;
	int32_t v;
	size_t end;
	char s[16];
	/* 'l', U+5149, U+1F600 as a surrogate pair, an unpaired surrogate, a
	   NUL, 'x'. */
	static const uint16_t name[] = {'l', 0x5149, 0xd83d, 0xde00, 0xdc00, 0, 'x'};

	parcel_init(&p);
	parcel_write_i64(&p, -5000000000LL);
	parcel_write_float(&p, 0.25f);
	string16(&p, name, 7);
	parcel_write_i32(&p, -1);
	string16(&p, name, 4);
	parcel_reader_init(&r, p.data, p.size, NULL, 0);
	CHECK(parcel_read_i64(&r, &l) == 0 && l == -5000000000LL);
	CHECK(parcel_read_float(&r, &f) == 0 && f == 0.25f);
	CHECK(parcel_read_string16_utf8(&r, s, sizeof s) == 0);
	CHECK(!strcmp(s, "l\xe5\x85\x89\xf0\x9f\x98\x80\xef\xbf\xbd\xef\xbf\xbdx"));
	/* Null. */
	CHECK(parcel_read_string16_utf8(&r, s, sizeof s) == 0 && !strcmp(s, ""));
	/* Cut at a character, and the rest of it skipped. */
	CHECK(parcel_read_string16_utf8(&r, s, 6) == 0 && !strcmp(s, "l\xe5\x85\x89"));
	CHECK(r.pos == p.size);
	parcel_free(&p);

	/* Longer than the parcel. */
	parcel_init(&p);
	parcel_write_i32(&p, 10);
	parcel_write_i32(&p, 0x00610061);
	parcel_reader_init(&r, p.data, p.size, NULL, 0);
	CHECK(parcel_read_string16_utf8(&r, s, sizeof s) < 0);
	parcel_reader_init(&r, p.data, 6, NULL, 0);
	CHECK(parcel_read_i64(&r, &l) < 0 && r.pos == 0);
	parcel_free(&p);

	/* A parcelable of a newer version: what it appended is skipped. */
	parcel_init(&p);
	size_t at = parcel_write_begin(&p);
	parcel_write_i32(&p, 1);
	parcel_write_i32(&p, 2);
	parcel_write_end(&p, at);
	parcel_write_i32(&p, 3);
	parcel_reader_init(&r, p.data, p.size, NULL, 0);
	CHECK(parcel_read_begin(&r, &end) == 0 && end == 16);
	CHECK(parcel_read_i32(&r, &v) == 0 && v == 1);
	CHECK(parcel_read_end(&r, end) == 0 && parcel_read_i32(&r, &v) == 0 && v == 3);
	/* Read past its size: an older version's. */
	parcel_reader_init(&r, p.data, p.size, NULL, 0);
	CHECK(parcel_read_begin(&r, &end) == 0);
	for (int i = 0; i < 3; i++)
		CHECK(parcel_read_i32(&r, &v) == 0);
	CHECK(parcel_read_end(&r, end) < 0);
	parcel_free(&p);
	/* Null, past the data, smaller than its own size field. */
	static const int32_t null_one[] = {0}, past[] = {1, 64}, small[] = {1, 3};
	parcel_reader_init(&r, null_one, sizeof null_one, NULL, 0);
	CHECK(parcel_read_begin(&r, &end) < 0);
	parcel_reader_init(&r, past, sizeof past, NULL, 0);
	CHECK(parcel_read_begin(&r, &end) < 0);
	parcel_reader_init(&r, small, sizeof small, NULL, 0);
	CHECK(parcel_read_begin(&r, &end) < 0);
}

static void test_sensors_codec(void)
{
	uint8_t raw[SENSORS_EVENT_SIZE];
	struct sensor_event e = {0}, d;
	int64_t ts;
	int32_t handle, type;
	float x;

	e.timestamp = 0x0102030405060708LL;
	e.handle = 0x11;
	e.type = SENSOR_TYPE_PROXIMITY;
	e.tag = SENSORS_PAYLOAD_SCALAR;
	e.value[0] = 3.5f;
	sensors_event_encode(raw, &e);
	/* Where the NDK backend's Event has them: what the HAL writes. */
	memcpy(&ts, raw, 8);
	memcpy(&handle, raw + 8, 4);
	memcpy(&type, raw + 12, 4);
	memcpy(&x, raw + 24, 4);
	CHECK(ts == e.timestamp && handle == 0x11 && type == SENSOR_TYPE_PROXIMITY && raw[16] == 4 && x == 3.5f);
	CHECK(raw[17] == 0 && raw[23] == 0 && raw[95] == 0);
	sensors_event_decode(raw, &d);
	CHECK(d.timestamp == e.timestamp && d.handle == 0x11 && d.type == e.type && d.tag == 4 && d.value[0] == 3.5f);

	struct sensor_info out[NPHONE + 1];
	struct parcel p;
	struct parcel_reader r;
	parcel_init(&p);
	sensors_write_list(&p, phone, NPHONE);
	parcel_reader_init(&r, p.data, p.size, NULL, 0);
	memset(out, 0, sizeof out);
	CHECK(sensors_read_list(&r, out, NPHONE + 1) == NPHONE && r.pos == p.size);
	CHECK(!memcmp(out, phone, sizeof phone));
	/* Fewer kept than sent: the rest read past. */
	parcel_reader_init(&r, p.data, p.size, NULL, 0);
	CHECK(sensors_read_list(&r, out, 1) == 1 && out[0].handle == 1 && r.pos == p.size);
	/* Cut short anywhere: no list. */
	int taken = 0;
	for (size_t n = 0; n < p.size; n += 4) {
		parcel_reader_init(&r, p.data, n, NULL, 0);
		taken += sensors_read_list(&r, out, NPHONE) >= 0;
	}
	CHECK(taken == 0);
	parcel_free(&p);
	static const int32_t huge[] = {1 << 30, 1, 8}, negative[] = {-1};
	parcel_reader_init(&r, huge, sizeof huge, NULL, 0);
	CHECK(sensors_read_list(&r, out, NPHONE) < 0);
	parcel_reader_init(&r, negative, sizeof negative, NULL, 0);
	CHECK(sensors_read_list(&r, out, NPHONE) < 0);
}

/* wt-halaidlmeta (2026-12-17): sensors.h had getInterfaceVersion and
   getInterfaceHash one too low (0x00fffffe, 0x00fffffd), so the fake HAL
   answered the version on the hash's code and the bridge's callback did
   the same to a vendor's HAL. Both answer through aidl_meta_reply now, as
   every HAL and callback of the HAL host's: here by AIDL's codes
   (system/tools/aidl, transaction_ids.h). */
static void test_aidl_meta(void)
{
	struct parcel p;
	struct parcel_reader r;
	int32_t status, version;
	char hash[PARCEL_STRING_MAX + 1];

	CHECK(AIDL_GET_INTERFACE_VERSION == 0x00ffffffu && AIDL_GET_INTERFACE_HASH == 0x00fffffeu);

	parcel_init(&p);
	CHECK(aidl_meta_reply(&p, 0x00ffffff, SENSORS_VERSION, SENSORS_HASH_V1) == 0);
	parcel_reader_init(&r, p.data, p.size, NULL, 0);
	CHECK(parcel_read_i32(&r, &status) == 0 && status == 0);
	CHECK(parcel_read_i32(&r, &version) == 0 && version == SENSORS_VERSION && r.pos == p.size);
	parcel_free(&p);

	parcel_init(&p);
	CHECK(aidl_meta_reply(&p, 0x00fffffe, SENSORS_VERSION, SENSORS_HASH_V1) == 0);
	parcel_reader_init(&r, p.data, p.size, NULL, 0);
	CHECK(parcel_read_i32(&r, &status) == 0 && status == 0);
	CHECK(parcel_read_string16(&r, hash) == 0 && !strcmp(hash, SENSORS_HASH_V1) && r.pos == p.size);
	parcel_free(&p);

	/* The old hash code, and the calls of ISensors and its callback. */
	static const uint32_t others[] = {0x00fffffd, SENSORS_ACTIVATE, SENSORS_BATCH, SENSORS_GET_SENSORS_LIST,
					  SENSORS_INITIALIZE, SENSORS_CB_DYNAMIC_DISCONNECTED, 0};
	for (size_t k = 0; k < sizeof others / sizeof others[0]; k++) {
		parcel_init(&p);
		if (aidl_meta_reply(&p, others[k], SENSORS_VERSION, SENSORS_HASH_V1) != -1 || p.size) {
			fprintf(stderr, "sensors_test: code 0x%08x answered as a meta transaction\n", others[k]);
			failures++;
		}
		parcel_free(&p);
	}
}

/* The HAL's calls as the hub makes them. */
struct fake {
	char log[512];
	size_t len;
	int refuse; /* 'b': batch fails, 'a': activate */
};

static void say(struct fake *f, const char *fmt, ...) __attribute__((format(printf, 2, 3)));
static void say(struct fake *f, const char *fmt, ...)
{
	va_list ap;
	va_start(ap, fmt);
	int n = vsnprintf(f->log + f->len, sizeof f->log - f->len, fmt, ap);
	va_end(ap);
	if (n > 0 && (size_t)n < sizeof f->log - f->len)
		f->len += (size_t)n;
}

static int fake_batch(void *hal, int32_t handle, int64_t period_ns)
{
	struct fake *f = hal;
	say(f, "batch %d %lld;", (int)handle, (long long)period_ns);
	return f->refuse == 'b' ? -EREMOTEIO : 0;
}

static int fake_activate(void *hal, int32_t handle, int on)
{
	struct fake *f = hal;
	say(f, "activate %d %d;", (int)handle, on);
	return f->refuse == 'a' ? -EREMOTEIO : 0;
}

static const char *fake_error(int ret)
{
	return ret == -EREMOTEIO ? "BAD_VALUE" : "?";
}

static const struct hub_ops fake_ops = {fake_batch, fake_activate, fake_error};

/* The calls since the last time. */
static const char *calls(struct fake *f)
{
	static char out[sizeof f->log];
	memcpy(out, f->log, f->len);
	out[f->len] = 0;
	f->len = 0;
	return out;
}

/* A client on a socketpair: the hub's end in *c, the test's returned. */
static int client(struct hub *h, struct hub_client **c)
{
	int sv[2];
	*c = NULL;
	if (socketpair(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0, sv) < 0)
		return -1;
	if (hub_add(h, sv[0]) < 0) {
		close(sv[1]);
		return -1;
	}
	for (int i = 0; i < HUB_MAX_CLIENTS; i++)
		if (h->clients[i] && h->clients[i]->fd == sv[0])
			*c = h->clients[i];
	return sv[1];
}

static int clients(const struct hub *h)
{
	int n = 0;
	for (int i = 0; i < HUB_MAX_CLIENTS; i++)
		n += h->clients[i] != NULL;
	return n;
}

/* What came on fd since the last time. */
static const char *heard(int fd)
{
	static char buf[8192];
	size_t len = 0;
	ssize_t k;
	while (len < sizeof buf - 1 && (k = recv(fd, buf + len, sizeof buf - 1 - len, MSG_DONTWAIT)) > 0)
		len += (size_t)k;
	buf[len] = 0;
	return buf;
}

/* What the hub answers c's lines, sent on fd. */
static const char *ask(struct hub *h, struct hub_client *c, int fd, const char *lines)
{
	size_t n = strlen(lines);
	CHECK(send(fd, lines, n, 0) == (ssize_t)n);
	CHECK(hub_serve(h, c) == 0);
	return heard(fd);
}

#define OK(id) "{\"id\":" #id ",\"ok\":true,\"result\":{}}\n"
#define START(id, name, rate) \
	"{\"id\":" #id ",\"method\":\"start\",\"params\":{\"name\":\"" name "\"" rate "}}\n"
#define STOP(id, name) "{\"id\":" #id ",\"method\":\"stop\",\"params\":{\"name\":\"" name "\"}}\n"
#define SUBSCRIBE(id) "{\"id\":" #id ",\"method\":\"subscribe\"}\n"
#define SUBSCRIBED(id) "{\"id\":" #id ",\"ok\":true,\"result\":{\"ok\":true}}\n"
#define SAMPLE(name, value, t) "{\"event\":\"sample\",\"name\":\"" name "\",\"values\":[" value "],\"time_ns\":" t "}\n"

static struct sensor_event reading(int32_t handle, float value, int64_t t)
{
	struct sensor_event e = {.timestamp = t, .handle = handle, .tag = SENSORS_PAYLOAD_SCALAR};
	e.value[0] = value;
	return e;
}

/* As HubLight and HubProximity (hal/sensor) ask. */
static void test_hub(void)
{
	static struct hub h;
	struct fake f = {{0}, 0, 0};
	struct hub_client *a, *b;

	hub_init(&h, &fake_ops, &f);
	hub_up(&h, phone, NPHONE);
	int fa = client(&h, &a), fb = client(&h, &b);
	CHECK(fa >= 0 && fb >= 0 && a && b);

	CHECK(!strcmp(ask(&h, a, fa, SUBSCRIBE(1)), SUBSCRIBED(1)));
	/* Those not waking the phone first; the second "stk3x1x Light" by
	   its handle; no accelerometer. */
	CHECK(!strcmp(ask(&h, a, fa, "{\"id\":2,\"method\":\"list\"}\n"),
		      "{\"id\":2,\"ok\":true,\"result\":{\"sensors\":["
		      "{\"name\":\"stk3x1x Light\",\"type\":\"light\",\"unit\":\"lux\",\"min\":0,\"max\":10000,"
		      "\"resolution\":0.5},"
		      "{\"name\":\"stk3x1x Proximity\",\"type\":\"proximity\",\"unit\":\"cm\",\"min\":0,\"max\":5,"
		      "\"resolution\":5},"
		      "{\"name\":\"stk3x1x Proximity Wakeup\",\"type\":\"proximity\",\"unit\":\"cm\",\"min\":0,"
		      "\"max\":5,\"resolution\":5},"
		      "{\"name\":\"stk3x1x Light #5\",\"type\":\"light\",\"unit\":\"lux\",\"min\":0,\"max\":10000,"
		      "\"resolution\":0.5,\"rate_max_hz\":10}]}}\n"));
	CHECK(!strcmp(calls(&f), ""));

	CHECK(!strcmp(ask(&h, a, fa, START(3, "stk3x1x Light", ",\"rate_hz\":2")), OK(3)));
	CHECK(!strcmp(calls(&f), "batch 1 500000000;activate 1 1;"));
	/* Faster for a second client, back to the first's when it stops. */
	CHECK(!strcmp(ask(&h, b, fb, START(3, "stk3x1x Light", ",\"rate_hz\":5")), OK(3)));
	CHECK(!strcmp(calls(&f), "batch 1 200000000;"));
	CHECK(!strcmp(ask(&h, b, fb, STOP(4, "stk3x1x Light")), OK(4)));
	CHECK(!strcmp(calls(&f), "batch 1 500000000;"));
	CHECK(!strcmp(ask(&h, b, fb, STOP(4, "stk3x1x Light")), OK(4)));
	CHECK(!strcmp(calls(&f), ""));
	/* No rate: Android's normal one; then up to the sensor's fastest,
	   down to its slowest. */
	CHECK(!strcmp(ask(&h, b, fb, START(3, "stk3x1x Light #5", "")), OK(3)));
	CHECK(!strcmp(calls(&f), "batch 5 200000000;activate 5 1;"));
	CHECK(!strcmp(ask(&h, b, fb, START(3, "stk3x1x Light #5", ",\"rate_hz\":50")), OK(3)));
	CHECK(!strcmp(calls(&f), "batch 5 100000000;"));
	CHECK(!strcmp(ask(&h, b, fb, START(3, "stk3x1x Light #5", ",\"rate_hz\":0.1")), OK(3)));
	CHECK(!strcmp(calls(&f), "batch 5 1000000000;"));

	static const struct {
		const char *ask, *answer;
	} refused[] = {
		{START(5, "bmi160 Accelerometer", ""), "{\"id\":5,\"err\":\"start: no sensor bmi160 Accelerometer\"}\n"},
		{"{\"id\":5,\"method\":\"start\",\"params\":{\"rate_hz\":2}}\n",
		 "{\"id\":5,\"err\":\"start: params {\\\"name\\\": a listed sensor's}\"}\n"},
		{"{\"id\":5,\"method\":\"stop\"}\n", "{\"id\":5,\"err\":\"stop: params {\\\"name\\\": a listed sensor's}\"}\n"},
		{START(5, "stk3x1x Light", ",\"rate_hz\":-1"),
		 "{\"id\":5,\"err\":\"start: rate_hz is readings a second, at least 0\"}\n"},
		{START(5, "stk3x1x Light", ",\"rate_hz\":\"2\""),
		 "{\"id\":5,\"err\":\"start: rate_hz is readings a second, at least 0\"}\n"},
		{START(5, "stk3x1x Light", ",\"rate_hz\":1e999"),
		 "{\"id\":5,\"err\":\"start: rate_hz is readings a second, at least 0\"}\n"},
		{"{\"id\":5,\"method\":\"flush\"}\n", "{\"id\":5,\"err\":\"unknown method flush\"}\n"},
		{"{\"id\":5}\n", "{\"id\":5,\"err\":\"no method\"}\n"},
		{"not json\n", "{\"id\":0,\"err\":\"no method\"}\n"},
	};
	for (size_t k = 0; k < sizeof refused / sizeof refused[0]; k++) {
		const char *got = ask(&h, b, fb, refused[k].ask);
		if (strcmp(got, refused[k].answer)) {
			fprintf(stderr, "sensors_test: %s answered %s", refused[k].ask, got);
			failures++;
		}
	}
	CHECK(!strcmp(calls(&f), ""));

	/* The HAL refusing: its error, and the sensor as it was. */
	f.refuse = 'a';
	CHECK(!strcmp(ask(&h, b, fb, START(3, "stk3x1x Proximity", "")),
		      "{\"id\":3,\"err\":\"start stk3x1x Proximity: the sensors HAL: BAD_VALUE\"}\n"));
	CHECK(!strcmp(calls(&f), "batch 3 200000000;activate 3 1;"));
	f.refuse = 0;
	CHECK(!strcmp(ask(&h, b, fb, START(3, "stk3x1x Proximity", "")), OK(3)));
	CHECK(!strcmp(calls(&f), "batch 3 200000000;activate 3 1;"));
	f.refuse = 'b';
	CHECK(!strcmp(ask(&h, a, fa, START(3, "stk3x1x Proximity", ",\"rate_hz\":10")),
		      "{\"id\":3,\"err\":\"start stk3x1x Proximity: the sensors HAL: BAD_VALUE\"}\n"));
	CHECK(!strcmp(calls(&f), "batch 3 100000000;"));
	f.refuse = 0;

	/* Readings of running sensors to the subscribers; those of sensors
	   that wake the phone counted, running or not. */
	struct sensor_event ev[7] = {
		reading(1, 120.5f, 1000), reading(2, 0, 1001), reading(4, 1, 1002), reading(1, 7, 1003),
		reading(1, NAN, 1004),    reading(3, 5, 1005), reading(5, 3, 1006),
	};
	ev[2].tag = 0;
	ev[3].tag = 0;
	CHECK(hub_events(&h, ev, 7) == 2);
	CHECK(!strcmp(heard(fa), SAMPLE("stk3x1x Light", "120.5", "1000") SAMPLE("stk3x1x Proximity", "5", "1005")
					 SAMPLE("stk3x1x Light #5", "3", "1006")));
	CHECK(!strcmp(heard(fb), ""));

	/* b goes: what only it ran stops. */
	close(fb);
	CHECK(hub_serve(&h, b) == -1 && clients(&h) == 1);
	CHECK(!strcmp(calls(&f), "activate 3 0;activate 5 0;"));

	/* Lines as they come: cut, or two at once. */
	CHECK(send(fa, "{\"id\":7,\"meth", 13, 0) == 13);
	CHECK(hub_serve(&h, a) == 0 && !strcmp(heard(fa), ""));
	CHECK(!strcmp(ask(&h, a, fa, "od\":\"subscribe\"}\n" SUBSCRIBE(8)), SUBSCRIBED(7) SUBSCRIBED(8)));
	/* A line longer than the hub takes: dropped, its light stopped. */
	char big[HUB_MAX_LINE + 8];
	memset(big, 'x', sizeof big);
	CHECK(send(fa, big, sizeof big, 0) == (ssize_t)sizeof big);
	CHECK(hub_serve(&h, a) == -1 && clients(&h) == 0);
	CHECK(!strcmp(calls(&f), "activate 1 0;"));
	close(fa);

	/* HUB_MAX_CLIENTS, then no more; the HAL going drops them all. */
	int fds[HUB_MAX_CLIENTS];
	struct hub_client *c;
	for (int i = 0; i < HUB_MAX_CLIENTS; i++)
		fds[i] = client(&h, &c);
	CHECK(fds[HUB_MAX_CLIENTS - 1] >= 0 && client(&h, &c) < 0);
	hub_down(&h);
	char ch;
	CHECK(read(fds[0], &ch, 1) == 0 && read(fds[HUB_MAX_CLIENTS - 1], &ch, 1) == 0);
	for (int i = 0; i < HUB_MAX_CLIENTS; i++)
		close(fds[i]);
	CHECK(!h.up && h.nsensors == 0 && clients(&h) == 0 && !strcmp(calls(&f), ""));

	/* A subscriber that stops reading is dropped, not waited for. */
	hub_up(&h, phone, NPHONE);
	fa = client(&h, &a);
	CHECK(!strcmp(ask(&h, a, fa, SUBSCRIBE(1) START(3, "stk3x1x Light", "")), SUBSCRIBED(1) OK(3)));
	calls(&f);
	struct sensor_event one = reading(1, 1, 1);
	int k;
	for (k = 0; k < 100000 && clients(&h); k++)
		hub_events(&h, &one, 1);
	CHECK(k < 100000 && !strcmp(calls(&f), "activate 1 0;"));
	close(fa);
	hub_down(&h);
}

struct pump {
	struct fmq *q;
	int fd;
	atomic_int stop;
};

static void *pump_thread(void *arg)
{
	struct pump *p = arg;
	sensorq_pump(p->q, p->fd, &p->stop);
	return NULL;
}

/* From the HAL's event queue to a client's socket and back to the
   wake-lock queue, the HAL's end attached as the HAL attaches. */
static void test_sensorq(void)
{
	static struct hub h;
	struct fake f = {{0}, 0, 0};
	struct fmq evq, wlq, hal_evq, hal_wlq;
	struct hub_client *a;
	struct sensorq_in in = {{0}, 0};
	uint8_t raw[SENSORQ_BATCH * SENSORS_EVENT_SIZE];
	uint32_t got;
	int32_t handled = 0;
	int p[2];
	pthread_t t;

	hub_init(&h, &fake_ops, &f);
	hub_up(&h, phone, NPHONE);
	int fa = client(&h, &a);
	CHECK(!strcmp(ask(&h, a, fa,
			  SUBSCRIBE(1) START(3, "stk3x1x Light", "") START(3, "stk3x1x Proximity Wakeup", "")),
		      SUBSCRIBED(1) OK(3) OK(3)));

	CHECK(fmq_create(&evq, SENSORS_EVENT_SIZE, SENSORS_QUEUE_LEN) == 0);
	CHECK(fmq_create(&wlq, 4, SENSORS_QUEUE_LEN) == 0);
	CHECK(fmq_attach(&hal_evq, dup(evq.fd), evq.grantor, FMQ_GRANTORS, SENSORS_EVENT_SIZE, 1) == 0);
	CHECK(fmq_attach(&hal_wlq, dup(wlq.fd), wlq.grantor, FMQ_GRANTORS, 4, 1) == 0);
	CHECK(pipe2(p, O_CLOEXEC) == 0);
	struct pump pu = {&evq, p[1], 0};
	CHECK(pthread_create(&t, NULL, pump_thread, &pu) == 0);

	/* As a HAL 2.0 writes: the events, then EVENTS_READ_AND_PROCESS,
	   then it waits for EVENTS_READ before writing more. */
	struct sensor_event ev[3] = {reading(1, 300, 10), reading(2, 0, 11), reading(2, 5, 12)};
	for (int i = 0; i < 3; i++)
		sensors_event_encode(raw + i * SENSORS_EVENT_SIZE, &ev[i]);
	CHECK(fmq_write(&hal_evq, raw, 3) == 0 && fmq_wake(&hal_evq, SENSORS_EVENTS_READ_AND_PROCESS) == 0);
	CHECK(fmq_wait(&hal_evq, SENSORS_EVENTS_READ, 5000, &got) == 0);
	struct pollfd pfd = {p[0], POLLIN, 0};
	CHECK(poll(&pfd, 1, 5000) == 1 && sensorq_take(&in, p[0], &h, &wlq) == 0);
	CHECK(!strcmp(heard(fa), SAMPLE("stk3x1x Light", "300", "10") SAMPLE("stk3x1x Proximity Wakeup", "0", "11")
					 SAMPLE("stk3x1x Proximity Wakeup", "5", "12")));
	/* Two handled that woke the phone: the HAL may let its wake lock go. */
	CHECK(fmq_wait(&hal_wlq, SENSORS_WAKE_LOCK_DATA_WRITTEN, 5000, &got) == 0);
	CHECK(fmq_read(&hal_wlq, &handled, 1) == 0 && handled == 2);

	/* A HAL scribbling over the counters loses what was in the queue,
	   and the queue goes on. */
	atomic_store(hal_evq.write_ptr, atomic_load(hal_evq.read_ptr) + 1000 * SENSORS_EVENT_SIZE);
	CHECK(fmq_wake(&hal_evq, SENSORS_EVENTS_READ_AND_PROCESS) == 0);
	for (int i = 0; i < 500 && fmq_broken(&hal_evq); i++)
		usleep(10000);
	ev[0] = reading(1, 40, 20);
	sensors_event_encode(raw, &ev[0]);
	CHECK(fmq_write(&hal_evq, raw, 1) == 0 && fmq_wake(&hal_evq, SENSORS_EVENTS_READ_AND_PROCESS) == 0);
	CHECK(poll(&pfd, 1, 5000) == 1 && sensorq_take(&in, p[0], &h, &wlq) == 0);
	CHECK(!strcmp(heard(fa), SAMPLE("stk3x1x Light", "40", "20")));
	CHECK(fmq_available_to_read(&hal_wlq) == 0);

	/* Stopping, as the bridge does when the HAL goes. */
	atomic_store(&pu.stop, 1);
	CHECK(fmq_wake(&evq, SENSORQ_STOP) == 0);
	pthread_join(t, NULL);
	close(p[0]);
	close(p[1]);

	/* A pump blocked on a full pipe stops once its reading end is closed. */
	CHECK(pipe2(p, O_CLOEXEC) == 0);
	CHECK(fcntl(p[1], F_SETPIPE_SZ, 4096) >= 0);
	pu.fd = p[1];
	atomic_store(&pu.stop, 0);
	CHECK(pthread_create(&t, NULL, pump_thread, &pu) == 0);
	for (int i = 0; i < SENSORQ_BATCH; i++)
		sensors_event_encode(raw + i * SENSORS_EVENT_SIZE, &ev[0]);
	CHECK(fmq_write(&hal_evq, raw, SENSORQ_BATCH) == 0 && fmq_write(&hal_evq, raw, SENSORQ_BATCH) == 0);
	CHECK(fmq_wake(&hal_evq, SENSORS_EVENTS_READ_AND_PROCESS) == 0);
	for (int i = 0; i < 500 && fmq_available_to_read(&hal_evq); i++)
		usleep(10000);
	usleep(20000);
	close(p[0]);
	atomic_store(&pu.stop, 1);
	CHECK(fmq_wake(&evq, SENSORQ_STOP) == 0);
	pthread_join(t, NULL);
	close(p[1]);

	/* A record cut across reads. */
	struct sensorq_in cut = {{0}, 0};
	CHECK(pipe2(p, O_CLOEXEC | O_NONBLOCK) == 0);
	ev[0] = reading(1, 2.5f, 30);
	sensors_event_encode(raw, &ev[0]);
	CHECK(write(p[1], raw, 50) == 50 && sensorq_take(&cut, p[0], &h, &wlq) == 0 && !strcmp(heard(fa), ""));
	CHECK(sensorq_take(&cut, p[0], &h, &wlq) == 0);
	CHECK(write(p[1], raw + 50, SENSORS_EVENT_SIZE - 50) == SENSORS_EVENT_SIZE - 50);
	CHECK(sensorq_take(&cut, p[0], &h, &wlq) == 0 && !strcmp(heard(fa), SAMPLE("stk3x1x Light", "2.5", "30")));
	close(p[1]);
	CHECK(sensorq_take(&cut, p[0], &h, &wlq) < 0);
	close(p[0]);

	fmq_close(&hal_evq);
	fmq_close(&hal_wlq);
	fmq_close(&evq);
	fmq_close(&wlq);
	close(fa);
	hub_down(&h);
}

/* wt-sensorhalqemu (2026-12-17): under umask 007 the bridge's socket was
   0770 on QEMU, not the 0660 its unit and docs/17 §5.8 give it. */
static void test_hub_listen(void)
{
	char dir[] = "/tmp/sensors_test.XXXXXX";
	CHECK(mkdtemp(dir) != NULL);
	char path[sizeof dir + 16];
	snprintf(path, sizeof path, "%s/sensors.sock", dir);
	/* The process's umask (systemd's 0022, a shell's 0002) is not the
	   socket's, and a socket left by a bridge before is replaced. */
	for (int i = 0; i < 2; i++) {
		mode_t mask = i ? 0002 : 0022, old = umask(mask);
		int fd = hub_listen(path);
		CHECK(umask(old) == mask);
		CHECK(fd >= 0);
		struct stat st;
		CHECK(stat(path, &st) == 0 && S_ISSOCK(st.st_mode) && (st.st_mode & 07777) == 0660 && st.st_gid == getgid());
		int c = socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0);
		struct sockaddr_un sa = {.sun_family = AF_UNIX};
		strcpy(sa.sun_path, path);
		CHECK(c >= 0 && connect(c, (struct sockaddr *)&sa, sizeof sa) == 0);
		close(c);
		close(fd);
	}
	char longer[200];
	memset(longer, 'x', sizeof longer - 1);
	longer[sizeof longer - 1] = 0;
	errno = 0;
	CHECK(hub_listen(longer) < 0 && errno == ENAMETOOLONG);
	unlink(path);
	rmdir(dir);
}

void sensors_tests(void)
{
	/* The bridge's own: a write to a pipe or socket whose reader went
	   fails rather than kills. */
	signal(SIGPIPE, SIG_IGN);
	test_fmq_queue();
	test_fmq_flag();
	test_parcel_more();
	test_sensors_codec();
	test_aidl_meta();
	test_hub();
	test_hub_listen();
	test_sensorq();
}
