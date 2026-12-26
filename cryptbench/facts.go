package cryptbench

import (
	"bufio"
	"compress/gzip"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Mount is a line of /proc/self/mountinfo.
type Mount struct {
	Major, Minor uint32
	Point        string
	// Opts are the mount's own options (rw, nosuid, relatime...), Super
	// the file system's (rw, inlinecrypt...).
	Opts   []string
	FSType string
	Source string
	Super  []string
}

// Inline: the file system is mounted with inlinecrypt.
func (m Mount) Inline() bool { return slices.Contains(m.Super, "inlinecrypt") }

func (m Mount) String() string {
	return fmt.Sprintf("%s (%s on %s, %s, inlinecrypt %s)", m.Point, m.FSType, m.Source, strings.Join(m.Opts, ","), onOff(m.Inline()))
}

// unescape undoes mountinfo's octal escapes (\040 for a space).
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+4 <= len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// ParseMountinfo reads /proc/self/mountinfo (proc(5)).
func ParseMountinfo(text string) ([]Mount, error) {
	var ms []Mount
	for n, line := range strings.Split(strings.TrimSpace(text), "\n") {
		f := strings.Fields(line)
		sep := slices.Index(f, "-")
		if sep < 6 || len(f) < sep+4 {
			return nil, fmt.Errorf("mountinfo line %d: %q", n+1, line)
		}
		maj, min, ok := strings.Cut(f[2], ":")
		a, err1 := strconv.ParseUint(maj, 10, 32)
		b, err2 := strconv.ParseUint(min, 10, 32)
		if !ok || err1 != nil || err2 != nil {
			return nil, fmt.Errorf("mountinfo line %d: device %q", n+1, f[2])
		}
		ms = append(ms, Mount{Major: uint32(a), Minor: uint32(b), Point: unescape(f[4]), Opts: strings.Split(f[5], ","),
			FSType: f[sep+1], Source: unescape(f[sep+2]), Super: strings.Split(f[sep+3], ",")})
	}
	return ms, nil
}

// MountOf is the mount of path on the device major:minor: the one whose
// mount point is the longest that holds path (a bind mount of the same
// file system elsewhere is not it).
func MountOf(ms []Mount, major, minor uint32, path string) (Mount, bool) {
	best, found := Mount{}, false
	for _, m := range ms {
		if m.Major != major || m.Minor != minor {
			continue
		}
		if m.Point != "/" && path != m.Point && !strings.HasPrefix(path, m.Point+"/") {
			continue
		}
		if !found || len(m.Point) > len(best.Point) {
			best, found = m, true
		}
	}
	return best, found
}

// DiskCrypto is a disk's inline encryption as the block layer shows it
// (/sys/block/<disk>/queue/crypto, Documentation/ABI/stable/sysfs-block).
type DiskCrypto struct {
	Disk string
	// Has: the disk has a crypto profile.
	Has bool
	// Modes: each mode's data unit sizes, a bit per size.
	Modes      map[string]uint64
	MaxDunBits int
	Keyslots   int
}

// ContentsMode is the policy's contents mode as blk-crypto names it.
const ContentsMode = "AES-256-XTS"

// DataUnit is the data unit fscrypt uses on Kario's ext4 (its block).
const DataUnit = 4096

// Supports: the engine takes mode with data units of du bytes and DUNs of
// dunBits bits, as fscrypt asks of it (fs/crypto/inline_crypt.c).
func (c DiskCrypto) Supports(mode string, du uint64, dunBits int) bool {
	return c.Has && c.Modes[mode]&du != 0 && c.MaxDunBits >= dunBits && c.Keyslots > 0
}

func (c DiskCrypto) String() string {
	if !c.Has {
		return c.Disk + ": no inline encryption (no queue/crypto)"
	}
	var modes []string
	for _, m := range slices.Sorted(maps.Keys(c.Modes)) {
		modes = append(modes, fmt.Sprintf("%s %#x", m, c.Modes[m]))
	}
	return fmt.Sprintf("%s: modes %s, max_dun_bits %d, num_keyslots %d", c.Disk, strings.Join(modes, ", "), c.MaxDunBits, c.Keyslots)
}

func readInt(path string) (int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(b)))
}

