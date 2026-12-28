#define _GNU_SOURCE
#include "sensorhub.h"

#include <errno.h>
#include <math.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <unistd.h>

int hub_listen(const char *path)
{
	struct sockaddr_un addr = {.sun_family = AF_UNIX};
	if (strlen(path) >= sizeof addr.sun_path) {
		errno = ENAMETOOLONG;
		return -1;
	}
	strcpy(addr.sun_path, path);
	int fd = socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0);
	if (fd < 0)
		return -1;
	unlink(path);
	/* bind makes a socket 0777 less the umask. */
	mode_t old = umask(0117);
	int ok = bind(fd, (struct sockaddr *)&addr, sizeof addr) == 0 && listen(fd, 8) == 0;
	int err = errno;
	umask(old);
	if (!ok) {
		close(fd);
		errno = err;
		return -1;
	}
	return fd;
}

void hub_init(struct hub *h, const struct hub_ops *ops, void *hal)
{
	memset(h, 0, sizeof *h);
	h->ops = ops;
	h->hal = hal;
}

/* The protocol's type and unit of a SensorType, or NULL. */
static const char *kario_type(int32_t type, const char **unit)
{
	switch (type) {
	case SENSOR_TYPE_LIGHT:
		*unit = "lux";
		return "light";
	case SENSOR_TYPE_PROXIMITY:
		*unit = "cm";
		return "proximity";
	}
	return NULL;
}

static int named(const struct hub *h, const char *name)
{
	for (int i = 0; i < h->nsensors; i++)
		if (!strcmp(h->sensors[i].name, name))
			return i;
	return -1;
}

static void list(struct hub *h, const struct sensor_info *s)
{
	const char *unit, *type = kario_type(s->type, &unit);
	if (!type || h->nsensors == HUB_MAX_SENSORS)
		return;
	struct hub_sensor *k = &h->sensors[h->nsensors];
	const char *name = s->name[0] ? s->name : type;
	memset(k, 0, sizeof *k);
	k->info = *s;
	k->type = type;
	k->unit = unit;
	snprintf(k->name, sizeof k->name, "%s", name);
	if (named(h, k->name) >= 0)
		snprintf(k->name, sizeof k->name, "%s #%d", name, (int)s->handle);
	if (named(h, k->name) < 0)
		h->nsensors++;
}

void hub_up(struct hub *h, const struct sensor_info *infos, int n)
{
	h->nall = n < HUB_MAX_ALL ? n : HUB_MAX_ALL;
	memcpy(h->all, infos, (size_t)h->nall * sizeof *infos);
	h->nsensors = 0;
	for (int wake = 0; wake < 2; wake++)
		for (int i = 0; i < h->nall; i++)
			if (((h->all[i].flags & SENSOR_FLAG_WAKE_UP) != 0) == wake)
				list(h, &h->all[i]);
	h->up = 1;
}

void hub_down(struct hub *h)
{
	for (int i = 0; i < HUB_MAX_CLIENTS; i++) {
		if (h->clients[i]) {
			close(h->clients[i]->fd);
			free(h->clients[i]);
			h->clients[i] = NULL;
		}
	}
	h->up = 0;
	h->nsensors = h->nall = 0;
}

int hub_add(struct hub *h, int fd)
{
	for (int i = 0; i < HUB_MAX_CLIENTS; i++) {
		if (h->clients[i])
			continue;
		struct hub_client *c = calloc(1, sizeof *c);
		if (!c)
			break;
		c->fd = fd;
		h->clients[i] = c;
		return 0;
	}
	close(fd);
	return -1;
}

/* All of it, or -1: a client whose socket is full stopped reading, and the
   bridge does not wait for it. */
static int send_all(int fd, const char *p, size_t n)
{
	while (n) {
		ssize_t k = send(fd, p, n, MSG_NOSIGNAL | MSG_DONTWAIT);
		if (k < 0 && errno == EINTR)
			continue;
		if (k <= 0)
			return -1;
		p += k;
		n -= (size_t)k;
	}
	return 0;
}

/* Makes the HAL run sensor i as its clients ask: at the shortest period
   any of them started it with, or not at all. 0, or the failed call's. */
