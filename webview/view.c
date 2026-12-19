#define _GNU_SOURCE
#include "view.h"

#include <errno.h>
#include <fcntl.h>
#include <float.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/random.h>
#include <unistd.h>

#include <gst/gst.h>
#include <wayland-server.h>
#include <wpe/unstable/fdo-shm.h>
#include <wpe/unstable/fdo-dmabuf.h>

#include "gpu.h"
#include "scripts.h"

#define HEADER 32

/* A burst of frames ended: its line, and what composes the pages. */
static void burst_write(struct view *v) {
    char text[1024], gpu[2048];
    if (v->burst_end)
        g_source_remove(v->burst_end), v->burst_end = 0;
    if (frame_burst_text(&v->burst, text, sizeof text)) {
        frame_gpu_text(gpu, sizeof gpu, "/proc", getpid(), v->pool != NULL);
        fprintf(stderr, "phone-webview: view %d: %s; %s\n", v->id, text, gpu);
    }
    frame_burst_reset(&v->burst);
}

static gboolean burst_due(gpointer data);

static void burst_arm(struct view *v) {
    if (!v->burst.open)
        return;
    gint64 at = frame_burst_deadline(&v->burst), now = g_get_monotonic_time();
    if (v->burst_end && at >= v->burst_at)
        return;
    if (v->burst_end)
        g_source_remove(v->burst_end);
    v->burst_at = at;
    v->burst_end = g_timeout_add(at > now ? (guint)((at - now + 999) / 1000) : 0, burst_due, v);
}

static gboolean burst_due(gpointer data) {
    struct view *v = data;
    v->burst_end = 0;
    if (frame_burst_due(&v->burst, g_get_monotonic_time()))
        burst_write(v);
    else
        burst_arm(v);
    return G_SOURCE_REMOVE;
}

/* Input the page may move with: a key, a tap, a drag's step, a field's text. */
static void burst_input(struct view *v) {
    gint64 now = g_get_monotonic_time();
    if (frame_burst_input(&v->burst, now)) {
        burst_write(v);
        frame_burst_input(&v->burst, now);
    }
    burst_arm(v);
}

/* The surface: memfd, a 32-byte header ("PHSURF1\0", width, height, the
 * newest slot, the two slots' frame numbers), then two RGB slots (the
 * layout of fw/media/surface.go). Its size is sealed, so the renderer's
 * mapping stays valid. */
static void make_surface(struct view *v) {
    v->surface_len = HEADER + 2 * (size_t)v->w * v->h * 3;
    v->surface_fd = memfd_create("phone-webview", MFD_CLOEXEC | MFD_ALLOW_SEALING);
    if (v->surface_fd < 0 || ftruncate(v->surface_fd, v->surface_len) < 0) {
        perror("phone-webview: surface");
        exit(1);
    }
    fcntl(v->surface_fd, F_ADD_SEALS, F_SEAL_SHRINK | F_SEAL_GROW | F_SEAL_SEAL);
    v->surface = mmap(NULL, v->surface_len, PROT_READ | PROT_WRITE, MAP_SHARED, v->surface_fd, 0);
    if (v->surface == MAP_FAILED) {
        perror("phone-webview: mmap");
        exit(1);
    }
    memcpy(v->surface, "PHSURF1", 8);
    uint32_t wh[2] = {(uint32_t)v->w, (uint32_t)v->h};
    memcpy(v->surface + 8, wh, 8);
    char msg[128];
    snprintf(msg, sizeof msg, "{\"t\":\"surface\",\"view\":%d,\"w\":%d,\"h\":%d}", v->id, v->w, v->h);
    send_with_fd(msg, v->surface_fd);
}

static void send_state(struct view *v);

/* WebKit draws its next frame, and runs the page's animation frames, only
 * once the last one is complete: completed at once, an animated page draws
 * as fast as the CPU goes. A frame is complete when the panel has shown it
 * (the shell's presented, from the renderer's page flip), so frames come
 * at the panel's rate, whatever it is. Without that word within
 * PRESENT_WAIT_US (the renderer draws nothing of the view, the shell is
 * busy), or from a shell that gives none, a frame is complete a period of
 * the panel's rate (the shell's hz) after the last. A hidden view
 * completes none; shown again, it completes the one waiting at once. */
#define PRESENT_WAIT_US (100 * 1000)
#define DEFAULT_HZ 60

static gint64 period_us(const struct view *v) { return G_USEC_PER_SEC / (v->hz > 0 ? v->hz : DEFAULT_HZ); }

static gint64 present_wait_us(const struct view *v) { return MAX(PRESENT_WAIT_US, 3 * period_us(v)); }

static void complete_frame(struct view *v) {
    if (v->frame_done)
        g_source_remove(v->frame_done);
    v->frame_done = 0;
    v->waiting = FALSE;
    if (v->pool)
        wpe_view_backend_dmabuf_pool_fdo_dispatch_frame_complete(v->pool);
    else
        wpe_view_backend_exportable_fdo_dispatch_frame_complete(v->exportable);
}

static gboolean frame_due(gpointer data) {
    struct view *v = data;
    v->frame_done = 0;
    if (v->watchdog) {
        v->late = TRUE;
        v->frame_at = g_get_monotonic_time();
        if (++v->lates <= 3 || v->lates % 100 == 0)
            fprintf(stderr, "phone-webview: view %d: frame %u not presented in %d ms (%u times): paced by the panel's %d Hz until one is\n",
                    v->id, v->seq, (int)(present_wait_us(v) / 1000), v->lates, v->hz > 0 ? v->hz : DEFAULT_HZ);
    } else {
        v->frame_at = v->due;
    }
    complete_frame(v);
    return G_SOURCE_REMOVE;
}

/* Arms what completes the newest frame: the wait for the shell's word, or
 * the panel's next period after the last frame (at once when that is
 * past: the first frame after a rest waits for nothing). */
static void pace_frame(struct view *v) {
    if (!v->waiting || v->hidden || v->frame_done)
        return;
    gint64 now = g_get_monotonic_time();
    v->watchdog = v->presented && !v->late;
    v->due = v->watchdog ? now + present_wait_us(v) : MAX(v->frame_at + period_us(v), now);
    if (v->due > now) {
        v->frame_done = g_timeout_add_full(G_PRIORITY_HIGH, (guint)((v->due - now) / 1000), frame_due, v, NULL);
        return;
    }
    v->frame_at = now;
    complete_frame(v);
}

void view_panel(struct view *v, int hz, gboolean presented) {
    v->hz = hz > 0 ? MIN(hz, 1000) : DEFAULT_HZ;
    if (presented != v->presented)
        v->presented = presented, v->late = FALSE;
    if (v->frame_done && !(v->watchdog && presented)) {
        g_source_remove(v->frame_done);
        v->frame_done = 0;
        pace_frame(v);
    }
}

void view_presented(struct view *v, uint32_t seq) {
    v->late = FALSE;
    if (!v->waiting || (int32_t)(seq - v->seq) < 0)
        return;
    v->frame_at = g_get_monotonic_time();
    if (!v->hidden)
        complete_frame(v);
}

/* A frame from WebKit, bw x bh XRGB/ARGB little endian, its top row first
 * (a Wayland buffer's, a pool buffer's too), into the slot not shown,
 * which it returns. */
static uint32_t copy_frame(struct view *v, const uint8_t *px, int stride, int bw, int bh) {
    uint32_t latest = __atomic_load_n((uint32_t *)(v->surface + 16), __ATOMIC_ACQUIRE);
    uint32_t next = 1 - (latest & 1);
    uint8_t *slot = v->surface + HEADER + (size_t)next * v->w * v->h * 3;
    int cw = bw < v->w ? bw : v->w;
    for (int y = 0; y < v->h; y++) {
        uint8_t *restrict out = slot + (size_t)y * v->w * 3;
        if (y >= bh) {
            memset(out, 255, (size_t)v->w * 3);
            continue;
        }
        const uint8_t *restrict in = px + (size_t)y * stride;
        for (int x = 0; x < cw; x++, in += 4, out += 3)
            out[0] = in[2], out[1] = in[1], out[2] = in[0];
        memset(out, 255, (size_t)(v->w - cw) * 3);
    }
    return next;
}

static void frame_taken(struct view *v, uint32_t next, int bw, int bh, gint64 start, gint64 copied);

static void on_shm_frame(void *data, struct wpe_fdo_shm_exported_buffer *buf) {
    struct view *v = data;
    struct wl_shm_buffer *shm = wpe_fdo_shm_exported_buffer_get_shm_buffer(buf);
    wl_shm_buffer_begin_access(shm);
    int bw = wl_shm_buffer_get_width(shm), bh = wl_shm_buffer_get_height(shm), stride = wl_shm_buffer_get_stride(shm);
    gint64 start = g_get_monotonic_time();
    uint32_t next = copy_frame(v, wl_shm_buffer_get_data(shm), stride, bw, bh);
    wl_shm_buffer_end_access(shm);
    gint64 copied = g_get_monotonic_time();
    wpe_view_backend_exportable_fdo_dispatch_release_shm_exported_buffer(v->exportable, buf);
    frame_taken(v, next, bw, bh, start, copied);
}

/* WPEBackend-fdo's DMA-BUF pool (gpu.h): a buffer for the web process to
 * draw the view's frames into. */
static struct wpe_dmabuf_pool_entry *on_pool_entry(void *data) {
    struct view *v = data;
    return gpu_buf_new(v, v->buf_w, v->buf_h);
}

/* A frame the web process drew into a buffer of the pool's: copied out,
 * the buffer released to it at once. One that cannot be read is let go
 * of, and paced as if shown. */
static void on_pool_commit(void *data, struct wpe_dmabuf_pool_entry *e) {
    struct view *v = data;
    struct gpu_buf *b = gpu_buf_of(e);
    int bw, bh;
    gpu_buf_size(b, &bw, &bh);
    uint32_t stride, next = 0;
    void *map;
    char why[256];
    gint64 start = g_get_monotonic_time();
    const uint8_t *px = gpu_buf_map(b, &stride, &map, why, sizeof why);
    if (px) {
        next = copy_frame(v, px, (int)stride, bw, bh);
        gpu_buf_unmap(b, map);
    } else if (++v->unread <= 3 || v->unread % 100 == 0) {
        fprintf(stderr, "phone-webview: view %d: a frame not read (%u times): %s\n", v->id, v->unread, why);
    }
    gint64 copied = g_get_monotonic_time();
    if (gpu_buf_alive(b))
        wpe_view_backend_dmabuf_pool_fdo_dispatch_release_entry(v->pool, e);
    if (px) {
        frame_taken(v, next, bw, bh, start, copied);
        return;
    }
    v->waiting = TRUE;
    pace_frame(v);
}

/* The frame is in slot next: flip, then the frame number to the shell at
 * once; the frame is complete later (pace_frame). */
static void frame_taken(struct view *v, uint32_t next, int bw, int bh, gint64 start, gint64 copied) {
    v->copy_us += copied - start;
    /* As far as it covers the surface: whole CSS pixels may be taller (css_size). */
    if (++v->seq == 1)
        fprintf(stderr, "phone-webview: view %d: first frame (%dx%d)\n", v->id, MIN(bw, v->w), MIN(bh, v->h));
    else if ((v->seq == 10 || v->seq == 100 || v->seq % 1000 == 0) && v->pool)
        fprintf(stderr, "phone-webview: view %d: %u frames, %.1f ms a frame to copy, %u buffers on the GPU\n", v->id, v->seq,
                v->copy_us / 1e3 / v->seq, v->bufs->len);
    else if (v->seq == 10 || v->seq == 100 || v->seq % 1000 == 0)
        fprintf(stderr, "phone-webview: view %d: %u frames, %.1f ms a frame to copy\n", v->id, v->seq, v->copy_us / 1e3 / v->seq);
    if (frame_burst_frame(&v->burst, copied, copied - start))
        burst_write(v);
    else
        burst_arm(v);
    __atomic_store_n((uint32_t *)(v->surface + 20 + 4 * next), v->seq, __ATOMIC_RELEASE);
    __atomic_store_n((uint32_t *)(v->surface + 16), next, __ATOMIC_RELEASE);
    char msg[96];
    snprintf(msg, sizeof msg, "{\"t\":\"frame\",\"view\":%d,\"seq\":%u}", v->id, v->seq);
    send_json(msg);
    v->waiting = TRUE;
    pace_frame(v);
    if (v->crash) {
        g_free(v->crash);
        v->crash = NULL;
        send_state(v);
    }
}

