package backup

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

// The payload is a tar stream (POSIX.1-2001 with PAX records for long
// names) of regular files: ManifestName first, IndexName last.
const (
	ManifestName = "manifest.json"
	IndexName    = "index.json"
)

// The kinds of data a backup holds. Every entry but the manifest and the
// index is <kind>/<name> (KindOf).
const (
	KindContacts = "contacts" // contacts/<n>.vcf: vCard 3.0 files of at most 2 MB
	KindMessages = "messages" // messages/<n>.json: batches of messages
	KindCalls    = "calls"    // calls/<n>.json
	KindPhotos   = "photos"   // photos/<name>
	KindVideos   = "videos"   // videos/<name>
	KindFiles    = "files"    // files/<name>
	KindApps     = "apps"     // apps/<app ID>/<path in the app's storage>
)

// KindOf is the kind of an entry: its name's first segment ("" for none).
func KindOf(name string) string {
	kind, _, ok := strings.Cut(name, "/")
	if !ok {
		return ""
	}
	return kind
}

// Limits on what an archive may hold; above them it is refused as damaged.
const (
	MaxManifest = 1 << 20
	MaxIndex    = 64 << 20
	MaxEntries  = 1 << 20
	// MaxName is an entry name's bytes, maxSegment a segment's.
	MaxName    = 1024
	maxSegment = 255
)

// Manifest is the first entry: what the archive holds and what it leaves
// out, readable before the rest.
type Manifest struct {
	Format  string `json:"format"`
	Created int64  `json:"created"` // Unix seconds
	// Device is the phone's name, System its Kario version.
	Device string      `json:"device,omitempty"`
	System string      `json:"system,omitempty"`
	Kinds  []KindCount `json:"kinds"`
	Apps   []AppData   `json:"apps,omitempty"`
	// LeftOut names what a backup never holds (docs/44 §3).
	LeftOut []string `json:"left_out,omitempty"`
}

// KindCount is how many items of a kind the archive holds, and their bytes.
type KindCount struct {
	Kind  string `json:"kind"`
	Count int    `json:"count"`
	Bytes int64  `json:"bytes"`
}

// AppData is an app whose data the archive holds.
type AppData struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
	Files   int    `json:"files"`
	Bytes   int64  `json:"bytes"`
}

// Count is the archive's count of a kind.
func (m Manifest) Count(kind string) KindCount {
	for _, k := range m.Kinds {
		if k.Kind == kind {
			return k
		}
	}
	return KindCount{Kind: kind}
}

// IndexEntry is an entry as the index lists it.
type IndexEntry struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type index struct {
	Entries []IndexEntry `json:"entries"`
}

// Entry is an entry being read.
type Entry struct {
	Name    string
	Size    int64
	ModTime time.Time
}

// ValidName says whether name can be an entry's: a relative path of
// segments split by "/", none empty, "." or "..", in UTF-8 without control
// characters or a backslash, at most MaxName bytes and 255 a segment.
func ValidName(name string) bool {
	if name == "" || len(name) > MaxName || !utf8.ValidString(name) {
		return false
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || seg == "." || seg == ".." || len(seg) > maxSegment {
			return false
		}
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || r >= 0x80 && r < 0xa0 || r == '\\' {
			return false
		}
	}
	return true
}

// Writer writes an archive: Create, Add each entry, Close.
type Writer struct {
	s       *sealer
	tw      *tar.Writer
	index   []IndexEntry
	names   map[string]bool
	created time.Time
	err     error
}

var errNoPassphrase = errors.New("backup: no passphrase")

// Create starts an archive on w, its manifest first (Format filled in).
func Create(w io.Writer, pass string, m Manifest, p Params) (*Writer, error) {
	if pass == "" {
		return nil, errNoPassphrase
	}
	if err := p.check(defaultLimits); err != nil {
		return nil, err
	}
	head, k, err := newHeader(pass, p)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(head); err != nil {
		return nil, err
	}
	bw := &Writer{s: newSealer(w, head, k, p.Chunk), names: map[string]bool{ManifestName: true, IndexName: true}, created: time.Unix(m.Created, 0)}
	bw.tw = tar.NewWriter(bw.s)
	m.Format = Format
	raw, err := json.Marshal(m)
	if err == nil && len(raw) > MaxManifest {
		err = errors.New("backup: the manifest is too large")
	}
	if err == nil {
		err = bw.add(ManifestName, int64(len(raw)), bw.created, strings.NewReader(string(raw)))
	}
	if err != nil {
		return nil, err
	}
	return bw, nil
}

