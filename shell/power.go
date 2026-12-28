package shell

import (
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"

	halpower "github.com/kario-os/kario/hal/power"
)

// Power is the battery as the scheduler and the status bar see it.
type Power struct {
	Level    int  // percent
	Charging bool // on external power (charging or full)
	// Fast: the charger negotiated more than USB's default (USB PD, a
	// dedicated charger: hal/power).
	Fast bool
	// Detecting: the charger just plugged in is not known yet (Fast is not).
	Detecting bool
	// Plug: a charger says whether it is plugged in, so Charging false is
	// the cable out (hal/power).
	Plug bool
	// Draining: on external power, the battery discharging: a source
	// weaker than the phone's draw (a computer's USB port; hal/power).
	Draining bool
	// Simulated: no battery in this machine (a developer machine, QEMU); the
	// values are a stand-in a test may change.
	Simulated bool
	// NotReady: the battery does not answer (hal/power's Supply.NotReady:
	// the QCM6490 phones' until the ADSP's battery manager is up, and again
	// while the ADSP restarts); the rest is the last reading it answered
	// since the Shell started, or Unknown.
	NotReady bool
	// NoLevel: the battery's level did not answer the last read while the
	// chargers did (hal/power's Supply.NoLevel: the 6T's bq27411 failing an
	// I2C read): Level is the last level it answered since the Shell
	// started, or Unknown; the rest is this read's.
	NoLevel bool
	// Unknown: NotReady or NoLevel with no level to keep: Level says
	// nothing, and with NotReady neither does Charging. Nothing turns or
	// refuses on the battery's level (the battery saver, the low and the
	// empty battery, the installs' floors, the computer's hold), and with
	// NotReady what waits for the charger (Install Tonight, the jobs that
	// ask for it) waits.
	Unknown bool
}

var simulatedPower = Power{Level: 82, Simulated: true}

// readSupply is the battery and its charger (tests replace it).
var readSupply = halpower.Read

// supplyState is what power keeps of the battery's readings.
type supplyState struct {
	mu sync.Mutex
	// good: the last reading the battery answered (read: there is one);
	// waiting: it did not answer the last read; noLevel: its level did
	// not.
	good    Power
	read    bool
	waiting bool
	noLevel bool
}

func (c *Core) power() Power {
	if c.powerOverride != nil {
		return *c.powerOverride
	}
	s, ok := readSupply()
	if !ok {
		return simulatedPower
	}
	return c.supplied(Power{Level: s.Level, Charging: s.Charging, Fast: s.Fast, Detecting: s.Detecting, Plug: s.Plug, Draining: s.Draining, NoLevel: s.NoLevel}, s.NotReady)
}

// supplied is the reading p, or, while the battery does not answer, the
// last reading it answered (Unknown without one); a reading without a
// level (p.NoLevel) gets the last level answered. The battery and its
// level stopping and starting to answer are logged once each, not at
// every read.
func (c *Core) supplied(p Power, notReady bool) Power {
	s := &c.supply
	s.mu.Lock()
	defer s.mu.Unlock()
	if !notReady {
		again := map[bool]string{true: " again"}[s.read]
		switch {
		case p.NoLevel && !s.noLevel && s.read:
			c.log.Printf("power: the battery's level does not answer: keeping %d%% until it does", s.good.Level)
		case p.NoLevel && !s.noLevel:
			c.log.Printf("power: the battery's level does not answer yet: nothing turns on it until it does")
		case !p.NoLevel && s.noLevel:
			c.log.Printf("power: the battery's level answers%s: %d%%", again, p.Level)
		}
		s.noLevel = p.NoLevel
		switch {
		case p.NoLevel && s.read:
			p.Level = s.good.Level
		case p.NoLevel:
			p.Level, p.Unknown = 0, true
		}
		if s.waiting {
			s.waiting = false
			c.log.Printf("power: the battery answers%s: %s", again, powerNote(p))
		}
		if !p.Unknown {
			s.good, s.read = p, true
		}
		return p
	}
	held := Power{Unknown: true}
	if s.read {
		held = s.good
	}
	held.NotReady = true
	if !s.waiting {
		s.waiting = true
		if held.Unknown {
			c.log.Printf("power: the battery does not answer yet: nothing turns on its level until it does")
		} else {
			c.log.Printf("power: the battery does not answer: keeping its last reading (%s) until it does", powerNote(held))
		}
	}
	return held
}

// powerNote is a reading for the log.
func powerNote(p Power) string {
	level := fmt.Sprintf("%d%%", p.Level)
	if p.Unknown {
		level = "its level not known"
	}
	if p.Charging {
		return level + ", on external power"
	}
	return level + ", off external power"
}

// watchSupplies is the kernel's power supply uevents (tests replace it).
var watchSupplies = halpower.Watch

// watchPower: on a phone with a battery the kernel's word that a supply
// changed (the charger plugged in or out) has the charger checked at once,
// not at the next housekeeping (every offTick with the screen off); a
// plug that wakes the phone from suspend (the PMI8998's cable interrupt
// is a wake-up source) lights the screen as soon as the Shell runs again.
func (c *Core) watchPower(sku SKU) {
	if sku.ID == "" {
		return
	}
	if _, ok := readSupply(); !ok {
		return
	}
	var due atomic.Bool
	err := watchSupplies(func() {
		if due.CompareAndSwap(false, true) {
			c.Post(func() {
				due.Store(false)
				c.checkCharger()
			})
		}
	})
	if err != nil {
		c.log.Printf("power: no uevents (%v): the charger is checked with the housekeeping", err)
	}
}

// SetPower stands in for the battery (tests): level and charging.
func (c *Core) SetPower(p Power) {
	p.Simulated = true
	charging := c.power().Charging
	c.powerOverride = &p
	c.checkSaver()
	if p.Charging != charging {
		c.runJobs()
	}
}

// unknownLevel is the text renderers' level of a battery that has not
// answered yet (Unknown), in place of its percentage; the outer display's
// in phone-paint (paint/src/outer.rs) is the same.
const unknownLevel = "--%"

// levelText is the battery's level as the text renderers write it.
func levelText(level int, unknown bool) string {
	if unknown {
		return unknownLevel
	}
	return strconv.Itoa(level) + "%"
}

// batteryMark is the text renderer's battery: its percentage (unknownLevel
// before the battery first answers), or a battery sign (the percentage
// turned off, battery_percent, or no room).
func (c *Core) batteryMark(percent bool) string {
	p := c.shownPower()
	level := levelText(p.Level, p.Unknown)
	if !percent {
		level = "🔋"
	}
	if p.Charging {
		return "⚡" + level
	}
	return level
}
