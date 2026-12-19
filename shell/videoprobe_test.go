package shell

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// fakeProber is mediad's side of probeVideos: each probe answered after
// wait, the first fail of them with err (wire.ErrTimeout when nil) until
// heal, the others with a 640×360 video of 15 s and its still, but the
// first bare of those, without it (mediad's ffmpeg failed).
type fakeProber struct {
	fail  int32
	bare  int32
	err   error
	wait  time.Duration
	calls atomic.Int32
	heal  atomic.Bool
}

func (p *fakeProber) serve(t *testing.T, runDir string) {
	still := testJPEG(t, 320, 180)
	dir := t.TempDir()
	go wire.ServeFiles(filepath.Join(runDir, svc.MediadSock), func(method string, _ json.RawMessage, files []*os.File) (any, error) {
		closeFiles(files)
		if method != svc.MediaPlayerProbe {
			return nil, errors.New("not here")
		}
		n := p.calls.Add(1)
		time.Sleep(p.wait)
		if n <= p.fail && !p.heal.Load() {
			return nil, cmp.Or(p.err, wire.ErrTimeout)
		}
		info := map[string]any{"w": 640, "h": 360, "duration": 15.0}
		if n > p.fail && n <= p.fail+p.bare {
			return info, nil
		}
		f, err := os.Create(filepath.Join(dir, fmt.Sprintf("still%d.jpg", n)))
		if err != nil {
			return nil, err
		}
		if _, err := f.Write(still); err != nil {
			f.Close()
			return nil, err
		}
		_, _ = f.Seek(0, 0)
		return wire.Files{Result: info, Files: []*os.File{f}}, nil
	})
}

// videoSample is a file for addVideo.
func videoSample(t *testing.T) string {
	src := filepath.Join(t.TempDir(), "clip.webm")
	if err := os.WriteFile(src, []byte("a video mediad reads"), 0o600); err != nil {
		t.Fatal(err)
	}
	return src
}

// addVideo puts the video src into c's library, as the samples go in:
// without its size and still.
func addVideo(c *Core, src string) (*mediaItem, error) {
	return c.media.addVideo(src, "clip", "webm", time.Now())
}

// quickProbes makes the pauses between a video's probes and their span
// short. Called before the Core: its loop has ended when they are put back.
func quickProbes(t *testing.T, retry, most, span time.Duration) {
	r, m, s := probeRetry, probeRetryMax, probeFor
	probeRetry, probeRetryMax, probeFor = retry, most, span
	t.Cleanup(func() { probeRetry, probeRetryMax, probeFor = r, m, s })
}