static int apply(struct hub *h, int i)
{
	struct hub_sensor *s = &h->sensors[i];
	int64_t want = 0;
	for (int j = 0; j < HUB_MAX_CLIENTS; j++) {
		const struct hub_client *c = h->clients[j];
		if (c && c->period_ns[i] && (!want || c->period_ns[i] < want))
			want = c->period_ns[i];
	}
	if (want == s->period_ns)
		return 0;
	if (!want) {
		s->period_ns = 0;
		return h->ops->activate(h->hal, s->info.handle, 0);
	}
	/* Delivered at once (no batching): the Shell wants the reading now. */
	int ret = h->ops->batch(h->hal, s->info.handle, want);
	if (!ret && !s->period_ns)
		ret = h->ops->activate(h->hal, s->info.handle, 1);
	if (!ret)
		s->period_ns = want;
	return ret;
}

static int64_t period_of(const struct hub_sensor *s, double rate)
{
	double ns = 1e9 / rate;
	int64_t p = ns > 1e18 ? (int64_t)1e18 : ns < 1 ? 1 : (int64_t)ns;
	int64_t min = (int64_t)s->info.min_delay_us * 1000, max = (int64_t)s->info.max_delay_us * 1000;
	if (min > 0 && p < min)
		p = min;
	if (max > 0 && p > max)
		p = max;
	return p;
}

static double num(float f)
{
	return isfinite(f) ? f : 0;
}

static void fail(struct jbuf *out, const char *fmt, ...) __attribute__((format(printf, 2, 3)));
static void fail(struct jbuf *out, const char *fmt, ...)
{
	char msg[256];
	va_list ap;
	va_start(ap, fmt);
	vsnprintf(msg, sizeof msg, fmt, ap);
	va_end(ap);
	jbuf_printf(out, "\"err\":");
	jbuf_put_string(out, msg);
	jbuf_printf(out, "}\n");
}

static void list_answer(struct hub *h, struct jbuf *out)
{
	jbuf_printf(out, "\"ok\":true,\"result\":{\"sensors\":[");
	for (int i = 0; i < h->nsensors; i++) {
		const struct hub_sensor *s = &h->sensors[i];
		jbuf_printf(out, "%s{\"name\":", i ? "," : "");
		jbuf_put_string(out, s->name);
		jbuf_printf(out, ",\"type\":\"%s\",\"unit\":\"%s\",\"min\":0,\"max\":%.9g,\"resolution\":%.9g", s->type,
			    s->unit, num(s->info.max_range), num(s->info.resolution));
		if (s->info.min_delay_us > 0)
			jbuf_printf(out, ",\"rate_max_hz\":%.9g", 1e6 / s->info.min_delay_us);
		jbuf_printf(out, "}");
	}
	jbuf_printf(out, "]}}\n");
}

void hub_request(struct hub *h, struct hub_client *c, const char *line, struct jbuf *out)
{
	long long id = 0;
	char method[32], name[SENSOR_NAME_MAX + 16];
	const char *v = json_find(line, "id");
	if (v)
		json_int(v, &id);
	jbuf_printf(out, "{\"id\":%lld,", id);
	v = json_find(line, "method");
	if (!v || json_string(v, method, sizeof method) < 0) {
		fail(out, "no method");
		return;
	}
	if (!strcmp(method, "subscribe")) {
		c->subscribed = 1;
		jbuf_printf(out, "\"ok\":true,\"result\":{\"ok\":true}}\n");
		return;
	}
	if (!strcmp(method, "list")) {
		list_answer(h, out);
		return;
	}
	int start = !strcmp(method, "start");
	if (!start && strcmp(method, "stop")) {
		fail(out, "unknown method %s", method);
		return;
	}
	const char *params = json_find(line, "params");
	const char *n = params ? json_find(params, "name") : NULL;
	const char *r = params ? json_find(params, "rate_hz") : NULL;
	double rate = HUB_DEFAULT_RATE;
	if (!n || json_string(n, name, sizeof name) < 0) {
		fail(out, "%s: params {\"name\": a listed sensor's}", method);
		return;
	}
	int i = named(h, name);
	if (i < 0) {
		fail(out, "%s: no sensor %s", method, name);
		return;
	}
	if (start && r && (json_number(r, &rate) < 0 || !(rate >= 0) || isinf(rate))) {
		fail(out, "start: rate_hz is readings a second, at least 0");
		return;
	}
	if (rate == 0)
		rate = HUB_DEFAULT_RATE;
	struct hub_sensor *s = &h->sensors[i];
	int64_t before = c->period_ns[i];
	c->period_ns[i] = start ? period_of(s, rate) : 0;
	int ret = apply(h, i);
	if (ret && start) {
		c->period_ns[i] = before;
		apply(h, i);
	}
	if (ret)
		fail(out, "%s %s: the sensors HAL: %s", method, s->name, h->ops->error(ret));
	else
		jbuf_printf(out, "\"ok\":true,\"result\":{}}\n");
}

