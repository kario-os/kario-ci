package se

import (
	"bytes"
	"errors"
	"fmt"
	"slices"

	"github.com/kario-os/kario/hal/nfc"
)

// A SIM without an ARA-M may hold its access rules in files instead:
// GlobalPlatform SEAC v1.1 §7's Access Rule Files (ARF), in its PKCS#15
// application, as older NFC SIMs do (Android's enforcer reads them on a
// UICC that has no ARA-M). The ODF names the DODFs; the DODF's oidDO with
// GlobalPlatform's OID names the Access Control Main File, which holds a
// refresh tag and the path of the rules file; that names, per applet (or
// the one selected by default, or every other one), the file of its
// conditions: which apps, by the hash of what signs them or every app,
// with their APDU access (always, never, filters) and their NFC event
// access. What they give is SEACRules, decided as an ARA-M's are.

// PKCS15AID is the PKCS#15 application's AID (SEAC v1.1 §7.1.3);
// GPACARFAID the one Android's enforcer selects when that is not there.
var (
	PKCS15AID  = []byte{0xA0, 0x00, 0x00, 0x00, 0x63, 0x50, 0x4B, 0x43, 0x53, 0x2D, 0x31, 0x35}
	GPACARFAID = []byte{0xA0, 0x00, 0x00, 0x00, 0x18, 0x47, 0x50, 0x41, 0x43, 0x2D, 0x31, 0x35}
	// ciaAID begins the AID of an ISO/IEC 7816-15 application, the
	// standard PKCS#15 became: its OID 1.0.7816.15 as an 'E8' AID.
	ciaAID = []byte{0xE8, 0x28, 0xBD, 0x08, 0x0F}
)

var (
	// efODF is the ODF's file ID in a PKCS#15 application; efMF the MF's.
	efODF = []byte{0x50, 0x31}
	efMF  = []byte{0x3F, 0x00}
	// acMainOID is GlobalPlatform's OID of the Access Control Main File,
	// 1.2.840.114283.200.1.1, as DER has it.
	acMainOID = []byte{0x2A, 0x86, 0x48, 0x86, 0xFC, 0x6B, 0x81, 0x48, 0x01, 0x01}
)

const (
	// maxPath is a path's bytes at most: four file IDs.
	maxPath = 8
	// maxFile is a file's bytes at most, maxFiles how many files one
	// reading selects at most.
	maxFile  = 16 << 10
	maxFiles = 64
	// readPiece is what one READ BINARY asks for (Android's enforcer's).
	readPiece = 253
)

var errARF = errors.New("the card's access rule files do not read")

// derEach reads the data objects of v in turn.
func derEach(v []byte, f func(tag uint16, value []byte) error) error {
	for len(v) > 0 {
		tag, value, rest, err := tlv(v)
		if err != nil {
			return errARF
		}
		if err := f(tag, value); err != nil {
			return err
		}
		v = rest
	}
	return nil
}

// derFile is derEach over a file, whose end is padded with 'FF', and with
// 'FF' only (SEAC v1.1 §7.1.2).
func derFile(b []byte, f func(tag uint16, value []byte) error) error {
	for len(b) > 0 && b[0] != 0xFF {
		tag, value, rest, err := tlv(b)
		if err != nil {
			return errARF
		}
		if err := f(tag, value); err != nil {
			return err
		}
		b = rest
	}
	if len(unfilled(b, 0xFF)) > 0 {
		return errARF
	}
	return nil
}

// unfilled is b from its first byte that is none of fill (bytes.TrimLeft
// would take a cutset as UTF-8, and with it every byte not UTF-8).
func unfilled(b []byte, fill ...byte) []byte {
	for len(b) > 0 && bytes.IndexByte(fill, b[0]) >= 0 {
		b = b[1:]
	}
	return b
}

// derAt reads the data object at v, which has the tag want.
func derAt(v []byte, want uint16) (value, rest []byte, err error) {
	tag, value, rest, err := tlv(v)
	if err != nil || tag != want {
		return nil, nil, errARF
	}
	return value, rest, nil
}

// derOne is the data object v holds, and nothing else.
func derOne(v []byte) (uint16, []byte, error) {
	tag, value, rest, err := tlv(v)
	if err != nil || len(rest) > 0 {
		return 0, nil, errARF
	}
	return tag, value, nil
}

