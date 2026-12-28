package se

import (
	"bytes"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"

	"github.com/kario-os/kario/hal/nfc"
)

// GlobalPlatform card content management in the simulated element
// (GlobalPlatform Card Specification v2.3, GPCS below): the issuer
// security domain (ISD), the supplementary security domains (SSD) it
// installs, and the load files and applets each domain loaded and
// installed, each associated with that domain. A domain takes its
// commands in an SCP03 session (scp03.go) of its own per logical channel:
// INITIALIZE UPDATE and EXTERNAL AUTHENTICATE open it, then INSTALL,
// LOAD, DELETE and STORE DATA come MACed, their data encrypted. Whoever
// relays them (the wallet app) sees no keys and no personalisation data,
// and cannot change a byte unnoticed.
//
// A real load file carries a Java Card CAP file; the stand-in's carries
// the name of an applet kind compiled into the element (Code), so a LOAD
// only chooses among applets the element already has.

var (
	// ISDAID is the issuer security domain's AID (GPCS's default).
	ISDAID = []byte{0xA0, 0x00, 0x00, 0x01, 0x51, 0x00, 0x00, 0x00}
	// SDPackageAID and SDModuleAID are the security domain's code in the
	// element: INSTALL from them makes a supplementary security domain.
	SDPackageAID = []byte{0xA0, 0x00, 0x00, 0x01, 0x51, 0x53, 0x50}
	SDModuleAID  = []byte{0xA0, 0x00, 0x00, 0x01, 0x51, 0x53, 0x50, 0x41}
)

// Privileges, the first two of an applet's three bytes (GPCS Table 6-1):
// a security domain; one that loads, installs and deletes by itself
// (Authorized Management).
const (
	PrivSecurityDomain   = 0x80
	PrivAuthorizedManage = 0x40
)

// Life cycle states (GPCS §5.3).
const (
	lcSelectable   = 0x07
	lcPersonalized = 0x0F
)

// testKey is GlobalPlatform's published default key, 40 41 ... 4F.
func testKey() []byte {
	k := make([]byte, 16)
	for i := range k {
		k[i] = 0x40 + byte(i)
	}
	return k
}

// TestISDKeys are the simulated element's issuer security domain keys:
// TEST KEYS, GlobalPlatform's published default key as Key-ENC, Key-MAC
// and Key-DEK, known to everyone. A real element's belong to its issuer
// and never reach the phone (30-nfc.md §6.3).
var TestISDKeys = Keys{Version: 0x30, ENC: testKey(), MAC: testKey(), DEK: testKey()}

// Personalizer is an applet taking personalisation data: the STORE DATA
// commands its domain passes on in clear after INSTALL [for
// personalization] (GPCS §11.11).
type Personalizer interface {
	StoreData(data []byte, last bool) []byte
}

// Code is the applets the element can make, by kind; a load file names
// one.
type Code map[string]func() Applet

func sw(a, b byte) []byte { return []byte{a, b} }

var (
	swDone    = []byte{0x00, 0x90, 0x00} // INSTALL, LOAD, DELETE: the '00' of no receipt
	swNoKeys  = sw(0x6A, 0x88)
	swBadData = sw(0x6A, 0x80)
	swBadP1P2 = sw(0x6A, 0x86)
)

// card is the element's GlobalPlatform registry.
type card struct {
	mu      sync.Mutex
	s       *Sim
	code    Code
	domains map[string]*domain
	files   map[string]*loadFile
	apps    map[string]*gpApp
}

type loadFile struct {
	aid          []byte
	kind, domain string
}

type gpApp struct {
	aid, privileges []byte
	file, domain    string
	state           byte
}

type domain struct {
	c          *card
	aid        []byte
	parent     string
	privileges []byte
	keys       Keys
	// seq is the key set's sequence counter, the pseudo-random card
	// challenges' (Amendment D §6.2.2.1).
	seq      uint32
	state    byte
	sessions [MaxChannels + 1]*cardSession
}

// cardSession is a domain's SCP03 session on one logical channel, and
// what its commands started: a load, a personalisation.
type cardSession struct {
	*session
	authenticated, aborted bool
	load                   *pendingLoad
	perso                  string
	block                  int
}

