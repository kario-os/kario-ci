package shell

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/kario-os/kario/hal/pm"
	"github.com/kario-os/kario/hal/powerlog"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/ui"
)

// System sleep, Android's autosleep with the shell as the only one holding
// wake locks: it sees everything that needs the CPU (one someone else
// holds in /sys/power/wake_lock keeps the kernel up, and the Shell from
// trying). Once the screen has been off a while with no call, no sound,
// no update installing, no trusted computer using the USB link (or kept
// by its developer option, stayawake.go) and no app woken for a push or
// a job, the whole phone suspends (to RAM where the board can,
// else to idle). The RTC wakes it a little before the next alarm or job
// deadline and at least every maintenance interval. Those wakes are the
// CPU's, not the radio's: the modem stays idle until something sends, so
// no heartbeat rides a wake by itself, only what it brings (a batch of
// jobs, a heartbeat due; 28-battery.md §8). The modem wakes it for calls
// and messages, the keys for the user, Wi-Fi when its link is lost (it
// stays connected asleep, wifisleep.go, its DHCP lease renewed after a
// long sleep, wifilease.go), the NFC
// controller for a reader (phone-nfcd makes its interrupt a wake-up
// source; the phone stays up while the field lasts). What a wake
// brings gets awakeAfterWake before the next suspend. The kernel's
// wakeup_count handshake (hal/pm) keeps a key pressed while deciding from
// being lost. The notification light keeps blinking only where its blink
// is the LED controller's own (blink_set); the kernel's timer trigger
// stops with the CPU.
//
// Two parts of a flip change this (24-sku-framework.md §9.10.10). An
// outer display that shows the clock asleep (outer.go) has the RTC wake
// the phone at each minute; that wake redraws the time and suspends again
// at once, without awakeAfterWake and without the housekeeping, unless it
// finds something else to do, which makes it a wake like any other. With
// the lid shut (lid.go) the maintenance wake waits for the push
// connection's next heartbeat, a wake that comes anyway, so the phone has
// one periodic wake instead of two; so it does on every phone in deep
// standby, which holds jobs to its maintenance windows (standbywindow.go).
// Near an empty battery the maintenance wake comes sooner, lid or not
// (lowbattery.go), so that the phone sees the battery empty and powers
// off in order.
//
// On every phone a wake the RTC did not ring for that brings the push
// gateway's heartbeat (its ping on pushd's idle connection) and nothing
// else suspends again beatSettle after the ping, once the housekeeping has
// run in it, instead of awakeAfterWake after the wake; a push, data on an
// app's own connection or a notification in the same wake gives it the
// whole awakeAfterWake. The battery's wake (batteryWakeAt) suspends again
// beatSettle after the wake in the same way, once the housekeeping in it
// has read the battery not empty.

const (
	sleepAfter     = 30 * time.Second
	maintenance    = 15 * time.Minute
	awakeAfterWake = 10 * time.Second
	// beatSettle: the kernel's delayed ACK of the ping (200 ms at most) and
	// whatever came in the same radio burst (an SMS) get through first.
	beatSettle = 2 * time.Second
	// wakeEarly: resuming takes a moment, and an alarm must ring on time.
	wakeEarly = 3 * time.Second
	// rtcEarly: the RTC counts whole seconds from a phase of its own, so
	// its alarm may ring up to a second before the time asked.
	rtcEarly = time.Second
	// sleepRetry: after a failed suspend the next try waits this long,
	// twice as long after each failure in a row, maintenance at most.
	sleepRetry = 30 * time.Second
	// abortsQuick: suspends a wake-up event calls off in a row that are
	// tried again as soon as the phone may sleep (the event is handled by
	// then). Past them a source keeps firing (report 009: the modem's QRTR
	// channel for an hour, every try torn down and set up again): the next
	// waits sleepRetry, twice as long after each, abortsRetryMax at most,
	// so a source that stops costs at most that much sleep.
	abortsQuick    = 3
	abortsRetryMax = 2 * time.Minute
	// countWait: reading the wake-up count blocks while a kernel wake-up
	// source is active (a driver's, which WakeLocks does not list, or a
	// wake lock taken since it was read); past this the Shell says which,
	// and the power log ticks on.
	countWait = 3 * time.Second
)

var errStayAwake = errors.New("something needs the CPU again")

