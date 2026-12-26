/*
 * phone-amrenc, the AMR-NB encoder of MMS voice notes (package audio/amr,
 * 11-platform-architecture.md §18.1): reads 8 kHz mono signed 16-bit
 * little-endian PCM on its standard input and writes it on its standard
 * output as an AMR file (RFC 4867 §5: "#!AMR\n", then a frame for each
 * 20 ms), at the bit rate MODE names in bit/s (4750, 5150, 5900, 6700,
 * 7400, 7950, 10200 or 12200; 12200 without one). A last part of a frame
 * is filled up with silence.
 *
 *	phone-amrenc [MODE] < pcm > amr
 *
 * opencore-amr's encoder (Apache-2.0) in a program of its own: FFmpeg
 * built with opencore-amr is LGPL-3.0, which the image refuses. It runs as
 * the decoders do (media/decoder: their user, no network, Landlock, a
 * CPU-time limit); once the encoder is set up, a seccomp filter of its own
 * leaves it only read, write and exit.
 *
 * Exit status: 0 written; 1 a usage, encoder, confinement, input or output
 * error. The reason goes to standard error, one line.
 *
 * Built against libopencore-amrnb: make amrenc here, the phone-amrenc
 * recipe on the phone.
 */
#define _DEFAULT_SOURCE
#include <errno.h>
#include <linux/audit.h>
#include <linux/filter.h>
#include <linux/seccomp.h>
#include <stddef.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/prctl.h>
#include <sys/syscall.h>
#include <unistd.h>

#include <opencore-amrnb/interf_enc.h>

enum {
	/* 20 ms at 8 kHz. */
	FRAME_SAMPLES = 160,
	/* The largest frame (12.2 kbit/s), its header byte included. */
	MAX_FRAME = 32,
	/* Frames written at once. */
	OUT_SIZE = 4096,
};

#if defined(__x86_64__)
#define AUDIT_ARCH_HERE AUDIT_ARCH_X86_64
#elif defined(__aarch64__)
#define AUDIT_ARCH_HERE AUDIT_ARCH_AARCH64
#else
#error "phone-amrenc: no seccomp filter for this architecture"
#endif

static const struct {
	const char *bits;
	enum Mode mode;
} modes[] = {
	{"4750", MR475}, {"5150", MR515}, {"5900", MR59},   {"6700", MR67},
	{"7400", MR74},  {"7950", MR795}, {"10200", MR102}, {"12200", MR122},
};

static unsigned char out[OUT_SIZE];
static size_t used;

/* say writes s to standard error with write(2) alone: stdio may make calls
 * the filter refuses. */
static void say(const char *s)
{
	size_t n = strlen(s);
	while (n > 0) {
		ssize_t w = write(2, s, n);
		if (w < 0 && errno == EINTR)
			continue;
		if (w <= 0)
			return;
		s += w;
		n -= (size_t)w;
	}
}

/* quit ends the process through exit(2), not exit_group(2): the filter
 * lets only the former through, and nothing here needs flushing. */
__attribute__((noreturn)) static void quit(int status)
{
	syscall(SYS_exit, status);
	for (;;)
		;
}

__attribute__((noreturn)) static void fail(const char *what, const char *why)
{
	char line[256];
	snprintf(line, sizeof line, "phone-amrenc: %s: %s\n", what, why);
	say(line);
	quit(1);
}

static void flush(void)
{
	unsigned char *p = out;
	while (used > 0) {
		ssize_t w = write(1, p, used);
		if (w < 0 && errno == EINTR)
			continue;
		if (w <= 0)
			fail("output", w < 0 ? strerror(errno) : "closed");
		p += w;
		used -= (size_t)w;
	}
}

static void put(const unsigned char *b, size_t n)
{
	if (OUT_SIZE - used < n)
		flush();
	memcpy(out + used, b, n);
	used += n;
}

/* fill reads up to n bytes of PCM into b: fewer only at the input's end. */
static size_t fill(unsigned char *b, size_t n)
{
	size_t got = 0;
	while (got < n) {
		ssize_t r = read(0, b + got, n - got);
		if (r < 0 && errno == EINTR)
			continue;
		if (r < 0)
			fail("input", strerror(errno));
		if (r == 0)
			break;
		got += (size_t)r;
	}
	return got;
}

/* confine leaves the process read, write and exit; any other call fails
 * with EPERM. */
static void confine(void)
{
	struct sock_filter f[] = {
		BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, arch)),
		BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, AUDIT_ARCH_HERE, 1, 0),
		BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS),
		BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, nr)),
		BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, __NR_read, 4, 0),
		BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, __NR_write, 3, 0),
		BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, __NR_exit, 2, 0),
		BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, __NR_rt_sigreturn, 1, 0),
		BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ERRNO | (EPERM & SECCOMP_RET_DATA)),
		BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW),
	};
	struct sock_fprog prog = {.len = sizeof f / sizeof f[0], .filter = f};
	if (prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) != 0)
		fail("no_new_privs", strerror(errno));
	if (prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER, &prog) != 0)
		fail("seccomp", strerror(errno));
}

int main(int argc, char **argv)
{
	if (argc > 2)
		fail("usage", "phone-amrenc [MODE] < pcm > amr");
	enum Mode mode = MR122;
	if (argc == 2) {
		size_t i = 0;
		while (i < sizeof modes / sizeof modes[0] && strcmp(argv[1], modes[i].bits) != 0)
			i++;
		if (i == sizeof modes / sizeof modes[0])
			fail(argv[1], "not an AMR-NB bit rate (4750 5150 5900 6700 7400 7950 10200 12200)");
		mode = modes[i].mode;
	}
	void *enc = Encoder_Interface_init(0);
	if (!enc)
		fail("encoder", "not set up");

	confine();

	put((const unsigned char *)"#!AMR\n", 6);
	unsigned char raw[2 * FRAME_SAMPLES];
	short speech[FRAME_SAMPLES];
	unsigned char frame[MAX_FRAME + 1];
	for (;;) {
		size_t got = fill(raw, sizeof raw);
		if (got < 2)
			break;
		memset(raw + got, 0, sizeof raw - got);
		for (int i = 0; i < FRAME_SAMPLES; i++)
			speech[i] = (short)(raw[2 * i] | raw[2 * i + 1] << 8);
		int n = Encoder_Interface_Encode(enc, mode, speech, frame, 0);
		if (n <= 0 || n > MAX_FRAME)
			fail("encoder", "no frame");
		put(frame, (size_t)n);
		if (got < sizeof raw)
			break;
	}
	flush();
	quit(0);
}