// derOnly is the value of the data object v holds, which has the tag want.
func derOnly(v []byte, want uint16) ([]byte, error) {
	tag, value, err := derOne(v)
	if err != nil || tag != want {
		return nil, errARF
	}
	return value, nil
}

// pathAt reads the PKCS#15 Path at v (SEQUENCE { path OCTET STRING, index
// INTEGER OPTIONAL, length [0] INTEGER OPTIONAL }): its file IDs,
// relative to the PKCS#15 application (SEAC v1.1 §7.1.1). One with an
// index and a length, a part of a file, is refused.
func pathAt(v []byte) (path, rest []byte, err error) {
	seq, rest, err := derAt(v, 0x30)
	if err != nil {
		return nil, nil, err
	}
	p, err := derOnly(seq, 0x04)
	if err != nil || len(p) == 0 || len(p)%2 != 0 || len(p) > maxPath {
		return nil, nil, errARF
	}
	return bytes.Clone(p), rest, nil
}

// pathIn is the one Path v holds.
func pathIn(v []byte) ([]byte, error) {
	p, rest, err := pathAt(v)
	if err == nil && len(rest) > 0 {
		err = errARF
	}
	return p, err
}

// parseODF reads an ODF: the paths of its DODFs (dataObjects [7]); its
// other entries are let be.
func parseODF(b []byte) ([][]byte, error) {
	var dodfs [][]byte
	err := derFile(b, func(tag uint16, v []byte) error {
		if tag != 0xA7 {
			return nil
		}
		p, err := pathIn(v)
		dodfs = append(dodfs, p)
		return err
	})
	if err != nil {
		return nil, err
	}
	return dodfs, nil
}

// parseDODF reads a DODF: the path of the Access Control Main File in its
// oidDO ([1]) with GlobalPlatform's OID, nil when none has it (SEAC v1.1
// §7.1.4). Its other data objects are let be; two such oidDOs, refused.
func parseDODF(b []byte) ([]byte, error) {
	var main []byte
	err := derFile(b, func(tag uint16, v []byte) error {
		if tag != 0xA1 {
			return nil
		}
		_, rest, err := derAt(v, 0x30)
		if err == nil {
			_, rest, err = derAt(rest, 0x30)
		}
		if err == nil && len(rest) > 0 && rest[0] == 0xA0 {
			_, rest, err = derAt(rest, 0xA0)
		}
		var oidDO []byte
		if err == nil {
			oidDO, err = derOnly(rest, 0xA1)
		}
		if err == nil {
			oidDO, err = derOnly(oidDO, 0x30)
		}
		if err != nil {
			return err
		}
		oid, value, err := derAt(oidDO, 0x06)
		switch {
		case err != nil:
			return err
		case !bytes.Equal(oid, acMainOID):
			return nil
		case main != nil:
			return errARF
		}
		main, err = pathIn(value)
		return err
	})
	if err != nil {
		return nil, err
	}
	return main, nil
}

// parseACMain reads the Access Control Main File (SEAC v1.1 §7.1.5): its
// refresh tag and the rules file's path; fields after them, which later
// versions may add, are let be.
func parseACMain(b []byte) (tag [8]byte, rules []byte, err error) {
	n := 0
	err = derFile(b, func(t uint16, v []byte) error {
		if n++; n > 1 || t != 0x30 {
			return errARF
		}
		refresh, rest, err := derAt(v, 0x04)
		if err != nil || len(refresh) != 8 {
			return errARF
		}
		copy(tag[:], refresh)
		if rules, rest, err = pathAt(rest); err != nil {
			return err
		}
		return derEach(rest, func(uint16, []byte) error { return nil })
	})
	if err == nil && rules == nil {
		err = errARF
	}
	if err != nil {
		return tag, nil, err
	}
	return tag, rules, nil
}

// arfRule is a Rule of the rules file: the applet it is for (aid nil,
// every applet no other Rule names; byDefault, the one selected by
// default, which no app's channel reaches) and the path of the file of
// its conditions.
type arfRule struct {
	aid, conditions []byte
	byDefault       bool
}