// ReadDiskCrypto reads disk's crypto profile under root.
func ReadDiskCrypto(root, disk string) (DiskCrypto, error) {
	c := DiskCrypto{Disk: disk}
	dir := filepath.Join(root, "sys", "block", disk, "queue", "crypto")
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return c, nil
	} else if err != nil {
		return c, err
	}
	c.Has, c.Modes = true, map[string]uint64{}
	var err error
	if c.MaxDunBits, err = readInt(filepath.Join(dir, "max_dun_bits")); err != nil {
		return c, err
	}
	if c.Keyslots, err = readInt(filepath.Join(dir, "num_keyslots")); err != nil {
		return c, err
	}
	ents, err := os.ReadDir(filepath.Join(dir, "modes"))
	if err != nil {
		return c, err
	}
	for _, e := range ents {
		b, err := os.ReadFile(filepath.Join(dir, "modes", e.Name()))
		if err != nil {
			return c, err
		}
		v, err := strconv.ParseUint(strings.TrimSpace(string(b)), 0, 64)
		if err != nil {
			return c, fmt.Errorf("%s: %w", e.Name(), err)
		}
		c.Modes[e.Name()] = v
	}
	return c, nil
}

// Block is a block device as sysfs has it.
type Block struct {
	// Name is the device's (sda17, loop0), Disk the whole disk's (sda).
	Name, Disk string
	// PartName is a partition's name in the partition table.
	PartName string
	// Sectors is its size in 512-byte sectors.
	Sectors int64
}

// BlockOf reads the block device major:minor under root.
func BlockOf(root string, major, minor uint32) (Block, error) {
	dir, err := filepath.EvalSymlinks(filepath.Join(root, "sys", "dev", "block", fmt.Sprintf("%d:%d", major, minor)))
	if err != nil {
		return Block{}, err
	}
	b := Block{Name: filepath.Base(dir), Disk: filepath.Base(dir)}
	if _, err := os.Stat(filepath.Join(dir, "partition")); err == nil {
		b.Disk = filepath.Base(filepath.Dir(dir))
	}
	if u, err := os.ReadFile(filepath.Join(dir, "uevent")); err == nil {
		for _, l := range strings.Split(string(u), "\n") {
			if v, ok := strings.CutPrefix(l, "PARTNAME="); ok {
				b.PartName = v
			}
		}
	}
	if n, err := readInt(filepath.Join(dir, "size")); err == nil {
		b.Sectors = int64(n)
	}
	return b, nil
}

// Tristate is a fact that may not be readable.
type Tristate int

const (
	Unknown Tristate = iota
	Yes
	No
)

func (t Tristate) String() string {
	switch t {
	case Yes:
		return "yes"
	case No:
		return "no"
	}
	return "unknown"
}

// Fallback: the kernel has blk-crypto-fallback, which inlinecrypt uses on
// a disk without an engine: its configuration (/proc/config.gz) says, or
// else its symbols are in /proc/kallsyms. Where, too.
func Fallback(root string) (Tristate, string) {
	if f, err := os.Open(filepath.Join(root, "proc", "config.gz")); err == nil {
		defer f.Close()
		if z, err := gzip.NewReader(f); err == nil {
			s := bufio.NewScanner(z)
			for s.Scan() {
				if s.Text() == "CONFIG_BLK_INLINE_ENCRYPTION_FALLBACK=y" {
					return Yes, "/proc/config.gz"
				}
			}
			if s.Err() == nil {
				return No, "/proc/config.gz"
			}
		}
	}
	f, err := os.Open(filepath.Join(root, "proc", "kallsyms"))
	if err != nil {
		return Unknown, "neither /proc/config.gz nor /proc/kallsyms"
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if strings.HasSuffix(s.Text(), " blk_crypto_fallback_bio_prep") {
			return Yes, "/proc/kallsyms"
		}
	}
	if s.Err() != nil {
		return Unknown, "/proc/kallsyms: " + s.Err().Error()
	}
	return No, "/proc/kallsyms"
}

