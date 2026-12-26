package cryptbench

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/datacrypt"
)

// Options are a run's.
type Options struct {
	// Dir is the run's directory on the data file system: its key,
	// the references it leaves and the reports.
	Dir string
	// Size is the sequential file's, Random the random 4 KiB ops', Ref
	// a reference's.
	Size   int64
	Random int
	Ref    int64
	// Crypt is the policy's IV flag (a board file's [storage] crypt).
	Crypt string
	// Scratch is a block device the run may wipe: a loop device or a
	// partition named metadata. Loop, if not 0, is the size of a file on
	// Dir it is made on instead.
	Scratch string
	Loop    int64
	// ScratchAt is where the scratch file system is mounted.
	ScratchAt string
	// RemountInline remounts the data file system with inlinecrypt and
	// measures again.
	RemountInline bool
	// KeepKey leaves the run's key in the data file system and does not
	// evict the references' inodes before reading them in the next run.
	KeepKey bool
}

// The files under Options.Dir.
const (
	keyFile  = "key"
	refsDir  = "refs"
	refsList = "refs.txt"
	plainDir = "plain"
	classDir = "device-class"
	loopFile = "loop.img"
	// InlineAtBoot, under Options.Dir, has phone-cryptbench-inline.service
	// remount the data file system with inlinecrypt at boot.
	InlineAtBoot = "inline-at-boot"
)

// reserve is what a run leaves free on the data file system; a loop
// device's file is sparse and holds no more than the run writes to it.
const reserve = 64 << 20

type run struct {
	e        *Env
	o        Options
	rep      *Report
	raw      []byte
	id       datacrypt.Identifier
	pol      datacrypt.Policy
	added    map[string]bool
	keep     string
	fallback Tristate
	fbWhere  string
	boot     string
}

// Run checks and measures as o says.
func Run(e *Env, o Options) *Report {
	r := &run{e: e, o: o, rep: &Report{}, added: map[string]bool{}, boot: e.read("proc", "sys", "kernel", "random", "boot_id")}
	r.fallback, r.fbWhere = Fallback(e.Root)
	defer r.removeKeys()
	r.main()
	return r.rep
}

func short(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func (r *run) head(format string, a ...any) {
	r.rep.Head = append(r.rep.Head, fmt.Sprintf(format, a...))
}

func (r *run) main() {
	e, o := r.e, r.o
	r.head("phone-cryptbench %s: Linux %s, %s, boot %s", e.Now().Format(time.RFC3339), e.read("proc", "sys", "kernel", "osrelease"), r.board(), short(r.boot))
	r.head("policy: v2, contents %s, names AES-256-CTS, PAD_32, %s (43-phone-partitions.md §11.2); %d MiB sequential in 1 MiB chunks, %d random 4 KiB ops at queue depth 1, caches dropped before each read",
		ContentsMode, strings.ToUpper(o.Crypt), o.Size>>20, o.Random)
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		r.rep.add("data.mount", Fail, "no directory for the run", err.Error())
		return
	}
	dm, err := e.MountOf(o.Dir)
	if err != nil {
		r.rep.add("data.mount", Fail, "the data file system is not found", err.Error())
		return
	}
	blk, err := BlockOf(e.Root, dm.Major, dm.Minor)
	if err != nil {
		blk = Block{Name: fmt.Sprintf("%d:%d", dm.Major, dm.Minor), Disk: "?"}
	}
	dc, err := ReadDiskCrypto(e.Root, blk.Disk)
	if err != nil {
		r.head("%s's queue/crypto: %v", blk.Disk, err)
	}
	r.head("data file system: %s, %s on disk %s", dm, blk.Name, blk.Disk)
	r.head("disk %s; blk-crypto-fallback %s (%s)", dc, r.fallback, r.fbWhere)
	log, err := e.KernelLog()
	if err != nil {
		r.head("kernel log: %v", err)
	}
	r.rep.Items = append(r.rep.Items, ICEDriver(log, e.Root), ICEModes(dc, o.Crypt, r.fallback, r.fbWhere))

	need := 2*o.Size + 3*o.Ref + reserve
	if free, err := e.Free(o.Dir); err != nil || free < need {
		ev := fmt.Sprintf("free: %d MiB", free>>20)
		if err != nil {
			ev = "free: " + err.Error()
		}
		r.rep.add("data.space", Fail, fmt.Sprintf("the run needs %d MiB free on the data file system, and leaves %d MiB to the phone", need>>20, reserve>>20), ev)
		return
	}
	if err := r.loadKey(); err != nil {
		r.rep.add("crypt.policy", Fail, "no key for the run", err.Error())
		return
	}
	if st, err := e.Kernel.KeyStatus(dm.Point, r.id); err == nil && st == datacrypt.KeyPresent {
		r.added[dm.Point] = true
	}
	r.records("records", dm, dc)
	if r.data("data", dm, dc, true) {
		if o.RemountInline {
			if m, ok := r.remountInline(dm, dc); ok {
				dm = m
				r.records("records.inline", dm, dc)
				r.data("data-inline", dm, dc, false)
			}
		}
		r.leaveRef(dm, dc)
	}
	if o.Scratch != "" || o.Loop > 0 {
		r.scratch()
	}
	r.rep.add("ice.reset", Skip, "no UFS host reset here: it takes a suspend with spm_lvl 5, which drops the USB network and, on the 6T, the data file system's own disk; do it by hand (45-6t-checklist.md §14.137, 46-qcm6490-checklist.md §4.6)")
}

