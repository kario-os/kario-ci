package shell

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// The language in force is the user's choice (Settings › Language), else
// the region's (i18n.ForRegion; PHONE_LANG in the shell's environment
// takes its place on a developer machine). The shell switches at once: its
// catalogs follow i18n.SetLang, its screens are drawn again and apps' names
// come from their manifests' locales. Apps restart in the new language, as
// iOS restarts them after a language change: each is ended with its
// tombstone (tomb.go), so it comes back on its pages when opened, and the
// one on the screen comes back at once; a process gets PHONE_LANG and TZ
// when it starts. The renderer starts again for its own few words, and the
// web processes go with their apps. An app working in the background
// (playing, VoIP) keeps running in the old language until it next starts;
// one with a call under way until the call is over, then it restarts.

// localeState is the language, region and time in force.
type localeState struct {
	lang string
	// net: what telephonyd last said (netKnown: it has said something).
	net      netInfo
	netKnown bool
	// zone: the zone in force (zone()), stored on the loop.
	zone     atomic.Pointer[time.Location]
	zoneFrom string
	timeSync string // detectTimeSync
	// ntpNudged: when ntpNetChanged last restarted timesyncd.
	ntpNudged time.Time
	rtc       rtcState
	// clockUnknown: why the clock is not known since boot, "" once it is
	// (clocknotice.go).
	clockUnknown string
	// wifiCountry: the Wi-Fi country last set (wifireg.go); telRegion: the
	// region and the last fix's country telephonyd was last told (telRegion).
	wifiCountry string
	telRegion   string
	// copyW writes the language's copy for rescue mode (keepLangCopy).
	copyW reportWriter
}

// langCopyFile is the language's copy in the persistent area, the one
// phone-initramfs reads (slot-abl's persist_lang: rescue mode's screens, the
// data check's): `lang=<tag>`, a line, read before the data partition is.
const langCopyFile = "locale"

// langSaveWait is how long the app on the screen has to hand over its
// state (ui.MsgState, sent when it leaves the foreground) before it is
// ended for a language change.
const langSaveWait = 1500 * time.Millisecond

func (c *Core) saveWait() time.Duration { return langSaveWait * time.Duration(max(1, c.holdScale)) }

// autoLanguage is the language left to the system.
func (c *Core) autoLanguage() string {
	if l := i18n.Canonical(os.Getenv("PHONE_LANG")); l != "" {
		return l
	}
	return i18n.ForRegion(c.region())
}

func (c *Core) languageInForce() string {
	if l := i18n.Canonical(c.settings.Language); l != "" {
		return l
	}
	return c.autoLanguage()
}

// startLocale puts the saved language, region and time in force at boot.
func (c *Core) startLocale() {
	c.locale.timeSync = detectTimeSync()
	c.startRTC()
	c.startClockKnown()
	c.applyLocale()
	c.applyTimeSync()
	if c.locale.timeSync != "" {
		c.watchNetEvents()
	}
	c.watchNetwork()
	go warmZones()
}

// applyLocale puts the language and zone in force, after a setting or
// what the network says changed.
func (c *Core) applyLocale() {
	c.applyZone()
	c.numbersRegion()
	c.applyWifiCountry()
	c.telRegion()
	lang := c.languageInForce()
	if lang == c.locale.lang {
		return
	}
	boot := c.locale.lang == ""
	c.locale.lang = i18n.SetLang(lang)
	c.log.Printf("language %s", c.locale.lang)
	c.keepLangCopy()
	c.retranslate()
	if !boot {
		c.restartForLanguage()
	}
}

// keepLangCopy writes the language in force to the persistent area for
// phone-initramfs, off the loop and in order: at boot only when the copy
// there is missing or another (a flash write per boot otherwise).
func (c *Core) keepLangCopy() {
	if c.cfg.PersistDir == "" {
		return
	}
	path, want, logf := filepath.Join(c.cfg.PersistDir, langCopyFile), "lang="+c.locale.lang+"\n", c.log.Printf
	c.locale.copyW.do(func() {
		if raw, err := os.ReadFile(path); err == nil && string(raw) == want {
			return
		}
		if err := statefile.Write(path, []byte(want), 0o644); err != nil {
			logf("language: the copy for rescue mode: %v", err)
			return
		}
		logf("language: %s copied for rescue mode", strings.TrimSpace(want))
	})
}

