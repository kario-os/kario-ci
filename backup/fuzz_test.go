package backup

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

// FuzzOpen is an archive from a computer or a card, as a whole file
// (cheap key derivations only) and as a payload sealed with the right key
// (what is inside is hostile too). It opens or is refused with one of the
// package's errors, never panics, reads no entry with a bad name or past
// its size, and an archive that verifies lists in its index what was read.
func FuzzOpen(f *testing.F) {
	m, files := sample()
	f.Add(write(f, m, files[:3], fast), false)
	a := reg("contacts/1.vcf", "BEGIN:VCARD")
	f.Add(tarOf(man, a, ixOf(a)), true)
	f.Add(tarOf(man, reg("../x", "y"), ixOf()), true)
	f.Fuzz(fuzzOne)
}

var fuzzHead, fuzzKeys, _ = newHeader(pass, fast)

var fuzzLimits = limits{maxTime: 2, maxMemory: 64, minChunk: 16, maxChunk: 64 << 10}

func fuzzOne(t *testing.T, data []byte, sealed bool) {
	src := data
	if sealed {
		var b bytes.Buffer
		b.Write(fuzzHead)
		s := newSealer(&b, fuzzHead, fuzzKeys, fast.Chunk)
		s.Write(data)
		s.Close()
		src = b.Bytes()
	}
	r, err := open(bytes.NewReader(src), pass, fuzzLimits)
	if err != nil {
		if !errors.Is(err, ErrNotBackup) && !errors.Is(err, ErrDamaged) && !errors.Is(err, ErrPassphrase) && !errors.Is(err, ErrVersion) {
			t.Fatalf("open: %v", err)
		}
		return
	}
	var names []string
	for {
		e, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			if !errors.Is(err, ErrDamaged) {
				t.Fatalf("next: %v", err)
			}
			return
		}
		if !ValidName(e.Name) || e.Name == ManifestName || e.Name == IndexName {
			t.Fatalf("entry %q", e.Name)
		}
		n, err := io.Copy(io.Discard, r)
		if n > e.Size || err != nil && !errors.Is(err, ErrDamaged) {
			t.Fatalf("%q: %d of %d bytes, %v", e.Name, n, e.Size, err)
		}
		names = append(names, e.Name)
	}
	ix := r.Index()
	if len(ix) != len(names) {
		t.Fatalf("index %d, read %d", len(ix), len(names))
	}
	for i, e := range ix {
		if e.Name != names[i] {
			t.Fatalf("index %q, read %q", e.Name, names[i])
		}
	}
}