// board is the device tree's model and the image's SKU.
func (r *run) board() string {
	s := fmt.Sprintf("model %q", r.e.read("proc", "device-tree", "model"))
	var sku struct{ ID string }
	if json.Unmarshal([]byte(r.e.read("usr", "share", "phone", "sku.json")), &sku) == nil && sku.ID != "" {
		s += ", SKU " + sku.ID
	}
	return s
}

// loadKey reads the run's throwaway key from Dir, or makes it there.
func (r *run) loadKey() error {
	file := filepath.Join(r.o.Dir, keyFile)
	b, err := os.ReadFile(file)
	switch {
	case err == nil:
		r.raw, err = hex.DecodeString(strings.TrimSpace(string(b)))
		if err != nil || len(r.raw) != datacrypt.MaxKeySize {
			return fmt.Errorf("%s: not a %d-byte key in hex", file, datacrypt.MaxKeySize)
		}
	case errors.Is(err, fs.ErrNotExist):
		r.raw = make([]byte, datacrypt.MaxKeySize)
		if _, err := io.ReadFull(r.e.Rand, r.raw); err != nil {
			return err
		}
		if err := writeSynced(file, []byte(hex.EncodeToString(r.raw)+"\n")); err != nil {
			return err
		}
	default:
		return err
	}
	r.id = datacrypt.KeyIdentifier(r.raw)
	r.pol, err = datacrypt.PolicyFor(r.o.Crypt, r.id)
	return err
}

