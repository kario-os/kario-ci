// Package ta is Kario's trusted application's protocol as the REE sees it
// (tee/ta/kario/include/kario_ta.h, 31-lock-and-biometrics.md §12.7): its
// UUID, commands, algorithms and keys, and the check of a signature it
// returns against the public key it returned.
package ta

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
)

// UUID is the TA's: OP-TEE loads it from /lib/optee_armtz/<UUID>.ta, and
// its persistent objects are its UUID's, kept across versions of the TA.
const UUID = "e2b73337-c3da-4c34-b5f6-e09ee4b620b5"

// Protocol is what CmdVersion answers in value a: major<<16 | minor. A
// client refuses another major; CmdStatement came with 1.1.
const Protocol = 0x00010001

// The commands (TEEC_InvokeCommand's commandID).
const (
	CmdVersion   = 0
	CmdGenerate  = 1
	CmdPublicKey = 2
	CmdSign      = 3
	CmdDelete    = 4
	CmdStatement = 5
)

// StatementTag begins every statement CmdStatement composes, StatementV0
// version 0's (keystore.TEEStatement): CmdSign refuses a message that
// begins with the tag, so a statement's key and UUID are always the TA's.
const (
	StatementTag = "kario-tee-keys-"
	StatementV0  = StatementTag + "v0|"
	// StatementInMax is the longest input CmdStatement takes.
	StatementInMax = 512
)

// Alg is a key's algorithm: value a of a key's commands, and the bit
// 1<<Alg of CmdVersion's value b where the TEE offers it.
type Alg uint32

const (
	P256    Alg = 1
	Ed25519 Alg = 2
)

// The keys of an algorithm (value b): the device key, which CmdDelete
// refuses (ResultAccessDenied), and the selftest's, which a case makes and
// deletes.
const (
	KeyDevice   = 0
	KeySelftest = 1
)

const (
	// MsgMax is the longest message CmdSign takes.
	MsgMax = 4096
	// SigLen is a signature's length: P-256's r and s of 32 bytes each,
	// or Ed25519's.
	SigLen = 64
)

func (a Alg) String() string {
	switch a {
	case P256:
		return "p256"
	case Ed25519:
		return "ed25519"
	}
	return fmt.Sprintf("alg%d", uint32(a))
}

// ParseAlg is the algorithm String names.
func ParseAlg(name string) (Alg, error) {
	for _, a := range []Alg{P256, Ed25519} {
		if a.String() == name {
			return a, nil
		}
	}
	return 0, fmt.Errorf("no algorithm %q (p256, ed25519)", name)
}

// PubLen is the length of a public key the TA returns: P-256's
// uncompressed point, Ed25519's 32 bytes; 0 for no algorithm of the TA's.
func (a Alg) PubLen() int {
	switch a {
	case P256:
		return 65
	case Ed25519:
		return ed25519.PublicKeySize
	}
	return 0
}

// Offers says whether CmdVersion's value b offers a.
func Offers(algs uint32, a Alg) bool {
	return a < 32 && algs&(1<<a) != 0
}

// Verify checks sig, the TA's signature of msg, against pub, the public
// key it returned: P-256 ECDSA over msg's SHA-256 (r and s), Ed25519
// PureEdDSA over msg.
func Verify(a Alg, pub, msg, sig []byte) error {
	if a.PubLen() == 0 {
		return fmt.Errorf("no algorithm %d", uint32(a))
	}
	if len(pub) != a.PubLen() {
		return fmt.Errorf("%v: a %d-byte public key, want %d", a, len(pub), a.PubLen())
	}
	if len(sig) != SigLen {
		return fmt.Errorf("%v: a %d-byte signature, want %d", a, len(sig), SigLen)
	}
	if a == Ed25519 {
		if !ed25519.Verify(pub, msg, sig) {
			return errors.New("ed25519: the signature does not verify")
		}
		return nil
	}
	key, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), pub)
	if err != nil {
		return fmt.Errorf("p256: %w", err)
	}
	h := sha256.Sum256(msg)
	r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])
	if !ecdsa.Verify(key, h[:], r, s) {
		return errors.New("p256: the signature does not verify")
	}
	return nil
}
