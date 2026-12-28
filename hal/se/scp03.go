package se

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
)

// Secure Channel Protocol '03' (GlobalPlatform Card Specification v2.3,
// Amendment D v1.1.2) in its S8 mode: static AES keys, session keys
// derived per session from both challenges, 8-byte challenges,
// cryptograms and MACs, commands MACed in a chain and their data
// encrypted, answers MACed and their data encrypted. Both ends are here:
// a security domain's (gp.go) and the off-card entity's (Host, the TSM's).

// Security levels: EXTERNAL AUTHENTICATE's P1 (Amendment D Table 7-6).
const (
	LevelCMAC = 0x01
	LevelCDEC = 0x02
	LevelRMAC = 0x10
	LevelRENC = 0x20
)

// scpI is the "i" parameter the element's domains announce (Amendment D
// Table 5-1): S8 mode, pseudo-random card challenge, R-MAC and
// R-ENCRYPTION supported.
const scpI = 0x70

// Derivation constants (Amendment D Table 4-1).
const (
	dCardCryptogram = 0x00
	dHostCryptogram = 0x01
	dCardChallenge  = 0x02
	dSENC           = 0x04
	dSMAC           = 0x06
	dSRMAC          = 0x07
)

// Keys is a security domain's static SCP03 key set: three AES keys of
// one length.
type Keys struct {
	Version       byte
	ENC, MAC, DEK []byte
}

func (k Keys) valid() bool {
	n := len(k.ENC)
	return (n == 16 || n == 24 || n == 32) && len(k.MAC) == n && len(k.DEK) == n
}

var (
	ErrSecurity  = errors.New("secure messaging: a MAC or a cryptogram does not match")
	errBadAPDU   = errors.New("not a short command APDU")
	errTooLong   = errors.New("the command is too long for a short APDU with its MAC")
	errBadAnswer = errors.New("not an SCP03 answer to INITIALIZE UPDATE")
)

func block(key []byte) cipher.Block {
	b, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	return b
}

// cmac is AES-CMAC (NIST SP 800-38B; RFC 4493).
func cmac(key, msg []byte) []byte {
	b := block(key)
	var k1, k2 [16]byte
	l := make([]byte, 16)
	b.Encrypt(l, l)
	double(k1[:], l)
	double(k2[:], k1[:])
	n := (len(msg) + 15) / 16
	last := make([]byte, 16)
	if n > 0 && len(msg)%16 == 0 {
		copy(last, msg[(n-1)*16:])
		xor(last, k1[:])
	} else {
		if n == 0 {
			n = 1
		}
		rest := msg[(n-1)*16:]
		copy(last, rest)
		last[len(rest)] = 0x80
		xor(last, k2[:])
	}
	x := make([]byte, 16)
	for i := 0; i < n-1; i++ {
		xor(x, msg[i*16:(i+1)*16])
		b.Encrypt(x, x)
	}
	xor(x, last)
	b.Encrypt(x, x)
	return x
}

// double is SP 800-38B's subkey step: src shifted left by one bit, the
// carry folded back with R128 (0x87).
func double(dst, src []byte) {
	var c byte
	for i := 15; i >= 0; i-- {
		dst[i] = src[i]<<1 | c
		c = src[i] >> 7
	}
	if c != 0 {
		dst[15] ^= 0x87
	}
}

func xor(dst, src []byte) {
	for i := range dst {
		dst[i] ^= src[i]
	}
}

// kdf is NIST SP 800-108's KDF in counter mode with CMAC as its PRF and
// a one-byte counter between the fixed input data's two parts.
func kdf(key, before, after []byte, bits int) []byte {
	var out []byte
	for i := 1; len(out)*8 < bits; i++ {
		in := append(append(append([]byte(nil), before...), byte(i)), after...)
		out = append(out, cmac(key, in)...)
	}
	return out[:(bits+7)/8]
}

// derive is Amendment D §4.1.5's data derivation: a 12-byte label (11
// zero bytes and the constant), a zero separator, L, the counter, then
// the context.
func derive(key []byte, constant byte, context []byte, bits int) []byte {
	label := make([]byte, 15)
	label[11] = constant
	binary.BigEndian.PutUint16(label[13:], uint16(bits))
	return kdf(key, label, context, bits)
}

// pad is GlobalPlatform's AES padding: '80' then zeros to a whole block.
func pad(data []byte) []byte {
	out := append(append([]byte(nil), data...), 0x80)
	for len(out)%16 != 0 {
		out = append(out, 0)
	}
	return out
}

func unpad(data []byte) ([]byte, error) {
	for i := len(data) - 1; i >= 0 && i >= len(data)-16; i-- {
		switch data[i] {
		case 0x80:
			return data[:i], nil
		case 0:
		default:
			return nil, ErrSecurity
		}
	}
	return nil, ErrSecurity
}

