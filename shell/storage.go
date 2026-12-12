package shell

import (
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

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
// to walk.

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
}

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

// storageInfo is settings.get's storage, for Settings › My device ›
// Storage: the data partition read now, its level, and the last data
// check that repaired files or could not repair it.
type storageInfo struct {
	Free      uint64         `json:"free"`
	Total     uint64         `json:"total"`
	Level     int            `json:"level"`
	DataCheck *dataCheckInfo `json:"data_check,omitempty"`
}

func (c *Core) storageView() storageInfo {
	v := storageInfo{Level: c.storage.level, DataCheck: c.dataCheckView()}
	if c.cfg.StateDir != "" {
		v.Free, v.Total = c.storageRead()
	}
	return v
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
			if c.storage.gen == gen {
				c.storageNotify(use)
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
	}
	return tr.T("System")
}

// storageUse counts what each kind of data under root takes, the most
// first; unreadable entries are left out.
func storageUse(root string) []storageShare {
	sums := map[string]uint64{}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || p == root {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		top, rest, _ := strings.Cut(filepath.ToSlash(rel), "/")
		if rest == "" {
			top = ""
		}
		sums[storageKind(top)] += uint64(info.Size())
		return nil
	})
	var out []storageShare
	for k, n := range sums {
		if n > 0 {
			out = append(out, storageShare{k, n})
		}
	}
	slices.SortFunc(out, func(a, b storageShare) int {
		if a.bytes != b.bytes {
			if a.bytes > b.bytes {
				return -1
			}
			return 1
		}
		return strings.Compare(a.kind, b.kind)
	})
	return out
}
