/* One page of a host app: a WebKit view rendering off screen into its own
 * media surface. All views of an app live in one phone-webview process and
 * share its network process and storage. */
#pragma once

#include <stdint.h>
#include <wpe/fdo.h>
#include <wpe/webkit.h>

#include "framestats.h"

struct wpe_view_backend_dmabuf_pool_fdo;

struct view {
    int id;
    int w, h;              /* the surface, physical pixels */
    uint32_t css_w, css_h; /* the page, CSS pixels */
    /* Frames come through shared memory (exportable) or, on the GPU path
     * (gpu.h), in buffers of the pool's: bufs, buf_w x buf_h, WebKit's
     * size; unread counts the frames whose buffer could not be read. */
    struct wpe_view_backend_exportable_fdo *exportable;
    struct wpe_view_backend_dmabuf_pool_fdo *pool;
    GPtrArray *bufs;
    int buf_w, buf_h;
    unsigned unread;
    struct wpe_view_backend *backend;
    WebKitWebView *web;
    uint8_t *surface;
    size_t surface_len;
    int surface_fd;
    uint32_t seq;
    gint64 copy_us; /* the frames' copying into the surface so far */
    /* Frame pacing (view.c): WebKit's newest frame is waiting until it is
     * complete; hz (0: 60) and presented as the shell last told
     * (view_panel); late: the shell's word that the panel showed a frame
     * did not come in time, so frames go by hz until one does; hidden:
     * the shell said the view is not visible. */
    gboolean waiting, presented, late, hidden;
    int hz;
    gint64 frame_at;  /* when the last frame was complete (going by hz: when it was due) */
    gint64 due;       /* when frame_done completes the newest one */
    guint frame_done; /* the source that will complete it (0: none) */
    gboolean watchdog; /* frame_done is the wait for the shell's word, not a period of hz */
    unsigned lates;    /* how often that word did not come */
    char focus[256];
    char edit[16]; /* the focused text field's kind, "" when none */
    /* nav.js: the focus is on a control of the page's own that takes the
     * keys itself, or the page takes them itself with nothing focused
     * (keys; listens while it has taken none yet, Back being still Back);
     * freed: OK gives back the keys the one or the other let go of. */
    gboolean keys, listens, freed;
    char *value;   /* its text */
    /* The shell numbers the texts it sets (view_set_value): pushed is the
     * last; value_seq the last the page had taken when value was said;
     * committed what pushed was as the page now shown committed, those
     * being all taken there (that page has none of them to take). */
    uint32_t pushed, value_seq, committed;
    /* A text field in a frame that has the page's focus, said by call.js
     * out of the pages' reach (view.c's on_framed): its document's id (NULL
     * when none) and n, that document's count of the fields it said; its
     * kind, name and text, and the last of the shell's texts it took (seq,
     * as value_seq); the answer its last word waits for (NULL: none waits),
     * which takes the shell's next text or OK for it, and that text or OK
     * while none waits. sent: the last of the shell's texts that went to a
     * frame's field, which nav.js never had. */
    struct {
        char *id;
        uint32_t n, seq, text_seq, sent;
        char edit[16], focus[256];
        char *value, *text;
        gboolean submit;
        WebKitScriptMessageReply *reply;
    } framed;
    GHashTable *dialogs; /* id -> WebKitScriptDialog, waiting for the shell */
    GHashTable *menus;   /* id -> WebKitOptionMenu */
    GHashTable *choosers; /* id -> WebKitFileChooserRequest */
    GHashTable *calls;    /* id -> WebKitScriptMessageReply of a phone.call, waiting for the shell */
    /* token -> the top page's origin: a frame the frames above it let have
     * the location (call.js) asks for it once by the token, under that
     * origin; cleared at each commit. */
    GHashTable *frame_tokens;
    /* The Permissions-Policy headers of documents' responses (frames'
     * too), by address without the fragment, one each, the oldest
     * replaced past 64: WebKit tells the pages nothing of them, nor this
     * process which frame a response is for, so each document's call.js
     * asks for its own as it starts (view.c's note_policy). */
    struct {
        char *uri, *header;
    } policies[64];
    unsigned next_policy;
    int next_ask;
    /* The committed page's origin as WebKit serializes a document's ("" before
     * one, or when it cannot be told), and whether a load has started that
     * has not committed: the page shown until then is still the one before.
     * asked: a load this view asked WebKit for (an address, back, forward,
     * reload, an error page) has not started yet. */
    char *origin;
    gboolean provisional, asked;
    gint64 crashes[3]; /* when the web process last ended, newest first */
    /* The web process ended and no frame has come since, so the surface
     * still holds the dead page: why ("" once the user loads again), NULL
     * otherwise. */
    char *crash;
    gboolean crash_memory; /* WebKit ended that web process at its memory limit */
    char *lost;          /* the address of a page whose web process ended before it committed, NULL otherwise */
    char *error;         /* why the page did not load (its error page is shown), NULL otherwise */
    gboolean error_next; /* the next load to start is that error page */
    gint64 tap_at;       /* when view_tap last clicked, until nav.js says what it came down on */
    /* A finger's drag (view_scroll): where it has the wheel, how far it
     * scrolled the page so far, whether WebKit has a wheel gesture of it
     * not ended yet, and the source that will end it (0: none). */
    int scroll_x, scroll_y, scroll_dx, scroll_dy;
    gboolean scrolling;
    guint scroll_end;
    /* touchy: the page shown, or a frame of it, gave some element a touch
     * or pointer listener (touch.js says so once a document), so
     * view_probe asks it.
     * touching: a finger is down on it as a touchscreen's (view_touch),
     * from touch_x0, touch_y0, now at touch_x, touch_y after touch_moves. */
    gboolean touchy, touching;
    int touch_x0, touch_y0, touch_x, touch_y, touch_moves;
    /* How smoothly the frames come (framestats.h), written to the log as
     * each burst ends; the source that will end it unless more comes (0:
     * none), and when. */
    struct frame_burst burst;
    guint burst_end;
    gint64 burst_at;
    /* sound.c: the pid of the web process whose sink last had a sound of
     * the view's, and since when WebKit says the view plays audio (0: it
     * does not). */
    int sound_pid;
    gint64 playing_since;
};

