/*
 * phone-webview: the pixel side of web nodes (14 §5). One process per host
 * app, started by the shell inside the sandbox (the app's web uid, the app's
 * network permission); every web node of the app is a view in it, so the
 * app's pages share one network process, one cookie jar and one cache.
 * Each view renders off screen into a media surface of its own, which the
 * shell hands to the renderer the way it hands over video.
 *
 * fd 3 is a SOCK_SEQPACKET socket to the shell, one JSON object a packet;
 * every message but "ready" names its view. Descriptors go both ways: a
 * surface's memfd from the view to the shell, a sound's ring (phone-audiod's
 * memfd, on its way to kariosink) from the shell to the view:
 *   shell -> view  open {url,w,h,scale,hz,presented,handover} (w,h: the surface's pixels; scale: its
 *                    pixels a CSS pixel, which the page is laid out in whole ones of; hz,
 *                    presented, handover: as panel's)
 *                  open {url,scroll}                (scroll, only when not 0: the page is scrolled
 *                    that many CSS pixels down once loaded, unless the user went on first;
 *                    w,h... too for a new view)
 *                  close  show {visible}
 *                  size {w,h,scale}                 (the view made that size, as open's: the page
 *                    laid out anew, a new surface sent; the page's full screen on the whole
 *                    panel, and back)
 *                  panel {hz,presented,handover}    (the panel's refresh rate, 60 if none, and
 *                    whether presented comes: then a frame is complete once the panel has
 *                    shown it, else a period of hz after the last; handover: the shell takes
 *                    frames handed over in their buffers to the renderer; open's too)
 *                  presented {seq}                  (the panel has shown frame seq, and those before;
 *                    the buffers of frames before seq go back to the web process)
 *                  windows {on,opener}              (on: the host app opens the page's new windows
 *                    itself, those a user's gesture opened to an http or https address said in
 *                    window, the others not opened; off, as before this message: they open in
 *                    the view; opener, only when true: the shell gives the view of one
 *                    window.open opened to the app's next new page, window's opened, one
 *                    to no web address too)
 *                  key {key: up|down|left|right|enter}  back  (back: out of full screen first)
 *                  key {key: hints,focus,zoom}      (link hints, a frame's controls too, answered by
 *                    hints {n}; focus, only when true: a label brings the ring there alone;
 *                    zoom: the labels that much bigger, as the shell's Large text, 1 to 3)
 *                  tap {x,y}                        (a finger's, in the surface's pixels: a
 *                    touchscreen's, which WebKit clicks unless the page prevents the touch)
 *                  point {x,y,n}                    (a finger's long press at x,y: the focus goes
 *                    to the link or control there, in a frame too, pressing nothing, or to
 *                    none; the state that says so carries pointed n)
 *                  scroll {x,y,dx,dy,end}           (a finger's drag at x,y: dx,dy of the surface's
 *                    pixels right and down the page since the last; end, only when true: the
 *                    drag's last, its fling's included)
 *                  probe {n,x,y}                    (a finger came down at x,y: what of its drag
 *                    the page takes there, answered by probed; n numbers the fingers)
 *                  touch {phase,x,y}                (a step of a finger's drag the page takes:
 *                    down|move|up|cancel, a touchscreen's at x,y of the surface's pixels)
 *                  value {value,seq}  submit        (the focused text field; seq numbers the
 *                    shell's texts from 1, none from an older shell)
 *                  reply {id,ok,result|error}       (phone.call)
 *                  answer {id,ok,text}  choose {id,index}  (dialogs, list boxes)
 *                  control {op,text,value}          (the host app's page controls; fullscreen:
 *                    a video of the page shown alone, a frame's too, or no longer, no-video
 *                    if it has none)
 *                  files {id,names}                 (a file field's choice)
 *                  ring {id} with the ring's memfd (SCM_RIGHTS), or ring {id,error} without
 *                    one                            (the answer to sound: the ring phone-audiod
 *                    made for it, which goes on to the sink, or why there is none)
 *   view -> shell  ready {touch,point,resize,picks} (touch: it takes probe and touch; point: point;
 *                    resize: size; picks: its states say picked)
 *                  surface {w,h} with the memfd (SCM_RIGHTS)  frame {seq,buf}
 *                    (surface: again after a size, the frames from then on in it)
 *                    (buf, only on the GPU path with handover: the frame is in that buffer,
 *                    not in the surface)
 *                  buffer {buf,w,h,format,modifier,stride,offset,size} with its DMA-BUF
 *                    (SCM_RIGHTS)                   (a buffer frames are handed over in, once,
 *                    before the first frame in it: number buf of the view's, from 1; the
 *                    frame's w x h at offset, rows stride bytes apart, XR24 with that
 *                    DRM modifier, the DMA-BUF size bytes)
 *                  buffer-gone {buf}                (the web process let go of it: the shell lets
 *                    go of it once no frame it names is in it)
 *                  state {url,title,loading,focus,can_back,can_forward,zoom,edit,value,value_seq,
 *                    value_own,error,origin,provisional,crashed,memory,fullscreen,
 *                    link,pointed,picked}
 *                    (fullscreen, only when true: an element of the page is shown full
 *                    screen, in the view's size; back ends it)
 *                    (link, only on one: the http or https address of the link the
 *                    focus is on, the top page's or a frame's)
 *                    (pointed, only after a point: its n, the focus as it left it)
 *                    (picked, only when true, in that one state: a label of the link
 *                    hints that only bring the ring (focus) brought it to the focus
 *                    said, the one it was on already too; the state that ends them,
 *                    for a frame's the one that says the frame's stop)
 *                    (edit: the kind of text field that has the page's focus, by its
 *                    type or inputmode: text|search|email|url|password|tel|number;
 *                    "" for none, as once another page commits; value: its text;
 *                    value_seq: the seq of the last of the shell's texts the page had
 *                    taken when it said value, so that a value said before the page
 *                    took the shell's last text is known to be older than it;
 *                    value_own, only when true: value is a change the page made to
 *                    the field itself while it had the focus, said as it came)
 *                    (url: may be the coming page's before a load commits, where a
 *                    redirect goes or an address asked for, at that commit too;
 *                    origin: the committed page's, "" before one or when it cannot
 *                    be told; provisional, only when true: a load has started that
 *                    has not committed, the page before still runs)
 *                    (crashed, only when true: the web process ended and the
 *                    surface still holds the dead page; error says why;
 *                    memory, only when true: WebKit ended it at its memory
 *                    limit)
 *                    (scroll, only when not 0: how far down the top page is
 *                    scrolled, in CSS pixels, once it rests)
 *                  probed {n,takes}                 (takes: the axes along which the page takes
 *                    finger n's drag as a touchscreen's, x, y or xy; "" for none)
 *                  call {id,cap,args,origin}        (origin: the calling document's)
 *                  dialog {id,kind,message,default}
 *                  menu {id,items}  choose-file {id,types,multiple}  blocked {uri}
 *                  window {uri,opened}              (a new window the page opened, for the host app
 *                    to open: in a view told windows on, only; opened, only in one told
 *                    opener too, for a window.open: the window is view opened, below 0,
 *                    related to this one, so that this page is its opener; it loads uri
 *                    hidden until the shell takes it for a new page, its number staying,
 *                    and shows it, or closes it; such a window may have no web address:
 *                    uri "" or about:blank, which the page writes into, or a blob: one)
 *                  window-close {view}              (the page of such a view, window's opened,
 *                    called window.close(): the host app closes its page, or not; no other
 *                    view's page closes itself)
 *                  found {count}  download {name,mime,ok}  cleared {ok}  no-video
 *                  seek {at,length}                 (left or right sought the video the focus is
 *                    on, the top page's or a frame's: where it is now, of how long, in
 *                    seconds; length 0 where that is not known)
 *                  played {at,length,paused}        (OK played or paused that video, paused
 *                    saying which: where it is, of how long, as seek's)
 *                  refused (an open of a view whose size or scale bounds.h refuses)
 *                  sound {id,origin}                (a web process's kariosink asks for a ring
 *                    as a page's sound starts; origin: the committed page's, the page
 *                    the sound is taken to be of (sound.c); id numbers the sounds)
 *                  sound-close {id}                 (that sound is over: its ring given back,
 *                    its sink gone, the page left as another commits, the view closed;
 *                    also one the shell had not answered within 1.5 s, after which it
 *                    is asked no more until it answers)
 *
 *   phone-webview [--gpu [--soft-gl]] [--memory-limit MB [--memory-poll SECONDS]] [--cache-model viewer|browser|web]
 *                 [--big-cores N] [--block RULES.json]
 *
 * --big-cores: the phone's big cores, which the Shell counts (the sandbox
 * hides /sys): llvmpipe rasterizes on as many threads, 4 at most.
 *
 * --memory-limit: where WebKit ends a web process (its resident memory,
 * the libraries' pages too), below the cgroup limit of the whole tree;
 * --memory-poll: how often it measures. Without --memory-poll (an older
 * shell) WebKit keeps its own thresholds, which never end a process.
 *
 * --block: WebKit content blocker rules (share/phone/web/blocklist.json),
 * compiled once at start and applied to every view. --gpu: pages drawn
 * and composed on the GPU into buffers of its render node (gpu.h) where
 * that works, through shared memory without the GPU where not (one line
 * in the log says why). --soft-gl: pages drawn with GL on Mesa's software
 * rasterizer, frames through shared memory (a test machine's,
 * PHONE_WEBVIEW_GPU=soft).
 *
 * PHONE_WEBVIEW_DEBUG (a debug run's, from the shell; shell/webdebug.go)
 * may name: crash (a page whose address has kario-debug-crash ends its web
 * process as a crash does), gl-hw (Mesa may try the hardware and Zink
 * first), gpu-paint (WebKit paints with GL, not on the CPU), fake-audiod
 * (a fake phone-audiod takes the pages' sound and says what it heard,
 * instead of the shell's rings; sound.c), handover-copy (frames handed
 * over even where a CPU mapping of their buffers does not show them, and
 * copied into the surface too: make web-gpu-test's guest, whose virgl
 * keeps the GPU's pixels on the host and whose tests read the surface).
 */
