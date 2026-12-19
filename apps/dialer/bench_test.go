package main

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// manyContacts is a book of n contacts with Chinese names, their pinyin
// and a mobile number each, as tools/perf/seed.py makes them.
func manyContacts(n int) []ui.Contact {
	sur := [][2]string{{"\u5f20", "zhang"}, {"\u738b", "wang"}, {"\u674e", "li"}, {"\u5218", "liu"}, {"\u9648", "chen"}, {"\u6768", "yang"}, {"\u9ec4", "huang"}, {"\u8d75", "zhao"}}
	given := [][2]string{{"\u4f1f", "wei"}, {"\u82b3", "fang"}, {"\u5a1c", "na"}, {"\u654f", "min"}, {"\u9759", "jing"}, {"\u4e3d", "li"}, {"\u5f3a", "qiang"}, {"\u78ca", "lei"}, {"\u519b", "jun"}, {"\u6d0b", "yang"}}
	out := make([]ui.Contact, n)
	for i := range out {
		s, g, h := sur[i%len(sur)], given[i/len(sur)%len(given)], given[i/len(sur)/len(given)%len(given)]
		out[i] = ui.Contact{ID: fmt.Sprintf("c%d", i+1), Name: s[0] + g[0] + h[0], Pinyin: s[1] + " " + g[1] + " " + h[1], Number: fmt.Sprintf("13%09d", i*7919%1000000000)}
	}
	return out
}

// pageMetrics reports of page s its nodes, its size as the update the
// app sends, and what decoding that costs the Shell.
func pageMetrics(b *testing.B, s ui.Screen) {
	raw, _ := json.Marshal(ui.Msg{T: ui.MsgUpdate, Screen: &s})
	start := time.Now()
	for range 5 {
		var m ui.Msg
		_ = json.Unmarshal(raw, &m)
	}
	b.ReportMetric(float64(len(s.Body)), "nodes/page")
	b.ReportMetric(float64(len(raw)), "bytes/page")
	b.ReportMetric(float64(time.Since(start).Microseconds())/5, "decode-us/page")
}

// BenchmarkMainPage is the main page with 3000 contacts and a full call
// log, made at each digit typed (docs/37-motion.md §9).
func BenchmarkMainPage(b *testing.B) {
	contacts := manyContacts(3000)
	log := make([]ui.TelLogEntry, 200)
	for i := range log {
		c := contacts[i*7%len(contacts)]
		log[i] = ui.TelLogEntry{Number: c.Number, Name: c.Name, Dir: "out", Result: "outgoing", At: int64(len(log) - i)}
		if i%3 == 0 {
			log[i] = ui.TelLogEntry{Number: fmt.Sprintf("1590000%04d", i), Dir: "in", Result: "missed", At: int64(len(log) - i)}
		}
	}
	for _, q := range []string{"", "1", "138", "94"} {
		b.Run("q="+q, func(b *testing.B) {
			d := newDialer(&fakePages{})
			d.contacts, d.log = contacts, log
			var s ui.Screen
			b.ReportAllocs()
			for b.Loop() {
				s = d.numberScreen("main", q)
			}
			pageMetrics(b, s)
		})
	}
}