struct view *view_new(int id, int w, int h, double scale, WebKitWebContext *ctx, WebKitSettings *settings,
                      WebKitUserContentFilter *filter);
void view_free(struct view *v);
void view_open(struct view *v, const char *url);
/* A key: up, down, left, right, enter; escape (Back while the focus or the
 * page takes the keys: the page's Escape, or it lets go of them; Back when
 * nothing takes them); text (a character, text, for what takes the keys:
 * the shell has it back in an unused message unless the page takes it).
 * Those the page takes go to it as WebKit's own key events where nav.js
 * says so. */
void view_key(struct view *v, const char *key, const char *text);
/* A finger's tap at x, y of the surface (its pixels): a click there. */
void view_tap(struct view *v, int x, int y);
/* A step of a finger's drag at x, y of the surface: the page scrolled dx, dy
 * of its pixels right and down; end: the drag's last. */
void view_scroll(struct view *v, int x, int y, int dx, int dy, gboolean end);
/* A finger came down at x, y of the surface: what of its drag the page
 * (in a frame there, that frame's) takes there, said in a probed message
 * for n. */
void view_probe(struct view *v, int n, int x, int y);
/* A step of a finger's drag the page takes, at x, y of the surface: down,
 * move, up, or cancel (lifted where it is). */
void view_touch(struct view *v, const char *phase, int x, int y);
void view_back(struct view *v);
void view_show(struct view *v, gboolean visible);
/* The panel's refresh rate (0: 60 Hz) and whether the shell says when the
 * panel has shown a frame (view_presented). */
void view_panel(struct view *v, int hz, gboolean presented);
/* The panel has shown frame seq of the view, and those before it. */
void view_presented(struct view *v, uint32_t seq);
void view_set_value(struct view *v, const char *value, uint32_t seq);
void view_submit(struct view *v);
void view_reply(struct view *v, int id, gboolean ok, const char *json);
void view_answer(struct view *v, int id, gboolean ok, const char *text);
void view_choose(struct view *v, int id, int index);
/* The host app's page controls: reload, forward, stop, zoom {value},
 * find {text}, find_next, find_prev, find_end, clear_data, sites (the
 * sites keeping data, for the shell's list); and the shell's own
 * forget_site {text: the site}. */
void view_control(struct view *v, const char *op, const char *text, double value);
/* The files the user picked for the page's file field (names under
 * $HOME/uploads), or none: the field stays empty. */
void view_files(struct view *v, int id, char **names);
/* Downloads go to $HOME/downloads; the shell takes them into Files. */
void view_download(WebKitDownload *d, struct view *v);
/* Pauses the media elements of the view's page and of its frames of the
 * same origin (sound.c: phone-audiod stopped reading the page's sound). */
void view_pause_media(struct view *v);
/* Every view, NULL before the first. */
const GPtrArray *view_list(void);

/* phone-webview.c: the control socket and JSON. */
void send_json(const char *json);
void send_with_fd(const char *json, int fd);
char *json_quote(const char *s);
JSCContext *json_context(void);
/* A word of PHONE_WEBVIEW_DEBUG (a debug run's). */
gboolean debug_word(const char *word);

/* sound.c: the web processes' sound. sound_plugins before WebKit starts
 * a process; sound_start once the main loop is set up. sound_view_playing:
 * WebKit says the view plays audio, or no longer; sound_view_left: the
 * view's page is gone (another committed, the view closes), and its
 * sounds with it; sound_answer: the shell's ring for a sound (fd, which
 * it takes), or why there is none (fd -1). */
void sound_plugins(void);
void sound_start(void);
void sound_view_playing(struct view *v);
void sound_view_left(struct view *v, const char *why);
void sound_answer(int view, int id, int fd, const char *error);
