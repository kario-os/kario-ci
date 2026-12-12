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

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/statefile"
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

func (h *host) roots() pkg.Roots {
	code, _ := os.Getwd()
	return pkg.LoadRoots(filepath.Join(code, "trust"), filepath.Join(h.app.DataDir, "trust"))
}

func (h *host) installedDir() string { return filepath.Join(h.app.DataDir, "mp") }

// loadInstalled adds the installed programs whose files still verify.
func (h *host) loadInstalled() {
	h.rejected = nil
	recoverInstalled(h.installedDir())
	entries, _ := os.ReadDir(h.installedDir())
	roots := h.roots()
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(h.installedDir(), e.Name())
		if err := pkg.VerifyDir(dir, roots); err != nil {
			log.Printf("mini-program %s not loaded: %v", e.Name(), err)
			h.rejected = append(h.rejected, e.Name())
			continue
		}
		p, err := readProgram(dir, e.Name())
		if err != nil {
			log.Printf("mini-program %s: %v", e.Name(), err)
			h.rejected = append(h.rejected, e.Name())
			continue
		}
		h.progs = append(h.progs, p)
	}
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
// says, one line each, what happened.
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
			out = append(out, tr.T("%s failed verification", filepath.Base(path)))
			continue
		}
		added[id] = true
		out = append(out, tr.T("Added \"%s\"", name))
	}
	old := h.progs
	h.progs = nil
	if err := h.load(); err != nil {
		log.Print(err)
	}
	h.keepRunning(old, added)
	return out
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