func cbc(key, iv, data []byte, encrypt bool) []byte {
	out := make([]byte, len(data))
	if encrypt {
		cipher.NewCBCEncrypter(block(key), iv).CryptBlocks(out, data)
	} else {
		cipher.NewCBCDecrypter(block(key), iv).CryptBlocks(out, data)
	}
	return out
}

// kcv is an AES key's check value: the first 3 bytes of a block of '01'
// encrypted with it.
func kcv(key []byte) []byte {
	b := make([]byte, 16)
	for i := range b {
		b[i] = 0x01
	}
	block(key).Encrypt(b, b)
	return b[:3]
}

// apdu is a short command APDU's parts.
type apdu struct {
	cla, ins, p1, p2 byte
	data             []byte
	le               []byte
}

func parseAPDU(cmd []byte) (apdu, error) {
	if len(cmd) < 4 {
		return apdu{}, errBadAPDU
	}
	a := apdu{cla: cmd[0], ins: cmd[1], p1: cmd[2], p2: cmd[3]}
	body := cmd[4:]
	switch {
	case len(body) == 0:
	case len(body) == 1:
		a.le = []byte{body[0]}
	case body[0] != 0 && len(body) == 1+int(body[0]):
		a.data = append([]byte(nil), body[1:]...)
	case body[0] != 0 && len(body) == 2+int(body[0]):
		a.data = append([]byte(nil), body[1:len(body)-1]...)
		a.le = []byte{body[len(body)-1]}
	default:
		return apdu{}, errBadAPDU
	}
	return a, nil
}

func (a apdu) bytes() []byte {
	out := []byte{a.cla, a.ins, a.p1, a.p2}
	if len(a.data) > 0 {
		out = append(append(out, byte(len(a.data))), a.data...)
	}
	return append(out, a.le...)
}

// smCLA is class byte cla as the C-MAC covers it (Amendment D §6.2.4):
// logical channel 0 in the first interindustry form, GlobalPlatform's
// proprietary secure messaging indicated.
func smCLA(cla byte) byte { return cla&0x90 | 0x04 }

// secured: class byte cla indicates secure messaging, in either form.
func secured(cla byte) bool {
	if cla&0x40 != 0 {
		return cla&0x20 != 0
	}
	return cla&0x0C != 0
}

func plainCLA(cla byte) byte {
	if cla&0x40 != 0 {
		return cla &^ 0x20
	}
	return cla &^ 0x0C
}

// swOK: a status word after which an answer carries data and an R-MAC
// ('9000' and the warnings '62xx', '63xx'; Amendment D §6.2.5).
func swOK(sw []byte) bool {
	return sw[0] == 0x90 && sw[1] == 0 || sw[0] == 0x62 || sw[0] == 0x63
}

// session is one end's state of a secure channel session.
type session struct {
	enc, mac, rmac []byte
	host, card     []byte
	// chain is the MAC chaining value, the last command's full C-MAC;
	// counter the encryption counter, the commands since EXTERNAL
	// AUTHENTICATE.
	chain   []byte
	counter uint32
	level   byte
}

func newSession(k Keys, host, card []byte) *session {
	ctx := append(append([]byte(nil), host...), card...)
	bits := len(k.ENC) * 8
	return &session{
		enc: derive(k.ENC, dSENC, ctx, bits), mac: derive(k.MAC, dSMAC, ctx, bits), rmac: derive(k.MAC, dSRMAC, ctx, bits),
		host: host, card: card, chain: make([]byte, 16),
	}
}

func (s *session) cryptogram(constant byte) []byte {
	return derive(s.mac, constant, append(append([]byte(nil), s.host...), s.card...), 64)
}

// icv is the counter's block encrypted with S-ENC: the commands' ICV, and
// with its first byte '80' the answers' (Amendment D §6.2.6, §6.2.7).
func (s *session) icv(counter uint32, answer bool) []byte {
	b := make([]byte, 16)
	binary.BigEndian.PutUint32(b[12:], counter)
	if answer {
		b[0] = 0x80
	}
	block(s.enc).Encrypt(b, b)
	return b
}

// macOf is the C-MAC of command a, whose data is already encrypted, after
// the chaining value.
func (s *session) macOf(a apdu, data []byte) []byte {
	in := append(append([]byte(nil), s.chain...), smCLA(a.cla), a.ins, a.p1, a.p2, byte(len(data)+8))
	return cmac(s.mac, append(in, data...))
}

func (s *session) rmacOf(data, sw []byte) []byte {
	in := append(append(append([]byte(nil), s.chain...), data...), sw...)
	return cmac(s.rmac, in)[:8]
}

