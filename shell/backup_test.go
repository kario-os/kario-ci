package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/backup"
	"github.com/kario-os/kario/contacts"
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// backupServices stand in for phone-smsd and telephonyd: they list what
// they hold and import as the real ones do, leaving out what they have.
type backupServices struct {
	mu      sync.Mutex
	sms     []ui.SMS
	blocked []ui.SMS
	calls   []ui.TelLogEntry
}

func (s *backupServices) serve(t *testing.T, dir string) {
	t.Helper()
	_, err := wire.ServeHub(filepath.Join(dir, svc.SmsdSock), func(method string, params json.RawMessage) (any, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch method {
		case svc.SMSList:
			var a ui.SMSListArgs
			_ = json.Unmarshal(params, &a)
			if a.Folder == ui.SMSFolderBlocked {
				return s.blocked, nil
			}
			return s.sms, nil
		case svc.SMSImport:
			var a svc.SMSImportArgs
			_ = json.Unmarshal(params, &a)
			ids := make([]string, len(a.Messages))
			for i, m := range a.Messages {
				if m.ID != "" || m.State == ui.SMSScheduled || slices.ContainsFunc(s.sms, func(x ui.SMS) bool {
					return x.Peer == m.Peer && x.Dir == m.Dir && x.Text == m.Text && x.At == m.At
				}) {
					continue
				}
				m.ID, m.Imported = "i"+string(rune('a'+len(s.sms))), true
				s.sms, ids[i] = append(s.sms, m), m.ID
			}
			return svc.SMSImportRes{IDs: ids}, nil
		}
		return nil, errors.New("unknown method " + method)
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = wire.ServeHub(filepath.Join(dir, svc.TelephonydSock), func(method string, params json.RawMessage) (any, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch method {
		case svc.TelLog:
			return s.calls, nil
		case svc.TelLogImport:
			var a struct{ Entries []ui.TelLogEntry }
			_ = json.Unmarshal(params, &a)
			ids := make([]string, len(a.Entries))
			for i, e := range a.Entries {
				if e.ID != "" || slices.ContainsFunc(s.calls, func(x ui.TelLogEntry) bool { return x.Number == e.Number && x.At == e.At }) {
					continue
				}
				e.ID, e.Imported = "c"+string(rune('a'+len(s.calls))), true
				s.calls, ids[i] = append(s.calls, e), e.ID
			}
			return map[string][]string{"ids": ids}, nil
		}
		return nil, errors.New("unknown method " + method)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// held is a copy of the messages and calls the services hold now.
func (s *backupServices) held() ([]ui.SMS, []ui.TelLogEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.sms), slices.Clone(s.calls)
}

type backupRig struct {
	t    *testing.T
	c    *Core
	svcs *backupServices
}

const (
	backupPass     = "correct horse battery staple"
	backupCalendar = "com.phone.calendar"
	backupGame     = "com.example.game"
	backupNotes    = "com.example.notes"
)

// newBackupRig is a phone with the calendar (its data backed up), a game
// (not) and, when notes, a notes app that backs up too.
func newBackupRig(t *testing.T, notes bool) *backupRig {
	old := backupParams
	backupParams = backup.Params{Time: 1, Memory: 8, Threads: 1, Chunk: 4096}
	t.Cleanup(func() { backupParams = old })
	apps := []*App{
		{M: &Manifest{ID: backupCalendar, Name: "Calendar", Backup: true}},
		{M: &Manifest{ID: backupGame, Name: "Game"}},
	}
	if notes {
		apps = append(apps, &App{M: &Manifest{ID: backupNotes, Name: "Notes", Backup: true}})
	}
	c := &Core{log: log.New(io.Discard, "", 0), cfg: Config{StateDir: t.TempDir(), RunDir: t.TempDir(), SKU: SKU{ID: "test"}},
		ev: make(chan func(), 64), apps: apps}
	c.broker = &broker{c: c, perms: map[string]map[string]string{}, usage: map[string]map[string]*permUse{}, stats: map[string]*CapStat{},
		path: filepath.Join(c.cfg.StateDir, "shell", "perms.json"), clients: map[string]*wire.Client{}}
	c.media = openMedia(filepath.Join(c.cfg.StateDir, "media"), "", t.Logf)
	t.Cleanup(func() { c.media.added.flush(time.Minute) })
	c.files = openFiles(filepath.Join(c.cfg.StateDir, "files"), t.Logf)
	c.sms.up, c.tel = true, &telStatus{}
	r := &backupRig{t: t, c: c, svcs: &backupServices{}}
	r.svcs.serve(t, c.cfg.RunDir)
	ime.Pinyin("\u6b27\u9633\u9752")
	return r
}

// run runs f off the loop while the loop runs.
func (r *backupRig) run(f func() error) error {
	r.t.Helper()
	done := make(chan error, 1)
	go func() { done <- f() }()
	end := time.After(30 * time.Second)
	for {
		select {
		case err := <-done:
			return err
		case f := <-r.c.ev:
			f()
		case <-end:
			r.t.Fatal("timed out")
		}
	}
}

func (r *backupRig) backup() []byte {
	r.t.Helper()
	var out bytes.Buffer
	var prog backupProgress
	err := r.run(func() error {
		p, err := r.c.backupGather()
		if err != nil {
			return err
		}
		_, err = r.c.backupWrite(&out, backupPass, p, &prog)
		return err
	})
	if err != nil {
		r.t.Fatal(err)
	}
	if prog.done.Load() != prog.total.Load() || prog.total.Load() == 0 {
		r.t.Errorf("progress %d of %d at the end", prog.done.Load(), prog.total.Load())
	}
	return out.Bytes()
}

func (r *backupRig) restore(raw []byte, pass string) (*backupResult, error) {
	r.t.Helper()
	var res *backupResult
	err := r.run(func() error {
		var err error
		res, err = r.c.backupRestore(bytes.NewReader(raw), pass, nil)
		return err
	})
	return res, err
}

func (r *backupRig) appFile(id, rel string, data string) {
	r.t.Helper()
	p := filepath.Join(r.c.cfg.StateDir, "apps", id, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// appFiles are the files of id's data, by path, with what they hold.
func (r *backupRig) appFiles(id string) map[string]string {
	r.t.Helper()
	out := map[string]string{}
	dir := filepath.Join(r.c.cfg.StateDir, "apps", id)
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			raw, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(dir, p)
			out[filepath.ToSlash(rel)] = string(raw)
		}
		return nil
	})
	return out
}

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	raw, err := encodePNG(image.NewRGBA(image.Rect(0, 0, w, h)))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

var backupAt = time.Unix(1_700_000_000, 0)

// fill gives the old phone something of each kind.
func (r *backupRig) fill() {
	t, c := r.t, r.c
	list := contacts.Prepare([]ui.Contact{
		{Name: "Ada", Number: "+15550001", PhotoData: testPNG(t, 8, 8)},
		{Name: "\u6b27\u9633\u9752", Number: "13800138000", Notes: "met in Lisbon"},
		{Name: "Work friend", Number: "+15550002", Book: "acct:work"},
	}, ime.Pinyin, nil)
	if _, _, err := c.contactBook().ImportMerging(list, c.readOnlyBook); err != nil {
		t.Fatal(err)
	}
	r.svcs.mu.Lock()
	r.svcs.sms = []ui.SMS{
		{ID: "1", Peer: "+15550001", Dir: "in", Text: "hello", At: 100, Read: true, Thread: "15550001"},
		{ID: "2", Peer: "+15550001", Dir: "out", Text: "hi", At: 101, State: ui.SMSFailed},
		{ID: "3", Peer: "+15550001", Dir: "out", Text: "later", At: 102, State: ui.SMSScheduled, Due: 9_999_999_999},
		{ID: "4", Peer: "+15550003", Dir: "in", Kind: ui.SMSKindMMS, Subject: "trip", Text: "photos", At: 103, Members: []string{"+15550004", "+15550005"}},
	}
	r.svcs.blocked = []ui.SMS{{ID: "5", Peer: "95555", Dir: "in", Text: "win a prize", At: 104, Folder: ui.SMSFolderBlocked}}
	r.svcs.calls = []ui.TelLogEntry{
		{Number: "+15550001", Name: "Ada", Dir: "in", Result: "answered", At: 200, Duration: 61},
		{Number: "+15550009", Dir: "out", Result: "outgoing", At: 201, Duration: 5},
	}
	r.svcs.mu.Unlock()
	if _, err := c.media.add(testPNG(t, 32, 24), "Beach", backupAt); err != nil {
		t.Fatal(err)
	}
	tmp, n, err := copyToLibrary(c.media.dir, strings.NewReader("not really a webm"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.media.adoptVideo(tmp, "Birthday", "webm", n, backupAt); err != nil {
		t.Fatal(err)
	}
	if _, err := c.files.add("notes/1.txt", []byte("milk, eggs"), backupAt); err != nil {
		t.Fatal(err)
	}
	r.appFile(backupCalendar, "kario-storage.json", `{"events":[1]}`)
	r.appFile(backupCalendar, "cache/ics/a.ics", "BEGIN:VCALENDAR")
	r.appFile(backupCalendar, "kario-cache/index.sqlite", "index")
	r.appFile(backupCalendar, "kario-cache/1", "a downloaded picture")
	r.appFile(backupGame, "save.dat", "level 9")
	r.appFile(backupNotes, "kario-storage.json", `{"notes":["x"]}`)
}

// A backup holds the phone's own contacts, messages but scheduled ones,
// the call log, the user's photos, videos and files, and the data of the
// apps that back up; restored onto a wiped phone, each comes back where it
// was, and restoring again adds nothing.
func TestBackupRestore(t *testing.T) {
	old := newBackupRig(t, true)
	old.fill()
	raw := old.backup()

	m, ix, err := backup.Verify(bytes.NewReader(raw), backupPass)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ix {
		names = append(names, e.Name)
	}
	sort.Strings(names)
	want := []string{"apps/com.example.notes/kario-storage.json", "apps/com.phone.calendar/cache/ics/a.ics", "apps/com.phone.calendar/kario-storage.json",
		"calls/1.json", "contacts/1.vcf", "files/notes_1.txt", "messages/1.json", "photos/Beach.png", "videos/Birthday.webm"}
	if !slices.Equal(names, want) {
		t.Errorf("entries %q, want %q", names, want)
	}
	for kind, n := range map[string]int{backup.KindContacts: 2, backup.KindMessages: 4, backup.KindCalls: 2, backup.KindPhotos: 1, backup.KindVideos: 1, backup.KindFiles: 1} {
		if got := m.Count(kind).Count; got != n {
			t.Errorf("manifest: %d %s, want %d", got, kind, n)
		}
	}
	if len(m.Apps) != 2 || m.Apps[0].ID != backupCalendar || m.Apps[0].Files != 2 || m.Device != "Kario (test)" || !slices.Contains(m.LeftOut, "accounts") {
		t.Errorf("manifest %+v", m)
	}

	phone := newBackupRig(t, false)
	phone.appFile(backupCalendar, "kario-storage.json", `{"events":[]}`)
	phone.appFile(backupCalendar, "first-run", "1")
	res, err := phone.restore(raw, backupPass)
	if err != nil {
		t.Fatal(err)
	}
	wantAdded := map[string]int{backup.KindContacts: 2, backup.KindMessages: 4, backup.KindCalls: 2, backup.KindPhotos: 1, backup.KindVideos: 1, backup.KindFiles: 1}
	if !mapsEqual(res.Added, wantAdded) || len(res.Failed) != 0 || len(res.Skipped) != 0 {
		t.Errorf("restored %+v", res)
	}
	if !slices.Equal(res.Apps, []string{backupCalendar}) || !slices.Equal(res.AppsLeft, []string{backupNotes}) {
		t.Errorf("apps restored %q, left %q", res.Apps, res.AppsLeft)
	}

	book := phone.c.contacts()
	if len(book) != 2 {
		t.Fatalf("contacts %+v", book)
	}
	for _, x := range book {
		if x.Name == "Ada" && x.Photo == "" {
			t.Error("Ada lost her photo")
		}
		if x.Name == "\u6b27\u9633\u9752" && (x.Notes != "met in Lisbon" || x.Pinyin == "") {
			t.Errorf("contact %+v", x)
		}
	}
	got, calls := phone.svcs.held()
	if len(got) != 4 || got[0].Text != "hello" || !got[0].Read || got[0].Thread != "" || got[1].State != ui.SMSFailed ||
		got[2].Subject != "trip" || len(got[2].Members) != 2 || got[3].Text != "win a prize" || got[3].Folder != "" {
		t.Errorf("messages %+v", got)
	}
	if len(calls) != 2 || calls[0].Duration != 61 || calls[0].Name != "" {
		t.Errorf("calls %+v", calls)
	}
	var photos, videos []*mediaItem
	for _, it := range phone.c.media.items {
		switch {
		case strings.HasPrefix(it.Name, sampleName("")):
		case it.video():
			videos = append(videos, it)
		default:
			photos = append(photos, it)
		}
	}
	if len(photos) != 1 || photos[0].Name != "Beach" || photos[0].At != backupAt.Unix() || photos[0].W != 32 {
		t.Errorf("photos %+v", photos)
	}
	if len(videos) != 1 || videos[0].Name != "Birthday" || videos[0].Ext != "webm" {
		t.Errorf("videos %+v", videos)
	} else if raw, _ := os.ReadFile(phone.c.media.path(videos[0])); string(raw) != "not really a webm" {
		t.Errorf("video holds %q", raw)
	}
	if f := phone.c.files.Items; len(f) != 1 || f[0].Name != "notes_1.txt" || f[0].At != backupAt.Unix() {
		t.Errorf("files %+v", f)
	} else if raw, _ := os.ReadFile(phone.c.files.path(f[0])); string(raw) != "milk, eggs" {
		t.Errorf("file holds %q", raw)
	}
	if got := phone.appFiles(backupCalendar); !mapsEqual(got, map[string]string{"kario-storage.json": `{"events":[1]}`, "cache/ics/a.ics": "BEGIN:VCALENDAR"}) {
		t.Errorf("calendar data %v", got)
	}
	was, err1 := os.Stat(filepath.Join(old.c.cfg.StateDir, "apps", backupCalendar, "cache/ics/a.ics"))
	is, err2 := os.Stat(filepath.Join(phone.c.cfg.StateDir, "apps", backupCalendar, "cache/ics/a.ics"))
	if err1 != nil || err2 != nil || is.ModTime().Unix() != was.ModTime().Unix() {
		t.Errorf("restored file's time: %v, %v (%v, %v)", is, was, err1, err2)
	}
	phone.noLeftovers()

	again, err := phone.restore(raw, backupPass)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Added) != 0 || again.Skipped[backup.KindContacts] != 2 || again.Skipped[backup.KindMessages] != 4 ||
		again.Skipped[backup.KindPhotos] != 1 || again.Skipped[backup.KindFiles] != 1 || again.Skipped[backup.KindVideos] != 1 {
		t.Errorf("restored again %+v", again)
	}
	phone.noLeftovers()
}

func mapsEqual[V comparable](a, b map[string]V) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// noLeftovers: no copy or staged data was left behind.
func (r *backupRig) noLeftovers() {
	r.t.Helper()
	for _, pat := range []string{filepath.Join(r.c.cfg.StateDir, "apps", "*.gone-*"), filepath.Join(r.c.media.dir, libraryCopy)} {
		if left, _ := filepath.Glob(pat); len(left) > 0 {
			r.t.Errorf("left behind: %q", left)
		}
	}
}

// A restore stops, saying why, before a photo, a video, a file or an
// app's data it writes takes the room the system keeps for its own state;
// with room again it adds what it had not. Before, it wrote until the disk
// was full, the system's own room included (the Shell writes as root).
func TestRestoreKeepsTheRoom(t *testing.T) {
	old := newBackupRig(t, false)
	old.fill()
	raw := old.backup()

	phone := newBackupRig(t, false)
	phone.appFile(backupCalendar, "kario-storage.json", `{"events":[]}`)
	phone.c.storage.simFree, phone.c.storage.simTotal = 1<<20, 32<<30
	noRoom, _, _ := strings.Cut(tr.T("Not enough storage: %s free, about %s needed. Free some space and try again.", "\x00", "\x00"), "\x00")
	res, err := phone.restore(raw, backupPass)
	if err == nil || !strings.HasPrefix(err.Error(), noRoom) {
		t.Fatalf("restored with no room: %+v, %v", res, err)
	}
	if res.Added[backup.KindPhotos]+res.Added[backup.KindVideos]+res.Added[backup.KindFiles] != 0 || len(res.Apps) != 0 {
		t.Errorf("restored with no room %+v", res)
	}
	if got := phone.appFiles(backupCalendar); !mapsEqual(got, map[string]string{"kario-storage.json": `{"events":[]}`}) {
		t.Errorf("calendar data %v", got)
	}
	phone.noLeftovers()

	phone.c.storage.simFree, phone.c.storage.simTotal = 0, 0
	res, err = phone.restore(raw, backupPass)
	if err != nil || res.Added[backup.KindPhotos] != 1 || res.Added[backup.KindVideos] != 1 || res.Added[backup.KindFiles] != 1 ||
		!slices.Equal(res.Apps, []string{backupCalendar}) {
		t.Fatalf("restored with room: %+v, %v", res, err)
	}
	phone.noLeftovers()
}

// A wrong passphrase changes nothing; a backup cut short restores what
// came before the cut but no app's data, which needs the whole backup.
func TestBackupRestoreRefused(t *testing.T) {
	old := newBackupRig(t, false)
	old.fill()
	raw := old.backup()

	phone := newBackupRig(t, false)
	phone.appFile(backupCalendar, "kario-storage.json", `{"events":[]}`)
	if _, err := phone.restore(raw, "wrong"); !errors.Is(err, backup.ErrPassphrase) {
		t.Fatalf("wrong passphrase: %v", err)
	}
	if sms, _ := phone.svcs.held(); len(phone.c.contacts()) != 0 || len(sms) != 0 {
		t.Error("a wrong passphrase restored something")
	}
	if _, err := phone.restore(raw[:len(raw)-100], backupPass); !errors.Is(err, backup.ErrDamaged) {
		t.Fatalf("cut short: %v", err)
	}
	if got := phone.appFiles(backupCalendar); got["kario-storage.json"] != `{"events":[]}` || len(got) != 1 {
		t.Errorf("calendar data %v after a backup cut short", got)
	}
	phone.noLeftovers()
}

// Without the messages and phone services a backup says it holds neither.
func TestBackupWithoutServices(t *testing.T) {
	r := newBackupRig(t, false)
	r.c.cfg.RunDir = t.TempDir()
	var p *backupPlan
	if err := r.run(func() (err error) { p, err = r.c.backupGather(); return err }); err != nil {
		t.Fatal(err)
	}
	m := p.manifest(backupAt)
	if !slices.Contains(m.LeftOut, backup.KindMessages) || !slices.Contains(m.LeftOut, backup.KindCalls) || len(m.Kinds) != 0 {
		t.Errorf("manifest %+v", m)
	}
}

// backupName makes names a backup takes, one of each.
func TestBackupName(t *testing.T) {
	taken := map[string]bool{}
	for _, c := range []struct{ stem, ext, want string }{
		{"Beach", ".png", "photos/Beach.png"},
		{"Beach", ".png", "photos/Beach (2).png"},
		{"a/b\x00c", ".jpg", "photos/a_b_c.jpg"},
		{"..", "", "photos/_.."},
		{" ", ".png", "photos/_.png"},
		{strings.Repeat("\u7167", 100), ".png", "photos/" + strings.Repeat("\u7167", 66) + ".png"},
	} {
		got := backupName(taken, backup.KindPhotos, c.stem, c.ext)
		if got != c.want || !backup.ValidName(got) {
			t.Errorf("backupName(%q, %q) = %q, want %q", c.stem, c.ext, got, c.want)
		}
	}
}

// backupSwap exchanges an app's data with what was restored, or moves it
// in when the app had none.
func TestBackupSwap(t *testing.T) {
	dir := t.TempDir()
	staged, data := filepath.Join(dir, "a.gone-1"), filepath.Join(dir, "a")
	for _, d := range []string{staged, data} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "f"), []byte(d), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old, err := backupSwap(staged, data)
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(filepath.Join(data, "f")); string(raw) != staged {
		t.Errorf("data holds %q", raw)
	}
	if raw, _ := os.ReadFile(filepath.Join(old, "f")); string(raw) != data {
		t.Errorf("%s holds %q", old, raw)
	}
	_ = os.RemoveAll(old)
	if err := os.RemoveAll(data); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(staged, 0o700); err != nil {
		t.Fatal(err)
	}
	if old, err := backupSwap(staged, data); err != nil || old != "" {
		t.Fatalf("into nothing: %q, %v", old, err)
	}
	if _, err := os.Stat(data); err != nil {
		t.Error(err)
	}
}

// TestBackupRestoreSyncsTheDataBeforeTheSwap: an app's restored data is whole
// on the disk before it takes the place of the app's own, else a power cut
// soon after could leave its files empty under their names.
func TestBackupRestoreSyncsTheDataBeforeTheSwap(t *testing.T) {
	old := newBackupRig(t, true)
	old.fill()
	raw := old.backup()

	phone := newBackupRig(t, false)
	phone.appFile(backupCalendar, "kario-storage.json", `{"events":[]}`)
	data := filepath.Join(phone.c.cfg.StateDir, "apps", backupCalendar)
	synced := false
	saved := syncTree
	t.Cleanup(func() { syncTree = saved })
	syncTree = func(dir string) error {
		restored, _ := os.ReadFile(filepath.Join(dir, "cache", "ics", "a.ics"))
		inPlace, _ := os.ReadFile(filepath.Join(data, "kario-storage.json"))
		if len(restored) > 0 && string(inPlace) == `{"events":[]}` {
			synced = true
		}
		return saved(dir)
	}
	if _, err := phone.restore(raw, backupPass); err != nil {
		t.Fatal(err)
	}
	if !synced {
		t.Error("the calendar's restored data was not synced before it took the place of its own")
	}
	if got := phone.appFiles(backupCalendar)["cache/ics/a.ics"]; got == "" {
		t.Errorf("restored calendar files %v", phone.appFiles(backupCalendar))
	}
}
