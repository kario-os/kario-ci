// Package avb checks Android Verified Boot 2.0 vbmeta images (AOSP's
// external/avb: avb_vbmeta_image.h and the descriptors' headers) the way
// phone-initramfs does before it maps a root slot (43-phone-partitions.md
// §7.1): the image is signed with Kario's AVB key, its rollback index is not
// below the phone's stored minimum, every hash descriptor it is given an
// image for matches the image, and its hashtree descriptor for the root is
// one dm-verity opens as the slot's verity descriptor (package verity).
// Where the bootloader verifies the slot, vbmeta chains to vbmeta_system
// (§8.8.1): Chain gives the chain descriptor, Digest the digest the
// bootloader passes on the command line.
//
// Parse makes libavb's structural checks (avb_vbmeta_image_verify): the
// blocks, every offset and size inside them, the descriptors' lengths. The
// signature is PKCS #1 v1.5 over the hash of the header and the auxiliary
// block, with the public key the auxiliary block carries, which must be the
// trusted one byte for byte (libavb leaves that to the bootloader).
package avb

import (
	"bytes"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"hash"
	"io"
	"math/big"

	"github.com/kario-os/kario/ota/verity"
)

// HeaderSize is the size of the vbmeta header; MaxSize the most a vbmeta
// image may be (libavb reads at most this from a vbmeta partition).
const (
	HeaderSize = 256
	MaxSize    = 64 << 10
)

// The libavb this reads: an image needing a newer major version, or a
// minor version above this, is refused, as libavb 1.3 refuses it.
const (
	versionMajor = 1
	versionMinor = 3
)

// Header flags (AvbVBMetaImageFlags): a vbmeta image with either set turns
// verification off, which the initramfs never accepts.
const (
	FlagHashtreeDisabled     = 1 << 0
	FlagVerificationDisabled = 1 << 1
)

// Descriptor tags.
const (
	tagProperty      = 0
	tagHashtree      = 1
	tagHash          = 2
	tagKernelCmdline = 3
	tagChain         = 4
)

type algorithm struct {
	name    string
	hash    crypto.Hash
	newHash func() hash.Hash
	bits    int
}

// The algorithm types of AvbAlgorithmType; 0 is NONE (not signed).
var algorithms = map[uint32]algorithm{
	1: {"SHA256_RSA2048", crypto.SHA256, sha256.New, 2048},
	2: {"SHA256_RSA4096", crypto.SHA256, sha256.New, 4096},
	3: {"SHA256_RSA8192", crypto.SHA256, sha256.New, 8192},
	4: {"SHA512_RSA2048", crypto.SHA512, sha512.New, 2048},
	5: {"SHA512_RSA4096", crypto.SHA512, sha512.New, 4096},
	6: {"SHA512_RSA8192", crypto.SHA512, sha512.New, 8192},
}

// VBMeta is a parsed vbmeta image.
type VBMeta struct {
	Algorithm             uint32
	RollbackIndex         uint64
	RollbackIndexLocation uint32
	Flags                 uint32
	Release               string
	PublicKey             []byte
	Hashes                []HashDescriptor
	Hashtrees             []HashtreeDescriptor
	// Chains are the partitions chained to this image, each with a signed
	// vbmeta of its own.
	Chains []ChainDescriptor

	image     []byte // the header and both blocks, what libavb's digest covers
	signed    []byte // the header and the auxiliary block
	hashBytes []byte
	signature []byte
}

// ChainDescriptor is a partition holding a vbmeta image of its own, signed
// with PublicKey (AVB's encoding), its rollback index kept at
// RollbackIndexLocation.
type ChainDescriptor struct {
	Partition             string
	RollbackIndexLocation uint32
	PublicKey             []byte
	Flags                 uint32
}

// ChainNoAB is the chain descriptor flag for a partition without a slot
// suffix (AVB_CHAIN_PARTITION_DESCRIPTOR_FLAGS_DO_NOT_USE_AB).
const ChainNoAB = 1 << 0

// HashDescriptor is a partition checked whole: digest is the hash of salt
// and the image's first ImageSize bytes.
type HashDescriptor struct {
	Partition string
	ImageSize uint64
	Algorithm string
	Salt      []byte
	Digest    []byte
	Flags     uint32
}

