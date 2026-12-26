/* phone-hal-radio [--device D] [--peer USER] [--socket PATH]: the radio
   relay. Finds a vendor's radio HAL (radio.h: the six services of slot1)
   on the HAL host's servicemanager through libgbinder and passes
   telephonyd's calls to it and its callbacks to telephonyd, on the socket
   systemd gives it (phone-hal-radio.socket) or PATH's; relay.c is that
   side: one connection at a time, USER's only (phone-telephonyd). Each
   connection gives the services callbacks of its own, VINTF-stable
   binders that say they are version 1. Parcels pass unread both ways: no
   radio call or callback carries a binder or a file descriptor. */
#define _GNU_SOURCE
#include "aidlbinder.h"
#include "echo.h"
#include "relay.h"

#include <errno.h>
#include <fcntl.h>
#include <gbinder.h>
#include <glib-unix.h>
#include <pwd.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <unistd.h>

#define DEFAULT_PEER "phone-telephonyd"
/* How long after a service comes or goes the relay waits for the rest
   before telephonyd hears of those there. */
#define SETTLE_MS 1000
#define RETRY_FIRST_S 1
#define RETRY_MAX_S 60

struct glue;

struct callback {
	struct glue *g;
	int service, kind;
	unsigned generation;
	GBinderLocalObject *obj;
};

struct service {
	struct glue *g;
	int index;
	GBinderRemoteObject *obj;
	GBinderClient *client;
	gulong death, asking, registration;
	struct callback *cb[2];
};

struct glue {
	const char *device;
	GMainLoop *loop;
	GBinderServiceManager *sm;
	gulong presence;
	struct service s[RADIO_SERVICES];
	struct relay relay;
	guint conn, settle, retry;
	unsigned retry_s;
};

static struct glue glue;

static GBinderLocalReply *on_callback(GBinderLocalObject *obj, GBinderRemoteRequest *req, guint code, guint flags,
				      int *status, void *data)
{
	struct callback *cb = data;
	const struct radio_package *pkg = &radio_packages[cb->service];
	if (g_strcmp0(gbinder_remote_request_interface(req), cb->kind == RADIO_RESPONSE ? pkg->response : pkg->indication)) {
		*status = GBINDER_STATUS_FAILED;
		return NULL;
	}
	GBinderLocalReply *meta = aidl_meta_answer(obj, code, RADIO_CALLBACK_VERSION, pkg->hash);
	if (meta) {
		*status = GBINDER_STATUS_OK;
		return meta;
	}
	if (!(flags & GBINDER_TX_FLAG_ONEWAY)) {
		*status = GBINDER_STATUS_FAILED;
		return NULL;
	}
	GBinderReader r;
	gsize size;
	gbinder_remote_request_init_reader(req, &r);
	const guint8 *all = gbinder_reader_get_data(&r, &size);
	gsize left = gbinder_reader_bytes_remaining(&r);
	relay_send(&cb->g->relay, cb->generation, cb->kind, cb->service, code, all + size - left, left);
	*status = GBINDER_STATUS_OK;
	return NULL;
}

static struct callback *new_callback(struct glue *g, int service, int kind, unsigned generation)
{
	const struct radio_package *pkg = &radio_packages[service];
	struct callback *cb = g_new0(struct callback, 1);
	*cb = (struct callback){g, service, kind, generation, NULL};
	cb->obj = gbinder_servicemanager_new_local_object(g->sm, kind == RADIO_RESPONSE ? pkg->response : pkg->indication,
							  on_callback, cb);
	gbinder_local_object_set_stability(cb->obj, GBINDER_STABILITY_VINTF);
	return cb;
}

static void drop_callback(struct callback **cb)
{
	if (!*cb)
		return;
	gbinder_local_object_drop((*cb)->obj);
	g_free(*cb);
	*cb = NULL;
}

