package shell

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kario-os/kario/adscan"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// Installing apps (R13): a signed package (fw/pkg) from the store app is
// checked, shown to the user with its permissions in a system dialog, and
// unpacked under StateDir/packages/<id>. Installed apps are never system
// apps: they cannot hold system-only permissions or preset grants, run only
// their own code, and cannot take the id of an app in the system image.

// systemOnly permissions are honoured only for apps in the system image.
var systemOnly = map[string]bool{ui.PermSystem: true, ui.PermInstall: true}

var appIDPattern = ui.AppIDPattern

// installRecord sits next to an installed package. Seq is the app's place
// among the installed apps: given at its first install, after every app
// installed then, and kept by its updates (0: installed before there was
// one). AdsAccepted is what the scan for advertising and tracking found in
// this version that the user accepted: saw in the install dialog and
// installed all the same, or had accepted with the version an update
// installed without asking replaced (autoUpdate). None for a version
// installed from the computer or before there was a record of it.
type installRecord struct {
	Developer   string    `json:"developer"`
	DevPub      string    `json:"dev_pub"`
	Store       string    `json:"store"`
	Version     string    `json:"version"`
	At          time.Time `json:"installed_at"`
	Seq         int       `json:"seq,omitempty"`
	AdsAccepted adsFound  `json:"ads_accepted,omitzero"`
}

const installRecordFile = ".install.json"

// installedOrder is where the installed apps begin in the apps' order,
// after the system image's: an installed app's own order counts for
// nothing, or any app could put itself first in the card order nfcd keeps
// (nfcPolicy), the share sheet and the intent chooser. They follow one
// another by their records' Seq.
const installedOrder = 1 << 30

// placeApp gives m its place in the apps' order: the product profile's,
// else for an installed app the one its install took.
func (c *Core) placeApp(m *Manifest) {
	switch o, ok := c.profile.AppOrder[m.ID]; {
	case ok:
		m.Order = o
	case m.installed:
		m.Order = installedOrder + readInstallRecord(m.dir).Seq
	}
}

// installSeq is the Seq of an install replacing old (nil: a first one).
func (c *Core) installSeq(old *App) int {
	if old != nil {
		return readInstallRecord(old.M.dir).Seq
	}
	seq := 0
	for _, a := range c.apps {
		if a.M.installed {
			seq = max(seq, readInstallRecord(a.M.dir).Seq)
		}
	}
	return seq + 1
}

func (c *Core) packagesDir() string { return filepath.Join(c.cfg.StateDir, "packages") }

// packagesMode is packages/'s: an installed app's process, under its own
// uid, goes through it to its code.
const packagesMode = 0o755

// openPackages gives packages/ packagesMode where others cannot go through
// it: on a board whose data is encrypted phone-datakeys makes it at boot,
// before the first install, root's alone as every listed directory it
// finds missing (datacrypt.Apply), and no installed app would start. A
// packages/ not there stays so.
func (c *Core) openPackages() {
	dir := c.packagesDir()
	st, err := os.Stat(dir)
	if err != nil || st.Mode().Perm()&0o001 != 0 {
		return
	}
	if err := os.Chmod(dir, packagesMode); err != nil {
		c.log.Printf("packages: its mode %o not made %o: %v", st.Mode().Perm(), packagesMode, err)
		return
	}
	c.log.Printf("packages: its mode %o made %o, for the installed apps to reach their code", st.Mode().Perm(), packagesMode)
}

// storeRoots are the stores whose developer certificates the device trusts:
// the image's (share/phone/trust), the ones provisioned at the factory
// (StateDir/factory/stores) and, in developer mode, StateDir/trust; a
// store's keys in several of them add up. A locked StateDir/trust
// (statefile.ErrLocked) adds none, as one missing.
func (c *Core) storeRoots() pkg.Roots {
	dirs := []string{filepath.Join(filepath.Dir(c.cfg.AppsDir), "trust"), filepath.Join(c.cfg.StateDir, "factory", "stores")}
	if c.settings.DeveloperMode {
		trust := filepath.Join(c.cfg.StateDir, "trust")
		if statefile.DirCrypt(trust) == statefile.Locked {
			c.log.Printf("trust: %s is locked; no development store is trusted", trust)
		} else {
			dirs = append(dirs, trust)
		}
	}
	return pkg.LoadRoots(dirs...)
}

// verifyInstalled checks an installed app's files against its signature
// before its first start after boot (and after developer mode changed): a
// file changed or planted since installation, or a store no longer trusted,
// keeps it from running.
func (c *Core) verifyInstalled(a *App) error {
	if lost := c.loadRevocations().lost; lost != nil && a.M.installed {
		c.log.Printf("%s: not started: the list of apps the store took down: %v", a.M.ID, lost)
		return errors.New(tr.T("The store's list of apps taken down was lost: open the Store to fetch it again"))
	}
	if rv, ok := c.revokedApp(a); ok {
		c.log.Printf("%s: not started: taken down by the store: %s", a.M.ID, rv.Reason)
		return errors.New(tr.T("Taken down by the store: %s", rv.Reason))
	}
	if err := platformRefused(a.M); err != nil && a.M.installed {
		c.log.Printf("%s: not started: needs platform level %d and capabilities %v, this system is %d", a.M.ID, a.M.MinPlatform, a.M.Capabilities, ui.PlatformLevel)
		return err
	}
	if err := c.licensed(a.M); err != nil {
		c.log.Printf("%s: not started: %v", a.M.ID, err)
		return err
	}
	if !a.M.installed || a.verified {
		return nil
	}
	err := pkg.VerifyDirFor(a.M.dir, pkg.HostArch(), c.storeRoots(), installRecordFile)
	switch {
	case errors.Is(err, pkg.ErrUntrustedStore):
		c.log.Printf("%s: not started: %v", a.M.ID, err)
		return errors.New(tr.T("Turn on developer mode first"))
	case err != nil:
		c.log.Printf("%s: not started: installed files fail verification: %v", a.M.ID, err)
		return errors.New(tr.T("The package failed verification"))
	}
	a.verified = true
	return nil
}

// platformRefused: the app needs a newer platform than this system's, or a
// capability version this system does not serve (22-developer-api.md
// §2.2, §2.3). An installed one stays so after the system went back to an
// older slot or stopped serving a version, but does not start.
func platformRefused(m *Manifest) error {
	if m.MinPlatform > ui.PlatformLevel {
		return errors.New(tr.T("“%s” needs a newer system (platform level %d; this phone has %d)", m.Name, m.MinPlatform, ui.PlatformLevel))
	}
	for _, c := range m.Capabilities {
		if _, err := ui.ResolveCap(c); err != nil {
			return errors.New(tr.T("“%s” needs %s, which this phone does not have (platform level %d)", m.Name, c, ui.PlatformLevel))
		}
	}
	return nil
}

// knownPerms are the permissions a package may declare.
func knownPerms() map[string]bool {
	out := map[string]bool{ui.PermVoIP: true, ui.PermNet: true, ui.PermNotify: true}
	for _, ps := range capPerms {
		for _, p := range ps {
			out[p] = true
		}
	}
	for p := range ui.RuntimePerms {
		out[p] = true
	}
	return out
}

