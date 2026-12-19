package shell

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/kario-os/kario/account"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// The Kario account's phones (docs/07 §8): its purchases are on at most
// five. The store app downloads a paid app's package with the headers
// store.download gives, the licence, this phone's grant and the phone's
// signature over that request by the device key the grant names, so a
// licence and grant copied to another phone download nothing. Settings
// lists the phones (store.devices) and takes one off them, or puts this
// phone back on, after the payment PIN on the system's page, as a purchase
// is confirmed; a phone taken off downloads no paid app, and its next sync
// takes its grant back, which stops its paid apps. The list and the
// changes go as the account server's assertion names the account
// (storeCall); a download needs no account, its licence and grant and the
// phone's signature are what the store checks.

// storeDownload gives the headers of the GET of a paid app's package.
func (c *Core) storeDownload(args ui.StoreDownloadArgs, reply func(any, error)) {
	_, rest, ok := strings.Cut(args.Path, "/v1/packages/")
	if args.App == "" || !ok || !strings.HasPrefix(rest, args.App+"/") || strings.ContainsAny(args.Path, "?#|") {
		reply(nil, errors.New("not the path of the app's package"))
		return
	}
	if _, _, err := c.storeAccount(); err != nil {
		reply(nil, err)
		return
	}
	st := c.buyState()
	name := args.App
	if o, ok := st.Offers[args.App]; ok && o.Name != "" {
		name = o.Name
	}
	lic, err := c.heldLicence(args.App, name, st.Store)
	if err == nil && c.karioAccount().User != st.Account {
		err = errors.New(tr.T("“%s” was bought with another Kario account or phone: sync your purchases in the Store", name))
	}
	if err != nil {
		reply(nil, err)
		return
	}
	grant := st.Grant
	nonce := licence.RequestNonce(c.now(), http.MethodGet, args.Path, randomHex())
	var att ui.Attestation
	c.broker.call(svc.Keystored, svc.KeyAttest, map[string]string{"app": licence.StoreIdentity, "nonce": nonce}, &att, func(err error) {
		if err != nil {
			reply(nil, err)
			return
		}
		raw, _ := json.Marshal(att)
		b64 := base64.StdEncoding.EncodeToString
		reply(ui.StoreDownload{Headers: map[string]string{licence.HeaderLicence: b64([]byte(lic)), licence.HeaderGrant: b64([]byte(grant)),
			licence.HeaderDevice: b64(raw)}}, nil)
	})
}

// storeDevices lists the account's phones, or takes one off them, or puts
// this phone back on.
func (c *Core) storeDevices(a *App, args ui.StoreDevicesArgs, reply func(any, error)) {
	user, base, err := c.storeAccount()
	if err != nil {
		reply(nil, err)
		return
	}
	c.fetchDevices(user, base, func(who *storeWho, l *licence.DeviceList, err error) {
		switch {
		case err != nil:
			reply(nil, err)
		case args.Remove != "" || args.Add:
			c.changeDevices(a, user, base, who, l, args, reply)
		default:
			reply(devicesView(who.name, who.device, l), nil)
		}
	})
}

// fetchDevices asks the store for the account's phones: who asked, its
// device this phone's ID and its name the account's as the account server
// gives it.
func (c *Core) fetchDevices(user, base string, done func(who *storeWho, l *licence.DeviceList, err error)) {
	var l licence.DeviceList
	c.storeCall(user, base, "", "GET", "/v1/store/devices", nil, nil, &l, func(who *storeWho, err error) {
		done(who, &l, err)
	})
}

func devicesView(user, this string, l *licence.DeviceList) ui.StoreDevices {
	out := ui.StoreDevices{Account: maskAccount(user), Devices: []ui.StoreDevice{}, This: this, Removed: l.Removed, Max: l.Max}
	for _, d := range l.Devices {
		out.Devices = append(out.Devices, ui.StoreDevice{ID: d.ID, Name: d.Name, Added: d.Added, Seen: d.Seen, This: d.ID == this})
	}
	return out
}

// devicePrompt is what the system's page says of a change of the
// account's phones, and its lines that quote the store's text (the
// phone's name and ID), wrapped only before the system's words
// (FrameQuote); what the keystore signs, so it holds no "|".
func devicePrompt(user, this string, d licence.AccountDevice, add bool) (string, []FrameQuote) {
	id := promptLine(d.ID, promptName)
	name := promptLine(d.Name, licence.MaxDeviceName)
	if name == "" {
		name = id
	}
	var ask, then string
	switch {
	case add:
		ask, then = tr.T("Add this phone to the Kario account's phones?"), tr.T("Its paid apps then open on it")
	case d.ID == this:
		ask, then = tr.T("Take this phone off the Kario account's phones?"),
			tr.T("Its paid apps stop until it is put back on; what was bought stays with the account")
	default:
		ask, then = tr.T("Take another phone off the Kario account's phones?"),
			tr.T("Its paid apps stop at its next sync, until it is put back on; what was bought stays with the account")
	}
	phone, pq := quoted(func(q func(string) string) string { return tr.T("Phone: “%s”", q(name)) })
	device, dq := quoted(func(q func(string) string) string { return tr.T("Device ID: %s", q(id)) })
	pq.Line, dq.Line = 2, 4
	lines := []string{ask, tr.T("Kario account: %s", maskAccount(user)), phone, then, device}
	return strings.ReplaceAll(strings.Join(lines, "\n"), "|", "/"), []FrameQuote{pq, dq}
}

