/* How smoothly a view's frames come, as phone-webview writes it to its log
 * (webview.log on the phone, 45-6t-checklist.md §14.128). A view's frames
 * are taken in bursts, those that follow input and those that come without
 * any; frame_burst_text says of each how many frames came a second and how
 * evenly, as shell/websmooth_test.go's statsOf measures them in make
 * web-sandbox-test's container, and frame_gpu_text whether the web
 * processes compose on the GPU. Plain C without GLib: the Shell's
 * TestWebFrameStats builds framestats_test.c and compares it with statsOf.
 * Times are microseconds of one clock, never 0. */
#pragma once

#include <dirent.h>
#include <errno.h>
#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

/* A gap between two frames longer than 1.5 periods of a 60 Hz panel shows
 * as a stutter: statsOf's vsync*3/2, in nanoseconds. */
#define FRAME_STUTTER_NS (1000000000LL / 60 * 3 / 2)
/* A burst holds a minute of frames at 60 Hz; a full one is written and the
 * next begins. */
#define FRAME_BURST_MAX 3600
/* A burst after input ends FRAME_QUIET_US after the last input (a drag's
 * and a fling's steps come every 16 ms, a key held down repeats 30 times a
 * second) once that input has had its frame, or FRAME_WAIT_US after it had
 * none. A burst without input (an animation, a page loading) ends after
 * FRAME_REST_US without a frame. Any burst ends FRAME_LINE_US after it
 * began. */
#define FRAME_QUIET_US 250000
#define FRAME_WAIT_US 5000000
#define FRAME_REST_US 3000000
#define FRAME_LINE_US 60000000

struct frame_stats {
    int n;
    double fps, within;      /* frames a second; the share of gaps within FRAME_STUTTER_NS, % */
    int64_t p50, p95, worst; /* the gaps' median, 95th percentile and longest */
};

static inline int frame_cmp(const void *a, const void *b) {
    int64_t x = *(const int64_t *)a, y = *(const int64_t *)b;
    return (x > y) - (x < y);
}

/* statsOf: the n frames ts, which came between from and to. gaps has room
 * for n - 1 and is left sorted. */
static inline struct frame_stats frame_stats_of(const int64_t *ts, int n, int64_t from, int64_t to, int64_t *gaps) {
    struct frame_stats s = {.n = n, .fps = n / ((double)(to - from) / 1e6)};
    if (n < 2)
        return s;
    for (int k = 1; k < n; k++)
        gaps[k - 1] = ts[k] - ts[k - 1];
    qsort(gaps, n - 1, sizeof *gaps, frame_cmp);
    int ok = 0;
    for (int k = 0; k < n - 1; k++)
        ok += gaps[k] * 1000 <= FRAME_STUTTER_NS;
    s.within = 100 * (double)ok / (n - 1);
    s.p50 = gaps[(n - 1) / 2];
    s.p95 = gaps[(n - 1) * 95 / 100];
    s.worst = gaps[n - 2];
    return s;
}

struct frame_burst {
    int open;
    int64_t from;    /* its first input, or (without input) its first frame */
    int64_t input;   /* its last input, 0 in a burst without input */
    int64_t waiting; /* the first input since its last frame, 0 when none */
    int64_t copy;    /* its frames' copying into the surface */
    int n, waits;
    int handed; /* of its frames, those handed over in their buffers, not copied (view.c) */
    int64_t ts[FRAME_BURST_MAX];   /* when its frames came */
    int64_t wait[FRAME_BURST_MAX]; /* of each frame after input: since the first input before it */
};

static inline void frame_burst_reset(struct frame_burst *b) {
    b->open = 0;
    b->from = b->input = b->waiting = b->copy = 0;
    b->n = b->waits = b->handed = 0;
}

/* When the open burst ends unless more comes. */
static inline int64_t frame_burst_deadline(const struct frame_burst *b) {
    int64_t end;
    if (b->n >= FRAME_BURST_MAX)
        return b->ts[b->n - 1];
    if (b->input) {
        end = b->input + FRAME_QUIET_US;
        if (b->waiting && b->waiting + FRAME_WAIT_US > end)
            end = b->waiting + FRAME_WAIT_US;
    } else
        end = b->ts[b->n - 1] + FRAME_REST_US;
    return end < b->from + FRAME_LINE_US ? end : b->from + FRAME_LINE_US;
}

static inline int frame_burst_due(const struct frame_burst *b, int64_t now) {
    return b->open && now >= frame_burst_deadline(b);
}

/* Input came at now. True when the burst so far, one without input, ends
 * with it: write it (frame_burst_text, frame_burst_reset), then call again. */
