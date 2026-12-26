package datacrypt

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/kario-os/kario/statefile"
)

// The classes of 43-phone-partitions.md §11.3.
const (
	// None is not encrypted: read earliest at boot, or where keys come from.
	None = "none"
	// DE is the device class, opened at boot.
	DE = "de"
	// CE is the credential class, opened by the first correct lock screen
	// PIN after a boot.
	CE = "ce"
)

//go:embed classes.txt
var classesText string

// Dir is a directory of the list under the state directory: its class and
// the units using it, which are held back where it is not as listed, but
// those in Unheld.
type Dir struct {
	Path  string
	Class string
	Units []string
	// Unheld use it and are never held back for it (-name in the list):
	// where it is not as listed that is said (Result.Unheld) and they
	// start, as phone-telephonyd must for emergency calls.
	Unheld []string
}

// Classes is the list built into the image (classes.txt).
func Classes() []Dir {
	dirs, err := ParseClasses(classesText)
	if err != nil {
		panic("classes.txt: " + err.Error())
	}
	return dirs
}

var unitName = regexp.MustCompile(`^[a-z0-9][a-z0-9_.@-]*\.(service|socket)$`)

// ParseClasses reads a list: per line a directory under the state
// directory, or "../name" for one beside it in the data directory
// (/var/lib), its class and the units using it; # starts a comment. A
// directory's parents come before it, unencrypted: whatever is made in an
// encrypted directory takes its policy. A template service
// (name@.service) stands for its instances, whose drop-in
// (phone-datakeys.conf, the template's) finds it held as %p@.service;
// that drop-in names no template socket. A unit written -name is never
// held back for the line's directory (Dir.Unheld).
func ParseClasses(text string) ([]Dir, error) {
	var dirs []Dir
	class := map[string]string{}
	for n, line := range strings.Split(text, "\n") {
		line, _, _ = strings.Cut(line, "#")
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		bad := func(format string, a ...any) error {
			return fmt.Errorf("line %d: %s", n+1, fmt.Sprintf(format, a...))
		}
		if len(f) < 2 {
			return nil, bad("a directory without its class")
		}
		d := Dir{Path: f[0], Class: f[1]}
		for _, u := range f[2:] {
			if name, unheld := strings.CutPrefix(u, "-"); unheld {
				d.Unheld = append(d.Unheld, name)
			} else {
				d.Units = append(d.Units, u)
			}
		}
		if rel, beside := strings.CutPrefix(d.Path, "../"); beside && (rel == "." || !filepath.IsLocal(rel) || strings.ContainsRune(rel, '/')) ||
			!beside && (d.Path == "." || !filepath.IsLocal(d.Path) || filepath.Clean(d.Path) != d.Path) {
			return nil, bad("%q is neither a clean path under the state directory nor ../ and a name", d.Path)
		}
		if d.Class != None && d.Class != DE && d.Class != CE {
			return nil, bad("class %q is not %s, %s or %s", d.Class, None, DE, CE)
		}
		if _, dup := class[d.Path]; dup {
			return nil, bad("%s twice", d.Path)
		}
		for p := filepath.Dir(d.Path); p != "." && p != ".."; p = filepath.Dir(p) {
			c, ok := class[p]
			if !ok {
				return nil, bad("%s before its parent %s", d.Path, p)
			}
			if c != None {
				return nil, bad("%s under %s, which is encrypted (%s)", d.Path, p, c)
			}
		}
		for _, u := range slices.Concat(d.Units, d.Unheld) {
			if !unitName.MatchString(u) {
				return nil, bad("%q is not a service or socket unit", u)
			}
			if strings.HasSuffix(u, "@.socket") {
				return nil, bad("%q is a template socket: only a template service's instances are held back", u)
			}
			if slices.Contains(d.Units, u) && slices.Contains(d.Unheld, u) {
				return nil, bad("%s both held back and not", u)
			}
		}
		class[d.Path] = d.Class
		dirs = append(dirs, d)
	}
	return dirs, nil
}

// Key is a class's key as Apply takes it: its identifier, or why there is
// none.
type Key struct {
	ID  Identifier
	Err error
}

// DirResult is what Apply or Check found of a listed directory.
type DirResult struct {
	Dir
	// Made: Apply made it or set its policy.
	Made bool
	// Waiting: ApplyWhileMoving found it unencrypted with files in it,
	// still to move (Move).
	Waiting bool
	// Problem is why it is not as listed, "" where it is.
	Problem string
}