// unwrap is the card's check of a command (C-MAC, then its data
// decrypted), returning it as without secure messaging.
func (s *session) unwrap(cmd []byte) ([]byte, error) {
	a, err := parseAPDU(cmd)
	if err != nil {
		return nil, err
	}
	if !secured(a.cla) || len(a.data) < 8 {
		return nil, ErrSecurity
	}
	data, mac := a.data[:len(a.data)-8], a.data[len(a.data)-8:]
	m := s.macOf(a, data)
	if subtle.ConstantTimeCompare(m[:8], mac) != 1 {
		return nil, ErrSecurity
	}
	s.chain = m
	s.counter++
	if s.level&LevelCDEC != 0 && len(data) > 0 {
		if len(data)%16 != 0 {
			return nil, ErrSecurity
		}
		if data, err = unpad(cbc(s.enc, s.icv(s.counter, false), data, false)); err != nil {
			return nil, err
		}
	}
	a.cla, a.data = plainCLA(a.cla), data
	return a.bytes(), nil
}

// wrapAnswer is the card's answer r (data and status word) with the
// session's response security: no data and no R-MAC after an error.
func (s *session) wrapAnswer(r []byte) []byte {
	data, sw := r[:len(r)-2], r[len(r)-2:]
	switch {
	case !swOK(sw):
		return append([]byte(nil), sw...)
	case s.level&LevelRMAC == 0:
		return r
	}
	if s.level&LevelRENC != 0 && len(data) > 0 {
		data = cbc(s.enc, s.icv(s.counter, true), pad(data), true)
	}
	return append(append(append([]byte(nil), data...), s.rmacOf(data, sw)...), sw...)
}

// Host is the off-card end of an SCP03 session with a security domain
// (a TSM's): it opens the session, wraps its commands and checks the
// answers. It may wrap several commands before their answers come back;
// the answers are checked in the commands' order.
type Host struct {
	keys    Keys
	s       *session
	pending []pending
}

type pending struct {
	chain   []byte
	counter uint32
}

// NewHost starts a session with keys and host challenge (8 bytes): its
// INITIALIZE UPDATE command.
func NewHost(keys Keys, challenge []byte) (*Host, []byte, error) {
	if !keys.valid() || len(challenge) != 8 {
		return nil, nil, errors.New("SCP03 wants a key set of AES keys and an 8-byte host challenge")
	}
	h := &Host{keys: keys, s: &session{host: append([]byte(nil), challenge...)}}
	return h, append(append([]byte{0x80, 0x50, keys.Version, 0x00, 0x08}, challenge...), 0x00), nil
}

// Authenticate checks the card's answer to INITIALIZE UPDATE from the
// security domain aid (its key information, its pseudo-random challenge
// against its sequence counter, its cryptogram) and returns the EXTERNAL
// AUTHENTICATE command asking for level. The key diversification data
// is the caller's to check.
func (h *Host) Authenticate(answer, aid []byte, level byte) ([]byte, error) {
	if len(answer) < 2 || answer[len(answer)-2] != 0x90 || answer[len(answer)-1] != 0 {
		return nil, fmt.Errorf("INITIALIZE UPDATE: % X", answer)
	}
	r := answer[:len(answer)-2]
	if len(r) < 13 || r[11] != 0x03 {
		return nil, errBadAnswer
	}
	i, pseudo := r[12], r[12]&0x10 != 0
	switch {
	case i&^0x70 != 0 || i&0x60 == 0x40:
		return nil, fmt.Errorf("SCP03 with i=%02X", i)
	case pseudo && len(r) != 32 || !pseudo && len(r) != 29:
		return nil, errBadAnswer
	case level&LevelRMAC != 0 && i&0x20 == 0, level&LevelRENC != 0 && i&0x40 == 0:
		return nil, fmt.Errorf("the card's SCP03 (i=%02X) cannot give security level %02X", i, level)
	case r[10] != h.keys.Version && h.keys.Version != 0:
		return nil, fmt.Errorf("the card answered with key version %02X", r[10])
	}
	card := append([]byte(nil), r[13:21]...)
	if pseudo && subtle.ConstantTimeCompare(derive(h.keys.ENC, dCardChallenge, append(append([]byte(nil), r[29:32]...), aid...), 64), card) != 1 {
		return nil, ErrSecurity
	}
	s := newSession(h.keys, h.s.host, card)
	if subtle.ConstantTimeCompare(s.cryptogram(dCardCryptogram), r[21:29]) != 1 {
		return nil, ErrSecurity
	}
	a := apdu{cla: 0x84, ins: 0x82, p1: level, p2: 0x00}
	hc := s.cryptogram(dHostCryptogram)
	m := s.macOf(a, hc)
	s.chain, s.level = m, level
	h.s = s
	a.data = append(hc, m[:8]...)
	return a.bytes(), nil
}

