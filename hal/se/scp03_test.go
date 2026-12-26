package se

import (
	"bytes"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Amendment D has no test vectors of its own. Its parts are checked
// against the vectors of the standards it builds on, and the whole
// against an independent implementation's.

// AES-CMAC: NIST SP 800-38B Appendix D.1, the same as RFC 4493 §4.
func TestCMAC(t *testing.T) {
	key := unhex(t, "2b7e1516 28aed2a6 abf71588 09cf4f3c")
	var k1, k2 [16]byte
	l := make([]byte, 16)
	block(key).Encrypt(l, l)
	double(k1[:], l)
	double(k2[:], k1[:])
	if !bytes.Equal(k1[:], unhex(t, "fbeed618 35713366 7c85e08f 7236a8de")) || !bytes.Equal(k2[:], unhex(t, "f7ddac30 6ae266cc f90bc11e e46d513b")) {
		t.Fatalf("subkeys % X, % X", k1, k2)
	}
	msg := unhex(t, "6bc1bee2 2e409f96 e93d7e11 7393172a ae2d8a57 1e03ac9c 9eb76fac 45af8e51"+
		"30c81c46 a35ce411 e5fbc119 1a0a52ef f69f2445 df4f9b17 ad2b417b e66c3710")
	for _, c := range []struct {
		n    int
		want string
	}{
		{0, "bb1d6929 e9593728 7fa37d12 9b756746"},
		{16, "070a16b4 6b4d4144 f79bdd9d d04a287c"},
		{40, "dfa66747 de9ae630 30ca3261 1497c827"},
		{64, "51f0bebf 7e3b9d92 fc497417 79363cfe"},
	} {
		if got := cmac(key, msg[:c.n]); !bytes.Equal(got, unhex(t, c.want)) {
			t.Errorf("CMAC of %d bytes: % X, want %s", c.n, got, c.want)
		}
	}
}

// The KDF: NIST CAVP's SP 800-108 vectors (KBKDF, CAVS 14.4,
// KDFCTR_gen.rsp), [PRF=CMAC_AES128] [CTRLOCATION=MIDDLE_FIXED]
// [RLEN=8_BITS], the shape Amendment D §4.1.5 uses: COUNT=0 (one PRF
// block) and COUNT=10 (two, as for an AES-256 session key).
func TestKDF(t *testing.T) {
	for _, c := range []struct {
		bits               int
		key, before, after string
		want               string
	}{
		{128, "b6e04abd1651f8794d4326f4c684e631",
			"93612f7256c46a3d856d3e951e32dbf15fe11159d0b389ad38d603850fee6d18d22031435ed36ee20da76745fbea4b10fe1e",
			"99322aae605a5f01e32b", "dcb1db87a68762c6b3354779fa590bef"},
		{256, "a239154d967d7c9d852bd99589e1ac1c",
			"5d4cefc0dd8e954fe0f1645f19f8fc4654f88fa08b42eb67be98db3a228cdff00f0f5287fe32fb9a59f626d1984e33d6eacd",
			"a3e27c1764932ce58625", "f69af7108762cfb95a2282c12eb58d914a78369c8f4a91c7850c81c973f704e9"},
	} {
		if got := kdf(unhex(t, c.key), unhex(t, c.before), unhex(t, c.after), c.bits); !bytes.Equal(got, unhex(t, c.want)) {
			t.Errorf("KDF, L=%d: %X, want %s", c.bits, got, c.want)
		}
	}
}

// scp03Trace is a whole SCP03 session from pySim's tests
// (tests/unittests/test_globalplatform.py, osmocom, classes
// SCP03_Test_AES128_11, _03 and _33): key set version 30 with keys
// 000102..0F, 101112..1F, 202122..2F; the commands after EXTERNAL
// AUTHENTICATE are a STORE DATA asking for the EID, then four GET STATUS
// and GET DATA of the four APDU cases.
type scp03Trace struct {
	level                     byte
	initCmd, initRsp, extAuth string
	eidCmd, eidRsp            string
	cases                     [4]string
}

var (
	traceKeys = func(t *testing.T) Keys {
		return Keys{Version: 0x30, ENC: unhex(t, "000102030405060708090a0b0c0d0e0f"),
			MAC: unhex(t, "101112131415161718191a1b1c1d1e1f"), DEK: unhex(t, "202122232425262728292a2b2c2d2e2f")}
	}
	traceEID    = "80E2910006BF3E035C015A00"
	traceEIDRsp = "bf3e125a1089882119900000000000000000000005"
	traceCases  = [4]string{"80F22002", "80ca006600", "80F220020a4f0212345c054f9f70c5", "80f28002024f0000"}
	scp03Traces = []scp03Trace{
		{0x11, "8050300008b13e5f938fc108c400", "000000000000000000003003703eb51047495b249f66c484c1d2ef1948000002",
			"84821100107d5f5826a993ebc89eea24957fa0b3ce", "84e291000ebf3e035c015a558d036518a2829700",
			"bf3e125a1089882119900000000000000000000005971be68992dbbdfa",
			[4]string{"84f220020863a63f8959827fb2", "84ca006608a0c6a4a74166f7ce00", "84f22002124f0212345c054f9f70c52249b50272656536",
				"84f280020a4f00e91443f6dce6b8ed00"}},
		{0x03, "80503000088e1552d0513c60f300", "0000000000000000000030037030760cd2c47c1dd395065fe5ead8a9d7000001",
			"8482030010fd4721a14d9b07003c451d2f8ae6bb21", "84e2910018ca9c00f6713d79bc8baa642bdff51c3f6a4082d3bd9ad26c00",
			traceEIDRsp,
			[4]string{"84f2200208c9811b11f1264cf1", "84ca006608e10ab60b3054798800", "84f22002184e2908bdb48b2315a55482e9e936ca122d6ecfae7d17416e",
				"84f28002180dd10a6b6193e5340b9e77d32d5a179cd710ac2773aefb2800"}},
		{0x33, "8050300008fdf38259a1e0de4400", "000000000000000000003003703b1aca81e821f219081cdc01c26b372d000003",
			"84823300108c36f96bcc00724a4e13ad591d7da3f0", "84e2910018267a85dfe4a98fca6fb0527e0dfecce4914e40401433c87f00",
			"f3ba2b1013aa6224f5e1c138d71805c569e5439b47576260b75fc021b25097cb2e68f8a0144975b9",
			[4]string{"84f2200208ac6a59024bed84cc", "84ca006608409912ad8fb7aed000", "84f22002185f3dafc3ac14c381536a488bf44e06d056df9d74dbd21e5a",
				"84f280021865165105be3373347d0424d4400af2ac393f569ec779389e00"}},
	}
)

// The off-card end against the trace: session keys and card cryptogram
// (the INITIALIZE UPDATE answer checks), host cryptogram and the
// EXTERNAL AUTHENTICATE C-MAC, then C-MAC, C-DECRYPTION, R-MAC and
// R-ENCRYPTION of the commands after it.
func TestHostAgainstTrace(t *testing.T) {
	for _, tr := range scp03Traces {
		initCmd := unhex(t, tr.initCmd)
		h, cmd, err := NewHost(traceKeys(t), initCmd[5:13])
		if err != nil || !bytes.Equal(cmd, initCmd) {
			t.Fatalf("level %02X: INITIALIZE UPDATE % X, %v", tr.level, cmd, err)
		}
		ext, err := h.Authenticate(append(unhex(t, tr.initRsp), 0x90, 0x00), isdR(t), tr.level)
		if err != nil || !bytes.Equal(ext, unhex(t, tr.extAuth)) {
			t.Fatalf("level %02X: EXTERNAL AUTHENTICATE % X, %v", tr.level, ext, err)
		}
		if got, _ := h.Wrap(unhex(t, traceEID)); !bytes.Equal(got, unhex(t, tr.eidCmd)) {
			t.Errorf("level %02X: STORE DATA % X, want %s", tr.level, got, tr.eidCmd)
		}
		got, err := h.Unwrap(append(unhex(t, tr.eidRsp), 0x90, 0x00))
		if err != nil || !bytes.Equal(got, append(unhex(t, traceEIDRsp), 0x90, 0x00)) {
			t.Errorf("level %02X: the answer % X, %v", tr.level, got, err)
		}
		for i, c := range traceCases {
			if got, _ := h.Wrap(unhex(t, c)); !bytes.Equal(got, unhex(t, tr.cases[i])) {
				t.Errorf("level %02X: case %d % X, want %s", tr.level, i+1, got, tr.cases[i])
			}
		}
	}
}

// The card's end against the same trace: its pseudo-random challenge
// from the sequence counter (the trace's card is an eUICC's ISD-R,
// A0000005591010FFFFFFFF8900000100), its answer to INITIALIZE UPDATE,
// the host's EXTERNAL AUTHENTICATE and commands checked and decrypted,
// the answer's R-MAC and R-ENCRYPTION.
func TestCardAgainstTrace(t *testing.T) {
	for _, tr := range scp03Traces {
		rsp := unhex(t, tr.initRsp)
		d := &domain{aid: isdR(t), keys: traceKeys(t), seq: uint32(rsp[31]) - 1}
		initCmd, _ := parseAPDU(unhex(t, tr.initCmd))
		if got := d.initializeUpdate(0, initCmd); !bytes.Equal(got, append(rsp, 0x90, 0x00)) {
			t.Fatalf("level %02X: INITIALIZE UPDATE answered % X, want %s9000", tr.level, got, tr.initRsp)
		}
		ext, _ := parseAPDU(unhex(t, tr.extAuth))
		if got := d.externalAuthenticate(0, ext); !bytes.Equal(got, []byte{0x90, 0x00}) {
			t.Fatalf("level %02X: EXTERNAL AUTHENTICATE answered % X", tr.level, got)
		}
		s := d.sessions[0]
		plain, err := s.unwrap(unhex(t, tr.eidCmd))
		if err != nil || !bytes.Equal(plain, unhex(t, "80E2910006BF3E035C015A00")) {
			t.Fatalf("level %02X: STORE DATA unwrapped % X, %v", tr.level, plain, err)
		}
		want := unhex(t, tr.eidRsp)
		if tr.level&LevelRMAC == 0 {
			want = unhex(t, traceEIDRsp)
		}
		if got := s.wrapAnswer(append(unhex(t, traceEIDRsp), 0x90, 0x00)); !bytes.Equal(got, append(want, 0x90, 0x00)) {
			t.Errorf("level %02X: the answer % X, want %X9000", tr.level, got, want)
		}
		for i, c := range tr.cases {
			if got, err := s.unwrap(unhex(t, c)); err != nil || !bytes.Equal(got, unhex(t, traceCases[i])) {
				t.Errorf("level %02X: case %d unwrapped % X, %v", tr.level, i+1, got, err)
			}
		}
	}
}

func isdR(t *testing.T) []byte { return unhex(t, "A0000005591010FFFFFFFF8900000100") }

// One byte changed fails: in a command (but its logical channel, Lc and
// Le, which the C-MAC does not cover), in the answer to INITIALIZE
// UPDATE (but the key diversification data, the caller's to check), in
// an answer with an R-MAC.
func TestOneByteChanged(t *testing.T) {
	tr := scp03Traces[2]
	cmd := unhex(t, tr.eidCmd)
	for i := range cmd {
		if i == 4 || i == len(cmd)-1 {
			continue
		}
		rsp := unhex(t, tr.initRsp)
		d := &domain{aid: isdR(t), keys: traceKeys(t), seq: uint32(rsp[31]) - 1}
		initCmd, _ := parseAPDU(unhex(t, tr.initCmd))
		d.initializeUpdate(0, initCmd)
		ext, _ := parseAPDU(unhex(t, tr.extAuth))
		d.externalAuthenticate(0, ext)
		bad := append([]byte(nil), cmd...)
		bad[i] ^= 0x10
		if _, err := d.sessions[0].unwrap(bad); !errors.Is(err, ErrSecurity) {
			t.Errorf("byte %d changed: %v", i, err)
		}
	}
	init := append(unhex(t, tr.initRsp), 0x90, 0x00)
	for i := 10; i < len(init)-2; i++ {
		h, _, _ := NewHost(traceKeys(t), unhex(t, tr.initCmd)[5:13])
		bad := append([]byte(nil), init...)
		bad[i] ^= 0x01
		if _, err := h.Authenticate(bad, isdR(t), tr.level); err == nil {
			t.Errorf("INITIALIZE UPDATE's answer, byte %d changed: authenticated", i)
		}
	}
	answer := append(unhex(t, tr.eidRsp), 0x90, 0x00)
	for i := range answer[:len(answer)-2] {
		h, _, _ := NewHost(traceKeys(t), unhex(t, tr.initCmd)[5:13])
		h.Authenticate(append(unhex(t, tr.initRsp), 0x90, 0x00), isdR(t), tr.level)
		h.Wrap(unhex(t, traceEID))
		bad := append([]byte(nil), answer...)
		bad[i] ^= 0x80
		if _, err := h.Unwrap(bad); !errors.Is(err, ErrSecurity) {
			t.Errorf("answer byte %d changed: %v", i, err)
		}
	}
}

func TestKeySetData(t *testing.T) {
	k := traceKeys(t)
	dek := unhex(t, "404142434445464748494a4b4c4d4e4f")
	data := KeySetData(k, dek)
	if len(data) != 1+3*(3+16+4) || bytes.Contains(data, k.ENC) || bytes.Contains(data, k.DEK) {
		t.Fatalf("% X", data)
	}
	got, err := readKeySet(data, dek)
	if err != nil || got.Version != 0x30 || !bytes.Equal(got.ENC, k.ENC) || !bytes.Equal(got.MAC, k.MAC) || !bytes.Equal(got.DEK, k.DEK) {
		t.Fatalf("%+v, %v", got, err)
	}
	if _, err := readKeySet(data, k.ENC); !errors.Is(err, ErrSecurity) {
		t.Fatalf("read with another DEK: %v", err)
	}
}
