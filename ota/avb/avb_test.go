package avb

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/kario-os/kario/ota/verity"
)

var (
	keyOnce  sync.Once
	testKeys [2]*rsa.PrivateKey
)

// keys: Kario's AVB key and another, 2048 bits for the tests' speed.
func keys(t testing.TB) (*rsa.PrivateKey, *rsa.PrivateKey) {
	keyOnce.Do(func() {
		for i := range testKeys {
			k, err := rsa.GenerateKey(rand.Reader, 2048)
			if err != nil {
				panic(err)
			}
			testKeys[i] = k
		}
	})
	return testKeys[0], testKeys[1]
}

func encoded(t testing.TB, k *rsa.PrivateKey) []byte {
	t.Helper()
	b, err := EncodePublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func pad8(b []byte) []byte  { return append(b, make([]byte, (8-len(b)%8)%8)...) }
func pad64(b []byte) []byte { return append(b, make([]byte, (64-len(b)%64)%64)...) }

func descriptor(tag uint64, fixed []byte, tail ...[]byte) []byte {
	body := append([]byte(nil), fixed...)
	for _, b := range tail {
		body = append(body, b...)
	}
	body = pad8(body)
	out := binary.BigEndian.AppendUint64(nil, tag)
	out = binary.BigEndian.AppendUint64(out, uint64(len(body)))
	return append(out, body...)
}

func algName(s string) []byte {
	b := make([]byte, 32)
	copy(b, s)
	return b
}

// hashtree is a hashtree descriptor as avbtool writes one.
type hashtree struct {
	name                       string
	version                    uint32
	imageSize, treeOff, treeSz uint64
	dataBlock, hashBlock, fec  uint32
	alg                        string
	salt, root                 []byte
}

func (h hashtree) bytes() []byte {
	f := binary.BigEndian.AppendUint32(nil, h.version)
	f = binary.BigEndian.AppendUint64(f, h.imageSize)
	f = binary.BigEndian.AppendUint64(f, h.treeOff)
	f = binary.BigEndian.AppendUint64(f, h.treeSz)
	f = binary.BigEndian.AppendUint32(f, h.dataBlock)
	f = binary.BigEndian.AppendUint32(f, h.hashBlock)
	f = binary.BigEndian.AppendUint32(f, h.fec)
	f = binary.BigEndian.AppendUint64(f, 0)
	f = binary.BigEndian.AppendUint64(f, 0)
	f = append(f, algName(h.alg)...)
	f = binary.BigEndian.AppendUint32(f, uint32(len(h.name)))
	f = binary.BigEndian.AppendUint32(f, uint32(len(h.salt)))
	f = binary.BigEndian.AppendUint32(f, uint32(len(h.root)))
	f = binary.BigEndian.AppendUint32(f, 0)
	f = append(f, make([]byte, 60)...)
	return descriptor(tagHashtree, f, []byte(h.name), h.salt, h.root)
}

func hashDesc(name string, size uint64, salt, digest []byte) []byte {
	f := binary.BigEndian.AppendUint64(nil, size)
	f = append(f, algName("sha256")...)
	f = binary.BigEndian.AppendUint32(f, uint32(len(name)))
	f = binary.BigEndian.AppendUint32(f, uint32(len(salt)))
	f = binary.BigEndian.AppendUint32(f, uint32(len(digest)))
	f = binary.BigEndian.AppendUint32(f, 0)
	f = append(f, make([]byte, 60)...)
	return descriptor(tagHash, f, []byte(name), salt, digest)
}

func chainDesc(name string, location uint32, key []byte, flags uint32) []byte {
	f := binary.BigEndian.AppendUint32(nil, location)
	f = binary.BigEndian.AppendUint32(f, uint32(len(name)))
	f = binary.BigEndian.AppendUint32(f, uint32(len(key)))
	f = binary.BigEndian.AppendUint32(f, flags)
	f = append(f, make([]byte, 60)...)
	return descriptor(tagChain, f, []byte(name), key)
}

type image struct {
	key      *rsa.PrivateKey // nil: not signed
	alg      uint32
	rollback uint64
	flags    uint32
	descs    [][]byte
}

// build lays the image out as avbtool's make_vbmeta_image does: the
// authentication block (hash, signature), the auxiliary block
// (descriptors, public key).
func (im image) build(t testing.TB) []byte {
	t.Helper()
	var descs []byte
	for _, d := range im.descs {
		descs = append(descs, d...)
	}
	var pub []byte
	if im.key != nil {
		pub = encoded(t, im.key)
	}
	aux := pad64(append(append([]byte(nil), descs...), pub...))
	hashSize, sigSize := 0, 0
	if im.key != nil {
		hashSize, sigSize = sha256.Size, im.key.Size()
	}
	authSize := len(pad64(make([]byte, hashSize+sigSize)))
	h := make([]byte, HeaderSize)
	copy(h, "AVB0")
	be := binary.BigEndian
	be.PutUint32(h[4:], 1)
	be.PutUint64(h[12:], uint64(authSize))
	be.PutUint64(h[20:], uint64(len(aux)))
	be.PutUint32(h[28:], im.alg)
	be.PutUint64(h[40:], uint64(hashSize))
	be.PutUint64(h[48:], uint64(hashSize))
	be.PutUint64(h[56:], uint64(sigSize))
	be.PutUint64(h[64:], uint64(len(descs)))
	be.PutUint64(h[72:], uint64(len(pub)))
	be.PutUint64(h[80:], uint64(len(descs)+len(pub)))
	be.PutUint64(h[104:], uint64(len(descs)))
	be.PutUint64(h[112:], im.rollback)
	be.PutUint32(h[120:], im.flags)
	copy(h[128:], "avbtool 1.3.0")
	auth := make([]byte, authSize)
	if im.key != nil {
		sum := sha256.Sum256(append(append([]byte(nil), h...), aux...))
		sig, err := rsa.SignPKCS1v15(rand.Reader, im.key, crypto.SHA256, sum[:])
		if err != nil {
			t.Fatal(err)
		}
		copy(auth, sum[:])
		copy(auth[hashSize:], sig)
	}
	return append(append(h, auth...), aux...)
}

// slot is a root slot's data and its verity descriptor, as phone-verity
// makes them.
func slot(t testing.TB, blocks int) ([]byte, verity.Descriptor) {
	t.Helper()
	data := make([]byte, blocks*verity.BlockSize)
	_, _ = rand.Read(data)
	salt := make([]byte, 32)
	_, _ = rand.Read(salt)
	h := verity.NewHasher(salt, uint64(blocks))
	_, _ = h.Write(data)
	_, root, err := h.Tree()
	if err != nil {
		t.Fatal(err)
	}
	return data, verity.Descriptor{DataBlocks: uint64(blocks), HashOffset: uint64(len(data)), Salt: salt, RootHash: root}
}

func rootDesc(name string, d verity.Descriptor) hashtree {
	return hashtree{name: name, version: 1, imageSize: d.HashOffset, treeOff: d.HashOffset, treeSz: verity.TreeSize(d.DataBlocks),
		dataBlock: 4096, hashBlock: 4096, alg: "sha256", salt: d.Salt, root: d.RootHash[:]}
}

func good(t testing.TB) (image, verity.Descriptor, []byte) {
	kario, _ := keys(t)
	_, d := slot(t, 300)
	boot := bytes.Repeat([]byte("a boot image "), 1000)
	salt := []byte("boot salt")
	sum := sha256.Sum256(append(append([]byte(nil), salt...), boot...))
	return image{key: kario, alg: 1, rollback: 7002, descs: [][]byte{
		hashDesc("boot", uint64(len(boot)), salt, sum[:]),
		rootDesc("rootfs", d).bytes(),
	}}, d, boot
}

func TestGoodImage(t *testing.T) {
	kario, _ := keys(t)
	im, d, boot := good(t)
	v, err := Parse(append(im.build(t), make([]byte, 4096)...))
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Verify(encoded(t, kario)); err != nil {
		t.Fatal(err)
	}
	if v.RollbackIndex != 7002 || v.Release != "avbtool 1.3.0" {
		t.Errorf("rollback index %d, release %q", v.RollbackIndex, v.Release)
	}
	tree, err := v.Hashtree("rootfs")
	if err != nil {
		t.Fatal(err)
	}
	got, err := tree.Verity()
	if err != nil {
		t.Fatal(err)
	}
	if !got.Equal(d) {
		t.Errorf("verity descriptor %s, want %s", got.Marshal(), d.Marshal())
	}
	h, ok := v.Hash("boot")
	if !ok {
		t.Fatal("no hash descriptor for boot")
	}
	if err := h.Check(bytes.NewReader(append(boot, "the footer and padding after the image"...))); err != nil {
		t.Error(err)
	}
	changed := append([]byte(nil), boot...)
	changed[len(changed)/2] ^= 1
	if err := h.Check(bytes.NewReader(changed)); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Errorf("a changed boot image: %v", err)
	}
	if err := h.Check(bytes.NewReader(boot[:100])); err == nil {
		t.Error("a short boot partition passed")
	}
	if _, err := v.Hashtree("system"); err == nil {
		t.Error("a hashtree descriptor for a partition the image has none for")
	}
}