type pendingLoad struct {
	aid  []byte
	next int
	data []byte
}

// InstallISD makes the element's issuer security domain, at ISDAID with
// key set keys; what it and the domains it installs load is made by
// code.
func (s *Sim) InstallISD(keys Keys, code Code) error {
	if !keys.valid() {
		return errors.New("an issuer security domain needs a key set of AES keys")
	}
	c := &card{s: s, code: code, domains: map[string]*domain{}, files: map[string]*loadFile{}, apps: map[string]*gpApp{}}
	isd := &domain{c: c, aid: ISDAID, privileges: []byte{PrivSecurityDomain, PrivAuthorizedManage, 0}, keys: keys, state: lcPersonalized}
	c.domains[key(ISDAID)] = isd
	s.mu.Lock()
	s.gp = c
	s.mu.Unlock()
	s.Install(ISDAID, isd)
	return nil
}

func validAID(aid []byte) bool { return len(aid) >= 5 && len(aid) <= 16 }

// lvs splits data into fields of a length byte and that many bytes.
func lvs(data []byte) ([][]byte, bool) {
	var out [][]byte
	for len(data) > 0 {
		n := int(data[0])
		if len(data) < 1+n {
			return nil, false
		}
		out = append(out, data[1:1+n])
		data = data[1+n:]
	}
	return out, true
}

// LoadFileData is the stand-in's load file for applet kind: tag 'C4' (the
// Load File Data Block), its BER length, the kind's name.
func LoadFileData(kind string) []byte {
	n := len(kind)
	out := []byte{0xC4}
	switch {
	case n < 0x80:
		out = append(out, byte(n))
	case n < 0x100:
		out = append(out, 0x81, byte(n))
	default:
		out = append(out, 0x82, byte(n>>8), byte(n))
	}
	return append(out, kind...)
}

func loadFileKind(data []byte) (string, bool) {
	if len(data) < 2 || data[0] != 0xC4 {
		return "", false
	}
	n, rest := int(data[1]), data[2:]
	switch {
	case data[1] == 0x81 && len(rest) >= 1:
		n, rest = int(rest[0]), rest[1:]
	case data[1] == 0x82 && len(rest) >= 2:
		n, rest = int(rest[0])<<8|int(rest[1]), rest[2:]
	case data[1] >= 0x80:
		return "", false
	}
	if n != len(rest) {
		return "", false
	}
	return string(rest), true
}

func (d *domain) Process(cmd []byte, contactless bool) []byte {
	if contactless || len(cmd) < 4 {
		return append([]byte(nil), nfc.SWConditions...)
	}
	c := d.c
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := ChannelOf(cmd[0])
	if nfc.SelectAID(cmd) != nil {
		d.sessions[ch] = nil
		return append([]byte(nil), nfc.SWOK...)
	}
	a, err := parseAPDU(cmd)
	switch {
	case err != nil:
		return sw(0x67, 0x00)
	case a.cla&0x80 == 0:
		return sw(0x6E, 0x00)
	case a.ins == 0x50:
		return d.initializeUpdate(ch, a)
	case a.ins == 0x82:
		return d.externalAuthenticate(ch, a)
	}
	cs := d.sessions[ch]
	if cs == nil || !cs.authenticated {
		return append([]byte(nil), SWSecurity...)
	}
	plain, err := cs.unwrap(cmd)
	if err != nil {
		cs.authenticated, cs.aborted = false, true
		return append([]byte(nil), SWSecurity...)
	}
	p, _ := parseAPDU(plain)
	return cs.wrapAnswer(d.manage(cs, p))
}

