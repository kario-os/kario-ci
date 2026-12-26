package shell

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/family"
	"github.com/kario-os/kario/family/familytest"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/location"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// famTest is minor mode on (PIN 1357) with phone-keystored's parental PIN
// and sealed secrets, and an account server in memory; down makes it
// answer 503, hold keeps its answers to a request.
type famTest struct {
	*locTest
	apps   map[string]*App
	srv    *familytest.Server
	ks     *keystore.Store
	down   atomic.Bool
	mu     sync.Mutex
	gates  map[string]*famGate
	asked  map[string]int
	bodies map[string][]byte
}

// famGate holds the server's answers to a request until it is let go;
// held is closed when the first came. The server answers as it stands
// when the gate opens.
type famGate struct {
	held, open chan struct{}
	came, let  sync.Once
}

// hold holds the server's answers to req ("METHOD path") from now until
// the gate is let go.
func (ft *famTest) hold(req string) *famGate {
	g := &famGate{held: make(chan struct{}), open: make(chan struct{})}
	ft.mu.Lock()
	ft.gates[req] = g
	ft.mu.Unlock()
	ft.t.Cleanup(func() { ft.letGo(req, g) })
	return g
}

func (ft *famTest) letGo(req string, g *famGate) {
	ft.mu.Lock()
	if ft.gates[req] == g {
		delete(ft.gates, req)
	}
	ft.mu.Unlock()
	g.let.Do(func() { close(g.open) })
}

// wait waits for the request the gate holds.
func (g *famGate) wait(t *testing.T) {
	t.Helper()
	select {
	case <-g.held:
	case <-time.After(raceScale * 30 * time.Second):
		t.Fatal("the phone did not make the request held")
	}
}

// requests is how many of req the phone made.
func (ft *famTest) requests(req string) int {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	return ft.asked[req]
}

// body is what the phone sent with its last req, as JSON decodes it.
func (ft *famTest) body(req string) map[string]any {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	var m map[string]any
	_ = json.Unmarshal(ft.bodies[req], &m)
	return m
}

// idle runs what the loop has for a moment, the gates holding.
func (ft *famTest) idle() {
	for end := time.After(100 * time.Millisecond); ; {
		select {
		case f := <-ft.c.ev:
			f()
		case <-end:
			return
		}
	}
}

func newFamTest(t *testing.T) *famTest { return newFamTestFrom(t, 0) }

// newFamTestFrom is newFamTest on a machine whose clock is machine ahead
// of this one's (atMachineTimes).
func newFamTestFrom(t *testing.T, machine time.Duration) *famTest {
	lt, apps := stCoreFrom(t, machine)
	c := lt.c
	jobsWritten(t, c)
	c.cfg.RunDir = t.TempDir()
	c.broker.clients = map[string]*wire.Client{}
	ks, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	go wire.Serve(filepath.Join(c.cfg.RunDir, svc.KeystoredSock), func(method string, params json.RawMessage) (any, error) {
		var p struct{ Old, PIN, Purpose, Data, Sealed string }
		_ = json.Unmarshal(params, &p)
		switch method {
		case keystore.MethodParentStatus:
			return ks.ParentStatus(), nil
		case keystore.MethodParentSetPIN:
			return ks.SetParentPIN(p.Old, p.PIN)
		case keystore.MethodParentClearPIN:
			return ks.ClearParentPIN(p.Old)
		case keystore.MethodParentVerify:
			return ks.VerifyParentPIN(p.PIN)
		case keystore.MethodParentResetPIN:
			return ks.ResetParentPIN(p.PIN)
		case keystore.MethodSecretSeal:
			plain, _ := base64.StdEncoding.DecodeString(p.Data)
			sealed, err := ks.SealSecret(p.Purpose, plain)
			return map[string]string{"sealed": sealed}, err
		case keystore.MethodSecretOpen:
			plain, err := ks.OpenSecret(p.Purpose, p.Sealed)
			return map[string]string{"data": base64.StdEncoding.EncodeToString(plain)}, err
		}
		return nil, errors.New("unknown method " + method)
	})
	ft := &famTest{locTest: lt, apps: apps, srv: familytest.New(), ks: ks, gates: map[string]*famGate{}, asked: map[string]int{}, bodies: map[string][]byte{}}
	off := c.clockSkew
	ft.srv.Now = func() time.Time { return time.Now().Add(off) }
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := r.Method + " " + r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		ft.mu.Lock()
		ft.asked[req]++
		ft.bodies[req] = raw
		g := ft.gates[req]
		ft.mu.Unlock()
		if g != nil {
			g.came.Do(func() { close(g.held) })
			select {
			case <-g.open:
			case <-r.Context().Done():
				return
			}
		}
		if ft.down.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		ft.srv.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	key := filepath.Join(t.TempDir(), "family.pub")
	_ = os.WriteFile(key, []byte(base64.StdEncoding.EncodeToString(ft.srv.Pub)+"\n"), 0o644)
	c.cfg.AccountURL, c.cfg.FamilyKey = ts.URL, key
	c.setForeground(apps[appSettings])
	ft.set(ui.SettingMinorMode, 1, "")
	enterPIN(lt, "1357")
	enterPIN(lt, "1357")
	if !c.minorOn() {
		t.Fatal("minor mode is off")
	}
	return ft
}

// set is settings.set as Settings sends it; the answer comes back when the
// change (and the request it makes) is done.
func (ft *famTest) set(key string, v float64, text string) error {
	ft.t.Helper()
	var got []error
	ft.c.minorSetting(ui.SettingArgs{Key: key, Value: v, Text: text}, func(err error) { got = append(got, err) })
	if _, ok := overlayOf[*parentPadOverlay](ft.c); ok {
		return nil
	}
	ft.pump(key, func() bool { return len(got) > 0 })
	return got[0]
}

// tick asks the server now (as a push or the job make the phone do) and
// waits for the answer.
func (ft *famTest) tick() {
	ft.t.Helper()
	f := ft.c.family()
	f.due = ft.c.now()
	ft.c.familyTick()
	ft.pump("the account server", func() bool { return !f.busy })
}

// report sends the report now and waits for it.
func (ft *famTest) report() {
	ft.t.Helper()
	f := ft.c.family()
	f.due, f.reportDue = ft.c.now().Add(time.Hour), ft.c.now()
	ft.c.familyTick()
	ft.pump("the report", func() bool { return !f.busy })
}

// claim shows a code and has parent enter it, as the phone then hears; it
// returns the phone's ID at the server.
func (ft *famTest) claim(parent string) string {
	ft.t.Helper()
	c, f := ft.c, ft.c.family()
	if err := ft.set(ui.SettingParentLink, 1, ""); err != nil || f.pair == nil || len(f.pair.code) != family.CodeLen {
		ft.t.Fatalf("link: %v", err)
	}
	if v := c.familyView(); v.State != family.StatePairing || !strings.HasSuffix(v.URL, "/family/#code="+f.pair.code) {
		ft.t.Fatalf("pairing: %+v", v)
	}
	id, err := ft.srv.Claim(f.pair.code, parent)
	if err != nil {
		ft.t.Fatal(err)
	}
	ft.tick()
	if v := c.familyView(); v.State != family.StateClaimed || v.Parent != parent {
		ft.t.Fatalf("claimed: %+v", v)
	}
	return id
}

// bind links the phone to mum@example.com: the code, the parent's claim,
// the phone's allowing it.
func (ft *famTest) bind() string {
	ft.t.Helper()
	f := ft.c.family()
	id := ft.claim("mum@example.com")
	if err := ft.set(ui.SettingParentConfirm, 1, ""); err != nil || f.file.Bound == nil {
		ft.t.Fatalf("allow: %v", err)
	}
	if st, _ := ft.srv.Device(id); st.State != family.StateBound || st.Consent != family.ConsentVersion {
		ft.t.Fatalf("server: %+v", st)
	}
	return id
}

