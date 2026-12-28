package location

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/statefile"
)

// AssistCache fetches the assistance data a modem names servers for (its
// predicted orbits, XTRA) and keeps it in Dir: fetched again once a day,
// given for a week while no server can be reached, and the servers tried
// at most once an hour.
type AssistCache struct {
	Dir    string
	Client *http.Client
	Now    func() time.Time

	mu    sync.Mutex
	tried time.Time
	// failed is why the servers failed at tried.
	failed error
}

// triedLately is Fetch's error while the servers are not tried again: it
// unwraps to why they failed, so the receiver's next starts within the
// hour still tell a clock behind (netclock) from a server away.
type triedLately struct{ err error }

func (e triedLately) Error() string { return "the assistance servers failed less than an hour ago" }
func (e triedLately) Unwrap() error { return e.err }

const (
	assistRefresh = 24 * time.Hour
	assistKeep    = 7 * 24 * time.Hour
	assistRetry   = time.Hour
	// assistMax bounds a file (XTRA's are some tens of kilobytes).
	assistMax = 1 << 20
	// assistHead starts a kept file's first line, the SHA-256 of the data
	// after it: what the modem is given cannot be checked otherwise, and
	// one cut short or changed on the storage counts as none.
	assistHead = "kario-assist sha256="
)

func sealAssist(data []byte) []byte {
	sum := sha256.Sum256(data)
	return append([]byte(assistHead+hex.EncodeToString(sum[:])+"\n"), data...)
}

// openAssist is a kept file's data, or nil when it is not whole (or was
// kept before the files carried their SHA-256).
func openAssist(kept []byte) []byte {
	head, data, ok := bytes.Cut(kept, []byte("\n"))
	if !ok || len(data) == 0 || !bytes.HasPrefix(head, []byte(assistHead)) {
		return nil
	}
	sum := sha256.Sum256(data)
	if string(head[len(assistHead):]) != hex.EncodeToString(sum[:]) {
		return nil
	}
	return data
}

func (a *AssistCache) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// Fetch is the data for these servers: the copy kept, while it is fresh,
// else a new one.
func (a *AssistCache) Fetch(ctx context.Context, servers []string) ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	sum := sha256.Sum256([]byte(strings.Join(servers, "\n")))
	path := filepath.Join(a.Dir, "assist-"+hex.EncodeToString(sum[:6])+".bin")
	now := a.now()
	raw, err := os.ReadFile(path)
	kept := openAssist(raw)
	age := assistKeep
	if st, serr := os.Stat(path); err == nil && serr == nil && kept != nil {
		age = now.Sub(st.ModTime())
	}
	if age < assistRefresh {
		return kept, nil
	}
	if now.Sub(a.tried) < assistRetry {
		if age < assistKeep {
			return kept, nil
		}
		return nil, triedLately{a.failed}
	}
	a.tried, a.failed = now, nil
	var errs []error
	for _, s := range servers {
		data, err := a.get(ctx, s)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		_ = statefile.Write(path, sealAssist(data), 0o600)
		return data, nil
	}
	a.failed = errors.Join(errs...)
	if age < assistKeep {
		return kept, nil
	}
	if len(errs) == 0 {
		return nil, errors.New("no assistance server")
	}
	return nil, a.failed
}

func (a *AssistCache) get(ctx context.Context, server string) ([]byte, error) {
	u, err := url.Parse(server)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%q is not an http(s) URL", server)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	cl := a.Client
	if cl == nil {
		cl = &http.Client{Timeout: 30 * time.Second}
	}
	res, err := cl.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", u.Host, res.Status)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, assistMax+1))
	switch {
	case err != nil:
		return nil, fmt.Errorf("%s: %w", u.Host, err)
	case len(data) == 0 || len(data) > assistMax:
		return nil, fmt.Errorf("%s: %d bytes", u.Host, len(data))
	}
	return data, nil
}
