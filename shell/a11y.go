package shell

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/tts"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// Settings › Accessibility (19-core-apps.md §1.4). The shell keeps the
// settings; what they change is done where it happens: phone-paint draws
// the frame's high contrast, bold text, colour filters and magnifier,
// times and combines the keys it reads as the "keys" message says
// (23-renderer-protocol.md), phone-audiod plays mono and balanced and
// runs the speech service; the screen reader is reader.go.

type a11ySettings struct {
	HighContrast bool   `json:"high_contrast_text,omitempty"`
	BoldText     bool   `json:"bold_text,omitempty"`
	Invert       bool   `json:"color_inversion,omitempty"`
	Correction   string `json:"color_correction,omitempty"`
	// Magnification: how much the magnifier zooms (ui.MagnificationLevels).
	Magnification int  `json:"magnification"`
	Reader        bool `json:"screen_reader,omitempty"`
	OnDemand      bool `json:"screen_reader_on_demand,omitempty"`
	// The keys (milliseconds; repeats a second, 0 none): defaults are the
	// kernel's repeat and the long press there was before.
	RepeatDelay int    `json:"key_repeat_delay"`
	RepeatRate  int    `json:"key_repeat_rate"`
	Sticky      bool   `json:"sticky_keys,omitempty"`
	SlowKeys    int    `json:"slow_keys,omitempty"`
	LongPress   int    `json:"long_press"`
	KeyFeedback string `json:"key_feedback,omitempty"`
	Mono        bool   `json:"mono_audio,omitempty"`
	// Balance: -1 left only … 1 right only.
	Balance  float64 `json:"audio_balance,omitempty"`
	Shortcut string  `json:"shortcut,omitempty"`
	// ShortcutAsked: the shortcut's first-time question answered, or the
	// shortcut chosen in Settings (shortcutAsks).
	ShortcutAsked bool `json:"shortcut_asked,omitempty"`
	// PowerEndsCall: the power key hangs up a call; nil: off, as on
	// Android (powerEndsCall).
	PowerEndsCall *bool `json:"power_ends_call,omitempty"`
}

func defaultA11y() a11ySettings {
	return a11ySettings{Magnification: ui.DefaultMagnification, RepeatDelay: ui.DefaultKeyRepeatDelay,
		RepeatRate: ui.DefaultKeyRepeatRate, LongPress: ui.DefaultLongPress}
}

// a11yState is what the accessibility features keep while the shell runs.
type a11yState struct {
	// magnifying: the shortcut turned the magnifier on.
	magnifying bool
	// asking: the shortcut's first-time question, while it is up.
	asking *confirmOverlay
	// clicks counts the key clicks due (tests).
	clicks int
	reader readerState
	// speech: the screen reader's lines and the readings aloud on their
	// way to audiod, and their stops, in order.
	speech chan speechCall
	// speechDown: the speech service's engine is stuck or failed a line
	// and has not said one since (speechFailed).
	speechDown bool
	// aloud: what is being read aloud (aloud.go).
	aloud aloudState
	// spoke: when audiod last told of the speech service's voice
	// (speechVolumeKey).
	spoke time.Time
	// voice: what the speech service speaks with, nil until the audiod
	// that runs told (settings.get's "speech").
	voice *speechVoice
}

// speechVoice is settings.get's "speech": the speech service's engine,
// whether it only pretends and the languages it has a voice of
// (speech.state's, tts.State), for Settings › Accessibility to say what
// the screen reader cannot say.
type speechVoice struct {
	Engine    string   `json:"engine"`
	Simulated bool     `json:"simulated"`
	Voices    []string `json:"voices,omitempty"`
}

// heardVoice takes in what speech.state (or speech.sim) answered.
func (c *Core) heardVoice(st tts.State) {
	c.a11y.voice = &speechVoice{Engine: st.Engine, Simulated: st.Simulated, Voices: st.Voices}
}

// keyBuzz is a key press's vibration, short enough not to blur into the next.
const keyBuzz = 20

// speechBuzz says speech is not available (speechNotice): a notification's
// single vibration, unlike a key's.
const speechBuzz = 300

