/*
 * phone-midi, the MIDI synthesizer of phone-audiod's music and ringtones
 * (audio/hifi, 11-platform-architecture.md §18.1): renders the MIDI file
 * it is handed as fd 3 with Sonivox EAS and the General MIDI wave table
 * built into it, and writes the sound to its standard output: 44.1 kHz
 * stereo, signed 32-bit little-endian, each 16-bit sample of EAS's in the
 * upper half (what audio/hifi reads of ffmpeg's s32le).
 *
 *	phone-midi [-s MS] 3< file > pcm	from MS milliseconds in
 *	phone-midi -l 3< file			its length in ms, one line
 *
 * EAS reads Standard MIDI Files of types 0 and 1, RMID (RIFF), Mobile XMF
 * (packed with zlib too) and the ringtones of older phones, RTTTL and RTX,
 * iMelody and Nokia's OTA (the parsers Kario's patch to Sonivox builds). A
 * ringtone that loops for ever plays on here; audio/hifi stops it at the
 * length -l gives, which counts such a loop once. It runs in the
 * decoders' sandbox (package media/decoder) as ffmpeg does: it opens
 * nothing, reading only fd 3, the whole file into memory.
 *
 * Exit status: 0 rendered; 1 a usage or input error; 2 EAS refused the
 * file or failed in it. The reason goes to standard error, one line.
 *
 * Built against libsonivox: make midi here, the phone-midi recipe on the
 * phone.
 */
#define _DEFAULT_SOURCE
#include <errno.h>
#include <limits.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#include <eas.h>
#include <eas_report.h>
#include <eas_reverb.h>
#include <eas_chorus.h>

enum {
	/* A MIDI file is kilobytes; an XMF with its own DLS bank a few
	 * megabytes. */
	MAX_FILE = 16 << 20,
	INPUT_FD = 3,
	/* EAS at 100: 0 dB (its own default is quieter). */
	GAIN = 100,
};

struct input {
	unsigned char *b;
	size_t n;
};

static int read_at(void *handle, void *buf, int offset, int size)
{
	struct input *in = handle;
	if (offset < 0 || size < 0 || (size_t)offset >= in->n)
		return 0;
	size_t k = in->n - (size_t)offset;
	if (k > (size_t)size)
		k = (size_t)size;
	memcpy(buf, in->b + offset, k);
	return (int)k;
}

static int size_of(void *handle)
{
	return (int)((struct input *)handle)->n;
}

static int fail(int status, const char *what, long detail)
{
	if (detail)
		fprintf(stderr, "phone-midi: %s (%ld)\n", what, detail);
	else
		fprintf(stderr, "phone-midi: %s\n", what);
	return status;
}

static int slurp(struct input *in)
{
	size_t cap = 64 << 10;
	in->b = malloc(cap);
	in->n = 0;
	if (in->b == NULL)
		return fail(1, "out of memory", 0);
	for (;;) {
		if (in->n == cap) {
			if (cap >= MAX_FILE)
				return fail(1, "the file is over 16 MiB", 0);
			cap *= 2;
			unsigned char *b = realloc(in->b, cap);
			if (b == NULL)
				return fail(1, "out of memory", 0);
			in->b = b;
		}
		ssize_t r = read(INPUT_FD, in->b + in->n, cap - in->n);
		if (r < 0 && errno == EINTR)
			continue;
		if (r < 0)
			return fail(1, errno == EBADF ? "no file as fd 3" : strerror(errno), 0);
		if (r == 0)
			break;
		in->n += (size_t)r;
	}
	if (in->n == 0)
		return fail(1, "the file is empty", 0);
	return 0;
}

static int write_all(const unsigned char *b, size_t n)
{
	while (n > 0) {
		ssize_t w = write(1, b, n);
		if (w < 0 && errno == EINTR)
			continue;
		if (w < 0)
			return -1;
		b += w;
		n -= (size_t)w;
	}
	return 0;
}

static int set(EAS_DATA_HANDLE eas, EAS_I32 module, EAS_I32 param, EAS_I32 value)
{
	return EAS_SetParameter(eas, module, param, value) == EAS_SUCCESS ? 0 : -1;
}

/* setup: the built-in wave table, 0 dB, no reverb or chorus (EAS's
 * defaults add them to the sound a ringtone's author wrote). */
