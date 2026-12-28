// Messages: the system's SMS app and, unless the user picked another, the
// default SMS app (32-messaging.md). Conversations (groups too) with their
// unread counts, a thread view with each message's delivery and a
// multimedia message's pictures, pictures to attach, a new-message form
// with the SMS part counter, search, deleting messages and conversations,
// the system's block list (numbers, prefixes, hidden and unknown callers,
// words) with the blocked folder, verification codes to copy, links to
// open, contact cards to add to Contacts, and the emergency alerts received; each
// conversation's draft, messages scheduled for later, and backups to and
// from Files. Messages live in phone-smsd; incoming ones become
// notifications the system posts for the default SMS app, and arrive here
// as "sms" events.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

type messages struct {
	app     *sdk.App
	threads []ui.SMSThread
	msgs    []ui.SMS // the open thread's newest, as far back as read
	thread  string   // the open thread's peer, "" on the list
	folder  string   // the open thread's folder ("" or blocked)
	name    string   // the open thread's contact
	blocked []string
	query   string
	// blockedOpen: the Blocked page is on the stack.
	blockedOpen bool
	// What the open compose inputs hold, for the part counter, and the
	// text the new-message form started with.
	draft, newBody, newInit string
	// draftInit: the text the thread's input started with (its saved
	// draft); savedDraft what phone-smsd keeps as its draft. newTo and
	// newToInit: the new-message form's recipients, as typed and as given.
	draftInit, savedDraft string
	newTo, newToInit      string
	// unsaved: drafts phone-smsd could not keep for want of space, by
	// threadKey, until their thread opens again and holds them; newKept
	// the new-message form's recipients and text, for the next form.
	unsaved map[string]string
	newKept [2]string
	// intent: the message.compose request the open thread answers.
	intent string
	// attach: the pictures picked for the open thread's next message.
	attach []ui.MediaItem
	// blocks: the system's block list (the Blocked page).
	blocks ui.BlockList
	// later: what the Send later page schedules.
	later *later
	// listFailed, threadFailed: the last read of the list, of the open
	// thread, failed; threads and msgs are what was read before.
	listFailed, threadFailed bool
	// alerts: what the Emergency alerts page shows; alertsOpen: it is on
	// the stack.
	alerts     []ui.SMSAlert
	alertsOpen bool
	// sending: messages sent that phone-smsd has not answered for yet;
	// sent numbers them.
	sending []outgoing
	sent    int
	// oldest, newest: the oldest and the newest message the open thread's
	// page carries (oldest "" until the page is made: its newest
	// threadPage; newest "" while it carries the newest); shown how many it
	// carried last, for when the oldest is deleted. wentBack: the page last
	// grew at its top, so it drops messages at its end when too long.
	// lineShown, laterShown: the "Earlier messages" line, the "Later
	// messages" line or what comes under it showed at the last view.
	oldest, newest        string
	shown                 int
	wentBack              bool
	lineShown, laterShown bool
	// more: the open thread has messages before those read (msgs);
	// blockedThreads: the Blocked page's conversations; blockedFailed:
	// the last read of them or of the block list failed.
	more           bool
	blockedThreads pagedList[ui.SMSThread]
	blockedFailed  bool
	// numbersPart, wordsPart, threadsPart: the parts of the blocked
	// numbers, words and conversations the Blocked page carries.
	numbersPart, wordsPart, threadsPart sdk.ListWindow
	// reading: the system reads a message of the open thread aloud.
	reading bool
	// list, hits: the part of the conversations, and of the search's hits,
	// their pages carry; found: the messages the search found;
	// findFailed: reading them failed.
	list       listWin
	hits       sdk.ListWindow
	found      pagedList[ui.SMS]
	findFailed bool
}

// pagedList is a list phone-smsd gives by pages, newest first (the Blocked
// page's conversations, the messages the search finds), as far as last
// read: the first stale of them read before the last change; more:
// phone-smsd may hold more after them.
type pagedList[T any] struct {
	list  []T
	stale int
	more  bool
}

// pager reads a paged list: page, limit entries after the one before
// names ("" from the newest) and offset more, newest first; key, the name
// of an entry for before; newer, how many come before an entry read by
// offset (0: phone-smsd or the Shell did not know offset).
type pager[T any] struct {
	page  func(before string, offset, limit int) ([]T, error)
	key   func(T) string
	newer func(T) int
}

// again reads p again after a change: it keeps the entries read up to
// listPage before from, the start of the part a page carries, as read
// before, and reads on from there (read). A first page not read leaves
// those read before.
func (p *pagedList[T]) again(r pager[T], from, want int) (bool, error) {
	list, stale, more := p.list, p.stale, p.more
	keep := min(len(list), max(0, from-listPage))
	p.list, p.stale, p.more = list[:keep:keep], keep, true
	read, err := p.read(r, from, want)
	if !read {
		p.list, p.stale, p.more = list, stale, more
	}
	return read, err
}

// read reads the entries after those read, readPage at a time, until want
// of them are read or phone-smsd has no more (a full page may have more
// after it), and again those read before a change once the part from
// from comes to them. After a change the first page is read by its place
// (offset); a phone-smsd or Shell that does not know offset gives the
// newest, and the list is read from there, as before. It says whether it
// read a page, and why it stopped short; a read failing leaves what was
// read, and the next view tries again.
func (p *pagedList[T]) read(r pager[T], from, want int) (bool, error) {
	read := false
	for p.more && len(p.list) < want {
		at := len(p.list)
		before, offset := "", 0
		if at > p.stale {
			before = r.key(p.list[at-1])
		} else {
			offset = at
		}
		got, err := r.page(before, offset, readPage)
		if err != nil {
			return read, err
		}
		read = true
		if at > 0 && offset == at && (len(got) == 0 || r.newer(got[0]) != at) {
			// The newest page (offset not known), or the list no longer
			// reaches there: from the newest.
			p.list, p.stale = nil, 0
			if len(got) == 0 {
				continue
			}
		}
		p.more = len(got) == readPage
		p.list = append(p.list, got...)
	}
	// As the part does when the list shrank under it: its last listPage.
	if n := len(p.list); n <= from {
		from = max(0, n-listPage)
	}
	for from < p.stale {
		at := max(0, p.stale-readPage)
		got, err := r.page("", at, p.stale-at)
		if err != nil {
			return read, err
		}
		read = true
		if len(got) != p.stale-at || at > 0 && r.newer(got[0]) != at {
			// Changed since, or not read by its place: from the newest.
			list, stale, more := p.list, p.stale, p.more
			p.list, p.stale, p.more = nil, 0, true
			ok, err := p.read(r, from, want)
			if !ok {
				p.list, p.stale, p.more = list, stale, more
			}
			return true, err
		}
		copy(p.list[at:], got)
		p.stale = at
	}
	return read, nil
}

// A thread's page carries its newest threadPage messages when it opens,
// and threadPage more before them each time the line above them, or one of
// the first threadAhead of them, comes on the screen (ui.Screen.View): the
// user scrolling up finds them there, and a long conversation's page stays
// small. Each key typed in its input sends the page again, and the Shell
// cuts a page at ui.MaxScreenNodes nodes, which took the newest messages
// and the input off a conversation of a thousand. Past threadWindow
// messages or threadNodes nodes (a message's pictures are nodes too) the
// page drops messages at the other end from where it grew; a "Later
// messages" line under them brings them back the same way, and goes to the
// newest when chosen. phone-smsd is read the same way (sms.list's Limit
// and Before): the newest threadWindow messages when the thread opens or
// goes to the newest, threadPage more before them when the page needs
// them, and after a change what the page shows and what comes after it.
const (
	threadPage   = 50
	threadAhead  = 10
	threadWindow = 200
	threadNodes  = 800
)

// The list of conversations, the search's hits and each of the Blocked
// page's lists carry listWindow of them at most: listPage more come in at
// a page's end when one of its last listAhead comes on the screen, and at
// its start when one of its first does (ui.Screen.View), those at the far
// end going. A phone that has had codes from another number every week
// for years holds over a thousand conversations, and one that blocked
// each spam number as it came as many blocked numbers and conversations;
// the Shell cuts a page at ui.MaxScreenNodes nodes, which left the rest
// out of reach, and each message that comes sends the page again. The
// search reads the messages it finds, and the Blocked page the blocked
// numbers' conversations, readPage at a time, newest first (sms.list's and
// sms.threads' Limit and Before), as far as listPage past the part its
// page carries: each key typed in the search read all of them, and each
// change on the Blocked page all the conversations.
const (
	listPage   = 100
	listAhead  = 20
	listWindow = 300
	readPage   = 200
)

// window is a page's part of a list as the list of conversations carries
// it, its lines named name-before and name-after ("before" and "after"
// with no name).
func window(name string) sdk.ListWindow {
	w := sdk.ListWindow{Page: listPage, Ahead: listAhead, Max: listWindow}
	if name != "" {
		w.BeforeName, w.AfterName = name+"-before", name+"-after"
	}
	return w
}

// listWin is the part of the conversations the list's page carries: from
// and to of the total (to 0: the first listPage), ids the node IDs of
// those it carries. It stays apart from sdk.ListWindow: as the list is
// read again it keeps to the conversations it carried (keepList), which
// a ListWindow has no way to.
type listWin struct {
	from, to, total int
	ids             []string
}

func (w *listWin) window() (int, int) {
	to := w.to
	if to == 0 {
		to = listPage
	}
	to = min(to, w.total)
	return min(w.from, to), to
}

// beforeID and afterID name the lines before and after the entries the
// page carries, with how many they stand for: a view of the page before
// it last changed names other lines.
func (w *listWin) beforeID() string {
	from, _ := w.window()
	return fmt.Sprintf("before:%d", from)
}

func (w *listWin) afterID() string {
	_, to := w.window()
	return fmt.Sprintf("after:%d", w.total-to)
}

// line is the dim line before (dir -1) or after (1) the entries the page
// carries, text saying how many are there; OK on it moves the part there,
// for renderers that send no view.
func (w *listWin) line(dir int, text string) ui.Node {
	id, act := w.afterID(), "list-after"
	if dir < 0 {
		id, act = w.beforeID(), "list-before"
	}
	return ui.Node{Kind: ui.KindItem, ID: id, Title: text, Style: ui.StyleDim,
		Actions: []ui.Action{{ID: act, Label: tr.T("Show them"), Primary: true}}}
}