// setA11y is settings.set for Settings › Accessibility.
func (c *Core) setA11y(key string, v float64) error {
	a := &c.settings.A11y
	on := v != 0
	index := func(n int) (int, error) {
		i := int(v)
		if float64(i) != v || i < 0 || i >= n {
			return 0, fmt.Errorf("%s takes an index below %d", key, n)
		}
		return i, nil
	}
	choice := func(p *int, choices []int) error {
		if !slices.Contains(choices, int(v)) || float64(int(v)) != v {
			return fmt.Errorf("%s must be one of %v", key, choices)
		}
		*p = int(v)
		return nil
	}
	keys := false
	switch key {
	case ui.SettingHighContrast:
		a.HighContrast = on
		c.whenKept(func() { applyTheme(c.settings.Theme, on) })
	case ui.SettingBoldText:
		a.BoldText = on
		c.whenKept(func() {
			textBold = on
			applyTheme(c.settings.Theme, a.HighContrast)
		})
	case ui.SettingColorInversion:
		a.Invert = on
	case ui.SettingColorCorrection:
		i, err := index(len(ui.ColorCorrections))
		if err != nil {
			return err
		}
		a.Correction = ui.ColorCorrections[i]
	case ui.SettingMagnification:
		if err := choice(&a.Magnification, ui.MagnificationLevels); err != nil {
			return err
		}
	case ui.SettingScreenReader:
		c.setReader(on)
	case ui.SettingReaderOnDemand:
		c.setReaderOnDemand(on)
	case ui.SettingKeyRepeatDelay:
		if err := choice(&a.RepeatDelay, ui.KeyRepeatDelays); err != nil {
			return err
		}
		keys = true
	case ui.SettingKeyRepeatRate:
		if err := choice(&a.RepeatRate, ui.KeyRepeatRates); err != nil {
			return err
		}
		keys = true
	case ui.SettingSlowKeys:
		if err := choice(&a.SlowKeys, ui.SlowKeyDelays); err != nil {
			return err
		}
		keys = true
	case ui.SettingLongPress:
		if err := choice(&a.LongPress, ui.LongPressDelays); err != nil {
			return err
		}
		keys = true
	case ui.SettingStickyKeys:
		a.Sticky, keys = on, true
	case ui.SettingKeyFeedback:
		i, err := index(len(ui.KeyFeedbacks))
		if err != nil {
			return err
		}
		a.KeyFeedback = ui.KeyFeedbacks[i]
	case ui.SettingMonoAudio:
		a.Mono = on
		c.whenKept(c.applyChannels)
	case ui.SettingAudioBalance:
		if v < -1 || v > 1 || math.IsNaN(v) {
			return errors.New("audio_balance must be -1–1")
		}
		a.Balance = math.Round(v*10) / 10
		c.whenKept(c.applyChannels)
	case ui.SettingA11yShortcut:
		i, err := index(len(ui.A11yShortcuts))
		if err != nil {
			return err
		}
		a.Shortcut, a.ShortcutAsked = ui.A11yShortcuts[i], true
		if a.Shortcut != "" {
			c.whenKept(func() { c.a11y.magnifying = false })
		}
	case ui.SettingShortcutAsked:
		a.ShortcutAsked = on
	case ui.SettingPowerEndsCall:
		a.PowerEndsCall = &on
		c.whenKept(c.sendCallHint)
	default:
		return fmt.Errorf("unknown setting %q", key)
	}
	if keys {
		c.whenKept(func() {
			if c.gui != nil {
				c.gui.Keys(c.keySettings())
			}
		})
	}
	return nil
}

// a11yFrame puts the visual settings, and the magnifier while it is on,
// into a frame. The power menu is never magnified: the renderer takes no
// touch under the magnifier, and the menu must answer a tap.
func (c *Core) a11yFrame(f *Frame) {
	a := c.settings.A11y
	f.Contrast, f.Bold, f.Invert, f.Daltonize = a.HighContrast, a.BoldText, a.Invert, a.Correction
	if c.a11y.magnifying && !c.powerMenuUp() {
		f.Magnify = float64(a.Magnification)
	}
}

// magnifierOff turns the magnifier off, if it is on, saying why in the
// journal.
func (c *Core) magnifierOff(why string) {
	if !c.a11y.magnifying {
		return
	}
	c.a11y.magnifying = false
	c.screenLog("magnifier off (%s)", why)
}

// keySettings is the "keys" message: how a renderer that reads the keys
// (feature "keys") times and combines them.
func (c *Core) keySettings() map[string]any {
	a := c.settings.A11y
	return map[string]any{"t": "keys", "repeat_delay": a.RepeatDelay, "repeat_rate": a.RepeatRate,
		"long_press": a.LongPress, // const-check: ok (the renderer protocol's field, 23-renderer-protocol.md §3)
		"slow":       a.SlowKeys, "sticky": a.Sticky, "power_long": c.powerLong().Milliseconds()}
}

// applyChannels hands mono and the balance to audiod (when it comes up,
// and on change), in order with the volumes (sendVolume).
func (c *Core) applyChannels() {
	a := c.settings.A11y
	c.volumeW.do(func() {
		_ = c.audioRPC(svc.AudioChannels, map[string]any{"mono": a.Mono, "balance": a.Balance}, nil)
	})
}

