/*
 * The web processes' sound (soundring.h). kariosink, their GStreamer audio
 * sink, is in gstreamer-1.0 beside phone-webview, which sound_plugins puts
 * on the GStreamer plugin path of its own environment, the web processes'.
 *
 * sound_start serves the sound socket in $XDG_RUNTIME_DIR. A sink's open
 * goes to the shell as "sound" with the origin of the page it is taken to
 * be of (pick), and the ring the shell has phone-audiod make for it comes
 * back to the sink. Its close, its stalled (its page's media is paused
 * then), its connection's end, another page committing in the view and
 * the view's close go to the shell as "sound-close" (phone-webview.c's
 * protocol). A shell that does not answer
 * within ANSWER_MS (one from before the route) is asked no more until it
 * answers something: the sinks get none at once, and pages play silently
 * at their pace.
 *
 * The debug word fake-audiod serves the rings here instead: a fake
 * phone-audiod that makes rings as audio/ring.go does, reads them at their
 * pace as phone-audiod does, and says what it heard.
 */
#define _GNU_SOURCE
#include <math.h>
#include <stdlib.h>

#include <glib-unix.h>

#include "soundring.h"
#include "view.h"

void sound_plugins(void) {
    char *exe = g_file_read_link("/proc/self/exe", NULL);
    if (!exe)
        return;
    char *bin = g_path_get_dirname(exe);
    char *dir = g_build_filename(bin, "gstreamer-1.0", NULL);
    if (g_file_test(dir, G_FILE_TEST_IS_DIR)) {
        /* GStreamer reads GST_PLUGIN_PATH_1_0 instead where it is set. */
        const char *var = g_getenv("GST_PLUGIN_PATH_1_0") ? "GST_PLUGIN_PATH_1_0" : "GST_PLUGIN_PATH";
        const char *was = g_getenv(var);
        char *path = was && *was ? g_strconcat(dir, G_SEARCHPATH_SEPARATOR_S, was, NULL) : g_strdup(dir);
        g_setenv(var, path, TRUE);
        g_free(path);
    }
    g_free(dir);
    g_free(bin);
    g_free(exe);
}

/* phone-audiod's (programs/audiod): rings of 2 s, read a mix tick at a
 * time. */
#define FAKE_RING (SOUND_RING_RATE * 2)
#define MAX_CLIENTS 64
/* What the fake counts as the sound: from the first sample at -40 dBFS
 * or louder to the last. */
#define LOUD 328
/* How long a sink's open waits for the shell's ring, from its coming:
 * within kariosink's ASK_MS, so the sink hears none rather than nothing.
 * Of it, an open no view can be told for waits up to VIEW_WAIT_MS for
 * WebKit to say which view plays audio. */
#define ANSWER_MS 1500
#define VIEW_WAIT_MS 500

struct heard {
    guint64 frames, cross, first, last;
    guint64 cross_first, cross_last;
    double sq, sq_first, sq_last;
    int peak, prev;
    gboolean loud;
};

/* Where a sink's open is: none, waiting for a view to take it for, for
 * the shell's ring, or open with it. */
enum { IDLE, VIEW_WAIT, SHELL_WAIT, OPEN };

struct client {
    int sock, pid;
    /* The route: the sound's number with the shell (0: none), its view,
     * where it is, when it came and the source ending its wait. */
    int id, view, state;
    gint64 asked_at;
    guint wait;
    /* The fake's. */
    int no;
    guint tick;
    struct sound_ring ring;
    gint64 read_at;
    struct heard h;
};

static GPtrArray *clients;
static int rings, sounds;
static gboolean fake, silent;

static void hear(struct heard *h, const int16_t *p, guint64 n) {
    for (guint64 i = 0; i < n; i++, h->frames++) {
        int v = p[i], a = abs(v);
        if ((v < 0) != (h->prev < 0))
            h->cross++;
        h->prev = v;
        h->sq += (double)v * v;
        if (a > h->peak)
            h->peak = a;
        if (a < LOUD)
            continue;
        if (!h->loud) {
            h->loud = TRUE;
            h->first = h->frames, h->sq_first = h->sq - (double)v * v, h->cross_first = h->cross;
        }
        h->last = h->frames, h->sq_last = h->sq, h->cross_last = h->cross;
    }
}

