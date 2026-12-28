package shell

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/datacrypt/datacrypttest"
	"github.com/kario-os/kario/ui"
)

// The move into encryption from Settings. settings.get's "datacrypt" is
// there only where phone-datakeys started (a board that encrypts) and the
// data partition predates encryption, or a move was asked or is done. The
// request goes into the persistent area after the system's confirmation,
// which keys from a computer cannot answer and backing out of which asks
// nothing, and which says the flash is trimmed once all is moved; then it
// says each start's refusal and why, what is left to move and a move a
// restart cut short, and the move done, trimmed or not, until a reset.
func TestDataCryptPage(t *testing.T) {
	lt, _ := stCore(t)
	c := lt.c
	c.cfg.RunDir, c.cfg.PersistDir = t.TempDir(), t.TempDir()
	k := datacrypttest.New()
	c.cfg.DataKernel = k
	datacrypt.FakeBootID("b1")
	t.Cleanup(func() { datacrypt.FakeBootID("") })
	persist := c.cfg.PersistDir
	view := func() *dataCryptView {
		t.Helper()
		v, _ := c.settingsGet()["datacrypt"].(*dataCryptView)
		return v
	}
	note := func(name, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(persist, "datacrypt"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(persist, "datacrypt", name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var got []error
	done := func(err error) { got = append(got, err) }
	ask := func() {
		t.Helper()
		if !c.dataCryptSetting(ui.SettingArgs{Key: ui.SettingDataCryptMove}, done) {
			t.Fatal("datacrypt_move is not the move's")
		}
	}

	k.Unsupported = true
	if v := view(); v != nil {
		t.Fatalf("a board that does not encrypt: %+v", v)
	}
	ask()
	if _, ok := overlayOf[*confirmOverlay](c); ok || len(got) != 1 || got[0] == nil || datacrypt.MoveRequested(persist) {
		t.Fatalf("asked on a board that does not encrypt: %v", got)
	}
	if err := os.MkdirAll(datacrypt.HeldDir(c.cfg.RunDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if v := view(); v == nil || !reflect.DeepEqual(*v, dataCryptView{State: ui.DataCryptAsk}) {
		t.Fatalf("made before: %+v", v)
	}

	ask()
	o, ok := overlayOf[*confirmOverlay](c)
	if !ok || !o.trust || !strings.Contains(o.text, tr.T("Once everything is moved, the phone trims its flash memory: what it kept before is discarded there. Where the flash cannot be trimmed, that may stay readable, unencrypted, until the phone is reset.")) {
		t.Fatalf("no confirmation of the system's own saying the flash is trimmed after: %T", c.overlays)
	}
	if c.overlayTakes(o, Key{Name: KeyEnter, Injected: true}) {
		t.Fatal("a computer's key answered the confirmation")
	}
	o.key(c, Named(KeyEsc))
	if len(got) != 2 || !ui.Cancelled(got[1]) || datacrypt.MoveRequested(persist) {
		t.Fatalf("backing out: %v, requested %v", got, datacrypt.MoveRequested(persist))
	}
	asked := time.Now().Unix()
	ask()
	o, _ = overlayOf[*confirmOverlay](c)
	o.key(c, Named(KeyEnter))
	if len(got) != 3 || got[2] != nil || !datacrypt.MoveRequested(persist) {
		t.Fatalf("confirmed: %v", got)
	}
	if v := view(); v == nil || v.State != ui.DataCryptRequested || v.Asked < asked {
		t.Fatalf("requested: %+v", v)
	}
	ask()
	if _, ok := overlayOf[*confirmOverlay](c); ok || len(got) != 4 || got[3] == nil {
		t.Fatalf("asked twice: %v", got)
	}

	for _, why := range []string{ui.DataCryptTrial, ui.DataCryptOther, ui.DataCryptTune2fs} {
		note("refused", "why="+why+"\nboot=b1\n")
		if v := view(); v == nil || v.State != ui.DataCryptRefused || v.Refused != why {
			t.Fatalf("refused, %s: %+v", why, v)
		}
	}
	note("refused", "why=trial\nboot=b0\n")
	if v := view(); v == nil || v.State != ui.DataCryptRequested {
		t.Fatalf("another start's refusal: %+v", v)
	}

	k.Unsupported = false
	for _, d := range []string{"shell", "media"} {
		if err := os.MkdirAll(filepath.Join(c.cfg.StateDir, d), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(c.cfg.StateDir, d, "f"), []byte(d), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	note("refused", "why=room\nneed=1048576\nfree=204800\nboot=b1\n")
	if v := view(); v == nil || v.State != ui.DataCryptRefused || v.Refused != ui.DataCryptRoom || v.Need != 1048576 || v.Free != 204800 ||
		!slices.Equal(v.Left, []string{"shell", "media"}) {
		t.Fatalf("no room: %+v", v)
	}

	de := datacrypt.Policy{Version: 2, Key: datacrypt.Identifier{1}}
	k.Encrypt(filepath.Join(c.cfg.StateDir, "shell"), de)
	note("refused", "why=room\nboot=b0\n")
	note("allowed", "boot=b1\n")
	note("move", "copy media\n")
	if v := view(); v == nil || v.State != ui.DataCryptMoving || !slices.Equal(v.Left, []string{"media"}) || v.Stopped != "media" {
		t.Fatalf("moving: %+v", v)
	}

	if err := os.RemoveAll(filepath.Join(persist, "datacrypt")); err != nil {
		t.Fatal(err)
	}
	note("done", fmt.Sprintf("at=1800000000\nde=%s\nuntrimmed=no discard\n", de.Key))
	if v := view(); v == nil || !reflect.DeepEqual(*v, dataCryptView{State: ui.DataCryptDone, Done: 1800000000}) {
		t.Fatalf("done, not trimmed: %+v", v)
	}
	note("done", fmt.Sprintf("at=1800000000\nde=%s\ntrimmed=4096\n", de.Key))
	if v := view(); v == nil || !reflect.DeepEqual(*v, dataCryptView{State: ui.DataCryptDone, Done: 1800000000, Trimmed: true}) {
		t.Fatalf("done and trimmed: %+v", v)
	}
	ask()
	if _, ok := overlayOf[*confirmOverlay](c); ok || len(got) != 5 || got[4] == nil {
		t.Fatalf("asked when done: %v", got)
	}
	note("done", fmt.Sprintf("at=1800000000\nde=%s\n", datacrypt.Identifier{2}))
	if v := view(); v != nil {
		t.Fatalf("after a factory reset: %+v", v)
	}
}

// "Restart now" once the move is asked: settings.get's "datacrypt" says
// restart where a restart would move the data or go on with it (asked,
// moving, refused for the storage or the room); not before the request,
// once done, nor where the system slots refused, which a restart does not
// change, and there datacrypt_restart is refused. Taken, it asks again as
// the power menu's restart does; backing out restarts nothing, confirmed
// the phone restarts the power menu's way.
func TestDataCryptRestartNow(t *testing.T) {
	lt, _ := stCore(t)
	c := lt.c
	c.cfg.RunDir, c.cfg.PersistDir = t.TempDir(), t.TempDir()
	k := datacrypttest.New()
	k.Unsupported = true
	c.cfg.DataKernel = k
	datacrypt.FakeBootID("b1")
	t.Cleanup(func() { datacrypt.FakeBootID("") })
	restarts := 0
	c.cfg.Reboot = func() { restarts++ }
	persist := c.cfg.PersistDir
	if err := os.MkdirAll(datacrypt.HeldDir(c.cfg.RunDir), 0o755); err != nil {
		t.Fatal(err)
	}
	note := func(name, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(persist, "datacrypt"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(persist, "datacrypt", name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	offered := func() bool {
		t.Helper()
		raw, err := json.Marshal(c.settingsGet()["datacrypt"])
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(raw), `"restart":true`)
	}
	var got []error
	press := func() (*confirmOverlay, bool) {
		t.Helper()
		got = nil
		if !c.dataCryptSetting(ui.SettingArgs{Key: ui.SettingDataCryptRestart}, func(err error) { got = append(got, err) }) {
			t.Fatal("datacrypt_restart is not the move's")
		}
		return overlayOf[*confirmOverlay](c)
	}
	notOffered := func(state string) {
		t.Helper()
		if offered() {
			t.Errorf("%s: restart offered", state)
		}
		if o, ok := press(); ok || len(got) != 1 || got[0] == nil || restarts != 0 {
			t.Errorf("%s: datacrypt_restart taken: %v, %v, %d restarts", state, ok, got, restarts)
			if ok {
				c.popOverlay(o)
			}
		}
	}

	notOffered("before the request")
	if err := datacrypt.RequestMove(persist); err != nil {
		t.Fatal(err)
	}
	if !offered() {
		t.Fatal("asked: no restart offered")
	}
	o, ok := press()
	want := tr.T("Restart the phone?") + "\n" + tr.T("As it starts, the phone moves its data into encrypted folders; that start takes longer, and nothing is erased.")
	if !ok || o.text != want || o.yes != tr.T("Restart") || o.no != tr.T("Cancel") || len(got) != 0 {
		t.Fatalf("no confirmation as the power menu's: %+v, %v", o, got)
	}
	o.key(c, Named(KeyEsc))
	if len(got) != 1 || !ui.Cancelled(got[0]) || restarts != 0 {
		t.Fatalf("backing out: %v, %d restarts", got, restarts)
	}
	o, _ = press()
	o.key(c, Named(KeyEnter))
	if len(got) != 1 || got[0] != nil || restarts != 1 {
		t.Fatalf("confirmed: %v, %d restarts", got, restarts)
	}
	restarts = 0

	for _, why := range []string{ui.DataCryptTrial, ui.DataCryptOther} {
		note("refused", "why="+why+"\nboot=b1\n")
		notOffered("refused, " + why)
	}
	for _, why := range []string{ui.DataCryptTune2fs, ui.DataCryptRoom} {
		note("refused", "why="+why+"\nboot=b1\n")
		if !offered() {
			t.Errorf("refused, %s: no restart offered", why)
		}
	}

	k.Unsupported = false
	for _, d := range []string{"shell", "media"} {
		if err := os.MkdirAll(filepath.Join(c.cfg.StateDir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	de := datacrypt.Policy{Version: 2, Key: datacrypt.Identifier{1}}
	k.Encrypt(filepath.Join(c.cfg.StateDir, "shell"), de)
	note("refused", "why=room\nboot=b0\n")
	note("allowed", "boot=b1\n")
	if v, _ := c.settingsGet()["datacrypt"].(*dataCryptView); v == nil || v.State != ui.DataCryptMoving || !offered() {
		t.Fatalf("moving: %+v, offered %v", v, offered())
	}
	if err := os.RemoveAll(filepath.Join(persist, "datacrypt")); err != nil {
		t.Fatal(err)
	}
	note("done", fmt.Sprintf("at=1800000000\nde=%s\n", de.Key))
	notOffered("done")
}
