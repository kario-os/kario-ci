package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// noFocus: nothing on the page takes the focus, so every renderer scrolls
// it to its end and pans its diagrams.
func noFocus(t *testing.T, s ui.Screen) {
	t.Helper()
	for i := range s.Body {
		if s.Body[i].Focusable() {
			t.Fatalf("%s: %+v takes the focus", s.ID, s.Body[i])
		}
	}
}

func docs(s ui.Screen) string {
	var out []string
	for _, n := range s.Body {
		if n.Kind == ui.KindDoc {
			out = append(out, n.Text)
		}
	}
	return strings.Join(out, "\n\n")
}

// My device › Help lists the guide's topics; a topic's page is its
// document alone, and the update's names the slot system.update says is
// running. A page restored after a restart is built again by its ID, and
// the open ones are redrawn with what system.update says then.
func TestHelpPages(t *testing.T) {
	r := newBackupPagesRig(t)
	r.act(sdk.ActionEvent{Screen: groupPrefix + "device", Node: helpPage, Action: ui.ActionOpen})
	m, _ := r.next(ui.CapSystemUpdate)
	r.answer(m, map[string]any{"supported": true, "version": "0.8.0", "slot": "b", "state": "idle"}, "")
	r.wait("the help page", func() bool { return r.top() == helpPage && len(r.screens[helpPage].Body) == 5 })
	r.mu.Lock()
	first := r.screens[helpPage].Body[0]
	r.mu.Unlock()
	if first.ID != helpTopicPrefix+"keys" || first.Title != "The keys" || len(first.Actions) != 1 {
		t.Fatalf("first topic %+v", first)
	}
	r.act(sdk.ActionEvent{Screen: helpPage, Node: helpTopicPrefix + "update", Action: ui.ActionOpen})
	r.wait("the update's topic", func() bool { return r.top() == helpTopicPrefix+"update" })
	r.mu.Lock()
	s := r.screens[helpTopicPrefix+"update"]
	r.mu.Unlock()
	if s.Title != "A system update" || len(s.Body) != 1 || s.Body[0].Kind != ui.KindDoc || !strings.Contains(s.Body[0].Text, "it is running B now") ||
		!strings.Contains(s.Body[0].Text, "```mermaid\nsequenceDiagram\n") {
		t.Fatalf("update topic %+v", s)
	}
	noFocus(t, s)
	var pay ui.Screen
	var ok bool
	r.onApp(func() { pay, ok = r.p.screenByID(helpTopicPrefix + "pay") })
	if !ok || pay.Title != "Paying by scanning" || !strings.Contains(docs(pay), "Secure page") {
		t.Fatalf("restored pay topic %v %+v", ok, pay)
	}
	m, _ = r.next(ui.CapSystemUpdate)
	r.answer(m, map[string]any{"supported": true, "version": "0.8.0", "slot": "a", "state": "idle"}, "")
	r.wait("the update's topic redrawn", func() bool { return strings.Contains(docs(r.screens[helpTopicPrefix+"update"]), "it is running A now") })
	r.onApp(func() { _, ok = r.p.screenByID(helpTopicPrefix + "nope") })
	if ok {
		t.Fatal("a topic that does not exist restored")
	}
}

// On a phone without an A/B pair (system.update not supported: the 6T's
// userdata layout) the update's row and topic say so, the topic in the
// words System update's page has, in every language, and with no
// diagram of two systems.
func TestHelpNoPair(t *testing.T) {
	r := newBackupPagesRig(t)
	r.act(sdk.ActionEvent{Screen: groupPrefix + "device", Node: helpPage, Action: ui.ActionOpen})
	m, _ := r.next(ui.CapSystemUpdate)
	r.answer(m, map[string]any{"supported": false, "version": "0.6.0", "state": "idle"}, "")
	r.wait("the help page", func() bool { return r.top() == helpPage && len(r.screens[helpPage].Body) == 5 })
	r.mu.Lock()
	row := r.screens[helpPage].Body[4]
	r.mu.Unlock()
	if row.ID != helpTopicPrefix+"update" || row.Subtitle != "No online update: flashed from a computer" {
		t.Fatalf("the update's row %+v", row)
	}
	r.act(sdk.ActionEvent{Screen: helpPage, Node: helpTopicPrefix + "update", Action: ui.ActionOpen})
	r.wait("the update's topic", func() bool { return r.top() == helpTopicPrefix+"update" })
	r.mu.Lock()
	s := r.screens[helpTopicPrefix+"update"]
	r.mu.Unlock()
	if d := docs(s); strings.Contains(d, "```") || strings.Contains(d, "two copies of the system") || !strings.Contains(d, "flashed onto the phone from a computer") {
		t.Fatalf("the update's topic without a pair:\n%s", d)
	}
	noFocus(t, s)
	for _, lang := range []string{"en", "zh-Hans", "zh-Hant", "es"} {
		var help, upd ui.Screen
		r.onApp(func() {
			i18n.SetLang(lang)
			help, _ = r.p.helpTopic("update")
			r.p.upd = update{Version: "0.6.0", State: "idle"}
			upd = r.p.updateScreen()
			i18n.SetLang("en")
		})
		first, _, _ := strings.Cut(docs(help), "\n\n")
		if says := "\n" + texts(upd); first == "" || !strings.Contains(says, "\n"+first+"\n") {
			t.Errorf("%s: Help says %q, System update %q", lang, first, says)
		}
	}
}

