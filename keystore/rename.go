package keystore

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kario-os/kario/statefile"
)

// Rename moves every key of from, an origin an app hosts ("app/origin"), to
// to, another origin of the same app: a web page's keys from its identity
// of before 2026-12-18 to its origin's (shell/webkeymove.go). Each is made
// over for to by the backend (RebindAppKey), its private half never
// leaving it and its public half the same, so a server that enrolled the
// key knows it again; a proof names to. Of an alias both have, the key
// made last stays: a second key of one alias for one page is one it made
// after a change of its identity hid the first, and the one its server
// enrolled last. from has nothing left after: a key the backend did not
// make for from signs for nobody and goes, as does what from sealed with,
// bound to its name. A from with no keys is no error. Rename returns the
// aliases moved, sorted; after an error, those moved so far, the others
// still from's.
func (s *Store) Rename(from, to string) ([]string, error) {
	if err := CheckIdentity(from); err != nil {
		return nil, err
	}
	if err := CheckIdentity(to); err != nil {
		return nil, err
	}
	app, _, hosted := strings.Cut(from, "/")
	toApp, _, toHosted := strings.Cut(to, "/")
	switch {
	case !hosted || !toHosted || app != toApp:
		return nil, errors.New("keys move only between two origins one app hosts")
	case from == to:
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	src, err := s.keyDir(from)
	if err != nil {
		return nil, err
	}
	dst, err := s.keyDir(to)
	if err != nil {
		return nil, err
	}
	if src == dst {
		return nil, errors.New("both origins' keys live in one directory")
	}
	ents, err := os.ReadDir(src)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var moved []string
	for _, e := range ents {
		alias, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !safeName.MatchString(alias) || !e.Type().IsRegular() {
			continue
		}
		did, err := s.moveKey(from, to, src, dst, alias)
		if err != nil {
			return moved, err
		}
		if did {
			moved = append(moved, alias)
		}
	}
	if err := os.RemoveAll(src); err != nil {
		return moved, err
	}
	statefile.SyncDir(filepath.Dir(src))
	slices.Sort(moved)
	return moved, nil
}

// moveKey moves from's key alias, in src, to to, in dst, unless dst has
// one of its own made after it; whether it did. A key file that does not
// parse, or a key the backend did not make for from, it leaves for Rename
// to delete. Call with s.mu held.
func (s *Store) moveKey(from, to, src, dst, alias string) (bool, error) {
	path, target := filepath.Join(src, alias+".json"), filepath.Join(dst, alias+".json")
	fi, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	var k appKey
	if err := json.Unmarshal(raw, &k); err != nil {
		s.log("keys of %s: key %s does not parse (%v): not moved to %s", from, alias, err, to)
		return false, nil
	}
	if have, err := os.Stat(target); err == nil && !have.ModTime().Before(fi.ModTime()) {
		s.log("keys of %s: key %s not moved: %s has one made after it", from, alias, to)
		return false, nil
	}
	made, err := s.be.RebindAppKey(k.Alg, AppKey{Blob: k.Priv, Pub: k.Pub, Cert: k.Cert},
		KeyCert{App: from, Alias: alias, UserAuth: k.UserAuth, Bio: k.Bio}, to)
	if errors.Is(err, ErrForeignKey) {
		s.log("keys of %s: key %s not moved to %s: %v", from, alias, to, err)
		return false, nil
	}
	if err != nil {
		return false, err
	}
	k.Priv, k.Pub, k.Cert = made.Blob, made.Pub, made.Cert
	if err := writeJSON(target, k); err != nil {
		return false, err
	}
	return true, os.Chtimes(target, fi.ModTime(), fi.ModTime())
}