// checkPackage applies the installer's policy to a verified package.
func (c *Core) checkPackage(p *pkg.Package) (*Manifest, error) {
	m := &Manifest{}
	if err := json.Unmarshal(p.Manifest, m); err != nil {
		return nil, err
	}
	if err := ui.CheckAppID(m.ID); err != nil {
		return nil, err
	}
	switch {
	case m.Name == "" || m.Exec == "" && m.Runtime == "":
		return nil, errors.New("the manifest needs a name and exec")
	case !i18n.OneLine(m.Name):
		return nil, errors.New("the app's name is one line of text")
	case len(m.Granted) > 0:
		return nil, errors.New(`"granted" is for the system image only`)
	case m.MinPlatform < 0:
		return nil, fmt.Errorf("min_platform %d is not a platform level", m.MinPlatform)
	}
	if err := platformRefused(m); err != nil {
		return nil, err
	}
	if err := ui.CheckIntents(m.Intents); err != nil {
		return nil, err
	}
	if err := pkg.CheckLinks(m.Links); err != nil {
		return nil, err
	}
	if err := ui.CheckCommands(m.Commands, reservedTitle); err != nil {
		return nil, err
	}
	known := knownPerms()
	for _, perm := range m.Permissions {
		if systemOnly[perm] {
			return nil, fmt.Errorf("permission %q is for system apps only", perm)
		}
		if !known[perm] {
			return nil, fmt.Errorf("unknown permission %q", perm)
		}
		if _, runtime := ui.RuntimePerms[perm]; runtime && strings.TrimSpace(m.Purposes[perm]) == "" {
			return nil, fmt.Errorf("permission %q needs a purpose: why the app asks for it (purposes)", perm)
		}
	}
	if p, q := ui.MissingPerm(m.Permissions); p != "" {
		return nil, fmt.Errorf("permission %q needs %q too", p, q)
	}
	for perm, why := range m.Purposes {
		if !slices.Contains(m.Permissions, perm) {
			return nil, fmt.Errorf("a purpose for %q, which the app does not declare", perm)
		}
		if n := utf8.RuneCountInString(strings.TrimSpace(why)); n == 0 || n > ui.MaxPurpose {
			return nil, fmt.Errorf("the purpose for %q is 1–%d characters", perm, ui.MaxPurpose)
		}
	}
	if err := i18n.CheckAppText(m.Lang, m.Locales, m.textRules()); err != nil {
		return nil, err
	}
	if err := ui.CheckNFCCards(m.NFC, m.Permissions, offeredLang); err != nil {
		return nil, err
	}
	if err := ui.CheckSE(m.SEAIDs, m.Permissions); err != nil {
		return nil, err
	}
	if err := ui.CheckPrivacy(m.Privacy, m.Permissions); err != nil {
		return nil, err
	}
	m.localize(tr.Lang())
	if err := checkRuntime(m, p); err != nil {
		return nil, err
	}
	exe := filepath.Base(m.Exec)
	found := m.Runtime != ""
	for _, f := range p.Files {
		if f.Path == exe && f.Mode == 0o755 {
			found = true
		}
	}
	if !found {
		return nil, fmt.Errorf("exec %q is not an executable file at the package root", m.Exec)
	}
	if old := c.appByID(m.ID); old != nil {
		if !old.M.installed {
			return nil, fmt.Errorf("%s is a system app", m.ID)
		}
		if rec := readInstallRecord(old.M.dir); rec.DevPub != p.Developer.Pub {
			return nil, fmt.Errorf("an update must be signed by the same developer (%s)", rec.Developer)
		}
	}
	return m, nil
}

func readInstallRecord(dir string) installRecord {
	var rec installRecord
	if raw, err := os.ReadFile(filepath.Join(dir, installRecordFile)); err == nil {
		_ = json.Unmarshal(raw, &rec)
	}
	return rec
}

// appFile resolves a path inside an app's data directory.
func (c *Core) appFile(a *App, rel string) string {
	return filepath.Join(c.cfg.StateDir, "apps", a.M.ID, filepath.Clean("/"+rel))
}

// storeLabel names who vouched for the developer; the development store is
// developer mode, so the user is told it was not reviewed.
func storeLabel(store string) string {
	switch store {
	case "dev":
		return tr.T("Development store (developer mode, not reviewed)")
	case "store":
		return tr.T("App store (reviewed)")
	}
	return tr.T("%s store", store)
}

func permLabels(perms []string, purposes map[string]string) string {
	var out []string
	for _, p := range perms {
		if _, ok := ui.RuntimePerms[p]; ok && purposes[p] != "" {
			out = append(out, tr.T("%s (asked when used: %s)", permLabel(p), purposes[p]))
		} else if ok {
			out = append(out, tr.T("%s (asked when used)", permLabel(p)))
		} else if _, ok := ui.DeclaredPerms[p]; ok {
			out = append(out, permLabel(p))
		} else {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return tr.T("None")
	}
	return strings.Join(out, tr.T(", "))
}

// Installs, updates and uninstalls run off the loop, one after another
// (pkgOps): their files are synced on the disk step by step (unpack,
// remove), and on slow flash the interface would stop for every one. Each
// takes the loop only for its checks and for what changes in the Shell's
// memory, so a launch, a second install or an uninstall meanwhile sees
// the apps as they were before it or after it. A backup copies each app's
// data among them (backupApp), and a package is scanned for advertising
// and tracking among them before it is installed (adScan).

// pkgOps runs the package operations; held is the app whose code the one
// under way is replacing or removing, or whose data it is copying: it
// does not start meanwhile (spawn), a launch waits for it (Launch) and a
// push for its next process.
type pkgOps struct {
	w    reportWriter
	held *App
}

// errStopping: the Shell stopped before the operation was done; what it
// left on the disk recoverPackages sorts out at the next start.
var errStopping = errors.New("the Shell is stopping")

// loopStep runs a step of a package operation on the loop and waits for
// it; false, f not run, once the Shell is stopping.
type loopStep func(f func()) bool

// pkgOp runs op off the loop once the operations queued before it are
// done; on the loop.
func (c *Core) pkgOp(op func(loop loopStep)) {
	c.pkgs.w.do(func() { op(c.onLoopStep) })
}

// onLoopStep is pkgOp's loopStep. It does not wait for a Shell that is
// stopping: Shutdown, on the loop, waits for the operation.
func (c *Core) onLoopStep(f func()) bool {
	ran := make(chan bool, 1)
	c.Post(func() {
		if c.stopping.Load() {
			ran <- false
			return
		}
		f()
		ran <- true
	})
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case ok := <-ran:
			return ok
		case <-tick.C:
			if !c.stopping.Load() {
				continue
			}
			select {
			case ok := <-ran:
				return ok
			default:
				return false
			}
		}
	}
}

// install installs or updates to p off the loop (unpack); check, on the
// loop once the operations before it are done, makes the installer's
// checks against the apps as they are then. done hears how it went, on
// the loop.
func (c *Core) install(p *pkg.Package, check func() (*Manifest, error), done func(*Manifest, error)) {
	c.installAccepting(p, adsFound{}, check, done)
}

