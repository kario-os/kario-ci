package storedev

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/kario-os/kario/keyset"
	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/statefile"
)

const noticeURLPath = "/v1/developer/notice-url"

var (
	// ErrNoNoticeURL is a store that posts notices nowhere (an older one,
	// with the log only).
	ErrNoNoticeURL = errors.New("the store posts no notices to developers' servers")
	// ErrNoticeURLUnread is a store that does not say where it posts an
	// app's notices (an older one).
	ErrNoticeURLUnread = errors.New("the store does not say where it posts notices (an older one): set the URL again to be sure")
	// ErrNoNoticeLog is a store without the developers' notice log.
	ErrNoNoticeLog = errors.New("the store keeps no notice log")
)

// NoticeURL is where the store posts app's notices ("" nowhere).
func (c *Client) NoticeURL(app string) (string, error) {
	var a licence.NoticeURL
	now := time.Now().Unix()
	err := c.do("GET", noticeURLPath+"?app="+url.QueryEscape(app), nil, now, licence.NoticeURLReadMsg(c.Dev.Name, now, app), &a)
	return a.URL, missing(err, ErrNoticeURLUnread)
}

// SetNoticeURL has the store post app's notices to u ("": nowhere, the
// ones not delivered yet included): the URL the store keeps.
func (c *Client) SetNoticeURL(app, u string) (string, error) {
	body, err := json.Marshal(map[string]string{"url": u})
	if err != nil {
		return "", err
	}
	var a licence.NoticeURL
	err = c.post(noticeURLPath+"?app="+url.QueryEscape(app), body,
		func(t int64) string { return licence.NoticeURLMsg(c.Dev.Name, t, app, body) }, &a)
	return a.URL, missing(err, ErrNoNoticeURL)
}

// Notices is the developer's notice log after the sequence number since,
// page after page to its end, with the number to ask after them.
func (c *Client) Notices(since int64) (licence.NoticeLog, error) {
	out := licence.NoticeLog{Notices: []licence.LoggedNotice{}, Next: since}
	for {
		var page licence.NoticeLog
		now := time.Now().Unix()
		err := c.do("GET", "/v1/iap/notices?since="+strconv.FormatInt(out.Next, 10), nil, now, licence.NoticesMsg(c.Dev.Name, now), &page)
		if err != nil {
			return out, missing(err, ErrNoNoticeLog)
		}
		if len(page.Notices) == 0 || page.Next <= out.Next {
			return out, nil
		}
		out.Notices = append(out.Notices, page.Notices...)
		out.Next = page.Next
	}
}

// PrintNotices writes the log for a person: a line each, what the notice
// says (unverified: the store's answer to a signed request) and its
// delivery to the app's notice URL.
func PrintNotices(w io.Writer, ns []licence.LoggedNotice) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SEQ\tTIME\tAPP\tTYPE\tPRODUCT\tTRANSACTION\tSTATUS\tTRIES\tNEXT TRY / DELIVERED\tERROR")
	for _, l := range ns {
		var n licence.Notice
		if r, err := licence.Parse([]byte(l.Notice)); err == nil {
			_ = json.Unmarshal([]byte(r.Body), &n)
		}
		product := n.Product
		if n.Kind == licence.KindApp {
			product = "(the app)"
		}
		status, at := l.Status, int64(0)
		switch l.Status {
		case "":
			status = "not sent"
		case "pending":
			at = l.Retry
		case "delivered":
			at = l.Delivered
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s\t%s\n", l.Seq, clock(n.Time), cmp.Or(l.App, n.App, "-"), cmp.Or(n.Type, "-"),
			cmp.Or(product, "-"), cmp.Or(n.Transaction, "-"), status, l.Tries, clock(at), cmp.Or(l.Error, "-"))
	}
	return tw.Flush()
}

// clock is a Unix time for a person, "-" for none.
func clock(t int64) string {
	if t == 0 {
		return "-"
	}
	return time.Unix(t, 0).Format(time.DateTime)
}

// SimRoots is the directory of the simulated store's root, which kario
// run's phone trusts (phone-storesrv --root-out under phone-shell's
// default -sim-dir).
func SimRoots() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "state", "phone-sim", "state", "factory", "stores")
}

// ReadRoots reads the store roots at path: a root file, <store>.pub (a
// key a line, as phone-storesrv --root-out writes it and phones trust it
// in share/phone/trust), or a directory of them.
func ReadRoots(path string) (pkg.Roots, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("the store's root: %w", err)
	}
	if !fi.IsDir() {
		keys, err := keyset.Load(path)
		if err != nil {
			return nil, fmt.Errorf("%s is not a store's root (a key a line): %w", path, err)
		}
		return pkg.Roots{strings.TrimSuffix(filepath.Base(path), ".pub"): keys}, nil
	}
	roots := pkg.LoadRoots(path)
	if len(roots) == 0 {
		return nil, fmt.Errorf("%s has no store's root (<store>.pub)", path)
	}
	return roots, nil
}