// retranslate draws the shell's own text again in the language in force.
func (c *Core) retranslate() {
	c.sys.M.Name = tr.T("System")
	for _, a := range c.apps {
		a.M.localize(c.locale.lang)
	}
	c.refreshSystemScreens()
}

// restartForLanguage ends the apps (with their tombstones) and the
// renderer so that they start again in the new language. One working in
// the background is left running in the old language until it next
// starts; one with a call under way until the call is over (langCatchUp).
func (c *Core) restartForLanguage() {
	for _, a := range c.apps {
		switch {
		case !a.running || a.proc == nil || a.ending:
		case c.callUnderWay(a):
			a.langLate = true
		case !c.runsInBackground(a):
			c.restartInLanguage(a)
		}
	}
	if c.gui != nil {
		c.gui.Recycle()
	}
}

// restartInLanguage ends a to start again in the language in force: the
// app on the screen once it has handed over its state, one in the
// background at once. One already asked to restart is left to that.
func (c *Core) restartInLanguage(a *App) {
	switch {
	case a.relaunch:
	case a != c.fg:
		a.ending = true
		c.endApp(a, endUnhurried)
	default:
		a.relaunchLang = true
		c.relaunchAfterSave(a)
	}
}

// callUnderWay: a has a call (inCall) or one ringing (voipRinging), or one
// on its way: answered on the incoming-call screen with none asked for
// since, or asked of phone-mediad and not answered yet.
func (c *Core) callUnderWay(a *App) bool {
	return c.inCall(a) || c.voipRinging(a) || a.answered || a.callStarts > 0
}

// langCatchUp restarts the apps restartForLanguage left in the old
// language for a call under way, as it would have, once the call is over:
// all their calls (one on hold, a second one) and their ringing, a call
// answered until the call it starts is over too. The one on the screen
// restarts at once, one in the background once its grace or wake is over:
// a call declined or rung out wakes it to tell its server. One whose
// language is in force again, or that now works in the background, is left
// running.
func (c *Core) langCatchUp() {
	for _, a := range c.apps {
		switch {
		case !a.langLate || !a.running || a.proc == nil || a.ending || a.relaunch || c.callUnderWay(a) || c.inGrace(a):
		case a.lang == tr.Lang() || c.runsInBackground(a):
			a.langLate = false
		default:
			c.restartInLanguage(a)
		}
	}
}

// inGrace: a, in the background, is let run for now, in its grace after it
// left the screen or in a wake (awakeApp).
func (c *Core) inGrace(a *App) bool {
	after := c.freezeAfter()
	return a != c.fg && after >= 0 && !a.bgSince.IsZero() && time.Since(a.bgSince) < after
}

// relaunchAfterSave asks the app on the screen for its state, then ends it
// to start again: once it has handed the state over, or after saveWait
// without it. The wait is this process's and this request's: a restart
// asked of the process that takes its place, or of this one again once a
// call called the first off, waits for that one's state in turn.
func (c *Core) relaunchAfterSave(a *App) {
	a.relaunch = true
	a.relaunchWait = relaunchWait{gen: a.relaunchWait.gen + 1}
	a.send(ui.Msg{T: ui.MsgLifecycle, State: ui.StateBackground})
	p, gen := a.proc, a.relaunchWait.gen
	time.AfterFunc(c.saveWait(), func() { c.Post(func() { c.saveWaitOver(a, p, gen) }) })
}

// relaunchWait is a restart's wait for the app's state: gen tells it from
// the next one asked of the same process; settling: the state is in, and
// the app is ended once it has answered a ping numbered past after
// (settle).
type relaunchWait struct {
	gen      int
	settling bool
	after    int
}

// stateHandedOver: the app sent its state; one waiting to restart is
// ended now, for a language change once it has settled.
func (c *Core) stateHandedOver(a *App) {
	switch {
	case !a.relaunch:
	case a.relaunchLang:
		c.settle(a)
	default:
		c.endForRelaunch(a, a.proc)
	}
}

