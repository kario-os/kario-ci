package se

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
)

// A card's own access rules as GlobalPlatform's Secure Element Access
// Control v1.1 has them: its Access Rule Application Master (ARA-M)
// answers GET DATA [All] with every rule, in pieces of what one answer
// holds that GET DATA [Next] goes on with (§4.3; Annex D). A rule names
// an applet (by AID, or every applet) and an app (by the hash of what
// signs it, or every app), and says whether the app's APDUs reach the
// applet (APDU-AR-DO: never, always, or only those through its filters)
// and whether the app hears what the applet tells of a reader's
// transactions (NFC-AR-DO: never or always).

// ARAM is the ARA-M's AID (SEAC v1.1 §3.1).
var ARAM = []byte{0xA0, 0x00, 0x00, 0x01, 0x51, 0x41, 0x43, 0x4C, 0x00}

// GetDataAll, GetDataNext and GetDataRefresh are the ARA-M's commands:
// every rule, what is left of them, the tag that changes with them.
var (
	GetDataAll     = []byte{0x80, 0xCA, 0xFF, 0x40, 0x00}
	GetDataNext    = []byte{0x80, 0xCA, 0xFF, 0x60, 0x00}
	GetDataRefresh = []byte{0x80, 0xCA, 0xDF, 0x20, 0x00}
)

// Access is what a rule lets an app's APDUs do.
type Access int

const (
	// AccessNone: the rule says nothing of APDUs (an NFC-AR-DO alone),
	// which is never once the rules are combined.
	AccessNone Access = iota
	AccessAlways
	AccessFiltered
	AccessNever
)

// Filter is one APDU-AR-DO filter: a command whose first four bytes,
// masked, are the header's goes through.
type Filter struct {
	Header, Mask [4]byte
}

func (f Filter) match(cmd []byte) bool {
	for i := range 4 {
		if cmd[i]&f.Mask[i] != f.Header[i]&f.Mask[i] {
			return false
		}
	}
	return true
}

// SEACRule is a REF-AR-DO: the applet (AID nil: every applet) and the app
// (Hash nil: every app) it is for, its APDU access, and its NFC-AR-DO
// (nil for none: the events follow the APDU access).
type SEACRule struct {
	AID, Hash []byte
	APDU      Access
	Filters   []Filter
	NFC       *bool
}

// mergeNFC is the NFC-AR-DOs of rules as specific taken together: a never
// wins; nil, none of them has one.
func mergeNFC(a, b *bool) *bool {
	switch {
	case a == nil:
		return b
	case b == nil:
		return a
	}
	both := *a && *b
	return &both
}

// eventsAllowed is what the deciding rules give of an applet's
// transactions: their NFC-AR-DO, else what they give of its APDUs (SEAC
// v1.1: with no rule for NFC events, the APDU access rules decide).
func eventsAllowed(nfc *bool, apdu bool) bool {
	if nfc != nil {
		return *nfc
	}
	return apdu
}

var errRules = errors.New("the ARA-M's rules do not read")

// tlv reads one BER-TLV at b: its tag (one or two bytes), its value, and
// what follows it.
func tlv(b []byte) (tag uint16, value, rest []byte, err error) {
	if len(b) < 2 {
		return 0, nil, nil, errRules
	}
	tag, b = uint16(b[0]), b[1:]
	if tag&0x1F == 0x1F {
		tag, b = tag<<8|uint16(b[0]), b[1:]
	}
	if len(b) == 0 {
		return 0, nil, nil, errRules
	}
	n, b := int(b[0]), b[1:]
	switch n {
	case 0x81, 0x82:
		k := n - 0x80
		if len(b) < k {
			return 0, nil, nil, errRules
		}
		n = 0
		for _, c := range b[:k] {
			n = n<<8 | int(c)
		}
		b = b[k:]
	default:
		if n > 0x7F {
			return 0, nil, nil, errRules
		}
	}
	if len(b) < n {
		return 0, nil, nil, errRules
	}
	return tag, b[:n], b[n:], nil
}

// AllRulesLength is the length a GET DATA [All] answer's Response-ALL-AR-DO
// ('FF40') says, with its tag and length: what the answers have to add up
// to. ok is false when first is not one.
func AllRulesLength(first []byte) (n int, ok bool) {
	if len(first) < 3 || first[0] != 0xFF || first[1] != 0x40 {
		return 0, false
	}
	switch l := int(first[2]); {
	case l < 0x80:
		return 3 + l, true
	case l == 0x81 && len(first) >= 4:
		return 4 + int(first[3]), true
	case l == 0x82 && len(first) >= 5:
		return 5 + int(binary.BigEndian.Uint16(first[3:5])), true
	}
	return 0, false
}

