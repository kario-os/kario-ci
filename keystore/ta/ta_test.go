package ta

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	header     = "../../tee/ta/kario/include/kario_ta.h"
	makefile   = "../../tee/ta/kario/Makefile"
	source     = "../../tee/ta/kario/kario_ta.c"
	properties = "../../tee/ta/kario/user_ta_header_defines.h"
)

// The TA's header and this package are one protocol in two languages.
func TestHeaderMatches(t *testing.T) {
	b, err := os.ReadFile(header)
	if err != nil {
		t.Fatal(err)
	}
	text := regexp.MustCompile(`\\\n`).ReplaceAllString(string(b), " ")
	defs := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^#define[ \t]+(KARIO_TA_\w+)[ \t]+(.+)$`).FindAllStringSubmatch(text, -1) {
		defs[m[1]] = strings.TrimSpace(m[2])
	}
	num := func(name string) int64 {
		t.Helper()
		v, ok := defs[name]
		if !ok {
			t.Fatalf("%s: no %s", header, name)
		}
		n, err := strconv.ParseInt(v, 0, 64)
		if err != nil {
			t.Fatalf("%s: %s is %q", header, name, v)
		}
		return n
	}
	for name, want := range map[string]int64{
		"KARIO_TA_PROTOCOL":         Protocol,
		"KARIO_TA_CMD_VERSION":      CmdVersion,
		"KARIO_TA_CMD_GENERATE":     CmdGenerate,
		"KARIO_TA_CMD_PUBLIC_KEY":   CmdPublicKey,
		"KARIO_TA_CMD_SIGN":         CmdSign,
		"KARIO_TA_CMD_DELETE":       CmdDelete,
		"KARIO_TA_CMD_STATEMENT":    CmdStatement,
		"KARIO_TA_ALG_P256":         int64(P256),
		"KARIO_TA_ALG_ED25519":      int64(Ed25519),
		"KARIO_TA_KEY_DEVICE":       KeyDevice,
		"KARIO_TA_KEY_SELFTEST":     KeySelftest,
		"KARIO_TA_MSG_MAX":          MsgMax,
		"KARIO_TA_P256_PUB_LEN":     int64(P256.PubLen()),
		"KARIO_TA_ED25519_PUB_LEN":  int64(Ed25519.PubLen()),
		"KARIO_TA_SIG_LEN":          SigLen,
		"KARIO_TA_STATEMENT_IN_MAX": StatementInMax,
		"KARIO_TA_CMD_DATA_NEW":     CmdDataNew,
		"KARIO_TA_CMD_DATA_UNWRAP":  CmdDataUnwrap,
		"KARIO_TA_CMD_DATA_REWRAP":  CmdDataRewrap,
		"KARIO_TA_CMD_DATA_RETIRE":  CmdDataRetire,
		"KARIO_TA_CMD_DATA_DESTROY": CmdDataDestroy,
		"KARIO_TA_CMD_PIN_ENROLL":   CmdPINEnroll,
		"KARIO_TA_CMD_PIN_CHECK":    CmdPINCheck,
		"KARIO_TA_CMD_PIN_TRIES":    CmdPINTries,
		"KARIO_TA_CMD_PIN_FORGET":   CmdPINForget,
		"KARIO_TA_CMD_STATEMENT_V1": CmdStatementV1,
		"KARIO_TA_DATA_DOM_LEN":     DataDomLen,
		"KARIO_TA_DATA_VERSION":     DataVersion,
		"KARIO_TA_DATA_FLAG_PIN":    DataFlagPIN,
		"KARIO_TA_DATA_HEAD_LEN":    DataHeadLen,
		"KARIO_TA_DATA_WRAP_AT":     DataWrapAt,
		"KARIO_TA_DATA_WRAP_LEN":    DataWrapLen,
		"KARIO_TA_DATA_BLOB_LEN":    DataBlobLen,
		"KARIO_TA_DATA_KEY_LEN":     DataKeyLen,
		"KARIO_TA_DATA_ID_LEN":      DataIDLen,
		"KARIO_TA_DATA_PIN_LEN":     DataPINLen,
		"KARIO_TA_DATA_CLASS_MAX":   DataClassMax,
	} {
		if got := num(name); got != want {
			t.Errorf("%s is %d, the Go side's %d", name, got, want)
		}
	}
	for name, want := range map[string]string{"KARIO_TA_UUID_STR": UUID, "KARIO_TA_STATEMENT_TAG": StatementTag, "KARIO_TA_STATEMENT_V0": StatementV0,
		"KARIO_TA_STATEMENT_V1": StatementV1, "KARIO_TA_DATA_DOM": DataDomLabel, "KARIO_TA_PIN_LABEL": PINLabel} {
		if got := defs[name]; got != strconv.Quote(want) {
			t.Errorf("%s is %s, want %q", name, got, want)
		}
	}
	// TEE_UUID's fields: time low, mid, high and version, then 8 bytes.
	raw, err := hex.DecodeString(strings.ReplaceAll(UUID, "-", ""))
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("{ 0x%x, 0x%x, 0x%x, { ", raw[:4], raw[4:6], raw[6:8])
	for i, c := range raw[8:] {
		if i > 0 {
			want += ", "
		}
		want += fmt.Sprintf("0x%02x", c)
	}
	want += " } }"
	if got := strings.Join(strings.Fields(defs["KARIO_TA_UUID"]), " "); got != want {
		t.Errorf("KARIO_TA_UUID is %s, want %s", got, want)
	}
	mk, err := os.ReadFile(makefile)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^BINARY[ \t]*=[ \t]*(\S+)$`).FindSubmatch(mk)
	if m == nil || string(m[1]) != UUID {
		t.Errorf("%s: BINARY is not the TA's UUID %s", makefile, UUID)
	}
	props, err := os.ReadFile(properties)
	if err != nil {
		t.Fatal(err)
	}
	want = strconv.Quote(fmt.Sprintf("%d.%d", Protocol>>16, Protocol&0xffff))
	if v := regexp.MustCompile(`(?m)^#define TA_VERSION (.+)$`).FindSubmatch(props); v == nil || string(v[1]) != want {
		t.Errorf("%s: TA_VERSION is not %s, the protocol's", properties, want)
	}
}

