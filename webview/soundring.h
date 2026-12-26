/* The sound of web pages on its way to phone-audiod (14-tui-route-and-app-
 * framework.md §5, 20-audio.md §3.1). kariosink, the GStreamer audio sink
 * of phone-webview's web processes, connects to the socket kario-sound in
 * $XDG_RUNTIME_DIR (the app's web run directory), which phone-webview
 * serves, and as a page's sound starts asks it for a ring: a sealed memfd
 * laid out as audio/ring.go's, which phone-audiod makes for the shell and
 * reads (phone-webview passes the shell's on, sound.c). Plain C without
 * GLib: the Shell's TestWebSoundRing builds soundring_test.c and checks it
 * against audio/ring.go.
 *
 * The ring (little endian, as audio/ring.go):
 *   0 magic "PRNG"   4 version (1)   8 rate   12 capacity in frames
 *   16 write position (u64, frames ever written; the producer's)
 *   24 read position (u64, frames ever read; the consumer's)
 *   32 flags (u32): 1 = the producer has finished
 *   64 the samples, 48 kHz mono S16
 * Neither side trusts the other's positions: indices are taken modulo the
 * capacity mapped, so a peer can garble its own sound but not make the
 * other side read or write out of bounds.
 *
 * The socket (SOCK_SEQPACKET, a message a packet):
 *   sink -> phone-webview   open    a ring for the sound starting
 *                           close   the ring given back (so is the connection's end)
 *                           stalled the ring given back unread: the page's media is to pause
 *   phone-webview -> sink   ring    with the ring's memfd (SCM_RIGHTS)
 *                           none    no ring for it */
#pragma once

#ifndef _GNU_SOURCE
#error "soundring.h needs _GNU_SOURCE before the first include (memfd_create, the file seals)"
#endif

#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <unistd.h>

#define SOUND_RING_HEADER 64
#define SOUND_RING_MAGIC 0x474e5250u
#define SOUND_RING_RATE 48000
#define SOUND_RING_MAX_SECS 10
#define SOUND_RING_EOF 1u
/* phone-audiod reads a ring a mix tick at a time (audio.Frame, 20 ms). */
#define SOUND_RING_TICK (SOUND_RING_RATE / 50)
#define SOUND_SOCKET "kario-sound"

struct sound_ring {
    uint8_t *mem; /* NULL when none is mapped */
    size_t size;
    uint64_t cap; /* frames */
};

static inline uint64_t *sound_ring_wpos(struct sound_ring *r) { return (uint64_t *)(r->mem + 16); }
static inline uint64_t *sound_ring_rpos(struct sound_ring *r) { return (uint64_t *)(r->mem + 24); }
static inline uint32_t *sound_ring_flags(struct sound_ring *r) { return (uint32_t *)(r->mem + 32); }

/* sound_ring_new makes a sealed ring of cap frames as audio.NewRingFile
 * does: its memfd, or -1 and errno. */
static inline int sound_ring_new(const char *name, uint32_t cap) {
    if (cap == 0 || cap > SOUND_RING_RATE * SOUND_RING_MAX_SECS) {
        errno = EINVAL;
        return -1;
    }
    int fd = memfd_create(name, MFD_CLOEXEC | MFD_ALLOW_SEALING);
    if (fd < 0)
        return -1;
    uint32_t head[4] = {SOUND_RING_MAGIC, 1, SOUND_RING_RATE, cap};
    if (ftruncate(fd, (off_t)(SOUND_RING_HEADER + 2 * (size_t)cap)) < 0 || pwrite(fd, head, sizeof head, 0) != (ssize_t)sizeof head ||
        fcntl(fd, F_ADD_SEALS, F_SEAL_SHRINK | F_SEAL_GROW | F_SEAL_SEAL) < 0) {
        int e = errno;
        close(fd);
        errno = e;
        return -1;
    }
    return fd;
}

