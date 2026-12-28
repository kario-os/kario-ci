// Chat-sample is a messaging sample app built only on platform capabilities:
// a conversation list kept in the app's data directory, a chat with a
// message context menu (the long-press menu), forwarding, photos from the
// system picker, voice messages, links opened in reader mode or the web
// view, a transfer another app pays for (intent.invoke), and video calls
// in both directions. Messages and calls come from its server
// (cmd/phone-chatsrv) through the system push, so the app need not stay
// resident.
package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/voice"
	"github.com/kario-os/kario/examples/chat-sample/bot"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/web/reader"
)

type message struct {
	id    int
	sid   string // the server's id, "" until it has one
	seq   int64
	from  string
	text  string
	img   string
	voice string // Ogg Opus in the app's data dir
	at    time.Time
}

// recorder is a voice message being recorded: samples arrive in the shared
// ring the system handed over; the app copies them out every 100 ms.
type recorder struct {
	cv          *convo
	s           *sdk.AudioStream
	pcm         []int16
	interrupted bool
	done        chan struct{}
}

const maxVoice = 60 * audio.Rate

type convo struct {
	id, name, icon string
	// msgs: all the chat's messages once loaded; before that, those this
	// process added.
	msgs   []*message
	loaded bool
	latest *message
	count  int
	dead   int
	unread int
	read   int
	draft  string
	pinned bool
	// The chat's log as the store had it at start.
	log  string
	size int64
	// win: the part of msgs the chat's page carries (all of them until the
	// chat is entered).
	win sdk.ListWindow
}

// A chat's page carries its newest chatPage messages when it opens, and
// chatPage more before them each time the line above them, or one of the
// first chatAhead of them, comes on the screen (sdk.ListWindow): the user
// scrolling up finds them there, and a long chat's page stays small (an
// update sends all of it; a page is cut at ui.MaxScreenNodes nodes).
const (
	chatPage  = 50
	chatAhead = 10
)

type call struct {
	id, peer      string
	local, remote string
	mic, cam      bool
	swapped       bool
	onSpeaker     bool
	started       time.Time
	// The call's sound: the peer's voice played, the microphone read; both
	// are "call" streams (the system makes an app's streams call audio
	// while it is in a call).
	speaker, micIn *sdk.AudioStream
	stop           chan struct{}
}

type chat struct {
	share   *message // content from the share sheet, until a conversation is picked
	app     *sdk.App
	convos  []*convo
	open    string
	fg      bool
	nextID  int
	call    *call
	ringing map[string]string
	rec     *recorder
	srv     string // the chat server, "" to run the bot locally
	http    *http.Client
	store   *store
	keyed   bool // the server has the app's push key (keyedName)
	// typed: what the open chat's input holds; typedInit what it started
	// with (its draft, a quote), the value its page carries.
	typed, typedInit string
	// The shop (shop.go): an order under way; how the last one went.
	buying   bool
	shopSaid string
	shopPaid bool
}

func main() {
	app, err := sdk.New()
	if err != nil {
		log.Fatal(err)
	}
	c := &chat{app: app, ringing: map[string]string{}, srv: os.Getenv(ui.EnvChatServer),
		http: &http.Client{Timeout: 10 * time.Second}}
	c.load(openStore(filepath.Join(app.DataDir, "chat")))
	// The Shell stops an app with SIGTERM and a grace: the store's writes
	// under way get finished in it.
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM)
	go func() {
		<-term
		c.store.close()
		os.Exit(0)
	}()
	app.OnStart = func(arg string) {
		var saved struct {
			Open string `json:"open"`
		}
		var open *convo
		if app.Restore(&saved) {
			if open = c.find(saved.Open); open != nil {
				c.enter(open)
			}
		}
		c.show(open)
		c.shared(arg)
		c.register()
	}
	app.OnSave = func() any { return map[string]string{"open": c.open} }
	app.OnAction = c.action
	app.OnView = c.viewed
	app.OnPopped = c.popped
	app.OnLifecycle = func(s string) {
		c.fg = s == ui.StateForeground
		if !c.fg {
			c.keepDraft()
		}
	}
	app.OnNotif = c.notifAction
	app.OnNotifText = c.notifReply
	app.OnEvent = func(name, value string) {
		switch {
		case name == ui.EventCallResume && c.call != nil && c.call.id == value:
			app.Push(c.callScreen())
		case name == ui.EventAudioRoute && c.call != nil:
			c.onCallRoute(value)
		case name == "push":
			c.onPush(value)
		case name == ui.EventPushKeyChanged:
			c.register()
		case name == "open":
			c.shared(value)
		case name == "audio":
			var st struct{ ID, State string }
			if json.Unmarshal([]byte(value), &st) == nil && c.rec != nil && c.rec.s.ID == st.ID && st.State == "ended" {
				// The system stopped the recording (the app left the foreground).
				c.pumpRec()
				c.rec.interrupted = true
				c.app.Update(c.recScreen())
			}
		}
	}
	app.OnEventText = func(name, value, text string) {
		if name == ui.EventCallEnded && c.call != nil && c.call.id == value {
			c.callDropped(text)
			return
		}
		app.OnEvent(name, value)
	}
	go func() {
		for range time.Tick(time.Second) {
			app.Post(c.tick)
		}
	}()
	if err := app.Run(); err != nil {
		log.Print(err)
	}
	c.store.close()
}

// keyedName, in the app's data dir, is there while the chat server has the
// app's push key, to which it seals every push it sends: an unsealed push
// (a message, a backlog, a call or a hang-up) is then someone else's. A
// file, as a VoIP push starts the app before it logs in again.
const keyedName = "push-keyed"

// load takes the chats from the store's summary; an empty store gets the
// sample chats as its first content.
func (c *chat) load(s *store, sum *summary) {
	c.store = s
	s.whenFull(func(err error) { c.app.Post(func() { c.notSaved(err, "") }) })
	_, err := os.Stat(filepath.Join(c.app.DataDir, keyedName))
	c.keyed = err == nil
	if sum.Version == 0 {
		c.seed()
		return
	}
	c.nextID = sum.NextID
	for _, cs := range sum.Chats {
		cv := &convo{id: cs.ID, name: cs.Name, icon: cs.Icon, pinned: cs.Pinned, unread: cs.Unread, read: cs.Read,
			draft: cs.Draft, count: cs.Count, dead: cs.Dead, log: cs.Log, size: cs.Size}
		if cs.Last != nil {
			cv.latest = c.message(*cs.Last)
		}
		cv.loaded = cs.Log == ""
		c.convos = append(c.convos, cv)
	}
}

