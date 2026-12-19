package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"

	"github.com/kario-os/kario/adscan"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// Signed mini-programs: besides the built-in ones, the host runs programs
// its vendor's mini-program store signed (the .phoneapp format of fw/pkg:
// the developer's signature over every file, the developer certificate
// issued by the store). A program is verified when it is added and again
// every time the host starts; one whose files changed is not loaded.
//
// Trusted stores: trust/ in the host's code (the vendor's root, shipped with
// the host) and trust/ in its data directory, where only the host and the
// system can write (the system puts development roots there).
//
// No third-party advertising or tracking in a program (33-app-guidelines.md
// §4): the host scans a package's files as the store does (adscan) and
// refuses one that carries an advertising or tracking SDK or reaches its
// servers, and does not load an installed one the list now names.
//
// A program's identity is its name as written (meta.text): the system keeps
// its grants, keys, payment orders and sealed data under "<host>/<name>",
// byte for byte, so no two loaded programs have one name. The built-in ones
// hold theirs first, then the installed ones in the order of their
// directories (by package ID: no install time is kept); a later program of a
// name is not loaded, and install refuses a package whose name is held
// rather than put in place a program that never loads.

func (h *host) roots() pkg.Roots {
	code, _ := os.Getwd()
	return pkg.LoadRoots(filepath.Join(code, "trust"), filepath.Join(h.app.DataDir, "trust"))
}

func (h *host) installedDir() string { return filepath.Join(h.app.DataDir, "mp") }

// goneDir holds what a delete moves out of the installed programs and
// their storage before removing it (removeFiles).
func (h *host) goneDir() string { return filepath.Join(h.app.DataDir, "mp-gone") }

// loadInstalled adds the installed programs whose files still verify and
// whose names are free.
func (h *host) loadInstalled() {
	h.rejected, h.clashes, h.ads, h.placed = nil, nil, nil, nil
	recoverInstalled(h.installedDir())
	h.sweepGone()
	entries, _ := os.ReadDir(h.installedDir())
	roots := h.roots()
	for _, e := range entries {
		if !e.IsDir() || h.deleting != nil && e.Name() == h.deleting.meta.ID {
			continue
		}
		dir := filepath.Join(h.installedDir(), e.Name())
		if err := pkg.VerifyDir(dir, roots); err != nil {
			log.Printf("mini-program %s not loaded: %v", e.Name(), err)
			h.rejected = append(h.rejected, e.Name())
			continue
		}
		found, err := adscan.Default().Dir(os.DirFS(dir))
		if err != nil {
			log.Printf("mini-program %s not loaded: %v", e.Name(), err)
			h.rejected = append(h.rejected, e.Name())
			continue
		}
		if len(found) > 0 {
			err := &adscan.Error{Findings: found}
			log.Printf("mini-program %s not loaded: %v", e.Name(), err)
			if err.Unscanned() {
				h.rejected = append(h.rejected, e.Name())
			} else {
				h.ads = append(h.ads, e.Name())
			}
			continue
		}
		p, err := readProgram(dir, e.Name())
		if err != nil {
			log.Printf("mini-program %s: %v", e.Name(), err)
			h.rejected = append(h.rejected, e.Name())
			continue
		}
		if o := h.nameHolder(p.meta.Name, ""); o != nil {
			log.Printf("mini-program %s not loaded: %v", dir, &nameTaken{p.meta.Name, o})
			h.clashes = append(h.clashes, clash{e.Name(), o})
			continue
		}
		h.progs = append(h.progs, p)
	}
}

// clash is an installed program, by ID, not loaded because holder has its
// name.
type clash struct {
	id     string
	holder *program
}

// nameTaken is a program refused for a name holder has.
type nameTaken struct {
	name   string
	holder *program
}

func (e *nameTaken) Error() string {
	return fmt.Sprintf("the name %q is taken by %s", e.name, e.holder.from())
}

// from is where a program comes from, for the log.
func (p *program) from() string {
	if p.dir != "" {
		return p.dir
	}
	return "built-in " + p.meta.ID
}

// nameHolder is the program other than id whose name is name: a loaded one,
// or one install put in place since (which stands for its ID's loaded
// version); nil when there is none.
func (h *host) nameHolder(name, id string) *program {
	holds := func(p *program) bool { return p.meta.Name == name && p.meta.ID != id }
	for _, p := range h.progs {
		if _, updated := h.placed[p.meta.ID]; !updated && holds(p) {
			return p
		}
	}
	for _, p := range h.placed {
		if holds(p) {
			return p
		}
	}
	return nil
}

func readProgram(dir, id string) (*program, error) {
	p, err := readProgramFS(os.DirFS(dir), id)
	if err != nil {
		return nil, err
	}
	p.dir = dir
	return p, nil
}