// Wrap is cmd (CLA on the basic channel; the system puts the channel in)
// with the session's command security.
func (h *Host) Wrap(cmd []byte) ([]byte, error) {
	s := h.s
	if s.mac == nil {
		return nil, errors.New("the session is not authenticated")
	}
	a, err := parseAPDU(cmd)
	if err != nil {
		return nil, err
	}
	s.counter++
	if s.level&LevelCDEC != 0 && len(a.data) > 0 {
		a.data = cbc(s.enc, s.icv(s.counter, false), pad(a.data), true)
	}
	if s.level&LevelCMAC != 0 {
		if len(a.data)+8 > 255 {
			return nil, errTooLong
		}
		m := s.macOf(a, a.data)
		s.chain = m
		a.cla, a.data = smCLA(a.cla), append(a.data, m[:8]...)
	}
	h.pending = append(h.pending, pending{chain: s.chain, counter: s.counter})
	return a.bytes(), nil
}

// Unwrap checks the answer to the oldest command wrapped and not yet
// answered (its R-MAC, then its data decrypted) and returns it in clear.
// An error status word comes alone, unprotected.
func (h *Host) Unwrap(answer []byte) ([]byte, error) {
	if len(h.pending) == 0 || len(answer) < 2 {
		return nil, errors.New("an answer to no command")
	}
	p := h.pending[0]
	h.pending = h.pending[1:]
	s := *h.s
	s.chain, s.counter = p.chain, p.counter
	sw := answer[len(answer)-2:]
	switch {
	case !swOK(sw):
		if len(answer) != 2 {
			return nil, ErrSecurity
		}
		return answer, nil
	case s.level&LevelRMAC == 0:
		return answer, nil
	case len(answer) < 10:
		return nil, ErrSecurity
	}
	data, mac := answer[:len(answer)-10], answer[len(answer)-10:len(answer)-2]
	if subtle.ConstantTimeCompare(s.rmacOf(data, sw), mac) != 1 {
		return nil, ErrSecurity
	}
	if s.level&LevelRENC != 0 && len(data) > 0 {
		if len(data)%16 != 0 {
			return nil, ErrSecurity
		}
		var err error
		if data, err = unpad(cbc(s.enc, s.icv(s.counter, true), data, false)); err != nil {
			return nil, err
		}
	}
	return append(append([]byte(nil), data...), sw...), nil
}

// KeySetData is key set k in PUT KEY's data layout (GlobalPlatform Card
// Specification v2.3 §11.8.2.3) for AES keys of 16 or 32 bytes (24-byte
// keys would need padding before their encryption): the key version, then
// Key-ENC, Key-MAC and Key-DEK, each '88', its length, the key's length,
// the key encrypted under dek (AES-CBC, zero ICV; Amendment D §6.2.8),
// '03' and its check value.
func KeySetData(k Keys, dek []byte) []byte {
	out := []byte{k.Version}
	for _, key := range [][]byte{k.ENC, k.MAC, k.DEK} {
		out = append(out, 0x88, byte(1+len(key)), byte(len(key)))
		out = append(out, cbc(dek, make([]byte, 16), key, true)...)
		out = append(append(out, 0x03), kcv(key)...)
	}
	return out
}

// readKeySet is KeySetData read back with dek; every key's check value
// must match.
func readKeySet(data, dek []byte) (Keys, error) {
	bad := errors.New("not an AES key set in PUT KEY's layout")
	if len(data) < 1 {
		return Keys{}, bad
	}
	k := Keys{Version: data[0]}
	rest := data[1:]
	var keys [][]byte
	for range 3 {
		if len(rest) < 3 || rest[0] != 0x88 || int(rest[1]) != 1+int(rest[2]) || len(rest) < 3+int(rest[2])+4 {
			return Keys{}, bad
		}
		n := int(rest[2])
		if n != 16 && n != 32 || rest[3+n] != 0x03 {
			return Keys{}, bad
		}
		key := cbc(dek, make([]byte, 16), rest[3:3+n], false)
		if subtle.ConstantTimeCompare(kcv(key), rest[4+n:7+n]) != 1 {
			return Keys{}, ErrSecurity
		}
		keys = append(keys, key)
		rest = rest[7+n:]
	}
	if len(rest) != 0 {
		return Keys{}, bad
	}
	k.ENC, k.MAC, k.DEK = keys[0], keys[1], keys[2]
	if !k.valid() {
		return Keys{}, bad
	}
	return k, nil
}
