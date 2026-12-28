package shell

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Health (R40): what the update health check (phone-ota's ota-healthy)
// waits for before it marks a new system slot good: the shell runs, its
// renderer answered the handshake, and an app starts and speaks the
// protocol (the settings app, started in the background and stopped once
// it is ready). The shell writes the file once; a slot whose shell never
// gets there is not marked good, and after its tries the phone goes back
// to the last good slot. Factory mode starts no app (spawn): there the
// factory screen is what the boot has to bring up, so the file is written
// once it lists the test runner's checks (app=factory); otherwise each of
// the line's boots before provisioning would spend a try of a slot on
// trial where the bootloader keeps the slot (43-phone-partitions.md §8.4).
// A check that failed on a slot on trial is recorded next to the file, for
// the shell to restart into the slot's next try (updatetrial.go).

const (
	healthApp     = "com.phone.settings"
	healthTimeout = 60 * time.Second
)

// CheckHealth writes path once the shell, its renderer (named, "" without
// one) and an app, or in factory mode the factory screen, are up.
func (c *Core) CheckHealth(path, renderer string) {
	if path == "" {
		return
	}
	write := func(app string, took time.Duration) bool {
		line := fmt.Sprintf("shell=%s renderer=%q app=%s ready_ms=%d\n", shownVersion(), renderer, app, took.Milliseconds())
		if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
			c.log.Printf("health: %v", err)
			return false
		}
		c.log.Printf("health: %s", line[:len(line)-1])
		return true
	}
	c.Post(func() {
		c.update.trial.file = filepath.Join(filepath.Dir(path), trialFailedFile)
		if f := c.factory; f != nil {
			c.factoryHealth(f, write)
			return
		}
		a := c.appByID(healthApp)
		if a == nil {
			c.log.Printf("health: no %s in the image", healthApp)
			return
		}
		ours := !a.running
		if ours {
			a.arg = ""
			if err := c.spawn(a); err != nil {
				c.log.Printf("health: %s does not start: %v", healthApp, err)
				return
			}
		}
		deadline := time.Now().Add(healthTimeout)
		var poll func()
		poll = func() {
			switch {
			case a.ready:
				if write(a.M.ID, time.Since(a.started)) && ours && c.fg != a {
					c.endApp(a, endUnhurried)
				}
			case !a.running || time.Now().After(deadline):
				c.log.Printf("health: %s did not come up", healthApp)
			default:
				time.AfterFunc(200*time.Millisecond, func() { c.Post(poll) })
			}
		}
		poll()
	})
}

// factoryHealth is CheckHealth in factory mode: the factory screen is up
// once the runner's plan is there; until then it waits for the runner.
func (c *Core) factoryHealth(f *factoryMode, write func(app string, took time.Duration) bool) {
	start := time.Now()
	deadline := start.Add(healthTimeout)
	var poll func()
	poll = func() {
		switch {
		case f.plan != nil:
			write("factory", time.Since(start))
		case time.Now().After(deadline):
			c.log.Printf("health: the factory screen did not come up: %s", cmp.Or(f.err, "no plan from the test runner"))
		default:
			time.AfterFunc(200*time.Millisecond, func() { c.Post(poll) })
		}
	}
	poll()
}