// clientUUID is the identity Linux's TEE driver gives a TEEC_LOGIN_USER
// client whose effective uid is uid (tee_session_calc_client_uuid): the
// name-based UUID, version 5 (SHA-1, RFC 4122), of name and the uid in
// hex, in the namespace ns.
func clientUUID(ns []byte, name string, uid uint32) string {
	h := sha1.New()
	h.Write(ns)
	fmt.Fprintf(h, "%s%x", name, uid)
	b := h.Sum(nil)[:16]
	b[6] = b[6]&0x0f | 0x50
	b[8] = b[8]&0x3f | 0x80
	x := hex.EncodeToString(b)
	return x[:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:]
}

// The TA tells its clients by the identity Linux's TEE driver gives a
// TEEC_LOGIN_USER session: the header's namespace and name are the
// kernel's, and give the UUIDs Python's uuid.uuid5 gives for root,
// phone-keystored and nobody. The TA derives them as the kernel does,
// opens sessions for root and phone-keystored alone, refuses
// phone-keystored RootOnly's commands before anything else, and takes
// phone-keystored's uid from its build only.
func TestClientCheck(t *testing.T) {
	b, err := os.ReadFile(header)
	if err != nil {
		t.Fatal(err)
	}
	text := regexp.MustCompile(`\\\n`).ReplaceAllString(string(b), " ")
	def := func(name string) string {
		t.Helper()
		m := regexp.MustCompile(`(?m)^#define[ \t]+` + name + `[ \t]+(.+)$`).FindStringSubmatch(text)
		if m == nil {
			t.Fatalf("%s: no %s", header, name)
		}
		return strings.TrimSpace(m[1])
	}
	if got := def("KARIO_TA_CLIENT_USER"); got != `"uid="` {
		t.Errorf("KARIO_TA_CLIENT_USER is %s, the kernel's \"uid=\"", got)
	}
	var ns []byte
	for _, m := range regexp.MustCompile(`0x([0-9a-f]{2})\b`).FindAllStringSubmatch(def("KARIO_TA_CLIENT_NS"), -1) {
		c, _ := hex.DecodeString(m[1])
		ns = append(ns, c...)
	}
	if got := hex.EncodeToString(ns); got != "58ac9ca020864683a1b8ec4bc08e01b6" {
		t.Errorf("KARIO_TA_CLIENT_NS is %s, not the kernel's tee_client_uuid_ns", got)
	}
	for uid, want := range map[uint32]string{0: rootUUID, 9821: keystoredUUID, 65534: nobodyUUID} {
		if got := clientUUID(ns, "uid=", uid); got != want {
			t.Errorf("uid %d: %s, want %s", uid, got, want)
		}
	}
	var root int64
	for _, m := range regexp.MustCompile(`1U << (KARIO_TA_CMD_\w+)`).FindAllStringSubmatch(def("KARIO_TA_ROOT_ONLY"), -1) {
		n, err := strconv.ParseInt(def(m[1]), 0, 64)
		if err != nil {
			t.Fatal(err)
		}
		root |= 1 << n
	}
	if root != RootOnly {
		t.Errorf("KARIO_TA_ROOT_ONLY is %#x, the Go side's %#x", root, RootOnly)
	}

	src, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	body := func(sig string) string {
		t.Helper()
		m := regexp.MustCompile(`(?ms)^` + regexp.QuoteMeta(sig) + `[^{]*\{\n(.*?)^\}`).FindStringSubmatch(string(src))
		if m == nil {
			t.Fatalf("%s: no %s", source, sig)
		}
		return m[1]
	}
	id := body("static TEE_Result user_identity(uint32_t uid, TEE_UUID *out)")
	for _, want := range []string{"KARIO_TA_CLIENT_NS", "KARIO_TA_CLIENT_USER", "TEE_ALG_SHA1", "((h[6] & 0x0f) | 0x50) << 8", "(h[8] & 0x3f) | 0x80",
		"out->timeLow = ((uint32_t)h[0] << 24)"} {
		if !strings.Contains(id, want) {
			t.Errorf("%s: user_identity has no %s:\n%s", source, want, id)
		}
	}
	of := body("static TEE_Result client_of(const TEE_Identity *who, uintptr_t *client)")
	for _, want := range []string{"static const uint32_t uids[] = { 0, KARIO_TA_KEYSTORED_UID };",
		"static const uintptr_t clients[] = { CLIENT_ROOT, CLIENT_KEYSTORED };",
		"if (who->login != TEE_LOGIN_USER)\n\t\treturn TEE_ERROR_ACCESS_DENIED;"} {
		if !strings.Contains(of, want) {
			t.Errorf("%s: client_of has no %q:\n%s", source, want, of)
		}
	}
	if !strings.HasSuffix(strings.TrimSpace(of), "return TEE_ERROR_ACCESS_DENIED;") {
		t.Errorf("%s: client_of does not refuse every other client:\n%s", source, of)
	}
	open := body("TEE_Result TA_OpenSessionEntryPoint(")
	check, set := strings.Index(open, "res = client_of(&who, &client);\n\tif (res != TEE_SUCCESS)\n\t\treturn res;"), strings.Index(open, "*session = (void *)client;")
	if check < 0 || set < check || strings.Count(open, "return TEE_SUCCESS;") != 1 || strings.Index(open, "return TEE_SUCCESS;") < set {
		t.Errorf("%s: TA_OpenSessionEntryPoint opens a session client_of did not name:\n%s", source, open)
	}
	invoke := body("TEE_Result TA_InvokeCommandEntryPoint(")
	refuse := "if ((uintptr_t)session == CLIENT_KEYSTORED && cmd < 32 &&\n\t    (KARIO_TA_ROOT_ONLY & (1U << cmd)))\n\t\treturn TEE_ERROR_ACCESS_DENIED;"
	if i := strings.Index(invoke, refuse); i < 0 || strings.Contains(invoke[:i], "if (") || strings.Contains(invoke[:i], "return") {
		t.Errorf("%s: TA_InvokeCommandEntryPoint does not refuse phone-keystored KARIO_TA_ROOT_ONLY first:\n%s", source, invoke)
	}
	for _, f := range []string{header, source, makefile, "../../tee/ta/kario/sub.mk", "../../tee/ta/kario/user_ta_header_defines.h"} {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if regexp.MustCompile(`(?m)#[ \t]*define[ \t]+KARIO_TA_KEYSTORED_UID\b|^[ \t]*(override[ \t]+)?KARIO_TA_KEYSTORED_UID[ \t]*[:?+]?=[^=]`).Match(raw) {
			t.Errorf("%s gives KARIO_TA_KEYSTORED_UID a value: the build passes it", f)
		}
	}
	sub, err := os.ReadFile("../../tee/ta/kario/sub.mk")
	if err != nil {
		t.Fatal(err)
	}
	mk, err := os.ReadFile(makefile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sub), "cppflags-y += -DKARIO_TA_KEYSTORED_UID=$(KARIO_TA_KEYSTORED_UID)\n") ||
		!strings.Contains(string(mk), "ifeq ($(KARIO_TA_KEYSTORED_UID),)\n$(error ") {
		t.Errorf("the TA's build does not require and pass KARIO_TA_KEYSTORED_UID:\n%s\n%s", sub, mk)
	}
}