// parseACRules reads the Access Control Rules File (SEAC v1.1 §7.1.6):
// Rule ::= SEQUENCE { target: aid [0] EXPLICIT OCTET STRING, default [1]
// NULL or others [2] NULL; conditions Path } each.
func parseACRules(b []byte) ([]arfRule, error) {
	var rules []arfRule
	err := derFile(b, func(tag uint16, v []byte) error {
		if tag != 0x30 {
			return errARF
		}
		t, target, rest, err := tlv(v)
		if err != nil {
			return errARF
		}
		var r arfRule
		switch {
		case t == 0xA0:
			aid, err := derOnly(target, 0x04)
			if err != nil || len(aid) < 5 || len(aid) > 16 {
				return errARF
			}
			r.aid = bytes.Clone(aid)
		case t == 0x81 && len(target) == 0:
			r.byDefault = true
		case t != 0x82 || len(target) > 0:
			return errARF
		}
		r.conditions, err = pathIn(rest)
		rules = append(rules, r)
		return err
	})
	if err != nil {
		return nil, err
	}
	return rules, nil
}

// parseACConditions reads an Access Control Conditions File (SEAC v1.1
// §7.1.7) as the rules for the applet aid (nil: every applet): one for
// each Condition ::= SEQUENCE { deviceAppID OCTET STRING OPTIONAL,
// accessRules [0] AccessRules OPTIONAL }; an empty file lets no app
// reach the applet nor hear of its transactions.
func parseACConditions(b []byte, aid []byte) ([]SEACRule, error) {
	var rules []SEACRule
	err := derFile(b, func(tag uint16, v []byte) error {
		if tag != 0x30 {
			return errARF
		}
		r, err := arfCondition(v)
		r.AID = aid
		rules = append(rules, r)
		return err
	})
	switch {
	case err != nil:
		return nil, err
	case len(rules) == 0:
		refused := false
		return []SEACRule{{AID: aid, APDU: AccessNever, NFC: &refused}}, nil
	}
	return rules, nil
}

// arfCondition is a Condition's rule, by SEAC v1.1 Table 7-4: its app is the
// hash it names (a SHA-1 or a SHA-256), none or an empty one every app.
// No AccessRules, or none in them (as SEAC v1.0's cards have it): APDUs
// always, and the events follow them. An NFCAccessRule with no
// APDUAccessRule: no APDU (SEAC v1.1, where v1.0 and Android's enforcer
// say always). Each kind of AccessRule at most once.
func arfCondition(v []byte) (SEACRule, error) {
	r := SEACRule{APDU: AccessAlways}
	if len(v) > 0 && v[0] == 0x04 {
		hash, rest, err := derAt(v, 0x04)
		if err != nil {
			return r, err
		}
		switch len(hash) {
		case 0:
		case 20, 32:
			r.Hash = bytes.Clone(hash)
		default:
			return r, fmt.Errorf("%w: a deviceAppID of %d bytes", errARF, len(hash))
		}
		v = rest
	}
	if len(v) == 0 {
		return r, nil
	}
	access, err := derOnly(v, 0xA0)
	if err != nil {
		return r, err
	}
	apdu, events := false, false
	err = derEach(access, func(tag uint16, x []byte) error {
		switch {
		case tag == 0xA0 && !apdu:
			apdu = true
			return arfAPDU(&r, x)
		case tag == 0xA1 && !events:
			events = true
			p, err := derOnly(x, 0x80)
			if err != nil {
				return err
			}
			on, err := derBool(p)
			r.NFC = &on
			return err
		}
		return errARF
	})
	if events && !apdu {
		r.APDU = AccessNone
	}
	return r, err
}

// arfAPDU sets r's APDU access by an APDUAccessRule: apduPermission [0]
// BOOLEAN or apduFilter [1] SEQUENCE OF OCTET STRING (SIZE(8)), header
// then mask.
func arfAPDU(r *SEACRule, x []byte) error {
	t, v, err := derOne(x)
	switch {
	case err != nil:
		return err
	case t == 0x80:
		on, err := derBool(v)
		r.APDU = AccessNever
		if on {
			r.APDU = AccessAlways
		}
		return err
	case t != 0xA1:
		return errARF
	}
	r.APDU = AccessFiltered
	err = derEach(v, func(t uint16, f []byte) error {
		if t != 0x04 || len(f) != 8 {
			return errARF
		}
		var fl Filter
		copy(fl.Header[:], f[:4])
		copy(fl.Mask[:], f[4:])
		r.Filters = append(r.Filters, fl)
		return nil
	})
	if err == nil && len(r.Filters) == 0 {
		err = errARF
	}
	return err
}

