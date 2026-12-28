package backup

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

var update = flag.Bool("update", false, "rewrite testdata/v1.kbak")

// fast: cheap key derivation and small chunks, so a test makes many.
var fast = Params{Time: 1, Memory: 8, Threads: 1, Chunk: 4 << 10}

const pass = "correct horse battery staple"

var at = time.Unix(1764500000, 0)

type file struct {
	name string
	data []byte
}

func sample() (Manifest, []file) {
	big := bytes.Repeat([]byte("0123456789abcdef"), 3*fast.Chunk/16+7)
	m := Manifest{Created: at.Unix(), Device: "Kario N1", System: "0.13",
		Kinds:   []KindCount{{Kind: KindContacts, Count: 2, Bytes: 60}, {Kind: KindPhotos, Count: 2, Bytes: int64(len(big)) + 4}},
		Apps:    []AppData{{ID: "com.example.notes", Name: "Notes", Version: "1.2", Files: 1, Bytes: 0}},
		LeftOut: []string{"accounts", "lock"}}
	return m, []file{
		{"contacts/1.vcf", []byte("BEGIN:VCARD\r\nVERSION:3.0\r\nFN:A\r\nTEL:10086\r\nEND:VCARD\r\n")},
		{"photos/" + strings.Repeat("\u7167\u7247", 40) + ".jpg", big},
		{"photos/b.png", []byte("\x89PNG")},
		{"apps/com.example.notes/empty", nil},
		{"files/chunk.bin", bytes.Repeat([]byte{7}, fast.Chunk)},
	}
}

