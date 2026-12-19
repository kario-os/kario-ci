package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk"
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

// Storage › Clean up caches asks the Shell to delete them (storage_clean),
// once however often it is pressed meanwhile, says it is at it, then what
// it freed; the row and What takes the space follow the count the Shell
// made after, the latter with each app's share and its cache.
func TestStorageCleanUp(t *testing.T) {
	r := newBackupPagesRig(t)
	r.onApp(func() {
		if err := json.Unmarshal([]byte(`{"storage":{"free":104857600,"total":17179869184,"level":1,"use_at":"2026-12-17T09:30:00Z",
			"use":[{"kind":"media","name":"Photos, videos and music","bytes":3221225472},{"kind":"caches","name":"Caches","bytes":314572800}]}}`), &r.p.s); err != nil {
			t.Fatal(err)
		}
		r.p.push(r.p.storageScreen())
	})
	r.wait("the page", func() bool {
		return r.top() == "storage" && node(r.screens["storage"], "clean").Subtitle == "300.0 MB at the last count"
	})
	clean := sdk.ActionEvent{Screen: "storage", Node: "clean", Action: "clean"}
	r.act(clean)
	m, _ := r.next(ui.CapSettingsSet)
	var args ui.SettingArgs
	_ = json.Unmarshal(m.Args, &args)
	if args.Key != ui.SettingStorageClean {
		t.Fatalf("asked %+v", args)
	}
	r.wait("cleaning", func() bool {
		s := r.screens["storage"]
		return s.Busy && node(s, "clean").Subtitle == "Cleaning up…"
	})
	r.act(clean)
	r.none(200 * time.Millisecond)
	r.answer(m, map[string]any{"storage": map[string]any{"free": 419430400, "total": 17179869184, "level": 1, "use_at": "2026-12-17T09:31:00Z", "cleaned": 313524224,
		"use":  []map[string]any{{"kind": "media", "name": "Photos, videos and music", "bytes": 3 << 30}, {"kind": "caches", "name": "Caches", "bytes": 1 << 20}},
		"apps": []map[string]any{{"id": "com.phone.calendar", "name": "Calendar", "bytes": 5 << 20, "cache": 1 << 20}, {"id": "com.example.notes", "name": "Notes", "bytes": 64 << 10}}}}, "")
	r.wait("cleaned", func() bool {
		s := r.screens["storage"]
		return !s.Busy && node(s, "clean").Subtitle == "1.0 MB at the last count" && len(r.toasts) == 1 && r.toasts[0] == "Caches cleaned up: 299.0 MB freed"
	})
	var s ui.Screen
	r.onApp(func() { s = r.p.useScreen() })
	noFocus(t, s)
	if n := node(s, "a:com.phone.calendar"); n.Title != "Calendar" || n.Trailing != "5.0 MB" || n.Subtitle != "Cache 1.0 MB" {
		t.Errorf("Calendar's row: %+v", n)
	}
	if n := node(s, "a:com.example.notes"); n.Title != "Notes" || n.Trailing != "64.0 KB" || n.Subtitle != "" {
		t.Errorf("Notes' row: %+v", n)
	}
	if !strings.Contains(texts(s), "By app") || !strings.Contains(docs(s), `"Cache" : 1048576`) {
		t.Errorf("the page: %s\n%s", texts(s), docs(s))
	}
}

