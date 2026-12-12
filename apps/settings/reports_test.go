package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

const reportsJSON = `{"settings": {"developer_mode": true}, "reports": [
	{"id": 1796008462104, "title": "The screen's renderer crashed", "time": "2026-11-30T11:14:22+08:00", "last": "2026-11-30T11:20:00+08:00",
	 "count": 3, "system": "0.6", "reason": "signal: segmentation fault", "log": ["kms: page flip timed out"]},
	{"id": 1796008400000, "title": "“Alpha” crashed", "time": "2026-11-30T11:13:20+08:00", "count": 1, "app_version": "1.2",
	 "system": "0.6", "reason": "exit status 2"}]}`

// Developer options lists the reports; a report's page says what, when,
// which versions, why and the log, and offers to save, share and delete.
func TestReportsPages(t *testing.T) {
	defer i18n.SetLang("en")
	i18n.SetLang("en")
	var p app
	if n := node(p.devOptionsScreen(), "reports"); n.Subtitle != "None" {
		t.Fatalf("no reports: %+v", n)
	}
	if err := json.Unmarshal([]byte(reportsJSON), &p.s); err != nil {
		t.Fatal(err)
	}
	if n := node(p.devOptionsScreen(), "reports"); !strings.HasPrefix(n.Subtitle, "2 kept, the newest ") {
		t.Fatalf("the row: %+v", n)
	}
	list := p.reportsScreen()
	first, second := node(list, "report:1796008462104"), node(list, "report:1796008400000")
	if first.Title != "The screen's renderer crashed" || first.Trailing != "3 times" || second.Title != "“Alpha” crashed" || second.Subtitle != "exit status 2" {
		t.Fatalf("the list: %+v %+v", first, second)
	}
	s, ok := p.screenByID("report:1796008400000")
	if !ok || s.Title != "“Alpha” crashed" || len(s.Actions) != 3 {
		t.Fatalf("the page: %+v", s)
	}
	var text []string
	for _, n := range s.Body {
		text = append(text, n.Text)
	}
	if got := strings.Join(text, "\n"); !strings.Contains(got, "App version: 1.2") || !strings.Contains(got, "Reason: exit status 2") {
		t.Fatalf("the page says:\n%s", got)
	}
	if s := p.reportScreen(1); len(s.Actions) != 0 {
		t.Fatalf("a gone report's page offers %+v", s.Actions)
	}
}

// Each action sends its key with the report's ID.
func TestReportsActions(t *testing.T) {
	p, _, reqs := fakeShell(t)
	ready := make(chan struct{})
	p.a.Post(func() {
		_ = json.Unmarshal([]byte(reportsJSON), &p.s)
		close(ready)
	})
	<-ready
	for _, key := range []string{ui.SettingReportSave, ui.SettingReportShare, ui.SettingReportDelete} {
		p.a.Post(func() {
			p.action(sdk.ActionEvent{Screen: "report:1796008400000", Action: key})
		})
	wait:
		for {
			select {
			case m := <-reqs:
				if m.Cap != ui.CapSettingsSet {
					continue
				}
				var args ui.SettingArgs
				if err := json.Unmarshal(m.Args, &args); err != nil || args.Key != key || args.Value != 1796008400000 {
					t.Fatalf("sent %s, want %s of the report", m.Args, key)
				}
				p.a.Post(func() { p.sets = nil })
				break wait
			case <-time.After(3 * time.Second):
				t.Fatalf("nothing sent for %s", key)
			}
		}
	}
}
