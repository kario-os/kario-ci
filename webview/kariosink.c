/*
 * kariosink: where a web page's sound goes (14-tui-route-and-app-framework.md
 * §5, 20-audio.md §3.1). WebKit's media player and Web Audio play into
 * GStreamer's autoaudiosink, which takes the audio sink of the highest
 * rank that opens: this one, above alsasink. It opens by connecting to
 * phone-webview's sound socket in $XDG_RUNTIME_DIR (the app's web run
 * directory) and writes the page's sound into a ring of phone-audiod's
 * (soundring.h) that phone-webview hands over. Without the socket it does
 * not open, and autoaudiosink takes the next sink, as before it.
 *
 * The ring is asked for at the stream's first audible sound, not as the
 * stream is prepared: a muted or silent element (a muted video playing by
 * itself) would otherwise take the media focus from what plays. Until
 * then, and when phone-webview has no ring for it, the sound is discarded
 * at its pace. It goes back at the stream's end and as the stream pauses
 * (a paused page holds no stream of phone-audiod's), and a sound played
 * again asks for another.
 *
 * phone-audiod stops reading a stream it pauses: another took the media
 * focus (a call), the user paused it in the media controls. The sink then
 * finds no room for STALL_MS and gives the ring back as stalled, for
 * phone-webview to pause the page's media elements; until the stream
 * starts again (a seek, a pause and a play) its sound is discarded at its
 * pace without a ring, which is all there is for a sound no element of
 * the page plays. Not a request for the pipeline to pause: WebKit 2.48's
 * media players set a pipeline that their element still plays playing
 * again at once, and the pause the sink then sees would ask for another
 * ring.
 */
#define _GNU_SOURCE
#define PACKAGE "phone-webview"
#include <gst/audio/audio.h>
#include <gst/audio/gstaudiosink.h>
#include <gst/gst.h>

#include "soundring.h"

/* What the sink lets wait in the ring (which holds 2 s, phone-audiod's):
 * a pause or a seek takes back no more, and the page's clock (the delay)
 * keeps close to what is heard. */
#define AHEAD (SOUND_RING_RATE / 10)
#define ASK_MS 2000
#define STALL_MS 2000
/* Samples this close to zero (-72 dBFS) are silence: GStreamer's
 * conversion to 16 bits dithers a silent stream into them. */
#define AUDIBLE 8

GST_DEBUG_CATEGORY_STATIC(kario_sink_debug);
#define GST_CAT_DEFAULT kario_sink_debug

typedef struct {
    GstAudioSink parent;
    int sock;
    GMutex lock; /* what follows */
    GCond wake;
    struct sound_ring ring;
    gboolean asked; /* the stream has asked for its ring */
    gboolean lost;  /* phone-audiod stopped reading: no ring until the stream starts again */
    guint resets;
    gint64 pace_from; /* 0, or since when paced frames were discarded */
    guint64 paced;
    /* Since when a write waits for room with the read position at
     * stall_rpos (0: none waits). */
    gint64 stall_from;
    guint64 stall_rpos;
} KarioSink;

typedef struct {
    GstAudioSinkClass parent;
} KarioSinkClass;

G_DEFINE_TYPE(KarioSink, kario_sink, GST_TYPE_AUDIO_SINK)
#define KARIO_TYPE_SINK (kario_sink_get_type())
#define KARIO_SINK(o) ((KarioSink *)(o))

static GstStaticPadTemplate sink_template =
    GST_STATIC_PAD_TEMPLATE("sink", GST_PAD_SINK, GST_PAD_ALWAYS,
                            GST_STATIC_CAPS("audio/x-raw, format=(string)S16LE, rate=(int)" G_STRINGIFY(SOUND_RING_RATE)
                                            ", channels=(int)1, layout=(string)interleaved"));

static gboolean kario_sink_open(GstAudioSink *as) {
    KarioSink *s = KARIO_SINK(as);
    const char *dir = g_getenv("XDG_RUNTIME_DIR");
    s->sock = sound_connect(dir);
    if (s->sock < 0) {
        int e = errno;
        GST_ELEMENT_ERROR(s, RESOURCE, OPEN_WRITE, (NULL),
                          ("no sound socket %s/" SOUND_SOCKET ": %s", dir ? dir : "($XDG_RUNTIME_DIR unset)", g_strerror(e)));
        return FALSE;
    }
    return TRUE;
}