// ParseRules reads a Response-ALL-AR-DO, whole. A REF-DO's AID-REF-DO
// '4F' with no value is every applet, 'C0' the applet selected by default
// (on the basic channel, which apps never have: left out); a Hash-REF-DO
// 'C1' with none every app, else a SHA-1 or SHA-256. A REF-DO without an
// AID-REF-DO is a carrier's privilege rule (Android's, for telephony), not
// an applet's, and is left out. An NFC-AR-DO 'D1' is one byte, 00 never
// or 01 always; of two APDU-AR-DOs in one AR-DO the last holds, as on
// Android. Rules for the same applet and app are combined: never before
// filters before always, and of their NFC-AR-DOs never before always.
func ParseRules(all []byte) ([]SEACRule, error) {
	tag, v, rest, err := tlv(all)
	if err != nil || tag != 0xFF40 || len(rest) != 0 {
		return nil, errRules
	}
	var rules []SEACRule
	err = eachRule(v, func(r SEACRule, keep bool) {
		if keep {
			rules = combine(rules, r)
		}
	})
	if err != nil {
		return nil, err
	}
	return rules, nil
}

// eachRule reads the REF-AR-DOs in v in turn: each rule, and whether it
// is an applet's (parseRule).
func eachRule(v []byte, f func(r SEACRule, keep bool)) error {
	for len(v) > 0 {
		tag, arDO, rest, err := tlv(v)
		if err != nil || tag != 0xE2 {
			return errRules
		}
		v = rest
		var ref, ar []byte
		for len(arDO) > 0 {
			var val []byte
			if tag, val, arDO, err = tlv(arDO); err != nil {
				return errRules
			}
			switch tag {
			case 0xE1:
				ref = val
			case 0xE3:
				ar = val
			}
		}
		r, keep, err := parseRule(ref, ar)
		if err != nil {
			return err
		}
		f(r, keep)
	}
	return nil
}

// EncodeRules is rules as a Response-ALL-AR-DO, a REF-AR-DO each in
// their order (Annex D): AID-REF-DO and Hash-REF-DO, empty for every
// applet and every app, then the AR-DO, its APDU-AR-DO unless the rule
// says nothing of APDUs and its NFC-AR-DO when it has one. It is
// ParseRules' inverse for the rules ParseRules gives (one per applet and
// app).
func EncodeRules(rules []SEACRule) []byte {
	var all []byte
	for _, r := range rules {
		all = append(all, encodeRule(r)...)
	}
	return berTLV(0xFF40, all)
}

func encodeRule(r SEACRule) []byte {
	var ar []byte
	switch r.APDU {
	case AccessNever:
		ar = berTLV(0xD0, []byte{0x00})
	case AccessAlways:
		ar = berTLV(0xD0, []byte{0x01})
	case AccessFiltered:
		var f []byte
		for _, x := range r.Filters {
			f = append(append(f, x.Header[:]...), x.Mask[:]...)
		}
		ar = berTLV(0xD0, f)
	}
	if r.NFC != nil {
		on := byte(0x00)
		if *r.NFC {
			on = 0x01
		}
		ar = append(ar, berTLV(0xD1, []byte{on})...)
	}
	return berTLV(0xE2, append(refDO(r.AID, r.Hash), berTLV(0xE3, ar)...))
}

// refDO is the REF-DO of the applet aid and the app hash (nil: every one).
func refDO(aid, hash []byte) []byte {
	return berTLV(0xE1, append(berTLV(0x4F, aid), berTLV(0xC1, hash)...))
}

// berTLV is a BER-TLV of tag (one byte, or two where the first's low five
// bits are set) and value, its length in the fewest bytes tlv reads.
func berTLV(tag uint16, value []byte) []byte {
	var out []byte
	if tag > 0xFF {
		out = append(out, byte(tag>>8))
	}
	out = append(out, byte(tag))
	switch n := len(value); {
	case n < 0x80:
		out = append(out, byte(n))
	case n <= 0xFF:
		out = append(out, 0x81, byte(n))
	default:
		out = append(out, 0x82, byte(n>>8), byte(n))
	}
	return append(out, value...)
}