#define _GNU_SOURCE
#include <dlfcn.h>
#include <errno.h>
#include <fcntl.h>
#include <sched.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <unistd.h>

#include <EGL/egl.h>
#include <EGL/eglext.h>
#include <glib-unix.h>
#include <wpe/unstable/fdo-shm.h>
#include <wpe/unstable/fdo-dmabuf.h>

#include "bounds.h"
#include "gpu.h"
#include "view.h"

#define CTL 3

#ifndef GL_RENDERER
#define GL_RENDERER 0x1F01
#define GL_VERSION 0x1F02
#endif

static JSCContext *json;
static GHashTable *views; /* id -> struct view */
static WebKitWebContext *context;
static WebKitSettings *settings;
static WebKitUserContentFilter *filter;

void send_json(const char *msg) {
    if (send(CTL, msg, strlen(msg), MSG_NOSIGNAL) < 0 && errno == EPIPE)
        exit(0);
}

void send_with_fd(const char *msg, int fd) {
    char ctl[CMSG_SPACE(sizeof(int))] = {0};
    struct iovec iov = {(void *)msg, strlen(msg)};
    struct msghdr m = {.msg_iov = &iov, .msg_iovlen = 1, .msg_control = ctl, .msg_controllen = sizeof ctl};
    struct cmsghdr *c = CMSG_FIRSTHDR(&m);
    c->cmsg_level = SOL_SOCKET, c->cmsg_type = SCM_RIGHTS, c->cmsg_len = CMSG_LEN(sizeof(int));
    memcpy(CMSG_DATA(c), &fd, sizeof(int));
    if (sendmsg(CTL, &m, MSG_NOSIGNAL) < 0) {
        perror("phone-webview: handing over a surface");
        exit(1);
    }
}

