package sensor

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/kario-os/kario/hal"
)

// Motion is an accelerometer's own low-power activity engine, which goes
// on counting while the phone sleeps (the BMA400 of the reference phones,
// 24-sku-framework.md §9.3: its step counter and activity recognition).
// The Shell reads it at a wake to tell whether the phone moved, never as
// a wake-up source (28-battery.md §13.3).
type Motion interface {
	// Moved: the phone moved since the call before (at the first, whether
	// it moves now).
	Moved() (bool, error)
	Name() string
}

// IIOMotion is an accelerometer of the IIO subsystem with a step counter
// (in_steps_input) or activity recognition (in_activity_still_input, 1
// while it sees the phone still), as the kernel's bma400 driver gives
// them.
type IIOMotion struct {
	dir, name string
	steps     float64
	counted   bool
}

// OpenMotion is the first IIO device with a step counter or activity
// recognition, its step counter turned on (in_steps_en; root only); nil
// when there is none.
func OpenMotion() *IIOMotion {
	ents, _ := os.ReadDir(iioRoot())
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), "iio:device") {
			continue
		}
		dir := filepath.Join(iioRoot(), e.Name())
		if !exists(filepath.Join(dir, "in_steps_input")) && !exists(filepath.Join(dir, "in_activity_still_input")) {
			continue
		}
		if en := filepath.Join(dir, "in_steps_en"); exists(en) && read(en) != "1" {
			_ = hal.WriteAttr(en, []byte("1"))
		}
		return &IIOMotion{dir: dir, name: read(filepath.Join(dir, "name"))}
	}
	return nil
}

func (m *IIOMotion) Name() string { return m.name }

// Moved: the step count changed since the read before, or the activity
// engine does not see the phone still now.
func (m *IIOMotion) Moved() (bool, error) {
	moved, read := false, false
	if n, ok := number(filepath.Join(m.dir, "in_steps_input")); ok {
		read = true
		moved = m.counted && n != m.steps
		m.steps, m.counted = n, true
	}
	if still, ok := number(filepath.Join(m.dir, "in_activity_still_input")); ok {
		read = true
		moved = moved || still == 0
	}
	if !read {
		return false, errors.New(m.name + ": neither the step count nor the activity reads")
	}
	return moved, nil
}
