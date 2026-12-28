#define _GNU_SOURCE
#include "aidl.h"
#include "relay.h"

#include <errno.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/uio.h>
#include <unistd.h>

static void logf_(struct relay *r, const char *fmt, ...) __attribute__((format(printf, 2, 3)));

static void logf_(struct relay *r, const char *fmt, ...)
{
	char msg[256];
	va_list ap;
	va_start(ap, fmt);
	vsnprintf(msg, sizeof msg, fmt, ap);
	va_end(ap);
	r->ops->log(r->ctx, msg);
}

void relay_init(struct relay *r, const struct relay_ops *ops, void *ctx, uid_t peer)
{
	memset(r, 0, sizeof *r);
	r->ops = ops;
	r->ctx = ctx;
	r->peer = peer;
	r->fd = -1;
}

static int required(const struct relay *r)
{
	return r->version[RADIO_MODEM] && r->version[RADIO_NETWORK] && r->version[RADIO_VOICE];
}

static int all(const struct relay *r)
{
	for (int s = 0; s < RADIO_SERVICES; s++)
		if (!r->version[s])
			return 0;
	return 1;
}

void relay_close(struct relay *r)
{
	if (r->fd < 0)
		return;
	close(r->fd);
	r->fd = -1;
	r->up = 0;
	memset(r->sent, 0, sizeof r->sent);
	r->ops->detach(r->ctx, r->generation);
	r->ops->closed(r->ctx);
}

static int send_msg(struct relay *r, int kind, int service, uint32_t code, const uint8_t *parcel, size_t len)
{
	uint8_t head[RADIO_HEADER] = {(uint8_t)kind, (uint8_t)service, 0, 0, (uint8_t)code, (uint8_t)(code >> 8),
				      (uint8_t)(code >> 16), (uint8_t)(code >> 24)};
	struct iovec iov[2] = {{head, sizeof head}, {(void *)parcel, len}};
	struct msghdr m = {.msg_iov = iov, .msg_iovlen = len ? 2 : 1};
	ssize_t n;
	do
		n = sendmsg(r->fd, &m, MSG_DONTWAIT | MSG_NOSIGNAL);
	while (n < 0 && errno == EINTR);
	if (n == (ssize_t)(sizeof head + len))
		return 0;
	if (n < 0 && (errno == EAGAIN || errno == EWOULDBLOCK))
		logf_(r, "closing telephonyd's connection: it reads nothing");
	else
		logf_(r, "closing telephonyd's connection: %s", n < 0 ? strerror(errno) : "a short send");
	relay_close(r);
	return -1;
}

static void send_down(struct relay *r, int service)
{
	logf_(r, "%s died: down", radio_packages[service].service);
	if (send_msg(r, RADIO_DOWN, service, 0, NULL, 0) == 0)
		r->up = 0;
}

static void try_up(struct relay *r)
{
	if (r->fd < 0 || !required(r) || !(r->settled || all(r)))
		return;
	if (r->up && !memcmp(r->version, r->sent, sizeof r->sent))
		return;
	unsigned gen = ++r->generation;
	for (int s = 0; s < RADIO_SERVICES && r->fd >= 0; s++) {
		if (!r->version[s] || r->ops->attach(r->ctx, s, gen) == 0)
			continue;
		logf_(r, "%s: gone before it took the callbacks", radio_packages[s].service);
		r->version[s] = 0;
		if (r->up && r->sent[s])
			send_down(r, s);
	}
	if (r->fd < 0)
		return;
	if (!required(r)) {
		r->ops->detach(r->ctx, gen);
		return;
	}
	uint8_t p[4 * RADIO_SERVICES];
	char said[128];
	size_t len = 0;
	for (int s = 0; s < RADIO_SERVICES; s++) {
		uint32_t v = (uint32_t)r->version[s];
		for (int i = 0; i < 4; i++)
			p[4 * s + i] = (uint8_t)(v >> (8 * i));
		int n = snprintf(said + len, sizeof said - len, "%s%s %d", s ? ", " : "", radio_packages[s].name,
				 (int)r->version[s]);
		if (n > 0 && (size_t)n < sizeof said - len)
			len += (size_t)n;
	}
	if (send_msg(r, RADIO_UP, 0, 0, p, sizeof p) < 0)
		return;
	logf_(r, "up: %s", said);
	r->up = 1;
	memcpy(r->sent, r->version, sizeof r->sent);
}

