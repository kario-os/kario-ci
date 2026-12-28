package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// The links in a message: written with http:// or https:// (in any case)
// or without, starting www. or a host under a known top-level domain; the
// punctuation ending a sentence after one and a bracket it does not open
// are not its; Chinese text around one needs no space; several in a
// message, each once. An address, a number, a file name, a word with a
// dot or a link inside another word are none.
func TestMessageLinks(t *testing.T) {
	for _, c := range []struct {
		text string
		want []msgLink
	}{
		{"Your parcel: https://kd.example.com/p/123.", []msgLink{{"https://kd.example.com/p/123", "https://kd.example.com/p/123"}}},
		{"\u3010\u5feb\u9012\u3011\u8be6\u89c1www.example.com\u3002", []msgLink{{"https://www.example.com", "www.example.com"}}},
		{"link t.cn/A6xYz\uff0creply T to stop", []msgLink{{"https://t.cn/A6xYz", "t.cn/A6xYz"}}},
		{"\u7f51\u5740:www.example.org/help?x=1&y=2, ok", []msgLink{{"https://www.example.org/help?x=1&y=2", "www.example.org/help?x=1&y=2"}}},
		{"(see http://a.example/x_(y)) or HTTPS://B.EXAMPLE/z!", []msgLink{{"http://a.example/x_(y)", "http://a.example/x_(y)"},
			{"HTTPS://B.EXAMPLE/z", "HTTPS://B.EXAMPLE/z"}}},
		{"a.example.com, b.example.com; a.example.com?", []msgLink{{"https://a.example.com", "a.example.com"}, {"https://b.example.com", "b.example.com"}}},
		{"URL:www.example.com or site:t.cn/x", []msgLink{{"https://www.example.com", "www.example.com"}, {"https://t.cn/x", "t.cn/x"}}},
		{"tap http://127.0.0.1:2/p now", []msgLink{{"http://127.0.0.1:2/p", "http://127.0.0.1:2/p"}}},
		{"mail bob@example.com", nil},
		{"pi is 3.14, e.g. at 12:30 pay 1,000.00 for report.pdf", nil},
		{"http:// and https://.x and xhttps://evil.example", nil},
		{"code 482913\uff0c valid for 5 minutes", nil},
	} {
		if got := messageLinks(c.text); !slices.Equal(got, c.want) {
			t.Errorf("%q: %v, want %v", c.text, got, c.want)
		}
	}
	many := "www.a.com www.b.com www.c.com www.d.com www.e.com www.f.com www.g.com"
	if got := messageLinks(many); len(got) != linksMax || got[0].url != "https://www.a.com" {
		t.Errorf("of 7 links: %v, want the first %d", got, linksMax)
	}
}

// A message's Options have "Open link" for each of its links, showing it
// (a long one cut), the first on o, among the message's own actions; none
// in the blocked folder, whose messages the system opens no link of.
func TestMessageLinkActions(t *testing.T) {
	t.Setenv("PHONE_REGION", "CN")
	long := "https://kd.example.com/track/0123456789abcdef0123456789"
	x := ui.SMS{ID: "k1", Dir: "in", Peer: "10690002", Text: "Parcel: " + long + " or www.example.com.", At: 1}
	m := &messages{}
	var got []ui.Action
	for _, a := range m.bubble(x)[0].Actions {
		if strings.HasPrefix(a.ID, linkAction) {
			got = append(got, a)
		}
	}
	cut := []rune(long)[:linkLabelMax-1]
	want := []ui.Action{{ID: "link-0", Label: tr.T("Open link %s", string(cut)+"…"), Key: "o"}, {ID: "link-1", Label: tr.T("Open link %s", "www.example.com")}}
	if !slices.Equal(got, want) {
		t.Fatalf("actions %+v, want %+v", got, want)
	}
	m.folder = ui.SMSFolderBlocked
	if slices.ContainsFunc(m.bubble(x)[0].Actions, func(a ui.Action) bool { return strings.HasPrefix(a.ID, linkAction) }) {
		t.Error("a blocked message offers its links")
	}
}

// "Open link" asks the system to open that link of that message
// (link.open, which asks the user first): the link with its scheme, the
// message by its ID. The user's no says nothing; a link no app opens says
// so.
func TestOpenLinkAsksTheSystem(t *testing.T) {
	x := ui.SMS{ID: "k1", Dir: "in", Peer: peer, Text: "Parcel: http://kd.example.com/p/1 or www.example.com.", At: 2}
	f := &fakeShell{threads: []ui.SMSThread{{Thread: "+86" + peer, Peer: peer, Last: x}}, msgs: []ui.SMS{x}, links: make(chan ui.Msg, 4)}
	startMessages(t, f)
	f.do(action("list", "t:"+peer, ui.ActionOpen, ""), "thread")
	for i, c := range []struct{ url, err string }{
		{"http://kd.example.com/p/1", ui.ErrCancelled},
		{"https://www.example.com", ui.ErrNoHandler},
	} {
		f.send(action("thread", "m:k1", linkAction+string(rune('0'+i)), ""))
		var req ui.Msg
		select {
		case req = <-f.links:
		case <-time.After(3 * time.Second):
			t.Fatalf("link %d: no link.open", i)
		}
		var args ui.LinkOpenArgs
		if err := json.Unmarshal(req.Args, &args); err != nil || args != (ui.LinkOpenArgs{URL: c.url, SMS: "k1"}) {
			t.Fatalf("link %d: link.open %s (%v)", i, req.Args, err)
		}
		f.send(ui.Msg{T: ui.MsgRes, Req: req.Req, Err: c.err})
	}
	// The app takes the answers in turn: the no's toast, had it one, would
	// come first.
	want := []string{tr.T("No app opens this link")}
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		f.mu.Lock()
		toasts := slices.Clone(f.toasts)
		f.mu.Unlock()
		if len(toasts) > 0 || time.Now().After(end) {
			if !slices.Equal(toasts, want) {
				t.Fatalf("toasts %q, want %q", toasts, want)
			}
			return
		}
	}
}