// Each part of a signed image changed after signing: the header (its
// rollback index), a descriptor, the public key, the hash, the signature.
func TestTampered(t *testing.T) {
	kario, _ := keys(t)
	im, _, _ := good(t)
	b := im.build(t)
	authSize := binary.BigEndian.Uint64(b[12:])
	aux := HeaderSize + int(authSize)
	pubOff := aux + int(binary.BigEndian.Uint64(b[64:]))
	for _, c := range []struct {
		name string
		at   int
		want string
	}{
		{"the rollback index", 119, "hash does not match"},
		{"a descriptor's root digest", pubOff - 5, "hash does not match"},
		{"the public key", pubOff + 300, "another key"},
		{"the hash", HeaderSize + 3, "hash does not match"},
		{"the signature", HeaderSize + sha256.Size + 10, "signature does not check out"},
	} {
		x := append([]byte(nil), b...)
		x[c.at] ^= 0x40
		v, err := Parse(x)
		if err == nil {
			err = v.Verify(encoded(t, kario))
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s changed: %v, want %q", c.name, err, c.want)
		}
	}
	// Changed and hashed again: only the signature is left to refuse it.
	x := append([]byte(nil), b...)
	binary.BigEndian.PutUint64(x[112:], 9999)
	sum := sha256.Sum256(append(append([]byte(nil), x[:HeaderSize]...), x[aux:]...))
	copy(x[HeaderSize:], sum[:])
	v, err := Parse(x)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Verify(encoded(t, kario)); err == nil || !strings.Contains(err.Error(), "signature does not check out") {
		t.Errorf("a new rollback index, hashed again: %v", err)
	}
}

