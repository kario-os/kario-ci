package main

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// twoYears is a conversation of 3000 messages over two years with who.
func twoYears(who string) []ui.SMS {
	var msgs []ui.SMS
	for i := range 3000 {
		dir := "in"
		if i%3 == 0 {
			dir = "out"
		}
		msgs = append(msgs, ui.SMS{ID: fmt.Sprintf("s%d", i+1), Dir: dir, Peer: who, Read: true,
			Text: fmt.Sprintf("Message %d: see you at the north gate of the station at %d", i+1, i%24), At: 1_700_000_000 + int64(i)*21600})
	}
	return msgs
}

// BenchmarkLongThreadPage is the page of a conversation of 3000 messages
// over two years, made at each key typed in its input: what it costs the
// app, its nodes, its size as the update the app sends and what decoding
// that costs the Shell (docs/37-motion.md §9).
func BenchmarkLongThreadPage(b *testing.B) {
	b.Setenv("PHONE_REGION", "CN")
	const who = "13800000016"
	m := &messages{thread: who, msgs: twoYears(who)}
	var s ui.Screen
	b.ReportAllocs()
	for b.Loop() {
		s = m.threadScreen()
	}
	raw, _ := json.Marshal(ui.Msg{T: ui.MsgUpdate, Screen: &s})
	start := time.Now()
	for range 5 {
		var back ui.Msg
		_ = json.Unmarshal(raw, &back)
	}
	b.ReportMetric(float64(len(s.Body)), "nodes/page")
	b.ReportMetric(float64(len(raw)), "bytes/page")
	b.ReportMetric(float64(time.Since(start).Microseconds())/5, "decode-us/page")
}

// BenchmarkLongThreadOpen is that conversation opened from the list, from
// the key to its page reaching the Shell: the app's calls, sms.list among
// them, answered by a fake Shell that encodes the answer as phone-smsd
// does and decodes and encodes it again as the Shell does, and the page
// the app makes and sends (docs/37-motion.md §9).
func BenchmarkLongThreadOpen(b *testing.B) {
	b.Setenv("PHONE_REGION", "CN")
	const who = "13800000016"
	msgs := twoYears(who)
	f := &fakeShell{threads: []ui.SMSThread{{Thread: "+86" + who, Peer: who, Count: len(msgs), Last: msgs[len(msgs)-1]}}, msgs: msgs, whole: true}
	startMessages(b, f)
	open, popped := action("list", "t:"+who, ui.ActionOpen, ""), ui.Msg{T: ui.MsgPopped, ScreenID: "thread"}
	var s ui.Screen
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		s = f.do(open, "thread")
		b.StopTimer()
		f.do(popped, "list")
		b.StartTimer()
	}
	b.ReportMetric(float64(len(s.Body)), "nodes/page")
}
