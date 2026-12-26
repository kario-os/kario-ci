package shell

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/location"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// partState is what a part of the script leaves in the Shell that the
// next part in the same Shell (the whole script, the emulator's --parts)
// must not find: the clock above all, which timeshift, the simulated sleep
// and clock-at move, but also the battery, the light sensor, the toggles
// the runner starts with, the jobs scheduled in it (the apps', the
// Shell's own), each app's banner budget (alertBudget: on the emulator
// a part's first banners counted those another part gave the same app in
// the minute before) and the clipboard (what a case copied is offered for
// ten minutes: on the emulator the phone part's reply box found the code
// the sms part copied, and OK in its Options pasted it), and the keypad and
// the phone's memory the script sets (the elderly day's last case puts back
// the 9-key pad and the 2 GB its first set; an --only run that left it out
// had the business day's full-keyboard cases type on the 9-key pad). Each
// part starts from the boot's and gets its own back where the script
// returns to it, as when it runs alone on a stack of its own (SelectParts).
type partState struct {
	Skew        time.Duration          `json:"skew"`
	Power       *Power                 `json:"power,omitempty"`
	Lux         float64                `json:"lux"`
	FreezeAfter time.Duration          `json:"freeze_after"`
	ScreenAuto  bool                   `json:"screen_auto,omitempty"`
	Sleep       bool                   `json:"sleep,omitempty"`
	Picker      bool                   `json:"picker,omitempty"`
	Jobs        []partJob              `json:"jobs,omitempty"`
	Alerts      map[string][]time.Time `json:"alerts,omitempty"`
	Clip        *partClip              `json:"clip,omitempty"`
	Keypad      string                 `json:"keypad,omitempty"`
	PhoneMB     int                    `json:"phone_mb,omitempty"`
}

// partClip is the clipboard a part left, while it is fresh.
type partClip struct {
	Text string    `json:"text"`
	App  string    `json:"app,omitempty"`
	At   time.Time `json:"at"`
}

// partJob is a job a part left, with the wait it had left there: while
// another part runs it neither comes due nor wakes the phone, though it
// was due when its part was left.
type partJob struct {
	Job  job           `json:"job"`
	Wait time.Duration `json:"wait"`
}

func (r *Runner) partState() partState {
	c := r.C
	st := partState{Skew: c.clockSkew, FreezeAfter: c.cfg.FreezeAfter, ScreenAuto: c.screen.auto, Sleep: c.sleep.allowed, Picker: !c.nfc.noPicker, PhoneMB: c.phoneMB}
	if c.ime != nil {
		st.Keypad = string(c.ownKeypad())
	}
	if c.powerOverride != nil {
		p := *c.powerOverride
		st.Power = &p
	}
	if c.screen.alsSim {
		st.Lux, _ = c.screen.als.Lux()
	}
	for _, a := range c.apps {
		if len(a.alerts) > 0 {
			if st.Alerts == nil {
				st.Alerts = map[string][]time.Time{}
			}
			st.Alerts[a.M.ID] = slices.Clone(a.alerts)
		}
	}
	if text := c.clipText(); text != "" {
		st.Clip = &partClip{Text: text, App: c.clip.app, At: c.clip.at}
	}
	return st
}

