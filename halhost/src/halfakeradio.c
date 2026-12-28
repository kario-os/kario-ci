/* phone-hal-fakeradio [--device D] [--socket S]: a vendor's radio HAL
   standing in for one, for the emulator's tests: registers radio.h's six
   services of slot1 (VINTF-stable, version 1) with the HAL host's
   servicemanager through libgbinder and plays fakeradio.c behind them
   until the servicemanager goes or SIGTERM. It asks the callbacks it is
   given their version and hash, as Android's radio services do; S takes
   fakeradio_control's lines (wire/rpc.go). */
#define _GNU_SOURCE
#include "aidlbinder.h"
#include "echo.h"
#include "fakeradio.h"

#include <errno.h>
#include <gbinder.h>
#include <glib-unix.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <unistd.h>

#define DEFAULT_SOCKET "/run/phone/hal-fakeradio.sock"
#define MAX_LINE 4096
/* How long the other end of a dialled call takes to alert, then to answer. */
#define STEP_MS 700

struct fake;

struct served {
	struct fake *f;
	int service;
	GBinderLocalObject *obj;
	/* The callbacks, Response and Indication. */
	GBinderClient *cb[2];
};

struct fake {
	GMainLoop *loop;
	GBinderServiceManager *sm;
	struct served s[RADIO_SERVICES];
	struct fakeradio radio;
	guint step;
};

struct asking {
	struct served *s;
	int which;
	gint32 version;
};

struct control {
	struct fake *f;
	char buf[MAX_LINE];
	size_t len;
};

static struct fake fake;

static int send_cb(void *ctx, int service, int kind, uint32_t code, const uint8_t *parcel, size_t len)
{
	struct fake *f = ctx;
	GBinderClient *client = f->s[service].cb[kind == RADIO_RESPONSE ? 0 : 1];
	if (!client)
		return -1;
	GBinderLocalRequest *req = gbinder_client_new_request(client);
	GBinderWriter w;
	gbinder_local_request_init_writer(req, &w);
	gbinder_writer_append_bytes(&w, parcel, len);
	int status = gbinder_client_transact_sync_oneway(client, code, req);
	gbinder_local_request_unref(req);
	return status == GBINDER_STATUS_OK ? 0 : -1;
}

static void log_(void *ctx, const char *msg)
{
	(void)ctx;
	fprintf(stderr, "phone-hal-fakeradio: %s\n", msg);
}

static const struct fakeradio_ops ops = {send_cb, log_};

static gboolean on_step(gpointer data)
{
	struct fake *f = data;
	fakeradio_progress(&f->radio);
	if (fakeradio_dialling(&f->radio))
		return G_SOURCE_CONTINUE;
	f->step = 0;
	return G_SOURCE_REMOVE;
}

static void on_hash(GBinderClient *client, GBinderRemoteReply *reply, int status, void *data)
{
	struct asking *a = data;
	char *hash = NULL;
	gint32 ex = -1;
	if (status == GBINDER_STATUS_OK && reply) {
		GBinderReader r;
		gbinder_remote_reply_init_reader(reply, &r);
		if (gbinder_reader_read_int32(&r, &ex) && !ex)
			hash = gbinder_reader_read_string16(&r);
	}
	if (client == a->s->cb[a->which])
		fakeradio_callback(&a->s->f->radio, a->s->service, a->which, a->version, hash);
	g_free(hash);
}

static void on_version(GBinderClient *client, GBinderRemoteReply *reply, int status, void *data)
{
	struct asking *a = data;
	gint32 ex = -1;
	a->version = -1;
	if (status == GBINDER_STATUS_OK && reply) {
		GBinderReader r;
		gbinder_remote_reply_init_reader(reply, &r);
		if (!gbinder_reader_read_int32(&r, &ex) || ex || !gbinder_reader_read_int32(&r, &a->version))
			a->version = -1;
	}
	if (client != a->s->cb[a->which])
		return;
	struct asking *next = g_new(struct asking, 1);
	*next = *a;
	GBinderLocalRequest *req = gbinder_client_new_request(client);
	if (!gbinder_client_transact(client, AIDL_GET_INTERFACE_HASH, 0, req, on_hash, g_free, next)) {
		fakeradio_callback(&a->s->f->radio, a->s->service, a->which, a->version, NULL);
		g_free(next);
	}
	gbinder_local_request_unref(req);
}

