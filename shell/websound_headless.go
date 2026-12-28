package shell

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/kario-os/kario/audio"
)

// webSoundStep is web-sound <ms> [timeout]: phone-audiod read at least ms
// of sound from a media stream of the browser's, a page's, and logged it
// as the stream ended (audiodLogged).
func (r *Runner) webSoundStep(arg string) error {
	f := strings.Fields(arg)
	want, err := 0, errors.New("usage: web-sound <ms> [timeout]")
	if len(f) == 1 || len(f) == 2 {
		want, err = strconv.Atoi(f[0])
	}
	timeout := 15000
	if err == nil && len(f) == 2 {
		timeout, err = strconv.Atoi(f[1])
	}
	if err != nil {
		return err
	}
	if !r.C.Sandboxed() {
		fmt.Fprintln(r.Out, "PHONE-WEB-SOUND not checked: the web view is not in the phone's sandbox, whose GStreamer plays pages' sound")
		return nil
	}
	in := func(s audio.Stream) bool {
		return s.App == appBrowser && s.Category == audio.Media && s.HeardMS >= want
	}
	var found audio.Stream
	var last []audio.Stream
	_, ok := r.waitFor(func(string) bool {
		if i := slices.IndexFunc(r.heard, in); i >= 0 {
			found = r.heard[i]
			return true
		}
		st, err := r.C.AudioState()
		last = st
		if i := slices.IndexFunc(st, in); err == nil && i >= 0 {
			found = st[i]
			return true
		}
		return false
	}, timeout)
	heard := r.heard
	r.heard = nil
	if !ok {
		return fmt.Errorf("web-sound %d: phone-audiod read less sound from every media stream of %s: streams are %+v (reported since the last input or audio step: %+v)",
			want, appBrowser, last, heard)
	}
	head := fmt.Sprintf("stream %s of %s (%s, %q) ended: ", found.ID, appBrowser, audio.Media, found.Name)
	var line string
	var lerr error
	if _, ok := r.waitFor(pollEvery(unitPoll, func() bool {
		line, lerr = r.audiodLogged(head, "of sound read from its ring")
		return line != ""
	}), timeout); !ok {
		if lerr != nil {
			return fmt.Errorf("web-sound: phone-audiod's log: %w", lerr)
		}
		return fmt.Errorf("web-sound: phone-audiod read %d ms of sound from %s but logged no end of it (%q)", found.HeardMS, found.ID, head)
	}
	fmt.Fprintf(r.Out, "PHONE-WEB-SOUND %s %q: %d ms of sound read; %s\n", found.ID, found.Name, found.HeardMS, line)
	return nil
}

// audiodLogged is the last line of phone-audiod's log holding text and
// ending in end, or "": the log of the Shell's own audiod (a selftest's,
// the emulator's too) in the run directory, else the journal of the
// phone's service.
func (r *Runner) audiodLogged(text, end string) (string, error) {
	var lines []string
	if raw, err := os.ReadFile(filepath.Join(r.C.cfg.RunDir, "phone-audiod.log")); err == nil {
		lines = strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	} else {
		out, err := unitJournal("phone-audiod.service")
		if err != nil {
			return "", err
		}
		for _, e := range journalLines(out) {
			lines = append(lines, e.msg)
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(lines[i], text) && strings.HasSuffix(lines[i], end) {
			return lines[i], nil
		}
	}
	return "", nil
}
