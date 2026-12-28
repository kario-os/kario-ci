#ifndef KARIO_HAL_RADIO_H
#define KARIO_HAL_RADIO_H

/* Android's radio HAL as Android 13 vendors serve it: the stable AIDL
   android.hardware.radio.modem, .network, .voice, .messaging, .sim and
   .data, each an IRadio<Name> service of the SIM slot slot1 calling back
   IRadio<Name>Response and IRadio<Name>Indication objects; and what the
   radio relay (halradio.c) sends telephonyd of it and takes from it
   (telephonyd/src/radio.hpp). Codes are those of the frozen version 1
   (aidl_api/android.hardware.radio.<name>/1), which versions 2 and 3
   keep; a parcel is a transaction's arguments without the interface
   token. */

#include <stddef.h>
#include <stdint.h>

enum radio_service { RADIO_MODEM, RADIO_NETWORK, RADIO_VOICE, RADIO_MESSAGING, RADIO_SIM, RADIO_DATA, RADIO_SERVICES };

/* A message on the relay's socket (SOCK_SEQPACKET): u8 kind, u8 service,
   u16 0, u32 code (little-endian), the parcel. RADIO_UP's parcel is six
   int32, the services' versions by enum radio_service (0: not there). */
enum radio_kind { RADIO_CALL = 1, RADIO_RESPONSE = 2, RADIO_INDICATION = 3, RADIO_UP = 4, RADIO_DOWN = 5 };
#define RADIO_HEADER 8
#define RADIO_MAX_MESSAGE (64 * 1024)

#define RADIO_INSTANCE "slot1"
/* What the relay says of its callbacks: it passes parcels on unread, so
   they are version 1's whatever the services are. */
#define RADIO_CALLBACK_VERSION 1

struct radio_package {
	const char *name;
	const char *iface, *response, *indication;
	const char *service; /* iface/slot1 */
	uint32_t set_response_functions;
	uint32_t response_acknowledgement;
	/* Version 1's hash (the last line of its .hash, as AOSP's build
	   compiles it in); the callbacks' is their package's. */
	const char *hash;
};

extern const struct radio_package radio_packages[RADIO_SERVICES];

/* The calls and callbacks the fake radio (fakeradio.c) serves, as
   telephonyd makes and takes them. */
#define RADIO_MODEM_SET_RADIO_POWER 16
#define RADIO_MODEM_SET_RADIO_POWER_RESPONSE 16
#define RADIO_MODEM_RADIO_STATE_CHANGED 4
#define RADIO_MODEM_RIL_CONNECTED 5

#define RADIO_NETWORK_GET_DATA_REGISTRATION_STATE 7
#define RADIO_NETWORK_GET_OPERATOR 10
#define RADIO_NETWORK_GET_SIGNAL_STRENGTH 11
#define RADIO_NETWORK_GET_VOICE_REGISTRATION_STATE 14
#define RADIO_NETWORK_GET_DATA_REGISTRATION_STATE_RESPONSE 8
#define RADIO_NETWORK_GET_OPERATOR_RESPONSE 11
#define RADIO_NETWORK_GET_SIGNAL_STRENGTH_RESPONSE 12
#define RADIO_NETWORK_GET_VOICE_REGISTRATION_STATE_RESPONSE 15
#define RADIO_NETWORK_CURRENT_SIGNAL_STRENGTH 6
#define RADIO_NETWORK_NETWORK_STATE_CHANGED 9

#define RADIO_VOICE_ACCEPT_CALL 1
#define RADIO_VOICE_DIAL 4
#define RADIO_VOICE_EMERGENCY_DIAL 5
#define RADIO_VOICE_GET_CURRENT_CALLS 12
#define RADIO_VOICE_GET_LAST_CALL_FAIL_CAUSE 13
#define RADIO_VOICE_HANGUP 18
#define RADIO_VOICE_REJECT_CALL 22
#define RADIO_VOICE_ACCEPT_CALL_RESPONSE 1
#define RADIO_VOICE_DIAL_RESPONSE 5
#define RADIO_VOICE_EMERGENCY_DIAL_RESPONSE 6
#define RADIO_VOICE_GET_CURRENT_CALLS_RESPONSE 13
#define RADIO_VOICE_GET_LAST_CALL_FAIL_CAUSE_RESPONSE 14
#define RADIO_VOICE_HANGUP_CONNECTION_RESPONSE 19
#define RADIO_VOICE_REJECT_CALL_RESPONSE 23
#define RADIO_VOICE_CALL_RING 1
#define RADIO_VOICE_CALL_STATE_CHANGED 2

/* An AIDL parcel's bytes as Android's Parcel lays them out: int32 and
   boolean in 4 bytes, a String as its UTF-16 length, the units and a 0
   padded to 4 (-1: null), a parcelable as 1 (not null) and its size from
   that field on, a union as 1, its tag and the value. */
struct radio_writer {
	uint8_t *data;
	size_t size, cap;
	int failed;
};

void radio_writer_free(struct radio_writer *w);
void radio_put_i32(struct radio_writer *w, int32_t v);
void radio_put_bool(struct radio_writer *w, int v);
/* utf8 NULL: a null String. */
void radio_put_string(struct radio_writer *w, const char *utf8);
/* Starts a parcelable: where its size goes, for radio_end. */
size_t radio_begin(struct radio_writer *w);
void radio_end(struct radio_writer *w, size_t at);

struct radio_reader {
	const uint8_t *data;
	size_t size, pos;
	int bad;
};

void radio_reader_init(struct radio_reader *r, const void *data, size_t size);
/* Each leaves bad set (and returns 0 or nothing) when the parcel does not
   hold what it reads. */
int32_t radio_get_i32(struct radio_reader *r);
int radio_get_bool(struct radio_reader *r);
/* A String as UTF-8 into out (cap bytes with its 0): 0, or 1 when null. */
int radio_get_string(struct radio_reader *r, char *out, size_t cap);
/* Enters a non-null parcelable: where it ends, for radio_leave. */
size_t radio_enter(struct radio_reader *r);
/* Skips what a parcelable has past the fields read (a newer version's). */
void radio_leave(struct radio_reader *r, size_t end);
/* All read, nothing left over, nothing amiss. */
int radio_reader_done(const struct radio_reader *r);

#endif