// HashtreeDescriptor is a partition checked block by block (dm-verity).
type HashtreeDescriptor struct {
	Partition     string
	VerityVersion uint32
	ImageSize     uint64
	TreeOffset    uint64
	TreeSize      uint64
	DataBlockSize uint32
	HashBlockSize uint32
	FECNumRoots   uint32
	Algorithm     string
	Salt          []byte
	RootDigest    []byte
	Flags         uint32
}

var errShort = errors.New("vbmeta: truncated")

func be32(b []byte, at int) uint32 { return binary.BigEndian.Uint32(b[at:]) }
func be64(b []byte, at int) uint64 { return binary.BigEndian.Uint64(b[at:]) }

// within reports whether [off, off+size) lies in [0, limit).
func within(off, size, limit uint64) bool {
	return off <= limit && size <= limit-off
}

// Parse reads a vbmeta image (a vbmeta partition or file, which may go on
// past the image) and makes libavb's structural checks; it does not check
// the signature (Verify).
func Parse(b []byte) (*VBMeta, error) {
	if len(b) < HeaderSize {
		return nil, errShort
	}
	if !bytes.Equal(b[:4], []byte("AVB0")) {
		return nil, errors.New("vbmeta: no AVB0 magic")
	}
	if major, minor := be32(b, 4), be32(b, 8); major != versionMajor || minor > versionMinor {
		return nil, fmt.Errorf("vbmeta: needs libavb %d.%d, this reads %d.%d", major, minor, versionMajor, versionMinor)
	}
	authSize, auxSize := be64(b, 12), be64(b, 20)
	if authSize%64 != 0 || auxSize%64 != 0 {
		return nil, errors.New("vbmeta: block sizes are not multiples of 64")
	}
	if !within(HeaderSize, authSize, uint64(len(b))) || !within(HeaderSize+authSize, auxSize, uint64(len(b))) {
		return nil, errShort
	}
	auth := b[HeaderSize : HeaderSize+authSize]
	aux := b[HeaderSize+authSize : HeaderSize+authSize+auxSize]
	v := &VBMeta{
		Algorithm:             be32(b, 28),
		RollbackIndex:         be64(b, 112),
		Flags:                 be32(b, 120),
		RollbackIndexLocation: be32(b, 124),
		Release:               string(bytes.TrimRight(b[128:176], "\x00")),
	}
	hashOff, hashSize := be64(b, 32), be64(b, 40)
	sigOff, sigSize := be64(b, 48), be64(b, 56)
	keyOff, keySize := be64(b, 64), be64(b, 72)
	metaOff, metaSize := be64(b, 80), be64(b, 88)
	descOff, descSize := be64(b, 96), be64(b, 104)
	if !within(hashOff, hashSize, authSize) || !within(sigOff, sigSize, authSize) {
		return nil, errors.New("vbmeta: hash or signature outside the authentication block")
	}
	if !within(keyOff, keySize, auxSize) || !within(metaOff, metaSize, auxSize) || !within(descOff, descSize, auxSize) {
		return nil, errors.New("vbmeta: public key, its metadata or the descriptors outside the auxiliary block")
	}
	v.image = b[:HeaderSize+authSize+auxSize]
	v.hashBytes = auth[hashOff : hashOff+hashSize]
	v.signature = auth[sigOff : sigOff+sigSize]
	v.PublicKey = aux[keyOff : keyOff+keySize]
	v.signed = make([]byte, 0, HeaderSize+auxSize)
	v.signed = append(append(v.signed, b[:HeaderSize]...), aux...)
	if err := v.descriptors(aux[descOff : descOff+descSize]); err != nil {
		return nil, err
	}
	return v, nil
}

// descriptors reads each descriptor: a tag and the bytes that follow, a
// multiple of 8 (avb_descriptor_validate_and_byteswap).
func (v *VBMeta) descriptors(d []byte) error {
	for len(d) > 0 {
		if len(d) < 16 {
			return errors.New("vbmeta: a descriptor's header is cut short")
		}
		tag, n := be64(d, 0), be64(d, 8)
		if n%8 != 0 || n > uint64(len(d)-16) {
			return errors.New("vbmeta: a descriptor's length is not a multiple of 8 or runs past the descriptors")
		}
		body := d[:16+n]
		d = d[16+n:]
		switch tag {
		case tagHash:
			h, err := parseHash(body)
			if err != nil {
				return err
			}
			v.Hashes = append(v.Hashes, h)
		case tagHashtree:
			t, err := parseHashtree(body)
			if err != nil {
				return err
			}
			v.Hashtrees = append(v.Hashtrees, t)
		case tagChain:
			c, err := parseChain(body)
			if err != nil {
				return err
			}
			v.Chains = append(v.Chains, c)
		case tagProperty, tagKernelCmdline:
		default:
			// libavb skips descriptors it does not know, so do we.
		}
	}
	return nil
}

