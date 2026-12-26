// Package ta is Kario's trusted application's protocol as the REE sees it
// (tee/ta/kario/include/kario_ta.h, 31-lock-and-biometrics.md §12.7): its
// UUID, commands, algorithms and keys, the check of a signature it
// returns against the public key it returned, the user data's keys it
// keeps wrapped (43-phone-partitions.md §11.5), and the PINs it checks,
// counting their wrong tries.
package ta

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
	"time"
)

// UUID is the TA's: OP-TEE loads it from /lib/optee_armtz/<UUID>.ta, and
// its persistent objects are its UUID's, kept across versions of the TA.
const UUID = "e2b73337-c3da-4c34-b5f6-e09ee4b620b5"

// Protocol is what CmdVersion answers in value a: major<<16 | minor. A
// client refuses another major; CmdStatement came with 1.1, the data
// keys' commands with 1.2, CmdDataDestroy and the TA's objects in the
// TEE's RPMB storage with 1.3, the PINs' commands and the counted tries
// of a blob's PIN with 1.4 (PINProtocol), CmdPINForget and CmdPINTries'
// ResultItemNotFound for a domain without a record with 1.5
// (ForgetProtocol), a domain's count of the tries of its verifier or of
// its keys under a PIN, never of both (ResultAccessConflict), with 1.6
// (ApartProtocol), CmdStatementV1 with 1.7 (StatementV1Protocol).
const (
	Protocol            = 0x00010007
	PINProtocol         = 0x00010004
	ForgetProtocol      = 0x00010005
	ApartProtocol       = 0x00010006
	StatementV1Protocol = 0x00010007
)

// The commands (TEEC_InvokeCommand's commandID).
const (
	CmdVersion     = 0
	CmdGenerate    = 1
	CmdPublicKey   = 2
	CmdSign        = 3
	CmdDelete      = 4
	CmdStatement   = 5
	CmdDataNew     = 6
	CmdDataUnwrap  = 7
	CmdDataRewrap  = 8
	CmdDataRetire  = 9
	CmdDataDestroy = 10
	CmdPINEnroll   = 11
	CmdPINCheck    = 12
	CmdPINTries    = 13
	CmdPINForget   = 14
	CmdStatementV1 = 15
)

// The TA opens sessions for root and for phone-keystored's user alone,
// whose uid its build names, as Linux's TEE driver names them (a version
// 5 UUID of "uid=<the uid in hex>"); any other user's session is
// ResultAccessDenied (ErrRefused). RootOnly's commands (1 << command)
// are root's alone: phone-keystored deletes no key, makes no data key and
// destroys no installation's.
const RootOnly = 1<<CmdDelete | 1<<CmdDataNew | 1<<CmdDataDestroy

// A data key as the TA keeps it (kario_ta.h): its blob, DataBlobLen
// bytes, begins with a head of DataHeadLen: DataVersion, the flags
// (DataFlagPIN where a stretched PIN of DataPINLen bytes wraps it), 20
// bytes of the REE's (the PIN's salt and rounds), and at DataWrapAt the
// wrap, DataWrapLen bytes the TA puts in, naming the secret it keeps for
// the blob. The key is DataKeyLen bytes, its fscrypt identifier
// DataIDLen; a class (the REE's label, a zero, its data salt) at most
// DataClassMax, its domain DataDomLen.
const (
	DataVersion  = 3
	DataFlagPIN  = 1
	DataHeadLen  = 30
	DataWrapAt   = 22
	DataWrapLen  = 8
	DataBlobLen  = 122
	DataKeyLen   = 64
	DataIDLen    = 16
	DataPINLen   = 32
	DataClassMax = 128
	DataDomLen   = 16
)

// DataDomLabel is kario_ta.h's KARIO_TA_DATA_DOM.
const DataDomLabel = "kario-data-dom"

// DataDomain is a class's domain (kario_ta.h), which the TA names its
// wraps' objects by: the first DataDomLen bytes of SHA-256 of
// DataDomLabel, a zero and the class.
func DataDomain(class []byte) []byte {
	h := sha256.New()
	h.Write([]byte(DataDomLabel + "\x00"))
	h.Write(class)
	return h.Sum(nil)[:DataDomLen]
}

// PINLabel is kario_ta.h's KARIO_TA_PIN_LABEL, a PIN verifier's.
const PINLabel = "kario-pin-check"

// PINWait is the wait after Tries wrong PINs in a row, until the next
// one's Tries.
type PINWait struct {
	Tries int
	Wait  time.Duration
}

// PINWaits is the schedule of the waits after wrong PINs: none before the
// first's tries. phone-keystored's (keystore's pinDelay) and the TA's
// (kario_ta.h's KARIO_TA_PIN_WAITS), which the owner changes here and
// there at once: TestPINWaits holds the two equal.
var PINWaits = []PINWait{
	{5, 30 * time.Second},
	{10, time.Minute},
	{15, 5 * time.Minute},
	{20, 30 * time.Minute},
	{30, time.Hour},
	{40, 24 * time.Hour},
}

// PINDelay is the wait after failures wrong PINs in a row.
func PINDelay(failures int) time.Duration {
	var d time.Duration
	for _, w := range PINWaits {
		if failures >= w.Tries {
			d = w.Wait
		}
	}
	return d
}

// StatementTag begins every statement the TA composes, StatementV0
// version 0's (CmdStatement, keystore.TEEStatement) and StatementV1
// version 1's (CmdStatementV1, keystore.TEEStatementV1): CmdSign refuses
// a message that begins with the tag, so a statement's keys and UUID are
// always the TA's.
const (
	StatementTag = "kario-tee-keys-"
	StatementV0  = StatementTag + "v0|"
	StatementV1  = StatementTag + "v1|"
	// StatementInMax is the longest input CmdStatement and CmdStatementV1
	// take.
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
