package shell

import "github.com/kario-os/kario/ui"

// OK held (22-developer-api.md §3): the focused node's or the page's action
// whose key is ui.KeyLongOK runs on a long OK, and a short OK does what OK
// does (the browser's "Open in a new page" on a link, which OK follows). A
// renderer that reads the keys sends OK as it goes down; told that a long
// OK means something on the focus (the keys message's ok_long, which
// GUI.Push keeps in step), it sends OK as it comes up instead, or once held
// as long as a long press, as it does a digit. One that does not know the
// field sends OK at once and never a long one: the action is still in the
// Options menu.

// longOKKey runs the action of a long OK k on the focus, if there is one.
func (c *Core) longOKKey(a *App, v *View, node *ui.Node, k Key) bool {
	if k.Name != KeyEnter || !k.Long || k.tap != nil {
		return false
	}
	act, n := shortcut(v, node, ui.KeyLongOK)
	if act == nil {
		return false
	}
	c.invoke(a, v, n, *act)
	return true
}

// longOK says whether a long OK runs an action now (longOKKey): the
// renderer then waits to see whether OK is held.
func (c *Core) longOK() bool {
	if c.keylock || len(c.overlays) > 0 {
		return false
	}
	a := c.current()
	if a == nil || a.stale {
		return false
	}
	v := a.top()
	if v == nil {
		return false
	}
	act, _ := shortcut(v, v.focused(), ui.KeyLongOK)
	return act != nil
}