static int attach(void *ctx, int service, unsigned generation)
{
	struct glue *g = ctx;
	struct service *s = &g->s[service];
	if (!s->client)
		return -1;
	struct callback *cb[2] = {new_callback(g, service, RADIO_RESPONSE, generation),
				  new_callback(g, service, RADIO_INDICATION, generation)};
	GBinderLocalRequest *req = gbinder_client_new_request(s->client);
	GBinderWriter w;
	gbinder_local_request_init_writer(req, &w);
	gbinder_writer_append_local_object(&w, cb[0]->obj);
	gbinder_writer_append_local_object(&w, cb[1]->obj);
	int status = gbinder_client_transact_sync_oneway(s->client, radio_packages[service].set_response_functions, req);
	gbinder_local_request_unref(req);
	for (int i = 0; i < 2; i++) {
		if (status == GBINDER_STATUS_OK) {
			drop_callback(&s->cb[i]);
			s->cb[i] = cb[i];
		} else {
			drop_callback(&cb[i]);
		}
	}
	return status == GBINDER_STATUS_OK ? 0 : -1;
}

static int call(void *ctx, int service, uint32_t code, const uint8_t *parcel, size_t len)
{
	struct glue *g = ctx;
	struct service *s = &g->s[service];
	if (!s->client)
		return -1;
	GBinderLocalRequest *req = gbinder_client_new_request(s->client);
	GBinderWriter w;
	gbinder_local_request_init_writer(req, &w);
	gbinder_writer_append_bytes(&w, parcel, len);
	int status = gbinder_client_transact_sync_oneway(s->client, code, req);
	gbinder_local_request_unref(req);
	return status == GBINDER_STATUS_OK ? 0 : -1;
}

static void detach(void *ctx, unsigned generation)
{
	struct glue *g = ctx;
	for (int i = 0; i < RADIO_SERVICES; i++)
		for (int k = 0; k < 2; k++)
			if (g->s[i].cb[k] && g->s[i].cb[k]->generation == generation)
				drop_callback(&g->s[i].cb[k]);
}

static void closed(void *ctx)
{
	struct glue *g = ctx;
	if (g->conn) {
		g_source_remove(g->conn);
		g->conn = 0;
	}
}

static void log_(void *ctx, const char *msg)
{
	(void)ctx;
	fprintf(stderr, "phone-hal-radio: %s\n", msg);
}

static const struct relay_ops ops = {attach, call, detach, closed, log_};

static gboolean on_settled(gpointer data)
{
	struct glue *g = data;
	g->settle = 0;
	relay_settle(&g->relay);
	return G_SOURCE_REMOVE;
}

static void changed(struct glue *g, int service, int32_t version)
{
	relay_service(&g->relay, service, version);
	if (g->settle)
		g_source_remove(g->settle);
	g->settle = g_timeout_add(SETTLE_MS, on_settled, g);
}

static void forget(struct service *s)
{
	if (!s->obj)
		return;
	if (s->asking)
		gbinder_client_cancel(s->client, s->asking);
	s->asking = 0;
	gbinder_remote_object_remove_handler(s->obj, s->death);
	s->death = 0;
	drop_callback(&s->cb[0]);
	drop_callback(&s->cb[1]);
	gbinder_client_unref(s->client);
	s->client = NULL;
	gbinder_remote_object_unref(s->obj);
	s->obj = NULL;
}

static void gone(struct service *s)
{
	fprintf(stderr, "phone-hal-radio: %s died\n", radio_packages[s->index].service);
	forget(s);
	changed(s->g, s->index, 0);
}

static void on_death(GBinderRemoteObject *obj, void *data)
{
	(void)obj;
	gone(data);
}

static void on_version(GBinderClient *client, GBinderRemoteReply *reply, int status, void *data)
{
	struct service *s = data;
	const char *name = radio_packages[s->index].service;
	(void)client;
	s->asking = 0;
	gint32 ex = -1, version = 0;
	if (reply) {
		GBinderReader r;
		gbinder_remote_reply_init_reader(reply, &r);
		if (!gbinder_reader_read_int32(&r, &ex) || ex || !gbinder_reader_read_int32(&r, &version))
			version = 0;
	}
	if (status != GBINDER_STATUS_OK || version <= 0) {
		fprintf(stderr, "phone-hal-radio: %s does not say its version (status %d, exception %d): not used\n", name,
			status, (int)ex);
		return;
	}
	fprintf(stderr, "phone-hal-radio: %s, version %d\n", name, (int)version);
	changed(s->g, s->index, version);
}

