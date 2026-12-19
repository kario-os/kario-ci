package mediad

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/ui"
)

// decoderEnv makes the test binary an ffmpeg (TestStandInDecoder) that
// copies what it reads of its input into a file of its own, notes its
// arguments, and writes a picture of the size its scale filter says for
// every pictureBytes it reads: pictures come only as the video's bytes do.
const decoderEnv = "MEDIAD_TEST_DECODER"

const pictureBytes = 16 << 10

func TestStandInDecoder(t *testing.T) {
	dir := os.Getenv(decoderEnv)
	if dir == "" {
		t.Skip("the stand-in ffmpeg of the app video tests")
	}
	args := flag.Args()
	run := filepath.Join(dir, strconv.Itoa(os.Getpid()))
	_ = os.WriteFile(run+".args", []byte(strings.Join(args, "\n")), 0o600)
	w, h := 16, 16
	for i, a := range args {
		if a == "-vf" && i+1 < len(args) {
			k := strings.LastIndex(args[i+1], "scale=")
			fmt.Sscanf(args[i+1][k:], "scale=%d:%d", &w, &h)
		}
	}
	out, err := os.Create(run + ".data")
	if err != nil {
		os.Exit(2)
	}
	runs, _ := os.OpenFile(filepath.Join(dir, "runs"), os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
	fmt.Fprintln(runs, os.Getpid())
	runs.Close()
	in := os.NewFile(3, "input")
	pic := make([]byte, w*h*3)
	buf := make([]byte, 4096)
	read := 0
	for {
		n, err := in.Read(buf)
		out.Write(buf[:n])
		for k := read / pictureBytes; k < (read+n)/pictureBytes; k++ {
			if _, err := os.Stdout.Write(pic); err != nil {
				os.Exit(0)
			}
		}
		read += n
		if err != nil {
			os.Exit(0)
		}
	}
}

// ownTest is a player of an app's own video fed by a stand-in app: it
// writes the video into its file part by part and says what has arrived.
type ownTest struct {
	t      *testing.T
	s      *server
	data   []byte
	file   *os.File // the app's file
	dir    string   // the stand-in decoder's runs
	have   [][2]int64
	id     string
	p      *player
	frame  *media.Frame
	opened playerState
}

// standInDecoder puts the stand-in ffmpeg first on PATH and returns where
// its runs are noted.
func standInDecoder(t *testing.T) string {
	t.Helper()
	bin, dir := t.TempDir(), t.TempDir()
	script := "#!/bin/sh\nexec '" + os.Args[0] + "' '-test.run=^TestStandInDecoder$' -test.count=1 -- \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "ffmpeg"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(decoderEnv, dir)
	return dir
}

// newOwnTest opens a player of data whose ranges have arrived.
func newOwnTest(t *testing.T, data []byte, ranges ...[2]int64) *ownTest {
	t.Helper()
	ot := &ownTest{t: t, data: data, dir: standInDecoder(t), s: &server{started: time.Now(), streams: map[string]media.Source{}, players: map[string]*player{}}}
	st, err := ot.open(ranges...)
	if err != nil {
		t.Fatal(err)
	}
	ot.opened, ot.id, ot.p = st, st.ID, ot.s.players[st.ID]
	ot.frame = media.NewFrame(st.W, st.H)
	t.Cleanup(func() {
		args, _ := json.Marshal(playerArgs{Player: ot.id})
		_, _ = ot.s.handlePlayer("player.close", args, nil)
	})
	return ot
}

// open writes the ranges into a new file of the app's and asks mediad to
// play it.
func (ot *ownTest) open(ranges ...[2]int64) (playerState, error) {
	ot.t.Helper()
	path := filepath.Join(ot.t.TempDir(), "video")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		ot.t.Fatal(err)
	}
	ot.t.Cleanup(func() { f.Close() })
	ot.file, ot.have = f, nil
	for _, r := range ranges {
		ot.write(r)
	}
	sent, err := os.Open(path)
	if err != nil {
		ot.t.Fatal(err)
	}
	args, _ := json.Marshal(playerArgs{App: "com.example.videofeed", Title: "own", MaxW: 16, MaxH: 16, Size: int64(len(ot.data)), Ranges: ot.have})
	res, err := ot.s.handlePlayer("player.open", args, []*os.File{sent})
	if err != nil {
		return playerState{}, err
	}
	return res.(playerState), nil
}

