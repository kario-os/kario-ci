#ifndef KARIO_HAL_FAKERADIO_H
#define KARIO_HAL_FAKERADIO_H

/* A vendor's radio HAL standing in on the HAL host's binder for the
   emulator's tests (halfakeradio.c): what telephonyd/test/fake_radio.py
   plays on the relay's socket, played behind the relay. The radio starts
   off; on, it is registered at home on LTE with Kario Mobile at -95 dBm.
   The other end answers a dialled call (fakeradio_progress), and the
   control socket rings and hangs up (fakeradio_control). What it sends on
   binder goes through ops, which the tests record. */

#include "json.h"
#include "radio.h"

#define FAKERADIO_CALLS 4
#define FAKERADIO_NUMBER 64
#define FAKERADIO_DIALLED 8

struct fakeradio_ops {
	/* Sends code to service's Response (RADIO_RESPONSE) or Indication
	   (RADIO_INDICATION) object: 0, or -1 when it has none or it failed. */
	int (*send)(void *ctx, int service, int kind, uint32_t code, const uint8_t *parcel, size_t len);
	void (*log)(void *ctx, const char *msg);
};

struct fakeradio_call {
	int index, state, mt;
	char number[FAKERADIO_NUMBER];
};

struct fakeradio {
	const struct fakeradio_ops *ops;
	void *ctx;
	int radio;
	struct fakeradio_call calls[FAKERADIO_CALLS];
	int ncalls, next_index, cause;
	/* What it was given and told, for the control socket's "state". */
	unsigned attached[RADIO_SERVICES];
	int32_t version[RADIO_SERVICES][2]; /* the callbacks', Response and Indication: 0 not told */
	int hash_ok[RADIO_SERVICES][2];
	char dialled[FAKERADIO_DIALLED][FAKERADIO_NUMBER];
	int ndialled;
	unsigned answered, hung_up, rejected;
};

void fakeradio_init(struct fakeradio *f, const struct fakeradio_ops *ops, void *ctx);
/* service's setResponseFunctions: the modem's says it is connected. */
void fakeradio_attached(struct fakeradio *f, int service);
/* What service's Response (which 0) or Indication (1) object said its
   version and hash were (version -1: it did not answer). */
void fakeradio_callback(struct fakeradio *f, int service, int which, int32_t version, const char *hash);
/* A call telephonyd made through the relay. */
void fakeradio_request(struct fakeradio *f, int service, uint32_t code, const uint8_t *parcel, size_t len);
/* Whether a dialled call is not answered yet. */
int fakeradio_dialling(const struct fakeradio *f);
/* The other end of dialled calls: they alert, then are answered. */
void fakeradio_progress(struct fakeradio *f);
/* The control socket's line (wire/rpc.go's JSON):
     "state"              -> {"radio","attached","callbacks","calls","dialled","answered","hung_up","rejected","cause"}
     "ring" {"number": N} -> {"index"}  (a call comes in from N)
     "hangup"             -> {"ended"}  (the other end hangs up) */
void fakeradio_control(struct fakeradio *f, const char *line, struct jbuf *out);

#endif
