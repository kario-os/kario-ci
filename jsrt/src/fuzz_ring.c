/* Fuzz harness of kario-jsrt's audio ring (audioring.c, tools/cfuzz): the
 * other side of an audio stream hands over a memfd and then writes the
 * ring's header whenever it likes. The input's first byte says how the
 * memfd is sealed (bit 0 sealing allowed, bit 1 against shrinking, bit 2
 * against growing), whether a thread of the other side's keeps rewriting
 * the positions and flags while the app reads and writes (bit 3), and
 * whether the memfd is as big as its header says (bit 4) or as the next
 * four bytes say (little-endian, modulo a little past the largest ring);
 * then come the header's 64 bytes and the operations, each a byte and
 * its argument: the app writes or reads n samples (two bytes), asks what
 * is buffered or finished, finishes; the other side sets the write or the
 * read position (eight bytes), the flags (four) or four bytes anywhere in
 * the header (an offset and four). The ring is mapped between pages
 * nothing may touch and the rest of its last page is poisoned, so a read
 * or write outside it is the sanitizer's report. aring_size and
 * aring_attach must refuse exactly what is not a sealed ring of a ring's
 * size; with no thread of the other side's every count, sample and
 * position must be the ring's as the harness reads its algorithm, and
 * with one every count within the samples asked for and the capacity. A
 * write across the positions' wrap at 2^64, where only the other side
 * can put them, comes round to frames it has just written when the
 * capacity is no power of two: the last sample there is what it holds
 * (the other side garbles its own audio, as audioring.c says).
 * Built with the sanitizers; a report, a crash or a broken invariant
 * fails the input. Built with KARIO_LIBFUZZER defined it is a libFuzzer
 * target instead (make fuzz-libfuzzer). */
#define _GNU_SOURCE
#include "audioring.h"

#include <fcntl.h>
#include <pthread.h>
#include <sanitizer/asan_interface.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <unistd.h>

#define MAX_SIZE (ARING_HEADER + 2 * ARING_RATE * ARING_MAX_SECS)

static void check(int ok, const char *what)
{
	if (!ok) {
		fprintf(stderr, "fuzz_ring: %s\n", what);
		abort();
	}
}

typedef struct {
	const uint8_t *p;
	size_t n;
} input;

static uint64_t take(input *in, int bytes)
{
	uint64_t v = 0;
	for (int i = 0; i < bytes; i++) {
		uint64_t b = in->n ? (in->n--, *in->p++) : 0;
		v |= b << (8 * i);
	}
	return v;
}

static uint64_t load64(const uint8_t *mem, int off) { return __atomic_load_n((const uint64_t *)(mem + off), __ATOMIC_ACQUIRE); }
static void store64(uint8_t *mem, int off, uint64_t v) { __atomic_store_n((uint64_t *)(mem + off), v, __ATOMIC_RELEASE); }

typedef struct {
	uint8_t *mem;
	uint64_t seed;
	int stop;
} peer;

/* other_side rewrites the positions and the flags as fast as it can. */
static void *other_side(void *arg)
{
	peer *o = arg;
	uint64_t x = o->seed | 1;
	while (!__atomic_load_n(&o->stop, __ATOMIC_ACQUIRE)) {
		x ^= x << 13;
		x ^= x >> 7;
		x ^= x << 17;
		switch (x % 4) {
		case 0:
			store64(o->mem, 16, x >> 3);
			break;
		case 1:
			store64(o->mem, 24, x >> 5);
			break;
		case 2:
			store64(o->mem, 16, load64(o->mem, 24) + (x >> 40));
			break;
		default:
			__atomic_store_n((uint32_t *)(o->mem + 32), (uint32_t)(x >> 32), __ATOMIC_RELEASE);
		}
	}
	return NULL;
}

static void operations(aring *g, input *in, int racing)
{
	uint8_t *mem = g->mem;
	const int16_t *data = (const int16_t *)(mem + ARING_HEADER);
	int16_t next = 0;
	for (int ops = 0; in->n && ops < 256; ops++) {
		int op = (int)take(in, 1) % 8;
		uint64_t w = load64(mem, 16), rd = load64(mem, 24), n;
		switch (op) {
		case 0: {
			uint64_t len = take(in, 2);
			int16_t *p = malloc(len ? len * 2 : 1);
			check(p != NULL, "out of memory");
			for (uint64_t i = 0; i < len; i++)
				p[i] = next++;
			n = aring_write(g, p, len);
			check(n <= len && n <= g->cap, "wrote more than it was given or than the ring holds");
			if (!racing) {
				uint64_t used = w - rd < g->cap ? w - rd : g->cap;
				check(n == (len < g->cap - used ? len : g->cap - used), "wrote other than what fits");
				check(load64(mem, 16) == w + n && load64(mem, 24) == rd, "the positions after a write");
				uint8_t *seen = calloc(g->cap, 1);
				check(seen != NULL, "out of memory");
				for (uint64_t i = n; i-- > 0;) {
					uint64_t k = (w + i) % g->cap;
					if (!seen[k]) {
						seen[k] = 1;
						check(data[k] == p[i], "a sample written elsewhere");
					}
				}
				free(seen);
			}
			free(p);
			break;
		}
		case 1: {
			uint64_t len = take(in, 2);
			int16_t *p = malloc(len ? len * 2 : 1);
			check(p != NULL, "out of memory");
			n = aring_read(g, p, len);
			check(n <= len && n <= g->cap, "read more than it was asked or than the ring holds");
			if (!racing) {
				uint64_t from = w - rd > g->cap ? w - g->cap : rd;
				check(n == (len < w - from ? len : w - from), "read other than what waits");
				check(load64(mem, 24) == from + n && load64(mem, 16) == w, "the positions after a read");
				for (uint64_t i = 0; i < n; i++)
					check(p[i] == data[(from + i) % g->cap], "a sample read from elsewhere");
			}
			free(p);
			break;
		}
		case 2:
			n = aring_buffered(g);
			check(n <= g->cap, "more buffered than the ring holds");
			check(racing || n == (w - rd < g->cap ? w - rd : g->cap), "buffered other than what waits");
			break;
		case 3:
			if (take(in, 1) & 1) {
				aring_finish(g);
				check(racing || aring_finished(g), "not finished after finish");
			} else {
				uint32_t f;
				memcpy(&f, mem + 32, 4);
				check(racing || aring_finished(g) == !!(f & ARING_EOF), "finished other than the flags say");
			}
			break;
		case 4:
			store64(mem, 16, take(in, 8));
			break;
		case 5:
			store64(mem, 24, take(in, 8));
			break;
		case 6:
			__atomic_store_n((uint32_t *)(mem + 32), (uint32_t)take(in, 4), __ATOMIC_RELEASE);
			break;
		default: {
			int off = (int)(take(in, 1) % (ARING_HEADER - 3));
			uint32_t v = (uint32_t)take(in, 4);
			if (racing && off + 4 > 16 && off < 40)
				break; /* the thread's positions and flags are its own then */
			memcpy(mem + off, &v, 4);
		}
		}
	}
}