// A change the system did not keep for want of space (the write's error in
// the Shell's, phone-smsd's or phone-nfcd's words) has the system say so:
// its sentence, nothing more once its dialog said it, the app's own
// sentence where the system cannot say; the page shows the system's state
// again. A word typed on the block list's page stays there until the
// system has it. Another refusal says why, as before. Before, the raw
// error, and the word's page went before the system answered, with what
// was typed.
func TestNotKeptStorageFull(t *testing.T) {
	const said = "Storage full: only 30.0 MB free of 16.00 GB. Free some space in Settings › My device › Storage and try again."
	r := newBackupPagesRig(t)
	own := tr.T("The phone's storage is full, so the change was not saved. Free some space in Settings › My device › Storage, then try again.")

	r.act(sdk.ActionEvent{Screen: groupPrefix + "display", Node: ui.SettingMotion, Action: "next"})
	m, _ := r.next(ui.CapSettingsSet)
	r.answer(m, nil, "write /var/lib/phone/shell/.settings.json.1.tmp: no space left on device")
	m, _ = r.next(ui.CapStorageFull)
	r.answer(m, ui.StorageFullRes{Text: said}, "")
	m, _ = r.next(ui.CapSettingsGet)
	r.answer(m, map[string]any{}, "")
	r.wait("a setting not kept", func() bool { return len(r.toasts) == 1 })

	const smsdFull = "write /var/lib/phone/sms/log: no space left on device"
	r.onApp(func() { r.p.push(r.p.blockingScreen()) })
	r.act(sdk.ActionEvent{Screen: "blocking", Action: "word-add"})
	r.wait("the word's page", func() bool { return r.top() == "word-add" })
	word := sdk.ActionEvent{Screen: "word-add", Node: "word", Action: "word-save", Fields: map[string]string{"word": "loan"}}
	refused := func(why string, full func(ui.Msg)) {
		t.Helper()
		r.act(word)
		m, _ := r.next(ui.CapBlockSet)
		r.answer(m, nil, why)
		if full != nil {
			m, _ = r.next(ui.CapStorageFull)
			full(m)
		}
		m, _ = r.next(ui.CapBlockList)
		r.answer(m, ui.BlockList{}, "")
	}
	refused(smsdFull, func(m ui.Msg) { r.answer(m, ui.StorageFullRes{Shown: true, Text: said}, "") })
	refused(smsdFull, func(m ui.Msg) { r.answer(m, nil, `unknown capability "storage.full": not served`) })
	refused("at most 100 words", nil)
	r.wait("the word refused", func() bool {
		return len(r.toasts) == 3 && r.top() == "word-add" && len(r.screens["blocking"].Body) > 0 && node(r.screens["blocking"], "word:loan").ID == ""
	})
	r.act(word)
	m, _ = r.next(ui.CapBlockSet)
	r.answer(m, ui.BlockList{Words: []string{"loan"}}, "")
	r.wait("the word blocked with room", func() bool {
		return r.top() == "blocking" && node(r.screens["blocking"], "word:loan").ID != ""
	})

	r.onApp(func() {
		nfcState.loaded, nfcState.Enabled = true, false
		r.p.push(r.p.nfcScreen())
	})
	r.act(sdk.ActionEvent{Screen: "nfc", Node: "nfc_power", Action: "toggle"})
	m, _ = r.next(ui.CapNFCSet)
	r.answer(m, nil, "write /var/lib/phone/nfc/.state.json.1.tmp: no space left on device")
	m, _ = r.next(ui.CapStorageFull)
	r.answer(m, ui.StorageFullRes{Text: said}, "")
	m, _ = r.next(ui.CapNFCState)
	r.answer(m, ui.NFCState{}, "")
	r.wait("NFC not switched on", func() bool { return len(r.toasts) == 4 && !node(r.screens["nfc"], "nfc_power").Checked })

	r.mu.Lock()
	defer r.mu.Unlock()
	if want := []string{said, own, "at most 100 words", said}; !slices.Equal(r.toasts, want) {
		t.Errorf("toasts %q, want %q", r.toasts, want)
	}
}

// A Wi-Fi network's metered choice, a Bluetooth device's access to the
// contacts and its unpairing the system did not keep for want of space
// (the Shell's settings not written) have the system say so, as a setting
// does: its sentence, nothing more once its dialog said it; the page shows
// the radios' state again. Another refusal says why, as before. Before,
// the raw error.
func TestRadioChoiceNotKeptStorageFull(t *testing.T) {
	const said = "Storage full: only 30.0 MB free of 16.00 GB. Free some space in Settings › My device › Storage and try again."
	const full = "write /var/lib/phone/shell/.settings.json.1.tmp: no space left on device"
	r := newBackupPagesRig(t)
	// until answers what the pages ask for their state up to capName.
	until := func(capName string) ui.Msg {
		t.Helper()
		for end := time.After(3 * time.Second); ; {
			select {
			case m := <-r.asked:
				if m.Cap == capName {
					return m
				}
				r.answer(m, map[string]any{}, "")
			case <-end:
				t.Fatalf("no %s asked for", capName)
			}
		}
	}
	refused := func(e sdk.ActionEvent, capName, why string, told *ui.StorageFullRes) {
		t.Helper()
		r.act(e)
		r.answer(until(capName), nil, why)
		if told != nil {
			r.answer(until(ui.CapStorageFull), *told, "")
		}
		r.answer(until(ui.CapWifiState), ui.WifiState{}, "")
	}
	const car = "dev:02:4B:41:52:49:01"
	refused(sdk.ActionEvent{Screen: "wifi", Node: "net:Kario-Guest", Action: "metered"}, ui.CapWifiSet, full, &ui.StorageFullRes{Text: said})
	refused(sdk.ActionEvent{Screen: "bt", Node: car, Action: "phonebook"}, ui.CapBTSet, full, &ui.StorageFullRes{Shown: true, Text: said})
	refused(sdk.ActionEvent{Screen: "bt", Node: car, Action: "forget"}, ui.CapBTForget, full, &ui.StorageFullRes{Text: said})
	refused(sdk.ActionEvent{Screen: "bt", Node: car, Action: "forget"}, ui.CapBTForget, "phone-bluetoothd unavailable", nil)
	r.wait("the refusals told", func() bool { return len(r.toasts) == 3 })
	r.mu.Lock()
	defer r.mu.Unlock()
	if want := []string{said, said, "phone-bluetoothd unavailable"}; !slices.Equal(r.toasts, want) {
		t.Errorf("toasts %q, want %q", r.toasts, want)
	}
}
