package shell

import (
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// A result longer than an app reads (a big library through media.list's
// version 1) is refused with ui.ErrTooBig: sent, its line would end the app
// as a lost connection. The paged version still answers.
func TestAnswerTooBig(t *testing.T) {
	a := &App{M: &Manifest{ID: "com.example.gallery", Name: "Gallery", Permissions: []string{ui.PermPhotos}, Granted: []string{ui.PermPhotos}}}
	c, call := capCore(t, a)
	c.broker.path = filepath.Join(t.TempDir(), "perms.json")
	c.media = &mediaStore{}
	name := strings.Repeat("x", 1000)
	for i := range 5000 {
		c.media.items = append(c.media.items, &mediaItem{ID: fmt.Sprintf("p%d", i), Name: name, W: 4000, H: 3000, Size: 1 << 20, Ext: "jpg"})
	}
	all := call(ui.CapMediaList, ui.MediaArgs{Kind: ui.MediaImage})
	if all.OK || all.Err != ui.ErrTooBig || all.Data != nil {
		t.Fatalf("media.list of %d photos: ok %v, err %q, %d bytes", len(c.media.items), all.OK, all.Err, len(all.Data))
	}
	if st := c.broker.stats[ui.CapMediaList]; st == nil || st.Errors != 1 || st.OK != 0 {
		t.Errorf("media.list counted as %+v", st)
	}
	page := call(ui.CapMediaList2, ui.MediaListArgs{Kind: ui.MediaImage, Limit: ui.MediaPageMax})
	if !page.OK || len(page.Data) > wire.MaxLine {
		t.Fatalf("media.list@2: ok %v, err %q, %d bytes", page.OK, page.Err, len(page.Data))
	}
}

// A result holding a value JSON cannot carry (settings.get's lux at +Inf,
// put there by hand: the light sensor's readings no longer bring one,
// TestLightNotANumber) is refused with ui.ErrUnencodable, in the app's log
// and counted as an error, where it went out as ok with no data.
func TestAnswerUnencodable(t *testing.T) {
	c := snapCore(t)
	logs := &syncBuffer{}
	c.log.SetOutput(io.MultiWriter(c.log.Writer(), logs))
	settings := &App{M: &Manifest{ID: appSettings, Permissions: []string{ui.PermSystem}}, running: true, ready: true, out: make(chan outbound, 64)}
	c.apps = append(c.apps, settings)
	c.screen.lux = math.Inf(1)
	var got *ui.Msg
	c.broker.handleFor(settings, ui.Msg{T: ui.MsgReq, Req: 1, Cap: ui.CapSettingsGet}, func(m ui.Msg, _ []*os.File) { got = &m })
	for end := time.After(10 * time.Second); got == nil; {
		select {
		case f := <-c.Events():
			f()
		case <-end:
			t.Fatal("settings.get: no answer")
		}
	}
	if got.OK || got.Err != ui.ErrUnencodable || got.Data != nil {
		t.Fatalf("settings.get with the light at +Inf: ok %v, err %q, data %s", got.OK, got.Err, got.Data)
	}
	if st := c.broker.stats[ui.CapSettingsGet]; st == nil || st.Errors != 1 || st.OK != 0 {
		t.Errorf("settings.get counted as %+v", st)
	}
	if want := appSettings + ": settings.get: an answer the system cannot encode refused: json: unsupported value: +Inf"; !strings.Contains(logs.String(), want) {
		t.Errorf("no %q in the log:\n%s", want, logs.String())
	}
}
