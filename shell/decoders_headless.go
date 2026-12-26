package shell

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/media/decoder"
)

// The decoders as the image runs them (media/decoder, docs/17 §5.8):
// every ffprobe and ffmpeg an instance of phone-decoders.socket starts,
// whichever service asked, runs as the decoders' own user without groups,
// the first the kernel's OOM killer takes, in its instance's cgroup with
// its tasks bounded.

// The image's socket unit, /proc and the cgroup tree (tests point them
// elsewhere).
var (
	decodersUnit   = "/usr/lib/systemd/system/phone-decoders.socket"
	decodersProc   = "/proc"
	decodersCgroup = "/sys/fs/cgroup"
)

const (
	// decodersEvery: how often a watch looks; audiod's ffmpeg for a
	// track of a few seconds is done with it in a second or two.
	decodersEvery = 20 * time.Millisecond
	// decodersWatchMax ends a watch no decoders step ended (its case
	// failed before).
	decodersWatchMax = 5 * time.Minute
)

// decoderSeen is a decoder as a watch first saw it run.
type decoderSeen struct {
	pid                int
	name               string
	uids, gids, groups []string
	oom                string
	cgroup, tasks      string
}

func (d decoderSeen) String() string {
	groups := strings.Join(d.groups, ",")
	if groups == "" {
		groups = "none"
	}
	return fmt.Sprintf("%s pid %d uid %s gid %s groups %s oom_score_adj %s cgroup %s pids.max %s", d.name, d.pid,
		strings.Join(d.uids, "/"), strings.Join(d.gids, "/"), groups, d.oom, d.cgroup, d.tasks)
}

// problems is what the decoder's confinement lacks.
func (d decoderSeen) problems() []string {
	var out []string
	own := strconv.Itoa(decoder.UID)
	if len(d.uids) == 0 || slices.ContainsFunc(d.uids, func(v string) bool { return v != own }) {
		out = append(out, fmt.Sprintf("it runs as %s, not the decoders' user %s", strings.Join(d.uids, "/"), own))
	}
	if len(d.gids) == 0 || slices.ContainsFunc(d.gids, func(v string) bool { return v != own }) {
		out = append(out, fmt.Sprintf("its group is %s, not %s", strings.Join(d.gids, "/"), own))
	}
	if len(d.groups) > 0 {
		out = append(out, "it has the groups "+strings.Join(d.groups, ","))
	}
	if n, err := strconv.Atoi(d.oom); err != nil || n < decoder.OOMScore {
		out = append(out, fmt.Sprintf("its oom_score_adj is %s, not %d", d.oom, decoder.OOMScore))
	}
	if !strings.Contains(d.cgroup, "/phone-decoders@") {
		out = append(out, fmt.Sprintf("its cgroup %s is no instance of phone-decoders@", d.cgroup))
	}
	if n, err := strconv.Atoi(d.tasks); err != nil || n <= 0 {
		out = append(out, fmt.Sprintf("its cgroup's pids.max is %s", d.tasks))
	}
	return out
}

// decoderWatch notes each decoder that runs while it does: one may start
// and end between two steps.
type decoderWatch struct {
	mu   sync.Mutex
	seen map[string]decoderSeen // by pid and start time
	stop chan struct{}
	done chan struct{}
}

func startDecoderWatch() *decoderWatch {
	w := &decoderWatch{seen: map[string]decoderSeen{}, stop: make(chan struct{}), done: make(chan struct{})}
	w.scan()
	go func() {
		defer close(w.done)
		end := time.After(decodersWatchMax)
		tick := time.NewTicker(decodersEvery)
		defer tick.Stop()
		for {
			select {
			case <-w.stop:
				return
			case <-end:
				return
			case <-tick.C:
				w.scan()
			}
		}
	}()
	return w
}

func (w *decoderWatch) count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.seen)
}

// end stops the watch; the decoders it saw, by pid.
func (w *decoderWatch) end() []decoderSeen {
	close(w.stop)
	<-w.done
	w.scan()
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]decoderSeen, 0, len(w.seen))
	for _, d := range w.seen {
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b decoderSeen) int { return a.pid - b.pid })
	return out
}

