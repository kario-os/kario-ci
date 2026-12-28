package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// Settings' callwaiting.get and .set go to telephonyd (system apps only)
// and answer as the network has the service; telephonyd's refusals reach
// Settings in the user's words, never its own, which go to the log.
func TestCallWaiting(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	i18n.SetLang(i18n.SimplifiedChinese)
	settings := &App{M: &Manifest{ID: "com.phone.settings", Name: "Settings", Permissions: []string{ui.PermSystem}}, running: true, ready: true, out: make(chan outbound, 64)}
	other := &App{M: &Manifest{ID: "com.example.notes", Name: "Notes"}, running: true, ready: true, out: make(chan outbound, 64)}
	lt := newLocTest(t, settings, other)
	lt.c.settings = defaultSettings()
	var logs bytes.Buffer
	lt.c.log = log.New(&logs, "", 0)
	run, err := os.MkdirTemp("", "cw-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(run)
	lt.c.cfg.RunDir = run
	lt.c.broker.clients = map[string]*wire.Client{}

	lt.req(settings, ui.CapCallWaitingGet, nil)
	if r := lt.reply(settings); r.OK || r.Err != tr.T(ui.ErrNoService) {
		t.Fatalf("callwaiting.get without telephonyd: %+v", r)
	}
	var mu sync.Mutex
	var asked []string
	netOn, refuse := true, ""
	if _, err := wire.ServeHub(filepath.Join(run, svc.TelephonydSock), func(method string, params json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, method+" "+string(params))
		if refuse != "" {
			return nil, errors.New(refuse)
		}
		if method == svc.TelCallWaitingSet {
			var args ui.CallWaitingArgs
			if json.Unmarshal(params, &args) != nil || args.On == nil {
				return nil, errors.New("on: true or false")
			}
			netOn = *args.On
		}
		return ui.CallWaiting{On: netOn}, nil
	}); err != nil {
		t.Fatal(err)
	}
	lt.c.tel = &telStatus{Registered: true, Radio: true}
	state := func(what string, r ui.Msg) bool {
		t.Helper()
		var cw ui.CallWaiting
		if !r.OK || json.Unmarshal(r.Data, &cw) != nil {
			t.Fatalf("%s: %+v %s", what, r, r.Data)
		}
		return cw.On
	}
	lt.req(settings, ui.CapCallWaitingGet, nil)
	if !state("callwaiting.get", lt.reply(settings)) {
		t.Fatal("callwaiting.get: off, the network has it on")
	}
	lt.req(settings, ui.CapCallWaitingSet, ui.CallWaitingArgs{On: on(false)})
	if state("callwaiting.set", lt.reply(settings)) {
		t.Fatal("callwaiting.set off: still on")
	}
	lt.req(settings, ui.CapCallWaitingSet, struct{}{})
	if r := lt.reply(settings); r.OK {
		t.Fatal("callwaiting.set without on was taken")
	}
	lt.req(other, ui.CapCallWaitingSet, ui.CallWaitingArgs{On: on(true)})
	if r := lt.reply(other); r.OK {
		t.Fatal("an app without the system permission set call waiting")
	}
	mu.Lock()
	if len(asked) != 2 || asked[0] != "callwaiting.get null" || asked[1] != `callwaiting.set {"on":false}` {
		t.Fatalf("telephonyd was asked %q", asked)
	}
	mu.Unlock()
	if !strings.Contains(logs.String(), "call waiting: the network has it off") {
		t.Errorf("the switch is not in the log: %q", logs.String())
	}

	for _, c := range []struct {
		words string
		set   bool
		want  string
	}{
		{svc.TelErrNoSIM, true, "No SIM card: insert one to set call waiting"},
		{svc.TelErrSIMLocked, false, "The SIM card is locked; enter its PIN first"},
		{svc.TelErrRadioOff, true, "Airplane mode is on; turn it off to set call waiting"},
		{svc.TelErrNoNetwork, false, "No network: try again once the phone has a signal"},
		{svc.TelErrEmergencyOnly, true, "The network takes emergency calls only"},
		{svc.TelErrNoModem, false, ui.ErrNoService},
		{svc.TelErrNoModemManager, true, ui.ErrNoService},
		{"the network did not answer in time", true, "The network did not change call waiting"},
		{"the network did not answer in time", false, "The network did not say whether call waiting is on"},
	} {
		mu.Lock()
		refuse = c.words
		mu.Unlock()
		logs.Reset()
		if c.set {
			lt.req(settings, ui.CapCallWaitingSet, ui.CallWaitingArgs{On: on(true)})
		} else {
			lt.req(settings, ui.CapCallWaitingGet, nil)
		}
		r := lt.reply(settings)
		if r.OK || r.Err != tr.T(c.want) || r.Err == c.want || strings.Contains(r.Err, c.words) {
			t.Errorf("%q (set %v): Settings was told %q, want %q in Chinese", c.words, c.set, r.Err, c.want)
		}
		if logged := strings.Contains(logs.String(), c.words); logged != strings.HasPrefix(c.words, "the network did not") {
			t.Errorf("%q: logged %v: %q", c.words, logged, logs.String())
		}
	}
}
