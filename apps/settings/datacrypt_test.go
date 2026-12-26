package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// screenText is a page's text, titles and subtitles, one per line.
func screenText(s ui.Screen) string {
	var text []string
	for _, n := range s.Body {
		text = append(text, n.Text, n.Title, n.Subtitle)
	}
	return strings.Join(text, "\n")
}

// The Data encryption row and page in each state settings.get's
// "datacrypt" gives, and not there without it: the button only before the
// request, "Restart now" where the system offers the restart, why a start
// refused in the owner's words (the room it needed and had), the folders
// still to move and a move cut short in the owner's words, the date it
// was done; until then the warning that the flash is trimmed once all is
// moved, and once done whether it was or the old copies may stay there.
func TestDataCryptPage(t *testing.T) {
	i18ntest.SetLang(t, "en")
	rootLinesAsked(t)
	warning := "Once everything is moved, the phone trims its flash memory: what it kept before is discarded there. Where the flash cannot be trimmed, that may stay readable, unencrypted, until the phone is reset."
	trimmed := "When the move was done, the phone trimmed its flash memory: what it kept before, unencrypted, was discarded there."
	untrimmed := "This phone's flash memory could not be trimmed: what the phone kept before may stay readable there, unencrypted, until the phone is reset."
	asked := dataCryptTime(1800000000)
	for _, c := range []struct {
		name, json, row string
		wants, nots     []string
		button, restart bool
	}{
		{"none", `{}`, "", nil, nil, false, false},
		{"ask", `{"datacrypt": {"state": "ask"}}`, "Not encrypted: saved before this phone encrypted its data",
			[]string{"stays unencrypted until you ask", "Nothing is erased", warning}, []string{trimmed, untrimmed}, true, false},
		{"requested", `{"datacrypt": {"state": "requested", "asked": 1800000000, "restart": true}}`, "Encrypting starts at the next restart",
			[]string{"Asked " + asked + ": encrypting the data starts at the next restart.", warning}, []string{trimmed, untrimmed}, false, true},
		{"trial", `{"datacrypt": {"state": "refused", "refused": "trial", "asked": 1800000000}}`, "Not encrypted at the last start",
			[]string{"Asked " + asked + ". At the last start the data was not encrypted:", "trying the new system", warning}, nil, false, false},
		{"other", `{"datacrypt": {"state": "refused", "refused": "other", "asked": 1800000000}}`, "Not encrypted at the last start",
			[]string{"other system, the one an update falls back to, cannot read encrypted folders", warning}, nil, false, false},
		{"tune2fs", `{"datacrypt": {"state": "refused", "refused": "tune2fs", "asked": 1800000000, "restart": true}}`, "Not encrypted at the last start",
			[]string{"The storage could not be made ready for encrypted folders", warning}, nil, false, true},
		{"room", `{"datacrypt": {"state": "refused", "refused": "room", "need": 1048576, "free": 204800, "left": ["shell", "media", "../iwd"], "asked": 1800000000, "restart": true}}`, "Not encrypted at the last start",
			[]string{"moving the largest folder needs 1.0 MB and 200.0 KB was free", "Folders still to move", "Settings, Photos and videos, Wi-Fi networks", warning}, nil, false, true},
		{"moving", `{"datacrypt": {"state": "moving", "left": ["media"], "stopped": "media", "asked": 1800000000, "restart": true}}`, "Being encrypted",
			[]string{"some folders are moved", "A restart cut short moving “Photos and videos”", "Folders still to move", warning}, []string{trimmed, untrimmed}, false, true},
		{"done, trimmed", `{"datacrypt": {"state": "done", "done": 1800000000, "trimmed": true}}`, "Encrypted",
			[]string{"The data on this phone is encrypted, since " + asked + ".", trimmed}, []string{warning, untrimmed}, false, false},
		{"done, not trimmed", `{"datacrypt": {"state": "done", "done": 1800000000}}`, "Encrypted",
			[]string{"The data on this phone is encrypted, since " + asked + ".", untrimmed}, []string{warning, trimmed}, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var p app
			if err := json.Unmarshal([]byte(c.json), &p.s); err != nil {
				t.Fatal(err)
			}
			g, _ := p.groupScreen(groupPrefix + "privacy")
			n, ok := nodeOf(g, "datacrypt")
			if ok != (c.row != "") || ok && (n.Title != "Data encryption" || n.Subtitle != c.row) {
				t.Fatalf("the row: %v %+v, want %q", ok, n, c.row)
			}
			s := p.dataCryptScreen()
			all := screenText(s)
			for _, want := range c.wants {
				if !strings.Contains(all, want) {
					t.Errorf("the page lacks %q:\n%s", want, all)
				}
			}
			for _, not := range c.nots {
				if strings.Contains(all, not) {
					t.Errorf("the page has %q:\n%s", not, all)
				}
			}
			b, ok := nodeOf(s, "encrypt")
			if ok != c.button || ok && (len(b.Actions) != 1 || !b.Actions[0].Primary) {
				t.Errorf("the button: %v %+v", ok, b)
			}
			r, ok := nodeOf(s, "restart")
			if ok != c.restart || ok && (r.Title != "Restart now" || len(r.Actions) != 1 || r.Actions[0].ID != "restart" || !r.Actions[0].Primary) {
				t.Errorf("restart now: %v %+v", ok, r)
			}
			if c.row == "" && !strings.Contains(all, "Not available on this phone") {
				t.Errorf("opened without the system's answer:\n%s", all)
			}
		})
	}
}

