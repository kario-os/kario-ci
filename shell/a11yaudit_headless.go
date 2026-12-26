package shell

import "github.com/kario-os/kario/ui"

// a11yScreen is which screen the audit last looked at: the overlay in
// front, or the page and the nodes it had (a page an app replaced has
// new ones).
type a11yScreen struct {
	o     overlay
	v     *View
	first *ui.Node
	n     int
}

// a11yCheck audits the screen a step left, when it is another than the
// last: a problem not seen before in the run fails the running case at
// its end, the case still going on (a11yFails).
func (r *Runner) a11yCheck() {
	if r.cur == "(setup)" {
		return
	}
	var at a11yScreen
	if n := len(r.C.overlays); n > 0 {
		at.o = r.C.overlays[n-1]
		if m, ok := at.o.(*menuOverlay); ok {
			at.n = len(m.entries)
		}
	} else if v := r.C.current().top(); v != nil {
		at.v, at.n = v, len(v.S.Body)
		if at.n > 0 {
			at.first = &v.S.Body[0]
		}
	}
	if at == r.a11yAt {
		return
	}
	r.a11yAt = at
	for _, p := range r.C.a11yProblems() {
		if !r.a11ySeen[p] {
			r.a11ySeen[p] = true
			r.a11y = append(r.a11y, p)
		}
	}
}
