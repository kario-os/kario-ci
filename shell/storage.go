package shell

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/kario-os/kario/jsrt"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/ui"
)

// The storage monitor (Android's DeviceStorageMonitorService): every
// storageEvery the shell reads how much of the data partition (the state
// directory's file system, where every service and app keeps its data) is
// free. Below storageLow it notifies, in Settings' name, how much is left
// and what uses the most; below storageFull it says so again, naming what
// is refused until space is freed. The notice goes, without a reboot, once
// the free space is back above the level plus a quarter of it (so a
// partition hovering at the line does not notify again and again); one the
// user cleared stays away until the next level is reached. What uses the
// space is counted off the main loop: a large photo library takes a while
// to walk. While the level is low or full the status bar carries a mark;
// an app whose write failed for want of space says so (storage.full) and
// the system tells the user, in its words and with the way to Settings ›
// Storage, where the caches can be cleaned up. The pictures of multimedia
// messages that did not fit are tried again once the partition is no
// longer full (mmsRoomAgain).

const (
	storageEvery      = 30 * time.Second
	storageLowPercent = 5
	storageLowMax     = 500 << 20
	storageFullBytes  = 50 << 20
	// storageSimTotal: the partition the selftest's storage-free stands in.
	storageSimTotal = 16 << 30
)

// Storage levels, worst last.
const (
	storageOK = iota
	storageLow
	storageFull
)

type storageState struct {
	checked time.Time
	level   int
	// free, total: the last reading, in bytes.
	free, total uint64
	// gen counts the level changes, so a count of the use started for an
	// earlier level is not notified.
	gen int
	// simFree, simTotal stand in for the partition's reading while simTotal
	// is not 0 (the selftest's storage-free).
	simFree, simTotal uint64
	// use, apps, useAt: Settings' last count of what takes the space, by
	// kind and by app; useWait the answers waiting for the count running.
	use     []storageShare
	apps    []storageApp
	useAt   time.Time
	useWait []func(error)
	// cleanWait: the answers waiting for the clean-up of the caches
	// running; cleaned, what the last one freed (nil before one).
	cleanWait []func(error)
	cleaned   *uint64
	// told: when each app's storage.full last raised the dialog.
	told map[string]time.Time
}

// storageUseFresh: a count this recent answers Settings again without
// walking the partition.
const storageUseFresh = time.Minute

// storageTellEvery: an app's storage.full raises the system's dialog at
// most this often; in between it gets the sentence only.
const storageTellEvery = time.Minute

// storageStatfs reads a file system's free (to unprivileged users) and
// total bytes.
var storageStatfs = func(dir string) (free, total uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, 0, err
	}
	return st.Bavail * uint64(st.Bsize), st.Blocks * uint64(st.Bsize), nil
}

// storageLevels are the low and the full level of a partition of total
// bytes.
func storageLevels(total uint64) (low, full uint64) {
	low = min(total*storageLowPercent/100, storageLowMax)
	return low, min(storageFullBytes, low/2)
}

// storageLevelOf is the level free bytes of total are at, from the level
// before: a level is left only with a quarter of it more free.
func storageLevelOf(free, total uint64, before int) int {
	low, full := storageLevels(total)
	switch {
	case free < full || before == storageFull && free < full+full/4:
		return storageFull
	case free < low || before >= storageLow && free < low+low/4:
		return storageLow
	}
	return storageOK
}

// SimulateStorage makes the data partition read free of total bytes until
// total is 0 again, and checks it now.
func (c *Core) SimulateStorage(free, total uint64) {
	c.storage.simFree, c.storage.simTotal = free, total
	c.storage.checked = time.Time{}
	c.checkStorage()
}

// StorageLevel: 0 with space enough, 1 low, 2 full.
func (c *Core) StorageLevel() int { return c.storage.level }

// storageFullMark is the text status bar's mark of the data partition
// running low or full.
const storageFullMark = "💾"

// storageMark is the status bar's mark of the data partition: "low" or
// "full" while it is, "" with space enough.
func (c *Core) storageMark() string {
	switch c.storage.level {
	case storageLow:
		return "low"
	case storageFull:
		return "full"
	}
	return ""
}

