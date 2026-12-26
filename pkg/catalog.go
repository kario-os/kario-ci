package pkg

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Catalog is a store's list of published apps, signed by its root with the
// time it was made. A mirror or CDN can serve it but not change what the
// user sees (who publishes an app, its filing number, its version), and a
// device takes none older than the last it accepted, so an update cannot be
// hidden by serving yesterday's list. Apps are the entries as the store
// encodes them: the signature covers those exact bytes. Key names the
// root's key that signed (keyset.ID).
type Catalog struct {
	Format string          `json:"format"`
	Store  string          `json:"store"`
	Issued int64           `json:"issued"`
	Apps   json.RawMessage `json:"apps"`
	Sig    string          `json:"sig,omitempty"`
	Key    string          `json:"key,omitempty"`
}

const CatalogFormat = "phoneapp-catalog/1"

// CatalogMaxAge: a catalog signed longer ago is refused; a store serving it
// from static hosting signs a fresh one at least this often.
const CatalogMaxAge = 7 * 24 * time.Hour

// Release is one version of an app a catalogue offers; Thinned what a
// device of each architecture downloads instead of the whole package
// (Thin), Privacy its manifest's privacy label (ui.Privacy), Native
// whether it brings native code, MinPlatform the lowest platform level it
// runs on (its manifest's min_platform; 0 is any).
type Release struct {
	Version     string             `json:"version"`
	Size        int                `json:"size"`
	SHA256      string             `json:"sha256"`
	Thinned     map[string]Thinned `json:"thinned,omitempty"`
	Permissions []string           `json:"permissions,omitempty"`
	Privacy     json.RawMessage    `json:"privacy,omitempty"`
	Native      bool               `json:"native,omitempty"`
	MinPlatform int                `json:"min_platform,omitempty"`
}

// A staged entry (one with "previous") offers its version to "rollout"
// percent of devices and the previous release to the rest; rollout 0 (or
// none) holds the new version back from everyone. Each device decides by a
// bucket it keeps to itself, so the store never learns who got what.

// OfferedApps rewrites a catalogue's entries for one device: level is its
// platform level (ui.PlatformLevel), in reports whether it is within an
// app's rollout percentage. A device within the rollout that cannot run
// the staged version is offered the previous release; an entry whose
// offered release needs a newer platform is left out.
func OfferedApps(apps json.RawMessage, level int, in func(id string, percent int) bool) (json.RawMessage, error) {
	var list []map[string]json.RawMessage
	if err := json.Unmarshal(apps, &list); err != nil {
		return nil, err
	}
	out := list[:0]
	for _, e := range list {
		var id string
		var need int
		_ = json.Unmarshal(e["id"], &id)
		_ = json.Unmarshal(e["min_platform"], &need)
		raw, staged := e["previous"]
		if !staged {
			if need <= level {
				out = append(out, e)
			}
			continue
		}
		var percent int
		var prev Release
		_ = json.Unmarshal(e["rollout"], &percent)
		if err := json.Unmarshal(raw, &prev); err != nil || prev.Version == "" {
			return nil, fmt.Errorf("%s: bad previous release", id)
		}
		switch {
		case percent > 0 && in(id, percent) && need <= level:
			out = append(out, e)
			continue
		case prev.MinPlatform > level:
			continue
		}
		e["version"], _ = json.Marshal(prev.Version)
		e["size"], _ = json.Marshal(prev.Size)
		e["sha256"], _ = json.Marshal(prev.SHA256)
		delete(e, "thinned")
		if len(prev.Thinned) > 0 {
			e["thinned"], _ = json.Marshal(prev.Thinned)
		}
		e["permissions"], _ = json.Marshal(prev.Permissions)
		delete(e, "privacy")
		if len(prev.Privacy) > 0 {
			e["privacy"] = prev.Privacy
		}
		delete(e, "native")
		if prev.Native {
			e["native"] = json.RawMessage("true")
		}
		delete(e, "min_platform")
		if prev.MinPlatform > 0 {
			e["min_platform"], _ = json.Marshal(prev.MinPlatform)
		}
		out = append(out, e)
	}
	return json.Marshal(out)
}

// RolloutMsg is what a developer signs (with their store key, at time t) to
// move a staged version to percent of devices.
func RolloutMsg(name string, t int64, app, version string, percent int) string {
	return fmt.Sprintf("phone-rollout/1|%s|%d|%s|%s|%d", name, t, app, version, percent)
}

// SymbolsMsg is what a developer signs (with their store key, at time t)
// to upload the symbol file (its SHA-256, hex) of a version they submitted.
func SymbolsMsg(name string, t int64, app, version, sum string) string {
	return fmt.Sprintf("phone-symbols/1|%s|%d|%s|%s|%s", name, t, app, version, sum)
}

// AppealMsg is what a developer signs (with their store key, at time t) to
// appeal: kind, what about (the app or the package's digest; none for the
// account) and the text's SHA-256 (hex).
func AppealMsg(name string, t int64, kind, subject, text string) string {
	return fmt.Sprintf("phone-appeal/1|%s|%d|%s|%s|%x", name, t, kind, subject, sha256.Sum256([]byte(text)))
}

// AgreementMsg is what a developer signs (with their store key, at time t)
// to accept a version of the store's developer agreement: its ID, version
// and the SHA-256 (hex) of its text.
func AgreementMsg(name string, t int64, id, version, sum string) string {
	return fmt.Sprintf("phone-agreement/1|%s|%d|%s|%s|%s", name, t, id, version, sum)
}

// InRollout: a device's bucket (0-9999, its own) is within percent of an
// app's rollout; mixing in the app ID gives each app other early devices.
func InRollout(bucket int, id string, percent int) bool {
	h := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s", bucket, id)))
	return int(binary.BigEndian.Uint32(h[:4])%10000) < percent*100
}

func (c Catalog) signedBytes() []byte {
	return append([]byte(fmt.Sprintf("%s\n%s\n%d\n", CatalogFormat, c.Store, c.Issued)), c.Apps...)
}

// SignCatalog signs the entries (any JSON array) with the store's root.
func (s *Store) SignCatalog(apps any, issued time.Time) (Catalog, error) {
	raw, err := json.Marshal(apps)
	if err != nil {
		return Catalog{}, err
	}
	c := Catalog{Format: CatalogFormat, Store: s.Name, Issued: issued.Unix(), Apps: raw}
	if c.Sig, c.Key, err = s.sign(c.signedBytes()); err != nil {
		return Catalog{}, err
	}
	return c, nil
}

// VerifyCatalog checks a catalog against the store roots a device trusts
// and its age at now.
func VerifyCatalog(raw []byte, roots Roots, now time.Time) (*Catalog, error) {
	var c Catalog
	if err := json.Unmarshal(raw, &c); err != nil || c.Format != CatalogFormat {
		return nil, errors.New("not a store catalog")
	}
	keys := roots[c.Store]
	if len(keys) == 0 {
		return nil, fmt.Errorf("%w %q", ErrUntrustedStore, c.Store)
	}
	sig, err := b64.DecodeString(c.Sig)
	if err == nil {
		err = keys.Verify(c.Key, c.signedBytes(), sig)
	}
	if err != nil {
		return nil, fmt.Errorf("the catalog is not signed by the store: %w", err)
	}
	at := time.Unix(c.Issued, 0)
	switch {
	case now.Sub(at) > CatalogMaxAge:
		return nil, fmt.Errorf("the catalog was signed %s, too long ago", at.Format(time.DateOnly))
	case at.Sub(now) > 24*time.Hour:
		return nil, errors.New("the catalog is signed in the future")
	}
	return &c, nil
}