// near: of a view whose first and last nodes are first and last, 1 when
// it nears the page's end and more come after, -1 its start and more come
// before, else 0.
func (w *listWin) near(first, last string) int {
	from, to := w.window()
	l, f := slices.Index(w.ids, last), slices.Index(w.ids, first)
	switch {
	case to < w.total && (last == w.afterID() || l >= 0 && from+l >= to-listAhead):
		return 1
	case from > 0 && (first == w.beforeID() || f >= 0 && f < listAhead):
		return -1
	}
	return 0
}

// move moves the part carried listPage entries on (dir 1) or back (-1).
func (w *listWin) move(dir int) {
	from, to := w.window()
	if dir > 0 {
		w.to = min(w.total, to+listPage)
		w.from = max(from, w.to-listWindow)
		return
	}
	w.from = max(0, from-listPage)
	w.to = min(to, w.from+listWindow)
}

// outgoing is a message sent and not answered for: its thread shows it
// as sending until phone-smsd lists it.
type outgoing struct {
	n          int
	peer, text string
	media      []ui.MediaItem
	at         int64 // when it was sent, Unix seconds (phone-smsd's clock)
}

// listed: x is o as phone-smsd lists it.
func (o outgoing) listed(x ui.SMS) bool {
	return x.Dir == "out" && x.At >= o.at && x.Text == o.text
}

// later is a message to schedule: to whom, what, and the page it came
// from (thread or new).
type later struct {
	to, text, from string
	media          []ui.MediaItem
}

func stamp(at int64) string {
	t := time.Unix(at, 0).In(sdk.Zone())
	if time.Since(t) < 24*time.Hour {
		return t.Format("15:04")
	}
	return t.Format("01-02")
}

func initial(s string) string {
	if r, _ := utf8.DecodeRuneInString(s); r != utf8.RuneError {
		return string(r)
	}
	return "?"
}

// counter is the compose field's part counter: characters left in the
// current SMS part and how many parts the text takes (GSM 7-bit 160 a part,
// 153 when split; UCS-2 for Chinese and emoji, 70 and 67).
func counter(text string) ui.Node {
	parts, left, _ := ui.SMSSegments(text)
	n := sdk.Styled(ui.StyleDim, "")
	n.ID = "counter"
	if parts > 0 {
		n.Text = tr.T("%d left · %d SMS", left, parts)
	}
	return n
}

// unavailable stands in for what phone-smsd did not answer: while it
// restarts every read fails, and an empty page would look like the
// messages were gone. Once it answers again the system sends the "sms"
// event, and refresh reads everything again.
func unavailable() ui.Node {
	return sdk.Styled(ui.StyleDim, tr.T("Messages are not available right now. They will show again by themselves."))
}

func (m *messages) loadThreads() {
	var threads []ui.SMSThread
	err := m.app.Call(ui.CapSMSThreads, ui.SMSListArgs{}, &threads)
	m.listFailed = err != nil
	if err == nil {
		m.keepList(threads)
		m.threads = threads
	}
}

// keepList keeps the part of the conversations the list's page carries
// where it is as they are read again (threads): at the first one it
// carried that is still there with no new message or draft, as a
// conversation coming at the top would move it down a place, and one it
// carried going to the top would take it there. A part at the top stays
// there, so what comes in shows.
func (m *messages) keepList(threads []ui.SMSThread) {
	w := &m.list
	from, to := w.window()
	if w.total = len(threads); w.total <= listPage {
		w.from, w.to = 0, 0
		return
	}
	if from == 0 {
		return
	}
	at := min(from, max(0, w.total-(to-from)))
	for _, old := range m.threads[from:to] {
		i := slices.IndexFunc(threads, func(t ui.SMSThread) bool { return t.Peer == old.Peer })
		if i >= 0 && threads[i].Last.ID == old.Last.ID && threads[i].DraftAt == old.DraftAt {
			at = i
			break
		}
	}
	w.from, w.to = at, at+to-from
}

func (m *messages) isBlocked(number string) bool {
	for _, b := range m.blocked {
		if b == number {
			return true
		}
	}
	return false
}

func (m *messages) who(t ui.SMSThread) string { return firstNonEmpty(t.Name, peerText(t.Peer)) }

// peerText is a number, or a group's numbers, as the phone shows them.
func peerText(peer string) string {
	var out []string
	for _, p := range strings.FieldsFunc(peer, func(r rune) bool { return r == ',' || r == ';' }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, ui.NumberText(p))
		}
	}
	return strings.Join(out, ", ")
}

// group: the peer is several numbers.
func group(peer string) bool { return strings.ContainsAny(peer, ",;") }

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

func preview(s ui.SMS) string {
	text := body(s)
	switch {
	case s.Dir == "out" && s.State == ui.SMSFailed:
		return tr.T("Not sent: %s", text)
	case s.State == ui.SMSScheduled:
		return tr.T("Scheduled: %s", text)
	case s.Dir == "out":
		return tr.T("Me: %s", text)
	}
	return text
}

// threadPreview is a conversation's line in the list: its draft, else its
// last message.
func threadPreview(t ui.SMSThread) string {
	if t.Draft != "" {
		return tr.T("Draft: %s", strings.Join(strings.Fields(t.Draft), " "))
	}
	return preview(t.Last)
}

