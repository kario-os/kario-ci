package shell

import (
	"fmt"
	"os"

	"github.com/kario-os/kario/hal/input"
)

// LidEnv, when set, says the phone's lid is an input device the lid step
// makes and moves from user space (uinput): QEMU's harness sets it for the
// emulator's flip (yocto/qemu-selftest.sh, SKU qemu-flip), whose machine
// has no lid and whose login manager ignores one. Unset (a developer's
// machine, whose login manager would suspend it at a shut lid; a phone,
// whose lid a person moves), the step tells the Shell as a renderer would.
const LidEnv = "PHONE_SELFTEST_LID"

// lidMover is the lid's input device (input.Switch).
type lidMover interface {
	Set(on bool) error
	Close() error
}

// lidKernel makes the lid's input device and reads its state back as a
// renderer finds a lid (paint/src/lid.rs: its name and SW_LID); tests
// replace it.
var lidKernel = struct {
	make func(name string) (lidMover, error)
	read func(name string) (shut bool, err error)
}{
	make: func(name string) (lidMover, error) { return input.NewSwitch(name, input.SwLid) },
	read: func(name string) (bool, error) {
		nodes := input.WithSwitch(name, input.SwLid)
		if len(nodes) != 1 {
			return false, fmt.Errorf("%d input devices called %q report SW_LID", len(nodes), name)
		}
		return input.SwitchOn(nodes[0], input.SwLid)
	},
}

// lid shut|open. With LidEnv the lid's input device (sku.json's lid, made
// at the first step and kept while the Shell runs) is moved, and the
// Shell told once the kernel has it there: the headless renderer reads no
// input devices, so the step reads it back as a renderer would. Without,
// the Shell is told.
func (r *Runner) lid(shut bool) error {
	name := r.C.cfg.SKU.Lid
	if os.Getenv(LidEnv) == "" || name == "" {
		return r.C.SetLid(shut)
	}
	if r.lidSwitch == nil {
		s, err := lidKernel.make(name)
		if err != nil {
			return fmt.Errorf("lid: %w", err)
		}
		r.lidSwitch = s
		r.C.Trace("lid: the input device %q made (uinput)", name)
	}
	if err := r.lidSwitch.Set(shut); err != nil {
		return fmt.Errorf("lid: %w", err)
	}
	var got bool
	var err error
	if _, ok := r.waitFor(func(string) bool {
		got, err = lidKernel.read(name)
		return err == nil && got == shut
	}, 3000); !ok {
		if err != nil {
			return fmt.Errorf("lid: %w", err)
		}
		return fmt.Errorf("lid: moved, the kernel has it %s", map[bool]string{true: "shut", false: "open"}[got])
	}
	return r.C.SetLid(got)
}
