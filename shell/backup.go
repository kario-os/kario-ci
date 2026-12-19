package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/backup"
	"github.com/kario-os/kario/contacts"
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/jsrt"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// A backup of the phone (docs/44) is one file sealed with a passphrase
// (package backup): the contacts kept on the phone, the messages, the call
// log, photos, videos, Files, and the data of the apps whose manifest says
// backup. backupGather, backupWrite and backupRestore run off the loop;
// what the loop owns they reach through onLoop.

const (
	// backupVCardBytes bounds one contacts entry well inside what
	// contacts.Parse reads back, photos included.
	backupVCardBytes = 2 << 20
	backupBatch      = smsImportBatch
	// backupJSONBytes bounds one messages or calls entry read back.
	backupJSONBytes = 64 << 20
)

// backupLeftOut is what no backup holds (docs/44 §3), by code.
var backupLeftOut = []string{"accounts", "account-contacts", "lock", "cards", "wifi", "bluetooth", "settings", "app-code", "app-data", "music", "scheduled", "drafts"}

// backupParams is the passphrase's key derivation backups are made with.
var backupParams = backup.DefaultParams

// backupItem is a file a backup copies: its name in the backup, where it
// is, its size and its time.
type backupItem struct {
	name, path string
	size       int64
	at         time.Time
}

// backupPlan is what a backup made now holds; appFiles are the files of
// apps[i]'s data as they were found.
type backupPlan struct {
	device    string
	cards     [][]byte
	nContacts int
	messages  []ui.SMS
	calls     []ui.TelLogEntry
	items     []backupItem
	apps      []backup.AppData
	appFiles  [][]backupItem
	leftOut   []string
}

// backupProgress is how far a backup or a restore is, in bytes of the
// whole (0 while not known); another goroutine reads it.
type backupProgress struct{ done, total atomic.Int64 }

func (p *backupProgress) add(n int64) {
	if p != nil {
		p.done.Add(n)
	}
}

type progressReader struct {
	r io.Reader
	p *backupProgress
}

func (r progressReader) Read(b []byte) (int, error) {
	n, err := r.r.Read(b)
	r.p.add(int64(n))
	return n, err
}