// threadKey is a conversation's key as phone-smsd makes it: a number's
// ui.NumberKey, a group's keys sorted and joined.
func threadKey(peer string) string {
	var keys []string
	for _, p := range strings.FieldsFunc(peer, func(r rune) bool { return r == ',' || r == ';' }) {
		if k := ui.NumberKey(strings.TrimSpace(p)); k != "" && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}

// draftOf is the saved draft of the conversation with peer.
func (m *messages) draftOf(peer string) string {
	k := threadKey(peer)
	for _, t := range m.threads {
		if t.Thread == k || t.Peer == peer {
			return t.Draft
		}
	}
	return ""
}

// saveDraft hands phone-smsd what the open thread's input holds, when it
// changed.
func (m *messages) saveDraft() {
	if m.thread == "" || m.folder != "" || m.draft == m.savedDraft {
		return
	}
	peer, text := m.thread, m.draft
	m.savedDraft = text
	m.app.Go(ui.CapSMSDraft, ui.SMSDraftArgs{Peer: peer, Text: text}, nil, func(err error) { m.draftNotKept(peer, text, err) })
}

// draftNotKept: a draft phone-smsd did not keep for want of space stays
// here, in its open thread (saved again when the thread is left) or in
// unsaved, and the system says so. Other failures are not shown, as
// before.
func (m *messages) draftNotKept(peer, text string, err error) {
	if !sdk.StorageFull(err) {
		return
	}
	if m.thread == peer && m.folder == "" {
		if m.savedDraft == text {
			m.savedDraft = m.draftOf(peer)
		}
	} else {
		if m.unsaved == nil {
			m.unsaved = map[string]string{}
		}
		m.unsaved[threadKey(peer)] = text
		m.app.Update(m.listScreen())
	}
	m.notKept(err, draftNotSaved())
}

// draftNotSaved is the app's own word for a draft phone-smsd did not keep
// for want of space, where the system cannot say.
func draftNotSaved() string {
	return tr.T("The phone's storage is full, so the draft was not saved. It stays here while Messages is open; free some space in Settings › My device › Storage.")
}

// notKept tells the user why what they wrote was not kept: for want of
// space what the system says (its dialog, else its sentence), else why.
func (m *messages) notKept(err error, why string) {
	if sdk.StorageFull(err) {
		if told, e := m.app.TellStorageFull(); e == nil {
			if !told.Shown {
				m.app.Toast(told.Text)
			}
			return
		}
	}
	m.app.Toast(why)
}

// zoneName is the phone's time zone (the system keeps the app's clock in
// it), "" when the app does not know its name.
func zoneName() string {
	if z := sdk.Zone().String(); z != "Local" && z != "UTC" {
		return z
	}
	return ""
}

// dueText is when a scheduled message goes, on the phone's clock now and,
// when the phone has moved to another zone since, on the clock it was
// picked on.
func dueText(x ui.SMS) string {
	t := time.Unix(x.Due, 0).In(sdk.Zone())
	s := t.Format("2006-01-02 15:04")
	if x.Zone != "" && x.Zone != zoneName() {
		if loc, err := time.LoadLocation(x.Zone); err == nil {
			s += " (" + t.In(loc).Format("15:04") + " " + x.Zone + ")"
		}
	}
	return s
}

// body is a message's text in one line: a multimedia message's subject
// and text, or what it holds.
func body(s ui.SMS) string {
	text := strings.Join(strings.Fields(strings.TrimSpace(s.Subject+" "+s.Text)), " ")
	if s.Kind != ui.SMSKindMMS {
		return s.Text
	}
	switch s.MMS {
	case ui.MMSPending, ui.MMSDownloading:
		return tr.T("Multimedia message, downloading…")
	case ui.MMSFailed:
		return tr.T("Multimedia message, not downloaded")
	case ui.MMSExpired:
		return tr.T("Multimedia message, expired at the operator")
	}
	if text != "" {
		return text
	}
	for _, p := range s.Parts {
		if strings.HasPrefix(p.Type, "image/") {
			return tr.T("Picture")
		}
	}
	return tr.T("Multimedia message")
}

func threadActions(who string) []ui.Action {
	return []ui.Action{
		{ID: ui.ActionOpen, Label: tr.T("Open"), Primary: true},
		{ID: "delete-thread", Label: tr.T("Delete conversation"), Key: "d", Group: ui.GroupDanger,
			Confirm: tr.T("Delete the whole conversation with %s?", who)},
		{ID: "block", Label: tr.T("Block number"), Key: "b",
			Confirm: tr.T("Block %s? Its messages then go to Blocked, without a notification.", who)},
	}
}

func (m *messages) listScreen() ui.Screen {
	w := &m.list
	w.total = len(m.threads)
	s := ui.Screen{ID: "list", Title: tr.T("Messages"), Right: "new", View: w.total > listPage, Actions: []ui.Action{
		{ID: "new", Label: tr.T("New message"), Key: "n"},
		{ID: "search", Label: tr.T("Search"), Key: "s"},
		{ID: "blocked", Label: tr.T("Blocked"), Key: "k"},
		{ID: "alerts", Label: tr.T("Emergency alerts"), Key: "e"},
		{ID: "backup", Label: tr.T("Back up to Files"), Key: "f"},
		{ID: "restore", Label: tr.T("Restore from Files"), Key: "r"},
	}}
	from, to := w.window()
	switch {
	case from > 0:
		s.Body = append(s.Body, w.line(-1, tr.T("%d conversations before these", from)))
	case s.View:
		// A page asking what shows keeps the first node with an ID that
		// showed where it was, at its top too (22-developer-api.md §2,
		// update): a conversation coming at the top shows under this line
		// instead of above the screen.
		s.Body = append(s.Body, ui.Node{Kind: ui.KindSection, ID: "all", Text: tr.T("Conversations (%d)", w.total)})
	}
	w.ids = w.ids[:0]
	for _, t := range m.threads[from:to] {
		if text, ok := m.unsaved[threadKey(t.Peer)]; ok {
			t.Draft = text
		}
		n := ui.Node{Kind: ui.KindItem, ID: "t:" + t.Peer, Icon: initial(m.who(t)), Title: m.who(t), Subtitle: threadPreview(t),
			Trailing: stamp(max(t.Last.At, t.DraftAt)), Actions: threadActions(m.who(t))}
		if t.Unread > 0 {
			n.Badge = fmt.Sprint(t.Unread)
		}
		w.ids = append(w.ids, n.ID)
		s.Body = append(s.Body, n)
	}
	if to < w.total {
		s.Body = append(s.Body, w.line(1, tr.T("%d more conversations", w.total-to)))
	}
	if len(m.threads) == 0 {
		empty := sdk.Styled(ui.StyleDim, tr.T("No messages. Press the right soft key to write one."))
		if m.listFailed {
			empty = unavailable()
		}
		s.Body = append(s.Body, empty)
	}
	return s
}

func (m *messages) stateLine(x ui.SMS) string {
	at := stamp(x.At)
	switch x.State {
	case ui.SMSScheduled:
		return tr.T("Scheduled · %s", dueText(x))
	case ui.SMSSending:
		return tr.T("Sending…")
	case ui.SMSSent:
		return tr.T("Sent · %s", at)
	case ui.SMSDelivered:
		return tr.T("Delivered · %s", at)
	case ui.SMSFailed:
		return tr.T("Not sent · %s", at)
	}
	return at
}

// shownPeer is the open thread's number as its messages carry it (the
// thread may have been opened by its key, the E.164 form).
func (m *messages) shownPeer() string {
	if group(m.thread) {
		return m.thread
	}
	for i := len(m.msgs) - 1; i >= 0; i-- {
		if m.msgs[i].Dir == "in" {
			return m.msgs[i].Peer
		}
	}
	if n := len(m.msgs); n > 0 {
		return m.msgs[n-1].Peer
	}
	return m.thread
}

// peerOf is the peer of the conversation with that key (a notification
// names its conversation by the key), as the conversation list has it.
func (m *messages) peerOf(key string) string {
	m.loadThreads()
	for _, t := range m.threads {
		if t.Thread == key {
			return t.Peer
		}
	}
	return key
}

func (m *messages) threadScreen() ui.Screen {
	who := firstNonEmpty(m.name, peerText(m.shownPeer()))
	s := ui.Screen{ID: "thread", Title: who, Bottom: true, Focus: "text", View: true, Actions: []ui.Action{
		// No letter, unlike the list's: d is each message's own Delete,
		// in the same menu while a message is focused.
		{ID: "delete-thread", Label: tr.T("Delete conversation"), Group: ui.GroupDanger,
			Confirm: tr.T("Delete the whole conversation with %s?", who)},
	}}
	if m.folder == "" {
		s.Actions = append([]ui.Action{{ID: "attach", Label: tr.T("Attach a picture"), Key: "p"}, {ID: "later", Label: tr.T("Send later"), Key: "t"}}, s.Actions...)
	}
	if !group(m.thread) {
		s.Actions = append([]ui.Action{{ID: ui.ActionCall, Label: tr.T("Call"), Key: "l"}}, s.Actions...)
		if len(m.msgs) > 0 && m.isBlocked(m.msgs[0].Thread) {
			s.Actions = append(s.Actions, ui.Action{ID: "unblock", Label: tr.T("Unblock number")})
		} else {
			s.Actions = append(s.Actions, ui.Action{ID: "block", Label: tr.T("Block number"), Key: "b",
				Confirm: tr.T("Block %s? Its messages then go to Blocked, without a notification.", who)})
		}
		if m.name == "" {
			s.Actions = append(s.Actions, ui.Action{ID: "save-number", Label: tr.T("Save number")})
		}
	}
	// First, without a letter key: a 9-key pad reaches it with OK alone.
	if _, ok := m.aloudTarget(""); ok {
		read := ui.Action{ID: "aloud", Label: tr.T("Read aloud")}
		if m.reading {
			read.Label = tr.T("Stop reading")
		}
		s.Actions = append([]ui.Action{read}, s.Actions...)
	}
	// Scheduled messages come after the others, in the order they go.
	var sched []ui.SMS
	for _, x := range m.msgs {
		if x.State == ui.SMSScheduled {
			sched = append(sched, x)
		}
	}
	from, to := m.shownFrom(), m.shownTo()
	var carried []ui.SMS
	var bubbles [][]ui.Node
	nodes := 0
	for _, x := range m.msgs[from:to] {
		if x.State != ui.SMSScheduled {
			b := m.bubble(x)
			carried, bubbles, nodes = append(carried, x), append(bubbles, b), nodes+len(b)
		}
	}
	first, last := 0, len(carried)
	for last-first > 1 && (last-first > threadWindow || nodes > threadNodes) {
		if m.wentBack {
			last--
			nodes -= len(bubbles[last])
		} else {
			nodes -= len(bubbles[first])
			first++
		}
	}
	earlier, after := m.older()+unscheduled(m.msgs[:from])+first, unscheduled(m.msgs[to:])+len(carried)-last
	m.oldest, m.newest, m.shown = "", "", last-first
	if first < last {
		m.oldest = carried[first].ID
		if after > 0 {
			m.newest = carried[last-1].ID
		}
	}
	if earlier > 0 {
		// A new ID with each count: what the Shell keeps in place as earlier
		// ones come in is the first message read, not this line, still the
		// first node (22-developer-api.md §2, update).
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: fmt.Sprintf("earlier:%d", earlier), Title: tr.T("Earlier messages: %d", earlier), Style: ui.StyleDim,
			Actions: []ui.Action{{ID: "earlier", Label: tr.T("Show them"), Primary: true}}})
	}
	for _, b := range bubbles[first:last] {
		s.Body = append(s.Body, b...)
	}
	if after > 0 {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: fmt.Sprintf("later:%d", after), Title: tr.T("Later messages: %d", after), Style: ui.StyleDim,
			Actions: []ui.Action{{ID: "newest", Label: tr.T("Newest"), Primary: true}}})
	}
	for _, o := range m.sending {
		if o.peer != m.thread || slices.ContainsFunc(m.msgs, o.listed) {
			continue
		}
		title := o.text
		if title == "" {
			title = tr.T("%d pictures attached", len(o.media))
		}
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: fmt.Sprint("o:", o.n), Style: ui.StyleBubbleOut, Title: title, Subtitle: tr.T("Sending…")})
	}
	sort.SliceStable(sched, func(i, j int) bool { return sched[i].Due < sched[j].Due })
	for _, x := range sched {
		s.Body = append(s.Body, m.bubble(x)...)
	}
	if len(m.msgs) == 0 && m.threadFailed {
		s.Body = append(s.Body, unavailable())
	}
	if m.folder == "" {
		if len(m.attach) > 0 {
			s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "attached", Icon: "+", Title: tr.T("%d pictures attached", len(m.attach)),
				Actions: []ui.Action{{ID: "unattach", Label: tr.T("Remove all"), Primary: true}}})
		}
		s.Body = append(s.Body, ui.Node{Kind: ui.KindInput, ID: "text", Placeholder: tr.T("Message text"), Submit: "send", Clear: true, Live: true, Value: m.draftInit})
		if len(m.attach) > 0 || group(m.thread) {
			s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Multimedia message")))
		} else {
			s.Body = append(s.Body, counter(m.draft))
		}
	}
	return s
}

// older is how many of the open thread's messages come before those read:
// its count in the conversation list less those (its scheduled ones come
// with the newest); one while phone-smsd may have more and the list does
// not have it.
func (m *messages) older() int {
	if !m.more {
		return 0
	}
	list := m.threads
	if m.folder != "" {
		list = m.blockedThreads.list
	}
	k := threadKey(m.thread)
	for _, t := range list {
		if t.Thread == k || t.Peer == m.thread {
			return max(t.Count-len(m.msgs), 0)
		}
	}
	return 1
}

// unscheduled counts the messages of msgs that are not scheduled.
func unscheduled(msgs []ui.SMS) int {
	n := 0
	for _, x := range msgs {
		if x.State != ui.SMSScheduled {
			n++
		}
	}
	return n
}

// shownFrom is where in the open thread's messages its page starts: at
// the message it started at before, else as many messages before its end
// as it carried (threadPage at least). Scheduled messages go at its end
// wherever they are.
func (m *messages) shownFrom() int {
	to := m.shownTo()
	if m.oldest != "" {
		if i := slices.IndexFunc(m.msgs[:to], func(x ui.SMS) bool { return x.ID == m.oldest }); i >= 0 {
			return i
		}
	}
	return m.back(to, max(m.shown, threadPage))
}

// shownTo is where in the open thread's messages its page ends: after the
// message it ended at before, else at the newest.
func (m *messages) shownTo() int {
	if m.newest != "" {
		if i := slices.IndexFunc(m.msgs, func(x ui.SMS) bool { return x.ID == m.newest }); i >= 0 {
			return i + 1
		}
	}
	return len(m.msgs)
}

// ahead is where in the open thread's messages the n that are not
// scheduled after start end.
func (m *messages) ahead(start, n int) int {
	i := start
	for i < len(m.msgs) && n > 0 {
		if m.msgs[i].State != ui.SMSScheduled {
			n--
		}
		i++
	}
	return i
}