static int setup(EAS_DATA_HANDLE eas)
{
	const char *lib = EAS_GetDefaultSoundLibrary(EAS_SNDLIB_WT);
	if (lib == NULL || EAS_SetSoundLibrary(eas, NULL, EAS_GetSoundLibrary(eas, lib)) != EAS_SUCCESS)
		return -1;
	if (EAS_SetVolume(eas, NULL, GAIN) != EAS_SUCCESS)
		return -1;
	return set(eas, EAS_MODULE_REVERB, EAS_PARAM_REVERB_BYPASS, EAS_TRUE) ||
	       set(eas, EAS_MODULE_CHORUS, EAS_PARAM_CHORUS_BYPASS, EAS_TRUE);
}

static int render(EAS_DATA_HANDLE eas, EAS_HANDLE s)
{
	const S_EAS_LIB_CONFIG *cfg = EAS_Config();
	if (cfg == NULL || cfg->numChannels != 2 || cfg->mixBufferSize <= 0)
		return fail(2, "EAS's configuration is not stereo", 0);
	size_t n = (size_t)cfg->mixBufferSize * 2;
	EAS_PCM *pcm = malloc(n * sizeof *pcm);
	unsigned char *out = malloc(n * 4);
	if (pcm == NULL || out == NULL)
		return fail(1, "out of memory", 0);
	for (;;) {
		EAS_STATE state;
		EAS_RESULT r = EAS_State(eas, s, &state);
		if (r != EAS_SUCCESS)
			return fail(2, "EAS_State", r);
		if (state == EAS_STATE_ERROR)
			return fail(2, "EAS stopped on an error in the file", 0);
		if (state == EAS_STATE_STOPPED)
			return 0;
		EAS_I32 got = 0;
		r = EAS_Render(eas, pcm, cfg->mixBufferSize, &got);
		if (r != EAS_SUCCESS)
			return fail(2, "EAS_Render", r);
		if (got <= 0 || got > cfg->mixBufferSize)
			return fail(2, "EAS rendered nothing", got);
		for (size_t i = 0; i < (size_t)got * 2; i++) {
			uint16_t v = (uint16_t)pcm[i];
			out[4 * i] = 0;
			out[4 * i + 1] = 0;
			out[4 * i + 2] = (unsigned char)(v & 0xff);
			out[4 * i + 3] = (unsigned char)(v >> 8);
		}
		if (write_all(out, (size_t)got * 8) < 0)
			return errno == EPIPE ? 0 : fail(1, strerror(errno), 0);
	}
}

int main(int argc, char **argv)
{
	long start = 0;
	int length = 0, c;
	while ((c = getopt(argc, argv, "s:l")) != -1) {
		switch (c) {
		case 's': {
			char *end;
			errno = 0;
			start = strtol(optarg, &end, 10);
			if (errno || *end || start < 0 || start > INT_MAX)
				return fail(1, "usage: phone-midi [-s MS | -l] 3< file", 0);
			break;
		}
		case 'l':
			length = 1;
			break;
		default:
			return fail(1, "usage: phone-midi [-s MS | -l] 3< file", 0);
		}
	}
	if (optind != argc)
		return fail(1, "usage: phone-midi [-s MS | -l] 3< file", 0);

	/* A reader that stopped (a seek, the end of a ringtone) ends it
	 * quietly. */
	signal(SIGPIPE, SIG_IGN);
	struct input in;
	int st = slurp(&in);
	if (st)
		return st;

	EAS_SetDebugFile(stderr, 1);
	EAS_SetDebugLevel(_EAS_SEVERITY_ERROR);
	EAS_DATA_HANDLE eas = NULL;
	if (EAS_Init(&eas) != EAS_SUCCESS || eas == NULL)
		return fail(2, "EAS_Init", 0);
	if (setup(eas))
		return fail(2, "EAS's sound library or settings", 0);
	EAS_FILE loc = {.handle = &in, .readAt = read_at, .size = size_of};
	EAS_HANDLE s = NULL;
	EAS_RESULT r = EAS_OpenFile(eas, &loc, &s);
	if (r != EAS_SUCCESS || s == NULL)
		return fail(2, "not a MIDI file EAS reads", r);
	if ((r = EAS_Prepare(eas, s)) != EAS_SUCCESS)
		return fail(2, "EAS_Prepare", r);
	if (length) {
		EAS_I32 ms = 0;
		if ((r = EAS_ParseMetaData(eas, s, &ms)) != EAS_SUCCESS)
			return fail(2, "EAS_ParseMetaData", r);
		printf("%ld\n", (long)ms);
		return 0;
	}
	if (start > 0 && (r = EAS_Locate(eas, s, (EAS_I32)start, EAS_FALSE)) != EAS_SUCCESS)
		return fail(2, "EAS_Locate", r);
	st = render(eas, s);
	EAS_CloseFile(eas, s);
	EAS_Shutdown(eas);
	return st;
}
