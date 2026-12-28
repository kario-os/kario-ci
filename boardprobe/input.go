package boardprobe

import (
	"encoding/binary"
	"fmt"
	"io"
	"math/bits"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/hal"
)

// input is an input device: its event node, its name, the keys and
// switches it reports, the device it belongs to (nil for a virtual one).
type input struct {
	event, name string
	keys, sw    map[int]bool
	dev         *device
}

// bitmap reads a capability bitmap of sysfs: the hex words of the
// kernel's unsigned long, the highest first.
func bitmap(s string) map[int]bool {
	out := map[int]bool{}
	words := strings.Fields(s)
	for i := range words {
		w, err := strconv.ParseUint(words[len(words)-1-i], 16, bits.UintSize)
		if err != nil {
			continue
		}
		for b := range bits.UintSize {
			if w&(1<<b) != 0 {
				out[i*bits.UintSize+b] = true
			}
		}
	}
	return out
}

// formatBitmap writes capability bits as sysfs does.
func formatBitmap(set ...int) string {
	hi := 0
	for _, n := range set {
		hi = max(hi, n/bits.UintSize)
	}
	words := make([]uint64, hi+1)
	for _, n := range set {
		words[n/bits.UintSize] |= 1 << (n % bits.UintSize)
	}
	parts := make([]string, len(words))
	for i, w := range words {
		parts[len(words)-1-i] = strconv.FormatUint(w, 16)
	}
	return strings.Join(parts, " ")
}

func readInputs(e *Env, d *devices) []*input {
	var out []*input
	for _, n := range e.names("sys/class/input") {
		if !strings.HasPrefix(n, "event") {
			continue
		}
		dir := e.real("sys/class/input", n, "device")
		if dir == "" {
			continue
		}
		read := func(f string) string {
			b, _ := hal.ReadAttr(filepath.Join(dir, f))
			return strings.TrimSpace(string(b))
		}
		out = append(out, &input{event: n, name: read("name"), keys: bitmap(read("capabilities/key")),
			sw: bitmap(read("capabilities/sw")), dev: d.under(filepath.Dir(dir))})
	}
	return out
}

func (r *run) inputOf(dev *device) *input {
	for _, in := range r.inputs {
		if in.dev == dev {
			return in
		}
	}
	return nil
}

func (r *run) inputNamed(name string) *input {
	for _, in := range r.inputs {
		if in.name == name {
			return in
		}
	}
	return nil
}

// types: the device reports the key's code, and a shift key where the key
// is typed with one.
func (in *input) types(k Key) bool {
	return in.keys[k.Code] && (!k.Shift || in.keys[keyLeftShift] || in.keys[keyRightShift])
}

func (r *run) inputFor(k Key) *input {
	for _, in := range r.inputs {
		if in.types(k) {
			return in
		}
	}
	return nil
}

// inputWithMost is the input device reporting the most of codes.
func (r *run) inputWithMost(codes []int) *input {
	var best *input
	n := 0
	for _, in := range r.inputs {
		c := 0
		for _, k := range codes {
			if in.keys[k] {
				c++
			}
		}
		if c > n {
			best, n = in, c
		}
	}
	return best
}

// evSize is struct input_event's: a timeval of two longs, then the type,
// the code and the value.
var evSize = 2*strconv.IntSize/8 + 8

const (
	evSyn         = 0
	evKey         = 1
	evMsc         = 4
	mscScan       = 4
	keyLeftShift  = 42
	keyRightShift = 54
)

// press is a key pressed: on which device, its scan code (-1 for none),
// whether a shift key of the same device was held.
type press struct {
	in         *input
	code, scan int
	shift      bool
}

// readPresses sends each key pressed on f, with the scan code the event
// before it gave, until f ends or fails.
func readPresses(f *os.File, in *input, ch chan<- press) {
	buf := make([]byte, evSize*64)
	scan := -1
	held := map[int]bool{}
	for {
		n, err := f.Read(buf)
		for off := 0; off+evSize <= n; off += evSize {
			ev := buf[off : off+evSize]
			typ := binary.NativeEndian.Uint16(ev[evSize-8:])
			code := int(binary.NativeEndian.Uint16(ev[evSize-6:]))
			val := int32(binary.NativeEndian.Uint32(ev[evSize-4:]))
			switch {
			case typ == evMsc && code == mscScan:
				scan = int(val)
			case typ == evKey && val == 1:
				ch <- press{in, code, scan, held[keyLeftShift] || held[keyRightShift]}
				scan = -1
			case typ == evSyn:
				scan = -1
			}
			if typ == evKey && (code == keyLeftShift || code == keyRightShift) {
				held[code] = val != 0
			}
		}
		if err != nil {
			return
		}
	}
}