// enterPart goes on in part name: the part left keeps what it left for
// its next lines, but for the apps (stopPartApps) and the location fix
// (forgetFix), as one line says; another says which keypad and memory the
// part gets back where the part left had others. A part starting for the
// first time gets the jobs the boot left.
func (r *Runner) enterPart(name string) {
	if name == r.part {
		return
	}
	defer r.lookFound()
	if r.parts == nil {
		r.parts = map[string]partState{}
	}
	c := r.C
	r.partFound(c.settings.clone())
	cur := r.partState()
	cur.Jobs = c.putJobsAway()
	r.parts[r.part] = cur
	if r.part != "" {
		said := r.stopPartApps()
		if fix := r.forgetFix(); fix != "" {
			said = append(said, fix)
		}
		if len(said) > 0 {
			fmt.Fprintf(r.Out, "  #part %s begins as on a fresh boot: %s\n", name, strings.Join(said, "; "))
		}
	}
	st, ok := r.parts[name]
	if !ok {
		st = r.bootState
		st.Jobs = r.parts[""].Jobs
	}
	from := r.part
	r.part, r.front, r.partAt = name, c.fg, time.Now()
	jobs := st.Jobs
	st.Jobs, cur.Jobs = nil, nil
	if reflect.DeepEqual(st, cur) {
		c.jobsBack(jobs)
		return
	}
	c.Trace("selftest: part %s: clock %v ahead, power %v, lux %v, freeze after %v, screen-auto %v, sleep %v, picker %v, %d jobs, banners of %d apps, clipboard %v, keypad %s, phone memory %d MB",
		name, st.Skew, st.Power, st.Lux, st.FreezeAfter, st.ScreenAuto, st.Sleep, st.Picker, len(jobs), len(st.Alerts), st.Clip != nil, st.Keypad, st.PhoneMB)
	c.setClockSkew(st.Skew)
	c.jobsBack(jobs)
	for _, a := range c.apps {
		a.alerts = slices.Clone(st.Alerts[a.M.ID])
	}
	c.clip = clipboard{}
	if st.Clip != nil {
		c.clip = clipboard{text: st.Clip.Text, app: st.Clip.App, at: st.Clip.At}
	}
	c.restorePower(st.Power)
	if st.Lux != cur.Lux {
		c.SetLux(st.Lux)
	}
	c.SetFreezeAfter(st.FreezeAfter)
	if st.ScreenAuto != cur.ScreenAuto {
		c.SetScreenAuto(st.ScreenAuto)
	}
	if st.Sleep != cur.Sleep {
		c.SetSleep(st.Sleep)
	}
	if st.Picker != cur.Picker {
		c.SetEndKeyPicker(st.Picker)
	}
	memory := func(mb int) string {
		if mb == 0 {
			return "phone-memory real"
		}
		return fmt.Sprintf("phone-memory %d", mb)
	}
	var set, left []string
	if st.Keypad != "" && st.Keypad != cur.Keypad {
		c.SetKeypad(st.Keypad)
		set, left = append(set, "keypad "+st.Keypad), append(left, "keypad "+cur.Keypad)
	}
	if st.PhoneMB != cur.PhoneMB {
		c.SetPhoneMemory(st.PhoneMB)
		set, left = append(set, memory(st.PhoneMB)), append(left, memory(cur.PhoneMB))
	}
	if len(set) > 0 {
		fmt.Fprintf(r.Out, "  #part %s begins with %s (#part %s left %s)\n", name, strings.Join(set, ", "), from, strings.Join(left, ", "))
	}
	r.pump(300 * time.Millisecond)
}

// partEndGrace is how long an app the part left gets, of its own time as
// endApp counts it, to finish the save under way at a part switch. Stop
// running's grace (endGrace) is the product's, made for a phone's flash;
// beside other builds a build machine's disk takes far longer for the same
// writes, and what an app loses there is missing when a later case of its
// part opens it.
const partEndGrace = 30 * time.Second