// initializeUpdate opens a session on channel ch: the card challenge from
// the sequence counter and the domain's AID, the session keys, the card
// cryptogram (Amendment D §7.1.1).
func (d *domain) initializeUpdate(ch int, a apdu) []byte {
	d.sessions[ch] = nil
	switch {
	case len(a.data) != 8:
		return sw(0x67, 0x00)
	case a.p2 != 0:
		return swBadP1P2
	case !d.keys.valid() || a.p1 != 0 && a.p1 != d.keys.Version:
		return swNoKeys
	case d.seq >= 0xFFFFFF:
		return append([]byte(nil), nfc.SWConditions...)
	}
	d.seq++
	seq := []byte{byte(d.seq >> 16), byte(d.seq >> 8), byte(d.seq)}
	challenge := derive(d.keys.ENC, dCardChallenge, append(append([]byte(nil), seq...), d.aid...), 64)
	s := newSession(d.keys, a.data, challenge)
	d.sessions[ch] = &cardSession{session: s}
	out := append(make([]byte, 10), d.keys.Version, 0x03, scpI)
	out = append(append(append(out, challenge...), s.cryptogram(dCardCryptogram)...), seq...)
	return append(out, 0x90, 0x00)
}

// externalAuthenticate checks the host cryptogram and the command's MAC,
// and sets the session's security level; the domain takes no level
// below C-MAC (Amendment D §7.1.2).
func (d *domain) externalAuthenticate(ch int, a apdu) []byte {
	cs := d.sessions[ch]
	if cs == nil || cs.authenticated || cs.aborted {
		return append([]byte(nil), nfc.SWConditions...)
	}
	switch a.p1 {
	case LevelCMAC, LevelCMAC | LevelCDEC, LevelCMAC | LevelRMAC, LevelCMAC | LevelCDEC | LevelRMAC, LevelCMAC | LevelCDEC | LevelRMAC | LevelRENC:
	default:
		d.sessions[ch] = nil
		return swBadP1P2
	}
	if !secured(a.cla) || a.p2 != 0 || len(a.data) != 16 {
		d.sessions[ch] = nil
		return swBadData
	}
	m := cs.macOf(a, a.data[:8])
	if subtle.ConstantTimeCompare(cs.cryptogram(dHostCryptogram), a.data[:8]) != 1 || subtle.ConstantTimeCompare(m[:8], a.data[8:]) != 1 {
		d.sessions[ch] = nil
		return sw(0x63, 0x00)
	}
	cs.chain, cs.level, cs.authenticated = m, a.p1, true
	return append([]byte(nil), nfc.SWOK...)
}

// manage is a command in clear from an authenticated session.
func (d *domain) manage(cs *cardSession, a apdu) []byte {
	if d.parent != "" && d.privileges[1]&PrivAuthorizedManage == 0 {
		return append([]byte(nil), nfc.SWConditions...)
	}
	switch a.ins {
	case 0xE6:
		return d.install(cs, a)
	case 0xE8:
		return d.load(cs, a)
	case 0xE4:
		return d.delete(a)
	case 0xE2:
		return d.storeData(cs, a)
	}
	return sw(0x6D, 0x00)
}

// taken: aid names something in the element already.
func (c *card) taken(aid []byte) bool {
	k := key(aid)
	return c.domains[k] != nil || c.apps[k] != nil || c.files[k] != nil || c.s.Applet(aid) != nil || bytes.Equal(aid, SDPackageAID)
}

