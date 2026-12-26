package shell

import (
	"encoding/json"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/ui"
)

// sentToWeb is what the Shell sent phone-webview on cli since the last
// look, each message decoded.
func sentToWeb(t *testing.T, cli *os.File) []map[string]any {
	t.Helper()
	var out []map[string]any
	buf := make([]byte, 1<<16)
	for {
		n, _, err := syscall.Recvfrom(int(cli.Fd()), buf, syscall.MSG_DONTWAIT)
		if err != nil {
			return out
		}
		var m map[string]any
		if err := json.Unmarshal(buf[:n], &m); err != nil {
			t.Fatalf("the Shell sent %q: %v", buf[:n], err)
		}
		out = append(out, m)
	}
}

// videoPage is a browser page on a site with a video, its web view's
// messages to phone-webview arriving on cli; the page holds the keys.
func videoPage(t *testing.T, lt *locTest) (page *App, wv *webView, cli *os.File) {
	t.Helper()
	const u = "https://video.example.com/"
	page = webPage(lt.c, u)
	srv, cli, err := sidePair()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		srv.Close()
		cli.Close()
	})
	wv = &webView{proc: &webProc{app: page, ctl: srv}, id: 1, key: page.M.ID + "/page/web", src: u, url: u,
		origin: pageOrigin(u), visible: true}
	lt.c.webviews = map[string]*webView{wv.key: wv}
	return page, wv, cli
}

// A page that shows an element full screen (a video; phone-webview's state
// says so) has Back end that first, phone-webview's back, before the
// page's own Escape, though the page holds the keys, and the text renderer
// says so; with the full screen over, Back is the page's Escape again. The
// full screen key on a page without a video says so in a notice
// (no-video). Before, a state said nothing of a full screen, which
// phone-webview refused anyway.
func TestWebFullscreenBack(t *testing.T) {
	lt, _ := stCore(t)
	page, wv, cli := videoPage(t, lt)
	state := func(full bool) {
		lt.c.webMessage(wv.proc, webMsg{T: "state", View: 1, URL: wv.url, Title: "Video", Origin: wv.origin, Keys: true, Fullscreen: full}, nil)
	}
	back := func() []map[string]any {
		sentToWeb(t, cli)
		top := page.top()
		lt.c.webNodeKey(page, top, &top.S.Body[0], Key{Name: KeyEsc})
		return sentToWeb(t, cli)
	}

	state(true)
	v := page.top()
	if s, want := lt.c.drawWeb(page, v, &v.S.Body[0], 60, true).Plain(), tr.T("Full screen · Back ends it"); !strings.Contains(s, want) {
		t.Errorf("the page full screen in the text renderer:\n%s\nwant %q", s, want)
	}
	if got := back(); len(got) != 1 || got[0]["t"] != "back" || got[0]["view"] != 1.0 {
		t.Errorf("Back on a page full screen sent %v, want phone-webview's back", got)
	}
	state(false)
	if got := back(); len(got) != 1 || got[0]["t"] != "key" || got[0]["key"] != "escape" {
		t.Errorf("Back with the full screen over, the page holding the keys, sent %v, want its Escape", got)
	}
	lt.c.webMessage(wv.proc, webMsg{T: "no-video", View: 1}, nil)
	if want := tr.T("No video on this page"); lt.c.toast == nil || lt.c.toast.body != want {
		t.Errorf("the full screen key on a page without a video: notice %+v, want %q", lt.c.toast, want)
	}
}