// storageInfo is settings.get's storage, for Settings › My device ›
// Storage: the data partition read now, its level, the last data check
// that repaired files or could not repair it, the last count of what
// takes the space (storage_count), the most first, by kind and by
// installed app, and what the last clean-up of the caches freed.
type storageInfo struct {
	Free      uint64             `json:"free"`
	Total     uint64             `json:"total"`
	Level     int                `json:"level"`
	DataCheck *dataCheckInfo     `json:"data_check,omitempty"`
	Use       []storageShareView `json:"use,omitempty"`
	Apps      []storageAppView   `json:"apps,omitempty"`
	UseAt     *time.Time         `json:"use_at,omitempty"`
	Cleaned   *uint64            `json:"cleaned,omitempty"`
}

// storageAppView is an installed app's package and data, its caches
// among them, with its name in the user's language.
type storageAppView struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Bytes uint64 `json:"bytes"`
	Cache uint64 `json:"cache,omitempty"`
}

// storageShareView is a kind of data (storageKind) with its name in the
// user's language.
type storageShareView struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Bytes uint64 `json:"bytes"`
}

func (c *Core) storageView() storageInfo {
	v := storageInfo{Level: c.storage.level, DataCheck: c.dataCheckView()}
	if c.cfg.StateDir != "" {
		v.Free, v.Total = c.storageRead()
	}
	if at := c.storage.useAt; !at.IsZero() {
		v.UseAt = &at
		v.Use = []storageShareView{}
		for _, u := range c.storage.use {
			v.Use = append(v.Use, storageShareView{u.kind, storageKindName(u.kind), u.bytes})
		}
		for _, u := range c.storage.apps {
			if a := c.appByID(u.id); a != nil {
				v.Apps = append(v.Apps, storageAppView{u.id, a.M.Name, u.bytes, u.cache})
			}
		}
	}
	v.Cleaned = c.storage.cleaned
	return v
}

// storageSetting is settings.set's storage_count: done once what takes
// the space is counted, off the main loop; a count a minute old answers
// at once, and requests while one runs wait for it. storage_clean is
// storageClean.
func (c *Core) storageSetting(args ui.SettingArgs, done func(error)) bool {
	if args.Key == ui.SettingStorageClean {
		c.storageClean(done)
		return true
	}
	if args.Key != ui.SettingStorageCount {
		return false
	}
	st := &c.storage
	if c.cfg.StateDir == "" || !st.useAt.IsZero() && time.Since(st.useAt) < storageUseFresh {
		done(nil)
		return true
	}
	st.useWait = append(st.useWait, done)
	if len(st.useWait) > 1 {
		return true
	}
	root := c.cfg.StateDir
	go func() {
		use := storageUse(root)
		c.ev <- func() {
			wait := st.useWait
			st.use, st.apps, st.useAt, st.useWait = use.kinds, use.apps, time.Now(), nil
			for _, f := range wait {
				f(nil)
			}
		}
	}()
	return true
}

// storageClean is settings.set's storage_clean: the caches go
// (storageCleanCaches) and the partition is counted again, off the main
// loop; then it is read at once, so the notice and the status bar's mark
// go with the space freed and the pictures of multimedia messages that
// did not fit are tried again, and done runs. Requests while one runs
// wait for it.
func (c *Core) storageClean(done func(error)) {
	st := &c.storage
	if c.cfg.StateDir == "" {
		done(nil)
		return
	}
	st.cleanWait = append(st.cleanWait, done)
	if len(st.cleanWait) > 1 {
		return
	}
	root, webBusy := c.cfg.StateDir, map[string]bool{}
	for id, p := range c.webprocs {
		if p != nil && !p.ended {
			webBusy[id] = true
		}
	}
	go func() {
		freed := storageCleanCaches(root, webBusy)
		use := storageUse(root)
		c.ev <- func() {
			wait := st.cleanWait
			st.use, st.apps, st.useAt, st.cleaned, st.cleanWait = use.kinds, use.apps, time.Now(), &freed, nil
			c.log.Printf("storage: caches cleaned up, %d KB freed", freed>>10)
			st.checked = time.Time{}
			c.checkStorage()
			c.mmsRoomAgain()
			for _, f := range wait {
				f(nil)
			}
		}
	}()
}

