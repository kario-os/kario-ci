package shell

import "fmt"

// webSought: ← or → sought the video the page's focus is on (phone-webview's
// seek: the top page's, or a frame's). A player whose controls show at a
// touch alone (bilibili's) shows no time on a phone without a touch screen,
// and the focus's label that has it is the text renderer's alone, so a
// notice says where the video is now and how long it is, each seek's in
// place of the one before at once, as the volume keys' (docs/37 §3: a key's
// result shows at once, and presses held do not queue).
func (c *Core) webSought(wv *webView, at, length float64) {
	if !wv.visible || at < 0 {
		return
	}
	if length > 0 {
		c.videoNotice(tr.T("Video %s / %s", videoClock(at), videoClock(length)))
	} else {
		c.videoNotice(tr.T("Video %s", videoClock(at)))
	}
}

// webPlayed: OK played or paused that video (phone-webview's played), and
// the notice says which, where it is and how long it is. Whether the
// page's own controls show is not known (a page's player is its own, and
// WebKit's controls of a video with them are in a shadow tree no script
// reads, shown or hidden by the pointer), so the notice comes alike on
// every page.
func (c *Core) webPlayed(wv *webView, at, length float64, paused bool) {
	if !wv.visible || at < 0 {
		return
	}
	switch {
	case paused && length > 0:
		c.videoNotice(tr.T("Video paused %s / %s", videoClock(at), videoClock(length)))
	case paused:
		c.videoNotice(tr.T("Video paused %s", videoClock(at)))
	case length > 0:
		c.videoNotice(tr.T("Video playing %s / %s", videoClock(at), videoClock(length)))
	default:
		c.videoNotice(tr.T("Video playing %s", videoClock(at)))
	}
}

// videoNotice shows s, of a page's video, until its time is over or the
// next key but the video's own (←, →, OK): those bring a notice of their
// own in its place, and taking it away at a held one's every repeat would
// make it blink.
func (c *Core) videoNotice(s string) {
	c.showToast(s)
	c.videoSaid = s
}

// videoNoticeKey: k takes away the notice of a page's video, shown or
// waiting behind a held toast, unless it is one of the video's keys.
func (c *Core) videoNoticeKey(k Key) {
	if c.videoSaid == "" || k.tap == nil && (k.Name == KeyLeft || k.Name == KeyRight || k.Name == KeyEnter) {
		return
	}
	if t := c.toast; t != nil && !t.held && t.body == c.videoSaid {
		c.toast = nil
	}
	if c.toastNext == c.videoSaid {
		c.toastNext = ""
	}
	c.videoSaid = ""
}

// videoClock is s seconds as a video's time: m:ss, h:mm:ss from an hour on.
func videoClock(s float64) string {
	t := max(0, int(s))
	if t >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", t/3600, t/60%60, t%60)
	}
	return fmt.Sprintf("%d:%02d", t/60, t%60)
}