// notSaved tells the user what was not saved: for want of space what the
// system says (its dialog, else its sentence; the app's own where the
// system cannot), else why. The chats not written stay in memory and are
// written again.
func (c *chat) notSaved(err error, why string) {
	if !sdk.StorageFull(err) {
		c.app.Toast(why)
		return
	}
	told, e := c.app.TellStorageFull()
	switch {
	case e != nil:
		c.app.Toast(tr.T("The phone's storage is full, so it was not saved. The chats stay here while the app is open; free some space in Settings › My device › Storage."))
	case !told.Shown:
		c.app.Toast(told.Text)
	}
}

// loadMsgs reads cv's messages, once: those its log had at start, then
// those this process added.
func (c *chat) loadMsgs(cv *convo) {
	if cv.loaded {
		return
	}
	cv.loaded = true
	recs, err := c.store.messages(cv.log, cv.size)
	if err != nil {
		log.Printf("chat %s: %v", cv.id, err)
	}
	msgs := make([]*message, 0, len(recs)+len(cv.msgs))
	for _, r := range recs {
		msgs = append(msgs, c.message(r))
	}
	cv.msgs = append(msgs, cv.msgs...)
	cv.count = len(cv.msgs)
	if len(cv.msgs) > 0 {
		cv.latest = cv.msgs[len(cv.msgs)-1]
	}
}

func (c *chat) record(m *message) record {
	r := record{ID: m.id, SID: m.sid, Seq: m.seq, From: m.from, Text: m.text, Img: m.img, At: m.at.UnixMilli()}
	if m.voice != "" {
		r.Voice = filepath.Base(m.voice)
	}
	return r
}

func (c *chat) message(r record) *message {
	m := &message{id: r.ID, sid: r.SID, seq: r.Seq, from: r.From, text: r.Text, img: r.Img, at: time.UnixMilli(r.At)}
	if r.Voice != "" {
		m.voice = filepath.Join(c.app.DataDir, r.Voice)
	}
	return m
}

// save hands the store the chats as they are now, after the changes ops
// made to their logs.
func (c *chat) save(ops ...op) {
	if c.store == nil {
		return
	}
	sum := summary{Version: storeVersion, NextID: c.nextID}
	for _, cv := range c.convos {
		cs := chatSum{chatMeta: chatMeta{ID: cv.id, Name: cv.name, Icon: cv.icon}, Pinned: cv.pinned, Unread: cv.unread,
			Read: cv.read, Draft: cv.draft, Count: cv.count, Dead: cv.dead}
		if cv.latest != nil {
			r := c.record(cv.latest)
			cs.Last = &r
		}
		sum.Chats = append(sum.Chats, cs)
	}
	c.store.save(sum, ops...)
}

func (c *chat) seed() {
	now := time.Now()
	var ops []op
	add := func(cv *convo, from, text, img string, ago time.Duration) {
		c.nextID++
		m := &message{id: c.nextID, from: from, text: text, img: img, at: now.Add(-ago)}
		cv.msgs, cv.latest, cv.count = append(cv.msgs, m), m, cv.count+1
		ops = append(ops, op{chat: cv.id, recs: []record{c.record(m)}})
	}
	zs := &convo{id: "zhangsan", name: tr.T("Zhang San"), icon: tr.T("Z")}
	add(zs, "zhangsan", tr.T("Hiking this weekend?"), "", 50*time.Minute)
	add(zs, "me", tr.T("Sure, what time do we leave?"), "", 45*time.Minute)
	add(zs, "zhangsan", tr.T("Eight in the morning. Look at this photo, from last time"), "gen:mountain", 40*time.Minute)
	ls := &convo{id: "lisi", name: tr.T("Li Si"), icon: tr.T("L"), unread: 2}
	add(ls, "lisi", tr.T("I emailed you the contract"), "", 3*time.Hour)
	add(ls, "lisi", tr.T("Remember to reply before you leave work today"), "", 2*time.Hour)
	grp := &convo{id: "team", name: tr.T("Product team (5)"), icon: tr.T("G"), unread: 5}
	add(grp, "wangwu", tr.T("Wang Wu: the new version ships tonight"), "", 20*time.Minute)
	fh := &convo{id: "filehelper", name: tr.T("File Transfer"), icon: tr.T("F")}
	add(fh, "me", tr.T("invoice.pdf"), "", 26*time.Hour)
	c.convos = []*convo{zs, ls, grp, fh}
	for _, cv := range c.convos {
		cv.loaded = true
		if n := len(cv.msgs) - cv.unread; n > 0 {
			cv.read = cv.msgs[n-1].id
		}
	}
	c.save(ops...)
}

func (c *chat) find(id string) *convo {
	for _, cv := range c.convos {
		if cv.id == id {
			return cv
		}
	}
	return nil
}

func (cv *convo) last() *message {
	if cv.latest == nil {
		return &message{}
	}
	return cv.latest
}

func preview(m *message) string {
	if m.img != "" && m.text == "" {
		return tr.T("[Photo]")
	}
	return m.text
}

func (c *chat) listScreen() ui.Screen {
	sorted := append([]*convo{}, c.convos...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].pinned != sorted[j].pinned {
			return sorted[i].pinned
		}
		return sorted[i].last().at.After(sorted[j].last().at)
	})
	s := ui.Screen{ID: "list", Title: tr.T("Chat sample"), Right: "new", Actions: []ui.Action{
		{ID: "new", Label: tr.T("New chat"), Key: "n"},
		{ID: "simcall", Label: tr.T("Simulate an incoming call (debug)"), Key: "i"},
		{ID: "shop", Label: tr.T("Shop (merchant demo)"), Key: "o"},
	}}
	switch err := c.store.frozen; {
	case errors.Is(err, errNewer):
		s.Body = append(s.Body, sdk.Styled(ui.StyleWarn, tr.T("These chats were saved by a newer version of this app: they are kept as they are, and nothing new is saved")))
	case err != nil:
		s.Body = append(s.Body, sdk.Styled(ui.StyleWarn, tr.T("This app cannot read its saved chats: they are kept as they are, and nothing new is saved")))
	}
	for _, cv := range sorted {
		pin := ui.Action{ID: "pin", Label: tr.T("Pin chat"), Key: "p"}
		if cv.pinned {
			pin.Label = tr.T("Unpin")
		}
		sub := preview(cv.last())
		if cv.draft != "" {
			sub = tr.T("[Draft] %s", cv.draft)
		}
		n := ui.Node{Kind: ui.KindItem, ID: "c:" + cv.id, Icon: cv.icon, Title: cv.name,
			Subtitle: sub, Trailing: cv.last().at.In(sdk.Zone()).Format("15:04"),
			Actions: []ui.Action{sdk.Open(tr.T("Open")), pin,
				{ID: "unread", Label: tr.T("Mark as unread"), Key: "u"},
				{ID: "delete", Label: tr.T("Delete chat"), Group: ui.GroupDanger}}}
		if cv.pinned {
			n.Title = "▲ " + n.Title
		}
		if cv.unread > 0 {
			n.Badge = fmt.Sprint(cv.unread)
		}
		s.Body = append(s.Body, n)
	}
	if c.call != nil {
		s.Actions = append([]ui.Action{{ID: "resume", Label: tr.T("Back to the call"), Key: "r"}}, s.Actions...)
	}
	return s
}