// ← or → on a page's video (phone-webview's seek: nav.js's, or a frame's
// call.js's) brings a notice of where it is now of how long, each in place
// of the one before at once, as the volume keys' do: on a phone without a
// touch screen a player whose controls show at a touch alone (bilibili's)
// shows no time, and the focus's label that has it is the text renderer's
// alone. A view not shown says nothing. Before, a seek brought no notice.
func TestWebSeekNotice(t *testing.T) {
	lt, _ := stCore(t)
	_, wv, _ := videoPage(t, lt)
	seek := func(s string) {
		t.Helper()
		var m webMsg
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			t.Fatal(err)
		}
		lt.c.webMessage(wv.proc, m, nil)
	}
	for _, s := range []struct{ msg, want string }{
		{`{"t":"seek","view":1,"at":22.4,"length":205}`, tr.T("Video %s / %s", "0:22", "3:25")},
		{`{"t":"seek","view":1,"at":32.4,"length":205}`, tr.T("Video %s / %s", "0:32", "3:25")},
		{`{"t":"seek","view":1,"at":3725,"length":7322.5}`, tr.T("Video %s / %s", "1:02:05", "2:02:02")},
		{`{"t":"seek","view":1,"at":12,"length":0}`, tr.T("Video %s", "0:12")},
	} {
		seek(s.msg)
		if lt.c.toast == nil || lt.c.toast.body != s.want {
			t.Errorf("%s: notice %+v, want %q", s.msg, lt.c.toast, s.want)
		}
	}
	wv.visible = false
	lt.c.toast = nil
	seek(`{"t":"seek","view":1,"at":40,"length":205}`)
	if lt.c.toast != nil {
		t.Errorf("a seek in a view not shown: notice %q, want none", lt.c.toast.body)
	}
}

// OK on a page's video (phone-webview's played: nav.js's, or a frame's
// call.js's) brings a notice as a seek's: whether it plays now or is
// paused, where it is and how long it is, in m:ss under an hour, h:mm:ss
// from an hour on, the time alone where the length is not known (a live
// stream), in the phone's language. A view not shown says nothing.
// Before, OK brought no notice.
func TestWebPlayedNotice(t *testing.T) {
	t.Setenv("PHONE_LANG", "")
	i18ntest.SetLang(t, "en")
	lt, _ := stCore(t)
	_, wv, _ := videoPage(t, lt)
	played := func(s string) {
		t.Helper()
		var m webMsg
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			t.Fatal(err)
		}
		lt.c.webMessage(wv.proc, m, nil)
	}
	for _, s := range []struct{ lang, msg, want string }{
		{"en", `{"t":"played","view":1,"at":83.9,"length":296,"paused":true}`, "Video paused 1:23 / 4:56"},
		{"en", `{"t":"played","view":1,"at":83.9,"length":296,"paused":false}`, "Video playing 1:23 / 4:56"},
		{"en", `{"t":"played","view":1,"at":59.99,"length":3599.5,"paused":false}`, "Video playing 0:59 / 59:59"},
		{"en", `{"t":"played","view":1,"at":3600,"length":5400,"paused":true}`, "Video paused 1:00:00 / 1:30:00"},
		{"en", `{"t":"played","view":1,"at":4210.2,"length":0,"paused":false}`, "Video playing 1:10:10"},
		{"en", `{"t":"played","view":1,"at":12,"length":0,"paused":true}`, "Video paused 0:12"},
		{"zh-Hans", `{"t":"played","view":1,"at":83.9,"length":296,"paused":true}`, "\u89c6\u9891\u5df2\u6682\u505c 1:23 / 4:56"},
		{"zh-Hans", `{"t":"played","view":1,"at":12,"length":0,"paused":false}`, "\u89c6\u9891\u64ad\u653e\u4e2d 0:12"},
		{"es", `{"t":"played","view":1,"at":3725,"length":7322.5,"paused":true}`, "Vídeo en pausa 1:02:05 / 2:02:02"},
		{"es", `{"t":"played","view":1,"at":83.9,"length":296,"paused":false}`, "Vídeo en reproducción 1:23 / 4:56"},
	} {
		i18ntest.SetLang(t, s.lang)
		played(s.msg)
		if lt.c.toast == nil || lt.c.toast.body != s.want {
			t.Errorf("%s in %s: notice %+v, want %q", s.msg, s.lang, lt.c.toast, s.want)
		}
	}
	wv.visible = false
	lt.c.toast = nil
	played(`{"t":"played","view":1,"at":40,"length":205,"paused":true}`)
	if lt.c.toast != nil {
		t.Errorf("OK in a view not shown: notice %q, want none", lt.c.toast.body)
	}
}

