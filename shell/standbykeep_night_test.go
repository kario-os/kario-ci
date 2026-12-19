package shell

import (
	"testing"
	"time"

	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/ui"
)

// beatDay is what a simulated day with the screen off did: the phone's
// wakes, by the push heartbeat ("heartbeat") or the RTC ("rtc"), the
// times the app got its heartbeat, its own connection's use and the
// standby phase it ended in.
type beatDay struct {
	start time.Time
	wakes []nightWake
	beats []time.Time
	use   ui.KeepaliveUse
	phase string
}

func (d *beatDay) count(by string) int {
	n := 0
	for _, w := range d.wakes {
		if w.by == by {
			n++
		}
	}
	return n
}

// longestGap is the longest time the app went without a heartbeat.
func (d *beatDay) longestGap() time.Duration {
	var gap time.Duration
	last := d.start
	for _, b := range d.beats {
		gap = max(gap, b.Sub(last))
		last = b
	}
	return gap
}

// dayBeat is pushd's heartbeat in runBeatDay.
const dayBeat = 28 * time.Minute

// runBeatDay runs a bar phone through 24 hours with the screen off,
// from an hour after it went off: a frozen app has its own connection
// with a heartbeat every 10 minutes; pushd's heartbeat comes dayBeat
// after the last line on its connection and wakes the phone (the modem),
// and rides the system's wakes for the app's heartbeat as pushd does
// (radio_active, at most once a half interval): the gateway's answer is a
// line on the connection. The RTC rings for the wake the Shell asked
// for. Each wake runs the housekeeping every offTick until the phone
// suspends again. setup runs before the app connects.
func runBeatDay(t *testing.T, setup func(*keepTest)) *beatDay {
	t.Helper()
	k := newKeepTest(t)
	c := k.c
	c.cfg.SKU = SKU{ID: "test-bar"}
	c.alarms, c.powerOverride = &alarmStore{}, &Power{Level: 82}
	s := &nightSleeper{c: c}
	c.sleep.sys, c.sleep.allowed = s, true
	if setup != nil {
		setup(k)
	}
	k.connect(600)
	k.a.frozen = true
	c.screen.off, c.screen.offAt = true, c.now().Add(-deepAfterByTime)
	c.pushUp = true
	c.pushWindow(dayBeat)
	c.standbyCheck()
	d := &beatDay{start: c.now()}
	by := ""
	s.by = func(wake time.Time) string {
		k.a.frozen = true
		at := wake
		by = "rtc"
		if next := c.keep.lastPush.Add(dayBeat); next.Before(at) {
			at, by = next, "heartbeat"
		}
		moveTo(c, at)
		if by == "rtc" {
			return "alarmtimer"
		}
		return "modem"
	}
	look := func() {
		for _, ev := range k.events() {
			if ev == ui.KeepaliveBeat {
				d.beats = append(d.beats, c.now())
			}
		}
	}
	var ride time.Time
	end := d.start.Add(24 * time.Hour)
	for c.now().Before(end) {
		own := k.use().Own
		c.keepaliveTick()
		if k.use().Own > own && (ride.IsZero() || c.now().Sub(ride) > dayBeat/2) {
			ride = c.now()
			c.pushWindow(dayBeat)
		}
		look()
		c.checkSleep()
		if !c.sleep.going {
			moveTo(c, c.now().Add(offTick))
			continue
		}
		for wait := time.After(10 * time.Second); c.sleep.going; {
			select {
			case f := <-c.ev:
				f()
			case <-wait:
				t.Fatal("the phone did not wake")
			}
		}
		if !c.now().Before(end) {
			break
		}
		d.wakes = append(d.wakes, nightWake{c.now(), by})
		if by == "heartbeat" {
			c.pushWindow(dayBeat)
		}
		look()
	}
	d.use, d.phase = k.use(), c.standbyPhase()
	return d
}

// docs/28 §13.3, docs/21 §8.2: in deep standby the system never wakes for
// an app's own connection alone; its 10-minute heartbeat rides the push
// heartbeat from half its interval on, so the phone wakes only for the
// push heartbeats, each carrying the app's. The system used to wake for
// the app at each deadline, 6 times an hour, with pushd's keep-alive
// riding those wakes (push's TestBatchedHeartbeats): 144 wakes a day for
// the push heartbeat's 51.
func TestDeepStandbyOwnHeartbeats(t *testing.T) {
	d := runBeatDay(t, nil)
	if d.phase != standbyDeep {
		t.Fatalf("the day ended in %s standby", d.phase)
	}
	beats, rtc := d.count("heartbeat"), d.count("rtc")
	t.Logf("%d wakes in a day: %d the push heartbeat's, %d the RTC's; the app's heartbeats: %d (%d of its own, %d riding), at most %s apart",
		len(d.wakes), beats, rtc, len(d.beats), d.use.Own, d.use.Shared, d.longestGap().Round(time.Second))
	if rtc != 0 || d.use.Own != 0 {
		t.Errorf("%d wakes in a day, %d of them the push heartbeat's: the system woke the phone %d more times, %d of them for the app's heartbeat alone",
			len(d.wakes), beats, rtc, d.use.Own)
	}
	if want := int(push.WakesPerDay(dayBeat)); beats != want {
		t.Errorf("%d push heartbeats in a day, want %d", beats, want)
	}
	if len(d.beats) != beats || d.use.Shared != beats {
		t.Errorf("the app got %d heartbeats (%d riding) in %d push heartbeats", len(d.beats), d.use.Shared, beats)
	}
	if gap := d.longestGap(); gap > dayBeat+push.KeepaliveSlack {
		t.Errorf("the app went %s without a heartbeat", gap.Round(time.Second))
	}
}
