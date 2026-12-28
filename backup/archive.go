// Package backup is the encrypted archive a Kario phone backs itself up to
// (kario-backup/1, docs/44-backup.md): one file, sealed with a key derived
// from the user's passphrase, that goes to a computer over USB or onto a
// memory card and restores onto a phone that was wiped. Inside, in order:
// the manifest (what the archive holds and leaves out), the entries
// (contacts, messages, the call log, photos, app data: named files), and an
// index with every entry's size and SHA-256. The Shell decides what goes
// in and where it goes back to; this package seals, opens and checks.
//
// The file is the header, then the payload in chunks:
//
//	header = magic "KARIOBAK" || version 1 || KDF 1 (Argon2id) || threads (1) || 0 (1)
//	         || time (4) || memory in KiB (4) || chunk (4) || salt (16) || mac (16)
//	key    = Argon2id(passphrase, salt, time, memory, threads, 32 bytes)
//	k      = HKDF-SHA256(key, no salt, info "kario-backup/1", 64 bytes)
//	mac    = HMAC-SHA256(k[32:64], the header before mac)[:16]
//	chunk i = AES-256-GCM(k[0:32], nonce = 0 (3) || i (8, big-endian) || last (1), plain, aad = header)
//
// Every chunk holds chunk bytes of the payload but the last, which holds
// fewer (none when the payload ends on a chunk's edge) and has last = 1:
// a file cut anywhere, chunks reordered, dropped or repeated do not open.
// The mac tells a wrong passphrase from a damaged file before any chunk.
// Integers are big-endian.
package backup

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"golang.org/x/crypto/argon2"
)

// Format is the archive's name and version, also HKDF's info.
const Format = "kario-backup/1"

// Magic starts every archive.
const Magic = "KARIOBAK"

const (
	version  = 1
	kdfArgon = 1

	saltSize   = 16
	macSize    = 16
	keySize    = 32
	tagSize    = 16
	nonceSize  = 12
	headerSize = len(Magic) + 4 + 12 + saltSize + macSize
)

// Params are the key derivation's cost and the chunk size.
type Params struct {
	// Time is Argon2id's passes, Memory its memory in KiB, Threads its
	// lanes.
	Time    uint32
	Memory  uint32
	Threads uint8
	// Chunk is the payload bytes a chunk holds.
	Chunk int
}

// DefaultParams: RFC 9106's second recommended Argon2id setting (64 MiB),
// about half a second on a Snapdragon 845; 64 KiB chunks.
var DefaultParams = Params{Time: 3, Memory: 64 << 10, Threads: 4, Chunk: 64 << 10}

// limits bound what a header may ask of the phone: an archive is a file
// from a computer or a card.
type limits struct {
	maxTime   uint32
	maxMemory uint32
	minChunk  int
	maxChunk  int
}

var defaultLimits = limits{maxTime: 16, maxMemory: 256 << 10, minChunk: 4 << 10, maxChunk: 4 << 20}

var (
	// ErrNotBackup: the file is not a Kario backup.
	ErrNotBackup = errors.New("not a Kario backup")
	// ErrVersion: a later format, or a key derivation this one does not know.
	ErrVersion = errors.New("the backup is of a later version")
	// ErrPassphrase: the passphrase is not the backup's (or its header was
	// changed).
	ErrPassphrase = errors.New("wrong passphrase")
	// ErrDamaged: part of the file is missing or changed.
	ErrDamaged = errors.New("the backup is damaged")
)

func (p Params) check(l limits) error {
	if p.Time < 1 || p.Time > l.maxTime || p.Threads < 1 || p.Threads > 16 ||
		p.Memory < 8*uint32(p.Threads) || p.Memory > l.maxMemory || p.Chunk < l.minChunk || p.Chunk > l.maxChunk {
		return fmt.Errorf("%w: key derivation %d/%d KiB/%d, chunk %d", ErrNotBackup, p.Time, p.Memory, p.Threads, p.Chunk)
	}
	return nil
}

// keys are the payload's AES-256-GCM key and the header's HMAC key.
type keys struct{ enc, mac []byte }

func deriveKeys(pass string, salt []byte, p Params) keys {
	key := argon2.IDKey([]byte(pass), salt, p.Time, p.Memory, p.Threads, keySize)
	k, err := hkdf.Key(sha256.New, key, nil, Format, 2*keySize)
	if err != nil {
		panic(err)
	}
	return keys{enc: k[:keySize], mac: k[keySize:]}
}

func headerMAC(k keys, head []byte) []byte {
	m := hmac.New(sha256.New, k.mac)
	m.Write(head)
	return m.Sum(nil)[:macSize]
}

// randRead gives the salt (tests fix it).
var randRead = rand.Read

// newHeader is a header with a new salt, and its keys.
func newHeader(pass string, p Params) ([]byte, keys, error) {
	h := make([]byte, headerSize)
	n := copy(h, Magic)
	h[n], h[n+1], h[n+2] = version, kdfArgon, p.Threads
	binary.BigEndian.PutUint32(h[n+4:], p.Time)
	binary.BigEndian.PutUint32(h[n+8:], p.Memory)
	binary.BigEndian.PutUint32(h[n+12:], uint32(p.Chunk))
	salt := h[n+16 : n+16+saltSize]
	if _, err := randRead(salt); err != nil {
		return nil, keys{}, err
	}
	k := deriveKeys(pass, salt, p)
	copy(h[headerSize-macSize:], headerMAC(k, h[:headerSize-macSize]))
	return h, k, nil
}