func write(t testing.TB, m Manifest, files []file, p Params) []byte {
	t.Helper()
	var b bytes.Buffer
	w, err := Create(&b, pass, m, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if err := w.Add(f.name, int64(len(f.data)), at, bytes.NewReader(f.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if w.Written() != int64(b.Len()) {
		t.Fatalf("Written %d, the archive is %d bytes", w.Written(), b.Len())
	}
	return b.Bytes()
}

func readAll(t testing.TB, raw []byte, pw string) (Manifest, []file, []IndexEntry, error) {
	t.Helper()
	r, err := Open(bytes.NewReader(raw), pw)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	var got []file
	for {
		e, err := r.Next()
		if err == io.EOF {
			return r.Manifest(), got, r.Index(), nil
		}
		if err != nil {
			return r.Manifest(), got, nil, err
		}
		if !e.ModTime.Equal(at) {
			t.Errorf("%s: time %v", e.Name, e.ModTime)
		}
		data, err := io.ReadAll(r)
		if err != nil {
			return r.Manifest(), got, nil, err
		}
		if int64(len(data)) != e.Size {
			t.Fatalf("%s: %d bytes, said %d", e.Name, len(data), e.Size)
		}
		got = append(got, file{e.Name, data})
	}
}

func TestRoundTrip(t *testing.T) {
	m, files := sample()
	raw := write(t, m, files, fast)
	gm, got, ix, err := readAll(t, raw, pass)
	if err != nil {
		t.Fatal(err)
	}
	m.Format = Format
	if fmt.Sprint(gm) != fmt.Sprint(m) {
		t.Errorf("manifest\n%+v\nwant\n%+v", gm, m)
	}
	if gm.Count(KindPhotos).Count != 2 || gm.Count(KindCalls).Count != 0 {
		t.Errorf("counts %+v", gm.Kinds)
	}
	for name, kind := range map[string]string{"contacts/1.vcf": KindContacts, "apps/com.example.notes/a/b": KindApps, "photos": "", ManifestName: ""} {
		if KindOf(name) != kind {
			t.Errorf("KindOf(%q) = %q", name, KindOf(name))
		}
	}
	if len(got) != len(files) || len(ix) != len(files) {
		t.Fatalf("%d entries, index %d, want %d", len(got), len(ix), len(files))
	}
	for i, f := range files {
		sum := sha256.Sum256(f.data)
		if got[i].name != f.name || !bytes.Equal(got[i].data, f.data) {
			t.Errorf("entry %d: %q, %d bytes; want %q, %d", i, got[i].name, len(got[i].data), f.name, len(f.data))
		}
		if ix[i] != (IndexEntry{f.name, int64(len(f.data)), hex.EncodeToString(sum[:])}) {
			t.Errorf("index %d: %+v", i, ix[i])
		}
	}
	if gm2, ix2, err := Verify(bytes.NewReader(raw), pass); err != nil || gm2.Device != m.Device || len(ix2) != len(files) {
		t.Errorf("Verify: %v, %d entries", err, len(ix2))
	}
}

// An entry read in part, or not at all, is still checked against the index.
func TestEntriesSkipped(t *testing.T) {
	m, files := sample()
	raw := write(t, m, files, fast)
	r, err := Open(bytes.NewReader(raw), pass)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for {
		_, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if n++; n%2 == 0 {
			io.CopyN(io.Discard, r, 3)
		}
	}
	if len(r.Index()) != len(files) || r.Consumed() != int64(len(raw)) {
		t.Errorf("index %d entries, consumed %d of %d", len(r.Index()), r.Consumed(), len(raw))
	}
	// A changed byte in an entry nobody reads still fails the archive.
	bad := slices(raw)
	bad[headerSize+fast.Chunk+tagSize+100] ^= 1
	if _, _, err := Verify(bytes.NewReader(bad), pass); !errors.Is(err, ErrDamaged) {
		t.Errorf("a changed byte: %v", err)
	}
}

func slices(b []byte) []byte { return append([]byte(nil), b...) }

// The payload's chunks: every one full but the last, which is shorter
// (empty when the payload ends on a chunk's edge).
func TestChunkEdges(t *testing.T) {
	for _, n := range []int{0, 1, fast.Chunk - 1, fast.Chunk, fast.Chunk + 1, 2 * fast.Chunk, 3*fast.Chunk - 5} {
		head, k, err := newHeader(pass, fast)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		s := newSealer(&b, head, k, fast.Chunk)
		plain := bytes.Repeat([]byte{0xa5}, n)
		// Written in odd pieces, so a chunk fills across writes.
		for p := plain; len(p) > 0; {
			k := min(len(p), 777)
			if _, err := s.Write(p[:k]); err != nil {
				t.Fatal(err)
			}
			p = p[k:]
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if want := (n/fast.Chunk+1)*tagSize + n; b.Len() != want {
			t.Errorf("%d bytes: sealed %d, want %d", n, b.Len(), want)
		}
		o := newOpener(bytes.NewReader(b.Bytes()), head, k, fast.Chunk)
		got, err := io.ReadAll(o)
		if err != nil || !bytes.Equal(got, plain) {
			t.Errorf("%d bytes: opened %d, %v", n, len(got), err)
		}
		if _, err := s.Write([]byte{1}); err == nil {
			t.Error("a write after Close")
		}
	}
}

// The last chunk says it is the last: a short chunk sealed as one in the
// middle (a writer that stopped half way) does not end the payload.
func TestLastChunkMarked(t *testing.T) {
	head, k, err := newHeader(pass, fast)
	if err != nil {
		t.Fatal(err)
	}
	aead := newAEAD(k.enc)
	full := aead.Seal(nil, chunkNonce(0, false), make([]byte, fast.Chunk), head)
	for _, last := range []bool{false, true} {
		short := aead.Seal(nil, chunkNonce(1, last), []byte("tail"), head)
		got, err := io.ReadAll(newOpener(bytes.NewReader(append(slices(full), short...)), head, k, fast.Chunk))
		if last != (err == nil) || last && len(got) != fast.Chunk+4 {
			t.Errorf("last %v: %d bytes, %v", last, len(got), err)
		}
	}
}

func TestWrongPassphrase(t *testing.T) {
	m, files := sample()
	raw := write(t, m, files, fast)
	for _, pw := range []string{"", "correct horse battery stapl", pass + " ", strings.ToUpper(pass)} {
		if _, err := Open(bytes.NewReader(raw), pw); !errors.Is(err, ErrPassphrase) {
			t.Errorf("%q: %v", pw, err)
		}
	}
	if _, err := Create(io.Discard, "", m, fast); err == nil {
		t.Error("an archive without a passphrase")
	}
}

func TestNotABackup(t *testing.T) {
	m, files := sample()
	raw := write(t, m, files, fast)
	for name, data := range map[string][]byte{
		"empty": nil, "text": []byte("BEGIN:VCARD\r\n"), "zip": []byte("PK\x03\x04 and more of a zip file"), "magic only": []byte(Magic),
	} {
		_, err := Open(bytes.NewReader(data), pass)
		want := ErrNotBackup
		if name == "magic only" {
			want = ErrDamaged
		}
		if !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", name, err, want)
		}
	}
	later := slices(raw)
	later[len(Magic)] = 2
	if _, err := Open(bytes.NewReader(later), pass); !errors.Is(err, ErrVersion) {
		t.Errorf("version 2: %v", err)
	}
	kdf := slices(raw)
	kdf[len(Magic)+1] = 2
	if _, err := Open(bytes.NewReader(kdf), pass); !errors.Is(err, ErrVersion) {
		t.Errorf("another key derivation: %v", err)
	}
}

// A header may not ask more of the phone than the limits; it is refused
// before the key derivation runs.
func TestHeaderLimits(t *testing.T) {
	m, files := sample()
	raw := write(t, m, files, fast)
	n := len(Magic)
	for name, set := range map[string]func(h []byte){
		"1 GiB":         func(h []byte) { binary.BigEndian.PutUint32(h[n+8:], 1<<20) },
		"1000 passes":   func(h []byte) { binary.BigEndian.PutUint32(h[n+4:], 1000) },
		"no passes":     func(h []byte) { binary.BigEndian.PutUint32(h[n+4:], 0) },
		"no threads":    func(h []byte) { h[n+2] = 0 },
		"64 threads":    func(h []byte) { h[n+2] = 64 },
		"tiny chunk":    func(h []byte) { binary.BigEndian.PutUint32(h[n+12:], 16) },
		"huge chunk":    func(h []byte) { binary.BigEndian.PutUint32(h[n+12:], 1<<30) },
		"reserved byte": func(h []byte) { h[n+3] = 1 },
	} {
		h := slices(raw)
		set(h)
		start := time.Now()
		_, err := Open(bytes.NewReader(h), pass)
		if !errors.Is(err, ErrNotBackup) {
			t.Errorf("%s: %v", name, err)
		}
		if d := time.Since(start); d > time.Second {
			t.Errorf("%s: refused after %v", name, d)
		}
	}
	if _, err := Create(io.Discard, pass, m, Params{Time: 1, Memory: 1 << 30, Threads: 1, Chunk: 4096}); err == nil {
		t.Error("an archive the phone could not open")
	}
}

// CheckHeader reads the header alone, without the passphrase, and refuses
// what Open refuses before the key derivation, with the same errors; a
// header whose mac no passphrase matches passes, as only the key tells.
func TestCheckHeader(t *testing.T) {
	m, files := sample()
	raw := write(t, m, files, fast)
	r := bytes.NewReader(raw)
	if err := CheckHeader(r); err != nil || r.Len() != len(raw)-headerSize {
		t.Fatalf("an archive: %v, %d bytes read", err, len(raw)-r.Len())
	}
	n := len(Magic)
	changed := func(set func(h []byte)) []byte {
		h := slices(raw)
		set(h)
		return h
	}
	for name, c := range map[string]struct {
		data []byte
		want error
	}{
		"empty":      {nil, ErrNotBackup},
		"text":       {[]byte("BEGIN:VCARD\r\nVERSION:3.0\r\n" + strings.Repeat("x", 64)), ErrNotBackup},
		"magic only": {[]byte(Magic), ErrDamaged},
		"cut header": {raw[:headerSize-1], ErrDamaged},
		"version 2":  {changed(func(h []byte) { h[n] = 2 }), ErrVersion},
		"1 GiB":      {changed(func(h []byte) { binary.BigEndian.PutUint32(h[n+8:], 1<<20) }), ErrNotBackup},
		"reserved":   {changed(func(h []byte) { h[n+3] = 1 }), ErrNotBackup},
	} {
		start := time.Now()
		if err := CheckHeader(bytes.NewReader(c.data)); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
		if _, err := Open(bytes.NewReader(c.data), pass); !errors.Is(err, c.want) {
			t.Errorf("%s: Open says %v, want %v", name, err, c.want)
		}
		if d := time.Since(start); d > time.Second {
			t.Errorf("%s: refused after %v", name, d)
		}
	}
	salt := changed(func(h []byte) { h[n+16] ^= 1 })
	if err := CheckHeader(bytes.NewReader(salt)); err != nil {
		t.Errorf("another salt: %v", err)
	}
}

// Cut anywhere, the archive does not open in full: never a short archive
// that passes.
func TestTruncated(t *testing.T) {
	m, files := sample()
	raw := write(t, m, files, fast)
	cuts := map[int]bool{}
	for i := 0; i < len(raw); i += 61 {
		cuts[i] = true
	}
	for i := headerSize; i <= len(raw); i += fast.Chunk + tagSize {
		cuts[i-1], cuts[i], cuts[i+1] = true, true, true
	}
	for cut := range cuts {
		if cut >= len(raw) || cut < 0 {
			continue
		}
		_, _, err := Verify(bytes.NewReader(raw[:cut]), pass)
		if !errors.Is(err, ErrDamaged) && !errors.Is(err, ErrNotBackup) {
			t.Errorf("cut at %d of %d: %v", cut, len(raw), err)
		}
	}
	if _, _, err := Verify(bytes.NewReader(append(slices(raw), 0)), pass); !errors.Is(err, ErrDamaged) {
		t.Errorf("a byte more: %v", err)
	}
}

// A changed byte anywhere fails: in the header as a wrong passphrase (or
// a refused header), in a chunk as damage.
func TestTampered(t *testing.T) {
	m, files := sample()
	raw := write(t, m, files, fast)
	for i := 0; i < len(raw); i += 37 {
		bad := slices(raw)
		bad[i] ^= 0x40
		_, _, err := Verify(bytes.NewReader(bad), pass)
		switch {
		case i < headerSize && (errors.Is(err, ErrPassphrase) || errors.Is(err, ErrNotBackup) || errors.Is(err, ErrVersion)):
		case i >= headerSize && errors.Is(err, ErrDamaged):
		default:
			t.Errorf("byte %d changed: %v", i, err)
		}
	}
}

func TestChunksMoved(t *testing.T) {
	m, files := sample()
	raw := write(t, m, files, fast)
	size := fast.Chunk + tagSize
	chunks := [][]byte{}
	for p := raw[headerSize:]; len(p) > 0; {
		k := min(len(p), size)
		chunks, p = append(chunks, p[:k]), p[k:]
	}
	if len(chunks) < 4 {
		t.Fatalf("%d chunks", len(chunks))
	}
	join := func(cs ...[]byte) []byte { return append(slices(raw[:headerSize]), bytes.Join(cs, nil)...) }
	last := len(chunks) - 1
	for name, a := range map[string][]byte{
		"swapped":         join(append([][]byte{chunks[1], chunks[0]}, chunks[2:]...)...),
		"dropped":         join(append([][]byte{chunks[0]}, chunks[2:]...)...),
		"repeated":        join(append([][]byte{chunks[0], chunks[0]}, chunks[1:]...)...),
		"without the end": join(chunks[:last]...),
		"end early":       join(chunks[0], chunks[last]),
	} {
		if _, _, err := Verify(bytes.NewReader(a), pass); !errors.Is(err, ErrDamaged) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Another archive's chunk (same passphrase, its own salt) does not
	// open either.
	other := write(t, m, files, fast)
	mixed := join(append([][]byte{other[headerSize : headerSize+size]}, chunks[1:]...)...)
	if _, _, err := Verify(bytes.NewReader(mixed), pass); !errors.Is(err, ErrDamaged) {
		t.Errorf("a chunk of another archive: %v", err)
	}
}

// seal is an archive whose payload is plain as given: what a writer with
// the key could make, for the checks inside the payload.
func seal(t testing.TB, plain []byte) []byte {
	t.Helper()
	head, k, err := newHeader(pass, fast)
	if err != nil {
		t.Fatal(err)
	}
	b := bytes.NewBuffer(slices(head))
	s := newSealer(b, head, k, fast.Chunk)
	s.Write(plain)
	s.Close()
	return b.Bytes()
}

type tarEntry struct {
	hdr  tar.Header
	data string
}

func tarOf(es ...tarEntry) []byte {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, e := range es {
		h := e.hdr
		if h.Typeflag == 0 {
			h.Typeflag = tar.TypeReg
		}
		h.Size, h.Mode, h.Format = int64(len(e.data)), 0o600, tar.FormatPAX
		if h.Typeflag != tar.TypeReg {
			h.Size = 0
		}
		tw.WriteHeader(&h)
		io.WriteString(tw, e.data)
	}
	tw.Close()
	return b.Bytes()
}

func reg(name, data string) tarEntry { return tarEntry{tar.Header{Name: name}, data} }

func ixOf(es ...tarEntry) tarEntry {
	var ix []string
	for _, e := range es {
		sum := sha256.Sum256([]byte(e.data))
		ix = append(ix, fmt.Sprintf(`{"name":%q,"size":%d,"sha256":"%x"}`, e.hdr.Name, len(e.data), sum))
	}
	return reg(IndexName, `{"entries":[`+strings.Join(ix, ",")+`]}`)
}

var man = reg(ManifestName, `{"format":"kario-backup/1","created":1764500000,"kinds":[]}`)

// sparseTar holds an entry of one byte that reads as 64 MiB (GNU sparse
// 0.1 in PAX records: the rest is a hole) and an index that matches. The
// tar writer leaves GNU.sparse records out, so they go in under another
// key of the same length.
func sparseTar() []byte {
	e := tarEntry{tar.Header{Name: "videos/v.webm", PAXRecords: map[string]string{
		"GNU_sparse_major": "0", "GNU_sparse_minor": "1", "GNU_sparse_realsize": fmt.Sprint(64 << 20),
		"GNU_sparse_numblocks": "1", "GNU_sparse_map": "0,1"}}, "x"}
	h := sha256.New()
	h.Write([]byte("x"))
	h.Write(make([]byte, 64<<20-1))
	ix := reg(IndexName, fmt.Sprintf(`{"entries":[{"name":"videos/v.webm","size":%d,"sha256":"%x"}]}`, 64<<20, h.Sum(nil)))
	return bytes.ReplaceAll(tarOf(man, e, ix), []byte("GNU_sparse_"), []byte("GNU.sparse."))
}

// What is inside the payload is checked as hostile too: a key does not
// make an archive the phone trusts.
func TestHostilePayload(t *testing.T) {
	a := reg("contacts/1.vcf", "BEGIN:VCARD")
	ok := tarOf(man, a, ixOf(a))
	if _, ix, err := Verify(bytes.NewReader(seal(t, ok)), pass); err != nil || len(ix) != 1 {
		t.Fatalf("the well-made one: %v, %d", err, len(ix))
	}
	for name, plain := range map[string][]byte{
		"no manifest":         tarOf(a, ixOf(a)),
		"manifest later":      tarOf(a, man, ixOf(a)),
		"another format":      tarOf(reg(ManifestName, `{"format":"kario-backup/2"}`), ixOf()),
		"manifest not json":   tarOf(reg(ManifestName, `{format`), ixOf()),
		"no index":            tarOf(man, a),
		"index short":         tarOf(man, a, ixOf()),
		"index of another":    tarOf(man, a, ixOf(reg("contacts/1.vcf", "BEGIN:VCARF"))),
		"index renames":       tarOf(man, a, ixOf(reg("calls/1.json", "BEGIN:VCARD"))),
		"after the index":     tarOf(man, a, ixOf(a), reg("photos/x.jpg", "x")),
		"twice":               tarOf(man, a, a, ixOf(a, a)),
		"a second manifest":   tarOf(man, man, ixOf(man)),
		"parent path":         tarOf(man, reg("../etc/passwd", "x"), ixOf(reg("../etc/passwd", "x"))),
		"absolute path":       tarOf(man, reg("/etc/passwd", "x"), ixOf(reg("/etc/passwd", "x"))),
		"empty segment":       tarOf(man, reg("photos//x", "x"), ixOf(reg("photos//x", "x"))),
		"backslash":           tarOf(man, reg(`photos\..\x`, "x"), ixOf(reg(`photos\..\x`, "x"))),
		"control character":   tarOf(man, reg("photos/a\nb", "x"), ixOf(reg("photos/a\nb", "x"))),
		"symlink":             tarOf(man, tarEntry{tar.Header{Name: "photos/l", Typeflag: tar.TypeSymlink, Linkname: "/etc"}, ""}, ixOf()),
		"hard link":           tarOf(man, tarEntry{tar.Header{Name: "photos/l", Typeflag: tar.TypeLink, Linkname: ManifestName}, ""}, ixOf()),
		"directory":           tarOf(man, tarEntry{tar.Header{Name: "photos/", Typeflag: tar.TypeDir}, ""}, ixOf()),
		"device":              tarOf(man, tarEntry{tar.Header{Name: "photos/d", Typeflag: tar.TypeChar}, ""}, ixOf()),
		"junk after the end":  append(tarOf(man, a, ixOf(a)), "junk"...),
		"not tar":             []byte(strings.Repeat("not a tar stream ", 100)),
		"nothing":             nil,
		"cut inside an entry": tarOf(man, a, ixOf(a))[:1536+5],
		"sparse":              sparseTar(),
	} {
		_, _, err := Verify(bytes.NewReader(seal(t, plain)), pass)
		if !errors.Is(err, ErrDamaged) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestEntryNames(t *testing.T) {
	m, _ := sample()
	w, err := Create(io.Discard, pass, m, fast)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", ManifestName, IndexName, "../x", "/x", "a//b", "a/", "./a", "a/./b", `a\b`, "a\x00b", "a\tb", "a\u0085b",
		strings.Repeat("x", 256), strings.Repeat("ab/", 400) + "c", "\xff"} {
		if err := w.Add(name, 0, at, strings.NewReader("")); err == nil {
			t.Errorf("%q added", name)
		}
	}
	for _, name := range []string{"photos/IMG 0001.jpg", "apps/com.example.notes/notes/2026-11-30.json", "files/\u7b80\u5386 (2).pdf", "files/..hidden", "a"} {
		if !ValidName(name) {
			t.Errorf("%q refused", name)
		}
	}
	if err := w.Add("a", 0, at, strings.NewReader("")); err != nil {
		t.Fatal(err)
	}
	if err := w.Add("a", 0, at, strings.NewReader("")); err == nil {
		t.Error("the same name twice")
	}
}

// A source that ends sooner than it said, or fails, fails the archive:
// nothing that reads as whole is left.
func TestShortSource(t *testing.T) {
	m, _ := sample()
	for name, src := range map[string]io.Reader{
		"short":  strings.NewReader("abc"),
		"failed": iotest.ErrReader(errors.New("disk on fire")),
	} {
		var b bytes.Buffer
		w, _ := Create(&b, pass, m, fast)
		if err := w.Add("files/x", 10, at, src); err == nil {
			t.Errorf("%s: added", name)
		}
		if err := w.Add("files/y", 1, at, strings.NewReader("y")); err == nil {
			t.Errorf("%s: added after a failure", name)
		}
		if err := w.Close(); err == nil {
			t.Errorf("%s: closed", name)
		}
		if _, _, err := Verify(bytes.NewReader(b.Bytes()), pass); err == nil {
			t.Errorf("%s: the archive verifies", name)
		}
	}
}

// Read errors of the file itself come back as they are, not as damage.
func TestReadError(t *testing.T) {
	m, files := sample()
	raw := write(t, m, files, fast)
	boom := errors.New("card removed")
	for _, at := range []int{10, headerSize + 10, len(raw) / 2} {
		r := io.MultiReader(bytes.NewReader(raw[:at]), iotest.ErrReader(boom))
		if _, _, err := Verify(r, pass); !errors.Is(err, boom) {
			t.Errorf("failing at %d: %v", at, err)
		}
	}
}

type pattern struct{ n, size int64 }

func (p *pattern) Read(b []byte) (int, error) {
	if p.n >= p.size {
		return 0, io.EOF
	}
	k := int(min(int64(len(b)), p.size-p.n))
	for i := range b[:k] {
		b[i] = byte(p.n + int64(i))
	}
	p.n += int64(k)
	return k, nil
}

// An entry streams through: writing and reading a 64 MiB one takes a few
// chunks of memory, not the entry.
func TestStreams(t *testing.T) {
	m, _ := sample()
	const size = 64 << 20
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		w, err := Create(pw, pass, m, DefaultParams)
		if err == nil {
			err = w.Add("videos/long.webm", size, at, &pattern{size: size})
		}
		if err == nil {
			err = w.Close()
		}
		pw.CloseWithError(err)
		done <- err
	}()
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	r, err := Open(pr, pass)
	if err != nil {
		t.Fatal(err)
	}
	e, err := r.Next()
	if err != nil || e.Size != size {
		t.Fatal(e, err)
	}
	h := sha256.New()
	if n, err := io.Copy(h, r); err != nil || n != size {
		t.Fatal(n, err)
	}
	if _, err := r.Next(); err != io.EOF {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	// The key derivation's 64 MiB, twice, and the chunks; not the entry
	// on top.
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 2*(64<<20)+16<<20 {
		t.Errorf("allocated %d MiB", grew>>20)
	}
	want := sha256.New()
	io.Copy(want, &pattern{size: size})
	if !bytes.Equal(h.Sum(nil), want.Sum(nil)) || r.Index()[0].SHA256 != hex.EncodeToString(want.Sum(nil)) {
		t.Error("the entry came back different")
	}
}

// testdata/v1.kbak is an archive of this version, as written: it must
// open with every later reader, and the writer must still write it byte
// for byte (the format has not moved). -update rewrites it.
func TestGolden(t *testing.T) {
	defer func(f func([]byte) (int, error)) { randRead = f }(randRead)
	randRead = func(b []byte) (int, error) {
		for i := range b {
			b[i] = byte(i * 7)
		}
		return len(b), nil
	}
	m, files := sample()
	raw := write(t, m, files, Params{Time: 1, Memory: 64, Threads: 2, Chunk: 4096})
	path := filepath.Join("testdata", "v1.kbak")
	if *update {
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, want) {
		t.Errorf("the writer's archive differs from %s (%d bytes, want %d)", path, len(raw), len(want))
	}
	gm, got, _, err := readAll(t, want, pass)
	if err != nil || gm.Device != "Kario N1" || len(got) != len(files) || !bytes.Equal(got[1].data, files[1].data) {
		t.Errorf("%s: %v, %d entries", path, err, len(got))
	}
}

func BenchmarkDefaultKey(b *testing.B) {
	salt := make([]byte, saltSize)
	for b.Loop() {
		deriveKeys(pass, salt, DefaultParams)
	}
}
