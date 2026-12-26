package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/kario-os/kario/adscan"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/statefile"
)

// The scans kept (scansFile): a program is scanned for advertising and
// tracking when it is installed, and at a start only when its package or
// the list (adscan.ListVersion, which a system update may change) is not
// the one it was scanned with; a refused program is kept refused, with
// what the scan found. A program's package is the SHA-256 of its
// signature file, which holds each of its files' SHA-256: a kept scan is
// used only once pkg.VerifyDir has checked the files against it. A file
// that does not read or is not the host's is ignored, its programs
// scanned again, and written anew; a program removed leaves it at the
// next load.

const scansFormat = "kario-miniapp-scans/1"

func (h *host) scansFile() string { return filepath.Join(h.app.DataDir, "mp-scans.json") }

// scans is scansFile: the scan of each installed program, by ID.
type scans struct {
	Format   string             `json:"format"`
	Programs map[string]scanned `json:"programs"`
}

// scanned is a program's scan: of which package, with which list, and
// what it found (nothing: the program is clean).
type scanned struct {
	Package string           `json:"package"`
	List    string           `json:"list"`
	Found   []adscan.Finding `json:"found,omitempty"`
}

// scanDir scans the program installed in dir (tests count the scans).
var scanDir = func(dir string) ([]adscan.Finding, error) { return adscan.Default().Dir(os.DirFS(dir)) }

// scanPackage scans the files of a package being added (tests hold it).
var scanPackage = func(files map[string][]byte) []adscan.Finding { return adscan.Default().Files(files) }

// listVersion is the list's version scans are kept with (tests change
// it).
var listVersion = adscan.ListVersion

// readScans is the scans kept, by program ID; whole is false when the
// file is there but does not read or is not the host's.
func (h *host) readScans() (kept map[string]scanned, whole bool) {
	var f scans
	_, err := statefile.ReadJSON(h.scansFile(), &f)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]scanned{}, true
	}
	if err == nil {
		err = f.check()
	}
	if err != nil {
		log.Printf("mini-program scans: %s ignored, its programs scanned again: %v", h.scansFile(), err)
		return map[string]scanned{}, false
	}
	if f.Programs == nil {
		f.Programs = map[string]scanned{}
	}
	return f.Programs, true
}

func (f scans) check() error {
	if f.Format != scansFormat {
		return fmt.Errorf("format %q, not %s", f.Format, scansFormat)
	}
	kinds := []string{adscan.KindAds, adscan.KindTracking, adscan.KindUnscanned}
	for id, s := range f.Programs {
		sum, err := hex.DecodeString(s.Package)
		if err != nil || len(sum) != sha256.Size || s.List == "" ||
			slices.ContainsFunc(s.Found, func(x adscan.Finding) bool { return x.File == "" || !slices.Contains(kinds, x.Kind) }) {
			return fmt.Errorf("%s: not a scan", id)
		}
	}
	return nil
}

// scanInstalled is the scan of the program installed in dir: kept, when
// it is of the same package with the same list, a new one otherwise.
func scanInstalled(dir string, kept scanned) (scanned, error) {
	sum, err := packageSum(dir)
	if err != nil {
		return scanned{}, err
	}
	if kept.holds(sum) {
		return kept, nil
	}
	found, err := scanDir(dir)
	return scanned{Package: sum, List: listVersion(), Found: found}, err
}

// holds is whether s is a scan of the package sum with the list of now.
func (s scanned) holds(sum string) bool { return s.Package == sum && s.List == listVersion() }

// packageSum is the SHA-256 of the signature of the package installed in
// dir.
func packageSum(dir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(pkg.SigPath)))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// keepScans writes now, the scans of the programs installed, over the
// file read as kept, unless it holds them already.
func (h *host) keepScans(now, kept map[string]scanned, whole bool) {
	same := func(a, b scanned) bool {
		return a.Package == b.Package && a.List == b.List && slices.Equal(a.Found, b.Found)
	}
	if whole && maps.EqualFunc(now, kept, same) {
		return
	}
	raw, _ := json.Marshal(scans{Format: scansFormat, Programs: now})
	if err := statefile.Write(h.scansFile(), raw, 0o600); err != nil {
		log.Printf("mini-program scans: %v", err)
	}
}

// keepInstalled keeps install's scan of the program id it put in dir,
// which found nothing.
func (h *host) keepInstalled(id, dir string) {
	sum, err := packageSum(dir)
	if err != nil {
		log.Printf("mini-program %s: %v", id, err)
		return
	}
	kept, whole := h.readScans()
	now := maps.Clone(kept)
	now[id] = scanned{Package: sum, List: listVersion()}
	h.keepScans(now, kept, whole)
}