// installAccepting is install, recording what of the scan's findings the
// user accepted with p (installRecord.AdsAccepted).
func (c *Core) installAccepting(p *pkg.Package, accepted adsFound, check func() (*Manifest, error), done func(*Manifest, error)) {
	c.pkgOp(func(loop loopStep) {
		m, err := c.unpack(loop, p, accepted, check)
		c.Post(func() { done(m, err) })
	})
}

func (c *Core) installPkg(a *App, args ui.PkgArgs, reply func(any, error)) {
	path := c.appFile(a, args.File)
	st, err := os.Stat(path)
	if err != nil || st.Size() > pkg.MaxSize {
		reply(nil, fmt.Errorf("no package at %s", args.File))
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		reply(nil, err)
		return
	}
	note := ""
	if pkg.IsDelta(raw) {
		// The installed copy fills in what the delta leaves out; the result
		// is verified like any package.
		id, from, _, derr := pkg.DeltaInfo(raw)
		old := c.appByID(id)
		if derr != nil || old == nil || !old.M.installed || readInstallRecord(old.M.dir).Version != from {
			reply(nil, fmt.Errorf("the delta updates %s %s, which is not installed", id, from))
			return
		}
		full, derr := pkg.ApplyDeltaFor(raw, old.M.dir, pkg.HostArch())
		if derr != nil {
			c.log.Printf("%s: delta for %s refused: %v", a.M.ID, id, derr)
			reply(nil, derr)
			return
		}
		note = tr.T(" (delta, %s)", sizeLabel(int64(len(raw))))
		raw = full
	}
	if sum := sha256.Sum256(raw); args.SHA256 != "" && hex.EncodeToString(sum[:]) != args.SHA256 {
		reply(nil, errors.New(tr.T("The package does not match the store's catalogue")))
		return
	}
	// The store sends this device's architecture's libraries only.
	p, err := pkg.OpenFor(raw, c.storeRoots(), pkg.HostArch())
	if err == nil {
		var m *Manifest
		if m, err = c.checkPackage(p); err == nil {
			err = c.storageRoom(unpackedSize(p))
		}
		if err == nil && m.Paid {
			err = c.licensedFor(m.ID, m.Name, p.Developer.Store)
		}
		if err == nil && !args.Auto {
			c.minorInstall(m.ID, reply, func(reply func(any, error)) { c.confirmInstall(a, p, m, note, reply) })
			return
		}
		if err == nil {
			c.autoUpdate(a, p, func(m *Manifest, err error) {
				if err != nil {
					c.installRefused(a, args.File, err, reply)
					return
				}
				reply(ui.PkgInfo{ID: m.ID, Name: m.Name, Version: p.Version, Developer: p.Developer.Name, Store: p.Developer.Store}, nil)
			})
			return
		}
	}
	c.installRefused(a, args.File, err, reply)
}

func (c *Core) installRefused(a *App, file string, err error, reply func(any, error)) {
	c.log.Printf("%s: install %s refused: %v", a.M.ID, file, err)
	if errors.Is(err, pkg.ErrUntrustedStore) {
		err = errors.New(tr.T("Turn on developer mode first"))
	}
	reply(nil, err)
}

// autoUpdate installs, without asking, an update that changes nothing the
// user agreed to (quietUpdate), checked when its turn comes; done hears how
// it went. One the scan finds anything in that the user did not accept
// with the installed version is the user's to see (confirmInstall).
func (c *Core) autoUpdate(a *App, p *pkg.Package, done func(*Manifest, error)) {
	c.adScan(p, func(found []adscan.Finding) {
		ads := adsOf(found)
		check := func() (*Manifest, error) {
			m, err := c.checkPackage(p)
			if err == nil {
				err = c.quietUpdate(p, m)
			}
			if err != nil {
				return m, err
			}
			rec := readInstallRecord(c.appByID(m.ID).M.dir)
			if fresh := ads.beyond(rec.AdsAccepted); !fresh.none() {
				c.log.Printf("%s: %s %s left for the user, the scan found what the user did not accept with %s (%q, unscanned data: %v): %s",
					a.M.ID, p.ID, p.Version, rec.Version, fresh.Entries, fresh.Unscanned, adscan.Summary(found, 5))
				return m, errors.New(ui.ErrNeedsUser)
			}
			return m, nil
		}
		c.installAccepting(p, ads, check, func(m *Manifest, err error) {
			switch {
			case err == nil && !ads.none():
				c.log.Printf("%s: updated %s to %s in the background, the scan finding only what the user accepted: %s", a.M.ID, m.ID, p.Version, adscan.Summary(found, 5))
			case err == nil:
				c.log.Printf("%s: updated %s to %s in the background", a.M.ID, m.ID, p.Version)
			}
			done(m, err)
		})
	})
}

// scanAds finds third-party advertising and tracking in a package's files
// (tests hold it).
var scanAds = func(files map[string][]byte) []adscan.Finding { return adscan.Default().Files(files) }

// adScan scans p for third-party advertising and tracking
// (33-app-guidelines.md §4.3) off the loop, once the package operations
// queued before it are done: a package at the size limit takes seconds on
// a phone. done hears what it found, on the loop.
func (c *Core) adScan(p *pkg.Package, done func([]adscan.Finding)) {
	c.pkgOp(func(loopStep) {
		found := scanAds(p.Data)
		c.Post(func() { done(found) })
	})
}

// adsFound is what a scan for advertising and tracking found, as the
// install dialog names it: the list's entries, in the order found, and
// whether there is compressed data the scan could not look into.
type adsFound struct {
	Entries   []string `json:"entries,omitempty"`
	Unscanned bool     `json:"unscanned,omitempty"`
}

func adsOf(found []adscan.Finding) adsFound {
	var a adsFound
	for _, f := range found {
		switch {
		case f.Kind == adscan.KindUnscanned:
			a.Unscanned = true
		case !slices.Contains(a.Entries, f.Entry):
			a.Entries = append(a.Entries, f.Entry)
		}
	}
	return a
}

// beyond is what a has that accepted has not, its entries in a's order.
func (a adsFound) beyond(accepted adsFound) adsFound {
	out := adsFound{Unscanned: a.Unscanned && !accepted.Unscanned}
	for _, e := range a.Entries {
		if !slices.Contains(accepted.Entries, e) {
			out.Entries = append(out.Entries, e)
		}
	}
	return out
}

func (a adsFound) none() bool { return len(a.Entries) == 0 && !a.Unscanned }

// adsWarning are the install dialog's lines on what the scan found: the
// entries of the list it matched, those the user did not accept with the
// installed version first (only three are named), and compressed data it
// could not look into. They only warn: the user may install it all the
// same.
func adsWarning(found []adscan.Finding, accepted adsFound) []string {
	a := adsOf(found)
	entries := a.beyond(accepted).Entries
	for _, e := range a.Entries {
		if !slices.Contains(entries, e) {
			entries = append(entries, e)
		}
	}
	var out []string
	if len(entries) > 0 {
		if len(entries) > 3 {
			entries = append(entries[:3:3], tr.T("%d more on the list", len(entries)-3))
		}
		out = append(out, tr.T("Carries third-party advertising or tracking: %s", strings.Join(entries, tr.T("; "))))
	}
	if a.Unscanned {
		out = append(out, tr.T("Not fully checked for third-party advertising or tracking: it has compressed data the check cannot open"))
	}
	return out
}

