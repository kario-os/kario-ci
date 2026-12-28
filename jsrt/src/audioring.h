/* An audio stream's shared ring as kario-jsrt maps it (files.c, the
 * AudioRing), laid out as audio/ring.go writes it: a header of 64 bytes
 * (magic, version, the capacity in frames, the write and read positions,
 * the flags) and the frames after it. The stream's other side writes and
 * reads the same memory at any time, so past aring_attach's checks
 * nothing in the header is trusted: each operation reads the positions
 * once and takes them modulo the capacity it attached with. No engine
 * here, so the fuzz harness (fuzz_ring.c) links it as it is. */
#ifndef KARIO_AUDIORING_H
#define KARIO_AUDIORING_H

#include <stddef.h>
#include <stdint.h>

#define ARING_HEADER 64
#define ARING_MAGIC 0x474e5250u
#define ARING_RATE 48000
#define ARING_MAX_SECS 10
#define ARING_EOF 1u

typedef struct {
	uint8_t *mem; /* NULL once unmapped */
	size_t size;
	uint64_t cap; /* frames */
} aring;

/* aring_size is how much of fd, the memfd an audio stream's reply hands
 * over, to map: 0 and *why for one that could shrink under the mapping
 * (not sealed against it) or has a size no ring has. */
size_t aring_size(int fd, const char **why);

/* aring_attach makes g the ring in the size bytes at mem, mapped from such
 * a memfd, when their header is a ring's of that size: 0, else -1 and
 * *why. */
int aring_attach(aring *g, uint8_t *mem, size_t size, const char **why);

/* aring_write copies as many of the n samples at p as fit at the write
 * position and moves it past them; aring_read copies at most n of those
 * waiting at the read position to p and moves it past them. Each returns
 * the count. */
uint64_t aring_write(aring *g, const int16_t *p, uint64_t n);
uint64_t aring_read(aring *g, int16_t *p, uint64_t n);

/* aring_buffered is how many frames wait, at most the capacity. */
uint64_t aring_buffered(aring *g);
int aring_finished(aring *g);
void aring_finish(aring *g);

#endif