func (c *chat) chatScreen(cv *convo) ui.Screen {
	c.loadMsgs(cv)
	s := ui.Screen{ID: "chat:" + cv.id, Title: cv.name, Right: "video", Bottom: true, View: true, Actions: []ui.Action{
		{ID: "video", Label: tr.T("Video call"), Key: "v"},
		{ID: "voice", Label: tr.T("Voice call"), Key: "a"},
		{ID: "photo", Label: tr.T("Send a photo"), Key: "p"},
		{ID: "vmsg", Label: tr.T("Voice message"), Key: "r"},
		{ID: "transfer", Label: tr.T("Transfer"), Key: "t"},
	}}
	s.Body = append(s.Body, cv.win.Nodes(len(cv.msgs), func(i int) ui.Node {
		return c.msgNode(cv, cv.msgs[i])
	}, sdk.ListLines{Before: func(n int) string { return tr.T("Earlier messages: %d", n) }, Label: tr.T("Show earlier")})...)
	compose := ui.Node{Kind: ui.KindInput, ID: "compose", Placeholder: tr.T("Type a message…"), Submit: "send", Clear: true, Live: true}
	if cv.id == c.open {
		compose.Value = c.typedInit
	}
	s.Body = append(s.Body, compose)
	return s
}

// msgNode is m's bubble on cv's page.
func (c *chat) msgNode(cv *convo, m *message) ui.Node {
	n := ui.Node{Kind: ui.KindItem, ID: fmt.Sprintf("m:%d", m.id), Title: m.text, Src: m.img, Rows: 4,
		Subtitle: m.at.In(sdk.Zone()).Format("15:04"), Style: ui.StyleBubbleIn,
		Actions: []ui.Action{
			{ID: "copy", Label: tr.T("Copy"), Key: "c"},
			{ID: "forward", Label: tr.T("Forward"), Key: "f"},
			{ID: "quote", Label: tr.T("Quote"), Key: "q"},
			{ID: "delete", Label: tr.T("Delete"), Group: ui.GroupDanger},
		}}
	if m.from == "me" {
		n.Style = ui.StyleBubbleOut
	} else if cv.id == "team" {
		n.Subtitle = tr.T("Wang Wu %s", n.Subtitle)
	}
	if m.img != "" {
		n.Actions = append([]ui.Action{{ID: "view", Label: tr.T("View full size"), Primary: true}}, n.Actions...)
		// A photo from the album is there already.
		if !strings.HasPrefix(m.img, ui.MediaPrefix) {
			n.Actions = append(n.Actions, ui.Action{ID: "save", Label: tr.T("Save to the album"), Key: "s"})
		}
	}
	if m.voice != "" {
		n.Actions = append([]ui.Action{{ID: "play", Label: tr.T("Play"), Primary: true}}, n.Actions...)
	}
	if webLink(m.text) != "" {
		n.Actions = append([]ui.Action{{ID: "read", Label: tr.T("Reader mode"), Primary: true}, {ID: "web", Label: tr.T("Web page"), Key: "w"}}, n.Actions...)
	}
	return n
}

// show puts the list on the screen and, over it, cv's chat (nil: none).
// The chat's page is made first (its messages read): the two pages go out
// one after the other, and a key pressed meanwhile cannot land on the list.
func (c *chat) show(cv *convo) {
	list := c.listScreen()
	if cv == nil {
		c.app.Reset(list)
		return
	}
	s := c.chatScreen(cv)
	c.app.Reset(list)
	c.app.Push(s)
}

// enter makes cv the open chat: its draft in the input, its messages read,
// its page carrying the newest of them.
func (c *chat) enter(cv *convo) {
	c.keepDraft()
	c.loadMsgs(cv)
	c.open, cv.unread = cv.id, 0
	cv.win = sdk.ListWindow{Page: chatPage, Ahead: chatAhead, BeforeName: "earlier"}
	cv.win.End()
	c.typed, c.typedInit = cv.draft, cv.draft
	if cv.latest != nil {
		cv.read = cv.latest.id
	}
	c.save()
}

// keepDraft saves what the open chat's input holds as its draft, and says
// whether that changed it.
func (c *chat) keepDraft() bool {
	cv := c.find(c.open)
	if cv == nil || cv.draft == c.typed {
		return false
	}
	cv.draft = c.typed
	c.save()
	return true
}

func (c *chat) callScreen() ui.Screen {
	k := c.call
	peer := c.find(k.peer)
	remote, local := k.remote, k.local
	if k.swapped {
		remote, local = local, remote
	}
	mic := ui.Action{ID: "mute", Label: tr.T("Mute"), Key: "m"}
	if !k.mic {
		mic.Label = tr.T("Unmute")
	}
	cam := ui.Action{ID: "cam", Label: tr.T("Camera off"), Key: "c"}
	if !k.cam {
		cam.Label = tr.T("Camera on")
	}
	speaker := ui.Action{ID: "speaker", Label: tr.T("Speaker"), Key: "s"}
	if k.onSpeaker {
		speaker.Label = tr.T("Speaker off")
	}
	status := tr.T("%s · end-to-end encrypted (simulated)", clock(time.Since(k.started)))
	if k.id == "" {
		status = tr.T("Connecting…")
	}
	if !k.mic {
		status += " · " + tr.T("Muted")
	}
	if k.onSpeaker {
		status += " · " + tr.T("Speaker on")
	}
	return ui.Screen{ID: "call", Title: tr.T("Video call with %s", peer.name), Right: "hangup", Busy: k.id == "",
		Actions: []ui.Action{{ID: "hangup", Label: tr.T("Hang up"), Key: "h"}, mic, cam, speaker},
		Body: []ui.Node{
			{Kind: ui.KindMedia, ID: "video", Stream: remote, Pip: local, Rows: 15, Label: peer.name,
				Actions: []ui.Action{{ID: "swap", Label: tr.T("Swap views"), Primary: true}}},
			sdk.Styled(ui.StyleOK, status),
			sdk.Styled(ui.StyleDim, tr.T("The system composes the picture: the app only gets stream handles")),
		}}
}

func clock(d time.Duration) string {
	s := int(d.Seconds())
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}

func (c *chat) refresh() {
	c.app.Update(c.listScreen())
	if cv := c.find(c.open); cv != nil {
		c.app.Update(c.chatScreen(cv))
	}
}

func (c *chat) append(cv *convo, from, text, img string) *message {
	return c.add(cv, from, text, img, true)
}

func (c *chat) add(cv *convo, from, text, img string, notify bool) *message {
	return c.addMsg(cv, &message{from: from, text: text, img: img}, notify)
}