// Add writes an entry of size bytes read from r; r ending sooner fails
// the archive.
func (w *Writer) Add(name string, size int64, mod time.Time, r io.Reader) error {
	switch {
	case w.err != nil:
		return w.err
	case !ValidName(name) || w.names[name]:
		return fmt.Errorf("backup: %q cannot be an entry's name", name)
	case size < 0:
		return fmt.Errorf("backup: %q: size %d", name, size)
	case len(w.index) >= MaxEntries-1:
		return errors.New("backup: too many entries")
	}
	return w.add(name, size, mod, r)
}

func (w *Writer) add(name string, size int64, mod time.Time, r io.Reader) error {
	w.names[name] = true
	hdr := &tar.Header{Typeflag: tar.TypeReg, Name: name, Size: size, Mode: 0o600, ModTime: mod.Truncate(time.Second), Format: tar.FormatPAX}
	h := sha256.New()
	err := w.tw.WriteHeader(hdr)
	if err == nil {
		var n int64
		n, err = io.CopyN(io.MultiWriter(w.tw, h), r, size)
		if err != nil && n < size {
			err = fmt.Errorf("backup: %q: %d of %d bytes: %w", name, n, size, err)
		}
	}
	if err != nil {
		w.err = err
		return err
	}
	if name != ManifestName && name != IndexName {
		w.index = append(w.index, IndexEntry{Name: name, Size: size, SHA256: hex.EncodeToString(h.Sum(nil))})
	}
	return nil
}

// Written is the archive's bytes written so far.
func (w *Writer) Written() int64 { return int64(headerSize) + w.s.written }

// Close writes the index and the last chunk; w's writer stays open.
func (w *Writer) Close() error {
	if w.err != nil {
		return w.err
	}
	raw, err := json.Marshal(index{Entries: w.index})
	if err == nil && len(raw) > MaxIndex {
		err = errors.New("backup: the index is too large")
	}
	if err == nil {
		err = w.add(IndexName, int64(len(raw)), w.created, strings.NewReader(string(raw)))
	}
	if err == nil {
		err = w.tw.Close()
	}
	if err == nil {
		err = w.s.Close()
	}
	if err != nil {
		w.err = err
		return err
	}
	w.err = errClosed
	return nil
}

// Reader reads an archive: Open, then Next and Read entry by entry. Next
// gives io.EOF once the index was read and every entry matched it.
type Reader struct {
	o     *opener
	tr    *tar.Reader
	m     Manifest
	cur   *Entry
	h     hash.Hash
	got   int64
	seen  []IndexEntry
	names map[string]bool
	done  bool
	err   error
}

// Open reads an archive's header and manifest. A wrong passphrase is
// ErrPassphrase; a file that is not an archive ErrNotBackup.
func Open(r io.Reader, pass string) (*Reader, error) { return open(r, pass, defaultLimits) }

func open(r io.Reader, pass string, l limits) (*Reader, error) {
	head, k, p, err := readHeader(r, pass, l)
	if err != nil {
		return nil, err
	}
	br := &Reader{o: newOpener(r, head, k, p.Chunk), names: map[string]bool{}}
	br.tr = tar.NewReader(br.o)
	hdr, err := br.header()
	if err != nil {
		return nil, err
	}
	if hdr.Name != ManifestName || hdr.Size > MaxManifest {
		return nil, ErrDamaged
	}
	raw, err := io.ReadAll(br.tr)
	if err != nil {
		return nil, br.damage()
	}
	if json.Unmarshal(raw, &br.m) != nil || br.m.Format != Format {
		return nil, ErrDamaged
	}
	return br, nil
}