// stopPartApps: a part that begins after another in the same Shell finds
// running only the apps the boot ran (bootApps), and no tombstone of
// another app, as on a stack of its own: an app it opens starts on its
// first page, not on the page, the search or the draft a part before
// left in it. The part the script returns to does not get its own back
// either. Each is asked to end as Stop running in Switch apps asks it and
// given partEndGrace to finish the save under way (the appstop step's
// SIGKILL loses it), then forgotten as appstop forgets it. It says what
// went, and which ends took longer than Stop running's grace or were
// killed.
func (r *Runner) stopPartApps() []string {
	c := r.C
	var ended, forgot []string
	for _, a := range c.apps {
		switch {
		case a.system || slices.Contains(r.bootApps, a.M.ID):
		case a.running:
			ended = append(ended, a.M.ID)
			c.endApp(a, endUnhurried.within(partEndGrace*time.Duration(max(1, r.Scale))))
		case a.tomb != nil:
			forgot = append(forgot, a.M.ID)
		}
	}
	if len(ended)+len(forgot) == 0 {
		return nil
	}
	asked := time.Now()
	took := map[string]time.Duration{}
	running := func(id string) bool { a := c.appByID(id); return a != nil && a.running }
	r.waitFor(func(string) bool {
		for _, id := range ended {
			if _, ok := took[id]; !ok && !running(id) {
				took[id] = time.Since(asked)
			}
		}
		return len(took) == len(ended)
	}, int((partEndGrace+5*time.Second)/time.Millisecond))
	for _, id := range slices.Concat(ended, forgot) {
		c.ForgetTombstone(id)
	}
	slices.Sort(ended)
	slices.Sort(forgot)
	var said []string
	if len(ended) > 0 {
		said = append(said, "stopped "+strings.Join(ended, ", "))
	}
	if len(forgot) > 0 {
		said = append(said, "forgot the tombstone of "+strings.Join(forgot, ", "))
	}
	for _, id := range ended {
		d, ok := took[id]
		if _, itself := c.EndedItself(id); ok && !itself {
			said = append(said, id+" killed once its grace was up")
		} else if ok && d > endGrace {
			said = append(said, fmt.Sprintf("%s took %.1fs to end", id, d.Seconds()))
		}
	}
	if left := slices.DeleteFunc(slices.Clone(ended), func(id string) bool { return !running(id) }); len(left) > 0 {
		said = append(said, strings.Join(left, ", ")+" still running")
	}
	return said
}

// forgetFix: a part that begins after another in the same Shell finds no
// location fix, as on a stack of its own (the Shell keeps none across a
// boot): one the part before left would answer a request at once
// (familyFixFresh), not the receiver where the part's case has moved it.
// It says what went; "" for nothing.
func (r *Runner) forgetFix() string {
	l := &r.C.loc
	if l.lastAt.IsZero() {
		return ""
	}
	said := fmt.Sprintf("forgot the location's last fix, %s old", time.Since(l.lastAt).Round(time.Second))
	l.last, l.lastAt, l.gnssAt = location.Fix{}, time.Time{}, time.Time{}
	return said
}

// appsRunning are the apps with a process now.
func (r *Runner) appsRunning() []string {
	var ids []string
	for _, a := range r.C.apps {
		if a.running && !a.system {
			ids = append(ids, a.M.ID)
		}
	}
	return ids
}

// partLook is what a part leaves in the phone that the parts after it in
// the same Shell (the whole script, the emulator's --parts) can see and a
// part on a stack of its own does not: every part ends as a fresh boot
// left the phone, which the runner looks at as the first part begins
// (partLeaks). Items hold one value each, Lists a set; Unread the items
// this look could not read (a radio's daemon not answering).
type partLook struct {
	Items  map[string]string   `json:"items"`
	Lists  map[string][]string `json:"lists"`
	Unread []string            `json:"unread,omitempty"`
}

// partLooks: the look the boot left, the one the part running found as
// it began, and the calls its cases added to the log (callPart); a
// Shell going on with the script (Resume) goes on with them.
type partLooks struct {
	Boot  partLook `json:"boot"`
	Found partLook `json:"found"`
	Calls []string `json:"calls,omitempty"`
}