type sleepState struct {
	sys pm.Sleeper
	// allowed: the board sleeps; scripts turn it on for the cases that
	// test it (a suspended emulator would stall the others).
	allowed bool
	going   bool
	woke    time.Time
	sleeps  int
	slept   time.Duration
	why     string // what keeps the phone awake now
	wokenBy string // what woke it last
	// logged: the why last logged in this stretch with the screen off.
	logged string
	// countHeld: reading the count has blocked past countWait, held by a
	// kernel wake-up source or a wake lock (why names it).
	countHeld bool
	// housekept: when the housekeeping last ran, which the maintenance
	// wake counts from; planned: the wake the last sleep asked for, and
	// minute: only the outer display's clock wanted it; short: this wake
	// is such a minute's, with no awakeAfterWake; shorts: how many came
	// since the last wake logged.
	housekept, planned time.Time
	minute, short      bool
	shorts             int
	// battery: the wake planned is the battery's (batteryWakeAt), why;
	// batteryWoke: the last wake is that one, the RTC's.
	battery     string
	batteryWoke bool
	// rtcWoke: the last wake came when the RTC rang for it. beatAt: pushd's
	// heartbeat came in this wake with nothing brought before it; brought
	// counts what wakes bring (a push, data on an app's own connection, a
	// notification), broughtAtGo its value as the last suspend began.
	// back: the kernel has resumed from the suspend under way (set off the
	// loop); beatEarly: the heartbeat came after that, before the Shell
	// heard of the wake.
	rtcWoke, beatEarly   bool
	beatAt               time.Time
	brought, broughtAtGo int64
	back                 atomic.Bool
	// retryAt: a suspend failed (or abortsQuick were called off), the next
	// try is not before it; backoff: how long it waits.
	retryAt time.Time
	backoff time.Duration
	// aborts: suspends called off in a row by wake-up events since
	// abortsSince, abortedBy how many each source called off ("" for the
	// ones no source was named for). The first of each source is logged,
	// the streak's sum as it ends (endAborts).
	aborts      int
	abortsSince time.Time
	abortedBy   map[string]int
	// plog: the power log (powerlog.go), plogAt its last line, counts
	// the Shell's counters in it; hold: the suspend's line is written
	// (set off the loop) and its resume's may not be, held the lines
	// asked for meanwhile.
	plog   *powerlog.Log
	plogAt time.Time
	counts powerCounts
	hold   atomic.Bool
	held   []heldLine
	// night: the last night against the SKU's battery (standbybudget.go),
	// nightSeq the measurement it waits for.
	night    *standbyNight
	nightSeq int
	// today: the day so far (batterytoday.go), todayAt when it was asked
	// for, todaySeq the replay it waits for.
	today    *batteryToday
	todayAt  time.Time
	todaySeq int
	// wifi keeps Wi-Fi connected across a suspend (wifisleep.go); only on
	// a phone, never the developer machine's radios. lease renews its DHCP
	// lease after a long sleep (wifilease.go), renewing while it looks.
	wifi     *wifiSleep
	lease    *wifiLease
	renewing bool
	// awake: the developer options that keep the phone awake and the
	// trusted computer's use of the link (stayawake.go).
	awake awakeState
}

// setupSleep finds the kernel's sleep on a phone (a board's SKU: never on
// the developer machine, which this must not suspend).
func (c *Core) setupSleep(sku SKU) {
	if sku.ID == "" {
		return
	}
	sys, err := OpenSleep(sku)
	if err != nil {
		c.screenLog("sleep: off (%v)", err)
		return
	}
	c.sleep.sys, c.sleep.allowed = sys, true
	c.sleep.wifi = &wifiSleep{nl: kernelWifi{}, off: filepath.Join(c.cfg.RunDir, wowlanOff)}
	c.sleep.lease = newWifiLease(kernelLease{}, leaseSettle)
	c.screenLog("sleep: %s after %s with the screen off", sys.Mode(), sleepAfter)
	c.setupStandby(sku)
	c.setupPowerLog()
	// Set up once now too, so that the state is in the log before the
	// first suspend (none comes while a computer uses the USB link).
	go c.prepareWifi(c.sleep.wifi)
}

// prepareWifi sets the radios up for a suspend (wifisleep.go), off the
// loop, and logs what it says.
func (c *Core) prepareWifi(w *wifiSleep) {
	if lines := w.prepare(); len(lines) > 0 {
		c.Post(func() {
			for _, l := range lines {
				c.screenLog("%s", l)
			}
		})
	}
}