// fields cuts the variable part after a descriptor's fixed one into the
// lengths given, which must fit in it.
func fields(body []byte, fixed int, lens ...uint32) ([][]byte, error) {
	if len(body) < fixed {
		return nil, errors.New("vbmeta: a descriptor is shorter than its fixed part")
	}
	rest := body[fixed:]
	out := make([][]byte, len(lens))
	for i, n := range lens {
		if uint64(n) > uint64(len(rest)) {
			return nil, errors.New("vbmeta: a descriptor's field runs past it")
		}
		out[i], rest = rest[:n], rest[n:]
	}
	return out, nil
}

func cstr(b []byte) string { return string(bytes.TrimRight(b, "\x00")) }

func parseHash(b []byte) (HashDescriptor, error) {
	const fixed = 132
	if len(b) < fixed {
		return HashDescriptor{}, errors.New("vbmeta: a hash descriptor is cut short")
	}
	f, err := fields(b, fixed, be32(b, 56), be32(b, 60), be32(b, 64))
	if err != nil {
		return HashDescriptor{}, err
	}
	return HashDescriptor{
		ImageSize: be64(b, 16),
		Algorithm: cstr(b[24:56]),
		Partition: string(f[0]),
		Salt:      f[1],
		Digest:    f[2],
		Flags:     be32(b, 68),
	}, nil
}

func parseHashtree(b []byte) (HashtreeDescriptor, error) {
	const fixed = 180
	if len(b) < fixed {
		return HashtreeDescriptor{}, errors.New("vbmeta: a hashtree descriptor is cut short")
	}
	f, err := fields(b, fixed, be32(b, 104), be32(b, 108), be32(b, 112))
	if err != nil {
		return HashtreeDescriptor{}, err
	}
	return HashtreeDescriptor{
		VerityVersion: be32(b, 16),
		ImageSize:     be64(b, 20),
		TreeOffset:    be64(b, 28),
		TreeSize:      be64(b, 36),
		DataBlockSize: be32(b, 44),
		HashBlockSize: be32(b, 48),
		FECNumRoots:   be32(b, 52),
		Algorithm:     cstr(b[72:104]),
		Partition:     string(f[0]),
		Salt:          f[1],
		RootDigest:    f[2],
		Flags:         be32(b, 116),
	}, nil
}

func parseChain(b []byte) (ChainDescriptor, error) {
	const fixed = 92
	if len(b) < fixed {
		return ChainDescriptor{}, errors.New("vbmeta: a chain descriptor is cut short")
	}
	f, err := fields(b, fixed, be32(b, 20), be32(b, 24))
	if err != nil {
		return ChainDescriptor{}, err
	}
	return ChainDescriptor{
		RollbackIndexLocation: be32(b, 16),
		Partition:             string(f[0]),
		PublicKey:             f[1],
		Flags:                 be32(b, 28),
	}, nil
}

// Chain returns the one chain descriptor of a partition (its name without
// a slot suffix).
func (v *VBMeta) Chain(partition string) (ChainDescriptor, error) {
	var found []ChainDescriptor
	for _, c := range v.Chains {
		if c.Partition == partition {
			found = append(found, c)
		}
	}
	if len(found) != 1 {
		return ChainDescriptor{}, fmt.Errorf("vbmeta: %d chain descriptors for %s, not one", len(found), partition)
	}
	return found[0], nil
}

// Digest is the vbmeta digest a bootloader passes as
// androidboot.vbmeta.digest (libavb's
// avb_slot_verify_data_calculate_vbmeta_digest, avbtool's
// calculate_vbmeta_digest): SHA-256 over the vbmeta image and then each
// image chained from it, in the order of its chain descriptors, each
// without the padding after it.
func Digest(images ...*VBMeta) [sha256.Size]byte {
	h := sha256.New()
	for _, v := range images {
		h.Write(v.image)
	}
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return sum
}