// quietUpdate: m is an update that changes nothing the user agreed to: of
// an installed app (checkPackage has made sure it is the same developer's),
// a newer version (an old signed one cannot be slipped back in), no
// permission the installed one lacks. One on the screen, in a call, whose
// call rings or working in the background waits for the user (or the
// store's next run); a frozen or idle one is ended and comes back as the
// new version.
func (c *Core) quietUpdate(p *pkg.Package, m *Manifest) error {
	old := c.appByID(m.ID)
	switch {
	case old == nil || !old.M.installed:
		return errors.New(ui.ErrNeedsUser)
	case !versionNewer(p.Version, readInstallRecord(old.M.dir).Version):
		return fmt.Errorf("%s %s is not newer than the installed one", m.ID, p.Version)
	case c.fg == old || c.inCall(old) || c.voipRinging(old) || c.runsInBackground(old):
		return errors.New(ui.ErrNeedsUser)
	}
	for _, perm := range m.Permissions {
		if !slices.Contains(old.M.Permissions, perm) {
			return errors.New(ui.ErrNeedsUser)
		}
	}
	// Native code the installed version did not have is the user's call.
	for _, mod := range m.Native {
		if !slices.Contains(old.M.Native, mod) {
			return errors.New(ui.ErrNeedsUser)
		}
	}
	return nil
}

// adScanNote is how long the scan before the install dialog may take
// before the phone says it is checking the app: a big package takes
// seconds on a little core.
const adScanNote = 500 * time.Millisecond

// confirmInstall asks the user, once the scan for advertising and
// tracking is done, and installs p if they agree; a scan that takes a
// while is said until then.
func (c *Core) confirmInstall(a *App, p *pkg.Package, m *Manifest, note string, reply func(any, error)) {
	checked := c.noteUntil(adScanNote, tr.T("Checking the app…"))
	c.adScan(p, func(found []adscan.Finding) {
		checked()
		c.askInstall(a, p, m, note, found, reply)
	})
}

// noteUntil shows s as a toast once after has gone by and keeps it up (an
// hour at most) until done, on the loop; a toast shown meanwhile takes its
// place.
func (c *Core) noteUntil(after time.Duration, s string) (done func()) {
	var shown *banner
	ended := false
	timer := time.AfterFunc(after, func() {
		c.Post(func() {
			if ended {
				return
			}
			c.showToast(s)
			if t := c.toast; t != nil && t.body == s {
				t.until, shown = time.Now().Add(time.Hour), t
			}
		})
	})
	return func() {
		ended = true
		timer.Stop()
		if shown != nil && c.toast == shown {
			c.toast = nil
		}
		if c.toastNext == s {
			c.toastNext = ""
		}
	}
}

func (c *Core) askInstall(a *App, p *pkg.Package, m *Manifest, note string, found []adscan.Finding, reply func(any, error)) {
	if len(found) > 0 {
		c.log.Printf("%s: asking about %s %s, in which the scan found: %s", a.M.ID, m.ID, p.Version, adscan.Summary(found, 5))
	}
	old := c.appByID(m.ID)
	ask, done := tr.T("Install “%s” %s%s?\nDeveloper: %s\nSource: %s\nPermissions: %s"), tr.T("Installed “%s”")
	var accepted adsFound
	if old != nil {
		ask, done = tr.T("Update “%s” %s%s?\nDeveloper: %s\nSource: %s\nPermissions: %s"), tr.T("Updated “%s”")
		if old.M.installed {
			accepted = readInstallRecord(old.M.dir).AdsAccepted
		}
	}
	text := fmt.Sprintf(ask, m.Name, p.Version, note, p.Developer.Name, storeLabel(p.Developer.Store), permLabels(m.Permissions, m.Purposes))
	if len(m.Native) > 0 {
		text += "\n" + tr.T("Contains native code (%s), confined like the rest of the app", strings.Join(m.Native, tr.T(", ")))
	}
	if m.Paid {
		text += "\n" + tr.T("A paid app, bought with your Kario account")
	}
	for _, line := range adsWarning(found, accepted) {
		text += "\n" + line
	}
	c.pushOverlay(&confirmOverlay{text: text,
		onYes: func() {
			c.installAccepting(p, adsOf(found), func() (*Manifest, error) { return c.checkPackage(p) }, func(got *Manifest, err error) {
				if err != nil {
					c.log.Printf("install %s: %v", m.ID, err)
					reply(nil, err)
					return
				}
				c.log.Printf("%s: installed %s %s from developer %s", a.M.ID, got.ID, p.Version, p.Developer.Name)
				c.showToast(fmt.Sprintf(done, got.Name))
				reply(ui.PkgInfo{ID: got.ID, Name: got.Name, Version: p.Version, Developer: p.Developer.Name, Store: p.Developer.Store}, nil)
			})
		},
		onNo: func() { reply(nil, errors.New(ui.ErrCancelled)) }})
}

// syncTree makes the new directory whole on the disk before the rename,
// else a power cut soon after can leave the app's files empty or short
// under their names (tests watch it).
var syncTree = statefile.SyncTree

// syncDir makes an install's or an uninstall's renames in a directory
// durable (tests hold it).
var syncDir = statefile.SyncDir

// unpackStep hears each step unpack has taken on the disk (tests cut the
// power there).
var unpackStep = func(step string) {}

