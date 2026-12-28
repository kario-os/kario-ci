/* phone-hal-audio's call route (audiohal.c) against a fake audio HAL
   module (fakeaudio.c, phone-hal-fake-audio's too): the parcels byte for
   byte, the ports getAudioPorts lists, a call's mode, patches, mute and
   volume as the module sees them, and what a bridge started while the
   module holds an earlier one's call takes over. */
#include "audiohal.h"
#include "fakeaudio.h"
#include "parcel.h"

#include <errno.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static int failures;

#define CHECK(cond)                                                                                        \
	do {                                                                                               \
		if (!(cond)) {                                                                             \
			fprintf(stderr, "%s:%d: CHECK(%s) failed\n", __FILE__, __LINE__, #cond);           \
			failures++;                                                                        \
		}                                                                                          \
	} while (0)

#define CHECK_LOG(f, want)                                                                                 \
	do {                                                                                               \
		if (strcmp((f)->log, want)) {                                                              \
			fprintf(stderr, "%s:%d: log\n  got  %s\n  want %s\n", __FILE__, __LINE__, (f)->log,       \
				want);                                                                     \
			failures++;                                                                        \
		}                                                                                          \
		(f)->log[0] = 0;                                                                           \
		(f)->len = 0;                                                                              \
	} while (0)

#define CHECK_STR(got, want)                                                                               \
	do {                                                                                               \
		if (strcmp(got, want)) {                                                                   \
			fprintf(stderr, "%s:%d:\n  got  %s\n  want %s\n", __FILE__, __LINE__, got, want);         \
			failures++;                                                                        \
		}                                                                                          \
	} while (0)

#define N(a) ((int)(sizeof a / sizeof *a))

static int starts(const char *s, const char *prefix)
{
	return !strncmp(s, prefix, strlen(prefix));
}

static int same_words(const struct parcel *p, const int32_t *want, size_t n)
{
	return !p->failed && p->size == n * 4 && !memcmp(p->data, want, p->size);
}

/* The phone's ports with a speaker of a name not ASCII, and the jack's
   headset only as templates (no profiles). */
static const struct fakeaudio_port ports_templates[] = {
	{1, "primary output", 0, "", 1},
	{2, "Telephony Rx", AUDIO_IN_TELEPHONY_RX, "", 1},
	{3, "Telephony Tx", AUDIO_OUT_TELEPHONY_TX, "", 1},
	{4, "Built-In Mic", AUDIO_IN_MICROPHONE, "", 1},
	{5, "Earpiece", AUDIO_OUT_SPEAKER_EARPIECE, "", 1},
	{6, "Haut-parleur \xc3\xa9", AUDIO_OUT_SPEAKER, "", 2},
	{7, "USB Device Out", 133, "usb", 0},
	{8, "Wired Headset", AUDIO_OUT_HEADSET, "analog", 0},
	{9, "Wired Headset Mic", AUDIO_IN_HEADSET, "analog", 0},
};

static const struct fakeaudio_port ports_jack[] = {
	{2, "Telephony Rx", AUDIO_IN_TELEPHONY_RX, "", 1},
	{3, "Telephony Tx", AUDIO_OUT_TELEPHONY_TX, "", 1},
	{4, "Built-In Mic", AUDIO_IN_MICROPHONE, "", 1},
	{5, "Earpiece", AUDIO_OUT_SPEAKER_EARPIECE, "", 1},
	{8, "Headset", AUDIO_OUT_HEADSET, "analog", 1},
	{9, "Headset Mic", AUDIO_IN_HEADSET, "analog", 1},
};

/* No Telephony Tx: the DSP takes the microphone itself. */
static const struct fakeaudio_port ports_rx_only[] = {
	{2, "Telephony Rx", AUDIO_IN_TELEPHONY_RX, "", 1},
	{4, "Built-In Mic", AUDIO_IN_MICROPHONE, "", 1},
	{5, "Earpiece", AUDIO_OUT_SPEAKER_EARPIECE, "", 1},
};

static const struct fakeaudio_port ports_media[] = {
	{1, "primary output", 0, "", 1},
	{6, "Speaker", AUDIO_OUT_SPEAKER, "", 1},
};

/* What the last take-over said. */
static char said[2048];

static void log_line(void *ctx, const char *line)
{
	(void)ctx;
	snprintf(said, sizeof said, "%s", line);
}

static const struct audio_hal_ops fake_ops = {fakeaudio_call, log_line};

static void test_layouts(void)
{
	struct parcel p;
	parcel_init(&p);
	audio_write_port_config_request(&p, 5);
	/* marker, size, id, portId, five nulls, ext: marker, tag unspecified, false */
	static const int32_t config[] = {1, 44, 0, 5, 0, 0, 0, 0, 0, 1, 0, 0};
	CHECK(same_words(&p, config, sizeof config / 4));
	parcel_free(&p);

	audio_write_patch(&p, 7, 100, 101);
	/* marker, size, id, [100], [101], minimum buffer, no latencies */
	static const int32_t patch[] = {1, 32, 7, 1, 100, 1, 101, 0, 0};
	CHECK(same_words(&p, patch, sizeof patch / 4));
	parcel_free(&p);

	audio_write_telecom_config(&p, 0.5f);
	/* marker, size, voiceVolume (marker, size, 0.5f), ttyMode UNSPECIFIED,
	   isHacEnabled null */
	static const int32_t telecom[] = {1, 24, 1, 8, 0x3f000000, -1, 0};
	CHECK(same_words(&p, telecom, sizeof telecom / 4));
	parcel_free(&p);
}

static void test_read_ports(void)
{
	struct fakeaudio f;
	struct parcel p;
	int32_t port[AUDIO_NPORTS];
	fakeaudio_init(&f, ports_templates, N(ports_templates));
	parcel_init(&p);
	fakeaudio_put_ports(&f, &p);
	CHECK(audio_read_ports(&p, port) == 0);
	CHECK(port[AUDIO_RX] == 2 && port[AUDIO_TX] == 3 && port[AUDIO_MIC] == 4);
	CHECK(port[AUDIO_EARPIECE] == 5 && port[AUDIO_SPEAKER] == 6);
	/* The jack's ports here are templates (no profiles). */
	CHECK(port[AUDIO_HEADSET] == -1 && port[AUDIO_HEADSET_MIC] == -1);
	/* Every shorter parcel is malformed, and none is read past its end. */
	size_t full = p.size;
	for (size_t n = 0; n < full; n++) {
		struct parcel cut = p;
		cut.size = n;
		CHECK(audio_read_ports(&cut, port) == -1);
	}
	/* A count the parcel cannot hold; a negative one. */
	int32_t count = 1 << 28;
	memcpy(p.data, &count, 4);
	CHECK(audio_read_ports(&p, port) == -1);
	count = -1;
	memcpy(p.data, &count, 4);
	CHECK(audio_read_ports(&p, port) == -1);
	parcel_free(&p);

	fakeaudio_init(&f, ports_jack, N(ports_jack));
	fakeaudio_put_ports(&f, &p);
	CHECK(audio_read_ports(&p, port) == 0);
	CHECK(port[AUDIO_HEADSET] == 8 && port[AUDIO_HEADSET_MIC] == 9 && port[AUDIO_SPEAKER] == -1);
	parcel_free(&p);

	/* phone-hal-fake-audio's: every port of a call, the jack's static. */
	fakeaudio_init(&f, fakeaudio_phone, fakeaudio_nphone);
	fakeaudio_put_ports(&f, &p);
	CHECK(audio_read_ports(&p, port) == 0);
	CHECK(port[AUDIO_RX] == 2 && port[AUDIO_TX] == 3 && port[AUDIO_MIC] == 4 && port[AUDIO_HEADSET_MIC] == 8);
	CHECK(port[AUDIO_EARPIECE] == 5 && port[AUDIO_SPEAKER] == 6 && port[AUDIO_HEADSET] == 7);
	parcel_free(&p);
}

static void test_read_lists(void)
{
	struct fakeaudio f;
	struct audio_hal ah;
	struct parcel req, p;
	struct audio_config_ids cfg[8];
	struct audio_patch_ids pt[4];
	char err[256];
	fakeaudio_init(&f, fakeaudio_phone, fakeaudio_nphone);
	audio_hal_init(&ah, &fake_ops, &f);
	struct audio_call c = {1, AUDIO_SPEAKER, 0, -1};
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	parcel_init(&req);
	parcel_init(&p);

	CHECK(fakeaudio_call(&f, AUDIO_TO_MODULE, AUDIO_GET_PORT_CONFIGS, &req, &p) == 0);
	CHECK(audio_read_port_configs(&p, cfg, N(cfg)) == 4);
	CHECK(cfg[0].id == 100 && cfg[0].port == 2 && cfg[1].id == 101 && cfg[1].port == 6);
	CHECK(cfg[2].id == 102 && cfg[2].port == 4 && cfg[3].id == 103 && cfg[3].port == 3);
	CHECK(audio_read_port_configs(&p, cfg, 3) == -2);
	for (size_t n = 0; n < p.size; n++) {
		struct parcel cut = p;
		cut.size = n;
		CHECK(audio_read_port_configs(&cut, cfg, N(cfg)) == -1);
	}
	parcel_free(&p);

	CHECK(fakeaudio_call(&f, AUDIO_TO_MODULE, AUDIO_GET_PATCHES, &req, &p) == 0);
	CHECK(audio_read_patches(&p, pt, N(pt)) == 2);
	CHECK(pt[0].id == 1 && pt[0].nsources == 1 && pt[0].source[0] == 100 && pt[0].nsinks == 1 &&
	      pt[0].sink[0] == 101);
	CHECK(pt[1].id == 2 && pt[1].nsources == 1 && pt[1].source[0] == 102 && pt[1].nsinks == 1 &&
	      pt[1].sink[0] == 103);
	CHECK(audio_read_patches(&p, pt, 1) == -2);
	for (size_t n = 0; n < p.size; n++) {
		struct parcel cut = p;
		cut.size = n;
		CHECK(audio_read_patches(&cut, pt, N(pt)) == -1);
	}
	int32_t count = -1;
	memcpy(p.data, &count, 4);
	CHECK(audio_read_patches(&p, pt, N(pt)) == -1);
	parcel_free(&p);

	/* Null arrays are none, a field of a newer version is skipped, and a
	   patch of more ends than are read is not taken. */
	static const int32_t nulls[] = {1, 1, 28, 8, -1, -1, 0, -1, 0x7e57};
	for (int i = 0; i < N(nulls); i++)
		parcel_write_i32(&p, nulls[i]);
	CHECK(audio_read_patches(&p, pt, N(pt)) == 1);
	CHECK(pt[0].id == 8 && pt[0].nsources == 0 && pt[0].nsinks == 0);
	parcel_free(&p);
	static const int32_t wide[] = {1, 1, 64, 9, 1, 100, 9, 1, 2, 3, 4, 5, 6, 7, 8, 9, 0, 0};
	for (int i = 0; i < N(wide); i++)
		parcel_write_i32(&p, wide[i]);
	CHECK(audio_read_patches(&p, pt, N(pt)) == -2);
	parcel_free(&p);
	parcel_free(&req);
	fakeaudio_free(&f);
}

static void test_call(void)
{
	struct fakeaudio f;
	struct audio_hal ah;
	char err[256];
	fakeaudio_init(&f, ports_templates, N(ports_templates));
	audio_hal_init(&ah, &fake_ops, &f);

	/* A bridge's start, the module holding nothing: it takes over
	   nothing, and states the mode and the microphone as wanted. */
	struct audio_call c = {0, AUDIO_EARPIECE, 0, -1};
	said[0] = 0;
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK_LOG(&f, "ports;configs;patches;telephony mode 0;module mode 0;mute 0;");
	CHECK_STR(said, "take-over: nothing of an earlier bridge's");
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK_LOG(&f, "");

	c = (struct audio_call){1, AUDIO_EARPIECE, 0, 0.8f};
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0 && !err[0]);
	CHECK_LOG(&f, "telephony mode 2;module mode 2;"
		      "config Telephony Rx suggested;config Telephony Rx -> 100;"
		      "config Earpiece suggested;config Earpiece -> 101;patch 1 Telephony Rx -> Earpiece;"
		      "config Built-In Mic suggested;config Built-In Mic -> 102;"
		      "config Telephony Tx suggested;config Telephony Tx -> 103;patch 2 Built-In Mic -> Telephony Tx;"
		      "volume 0.80;");
	CHECK(f.mode == AUDIO_MODE_IN_CALL && f.tel_mode == AUDIO_MODE_IN_CALL && f.npatch == 2);
	/* The second try sent back the module's own suggestion. */
	struct parcel want;
	parcel_init(&want);
	fakeaudio_put_config(&want, 0, fakeaudio_port_by_id(&f, 3));
	CHECK(f.last[AUDIO_TO_MODULE][AUDIO_SET_PORT_CONFIG].size == want.size &&
	      !memcmp(f.last[AUDIO_TO_MODULE][AUDIO_SET_PORT_CONFIG].data, want.data, want.size));
	parcel_free(&want);

	/* The same again: nothing. */
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK_LOG(&f, "");

	/* The speaker: the downlink's patch changes its sink, the uplink's stays. */
	c.output = AUDIO_SPEAKER;
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK_LOG(&f, "config Haut-parleur \xc3\xa9 suggested;config Haut-parleur \xc3\xa9 -> 104;"
		      "patch 1 Telephony Rx -> Haut-parleur \xc3\xa9;");
	static const int32_t to_speaker[] = {1, 32, 1, 1, 100, 1, 104, 0, 0};
	CHECK(same_words(&f.last[AUDIO_TO_MODULE][AUDIO_SET_PATCH], to_speaker, 9));

	c.muted = 1;
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK_LOG(&f, "mute 1;");
	c.volume = 0.5f;
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK_LOG(&f, "volume 0.50;");
	/* Above 1 is 1, and once. */
	c.volume = 1.5f;
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK_LOG(&f, "volume 1.00;");
	/* Back to the earpiece: its config is still there. */
	c.output = AUDIO_EARPIECE;
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK_LOG(&f, "patch 1 Telephony Rx -> Earpiece;");

	/* The end: the mode, the patches, the configs, the microphone. */
	c.in_call = 0;
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK_LOG(&f, "telephony mode 0;module mode 0;reset patch 1;reset patch 2;"
		      "reset config 100;reset config 103;reset config 102;reset config 101;reset config 104;mute 0;");
	CHECK(f.npatch == 0 && f.ncfg == 0 && f.mode == 0 && !f.muted);

	/* The next call: the ports are known. */
	c = (struct audio_call){1, AUDIO_EARPIECE, 0, -1};
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK(starts(f.log, "telephony mode 2;module mode 2;config Telephony Rx"));
	CHECK(strstr(f.log, "volume") == NULL);
	CHECK_LOG(&f, f.log);
	c.in_call = 0;
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK(f.npatch == 0 && f.ncfg == 0);
	fakeaudio_free(&f);
}

