package account_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/account"
	"github.com/kario-os/kario/account/accounttest"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/licence"
)

func newServer(t *testing.T) (*accounttest.Server, *account.Client) {
	t.Helper()
	srv := accounttest.New()
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return srv, &account.Client{Server: ts.URL}
}

func wrong(code string) string {
	if code == "000000" {
		return "111111"
	}
	return "000000"
}

// A code to the address, the code back: the phone's own password, named
// after it, which signs in until the phone signs out with it.
func TestSignInAndOut(t *testing.T) {
	srv, c := newServer(t)
	srv.AddAccount("lucy@example.com", 0)
	ctx := context.Background()
	sent, err := c.RequestCode(ctx, " Lucy@Example.com ")
	if err != nil || sent.Sent != "email" || sent.ExpiresIn != int(account.CodeTTL.Seconds()) {
		t.Fatalf("code: %+v %v", sent, err)
	}
	code := srv.LastCode("lucy@example.com")
	if !regexp.MustCompile(`^[0-9]{6}$`).MatchString(code) {
		t.Fatalf("code %q", code)
	}
	dev, err := c.SignIn(ctx, account.SignIn{Email: "lucy@example.com", Code: code, Device: "Kario (qemu-t9)"})
	if err != nil || dev.Name != "Kario (qemu-t9)" || dev.Username != "lucy@example.com" || dev.NewAccount ||
		!regexp.MustCompile(`^[a-z]{4}(-[a-z]{4}){3}$`).MatchString(dev.Password) {
		t.Fatalf("sign in: %+v %v", dev, err)
	}
	if !srv.Check("Lucy@example.com", dev.Password) {
		t.Fatal("the phone's password does not sign in")
	}
	if _, err := c.SignIn(ctx, account.SignIn{Email: "lucy@example.com", Code: code, Device: "again"}); err == nil {
		t.Fatal("a code twice")
	}
	if err := c.SignOut(ctx, "lucy@example.com", dev.Password); err != nil {
		t.Fatal(err)
	}
	if srv.Check("lucy@example.com", dev.Password) {
		t.Fatal("signed out, the password still signs in")
	}
	var se *account.StatusError
	if err := c.SignOut(ctx, "lucy@example.com", dev.Password); !errors.As(err, &se) || se.Code != 401 {
		t.Fatalf("signing out twice: %v", err)
	}
}

