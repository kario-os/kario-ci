package appstore

import (
	"bufio"
	"cmp"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/statefile"
)

// What a download gets besides the whole package, a package thinned for an
// architecture or a delta, is made once from the packages and kept beside
// them, in packages/<id>/<version>.served/: <arch>.phoneapp and
// from-<version>-<arch>.delta ("all" for no architecture). Downloads read
// it from the disk, so their memory does not grow with the package.
const servedSuffix = ".served"

// errDropped: what was made for the app's downloads was dropped
// (dropServed) since the request read the generation it holds.
var errDropped = errors.New("the app's packages changed")

// offeredNow: the catalogue offers that version of the app, its release or
// the previous one of a staged rollout; s.mu held.
func (s *Server) offeredNow(id, version string) bool {
	e, ok := s.catalog[id]
	return ok && (e.Version == version || e.Previous != nil && e.Previous.Version == version)
}

// servedGenOf is the generation of what was made for the app's downloads,
// which dropServed raises.
func (s *Server) servedGenOf(id string) uint64 {
	s.servedMu.Lock()
	defer s.servedMu.Unlock()
	return s.servedGen[id]
}

// download is GET /v1/packages/{id}/{version}, of a version the catalogue
// offers: the delta from the version "from" when the store has that
// version's package and the delta is the smaller, else the package, each
// thinned for the device's "arch" when it says one (the catalogue's
// "thinned" digest). It answers Range and HEAD requests.
func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	id, version := r.PathValue("id"), r.PathValue("version")
	s.mu.Lock()
	e := s.catalog[id]
	offered := s.offeredNow(id, version)
	var refused error
	code := 0
	if offered && e.Paid {
		code, refused = s.mayDownload(r, id)
	}
	if offered && refused == nil && e.Previous != nil && e.Version == version {
		s.downloads[id+"@"+version]++
	}
	gen := s.servedGenOf(id)
	s.mu.Unlock()
	if _, err := s.packagePath(id, version); !offered || err != nil {
		Fail(w, 404, errors.New("no such package"))
		return
	}
	if refused != nil {
		Fail(w, code, refused)
		return
	}
	arch := r.URL.Query().Get("arch")
	if !slices.Contains(pkg.Arches, arch) {
		arch = ""
	}
	from := r.URL.Query().Get("from")
	for try := 0; ; try++ {
		f, delta, err := s.served(id, version, from, arch, gen)
		if errors.Is(err, errDropped) && try < 3 {
			s.mu.Lock()
			offered, gen = s.offeredNow(id, version), s.servedGenOf(id)
			s.mu.Unlock()
			if !offered {
				Fail(w, 404, errors.New("no such package"))
				return
			}
			continue
		}
		if errors.Is(err, errDropped) {
			Fail(w, 503, err)
			return
		}
		if err != nil {
			Fail(w, 404, errors.New("no such package"))
			return
		}
		defer f.Close()
		var mod time.Time
		if st, err := f.Stat(); err == nil {
			mod = st.ModTime()
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		if delta {
			w.Header().Set("X-Phoneapp-Delta", from)
		}
		http.ServeContent(w, r, "", mod, f)
		return
	}
}

// served opens what download sends for version, and whether it is a delta.
func (s *Server) served(id, version, from, arch string, gen uint64) (*os.File, bool, error) {
	full, err := s.packagePath(id, version)
	if err != nil {
		return nil, false, err
	}
	whole, err := os.Open(full)
	if err != nil {
		return nil, false, err
	}
	defer whole.Close()
	dir := strings.TrimSuffix(full, ".phoneapp") + servedSuffix
	out, err := os.Open(full)
	if err != nil {
		return nil, false, err
	}
	if arch != "" {
		thin, err := s.result(id, filepath.Join(dir, arch+".phoneapp"), gen, func(w io.Writer) error {
			return pkg.ThinTo(w, whole, fileSize(whole), arch)
		})
		switch {
		case err == nil:
			out.Close()
			out = thin
		case errors.Is(err, errDropped):
			out.Close()
			return nil, false, err
		}
	}
	oldPath, err := s.packagePath(id, from)
	if err != nil || from == version {
		return out, false, nil
	}
	old, err := os.Open(oldPath)
	if err != nil {
		return out, false, nil
	}
	defer old.Close()
	delta, err := s.result(id, filepath.Join(dir, "from-"+from+"-"+cmp.Or(arch, "all")+".delta"), gen, func(w io.Writer) error {
		return pkg.MakeDeltaTo(w, old, fileSize(old), whole, fileSize(whole), arch)
	})
	switch {
	case errors.Is(err, errDropped):
		out.Close()
		return nil, false, err
	case err != nil:
		return out, false, nil
	case fileSize(delta) < fileSize(out):
		out.Close()
		return delta, true, nil
	}
	delta.Close()
	return out, false, nil
}