// The identities Python's uuid.uuid5 (RFC 4122) gives "uid=0", "uid=265d"
// and "uid=fffe" in the kernel's namespace.
const (
	rootUUID      = "ef0180a3-13f3-5d1c-b7f5-888c0e21059a"
	keystoredUUID = "460f1425-6f26-5031-b339-26a8eac42508"
	nobodyUUID    = "38a74241-5cff-5d47-aadb-674ee89bf466"
)

// A blob's layout: the head, a 12-byte nonce, the sealed key, a 16-byte
// tag; the wrap the head's last bytes.
func TestDataLayout(t *testing.T) {
	if DataHeadLen+12+DataKeyLen+16 != DataBlobLen || DataWrapAt+DataWrapLen != DataHeadLen || DataWrapAt != 2+16+4 {
		t.Errorf("head %d, wrap at %d (%d bytes), blob %d", DataHeadLen, DataWrapAt, DataWrapLen, DataBlobLen)
	}
}

// The schedule of the waits after wrong PINs is one in the TA and in
// phone-keystored: the header's KARIO_TA_PIN_WAITS is PINWaits, the
// owner's to change, from the fewest tries, in whole seconds.
func TestPINWaits(t *testing.T) {
	b, err := os.ReadFile(header)
	if err != nil {
		t.Fatal(err)
	}
	text := regexp.MustCompile(`\\\n`).ReplaceAllString(string(b), " ")
	m := regexp.MustCompile(`(?m)^#define[ \t]+KARIO_TA_PIN_WAITS[ \t]+(.+)$`).FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("%s: no KARIO_TA_PIN_WAITS", header)
	}
	var got []PINWait
	for _, e := range regexp.MustCompile(`\{\s*(\d+),\s*(\d+)\s*\}`).FindAllStringSubmatch(m[1], -1) {
		n, _ := strconv.Atoi(e[1])
		s, _ := strconv.Atoi(e[2])
		got = append(got, PINWait{n, time.Duration(s) * time.Second})
	}
	if fmt.Sprint(got) != fmt.Sprint(PINWaits) {
		t.Errorf("KARIO_TA_PIN_WAITS is %v, PINWaits %v", got, PINWaits)
	}
	for i, w := range PINWaits {
		if w.Wait%time.Second != 0 || w.Wait <= 0 || i > 0 && (w.Tries <= PINWaits[i-1].Tries || w.Wait < PINWaits[i-1].Wait) {
			t.Errorf("PINWaits[%d] = %v: not whole seconds, growing with the tries", i, w)
		}
	}
	if PINDelay(PINWaits[0].Tries-1) != 0 || PINDelay(PINWaits[0].Tries) != PINWaits[0].Wait || PINDelay(1<<30) != PINWaits[len(PINWaits)-1].Wait {
		t.Error("PINDelay does not read PINWaits")
	}
}

