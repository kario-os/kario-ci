#ifndef KARIO_HAL_FAKEAUDIO_H
#define KARIO_HAL_FAKEAUDIO_H

/* A fake vendor audio HAL module (IModule, ITelephony; audiohal.h): the
   tests' in process (audiohal_test.c), phone-hal-fake-audio's on the HAL
   host's binder (halfakeaudio.c). It reads each request to its last byte
   and refuses what AIDL's version 1 would not take; applies a port config
   only at 48 kHz, suggesting that otherwise; routes Telephony Rx to an
   output and a microphone to Telephony Tx, nothing else; and logs each
   call. */

#include "audiohal.h"
#include "parcel.h"

#include <stddef.h>
#include <stdint.h>

#define FAKEAUDIO_MAX 16

struct fakeaudio_port {
	int32_t id;
	const char *name;
	int32_t type; /* an AudioDeviceType; 0: a mix port */
	const char *conn;
	int profiles; /* 0: a template for an external device */
};

/* A phone's: a mix port, Telephony Rx and Tx, the built-in microphone, the
   earpiece, the speaker, the jack's wired headset and its microphone
   (static ports), and a USB template. */
extern const struct fakeaudio_port fakeaudio_phone[];
extern const int fakeaudio_nphone;

struct fakeaudio {
	const struct fakeaudio_port *ports;
	int nports;
	int telephony;     /* it has an ITelephony */
	int never_applies; /* applies no config, not even its own suggestion */
	uint32_t fail;     /* an IModule code that raises an exception */
	struct {
		int32_t id, port;
	} cfg[FAKEAUDIO_MAX];
	int ncfg;
	struct {
		int32_t id, source, sink;
	} patch[FAKEAUDIO_MAX];
	int npatch;
	int32_t next_cfg, next_patch;
	int mode, tel_mode, muted;
	float volume; /* below 0: never set */
	/* What it was asked, each call's line ended by ';'. */
	char log[4096];
	size_t len;
	struct parcel last[2][32]; /* the last request of each code, by target */
};

void fakeaudio_init(struct fakeaudio *f, const struct fakeaudio_port *ports, int n);
/* A new process of the module: nothing of the old one's; ids go on. */
void fakeaudio_restart(struct fakeaudio *f);
void fakeaudio_free(struct fakeaudio *f);
/* audio_hal_ops' call, ctx a struct fakeaudio: -EIO for a malformed
   request, -EREMOTEIO for one it refuses, -ENOENT for ITelephony when it
   has none, -ENOSYS for a code it does not serve. */
int fakeaudio_call(void *ctx, enum audio_target to, uint32_t code, const struct parcel *req, struct parcel *reply);

const struct fakeaudio_port *fakeaudio_port_by_id(const struct fakeaudio *f, int32_t id);
/* getAudioPorts' reply; a device port's config as the module suggests it
   (id 0) or applies it. */
void fakeaudio_put_ports(const struct fakeaudio *f, struct parcel *p);
void fakeaudio_put_config(struct parcel *p, int32_t id, const struct fakeaudio_port *fp);

/* What it holds of a call, in one line: the modes, the patches by their
   ports' names in the order of their ids, how many port configs, the
   microphone's mute, then the voice volume (last, "unset" before any). */
void fakeaudio_route(const struct fakeaudio *f, char *buf, size_t n);

#endif
