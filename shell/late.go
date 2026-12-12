package shell

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/ui"
)

// The screen answers first (22-developer-api.md §3.1): a page an action
// leads to is pushed when the action comes in, and what a capability says
// fills it in later. A page pushed right after the answer to one of the
// action's requests kept the old page in front for the capability's whole
// wait. The Shell notes each such page: a report, not a check (a fast
// answer costs little; the author decides), in the log and in the
// selftest's PHONE-LATE-PAGES line. Requests that bring up a system dialog
// and actions during which an overlay came up are left out: there the
// person answers, not the capability.

// lateLink: a page that comes this soon after an answer follows from it
// (the SDKs run the callback as the answer arrives).
const lateLink = 500 * time.Millisecond

// lateWatch follows an app's last action until its screen answers: the
// capabilities that answered its requests (caps, in order; the last
// answer when) and the action's start.
type lateWatch struct {
	on             bool
	gen            int
	at, answered   time.Time
	screen, action string
	caps           []string
	// out: the action's requests not answered yet.
	out int
}

// waiting: the action's page may still come from an answer (a request out,
// or one answered just now); the inputs that led to it wait for its frame
// (gui.go's noFrame).
func (w *lateWatch) waiting() bool {
	return w.on && (w.out > 0 || len(w.caps) > 0 && time.Since(w.answered) <= lateLink)
}

// LatePage is a page pushed right after a capability answered, in the same
// action (Cap: those that answered, sorted): N times, the longest Wait
// from the action to the last answer.
type LatePage struct {
	App    string        `json:"app"`
	Screen string        `json:"screen"`
	Action string        `json:"action"`
	Cap    string        `json:"cap"`
	Wait   time.Duration `json:"wait"`
	N      int           `json:"n"`
}

type lateLog struct {
	mu    sync.Mutex
	pages []LatePage
	// overlay: when the last overlay came up.
	overlay time.Time
}

// watchLate starts following action m sent to a.
func (c *Core) watchLate(a *App, m ui.Msg) {
	if a.system || !a.running || !a.ready {
		return
	}
	a.late = lateWatch{on: true, gen: a.late.gen + 1, at: time.Now(), screen: m.ScreenID, action: m.Action}
}

// lateReq notes a request of a's: the watch's generation when it belongs
// to the action followed, 0 if not. A system dialog ends the watch.
func (c *Core) lateReq(a *App, dialog bool) int {
	if !a.late.on {
		return 0
	}
	if dialog {
		a.late = lateWatch{gen: a.late.gen}
		return 0
	}
	a.late.out++
	return a.late.gen
}

// lateAnswer: the request of watch gen asking cap was answered.
func (c *Core) lateAnswer(a *App, gen int, cap string) {
	if gen == 0 || !a.late.on || a.late.gen != gen {
		return
	}
	if !slices.Contains(a.late.caps, cap) {
		a.late.caps = append(a.late.caps, cap)
	}
	a.late.answered = time.Now()
	a.late.out = max(0, a.late.out-1)
}

// pageSeen: the screen answered (any page message ends the watch); a page
// pushed right after an answer is noted.
func (c *Core) pageSeen(a *App, m ui.Msg) {
	w := &a.late
	if !w.on {
		return
	}
	switch m.T {
	case ui.MsgPush, ui.MsgReplace, ui.MsgReset:
		if len(w.caps) > 0 && time.Since(w.answered) <= lateLink && !c.late.overlay.After(w.at) {
			c.late.note(c, a, w)
		}
	case ui.MsgUpdate, ui.MsgPop, ui.MsgToast:
	default:
		return
	}
	*w = lateWatch{gen: w.gen}
}

func (l *lateLog) note(c *Core, a *App, w *lateWatch) {
	wait, caps := w.answered.Sub(w.at), strings.Join(slices.Sorted(slices.Values(w.caps)), ", ")
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range l.pages {
		p := &l.pages[i]
		if p.App == a.M.ID && p.Screen == w.screen && p.Action == w.action && p.Cap == caps {
			p.N++
			p.Wait = max(p.Wait, wait)
			return
		}
	}
	l.pages = append(l.pages, LatePage{App: a.M.ID, Screen: w.screen, Action: w.action, Cap: caps, Wait: wait, N: 1})
	c.log.Printf("%s: a page came %s after action %s on %s, once %s answered; push it when the action comes in (22-developer-api.md §3.1)",
		a.M.ID, time.Since(w.at).Round(time.Millisecond), w.action, w.screen, caps)
}

// LatePages are the pages pushed right after a capability answer so far.
func (c *Core) LatePages() []LatePage {
	c.late.mu.Lock()
	defer c.late.mu.Unlock()
	return slices.Clone(c.late.pages)
}

// LateReport sums pages (from one run or several) up in a line, the
// longest waits first.
func LateReport(pages []LatePage) string {
	var all []LatePage
	n := 0
	for _, p := range pages {
		n += p.N
		i := slices.IndexFunc(all, func(q LatePage) bool {
			return q.App == p.App && q.Screen == p.Screen && q.Action == p.Action && q.Cap == p.Cap
		})
		if i < 0 {
			all = append(all, p)
			continue
		}
		all[i].N += p.N
		all[i].Wait = max(all[i].Wait, p.Wait)
	}
	if n == 0 {
		return "none"
	}
	slices.SortStableFunc(all, func(a, b LatePage) int { return cmp.Compare(b.Wait, a.Wait) })
	parts := make([]string, len(all))
	for i, p := range all {
		parts[i] = fmt.Sprintf("%s %s:%s after %s (%s", p.App, p.Screen, p.Action, p.Cap, p.Wait.Round(time.Millisecond))
		if p.N > 1 {
			parts[i] += fmt.Sprintf(", %d times", p.N)
		}
		parts[i] += ")"
	}
	return fmt.Sprintf("%d pages pushed after a capability answered, in the same action: %s", n, strings.Join(parts, "; "))
}