// OpenSleep is the kernel's sleep on the board, or why it has none the
// Shell would use (phone-charger takes the same).
func OpenSleep(sku SKU) (*pm.System, error) {
	if !sku.Suspend {
		return nil, errors.New("the board cannot be woken from suspend")
	}
	sys, err := pm.Open()
	if err != nil {
		return nil, err
	}
	sys.AbsoluteAlarm = sku.RTC.Alarm == "absolute"
	if !pm.KeysWake() {
		// The emulator: none of its keys wakes it (QEMU's power key has no
		// wakeup-source, virtio input cannot wake). Its RTC does, but the
		// resume then hangs in QEMU's xHCI (docs/28-battery.md §5).
		return nil, errors.New("no key can wake this board")
	}
	return sys, nil
}

// sleepPlan is when the phone must be awake again, or what keeps it awake.
func (c *Core) sleepPlan() (time.Time, string) {
	wake, why := c.nextSleep()
	if why != "" {
		c.fullWake()
	}
	return wake, why
}

// fullWake: whatever keeps the phone awake at a minute wake for the outer
// display's clock makes that a wake like any other, with its
// awakeAfterWake.
func (c *Core) fullWake() {
	if c.sleep.short {
		c.sleep.short, c.sleep.woke = false, c.now()
	}
}

func (c *Core) nextSleep() (time.Time, string) {
	now := c.now()
	s := &c.screen
	c.sleep.minute, c.sleep.battery = false, ""
	// The clock set back (by the user or the network) starts these over.
	if s.offAt.After(now) {
		s.offAt = now
	}
	if c.sleep.woke.After(now) {
		c.sleep.woke = now
	}
	switch {
	case !s.off:
		return time.Time{}, "screen on"
	case now.Sub(s.offAt) < sleepAfter:
		return time.Time{}, "screen just off"
	case now.Sub(c.sleep.woke) < awakeAfterWake && !c.beatSettled(now) && !c.batterySettled(now):
		return time.Time{}, "just woke"
	case c.inWindow(now) || c.windowOpening():
		return time.Time{}, "maintenance window"
	case now.Before(c.sleep.retryAt) && c.sleep.retryAt.Sub(now) <= c.sleep.backoff:
		if c.sleep.aborts >= abortsQuick {
			return time.Time{}, "suspends called off"
		}
		return time.Time{}, "suspend failed"
	case c.batteryReading():
		return time.Time{}, "battery reads empty"
	// A call whose ring was silenced (the lid, the power key) still rings
	// on its screen: an app's for voipRingMax at most.
	case c.anyCall() || c.ringing() || slices.ContainsFunc(c.overlays, ringOverlay):
		return time.Time{}, "call"
	case c.soundPlaying():
		return time.Time{}, "sound"
	case c.torch.on:
		return time.Time{}, "torch on"
	case c.update.state == "installing":
		return time.Time{}, "update installing"
	case c.update.auto.nightBusy:
		// Only on the charger (nightBlocked): the look before the night's
		// install.
		return time.Time{}, "update looking at the night"
	case c.accounts.run != nil:
		return time.Time{}, "contacts syncing"
	case c.bk.run != nil:
		return time.Time{}, "backup or restore running"
	case c.usbAwake():
		return time.Time{}, "trusted computer (developer option)"
	case c.usbInUse():
		return time.Time{}, "computer using USB"
	case c.nfc.field:
		return time.Time{}, "NFC reader"
	case c.sleep.renewing:
		return time.Time{}, "Wi-Fi lease"
	case c.radios.wifiHold.busy:
		return time.Time{}, "Wi-Fi standby"
	case c.radios.wifiBoot.holding(now):
		return time.Time{}, "Wi-Fi joining at boot"
	}
	if a := c.awakeApp(); a != nil {
		return time.Time{}, "app " + a.M.ID + " awake"
	}
	wake := c.nextWake(now)
	if wake.Sub(now) < wakeEarly+awakeAfterWake {
		return time.Time{}, "due at " + wake.Format("15:04:05")
	}
	if t, why := c.batteryWakeAt(now); wake.Equal(t) {
		c.sleep.battery = why
	}
	wake = wake.Add(-wakeEarly)
	if m := c.outerMinute(now); !m.IsZero() && m.Before(wake) {
		c.sleep.minute, c.sleep.battery = true, ""
		return m, ""
	}
	return wake, ""
}