/* Asks the callback which of s its version, then its hash. */
static void ask(struct served *s, int which)
{
	struct asking *a = g_new0(struct asking, 1);
	*a = (struct asking){s, which, 0};
	GBinderLocalRequest *req = gbinder_client_new_request(s->cb[which]);
	if (!gbinder_client_transact(s->cb[which], AIDL_GET_INTERFACE_VERSION, 0, req, on_version, g_free, a)) {
		fakeradio_callback(&s->f->radio, s->service, which, -1, NULL);
		g_free(a);
	}
	gbinder_local_request_unref(req);
}

static void set_response_functions(struct served *s, GBinderReader *r)
{
	const struct radio_package *pkg = &radio_packages[s->service];
	GBinderRemoteObject *obj[2] = {gbinder_reader_read_object(r), NULL};
	obj[1] = gbinder_reader_read_object(r);
	if (!obj[0] || !obj[1]) {
		fprintf(stderr, "phone-hal-fakeradio: %s: setResponseFunctions without its callbacks\n", pkg->name);
	} else {
		for (int i = 0; i < 2; i++) {
			if (s->cb[i])
				gbinder_client_unref(s->cb[i]);
			s->cb[i] = gbinder_client_new(obj[i], i ? pkg->indication : pkg->response);
		}
		fakeradio_attached(&s->f->radio, s->service);
		ask(s, 0);
		ask(s, 1);
	}
	for (int i = 0; i < 2; i++)
		if (obj[i])
			gbinder_remote_object_unref(obj[i]);
}

static GBinderLocalReply *serve(GBinderLocalObject *obj, GBinderRemoteRequest *req, guint code, guint flags,
				int *status, void *data)
{
	struct served *s = data;
	const struct radio_package *pkg = &radio_packages[s->service];
	if (g_strcmp0(gbinder_remote_request_interface(req), pkg->iface)) {
		*status = GBINDER_STATUS_FAILED;
		return NULL;
	}
	*status = GBINDER_STATUS_OK;
	GBinderLocalReply *meta = aidl_meta_answer(obj, code, 1, pkg->hash);
	if (meta)
		return meta;
	if (!(flags & GBINDER_TX_FLAG_ONEWAY)) {
		*status = GBINDER_STATUS_FAILED;
		return NULL;
	}
	GBinderReader r;
	gbinder_remote_request_init_reader(req, &r);
	if (code == pkg->set_response_functions) {
		set_response_functions(s, &r);
		return NULL;
	}
	gsize size;
	const guint8 *all = gbinder_reader_get_data(&r, &size);
	gsize left = gbinder_reader_bytes_remaining(&r);
	fakeradio_request(&s->f->radio, s->service, code, all + size - left, left);
	if (fakeradio_dialling(&s->f->radio) && !s->f->step)
		s->f->step = g_timeout_add(STEP_MS, on_step, s->f);
	return NULL;
}

static int write_all(int fd, const char *p, size_t n)
{
	while (n) {
		ssize_t k = write(fd, p, n);
		if (k < 0 && errno == EINTR)
			continue;
		if (k <= 0)
			return -1;
		p += k;
		n -= (size_t)k;
	}
	return 0;
}

static gboolean on_control(gint fd, GIOCondition cond, gpointer data)
{
	struct control *c = data;
	(void)cond;
	ssize_t n = read(fd, c->buf + c->len, sizeof c->buf - 1 - c->len);
	if (n < 0 && errno == EINTR)
		return G_SOURCE_CONTINUE;
	if (n <= 0)
		goto drop;
	c->len += (size_t)n;
	c->buf[c->len] = 0;
	char *line = c->buf, *nl;
	while ((nl = strchr(line, '\n'))) {
		struct jbuf out = {0};
		*nl = 0;
		fakeradio_control(&c->f->radio, line, &out);
		int bad = out.failed || write_all(fd, out.data, out.len) < 0;
		jbuf_free(&out);
		if (bad)
			goto drop;
		line = nl + 1;
	}
	c->len -= (size_t)(line - c->buf);
	memmove(c->buf, line, c->len);
	if (c->len < sizeof c->buf - 1)
		return G_SOURCE_CONTINUE;
	fprintf(stderr, "phone-hal-fakeradio: dropping a client: a line over %d bytes\n", MAX_LINE - 1);
drop:
	close(fd);
	g_free(c);
	return G_SOURCE_REMOVE;
}