/* A JSON string literal for s, escaped by JavaScriptCore. */
char *json_quote(const char *s) {
    JSCValue *v = jsc_value_new_string(json, s ? s : "");
    char *q = jsc_value_to_json(v, 0);
    g_object_unref(v);
    return q;
}

JSCContext *json_context(void) { return json; }

gboolean debug_word(const char *word) {
    static char **words;
    if (!words)
        words = g_strsplit_set(g_getenv("PHONE_WEBVIEW_DEBUG") ? g_getenv("PHONE_WEBVIEW_DEBUG") : "", ", ", -1);
    return g_strv_contains((const char *const *)words, word);
}

static JSCValue *prop(JSCValue *o, const char *name) { return jsc_value_object_get_property(o, name); }

static char *str(JSCValue *o, const char *name) {
    JSCValue *v = prop(o, name);
    char *s = jsc_value_is_undefined(v) || jsc_value_is_null(v) ? NULL : jsc_value_to_string(v);
    g_object_unref(v);
    return s;
}

static int num(JSCValue *o, const char *name) {
    JSCValue *v = prop(o, name);
    int n = jsc_value_is_number(v) ? jsc_value_to_int32(v) : 0;
    g_object_unref(v);
    return n;
}

static double real(JSCValue *o, const char *name) {
    JSCValue *v = prop(o, name);
    double n = jsc_value_is_number(v) ? jsc_value_to_double(v) : 0;
    g_object_unref(v);
    return n;
}

static gboolean flag(JSCValue *o, const char *name) {
    JSCValue *v = prop(o, name);
    gboolean b = jsc_value_to_boolean(v);
    g_object_unref(v);
    return b;
}

static void open_view(JSCValue *o, int id) {
    struct view *v = g_hash_table_lookup(views, GINT_TO_POINTER(id));
    if (!v) {
        int w = num(o, "w"), h = num(o, "h");
        double scale = real(o, "scale");
        if (id <= 0 || !view_size_ok(w, h, scale)) {
            fprintf(stderr, "phone-webview: bad view %d (%dx%d at %.2f)\n", id, w, h, scale);
            char msg[64];
            snprintf(msg, sizeof msg, "{\"t\":\"refused\",\"view\":%d}", id);
            send_json(msg);
            return;
        }
        v = view_new(id, w, h, scale, context, settings, filter, NULL);
        g_hash_table_insert(views, GINT_TO_POINTER(id), v);
        view_panel(v, num(o, "hz"), flag(o, "presented"), flag(o, "handover"));
        fprintf(stderr, "phone-webview: view %d: %dx%d at %.2f, the page %ux%u CSS px, frames %s at %d Hz%s\n", id, w,
                h, scale, v->css_w, v->css_h, v->presented ? "presented" : "paced", v->hz,
                v->presented ? ", drawn one ahead" : "");
    }
    char *url = str(o, "url");
    view_open(v, url, num(o, "scroll"));
    g_free(url);
}