// DunBits is the DUN size a policy's IV flag asks of an engine
// (fscrypt_get_dun_bytes).
func DunBits(crypt string) int {
	if crypt == "iv_ino_lblk_32" {
		return 32
	}
	return 64
}

// Expected is the path fscrypt takes for a file whose policy has crypt's
// flag, on a file system mounted with inlinecrypt or not, on disk with
// fallback (fscrypt_select_encryption_impl).
func Expected(inline bool, disk DiskCrypto, fallback Tristate, crypt string) Path {
	switch {
	case !inline:
		return PathCPU
	case disk.Supports(ContentsMode, DataUnit, DunBits(crypt)):
		return PathNative
	case fallback == Yes:
		return PathFallback
	case fallback == No:
		return PathCPU
	}
	return PathUnknown
}

// fscrypt logs once a boot how each mode is first used
// (fs/crypto/keysetup.c, inline_crypt.c).
var usingLine = regexp.MustCompile(`fscrypt: (\S+) using (blk-crypto \(native\)|blk-crypto-fallback|implementation "[^"]*")`)

// Logged is each path the kernel log says fscrypt took for the contents
// mode, with its line.
func Logged(log []string) map[Path]string {
	paths := map[Path]string{}
	for _, l := range log {
		m := usingLine.FindStringSubmatch(l)
		if m == nil || m[1] != ContentsMode {
			continue
		}
		p := PathCPU
		switch m[2] {
		case "blk-crypto (native)":
			p = PathNative
		case "blk-crypto-fallback":
			p = PathFallback
		}
		paths[p] = strings.TrimSpace(l[strings.Index(l, "fscrypt:"):])
	}
	return paths
}

// The ICE driver's lines (drivers/soc/qcom/ice.c, the UFS host's):
// found, and each way it turns inline encryption off.
var (
	iceFound = regexp.MustCompile(`Found QC Inline Crypto Engine`)
	iceBad   = regexp.MustCompile(`ICE SCM interface not found|Disabling inline encryption support|Unsupported ICE version|Fuses are blown|qcom[-_]ice.*(failed|error)`)
	iceAny   = regexp.MustCompile(`(?i)qcom[-_]ice|Inline Crypto Engine|HWKM|inline encryption`)
)

// ICEDriver is the check ice.driver of the kernel log's ICE lines and the
// devices qcom-ice has bound under root.
func ICEDriver(log []string, root string) Item {
	var found, bad, other []string
	for _, l := range log {
		switch {
		case iceBad.MatchString(l):
			bad = append(bad, l)
		case iceFound.MatchString(l):
			found = append(found, l)
		case iceAny.MatchString(l):
			other = append(other, l)
		}
	}
	var bound []string
	if ents, err := os.ReadDir(filepath.Join(root, "sys", "bus", "platform", "drivers", "qcom-ice")); err == nil {
		for _, e := range ents {
			if strings.Contains(e.Name(), ".") {
				bound = append(bound, e.Name())
			}
		}
	}
	ev := slices.Concat(found, bad, other)
	if len(bound) > 0 {
		ev = append(ev, "qcom-ice bound: "+strings.Join(bound, " "))
	}
	switch {
	case len(bad) > 0:
		return Item{ID: "ice.driver", Result: Fail, What: "the ICE driver turned inline encryption off (docs/43 §11.7: stay on the CPU)", Evidence: ev}
	case len(found) > 0:
		return Item{ID: "ice.driver", Result: Pass, What: "the ICE driver found the engine", Evidence: ev}
	}
	return Item{ID: "ice.driver", Result: Skip, What: "no ICE in this boot's kernel log: not a Qualcomm board, or its ICE is off", Evidence: ev}
}