static gboolean kario_sink_prepare(GstAudioSink *as, GstAudioRingBufferSpec *spec) {
    KarioSink *s = KARIO_SINK(as);
    guint64 latency = spec->latency_time ? spec->latency_time : 10000;
    spec->segsize = (gint)MAX(1, latency * SOUND_RING_RATE / G_USEC_PER_SEC) * GST_AUDIO_INFO_BPF(&spec->info);
    spec->segtotal = (gint)MAX(2, spec->buffer_time / latency);
    g_mutex_lock(&s->lock);
    s->asked = s->lost = FALSE;
    s->pace_from = s->stall_from = 0;
    g_mutex_unlock(&s->lock);
    return TRUE;
}

static gboolean audible(const int16_t *p, guint64 n) {
    for (guint64 i = 0; i < n; i++)
        if (p[i] > AUDIBLE || p[i] < -AUDIBLE)
            return TRUE;
    return FALSE;
}

/* ask asks phone-webview for the stream's ring, with the lock held but
 * released while it waits; nothing else uses the socket meanwhile, as
 * the stream has no ring. An answer that did not come in time would be
 * taken for the next ask's: the sink connects again. */
static void ask(KarioSink *s) {
    struct sound_ring r = {0};
    const char *why = "";
    s->asked = TRUE;
    g_mutex_unlock(&s->lock);
    int ok = sound_ring_ask(s->sock, &r, ASK_MS, &why);
    g_mutex_lock(&s->lock);
    if (ok < 0) {
        GST_WARNING_OBJECT(s, "no ring for the page's sound (%s): it is discarded", why);
        if (!strcmp(why, "phone-webview did not answer")) {
            int was = s->sock;
            s->sock = sound_connect(g_getenv("XDG_RUNTIME_DIR"));
            close(was);
        }
    } else if (s->asked) {
        s->ring = r;
        s->stall_from = 0;
    } else {
        /* The stream ended or paused meanwhile. */
        sound_ring_finish(&r);
        sound_ring_unmap(&r);
        sound_send(s->sock, "close", -1);
    }
}

/* finish finishes the ring and gives it back with msg (soundring.h), with
 * the lock held: phone-audiod plays what is left of it and ends the
 * stream. */
static void finish(KarioSink *s, const char *msg) {
    if (!s->ring.mem)
        return;
    sound_ring_finish(&s->ring);
    sound_ring_unmap(&s->ring);
    s->stall_from = 0;
    if (sound_send(s->sock, msg, -1) < 0)
        GST_WARNING_OBJECT(s, "the ring given back unsaid: %s", g_strerror(errno));
}

/* give_back gives the ring back; a sound after it asks for another. */
static void give_back(KarioSink *s) {
    g_mutex_lock(&s->lock);
    finish(s, "close");
    s->asked = FALSE;
    g_cond_broadcast(&s->wake);
    g_mutex_unlock(&s->lock);
}

/* stalled: phone-audiod has read nothing for STALL_MS while a write waits
 * for room. */
static gboolean stalled(KarioSink *s) {
    guint64 rd = __atomic_load_n(sound_ring_rpos(&s->ring), __ATOMIC_ACQUIRE);
    gint64 now = g_get_monotonic_time();
    if (!s->stall_from || rd != s->stall_rpos) {
        s->stall_from = now, s->stall_rpos = rd;
        return FALSE;
    }
    return now - s->stall_from >= STALL_MS * G_TIME_SPAN_MILLISECOND;
}

/* lose gives the ring of a stream phone-audiod stopped reading back, with
 * the lock held. */
static void lose(KarioSink *s) {
    finish(s, "stalled");
    s->asked = FALSE, s->lost = TRUE;
    s->pace_from = 0;
    g_printerr("kariosink: phone-audiod read none of the page's sound for %d ms: the ring is given back, the page's media "
               "to pause\n",
               STALL_MS);
}

/* The ringbuffer's thread, while playing. */
static gint kario_sink_write(GstAudioSink *as, gpointer data, guint length) {
    KarioSink *s = KARIO_SINK(as);
    const int16_t *p = data;
    guint64 n = length / sizeof *p, done = 0;
    g_mutex_lock(&s->lock);
    guint resets = s->resets;
    if (!s->asked && !s->lost && audible(p, n))
        ask(s);
    if (!s->ring.mem && s->resets == resets) {
        /* A sink taking sound faster than it plays runs the page's clock
         * ahead of the time. */
        if (!s->pace_from)
            s->pace_from = g_get_monotonic_time(), s->paced = 0;
        s->paced += n;
        gint64 due = s->pace_from + (gint64)(s->paced * G_USEC_PER_SEC / SOUND_RING_RATE);
        while (s->resets == resets && g_get_monotonic_time() < due)
            g_cond_wait_until(&s->wake, &s->lock, due);
    }
    while (s->ring.mem && done < n && s->resets == resets) {
        done += sound_ring_write(&s->ring, p + done, n - done, AHEAD);
        if (done < n && stalled(s)) {
            lose(s);
        } else if (done < n) {
            gint64 over = (gint64)(sound_ring_delay(&s->ring) + (n - done)) - AHEAD;
            gint64 ms = CLAMP(over * 1000 / SOUND_RING_RATE, 1, 20);
            g_cond_wait_until(&s->wake, &s->lock, g_get_monotonic_time() + ms * G_TIME_SPAN_MILLISECOND);
        }
    }
    g_mutex_unlock(&s->lock);
    return (gint)length;
}