func (ot *ownTest) write(r [2]int64) {
	if _, err := ot.file.WriteAt(ot.data[r[0]:r[1]], r[0]); err != nil {
		ot.t.Fatal(err)
	}
	ot.have = append(ot.have, r)
}

func (ot *ownTest) control(op string, at float64) playerState {
	ot.t.Helper()
	args, _ := json.Marshal(playerArgs{Player: ot.id, Op: op, At: at, Ranges: ot.have})
	res, err := ot.s.handlePlayer("player.control", args, nil)
	if err != nil {
		ot.t.Fatalf("%s: %v", op, err)
	}
	return res.(playerState)
}

// arrive: the app wrote bytes [from, to) and says so.
func (ot *ownTest) arrive(from, to int64) {
	ot.t.Helper()
	ot.write([2]int64{from, to})
	ot.control(ui.OpRanges, 0)
}

// waitNeed waits (player.wait) until the player needs byte want.
func (ot *ownTest) waitNeed(want int64) playerState {
	ot.t.Helper()
	var seen int64
	deadline := time.Now().Add(10 * time.Second)
	for {
		args, _ := json.Marshal(playerArgs{Player: ot.id, Seen: seen})
		res, err := within(ot.t, time.Until(deadline)+time.Second, ot.s, "player.wait", args, nil)
		if err != nil {
			ot.t.Fatalf("wait: %v", err)
		}
		st := res.(playerState)
		if st.Need != nil && *st.Need == want {
			return st
		}
		if time.Now().After(deadline) {
			ot.t.Fatalf("the player does not need byte %d: %+v", want, st)
		}
		seen = st.Version
	}
}

// show draws the player's pictures as the screen does until done says so.
func (ot *ownTest) show(what string, done func(playerState) bool) playerState {
	ot.t.Helper()
	var st playerState
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		ot.s.streams[ot.id](0, ot.frame)
		ot.p.mu.Lock()
		st = ot.p.stateLocked()
		ot.p.mu.Unlock()
		if done(st) {
			return st
		}
	}
	ot.t.Fatalf("%s: the player is %+v", what, st)
	return st
}

// lastRun is what the last decoder started read and its arguments.
func (ot *ownTest) lastRun() ([]byte, []string) {
	raw, _ := os.ReadFile(filepath.Join(ot.dir, "runs"))
	pids := strings.Fields(string(raw))
	if len(pids) == 0 {
		return nil, nil
	}
	run := filepath.Join(ot.dir, pids[len(pids)-1])
	data, _ := os.ReadFile(run + ".data")
	args, _ := os.ReadFile(run + ".args")
	return data, strings.Split(string(args), "\n")
}

// fed waits until the last decoder has read want.
func (ot *ownTest) fed(want []byte) []string {
	ot.t.Helper()
	var got []byte
	var args []string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if got, args = ot.lastRun(); bytes.Equal(got, want) {
			return args
		}
	}
	at := 0
	for at < min(len(got), len(want)) && got[at] == want[at] {
		at++
	}
	ot.t.Fatalf("the decoder read %d bytes, want %d; they differ from byte %d", len(got), len(want), at)
	return nil
}

