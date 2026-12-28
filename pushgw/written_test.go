package pushgw

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/statefile"
)

// written is the bytes this process has written so far: /proc/self/io's
// wchar, every write(2) of every thread, the state's and any other.
func written(tb testing.TB) int64 {
	tb.Helper()
	raw, err := os.ReadFile("/proc/self/io")
	if err != nil {
		tb.Fatal(err)
	}
	for l := range strings.SplitSeq(string(raw), "\n") {
		if v, ok := strings.CutPrefix(l, "wchar: "); ok {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				tb.Fatal(err)
			}
			return n
		}
	}
	tb.Fatalf("no wchar in /proc/self/io:\n%s", raw)
	return 0
}

// A write costs the devices it changed, not the state: at 10,000 devices
// with a day's tombstones (16 MB, which an instance of a cluster keeps),
// pushes to 1, 32 and 320 devices write their devices' JSON (about 1.7 kB
// each, the message in it) and little more, whether they share a write or
// not. Every write used to write the whole state twice, 32 MB.
func TestWritesOnlyWhatChanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	g := gatewayWith(t, path, 10000, 40)
	g.Join([]byte(testKey), &http.Client{Timeout: time.Second}, nil)
	send := func(devs []string) {
		var wg sync.WaitGroup
		for _, dev := range devs {
			wg.Go(func() {
				s := push.Send{Token: push.TokenAt(g.key, dev, "com.example.chat", 0), Title: "hi"}
				if rec := do(t, g.push, s); rec.Code != http.StatusOK {
					t.Errorf("push to %s: %d %s", dev, rec.Code, rec.Body)
				}
			})
		}
		wg.Wait()
	}
	// The first write after a start is the whole state.
	send([]string{"dev-0"})
	next := 1
	for _, n := range []int{1, 32, 320} {
		var devs []string
		for i := range n {
			devs = append(devs, fmt.Sprintf("dev-%d", next+i))
		}
		next += n
		before := written(t)
		send(devs)
		w := written(t) - before
		size := 0
		g.mu.Lock()
		for _, dev := range devs {
			raw, _ := json.Marshal(g.devices[dev])
			size += len(raw)
		}
		g.mu.Unlock()
		if limit := 2*size + 64<<10; w < int64(size) || w > int64(limit) {
			t.Errorf("pushes to %d devices (%d bytes of JSON) wrote %d bytes, want %d to %d", n, size, w, size, limit)
		}
	}
}

// A load drops the tombstones and the queued messages whose time is up. A
// gateway down for a day loads the day's; an instance of a cluster keeps a
// tombstone as long as its message would have lived (24 hours by
// default), and only a change to its device dropped them, so a device that
// did not connect again kept them for ever. They guard against nothing (a
// peer's copy of an expired message is refused anyway), and the state
// written next has none.
func TestLoadDropsExpired(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	dead, live := time.Now().Add(-25*time.Hour).UnixMilli(), time.Now().Add(time.Hour).UnixMilli()
	g := gatewayWith(t, path, 2, 0, func(st *savedState) {
		d := st.Devices["dev-0"]
		d.Acked = map[string]int64{"m1-dead": dead, "m1-live": live}
		d.Queue = []push.Message{{ID: "m1-gone", App: "com.example.chat", Title: "late", Expires: dead},
			{ID: "m2-kept", App: "com.example.chat", Title: "kept", Expires: live}}
	})
	g.Join([]byte(testKey), &http.Client{Timeout: time.Second}, nil)
	check := func(when string, d *device) {
		t.Helper()
		var queued []string
		for _, m := range d.Queue {
			queued = append(queued, m.ID)
		}
		if acked := slices.Sorted(maps.Keys(d.Acked)); !slices.Equal(acked, []string{"m1-live"}) || !slices.Equal(queued, []string{"m2-kept"}) {
			t.Errorf("%s: tombstones %q, queued %q; want only the live ones", when, acked, queued)
		}
	}
	g.mu.Lock()
	check("loaded", g.devices["dev-0"])
	g.mu.Unlock()
	if rec := do(t, g.push, push.Send{Token: push.TokenAt(g.key, "dev-1", "com.example.chat", 0), Title: "hi"}); rec.Code != http.StatusOK {
		t.Fatalf("push: %d %s", rec.Code, rec.Body)
	}
	var st savedState
	if _, err := statefile.ReadJSON(path, &st); err != nil || st.Devices["dev-0"] == nil {
		t.Fatalf("the state file: %v", err)
	}
	check("written", st.Devices["dev-0"])
}

