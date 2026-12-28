package family_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/family"
	"github.com/kario-os/kario/family/familytest"
	"github.com/kario-os/kario/keyset"
)

func rules() family.Rules {
	return family.Rules{Contacts: []family.Contact{{Name: "Mum", Number: "+86 139 0000 1111"}}, Apps: []string{"com.phone.calc"},
		Limits: map[string]int{"com.phone.calc": 30}, Downtime: family.Downtime{On: true, Start: 21 * 60, End: 7 * 60, Apps: []string{"com.phone.messages"}}}
}

// A policy verifies only with the server's key, for its phone, newer than
// the one in force and before it expires; a byte changed breaks it.
func TestVerify(t *testing.T) {
	edPub, key, _ := ed25519.GenerateKey(rand.Reader)
	pub := keyset.Set{edPub}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Unix(1_800_000_000, 0)
	p := family.Policy{Device: "fd1", Version: 3, Issued: now.Unix(), Expires: now.Add(family.PolicyTTL).Unix(), Parent: "mum@example.com", Rules: rules()}
	s, err := family.Sign(key, p)
	if err != nil {
		t.Fatal(err)
	}
	got, err := family.Verify(pub, s, "fd1", 2, now)
	if err != nil || got.Version != 3 || got.Parent != "mum@example.com" || got.Limits["com.phone.calc"] != 30 || got.Contacts[0].Number != "+86 139 0000 1111" {
		t.Fatalf("verify: %+v, %v", got, err)
	}
	raw, _ := base64.StdEncoding.DecodeString(s.Policy)
	tampered := s
	tampered.Policy = base64.StdEncoding.EncodeToString([]byte(strings.Replace(string(raw), `"com.phone.calc":30`, `"com.phone.calc":300`, 1)))
	for name, c := range map[string]struct {
		pub    keyset.Set
		s      family.Signed
		device string
		after  int
		now    time.Time
		want   error
	}{
		"another key":         {keyset.Set{other}, s, "fd1", 2, now, family.ErrSignature},
		"tampered":            {pub, tampered, "fd1", 2, now, family.ErrSignature},
		"no signature":        {pub, family.Signed{Policy: s.Policy}, "fd1", 2, now, family.ErrSignature},
		"another phone":       {pub, s, "fd2", 2, now, family.ErrDevice},
		"the same version":    {pub, s, "fd1", 3, now, family.ErrReplay},
		"an older version":    {pub, s, "fd1", 7, now, family.ErrReplay},
		"expired":             {pub, s, "fd1", 2, now.Add(family.PolicyTTL), family.ErrExpired},
		"long after its time": {pub, s, "fd1", 0, now.Add(365 * 24 * time.Hour), family.ErrExpired},
	} {
		if _, err := family.Verify(c.pub, c.s, c.device, c.after, c.now); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	long := p
	long.Expires = now.Add(family.MaxTTL + time.Hour).Unix()
	if s, _ := family.Sign(key, long); !errors.Is(func() error { _, err := family.Verify(pub, s, "fd1", 0, now); return err }(), family.ErrExpired) {
		t.Error("a policy good for longer than MaxTTL was taken")
	}
}

// What a phone takes is bounded; repeated entries go before signing.
func TestRules(t *testing.T) {
	r := rules()
	r.Apps = append(r.Apps, " com.phone.calc ")
	r.Contacts = append(r.Contacts, family.Contact{Name: "Mum again", Number: "+86 139 0000 1111"})
	if n := r.Normalize(); len(n.Apps) != 1 || len(n.Contacts) != 1 || n.Contacts[0].Name != "Mum" {
		t.Fatalf("normalized: %+v", n)
	}
	for name, change := range map[string]func(*family.Rules){
		"a limit of 0":       func(r *family.Rules) { r.Limits["com.phone.calc"] = 0 },
		"a limit past a day": func(r *family.Rules) { r.Limits["com.phone.calc"] = family.MaxLimit + 1 },
		"not an app":         func(r *family.Rules) { r.Apps = append(r.Apps, "../etc") },
		"not a number":       func(r *family.Rules) { r.Contacts[0].Number = "mum" },
		"a control char":     func(r *family.Rules) { r.Contacts[0].Name = "M\x07um" },
		"downtime minute":    func(r *family.Rules) { r.Downtime.End = 24 * 60 },
		"too many contacts": func(r *family.Rules) {
			for i := 0; i <= family.MaxContacts; i++ {
				r.Contacts = append(r.Contacts, family.Contact{Number: "1"})
			}
		},
	} {
		r := rules()
		change(&r)
		if r.Check() == nil {
			t.Errorf("%s: taken", name)
		}
	}
	if err := rules().Check(); err != nil {
		t.Fatal(err)
	}
}

// The phone's client against the server in memory: pair, the parent's
// claim, allow, a policy that verifies with the server's key, a report, a
// location answer, and the parent's unbinding seen as ErrGone.
func TestClient(t *testing.T) {
	srv := familytest.New()
	var pushes []family.PushData
	srv.Push = func(token string, d family.PushData) error {
		if token != "tok" {
			t.Errorf("push to %q", token)
		}
		pushes = append(pushes, d)
		return nil
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	ctx := context.Background()
	c := &family.Client{Server: ts.URL}
	p, err := c.Pair(ctx, family.Pair{PushToken: "tok"})
	if err != nil || len(p.Code) != family.CodeLen || c.Token != p.Token {
		t.Fatalf("pair: %+v %v", p, err)
	}
	if st, err := c.State(ctx); err != nil || st.State != family.StatePairing {
		t.Fatalf("state: %+v %v", st, err)
	}
	if _, err := srv.Claim("00000000"+"0", "mum@example.com"); err == nil {
		t.Fatal("a wrong code claimed")
	}
	id, err := srv.Claim(p.Code, "mum@example.com")
	if err != nil || id != p.Device {
		t.Fatal(err)
	}
	if st, _ := c.State(ctx); st.State != family.StateClaimed || st.Parent != "mum@example.com" {
		t.Fatalf("claimed: %+v", st)
	}
	if _, err := srv.Claim(p.Code, "eve@example.com"); err == nil {
		t.Fatal("the code claimed twice")
	}
	if err := c.Confirm(ctx, true); err != nil {
		t.Fatal(err)
	}
	if s, err := c.Policy(ctx); err != nil || s != nil {
		t.Fatalf("a policy before the parent set one: %v %v", s, err)
	}
	if _, err := srv.SetRules(id, rules()); err != nil {
		t.Fatal(err)
	}
	s, err := c.Policy(ctx)
	if err != nil || s == nil {
		t.Fatal(err)
	}
	pol, err := family.Verify(keyset.Set{srv.Pub}, *s, p.Device, 0, time.Now())
	if err != nil || pol.Version != 1 || pol.Parent != "mum@example.com" {
		t.Fatalf("policy: %+v %v", pol, err)
	}
	now := time.Now().Unix()
	rep := family.Report{At: now, Until: now + 3600, Version: 1, Apps: []family.AppUse{{App: "com.phone.calc", Name: "Calculator", MS: 60000}}, Rules: pol.Rules}
	if err := c.Report(ctx, rep); err != nil {
		t.Fatal(err)
	}
	bad := rep
	bad.Until = now + 3*86400
	var se *family.StatusError
	if err := c.Report(ctx, bad); !errors.As(err, &se) || se.Code != 400 {
		t.Fatalf("a report kept past a day: %v", err)
	}
	req, _ := srv.Locate(id)
	if st, _ := c.State(ctx); st.Locate != req {
		t.Fatalf("locate: %+v", st)
	}
	if err := c.Location(ctx, family.Location{Request: req, Lat: 31.23, Lon: 121.47, AccuracyM: 5, At: now}); err != nil {
		t.Fatal(err)
	}
	if st, _ := srv.Device(id); st.Location == nil || st.Location.Lat != 31.23 || st.Report == nil || st.Consent != family.ConsentVersion {
		t.Fatalf("server: %+v", st)
	}
	if err := srv.Unbind(id); err != nil {
		t.Fatal(err)
	}
	if _, err := c.State(ctx); !errors.Is(err, family.ErrGone) {
		t.Fatalf("after unbinding: %v", err)
	}
	if err := c.Unbind(ctx); err != nil {
		t.Fatalf("unbinding what is gone: %v", err)
	}
	var kinds []string
	for _, d := range pushes {
		kinds = append(kinds, d.T)
	}
	if got := strings.Join(kinds, " "); got != "claimed policy locate unbound" {
		t.Fatalf("pushes: %s", got)
	}
	raw, _ := json.Marshal(pushes[1])
	if strings.Contains(string(raw), "calc") {
		t.Fatalf("a push carries the rules: %s", raw)
	}
}

// A grant verifies only with the server's key, as a grant, for its phone,
// on its day and before it expires; a reset likewise; a signature of one
// kind never passes for another.
func TestGrantAndReset(t *testing.T) {
	edPub, key, _ := ed25519.GenerateKey(rand.Reader)
	pub := keyset.Set{edPub}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Unix(1_800_000_000, 0)
	today := now.Format(time.DateOnly)
	g := family.Grant{Device: "fd1", Request: "a1b2c3d4e5f6", App: "com.phone.calc", Date: today, Minutes: 20, Issued: now.Unix(), Expires: now.Add(family.GrantTTL).Unix()}
	s, err := family.SignGrant(key, g)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := family.VerifyGrant(pub, s, "fd1", today, now); err != nil || got != g {
		t.Fatalf("grant: %+v %v", got, err)
	}
	raw, _ := base64.StdEncoding.DecodeString(s.Grant)
	tampered := s
	tampered.Grant = base64.StdEncoding.EncodeToString([]byte(strings.Replace(string(raw), `"minutes":20`, `"minutes":200`, 1)))
	long := g
	long.Expires = now.Add(family.MaxGrantTTL + time.Hour).Unix()
	longS, _ := family.SignGrant(key, long)
	policy, _ := family.Sign(key, family.Policy{Device: "fd1", Version: 1, Issued: now.Unix(), Expires: now.Add(time.Hour).Unix(), Rules: rules()})
	for name, c := range map[string]struct {
		pub    keyset.Set
		s      family.SignedGrant
		device string
		today  string
		now    time.Time
		want   error
	}{
		"another key":       {keyset.Set{other}, s, "fd1", today, now, family.ErrSignature},
		"tampered":          {pub, tampered, "fd1", today, now, family.ErrSignature},
		"a policy's":        {pub, family.SignedGrant{Grant: policy.Policy, Sig: policy.Sig}, "fd1", today, now, family.ErrSignature},
		"another phone":     {pub, s, "fd2", today, now, family.ErrDevice},
		"tomorrow":          {pub, s, "fd1", now.AddDate(0, 0, 1).Format(time.DateOnly), now, family.ErrDate},
		"expired":           {pub, s, "fd1", today, now.Add(family.GrantTTL), family.ErrExpired},
		"good for too long": {pub, longS, "fd1", today, now, family.ErrExpired},
	} {
		if _, err := family.VerifyGrant(c.pub, c.s, c.device, c.today, c.now); !errors.Is(err, c.want) {
			t.Errorf("grant, %s: %v, want %v", name, err, c.want)
		}
	}
	if _, err := family.Verify(pub, family.Signed{Policy: s.Grant, Sig: s.Sig}, "fd1", 0, now); !errors.Is(err, family.ErrSignature) {
		t.Errorf("a grant taken as a policy: %v", err)
	}
	for _, bad := range []family.Grant{{Device: "fd1", Request: "x", App: "com.phone.calc", Date: today, Minutes: 5},
		{Device: "fd1", Request: "a1b2c3d4e5f6", App: "com.phone.calc", Date: today, Minutes: family.MaxGrant + 1}} {
		if _, err := family.SignGrant(key, bad); err == nil {
			t.Errorf("signed %+v", bad)
		}
	}

	r := family.Reset{Device: "fd1", ID: "r1b2c3d4e5f6", Issued: now.Unix(), Expires: now.Add(family.ResetTTL).Unix()}
	rs, err := family.SignReset(key, r)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := family.VerifyReset(pub, rs, "fd1", now); err != nil || got != r {
		t.Fatalf("reset: %+v %v", got, err)
	}
	longR := r
	longR.Expires = now.Add(family.MaxResetTTL + time.Minute).Unix()
	longRS, _ := family.SignReset(key, longR)
	for name, c := range map[string]struct {
		pub    keyset.Set
		s      family.SignedReset
		device string
		now    time.Time
		want   error
	}{
		"another key":       {keyset.Set{other}, rs, "fd1", now, family.ErrSignature},
		"a grant's":         {pub, family.SignedReset{Reset: s.Grant, Sig: s.Sig}, "fd1", now, family.ErrSignature},
		"a policy's":        {pub, family.SignedReset{Reset: policy.Policy, Sig: policy.Sig}, "fd1", now, family.ErrSignature},
		"another phone":     {pub, rs, "fd2", now, family.ErrDevice},
		"expired":           {pub, rs, "fd1", now.Add(family.ResetTTL), family.ErrExpired},
		"good for too long": {pub, longRS, "fd1", now, family.ErrExpired},
	} {
		if _, err := family.VerifyReset(c.pub, c.s, c.device, c.now); !errors.Is(err, c.want) {
			t.Errorf("reset, %s: %v, want %v", name, err, c.want)
		}
	}
	if _, err := family.VerifyGrant(pub, family.SignedGrant{Grant: rs.Reset, Sig: rs.Sig}, "fd1", today, now); !errors.Is(err, family.ErrSignature) {
		t.Errorf("a reset taken as a grant: %v", err)
	}
}

// A parent's answer to a purchase request verifies only with the server's
// key, as a purchase answer, for its phone, for a request the phone sent
// that still waits (so once), with the app, product and price that request
// named, before it expires; a decline is signed and checked alike. No
// other kind's signature passes for it, nor it for another kind.
func TestVerifyPurchase(t *testing.T) {
	edPub, key, _ := ed25519.GenerateKey(rand.Reader)
	pub := keyset.Set{edPub}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Unix(1_800_000_000, 0)
	p := family.Purchase{ID: "ask-0123456789abcdef", App: "com.example.gems", Name: "Gems", Product: "gems100", Title: "100 gems", Quantity: 1,
		Price: 600, Account: "kid@kario.test", Until: now.Add(family.PurchaseTTL).Unix()}
	waiting := []family.Purchase{{ID: "ask-fedcba9876543210", App: "com.example.gems", Product: "gems500", Price: 2500}, p}
	a := family.PurchaseAnswer{Device: "fd1", Request: p.ID, App: p.App, Product: p.Product, Price: p.Price, Approved: true,
		Issued: now.Unix(), Expires: p.Until}
	s, err := family.SignPurchase(key, a)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := family.VerifyPurchase(pub, s, "fd1", waiting, now); err != nil || got != a {
		t.Fatalf("approved: %+v %v", got, err)
	}
	no := a
	no.Approved = false
	noS, _ := family.SignPurchase(key, no)
	if got, err := family.VerifyPurchase(pub, noS, "fd1", waiting, now); err != nil || got.Approved {
		t.Fatalf("declined: %+v %v", got, err)
	}

	raw, _ := base64.StdEncoding.DecodeString(s.Answer)
	tampered := s
	tampered.Answer = base64.StdEncoding.EncodeToString([]byte(strings.Replace(string(raw), `"price":600`, `"price":6`, 1)))
	signed := func(change func(*family.PurchaseAnswer)) family.SignedPurchase {
		x := a
		change(&x)
		s, err := family.SignPurchase(key, x)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	grant, _ := family.SignGrant(key, family.Grant{Device: "fd1", Request: p.ID, App: p.App, Date: now.Format(time.DateOnly), Minutes: 20,
		Issued: now.Unix(), Expires: now.Add(time.Hour).Unix()})
	reset, _ := family.SignReset(key, family.Reset{Device: "fd1", ID: p.ID, Issued: now.Unix(), Expires: now.Add(family.ResetTTL).Unix()})
	policy, _ := family.Sign(key, family.Policy{Device: "fd1", Version: 1, Issued: now.Unix(), Expires: now.Add(time.Hour).Unix(), Rules: rules()})
	for name, c := range map[string]struct {
		pub     keyset.Set
		s       family.SignedPurchase
		device  string
		waiting []family.Purchase
		now     time.Time
		want    error
	}{
		"another key":         {keyset.Set{other}, s, "fd1", waiting, now, family.ErrSignature},
		"tampered":            {pub, tampered, "fd1", waiting, now, family.ErrSignature},
		"no signature":        {pub, family.SignedPurchase{Answer: s.Answer}, "fd1", waiting, now, family.ErrSignature},
		"a grant's":           {pub, family.SignedPurchase{Answer: grant.Grant, Sig: grant.Sig}, "fd1", waiting, now, family.ErrSignature},
		"a reset's":           {pub, family.SignedPurchase{Answer: reset.Reset, Sig: reset.Sig}, "fd1", waiting, now, family.ErrSignature},
		"a policy's":          {pub, family.SignedPurchase{Answer: policy.Policy, Sig: policy.Sig}, "fd1", waiting, now, family.ErrSignature},
		"another phone":       {pub, s, "fd2", waiting, now, family.ErrDevice},
		"a request not sent":  {pub, signed(func(x *family.PurchaseAnswer) { x.Request = "ask-0000000000000000" }), "fd1", waiting, now, family.ErrRequest},
		"used once":           {pub, s, "fd1", waiting[:1], now, family.ErrRequest},
		"nothing waits":       {pub, s, "fd1", nil, now, family.ErrRequest},
		"another price":       {pub, signed(func(x *family.PurchaseAnswer) { x.Price = 60 }), "fd1", waiting, now, family.ErrPrice},
		"another request's":   {pub, signed(func(x *family.PurchaseAnswer) { x.Price = 2500 }), "fd1", waiting, now, family.ErrPrice},
		"another product":     {pub, signed(func(x *family.PurchaseAnswer) { x.Product = "gems500" }), "fd1", waiting, now, family.ErrPrice},
		"another app":         {pub, signed(func(x *family.PurchaseAnswer) { x.App = "com.example.chat" }), "fd1", waiting, now, family.ErrPrice},
		"expired":             {pub, s, "fd1", waiting, time.Unix(p.Until, 0), family.ErrExpired},
		"long after its time": {pub, s, "fd1", waiting, now.Add(365 * 24 * time.Hour), family.ErrExpired},
		"good for too long": {pub, signed(func(x *family.PurchaseAnswer) { x.Expires = now.Add(family.PurchaseTTL + time.Hour).Unix() }), "fd1",
			waiting, now, family.ErrExpired},
	} {
		if _, err := family.VerifyPurchase(c.pub, c.s, c.device, c.waiting, c.now); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	if _, err := family.VerifyGrant(pub, family.SignedGrant{Grant: s.Answer, Sig: s.Sig}, "fd1", now.Format(time.DateOnly), now); !errors.Is(err, family.ErrSignature) {
		t.Errorf("a purchase answer taken as a grant: %v", err)
	}
	if _, err := family.VerifyReset(pub, family.SignedReset{Reset: s.Answer, Sig: s.Sig}, "fd1", now); !errors.Is(err, family.ErrSignature) {
		t.Errorf("a purchase answer taken as a reset: %v", err)
	}
	if _, err := family.Verify(pub, family.Signed{Policy: s.Answer, Sig: s.Sig}, "fd1", 0, now); !errors.Is(err, family.ErrSignature) {
		t.Errorf("a purchase answer taken as a policy: %v", err)
	}
	for _, bad := range []family.PurchaseAnswer{{Device: "fd1", Request: "x", App: p.App, Price: 600},
		{Device: "fd1", Request: p.ID, App: p.App, Price: 0}, {Device: "fd1", Request: p.ID, App: p.App, Price: family.MaxPrice + 1}} {
		if _, err := family.SignPurchase(key, bad); err == nil {
			t.Errorf("signed %+v", bad)
		}
	}
}

// A purchase request is bounded: its ID, the app and its name, the
// product's ID and title, the quantity, the price, the account, and an end
// within PurchaseTTL (and the hour the phone's estimate of the server's
// clock may be off); what the phone says of its end too.
func TestPurchaseCheck(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	ok := family.Purchase{ID: "ask-0123456789abcdef", App: "com.example.gems", Name: "Gems", Product: "gems100", Title: "100 gems", Quantity: 2,
		Price: 1200, Account: "kid@kario.test", Until: now.Add(family.PurchaseTTL).Unix()}
	if err := ok.Check(now); err != nil {
		t.Fatal(err)
	}
	app := ok
	app.Product, app.Title, app.Quantity = "", "", 1
	if err := app.Check(now); err != nil {
		t.Fatalf("a paid app itself: %v", err)
	}
	for name, change := range map[string]func(*family.Purchase){
		"a short ID":        func(p *family.Purchase) { p.ID = "ask-1" },
		"not an app":        func(p *family.Purchase) { p.App = "gems" },
		"no name":           func(p *family.Purchase) { p.Name = "" },
		"a long title":      func(p *family.Purchase) { p.Title = strings.Repeat("x", 65) },
		"a control char":    func(p *family.Purchase) { p.Title = "100\ngems" },
		"none of it":        func(p *family.Purchase) { p.Quantity = 0 },
		"too many":          func(p *family.Purchase) { p.Quantity = family.MaxQuantity + 1 },
		"free":              func(p *family.Purchase) { p.Price = 0 },
		"too dear":          func(p *family.Purchase) { p.Price = family.MaxPrice + 1 },
		"no account":        func(p *family.Purchase) { p.Account = "" },
		"ended":             func(p *family.Purchase) { p.Until = now.Unix() },
		"past PurchaseTTL":  func(p *family.Purchase) { p.Until = now.Add(family.PurchaseTTL + 2*time.Hour).Unix() },
		"a long account":    func(p *family.Purchase) { p.Account = strings.Repeat("k", 255) },
		"a long product ID": func(p *family.Purchase) { p.Product = strings.Repeat("g", 65) },
	} {
		p := ok
		change(&p)
		if p.Check(now) == nil {
			t.Errorf("%s: taken", name)
		}
	}
	for _, d := range []family.PurchaseDone{{ID: ok.ID, State: family.PurchaseBought}, {ID: ok.ID, State: family.PurchaseDeclined},
		{ID: ok.ID, State: family.PurchaseExpired}} {
		if err := d.Check(); err != nil {
			t.Errorf("%+v: %v", d, err)
		}
	}
	for _, d := range []family.PurchaseDone{{ID: ok.ID, State: family.PurchaseApproved}, {ID: ok.ID}, {ID: "x", State: family.PurchaseBought}} {
		if d.Check() == nil {
			t.Errorf("%+v taken", d)
		}
	}
}

// The phone's client sends a purchase request (twice is one), the parent's
// page lists it, and the parent's signed answer reaches the phone: the
// state names it, the push says only that an answer exists, and it
// verifies. Told the request ended on the phone, the server names it no
// more; a parent answering one that ended on the phone first is refused,
// saying so. A server before purchase requests answers them 404
// (ErrGone) while its state answers.
func TestClientPurchases(t *testing.T) {
	srv := familytest.New()
	var pushes []family.PushData
	srv.Push = func(token string, d family.PushData) error {
		pushes = append(pushes, d)
		return nil
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	ctx := context.Background()
	c := &family.Client{Server: ts.URL}
	p, _ := c.Pair(ctx, family.Pair{PushToken: "tok"})
	id, _ := srv.Claim(p.Code, "mum@example.com")
	if err := c.Confirm(ctx, true); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ask := family.Purchase{ID: "ask-0123456789abcdef", App: "com.example.gems", Name: "Gems", Product: "gems100", Title: "100 gems", Quantity: 1,
		Price: 600, Account: "kid@kario.test", Until: now.Add(family.PurchaseTTL).Unix()}
	if err := c.AskPurchase(ctx, ask); err != nil {
		t.Fatal(err)
	}
	if err := c.AskPurchase(ctx, ask); err != nil {
		t.Fatalf("the same request again: %v", err)
	}
	bad := ask
	bad.ID, bad.Price = "ask-0000000000000001", 0
	var se *family.StatusError
	if err := c.AskPurchase(ctx, bad); !errors.As(err, &se) || se.Code != 400 {
		t.Fatalf("a free purchase asked: %v", err)
	}
	qs, _ := srv.Purchases(id)
	if len(qs) != 1 || qs[0].Title != "100 gems" || qs[0].Account != "kid@kario.test" || qs[0].State != family.PurchasePending {
		t.Fatalf("the page lists %+v", qs)
	}
	if st, _ := c.State(ctx); len(st.Purchases) != 0 {
		t.Fatalf("answered before the parent did: %+v", st)
	}
	if err := srv.AnswerPurchase(id, ask.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := srv.AnswerPurchase(id, ask.ID, false); err == nil {
		t.Fatal("answered twice")
	}
	st, _ := c.State(ctx)
	answers, err := c.Purchases(ctx)
	if err != nil || len(st.Purchases) != 1 || st.Purchases[0] != ask.ID || len(answers) != 1 || answers[0].State != family.PurchaseApproved || answers[0].Answer == nil {
		t.Fatalf("answers: %+v %+v %v", st, answers, err)
	}
	a, err := family.VerifyPurchase(keyset.Set{srv.Pub}, *answers[0].Answer, p.Device, []family.Purchase{ask}, time.Now())
	if err != nil || !a.Approved || a.Request != ask.ID || a.Price != 600 || a.Expires > ask.Until {
		t.Fatalf("answer: %+v %v", a, err)
	}
	if err := c.PurchaseDone(ctx, family.PurchaseDone{ID: ask.ID, State: family.PurchaseBought}); err != nil {
		t.Fatal(err)
	}
	if st, _ := c.State(ctx); len(st.Purchases) != 0 {
		t.Fatalf("named after it ended: %+v", st)
	}
	if qs, _ := srv.Purchases(id); qs[0].Done != family.PurchaseBought {
		t.Fatalf("the page: %+v", qs[0])
	}

	second := ask
	second.ID = "ask-0123456789abcdee"
	if err := c.AskPurchase(ctx, second); err != nil {
		t.Fatal(err)
	}
	if err := c.PurchaseDone(ctx, family.PurchaseDone{ID: second.ID, State: family.PurchaseDeclined}); err != nil {
		t.Fatal(err)
	}
	if err := srv.AnswerPurchase(id, second.ID, true); !errors.Is(err, familytest.ErrEnded) || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("answered after the phone: %v", err)
	}
	if err := c.PurchaseDone(ctx, family.PurchaseDone{ID: "ask-0123456789abcd00", State: family.PurchaseExpired}); !errors.Is(err, family.ErrConflict) {
		t.Fatalf("an end of a request the server never had: %v", err)
	}
	var kinds []string
	for _, d := range pushes {
		kinds = append(kinds, d.T+":"+d.ID)
	}
	if got := strings.Join(kinds, " "); got != "claimed: purchase:"+ask.ID {
		t.Fatalf("pushes: %s", got)
	}

	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/family/device/purchases") {
			http.Error(w, `{"error":"no such request"}`, http.StatusNotFound)
			return
		}
		srv.ServeHTTP(w, r)
	}))
	defer old.Close()
	oc := &family.Client{Server: old.URL, Token: c.Token}
	if err := oc.AskPurchase(ctx, ask); !errors.Is(err, family.ErrGone) {
		t.Fatalf("an older server: %v", err)
	}
	if _, err := oc.State(ctx); err != nil {
		t.Fatalf("an older server's state: %v", err)
	}
}

// An SOS is bounded: its ID, when it went (within a day), a position with
// its time or none at all, and at most MaxSOSCalls numbers.
func TestSOSCheck(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	ok := family.SOS{ID: "0123456789abcdef0123456789abcdef", At: now.Unix(), Lat: 31.2304, Lon: 121.4737, AccuracyM: 15, FixAt: now.Unix() - 60,
		Source: "gnss", Calls: []string{"13800000001", "13800000002", "110"}}
	if err := ok.Check(now); err != nil {
		t.Fatal(err)
	}
	unknown := family.SOS{ID: ok.ID, At: now.Unix() - 3600, Calls: []string{"110"}}
	if err := unknown.Check(now); err != nil {
		t.Fatalf("no position: %v", err)
	}
	for name, change := range map[string]func(*family.SOS){
		"a short ID":          func(s *family.SOS) { s.ID = "s1" },
		"a day old":           func(s *family.SOS) { s.At = now.Add(-family.LocationKeep).Unix() },
		"ahead":               func(s *family.SOS) { s.At = now.Add(2 * time.Hour).Unix() },
		"a position, no time": func(s *family.SOS) { s.FixAt = 0 },
		"off the earth":       func(s *family.SOS) { s.Lat = 91 },
		"a long source":       func(s *family.SOS) { s.Source = strings.Repeat("g", 17) },
		"five numbers":        func(s *family.SOS) { s.Calls = []string{"1", "2", "3", "4", "5"} },
		"an empty number":     func(s *family.SOS) { s.Calls = []string{""} },
		"a long number":       func(s *family.SOS) { s.Calls = []string{strings.Repeat("1", 33)} },
	} {
		s := ok
		change(&s)
		if s.Check(now) == nil {
			t.Errorf("%s: taken", name)
		}
	}
}

// The phone's client tells the parent's page its SOS went; the same one
// again with a better position replaces it (an older one does not), one
// out of bounds is refused, and the page keeps a phone's last MaxSOS. The
// parent is not pushed to: the push channel is the phone's. A server
// before SOSes answers 404 (ErrGone) while its state answers.
func TestClientSOS(t *testing.T) {
	srv := familytest.New()
	pushed := 0
	srv.Push = func(string, family.PushData) error { pushed++; return nil }
	ts := httptest.NewServer(srv)
	defer ts.Close()
	ctx := context.Background()
	c := &family.Client{Server: ts.URL}
	p, _ := c.Pair(ctx, family.Pair{PushToken: "tok"})
	sos := family.SOS{ID: "0123456789abcdef0123456789abcdef", At: time.Now().Unix(), Calls: []string{"13800000001", "110"}}
	var se *family.StatusError
	if err := c.SOS(ctx, sos); !errors.As(err, &se) || se.Code != http.StatusBadRequest {
		t.Fatalf("before the binding: %v", err)
	}
	id, _ := srv.Claim(p.Code, "mum@example.com")
	if err := c.Confirm(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := c.SOS(ctx, sos); err != nil {
		t.Fatal(err)
	}
	better := sos
	better.Lat, better.Lon, better.AccuracyM, better.FixAt, better.Source = 31.2304, 121.4737, 4, time.Now().Unix(), "gnss"
	if err := c.SOS(ctx, better); err != nil {
		t.Fatalf("a better position: %v", err)
	}
	if err := c.SOS(ctx, sos); err != nil {
		t.Fatalf("the first again: %v", err)
	}
	if st, _ := srv.Device(id); len(st.SOS) != 1 || st.SOS[0].AccuracyM != 4 || st.SOS[0].Calls[1] != "110" {
		t.Fatalf("the page lists %+v", st.SOS)
	}
	bad := sos
	bad.ID, bad.At = "fedcba9876543210fedcba9876543210", time.Now().Add(-family.LocationKeep-time.Hour).Unix()
	if err := c.SOS(ctx, bad); !errors.As(err, &se) || se.Code != http.StatusBadRequest {
		t.Fatalf("an SOS of two days ago: %v", err)
	}
	for i := range family.MaxSOS {
		more := sos
		more.ID = fmt.Sprintf("%032d", i)
		if err := c.SOS(ctx, more); err != nil {
			t.Fatal(err)
		}
	}
	if st, _ := srv.Device(id); len(st.SOS) != family.MaxSOS || st.SOS[0].ID != fmt.Sprintf("%032d", 0) {
		t.Fatalf("kept %d, the first %s", len(st.SOS), st.SOS[0].ID)
	}
	if pushed != 1 {
		t.Fatalf("%d pushes: only the claim's", pushed)
	}

	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/family/device/sos" {
			http.Error(w, `{"error":"no such request"}`, http.StatusNotFound)
			return
		}
		srv.ServeHTTP(w, r)
	}))
	defer old.Close()
	oc := &family.Client{Server: old.URL, Token: c.Token}
	if err := oc.SOS(ctx, sos); !errors.Is(err, family.ErrGone) {
		t.Fatalf("an older server: %v", err)
	}
	if _, err := oc.State(ctx); err != nil {
		t.Fatalf("an older server's state: %v", err)
	}
}