// parseHeader reads a header and checks what it asks of the phone,
// without deriving a key.
func parseHeader(r io.Reader, l limits) ([]byte, Params, error) {
	h := make([]byte, headerSize)
	if _, err := io.ReadFull(r, h[:len(Magic)]); err != nil || string(h[:len(Magic)]) != Magic {
		return nil, Params{}, readErr(err, ErrNotBackup)
	}
	if _, err := io.ReadFull(r, h[len(Magic):]); err != nil {
		return nil, Params{}, readErr(err, ErrDamaged)
	}
	n := len(Magic)
	if h[n] != version || h[n+1] != kdfArgon {
		return nil, Params{}, ErrVersion
	}
	p := Params{Threads: h[n+2], Time: binary.BigEndian.Uint32(h[n+4:]), Memory: binary.BigEndian.Uint32(h[n+8:]),
		Chunk: int(binary.BigEndian.Uint32(h[n+12:]))}
	if h[n+3] != 0 {
		return nil, Params{}, ErrNotBackup
	}
	if err := p.check(l); err != nil {
		return nil, Params{}, err
	}
	return h, p, nil
}

// CheckHeader reads an archive's header, and no more, as Open would read
// it, without the passphrase: ErrNotBackup, ErrVersion or ErrDamaged
// (cut short) for a file no passphrase opens.
func CheckHeader(r io.Reader) error {
	_, _, err := parseHeader(r, defaultLimits)
	return err
}

// readHeader reads a header and derives its keys from pass.
func readHeader(r io.Reader, pass string, l limits) ([]byte, keys, Params, error) {
	h, p, err := parseHeader(r, l)
	if err != nil {
		return nil, keys{}, Params{}, err
	}
	n := len(Magic)
	k := deriveKeys(pass, h[n+16:n+16+saltSize], p)
	if !hmac.Equal(headerMAC(k, h[:headerSize-macSize]), h[headerSize-macSize:]) {
		return nil, keys{}, Params{}, ErrPassphrase
	}
	return h, k, p, nil
}

// readErr is a read's error: an end of file where more was due is want,
// anything else (an I/O error) itself.
func readErr(err, want error) error {
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return want
	}
	return err
}

func newAEAD(key []byte) cipher.AEAD {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return g
}

func chunkNonce(i uint64, last bool) []byte {
	var nonce [nonceSize]byte
	binary.BigEndian.PutUint64(nonce[3:11], i)
	if last {
		nonce[11] = 1
	}
	return nonce[:]
}

// sealer writes the payload as chunks.
type sealer struct {
	w       io.Writer
	aead    cipher.AEAD
	aad     []byte
	buf     []byte
	out     []byte
	i       uint64
	written int64
	err     error
}

func newSealer(w io.Writer, head []byte, k keys, chunk int) *sealer {
	return &sealer{w: w, aead: newAEAD(k.enc), aad: head, buf: make([]byte, 0, chunk), out: make([]byte, 0, chunk+tagSize)}
}

func (s *sealer) Write(p []byte) (int, error) {
	n := 0
	for len(p) > 0 && s.err == nil {
		k := copy(s.buf[len(s.buf):cap(s.buf)], p)
		s.buf, p, n = s.buf[:len(s.buf)+k], p[k:], n+k
		// A full chunk is never the last: one that ends on the edge is
		// followed by an empty last chunk.
		if len(s.buf) == cap(s.buf) {
			s.flush(false)
		}
	}
	return n, s.err
}

func (s *sealer) flush(last bool) {
	s.out = s.aead.Seal(s.out[:0], chunkNonce(s.i, last), s.buf, s.aad)
	s.i++
	s.buf = s.buf[:0]
	var n int
	n, s.err = s.w.Write(s.out)
	s.written += int64(n)
}

// Close seals the last chunk.
func (s *sealer) Close() error {
	if s.err == nil {
		s.flush(true)
	}
	if s.err == nil {
		s.err = errClosed
		return nil
	}
	return s.err
}

var errClosed = errors.New("backup: the archive is closed")

// opener reads the payload back, chunk by chunk.
type opener struct {
	r     io.Reader
	aead  cipher.AEAD
	aad   []byte
	ct    []byte
	plain []byte
	i     uint64
	read  int64
	last  bool
	err   error
}

func newOpener(r io.Reader, head []byte, k keys, chunk int) *opener {
	return &opener{r: r, aead: newAEAD(k.enc), aad: head, ct: make([]byte, chunk+tagSize)}
}

func (o *opener) Read(p []byte) (int, error) {
	for len(o.plain) == 0 {
		switch {
		case o.err != nil:
			return 0, o.err
		case o.last:
			return 0, io.EOF
		}
		o.next()
	}
	n := copy(p, o.plain)
	o.plain = o.plain[n:]
	return n, nil
}

func (o *opener) next() {
	n, err := io.ReadFull(o.r, o.ct)
	o.read += int64(n)
	switch {
	case err == nil:
	case errors.Is(err, io.ErrUnexpectedEOF):
		o.last = true
	default:
		// Nothing after a full chunk: the last one is missing.
		o.err = readErr(err, ErrDamaged)
		return
	}
	plain, err := o.aead.Open(o.ct[:0], chunkNonce(o.i, o.last), o.ct[:n], o.aad)
	if err != nil {
		o.err = ErrDamaged
		return
	}
	o.i++
	o.plain = plain
}

// drained reads what is left; anything but an end that opens is damage.
func (o *opener) drained() error {
	n, err := io.Copy(io.Discard, o)
	if err == nil && (n != 0 || !o.last) {
		err = ErrDamaged
	}
	return err
}