// lookUnchecked: the items of the look a part may leave unlike a fresh
// boot, and why. A case that changes one of the others restores what it
// found.
var lookUnchecked = map[string]string{
	"setting hotspot_ssid":       "made up the first time anything asks for the hotspot (hotspotDefaults) and kept, as a phone keeps its hotspot's name",
	"setting hotspot_passphrase": "made up with the name and kept",
	"setting hotspot_wifi_off": "whether Wi-Fi was on when the hotspot last came on, recorded each time it does and read only " +
		"when it goes off (or by a boot that finds the radio still an access point)",
	"Wi-Fi networks in range": "the world around the phone: a test access point (wifi-ap) stays up for the run, as iwd's on the " +
		"emulator's second radio does (startAP), which wifi-ap-off cannot take down",
	"Bluetooth devices nearby": "the world around the phone: a simulated peer stays in range, as the emulator's second " +
		"controller does, which bt-gone cannot take away there",
}

// clockKept begins a line of a case that leaves the clock moved for the
// next case of its part, which it names (the start of its name): that case
// reads what this one's clock made (an alarm or a job it set comes due
// there, a record it made is counted as recent) and gives the clock back,
// or keeps it for the next one in turn. A part whose last case says so
// may end with the clock moved: the next part gets its own (enterPart).
const clockKept = "# clock kept for: "

// callPart is the part whose cases add calls to telephonyd's log, which
// cannot be cleaned on the phone: the cases of the others that show
// recent calls see the same list whether the parts run in one Shell or
// each on a stack of its own (40-testing.md §2). callParts are the
// others that may too, and why.
const callPart = "phone"

var callParts = map[string]string{
	callPart: "",
	"svccrash": "its cases kill telephonyd and audiod in calls, so the emulator runs the part by itself " +
		"(selftest-plan.py), and the script ends with it",
	"cts": "the compatibility run's own part (cts.script, phone-shell --cts) comes after the selftest's and " +
		"ends the run; its first case has the probe app answer a call with its phone permission",
}

// partLeakGrace is how long (ms, scaled like a wait) a part's end gives
// what it changed to come back as the boot had it: Settings sends its
// changes one at a time, after the page shows them.
const partLeakGrace = 3000

// partBannerWait: a banner or toast that goes by itself within this (a
// notification's banner in 4 s) is waited out as a part ends, past the
// grace: a case cannot take it down, and the next part's first snapshot
// would show it.
const partBannerWait = 5 * time.Second