static void take(struct client *c, guint64 want) {
    static int16_t buf[SOUND_RING_TICK];
    while (want > 0) {
        guint64 n = sound_ring_read(&c->ring, buf, MIN(want, G_N_ELEMENTS(buf)));
        if (!n)
            break;
        hear(&c->h, buf, n);
        want -= n;
    }
}

/* As phone-audiod, it reads what has come of what the time since the
 * last read would play; what has not come it does not wait for. */
static gboolean on_tick(gpointer data) {
    struct client *c = data;
    guint64 want = (guint64)(g_get_monotonic_time() - c->read_at) * SOUND_RING_RATE / G_USEC_PER_SEC;
    c->read_at += (gint64)(want * G_USEC_PER_SEC / SOUND_RING_RATE);
    take(c, want);
    return G_SOURCE_CONTINUE;
}

static void give_back(struct client *c, const char *how) {
    if (!c->ring.mem)
        return;
    g_source_remove(c->tick);
    take(c, c->ring.cap);
    struct heard *h = &c->h;
    if (h->loud) {
        guint64 span = h->last - h->first + 1;
        fprintf(stderr,
                "phone-webview: fake audiod: ring %d (pid %d) %s: %" G_GUINT64_FORMAT " frames read, the sound from frame %" G_GUINT64_FORMAT
                " for %" G_GUINT64_FORMAT " frames, peak %d, rms %.0f, %.0f Hz\n",
                c->no, c->pid, how, h->frames, h->first, span, h->peak, sqrt((h->sq_last - h->sq_first) / (double)span),
                (double)(h->cross_last - h->cross_first) / 2 / ((double)span / SOUND_RING_RATE));
    } else {
        fprintf(stderr, "phone-webview: fake audiod: ring %d (pid %d) %s: %" G_GUINT64_FORMAT " frames read, all silence\n", c->no,
                c->pid, how, h->frames);
    }
    sound_ring_unmap(&c->ring);
}

static void answer(struct client *c, const char *msg, int fd) {
    if (sound_send(c->sock, msg, fd) < 0)
        fprintf(stderr, "phone-webview: sound of pid %d: the answer \"%s\" was lost: %s\n", c->pid, msg, g_strerror(errno));
}

static void open_ring(struct client *c) {
    const char *why = NULL;
    int fd = -1;
    if (c->ring.mem)
        why = "it has one";
    else if ((fd = sound_ring_new("phone-audio-web", FAKE_RING)) < 0)
        why = g_strerror(errno);
    else if (sound_ring_map(&c->ring, fd, &why) < 0)
        ;
    else if (sound_send(c->sock, "ring", fd) < 0)
        why = g_strerror(errno), sound_ring_unmap(&c->ring);
    if (fd >= 0)
        close(fd);
    if (why) {
        fprintf(stderr, "phone-webview: fake audiod: no ring for pid %d: %s\n", c->pid, why);
        answer(c, "none", -1);
        return;
    }
    c->no = ++rings;
    c->h = (struct heard){0};
    c->read_at = g_get_monotonic_time();
    c->tick = g_timeout_add(1000 * SOUND_RING_TICK / SOUND_RING_RATE, on_tick, c);
    fprintf(stderr, "phone-webview: fake audiod: ring %d (pid %d) handed out\n", c->no, c->pid);
}

static void stop_wait(struct client *c) {
    if (c->wait)
        g_source_remove(c->wait);
    c->wait = 0;
}

/* close_sound ends the client's sound: the shell is told unless it never
 * heard of it, and a sink still waiting hears none. */
static void close_sound(struct client *c, const char *why) {
    stop_wait(c);
    if (c->state == SHELL_WAIT || c->state == VIEW_WAIT)
        answer(c, "none", -1);
    if (c->state == SHELL_WAIT || c->state == OPEN) {
        char msg[96];
        snprintf(msg, sizeof msg, "{\"t\":\"sound-close\",\"view\":%d,\"id\":%d}", c->view, c->id);
        send_json(msg);
        fprintf(stderr, "phone-webview: view %d: sound %d (pid %d) closed: %s\n", c->view, c->id, c->pid, why);
    }
    c->state = IDLE, c->id = 0;
}

/* holds: another web process's sound of the view is under way. */
static gboolean holds(struct view *v, int pid) {
    for (guint i = 0; i < clients->len; i++) {
        struct client *o = g_ptr_array_index(clients, i);
        if (o->pid != pid && o->view == v->id && (o->state == SHELL_WAIT || o->state == OPEN))
            return TRUE;
    }
    return FALSE;
}