/* sound_ring_map maps fd, a ring a peer handed over, as audio.MapRing
 * does, and wants it at 48 kHz: 0, or -1 and *why for a memfd that could
 * shrink under the mapping (not sealed against it), has a size no ring
 * has, or whose header is not a ring's of that size. */
static inline int sound_ring_map(struct sound_ring *r, int fd, const char **why) {
    int seals = fcntl(fd, F_GET_SEALS);
    if (seals < 0 || !(seals & F_SEAL_SHRINK)) {
        *why = "the ring is not sealed against shrinking";
        return -1;
    }
    struct stat st;
    if (fstat(fd, &st) < 0 || st.st_size < SOUND_RING_HEADER + 2 ||
        st.st_size > SOUND_RING_HEADER + 2 * SOUND_RING_RATE * SOUND_RING_MAX_SECS) {
        *why = "the ring has a size no ring has";
        return -1;
    }
    size_t size = (size_t)st.st_size;
    uint8_t *mem = mmap(NULL, size, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
    if (mem == MAP_FAILED) {
        *why = "the ring cannot be mapped";
        return -1;
    }
    uint32_t head[4];
    memcpy(head, mem, sizeof head);
    if (head[0] != SOUND_RING_MAGIC || head[1] != 1 || head[3] == 0 || SOUND_RING_HEADER + 2 * (uint64_t)head[3] != size) {
        munmap(mem, size);
        *why = "not a sound ring";
        return -1;
    }
    if (head[2] != SOUND_RING_RATE) {
        munmap(mem, size);
        *why = "a ring of another rate";
        return -1;
    }
    r->mem = mem, r->size = size, r->cap = head[3];
    return 0;
}

static inline void sound_ring_unmap(struct sound_ring *r) {
    if (r->mem)
        munmap(r->mem, r->size);
    r->mem = NULL;
}

/* sound_ring_write (the producer) copies as many of the n samples at p as
 * fit while at most ahead frames (the capacity at most) wait for the
 * reader, and returns that count. A read position past the write position,
 * which only a peer can leave, moves the write position up to it. */
static inline uint64_t sound_ring_write(struct sound_ring *r, const int16_t *p, uint64_t n, uint64_t ahead) {
    uint64_t w = __atomic_load_n(sound_ring_wpos(r), __ATOMIC_ACQUIRE), rd = __atomic_load_n(sound_ring_rpos(r), __ATOMIC_ACQUIRE);
    if ((int64_t)(w - rd) < 0)
        w = rd;
    uint64_t used = w - rd < r->cap ? w - rd : r->cap;
    if (ahead > r->cap)
        ahead = r->cap;
    uint64_t room = used < ahead ? ahead - used : 0;
    if (n > room)
        n = room;
    int16_t *data = (int16_t *)(r->mem + SOUND_RING_HEADER);
    for (uint64_t i = 0; i < n; i++)
        data[(w + i) % r->cap] = p[i];
    __atomic_store_n(sound_ring_wpos(r), w + n, __ATOMIC_RELEASE);
    return n;
}

/* sound_ring_delay is how many of the frames written the reader has not
 * read, the capacity at most. */
static inline uint64_t sound_ring_delay(struct sound_ring *r) {
    uint64_t w = __atomic_load_n(sound_ring_wpos(r), __ATOMIC_ACQUIRE), rd = __atomic_load_n(sound_ring_rpos(r), __ATOMIC_ACQUIRE);
    if ((int64_t)(w - rd) < 0)
        return 0;
    return w - rd < r->cap ? w - rd : r->cap;
}

/* sound_ring_drop (the producer) takes back what the reader has not read
 * but a tick's worth, which a read under way may be taking: the write
 * position goes back to there, and nothing the reader reads next is one
 * of the frames taken back. */
static inline void sound_ring_drop(struct sound_ring *r) {
    uint64_t w = __atomic_load_n(sound_ring_wpos(r), __ATOMIC_ACQUIRE), rd = __atomic_load_n(sound_ring_rpos(r), __ATOMIC_ACQUIRE);
    if ((int64_t)(w - rd) > SOUND_RING_TICK)
        __atomic_store_n(sound_ring_wpos(r), rd + SOUND_RING_TICK, __ATOMIC_RELEASE);
}

/* sound_ring_read (the consumer, phone-audiod's side) copies up to n of
 * the samples waiting to p and returns that count, as RingBuf.Read. */
static inline uint64_t sound_ring_read(struct sound_ring *r, int16_t *p, uint64_t n) {
    uint64_t w = __atomic_load_n(sound_ring_wpos(r), __ATOMIC_ACQUIRE), rd = __atomic_load_n(sound_ring_rpos(r), __ATOMIC_ACQUIRE);
    if (w - rd > r->cap)
        rd = w - r->cap;
    if (n > w - rd)
        n = w - rd;
    const int16_t *data = (const int16_t *)(r->mem + SOUND_RING_HEADER);
    for (uint64_t i = 0; i < n; i++)
        p[i] = data[(rd + i) % r->cap];
    __atomic_store_n(sound_ring_rpos(r), rd + n, __ATOMIC_RELEASE);
    return n;
}

static inline void sound_ring_finish(struct sound_ring *r) { __atomic_store_n(sound_ring_flags(r), SOUND_RING_EOF, __ATOMIC_RELEASE); }

static inline int sound_ring_finished(struct sound_ring *r) {
    return (__atomic_load_n(sound_ring_flags(r), __ATOMIC_ACQUIRE) & SOUND_RING_EOF) != 0;
}

/* sound_socket_addr is the address of the sound socket in dir. Where its
 * path does not fit sun_path it goes through /proc/self/fd and *dirfd,
 * which the caller closes once bound or connected (-1: none opened). */
static inline int sound_socket_addr(struct sockaddr_un *a, const char *dir, int *dirfd) {
    memset(a, 0, sizeof *a);
    a->sun_family = AF_UNIX;
    *dirfd = -1;
    if (!dir || !*dir) {
        errno = ENOENT;
        return -1;
    }
    if (snprintf(a->sun_path, sizeof a->sun_path, "%s/%s", dir, SOUND_SOCKET) < (int)sizeof a->sun_path)
        return 0;
    *dirfd = open(dir, O_PATH | O_DIRECTORY | O_CLOEXEC);
    if (*dirfd < 0)
        return -1;
    snprintf(a->sun_path, sizeof a->sun_path, "/proc/self/fd/%d/%s", *dirfd, SOUND_SOCKET);
    return 0;
}

/* sound_connect is a connection to the sound socket in dir, or -1 and
 * errno. */
static inline int sound_connect(const char *dir) {
    struct sockaddr_un a;
    int dirfd, s = -1;
    if (sound_socket_addr(&a, dir, &dirfd) < 0)
        return -1;
    s = socket(AF_UNIX, SOCK_SEQPACKET | SOCK_CLOEXEC, 0);
    if (s >= 0 && connect(s, (struct sockaddr *)&a, sizeof a) < 0) {
        int e = errno;
        close(s);
        s = -1;
        errno = e;
    }
    if (dirfd >= 0) {
        int e = errno;
        close(dirfd);
        errno = e;
    }
    return s;
}

/* sound_listen binds the sound socket in dir, one left over taken away,
 * and listens on it, not blocking: the socket, or -1 and errno. */
static inline int sound_listen(const char *dir) {
    struct sockaddr_un a;
    int dirfd;
    if (sound_socket_addr(&a, dir, &dirfd) < 0)
        return -1;
    int s = socket(AF_UNIX, SOCK_SEQPACKET | SOCK_CLOEXEC | SOCK_NONBLOCK, 0);
    if (s >= 0) {
        unlink(a.sun_path);
        if (bind(s, (struct sockaddr *)&a, sizeof a) < 0 || listen(s, 16) < 0) {
            int e = errno;
            close(s);
            s = -1;
            errno = e;
        }
    }
    if (dirfd >= 0) {
        int e = errno;
        close(dirfd);
        errno = e;
    }
    return s;
}

/* sound_send sends msg, with fd (SCM_RIGHTS) unless it is -1: 0, or -1
 * and errno. */
static inline int sound_send(int s, const char *msg, int fd) {
    char ctl[CMSG_SPACE(sizeof(int))];
    memset(ctl, 0, sizeof ctl);
    struct iovec iov = {(void *)msg, strlen(msg)};
    struct msghdr m = {.msg_iov = &iov, .msg_iovlen = 1};
    if (fd >= 0) {
        m.msg_control = ctl, m.msg_controllen = sizeof ctl;
        struct cmsghdr *c = CMSG_FIRSTHDR(&m);
        c->cmsg_level = SOL_SOCKET, c->cmsg_type = SCM_RIGHTS, c->cmsg_len = CMSG_LEN(sizeof(int));
        memcpy(CMSG_DATA(c), &fd, sizeof(int));
    }
    return sendmsg(s, &m, MSG_NOSIGNAL) == (ssize_t)iov.iov_len ? 0 : -1;
}

/* sound_recv takes the next message into buf (len bytes, a NUL after it)
 * and its first fd into *fd (-1: none; any others are closed), waiting
 * up to ms for it (ms < 0: it is there): the message's length, 0 at the
 * connection's end, or -1 and errno (ETIMEDOUT: none came). */
static inline int sound_recv(int s, char *buf, size_t len, int *fd, int ms) {
    *fd = -1;
    if (ms >= 0) {
        struct pollfd p = {s, POLLIN, 0};
        int k = poll(&p, 1, ms);
        if (k <= 0) {
            if (k == 0)
                errno = ETIMEDOUT;
            return -1;
        }
    }
    char ctl[CMSG_SPACE(4 * sizeof(int))];
    struct iovec iov = {buf, len - 1};
    struct msghdr m = {.msg_iov = &iov, .msg_iovlen = 1, .msg_control = ctl, .msg_controllen = sizeof ctl};
    ssize_t n = recvmsg(s, &m, MSG_CMSG_CLOEXEC);
    if (n < 0)
        return -1;
    buf[n] = 0;
    for (struct cmsghdr *c = CMSG_FIRSTHDR(&m); c; c = CMSG_NXTHDR(&m, c)) {
        if (c->cmsg_level != SOL_SOCKET || c->cmsg_type != SCM_RIGHTS)
            continue;
        int fds[4];
        size_t k = (c->cmsg_len - CMSG_LEN(0)) / sizeof(int);
        memcpy(fds, CMSG_DATA(c), k * sizeof(int));
        for (size_t i = 0; i < k; i++) {
            if (*fd < 0)
                *fd = fds[i];
            else
                close(fds[i]);
        }
    }
    return (int)n;
}

/* sound_ring_ask asks phone-webview over s for a ring, waiting up to ms
 * for it, and maps it into r: 0, or -1 and *why. */
static inline int sound_ring_ask(int s, struct sound_ring *r, int ms, const char **why) {
    char buf[64];
    int fd;
    if (sound_send(s, "open", -1) < 0) {
        *why = "phone-webview is gone";
        return -1;
    }
    int n = sound_recv(s, buf, sizeof buf, &fd, ms);
    if (n <= 0) {
        *why = n == 0 ? "phone-webview is gone" : errno == ETIMEDOUT ? "phone-webview did not answer" : "phone-webview's answer was lost";
        return -1;
    }
    if (strcmp(buf, "ring") || fd < 0) {
        if (fd >= 0)
            close(fd);
        *why = "phone-webview has none for it";
        return -1;
    }
    int ok = sound_ring_map(r, fd, why);
    close(fd);
    return ok;
}