// heartbeatCame: pushd's gateway sent its heartbeat. In a wake the RTC did
// not ring for, with nothing brought before it, the phone may suspend
// again beatSettle after it.
func (c *Core) heartbeatCame() {
	s := &c.sleep
	if !c.screen.off || s.sys == nil || !s.allowed {
		return
	}
	if s.going {
		// One before the suspend is not the coming wake's.
		s.beatEarly = s.back.Load()
		return
	}
	now := c.now()
	if s.rtcWoke || !s.beatAt.IsZero() || s.brought != s.broughtAtGo || now.Sub(s.woke) >= awakeAfterWake {
		return
	}
	s.beatAt = now
	time.AfterFunc(beatSettle, func() {
		if !c.stopping.Load() {
			c.Post(c.trySleep)
		}
	})
}

// beatSettled: this wake has brought pushd's heartbeat and nothing else,
// beatSettle ago or more, and the housekeeping has run in it: a phone
// whose every wake is a heartbeat's (the lid shut, a heartbeat under
// maintenance) must not skip its periodic work.
func (c *Core) beatSettled(now time.Time) bool {
	s := &c.sleep
	return !s.beatAt.IsZero() && s.brought == s.broughtAtGo && !s.housekept.Before(s.woke) &&
		now.Sub(s.woke) < awakeAfterWake && now.Sub(s.beatAt) >= beatSettle
}

// batterySettled: this wake is the battery's, beatSettle ago or more (and
// as long after a line on pushd's connection in it, for the kernel's
// delayed ACK), it has brought nothing, and the housekeeping has run in it
// and read the battery not empty.
func (c *Core) batterySettled(now time.Time) bool {
	s, b := &c.sleep, &c.battery
	return s.batteryWoke && s.brought == s.broughtAtGo && !s.housekept.Before(s.woke) &&
		!b.readAt.Before(s.woke) && !b.empty && now.Sub(s.woke) < awakeAfterWake &&
		now.Sub(s.woke) >= beatSettle && ago(now, c.keep.lastPush) >= beatSettle
}

func (c *Core) soundPlaying() bool {
	for _, st := range c.streams {
		if st.State == ui.PlayPlaying {
			return true
		}
	}
	return false
}

// awakeApp is a background app let run for now (a push or a job's wake
// budget, or its grace before freezing); apps that run in the background
// for good (playing audio, VoIP) sleep with the phone, and one in a call
// or whose call rings keeps it awake as the call does (nextSleep), its
// grace or not.
func (c *Core) awakeApp() *App {
	after := c.freezeAfter()
	for _, a := range c.apps {
		if !a.running || a.frozen || a == c.fg || a.proc == nil || a.bgSince.IsZero() || after < 0 {
			continue
		}
		if time.Since(a.bgSince) < after && !c.runsInBackground(a) && !c.inCall(a) && !c.voipRinging(a) {
			return a
		}
	}
	return nil
}

// nextWake: the next alarm, scheduled notification, job deadline (not of
// the jobs the battery saver or deep standby holds back), own
// connection's heartbeat no other wake carries (keepalive.go), start of
// the night for an update chosen for tonight (updatenight.go) or
// maintenance wake.
func (c *Core) nextWake(now time.Time) time.Time {
	wake := c.maintenanceWake(now)
	if t := c.nightWake(now); !t.IsZero() && t.Before(wake) {
		wake = t
	}
	for _, e := range c.alarms.list {
		if e.On && !e.Next.IsZero() && e.Next.Before(wake) {
			wake = e.Next
		}
	}
	if c.sched != nil {
		if t := c.sched.next(); !t.IsZero() && t.Before(wake) {
			wake = t
		}
	}
	charging := c.charges()
	for _, j := range c.jobs {
		if j.Charging && !charging || c.saverDefers(j) || c.standbyDefers(j) {
			continue
		}
		if d := j.deadline(); d.Before(wake) {
			wake = d
		}
	}
	if t := c.keepaliveNextWake(); !t.IsZero() && t.Before(wake) {
		wake = t
	}
	return wake
}

