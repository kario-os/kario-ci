package shell

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/wire"
)

// The soak run: PHONE_SOAK (a duration) of soak.script rounds on the full
// stack with a headless phone-paint (make soak; make soak-short is five
// minutes). Every PHONE_SOAK_EVERY (a minute) it samples the Shell (this
// process), the renderer and each service into PHONE_SOAK_OUT, and once
// more at the end of each round, on the idle screen with the round's apps
// stopped, into the -rounds file beside it. The rows are yocto's
// soak-boot.sh's with two columns more, so its report reads them too.
// PHONE_SOAK_HEAP names a directory for the Shell's heap profile at the
// end of round 2, 12, 22 and so on.
const (
	soakEnv      = "PHONE_SOAK"
	soakOutEnv   = "PHONE_SOAK_OUT"
	soakEveryEnv = "PHONE_SOAK_EVERY"
	soakScript   = "soak.script"
	soakHeader   = "seconds,group,name,pid,rss_kb,fds,threads,goroutines,anon_kb,file_kb,heap_kb,round"
)

// What a sample holds of a process, in the columns' order after its pid;
// -1 is not known (written "-"): the goroutines and live heap of a program
// not in Go or not answering wire.GoRuntime.
const (
	soakRSS = iota
	soakFDs
	soakThreads
	soakGoroutines
	soakAnon
	soakFile
	soakHeap
	soakCols
)

var soakColNames = [soakCols]string{"rss_kb", "fds", "threads", "goroutines", "anon_kb", "file_kb", "heap_kb"}

// soakServers stand in for servers on the internet and keep what they are
// sent: sampled (group "server"), not judged.
var soakServers = []string{"phone-pushgw", "phone-chatsrv", "phone-storesrv"}

// soakGoSocks are the sockets of the services written in Go, which answer
// wire.GoRuntime (phone-shell --service-goroutines asks the same).
var soakGoSocks = []string{svc.MediadSock, svc.KeystoredSock, svc.AudiodSock, svc.ImedSock, svc.NfcdSock,
	svc.SmsdSock, svc.DisplaydSock, svc.PushdSock}

type soakRow struct {
	sec         float64
	group, name string
	pid         int
	v           [soakCols]float64
	round       int
}

func (r soakRow) key() string { return r.group + " " + r.name + " " + strconv.Itoa(r.pid) }

func (r soakRow) csv() string {
	f := []string{strconv.FormatFloat(r.sec, 'f', 0, 64), r.group, r.name, strconv.Itoa(r.pid)}
	for _, v := range r.v {
		if v < 0 {
			f = append(f, "-")
		} else {
			f = append(f, strconv.FormatFloat(v, 'f', 0, 64))
		}
	}
	return strings.Join(append(f, strconv.Itoa(r.round)), ",")
}

// procSample is pid's resident, anonymous and file-backed memory (kB),
// threads and open descriptors; false once it has gone.
func procSample(pid string) (v [soakCols]float64, ok bool) {
	raw, err := os.ReadFile(filepath.Join("/proc", pid, "status"))
	if err != nil {
		return v, false
	}
	fields := map[string]int{"VmRSS": soakRSS, "RssAnon": soakAnon, "RssFile": soakFile, "Threads": soakThreads}
	for _, l := range strings.Split(string(raw), "\n") {
		k, val, _ := strings.Cut(l, ":")
		if i, ok := fields[k]; ok {
			v[i], _ = strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(val), " kB"), 64)
		}
	}
	ents, err := os.ReadDir(filepath.Join("/proc", pid, "fd"))
	if err != nil {
		return v, false
	}
	v[soakFDs] = float64(len(ents))
	v[soakGoroutines], v[soakHeap] = -1, -1
	return v, true
}

// procParent is pid's parent (field 4 of /proc/<pid>/stat), 0 when it is
// gone.
func procParent(pid int) int {
	raw, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	i := bytes.LastIndexByte(raw, ')')
	if i < 0 {
		return 0
	}
	f := strings.Fields(string(raw[i+1:]))
	if len(f) < 2 {
		return 0
	}
	ppid, _ := strconv.Atoi(f[1])
	return ppid
}

