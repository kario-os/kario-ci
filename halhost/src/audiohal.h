#ifndef KARIO_HAL_AUDIOHAL_H
#define KARIO_HAL_AUDIOHAL_H

/* A cellular call's route through the vendor's audio HAL: Android 14's
   AIDL android.hardware.audio.core, version 1 (IModule, ITelephony), as
   Android's audio framework drives it for a call whose voice goes from
   the modem to the codec in the DSP:

     the mode    ITelephony.switchAudioMode, then IModule.updateAudioMode
     the output  a patch from the Telephony Rx device port to the
                 earpiece's, the speaker's or the wired headset's, and one
                 from the microphone's to Telephony Tx where the module
                 has both (setAudioPortConfig, setAudioPatch)
     mute        IModule.setMicMute
     the volume  ITelephony.setTelecomConfig's voiceVolume

   The calls go through ops, so that the tests run them on a fake module;
   phone-hal-audio's go through libgbinder.

   The module outlives the bridge: a bridge started while it is up takes
   over what an earlier one left of a call (getAudioPortConfigs,
   getAudioPatches) before it sets anything. */

#include "parcel.h"

#include <stddef.h>
#include <stdint.h>

#define AUDIO_MODULE_IFACE "android.hardware.audio.core.IModule"
#define AUDIO_TELEPHONY_IFACE "android.hardware.audio.core.ITelephony"
/* The primary module's instance. */
#define AUDIO_MODULE_NAME AUDIO_MODULE_IFACE "/default"

/* IModule's transaction codes: version 1's methods in order, from 1. */
#define AUDIO_GET_TELEPHONY 2
#define AUDIO_GET_PATCHES 8
#define AUDIO_GET_PORT_CONFIGS 10
#define AUDIO_GET_PORTS 11
#define AUDIO_SET_PATCH 17
#define AUDIO_SET_PORT_CONFIG 18
#define AUDIO_RESET_PATCH 19
#define AUDIO_RESET_PORT_CONFIG 20
#define AUDIO_SET_MIC_MUTE 26
#define AUDIO_UPDATE_MODE 28
/* ITelephony's. */
#define AUDIO_TEL_SWITCH_MODE 2
#define AUDIO_TEL_SET_CONFIG 3

/* android.media.audio.common.AudioMode */
#define AUDIO_MODE_NORMAL 0
#define AUDIO_MODE_IN_CALL 2

/* android.media.audio.common.AudioDeviceType */
#define AUDIO_IN_HEADSET 7
#define AUDIO_IN_MICROPHONE 9
#define AUDIO_IN_TELEPHONY_RX 12
#define AUDIO_OUT_HEADSET 137
#define AUDIO_OUT_SPEAKER 140
#define AUDIO_OUT_SPEAKER_EARPIECE 141
#define AUDIO_OUT_TELEPHONY_TX 144

/* AudioPortExt's tags. */
#define AUDIO_EXT_DEVICE 1

/* The device ports a call uses. */
enum audio_port {
	AUDIO_RX,          /* IN_TELEPHONY_RX: the downlink */
	AUDIO_TX,          /* OUT_TELEPHONY_TX: the uplink */
	AUDIO_MIC,         /* IN_MICROPHONE, built in */
	AUDIO_HEADSET_MIC, /* IN_HEADSET, analog */
	AUDIO_EARPIECE,    /* OUT_SPEAKER_EARPIECE */
	AUDIO_SPEAKER,     /* OUT_SPEAKER, built in */
	AUDIO_HEADSET,     /* OUT_HEADSET, analog */
	AUDIO_NPORTS,
};

enum audio_target {
	AUDIO_TO_MODULE,
	AUDIO_TO_TELEPHONY, /* the module's getTelephony() */
};