// scan notes the decoders running now that the watch has not seen.
func (w *decoderWatch) scan() {
	ents, err := os.ReadDir(decodersProc)
	if err != nil {
		return
	}
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		dir := filepath.Join(decodersProc, e.Name())
		comm, err := os.ReadFile(filepath.Join(dir, "comm"))
		name := strings.TrimSpace(string(comm))
		if err != nil || name != "ffmpeg" && name != "ffprobe" {
			continue
		}
		stat, err := os.ReadFile(filepath.Join(dir, "stat"))
		if err != nil {
			continue
		}
		key := e.Name() + "/" + startTime(string(stat))
		w.mu.Lock()
		_, had := w.seen[key]
		w.mu.Unlock()
		if had {
			continue
		}
		d, err := readDecoder(dir, pid, name)
		if err != nil {
			continue
		}
		w.mu.Lock()
		w.seen[key] = d
		w.mu.Unlock()
	}
}

// startTime is a process's start time from its stat (field 22, after the
// command's closing parenthesis), which tells a pid used again apart.
func startTime(stat string) string {
	f := strings.Fields(stat[strings.LastIndexByte(stat, ')')+1:])
	if len(f) < 20 {
		return ""
	}
	return f[19]
}

// readDecoder reads what problems checks of a decoder's process.
func readDecoder(dir string, pid int, name string) (decoderSeen, error) {
	d := decoderSeen{pid: pid, name: name}
	status, err := os.ReadFile(filepath.Join(dir, "status"))
	if err != nil {
		return d, err
	}
	for _, line := range strings.Split(string(status), "\n") {
		key, v, _ := strings.Cut(line, ":")
		switch key {
		case "Uid":
			d.uids = strings.Fields(v)
		case "Gid":
			d.gids = strings.Fields(v)
		case "Groups":
			d.groups = strings.Fields(v)
		}
	}
	oom, err := os.ReadFile(filepath.Join(dir, "oom_score_adj"))
	if err != nil {
		return d, err
	}
	d.oom = strings.TrimSpace(string(oom))
	cg, err := os.ReadFile(filepath.Join(dir, "cgroup"))
	if err != nil {
		return d, err
	}
	for _, line := range strings.Split(string(cg), "\n") {
		if path, ok := strings.CutPrefix(line, "0::"); ok {
			d.cgroup = path
		}
	}
	d.tasks = "none (not in the cgroup tree)"
	if d.cgroup != "" {
		if limit, err := os.ReadFile(filepath.Join(decodersCgroup, d.cgroup, "pids.max")); err == nil {
			d.tasks = strings.TrimSpace(string(limit))
		} else {
			d.tasks = "unreadable: " + err.Error()
		}
	}
	return d, nil
}

// decodersStep is the step decoders:
//
//	decoders watch  note each decoder that runs from now on
//	decoders [ms]   wait until one was seen since decoders watch (or one
//	                runs), then check each seen
//
// Where the image has no phone-decoders.socket (a computer's run) the
// decoders run beside their service, and it checks nothing.
func (r *Runner) decodersStep(arg string) error {
	arg = strings.TrimSpace(arg)
	ms, err := strconv.Atoi(arg)
	switch {
	case arg == "watch" || arg == "":
		ms = 10000
	case err != nil:
		return errors.New("usage: decoders watch | decoders [ms]")
	}
	if r.decoders != nil && arg == "watch" {
		r.decoders.end()
		r.decoders = nil
	}
	if _, err := os.Stat(decodersUnit); err != nil {
		if arg != "watch" {
			fmt.Fprintf(r.Out, "PHONE-DECODER: none checked: no %s here, the decoders run beside their service\n", decodersUnit)
		}
		return nil
	}
	if arg == "watch" {
		r.decoders = startDecoderWatch()
		return nil
	}
	w := r.decoders
	if w == nil {
		w = startDecoderWatch()
	}
	r.decoders = nil
	_, _ = r.waitFor(func(string) bool { return w.count() > 0 }, ms)
	seen := w.end()
	if len(seen) == 0 {
		return fmt.Errorf("no decoder (ffprobe, ffmpeg) ran in %d ms", ms*max(1, r.Scale))
	}
	var bad []string
	for _, d := range seen {
		fmt.Fprintf(r.Out, "PHONE-DECODER: %s\n", d)
		for _, p := range d.problems() {
			bad = append(bad, fmt.Sprintf("%s %d: %s", d.name, d.pid, p))
		}
	}
	if len(bad) > 0 {
		return errors.New(strings.Join(bad, "; "))
	}
	return nil
}