// storageCleanCaches deletes under root what apps and the system make
// again when needed, and says how many bytes it freed: the entries of
// each app's kario.cache (its index stays, which a running app holds
// open: an entry gone is a miss there, whose get drops its row), the
// web cache of each app without a web process running (its
// next one makes the directory again) and the thumbnails (a video's
// still is asked of mediad again when its tile is shown: askStill). An
// app's data directory is its own to change while this runs: its files
// are reached through an os.Root, never through a link it put there.
func storageCleanCaches(root string, webBusy map[string]bool) uint64 {
	var freed uint64
	apps, _ := os.ReadDir(filepath.Join(root, "apps"))
	for _, a := range apps {
		if !a.IsDir() {
			continue
		}
		data, err := os.OpenRoot(filepath.Join(root, "apps", a.Name()))
		if err != nil {
			continue
		}
		if d, err := data.Open(jsrt.CacheDir); err == nil {
			names, _ := d.Readdirnames(-1)
			d.Close()
			for _, n := range names {
				p := jsrt.CacheDir + "/" + n
				if info, err := data.Lstat(p); err == nil && info.Mode().IsRegular() && storageEntry(n) && data.Remove(p) == nil {
					freed += uint64(info.Size())
				}
			}
		}
		data.Close()
	}
	webs, _ := os.ReadDir(filepath.Join(root, "web"))
	for _, w := range webs {
		if dir := filepath.Join(root, "web", w.Name(), "cache"); w.IsDir() && !webBusy[w.Name()] {
			n := storageTreeSize(dir)
			if os.RemoveAll(dir) == nil {
				freed += n
			}
		}
	}
	thumbs := filepath.Join(root, "media", "thumbs")
	ents, _ := os.ReadDir(thumbs)
	for _, e := range ents {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() && os.Remove(filepath.Join(thumbs, e.Name())) == nil {
			freed += uint64(info.Size())
		}
	}
	return freed
}

// storageEntry: name is a kario.cache entry's file, a number (a put under
// way writes number.part, which stays).
func storageEntry(name string) bool {
	return name != "" && strings.Trim(name, "0123456789") == ""
}

// storageTreeSize is the bytes the regular files under dir take.
func storageTreeSize(dir string) uint64 {
	var n uint64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				n += uint64(info.Size())
			}
		}
		return nil
	})
	return n
}

// storageFull is storage.full: an app's write failed for want of space.
// The partition is read now, not at the next check, so the status bar's
// mark and the notice follow at once. While it is low or full the app in
// front gets the system's dialog, at most every storageTellEvery and over
// no other, whose Manage storage opens Settings › Storage; the answer
// has the same in a sentence for the app's own page. With space enough
// again the sentence says to try again.
func (c *Core) storageFull(a *App, reply func(any, error)) {
	c.storage.checked = time.Time{}
	c.checkStorage()
	free, total := c.storageRead()
	if total == 0 {
		reply(ui.StorageFullRes{Text: tr.T("Storage full. Free some space in Settings › My device › Storage and try again.")}, nil)
		return
	}
	if c.storage.level == storageOK {
		reply(ui.StorageFullRes{Text: tr.T("There is room again (%s free): try again.", sizeText(free))}, nil)
		return
	}
	res := ui.StorageFullRes{Text: tr.T("Storage full: only %s free of %s. Free some space in Settings › My device › Storage and try again.", sizeText(free), sizeText(total))}
	now := time.Now()
	if a == c.fg && !c.screen.off && !c.Locked() && len(c.overlays) == 0 && now.Sub(c.storage.told[a.M.ID]) >= storageTellEvery {
		if c.storage.told == nil {
			c.storage.told = map[string]time.Time{}
		}
		c.storage.told[a.M.ID] = now
		c.log.Printf("%s: a write failed for want of space: the storage dialog", a.M.ID)
		c.pushOverlay(&confirmOverlay{
			text: tr.T("Storage full\n“%s” could not save: only %s free of %s. Delete photos, files or apps you no longer need, or clean up the caches.",
				a.M.Name, sizeText(free), sizeText(total)),
			yes: tr.T("Manage storage"), no: tr.T("Close"), onYes: c.openStorage})
		res.Shown = true
	}
	reply(res, nil)
}