func sampleWebM(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(sampleVideo(t))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// The sample video's layout (examples/videos, tools/samples.py): its
// header ends where the first cluster starts, its Cues are at its end and
// name a cluster at 5.16 s and one at 10.28 s.
const (
	sampleHeaderEnd = 1111
	sampleCues      = 306967
	sampleAt5       = 111375
	sampleAt10      = 205370
)

func TestWebMLayout(t *testing.T) {
	data := sampleWebM(t)
	whole := func(off, n int64) ([]byte, error) { return data[off : off+n], nil }
	l, err := parseLayout(whole, int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if !l.webm || l.info.W != 480 || l.info.H != 270 || !l.info.Sound || l.info.Dur < 14.9 || l.headerEnd != sampleHeaderEnd || l.cuesAt != sampleCues {
		t.Fatalf("layout %+v", l)
	}
	if err := l.loadCues(whole, int64(len(data))); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		t    float64
		want int64
	}{{0, sampleHeaderEnd}, {5, sampleHeaderEnd}, {6, sampleAt5}, {12, sampleAt10}} {
		if got := l.webmFrom(c.t); got != c.want {
			t.Errorf("a seek to %v s starts at byte %d, want %d", c.t, got, c.want)
		}
	}
	part := func(off, n int64) ([]byte, error) {
		if off+n > 4000 {
			return nil, notHere{off: max(off, 4000), end: off + n}
		}
		return data[off : off+n], nil
	}
	l, err = parseLayout(part, int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var nh notHere
	if err := l.loadCues(part, int64(len(data))); !errors.As(err, &nh) || nh.off != sampleCues {
		t.Fatalf("the Cues not arrived: %v", err)
	}
}

// mp4File is an MP4 of n samples a track, ten a second: a picture track
// (a sync sample each second, its first one sync) and a sound track, each
// sample a chunk of its own, sound then picture; moovFirst puts the index
// before the media. It returns where each picture and sound sample is.
func mp4File(n int, moovFirst bool) (file []byte, pics, sounds []int64) {
	be := binary.BigEndian
	box := func(typ string, parts ...[]byte) []byte {
		b := be.AppendUint32(nil, 0)
		b = append(b, typ...)
		for _, p := range parts {
			b = append(b, p...)
		}
		be.PutUint32(b, uint32(len(b)))
		return b
	}
	words := func(ws ...int) []byte {
		var b []byte
		for _, w := range ws {
			b = be.AppendUint32(b, uint32(w))
		}
		return b
	}
	picSize := func(i int) int {
		if i%10 == 0 {
			return 3000
		}
		return 1000
	}
	const soundSize = 100
	moov := func(pics, sounds []int64) []byte {
		trak := func(kind string, entry []byte, extra []byte, offs []int64, sizes []byte) []byte {
			chunks := words(0, len(offs))
			for _, o := range offs {
				chunks = be.AppendUint32(chunks, uint32(o))
			}
			return box("trak", box("tkhd", make([]byte, 84)),
				box("mdia", box("mdhd", words(0, 0, 0, 1000, n*100, 0)),
					box("hdlr", words(0, 0), []byte(kind), make([]byte, 13)),
					box("minf", box("stbl", box("stsd", words(0, 1), entry),
						box("stts", words(0, 1, n, 100)), extra,
						box("stsc", words(0, 1, 1, 1, 1)), box("stsz", sizes), box("stco", chunks)))))
		}
		visual := append(make([]byte, 24), 0x01, 0xE0, 0x01, 0x0E) // 480 x 270
		visual = append(visual, make([]byte, 50)...)
		sync := words(0, (n+9)/10)
		for i := 0; i < n; i += 10 {
			sync = be.AppendUint32(sync, uint32(i+1))
		}
		sizes := words(0, 0, n)
		for i := 0; i < n; i++ {
			sizes = be.AppendUint32(sizes, uint32(picSize(i)))
		}
		return box("moov", box("mvhd", words(0, 0, 0, 1000, n*100), make([]byte, 80)),
			trak("vide", box("vp09", visual), box("stss", sync), pics, sizes),
			trak("soun", box("Opus", make([]byte, 28)), nil, sounds, words(0, soundSize, n)))
	}
	ftyp := box("ftyp", []byte("isom"), words(0x200), []byte("isom"))
	layout := func(mdatAt int64) ([]byte, []int64, []int64) {
		var media []byte
		var ps, ss []int64
		at := mdatAt + 8
		for i := 0; i < n; i++ {
			ss = append(ss, at+int64(len(media)))
			media = append(media, bytes.Repeat([]byte{byte(2 * i)}, soundSize)...)
			ps = append(ps, at+int64(len(media)))
			media = append(media, bytes.Repeat([]byte{byte(2*i + 1)}, picSize(i))...)
		}
		return box("mdat", media), ps, ss
	}
	if moovFirst {
		size := int64(len(ftyp) + len(moov(make([]int64, n), make([]int64, n))))
		mdat, ps, ss := layout(size)
		return slices.Concat(ftyp, moov(ps, ss), mdat), ps, ss
	}
	mdat, ps, ss := layout(int64(len(ftyp)))
	return slices.Concat(ftyp, mdat, moov(ps, ss)), ps, ss
}

func TestMP4Layout(t *testing.T) {
	data, pics, sounds := mp4File(60, true)
	whole := func(off, n int64) ([]byte, error) { return data[off : off+n], nil }
	l, err := parseLayout(whole, int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if l.webm || l.moovLast || l.info.W != 480 || l.info.H != 270 || !l.info.Sound || l.info.Dur != 6 || l.headerEnd != sounds[0] || l.first != pics[0]+3000 {
		t.Fatalf("layout %+v, want the media from %d, the first picture to %d", l, sounds[0], pics[0]+3000)
	}
	// A seek starts at the sync picture at or before it and the sound a
	// quarter of a second before that.
	for _, c := range []struct {
		t    float64
		want int64
	}{{0, sounds[0]}, {0.9, sounds[0]}, {3, sounds[27]}, {3.5, sounds[27]}, {5.95, sounds[47]}} {
		if got := l.mp4From(c.t); got != c.want {
			t.Errorf("a seek to %v s starts at byte %d, want %d", c.t, got, c.want)
		}
	}
	last, _, _ := mp4File(60, false)
	whole = func(off, n int64) ([]byte, error) { return last[off : off+n], nil }
	if l, err = parseLayout(whole, int64(len(last))); err != nil || !l.moovLast {
		t.Fatalf("the moov-last file whole: %+v %v", l, err)
	}
	part := func(off, n int64) ([]byte, error) {
		if off+n > int64(len(last))/2 {
			return nil, notHere{off: max(off, int64(len(last))/2), end: off + n}
		}
		return last[off : off+n], nil
	}
	if _, err := parseLayout(part, int64(len(last))); err != errMoovLast {
		t.Fatalf("the moov-last file half there: %v", err)
	}
}

// A player of an app's own video starts before the end has arrived,
// waits at the first byte that has not, says it buffers and which byte it
// needs, and goes on once that has come, to the end.
func TestOwnVideoStartsBeforeTheEnd(t *testing.T) {
	data := sampleWebM(t)
	part := int64(len(data)) * 2 / 5
	ot := newOwnTest(t, data, [2]int64{0, part})
	if ot.opened.State != ui.PlayPlaying || ot.opened.W != 16 || ot.opened.DurMS < 14900 {
		t.Fatalf("opened %+v", ot.opened)
	}
	ot.show("the first picture", func(playerState) bool { return ot.p.cur != nil })
	// A seek in a pipe, even to 0, has ffmpeg read ahead to the bytes
	// that have not arrived before it shows anything.
	if args := ot.fed(data[:part]); !slices.Contains(args, "pipe:3") || slices.Contains(args, "-ss") {
		t.Fatalf("the decoder of the start: %q", args)
	}
	ot.waitNeed(part)
	st := ot.show("buffering", func(st playerState) bool { return st.State == ui.PlayBuffering })
	if st.Need == nil || *st.Need != part {
		t.Fatalf("buffering without the byte it needs: %+v", st)
	}
	ot.arrive(part, int64(len(data)))
	ot.fed(data)
	st = ot.show("the end", func(st playerState) bool { return st.State == ui.PlayEnded })
	if st.Need != nil {
		t.Fatalf("the ended player needs byte %d", *st.Need)
	}
}

// A hole in what has arrived: the player waits there, though what follows
// is there.
func TestOwnVideoBuffersAtAHole(t *testing.T) {
	data := sampleWebM(t)
	hole, after := int64(60000), int64(140000)
	ot := newOwnTest(t, data, [2]int64{0, hole}, [2]int64{after, int64(len(data))})
	ot.fed(data[:hole])
	ot.waitNeed(hole)
	ot.show("buffering at the hole", func(st playerState) bool { return st.State == ui.PlayBuffering })
	ot.arrive(hole, after)
	ot.fed(data)
	ot.show("playing again", func(st playerState) bool { return st.State == ui.PlayPlaying || st.State == ui.PlayEnded })
}

// A WebM seek past what has arrived asks for the Cues (at the end), then
// for the cluster they name, and the decoder reads the header and that
// cluster on, keeping the file's times and dropping what is before.
func TestOwnVideoSeekAsksForTheOffsetWebM(t *testing.T) {
	data := sampleWebM(t)
	part := int64(len(data)) * 2 / 5
	ot := newOwnTest(t, data, [2]int64{0, part})
	ot.waitNeed(part)
	ot.control(ui.OpSeek, 12)
	ot.waitNeed(sampleCues)
	ot.arrive(sampleCues, int64(len(data)))
	ot.waitNeed(sampleAt10)
	ot.arrive(sampleAt10, sampleCues)
	args := ot.fed(slices.Concat(data[:sampleHeaderEnd], data[sampleAt10:]))
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "-copyts -i pipe:3") || !strings.Contains(joined, "trim=start=12.000,") {
		t.Fatalf("the seek's decoder: %q", joined)
	}
}

// An MP4 seek: the decoder reads the header and the first picture (it
// sets up on it), skips to the sound a quarter of a second before the
// sync picture at or before the position, and reads on from there.
func TestOwnVideoSeekAsksForTheOffsetMP4(t *testing.T) {
	data, pics, sounds := mp4File(60, true)
	first := pics[0] + 3000
	ot := newOwnTest(t, data, [2]int64{0, first})
	ot.waitNeed(first)
	ot.control(ui.OpSeek, 3.5)
	ot.waitNeed(sounds[27])
	ot.arrive(sounds[27], int64(len(data)))
	args := ot.fed(slices.Concat(data[:first], make([]byte, sounds[27]-first), data[sounds[27]:]))
	if joined := strings.Join(args, " "); !strings.Contains(joined, "-ss 3.500 -i pipe:3") {
		t.Fatalf("the seek's decoder: %q", joined)
	}
}

// The app's file stops giving what the app said has arrived: the player
// fails with why, it does not wait for ever or end as if played.
func TestOwnVideoUnreadableFileFails(t *testing.T) {
	data := sampleWebM(t)
	part := int64(len(data)) * 2 / 5
	for _, c := range []struct {
		name, why string
		spoil     func(*ownTest)
	}{
		{"closed", "cannot be read at byte " + strconv.FormatInt(part, 10), func(ot *ownTest) { ot.p.file.Close() }},
		{"short", "ends at byte " + strconv.FormatInt(part, 10), func(ot *ownTest) {}},
	} {
		t.Run(c.name, func(t *testing.T) {
			logged(t)
			ot := newOwnTest(t, data, [2]int64{0, part})
			ot.waitNeed(part)
			c.spoil(ot)
			ot.have = append(ot.have, [2]int64{part, int64(len(data))})
			ot.control(ui.OpRanges, 0)
			st := ot.show("failed", func(st playerState) bool { return st.State == ui.PlayFailed })
			if !strings.Contains(st.Error, c.why) || st.Need != nil {
				t.Fatalf("failed with %+v, want %q", st, c.why)
			}
		})
	}
}

// All of it there: ffmpeg reads the app's file itself, as the library's.
func TestOwnVideoWholePlaysFromTheFile(t *testing.T) {
	data, _, _ := mp4File(30, false)
	ot := newOwnTest(t, data, [2]int64{0, int64(len(data))})
	if args := ot.fed(data); !follows(args, "-fd", "3", "-i", "fd:") {
		t.Fatalf("the decoder of a whole file: %q", args)
	}
}

func TestOwnVideoOpenRefused(t *testing.T) {
	webm := sampleWebM(t)
	last, _, _ := mp4File(60, false)
	ot := &ownTest{t: t, dir: standInDecoder(t), s: &server{started: time.Now(), streams: map[string]media.Source{}, players: map[string]*player{}}}
	for _, c := range []struct {
		name   string
		data   []byte
		ranges [][2]int64
		why    string
	}{
		{"header not arrived", webm, [][2]int64{{0, 500}}, "header has not arrived: open it once bytes 0-"},
		{"moov last", last, [][2]int64{{0, int64(len(last)) / 2}}, errMoovLast.Error()},
		{"range past the end", webm, [][2]int64{{0, int64(len(webm)) + 1}}, "not within the video's"},
		{"not a video", bytes.Repeat([]byte("x"), 4096), [][2]int64{{0, 2048}}, "not an MP4 or WebM video"},
	} {
		ot.data = c.data
		if _, err := ot.open(c.ranges...); err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %v, want %q", c.name, err, c.why)
		}
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	args, _ := json.Marshal(playerArgs{App: "t", Size: 4096, Ranges: [][2]int64{{0, 4096}}})
	if _, err := ot.s.handlePlayer("player.open", args, []*os.File{r}); err == nil || !strings.Contains(err.Error(), "not a file") {
		t.Fatalf("a pipe as the video: %v", err)
	}
	if len(ot.s.players) != 0 {
		t.Fatalf("refused opens left players: %v", ot.s.players)
	}
}

// A WebM played through ffmpeg (skipped without it): the run started
// before the end shows pictures before the rest arrives, and the pictures
// after a seek past what had arrived are those ffmpeg makes of the whole
// file.
func TestOwnVideoWithFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	data := sampleWebM(t)
	part := int64(len(data)) * 2 / 5
	ot := &ownTest{t: t, data: data, s: &server{started: time.Now(), streams: map[string]media.Source{}, players: map[string]*player{}}}
	st, err := ot.open([2]int64{0, part})
	if err != nil {
		t.Fatal(err)
	}
	ot.opened, ot.id, ot.p = st, st.ID, ot.s.players[st.ID]
	ot.frame = media.NewFrame(st.W, st.H)
	defer func() {
		args, _ := json.Marshal(playerArgs{Player: ot.id})
		_, _ = ot.s.handlePlayer("player.close", args, nil)
	}()
	ot.show("the first picture", func(playerState) bool { return ot.p.cur != nil })
	ot.waitNeed(part)
	ot.control(ui.OpSeek, 12)
	ot.waitNeed(sampleCues)
	ot.arrive(sampleCues, int64(len(data)))
	ot.waitNeed(sampleAt10)
	ot.arrive(sampleAt10, sampleCues)
	var got []byte
	var pts float64
	ot.show("a picture from 12 s", func(playerState) bool {
		ot.p.mu.Lock()
		defer ot.p.mu.Unlock()
		if ot.p.cur != nil && ot.p.cur.pts >= 12 {
			got, pts = slices.Clone(ot.p.cur.pix), ot.p.cur.pts
		}
		return got != nil
	})
	ref := filepath.Join(t.TempDir(), "ref.raw")
	cmd := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-copyts", "-i", sampleVideo(t), "-map", "0:v:0",
		"-vf", fmt.Sprintf("trim=start=12,setpts=PTS-STARTPTS,scale=%d:%d", st.W, st.H), "-r", strconv.Itoa(playerFPS),
		"-frames:v", "45", "-f", "rawvideo", "-pix_fmt", "rgb24", ref)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want, _ := os.ReadFile(ref)
	k, size := int((pts-12)*playerFPS+0.5), len(got)
	if (k+1)*size > len(want) || !bytes.Equal(got, want[k*size:(k+1)*size]) {
		t.Fatalf("picture %d after the seek differs from ffmpeg's of the whole file", k)
	}
}