// addMsg gives m the next id and the time, and puts it at the end of cv.
func (c *chat) addMsg(cv *convo, m *message, notify bool) *message {
	c.addMsgs(cv, []*message{m}, notify)
	return m
}

// addMsgs is addMsg of several messages at once (a server's backlog): one
// save, one page, a notification of the last.
func (c *chat) addMsgs(cv *convo, msgs []*message, notify bool) {
	if len(msgs) == 0 {
		return
	}
	recs := make([]record, 0, len(msgs))
	for _, m := range msgs {
		c.nextID++
		m.id, m.at = c.nextID, time.Now()
		cv.msgs, cv.latest, cv.count = append(cv.msgs, m), m, cv.count+1
		if m.from != "me" && !(c.fg && c.open == cv.id) {
			cv.unread++
		} else if c.open == cv.id {
			cv.read = m.id
		}
		recs = append(recs, c.record(m))
	}
	if m := cv.latest; notify && m.from != "me" && !(c.fg && c.open == cv.id) {
		c.app.Notify(ui.Notification{ID: "msg:" + cv.id, Title: cv.name, Body: preview(m),
			Actions: []ui.Action{{ID: "reply", Label: tr.T("Reply"), Key: "r", Input: tr.T("Reply to %s", cv.name)}}})
	}
	c.save(op{chat: cv.id, recs: recs})
	c.refresh()
}

// viewed: the open chat's page shows one of the first chatAhead messages
// on it, or the line above them came on the screen, so the user nears its
// top: the messages before come in ahead of them. The line staying on the
// screen (the focus on it) brings no more.
func (c *chat) viewed(e sdk.ViewEvent) {
	cv := c.find(strings.TrimPrefix(e.Screen, "chat:"))
	if cv != nil && e.Screen == "chat:"+c.open && cv.win.View(e) {
		c.app.Update(c.chatScreen(cv))
	}
}

// deleteMsg takes m out of cv (loaded); a log that has come to hold as many
// deleted messages as live ones is written anew.
func (c *chat) deleteMsg(cv *convo, m *message) {
	i := slices.Index(cv.msgs, m)
	if i < 0 {
		return
	}
	cv.msgs = slices.Delete(cv.msgs, i, i+1)
	cv.win.Removed(i)
	cv.count, cv.dead, cv.latest = len(cv.msgs), cv.dead+1, nil
	if len(cv.msgs) > 0 {
		cv.latest = cv.msgs[len(cv.msgs)-1]
	}
	o := op{chat: cv.id, recs: []record{{ID: m.id, Del: true}}}
	if cv.dead >= compactAt && cv.dead >= cv.count {
		o = op{chat: cv.id, kind: opRewrite, recs: make([]record, 0, len(cv.msgs))}
		for _, x := range cv.msgs {
			o.recs = append(o.recs, c.record(x))
		}
		cv.dead = 0
	}
	c.save(o)
}

func (c *chat) msgByNode(cv *convo, node string) *message {
	id, err := strconv.Atoi(strings.TrimPrefix(node, "m:"))
	if err != nil || !strings.HasPrefix(node, "m:") {
		return nil
	}
	for _, m := range cv.msgs {
		if m.id == id {
			return m
		}
	}
	return nil
}

func (c *chat) action(e sdk.ActionEvent) {
	switch {
	case e.Screen == "list":
		cv := c.find(strings.TrimPrefix(e.Node, "c:"))
		if cv == nil && e.Action != "new" && e.Action != "simcall" && e.Action != "resume" && e.Action != "shop" {
			return
		}
		switch e.Action {
		case ui.EventOpen:
			c.enter(cv)
			c.app.Push(c.chatScreen(cv))
			c.app.Update(c.listScreen())
		case "pin":
			cv.pinned = !cv.pinned
			c.save()
			c.app.Update(c.listScreen())
		case "unread":
			cv.unread = max(1, cv.unread)
			c.save()
			c.app.Update(c.listScreen())
		case "delete":
			c.convos = slices.DeleteFunc(c.convos, func(x *convo) bool { return x == cv })
			c.save(op{chat: cv.id, kind: opDrop})
			c.app.Update(c.listScreen())
		case "new":
			c.app.Toast(tr.T("Not in the prototype: new chat"))
		case "simcall":
			c.app.Toast(tr.T("Zhang San calls in 3 seconds; you can go back to the idle screen meanwhile"))
			c.tell(c.find("zhangsan"), bot.Message{Kind: "ring"})
		case "resume":
			if c.call != nil {
				c.app.Push(c.callScreen())
			}
		case "shop":
			c.app.Push(c.shopScreen())
		}
	case e.Screen == "shop":
		if id, ok := strings.CutPrefix(e.Node, "buy:"); ok && e.Action == "buy" {
			c.buy(id)
		}
	case e.Screen == "rec":
		switch e.Action {
		case "sendvoice":
			c.sendVoice()
		case "cancel":
			c.stopRec()
			c.app.Pop()
		}
	case strings.HasPrefix(e.Screen, "transfer:"):
		if cv := c.find(strings.TrimPrefix(e.Screen, "transfer:")); cv != nil && e.Action == "transfer_ok" {
			c.transfer(cv, e.Value)
		}
	case strings.HasPrefix(e.Screen, "chat:"):
		cv := c.find(strings.TrimPrefix(e.Screen, "chat:"))
		if cv == nil {
			return
		}
		if e.Action == "changed" {
			if e.Node == "compose" && cv.id == c.open {
				c.typed = e.Value
			}
			return
		}
		if cv.win.Action(e) {
			c.app.Update(c.chatScreen(cv))
			return
		}
		m := c.msgByNode(cv, e.Node)
		switch e.Action {
		case "transfer":
			c.app.Push(ui.Screen{ID: "transfer:" + cv.id, Title: tr.T("Transfer to %s", cv.name), Body: []ui.Node{
				sdk.Styled(ui.StyleDim, tr.T("The payment app confirms it; this app never sees your payment password.")),
				{Kind: ui.KindInput, ID: "amount", Placeholder: tr.T("Amount (yuan)"), Submit: "transfer_ok"},
			}})
		case "send":
			text := strings.TrimSpace(e.Value)
			c.typed, c.typedInit, cv.draft = "", "", ""
			c.append(cv, "me", text, "")
			c.tell(cv, bot.Message{Kind: "text", Text: text})
		case "vmsg":
			c.startRec(cv)
		case "play":
			if m != nil && m.voice != "" {
				c.playVoice(m)
			}
		case "photo":
			c.sendPhoto(cv)
		case "read":
			if m != nil {
				c.readPage(webLink(m.text))
			}
		case ui.EventWeb:
			// The page as it is, in the system's web view.
			if m != nil {
				link := webLink(m.text)
				said := tr.T("Web page")
				if u, err := url.Parse(link); err == nil && u.Host != "" {
					said = u.Host
				}
				c.app.Push(ui.Screen{ID: "web", Title: tr.T("Web page"), Body: []ui.Node{{Kind: ui.KindWeb, ID: "page", Src: link, A11yLabel: said}}})
			}
		case "copy":
			if m != nil {
				c.app.Go(ui.CapClipboardSet, ui.ClipArgs{Text: preview(m)}, nil, func(error) {})
			}
		case "quote":
			if m == nil {
				return
			}
			c.typed = tr.T("“%s”", preview(m)) + " "
			c.typedInit = c.typed
			s := c.chatScreen(cv)
			s.Focus = "compose"
			c.app.Update(s)
		case "delete":
			if m != nil {
				c.deleteMsg(cv, m)
			}
			c.refresh()
		case "forward":
			c.app.Push(c.forwardScreen(m))
		case "save":
			c.app.Go(ui.CapMediaSave, ui.MediaSaveArgs{Src: m.img, Name: tr.T("Chat sample · %s", cv.name)}, nil, func(err error) {
				if err != nil && !ui.Cancelled(err) {
					c.notSaved(err, tr.T("Not saved: %v", sdk.Reason(err)))
				}
			})
		case "view":
			c.app.Push(ui.Screen{ID: "photo", Title: tr.T("Photo"), Body: []ui.Node{
				{Kind: ui.KindImage, Src: m.img, Rows: 14, Label: tr.T("←→ another photo · +/- zoom (not in the prototype)")},
			}})
		case "video", "voice":
			c.startCall(cv.id, e.Action == "video")
		}
	case strings.HasPrefix(e.Screen, "fwd:"):
		var mid int
		fmt.Sscanf(e.Screen, "fwd:%d", &mid)
		target := c.find(strings.TrimPrefix(e.Node, "c:"))
		for _, cv := range c.convos {
			for _, m := range cv.msgs {
				if m.id == mid && target != nil {
					c.app.Pop()
					c.append(target, "me", m.text, m.img)
					c.app.Toast(tr.T("Forwarded to %s", target.name))
					return
				}
			}
		}
	case e.Screen == "share" && c.share != nil:
		if target := c.find(strings.TrimPrefix(e.Node, "c:")); target != nil {
			c.app.Pop()
			c.append(target, "me", c.share.text, c.share.img)
			c.tell(target, bot.Message{Kind: map[bool]string{true: "photo", false: "text"}[c.share.img != ""], Text: c.share.text})
			c.app.Toast(tr.T("Shared with %s", target.name))
			c.share = nil
		}
	case e.Screen == "call":
		c.callAction(e.Action)
	}
}

