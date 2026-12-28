/* phone-hal-sensors [--device D] [--socket S]: the vendor's sensors HAL
   (AIDL android.hardware.sensors, sensors.h) on the HAL host's binder to
   Kario's sensor protocol (sensorhub.h; docs/24-sku-framework.md section
   8.6.1), which hal/sensor speaks.

   The HAL sends its readings through a fast message queue, and hears how
   many of the phone-waking ones were handled through a second: the bridge
   makes both (fmq.h) and hands their descriptors over in initialize, all
   libgbinder carries of them. Clients are taken only while the HAL is up:
   before, their connections wait in the socket's backlog, so hal/sensor
   neither retries nor sees a list without sensors. */
#define _GNU_SOURCE
#include "aidlbinder.h"
#include "echo.h"
#include "fmq.h"
#include "kario_hal.h"
#include "sensorhub.h"
#include "sensorq.h"
#include "sensors.h"

#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <pthread.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <unistd.h>

#define DEFAULT_SOCKET "/run/phone-sensors/sensors.sock"
/* A HAL that is up but fails initialize or its list is tried again after
   a second, then less often. */
#define RETRY_FIRST_MS 1000
#define RETRY_MAX_MS 60000

struct bridge {
	kario_hal *hal;
	GBinderLocalObject *callback;
	int wake[2]; /* the library's thread to the main loop: the HAL came or went */
	struct hub hub;
	unsigned arrivals; /* the HAL's arrival the hub is up for */
	int retry_ms;      /* 0: none due */
	struct fmq evq, wlq;
	int queues;
	pthread_t reader;
	int reading;
	int events[2]; /* the reader to the main loop */
	atomic_int halt;
	struct sensorq_in in;
};

static volatile sig_atomic_t stop;

static void on_signal(int sig)
{
	(void)sig;
	stop = 1;
}

static void on_event(kario_hal *hal, int event, void *data)
{
	struct bridge *b = data;
	(void)hal;
	fprintf(stderr, "phone-hal-sensors: %s %s\n", SENSORS_NAME, event == KARIO_HAL_UP ? "up" : "down");
	/* A full pipe has a wake-up in it already. */
	if (write(b->wake[1], "", 1) < 0 && errno != EAGAIN)
		fprintf(stderr, "phone-hal-sensors: %s\n", strerror(errno));
}

static const char *call_error(int ret)
{
	switch (ret) {
	case -ENOTCONN: return "not registered (down)";
	case -EIO: return "transaction failed";
	case -EPROTO: return "malformed reply";
	case -EREMOTEIO: return "it raised an exception";
	default: return strerror(-ret);
	}
}

struct args {
	int32_t handle;
	int64_t period_ns;
	int on;
};

static void write_batch(GBinderWriter *w, void *data)
{
	const struct args *a = data;
	gbinder_writer_append_int32(w, (guint32)a->handle);
	gbinder_writer_append_int64(w, (guint64)a->period_ns);
	gbinder_writer_append_int64(w, 0);
}

static void write_activate(GBinderWriter *w, void *data)
{
	const struct args *a = data;
	gbinder_writer_append_int32(w, (guint32)a->handle);
	gbinder_writer_append_bool(w, a->on);
}

static int hal_batch(void *hal, int32_t handle, int64_t period_ns)
{
	struct args a = {handle, period_ns, 0};
	return kario_hal_call(hal, SENSORS_BATCH, write_batch, NULL, &a);
}

static int hal_activate(void *hal, int32_t handle, int on)
{
	struct args a = {handle, 0, on};
	return kario_hal_call(hal, SENSORS_ACTIVATE, write_activate, NULL, &a);
}

static const struct hub_ops ops = {hal_batch, hal_activate, call_error};

/* An AIDL MQDescriptor (android.hardware.common.fmq), as libgbinder's own
   writer lays one out: its grantors, a NativeHandle holding the queue's
   one fd, the quantum and the flavor. */