// back is where in the open thread's messages the n that are not
// scheduled before end start.
func (m *messages) back(end, n int) int {
	i := end
	for i > 0 && n > 0 {
		i--
		if m.msgs[i].State != ui.SMSScheduled {
			n--
		}
	}
	return i
}

// viewed: the open thread's page shows one of the first threadAhead
// messages on it, or the line above them came on the screen, so the user
// nears its top: the messages before come in ahead of them; the same at
// its end with the line under them (and what comes under that). A line
// staying on the screen (the focus on it) brings no more. The list's, the
// search's and the Blocked page's lists move along their entries as their
// ends come near.
func (m *messages) viewed(e sdk.ViewEvent) {
	switch e.Screen {
	case "list":
		if dir := m.list.near(e.First, e.Last); dir != 0 {
			m.moveList(dir)
		}
		return
	case "search":
		if m.hits.View(e) {
			m.readFound()
			m.app.Update(m.searchScreen())
		}
		return
	case "blocked":
		// Each list takes the view: one showing the end of one list and
		// the start of the next moves both.
		moved := false
		for _, w := range m.blockedParts() {
			moved = w.View(e) || moved
		}
		if m.readBlocked() || moved {
			m.app.Update(m.blockedPage())
		}
		return
	}
	if e.Screen != "thread" || m.thread == "" {
		return
	}
	line := strings.HasPrefix(e.First, "earlier:")
	near := line && !m.lineShown
	m.lineShown = line
	from, to := m.shownFrom(), m.shownTo()
	n := 0
	for _, x := range m.msgs[from:to] {
		if near || n == threadAhead {
			break
		}
		if x.State != ui.SMSScheduled {
			near = e.First == "m:"+x.ID
			n++
		}
	}
	nearEnd, under := false, false
	if m.newest != "" {
		nearEnd, under = m.atEnd(e.Last, from, to)
	}
	nearEnd = nearEnd || under && !m.laterShown
	m.laterShown = under
	switch {
	case near:
		m.earlier()
	case nearEnd:
		m.newer()
	}
}

// moveList moves the part of the conversations the list's page carries
// on (dir 1) or back (-1), and shows the page again.
func (m *messages) moveList(dir int) {
	m.list.move(dir)
	m.app.Update(m.listScreen())
}

// blockedParts are the parts of its lists the Blocked page carries, in
// the page's order.
func (m *messages) blockedParts() []*sdk.ListWindow {
	return []*sdk.ListWindow{&m.numbersPart, &m.wordsPart, &m.threadsPart}
}

// blockedMoved: e was OK on a line of one of the Blocked page's lists,
// which moved its part there.
func (m *messages) blockedMoved(e sdk.ActionEvent) bool {
	for _, w := range m.blockedParts() {
		if w.Action(e) {
			return true
		}
	}
	return false
}

// atEnd: node, the last on the open thread's page that shows, is one of
// the last threadAhead messages it carries (from, to), or comes under them:
// the "Later messages" line, a message sending or scheduled, the input.
func (m *messages) atEnd(node string, from, to int) (near, under bool) {
	if node == "" || strings.HasPrefix(node, "earlier:") {
		return false, false
	}
	id := msgOf(node)
	if id == "" {
		return false, true
	}
	i := slices.IndexFunc(m.msgs, func(x ui.SMS) bool { return x.ID == id })
	switch {
	case i < 0:
		return false, false
	case m.msgs[i].State == ui.SMSScheduled:
		return false, true
	case i < from || i >= to:
		return false, false
	}
	return unscheduled(m.msgs[i:to]) <= threadAhead, false
}

// msgOf is the message a node of a thread's page belongs to: its bubble
// m:<id>, a picture img:<id>:<n> or card card:<id>:<n> of it; "" for
// another node.
func msgOf(node string) string {
	if id, ok := strings.CutPrefix(node, "m:"); ok {
		return id
	}
	for _, p := range []string{"img:", "card:"} {
		if rest, ok := strings.CutPrefix(node, p); ok {
			if i := strings.LastIndexByte(rest, ':'); i >= 0 {
				return rest[:i]
			}
		}
	}
	return ""
}

// aloudTarget is the message Read aloud reads: the one node belongs to (a
// bubble, a picture of it), else the open thread's newest, not one that
// waits to be sent later.
func (m *messages) aloudTarget(node string) (ui.SMS, bool) {
	id := msgOf(node)
	newest := -1
	for i, x := range m.msgs {
		if id != "" && x.ID == id {
			return x, true
		}
		if x.State != ui.SMSScheduled {
			newest = i
		}
	}
	if newest < 0 {
		return ui.SMS{}, false
	}
	return m.msgs[newest], true
}

// sender is who sent x, as Read aloud says it first.
func (m *messages) sender(x ui.SMS) string {
	if x.Dir == "out" {
		return tr.T("Me")
	}
	if group(m.thread) {
		return firstNonEmpty(x.Name, ui.NumberText(x.Peer))
	}
	return firstNonEmpty(x.Name, m.name, peerText(m.shownPeer()))
}

// readAloud has the system read the message on node aloud, its sender's
// name first, through its speech service (speech.say); pressed again it
// stops. Back stops it too (the Shell), and it ends by itself; either way
// a "speech" event comes.
func (m *messages) readAloud(node string) {
	if m.reading {
		m.reading = false
		m.app.Go(ui.CapSpeechStop, nil, nil, nil)
		m.app.Update(m.threadScreen())
		return
	}
	x, ok := m.aloudTarget(node)
	if !ok {
		return
	}
	var res ui.SpeechRes
	m.app.Go(ui.CapSpeechSay, ui.SpeechArgs{From: m.sender(x), Text: body(x)}, &res, func(err error) {
		switch {
		case err == nil:
			m.reading = m.thread != ""
		case strings.HasSuffix(err.Error(), ui.ErrSpeechInCall):
			m.app.Toast(tr.T("Messages are not read aloud during a call"))
		default:
			m.app.Toast(tr.T("Failed: %v", sdk.Reason(err)))
		}
		if m.thread != "" {
			m.app.Update(m.threadScreen())
		}
	})
}

// earlier puts threadPage more of the open thread's messages on its page,
// before those it carries, read first when fewer are.
func (m *messages) earlier() {
	more := m.more
	if m.more && len(m.msgs) > 0 && unscheduled(m.msgs[:m.shownFrom()]) < threadPage {
		m.read(m.msgs[0].ID, threadPage)
	}
	from := m.shownFrom()
	if unscheduled(m.msgs[:from]) == 0 {
		if m.more != more {
			m.app.Update(m.threadScreen())
		}
		return
	}
	m.oldest, m.wentBack = m.msgs[m.back(from, threadPage)].ID, true
	m.app.Update(m.threadScreen())
}

// newer puts threadPage more of the open thread's messages on its page,
// after those it carries.
func (m *messages) newer() {
	if m.newest == "" {
		return
	}
	i := m.ahead(m.shownTo(), threadPage)
	m.newest, m.wentBack = "", false
	if unscheduled(m.msgs[i:]) > 0 {
		m.newest = m.msgs[i-1].ID
	}
	m.app.Update(m.threadScreen())
}

// toNewest shows the open thread from its newest messages, read again,
// its input focused, as when it opened.
func (m *messages) toNewest() {
	m.oldest, m.newest, m.shown, m.wentBack = "", "", 0, false
	old := m.msgs
	if m.msgs = nil; !m.read("", threadWindow) {
		m.msgs = old
	}
	m.app.Replace(m.threadScreen())
}

// bubble is a message in the thread: its text (in a group, who sent it),
// then its pictures and other parts.
func (m *messages) bubble(x ui.SMS) []ui.Node {
	sub := m.stateLine(x)
	if x.Dir == "in" && len(x.Members) > 1 {
		sub = firstNonEmpty(x.Name, ui.NumberText(x.Peer)) + " · " + sub
	}
	n := ui.Node{Kind: ui.KindItem, ID: "m:" + x.ID, Style: ui.StyleBubbleIn, Title: body(x), Subtitle: sub}
	if x.Dir == "out" {
		n.Style = ui.StyleBubbleOut
	}
	if x.State == ui.SMSFailed {
		n.Actions = append(n.Actions, ui.Action{ID: "resend", Label: tr.T("Resend"), Primary: true})
	}
	if x.State == ui.SMSScheduled {
		n.Actions = append(n.Actions, ui.Action{ID: "send-now", Label: tr.T("Send now"), Primary: true},
			ui.Action{ID: "delete", Label: tr.T("Cancel sending"), Key: "x", Group: ui.GroupDanger, Confirm: tr.T("Cancel this scheduled message?")})
	}
	if x.MMS == ui.MMSFailed || (x.MMS == ui.MMSPending && x.Folder != "") {
		n.Actions = append(n.Actions, ui.Action{ID: "download", Label: tr.T("Download"), Primary: true})
	}
	if x.Code != "" {
		n.Actions = append(n.Actions, ui.Action{ID: "copy-code", Label: tr.T("Copy code %s", x.Code), Key: "c", Primary: x.State != ui.SMSFailed})
	}
	if x.Flash {
		n.Badge = tr.T("Flash")
	}
	// Blocked messages' links stay shut: the system finds no message there.
	if m.folder == "" {
		n.Actions = append(n.Actions, linkActions(x)...)
	}
	n.Actions = append(n.Actions, ui.Action{ID: "copy", Label: tr.T("Copy text"), Key: "y"},
		ui.Action{ID: "delete", Label: tr.T("Delete"), Key: "d", Group: ui.GroupDanger, Confirm: tr.T("Delete this message?")})
	out := []ui.Node{n}
	for i, p := range x.Parts {
		switch {
		case p.Media != "":
			out = append(out, ui.Node{Kind: ui.KindImage, ID: fmt.Sprintf("img:%s:%d", x.ID, i), Src: p.Media, Rows: 8, Label: tr.T("Picture · %s", p.Name)})
		case vcard(p) && p.Local:
			out = append(out, ui.Node{Kind: ui.KindItem, ID: fmt.Sprintf("card:%s:%d", x.ID, i), Icon: "+", Title: tr.T("Contact card: %s", firstNonEmpty(p.Name, p.Type)),
				Actions: []ui.Action{{ID: "add-card", Label: tr.T("Add contact"), Primary: true}}})
		case p.Text == "":
			out = append(out, sdk.Styled(ui.StyleDim, tr.T("Attachment: %s (%s, %d KB)", firstNonEmpty(p.Name, p.Type), p.Type, (p.Size+1023)/1024)))
		}
	}
	return out
}