// A help page restored after a restart is redrawn once system.update has
// answered; an answer that failed is not taken for a phone without a pair.
func TestHelpAsksAgain(t *testing.T) {
	r := newBackupPagesRig(t)
	r.onApp(func() { r.p.restorePages(savedPages{Pages: []string{helpTopicPrefix + "update"}}) })
	m, _ := r.next(ui.CapSystemUpdate)
	r.answer(m, map[string]any{"supported": false, "version": "0.6.0", "state": "idle"}, "")
	r.wait("the restored topic redrawn", func() bool {
		return r.top() == helpTopicPrefix+"update" && strings.HasPrefix(docs(r.screens[helpTopicPrefix+"update"]), "This device cannot update online")
	})

	r = newBackupPagesRig(t)
	r.act(sdk.ActionEvent{Screen: groupPrefix + "device", Node: helpPage, Action: ui.ActionOpen})
	m, _ = r.next(ui.CapSystemUpdate)
	r.answer(m, nil, "system.update: not now")
	r.wait("the help page", func() bool { return r.top() == helpPage && len(r.screens[helpPage].Body) == 5 })
	r.mu.Lock()
	row := r.screens[helpPage].Body[4]
	r.mu.Unlock()
	if row.Subtitle != "Two systems, and the way back" {
		t.Fatalf("the update's row after a failed answer %+v", row)
	}
}

// Battery › Today: a row with the screen-on and asleep time leads to a
// page with the day as a pie, a row to each state with what it means and
// how long, and the charger on a timeline; no row without a power log.
func TestBatteryToday(t *testing.T) {
	i18ntest.SetLang(t, "en")
	var p app
	if rows := p.todayRow(); rows != nil {
		t.Fatalf("a row without a power log: %+v", rows)
	}
	raw := `{"battery_today": {"until": "2026-12-14T13:45:00+08:00", "minutes": {"screen": 80, "awake": 0, "asleep": 420, "charging": 35},
		"charger": [{"at": "2026-12-14T07:10:00+08:00", "in": false, "pct": 100}, {"at": "2026-12-14T13:10:00+08:00", "in": true, "pct": 62}]}}`
	if err := json.Unmarshal([]byte(raw), &p.s); err != nil {
		t.Fatal(err)
	}
	rows := p.todayRow()
	if len(rows) != 1 || rows[0].ID != "today" || rows[0].Subtitle != "Screen on 1 h 20 min · asleep 7 h" {
		t.Fatalf("row %+v", rows)
	}
	s := p.todayScreen()
	noFocus(t, s)
	d := docs(s)
	if !strings.Contains(d, "pie title Today\n  \"Use\" : 80\n  \"Sleep\" : 420\n  \"Plug\" : 35\n") || strings.Contains(d, "Awake") ||
		!strings.Contains(d, "timeline\n  title Charger\n") || !strings.Contains(d, ": Plugged in at 62%") {
		t.Fatalf("today's diagrams:\n%s", d)
	}
	var states []string
	for _, n := range s.Body {
		if n.Kind == ui.KindItem {
			states = append(states, n.Title+"="+n.Trailing)
		}
	}
	if strings.Join(states, " ") != "Use=1 h 20 min Awake=0 min Sleep=7 h Plug=35 min" {
		t.Fatalf("rows %q", states)
	}
}

// Storage › What takes the space: opening it asks the Shell to count
// (storage_count) and says it is counting; the answer becomes a pie and a
// row to each kind with its size, and the Storage page's row names the
// two that take the most.
func TestStorageUse(t *testing.T) {
	r := newBackupPagesRig(t)
	r.onApp(func() {
		r.p.s.Storage = storageInfo{Free: 3 << 30, Total: 16 << 30}
		if row := r.p.useRow(); row.Subtitle != "Counted when you open it" || len(row.Actions) != 1 {
			t.Errorf("row before a count %+v", row)
		}
	})
	r.act(sdk.ActionEvent{Screen: "storage", Node: "use", Action: ui.ActionOpen})
	m, _ := r.next(ui.CapSettingsSet)
	var args ui.SettingArgs
	_ = json.Unmarshal(m.Args, &args)
	if args.Key != ui.SettingStorageCount {
		t.Fatalf("asked %+v", args)
	}
	r.wait("counting", func() bool {
		s := r.screens["storeuse"]
		return r.top() == "storeuse" && s.Busy && texts(s) == "Counting…\n"
	})
	r.answer(m, map[string]any{"storage": map[string]any{"free": 3 << 30, "total": 16 << 30, "use_at": "2026-12-14T09:30:00Z",
		"use": []map[string]any{{"kind": "media", "name": "Photos, videos and music", "bytes": 3 << 30}, {"kind": "apps", "name": "Apps and their data", "bytes": 1 << 30}, {"kind": "system", "name": "System", "bytes": 200 << 20}}}}, "")
	r.wait("counted", func() bool { return !r.screens["storeuse"].Busy })
	r.mu.Lock()
	s := r.screens["storeuse"]
	r.mu.Unlock()
	noFocus(t, s)
	if d := docs(s); d != "```mermaid\npie title What takes the space\n  \"Apps\" : 1073741824\n  \"Media\" : 3221225472\n  \"OS\" : 209715200\n```" {
		t.Fatalf("pie:\n%s", d)
	}
	var kinds []string
	for _, n := range s.Body {
		if n.Kind == ui.KindItem {
			kinds = append(kinds, n.Title+"="+n.Trailing)
		}
	}
	if strings.Join(kinds, " ") != "Photos, videos and music=3.00 GB Apps and their data=1.00 GB System=200.0 MB" {
		t.Fatalf("rows %q", kinds)
	}
	r.onApp(func() {
		if row := r.p.useRow(); row.Subtitle != "Photos, videos and music 3.00 GB · Apps and their data 1.00 GB" {
			t.Errorf("row after the count %+v", row)
		}
	})
}