// shared handles a "share:text:<text>" / "share:image:<photo>" deep link
// from the system share sheet: the user picks the conversation. A shared
// photo has been granted to us, so its media ID displays.
func (c *chat) shared(link string) {
	rest, ok := strings.CutPrefix(link, "share:")
	if !ok {
		return
	}
	kind, payload, _ := strings.Cut(rest, ":")
	switch kind {
	case "text":
		c.share = &message{text: payload}
	case "image":
		c.share = &message{img: payload}
	case "link":
		url, title, _ := strings.Cut(payload, "\n")
		c.share = &message{text: strings.TrimSpace(title + " " + url)}
	case "file":
		// The file was granted to us; its name is in its item.
		var it ui.FileItem
		if _, err := c.app.CallFile(ui.CapFileOpen, ui.FileArgs{ID: payload}, &it, func(*os.File) (int64, error) { return 0, nil }); err != nil {
			c.app.Toast(tr.T("Cannot open the shared file: %v", sdk.Reason(err)))
			return
		}
		c.share = &message{text: tr.T("[File] %s", it.Name)}
	default:
		return
	}
	s := c.forwardScreen(c.share)
	s.ID, s.Title = "share", tr.T("Share with…")
	c.app.Push(s)
}

func (c *chat) forwardScreen(m *message) ui.Screen {
	s := ui.Screen{ID: fmt.Sprintf("fwd:%d", m.id), Title: tr.T("Forward to…")}
	for _, cv := range c.convos {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "c:" + cv.id, Icon: cv.icon, Title: cv.name,
			Actions: []ui.Action{{ID: "send", Label: tr.T("Send"), Primary: true}}})
	}
	return s
}

func (c *chat) later(d time.Duration, f func()) {
	time.AfterFunc(d, func() { c.app.Post(f) })
}

// transfer asks the app that pays (an intent, intent.invoke) to send cv's
// peer the amount; the payment app confirms with the user and answers.
func (c *chat) transfer(cv *convo, value string) {
	yuanAmount, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	cents := int(math.Round(yuanAmount * 100))
	if err != nil || cents <= 0 || cents > 5000000 {
		c.app.Toast(tr.T("The amount must be between 0.01 and 50000 yuan"))
		return
	}
	amount := fmt.Sprintf("¥%d.%02d", cents/100, cents%100)
	payload, _ := json.Marshal(map[string]any{"to": cv.name, "amount": cents, "memo": tr.T("Chat transfer")})
	var res ui.IntentRes
	c.app.Go(ui.CapIntentInvoke, ui.IntentArgs{Action: "pay", Payload: string(payload), What: tr.T("Transfer to %s: %s", cv.name, amount)}, &res, func(err error) {
		switch {
		case err != nil && strings.HasSuffix(err.Error(), ui.ErrNoHandler):
			c.app.Toast(tr.T("No app can make payments"))
		case err != nil || !res.OK:
			c.app.Toast(tr.T("Nothing was transferred"))
		default:
			c.app.Pop()
			c.append(cv, "me", tr.T("Transferred %s", amount), "")
		}
	})
}

// tell sends what the user did in a conversation to the chat server, whose
// answers come back as pushes (the app may be frozen meanwhile). Without a
// server (PHONE_CHAT_SERVER) the app plays the same bot itself.
func (c *chat) tell(cv *convo, m bot.Message) {
	if cv == nil {
		return
	}
	m.From, m.To = "me", cv.id
	if c.srv == "" {
		for _, r := range bot.Replies(m) {
			r := r
			c.later(r.After, func() {
				if r.Call {
					c.ring(cv.id)
				} else {
					c.append(cv, cv.id, r.Text, "")
				}
			})
		}
		return
	}
	c.post("/v1/send", m)
}

// register logs in to the server with the push token and the current push
// key: at start, and again when the system replaced the key.
func (c *chat) register() {
	var tok ui.PushToken
	c.app.Go(ui.CapPushRegister, nil, &tok, func(err error) {
		if err != nil {
			return
		}
		// The server seals message data to our key; the keystore keeps
		// the private half and opens the data for us (push.open).
		var pk ui.PushKeyRes
		c.app.Go(ui.CapPushKey, nil, &pk, func(err error) {
			if err != nil {
				log.Printf("push key: %v", err)
			}
			c.login(tok.Token, pk.Key)
		})
	})
}

