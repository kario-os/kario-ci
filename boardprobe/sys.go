package boardprobe

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/hal"
)

// Env is where the probe reads and what it acts through.
type Env struct {
	// Root holds the kernel's files: sys, dev, proc, lib/firmware ("/" on
	// a phone, a fake tree's directory in tests).
	Root string
	// HW does what reading and writing files cannot.
	HW Hardware
	// Sleep waits: for the RTC to tick, for the UFS clocks to gate.
	Sleep func(time.Duration)
	Now   func() time.Time
	// Log takes what the probe says before a step that may stop the
	// console a while (a suspend); nil: nothing.
	Log io.Writer
	// NoSuspend leaves the suspend cycle out, NoAsk asking chips on I2C.
	NoSuspend, NoAsk bool
	// SuspendFor is how long the RTC alarm lets the board sleep (0: 5 s).
	SuspendFor time.Duration
	// Skip are item ids (path.Match patterns) answered SKIP unchecked.
	Skip []string
}

func (e *Env) path(p ...string) string { return filepath.Join(append([]string{e.Root}, p...)...) }

// read is an attribute's text without the space around it, "" when it
// cannot be read.
func (e *Env) read(p ...string) string {
	b, err := hal.ReadAttr(e.path(p...))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (e *Env) num(p ...string) (int64, bool) {
	n, err := strconv.ParseInt(e.read(p...), 10, 64)
	return n, err == nil
}

func (e *Env) exists(p ...string) bool {
	_, err := os.Lstat(e.path(p...))
	return err == nil
}

// names are the entries of a directory, sorted ([] without it).
func (e *Env) names(p ...string) []string {
	ents, err := os.ReadDir(e.path(p...))
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(ents))
	for _, d := range ents {
		out = append(out, d.Name())
	}
	slices.SortFunc(out, natural)
	return out
}

// natural orders names with their numbers as numbers (card2 before card10).
func natural(a, b string) int {
	for a != "" && b != "" {
		da, db := digits(a), digits(b)
		if da > 0 && db > 0 {
			na, _ := strconv.Atoi(a[:da])
			nb, _ := strconv.Atoi(b[:db])
			if na != nb {
				return na - nb
			}
			a, b = a[da:], b[db:]
			continue
		}
		if a[0] != b[0] {
			return int(a[0]) - int(b[0])
		}
		a, b = a[1:], b[1:]
	}
	return len(a) - len(b)
}

func digits(s string) int {
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	return n
}

// real is where a sysfs path's links lead, "" when it does not exist.
func (e *Env) real(p ...string) string {
	r, err := filepath.EvalSymlinks(e.path(p...))
	if err != nil {
		return ""
	}
	return r
}

// link is the base name of where a symbolic link points ("" for none):
// a device's driver.
func (e *Env) link(p ...string) string {
	t, err := os.Readlink(e.path(p...))
	if err != nil {
		return ""
	}
	return filepath.Base(t)
}

// treeBase is the running device tree's directory under Root.
const treeBase = "sys/firmware/devicetree/base"

// node is a node of the running device tree.
type node struct {
	path       string
	compatible []string
	status     string
	reg        []uint32
}

// enabled: its status is okay (or none).
func (n *node) enabled() bool { return n.status == "" || n.status == "okay" || n.status == "ok" }

// unit is its unit address (the hex number after @), -1 without one.
func (n *node) unit() int {
	_, at, ok := strings.Cut(filepath.Base(n.path), "@")
	if !ok {
		return -1
	}
	v, err := strconv.ParseInt(strings.SplitN(at, ",", 2)[0], 16, 32)
	if err != nil {
		return -1
	}
	return int(v)
}

// tree is the running device tree: its nodes by path, its labels.
type tree struct {
	nodes  map[string]*node
	paths  []string
	labels map[string]string
	model  string
	compat []string
}

func strs(b []byte) []string {
	b = bytes.TrimRight(b, "\x00")
	if len(b) == 0 {
		return nil
	}
	return strings.Split(string(b), "\x00")
}

func cells(b []byte) []uint32 {
	out := make([]uint32, len(b)/4)
	for i := range out {
		out[i] = binary.BigEndian.Uint32(b[4*i:])
	}
	return out
}

