/* phone-hal-bridge [--device D] [--socket S]: the fake HAL service
   (echo.h) to Kario's Go programs, which do not link C, over the
   services' wire RPC (wire/rpc.go: one JSON object a line):
     "state"            -> {"name","up","arrivals","deaths"}
     "echo" {"text": T} -> {"text","pid"}  (pid: the serving process) */
#define _GNU_SOURCE
#include "echo.h"
#include "json.h"
#include "kario_hal.h"

#include <errno.h>
#include <poll.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <unistd.h>

#define DEFAULT_SOCKET "/run/phone/hal-bridge.sock"
#define MAX_CLIENTS 16
#define MAX_LINE 4096
#define MAX_TEXT 1024

struct client {
	int fd;
	char buf[MAX_LINE];
	size_t len;
};

static volatile sig_atomic_t stop;

static void on_signal(int sig)
{
	(void)sig;
	stop = 1;
}

static void on_event(kario_hal *hal, int event, void *data)
{
	(void)hal;
	(void)data;
	fprintf(stderr, "phone-hal-bridge: %s %s\n", ECHO_NAME, event == KARIO_HAL_UP ? "up" : "down");
}

struct echo {
	const char *text;
	char *got;
	gint32 pid;
};

static void write_text(GBinderWriter *w, void *data)
{
	gbinder_writer_append_string16(w, ((struct echo *)data)->text);
}

static int read_text(GBinderReader *r, void *data)
{
	struct echo *e = data;
	e->got = gbinder_reader_read_string16(r);
	return e->got ? 0 : -1;
}

static int read_pid(GBinderReader *r, void *data)
{
	return gbinder_reader_read_int32(r, &((struct echo *)data)->pid) ? 0 : -1;
}

static const char *call_error(int ret)
{
	switch (ret) {
	case -ENOTCONN: return "not registered (down)";
	case -EIO: return "transaction failed";
	case -EPROTO: return "malformed reply";
	case -EREMOTEIO: return "the service raised an exception";
	default: return strerror(-ret);
	}
}

static void handle(kario_hal *hal, const char *line, struct jbuf *out)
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
		kario_hal_status(hal, &st);
		jbuf_printf(out, "\"ok\":true,\"result\":{\"name\":\"%s\",\"up\":%s,\"arrivals\":%u,\"deaths\":%u}}\n",
			    ECHO_NAME, st.up ? "true" : "false", st.arrivals, st.deaths);
		return;
	}
	if (!strcmp(method, "echo")) {
		char text[MAX_TEXT];
		const char *params = json_find(line, "params");
		const char *t = params ? json_find(params, "text") : NULL;
		if (!t || json_string(t, text, sizeof text) < 0 || !g_utf8_validate(text, -1, NULL)) {
			jbuf_printf(out, "\"err\":\"echo: params {\\\"text\\\": a string of at most %d bytes}\"}\n",
				    MAX_TEXT - 1);
			return;
		}
		struct echo e = {text, NULL, 0};
		int ret = kario_hal_call(hal, ECHO_ECHO, write_text, read_text, &e);
		if (!ret)
			ret = kario_hal_call(hal, ECHO_PID, NULL, read_pid, &e);
		if (ret) {
			jbuf_printf(out, "\"err\":\"%s: %s\"}\n", ECHO_NAME, call_error(ret));
		} else {
			jbuf_printf(out, "\"ok\":true,\"result\":{\"text\":");
			jbuf_put_string(out, e.got);
			jbuf_printf(out, ",\"pid\":%d}}\n", (int)e.pid);
		}
		g_free(e.got);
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
static int serve(kario_hal *hal, struct client *c)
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
		handle(hal, line, &out);
		int bad = out.failed || write_all(c->fd, out.data, out.len) < 0;
		jbuf_free(&out);
		if (bad)
			return -1;
		line = nl + 1;
	}
	c->len -= (size_t)(line - c->buf);
	memmove(c->buf, line, c->len);
	if (c->len == sizeof c->buf - 1) {
		fprintf(stderr, "phone-hal-bridge: dropping a client: a line over %d bytes\n", MAX_LINE - 1);
		return -1;
	}
	return 0;
}

static int listen_on(const char *path)
{
	struct sockaddr_un addr = {.sun_family = AF_UNIX};
	if (strlen(path) >= sizeof addr.sun_path) {
		fprintf(stderr, "phone-hal-bridge: %s: path too long\n", path);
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
		fprintf(stderr, "phone-hal-bridge: %s: %s\n", path, strerror(errno));
		close(fd);
		return -1;
	}
	return fd;
}

int main(int argc, char **argv)
{
	const char *device = HAL_DEVICE, *path = DEFAULT_SOCKET;
	for (int i = 1; i < argc; i++) {
		if (!strcmp(argv[i], "--device") && i + 1 < argc) {
			device = argv[++i];
		} else if (!strcmp(argv[i], "--socket") && i + 1 < argc) {
			path = argv[++i];
		} else {
			fprintf(stderr, "usage: phone-hal-bridge [--device %s] [--socket %s]\n", HAL_DEVICE,
				DEFAULT_SOCKET);
			return 2;
		}
	}
	struct sigaction sa = {.sa_handler = on_signal};
	sigaction(SIGTERM, &sa, NULL);
	sigaction(SIGINT, &sa, NULL);
	signal(SIGPIPE, SIG_IGN);

	int lfd = listen_on(path);
	if (lfd < 0)
		return 1;
	kario_hal *hal = kario_hal_open(device, ECHO_NAME, ECHO_IFACE, on_event, NULL);
	if (!hal)
		return 1;
	fprintf(stderr, "phone-hal-bridge: %s on %s, serving %s\n", ECHO_NAME, device, path);

	struct client *clients[MAX_CLIENTS] = {0};
	while (!stop) {
		struct pollfd fds[MAX_CLIENTS + 1];
		struct client *who[MAX_CLIENTS + 1];
		nfds_t n = 0;
		fds[n] = (struct pollfd){.fd = lfd, .events = POLLIN};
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
		for (nfds_t i = 1; i < n; i++) {
			if (!fds[i].revents || serve(hal, who[i]) == 0)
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
	kario_hal_close(hal);
	return 0;
}
