/* phone-hal-audio [--device D] [--socket S]: phone-audiod's cellular
   call route through the vendor's audio HAL (audiohal.h) on the HAL
   host's binder, over the services' wire RPC (wire/rpc.go: one JSON
   object a line):
     "state" -> {"name","up","arrivals","deaths","in_call","output","muted",
                 "volume","error"}
     "call" {"in_call","output","muted","volume"} -> {}
   output is "earpiece", "speaker" or "wired"; volume is 0 to 1, left
   out to keep the module's. What the module did not take is taken again
   from where it stopped at the next "call", and in full when the module
   comes back after its process died. What an earlier bridge left of a
   call is taken over once the module is up (audio_hal_take_over). The
   socket is 0660: whom it lets in is the process's group, which
   phone-audiod joins where calls go through the HAL. */
#define _GNU_SOURCE
#include "audiohal.h"
#include "json.h"
#include "kario_hal.h"
#include "sensorhub.h"

#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <unistd.h>

#define DEFAULT_DEVICE "/dev/binderfs/hal"
#define DEFAULT_SOCKET "/run/phone/hal-audio.sock"
#define MAX_CLIENTS 8
#define MAX_LINE 1024

static const struct {
	const char *name;
	enum audio_port port;
} outputs[] = {{"earpiece", AUDIO_EARPIECE}, {"speaker", AUDIO_SPEAKER}, {"wired", AUDIO_HEADSET}};

struct client {
	int fd;
	char buf[MAX_LINE];
	size_t len;
};

struct bridge {
	kario_hal *hal;
	struct audio_hal ah;
	struct audio_call want;
	int wanted;
	char error[256];
	unsigned arrivals, deaths;
};

static volatile sig_atomic_t stop;
static int wake[2] = {-1, -1};

static void on_signal(int sig)
{
	(void)sig;
	stop = 1;
}

/* On the library's thread: the main loop takes it from here. */
static void on_event(kario_hal *hal, int event, void *data)
{
	(void)hal;
	(void)data;
	fprintf(stderr, "phone-hal-audio: %s %s\n", AUDIO_MODULE_NAME, event == KARIO_HAL_UP ? "up" : "down");
	char c = 1;
	if (write(wake[1], &c, 1) < 0 && errno != EAGAIN)
		fprintf(stderr, "phone-hal-audio: wake: %s\n", strerror(errno));
}

/* The module's calls go as audiohal.c laid them out, word by word. */
struct raw {
	const struct parcel *req;
	struct parcel *reply;
	uint32_t code;
	int ret;
};

static void write_words(GBinderWriter *w, const struct parcel *p)
{
	for (size_t i = 0; i + 4 <= p->size; i += 4) {
		guint32 v;
		memcpy(&v, p->data + i, 4);
		gbinder_writer_append_int32(w, v);
	}
}

static void write_raw(GBinderWriter *w, void *data)
{
	write_words(w, ((struct raw *)data)->req);
}

static int read_rest(GBinderReader *r, struct parcel *out)
{
	while (gbinder_reader_bytes_remaining(r) >= 4) {
		gint32 v;
		if (!gbinder_reader_read_int32(r, &v))
			return -1;
		parcel_write_i32(out, v);
	}
	return out->failed || gbinder_reader_bytes_remaining(r) ? -1 : 0;
}

static int read_raw(GBinderReader *r, void *data)
{
	return read_rest(r, ((struct raw *)data)->reply);
}

/* getTelephony's reply: the call goes to the ITelephony in it, from the
   library's thread, where kario_hal's callbacks run. Asked each time, it
   is never one of a process of the module's that died. */
static int read_telephony(GBinderReader *r, void *data)
{
	struct raw *x = data;
	GBinderRemoteObject *obj = NULL;
	if (!gbinder_reader_read_nullable_object(r, &obj))
		return -1;
	if (!obj) {
		x->ret = -ENOENT;
		return 0;
	}
	GBinderClient *client = gbinder_client_new(obj, AUDIO_TELEPHONY_IFACE);
	GBinderLocalRequest *req = gbinder_client_new_request(client);
	GBinderWriter w;
	gbinder_local_request_init_writer(req, &w);
	write_words(&w, x->req);
	int status = 0;
	GBinderRemoteReply *reply = gbinder_client_transact_sync_reply(client, x->code, req, &status);
	gbinder_local_request_unref(req);
	if (!reply || status != GBINDER_STATUS_OK) {
		x->ret = -EIO;
	} else {
		GBinderReader rr;
		gint32 exception;
		gbinder_remote_reply_init_reader(reply, &rr);
		if (!gbinder_reader_read_int32(&rr, &exception))
			x->ret = -EPROTO;
		else if (exception)
			x->ret = -EREMOTEIO;
		else
			x->ret = read_rest(&rr, x->reply) ? -EPROTO : 0;
	}
	if (reply)
		gbinder_remote_reply_unref(reply);
	gbinder_client_unref(client);
	gbinder_remote_object_unref(obj);
	return 0;
}

