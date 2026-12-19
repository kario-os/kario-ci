package nfcd

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// Tags: while the phone is in use (screen on and unlocked, NFC on, no
// reader-mode session) on a controller that says so (nfc.Info's Tags),
// nfcd polls for tags and tells the shell what each one holds
// (svc.NFCEventTag), once per tap: a tag that stays on the phone is told
// again only after it has been away tagGone. Android's tag dispatch, for
// links and text.

var (
	tagGone   = 1500 * time.Millisecond
	tagRepoll = 300 * time.Millisecond
	// tagRetry is the wait after a poll the controller refused.
	tagRetry = 2 * time.Second
)

type tagLoop struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// syncTags starts or stops looking for tags as the phone's state says. A
// loop starts once the one stopped before it is done, and a reader
// session waits for the loop it stopped (tagsIdle): one Read at a time.
func (e *engine) syncTags() {
	want := e.ctl.Info().Tags && e.st.Enabled && e.zoned && e.pol.ScreenOn && !e.pol.Locked && e.reader == nil
	switch {
	case want && e.tags == nil:
		ctx, cancel := context.WithCancel(context.Background())
		l := &tagLoop{cancel: cancel, done: make(chan struct{})}
		e.tags = l
		prev := e.tagsStopped
		go func() {
			if prev != nil {
				<-prev
			}
			e.lookForTags(ctx, l)
		}()
	case !want && e.tags != nil:
		e.tags.cancel()
		e.tagsStopped, e.tags = e.tags.done, nil
	}
}

// tagsIdle waits, outside the engine's lock, until no tag loop polls.
func (e *engine) tagsIdle() {
	e.mu.Lock()
	done := e.tagsStopped
	e.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (e *engine) lookForTags(ctx context.Context, l *tagLoop) {
	defer close(l.done)
	var last []byte
	wait := func(d time.Duration) {
		select {
		case <-ctx.Done():
		case <-time.After(d):
		}
	}
	for ctx.Err() == nil {
		rctx, cancel := context.WithTimeout(ctx, tagGone)
		t, err := e.ctl.Read(rctx)
		cancel()
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, nfc.ErrNoCard):
			last = nil
			continue
		case err != nil:
			log.Printf("looking for tags: %v", err)
			wait(tagRetry)
			continue
		}
		again := last != nil && (string(t.UID) == string(last) || randomUID(t.UID) && randomUID(last))
		last = t.UID
		var tag ui.NFCTag
		if !again {
			tag = e.tagOf(t)
		}
		if x, ok := e.ctl.(nfc.Exchanger); ok {
			x.Release()
		}
		if !again {
			e.mu.Lock()
			if e.tags == l {
				e.emit(svc.NFCEvent{Event: svc.NFCEventTag, Tag: &tag})
			}
			e.mu.Unlock()
		}
		wait(tagRepoll)
	}
}

// randomUID: an NFCID1 drawn anew for every field (4 bytes, the first
// 0x08), as a phone's card emulation answers; each poll would be a new
// tag.
func randomUID(uid []byte) bool { return len(uid) == 4 && uid[0] == 0x08 }

// tagOf is the tag t as the shell and apps get it, with the NDEF message
// it holds where the controller keeps it to be read.
func (e *engine) tagOf(t nfc.Tag) ui.NFCTag {
	tag := ui.NFCTag{UID: strings.ToUpper(hex.EncodeToString(t.UID)), ATQA: strings.ToUpper(hex.EncodeToString(t.ATQA[:])),
		SAK: fmt.Sprintf("%02X", t.SAK), ISODep: t.ISODep}
	if x, ok := e.ctl.(nfc.Exchanger); ok {
		if msg, err := nfc.ReadNDEF(x, t); err == nil {
			tag.NDEF = ndefRecords(msg)
		} else if !errors.Is(err, nfc.ErrNoNDEF) {
			log.Printf("tag %s: NDEF: %v", tag.UID, err)
		}
	}
	return tag
}

// ndefRecords is a message's records as ui.NFCRecords, the first
// ui.NFCRecordsMax of them; nil for one that does not parse.
func ndefRecords(msg []byte) []ui.NFCRecord {
	rs, err := nfc.ParseNDEF(msg)
	if err != nil {
		return nil
	}
	var out []ui.NFCRecord
	for _, r := range rs[:min(len(rs), ui.NFCRecordsMax)] {
		var o ui.NFCRecord
		if uri, ok := r.URI(); ok {
			o = ui.NFCRecord{Kind: ui.NFCRecordURI, URI: cut(uri), Text: cut(r.Title())}
		} else if lang, text, ok := r.Text(); ok {
			o = ui.NFCRecord{Kind: ui.NFCRecordText, Text: cut(text), Lang: cut(lang)}
		} else if r.TNF == nfc.TNFMedia {
			o = ui.NFCRecord{Kind: ui.NFCRecordMIME, Type: cut(string(r.Type))}
			if strings.HasPrefix(o.Type, "text/") && utf8.Valid(r.Payload) {
				o.Text = cut(string(r.Payload))
			}
		} else {
			o = ui.NFCRecord{Kind: ui.NFCRecordOther, Type: cut(string(r.Type))}
		}
		out = append(out, o)
	}
	return out
}

// cut is s in at most ui.NFCTextMax bytes, whole characters, valid UTF-8.
func cut(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if len(s) <= ui.NFCTextMax {
		return s
	}
	n := ui.NFCTextMax
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