// partLook looks at the phone: the radios (Wi-Fi's switch and network,
// the networks it knows and, simulated, those in range; Bluetooth's
// switch, pairings and simulated devices nearby; the hotspot and its
// devices), Settings' values (airplane mode, mobile data, the battery
// saver and the rest), the frame's look (zoom, motion, the accessibility
// looks), the status bar's marks, the input method, the clock, the
// notifications, the screen in front, the banner and the toast over it
// (ota off takes the update's notification away and leaves its banner up
// for the next part's first snapshot), and what Files, the album, the
// contacts, the apps and the VPN list.
func (r *Runner) partLook() partLook {
	c := r.C
	l := partLook{Items: map[string]string{}, Lists: map[string][]string{}}
	list := func(name string, v []string) {
		slices.Sort(v)
		l.Lists[name] = v
	}
	if c.wifi != nil {
		if station, known, near, ok := wifiLook(c.wifi); ok {
			l.Items["Wi-Fi"] = station
			list("known Wi-Fi networks", known)
			if near != nil {
				list("Wi-Fi networks in range", near)
			}
		} else {
			l.Unread = append(l.Unread, "Wi-Fi", "known Wi-Fi networks", "Wi-Fi networks in range")
		}
	}
	if c.bt != nil {
		if power, paired, near, ok := btLook(c.bt); ok {
			l.Items["Bluetooth"] = power
			list("Bluetooth pairings", paired)
			if near != nil {
				list("Bluetooth devices nearby", near)
			}
		} else {
			l.Unread = append(l.Unread, "Bluetooth", "Bluetooth pairings", "Bluetooth devices nearby")
		}
	}
	l.Items["hotspot"] = onOff(c.hotspot.on)
	var devices []string
	for _, d := range c.hotspot.devices {
		devices = append(devices, firstNonEmpty(d.Name, d.MAC))
	}
	list("devices on the hotspot", devices)
	for k, v := range settingsLook(shownSettings(c.settings)) {
		l.Items["setting "+k] = v
	}
	for k, v := range frameLook(c) {
		l.Items["the frame's "+k] = v
	}
	_, kind := c.statusMid()
	l.Items["the status bar's middle"] = firstNonEmpty(kind, "none")
	l.Items["keypad lock"] = onOff(c.keylock)
	l.Items["location in use"] = onOff(c.locating())
	if c.locatingBg() {
		l.Items["location in use"] = "on, in the background"
	}
	l.Items["VPN"] = firstNonEmpty(c.vpn.state, "off")
	l.Items["sound mode"] = c.soundMode()
	l.Items["input method"] = fmt.Sprintf("%s (Fn %q, Shift %q)", cmp.Or(c.imeSaved, c.ime.Mode()), c.fnMode, c.shiftMode)
	l.Items["clock"] = "the machine's"
	if c.clockSkew != 0 {
		l.Items["clock"] = c.clockSkew.Round(time.Second).String() + " ahead"
	}
	screen := c.ScreenID()
	for _, o := range c.overlays {
		screen += " under " + strings.TrimPrefix(fmt.Sprintf("%T", o), "*shell.")
	}
	if c.screen.off {
		screen += ", the screen off"
	}
	l.Items["screen in front"] = screen
	var bannerUp, toastUp string
	if b := c.bannerUp(); b != nil && time.Now().Before(b.until) {
		bannerUp = b.title
	}
	if t := c.toast; t != nil && time.Now().Before(t.until) {
		toastUp = t.body
	}
	l.Items["the banner"], l.Items["the toast"] = bannerUp, toastUp
	var notifs, files, media, people, apps, vpns []string
	for _, n := range c.notifs {
		id := "system"
		if n.app != nil {
			id = n.app.M.ID
		}
		notifs = append(notifs, id+": "+n.n.Title)
	}
	for _, f := range c.files.Items {
		files = append(files, f.Name)
	}
	for _, m := range c.media.items {
		media = append(media, m.Name)
	}
	for _, p := range c.contacts() {
		people = append(people, p.Name)
	}
	for _, a := range c.apps {
		apps = append(apps, a.M.ID)
	}
	for _, p := range c.vpn.st.Profiles {
		vpns = append(vpns, p.Name)
	}
	list("notifications", notifs)
	list("files in Files", files)
	list("photos and videos", media)
	list("contacts", people)
	list("apps", apps)
	list("VPN profiles", vpns)
	list("web pages' permissions", webGrants(c))
	for name := range lookUnchecked {
		delete(l.Items, name)
		delete(l.Lists, name)
	}
	return l
}

// webGrants is the answers web pages have from the user (webOrigin's keys),
// each "<key> <perm> <state>" as perm-set takes them: Ask next time in
// Settings takes one away.
func webGrants(c *Core) []string {
	out := []string{}
	for key, grants := range c.broker.perms {
		if _, origin, ok := strings.Cut(key, "/"); !ok || webOriginURL(origin) == nil {
			continue
		}
		for p, state := range grants {
			out = append(out, key+" "+p+" "+state)
		}
	}
	return out
}