// taSource is the TA's source; its body is the body of the function
// whose definition begins with sig.
func taSource(t *testing.T) (src string, body func(sig string) string) {
	t.Helper()
	b, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	src = string(b)
	return src, func(sig string) string {
		t.Helper()
		m := regexp.MustCompile(`(?ms)^` + regexp.QuoteMeta(sig) + `[^{]*\{\n(.*?)^\}`).FindStringSubmatch(src)
		if m == nil {
			t.Fatalf("%s: no %s", source, sig)
		}
		return m[1]
	}
}

// inOrder fails t unless code, the TA's function name's, has calls in
// that order.
func inOrder(t *testing.T, name, code string, calls ...string) {
	t.Helper()
	at := -1
	for _, c := range calls {
		i := strings.Index(code, c)
		if i <= at {
			t.Errorf("%s: %s has no %q after %q:\n%s", source, name, c, calls, code)
			return
		}
		at = i
	}
}

// The TA counts a PIN's try, and writes the count, before it checks the
// PIN: a blob's once its wrap is there (a retired one is no try) and
// before its key is derived and the tag checked, PIN_CHECK's before the
// verifier is computed and compared; a right one clears it afterwards,
// and nothing else does (PIN_FORGET keeps a count). A restart restarts
// the wait (the TEE's time before the last try's).
func TestPINCountedBeforeTheCheck(t *testing.T) {
	_, body := taSource(t)
	inOrder(t, "open_blob", body("static TEE_Result open_blob("), "wrap_secret(w, w->blob)", "pin_try(w, &r, PIN_KEYS)", "wrap_key(", "unseal(w)", "pin_right(w, &r)")
	inOrder(t, "pin_check", body("static TEE_Result pin_check("), "pin_load(", "res = pin_try(w, &r, PIN_VERIFIER);", "pin_verifier(w, v)", "same_secret(", "pin_right(w, &r)")
	try := body("static TEE_Result pin_try(")
	inOrder(t, "pin_try", try, "pin_load(w, r, &wait)", "if (wait)\n\t\treturn TEE_ERROR_ACCESS_DENIED;", "r->failures++", "return pin_write(w, r);")
	inOrder(t, "pin_load", body("static TEE_Result pin_load("), "if (now < r->at) {\n\t\tr->at = now;\n\t\t*wait = d;\n\t\treturn pin_write(w, r);")
	for _, cmd := range []string{"pin_enroll", "pin_tries", "pin_forget"} {
		if strings.Contains(body("static TEE_Result "+cmd+"("), "pin_right(") {
			t.Errorf("%s: %s clears the count", source, cmd)
		}
	}
	if f := body("static TEE_Result pin_forget("); strings.Contains(f, "failures =") || strings.Contains(f, "at =") {
		t.Errorf("%s: pin_forget changes the count:\n%s", source, f)
	}
}