func parseRule(ref, ar []byte) (r SEACRule, keep bool, err error) {
	if ref == nil {
		return r, false, errRules
	}
	hasAID, hasHash := false, false
	for len(ref) > 0 {
		var tag uint16
		var val []byte
		if tag, val, ref, err = tlv(ref); err != nil {
			return r, false, err
		}
		switch tag {
		case 0x4F:
			if len(val) != 0 && (len(val) < 5 || len(val) > 16) {
				return r, false, fmt.Errorf("an AID-REF-DO of %d bytes", len(val))
			}
			hasAID = true
			if len(val) > 0 {
				r.AID = append([]byte(nil), val...)
			}
		case 0xC0:
			return r, false, nil
		case 0xC1:
			if len(val) != 0 && len(val) != 20 && len(val) != 32 {
				return r, false, fmt.Errorf("a Hash-REF-DO of %d bytes", len(val))
			}
			hasHash = true
			if len(val) > 0 {
				r.Hash = append([]byte(nil), val...)
			}
		}
	}
	if !hasAID {
		return r, false, nil
	}
	if !hasHash {
		return r, false, errRules
	}
	for len(ar) > 0 {
		var tag uint16
		var val []byte
		if tag, val, ar, err = tlv(ar); err != nil {
			return r, false, err
		}
		switch {
		case tag == 0xD1 && len(val) == 1 && val[0] <= 0x01:
			on := val[0] == 0x01
			r.NFC = mergeNFC(r.NFC, &on)
		case tag == 0xD1:
			return r, false, errors.New("an NFC-AR-DO is one byte, 00 or 01")
		case tag != 0xD0:
		case len(val) == 1 && val[0] == 0x00:
			r.APDU, r.Filters = AccessNever, nil
		case len(val) == 1 && val[0] == 0x01:
			r.APDU, r.Filters = AccessAlways, nil
		case len(val) > 0 && len(val)%8 == 0:
			r.APDU, r.Filters = AccessFiltered, nil
			for ; len(val) > 0; val = val[8:] {
				var f Filter
				copy(f.Header[:], val[:4])
				copy(f.Mask[:], val[4:8])
				r.Filters = append(r.Filters, f)
			}
		default:
			return r, false, fmt.Errorf("an APDU-AR-DO of %d bytes", len(val))
		}
	}
	return r, true, nil
}

func combine(rules []SEACRule, r SEACRule) []SEACRule {
	for i, o := range rules {
		if !bytes.Equal(o.AID, r.AID) || !bytes.Equal(o.Hash, r.Hash) {
			continue
		}
		rules[i].NFC = mergeNFC(o.NFC, r.NFC)
		switch {
		case o.APDU == AccessNever || r.APDU == AccessNever:
			rules[i].APDU, rules[i].Filters = AccessNever, nil
		case o.APDU == AccessFiltered || r.APDU == AccessFiltered:
			rules[i].APDU = AccessFiltered
			rules[i].Filters = append(append([]Filter(nil), o.Filters...), r.Filters...)
		case r.APDU == AccessAlways:
			rules[i].APDU = AccessAlways
		}
		return rules
	}
	return append(rules, r)
}

// Decide is the APDU access the rules give the app hash (nil: an app no
// hash names, as the system image's) to the applet aid, by SEAC v1.1's
// conflict resolution (§3.2.1, as Android's AccessRuleCache has it): the
// rule for the applet and the app; else, a rule for the applet naming
// another app, never; else the applet's for every app; then every
// applet's for the app; else, every applet's naming another app, never;
// then every applet's for every app; no rule, never.
func Decide(rules []SEACRule, hash, aid []byte) (Access, []Filter) {
	r := ruleFor(rules, hash, aid)
	if r == nil || r.APDU == AccessNone {
		return AccessNever, nil
	}
	return r.APDU, r.Filters
}

// Events: the rules let the app hash have what the applet aid tells of a
// reader's transactions (EVT_TRANSACTION; SEAC's NFC event access). The
// rule Decide goes by decides, by its NFC-AR-DO, else as it gives the
// applet's APDUs (always or through filters: allowed).
func Events(rules []SEACRule, hash, aid []byte) bool {
	r := ruleFor(rules, hash, aid)
	if r == nil {
		return false
	}
	return eventsAllowed(r.NFC, r.APDU == AccessAlways || r.APDU == AccessFiltered)
}

// ruleFor is the rule that decides for the app hash and the applet aid,
// nil where they give it nothing (Decide).
func ruleFor(rules []SEACRule, hash, aid []byte) *SEACRule {
	find := func(aid, hash []byte) *SEACRule {
		for i, r := range rules {
			if bytes.Equal(r.AID, aid) && bytes.Equal(r.Hash, hash) {
				return &rules[i]
			}
		}
		return nil
	}
	other := func(aid []byte) bool {
		for _, r := range rules {
			if bytes.Equal(r.AID, aid) && r.Hash != nil && !bytes.Equal(r.Hash, hash) {
				return true
			}
		}
		return false
	}
	if r := find(aid, hash); hash != nil && r != nil {
		return r
	}
	if other(aid) {
		return nil
	}
	if r := find(aid, nil); r != nil {
		return r
	}
	if r := find(nil, hash); hash != nil && r != nil {
		return r
	}
	if other(nil) {
		return nil
	}
	return find(nil, nil)
}

// Passes: a command the access lets through (filters: one of them
// matches its header).
func Passes(a Access, filters []Filter, cmd []byte) bool {
	switch a {
	case AccessAlways:
		return true
	case AccessFiltered:
		for _, f := range filters {
			if len(cmd) >= 4 && f.match(cmd) {
				return true
			}
		}
	}
	return false
}
