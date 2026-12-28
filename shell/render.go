package shell

import (
	"encoding/base64"
	"fmt"
	"hash/fnv"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"time"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

var (
	colBG      = cv.RGB{18, 18, 24}
	colFG      = cv.RGB{222, 222, 228}
	colDim     = cv.RGB{130, 132, 145}
	colAccent  = cv.RGB{95, 170, 255}
	colOK      = cv.RGB{100, 205, 125}
	colWarn    = cv.RGB{240, 175, 70}
	colDanger  = cv.RGB{240, 95, 95}
	colFocus   = cv.RGB{44, 62, 96}
	colStatus  = cv.RGB{8, 8, 12}
	colTitle   = cv.RGB{38, 42, 58}
	colSoft    = cv.RGB{28, 29, 38}
	colBubIn   = cv.RGB{52, 54, 64}
	colBubOut  = cv.RGB{38, 92, 58}
	colMenu    = cv.RGB{34, 37, 50}
	colMenuSel = cv.RGB{66, 98, 160}
	colTrusted = cv.RGB{232, 192, 80}
	colTrustBG = cv.RGB{26, 22, 12}

	stBase = cv.Style{FG: colFG, BG: colBG}
)

// textThemes are the text renderer's colours for Settings › Theme (themes).
var textThemes = map[string]struct{ bg, fg, dim, accent, focus, status, title, soft, menu, menuSel cv.RGB }{
	"":      {cv.RGB{18, 18, 24}, cv.RGB{222, 222, 228}, cv.RGB{130, 132, 145}, cv.RGB{95, 170, 255}, cv.RGB{44, 62, 96}, cv.RGB{8, 8, 12}, cv.RGB{38, 42, 58}, cv.RGB{28, 29, 38}, cv.RGB{34, 37, 50}, cv.RGB{66, 98, 160}},
	"light": {cv.RGB{244, 245, 247}, cv.RGB{29, 33, 41}, cv.RGB{107, 114, 128}, cv.RGB{31, 111, 235}, cv.RGB{214, 230, 255}, cv.RGB{228, 230, 235}, cv.RGB{255, 255, 255}, cv.RGB{233, 235, 239}, cv.RGB{255, 255, 255}, cv.RGB{190, 214, 255}},
	"retro": {cv.RGB{180, 198, 156}, cv.RGB{28, 40, 20}, cv.RGB{76, 92, 60}, cv.RGB{36, 56, 24}, cv.RGB{146, 168, 118}, cv.RGB{162, 182, 136}, cv.RGB{168, 187, 142}, cv.RGB{162, 182, 136}, cv.RGB{169, 188, 144}, cv.RGB{138, 158, 112}},
	"amber": {cv.RGB{21, 18, 12}, cv.RGB{243, 230, 200}, cv.RGB{168, 154, 124}, cv.RGB{255, 176, 0}, cv.RGB{62, 48, 18}, cv.RGB{12, 10, 6}, cv.RGB{36, 30, 19}, cv.RGB{28, 24, 16}, cv.RGB{34, 29, 20}, cv.RGB{110, 80, 20}},
	"oled":  {cv.RGB{0, 0, 0}, cv.RGB{230, 230, 234}, cv.RGB{138, 141, 153}, cv.RGB{76, 163, 255}, cv.RGB{31, 51, 82}, cv.RGB{0, 0, 0}, cv.RGB{0, 0, 0}, cv.RGB{0, 0, 0}, cv.RGB{22, 24, 32}, cv.RGB{66, 98, 160}},
	"terminal": {cv.RGB{5, 10, 5}, cv.RGB{74, 246, 38}, cv.RGB{47, 168, 63}, cv.RGB{93, 242, 214}, cv.RGB{18, 61, 26}, cv.RGB{0, 0, 0}, cv.RGB{8, 18, 8}, cv.RGB{0, 0, 0}, cv.RGB{11, 23, 11},
		cv.RGB{30, 92, 38}},
}

// applyTheme switches the text renderer's colours (the pixel renderers get
// the theme's name in each frame); contrast (Settings › Accessibility ›
// High-contrast text) makes all its text the black or white farthest from
// the background.
func applyTheme(name string, contrast bool) {
	t, ok := textThemes[name]
	if !ok {
		t = textThemes[""]
	}
	colBG, colFG, colDim, colAccent, colFocus = t.bg, t.fg, t.dim, t.accent, t.focus
	colStatus, colTitle, colSoft, colMenu, colMenuSel = t.status, t.title, t.soft, t.menu, t.menuSel
	if contrast {
		colFG = cv.RGB{R: 255, G: 255, B: 255}
		if int(t.bg.R)*299+int(t.bg.G)*587+int(t.bg.B)*114 > 128000 {
			colFG = cv.RGB{}
		}
		colDim = colFG
	}
	stBase = cv.Style{FG: colFG, BG: colBG, Bold: textBold}
}

// textBold: Settings › Accessibility › Bold text, in the text renderer too.
var textBold bool

func st(fg, bg cv.RGB) cv.Style { return cv.Style{FG: fg, BG: bg, Bold: textBold} }

func bold(s cv.Style) cv.Style { s.Bold = true; return s }

// Render draws the device screen. It also reconciles media subscriptions:
// only surfaces actually on screen receive frames.
func (c *Core) Render() *cv.Canvas {
	can := cv.New(c.cfg.W, c.cfg.H, stBase)
	c.render(can)
	return can
}

// Capture is Render as a snapshot keeps it: of a secure page
// (ui.Screen.Secure) only the status bar, the rest secure cells. The
// selftest's waits read Render, as the person reads the screen.
func (c *Core) Capture() *cv.Canvas {
	can := c.Render()
	if v := c.current().top(); v != nil && v.S.Secure && c.BootProgress() < 0 {
		can.Mask(0, 1, can.W, can.H-1)
	}
	return can
}

// Layout is Render for a pixel renderer, which draws from frames: the text
// layout their scroll comes from and the subscriptions. It draws on can
// unless can is nil or not the screen's size, and returns the canvas drawn
// on, for the next (the device mode's loop does it for every frame).
func (c *Core) Layout(can *cv.Canvas) *cv.Canvas {
	if can == nil || can.W != c.cfg.W || can.H != c.cfg.H {
		can = cv.New(c.cfg.W, c.cfg.H, stBase)
	} else {
		can.Clear(stBase)
	}
	c.render(can)
	return can
}

func (c *Core) render(can *cv.Canvas) {
	W, H := c.cfg.W, c.cfg.H
	c.want = map[string]bool{}
	if p := c.BootProgress(); p >= 0 {
		c.drawBoot(can, p)
		c.reconcileSubs()
		return
	}
	a := c.current()
	v := a.top()
	title := a.M.Name
	if v != nil {
		title = v.S.Title
	}
	c.drawStatus(can)
	can.Fill(0, 1, W, 1, st(colFG, colTitle))
	tw := W - 2
	if v != nil && v.S.Busy {
		// Where the pixel renderer turns its spinner.
		const busy = "…"
		tw -= cv.StringWidth(busy) + 1
		can.Text(W-1-cv.StringWidth(busy), 1, busy, st(colFG, colTitle), cv.StringWidth(busy))
	}
	can.Text(1, 1, cv.Truncate(title, tw), bold(st(colFG, colTitle)), tw)
	// The candidate bar takes rows from the body so the input stays visible.
	imeRows := 0
	if _, n := c.imeTarget(); n != nil && c.ime.Active() {
		imeRows = len(c.ime.Rows())
	}
	if v == nil {
		msg := tr.T("Starting “%s”…", a.M.Name)
		can.Text((W-cv.StringWidth(msg))/2, H/2, msg, st(colDim, colBG), W)
	} else {
		c.drawView(can, v, 2, H-3-imeRows)
	}
	c.drawSoftkeys(can, a, v)
	c.drawIME(can)
	if c.toast != nil {
		w := min(W-2, cv.StringWidth(c.toast.body)+2)
		x, y := (W-w)/2, H-3-imeRows
		can.Fill(x, y, w, 1, st(colBG, colFG))
		can.Text(x+1, y, cv.Truncate(c.toast.body, w-2), st(colBG, colFG), w-2)
	}
	if b := c.bannerUp(); b != nil {
		can.Fill(0, 1, W, 2, st(colFG, cv.RGB{30, 60, 100}))
		can.Text(1, 1, cv.Truncate(b.title, W-2), bold(st(colFG, cv.RGB{30, 60, 100})), W-2)
		can.Text(1, 2, cv.Truncate(b.body, W-2), st(colFG, cv.RGB{30, 60, 100}), W-2)
	}
	for _, o := range c.overlays {
		o.render(c, can)
	}
	if c.factory != nil {
		c.renderFactory(can)
	}
	c.readScreen()
	c.aloudFollow()
	c.reconcileSubs()
	c.reconcileVideos()
	c.viewSeen()
	c.lockDrawn()
}

// The order the status bar's marks give way on a full bar, first to go
// first, as phone-paint's (paint.rs GIVE_WAY); stays is the rank of the
// marks that never do: the input method, the torch lit, the location in
// use, Wi-Fi, the network and the battery.
const (
	giveSpeed = iota
	giveVoLTE
	giveLocked
	givePercent
	giveHotspot
	giveVPN
	giveSound
	stays
)

// statusMidX is where the text status bar's middle starts, after the
// clock.
const statusMidX = 8

// widestSpeed is the widest network speed speedText writes: the bar keeps
// its room, so the marks do not come and go as the speed changes.
const widestSpeed = "999K/s"

// statusRight is the text status bar's marks and its middle, cut to the
// room left if it had to be: the marks give way in their order until the
// middle fits between the clock and them (with nothing in the middle,
// until they clear the clock).
func (c *Core) statusRight(W int, mid string) (right, shown string) {
	fits := func(right string) bool {
		start := W - 1 - cv.StringWidth(right)
		if mid == "" {
			return start >= statusMidX-1
		}
		return statusMidX+cv.StringWidth(mid)+1 <= start
	}
	for given := 0; given < stays; given++ {
		if right := c.statusMarks(given); fits(right) {
			return right, mid
		}
	}
	right = c.statusMarks(stays)
	if room := W - 1 - cv.StringWidth(right) - 1 - statusMidX; mid != "" && room > 1 {
		return right, cv.Truncate(mid, room)
	}
	return right, ""
}

// statusMarks are the text status bar's marks right of the middle,
// without the first given of the order of giving way.
func (c *Core) statusMarks(given int) string {
	var marks []string
	add := func(rank int, m string) {
		if m != "" && rank >= given {
			marks = append(marks, m)
		}
	}
	add(stays, c.inputMode())
	if sp := c.speedText(); sp != "" {
		add(giveSpeed, fmt.Sprintf("%*s", cv.StringWidth(widestSpeed), sp))
	}
	if c.keylock {
		add(giveLocked, "🔒")
	}
	if c.torch.on {
		add(stays, torchMark)
	}
	if c.storageMark() != "" {
		add(stays, storageFullMark)
	}
	if c.locating() {
		add(stays, "📍")
	}
	add(giveSound, soundMarks[c.soundMode()])
	if c.hotspot.on {
		add(giveHotspot, hotspotMark)
	}
	if c.vpnUp() {
		add(giveVPN, "VPN")
	}
	add(stays, c.wifiMark())
	if given <= giveVoLTE {
		add(stays, c.telRight())
	} else {
		add(stays, c.telBars())
	}
	if c.saverMarked() {
		add(stays, saverMark)
	}
	add(stays, c.batteryMark(!c.settings.HidePercent && given <= givePercent))
	return strings.Join(marks, " ")
}

func (c *Core) drawStatus(can *cv.Canvas) {
	W := c.cfg.W
	s := st(cv.RGB{170, 172, 182}, colStatus)
	can.Fill(0, 0, W, 1, s)
	can.Text(1, 0, c.clockText(c.shownNow()), s, 5)
	mid, kind := c.statusMid()
	right, mid := c.statusRight(W, mid)
	can.Text(W-1-cv.StringWidth(right), 0, right, s, W)
	if mid != "" {
		col := colOK
		switch kind {
		case "secure":
			col = colTrusted
		case "location", "factory", "clock":
			col = colWarn
		}
		can.Text(statusMidX, 0, mid, bold(st(col, colStatus)), cv.StringWidth(mid))
	}
}

func clock(d time.Duration) string {
	s := int(d.Seconds())
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}

// MinTextW and MinTextH are the smallest screen the text UI draws
// (phone-shell's --size).
const MinTextW, MinTextH = 36, 20

func (c *Core) drawSoftkeys(can *cv.Canvas, a *App, v *View) {
	W, y := c.cfg.W, c.cfg.H-1
	s := st(cv.RGB{200, 202, 212}, colSoft)
	can.Fill(0, y, W, 1, s)
	locked := c.keylock && !c.anyCall()
	center, right := "", ""
	switch {
	case locked:
		center, right = softKeyed("", c.lockSoftRight())
	case v != nil:
		center, right = softKeyed(c.softLabels(v))
	}
	for i, k := range softRow(W, softLeft(tr, locked), center, right) {
		ks := s
		if i == 1 {
			ks = bold(s)
		}
		can.Text(k.x, y, k.text, ks, cv.StringWidth(k.text))
	}
}

// softLeft is the text UI's left soft key in tr's language: Tab opens
// the options, or unlocks the keys while they are locked.
func softLeft(tr *i18n.Catalog, locked bool) string {
	if locked {
		return tr.T("Tab Unlock")
	}
	return tr.T("Tab Options")
}

// softKeyed are the centre and right soft keys' labels as the text UI
// shows them, after the key that presses each.
func softKeyed(center, right string) (string, string) {
	if center != "" {
		center = "⏎" + center
	}
	if right != "" {
		right = "F2" + right
	}
	return center, right
}

// softKey is a soft key's text on the text UI's bottom row and the
// column it starts at.
type softKey struct {
	x    int
	text string
}

// softRow lays the soft keys out on a row w cells wide: the left one at
// the left, whole; the centre one in the middle and the right one at the
// right edge, both whole while they fit in what the left leaves, else
// sharing it, each with at least half, cut with "…".
func softRow(w int, left, center, right string) [3]softKey {
	end := w - 1
	left = softCut(left, end-1)
	from := 1 + cv.StringWidth(left) + 1
	cw, rw := cv.StringWidth(center), cv.StringWidth(right)
	gap := 0
	if cw > 0 && rw > 0 {
		gap = 1
	}
	if room := max(0, end-from-gap); cw+rw > room {
		rMax := room / 2
		cMax := room - rMax
		switch {
		case cw <= cMax:
			rMax = room - cw
		case rw <= rMax:
			cMax = room - rw
		}
		center, right = softCut(center, cMax), softCut(right, rMax)
		cw, rw = cv.StringWidth(center), cv.StringWidth(right)
	}
	rx, limit := end-rw, end
	if rw > 0 {
		limit = rx - gap
	}
	return [3]softKey{{1, left}, {max(from, min((w-cw)/2, limit-cw)), center}, {rx, right}}
}

// softCut is s cut with "…" to at most w cells, nothing when w is not
// even one.
func softCut(s string, w int) string {
	if w < 1 {
		return ""
	}
	return cv.Truncate(s, w)
}

// softHint is the bottom row of a system screen with keys of its own:
// a line saying what they do, in place of the soft keys.
func softHint(can *cv.Canvas, hint string) {
	s := st(colFG, colSoft)
	can.Fill(0, can.H-1, can.W, 1, s)
	can.Text(1, can.H-1, softCut(hint, can.W-2), s, can.W-2)
}

// block is what drawView drew of body nodes idx to idx+n-1 (a grid's row:
// its tiles), h rows of can; key: a row of keys with only a label.
type block struct {
	idx, n, h  int
	can        *cv.Canvas
	key, focus bool
}

// nodeCanvases are canvases drawView drew nodes on and is done with: it
// draws every node of the screen, those out of view too, every frame.
var nodeCanvases sync.Pool

// nodeCanvas is a blank w × h canvas to draw a node on (one drawView
// returns).
func nodeCanvas(w, h int) *cv.Canvas {
	old, _ := nodeCanvases.Get().(*cv.Canvas)
	return cv.Reuse(old, w, h, stBase)
}

func (c *Core) drawView(can *cv.Canvas, v *View, top, bodyH int) {
	W := c.cfg.W
	blocks := make([]block, 0, len(v.S.Body))
	total := 0
	if v.bodyH = bodyH; v.geom == nil {
		v.geom = map[int][2]int{}
	} else {
		clear(v.geom)
	}
	for i := 0; i < len(v.S.Body); i++ {
		n := &v.S.Body[i]
		if cols := v.S.Columns; cols > 1 && isTile(n) {
			_, end := tileRun(v.S.Body, i)
			for r := i; r < end; r += cols {
				var row []*ui.Node
				key, focus := true, false
				for k := r; k < min(end, r+cols); k++ {
					t := &v.S.Body[k]
					row = append(row, t)
					key, focus = key && t.Icon == "" && t.Subtitle == "", focus || t.ID == v.focus
				}
				b := c.drawTileRow(row, v.focus, W, cols)
				blocks = append(blocks, block{idx: r, n: len(row), h: b.H, can: b, key: key, focus: focus})
				total += b.H
			}
			i = end - 1
			continue
		}
		focused := n.ID != "" && n.ID == v.focus && n.Focusable()
		b := c.drawNode(n, v, W, focused)
		if b == nil {
			continue
		}
		blocks = append(blocks, block{idx: i, n: 1, h: b.H, can: b, focus: focused})
		total += b.H
	}
	// A page laid out at the bottom keeps what is above its keys on the
	// screen (the calculator's sum and result): where it does not fit, its
	// keys go without the blank line under each row.
	if v.S.Layout == ui.LayoutBottom && total > bodyH {
		for i := range blocks {
			if blocks[i].key && blocks[i].h > 1 {
				total -= blocks[i].h - 1
				blocks[i].h = 1
			}
		}
	}
	focusTop, focusBot, at := -1, -1, 0
	for _, b := range blocks {
		for k := b.idx; k < b.idx+b.n; k++ {
			v.geom[k] = [2]int{at, b.h}
		}
		if b.focus {
			focusTop, focusBot = at, at+b.h
		}
		at += b.h
	}
	v.keepText()
	maxScroll := max(0, total-bodyH)
	if v.stick {
		v.scroll = maxScroll
	}
	if v.ensure && focusTop >= 0 {
		if focusTop < v.scroll {
			v.scroll = focusTop
		}
		if focusBot > v.scroll+bodyH {
			v.scroll = min(focusTop, focusBot-bodyH)
		}
		v.ensure = false
	}
	v.scroll = max(0, min(v.scroll, maxScroll))
	y := -v.scroll + layoutLead(v.S.Layout, bodyH-total)
	var row *cv.Canvas
	for _, b := range blocks {
		if y+b.h > 0 && y < bodyH {
			sub := b.can
			clipTop := max(0, -y)
			rows := min(b.h-clipTop, bodyH-max(y, 0))
			for r := 0; r < rows; r++ {
				if row == nil {
					row = nodeCanvas(W, 1)
				} else {
					row.Clear(stBase)
				}
				row.Blit(0, -(clipTop + r), sub)
				can.Blit(0, top+max(y, 0)+r, row)
			}
		}
		y += b.h
	}
	if total > bodyH {
		scrollBar(can, W-1, top, bodyH, v.scroll, maxScroll)
	}
	if row != nil {
		nodeCanvases.Put(row)
	}
	for _, b := range blocks {
		nodeCanvases.Put(b.can)
	}
}

// scrollBar says there is more above or below: the track in column x over
// rows top to top+h-1, the thumb where scroll is of maxScroll.
func scrollBar(can *cv.Canvas, x, top, h, scroll, maxScroll int) {
	scrollBarOn(can, x, top, h, scroll, maxScroll, colBG)
}

// scrollBarOn is scrollBar on background bg (a system dialog's).
func scrollBarOn(can *cv.Canvas, x, top, h, scroll, maxScroll int, bg cv.RGB) {
	pos := int(float64(scroll) / float64(maxScroll) * float64(h-1))
	for r := 0; r < h; r++ {
		ch, col := "│", colTitle
		if r == pos {
			ch, col = "┃", colDim
		}
		can.Text(x, top+r, ch, st(col, bg), 1)
	}
}

func styleFor(name string) cv.Style {
	switch name {
	case ui.StyleDim:
		return st(colDim, colBG)
	case ui.StyleAccent:
		return st(colAccent, colBG)
	case ui.StyleTitle, ui.StyleBig, ui.StyleDisplay:
		return bold(stBase)
	case ui.StyleOK:
		return st(colOK, colBG)
	case ui.StyleWarn:
		return st(colWarn, colBG)
	}
	return stBase
}

func (c *Core) drawNode(n *ui.Node, v *View, W int, focused bool) *cv.Canvas {
	inner := W - 2
	switch n.Kind {
	case ui.KindSection:
		b := nodeCanvas(W, 1)
		t := "─ " + n.Text + " "
		if n.Text == "" {
			t = ""
		}
		b.Text(1, 0, t+strings.Repeat("─", max(0, inner-cv.StringWidth(t))), st(colDim, colBG), inner)
		return b
	case ui.KindText:
		lines := cv.Wrap(n.Text, inner)
		b := nodeCanvas(W, len(lines))
		s := styleFor(n.Style)
		for i, l := range lines {
			x := 1
			if n.Style == ui.StyleBig || n.Style == ui.StyleDisplay {
				x = (W - cv.StringWidth(l)) / 2
			}
			b.Text(x, i, l, s, inner)
		}
		return b
	case ui.KindItem:
		if n.Style == ui.StyleBubbleIn || n.Style == ui.StyleBubbleOut {
			return c.drawBubble(n, W, focused)
		}
		return c.drawItem(n, W, focused)
	case ui.KindInput:
		b := nodeCanvas(W, 2)
		b.Text(0, 0, strings.Repeat("─", W), st(colTitle, colBG), W)
		bg := colBG
		if focused {
			bg = colFocus
		}
		b.Fill(0, 1, W, 1, st(colFG, bg))
		val, at := shownText(n, c.inputText(v, n))
		b.Text(1, 1, "›", st(colAccent, bg), 1)
		pre := ""
		if focused && !n.Secret && c.imeComposing(v, n) {
			pre = c.ime.Preedit()
		}
		if val == "" && !focused {
			b.Text(3, 1, cv.Truncate(n.Placeholder, inner-2), st(colDim, bg), inner-2)
		} else {
			// The caret (and what is being composed there) stays in view.
			rs := []rune(val)
			caret, from, to := len(rs), 0, 0
			if focused {
				e := v.edit(n.ID)
				caret = at(e.caret)
				from, to, _ = e.selection()
				from, to = at(from), at(to)
			}
			start := 0
			for start < caret && cv.StringWidth(string(rs[start:caret]))+cv.StringWidth(pre) > inner-3 {
				start++
			}
			x, end := 3, 3+inner-2
			put := func(s string, sty cv.Style) {
				if x < end {
					x += b.Text(x, 1, s, sty, end-x)
				}
			}
			ps := st(colAccent, bg)
			ps.Under = true
			for i := start; i <= len(rs); i++ {
				if i == caret {
					put(pre, ps)
				}
				if i == len(rs) {
					break
				}
				sty := st(colFG, bg)
				switch {
				case i >= from && i < to:
					sty = st(colBG, colAccent)
				case focused && i == caret:
					// A block caret inside the text: the bar would split a
					// word in the screen's text.
					sty = st(colBG, colFG)
				}
				put(string(rs[i]), sty)
			}
			if focused && caret == len(rs) {
				put("▏", st(colAccent, bg))
				if val == "" && pre == "" {
					b.Text(4, 1, cv.Truncate(n.Placeholder, inner-3), st(colDim, bg), inner-3)
				}
			}
		}
		return b
	case ui.KindButton:
		b := nodeCanvas(W, 1)
		label := "[ " + n.Text + " ]"
		s := st(colAccent, colBG)
		if focused {
			s = bold(st(colBG, colAccent))
		}
		b.Text((W-cv.StringWidth(label))/2, 0, label, s, W)
		return b
	case ui.KindImage:
		return c.drawImage(n, W, focused)
	case ui.KindCanvas:
		if n.Canvas == nil {
			return nil
		}
		return c.drawCanvasNode(n, W, focused)
	case ui.KindMedia:
		return c.drawMedia(n, W, focused)
	case ui.KindWeb:
		return c.drawWeb(c.current(), v, n, W, focused)
	case ui.KindDoc:
		return c.drawDoc(v, n, W, focused)
	case ui.KindProgress:
		b := nodeCanvas(W, 1)
		x := 1
		if n.Text != "" {
			x += b.Text(x, 0, n.Text+" ", st(colDim, colBG), inner/2)
		}
		note := ""
		if n.Trailing != "" {
			note = " " + n.Trailing
		}
		bar := max(1, W-1-x-cv.StringWidth(note))
		done := int(math.Round(clampFrac(n.Fraction) * float64(bar)))
		b.Text(x, 0, strings.Repeat("━", done), st(colAccent, colBG), done)
		b.Text(x+done, 0, strings.Repeat("─", bar-done), st(colDim, colBG), bar-done)
		b.Text(x+bar, 0, note, st(colDim, colBG), W-1-x-bar)
		return b
	}
	return nil
}

// The most lines a wrapping item's title takes, and its subtitle (a
// notification's text can be 2000 characters long).
const itemTitleLines, itemSubLines = 3, 6

// atMost is at most n of lines, the last ending in "…" (in w cells) where
// more is left.
func atMost(lines []string, n, w int) []string {
	if len(lines) > n {
		lines = lines[:n]
		lines[n-1] = cv.Truncate(lines[n-1]+"…", w)
	}
	return lines
}

func (c *Core) drawItem(n *ui.Node, W int, focused bool) *cv.Canvas {
	inner := W - 3
	h := 1
	if n.Subtitle != "" || n.Badge != "" {
		h = 2
	}
	imgRows := 0
	var icon *cv.Canvas
	if isContactPhoto(n) {
		icon = c.contactPhotoCanvas(n.Src, 2*h, n.Secure)
	} else if n.Src != "" || n.Thumb != nil {
		imgRows = max(2, n.Rows)
	}
	x := 2
	switch {
	case icon != nil:
		x += icon.W + 1
	case n.Icon != "":
		x += nodeCanvas(2, 1).Text(0, 0, n.Icon, stBase, 2) + 1
	}
	trail := n.Trailing
	if trail == "" && n.Wifi != nil {
		trail = wifiRowBars(n.Wifi)
	}
	end := W - 1
	mark, markCol := "", colDim
	if n.Role == ui.RoleSwitch {
		mark = "[● ]"
		if n.Checked {
			mark, markCol = "[ ●]", colAccent
		}
		end -= cv.StringWidth(mark)
	}
	markX := end
	if mark != "" && trail != "" {
		end--
	}
	tw := cv.StringWidth(trail)
	badge, bw := "", 0
	if n.Badge != "" {
		badge = " " + n.Badge + " "
		bw = cv.StringWidth(badge)
	}
	titles := []string{cv.Truncate(n.Title, end-2-x-tw)}
	var subs []string
	if h == 2 {
		subs = []string{cv.Truncate(n.Subtitle, inner-x-bw)}
	}
	if n.Wrap {
		if l := cv.Wrap(n.Title, end-2-x-tw); len(l) > 0 {
			titles = atMost(l, itemTitleLines, end-2-x-tw)
		}
		if l := cv.Wrap(n.Subtitle, inner-x-bw); len(l) > 0 && n.Subtitle != "" {
			subs = atMost(l, itemSubLines, inner-x-bw)
		}
		h = len(titles) + len(subs)
	}
	b := nodeCanvas(W, h+imgRows)
	bg := colBG
	if focused {
		bg = colFocus
		b.Fill(0, 0, W, h+imgRows, st(colFG, bg))
		for r := 0; r < h+imgRows; r++ {
			b.Text(0, r, "▌", st(colAccent, bg), 1)
		}
	}
	switch {
	case icon != nil:
		b.Blit(2, 0, icon)
	case n.Icon != "":
		b.Text(2, 0, n.Icon, bold(st(colAccent, bg)), 2)
	}
	if mark != "" {
		b.Text(markX, 0, mark, st(markCol, bg), W-1-markX)
	}
	for i, l := range titles {
		b.Text(x, i, l, bold(st(colFG, bg)), end-2-x-tw)
	}
	if trail != "" {
		b.Text(end-tw, 0, trail, st(colDim, bg), tw)
	}
	if badge != "" && len(subs) > 0 {
		b.Text(W-1-bw, len(titles), badge, bold(st(colFG, colDanger)), bw)
	}
	for i, l := range subs {
		b.Text(x, len(titles)+i, l, st(colDim, bg), inner-x-bw)
	}
	if imgRows > 0 {
		img := c.imageCanvas(n.Src, n.Thumb, min(W-x-2, imgRows*4), imgRows, n.Secure)
		b.Blit(x, h, img)
	}
	return b
}

// switchText is a switch's state in words, for renderers that draw no
// switch.
func switchText(on bool) string {
	if on {
		return tr.T("On")
	}
	return tr.T("Off")
}

func (c *Core) drawBubble(n *ui.Node, W int, focused bool) *cv.Canvas {
	out := n.Style == ui.StyleBubbleOut
	maxW := W * 3 / 4
	lines := cv.Wrap(n.Title, maxW-2)
	bw := 0
	for _, l := range lines {
		bw = max(bw, cv.StringWidth(l))
	}
	imgRows := 0
	if n.Src != "" || n.Thumb != nil {
		imgRows = max(2, n.Rows)
		bw = max(bw, min(maxW-2, imgRows*4))
	}
	bw += 2
	h := 1 + len(lines) + imgRows
	b := nodeCanvas(W, h+1)
	bg := colBubIn
	if out {
		bg = colBubOut
	}
	if focused {
		bg = cv.RGB{bg.R + 30, bg.G + 30, bg.B + 40}
	}
	x := 2
	if out {
		x = W - 2 - bw
	}
	meta := n.Subtitle
	mx := x
	if out {
		mx = W - 2 - cv.StringWidth(meta)
	}
	b.Text(mx, 0, meta, st(colDim, colBG), W-2)
	b.Fill(x, 1, bw, len(lines)+imgRows, st(colFG, bg))
	for i, l := range lines {
		b.Text(x+1, 1+i, l, st(colFG, bg), bw-2)
	}
	if imgRows > 0 {
		b.Blit(x+1, 1+len(lines), c.imageCanvas(n.Src, n.Thumb, bw-2, imgRows, n.Secure))
	}
	if focused {
		mark := 0
		if out {
			mark = W - 1
		}
		for r := 1; r < h; r++ {
			b.Text(mark, r, "▌", st(colAccent, colBG), 1)
		}
	}
	return b
}

func (c *Core) drawImage(n *ui.Node, W int, focused bool) *cv.Canvas {
	maxW, rows := W-4, n.Rows
	if isCode(n.Src) {
		// A code leaves only the focus mark's column free on the left.
		maxW, rows = W-2, 0
	}
	img := c.imageCanvasTurned(n.Src, n.Thumb, maxW, rows, n.Turn, n.Secure)
	extra := 0
	if n.Label != "" {
		extra = 1
	}
	b := nodeCanvas(W, img.H+extra)
	b.Blit((W-img.W)/2, 0, img)
	if n.Label != "" {
		b.Text((W-cv.StringWidth(n.Label))/2, img.H, n.Label, st(colDim, colBG), W)
	}
	if focused {
		for r := 0; r < img.H; r++ {
			b.Text(0, r, "▌", st(colAccent, colBG), 1)
		}
	}
	return b
}

// imageCanvas renders system-decoded images: "qr:<text>", "bar:<text>",
// "gen:<seed>" (procedural pictures standing in for photos), photos, and
// an app's pictures ("image:<id>") with thumb in their place until then.
func (c *Core) imageCanvas(src string, thumb *ui.Thumb, maxW, rows int, secure bool) *cv.Canvas {
	return c.imageCanvasTurned(src, thumb, maxW, rows, 0, secure)
}

// imageCanvasTurned is imageCanvas with a photo turned by turn quarter
// turns clockwise (ui.Node's Turn).
func (c *Core) imageCanvasTurned(src string, thumb *ui.Thumb, maxW, rows, turn int, secure bool) *cv.Canvas {
	switch {
	case strings.HasPrefix(src, ui.ImagePrefix):
		if b := c.pictureCanvas(src, nil, maxW, rows, secure); b != nil {
			return b
		}
	case isCode(src):
		if k := codeOf(src); k != nil {
			return k.canvas(maxW, secure)
		}
		return cv.New(1, 1, stBase)
	case strings.HasPrefix(src, ui.ContactPhotoPrefix):
		if b := c.contactPhotoCanvas(src, min(maxW, 2*max(2, rows)), secure); b != nil {
			return b
		}
	case strings.HasPrefix(src, ui.MediaPrefix):
		rows = max(2, rows)
		w := max(4, min(maxW, rows*3))
		f := c.photoImage(src, w, 2*rows, turn, secure, false)
		if f == nil {
			break
		}
		// A photo being decoded is its blurred stand-in (photoStandIn).
		pix, _ := base64.StdEncoding.DecodeString(f.RGB)
		pw, ph := f.W, f.H
		if f.RGB == "" && f.Blur != nil {
			pix, _ = base64.StdEncoding.DecodeString(f.Blur.RGB)
			pw, ph = f.Blur.W, f.Blur.H
		}
		if len(pix) < 3*pw*ph {
			break
		}
		b := cv.New(f.W, (f.H+1)/2, stBase)
		b.Pixels(0, 0, f.W, (f.H+1)/2, func(i, j int) cv.RGB {
			k := (min(j, f.H-1)*ph/f.H*pw + i*pw/f.W) * 3
			return cv.RGB{R: pix[k], G: pix[k+1], B: pix[k+2]}
		}, secure)
		return b
	case strings.HasPrefix(src, "gen:"):
		h := fnv.New32a()
		h.Write([]byte(src))
		seed := float64(h.Sum32()%1000) / 1000
		w := max(4, maxW)
		rows = max(2, rows)
		b := cv.New(w, rows, stBase)
		b.Pixels(0, 0, w, rows, func(i, j int) cv.RGB {
			u, vv := float64(i)/float64(w), float64(j)/float64(2*rows)
			sky := vv < 0.55+0.1*math.Sin(u*6+seed*9)
			if sky {
				return cv.RGB{uint8(80 + 100*seed), uint8(140 + 60*vv), 230}
			}
			sun := math.Hypot(u-0.7-0.2*seed, vv-0.3) < 0.12
			if sun {
				return cv.RGB{250, 220, 90}
			}
			return cv.RGB{uint8(40 + 80*seed), uint8(120 + 60*u), uint8(60 + 40*vv)}
		}, secure)
		return b
	}
	if thumb != nil {
		if b := c.pictureCanvas("", thumb, maxW, rows, secure); b != nil {
			return b
		}
	}
	b := cv.New(max(1, maxW), max(1, rows), st(colDim, colBG))
	b.Text(0, 0, tr.T("[Image]"), st(colDim, colBG), 4)
	return b
}

func (c *Core) drawMedia(n *ui.Node, W int, focused bool) *cv.Canvas {
	rows := max(4, n.Rows)
	w := W - 2
	b := nodeCanvas(W, rows)
	a := c.current()
	stream, pip := n.Stream, n.Pip
	if !c.streamShown(a, stream) {
		stream = ""
	}
	if !c.streamShown(a, pip) {
		pip = ""
	}
	c.blitStream(b, 1, 0, w, rows, stream, n.Secure, tr.T("Connecting…"))
	if pip != "" {
		pw, ph := max(8, w/3), max(3, rows/3)
		c.blitStream(b, 1+w-pw, rows-ph, pw, ph, pip, n.Secure, "…")
	}
	if n.Label != "" {
		lbl := " " + n.Label + " "
		b.Text(2, 0, lbl, bold(st(colFG, cv.RGB{0, 0, 0})), w-2)
	}
	if focused {
		for r := 0; r < rows; r++ {
			b.Text(0, r, "▌", st(colAccent, colBG), 1)
		}
	}
	return b
}

func (c *Core) blitStream(b *cv.Canvas, x, y, w, rows int, stream string, secure bool, waiting string) {
	key := fmt.Sprintf("%s@%dx%d", stream, w, rows*2)
	c.want[key] = true
	sub := c.subs[key]
	var f *media.Frame
	if sub != nil {
		f, _ = sub.Latest()
	}
	if f == nil {
		b.Fill(x, y, w, rows, st(colDim, cv.RGB{10, 10, 14}))
		b.Text(x+max(0, (w-cv.StringWidth(waiting))/2), y+rows/2, waiting, st(colDim, cv.RGB{10, 10, 14}), w)
		return
	}
	b.Pixels(x, y, w, rows, func(i, j int) cv.RGB {
		r, g, bb := f.At(i*f.W/w, j*f.H/(rows*2))
		return cv.RGB{r, g, bb}
	}, secure)
}

func (c *Core) reconcileSubs() {
	sock := filepath.Join(c.cfg.RunDir, svc.MediadFramesSock)
	want := map[string]bool{}
	for _, m := range []map[string]bool{c.want, c.wantGUI} {
		for k := range m {
			want[k] = true
		}
	}
	dmabuf := c.takesDmabufs()
	for key := range want {
		if sk, ok := strings.CutPrefix(key, "surf:"); ok {
			if s, ok := c.surfs[sk]; ok {
				if !s.Ended() && s.Dmabuf == dmabuf {
					continue
				}
				// A renderer that started again may take dmabufs no
				// longer, or now.
				_, n := s.Seq()
				c.Frames += n
				s.Close()
				delete(c.surfs, sk)
			}
			at := strings.LastIndex(sk, "@")
			var w, h int
			fmt.Sscanf(sk[at+1:], "%dx%d", &w, &h)
			s, err := media.SubscribeSurface(sock, sk[:at], w, h, dmabuf, func() { c.postFrame() })
			if err != nil {
				c.log.Printf("surface %s: %v", sk, err)
				continue
			}
			c.surfs[sk] = s
			continue
		}
		if s, ok := c.subs[key]; ok && !s.Ended() {
			continue
		}
		var stream string
		var w, h int
		at := strings.LastIndex(key, "@")
		stream = key[:at]
		fmt.Sscanf(key[at+1:], "%dx%d", &w, &h)
		s, err := media.Subscribe(sock, stream, w, h, func() {
			c.postFrame()
		})
		if err != nil {
			c.log.Printf("subscribe %s: %v", key, err)
			continue
		}
		c.subs[key] = s
	}
	for key, s := range c.subs {
		if !want[key] {
			_, n := s.Latest()
			c.Frames += n
			s.Close()
			delete(c.subs, key)
		}
	}
	for key, s := range c.surfs {
		if !want["surf:"+key] {
			_, n := s.Seq()
			c.Frames += n
			s.Close()
			delete(c.surfs, key)
		}
	}
}

// FramesSeen counts frames delivered to surfaces, including live ones.
func (c *Core) FramesSeen() int {
	n := c.Frames
	for _, s := range c.subs {
		_, k := s.Latest()
		n += k
	}
	for _, s := range c.surfs {
		_, k := s.Seq()
		n += k
	}
	return n
}

// layoutLead is how far down content with that much room to spare starts.
func layoutLead(layout string, spare int) int {
	if spare <= 0 {
		return 0
	}
	switch layout {
	case ui.LayoutCenter:
		return spare * 55 / 100
	case ui.LayoutBottom:
		return spare
	}
	return 0
}