// A domain's PIN record counts the tries of its verifier or of its keys
// under a PIN, never of both (protocol 1.6): else phone-keystored's user
// would enroll a verifier it knows where a key's wrong PINs are counted
// and clear the count with a right PIN_CHECK of it. pin_try refuses a
// try of the other kind (TEE_ERROR_ACCESS_CONFLICT) before the wait,
// counting or checking anything, then marks the record its own kind's; a
// key goes under a PIN (wrap: DATA_NEW, DATA_REWRAP) only after pin_keys
// refused a verifier's record and marked it the keys'; PIN_ENROLL and
// PIN_FORGET refuse the keys' record before they compute, write or delete
// anything; and no other code sets the marks.
func TestPINCountOneKind(t *testing.T) {
	src, body := taSource(t)
	const conflict = "\tres = TEE_ERROR_ACCESS_CONFLICT;"
	inOrder(t, "pin_try", body("static TEE_Result pin_try("), "pin_load(w, r, &wait)",
		"if (r->flags & (PIN_VERIFIER | PIN_KEYS) & ~kind)\n\t\treturn TEE_ERROR_ACCESS_CONFLICT;", "if (wait)", "r->flags |= kind;", "r->failures++", "pin_write(w, r)")
	if n := strings.Count(src, "pin_try("); n != 3 {
		t.Errorf("%s: pin_try named %d times, want its definition, open_blob's try (PIN_KEYS) and pin_check's (PIN_VERIFIER)", source, n)
	}
	inOrder(t, "pin_keys", body("static TEE_Result pin_keys("), "pin_read(w, &r)", "if (res == TEE_SUCCESS && (r.flags & PIN_VERIFIER)) {\n\t"+conflict,
		"} else if (res == TEE_SUCCESS && !(r.flags & PIN_KEYS)) {\n\t\tr.flags |= PIN_KEYS;\n\t\tres = pin_write(w, &r);")
	inOrder(t, "wrap", body("static TEE_Result wrap("), "res = len ? pin_keys(w) : TEE_SUCCESS;", "res = new_wrap(w, w->head);", "wrap_key(", "seal(w)")
	inOrder(t, "pin_enroll", body("static TEE_Result pin_enroll("), "pin_read(w, &r)", "if (res == TEE_SUCCESS && (r.flags & PIN_KEYS))\n\t"+conflict,
		"pin_verifier(w, r.verifier)", "r.flags |= PIN_VERIFIER;", "pin_write(w, &r)")
	inOrder(t, "pin_forget", body("static TEE_Result pin_forget("), "pin_read(w, &r)", "if (res == TEE_SUCCESS && (r.flags & PIN_KEYS)) {\n\t"+conflict,
		"} else if (res == TEE_SUCCESS && !r.failures) {", "destroy_pin(w)", "pin_write(w, &r)")
	for set, n := range map[string]int{"flags |= PIN_VERIFIER": 1, "flags |= PIN_KEYS": 1, "flags |= kind": 1, "flags = ": 1} {
		if got := strings.Count(src, set); got != n {
			t.Errorf("%s: %q %d times, want %d", source, set, got, n)
		}
	}
}