// readProgramFS reads a program's app.json, code and catalog.
func readProgramFS(files fs.FS, id string) (*program, error) {
	raw, err := fs.ReadFile(files, "app.json")
	if err != nil {
		return nil, err
	}
	var m meta
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	m.ID = id
	if err := m.check(); err != nil {
		return nil, err
	}
	src, err := loadSourceFS(files, id)
	if err != nil {
		return nil, err
	}
	msgs, err := readCatalog(files, i18n.Lang())
	if err != nil {
		return nil, err
	}
	return &program{meta: m, source: src, msgs: msgs}, nil
}

// addDownloaded installs every package in downloads/*.mpk that verifies and
// whose name is free, one added before it included, and says, one line
// each, what happened.
func (h *host) addDownloaded() []string {
	paths, _ := filepath.Glob(filepath.Join(h.app.DataDir, "downloads", "*.mpk"))
	if len(paths) == 0 {
		return []string{tr.T("No mini-programs to add (prototype: mini-program packages go in downloads/)")}
	}
	var out []string
	added := map[string]bool{}
	for _, path := range paths {
		id, name, err := h.install(path)
		if err != nil {
			log.Printf("%s: %v", filepath.Base(path), err)
			var taken *nameTaken
			if errors.As(err, &taken) {
				held, _ := taken.holder.meta.text()
				out = append(out, tr.T("%s not added: same name as \"%s\"", filepath.Base(path), held))
				continue
			}
			var ads *adscan.Error
			if errors.As(err, &ads) && !ads.Unscanned() {
				i := slices.IndexFunc(ads.Findings, func(f adscan.Finding) bool { return f.Kind != adscan.KindUnscanned })
				out = append(out, tr.T("%s not added: it carries advertising or tracking (%s)", filepath.Base(path), ads.Findings[i].Entry))
				continue
			}
			out = append(out, tr.T("%s failed verification", filepath.Base(path)))
			continue
		}
		added[id] = true
		out = append(out, tr.T("Added \"%s\"", name))
	}
	h.reload(added)
	return out
}

// reload loads the programs again; those of before whose runtimes run on
// keep them unless added again (keepRunning).
func (h *host) reload(added map[string]bool) {
	old := h.progs
	h.progs = nil
	if err := h.load(); err != nil {
		log.Print(err)
	}
	h.keepRunning(old, added)
}

// remove deletes an installed program, as WeChat deletes one, once the
// user confirmed (the action's Confirm): its runtime ends and it leaves the
// list, the system forgets what it kept for it under "<host>/<name>"
// (origin.forget: its grants, the files handed to it, its keys), and then
// its storage and its files go (removeFiles). The system forgets first: a
// program gone whose grants stayed would hand them to the next one
// installed under its name. Refused, the program is listed again as it was.
func (h *host) remove(p *program) {
	if p.dir == "" || h.deleting != nil || !slices.Contains(h.progs, p) {
		return
	}
	h.deleting, h.added = p, nil
	h.end(p)
	h.progs = slices.DeleteFunc(h.progs, func(x *program) bool { return x == p })
	h.app.Update(h.home())
	name, _ := p.meta.text()
	h.app.GoAs(p.meta.Name, ui.CapOriginForget, nil, nil, func(err error) {
		h.deleting = nil
		if err == nil {
			err = h.removeFiles(p)
		}
		h.reload(nil)
		h.app.Update(h.home())
		if err != nil {
			log.Printf("mini-program %s not deleted: %v", p.meta.ID, err)
			h.app.Toast(tr.T("\"%s\" not deleted: %s", name, sdk.Reason(err)))
			return
		}
		log.Printf("mini-program %s deleted", p.meta.ID)
		h.app.Toast(tr.T("Deleted \"%s\"", name))
	})
}

