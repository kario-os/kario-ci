package se

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/kario-os/kario/hal/nfc"
)

// Card is a card's logical channels as something else opens them: the
// SIM's through the modem, which phone-telephonyd owns, or the eSE's over
// its own link (ESE). OpenChannel opens
// one to the applet aid and answers its handle and the applet's answer to
// the SELECT; ErrNoApplet, ErrNoChannel and ErrAbsent are its refusals.
// With no aid it opens one to no applet, the MF its current DF (MANAGE
// CHANNEL alone, as Android's enforcer has it for the ARF a path in
// EF_DIR leads to), or answers ErrNoApplet when it cannot; only the
// enforcer's reading of the ARF asks for one.
// Transmit sends a command on one (the card's side puts the channel's
// number into its class byte); ErrClosed when the channel went.
type Card interface {
	OpenChannel(aid []byte) (ch string, sel []byte, err error)
	Transmit(ch string, cmd []byte) ([]byte, error)
	CloseChannel(ch string)
}

// DirReader is a Card that also reads the card's EF_DIR ('2F00' under
// the MF, ETSI TS 102 221 §13.1: an application template a record) as
// the modem reads the card's own files, through no logical channel: its
// records as the card holds them. ErrNoFile: the card has none.
type DirReader interface {
	ReadDir() ([][]byte, error)
}

// ErrAbsent: the card is not there (taken out, or no modem to reach it).
// ErrNoFile: it has no such file.
var (
	ErrAbsent = errors.New("the card is not there")
	ErrNoFile = errors.New("the card has no such file")
)

// send transmits cmd, whose last byte is its Le, on card's channel ch, and
// takes what the card answers '61xx' to (T=0 behind a modem that leaves
// it to the terminal: GET RESPONSE fetches it, four times at most) or
// '6Cxx' (the same command again with the Le it wants, once).
func send(card Card, ch string, cmd []byte) ([]byte, error) {
	r, err := card.Transmit(ch, cmd)
	if err == nil && nfc.SW(r)>>8 == 0x6C {
		again := append(bytes.Clone(cmd[:len(cmd)-1]), r[len(r)-1])
		r, err = card.Transmit(ch, again)
	}
	var got []byte
	for range 4 {
		if err != nil || nfc.SW(r)>>8 != 0x61 {
			break
		}
		got = append(got, r[:len(r)-2]...)
		r, err = card.Transmit(ch, []byte{0x00, 0xC0, 0x00, 0x00, r[len(r)-1]})
	}
	if err != nil {
		return nil, err
	}
	if len(r) < 2 {
		return nil, fmt.Errorf("the card's answer %X has no status word", r)
	}
	return append(got, r...), nil
}

// UICC is a card reached through a Card, the SIM as Open Mobile API's
// reader "SIM1", the eSE behind a real controller as "eSE1", or the
// simulated element (Sim): apps' sessions and channels, the access
// rules the card's own, read from its ARA-M (seac.go) each time an
// app opens a channel and each time the system asks whether an app hears
// of an applet's transactions, so a rule the card's issuer changed over
// the air holds from the next channel or transaction; while a session
// is open only the ARA-M's refresh tag is read then, and the rules again
// when it moved (Rules). A SIM's reader
// (a name starting "SIM", as Android has it) with no ARA-M on its card
// reads the card's PKCS#15 access rule files instead (arf.go), its
// application found by its AID or through EF_DIR (an AID, or a path from
// the MF); a card with neither
// lets no app through (SEAC v1.1 §3.4). An app is named by
// its identity as the system passes it: the SHA-256 of its developer key
// in hex matches a rule's hash; an app of the system image whose build
// recorded no developer key has none, and only rules for every app reach
// it.
type UICC struct {
	name string
	card Card
	mu   sync.Mutex
	open map[*UICCSession]bool
	// readsARF: the reader is a SIM's. arf is the last reading of the
	// card's ARF (and of its EF_DIR), kept while a session is open.
	readsARF bool
	arf      *arfRead
	// aram is the ARA-M's rules last read with its refresh tag, kept
	// while a session is open; gen moves when the card may have changed
	// unheard (Gone, the last session closed, Sim's restore), so a
	// reading begun before is not kept.
	aram *aramRead
	gen  int
}

// aramRead is the ARA-M's rules and the refresh tag they were read under.
type aramRead struct {
	tag   [8]byte
	rules []SEACRule
}

func NewUICC(name string, card Card) *UICC {
	return &UICC{name: name, card: card, open: map[*UICCSession]bool{}, readsARF: strings.HasPrefix(name, "SIM")}
}