// login gives the server the push token and the app's own push key, to
// which the server seals message data: the gateway and the system only see
// ciphertext.
func (c *chat) login(token, key string) {
	if c.srv == "" {
		c.setKeyed(false)
		return
	}
	body := map[string]string{"user": "me", "push_token": token}
	if key != "" {
		body["push_key"] = key // const-check: ok (the chat server's login field)
	}
	c.setKeyed(key != "")
	c.post("/v1/login", body)
}

// setKeyed notes whether the server is given the app's push key, as the
// server keeps the key of the last login (none without one).
func (c *chat) setKeyed(keyed bool) {
	c.keyed = keyed
	path := filepath.Join(c.app.DataDir, keyedName)
	var err error
	if keyed {
		err = statefile.Write(path, nil, 0o600)
	} else if err = os.Remove(path); errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		log.Printf("push key: %v", err)
	}
}

func (c *chat) post(path string, body any) {
	raw, _ := json.Marshal(body)
	go func() {
		resp, err := c.http.Post(c.srv+path, "application/json", bytes.NewReader(raw))
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				err = errors.New(resp.Status)
			}
		}
		if err != nil {
			log.Printf("%s: %v", path, err)
			c.app.Post(func() { c.app.Toast(tr.T("Cannot reach the chat server: %v", err)) })
		}
	}()
}

// onPush handles what the chat server sends through the system push: a
// message for a conversation, or (as a VoIP push) an incoming call.
func (c *chat) onPush(value string) {
	var ev ui.PushEvent
	if json.Unmarshal([]byte(value), &ev) != nil {
		return
	}
	if push.IsSealed(ev.Data) {
		var res ui.PushOpenRes
		c.app.Go(ui.CapPushOpen, ui.PushOpenArgs{Data: ev.Data}, &res, func(err error) {
			plain, derr := base64.StdEncoding.DecodeString(res.Data)
			if err != nil || derr != nil {
				log.Printf("push %s: cannot open: %v", ev.ID, err)
				return
			}
			c.pushData(ev, plain)
		})
		return
	}
	if c.keyed {
		var p struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal([]byte(ev.Data), &p)
		log.Printf("dropped an unsealed %s push %s: the chat server seals what it sends", p.Type, ev.ID)
		return
	}
	c.pushData(ev, []byte(ev.Data))
}

// pushData handles the (opened) data of a push: a message's text, or the
// texts of several (a server's backlog).
func (c *chat) pushData(ev ui.PushEvent, data []byte) {
	var p struct {
		Type  string   `json:"type"`
		Peer  string   `json:"peer"`
		Text  string   `json:"text"`
		Texts []string `json:"texts"`
	}
	if json.Unmarshal(data, &p) != nil {
		return
	}
	cv := c.find(p.Peer)
	if cv == nil {
		return
	}
	switch p.Type {
	case "call":
		c.ring(cv.id)
	case "hangup":
		c.hungUp(cv)
	case "msg":
		texts := p.Texts
		if len(texts) == 0 {
			texts = []string{p.Text}
		}
		var msgs []*message
		for _, t := range texts {
			msgs = append(msgs, &message{from: cv.id, text: t})
		}
		// When the system already showed the notification, do not add one.
		c.addMsgs(cv, msgs, !ev.Notified)
	}
}

// ring raises a system incoming-call screen; it works while the app is in
// the background because the shell, not the app, draws it.
func (c *chat) ring(peer string) {
	cv := c.find(peer)
	if cv == nil || c.call != nil {
		return
	}
	id := fmt.Sprintf("ring:%d", time.Now().UnixNano())
	c.ringing[id] = peer
	c.app.Notify(ui.Notification{ID: id, Kind: "call", Title: cv.name, Body: tr.T("Invites you to a video call")})
}

// hungUp: cv's peer hung up before its call was answered. The system takes
// its incoming-call screen down and leaves the missed-call notice, so the
// chat notes the missed call without a notification of its own.
func (c *chat) hungUp(cv *convo) {
	for id, peer := range c.ringing {
		if peer == cv.id {
			delete(c.ringing, id)
			c.app.WithdrawCall(id)
			c.add(cv, cv.id, tr.T("[Missed video call]"), "", false)
		}
	}
}

// notifReply sends a quick reply typed in the notification centre, as if
// typed in the conversation.
func (c *chat) notifReply(id, action, text string) {
	peerID, own := strings.CutPrefix(id, "msg:")
	if !own {
		peerID, own = strings.CutPrefix(id, "thread:")
	}
	cv := c.find(peerID)
	if !own || action != "reply" || cv == nil || strings.TrimSpace(text) == "" {
		return
	}
	text = strings.TrimSpace(text)
	c.append(cv, "me", text, "")
	c.tell(cv, bot.Message{Kind: "text", Text: text})
}

func (c *chat) notifAction(id, action string) {
	peerID, own := strings.CutPrefix(id, "msg:")
	if !own {
		peerID, own = strings.CutPrefix(id, "thread:")
	}
	if own && action == "open" {
		if cv := c.find(peerID); cv != nil {
			c.enter(cv)
			c.show(cv)
		}
		return
	}
	peer, ok := c.ringing[id]
	if !ok || action != "answer" && action != "decline" && action != "missed" {
		return
	}
	delete(c.ringing, id)
	cv := c.find(peer)
	switch {
	case action == "answer":
		c.startCall(peer, true)
	case cv == nil:
	case action == "missed":
		// The system leaves its own missed-call notice.
		c.add(cv, peer, tr.T("[Missed video call]"), "", false)
	default:
		c.append(cv, "me", tr.T("[Video call declined]"), "")
	}
}

func (c *chat) startCall(peer string, video bool) {
	if c.call != nil {
		c.app.Toast(tr.T("Already in a call"))
		return
	}
	// The call screen is up at once, connecting; the streams come with the
	// system's answer.
	k := &call{peer: peer, mic: true, cam: video, started: time.Now(), stop: make(chan struct{})}
	c.call = k
	c.app.Push(c.callScreen())
	c.app.Update(c.listScreen())
	var res ui.CallStartResult
	c.app.Go(ui.CapCallStart, ui.CallStartArgs{Peer: peer, Video: video}, &res, func(err error) {
		switch {
		case c.call != k:
			// Hung up while connecting.
			if err == nil {
				c.app.Go(ui.CapCallEnd, ui.CallControlArgs{CallID: res.CallID}, nil, func(error) {})
			}
			return
		case err != nil:
			c.call = nil
			close(k.stop)
			if c.app.Top() == "call" {
				c.app.Pop()
			}
			c.app.Toast(tr.T("Cannot call: %v", sdk.Reason(err)))
			c.app.Update(c.listScreen())
			return
		}
		k.id, k.local, k.remote, k.started = res.CallID, res.Local, res.Remote, time.Now()
		if !k.mic {
			c.app.Go(ui.CapCallControl, ui.CallControlArgs{CallID: k.id, Mic: &k.mic}, nil, func(error) {})
		}
		if k.cam != video {
			c.app.Go(ui.CapCallControl, ui.CallControlArgs{CallID: k.id, Cam: &k.cam}, nil, func(error) {})
		}
		if k.onSpeaker {
			c.routeCall(k)
		}
		c.callAudio(k)
		c.app.Update(c.callScreen())
	})
}