/* The focus, the text field and its text are a frame's while one of its
 * fields has the page's focus (on_framed), the top page's otherwise. */
static void send_state(struct view *v) {
    gboolean framed = v->framed.id != NULL;
    const char *uri = webkit_web_view_get_uri(v->web);
    char *url = json_quote(uri && *uri ? uri : v->lost);
    char *title = json_quote(webkit_web_view_get_title(v->web));
    char *focus = json_quote(framed ? v->framed.focus : v->focus);
    char *edit = json_quote(framed ? v->framed.edit : v->edit);
    char *value = json_quote(framed ? v->framed.value : v->value);
    char *error = json_quote(v->crash && *v->crash ? v->crash : v->error);
    char *origin = json_quote(v->origin);
    char *msg = g_strdup_printf("{\"t\":\"state\",\"view\":%d,\"url\":%s,\"title\":%s,\"loading\":%s,\"focus\":%s,"
                                "\"can_back\":%s,\"can_forward\":%s,\"zoom\":%.2f,\"edit\":%s,\"value\":%s,"
                                "\"value_seq\":%u,\"error\":%s,\"origin\":%s%s%s%s%s%s%s}",
                                v->id, url, title, webkit_web_view_is_loading(v->web) ? "true" : "false", focus,
                                webkit_web_view_can_go_back(v->web) ? "true" : "false",
                                webkit_web_view_can_go_forward(v->web) ? "true" : "false",
                                webkit_web_view_get_zoom_level(v->web), edit, value,
                                framed ? v->framed.seq : v->value_seq, error, origin,
                                v->provisional ? ",\"provisional\":true" : "", v->crash ? ",\"crashed\":true" : "",
                                v->crash && v->crash_memory ? ",\"memory\":true" : "", v->keys ? ",\"keys\":true" : "",
                                v->listens ? ",\"listens\":true" : "", v->freed ? ",\"freed\":true" : "");
    send_json(msg);
    g_free(msg), g_free(url), g_free(title), g_free(focus), g_free(edit), g_free(value), g_free(error), g_free(origin);
}

/* The origin of the page at uri as WebKit serializes a document's (the
 * window.origin call.js reads), "" for an address without one. */
static char *uri_origin(const char *uri) {
    WebKitSecurityOrigin *o = uri && *uri ? webkit_security_origin_new_for_uri(uri) : NULL;
    char *s = o ? webkit_security_origin_to_string(o) : NULL;
    if (o)
        webkit_security_origin_unref(o);
    return s ? s : g_strdup("");
}

/* The answer the frame's last word waits for (on_framed), if one waits. */
static void framed_answer(struct view *v, const char *json) {
    WebKitScriptMessageReply *r = v->framed.reply;
    if (!r)
        return;
    v->framed.reply = NULL;
    JSCValue *a = jsc_value_new_string(json_context(), json);
    webkit_script_message_reply_return_value(r, a);
    webkit_script_message_reply_unref(r);
    g_object_unref(a);
}

/* No frame's field is the shell's: a text or OK that waited for it is
 * dropped, as nav.js drops one for a field that lost the focus. */
static void framed_drop(struct view *v) {
    framed_answer(v, "{}");
    g_free(v->framed.id), g_free(v->framed.value), g_free(v->framed.text);
    v->framed.id = v->framed.value = v->framed.text = NULL;
    v->framed.edit[0] = v->framed.focus[0] = 0;
    v->framed.submit = FALSE;
}

/* The shell's text for the frame's field, else its OK, once its word waits. */
static void framed_give(struct view *v) {
    if (!v->framed.reply)
        return;
    if (v->framed.text) {
        char *q = json_quote(v->framed.text);
        char *a = g_strdup_printf("{\"n\":%u,\"value\":%s,\"seq\":%u}", v->framed.n, q, v->framed.text_seq);
        g_free(v->framed.text);
        v->framed.text = NULL;
        framed_answer(v, a);
        g_free(a), g_free(q);
    } else if (v->framed.submit) {
        char a[48];
        snprintf(a, sizeof a, "{\"n\":%u,\"submit\":true}", v->framed.n);
        v->framed.submit = FALSE;
        framed_answer(v, a);
    }
}

static void clear_focus(struct view *v) {
    v->focus[0] = v->edit[0] = 0;
    v->keys = v->listens = v->freed = FALSE;
    g_free(v->value);
    v->value = NULL;
    v->value_seq = v->pushed;
    framed_drop(v);
}

static void run_js(struct view *v, const char *js) {
    webkit_web_view_evaluate_javascript(v->web, js, -1, NULL, NULL, NULL, NULL, NULL);
}

void view_pause_media(struct view *v) {
    /* In a world of its own, out of the page's scripts' reach; the frames
     * of other origins are out of its. */
    static const char js[] = "(function p(d) {"
                             " for (const m of d.querySelectorAll('audio,video')) if (!m.paused) m.pause();"
                             " for (const f of d.querySelectorAll('iframe')) try { p(f.contentDocument) } catch (e) {}"
                             "})(document)";
    webkit_web_view_evaluate_javascript(v->web, js, -1, "phone-sound", NULL, NULL, NULL, NULL);
}

static char *string_prop(JSCValue *o, const char *name) {
    JSCValue *p = jsc_value_object_get_property(o, name);
    char *s = jsc_value_is_undefined(p) || jsc_value_is_null(p) ? NULL : jsc_value_to_string(p);
    g_object_unref(p);
    return s;
}

static uint32_t seq_prop(JSCValue *o, const char *name) {
    JSCValue *p = jsc_value_object_get_property(o, name);
    double n = jsc_value_is_number(p) ? jsc_value_to_double(p) : 0;
    g_object_unref(p);
    return n >= 1 && n <= UINT32_MAX ? (uint32_t)n : 0;
}

static gboolean true_prop(JSCValue *o, const char *name) {
    JSCValue *p = jsc_value_object_get_property(o, name);
    gboolean b = jsc_value_is_boolean(p) && jsc_value_to_boolean(p);
    g_object_unref(p);
    return b;
}

static void on_nav(WebKitUserContentManager *m, JSCValue *value, gpointer data) {
    (void)m;
    struct view *v = data;
    char *s = jsc_value_to_string(value);
    JSCValue *o = jsc_value_new_from_json(json_context(), s);
    g_free(s);
    if (!o)
        return;
    if (jsc_value_is_object(o) && true_prop(o, "touchy")) {
        v->touchy = TRUE;
        g_object_unref(o);
        return;
    }
    char *tap = jsc_value_is_object(o) ? string_prop(o, "tap") : NULL;
    char *unused = jsc_value_is_object(o) && !tap ? string_prop(o, "unused") : NULL;
    if (unused) {
        /* A real key's character the page let by (view_key's "real"). */
        if (*unused && strlen(unused) <= 16 && g_utf8_validate(unused, -1, NULL)) {
            char *text = json_quote(unused);
            char *msg = g_strdup_printf("{\"t\":\"unused\",\"view\":%d,\"text\":%s}", v->id, text);
            send_json(msg);
            g_free(msg), g_free(text);
        }
        g_free(unused);
    } else if (tap) {
        /* Once a tap: a page posting these itself fills no log. */
        if (v->tap_at && g_get_monotonic_time() - v->tap_at < G_USEC_PER_SEC) {
            for (char *p = tap; *p; p++)
                if ((unsigned char)*p < ' ')
                    *p = ' ';
            fprintf(stderr, "phone-webview: view %d: the tap came down on %.80s\n", v->id, tap);
            v->tap_at = 0;
        }
        g_free(tap);
    } else if (jsc_value_is_object(o)) {
        char *focus = string_prop(o, "focus"), *edit = string_prop(o, "edit");
        g_strlcpy(v->focus, focus ? focus : "", sizeof v->focus);
        g_strlcpy(v->edit, edit ? edit : "", sizeof v->edit);
        v->keys = true_prop(o, "keys");
        v->listens = true_prop(o, "listens");
        v->freed = true_prop(o, "freed");
        g_free(v->value);
        v->value = string_prop(o, "value");
        v->value_seq = MIN(MAX(seq_prop(o, "seq"), MAX(v->committed, v->framed.sent)), v->pushed);
        g_free(focus), g_free(edit);
        /* The top page's field has the focus, so no frame's has. */
        if (v->edit[0])
            framed_drop(v);
        send_state(v);
    }
    g_object_unref(o);
}

#define CALL_WORLD "kario"
/* Frame tokens given and not used yet (call.js asks for one a call). */
#define FRAME_TOKENS 32

/* The top page's call.js lets one of its frames have the location: the
 * frame's call carrying token goes under origin, the page's, while that
 * page is the one committed. NULL, or why not. */
static const char *frame_delegate(struct view *v, const char *token, const char *origin) {
    if (!*v->origin || !origin || strcmp(origin, v->origin))
        return "not from the page shown";
    if (!*token || strlen(token) > 64)
        return "not a token";
    if (g_hash_table_size(v->frame_tokens) >= FRAME_TOKENS) {
        fprintf(stderr, "phone-webview: view %d: %d frame tokens not used: dropped\n", v->id, FRAME_TOKENS);
        g_hash_table_remove_all(v->frame_tokens);
    }
    g_hash_table_replace(v->frame_tokens, g_strdup(token), g_strdup(origin));
    return NULL;
}

/* The policies entry of the address uri (its first n bytes), or -1. */
static int policy_index(struct view *v, const char *uri, size_t n) {
    for (size_t i = 0; i < G_N_ELEMENTS(v->policies); i++)
        if (v->policies[i].uri && strlen(v->policies[i].uri) == n && !strncmp(v->policies[i].uri, uri, n))
            return (int)i;
    return -1;
}

/* A document's response is to be shown: its Permissions-Policy header,
 * for its call.js to ask for (view.h's policies); one without it forgets
 * what an earlier response of its address said. */
static void note_policy(struct view *v, WebKitURIResponse *res) {
    const char *uri = webkit_uri_response_get_uri(res);
    if (!uri || (g_ascii_strncasecmp(uri, "http:", 5) && g_ascii_strncasecmp(uri, "https:", 6)))
        return;
    size_t n = strcspn(uri, "#");
    SoupMessageHeaders *h = webkit_uri_response_get_http_headers(res);
    const char *header = h ? soup_message_headers_get_list(h, "Permissions-Policy") : NULL;
    int i = policy_index(v, uri, n);
    if (i < 0 && !header)
        return;
    if (i < 0)
        i = (int)(v->next_policy++ % G_N_ELEMENTS(v->policies));
    g_free(v->policies[i].uri), g_free(v->policies[i].header);
    v->policies[i].uri = header ? g_strndup(uri, n) : NULL;
    v->policies[i].header = g_strdup(header);
}

/* call.js in a frame says its text field that has the page's focus (edit
 * "" once it has none): that field is the shell's, in place of any other
 * frame's, and its word waits for the shell's next text or OK
 * (framed_give). A field said anew has its text as of every text the shell
 * sent, those having been for the fields before it; the same field's is as
 * of the last it took, as nav.js's. */