// unpack replaces the app's code with no moment in which neither version
// is there: the new one is unpacked beside it as <id>.new-<n> and synced,
// the old one moved aside as <id>.old-<n>, the new one renamed into place
// and packages/ synced (no part of the removal may reach the disk before
// the renames do), and only then the old one removed. Whatever a power
// cut or a crash leaves on the way, recoverPackages sorts out at the next
// start. It runs off the loop, its steps on the loop through loop: check
// first; the old version is asked to end once the new one is synced, and
// its grace starts once packages/ is, with the new version in the apps:
// the Shell's own syncs do not use it up. From the ask to then the app is
// held (pkgOps). accepted goes into the install record.
func (c *Core) unpack(loop loopStep, p *pkg.Package, accepted adsFound, check func() (*Manifest, error)) (*Manifest, error) {
	var m *Manifest
	var old *App
	var err error
	seq := 0
	if !loop(func() {
		if m, err = check(); err == nil {
			err = c.storageRoom(unpackedSize(p))
			old = c.appByID(m.ID)
			seq = c.installSeq(old)
		}
	}) {
		return nil, errStopping
	}
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(c.packagesDir(), packagesMode); err != nil {
		return nil, err
	}
	final := filepath.Join(c.packagesDir(), m.ID)
	n := time.Now().UnixNano()
	tmp, aside := final+fmt.Sprintf(".new-%d", n), final+fmt.Sprintf(".old-%d", n)
	if err := p.Extract(tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return nil, err
	}
	unpackStep("unpacked")
	rec, _ := json.MarshalIndent(installRecord{Developer: p.Developer.Name, DevPub: p.Developer.Pub,
		Store: p.Developer.Store, Version: p.Version, At: time.Now(), Seq: seq, AdsAccepted: accepted}, "", "  ")
	if err := os.WriteFile(filepath.Join(tmp, installRecordFile), rec, 0o644); err != nil {
		_ = os.RemoveAll(tmp)
		return nil, err
	}
	unpackStep("recorded")
	if err := syncTree(tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return nil, err
	}
	unpackStep("synced")
	var arm func(endKind)
	if !loop(func() {
		if old != nil {
			c.pkgs.held, arm = old, c.askEnd(old, nil)
		}
		c.dropJSCache(m.ID)
	}) {
		return nil, errStopping
	}
	failed := func(err error) (*Manifest, error) {
		loop(func() { c.unhold(old, arm) })
		return nil, err
	}
	// An id with no code in packages/ is installed from nothing at the
	// local services too, whatever an uninstall's lost debt left there
	// (installForgets).
	if _, err := os.Lstat(final); old == nil && errors.Is(err, fs.ErrNotExist) {
		c.broker.forgets.add(m.ID, installForgets...)
	}
	if err := os.Rename(final, aside); err != nil && !errors.Is(err, fs.ErrNotExist) {
		_ = os.RemoveAll(tmp)
		return failed(err)
	}
	unpackStep("moved aside")
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Rename(aside, final)
		_ = os.RemoveAll(tmp)
		return failed(err)
	}
	unpackStep("in place")
	syncDir(c.packagesDir())
	unpackStep("packages/ synced")
	if !loop(func() {
		m.dir, m.installed = final, true
		c.placeApp(m)
		c.broker.settleAllForgets()
		if old != nil {
			old.M, old.verified, old.tomb = m, false, nil
		} else {
			c.apps = append(c.apps, &App{M: m})
			c.appUse().Opened[m.ID] = c.now().UnixMilli()
			c.saveUse()
			sort.SliceStable(c.apps, func(i, j int) bool { return c.apps[i].M.Order < c.apps[j].M.Order })
		}
		c.refreshSystemScreens()
		c.precompile(c.appByID(m.ID))
		c.unhold(old, arm)
	}) {
		return nil, errStopping
	}
	_ = os.RemoveAll(aside)
	unpackStep("old removed")
	return m, nil
}

// unhold ends an operation's hold on a: the grace of a's process asked to
// end starts (arm), and a launch or a push that waited for a goes ahead.
func (c *Core) unhold(a *App, arm func(endKind)) {
	c.pkgs.held = nil
	if arm != nil {
		arm(endUnhurried)
	}
	if a == nil || a.running || c.appByID(a.M.ID) != a {
		return
	}
	if !c.relaunched(a) {
		c.wakeAfterEnd(a)
	}
}

// leftoverName is a directory unpack makes beside an app's code: the app
// id, then new-<n> unpacked or old-<n> moved aside; or one removeApp
// moves an app's code or data to, gone-<n>.
var leftoverName = regexp.MustCompile(`^(.+)\.(new|old|gone)-([0-9]+)$`)

// leftover is a directory named as leftoverName after an app id.
type leftover struct {
	name, id, kind string
	seq            uint64
}

// leftovers are those among ents; files and links so named are not.
func leftovers(ents []fs.DirEntry) []leftover {
	var out []leftover
	for _, e := range ents {
		f := leftoverName.FindStringSubmatch(e.Name())
		if f == nil || !e.IsDir() || !appIDPattern.MatchString(f[1]) {
			continue
		}
		n, err := strconv.ParseUint(f[3], 10, 64)
		if err != nil {
			continue
		}
		out = append(out, leftover{name: e.Name(), id: f[1], kind: f[2], seq: n})
	}
	return out
}

// recoverPackages sorts out, as the Shell starts, what an install stopped
// by a power cut or a crash left in packages/ (unpack): with <id> missing
// the version moved aside goes back (the update did not happen; the store
// offers it again), with <id> there it goes; one unpacked goes either way.
// What an uninstall moved away (removeApp) goes and never comes back: the
// code, the data in apps/ and web/, and the data still in place when the
// power went between the renames of the code and of the data (the app is
// no longer installed; its records go once they are loaded,
// forgetUninstalled). Only directories so named after an app id are
// touched. The uninstalls' part waits for the credential class, which
// holds apps/ and web/, to open (recoverGone). packages/ itself is
// opened for the apps first (openPackages).
func (c *Core) recoverPackages() {
	c.openPackages()
	dir := c.packagesDir()
	ents, _ := os.ReadDir(dir)
	there := map[string]bool{}
	for _, e := range ents {
		there[e.Name()] = true
	}
	remove := c.removeLeftover
	var ids []string
	aside := map[string][]leftover{}
	uninstalled := map[string]bool{}
	for _, l := range leftovers(ents) {
		switch l.kind {
		case "new":
			remove(dir, l.id, l.name, "unpacked by an install that did not finish")
		case "gone":
			uninstalled[l.id] = true
		default:
			if aside[l.id] == nil {
				ids = append(ids, l.id)
			}
			aside[l.id] = append(aside[l.id], l)
		}
	}
	for _, id := range ids {
		olds := aside[id]
		sort.Slice(olds, func(i, j int) bool { return olds[i].seq > olds[j].seq })
		// unpack leaves <id> in place unless the power goes: an old-<n>
		// beside an uninstall's gone-<n> is a version an update replaced.
		if !there[id] && !uninstalled[id] {
			if err := os.Rename(filepath.Join(dir, olds[0].name), filepath.Join(dir, id)); err != nil {
				c.log.Printf("packages: %s: %s not put back: %v", id, olds[0].name, err)
				continue
			}
			there[id] = true
			c.log.Printf("packages: %s: put back %s, moved aside by an update that did not finish", id, olds[0].name)
			olds = olds[1:]
		}
		for _, l := range olds {
			remove(dir, id, l.name, "the version an update replaced")
		}
	}
	if c.cred.locked {
		if len(uninstalled) > 0 {
			c.log.Printf("packages: %d uninstalls cut short finish at the first unlock", len(uninstalled))
		}
		return
	}
	c.recoverGone()
}

func (c *Core) removeLeftover(in, id, name, what string) bool {
	if err := os.RemoveAll(filepath.Join(in, name)); err != nil {
		c.log.Printf("%s: %s: %s not removed: %v", filepath.Base(in), id, name, err)
		return false
	}
	c.log.Printf("%s: %s: removed %s, %s", filepath.Base(in), id, name, what)
	return true
}

// recoverGone finishes the uninstalls a power cut or a crash cut short
// (recoverPackages): the data in apps/ and web/, then the code.
func (c *Core) recoverGone() {
	dir, remove := c.packagesDir(), c.removeLeftover
	ents, _ := os.ReadDir(dir)
	there := map[string]bool{}
	for _, e := range ents {
		there[e.Name()] = true
	}
	for _, l := range leftovers(ents) {
		if l.kind != "gone" {
			continue
		}
		kept := false
		if !there[l.id] {
			if !slices.Contains(c.goneApps, l.id) {
				c.goneApps = append(c.goneApps, l.id)
			}
			// The code's name is what says the data goes, so it goes last.
			for _, d := range c.dataDirs() {
				if _, err := os.Lstat(filepath.Join(d, l.id)); err == nil {
					kept = !remove(d, l.id, l.id, "the data of an app being uninstalled, still in place") || kept
				}
			}
		}
		if !kept {
			remove(dir, l.id, l.name, "the code of an app being uninstalled")
		}
	}
	for _, d := range c.dataDirs() {
		ents, _ := os.ReadDir(d)
		for _, l := range leftovers(ents) {
			if l.kind == "gone" {
				remove(d, l.id, l.name, "the data of an app being uninstalled")
			}
		}
	}
}