// BenchmarkPush10k: app servers, 32 at once or one, each waiting for its
// answer, push to 10 000 devices whose state is fresh or holds a day's
// tombstones (40 messages acknowledged a device, docs/21 §5), which a
// gateway alone drops with its first write and an instance of a cluster
// keeps. The first write after the start is made before the timing.
// Besides the state's size as loaded and the file's at the end it reports
// the bytes written a second (all of the process's), the p99 of a push,
// the syncs of the state file or its log a second (a write's; a snapshot
// syncs both) and the pushes a second.
func BenchmarkPush10k(b *testing.B) {
	for _, c := range []struct {
		name    string
		acked   int
		cluster bool
	}{{"fresh", 0, false}, {"day", 40, false}, {"cluster-day", 40, true}} {
		for _, senders := range []int{32, 1} {
			b.Run(fmt.Sprintf("%s/%d", c.name, senders), func(b *testing.B) { benchPushes(b, c.acked, c.cluster, senders) })
		}
	}
}

func benchPushes(b *testing.B, acked int, cluster bool, senders int) {
	path := filepath.Join(b.TempDir(), "state.json")
	g := gatewayWith(b, path, 10000, acked)
	if cluster {
		g.Join([]byte(testKey), &http.Client{Timeout: time.Second}, nil)
	}
	st, err := os.Stat(path)
	if err != nil {
		b.Fatal(err)
	}
	bodies := make([][]byte, 10000)
	for i := range bodies {
		bodies[i], _ = json.Marshal(push.Send{Token: push.TokenAt(g.key, fmt.Sprintf("dev-%d", i), "com.example.chat", 0), Title: "hi"})
	}
	pushOne := func(body []byte) int {
		rec := httptest.NewRecorder()
		g.push(rec, httptest.NewRequest(http.MethodPost, "/v1/push", bytes.NewReader(body)))
		return rec.Code
	}
	if code := pushOne(bodies[len(bodies)-1]); code != http.StatusOK {
		b.Fatalf("first push: %d", code)
	}
	var syncs atomic.Int64
	statefile.WatchSyncs(func(p string) {
		if p == path || p == path+".log" {
			syncs.Add(1)
		}
	})
	defer statefile.WatchSyncs(nil)
	lat := make([][]time.Duration, senders)
	var next atomic.Int64
	var wg sync.WaitGroup
	before := written(b)
	b.ResetTimer()
	start := time.Now()
	for s := range lat {
		wg.Go(func() {
			for i := next.Add(1) - 1; i < int64(b.N); i = next.Add(1) - 1 {
				t0 := time.Now()
				code := pushOne(bodies[i%int64(len(bodies))])
				lat[s] = append(lat[s], time.Since(t0))
				if code != http.StatusOK {
					b.Errorf("push: %d", code)
					return
				}
			}
		})
	}
	wg.Wait()
	took := time.Since(start)
	b.StopTimer()
	bytesOut := written(b) - before
	all := slices.Concat(lat...)
	if len(all) == 0 {
		return
	}
	file, err := os.Stat(path)
	if err != nil {
		b.Fatal(err)
	}
	slices.Sort(all)
	b.ReportMetric(float64(st.Size())/1e6, "MB-state")
	b.ReportMetric(float64(file.Size())/1e6, "MB-file")
	b.ReportMetric(float64(bytesOut)/1e6/took.Seconds(), "MB/s")
	b.ReportMetric(float64(all[len(all)*99/100])/float64(time.Millisecond), "p99-ms")
	b.ReportMetric(float64(syncs.Load())/took.Seconds(), "writes/s")
	b.ReportMetric(float64(b.N)/took.Seconds(), "pushes/s")
}