// ParsePublicKey reads a public key in AVB's encoding (AvbRSAPublicKeyHeader:
// the key's bits, n0inv, the modulus and R² mod N, big-endian), as avbtool
// extract_public_key writes it; the exponent is always 65537.
func ParsePublicKey(b []byte) (*rsa.PublicKey, error) {
	if len(b) < 8 {
		return nil, errors.New("avb public key: cut short")
	}
	bits := be32(b, 0)
	if bits != 2048 && bits != 4096 && bits != 8192 {
		return nil, fmt.Errorf("avb public key: %d bits", bits)
	}
	n := int(bits / 8)
	if len(b) != 8+2*n {
		return nil, errors.New("avb public key: not the length its bits give")
	}
	mod := new(big.Int).SetBytes(b[8 : 8+n])
	if mod.BitLen() != int(bits) {
		return nil, errors.New("avb public key: the modulus is not as long as the key")
	}
	return &rsa.PublicKey{N: mod, E: 65537}, nil
}

// EncodePublicKey is the key in AVB's encoding, as avbtool
// extract_public_key writes it: n0inv is -1/N mod 2^32, rr is 2^(2·bits)
// mod N.
func EncodePublicKey(k *rsa.PublicKey) ([]byte, error) {
	bits := k.N.BitLen()
	if k.E != 65537 || (bits != 2048 && bits != 4096 && bits != 8192) {
		return nil, fmt.Errorf("avb public key: a %d-bit key with exponent %d (AVB takes 2048, 4096 or 8192 bits and 65537)", bits, k.E)
	}
	n := bits / 8
	b := make([]byte, 8+2*n)
	binary.BigEndian.PutUint32(b, uint32(bits))
	r32 := new(big.Int).Lsh(big.NewInt(1), 32)
	inv := new(big.Int).ModInverse(new(big.Int).Mod(k.N, r32), r32)
	binary.BigEndian.PutUint32(b[4:], uint32(new(big.Int).Sub(r32, inv).Uint64()))
	k.N.FillBytes(b[8 : 8+n])
	new(big.Int).Exp(big.NewInt(2), big.NewInt(int64(2*bits)), k.N).FillBytes(b[8+n:])
	return b, nil
}

// ReadPublicKey is the trusted key in AVB's encoding from a PEM public key
// (yocto/ota-keys.sh's avb.pub.pem, PKIX or PKCS #1) or a file already in
// AVB's encoding.
func ReadPublicKey(b []byte) ([]byte, error) {
	blk, _ := pem.Decode(b)
	if blk == nil {
		if _, err := ParsePublicKey(b); err != nil {
			return nil, err
		}
		return b, nil
	}
	var pub any
	var err error
	switch blk.Type {
	case "PUBLIC KEY":
		pub, err = x509.ParsePKIXPublicKey(blk.Bytes)
	case "RSA PUBLIC KEY":
		pub, err = x509.ParsePKCS1PublicKey(blk.Bytes)
	default:
		return nil, fmt.Errorf("avb public key: a PEM %q, not a public key", blk.Type)
	}
	if err != nil {
		return nil, fmt.Errorf("avb public key: %v", err)
	}
	k, ok := pub.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("avb public key: not an RSA key")
	}
	return EncodePublicKey(k)
}

// Verify checks the image's signature with the trusted public key (AVB's
// encoding), which must be the one the image carries. An image that is not
// signed, or that turns verification off, is refused.
func (v *VBMeta) Verify(trusted []byte) error {
	alg, ok := algorithms[v.Algorithm]
	if v.Algorithm == 0 {
		return errors.New("vbmeta: not signed")
	}
	if !ok {
		return fmt.Errorf("vbmeta: unknown algorithm %d", v.Algorithm)
	}
	if v.Flags&(FlagHashtreeDisabled|FlagVerificationDisabled) != 0 {
		return fmt.Errorf("vbmeta: verification turned off (flags %#x)", v.Flags)
	}
	if subtle.ConstantTimeCompare(v.PublicKey, trusted) != 1 {
		return errors.New("vbmeta: signed with another key than Kario's AVB key")
	}
	key, err := ParsePublicKey(trusted)
	if err != nil {
		return err
	}
	if key.N.BitLen() != alg.bits || len(v.signature) != alg.bits/8 {
		return fmt.Errorf("vbmeta: %s with a %d-bit key or a %d-byte signature", alg.name, key.N.BitLen(), len(v.signature))
	}
	h := alg.newHash()
	h.Write(v.signed)
	sum := h.Sum(nil)
	if len(v.hashBytes) != len(sum) || subtle.ConstantTimeCompare(v.hashBytes, sum) != 1 {
		return errors.New("vbmeta: its hash does not match its header and auxiliary block")
	}
	if err := rsa.VerifyPKCS1v15(key, alg.hash, sum, v.signature); err != nil {
		return errors.New("vbmeta: the signature does not check out")
	}
	return nil
}

