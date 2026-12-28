package shell

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// attestRig is a Shell whose keystored answers attest as phone-keystored
// does, on a real keystore; attest asks for a's attestation (origin: a
// mini-program's) and checks it against the keystore's root.
func attestRig(t *testing.T) (*locTest, func(a *App, origin, nonce string) ui.Attestation) {
	lt, _ := stCore(t)
	c := lt.c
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
		var p struct {
			App, Nonce, Alg string
			Signals         *ui.AttestSignals
		}
		_ = json.Unmarshal(params, &p)
		switch {
		case method != svc.KeyAttest:
			return nil, errors.New("unknown method " + method)
		case p.Signals == nil:
			return ks.Attest(p.App, p.Nonce, p.Alg)
		}
		return ks.AttestWith(p.App, p.Nonce, p.Alg, *p.Signals)
	})
	req := 0
	return lt, func(a *App, origin, nonce string) ui.Attestation {
		t.Helper()
		req++
		args, _ := json.Marshal(ui.AttestArgs{Nonce: nonce})
		c.broker.handle(a, ui.Msg{T: ui.MsgReq, Req: req, Cap: ui.CapAttest, Args: args, Origin: origin})
		var res ui.Msg
		lt.pump("the attestation", func() bool {
			select {
			case o := <-a.out:
				res = o.m
				return true
			default:
				return false
			}
		})
		var at ui.Attestation
		if !res.OK || json.Unmarshal(res.Data, &at) != nil {
			t.Fatalf("%s: attest.get answered %+v", nonce, res)
		}
		if err := keystore.VerifyAttestation(root, &at, permKey(a, origin), nonce); err != nil {
			t.Fatalf("%s: %v", nonce, err)
		}
		return at
	}
}

func attestApp(id string) *App {
	return &App{M: &Manifest{ID: id, Name: id, Permissions: []string{ui.PermAttest}}, running: true, ready: true,
		out: make(chan outbound, 16)}
}

// attest.get signs developer mode and USB debugging as they are when the
// app asks (22-developer-api.md §4.1): USB debugging is the developer
// link's gate open to a trusted computer on the cable.
func TestAttestCarriesTheRiskSignals(t *testing.T) {
	lt, attest := attestRig(t)
	c := lt.c
	bank := attestApp("com.example.bank")
	for _, tc := range []struct {
		name               string
		dev, trusted, mtp  bool
		wantDev, wantDebug bool
	}{
		{name: "developer mode off"},
		{name: "developer mode, no computer", dev: true, wantDev: true},
		{name: "developer mode, a trusted computer", dev: true, trusted: true, wantDev: true, wantDebug: true},
		{name: "developer mode, the cable in file transfer", dev: true, trusted: true, mtp: true, wantDev: true},
		{name: "a trusted computer without developer mode", trusted: true},
	} {
		c.settings.DeveloperMode, c.usb.trusted, c.usb.mtp = tc.dev, tc.trusted, nil
		if tc.mtp {
			c.usb.mtp = &usbMTP{}
		}
		a := attest(bank, "", tc.name)
		if a.Signals == nil || a.Signals.DeveloperMode != tc.wantDev || a.Signals.USBDebugging != tc.wantDebug {
			t.Errorf("%s: signals %+v, want developer mode %v, USB debugging %v", tc.name, a.Signals, tc.wantDev, tc.wantDebug)
		}
	}
	c.settings.DeveloperMode, c.usb.trusted, c.usb.mtp = false, false, nil
}

// attest.get says which apps are development builds, signed: one the
// development store signed (the computer installs it in developer mode)
// with the developer key it came with, and the developer's app under
// kario run; never a store app, a system app, or a mini-program in a
// development build's host.
func TestAttestSaysWhichAppsAreDevelopmentBuilds(t *testing.T) {
	lt, attest := attestRig(t)
	c := lt.c
	c.settings.DeveloperMode = true
	installed := func(id, store, devPub string) *App {
		a := attestApp(id)
		a.M.installed, a.M.dir = true, t.TempDir()
		raw, _ := json.Marshal(installRecord{Developer: "Example", DevPub: devPub, Store: store, Version: "1.0"})
		if err := os.WriteFile(filepath.Join(a.M.dir, installRecordFile), raw, 0o644); err != nil {
			t.Fatal(err)
		}
		return a
	}
	const devPub = "ZGV2ZWxvcGVyIGtleSBmb3IgdGhlIHRlc3QgMDEyMzQ="
	devApp := attestApp("com.example.work")
	devApp.M.dir = t.TempDir()
	c.cfg.DevApp = devApp.M.dir + "/"
	dev := installed("com.example.devbuild", devStoreName, devPub)
	for _, tc := range []struct {
		name    string
		app     *App
		origin  string
		install bool
		key     string
	}{
		{name: "a system app", app: attestApp("com.example.bank")},
		{name: "a store app", app: installed("com.example.shop", "kario", devPub)},
		{name: "an install record without a store", app: installed("com.example.old", "", devPub)},
		{name: "the development store's", app: dev, install: true, key: devPub},
		{name: "a mini-program in a development build", app: dev, origin: "coffee"},
		{name: "the developer's app (kario run)", app: devApp, install: true},
	} {
		a := attest(tc.app, tc.origin, tc.name)
		if s := a.Signals; s == nil || s.DevInstall != tc.install || s.DevKey != tc.key || (a.SigSignalsV2 != "") != tc.install {
			t.Errorf("%s: signals %+v (v2 signed: %v), want a development build %v, key %q", tc.name, a.Signals, a.SigSignalsV2 != "", tc.install, tc.key)
		}
	}
}