// The button asks the system with datacrypt_move, "Restart now" with
// datacrypt_restart: backing out of the system's confirmation leaves the
// page as it was, without a word; once confirmed the page follows the
// system's answer.
func TestDataCryptAsks(t *testing.T) {
	asked := dataCryptTime(1800000000)
	t.Run("encrypt", func(t *testing.T) {
		dataCryptAsks(t, `{"datacrypt": {"state": "ask"}}`, "encrypt", ui.SettingDataCryptMove,
			`{"datacrypt": {"state": "requested", "asked": 1800000000, "restart": true}}`, "Asked "+asked)
	})
	t.Run("restart", func(t *testing.T) {
		dataCryptAsks(t, `{"datacrypt": {"state": "requested", "asked": 1800000000, "restart": true}}`, "restart", ui.SettingDataCryptRestart,
			`{"datacrypt": {"state": "requested", "asked": 1800000000}}`, "Asked "+asked)
	})
}

// dataCryptAsks opens the page on start (settings.get's) from Privacy and
// security, presses node, backs out of the system's confirmation of key,
// presses it again and confirms: the page then follows answer, which says
// said and lacks node, and so does the row of Privacy and security, which
// the owner goes back to.
func dataCryptAsks(t *testing.T, start, node, key, answer, said string) {
	t.Helper()
	others := make(chan ui.Msg, 64)
	p, shell, reqs := fakeShellWith(t, others)
	ready := make(chan struct{})
	p.a.Post(func() {
		if err := json.Unmarshal([]byte(start), &p.s); err != nil {
			t.Error(err)
		}
		g, _ := p.groupScreen(groupPrefix + "privacy")
		p.push(g)
		close(ready)
	})
	<-ready
	var group ui.Screen
	page := func(why string, ok func(ui.Screen) bool) {
		t.Helper()
		end := time.After(2 * time.Second)
		for {
			select {
			case m := <-others:
				if m.T == ui.MsgToast {
					t.Fatalf("%s: a toast: %s", why, m.Text)
				}
				if (m.T == ui.MsgPush || m.T == ui.MsgUpdate) && m.Screen != nil && m.Screen.ID == groupPrefix+"privacy" {
					group = *m.Screen
				}
				if (m.T == ui.MsgPush || m.T == ui.MsgUpdate) && m.Screen != nil && m.Screen.ID == "datacrypt" && ok(*m.Screen) {
					return
				}
			case <-end:
				t.Fatalf("%s: no such page", why)
			}
		}
	}
	reply := func(errText, data string) {
		t.Helper()
		for {
			select {
			case m := <-reqs:
				var args ui.SettingArgs
				if m.Cap != ui.CapSettingsSet || json.Unmarshal(m.Args, &args) != nil || args.Key != key {
					continue
				}
				if err := shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: errText == "", Err: errText, Data: json.RawMessage(data)}); err != nil {
					t.Fatal(err)
				}
				return
			case <-time.After(2 * time.Second):
				t.Fatal("no " + key)
			}
		}
	}
	button := func(s ui.Screen) bool { _, ok := nodeOf(s, node); return ok }
	p.a.Post(func() {
		p.action(sdk.ActionEvent{Screen: groupPrefix + "privacy", Node: "datacrypt", Action: ui.ActionOpen})
	})
	page("opened", button)
	p.a.Post(func() { p.action(sdk.ActionEvent{Screen: "datacrypt", Node: node, Action: node}) })
	reply(ui.ErrCancelled, "")
	page("backed out", button)
	p.a.Post(func() { p.action(sdk.ActionEvent{Screen: "datacrypt", Node: node, Action: node}) })
	reply("", answer)
	page("confirmed", func(s ui.Screen) bool {
		return !button(s) && strings.Contains(screenText(s), said)
	})
	rows := make(chan ui.Node, 1)
	p.a.Post(func() {
		r, _ := p.dataCryptRow()
		rows <- r
	})
	want := <-rows
	if got, ok := nodeOf(group, "datacrypt"); !ok || got.Subtitle != want.Subtitle {
		t.Errorf("Privacy and security's row after the answer: %q, want %q", got.Subtitle, want.Subtitle)
	}
}

// The folders in the owner's words: each listed directory with a class
// (datacrypt/classes.txt) has a name of the table, translated; several
// directories under one name give it once, in the list's order; one the
// table lacks goes by its own name.
func TestDataCryptFolderNames(t *testing.T) {
	i18ntest.SetLang(t, "en")
	raw, err := os.ReadFile(filepath.Join("..", "..", "datacrypt", "classes.txt"))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, l := range strings.Split(string(raw), "\n") {
		f := strings.Fields(l)
		if len(f) < 2 || strings.HasPrefix(f[0], "#") || f[1] == "none" {
			continue
		}
		n++
		if w := folderNames([]string{f[0]}); len(w) != 1 || w[0] == strings.TrimPrefix(f[0], "../") {
			t.Errorf("%s: %q, not in the owner's words", f[0], w)
		}
	}
	if n < 20 {
		t.Fatalf("only %d directories with a class in the list", n)
	}
	got := folderNames([]string{"packages", "media", "apps", "smsd", "../iwd", "web", "files", "telephony", "later"})
	if want := "Apps|Photos and videos|Messages|Wi-Fi networks|Files|Calls|later"; strings.Join(got, "|") != want {
		t.Errorf("names %q, want %s", got, want)
	}
	i18ntest.SetLang(t, "zh-Hans")
	if got := folderNames([]string{"apps", "media", "files", "smsd"}); strings.Join(got, "|") != "\u5e94\u7528|\u7167\u7247\u548c\u89c6\u9891|\u6587\u4ef6|\u77ed\u4fe1" {
		t.Errorf("zh-Hans: %q", got)
	}
}