// vcard: a part is a contact card.
func vcard(p ui.SMSPart) bool {
	t := strings.ToLower(p.Type)
	return t == ui.SMSTypeVCard || t == ui.SMSTypeXVCard || strings.HasSuffix(strings.ToLower(p.Name), ".vcf")
}

// loadThread reads the open thread: its newest threadWindow messages when
// none are read, else again what its page shows and what comes after it;
// a page further back than the newest gets what it shows and the newest
// read instead (what came between does not show).
func (m *messages) loadThread() {
	ok := false
	switch from, to := m.shownFrom(), m.shownTo(); {
	case len(m.msgs) == 0:
		ok = m.read("", threadWindow)
	case m.newest != "" && to < len(m.msgs):
		ok = m.read(m.msgs[to].ID, max(to-from, 1))
		ok = m.read("", threadPage+len(m.msgs)-unscheduled(m.msgs)) || ok
	default:
		ok = m.read("", len(m.msgs)-from+threadPage)
	}
	if ok {
		m.name = ""
		if len(m.msgs) > 0 {
			m.name = m.msgs[len(m.msgs)-1].Name
		}
	}
	m.loadBlocked()
}

// read asks phone-smsd for the open thread's n messages before the read
// one before ("" its newest n), and puts them in the place of the read
// ones from the first of them up to before. Fewer than n reach the
// thread's first message; a first one not read yet (more than n came, or
// came in between) takes the place of all read before it.
func (m *messages) read(before string, n int) bool {
	end := len(m.msgs)
	if before != "" {
		if end = slices.IndexFunc(m.msgs, func(x ui.SMS) bool { return x.ID == before }); end < 0 {
			return false
		}
	}
	var got []ui.SMS
	err := m.app.Call(ui.CapSMSList, ui.SMSListArgs{Peer: m.thread, Folder: m.folder, Limit: n, Before: before}, &got)
	if m.threadFailed = err != nil; err != nil {
		return false
	}
	start := 0
	if len(got) < n {
		m.more = false
	} else if i := slices.IndexFunc(m.msgs[:end], func(x ui.SMS) bool { return x.ID == got[0].ID }); i >= 0 {
		start = i
	} else {
		m.more = true
	}
	m.msgs = slices.Concat(m.msgs[:start], got, m.msgs[end:])
	return true
}

func (m *messages) loadBlocked() {
	var blocked []string
	if m.app.Call(ui.CapSMSBlocked, nil, &blocked) == nil {
		m.blocked = blocked
	}
}

// openThread shows the thread with show (the app's Push, Replace or Update)
// once it is loaded: the loading takes round trips to the SMS service, and
// the page under it must not show meanwhile.
func (m *messages) openThread(peer, folder string, show func(ui.Screen)) {
	m.thread, m.folder = peer, folder
	m.draft = ""
	if folder == "" {
		m.draft = m.draftOf(peer)
	}
	m.draftInit, m.savedDraft = m.draft, m.draft
	if text, ok := m.unsaved[threadKey(peer)]; ok && folder == "" {
		delete(m.unsaved, threadKey(peer))
		m.draft, m.draftInit = text, text
	}
	m.msgs, m.name, m.more = nil, "", false
	m.oldest, m.newest, m.shown, m.wentBack, m.lineShown, m.laterShown = "", "", 0, false, false, false
	_ = m.app.Call(ui.CapSMSRead, ui.PeerArgs{Peer: peer}, nil)
	m.loadThread()
	show(m.threadScreen())
}

// send sends a message now or, with at (Unix seconds), at that time.
func (m *messages) send(to, text string, media []ui.MediaItem, at int64, done func(error)) bool {
	to, text = strings.TrimSpace(to), strings.TrimSpace(text)
	if to == "" || (text == "" && len(media) == 0) {
		m.app.Toast(tr.T("Enter a number and a message"))
		return false
	}
	args := ui.SMSSendArgs{To: to, Text: text}
	if at != 0 {
		args.At, args.Zone = at, zoneName()
	}
	for _, it := range media {
		args.Media = append(args.Media, it.ID)
	}
	n := 0
	if at == 0 {
		m.sent++
		n = m.sent
		m.sending = append(m.sending, outgoing{n: n, peer: to, text: text, media: media, at: time.Now().Unix()})
	}
	m.app.Go(ui.CapSMSSend, args, nil, func(err error) {
		if n != 0 {
			m.answered(n, err)
		}
		if err != nil {
			m.notKept(err, tr.T("Sending failed: %v", sdk.Reason(err)))
		}
		if done != nil {
			done(err)
		}
	})
	return true
}

// answered ends message n's sending bubble. Refused before phone-smsd kept
// it (as a message not sent, to resend), its text and pictures go back to
// the thread's input if that is empty.
func (m *messages) answered(n int, err error) {
	i := slices.IndexFunc(m.sending, func(o outgoing) bool { return o.n == n })
	if i < 0 {
		return
	}
	o := m.sending[i]
	m.sending = slices.Delete(m.sending, i, i+1)
	if o.peer != m.thread {
		return
	}
	m.loadThread()
	if err != nil && !slices.ContainsFunc(m.msgs, o.listed) && m.draft == "" && len(m.attach) == 0 {
		m.draft, m.draftInit, m.attach = o.text, o.text, o.media
	}
	m.app.Update(m.threadScreen())
}

// openLater shows the Send later page for a message.
func (m *messages) openLater(l *later) {
	if strings.TrimSpace(l.to) == "" || (strings.TrimSpace(l.text) == "" && len(l.media) == 0) {
		m.app.Toast(tr.T("Enter a number and a message"))
		return
	}
	m.later = l
	t := sdk.Now().Add(time.Hour).Truncate(5 * time.Minute)
	s := ui.Screen{ID: "schedule", Title: tr.T("Send later"), Focus: "date", Right: "schedule-save",
		Actions: []ui.Action{{ID: "schedule-save", Label: tr.T("Schedule")}}, Body: []ui.Node{
			sdk.Styled(ui.StyleDim, tr.T("To %s: %s", peerText(l.to), strings.Join(strings.Fields(l.text), " "))),
			{Kind: ui.KindInput, ID: "date", Placeholder: tr.T("Date"), Keyboard: ui.KeyboardDate, Value: t.Format("2006-01-02")},
			{Kind: ui.KindInput, ID: "time", Placeholder: tr.T("Time"), Keyboard: ui.KeyboardTime, Value: t.Format("15:04")},
		}}
	if z := zoneName(); z != "" {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("On the clock of %s; it goes at that moment even if the phone is in another time zone by then", z)))
	}
	s.Body = append(s.Body, sdk.Button("schedule", tr.T("Schedule"), "schedule-save"))
	m.app.Push(s)
}

// schedule sends the Send later page's message at the time picked on it.
func (m *messages) schedule(fields map[string]string) {
	l := m.later
	if l == nil {
		return
	}
	at, err := time.ParseInLocation("2006-01-02 15:04", strings.TrimSpace(fields["date"])+" "+strings.TrimSpace(fields["time"]), sdk.Zone())
	switch {
	case err != nil:
		m.app.Toast(tr.T("Pick a date and a time"))
		return
	case !at.After(sdk.Now()):
		m.app.Toast(tr.T("That time has passed"))
		return
	}
	m.send(l.to, l.text, l.media, at.Unix(), func(err error) {
		if err != nil {
			return
		}
		m.app.Toast(tr.T("Scheduled for %s", at.Format("2006-01-02 15:04")))
		m.later = nil
		m.app.Pop()
		if l.from == "new" {
			m.newBody = ""
			m.openThread(l.to, "", m.app.Replace)
			return
		}
		m.draft, m.draftInit, m.savedDraft, m.attach = "", "", "", nil
		m.loadThread()
		m.app.Replace(m.threadScreen())
	})
}

// pick lets the user choose a picture in the system's picker for the open
// thread's next message.
func (m *messages) pick() {
	if len(m.attach) >= ui.MaxMMSMedia {
		m.app.Toast(tr.T("At most %d pictures a message", ui.MaxMMSMedia))
		return
	}
	go func() {
		var it ui.MediaItem
		_, err := m.app.CallFile(ui.CapMediaPick, ui.MediaArgs{Kind: ui.MediaImage}, &it, func(f *os.File) (int64, error) { return 0, nil })
		m.app.Post(func() {
			if err != nil {
				if !ui.Cancelled(err) {
					m.app.Toast(tr.T("Failed: %v", sdk.Reason(err)))
				}
				return
			}
			m.attach = append(m.attach, it)
			if m.thread != "" {
				m.app.Update(m.threadScreen())
			}
		})
	}()
}

func (m *messages) openNew(body string) {
	to := ""
	if body == "" {
		to, body = m.newKept[0], m.newKept[1]
		m.newKept = [2]string{}
	}
	m.newInit, m.newBody = body, body
	m.newTo, m.newToInit = to, to
	m.app.Push(m.newScreen())
}

// newScreen keeps the inputs' starting text as their values: an update
// with another value would replace what the user typed.
func (m *messages) newScreen() ui.Screen {
	return ui.Screen{ID: "new", Title: tr.T("New message"), Focus: "to", Actions: []ui.Action{
		{ID: "pick", Label: tr.T("Choose a contact"), Key: "c"},
		{ID: "later", Label: tr.T("Send later"), Key: "t"},
	}, Body: []ui.Node{
		{Kind: ui.KindInput, ID: "to", Placeholder: tr.T("Recipient numbers, commas between them"), Keyboard: "phone", Accept: ",", Value: m.newToInit, Live: true},
		{Kind: ui.KindInput, ID: "body", Placeholder: tr.T("Message text"), Value: m.newInit, Live: true},
		counter(m.newBody),
		sdk.Button("send", tr.T("Send"), "send-new"),
	}}
}