// The device key, once made, stays: the TA's DELETE refuses it before it
// opens or deletes anything, no other code of the TA deletes an object but
// destroy_wrap, which deletes a data key's wrap only (WRAP_PREFIX, which
// no key's object ID begins with; DATA_RETIRE's and DATA_DESTROY's sweep
// deletes through it alone), and destroy_pin, which deletes the PIN
// record of DATA_DESTROY's domain (PIN_PREFIX, which no other object's
// ID begins with) once its sweep destroyed every wrap, and PIN_FORGET's
// where it counts no wrong try; and GENERATE never overwrites one.
func TestDeleteKeepsTheDeviceKey(t *testing.T) {
	b, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	m := regexp.MustCompile(`(?ms)^static TEE_Result delete_key\([^)]*uint32_t key\)\n\{\n(.*?)^\}`).FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("%s: no delete_key(..., uint32_t key)", source)
	}
	body := m[1]
	refused := regexp.MustCompile(`\bif \(key == KARIO_TA_KEY_DEVICE\)\s+return TEE_ERROR_ACCESS_DENIED;`).FindStringIndex(body)
	if refused == nil {
		t.Fatalf("%s: delete_key does not refuse KARIO_TA_KEY_DEVICE with TEE_ERROR_ACCESS_DENIED:\n%s", source, body)
	}
	const del = "TEE_CloseAndDeletePersistentObject"
	for _, call := range []string{"open_key(", del} {
		if i := strings.Index(body, call); i >= 0 && i < refused[0] {
			t.Errorf("%s: delete_key calls %s before it refuses the device key", source, call)
		}
	}
	w := regexp.MustCompile(`(?ms)^static TEE_Result destroy_wrap\(const char \*id\)\n\{\n(.*?)^\}`).FindStringSubmatch(src)
	if w == nil {
		t.Fatalf("%s: no destroy_wrap(const char *id)", source)
	}
	checked := regexp.MustCompile(`\bif \(TEE_MemCompare\(id, WRAP_PREFIX, WRAP_PREFIX_LEN\) != 0\)\s+return TEE_ERROR_BAD_PARAMETERS;`).FindStringIndex(w[1])
	if checked == nil || strings.Index(w[1], "TEE_OpenPersistentObject") < checked[0] {
		t.Errorf("%s: destroy_wrap opens an object before it checks WRAP_PREFIX:\n%s", source, w[1])
	}
	prefix := regexp.MustCompile(`(?m)^#define WRAP_PREFIX "([^"]+)"$`).FindStringSubmatch(src)
	if prefix == nil {
		t.Fatalf("%s: no WRAP_PREFIX", source)
	}
	pinPrefix := regexp.MustCompile(`(?m)^#define PIN_PREFIX "([^"]+)"$`).FindStringSubmatch(src)
	if pinPrefix == nil {
		t.Fatalf("%s: no PIN_PREFIX", source)
	}
	for _, id := range regexp.MustCompile(`"(kario\.[a-z0-9.]+)"`).FindAllStringSubmatch(src, -1) {
		for _, p := range []string{prefix[1], pinPrefix[1]} {
			if id[1] != prefix[1] && id[1] != pinPrefix[1] && strings.HasPrefix(id[1], p) {
				t.Errorf("%s: the object %s begins with %q", source, id[1], p)
			}
		}
	}
	if strings.HasPrefix(prefix[1], pinPrefix[1]) || strings.HasPrefix(pinPrefix[1], prefix[1]) {
		t.Errorf("%s: WRAP_PREFIX %q and PIN_PREFIX %q", source, prefix[1], pinPrefix[1])
	}
	p := regexp.MustCompile(`(?ms)^static TEE_Result destroy_pin\(const struct data_work \*w\)\n\{\n(.*?)^\}`).FindStringSubmatch(src)
	if p == nil {
		t.Fatalf("%s: no destroy_pin(const struct data_work *w)", source)
	}
	if named := regexp.MustCompile(`\bpin_obj\(w, id\);`).FindStringIndex(p[1]); named == nil || strings.Index(p[1], "TEE_OpenPersistentObject") < named[0] ||
		!strings.Contains(src, "static void pin_obj(const struct data_work *w, char *out)\n{\n\tTEE_MemMove(out, PIN_PREFIX, PIN_PREFIX_LEN);") {
		t.Errorf("%s: destroy_pin deletes another object than the domain's PIN record:\n%s", source, p[1])
	}
	d := regexp.MustCompile(`(?ms)^static TEE_Result data_destroy\(struct data_work \*w, TEE_Param p\[4\]\)\n\{\n(.*?)^\}`).FindStringSubmatch(src)
	f := regexp.MustCompile(`(?ms)^static TEE_Result pin_forget\(struct data_work \*w, TEE_Param p\[4\]\)\n\{\n(.*?)^\}`).FindStringSubmatch(src)
	if d == nil || !strings.Contains(d[1], "res = sweep(w, NULL);\n\tif (res == TEE_SUCCESS)\n\t\tres = destroy_pin(w);") ||
		f == nil || !strings.Contains(f[1], "if (res == TEE_SUCCESS && !r.failures) {\n\t\tres = destroy_pin(w);") || strings.Count(src, "destroy_pin(") != 3 {
		t.Errorf("%s: a PIN record deleted elsewhere than after DATA_DESTROY's sweep and by PIN_FORGET where it counts no wrong try", source)
	}
	if n, in := strings.Count(src, del), strings.Count(body, del)+strings.Count(w[1], del)+strings.Count(p[1], del); n != in {
		t.Errorf("%s: %d calls of %s outside delete_key, destroy_wrap and destroy_pin", source, n-in, del)
	}
	if strings.Contains(src, "TEE_DATA_FLAG_OVERWRITE") {
		t.Errorf("%s: an object created with TEE_DATA_FLAG_OVERWRITE replaces the key it names", source)
	}
	s := regexp.MustCompile(`(?ms)^static TEE_Result sweep\(struct data_work \*w, const char \*keep\)\n\{\n(.*?)^\}`).FindStringSubmatch(src)
	if s == nil {
		t.Fatalf("%s: no sweep(struct data_work *w, const char *keep)", source)
	}
	if !strings.Contains(s[1], "TEE_MemCompare(id, dom, WRAP_DOM_LEN) == 0") || !strings.Contains(s[1], "res = destroy_wrap(found[i]);") {
		t.Errorf("%s: sweep deletes other than its domain's wraps, through destroy_wrap:\n%s", source, s[1])
	}
}

