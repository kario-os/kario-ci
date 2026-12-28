package shell

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/media/testmedia"
	"github.com/kario-os/kario/usbshare"
)

// The containers of the video formats phones play (media/testmedia's
// clips, 11-platform-architecture.md §18.1) are videos wherever the Shell
// takes one: a file Files offers to the album (a download, a Bluetooth
// file), the album's items and their type, the Videos folder a computer
// copies into (keeping the extension) and a restore's videos. Before
// 2026-12-19 only WebM was (MP4 only in the album, where nothing put it).
func TestVideoFormatsTaken(t *testing.T) {
	exts := map[string]bool{"mov": true, "m4v": true}
	for _, c := range testmedia.Clips() {
		if c.IsVideo() {
			exts[strings.TrimPrefix(filepath.Ext(c.Name), ".")] = true
		}
	}
	c := loopCore(t, t.TempDir())
	var lib usbshare.Library = usbLibrary{c}
	var accepts []string
	for _, f := range lib.Folders() {
		if f.ID == "videos" {
			accepts = f.Accepts
		}
	}
	for e := range exts {
		name := "Holiday." + e
		if !playableVideo(name) || !playableVideo(strings.ToUpper(name)) {
			t.Errorf("%s is no video to Files", name)
		}
		if !(&mediaItem{Ext: e}).video() || albumMime[e] == "" {
			t.Errorf("%s is no video to the album", name)
		}
		if !slices.Contains(accepts, "."+e) {
			t.Errorf("Videos does not take %s: %q", name, accepts)
		}
		got, err := lib.Save("videos", name, strings.NewReader("usb "+e))
		if err != nil {
			t.Errorf("%s over USB: %v", name, err)
			continue
		}
		var it *mediaItem
		_ = c.onLoop(func() error {
			for _, x := range c.media.items {
				if mediaFileName(x) == got {
					it = x
				}
			}
			return nil
		})
		if it == nil || it.Ext != e || !it.video() {
			t.Errorf("%s over USB: %s, %+v", name, got, it)
		}
	}
	for _, name := range []string{"app.ts", "clip.ogv", "song.mp3", "voice.amr", "x"} {
		if playableVideo(name) {
			t.Errorf("%s taken for a video", name)
		}
	}
}