func writeSynced(file string, b []byte) error {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (r *run) addKey(mnt string) error {
	if r.added[mnt] {
		return nil
	}
	id, err := r.e.Kernel.AddKey(mnt, r.raw)
	if err != nil {
		return err
	}
	if id != r.id {
		return fmt.Errorf("the kernel gave the key identifier %s, not %s", id, r.id)
	}
	r.added[mnt] = true
	return nil
}

func (r *run) removeKey(mnt string) error {
	if !r.added[mnt] {
		return nil
	}
	if err := r.e.Kernel.RemoveKey(mnt, r.id); err != nil {
		return err
	}
	delete(r.added, mnt)
	return nil
}

// evict removes and adds the key again: the kernel forgets the files'
// keys, and opening one sets it up anew, the way the mount says now.
func (r *run) evict(mnt string) error {
	if err := r.removeKey(mnt); err != nil {
		return err
	}
	if err := r.addKey(mnt); err != nil {
		return err
	}
	return r.e.DropCaches()
}

func (r *run) removeKeys() {
	for mnt := range r.added {
		if r.o.KeepKey && mnt == r.keep {
			continue
		}
		if err := r.removeKey(mnt); err != nil {
			r.e.logf("removing the key from %s: %v", mnt, err)
		}
	}
}

// encryptedDir makes dir anew, with the run's policy.
func (r *run) encryptedDir(mnt, dir string) error {
	if err := r.addKey(mnt); err != nil {
		return fmt.Errorf("adding the key to %s: %w", mnt, err)
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	return r.policyOn(dir)
}

func (r *run) policyOn(dir string) error {
	if err := r.e.Kernel.SetPolicy(dir, r.pol); err != nil {
		return fmt.Errorf("setting the policy on %s: %w", dir, err)
	}
	got, err := r.e.Kernel.Policy(dir)
	if err != nil {
		return fmt.Errorf("reading %s's policy: %w", dir, err)
	}
	if got != r.pol {
		return fmt.Errorf("%s has the policy %s, not %s", dir, got, r.pol)
	}
	return nil
}

func (r *run) measure(where, dir string, inline bool, path Path, size int64, random int) bool {
	m, err := newMeter(r.e, size, random)
	if err != nil {
		r.rep.add("measure."+where, Fail, "no measurement", err.Error())
		return false
	}
	ms, err := m.dir(where, dir, inline, path)
	r.rep.Measures = append(r.rep.Measures, ms...)
	if err != nil {
		r.rep.add("measure."+where, Fail, "the measurement failed", err.Error())
		return false
	}
	return true
}

func (r *run) pathItem(id, where string, want Path) {
	log, err := r.e.KernelLog()
	it := PathItem(id, where, want, Logged(log))
	if err != nil {
		it.Evidence = append(it.Evidence, "kernel log: "+err.Error())
	}
	r.rep.Items = append(r.rep.Items, it)
}

// data measures a plain directory (if plain) and one with the device
// class's policy on the data file system; where names them.
func (r *run) data(where string, dm Mount, dc DiskCrypto, plain bool) bool {
	if plain {
		dir := filepath.Join(r.o.Dir, plainDir)
		if err := os.RemoveAll(dir); err == nil {
			if err := os.Mkdir(dir, 0o700); err != nil {
				r.rep.add("measure."+where+"/plain", Fail, "no plain directory", err.Error())
			} else {
				r.measure(where+"/plain", dir, dm.Inline(), PathNone, r.o.Size, r.o.Random)
			}
		}
		os.RemoveAll(dir)
	}
	dir := filepath.Join(r.o.Dir, classDir)
	if err := r.encryptedDir(dm.Point, dir); errors.Is(err, datacrypt.ErrUnsupported) {
		os.RemoveAll(dir)
		r.rep.add("crypt.policy", Skip, "the data file system takes no encrypted directories (an image without yocto/kas/crypt-*.yml): the plain directory measured only", err.Error())
		return false
	} else if err != nil {
		r.rep.add("crypt.policy", Fail, "the device class's policy does not hold on the data file system", err.Error())
		return false
	}
	defer os.RemoveAll(dir)
	if plain {
		r.rep.add("crypt.policy", Pass, "the device class's policy set and read back on the data file system", r.pol.String())
	}
	want := Expected(dm.Inline(), dc, r.fallback, r.o.Crypt)
	if !r.measure(where+"/device-class", dir, dm.Inline(), want, r.o.Size, r.o.Random) {
		return false
	}
	r.pathItem("path."+where, where+"/device-class", want)
	if plain {
		r.locked(dm.Point, dir)
	}
	return true
}

func (r *run) locked(mnt, dir string) {
	if err := r.removeKey(mnt); err != nil {
		r.rep.add("crypt.locked", Fail, "the key could not be removed", err.Error())
		return
	}
	var names []string
	if ents, err := os.ReadDir(dir); err == nil {
		for _, e := range ents {
			names = append(names, e.Name())
		}
	}
	var openErr error
	if len(names) > 0 {
		f, err := os.Open(filepath.Join(dir, names[0]))
		if err == nil {
			f.Close()
		}
		openErr = err
	}
	r.rep.Items = append(r.rep.Items, Locked(names, "seq", openErr))
	if err := r.addKey(mnt); err != nil {
		r.rep.add("crypt.locked", Fail, "the key could not be added again", err.Error())
	}
}

func (r *run) remountInline(dm Mount, dc DiskCrypto) (Mount, bool) {
	if dm.Inline() {
		r.rep.add("data.remount", Skip, "the data file system has inlinecrypt already: measured above")
		return dm, false
	}
	if Expected(true, dc, r.fallback, r.o.Crypt) == PathCPU {
		r.rep.add("data.remount", Skip, "inlinecrypt would change nothing: the disk has no engine for the policy and the kernel no blk-crypto-fallback")
		return dm, false
	}
	if err := r.e.Remount(dm, "inlinecrypt"); err != nil {
		r.rep.add("data.remount", Fail, "the data file system does not remount with inlinecrypt", err.Error())
		return dm, false
	}
	m, err := r.e.MountOf(r.o.Dir)
	if err != nil || !m.Inline() {
		r.rep.add("data.remount", Fail, "remounted, but mountinfo shows no inlinecrypt", m.String())
		return dm, false
	}
	r.rep.add("data.remount", Pass, "the data file system remounted with inlinecrypt, until the next boot", m.String())
	return m, true
}

// A ref is a reference a run left on the data file system for the next.
type ref struct {
	Name, Sum, Inline, Boot, Time string
	Path                          Path
}

func (f ref) line() string {
	return fmt.Sprintf("%s sha256=%s inlinecrypt=%s path=%s boot=%s time=%s", f.Name, f.Sum, f.Inline, f.Path, f.Boot, f.Time)
}

func parseRefs(text string) ([]ref, error) {
	var refs []ref
	for n, l := range strings.Split(strings.TrimSpace(text), "\n") {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		kv := map[string]string{}
		for _, w := range f[1:] {
			k, v, _ := strings.Cut(w, "=")
			kv[k] = v
		}
		if strings.Contains(f[0], "/") || len(kv["sha256"]) != 64 {
			return nil, fmt.Errorf("%s line %d: %q", refsList, n+1, l)
		}
		refs = append(refs, ref{Name: f[0], Sum: kv["sha256"], Inline: kv["inlinecrypt"], Path: Path(kv["path"]), Boot: kv["boot"], Time: kv["time"]})
	}
	return refs, nil
}

func hashFile(file string) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.CopyBuffer(h, f, make([]byte, chunk)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// writeRef writes size random bytes to file and gives their SHA-256.
func (r *run) writeRef(file string, size int64) (string, error) {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.CopyBuffer(io.MultiWriter(f, h), io.LimitReader(r.e.Rand, size), make([]byte, chunk))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return hex.EncodeToString(h.Sum(nil)), err
}

// records reads back what earlier runs left, through the path the mount
// gives now: written by the engine and read by the CPU, or the other way,
// the two must agree (43-phone-partitions.md §11.7).
func (r *run) records(id string, dm Mount, dc DiskCrypto) {
	b, err := os.ReadFile(filepath.Join(r.o.Dir, refsList))
	if errors.Is(err, fs.ErrNotExist) {
		r.rep.add(id, Skip, "no references of an earlier run: run again after this one, after a reboot, with inlinecrypt and without")
		return
	}
	refs, err := parseRefs(string(b))
	if err != nil || len(refs) == 0 {
		r.rep.add(id, Fail, "the references' list is unreadable", fmt.Sprint(err))
		return
	}
	if r.o.KeepKey && r.added[dm.Point] && id == "records" {
		if err := r.e.DropCaches(); err != nil {
			r.rep.add(id, Fail, "the caches could not be dropped", err.Error())
			return
		}
	} else if err := r.evict(dm.Point); err != nil {
		r.rep.add(id, Fail, "the key could not be removed and added again", err.Error())
		return
	}
	now := Expected(dm.Inline(), dc, r.fallback, r.o.Crypt)
	var ev []string
	bad, cross := 0, 0
	for _, f := range refs {
		got, err := hashFile(filepath.Join(r.o.Dir, refsDir, f.Name))
		state := "the same"
		switch {
		case err != nil:
			state, bad = "unreadable: "+err.Error(), bad+1
		case got != f.Sum:
			state, bad = "differs", bad+1
		}
		if f.Path != now && (f.Path == PathNative || now == PathNative) {
			cross++
		}
		ev = append(ev, fmt.Sprintf("%s written through %s (inlinecrypt %s, boot %s, %s), read through %s: %s", f.Name, f.Path, f.Inline, short(f.Boot), f.Time, now, state))
	}
	what := fmt.Sprintf("%d references of earlier runs read back through %s, %d of them across the engine and the CPU", len(refs), now, cross)
	if bad > 0 {
		r.rep.add(id, Fail, fmt.Sprintf("%s: %d differ or are unreadable", what, bad), ev...)
		return
	}
	r.rep.add(id, Pass, what+": all the same", ev...)
}

// leaveRef writes a reference for the next run through the path the
// data file system's mount gives now.
func (r *run) leaveRef(dm Mount, dc DiskCrypto) {
	dir := filepath.Join(r.o.Dir, refsDir)
	list := filepath.Join(r.o.Dir, refsList)
	b, err := os.ReadFile(list)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		r.rep.add("records.left", Fail, "the references' list is unreadable", err.Error())
		return
	}
	refs, _ := parseRefs(string(b))
	if err := r.addKey(dm.Point); err != nil {
		r.rep.add("records.left", Fail, "the key could not be added", err.Error())
		return
	}
	if err := os.Mkdir(dir, 0o700); err == nil {
		err = r.policyOn(dir)
		if err != nil {
			os.Remove(dir)
			r.rep.add("records.left", Fail, "no encrypted directory for the references", err.Error())
			return
		}
	} else if !errors.Is(err, fs.ErrExist) {
		r.rep.add("records.left", Fail, "no directory for the references", err.Error())
		return
	} else if got, err := r.e.Kernel.Policy(dir); err != nil || got != r.pol {
		r.rep.add("records.left", Fail, dir+" does not have the run's policy", fmt.Sprint(got, err))
		return
	}
	f := ref{Name: "ref-" + strconv.Itoa(len(refs)+1), Inline: onOff(dm.Inline()), Path: Expected(dm.Inline(), dc, r.fallback, r.o.Crypt),
		Boot: r.boot, Time: r.e.Now().Format(time.RFC3339)}
	if f.Boot == "" {
		f.Boot = "-"
	}
	f.Sum, err = r.writeRef(filepath.Join(dir, f.Name), r.o.Ref)
	if err == nil {
		err = appendLine(list, f.line())
	}
	if err != nil {
		r.rep.add("records.left", Fail, "no reference left", err.Error())
		return
	}
	r.keep = dm.Point
	r.rep.add("records.left", Pass, fmt.Sprintf("%s (%d MiB) left through %s for the next run to read back", f.Name, r.o.Ref>>20, f.Path), f.line())
}

func appendLine(file, line string) error {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(f, line+"\n"); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// scratchBlock is the scratch device, if the run may wipe it: a loop
// device or a partition named metadata (empty on Kario's QCM6490 boards,
// 46-qcm6490-checklist.md §4.6), and not mounted.
func (r *run) scratchBlock(dev string) (Block, error) {
	maj, min, err := r.e.Rdev(dev)
	if err != nil {
		return Block{}, err
	}
	blk, err := BlockOf(r.e.Root, maj, min)
	if err != nil {
		return Block{}, err
	}
	if blk.PartName != "metadata" && !strings.HasPrefix(blk.Name, "loop") {
		return blk, fmt.Errorf("%s (%s, partition name %q) is neither a loop device nor the metadata partition: not wiped", dev, blk.Name, blk.PartName)
	}
	ms, err := r.e.Mounts()
	if err != nil {
		return blk, err
	}
	for _, m := range ms {
		if m.Major == maj && m.Minor == min {
			return blk, fmt.Errorf("%s is mounted at %s: not wiped", dev, m.Point)
		}
	}
	return blk, nil
}

// scratch makes an ext4 on a device the run may wipe and measures it
// without inlinecrypt and with it; then it reads what each wrote through
// the other: the engine (or the fallback) and the CPU must agree.
func (r *run) scratch() {
	e, o := r.e, r.o
	dev := o.Scratch
	var cleanup []func()
	defer func() {
		for i := len(cleanup) - 1; i >= 0; i-- {
			cleanup[i]()
		}
	}()
	if o.Loop > 0 {
		file := filepath.Join(o.Dir, loopFile)
		f, err := os.OpenFile(file, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err == nil {
			err = f.Truncate(o.Loop)
			f.Close()
		}
		cleanup = append(cleanup, func() { os.Remove(file) })
		if err != nil {
			r.rep.add("scratch.made", Fail, "no file for a loop device", err.Error())
			return
		}
		d, detach, err := e.Loop(file)
		if err != nil {
			r.rep.add("scratch.made", Fail, "no loop device", err.Error())
			return
		}
		dev = d
		cleanup = append(cleanup, func() {
			if err := detach(); err != nil {
				e.logf("detaching %s: %v", dev, err)
			}
		})
	}
	blk, err := r.scratchBlock(dev)
	if err != nil {
		r.rep.add("scratch.made", Fail, "no scratch device", err.Error())
		return
	}
	dc, err := ReadDiskCrypto(e.Root, blk.Disk)
	if err != nil {
		r.rep.add("scratch.made", Fail, "the scratch disk's queue/crypto is unreadable", err.Error())
		return
	}
	if err := e.Mkfs(dev); err != nil {
		r.rep.add("scratch.made", Fail, "no ext4 on "+dev, err.Error())
		return
	}
	if !strings.HasPrefix(blk.Name, "loop") {
		cleanup = append(cleanup, func() {
			if err := e.Discard(dev); err != nil {
				e.logf("discarding %s: %v", dev, err)
			}
		})
	}
	at := o.ScratchAt
	if err := os.MkdirAll(at, 0o700); err != nil {
		r.rep.add("scratch.made", Fail, "no mount point", err.Error())
		return
	}
	mounted := false
	mount := func(data string) error {
		if err := e.Mount(dev, at, data); err != nil {
			return err
		}
		mounted = true
		return nil
	}
	unmount := func() error {
		if err := r.removeKey(at); err != nil {
			return err
		}
		if !mounted {
			return nil
		}
		mounted = false
		return e.Unmount(at)
	}
	cleanup = append(cleanup, func() {
		if err := unmount(); err != nil {
			e.logf("unmounting %s: %v", at, err)
		}
	})
	if err := mount(""); err != nil {
		r.rep.add("scratch.made", Fail, "the scratch ext4 does not mount", err.Error())
		return
	}
	sm, err := e.MountOf(at)
	if err != nil {
		r.rep.add("scratch.made", Fail, "the scratch ext4 is not in mountinfo", err.Error())
		return
	}
	dir := filepath.Join(at, classDir)
	if err := r.encryptedDir(at, dir); err != nil {
		r.rep.add("scratch.made", Fail, "the device class's policy does not hold on the scratch ext4", err.Error())
		return
	}
	capacity := blk.Sectors * 512
	refSize := min(o.Ref, capacity/8) / block * block
	size := min(o.Size, capacity/2-2*refSize) / block * block
	r.rep.add("scratch.made", Pass, fmt.Sprintf("%s (%s, %d MiB) made ext4 with encrypt,stable_inodes, mounted at %s", dev, blk.Name, capacity>>20, at), dc.String())

	cpu := Expected(false, dc, r.fallback, o.Crypt)
	if !r.measure("scratch/device-class", dir, false, cpu, size, min(o.Random, int(size/block))) {
		return
	}
	r.pathItem("path.scratch", "scratch/device-class", cpu)
	sumCPU, err := r.writeRef(filepath.Join(dir, "ref-cpu"), refSize)
	if err != nil {
		r.rep.add("inline.same", Fail, "no reference written without inlinecrypt", err.Error())
		return
	}

	if err := e.Remount(sm, "inlinecrypt"); err != nil {
		r.rep.add("scratch.remount", Fail, "the scratch ext4 does not remount with inlinecrypt", err.Error())
		return
	}
	if sm, err = e.MountOf(at); err != nil || !sm.Inline() {
		r.rep.add("scratch.remount", Fail, "remounted, but mountinfo shows no inlinecrypt", sm.String())
		return
	}
	r.rep.add("scratch.remount", Pass, "the scratch ext4 remounted with inlinecrypt", sm.String())
	inline := Expected(true, dc, r.fallback, o.Crypt)
	if err := r.evict(at); err != nil {
		r.rep.add("inline.same", Fail, "the key could not be removed and added again", err.Error())
		return
	}
	gotCPU, errCPU := hashFile(filepath.Join(dir, "ref-cpu"))
	if !r.measure("scratch/device-class", dir, true, inline, size, min(o.Random, int(size/block))) {
		return
	}
	r.pathItem("path.scratch-inline", "scratch/device-class", inline)
	sumInline, err := r.writeRef(filepath.Join(dir, "ref-inline"), refSize)
	if err != nil {
		r.rep.add("inline.same", Fail, "no reference written with inlinecrypt", err.Error())
		return
	}

	var gotInline string
	errInline := unmount()
	if errInline == nil {
		errInline = mount("")
	}
	if errInline == nil {
		errInline = r.addKey(at)
	}
	if errInline == nil {
		gotInline, errInline = hashFile(filepath.Join(dir, "ref-inline"))
	}
	ev := []string{
		verdict("ref-cpu", cpu, inline, sumCPU, gotCPU, errCPU),
		verdict("ref-inline", inline, cpu, sumInline, gotInline, errInline),
	}
	what := fmt.Sprintf("%d MiB written through %s read back through %s, and the other way", refSize>>20, cpu, inline)
	if inline == PathNative {
		what += ": the engine and the CPU agree (43-phone-partitions.md §11.7)"
	}
	if errCPU != nil || errInline != nil || gotCPU != sumCPU || gotInline != sumInline {
		r.rep.add("inline.same", Fail, what, ev...)
		return
	}
	r.rep.add("inline.same", Pass, what, ev...)
}

func verdict(name string, wrote, read Path, want, got string, err error) string {
	switch {
	case err != nil:
		return fmt.Sprintf("%s written through %s, read through %s: unreadable: %v", name, wrote, read, err)
	case got != want:
		return fmt.Sprintf("%s written through %s, read through %s: differs (sha256 %s, read %s)", name, wrote, read, want, got)
	}
	return fmt.Sprintf("%s written through %s, read through %s: the same (sha256 %s)", name, wrote, read, want)
}

// RemountInline remounts the file system path is on with inlinecrypt,
// unless it has it.
func RemountInline(e *Env, path string) (Mount, error) {
	m, err := e.MountOf(path)
	if err != nil || m.Inline() {
		return m, err
	}
	if err := e.Remount(m, "inlinecrypt"); err != nil {
		return m, err
	}
	m, err = e.MountOf(path)
	if err == nil && !m.Inline() {
		err = fmt.Errorf("%s remounted, but mountinfo shows no inlinecrypt", m.Point)
	}
	return m, err
}