/* pick is the view whose page a sink's sound is taken to be of, and how it
 * was told, or NULL. WebKit names no web process of a view: the one whose
 * last sound came from the sink's process; else of the views WebKit says
 * play audio, the one that started last, but one with another process's
 * sound under way; else the only view there is. */
static struct view *pick(struct client *c, const char **how) {
    const GPtrArray *views = view_list();
    if (!views || !views->len)
        return NULL;
    struct view *best = NULL;
    for (guint i = 0; i < views->len; i++) {
        struct view *v = g_ptr_array_index(views, i);
        if (c->pid > 0 && v->sound_pid == c->pid) {
            *how = "its process's sound before";
            return v;
        }
        if (v->playing_since && !holds(v, c->pid) && (!best || v->playing_since > best->playing_since))
            best = v;
    }
    if (best) {
        *how = "it plays audio";
        return best;
    }
    if (views->len == 1) {
        *how = "the only view";
        return g_ptr_array_index(views, 0);
    }
    return NULL;
}

static gboolean on_no_answer(gpointer data) {
    struct client *c = data;
    c->wait = 0;
    if (!silent)
        fprintf(stderr, "phone-webview: the shell did not answer sound %d within %d ms: pages play silently until it answers\n", c->id,
                ANSWER_MS);
    silent = TRUE;
    close_sound(c, "the shell did not answer");
    return G_SOURCE_REMOVE;
}

static void ask_shell(struct client *c, struct view *v, const char *how) {
    stop_wait(c);
    v->sound_pid = c->pid;
    c->view = v->id, c->id = ++sounds, c->state = SHELL_WAIT;
    char *origin = json_quote(v->origin);
    char *msg = g_strdup_printf("{\"t\":\"sound\",\"view\":%d,\"id\":%d,\"origin\":%s}", v->id, c->id, origin);
    send_json(msg);
    g_free(msg), g_free(origin);
    fprintf(stderr, "phone-webview: view %d: sound %d of pid %d (%s) asked of the shell\n", v->id, c->id, c->pid, how);
    gint64 left = ANSWER_MS - (g_get_monotonic_time() - c->asked_at) / 1000;
    c->wait = g_timeout_add((guint)MAX(left, 100), on_no_answer, c);
}

static gboolean on_view_wait(gpointer data) {
    struct client *c = data;
    c->wait = 0;
    const char *how;
    struct view *v = pick(c, &how);
    if (v) {
        ask_shell(c, v, how);
    } else {
        fprintf(stderr, "phone-webview: sound of pid %d: no view of it plays audio: none\n", c->pid);
        close_sound(c, "no view");
    }
    return G_SOURCE_REMOVE;
}

static void route_open(struct client *c) {
    if (c->state != IDLE) {
        fprintf(stderr, "phone-webview: sound of pid %d: asked again while it has one\n", c->pid);
        answer(c, "none", -1);
        return;
    }
    if (silent) {
        answer(c, "none", -1);
        return;
    }
    c->asked_at = g_get_monotonic_time();
    c->state = VIEW_WAIT;
    const char *how;
    struct view *v = pick(c, &how);
    if (v)
        ask_shell(c, v, how);
    else
        c->wait = g_timeout_add(VIEW_WAIT_MS, on_view_wait, c);
}

void sound_view_playing(struct view *v) {
    if (!clients || !v->playing_since)
        return;
    for (guint i = 0; i < clients->len; i++) {
        struct client *c = g_ptr_array_index(clients, i);
        const char *how;
        struct view *to = c->state == VIEW_WAIT ? pick(c, &how) : NULL;
        if (to)
            ask_shell(c, to, how);
    }
}

void sound_view_left(struct view *v, const char *why) {
    if (!clients)
        return;
    for (guint i = 0; i < clients->len; i++) {
        struct client *c = g_ptr_array_index(clients, i);
        if (c->view == v->id && (c->state == SHELL_WAIT || c->state == OPEN))
            close_sound(c, why);
    }
}