// The notice of a page's video goes at the next key but the video's own:
// ← and → (another seek) and OK (play or pause) leave it to the notice
// they bring in its place, as taking it away at a held key's every repeat
// would make it blink; any other key takes it away (↓ to the next link),
// one waiting behind a held toast too, but not another toast shown in its
// place since (the volume's). Before, it stayed its whole time whatever
// the user did next.
func TestWebVideoNoticeKeys(t *testing.T) {
	lt, _ := stCore(t)
	page, wv, cli := videoPage(t, lt)
	lt.c.streams = map[string]audio.Stream{"w1": {ID: "w1", App: page.M.ID, Name: "Video", Category: audio.Media, State: ui.PlayPlaying}}
	seek := func() string {
		lt.c.webMessage(wv.proc, webMsg{T: "seek", View: 1, At: 22.4, Length: 205}, nil)
		return tr.T("Video %s / %s", "0:22", "3:25")
	}
	press := func(k string) {
		t.Helper()
		sentToWeb(t, cli)
		lt.c.key(Key{Name: k})
		if got := sentToWeb(t, cli); len(got) != 1 || got[0]["t"] != "key" || got[0]["key"] != k {
			t.Fatalf("%s: sent phone-webview %v, want the key", k, got)
		}
	}

	notice := seek()
	for _, k := range []string{KeyRight, KeyLeft, KeyEnter} {
		press(k)
		if lt.c.toast == nil || lt.c.toast.body != notice {
			t.Errorf("%s, a key of the video's: notice %+v, want %q until its own", k, lt.c.toast, notice)
		}
	}
	press(KeyDown)
	if lt.c.toast != nil {
		t.Errorf("↓ after the notice: notice %q, want none", lt.c.toast.body)
	}

	seek()
	lt.c.key(Key{Name: KeyVolUp})
	volume := lt.c.mediaVolumeShown(lt.c.mediaVolume())
	press(KeyDown)
	if lt.c.toast == nil || lt.c.toast.body != volume {
		t.Errorf("↓ after the volume's notice in place of the video's: notice %+v, want %q", lt.c.toast, volume)
	}

	lt.c.toast = nil
	lt.c.holdToast("held")
	notice = seek()
	if lt.c.toastNext != notice {
		t.Fatalf("a seek behind a held toast: waiting %q, want %q", lt.c.toastNext, notice)
	}
	press(KeyDown)
	lt.c.toastEnds(time.Now().Add(3 * time.Second))
	if lt.c.toast != nil {
		t.Errorf("↓ while the video's notice waited behind a held toast, then that toast over: notice %q, want none", lt.c.toast.body)
	}
}

// The volume keys over a page whose video plays (its sound the browser's
// media stream) set the media volume, as over any app, full screen or
// not: the page holds the keys, and gets none of them.
func TestWebVideoVolumeKeys(t *testing.T) {
	lt, _ := stCore(t)
	page, wv, cli := videoPage(t, lt)
	lt.c.streams = map[string]audio.Stream{"w1": {ID: "w1", App: page.M.ID, Name: "Video", Category: audio.Media, State: ui.PlayPlaying}}
	for _, full := range []bool{false, true} {
		lt.c.webMessage(wv.proc, webMsg{T: "state", View: 1, URL: wv.url, Title: "Video", Origin: wv.origin, Keys: true, Fullscreen: full}, nil)
		sentToWeb(t, cli)
		for _, k := range []string{KeyVolDown, KeyVolDown, KeyVolUp} {
			v := stepVolume(lt.c.mediaVolume(), k == KeyVolUp)
			lt.c.key(Key{Name: k})
			if want := lt.c.mediaVolumeShown(v); lt.c.toast == nil || lt.c.toast.body != want {
				t.Errorf("%s over the page (full screen %v): notice %+v, want %q", k, full, lt.c.toast, want)
			}
			if got := lt.c.mediaVolume(); got != v {
				t.Errorf("%s over the page (full screen %v): media volume %v, want %v", k, full, got, v)
			}
		}
		if got := sentToWeb(t, cli); len(got) != 0 {
			t.Errorf("the volume keys over the page (full screen %v) sent phone-webview %v", full, got)
		}
	}
}
