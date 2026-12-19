/* phone-hal-fake-sensors [device]: a sensors HAL standing in for a
   vendor's, for the tests: registers android.hardware.sensors.ISensors/default
   (sensors.h) with the servicemanager of the HAL host's binder and serves
   a light sensor (handle 1) and a proximity sensor that wakes the phone
   (handle 2), writing their readings into the event queue initialize
   hands it, as a HAL does. Started, the light reads 300 lux, then 310 and
   300 in turn at the rate batch set; the proximity reads 5 cm (far) once.
   It logs how many phone-waking readings the bridge said it handled
   through the wake-lock queue, or that it did not within the second a
   HAL holds its wake lock for them. */
#define _GNU_SOURCE
#include "aidlbinder.h"
#include "echo.h"
#include "fmq.h"
#include "parcel.h"
#include "sensors.h"

#include <gbinder.h>
#include <glib-unix.h>
#include <signal.h>
#include <stdio.h>
#include <time.h>
#include <unistd.h>

#define NFAKE 2
/* AIDL's EX_ILLEGAL_ARGUMENT. */
#define EX_ILLEGAL_ARGUMENT (-3)
/* How often a HAL holding its wake lock for readings looks for the
   bridge's count, and for how long (WAKE_LOCK_TIMEOUT_SECONDS). */
#define ACK_CHECK_MS 100
#define ACK_CHECKS 10

static const struct sensor_info fake[NFAKE] = {
	{1, "Kario Fake Light", SENSOR_TYPE_LIGHT, 43000, 1, 200000, 1000000, SENSOR_FLAG_ON_CHANGE_MODE},
	{2, "Kario Fake Proximity", SENSOR_TYPE_PROXIMITY, 5, 5, 0, 0,
	 SENSOR_FLAG_WAKE_UP | SENSOR_FLAG_ON_CHANGE_MODE},
};

struct hal;

struct sensor {
	struct hal *hal;
	int i;
	int active;
	int64_t period_ns;
	guint timer;
	unsigned n;
};

struct hal {
	struct fmq evq, wlq;
	int queues;
	struct sensor s[NFAKE];
	unsigned unhandled; /* phone-waking readings sent, not yet counted back */
	guint ack_timer;
	int ack_checks;
};

static void take_counts(struct hal *h)
{
	int32_t n;
	while (h->queues && fmq_read(&h->wlq, &n, 1) == 0) {
		fprintf(stderr, "phone-hal-fake-sensors: the bridge handled %d phone-waking readings\n", (int)n);
		h->unhandled = n > 0 && (unsigned)n < h->unhandled ? h->unhandled - (unsigned)n : 0;
	}
}

static gboolean check_counts(gpointer p)
{
	struct hal *h = p;
	take_counts(h);
	if (h->unhandled && ++h->ack_checks < ACK_CHECKS)
		return G_SOURCE_CONTINUE;
	if (h->unhandled)
		fprintf(stderr, "phone-hal-fake-sensors: %u phone-waking readings not handled within a second\n",
			h->unhandled);
	h->unhandled = 0;
	h->ack_timer = 0;
	return G_SOURCE_REMOVE;
}

static void emit(struct sensor *s, float value)
{
	struct hal *h = s->hal;
	struct sensor_event e = {0};
	struct timespec t;
	uint8_t raw[SENSORS_EVENT_SIZE];
	if (!h->queues)
		return;
	clock_gettime(CLOCK_BOOTTIME, &t);
	e.timestamp = (int64_t)t.tv_sec * 1000000000 + t.tv_nsec;
	e.handle = fake[s->i].handle;
	e.type = fake[s->i].type;
	e.tag = SENSORS_PAYLOAD_SCALAR;
	e.value[0] = value;
	sensors_event_encode(raw, &e);
	if (fmq_write(&h->evq, raw, 1) < 0) {
		fprintf(stderr, "phone-hal-fake-sensors: the event queue is full: a reading dropped\n");
		return;
	}
	fmq_wake(&h->evq, SENSORS_EVENTS_READ_AND_PROCESS);
	if (fake[s->i].flags & SENSOR_FLAG_WAKE_UP) {
		h->unhandled++;
		h->ack_checks = 0;
		if (!h->ack_timer)
			h->ack_timer = g_timeout_add(ACK_CHECK_MS, check_counts, h);
	}
}

static gboolean tick(gpointer p)
{
	struct sensor *s = p;
	s->n++;
	emit(s, s->n % 2 ? 310 : 300);
	return G_SOURCE_CONTINUE;
}