// maintenanceWake is the latest the housekeeping waits while the phone
// sleeps: maintenance after it last ran or, with the lid shut or in deep
// standby, the push connection's next heartbeat, the radio's wake that
// comes anyway (28-battery.md §8), KeepaliveSlack past it should that
// come late; sooner near an empty battery (batteryWakeAt).
func (c *Core) maintenanceWake(now time.Time) time.Time {
	if t, _ := c.batteryWakeAt(now); !t.IsZero() {
		return t
	}
	return c.usualWake(now)
}

func (c *Core) usualWake(now time.Time) time.Time {
	from := now
	if s := &c.sleep; s.short && !s.housekept.IsZero() && !s.housekept.After(now) {
		from = s.housekept
	}
	if beat, ok := c.beatToCount(now, from); ok && (c.lidShut() || c.deepStandby()) {
		return beat.Add(push.KeepaliveSlack)
	}
	return from.Add(maintenance)
}

// batteryWakeAt is the battery's wake (batteryWake) after the housekeeping
// last ran, and why, where it comes before the usual one.
func (c *Core) batteryWakeAt(now time.Time) (time.Time, string) {
	every, why := c.batteryWake()
	if every == 0 {
		return time.Time{}, ""
	}
	from := c.sleep.housekept
	if from.IsZero() || from.After(now) {
		from = now
	}
	if t := from.Add(every); t.Before(c.usualWake(now)) {
		return t, fmt.Sprintf("%s: waking at least every %s", why, every)
	}
	return time.Time{}, ""
}

// checkSleep runs with the housekeeping.
func (c *Core) checkSleep() {
	c.checkAwake()
	c.standbyCheck()
	c.windowCheck()
	c.sleep.housekept = c.now()
	c.trySleep()
	if !c.sleep.going || c.sleep.countHeld {
		c.powerTick()
	}
}

// trySleep suspends unless something needs the CPU. The count is read
// first and the plan checked again after it, so whatever arrived meanwhile
// wins. Wi-Fi's hold comes first: a window closed must not leave iwd
// scanning over the suspend into the next wake.
func (c *Core) trySleep() {
	c.wifiStandby()
	s := &c.sleep
	if s.sys == nil || !s.allowed || s.going {
		return
	}
	if _, why := c.sleepPlan(); why != "" {
		c.awakeFor(why)
		return
	}
	if locks := s.sys.WakeLocks(); len(locks) > 0 {
		c.fullWake()
		held := make([]pm.Holder, len(locks))
		for i, l := range locks {
			held[i] = pm.Holder{Name: l, WakeLock: true, Foreign: pm.Foreign(l)}
		}
		c.awakeFor(heldWhy(held))
		return
	}
	beat := ""
	switch now := c.now(); {
	case c.beatSettled(now):
		beat = "; the wake brought only the push heartbeat"
	case c.batterySettled(now):
		beat = "; the wake was the battery's and read it not empty"
	}
	s.going, s.why, s.logged = true, "", ""
	s.back.Store(false)
	sys, skew, plog, wifi, lease, motion := s.sys, c.clockSkew, s.plog, s.wifi, s.lease, c.standbyMotion()
	go func() {
		if wifi != nil {
			c.prepareWifi(wifi)
		}
		moved, merr := readMotion(motion)
		start := time.Now().Round(0)
		stop := c.watchCount()
		count, err := sys.Count()
		stop()
		if err == nil {
			plan := make(chan time.Time, 1)
			var gauges map[string]int64
			var standby string
			var drawn chan struct{}
			var frame int
			c.Post(func() {
				c.standbyMoved(moved, merr)
				moved, merr = false, nil
				standby = c.standbyPhase()
				gauges = c.powerGauges()
				gauges["screen"] = 0
				c.outerTick()
				drawn, frame = c.outer.drawn, c.outer.n
				wake, why := c.sleepPlan()
				switch {
				case why != "":
					wake = time.Time{}
				case c.sleep.aborts >= abortsQuick:
				case !c.sleep.minute || !c.sleep.short:
					c.screenLog("sleep: %s until %s%s%s", sys.Mode(), wake.Format("15:04:05"), batteryNote(c.sleep.battery), beat)
				}
				c.sleep.planned = wake
				if !wake.IsZero() {
					gauges[powerlog.ShellWakeAt] = wake.Add(-skew).Unix()
					// Kept until here: the plan above is checked again
					// with the heartbeat this wake brought.
					c.sleep.beatAt, c.sleep.beatEarly, c.sleep.broughtAtGo = time.Time{}, false, c.sleep.brought
				}
				plan <- wake
			})
			if wake := <-plan; wake.IsZero() {
				err = errStayAwake
			} else {
				if !outerWait(drawn) {
					c.Post(func() {
						c.screenLog("sleep: the outer display's frame %d not drawn after %s; suspending all the same", frame, outerDrawWait)
					})
				}
				if plog != nil {
					c.sleep.hold.Store(true)
					plog.Sync(powerlog.EvSuspend, "until "+wake.Format("15:04:05"), standby, gauges)
				}
				err = sys.Sleep(count, wake.Add(-skew))
				c.sleep.back.Store(true)
				if err == nil && lease != nil {
					lease.resumed()
				}
				resumeLine(plog, sys, err, standby, gauges)
				if err == nil {
					moved, merr = readMotion(motion)
				}
			}
		}
		slept := time.Now().Round(0).Sub(start)
		c.Post(func() {
			c.wokeUp(slept, err)
			c.standbyMoved(moved, merr)
		})
	}()
}