func newHash(name string) (hash.Hash, error) {
	switch name {
	case "sha256":
		return sha256.New(), nil
	case "sha512":
		return sha512.New(), nil
	}
	return nil, fmt.Errorf("vbmeta: hash algorithm %q", name)
}

// Hash returns the hash descriptor of a partition (its name without a slot
// suffix).
func (v *VBMeta) Hash(partition string) (HashDescriptor, bool) {
	for _, h := range v.Hashes {
		if h.Partition == partition {
			return h, true
		}
	}
	return HashDescriptor{}, false
}

// Check reads the image's first ImageSize bytes and compares their hash
// with the descriptor's digest.
func (h HashDescriptor) Check(r io.Reader) error {
	hh, err := newHash(h.Algorithm)
	if err != nil {
		return err
	}
	hh.Write(h.Salt)
	n, err := io.CopyN(hh, r, int64(h.ImageSize))
	if err != nil {
		return fmt.Errorf("%s: %d of its %d bytes read: %v", h.Partition, n, h.ImageSize, err)
	}
	if subtle.ConstantTimeCompare(hh.Sum(nil), h.Digest) != 1 {
		return fmt.Errorf("%s: its hash does not match the vbmeta's", h.Partition)
	}
	return nil
}

// Hashtree returns the one hashtree descriptor of a partition.
func (v *VBMeta) Hashtree(partition string) (HashtreeDescriptor, error) {
	var found []HashtreeDescriptor
	for _, t := range v.Hashtrees {
		if t.Partition == partition {
			found = append(found, t)
		}
	}
	if len(found) != 1 {
		return HashtreeDescriptor{}, fmt.Errorf("vbmeta: %d hashtree descriptors for %s, not one", len(found), partition)
	}
	return found[0], nil
}

// Verity is the descriptor as a slot's verity descriptor: dm-verity format
// 1, SHA-256, 4 KiB blocks, the tree right after the data, no FEC, the
// layout phone-verity.bbclass makes and phone-initramfs opens.
func (t HashtreeDescriptor) Verity() (verity.Descriptor, error) {
	var d verity.Descriptor
	switch {
	case t.VerityVersion != 1:
		return d, fmt.Errorf("%s: dm-verity version %d", t.Partition, t.VerityVersion)
	case t.Algorithm != "sha256":
		return d, fmt.Errorf("%s: hash algorithm %q, not sha256", t.Partition, t.Algorithm)
	case t.DataBlockSize != verity.BlockSize || t.HashBlockSize != verity.BlockSize:
		return d, fmt.Errorf("%s: %d-byte data and %d-byte hash blocks, not 4096", t.Partition, t.DataBlockSize, t.HashBlockSize)
	case t.FECNumRoots != 0:
		return d, fmt.Errorf("%s: forward error correction, which the slots do not have", t.Partition)
	case t.ImageSize%verity.BlockSize != 0 || t.TreeOffset != t.ImageSize:
		return d, fmt.Errorf("%s: a %d-byte image with its tree at %d, not right after it", t.Partition, t.ImageSize, t.TreeOffset)
	case len(t.RootDigest) != sha256.Size:
		return d, fmt.Errorf("%s: a %d-byte root digest", t.Partition, len(t.RootDigest))
	}
	d.DataBlocks = t.ImageSize / verity.BlockSize
	d.HashOffset = t.TreeOffset
	d.Salt = t.Salt
	copy(d.RootHash[:], t.RootDigest)
	if err := d.Check(); err != nil {
		return d, fmt.Errorf("%s: %v", t.Partition, err)
	}
	if t.TreeSize != verity.TreeSize(d.DataBlocks) {
		return d, fmt.Errorf("%s: a %d-byte tree, not the %d bytes its %d blocks take", t.Partition, t.TreeSize, verity.TreeSize(d.DataBlocks), d.DataBlocks)
	}
	return d, nil
}