func (c *Core) uninstallPkg(a *App, id string, reply func(any, error)) {
	t := c.appByID(id)
	switch {
	case t == nil:
		reply(nil, fmt.Errorf("%s is not installed", id))
		return
	case !t.M.installed:
		reply(nil, fmt.Errorf("%s is a system app", id))
		return
	case c.cred.locked:
		reply(nil, errCredentialLocked())
		return
	}
	c.pushOverlay(&confirmOverlay{text: tr.T("Uninstall “%s”? Its data is deleted with it.", t.M.Name),
		onYes: func() {
			c.removeApp(t, func(removed bool) {
				if !removed {
					reply(nil, fmt.Errorf("%s is not installed", id))
					return
				}
				c.log.Printf("%s: uninstalled %s", a.M.ID, id)
				c.showToast(tr.T("Uninstalled “%s”", t.M.Name))
				reply(map[string]bool{"uninstalled": true}, nil)
			})
		},
		onNo: func() { reply(nil, errors.New(ui.ErrCancelled)) }})
}

// removeStep hears each step removeApp has taken on the disk (tests cut
// the power there).
var removeStep = func(step string) {}

// dataDirs hold the apps' data, each app's in a directory named by its id:
// its own (appFile) and its web views' (webData).
func (c *Core) dataDirs() []string {
	return []string{filepath.Join(c.cfg.StateDir, "apps"), filepath.Join(c.cfg.StateDir, "web")}
}

// removeApp uninstalls t off the loop once the operations queued before
// it are done (remove); done, on the loop, hears whether it did: t may be
// gone by then.
func (c *Core) removeApp(t *App, done func(removed bool)) {
	c.pkgOp(func(loop loopStep) {
		removed := c.remove(loop, t)
		c.Post(func() { done(removed) })
	})
}

// remove deletes an installed app and everything the system kept for it.
// Its code and then its data are renamed out of their places to
// <id>.gone-<n>, packages/ synced before the data's renames and the data's
// directories after them, the records forgotten (the jobs and the use of its
// grants are written off the loop: it waits for them), and only then the
// renamed removed: an app installed again under the id, queued behind, never
// finds the old one's jobs or uses on the disk, and whatever a power cut or
// a crash leaves on the way, the app is whole or gone at the next start
// (recoverPackages, forgetUninstalled), never half. It runs off the loop,
// its steps on the loop through loop: the app is asked to end and held
// (pkgOps) first, and its grace starts once its records are forgotten and
// its jobs and uses on the disk, after it left the apps: the Shell's own
// syncs do not use it up. With the credential class locked nothing is
// removed: the data is not there to move (recoverGone).
func (c *Core) remove(loop loopStep, t *App) bool {
	var arm func(endKind)
	var id, code string
	there := false
	if !loop(func() {
		if there = c.appByID(t.M.ID) == t && t.M.installed && !c.cred.locked; there {
			c.pkgs.held, arm = t, c.askEnd(t, nil)
			id, code = t.M.ID, t.M.dir
		}
	}) || !there {
		return false
	}
	suffix := fmt.Sprintf(".gone-%d", time.Now().UnixNano())
	gone := []string{code + suffix}
	if err := os.Rename(code, gone[0]); err != nil {
		gone[0] = code
	}
	removeStep("code moved away")
	syncDir(c.packagesDir())
	removeStep("packages/ synced")
	for _, d := range c.dataDirs() {
		from, to := filepath.Join(d, id), filepath.Join(d, id)+suffix
		if err := os.Rename(from, to); err != nil {
			to = from
		}
		gone = append(gone, to)
	}
	removeStep("data moved away")
	for _, d := range c.dataDirs() {
		syncDir(d)
	}
	removeStep("data's directories synced")
	c.broker.forgets.add(id)
	jobsOut, useOut := make(chan struct{}), make(chan struct{})
	if !loop(func() {
		c.harvestTraffic()
		c.forgetRecords(t)
		c.jobsW.do(func() { close(jobsOut) })
		c.broker.usageW.do(func() { close(useOut) })
		if c.fg == t {
			c.setForeground(nil)
		}
		c.removeMRU(t)
		for i, x := range c.apps {
			if x == t {
				c.apps = append(c.apps[:i], c.apps[i+1:]...)
				break
			}
		}
		c.refreshSystemScreens()
	}) {
		return false
	}
	<-jobsOut
	<-useOut
	loop(func() { c.unhold(t, arm) })
	removeStep("forgotten")
	for _, dir := range gone {
		_ = os.RemoveAll(dir)
		removeStep("removed " + filepath.Base(filepath.Dir(dir)) + "/")
	}
	return true
}

// forgetApp forgets what the system kept for an app: its bytecode, the
// user's answers, its jobs, alarms and reminders, the photos and files
// handed to it, the default SMS app's role, its settings, notifications and
// connections, the VPN's choice of it, its network namespaces (appnet.go),
// and in the services its keys, its push registration and the user's
// choices of its contactless cards (forgetCalls; owed on the disk first,
// so the Shell's own records going cannot lose them). Its screen time
// limits stay: uninstalling is no way out of them.
func (c *Core) forgetApp(t *App) {
	c.broker.forgets.add(t.M.ID)
	c.forgetRecords(t)
}

// forgetRecords is forgetApp once the services' debt is on the disk.
func (c *Core) forgetRecords(t *App) {
	id := t.M.ID
	c.dropJSCache(id)
	delete(c.broker.perms, id)
	for key := range c.broker.perms {
		if strings.HasPrefix(key, id+"/") {
			delete(c.broker.perms, key)
		}
	}
	c.broker.save()
	c.broker.forgetUsage(id)
	c.forgetData(id)
	for i := 0; i < len(c.jobs); i++ {
		if c.jobs[i].App == id {
			c.jobs = append(c.jobs[:i], c.jobs[i+1:]...)
			i--
		}
	}
	c.saveJobs()
	c.alarms.removeApp(id)
	c.sched.removeApp(id)
	c.media.revokeApp(id)
	c.forgetFiles(id)
	c.smsAppRemoved(id)
	c.clearNotifs(t)
	c.forgetPrefs(id)
	c.keepaliveForget(t)
	c.standbyForget(id)
	c.vpnForget(id)
	c.appNetForget(id)
	c.broker.settleAllForgets()
}

// forgetFiles takes back the files handed to an app and its mini-programs.
func (c *Core) forgetFiles(id string) {
	n := len(c.files.Grants)
	for key := range c.files.Grants {
		if key == id || strings.HasPrefix(key, id+"/") {
			delete(c.files.Grants, key)
		}
	}
	if len(c.files.Grants) != n {
		c.files.save()
	}
}