WebKitWebView *view_window(struct view *v, const char *uri) {
    static int opened;
    int id = --opened;
    char *q = json_quote(uri);
    char *msg = g_strdup_printf("{\"t\":\"window\",\"view\":%d,\"uri\":%s,\"opened\":%d}", v->id, q, id);
    send_json(msg);
    g_free(msg), g_free(q);
    struct view *w = view_new(id, v->w, v->h, v->scale, context, settings, filter, v->web);
    g_hash_table_insert(views, GINT_TO_POINTER(id), w);
    view_panel(w, v->hz, v->presented, v->handover);
    view_show(w, FALSE);
    fprintf(stderr, "phone-webview: view %d: a new window with its opener, view %d, for the host app: %.80s\n", v->id, id,
            uri && *uri ? uri : "(none: the page writes into it)");
    return w->web;
}

/* dispatch takes the message o and the descriptor it carried (-1: none),
 * which only a ring keeps. */
static void dispatch(JSCValue *o, int fd) {
    char *t = str(o, "t");
    int id = num(o, "view");
    struct view *v = g_hash_table_lookup(views, GINT_TO_POINTER(id));
    if (!t) {
    } else if (!strcmp(t, "open")) {
        open_view(o, id);
    } else if (!strcmp(t, "ring")) {
        char *err = str(o, "error");
        sound_answer(id, num(o, "id"), err ? -1 : fd, err);
        if (!err)
            fd = -1;
        g_free(err);
    } else if (!v) {
    } else if (!strcmp(t, "close")) {
        g_hash_table_remove(views, GINT_TO_POINTER(id));
        view_free(v);
    } else if (!strcmp(t, "show")) {
        view_show(v, flag(o, "visible"));
    } else if (!strcmp(t, "panel")) {
        view_panel(v, num(o, "hz"), flag(o, "presented"), flag(o, "handover"));
    } else if (!strcmp(t, "size")) {
        int w = num(o, "w"), h = num(o, "h");
        double scale = real(o, "scale");
        if (view_size_ok(w, h, scale))
            view_resize(v, w, h, scale);
        else
            fprintf(stderr, "phone-webview: view %d: not made %dx%d at %.2f\n", id, w, h, scale);
    } else if (!strcmp(t, "presented")) {
        view_presented(v, (uint32_t)real(o, "seq"));
    } else if (!strcmp(t, "windows")) {
        v->windows = flag(o, "on");
        v->opener = flag(o, "opener");
    } else if (!strcmp(t, "key")) {
        char *k = str(o, "key"), *text = str(o, "text");
        if (k && !strcmp(k, "hints"))
            view_hints(v, flag(o, "focus"), real(o, "zoom"));
        else if (k)
            view_key(v, k, text);
        g_free(k), g_free(text);
    } else if (!strcmp(t, "back")) {
        view_back(v);
    } else if (!strcmp(t, "tap")) {
        view_tap(v, num(o, "x"), num(o, "y"));
    } else if (!strcmp(t, "point")) {
        view_point(v, num(o, "x"), num(o, "y"), num(o, "n"));
    } else if (!strcmp(t, "scroll")) {
        view_scroll(v, num(o, "x"), num(o, "y"), num(o, "dx"), num(o, "dy"), flag(o, "end"));
    } else if (!strcmp(t, "probe")) {
        view_probe(v, num(o, "n"), num(o, "x"), num(o, "y"));
    } else if (!strcmp(t, "touch")) {
        char *phase = str(o, "phase");
        if (phase)
            view_touch(v, phase, num(o, "x"), num(o, "y"));
        g_free(phase);
    } else if (!strcmp(t, "value")) {
        char *s = str(o, "value");
        view_set_value(v, s, (uint32_t)real(o, "seq"));
        g_free(s);
    } else if (!strcmp(t, "submit")) {
        view_submit(v);
    } else if (!strcmp(t, "reply")) {
        gboolean ok = flag(o, "ok");
        JSCValue *res = prop(o, ok ? "result" : "error");
        char *rj = jsc_value_is_undefined(res) ? NULL : jsc_value_to_json(res, 0);
        view_reply(v, num(o, "id"), ok, rj);
        g_free(rj);
        g_object_unref(res);
    } else if (!strcmp(t, "answer")) {
        char *text = str(o, "text");
        view_answer(v, num(o, "id"), flag(o, "ok"), text);
        g_free(text);
    } else if (!strcmp(t, "choose")) {
        view_choose(v, num(o, "id"), num(o, "index"));
    } else if (!strcmp(t, "control")) {
        char *op = str(o, "op"), *text = str(o, "text");
        if (op)
            view_control(v, op, text, real(o, "value"));
        g_free(op), g_free(text);
    } else if (!strcmp(t, "files")) {
        JSCValue *names = prop(o, "names");
        GPtrArray *list = g_ptr_array_new_with_free_func(g_free);
        int n = jsc_value_is_array(names) ? num(names, "length") : 0;
        for (int i = 0; i < n && i < 16; i++) {
            JSCValue *e = jsc_value_object_get_property_at_index(names, (guint)i);
            if (jsc_value_is_string(e))
                g_ptr_array_add(list, jsc_value_to_string(e));
            g_object_unref(e);
        }
        g_ptr_array_add(list, NULL);
        view_files(v, num(o, "id"), (char **)list->pdata);
        g_ptr_array_free(list, TRUE);
        g_object_unref(names);
    }
    g_free(t);
    if (fd >= 0)
        close(fd);
}