// A request is bounded: its ID, the minutes a child may ask for, the note,
// why, and the phone's day.
func TestAskCheck(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	ok := family.Ask{ID: "a1b2c3d4e5f6", App: "com.phone.calc", Name: "Calculator", Minutes: 30, Note: "homework done", Why: family.WhyLimit,
		Date: now.Format(time.DateOnly), Until: now.Add(5 * time.Hour).Unix()}
	if err := ok.Check(now); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*family.Ask){
		"a short ID":      func(a *family.Ask) { a.ID = "a1" },
		"20 minutes":      func(a *family.Ask) { a.Minutes = 20 },
		"a long note":     func(a *family.Ask) { a.Note = strings.Repeat("x", family.MaxNote+1) },
		"a control char":  func(a *family.Ask) { a.Note = "a\nb" },
		"no reason":       func(a *family.Ask) { a.Why = "" },
		"not an app":      func(a *family.Ask) { a.App = "calc" },
		"a past day":      func(a *family.Ask) { a.Until = now.Unix() - 1 },
		"days ahead":      func(a *family.Ask) { a.Until = now.Add(48 * time.Hour).Unix() },
		"not a date":      func(a *family.Ask) { a.Date = "today" },
		"no name for app": func(a *family.Ask) { a.Name = strings.Repeat("n", 65) },
	} {
		a := ok
		change(&a)
		if a.Check(now) == nil {
			t.Errorf("%s: taken", name)
		}
	}
}