// pickRecipient adds the number the user chooses in the system's contact
// picker to the new message's recipients.
func (m *messages) pickRecipient() {
	var c ui.Contact
	m.app.Go(ui.CapContactsPick, nil, &c, func(err error) {
		if err != nil {
			if !ui.Cancelled(err) {
				m.app.Toast(tr.T("Failed: %v", sdk.Reason(err)))
			}
			return
		}
		to := strings.TrimRight(strings.TrimSpace(m.newTo), ",; ")
		if to != "" {
			to += ", "
		}
		m.newTo, m.newToInit = to+c.Number, to+c.Number
		m.app.Update(m.newScreen())
	})
}

func (m *messages) searchScreen() ui.Screen {
	s := ui.Screen{ID: "search", Title: tr.T("Search"), Focus: "q", Body: []ui.Node{
		{Kind: ui.KindInput, ID: "q", Placeholder: tr.T("Words, a number or a name"), Live: true},
	}, Actions: []ui.Action{{ID: "open-first", Label: tr.T("Open"), Hidden: true}}}
	q := strings.ToLower(strings.TrimSpace(m.query))
	if q == "" {
		return s
	}
	if m.findFailed {
		s.Body = append(s.Body, unavailable())
		return s
	}
	names := m.named(q)
	total := len(names) + len(m.found.list)
	// OK in the field is OK on the first result (the hidden action names
	// it on the centre soft key), but only while there is one: else OK
	// goes on down the page, as in any field without a submit (the Shell
	// submits no empty field, so a submit there would name what OK does
	// not do).
	if total > 0 {
		s.Body[0].Submit = "open-first"
	}
	s.View = total > listPage
	// Until the oldest is read, how many there are is not known.
	found := tr.T("Found (%d)", total)
	if m.found.more {
		found = tr.T("Found (at least %d)", total)
	}
	s.Body = append(s.Body, sdk.Section(found))
	s.Body = append(s.Body, m.hits.Nodes(total, func(k int) ui.Node {
		var n ui.Node
		if k < len(names) {
			t := names[k]
			n = ui.Node{Kind: ui.KindItem, ID: "t:" + t.Peer, Icon: initial(m.who(t)), Title: m.who(t), Subtitle: preview(t.Last), Trailing: stamp(t.Last.At)}
		} else {
			// The messages found, each its own node: the Shell finds
			// the focus by its ID, and a number has many.
			x := m.found.list[k-len(names)]
			n = ui.Node{Kind: ui.KindItem, ID: "f:" + x.ID, Icon: initial(firstNonEmpty(x.Name, x.Peer)),
				Title: firstNonEmpty(x.Name, x.Peer), Subtitle: preview(x), Trailing: stamp(x.At)}
		}
		n.Actions = []ui.Action{{ID: ui.ActionOpen, Label: tr.T("Open"), Primary: true}}
		return n
	}, sdk.ListLines{
		Before: func(n int) string { return tr.T("%d results before these", n) },
		After: func(n int) string {
			if m.found.more {
				return tr.T("At least %d more results", n)
			}
			return tr.T("%d more results", n)
		},
		Label: tr.T("Show them"),
	})...)
	return s
}

// named are the conversations whose name holds q, the search's first
// results.
func (m *messages) named(q string) []ui.SMSThread {
	var names []ui.SMSThread
	for _, t := range m.threads {
		if strings.Contains(strings.ToLower(t.Name), q) {
			names = append(names, t)
		}
	}
	return names
}

// firstFound is the node of the search's first result ("" with none), the
// top one at the page's start, whichever part of the results the page
// carries now. Those read before the last change may not be the newest
// any more: the newest is read again.
func (m *messages) firstFound() string {
	q := strings.ToLower(strings.TrimSpace(m.query))
	if q == "" || m.findFailed {
		return ""
	}
	if names := m.named(q); len(names) > 0 {
		return "t:" + names[0].Peer
	}
	if m.found.stale > 0 {
		if got, err := m.foundPager(q).page("", 0, 1); err == nil {
			if len(got) == 0 {
				return ""
			}
			return "t:" + got[0].Peer
		}
	}
	if len(m.found.list) > 0 {
		return "f:" + m.found.list[0].ID
	}
	return ""
}

// foundPager reads the messages whose text or number holds q (sms.list).
func (m *messages) foundPager(q string) pager[ui.SMS] {
	return pager[ui.SMS]{
		page: func(before string, offset, limit int) ([]ui.SMS, error) {
			var got []ui.SMS
			err := m.app.Call(ui.CapSMSList, ui.SMSListArgs{Query: q, Limit: limit, Before: before, Offset: offset}, &got)
			slices.Reverse(got)
			return got, err
		},
		key:   func(x ui.SMS) string { return x.ID },
		newer: func(x ui.SMS) int { return x.Newer },
	}
}

// foundPart is the part of the messages found that the search's page
// carries from (to and listPage past it: as many as are to be read),
// after the conversations named q.
func (m *messages) foundPart(q string) (from, want int) {
	names := len(m.named(q))
	from, to := m.hits.Part()
	return max(0, from-names), max(to, listPage) + listPage - names
}

// find reads the messages the search finds for what it holds, from the
// newest as far back as the part of the results its page carries needs.
func (m *messages) find() {
	m.found, m.findFailed = pagedList[ui.SMS]{more: strings.TrimSpace(m.query) != ""}, false
	m.readFound()
}

// refind reads the messages the search finds again after a change, from
// listPage before the part of the results its page carries (pagedList.again).
// A first page not read keeps those read before for the next change, and
// the page says the messages are not available, as before.
func (m *messages) refind() {
	q := strings.ToLower(strings.TrimSpace(m.query))
	if q == "" {
		return
	}
	from, want := m.foundPart(q)
	read, err := m.found.again(m.foundPager(q), from, want)
	m.findFailed = !read && err != nil
}

// readFound reads the messages the search finds before those read,
// readPage at a time, until listPage of them are read past the part of the
// results the page carries or phone-smsd has no more (pagedList.read). A read
// failing after the first leaves what was read, and the next view tries
// again.
func (m *messages) readFound() {
	q := strings.ToLower(strings.TrimSpace(m.query))
	if q == "" {
		return
	}
	from, want := m.foundPart(q)
	if _, err := m.found.read(m.foundPager(q), from, want); err != nil {
		m.findFailed = len(m.found.list) == 0
	}
}

// blockedScreen reads the block list, and the blocked conversations again
// from listPage before the part the page carries (pagedList.again), and makes
// the Blocked page of them; a first page not read leaves those read
// before.
func (m *messages) blockedScreen() ui.Screen {
	var blocks ui.BlockList
	blocksErr := m.app.Call(ui.CapBlockList, nil, &blocks)
	if blocksErr == nil {
		m.blocks = blocks
	}
	m.blocked = m.blocks.Numbers
	from, to := m.threadsPart.Part()
	read, _ := m.blockedThreads.again(m.blockedPager(), from, max(to, listPage)+listPage)
	m.blockedFailed = blocksErr != nil || !read
	return m.blockedPage()
}

// blockedPager reads the blocked numbers' conversations (sms.threads).
func (m *messages) blockedPager() pager[ui.SMSThread] {
	return pager[ui.SMSThread]{
		page: func(before string, offset, limit int) ([]ui.SMSThread, error) {
			got := []ui.SMSThread{}
			err := m.app.Call(ui.CapSMSThreads, ui.SMSListArgs{Folder: ui.SMSFolderBlocked, Limit: limit, Before: before, Offset: offset}, &got)
			return got, err
		},
		key:   func(t ui.SMSThread) string { return t.Thread },
		newer: func(t ui.SMSThread) int { return t.Newer },
	}
}

// readBlocked reads the blocked numbers' conversations after those read
// until listPage of them are read past the part of them the Blocked page
// carries (pagedList.read). It says whether it read a page.
func (m *messages) readBlocked() bool {
	from, to := m.threadsPart.Part()
	read, _ := m.blockedThreads.read(m.blockedPager(), from, max(to, listPage)+listPage)
	return read
}

// blockedPage is the Blocked page of what was last read: of each list,
// the part that follows the screen.
func (m *messages) blockedPage() ui.Screen {
	numbers, words, threads := m.blocks.Numbers, m.blocks.Words, m.blockedThreads.list
	onOff := map[bool]string{true: tr.T("On"), false: tr.T("Off")}
	s := ui.Screen{ID: "blocked", Title: tr.T("Blocked"), Actions: []ui.Action{
		{ID: "block-number", Label: tr.T("Block a number"), Key: "a"},
		{ID: "block-word", Label: tr.T("Block a word"), Key: "w"},
		{ID: "toggle-hidden", Label: tr.T("Block hidden numbers: %s", onOff[m.blocks.Hidden]), Key: "h"},
		{ID: "toggle-unknown", Label: tr.T("Block numbers not in Contacts: %s", onOff[m.blocks.Unknown]), Key: "u"},
	}}
	s.View = max(len(numbers), len(words), len(threads)) > listPage
	if m.blockedFailed {
		s.Body = append(s.Body, unavailable())
	}
	s.Body = append(s.Body, sdk.Section(tr.T("Blocked numbers (%d)", len(numbers))))
	s.Body = append(s.Body, m.numbersPart.Nodes(len(numbers), func(i int) ui.Node {
		b := numbers[i]
		title := ui.NumberText(b)
		if p, ok := strings.CutSuffix(b, "*"); ok {
			title = tr.T("Numbers starting with %s", p)
		}
		return ui.Node{Kind: ui.KindItem, ID: "b:" + b, Title: title,
			Actions: []ui.Action{{ID: "unblock", Label: tr.T("Unblock"), Primary: true}}}
	}, sdk.ListLines{
		Before: func(n int) string { return tr.T("%d numbers before these", n) },
		After:  func(n int) string { return tr.T("%d more numbers", n) },
		Label:  tr.T("Show them"),
	})...)
	s.Body = append(s.Body, sdk.Section(tr.T("Blocked words (%d)", len(words))))
	s.Body = append(s.Body, m.wordsPart.Nodes(len(words), func(i int) ui.Node {
		return ui.Node{Kind: ui.KindItem, ID: "w:" + words[i], Title: words[i], Subtitle: tr.T("Messages holding it go here"),
			Actions: []ui.Action{{ID: "unblock-word", Label: tr.T("Unblock"), Primary: true}}}
	}, sdk.ListLines{
		Before: func(n int) string { return tr.T("%d words before these", n) },
		After:  func(n int) string { return tr.T("%d more words", n) },
		Label:  tr.T("Show them"),
	})...)
	s.Body = append(s.Body, sdk.Section(tr.T("Messages from blocked numbers")))
	s.Body = append(s.Body, m.threadsPart.Nodes(len(threads), func(i int) ui.Node {
		t := threads[i]
		return ui.Node{Kind: ui.KindItem, ID: "bt:" + t.Peer, Icon: initial(m.who(t)), Title: m.who(t),
			Subtitle: t.Last.Text, Trailing: stamp(t.Last.At), Actions: []ui.Action{
				{ID: ui.ActionOpen, Label: tr.T("Open"), Primary: true},
				{ID: "delete-thread", Label: tr.T("Delete"), Key: "d", Group: ui.GroupDanger, Confirm: tr.T("Delete the whole conversation with %s?", m.who(t))},
			}}
	}, sdk.ListLines{
		Before: func(n int) string { return tr.T("%d conversations before these", n) },
		After: func(n int) string {
			if m.blockedThreads.more {
				return tr.T("At least %d more conversations", n)
			}
			return tr.T("%d more conversations", n)
		},
		Label: tr.T("Show them"),
	})...)
	if len(threads) == 0 && !m.blockedFailed {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("None")))
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Block hidden numbers: %s", onOff[m.blocks.Hidden])+" · "+
		tr.T("Block numbers not in Contacts: %s", onOff[m.blocks.Unknown])))
	return s
}