static void on_framed(struct view *v, JSCValue *o, const char *id, WebKitScriptMessageReply *reply) {
    char *edit = string_prop(o, "edit"), *focus = string_prop(o, "focus"), *value = string_prop(o, "value");
    uint32_t n = seq_prop(o, "n"), took = seq_prop(o, "seq");
    gboolean same = v->framed.id && !strcmp(v->framed.id, id);
    if (!edit || !*edit || !n || strlen(id) > 64) {
        JSCValue *none = jsc_value_new_string(json_context(), "{}");
        webkit_script_message_reply_return_value(reply, none);
        g_object_unref(none);
        if (same) {
            framed_drop(v);
            send_state(v);
        }
    } else {
        gboolean fresh = !same || v->framed.n != n;
        gboolean changed = fresh || strcmp(v->framed.edit, edit) || strcmp(v->framed.focus, focus ? focus : "") ||
                           g_strcmp0(v->framed.value, value ? value : "");
        if (fresh) {
            framed_drop(v);
            v->framed.id = g_strdup(id);
            v->framed.n = n;
            v->framed.seq = v->pushed;
        } else {
            framed_answer(v, "{}");
            v->framed.seq = MIN(MAX(took, v->committed), v->pushed);
        }
        g_strlcpy(v->framed.edit, edit, sizeof v->framed.edit);
        g_strlcpy(v->framed.focus, focus ? focus : "", sizeof v->framed.focus);
        g_free(v->framed.value);
        v->framed.value = g_strdup(value ? value : "");
        v->framed.reply = webkit_script_message_reply_ref(reply);
        framed_give(v);
        if (changed)
            send_state(v);
    }
    g_free(edit), g_free(focus), g_free(value);
}

/* phone.call(cap, args) from the page, to the shell's broker, with the
 * origin of the document that made it: call.js posts it from a script
 * world the page's scripts cannot reach (CALL_WORLD), and the answer goes
 * to that document alone, by the message's reply (view_reply). A frame's
 * is its location.get with a token the top page gave for it (delegate):
 * it goes under the top page's origin, the frame's own as frame. A
 * document's call.js asks first for its Permissions-Policy header
 * (policy: its address), "" when it had none; a frame's says its text
 * field (field: its document's id, on_framed). */
static gboolean on_call(WebKitUserContentManager *m, JSCValue *value, WebKitScriptMessageReply *reply, gpointer data) {
    (void)m;
    struct view *v = data;
    char *s = jsc_value_to_string(value);
    JSCValue *o = jsc_value_new_from_json(json_context(), s);
    g_free(s);
    if (!o || !jsc_value_is_object(o)) {
        g_clear_object(&o);
        webkit_script_message_reply_return_error_message(reply, "not a call");
        return TRUE;
    }
    char *policy = string_prop(o, "policy");
    if (policy) {
        int i = policy_index(v, policy, strcspn(policy, "#"));
        JSCValue *header = jsc_value_new_string(json_context(), i < 0 ? "" : v->policies[i].header);
        webkit_script_message_reply_return_value(reply, header);
        g_object_unref(header), g_object_unref(o);
        g_free(policy);
        return TRUE;
    }
    char *field = string_prop(o, "field");
    if (field) {
        on_framed(v, o, field, reply);
        g_free(field), g_object_unref(o);
        return TRUE;
    }
    char *cap = string_prop(o, "cap"), *origin = string_prop(o, "origin");
    char *delegate = string_prop(o, "delegate"), *token = string_prop(o, "token"), *top = NULL;
    const char *refused = NULL;
    if (delegate) {
        refused = frame_delegate(v, delegate, origin);
        if (!refused) {
            JSCValue *ok = jsc_value_new_string(json_context(), "{\"ok\":true,\"value\":null}");
            webkit_script_message_reply_return_value(reply, ok);
            g_object_unref(ok);
        }
    } else if (token) {
        top = g_strdup(g_hash_table_lookup(v->frame_tokens, token));
        g_hash_table_remove(v->frame_tokens, token);
        if (!top)
            refused = "no such frame token";
        else if (g_strcmp0(cap, "location.get"))
            refused = "only the location is the frames'";
    }
    if (refused) {
        fprintf(stderr, "phone-webview: view %d: %s of %s refused: %s\n", v->id, delegate ? "a frame token" : "a frame's call",
                origin ? origin : "", refused);
        webkit_script_message_reply_return_error_message(reply, refused);
    } else if (!delegate) {
        int id = ++v->next_ask;
        g_hash_table_insert(v->calls, GINT_TO_POINTER(id), webkit_script_message_reply_ref(reply));
        JSCValue *args = jsc_value_object_get_property(o, "args");
        char *capq = json_quote(cap), *originq = json_quote(top ? top : origin), *frameq = top ? json_quote(origin) : NULL;
        char *argj = jsc_value_to_json(args, 0);
        char *msg = g_strdup_printf("{\"t\":\"call\",\"view\":%d,\"id\":%d,\"cap\":%s,\"args\":%s,\"origin\":%s%s%s}", v->id, id,
                                    capq, argj ? argj : "{}", originq, frameq ? ",\"frame\":" : "", frameq ? frameq : "");
        send_json(msg);
        g_free(msg), g_free(capq), g_free(originq), g_free(frameq), g_free(argj);
        g_object_unref(args);
    }
    g_free(cap), g_free(origin), g_free(delegate), g_free(token), g_free(top);
    g_object_unref(o);
    return TRUE;
}

static void on_change(GObject *o, GParamSpec *p, gpointer data) {
    (void)o, (void)p;
    send_state(data);
}

static void on_playing_audio(GObject *o, GParamSpec *p, gpointer data) {
    (void)p;
    struct view *v = data;
    gboolean on = webkit_web_view_is_playing_audio(WEBKIT_WEB_VIEW(o));
    if (on == (v->playing_since != 0))
        return;
    v->playing_since = on ? g_get_monotonic_time() : 0;
    sound_view_playing(v);
}

/* alert, confirm, prompt and leave-page questions go to the shell, which
 * shows them as system dialogs naming the page; the page waits. */
static gboolean on_script_dialog(WebKitWebView *web, WebKitScriptDialog *d, gpointer data) {
    (void)web;
    struct view *v = data;
    static const char *const kinds[] = {"alert", "confirm", "prompt", "beforeunload"};
    WebKitScriptDialogType type = webkit_script_dialog_get_dialog_type(d);
    int id = ++v->next_ask;
    g_hash_table_insert(v->dialogs, GINT_TO_POINTER(id), webkit_script_dialog_ref(d));
    char *message = json_quote(webkit_script_dialog_get_message(d));
    char *def = json_quote(type == WEBKIT_SCRIPT_DIALOG_PROMPT ? webkit_script_dialog_prompt_get_default_text(d) : "");
    char *msg = g_strdup_printf("{\"t\":\"dialog\",\"view\":%d,\"id\":%d,\"kind\":\"%s\",\"message\":%s,\"default\":%s}", v->id, id,
                                (unsigned)type < G_N_ELEMENTS(kinds) ? kinds[type] : "alert", message, def);
    send_json(msg);
    g_free(msg), g_free(message), g_free(def);
    return TRUE;
}

/* A list box (<select>): its items go to the shell's menu. */
static gboolean on_option_menu(WebKitWebView *web, WebKitOptionMenu *menu, WebKitRectangle *r, gpointer data) {
    (void)web, (void)r;
    struct view *v = data;
    int id = ++v->next_ask;
    g_hash_table_insert(v->menus, GINT_TO_POINTER(id), g_object_ref(menu));
    GString *items = g_string_new("[");
    for (guint i = 0; i < webkit_option_menu_get_n_items(menu); i++) {
        WebKitOptionMenuItem *it = webkit_option_menu_get_item(menu, i);
        char *label = json_quote(webkit_option_menu_item_get_label(it));
        g_string_append_printf(items, "%s{\"label\":%s,\"enabled\":%s,\"selected\":%s,\"group\":%s}", i ? "," : "", label,
                               webkit_option_menu_item_is_enabled(it) ? "true" : "false",
                               webkit_option_menu_item_is_selected(it) ? "true" : "false",
                               webkit_option_menu_item_is_group_label(it) ? "true" : "false");
        g_free(label);
    }
    g_string_append(items, "]");
    char *msg = g_strdup_printf("{\"t\":\"menu\",\"view\":%d,\"id\":%d,\"items\":%s}", v->id, id, items->str);
    send_json(msg);
    g_free(msg);
    g_string_free(items, TRUE);
    return TRUE;
}

static gboolean allowed_scheme(const char *uri) {
    static const char *const ok[] = {"http:", "https:", "about:", "data:", "blob:"};
    for (size_t i = 0; i < G_N_ELEMENTS(ok); i++)
        if (!g_ascii_strncasecmp(uri, ok[i], strlen(ok[i])))
            return TRUE;
    return FALSE;
}

/* Pages stay on the web: no file:, no other apps' schemes (they are
 * reported, for the shell to offer the app that declared one, or to log);
 * new windows open in this view; what the engine cannot show is
 * downloaded, for the shell to put in Files. */
static gboolean on_policy(WebKitWebView *web, WebKitPolicyDecision *d, WebKitPolicyDecisionType type, gpointer data) {
    struct view *v = data;
    if (type == WEBKIT_POLICY_DECISION_TYPE_RESPONSE) {
        WebKitResponsePolicyDecision *r = WEBKIT_RESPONSE_POLICY_DECISION(d);
        if (webkit_response_policy_decision_is_mime_type_supported(r)) {
            note_policy(v, webkit_response_policy_decision_get_response(r));
            return FALSE;
        }
        webkit_policy_decision_download(d);
        return TRUE;
    }
    WebKitNavigationAction *a = webkit_navigation_policy_decision_get_navigation_action(WEBKIT_NAVIGATION_POLICY_DECISION(d));
    const char *uri = webkit_uri_request_get_uri(webkit_navigation_action_get_request(a));
    if (!allowed_scheme(uri)) {
        char *q = json_quote(uri);
        char *msg = g_strdup_printf("{\"t\":\"blocked\",\"view\":%d,\"uri\":%s}", v->id, q);
        send_json(msg);
        g_free(msg), g_free(q);
        webkit_policy_decision_ignore(d);
        return TRUE;
    }
    if (type == WEBKIT_POLICY_DECISION_TYPE_NEW_WINDOW_ACTION) {
        v->asked = TRUE;
        webkit_web_view_load_uri(web, uri);
        webkit_policy_decision_ignore(d);
        return TRUE;
    }
    return FALSE;
}

static WebKitWebView *on_create(WebKitWebView *web, WebKitNavigationAction *a, gpointer data) {
    struct view *v = data;
    v->asked = TRUE;
    webkit_web_view_load_uri(web, webkit_uri_request_get_uri(webkit_navigation_action_get_request(a)));
    return NULL;
}

/* A file field: the shell lists the user's files (Files) in a system menu and
 * copies the one picked to $HOME/uploads, where this process can read it. */
static gboolean on_file_chooser(WebKitWebView *web, WebKitFileChooserRequest *r, gpointer data) {
    (void)web;
    struct view *v = data;
    int id = ++v->next_ask;
    g_hash_table_insert(v->choosers, GINT_TO_POINTER(id), g_object_ref(r));
    GString *types = g_string_new("[");
    const gchar *const *mimes = webkit_file_chooser_request_get_mime_types(r);
    for (int i = 0; mimes && mimes[i]; i++) {
        char *q = json_quote(mimes[i]);
        g_string_append_printf(types, "%s%s", i ? "," : "", q);
        g_free(q);
    }
    g_string_append(types, "]");
    char *msg = g_strdup_printf("{\"t\":\"choose-file\",\"view\":%d,\"id\":%d,\"types\":%s,\"multiple\":%s}", v->id, id, types->str,
                                webkit_file_chooser_request_get_select_multiple(r) ? "true" : "false");
    send_json(msg);
    g_free(msg);
    g_string_free(types, TRUE);
    return TRUE;
}

/* nav.js takes the find's match from the selection it left, the page
 * scrolled to it, before the shell hears of the find and sends a key. */