static void write_queue(GBinderWriter *w, const struct fmq *q)
{
	GBinderWriter d, g, h;
	gbinder_writer_start_parcelable(w, &d);
	gbinder_writer_append_int32(&d, FMQ_GRANTORS);
	for (int i = 0; i < FMQ_GRANTORS; i++) {
		gbinder_writer_start_parcelable(&d, &g);
		gbinder_writer_append_int32(&g, (guint32)q->grantor[i].fd_index);
		gbinder_writer_append_int32(&g, (guint32)q->grantor[i].offset);
		gbinder_writer_append_int64(&g, (guint64)q->grantor[i].extent);
		gbinder_writer_finish_parcelable(&g);
	}
	gbinder_writer_start_parcelable(&d, &h);
	gbinder_writer_append_int32(&h, 1);
	gbinder_writer_append_int32(&h, 1); /* a ParcelFileDescriptor, not null */
	gbinder_writer_append_int32(&h, 0); /* without a comm channel */
	gbinder_writer_append_fd(&h, q->fd);
	gbinder_writer_append_int32(&h, 0);
	gbinder_writer_finish_parcelable(&h);
	gbinder_writer_append_int32(&d, (guint32)q->quantum);
	gbinder_writer_append_int32(&d, FMQ_SYNCHRONIZED_READ_WRITE);
	gbinder_writer_finish_parcelable(&d);
}

static void write_initialize(GBinderWriter *w, void *data)
{
	struct bridge *b = data;
	write_queue(w, &b->evq);
	write_queue(w, &b->wlq);
	gbinder_writer_append_local_object(w, b->callback);
}

struct list {
	struct sensor_info *out;
	int n;
};

static int read_list(GBinderReader *r, void *data)
{
	struct list *l = data;
	struct parcel_reader p;
	gsize size;
	const void *d = gbinder_reader_get_data(r, &size);
	parcel_reader_init(&p, d, size, NULL, 0);
	p.pos = gbinder_reader_bytes_read(r);
	l->n = sensors_read_list(&p, l->out, HUB_MAX_ALL);
	return l->n < 0 ? -1 : 0;
}

/* ISensorsCallback: the HAL's dynamic sensors (connected over Bluetooth or
   USB and the like), which the protocol does not list. */
static GBinderLocalReply *on_callback(GBinderLocalObject *obj, GBinderRemoteRequest *req, guint code, guint flags,
				      int *status, void *data)
{
	(void)flags;
	(void)data;
	if (g_strcmp0(gbinder_remote_request_interface(req), SENSORS_CALLBACK_IFACE)) {
		*status = GBINDER_STATUS_FAILED;
		return NULL;
	}
	GBinderLocalReply *reply = gbinder_local_object_new_reply(obj);
	switch (code) {
	case SENSORS_CB_DYNAMIC_CONNECTED:
	case SENSORS_CB_DYNAMIC_DISCONNECTED:
		fprintf(stderr, "phone-hal-sensors: dynamic sensors %s, not listed\n",
			code == SENSORS_CB_DYNAMIC_CONNECTED ? "connected" : "disconnected");
		gbinder_local_reply_append_int32(reply, 0);
		break;
	default:
		gbinder_local_reply_unref(reply);
		reply = aidl_meta_answer(obj, code, SENSORS_VERSION, SENSORS_HASH_V1);
		*status = reply ? GBINDER_STATUS_OK : GBINDER_STATUS_FAILED;
		return reply;
	}
	*status = GBINDER_STATUS_OK;
	return reply;
}

static void *reader_main(void *p)
{
	struct bridge *b = p;
	sensorq_pump(&b->evq, b->events[1], &b->halt);
	return NULL;
}

/* The HAL went (or is to be set up anew): every client is dropped, the
   queues closed. */
static void bring_down(struct bridge *b)
{
	hub_down(&b->hub);
	if (b->reading) {
		atomic_store(&b->halt, 1);
		fmq_wake(&b->evq, SENSORQ_STOP);
		/* A reader blocked on a full pipe returns too. */
		close(b->events[0]);
		pthread_join(b->reader, NULL);
		close(b->events[1]);
		b->reading = 0;
	}
	if (b->queues) {
		fmq_close(&b->evq);
		fmq_close(&b->wlq);
		b->queues = 0;
	}
	memset(&b->in, 0, sizeof b->in);
}