// childrenNamed are this process's children running a program called name.
func childrenNamed(name string) []int {
	var pids []int
	ents, _ := os.ReadDir("/proc")
	me := os.Getpid()
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || procParent(pid) != me {
			continue
		}
		if exe, err := os.Readlink(filepath.Join("/proc", e.Name(), "exe")); err == nil && filepath.Base(exe) == name {
			pids = append(pids, pid)
		}
	}
	return pids
}

// serviceStats asks each Go service in run for its pid, goroutines and live
// heap; one that does not answer within a second is left out.
func serviceStats(run string) map[int]wire.GoStats {
	out := map[int]wire.GoStats{}
	for _, sock := range soakGoSocks {
		cl, err := wire.Dial(filepath.Join(run, sock))
		if err != nil {
			continue
		}
		var st wire.GoStats
		if cl.CallTimeout(wire.GoRuntime, nil, &st, time.Second) == nil {
			out[st.PID] = st
		}
		cl.Close()
	}
	return out
}

// liveHeapKB is the Shell's heap that the last collection kept.
func liveHeapKB() float64 {
	s := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	metrics.Read(s)
	if s[0].Value.Kind() != metrics.KindUint64 {
		return -1
	}
	return float64(s[0].Value.Uint64()) / 1024
}

// soakSampleNow is a row for this process (the Shell), the renderer and
// each service.
func soakSampleNow(sec float64, round int, run string, svcs *e2eServices) []soakRow {
	var rows []soakRow
	add := func(group, name string, pid int, extra func(*[soakCols]float64)) {
		v, ok := procSample(strconv.Itoa(pid))
		if !ok {
			return
		}
		if extra != nil {
			extra(&v)
		}
		rows = append(rows, soakRow{sec: sec, group: group, name: name, pid: pid, v: v, round: round})
	}
	add("shell", "phone-shell", os.Getpid(), func(v *[soakCols]float64) {
		v[soakGoroutines] = float64(runtime.NumGoroutine())
		v[soakHeap] = liveHeapKB()
	})
	for _, pid := range childrenNamed("phone-paint") {
		add("shell", "phone-paint", pid, nil)
	}
	stats := serviceStats(run)
	pids := svcs.pids()
	names := make([]string, 0, len(pids))
	for name := range pids {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		group := "shell"
		if slices.Contains(soakServers, name) {
			group = "server"
		}
		add(group, name, pids[name], func(v *[soakCols]float64) {
			if st, ok := stats[pids[name]]; ok {
				v[soakGoroutines] = float64(st.Goroutines)
				if st.LiveHeap > 0 {
					v[soakHeap] = float64(st.LiveHeap) / 1024
				}
			}
		})
	}
	return rows
}

// theilSen is the median of the slopes between every two samples: an
// outlying sample, or a sawtooth over several periods, moves it little.
func theilSen(xs, ys []float64) float64 {
	var s []float64
	for i := range xs {
		for j := i + 1; j < len(xs); j++ {
			if xs[j] != xs[i] {
				s = append(s, (ys[j]-ys[i])/(xs[j]-xs[i]))
			}
		}
	}
	if len(s) == 0 {
		return 0
	}
	slices.Sort(s)
	if n := len(s); n%2 == 0 {
		return (s[n/2-1] + s[n/2]) / 2
	}
	return s[len(s)/2]
}

// soakSeries are the rows of each process (a restarted one is a new
// series), in the order they first appear.
func soakSeries(rows []soakRow) (keys []string, by map[string][]soakRow) {
	by = map[string][]soakRow{}
	for _, r := range rows {
		k := r.key()
		if _, ok := by[k]; !ok {
			keys = append(keys, k)
		}
		by[k] = append(by[k], r)
	}
	return keys, by
}