static void find(struct service *s)
{
	struct glue *g = s->g;
	if (s->obj && !gbinder_remote_object_is_dead(s->obj))
		return;
	if (s->obj)
		gone(s);
	int status = 0;
	GBinderRemoteObject *obj = gbinder_servicemanager_get_service_sync(g->sm, radio_packages[s->index].service, &status);
	if (!obj || gbinder_remote_object_is_dead(obj))
		return;
	s->obj = gbinder_remote_object_ref(obj);
	s->client = gbinder_client_new(obj, radio_packages[s->index].iface);
	s->death = gbinder_remote_object_add_death_handler(obj, on_death, s);
	GBinderLocalRequest *req = gbinder_client_new_request(s->client);
	s->asking = gbinder_client_transact(s->client, AIDL_GET_INTERFACE_VERSION, 0, req, on_version, NULL, s);
	gbinder_local_request_unref(req);
}

static void on_registration(GBinderServiceManager *sm, const char *name, void *data)
{
	struct glue *g = data;
	(void)sm;
	for (int i = 0; i < RADIO_SERVICES; i++)
		if (!g_strcmp0(name, radio_packages[i].service))
			find(&g->s[i]);
}

static void hal_try(struct glue *g);

static void on_presence(GBinderServiceManager *sm, void *data)
{
	(void)sm;
	hal_try(data);
}

static gboolean on_retry(gpointer data)
{
	struct glue *g = data;
	g->retry = 0;
	hal_try(g);
	return G_SOURCE_REMOVE;
}

static void hal_try(struct glue *g)
{
	if (!g->sm) {
		g->sm = gbinder_servicemanager_new2(g->device, "aidl3", "aidl3");
		if (!g->sm) {
			if (!g->retry) {
				g->retry = g_timeout_add_seconds(g->retry_s, on_retry, g);
				g->retry_s = MIN(g->retry_s * 2, RETRY_MAX_S);
			}
			return;
		}
		g->retry_s = RETRY_FIRST_S;
		g->presence = gbinder_servicemanager_add_presence_handler(g->sm, on_presence, g);
	}
	if (!gbinder_servicemanager_is_present(g->sm))
		return;
	for (int i = 0; i < RADIO_SERVICES; i++) {
		if (!g->s[i].registration)
			g->s[i].registration = gbinder_servicemanager_add_registration_handler(
				g->sm, radio_packages[i].service, on_registration, g);
		find(&g->s[i]);
	}
}

static gboolean on_readable(gint fd, GIOCondition cond, gpointer data)
{
	struct glue *g = data;
	(void)fd;
	(void)cond;
	relay_readable(&g->relay);
	return g->conn ? G_SOURCE_CONTINUE : G_SOURCE_REMOVE;
}

static gboolean on_accept(gint fd, GIOCondition cond, gpointer data)
{
	struct glue *g = data;
	(void)cond;
	int c = accept4(fd, NULL, NULL, SOCK_CLOEXEC | SOCK_NONBLOCK);
	if (c >= 0 && relay_accept(&g->relay, c) == 0)
		g->conn = g_unix_fd_add(c, G_IO_IN | G_IO_HUP | G_IO_ERR, on_readable, g);
	return G_SOURCE_CONTINUE;
}

/* The socket systemd listens on for the relay (sd_listen_fds(3), without
   libsystemd), or -1. */