// derBool is a BOOLEAN's value: '00' false, '01' (SEAC's examples) or
// 'FF' (DER) true.
func derBool(v []byte) (bool, error) {
	if len(v) != 1 || v[0] != 0x00 && v[0] != 0x01 && v[0] != 0xFF {
		return false, errARF
	}
	return v[0] != 0x00, nil
}

// arfRead is what a reading of the ARF gave: the PKCS#15 application it
// is in (by its AID, or by df, its DF's path from the MF; both nil:
// none), the Access Control Main File's path and refresh tag, the rules;
// and the card's EF_DIR (nil: not read).
type arfRead struct {
	aid, df, main []byte
	tag           [8]byte
	rules         []SEACRule
	dir           *efDir
}

// efDir is what the card's EF_DIR named: the AIDs of its PKCS#15
// applications other than PKCS15AID and GPACARFAID, and the paths of
// their DFs from the MF, these two's too.
type efDir struct{ apps, dfs [][]byte }

// arfRules reads the ARF through a channel of its own, closed after, to
// the first of PKCS15AID and GPACARFAID the card has (as Android's
// enforcer), failing both to the first of the PKCS#15 applications its
// EF_DIR names (readDir) by their AIDs, then by their paths, in its
// order; none, or no Access Control Main File, is no rule. While a
// session is open (the card's removal is heard then), the application
// last read is tried first, EF_DIR is not read again, and the rules are
// read again only when the main file's refresh tag changed.
func (u *UICC) arfRules() ([]SEACRule, error) {
	u.mu.Lock()
	last := u.arf
	u.mu.Unlock()
	if last != nil && (last.aid != nil || last.df != nil) {
		if rules, ok, err := u.arfIn(last.aid, last.df, last, last.dir); ok {
			return rules, err
		}
	}
	for _, aid := range [][]byte{PKCS15AID, GPACARFAID} {
		if rules, ok, err := u.arfIn(aid, nil, last, nil); ok {
			return rules, err
		}
	}
	var dir *efDir
	if last != nil {
		dir = last.dir
	}
	if dir == nil {
		var err error
		if dir, err = u.readDir(); err != nil {
			u.keepARF(nil)
			return nil, err
		}
	}
	for _, aid := range dir.apps {
		if rules, ok, err := u.arfIn(aid, nil, last, dir); ok {
			return rules, err
		}
	}
	for _, df := range dir.dfs {
		if rules, ok, err := u.arfIn(nil, df, last, dir); ok {
			return rules, err
		}
	}
	u.keepARF(&arfRead{dir: dir})
	return nil, nil
}

// arfIn reads the ARF of the application aid, or of the one in the DF df
// through a channel to no applet (Android's enforcer's way to a PKCS#15
// application EF_DIR gives the path of), kept with dir; ok false when
// the card has no such applet or opens no such channel.
func (u *UICC) arfIn(aid, df []byte, last *arfRead, dir *efDir) (rules []SEACRule, ok bool, err error) {
	ch, _, err := u.card.OpenChannel(aid)
	if errors.Is(err, ErrNoApplet) {
		return nil, false, nil
	}
	if err != nil {
		u.keepARF(nil)
		return nil, true, err
	}
	r, err := readARF(&pkcs15{card: u.card, ch: ch, df: df}, aid, last)
	u.card.CloseChannel(ch)
	if err != nil {
		u.keepARF(nil)
		return nil, true, err
	}
	if r == nil {
		r = &arfRead{}
	}
	r.dir = dir
	u.keepARF(r)
	return r.rules, true, nil
}

