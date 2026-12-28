/*
 * phone-tts-pico, phone-audiod's voice (audio/tts.Pico, 20-audio.md §11):
 * says the text on its standard input with an SVOX Pico voice, the two
 * resource files of one language (its text analysis and its speaker), and
 * writes the voice to its standard output as it is made: 16 kHz mono
 * signed 16-bit little-endian PCM.
 *
 *	phone-tts-pico TA_FILE SG_FILE < text > pcm
 *
 * The text is anyone's (a message read aloud), and Pico takes markup in it,
 * some of which opens or writes files: once the voice is loaded, a seccomp
 * filter leaves it only read, write and exit, and '<' and '>' are taken out
 * of the text. A CPU-time limit ends a line Pico never finishes.
 *
 * Exit status: 0 said; 1 a usage, voice or confinement error; 2 Pico failed
 * on the text. The reason goes to standard error, one line.
 *
 * Built against libttspico: make tts-pico here, the phone-tts-pico recipe
 * on the phone.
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
#include <sys/resource.h>
#include <sys/syscall.h>
#include <unistd.h>

#include <picoapi.h>

enum {
	/* Pico's working memory, as Android's engine and pico2wave give it. */
	MEM_SIZE = 2500000,
	/* tts.MaxRunes runes of UTF-8, with room to spare. */
	MAX_TEXT = 16384,
	/* PCM written at once: 128 ms, so a long sentence starts early. */
	OUT_SIZE = 4096,
	/* What pico_getData gives at most in one step. */
	STEP_SIZE = 512,
	/* tts.MaxRunes runes take Pico a few seconds on a phone's slow core. */
	CPU_SECONDS = 120,
};

#if defined(__x86_64__)
#define AUDIT_ARCH_HERE AUDIT_ARCH_X86_64
#elif defined(__aarch64__)
#define AUDIT_ARCH_HERE AUDIT_ARCH_AARCH64
#else
#error "phone-tts-pico: no seccomp filter for this architecture"
#endif

static char text[MAX_TEXT + 1];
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

__attribute__((noreturn)) static void fail(int status, const char *what, const char *why)
{
	char line[512];
	snprintf(line, sizeof line, "phone-tts-pico: %s: %s\n", what, why);
	say(line);
	quit(status);
}

__attribute__((noreturn)) static void fail_pico(int status, pico_System sys, const char *what, pico_Status st)
{
	pico_Retstring msg;
	char why[sizeof msg + 32];
	msg[0] = 0;
	if (sys)
		pico_getSystemStatusMessage(sys, st, msg);
	snprintf(why, sizeof why, "%s (%d)", msg, st);
	fail(status, what, why);
}

static void flush(void)
{
	unsigned char *p = out;
	while (used > 0) {
		ssize_t w = write(1, p, used);
		if (w < 0 && errno == EINTR)
			continue;
		/* audiod stopped reading: the line was cut. */
		if (w <= 0)
			quit(0);
		p += w;
		used -= (size_t)w;
	}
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
		fail(1, "no_new_privs", strerror(errno));
	if (prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER, &prog) != 0)
		fail(1, "seccomp", strerror(errno));
}

int main(int argc, char **argv)
{
	if (argc != 3)
		fail(1, "usage", "phone-tts-pico TA_FILE SG_FILE < text > pcm");
	struct rlimit cpu = {CPU_SECONDS, CPU_SECONDS};
	if (setrlimit(RLIMIT_CPU, &cpu) != 0)
		fail(1, "cpu limit", strerror(errno));

	void *mem = malloc(MEM_SIZE);
	if (!mem)
		fail(1, "memory", strerror(errno));
	pico_System sys = NULL;
	pico_Status st = pico_initialize(mem, MEM_SIZE, &sys);
	if (st != PICO_OK)
		fail_pico(1, NULL, "initialize", st);
	pico_Resource ta = NULL, sg = NULL;
	if ((st = pico_loadResource(sys, (const pico_Char *)argv[1], &ta)) != PICO_OK)
		fail_pico(1, sys, argv[1], st);
	if ((st = pico_loadResource(sys, (const pico_Char *)argv[2], &sg)) != PICO_OK)
		fail_pico(1, sys, argv[2], st);
	pico_Retstring ta_name, sg_name;
	const pico_Char *voice = (const pico_Char *)"kario";
	if ((st = pico_getResourceName(sys, ta, ta_name)) != PICO_OK ||
	    (st = pico_getResourceName(sys, sg, sg_name)) != PICO_OK ||
	    (st = pico_createVoiceDefinition(sys, voice)) != PICO_OK ||
	    (st = pico_addResourceToVoiceDefinition(sys, voice, (const pico_Char *)ta_name)) != PICO_OK ||
	    (st = pico_addResourceToVoiceDefinition(sys, voice, (const pico_Char *)sg_name)) != PICO_OK)
		fail_pico(1, sys, "voice", st);
	pico_Engine engine = NULL;
	if ((st = pico_newEngine(sys, voice, &engine)) != PICO_OK)
		fail_pico(1, sys, "engine", st);

	confine();

	size_t n = 0;
	for (;;) {
		ssize_t r = read(0, text + n, MAX_TEXT - n);
		if (r < 0 && errno == EINTR)
			continue;
		if (r < 0)
			fail(1, "text", strerror(errno));
		if (r == 0)
			break;
		n += (size_t)r;
		if (n == MAX_TEXT)
			fail(1, "text", "too long");
	}
	for (size_t i = 0; i < n; i++)
		if (text[i] == '<' || text[i] == '>' || text[i] == 0)
			text[i] = ' ';
	text[n] = 0;

	/* The NUL at the end has Pico say the last sentence, ended or not. */
	const pico_Char *p = (const pico_Char *)text;
	size_t left = n + 1;
	while (left > 0) {
		pico_Int16 put = 0;
		pico_Int16 chunk = left > 32767 ? 32767 : (pico_Int16)left;
		if ((st = pico_putTextUtf8(engine, p, chunk, &put)) != PICO_OK)
			fail_pico(2, sys, "text", st);
		p += put;
		left -= (size_t)put;
		pico_Int16 got = 0, type = 0;
		do {
			if (OUT_SIZE - used < STEP_SIZE)
				flush();
			got = 0;
			st = pico_getData(engine, out + used, STEP_SIZE, &got, &type);
			if (got > 0)
				used += (size_t)got;
		} while (st == PICO_STEP_BUSY);
		if (st != PICO_STEP_IDLE)
			fail_pico(2, sys, "synthesis", st);
		flush();
		if (put == 0 && left > 0)
			fail(2, "text", "Pico took none of it");
	}
	quit(0);
}
