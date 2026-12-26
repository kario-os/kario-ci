package shell

import (
	"errors"

	"github.com/kario-os/kario/hal/sensor"
)

// The proximity sensor by the earpiece (hal/sensor's Proximity) tells the
// call screen's ear check whether the phone is at the face (calltouch.go).
// It is started only while a call is up, past ringing in, with its sound
// on the earpiece, and stopped otherwise, for power; each change it reads
// comes to the loop as setProximity. Stopped, failed or gone, its word is
// forgotten (proxUnknown), and touch at the ear is off until woken.
//
// Whether the phone has one at all (hasProx) is what it really has: one
// the board lists among its parts, found or not, read or not (a driver
// missing or failing is a fault, not a phone without one: touch at the
// ear stays off until woken); on a board whose sensors a sensor program
// serves, one until the program's list has none (sensor.ErrNoSensor),
// again from its first reading. A phone without one has no ear check: in
// a call touch works as outside one.
//
// Near, the panel goes dark too (Android's proximity screen-off wake
// lock), the call's largest draw after the radio: the backlight fades out
// and the renderer turns the panel off as for the screen going off, but
// the screen stays on for the rest of the Shell (no lock, no suspend, no
// timeout; the renderer keeps its frame and gets no new ones, touches
// press nothing). Far, the sensor forgotten or the call over, the panel
// comes on again and the timeout starts over. Keys keep their meaning,
// and a volume key sets the volume without lighting it; the power key
// hangs up where Power key ends call is on, and otherwise lights the
// panel, the sensor's near ignored until it reads again (ignoreNear).

// openProximity opens the board's proximity sensor: through the sensor
// program on a board whose sensors it serves; on IIO only where the board
// lists one among its parts, as an IIO proximity device may be another
// (a SAR sensor by an antenna) than the one by the earpiece.
func (c *Core) openProximity(sku SKU) {
	if !sku.Proximity && sku.Sensors != sensor.BackendHub {
		c.log.Printf("proximity sensor: none on this board: touch in a call as outside one")
		return
	}
	c.screen.hasProx = true
	p, err := sensor.OpenProximity(sku.Sensors, sku.ProximityNear)
	switch {
	case err != nil:
		c.log.Printf("%v: touch at the ear off until woken", err)
	case p == nil:
		c.log.Printf("proximity sensor: the board lists one, none on IIO: touch at the ear off until woken")
	default:
		c.log.Printf("proximity sensor %s", p.Name())
		c.useProximity(p)
	}
}

// useProximity takes p as the proximity sensor; its readings come to the
// loop from a goroutine of their own.
func (c *Core) useProximity(p sensor.Proximity) {
	c.screen.prox, c.screen.hasProx = p, true
	go func() {
		for r := range p.Changes() {
			c.Post(func() { c.proximityRead(p, r) })
		}
	}()
	c.followProximity()
}

// proxWanted: a call is up, not only ringing in, with its sound on the
// earpiece.
func (c *Core) proxWanted() bool {
	if c.callOffEar() {
		return false
	}
	if len(c.calls) > 0 {
		return true
	}
	for _, call := range c.cells {
		if call.State != "ended" && call.State != "incoming" {
			return true
		}
	}
	return false
}

// followProximity starts or stops the proximity sensor as the call goes.
func (c *Core) followProximity() {
	p := c.screen.prox
	if p == nil {
		return
	}
	on := c.proxWanted()
	if on == c.screen.proxOn {
		return
	}
	c.screen.proxOn = on
	if on {
		p.Start()
		c.log.Printf("proximity sensor %s: on (a call at the ear)", p.Name())
		return
	}
	p.Stop()
	c.log.Printf("proximity sensor %s: off", p.Name())
	c.forgetProximity()
}

// atFace: the proximity sensor, running for a call at the ear, says the
// phone is at the face.
func (c *Core) atFace() bool { return c.screen.proxOn && c.callTouch.prox == proxNear }

// faceWanted: the screen is on with the phone at the face, and the
// bring-up switch does not keep the panel on.
func (c *Core) faceWanted() bool {
	s := &c.screen
	return !s.off && !s.stayOn && c.atFace()
}

// followFace darkens the panel at the face and lights it again away from
// it.
func (c *Core) followFace() {
	s := &c.screen
	face := c.faceWanted()
	if face == s.face {
		return
	}
	s.face = face
	if face {
		s.dimmed = false
		// A finger down as the phone reaches the face is the cheek's.
		c.touch = touchState{n: c.touch.n}
		c.darken()
		c.screenLog("screen: the panel off at the face (a call at the ear)")
		return
	}
	s.active = c.now()
	c.panelPower(true)
	c.lightUp()
	c.keyLight()
	c.screenLog("screen: the panel on again (no longer at the face)")
}

// ignoreNear: the power key lights the panel at the face, as Android's
// wakes the screen past the sensor (ignoreProximitySensorUntilChanged): its
// near is forgotten, and it counts from its next reading, a change.
func (c *Core) ignoreNear(by string) {
	if !c.atFace() {
		return
	}
	c.log.Printf("proximity: near ignored until the sensor reads again (%s)", by)
	c.forgetProximity()
}

// proximityRead is a reading of p; one coming after it was stopped is
// old.
func (c *Core) proximityRead(p sensor.Proximity, r sensor.ProximityReading) {
	if p != c.screen.prox || !c.screen.proxOn {
		return
	}
	switch {
	case errors.Is(r.Err, sensor.ErrNoSensor):
		c.log.Printf("proximity sensor %s: %v: none on this phone, touch in a call as outside one", p.Name(), r.Err)
		c.forgetProximity()
		c.knowProximity(false)
	case r.Err != nil:
		c.log.Printf("proximity sensor %s: %v: touch at the ear off until woken", p.Name(), r.Err)
		c.forgetProximity()
	default:
		c.knowProximity(true)
		c.setProximity(r.Near)
	}
}

// SetProximityPresent stands in for a board without a proximity sensor
// (selftest: the emulator's sensors HAL has one, the 6T none to read);
// true gives the sensor back, started if a call at the ear wants it.
func (c *Core) SetProximityPresent(on bool) {
	s := &c.screen
	switch {
	case !on && !s.proxTaken:
		if s.prox != nil && s.proxOn {
			s.prox.Stop()
		}
		s.proxTaken, s.noProx, s.noProxHas = true, s.prox, s.hasProx
		s.prox, s.proxOn, s.hasProx = nil, false, false
	case on && s.proxTaken:
		s.prox, s.hasProx = s.noProx, s.noProxHas
		s.proxTaken, s.noProx = false, nil
		c.followProximity()
	default:
		return
	}
	c.callTouch.prox = proxUnknown
	c.followFace()
	c.sendCallHint()
}

// knowProximity: the phone has a proximity sensor or not, as its sensor
// program's list or a reading says.
func (c *Core) knowProximity(has bool) {
	if c.screen.hasProx == has {
		return
	}
	c.screen.hasProx = has
	if has {
		c.log.Printf("proximity sensor %s: read: touch at the ear as it says", c.screen.prox.Name())
	}
	c.sendCallHint()
}