// readDir reads the card's EF_DIR for the PKCS#15 applications it names,
// SEAC's other way to the application: a template's AID that is
// PKCS15AID or GPACARFAID with more bytes after it, or an ISO/IEC
// 7816-15 application's (those two themselves were tried already; the
// templates' labels are not looked at), and the path in the template of
// any of these, the two included (Android's enforcer takes PKCS15AID's).
// A card whose way to it reads no EF_DIR, or that has none, names none.
func (u *UICC) readDir() (*efDir, error) {
	d := &efDir{}
	reader, ok := u.card.(DirReader)
	if !ok {
		return d, nil
	}
	records, err := reader.ReadDir()
	if errors.Is(err, ErrNoFile) {
		return d, nil
	}
	if err != nil {
		return nil, err
	}
	apps, err := dirApps(records)
	if err != nil {
		return nil, err
	}
	in := func(l [][]byte, b []byte) bool {
		return slices.ContainsFunc(l, func(a []byte) bool { return bytes.Equal(a, b) })
	}
	for _, a := range apps {
		if !pkcs15Like(a.aid) {
			continue
		}
		if !bytes.Equal(a.aid, PKCS15AID) && !bytes.Equal(a.aid, GPACARFAID) && !in(d.apps, a.aid) {
			d.apps = append(d.apps, a.aid)
		}
		if a.df != nil && !in(d.dfs, a.df) {
			d.dfs = append(d.dfs, a.df)
		}
	}
	return d, nil
}

// pkcs15Like: aid is a PKCS#15 application's, by readDir's rule.
func pkcs15Like(aid []byte) bool {
	return bytes.HasPrefix(aid, PKCS15AID) || bytes.HasPrefix(aid, GPACARFAID) || bytes.HasPrefix(aid, ciaAID)
}

// dirApp is an application EF_DIR names: its AID, and the path of its DF
// from the MF when its template gives one and it is a PKCS#15
// application's.
type dirApp struct{ aid, df []byte }

// dirApps is the applications of the templates in EF_DIR's records, in
// their order: '61' each, holding the AID '4F' once (5 to 16 bytes), and
// its label '50' and more, let be (ISO/IEC 7816-4 §8.2.1.1); its path
// '51' (file IDs, from the MF or with it first) too but in a PKCS#15
// application's, which has it once, of at most maxPath bytes. Bytes '00'
// and 'FF' around the templates are filling (§8.1), a record of them one
// not used. A record that does not read is refused whole.
func dirApps(records [][]byte) ([]dirApp, error) {
	var apps []dirApp
	for i, b := range records {
		for b = unfilled(b, 0x00, 0xFF); len(b) > 0; b = unfilled(b, 0x00, 0xFF) {
			tag, v, rest, err := tlv(b)
			var a dirApp
			var paths [][]byte
			if err == nil && tag == 0x61 {
				err = derEach(v, func(t uint16, x []byte) error {
					switch {
					case t == 0x51:
						paths = append(paths, x)
					case t != 0x4F:
					case a.aid != nil || len(x) < 5 || len(x) > 16:
						return errARF
					default:
						a.aid = bytes.Clone(x)
					}
					return nil
				})
			}
			if err == nil && a.aid != nil && pkcs15Like(a.aid) && len(paths) > 0 {
				a.df, err = fromMF(paths)
			}
			if err != nil || tag != 0x61 || a.aid == nil {
				return nil, fmt.Errorf("%w: EF_DIR's record %d", errARF, i+1)
			}
			apps = append(apps, a)
			b = rest
		}
	}
	return apps, nil
}

// fromMF is the one path of paths as file IDs from the MF, the MF's
// first.
func fromMF(paths [][]byte) ([]byte, error) {
	p := paths[0]
	if len(paths) > 1 || len(p) == 0 || len(p)%2 != 0 || len(p) > maxPath {
		return nil, errARF
	}
	if bytes.HasPrefix(p, efMF) {
		return bytes.Clone(p), nil
	}
	return slices.Concat(efMF, p), nil
}

// keepARF keeps r as the last reading while a session is open.
func (u *UICC) keepARF(r *arfRead) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.arf = nil
	if len(u.open) > 0 {
		u.arf = r
	}
}