// SIGN refuses whatever begins with the tag before it signs, so both
// statements' versions are STATEMENT's and STATEMENT_V1's alone; the
// dispatcher hands STATEMENT_V1 to statement as v1, which alone puts in
// the P-256 device key.
func TestSignRefusesStatements(t *testing.T) {
	for _, v := range []string{StatementV0, StatementV1} {
		if !strings.HasPrefix(v, StatementTag) {
			t.Errorf("%q does not begin with the tag SIGN refuses, %q", v, StatementTag)
		}
	}
	b, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	body := func(sig string) string {
		t.Helper()
		m := regexp.MustCompile(`(?ms)^` + regexp.QuoteMeta(sig) + `[^{]*\{\n(.*?)^\}`).FindStringSubmatch(src)
		if m == nil {
			t.Fatalf("%s: no %s", source, sig)
		}
		return m[1]
	}
	sign := body("static TEE_Result sign(const struct alg *a, uint32_t key, const TEE_Param *msg,")
	refused := strings.Index(sign, "if (len >= sizeof(tag) - 1 &&\n\t    TEE_MemCompare(m, tag, sizeof(tag) - 1) == 0)\n\t\tres = TEE_ERROR_ACCESS_DENIED;\n\telse\n\t\tres = sign_bytes(")
	if !strings.Contains(sign, "static const char tag[] = KARIO_TA_STATEMENT_TAG;") || refused < 0 || strings.Count(sign, "sign_bytes(") != 1 {
		t.Errorf("%s: sign does not refuse every message beginning with KARIO_TA_STATEMENT_TAG before it signs:\n%s", source, sign)
	}
	st := body("static TEE_Result statement(const TEE_Param *in, TEE_Param *out,")
	for _, want := range []string{"const char *tag = v1 ? v1_tag : v0_tag;", "if (res == TEE_SUCCESS && v1)\n\t\tres = p256_device(p256, &p256_len);",
		"if (v1) {\n\t\tn += base64(p256, p256_len, s + n);\n\t\ts[n++] = '|';\n\t}\n\tuuid_str(&uuid, s + n);"} {
		if !strings.Contains(st, want) {
			t.Errorf("%s: statement has no %q:\n%s", source, want, st)
		}
	}
	if !strings.Contains(body("TEE_Result TA_InvokeCommandEntryPoint("), "return statement(&p[0], &p[1], &p[2],\n\t\t\t\t cmd == KARIO_TA_CMD_STATEMENT_V1);") {
		t.Errorf("%s: the dispatcher does not hand STATEMENT_V1 to statement as v1", source)
	}
	p := body("static TEE_Result p256_device(uint8_t *pub, size_t *len)")
	if !strings.Contains(p, "open_key(a, KARIO_TA_KEY_DEVICE, 0, &obj);\n\tif (res == TEE_ERROR_ITEM_NOT_FOUND)\n\t\treturn TEE_SUCCESS;") {
		t.Errorf("%s: p256_device states another key than the P-256 device key, or none where the TA has one:\n%s", source, p)
	}
}