static int systemd_socket(void)
{
	const char *pid = getenv("LISTEN_PID"), *fds = getenv("LISTEN_FDS");
	if (!pid || !fds || atol(pid) != (long)getpid())
		return -1;
	unsetenv("LISTEN_PID");
	unsetenv("LISTEN_FDS");
	unsetenv("LISTEN_FDNAMES");
	int type = 0, listening = 0;
	socklen_t len = sizeof type;
	if (strcmp(fds, "1") || getsockopt(3, SOL_SOCKET, SO_TYPE, &type, &len) < 0 || type != SOCK_SEQPACKET) {
		fprintf(stderr, "phone-hal-radio: systemd's socket is not one SOCK_SEQPACKET socket\n");
		return -1;
	}
	len = sizeof listening;
	if (getsockopt(3, SOL_SOCKET, SO_ACCEPTCONN, &listening, &len) < 0 || !listening) {
		fprintf(stderr, "phone-hal-radio: systemd's socket is not listening\n");
		return -1;
	}
	fcntl(3, F_SETFD, FD_CLOEXEC);
	return 3;
}

static int listen_on(const char *path)
{
	struct sockaddr_un addr = {.sun_family = AF_UNIX};
	if (strlen(path) >= sizeof addr.sun_path) {
		fprintf(stderr, "phone-hal-radio: %s: path too long\n", path);
		return -1;
	}
	strcpy(addr.sun_path, path);
	int fd = socket(AF_UNIX, SOCK_SEQPACKET | SOCK_CLOEXEC, 0);
	if (fd < 0)
		return -1;
	unlink(path);
	mode_t old = umask(077);
	int ok = bind(fd, (struct sockaddr *)&addr, sizeof addr) == 0 && listen(fd, 4) == 0;
	umask(old);
	if (!ok) {
		fprintf(stderr, "phone-hal-radio: %s: %s\n", path, strerror(errno));
		close(fd);
		return -1;
	}
	return fd;
}

static gboolean quit(gpointer loop)
{
	g_main_loop_quit(loop);
	return G_SOURCE_REMOVE;
}

int main(int argc, char **argv)
{
	const char *peer = DEFAULT_PEER, *path = NULL;
	struct glue *g = &glue;
	g->device = HAL_DEVICE;
	for (int i = 1; i < argc; i++) {
		if (!strcmp(argv[i], "--device") && i + 1 < argc) {
			g->device = argv[++i];
		} else if (!strcmp(argv[i], "--peer") && i + 1 < argc) {
			peer = argv[++i];
		} else if (!strcmp(argv[i], "--socket") && i + 1 < argc) {
			path = argv[++i];
		} else {
			fprintf(stderr, "usage: phone-hal-radio [--device %s] [--peer %s] [--socket PATH]\n", HAL_DEVICE,
				DEFAULT_PEER);
			return 2;
		}
	}
	struct passwd *pw = getpwnam(peer);
	if (!pw) {
		fprintf(stderr, "phone-hal-radio: no user %s\n", peer);
		return 1;
	}
	int lfd = path ? listen_on(path) : systemd_socket();
	if (lfd < 0) {
		if (!path)
			fprintf(stderr, "phone-hal-radio: no socket from systemd and no --socket\n");
		return 1;
	}
	signal(SIGPIPE, SIG_IGN);
	relay_init(&g->relay, &ops, g, pw->pw_uid);
	for (int i = 0; i < RADIO_SERVICES; i++)
		g->s[i] = (struct service){.g = g, .index = i};
	g->retry_s = RETRY_FIRST_S;
	g->loop = g_main_loop_new(NULL, FALSE);
	g_unix_fd_add(lfd, G_IO_IN, on_accept, g);
	hal_try(g);
	fprintf(stderr, "phone-hal-radio: the radio HAL of %s for user %s (%u)\n", g->device, peer, (unsigned)pw->pw_uid);
	g_unix_signal_add(SIGTERM, quit, g->loop);
	g_unix_signal_add(SIGINT, quit, g->loop);
	g_main_loop_run(g->loop);
	relay_close(&g->relay);
	for (int i = 0; i < RADIO_SERVICES; i++)
		forget(&g->s[i]);
	if (g->sm) {
		for (int i = 0; i < RADIO_SERVICES; i++)
			gbinder_servicemanager_remove_handler(g->sm, g->s[i].registration);
		gbinder_servicemanager_remove_handler(g->sm, g->presence);
		gbinder_servicemanager_unref(g->sm);
	}
	close(lfd);
	if (path)
		unlink(path);
	g_main_loop_unref(g->loop);
	return 0;
}