// levelName is an emergency alert's level, as the system names it.
func levelName(level string) string {
	switch level {
	case ui.AlertPresidential:
		return tr.T("National alert")
	case ui.AlertExtreme:
		return tr.T("Extreme alert")
	case ui.AlertSevere:
		return tr.T("Severe alert")
	case ui.AlertAmber:
		return tr.T("AMBER alert")
	}
	return tr.T("Test alert")
}

func (m *messages) alertsScreen() ui.Screen {
	s := ui.Screen{ID: "alerts", Title: tr.T("Emergency alerts")}
	var alerts []ui.SMSAlert
	err := m.app.Call(ui.CapSMSAlerts, nil, &alerts)
	if err == nil {
		m.alerts = alerts
	}
	for _, a := range m.alerts {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "a:" + a.ID, Title: levelName(a.Level), Subtitle: a.Text,
			Trailing: time.Unix(a.At, 0).In(sdk.Zone()).Format("01-02 15:04"), Actions: []ui.Action{{ID: "alert", Label: tr.T("Open"), Primary: true}}})
	}
	if len(m.alerts) == 0 {
		empty := sdk.Styled(ui.StyleDim, tr.T("No emergency alerts received"))
		if err != nil {
			empty = unavailable()
		}
		s.Body = append(s.Body, empty)
	}
	return s
}

func (m *messages) alertScreen(id string) ui.Screen {
	for _, a := range m.alerts {
		if a.ID == id {
			return ui.Screen{ID: "alert", Title: levelName(a.Level), Body: []ui.Node{
				sdk.Styled(ui.StyleDim, time.Unix(a.At, 0).In(sdk.Zone()).Format("2006-01-02 15:04")),
				sdk.Text(a.Text),
				sdk.Styled(ui.StyleDim, tr.T("Channel %d", a.Channel)),
			}}
		}
	}
	return m.alertsScreen()
}

func (m *messages) blockScreen() ui.Screen {
	return ui.Screen{ID: "block-number", Title: tr.T("Block a number"), Focus: "number", Body: []ui.Node{
		{Kind: ui.KindInput, ID: "number", Placeholder: tr.T("A number, or a prefix ending in *"), Submit: "block-save"},
		sdk.Button("save", tr.T("Block"), "block-save"),
	}}
}

func (m *messages) blockWordScreen() ui.Screen {
	return ui.Screen{ID: "block-word", Title: tr.T("Block a word"), Focus: "word", Body: []ui.Node{
		{Kind: ui.KindInput, ID: "word", Placeholder: tr.T("A word or words; any message holding it goes to Blocked"), Submit: "word-save"},
		sdk.Button("save", tr.T("Block"), "word-save"),
	}}
}

// blockWord puts a word on the block list or takes it off; false when the
// system did not.
func (m *messages) blockWord(word string, on bool) bool {
	if err := m.app.Call(ui.CapBlockSet, ui.BlockSetArgs{Word: word, On: on}, &m.blocks); err != nil {
		m.blockNotKept(err)
		return false
	}
	if on {
		m.app.Toast(tr.T("Messages with “%s” now go to Blocked", word))
	} else {
		m.app.Toast(tr.T("“%s” unblocked", word))
	}
	return true
}

// block puts a number on the block list or takes it off; false when the
// system did not.
func (m *messages) block(number string, on bool) bool {
	var list []string
	if err := m.app.Call(ui.CapSMSBlock, ui.SMSBlockArgs{Number: number, On: on}, &list); err != nil {
		m.blockNotKept(err)
		return false
	}
	m.blocked = list
	if on {
		m.app.Toast(tr.T("%s blocked", number))
	} else {
		m.app.Toast(tr.T("%s unblocked", number))
	}
	return true
}

// blockNotKept tells the user the block list was not changed: for want of
// space what the system says, else the app's own sentence where the
// system cannot say; else why.
func (m *messages) blockNotKept(err error) {
	why := tr.T("Failed: %v", sdk.Reason(err))
	if sdk.StorageFull(err) {
		why = tr.T("The phone's storage is full, so the change was not saved. Free some space in Settings › My device › Storage, then try again.")
	}
	m.notKept(err, why)
}

func (m *messages) remove(args ui.SMSDeleteArgs) bool {
	if err := m.app.Call(ui.CapSMSDelete, args, nil); err != nil {
		m.app.Toast(tr.T("Failed: %v", sdk.Reason(err)))
		return false
	}
	m.app.Toast(tr.T("Deleted"))
	return true
}

func (m *messages) message(node string) (ui.SMS, bool) {
	for _, x := range m.msgs {
		if "m:"+x.ID == node {
			return x, true
		}
	}
	return ui.SMS{}, false
}

func (m *messages) copy(text string) {
	if err := m.app.Call(ui.CapClipboardSet, ui.ClipArgs{Text: text}, nil); err != nil {
		m.app.Toast(tr.T("Failed: %v", sdk.Reason(err)))
	}
}

// refresh redraws what is open after a change: an update only reaches a
// screen the app has on its stack.
func (m *messages) refresh() {
	m.loadThreads()
	m.app.Update(m.listScreen())
	if m.thread != "" {
		m.loadThread()
		m.app.Update(m.threadScreen())
	}
	if m.blockedOpen {
		m.app.Update(m.blockedScreen())
	}
	if m.query != "" {
		m.refind()
		m.app.Update(m.searchScreen())
	}
	if m.alertsOpen {
		m.app.Update(m.alertsScreen())
	}
}

func main() {
	app, err := sdk.New()
	if err != nil {
		log.Fatal(err)
	}
	newMessages(app)
	if err := app.Run(); err != nil {
		log.Print(err)
	}
}

