package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kario-os/kario/audio/tts"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// Reading aloud (ui/speech.go): the app in front has the speech service
// read a text, a message with its sender's name first (speech.say), and
// the notification centre reads an SMS notification the same way. The
// line goes the screen reader's way (speak): in the system language, at
// the reader's rate and voice; the app never gets the audio device. A
// reading belongs to the page it was started on: Back there stops it (and
// does nothing else), and so do the page or the app leaving the front, a
// call or a ring, a line of the screen reader's cutting in, and another
// reading. Its app hears how it ended (the "speech" event): stopped, with
// a toast, when the speech service's engine is stuck or fails the line.

// aloudState is the reading going on: its owner (an app, or c.sys for the
// notification centre), the page it was started on, from the centre the
// notification it reads, the line and the number speak gave it, when it
// was handed to the service and the timer of its end; serial tells one
// reading's end from the next's.
type aloudState struct {
	app    *App
	view   *View
	notif  string
	line   string
	spoken int
	at     time.Time
	timer  *time.Timer
	serial int
}

// aloudPoll: past the reading's estimated end, how often the Shell asks
// the speech service whether it is still saying the line.
const aloudPoll = 250 * time.Millisecond

// aloudLine is what is read: the sender's name, then the text.
func aloudLine(from, text string) string {
	from, text = strings.TrimSpace(from), strings.TrimSpace(text)
	if from == "" || text == "" {
		return text
	}
	return tr.T("%s: %s", from, text)
}

// startAloud reads line for a's page v (from the centre, the notification
// notif), ending what was read before, and says about how long it takes.
func (c *Core) startAloud(a *App, v *View, notif, line string) (time.Duration, error) {
	if c.anyCall() || c.ringing() {
		return 0, errors.New(ui.ErrSpeechInCall)
	}
	// As speak says it: the line the speech service lists is this one.
	if line = tts.Line(spokenEmoji(line)); line == "" {
		return 0, errors.New(ui.ErrSpeechEmpty)
	}
	// The owner's own earlier reading ends without a word: it asked for
	// the new one.
	if s := &c.a11y.aloud; s.app == a {
		c.aloudClear()
	}
	at := time.Now()
	c.speak(line, true)
	// Started from a menu, the screen reader would say the page again as
	// the menu goes, cutting the reading at once: as far as it goes, the
	// page and the focus are said.
	if c.settings.A11y.Reader {
		r := &c.a11y.reader
		r.place, _, r.focus, r.item = c.readerView()
	}
	d := tts.Duration(line)
	s := &c.a11y.aloud
	s.serial++
	s.app, s.view, s.notif, s.line = a, v, notif, line
	s.spoken, s.at = c.a11y.reader.spoken, at
	s.timer = c.aloudTimer(s.serial, d)
	return d, nil
}

// aloudTimer ends reading serial after d, once the speech service is no
// longer saying its line: it may take longer than estimated, or its engine
// not have taken it yet (for EngineWait at most). The reading is stopped if
// the engine is stuck or failed the line; without the service it ends
// after d.
func (c *Core) aloudTimer(serial int, d time.Duration) *time.Timer {
	line, at := c.a11y.aloud.line, c.a11y.aloud.at
	return time.AfterFunc(d, func() {
		var st tts.State
		up := c.audioRPC(svc.SpeechState, nil, &st) == nil
		// An earlier reading of the same text is not this one.
		st.Said, st.Failed = fromOn(st.Said, at), fromOn(st.Failed, at)
		failed := up && lineFailed(st, line)
		_, said := lastWith(st.Said, line)
		_, tried := lastWith(st.Failed, line)
		saying := up && st.Speaking && len(st.Said) > 0 && st.Said[len(st.Said)-1].Text == line
		c.Post(func() {
			s := &c.a11y.aloud
			switch {
			case s.serial != serial || s.app == nil:
			case failed:
				c.speechFailed(s.spoken)
			case saying || up && !said && !tried && time.Since(at) < tts.Duration(line)+tts.EngineWait:
				s.timer = c.aloudTimer(serial, aloudPoll)
			default:
				c.endAloud(ui.SpeechDone, false)
			}
		})
	})
}

// fromOn is the lines of us, oldest first, the engine was given from at on.
func fromOn(us []tts.Utterance, at time.Time) []tts.Utterance {
	i := len(us)
	for i > 0 && !us[i-1].At.Before(at) {
		i--
	}
	return us[i:]
}