// settle ends a, which handed over its state to restart for a language
// change, once it has handled what it was sent before: a call it started
// right then (a key pressed as it was asked for its state) has its
// media.call.start come after the state, and would go with the process.
// Its messages come in order and the SDKs answer a ping from the loop that
// runs its handlers, so once it has answered a ping sent after the state,
// with no action of its out (input.go), what those sent is in. One that
// does not answer is ended holdMax after the state, as a slow app's held
// keys go on then.
func (c *Core) settle(a *App) {
	w := &a.relaunchWait
	if w.settling || !a.running || a.ending || c.callUnderWay(a) {
		return
	}
	w.settling, w.after = true, a.ping.seq
	c.probe(a)
	p, gen := a.proc, w.gen
	time.AfterFunc(c.holdMax(), func() { c.Post(func() { c.settled(a, p, gen) }) })
}

// settlePong takes a's answer to its ping seq (pong).
func (c *Core) settlePong(a *App, seq int) {
	w := &a.relaunchWait
	switch {
	case !w.settling:
	case seq <= w.after || a.input.up:
		c.probe(a)
	default:
		c.settled(a, a.proc, w.gen)
	}
}

// settled ends p once wait gen has settled, unless it has a call under way
// by then (saveWaitOver).
func (c *Core) settled(a *App, p *os.Process, gen int) {
	if !a.relaunchWait.settling || a.relaunchWait.gen != gen {
		return
	}
	a.relaunchWait.settling = false
	c.saveWaitOver(a, p, gen)
}

// saveWaitOver ends p, the app's process asked to restart, once its wait
// gen for the state is over; one settling is left to that. One asked for a
// language change that has a call under way by then (it started one or one
// rang in the wait, its state handed over or not) is not ended: it is told
// it is in front again, if it is, and restarts once the call is over
// (langCatchUp).
func (c *Core) saveWaitOver(a *App, p *os.Process, gen int) {
	if a.relaunchWait.gen != gen || a.relaunchWait.settling {
		return
	}
	if a.relaunch && a.relaunchLang && a.running && !a.ending && a.proc == p && c.callUnderWay(a) {
		a.relaunch, a.relaunchLang, a.langLate = false, false, true
		c.log.Printf("%s: a call under way; it restarts for the language once the call is over", a.M.ID)
		if c.fg == a {
			a.send(ui.Msg{T: ui.MsgLifecycle, State: ui.StateForeground})
		}
		return
	}
	c.endForRelaunch(a, p)
}

// endForRelaunch ends p, the app's process asked to restart; for a
// language change not while it has a call under way (saveWaitOver).
func (c *Core) endForRelaunch(a *App, p *os.Process) {
	if a.relaunch && a.running && !a.ending && a.proc == p && !(a.relaunchLang && c.callUnderWay(a)) {
		a.ending = true
		c.endApp(a, endUnhurried)
	}
}

// relaunched starts again, at once, an app that was ended on the screen
// for a language change (appExited).
func (c *Core) relaunched(a *App) bool {
	a.relaunchWait.settling = false
	if !a.relaunch {
		return false
	}
	arg := a.relaunchArg
	a.relaunch, a.relaunchArg, a.relaunchLang = false, "", false
	if c.fg != a {
		return false
	}
	c.Launch(a, arg)
	return true
}

// procEnv is env with the language and time zone in force (a variable
// set twice would leave the first to getenv).
func (c *Core) procEnv(env []string) []string {
	out := make([]string, 0, len(env)+2)
	for _, kv := range env {
		if !strings.HasPrefix(kv, "PHONE_LANG=") && !strings.HasPrefix(kv, "TZ=") {
			out = append(out, kv)
		}
	}
	return append(out, "PHONE_LANG="+tr.Lang(), "TZ="+c.zoneName())
}

// Language is the language in force (selftest, dump).
func (c *Core) Language() string { return c.locale.lang }

// frameLang is the language in force as the renderer is told it: Han
// characters have different forms in Simplified Chinese and in Taiwan's
// and Hong Kong's Traditional Chinese, so Traditional Chinese is
// zh-Hant-HK while Hong Kong is the region in force.
func (c *Core) frameLang() string {
	l := tr.Lang()
	if l == i18n.TraditionalChinese && c.region() == "HK" {
		return i18n.TraditionalChinese + "-HK"
	}
	return l
}

