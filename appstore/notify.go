package appstore

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/appreview"
	"github.com/kario-os/kario/licence"
)

// Notices to the developers' servers (docs/22 §4.13): each change of a
// purchase (bought, renewed, ended, refunded) is a kario-store-notice/1
// record, signed with the licence key as the receipts are, in the
// developer's log (GET /v1/iap/notices). When the app has a notice URL
// (POST /v1/developer/notice-url, which GET reads back) it is queued in
// purchases.json and StartNotices' goroutine posts it there, never in the
// purchase's request: at least once (the developer takes a notice once by
// its ID), a transaction's notices (a subscription's from its first period
// on) in order, each tried again after a wait that doubles for
// NoticeRetry. A restart goes on with the queue.

// NoticeRetry is how long the store tries to post a notice.
const NoticeRetry = 72 * time.Hour

// A queued notice's delivery: waiting, taken (a 2xx answer), or given up
// after NoticeRetry.
const (
	noticePending   = "pending"
	noticeDelivered = "delivered"
	noticeFailed    = "failed"
)

const (
	// noticeBatch is the most notices a pass posts, noticeConns at once.
	noticeBatch = 64
	noticeConns = 8
	// noticeTimeout is how long a try waits for the developer's server.
	noticeTimeout = 15 * time.Second
	// noticeMaxWait is the longest wait between two tries of a notice.
	noticeMaxWait = 6 * time.Hour
	// noticeIdle is the longest the goroutine waits between two passes:
	// a subscription's end is noticed within it.
	noticeIdle = time.Minute
)