static void run(struct sensor *s)
{
	if (s->timer)
		g_source_remove(s->timer);
	s->timer = 0;
	if (!s->active)
		return;
	if (fake[s->i].type == SENSOR_TYPE_LIGHT) {
		guint ms = (guint)(s->period_ns / 1000000);
		s->timer = g_timeout_add(ms ? ms : 1, tick, s);
		emit(s, 300);
	} else {
		emit(s, 5);
	}
}

static int find(int32_t handle)
{
	for (int i = 0; i < NFAKE; i++)
		if (fake[i].handle == handle)
			return i;
	return -1;
}

/* An AIDL MQDescriptor of one fd, as the sensor service's (and the
   bridge's) are, attached to as a HAL does: the counters zeroed. */
static int read_queue(GBinderReader *r, struct fmq *q, size_t quantum)
{
	GBinderReader d, g, nh;
	gboolean non_null;
	struct fmq_grantor gr[FMQ_GRANTORS];
	gint32 n, nfds, present, comm, nints, got_quantum, flags;
	int fd = -1;
	if (!gbinder_reader_start_parcelable(r, &d, &non_null) || !non_null || !gbinder_reader_read_int32(&d, &n) ||
	    n != FMQ_GRANTORS)
		return -1;
	for (int i = 0; i < FMQ_GRANTORS; i++) {
		gint64 extent;
		if (!gbinder_reader_start_parcelable(&d, &g, &non_null) || !non_null ||
		    !gbinder_reader_read_int32(&g, &gr[i].fd_index) || !gbinder_reader_read_int32(&g, &gr[i].offset) ||
		    !gbinder_reader_read_int64(&g, &extent))
			return -1;
		gr[i].extent = extent;
		gbinder_reader_finish_parcelable(&g);
	}
	if (!gbinder_reader_start_parcelable(&d, &nh, &non_null) || !non_null ||
	    !gbinder_reader_read_int32(&nh, &nfds) || nfds != 1 || !gbinder_reader_read_int32(&nh, &present) ||
	    present != 1 || !gbinder_reader_read_int32(&nh, &comm) || comm != 0)
		return -1;
	fd = gbinder_reader_read_dup_fd(&nh);
	if (fd < 0 || !gbinder_reader_read_int32(&nh, &nints) || nints != 0) {
		if (fd >= 0)
			close(fd);
		return -1;
	}
	gbinder_reader_finish_parcelable(&nh);
	if (!gbinder_reader_read_int32(&d, &got_quantum) || !gbinder_reader_read_int32(&d, &flags) ||
	    got_quantum != (gint32)quantum || flags != FMQ_SYNCHRONIZED_READ_WRITE) {
		close(fd);
		return -1;
	}
	gbinder_reader_finish_parcelable(&d);
	return fmq_attach(q, fd, gr, FMQ_GRANTORS, quantum, 1) ? -1 : 0;
}

/* initialize resets the HAL: every sensor stopped, the old queues let go. */
static int initialize(struct hal *h, GBinderReader *r)
{
	for (int i = 0; i < NFAKE; i++) {
		h->s[i].active = 0;
		run(&h->s[i]);
	}
	if (h->ack_timer)
		g_source_remove(h->ack_timer);
	h->ack_timer = 0;
	h->unhandled = 0;
	if (h->queues) {
		fmq_close(&h->evq);
		fmq_close(&h->wlq);
		h->queues = 0;
	}
	if (read_queue(r, &h->evq, SENSORS_EVENT_SIZE) < 0)
		return -1;
	if (read_queue(r, &h->wlq, sizeof(int32_t)) < 0) {
		fmq_close(&h->evq);
		return -1;
	}
	h->queues = 1;
	fprintf(stderr, "phone-hal-fake-sensors: initialized\n");
	return 0;
}

static void refuse(GBinderLocalReply *reply, const char *why)
{
	gbinder_local_reply_append_int32(reply, EX_ILLEGAL_ARGUMENT);
	gbinder_local_reply_append_string16(reply, why);
	gbinder_local_reply_append_int32(reply, 0);
}