// Result is what Apply or Check found.
type Result struct {
	Dirs []DirResult
	// Held are the units held back, each with the problem of the first
	// directory holding it.
	Held map[string]string
	// Unheld are the units of a directory not as listed that the list
	// never holds back for it, each with the first such problem.
	Unheld map[string]string
}

// OK: every listed directory is as listed.
func (r Result) OK() bool {
	return !slices.ContainsFunc(r.Dirs, func(d DirResult) bool { return d.Problem != "" })
}

// Apply makes the listed directories missing under stateDir and sets the
// policies of the encrypted ones (and of those listed encrypted that are
// there empty and unencrypted), then checks each against the list: a
// directory not as listed (another policy, unencrypted with files in it,
// not a directory) is not touched, nor is anything under it, and the units
// using them are held. crypt is the board's (PolicyFor); keys are by class.
func Apply(k Kernel, stateDir string, dirs []Dir, crypt string, keys map[string]Key) Result {
	return walk(k, stateDir, dirs, crypt, keys, true, false)
}

// ApplyWhileMoving is Apply while the owner's request to move the
// directories into their classes is not done (Move): one listed
// encrypted that is there unencrypted with files in it (Unmoved) is
// Waiting, touched by nothing and holding back no unit, as on the phone
// before the request.
func ApplyWhileMoving(k Kernel, stateDir string, dirs []Dir, crypt string, keys map[string]Key) Result {
	return walk(k, stateDir, dirs, crypt, keys, true, true)
}

// Check is Apply making nothing: a missing directory is a problem.
func Check(k Kernel, stateDir string, dirs []Dir, crypt string, keys map[string]Key) Result {
	return walk(k, stateDir, dirs, crypt, keys, false, false)
}

func walk(k Kernel, stateDir string, dirs []Dir, crypt string, keys map[string]Key, apply, moving bool) Result {
	r := Result{Held: map[string]string{}, Unheld: map[string]string{}}
	top := ""
	if apply {
		if err := os.MkdirAll(stateDir, 0o711); err != nil {
			top = err.Error()
		}
	}
	if top == "" {
		if err := CheckPlain(k, stateDir, "."); err != nil {
			top = err.Error()
		}
	}
	bad := map[string]bool{}
	for _, d := range dirs {
		res := DirResult{Dir: d}
		switch {
		case top != "":
			res.Problem = top
		case badParent(bad, d.Path) != "":
			res.Problem = "under " + badParent(bad, d.Path) + ", which is not as listed"
		case moving && d.Class != None && unmoved(k, filepath.Join(stateDir, d.Path)):
			res.Waiting = true
		case moving && HalfMoved(filepath.Join(stateDir, d.Path)):
			res.Problem = "its move stopped between its two renames: the next boot goes on with it"
		default:
			res.Made, res.Problem = one(k, filepath.Join(stateDir, d.Path), d.Class, crypt, keys, apply)
		}
		if res.Problem != "" {
			bad[d.Path] = true
			for _, u := range d.Units {
				if _, ok := r.Held[u]; !ok {
					r.Held[u] = d.Path + ": " + res.Problem
				}
			}
			for _, u := range d.Unheld {
				if _, ok := r.Unheld[u]; !ok {
					r.Unheld[u] = d.Path + ": " + res.Problem
				}
			}
		}
		r.Dirs = append(r.Dirs, res)
	}
	return r
}

func unmoved(k Kernel, path string) bool {
	left, err := Unmoved(k, path)
	return err == nil && left
}

// HalfMoved: path is missing beside its move's new or old directory: made
// anew there, it would stop the move from going on.
func HalfMoved(path string) bool {
	return !exists(path) && (exists(path+newSuffix) || exists(path+oldSuffix))
}

func badParent(bad map[string]bool, path string) string {
	for p := filepath.Dir(path); p != "."; p = filepath.Dir(p) {
		if bad[p] {
			return p
		}
	}
	return ""
}