// speechLang is the language in force as the speech service is told it:
// English where the region's is nearer British than American English is
// en-GB, which phone-audiod says with Pico's British voice.
func (c *Core) speechLang() string {
	l := c.Language()
	if l == i18n.English {
		switch c.region() {
		case "GB", "IE", "AU", "NZ":
			return i18n.English + "-GB"
		}
	}
	return l
}

// localize sets the manifest's text shown (name, description, settings'
// titles, purposes, the labels of commands, intents and notification
// actions) from its locales, in lang; base keeps the manifest's own.
func (m *Manifest) localize(lang string) {
	if m.base == nil {
		b := *m
		b.Purposes = map[string]string{}
		for k, v := range m.Purposes {
			b.Purposes[k] = v
		}
		b.Settings = append([]ui.AppSetting(nil), m.Settings...)
		b.Commands = append([]AppCommand(nil), m.Commands...)
		b.Intents = append([]IntentDecl(nil), m.Intents...)
		b.NotifyActions = append([]ui.Action(nil), m.NotifyActions...)
		m.base = &b
	}
	b := m.base
	pick := func(own string, get func(i18n.AppText) string) string {
		return i18n.PickText(lang, m.Lang, m.Locales, own, get)
	}
	m.Name = pick(b.Name, func(t i18n.AppText) string { return t.Name })
	m.Desc = pick(b.Desc, func(t i18n.AppText) string { return t.Description })
	for perm, own := range b.Purposes {
		m.Purposes[perm] = pick(own, func(t i18n.AppText) string { return t.Purposes[perm] })
	}
	for i := range m.Settings {
		if i >= len(b.Settings) || m.Settings[i].Key != b.Settings[i].Key {
			continue
		}
		key := b.Settings[i].Key
		m.Settings[i].Title = pick(b.Settings[i].Title, func(t i18n.AppText) string { return t.Settings[key].Title })
	}
	for i := range m.Commands {
		if i < len(b.Commands) {
			id := b.Commands[i].ID
			m.Commands[i].Label = pick(b.Commands[i].Label, func(t i18n.AppText) string { return t.Commands[id] })
		}
	}
	for i := range m.Intents {
		if i < len(b.Intents) {
			act := b.Intents[i].Action
			m.Intents[i].Label = pick(b.Intents[i].Label, func(t i18n.AppText) string { return t.Intents[act] })
		}
	}
	for i := range m.NotifyActions {
		if i < len(b.NotifyActions) {
			id := b.NotifyActions[i].ID
			m.NotifyActions[i].Label = pick(b.NotifyActions[i].Label, func(t i18n.AppText) string { return t.NotifyActions[id] })
		}
	}
}

// ChoiceLabels are the labels of a setting's choices in lang (the values
// stay as the manifest declares them), or nil.
func (m *Manifest) ChoiceLabels(key, lang string) []string {
	n := 0
	for _, s := range m.Settings {
		if s.Key == key {
			n = len(s.Choices)
		}
	}
	base := m.Lang
	if base == "" {
		base = i18n.DefaultLang
	}
	for _, l := range i18n.Chain(lang) {
		if l == base {
			return nil
		}
		if c := m.Locales[l].Settings[key].Choices; len(c) == n && n > 0 {
			return c
		}
	}
	return nil
}

// textRules are what an installed manifest's locales are checked against.
func (m *Manifest) textRules() i18n.AppTextRules {
	r := i18n.DefaultAppTextRules()
	r.MaxPurpose = ui.MaxPurpose
	r.Settings = map[string]int{}
	for _, s := range m.Settings {
		r.Settings[s.Key] = len(s.Choices)
	}
	r.Permissions = m.Permissions
	for _, cmd := range m.Commands {
		r.Commands = append(r.Commands, cmd.ID)
	}
	for _, d := range m.Intents {
		r.Intents = append(r.Intents, d.Action)
	}
	for _, a := range m.NotifyActions {
		r.NotifyActions = append(r.NotifyActions, a.ID)
	}
	return r
}
