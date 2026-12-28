package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/kario-os/kario/adscan"
)

// Bounds of -scan's look inside archives: an aar's classes.jar is one
// level down, a framework's zip inside a release's another.
const (
	maxDepth  = 3
	maxMember = 1 << 30
	shownMax  = 25
)

// release is what -scan found in one of a directory's entries, an SDK's
// release: the list's matches and the files each is in, the URL hosts
// no entry covers and the Java packages no marker covers, each with the
// files it is in.
type release struct {
	name  string
	files int
	hits  map[string]int
	hosts map[string]int
	pkgs  map[string]int
}

var urlHostRe = regexp.MustCompile(`https?://([a-z0-9][a-z0-9-]*(\.[a-z0-9-]+)*\.[a-z]{2,})`)

// scanDir scans each file and directory in dir as one release, zip and
// gzipped tar archives in it too, and reports each.
func scanDir(s *adscan.Scanner, dir string) (string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		r := &release{name: e.Name(), hits: map[string]int{}, hosts: map[string]int{}, pkgs: map[string]int{}}
		root := filepath.Join(dir, e.Name())
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(dir, p)
			r.file(s, filepath.ToSlash(rel), raw, 0)
			return nil
		})
		if err != nil {
			return "", err
		}
		b.WriteString(r.report(s.List()))
	}
	return b.String(), nil
}

// file scans one file, or the members of an archive.
func (r *release) file(s *adscan.Scanner, name string, raw []byte, depth int) {
	if depth < maxDepth {
		if zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw))); err == nil && bytes.HasPrefix(raw, []byte("PK\x03\x04")) {
			for _, m := range zr.File {
				if m.FileInfo().IsDir() {
					continue
				}
				rc, err := m.Open()
				if err != nil {
					continue
				}
				data, err := io.ReadAll(io.LimitReader(rc, maxMember))
				rc.Close()
				if err == nil {
					r.file(s, name+"!"+m.Name, data, depth+1)
				}
			}
			return
		}
		if gz, err := gzip.NewReader(bytes.NewReader(raw)); err == nil {
			tr := tar.NewReader(gz)
			n := 0
			for {
				h, err := tr.Next()
				if err != nil {
					break
				}
				if h.Typeflag != tar.TypeReg {
					continue
				}
				data, err := io.ReadAll(io.LimitReader(tr, maxMember))
				if err != nil {
					break
				}
				n++
				r.file(s, name+"!"+h.Name, data, depth+1)
			}
			if n > 0 {
				return
			}
		}
	}
	r.files++
	for _, f := range s.File(name, raw) {
		r.hits[f.Match]++
	}
	low := bytes.ToLower(raw)
	seen := map[string]bool{}
	for _, m := range urlHostRe.FindAllSubmatch(low, -1) {
		h := string(m[1])
		if _, _, listed := s.List().Host(h); !listed && !seen[h] {
			seen[h] = true
			r.hosts[h]++
		}
	}
	if member := name[strings.LastIndexByte(name, '!')+1:]; strings.HasSuffix(member, ".class") {
		pkg := strings.ReplaceAll(path.Dir(member), "/", ".")
		if !covered(s.List(), pkg) {
			if parts := strings.Split(pkg, "."); len(parts) > 4 {
				pkg = strings.Join(parts[:4], ".")
			}
			r.pkgs[pkg]++
		}
	}
}

// covered says whether a Java package is a package marker's or inside one.
func covered(l *adscan.List, pkg string) bool {
	for _, e := range l.Entries {
		for _, m := range e.Markers {
			if pkg == m || strings.HasPrefix(pkg, m+".") {
				return true
			}
		}
	}
	return false
}

// report is a release's matches by entry, each with the entry's domains
// and markers it lacks, then the hosts and packages to review.
func (r *release) report(l *adscan.List) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %d files\n", r.name, r.files)
	found := false
	for _, e := range l.Entries {
		var hit, miss []string
		for _, m := range slices.Concat(e.Domains, e.Markers) {
			if n := r.hits[m]; n > 0 {
				hit = append(hit, fmt.Sprintf("%s (%d)", m, n))
			} else {
				miss = append(miss, m)
			}
		}
		if len(hit) == 0 {
			continue
		}
		found = true
		fmt.Fprintf(&b, "  %s [%s]\n    matched: %s\n", e.Name, e.Kind, strings.Join(hit, ", "))
		if len(miss) > 0 {
			fmt.Fprintf(&b, "    missed:  %s\n", strings.Join(miss, ", "))
		}
	}
	if !found {
		b.WriteString("  nothing on the list matched\n")
	}
	for _, c := range []struct {
		what string
		n    map[string]int
	}{{"URL hosts no entry covers", r.hosts}, {"Java packages no marker covers", r.pkgs}} {
		if len(c.n) == 0 {
			continue
		}
		keys := slices.SortedFunc(maps.Keys(c.n), func(a, b string) int {
			if c.n[a] != c.n[b] {
				return c.n[b] - c.n[a]
			}
			return strings.Compare(a, b)
		})
		var parts []string
		for i, k := range keys {
			if i == shownMax {
				parts = append(parts, fmt.Sprintf("and %d more", len(keys)-shownMax))
				break
			}
			parts = append(parts, fmt.Sprintf("%s (%d)", k, c.n[k]))
		}
		fmt.Fprintf(&b, "  %s: %s\n", c.what, strings.Join(parts, ", "))
	}
	return b.String()
}
