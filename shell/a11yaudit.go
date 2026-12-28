package shell

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// The accessibility audit (19-core-apps.md §1.4): on a screen of the
// system's or of an app that comes with it, everything the focus can be
// on is reached by the keys and said by the screen reader in words. The
// selftest's runner looks at each screen a step leaves (a11yCheck).

// a11yAudited: the system's screens, the apps in the image and the two
// samples there that stand in for a messaging and a payment app; the
// other sample apps, the compatibility suite's probe and what a developer
// installs answer for their own.
func a11yAudited(a *App) bool {
	if a.system {
		return true
	}
	id := a.M.ID
	return strings.HasPrefix(id, "com.phone.") && !slices.Contains(a11yUnaudited, id) || slices.Contains(a11yAuditedSamples, id)
}

var (
	a11yUnaudited      = []string{"com.phone.hellocpp", "com.phone.hellopy", "com.phone.ctsprobe"}
	a11yAuditedSamples = []string{"com.example.chat", "com.example.pay"}
)

// hasWords: the text has a letter or a digit for a speech engine to say
// (a symbol alone, "⌫" or "+", it reads as nothing or as its Unicode
// name).
func hasWords(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
}

// a11yProblems are what the screen in front does wrong by the keys and
// the screen reader: a focusable node without an ID (the keys pass it
// by), two with the same ID (the focus never gets to the second), one the
// reader says without words, a menu entry without words. Each begins with
// the screen's ID.
func (c *Core) a11yProblems() []string {
	if n := len(c.overlays); n > 0 {
		m, ok := c.overlays[n-1].(*menuOverlay)
		if !ok || !a11yAudited(c.current()) {
			return nil
		}
		var out []string
		for _, e := range m.entries {
			if !hasWords(e.label) {
				out = append(out, fmt.Sprintf("%s menu: the entry %q has no words to say", c.ScreenID(), e.label))
			}
		}
		return out
	}
	a := c.current()
	v := a.top()
	if v == nil || !a11yAudited(a) {
		return nil
	}
	screen := a.M.ID + "/" + v.S.ID
	var out []string
	seen := map[string]bool{}
	for i := range v.S.Body {
		n := &v.S.Body[i]
		if !n.Focusable() {
			continue
		}
		what := fmt.Sprintf("%s: node %d (%s %q)", screen, i, n.Kind, n.ID)
		switch {
		case n.ID == "":
			out = append(out, what+" has no ID: the keys never reach it")
			continue
		case seen[n.ID]:
			out = append(out, what+" has the ID of one before it: the focus never reaches it")
		}
		seen[n.ID] = true
		if l := c.speakNode(v, n).label; !hasWords(l) {
			out = append(out, fmt.Sprintf("%s is said without words (label %q)", what, l))
		}
	}
	return out
}
