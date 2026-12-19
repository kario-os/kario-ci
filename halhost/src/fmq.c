#define _GNU_SOURCE
#include "fmq.h"

#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <linux/futex.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <time.h>
#include <unistd.h>

#define ALIGN8(n) (((n) + 7) & ~(size_t)7)

static void unmap(struct fmq *q)
{
	if (q->map)
		munmap(q->map, q->map_len);
	q->map = NULL;
	q->read_ptr = q->write_ptr = NULL;
	q->ring = NULL;
	q->flag = NULL;
}

/* Maps q->fd as q->grantor says, all of it in one mapping. */
static int map(struct fmq *q)
{
	size_t len = 0;
	for (int i = 0; i < FMQ_GRANTORS; i++) {
		size_t end = (size_t)q->grantor[i].offset + (size_t)q->grantor[i].extent;
		if (end > len)
			len = end;
	}
	void *m = mmap(NULL, len, PROT_READ | PROT_WRITE, MAP_SHARED, q->fd, 0);
	if (m == MAP_FAILED)
		return -errno;
	q->map = m;
	q->map_len = len;
	q->read_ptr = (_Atomic uint64_t *)((uint8_t *)m + q->grantor[FMQ_READ_PTR].offset);
	q->write_ptr = (_Atomic uint64_t *)((uint8_t *)m + q->grantor[FMQ_WRITE_PTR].offset);
	q->ring = (uint8_t *)m + q->grantor[FMQ_DATA].offset;
	q->flag = (_Atomic uint32_t *)((uint8_t *)m + q->grantor[FMQ_EVENT_FLAG].offset);
	return 0;
}

int fmq_create(struct fmq *q, size_t quantum, size_t n)
{
	memset(q, 0, sizeof *q);
	q->fd = -1;
	if (!quantum || !n || n > (INT32_MAX - 64) / quantum)
		return -EINVAL;
	size_t size = quantum * n;
	/* MQDescriptor's default grantors: the counters, the ring, the flag
	   word, each at the word boundary after the one before. */
	q->grantor[FMQ_READ_PTR] = (struct fmq_grantor){0, 0, 8};
	q->grantor[FMQ_WRITE_PTR] = (struct fmq_grantor){0, 8, 8};
	q->grantor[FMQ_DATA] = (struct fmq_grantor){0, 16, (int64_t)size};
	q->grantor[FMQ_EVENT_FLAG] = (struct fmq_grantor){0, (int32_t)ALIGN8(16 + size), 4};
	q->quantum = quantum;
	q->size = size;
	long page = sysconf(_SC_PAGESIZE);
	size_t len = (ALIGN8(size) + 16 + 4 + (size_t)page - 1) & ~((size_t)page - 1);
	int fd = memfd_create("MessageQueue", MFD_CLOEXEC | MFD_ALLOW_SEALING);
	if (fd < 0)
		return -errno;
	/* The other process may not shrink it under our mapping. */
	if (ftruncate(fd, (off_t)len) < 0 || fcntl(fd, F_ADD_SEALS, F_SEAL_SHRINK | F_SEAL_GROW | F_SEAL_SEAL) < 0) {
		int err = -errno;
		close(fd);
		return err;
	}
	q->fd = fd;
	int ret = map(q);
	if (ret) {
		close(fd);
		q->fd = -1;
	}
	return ret;
}

int fmq_attach(struct fmq *q, int fd, const struct fmq_grantor *g, int ngrantors, size_t quantum, int reset)
{
	struct stat st;
	memset(q, 0, sizeof *q);
	q->fd = -1;
	int ok = fd >= 0 && ngrantors >= FMQ_GRANTORS && quantum > 0 && fstat(fd, &st) == 0;
	for (int i = 0; ok && i < FMQ_GRANTORS; i++) {
		ok = g[i].fd_index == 0 && g[i].offset >= 0 && g[i].offset % 8 == 0 && g[i].extent > 0 &&
		     g[i].extent <= st.st_size && g[i].offset <= st.st_size - g[i].extent;
		q->grantor[i] = g[i];
	}
	ok = ok && g[FMQ_READ_PTR].extent == 8 && g[FMQ_WRITE_PTR].extent == 8 && g[FMQ_EVENT_FLAG].extent == 4 &&
	     g[FMQ_DATA].extent % (int64_t)quantum == 0;
	if (!ok) {
		if (fd >= 0)
			close(fd);
		return -EINVAL;
	}
	q->fd = fd;
	q->quantum = quantum;
	q->size = (size_t)g[FMQ_DATA].extent;
	int ret = map(q);
	if (ret) {
		close(fd);
		q->fd = -1;
		return ret;
	}
	if (reset) {
		atomic_store_explicit(q->read_ptr, 0, memory_order_release);
		atomic_store_explicit(q->write_ptr, 0, memory_order_release);
	}
	return 0;
}