static void on_download(WebKitNetworkSession *s, WebKitDownload *d, gpointer data) {
    (void)s, (void)data;
    WebKitWebView *web = webkit_download_get_web_view(d);
    GHashTableIter it;
    gpointer v;
    g_hash_table_iter_init(&it, views);
    while (g_hash_table_iter_next(&it, NULL, &v))
        if (((struct view *)v)->web == web) {
            view_download(d, v);
            return;
        }
    webkit_download_cancel(d);
}

static void on_filter(GObject *o, GAsyncResult *res, gpointer loop) {
    GError *err = NULL;
    filter = webkit_user_content_filter_store_save_finish(WEBKIT_USER_CONTENT_FILTER_STORE(o), res, &err);
    if (!filter)
        fprintf(stderr, "phone-webview: content blocker rules: %s\n", err ? err->message : "not compiled");
    g_clear_error(&err);
    g_main_loop_quit(loop);
}

/* The blocker rules, compiled into the process's cache before any view. */
static void load_filter(const char *path) {
    gchar *rules = NULL;
    gsize len = 0;
    if (!g_file_get_contents(path, &rules, &len, NULL)) {
        fprintf(stderr, "phone-webview: cannot read %s\n", path);
        return;
    }
    char *dir = g_build_filename(g_get_user_cache_dir(), "content-filters", NULL);
    WebKitUserContentFilterStore *st = webkit_user_content_filter_store_new(dir);
    GBytes *b = g_bytes_new_take(rules, len);
    GMainLoop *loop = g_main_loop_new(NULL, FALSE);
    webkit_user_content_filter_store_save(st, "phone", b, NULL, on_filter, loop);
    g_main_loop_run(loop);
    g_main_loop_unref(loop);
    g_bytes_unref(b);
    g_object_unref(st);
    g_free(dir);
}

static gboolean on_control(gint fd, GIOCondition cond, gpointer d) {
    (void)d;
    static char buf[1 << 16];
    char ctl[CMSG_SPACE(4 * sizeof(int))];
    struct iovec iov = {buf, sizeof buf - 1};
    struct msghdr m = {.msg_iov = &iov, .msg_iovlen = 1, .msg_control = ctl, .msg_controllen = sizeof ctl};
    ssize_t n = (cond & G_IO_IN) ? recvmsg(fd, &m, MSG_CMSG_CLOEXEC) : 0;
    if (n < 0 && errno == EINTR)
        return G_SOURCE_CONTINUE;
    if (n <= 0)
        exit(0);
    buf[n] = 0;
    int got = -1;
    for (struct cmsghdr *c = CMSG_FIRSTHDR(&m); c; c = CMSG_NXTHDR(&m, c)) {
        if (c->cmsg_level != SOL_SOCKET || c->cmsg_type != SCM_RIGHTS)
            continue;
        int fds[4];
        size_t k = MIN((c->cmsg_len - CMSG_LEN(0)) / sizeof(int), G_N_ELEMENTS(fds));
        memcpy(fds, CMSG_DATA(c), k * sizeof(int));
        for (size_t i = 0; i < k; i++) {
            if (got < 0)
                got = fds[i];
            else
                close(fds[i]);
        }
    }
    JSCValue *o = jsc_value_new_from_json(json, buf);
    if (o && jsc_value_is_object(o)) {
        dispatch(o, got);
        got = -1;
    }
    if (got >= 0)
        close(got);
    if (o)
        g_object_unref(o);
    return G_SOURCE_CONTINUE;
}