func famRules() family.Rules {
	return family.Rules{Contacts: []family.Contact{{Name: "Mum", Number: "13900001111"}}, Apps: []string{"com.phone.calc"},
		Limits: map[string]int{"com.phone.calc": 15, appDialer: 5}, Downtime: family.Downtime{On: true, Start: 21 * 60, End: 7 * 60, Apps: []string{appMessages}}}
}

// Binding takes the PIN and the phone's own yes; the parent's signed rules
// then become minor mode's and screen time's (never the phone's own
// limit: it is never held back), the phone reports them with today's
// times, and the token is kept only sealed.
func TestFamilyBindAndPolicy(t *testing.T) {
	ft := newFamTest(t)
	c, f := ft.c, ft.c.family()
	id := ft.bind()
	raw, _ := os.ReadFile(c.familyPath())
	// Base64url has "_": the sealed token may hold TokenPrefix by chance.
	token, err := ft.ks.OpenSecret("family:"+f.file.Bound.Device, f.file.Bound.Sealed)
	if err != nil || !strings.HasPrefix(string(token), family.TokenPrefix) {
		t.Fatalf("the token sealed: %q %v", token, err)
	}
	if !strings.Contains(string(raw), `"token_sealed": "s1.`) || strings.Contains(string(raw), string(token)) {
		t.Fatalf("family.json: %s", raw)
	}
	if _, err := ft.srv.SetRules(id, famRules()); err != nil {
		t.Fatal(err)
	}
	c.ChargeScreenTime("com.phone.calc", 3*time.Minute)
	ft.tick()
	m, st := c.minor(), c.screenTime()
	if !c.minorOn() || len(m.Contacts) != 1 || m.Contacts[0].Number != "13900001111" || c.minorHidden(ft.apps["com.phone.calc"]) || !c.minorHidden(ft.apps[appMessages]) {
		t.Fatalf("minor mode: %+v", m)
	}
	if st.Limits["com.phone.calc"] != 15 || st.Limits[appDialer] != 0 || !st.Downtime.On || st.Downtime.Start != 21*60 || f.file.Bound.Version != 1 {
		t.Fatalf("screen time: %+v %+v", st.Limits, st.Downtime)
	}
	ft.report()
	rep := func() *family.Report { s, _ := ft.srv.Device(id); return s.Report }
	if r := rep(); r == nil || r.Version != 1 || r.Rules.Limits["com.phone.calc"] != 15 || len(r.Apps) != len(c.apps) {
		t.Fatalf("report: %+v", r)
	}
	for _, a := range rep().Apps {
		if a.App == "com.phone.calc" && a.MS < 3*60000 {
			t.Fatalf("calculator's time: %+v", a)
		}
	}
	if v := c.familyView(); v.State != family.StateBound || v.Version != 1 || v.Applied == "" || c.minorView()["remote"].(familyStatus).Parent != "mum@example.com" {
		t.Fatalf("view: %+v", v)
	}
}