void fmq_close(struct fmq *q)
{
	unmap(q);
	if (q->fd >= 0)
		close(q->fd);
	q->fd = -1;
}

/* Bytes to read, or -1 when the counters are not a queue's. */
static int64_t readable(const struct fmq *q, uint64_t *rp, uint64_t *wp)
{
	*wp = atomic_load_explicit(q->write_ptr, memory_order_acquire);
	*rp = atomic_load_explicit(q->read_ptr, memory_order_acquire);
	if (*wp < *rp || *wp - *rp > q->size || *wp % q->quantum || *rp % q->quantum)
		return -1;
	return (int64_t)(*wp - *rp);
}

size_t fmq_available_to_read(const struct fmq *q)
{
	uint64_t r, w;
	int64_t n = readable(q, &r, &w);
	return n < 0 ? 0 : (size_t)n / q->quantum;
}

size_t fmq_available_to_write(const struct fmq *q)
{
	uint64_t r, w;
	int64_t n = readable(q, &r, &w);
	return n < 0 ? 0 : (q->size - (size_t)n) / q->quantum;
}

int fmq_broken(const struct fmq *q)
{
	uint64_t r, w;
	return readable(q, &r, &w) < 0;
}

int fmq_read(struct fmq *q, void *items, size_t n)
{
	uint64_t r, w;
	int64_t have = readable(q, &r, &w);
	if (have < 0)
		return -EIO;
	size_t bytes = n * q->quantum;
	if (n > q->size / q->quantum || (size_t)have < bytes)
		return -EAGAIN;
	size_t at = r % q->size, first = q->size - at < bytes ? q->size - at : bytes;
	memcpy(items, q->ring + at, first);
	memcpy((uint8_t *)items + first, q->ring, bytes - first);
	atomic_store_explicit(q->read_ptr, r + bytes, memory_order_release);
	return 0;
}

int fmq_write(struct fmq *q, const void *items, size_t n)
{
	uint64_t r, w;
	int64_t have = readable(q, &r, &w);
	if (have < 0)
		return -EIO;
	size_t bytes = n * q->quantum;
	if (n > q->size / q->quantum || q->size - (size_t)have < bytes)
		return -EAGAIN;
	size_t at = w % q->size, first = q->size - at < bytes ? q->size - at : bytes;
	memcpy(q->ring + at, items, first);
	memcpy(q->ring, (const uint8_t *)items + first, bytes - first);
	atomic_store_explicit(q->write_ptr, w + bytes, memory_order_release);
	return 0;
}

void fmq_flush(struct fmq *q)
{
	uint64_t w = atomic_load_explicit(q->write_ptr, memory_order_acquire);
	atomic_store_explicit(q->read_ptr, w - w % q->quantum, memory_order_release);
}

/* Not FUTEX_PRIVATE_FLAG: the word is shared with another process. */
static long futex(_Atomic uint32_t *word, int op, uint32_t val, const struct timespec *t, uint32_t bits)
{
	return syscall(SYS_futex, (void *)word, op, val, t, NULL, bits);
}

int fmq_wake(struct fmq *q, uint32_t bits)
{
	uint32_t old = atomic_fetch_or(q->flag, bits);
	if ((~old & bits) && futex(q->flag, FUTEX_WAKE_BITSET, INT_MAX, NULL, bits) < 0)
		return -errno;
	return 0;
}

int fmq_wait(struct fmq *q, uint32_t bits, int timeout_ms, uint32_t *got)
{
	struct timespec end, *endp = NULL;
	if (timeout_ms >= 0) {
		clock_gettime(CLOCK_MONOTONIC, &end);
		end.tv_sec += timeout_ms / 1000;
		end.tv_nsec += (long)(timeout_ms % 1000) * 1000000;
		if (end.tv_nsec >= 1000000000) {
			end.tv_sec++;
			end.tv_nsec -= 1000000000;
		}
		endp = &end;
	}
	*got = 0;
	for (;;) {
		uint32_t old = atomic_fetch_and(q->flag, ~bits);
		if (old & bits) {
			*got = old & bits;
			return 0;
		}
		/* FUTEX_WAIT_BITSET's time is CLOCK_MONOTONIC's, absolute. */
		if (futex(q->flag, FUTEX_WAIT_BITSET, old & ~bits, endp, bits) < 0 && errno != EAGAIN &&
		    errno != EINTR)
			return -errno;
	}
}