// The phone's password with its statement gets the account's assertion
// to a store, for the phone and store it names, which the account
// service's root verifies. No statement, another phone's, one for another
// store, a store's own, a stale one and one sent already get none (403);
// against the device roots the statement's chain counts too. A revoked
// password (401) or a bad audience (400) gets none.
func TestAssert(t *testing.T) {
	srv, c := newServer(t)
	now := time.Unix(1_800_000_000, 0)
	srv.Now = func() time.Time { return now }
	srv.AddAccount("lucy@example.com", 0)
	ctx := context.Background()
	if _, err := c.RequestCode(ctx, "lucy@example.com"); err != nil {
		t.Fatal(err)
	}
	dev, err := c.SignIn(ctx, account.SignIn{Email: "lucy@example.com", Code: srv.LastCode("lucy@example.com"), Device: "Kario"})
	if err != nil {
		t.Fatal(err)
	}
	const store = "https://store.kario.test"
	phoneDir := t.TempDir()
	phone, err := keystore.Open(phoneDir)
	if err != nil {
		t.Fatal(err)
	}
	other, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, _, _ := phone.CSR()
	otherID, _, _ := other.CSR()
	n := 0
	attest := func(ks *keystore.Store, nonce string) string {
		t.Helper()
		a, err := ks.Attest(licence.StoreIdentity, nonce, "")
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(a)
		return base64.StdEncoding.EncodeToString(raw)
	}
	statement := func(ks *keystore.Store, at time.Time, audience string) string {
		n++
		return attest(ks, account.AssertNonce(at, audience, fmt.Sprintf("r%d", n)))
	}
	ask := func(in account.Assert) (account.Assertion, error) {
		return c.Assert(ctx, "lucy@example.com", dev.Password, in)
	}
	refused := func(code int, name string, in account.Assert) {
		t.Helper()
		var se *account.StatusError
		if _, err := ask(in); !errors.As(err, &se) || se.Code != code {
			t.Errorf("%s: %v, want %d", name, err, code)
		}
	}

	right := account.Assert{Audience: store, Device: id, Statement: statement(phone, now, store)}
	got, err := c.Assert(ctx, "Lucy@example.com", dev.Password, right)
	if err != nil || got.ExpiresIn != int(licence.MaxAssertion/time.Second) {
		t.Fatalf("assert: %+v %v", got, err)
	}
	raw, _ := base64.StdEncoding.DecodeString(got.Assertion)
	a, err := licence.Verifier{Accounts: srv.AssertRoots()}.Assertion(raw)
	if err != nil || a.Service != accounttest.Service || a.Account != accounttest.AccountID("lucy@example.com") || a.Name != "lucy@example.com" ||
		a.Device != id || a.Audience != store || a.Current(now) != nil {
		t.Fatalf("assertion: %+v %v", a, err)
	}
	refused(403, "the same statement again", right)
	refused(403, "no statement", account.Assert{Audience: store, Device: id})
	refused(403, "another phone's statement", account.Assert{Audience: store, Device: id, Statement: statement(other, now, store)})
	refused(403, "this phone's statement for another phone", account.Assert{Audience: store, Device: otherID, Statement: statement(phone, now, store)})
	refused(403, "a statement for another store", account.Assert{Audience: store, Device: id, Statement: statement(phone, now, "https://other.kario.test")})
	refused(403, "a store's statement", account.Assert{Audience: store, Device: id, Statement: attest(phone, licence.DeviceNonce(now, "s1"))})
	refused(403, "a stale statement", account.Assert{Audience: store, Device: id, Statement: statement(phone, now.Add(-licence.NonceWindow-time.Second), store)})
	refused(403, "a statement ahead of the clock", account.Assert{Audience: store, Device: id, Statement: statement(phone, now.Add(licence.NonceWindow+time.Second), store)})
	if _, err := ask(account.Assert{Audience: store, Device: id, Statement: statement(phone, now.Add(-licence.NonceWindow), store)}); err != nil {
		t.Errorf("a statement as old as the window: %v", err)
	}
	refused(400, "an audience that is no origin", account.Assert{Audience: store + "/v1", Device: id, Statement: statement(phone, now, store+"/v1")})
	long := "https://a" + strings.Repeat(".a", 127) + ":65535"
	if len(long) <= licence.MaxAudience {
		t.Fatalf("an audience of %d bytes is not over licence.MaxAudience", len(long))
	}
	refused(400, "an audience over licence.MaxAudience", account.Assert{Audience: long, Device: id, Statement: statement(phone, now, long)})

	roots, err := keystore.LoadRootPub(keystore.RootPubPath(phoneDir))
	if err != nil {
		t.Fatal(err)
	}
	srv.DeviceRoots = roots
	if _, err := ask(account.Assert{Audience: store, Device: id, Statement: statement(phone, now, store)}); err != nil {
		t.Errorf("a statement that chains to the roots: %v", err)
	}
	refused(403, "a phone the roots did not certify", account.Assert{Audience: store, Device: otherID, Statement: statement(other, now, store)})
	srv.DeviceRoots = nil

	if err := c.SignOut(ctx, "lucy@example.com", dev.Password); err != nil {
		t.Fatal(err)
	}
	refused(401, "a revoked password", account.Assert{Audience: store, Device: id, Statement: statement(phone, now, store)})
}

// The phone's password alone gets no assertion: whoever holds it could
// name the device ID of a phone they cannot sign for.
func TestAssertPasswordAlone(t *testing.T) {
	srv, c := newServer(t)
	srv.AddAccount("lucy@example.com", 0)
	ctx := context.Background()
	if _, err := c.RequestCode(ctx, "lucy@example.com"); err != nil {
		t.Fatal(err)
	}
	dev, err := c.SignIn(ctx, account.SignIn{Email: "lucy@example.com", Code: srv.LastCode("lucy@example.com"), Device: "Kario"})
	if err != nil {
		t.Fatal(err)
	}
	var se *account.StatusError
	got, err := c.Assert(ctx, "lucy@example.com", dev.Password, account.Assert{Audience: "https://store.kario.test", Device: "PH-0123456789ab"})
	if !errors.As(err, &se) || se.Code != 403 {
		t.Fatalf("an assertion for a phone the caller cannot sign for: %+v %v", got, err)
	}
}