// wifiLook is the station's switch and network, the networks it knows
// and, on the simulated radio, those in range (the script's wifi-ap; on
// iwd the air decides), without a scan.
func wifiLook(w wifiRadio) (station string, known, near []string, ok bool) {
	station = "on no network"
	switch w := w.(type) {
	case *simWifi:
		w.mu.Lock()
		defer w.mu.Unlock()
		near = []string{}
		for _, n := range w.nets {
			near = append(near, n.SSID)
			if n.Known {
				known = append(known, n.SSID)
			}
			if n.Connected && w.enabled {
				station = "on " + n.SSID
			}
		}
		if !w.enabled {
			station = "off"
		}
		return station, known, near, true
	case *iwdRadio:
		o, err := w.load()
		if err != nil {
			return "", nil, nil, false
		}
		if dev := o.device(); dev == "" || o.prop(dev, iwdDevice, "Powered") != true {
			station = "off"
		}
		for p, ifs := range o {
			if _, k := ifs[iwdKnown]; k {
				name, _ := o.prop(p, iwdKnown, "Name").(string)
				known = append(known, name)
			}
		}
	}
	l, err := w.link()
	if err != nil {
		return "", nil, nil, false
	}
	if l.ssid != "" {
		station = "on " + l.ssid
	}
	return station, known, near, true
}

// btLook is Bluetooth's switch, the devices paired (name and address)
// and, on the simulated radio, the others in range (the script's bt-peer).
func btLook(b btRadio) (power string, paired, near []string, ok bool) {
	if s, sim := b.(*simBT); sim {
		s.mu.Lock()
		defer s.mu.Unlock()
		near = []string{}
		for _, d := range s.devices {
			if d.Paired {
				paired = append(paired, d.Name+" ("+d.Address+")")
			} else {
				near = append(near, d.Name)
			}
		}
		return onOff(s.enabled), paired, near, true
	}
	st, err := b.state()
	if err != nil {
		return "", nil, nil, false
	}
	for _, d := range st.Devices {
		if d.Paired {
			paired = append(paired, d.Name+" ("+d.Address+")")
		}
	}
	return onOff(st.Enabled), paired, nil, true
}

// shownSettings are Settings' values as they act: one set to what its
// empty value means (Settings writes the default it shows back, volume
// keys may leave an output's call volume at the default) is empty, and
// what airplane mode saved of the radios' switches is read only while it
// is on (airplaneRadios), as it is saved anew each time.
func shownSettings(set sysSettings) sysSettings {
	s := set
	if s.Brightness == defaultBrightness {
		s.Brightness = 0
	}
	s.CallVolumes = nil
	for key, v := range set.CallVolumes {
		if v != audio.DefaultVolume(audio.Call) {
			if s.CallVolumes == nil {
				s.CallVolumes = map[string]float64{}
			}
			s.CallVolumes[key] = v
		}
	}
	if s.HotspotSecurity == ui.HotspotWPA2 {
		s.HotspotSecurity = ""
	}
	if s.HotspotBand == ui.HotspotBand24 {
		s.HotspotBand = ""
	}
	if p := s.A11y.PowerEndsCall; p != nil && !*p {
		s.A11y.PowerEndsCall = nil
	}
	s.Alerts = nil
	for level, on := range set.Alerts {
		if on != (level != ui.AlertTest) {
			if s.Alerts == nil {
				s.Alerts = map[string]bool{}
			}
			s.Alerts[level] = on
		}
	}
	if !s.Airplane {
		s.AirplaneWifi, s.AirplaneBT = false, false
	}
	return s
}

// settingsLook is each of Settings' values as JSON, those of its maps and
// of the accessibility settings each on its own ("accessibility.bold_text").
func settingsLook(s sysSettings) map[string]string {
	raw, _ := json.Marshal(s)
	var top map[string]json.RawMessage
	_ = json.Unmarshal(raw, &top)
	out := map[string]string{}
	for k, v := range top {
		var sub map[string]json.RawMessage
		if json.Unmarshal(v, &sub) != nil {
			out[k] = string(v)
			continue
		}
		for sk, sv := range sub {
			out[k+"."+sk] = string(sv)
		}
	}
	return out
}