// keyOf is the plan's key a press is, one not pressed yet (got), -1 for
// none, and whether the plan has a key of its code: the key typed with
// shift where the plan has one of the code (a PC keyboard's # is shift and
// 3), else the key of the code, whatever shift (a capital letter).
func keyOf(keys []Key, got map[int]press, pr press) (int, bool) {
	shifted := pr.shift && slices.ContainsFunc(keys, func(k Key) bool { return k.Code == pr.code && k.Shift })
	known := false
	for i, k := range keys {
		if k.Code != pr.code || k.Shift != shifted {
			continue
		}
		known = true
		if _, seen := got[i]; !seen {
			return i, true
		}
	}
	return -1, known
}

// Keys asks for each of the plan's keys to be pressed once within timeout
// and answers which came, on which input device; prompt takes the request
// and each key as it comes. The input devices are grabbed meanwhile: the
// Shell does not act on the keys (the power key would put it to sleep).
func Keys(e *Env, p *Plan, timeout time.Duration, prompt io.Writer) *Report {
	r := newRun(e, p)
	var names []string
	for _, k := range p.Keys {
		names = append(names, k.Key)
	}
	shifted := slices.ContainsFunc(p.Keys, func(k Key) bool { return k.Shift })
	ch := make(chan press)
	var wg sync.WaitGroup
	var files []*os.File
	deadline := time.Now().Add(timeout)
	for _, in := range r.inputs {
		if !slices.ContainsFunc(p.Keys, func(k Key) bool { return in.keys[k.Code] }) {
			continue
		}
		f, err := os.Open(r.e.path("dev/input", in.event))
		if err != nil {
			fmt.Fprintf(prompt, "cannot read %s %q: %v\n", in.event, in.name, err)
			continue
		}
		grab(f)
		f.SetReadDeadline(deadline)
		files = append(files, f)
		wg.Add(1)
		go func() {
			defer wg.Done()
			readPresses(f, in, ch)
		}()
	}
	go func() {
		wg.Wait()
		close(ch)
	}()
	fmt.Fprintf(prompt, "press each key once within %v: %s\n", timeout, strings.Join(names, " "))
	got := map[int]press{}
	var other []press
	timer := time.NewTimer(timeout)
	defer timer.Stop()
wait:
	for len(got) < len(p.Keys) {
		select {
		case pr, ok := <-ch:
			if !ok {
				break wait
			}
			i, known := keyOf(p.Keys, got, pr)
			switch {
			case i >= 0:
				got[i] = pr
				fmt.Fprintf(prompt, "  %s\n", p.Keys[i].Key)
			case !known && !(shifted && (pr.code == keyLeftShift || pr.code == keyRightShift)):
				other = append(other, pr)
			}
		case <-timer.C:
			break wait
		}
	}
	for _, f := range files {
		f.Close()
	}
	go func() {
		for range ch {
		}
	}()
	for i, k := range p.Keys {
		it := Item{ID: "key." + k.Key, Section: "keys", What: k.String()}
		pr, ok := got[i]
		switch {
		case ok:
			it.Result, it.Evidence = Pass, []string{fmt.Sprintf("pressed on %s %q%s", pr.in.event, pr.in.name, scanText(pr))}
			if p.Keypad != nil && slices.Contains(p.Keypad.Codes, k.Code) {
				r.confirm(&it, "wiring.keypad_irq")
			}
		case r.inputFor(k) == nil:
			it.Result, it.Evidence = Fail, []string{"no input device reports it"}
		default:
			it.Result, it.Evidence = Missing, []string{fmt.Sprintf("not pressed within %v", timeout)}
		}
		r.add(it)
	}
	o := Item{ID: "keys.other", Section: "keys", What: "no key gives a code the board file has no key for", Result: Pass}
	for _, pr := range other {
		o.Result = Fail
		o.Evidence = append(o.Evidence, fmt.Sprintf("code %d on %s %q%s", pr.code, pr.in.event, pr.in.name, scanText(pr)))
	}
	r.add(o)
	return r.report("keys")
}

// scanText is a press's scan code; the TCA8418's is its matrix row and
// column (MATRIX_SCAN_CODE with its row shift of 4).
func scanText(pr press) string {
	switch {
	case pr.scan < 0:
		return ""
	case strings.Contains(pr.in.name, "tca8418"):
		return fmt.Sprintf(", scan code 0x%02x (row %d, column %d)", pr.scan, pr.scan>>4, pr.scan&15)
	}
	return fmt.Sprintf(", scan code 0x%x", pr.scan)
}