static void test_failures(void)
{
	struct fakeaudio f;
	struct audio_hal ah;
	char err[256];
	struct audio_call c = {1, AUDIO_EARPIECE, 1, 0.6f};

	/* The module refuses the patch: what was done stays, the same call
	   again goes on from there. */
	fakeaudio_init(&f, fakeaudio_phone, fakeaudio_nphone);
	audio_hal_init(&ah, &fake_ops, &f);
	f.fail = AUDIO_SET_PATCH;
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == -EREMOTEIO);
	CHECK_STR(err, "setAudioPatch Telephony Rx (IN_TELEPHONY_RX) to earpiece (OUT_SPEAKER_EARPIECE): "
		       "the HAL raised an exception");
	CHECK_LOG(&f, "ports;configs;patches;telephony mode 2;module mode 2;"
		      "config Telephony Rx suggested;config Telephony Rx -> 100;"
		      "config Earpiece suggested;config Earpiece -> 101;");
	f.fail = 0;
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0 && !err[0]);
	CHECK_LOG(&f, "patch 1 Telephony Rx -> Earpiece;"
		      "config Built-In Mic suggested;config Built-In Mic -> 102;"
		      "config Telephony Tx suggested;config Telephony Tx -> 103;patch 2 Built-In Mic -> Telephony Tx;"
		      "mute 1;volume 0.60;");

	/* The module's process dies: its next one holds nothing, and is
	   asked for its ports again, and for nothing it might hold. */
	fakeaudio_restart(&f);
	audio_hal_lost(&ah);
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK(starts(f.log, "ports;telephony mode 2;module mode 2;"));
	CHECK(strstr(f.log, "patch 3 ") && strstr(f.log, "patch 4 ") && strstr(f.log, "mute 1;volume 0.60;"));
	CHECK_LOG(&f, f.log);
	/* Down while the call ends: tried again once it is back. */
	c.in_call = 0;
	f.fail = AUDIO_UPDATE_MODE;
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == -EREMOTEIO && starts(err, "updateAudioMode:"));
	f.fail = 0;
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK(f.npatch == 0 && f.ncfg == 0 && f.mode == 0 && !f.muted);
	CHECK_LOG(&f, f.log);
	fakeaudio_free(&f);

	/* No ITelephony: the module's mode alone, and no voice volume. */
	fakeaudio_init(&f, fakeaudio_phone, fakeaudio_nphone);
	f.telephony = 0;
	audio_hal_init(&ah, &fake_ops, &f);
	c = (struct audio_call){1, AUDIO_EARPIECE, 0, 0.6f};
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == -ENOENT);
	CHECK_STR(err, "setTelecomConfig: the module has no ITelephony");
	CHECK(starts(f.log, "ports;configs;patches;module mode 2;config") && f.npatch == 2);
	CHECK_LOG(&f, f.log);
	fakeaudio_free(&f);

	/* A module that routes no calls: none to end either. */
	fakeaudio_init(&f, ports_media, N(ports_media));
	audio_hal_init(&ah, &fake_ops, &f);
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == -ENODEV);
	CHECK(strstr(err, "no Telephony Rx (IN_TELEPHONY_RX) device port") != NULL);
	CHECK_LOG(&f, "ports;");
	c.in_call = 0;
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0 && !err[0]);
	CHECK_LOG(&f, "ports;");
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK_LOG(&f, "");
	fakeaudio_free(&f);

	/* The jack's headset only as a template: no route to it. */
	fakeaudio_init(&f, ports_templates, N(ports_templates));
	audio_hal_init(&ah, &fake_ops, &f);
	c = (struct audio_call){1, AUDIO_HEADSET, 0, -1};
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == -ENODEV);
	CHECK_STR(err, "no wired headset (OUT_HEADSET) device port");
	c.output = AUDIO_MIC;
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == -EINVAL);
	fakeaudio_free(&f);

	/* A module that applies no config. */
	fakeaudio_init(&f, fakeaudio_phone, fakeaudio_nphone);
	f.never_applies = 1;
	audio_hal_init(&ah, &fake_ops, &f);
	c = (struct audio_call){1, AUDIO_EARPIECE, 0, -1};
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == -EINVAL);
	CHECK(strstr(err, "applied neither") != NULL);
	CHECK(strstr(f.log, "config Telephony Rx suggested;config Telephony Rx suggested;") != NULL);
	CHECK_LOG(&f, f.log);
	fakeaudio_free(&f);
}