// removeFiles deletes p's storage, its runtime's files (written again at
// every start) and its files: the storage and the files are first renamed
// into a directory of their own in goneDir, the files last (the program is
// gone from then on), and the renames synced before they are removed. A
// power cut on the way leaves the program whole, maybe without its storage,
// or gone, never half of it: what is in goneDir goes at the next load
// (sweepGone). Its runtime may still be finishing a write: kario-jsrt does
// not make its data directory again, so the write fails or lands in goneDir.
func (h *host) removeFiles(p *program) error {
	if err := os.MkdirAll(h.goneDir(), 0o700); err != nil {
		return err
	}
	gone, err := os.MkdirTemp(h.goneDir(), "")
	if err != nil {
		return err
	}
	data := h.storeDir(p)
	if err := os.Rename(data, filepath.Join(gone, "data")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	removeStep("storage moved")
	if err := os.RemoveAll(filepath.Join(h.app.DataDir, "mp-run", p.meta.ID)); err != nil {
		return err
	}
	removeStep("runtime files removed")
	if err := os.Rename(p.dir, filepath.Join(gone, "code")); err != nil {
		return err
	}
	removeStep("files moved")
	statefile.SyncDir(filepath.Dir(data))
	statefile.SyncDir(filepath.Dir(p.dir))
	removeStep("renames synced")
	_ = os.RemoveAll(gone)
	removeStep("removed")
	return nil
}

// removeStep hears each step removeFiles has taken on the disk (tests cut
// the power there).
var removeStep = func(step string) {}

// sweepGone removes what a delete cut short left in goneDir.
func (h *host) sweepGone() {
	left, _ := os.ReadDir(h.goneDir())
	for _, e := range left {
		log.Printf("mini-program delete cut short: %s removed", filepath.Join(h.goneDir(), e.Name()))
		_ = os.RemoveAll(filepath.Join(h.goneDir(), e.Name()))
	}
}

// keepRunning puts the programs of before a reload whose runtimes run on
// (warm) back into h.progs, where their timers, trimWarm and stopAll find
// them; one added again, or no longer loaded, ends.
func (h *host) keepRunning(old []*program, added map[string]bool) {
	for _, o := range old {
		if o.run == nil {
			continue
		}
		i := slices.IndexFunc(h.progs, func(p *program) bool { return p.meta.ID == o.meta.ID })
		if i < 0 || added[o.meta.ID] {
			h.end(o)
			continue
		}
		h.progs[i] = o
	}
}

func (h *host) install(path string) (id, name string, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	p, err := pkg.Open(raw, h.roots())
	if err != nil {
		return "", "", err
	}
	if _, err := programsFS.Open("programs/" + p.ID); err == nil {
		return "", "", fmt.Errorf("%s is a built-in mini-program", p.ID)
	}
	var m meta
	if err := json.Unmarshal(p.Data["app.json"], &m); err != nil || m.Name == "" {
		return "", "", errors.New("app.json with a name is required")
	}
	if err := m.check(); err != nil {
		return "", "", fmt.Errorf("app.json: %w", err)
	}
	if found := adscan.Default().Files(p.Data); len(found) > 0 {
		return "", "", &adscan.Error{Findings: found}
	}
	o := h.nameHolder(m.Name, p.ID)
	if d := h.deleting; d != nil && (d.meta.ID == p.ID || d.meta.Name == m.Name) {
		o = d
	}
	if o != nil {
		return "", "", &nameTaken{m.Name, o}
	}
	dir, newDir, oldDir := h.installedDir(), h.installedDir()+"-new", h.installedDir()+"-old"
	for _, d := range []string{dir, newDir, oldDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return "", "", err
		}
	}
	recoverInstalled(dir)
	final, tmp, aside := filepath.Join(dir, p.ID), filepath.Join(newDir, p.ID), filepath.Join(oldDir, p.ID)
	if err := p.Extract(tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return "", "", err
	}
	installStep("unpacked")
	if err := syncTree(tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return "", "", err
	}
	installStep("synced")
	if err := os.Rename(final, aside); err != nil && !errors.Is(err, fs.ErrNotExist) {
		_ = os.RemoveAll(tmp)
		return "", "", err
	}
	installStep("moved aside")
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Rename(aside, final)
		_ = os.RemoveAll(tmp)
		return "", "", err
	}
	installStep("in place")
	statefile.SyncDir(dir)
	statefile.SyncDir(oldDir)
	installStep("renames synced")
	_ = os.RemoveAll(aside)
	installStep("old removed")
	m.ID = p.ID
	if h.placed == nil {
		h.placed = map[string]*program{}
	}
	h.placed[p.ID] = &program{meta: m, dir: final}
	name, _ = m.text()
	return p.ID, name, nil
}

// syncTree makes the unpacked program whole on the disk before its rename
// (statefile.SyncTree; tests watch it).
var syncTree = statefile.SyncTree

// installStep hears each step install has taken on the disk (tests cut the
// power there).
var installStep = func(step string) {}

// recoverInstalled puts right what an install cut short left beside the
// installed programs in dir: a program moved aside to dir-old whose new
// version is not in dir goes back (the update did not happen), one whose
// new version is there goes, and whatever is in dir-new goes (unpacking
// did not finish). An update is replaced with no moment in which neither
// version is in dir: the new one unpacked into dir-new and synced, the old
// one moved to dir-old, the new one renamed into dir, the renames synced,
// only then the old one removed.
func recoverInstalled(dir string) {
	newDir, oldDir := dir+"-new", dir+"-old"
	ents, _ := os.ReadDir(oldDir)
	for _, e := range ents {
		aside, final := filepath.Join(oldDir, e.Name()), filepath.Join(dir, e.Name())
		if _, err := os.Lstat(final); errors.Is(err, fs.ErrNotExist) {
			log.Printf("mini-program %s: an update cut short; the version before put back", e.Name())
			if err := os.Rename(aside, final); err != nil {
				log.Printf("mini-program %s: %v", e.Name(), err)
			}
			continue
		}
		log.Printf("mini-program %s: an update cut short after it was in place; the version before removed", e.Name())
		_ = os.RemoveAll(aside)
	}
	if len(ents) > 0 {
		statefile.SyncDir(dir)
	}
	left, _ := os.ReadDir(newDir)
	for _, e := range left {
		log.Printf("mini-program %s: an install cut short while unpacking; removed", e.Name())
		_ = os.RemoveAll(filepath.Join(newDir, e.Name()))
	}
}
