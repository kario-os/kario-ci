package shell

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kario-os/kario/account"
	"github.com/kario-os/kario/account/accounttest"
	"github.com/kario-os/kario/appstore"
	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// A sync saying this phone was taken off the account's phones takes its
// grant back, and its paid apps stop saying why and where to put it back,
// across a restart; the sync after it was put back gives the grant again.
// Such an answer for another phone changes nothing, nor does an answer or
// a paid order's grant signed before the removal.
func TestApplySyncRemoved(t *testing.T) {
	const app = "com.example.paid"
	p := newBuyPhone(t)
	p.c.accounts.file.Accounts = []*accountRecord{{Kind: ui.AccountKario, User: "lei@kario.test"}}
	st := p.c.buyState()
	st.Account, st.Device, st.Licences, st.Grant = "lei@kario.test", "dev1", []string{p.licence(t, "l1", "a1", app)}, p.grant(t, "a1", "dev1")
	if err := p.c.licensedFor(app, "Paid", "dev"); err != nil {
		t.Fatal(err)
	}
	removed := func(device string) *licence.SyncResponse {
		return &licence.SyncResponse{Sync: p.sign(t, licence.FormatSync, licence.Sync{Account: "a1", Device: device, Issued: p.now.Unix(), Removed: p.now.Unix()})}
	}
	if err := p.c.applySync("lei@kario.test", "dev1", "", removed("dev2"), nil); err == nil || st.Grant == "" || st.Removed != 0 {
		t.Fatalf("another phone taken off: %v, %+v", err, st)
	}
	if err := p.c.applySync("lei@kario.test", "dev1", "", removed("dev1"), nil); err != nil {
		t.Fatal(err)
	}
	want := tr.T("This phone was taken off the Kario account's phones, so “%s” does not open: put it back in Settings › Accounts › Kario account › Phones", "Paid")
	if err := p.c.licensedFor(app, "Paid", "dev"); err == nil || err.Error() != want {
		t.Errorf("a paid app on a phone taken off: %v", err)
	}
	if v := p.c.storeStateView(nil); st.Grant != "" || st.Removed != p.now.Unix() || len(st.Licences) != 1 || v.Problem != errPhoneRemoved().Error() || v.Grant != "" {
		t.Errorf("after the sync: %+v, the store app sees %+v", st, v)
	}
	again := &Core{cfg: p.c.cfg, log: p.c.log}
	if err := again.licensedFor(app, "Paid", "dev"); err == nil || err.Error() != want {
		t.Errorf("after a restart: %v", err)
	}
	before := p.now.Add(-time.Minute)
	older := &licence.SyncResponse{Sync: p.sign(t, licence.FormatSync, licence.Sync{Account: "a1", Device: "dev1", Issued: before.Unix()}),
		Grant: p.grant(t, "a1", "dev1"), Licences: []string{st.Licences[0]}}
	if err := p.c.applySync("lei@kario.test", "dev1", "", older, nil); err == nil || st.Removed == 0 || st.Grant != "" {
		t.Fatalf("an answer from before the removal: %v, %+v", err, st)
	}
	paid := &licence.Order{ID: "o1", Status: licence.OrderPaid, Licence: st.Licences[0],
		Grant: p.sign(t, licence.FormatDevice, licence.Device{Account: "a1", Device: "dev1", DeviceKey: "k", Issued: before.Unix(), Until: p.now.Add(time.Hour).Unix()})}
	if err := p.c.keepOrder(buyOrder{ID: "o1", Device: "dev1", App: app, Kind: licence.KindApp}, paid); err == nil || st.Removed == 0 || st.Grant != "" {
		t.Fatalf("an order's grant from before the removal: %v, %+v", err, st)
	}
	if err := p.c.licensedFor(app, "Paid", "dev"); err == nil || err.Error() != want {
		t.Errorf("after the older answers: %v", err)
	}
	back := &licence.SyncResponse{Sync: p.sign(t, licence.FormatSync, licence.Sync{Account: "a1", Device: "dev1", Issued: p.now.Unix()}),
		Grant: p.grant(t, "a1", "dev1"), Licences: []string{st.Licences[0]}}
	if err := p.c.applySync("lei@kario.test", "dev1", "", back, nil); err != nil || st.Removed != 0 || st.Problem != "" || st.Grant == "" {
		t.Fatalf("put back: %v, %+v", err, st)
	}
	if err := p.c.licensedFor(app, "Paid", "dev"); err != nil {
		t.Errorf("a paid app on a phone put back: %v", err)
	}
}

