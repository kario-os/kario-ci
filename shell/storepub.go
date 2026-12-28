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
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// exampleDeveloper is the sample developer's registered name ("example
// developer" in Chinese): it is signed into its certificate and requests,
// and the selftest expects it.
const exampleDeveloper = "\u793a\u4f8b\u5f00\u53d1\u8005"

// storeStaff makes a request as the store staff (tests): the token the
// backend wrote to RunDir/storesrv-admin.token.
func (c *Core) storeStaff(path string, body any) error {
	url := strings.TrimSuffix(c.appEnvValue(ui.EnvStoreServer), "/")
	tok, err := os.ReadFile(filepath.Join(c.cfg.RunDir, "storesrv-admin.token"))
	if err != nil || url == "" {
		return errors.New("no store backend staff token")
	}
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, url+path, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(tok)))
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return fmt.Errorf("%s: %s", path, strings.TrimSpace(string(msg)))
	}
	return nil
}

// RolloutExample plays the developer PublishExample is moving a staged
// version to percent of devices.
func (c *Core) RolloutExample(id, version string, percent int) error {
	body := map[string]any{"app": id, "version": version, "percent": percent}
	return c.asExampleDeveloper("/v1/developer/rollout", body, func(name string, t int64, _ []byte) string {
		return pkg.RolloutMsg(name, t, id, version, percent)
	})
}

// ProductsExample plays that developer setting the app's price and its
// in-app products (a JSON list of licence.Product).
func (c *Core) ProductsExample(id string, products json.RawMessage) error {
	body := map[string]json.RawMessage{"products": products}
	return c.asExampleDeveloper("/v1/developer/products?app="+id, body, func(name string, t int64, raw []byte) string {
		return licence.ProductsMsg(name, t, id, raw)
	})
}

// PayExample plays the payment service: the store's last order is paid.
func (c *Core) PayExample() error {
	return c.storeStaff("/v1/sim/payments/last", nil)
}

// RefundSubscriptionExample plays the store's staff refunding the latest
// period of the subscription to app's product the phone last synced,
// which ends it.
func (c *Core) RefundSubscriptionExample(app, product string) error {
	for _, s := range c.buyState().Subs {
		if s.App == app && s.Product == product && s.Ended == 0 {
			return c.storeStaff("/v1/admin/refunds/"+s.Transaction, nil)
		}
	}
	return fmt.Errorf("no subscription to %s of %s on this phone", product, app)
}

// asExampleDeveloper posts body to the store backend as the developer
// PublishExample registered, signing msg (given the body as sent).
func (c *Core) asExampleDeveloper(path string, body any, msg func(name string, t int64, raw []byte) string) error {
	url := strings.TrimSuffix(c.appEnvValue(ui.EnvStoreServer), "/")
	raw, _, err := statefile.Read(filepath.Join(c.cfg.StateDir, "developer", "store.key"), nil)
	if errors.Is(err, statefile.ErrLocked) {
		return err
	}
	if err != nil || url == "" {
		return errors.New("no developer has published yet")
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("bad developer key")
	}
	now := time.Now().Unix()
	data, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, url+path, bytes.NewReader(data))
	req.Header.Set("X-Developer", exampleDeveloper)
	req.Header.Set("X-Time", fmt.Sprint(now))
	req.Header.Set("X-Signature", base64.StdEncoding.EncodeToString(ed25519.Sign(ed25519.NewKeyFromSeed(seed), []byte(msg(exampleDeveloper, now, data)))))
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		text, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return fmt.Errorf("%s: %s", path, strings.TrimSpace(string(text)))
	}
	return nil
}

// TakedownExample plays the store staff taking an app down.
func (c *Core) TakedownExample(id, reason string) error {
	return c.storeStaff("/v1/admin/takedowns/"+id, map[string]string{"reason": reason})
}

// RelistExample plays the store staff withdrawing the takedown of an app,
// which lists the version it had again.
func (c *Core) RelistExample(id, reason string) error {
	return c.storeStaff("/v1/admin/takedowns/"+id+"/withdraw", map[string]string{"reason": reason})
}