// a11yShortcut is both volume keys held together for 3 s (Android's
// accessibility shortcut; the renderer times it): the magnifier, the
// screen reader or colour inversion on or off, as Settings chose. Held
// to the long press on the way, it reads what the focus is on, the
// screen reader's way of reading on demand; with the reader off that
// moment is only the hold going on. The magnifier follows the focus and
// the renderer takes no touch under it, so it does not turn on where no
// key or mouse moves the focus (the OnePlus 6T with no keyboard): there
// it would leave nothing to answer with.
func (c *Core) a11yShortcut(long bool) {
	a := &c.settings.A11y
	if long {
		if a.Reader {
			c.readNow()
		}
		return
	}
	switch a.Shortcut {
	case "":
		switch {
		case c.a11y.magnifying:
			c.magnifierOff("the accessibility shortcut")
			c.showToast(tr.T("Magnification off"))
		case c.noKeyboard():
			c.screenLog("a11y shortcut: the magnifier stays off (no keyboard)")
			c.showToast(tr.T("The magnifier needs a keyboard: it follows the focus, and a touch does nothing under it"))
		case c.shortcutAsks(tr.T("magnification")):
		default:
			c.a11y.magnifying = true
			c.screenLog("a11y shortcut: the magnifier on (%d×)", a.Magnification)
			c.showToast(tr.T("Magnified %d×: the zoom follows the focus", a.Magnification))
		}
	case ui.ShortcutReader:
		if !a.Reader && c.shortcutAsks(tr.T("the screen reader")) {
			return
		}
		c.setReader(!a.Reader)
		c.saveSettings()
		c.screenLog("a11y shortcut: the screen reader %s", onOff(a.Reader))
	case ui.ShortcutInvert:
		if !a.Invert && c.shortcutAsks(tr.T("colour inversion")) {
			return
		}
		a.Invert = !a.Invert
		c.saveSettings()
		c.screenLog("a11y shortcut: colour inversion %s", onOff(a.Invert))
		c.showToast(map[bool]string{true: tr.T("Colour inversion on"), false: tr.T("Colour inversion off")}[a.Invert])
	}
}

// shortcutAsks asks, the first time the shortcut would turn its feature
// on, whether it should (Android's accessibility shortcut dialog): yes
// turns it on, no (Esc too) turns the shortcut off, and either answer is
// kept; so is a shortcut chosen in Settings, which also undoes a no.
// true: the question is up (or was already).
func (c *Core) shortcutAsks(feature string) bool {
	if c.settings.A11y.ShortcutAsked {
		return false
	}
	if c.a11y.asking != nil {
		return true
	}
	answered := func(yes bool) {
		c.a11y.asking = nil
		a := &c.settings.A11y
		a.ShortcutAsked = true
		if !yes {
			a.Shortcut = ui.ShortcutOff
		}
		c.saveSettings()
		c.screenLog("a11y shortcut: asked the first time, %s", map[bool]string{true: "yes", false: "no: the shortcut off"}[yes])
		if yes {
			c.a11yShortcut(false)
		} else {
			c.showToast(tr.T("The accessibility shortcut is off: Settings › Accessibility › Accessibility shortcut turns it on again"))
		}
	}
	c.a11y.asking = &confirmOverlay{
		text: tr.T("Turn on %s with the accessibility shortcut? Both volume keys held for 3 seconds turn it on and off from now on; Settings › Accessibility › Accessibility shortcut changes it.", feature),
		yes:  tr.T("Turn on"), no: tr.T("Don't turn on"),
		onYes: func() { answered(true) }, onNo: func() { answered(false) },
	}
	c.pushOverlay(c.a11y.asking)
	return true
}

// keyFeedback answers a key press with a click, a short vibration or both
// (Settings › Accessibility › Key feedback). The click is a notification
// sound: silent mode keeps it quiet.
func (c *Core) keyFeedback() {
	fb := c.settings.A11y.KeyFeedback
	if (fb == ui.FeedbackSound || fb == ui.FeedbackBoth) && !c.silentSound(audio.Notify) {
		c.a11y.clicks++
		if c.audioUp {
			go func() {
				_ = c.audioRPC(svc.AudioPlay, map[string]string{"app": "system", "name": "click", "category": audio.Notify, "source": "tone:click"}, nil)
			}()
		}
	}
	if fb == ui.FeedbackVibrate || fb == ui.FeedbackBoth {
		c.buzz(keyBuzz)
	}
}
