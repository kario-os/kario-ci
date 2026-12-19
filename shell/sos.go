package shell

import (
	"cmp"
	"crypto/rand"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/audio"
	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/location"
	"github.com/kario-os/kario/phonenum"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// The SOS (31-lock-and-biometrics.md §14). The power key pressed
// sosPresses times, each press within doublePress of the one before,
// starts it: on any screen,
// locked or not, under a flip's shut lid too, but not in a call or while
// one rings. A countdown of sosCountdown comes over everything, with the
// emergency alert's sound (at full volume, silent mode or not) unless
// Settings made it a silent SOS, and the motor pulsing each second; under
// the shut lid the outer display shows it. Back, the end key and the right
// soft key cancel it, and under the shut lid, where the keypad counts for
// nothing, a volume key; OK starts the SOS at once.
//
// Then the emergency contacts (up to maxSOSContacts) are texted where the
// phone is and called in turn, each ringing for sosRing, sosRounds times
// round, until one answers; then the emergency number (sosNumber) through
// the system's dial, as the locked keypad's (systemDial). With no contact,
// or where no ordinary call can go out (no SIM, the SIM locked, no network,
// airplane mode), the emergency number is called at once; Settings may put
// it first. An emergency call is never hung up for want of an answer, and
// the user hanging a call up ends the SOS. The receiver runs for the SOS
// with location off too, from the countdown on, and one better fix from it
// within sosFollowUp is texted again.

const (
	sosPresses     = 5
	sosRounds      = 2
	maxSOSContacts = 3
	// sosPulse: the motor each second of the countdown.
	sosPulse = 500
	// sosFollowUp: a better fix this long after the texts is texted once
	// more; sosFixOld: an older fix is not texted at all.
	sosFollowUp = 5 * time.Minute
	sosFixOld   = 10 * time.Minute
	sosSound    = "alert:sos"
)

// sosCountdown, sosRing: how long the countdown lasts, how long a
// contact's phone rings before the next is called.
var (
	sosCountdown = 5 * time.Second
	sosRing      = 30 * time.Second
)

// sosContact is an emergency contact: its number, with the name Contacts
// had for it when it was set.
type sosContact struct {
	Name   string `json:"name,omitempty"`
	Number string `json:"number"`
}

type sosState struct {
	// n: the power key's presses in the burst so far, at the last.
	n  int
	at time.Time
	// countdown: on screen; run: the calls after it; sent: the texts.
	countdown *sosOverlay
	run       *sosRun
	sent      *sosSent
}

// sosTarget is a number the SOS calls.
type sosTarget struct {
	sosContact
	emergency bool
}

type sosRun struct {
	queue []sosTarget
	next  int
	// call: the call up now ("" until telephonyd answered the dial);
	// timedOut: the SOS hung it up for want of an answer.
	call     string
	timedOut bool
}

type sosSent struct {
	to []string
	// fix: the one texted (nil: none was known), fixed at; began: when the
	// countdown came; again: a better one went too; until: no more after.
	fix   *location.Fix
	at    time.Time
	began time.Time
	again bool
	until time.Time
}

// sosPress counts the power key's press: whether it is the burst's
// sosPresses-th, which starts the SOS.
func (c *Core) sosPress(k Key, now time.Time) bool {
	if k.Long || c.settings.SOSOff || c.sos.countdown != nil || c.sos.run != nil || c.anyCall() || c.ringing() {
		c.sos.n = 0
		return false
	}
	if c.sos.n > 0 && now.Sub(c.sos.at) <= doublePress {
		c.sos.n++
	} else {
		c.sos.n = 1
	}
	c.sos.at = now
	if c.sos.n < sosPresses {
		return false
	}
	c.sos.n = 0
	return true
}

// sosStart shows the countdown, lit over everything, the alarm sounding.
func (c *Core) sosStart() string {
	now := time.Now()
	o := &sosOverlay{at: now, until: now.Add(sosCountdown)}
	c.sos.countdown = o
	c.ignoreNear("the SOS")
	c.Wake("sos")
	c.pushOverlay(o)
	if !c.settings.SOSAlarmOff {
		c.sound(sosSound, "alert", audio.Alert)
	}
	c.vibrateMS(sosPulse)
	if len(c.settings.SOSContacts) > 0 {
		c.locInit()
		c.locSync()
	}
	c.sosTick(o)
	return "the SOS countdown"
}

// sosTick counts the countdown down each second: the motor pulses, the
// outer display follows, and at its end the SOS goes.
func (c *Core) sosTick(o *sosOverlay) {
	time.AfterFunc(min(time.Second, time.Until(o.until)), func() {
		c.Post(func() {
			if c.sos.countdown != o {
				return
			}
			if time.Now().Before(o.until) {
				c.vibrateMS(sosPulse)
				c.outerUpdate()
				c.sosTick(o)
				return
			}
			c.sosFire("the countdown ended")
		})
	})
}

// sosDown takes the countdown away.
func (c *Core) sosDown(o *sosOverlay) {
	c.sos.countdown = nil
	c.quiet(sosSound)
	c.popOverlay(o)
}

// sosCancel: nothing is sent, nobody called.
func (c *Core) sosCancel(by string) {
	o := c.sos.countdown
	if o == nil {
		return
	}
	c.sosDown(o)
	c.locSync()
	c.screenLog("sos: cancelled (%s)", by)
	c.showToast(tr.T("SOS cancelled"))
}

// sosFire is the countdown's end (or OK): the texts, then the first call.
func (c *Core) sosFire(by string) {
	o := c.sos.countdown
	if o == nil {
		return
	}
	c.sosDown(o)
	queue, why := c.sosQueue()
	r := &sosRun{queue: queue}
	c.sos.run = r
	numbers := make([]string, len(queue))
	for i, t := range queue {
		numbers[i] = t.Number
	}
	c.screenLog("sos: %s: calls %s%s", by, strings.Join(numbers, ", "), map[bool]string{true: " (" + why + ")"}[why != ""])
	if why == "" && len(c.settings.SOSContacts) > 0 {
		c.sosTexts(o.at)
	}
	c.locSync()
	c.sosNext(r)
}

// sosQueue is whom the SOS calls, in order, and why no ordinary call can
// go out ("" when one can).
func (c *Core) sosQueue() ([]sosTarget, string) {
	e := sosTarget{sosContact: sosContact{Number: c.sosNumber()}, emergency: true}
	why := c.sosNoCalls()
	if len(c.settings.SOSContacts) == 0 || why != "" {
		return []sosTarget{e}, why
	}
	var q []sosTarget
	if c.settings.SOSFirst {
		q = append(q, e)
	}
	for range sosRounds {
		for _, x := range c.settings.SOSContacts {
			q = append(q, sosTarget{sosContact: x})
		}
	}
	if !c.settings.SOSFirst {
		q = append(q, e)
	}
	return q, why
}

// sosNoCalls says why no ordinary call can go out now, for the log ("" when
// one can): the emergency number goes out anyway.
func (c *Core) sosNoCalls() string {
	switch {
	case c.tel == nil:
		return "no telephonyd"
	case c.settings.Airplane:
		return "airplane mode"
	case c.simNet() != "":
		return "the SIM " + c.tel.Sim
	case !c.tel.Registered:
		return "no service"
	}
	return ""
}

// sosCountryNumbers: where the country has several emergency numbers,
// those the SOS may call, the default first (Android's choice in China).
var sosCountryNumbers = map[string][]string{"CN": {"110", "120", "119"}}

func (c *Core) sosCountry() string {
	if c.tel != nil && c.tel.EmergencyCountry != "" {
		return strings.ToUpper(c.tel.EmergencyCountry)
	}
	return c.region()
}

// sosNumbers are the emergency numbers Settings offers the SOS: the
// country's choice, else 112 and the others the phone knows there.
func (c *Core) sosNumbers() []string {
	if l := sosCountryNumbers[c.sosCountry()]; l != nil {
		return l
	}
	l := []string{"112"}
	for _, n := range c.emergencyNumbers() {
		if !slices.Contains(l, n) {
			l = append(l, n)
		}
	}
	return l
}

// sosNumber is the emergency number the SOS calls: the one Settings chose
// while it is one where the phone is, else the country's first, else 112.
func (c *Core) sosNumber() string {
	for _, n := range []string{c.settings.SOSNumber, c.sosNumbers()[0]} {
		if n != "" && c.emergencyNumber(n) {
			return n
		}
	}
	return "112"
}

// sosCalls says whom the SOS calls, in order.
func (c *Core) sosCalls() string {
	q, _ := c.sosQueue()
	var names []string
	for _, t := range q {
		if n := cmp.Or(t.Name, t.Number); !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	if len(names) == 1 {
		return tr.T("Calls %s", names[0])
	}
	return tr.T("Calls %s, then %s", strings.Join(names[:len(names)-1], tr.T(", ")), names[len(names)-1])
}

// sosTexts texts the contacts where the phone is, the last fix if it is
// recent enough, and keeps the receiver on for a better one.
func (c *Core) sosTexts(began time.Time) {
	s := &sosSent{began: began, until: time.Now().Add(sosFollowUp)}
	for _, x := range c.settings.SOSContacts {
		s.to = append(s.to, x.Number)
	}
	if !c.loc.lastAt.IsZero() && time.Since(c.loc.lastAt) <= sosFixOld {
		f := c.loc.last
		s.fix, s.at = &f, c.loc.lastAt
	}
	c.sos.sent = s
	c.sosSend(s)
}

// sosFixed sends one more text when the receiver betters the fix texted:
// none was known, it was the network's or from before the countdown, or
// it was at least twice as far out.
func (c *Core) sosFixed() {
	s := c.sos.sent
	if s == nil || s.again || !time.Now().Before(s.until) || c.loc.last.Network {
		return
	}
	f := c.loc.last
	if s.fix != nil && !s.fix.Network && !s.at.Before(s.began) && f.AccuracyM*2 > s.fix.AccuracyM {
		return
	}
	s.fix, s.at, s.again = &f, c.loc.lastAt, true
	c.screenLog("sos: a better fix (±%.0f m): texting it", f.AccuracyM)
	c.sosSend(s)
}

func (c *Core) sosSend(s *sosSent) {
	text := c.sosText(s.fix, s.at)
	for _, n := range s.to {
		var m ui.SMS
		c.broker.smsSend(svc.SMSSendReq{To: n, Text: text, Req: rand.Text()}, &m, func(err error) {
			if err != nil {
				c.log.Printf("sos: the text to %s failed: %v", n, err)
				return
			}
			c.log.Printf("sos: texted %s", n)
		})
	}
}

// sosText is what the contacts are texted: where the phone is, as far as
// it knows, and whom it calls. No map link: the coordinates are WGS-84,
// which Chinese maps do not take as they are.
func (c *Core) sosText(f *location.Fix, at time.Time) string {
	where := tr.T("Position unknown.")
	if f != nil {
		src := tr.T("GPS")
		if f.Network {
			src = tr.T("network location")
		}
		lat, lon := tr.T("%.5f N", f.Lat), tr.T("%.5f E", f.Lon)
		if f.Lat < 0 {
			lat = tr.T("%.5f S", -f.Lat)
		}
		if f.Lon < 0 {
			lon = tr.T("%.5f W", -f.Lon)
		}
		where = tr.T("Position (%s, WGS-84): %s, %s, ±%d m, fixed at %s.", src, lat, lon, int(math.Round(f.AccuracyM)), c.clockText(c.now().Add(-time.Since(at))))
	}
	calls := tr.T("The phone calls my emergency contacts, then %s.", c.sosNumber())
	if c.settings.SOSFirst {
		calls = tr.T("The phone calls %s, then my emergency contacts.", c.sosNumber())
	}
	return tr.T("SOS: I need help. %s %s", where, calls)
}

// sosNext calls the next number, the end when there is none.
func (c *Core) sosNext(r *sosRun) {
	if c.sos.run != r {
		return
	}
	if r.next >= len(r.queue) {
		c.sosEnd(r, "no call went through")
		c.showToast(tr.T("The SOS reached nobody"))
		return
	}
	t := r.queue[r.next]
	r.next++
	r.call, r.timedOut = "", false
	c.screenLog("sos: calling %s (%d of %d)", t.Number, r.next, len(r.queue))
	c.systemDial(t.Number, func(id string, err error) {
		if c.sos.run != r {
			return
		}
		if err != nil {
			c.sosNext(r)
			return
		}
		r.call = id
		if call, ok := c.cells[id]; ok && call.State == "active" {
			c.sosCell(call)
			return
		}
		if _, ok := c.cells[id]; !ok && slices.ContainsFunc(c.cellEnds, func(e string) bool { return strings.HasPrefix(e, id+" ") }) {
			c.sosCell(ui.TelCall{ID: id, State: "ended"})
			return
		}
		if !t.emergency {
			time.AfterFunc(sosRing, func() { c.Post(func() { c.sosRingOut(r, id) }) })
		}
	})
}

// sosRingOut hangs up a contact's call not answered in sosRing.
func (c *Core) sosRingOut(r *sosRun, id string) {
	if c.sos.run != r || r.call != id || c.cells[id].State == "active" {
		return
	}
	r.timedOut = true
	c.screenLog("sos: %s did not answer in %s", r.queue[r.next-1].Number, sosRing)
	c.hangupCell(id)
}

// sosCell follows the calls: the SOS's answered, or a call coming in
// answered, ends it; the user hanging up its call ends it too; its call
// ended otherwise (not answered, busy, failed) moves on to the next.
func (c *Core) sosCell(call ui.TelCall) {
	r := c.sos.run
	if r == nil {
		return
	}
	if call.ID != r.call {
		if call.State == "active" && call.Dir == "in" {
			c.sosEnd(r, "a call came in and was answered")
		}
		return
	}
	switch call.State {
	case "active":
		c.sosEnd(r, cmp.Or(call.Number, "the call")+" answered")
	case "ended":
		if c.endingCells[call.ID] && !r.timedOut {
			c.sosEnd(r, "the call hung up")
			return
		}
		c.sosNext(r)
	}
}

func (c *Core) sosEnd(r *sosRun, why string) {
	if c.sos.run != r {
		return
	}
	c.sos.run = nil
	c.screenLog("sos: done: %s", why)
}

// sosSideKey: under the shut lid a volume key cancels the countdown.
func (c *Core) sosSideKey(k Key) bool {
	if c.sos.countdown == nil || k.Name != KeyVolUp && k.Name != KeyVolDown || !c.lidShut() {
		return false
	}
	c.sosCancel("a volume key under the shut lid")
	return true
}

// sosLocating: the SOS keeps the receiver on, location off or not: from
// the countdown, when it has someone to text, until the better fix went
// or sosFollowUp is over.
func (c *Core) sosLocating() bool {
	if c.sos.countdown != nil {
		return len(c.settings.SOSContacts) > 0
	}
	s := c.sos.sent
	return s != nil && !s.again && time.Now().Before(s.until)
}

// sosStage is where the SOS is (selftest): countdown, calling <number>
// while that call is up, or none.
func (c *Core) sosStage() string {
	r := c.sos.run
	switch {
	case c.sos.countdown != nil:
		return "countdown"
	case r != nil && r.call != "":
		if call, ok := c.cells[r.call]; ok && call.State != "ended" {
			return "calling " + r.queue[r.next-1].Number
		}
	}
	return "none"
}

func (c *Core) sosContactAt(key string) int {
	return slices.IndexFunc(c.settings.SOSContacts, func(x sosContact) bool { return ui.NumberKey(x.Number) == key })
}

// sosView is settings.get's "sos".
func (c *Core) sosView() map[string]any {
	contacts := []map[string]any{}
	for i, x := range c.settings.SOSContacts {
		contacts = append(contacts, map[string]any{"slot": i + 1, "name": cmp.Or(c.contactName(x.Number), x.Name), "number": x.Number})
	}
	return map[string]any{"on": !c.settings.SOSOff, "alarm": !c.settings.SOSAlarmOff, "emergency_first": c.settings.SOSFirst,
		"number": c.sosNumber(), "numbers": c.sosNumbers(), "contacts": contacts, "max": maxSOSContacts, "parent": c.minorOn()}
}

// sosSetting sets the SOS's settings, in minor mode after the parental
// PIN: the parent sets whom the SOS calls.
func (c *Core) sosSetting(args ui.SettingArgs, done func(error)) bool {
	switch args.Key {
	case ui.SettingSOS, ui.SettingSOSAlarm, ui.SettingSOSFirst, ui.SettingSOSNumber, ui.SettingSOSContact:
	default:
		return false
	}
	c.parentGate(tr.T("A parent's PIN is needed to change the SOS."), func() { done(c.sosSet(args)) }, done)
	return true
}

func (c *Core) sosSet(args ui.SettingArgs) error {
	was := c.settings.clone()
	s := &c.settings
	switch args.Key {
	case ui.SettingSOS:
		s.SOSOff = args.Value == 0
	case ui.SettingSOSAlarm:
		s.SOSAlarmOff = args.Value == 0
	case ui.SettingSOSFirst:
		s.SOSFirst = args.Value != 0
	case ui.SettingSOSNumber:
		n := strings.TrimSpace(args.Text)
		if n == "" && args.Value != 0 {
			n = strconv.Itoa(int(args.Value))
		}
		if n != "" && !slices.Contains(c.sosNumbers(), n) {
			return errors.New(tr.T("The SOS cannot call %s here", n))
		}
		s.SOSNumber = n
	case ui.SettingSOSContact:
		if err := c.sosSetContact(int(args.Value), strings.TrimSpace(args.Text)); err != nil {
			return err
		}
	}
	if err := c.keepSettings(was); err != nil {
		return err
	}
	if args.Key == ui.SettingSOSContact {
		c.smsOnly()
	}
	return nil
}

// sosSetContact sets emergency contact number slot (1 to maxSOSContacts)
// to the number; "" removes it, the later ones moving up.
func (c *Core) sosSetContact(slot int, number string) error {
	if slot < 1 || slot > maxSOSContacts {
		return errors.New(tr.T("An emergency contact is number 1 to %d", maxSOSContacts))
	}
	list := slices.Clone(c.settings.SOSContacts)
	if number == "" {
		if slot <= len(list) {
			list = slices.Delete(list, slot-1, slot)
		}
		c.settings.SOSContacts = list
		return nil
	}
	key := ui.NumberKey(number)
	if key == "" || phonenum.Parse(number, phonenum.Default()).Alpha != "" || c.emergencyNumber(number) {
		return errors.New(tr.T("Not a number an emergency contact can have: %s", number))
	}
	if i := c.sosContactAt(key); i >= 0 && i != slot-1 {
		return errors.New(tr.T("%s is an emergency contact already", number))
	}
	x := sosContact{Name: c.contactName(number), Number: number}
	if slot > len(list) {
		list = append(list, x)
	} else {
		list[slot-1] = x
	}
	c.settings.SOSContacts = list
	return nil
}

// sosOverlay is the countdown.
type sosOverlay struct {
	at, until time.Time
}

func (o *sosOverlay) left() int {
	return max(0, int(math.Ceil(time.Until(o.until).Seconds())))
}

// key: OK as a system dialog's answer (overlayArmDelay), not one pressed
// before the countdown came or in its first moment; the keys cancelling it
// at once.
func (o *sosOverlay) key(c *Core, k Key) {
	switch k.Name {
	case KeyEnter:
		if !k.At.IsZero() && k.At.Before(o.at) || time.Since(o.at) < overlayArmDelay {
			return
		}
		c.sosFire("OK")
	case KeyEsc:
		c.sosCancel("Back")
	case KeyF2:
		c.sosCancel("the right soft key")
	}
}

// sosLines are the countdown's lines under its seconds.
func (c *Core) sosLines() []string {
	lines := []string{c.sosCalls()}
	if c.sosNoCalls() == "" && len(c.settings.SOSContacts) > 0 {
		lines = append(lines, tr.T("Your emergency contacts are texted where you are"))
		if c.settings.LocationOff && c.loc.src != nil {
			lines = append(lines, tr.T("Location is off: the SOS uses the satellite receiver"))
		}
	}
	return lines
}

func (o *sosOverlay) render(c *Core, can *cv.Canvas) {
	W, H := c.cfg.W, c.cfg.H
	bg := cv.RGB{R: 150, G: 0, B: 0}
	can.Fill(0, 1, W, H-1, st(colFG, bg))
	center := func(y int, s string, sty cv.Style) { can.Text((W-cv.StringWidth(s))/2, y, s, sty, W) }
	center(2, tr.T("SOS"), bold(st(colFG, bg)))
	center(4, tr.T("Calling in %d s", o.left()), bold(st(colFG, bg)))
	y := 6
	for _, l := range c.sosLines() {
		for _, w := range cv.Wrap(l, W-4) {
			if y >= H-4 {
				break
			}
			can.Text(2, y, w, st(colFG, bg), W-4)
			y++
		}
		y++
	}
	center(H-3, tr.T("OK calls now · Back cancels"), bold(st(colFG, bg)))
}

func (o *sosOverlay) frame(c *Core) *FrameOverlay {
	phase, period := c.overlayPhase(o.at, alarmCycle)
	return &FrameOverlay{Kind: "alarm", Title: tr.T("SOS"), Lines: append([]string{tr.T("Calling in %d s", o.left())}, c.sosLines()...),
		Choices: []string{tr.T("Call now"), tr.T("Cancel")}, Phase: phase, Period: period,
		Footer: []string{tr.T("OK calls now · Back cancels")}}
}
