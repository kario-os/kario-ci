package main

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/ui"
)

// The report screen offers "Ads or tracking" (33-app-guidelines.md §4):
// it sends a report of that kind, with what was typed as its reason; a
// typed reason alone sends a report of no kind.
func TestReportAdsOrTracking(t *testing.T) {
	i18ntest.SetLang(t, "en")
	b := &fakeBackend{}
	var mu sync.Mutex
	var got []map[string]string
	mux := http.NewServeMux()
	mux.Handle("/", b.handler())
	mux.HandleFunc("POST /v1/reports", func(w http.ResponseWriter, r *http.Request) {
		var m map[string]string
		_ = json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		got = append(got, m)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"id":"r1"}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s := startStore(t, b, srv.URL)
	if !s.until(5*time.Second, func() bool { seen, _ := b.stats(); return s.listed > 0 && seen > 0 }) {
		t.Fatal("the store did not load its catalogue at start")
	}
	var pushed []ui.Screen
	var toasts []string
	run := func(cond func() bool) bool {
		end := time.After(5 * time.Second)
		for !cond() {
			select {
			case m, ok := <-s.msgs:
				if !ok {
					return false
				}
				switch m.T {
				case ui.MsgPush:
					pushed = append(pushed, *m.Screen)
				case ui.MsgToast:
					toasts = append(toasts, m.Text)
				}
				s.handle(m)
			case <-time.After(10 * time.Millisecond):
			case <-end:
				return false
			}
		}
		return true
	}

	_ = s.conn.Send(ui.Msg{T: ui.MsgAction, ScreenID: "detail:com.example.notes", Action: "report"})
	if !run(func() bool { return len(pushed) > 0 }) {
		t.Fatal("no report screen")
	}
	rs := pushed[0]
	i := slices.IndexFunc(rs.Body, func(n ui.Node) bool { return n.ID == "ads" })
	if rs.ID != "report:com.example.notes" || i < 0 || rs.Body[i].Title != "Ads or tracking" || len(rs.Body[i].Actions) != 1 ||
		rs.Body[i].Actions[0].ID != "send_report" || !rs.Body[i].Actions[0].Primary {
		t.Fatalf("report screen: %+v", rs)
	}
	_ = s.conn.Send(ui.Msg{T: ui.MsgAction, ScreenID: rs.ID, Node: "ads", Action: "send_report", Fields: map[string]string{"reason": " Pop-ups on start "}})
	_ = s.conn.Send(ui.Msg{T: ui.MsgAction, ScreenID: rs.ID, Node: "reason", Action: "send_report", Value: "Crashes", Fields: map[string]string{"reason": "Crashes"}})
	if !run(func() bool { return len(toasts) == 2 }) {
		t.Fatalf("toasts: %q", toasts)
	}
	mu.Lock()
	defer mu.Unlock()
	ads := map[string]string{"app": "com.example.notes", "kind": ui.ReportAds, "reason": "Pop-ups on start"}
	plain := map[string]string{"app": "com.example.notes", "reason": "Crashes"}
	if len(got) != 2 || !slices.ContainsFunc(got, func(m map[string]string) bool { return maps.Equal(m, ads) }) ||
		!slices.ContainsFunc(got, func(m map[string]string) bool { return maps.Equal(m, plain) }) {
		t.Fatalf("reports sent: %v", got)
	}
	if toasts[0] != "Report sent; the store will handle it" {
		t.Fatalf("toast: %q", toasts[0])
	}
}