static void on_found(WebKitFindController *fc, guint count, gpointer data) {
    (void)fc;
    struct view *v = data;
    char msg[96];
    snprintf(msg, sizeof msg, "window.__phoneNav&&window.__phoneNav.found&&window.__phoneNav.found(%u)", count);
    run_js(v, msg);
    snprintf(msg, sizeof msg, "{\"t\":\"found\",\"view\":%d,\"count\":%u}", v->id, count);
    send_json(msg);
}

static void on_not_found(WebKitFindController *fc, gpointer data) { on_found(fc, 0, data); }

/* Location, notifications, camera and microphone are not the page's to
 * ask for here: pages reach system capabilities through phone.call, and
 * the location through bridge.js's navigator.geolocation, in frames too. */
static gboolean on_permission(WebKitWebView *web, WebKitPermissionRequest *r, gpointer data) {
    (void)web, (void)data;
    fprintf(stderr, "phone-webview: denied %s\n", G_OBJECT_TYPE_NAME(r));
    webkit_permission_request_deny(r);
    return TRUE;
}

static const char *catalog_json(const char *lang) {
    for (size_t i = 0; catalogs[i].lang; i++)
        if (!strcmp(catalogs[i].lang, lang))
            return catalogs[i].json;
    return NULL;
}

/* The translations into the device's language (PHONE_LANG, zh-Hans when
 * unset) as one JSON object of the English messages: the language's own
 * catalog over that of the language it falls back to before English, the
 * source (zh-Hant falls back to zh-Hans); "{}" when neither has one. */
static const char *catalog_text(void) {
    static char *text;
    if (text)
        return text;
    const char *lang = getenv("PHONE_LANG");
    if (!lang || !*lang)
        lang = "zh-Hans";
    const char *fallback = !strcmp(lang, "zh-Hant") ? "zh-Hans" : NULL;
    const char *chain[] = {fallback, lang};
    JSCValue *all = jsc_value_new_object(json_context(), NULL, NULL);
    for (size_t i = 0; i < G_N_ELEMENTS(chain); i++) {
        const char *json = chain[i] ? catalog_json(chain[i]) : NULL;
        JSCValue *one = json ? jsc_value_new_from_json(json_context(), json) : NULL;
        char **keys = one && jsc_value_is_object(one) ? jsc_value_object_enumerate_properties(one) : NULL;
        for (char **k = keys; k && *k; k++) {
            JSCValue *v = jsc_value_object_get_property(one, *k);
            jsc_value_object_set_property(all, *k, v);
            g_object_unref(v);
        }
        g_strfreev(keys);
        if (one)
            g_object_unref(one);
    }
    text = jsc_value_to_json(all, 0);
    g_object_unref(all);
    if (!text)
        text = g_strdup("{}");
    return text;
}

/* msg in the device's language; the string lives as long as the process. */
static const char *tr(const char *msg) {
    static JSCValue *catalog;
    if (!catalog)
        catalog = jsc_value_new_from_json(json_context(), catalog_text());
    JSCValue *t = catalog && jsc_value_is_object(catalog) ? jsc_value_object_get_property(catalog, msg) : NULL;
    const char *out = msg;
    if (t && jsc_value_is_string(t)) {
        char *s = jsc_value_to_string(t);
        out = g_intern_string(s);
        g_free(s);
    }
    if (t)
        g_object_unref(t);
    return out;
}

/* nav.js with the device's translations in place of its empty TEXT. */
static char *nav_source(void) {
    char **parts = g_strsplit(nav_js, "/*TEXT*/{}", 2);
    char *s = g_strjoinv(catalog_text(), parts);
    g_strfreev(parts);
    return s;
}

/* This process's key for touch.js, which no page sees: with it alone
 * touch.js asks another origin's frame what it takes of a finger (view_probe).
 * "" when the system gives no random bytes: such frames are not asked. */
static const char *touch_key(void) {
    static char key[33];
    static gboolean made;
    if (!made) {
        unsigned char b[16];
        made = TRUE;
        if (getrandom(b, sizeof b, 0) == (ssize_t)sizeof b)
            for (size_t i = 0; i < sizeof b; i++)
                snprintf(key + 2 * i, 3, "%02x", b[i]);
        else
            fprintf(stderr, "phone-webview: no key for touch.js (%s): frames of other origins are not asked\n", strerror(errno));
    }
    return key;
}

/* touch.js with touch_key() in place of its empty KEY. */
static char *touch_source(void) {
    char *key = g_strdup_printf("'%s'", touch_key());
    char **parts = g_strsplit(touch_js, "/*KEY*/''", 2);
    char *s = g_strjoinv(key, parts);
    g_strfreev(parts), g_free(key);
    return s;
}

/* The page in place of one that did not load: title, why (the likely cause,
 * may be NULL) and detail (the engine's own words, may be NULL). The state's
 * error says why until another page starts loading. */
static void error_page(struct view *v, const char *uri, const char *title, const char *why, const char *detail) {
    char *t = g_markup_escape_text(title, -1);
    char *w = g_markup_escape_text(why ? why : "", -1);
    char *d = g_markup_escape_text(detail ? detail : "", -1);
    char *u = g_markup_escape_text(uri ? uri : "", -1);
    char *html = g_strdup_printf("<!doctype html><meta charset=utf-8><meta name=viewport content=\"width=device-width\">"
                                 "<title>%s</title><body style=\"font-family:sans-serif;margin:16px;color:#333\">"
                                 "<h2>%s</h2><p>%s</p><p style=\"color:#888;word-break:break-all\">%s%s%s</p>",
                                 t, t, w, d, *d ? "<br>" : "", u);
    g_free(v->error);
    v->error = g_strdup(why ? why : title);
    v->error_next = TRUE;
    v->asked = TRUE;
    webkit_web_view_load_alternate_html(v->web, html, uri, NULL);
    send_state(v);
    g_free(html), g_free(t), g_free(w), g_free(d), g_free(u);
}

/* PHONE_WEBVIEW_DEBUG=crash: a page whose address has kario-debug-crash
 * ends this process's web processes with the signal of a crash as it
 * starts loading, before anything is committed (as report 017's did), so a
 * test sees the reloads and the page's message (yocto/qemu-web.sh). The
 * web processes are this process's children of that name. SIGABRT, as a
 * failed assertion: JavaScriptCore handles a SIGSEGV sent from outside. */
static void debug_crash(const char *uri) {
    if (!uri || !strstr(uri, "kario-debug-crash") || !debug_word("crash"))
        return;
    GDir *d = g_dir_open("/proc", 0, NULL);
    for (const char *n; d && (n = g_dir_read_name(d));) {
        char *path = g_strdup_printf("/proc/%s/stat", n), *line = NULL;
        int pid = atoi(n), ppid = 0;
        char comm[32] = "";
        if (pid > 0 && g_file_get_contents(path, &line, NULL, NULL) && sscanf(line, "%*d (%31[^)]) %*c %d", comm, &ppid) == 2 &&
            ppid == getpid() && !strcmp(comm, "WPEWebProcess")) {
            fprintf(stderr, "phone-webview: debug: crashing web process %d for %s\n", pid, uri);
            if (kill(pid, SIGABRT) < 0)
                fprintf(stderr, "phone-webview: debug: web process %d: %s\n", pid, g_strerror(errno));
        }
        g_free(line), g_free(path);
    }
    if (d)
        g_dir_close(d);
}

/* The origin of the page that has just committed: its main resource's
 * address, where its redirects went. Not the view's: until a load asked
 * for starts (WebKit 2.48's pending API request) that is the asked-for
 * page's, at the commit of another too; a page without a main resource (an
 * empty one) committing then has no origin. */
static char *committed_origin(struct view *v) {
    WebKitWebResource *r = webkit_web_view_get_main_resource(v->web);
    if (r)
        return uri_origin(webkit_web_resource_get_uri(r));
    if (v->asked) {
        fprintf(stderr, "phone-webview: view %d: a page without a main resource committed before a load asked for started: no origin\n",
                v->id);
        return g_strdup("");
    }
    return uri_origin(webkit_web_view_get_uri(v->web));
}

/* Until a load commits the page before stays on screen and runs, while the
 * address WebKit gives the view may already be the coming page's (where a
 * redirect goes, an address asked for): the state says by its origin which
 * page is shown, and whether another loads in its place. */
static void on_load_changed(WebKitWebView *web, WebKitLoadEvent e, gpointer data) {
    struct view *v = data;
    gboolean was = v->provisional;
    if (e == WEBKIT_LOAD_STARTED) {
        debug_crash(webkit_web_view_get_uri(web));
        v->provisional = TRUE;
        v->asked = FALSE;
    }
    if (e == WEBKIT_LOAD_COMMITTED) {
        sound_view_left(v, "another page committed");
        g_free(v->lost);
        v->lost = NULL;
        g_free(v->origin);
        v->origin = committed_origin(v);
        g_hash_table_remove_all(v->frame_tokens);
        v->provisional = FALSE;
        v->committed = v->pushed;
        v->touchy = FALSE;
        /* The page with the focus is gone, and the text field the keys
         * typed into with it, before the new page's nav.js says anything. */
        if (v->focus[0] || v->edit[0] || v->framed.id)
            clear_focus(v);
        send_state(v);
    }
    if (e == WEBKIT_LOAD_FINISHED) {
        v->provisional = FALSE;
        fprintf(stderr, "phone-webview: view %d: load finished%s\n", v->id, v->error ? " (an error page)" : "");
    }
    if (e != WEBKIT_LOAD_COMMITTED && v->provisional != was)
        send_state(v);
    if (e != WEBKIT_LOAD_STARTED || !v->error)
        return;
    if (v->error_next) {
        v->error_next = FALSE;
        return;
    }
    g_free(v->error);
    v->error = NULL;
    send_state(v);
}

/* The likely cause of a failed load (WebKit passes libsoup's GIO errors on
 * with their domain and code), NULL when only the engine's message says.
 * Without a network (no address but the loopback) glibc answers every name
 * "not found" without asking (GLib's AI_ADDRCONFIG); with one, "not found"
 * is the resolver's answer, and a resolver that could not ask (systemd-
 * resolved's stub answering SERVFAIL) is a temporary failure. */
static const char *load_hint(const GError *err) {
    if (!err)
        return NULL;
    if (err->domain == G_RESOLVER_ERROR && !g_network_monitor_get_network_available(g_network_monitor_get_default()))
        return tr("No network: turn on Wi-Fi or mobile data.");
    if (g_error_matches(err, G_RESOLVER_ERROR, G_RESOLVER_ERROR_NOT_FOUND))
        return tr("The site's address was not found: check the address.");
    if (err->domain == G_RESOLVER_ERROR)
        return tr("The phone could not look up the site's address: check that it is online (Wi-Fi or mobile data).");
    if (g_error_matches(err, G_TLS_ERROR, G_TLS_ERROR_UNAVAILABLE))
        return tr("This phone's system cannot make secure (https) connections.");
    if (err->domain != G_IO_ERROR)
        return NULL;
    switch (err->code) {
    case G_IO_ERROR_NETWORK_UNREACHABLE:
    case G_IO_ERROR_HOST_UNREACHABLE:
        return tr("No network: turn on Wi-Fi or mobile data.");
    case G_IO_ERROR_PERMISSION_DENIED:
        return tr("This app may not use this network: check its mobile data setting.");
    case G_IO_ERROR_TIMED_OUT:
        return tr("The site did not answer in time.");
    case G_IO_ERROR_CONNECTION_REFUSED:
        return tr("The site refused the connection.");
    }
    return NULL;
}