// A phone linked before the consent text said what an SOS sends (its
// family.json without the text's version, the server holding version 1)
// asks again: Allow, with the parental PIN, records the version on the
// phone and at the server, naming the parent; unreachable, nothing is
// recorded; a refusal leaves the binding as it was. The same Allow again
// is one; a server that keeps no newer consent (409) leaves it recorded on
// the phone. A phone linked now is not asked.
func TestFamilyConsentAgain(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	i18n.SetLang(i18n.English)
	ft := newFamTest(t)
	c, f := ft.c, ft.c.family()
	asked := func() bool {
		raw, _ := json.Marshal(c.familyView())
		return strings.Contains(string(raw), `"reconsent":true`)
	}
	consent := func() int {
		var saved struct{ Bound struct{ Consent int } }
		raw, _ := os.ReadFile(c.familyPath())
		_ = json.Unmarshal(raw, &saved)
		return saved.Bound.Consent
	}
	confirms := func() int { return ft.requests("POST /v1/family/device/confirm") }
	id := ft.claim("mum@example.com")
	p := f.pair
	req, _ := http.NewRequest(http.MethodPost, p.server+"/v1/family/device/confirm", strings.NewReader(`{"allow":true,"consent":1,"parent":"mum@example.com"}`))
	req.Header.Set("Authorization", "Bearer "+p.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if st, _ := ft.srv.Device(id); resp.StatusCode != http.StatusNoContent || st.State != family.StateBound || st.Consent != 1 {
		t.Fatalf("linked under version 1: %d, the server %+v", resp.StatusCode, st)
	}
	sealed, err := ft.ks.SealSecret("family:"+p.device, []byte(p.token))
	if err != nil {
		t.Fatal(err)
	}
	old, _ := json.Marshal(map[string]any{"bound": map[string]any{"server": p.server, "device": p.device, "token_sealed": sealed,
		"parent": "mum@example.com", "since": c.now().Unix()}})
	if err := os.MkdirAll(filepath.Dir(c.familyPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	load := func() {
		t.Helper()
		if err := os.WriteFile(c.familyPath(), old, 0o600); err != nil {
			t.Fatal(err)
		}
		*f = familyShell{}
		if c.family().file.Bound == nil || !asked() {
			t.Fatalf("linked under version 1, not asked again: %+v", c.familyView())
		}
	}
	load()

	before := confirms()
	ft.set(ui.SettingParentConfirm, 0, "")
	if f.file.Bound == nil || !asked() || confirms() != before {
		t.Fatalf("refused: linked %v, asked %v, %d answers", f.file.Bound != nil, asked(), confirms()-before)
	}
	c.parental.openUntil = time.Time{}
	ft.down.Store(true)
	var got []error
	c.minorSetting(ui.SettingArgs{Key: ui.SettingParentConfirm, Value: 1}, func(err error) { got = append(got, err) })
	if len(got) > 0 {
		t.Fatalf("answered without the parental PIN: %v", got)
	}
	enterPIN(ft.locTest, "1357")
	ft.pump("the answer", func() bool { return len(got) > 0 })
	if got[0] == nil || !strings.Contains(got[0].Error(), "Could not reach the account server") || !asked() || consent() != 0 {
		t.Fatalf("offline: %v, asked %v, family.json's consent %d", got, asked(), consent())
	}
	ft.down.Store(false)
	if err := ft.set(ui.SettingParentConfirm, 1, ""); err != nil || asked() || consent() != family.ConsentVersion {
		t.Fatalf("allowed: %v, asked %v, family.json's consent %d", err, asked(), consent())
	}
	if st, _ := ft.srv.Device(id); st.State != family.StateBound || st.Consent != family.ConsentVersion || ft.body("POST /v1/family/device/confirm")["parent"] != "mum@example.com" {
		t.Fatalf("the server: %+v, sent %v", st, ft.body("POST /v1/family/device/confirm"))
	}
	before = confirms()
	if err := ft.set(ui.SettingParentConfirm, 1, ""); err != nil || confirms() != before {
		t.Fatalf("allowed again: %v, %d answers", err, confirms()-before)
	}

	load()
	if err := ft.set(ui.SettingParentConfirm, 1, ""); err != nil || asked() || consent() != family.ConsentVersion || confirms() != before+1 {
		t.Fatalf("a server keeping no newer consent: %v, asked %v, family.json's consent %d", err, asked(), consent())
	}

	if err := ft.srv.Unbind(id); err != nil {
		t.Fatal(err)
	}
	ft.tick()
	if f.file.Bound != nil {
		t.Fatal("still linked")
	}
	ft.bind()
	if asked() || consent() != family.ConsentVersion {
		t.Fatalf("linked now: asked %v, family.json's consent %d", asked(), consent())
	}
}

// parent-consent puts the binding where a phone linked under an older
// consent text has it: the server holds that version, family.json is as
// that release wrote it (version 1's without one), and the phone asks
// again; parent-consented waits until both sides hold a version, the one
// an Allow then records among them. Neither goes without a binding, and
// parent-consent takes no version the phone does not know.
func TestFamilyConsentSteps(t *testing.T) {
	ft := newFamTest(t)
	c, f := ft.c, ft.c.family()
	f.sim = &familySim{srv: ft.srv}
	r := &Runner{C: c, Out: io.Discard}
	if err := r.step("parent-consent", "1"); err == nil {
		t.Fatal("parent-consent without a binding")
	}
	if err := r.step("parent-consented", "2 50"); err == nil {
		t.Fatal("parent-consented without a binding")
	}
	id := ft.bind()
	if err := r.step("parent-consented", fmt.Sprint(family.ConsentVersion)); err != nil {
		t.Fatalf("linked now: %v", err)
	}
	for _, arg := range []string{"", "0", "x", fmt.Sprint(family.ConsentVersion + 1)} {
		if err := r.step("parent-consent", arg); err == nil {
			t.Errorf("parent-consent %q taken", arg)
		}
	}
	if err := r.step("parent-consent", "1"); err != nil {
		t.Fatal(err)
	}
	var saved struct{ Bound map[string]any }
	raw, _ := os.ReadFile(c.familyPath())
	if err := json.Unmarshal(raw, &saved); err != nil || saved.Bound == nil || saved.Bound["consent"] != nil {
		t.Fatalf("family.json as version 1's release wrote it: %s", raw)
	}
	if st, _ := ft.srv.Device(id); st.State != family.StateBound || st.Consent != 1 || !c.familyView().Reconsent {
		t.Fatalf("the server %+v, asked again %v", st, c.familyView().Reconsent)
	}
	if err := r.step("parent-consented", fmt.Sprintf("%d 50", family.ConsentVersion)); err == nil {
		t.Fatal("parent-consented passed for the current version at version 1")
	}
	if err := r.step("parent-consented", "1"); err != nil {
		t.Fatal(err)
	}
	if err := ft.set(ui.SettingParentConfirm, 1, ""); err != nil {
		t.Fatalf("allowed: %v", err)
	}
	if err := r.step("parent-consented", fmt.Sprint(family.ConsentVersion)); err != nil || c.familyView().Reconsent {
		t.Fatalf("allowed: %v, asked again %v", err, c.familyView().Reconsent)
	}
}

// A policy the phone must not take changes nothing: another key's, another
// phone's, an old one again, an expired one; and a push on the family
// channel is the Shell's, never an app's.
func TestFamilyRefusesPolicies(t *testing.T) {
	ft := newFamTest(t)
	c, f := ft.c, ft.c.family()
	id := ft.bind()
	ft.srv.SetRules(id, famRules())
	ft.tick()
	rec := f.file.Bound
	old := *rec.Policy
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	now := c.now()
	loose := family.Rules{Apps: []string{"com.phone.snake"}, Limits: map[string]int{}}
	sign := func(key ed25519.PrivateKey, device string, version int, issued time.Time) family.Signed {
		s, err := family.Sign(key, family.Policy{Device: device, Version: version, Issued: issued.Unix(), Expires: issued.Add(family.PolicyTTL).Unix(), Parent: "eve@example.com", Rules: loose})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	for name, s := range map[string]family.Signed{
		"another key":   sign(other, id, 2, now),
		"another phone": sign(ft.srv.Key, "fd0000", 2, now),
		"replayed":      old,
		"expired":       sign(ft.srv.Key, id, 2, now.Add(-family.PolicyTTL-time.Hour)),
	} {
		f.err = ""
		c.familyApply(rec, s)
		if c.minorHidden(ft.apps["com.phone.calc"]) || !c.minorHidden(ft.apps["com.phone.snake"]) || rec.Version != 1 || rec.Parent != "mum@example.com" || f.err == "" {
			t.Fatalf("%s: taken (version %d, %q)", name, rec.Version, f.err)
		}
	}
	f.due = c.now().Add(time.Hour)
	c.pushMsg(push.Message{ID: "m1", App: family.PushApp, Data: `{"t":"policy","v":2}`})
	if f.due.After(c.now()) {
		t.Fatal("the push did not make the phone look")
	}
}

// A change on the phone with the PIN after a policy was issued stands over
// that policy and is reported; a policy issued later replaces it.
func TestFamilyLocalChangeWins(t *testing.T) {
	ft := newFamTest(t)
	c, f := ft.c, ft.c.family()
	id := ft.bind()
	ft.srv.SetRules(id, famRules())
	ft.tick()
	now := ft.srv.Now
	ft.srv.Now = func() time.Time { return now().Add(-time.Hour) }
	r := famRules()
	r.Limits["com.phone.calc"] = 60
	ft.srv.SetRules(id, r)
	ft.srv.Now = now
	if err := ft.set(ui.SettingMinorApp, 1, "com.phone.snake"); err != nil || f.file.Bound.Local == 0 {
		t.Fatalf("changed on the phone: %v", err)
	}
	ft.tick()
	if c.screenTime().Limits["com.phone.calc"] != 15 || c.minorHidden(ft.apps["com.phone.snake"]) || f.file.Bound.Version != 2 {
		t.Fatalf("an older policy took over the phone's change: %v", c.screenTime().Limits)
	}
	ft.report()
	if s, _ := ft.srv.Device(id); s.Report == nil || s.Report.Local == 0 || !strings.Contains(strings.Join(s.Report.Rules.Apps, " "), "com.phone.snake") {
		t.Fatalf("report: %+v", s.Report)
	}
	ft.srv.SetRules(id, r)
	ft.tick()
	if c.screenTime().Limits["com.phone.calc"] != 60 || !c.minorHidden(ft.apps["com.phone.snake"]) || f.file.Bound.Local != 0 {
		t.Fatal("a newer policy not applied")
	}
}

// Offline the phone keeps the last good policy and tries again later; the
// parent's unbinding ends the binding and minor mode keeps its rules; minor
// mode off (the PIN) ends it from the phone, told to the server when it
// can be reached.
func TestFamilyOfflineAndUnbinding(t *testing.T) {
	ft := newFamTest(t)
	c, f := ft.c, ft.c.family()
	id := ft.bind()
	ft.srv.SetRules(id, famRules())
	ft.tick()
	ft.down.Store(true)
	ft.tick()
	if f.err == "" || !f.due.After(c.now()) || c.screenTime().Limits["com.phone.calc"] != 15 || f.file.Bound == nil {
		t.Fatalf("offline: %q", f.err)
	}
	ft.down.Store(false)
	ft.srv.Unbind(id)
	f.due = c.now()
	ft.tick()
	if f.file.Bound != nil || !c.minorOn() || c.screenTime().Limits["com.phone.calc"] != 15 || len(c.minor().Contacts) != 1 {
		t.Fatal("after the parent unbound")
	}
	if _, err := os.Stat(c.familyPath()); !os.IsNotExist(err) {
		t.Fatalf("family.json stays: %v", err)
	}
	notified := false
	for _, n := range c.notifs {
		notified = notified || n.n.ID == familyNotif && strings.Contains(n.n.Body, "mum@example.com")
	}
	if !notified {
		t.Fatal("no notification of the end")
	}

	id = ft.bind()
	ft.down.Store(true)
	ft.set(ui.SettingMinorMode, 0, "")
	enterPIN(ft.locTest, "1357")
	if c.minorOn() || f.file.Bound != nil || len(f.file.Leaving) != 1 {
		t.Fatal("minor mode off did not end the binding")
	}
	ft.c.familyTick()
	ft.pump("the unlinking", func() bool { return !f.busy })
	if len(f.file.Leaving) != 1 {
		t.Fatal("forgotten before the server heard")
	}
	ft.down.Store(false)
	f.leaveDue = c.now()
	ft.c.familyTick()
	ft.pump("the unlinking", func() bool { return !f.busy })
	if _, ok := ft.srv.Device(id); ok || len(f.file.Leaving) != 0 {
		t.Fatal("the server still holds the binding")
	}
}

// The remote management case looks for the parent's unlinking in the
// notification centre on the emulator's screen (phone-shell's -size, 40x24
// cells), where the row cuts the notice's title short; its banner, which
// shows the title whole, does not come once Settings alerted
// notifyAlertsPerMinute times in the minute. What the case waits for is on
// that screen.
func TestFamilyUnlinkedAsTheCaseSeesIt(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	i18n.SetLang(i18n.SimplifiedChinese)
	steps := strings.Split(selftestCase(t, "parent-unbind"), "\n")
	var parent, want string
	for i, l := range steps {
		if p, ok := strings.CutPrefix(l, "parent-bind "); ok && parent == "" {
			parent = p
		}
		if l != "parent-unbind" {
			continue
		}
		for _, w := range steps[i+1:] {
			if arg, ok := strings.CutPrefix(w, "wait "); ok {
				want, _ = lastNum(arg, 0)
				break
			}
		}
		break
	}
	if parent == "" || want == "" {
		t.Fatalf("the case binds %q and waits for %q after the unlinking", parent, want)
	}
	var m Manifest
	raw, err := os.ReadFile(filepath.Join("..", "apps", "settings", "manifest.json"))
	if err == nil {
		err = json.Unmarshal(raw, &m)
	}
	if err != nil {
		t.Fatal(err)
	}
	ft := newFamTest(t)
	c, f, settings := ft.c, ft.c.family(), ft.apps[appSettings]
	settings.M.Name, settings.M.Icon = m.Name, m.Icon
	id := ft.claim(parent)
	if err := ft.set(ui.SettingParentConfirm, 1, ""); err != nil || f.file.Bound == nil {
		t.Fatalf("allow: %v", err)
	}
	c.openSystem("sys.notifs")
	settings.alerts = slices.Repeat([]time.Time{c.now()}, notifyAlertsPerMinute)
	ft.srv.Unbind(id)
	ft.tick()
	if f.file.Bound != nil || !notified(c, familyNotif, parent) || c.bannerUp() != nil {
		t.Fatalf("unlinked: still bound %v, notified %v, banner %+v", f.file.Bound != nil, notified(c, familyNotif, parent), c.bannerUp())
	}
	c.cfg.W, c.cfg.H = 40, 24
	if screen := c.Render().Plain(); !strings.Contains(screen, want) {
		t.Fatalf("the case waits for %q on:\n%s", want, screen)
	}
}

// The parent asks where the phone is: the phone says so in a notification,
// turns the receiver on and answers once with the fix; with location off it
// answers so.
func TestFamilyLocate(t *testing.T) {
	ft := newFamTest(t)
	c, f := ft.c, ft.c.family()
	id := ft.bind()
	ft.tick()
	req, _ := ft.srv.Locate(id)
	ft.tick()
	if f.locate != req || !c.loc.running {
		t.Fatalf("not locating: %q, receiver %v", f.locate, c.loc.running)
	}
	notice := false
	for _, n := range c.notifs {
		notice = notice || n.n.ID == familyLocNotif && strings.Contains(n.n.Body, "mum@example.com")
	}
	if !notice {
		t.Fatal("no notice to the child")
	}
	ft.fix(location.Fix{Lat: 31.2304, Lon: 121.4737, AccuracyM: 8})
	ft.pump("the answer", func() bool { s, _ := ft.srv.Device(id); return s.Location != nil })
	if s, _ := ft.srv.Device(id); s.Location.Lat != 31.2304 || s.Location.Request != req || f.locate != "" {
		t.Fatalf("location: %+v", s.Location)
	}
	if r := c.locationView()["recent"].([]locAccess); len(r) != 1 || r[0].System != locFamily || r[0].Name != "mum@example.com" || !c.locatingBg() {
		t.Fatalf("Settings › Location's record: %+v, out of sight %v", r, c.locatingBg())
	}
	c.settings.LocationOff = true
	req, _ = ft.srv.Locate(id)
	ft.tick()
	ft.pump("the answer", func() bool { s, _ := ft.srv.Device(id); return s.Location.Request == req })
	if s, _ := ft.srv.Device(id); s.Location.Error != family.LocOff {
		t.Fatalf("location off: %+v", s.Location)
	}
}

// A selftest part that begins after another in the same Shell finds no
// location fix: the parent's request waits for the receiver, where the
// part's case has moved it, as on a fresh boot. In r126's QEMU run the
// family part's request was answered at once, at the place where the
// positioning part had left the receiver half a minute before.
func TestFamilyLocateAfterAnotherPartsFix(t *testing.T) {
	ft := newFamTest(t)
	c, f := ft.c, ft.c.family()
	id := ft.bind()
	ft.tick()
	// The look at what a part leaves reads Files and the album.
	if c.files == nil {
		c.files = openFiles(filepath.Join(c.cfg.StateDir, "files"), t.Logf)
	}
	if c.media == nil {
		c.media = openMedia(filepath.Join(c.cfg.StateDir, "media"), "", t.Logf)
	}
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	r.bootState, r.bootApps = r.partState(), r.appsRunning()
	r.enterPart("positioning")
	req, _ := ft.srv.Locate(id)
	ft.tick()
	ft.fix(location.Fix{Lat: 30.66, Lon: 104.07, AccuracyM: 4.5})
	ft.pump("the answer", func() bool { s, _ := ft.srv.Device(id); return s.Location != nil && s.Location.Request == req })

	r.enterPart("family")
	req, _ = ft.srv.Locate(id)
	ft.tick()
	if f.locate != req || !c.loc.running {
		t.Fatalf("answered from the part before's fix: waiting for %q, receiver %v", f.locate, c.loc.running)
	}
	ft.fix(location.Fix{Lat: 31.2304, Lon: 121.4737, AccuracyM: 8})
	ft.pump("the answer", func() bool { s, _ := ft.srv.Device(id); return s.Location.Request == req })
	if s, _ := ft.srv.Device(id); s.Location.Lat != 31.2304 {
		t.Fatalf("location: %+v", s.Location)
	}
	if !strings.Contains(out.String(), "  #part family begins as on a fresh boot: forgot the location's last fix, ") {
		t.Fatalf("the part switch said: %q", out.String())
	}
}

// heldChoose runs the held-back (or asking) screen's item as Enter would.
func heldChoose(t *testing.T, c *Core, id string) {
	t.Helper()
	v := c.sys.top()
	i := v.indexOf(id)
	if i < 0 {
		t.Fatalf("%s: no %s on %s", t.Name(), id, v.S.ID)
	}
	n := v.S.Body[i]
	c.systemAction(v, &n, n.Actions[0])
}

func heldItem(c *Core, id string) ui.Node {
	if v := c.sys.top(); v != nil && v.indexOf(id) >= 0 {
		return v.S.Body[v.indexOf(id)]
	}
	return ui.Node{}
}

func notified(c *Core, id, text string) bool {
	for _, n := range c.notifs {
		if n.n.ID == id && strings.Contains(n.n.Title+" "+n.n.Body, text) {
			return true
		}
	}
	return false
}

// The screen holding an app back offers to ask the parent: unlinked it
// says there is no one to ask; linked, the child picks the minutes and
// adds a note, the request goes with the device token, and asking again
// waits for the answer. The parent's yes, signed for that request, gives
// the minutes today, once, and opens the app; a grant that is not this
// phone's, not for a request it sent, not for that app, not today's or
// not the server's gives nothing; a no is told; offline nothing is sent
// and nothing counts; the phone keeps to the requests an hour.
// A phone whose clock is hours off still takes a grant: its time is
// checked against the account server's clock (its answers' Date), not the
// phone's. At 22:30 on the server the phone, 2 hours ahead, is already in
// its next day, and its day still ends within the server's day.
func TestFamilyGrantWithAClockOff(t *testing.T) { atMachineTimes(t, familyGrantWithAClockOff) }

func familyGrantWithAClockOff(t *testing.T, machine time.Duration) {
	ft := newFamTestFrom(t, machine)
	c, f := ft.c, ft.c.family()
	late, _ := clockAt(c.now(), "22:30")
	c.clockSkew += late
	off := c.clockSkew
	ft.srv.Now = func() time.Time { return time.Now().Add(off) }
	calc := ft.apps["com.phone.calc"]
	id := ft.bind()
	c.clockSkew = off + 2*time.Hour
	ft.tick()
	c.screenTime().Limits[calc.M.ID] = 15
	c.ChargeScreenTime(calc.M.ID, 16*time.Minute)
	c.Launch(calc, "")
	heldChoose(t, c, "held-ask")
	heldChoose(t, c, "ask-30")
	ft.pump("the request", func() bool { return !f.busy })
	qs, _ := ft.srv.Asks(id)
	if len(qs) != 1 {
		t.Fatalf("asked: %+v", qs)
	}
	if err := ft.srv.Answer(id, qs[0].ID, true, 20); err != nil {
		t.Fatal(err)
	}
	ft.tick()
	if c.held(calc) != "" || c.screenTime().More[calc.M.ID] < 20 {
		t.Fatalf("the grant with the clock 2 hours ahead: held %q, more %v", c.held(calc), c.screenTime().More)
	}
}

func TestFamilyAskForMoreTime(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	i18n.SetLang(i18n.English)
	ft := newFamTest(t)
	c, f := ft.c, ft.c.family()
	calc := ft.apps["com.phone.calc"]
	id := ft.bind()
	c.screenTime().Limits[calc.M.ID] = 15
	c.ChargeScreenTime(calc.M.ID, 16*time.Minute)
	c.Launch(calc, "")
	if sub := heldItem(c, "held-ask").Subtitle; c.fg != nil || c.sysTop() != "sys.held" || !strings.Contains(sub, "mum@example.com answers") {
		t.Fatalf("linked: %q, %q", c.sysTop(), sub)
	}
	heldChoose(t, c, "held-ask")
	if c.sysTop() != "sys.ask" {
		t.Fatalf("no screen to ask on: %q", c.sysTop())
	}
	c.sys.top().inputs["note"] = "homework\ndone"
	heldChoose(t, c, "ask-30")
	ft.pump("the request", func() bool { return !f.busy })
	qs, _ := ft.srv.Asks(id)
	if c.sysTop() != "sys.held" || len(qs) != 1 || qs[0].Minutes != 30 || qs[0].Note != "homework done" || qs[0].App != calc.M.ID || qs[0].Why != family.WhyLimit {
		t.Fatalf("asked: %q %+v", c.sysTop(), qs)
	}
	if sub := heldItem(c, "held-ask").Subtitle; !strings.Contains(sub, "waiting for the answer") {
		t.Fatalf("after asking: %q", sub)
	}
	heldChoose(t, c, "held-ask")
	if qs, _ := ft.srv.Asks(id); len(qs) != 1 || c.sysTop() != "sys.held" {
		t.Fatal("asked twice for the same app")
	}

	if err := ft.srv.Answer(id, qs[0].ID, true, 20); err != nil {
		t.Fatal(err)
	}
	ft.tick()
	if c.held(calc) != "" || c.fg != calc || c.screenTime().More[calc.M.ID] < 20 || !notified(c, familyAskNotif, "20 more minutes") {
		t.Fatalf("granted: held %q, fg %v, more %v", c.held(calc), c.fg, c.screenTime().More)
	}
	answers := []family.AskState{{ID: qs[0].ID, State: family.AskGranted, Minutes: 20, Grant: qs[0].Signed}}
	more := c.screenTime().More[calc.M.ID]
	c.familyAnswers(f.file.Bound, answers)
	if c.screenTime().More[calc.M.ID] != more {
		t.Fatal("a grant taken twice")
	}

	now, today := c.now(), day(c.now())
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	for name, g := range map[string]struct {
		key     ed25519.PrivateKey
		device  string
		request string
		app     string
		date    string
	}{
		"another key":     {other, id, "", calc.M.ID, today},
		"another phone":   {ft.srv.Key, "fd0000", "", calc.M.ID, today},
		"another request": {ft.srv.Key, id, "a0a0a0a0a0a0", calc.M.ID, today},
		"another app":     {ft.srv.Key, id, "", "com.phone.snake", today},
		"yesterday":       {ft.srv.Key, id, "", calc.M.ID, day(now.AddDate(0, 0, -1))},
	} {
		ask := &familyAsk{Ask: family.Ask{ID: familyID(), App: calc.M.ID, Minutes: 15, Date: today}, At: now.Add(-2 * time.Hour).Unix(), State: family.AskPending}
		f.file.Bound.Asks = append(f.file.Bound.Asks, ask)
		req := g.request
		if req == "" {
			req = ask.ID
		}
		s, err := family.SignGrant(g.key, family.Grant{Device: g.device, Request: req, App: g.app, Date: g.date, Minutes: 200, Issued: now.Unix(), Expires: now.Add(time.Hour).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		f.err = ""
		c.familyAnswers(f.file.Bound, []family.AskState{{ID: ask.ID, State: family.AskGranted, Minutes: 200, Grant: &s}})
		if ask.State == family.AskGranted || c.screenTime().More[calc.M.ID] != more || f.err == "" {
			t.Errorf("%s: taken (%s, more %d)", name, ask.State, c.screenTime().More[calc.M.ID])
		}
	}

	c.ChargeScreenTime(calc.M.ID, 25*time.Minute)
	c.Launch(calc, "")
	if c.sysTop() != "sys.held" {
		t.Fatal("the granted minutes do not end")
	}
	heldChoose(t, c, "held-ask")
	heldChoose(t, c, "ask-15")
	ft.pump("the request", func() bool { return !f.busy })
	qs, _ = ft.srv.Asks(id)
	ft.srv.Answer(id, qs[1].ID, false, 0)
	ft.tick()
	if c.held(calc) != heldLimit || !notified(c, familyAskNotif, "did not give") {
		t.Fatalf("refused: held %q", c.held(calc))
	}

	ft.down.Store(true)
	heldChoose(t, c, "held-ask")
	heldChoose(t, c, "ask-15")
	ft.pump("the request", func() bool { return !f.busy })
	if last := f.file.Bound.Asks[len(f.file.Bound.Asks)-1]; !last.Failed || c.sysTop() != "sys.ask" || !strings.Contains(c.toast.body, "not sent") {
		t.Fatalf("offline: %+v, %q", last, c.sysTop())
	}
	ft.down.Store(false)
	c.back()
	for len(f.file.Bound.Asks) < 12 {
		f.file.Bound.Asks = append(f.file.Bound.Asks, &familyAsk{Ask: family.Ask{ID: familyID(), App: "com.phone.snake", Date: today}, At: now.Unix(), State: family.AskRefused})
	}
	if msg := c.familyAskRefusal(calc.M.ID); !strings.Contains(msg, "in the last hour") {
		t.Fatalf("past %d an hour: %q", family.AsksPerHour, msg)
	}

	ft.srv.Unbind(id)
	ft.tick()
	if sub := heldItem(c, "held-ask").Subtitle; c.sysTop() != "sys.held" || !strings.Contains(sub, "Remote management") {
		t.Fatalf("unlinked: %q, %q", c.sysTop(), sub)
	}
	heldChoose(t, c, "held-ask")
	if c.sysTop() != "sys.held" || c.toast == nil || !strings.Contains(c.toast.body, "No parent's account") {
		t.Fatalf("asked with no one to ask: %q", c.sysTop())
	}
}

// A grant lets the app past downtime for its minutes, counted on the
// screen from now.
func TestFamilyGrantPastDowntime(t *testing.T) {
	ft := newFamTest(t)
	c, f := ft.c, ft.c.family()
	calc := ft.apps["com.phone.calc"]
	id := ft.bind()
	st := c.screenTime()
	st.Downtime.Until = dayMinute(c.now(), st.Downtime.End).UnixMilli()
	c.Launch(calc, "")
	if c.held(calc) != heldDowntime || c.sysTop() != "sys.held" {
		t.Fatalf("not held in downtime: %q", c.held(calc))
	}
	heldChoose(t, c, "held-ask")
	heldChoose(t, c, "ask-15")
	ft.pump("the request", func() bool { return !f.busy })
	qs, _ := ft.srv.Asks(id)
	if len(qs) != 1 || qs[0].Why != family.WhyDowntime {
		t.Fatalf("asked: %+v", qs)
	}
	ft.srv.Answer(id, qs[0].ID, true, 15)
	ft.tick()
	if c.held(calc) != "" || c.fg != calc || !st.Downtime.active(c.now()) {
		t.Fatalf("granted in downtime: %q", c.held(calc))
	}
	c.ChargeScreenTime(calc.M.ID, 16*time.Minute)
	if c.held(calc) != heldDowntime {
		t.Fatal("the pass does not end")
	}
}

// A parent who forgot the PIN: only a linked phone can ask; the parent's
// signed reset, for this phone and the reset asked for, under the
// server's key and in time, lets a new PIN be set once on the system's
// screen; phone-keystored replaces the old one and the server hears. A
// reset that expires before the new PIN is set changes nothing.
// A phone whose clock is hours off still takes the reset the parent
// confirmed and keeps it for its ten minutes on its own clock.
func TestFamilyResetWithAClockOff(t *testing.T) { atMachineTimes(t, familyResetWithAClockOff) }

func familyResetWithAClockOff(t *testing.T, machine time.Duration) {
	ft := newFamTestFrom(t, machine)
	c := ft.c
	id := ft.bind()
	c.clockSkew += 2 * time.Hour
	if err := ft.set(ui.SettingParentReset, 1, ""); err != nil {
		t.Fatal(err)
	}
	if err := ft.srv.ConfirmReset(id); err != nil {
		t.Fatal(err)
	}
	ft.tick()
	if c.familyView().Reset != resetReady {
		t.Fatalf("the reset with the clock 2 hours ahead: %+v", c.familyView())
	}
	c.setForeground(ft.apps[appSettings])
	ft.set(ui.SettingParentReset, 1, "")
	enterPIN(ft.locTest, "2468")
	enterPIN(ft.locTest, "2468")
	if r, _ := ft.ks.VerifyParentPIN("2468"); !r.OK {
		t.Fatal("the new PIN did not take")
	}
}

func TestFamilyPINReset(t *testing.T) {
	if !alone(t) {
		return
	}
	defer i18n.SetLang(i18n.Lang())
	i18n.SetLang(i18n.English)
	ft := newFamTest(t)
	c, f := ft.c, ft.c.family()
	if err := ft.set(ui.SettingParentReset, 1, ""); err == nil || !strings.Contains(err.Error(), "flashing") {
		t.Fatalf("unlinked: %v", err)
	}
	id := ft.bind()
	if err := ft.set(ui.SettingParentReset, 1, ""); err != nil {
		t.Fatal(err)
	}
	if st, _ := ft.srv.Device(id); st.Reset != "asked" || c.familyView().Reset != resetAsked {
		t.Fatalf("asked: %+v %+v", st, c.familyView())
	}
	if err := ft.set(ui.SettingParentReset, 1, ""); err == nil {
		t.Fatal("asked twice")
	}
	rec := f.file.Bound
	now := c.now()
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	for name, r := range map[string]struct {
		key        ed25519.PrivateKey
		device, id string
		issued     time.Time
	}{
		"another key":   {other, id, rec.Reset.ID, now},
		"another phone": {ft.srv.Key, "fd0000", rec.Reset.ID, now},
		"another reset": {ft.srv.Key, id, "r0r0r0r0r0r0", now},
		"expired":       {ft.srv.Key, id, rec.Reset.ID, now.Add(-family.ResetTTL - time.Minute)},
	} {
		s, _ := family.SignReset(r.key, family.Reset{Device: r.device, ID: r.id, Issued: r.issued.Unix(), Expires: r.issued.Add(family.ResetTTL).Unix()})
		f.err = ""
		c.familyResetReady(rec, s)
		if rec.Reset.State != resetAsked || f.err == "" {
			t.Errorf("%s: taken", name)
		}
	}
	if err := ft.srv.ConfirmReset(id); err != nil {
		t.Fatal(err)
	}
	ft.tick()
	if c.familyView().Reset != resetReady || !notified(c, familyResetNotif, "mum@example.com confirmed") {
		t.Fatalf("confirmed: %+v", c.familyView())
	}
	c.setForeground(ft.apps[appSettings])
	ft.set(ui.SettingParentReset, 1, "")
	o, ok := overlayOf[*parentPadOverlay](c)
	if !ok || o.op != "reset" || o.step != 1 {
		t.Fatal("no screen for the new PIN")
	}
	enterPIN(ft.locTest, "2468")
	enterPIN(ft.locTest, "2468")
	noPINScreen(t, c)
	if r, _ := ft.ks.VerifyParentPIN("1357"); r.OK {
		t.Fatal("the old PIN still works")
	}
	if r, _ := ft.ks.VerifyParentPIN("2468"); !r.OK {
		t.Fatal("the new PIN does not work")
	}
	if rec.Reset != nil || rec.ResetDone == "" || !c.minorOn() || !notified(c, familyResetNotif, "the old PIN no longer works") {
		t.Fatalf("after the reset: %+v", rec)
	}
	ft.tick()
	if st, _ := ft.srv.Device(id); st.Reset != "done" || rec.ResetDone != "" {
		t.Fatalf("the server: %+v, %q", st, rec.ResetDone)
	}

	ft.set(ui.SettingParentReset, 1, "")
	ft.srv.ConfirmReset(id)
	ft.tick()
	ft.set(ui.SettingParentReset, 1, "")
	enterPIN(ft.locTest, "3579")
	c.clockSkew += family.ResetTTL
	enterPIN(ft.locTest, "3579")
	noPINScreen(t, c)
	if r, _ := ft.ks.VerifyParentPIN("2468"); !r.OK || c.familyView().Reset != "" {
		t.Fatalf("an expired reset changed the PIN (%+v)", c.familyView())
	}
}

// The answer to the parent who entered the code, given while the phone
// asks the server about the code (every familyPoll), waits for that
// request and then goes, never "Busy" (r122's product selftest: Allow
// pressed then, the consent page stayed). Given twice it goes once. What
// the poll brought counts first: a code expired or a claim withdrawn
// meanwhile is said, and a claim by another account is not allowed unseen.
func TestFamilyAnswerWaitsForThePoll(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	i18n.SetLang(i18n.English)
	for _, x := range []struct {
		name     string
		allow    bool
		withdraw bool
		another  string
		expired  bool
		want     string
		shows    string
	}{
		{name: "allow", allow: true},
		{name: "refuse"},
		{name: "code expired", allow: true, expired: true, want: "The code expired"},
		{name: "claim withdrawn", allow: true, withdraw: true, want: "No parent is waiting", shows: family.StatePairing},
		{name: "another account", allow: true, withdraw: true, another: "eve@example.com", want: "eve@example.com entered the code", shows: family.StateClaimed},
	} {
		t.Run(x.name, func(t *testing.T) {
			ft := newFamTest(t)
			c, f := ft.c, ft.c.family()
			id := ft.claim("mum@example.com")
			poll := ft.hold("GET /v1/family/device")
			f.due = c.now()
			c.familyTick()
			poll.wait(t)
			if x.expired {
				now := ft.srv.Now
				ft.srv.Now = func() time.Time { return now().Add(family.CodeTTL + time.Second) }
			}
			if x.withdraw {
				if err := ft.srv.Withdraw(id, "mum@example.com"); err != nil {
					t.Fatal(err)
				}
			}
			if x.another != "" {
				if _, err := ft.srv.Claim(f.pair.code, x.another); err != nil {
					t.Fatal(err)
				}
			}
			var got []error
			for range 2 {
				c.minorSetting(ui.SettingArgs{Key: ui.SettingParentConfirm, Value: map[bool]float64{true: 1}[x.allow]}, func(err error) { got = append(got, err) })
			}
			ft.idle()
			if len(got) > 0 || ft.requests("POST /v1/family/device/confirm") > 0 {
				t.Fatalf("answered while the poll was out: %v", got)
			}
			ft.letGo("GET /v1/family/device", poll)
			ft.pump("the answers", func() bool { return len(got) == 2 && !f.busy })
			for _, err := range got {
				if x.want == "" && err != nil || x.want != "" && (err == nil || !strings.Contains(err.Error(), x.want)) {
					t.Fatalf("answers %v, want %q", got, x.want)
				}
			}
			st, there := ft.srv.Device(id)
			switch {
			case x.want == "" && ft.requests("POST /v1/family/device/confirm") != 1:
				t.Fatalf("%d answers went to the server", ft.requests("POST /v1/family/device/confirm"))
			case x.want != "" && ft.requests("POST /v1/family/device/confirm") != 0:
				t.Fatal("answered the server all the same")
			case x.allow && x.want == "" && (f.file.Bound == nil || f.file.Bound.Parent != "mum@example.com" || st.State != family.StateBound):
				t.Fatalf("not managed: %+v, the server %+v", f.file.Bound, st)
			case !x.allow && (f.file.Bound != nil || f.pair != nil || there):
				t.Fatalf("refused, still %+v %+v, the server %v", f.file.Bound, f.pair, there)
			case x.want != "" && f.file.Bound != nil:
				t.Fatalf("managed by %s", f.file.Bound.Parent)
			case x.shows != "" && c.familyView().State != x.shows:
				t.Fatalf("the screen shows %+v", c.familyView())
			}
		})
	}
}

// The claim changes at the server after the phone's last look and before
// its answer: the parent withdraws it, and another account may enter the
// code. The server refuses the answer (409); the phone keeps the code,
// looks again at once and shows what the server says, and the user
// answers that. A look whose answer was lost on the way left the server
// knowing the new claim and the phone not: the parent the phone names with
// its Allow has the server refuse it all the same.
func TestFamilyClaimChangedBeforeTheAnswer(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	i18n.SetLang(i18n.English)
	for _, x := range []struct {
		name    string
		allow   bool
		another string
		lost    bool
		want    string
	}{
		{name: "withdrawn", allow: true, want: "No parent is waiting"},
		{name: "refused after a withdrawal", want: "No parent is waiting"},
		{name: "another account", allow: true, another: "eve@example.com", want: "eve@example.com entered the code"},
		{name: "the look's answer lost", allow: true, another: "eve@example.com", lost: true, want: "eve@example.com entered the code"},
	} {
		t.Run(x.name, func(t *testing.T) {
			ft := newFamTest(t)
			c, f := ft.c, ft.c.family()
			id := ft.claim("mum@example.com")
			code := f.pair.code
			if err := ft.srv.Withdraw(id, "mum@example.com"); err != nil {
				t.Fatal(err)
			}
			if x.another != "" {
				if _, err := ft.srv.Claim(code, x.another); err != nil {
					t.Fatal(err)
				}
			}
			if x.lost {
				look := httptest.NewRequest(http.MethodGet, "/v1/family/device", nil)
				look.Header.Set("Authorization", "Bearer "+f.pair.token)
				ft.srv.ServeHTTP(httptest.NewRecorder(), look)
			}
			err := ft.set(ui.SettingParentConfirm, map[bool]float64{true: 1}[x.allow], "")
			parent, state := x.another, family.StateClaimed
			if parent == "" {
				state = family.StatePairing
			}
			v := c.familyView()
			st, _ := ft.srv.Device(id)
			switch {
			case err == nil || !strings.Contains(err.Error(), x.want):
				t.Fatalf("the answer: %v, want %q", err, x.want)
			case f.pair == nil || f.pair.code != code || f.file.Bound != nil:
				t.Fatalf("the code is gone: %+v, managed %+v", f.pair, f.file.Bound)
			case v.State != state || v.Parent != parent || v.Code != code:
				t.Fatalf("the screen shows %+v", v)
			case st.State != state || st.Parent != parent:
				t.Fatalf("the server: %+v", st)
			}
			if parent == "" {
				parent = "mum@example.com"
				if _, err := ft.srv.Claim(code, parent); err != nil {
					t.Fatal(err)
				}
				ft.tick()
			}
			if err := ft.set(ui.SettingParentConfirm, 1, ""); err != nil || f.file.Bound == nil || f.file.Bound.Parent != parent {
				t.Fatalf("allowed again: %v, managed %+v", err, f.file.Bound)
			}
			if st, _ := ft.srv.Device(id); st.State != family.StateBound || st.Parent != parent {
				t.Fatalf("the server: %+v", st)
			}
		})
	}
}

// The look after an answer the server refused (409) can fail: the code
// stays for the next look; or find the code expired: it ends.
func TestFamilyLookAfterARefusedAnswer(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	i18n.SetLang(i18n.English)
	for _, x := range []struct {
		name    string
		expired bool
		want    string
	}{
		{name: "the look fails", want: "Could not reach the account server"},
		{name: "the code expired", expired: true, want: "The code expired"},
	} {
		t.Run(x.name, func(t *testing.T) {
			ft := newFamTest(t)
			c, f := ft.c, ft.c.family()
			id := ft.claim("mum@example.com")
			if err := ft.srv.Withdraw(id, "mum@example.com"); err != nil {
				t.Fatal(err)
			}
			look := ft.hold("GET /v1/family/device")
			var got []error
			c.minorSetting(ui.SettingArgs{Key: ui.SettingParentConfirm, Value: 1}, func(err error) { got = append(got, err) })
			look.wait(t)
			if x.expired {
				now := ft.srv.Now
				ft.srv.Now = func() time.Time { return now().Add(family.CodeTTL + time.Second) }
			} else {
				ft.down.Store(true)
			}
			ft.letGo("GET /v1/family/device", look)
			ft.pump("the answer", func() bool { return len(got) > 0 && !f.busy })
			if kept := f.pair != nil; got[0] == nil || !strings.Contains(got[0].Error(), x.want) || kept == x.expired || f.file.Bound != nil {
				t.Fatalf("the answer %v, the code kept %v, managed %+v", got[0], kept, f.file.Bound)
			}
		})
	}
}

// An Allow into a parent's account that cannot take another phone (409,
// "full") keeps the code and the claim and says so, not that another
// account entered the code; once the parent removed a phone, Allow again
// binds. An Allow for an account deleted meanwhile finds the code waiting
// for a parent again, for another account to enter.
func TestFamilyAllowIntoAFullAccount(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	i18n.SetLang(i18n.English)
	t.Run("full", func(t *testing.T) {
		ft := newFamTest(t)
		c, f := ft.c, ft.c.family()
		id := ft.claim("mum@example.com")
		code := f.pair.code
		others := ft.srv.Fill("mum@example.com")
		err := ft.set(ui.SettingParentConfirm, 1, "")
		v := c.familyView()
		st, _ := ft.srv.Device(id)
		switch {
		case err == nil || err.Error() != "mum@example.com's account cannot take another phone; allow again once they remove one":
			t.Fatalf("the answer: %v", err)
		case f.pair == nil || f.pair.code != code || f.file.Bound != nil:
			t.Fatalf("the code is gone: %+v, managed %+v", f.pair, f.file.Bound)
		case v.State != family.StateClaimed || v.Parent != "mum@example.com" || v.Code != code:
			t.Fatalf("the screen shows %+v", v)
		case st.State != family.StateClaimed || st.Parent != "mum@example.com":
			t.Fatalf("the server: %+v", st)
		}
		if err := ft.srv.Unbind(others[0]); err != nil {
			t.Fatal(err)
		}
		if err := ft.set(ui.SettingParentConfirm, 1, ""); err != nil || f.file.Bound == nil || f.file.Bound.Parent != "mum@example.com" {
			t.Fatalf("allowed again: %v, managed %+v", err, f.file.Bound)
		}
		if st, _ := ft.srv.Device(id); st.State != family.StateBound || st.Parent != "mum@example.com" {
			t.Fatalf("the server: %+v", st)
		}
	})
	t.Run("account gone", func(t *testing.T) {
		ft := newFamTest(t)
		c, f := ft.c, ft.c.family()
		id := ft.claim("gran@example.com")
		code := f.pair.code
		ft.srv.RemoveAccount("gran@example.com")
		err := ft.set(ui.SettingParentConfirm, 1, "")
		if v := c.familyView(); err == nil || !strings.Contains(err.Error(), "No parent is waiting") || f.pair == nil || f.pair.code != code || v.State != family.StatePairing || v.Parent != "" {
			t.Fatalf("the answer: %v, the screen shows %+v", err, v)
		}
		if _, err := ft.srv.Claim(code, "dad@example.com"); err != nil {
			t.Fatal(err)
		}
		ft.tick()
		if err := ft.set(ui.SettingParentConfirm, 1, ""); err != nil || f.file.Bound == nil || f.file.Bound.Parent != "dad@example.com" {
			t.Fatalf("allowed dad: %v, managed %+v", err, f.file.Bound)
		}
		if st, _ := ft.srv.Device(id); st.State != family.StateBound || st.Parent != "dad@example.com" {
			t.Fatalf("the server: %+v", st)
		}
	})
}

// Linking while the phone tells the server of an unlinking waits for that
// and then shows the code.
func TestFamilyLinkWaitsForTheUnlinking(t *testing.T) {
	ft := newFamTest(t)
	c, f := ft.c, ft.c.family()
	id := ft.bind()
	if err := ft.set(ui.SettingParentLink, 0, ""); err != nil || f.file.Bound != nil || len(f.file.Leaving) != 1 {
		t.Fatalf("unlink: %v", err)
	}
	leave := ft.hold("DELETE /v1/family/device")
	c.familyTick()
	leave.wait(t)
	var got []error
	c.minorSetting(ui.SettingArgs{Key: ui.SettingParentLink, Value: 1}, func(err error) { got = append(got, err) })
	ft.idle()
	if len(got) > 0 || f.pair != nil {
		t.Fatalf("linked while the unlinking was out: %v", got)
	}
	ft.letGo("DELETE /v1/family/device", leave)
	ft.pump("the code", func() bool { return len(got) > 0 && !f.busy })
	if _, there := ft.srv.Device(id); got[0] != nil || f.pair == nil || len(f.file.Leaving) != 0 || there {
		t.Fatalf("link: %v, code %v, leaving %d, the server still has it: %v", got[0], f.pair != nil, len(f.file.Leaving), there)
	}
}

// A request for more time, or for a PIN reset, made while the phone checks
// with the server waits for the check and then goes; one made as the check
// finds the binding gone says there is no one to ask.
func TestFamilyAskWaitsForTheCheck(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	i18n.SetLang(i18n.English)
	held := func(t *testing.T) (*famTest, string) {
		ft := newFamTest(t)
		c, calc := ft.c, ft.apps["com.phone.calc"]
		id := ft.bind()
		c.screenTime().Limits[calc.M.ID] = 15
		c.ChargeScreenTime(calc.M.ID, 16*time.Minute)
		c.Launch(calc, "")
		heldChoose(t, c, "held-ask")
		return ft, id
	}
	check := func(ft *famTest) *famGate {
		g := ft.hold("GET /v1/family/device")
		ft.c.family().due = ft.c.now()
		ft.c.familyTick()
		g.wait(ft.t)
		return g
	}
	t.Run("ask", func(t *testing.T) {
		ft, id := held(t)
		c, f := ft.c, ft.c.family()
		g := check(ft)
		heldChoose(t, c, "ask-30")
		ft.idle()
		if n := ft.requests("POST /v1/family/device/requests"); n != 0 {
			t.Fatal("asked while the check was out")
		}
		ft.letGo("GET /v1/family/device", g)
		ft.pump("the request", func() bool { return ft.requests("POST /v1/family/device/requests") == 1 && !f.busy })
		if qs, _ := ft.srv.Asks(id); len(qs) != 1 || c.sysTop() != "sys.held" || c.toast == nil || !strings.Contains(c.toast.body, "Asked mum@example.com") {
			t.Fatalf("asked: %+v, %q", qs, c.sysTop())
		}
	})
	t.Run("unlinked meanwhile", func(t *testing.T) {
		ft, id := held(t)
		c, f := ft.c, ft.c.family()
		g := check(ft)
		ft.srv.Unbind(id)
		heldChoose(t, c, "ask-30")
		ft.idle()
		ft.letGo("GET /v1/family/device", g)
		ft.pump("the check", func() bool { return f.file.Bound == nil && !f.busy })
		if c.toast == nil || !strings.Contains(c.toast.body, "No parent's account is linked") || ft.requests("POST /v1/family/device/requests") != 0 {
			t.Fatalf("asked with no one to ask: %+v, %d requests", c.toast, ft.requests("POST /v1/family/device/requests"))
		}
	})
	t.Run("PIN reset", func(t *testing.T) {
		ft := newFamTest(t)
		c, f := ft.c, ft.c.family()
		id := ft.bind()
		g := check(ft)
		var got []error
		c.minorSetting(ui.SettingArgs{Key: ui.SettingParentReset, Value: 1}, func(err error) { got = append(got, err) })
		ft.idle()
		if len(got) > 0 || ft.requests("POST /v1/family/device/reset") != 0 {
			t.Fatalf("asked while the check was out: %v", got)
		}
		ft.letGo("GET /v1/family/device", g)
		ft.pump("the reset", func() bool { return len(got) > 0 && !f.busy })
		if st, _ := ft.srv.Device(id); got[0] != nil || st.Reset != "asked" {
			t.Fatalf("reset: %v, the server %+v", got[0], st)
		}
	})
}

// Minor mode turned off while the phone's Allow is on its way ends the
// pairing then: the answer that comes back does not make the phone
// managed, and the server hears it is not.
func TestFamilyMinorOffWhileAllowing(t *testing.T) {
	ft := newFamTest(t)
	c, f := ft.c, ft.c.family()
	id := ft.claim("mum@example.com")
	confirm := ft.hold("POST /v1/family/device/confirm")
	unbind := ft.hold("DELETE /v1/family/device")
	var got []error
	c.minorSetting(ui.SettingArgs{Key: ui.SettingParentConfirm, Value: 1}, func(err error) { got = append(got, err) })
	confirm.wait(t)
	ft.set(ui.SettingMinorMode, 0, "")
	enterPIN(ft.locTest, "1357")
	if c.minorOn() {
		t.Fatal("minor mode is on")
	}
	unbind.wait(t)
	ft.letGo("POST /v1/family/device/confirm", confirm)
	ft.pump("the answer", func() bool { return len(got) > 0 && !f.busy })
	if got[0] == nil || f.file.Bound != nil || len(f.file.Leaving) != 1 {
		t.Fatalf("after minor mode off: %v, managed %+v, %d to tell", got[0], f.file.Bound, len(f.file.Leaving))
	}
	ft.letGo("DELETE /v1/family/device", unbind)
	c.familyTick()
	ft.pump("the unlinking", func() bool { return len(f.file.Leaving) == 0 && !f.busy })
	if _, there := ft.srv.Device(id); there {
		t.Fatal("the server still holds the binding")
	}
}

// Without the product's server and key there is nothing to link.
func TestFamilyUnavailable(t *testing.T) {
	ft := newFamTest(t)
	ft.c.cfg.FamilyKey = ""
	if err := ft.set(ui.SettingParentLink, 1, ""); err == nil || ft.c.familyView().Available {
		t.Fatalf("linked without a key: %v", err)
	}
}
