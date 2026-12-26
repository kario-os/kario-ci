/* An audio stream's shared ring (see audioring.h). */
#define _GNU_SOURCE
#include "audioring.h"

#include <fcntl.h>
#include <string.h>
#include <sys/stat.h>

static uint64_t *wpos(aring *g) { return (uint64_t *)(g->mem + 16); }
static uint64_t *rpos(aring *g) { return (uint64_t *)(g->mem + 24); }
static uint32_t *flags(aring *g) { return (uint32_t *)(g->mem + 32); }

size_t aring_size(int fd, const char **why)
{
	int seals = fcntl(fd, F_GET_SEALS);
	if (seals < 0 || !(seals & F_SEAL_SHRINK)) {
		*why = "the audio ring is not sealed against shrinking";
		return 0;
	}
	struct stat st;
	if (fstat(fd, &st) < 0 || st.st_size < ARING_HEADER + 2 || st.st_size > ARING_HEADER + 2 * ARING_RATE * ARING_MAX_SECS) {
		*why = "the audio ring has a size no ring has";
		return 0;
	}
	return (size_t)st.st_size;
}

int aring_attach(aring *g, uint8_t *mem, size_t size, const char **why)
{
	uint32_t magic, version, frames;
	if (size < ARING_HEADER + 2) {
		*why = "not an audio ring";
		return -1;
	}
	memcpy(&magic, mem, 4);
	memcpy(&version, mem + 4, 4);
	memcpy(&frames, mem + 12, 4);
	if (magic != ARING_MAGIC || version != 1 || ARING_HEADER + 2 * (uint64_t)frames != size || frames == 0) {
		*why = "not an audio ring";
		return -1;
	}
	g->mem = mem;
	g->size = size;
	g->cap = frames;
	return 0;
}

/* Neither side trusts the other's positions: indices are taken modulo the
 * capacity, so a peer garbles its own audio at worst. */
uint64_t aring_write(aring *g, const int16_t *p, uint64_t len)
{
	uint64_t w = __atomic_load_n(wpos(g), __ATOMIC_ACQUIRE), rd = __atomic_load_n(rpos(g), __ATOMIC_ACQUIRE);
	uint64_t used = w - rd < g->cap ? w - rd : g->cap, n = g->cap - used;
	if (len < n)
		n = len;
	int16_t *data = (int16_t *)(g->mem + ARING_HEADER);
	for (uint64_t i = 0; i < n; i++)
		data[(w + i) % g->cap] = p[i];
	__atomic_store_n(wpos(g), w + n, __ATOMIC_RELEASE);
	return n;
}

uint64_t aring_read(aring *g, int16_t *p, uint64_t len)
{
	uint64_t w = __atomic_load_n(wpos(g), __ATOMIC_ACQUIRE), rd = __atomic_load_n(rpos(g), __ATOMIC_ACQUIRE);
	if (w - rd > g->cap)
		rd = w - g->cap;
	uint64_t n = w - rd;
	if (len < n)
		n = len;
	const int16_t *data = (const int16_t *)(g->mem + ARING_HEADER);
	for (uint64_t i = 0; i < n; i++)
		p[i] = data[(rd + i) % g->cap];
	__atomic_store_n(rpos(g), rd + n, __ATOMIC_RELEASE);
	return n;
}

uint64_t aring_buffered(aring *g)
{
	uint64_t w = __atomic_load_n(wpos(g), __ATOMIC_ACQUIRE), rd = __atomic_load_n(rpos(g), __ATOMIC_ACQUIRE);
	return w - rd < g->cap ? w - rd : g->cap;
}

int aring_finished(aring *g) { return (__atomic_load_n(flags(g), __ATOMIC_ACQUIRE) & ARING_EOF) != 0; }

void aring_finish(aring *g) { __atomic_store_n(flags(g), ARING_EOF, __ATOMIC_RELEASE); }
