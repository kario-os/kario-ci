package se

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"slices"
	"sync"

	"github.com/kario-os/kario/hal/nfc"
)

// The simulated element's ARA-M (seac.go): its access rules, which it
// holds itself as a real card's Access Rule Application Master does.
// Whoever reaches the element reads them as a real card's (UICC: GET
// DATA [All] and [Next], ParseRules), and only the element's issuer
// changes them: SEAC v1.1 §5's STORE DATA commands reach the ARA-M only
// through the issuer security domain, after INSTALL [for
// personalization] of the ARA-M in a secure channel session (gp.go,
// IssueRules), never on a channel to the ARA-M itself.

// aram is the ARA-M applet.
type aram struct {
	mu      sync.Mutex
	rules   []SEACRule
	refresh uint64
	// rest is what GET DATA [All] left for GET DATA [Next], by logical
	// channel.
	rest [MaxChannels + 1][]byte
}

// aramChunk is what one answer to GET DATA carries at most (Le '00').
const aramChunk = 256

// ARAMImage is the ARA-M in the element's image: its rules, a REF-AR-DO
// each in hex, and its refresh tag.
type ARAMImage struct {
	Rules   []string `json:"rules"`
	Refresh uint64   `json:"refresh"`
}

// Process answers a SELECT and GET DATA: [All] the rules' first piece,
// [Next] the next, [Refresh] the tag that changes with them (DF20, eight
// bytes). A STORE DATA on a channel of its own is refused: the issuer's
// come through its security domain. A reader reaches nothing.
func (a *aram) Process(cmd []byte, contactless bool) []byte {
	if contactless || len(cmd) < 4 {
		return append([]byte(nil), nfc.SWConditions...)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	ch := ChannelOf(cmd[0])
	switch {
	case nfc.SelectAID(cmd) != nil:
		a.rest[ch] = nil
		return append([]byte(nil), nfc.SWOK...)
	case cmd[1] == 0xE2:
		return append([]byte(nil), SWSecurity...)
	case cmd[0]&0x80 == 0:
		return sw(0x6E, 0x00)
	case cmd[1] != 0xCA:
		return sw(0x6D, 0x00)
	}
	switch uint16(cmd[2])<<8 | uint16(cmd[3]) {
	case 0xDF20:
		return append(berTLV(0xDF20, binary.BigEndian.AppendUint64(nil, a.refresh)), 0x90, 0x00)
	case 0xFF40:
		a.rest[ch] = EncodeRules(a.rules)
	case 0xFF60:
		if len(a.rest[ch]) == 0 {
			return sw(0x6A, 0x88)
		}
	default:
		return append([]byte(nil), swBadP1P2...)
	}
	n := min(aramChunk, len(a.rest[ch]))
	out := append(append([]byte(nil), a.rest[ch][:n]...), 0x90, 0x00)
	a.rest[ch] = a.rest[ch][n:]
	return out
}

// update is the data of one STORE DATA the issuer security domain passes
// on (gp.go's storeData): Command-Store-REF-AR-DO ('F0') of one REF-AR-DO
// or more, or Command-Delete ('F1') of every rule (empty), of an
// applet's (an AID-REF-DO), of one rule (a REF-DO) or of one rule with
// that AR-DO (a REF-AR-DO). A REF-DO stored with another AR-DO already
// is a conflict ('6A89'), with the same one done; a delete that finds
// nothing is done. A REF-DO that names no applet, or the one selected by
// default, which the enforcer never reads (ParseRules), is not stored.
// Each change moves the refresh tag.
func (a *aram) update(data []byte) []byte {
	tag, v, rest, err := tlv(data)
	if err != nil || len(rest) != 0 {
		return append([]byte(nil), swBadData...)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	rules := slices.Clone(a.rules)
	switch tag {
	case 0xF0:
		var in []SEACRule
		applets := true
		err := eachRule(v, func(r SEACRule, keep bool) {
			applets = applets && keep
			in = combine(in, r)
		})
		if err != nil || !applets || len(in) == 0 {
			return append([]byte(nil), swBadData...)
		}
		for _, r := range in {
			i := slices.IndexFunc(rules, func(o SEACRule) bool { return bytes.Equal(o.AID, r.AID) && bytes.Equal(o.Hash, r.Hash) })
			switch {
			case i < 0:
				rules = append(rules, r)
			case !bytes.Equal(encodeRule(rules[i]), encodeRule(r)):
				return sw(0x6A, 0x89)
			}
		}
	case 0xF1:
		match, ok := deleting(v)
		if !ok {
			return append([]byte(nil), swBadData...)
		}
		rules = slices.DeleteFunc(rules, match)
	default:
		return append([]byte(nil), swBadData...)
	}
	if !slices.EqualFunc(rules, a.rules, func(x, y SEACRule) bool { return bytes.Equal(encodeRule(x), encodeRule(y)) }) {
		a.rules = rules
		a.refresh++
	}
	return append([]byte(nil), nfc.SWOK...)
}

// deleting is which rules a Command-Delete's value v deletes.
func deleting(v []byte) (func(SEACRule) bool, bool) {
	if len(v) == 0 {
		return func(SEACRule) bool { return true }, true
	}
	tag, val, rest, err := tlv(v)
	if err != nil || len(rest) != 0 {
		return nil, false
	}
	switch tag {
	case 0x4F:
		return func(r SEACRule) bool { return bytes.Equal(r.AID, val) }, true
	case 0xE1:
		r, keep, err := parseRule(val, nil)
		if err != nil {
			return nil, false
		}
		return func(o SEACRule) bool { return keep && bytes.Equal(o.AID, r.AID) && bytes.Equal(o.Hash, r.Hash) }, true
	case 0xE2:
		var one SEACRule
		keep := false
		if err := eachRule(v, func(r SEACRule, k bool) { one, keep = r, k }); err != nil {
			return nil, false
		}
		return func(o SEACRule) bool { return keep && bytes.Equal(encodeRule(o), encodeRule(one)) }, true
	}
	return nil, false
}

func (a *aram) image() *ARAMImage {
	a.mu.Lock()
	defer a.mu.Unlock()
	im := &ARAMImage{Rules: []string{}, Refresh: a.refresh}
	for _, r := range a.rules {
		im.Rules = append(im.Rules, key(encodeRule(r)))
	}
	return im
}

// restore makes the ARA-M hold im's rules and tag; an image without an
// ARA-M (nil, an element's before it had one) holds no rules. Rules that
// do not read are an error, and the ARA-M keeps what it held. True: its
// rules are not those it held, whatever the tag says.
func (a *aram) restore(im *ARAMImage) (bool, error) {
	var rules []SEACRule
	var tag uint64
	if im != nil {
		var all []byte
		for _, h := range im.Rules {
			b, err := hex.DecodeString(h)
			if err != nil {
				return false, fmt.Errorf("the ARA-M's rule %q: %w", h, err)
			}
			all = append(all, b...)
		}
		var err error
		if rules, err = ParseRules(berTLV(0xFF40, all)); err != nil {
			return false, fmt.Errorf("the ARA-M's rules: %w", err)
		}
		tag = im.Refresh
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	changed := !slices.EqualFunc(rules, a.rules, func(x, y SEACRule) bool { return bytes.Equal(encodeRule(x), encodeRule(y)) })
	a.rules, a.refresh = rules, tag
	clear(a.rest[:])
	return changed, nil
}

// StoreRule is the ARA-M's Command-Store-REF-AR-DO of rule r.
func StoreRule(r SEACRule) []byte { return berTLV(0xF0, encodeRule(r)) }

// DeleteRules is the ARA-M's Command-Delete of every rule for the applet
// aid (nil: of the rules for every applet).
func DeleteRules(aid []byte) []byte { return berTLV(0xF1, berTLV(0x4F, aid)) }

// DeleteRule is the ARA-M's Command-Delete of the rule for the applet aid
// and the app hash (nil: every one).
func DeleteRule(aid, hash []byte) []byte { return berTLV(0xF1, refDO(aid, hash)) }

// IssueRules runs cmds (StoreRule, DeleteRules, DeleteRule) in card's
// ARA-M as the card's issuer does (SEAC v1.1 §5): on a channel to its
// issuer security domain a session under keys (SCP03; each command MACed
// and its data encrypted, each answer MACed), INSTALL [for
// personalization] of the ARA-M, then a STORE DATA of each, the last
// marked so. The first that is refused ends it. A TSM sends the same
// commands through the app relaying it (hal/se/tsm).
func IssueRules(card Card, keys Keys, cmds ...[]byte) error {
	if len(cmds) == 0 {
		return nil
	}
	ch, _, err := card.OpenChannel(ISDAID)
	if err != nil {
		return fmt.Errorf("the issuer security domain: %w", err)
	}
	defer card.CloseChannel(ch)
	challenge := make([]byte, 8)
	if _, err := rand.Read(challenge); err != nil {
		return err
	}
	h, init, err := NewHost(keys, challenge)
	if err != nil {
		return err
	}
	r, err := card.Transmit(ch, init)
	if err != nil {
		return err
	}
	ext, err := h.Authenticate(r, ISDAID, LevelCMAC|LevelCDEC|LevelRMAC)
	if err != nil {
		return fmt.Errorf("the issuer security domain: %w", err)
	}
	if r, err := card.Transmit(ch, ext); err != nil || !bytes.Equal(r, nfc.SWOK) {
		return fmt.Errorf("EXTERNAL AUTHENTICATE: % X %v", r, err)
	}
	send := func(name string, ins, p1, p2 byte, data []byte) error {
		w, err := h.Wrap(append(append([]byte{0x80, ins, p1, p2, byte(len(data))}, data...), 0x00))
		if err != nil {
			return err
		}
		r, err := card.Transmit(ch, w)
		if err != nil {
			return err
		}
		out, err := h.Unwrap(r)
		if err != nil {
			return fmt.Errorf("the answer to %s: %w", name, err)
		}
		if sw := nfc.SW(out); sw != 0x9000 {
			return fmt.Errorf("the ARA-M refused %s: %04X", name, sw)
		}
		return nil
	}
	perso := append(append([]byte{0, 0, byte(len(ARAM))}, ARAM...), 0, 0, 0)
	if err := send("INSTALL [for personalization]", 0xE6, 0x20, 0x00, perso); err != nil {
		return err
	}
	for i, c := range cmds {
		p1 := byte(0x10)
		if i == len(cmds)-1 {
			p1 = 0x90
		}
		if len(c) > 0xFF-16 {
			return fmt.Errorf("an ARA-M command of %d bytes", len(c))
		}
		if err := send(fmt.Sprintf("STORE DATA %X", c), 0xE2, p1, byte(i), c); err != nil {
			return err
		}
	}
	return nil
}
