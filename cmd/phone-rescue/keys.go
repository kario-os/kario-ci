package main

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/kario-os/kario/hal/input"
)

// keyMax is the kernel's KEY_MAX.
const keyMax = 0x2ff

// A source is one event device: its keys as they go down and up, and
// whether the kernel has one down now.
type source interface {
	Keys() <-chan input.Key
	Down(code int) (bool, error)
	Close() error
}

type watcher struct{ *input.Watcher }

func (w watcher) Keys() <-chan input.Key { return w.C }

// withKey and open stand in for the event devices in the tests.
var (
	withKey = input.WithKey
	open    = func(node string) (source, error) {
		w, err := input.Watch(node)
		if err != nil {
			return nil, err
		}
		return watcher{w}, nil
	}
)

// devices is the event devices open, by node; each one's keys are
// forwarded into keys as they come.
type devices struct {
	open map[string]source
	keys chan input.Key
}

func newDevices() *devices {
	return &devices{open: map[string]source{}, keys: make(chan input.Key, 64)}
}

// add opens the nodes not open yet.
func (d *devices) add(nodes []string) {
	for _, n := range nodes {
		if d.open[n] != nil {
			continue
		}
		s, err := open(n)
		if err != nil {
			continue
		}
		d.open[n] = s
		go func() {
			for k := range s.Keys() {
				d.keys <- k
			}
		}()
	}
}

// down: whether some device has the key down now.
func (d *devices) down(code int) bool {
	for _, s := range d.open {
		if ok, err := s.Down(code); err == nil && ok {
			return true
		}
	}
	return false
}

func (d *devices) close() {
	for _, s := range d.open {
		s.Close()
	}
}

// nodesWith is the event devices reporting any of the codes.
func nodesWith(codes []int) []string {
	seen := map[string]bool{}
	var out []string
	for _, c := range codes {
		for _, n := range withKey(c) {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	sort.Strings(out)
	return out
}

func heldMain(args []string) int {
	fl := flag.NewFlagSet("held", flag.ExitOnError)
	wait := fl.Duration("wait", 2*time.Second, "how long to wait for a device reporting each key")
	window := fl.Duration("window", 500*time.Millisecond, "how long the keys are looked at once the devices are there")
	_ = fl.Parse(args)
	if fl.NArg() == 0 {
		usage()
	}
	var codes []int
	for _, a := range fl.Args() {
		c, err := keyCode(a)
		if err != nil {
			fmt.Fprintln(os.Stderr, "phone-rescue:", err)
			return 2
		}
		codes = append(codes, c)
	}
	if held(codes, fl.Args(), *wait, *window) {
		return 0
	}
	return 1
}

// held: whether the keys are all down at once during the window. A key
// counts as down while the kernel says so, or once a press came and its
// release has not: a driver that reports edges only (a PMIC's key) does
// not know a key held since before it started.
func held(codes []int, names []string, wait, window time.Duration) bool {
	start := now()
	var missing []string
	for {
		missing = missing[:0]
		for i, c := range codes {
			if len(withKey(c)) == 0 {
				missing = append(missing, names[i])
			}
		}
		if len(missing) == 0 || now().Sub(start) >= wait {
			break
		}
		sleep(100 * time.Millisecond)
	}
	if len(missing) > 0 {
		logf("rescue keys %s: no device reports %s after %v", strings.Join(names, "+"), strings.Join(missing, ", "), wait)
		return false
	}
	d := newDevices()
	defer d.close()
	d.add(nodesWith(codes))
	logf("rescue keys %s: looking for %v on %d devices", strings.Join(names, "+"), window, len(d.open))
	pressed := map[int]bool{}
	end := now().Add(window)
	for {
		for drained := false; !drained; {
			select {
			case k := <-d.keys:
				pressed[k.Code] = k.Down
			default:
				drained = true
			}
		}
		all := true
		for _, c := range codes {
			if !pressed[c] && !d.down(c) {
				all = false
				break
			}
		}
		if all {
			logf("rescue keys %s: held", strings.Join(names, "+"))
			return true
		}
		if !now().Before(end) {
			return false
		}
		sleep(50 * time.Millisecond)
	}
}