// Revocations is the store's revocation list as it sent it (GET
// /v1/revocations, signed by its root; asked for without Dev's
// signature).
func (c *Client) Revocations() ([]byte, error) {
	var raw json.RawMessage
	if err := c.do("GET", "/v1/revocations", nil, 0, "", &raw); err != nil {
		return nil, fmt.Errorf("the store's revocation list: %w", err)
	}
	return raw, nil
}

// SaveRevocations saves the store's revocation list at path as the store
// sent it, once it verifies against roots, for VerifyNotice, and writes
// the licence keys it retired.
func SaveRevocations(w io.Writer, c *Client, roots pkg.Roots, path string) error {
	raw, err := c.Revocations()
	if err != nil {
		return err
	}
	l, err := checkRevocations(raw, roots)
	if err != nil {
		return fmt.Errorf("the revocation list %s sent does not verify, so it was not saved: %w", c.Store, err)
	}
	if err := statefile.Write(path, raw, 0o644); err != nil {
		return err
	}
	word := "keys"
	if len(l.Keys) == 1 {
		word = "key"
	}
	fmt.Fprintf(w, "store %q's revocation list saved in %s: %d licence %s retired\n", l.Store, path, len(l.Keys), word)
	for _, k := range l.Keys {
		fmt.Fprintf(w, "  %s\n", retiredKey(k))
	}
	return nil
}

// ReadRevocations reads a store's revocation list saved at path
// (SaveRevocations) and checks it against roots, as phones do.
func ReadRevocations(path string, roots pkg.Roots) (*pkg.Revocations, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("the store's revocation list: %w", err)
	}
	l, err := checkRevocations(raw, roots)
	if err != nil {
		return nil, fmt.Errorf("the revocation list %s does not verify: %w", path, err)
	}
	return l, nil
}

// checkRevocations is pkg.VerifyRevocations, whose words for a store the
// roots do not name speak of a developer certificate.
func checkRevocations(raw []byte, roots pkg.Roots) (*pkg.Revocations, error) {
	l, err := pkg.VerifyRevocations(raw, roots)
	if errors.Is(err, pkg.ErrUntrustedStore) {
		return nil, errors.New("it is the list of a store the root given does not name")
	}
	return l, err
}

// retiredKey is k for a person: the key, from when, why.
func retiredKey(k pkg.RetiredKey) string {
	s := k.Key + " from " + clock(k.At)
	if k.Reason != "" {
		s += ": " + k.Reason
	}
	return s
}

// VerifyNotice checks raw, a notice as the store posts it, offline
// against the stores' roots and the licence keys its store retired on
// list (ReadRevocations; nil: not checked), and writes what it says; the
// warnings are what to beware of in a notice that verifies.
func VerifyNotice(w io.Writer, raw []byte, roots pkg.Roots, list *pkg.Revocations) ([]string, error) {
	v := licence.Verifier{Roots: roots}
	n, err := v.Notice(raw)
	if err != nil {
		return nil, fmt.Errorf("the notice does not verify: %w", err)
	}
	r, err := licence.Parse(raw)
	if err != nil {
		return nil, err
	}
	var warnings []string
	if list != nil {
		if list.Store != n.Store {
			return nil, fmt.Errorf("the revocation list is store %q's, the notice is signed for store %q", list.Store, n.Store)
		}
		v.Retired = map[string]int64{}
		for _, k := range list.Keys {
			v.Retired[k.Key] = k.At
		}
		i := slices.IndexFunc(list.Keys, func(k pkg.RetiredKey) bool { return k.Key == r.Key })
		switch _, err := v.Notice(raw); {
		case errors.Is(err, licence.ErrRetired):
			return nil, fmt.Errorf("the notice does not verify: %w (%s), and the notice is dated from then on", err, retiredKey(list.Keys[i]))
		case err != nil:
			return nil, fmt.Errorf("the notice does not verify: %w", err)
		case i >= 0:
			warnings = append(warnings, fmt.Sprintf("the notice is signed with a licence key the store took back (%s) and dated before, a date whoever has the leaked key writes as they like: "+
				"trust it only if your server had it before then or the store confirms transaction %s (GET /v1/iap/transactions/%[2]s)", retiredKey(list.Keys[i]), n.Transaction))
		}
	}
	var body bytes.Buffer
	if err := json.Indent(&body, []byte(r.Body), "", "  "); err != nil {
		return nil, err
	}
	fmt.Fprintf(w, "the notice verifies: signed for store %q, %s %s of %s\n%s\n", n.Store, n.Type, n.Transaction, n.App, body.Bytes())
	return warnings, nil
}
