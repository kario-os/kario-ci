package shell

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

type pickAnswer struct {
	m     ui.Msg
	files []*os.File
}

// media.pick@2 with kind video: the system's picker lists the library's
// videos alone, newest first, and OK hands the chosen one over as the
// library keeps it, a read-only file, with its entry (mime, size, the
// length the library has); the app may then see that one, not the other.
// Esc cancels; max_side, another kind and arguments of the wrong type are
// refused before any picker. Version 1 asked for a video still shows the
// photo picker, as version 2 asked for a photo does.
func TestPickVideo(t *testing.T) {
	c := loopCore(t, t.TempDir())
	chat := &App{M: &Manifest{ID: "com.example.chat", Name: "Chat"}}
	notes := &App{M: &Manifest{ID: "com.example.notes", Name: "Notes"}}
	dir := t.TempDir()
	clip := func(name, body string) (*mediaItem, error) {
		p := filepath.Join(dir, name+".webm")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			return nil, err
		}
		return c.media.addVideo(p, name, "webm", time.Now())
	}
	var lake, sea *mediaItem
	if err := c.onLoop(func() error {
		raw, err := encodePNG(samplePhoto("gen:pick", 320, 240))
		if err == nil {
			_, err = c.media.add(raw, "Beach", time.Now())
		}
		if err == nil {
			lake, err = clip("Lake", "lake webm")
		}
		if err == nil {
			sea, err = clip("Sea", "sea webm, longer")
		}
		if err == nil {
			lake.W, lake.H, lake.DurMS = 640, 360, 15000 // mediad's probe
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}

	call := func(cap string, args any) <-chan pickAnswer {
		t.Helper()
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		got := make(chan pickAnswer, 1)
		_ = c.onLoop(func() error {
			c.broker.handleFor(chat, ui.Msg{T: ui.MsgReq, Req: 1, Cap: cap, Args: raw}, func(m ui.Msg, files []*os.File) { got <- pickAnswer{m, files} })
			return nil
		})
		return got
	}
	answer := func(ch <-chan pickAnswer) pickAnswer {
		t.Helper()
		select {
		case a := <-ch:
			return a
		case <-time.After(10 * time.Second):
			t.Fatal("no answer")
		}
		return pickAnswer{}
	}
	// picker is the picker on top, the names it lists and its title.
	picker := func() (o *pickerOverlay, names []string, title string) {
		_ = c.onLoop(func() error {
			if o, _ = overlayOf[*pickerOverlay](c); o != nil {
				for _, it := range o.items {
					names = append(names, it.Name)
				}
				title = o.frame(c).Title
			}
			return nil
		})
		return o, names, title
	}
	press := func(o *pickerOverlay, keys ...string) {
		_ = c.onLoop(func() error {
			c.overlayShown[o] = time.Now().Add(-overlayArmDelay)
			for _, k := range keys {
				c.Key(Named(k))
			}
			return nil
		})
	}
	photoPicker := func(what, cap string, args any) {
		t.Helper()
		ch := call(cap, args)
		o, names, title := picker()
		if o == nil || title != tr.T("Choose a photo · System album") || len(names) == 0 || names[0] != "Beach" ||
			slices.Contains(names, "Lake") || slices.Contains(names, "Sea") {
			t.Fatalf("%s: the picker %q lists %q", what, title, names)
		}
		press(o, KeyEsc)
		if a := answer(ch); a.m.OK || a.m.Err != ui.ErrCancelled {
			t.Errorf("%s, cancelled: %+v", what, a.m)
		}
	}

	photoPicker("version 1 asked for a video", ui.CapMediaPick, ui.MediaArgs{Kind: ui.MediaVideo})
	pick2 := ui.CapMediaPick + "@2"
	photoPicker("version 2 asked for a photo", pick2, ui.MediaArgs{Kind: ui.MediaImage})
	photoPicker("version 2 asked for no kind", pick2, nil)

	ch := call(pick2, ui.MediaArgs{Kind: ui.MediaVideo})
	o, names, title := picker()
	if o == nil || title != tr.T("Choose a video · System album") || !slices.Equal(names, []string{"Sea", "Lake"}) {
		t.Fatalf("the video picker %q lists %q", title, names)
	}
	dialogs := func() (n int) {
		_ = c.onLoop(func() error { n = chat.guard.dialogs; return nil })
		return n
	}
	if n := dialogs(); n != 1 {
		t.Errorf("the video picker open: %d of the app's dialogs", n)
	}
	press(o, KeyRight, KeyEnter)
	got := answer(ch)
	if !got.m.OK || len(got.files) != 1 {
		t.Fatalf("Lake chosen: %+v, %d files", got.m, len(got.files))
	}
	f := got.files[0]
	defer f.Close()
	var it ui.MediaItem
	if err := json.Unmarshal(got.m.Data, &it); err != nil {
		t.Fatal(err)
	}
	if want := (ui.MediaItem{ID: ui.MediaPrefix + lake.ID, Kind: ui.MediaVideo, Title: "Lake", LenMS: 15000, W: 640, H: 360, Size: 9,
		Mime: "video/webm", At: lake.At}); it != want {
		t.Errorf("the entry %+v, want %+v", it, want)
	}
	if body, err := io.ReadAll(f); err != nil || string(body) != "lake webm" {
		t.Errorf("the file handed over: %q, %v", body, err)
	}
	if _, err := f.Write([]byte("x")); err == nil {
		t.Error("the app can write to the library's video")
	}
	var seen [3]bool
	_ = c.onLoop(func() error {
		seen = [3]bool{c.mediaAllowed(chat, lake), c.mediaAllowed(chat, sea), c.mediaAllowed(notes, lake)}
		return nil
	})
	if seen != [3]bool{true, false, false} {
		t.Errorf("the chat app sees Lake, Sea; the notes app Lake: %v", seen)
	}
	if n := dialogs(); n != 0 {
		t.Errorf("the video picker answered: %d of the app's dialogs", n)
	}

	ch = call(pick2, ui.MediaArgs{Kind: ui.MediaVideo})
	if o, _, _ = picker(); o == nil {
		t.Fatal("no video picker the second time")
	}
	press(o, KeyEsc)
	if a := answer(ch); a.m.OK || a.m.Err != ui.ErrCancelled || len(a.files) != 0 {
		t.Errorf("the video picker cancelled: %+v, %d files", a.m, len(a.files))
	}

	for _, bad := range []struct {
		args any
		err  string
	}{
		{ui.MediaArgs{Kind: ui.MediaVideo, MaxSide: ui.PhotoSendSide}, "max_side is for photos: a video is handed over as it is"},
		{ui.MediaArgs{Kind: ui.MediaAudio}, `kind "audio": image or video`},
		{map[string]any{"kind": 2}, "arguments: "},
		{ui.MediaArgs{Kind: ui.MediaImage, MaxSide: 10}, "max_side must be 64 to 4096"},
	} {
		a := answer(call(pick2, bad.args))
		if a.m.OK || !strings.HasPrefix(a.m.Err, bad.err) {
			t.Errorf("%+v: %+v, want %q", bad.args, a.m, bad.err)
		}
		if o, _, _ := picker(); o != nil {
			t.Errorf("%+v: a picker", bad.args)
		}
	}

	_ = c.onLoop(func() error { c.media.remove(lake); c.media.remove(sea); return nil })
	if a := answer(call(pick2, ui.MediaArgs{Kind: ui.MediaVideo})); a.m.OK || a.m.Err != "no videos" {
		t.Errorf("a library without videos: %+v", a.m)
	}
}