// probedVideo adds a video to c's library and asks mediad about it.
func probedVideo(t *testing.T, c *Core) *mediaItem {
	t.Helper()
	src := videoSample(t)
	var it *mediaItem
	if err := c.onLoop(func() error {
		var err error
		if it, err = addVideo(c, src); err != nil {
			return err
		}
		c.probeVideos()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return it
}

// A video's probe that failed is made again. Made once as the phone
// started, one mediad did not answer in time (every service starting with
// it) left the video without its size and still until the next start:
// its tile in the gallery stayed blank.
func TestVideoProbeMadeAgainAfterAFailure(t *testing.T) {
	c := loopCore(t, t.TempDir())
	p := &fakeProber{fail: 1}
	p.serve(t, c.cfg.RunDir)
	var it *mediaItem
	src := videoSample(t)
	if err := c.onLoop(func() error {
		var err error
		if it, err = addVideo(c, src); err != nil {
			return err
		}
		c.probeVideos()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	until(t, c, "the video's size and still after a failed probe", func() bool {
		_, err := os.Stat(c.media.thumb(it.ID))
		return it.W == 640 && it.DurMS == 15000 && err == nil
	})
	if n := p.calls.Load(); n != 2 {
		t.Errorf("mediad was asked %d times, want 2", n)
	}
}

// mediad answering only after the third try's window (chain r128's
// product image under load: every require-video case skipped, so no case
// called video.open): the tries go on, and the video gets its size and
// still on the same boot. Before, three tries 1 s and 2 s apart were
// all, and the video stayed without them until something asked again.
func TestVideoProbeAnsweredAfterThreeTries(t *testing.T) {
	quickProbes(t, 20*time.Millisecond, 100*time.Millisecond, 10*time.Second)
	c := loopCore(t, t.TempDir())
	p := &fakeProber{fail: 3}
	p.serve(t, c.cfg.RunDir)
	it := probedVideo(t, c)
	until(t, c, "the video's size and still after three failed probes", func() bool {
		_, err := os.Stat(c.media.thumb(it.ID))
		return it.W == 640 && it.DurMS == 15000 && err == nil
	})
	if n := p.calls.Load(); n != 4 {
		t.Errorf("mediad was asked %d times, want 4", n)
	}
}

// mediad answering with the size but without the still (its ffmpeg for
// the still failed; it logs why): the video plays, and the still is asked
// for again as after a failure, a snapshot waiting meanwhile. Before, the
// answer counted as done and the video's tile stayed blank.
func TestVideoProbeWithoutAStillMadeAgain(t *testing.T) {
	quickProbes(t, 300*time.Millisecond, time.Second, 10*time.Second)
	c := loopCore(t, t.TempDir())
	p := &fakeProber{bare: 1}
	p.serve(t, c.cfg.RunDir)
	it := probedVideo(t, c)
	until(t, c, "the video's size", func() bool { return it.W == 640 })
	_ = c.onLoop(func() error {
		if _, err := os.Stat(c.media.thumb(it.ID)); err != nil && !c.probingVideos() {
			t.Error("the video has its size and no still, and no probe is out or to be made again: a snapshot would not wait")
		}
		return nil
	})
	until(t, c, "the video's still after an answer without it", func() bool {
		_, err := os.Stat(c.media.thumb(it.ID))
		return err == nil && !c.probingVideos()
	})
	if n := p.calls.Load(); n != 2 {
		t.Errorf("mediad was asked %d times, want 2", n)
	}
}

// One that keeps failing is asked until probeFor has passed since its
// first try, not again while one is out, and then no more until
// something asks: the stills a snapshot waits for are none, and the last
// failure is kept for require-video's skip.
func TestVideoProbeGivesUp(t *testing.T) {
	quickProbes(t, 10*time.Millisecond, 40*time.Millisecond, 600*time.Millisecond)
	c := loopCore(t, t.TempDir())
	p := &fakeProber{fail: 1 << 20}
	p.serve(t, c.cfg.RunDir)
	src := videoSample(t)
	if err := c.onLoop(func() error {
		if _, err := addVideo(c, src); err != nil {
			return err
		}
		c.probeVideos()
		c.probeVideos()
		if !c.probingVideos() {
			t.Error("no probe out after probeVideos")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	until(t, c, "the probes given up", func() bool { return !c.probingVideos() })
	if d := time.Since(t0); d < probeFor/2 {
		t.Errorf("given up after %v, want about %v", d, probeFor)
	}
	n := p.calls.Load()
	if n <= 3 {
		t.Errorf("mediad was asked %d times in %v", n, probeFor)
	}
	time.Sleep(4 * probeRetryMax)
	if m := p.calls.Load(); m != n {
		t.Errorf("asked again (%d, then %d) with nothing asking", n, m)
	}
	var off string
	_ = c.onLoop(func() error { off = c.videoOff(); return nil })
	if want := "mediad's probe of video "; !strings.HasPrefix(off, want) || !strings.HasSuffix(off, " failed: "+wire.ErrTimeout.Error()) {
		t.Errorf("why no video plays: %q", off)
	}
}

// mediad's answer that the phone has no decoder ends the tries at once.
func TestVideoProbeWithoutADecoderAskedOnce(t *testing.T) {
	quickProbes(t, 10*time.Millisecond, 40*time.Millisecond, 2*time.Second)
	c := loopCore(t, t.TempDir())
	p := &fakeProber{fail: 1 << 20, err: errors.New(svc.MediaErrNoDecoder)}
	p.serve(t, c.cfg.RunDir)
	probedVideo(t, c)
	until(t, c, "the probes given up", func() bool { return !c.probingVideos() })
	time.Sleep(4 * probeRetryMax)
	if n := p.calls.Load(); n != 1 {
		t.Errorf("mediad was asked %d times, want 1", n)
	}
	var off string
	_ = c.onLoop(func() error { off = c.videoOff(); return nil })
	if !strings.HasSuffix(off, " failed: "+svc.MediaErrNoDecoder) {
		t.Errorf("why no video plays: %q", off)
	}
}

// So does its answer that the device does not decode the video's format
// (a patented one the image leaves out, media/codecs).
func TestVideoProbeOfAFormatNotDecodedAskedOnce(t *testing.T) {
	quickProbes(t, 10*time.Millisecond, 40*time.Millisecond, 2*time.Second)
	c := loopCore(t, t.TempDir())
	why := svc.MediaErrNoCodec + ": h264"
	p := &fakeProber{fail: 1 << 20, err: errors.New(why)}
	p.serve(t, c.cfg.RunDir)
	probedVideo(t, c)
	until(t, c, "the probes given up", func() bool { return !c.probingVideos() })
	time.Sleep(4 * probeRetryMax)
	if n := p.calls.Load(); n != 1 {
		t.Errorf("mediad was asked %d times, want 1", n)
	}
	var off string
	_ = c.onLoop(func() error { off = c.videoOff(); return nil })
	if !strings.HasSuffix(off, " failed: "+why) {
		t.Errorf("why no video plays: %q", off)
	}
}

// A video whose tries ended is asked again when its tile is shown (or it
// is opened), once probeRetryMax has passed since: a mediad that answers
// by then fills the tile in on the same boot.
func TestVideoShownAsksAgain(t *testing.T) {
	quickProbes(t, 10*time.Millisecond, 300*time.Millisecond, 50*time.Millisecond)
	c := loopCore(t, t.TempDir())
	p := &fakeProber{fail: 1 << 20}
	p.serve(t, c.cfg.RunDir)
	it := probedVideo(t, c)
	until(t, c, "the probes given up", func() bool { return !c.probingVideos() })
	p.heal.Store(true)
	var asked bool
	_ = c.onLoop(func() error { c.thumbFrame(it, 3); asked = c.probingVideos(); return nil })
	if asked {
		t.Errorf("asked again at once when its tries had just ended")
	}
	time.Sleep(probeRetryMax)
	_ = c.onLoop(func() error { c.thumbFrame(it, 3); return nil })
	until(t, c, "the video's size after its tile was shown", func() bool { return it.W == 640 })
}

// require-video asks again about a video whose tries ended and waits for
// the answer; while mediad cannot read it the case skips and says why.
// Before, it waited 5 s for a probe nobody made, and its skip said
// nothing: a run whose video cases all skipped looked like any other.
func TestRequireVideoAsksAndSaysWhy(t *testing.T) {
	quickProbes(t, 10*time.Millisecond, 40*time.Millisecond, 200*time.Millisecond)
	c := snapCore(t)
	p := &fakeProber{fail: 1 << 20}
	p.serve(t, c.cfg.RunDir)
	it, err := addVideo(c, videoSample(t))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	r.Run("== video\nrequire-video\n")
	want := "needs video: mediad's probe of video " + it.ID + " failed: " + wire.ErrTimeout.Error()
	if got := caseLine(r.Cases); got != "video SKIP" || r.Cases[0].Message != want {
		t.Fatalf("got %s: %q, want SKIP: %q\n%s", got, r.Cases[0].Message, want, out.String())
	}
	if !strings.Contains(out.String(), "  "+want+"\n") {
		t.Errorf("the skip's reason is not in the output:\n%s", out.String())
	}
	n := p.calls.Load()
	p.heal.Store(true)
	r = &Runner{C: c, Out: &out}
	r.Run("== video again\nrequire-video\n")
	if got := caseLine(r.Cases); got != "video again PASS" {
		t.Fatalf("got %s: %q once mediad answers\n%s", got, r.Cases[0].Message, out.String())
	}
	if m := p.calls.Load(); m != n+1 {
		t.Errorf("mediad was asked %d times for the second case, want 1", m-n)
	}
}

// A snapshot waits for the videos mediad is asked about. Before, a grid's
// tile of one whose still had not come had no thumbnail for GUI.Snap to
// wait for: under load the sample video's still came after the gallery's
// snapshot (36-gallery), which showed its tile blank.
func TestSnapWaitsForAVideosStill(t *testing.T) {
	paint := prebuilt.Paint(t)
	dev, _ := DeviceByID("bar-t9")
	c, g, _ := paintCore(t, paint, dev)
	p := &fakeProber{wait: 500 * time.Millisecond}
	p.serve(t, c.cfg.RunDir)
	jpg := testJPEG(t, 64, 48)
	var body []ui.Node
	tile := func(it *mediaItem) ui.Node {
		return ui.Node{Kind: ui.KindItem, Style: ui.StyleTile, ID: it.ID, Title: it.Name, Src: ui.MediaPrefix + it.ID, Actions: pick}
	}
	for i := range 4 {
		it, err := c.media.add(jpg, fmt.Sprintf("p%d", i), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		body = append(body, tile(it))
	}
	video, err := addVideo(c, videoSample(t))
	if err != nil {
		t.Fatal(err)
	}
	body = append(body, tile(video))
	c.sys.stack = append(c.sys.stack, newView(ui.Screen{ID: "grid", Title: "Photos", Columns: 3, Body: body}))
	c.probeVideos()
	r := &Runner{C: c, GUI: g, Out: io.Discard}
	if err := r.step("snap", "grid"); err != nil {
		t.Fatal(err)
	}
	var f Frame
	if err := json.Unmarshal([]byte(g.last), &f); err != nil {
		t.Fatal(err)
	}
	if have, shown := gridPixels(&f); shown != len(body) || have != shown {
		t.Errorf("the snapshot's grid: %d of %d tiles with pixels, of %d", have, shown, len(body))
	}
}

// A video's still deleted with the caches (Settings › Storage, clean
// caches) is asked of mediad again when the video's tile is shown, and a
// snapshot waits for it. Before, a video with its size was never asked
// again, and the Shell cannot make the still itself: the tile stayed
// blank until the next start. The selftest in one Shell (the pixel
// baselines recorded on a host of under 32 CPUs, PIXEL_PARTS off) cleans
// the caches 144 cases before the gallery's: bar-t9's 36-gallery, the one
// form factor that shows the sample video's tile, had it blank, and
// compared in parts, the still.
func TestSnapAsksForAVideosStillCleanedUp(t *testing.T) {
	paint := prebuilt.Paint(t)
	dev, _ := DeviceByID("bar-t9")
	c, g, _ := paintCore(t, paint, dev)
	p := &fakeProber{wait: 300 * time.Millisecond}
	p.serve(t, c.cfg.RunDir)
	photo, err := c.media.add(testJPEG(t, 64, 48), "photo", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	video, err := addVideo(c, videoSample(t))
	if err != nil {
		t.Fatal(err)
	}
	c.probeVideos()
	r := &Runner{C: c, GUI: g, Out: io.Discard}
	stored := func(string) bool {
		_, err := os.Stat(c.media.thumb(video.ID))
		return err == nil && !c.probingVideos()
	}
	if _, ok := r.waitFor(stored, 10000); !ok {
		t.Fatal("the video's still not stored")
	}
	addedThumbsMade(t, c.media)
	if freed := storageCleanCaches(c.cfg.StateDir, nil); freed == 0 || stored("") {
		t.Fatalf("cleaning the caches freed %d bytes, the video's still left: %v", freed, stored(""))
	}
	asked := p.calls.Load()
	tile := func(it *mediaItem) ui.Node {
		return ui.Node{Kind: ui.KindItem, Style: ui.StyleTile, ID: it.ID, Title: it.Name, Src: ui.MediaPrefix + it.ID, Actions: pick}
	}
	c.sys.stack = append(c.sys.stack, newView(ui.Screen{ID: "grid", Title: "Photos", Columns: 3, Body: []ui.Node{tile(photo), tile(video)}}))
	if err := r.step("snap", "grid"); err != nil {
		t.Fatal(err)
	}
	var f Frame
	if err := json.Unmarshal([]byte(g.last), &f); err != nil {
		t.Fatal(err)
	}
	if have, shown := gridPixels(&f); shown != 2 || have != shown {
		t.Errorf("the snapshot's grid after the caches were cleaned: %d of %d tiles with pixels", have, shown)
	}
	if n := p.calls.Load() - asked; n != 1 {
		t.Errorf("mediad was asked %d times for the still, want 1", n)
	}
}