// soakTrend is the Theil–Sen slope per hour of column col over rows, and
// the span of hours it is over; false with fewer than minSamples known.
func soakTrend(rows []soakRow, col int) (perHour, hours float64, ok bool) {
	var xs, ys []float64
	for _, r := range rows {
		if r.v[col] >= 0 {
			xs, ys = append(xs, r.sec/3600), append(ys, r.v[col])
		}
	}
	if len(xs) < soakMinSamples {
		return 0, 0, false
	}
	return theilSen(xs, ys), xs[len(xs)-1] - xs[0], true
}

// soakMinSamples: fewer round-end samples than this judge nothing.
const soakMinSamples = 5

// soakLimit is how much a column may grow over the judged rounds (its
// Theil–Sen slope times their span) before it counts as a leak; 0 is not
// judged.
type soakLimit [soakCols]float64

// The limits, for the Shell and for the renderer and each service. At the
// end of a round the Shell is on the idle screen with no app running:
// descriptors, threads and goroutines are back where they were, and the
// live heap is measured after a collection. A service's live heap is from
// its own last collection, whenever that was: mediad's is 3 to 8 MB from
// one round to the next. Resident memory is judged loosely: Go's runtime
// and the pages of code a program has run grow for the first half hour
// (docs/40 §11.6).
var (
	soakShellLimit = soakLimit{soakRSS: 16 << 10, soakFDs: 4, soakThreads: 4, soakGoroutines: 8, soakHeap: 4 << 10}
	soakSvcLimit   = soakLimit{soakRSS: 8 << 10, soakFDs: 3, soakThreads: 3, soakGoroutines: 6, soakHeap: 4 << 10}
)

// soakJudge says which processes grew past their limits over the round-end
// samples, leaving out the first skip rounds (the first apps, caches and
// pages filling once).
func soakJudge(rows []soakRow, skip int) []string {
	var bad []string
	keys, by := soakSeries(rows)
	for _, k := range keys {
		s := by[k]
		if s[0].group != "shell" {
			continue
		}
		lim := soakSvcLimit
		if s[0].name == "phone-shell" {
			lim = soakShellLimit
		}
		s = slices.DeleteFunc(slices.Clone(s), func(r soakRow) bool { return r.round < skip })
		for col, l := range lim {
			if l == 0 {
				continue
			}
			if rate, hours, ok := soakTrend(s, col); ok && rate*hours > l {
				bad = append(bad, fmt.Sprintf("%s: %s grew by %.0f over %d rounds (%.1f h, %+.0f/h; limit %.0f)",
					k, soakColNames[col], rate*hours, len(s), hours, rate, l))
			}
		}
	}
	return bad
}

// soakReport is each process's growth per hour over the samples, leaving
// out the first, and over their second half.
func soakReport(w io.Writer, rows []soakRow) {
	keys, by := soakSeries(rows)
	fmt.Fprintf(w, "%-30s %6s %-11s %12s %12s %12s\n", "process", "n", "column", "first-last", "per hour", "2nd half/h")
	for _, k := range keys {
		s := by[k]
		if len(s) > 1 {
			s = s[1:]
		}
		for col := range soakCols {
			first, last := s[0].v[col], s[len(s)-1].v[col]
			if first < 0 || col == soakFile {
				continue
			}
			whole, _, ok := soakTrend(s, col)
			if !ok {
				continue
			}
			half, _, ok := soakTrend(s[len(s)/2:], col)
			halfS := "-"
			if ok {
				halfS = fmt.Sprintf("%+.0f", half)
			}
			fmt.Fprintf(w, "%-30s %6d %-11s %12s %12s %12s\n", k, len(s), soakColNames[col],
				fmt.Sprintf("%.0f-%.0f", first, last), fmt.Sprintf("%+.0f", whole), halfS)
		}
	}
}