// The phone's client asks for more time, sees the answer and verifies the
// grant; it asks for a PIN reset, fetches the confirmed one, verifies it
// and reports it done; the server limits requests an hour; the pushes say
// only what kind of news waits.
func TestClientAsksAndResets(t *testing.T) {
	srv := familytest.New()
	var pushes []family.PushData
	srv.Push = func(token string, d family.PushData) error {
		pushes = append(pushes, d)
		return nil
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	ctx := context.Background()
	c := &family.Client{Server: ts.URL}
	p, _ := c.Pair(ctx, family.Pair{PushToken: "tok"})
	id, _ := srv.Claim(p.Code, "mum@example.com")
	if err := c.Confirm(ctx, true); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	today := now.Format(time.DateOnly)
	ask := family.Ask{ID: "a1b2c3d4e5f6", App: "com.phone.calc", Name: "Calculator", Minutes: 30, Note: "homework done", Why: family.WhyLimit,
		Date: today, Until: now.Add(time.Hour).Unix()}
	if err := c.Ask(ctx, ask); err != nil {
		t.Fatal(err)
	}
	if err := c.Ask(ctx, ask); err != nil {
		t.Fatalf("the same request again: %v", err)
	}
	if qs, _ := srv.Asks(id); len(qs) != 1 || qs[0].Note != "homework done" || qs[0].State != family.AskPending {
		t.Fatalf("requests: %+v", qs)
	}
	if err := srv.Answer(id, ask.ID, true, 20); err != nil {
		t.Fatal(err)
	}
	if err := srv.Answer(id, ask.ID, false, 0); err == nil {
		t.Fatal("answered twice")
	}
	st, _ := c.State(ctx)
	answers, err := c.Asks(ctx)
	if err != nil || len(st.Answered) != 1 || st.Answered[0] != ask.ID || len(answers) != 1 || answers[0].State != family.AskGranted || answers[0].Grant == nil {
		t.Fatalf("answers: %+v %+v %v", st, answers, err)
	}
	g, err := family.VerifyGrant(keyset.Set{srv.Pub}, *answers[0].Grant, p.Device, today, time.Now())
	if err != nil || g.Request != ask.ID || g.Minutes != 20 || g.App != "com.phone.calc" {
		t.Fatalf("grant: %+v %v", g, err)
	}
	for i := 1; i < family.AsksPerHour; i++ {
		a := ask
		a.ID = fmt.Sprintf("a1b2c3d4e5f%d", i)
		if err := c.Ask(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	a := ask
	a.ID = "a1b2c3d4e5ff"
	var se *family.StatusError
	if err := c.Ask(ctx, a); !errors.As(err, &se) || se.Code != 429 || se.RetryAfter <= 0 {
		t.Fatalf("past %d an hour: %v", family.AsksPerHour, err)
	}

	if s, err := c.Reset(ctx); s != nil || err != nil {
		t.Fatalf("a reset before any: %v %v", s, err)
	}
	if err := c.AskReset(ctx, "r1b2c3d4e5f6"); err != nil {
		t.Fatal(err)
	}
	if st, _ := srv.Device(id); st.Reset != "asked" {
		t.Fatalf("reset: %+v", st)
	}
	if err := srv.ConfirmReset(id); err != nil {
		t.Fatal(err)
	}
	st, _ = c.State(ctx)
	rs, err := c.Reset(ctx)
	if err != nil || rs == nil || st.Reset != "r1b2c3d4e5f6" {
		t.Fatalf("confirmed: %+v %v %v", st, rs, err)
	}
	if r, err := family.VerifyReset(keyset.Set{srv.Pub}, *rs, p.Device, time.Now()); err != nil || r.ID != "r1b2c3d4e5f6" {
		t.Fatalf("reset: %+v %v", r, err)
	}
	if err := c.ResetDone(ctx, "r1b2c3d4e5f6"); err != nil {
		t.Fatal(err)
	}
	if st, _ := srv.Device(id); st.Reset != "done" {
		t.Fatalf("done: %+v", st)
	}
	var kinds []string
	for _, d := range pushes {
		kinds = append(kinds, d.T+":"+d.ID)
	}
	if got := strings.Join(kinds, " "); got != "claimed: answer:a1b2c3d4e5f6 reset:r1b2c3d4e5f6" {
		t.Fatalf("pushes: %s", got)
	}
}

// A parent withdraws its claim: the code waits for a parent again and the
// pairing stands; an answer then is ErrConflict (a StatusError 409, with
// the server's words). The same or another account may enter the code;
// an Allow counts only for the claim the phone last saw, or the one it
// names.
func TestClaimWithdrawn(t *testing.T) {
	srv := familytest.New()
	ts := httptest.NewServer(srv)
	defer ts.Close()
	ctx := context.Background()
	c := &family.Client{Server: ts.URL}
	p, _ := c.Pair(ctx, family.Pair{})
	id, err := srv.Claim(p.Code, "mum@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Claim(p.Code, "eve@example.com"); err == nil {
		t.Fatal("another account claimed a code claimed already")
	}
	c.State(ctx)
	if err := srv.Withdraw(id, "eve@example.com"); err == nil {
		t.Fatal("another account withdrew mum's claim")
	}
	if err := srv.Withdraw(id, "mum@example.com"); err != nil {
		t.Fatal(err)
	}
	if st, err := c.State(ctx); err != nil || st.State != family.StatePairing || st.Parent != "" {
		t.Fatalf("withdrawn: %+v %v", st, err)
	}
	var se *family.StatusError
	for _, allow := range []bool{true, false} {
		err := c.Confirm(ctx, allow)
		if !errors.Is(err, family.ErrConflict) || !errors.As(err, &se) || se.Code != 409 || se.Msg != "no parent waits to be allowed" {
			t.Fatalf("answered %v with no claim: %v", allow, err)
		}
	}
	if st, ok := srv.Device(id); !ok || st.State != family.StatePairing {
		t.Fatalf("the pairing after the answers: %+v %v", st, ok)
	}

	if _, err := srv.Claim(p.Code, "eve@example.com"); err != nil {
		t.Fatalf("another account after the withdrawal: %v", err)
	}
	err = c.Confirm(ctx, true)
	if !errors.Is(err, family.ErrConflict) || !errors.As(err, &se) || !strings.Contains(se.Msg, "look again before allowing") {
		t.Fatalf("allowed eve unseen: %v", err)
	}
	if st, _ := c.State(ctx); st.State != family.StateClaimed || st.Parent != "eve@example.com" {
		t.Fatalf("eve's claim: %+v", st)
	}
	if err := c.ConfirmFor(ctx, true, "mum@example.com"); !errors.Is(err, family.ErrConflict) {
		t.Fatalf("allowed eve for mum: %v", err)
	}
	if err := c.ConfirmFor(ctx, true, "eve@example.com"); err != nil {
		t.Fatal(err)
	}
	if st, _ := srv.Device(id); st.State != family.StateBound || st.Parent != "eve@example.com" {
		t.Fatalf("bound: %+v", st)
	}
}

// The parent the phone showed goes with its answer only when named, so
// without it the request is the one older phones send; a server that
// does not know the field (decoding as kario-accountsrv does) takes it.
// Any 409 is ErrConflict, whatever its body; other failures are not.
func TestConfirmParent(t *testing.T) {
	var bodies []string
	code := http.StatusNoContent
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		var c struct {
			Allow   bool `json:"allow"`
			Consent int  `json:"consent"`
		}
		if err := json.NewDecoder(strings.NewReader(string(raw))).Decode(&c); err != nil || !c.Allow || c.Consent != family.ConsentVersion {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if code == http.StatusConflict {
			http.Error(w, "taken", code)
			return
		}
		w.WriteHeader(code)
	}))
	defer old.Close()
	ctx := context.Background()
	c := &family.Client{Server: old.URL, Token: family.TokenPrefix + "x"}
	if err := c.Confirm(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := c.ConfirmFor(ctx, true, "mum@example.com"); err != nil {
		t.Fatalf("an old server: %v", err)
	}
	if want := `{"allow":true,"consent":2}` + "\n" + `{"allow":true,"consent":2,"parent":"mum@example.com"}`; strings.Join(bodies, "\n") != want {
		t.Fatalf("sent %q, want %q", bodies, want)
	}
	code = http.StatusConflict
	if err := c.ConfirmFor(ctx, true, "mum@example.com"); !errors.Is(err, family.ErrConflict) {
		t.Fatalf("a 409 without JSON: %v", err)
	}
	if err := c.Confirm(ctx, false); errors.Is(err, family.ErrConflict) || err == nil {
		t.Fatalf("a 400: %v", err)
	}
	if errors.Is(family.ErrGone, family.ErrConflict) || errors.Is(&family.StatusError{Code: 429}, family.ErrConflict) {
		t.Fatal("not a 409 taken for one")
	}
}

// A bound phone's Allow of a newer consent than the binding's is kept;
// a refusal, one for another parent, and the same or an older version are
// 409 and change nothing: the binding stands. SetConsent puts a binding
// at an older version, as one made under it, and only for a bound phone.
func TestConfirmNewerConsent(t *testing.T) {
	srv := familytest.New()
	ts := httptest.NewServer(srv)
	defer ts.Close()
	p, err := (&family.Client{Server: ts.URL}).Pair(context.Background(), family.Pair{})
	if err != nil {
		t.Fatal(err)
	}
	id, err := srv.Claim(p.Code, "mum@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.SetConsent(id, 1); err == nil {
		t.Fatal("the consent of a phone not bound yet set")
	}
	confirm := func(body string) int {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/family/device/confirm", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+p.Token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for _, x := range []struct {
		body          string
		code, consent int
	}{
		{`{"allow":true,"consent":1,"parent":"mum@example.com"}`, 204, 1},
		{`{"allow":false,"consent":2}`, 409, 1},
		{`{"allow":true,"consent":2,"parent":"eve@example.com"}`, 409, 1},
		{`{"allow":true,"consent":1,"parent":"mum@example.com"}`, 409, 1},
		{`{"allow":true,"consent":2,"parent":"mum@example.com"}`, 204, 2},
		{`{"allow":true,"consent":2}`, 409, 2},
		{`{"allow":true,"consent":3}`, 204, 3},
	} {
		code := confirm(x.body)
		if st, _ := srv.Device(id); code != x.code || st.State != family.StateBound || st.Parent != "mum@example.com" || st.Consent != x.consent {
			t.Fatalf("%s: %d, the server %+v; want %d and consent %d", x.body, code, st, x.code, x.consent)
		}
	}
	if err := srv.SetConsent(id, 1); err != nil {
		t.Fatal(err)
	}
	if st, _ := srv.Device(id); st.State != family.StateBound || st.Consent != 1 {
		t.Fatalf("put at version 1: %+v", st)
	}
	if code := confirm(`{"allow":true,"consent":2}`); code != http.StatusNoContent {
		t.Fatalf("an Allow of version 2 after it: %d", code)
	}
	if st, _ := srv.Device(id); st.Consent != 2 {
		t.Fatalf("an Allow of version 2 after it: %+v", st)
	}
}

// A 409 is ErrFull only when its body says "full", as kario-accountsrv's
// answer to an Allow into a full account does; it is ErrConflict all the
// same. An older server's 409, with JSON or without, is ErrConflict only,
// and another status saying "full" is neither.
func TestConfirmFullAnswer(t *testing.T) {
	for _, x := range []struct {
		code           int
		body           string
		conflict, full bool
	}{
		{409, `{"error":"the parent's account manages 10 phones already; allow again once the parent removes one","full":true}`, true, true},
		{409, `{"error":"another parent entered the code since the phone last looked; look again before allowing"}`, true, false},
		{409, `{"error":"the parent's account cannot take this phone"}`, true, false},
		{409, "taken\n", true, false},
		{409, `{"error":"no parent waits to be allowed","full":false}`, true, false},
		{400, `{"error":"bad request","full":true}`, false, false},
	} {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(x.code)
			io.WriteString(w, x.body)
		}))
		c := &family.Client{Server: ts.URL, Token: family.TokenPrefix + "x"}
		err := c.ConfirmFor(context.Background(), true, "mum@example.com")
		ts.Close()
		if err == nil || errors.Is(err, family.ErrConflict) != x.conflict || errors.Is(err, family.ErrFull) != x.full {
			t.Errorf("%d %s: %v (conflict %v, full %v)", x.code, x.body, err, errors.Is(err, family.ErrConflict), errors.Is(err, family.ErrFull))
		}
	}
}