static void reaped(GPid pid, gint status, gpointer data) {
    (void)status, (void)data;
    g_spawn_close_pid(pid);
}

/* Says once in the log, in one write, what Mesa's software rasterizer is:
 * llvmpipe, or softpipe from a Mesa without LLVM. A child forked before
 * any thread starts asks EGL on Mesa's surfaceless platform, which takes
 * the same driver as the web processes' Wayland platform, and exits:
 * phone-webview itself draws nothing with Mesa (only gpu_start's test
 * does, and it has ended its display before this). */
static void say_rasterizer(void) {
    pid_t pid = fork();
    if (pid > 0)
        g_child_watch_add(pid, reaped, NULL);
    if (pid != 0)
        return;
    close(CTL);
    const char *why = "no libEGL.so.1";
    void *egl = dlopen("libEGL.so.1", RTLD_NOW | RTLD_LOCAL);
    PFNEGLGETPROCADDRESSPROC get = egl ? (PFNEGLGETPROCADDRESSPROC)dlsym(egl, "eglGetProcAddress") : NULL;
    if (get) {
        PFNEGLGETPLATFORMDISPLAYPROC display = (PFNEGLGETPLATFORMDISPLAYPROC)get("eglGetPlatformDisplay");
        PFNEGLINITIALIZEPROC init = (PFNEGLINITIALIZEPROC)get("eglInitialize");
        PFNEGLBINDAPIPROC bind = (PFNEGLBINDAPIPROC)get("eglBindAPI");
        PFNEGLCREATECONTEXTPROC create = (PFNEGLCREATECONTEXTPROC)get("eglCreateContext");
        PFNEGLMAKECURRENTPROC current = (PFNEGLMAKECURRENTPROC)get("eglMakeCurrent");
        const unsigned char *(*gl_string)(unsigned) = (const unsigned char *(*)(unsigned))get("glGetString");
        const EGLint gles2[] = {EGL_CONTEXT_CLIENT_VERSION, 2, EGL_NONE};
        EGLDisplay d = display && init && bind && create && current && gl_string
                           ? display(EGL_PLATFORM_SURFACELESS_MESA, NULL, NULL)
                           : EGL_NO_DISPLAY;
        EGLContext c;
        why = "no EGL display on Mesa's surfaceless platform";
        if (d != EGL_NO_DISPLAY && init(d, NULL, NULL)) {
            why = "no GLES 2 context on Mesa's surfaceless platform";
            if (bind(EGL_OPENGL_ES_API) && (c = create(d, EGL_NO_CONFIG_KHR, EGL_NO_CONTEXT, gles2)) != EGL_NO_CONTEXT &&
                current(d, EGL_NO_SURFACE, EGL_NO_SURFACE, c)) {
                const char *renderer = (const char *)gl_string(GL_RENDERER), *version = (const char *)gl_string(GL_VERSION);
                const char *threads = getenv("LP_NUM_THREADS");
                char line[512];
                int n = snprintf(line, sizeof line, "phone-webview: Mesa's software rasterizer: %s, %s",
                                 renderer ? renderer : "?", version ? version : "?");
                if (renderer && !strncmp(renderer, "llvmpipe", 8) && n > 0 && n < (int)sizeof line)
                    snprintf(line + n, sizeof line - n, ", %s threads (LP_NUM_THREADS)",
                             threads ? threads : "Mesa's own number of");
                fprintf(stderr, "%s\n", line);
                _exit(0);
            }
        }
    }
    fprintf(stderr, "phone-webview: Mesa's software rasterizer: not known (%s)\n", why);
    _exit(0);
}

