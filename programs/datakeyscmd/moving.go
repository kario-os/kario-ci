package datakeyscmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strings"

	"github.com/kario-os/kario/datacrypt"
)

// movingUnit draws how far a move at boot is (phone-charger --data-moving,
// 43-phone-partitions.md §11.9) from datacrypt.MovingFile(phoneRunDir).
// phone-datakeys starts it once there is a directory to move and stops it
// before it ends, so before the Shell starts; the unit's conditions keep
// it off where nothing would draw (no phone.gui=1, no renderer).
const movingUnit = "phone-datamoving.service"

// phoneRunDir is the run directory movingUnit reads: a phone-datakeys with
// another (a selftest's) starts no unit.
var phoneRunDir = "/run/phone"

// systemctl runs systemctl (a test's in its place).
var systemctl = func(args ...string) error {
	out, err := exec.Command("systemctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s: %w %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// movingScreen keeps how far the move is in its run directory's
// datacrypt.MovingFile and has movingUnit draw it from the first word on.
type movingScreen struct {
	say    func(string, ...any)
	runDir string
	// asked: the unit's start was asked for; up: and taken.
	asked, up bool
}

func (s *movingScreen) path() string { return datacrypt.MovingFile(s.runDir) }

// tell is datacrypt.MoveTelling's.
func (s *movingScreen) tell(p datacrypt.Progress) {
	if p.Now != "" {
		s.say("moving %s into its class: %d of %d", p.Now, p.Moved+1, p.Of)
	}
	if err := datacrypt.WriteMoving(s.path(), p); err != nil {
		s.say("how far the move is, for the display: %v", err)
		return
	}
	if s.asked || s.runDir != phoneRunDir {
		return
	}
	s.asked = true
	if err := systemctl("start", "--no-block", movingUnit); err != nil {
		s.say("the display of the move: %v", err)
		return
	}
	s.up = true
}

// end stops the unit, then removes the file.
func (s *movingScreen) end() {
	if s.up {
		if err := systemctl("stop", movingUnit); err != nil {
			s.say("the display of the move: %v", err)
		}
	}
	if err := os.Remove(s.path()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.say("how far the move is, for the display: %v", err)
	}
}
