package nfcd

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/hal/se"
)

// Applet hosts (30-nfc.md §6.3.1): applet kinds of the simulated eSE1 run
// by a process of the image, not compiled in. A drop-in of the image in
// share/phone/applet-hosts names each host: the kinds it runs and its
// socket, a file name in the run directory, where only root makes
// sockets (the image's socket unit, for phone-nfcd alone). An app writes
// neither, so no app registers a host. They are read at start, and only
// behind the simulated controller: behind a real one eSE1 is the eSE,
// whose applets the chip runs itself.
type appletHostFile struct {
	Kinds  []string `json:"kinds"`
	Socket string   `json:"socket"`
}

// appletHostWait is how long the element waits for a host's answer to
// one command.
var appletHostWait = se.AppletWait

// hostedKind is what a hosted kind may be called (the kind a load file
// names).
var hostedKind = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// appletHosts is the hosts of ctl's simulated element by kind, as the
// drop-ins in dir name them; nil behind any other controller. A drop-in
// that does not read is left out, and so is a kind compiled in or named
// by a drop-in before it (in the order of their names).
func appletHosts(ctl nfc.Controller, dir, runDir string) map[string]*se.AppletHost {
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(files) == 0 {
		return nil
	}
	if _, sim := ctl.(*nfc.Sim); !sim {
		log.Printf("applet hosts (%s): only the simulated element has them", dir)
		return nil
	}
	hosts := map[string]*se.AppletHost{}
	for _, f := range files {
		var d appletHostFile
		raw, err := os.ReadFile(f)
		if err == nil {
			err = json.Unmarshal(raw, &d)
		}
		if err == nil {
			err = d.check()
		}
		if err != nil {
			log.Printf("applet host %s: %v; left out", f, err)
			continue
		}
		h := &se.AppletHost{Path: filepath.Join(runDir, d.Socket), Wait: appletHostWait, Logf: log.Printf}
		for _, k := range d.Kinds {
			if appletCode[k] != nil || hosts[k] != nil {
				log.Printf("applet host %s: kind %q is taken; left out", f, k)
				continue
			}
			hosts[k] = h
		}
	}
	return hosts
}

// keepDormant gives kinds a dormant loader (se.Dormant) for each kind of
// im's applets and load files that is neither compiled in nor run by a
// host at this start: a host whose drop-in is gone. Its applets stay in
// eSE1, mute, their state and registry entries in each se.json written,
// and answer again at a start that finds the host.
func keepDormant(im se.Image, kinds map[string]func(json.RawMessage) (se.Applet, error)) {
	var named []string
	for _, a := range im.Applets {
		named = append(named, a.Kind)
	}
	if im.GP != nil {
		for _, f := range im.GP.LoadFiles {
			named = append(named, f.Kind)
		}
	}
	for _, k := range named {
		if kinds[k] == nil && hostedKind.MatchString(k) {
			kinds[k] = se.Dormant(k)
			log.Printf("applet kind %q: no drop-in names its host; its applets are kept, and answer nothing", k)
		}
	}
}

func (d appletHostFile) check() error {
	if d.Socket == "" || d.Socket != filepath.Base(d.Socket) || d.Socket == "." || d.Socket == ".." {
		return fmt.Errorf("socket %q: a file name in the run directory", d.Socket)
	}
	if len(d.Kinds) == 0 {
		return errors.New("no kinds")
	}
	for _, k := range d.Kinds {
		if !hostedKind.MatchString(k) {
			return fmt.Errorf("kind %q: a to z, 0 to 9, '.', '_' and '-', 64 at most", k)
		}
	}
	return nil
}