void sound_answer(int view, int id, int fd, const char *error) {
    silent = FALSE;
    struct client *c = NULL;
    for (guint i = 0; clients && i < clients->len && !c; i++) {
        struct client *o = g_ptr_array_index(clients, i);
        if (o->state == SHELL_WAIT && o->id == id && o->view == view)
            c = o;
    }
    if (!c) {
        if (fd >= 0)
            close(fd);
        return;
    }
    stop_wait(c);
    if (fd < 0) {
        fprintf(stderr, "phone-webview: view %d: no ring for sound %d (pid %d): %s\n", view, id, c->pid, error ? error : "none given");
        answer(c, "none", -1);
        c->state = IDLE, c->id = 0;
        return;
    }
    answer(c, "ring", fd);
    close(fd);
    c->state = OPEN;
    fprintf(stderr, "phone-webview: view %d: sound %d (pid %d) plays into the shell's ring\n", view, id, c->pid);
}

/* stalled: phone-audiod read none of the ring the sink gave back; the
 * page that played it is paused, as a stream phone-audiod pauses (a call,
 * the media controls) is the user's to start again. */
static void stalled(struct client *c) {
    struct view *v = NULL;
    const GPtrArray *views = view_list();
    for (guint i = 0; views && i < views->len && !v; i++) {
        struct view *o = g_ptr_array_index(views, i);
        if (o->id == c->view)
            v = o;
    }
    if (fake)
        give_back(c, "given back stalled");
    else
        close_sound(c, "given back stalled");
    if (v) {
        fprintf(stderr, "phone-webview: view %d: its media paused, as its sound was not read\n", v->id);
        view_pause_media(v);
    }
}

static void drop(struct client *c) {
    if (fake)
        give_back(c, "left as its connection ended");
    else
        close_sound(c, "its connection ended");
    stop_wait(c);
    g_ptr_array_remove(clients, c);
    close(c->sock);
    g_free(c);
}

static gboolean on_client(gint fd, GIOCondition cond, gpointer data) {
    (void)fd, (void)cond;
    struct client *c = data;
    char buf[64];
    int got;
    int n = sound_recv(c->sock, buf, sizeof buf, &got, -1);
    if (got >= 0)
        close(got);
    if (n < 0 && (errno == EAGAIN || errno == EINTR))
        return G_SOURCE_CONTINUE;
    if (n <= 0) {
        drop(c);
        return G_SOURCE_REMOVE;
    }
    if (!strcmp(buf, "open") && fake)
        open_ring(c);
    else if (!strcmp(buf, "open"))
        route_open(c);
    else if (!strcmp(buf, "close") && fake)
        give_back(c, "given back");
    else if (!strcmp(buf, "close"))
        close_sound(c, "given back");
    else if (!strcmp(buf, "stalled"))
        stalled(c);
    return G_SOURCE_CONTINUE;
}

static gboolean on_accept(gint fd, GIOCondition cond, gpointer data) {
    (void)cond, (void)data;
    int s;
    while ((s = accept4(fd, NULL, NULL, SOCK_CLOEXEC | SOCK_NONBLOCK)) >= 0) {
        if (clients->len >= MAX_CLIENTS) {
            close(s);
            continue;
        }
        struct client *c = g_new0(struct client, 1);
        struct ucred cr;
        socklen_t len = sizeof cr;
        c->sock = s;
        c->pid = getsockopt(s, SOL_SOCKET, SO_PEERCRED, &cr, &len) == 0 ? cr.pid : -1;
        g_ptr_array_add(clients, c);
        g_unix_fd_add(s, G_IO_IN | G_IO_HUP | G_IO_ERR, on_client, c);
        if (fake)
            fprintf(stderr, "phone-webview: fake audiod: pid %d connected\n", c->pid);
    }
    return G_SOURCE_CONTINUE;
}

void sound_start(void) {
    fake = debug_word("fake-audiod");
    clients = g_ptr_array_new();
    const char *dir = g_getenv("XDG_RUNTIME_DIR");
    int l = sound_listen(dir);
    if (l < 0) {
        fprintf(stderr, "phone-webview: no sound socket in %s: %s\n", dir ? dir : "($XDG_RUNTIME_DIR unset)", g_strerror(errno));
        return;
    }
    g_unix_fd_add(l, G_IO_IN, on_accept, NULL);
    fprintf(stderr, "phone-webview: web pages' sound at %s/" SOUND_SOCKET "%s\n", dir, fake ? ", to a fake audiod" : "");
}