// readTree reads the running device tree; nil without one.
func readTree(e *Env) *tree {
	base := e.path(treeBase)
	if fi, err := os.Stat(base); err != nil || !fi.IsDir() {
		return nil
	}
	t := &tree{nodes: map[string]*node{}, labels: map[string]string{}}
	filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(base, p)
		name := "/" + filepath.ToSlash(rel)
		if rel == "." {
			name = "/"
		}
		if filepath.Base(p) == "__symbols__" {
			for _, l := range e.names(treeBase, rel) {
				if b, err := hal.ReadAttr(filepath.Join(p, l)); err == nil && l != "name" {
					if s := strs(b); len(s) > 0 {
						t.labels[l] = s[0]
					}
				}
			}
			return fs.SkipDir
		}
		n := &node{path: name}
		if b, err := hal.ReadAttr(filepath.Join(p, "compatible")); err == nil {
			n.compatible = strs(b)
		}
		if b, err := hal.ReadAttr(filepath.Join(p, "status")); err == nil {
			if s := strs(b); len(s) > 0 {
				n.status = s[0]
			}
		}
		if b, err := hal.ReadAttr(filepath.Join(p, "reg")); err == nil {
			n.reg = cells(b)
		}
		t.nodes[name] = n
		t.paths = append(t.paths, name)
		return nil
	})
	slices.Sort(t.paths)
	if b, err := hal.ReadAttr(filepath.Join(base, "model")); err == nil {
		if s := strs(b); len(s) > 0 {
			t.model = s[0]
		}
	}
	if root := t.nodes["/"]; root != nil {
		t.compat = root.compatible
	}
	return t
}

// with are the nodes one of whose compatibles is c, under within if not "".
func (t *tree) with(c, within string) []*node {
	var out []*node
	for _, p := range t.paths {
		n := t.nodes[p]
		if slices.Contains(n.compatible, c) && (within == "" || strings.HasPrefix(p, within+"/")) {
			out = append(out, n)
		}
	}
	return out
}

// live: the node and every node above it are enabled.
func (t *tree) live(n *node) bool {
	for p := n.path; ; p = filepath.Dir(p) {
		if m := t.nodes[p]; m != nil && !m.enabled() {
			return false
		}
		if p == "/" || p == "." {
			return true
		}
	}
}

// child is the node right under parent at unit address addr.
func (t *tree) child(parent string, addr int) *node {
	for _, p := range t.paths {
		n := t.nodes[p]
		if filepath.Dir(p) == parent && p != parent && (n.unit() == addr || len(n.reg) > 0 && int(n.reg[0]) == addr) {
			return n
		}
	}
	return nil
}

// prop is a property's strings ("" for none).
func (e *Env) prop(path, name string) []string {
	b, err := hal.ReadAttr(e.path(treeBase, path, name))
	if err != nil {
		return nil
	}
	return strs(b)
}

// device is a device on a bus of sysfs.
type device struct {
	name   string
	bus    string
	dir    string
	node   string
	driver string
}

func (d *device) String() string {
	if d.driver == "" {
		return d.name + " (no driver)"
	}
	return d.name + " bound to " + d.driver
}

// devices are sysfs's devices on every bus, by their nodes and directories.
type devices struct {
	all    []*device
	byNode map[string][]*device
	byDir  map[string]*device
}

func readDevices(e *Env) *devices {
	s := &devices{byNode: map[string][]*device{}, byDir: map[string]*device{}}
	base := e.real(treeBase)
	for _, bus := range e.names("sys/bus") {
		for _, name := range e.names("sys/bus", bus, "devices") {
			dir := e.real("sys/bus", bus, "devices", name)
			if dir == "" || s.byDir[dir] != nil {
				continue
			}
			d := &device{name: name, bus: bus, dir: dir, driver: e.link("sys/bus", bus, "devices", name, "driver")}
			if t, err := os.Readlink(filepath.Join(dir, "of_node")); err == nil && base != "" {
				if !filepath.IsAbs(t) {
					t = filepath.Join(dir, t)
				}
				if r, err := filepath.EvalSymlinks(t); err == nil {
					t = r
				}
				if rel, err := filepath.Rel(base, t); err == nil && !strings.HasPrefix(rel, "..") {
					d.node = "/" + filepath.ToSlash(rel)
					if rel == "." {
						d.node = "/"
					}
				}
			}
			s.all = append(s.all, d)
			s.byDir[dir] = d
			if d.node != "" {
				s.byNode[d.node] = append(s.byNode[d.node], d)
			}
		}
	}
	return s
}

// of is the device of a class device (its device link), nil without one.
func (s *devices) of(e *Env, p ...string) *device {
	dir := e.real(append(p, "device")...)
	if dir == "" {
		return nil
	}
	return s.byDir[dir]
}

// under is the device whose directory holds dir (dir itself or above it).
func (s *devices) under(dir string) *device {
	for d := dir; d != "/" && d != "." && d != ""; d = filepath.Dir(d) {
		if v := s.byDir[d]; v != nil {
			return v
		}
	}
	return nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}