// watchCount runs while the count is read, off the loop: past countWait
// the loop hears what holds it (wake locks held, kernel wake-up sources
// active); stop, once the count is in, tells it how long that took
// (before the try goes on).
func (c *Core) watchCount() (stop func()) {
	done, ended := make(chan struct{}), make(chan struct{})
	start := time.Now()
	go func() {
		defer close(ended)
		t := time.NewTimer(countWait)
		defer t.Stop()
		select {
		case <-done:
			return
		case <-t.C:
		}
		holders := pm.Holders()
		c.Post(func() { c.countBlocked(holders) })
		<-done
		took := time.Since(start)
		c.Post(func() { c.countCame(took) })
	}()
	return func() { close(done); <-ended }
}

// countBlocked: the count has not come in countWait. What holds it is
// counted for the power log; with the screen off it keeps the phone
// awake, the reason logged once and given by the dump and the power log's
// ticks, and the holders' counts logged.
func (c *Core) countBlocked(holders []pm.Holder) {
	s := &c.sleep
	s.countHeld = true
	s.counts.holdersSeen(holders, powerlog.HeldWait)
	if !c.screen.off {
		return
	}
	c.awakeFor(heldWhy(holders))
	if len(holders) > 0 {
		var counts []string
		for _, h := range holders {
			counts = append(counts, h.String())
		}
		c.screenLog("sleep: the wake-up count waits on %s", strings.Join(counts, ", "))
	}
}

// heldWhy says what keeps the kernel up: the wake locks held, a foreign
// one called out, then the kernel's wake-up sources active (none named
// where the kernel lists none).
func heldWhy(holders []pm.Holder) string {
	var locks, sources []string
	for _, h := range holders {
		if h.WakeLock {
			locks = append(locks, h.Label())
		} else {
			sources = append(sources, h.Name)
		}
	}
	var why []string
	if len(locks) > 0 {
		why = append(why, strings.Join(locks, ", "))
	}
	switch len(sources) {
	case 0:
	case 1:
		why = append(why, "kernel wake-up source "+sources[0]+" active")
	default:
		why = append(why, "kernel wake-up sources "+strings.Join(sources, ", ")+" active")
	}
	if len(why) == 0 {
		return "a kernel wake-up event in progress"
	}
	return strings.Join(why, "; ")
}

// countCame: the count came after countBlocked; the try goes on.
func (c *Core) countCame(took time.Duration) {
	s := &c.sleep
	s.countHeld, s.why = false, ""
	c.screenLog("sleep: the wake-up count came after %s", took.Round(time.Second))
}

// awakeFor logs what keeps the phone awake with the screen off once each
// time it changes, so a night that drained the battery says why; the
// moments every stretch has (the screen on or just off, just woken,
// something due) are left out.
func (c *Core) awakeFor(why string) {
	s := &c.sleep
	s.why = why
	switch {
	case why == "screen on" || why == "screen just off" || why == "just woke" || why == "maintenance window" || why == "Wi-Fi standby" || why == "suspend failed" || why == "suspends called off" || strings.HasPrefix(why, "due at "):
		s.logged = ""
	case why != s.logged:
		s.logged = why
		c.screenLog("sleep: awake (%s)", c.awakeDetail(why))
	}
}