static gboolean on_load_failed(WebKitWebView *web, WebKitLoadEvent e, gchar *uri, GError *err, gpointer data) {
    (void)web, (void)e;
    if (g_error_matches(err, WEBKIT_NETWORK_ERROR, WEBKIT_NETWORK_ERROR_CANCELLED) ||
        g_error_matches(err, WEBKIT_POLICY_ERROR, WEBKIT_POLICY_ERROR_FRAME_LOAD_INTERRUPTED_BY_POLICY_CHANGE))
        return FALSE;
    fprintf(stderr, "phone-webview: %s: %s (%s %d)\n", uri, err ? err->message : "load failed",
            err ? g_quark_to_string(err->domain) : "", err ? err->code : 0);
    error_page(data, uri, tr("This page cannot be opened"), load_hint(err), err ? err->message : NULL);
    return TRUE;
}

/* A wrong clock (before network time, on a phone whose RTC cannot be set)
 * makes every certificate look out of date, so the date goes first. */
static const char *tls_hint(GTlsCertificateFlags errors) {
    if (errors & (G_TLS_CERTIFICATE_EXPIRED | G_TLS_CERTIFICATE_NOT_ACTIVATED))
        return tr("The site's certificate does not fit the phone's date: check the date and time.");
    if (errors & G_TLS_CERTIFICATE_UNKNOWN_CA)
        return tr("The site's certificate is not from an authority this phone trusts.");
    if (errors & G_TLS_CERTIFICATE_BAD_IDENTITY)
        return tr("The site's certificate is for another site.");
    return tr("This site's certificate is not trusted, so it was not opened.");
}

static char *date_text(GDateTime *t) { return t ? g_date_time_format(t, "%F %T UTC") : g_strdup("?"); }

/* The detail names the dates, so a phone whose clock is behind shows it. */
static gboolean on_tls_errors(WebKitWebView *web, gchar *uri, GTlsCertificate *cert, GTlsCertificateFlags errors, gpointer data) {
    (void)web;
    GDateTime *from = cert ? g_tls_certificate_get_not_valid_before(cert) : NULL;
    GDateTime *until = cert ? g_tls_certificate_get_not_valid_after(cert) : NULL;
    GDateTime *now = g_date_time_new_now_utc();
    char *f = date_text(from), *u = date_text(until), *n = date_text(now);
    char *detail = g_strdup_printf("GTlsCertificateFlags 0x%x; certificate valid %s to %s; the phone's date %s", errors, f, u, n);
    fprintf(stderr, "phone-webview: %s: certificate errors: %s\n", uri, detail);
    error_page(data, uri, tr("Insecure connection"), tls_hint(errors), detail);
    g_free(detail), g_free(f), g_free(u), g_free(n);
    g_date_time_unref(now);
    if (from)
        g_date_time_unref(from);
    if (until)
        g_date_time_unref(until);
    return TRUE;
}

static const char *termination_text(WebKitWebProcessTerminationReason r) {
    switch (r) {
    case WEBKIT_WEB_PROCESS_CRASHED:
        return "it crashed";
    case WEBKIT_WEB_PROCESS_EXCEEDED_MEMORY_LIMIT:
        return "it went over its memory limit";
    case WEBKIT_WEB_PROCESS_TERMINATED_BY_API:
        return "it was ended";
    }
    return "unknown reason";
}

/* A page that never committed has nothing to reload: WebKit would bring
 * up an empty page instead. */
static void reload(struct view *v) {
    v->asked = TRUE;
    if (v->lost)
        webkit_web_view_load_uri(v->web, v->lost);
    else
        webkit_web_view_reload(v->web);
}

static GPtrArray *views; /* every view: media_off changes the settings they share, and each one's scripts */

/* mediaoff.js, in every frame of the view's pages from the next one on. */
static void add_media_off_script(struct view *v) {
    static WebKitUserScript *script;
    if (!script)
        script = webkit_user_script_new(mediaoff_js, WEBKIT_USER_CONTENT_INJECT_ALL_FRAMES,
                                        WEBKIT_USER_SCRIPT_INJECT_AT_DOCUMENT_START, NULL, NULL);
    webkit_user_content_manager_add_script(webkit_web_view_get_user_content_manager(v->web), script);
}

/* WebKit's media player takes GStreamer's autoaudiosink (the good set's
 * autodetect) as it is made for a <video> or <audio>, and ends the web
 * process when there is none (a RELEASE_ASSERT in WebKit 2.48 to 2.52): the
 * page would crash again at every reload. So after a crash, and only then
 * (GStreamer is loaded here for this alone), media goes off for every view
 * when GStreamer has none: those elements are plain ones, showing what they
 * hold for browsers without video, and pages see a browser that plays
 * nothing. new Audio() makes a real one whatever the settings say, so
 * every view gets mediaoff.js too. Web Audio goes without the sink. */
static gboolean media_off(WebKitSettings *s) {
    if (!webkit_settings_get_enable_media(s) || !gst_init_check(NULL, NULL, NULL))
        return FALSE;
    GstElementFactory *f = gst_element_factory_find("autoaudiosink");
    if (f) {
        gst_object_unref(f);
        return FALSE;
    }
    webkit_settings_set_enable_media(s, FALSE);
    for (guint i = 0; i < views->len; i++)
        add_media_off_script(g_ptr_array_index(views, i));
    return TRUE;
}

/* A crashed or oversized web process: the shell shows why in place of the
 * page, which reloads, but not in a loop. No error page: it would need a
 * web process too, and one that dies as it starts would never show it. */
static void on_terminated(WebKitWebView *web, WebKitWebProcessTerminationReason r, gpointer data) {
    struct view *v = data;
    gint64 now = g_get_monotonic_time();
    fprintf(stderr, "phone-webview: view %d: the web process ended: %s (%d)\n", v->id, termination_text(r), r);
    if (r == WEBKIT_WEB_PROCESS_CRASHED && media_off(webkit_web_view_get_settings(web)))
        fprintf(stderr, "phone-webview: GStreamer has no autoaudiosink, without which WebKit's media player crashes: media is off\n");
    memmove(v->crashes + 1, v->crashes, sizeof v->crashes - sizeof v->crashes[0]);
    v->crashes[0] = now;
    v->sound_pid = 0;
    clear_focus(v);
    gboolean again = v->crashes[2] && now - v->crashes[2] < 60 * G_USEC_PER_SEC;
    const char *what = r == WEBKIT_WEB_PROCESS_EXCEEDED_MEMORY_LIMIT ? tr("This page used too much memory")
                       : again                                       ? tr("This page crashed repeatedly")
                                                                     : tr("This page crashed");
    g_free(v->crash);
    v->crash = g_strconcat(what, tr(": "), again ? tr("Reloading stopped.") : tr("Reloading it…"), NULL);
    v->crash_memory = r == WEBKIT_WEB_PROCESS_EXCEEDED_MEMORY_LIMIT;
    const char *uri = webkit_web_view_get_uri(web);
    if (uri && !webkit_back_forward_list_get_current_item(webkit_web_view_get_back_forward_list(web))) {
        char *lost = g_strdup(uri);
        g_free(v->lost);
        v->lost = lost;
    }
    if (again)
        fprintf(stderr, "phone-webview: view %d: not reloaded: the web process ended 3 times within a minute\n", v->id);
    else
        reload(v);
    send_state(v);
}

/* The user loads again after a crash: no longer why, but the surface still
 * holds the dead page until a frame comes. */
static void crash_seen(struct view *v) {
    if (v->crash && *v->crash) {
        g_free(v->crash);
        v->crash = g_strdup("");
        send_state(v);
    }
}

/* The page in whole CSS pixels, about scale of the surface's each, and the
 * scale that fills the surface with them: WebKit makes its buffers the CSS
 * size times the scale cut down to whole pixels, so the scale is the least
 * that makes the width, and the height is rounded up (the frame's rows
 * below the surface are left out). */
static void css_size(int w, int h, double scale, uint32_t *cw, uint32_t *ch, float *fit) {
    *cw = (uint32_t)(w / scale + 0.5);
    if (!*cw)
        *cw = 1;
    *fit = (float)w / *cw;
    while ((int)(*cw * *fit) < w)
        *fit *= 1 + FLT_EPSILON;
    *ch = (uint32_t)(h / *fit);
    while ((int)(*ch * *fit) < h)
        ++*ch;
}

struct view *view_new(int id, int w, int h, double scale, WebKitWebContext *ctx, WebKitSettings *settings,
                      WebKitUserContentFilter *filter) {
    struct view *v = g_new0(struct view, 1);
    v->id = id, v->w = w, v->h = h;
    v->dialogs = g_hash_table_new(NULL, NULL);
    v->menus = g_hash_table_new(NULL, NULL);
    v->choosers = g_hash_table_new(NULL, NULL);
    v->calls = g_hash_table_new(NULL, NULL);
    v->frame_tokens = g_hash_table_new_full(g_str_hash, g_str_equal, g_free, g_free);
    v->origin = g_strdup("");
    make_surface(v);
    float fit;
    css_size(w, h, scale, &v->css_w, &v->css_h, &fit);
    WebKitWebViewBackend *vb;
    if (gpu_on()) {
        /* WPEBackend-fdo asks for a buffer without its size: WebKit's, the
         * CSS size times the scale cut down to whole pixels (css_size). */
        static const struct wpe_view_backend_dmabuf_pool_fdo_client pool = {.create_entry = on_pool_entry,
                                                                            .commit_entry = on_pool_commit};
        v->buf_w = (int)(v->css_w * fit), v->buf_h = (int)(v->css_h * fit);
        v->bufs = g_ptr_array_new();
        v->pool = wpe_view_backend_dmabuf_pool_fdo_create(&pool, v, v->css_w, v->css_h);
        v->backend = wpe_view_backend_dmabuf_pool_fdo_get_view_backend(v->pool);
        vb = webkit_web_view_backend_new(v->backend, gpu_pool_destroy, v->pool);
    } else {
        static const struct wpe_view_backend_exportable_fdo_client client = {.export_shm_buffer = on_shm_frame};
        v->exportable = wpe_view_backend_exportable_fdo_create(&client, v, v->css_w, v->css_h);
        v->backend = wpe_view_backend_exportable_fdo_get_view_backend(v->exportable);
        vb = webkit_web_view_backend_new(v->backend, (GDestroyNotify)wpe_view_backend_exportable_fdo_destroy, v->exportable);
    }

    WebKitUserContentManager *ucm = webkit_user_content_manager_new();
    WebKitUserScript *bridge = webkit_user_script_new(bridge_js, WEBKIT_USER_CONTENT_INJECT_ALL_FRAMES, WEBKIT_USER_SCRIPT_INJECT_AT_DOCUMENT_START, NULL, NULL);
    WebKitUserScript *call = webkit_user_script_new_for_world(call_js, WEBKIT_USER_CONTENT_INJECT_ALL_FRAMES,
                                                              WEBKIT_USER_SCRIPT_INJECT_AT_DOCUMENT_START, CALL_WORLD, NULL, NULL);
    char *touch_src = touch_source();
    WebKitUserScript *touch = webkit_user_script_new(touch_src, WEBKIT_USER_CONTENT_INJECT_ALL_FRAMES, WEBKIT_USER_SCRIPT_INJECT_AT_DOCUMENT_START, NULL, NULL);
    g_free(touch_src);
    char *nav_src = nav_source();
    WebKitUserScript *nav = webkit_user_script_new(nav_src, WEBKIT_USER_CONTENT_INJECT_TOP_FRAME, WEBKIT_USER_SCRIPT_INJECT_AT_DOCUMENT_END, NULL, NULL);
    g_free(nav_src);
    /* touch.js first: its key's messages go by its message listener before
     * any other, and it keeps the prototypes' functions before bridge.js
     * wraps some. */
    webkit_user_content_manager_add_script(ucm, touch);
    webkit_user_content_manager_add_script(ucm, bridge);
    webkit_user_content_manager_add_script(ucm, call);
    webkit_user_content_manager_add_script(ucm, nav);
    webkit_user_script_unref(bridge), webkit_user_script_unref(call), webkit_user_script_unref(touch), webkit_user_script_unref(nav);
    if (filter)
        webkit_user_content_manager_add_filter(ucm, filter);
    webkit_user_content_manager_register_script_message_handler(ucm, "phoneNav", NULL);
    webkit_user_content_manager_register_script_message_handler_with_reply(ucm, "phone", CALL_WORLD);
    g_signal_connect(ucm, "script-message-received::phoneNav", G_CALLBACK(on_nav), v);
    g_signal_connect(ucm, "script-message-with-reply-received::phone", G_CALLBACK(on_call), v);

    v->web = WEBKIT_WEB_VIEW(g_object_new(WEBKIT_TYPE_WEB_VIEW, "backend", vb, "web-context", ctx, "user-content-manager", ucm,
                                          "settings", settings, NULL));
    g_object_unref(ucm);
    if (!webkit_settings_get_enable_media(settings))
        add_media_off_script(v);
    if (!views)
        views = g_ptr_array_new();
    g_ptr_array_add(views, v);
    wpe_view_backend_dispatch_set_device_scale_factor(v->backend, fit);
    /* Views open when their node comes on screen. */
    wpe_view_backend_add_activity_state(v->backend, wpe_view_activity_state_visible | wpe_view_activity_state_focused |
                                                        wpe_view_activity_state_in_window);
    g_signal_connect(v->web, "notify::title", G_CALLBACK(on_change), v);
    g_signal_connect(v->web, "notify::uri", G_CALLBACK(on_change), v);
    g_signal_connect(v->web, "notify::is-loading", G_CALLBACK(on_change), v);
    g_signal_connect(v->web, "notify::is-playing-audio", G_CALLBACK(on_playing_audio), v);
    g_signal_connect(v->web, "create", G_CALLBACK(on_create), v);
    g_signal_connect(v->web, "decide-policy", G_CALLBACK(on_policy), v);
    g_signal_connect(v->web, "permission-request", G_CALLBACK(on_permission), v);
    g_signal_connect(v->web, "script-dialog", G_CALLBACK(on_script_dialog), v);
    g_signal_connect(v->web, "show-option-menu", G_CALLBACK(on_option_menu), v);
    g_signal_connect(v->web, "load-changed", G_CALLBACK(on_load_changed), v);
    g_signal_connect(v->web, "load-failed", G_CALLBACK(on_load_failed), v);
    g_signal_connect(v->web, "load-failed-with-tls-errors", G_CALLBACK(on_tls_errors), v);
    g_signal_connect(v->web, "web-process-terminated", G_CALLBACK(on_terminated), v);
    g_signal_connect(v->web, "run-file-chooser", G_CALLBACK(on_file_chooser), v);
    WebKitFindController *fc = webkit_web_view_get_find_controller(v->web);
    g_signal_connect(fc, "found-text", G_CALLBACK(on_found), v);
    g_signal_connect(fc, "failed-to-find-text", G_CALLBACK(on_not_found), v);
    return v;
}