// frameLook is how the frame asks the pixel renderer to draw (lookFrame):
// the zoom of large text, the motion, the accessibility looks, the
// appearance; "-" for none.
func frameLook(c *Core) map[string]string {
	f := &Frame{}
	c.lookFrame(f)
	raw, _ := json.Marshal(f)
	var m map[string]json.RawMessage
	_ = json.Unmarshal(raw, &m)
	out := map[string]string{}
	for _, k := range []string{"zoom", "motion", "contrast", "bold", "invert", "daltonize", "magnify", "appearance"} {
		out[k] = firstNonEmpty(string(m[k]), "-")
	}
	return out
}

// lookFound: the part beginning finds the phone so; the first one, as
// the boot left it.
func (r *Runner) lookFound() {
	l := r.partLook()
	if r.looks == nil {
		r.looks = &partLooks{Boot: l}
	}
	r.looks.Found = l
}

// partLeaks is what the part running leaves unlike a fresh boot, as the
// script goes on to another part or ends: an item it found as the boot
// had it, or changed, that is not so now (a part does not answer for
// what one before it left), and the calls its cases added outside
// callPart. Each names the item, its value and the boot's. The clock is
// the part's own: the next part gets its own back (enterPart), so a part
// may end with it moved where its last case keeps it for the part's next
// (clockKept), and at the script's end.
func (r *Runner) partLeaks(ending bool) []string {
	if r.looks == nil || r.part == "" {
		return nil
	}
	b, found := r.looks.Boot, r.looks.Found
	end := time.Now().Add(time.Duration(partLeakGrace*max(1, r.Scale)) * time.Millisecond)
	for _, b := range []*banner{r.C.banner, r.C.toast} {
		if b != nil && b.until.After(end) && b.until.Before(time.Now().Add(partBannerWait)) {
			end = b.until.Add(100 * time.Millisecond)
		}
	}
	var out []string
	for {
		now := r.partLook()
		out = nil
		unread := slices.Concat(b.Unread, found.Unread, now.Unread)
		keys := slices.Collect(maps.Keys(b.Items))
		for k := range now.Items {
			if _, ok := b.Items[k]; !ok {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		for _, k := range keys {
			v, was := now.Items[k], b.Items[k]
			if fv, ok := found.Items[k]; slices.Contains(unread, k) || v == was || ok && v == fv {
				continue
			}
			if k == "clock" && (r.keepsClock || ending) {
				continue
			}
			out = append(out, fmt.Sprintf("#part %s leaves %s: %s (a fresh boot: %s)", r.part, k, firstNonEmpty(v, "none"), firstNonEmpty(was, "none")))
		}
		for _, k := range slices.Sorted(maps.Keys(b.Lists)) {
			if slices.Contains(unread, k) {
				continue
			}
			v, was := now.Lists[k], b.Lists[k]
			fv, ok := found.Lists[k]
			if !ok {
				fv = was
			}
			var more, gone []string
			for _, x := range v {
				if !slices.Contains(was, x) && !slices.Contains(fv, x) {
					more = append(more, x)
				}
			}
			for _, x := range was {
				if !slices.Contains(v, x) && slices.Contains(fv, x) {
					gone = append(gone, x)
				}
			}
			if len(more)+len(gone) == 0 {
				continue
			}
			s := fmt.Sprintf("#part %s leaves %s", r.part, k)
			if len(more) > 0 {
				s += " with " + strings.Join(more, ", ")
			}
			if len(gone) > 0 {
				s += map[bool]string{true: " and", false: ""}[len(more) > 0] + " without " + strings.Join(gone, ", ")
			}
			out = append(out, s+" (unlike a fresh boot)")
		}
		if len(out) == 0 || time.Now().After(end) {
			break
		}
		r.pump(100 * time.Millisecond)
	}
	if len(r.looks.Calls) > 0 {
		out = append(out, fmt.Sprintf("#part %s adds calls to telephonyd's log, which cannot be cleaned on the phone: %s (a case that adds a call goes in #part %s)",
			r.part, strings.Join(r.looks.Calls, ", "), callPart))
		r.looks.Calls = nil
	}
	return out
}

// callsNow is the call log telephonyd keeps, each entry as a key; nil
// without telephonyd or while it does not answer.
func (r *Runner) callsNow() []string {
	if r.C.tel == nil {
		return nil
	}
	var log []ui.TelLogEntry
	if r.C.telRPC(svc.TelLog, nil, &log) != nil {
		return nil
	}
	keys := []string{}
	for _, e := range log {
		keys = append(keys, fmt.Sprintf("%s %s %s %d", e.Number, e.Dir, e.Result, e.At))
	}
	return keys
}

// caseCalls looks at the call log as a case begins outside callParts,
// and as it ends: the calls it added go to the part's leaks (partLeaks).
func (r *Runner) caseCalls(begin bool, name string) {
	if r.callsAt != nil && r.looks != nil {
		var added []string
		for _, k := range r.callsNow() {
			if !slices.Contains(r.callsAt, k) {
				num, _, _ := strings.Cut(k, " ")
				added = append(added, num)
			}
		}
		if len(added) > 0 {
			r.looks.Calls = append(r.looks.Calls, fmt.Sprintf("%q (%s)", name, strings.Join(added, ", ")))
		}
	}
	r.callsAt = nil
	if _, may := callParts[r.part]; begin && !may && r.part != "" {
		r.callsAt = r.callsNow()
	}
}

// putJobsAway takes the jobs out of the scheduler, each with its wait on
// the clock now.
func (c *Core) putJobsAway() []partJob {
	if len(c.jobs) == 0 {
		return nil
	}
	now := c.now()
	out := make([]partJob, len(c.jobs))
	for i, j := range c.jobs {
		out[i] = partJob{Job: *j, Wait: j.Next.Sub(now)}
	}
	c.jobs = nil
	c.saveJobs()
	return out
}

// jobsBack gives the scheduler jobs a part left, each due its wait on from
// now.
func (c *Core) jobsBack(jobs []partJob) {
	if len(jobs) == 0 {
		return
	}
	now := c.now()
	for _, p := range jobs {
		j := p.Job
		j.Next = now.Add(p.Wait)
		c.jobs = append(c.jobs, &j)
	}
	c.saveJobs()
}

// takeJobs: an app that comes to the front in a part, running since
// before the runner went on in it (the boot started it: stopPartApps ends
// those another part started), schedules no jobs in this part, as
// starting it here would have: the part takes those another part left
// it, each due a period on, as job.schedule makes them.
func (r *Runner) takeJobs() {
	c := r.C
	a := c.fg
	if a == r.front {
		return
	}
	r.front = a
	if a == nil || !a.running || !a.started.Before(r.partAt) || r.part == "" ||
		slices.ContainsFunc(c.jobs, func(j *job) bool { return j.App == a.M.ID }) {
		return
	}
	var took []string
	for _, p := range slices.Sorted(maps.Keys(r.parts)) {
		if p == r.part || p == "" {
			continue
		}
		for _, o := range r.parts[p].Jobs {
			if j := o.Job; j.App == a.M.ID && !slices.Contains(took, j.ID) {
				took = append(took, j.ID)
				c.jobs = append(c.jobs, &job{App: j.App, ID: j.ID, Every: j.Every, Charging: j.Charging, Unmetered: j.Unmetered,
					Network: j.Network, Next: c.now().Add(j.every())})
			}
		}
	}
	if len(took) > 0 {
		c.Trace("selftest: part %s: %s, started in another part, takes its jobs %v", r.part, a.M.ID, took)
		c.saveJobs()
	}
}

// restorePower puts back a battery saved with SetPower, or (nil) the
// machine's.
func (c *Core) restorePower(p *Power) {
	charging := c.power().Charging
	c.powerOverride = nil
	if p != nil {
		q := *p
		c.powerOverride = &q
	}
	if c.power().Charging != charging {
		c.runJobs()
	}
}