// changeDevices takes the phone args.Remove off the account's phones, or
// puts this one back on, once the payment PIN confirmed it on the
// system's page; a change of this phone then syncs, so it counts at once.
// who asked for the list, l.
func (c *Core) changeDevices(a *App, user, base string, who *storeWho, l *licence.DeviceList, args ui.StoreDevicesArgs, reply func(any, error)) {
	if c.buy.paying {
		reply(nil, errors.New(tr.T("Another purchase is under way")))
		return
	}
	this, name := who.device, who.name
	ch := licence.DeviceChange{Account: name, Device: this, Action: licence.DeviceAdd}
	d := licence.AccountDevice{ID: this, Name: c.accountDeviceName()}
	method, path := http.MethodPost, "/v1/store/devices"
	if !args.Add {
		i := slices.IndexFunc(l.Devices, func(d licence.AccountDevice) bool { return d.ID == args.Remove })
		if i < 0 {
			reply(nil, errors.New(tr.T("That phone is not among the Kario account's phones")))
			return
		}
		ch.Device, ch.Action, d = args.Remove, licence.DeviceRemove, l.Devices[i]
		method, path = http.MethodDelete, path+"/"+url.PathEscape(args.Remove)
	}
	prompt, quotes := devicePrompt(name, this, d, args.Add)
	var payload string
	c.buy.paying = true
	c.confirmStore(a, prompt, quotes, func() string {
		ch.Nonce, ch.Time = randomHex(), c.now().Unix()
		payload = ch.Payload()
		return payload
	}, func(proof ui.KeyProof, err error) {
		if err != nil {
			c.buy.paying = false
			reply(nil, err)
			return
		}
		req := licence.DeviceChangeRequest{Change: payload, Prompt: prompt}
		req.Proof, _ = json.Marshal(proof)
		var got licence.DeviceList
		c.storeCall(user, base, proof.DeviceID, method, path, c.deviceNameHeader(), req, &got, func(_ *storeWho, err error) {
			c.buy.paying = false
			if err != nil {
				reply(nil, err)
				return
			}
			c.log.Printf("store: %s %s of the account's phones", ch.Action, ch.Device)
			view := devicesView(name, this, &got)
			if ch.Device != this {
				reply(view, nil)
				return
			}
			c.storeSync(func(err error) {
				if err != nil {
					c.log.Printf("store: the sync after the change: %v", err)
				}
				reply(view, nil)
			})
		})
	})
}

// OtherPhoneExample plays another phone of the account signed in (tests):
// one whose device key is made from id, so a run is repeatable, syncs with
// the simulated store as the account server's assertion for it (asked with
// this phone's password and that phone's statement) names the account,
// and the store then lists it as name. It blocks: the selftest's runner
// drives the loop.
func (c *Core) OtherPhoneExample(user, id, name string) error {
	base := c.storeURL()
	if base == "" {
		return errors.New("no store backend (PHONE_STORE_SERVER)")
	}
	acct := c.karioAccount()
	switch {
	case acct == nil || !strings.EqualFold(acct.User, user):
		return fmt.Errorf("%s is not the Kario account signed in", user)
	case c.cfg.AccountURL == "":
		return errors.New("no Kario account server")
	}
	audience, err := licence.Origin(base)
	if err != nil {
		return err
	}
	seed := sha256.Sum256([]byte(id))
	key := ed25519.NewKeyFromSeed(seed[:])
	att := simulatedAttestation(key, licence.DeviceNonce(c.now(), randomHex()))
	proof := simulatedAttestation(key, account.AssertNonce(c.now(), audience, randomHex()))
	as, _, err := c.askAssertion(*acct, c.accountClient(), account.Assert{Audience: audience, Device: att.DeviceID, Statement: deviceStatement(proof)})
	if err != nil {
		return fmt.Errorf("the account server's assertion for %s: %w", att.DeviceID, err)
	}
	who := &storeWho{assertion: as.Assertion, device: att.DeviceID, att: att,
		headers: map[string]string{licence.HeaderDeviceName: url.PathEscape(name)}}
	return storeDo("GET", base+"/v1/store/licences", who, nil, nil)
}

// simulatedAttestation is what a phone with the device key key attests
// over nonce, as a store or account server without device roots takes
// it: its device ID its key's.
func simulatedAttestation(key ed25519.PrivateKey, nonce string) *ui.Attestation {
	pub := key.Public().(ed25519.PublicKey)
	id := keystore.DeviceIDFor(pub)
	b64 := base64.StdEncoding.EncodeToString
	return &ui.Attestation{DeviceID: id, DevicePub: b64(pub), AppID: licence.StoreIdentity, Nonce: nonce, Boot: "green",
		Sig: b64(ed25519.Sign(key, keystore.AttestMsg(id, licence.StoreIdentity, nonce, "green")))}
}