struct audio_hal_ops {
	/* A two-way call with the arguments in req: 0 with what follows the
	   reply's status in reply; -ENOTCONN while the module is down, -EIO
	   when the transaction failed, -EREMOTEIO for an exception, -EPROTO
	   for a malformed reply, -ENOENT when the module has no ITelephony. */
	int (*call)(void *ctx, enum audio_target to, uint32_t code, const struct parcel *req, struct parcel *reply);
	/* What a take-over found, a line for the journal; may be NULL. */
	void (*log)(void *ctx, const char *line);
};

/* What audiod wants: a call (in_call), on which output, muted, at which
   voice volume (0 to 1; below 0 leaves the HAL's). */
struct audio_call {
	int in_call;
	enum audio_port output; /* AUDIO_EARPIECE, AUDIO_SPEAKER or AUDIO_HEADSET */
	int muted;
	float volume;
};

struct audio_hal {
	const struct audio_hal_ops *ops;
	void *ctx;
	/* The module's device ports, by enum audio_port (-1: none); known
	   after the first call's getAudioPorts. */
	int32_t port[AUDIO_NPORTS];
	int ports_known;
	/* What the module holds may be an earlier bridge's: not taken over
	   yet. */
	int unknown;
	/* What the module holds of ours. */
	int mode;                     /* -1: not known */
	int32_t config[AUDIO_NPORTS]; /* port config IDs, 0 none */
	int32_t rx_patch, tx_patch;   /* 0 none */
	enum audio_port sink, source; /* of rx_patch, of tx_patch */
	int muted;                    /* -1: not known */
	float volume;                 /* below 0: not set */
};

/* A bridge's start: the module, up or not, may hold an earlier bridge's
   call. */
void audio_hal_init(struct audio_hal *ah, const struct audio_hal_ops *ops, void *ctx);
/* What an earlier bridge left of a call: its patch from Telephony Rx to
   an output and its patch from a microphone to Telephony Tx, one each,
   become ours with their configs; any other patch of Telephony Rx or Tx,
   and any config of a call's device port that no patch uses, is reset.
   The mode and the microphone's mute are not known after it, and the next
   audio_hal_set states them. Once (audio_hal_set does it first if need
   be): 0, or a negative errno with what failed in err. */
int audio_hal_take_over(struct audio_hal *ah, char *err, size_t errlen);
/* Takes the module from what it holds to want, a step at a time: 0, or
   a negative errno with what failed in err; what was done is kept, and
   the same want again does what is left. */
int audio_hal_set(struct audio_hal *ah, const struct audio_call *want, char *err, size_t errlen);
/* The module's process died: it holds nothing of ours any more, and its
   next process may number its ports otherwise. */
void audio_hal_lost(struct audio_hal *ah);

/* What a take-over reads at most: more is a module it does not take over. */
#define AUDIO_MAX_CONFIGS 128
#define AUDIO_MAX_PATCHES 64
#define AUDIO_PATCH_ENDS 8

struct audio_config_ids {
	int32_t id, port;
};

struct audio_patch_ids {
	int32_t id;
	int nsources, nsinks;
	int32_t source[AUDIO_PATCH_ENDS], sink[AUDIO_PATCH_ENDS]; /* port config IDs */
};

/* The parcels, for the tests. */
void audio_write_port_config_request(struct parcel *p, int32_t port_id);
void audio_write_patch(struct parcel *p, int32_t id, int32_t source, int32_t sink);
void audio_write_telecom_config(struct parcel *p, float volume);
/* getAudioPorts' reply into port: 0, or -1 when malformed. */
int audio_read_ports(const struct parcel *reply, int32_t port[AUDIO_NPORTS]);
/* getAudioPortConfigs' and getAudioPatches' replies: how many, or -1 when
   malformed, -2 when more than max (a patch: more than AUDIO_PATCH_ENDS
   sources or sinks). */
int audio_read_port_configs(const struct parcel *reply, struct audio_config_ids *out, int max);
int audio_read_patches(const struct parcel *reply, struct audio_patch_ids *out, int max);

const char *audio_port_name(enum audio_port p);

#endif