int main(int argc, char **argv) {
    gboolean gpu = FALSE, soft_gl = FALSE;
    int memory_limit = 0, big_cores = 0;
    double memory_poll = 0;
    const char *block = NULL;
    const char *cache = "web";
    for (int i = 1; i < argc; i++) {
        if (!strcmp(argv[i], "--gpu"))
            gpu = TRUE;
        else if (!strcmp(argv[i], "--soft-gl"))
            soft_gl = TRUE;
        else if (!strcmp(argv[i], "--memory-limit") && i + 1 < argc)
            memory_limit = atoi(argv[++i]);
        else if (!strcmp(argv[i], "--memory-poll") && i + 1 < argc)
            memory_poll = g_ascii_strtod(argv[++i], NULL);
        else if (!strcmp(argv[i], "--block") && i + 1 < argc)
            block = argv[++i];
        else if (!strcmp(argv[i], "--cache-model") && i + 1 < argc)
            cache = argv[++i];
        else if (!strcmp(argv[i], "--big-cores") && i + 1 < argc)
            big_cores = atoi(argv[++i]);
    }
    if (fcntl(CTL, F_GETFD) < 0) {
        fprintf(stderr, "usage: phone-webview [--gpu [--soft-gl]] [--memory-limit MB [--memory-poll SECONDS]] [--cache-model viewer|browser|web] [--big-cores N] [--block RULES.json], with the shell's socket as fd 3\n");
        return 2;
    }
    /* The GPU path (gpu.h) is decided before WPEBackend-fdo starts, which
     * it does once, in one mode. Where it does not work the GPU is left
     * out altogether, as without --gpu: GL on the shared-memory path finds
     * no device and falls to Mesa's software rasterizer anyway. */
    char why[512] = "";
    gboolean dmabuf = gpu && !soft_gl && gpu_start(why, sizeof why);
    if (gpu && !soft_gl && !dmabuf) {
        fprintf(stderr, "phone-webview: no GPU path, frames through shared memory as without the GPU: %s\n", why);
        gpu = FALSE;
    }
    const char *unmapped;
    if (dmabuf && gpu_mapped(&unmapped))
        fprintf(stderr, "phone-webview: frames handed over in their buffers where the shell takes them so\n");
    else if (dmabuf)
        fprintf(stderr, "phone-webview: frames copied, never handed over: %s%s\n", unmapped,
                debug_word("handover-copy") ? " (handed over and copied all the same: PHONE_WEBVIEW_DEBUG)" : "");
    /* Without a GPU device in its sandbox WebKit paints on the CPU and
     * composes with Mesa's software rasterizer (its web processes inherit
     * the settings); frames leave through shared memory either way. Asked
     * for, Mesa goes straight to it: the shared-memory compositor names no
     * device, and Mesa 26 then tries Zink, whose Vulkan loader the phone
     * has not (47 §14.29). A debug run's own value of either stays. */
    gboolean cpu_paint = !gpu && !debug_word("gpu-paint"), soft = soft_gl || (!gpu && !debug_word("gl-hw"));
    if (cpu_paint)
        g_setenv("WEBKIT_SKIA_ENABLE_CPU_RENDERING", "1", FALSE);
    if (soft)
        g_setenv("LIBGL_ALWAYS_SOFTWARE", "1", FALSE);
    /* On the software rasterizer WebKit's GL video sink brings nothing (the
     * frames are in memory either way), and GStreamer's GL upload aborts
     * on softpipe (it cannot map its pixel buffer; GStreamer 1.26, Mesa 26):
     * every video page crashed its web process. WebKit's own sink instead. */
    if (soft)
        g_setenv("WEBKIT_GST_DISABLE_GL_SINK", "1", FALSE);
    /* llvmpipe rasterizes a frame's tiles on a thread a core, the little
     * cores too, where a tile takes two to three times as long and the
     * frame waits for its last one: a thread a big core instead, else one a
     * core this process may run on. At most 4: llvmpipe starts as many for
     * each GL context and for its compute pool, in every web process, and
     * all count against the web uid's tasks (sandbox.Apply's RLIMIT_NPROC,
     * the Shell's webTasks, 256 for the smallest trees); with 8 a second web
     * process found none left for its own threads. A debug run's own value
     * stays. */
    const int most_threads = 4;
    cpu_set_t cpus;
    int threads = big_cores > 0 ? big_cores : sched_getaffinity(0, sizeof cpus, &cpus) == 0 ? CPU_COUNT(&cpus) : 0;
    if (threads > most_threads)
        threads = most_threads;
    if (threads > 0) {
        char n[16];
        snprintf(n, sizeof n, "%d", threads);
        g_setenv("LP_NUM_THREADS", n, FALSE);
    }
    if (soft)
        say_rasterizer();
    /* WebKit buffers a video it downloads whole in a file under /var/tmp,
     * which the sandbox does not let the web process write. */
    g_setenv("WPE_SHELL_MEDIA_DISK_CACHE_PATH", g_get_tmp_dir(), FALSE);
    /* WebKit plays an HLS stream in the element itself (a video site's
     * mobile page, AcFun's) only when told to: it otherwise leaves
     * GStreamer's hlsdemux unranked. An image without it (no MP4 pages,
     * yocto/kas/webview.yml) plays no HLS either way. */
    g_setenv("WEBKIT_GST_ENABLE_HLS_SUPPORT", "1", FALSE);
    sound_plugins();
    if (!wpe_loader_init("libWPEBackend-fdo-1.0.so.1") || !(dmabuf ? wpe_fdo_initialize_dmabuf() : wpe_fdo_initialize_shm())) {
        fprintf(stderr, "phone-webview: WPEBackend-fdo (%s) unavailable\n", dmabuf ? "DMA-BUF pool" : "shared memory");
        return 1;
    }
    char *pressure = g_strdup("no memory limit");
    if (memory_limit > 0) {
        /* Each process measures itself every poll; above 70% of the limit
         * it frees caches, above 85% more of them, at the limit WebKit
         * ends the web process, which the view reloads (view.c). WebKit's
         * own defaults measure every 30 s and end nothing below 7 GB: a
         * page grows past the cgroup limit before they act. The setters
         * refuse a strict threshold not below the kill one and a
         * conservative one not below the strict one, hence the order. */
        WebKitMemoryPressureSettings *mp = webkit_memory_pressure_settings_new();
        webkit_memory_pressure_settings_set_memory_limit(mp, (guint)memory_limit);
        if (memory_poll > 0) {
            webkit_memory_pressure_settings_set_kill_threshold(mp, 1);
            webkit_memory_pressure_settings_set_strict_threshold(mp, 0.85);
            webkit_memory_pressure_settings_set_conservative_threshold(mp, 0.7);
            webkit_memory_pressure_settings_set_poll_interval(mp, memory_poll);
        }
        double kill = webkit_memory_pressure_settings_get_kill_threshold(mp);
        char *ended = kill > 0 ? g_strdup_printf("ends the web process at %.0f%%", 100 * kill) : g_strdup("never ends the web process");
        g_free(pressure);
        pressure = g_strdup_printf("memory limit %u MB (frees caches from %.0f%%, more from %.0f%%, %s, measures every %g s)",
                                   webkit_memory_pressure_settings_get_memory_limit(mp),
                                   100 * webkit_memory_pressure_settings_get_conservative_threshold(mp),
                                   100 * webkit_memory_pressure_settings_get_strict_threshold(mp), ended,
                                   webkit_memory_pressure_settings_get_poll_interval(mp));
        g_free(ended);
        webkit_network_session_set_memory_pressure_settings(mp);
        context = WEBKIT_WEB_CONTEXT(g_object_new(WEBKIT_TYPE_WEB_CONTEXT, "memory-pressure-settings", mp, NULL));
        webkit_memory_pressure_settings_free(mp);
    } else {
        context = g_object_ref(webkit_web_context_get_default());
    }
    /* The memory tier's cache (the shell picks it): on the smallest phones
     * no page cache and no memory cache ("viewer"), so going back reloads
     * a page instead of keeping the last ones in memory, and pages stay
     * within the web process tree's cgroup instead of thrashing in it. */
    if (!strcmp(cache, "viewer"))
        webkit_web_context_set_cache_model(context, WEBKIT_CACHE_MODEL_DOCUMENT_VIEWER);
    else if (!strcmp(cache, "browser"))
        webkit_web_context_set_cache_model(context, WEBKIT_CACHE_MODEL_DOCUMENT_BROWSER);
    else
        webkit_web_context_set_cache_model(context, WEBKIT_CACHE_MODEL_WEB_BROWSER);
    settings = webkit_settings_new();
    webkit_settings_set_enable_developer_extras(settings, FALSE);
    webkit_settings_set_javascript_can_open_windows_automatically(settings, FALSE);
    webkit_settings_set_default_font_size(settings, 16);
    /* WebKit's own on a handset, which it names only where /etc/machine-info
     * says CHASSIS=handset (the image's does); its user agents for sites it
     * knows break on WebKit's follow that. */
    webkit_settings_set_user_agent(settings, "Mozilla/5.0 (Linux; like Android 4.4) AppleWebKit/605.1.15 (KHTML, like Gecko) "
                                             "Version/60.5 Mobile Safari/605.1.15 Kario/0.6");

    /* JSON goes through JavaScriptCore, already linked in. Its context must
     * come after WebKit's own setup: one made first stops page loads. */
    json = jsc_context_new();
    views = g_hash_table_new(NULL, NULL);
    if (block)
        load_filter(block);
    g_signal_connect(webkit_network_session_get_default(), "download-started", G_CALLBACK(on_download), NULL);
    g_unix_fd_add(CTL, G_IO_IN | G_IO_HUP | G_IO_ERR, on_control, NULL);
    sound_start();
    const char *debug = g_getenv("PHONE_WEBVIEW_DEBUG");
    char *composed = dmabuf ? g_strdup_printf("the GPU: %s", gpu_text()) : g_strdup(soft ? "Mesa's software rasterizer" : "the GPU");
    fprintf(stderr, "phone-webview: WPE WebKit %u.%u.%u, pages drawn on the %s (composed by %s), %s, cache %s%s%s\n",
            webkit_get_major_version(), webkit_get_minor_version(), webkit_get_micro_version(), cpu_paint ? "CPU" : "GPU",
            composed, pressure, cache, debug ? "; debug: " : "", debug ? debug : "");
    g_free(composed);
    g_free(pressure);
    send_json("{\"t\":\"ready\",\"touch\":true,\"point\":true,\"resize\":true,\"picks\":true}");
    GMainLoop *loop = g_main_loop_new(NULL, FALSE);
    g_main_loop_run(loop);
    return 0;
}