static inline int frame_burst_input(struct frame_burst *b, int64_t now) {
    if (b->open && !b->input)
        return 1;
    if (!b->open) {
        b->open = 1;
        b->from = now;
    }
    b->input = now;
    if (!b->waiting)
        b->waiting = now;
    return 0;
}

/* A frame came at now, copied into the surface in copy, or handed over in
 * its buffer (its copy, a test's, not counted). True when the burst has
 * ended by now: write it. */
static inline int frame_burst_frame(struct frame_burst *b, int64_t now, int64_t copy, int handed) {
    if (!b->open) {
        b->open = 1;
        b->from = now;
    }
    if (b->n < FRAME_BURST_MAX) {
        b->ts[b->n++] = now;
        b->handed += handed != 0;
        if (b->waiting) {
            b->wait[b->waits++] = now - b->waiting;
            b->waiting = 0;
        }
    }
    if (!handed)
        b->copy += copy;
    return frame_burst_due(b, now);
}

__attribute__((format(printf, 4, 5))) static inline void frame_put(char *out, size_t len, size_t *k, const char *fmt,
                                                                     ...) {
    if (*k + 1 >= len)
        return;
    va_list ap;
    va_start(ap, fmt);
    int r = vsnprintf(out + *k, len - *k, fmt, ap);
    va_end(ap);
    if (r > 0)
        *k = *k + (size_t)r < len ? *k + (size_t)r : len - 1;
}

/* The burst's line, false when it is worth none: no frame, or a burst
 * without input of a single frame (a page that changes now and then).
 * Frames a second count from the first input after input, from the first
 * frame without. Sorts the burst's waits. */
static inline int frame_burst_text(struct frame_burst *b, char *out, size_t len) {
    static int64_t gaps[FRAME_BURST_MAX];
    if (b->n == 0 || (!b->input && b->n < 2))
        return 0;
    int64_t to = b->ts[b->n - 1];
    struct frame_stats s = frame_stats_of(b->ts, b->n, b->from, to, gaps);
    size_t k = 0;
    out[0] = 0;
    frame_put(out, len, &k, "%s, %d frame%s in %.2f s", b->input ? "after input" : "without input", s.n,
              s.n == 1 ? "" : "s", (to - b->from) / 1e6);
    if (s.n > 1) {
        if (!b->input)
            s.fps = (s.n - 1) / ((to - b->from) / 1e6);
        frame_put(out, len, &k,
                  ": %.1f a second, %.1f%% of gaps within 1.5 refresh periods (25 ms), median %.1f ms, 95th %.1f ms, "
                  "worst %.1f ms",
                  s.fps, s.within, s.p50 / 1e3, s.p95 / 1e3, s.worst / 1e3);
    }
    if (b->waits) {
        qsort(b->wait, b->waits, sizeof *b->wait, frame_cmp);
        frame_put(out, len, &k, "; input to the next frame: median %.1f ms, worst %.1f ms of %d",
                  b->wait[b->waits / 2] / 1e3, b->wait[b->waits - 1] / 1e3, b->waits);
    }
    if (b->waiting)
        frame_put(out, len, &k, "; the last input had no frame");
    if (b->handed < b->n)
        frame_put(out, len, &k, "; copy %.1f ms a frame", b->copy / 1e3 / (b->n - b->handed));
    else
        frame_put(out, len, &k, "; nothing copied");
    return 1;
}

static inline int frame_read(const char *path, char *buf, size_t len) {
    FILE *f = fopen(path, "re");
    if (!f)
        return 0;
    size_t n = fread(buf, 1, len - 1, f);
    fclose(f);
    buf[n] = 0;
    return n > 0;
}

/* How a burst's frames went on by DMA-BUF: all handed over, all copied, or
 * so many of them handed over. */
static inline void frame_way_text(const struct frame_burst *b, char *out, size_t len) {
    if (b->handed >= b->n)
        snprintf(out, len, "handed over");
    else if (!b->handed)
        snprintf(out, len, "copied");
    else
        snprintf(out, len, "%d of %d handed over", b->handed, b->n);
}

/* What composes the pages of the processes under ppid (WebKit's web and
 * network processes), proc being /proc's place: the GPU when one of them
 * has a DRM device open whose driver counts GPU time for it (the kernel's
 * fdinfo, drm-usage-stats.rst) and that time is not 0; the CPU when none
 * has one open, or none has used it. With dmabuf (how the frames went on:
 * frame_way_text) the frames come in buffers the web process can only fill
 * on the GPU (gpu.h), so with a device open the GPU, whatever its driver
 * counts; NULL: through shared memory. */