// An Allow into a parent's account that manages as many phones as it may
// is ErrFull: the claim and the pairing stand, and once the parent
// removed a phone the same Allow binds. An Allow for an account deleted
// meanwhile withdraws its claim (ErrConflict, not ErrFull): the code waits
// for a parent again, and another account may enter it.
func TestConfirmIntoAFullAccount(t *testing.T) {
	srv := familytest.New()
	ts := httptest.NewServer(srv)
	defer ts.Close()
	ctx := context.Background()
	c := &family.Client{Server: ts.URL}
	p, _ := c.Pair(ctx, family.Pair{})
	id, err := srv.Claim(p.Code, "mum@example.com")
	if err != nil {
		t.Fatal(err)
	}
	others := srv.Fill("mum@example.com")
	if len(others) != familytest.MaxChildren {
		t.Fatalf("filled with %d phones", len(others))
	}
	c.State(ctx)
	var se *family.StatusError
	err = c.ConfirmFor(ctx, true, "mum@example.com")
	if !errors.Is(err, family.ErrFull) || !errors.Is(err, family.ErrConflict) || !errors.As(err, &se) || se.Code != 409 || !strings.Contains(se.Msg, "allow again once the parent removes one") {
		t.Fatalf("allowed into a full account: %v", err)
	}
	if st, err := c.State(ctx); err != nil || st.State != family.StateClaimed || st.Parent != "mum@example.com" {
		t.Fatalf("the claim after: %+v %v", st, err)
	}
	if err := srv.Unbind(others[0]); err != nil {
		t.Fatal(err)
	}
	if err := c.ConfirmFor(ctx, true, "mum@example.com"); err != nil {
		t.Fatalf("allowed once a phone was removed: %v", err)
	}
	if st, _ := srv.Device(id); st.State != family.StateBound || st.Parent != "mum@example.com" {
		t.Fatalf("bound: %+v", st)
	}

	c = &family.Client{Server: ts.URL}
	p, _ = c.Pair(ctx, family.Pair{})
	if id, err = srv.Claim(p.Code, "gran@example.com"); err != nil {
		t.Fatal(err)
	}
	c.State(ctx)
	srv.RemoveAccount("gran@example.com")
	err = c.ConfirmFor(ctx, true, "gran@example.com")
	if !errors.Is(err, family.ErrConflict) || errors.Is(err, family.ErrFull) {
		t.Fatalf("allowed for an account gone: %v", err)
	}
	if st, err := c.State(ctx); err != nil || st.State != family.StatePairing || st.Parent != "" {
		t.Fatalf("the code after: %+v %v", st, err)
	}
	if _, err := srv.Claim(p.Code, "gran@example.com"); err == nil {
		t.Fatal("an account gone entered the code")
	}
	if _, err := srv.Claim(p.Code, "dad@example.com"); err != nil {
		t.Fatal(err)
	}
	c.State(ctx)
	if err := c.ConfirmFor(ctx, true, "dad@example.com"); err != nil {
		t.Fatal(err)
	}
	if st, _ := srv.Device(id); st.State != family.StateBound || st.Parent != "dad@example.com" {
		t.Fatalf("bound: %+v", st)
	}
}

// The phone refuses: the pairing ends; and the token goes only over HTTPS
// or to this machine and private networks.
func TestRefuseAndServerOK(t *testing.T) {
	srv := familytest.New()
	ts := httptest.NewServer(srv)
	defer ts.Close()
	ctx := context.Background()
	c := &family.Client{Server: ts.URL}
	p, _ := c.Pair(ctx, family.Pair{})
	if _, err := srv.Claim(p.Code, "eve@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := c.Confirm(ctx, false); err != nil {
		t.Fatal(err)
	}
	if _, err := c.State(ctx); !errors.Is(err, family.ErrGone) || len(srv.Devices()) != 0 {
		t.Fatalf("refused: %v %v", err, srv.Devices())
	}
	for s, ok := range map[string]bool{"https://account.example.cn": true, "http://127.0.0.1:8796": true, "http://192.168.1.5": true,
		"http://account.example.cn": false, "ftp://127.0.0.1": false, "": false} {
		if got := family.ServerOK(s) == nil; got != ok {
			t.Errorf("%q: %v", s, got)
		}
	}
}