static int hal_call(void *ctx, enum audio_target to, uint32_t code, const struct parcel *req, struct parcel *reply)
{
	struct raw x = {req, reply, code, 0};
	if (to == AUDIO_TO_MODULE)
		return kario_hal_call(ctx, code, write_raw, read_raw, &x);
	int ret = kario_hal_call(ctx, AUDIO_GET_TELEPHONY, NULL, read_telephony, &x);
	return ret ? ret : x.ret;
}

static void hal_log(void *ctx, const char *line)
{
	(void)ctx;
	fprintf(stderr, "phone-hal-audio: %s\n", line);
}

static const struct audio_hal_ops hal_ops = {hal_call, hal_log};

static void apply(struct bridge *b)
{
	int ret = b->wanted ? audio_hal_set(&b->ah, &b->want, b->error, sizeof b->error)
			    : audio_hal_take_over(&b->ah, b->error, sizeof b->error);
	if (ret)
		fprintf(stderr, "phone-hal-audio: %s\n", b->error);
}

/* The module came or went since last time. */
static void events(struct bridge *b)
{
	char buf[16];
	struct kario_hal_status st;
	while (read(wake[0], buf, sizeof buf) > 0)
		;
	kario_hal_status(b->hal, &st);
	if (st.deaths != b->deaths) {
		b->deaths = st.deaths;
		audio_hal_lost(&b->ah);
	}
	if (st.up && st.arrivals != b->arrivals) {
		b->arrivals = st.arrivals;
		apply(b);
	}
}

static const char *blank(const char *s)
{
	while (*s == ' ' || *s == '\t')
		s++;
	return s;
}

static int json_bool(const char *s, int *v)
{
	s = blank(s);
	if (!strncmp(s, "true", 4))
		*v = 1;
	else if (!strncmp(s, "false", 5))
		*v = 0;
	else
		return -1;
	return 0;
}

/* params of "call" into c: 0, or -1 when malformed. */
static int call_params(const char *params, struct audio_call *c)
{
	const char *v;
	char out[16] = "earpiece";
	*c = (struct audio_call){0, AUDIO_EARPIECE, 0, -1};
	if (!params)
		return -1;
	if ((v = json_find(params, "in_call")) && json_bool(v, &c->in_call) < 0)
		return -1;
	if ((v = json_find(params, "muted")) && json_bool(v, &c->muted) < 0)
		return -1;
	if ((v = json_find(params, "output")) && json_string(v, out, sizeof out) < 0)
		return -1;
	if ((v = json_find(params, "volume"))) {
		char *end;
		v = blank(v);
		double d = strtod(v, &end);
		if (end == v || !(d >= 0 && d <= 1))
			return -1;
		c->volume = (float)d;
	}
	if (!c->in_call)
		return 0;
	for (size_t i = 0; i < sizeof outputs / sizeof *outputs; i++) {
		if (!strcmp(out, outputs[i].name)) {
			c->output = outputs[i].port;
			return 0;
		}
	}
	return -1;
}

static const char *output_name(enum audio_port p)
{
	for (size_t i = 0; i < sizeof outputs / sizeof *outputs; i++)
		if (outputs[i].port == p)
			return outputs[i].name;
	return "?";
}

static void handle(struct bridge *b, const char *line, struct jbuf *out)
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
		struct kario_hal_status st;
		kario_hal_status(b->hal, &st);
		jbuf_printf(out,
			    "\"ok\":true,\"result\":{\"name\":\"%s\",\"up\":%s,\"arrivals\":%u,\"deaths\":%u,"
			    "\"in_call\":%s,\"output\":\"%s\",\"muted\":%s,",
			    AUDIO_MODULE_NAME, st.up ? "true" : "false", st.arrivals, st.deaths,
			    b->want.in_call ? "true" : "false", output_name(b->want.output),
			    b->want.muted ? "true" : "false");
		if (b->want.volume >= 0)
			jbuf_printf(out, "\"volume\":%.3f,", b->want.volume);
		jbuf_printf(out, "\"error\":");
		jbuf_put_string(out, b->error);
		jbuf_printf(out, "}}\n");
		return;
	}
	if (!strcmp(method, "call")) {
		struct audio_call c;
		if (call_params(json_find(line, "params"), &c) < 0) {
			jbuf_printf(out, "\"err\":\"call: params {\\\"in_call\\\": a boolean, \\\"output\\\": earpiece, "
					 "speaker or wired, \\\"muted\\\": a boolean, \\\"volume\\\": 0 to 1}\"}\n");
			return;
		}
		b->want = c;
		b->wanted = 1;
		if (audio_hal_set(&b->ah, &b->want, b->error, sizeof b->error)) {
			fprintf(stderr, "phone-hal-audio: %s\n", b->error);
			jbuf_printf(out, "\"err\":");
			jbuf_put_string(out, b->error);
			jbuf_printf(out, "}\n");
		} else {
			jbuf_printf(out, "\"ok\":true,\"result\":{}}\n");
		}
		return;
	}
	jbuf_printf(out, "\"err\":\"unknown method ");
	jbuf_put_string(out, method);
	jbuf_printf(out, "\"}\n");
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