// install is INSTALL (GPCS §11.5): [for load] (P1 02: the load file's
// AID, its domain, the hash, load parameters, token), [for install and
// make selectable] (0C: load file, module, applet AID, privileges,
// install parameters, token), [for personalization] (20: the applet's
// AID in the third field). The ARA-M is the issuer security domain's to
// personalize, as often as it likes: its STORE DATA are the rules'
// updates (SEAC v1.1 §5).
func (d *domain) install(cs *cardSession, a apdu) []byte {
	c, me := d.c, key(d.aid)
	f, ok := lvs(a.data)
	if a.p2 != 0 {
		return swBadP1P2
	}
	switch a.p1 {
	case 0x02:
		if !ok || len(f) != 5 || !validAID(f[0]) || len(f[1]) != 0 && !bytes.Equal(f[1], d.aid) || c.taken(f[0]) {
			return swBadData
		}
		cs.load = &pendingLoad{aid: append([]byte(nil), f[0]...)}
		return append([]byte(nil), swDone...)
	case 0x0C:
		if !ok || len(f) != 6 || !validAID(f[2]) || len(f[3]) != 1 && len(f[3]) != 3 || c.taken(f[2]) {
			return swBadData
		}
		aid := append([]byte(nil), f[2]...)
		priv := append(append([]byte(nil), f[3]...), 0, 0)[:3]
		if bytes.Equal(f[0], SDPackageAID) {
			if d.parent != "" || !bytes.Equal(f[1], SDModuleAID) || priv[0]&PrivSecurityDomain == 0 {
				return swBadData
			}
			sd := &domain{c: c, aid: aid, parent: me, privileges: priv, state: lcSelectable}
			c.domains[key(aid)] = sd
			c.s.Install(aid, sd)
			return append([]byte(nil), swDone...)
		}
		lf := c.files[key(f[0])]
		if lf == nil || lf.domain != me {
			return swNoKeys
		}
		if priv[0]&PrivSecurityDomain != 0 || c.code[lf.kind] == nil {
			return swBadData
		}
		c.apps[key(aid)] = &gpApp{aid: aid, privileges: priv, file: key(lf.aid), domain: me, state: lcSelectable}
		c.s.Install(aid, c.code[lf.kind]())
		return append([]byte(nil), swDone...)
	case 0x20:
		if !ok || len(f) < 3 {
			return swBadData
		}
		k := key(f[2])
		var owner string
		var state byte
		if app := c.apps[k]; app != nil {
			owner, state = app.domain, app.state
		} else if sd := c.domains[k]; sd != nil {
			owner, state = sd.parent, sd.state
		} else if k == key(ARAM) {
			owner, state = key(ISDAID), lcSelectable
		}
		switch {
		case owner != me:
			return swNoKeys
		case state == lcPersonalized:
			return append([]byte(nil), nfc.SWConditions...)
		}
		cs.perso, cs.block = k, 0
		return append([]byte(nil), nfc.SWOK...)
	}
	return swBadP1P2
}

// load is LOAD (GPCS §11.6): the blocks of the load file INSTALL [for
// load] announced, numbered from 0 in P2, the last with P1 b8.
func (d *domain) load(cs *cardSession, a apdu) []byte {
	l := cs.load
	if l == nil {
		return append([]byte(nil), nfc.SWConditions...)
	}
	if int(a.p2) != l.next || a.p1&0x7F != 0 {
		cs.load = nil
		return swBadP1P2
	}
	l.data = append(l.data, a.data...)
	l.next++
	if a.p1&0x80 == 0 {
		return append([]byte(nil), nfc.SWOK...)
	}
	cs.load = nil
	kind, ok := loadFileKind(l.data)
	if !ok || d.c.code[kind] == nil {
		return swBadData
	}
	d.c.files[key(l.aid)] = &loadFile{aid: l.aid, kind: kind, domain: key(d.aid)}
	return append([]byte(nil), swDone...)
}

// delete is DELETE (GPCS §11.2) of an applet, a load file or a
// supplementary security domain associated with this domain (anything
// else is not found; a domain never deletes itself); with P2 b8 (and
// related objects) a load file's applets and a domain's load files and
// applets go too, without it what still has them is refused.
func (d *domain) delete(a apdu) []byte {
	c, me := d.c, key(d.aid)
	if a.p1 != 0 || a.p2&0x7F != 0 || len(a.data) < 2 || a.data[0] != 0x4F || int(a.data[1]) != len(a.data)-2 {
		return swBadData
	}
	related := a.p2&0x80 != 0
	k := key(a.data[2:])
	var gone []string
	switch {
	case c.apps[k] != nil:
		if c.apps[k].domain != me {
			return swNoKeys
		}
		gone = []string{k}
	case c.files[k] != nil:
		if c.files[k].domain != me {
			return swNoKeys
		}
		gone = append(c.content(func(app *gpApp) bool { return app.file == k }), k)
	case k == me:
		return append([]byte(nil), nfc.SWConditions...)
	case c.domains[k] != nil:
		if c.domains[k].parent != me {
			return swNoKeys
		}
		gone = append(c.content(func(app *gpApp) bool { return app.domain == k }), k)
		for fk, lf := range c.files {
			if lf.domain == k {
				gone = append(gone, fk)
			}
		}
	default:
		return swNoKeys
	}
	if len(gone) > 1 && !related {
		return append([]byte(nil), nfc.SWConditions...)
	}
	for _, g := range gone {
		c.remove(g)
	}
	return append([]byte(nil), swDone...)
}