// attestingKeystored has c's keystored attest as phone-keystored does, on
// a real keystore whose root it returns.
func attestingKeystored(t *testing.T, c *Core) *keystore.Roots {
	t.Helper()
	c.cfg.RunDir = t.TempDir()
	c.broker.clients = map[string]*wire.Client{}
	dir := t.TempDir()
	ks, err := keystore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	root, err := keystore.LoadRootPub(keystore.RootPubPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	go wire.Serve(filepath.Join(c.cfg.RunDir, svc.KeystoredSock), func(method string, params json.RawMessage) (any, error) {
		var p struct{ App, Nonce, Alg string }
		_ = json.Unmarshal(params, &p)
		if method != svc.KeyAttest {
			return nil, errors.New("unknown method " + method)
		}
		return ks.Attest(p.App, p.Nonce, p.Alg)
	})
	return root
}

// store.download gives a paid app's package request the licence, this
// phone's grant and the phone's attestation over that very request (its
// method and path); it signs nothing for another app's path or another
// place, nor without a licence the app may start with.
func TestStoreDownload(t *testing.T) {
	const app = "com.example.paid"
	lt, _ := stCore(t)
	c := lt.c
	p := newBuyPhone(t)
	c.cfg.AppsDir = p.c.cfg.AppsDir
	c.cfg.AppEnv = []string{ui.EnvStoreServer + "=http://store.test"}
	c.accounts.file.Accounts = []*accountRecord{{Kind: ui.AccountKario, User: "lei@kario.test"}}
	root := attestingKeystored(t, c)
	st := c.buyState()
	st.Account, st.Device, st.Store = "lei@kario.test", "dev1", "dev"
	st.Licences, st.Grant = []string{p.licence(t, "l1", "a1", app)}, p.grant(t, "a1", "dev1")
	path := "/v1/packages/" + app + "/1.0"
	call := func(args ui.StoreDownloadArgs) (ui.StoreDownload, error) {
		t.Helper()
		var got any
		var err error
		done := false
		c.storeDownload(args, func(v any, e error) { got, err, done = v, e, true })
		lt.pump("store.download", func() bool { return done })
		d, _ := got.(ui.StoreDownload)
		return d, err
	}
	d, err := call(ui.StoreDownloadArgs{App: app, Path: path})
	header := func(k string) []byte {
		raw, _ := base64.StdEncoding.DecodeString(d.Headers[k])
		return raw
	}
	var att ui.Attestation
	if err != nil || string(header(licence.HeaderLicence)) != st.Licences[0] || string(header(licence.HeaderGrant)) != st.Grant ||
		json.Unmarshal(header(licence.HeaderDevice), &att) != nil {
		t.Fatalf("%v %+v", err, d)
	}
	if _, err := licence.RequestTime(att.Nonce, "GET", path); err != nil {
		t.Errorf("the attestation's nonce %q: %v", att.Nonce, err)
	}
	if err := keystore.VerifyAttestation(root, &att, licence.StoreIdentity, att.Nonce); err != nil {
		t.Errorf("the attestation: %v", err)
	}
	for name, args := range map[string]ui.StoreDownloadArgs{
		"another app's package": {App: app, Path: "/v1/packages/com.example.other/1.0"},
		"a query":               {App: app, Path: path + "?arch=arm64"},
		"no app":                {Path: path},
		"another place":         {App: app, Path: "/v1/store/orders/" + app + "/"},
	} {
		if _, err := call(args); err == nil {
			t.Errorf("%s: signed", name)
		}
	}
	other := "/v1/packages/com.example.other/1.0"
	if _, err := call(ui.StoreDownloadArgs{App: "com.example.other", Path: other}); err == nil ||
		err.Error() != tr.T("“%s” is a paid app: buy it or restore your purchases in the Store", "com.example.other") {
		t.Errorf("an app not bought: %v", err)
	}
	st.Grant, st.Removed = "", p.now.Unix()
	if _, err := call(ui.StoreDownloadArgs{App: app, Path: path}); err == nil ||
		err.Error() != tr.T("This phone was taken off the Kario account's phones, so “%s” does not open: put it back in Settings › Accounts › Kario account › Phones", app) {
		t.Errorf("a phone taken off: %v", err)
	}
	st.Grant, st.Removed = p.grant(t, "a1", "dev1"), 0
	c.accounts.file.Accounts[0].User = "han@kario.test"
	if _, err := call(ui.StoreDownloadArgs{App: app, Path: path}); err == nil {
		t.Error("signed for another account signed in")
	}
}

// The list marks this phone; a change's page says which phone, of which
// account (masked), what it does to its paid apps and its device ID,
// with no "|" (the keystore signs it). The phone's name, as the store
// gives it, is quoted in a line of its own: what would start a line of
// its own in it (a line separator, which the store lets through) is a
// space.
func TestDevicesView(t *testing.T) {
	l := &licence.DeviceList{Max: 5, Devices: []licence.AccountDevice{{ID: "dev1", Name: "Kario (qemu-t9)", Added: 1, Seen: 2}, {ID: "dev2", Seen: 3}}}
	v := devicesView("alice@kario.test", "dev2", l)
	if v.Account != "al***@kario.test" || v.This != "dev2" || v.Max != 5 || len(v.Devices) != 2 || v.Devices[0].This || !v.Devices[1].This ||
		v.Devices[0].Name != "Kario (qemu-t9)" || v.Devices[0].Added != 1 || v.Devices[0].Seen != 2 {
		t.Errorf("%+v", v)
	}
	if v := devicesView("alice@kario.test", "dev3", &licence.DeviceList{Removed: true}); v.Devices == nil || len(v.Devices) != 0 || !v.Removed {
		t.Errorf("a phone taken off: %+v", v)
	}
	other, quotes := devicePrompt("alice@kario.test", "dev2", licence.AccountDevice{ID: "dev1", Name: "Old|phone\u2028Device ID: dev2"}, false)
	this, _ := devicePrompt("alice@kario.test", "dev2", licence.AccountDevice{ID: "dev2"}, false)
	add, _ := devicePrompt("alice@kario.test", "dev2", licence.AccountDevice{ID: "dev2", Name: "Kario"}, true)
	for _, tc := range []struct{ got, want string }{
		{other, tr.T("Take another phone off the Kario account's phones?")},
		{other, tr.T("Kario account: %s", "al***@kario.test")},
		{other, tr.T("Phone: “%s”", "Old/phone Device ID: dev2")},
		{other, tr.T("Its paid apps stop at its next sync, until it is put back on; what was bought stays with the account")},
		{other, tr.T("Device ID: %s", "dev1")},
		{this, tr.T("Take this phone off the Kario account's phones?")},
		{this, tr.T("Phone: “%s”", "dev2")},
		{add, tr.T("Add this phone to the Kario account's phones?")},
		{add, tr.T("Kario account: %s", "al***@kario.test")},
		{add, tr.T("Phone: “%s”", "Kario")},
	} {
		if !slices.Contains(strings.Split(tc.got, "\n"), tc.want) {
			t.Errorf("no %q in:\n%s", tc.want, tc.got)
		}
	}
	if strings.Contains(other, "|") || strings.Count(other, "\n") != 4 {
		t.Errorf("a | or a line of the name's own in:\n%s", other)
	}
	open, closing, _ := strings.Cut(tr.T("Phone: “%s”", "\x00"), "\x00")
	idLabel, _, _ := strings.Cut(tr.T("Device ID: %s", "\x00"), "\x00")
	from, at := utf8.RuneCountInString(open), utf8.RuneCountInString(idLabel)
	if want := []FrameQuote{
		{Line: 2, Keep: utf8.RuneCountInString(closing), Spans: [][2]int{{from, from + utf8.RuneCountInString("Old/phone Device ID: dev2")}}},
		{Line: 4, Spans: [][2]int{{at, at + len("dev1")}}},
	}; !reflect.DeepEqual(quotes, want) {
		t.Errorf("the quoted lines %+v, want %+v", quotes, want)
	}
}

// A phone's name exactly as wide as the account-phones page's line, then
// a device ID, starts no line of the page but the system's own device ID:
// the name never starts a line, too wide for one it is cut short in its
// middle, its closing quote mark kept, and the frame asks the pixel
// renderers for the same (quotes).
func TestDevicesPageQuotesStartNoLine(t *testing.T) {
	// In Spanish the system's own device ID line is wider than the page's
	// text column and wraps in the label.
	t.Setenv("PHONE_LANG", "")
	c := textCore(t)
	a := c.appByID("com.test.a")
	open, closing, _ := strings.Cut(tr.T("Phone: “%s”", "\x00"), "\x00")
	fill := c.cfg.W - 6 - cv.StringWidth(open) // the page's text column (authOverlay.render)
	name := strings.Repeat("\u5bbd", fill/2) + strings.Repeat("x", fill%2) + tr.T("Device ID: %s", "PH-000000000000")
	prompt, quotes := devicePrompt("alice@kario.test", "PH-111111111111", licence.AccountDevice{ID: "PH-222222222222", Name: name}, false)
	c.confirmStore(a, prompt, quotes, func() string { return "" }, func(ui.KeyProof, error) {})
	label, _, _ := strings.Cut(tr.T("Device ID: %s", "\x00"), "\x00")
	screen := c.Render().Plain()
	var ids []string
	for _, row := range strings.Split(screen, "\n") {
		if row = strings.Trim(row, "║ "); strings.HasPrefix(row, label) {
			ids = append(ids, row)
		}
	}
	if want := tr.T("Device ID: %s", "PH-222222222222"); !slices.Equal(ids, []string{want}) {
		t.Errorf("the lines starting %q: %q, want only %q:\n%s", label, ids, want, screen)
	}
	o, ok := overlayOf[*authOverlay](c)
	if !ok {
		t.Fatal("no page")
	}
	f := o.frame(c)
	var kept []string
	for _, q := range f.Quotes {
		r := []rune(f.Lines[q.Line])
		kept = append(kept, fmt.Sprintf("%d:%s", q.Line, string(r[len(r)-q.Keep:])))
	}
	_, id, _ := strings.Cut(tr.T("App: %s (%s)", "\x00", a.M.ID), "\x00")
	if want := []string{"0:" + id, "3:" + closing, "5:"}; !slices.Equal(kept, want) {
		t.Errorf("the frame's quoted lines, each with what it keeps: %q, want %q", kept, want)
	}
}

// OtherPhoneExample (the selftest's store-phone) plays another phone of
// the account signed in to a store that knows buyers by the account
// server's assertions: the store lists it under its name, its device ID
// its key's and the same for the same id each time, beside none of this
// phone (which did not sync); for an account not signed in it plays none.
func TestOtherPhoneExample(t *testing.T) {
	const user, id = "bob@kario.test", "PH-selftest-old"
	rt := newResetTest(t)
	c := rt.c
	skew := c.clockSkew
	auth := accounttest.New()
	auth.AddAccount(user, 0)
	auth.CodeInterval = 0
	auth.Now = func() time.Time { return time.Now().Add(skew) }
	ts := httptest.NewServer(auth)
	t.Cleanup(ts.Close)
	c.cfg.AccountURL = ts.URL
	cl := &account.Client{Server: ts.URL}
	ctx := context.Background()
	if _, err := cl.RequestCode(ctx, user); err != nil {
		t.Fatal(err)
	}
	dev, err := cl.SignIn(ctx, account.SignIn{Email: user, Code: auth.LastCode(user), Device: "Kario"})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := rt.ks.SealSecret("carddav:a1", []byte(dev.Password))
	if err != nil {
		t.Fatal(err)
	}
	c.accounts.file.Accounts = []*accountRecord{{ID: "a1", Kind: ui.AccountKario, User: user, Sealed: sealed, Device: dev.Name}}

	dir := t.TempDir()
	store, err := pkg.DevStore(dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	s := appstore.New(dir, store, "token")
	s.Clock = func() time.Time { return time.Now().Add(skew) }
	srv := httptest.NewUnstartedServer(s.Routes())
	base := "http://" + srv.Listener.Addr().String()
	origin, err := licence.Origin(base)
	if err != nil {
		t.Fatal(err)
	}
	s.Accounts = &appstore.AssertAccounts{Roots: auth.AssertRoots, Audience: origin, Clock: s.Clock}
	srv.Start()
	t.Cleanup(srv.Close)
	c.cfg.AppEnv = []string{ui.EnvStoreServer + "=" + base}

	if err := c.OtherPhoneExample("alice@kario.test", id, "Alice's"); err == nil {
		t.Error("played a phone of an account not signed in")
	}
	for range 2 {
		if err := c.OtherPhoneExample(user, id, "Old phone"); err != nil {
			t.Fatal(err)
		}
	}
	seed := sha256.Sum256([]byte(id))
	want := keystore.DeviceIDFor(ed25519.NewKeyFromSeed(seed[:]).Public().(ed25519.PublicKey))
	var who *storeWho
	var l *licence.DeviceList
	done := false
	c.fetchDevices(user, base, func(w *storeWho, got *licence.DeviceList, e error) { who, l, err, done = w, got, e, true })
	rt.pump("the account's phones", func() bool { return done })
	if err != nil || who == nil || who.name != user || len(l.Devices) != 1 || l.Devices[0].ID != want || l.Devices[0].Name != "Old phone" || who.device == want {
		t.Fatalf("the account's phones: %+v %+v, %v", who, l, err)
	}
}
