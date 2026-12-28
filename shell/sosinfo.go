package shell

import (
	"cmp"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/ui"
)

// The lock screen's emergency information (31-lock-and-biometrics.md
// §14): the owner's name, the medical notes and the SOS's emergency
// contacts, for whoever holds the locked phone, without unlocking it. The
// right soft key opens it from the lock screen and from its PIN pad (the
// emergency keypad), as Android's emergency dialer and iOS's Medical ID
// place it. OK or the call key on a contact calls that contact: the one
// call the locked phone places that is not to an emergency number, and
// only from this page; typed on the keypad, any number but an emergency
// one is still refused (§2.2). Settings › Safety and emergency sets them
// (sosSet); they are in settings.json in shell/ (device class), read
// before the first unlock. Of the apps only the system image's (Settings)
// read them, through settings.get.

const (
	maxSOSName    = 40
	maxSOSMedical = 200
)

// sosInfoText is a name or the medical notes as kept: on one line, at
// most max characters.
func sosInfoText(s string, max int) (string, error) {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > max {
		return "", errors.New(tr.T("At most %d characters", max))
	}
	return s, nil
}

// hasSOSInfo: there is something for the page to show.
func (c *Core) hasSOSInfo() bool {
	s := &c.settings
	return s.SOSName != "" || s.SOSMedical != "" || len(s.SOSContacts) > 0
}

// sosInfoOffered: the locked phone's right soft key opens the page now.
func (c *Core) sosInfoOffered() bool {
	_, up := c.topOverlay().(*sosInfoOverlay)
	return c.keylock && !c.anyCall() && !up && c.hasSOSInfo()
}

// lockSoftRight is the locked phone's right soft key's label.
func (c *Core) lockSoftRight() string {
	if !c.sosInfoOffered() {
		return ""
	}
	return tr.T("Emergency")
}

// sosInfoKey opens the page for the right soft key on the locked phone;
// false for any other key, or with nothing to show.
func (c *Core) sosInfoKey(k Key) bool {
	if k.Name != KeyF2 || !c.sosInfoOffered() {
		return false
	}
	c.screenLog("sos: the emergency information opened on the lock screen")
	c.pushOverlay(&sosInfoOverlay{})
	return true
}

type sosInfoOverlay struct {
	sel int
	// note: why the last call could not go out.
	note string
}

func (o *sosInfoOverlay) lines(c *Core) []string {
	s := &c.settings
	var l []string
	if s.SOSName != "" {
		l = append(l, tr.T("Name: %s", s.SOSName))
	}
	if s.SOSMedical != "" {
		l = append(l, tr.T("Medical notes: %s", s.SOSMedical))
	}
	if len(s.SOSContacts) == 0 {
		l = append(l, tr.T("No emergency contact is set."))
	}
	return l
}

// choices: a call for each emergency contact, then Close. The name
// follows the number, so that where a long name does not fit the choice
// (188 pixels on a 240-pixel screen) the end of the name is cut, never the
// number.
func (o *sosInfoOverlay) choices(c *Core) []string {
	var l []string
	for _, x := range c.settings.SOSContacts {
		if name := cmp.Or(c.contactName(x.Number), x.Name); name != "" {
			l = append(l, tr.T("Call %s (%s)", x.Number, name))
		} else {
			l = append(l, tr.T("Call %s", x.Number))
		}
	}
	return append(l, tr.T("Close"))
}

// chosen is the choice selected, among n.
func (o *sosInfoOverlay) chosen(n int) int { return min(o.sel, n-1) }

func (o *sosInfoOverlay) footer(c *Core, keys string) []string {
	if len(c.settings.SOSContacts) == 0 {
		return nil
	}
	if keys == "text" {
		return []string{tr.T("Enter calls the contact chosen · Esc closes")}
	}
	return []string{tr.T("OK calls the contact chosen · Back closes")}
}

func (o *sosInfoOverlay) key(c *Core, k Key) {
	n := len(o.choices(c))
	o.sel = o.chosen(n)
	switch k.Name {
	case KeyLeft, KeyUp:
		o.sel = (o.sel + n - 1) % n
	case KeyRight, KeyDown, KeyTab:
		o.sel = (o.sel + 1) % n
	case KeyEnter, KeyCall:
		if o.sel == n-1 {
			c.popOverlay(o)
			return
		}
		c.sosInfoCall(o, o.sel)
	case KeyEsc:
		c.popOverlay(o)
	}
}

// sosInfoCall calls emergency contact i from the page, the page and the
// PIN pad under it going.
func (c *Core) sosInfoCall(o *sosInfoOverlay, i int) {
	x := c.settings.SOSContacts[i]
	if o.note = c.sosInfoRefusal(); o.note != "" {
		return
	}
	c.popOverlay(o)
	for j := len(c.overlays) - 1; j >= 0; j-- {
		if p, ok := c.overlays[j].(*lockPadOverlay); ok {
			p.digits = ""
			c.popOverlay(p)
		}
	}
	c.screenLog("sos: emergency contact %d called from the lock screen's emergency information", i+1)
	c.systemDial(x.Number, nil)
}

// sosInfoRefusal is why a contact cannot be called now, as the dialer
// would say it; "" when it can.
func (c *Core) sosInfoRefusal() string {
	switch {
	case c.simLocked():
		return telWhyText(tr, ui.TelWhySIMLocked, false)
	case c.settings.Airplane:
		return telWhyText(tr, ui.TelWhyAirplane, false)
	case c.tel != nil && c.tel.Sim == "absent":
		return telWhyText(tr, ui.TelWhyNoSIM, false)
	}
	if why := c.cellBlocked(false); why != "" && c.liveCell() != nil {
		return c.callBlockedHint(why)
	}
	return ""
}

func (o *sosInfoOverlay) frame(c *Core) *FrameOverlay {
	names := o.choices(c)
	return &FrameOverlay{Kind: "confirm", Title: tr.T("Emergency information"), Lines: o.lines(c), Choices: names, Choice: o.chosen(len(names)),
		Note: o.note, NoteBad: o.note != "", Footer: o.footer(c, "pixel")}
}

func (o *sosInfoOverlay) render(c *Core, can *cv.Canvas) {
	W, H := c.cfg.W, c.cfg.H
	bs := st(colFG, colTrustBG)
	can.Box(0, 1, W, H-1, st(colTrusted, colTrustBG), true)
	can.Text(2, 2, "■ "+tr.T("Emergency information"), bold(st(colTrusted, colTrustBG)), W-4)
	var rows []bodyRow
	for _, l := range o.lines(c) {
		for _, w := range cv.Wrap(l, W-6) {
			rows = append(rows, bodyRow{3, W - 6, w, bs})
		}
	}
	if o.note != "" {
		rows = append(rows, bodyRow{})
		for _, w := range cv.Wrap(o.note, W-6) {
			rows = append(rows, bodyRow{3, W - 6, w, bold(st(colDanger, colTrustBG))})
		}
	}
	names := o.choices(c)
	var foot []string
	for _, f := range o.footer(c, "text") {
		foot = append(foot, cv.Wrap(f, W-6)...)
	}
	y := c.dialogBody(can, o, rows, 4, H-9-len(names)-len(foot)) + 1
	for i, name := range names {
		sty := st(colFG, colMenu)
		if i == o.chosen(len(names)) {
			sty = bold(st(colBG, colOK))
		}
		label := " " + cv.Truncate(name, W-8) + " "
		can.Text(3, y+i, label, sty, cv.StringWidth(label))
	}
	for i, f := range foot {
		can.Text(3, H-2-len(foot)+i, f, st(colDim, colTrustBG), W-6)
	}
}