static GBinderLocalReply *serve(GBinderLocalObject *obj, GBinderRemoteRequest *req, guint code, guint flags,
				int *status, void *data)
{
	struct hal *h = data;
	GBinderReader r;
	gint32 handle, on;
	gint64 period, latency;
	(void)flags;
	if (g_strcmp0(gbinder_remote_request_interface(req), SENSORS_IFACE)) {
		*status = GBINDER_STATUS_FAILED;
		return NULL;
	}
	take_counts(h);
	GBinderLocalReply *reply = gbinder_local_object_new_reply(obj);
	gbinder_remote_request_init_reader(req, &r);
	switch (code) {
	case SENSORS_GET_SENSORS_LIST: {
		struct parcel p;
		GBinderWriter w;
		parcel_init(&p);
		sensors_write_list(&p, fake, NFAKE);
		gbinder_local_reply_append_int32(reply, 0);
		gbinder_local_reply_init_writer(reply, &w);
		gbinder_writer_append_bytes(&w, p.data, p.size);
		parcel_free(&p);
		break;
	}
	case SENSORS_INITIALIZE:
		if (initialize(h, &r) < 0)
			refuse(reply, "initialize: not the queues a sensors HAL takes");
		else
			gbinder_local_reply_append_int32(reply, 0);
		break;
	case SENSORS_BATCH: {
		int i;
		if (!gbinder_reader_read_int32(&r, &handle) || !gbinder_reader_read_int64(&r, &period) ||
		    !gbinder_reader_read_int64(&r, &latency) || (i = find(handle)) < 0 || period < 0) {
			refuse(reply, "batch: no such sensor");
			break;
		}
		int64_t min = (int64_t)fake[i].min_delay_us * 1000, max = (int64_t)fake[i].max_delay_us * 1000;
		h->s[i].period_ns = period < min ? min : (max && period > max) ? max : period;
		if (h->s[i].active)
			run(&h->s[i]);
		gbinder_local_reply_append_int32(reply, 0);
		break;
	}
	case SENSORS_ACTIVATE: {
		int i;
		if (!gbinder_reader_read_int32(&r, &handle) || !gbinder_reader_read_int32(&r, &on) ||
		    (i = find(handle)) < 0) {
			refuse(reply, "activate: no such sensor");
			break;
		}
		fprintf(stderr, "phone-hal-fake-sensors: %s %s\n", fake[i].name, on ? "on" : "off");
		if (h->s[i].active != !!on) {
			h->s[i].active = !!on;
			run(&h->s[i]);
		}
		gbinder_local_reply_append_int32(reply, 0);
		break;
	}
	default:
		gbinder_local_reply_unref(reply);
		reply = aidl_meta_answer(obj, code, SENSORS_VERSION, SENSORS_HASH_V1);
		*status = reply ? GBINDER_STATUS_OK : GBINDER_STATUS_FAILED;
		return reply;
	}
	*status = GBINDER_STATUS_OK;
	return reply;
}

static void presence(GBinderServiceManager *sm, void *loop)
{
	if (!gbinder_servicemanager_is_present(sm)) {
		fprintf(stderr, "phone-hal-fake-sensors: the servicemanager went\n");
		g_main_loop_quit(loop);
	}
}

static gboolean quit(gpointer loop)
{
	g_main_loop_quit(loop);
	return G_SOURCE_REMOVE;
}

int main(int argc, char **argv)
{
	static struct hal h;
	const char *device = argc > 1 ? argv[1] : HAL_DEVICE;
	for (int i = 0; i < NFAKE; i++) {
		h.s[i].hal = &h;
		h.s[i].i = i;
		h.s[i].period_ns = 200000000;
	}
	GMainLoop *loop = g_main_loop_new(NULL, FALSE);
	GBinderServiceManager *sm = gbinder_servicemanager_new2(device, "aidl3", "aidl3");
	if (!sm) {
		fprintf(stderr, "phone-hal-fake-sensors: %s: not a binder device\n", device);
		return 1;
	}
	if (!gbinder_servicemanager_wait(sm, 5000)) {
		fprintf(stderr, "phone-hal-fake-sensors: %s: no servicemanager\n", device);
		return 1;
	}
	GBinderLocalObject *obj = gbinder_servicemanager_new_local_object(sm, SENSORS_IFACE, serve, &h);
	gbinder_local_object_set_stability(obj, GBINDER_STABILITY_VINTF);
	int status = gbinder_servicemanager_add_service_sync(sm, SENSORS_NAME, obj);
	if (status != GBINDER_STATUS_OK) {
		fprintf(stderr, "phone-hal-fake-sensors: %s: adding %s: status %d\n", device, SENSORS_NAME, status);
		return 1;
	}
	fprintf(stderr, "phone-hal-fake-sensors: %s on %s (process %d)\n", SENSORS_NAME, device, (int)getpid());
	gulong id = gbinder_servicemanager_add_presence_handler(sm, presence, loop);
	g_unix_signal_add(SIGTERM, quit, loop);
	g_unix_signal_add(SIGINT, quit, loop);
	g_main_loop_run(loop);
	gbinder_servicemanager_remove_handler(sm, id);
	gbinder_local_object_drop(obj);
	gbinder_servicemanager_unref(sm);
	g_main_loop_unref(loop);
	return 0;
}