func (u *UICC) Name() string { return u.name }

// Rules reads the ARA-M's rules through a channel of its own, closed
// after. No ARA-M is the ARF's rules on a SIM, else no rule. While a
// session is open (the card's removal is heard then) the ARA-M's
// refresh tag is read first, as Android's enforcer does, and the rules
// last read under the same tag are used; the rules are read again, and
// kept with the tag, when it moved. An ARA-M that gives no tag has its
// rules read each time, and so does every reading without a session:
// nothing is kept then.
func (u *UICC) Rules() ([]SEACRule, error) {
	u.mu.Lock()
	gen, keep := u.gen, len(u.open) > 0
	u.mu.Unlock()
	ch, _, err := u.card.OpenChannel(ARAM)
	if errors.Is(err, ErrNoApplet) {
		u.keepARAM(nil, gen)
		if u.readsARF {
			return u.arfRules()
		}
		return nil, nil
	}
	if err != nil {
		u.keepARAM(nil, gen)
		return nil, err
	}
	defer u.card.CloseChannel(ch)
	var tag [8]byte
	tagged := false
	if keep {
		if tag, tagged, err = aramTag(u.card, ch); err == nil && tagged {
			if last := u.keptARAM(gen); last != nil && last.tag == tag {
				return last.rules, nil
			}
		}
	}
	var rules []SEACRule
	if err == nil {
		rules, err = aramRules(u.card, ch)
	}
	if err != nil {
		u.keepARAM(nil, gen)
		return nil, err
	}
	var r *aramRead
	if tagged {
		r = &aramRead{tag: tag, rules: rules}
	}
	u.keepARAM(r, gen)
	return rules, nil
}

// aramTag is the ARA-M's refresh tag on ch, its channel (GET DATA
// [Refresh]: a Refresh-Tag-DO 'DF20' of eight bytes); false for an ARA-M
// that gives none, which every answer but '9000' with that DO alone
// is. An answer the card left unfinished ('61xx', '6Cxx') is an error,
// as it is for the rules.
func aramTag(card Card, ch string) (tag [8]byte, ok bool, err error) {
	r, err := send(card, ch, GetDataRefresh)
	if err != nil {
		return tag, false, err
	}
	switch sw := nfc.SW(r); {
	case sw>>8 == 0x61, sw>>8 == 0x6C:
		return tag, false, errRules
	case sw != 0x9000:
		return tag, false, nil
	}
	t, v, rest, err := tlv(r[:len(r)-2])
	if err != nil || t != 0xDF20 || len(v) != len(tag) || len(rest) != 0 {
		return tag, false, nil
	}
	copy(tag[:], v)
	return tag, true, nil
}

// keptARAM is the ARA-M's last reading, nil for none or when the card
// may have changed since gen.
func (u *UICC) keptARAM(gen int) *aramRead {
	u.mu.Lock()
	defer u.mu.Unlock()
	if gen != u.gen {
		return nil
	}
	return u.aram
}

// keepARAM keeps r as the ARA-M's last reading while a session is open,
// unless the card may have changed since the reading began (gen).
func (u *UICC) keepARAM(r *aramRead, gen int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if gen != u.gen {
		return
	}
	u.aram = nil
	if len(u.open) > 0 {
		u.aram = r
	}
}

// forgetARAM drops the ARA-M's last reading: the card's rules were
// replaced from outside the card (Sim's restore), and its tag may not
// have moved with them.
func (u *UICC) forgetARAM() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.aram = nil
	u.gen++
}

// aramRules reads every rule on ch, the ARA-M's channel: GET DATA
// [All], then [Next] until the length [All] declares is read.
func aramRules(card Card, ch string) ([]SEACRule, error) {
	var all []byte
	for cmd, want := GetDataAll, -1; want < 0 || len(all) < want; cmd = GetDataNext {
		r, err := send(card, ch, cmd)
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
	if len(aid) < 5 || len(aid) > 16 {
		return nil, nil, errors.New("an AID has 5 to 16 bytes")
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
	if len(u.open) == 0 {
		u.arf, u.aram = nil, nil
		u.gen++
	}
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
// it; every session and channel is closed, the ARF and the ARA-M's rules
// read are forgotten.
func (u *UICC) Gone() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.arf, u.aram = nil, nil
	u.gen++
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
// was opened under lets it through, and returns the answer. As in Open
// Mobile API, an app neither opens nor closes channels nor chooses
// another applet through one.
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