// The TA keeps every object in the TEE's RPMB storage, which a factory
// reset that makes the data partition anew does not reach, and reads
// nothing from OP-TEE's REE FS there: every storage call names STORAGE,
// TEE_STORAGE_PRIVATE_RPMB, and no code names another storage.
func TestStorageRPMB(t *testing.T) {
	b, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	code := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(b), "")
	if !regexp.MustCompile(`(?m)^#define STORAGE TEE_STORAGE_PRIVATE_RPMB$`).MatchString(code) {
		t.Errorf("%s: STORAGE is not TEE_STORAGE_PRIVATE_RPMB", source)
	}
	if m := regexp.MustCompile(`\bTEE_STORAGE_(PRIVATE|PRIVATE_REE|PRIVATE_RPMB)\b`).FindAllString(code, -1); len(m) != 1 {
		t.Errorf("%s: storages named outside STORAGE: %q", source, m)
	}
	calls := regexp.MustCompile(`\b(TEE_OpenPersistentObject|TEE_CreatePersistentObject)\(\s*(\w+),`).FindAllStringSubmatch(code, -1)
	calls = append(calls, regexp.MustCompile(`\b(TEE_StartPersistentObjectEnumerator)\(\s*\w+,\s*(\w+)\)`).FindAllStringSubmatch(code, -1)...)
	if len(calls) < 6 {
		t.Fatalf("%s: %d storage calls found", source, len(calls))
	}
	for _, c := range calls {
		if c[2] != "STORAGE" {
			t.Errorf("%s: %s in %s", source, c[1], c[2])
		}
	}
}

func TestAlgNames(t *testing.T) {
	for _, a := range []Alg{P256, Ed25519} {
		if got, err := ParseAlg(a.String()); err != nil || got != a {
			t.Errorf("ParseAlg(%q) = %v, %v", a.String(), got, err)
		}
	}
	if _, err := ParseAlg("rsa"); err == nil {
		t.Error("ParseAlg took rsa")
	}
	if !Offers(1<<P256|1<<Ed25519, Ed25519) || Offers(1<<P256, Ed25519) || Offers(^uint32(0), 40) {
		t.Error("Offers reads the wrong bits")
	}
}

// p256Sig is a signature as the TA returns it: r and s of 32 bytes each.
func p256Sig(t *testing.T, k *ecdsa.PrivateKey, msg []byte) []byte {
	t.Helper()
	h := sha256.Sum256(msg)
	r, s, err := ecdsa.Sign(rand.Reader, k, h[:])
	if err != nil {
		t.Fatal(err)
	}
	sig := make([]byte, SigLen)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return sig
}

func TestVerifyP256(t *testing.T) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := k.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("kario-tee-selftest|p256")
	sig := p256Sig(t, k, msg)
	if err := Verify(P256, pub, msg, sig); err != nil {
		t.Fatalf("a good signature: %v", err)
	}
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	otherPub, _ := other.PublicKey.Bytes()
	bad := append([]byte(nil), sig...)
	bad[10] ^= 1
	offCurve := append([]byte(nil), pub...)
	offCurve[64] ^= 1
	for _, c := range []struct {
		name          string
		pub, msg, sig []byte
		want          string
	}{
		{"another message", pub, []byte("kario-tee-selftest|p257"), sig, "does not verify"},
		{"another key", otherPub, msg, sig, "does not verify"},
		{"a changed signature", pub, msg, bad, "does not verify"},
		{"a point off the curve", offCurve, msg, sig, "p256: "},
		{"a compressed key", pub[:33], msg, sig, "a 33-byte public key, want 65"},
		{"an ASN.1 signature", pub, msg, append(sig, 0), "a 65-byte signature, want 64"},
	} {
		if err := Verify(P256, c.pub, c.msg, c.sig); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

func TestVerifyEd25519(t *testing.T) {
	pub, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	msg := make([]byte, MsgMax)
	sig := ed25519.Sign(k, msg)
	if err := Verify(Ed25519, pub, msg, sig); err != nil {
		t.Fatalf("a good signature: %v", err)
	}
	if err := Verify(Ed25519, pub, msg[1:], sig); err == nil || !strings.Contains(err.Error(), "does not verify") {
		t.Errorf("another message: %v", err)
	}
	if err := Verify(P256, pub, msg, sig); err == nil || !strings.Contains(err.Error(), "a 32-byte public key, want 65") {
		t.Errorf("an Ed25519 key as P-256: %v", err)
	}
	if err := Verify(Alg(3), pub, msg, sig); err == nil || !strings.Contains(err.Error(), "no algorithm 3") {
		t.Errorf("no such algorithm: %v", err)
	}
}