const GPtrArray *view_list(void) { return views; }

void view_free(struct view *v) {
    GHashTableIter it;
    gpointer d;
    sound_view_left(v, "the view closed");
    g_ptr_array_remove(views, v);
    burst_write(v);
    if (v->scroll_end)
        g_source_remove(v->scroll_end);
    if (v->frame_done)
        g_source_remove(v->frame_done);
    g_hash_table_iter_init(&it, v->dialogs);
    while (g_hash_table_iter_next(&it, NULL, &d)) {
        webkit_script_dialog_close(d);
        webkit_script_dialog_unref(d);
    }
    g_hash_table_iter_init(&it, v->menus);
    while (g_hash_table_iter_next(&it, NULL, &d)) {
        webkit_option_menu_close(d);
        g_object_unref(d);
    }
    g_hash_table_iter_init(&it, v->choosers);
    while (g_hash_table_iter_next(&it, NULL, &d)) {
        webkit_file_chooser_request_cancel(d);
        g_object_unref(d);
    }
    g_hash_table_iter_init(&it, v->calls);
    while (g_hash_table_iter_next(&it, NULL, &d)) {
        webkit_script_message_reply_return_error_message(d, "the page is closed");
        webkit_script_message_reply_unref(d);
    }
    framed_drop(v);
    g_hash_table_destroy(v->dialogs), g_hash_table_destroy(v->menus), g_hash_table_destroy(v->choosers);
    g_hash_table_destroy(v->calls), g_hash_table_destroy(v->frame_tokens);
    for (size_t i = 0; i < G_N_ELEMENTS(v->policies); i++)
        g_free(v->policies[i].uri), g_free(v->policies[i].header);
    g_signal_handlers_disconnect_by_data(webkit_web_view_get_find_controller(v->web), v);
    g_signal_handlers_disconnect_by_data(v->web, v);
    g_object_unref(v->web); /* and with it the backend and its exportable or pool */
    if (v->bufs)
        gpu_view_closed(v);
    munmap(v->surface, v->surface_len);
    close(v->surface_fd);
    g_free(v->value);
    g_free(v->crash);
    g_free(v->lost);
    g_free(v->error);
    g_free(v->origin);
    g_free(v);
}

void view_open(struct view *v, const char *url) {
    if (!url || !(g_str_has_prefix(url, "http://") || g_str_has_prefix(url, "https://")))
        return;
    clear_focus(v);
    crash_seen(v);
    g_free(v->lost);
    v->lost = NULL;
    v->asked = TRUE;
    webkit_web_view_load_uri(v->web, url);
}

/* A key press and its release as WebKit's own key events, which the page
 * has as a keyboard's (isTrusted, a user's gesture): sym a keysym, hw the
 * key that makes it as XKB numbers them (0: none), the modifiers held. */
static void real_key(struct view *v, uint32_t sym, uint32_t hw, uint32_t modifiers) {
    struct wpe_input_keyboard_event e = {.time = (uint32_t)(g_get_monotonic_time() / 1000), .key_code = sym,
                                         .hardware_key_code = hw, .pressed = true, .modifiers = modifiers};
    wpe_view_backend_dispatch_keyboard_event(v->backend, &e);
    e.pressed = false;
    wpe_view_backend_dispatch_keyboard_event(v->backend, &e);
}

/* The keys of a US keyboard as XKB numbers them (evdev's codes + 8), by
 * which WebKit names a key event's code: each row from its first key,
 * plain and with shift. */
static const struct {
    uint32_t first;
    const char *plain, *shifted;
} key_rows[] = {
    {10, "1234567890-=", "!@#$%^&*()_+"},
    {24, "qwertyuiop[]", "QWERTYUIOP{}"},
    {38, "asdfghjkl;'`", "ASDFGHJKL:\"~"},
    {51, "\\zxcvbnm,./", "|ZXCVBNM<>?"},
    {65, " ", ""},
};

static const struct {
    const char *key;
    uint32_t sym, hw;
} named_keys[] = {
    {"up", WPE_KEY_Up, 111},       {"down", WPE_KEY_Down, 116},     {"left", WPE_KEY_Left, 113},
    {"right", WPE_KEY_Right, 114}, {"enter", WPE_KEY_Return, 36}, {"escape", WPE_KEY_Escape, 9},
};

/* view_key's key, or its character text, as a real key press. * and #
 * are a phone keypad's, which no keyboard key makes. */
static void real_key_of(struct view *v, const char *key, const char *text) {
    for (size_t i = 0; i < G_N_ELEMENTS(named_keys); i++)
        if (!strcmp(key, named_keys[i].key)) {
            real_key(v, named_keys[i].sym, named_keys[i].hw, 0);
            return;
        }
    if (strcmp(key, "text") || !text || !*text)
        return;
    gunichar c = g_utf8_get_char(text);
    uint32_t hw = 0;
    gboolean shift = FALSE;
    for (size_t i = 0; c < 128 && c != '*' && c != '#' && !hw && i < G_N_ELEMENTS(key_rows); i++) {
        const char *p = strchr(key_rows[i].plain, (int)c), *s = strchr(key_rows[i].shifted, (int)c);
        if (p)
            hw = key_rows[i].first + (uint32_t)(p - key_rows[i].plain);
        else if (s)
            hw = key_rows[i].first + (uint32_t)(s - key_rows[i].shifted), shift = TRUE;
    }
    real_key(v, wpe_unicode_to_key_code(c), hw, shift ? wpe_input_keyboard_modifier_shift : 0);
}

/* The keys of nav.js's steps through the text fields of the frame with the
 * page's focus, which bridge.js takes from the frame before its page has
 * them: a frame of another site gives the focus to its own fields only in
 * the course of a user's gesture until it had one (WebKit's rule), so each
 * step is a key press of WebKit's own, of a key no phone has. F21 to F24,
 * up, down, left, right, from the frame's focus (Shift: into the frame);
 * F20 takes the focus on into the frame that would hold the keys. */
static uint32_t step_sym(const char *way) {
    static const struct {
        const char *way;
        uint32_t sym;
    } ways[] = {{"up", WPE_KEY_F21}, {"down", WPE_KEY_F22}, {"left", WPE_KEY_F23}, {"right", WPE_KEY_F24}};
    for (size_t i = 0; i < G_N_ELEMENTS(ways); i++)
        if (!strcmp(way, ways[i].way))
            return ways[i].sym;
    return 0;
}

/* A key (or a finger's probe) whose answer comes after the page's script
 * ran: the view it was for, which may have closed meanwhile (its web view,
 * which the call holds, tells it from one opened since), the key and its
 * character (the probe's number). */
struct key_asked {
    int id;
    WebKitWebView *web;
    char *key, *text;
};

static struct view *key_view(const struct key_asked *k) {
    for (guint i = 0; views && i < views->len; i++) {
        struct view *v = g_ptr_array_index(views, i);
        if (v->id == k->id && v->web == k->web)
            return v;
    }
    return NULL;
}

static char *string_of(JSCValue *r) {
    char *s = r && jsc_value_is_string(r) ? jsc_value_to_string(r) : NULL;
    g_clear_object(&r);
    return s;
}

static char *key_answer(GObject *o, GAsyncResult *res) {
    return string_of(webkit_web_view_evaluate_javascript_finish(WEBKIT_WEB_VIEW(o), res, NULL));
}

static void key_done(struct key_asked *k) {
    g_free(k->key), g_free(k->text);
    g_free(k);
}

/* A step into a frame goes on into the frames inside it the step gave the
 * focus to, a key (Ctrl) for each, after the messages of a step out of a
 * frame ran (the frame above may give the focus to another): up to three
 * frames down. */
static gboolean step_on(gpointer data) {
    struct key_asked *k = data;
    struct view *v = key_view(k);
    for (int i = 0; v && i < 3; i++)
        real_key(v, step_sym(k->key), 0, wpe_input_keyboard_modifier_control);
    key_done(k);
    return G_SOURCE_REMOVE;
}

/* nav.js's answer to a key. "real": the focus or the page takes it, as
 * WebKit's own key event, whose fate nav.js sees (a character the page
 * lets by comes back in its unused message); "real-in" to a frame, after
 * F20s that take the focus on into a frame inside it that would hold it.
 * "step-" and a way: a step of the ring through the text fields of the
 * frame with the page's focus, from the field it is on; "enter-" and a
 * way, into the frame the ring came to (Shift; step_sym). "native" to OK:
 * a list box, which opens on a real space, as a keyboard user opens it. A
 * character the page did not take, or that found no page to take it (no
 * nav.js, a page still loading), is the shell's; Back that found nothing
 * holding the keys (it had let go as the shell sent it) is the page's
 * Back. */