void hub_drop(struct hub *h, struct hub_client *c)
{
	int slot;
	for (slot = 0; slot < HUB_MAX_CLIENTS && h->clients[slot] != c; slot++)
		;
	if (slot == HUB_MAX_CLIENTS)
		return;
	h->clients[slot] = NULL;
	for (int i = 0; i < h->nsensors; i++) {
		if (!c->period_ns[i])
			continue;
		int ret = apply(h, i);
		if (ret)
			fprintf(stderr, "phone-hal-sensors: stopping %s: %s\n", h->sensors[i].name, h->ops->error(ret));
	}
	close(c->fd);
	free(c);
}

int hub_serve(struct hub *h, struct hub_client *c)
{
	ssize_t n = recv(c->fd, c->buf + c->len, sizeof c->buf - 1 - c->len, MSG_DONTWAIT);
	if (n < 0 && (errno == EINTR || errno == EAGAIN))
		return 0;
	if (n <= 0) {
		hub_drop(h, c);
		return -1;
	}
	c->len += (size_t)n;
	c->buf[c->len] = 0;
	char *line = c->buf, *nl;
	while ((nl = strchr(line, '\n'))) {
		struct jbuf out = {0};
		*nl = 0;
		hub_request(h, c, line, &out);
		int bad = out.failed || send_all(c->fd, out.data, out.len) < 0;
		jbuf_free(&out);
		if (bad) {
			hub_drop(h, c);
			return -1;
		}
		line = nl + 1;
	}
	c->len -= (size_t)(line - c->buf);
	memmove(c->buf, line, c->len);
	if (c->len == sizeof c->buf - 1) {
		fprintf(stderr, "phone-hal-sensors: dropping a client: a line over %d bytes\n", HUB_MAX_LINE - 1);
		hub_drop(h, c);
		return -1;
	}
	return 0;
}

static int wakes(const struct hub *h, int32_t handle)
{
	for (int i = 0; i < h->nall; i++)
		if (h->all[i].handle == handle)
			return (h->all[i].flags & SENSOR_FLAG_WAKE_UP) != 0;
	return 0;
}

int hub_events(struct hub *h, const struct sensor_event *ev, int n)
{
	int woke = 0;
	for (int k = 0; k < n; k++) {
		const struct sensor_event *e = &ev[k];
		int i;
		woke += wakes(h, e->handle);
		for (i = 0; i < h->nsensors && h->sensors[i].info.handle != e->handle; i++)
			;
		/* A reading of a sensor stopped meanwhile is stale. */
		if (i == h->nsensors || !h->sensors[i].period_ns || e->tag != SENSORS_PAYLOAD_SCALAR ||
		    !isfinite(e->value[0]))
			continue;
		struct jbuf line = {0};
		jbuf_printf(&line, "{\"event\":\"sample\",\"name\":");
		jbuf_put_string(&line, h->sensors[i].name);
		jbuf_printf(&line, ",\"values\":[%.9g],\"time_ns\":%lld}\n", (double)e->value[0], (long long)e->timestamp);
		for (int j = 0; j < HUB_MAX_CLIENTS && !line.failed; j++) {
			struct hub_client *c = h->clients[j];
			if (c && c->subscribed && send_all(c->fd, line.data, line.len) < 0)
				hub_drop(h, c);
		}
		jbuf_free(&line);
	}
	return woke;
}