static int start_reader(struct bridge *b)
{
	sigset_t all, old;
	if (pipe2(b->events, O_CLOEXEC) < 0)
		return -errno;
	atomic_store(&b->halt, 0);
	/* Signals are the main loop's. */
	sigfillset(&all);
	pthread_sigmask(SIG_SETMASK, &all, &old);
	int ret = pthread_create(&b->reader, NULL, reader_main, b);
	pthread_sigmask(SIG_SETMASK, &old, NULL);
	if (ret) {
		close(b->events[0]);
		close(b->events[1]);
		return -ret;
	}
	b->reading = 1;
	return 0;
}

/* initialize with new queues, then the list: 0, or -1 (said why). */
static int bring_up(struct bridge *b)
{
	static struct sensor_info infos[HUB_MAX_ALL];
	struct list l = {infos, 0};
	const char *what = "the event queue";
	int ret = fmq_create(&b->evq, SENSORS_EVENT_SIZE, SENSORS_QUEUE_LEN);
	if (!ret) {
		what = "the wake-lock queue";
		ret = fmq_create(&b->wlq, sizeof(int32_t), SENSORS_QUEUE_LEN);
		if (ret)
			fmq_close(&b->evq);
	}
	if (ret) {
		fprintf(stderr, "phone-hal-sensors: %s: %s\n", what, strerror(-ret));
		return -1;
	}
	b->queues = 1;
	if (!b->callback)
		b->callback = kario_hal_local(b->hal, SENSORS_CALLBACK_IFACE, on_callback, b);
	if (!b->callback) {
		fprintf(stderr, "phone-hal-sensors: no callback object for %s\n", SENSORS_NAME);
		bring_down(b);
		return -1;
	}
	what = "initialize";
	ret = kario_hal_call(b->hal, SENSORS_INITIALIZE, write_initialize, NULL, b);
	if (!ret) {
		what = "getSensorsList";
		ret = kario_hal_call(b->hal, SENSORS_GET_SENSORS_LIST, NULL, read_list, &l);
	}
	if (!ret) {
		what = "the event queue's reader";
		ret = start_reader(b);
	}
	if (ret) {
		fprintf(stderr, "phone-hal-sensors: %s: %s\n", what, call_error(ret));
		bring_down(b);
		return -1;
	}
	hub_up(&b->hub, infos, l.n);
	fprintf(stderr, "phone-hal-sensors: %d sensors, %d listed\n", l.n, b->hub.nsensors);
	for (int i = 0; i < b->hub.nsensors; i++) {
		const struct hub_sensor *s = &b->hub.sensors[i];
		fprintf(stderr, "phone-hal-sensors: %s: %s, handle %d%s\n", s->name, s->type, (int)s->info.handle,
			s->info.flags & SENSOR_FLAG_WAKE_UP ? ", wakes the phone" : "");
	}
	return 0;
}

/* Follows the HAL: up for each arrival, down when it goes. */
static void reconsider(struct bridge *b)
{
	struct kario_hal_status st;
	kario_hal_status(b->hal, &st);
	if (!st.up) {
		bring_down(b);
		b->retry_ms = 0;
		return;
	}
	if (b->hub.up && st.arrivals == b->arrivals)
		return;
	bring_down(b);
	if (bring_up(b) == 0) {
		b->arrivals = st.arrivals;
		b->retry_ms = 0;
	} else {
		b->retry_ms = b->retry_ms ? (b->retry_ms * 2 > RETRY_MAX_MS ? RETRY_MAX_MS : b->retry_ms * 2)
					  : RETRY_FIRST_MS;
	}
}

static int listen_on(const char *path)
{
	int fd = hub_listen(path);
	if (fd < 0)
		fprintf(stderr, "phone-hal-sensors: %s: %s\n", path, strerror(errno));
	return fd;
}

