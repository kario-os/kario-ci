package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kario-os/kario/ui"
)

// The host's privacy label (its manifest's, 33-app-guidelines.md §3) says
// what it sends off the phone: its programs' requests (phone.request), to
// their merchant's server, not the host's developer's, for what the
// programs do (orders, what the user does in them), not linked to the user
// (TestRequestSaysNothingOfTheUser); and phone.attest's attestation, which
// carries the phone's device ID, the same for every program
// (TestAttestForTheProgramOnly). The scanner hands the host a code's
// text, never a picture: photos stay on the phone. The label passes the
// check the build, the installer and the store apply.
func TestHostPrivacyLabel(t *testing.T) {
	var m struct {
		Permissions []string    `json:"permissions"`
		Privacy     *ui.Privacy `json:"privacy"`
	}
	raw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.Privacy == nil {
		t.Fatalf("the host goes online for its programs and has no privacy label: %s", ui.PrivacyHint(m.Permissions))
	}
	if err := ui.CheckPrivacy(m.Privacy, m.Permissions); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{ui.DataPayment, ui.DataIdentifiers, ui.DataUsage} {
		if !m.Privacy.Sends(d) {
			t.Errorf("the label does not say the programs' requests send %s", d)
		}
	}
	for _, c := range m.Privacy.Collects {
		if c.Linked || !c.Shared || !slices.Equal(c.Use, []string{ui.UseApp}) {
			t.Errorf("%s: the host sends it for its programs (use app), to their merchant (shared), with nothing of the user's (not linked): %+v", c.Data, c)
		}
	}
	if !slices.Equal(m.Privacy.Local, []string{ui.DataPhotos}) {
		t.Errorf("local %v: the camera's pictures stay on the phone, want [%s]", m.Privacy.Local, ui.DataPhotos)
	}
}

// A request carries the program's own headers, its identity (the same on
// every phone) and what the transport adds, nothing of the user's or of the
// phone's: the host's label says what it sends is not linked to the user.
func TestRequestSaysNothingOfTheUser(t *testing.T) {
	var mu sync.Mutex
	var got http.Header
	ts, _ := counted(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = r.Header.Clone()
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"order":"kpay1.a.b"}`)
	})
	s := serving(t, ts.URL, netProgram(t, "shop", serverMerchant))
	a := &asker{s: s, index: s.open("shop").ID}
	a.ask(map[string]any{"url": "/v1/orders", "method": "POST", "data": map[string]any{"items": map[string]int{"latte": 2}},
		"header": map[string]string{"X-Table": "12"}}, "ok 200")
	mu.Lock()
	defer mu.Unlock()
	transport := map[string]bool{"User-Agent": true, "Accept-Encoding": true, "Content-Type": true, "Content-Length": true}
	for name, v := range got {
		switch {
		case name == "X-Table" || name == ui.HeaderMiniProgram:
		case !transport[name]:
			t.Errorf("the request carries %s: %q, which the host's label does not account for", name, v)
		case name == "User-Agent" && !strings.HasPrefix(v[0], "Go-http-client/"):
			t.Errorf("the request's User-Agent is %q, not the transport's own", v[0])
		}
	}
	if from := got.Get(ui.HeaderMiniProgram); from != testHostID+"/shop" {
		t.Errorf("the request names %q, want the program (%s/shop)", from, testHostID)
	}
}