static void test_routes(void)
{
	struct fakeaudio f;
	struct audio_hal ah;
	char err[256];

	/* A static headset: the call and its microphone on the jack. */
	fakeaudio_init(&f, ports_jack, N(ports_jack));
	audio_hal_init(&ah, &fake_ops, &f);
	struct audio_call c = {1, AUDIO_HEADSET, 0, -1};
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK(strstr(f.log, "patch 1 Telephony Rx -> Headset;") && strstr(f.log, "patch 2 Headset Mic -> Telephony Tx;"));
	CHECK_LOG(&f, f.log);
	/* Off the jack: both patches change. */
	c.output = AUDIO_EARPIECE;
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK(strstr(f.log, "patch 1 Telephony Rx -> Earpiece;") && strstr(f.log, "patch 2 Built-In Mic -> Telephony Tx;"));
	CHECK_LOG(&f, f.log);
	fakeaudio_free(&f);

	/* No Telephony Tx: the downlink's patch alone. */
	fakeaudio_init(&f, ports_rx_only, N(ports_rx_only));
	audio_hal_init(&ah, &fake_ops, &f);
	c.output = AUDIO_EARPIECE;
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK(f.npatch == 1 && f.ncfg == 2);
	CHECK_LOG(&f, f.log);
	fakeaudio_free(&f);
}