// ICEModes is the check ice.modes of the data file system's disk.
func ICEModes(c DiskCrypto, crypt string, fallback Tristate, where string) Item {
	fb := map[Tristate]string{Yes: "the kernel has blk-crypto-fallback", No: "the kernel has no blk-crypto-fallback",
		Unknown: "whether the kernel has blk-crypto-fallback could not be read"}[fallback]
	switch {
	case !c.Has:
		return Item{ID: "ice.modes", Result: Skip, What: c.Disk + " has no inline encryption engine (no queue/crypto)", Evidence: []string{fb + " (" + where + ")"}}
	case c.Supports(ContentsMode, DataUnit, DunBits(crypt)):
		return Item{ID: "ice.modes", Result: Pass, What: fmt.Sprintf("%s's engine takes %s with %d-byte data units and %d-bit DUNs (%s)", c.Disk, ContentsMode, DataUnit, DunBits(crypt), crypt),
			Evidence: []string{c.String()}}
	}
	return Item{ID: "ice.modes", Result: Fail, What: fmt.Sprintf("%s's engine does not take %s with %d-byte data units and %d-bit DUNs (%s): inlinecrypt stays on the CPU", c.Disk, ContentsMode, DataUnit, DunBits(crypt), crypt),
		Evidence: []string{c.String(), fb + " (" + where + ")"}}
}

// PathItem is the check that the files of a measurement took want, the
// path the mount and the disk give, as the kernel log says.
func PathItem(id, where string, want Path, logged map[Path]string) Item {
	what := fmt.Sprintf("%s: the contents through %s", where, want)
	if l, ok := logged[want]; ok {
		return Item{ID: id, Result: Pass, What: what, Evidence: []string{l}}
	}
	var ev []string
	for _, p := range []Path{PathCPU, PathNative, PathFallback} {
		if l, ok := logged[p]; ok {
			ev = append(ev, l)
		}
	}
	switch want {
	case PathNative, PathFallback:
		return Item{ID: id, Result: Fail, What: what + ", but fscrypt logged no use of it", Evidence: ev}
	case PathUnknown:
		for _, p := range []Path{PathNative, PathFallback} {
			if l, ok := logged[p]; ok {
				return Item{ID: id, Result: Pass, What: fmt.Sprintf("%s: the contents through %s", where, p), Evidence: []string{l}}
			}
		}
		return Item{ID: id, Result: Skip, What: what + ": fscrypt logged no inline path, the fallback could not be read", Evidence: ev}
	}
	return Item{ID: id, Result: Skip, What: what + ", but the kernel log has no fscrypt line for it (rotated out?)", Evidence: ev}
}

// Locked is the check crypt.locked of a directory whose key was removed:
// fscrypt shows no plaintext name (want's is gone) and refuses to open a
// listed file (ENOKEY), or the policy encrypted nothing.
func Locked(names []string, want string, openErr error) Item {
	what := "without the key the file's name is hidden and its contents refused"
	ev := []string{fmt.Sprintf("listed: %s", strings.Join(names, " "))}
	if openErr != nil {
		ev = append(ev, "open: "+openErr.Error())
	} else {
		ev = append(ev, "open: no error")
	}
	switch {
	case len(names) == 0:
		return Item{ID: "crypt.locked", Result: Fail, What: what + ": the directory lists nothing", Evidence: ev}
	case slices.Contains(names, want):
		return Item{ID: "crypt.locked", Result: Fail, What: what + ": " + want + " is listed in plain", Evidence: ev}
	case openErr == nil || !isNoKey(openErr):
		return Item{ID: "crypt.locked", Result: Fail, What: what + ": the listed file did not refuse with ENOKEY", Evidence: ev}
	}
	return Item{ID: "crypt.locked", Result: Pass, What: what, Evidence: ev}
}