static void on_key(GObject *o, GAsyncResult *res, gpointer data) {
    struct key_asked *k = data;
    char *s = key_answer(o, res);
    struct view *v = key_view(k);
    if (!v) {
    } else if (s && (!strcmp(s, "real") || !strcmp(s, "real-in"))) {
        for (int i = 0; s[4] && i < 3; i++)
            real_key(v, WPE_KEY_F20, 0, 0);
        real_key_of(v, k->key, k->text);
    } else if (s && (g_str_has_prefix(s, "step-") || g_str_has_prefix(s, "enter-")) && step_sym(strchr(s, '-') + 1)) {
        const char *way = strchr(s, '-') + 1;
        real_key(v, step_sym(way), 0, *s == 'e' ? wpe_input_keyboard_modifier_shift : 0);
        struct key_asked *on = g_new0(struct key_asked, 1);
        on->id = k->id, on->web = k->web, on->key = g_strdup(way);
        g_timeout_add(50, step_on, on);
    } else if (!strcmp(k->key, "enter")) {
        if (s && !strcmp(s, "native"))
            real_key(v, WPE_KEY_space, 0, 0);
    } else if (!strcmp(k->key, "text")) {
        if (!s || strcmp(s, "taken")) {
            char *text = json_quote(k->text);
            char *msg = g_strdup_printf("{\"t\":\"unused\",\"view\":%d,\"text\":%s}", k->id, text);
            send_json(msg);
            g_free(msg), g_free(text);
        }
    } else if (!strcmp(k->key, "escape") && (!s || !*s)) {
        view_back(v);
    }
    g_free(s);
    key_done(k);
}

static struct key_asked *key_asked_new(struct view *v, const char *key, const char *text) {
    struct key_asked *k = g_new0(struct key_asked, 1);
    k->id = v->id, k->web = v->web, k->key = g_strdup(key), k->text = g_strdup(text);
    return k;
}

static void key_ask(struct view *v, const char *js, const char *key, const char *text) {
    webkit_web_view_evaluate_javascript(v->web, js, -1, NULL, NULL, NULL, on_key, key_asked_new(v, key, text));
}

void view_key(struct view *v, const char *key, const char *text) {
    burst_input(v);
    if (!strcmp(key, "enter")) {
        key_ask(v, "window.__phoneNav?window.__phoneNav.activate():''", key, NULL);
    } else if (!strcmp(key, "up") || !strcmp(key, "down") || !strcmp(key, "left") || !strcmp(key, "right")) {
        char *js = g_strdup_printf("window.__phoneNav&&window.__phoneNav.move('%s')", key);
        key_ask(v, js, key, NULL);
        g_free(js);
    } else if (!strcmp(key, "escape")) {
        key_ask(v, "window.__phoneNav&&window.__phoneNav.escape?window.__phoneNav.escape():''", key, NULL);
    } else if (!strcmp(key, "text") && text && *text && strlen(text) <= 16 && g_utf8_validate(text, -1, NULL)) {
        char *quoted = json_quote(text);
        char *js = g_strdup_printf("window.__phoneNav&&window.__phoneNav.press?window.__phoneNav.press(%s):''", quoted);
        key_ask(v, js, key, text);
        g_free(js), g_free(quoted);
    }
}

/* The pointer goes to x, y and clicks, and the page has the tap as its own:
 * what is there takes the focus (a text field its caret at the point), a
 * link is followed, a button pressed, the page's handlers run; nav.js moves
 * its ring there. WebKit takes the pointer in the surface's pixels and
 * divides them by the scale, as it draws. */
void view_tap(struct view *v, int x, int y) {
    if (x < 0 || y < 0 || x >= v->w || y >= v->h)
        return;
    burst_input(v);
    struct wpe_input_pointer_event e = {.type = wpe_input_pointer_event_type_motion,
                                        .time = (uint32_t)(g_get_monotonic_time() / 1000), .x = x, .y = y};
    wpe_view_backend_dispatch_pointer_event(v->backend, &e);
    e.type = wpe_input_pointer_event_type_button, e.button = 1, e.state = 1;
    e.modifiers = wpe_input_pointer_modifier_button1;
    wpe_view_backend_dispatch_pointer_event(v->backend, &e);
    e.state = 0, e.modifiers = 0;
    wpe_view_backend_dispatch_pointer_event(v->backend, &e);
    v->tap_at = g_get_monotonic_time();
    fprintf(stderr, "phone-webview: view %d: tap at %d,%d\n", v->id, x, y);
}

/* WebKit flings the page on itself when a wheel gesture ends, at the speed
 * of its wheel steps of the last 150 ms (ScrollAnimationKinetic): the Shell
 * flings it, so the end comes once those are older. */
#define SCROLL_END_MS 200

static void axis(struct view *v, int dx, int dy) {
    struct wpe_input_axis_2d_event e = {
        .base = {.type = (enum wpe_input_axis_event_type)(wpe_input_axis_event_type_mask_2d | wpe_input_axis_event_type_motion_smooth),
                 .time = (uint32_t)(g_get_monotonic_time() / 1000), .x = v->scroll_x, .y = v->scroll_y},
        .x_axis = -dx, .y_axis = -dy};
    wpe_view_backend_dispatch_axis_event(v->backend, &e.base);
}

/* A step of no motion is WebKit's end of the gesture. */
static gboolean end_scroll(gpointer data) {
    struct view *v = data;
    v->scroll_end = 0, v->scrolling = FALSE;
    axis(v, 0, 0);
    return G_SOURCE_REMOVE;
}

/* A finger's drag: WebKit takes each step as a touchpad's scroll at x, y
 * (precise wheel steps of the surface's pixels, which it divides by the
 * scale as it draws), so what a wheel there scrolls scrolls: a nested
 * scroller first, then the page. Its end says how far it went. */
void view_scroll(struct view *v, int x, int y, int dx, int dy, gboolean end) {
    v->scroll_x = CLAMP(x, 0, v->w - 1), v->scroll_y = CLAMP(y, 0, v->h - 1);
    if (dx || dy) {
        burst_input(v);
        if (v->scroll_end)
            g_source_remove(v->scroll_end);
        v->scroll_end = 0, v->scrolling = TRUE;
        axis(v, dx, dy);
        v->scroll_dx += dx, v->scroll_dy += dy;
    }
    if (!end)
        return;
    fprintf(stderr, "phone-webview: view %d: scroll by %d,%d\n", v->id, v->scroll_dx, v->scroll_dy);
    v->scroll_dx = v->scroll_dy = 0;
    if (v->scrolling && !v->scroll_end)
        v->scroll_end = g_timeout_add(SCROLL_END_MS, end_scroll, v);
}

static void probed(int id, int n, const char *takes) {
    char msg[96];
    snprintf(msg, sizeof msg, "{\"t\":\"probed\",\"view\":%d,\"n\":%d,\"takes\":\"%s\"}", id, n, takes);
    send_json(msg);
}

static void on_probed(GObject *o, GAsyncResult *res, gpointer data) {
    struct key_asked *k = data;
    char *s = string_of(webkit_web_view_call_async_javascript_function_finish(WEBKIT_WEB_VIEW(o), res, NULL));
    if (key_view(k))
        probed(k->id, atoi(k->text), s && (!strcmp(s, "x") || !strcmp(s, "y") || !strcmp(s, "xy")) ? s : "");
    g_free(s);
    key_done(k);
}

/* touch.js says: the axes along which the page keeps a finger come down
 * there from panning it (x, y, xy), by its touch-action and its touch
 * listeners, "" for none; under a frame, the frame's document's, which
 * touch.js asks another origin's frame for with the key (its promise,
 * awaited, settles within its FRAME_WAIT). A page none of whose frames
 * gave an element a finger's listener (touchy) is not asked. */
void view_probe(struct view *v, int n, int x, int y) {
    if (!v->touchy || x < 0 || y < 0 || x >= v->w || y >= v->h) {
        probed(v->id, n, "");
        return;
    }
    char *js = g_strdup_printf("return window.__phoneTouch ? window.__phoneTouch.takes(%d, %d, %d, '%s') : ''", x, y, v->w, touch_key());
    char num[16];
    snprintf(num, sizeof num, "%d", n);
    webkit_web_view_call_async_javascript_function(v->web, js, -1, NULL, NULL, NULL, NULL, on_probed, key_asked_new(v, "probe", num));
    g_free(js);
}

/* WebKit takes the finger as a touchscreen's, one finger, in the surface's
 * pixels (divided by the scale, as a tap's), and gives the page touch
 * events and pointer events of type touch at what is under it; touch.js
 * keeps WebKit's own gestures of a touch (a scroll, a click) off it. A down
 * while one is down lifts that one first; libwpe has no cancel. */
void view_touch(struct view *v, const char *phase, int x, int y) {
    enum wpe_input_touch_event_type type = wpe_input_touch_event_type_null;
    if (!strcmp(phase, "down"))
        type = wpe_input_touch_event_type_down;
    else if (!strcmp(phase, "move"))
        type = wpe_input_touch_event_type_motion;
    else if (!strcmp(phase, "up") || !strcmp(phase, "cancel"))
        type = wpe_input_touch_event_type_up;
    if (type == wpe_input_touch_event_type_null || (type != wpe_input_touch_event_type_down && !v->touching))
        return;
    if (type == wpe_input_touch_event_type_down && v->touching)
        view_touch(v, "cancel", v->touch_x, v->touch_y);
    burst_input(v);
    v->touch_x = CLAMP(x, 0, v->w - 1), v->touch_y = CLAMP(y, 0, v->h - 1);
    struct wpe_input_touch_event_raw p = {
        .type = type, .time = (uint32_t)(g_get_monotonic_time() / 1000), .id = 0, .x = v->touch_x, .y = v->touch_y};
    struct wpe_input_touch_event e = {.touchpoints = &p, .touchpoints_length = 1, .type = type, .id = 0, .time = p.time};
    wpe_view_backend_dispatch_touch_event(v->backend, &e);
    if (type == wpe_input_touch_event_type_down) {
        v->touching = TRUE, v->touch_moves = 0;
        v->touch_x0 = v->touch_x, v->touch_y0 = v->touch_y;
    } else if (type == wpe_input_touch_event_type_motion) {
        v->touch_moves++;
    } else {
        v->touching = FALSE;
        fprintf(stderr, "phone-webview: view %d: touch from %d,%d to %d,%d in %d moves%s\n", v->id, v->touch_x0, v->touch_y0,
                v->touch_x, v->touch_y, v->touch_moves, strcmp(phase, "cancel") ? "" : ", cancelled");
    }
}

void view_back(struct view *v) {
    if (webkit_web_view_can_go_back(v->web)) {
        clear_focus(v);
        crash_seen(v);
        v->asked = TRUE;
        webkit_web_view_go_back(v->web);
    }
}

/* A view off screen is hidden from the engine, which then stops painting
 * it; its timers run on (WPE does not slow a hidden page's). */
void view_show(struct view *v, gboolean visible) {
    uint32_t s = wpe_view_activity_state_visible | wpe_view_activity_state_focused;
    gboolean was_hidden = v->hidden;
    v->hidden = !visible;
    if (visible) {
        wpe_view_backend_add_activity_state(v->backend, s);
        if (was_hidden && v->waiting) {
            v->frame_at = g_get_monotonic_time();
            complete_frame(v);
        }
    } else {
        wpe_view_backend_remove_activity_state(v->backend, s);
        if (v->frame_done)
            g_source_remove(v->frame_done);
        v->frame_done = 0;
    }
}

void view_set_value(struct view *v, const char *value, uint32_t seq) {
    burst_input(v);
    if (v->framed.id) {
        v->pushed = v->framed.seq = v->framed.text_seq = v->framed.sent = seq;
        g_free(v->framed.value), g_free(v->framed.text);
        v->framed.value = g_strdup(value ? value : "");
        v->framed.text = g_strdup(v->framed.value);
        framed_give(v);
        return;
    }
    g_free(v->value);
    v->value = g_strdup(value ? value : "");
    v->pushed = v->value_seq = seq;
    char *q = json_quote(v->value);
    char *js = g_strdup_printf("window.__phoneNav&&window.__phoneNav.setValue(%s,%u)", q, seq);
    run_js(v, js);
    g_free(js), g_free(q);
}

void view_submit(struct view *v) {
    if (v->framed.id) {
        v->framed.submit = TRUE;
        framed_give(v);
        return;
    }
    run_js(v, "window.__phoneNav&&window.__phoneNav.submit()");
}