func (c *card) content(match func(*gpApp) bool) []string {
	var out []string
	for k, app := range c.apps {
		if match(app) {
			out = append(out, k)
		}
	}
	return out
}

func (c *card) remove(k string) {
	if app := c.apps[k]; app != nil {
		delete(c.apps, k)
		c.s.Install(app.aid, nil)
	}
	if sd := c.domains[k]; sd != nil {
		delete(c.domains, k)
		c.s.Install(sd.aid, nil)
	}
	delete(c.files, k)
}

// storeData is STORE DATA (GPCS §11.11) after INSTALL [for
// personalization]: to a supplementary security domain its key set (in
// PUT KEY's layout under this domain's Key-DEK, one block), to the ARA-M
// an update of its rules each (aram.update), to an applet whatever it
// takes.
func (d *domain) storeData(cs *cardSession, a apdu) []byte {
	c := d.c
	if cs.perso == "" {
		return append([]byte(nil), nfc.SWConditions...)
	}
	if int(a.p2) != cs.block {
		cs.perso = ""
		return swBadP1P2
	}
	cs.block++
	last := a.p1&0x80 != 0
	if cs.perso == key(ARAM) {
		if last {
			cs.perso = ""
		}
		return c.s.aram.update(a.data)
	}
	if sd := c.domains[cs.perso]; sd != nil {
		keys, err := readKeySet(a.data, d.keys.DEK)
		if err != nil || !last {
			return swBadData
		}
		sd.keys, sd.seq, sd.state = keys, 0, lcPersonalized
		cs.perso = ""
		return append([]byte(nil), nfc.SWOK...)
	}
	app := c.apps[cs.perso]
	if app == nil {
		cs.perso = ""
		return append([]byte(nil), nfc.SWConditions...)
	}
	p, ok := c.s.Applet(app.aid).(Personalizer)
	if !ok {
		return sw(0x6D, 0x00)
	}
	r := p.StoreData(a.data, last)
	if last && nfc.SWDone(nfc.SW(r)) {
		app.state = lcPersonalized
		cs.perso = ""
	}
	return r
}

// GPImage is the element's GlobalPlatform registry in its image: the
// domains with their keys and sequence counters, the load files, the
// applets the domains installed (their own state is in Image.Applets).
type GPImage struct {
	Domains   []DomainImage   `json:"domains"`
	LoadFiles []LoadFileImage `json:"load_files"`
	Apps      []GPAppImage    `json:"apps"`
}

type DomainImage struct {
	AID        string `json:"aid"`
	Parent     string `json:"parent,omitempty"`
	Privileges string `json:"privileges"`
	State      byte   `json:"state"`
	KeyVersion byte   `json:"key_version,omitempty"`
	ENC        string `json:"enc,omitempty"`
	MAC        string `json:"mac,omitempty"`
	DEK        string `json:"dek,omitempty"`
	Seq        uint32 `json:"seq"`
}

type LoadFileImage struct {
	AID    string `json:"aid"`
	Kind   string `json:"kind"`
	Domain string `json:"domain"`
}

type GPAppImage struct {
	AID        string `json:"aid"`
	LoadFile   string `json:"load_file"`
	Domain     string `json:"domain"`
	Privileges string `json:"privileges"`
	State      byte   `json:"state"`
}

func (c *card) image() *GPImage {
	c.mu.Lock()
	defer c.mu.Unlock()
	g := &GPImage{Domains: []DomainImage{}, LoadFiles: []LoadFileImage{}, Apps: []GPAppImage{}}
	for k, d := range c.domains {
		g.Domains = append(g.Domains, DomainImage{AID: k, Parent: d.parent, Privileges: key(d.privileges), State: d.state,
			KeyVersion: d.keys.Version, ENC: key(d.keys.ENC), MAC: key(d.keys.MAC), DEK: key(d.keys.DEK), Seq: d.seq})
	}
	for k, f := range c.files {
		g.LoadFiles = append(g.LoadFiles, LoadFileImage{AID: k, Kind: f.kind, Domain: f.domain})
	}
	for k, a := range c.apps {
		g.Apps = append(g.Apps, GPAppImage{AID: k, LoadFile: a.file, Domain: a.domain, Privileges: key(a.privileges), State: a.state})
	}
	sort.Slice(g.Domains, func(i, j int) bool { return g.Domains[i].AID < g.Domains[j].AID })
	sort.Slice(g.LoadFiles, func(i, j int) bool { return g.LoadFiles[i].AID < g.LoadFiles[j].AID })
	sort.Slice(g.Apps, func(i, j int) bool { return g.Apps[i].AID < g.Apps[j].AID })
	return g
}