static void ring(const uint8_t *data, size_t len)
{
	input in = {data, len};
	unsigned how = (unsigned)take(&in, 1);
	uint64_t size_in = take(&in, 4);
	uint8_t header[ARING_HEADER] = {0};
	for (int i = 0; i < ARING_HEADER; i++)
		header[i] = (uint8_t)take(&in, 1);
	uint32_t magic, version, frames;
	memcpy(&magic, header, 4);
	memcpy(&version, header + 4, 4);
	memcpy(&frames, header + 12, 4);
	uint64_t size = how & 16 ? ARING_HEADER + 2 * (uint64_t)frames : size_in % (MAX_SIZE + 3);
	if (size > MAX_SIZE + 2)
		size = MAX_SIZE + 2;

	int fd = memfd_create("fuzz-ring", MFD_CLOEXEC | (how & 1 ? MFD_ALLOW_SEALING : 0));
	check(fd >= 0, "memfd_create");
	check(ftruncate(fd, (off_t)size) == 0, "ftruncate");
	check(pwrite(fd, header, size < ARING_HEADER ? size : ARING_HEADER, 0) >= 0, "pwrite");
	int seals = (how & 2 ? F_SEAL_SHRINK : 0) | (how & 4 ? F_SEAL_GROW : 0);
	if (how & 1 && seals)
		check(fcntl(fd, F_ADD_SEALS, seals) == 0, "F_ADD_SEALS");

	const char *why = NULL;
	size_t got = aring_size(fd, &why);
	int ok = (how & 3) == 3 && size >= ARING_HEADER + 2 && size <= MAX_SIZE;
	check(ok ? got == size : got == 0 && why != NULL, ok ? "a ring refused" : "a memfd taken that is no ring's");
	if (!got) {
		close(fd);
		return;
	}

	long page = sysconf(_SC_PAGESIZE);
	size_t span = (size + (size_t)page - 1) / (size_t)page * (size_t)page;
	uint8_t *base = mmap(NULL, span + 2 * (size_t)page, PROT_NONE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
	check(base != MAP_FAILED, "mmap of the guards");
	uint8_t *mem = mmap(base + page, size, PROT_READ | PROT_WRITE, MAP_SHARED | MAP_FIXED, fd, 0);
	check(mem == base + page, "mmap of the ring");
	ASAN_POISON_MEMORY_REGION(mem + size, span - size);

	aring g;
	why = NULL;
	int attached = aring_attach(&g, mem, size, &why);
	ok = magic == ARING_MAGIC && version == 1 && frames != 0 && ARING_HEADER + 2 * (uint64_t)frames == size;
	check(ok ? attached == 0 : attached == -1 && why != NULL, ok ? "a ring's header refused" : "a header taken that is no ring's");
	if (attached == 0) {
		check(g.mem == mem && g.size == size && g.cap == frames, "attached other than the header says");
		peer o = {mem, size_in ^ (uint64_t)len << 32, 0};
		pthread_t th;
		int racing = (how & 8) && pthread_create(&th, NULL, other_side, &o) == 0;
		operations(&g, &in, racing);
		if (racing) {
			__atomic_store_n(&o.stop, 1, __ATOMIC_RELEASE);
			pthread_join(th, NULL);
		}
	}

	ASAN_UNPOISON_MEMORY_REGION(mem + size, span - size);
	munmap(base, span + 2 * (size_t)page);
	close(fd);
}

#ifdef KARIO_LIBFUZZER
int LLVMFuzzerTestOneInput(const uint8_t *data, size_t len)
{
	ring(data, len);
	return 0;
}
#else
int main(void)
{
	size_t cap = 1 << 16, n = 0;
	uint8_t *in = malloc(cap);
	check(in != NULL, "out of memory");
	size_t got;
	while ((got = fread(in + n, 1, cap - n, stdin)) > 0) {
		n += got;
		if (n == cap) {
			cap *= 2;
			in = realloc(in, cap);
			check(in != NULL, "out of memory");
		}
	}
	ring(in, n);
	free(in);
	return 0;
}
#endif