// A statement's nonce for an assertion names the store: it is no other
// store's, nor a store's statement or request, and holds no "|".
func TestAssertNonce(t *testing.T) {
	const store = "https://store.kario.test"
	t0 := time.Unix(1_800_000_000, 0)
	n := account.AssertNonce(t0, store, "r1")
	if strings.Contains(n, "|") || licence.NonceTime(n) != 0 {
		t.Fatalf("nonce %q", n)
	}
	if _, err := licence.RequestTime(n, "GET", "/v1/store/licences"); err == nil {
		t.Fatalf("nonce %q is a request's", n)
	}
	if at, err := account.AssertTime(n, store); err != nil || at != t0.Unix() {
		t.Fatalf("%d, %v", at, err)
	}
	for _, c := range []struct{ name, nonce, audience string }{
		{"another store", n, "https://other.kario.test"},
		{"a store's", licence.DeviceNonce(t0, "r1"), store},
		{"a field more", n + ":x", store},
		{"a time not as made", strings.Replace(n, ":1800000000:", ":01800000000:", 1), store},
		{"no random", account.AssertNonce(t0, store, ""), store},
	} {
		if _, err := account.AssertTime(c.nonce, c.audience); err == nil {
			t.Errorf("%s: %q taken", c.name, c.nonce)
		}
	}
}

// A wrong code says how many tries are left; the last wrong one ends the
// code. Codes are limited; a new account needs the user's consent and the
// code holds for it; a full account is refused.
func TestCodeRefusals(t *testing.T) {
	srv, c := newServer(t)
	now := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	srv.Now = func() time.Time { return now }
	srv.AddAccount("lucy@example.com", accounttest.MaxPasswords)
	ctx := context.Background()
	if _, err := c.RequestCode(ctx, "lucy@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RequestCode(ctx, "lucy@example.com"); err == nil {
		t.Fatal("a second code at once")
	} else if wait, ok := account.TooMany(err); !ok || wait != time.Minute {
		t.Fatalf("a second code at once: %v %v", wait, err)
	}
	code := srv.LastCode("lucy@example.com")
	for i := 1; i <= account.CodeAttempts; i++ {
		_, err := c.SignIn(ctx, account.SignIn{Email: "lucy@example.com", Code: wrong(code), Device: "phone"})
		if left, ok := account.WrongCode(err); !ok || left != account.CodeAttempts-i {
			t.Fatalf("wrong code %d: %d %v", i, left, err)
		}
	}
	if _, err := c.SignIn(ctx, account.SignIn{Email: "lucy@example.com", Code: code, Device: "phone"}); err == nil {
		t.Fatal("the right code after too many wrong ones")
	}
	now = now.Add(time.Minute)
	if _, err := c.RequestCode(ctx, "lucy@example.com"); err != nil {
		t.Fatal(err)
	}
	var se *account.StatusError
	_, err := c.SignIn(ctx, account.SignIn{Email: "lucy@example.com", Code: srv.LastCode("lucy@example.com"), Device: "phone"})
	if !errors.As(err, &se) || se.Code != 409 {
		t.Fatalf("a full account: %v", err)
	}

	if _, err := c.RequestCode(ctx, "new@example.com"); err != nil {
		t.Fatal(err)
	}
	code = srv.LastCode("new@example.com")
	if _, err := c.SignIn(ctx, account.SignIn{Email: "new@example.com", Code: code, Device: "phone"}); !account.NeedsConsent(err) {
		t.Fatalf("a new account without consent: %v", err)
	}
	dev, err := c.SignIn(ctx, account.SignIn{Email: "new@example.com", Code: code, Agree: true, Device: "phone"})
	if err != nil || !dev.NewAccount || !srv.HasAccount("new@example.com") {
		t.Fatalf("a new account: %+v %v", dev, err)
	}
	if _, err := c.SignIn(ctx, account.SignIn{Email: "new@example.com", Code: code, Device: ""}); err == nil {
		t.Fatal("no device name")
	}
}

// Codes and passwords go over HTTPS, or plain HTTP to this machine and
// private addresses only; a server down is told apart.
func TestServers(t *testing.T) {
	for server, ok := range map[string]bool{"https://account.example.cn": true, "http://127.0.0.1:8796": true, "http://192.168.1.5": true,
		"http://localhost:1": true, "http://account.example.cn": false, "ftp://127.0.0.1": false, "": false} {
		if err := account.ServerOK(server); (err == nil) != ok {
			t.Errorf("%q: %v", server, err)
		}
	}
	c := &account.Client{Server: "http://account.example.cn"}
	if _, err := c.RequestCode(context.Background(), "lucy@example.com"); err == nil {
		t.Fatal("a code over plain HTTP")
	}
	ts := httptest.NewServer(accounttest.New())
	ts.Close()
	c = &account.Client{Server: ts.URL}
	var ne *account.NetError
	if _, err := c.RequestCode(context.Background(), "lucy@example.com"); !errors.As(err, &ne) {
		t.Fatalf("a server down: %v", err)
	}
}
