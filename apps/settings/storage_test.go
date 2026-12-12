package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// The notices of the data check and of the space running out open
// Settings › My device › Storage (they opened Settings' top, which said
// nothing of them: the owner's 6T, image 017), and the page says what the
// check did: repaired or not, how many went into lost+found, what to do.
func TestStorageNoticesOpenTheirPage(t *testing.T) {
	others := make(chan ui.Msg, 64)
	p, shell, reqs := fakeShellWith(t, others)
	got := `{"storage":{"free":3221225472,"total":53687091200,"level":0,"data_check":{"result":"repaired","at":1796660400,"lost":2}}}`
	go func() {
		for m := range reqs {
			data := []byte("null")
			switch m.Cap {
			case ui.CapPermList:
				data = []byte("[]")
			case ui.CapSettingsGet:
				data = []byte(got)
			}
			_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: data})
		}
	}()
	for _, id := range []string{ui.NotifDataCheck, ui.NotifStorage} {
		p.a.Post(func() {
			p.started = true
			p.a.Reset(ui.Screen{ID: "root", Title: "Settings"})
			p.openNotif(id)
		})
		var s *ui.Screen
		for s == nil {
			select {
			case m := <-others:
				if m.T == ui.MsgPush && m.Screen != nil {
					s = m.Screen
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("%s opened no page", id)
			}
		}
		if s.ID != "storage" || node(*s, "datacheck").Trailing != tr.T("Repaired") || node(*s, "lostfound").Trailing != "2" ||
			!strings.Contains(texts(*s), "lost+found, where no app looks") || !strings.Contains(texts(*s), tr.T("Nothing to do.")) {
			t.Fatalf("%s opened %s: %s", id, s.ID, texts(*s))
		}
	}
}

// Without a record the page shows only the space; a check that could not
// repair says to back up, and a record from before lost+found was counted
// shows no count; the row on My device names the errors.
func TestStoragePage(t *testing.T) {
	p := &app{}
	if err := json.Unmarshal([]byte(`{"storage":{"free":1048576,"total":2147483648,"level":1}}`), &p.s); err != nil {
		t.Fatal(err)
	}
	s := p.storageScreen()
	if strings.Contains(texts(s), tr.T("Last unexpected shutdown")) || node(s, "free").ID == "" ||
		!strings.Contains(texts(s), tr.T("Running out. Delete photos, files or apps you no longer need.")) {
		t.Fatalf("no record: %s", texts(s))
	}
	if err := json.Unmarshal([]byte(`{"storage":{"free":1048576,"total":2147483648,"level":0,"data_check":{"result":"unrepaired","at":0,"lost":-1}}}`), &p.s); err != nil {
		t.Fatal(err)
	}
	s = p.storageScreen()
	if node(s, "datacheck").Trailing != tr.T("Not repaired") || node(s, "lostfound").ID != "" ||
		!strings.Contains(texts(s), tr.T("Back up what matters to you: the storage still has errors.")) {
		t.Fatalf("unrepaired: %s", texts(s))
	}
	if n := p.storageItem(); n.Subtitle != tr.T("The storage has errors") {
		t.Fatalf("the row: %+v", n)
	}
}