int main(int argc, char **argv)
{
	static struct bridge b;
	const char *device = HAL_DEVICE, *path = DEFAULT_SOCKET;
	for (int i = 1; i < argc; i++) {
		if (!strcmp(argv[i], "--device") && i + 1 < argc) {
			device = argv[++i];
		} else if (!strcmp(argv[i], "--socket") && i + 1 < argc) {
			path = argv[++i];
		} else {
			fprintf(stderr, "usage: phone-hal-sensors [--device %s] [--socket %s]\n", HAL_DEVICE,
				DEFAULT_SOCKET);
			return 2;
		}
	}
	struct sigaction sa = {.sa_handler = on_signal};
	sigaction(SIGTERM, &sa, NULL);
	sigaction(SIGINT, &sa, NULL);
	signal(SIGPIPE, SIG_IGN);

	int lfd = listen_on(path);
	if (lfd < 0 || pipe2(b.wake, O_CLOEXEC | O_NONBLOCK) < 0)
		return 1;
	b.hal = kario_hal_open(device, SENSORS_NAME, SENSORS_IFACE, on_event, &b);
	if (!b.hal)
		return 1;
	hub_init(&b.hub, &ops, b.hal);
	fprintf(stderr, "phone-hal-sensors: %s on %s, serving %s\n", SENSORS_NAME, device, path);
	reconsider(&b);

	while (!stop) {
		struct pollfd fds[3 + HUB_MAX_CLIENTS];
		struct hub_client *who[3 + HUB_MAX_CLIENTS];
		int events = -1, listening = -1;
		nfds_t n = 0;
		fds[n++] = (struct pollfd){.fd = b.wake[0], .events = POLLIN};
		if (b.reading) {
			events = (int)n;
			fds[n++] = (struct pollfd){.fd = b.events[0], .events = POLLIN};
		}
		if (b.hub.up) {
			listening = (int)n;
			fds[n++] = (struct pollfd){.fd = lfd, .events = POLLIN};
		}
		nfds_t first = n;
		for (int i = 0; i < HUB_MAX_CLIENTS; i++) {
			if (b.hub.clients[i]) {
				who[n] = b.hub.clients[i];
				fds[n++] = (struct pollfd){.fd = b.hub.clients[i]->fd, .events = POLLIN};
			}
		}
		int k = poll(fds, n, b.retry_ms ? b.retry_ms : -1);
		if (k < 0) {
			if (errno == EINTR)
				continue;
			fprintf(stderr, "phone-hal-sensors: poll: %s\n", strerror(errno));
			break;
		}
		if (k == 0) {
			reconsider(&b);
			continue;
		}
		/* Each drops only itself; the readings after may drop any. */
		for (nfds_t i = first; i < n; i++)
			if (fds[i].revents)
				hub_serve(&b.hub, who[i]);
		if (events >= 0 && fds[events].revents && sensorq_take(&b.in, b.events[0], &b.hub, &b.wlq) < 0) {
			fprintf(stderr, "phone-hal-sensors: the event queue's reader stopped\n");
			bring_down(&b);
			b.retry_ms = RETRY_FIRST_MS;
		}
		if (listening >= 0 && b.hub.up && (fds[listening].revents & POLLIN)) {
			int fd = accept4(lfd, NULL, NULL, SOCK_CLOEXEC);
			if (fd >= 0 && hub_add(&b.hub, fd) < 0)
				fprintf(stderr, "phone-hal-sensors: refusing a client: %d already\n", HUB_MAX_CLIENTS);
		}
		if (fds[0].revents) {
			char buf[16];
			while (read(b.wake[0], buf, sizeof buf) > 0)
				;
			reconsider(&b);
		}
	}
	/* The HAL keeps running what nobody stops. */
	for (int i = 0; i < HUB_MAX_CLIENTS; i++)
		if (b.hub.clients[i])
			hub_drop(&b.hub, b.hub.clients[i]);
	bring_down(&b);
	close(lfd);
	unlink(path);
	kario_hal_close(b.hal);
	return 0;
}
