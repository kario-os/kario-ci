#ifndef KARIO_HAL_RELAY_H
#define KARIO_HAL_RELAY_H

/* The radio relay's side towards telephonyd: radio.h's messages on one
   SOCK_SEQPACKET connection at a time, from one user. What it does on
   binder (halradio.c) goes through ops, which the tests record. */

#include "radio.h"

#include <sys/types.h>

struct relay_ops {
	/* Gives service the callbacks of generation (setResponseFunctions):
	   0, or -1 when it could not (the service is gone). */
	int (*attach)(void *ctx, int service, unsigned generation);
	/* telephonyd's call on service: 0, or -1 when it did not go. */
	int (*call)(void *ctx, int service, uint32_t code, const uint8_t *parcel, size_t len);
	/* The callbacks of generation are telephonyd's no more. */
	void (*detach)(void *ctx, unsigned generation);
	/* The relay closed telephonyd's connection. */
	void (*closed)(void *ctx);
	void (*log)(void *ctx, const char *msg);
};

struct relay {
	const struct relay_ops *ops;
	void *ctx;
	uid_t peer;
	int32_t version[RADIO_SERVICES]; /* 0: not there */
	int32_t sent[RADIO_SERVICES];    /* what the last up said */
	int settled;
	int fd;
	int up;
	unsigned generation;
	uint8_t buf[RADIO_MAX_MESSAGE + 1];
};

void relay_init(struct relay *r, const struct relay_ops *ops, void *ctx, uid_t peer);
/* A connection to the relay's socket: 0, it is telephonyd's (the one
   before closed); -1, refused and closed. */
int relay_accept(struct relay *r, int fd);
/* telephonyd's connection is readable: 0, or -1 when it ended or sent
   what is no call (it is closed). */
int relay_readable(struct relay *r);
/* service answers at version (it came) or is gone (0). */
void relay_service(struct relay *r, int service, int32_t version);
/* No more services are coming for a while: telephonyd is told of those
   there when modem, network and voice are; without this only all six. */
void relay_settle(struct relay *r);
/* What a service sent on a callback of generation, for telephonyd. */
void relay_send(struct relay *r, unsigned generation, int kind, int service, uint32_t code, const uint8_t *parcel,
		size_t len);
void relay_close(struct relay *r);

#endif