// readARF reads the ARF in the application aid (or f's DF) through f;
// last, the reading before (nil for none), saves the ODF and DODFs, and
// the rest too when the refresh tag is the same. Nil, the application
// has no Access Control Main File.
func readARF(f *pkcs15, aid []byte, last *arfRead) (*arfRead, error) {
	if last != nil && (!bytes.Equal(last.aid, aid) || !bytes.Equal(last.df, f.df)) {
		last = nil
	}
	r := &arfRead{aid: aid, df: f.df}
	if last != nil {
		r.main = last.main
	} else {
		odf, err := f.read(efODF)
		if err != nil {
			return nil, err
		}
		dodfs, err := parseODF(odf)
		if err != nil {
			return nil, err
		}
		for _, p := range dodfs {
			b, err := f.read(p)
			if err != nil {
				return nil, err
			}
			m, err := parseDODF(b)
			switch {
			case err != nil:
				return nil, err
			case m != nil && r.main != nil:
				return nil, errARF
			case m != nil:
				r.main = m
			}
		}
		if r.main == nil {
			return nil, nil
		}
	}
	b, err := f.read(r.main)
	if err != nil {
		return nil, err
	}
	var rulesFile []byte
	if r.tag, rulesFile, err = parseACMain(b); err != nil {
		return nil, err
	}
	if last != nil && last.tag == r.tag {
		r.rules = last.rules
		return r, nil
	}
	if b, err = f.read(rulesFile); err != nil {
		return nil, err
	}
	targets, err := parseACRules(b)
	if err != nil {
		return nil, err
	}
	conditions := map[string][]byte{}
	for _, t := range targets {
		c, ok := conditions[string(t.conditions)]
		if !ok {
			if c, err = f.read(t.conditions); err != nil {
				return nil, err
			}
			conditions[string(t.conditions)] = c
		}
		rules, err := parseACConditions(c, t.aid)
		if err != nil {
			return nil, err
		}
		if t.byDefault {
			continue
		}
		for _, x := range rules {
			r.rules = combine(r.rules, x)
		}
	}
	return r, nil
}

// pkcs15 is a channel to the PKCS#15 application, which reads its files;
// or, with df (its DF's path from the MF), a channel to no applet, where
// a path that does not begin at the MF is the DF's path and it.
type pkcs15 struct {
	card  Card
	ch    string
	df    []byte
	files int
}

// read is the transparent file at path: each file ID selected in turn
// (P2 '04': its FCP, which gives the size), then READ BINARY in pieces,
// as long as the card answers them.
func (p *pkcs15) read(path []byte) ([]byte, error) {
	if p.files++; p.files > maxFiles {
		return nil, errARF
	}
	if p.df != nil && !bytes.HasPrefix(path, efMF) {
		path = slices.Concat(p.df, path)
	}
	var fcp []byte
	for i := 0; i < len(path); i += 2 {
		r, err := send(p.card, p.ch, []byte{0x00, 0xA4, 0x00, 0x04, 0x02, path[i], path[i+1], 0x00})
		if err != nil {
			return nil, err
		}
		if sw := nfc.SW(r); sw != 0x9000 {
			return nil, fmt.Errorf("%w: selecting %X answers %04X", errARF, path[:i+2], sw)
		}
		fcp = r[:len(r)-2]
	}
	size, err := efSize(fcp)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, size)
	for len(out) < size {
		n := min(readPiece, size-len(out))
		r, err := send(p.card, p.ch, []byte{0x00, 0xB0, byte(len(out) >> 8), byte(len(out)), byte(n)})
		if err != nil {
			return nil, err
		}
		if got := len(r) - 2; nfc.SW(r) != 0x9000 || got == 0 || got > n {
			return nil, fmt.Errorf("%w: reading %X answers %X", errARF, path, r)
		}
		out = append(out, r[:len(r)-2]...)
	}
	return out, nil
}

// efSize is a transparent EF's size by its FCP (ETSI TS 102 221 §11.1.1:
// '62', with a file descriptor '82' and a file size '80').
func efSize(fcp []byte) (int, error) {
	v, err := derOnly(fcp, 0x62)
	if err != nil {
		return 0, err
	}
	size, transparent := -1, false
	err = derEach(v, func(tag uint16, x []byte) error {
		switch {
		case tag == 0x82 && len(x) > 0:
			transparent = x[0]&0x07 == 0x01 && x[0]&0x38 != 0x38
		case tag == 0x80 && len(x) > 0 && len(x) <= 4:
			size = 0
			for _, c := range x {
				size = size<<8 | int(c)
			}
		}
		return nil
	})
	switch {
	case err != nil:
		return 0, err
	case !transparent || size < 0:
		return 0, fmt.Errorf("%w: not a transparent file (FCP %X)", errARF, fcp)
	case size > maxFile:
		return 0, fmt.Errorf("%w: a file of %d bytes", errARF, size)
	}
	return size, nil
}