// awakeDetail is a reason to stay awake with what holds it, where the
// reason alone does not say (the log, the selftest).
func (c *Core) awakeDetail(why string) string {
	if u := c.usbUse(); why == "computer using USB" && u != "" {
		return why + " (" + u + ")"
	}
	if why == "sound" {
		held := ""
		if at := c.audiod.held; !at.IsZero() {
			held = "; for " + time.Since(at).Round(10*time.Millisecond).String()
		}
		return why + " (" + c.soundStreams() + held + ")"
	}
	return why
}

func (c *Core) wokeUp(slept time.Duration, err error) {
	s := &c.sleep
	s.going, s.short, s.batteryWoke = false, false, false
	s.hold.Store(false)
	c.flushHeld()
	switch {
	case errors.Is(err, errStayAwake):
		return
	case errors.Is(err, pm.ErrAborted):
		c.sleepAborted(err)
		s.woke, s.rtcWoke, s.beatEarly = c.now(), false, false
		return
	case cannotSleep(err):
		c.screenLog("sleep: %v; sleep off", err)
		s.allowed = false
		return
	case err != nil:
		// One driver failed this suspend (a timeout, an I/O error): the
		// next may work, and a phone that stopped trying stays awake all
		// night.
		s.backoff = min(max(2*s.backoff, sleepRetry), maintenance)
		s.retryAt = c.now().Add(s.backoff)
		c.screenLog("sleep: %v; trying again in %s", err, s.backoff)
		return
	}
	c.endAborts()
	s.backoff = 0
	now := c.now()
	// Woken before the RTC could have rung, it was something else: a key,
	// the modem, the lid.
	s.short = s.minute && !now.Before(s.planned.Add(-rtcEarly))
	if !s.short {
		s.woke, s.rtcWoke = now, !now.Before(s.planned.Add(-rtcEarly))
		s.batteryWoke = s.rtcWoke && s.battery != ""
		if s.batteryWoke {
			time.AfterFunc(beatSettle, func() {
				if !c.stopping.Load() {
					c.Post(c.trySleep)
				}
			})
		}
		if s.beatEarly {
			s.beatEarly = false
			c.heartbeatCame()
		}
	}
	s.sleeps++
	s.slept += slept
	s.wokenBy = firstNonEmpty(s.sys.WokenBy(), "no wake reason")
	if s.short {
		s.shorts++
	} else {
		c.screenLog("sleep: woke after %s (%s)%s", slept.Round(time.Second), s.wokenBy, shortWakes(s.shorts))
		s.shorts = 0
		c.checkLease()
	}
	if s.short {
		c.outerTick()
		c.trySleep()
	}
}

// sleepAborted: a wake-up event called the suspend off. A cause (the
// sources that fired, else what held the kernel up) is logged the first
// time it does in a streak, the streak's sum when it ends; past
// abortsQuick in a row the tries thin out.
func (c *Core) sleepAborted(err error) {
	s := &c.sleep
	var ab *pm.Aborted
	source := ""
	if errors.As(err, &ab) {
		source = ab.By()
		s.counts.holdersSeen(ab.Holders, powerlog.HeldAbort)
	}
	if s.aborts == 0 {
		s.abortsSince, s.abortedBy = c.now(), map[string]int{}
	}
	s.aborts++
	s.abortedBy[source]++
	if s.abortedBy[source] == 1 {
		c.screenLog("sleep: %v", err)
	}
	if s.aborts < abortsQuick {
		return
	}
	s.backoff = min(max(2*s.backoff, sleepRetry), abortsRetryMax)
	s.retryAt = c.now().Add(s.backoff)
	if s.aborts == abortsQuick {
		c.screenLog("sleep: %d suspends in a row aborted; trying again in %s, then less often (every %s at most) while they go on",
			s.aborts, s.backoff, abortsRetryMax)
	}
}

// endAborts: a suspend went through or the screen came on, which ends a
// streak of aborted ones; more than one is summed up.
func (c *Core) endAborts() {
	s := &c.sleep
	if s.aborts == 0 {
		return
	}
	if s.aborts > 1 {
		by := make([]string, 0, len(s.abortedBy))
		for src, n := range s.abortedBy {
			by = append(by, fmt.Sprintf("%s: %d", firstNonEmpty(src, "no source named"), n))
		}
		slices.Sort(by)
		c.screenLog("sleep: %d suspends in a row aborted over %s (%s)", s.aborts,
			c.now().Sub(s.abortsSince).Round(time.Second), strings.Join(by, "; "))
	}
	s.aborts, s.abortedBy = 0, nil
	s.backoff, s.retryAt = 0, time.Time{}
}

