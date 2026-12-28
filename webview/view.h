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
    double scale;          /* its pixels a CSS pixel, as the shell asked */
    uint32_t css_w, css_h; /* the page, CSS pixels */
    /* Frames come through shared memory (exportable) or, on the GPU path
     * (gpu.h), in buffers of the pool's: bufs, buf_w x buf_h, WebKit's
     * size; unread counts the frames whose buffer could not be read. */
    struct wpe_view_backend_exportable_fdo *exportable;
    struct wpe_view_backend_dmabuf_pool_fdo *pool;
    GPtrArray *bufs;
    int buf_w, buf_h;
    unsigned unread;
    int stale; /* frames of the size before view_resize still to let go of (view.c's stale_frame) */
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
     * the shell said the view is not visible; shown: the newest frame the
     * shell said the panel showed. */
    gboolean waiting, presented, late, hidden;
    int hz;
    uint32_t shown;
    gint64 frame_at;  /* when the last frame was complete (going by hz: when it was due) */
    gint64 due;       /* when frame_done completes the newest one */
    guint frame_done; /* the source that will complete it (0: none) */
    gboolean watchdog; /* frame_done is the wait for the shell's word, not a period of hz */
    unsigned lates;    /* how often that word did not come */
    /* Frames handed over in their buffers (view.c's hand_over): the shell
     * takes them to the renderer (open's and panel's handover); next_buf
     * numbers the buffers given to the shell; starved: the newest frame is
     * due, but RING buffers carry frames still shown or to be, so it waits
     * for one to come back; handed: the frames handed over so far. */
    gboolean handover, starved;
    int next_buf;
    unsigned handed;
    char focus[256];
    char edit[16]; /* the focused text field's kind, "" when none */
    /* nav.js: the focus is on a control of the page's own that takes the
     * keys itself, or the page takes them itself with nothing focused
     * (keys; listens while it has taken none yet, Back being still Back);
     * freed: OK gives back the keys the one or the other let go of. */
    gboolean keys, listens, freed;
    gboolean fullscreen; /* an element of the page is shown full screen (view.c's on_fullscreen) */
    /* nav.js shows its link hints, which have the characters typed and
     * Back until one is chosen or they end. */
    gboolean hints;
    char *value;   /* its text */
    /* The http or https address of the top page's link the focus is on,
     * NULL when it is on none (a browser opens it in a new page). */
    char *link;
    /* The host app opens the page's new windows itself (the shell's
     * windows): view.c's new_window. opener: the shell gives the view of
     * one opened by window.open to the app's next new page
     * (view_window), whose opener this page then is. */
    gboolean windows, opener;
    /* Made for a page's window.open (view_window), related to that page's
     * view: its page's window.close() goes to the shell (view.c's
     * on_close), no other's. */
    gboolean popup;
    /* The shell numbers the texts it sets (view_set_value): pushed is the
     * last; value_seq the last the page had taken when value was said;
     * committed what pushed was as the page now shown committed, those
     * being all taken there (that page has none of them to take). */
    uint32_t pushed, value_seq, committed;
    /* A text field in a frame, or an editable region of the top page, that
     * has the page's focus, or another stop of the ring in a frame (a
     * link, a button: edit empty), said by call.js out of the pages' reach
     * (view.c's on_framed): its document's id (NULL when none) and n, that
     * document's count of the fields it said; its kind, name and text, and
     * the last of the shell's texts it took (seq, as value_seq); the answer
     * a field's last word waits for (NULL: none waits), which takes the
     * shell's next text or OK for it, and that text or OK while none waits;
     * native: OK opens the stop as the system's (a list box, a file field).
     * link: the http or https address of the link that stop is, as link
     * is the top page's.
     * sent: the last of the shell's texts that went to such a field, which
     * nav.js never had. */
    struct {
        char *id;
        uint32_t n, seq, text_seq, sent;
        char edit[16], focus[256];
        char *value, *text, *link;
        gboolean submit, native;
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
    /* again: the address loads again after a cancel nothing here asked
     * for, until that load starts (the state says it loads meanwhile);
     * tries: how many such loads in a row the one under way is. */
    gboolean again;
    int tries;
    gint64 tap_at;       /* when view_tap last clicked, until nav.js says what it came down on */
    gint64 sideways_at;  /* when on_key last made a step key left or right for a frame (video_said) */
    gint64 pressed_at;   /* when on_key last made OK for the ring's stop in a frame (press-in, video_said) */
    unsigned pointed;    /* the point nav.js's report answers (view_point), while it is sent; 0: none */
    unsigned pointing;   /* a point gone into a frame, until its call.js answers it; 0: none */
    /* picked: the state sent says a label of the link hints that only
     * bring the ring brought it (nav.js's or call.js's picked), while it
     * is sent; picking: such a label of a frame's was typed (hint_then's
     * "hint-on"), until that frame's call.js says its stop or the shell's
     * next key. */
    gboolean picked, picking;
    /* A finger's drag (view_scroll): where it has the wheel, how far it
     * scrolled the page so far, whether WebKit has a wheel gesture of it
     * not ended yet, and the source that will end it (0: none). */
    int scroll_x, scroll_y, scroll_dx, scroll_dy;
    gboolean scrolling;
    guint scroll_end;
    /* How far down the top page is scrolled, in CSS pixels, as nav.js last
     * said (0 once another page commits); restore: where the page opened is
     * to be scrolled once loaded (view_open's), 0 for nowhere or once the
     * user went on (burst_input); restore_uri: the address it is for, a
     * load that finishes at another (a redirect) staying at its top. */
    int scrolled, restore;
    char *restore_uri;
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

/* related: the view whose page opened this one's (WebKit's create), NULL
 * for none. */
struct view *view_new(int id, int w, int h, double scale, WebKitWebContext *ctx, WebKitSettings *settings,
                      WebKitUserContentFilter *filter, WebKitWebView *related);
void view_free(struct view *v);
/* The view made w x h at scale (checked as view_new's), as view_new made
 * it: a new surface sent to the shell, the frames from then on in it, and
 * the page laid out anew at its new CSS size; the buffers handed over go
 * back, given to the shell again when used again. */
void view_resize(struct view *v, int w, int h, double scale);
/* Opens url, scrolled scroll CSS pixels down once loaded (0: at its top). */
void view_open(struct view *v, const char *url, int scroll);
/* A key: up, down, left, right, enter; escape (Back while the focus or the
 * page takes the keys: the page's Escape, or it lets go of them; Back when
 * nothing takes them); text (a character, text, for what takes the keys:
 * the shell has it back in an unused message unless the page takes it);
 * pageup, pagedown, home, end (as text: back in an unused message with
 * the key's name, for the shell to scroll the page).
 * Those the page takes go to it as WebKit's own key events where nav.js
 * says so. */
void view_key(struct view *v, const char *key, const char *text);
/* The link hints: nav.js labels the controls on the screen, its frames'
 * too, the shell told how many in a hints message; a label typed opens
 * what it is on, or with focus only brings the ring there. zoom: how much
 * bigger than its own the shell draws its text (Large text), 1 to 3. */
void view_hints(struct view *v, gboolean focus, double zoom);
/* A finger's tap at x, y of the surface (its pixels): a touchscreen's, its
 * touch events, then a click there unless the page prevented them. */
void view_tap(struct view *v, int x, int y);
/* A finger's long press at x, y of the surface: nav.js's ring goes to the
 * link or control there without pressing it, in a frame too, or to none,
 * and the state that says so carries pointed n. */
void view_point(struct view *v, int x, int y, int n);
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
/* Back: out of the page's full screen first, else to the page before. */
void view_back(struct view *v);
void view_show(struct view *v, gboolean visible);
/* The panel's refresh rate (0: 60 Hz), whether the shell says when the
 * panel has shown a frame (view_presented), and whether it takes frames
 * handed over in their buffers to the renderer. */
void view_panel(struct view *v, int hz, gboolean presented, gboolean handover);
/* The panel has shown frame seq of the view, and those before it. */
void view_presented(struct view *v, uint32_t seq);
/* gpu.c: the web process let go of buffer b of v's. */
struct gpu_buf;
void view_buf_gone(struct view *v, struct gpu_buf *b);
void view_set_value(struct view *v, const char *value, uint32_t seq);
void view_submit(struct view *v);
void view_reply(struct view *v, int id, gboolean ok, const char *json);
void view_answer(struct view *v, int id, gboolean ok, const char *text);
void view_choose(struct view *v, int id, int index);
/* The host app's page controls: reload, forward, stop, zoom {value},
 * find {text}, find_next, find_prev, find_end, scroll {text: up, down,
 * top, bottom}, clear_data, sites (the sites keeping data, for the shell's
 * list), fullscreen (a video of the page shown alone, nav.js's pick, or no
 * longer); and the shell's own forget_site {text: the site}. */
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

/* phone-webview.c: a window v's page opened to uri by window.open, for the
 * shell to give to the host app's next new page: a view related to v's, in
 * its web process, so that v's page is its opener, at v's size, hidden
 * until the shell shows it. Its number is below 0, the shell's being
 * above, and the window message saying it goes before any of its own. */
WebKitWebView *view_window(struct view *v, const char *uri);
/* A window to uri has no address of its own away from the page that
 * opened it (none or about:blank, which that page writes into, blob:):
 * only its view_window shows it. Not a data: one: WebKit loads no data:
 * address in a top frame a page opened (allow-top-navigation-to-data-urls,
 * off), so its window would stay empty. */
gboolean blank_window(const char *uri);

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