/* A bridge restarted in a call (its process killed, or a new version)
   while the module's process goes on. */
static void test_take_over(void)
{
	struct fakeaudio f;
	struct audio_hal ah, next;
	char err[256];

	/* On the speaker, muted, at 0.6, after the earpiece. */
	fakeaudio_init(&f, fakeaudio_phone, fakeaudio_nphone);
	audio_hal_init(&ah, &fake_ops, &f);
	struct audio_call c = {1, AUDIO_EARPIECE, 1, 0.6f};
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	c.output = AUDIO_SPEAKER;
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK_LOG(&f, f.log);
	/* The next bridge, told the same by audiod: the call's patches are
	   its own, the earpiece's config no patch uses goes, and the mode
	   and the mute are stated again; the volume, never set by it, too. */
	audio_hal_init(&next, &fake_ops, &f);
	said[0] = 0;
	CHECK(audio_hal_set(&next, &c, err, sizeof err) == 0 && !err[0]);
	CHECK_LOG(&f, "ports;configs;patches;reset config 101;telephony mode 2;module mode 2;mute 1;volume 0.60;");
	CHECK_STR(said, "take-over: kept patch 1 from Telephony Rx (IN_TELEPHONY_RX) to speaker (OUT_SPEAKER); "
			"kept patch 2 from microphone (IN_MICROPHONE) to Telephony Tx (OUT_TELEPHONY_TX); "
			"reset config 101 of the earpiece (OUT_SPEAKER_EARPIECE)");
	CHECK(f.npatch == 2 && f.ncfg == 4);
	/* Its patches are its to change and to end. */
	c.output = AUDIO_EARPIECE;
	CHECK(audio_hal_set(&next, &c, err, sizeof err) == 0);
	CHECK_LOG(&f, "config Earpiece suggested;config Earpiece -> 105;patch 1 Telephony Rx -> Earpiece;");
	c.in_call = 0;
	CHECK(audio_hal_set(&next, &c, err, sizeof err) == 0);
	CHECK_LOG(&f, "telephony mode 0;module mode 0;reset patch 1;reset patch 2;"
		      "reset config 100;reset config 103;reset config 102;reset config 105;reset config 104;mute 0;");
	CHECK(f.npatch == 0 && f.ncfg == 0 && f.mode == 0 && f.tel_mode == 0 && !f.muted);
	fakeaudio_free(&f);

	/* A bridge started in a call on the jack, and told it ended
	   meanwhile: nothing of the call stays. */
	fakeaudio_init(&f, fakeaudio_phone, fakeaudio_nphone);
	audio_hal_init(&ah, &fake_ops, &f);
	c = (struct audio_call){1, AUDIO_HEADSET, 1, -1};
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK(strstr(f.log, "patch 2 Wired Headset Mic -> Telephony Tx;") != NULL);
	CHECK_LOG(&f, f.log);
	audio_hal_init(&next, &fake_ops, &f);
	c.in_call = 0;
	CHECK(audio_hal_set(&next, &c, err, sizeof err) == 0);
	CHECK_LOG(&f, "ports;configs;patches;telephony mode 0;module mode 0;reset patch 1;reset patch 2;"
		      "reset config 100;reset config 103;reset config 102;reset config 101;mute 0;");
	CHECK(f.npatch == 0 && f.ncfg == 0 && f.mode == 0 && !f.muted);

	/* Taken over as the module comes, before audiod says anything: once,
	   then the module's state is the bridge's. */
	audio_hal_init(&next, &fake_ops, &f);
	CHECK(audio_hal_take_over(&next, err, sizeof err) == 0);
	CHECK_LOG(&f, "ports;configs;patches;");
	CHECK(audio_hal_take_over(&next, err, sizeof err) == 0);
	CHECK_LOG(&f, "");
	fakeaudio_free(&f);

	/* Beside the earlier bridge's call: a media patch of the speaker (not
	   a call's: kept, its configs too), a second downlink and a second
	   uplink (dropped, their configs too). */
	fakeaudio_init(&f, fakeaudio_phone, fakeaudio_nphone);
	audio_hal_init(&ah, &fake_ops, &f);
	c = (struct audio_call){1, AUDIO_EARPIECE, 0, -1};
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	CHECK_LOG(&f, f.log);
	static const int32_t extra_cfg[][2] = {{200, 1}, {201, 6}, {300, 2}, {301, 6}, {302, 8}, {303, 3}};
	for (int i = 0; i < N(extra_cfg); i++) {
		f.cfg[f.ncfg].id = extra_cfg[i][0];
		f.cfg[f.ncfg++].port = extra_cfg[i][1];
	}
	static const int32_t extra_patch[][3] = {{40, 200, 201}, {50, 300, 301}, {51, 302, 303}};
	for (int i = 0; i < N(extra_patch); i++) {
		f.patch[f.npatch].id = extra_patch[i][0];
		f.patch[f.npatch].source = extra_patch[i][1];
		f.patch[f.npatch++].sink = extra_patch[i][2];
	}
	audio_hal_init(&next, &fake_ops, &f);
	CHECK(audio_hal_set(&next, &c, err, sizeof err) == 0);
	CHECK_LOG(&f, "ports;configs;patches;reset patch 50;reset patch 51;"
		      "reset config 300;reset config 301;reset config 302;reset config 303;"
		      "telephony mode 2;module mode 2;mute 0;");
	CHECK(strstr(said, "kept patch 1 from Telephony Rx (IN_TELEPHONY_RX) to earpiece") &&
	      strstr(said, "; reset patch 50; reset patch 51; reset config 300 of the Telephony Rx"));
	CHECK(f.npatch == 3 && f.ncfg == 6);
	c.in_call = 0;
	CHECK(audio_hal_set(&next, &c, err, sizeof err) == 0);
	CHECK(f.npatch == 1 && f.patch[0].id == 40 && f.ncfg == 2);
	fakeaudio_free(&f);

	/* The module does not list its patches: nothing is set, and the next
	   want takes over first. */
	fakeaudio_init(&f, fakeaudio_phone, fakeaudio_nphone);
	audio_hal_init(&next, &fake_ops, &f);
	f.fail = AUDIO_GET_PATCHES;
	c = (struct audio_call){1, AUDIO_EARPIECE, 0, -1};
	CHECK(audio_hal_set(&next, &c, err, sizeof err) == -EREMOTEIO);
	CHECK_STR(err, "getAudioPatches: the HAL raised an exception");
	CHECK_LOG(&f, "ports;configs;");
	f.fail = 0;
	CHECK(audio_hal_set(&next, &c, err, sizeof err) == 0);
	CHECK(starts(f.log, "configs;patches;telephony mode 2;") && f.npatch == 2);
	fakeaudio_free(&f);
}

