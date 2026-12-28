#ifndef KARIO_HAL_FMQ_H
#define KARIO_HAL_FMQ_H

#include <stdatomic.h>
#include <stddef.h>
#include <stdint.h>

/* Android's fast message queue (system/libfmq), the synchronized
   read/write flavor with an event flag word, as an AIDL MQDescriptor
   hands it to the other process: one shared memory fd holding the read
   and write counters (bytes, never wrapping), the ring and the flag
   word, which both sides wake and wait on with a futex. Only the
   descriptor travels over binder. */

/* The grantors, in MQDescriptor's order. */
enum { FMQ_READ_PTR, FMQ_WRITE_PTR, FMQ_DATA, FMQ_EVENT_FLAG, FMQ_GRANTORS };

/* MQDescriptor.flags of the synchronized flavor (kSynchronizedReadWrite). */
#define FMQ_SYNCHRONIZED_READ_WRITE 1

struct fmq_grantor {
	int32_t fd_index;
	int32_t offset;
	int64_t extent;
};

struct fmq {
	int fd;
	size_t quantum; /* bytes an item */
	size_t size;    /* the ring's bytes */
	struct fmq_grantor grantor[FMQ_GRANTORS];
	void *map;
	size_t map_len;
	_Atomic uint64_t *read_ptr, *write_ptr;
	uint8_t *ring;
	_Atomic uint32_t *flag;
};

/* A queue of n items of quantum bytes in a sealed memfd of its own, laid
   out as libfmq lays out the one it makes: 0, or -errno. */
int fmq_create(struct fmq *q, size_t quantum, size_t n);
/* The queue another process made, from its descriptor: fd (taken: closed
   on failure and by fmq_close) and its grantors, all in that fd. reset
   zeroes the counters, as libfmq does for a queue made from a
   descriptor. 0, or -EINVAL for a descriptor that is not such a queue. */
int fmq_attach(struct fmq *q, int fd, const struct fmq_grantor *g, int ngrantors, size_t quantum, int reset);
void fmq_close(struct fmq *q);

/* Items; 0 also while the counters are not a queue's. */
size_t fmq_available_to_read(const struct fmq *q);
size_t fmq_available_to_write(const struct fmq *q);
/* Whether the counters are not a queue's (the other process wrote
   nonsense into them): reads and writes fail until fmq_flush. */
int fmq_broken(const struct fmq *q);
/* n items, all or none: 0; -EAGAIN when fewer are there (room for fewer);
   -EIO when the counters are not a queue's. */
int fmq_read(struct fmq *q, void *items, size_t n);
int fmq_write(struct fmq *q, const void *items, size_t n);
/* Drops what is there to read: mends a write counter more than the ring
   ahead (not one that is no whole number of items). */
void fmq_flush(struct fmq *q);

/* libfmq's EventFlag::wake: sets bits and wakes their waiters. 0, or -errno. */
int fmq_wake(struct fmq *q, uint32_t bits);
/* EventFlag::wait: until one of bits is set, then clears them: 0 with the
   ones set in *got; -ETIMEDOUT after timeout_ms (-1: no limit). */
int fmq_wait(struct fmq *q, uint32_t bits, int timeout_ms, uint32_t *got);

#endif