// openStorage opens Settings › My device › Storage, as the storage notice
// does.
func (c *Core) openStorage() {
	s := c.appByID(healthApp)
	if s == nil {
		return
	}
	c.Launch(s, "")
	c.deliver(s, ui.Msg{T: ui.MsgNotifAction, Value: ui.NotifStorage, Action: ui.ActionOpen})
}

func (c *Core) checkStorage() {
	now := time.Now()
	if now.Sub(c.storage.checked) < storageEvery || c.cfg.StateDir == "" {
		return
	}
	c.storage.checked = now
	free, total := c.storageRead()
	if total == 0 {
		return
	}
	c.storage.free, c.storage.total = free, total
	level := storageLevelOf(free, total, c.storage.level)
	if level == c.storage.level {
		return
	}
	before := c.storage.level
	c.storage.level = level
	c.storage.gen++
	c.log.Printf("storage: %d of %d MB free: level %d (was %d)", free>>20, total>>20, level, before)
	if level < before {
		c.mmsRoomAgain()
	}
	if level == storageOK {
		if s := c.appByID(healthApp); s != nil && c.locDropNotif(s, ui.NotifStorage) {
			c.updateLight()
			if c.sys != nil {
				c.refreshSystemTop()
			}
		}
		return
	}
	gen, root := c.storage.gen, c.cfg.StateDir
	go func() {
		use := storageUse(root)
		c.ev <- func() {
			c.storage.use, c.storage.apps, c.storage.useAt = use.kinds, use.apps, time.Now()
			if c.storage.gen == gen {
				c.storageNotify(use.kinds)
			}
		}
	}()
}

// storageRead is the data partition's free and total bytes, the simulated
// ones while there are; total 0 when they cannot be read.
func (c *Core) storageRead() (free, total uint64) {
	if c.storage.simTotal != 0 {
		return c.storage.simFree, c.storage.simTotal
	}
	free, total, err := storageStatfs(c.cfg.StateDir)
	if err != nil {
		return 0, 0
	}
	return free, total
}

// storageRoom: need bytes fit on the data partition with the full level
// left for the system's own state; else why not, in the user's language.
func (c *Core) storageRoom(need uint64) error {
	free, total := c.storageRead()
	_, keep := storageLevels(total)
	if total == 0 || free >= need+keep {
		return nil
	}
	return errors.New(tr.T("Not enough storage: %s free, about %s needed. Free some space and try again.", sizeText(free), sizeText(need+keep)))
}

// storageNoSpace: err is a write the partition refused for want of space
// (ENOSPC, or EDQUOT under a quota), also when only its text says so, as
// sdk.StorageFull reads a capability's error.
func storageNoSpace(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return true
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, syscall.ENOSPC.Error()) || strings.Contains(s, syscall.EDQUOT.Error())
}

// storageWriteErr is err, or for a write the full disk refused why need
// bytes do not fit.
func (c *Core) storageWriteErr(err error, need uint64) error {
	if errors.Is(err, syscall.ENOSPC) {
		if why := c.storageRoom(need); why != nil {
			return why
		}
	}
	return err
}

// unpackedSize is the bytes a package's files take installed.
func unpackedSize(p *pkg.Package) uint64 {
	var n uint64
	for _, b := range p.Data {
		n += uint64(len(b))
	}
	return n
}