// cannotSleep: the system does not let the Shell suspend it at all (no
// permission, /sys read-only or without the file), rather than a suspend
// failing this time.
func cannotSleep(err error) bool {
	for _, e := range []syscall.Errno{syscall.EPERM, syscall.EACCES, syscall.EROFS, syscall.ENOENT, syscall.ENODEV, syscall.ENOSYS} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// shortWakes says how many minute wakes for the outer display's clock came
// before a wake logged.
func shortWakes(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("; %d short wakes for the outer display's clock before it", n)
}

// batteryNote says why a wake planned is the battery's.
func batteryNote(why string) string {
	if why == "" {
		return ""
	}
	return "; " + why
}

// SetSleep lets the phone suspend (selftest). Without a sleep it can wake
// from (the developer machine, the emulator) it gets a simulated one: it
// dozes for simDoze, then its RTC moves the shell's clock to the wake time
// at once.
func (c *Core) SetSleep(on bool) {
	if on && c.sleep.sys == nil {
		c.sleep.sys = &simSleep{c: c, events: make(chan string, 1)}
	}
	c.sleep.allowed = on && c.sleep.sys != nil
}

// sleepWake: a wake-up event the shell hears about (an NFC reader's
// field). On a phone the kernel has resumed for it already; it ends the
// simulated sleep.
func (c *Core) sleepWake(why string) {
	if s, ok := c.sleep.sys.(*simSleep); ok {
		select {
		case s.events <- why:
		default:
		}
	}
}

// Sleeps is how often the phone slept and what keeps it awake now (selftest).
func (c *Core) Sleeps() (int, string) { return c.sleep.sleeps, c.sleep.why }

// AwakeDetail is Sleeps' reason with what holds it (selftest).
func (c *Core) AwakeDetail() string { return c.awakeDetail(c.sleep.why) }

// sleepOff says why the phone cannot suspend for the selftest, "" when it
// can: a wake lock someone else holds (the bring-up image's
// phone-bringup-awake holds phone-bringup) keeps the kernel up.
func (c *Core) sleepOff() string {
	if c.sleep.sys == nil {
		return ""
	}
	locks := c.sleep.sys.WakeLocks()
	if len(locks) == 0 {
		return ""
	}
	why := "the wake lock " + strings.Join(locks, " ") + " is held (/sys/power/wake_lock): the kernel does not suspend"
	if slices.Contains(locks, "phone-bringup") {
		why += "; systemctl stop phone-bringup-awake lets the phone sleep"
	}
	return why
}

// Asleep: the simulated sleep is on now; WokenBy: what ended the last
// sleep (selftest).
func (c *Core) Asleep() bool {
	s, ok := c.sleep.sys.(*simSleep)
	return ok && s.asleep.Load()
}

func (c *Core) WokenBy() string { return c.sleep.wokenBy }

// simDoze: how long the simulated sleep waits for a wake-up event before
// its RTC fires.
const simDoze = 2 * time.Second

type simSleep struct {
	c      *Core
	events chan string
	asleep atomic.Bool
	by     string
}

func (s *simSleep) Mode() string { return "simulated" }

// Count drops wake-up events from before the decision to sleep.
func (s *simSleep) Count() (string, error) {
	for {
		select {
		case <-s.events:
		default:
			return "0", nil
		}
	}
}

func (s *simSleep) Sleep(_ string, wake time.Time) error {
	s.asleep.Store(true)
	defer s.asleep.Store(false)
	select {
	case why := <-s.events:
		s.by = "simulated " + why
		return nil
	case <-time.After(min(simDoze, time.Until(wake))):
	}
	s.by = "simulated RTC"
	d := time.Until(wake)
	done := make(chan struct{})
	s.c.Post(func() {
		s.c.SetClockSkew(d)
		close(done)
	})
	<-done
	return nil
}

func (s *simSleep) WokenBy() string { return s.by }

func (s *simSleep) WakeLocks() []string { return nil }