// soakRestarts are the processes of the Shell's group that had more than
// one pid in rows: a service or the renderer that died during the run.
func soakRestarts(rows []soakRow) []string {
	pids := map[string]map[int]bool{}
	for _, r := range rows {
		if r.group != "shell" {
			continue
		}
		if pids[r.name] == nil {
			pids[r.name] = map[int]bool{}
		}
		pids[r.name][r.pid] = true
	}
	var out []string
	for name, p := range pids {
		if len(p) > 1 {
			out = append(out, fmt.Sprintf("%s (%d processes)", name, len(p)))
		}
	}
	slices.Sort(out)
	return out
}

// soakRead reads the rows soakWrite wrote.
func soakRead(path string) ([]soakRow, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var rows []soakRow
	for i, l := range strings.Split(strings.TrimSpace(string(raw)), "\n")[1:] {
		f := strings.Split(l, ",")
		if len(f) != 4+soakCols+1 {
			return nil, fmt.Errorf("%s:%d: %d columns", path, i+2, len(f))
		}
		r := soakRow{group: f[1], name: f[2]}
		r.sec, err = strconv.ParseFloat(f[0], 64)
		if err == nil {
			r.pid, err = strconv.Atoi(f[3])
		}
		if err == nil {
			r.round, err = strconv.Atoi(f[4+soakCols])
		}
		for c := 0; c < soakCols && err == nil; c++ {
			if r.v[c] = -1; f[4+c] != "-" {
				r.v[c], err = strconv.ParseFloat(f[4+c], 64)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %v", path, i+2, err)
		}
		rows = append(rows, r)
	}
	return rows, nil
}

// TestSoakReport is the report and the judgment of a soak run's samples
// again: PHONE_SOAK_REPORT names its samples file.
func TestSoakReport(t *testing.T) {
	path := os.Getenv("PHONE_SOAK_REPORT")
	if path == "" {
		t.Skip("set PHONE_SOAK_REPORT to a soak run's samples (build/soak.csv)")
	}
	soakVerdict(t, path)
}

// soakVerdict reports the growth of the samples in path and its -rounds
// file, writes the report beside them, and fails t on a restart or a leak.
// The samples are read back from the files: kept in this process, they
// would be in the Shell's heap.
func soakVerdict(t *testing.T, path string) {
	minutes, err := soakRead(path)
	if err != nil {
		t.Fatal(err)
	}
	rounds, err := soakRead(strings.TrimSuffix(path, ".csv") + "-rounds.csv")
	if err != nil {
		t.Fatal(err)
	}
	var rep strings.Builder
	fmt.Fprintf(&rep, "samples:\n")
	soakReport(&rep, minutes)
	fmt.Fprintf(&rep, "\nat the end of each round:\n")
	soakReport(&rep, rounds)
	t.Log("growth\n" + rep.String())
	_ = os.WriteFile(strings.TrimSuffix(path, ".csv")+"-report.txt", []byte(rep.String()), 0o644)
	for _, s := range soakRestarts(append(minutes, rounds...)) {
		t.Errorf("restarted during the run: %s", s)
	}
	for _, b := range soakJudge(rounds, 1) {
		t.Errorf("a leak: %s", b)
	}
}

func soakWrite(path string, rows []soakRow) {
	var b strings.Builder
	for _, r := range rows {
		b.WriteString(r.csv() + "\n")
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(b.String())
}

func TestSoak(t *testing.T) {
	d, err := time.ParseDuration(os.Getenv(soakEnv))
	if err != nil {
		t.Skip("soak run: set " + soakEnv + " to a duration (make soak)")
	}
	every := time.Minute
	if e := os.Getenv(soakEveryEnv); e != "" {
		if every, err = time.ParseDuration(e); err != nil || every <= 0 {
			t.Fatalf("%s=%q: not a duration", soakEveryEnv, e)
		}
	}
	script, err := os.ReadFile(soakScript)
	if err != nil {
		t.Fatal(err)
	}
	paint := prebuilt.Paint(t)
	if os.Getenv("PHONE_SOAK_HEAP") != "" {
		runtime.MemProfileRate = 4096
	}
	c, svcs := e2eStack(t)
	out := os.Getenv(soakOutEnv)
	if out == "" {
		out = filepath.Join(t.TempDir(), "soak.csv")
	}
	roundsOut := strings.TrimSuffix(out, ".csv") + "-rounds.csv"
	for _, p := range []string{out, roundsOut} {
		if err := os.WriteFile(p, []byte(soakHeader+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dev, _ := DeviceByID("bar-t9")
	w, err := WatchRenderer(c, dev, paint, "", "--headless")
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{C: c, GUI: w.G, Watch: w}
	t.Cleanup(func() {
		if r.GUI != nil {
			r.GUI.Close()
		}
	})
	run := c.cfg.RunDir
	start := time.Now()
	since := func() float64 { return time.Since(start).Seconds() }
	var round int
	var current atomic.Int64
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			soakWrite(out, soakSampleNow(since(), int(current.Load()), run, svcs))
			select {
			case <-tick.C:
			case <-stop:
				return
			}
		}
	}()
	failed := 0
	for round = 0; time.Since(start) < d || round <= soakMinSamples; round++ {
		current.Store(int64(round))
		var log strings.Builder
		r.Out = &log
		ok := r.Run(string(script))
		if !ok {
			failed++
			t.Errorf("round %d failed:\n%s", round, log.String())
			// The round stopped at the failing step, before its last case,
			// which stops the apps it opened; without it the next round
			// finds them as this one left them.
			r.Out = io.Discard
			r.Run(soakLastCase(string(script)))
		}
		r.pump(time.Second)
		runtime.GC()
		if dir := os.Getenv("PHONE_SOAK_HEAP"); dir != "" && round%10 == 2 {
			if f, err := os.Create(filepath.Join(dir, fmt.Sprintf("heap-%03d.pb.gz", round))); err == nil {
				_ = pprof.Lookup("heap").WriteTo(f, 0)
				f.Close()
			}
			// Writing the profile allocates and can start a collection
			// that counts the profile as live.
			runtime.GC()
		}
		soakWrite(roundsOut, soakSampleNow(since(), round, run, svcs))
		if failed >= 3 {
			t.Fatal("three rounds failed; stopping")
		}
	}
	close(stop)
	<-stopped
	t.Logf("%d rounds in %v (%d failed); samples every %v in %s and at the end of each round in %s",
		round, time.Since(start).Round(time.Second), failed, every, out, roundsOut)
	soakVerdict(t, out)
}

// soakLastCase is the last case of a soak script: the one that stops the
// round's apps and goes back to the idle screen.
func soakLastCase(script string) string {
	i := strings.LastIndex(script, "\n== ")
	if i < 0 {
		return ""
	}
	return script[i+1:]
}

// soakRows makes round-end rows of one process from values of col, one
// round a minute.
func soakRows(name string, col int, vals []float64) []soakRow {
	var rows []soakRow
	for i, v := range vals {
		var r soakRow
		r.sec, r.group, r.name, r.pid, r.round = float64(60*i), "shell", name, 100, i
		for c := range r.v {
			r.v[c] = 10
		}
		r.v[col] = v
		rows = append(rows, r)
	}
	return rows
}

func TestTheilSen(t *testing.T) {
	xs := []float64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	line := make([]float64, len(xs))
	for i, x := range xs {
		line[i] = 3*x + 7
	}
	if got := theilSen(xs, line); got != 3 {
		t.Errorf("a line of slope 3: %v", got)
	}
	line[4] = 1000
	if got := theilSen(xs, line); got != 3 {
		t.Errorf("one outlier moved the slope: %v", got)
	}
	if got := theilSen([]float64{1}, []float64{5}); got != 0 {
		t.Errorf("one sample: %v", got)
	}
}

// The judgment: steady growth of each kind fails, whatever the first
// rounds did; a sawtooth, one high sample, a flat run and a service
// restarted (a new series) pass.
func TestSoakJudge(t *testing.T) {
	ramp := func(n int, from, step float64) []float64 {
		v := make([]float64, n)
		for i := range v {
			v[i] = from + step*float64(i)
		}
		return v
	}
	saw := func(n int, base, amp float64) []float64 {
		v := make([]float64, n)
		for i := range v {
			v[i] = base + amp*float64(i%4)
		}
		return v
	}
	cases := []struct {
		name string
		rows []soakRow
		leak bool
	}{
		{"shell flat", soakRows("phone-shell", soakFDs, ramp(30, 60, 0)), false},
		{"shell fds a sawtooth", soakRows("phone-shell", soakFDs, saw(30, 60, 30)), false},
		{"shell goroutines one high sample", soakRows("phone-shell", soakGoroutines, append(ramp(29, 50, 0), 500)), false},
		{"shell fds one a round", soakRows("phone-shell", soakFDs, ramp(8, 60, 1)), true},
		{"shell goroutines two a round", soakRows("phone-shell", soakGoroutines, ramp(7, 50, 2)), true},
		{"shell heap 1 MB a round", soakRows("phone-shell", soakHeap, ramp(8, 15<<10, 1<<10)), true},
		{"shell rss 3 MB a round", soakRows("phone-shell", soakRSS, ramp(8, 50<<10, 3<<10)), true},
		{"service fds one a round", soakRows("phone-smsd", soakFDs, ramp(8, 9, 1)), true},
		{"service goroutines one a round", soakRows("phone-pushd", soakGoroutines, ramp(10, 11, 1)), true},
		{"service threads", soakRows("phone-mediad", soakThreads, ramp(30, 10, 0.2)), true},
		{"service rss 2 MB a round", soakRows("phone-mediad", soakRSS, ramp(8, 30<<10, 2<<10)), true},
		{"service heap 1 MB a round", soakRows("phone-keystored", soakHeap, ramp(8, 2<<10, 1<<10)), true},
		{"service heap swinging", soakRows("phone-mediad", soakHeap, saw(30, 3<<10, 1600)), false},
		{"renderer rss 2 MB a round", soakRows("phone-paint", soakRSS, ramp(8, 40<<10, 2<<10)), true},
		{"growth in the skipped round only", soakRows("phone-shell", soakFDs, append([]float64{20}, ramp(29, 60, 0)...)), false},
		{"too few rounds", soakRows("phone-shell", soakFDs, ramp(5, 60, 5)), false},
	}
	restarted := append(soakRows("phone-smsd", soakFDs, ramp(10, 9, 0)), soakRows("phone-smsd", soakFDs, ramp(10, 30, 0))...)
	for i := range restarted[10:] {
		restarted[10+i].pid = 101
	}
	cases = append(cases, struct {
		name string
		rows []soakRow
		leak bool
	}{"service restarted", restarted, false})
	server := soakRows("phone-chatsrv", soakRSS, ramp(30, 10<<10, 1<<10))
	for i := range server {
		server[i].group = "server"
	}
	cases = append(cases, struct {
		name string
		rows []soakRow
		leak bool
	}{"a server is not judged", server, false})
	for _, tc := range cases {
		bad := soakJudge(tc.rows, 1)
		if (len(bad) > 0) != tc.leak {
			t.Errorf("%s: leak %v, want %v: %v", tc.name, len(bad) > 0, tc.leak, bad)
		}
	}
	if got := soakRestarts(restarted); len(got) != 1 || !strings.HasPrefix(got[0], "phone-smsd") {
		t.Errorf("restarts: %v", got)
	}
}

// The judgment on a measured five-minute run (make soak-short, eight
// rounds, testdata/soak-host-5m-rounds.csv): the run passes, and a steady
// leak laid over it fails that process's column and nothing else.
func TestSoakJudgeOnAMeasuredRun(t *testing.T) {
	rows, err := soakRead(filepath.Join("testdata", "soak-host-5m-rounds.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if bad := soakJudge(rows, 1); len(bad) > 0 {
		t.Errorf("the measured run: %v", bad)
	}
	leaks := []struct {
		name     string
		col      int
		perRound float64
	}{
		{"phone-shell", soakFDs, 1},
		{"phone-shell", soakGoroutines, 2},
		{"phone-shell", soakThreads, 1},
		{"phone-shell", soakHeap, 1 << 10},
		{"phone-shell", soakRSS, 3 << 10},
		{"phone-paint", soakRSS, 2 << 10},
		{"phone-paint", soakFDs, 1},
		{"phone-smsd", soakFDs, 1},
		{"phone-pushd", soakGoroutines, 1},
		{"phone-mediad", soakThreads, 1},
		{"phone-mediad", soakRSS, 2 << 10},
		{"phone-keystored", soakHeap, 1 << 10},
		{"phone-telephonyd", soakFDs, 1},
	}
	for _, l := range leaks {
		over := slices.Clone(rows)
		for i := range over {
			if over[i].name == l.name {
				over[i].v[l.col] += l.perRound * float64(over[i].round)
			}
		}
		bad := soakJudge(over, 1)
		if len(bad) != 1 || !strings.Contains(bad[0], " "+l.name+" ") || !strings.Contains(bad[0], " "+soakColNames[l.col]+" ") {
			t.Errorf("%s %s %+v a round: %v", l.name, soakColNames[l.col], l.perRound, bad)
		}
	}
}

// After a failed round TestSoak runs the script's last case alone, from
// wherever the failure left the phone: it only stops apps and goes back to
// the idle screen, and it stops every app the round is seen in.
func TestSoakLastCase(t *testing.T) {
	raw, err := os.ReadFile(soakScript)
	if err != nil {
		t.Fatal(err)
	}
	script := string(raw)
	last := soakLastCase(script)
	lines := strings.Split(strings.TrimSpace(last), "\n")
	if !strings.HasPrefix(lines[0], "== ") || lines[len(lines)-1] != "at sys.idle" {
		t.Fatalf("last case:\n%s", last)
	}
	stopped := map[string]bool{}
	for _, l := range lines[1:] {
		cmd, arg, _ := strings.Cut(l, " ")
		switch {
		case cmd == "appstop" || cmd == "appclear":
			stopped[arg] = true
		case strings.HasPrefix(l, "#"):
		case l != "key f4" && l != "at sys.idle":
			t.Errorf("last case: %q", l)
		}
	}
	for _, l := range strings.Split(script, "\n") {
		if app, _, ok := strings.Cut(strings.TrimPrefix(l, "at "), "/"); ok && strings.HasPrefix(l, "at ") && !stopped[app] {
			t.Errorf("%s is opened (%q) and not stopped in the last case", app, l)
		}
	}
	if soakLastCase("key f4\n") != "" {
		t.Error("a script without cases has a last case")
	}
}

// A row is written as soak-boot.sh's columns and two more, unknown values
// as "-".
func TestSoakRowCSV(t *testing.T) {
	r := soakRow{sec: 61.4, group: "shell", name: "phone-smsd", pid: 42, round: 3, v: [soakCols]float64{20480, 11, 9, 12, 8000, 12000, -1}}
	if got, want := r.csv(), "61,shell,phone-smsd,42,20480,11,9,12,8000,12000,-,3"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if n := len(strings.Split(soakHeader, ",")); n != 4+soakCols+1 {
		t.Errorf("header has %d columns", n)
	}
	path := filepath.Join(t.TempDir(), "s.csv")
	if err := os.WriteFile(path, []byte(soakHeader+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	soakWrite(path, []soakRow{r, r})
	back, err := soakRead(path)
	if err != nil || len(back) != 2 || back[1] != (soakRow{sec: 61, group: r.group, name: r.name, pid: r.pid, round: r.round, v: r.v}) {
		t.Errorf("read back %v, %v", back, err)
	}
	if math.IsNaN(liveHeapKB()) || liveHeapKB() <= 0 {
		t.Errorf("live heap %v", liveHeapKB())
	}
	v, ok := procSample("self")
	if !ok || v[soakRSS] <= 0 || v[soakFDs] <= 0 || v[soakThreads] <= 0 || v[soakGoroutines] != -1 {
		t.Errorf("own sample %v %v", v, ok)
	}
}
