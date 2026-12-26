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
	"github.com/kario-os/kario/family"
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
// the user hanging a call up ends the SOS. Under the shut lid each call
// goes on the speaker (sosSpeaker). The receiver runs for the SOS
// with location off too, from the countdown on, and one better fix from it
// within sosFollowUp is texted again; once the SOS is over, a notification
// says the receiver ran with location off, when and how long (sosLocOff).
// In minor mode with remote management the parent's account is told the
// SOS went, with the position texted (sosTellParent, family.go's
// familySOS), off the loop and whenever the account server can be
// reached: nothing of the SOS waits for it.
//
// A SKU sold where the law asks for another SOS follows that country's
// rule (sosRules, the profile's sos_rule): India's is three presses and
// the emergency number called at once, before the contacts.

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
	// offFrom: since when the receiver ran for the SOS with location
	// off; offTo: when the SOS let it go (sosLocOff).
	offFrom, offTo time.Time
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
	// timedOut: the SOS hung it up for want of an answer; speaker: the
	// call it put on the speaker.
	call     string
	timedOut bool
	speaker  string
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
	// parent: what the parent's account was told (nil: nothing), told
	// again with the better fix.
	parent *family.SOS
}

// sosPress counts the power key's press, made at at: whether it is the
// burst's sosPresses-th (the SKU's rule's), which starts the SOS.
func (c *Core) sosPress(k Key, at time.Time) bool {
	if k.Long || c.settings.SOSOff || c.sos.countdown != nil || c.sos.run != nil || c.anyCall() || c.ringing() {
		c.sos.n = 0
		return false
	}
	if c.sos.n > 0 && at.Sub(c.sos.at) <= doublePress {
		c.sos.n++
	} else {
		c.sos.n = 1
	}
	c.sos.at = at
	if _, r := c.sosSKURule(); c.sos.n < r.presses {
		return false
	}
	c.sos.n = 0
	return true
}

// sosStart shows the countdown, lit over everything, the alarm sounding;
// under a rule that calls at once, the SOS goes without it.
func (c *Core) sosStart() string {
	now := time.Now()
	o := &sosOverlay{at: now, until: now.Add(sosCountdown)}
	c.sos.countdown = o
	c.ignoreNear("the SOS")
	c.Wake("sos")
	c.vibrateMS(sosPulse)
	if len(c.settings.SOSContacts) > 0 {
		c.locInit()
		c.locSync()
	}
	if rule, r := c.sosSKURule(); r.now {
		c.sosFire(rule + "'s rule")
		return "the SOS at once (" + rule + "'s rule)"
	}
	c.pushOverlay(o)
	if !c.settings.SOSAlarmOff {
		c.sound(sosSound, "alert", audio.Alert)
	}
	c.sosTick(o)
	return "the SOS countdown"
}

// sosRule is a country's law on the SOS of the phones sold there: presses,
// how many start it; now, the emergency number called at once, with no
// countdown, before the contacts.
type sosRule struct {
	presses int
	now     bool
}

// sosRules: India's, G.S.R. 436(E) of 2016-04-22 (a smartphone sold there
// invokes an emergency call when the power key is short-pressed thrice in
// quick succession), the call going to 112 (112.gov.in).
var sosRules = map[string]sosRule{"IN": {presses: 3, now: true}}

// sosSKURule is the rule the SKU follows (its profile's sos_rule) and whose
// it is; none: five presses and the countdown.
func (c *Core) sosSKURule() (string, sosRule) {
	if c.profile != nil {
		code := strings.ToUpper(c.profile.SOSRule)
		if r, ok := sosRules[code]; ok {
			return code, r
		}
	}
	return "", sosRule{presses: sosPresses}
}