void view_reply(struct view *v, int id, gboolean ok, const char *json) {
    WebKitScriptMessageReply *r = g_hash_table_lookup(v->calls, GINT_TO_POINTER(id));
    if (!r)
        return;
    g_hash_table_remove(v->calls, GINT_TO_POINTER(id));
    char *s = g_strdup_printf("{\"ok\":%s,\"value\":%s}", ok ? "true" : "false", json ? json : "null");
    JSCValue *answer = jsc_value_new_string(json_context(), s);
    webkit_script_message_reply_return_value(r, answer);
    webkit_script_message_reply_unref(r);
    g_object_unref(answer);
    g_free(s);
}

void view_answer(struct view *v, int id, gboolean ok, const char *text) {
    WebKitScriptDialog *d = g_hash_table_lookup(v->dialogs, GINT_TO_POINTER(id));
    if (!d)
        return;
    g_hash_table_remove(v->dialogs, GINT_TO_POINTER(id));
    switch (webkit_script_dialog_get_dialog_type(d)) {
    case WEBKIT_SCRIPT_DIALOG_CONFIRM:
    case WEBKIT_SCRIPT_DIALOG_BEFORE_UNLOAD_CONFIRM:
        webkit_script_dialog_confirm_set_confirmed(d, ok);
        break;
    case WEBKIT_SCRIPT_DIALOG_PROMPT:
        if (ok)
            webkit_script_dialog_prompt_set_text(d, text ? text : "");
        break;
    default:
        break;
    }
    webkit_script_dialog_close(d);
    webkit_script_dialog_unref(d);
}

void view_choose(struct view *v, int id, int index) {
    WebKitOptionMenu *m = g_hash_table_lookup(v->menus, GINT_TO_POINTER(id));
    if (!m)
        return;
    g_hash_table_remove(v->menus, GINT_TO_POINTER(id));
    if (index >= 0 && (guint)index < webkit_option_menu_get_n_items(m))
        webkit_option_menu_activate_item(m, (guint)index);
    webkit_option_menu_close(m);
    g_object_unref(m);
}

static void on_cleared(GObject *o, GAsyncResult *res, gpointer data) {
    struct view *v = data;
    GError *err = NULL;
    gboolean ok = webkit_website_data_manager_clear_finish(WEBKIT_WEBSITE_DATA_MANAGER(o), res, &err);
    if (!ok)
        fprintf(stderr, "phone-webview: clearing website data: %s\n", err ? err->message : "failed");
    g_clear_error(&err);
    char msg[80];
    snprintf(msg, sizeof msg, "{\"t\":\"cleared\",\"view\":%d,\"ok\":%s}", v->id, ok ? "true" : "false");
    send_json(msg);
}

/* The kinds of data a site keeps, as the shell names them. */
static void append_site_types(GString *s, WebKitWebsiteDataTypes t) {
    const WebKitWebsiteDataTypes cache = WEBKIT_WEBSITE_DATA_MEMORY_CACHE | WEBKIT_WEBSITE_DATA_DISK_CACHE;
    const char *sep = "";
    g_string_append_c(s, '[');
    if (t & WEBKIT_WEBSITE_DATA_COOKIES)
        g_string_append(s, "\"cookies\""), sep = ",";
    if (t & ~(WEBKIT_WEBSITE_DATA_COOKIES | cache))
        g_string_append_printf(s, "%s\"storage\"", sep), sep = ",";
    if (t & cache)
        g_string_append_printf(s, "%s\"cache\"", sep);
    g_string_append_c(s, ']');
}

static void on_sites(GObject *o, GAsyncResult *res, gpointer data) {
    int id = GPOINTER_TO_INT(data);
    GList *list = webkit_website_data_manager_fetch_finish(WEBKIT_WEBSITE_DATA_MANAGER(o), res, NULL);
    GString *s = g_string_new(NULL);
    g_string_append_printf(s, "{\"t\":\"sites\",\"view\":%d,\"sites\":[", id);
    for (GList *l = list; l; l = l->next) {
        char *name = json_quote(webkit_website_data_get_name(l->data));
        g_string_append_printf(s, "%s{\"name\":%s,\"types\":", l == list ? "" : ",", name);
        append_site_types(s, webkit_website_data_get_types(l->data));
        g_string_append_c(s, '}');
        g_free(name);
    }
    g_string_append(s, "]}");
    send_json(s->str);
    g_string_free(s, TRUE);
    g_list_free_full(list, (GDestroyNotify)webkit_website_data_unref);
}

/* Deleting one site's data: fetch the records, remove the site's. */
struct forget {
    int id;
    char *name;
};

static void forgot(struct forget *f, gboolean ok) {
    char *name = json_quote(f->name);
    char *msg = g_strdup_printf("{\"t\":\"forgot\",\"view\":%d,\"name\":%s,\"ok\":%s}", f->id, name, ok ? "true" : "false");
    send_json(msg);
    g_free(msg), g_free(name), g_free(f->name), g_free(f);
}

static void on_removed(GObject *o, GAsyncResult *res, gpointer data) {
    GError *err = NULL;
    gboolean ok = webkit_website_data_manager_remove_finish(WEBKIT_WEBSITE_DATA_MANAGER(o), res, &err);
    if (!ok)
        fprintf(stderr, "phone-webview: deleting website data: %s\n", err ? err->message : "failed");
    g_clear_error(&err);
    forgot(data, ok);
}

static void on_fetched_for_forget(GObject *o, GAsyncResult *res, gpointer data) {
    struct forget *f = data;
    GList *list = webkit_website_data_manager_fetch_finish(WEBKIT_WEBSITE_DATA_MANAGER(o), res, NULL);
    GList *pick = NULL;
    for (GList *l = list; l; l = l->next)
        if (!g_strcmp0(webkit_website_data_get_name(l->data), f->name))
            pick = g_list_prepend(pick, l->data);
    if (pick)
        webkit_website_data_manager_remove(WEBKIT_WEBSITE_DATA_MANAGER(o), WEBKIT_WEBSITE_DATA_ALL, pick, NULL, on_removed, f);
    else
        forgot(f, FALSE);
    g_list_free(pick);
    g_list_free_full(list, (GDestroyNotify)webkit_website_data_unref);
}

void view_control(struct view *v, const char *op, const char *text, double value) {
    WebKitFindController *fc = webkit_web_view_get_find_controller(v->web);
    if (!strcmp(op, "reload")) {
        clear_focus(v);
        crash_seen(v);
        reload(v);
    } else if (!strcmp(op, "forward")) {
        if (webkit_web_view_can_go_forward(v->web)) {
            clear_focus(v);
            crash_seen(v);
            v->asked = TRUE;
            webkit_web_view_go_forward(v->web);
        }
    } else if (!strcmp(op, "stop")) {
        webkit_web_view_stop_loading(v->web);
    } else if (!strcmp(op, "zoom")) {
        webkit_web_view_set_zoom_level(v->web, value < 0.5 ? 0.5 : value > 3 ? 3 : value);
        send_state(v);
    } else if (!strcmp(op, "find") && text && *text) {
        webkit_find_controller_search(fc, text, WEBKIT_FIND_OPTIONS_CASE_INSENSITIVE | WEBKIT_FIND_OPTIONS_WRAP_AROUND, G_MAXUINT);
    } else if (!strcmp(op, "find_next")) {
        webkit_find_controller_search_next(fc);
    } else if (!strcmp(op, "find_prev")) {
        webkit_find_controller_search_previous(fc);
    } else if (!strcmp(op, "find_end")) {
        webkit_find_controller_search_finish(fc);
    } else if (!strcmp(op, "clear_data")) {
        WebKitWebsiteDataManager *dm = webkit_network_session_get_website_data_manager(webkit_web_view_get_network_session(v->web));
        webkit_website_data_manager_clear(dm, WEBKIT_WEBSITE_DATA_ALL, 0, NULL, on_cleared, v);
    } else if (!strcmp(op, "sites")) {
        WebKitWebsiteDataManager *dm = webkit_network_session_get_website_data_manager(webkit_web_view_get_network_session(v->web));
        webkit_website_data_manager_fetch(dm, WEBKIT_WEBSITE_DATA_ALL, NULL, on_sites, GINT_TO_POINTER(v->id));
    } else if (!strcmp(op, "forget_site") && text && *text) {
        WebKitWebsiteDataManager *dm = webkit_network_session_get_website_data_manager(webkit_web_view_get_network_session(v->web));
        struct forget *f = g_new0(struct forget, 1);
        f->id = v->id, f->name = g_strdup(text);
        webkit_website_data_manager_fetch(dm, WEBKIT_WEBSITE_DATA_ALL, NULL, on_fetched_for_forget, f);
    }
}

void view_files(struct view *v, int id, char **names) {
    WebKitFileChooserRequest *r = g_hash_table_lookup(v->choosers, GINT_TO_POINTER(id));
    if (!r)
        return;
    g_hash_table_remove(v->choosers, GINT_TO_POINTER(id));
    GPtrArray *paths = g_ptr_array_new_with_free_func(g_free);
    for (int i = 0; names && names[i]; i++) {
        char *base = g_path_get_basename(names[i]);
        if (*base && *base != '.')
            g_ptr_array_add(paths, g_build_filename(g_get_home_dir(), "uploads", base, NULL));
        g_free(base);
    }
    g_ptr_array_add(paths, NULL);
    if (paths->len > 1)
        webkit_file_chooser_request_select_files(r, (const gchar *const *)paths->pdata);
    else
        webkit_file_chooser_request_cancel(r);
    g_ptr_array_free(paths, TRUE);
    g_object_unref(r);
}

/* Where a download goes and how it ended, for the shell. The name is the
 * server's, without directories; the shell checks it again. */
static gboolean on_destination(WebKitDownload *d, gchar *suggested, gpointer data) {
    (void)data;
    char *dir = g_build_filename(g_get_home_dir(), "downloads", NULL);
    g_mkdir_with_parents(dir, 0700);
    char *base = g_path_get_basename(suggested && *suggested ? suggested : "download");
    if (*base == '.' || !strcmp(base, G_DIR_SEPARATOR_S)) {
        g_free(base);
        base = g_strdup("download");
    }
    char *path = g_build_filename(dir, base, NULL);
    webkit_download_set_allow_overwrite(d, TRUE);
    webkit_download_set_destination(d, path);
    g_free(path), g_free(base), g_free(dir);
    return TRUE;
}

static void download_done(WebKitDownload *d, struct view *v, gboolean ok) {
    const char *dest = webkit_download_get_destination(d);
    char *base = dest ? g_path_get_basename(dest) : g_strdup("");
    char *name = json_quote(base);
    WebKitURIResponse *res = webkit_download_get_response(d);
    char *mime = json_quote(res ? webkit_uri_response_get_mime_type(res) : "");
    char *msg = g_strdup_printf("{\"t\":\"download\",\"view\":%d,\"name\":%s,\"mime\":%s,\"ok\":%s}", v ? v->id : 0, name, mime,
                                ok ? "true" : "false");
    send_json(msg);
    g_free(msg), g_free(mime), g_free(name), g_free(base);
}

static void on_download_finished(WebKitDownload *d, gpointer data) { download_done(d, data, TRUE); }

static void on_download_failed(WebKitDownload *d, GError *err, gpointer data) {
    fprintf(stderr, "phone-webview: download failed: %s\n", err ? err->message : "?");
    g_signal_handlers_disconnect_by_func(d, on_download_finished, data);
    download_done(d, data, FALSE);
}

void view_download(WebKitDownload *d, struct view *v) {
    g_signal_connect(d, "decide-destination", G_CALLBACK(on_destination), v);
    g_signal_connect(d, "finished", G_CALLBACK(on_download_finished), v);
    g_signal_connect(d, "failed", G_CALLBACK(on_download_failed), v);
}
