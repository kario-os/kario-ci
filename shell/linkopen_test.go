package shell

import (
	"bytes"
	"encoding/json"
	"log"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// linkOpenShell is linkShell with Messages in front, which may read the
// text messages, the browser beside Pay, and phone-smsd holding held
// (sms.list's query as phone-smsd matches a text).
type linkOpenShell struct {
	*linkShell
	msgs, browser *App
	logged        bytes.Buffer
}

func newLinkOpenShell(t *testing.T, held ...ui.SMS) *linkOpenShell {
	s := &linkOpenShell{linkShell: newLinkShell(t)}
	c := s.c
	s.msgs = c.appByID(appMessages)
	s.msgs.M.Permissions = append(s.msgs.M.Permissions, ui.PermSMS)
	s.browser = &App{M: &Manifest{ID: appBrowser, Name: "Browser"}, running: true, ready: true, out: make(chan outbound, 64)}
	c.apps = append(c.apps, s.browser)
	c.cfg.RunDir = t.TempDir()
	c.broker.clients = map[string]*wire.Client{}
	smsd := startFakeSmsdAnswering(t, filepath.Join(c.cfg.RunDir, svc.SmsdSock), func(r wire.RPC) json.RawMessage {
		found := []ui.SMS{}
		var args ui.SMSListArgs
		if r.Method == svc.SMSList && json.Unmarshal(r.Params, &args) == nil && args.Query != "" {
			for _, x := range held {
				if strings.Contains(strings.ToLower(x.Text), strings.ToLower(args.Query)) {
					found = append(found, x)
				}
			}
		}
		raw, _ := json.Marshal(found)
		return raw
	})
	t.Cleanup(smsd.kill)
	c.log = log.New(&s.logged, "", 0)
	c.setForeground(s.msgs)
	return s
}

// open asks, as Messages, to open the link of args: the system's question,
// or the answer when there is none.
func (s *linkOpenShell) open(args ui.LinkOpenArgs) (o *confirmOverlay, res ui.Msg) {
	s.t.Helper()
	s.req(s.msgs, ui.CapLinkOpen, args)
	s.pump("the question or the answer", func() bool {
		var ok bool
		if o, ok = overlayOf[*confirmOverlay](s.c); ok {
			return true
		}
		for {
			m, ok := next(s.msgs)
			if !ok {
				return false
			}
			if m.T == ui.MsgRes {
				res = m
				return true
			}
		}
	})
	return o, res
}

// openEvent is the deep link a was last opened with, if it was.
func openEvent(a *App) (string, bool) {
	link, found := "", false
	for {
		m, ok := next(a)
		if !ok {
			return link, found
		}
		if m.T == ui.MsgEvent && m.Event == ui.EventOpen {
			link, found = m.Value, true
		}
	}
}

// A link in a text message opens only once the user said yes to the
// system's question, which names the sender's number and the site the link
// goes to, not what it carries; written without its "https://" in the
// message, it is the message's all the same. No app declared it, so the
// browser opens it; the app hears it was opened. The log keeps neither the
// number nor the link's query. Before, link.open was no capability.
func TestLinkOpenAsksFirst(t *testing.T) {
	const link = "https://kd.example.com/p/1?t=secret"
	s := newLinkOpenShell(t, ui.SMS{ID: "k1", Dir: "in", Peer: "10690002", Text: "Parcel: kd.example.com/p/1?t=secret or www.example.com."})
	o, res := s.open(ui.LinkOpenArgs{URL: link, SMS: "k1"})
	if o == nil {
		t.Fatalf("no question; answered %+v", res)
	}
	if !strings.Contains(o.text, ui.NumberText("10690002")) || !strings.Contains(o.text, "https://kd.example.com") || strings.Contains(o.text, "secret") ||
		!strings.Contains(o.text, "Browser") {
		t.Fatalf("the question: %q", o.text)
	}
	if v, ok := openEvent(s.browser); ok || s.c.fg != s.msgs {
		t.Fatalf("opened %q before the user said yes; %s in front", v, s.c.fg.M.ID)
	}
	o.key(s.c, Key{Name: KeyEnter})
	if res := s.reply(s.msgs); !res.OK || string(res.Data) != `{"opened":true}` {
		t.Fatalf("answered %+v", res)
	}
	if v, _ := openEvent(s.browser); v != "open:"+link || s.c.fg != s.browser {
		t.Fatalf("the browser opened with %q; %s in front", v, s.c.fg.M.ID)
	}
	if l := s.logged.String(); !strings.Contains(l, "opened with "+appBrowser) || strings.Contains(l, "10690002") || strings.Contains(l, "secret") {
		t.Errorf("logged:\n%s", l)
	}
}

// The app that declared a message's link opens it, and hears where it
// came from as the system saw it: from is the sender's number ("sms:" and
// the number as the message has it), from_name says it to the user. A
// link in a message the user sent, or in no message, is the app's own.
func TestLinkOpenFromIsTheSender(t *testing.T) {
	const pay = "https://pay.example.com/kpay/o?order=kpay1.e30.AAAA"
	s := newLinkOpenShell(t, ui.SMS{ID: "b1", Dir: "in", Peer: "95588", Text: "Pay at " + pay},
		ui.SMS{ID: "b2", Dir: "out", Peer: "95588", Text: "sent " + pay})
	own := ui.Link{URL: pay, From: appMessages, FromName: s.msgs.M.Name}
	for _, c := range []struct {
		sms  string
		want ui.Link
	}{
		{"b1", ui.Link{URL: pay, From: ui.LinkFromSMS + "95588", FromName: tr.T("Message from %s", ui.NumberText("95588"))}},
		{"b2", own},
		{"", own},
	} {
		s.c.setForeground(s.msgs)
		o, res := s.open(ui.LinkOpenArgs{URL: pay, SMS: c.sms})
		if o == nil || !strings.Contains(o.text, "Pay") || !strings.Contains(o.text, "https://pay.example.com") {
			t.Fatalf("message %q: the question %+v; answered %+v", c.sms, o, res)
		}
		if number := strings.Contains(o.text, ui.NumberText("95588")); number != (c.sms == "b1") {
			t.Errorf("message %q: the question names the number: %v: %q", c.sms, number, o.text)
		}
		o.key(s.c, Key{Name: KeyEnter})
		if res := s.reply(s.msgs); !res.OK {
			t.Fatalf("message %q: answered %+v", c.sms, res)
		}
		if l, ok := linkOpened(t, s.pay); !ok || l != c.want {
			t.Fatalf("message %q: Pay opened with %+v (%v), want %+v", c.sms, l, ok, c.want)
		}
	}
	if v, ok := openEvent(s.browser); ok {
		t.Fatalf("the browser opened %q too", v)
	}
}

// The user's no opens nothing and tells the app it was cancelled. A link
// the named message does not hold (one it never had, a part of a longer
// one, one with its letters changed, another message's), a message the app
// may not read, no link, and an app not in front get no question at all.
func TestLinkOpenNoOpensNothing(t *testing.T) {
	const bank = "https://bank.example.evil.example/x"
	s := newLinkOpenShell(t, ui.SMS{ID: "k1", Dir: "in", Peer: "10690002", Text: "Go to " + bank + " now"},
		ui.SMS{ID: "k2", Dir: "in", Peer: "13800000002", Text: "see https://evil.example/x"})
	o, res := s.open(ui.LinkOpenArgs{URL: bank, SMS: "k1"})
	if o == nil {
		t.Fatalf("no question; answered %+v", res)
	}
	o.key(s.c, Key{Name: KeyEsc})
	if res := s.reply(s.msgs); res.OK || !strings.HasSuffix(res.Err, ui.ErrCancelled) {
		t.Fatalf("after the user's no: %+v", res)
	}
	if !strings.Contains(s.logged.String(), "the user said no") {
		t.Errorf("logged:\n%s", s.logged.String())
	}
	for _, c := range []struct {
		name string
		args ui.LinkOpenArgs
		err  string
	}{
		{"a link the message never had", ui.LinkOpenArgs{URL: "https://other.example/", SMS: "k1"}, "does not hold"},
		{"a part of the message's link", ui.LinkOpenArgs{URL: "https://evil.example/x", SMS: "k1"}, "does not hold"},
		{"the message's link in other letters", ui.LinkOpenArgs{URL: "https://bank.example.evil.example/X", SMS: "k1"}, "does not hold"},
		{"another message's link", ui.LinkOpenArgs{URL: "https://evil.example/x", SMS: "k9"}, "does not hold"},
		{"no scheme", ui.LinkOpenArgs{URL: "bank.example.evil.example/x", SMS: "k1"}, "absolute URL"},
		{"nothing", ui.LinkOpenArgs{}, "absolute URL"},
	} {
		if o, res := s.open(c.args); o != nil || res.OK || !strings.Contains(res.Err, c.err) {
			t.Fatalf("%s: the question %+v, answered %+v", c.name, o, res)
		}
	}
	s.msgs.M.Permissions = []string{ui.PermSystem}
	if o, res := s.open(ui.LinkOpenArgs{URL: bank, SMS: "k1"}); o != nil || !strings.Contains(res.Err, "permission not declared in manifest: "+ui.PermSMS) {
		t.Fatalf("without the sms permission: the question %+v, answered %+v", o, res)
	}
	s.c.setForeground(s.page)
	if o, res := s.open(ui.LinkOpenArgs{URL: bank}); o != nil || res.OK {
		t.Fatalf("not in front: the question %+v, answered %+v", o, res)
	}
	if v, ok := openEvent(s.browser); ok {
		t.Fatalf("the browser opened %q", v)
	}
	if s.c.fg != s.page {
		t.Fatalf("%s in front", s.c.fg.M.ID)
	}
}
