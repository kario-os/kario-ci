package shell

import (
	"math"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/web/videopages"
)

// The web view's MP4 pages (web/videopages, 14-tui-route-and-app-framework.md
// §5) in the 6T's sandbox, by the GStreamer plugins the web process has:
//
//   - the image's with the patented formats (/usr/lib/kario-gst-phone:
//     yocto/kas/webview.yml's zz-web-video-patented too) and Debian's
//     gst-libav (/usr/lib/kario-gst-standin), whose avdec_h264 and
//     avdec_h265 stand in for the phone's video decoder (Venus:
//     v4l2h264dec, v4l2h265dec; the image's FFmpeg's where it has none,
//     as on QEMU) and avdec_aac for its AAC decoder (FFmpeg's aac, as on
//     the phone): test-only, never in an image. Each page plays half a
//     second at a tap, and its sound, decoded, is its tone in the Shell's
//     ring (read here, played nowhere).
//   - the same with the stand-in's H.264 and HEVC decoders ranked NONE, as
//     with no decoder of them at all: each page says it cannot play, and
//     that AAC, MSE and HLS are there.
//   - about the image's without the patented formats (yocto/kas/
//     no-patented-codecs.yml; /usr/lib/kario-gst-phone-webm, which lacks
//     its MP4 demuxer and HLS too): each page says it cannot play, and
//     nothing more.
//
// No page has a script error, and no web process ends.
func TestWebSandboxMP4Pages(t *testing.T) {
	webSandboxDir(t)
	srv := httptest.NewServer(videopages.Handler())
	t.Cleanup(srv.Close)
	pages := []struct {
		name, kind, played string
		hz                 float64
	}{{"bilibili", "MP4", "MP4 played: H.264+AAC", videopages.BilibiliHz},
		{"dash", "MSE", "MSE played: HEVC+AAC", videopages.DASHHz},
		{"hls", "HLS", "HLS played: H.264+AAC", videopages.HLSHz}}
	open := func(w *sandboxedWeb, name string) {
		w.send(map[string]any{"t": "open", "view": 1, "url": srv.URL + "/" + name + "/", "w": 456, "h": 512, "scale": 2})
	}
	// failed fails the test on a crash or the page of kind saying something
	// went wrong (the page before it may still be the title for a while);
	// ok is what it may say.
	failed := func(t *testing.T, w *sandboxedWeb, m webMsg, kind string, ok ...string) {
		t.Helper()
		if m.T != "state" {
			return
		}
		bad := m.Crashed
		for _, s := range []string{"error", "refused", "cannot play", "played"} {
			if strings.HasPrefix(m.Title, kind+" ") && strings.Contains(m.Title, s) && !slicesHasPrefix(ok, m.Title) {
				bad = true
			}
		}
		if bad {
			t.Fatalf("title %q, error %q; webview.log:\n%s", m.Title, m.Error, gstLines(w))
		}
	}

	t.Run("MP4 and a decoder", func(t *testing.T) {
		s := newShellRings(t, 0)
		w := startSandboxedWeb(t, webMP4Env...)
		w.mu.Lock()
		w.onSound = s.answer
		w.mu.Unlock()
		w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
		for _, p := range pages {
			open(w, p.name)
			w.until(60*time.Second, p.name+": ready", func(m webMsg) bool {
				failed(t, w, m, p.kind)
				return m.T == "state" && m.Title == p.kind+" ready"
			})
			w.painted(1, 60*time.Second)
			sounds := len(s.sounds("sound"))
			w.send(map[string]any{"t": "tap", "view": 1, "x": 228, "y": 100})
			m := w.until(60*time.Second, p.name+": played", func(m webMsg) bool {
				failed(t, w, m, p.kind, p.kind+" played: ")
				return m.T == "state" && strings.HasPrefix(m.Title, p.kind+" played: ")
			})
			if m.Title != p.played {
				t.Errorf("%s: %q, want %q", p.name, m.Title, p.played)
			}
			// kariosink asks for the ring at the sound's first audible
			// part, which need not come before the title.
			opened := s.sounds("sound")
			for end := time.Now().Add(5 * time.Second); len(opened) == sounds && time.Now().Before(end); opened = s.sounds("sound") {
				time.Sleep(50 * time.Millisecond)
			}
			if len(opened) != sounds+1 {
				t.Fatalf("%s: %d sounds opened, want 1; webview.log:\n%s\n%s", p.name, len(opened)-sounds, strings.Join(w.soundLines(), "\n"), gstLines(w))
			}
			r := s.played(t, opened[sounds].ID, w)
			s.mu.Lock()
			h := heardTone(r.read)
			s.mu.Unlock()
			t.Logf("%s: %q; its sound %.3f s, peak %d, %.0f Hz", p.name, m.Title, float64(h.span)/audio.Rate, h.peak, h.hz)
			if h.peak < 1600 || math.Abs(h.hz-p.hz) > p.hz*0.03 || h.span < audio.Rate {
				t.Errorf("%s: its sound is not its tone of %.0f Hz for 2 s: %.3f s, peak %d, %.0f Hz", p.name, p.hz, float64(h.span)/audio.Rate, h.peak, h.hz)
			}
		}
		if n := strings.Count(w.logText(), "the web process ended: "); n != 0 {
			t.Errorf("the web process ended %d times", n)
		}
	})

	for _, k := range []struct {
		name, says string
		env        []string
	}{
		{"MP4 without a decoder", "cannot play; AAC MSE HLS",
			append([]string{"GST_PLUGIN_FEATURE_RANK=avdec_h264:NONE,avdec_h265:NONE"}, webMP4Env...)},
		{"without MP4", "cannot play",
			[]string{"GST_PLUGIN_SYSTEM_PATH_1_0=/usr/lib/kario-gst-phone-webm", "GST_DEBUG=2"}},
	} {
		t.Run(k.name, func(t *testing.T) {
			w := startSandboxedWeb(t, k.env...)
			w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
			for _, p := range pages {
				open(w, p.name)
				want := p.kind + " " + k.says
				w.until(60*time.Second, p.name+": "+want, func(m webMsg) bool {
					failed(t, w, m, p.kind, want)
					return m.T == "state" && m.Title == want
				})
			}
			time.Sleep(time.Second)
			if n := strings.Count(w.logText(), "the web process ended: "); n != 0 {
				t.Errorf("the web process ended %d times", n)
			}
		})
	}
}

// webMP4Env gives a sandboxed web the image's GStreamer plugins with the
// patented formats and the test-only stand-ins for the phone's decoders
// (TestWebSandboxMP4Pages).
var webMP4Env = []string{"GST_PLUGIN_SYSTEM_PATH_1_0=/usr/lib/kario-gst-phone:/usr/lib/kario-gst-standin",
	"LD_LIBRARY_PATH=/usr/lib/kario-gst-standin-libs", "GST_DEBUG=2"}

// slicesHasPrefix is whether s starts with one of prefixes.
func slicesHasPrefix(prefixes []string, s string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// gstLines are webview.log's lines of GStreamer's warnings and errors and
// of WebKit's media.
func gstLines(w *sandboxedWeb) string {
	var out []string
	for _, l := range strings.Split(w.logText(), "\n") {
		if strings.Contains(l, "WARN") || strings.Contains(l, "ERROR") || strings.Contains(l, "Missing") || strings.Contains(l, "media") {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}
