package ucm

import (
	"bytes"
	"cmp"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kario-os/kario/subproc"
)

// Arecord is alsa-utils' arecord as the Router's Recorder: 16 kHz mono,
// as factory's microphone check records, to /dev/null. One that ends
// while its PCM is held (the PCM busy, the card gone) runs again after
// Retry; Log gets each new reason once.
type Arecord struct {
	Path  string        // "arecord", looked up in PATH, when empty
	Retry time.Duration // 10 s when 0
	Log   func(string)

	mu   sync.Mutex
	pcm  string
	run  int // which Hold the arecord running is for
	cmd  *exec.Cmd
	done chan struct{}
	told string
}

// arecordWhere is how arecord starts an error: its name and source line.
var arecordWhere = regexp.MustCompile(`^arecord: \w+:\d+: `)

func (a *Arecord) Hold(pcm string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if pcm == a.pcm {
		return
	}
	a.stop()
	a.pcm, a.told = pcm, ""
	if pcm != "" {
		a.start(a.run)
	}
}

// start runs arecord on the PCM held for Hold run; mu held.
func (a *Arecord) start(run int) {
	cmd := subproc.Command(cmp.Or(a.Path, "arecord"), "-q", "-D", a.pcm, "-t", "raw", "-f", "S16_LE", "-c", "1", "-r", "16000", "/dev/null")
	var said bytes.Buffer
	cmd.Stderr = &said
	if err := subproc.Start(cmd); err != nil {
		a.failed(run, err.Error())
		return
	}
	done := make(chan struct{})
	a.cmd, a.done = cmd, done
	go func() {
		err := cmd.Wait()
		close(done)
		a.mu.Lock()
		defer a.mu.Unlock()
		if run != a.run {
			return
		}
		a.cmd, a.done = nil, nil
		lines := strings.Split(strings.TrimSpace(said.String()), "\n")
		why := arecordWhere.ReplaceAllString(strings.TrimSpace(lines[len(lines)-1]), "")
		if why == "" && err != nil {
			why = err.Error()
		}
		a.failed(run, cmp.Or(why, "arecord ended"))
	}()
}

// failed logs why arecord is not running, unless it was the last reason,
// and runs it again after Retry; mu held.
func (a *Arecord) failed(run int, why string) {
	retry := cmp.Or(a.Retry, 10*time.Second)
	if why != a.told && a.Log != nil {
		a.Log(fmt.Sprintf("call microphone %s: %s (again in %v)", a.pcm, why, retry))
	}
	a.told = why
	time.AfterFunc(retry, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if run == a.run && a.cmd == nil {
			a.start(run)
		}
	})
}

// stop ends the arecord running and waits for it: its PCM's routes may
// change next; mu held.
func (a *Arecord) stop() {
	a.run++
	if a.cmd == nil {
		return
	}
	_ = a.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-a.done:
	case <-time.After(2 * time.Second):
		_ = a.cmd.Process.Kill()
		<-a.done
	}
	a.cmd, a.done = nil, nil
}