// NewNoticeClient is the client that posts notices: HTTPS verified against
// roots (nil: the system's), no proxy, no redirect followed, and unless
// private only to public addresses (appreview.DialPublic, checked on the
// address connected to), so that no notice URL reaches into the store's
// own networks.
func NewNoticeClient(roots *x509.CertPool, private bool) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	if !private {
		dialer.Control = appreview.DialPublic
	}
	return &http.Client{
		Transport: &http.Transport{DialContext: dialer.DialContext, TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: noticeTimeout, MaxIdleConnsPerHost: 2, IdleConnTimeout: time.Minute},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// setNoticeURL sets where the store posts an app's notices ({"url": ""}:
// nowhere, which takes the queued ones off the queue), signed by the
// app's developer over the body (licence.NoticeURLMsg) and taken once, as
// setProducts. The notices made before stay in the log only.
func (s *Server) setNoticeURL(w http.ResponseWriter, r *http.Request) {
	app := r.URL.Query().Get("app")
	var req struct {
		URL string `json:"url"`
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<10+1))
	if err != nil || len(raw) > 4<<10 || json.Unmarshal(raw, &req) != nil {
		Fail(w, 400, errors.New(`send {"url": "https://..."}`))
		return
	}
	if req.URL != "" {
		if err := licence.CheckNoticeURL(req.URL); err != nil {
			Fail(w, 422, err)
			return
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.buyReady(w) {
		return
	}
	d, err := s.devAuth(r, func(name string, t int64) string { return licence.NoticeURLMsg(name, t, app, raw) })
	if err != nil {
		Fail(w, 403, err)
		return
	}
	if d.Status != "verified" || !s.ownsApp(d, app) {
		Fail(w, 403, errors.New("only the app's developer sets where its notices go"))
		return
	}
	once := "notice-url:" + r.Header.Get("X-Signature")
	if s.nonces[once] != 0 {
		Fail(w, 409, errors.New("this request was sent already: sign it again"))
		return
	}
	s.remember(once, s.now())
	if req.URL == "" {
		delete(s.buy.NoticeURLs, app)
		for i := range s.buy.Notices {
			if n := &s.buy.Notices[i]; n.App == app && n.Status == noticePending {
				n.Status, n.Next = "", 0
			}
		}
	} else {
		s.buy.NoticeURLs[app] = req.URL
	}
	s.saveBuy()
	log.Printf("notice URL of %s set by %s", app, d.Name)
	WriteJSON(w, 200, licence.NoticeURL{App: app, URL: req.URL})
}

// noticeURL is where the store posts an app's notices ("" nowhere), for
// its developer (signed, licence.NoticeURLReadMsg).
func (s *Server) noticeURL(w http.ResponseWriter, r *http.Request) {
	app := r.URL.Query().Get("app")
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.buyReady(w) {
		return
	}
	d, err := s.devAuth(r, func(name string, t int64) string { return licence.NoticeURLReadMsg(name, t, app) })
	if err != nil {
		Fail(w, 403, err)
		return
	}
	if d.Status != "verified" || !s.ownsApp(d, app) {
		Fail(w, 403, errors.New("only the app's developer reads where its notices go"))
		return
	}
	WriteJSON(w, 200, licence.NoticeURL{App: app, URL: s.buy.NoticeURLs[app]})
}

// queueNotice keeps n in the developer's log, and queues it when its app
// has a notice URL. The log drops its oldest notices past maxNotices,
// never one still queued.
func (s *Server) queueNotice(n notice) {
	if s.buy.NoticeURLs[n.App] != "" {
		n.Status, n.Next = noticePending, n.Created
	}
	s.buy.Notices = append(s.buy.Notices, n)
	if drop := len(s.buy.Notices) - maxNotices; drop > 0 {
		kept := s.buy.Notices[:0]
		for _, o := range s.buy.Notices {
			if drop > 0 && o.Status != noticePending {
				drop--
				continue
			}
			kept = append(kept, o)
		}
		s.buy.Notices = kept
	}
	if n.Status == noticePending {
		select {
		case s.noticeWake <- struct{}{}:
		default:
		}
	}
}

// StartNotices posts the queued notices, those a previous run left
// included, in a goroutine of its own until stop, which waits for it to
// end. A store calls it once its hooks are set.
func (s *Server) StartNotices() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	wake := make(chan struct{}, 1)
	s.mu.Lock()
	s.noticeWake = wake
	client := s.NoticeHTTP
	s.mu.Unlock()
	if client == nil {
		client = NewNoticeClient(nil, false)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			timer := time.NewTimer(s.deliverNotices(ctx, client))
			select {
			case <-ctx.Done():
			case <-wake:
			case <-timer.C:
			}
			timer.Stop()
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// delivery is a try of the notice Seq.
type delivery struct {
	seq         int64
	url, record string
	err         error
}

// deliverNotices notices the subscriptions that ended and posts the
// notices due, pass after pass while some are. It says how long until the
// next is due, at most noticeIdle. A try that stop cut short does not
// count: the notice stays as it was for the next run.
func (s *Server) deliverNotices(ctx context.Context, client *http.Client) time.Duration {
	for {
		s.mu.Lock()
		if s.buyErr != nil {
			s.mu.Unlock()
			return noticeIdle
		}
		now := s.now()
		ended := s.endSubscriptions(now)
		due, wait := s.dueNotices(now)
		if ended {
			s.saveBuy()
		}
		s.mu.Unlock()
		if len(due) == 0 || ctx.Err() != nil {
			return wait
		}
		sendNotices(ctx, client, due)
		if ctx.Err() != nil {
			return 0
		}
		s.mu.Lock()
		now = s.now()
		for _, d := range due {
			s.tried(d, now)
		}
		s.saveBuy()
		s.mu.Unlock()
	}
}

// dueNotices are the queued notices to post now, of each transaction's
// (each Chain's) only the first still queued, and how long until the next
// one is due.
func (s *Server) dueNotices(now time.Time) ([]*delivery, time.Duration) {
	var due []*delivery
	wait := noticeIdle
	held := map[string]bool{}
	for _, n := range s.buy.Notices {
		if n.Status != noticePending || held[n.Chain] {
			continue
		}
		held[n.Chain] = true
		url := s.buy.NoticeURLs[n.App]
		switch {
		case url == "":
		case n.Next > now.Unix():
			wait = min(wait, time.Unix(n.Next, 0).Sub(now))
		case len(due) < noticeBatch:
			due = append(due, &delivery{seq: n.Seq, url: url, record: n.Record})
		}
	}
	return due, wait
}

// sendNotices tries each delivery, noticeConns at once.
func sendNotices(ctx context.Context, client *http.Client, due []*delivery) {
	slots := make(chan struct{}, noticeConns)
	var wg sync.WaitGroup
	for _, d := range due {
		slots <- struct{}{}
		wg.Go(func() {
			d.err = postNotice(ctx, client, d.url, d.record)
			<-slots
		})
	}
	wg.Wait()
}

// noticeStatus is a developer server's answer that is not 2xx.
type noticeStatus int

func (c noticeStatus) Error() string { return fmt.Sprintf("HTTP %d", int(c)) }

// postNotice posts a notice's record to url; a 2xx answer takes it.
func postNotice(ctx context.Context, client *http.Client, url, record string) error {
	ctx, cancel := context.WithTimeout(ctx, noticeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", url, strings.NewReader(record))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
	res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return noticeStatus(res.StatusCode)
	}
	return nil
}

// tried records a try of a notice: taken, or due again after a wait that
// doubles from a minute to noticeMaxWait, the last try NoticeRetry after
// the notice was made, after which it is given up (it stays in the log).
func (s *Server) tried(d *delivery, now time.Time) {
	i := slices.IndexFunc(s.buy.Notices, func(n notice) bool { return n.Seq == d.seq })
	if i < 0 || s.buy.Notices[i].Status != noticePending {
		return
	}
	n := &s.buy.Notices[i]
	n.Tries++
	if d.err == nil {
		n.Status, n.Delivered, n.Next, n.Error = noticeDelivered, now.Unix(), 0, ""
		return
	}
	n.Error = noticeError(d.err)
	end := n.Created + int64(NoticeRetry/time.Second)
	if now.Unix() >= end {
		n.Status, n.Next = noticeFailed, 0
		log.Printf("notice %d of %s given up after %d tries: %s", n.Seq, n.App, n.Tries, n.Error)
		return
	}
	n.Next = min(now.Add(min(time.Minute<<min(n.Tries-1, 10), noticeMaxWait)).Unix(), end)
}

// noticeError is what the developer's log says of a failed try: what the
// developer could see from their own server, nothing of the store's
// networks.
func noticeError(err error) string {
	var code noticeStatus
	var cert *tls.CertificateVerificationError
	var ne net.Error
	switch {
	case errors.As(err, &code):
		return code.Error()
	case errors.Is(err, appreview.ErrNotPublic):
		return "not a public address"
	case errors.As(err, &cert):
		return "its TLS certificate is not trusted"
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout():
		return "no answer in time"
	}
	return "could not connect"
}

// endSubscriptions makes the expired notice of each subscription whose
// last period (refunded ones aside) ended, its grace too while the store
// renews it (renew.go), within NoticeRetry of its end: a store that was
// stopped longer does not tell of old ends, nor does the renewal loop
// (endSub) when it finds them first. One whose latest period was
// refunded is not told (the refund notice said it).
func (s *Server) endSubscriptions(now time.Time) bool {
	last := map[string]*txn{}
	for _, t := range s.buy.Txns {
		if t.Kind == licence.KindSubscription && t.Refunded == 0 {
			if l := last[t.Original]; l == nil || t.Expires > l.Expires {
				last[t.Original] = t
			}
		}
	}
	var ended []*txn
	for _, t := range last {
		if sub := s.buy.Subs[t.Original]; sub != nil && sub.Txn != t.ID {
			continue
		}
		end := s.subUntil(t)
		if !t.Ended && end <= now.Unix() && now.Unix()-end < int64(NoticeRetry/time.Second) {
			ended = append(ended, t)
		}
	}
	slices.SortFunc(ended, func(a, b *txn) int { return cmp.Or(cmp.Compare(a.Expires, b.Expires), strings.Compare(a.ID, b.ID)) })
	for _, t := range ended {
		t.Ended = true
		s.notify(t, licence.NoticeExpired, now)
	}
	return len(ended) > 0
}