static guint kario_sink_delay(GstAudioSink *as) {
    KarioSink *s = KARIO_SINK(as);
    g_mutex_lock(&s->lock);
    guint d = s->ring.mem ? (guint)sound_ring_delay(&s->ring) : 0;
    g_mutex_unlock(&s->lock);
    return d;
}

/* A seek's flush or a stop: what waits unread is taken back, and a write
 * waiting for room or its pace returns. */
static void kario_sink_reset(GstAudioSink *as) {
    KarioSink *s = KARIO_SINK(as);
    g_mutex_lock(&s->lock);
    s->resets++;
    s->lost = FALSE;
    s->pace_from = s->stall_from = 0;
    if (s->ring.mem)
        sound_ring_drop(&s->ring);
    g_cond_broadcast(&s->wake);
    g_mutex_unlock(&s->lock);
}

/* A pause (a seek's flush starts with one): as a reset, and the ring goes
 * back. */
static void kario_sink_pause(GstAudioSink *as) {
    kario_sink_reset(as);
    give_back(KARIO_SINK(as));
}

static gboolean kario_sink_unprepare(GstAudioSink *as) {
    give_back(KARIO_SINK(as));
    return TRUE;
}

/* The stream's end, once all of it has played (the parent drains): WebKit
 * keeps an ended element's pipeline paused, which would hold the ring
 * until the element goes. */
static gboolean kario_sink_event(GstBaseSink *bs, GstEvent *e) {
    gboolean eos = GST_EVENT_TYPE(e) == GST_EVENT_EOS;
    gboolean ok = GST_BASE_SINK_CLASS(kario_sink_parent_class)->event(bs, e);
    if (eos)
        give_back(KARIO_SINK(bs));
    return ok;
}

static gboolean kario_sink_close(GstAudioSink *as) {
    KarioSink *s = KARIO_SINK(as);
    if (s->sock >= 0)
        close(s->sock);
    s->sock = -1;
    return TRUE;
}

static void kario_sink_finalize(GObject *o) {
    KarioSink *s = KARIO_SINK(o);
    g_mutex_clear(&s->lock);
    g_cond_clear(&s->wake);
    G_OBJECT_CLASS(kario_sink_parent_class)->finalize(o);
}

static void kario_sink_init(KarioSink *s) {
    s->sock = -1;
    g_mutex_init(&s->lock);
    g_cond_init(&s->wake);
}

static void kario_sink_class_init(KarioSinkClass *klass) {
    GObjectClass *oc = G_OBJECT_CLASS(klass);
    GstElementClass *ec = GST_ELEMENT_CLASS(klass);
    GstAudioSinkClass *ac = GST_AUDIO_SINK_CLASS(klass);
    oc->finalize = kario_sink_finalize;
    GST_BASE_SINK_CLASS(klass)->event = kario_sink_event;
    gst_element_class_set_static_metadata(ec, "Kario sound", "Sink/Audio", "Plays a web page's sound through phone-audiod",
                                          "Kario");
    gst_element_class_add_static_pad_template(ec, &sink_template);
    ac->open = kario_sink_open;
    ac->prepare = kario_sink_prepare;
    ac->write = kario_sink_write;
    ac->delay = kario_sink_delay;
    ac->reset = kario_sink_reset;
    ac->pause = kario_sink_pause;
    ac->unprepare = kario_sink_unprepare;
    ac->close = kario_sink_close;
}

static gboolean plugin_init(GstPlugin *plugin) {
    GST_DEBUG_CATEGORY_INIT(kario_sink_debug, "kariosink", 0, "web pages' sound to phone-audiod");
    return gst_element_register(plugin, "kariosink", GST_RANK_PRIMARY + 20, KARIO_TYPE_SINK);
}

GST_PLUGIN_DEFINE(GST_VERSION_MAJOR, GST_VERSION_MINOR, kariosink, "Web pages' sound to phone-audiod", plugin_init, "0.1",
                  "Apache 2.0", "kario", "https://github.com/kario-os/kario")
