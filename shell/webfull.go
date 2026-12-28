package shell

import "github.com/kario-os/kario/ui"

// A page's element shown full screen (a video: the browser's full screen
// key, the page's own requestFullscreen) has the whole panel: while the
// view says fullscreen, phone-webview makes it the panel's size
// (webAskSize), and once its surface is, the frame shows that page alone,
// with no status bar, title or soft keys (Frame.Fullscreen, renderers with
// "fullscreen"). Whatever of the Shell's comes over it (a menu, a dialog,
// an incoming call, the keypad lock) has the frame as ever, the page
// fitted into the body under it; the standby screen and other apps are
// frames of their own. Leaving full screen gives the view the body's size
// again.

// webFullSize is a page's surface shown full screen: the whole panel, in
// physical pixels.
func (c *Core) webFullSize() (int, int) {
	return c.screenDev.Width, c.screenDev.Height
}

// webAskSize has phone-webview make wv's view the panel's size as its page
// shows an element full screen, where it takes size and the renderer draws
// a page alone, and the body's again as it no longer does. The surface of
// the new size replaces the view's (webMessage's surface).
func (c *Core) webAskSize(wv *webView) {
	full := wv.fullscreen && wv.proc.resize && c.renderer != nil && c.renderer.Has("fullscreen")
	if full == wv.full {
		return
	}
	w, h, _ := c.webSize()
	if full {
		w, h = c.webFullSize()
	}
	if !webSizeOK(w, h, wv.scale) {
		return
	}
	wv.full, wv.sizeW, wv.sizeH = full, w, h
	wv.send(map[string]any{"t": "size", "w": w, "h": h, "scale": wv.scale})
	c.log.Printf("web view %s: made %dx%d for %s", wv.key, w, h, map[bool]string{true: "its full screen", false: "the body"}[full])
}

// webFull is the body node of page v of app a whose page the frame shows
// alone on the whole panel, -1 for none: a web node of the page in front
// whose view is the panel's size for its page's full screen, with nothing
// of the Shell's over it.
func (c *Core) webFull(a *App, v *View) int {
	if c.renderer == nil || !c.renderer.Has("fullscreen") || a != c.current() || v != a.top() || len(c.overlays) > 0 ||
		c.keylock || c.BootProgress() >= 0 || c.factory != nil {
		return -1
	}
	w, h := c.webFullSize()
	for i := range v.S.Body {
		n := &v.S.Body[i]
		if n.Kind != ui.KindWeb {
			continue
		}
		if wv := c.webviews[webKey(a, v, n)]; wv != nil && wv.fullscreen && wv.full && wv.file != nil && wv.w == w && wv.h == h {
			return i
		}
	}
	return -1
}