// callAudio opens the call's two streams. The prototype's peer is simulated:
// its voice is a speech-like rhythm, and what the microphone hears goes
// nowhere (a real app sends it to its server).
func (c *chat) callAudio(k *call) {
	c.app.GoAudio(ui.CapAudioStream, tr.T("Call: the other party"), func(s *sdk.AudioStream, err error) {
		if err != nil {
			log.Printf("call speaker: %v", err)
			return
		}
		k.speaker = s
		go func() {
			buf := make([]int16, audio.Rate/50)
			for n := 0; ; n++ {
				select {
				case <-k.stop:
					s.Close()
					return
				default:
				}
				peerVoice(buf, n)
				for off := 0; off < len(buf); {
					off += s.Ring.Write(buf[off:])
					if off < len(buf) {
						time.Sleep(10 * time.Millisecond)
					}
				}
			}
		}()
	})
	c.app.GoAudio(ui.CapAudioRecord, tr.T("Call: microphone"), func(s *sdk.AudioStream, err error) {
		if err != nil {
			log.Printf("call microphone: %v", err)
			return
		}
		k.micIn = s
		go func() {
			buf := make([]int16, audio.Rate/50)
			for {
				select {
				case <-k.stop:
					s.Close()
					return
				default:
				}
				if s.Ring.Read(buf) == 0 {
					time.Sleep(10 * time.Millisecond)
				}
			}
		}()
	})
}

// peerVoice fills 20 ms of the simulated peer: syllables of 600 and 900 Hz
// with pauses, a rhythm the device's audio check tells from the tones.
func peerVoice(buf []int16, chunk int) {
	syllable := chunk / 10 % 4
	f := []float64{600, 900, 600, 0}[syllable]
	for i := range buf {
		if f == 0 {
			buf[i] = 0
			continue
		}
		t := float64(chunk*len(buf)+i) / audio.Rate
		buf[i] = int16(5000 * math.Sin(2*math.Pi*f*t))
	}
}

func (c *chat) callAction(action string) {
	k := c.call
	if k == nil {
		return
	}
	switch action {
	case "hangup":
		dur := clock(time.Since(k.started))
		if k.id != "" {
			c.app.Go(ui.CapCallEnd, ui.CallControlArgs{CallID: k.id}, nil, func(err error) {
				if err != nil {
					log.Printf("call end: %v", err)
				}
			})
		}
		c.call = nil
		close(k.stop)
		c.app.Pop()
		if cv := c.find(k.peer); cv != nil {
			c.append(cv, "me", tr.T("[Video call %s]", dur), "")
		}
	case "mute":
		k.mic = !k.mic
		if k.id != "" {
			c.app.Go(ui.CapCallControl, ui.CallControlArgs{CallID: k.id, Mic: &k.mic}, nil, func(error) {})
		}
	case "cam":
		k.cam = !k.cam
		if k.id != "" {
			c.app.Go(ui.CapCallControl, ui.CallControlArgs{CallID: k.id, Cam: &k.cam}, nil, func(error) {})
		}
	case "swap":
		k.swapped = !k.swapped
	case "speaker":
		k.onSpeaker = !k.onSpeaker
		if k.id != "" {
			c.routeCall(k)
		}
	}
	if c.call != nil {
		c.app.Update(c.callScreen())
	}
}

// routeCall puts the call's sound where the user chose (audio.route): the
// system lets an app route its own call while it is the call the user has,
// and puts the sound back on the earpiece when the call ends. Refused (a
// cellular call holds the sound; an older system wants the phone
// permission), the page goes back to where the sound stayed.
func (c *chat) routeCall(k *call) {
	on := k.onSpeaker
	route := map[bool]string{false: ui.RouteEarpiece, true: ui.RouteSpeaker}[on]
	c.app.Go(ui.CapAudioRoute, ui.AudioRouteArgs{Route: route}, nil, func(err error) {
		if err == nil || c.call != k || k.onSpeaker != on {
			return
		}
		k.onSpeaker = !on
		c.app.Toast(tr.T("Cannot switch the sound: %v", sdk.Reason(err)))
		c.app.Update(c.callScreen())
	})
}

// onCallRoute: the system says where the call's sound is now
// (ui.EventAudioRoute), as it took the route back or gave it back.
func (c *chat) onCallRoute(route string) {
	c.call.onSpeaker = route == ui.RouteSpeaker
	c.app.Update(c.callScreen())
}

// callDropped: the system ended the call (the media service that carried
// it went away), for the reason why.
func (c *chat) callDropped(why string) {
	k := c.call
	c.call = nil
	close(k.stop)
	if c.app.Top() == "call" {
		c.app.Pop()
	}
	c.app.Toast(tr.T("Call dropped: %s", why))
	if cv := c.find(k.peer); cv != nil {
		c.append(cv, "me", tr.T("[Video call %s]", clock(time.Since(k.started))), "")
	}
	c.app.Update(c.listScreen())
}

func (c *chat) popped(id string) {
	if strings.HasPrefix(id, "chat:") {
		kept := c.keepDraft()
		c.open, c.typed, c.typedInit = "", "", ""
		if kept {
			c.app.Update(c.listScreen())
		}
	}
	if id == "rec" {
		c.stopRec()
	}
}