// storageNotify tells the user, in Settings' name, of the space left and
// what uses the most of it.
func (c *Core) storageNotify(use []storageShare) {
	s := c.appByID(healthApp)
	if s == nil {
		return
	}
	var top []string
	for _, u := range use[:min(len(use), 3)] {
		top = append(top, storageKindName(u.kind)+" "+sizeText(u.bytes))
	}
	most := ""
	if len(top) > 0 {
		most = " " + tr.T("Using the most: %s.", strings.Join(top, tr.T(", ")))
	}
	free, total := sizeText(c.storage.free), sizeText(c.storage.total)
	n := ui.Notification{ID: ui.NotifStorage, Title: tr.T("Storage running out"),
		Body: tr.T("%s free of %s. Delete photos, files or apps you no longer need.", free, total) + most}
	if c.storage.level == storageFull {
		n.Title = tr.T("Storage full")
		n.Body = tr.T("Only %s free of %s: new photos, messages and app data may not be saved, and apps are not installed until you free space.", free, total) + most
	}
	c.addNotif(s, n)
}

// A storageShare is the bytes one kind of data takes.
type storageShare struct {
	kind  string
	bytes uint64
}

// A storageApp is the bytes an app's package and data take (its
// directories under apps, packages and web), its caches among them.
type storageApp struct {
	id           string
	bytes, cache uint64
}

// A storageCount is what the data partition holds by kind and by app,
// the most first.
type storageCount struct {
	kinds []storageShare
	apps  []storageApp
}

// storageOf is the kind of the file at rel (slash-separated, under the
// state directory) and the app it is of, "" for none: what apps and the
// system make again when needed (storageCleanCaches) is the caches',
// the rest goes by its top directory (storageKind).
func storageOf(rel string) (kind, app string) {
	parts := strings.SplitN(rel, "/", 4)
	if len(parts) == 1 {
		return storageKind(""), ""
	}
	top := parts[0]
	cache := top == "media" && parts[1] == "thumbs" && len(parts) > 2
	if len(parts) > 2 && (top == "apps" || top == "packages" || top == "web") {
		app = parts[1]
		cache = len(parts) > 3 && (top == "apps" && parts[2] == jsrt.CacheDir || top == "web" && parts[2] == "cache")
	}
	if cache {
		return "caches", app
	}
	return storageKind(top), app
}

// storageKind is the kind of data a top directory of the state directory
// holds: the shell's and the services' own state is the system's.
func storageKind(dir string) string {
	switch dir {
	case "apps", "packages", "web", "devstore", "mpstore":
		return "apps"
	case "media":
		return "media"
	case "files", "outside":
		return "files"
	case "smsd":
		return "messages"
	}
	return "system"
}

func storageKindName(kind string) string {
	switch kind {
	case "apps":
		return tr.T("Apps and their data")
	case "media":
		return tr.T("Photos, videos and music")
	case "files":
		return tr.T("Files")
	case "messages":
		return tr.T("Messages")
	case "caches":
		return tr.T("Caches")
	}
	return tr.T("System")
}

// storageUse counts what each kind of data under root takes, and each
// app, the most first; unreadable entries are left out.
func storageUse(root string) storageCount {
	sums, apps := map[string]uint64{}, map[string]*storageApp{}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || p == root {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		kind, app := storageOf(filepath.ToSlash(rel))
		n := uint64(info.Size())
		sums[kind] += n
		if app != "" {
			u := apps[app]
			if u == nil {
				u = &storageApp{id: app}
				apps[app] = u
			}
			u.bytes += n
			if kind == "caches" {
				u.cache += n
			}
		}
		return nil
	})
	var out storageCount
	for k, n := range sums {
		if n > 0 {
			out.kinds = append(out.kinds, storageShare{k, n})
		}
	}
	for _, u := range apps {
		if u.bytes > 0 {
			out.apps = append(out.apps, *u)
		}
	}
	most := func(a, b uint64, x, y string) int {
		if a != b {
			if a > b {
				return -1
			}
			return 1
		}
		return strings.Compare(x, y)
	}
	slices.SortFunc(out.kinds, func(a, b storageShare) int { return most(a.bytes, b.bytes, a.kind, b.kind) })
	slices.SortFunc(out.apps, func(a, b storageApp) int { return most(a.bytes, b.bytes, a.id, b.id) })
	return out
}