// backupGather is what a backup made now holds.
func (c *Core) backupGather() (*backupPlan, error) {
	p := &backupPlan{leftOut: append([]string(nil), backupLeftOut...)}
	var list []ui.Contact
	var apps []backup.AppData
	err := c.onLoop(func() error {
		p.device = c.accountDeviceName()
		book := c.contactBook()
		keys := map[string][]ui.SpeedDial{}
		for _, d := range c.speedDials() {
			keys[d.ID] = append(keys[d.ID], ui.SpeedDial{Key: d.Key, Number: d.Number})
		}
		for _, x := range book.List() {
			if x.Book != "" {
				continue
			}
			if x.Photo != "" {
				if raw, err := book.Photo(x.Photo); err == nil {
					x.PhotoData = raw
				}
			}
			x.SpeedDials = keys[x.ID]
			list = append(list, x)
		}
		taken := map[string]bool{}
		if c.media != nil {
			for _, it := range c.media.items {
				if strings.HasPrefix(it.Name, sampleName("")) {
					continue
				}
				kind := backup.KindPhotos
				if it.video() {
					kind = backup.KindVideos
				}
				p.items = append(p.items, backupItem{name: backupName(taken, kind, it.Name, "."+it.ext()), path: c.media.path(it), at: time.Unix(it.At, 0)})
			}
		}
		if c.files != nil {
			for _, f := range c.files.Items {
				ext := path.Ext(f.Name)
				p.items = append(p.items, backupItem{name: backupName(taken, backup.KindFiles, strings.TrimSuffix(f.Name, ext), ext), path: c.files.path(f), at: time.Unix(f.At, 0)})
			}
		}
		for _, a := range c.apps {
			if a.M.Backup {
				apps = append(apps, backup.AppData{ID: a.M.ID, Name: a.M.Name, Version: a.M.Version})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	p.cards, p.nContacts = backupCards(list), len(list)
	kept := p.items[:0]
	for _, it := range p.items {
		if st, err := os.Stat(it.path); err == nil && st.Mode().IsRegular() {
			it.size = st.Size()
			kept = append(kept, it)
		}
	}
	p.items = kept
	for _, a := range apps {
		files := c.backupAppFiles(a.ID)
		a.Files, a.Bytes = len(files), backupSize(files)
		// An app with no file of its own: its restore would replace nothing.
		if a.Files > 0 {
			p.apps, p.appFiles = append(p.apps, a), append(p.appFiles, files)
		}
	}
	if p.messages, err = c.backupMessages(); err != nil {
		c.log.Printf("backup: messages: %v", err)
		p.leftOut = append(p.leftOut, backup.KindMessages)
	}
	if p.calls, err = c.backupCalls(); err != nil {
		c.log.Printf("backup: calls: %v", err)
		p.leftOut = append(p.leftOut, backup.KindCalls)
	}
	return p, nil
}

// backupAppFiles are the files of the app id's data a backup copies.
func (c *Core) backupAppFiles(id string) []backupItem {
	var out []backupItem
	dir := filepath.Join(c.cfg.StateDir, "apps", id)
	_ = filepath.WalkDir(dir, func(file string, e fs.DirEntry, err error) error {
		// kario.cache's entries are downloads the app fetches again.
		if err == nil && e.IsDir() && file == filepath.Join(dir, jsrt.CacheDir) {
			return fs.SkipDir
		}
		if err != nil || !e.Type().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(dir, file)
		name := backup.KindApps + "/" + id + "/" + filepath.ToSlash(rel)
		info, err := e.Info()
		if err != nil || !backup.ValidName(name) {
			return nil
		}
		out = append(out, backupItem{name: name, path: file, size: info.Size(), at: info.ModTime()})
		return nil
	})
	return out
}

func backupSize(items []backupItem) int64 {
	var n int64
	for _, it := range items {
		n += it.size
	}
	return n
}

// backupName is kind/stem+ext made a name a backup takes, and one no other
// in taken has.
func backupName(taken map[string]bool, kind, stem, ext string) string {
	clean := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r == '/' || r < ' ' || r == 0x7f {
				return '_'
			}
			return r
		}, s)
	}
	stem, ext = strings.TrimSpace(clean(stem)), clean(ext)
	if stem == "" || stem == "." || stem == ".." {
		stem = "_" + stem
	}
	for len(stem) > 200 {
		stem = strings.ToValidUTF8(stem[:200], "")
	}
	name := kind + "/" + stem + ext
	for i := 2; taken[name]; i++ {
		name = fmt.Sprintf("%s/%s (%d)%s", kind, stem, i, ext)
	}
	taken[name] = true
	return name
}

// backupCards writes list as vCard files of at most backupVCardBytes each
// (one larger card alone).
func backupCards(list []ui.Contact) [][]byte {
	var out [][]byte
	var cur []byte
	for _, x := range list {
		card := contacts.Write([]ui.Contact{x})
		if len(cur) > 0 && len(cur)+len(card) > backupVCardBytes {
			out, cur = append(out, cur), nil
		}
		cur = append(cur, card...)
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// backupMessages are the messages of both folders, as smsd's import takes
// them; scheduled ones, not yet sent, are not.
func (c *Core) backupMessages() ([]ui.SMS, error) {
	var all []ui.SMS
	for _, folder := range []string{"", ui.SMSFolderBlocked} {
		var in []ui.SMS
		if err := c.smsRPC(svc.SMSList, ui.SMSListArgs{Folder: folder}, &in); err != nil {
			return nil, err
		}
		for _, m := range in {
			if m.State == ui.SMSScheduled || (m.Dir != "in" && m.Dir != "out") {
				continue
			}
			all = append(all, ui.SMS{Peer: m.Peer, Dir: m.Dir, Text: m.Text, At: m.At, Read: m.Read, State: m.State,
				Kind: m.Kind, Subject: m.Subject, Members: m.Members})
		}
	}
	return all, nil
}

func (c *Core) backupCalls() ([]ui.TelLogEntry, error) {
	var in []ui.TelLogEntry
	if err := c.telRPC(svc.TelLog, nil, &in); err != nil {
		return nil, err
	}
	out := make([]ui.TelLogEntry, len(in))
	for i, e := range in {
		out[i] = ui.TelLogEntry{Number: e.Number, Dir: e.Dir, Result: e.Result, At: e.At, Duration: e.Duration}
	}
	return out, nil
}

// manifest is what p says of itself, made at.
func (p *backupPlan) manifest(at time.Time) backup.Manifest {
	m := backup.Manifest{Created: at.Unix(), Device: p.device, System: fmt.Sprintf("%s %d", Brand, ui.PlatformLevel), Apps: p.apps, LeftOut: p.leftOut}
	count := func(kind string, n int, bytes int64) {
		if n > 0 {
			m.Kinds = append(m.Kinds, backup.KindCount{Kind: kind, Count: n, Bytes: bytes})
		}
	}
	var cards int64
	for _, b := range p.cards {
		cards += int64(len(b))
	}
	count(backup.KindContacts, p.nContacts, cards)
	count(backup.KindMessages, len(p.messages), 0)
	count(backup.KindCalls, len(p.calls), 0)
	for _, kind := range []string{backup.KindPhotos, backup.KindVideos, backup.KindFiles} {
		n, size := 0, int64(0)
		for _, it := range p.items {
			if backup.KindOf(it.name) == kind {
				n, size = n+1, size+it.size
			}
		}
		count(kind, n, size)
	}
	return m
}

// backupBlob is an entry a backup writes from memory.
type backupBlob struct {
	name string
	raw  []byte
}

// blobs are p's contacts, messages and calls as entries.
func (p *backupPlan) blobs() []backupBlob {
	var out []backupBlob
	for i, card := range p.cards {
		out = append(out, backupBlob{fmt.Sprintf("%s/%d.vcf", backup.KindContacts, i+1), card})
	}
	for i := 0; i < len(p.messages); i += backupBatch {
		raw, _ := json.Marshal(p.messages[i:min(i+backupBatch, len(p.messages))])
		out = append(out, backupBlob{fmt.Sprintf("%s/%d.json", backup.KindMessages, i/backupBatch+1), raw})
	}
	for i := 0; i < len(p.calls); i += backupBatch {
		raw, _ := json.Marshal(p.calls[i:min(i+backupBatch, len(p.calls))])
		out = append(out, backupBlob{fmt.Sprintf("%s/%d.json", backup.KindCalls, i/backupBatch+1), raw})
	}
	return out
}

// bytes is the size of what p's entries hold.
func (p *backupPlan) bytes() int64 {
	var total int64
	for _, b := range p.blobs() {
		total += int64(len(b.raw))
	}
	total += backupSize(p.items)
	for _, files := range p.appFiles {
		total += backupSize(files)
	}
	return total
}

// backupWrite writes the backup p plans to w, sealed with pass. A file
// gone since p was made is left out; one that changed goes in as it is
// when read, to its size then. The manifest it returns names the apps
// whose data went in (backupApp); the backup's own, written first, those
// p found.
func (c *Core) backupWrite(w io.Writer, pass string, p *backupPlan, prog *backupProgress) (backup.Manifest, error) {
	now := c.now()
	m := p.manifest(now)
	blobs := p.blobs()
	if prog != nil {
		prog.total.Store(p.bytes())
	}
	bw, err := backup.Create(w, pass, m, backupParams)
	if err != nil {
		return m, err
	}
	for _, b := range blobs {
		if err := bw.Add(b.name, int64(len(b.raw)), now, bytes.NewReader(b.raw)); err != nil {
			return m, err
		}
		prog.add(int64(len(b.raw)))
	}
	for _, it := range p.items {
		if err := c.backupFile(bw, it, prog); err != nil {
			return m, err
		}
	}
	var in []backup.AppData
	for i, a := range p.apps {
		ok, err := c.backupApp(bw, a.ID, p.appFiles[i], prog)
		if err != nil {
			return m, err
		}
		if ok {
			in = append(in, a)
		}
	}
	m.Apps = in
	return m, bw.Close()
}

// backupApp copies the data of the app id, found as files, into bw;
// whether it went in. The app is ended first and held until its files are
// copied, as one being updated is (pkgOps): a running app writes them
// while they are read, and its database copied so is torn (docs/44 §6).
// The app on the screen opens again after. One that will not end, or is
// no longer installed, is left out.
func (c *Core) backupApp(bw *backup.Writer, id string, files []backupItem, prog *backupProgress) (bool, error) {
	in := false
	err := c.onLoopThen(func(done func(error)) {
		c.pkgOp(func(loop loopStep) {
			var err error
			in, err = c.backupHeld(loop, bw, id, files, prog)
			done(err)
		})
	})
	return in, err
}

// backupHeld is backupApp's package operation.
func (c *Core) backupHeld(loop loopStep, bw *backup.Writer, id string, files []backupItem, prog *backupProgress) (bool, error) {
	var a *App
	if !loop(func() {
		if a = c.appByID(id); a == nil {
			return
		}
		c.pkgs.held = a
		switch {
		case !a.running || a.ending:
		case a == c.fg:
			c.relaunchAfterSave(a)
		default:
			a.ending = true
			c.endApp(a, endUnhurried)
		}
	}) {
		return false, errStopping
	}
	if a == nil {
		c.log.Printf("backup: %s: no longer installed; its data is left out", id)
		prog.add(backupSize(files))
		return false, nil
	}
	deadline := time.Now().Add(c.saveWait() + endUnhurried.latest() + time.Second)
	for {
		running := false
		if !loop(func() { running = a.running }) {
			return false, errStopping
		}
		if !running {
			break
		}
		if time.Now().After(deadline) {
			c.log.Printf("backup: %s: still running; its data is left out", id)
			loop(func() { c.unhold(a, nil) })
			prog.add(backupSize(files))
			return false, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	now := c.backupAppFiles(id)
	if prog != nil {
		prog.total.Add(backupSize(now) - backupSize(files))
	}
	var err error
	for _, it := range now {
		if err = c.backupFile(bw, it, prog); err != nil {
			break
		}
	}
	loop(func() { c.unhold(a, nil) })
	return err == nil && len(now) > 0, err
}

// backupOpened sees each file a backup copies once it is open and its
// size taken, before it is read (tests have an app write it there).
var backupOpened = func(name string) {}

func (c *Core) backupFile(bw *backup.Writer, it backupItem, prog *backupProgress) error {
	f, err := os.Open(it.path)
	if err != nil {
		c.log.Printf("backup: %s: %v", it.name, err)
		prog.add(it.size)
		return nil
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil {
		if prog != nil {
			prog.total.Add(st.Size() - it.size)
		}
		it.size = st.Size()
	}
	backupOpened(it.name)
	r := io.MultiReader(io.LimitReader(f, it.size), zeros{})
	return bw.Add(it.name, it.size, it.at, progressReader{r, prog})
}

// zeros fill out a file that shrank while it was copied.
type zeros struct{}

func (zeros) Read(b []byte) (int, error) {
	clear(b)
	return len(b), nil
}

// backupResult is what a restore did, by kind: added, there already, and
// not taken (unreadable, too large, no room); and the apps whose data came
// back and those whose did not (not installed, not one that backs up, or
// still running); Manifest is what the backup says it holds.
type backupResult struct {
	Added, Skipped, Failed map[string]int
	Apps, AppsLeft         []string
	Manifest               backup.Manifest
}

func newBackupResult() *backupResult {
	return &backupResult{Added: map[string]int{}, Skipped: map[string]int{}, Failed: map[string]int{}}
}

// restoreApp is an app's data being restored: written into a directory
// beside its own, which takes its place once the whole backup has read
// back. A power cut before leaves it for recoverPackages to remove.
type restoreApp struct {
	id, dir string
	skip    bool
}

// backupRestore puts what the backup r holds on this phone, merging with
// what is there. Each entry is taken as it is read (the chunks are
// authenticated); the apps' data only once the whole backup has checked.
func (c *Core) backupRestore(r io.Reader, pass string, prog *backupProgress) (*backupResult, error) {
	br, err := backup.Open(r, pass)
	if err != nil {
		return nil, err
	}
	res := newBackupResult()
	res.Manifest = br.Manifest()
	apps := map[string]*restoreApp{}
	var order []*restoreApp
	defer func() {
		for _, a := range order {
			if a.dir != "" {
				_ = os.RemoveAll(a.dir)
			}
		}
	}()
	for {
		e, err := br.Next()
		if prog != nil {
			prog.done.Store(br.Consumed())
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return res, err
		}
		kind := backup.KindOf(e.Name)
		rest := strings.TrimPrefix(e.Name, kind+"/")
		switch kind {
		case backup.KindContacts:
			err = c.restoreContacts(br, e, res)
		case backup.KindMessages:
			err = c.restoreMessages(br, e, res)
		case backup.KindCalls:
			err = c.restoreCalls(br, e, res)
		case backup.KindPhotos:
			err = c.restorePhoto(br, e, rest, res)
		case backup.KindVideos, backup.KindFiles:
			err = c.restoreCopy(br, e, kind, rest, res)
		case backup.KindApps:
			id, rel, _ := strings.Cut(rest, "/")
			a := apps[id]
			if a == nil {
				a = &restoreApp{id: id}
				apps[id], order = a, append(order, a)
				err = c.restoreAppStart(a)
			}
			if err == nil && !a.skip {
				err = c.restoreAppFile(a, rel, br, e)
			}
		default:
			res.Failed[kind]++
		}
		if err != nil {
			return res, err
		}
	}
	for _, a := range order {
		switch {
		case a.skip:
			res.AppsLeft = append(res.AppsLeft, a.id)
		case c.restoreAppSwap(a) == nil:
			res.Apps = append(res.Apps, a.id)
			a.dir = ""
		default:
			res.AppsLeft = append(res.AppsLeft, a.id)
		}
	}
	return res, nil
}

func (c *Core) restoreContacts(r io.Reader, e *backup.Entry, res *backupResult) error {
	if e.Size > contacts.MaxVCardBytes {
		res.Failed[backup.KindContacts]++
		return nil
	}
	raw, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	list, bad, err := contacts.Parse(raw)
	if bad > 0 {
		res.Failed[backup.KindContacts] += bad
	}
	if err != nil {
		res.Failed[backup.KindContacts]++
		return nil
	}
	keys := make([][]ui.SpeedDial, len(list))
	for i, x := range list {
		keys[i] = x.SpeedDials
	}
	list = contacts.Prepare(list, ime.Pinyin, nil)
	return c.onLoop(func() error {
		got, _, err := c.contactBook().ImportMerging(list, c.readOnlyBook)
		if err != nil {
			return err
		}
		changed, dialled := false, false
		for i, g := range got {
			switch g.Outcome {
			case contacts.Added, contacts.Merged:
				res.Added[backup.KindContacts]++
				changed = true
			case contacts.Same:
				res.Skipped[backup.KindContacts]++
			default:
				res.Failed[backup.KindContacts]++
			}
			if g.ID != "" && i < len(keys) && c.restoreSpeedDials(g.ID, keys[i]) {
				dialled = true
			}
		}
		if changed {
			c.contactsChanged()
		}
		if dialled {
			c.speedDialsChanged(nil)
		}
		return nil
	})
}

// readJSON decodes an entry of at most backupJSONBytes into v; false when
// it does not.
func readJSON(r io.Reader, e *backup.Entry, v any) bool {
	return e.Size <= backupJSONBytes && json.NewDecoder(r).Decode(v) == nil
}

// counted adds ids to res for kind: an empty one is a message or call the
// service left out (there already, or malformed).
func (res *backupResult) counted(kind string, ids []string) {
	for _, id := range ids {
		if id != "" {
			res.Added[kind]++
		} else {
			res.Skipped[kind]++
		}
	}
}

func (c *Core) restoreMessages(r io.Reader, e *backup.Entry, res *backupResult) error {
	var list []ui.SMS
	if !readJSON(r, e, &list) {
		res.Failed[backup.KindMessages]++
		return nil
	}
	for i := 0; i < len(list); i += backupBatch {
		part := list[i:min(i+backupBatch, len(list))]
		var got svc.SMSImportRes
		if err := c.smsRPC(svc.SMSImport, svc.SMSImportArgs{Messages: part}, &got); err != nil {
			c.log.Printf("restore: messages: %v", err)
			res.Failed[backup.KindMessages] += len(part)
			continue
		}
		res.counted(backup.KindMessages, got.IDs)
	}
	return nil
}

func (c *Core) restoreCalls(r io.Reader, e *backup.Entry, res *backupResult) error {
	var list []ui.TelLogEntry
	if !readJSON(r, e, &list) {
		res.Failed[backup.KindCalls]++
		return nil
	}
	for i := 0; i < len(list); i += backupBatch {
		part := list[i:min(i+backupBatch, len(list))]
		var got struct {
			IDs []string `json:"ids"`
		}
		if err := c.telRPC(svc.TelLogImport, map[string]any{"entries": part}, &got); err != nil {
			c.log.Printf("restore: calls: %v", err)
			res.Failed[backup.KindCalls] += len(part)
			continue
		}
		res.counted(backup.KindCalls, got.IDs)
	}
	return nil
}

// restoreStem is the library name of an entry name's last part.
func restoreStem(rest string) string {
	return strings.TrimSuffix(rest, path.Ext(rest))
}

func (c *Core) restorePhoto(r io.Reader, e *backup.Entry, rest string, res *backupResult) error {
	if e.Size > maxAlbumBytes || c.media == nil {
		res.Failed[backup.KindPhotos]++
		return nil
	}
	raw, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	name := restoreStem(rest)
	return c.onLoop(func() error {
		switch {
		case c.hasMedia(name, e):
			res.Skipped[backup.KindPhotos]++
		default:
			if err := c.storageRoom(uint64(len(raw))); err != nil {
				return err
			}
			if _, err := c.media.add(raw, name, e.ModTime); err != nil {
				c.log.Printf("restore: %s: %v", e.Name, err)
				res.Failed[backup.KindPhotos]++
				return nil
			}
			res.Added[backup.KindPhotos]++
		}
		return nil
	})
}

// hasMedia: the library has an item of name, with e's size and time.
func (c *Core) hasMedia(name string, e *backup.Entry) bool {
	for _, it := range c.media.items {
		if it.Name == name && it.Size == e.Size && it.At == e.ModTime.Unix() {
			return true
		}
	}
	return false
}

// restoreCopy brings a video into the library or a file into Files: copied
// to the disk beside the library off the loop (openMedia removes a copy a
// power cut leaves), then moved in. One that would take the room the
// system keeps ends the restore.
func (c *Core) restoreCopy(r io.Reader, e *backup.Entry, kind, rest string, res *backupResult) error {
	ext := strings.TrimPrefix(path.Ext(rest), ".")
	if c.media == nil || (kind == backup.KindFiles && c.files == nil) || (kind == backup.KindVideos && ext != "webm" && ext != "mp4") {
		res.Failed[kind]++
		return nil
	}
	var dir string
	there := false
	room := c.onLoop(func() error {
		dir = c.media.dir
		if kind == backup.KindVideos {
			there = c.hasMedia(restoreStem(rest), e)
		} else {
			for _, f := range c.files.Items {
				there = there || (f.Name == rest && f.Size == e.Size)
			}
		}
		if there {
			return nil
		}
		return c.storageRoom(uint64(e.Size))
	})
	if there {
		res.Skipped[kind]++
		return nil
	}
	if room != nil {
		return room
	}
	tmp, n, err := copyToLibrary(dir, r)
	if err != nil {
		return err
	}
	return c.onLoop(func() error {
		var err error
		if kind == backup.KindVideos {
			if _, err = c.media.adoptVideo(tmp, restoreStem(rest), ext, n, e.ModTime); err == nil {
				c.probeVideos()
			}
		} else if _, err = c.files.addPath(c.files.freeName(rest), tmp, "", e.ModTime); err != nil {
			_ = os.Remove(tmp)
		}
		if err != nil {
			c.log.Printf("restore: %s: %v", e.Name, err)
			res.Failed[kind]++
			return nil
		}
		res.Added[kind]++
		return nil
	})
}

// restoreAppStart begins restoring a's data, or skips it: an app not
// installed, or not one whose data a backup holds, gets none.
func (c *Core) restoreAppStart(a *restoreApp) error {
	_ = c.onLoop(func() error {
		t := c.appByID(a.id)
		a.skip = t == nil || !t.M.Backup || !appIDPattern.MatchString(a.id)
		return nil
	})
	if a.skip {
		return nil
	}
	a.dir = filepath.Join(c.cfg.StateDir, "apps", fmt.Sprintf("%s.gone-%d", a.id, time.Now().UnixNano()))
	return os.MkdirAll(a.dir, 0o700)
}

// restoreAppFile writes one file of a's data. One that does not go in (a
// file where a directory was named) leaves a's data out; one that would
// take the room the system keeps ends the restore.
func (c *Core) restoreAppFile(a *restoreApp, rel string, r io.Reader, e *backup.Entry) error {
	if err := c.onLoop(func() error { return c.storageRoom(uint64(e.Size)) }); err != nil {
		return err
	}
	file := filepath.Join(a.dir, filepath.FromSlash(rel))
	err := os.MkdirAll(filepath.Dir(file), 0o700)
	var f *os.File
	if err == nil && rel != "" {
		f, err = os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	} else if err == nil {
		err = errors.New("no file name")
	}
	if err == nil {
		_, err = io.Copy(f, r)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if err == nil {
		err = os.Chtimes(file, e.ModTime, e.ModTime)
	}
	if err != nil {
		c.log.Printf("restore: %s: %v; its data is left out", e.Name, err)
		a.skip = true
	}
	return nil
}

// restoreAppSwap puts a's restored data in place of its own: the app ended
// first, the directories exchanged in one step, the data it had removed.
func (c *Core) restoreAppSwap(a *restoreApp) error {
	data := filepath.Join(c.cfg.StateDir, "apps", a.id)
	if err := syncTree(a.dir); err != nil {
		c.log.Printf("restore: %s: %v", a.id, err)
		return err
	}
	deadline := time.Now().Add(endUnhurried.latest() + time.Second)
	for {
		running, old := false, ""
		err := c.onLoop(func() error {
			t := c.appByID(a.id)
			if t == nil {
				return errors.New("no longer installed")
			}
			if running = t.running; running {
				c.endApp(t, endUnhurried)
				return nil
			}
			if c.Sandboxed() {
				uid, err := c.appUID(a.id)
				if err == nil {
					err = backupOwn(a.dir, int(uid))
				}
				if err == nil {
					err = c.ownDataDir(a.dir, uid)
				}
				if err != nil {
					return err
				}
			}
			var err error
			old, err = backupSwap(a.dir, data)
			return err
		})
		switch {
		case err != nil:
			c.log.Printf("restore: %s: %v", a.id, err)
			return err
		case !running:
			statefile.SyncDir(filepath.Dir(data))
			if old != "" {
				_ = os.RemoveAll(old)
			}
			return nil
		case time.Now().After(deadline):
			c.log.Printf("restore: %s: still running", a.id)
			return errors.New("still running")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// backupSwap puts dir in data's place; what data held is then at old, to
// be removed. A file system that cannot exchange the two in one step has
// data moved aside first: a power cut between leaves the app no data.
func backupSwap(dir, data string) (old string, err error) {
	err = unix.Renameat2(unix.AT_FDCWD, dir, unix.AT_FDCWD, data, unix.RENAME_EXCHANGE)
	switch {
	case err == nil:
		return dir, nil
	case errors.Is(err, unix.ENOENT):
		return "", os.Rename(dir, data)
	case errors.Is(err, unix.EINVAL):
		old = fmt.Sprintf("%s.gone-%d", data, time.Now().UnixNano())
		if err := os.Rename(data, old); err != nil {
			return "", err
		}
		return old, os.Rename(dir, data)
	}
	return "", err
}

// backupOwn gives what is in dir to uid.
func backupOwn(dir string, uid int) error {
	return filepath.WalkDir(dir, func(file string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(file, uid, uid)
	})
}