static inline void frame_gpu_text(char *out, size_t len, const char *proc, int ppid, const char *dmabuf) {
    char path[1024], why[1024] = "";
    struct {
        int pid;
        char comm[64], target[256], driver[32];
    } first = {0};
    long long clients[64], ns = 0;
    int nclients = 0, procs = 0, devices = 0, counted = 0, why_errno = 0;
    DIR *d = opendir(proc);
    if (!d) {
        snprintf(out, len, "composed on: not known (%s: %s)", proc, strerror(errno));
        return;
    }
    struct dirent *e;
    while ((e = readdir(d))) {
        char stat[512], comm[64];
        int parent;
        if (e->d_name[0] < '1' || e->d_name[0] > '9')
            continue;
        snprintf(path, sizeof path, "%s/%s/stat", proc, e->d_name);
        if (!frame_read(path, stat, sizeof stat))
            continue;
        char *open = strchr(stat, '('), *close = strrchr(stat, ')');
        if (!open || !close || close < open || sscanf(close + 1, " %*c %d", &parent) != 1 || parent != ppid)
            continue;
        size_t cl = (size_t)(close - open - 1) < sizeof comm ? (size_t)(close - open - 1) : sizeof comm - 1;
        memcpy(comm, open + 1, cl);
        comm[cl] = 0;
        procs++;
        snprintf(path, sizeof path, "%s/%s/fd", proc, e->d_name);
        DIR *fds = opendir(path);
        if (!fds) {
            why_errno = errno;
            strcpy(why, path);
            continue;
        }
        struct dirent *f;
        while ((f = readdir(fds))) {
            char target[256], info[4096], driver[32] = "?";
            long long client = -1, used = 0;
            int has = 0;
            ssize_t r = readlinkat(dirfd(fds), f->d_name, target, sizeof target - 1);
            if (r <= 0)
                continue;
            target[r] = 0;
            if (strncmp(target, "/dev/dri/", 9))
                continue;
            devices++;
            snprintf(path, sizeof path, "%s/%s/fdinfo/%s", proc, e->d_name, f->d_name);
            if (frame_read(path, info, sizeof info))
                for (char *l = info; *l; l = strchr(l, '\n') ? strchr(l, '\n') + 1 : l + strlen(l)) {
                    char *colon = strchr(l, ':');
                    long long v;
                    if (sscanf(l, "drm-driver: %31s", driver) == 1 || sscanf(l, "drm-client-id: %lld", &client) == 1)
                        continue;
                    if (!strncmp(l, "drm-engine-", 11) && strncmp(l, "drm-engine-capacity-", 20) && colon &&
                        sscanf(colon + 1, " %lld", &v) == 1) {
                        used += v;
                        has = 1;
                    }
                }
            int seen = 0;
            for (int k = 0; k < nclients; k++)
                seen |= client >= 0 && clients[k] == client;
            if (!seen) {
                if (client >= 0 && nclients < 64)
                    clients[nclients++] = client;
                ns += used;
                counted |= has;
            }
            if (!first.pid) {
                first.pid = atoi(e->d_name);
                strcpy(first.comm, comm);
                strcpy(first.target, target);
                strcpy(first.driver, driver);
            }
        }
        closedir(fds);
    }
    closedir(d);
    if (!procs)
        snprintf(out, len, "composed on: not known (no web process)");
    else if (!devices && why_errno)
        snprintf(out, len, "composed on: not known (%s: %s)", why, strerror(why_errno));
    else if (!devices && dmabuf)
        snprintf(out, len, "composed on: not known (frames by DMA-BUF, %s, but no web process has a GPU device open)",
                 dmabuf);
    else if (!devices)
        snprintf(out, len, "composed on the CPU: no web process has a GPU device open");
    else if (dmabuf && counted)
        snprintf(out, len, "composed on the GPU (frames by DMA-BUF), %s: %s %d has %s open (%s, %lld ms of GPU time so far)",
                 dmabuf, first.comm, first.pid, first.target, first.driver, ns / 1000000);
    else if (dmabuf)
        snprintf(out, len, "composed on the GPU (frames by DMA-BUF), %s: %s %d has %s open (%s, which counts no GPU time)",
                 dmabuf, first.comm, first.pid, first.target, first.driver);
    else if (counted && ns > 0)
        snprintf(out, len, "composed on the GPU: %s %d has %s open (%s, %lld ms of GPU time so far)", first.comm,
                 first.pid, first.target, first.driver, ns / 1000000);
    else if (counted)
        snprintf(out, len, "composed on the CPU: %s %d has %s open (%s, no GPU time so far)", first.comm, first.pid,
                 first.target, first.driver);
    else
        snprintf(out, len, "composed on: not known (%s %d has %s open (%s), which counts no GPU time)", first.comm,
                 first.pid, first.target, first.driver);
}