// sosFirst: the emergency number is called before the contacts.
func (c *Core) sosFirst() bool {
	_, r := c.sosSKURule()
	return c.settings.SOSFirst || r.now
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
	var s *sosSent
	if why == "" && len(c.settings.SOSContacts) > 0 {
		s = c.sosTexts(o.at)
	}
	c.sosTellParent(s, numbers)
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
	first := c.sosFirst()
	if first {
		q = append(q, e)
	}
	for range sosRounds {
		for _, x := range c.settings.SOSContacts {
			q = append(q, sosTarget{sosContact: x})
		}
	}
	if !first {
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

// sosCountries: the numbers the SOS may call in a country with a line of
// its own, the default first: the police where there are several (Android
// takes it), else the number the country gives out. They are picked from
// the numbers telephonyd's table (telephonyd/src/emergency_table.hpp) gives
// the country, and 112 and 911, which every phone places; the tests hold
// them to the table, 31-lock-and-biometrics.md §14 says why each.
var sosCountries = map[string][]string{
	"CN": {"110", "120", "119"},
	"HK": {"999", "112"},
	"MO": {"999", "112"},
	"TW": {"110", "119", "112"},
	"JP": {"110", "119", "118"},
	"KR": {"112", "119", "122"},
	"IN": {"112"},
	"US": {"911"},
	"CA": {"911"},
	"MX": {"911"},
	"GB": {"999", "112"},
	"AU": {"000", "112"},
	"NZ": {"111"},
}

// sosCountry is the country where the phone is, for its numbers:
// telephonyd's, which names none where its table has no numbers of the
// country's own (the United States, India), so then the country of the
// network, the cell, the last network or the last fix it went by ("" for
// a code of no country). Without a clue, the region.
func (c *Core) sosCountry() string {
	if c.tel == nil {
		return c.region()
	}
	if c.tel.EmergencyCountry != "" {
		return strings.ToUpper(c.tel.EmergencyCountry)
	}
	switch c.tel.EmergencyFrom {
	case "network":
		return regionByMCC(c.tel.NetMCC)
	case "cell":
		return regionByMCC(c.tel.CellMCC)
	case "last-network":
		return regionByMCC(c.tel.LastMCC)
	case "located":
		return c.tel.Located
	}
	return c.region()
}

// sosNumbers are the emergency numbers Settings offers the SOS: the
// country's line, else 112 and the others the phone knows there (911 is
// North America's, which has its lines).
func (c *Core) sosNumbers() []string {
	if l := sosCountries[c.sosCountry()]; l != nil {
		return l
	}
	l := []string{"112"}
	for _, n := range c.emergencyNumbers() {
		if n != "911" && !slices.Contains(l, n) {
			l = append(l, n)
		}
	}
	return l
}

// sosNumber is the emergency number the SOS calls: the one Settings chose
// while it is one of the country's, else the country's first that is an
// emergency number where the phone is, else 112.
func (c *Core) sosNumber() string {
	l := c.sosNumbers()
	if n := c.settings.SOSNumber; slices.Contains(l, n) && c.emergencyNumber(n) {
		return n
	}
	for _, n := range l {
		if c.emergencyNumber(n) {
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
func (c *Core) sosTexts(began time.Time) *sosSent {
	s := &sosSent{began: began, until: time.Now().Add(sosFollowUp)}
	for _, x := range c.settings.SOSContacts {
		s.to = append(s.to, x.Number)
	}
	s.fix, s.at = c.sosPosition()
	c.sos.sent = s
	c.sosSend(s)
	return s
}

// sosPosition is the last fix and when it came, nil when there is none
// recent enough to text.
func (c *Core) sosPosition() (*location.Fix, time.Time) {
	if c.loc.lastAt.IsZero() || time.Since(c.loc.lastAt) > sosFixOld {
		return nil, time.Time{}
	}
	f := c.loc.last
	return &f, c.loc.lastAt
}

// sosTellParent tells the parent's account, in minor mode with remote
// management, that the SOS went: when, whom it calls, and the position s
// texted (texting nobody, the one it would have).
func (c *Core) sosTellParent(s *sosSent, numbers []string) {
	if !c.minorOn() || c.family().file.Bound == nil {
		return
	}
	e := family.SOS{ID: familyID(), At: c.familyNow().Unix()}
	for _, n := range numbers {
		if !slices.Contains(e.Calls, n) {
			e.Calls = append(e.Calls, n)
		}
	}
	f, at := c.sosPosition()
	if s != nil {
		f, at = s.fix, s.at
	}
	e = c.sosParentAt(e, f, at)
	if s != nil {
		s.parent = &e
	}
	c.familySOS(e)
}

// sosParentAt is e with the position f fixed at at (nil: unknown), its
// time on the account server's clock.
func (c *Core) sosParentAt(e family.SOS, f *location.Fix, at time.Time) family.SOS {
	e.Lat, e.Lon, e.AccuracyM, e.FixAt, e.Source = 0, 0, 0, 0, ""
	if f != nil {
		e.Lat, e.Lon, e.AccuracyM, e.FixAt, e.Source = f.Lat, f.Lon, f.AccuracyM, c.familyNow().Add(-time.Since(at)).Unix(), ui.LocationSourceGNSS
		if f.Network {
			e.Source = ui.LocationSourceNetwork
		}
	}
	return e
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
	if s.parent != nil {
		e := c.sosParentAt(*s.parent, s.fix, s.at)
		s.parent = &e
		c.familySOS(e)
	}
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
	if c.sosFirst() {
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
		if _, ok := c.cells[id]; ok {
			c.sosSpeaker(r)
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

// sosSpeaker puts the SOS's call on the speaker under the shut lid, where
// the earpiece is out of reach, as the call screen's speaker key does: once
// a call, which the user may take off it again. One on a headset,
// Bluetooth or USB stays there. Opening the lid leaves it on the speaker.
func (c *Core) sosSpeaker(r *sosRun) {
	if r.speaker == r.call || !c.lidShut() || c.callOutput(c.outputs.ModemCall).External() {
		return
	}
	r.speaker = r.call
	c.screenLog("sos: %s on the speaker (the lid is shut)", r.call)
	c.routeAudio(ui.RouteSpeaker, func(err error) {
		if err != nil {
			c.log.Printf("sos: the speaker: %v", err)
			return
		}
		c.callRoutedBy(ui.RouteSpeaker, nil)
	})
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
	if call.State != "ended" {
		c.sosSpeaker(r)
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
	c.sosLocOff()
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

// sosLocOff follows the receiver the SOS keeps on with location off, from
// when it ran until the SOS let it go (or location came on); once the SOS
// is over, a notification in Settings' name names the receiver, when and
// for how long, and leads to Settings › Location. locSync and sosEnd call
// it.
func (c *Core) sosLocOff() {
	s := &c.sos
	switch held := c.settings.LocationOff && c.sosLocating() && c.loc.src != nil; {
	case held && c.loc.running:
		if s.offFrom.IsZero() {
			s.offFrom = time.Now()
		}
		s.offTo = time.Time{}
	case !held && !s.offFrom.IsZero() && s.offTo.IsZero():
		s.offTo = time.Now()
	}
	if s.offTo.IsZero() || s.countdown != nil || s.run != nil {
		return
	}
	from, long := c.now().Add(-time.Since(s.offFrom)), s.offTo.Sub(s.offFrom)
	s.offFrom, s.offTo = time.Time{}, time.Time{}
	c.log.Printf("sos: %s ran with location off for %s", c.loc.spec, long.Round(time.Second))
	if a := c.appByID(healthApp); a != nil {
		c.addNotif(a, ui.Notification{ID: ui.NotifSOSLocation, Title: tr.T("Location was used for the SOS while Location was off"),
			Body: tr.T("At %s the SOS ran %s for %s. Location stays off for apps.", c.clockText(from), c.sosReceiver(), sosSpan(long))})
	}
}

// sosReceiver names the receiver the SKU has (sku.json "gnss"), as
// Settings › Location does.
func (c *Core) sosReceiver() string {
	switch c.loc.spec.Kind {
	case location.KindModemManager:
		return tr.T("the modem's GPS")
	case location.KindNMEA:
		return tr.T("the satellite positioning chip")
	case location.KindFIFO:
		return tr.T("the emulator's receiver")
	case location.KindSim:
		return tr.T("the simulated receiver")
	}
	return tr.T("the satellite receiver")
}

// sosSpan is how long, to the second.
func sosSpan(d time.Duration) string {
	s := max(1, int(d.Round(time.Second)/time.Second))
	switch {
	case s < 60:
		return tr.T("%d s", s)
	case s%60 == 0:
		return tr.T("%d min", s/60)
	}
	return tr.T("%d min %d s", s/60, s%60)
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
	rule, r := c.sosSKURule()
	return map[string]any{"on": !c.settings.SOSOff, "alarm": !c.settings.SOSAlarmOff, "emergency_first": c.sosFirst(),
		"number": c.sosNumber(), "numbers": c.sosNumbers(), "contacts": contacts, "max": maxSOSContacts, "parent": c.minorOn(),
		"presses": r.presses, "rule": rule,
		"name": c.settings.SOSName, "medical": c.settings.SOSMedical, "name_max": maxSOSName, "medical_max": maxSOSMedical}
}

// sosSetting sets the SOS's settings, in minor mode after the parental
// PIN: the parent sets whom the SOS calls.
func (c *Core) sosSetting(args ui.SettingArgs, done func(error)) bool {
	switch args.Key {
	case ui.SettingSOS, ui.SettingSOSAlarm, ui.SettingSOSFirst, ui.SettingSOSNumber, ui.SettingSOSContact, ui.SettingSOSName, ui.SettingSOSMedical:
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
	case ui.SettingSOSName:
		t, err := sosInfoText(args.Text, maxSOSName)
		if err != nil {
			return err
		}
		s.SOSName = t
	case ui.SettingSOSMedical:
		t, err := sosInfoText(args.Text, maxSOSMedical)
		if err != nil {
			return err
		}
		s.SOSMedical = t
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