// header is the next tar header, checked.
func (r *Reader) header() (*tar.Header, error) {
	hdr, err := r.tr.Next()
	switch {
	case err != nil:
		return nil, r.damage()
	case hdr.Typeflag != tar.TypeReg || !ValidName(hdr.Name) || hdr.Size < 0 || r.names[hdr.Name]:
		return nil, ErrDamaged
	}
	// A sparse file reads as zeros for its holes: a few bytes in the
	// archive could stand for terabytes.
	for k := range hdr.PAXRecords {
		if strings.HasPrefix(k, "GNU.sparse.") {
			return nil, ErrDamaged
		}
	}
	r.names[hdr.Name] = true
	return hdr, nil
}

// damage is what an error reading the payload comes to: the file's own
// I/O error stays itself; anything else (a payload that opened but does
// not read as tar) is damage.
func (r *Reader) damage() error {
	if r.o.err != nil && !errors.Is(r.o.err, ErrDamaged) {
		return r.o.err
	}
	return ErrDamaged
}

// Manifest is what the archive says it holds.
func (r *Reader) Manifest() Manifest { return r.m }

// Index is the archive's index, once Next gave io.EOF.
func (r *Reader) Index() []IndexEntry {
	if !r.done {
		return nil
	}
	return r.seen
}

// Read reads the current entry.
func (r *Reader) Read(p []byte) (int, error) {
	if r.cur == nil {
		return 0, io.EOF
	}
	n, err := r.tr.Read(p)
	r.h.Write(p[:n])
	r.got += int64(n)
	if err != nil && err != io.EOF {
		err = r.damage()
		r.err = err
	}
	return n, err
}

// Consumed is the archive's bytes read so far.
func (r *Reader) Consumed() int64 { return int64(headerSize) + r.o.read }

// Next moves to the next entry, reading what is left of the current one.
func (r *Reader) Next() (*Entry, error) {
	if r.err != nil {
		return nil, r.err
	}
	if r.done {
		return nil, io.EOF
	}
	if r.cur != nil {
		if _, err := io.Copy(io.Discard, r); err != nil {
			return nil, r.fail(err)
		}
		if r.got != r.cur.Size {
			return nil, r.fail(ErrDamaged)
		}
		r.seen = append(r.seen, IndexEntry{Name: r.cur.Name, Size: r.cur.Size, SHA256: hex.EncodeToString(r.h.Sum(nil))})
		r.cur = nil
	}
	hdr, err := r.header()
	if err != nil {
		return nil, r.fail(err)
	}
	if hdr.Name == IndexName {
		return nil, r.fail(r.end(hdr))
	}
	if hdr.Name == ManifestName || len(r.seen) >= MaxEntries {
		return nil, r.fail(ErrDamaged)
	}
	r.cur, r.h, r.got = &Entry{Name: hdr.Name, Size: hdr.Size, ModTime: hdr.ModTime}, sha256.New(), 0
	return r.cur, nil
}

func (r *Reader) fail(err error) error {
	r.err = err
	return err
}

// end reads the index, which must list the entries read, and checks that
// nothing follows it and the last chunk is there.
func (r *Reader) end(hdr *tar.Header) error {
	if hdr.Size > MaxIndex {
		return ErrDamaged
	}
	raw, err := io.ReadAll(r.tr)
	if err != nil {
		return r.damage()
	}
	var ix index
	if json.Unmarshal(raw, &ix) != nil || len(ix.Entries) != len(r.seen) {
		return ErrDamaged
	}
	for i, e := range ix.Entries {
		if e != r.seen[i] {
			return ErrDamaged
		}
	}
	if _, err := r.tr.Next(); err != io.EOF {
		if err == nil {
			return ErrDamaged
		}
		return r.damage()
	}
	if err := r.o.drained(); err != nil {
		return err
	}
	r.done = true
	return io.EOF
}

// Verify reads a whole archive, checking every chunk and entry, and gives
// its manifest and index.
func Verify(src io.Reader, pass string) (Manifest, []IndexEntry, error) {
	r, err := Open(src, pass)
	if err != nil {
		return Manifest{}, nil, err
	}
	for {
		if _, err := r.Next(); err == io.EOF {
			return r.m, r.seen, nil
		} else if err != nil {
			return r.m, nil, err
		}
	}
}
