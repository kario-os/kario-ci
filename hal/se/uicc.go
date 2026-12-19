package se

import (
	"encoding/hex"
	"errors"
	"sync"

	"github.com/kario-os/kario/hal/nfc"
)

// Card is a card's logical channels as something else opens them: the
// SIM's through the modem, which phone-telephonyd owns, or the eSE's over
// its own link (ESE). OpenChannel opens
// one to the applet aid and answers its handle and the applet's answer to
// the SELECT; ErrNoApplet, ErrNoChannel and ErrAbsent are its refusals.
// Transmit sends a command on one (the card's side puts the channel's
// number into its class byte); ErrClosed when the channel went.
type Card interface {
	OpenChannel(aid []byte) (ch string, sel []byte, err error)
	Transmit(ch string, cmd []byte) ([]byte, error)
	CloseChannel(ch string)
}

// ErrAbsent: the card is not there (taken out, or no modem to reach it).
var ErrAbsent = errors.New("the card is not there")

// UICC is a card reached through a Card, the SIM as Open Mobile API's
// reader "SIM1" or the eSE behind a real controller as "eSE1": apps'
// sessions and channels as Sim's, but the access
// rules are the card's own, read from its ARA-M (seac.go) each time an
// app opens a channel and each time the system asks whether an app hears
// of an applet's transactions, so a rule the card's issuer changed over
// the air holds from the next channel or transaction. A card without an
// ARA-M lets no app through (SEAC v1.1 §3.4; the PKCS#15 rules some older
// cards hold instead, EF_ARF, are not read). An app is named by its
// identity as the system passes it: the SHA-256 of its developer key in
// hex matches a rule's hash; an app of the system image has none, and
// only rules for every app reach it.
type UICC struct {
	name string
	card Card
	mu   sync.Mutex
	open map[*UICCSession]bool
}

func NewUICC(name string, card Card) *UICC {
	return &UICC{name: name, card: card, open: map[*UICCSession]bool{}}
}

func (u *UICC) Name() string { return u.name }

// Rules reads the ARA-M's rules through a channel of its own, closed
// after. No ARA-M is no rule.
func (u *UICC) Rules() ([]SEACRule, error) {
	ch, _, err := u.card.OpenChannel(ARAM)
	if errors.Is(err, ErrNoApplet) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer u.card.CloseChannel(ch)
	var all []byte
	for cmd, want := GetDataAll, -1; want < 0 || len(all) < want; cmd = GetDataNext {
		r, err := u.card.Transmit(ch, cmd)
		if err != nil {
			return nil, err
		}
		sw := nfc.SW(r)
		switch {
		case sw == 0x6A88 && want < 0:
			return nil, nil
		case sw != 0x9000 || len(r) == 2:
			return nil, errRules
		}
		all = append(all, r[:len(r)-2]...)
		if want < 0 {
			n, ok := AllRulesLength(all)
			if !ok {
				return nil, errRules
			}
			want = n
		}
	}
	return ParseRules(all)
}

// EventsAllowed: the card's rules, read now, let app have what the applet
// aid tells of a reader's transactions over SWP (Events).
func (u *UICC) EventsAllowed(app string, aid []byte) (bool, error) {
	rules, err := u.Rules()
	if err != nil {
		return false, err
	}
	return Events(rules, hashOf(app), aid), nil
}

// UICCSession is app's session to the card: its channels end with it.
type UICCSession struct {
	u        *UICC
	app      string
	closed   bool
	channels map[*UICCChannel]bool
}

func (u *UICC) OpenSession(app string) *UICCSession {
	ss := &UICCSession{u: u, app: app, channels: map[*UICCChannel]bool{}}
	u.mu.Lock()
	u.open[ss] = true
	u.mu.Unlock()
	return ss
}

// hashOf is the identity app as a rule's Hash-REF-DO has it, nil for none.
func hashOf(app string) []byte {
	if b, err := hex.DecodeString(app); err == nil && len(b) == 32 {
		return b
	}
	return nil
}

// OpenLogicalChannel opens a logical channel to the applet aid when the
// card's rules let the session's app reach it, and returns it with the
// applet's answer to its SELECT.
func (ss *UICCSession) OpenLogicalChannel(aid []byte) (*UICCChannel, []byte, error) {
	u := ss.u
	u.mu.Lock()
	closed := ss.closed
	u.mu.Unlock()
	if closed {
		return nil, nil, ErrClosed
	}
	rules, err := u.Rules()
	if err != nil {
		return nil, nil, err
	}
	access, filters := Decide(rules, hashOf(ss.app), aid)
	if access == AccessNever {
		return nil, nil, ErrDenied
	}
	ch, sel, err := u.card.OpenChannel(aid)
	if err != nil {
		return nil, sel, err
	}
	c := &UICCChannel{ss: ss, ch: ch, access: access, filters: filters}
	u.mu.Lock()
	if ss.closed {
		u.mu.Unlock()
		u.card.CloseChannel(ch)
		return nil, nil, ErrClosed
	}
	ss.channels[c] = true
	u.mu.Unlock()
	return c, sel, nil
}

// Close ends the session and every channel it opened.
func (ss *UICCSession) Close() {
	u := ss.u
	u.mu.Lock()
	ss.closed = true
	delete(u.open, ss)
	var chs []string
	for c := range ss.channels {
		if !c.closed {
			chs = append(chs, c.ch)
		}
		c.closed = true
	}
	clear(ss.channels)
	u.mu.Unlock()
	for _, ch := range chs {
		u.card.CloseChannel(ch)
	}
}

// Gone: the card left (taken out, the modem gone), and its channels with
// it; every session and channel is closed.
func (u *UICC) Gone() {
	u.mu.Lock()
	defer u.mu.Unlock()
	for ss := range u.open {
		ss.closed = true
		for c := range ss.channels {
			c.closed = true
		}
		clear(ss.channels)
	}
	clear(u.open)
}

// Sessions is how many sessions are open.
func (u *UICC) Sessions() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.open)
}

// UICCChannel is a logical channel to one of the card's applets.
type UICCChannel struct {
	ss      *UICCSession
	ch      string
	access  Access
	filters []Filter
	closed  bool
}

// Transmit sends cmd to the channel's applet, if the rule the channel
// was opened under lets it through, and returns the answer. As on Sim's
// channels, an app neither opens nor closes channels nor chooses another
// applet through one.
func (c *UICCChannel) Transmit(cmd []byte) ([]byte, error) {
	u := c.ss.u
	u.mu.Lock()
	closed := c.closed
	u.mu.Unlock()
	switch {
	case closed:
		return nil, ErrClosed
	case len(cmd) < 4:
		return nil, errors.New("an APDU has at least 4 bytes")
	case cmd[1] == 0x70, cmd[1] == 0xA4 && cmd[2] == 0x04:
		return nil, ErrForbidden
	case !Passes(c.access, c.filters, cmd):
		return nil, ErrDenied
	}
	r, err := u.card.Transmit(c.ch, cmd)
	if errors.Is(err, ErrClosed) {
		u.mu.Lock()
		c.closed = true
		delete(c.ss.channels, c)
		u.mu.Unlock()
	}
	return r, err
}

// Close frees the channel.
func (c *UICCChannel) Close() {
	u := c.ss.u
	u.mu.Lock()
	was := c.closed
	c.closed = true
	delete(c.ss.channels, c)
	u.mu.Unlock()
	if !was {
		u.card.CloseChannel(c.ch)
	}
}