int relay_accept(struct relay *r, int fd)
{
	struct ucred cred;
	socklen_t len = sizeof cred;
	if (getsockopt(fd, SOL_SOCKET, SO_PEERCRED, &cred, &len) < 0) {
		logf_(r, "refusing a connection: %s", strerror(errno));
		close(fd);
		return -1;
	}
	if (cred.uid != r->peer) {
		logf_(r, "refusing a connection from user %u (process %d): only user %u's is taken", (unsigned)cred.uid,
		      (int)cred.pid, (unsigned)r->peer);
		close(fd);
		return -1;
	}
	if (r->fd >= 0) {
		logf_(r, "telephonyd connected again: closing the connection before");
		relay_close(r);
	}
	r->fd = fd;
	logf_(r, "telephonyd connected (process %d)", (int)cred.pid);
	try_up(r);
	return r->fd == fd ? 0 : -1;
}

/* Why msg (n bytes) is no call of telephonyd's, or NULL. */
static const char *malformed(const uint8_t *msg, ssize_t n, char *why, size_t cap)
{
	if (n > RADIO_MAX_MESSAGE) {
		snprintf(why, cap, "a message of %zd bytes", n);
	} else if (n < RADIO_HEADER) {
		snprintf(why, cap, "a message shorter than its header");
	} else if (msg[0] != RADIO_CALL) {
		snprintf(why, cap, "a message of kind %d", msg[0]);
	} else if (msg[1] >= RADIO_SERVICES || msg[2] || msg[3]) {
		snprintf(why, cap, "a message for service %d that is not one", msg[1]);
	} else {
		uint32_t code = (uint32_t)msg[4] | (uint32_t)msg[5] << 8 | (uint32_t)msg[6] << 16 |
				(uint32_t)msg[7] << 24;
		if (code && code < AIDL_GET_INTERFACE_HASH)
			return NULL;
		snprintf(why, cap, "a call of code %u", code);
	}
	return why;
}

int relay_readable(struct relay *r)
{
	while (r->fd >= 0) {
		ssize_t n = recv(r->fd, r->buf, sizeof r->buf, MSG_DONTWAIT | MSG_TRUNC);
		if (n < 0 && errno == EINTR)
			continue;
		if (n < 0 && (errno == EAGAIN || errno == EWOULDBLOCK))
			return 0;
		if (n <= 0) {
			logf_(r, "telephonyd's connection ended: %s", n < 0 ? strerror(errno) : "closed");
			relay_close(r);
			return -1;
		}
		char why[96];
		if (malformed(r->buf, n, why, sizeof why)) {
			logf_(r, "closing telephonyd's connection: %s", why);
			relay_close(r);
			return -1;
		}
		int service = r->buf[1];
		uint32_t code = (uint32_t)r->buf[4] | (uint32_t)r->buf[5] << 8 | (uint32_t)r->buf[6] << 16 |
				(uint32_t)r->buf[7] << 24;
		if (!r->up || !r->sent[service]) {
			logf_(r, "dropping call %u on %s: %s", code, radio_packages[service].name,
			      r->up ? "not there" : "not up");
			continue;
		}
		if (r->ops->call(r->ctx, service, code, r->buf + RADIO_HEADER, (size_t)n - RADIO_HEADER) < 0)
			logf_(r, "call %u on %s did not go", code, radio_packages[service].service);
	}
	return -1;
}

void relay_service(struct relay *r, int service, int32_t version)
{
	if (service < 0 || service >= RADIO_SERVICES)
		return;
	int32_t was = r->version[service];
	r->version[service] = version > 0 ? version : 0;
	r->settled = 0;
	if (!r->version[service] && was && r->up && r->sent[service])
		send_down(r, service);
	try_up(r);
}

void relay_settle(struct relay *r)
{
	r->settled = 1;
	try_up(r);
}

void relay_send(struct relay *r, unsigned generation, int kind, int service, uint32_t code, const uint8_t *parcel,
		size_t len)
{
	if (r->fd < 0 || !r->up || generation != r->generation || service < 0 || service >= RADIO_SERVICES ||
	    !r->sent[service])
		return;
	if (len > RADIO_MAX_MESSAGE - RADIO_HEADER) {
		logf_(r, "dropping %s %u of %s: %zu bytes, more than a message holds",
		      kind == RADIO_RESPONSE ? "response" : "indication", code, radio_packages[service].name, len);
		return;
	}
	send_msg(r, kind, service, code, parcel, len);
}