// PublishExample plays a store developer (tests): register a key kept in
// StateDir/developer and a company's credit code with the store backend
// (the staff verify it), build the sample app at the given version (sold:
// paid) and submit it; a submission waiting for a human review is
// approved. A key in a locked directory is not missing: no other is
// registered.
func (c *Core) PublishExample(name, version string, rollout int, paid bool) error {
	url := strings.TrimSuffix(c.appEnvValue(ui.EnvStoreServer), "/")
	if url == "" {
		return errors.New("no store backend (PHONE_STORE_SERVER)")
	}
	developer := exampleDeveloper
	keyPath := filepath.Join(c.cfg.StateDir, "developer", "store.key")
	var key ed25519.PrivateKey
	raw, _, err := statefile.Read(keyPath, nil)
	switch {
	case err == nil:
		seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if err != nil || len(seed) != ed25519.SeedSize {
			return errors.New("bad developer key")
		}
		key = ed25519.NewKeyFromSeed(seed)
	case errors.Is(err, statefile.ErrLocked):
		return err
	default:
		_, k, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		key = k
		if err := statefile.Write(keyPath, []byte(base64.StdEncoding.EncodeToString(k.Seed())), 0o600); err != nil {
			return err
		}
	}
	cl := &http.Client{Timeout: 20 * time.Second}
	call := func(path, ctype string, body []byte, out any) error {
		res, err := cl.Post(url+path, ctype, bytes.NewReader(body))
		if err != nil {
			return err
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		if res.StatusCode != 200 {
			return fmt.Errorf("%s: %s", path, strings.TrimSpace(string(raw)))
		}
		return json.Unmarshal(raw, out)
	}
	reg, _ := json.Marshal(map[string]string{"name": developer, "pub": base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)),
		"kind": "company", "number": "91110108MA01ABCD2H"})
	var dev struct {
		Status string       `json:"status"`
		Cert   *pkg.DevCert `json:"cert"`
	}
	if err := call("/v1/developers", "application/json", reg, &dev); err != nil {
		return err
	}
	if dev.Cert == nil {
		if err := c.storeStaff("/v1/admin/developers/"+developer, nil); err != nil {
			return err
		}
		if err := call("/v1/developers", "application/json", reg, &dev); err != nil || dev.Cert == nil {
			return fmt.Errorf("developer not certified after verification: %v", err)
		}
	}
	cert := *dev.Cert
	src := filepath.Join(filepath.Dir(c.cfg.AppsDir), "examples", name)
	tmp, err := os.MkdirTemp("", "phone-publish-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	err = filepath.WalkDir(src, func(path string, e fs.DirEntry, err error) error {
		if err != nil || path == src {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		if e.IsDir() {
			return os.MkdirAll(filepath.Join(tmp, rel), 0o755)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if info, err := e.Info(); err == nil && info.Mode()&0o111 != 0 {
			mode = 0o755
		}
		if rel == "manifest.json" {
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err != nil {
				return err
			}
			m["version"] = version
			if paid {
				m["paid"] = true
			}
			raw, _ = json.MarshalIndent(m, "", "  ")
		}
		return os.WriteFile(filepath.Join(tmp, rel), raw, mode)
	})
	if err != nil {
		return err
	}
	pk, err := pkg.Build(tmp, pkg.Developer{Key: key, Cert: cert})
	if err != nil {
		return err
	}
	var sub struct {
		Status string `json:"status"`
		Entry  struct {
			ID string `json:"id"`
		} `json:"entry"`
	}
	path := "/v1/submissions"
	if rollout < 100 {
		path += fmt.Sprintf("?rollout=%d", rollout)
	}
	if err := call(path, "application/octet-stream", pk, &sub); err != nil {
		return err
	}
	if sub.Status == "pending_review" {
		return c.storeStaff("/v1/admin/reviews/"+sub.Entry.ID+"/"+version, map[string]string{})
	}
	return nil
}