// aloudClear forgets the reading; its end does not come.
func (c *Core) aloudClear() aloudState {
	s := c.a11y.aloud
	if s.timer != nil {
		s.timer.Stop()
	}
	c.a11y.aloud = aloudState{serial: s.serial}
	return s
}

// endAloud ends the reading, how (ui.SpeechDone or ui.SpeechStopped) going
// to its app, or the notification centre showing its label again; stop
// has the speech service stop saying it.
func (c *Core) endAloud(how string, stop bool) {
	s := c.aloudClear()
	if s.app == nil {
		return
	}
	if stop && !c.toSpeech(speechCall{method: svc.SpeechStop}) {
		c.log.Printf("read aloud: the speech service is behind; not stopped")
	}
	if s.app == c.sys {
		if c.notifsOpen() {
			c.sys.top().replace(c.systemScreen("sys.notifs"))
		}
		return
	}
	if s.app.running {
		s.app.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventSpeech, Value: how})
	}
}

// aloudCut: a line of the screen reader's, said at once, cut the reading.
func (c *Core) aloudCut() {
	if c.a11y.aloud.app != nil {
		c.endAloud(ui.SpeechStopped, false)
	}
}

// aloudFollow stops the reading (each Render) once a call is there or the
// phone rings, or its page is no longer the one in front; a dialog or
// menu over the page leaves it be.
func (c *Core) aloudFollow() {
	s := c.a11y.aloud
	if s.app == nil {
		return
	}
	front := c.fg == s.app
	if s.app == c.sys {
		front = c.fg == nil
	}
	if c.anyCall() || c.ringing() || !front || s.app.top() != s.view {
		c.endAloud(ui.SpeechStopped, true)
	}
}

// aloudBack: Back on the page being read stops the reading, and only
// that; true if it did.
func (c *Core) aloudBack() bool {
	s := c.a11y.aloud
	if s.app == nil || c.current() != s.app || s.app.top() != s.view {
		return false
	}
	c.endAloud(ui.SpeechStopped, true)
	return true
}

// speechCap is speech.say and speech.stop for app a.
func (c *Core) speechCap(a *App, m ui.Msg, reply func(any, error)) {
	if m.Cap == ui.CapSpeechStop {
		mine := c.a11y.aloud.app == a
		if mine {
			c.aloudClear()
			c.toSpeech(speechCall{method: svc.SpeechStop})
		}
		reply(map[string]bool{"stopped": mine}, nil)
		return
	}
	var args ui.SpeechArgs
	_ = json.Unmarshal(m.Args, &args)
	v := a.top()
	if c.fg != a || v == nil {
		reply(nil, errors.New(ui.ErrSpeechFront))
		return
	}
	d, err := c.startAloud(a, v, "", aloudLine(args.From, args.Text))
	if err != nil {
		reply(nil, err)
		return
	}
	reply(ui.SpeechRes{MS: d.Milliseconds()}, nil)
}

// smsNotif: n is a message's notification (messaging.go), which the
// notification centre reads aloud.
func (c *Core) smsNotif(n *notif) bool {
	s, ok := c.sms.notifying[n.n.ID]
	return ok && s.app == n.app
}

// aloudAction is the notification centre's action on an SMS notification:
// read it aloud, or stop reading it.
func (c *Core) aloudAction(n *notif) ui.Action {
	if s := c.a11y.aloud; s.app == c.sys && s.notif == n.n.ID {
		return ui.Action{ID: "aloud", Label: tr.T("Stop reading")}
	}
	return ui.Action{ID: "aloud", Label: tr.T("Read aloud")}
}

// notifAloud reads the SMS notification on the centre's row node aloud,
// or stops it being read; the notification stays.
func (c *Core) notifAloud(v *View, node string) {
	var i int
	if _, err := fmt.Sscanf(node, "n:%d", &i); err != nil || i >= len(c.notifs) || !c.smsNotif(c.notifs[i]) {
		return
	}
	n := c.notifs[i]
	if s := c.a11y.aloud; s.app == c.sys && s.notif == n.n.ID {
		c.endAloud(ui.SpeechStopped, true)
		return
	}
	if _, err := c.startAloud(c.sys, v, n.n.ID, aloudLine(n.n.Title, n.n.Body)); err != nil {
		if err.Error() == ui.ErrSpeechInCall {
			c.showToast(tr.T("Nothing is read aloud during a call"))
		}
		return
	}
	v.replace(c.systemScreen(v.S.ID))
}
