package shell

import (
	"slices"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/ui"
)

// The symbol table (Nokia's "special characters"): * on the 9-key pad,
// Chr / Sym on a keyboard. It is system UI, so the app only ever receives the
// character that was picked.

var asciiSymbols = []string{",", ".", "?", "!", "'", "\"", "-", "_", "(", ")", "@", "/", ":", ";", "&", "#", "*", "+", "=", "%", "$", "<", ">", "~"}

var symbolPages = [][]string{
	// Chinese (full-width) punctuation.
	{"\uff0c", "\u3002", "\uff1f", "\uff01", "\u3001", "\uff1a", "\uff1b", "…", "“", "”", "‘", "’", "\uff08", "\uff09", "\u300a", "\u300b", "\u3010", "\u3011", "—", "\uff5e", "·", "\uffe5", "\uff05", "\uff20"},
	asciiSymbols,
	{"☺", "☹", "♥", "★", "☆", "✓", "✗", "→", "←", "↑", "↓", "♪", "☀", "☁", "☂", "☎", "✉", "✈", "©", "°", "±", "×", "÷", "∞"},
}

// addressPages are the table's in an e-mail or web address: the ASCII
// marks only.
var addressPages = [][]string{asciiSymbols}

// emojiTop are the most used emoji, most used first: the first 96 single
// emoji of Unicode's "Frequency of Emoji Use" (2019, ranked by the median
// over its sources; home.unicode.org/emoji/emoji-frequency/). Those shown
// as text unless asked for as emoji have U+FE0F after them.
var emojiTop = []string{
	"😂", "\u2764\ufe0f", "😍", "🤣", "😊", "🙏", "💕", "😭", "😘", "👍", "😅", "👏",
	"😁", "\u2665\ufe0f", "🔥", "💔", "💖", "💙", "😢", "🤔", "😆", "🙄", "💪", "😉",
	"\u263a\ufe0f", "👌", "🤗", "💜", "😔", "😎", "😇", "🌹", "🤦", "🎉", "\u203c\ufe0f", "💞",
	"\u270c\ufe0f", "✨", "🤷", "😱", "😌", "🌸", "🙌", "😋", "💗", "💚", "😏", "💛",
	"🙂", "💓", "🤩", "😄", "😀", "🖤", "😃", "💯", "🙈", "👇", "🎶", "😒",
	"🤭", "\u2763\ufe0f", "❗", "😜", "💋", "👀", "😪", "😑", "💥", "🙋", "😞", "😩",
	"😡", "🤪", "👊", "\u2600\ufe0f", "😥", "🤤", "👉", "💃", "😳", "✋", "😚", "😝",
	"😴", "🌟", "😬", "🙃", "🍀", "🌷", "😻", "😓", "⭐", "✅", "🌈", "😈",
}

const (
	symCols = 6
	// emojiPage: the emoji on a page of the table; the first holds the
	// recently used (the user dictionary keeps as many).
	emojiPage = 4 * symCols
)

// emojiPages are the table's pages of emoji after its symbols': the
// recently used first, then the most used not among them.
func emojiPages(recent []string) [][]string {
	var list []string
	for _, e := range slices.Concat(recent[:min(len(recent), emojiPage)], emojiTop) {
		if e != "" && !slices.Contains(list, e) {
			list = append(list, e)
		}
	}
	return slices.Collect(slices.Chunk(list, emojiPage))
}

type symOverlay struct {
	v         *View
	id        string
	page, sel int
	// base and variants: a key typed in the table shows its variants (the
	// accented letters, Chinese punctuation; Chr held with the key types
	// them in turn) until Chr / Sym goes back to the pages.
	base     rune
	variants []string
	// address: the field takes an e-mail or web address (addressPages,
	// no Chinese variants).
	address bool
	// emoji: the pages of emoji after symbolPages (none in an address).
	emoji [][]string
}

func (c *Core) openSymbolsIfWanted(v *View, n *ui.Node) {
	if !c.ime.TakeSymbols() {
		return
	}
	o := &symOverlay{v: v, id: n.ID, address: c.addressField(v, n)}
	if !o.address {
		o.emoji = emojiPages(c.ime.Emoji(""))
	}
	c.pushOverlay(o)
}