// newMessages is the app on app, with its handlers set.
func newMessages(app *sdk.App) *messages {
	m := &messages{app: app}
	loaded, pending := false, ""
	// A "share:text:<text>" deep link from the share sheet opens a new
	// message with the text filled in.
	compose := func(link string) {
		if text, ok := strings.CutPrefix(link, "share:text:"); ok {
			m.openNew(text)
		}
		// Another app (Contacts) asks to write to a number: its
		// conversation, answered when the user leaves it.
		var in ui.Intent
		var to ui.Contact
		if raw, ok := strings.CutPrefix(link, ui.IntentPrefix); ok && json.Unmarshal([]byte(raw), &in) == nil &&
			in.Action == ui.IntentMessageCompose && json.Unmarshal([]byte(in.Payload), &to) == nil && strings.TrimSpace(to.Number) != "" {
			show := app.Push
			if m.thread != "" {
				show = app.Replace
			}
			if m.intent != "" {
				app.Go(ui.CapIntentReply, ui.IntentReplyArgs{ID: m.intent, OK: true}, nil, nil)
			}
			m.openThread(strings.TrimSpace(to.Number), "", show)
			m.intent = in.ID
			if m.name == "" && to.Name != "" {
				m.name = to.Name
				app.Update(m.threadScreen())
			}
		}
	}
	app.OnStart = func(arg string) {
		m.loadThreads()
		loaded = true
		app.Reset(m.listScreen())
		if pending != "" {
			m.openThread(m.peerOf(pending), "", app.Push)
			pending = ""
		}
		compose(arg)
	}
	app.OnNotif = func(id, action string) {
		key, ok := strings.CutPrefix(id, "sms:")
		if !ok {
			return
		}
		if !loaded {
			pending = key
			return
		}
		peer := m.peerOf(key)
		show := app.Update
		if m.thread == "" {
			show = app.Push
		}
		m.openThread(peer, "", show)
	}
	app.OnLifecycle = func(state string) {
		if state == ui.StateBackground {
			m.saveDraft()
		}
	}
	app.OnView = m.viewed
	app.OnPopped = func(screen string) {
		switch screen {
		case "new":
			if to, text := strings.TrimSpace(m.newTo), strings.TrimSpace(m.newBody); to != "" && text != "" {
				form := [2]string{m.newTo, m.newBody}
				app.Go(ui.CapSMSDraft, ui.SMSDraftArgs{Peer: to, Text: m.newBody}, nil, func(err error) {
					if sdk.StorageFull(err) {
						m.newKept = form
						m.notKept(err, draftNotSaved())
					}
					m.refresh()
				})
			}
			m.newTo, m.newBody = "", ""
		case "schedule":
			m.later = nil
		case "thread":
			m.saveDraft()
			m.thread, m.folder, m.attach, m.reading = "", "", nil, false
			if m.intent != "" {
				app.Go(ui.CapIntentReply, ui.IntentReplyArgs{ID: m.intent, OK: true}, nil, nil)
				m.intent = ""
			}
			m.refresh()
		case "search":
			m.query, m.found = "", pagedList[ui.SMS]{}
		case "blocked":
			m.blockedOpen = false
		case "alerts":
			m.alertsOpen = false
		}
	}
	app.OnEvent = func(name, value string) {
		if name == ui.EventOpen {
			compose(value)
		}
		if name == ui.EventSpeech && m.reading {
			m.reading = false
			if m.thread != "" {
				app.Update(m.threadScreen())
			}
		}
		if name != ui.EventSMS {
			return
		}
		if m.thread != "" {
			_ = m.app.Call(ui.CapSMSRead, ui.PeerArgs{Peer: m.thread}, nil)
		}
		m.refresh()
	}
	app.OnAction = func(e sdk.ActionEvent) {
		if e.Action == "open-first" {
			if id := m.firstFound(); id != "" {
				e.Node, e.Action = id, ui.ActionOpen
			}
		}
		node, _ := strings.CutPrefix(e.Node, "t:")
		switch {
		case e.Action == "changed" && e.Node == "text":
			m.draft = e.Value
			app.Update(m.threadScreen())
		case e.Action == "changed" && e.Node == "body":
			m.newBody = e.Value
			app.Update(m.newScreen())
		case e.Action == "changed" && e.Node == "to":
			m.newTo = e.Value
		case e.Action == "pick":
			m.pickRecipient()
		case e.Action == "later" && e.Screen == "new":
			m.newTo, m.newBody = e.Fields["to"], e.Fields["body"]
			m.openLater(&later{to: m.newTo, text: m.newBody, from: "new"})
		case e.Action == "later" && e.Screen == "thread":
			m.draft = e.Fields["text"]
			m.openLater(&later{to: m.thread, text: m.draft, media: m.attach, from: "thread"})
		case e.Action == "schedule-save":
			m.schedule(e.Fields)
		case e.Action == "backup":
			var res ui.SMSFile
			app.Go(ui.CapSMSBackup, nil, &res, func(err error) {
				if err != nil && !ui.Cancelled(err) {
					app.Toast(sdk.Reason(err))
				}
			})
		case e.Action == "restore":
			var res ui.SMSFile
			app.Go(ui.CapSMSRestore, nil, &res, func(err error) {
				if err != nil && !ui.Cancelled(err) {
					app.Toast(sdk.Reason(err))
				}
				m.refresh()
			})
		case e.Action == "add-card":
			var id string
			var i int
			if k := strings.LastIndexByte(e.Node, ':'); strings.HasPrefix(e.Node, "card:") && k > 5 {
				id = e.Node[5:k]
				i, _ = strconv.Atoi(e.Node[k+1:])
			}
			var res ui.ContactsFile
			app.Go(ui.CapSMSVCard, ui.SMSPartArgs{ID: id, Index: i}, &res, func(err error) {
				if err != nil && !ui.Cancelled(err) {
					app.Toast(sdk.Reason(err))
				}
			})
		case e.Action == "send-now":
			if x, ok := m.message(e.Node); ok {
				app.Go(ui.CapSMSSend, ui.SMSSendArgs{ID: x.ID}, nil, func(err error) {
					if err != nil {
						m.notKept(err, tr.T("Sending failed: %v", sdk.Reason(err)))
					}
				})
			}
		case e.Action == "block-word":
			app.Push(m.blockWordScreen())
		case e.Action == "word-save":
			if w := strings.TrimSpace(e.Fields["word"]); w != "" && m.blockWord(w, true) {
				app.Pop()
				m.refresh()
			}
		case e.Action == "unblock-word":
			m.blockWord(strings.TrimPrefix(e.Node, "w:"), false)
			app.Update(m.blockedScreen())
		case e.Action == "changed" && e.Node == "q":
			m.query = e.Value
			m.hits.Start()
			m.find()
			app.Update(m.searchScreen())
		case e.Screen == "search" && m.hits.Action(e):
			m.readFound()
			app.Update(m.searchScreen())
		case e.Action == "new":
			m.openNew("")
		case e.Action == "search":
			m.query, m.found, m.hits = "", pagedList[ui.SMS]{}, window("")
			app.Push(m.searchScreen())
		case e.Action == "blocked":
			m.blockedOpen = true
			m.numbersPart, m.wordsPart, m.threadsPart = window("numbers"), window("words"), window("threads")
			app.Push(m.blockedScreen())
		case e.Screen == "blocked" && m.blockedMoved(e):
			m.readBlocked()
			app.Update(m.blockedPage())
		case e.Action == "alerts":
			m.alertsOpen = true
			app.Push(m.alertsScreen())
		case e.Action == "alert":
			app.Push(m.alertScreen(strings.TrimPrefix(e.Node, "a:")))
		case e.Action == "send-new":
			to := strings.TrimSpace(e.Fields["to"])
			if m.send(to, e.Fields["body"], nil, 0, nil) {
				m.newBody = ""
				m.openThread(to, "", app.Replace)
			}
		case e.Action == ui.ActionOpen && strings.HasPrefix(e.Node, "t:"):
			m.openThread(node, "", app.Push)
		case e.Action == ui.ActionOpen && strings.HasPrefix(e.Node, "f:"):
			id := strings.TrimPrefix(e.Node, "f:")
			if i := slices.IndexFunc(m.found.list, func(x ui.SMS) bool { return x.ID == id }); i >= 0 {
				m.openThread(m.found.list[i].Peer, "", app.Push)
			}
		case e.Action == ui.ActionOpen && strings.HasPrefix(e.Node, "bt:"):
			m.openThread(strings.TrimPrefix(e.Node, "bt:"), ui.SMSFolderBlocked, app.Push)
		case e.Screen == "thread" && e.Action == "send":
			if m.send(m.thread, e.Fields["text"], m.attach, 0, nil) {
				m.draft, m.draftInit, m.savedDraft, m.attach = "", "", "", nil
				if m.newest != "" {
					m.toNewest()
				} else {
					app.Update(m.threadScreen())
				}
			}
		case e.Action == "attach":
			m.pick()
		case e.Action == "unattach":
			m.attach = nil
			app.Update(m.threadScreen())
		case e.Action == "earlier":
			m.earlier()
		case e.Action == "newest":
			m.toNewest()
		case e.Screen == "list" && e.Action == "list-after":
			m.moveList(1)
		case e.Screen == "list" && e.Action == "list-before":
			m.moveList(-1)
		case e.Action == "download":
			if x, ok := m.message(e.Node); ok {
				app.Go(ui.CapSMSDownload, ui.SMSIDArgs{ID: x.ID}, nil, func(err error) {
					if err != nil {
						app.Toast(tr.T("Failed: %v", sdk.Reason(err)))
					}
				})
			}
		case e.Action == "toggle-hidden" || e.Action == "toggle-unknown":
			on := !m.blocks.Hidden
			args := ui.BlockSetArgs{Hidden: &on}
			if e.Action == "toggle-unknown" {
				on = !m.blocks.Unknown
				args = ui.BlockSetArgs{Unknown: &on}
			}
			if err := app.Call(ui.CapBlockSet, args, &m.blocks); err != nil {
				m.blockNotKept(err)
			}
			app.Update(m.blockedScreen())
		case e.Screen == "thread" && e.Action == ui.ActionCall:
			_ = app.Call(ui.CapTelDial, ui.DialArgs{Number: m.thread}, nil)
		case e.Screen == "thread" && e.Action == "aloud":
			m.readAloud(e.Node)
		case e.Screen == "thread" && e.Action == "save-number":
			payload, _ := json.Marshal(ui.Contact{Number: m.thread})
			var res ui.IntentRes
			app.Go(ui.CapIntentInvoke, ui.IntentArgs{Action: ui.IntentContactSave, Payload: string(payload), What: tr.T("save %s as a contact", m.thread)}, &res, func(err error) {
				if err != nil && strings.HasSuffix(err.Error(), ui.ErrNoHandler) {
					app.Toast(tr.T("No app saves contacts"))
				}
				if m.thread != "" {
					m.loadThread()
					app.Update(m.threadScreen())
				}
			})
		case e.Action == "resend":
			if x, ok := m.message(e.Node); ok {
				app.Go(ui.CapSMSSend, ui.SMSSendArgs{ID: x.ID}, nil, func(err error) {
					if err != nil {
						m.notKept(err, tr.T("Sending failed: %v", sdk.Reason(err)))
					}
				})
				app.Toast(tr.T("Sent again"))
			}
		case e.Action == "copy-code":
			if x, ok := m.message(e.Node); ok {
				m.copy(x.Code)
			}
		case strings.HasPrefix(e.Action, linkAction):
			if x, ok := m.message(e.Node); ok {
				n, err := strconv.Atoi(strings.TrimPrefix(e.Action, linkAction))
				if err == nil {
					m.openLink(x, n)
				}
			}
		case e.Action == "copy":
			if x, ok := m.message(e.Node); ok {
				m.copy(x.Text)
			}
		case e.Action == "delete":
			if x, ok := m.message(e.Node); ok && m.remove(ui.SMSDeleteArgs{IDs: []string{x.ID}}) {
				m.refresh()
			}
		case e.Action == "delete-thread" && e.Screen == "thread":
			if m.remove(ui.SMSDeleteArgs{Peer: m.thread}) {
				m.draft = ""
				app.Pop()
			}
		case e.Action == "delete-thread":
			peer := strings.TrimPrefix(node, "bt:")
			if m.remove(ui.SMSDeleteArgs{Peer: peer}) {
				if m.draftOf(peer) != "" {
					_ = app.Call(ui.CapSMSDraft, ui.SMSDraftArgs{Peer: peer}, nil)
				}
				delete(m.unsaved, threadKey(peer))
				m.refresh()
			}
		case e.Action == "block" || e.Action == "unblock":
			number := m.thread
			if e.Screen != "thread" {
				number = strings.TrimPrefix(node, "b:")
			}
			m.block(number, e.Action == "block")
			m.refresh()
		case e.Action == "block-number":
			app.Push(m.blockScreen())
		case e.Action == "block-save":
			if n := strings.TrimSpace(e.Fields["number"]); n != "" && m.block(n, true) {
				app.Pop()
				m.refresh()
			}
		}
	}
	return m
}