func TestOtherKeyUnsignedAndDisabled(t *testing.T) {
	kario, other := keys(t)
	im, _, _ := good(t)
	for _, c := range []struct {
		name string
		edit func(*image)
		want string
	}{
		{"signed with another key", func(im *image) { im.key = other }, "another key"},
		{"not signed", func(im *image) { im.key, im.alg = nil, 0 }, "not signed"},
		{"an unknown algorithm", func(im *image) { im.alg = 7 }, "unknown algorithm"},
		{"SHA512 named, SHA256 signed", func(im *image) { im.alg = 4 }, "hash does not match"},
		{"a 4096-bit algorithm, a 2048-bit key", func(im *image) { im.alg = 2 }, "SHA256_RSA4096"},
		{"hashtree disabled", func(im *image) { im.flags = FlagHashtreeDisabled }, "turned off"},
		{"verification disabled", func(im *image) { im.flags = FlagVerificationDisabled }, "turned off"},
	} {
		x := im
		c.edit(&x)
		v, err := Parse(x.build(t))
		if err == nil {
			err = v.Verify(encoded(t, kario))
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

func TestMalformed(t *testing.T) {
	im, _, _ := good(t)
	b := im.build(t)
	for n := 0; n < len(b); n += 7 {
		if _, err := Parse(b[:n]); err == nil {
			t.Fatalf("the image cut at %d of %d bytes parsed", n, len(b))
		}
	}
	set := func(at int, v uint64) []byte {
		x := append([]byte(nil), b...)
		binary.BigEndian.PutUint64(x[at:], v)
		return x
	}
	set32 := func(at int, v uint32) []byte {
		x := append([]byte(nil), b...)
		binary.BigEndian.PutUint32(x[at:], v)
		return x
	}
	for name, x := range map[string][]byte{
		"no magic":                       append([]byte("AVBX"), b[4:]...),
		"a newer major version":          set32(4, 2),
		"a newer minor version":          set32(8, versionMinor+1),
		"an odd authentication size":     set(12, 100),
		"a huge auxiliary size":          set(20, 1<<63),
		"the signature past its block":   set(56, 1<<20),
		"the public key past its block":  set(64, 1<<62),
		"the descriptors past the block": set(104, 1<<40),
	} {
		if _, err := Parse(x); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
	// A descriptor whose length runs past the descriptors, or is not a
	// multiple of 8, or whose fields run past it.
	bad := [][]byte{
		descriptor(tagHash, make([]byte, 132))[:20],
		append(binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(nil, tagHash), 12), make([]byte, 16)...),
		func() []byte {
			d := hashDesc("boot", 10, nil, make([]byte, 32))
			binary.BigEndian.PutUint32(d[64:], 1000)
			return d
		}(),
		func() []byte {
			d := rootDesc("rootfs", verity.Descriptor{DataBlocks: 1, HashOffset: 4096, Salt: []byte{1}}).bytes()
			binary.BigEndian.PutUint32(d[104:], 1<<31)
			return d
		}(),
		descriptor(tagChain, make([]byte, 40)),
	}
	kario, _ := keys(t)
	for i, d := range bad {
		x := image{key: kario, alg: 1, descs: [][]byte{d}}.build(t)
		if _, err := Parse(x); err == nil {
			t.Errorf("bad descriptor %d: parsed", i)
		}
	}
	// One libavb does not know is skipped.
	x := image{key: kario, alg: 1, descs: [][]byte{descriptor(99, []byte("a future descriptor"))}}.build(t)
	if _, err := Parse(x); err != nil {
		t.Errorf("an unknown descriptor: %v", err)
	}
}

func TestChainAndDigest(t *testing.T) {
	kario, system := keys(t)
	key := encoded(t, system)
	im, _, _ := good(t)
	im.descs = append(im.descs, chainDesc("vbmeta_system", 1, key, ChainNoAB))
	b := im.build(t)
	v, err := Parse(append(b, make([]byte, 4096)...))
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Verify(encoded(t, kario)); err != nil {
		t.Fatal(err)
	}
	c, err := v.Chain("vbmeta_system")
	if err != nil {
		t.Fatal(err)
	}
	if c.RollbackIndexLocation != 1 || c.Flags != ChainNoAB || !bytes.Equal(c.PublicKey, key) {
		t.Errorf("%+v", c)
	}
	if _, err := v.Chain("vbmeta_vendor"); err == nil {
		t.Error("a chain descriptor for a partition the image has none for")
	}
	im.descs = append(im.descs, chainDesc("vbmeta_system", 2, key, 0))
	v2, err := Parse(im.build(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v2.Chain("vbmeta_system"); err == nil || !strings.Contains(err.Error(), "2 chain descriptors") {
		t.Errorf("two chain descriptors for one partition: %v", err)
	}
	// The digest covers the image, not the partition's padding after it,
	// and each image in order.
	if Digest(v) != sha256.Sum256(b) {
		t.Error("the digest is not the image's own SHA-256")
	}
	if Digest(v, v2) == Digest(v2, v) || Digest(v, v2) != sha256.Sum256(append(append([]byte(nil), b...), v2.image...)) {
		t.Error("the digest is not over the images in order")
	}
	bad := chainDesc("vbmeta_system", 1, key, 0)
	binary.BigEndian.PutUint32(bad[16+8:], 1<<20)
	if _, err := Parse(image{key: kario, alg: 1, descs: [][]byte{bad}}.build(t)); err == nil {
		t.Error("a chain descriptor whose key runs past it parsed")
	}
}

func TestHashtreeAsVerity(t *testing.T) {
	_, d := slot(t, 300)
	ok := rootDesc("rootfs", d)
	v, err := Parse(image{descs: [][]byte{ok.bytes()}}.build(t))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := v.Hashtrees[0].Verity(); err != nil || !got.Equal(d) {
		t.Fatalf("%s: %v", got.Marshal(), err)
	}
	for name, edit := range map[string]func(*hashtree){
		"dm-verity version 0":      func(h *hashtree) { h.version = 0 },
		"sha1":                     func(h *hashtree) { h.alg = "sha1" },
		"512-byte data blocks":     func(h *hashtree) { h.dataBlock = 512 },
		"512-byte hash blocks":     func(h *hashtree) { h.hashBlock = 512 },
		"forward error correction": func(h *hashtree) { h.fec = 2 },
		"the tree apart from data": func(h *hashtree) { h.treeOff += 4096 },
		"an image of part blocks":  func(h *hashtree) { h.imageSize, h.treeOff = h.imageSize-1, h.treeOff-1 },
		"a short root digest":      func(h *hashtree) { h.root = h.root[:20] },
		"a tree of the wrong size": func(h *hashtree) { h.treeSz += 4096 },
		"no salt":                  func(h *hashtree) { h.salt = nil },
		"no data":                  func(h *hashtree) { h.imageSize, h.treeOff, h.treeSz = 0, 0, 0 },
	} {
		h := ok
		edit(&h)
		v, err := Parse(image{alg: 0, descs: [][]byte{h.bytes()}}.build(t))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := v.Hashtrees[0].Verity(); err == nil {
			t.Errorf("%s: taken as the slot's verity descriptor", name)
		}
	}
	two := image{descs: [][]byte{ok.bytes(), ok.bytes()}}.build(t)
	v, err = Parse(two)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Hashtree("rootfs"); err == nil {
		t.Error("two hashtree descriptors for one partition: one taken")
	}
}

func TestPublicKeys(t *testing.T) {
	kario, _ := keys(t)
	want := encoded(t, kario)
	pkix, _ := x509.MarshalPKIXPublicKey(&kario.PublicKey)
	for name, b := range map[string][]byte{
		"PKIX PEM":     pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pkix}),
		"PKCS #1 PEM":  pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: x509.MarshalPKCS1PublicKey(&kario.PublicKey)}),
		"AVB encoding": want,
	} {
		got, err := ReadPublicKey(b)
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	priv := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(kario)})
	if _, err := ReadPublicKey(priv); err == nil {
		t.Error("a private key taken as the trusted public key")
	}
	if _, err := ReadPublicKey(want[:100]); err == nil {
		t.Error("a cut key taken")
	}
	k, err := ParsePublicKey(want)
	if err != nil || k.N.Cmp(kario.N) != 0 {
		t.Errorf("parsed back: %v", err)
	}
}

func TestRollbackFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rollback_index")
	if n, err := ReadRollback(path); n != 0 || err != nil {
		t.Errorf("no file: %d, %v", n, err)
	}
	if err := WriteRollback(path, 7002); err != nil {
		t.Fatal(err)
	}
	if n, err := ReadRollback(path); n != 7002 || err != nil {
		t.Errorf("written: %d, %v", n, err)
	}
	if _, err := os.Stat(path + ".new"); err == nil {
		t.Error("the temporary file stayed")
	}
	for _, s := range []string{"", "rollback_index=\n", "rollback_index=-1\n", "rollback_index=12", "rollback_index=1\nmore\n",
		"rollback_index=99999999999999999999\n", " rollback_index=1\n"} {
		_ = os.WriteFile(path, []byte(s), 0o644)
		if _, err := ReadRollback(path); err == nil {
			t.Errorf("%q: read as a minimum", s)
		}
	}
}

func FuzzParse(f *testing.F) {
	im, _, _ := good(f)
	f.Add(im.build(f))
	f.Add([]byte("AVB0"))
	f.Fuzz(func(t *testing.T, b []byte) {
		v, err := Parse(b)
		if err != nil {
			return
		}
		_ = v.Verify(encoded(t, testKeys[0]))
		for _, h := range v.Hashtrees {
			_, _ = h.Verity()
		}
	})
}