// one applies or checks path, listed in class.
func one(k Kernel, path, class, crypt string, keys map[string]Key, apply bool) (made bool, problem string) {
	var want Policy
	if class != None {
		key, ok := keys[class]
		switch {
		case !ok:
			return false, "no " + class + " key"
		case key.Err != nil:
			return false, "no " + class + " key: " + key.Err.Error()
		}
		p, err := PolicyFor(crypt, key.ID)
		if err != nil {
			return false, err.Error()
		}
		want = p
	}
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist) && apply:
		if err := os.Mkdir(path, 0o700); err != nil {
			return false, err.Error()
		}
		if class != None {
			if err := k.SetPolicy(path, want); err != nil {
				return true, err.Error()
			}
		}
		return true, ""
	case errors.Is(err, fs.ErrNotExist):
		return false, "missing"
	case err != nil:
		return false, err.Error()
	case fi.Mode()&fs.ModeSymlink != 0:
		return false, "a symbolic link"
	case !fi.IsDir():
		return false, "not a directory"
	}
	got, err := k.Policy(path)
	switch {
	case err == nil && class == None:
		return false, "encrypted (" + got.String() + "), listed as " + None
	case err == nil && got != want:
		for c, key := range keys {
			if c != class && key.Err == nil && got.Key == key.ID {
				return false, "encrypted with the " + c + " key, listed as " + class
			}
		}
		return false, "encrypted (" + got.String() + "), listed as " + class + " (" + want.String() + ")"
	case err == nil:
		return false, ""
	case !errors.Is(err, ErrNotEncrypted):
		return false, err.Error()
	case class == None:
		return false, ""
	}
	empty, err := isEmpty(path)
	switch {
	case err != nil:
		return false, err.Error()
	case !empty:
		return false, "not encrypted and not empty, listed as " + class
	case !apply:
		return false, "not encrypted, listed as " + class
	}
	if err := k.SetPolicy(path, want); err != nil {
		return false, err.Error()
	}
	return true, ""
}

func isEmpty(dir string) (bool, error) {
	f, err := os.Open(dir)
	if err != nil {
		return false, err
	}
	defer f.Close()
	_, err = f.Readdirnames(1)
	if err == io.EOF {
		return true, nil
	}
	return false, err
}

// CheckPlain checks that stateDir and each directory there is of rel's
// path under it are unencrypted directories, those under it not links:
// where the data keys are written before the list is applied
// (keystore.DataKeysDir).
func CheckPlain(k Kernel, stateDir, rel string) error {
	fi, err := os.Stat(stateDir)
	if err == nil && !fi.IsDir() {
		err = fmt.Errorf("%s is not a directory", stateDir)
	}
	if err != nil {
		return err
	}
	path, parts := stateDir, []string{""}
	if rel = filepath.Clean(rel); rel != "." {
		parts = append(parts, strings.Split(rel, string(filepath.Separator))...)
	}
	for _, part := range parts {
		if part != "" {
			path = filepath.Join(path, part)
			fi, err := os.Lstat(path)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				return nil
			case err != nil:
				return err
			case !fi.IsDir():
				return fmt.Errorf("%s is not a directory", path)
			}
		}
		switch p, err := k.Policy(path); {
		case err == nil:
			return fmt.Errorf("%s is encrypted (%s)", path, p)
		case !errors.Is(err, ErrNotEncrypted):
			return err
		}
	}
	return nil
}

// HeldDir is where Hold leaves a file for each unit held back, with the
// reason in it; the units' drop-in (phone-datakeys.conf) has the condition
// that their file is missing. phone-datakeys leaves it only where its
// start succeeded: the data locked screen (phone-datalocked.service)
// starts where it is missing too.
func HeldDir(runDir string) string { return filepath.Join(runDir, "datakeys", "held") }

// Started: phone-datakeys started at this boot, which holds back units
// through HeldDir(runDir) and always makes it: only the image of a board
// whose data is encrypted has phone-datakeys.
func Started(runDir string) bool {
	fi, err := os.Stat(HeldDir(runDir))
	return err == nil && fi.IsDir()
}

// UnheldDir is where Hold leaves a file for each unit of a directory not
// as listed that the list never holds back (Result.Unheld), with the
// reason in it; no drop-in looks there.
func UnheldDir(runDir string) string { return filepath.Join(runDir, "datakeys", "unheld") }

// Hold leaves the files of held in HeldDir(runDir) and those of unheld in
// UnheldDir(runDir), and removes the others.
func Hold(runDir string, held, unheld map[string]string) error {
	for _, units := range []map[string]string{held, unheld} {
		for u := range units {
			if !unitName.MatchString(u) {
				return fmt.Errorf("%q is not a service or socket unit", u)
			}
		}
	}
	if err := leave(HeldDir(runDir), held); err != nil {
		return err
	}
	return leave(UnheldDir(runDir), unheld)
}

// leave makes dir hold a file for each unit of units, its reason in it,
// and no other.
func leave(dir string, units map[string]string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	old, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range old {
		if _, ok := units[e.Name()]; !ok {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	for _, u := range slices.Sorted(maps.Keys(units)) {
		if err := statefile.Write(filepath.Join(dir, u), []byte(units[u]+"\n"), 0o644); err != nil {
			return err
		}
	}
	return nil
}
