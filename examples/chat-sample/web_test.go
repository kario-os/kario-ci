package main

import (
	"fmt"
	"testing"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// A message's link opened in the system's web view: the web node says
// which page it is, so the screen reader has words for it (the selftest's
// accessibility audit failed the web view case on the image with the web
// view, where the case runs, 40-testing.md §15).
func TestWebViewOfALinkSaysThePage(t *testing.T) {
	c, _, msgs := started(t)
	c.app.Post(func() {
		cv := c.find("zhangsan")
		m := c.add(cv, "zhangsan", "A good read: http://127.0.0.1:8791/article", "", false)
		c.action(sdk.ActionEvent{Screen: "chat:" + cv.id, Node: fmt.Sprintf("m:%d", m.id), Action: ui.EventWeb})
	})
	push := until(t, msgs, "no web screen", func(m ui.Msg) bool { return m.T == ui.MsgPush && m.Screen != nil && m.Screen.ID == "web" })
	n := push.Screen.Body[0]
	if n.Kind != ui.KindWeb || n.Src != "http://127.0.0.1:8791/article" {
		t.Fatalf("the web screen's node: %+v", n)
	}
	if n.A11yLabel != "127.0.0.1:8791" {
		t.Errorf("the web node is said as %q, want the page's host", n.A11yLabel)
	}
}
