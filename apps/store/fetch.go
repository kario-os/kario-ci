package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"
)

// The limits on the store's requests. The catalogue, the takedowns and a
// report are a MiB at most: each has shortWait in all, so a reload that
// hangs does not hold up the next one. A package is up to 64 MiB, minutes
// on a busy 10 Mbit/s link: the store has answerWait to send its head (it
// thins the package or makes the delta first), then the body goes on while
// bytes keep coming and fails after stallWait without one: TCP's resends,
// which back off by doubling, pick up within it after an outage of up to
// half of it.
var (
	shortWait  = 30 * time.Second
	answerWait = 30 * time.Second
	stallWait  = 30 * time.Second
)

// A package's progress is shown again once showEvery passed or showStep
// percent more of it came, not at every read: each time, the whole page
// goes to the system again.
const (
	showEvery = time.Second
	showStep  = 5
)

// packageClient downloads packages under answerWait and stallWait as they
// were when the store started.
type packageClient struct{ answer, stall time.Duration }

// do sends req: the head must come within answer, then the body fails once
// stall passes without a byte. show hears of the package's bytes as they
// come, got of total: the answer's Content-Length, else size.
func (c packageClient) do(req *http.Request, size int64, show func(got, total int64)) (*http.Response, error) {
	ctx, cancel := context.WithCancelCause(req.Context())
	noAnswer := errors.New(tr.T("The store did not answer within %d s", int(c.answer/time.Second)))
	answered := time.AfterFunc(c.answer, func() { cancel(noAnswer) })
	res, err := http.DefaultClient.Do(req.WithContext(ctx))
	if !answered.Stop() {
		if err == nil {
			res.Body.Close()
		}
		cancel(noAnswer)
		return nil, noAnswer
	}
	if err != nil {
		cancel(nil)
		return nil, err
	}
	stalled := errors.New(tr.T("The download stopped: nothing came for %d s", int(c.stall/time.Second)))
	body := &progressBody{ReadCloser: res.Body, ctx: ctx, cancel: cancel, stall: c.stall, why: stalled,
		idle: time.AfterFunc(c.stall, func() { cancel(stalled) }), total: size}
	if res.ContentLength > 0 {
		body.total = res.ContentLength
	}
	// An error's body is not the package.
	if res.StatusCode == http.StatusOK {
		body.show = show
	}
	res.Body = body
	return res, nil
}

// progressBody is a package's body: each read that brings bytes gives the
// next one stall more.
type progressBody struct {
	io.ReadCloser
	ctx    context.Context
	cancel context.CancelCauseFunc
	idle   *time.Timer
	stall  time.Duration
	why    error
	// got of total bytes came; show last heard of shown of them, at
	// shownAt.
	got, total, shown int64
	shownAt           time.Time
	show              func(got, total int64)
}

func (b *progressBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.idle.Reset(b.stall)
		b.got += int64(n)
		b.total = max(b.total, b.got)
		if b.show != nil && (time.Since(b.shownAt) >= showEvery || (b.got-b.shown)*100 >= showStep*b.total) {
			b.shown, b.shownAt = b.got, time.Now()
			b.show(b.got, b.total)
		}
	}
	if err != nil && errors.Is(context.Cause(b.ctx), b.why) {
		err = b.why
	}
	return n, err
}

func (b *progressBody) Close() error {
	b.idle.Stop()
	err := b.ReadCloser.Close()
	b.cancel(nil)
	return err
}