/* The line phone-hal-fake-audio logs after each change, which the
   selftest's audio-hal step reads (shell/audiohal_headless.go). */
static void test_route_line(void)
{
	struct fakeaudio f;
	struct audio_hal ah;
	char err[256], line[512];
	fakeaudio_init(&f, fakeaudio_phone, fakeaudio_nphone);
	fakeaudio_route(&f, line, sizeof line);
	CHECK_STR(line, "module normal, telephony normal, no patch, 0 configs, mic unmuted, voice volume unset");
	audio_hal_init(&ah, &fake_ops, &f);
	struct audio_call c = {1, AUDIO_SPEAKER, 1, 0.4f};
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	fakeaudio_route(&f, line, sizeof line);
	CHECK_STR(line, "module in call, telephony in call, Telephony Rx -> Speaker, Built-In Mic -> Telephony Tx, "
			"4 configs, mic muted, voice volume 0.40");
	c.output = AUDIO_HEADSET;
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	fakeaudio_route(&f, line, sizeof line);
	CHECK_STR(line, "module in call, telephony in call, Telephony Rx -> Wired Headset, "
			"Wired Headset Mic -> Telephony Tx, 6 configs, mic muted, voice volume 0.40");
	c.in_call = 0;
	CHECK(audio_hal_set(&ah, &c, err, sizeof err) == 0);
	fakeaudio_route(&f, line, sizeof line);
	CHECK_STR(line, "module normal, telephony normal, no patch, 0 configs, mic unmuted, voice volume 0.40");
	/* Cut to fit. */
	fakeaudio_route(&f, line, 10);
	CHECK_STR(line, "module no");
	fakeaudio_free(&f);
}

int main(void)
{
	test_layouts();
	test_read_ports();
	test_read_lists();
	test_call();
	test_failures();
	test_routes();
	test_take_over();
	test_route_line();
	if (failures) {
		fprintf(stderr, "audiohal_test: %d failed\n", failures);
		return 1;
	}
	printf("audiohal_test: ok\n");
	return 0;
}