func voiceClock(s int) string {
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// voiceSecs is a sent recording's length as its bubble and the peer show
// it: whole seconds, rounded down but never 0 (as messengers show 1").
func voiceSecs(frames int) int {
	return max(1, frames/audio.Rate)
}

// silentPeak: a decoded message whose loudest sample is below -60 dBFS has
// no sound in it (Opus gives a silent recording back a few steps off zero).
const silentPeak = 32768 / 1000

// loudness is a decoded message's peak for the log, or that it is silent.
func loudness(pcm []int16) string {
	peak := 0
	for _, v := range pcm {
		peak = max(peak, int(v), -int(v))
	}
	if peak < silentPeak {
		return fmt.Sprintf("silent (peak %d)", peak)
	}
	return fmt.Sprintf("peak %.0f dBFS", 20*math.Log10(float64(peak)/32768))
}

func (c *chat) recScreen() ui.Screen {
	r := c.rec
	s := ui.Screen{ID: "rec", Title: tr.T("Voice message"), Center: "sendvoice", Right: "cancel", Actions: []ui.Action{
		{ID: "sendvoice", Label: tr.T("Send")},
		{ID: "cancel", Label: tr.T("Cancel")},
	}}
	if r == nil {
		return s
	}
	status := sdk.Styled(ui.StyleAccent, tr.T("Recording…"))
	if r.interrupted {
		status = sdk.Styled(ui.StyleWarn, tr.T("Recording stopped: the system stops recording when the app leaves the foreground"))
	}
	s.Body = []ui.Node{
		sdk.Styled(ui.StyleBig, voiceClock(len(r.pcm)/audio.Rate)),
		status,
		sdk.Progress("", float64(len(r.pcm))/maxVoice, tr.T("At most 1:00")),
		sdk.Styled(ui.StyleDim, tr.T("OK sends · Back cancels · to %s", r.cv.name)),
	}
	return s
}

func (c *chat) startRec(cv *convo) {
	c.app.GoAudio(ui.CapAudioRecord, tr.T("Voice message"), func(s *sdk.AudioStream, err error) {
		if err != nil {
			c.app.Toast(tr.T("Cannot record: %v", sdk.Reason(err)))
			return
		}
		c.stopRec()
		c.rec = &recorder{cv: cv, s: s, done: make(chan struct{})}
		c.app.Push(c.recScreen())
		done := c.rec.done
		go func() {
			t := time.NewTicker(100 * time.Millisecond)
			defer t.Stop()
			for {
				select {
				case <-done:
					return
				case <-t.C:
					c.app.Post(func() {
						if c.rec != nil && c.rec.done == done {
							before := len(c.rec.pcm) / audio.Rate
							c.pumpRec()
							if len(c.rec.pcm) >= maxVoice {
								c.sendVoice()
							} else if len(c.rec.pcm)/audio.Rate != before {
								c.app.Update(c.recScreen())
							}
						}
					})
				}
			}
		}()
	})
}

func (c *chat) pumpRec() {
	r := c.rec
	if r == nil || r.s.Ring == nil {
		return
	}
	buf := make([]int16, audio.Rate/5)
	for {
		n := r.s.Ring.Read(buf)
		if n == 0 {
			return
		}
		r.pcm = append(r.pcm, buf[:n]...)
	}
}

// stopRec ends a recording without sending it.
func (c *chat) stopRec() {
	if c.rec == nil {
		return
	}
	close(c.rec.done)
	c.rec.s.Close()
	c.rec = nil
}

func (c *chat) sendVoice() {
	r := c.rec
	if r == nil {
		return
	}
	c.pumpRec()
	c.stopRec()
	c.app.Pop()
	if len(r.pcm) < audio.Rate/2 {
		c.app.Toast(tr.T("Too short"))
		return
	}
	// Stored as it would be uploaded: Ogg Opus, about a fiftieth of the PCM.
	path := filepath.Join(c.app.DataDir, fmt.Sprintf("voice-%d.opus", c.nextID+1))
	raw, err := voice.Encode(r.pcm)
	if err == nil {
		err = statefile.Write(path, raw, 0o600)
	}
	if err != nil {
		c.notSaved(err, tr.T("Saving failed: %v", err))
		return
	}
	secs := voiceSecs(len(r.pcm))
	c.addMsg(r.cv, &message{from: "me", text: tr.T("[Voice %s]", voiceClock(secs)), voice: path}, true)
	c.tell(r.cv, bot.Message{Kind: "voice", Secs: secs})
}

// sendPhoto lets the user pick a photo in the system picker; the app gets
// that one file (read-only), made smaller by the system for sending, to
// upload, and shows it by its media ID.
func (c *chat) sendPhoto(cv *convo) {
	go func() {
		var it ui.MediaItem
		n, err := c.app.CallFile(ui.CapMediaPick, ui.MediaArgs{Kind: ui.MediaImage, MaxSide: ui.PhotoSendSide}, &it, func(f *os.File) (int64, error) {
			return io.Copy(io.Discard, f)
		})
		c.app.Post(func() {
			if err != nil {
				if !ui.Cancelled(err) {
					c.app.Toast(tr.T("Cannot send the photo: %v", sdk.Reason(err)))
				}
				return
			}
			c.append(cv, "me", "", it.ID)
			if it.Original > 0 {
				c.app.Toast(tr.T("Photo sent (%d KB, the original is %d KB)", (n+1023)/1024, (it.Original+1023)/1024))
			} else {
				c.app.Toast(tr.T("Photo sent (%d KB)", (n+1023)/1024))
			}
			c.tell(cv, bot.Message{Kind: "photo"})
		})
	}()
}

// playVoice writes the recording into a playback ring as fast as it frees up.
func (c *chat) playVoice(m *message) {
	raw, err := os.ReadFile(m.voice)
	var pcm []int16
	if err == nil {
		pcm, err = voice.Decode(raw)
	}
	if err != nil {
		c.app.Toast(tr.T("The voice file is not available"))
		return
	}
	log.Printf("voice message: %d ms, %s", len(pcm)*1000/audio.Rate, loudness(pcm))
	c.app.GoAudio(ui.CapAudioStream, tr.T("Voice message"), func(s *sdk.AudioStream, err error) {
		if err != nil {
			c.app.Toast(tr.T("Cannot play: %v", sdk.Reason(err)))
			return
		}
		go func() {
			for off := 0; off < len(pcm); {
				off += s.Ring.Write(pcm[off:])
				if off < len(pcm) {
					time.Sleep(20 * time.Millisecond)
				}
			}
			s.Close()
		}()
	})
}

func (c *chat) tick() {
	if c.call != nil {
		c.app.Update(c.callScreen())
	}
}

// webLink is the first web address in a message.
func webLink(text string) string {
	for _, f := range strings.Fields(text) {
		if i := strings.Index(f, "http://"); i >= 0 {
			return f[i:]
		}
		if i := strings.Index(f, "https://"); i >= 0 {
			return f[i:]
		}
	}
	return ""
}

// readPage opens a page in reading mode (the web view's text side): the
// page is fetched and its main content extracted here, in the app's own
// sandbox, and shown as a doc, whose links the system puts in the menu.
func (c *chat) readPage(link string) {
	c.app.Toast(tr.T("Opening…"))
	go func() {
		page, err := func() (*reader.Page, error) {
			base, err := url.Parse(link)
			if err != nil {
				return nil, err
			}
			res, err := c.http.Get(link)
			if err != nil {
				return nil, err
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusOK {
				return nil, errors.New(tr.T("The page returned %d", res.StatusCode))
			}
			return reader.Extract(res.Body, base)
		}()
		c.app.Post(func() {
			if err != nil {
				c.app.Toast(tr.T("Cannot open it: %v", err))
				return
			}
			title := page.Title
			if title == "" {
				title = tr.T("Reader mode")
			}
			c.app.Push(ui.Screen{ID: "read", Title: title, Body: []ui.Node{
				{Kind: ui.KindDoc, Text: page.Markdown},
				sdk.Styled(ui.StyleDim, tr.T("Reader mode: only the main text; the links are in the menu")),
			}})
		})
	}()
}