/* Reads what came on c and answers its whole lines: 0, or -1 to drop it. */
static int serve(struct bridge *b, struct client *c)
{
	ssize_t n = read(c->fd, c->buf + c->len, sizeof c->buf - 1 - c->len);
	if (n < 0 && errno == EINTR)
		return 0;
	if (n <= 0)
		return -1;
	c->len += (size_t)n;
	c->buf[c->len] = 0;
	char *line = c->buf, *nl;
	while ((nl = strchr(line, '\n'))) {
		struct jbuf out = {0};
		*nl = 0;
		handle(b, line, &out);
		int bad = out.failed || write_all(c->fd, out.data, out.len) < 0;
		jbuf_free(&out);
		if (bad)
			return -1;
		line = nl + 1;
	}
	c->len -= (size_t)(line - c->buf);
	memmove(c->buf, line, c->len);
	if (c->len == sizeof c->buf - 1) {
		fprintf(stderr, "phone-hal-audio: dropping a client: a line over %d bytes\n", MAX_LINE - 1);
		return -1;
	}
	return 0;
}

int main(int argc, char **argv)
{
	const char *device = DEFAULT_DEVICE, *path = DEFAULT_SOCKET;
	for (int i = 1; i < argc; i++) {
		if (!strcmp(argv[i], "--device") && i + 1 < argc) {
			device = argv[++i];
		} else if (!strcmp(argv[i], "--socket") && i + 1 < argc) {
			path = argv[++i];
		} else {
			fprintf(stderr, "usage: phone-hal-audio [--device %s] [--socket %s]\n", DEFAULT_DEVICE,
				DEFAULT_SOCKET);
			return 2;
		}
	}
	struct sigaction sa = {.sa_handler = on_signal};
	sigaction(SIGTERM, &sa, NULL);
	sigaction(SIGINT, &sa, NULL);
	signal(SIGPIPE, SIG_IGN);

	if (pipe2(wake, O_CLOEXEC | O_NONBLOCK) < 0)
		return 1;
	int lfd = hub_listen(path);
	if (lfd < 0) {
		fprintf(stderr, "phone-hal-audio: %s: %s\n", path, strerror(errno));
		return 1;
	}
	static struct bridge b;
	b.hal = kario_hal_open(device, AUDIO_MODULE_NAME, AUDIO_MODULE_IFACE, on_event, NULL);
	if (!b.hal)
		return 1;
	audio_hal_init(&b.ah, &hal_ops, b.hal);
	fprintf(stderr, "phone-hal-audio: %s on %s, serving %s\n", AUDIO_MODULE_NAME, device, path);

	struct client *clients[MAX_CLIENTS] = {0};
	while (!stop) {
		struct pollfd fds[MAX_CLIENTS + 2];
		struct client *who[MAX_CLIENTS + 2];
		nfds_t n = 0;
		fds[n] = (struct pollfd){.fd = lfd, .events = POLLIN};
		who[n++] = NULL;
		fds[n] = (struct pollfd){.fd = wake[0], .events = POLLIN};
		who[n++] = NULL;
		for (int i = 0; i < MAX_CLIENTS; i++) {
			if (clients[i]) {
				fds[n] = (struct pollfd){.fd = clients[i]->fd, .events = POLLIN};
				who[n++] = clients[i];
			}
		}
		if (poll(fds, n, -1) < 0) {
			if (errno == EINTR)
				continue;
			break;
		}
		if (fds[1].revents & POLLIN)
			events(&b);
		for (nfds_t i = 2; i < n; i++) {
			if (!fds[i].revents || serve(&b, who[i]) == 0)
				continue;
			for (int j = 0; j < MAX_CLIENTS; j++) {
				if (clients[j] == who[i]) {
					close(who[i]->fd);
					free(who[i]);
					clients[j] = NULL;
				}
			}
		}
		if (fds[0].revents & POLLIN) {
			int fd = accept4(lfd, NULL, NULL, SOCK_CLOEXEC);
			int slot = -1;
			for (int j = 0; fd >= 0 && j < MAX_CLIENTS && slot < 0; j++)
				if (!clients[j])
					slot = j;
			struct client *c = slot >= 0 ? calloc(1, sizeof *c) : NULL;
			if (c) {
				c->fd = fd;
				clients[slot] = c;
			} else if (fd >= 0) {
				close(fd);
			}
		}
	}
	for (int j = 0; j < MAX_CLIENTS; j++) {
		if (clients[j]) {
			close(clients[j]->fd);
			free(clients[j]);
		}
	}
	close(lfd);
	unlink(path);
	kario_hal_close(b.hal);
	return 0;
}
