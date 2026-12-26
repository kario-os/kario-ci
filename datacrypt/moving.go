package datacrypt

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kario-os/kario/statefile"
)

// How far a move at boot is (43-phone-partitions.md §11.9): phone-datakeys
// keeps it in MovingFile while it moves, and phone-charger --data-moving
// draws it before the Shell starts.

// Progress is how far a move is: Moved of Of directories moved, Now the
// one being moved ("" once none is).
type Progress struct {
	Moved, Of int
	Now       string
}

// MovingFile is where phone-datakeys keeps the Progress of the move at
// this boot, under its run directory, while it moves.
func MovingFile(runDir string) string { return filepath.Join(runDir, "datakeys", "moving") }

// WriteMoving leaves p in path: moved=, of= and now= lines.
func WriteMoving(path string, p Progress) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return statefile.Write(path, fmt.Appendf(nil, "moved=%d\nof=%d\nnow=%s\n", p.Moved, p.Of, p.Now), 0o644)
}

// ReadMoving is the Progress WriteMoving left in path.
func ReadMoving(path string) (Progress, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Progress{}, err
	}
	var p Progress
	for _, l := range strings.Split(string(raw), "\n") {
		k, v, _ := strings.Cut(l, "=")
		switch k {
		case "moved":
			p.Moved, err = strconv.Atoi(v)
		case "of":
			p.Of, err = strconv.Atoi(v)
		case "now":
			p.Now = v
		}
		if err != nil {
			return Progress{}, fmt.Errorf("%s: %w", path, err)
		}
	}
	if p.Of <= 0 || p.Moved < 0 || p.Moved > p.Of {
		return Progress{}, fmt.Errorf("%s: %d of %d moved", path, p.Moved, p.Of)
	}
	return p, nil
}