func fileSize(f *os.File) int64 {
	st, err := f.Stat()
	if err != nil {
		return math.MaxInt64
	}
	return st.Size()
}

// result opens the file at path, which mk makes first when it is not
// there: one request makes it, written whole (a temporary file beside it,
// synced, renamed into place), and the others asking for it meanwhile wait
// for that one.
func (s *Server) result(id, path string, gen uint64, mk func(io.Writer) error) (*os.File, error) {
	for {
		if f, err := os.Open(path); err == nil {
			return f, nil
		}
		s.servedMu.Lock()
		if s.servedGen[id] != gen {
			s.servedMu.Unlock()
			return nil, errDropped
		}
		if wait, busy := s.making[path]; busy {
			s.servedMu.Unlock()
			<-wait
			continue
		}
		if s.making == nil {
			s.making = map[string]chan struct{}{}
		}
		done := make(chan struct{})
		s.making[path] = done
		// Under servedMu, so that a drop removes the temporary file with
		// its directory rather than the directory coming back after it.
		err := os.MkdirAll(filepath.Dir(path), 0o700)
		var tmp *os.File
		if err == nil {
			tmp, err = os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
		}
		s.servedMu.Unlock()
		if err == nil {
			err = s.makeResult(id, path, gen, tmp, mk)
		}
		s.servedMu.Lock()
		delete(s.making, path)
		close(done)
		s.servedMu.Unlock()
		if err != nil {
			if !errors.Is(err, errDropped) {
				log.Printf("download: %s not made: %v", path, err)
			}
			return nil, err
		}
	}
}

// makeResult writes the result into tmp with mk and renames it to path,
// unless what was made for the app was dropped meanwhile.
func (s *Server) makeResult(id, path string, gen uint64, tmp *os.File, mk func(io.Writer) error) error {
	if s.makeHook != nil {
		s.makeHook(path)
	}
	start := time.Now()
	bw := bufio.NewWriterSize(tmp, 64<<10)
	err := mk(bw)
	if err == nil {
		err = bw.Flush()
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	s.servedMu.Lock()
	if err == nil && s.servedGen[id] != gen {
		err = errDropped
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	s.servedMu.Unlock()
	if err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	statefile.SyncDir(filepath.Dir(path))
	log.Printf("download: made %s in %v", path, time.Since(start).Round(time.Millisecond))
	return nil
}

// dropServed removes what was made for downloads of the app's versions
// that the catalogue offers no more (all of them once it is taken down)
// and of the versions in gone, whose packages were replaced or removed,
// and the deltas from those; s.mu held. What is being made for the app
// now is not kept (errDropped).
func (s *Server) dropServed(id string, gone ...string) {
	s.servedMu.Lock()
	defer s.servedMu.Unlock()
	if s.servedGen == nil {
		s.servedGen = map[string]uint64{}
	}
	s.servedGen[id]++
	if !safeID.MatchString(id) {
		return
	}
	dir := filepath.Join(s.dir, "packages", id)
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		version, ok := strings.CutSuffix(e.Name(), servedSuffix)
		if !ok || !e.IsDir() {
			continue
		}
		served := filepath.Join(dir, e.Name())
		if !s.offeredNow(id, version) || slices.Contains(gone, version) {
			if err := os.RemoveAll(served); err != nil {
				log.Printf("download: %s not removed: %v", served, err)
			}
			continue
		}
		for _, from := range gone {
			for _, arch := range append(slices.Clone(pkg.Arches), "all") {
				_ = os.Remove(filepath.Join(served, "from-"+from+"-"+arch+".delta"))
			}
		}
	}
}

// clearServed removes what an earlier run made for downloads: it is made
// again when asked for, from the packages there are now.
func (s *Server) clearServed() {
	dirs, _ := filepath.Glob(filepath.Join(s.dir, "packages", "*", "*"+servedSuffix))
	for _, d := range dirs {
		if err := os.RemoveAll(d); err != nil {
			log.Printf("download: %s not removed: %v", d, err)
		}
	}
}