static gboolean on_accept(gint fd, GIOCondition cond, gpointer data)
{
	(void)cond;
	int c = accept4(fd, NULL, NULL, SOCK_CLOEXEC);
	if (c >= 0) {
		struct control *ctl = g_new0(struct control, 1);
		ctl->f = data;
		g_unix_fd_add(c, G_IO_IN | G_IO_HUP | G_IO_ERR, on_control, ctl);
	}
	return G_SOURCE_CONTINUE;
}

static int listen_on(const char *path)
{
	struct sockaddr_un addr = {.sun_family = AF_UNIX};
	if (strlen(path) >= sizeof addr.sun_path) {
		fprintf(stderr, "phone-hal-fakeradio: %s: path too long\n", path);
		return -1;
	}
	strcpy(addr.sun_path, path);
	int fd = socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0);
	if (fd < 0)
		return -1;
	unlink(path);
	mode_t old = umask(077);
	int ok = bind(fd, (struct sockaddr *)&addr, sizeof addr) == 0 && listen(fd, 8) == 0;
	umask(old);
	if (!ok) {
		fprintf(stderr, "phone-hal-fakeradio: %s: %s\n", path, strerror(errno));
		close(fd);
		return -1;
	}
	return fd;
}

static void presence(GBinderServiceManager *sm, void *loop)
{
	if (!gbinder_servicemanager_is_present(sm)) {
		fprintf(stderr, "phone-hal-fakeradio: the servicemanager went\n");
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
	const char *device = HAL_DEVICE, *path = DEFAULT_SOCKET;
	struct fake *f = &fake;
	for (int i = 1; i < argc; i++) {
		if (!strcmp(argv[i], "--device") && i + 1 < argc) {
			device = argv[++i];
		} else if (!strcmp(argv[i], "--socket") && i + 1 < argc) {
			path = argv[++i];
		} else {
			fprintf(stderr, "usage: phone-hal-fakeradio [--device %s] [--socket %s]\n", HAL_DEVICE,
				DEFAULT_SOCKET);
			return 2;
		}
	}
	signal(SIGPIPE, SIG_IGN);
	int lfd = listen_on(path);
	if (lfd < 0)
		return 1;
	fakeradio_init(&f->radio, &ops, f);
	f->loop = g_main_loop_new(NULL, FALSE);
	f->sm = gbinder_servicemanager_new2(device, "aidl3", "aidl3");
	if (!f->sm) {
		fprintf(stderr, "phone-hal-fakeradio: %s: not a binder device\n", device);
		return 1;
	}
	if (!gbinder_servicemanager_wait(f->sm, 5000)) {
		fprintf(stderr, "phone-hal-fakeradio: %s: no servicemanager\n", device);
		return 1;
	}
	for (int i = 0; i < RADIO_SERVICES; i++) {
		struct served *s = &f->s[i];
		*s = (struct served){.f = f, .service = i};
		s->obj = gbinder_servicemanager_new_local_object(f->sm, radio_packages[i].iface, serve, s);
		gbinder_local_object_set_stability(s->obj, GBINDER_STABILITY_VINTF);
		int status = gbinder_servicemanager_add_service_sync(f->sm, radio_packages[i].service, s->obj);
		if (status != GBINDER_STATUS_OK) {
			fprintf(stderr, "phone-hal-fakeradio: %s: adding %s: status %d\n", device, radio_packages[i].service,
				status);
			return 1;
		}
	}
	fprintf(stderr, "phone-hal-fakeradio: the radio HAL of %s on %s (process %d), told on %s\n", RADIO_INSTANCE,
		device, (int)getpid(), path);
	g_unix_fd_add(lfd, G_IO_IN, on_accept, f);
	gulong id = gbinder_servicemanager_add_presence_handler(f->sm, presence, f->loop);
	g_unix_signal_add(SIGTERM, quit, f->loop);
	g_unix_signal_add(SIGINT, quit, f->loop);
	g_main_loop_run(f->loop);
	gbinder_servicemanager_remove_handler(f->sm, id);
	for (int i = 0; i < RADIO_SERVICES; i++) {
		for (int k = 0; k < 2; k++)
			if (f->s[i].cb[k])
				gbinder_client_unref(f->s[i].cb[k]);
		gbinder_local_object_drop(f->s[i].obj);
	}
	gbinder_servicemanager_unref(f->sm);
	close(lfd);
	unlink(path);
	g_main_loop_unref(f->loop);
	return 0;
}