// restore takes the registry of g: the issuer security domain's keys and
// counter, the supplementary domains (installed again), the load files
// of kinds the element's code makes or kinds restores, and the applets'
// entries. What does not read is left out with an error.
func (c *card) restore(g GPImage, kinds map[string]func(json.RawMessage) (Applet, error)) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var errs []error
	isd := key(ISDAID)
	for _, di := range g.Domains {
		aid, err := hex.DecodeString(di.AID)
		priv, perr := hex.DecodeString(di.Privileges)
		k := Keys{Version: di.KeyVersion}
		var kerr [3]error
		k.ENC, kerr[0] = hex.DecodeString(di.ENC)
		k.MAC, kerr[1] = hex.DecodeString(di.MAC)
		k.DEK, kerr[2] = hex.DecodeString(di.DEK)
		switch {
		case err != nil || perr != nil || errors.Join(kerr[:]...) != nil || !validAID(aid) || len(priv) != 3:
			errs = append(errs, fmt.Errorf("security domain %s does not read", di.AID))
			continue
		case len(k.ENC) == 0:
			k = Keys{}
		case !k.valid():
			errs = append(errs, fmt.Errorf("security domain %s: its keys do not read", di.AID))
			continue
		}
		if di.AID == isd {
			if k.valid() {
				c.domains[isd].keys = k
			}
			c.domains[isd].seq = di.Seq
			continue
		}
		if c.domains[di.Parent] == nil || c.domains[di.Parent].parent != "" {
			errs = append(errs, fmt.Errorf("security domain %s: no issuer security domain %s", di.AID, di.Parent))
			continue
		}
		sd := &domain{c: c, aid: aid, parent: di.Parent, privileges: priv, keys: k, seq: di.Seq, state: di.State}
		c.domains[di.AID] = sd
		c.s.Install(aid, sd)
	}
	for _, fi := range g.LoadFiles {
		aid, err := hex.DecodeString(fi.AID)
		if err != nil || !validAID(aid) || c.code[fi.Kind] == nil && kinds[fi.Kind] == nil || c.domains[fi.Domain] == nil {
			errs = append(errs, fmt.Errorf("load file %s does not read", fi.AID))
			continue
		}
		c.files[fi.AID] = &loadFile{aid: aid, kind: fi.Kind, domain: fi.Domain}
	}
	for _, ai := range g.Apps {
		aid, err := hex.DecodeString(ai.AID)
		priv, perr := hex.DecodeString(ai.Privileges)
		if err != nil || perr != nil || !validAID(aid) || len(priv) != 3 || c.files[ai.LoadFile] == nil || c.domains[ai.Domain] == nil {
			errs = append(errs, fmt.Errorf("applet %s's registry entry does not read", ai.AID))
			continue
		}
		c.apps[ai.AID] = &gpApp{aid: aid, privileges: priv, file: ai.LoadFile, domain: ai.Domain, state: ai.State}
	}
	return errors.Join(errs...)
}

// advance takes the sequence counters of g's domains where they are ahead
// of the element's (Refresh): another holder of the card opened sessions.
func (c *card) advance(g GPImage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, di := range g.Domains {
		if d := c.domains[di.AID]; d != nil && di.Seq > d.seq {
			d.seq = di.Seq
		}
	}
}

// prune forgets the entries of applets the element does not hold (whose
// state did not restore).
func (c *card) prune() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, app := range c.apps {
		if c.s.Applet(app.aid) == nil {
			delete(c.apps, k)
		}
	}
}