func (o *symOverlay) pages() [][]string {
	if o.address {
		return addressPages
	}
	return append(slices.Clip(symbolPages), o.emoji...)
}

// onEmoji reports whether the page shown is one of emoji.
func (o *symOverlay) onEmoji() bool {
	return o.variants == nil && !o.address && o.page >= len(symbolPages)
}

func (o *symOverlay) items() []string {
	if o.variants != nil {
		return o.variants
	}
	return o.pages()[o.page]
}

func (o *symOverlay) title() string {
	switch n := len(o.pages()); {
	case o.variants != nil:
		return tr.T("Variants of “%s” · press it again for the next", string(o.base))
	case n == 1:
		return tr.T("Symbols")
	case o.onEmoji():
		return tr.T("Emoji %d/%d · * next page", o.page-len(symbolPages)+1, len(o.emoji))
	default:
		return tr.T("Symbols %d/%d · * next page", o.page+1, n-len(o.emoji))
	}
}

func (o *symOverlay) turn(d int) {
	if o.variants != nil {
		o.variants, o.sel = nil, 0
		return
	}
	pages := o.pages()
	o.page = (o.page + d + len(pages)) % len(pages)
	o.sel = min(o.sel, len(pages[o.page])-1)
}

func (o *symOverlay) key(c *Core, k Key) {
	items := o.items()
	switch k.Name {
	case KeyEsc:
		c.popOverlay(o)
	case KeyLeft:
		o.sel = (o.sel + len(items) - 1) % len(items)
	case KeyRight:
		o.sel = (o.sel + 1) % len(items)
	case KeyUp:
		if o.sel >= symCols {
			o.sel -= symCols
		}
	case KeyDown:
		if o.sel+symCols < len(items) {
			o.sel += symCols
		}
	case KeyFirst:
		o.sel = 0
	case KeyLast:
		o.sel = len(items) - 1
	case KeySym, KeyTab:
		o.turn(1)
	case KeyEnter:
		c.popOverlay(o)
		if o.onEmoji() {
			// After the field has it: imed may take its 2 seconds.
			defer c.ime.Emoji(items[o.sel])
		}
		// A page's field takes it as typed: after the text the page last
		// said it holds, the page given the field's new text.
		if n := o.v.node(o.id); n != nil && n.Kind == ui.KindWeb {
			if wv, ok := c.webField(o.v, n); ok {
				c.webEditKey(o.v, n, wv, Key{Name: KeyRunes, Runes: []rune(items[o.sel]), Literal: true})
			}
			break
		}
		o.v.insertText(o.id, items[o.sel])
	case KeyRunes:
		for _, r := range k.Runes {
			switch {
			case r == '*':
				o.turn(1)
			case r == '#':
				o.turn(-1)
			case o.variants != nil && r == o.base:
				o.sel = (o.sel + 1) % len(o.variants)
			default:
				if vs := ime.Variants(r, c.ime.Mode() == ime.Zh && !o.address); len(vs) > 0 {
					o.base, o.variants, o.sel = r, vs, 0
				}
			}
		}
	}
}

func (o *symOverlay) render(c *Core, can *cv.Canvas) {
	W, H := c.cfg.W, c.cfg.H
	items := o.items()
	rows := (len(items) + symCols - 1) / symCols
	h := rows + 2
	y0 := H - 1 - h
	s := st(colFG, colMenu)
	can.Box(1, y0, W-2, h, st(colDim, colMenu), false)
	can.Text(3, y0, " "+o.title()+" ", bold(s), W-6)
	cell := (W - 6) / symCols
	for i, sym := range items {
		x, y := 3+(i%symCols)*cell, y0+1+i/symCols
		cs := s
		if i == o.sel {
			cs = bold(st(colFG, colMenuSel))
			can.Fill(x, y, cell-1, 1, cs)
		}
		can.Text(x+(cell-1-cv.StringWidth(sym))/2, y, sym, cs, cell-1)
	}
}

func (o *symOverlay) frame(c *Core) *FrameOverlay {
	f := &FrameOverlay{Kind: "symbols", Title: o.title(), Choice: symCols}
	for i, sym := range o.items() {
		f.Items = append(f.Items, FrameMenuItem{Text: sym, Sel: i == o.sel})
	}
	return f
}