// forgetOrigin forgets what the system kept for content an app hosts, by
// its key ("<app>/<origin>", permKey), as forgetRecords does for an app and
// all it hosts: the user's answers with their use, the dates the system
// took them back and the approximate location, the files handed to it, and
// in phone-keystored its keys (owed on the disk first, as forgetApp's), which
// it keeps only for an origin it takes as an identity.
func (c *Core) forgetOrigin(key string) {
	b := c.broker
	keys := keystore.CheckIdentity(key) == nil
	if keys {
		b.forgets.add(key, svc.Keystored)
	}
	if _, ok := b.perms[key]; ok {
		delete(b.perms, key)
		b.save()
		if c.loc.ready {
			c.locSync()
		}
	}
	c.locSetApprox(key, false)
	if _, ok := c.appUse().Reset[key]; ok {
		delete(c.use.Reset, key)
		c.saveUse()
	}
	if _, ok := b.usage[key]; ok {
		delete(b.usage, key)
		b.saveUsage()
	}
	if _, ok := c.files.Grants[key]; ok {
		delete(c.files.Grants, key)
		c.files.save()
	}
	if keys {
		b.settleForgets(svc.Keystored, false)
	}
}

// forgetUninstalled forgets, as the Shell starts, the records of the apps
// neither installed nor in the system image: a power cut or a crash before
// an uninstall had forgotten them (removeApp) would hand them, a grant
// among them, to the next app installed under the same id. The apps an
// uninstall cut short left in packages/ (recoverPackages) go through it
// with or without records here: the services keep their keys and push
// registration. Then the services are asked for what they still owe, of
// these and of the uninstalls they did not hear of (svcForgets).
func (c *Core) forgetUninstalled() {
	known := map[string]bool{}
	for _, a := range c.apps {
		known[a.M.ID] = true
	}
	for _, id := range c.imageApps {
		known[id] = true
	}
	ents, _ := os.ReadDir(c.packagesDir())
	for _, e := range ents {
		known[e.Name()] = true
	}
	ids := append(c.recordedApps(), c.goneApps...)
	slices.Sort(ids)
	for _, id := range slices.Compact(ids) {
		// system. is never installed: ota.ReportApp's key signs update reports.
		if known[id] || !appIDPattern.MatchString(id) || strings.HasPrefix(id, "system.") {
			continue
		}
		c.log.Printf("uninstalled: %s: forgot what the system kept for it", id)
		c.forgetApp(&App{M: &Manifest{ID: id}})
	}
	c.broker.settleAllForgets()
}

// recordedApps are the apps named in the records forgetApp forgets.
func (c *Core) recordedApps() []string {
	var ids []string
	// A key is an app's id, or its id and a mini-program's origin (permKey).
	owner := func(key string) {
		id, _, _ := strings.Cut(key, "/")
		ids = append(ids, id)
	}
	for key := range c.broker.perms {
		owner(key)
	}
	for key := range c.broker.usage {
		owner(key)
	}
	for key := range c.files.Grants {
		owner(key)
	}
	for _, j := range c.jobs {
		ids = append(ids, j.App)
	}
	for _, e := range c.alarms.list {
		ids = append(ids, e.App)
	}
	for _, e := range c.sched.list {
		ids = append(ids, e.App)
	}
	for _, it := range c.media.items {
		ids = append(ids, it.Grants...)
	}
	s := c.settings
	ids = append(ids, s.SMSApp)
	ids = append(ids, slices.Collect(maps.Keys(s.BgDataOff))...)
	ids = append(ids, slices.Collect(maps.Keys(s.DataSaverAllow))...)
	ids = append(ids, slices.Collect(maps.Keys(s.AppDataLimit))...)
	ids = append(ids, slices.Collect(maps.Keys(s.StandbyExempt))...)
	ids = append(ids, slices.Collect(maps.Keys(c.prefs.Values))...)
	ids = append(ids, slices.Collect(maps.Keys(c.prefs.Widgets))...)
	ids = append(ids, slices.Collect(maps.Keys(c.prefs.WidgetArgs))...)
	ids = append(ids, c.vpn.st.Chosen...)
	return append(ids, slices.Collect(maps.Keys(c.keep.use))...)
}

func (c *Core) listPkgs() []ui.PkgInfo {
	out := []ui.PkgInfo{}
	for _, a := range c.apps {
		if !a.M.installed {
			continue
		}
		rec := readInstallRecord(a.M.dir)
		out = append(out, ui.PkgInfo{ID: a.M.ID, Name: a.M.Name, Version: rec.Version, Developer: rec.Developer,
			Store: rec.Store, Permissions: a.M.Permissions})
	}
	return out
}

// refreshSystemScreens redraws the system's own screens (the main menu
// lists the apps) after the set of apps changed.
func (c *Core) refreshSystemScreens() {
	for _, v := range c.sys.stack {
		if systemRebuilt(v.S.ID) {
			v.replace(c.systemScreen(v.S.ID))
		}
	}
}

// buildExample signs a sample app with the development store (the selftest
// standing in for a developer and the store backend) and puts the package
// into an app's data dir, as if downloaded. ads: an app of its own (its ID
// ends in .ads) with one more file, ads.js, reaching a listed advertising
// server, which the installer warns of (33-app-guidelines.md §4.3).
func (c *Core) buildExample(name, appID, file string, tamper, ads bool) error {
	src := c.exampleDir(name)
	if ads {
		tmp, err := os.MkdirTemp("", "pkg-ads-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		if err := withAdServer(src, tmp, "ads.js"); err != nil {
			return err
		}
		src = tmp
	}
	return c.signExample(src, appID, file, tamper, filepath.Join(c.cfg.StateDir, "devstore"), filepath.Join(c.cfg.StateDir, "trust"))
}

// exampleDir is a sample app's package source (share/phone/examples).
func (c *Core) exampleDir(name string) string {
	return filepath.Join(filepath.Dir(c.cfg.AppsDir), "examples", filepath.Base(name))
}

// buildMiniProgram does the same for a sample mini-program, signed by a
// development mini-program store whose root the system puts in the host's
// trust/ (a host ships its vendor's root in its code). ads: a program of
// its own (its ID ends in .ads) whose app.js also reaches a listed
// advertising server, which the host must refuse (33-app-guidelines.md §4).
func (c *Core) buildMiniProgram(name, hostID, file string, tamper, ads bool) error {
	trust := filepath.Join(c.cfg.StateDir, "apps", hostID, "trust")
	src := c.exampleDir(name)
	if ads {
		tmp, err := os.MkdirTemp("", "mp-ads-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		if err := withAdServer(src, tmp, "app.js"); err != nil {
			return err
		}
		src = tmp
	}
	return c.signExample(src, hostID, file, tamper, filepath.Join(c.cfg.StateDir, "mpstore"), trust)
}

// adServerJS reaches Baidu Union's ad server, an entry of adscan/list.json.
const adServerJS = "\nfetch(\"https://pos.baidu.com/s\");\n"

// withAdServer copies the app or program in src to dst as one of its own
// (its ID ends in .ads) whose file js (made if missing) also reaches an
// advertising server.
func withAdServer(src, dst, js string) error {
	if err := os.CopyFS(dst, os.DirFS(src)); err != nil {
		return err
	}
	raw, err := os.ReadFile(filepath.Join(dst, "manifest.json"))
	if err != nil {
		return err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	code, err := os.ReadFile(filepath.Join(dst, js))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	m["id"] = fmt.Sprint(m["id"]) + ".ads"
	raw, _ = json.Marshal(m)
	if err := os.WriteFile(filepath.Join(dst, "manifest.json"), raw, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dst, js), append(code, adServerJS...), 0o644)
}

func (c *Core) signExample(src, appID, file string, tamper bool, storeDir, trustDir string) error {
	a := c.appByID(appID)
	if a == nil {
		return fmt.Errorf("no app %s", appID)
	}
	store, err := pkg.DevStore(storeDir, trustDir)
	if err != nil {
		return err
	}
	signer, err := pkg.DevDeveloper(filepath.Join(storeDir, "developers"), exampleDeveloper, store)
	if err != nil {
		return err
	}
	raw, err := pkg.Build(src, signer)
	if err != nil {
		return err
	}
	if tamper {
		raw[len(raw)/2] ^= 0x20
	}
	dst := c.appFile(a, file)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dst, raw, 0o644)
}

// Takedowns: the store app hands over the store's signed revocation list;
// the system keeps the newest it has verified, with a copy, and refuses to
// start the installed apps on it (and ends them if they run). A takedown the
// store withdrew is off the list (pkg.Revocations): the app starts again.
// The list also names the licence keys the store retired (storepay.go).

type revocations struct {
	Issued  int64         `json:"issued"`
	Revoked []pkg.Revoked `json:"revoked"`
	// Keys are the licence keys retired, kept whatever a later list says:
	// a key is never given back, and a list stripped of them verifies.
	Keys []pkg.RetiredKey `json:"keys,omitempty"`
	// lost: the file and its copy are damaged, or locked
	// (statefile.ErrLocked), so which apps were taken down is not known:
	// no installed app starts until the store's next list.
	lost error
}

// retiredKeys are the licence keys the stores retired, as licence.Verifier
// takes them.
func (c *Core) retiredKeys() map[string]int64 {
	keys := c.loadRevocations().Keys
	if len(keys) == 0 {
		return nil
	}
	m := make(map[string]int64, len(keys))
	for _, k := range keys {
		m[k.Key] = k.At
	}
	return m
}

// mergeKeys adds the keys a list names to those kept, the earlier time of
// a key named twice winning; more: the kept ones changed.
func mergeKeys(kept, list []pkg.RetiredKey) ([]pkg.RetiredKey, bool) {
	out, more := slices.Clone(kept), false
	for _, k := range list {
		switch i := slices.IndexFunc(out, func(o pkg.RetiredKey) bool { return o.Key == k.Key }); {
		case i < 0:
			out, more = append(out, k), true
		case k.At < out[i].At:
			out[i].At, more = k.At, true
		}
	}
	return out, more
}

func (c *Core) revocationsPath() string {
	return filepath.Join(c.cfg.StateDir, "shell", "revocations.json")
}

func (c *Core) loadRevocations() revocations {
	var r revocations
	if _, err := statefile.ReadJSON(c.revocationsPath(), &r); errors.Is(err, statefile.ErrDamaged) || errors.Is(err, statefile.ErrLocked) {
		r.lost = err
	}
	return r
}

// Revoked: the device holds the store's takedown of the app (selftest).
func (c *Core) Revoked(id string) bool {
	a := c.appByID(id)
	if a == nil {
		return false
	}
	_, ok := c.revokedApp(a)
	return ok
}

func (c *Core) revokedApp(a *App) (pkg.Revoked, bool) {
	if !a.M.installed {
		return pkg.Revoked{}, false
	}
	r := c.loadRevocations()
	if r.lost != nil {
		return pkg.Revoked{App: a.M.ID}, true
	}
	for _, rv := range r.Revoked {
		if rv.App == a.M.ID {
			return rv, true
		}
	}
	return pkg.Revoked{}, false
}

// checkCatalog verifies a store's catalogue against the trusted stores and
// its age; one older than the last accepted from that store (an update
// hidden by replaying a previous list) is refused.
func (c *Core) checkCatalog(data string) (ui.CatalogRes, error) {
	cat, err := pkg.VerifyCatalog([]byte(data), c.storeRoots(), c.now())
	if err != nil {
		return ui.CatalogRes{}, err
	}
	path := filepath.Join(c.cfg.StateDir, "shell", "catalog-issued.json")
	seen := map[string]int64{}
	readState(c.log.Printf, path, &seen)
	if cat.Issued < seen[cat.Store] {
		return ui.CatalogRes{}, fmt.Errorf("the catalog is older than one already seen from %s", cat.Store)
	}
	seen[cat.Store] = cat.Issued
	raw, _ := json.Marshal(seen)
	if err := statefile.WriteKeep(path, raw, 0o600); err != nil {
		return ui.CatalogRes{}, err
	}
	c.noteOffers(cat.Store, cat.Apps)
	bucket := c.updateBucket()
	apps, err := pkg.OfferedApps(cat.Apps, ui.PlatformLevel, func(id string, percent int) bool { return pkg.InRollout(bucket, id, percent) })
	if err != nil {
		return ui.CatalogRes{}, err
	}
	return ui.CatalogRes{Store: cat.Store, Issued: cat.Issued, Apps: apps}, nil
}

// applyRevocations verifies a list against the trusted stores; an older one
// than kept (a replay from before a takedown) is ignored.
func (c *Core) applyRevocations(data string) (int, error) {
	r, err := pkg.VerifyRevocations([]byte(data), c.storeRoots())
	if err != nil {
		return 0, err
	}
	old := c.loadRevocations()
	keys, more := mergeKeys(old.Keys, r.Keys)
	next := revocations{Issued: r.Issued, Revoked: r.Revoked, Keys: keys}
	if r.Issued < old.Issued {
		if !more {
			return 0, nil
		}
		next.Issued, next.Revoked = old.Issued, old.Revoked
	}
	raw, _ := json.Marshal(next)
	if err := statefile.WriteKeep(c.revocationsPath(), raw, 0o600); err != nil {
		return 0, err
	}
	if more {
		c.log.Printf("store: %d licence keys retired", len(keys))
		c.endUnlicensed()
	}
	n := 0
	for _, a := range c.apps {
		if rv, ok := c.revokedApp(a); ok {
			n++
			if a.running {
				c.log.Printf("%s: taken down by the store (%s); ending it", a.M.ID, rv.Reason)
				c.kill(a)
			}
		}
	}
	for _, rs := range r.Restored {
		a := c.appByID(rs.App)
		if a == nil || !slices.ContainsFunc(old.Revoked, func(rv pkg.Revoked) bool { return rv.App == rs.App }) {
			continue
		}
		if _, still := c.revokedApp(a); !still {
			c.log.Printf("%s: the store withdrew its takedown (%s); it starts again", rs.App, rs.Reason)
		}
	}
	c.refreshSystemScreens()
	return n, nil
}
