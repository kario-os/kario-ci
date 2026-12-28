package main

import (
	"encoding/json"
	"io/fs"
	"math/rand"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/sdk/sdktest"
	"github.com/kario-os/kario/statefile/statefiletest"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

func started(p prefs) *game {
	g := newGame(p, rand.New(rand.NewSource(7)))
	g.start()
	g.food = pt{0, 0}
	return g
}

func TestStartAndWalls(t *testing.T) {
	g := started(prefs{})
	if g.Level != defaultLvl || len(g.snake) != startLen || g.snake[0] != (pt{cols / 2, rows / 2}) || g.dir != right {
		t.Fatalf("start: level %d, snake %v, dir %v", g.Level, g.snake, g.dir)
	}
	for i := 0; i < cols/2; i++ {
		if ev := g.step(); ev != moved {
			t.Fatalf("move %d: %v", i, ev)
		}
	}
	if g.snake[0].x != cols-1 || g.step() != died || g.phase != dying {
		t.Fatalf("the wall: head %v, phase %v", g.snake[0], g.phase)
	}
	if g.interval() != blinkEvery {
		t.Fatal("the crash does not blink")
	}
	for range blinks {
		g.step()
	}
	if g.phase != over || g.step() != nothing {
		t.Fatalf("after blinking: %v", g.phase)
	}
}

func TestWrapAround(t *testing.T) {
	g := started(prefs{Wrap: true})
	for range cols/2 + 1 {
		if g.step() != moved {
			t.Fatal("crashed into a wrap-around edge")
		}
	}
	if g.snake[0] != (pt{0, rows / 2}) {
		t.Fatalf("head %v", g.snake[0])
	}
	g.turn(up)
	for range rows/2 + 1 {
		g.step()
	}
	if g.snake[0] != (pt{0, rows - 1}) || g.phase != playing {
		t.Fatalf("head %v, %v", g.snake[0], g.phase)
	}
}

func TestNoReverseAndQueuedTurns(t *testing.T) {
	g := started(prefs{})
	g.turn(left)
	g.turn(right)
	g.step()
	if g.dir != right || g.snake[0] != (pt{cols/2 + 1, rows / 2}) {
		t.Fatalf("reversed: dir %v head %v", g.dir, g.snake[0])
	}
	g.turn(up)
	g.turn(left)
	g.turn(down)
	if len(g.queued) != 2 {
		t.Fatalf("queued %v", g.queued)
	}
	g.step()
	g.step()
	if g.dir != left || g.snake[0] != (pt{cols / 2, rows/2 - 1}) {
		t.Fatalf("corner: dir %v head %v", g.dir, g.snake[0])
	}
	g.turn(right)
	g.step()
	if g.dir != left {
		t.Fatal("reversed after a corner")
	}
}

func TestEatingAndBug(t *testing.T) {
	g := started(prefs{Level: 4})
	for i := 1; i <= bugEvery; i++ {
		g.food = g.snake[0].add(g.dir)
		n := len(g.snake)
		if ev := g.step(); ev != ateFood {
			t.Fatalf("food %d: %v", i, ev)
		}
		if len(g.snake) != n+1 || g.score != 4*i || contains(g.snake, g.food) {
			t.Fatalf("food %d: length %d, score %d, food %v on %v", i, len(g.snake), g.score, g.food, g.snake)
		}
	}
	if g.bugLeft != bugSteps || contains(g.snake, g.bug) || contains(g.snake, g.bug.add(right)) || g.bug.x >= cols-1 || g.bug == g.food {
		t.Fatalf("bug %v for %d, snake %v", g.bug, g.bugLeft, g.snake)
	}
	// The bug's right half just ahead of the head.
	g.bug, g.food = g.snake[0], pt{0, 0}
	if g.step() != ateBug {
		t.Fatalf("bug not eaten at %v (head %v)", g.bug, g.snake[0])
	}
	if want := 4*bugEvery + 4*(5+bugSteps/2); g.score != want || g.bugLeft != 0 {
		t.Fatalf("score %d, want %d", g.score, want)
	}
	g = started(prefs{Wrap: true})
	g.bug, g.bugLeft = pt{0, rows - 1}, bugSteps
	for range bugSteps {
		g.step()
	}
	if g.bugLeft != 0 {
		t.Fatalf("the bug stays %d more", g.bugLeft)
	}
}

func TestSelfAndTail(t *testing.T) {
	g := started(prefs{})
	g.snake = []pt{{5, 5}, {6, 5}, {6, 6}, {5, 6}}
	g.dir = left
	g.turn(down)
	if g.step() != moved {
		t.Fatal("moving into the cell the tail leaves is a crash")
	}
	g = started(prefs{})
	g.snake = []pt{{5, 5}, {6, 5}, {6, 6}, {5, 6}, {4, 6}}
	g.dir = left
	g.turn(down)
	if g.step() != died {
		t.Fatal("ran into itself")
	}
}

func TestTopScoreAndPrefs(t *testing.T) {
	g := started(prefs{Top: 3, Level: 2})
	g.score = 10
	g.end()
	if g.Top != 10 || !g.newTop || g.phase != over {
		t.Fatalf("top %d new %v phase %v", g.Top, g.newTop, g.phase)
	}
	path := filepath.Join(t.TempDir(), "snake.json")
	if err := savePrefs(path, g.prefs); err != nil {
		t.Fatal(err)
	}
	if p := loadPrefs(path); p != g.prefs {
		t.Fatalf("loaded %+v, saved %+v", p, g.prefs)
	}
	if p := loadPrefs(filepath.Join(t.TempDir(), "none.json")); newGame(p, nil).Level != defaultLvl {
		t.Fatal("no saved level")
	}
	g = started(prefs{Top: 50})
	g.score = 7
	g.end()
	if g.Top != 50 || g.newTop {
		t.Fatal("a lower score is not the top")
	}
}

func TestLevels(t *testing.T) {
	g := newGame(prefs{Level: 1}, nil)
	slow := g.interval()
	g.setLevel(99)
	if g.Level != levels || g.interval() >= slow || g.interval() < 50*time.Millisecond {
		t.Fatalf("level %d: %v vs %v", g.Level, g.interval(), slow)
	}
	g.setLevel(0)
	if g.Level != 1 {
		t.Fatal("level 0")
	}
	for i := 1; i < levels; i++ {
		if stepMS[i] >= stepMS[i-1] {
			t.Fatalf("level %d is not faster", i+1)
		}
	}
}

// A selftest that compares snapshots seeds the food: it falls where the
// selftest's snake never goes (right along its row for as long as the
// snapshots take, then down into the wall), so every run ends at 0.
func TestSelftestSeed(t *testing.T) {
	env := strconv.Itoa(ui.TestSeed)
	if seed(env) != ui.TestSeed || seed("") == ui.TestSeed {
		t.Fatalf("seed %d, unseeded %d", seed(env), seed(""))
	}
	first := newGame(prefs{}, rand.New(rand.NewSource(seed(env))))
	first.start()
	for k := 0; k <= cols; k++ {
		g := newGame(prefs{Level: 1}, rand.New(rand.NewSource(seed(env))))
		g.start()
		if g.food != first.food {
			t.Fatalf("the food at %v, then at %v", first.food, g.food)
		}
		for range k {
			g.step()
		}
		g.turn(down)
		for g.phase == playing {
			g.step()
		}
		if g.score != 0 {
			t.Fatalf("%d moves right, then down: the snake ate the food at %v (score %d)", k, g.food, g.score)
		}
	}
}

func TestKeys(t *testing.T) {
	s := &snakeApp{g: newGame(prefs{}, rand.New(rand.NewSource(1)))}
	for k, want := range map[string]string{"enter": "start", "5": "start", "up": "faster", "6": "faster", "8": "slower", "left": "slower", "#": "walls", "*": "sound", "0": ""} {
		if got := s.keyAction(k); got != want {
			t.Fatalf("menu: %s is %q, want %q", k, got, want)
		}
	}
	s.g.start()
	if s.keyAction("5") != "pause" || s.keyAction("#") != "" {
		t.Fatal("playing keys")
	}
	s.g.phase = paused
	if s.keyAction("enter") != "resume" || s.keyAction("0") != "end" || s.keyAction("up") != "" {
		t.Fatal("paused keys")
	}
	s.g.die()
	if s.keyAction("5") != "" || len(s.actions()) != 0 {
		t.Fatal("keys while the snake blinks")
	}
	s.g.phase = over
	if s.keyAction("5") != "new" {
		t.Fatal("game over keys")
	}
}

// The screen reader reads the focused board, not the lines under it: the
// board says them, the game over with its score too.
func TestBoardSaysTheHints(t *testing.T) {
	s := &snakeApp{g: newGame(prefs{}, rand.New(rand.NewSource(1)))}
	for _, phase := range []phase{inMenu, over} {
		s.g.phase = phase
		sc := s.screen()
		if got := sc.Body[0].A11yLabel; got == "" || got != strings.Join(s.hints(), " · ") || len(sc.Body) != 1+len(s.hints()) {
			t.Errorf("phase %d: the board says %q, the screen has %d lines", phase, got, len(sc.Body))
		}
	}
}

// diskFull makes the app's writes fail for want of space, as on a full
// disk. writeFile is wrapped once, before any test starts an app.
var diskFull atomic.Bool

func init() {
	write := writeFile
	writeFile = func(p string, data []byte, perm fs.FileMode) error {
		if diskFull.Load() {
			return &fs.PathError{Op: "write", Path: p, Err: syscall.ENOSPC}
		}
		return write(p, data, perm)
	}
}

// A choice the full disk did not let the app keep has the system say so
// (storage.full), after the toast that says the choice: its sentence,
// nothing more once its dialog said it, the app's own sentence where the
// system cannot say. Once there is room the next save writes them all.
// Before, the error went to the log only.
func TestPrefsNotKeptStorageFull(t *testing.T) {
	const said = "Storage full: only 30.0 MB free of 16.00 GB. Free some space in Settings › My device › Storage and try again."
	own := tr.T("The phone's storage is full, so the top score and the settings were not saved. Free some space in Settings › My device › Storage.")
	t.Setenv("PHONE_DATA_DIR", t.TempDir())
	diskFull.Store(true)
	t.Cleanup(func() { diskFull.Store(false) })
	a, conn := sdktest.New(t)
	shell := wire.New(conn)
	t.Cleanup(func() { shell.Close() })
	s := &snakeApp{app: a, ticker: time.NewTicker(time.Hour), g: newGame(prefs{}, rand.New(rand.NewSource(1)))}
	s.ticker.Stop()
	a.OnStart = func(string) { a.Reset(s.screen()) }
	a.OnAction = func(e sdk.ActionEvent) { s.do(e.Action) }
	go a.Run()
	msgs := make(chan ui.Msg, 64)
	go func() {
		defer close(msgs)
		for {
			var m ui.Msg
			if shell.Recv(&m) != nil {
				return
			}
			msgs <- m
		}
	}()
	if err := shell.Send(ui.Msg{T: ui.MsgStart}); err != nil {
		t.Fatal(err)
	}
	for m := range msgs {
		if m.T == ui.MsgReset {
			break
		}
	}
	// press has the app do action; answer answers the storage.full it asks
	// for (nil: it must not ask). The toasts are those before the board
	// shows the change.
	press := func(action string, answer func(ui.Msg)) (toasts []string) {
		t.Helper()
		if err := shell.Send(ui.Msg{T: ui.MsgAction, ScreenID: "board", Action: action}); err != nil {
			t.Fatal(err)
		}
		for {
			select {
			case m := <-msgs:
				switch {
				case m.T == ui.MsgReq && m.Cap == ui.CapStorageFull && answer != nil:
					answer(m)
				case m.T == ui.MsgReq && m.Cap == ui.CapStorageFull:
					t.Fatalf("%s: storage.full asked with room", action)
				case m.T == ui.MsgToast:
					toasts = append(toasts, m.Text)
				case m.T == ui.MsgUpdate:
					return toasts
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("%s: the board did not change (toasts %q)", action, toasts)
			}
		}
	}
	tell := func(res ui.StorageFullRes) func(ui.Msg) {
		return func(m ui.Msg) {
			data, _ := json.Marshal(res)
			_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: data})
		}
	}
	wrap := tr.T("Wrap-around: the snake comes out on the other side")
	if got, want := press("walls", tell(ui.StorageFullRes{Text: said})), []string{wrap, said}; !slices.Equal(got, want) {
		t.Errorf("the system's sentence: toasts %q, want %q", got, want)
	}
	if got, want := press("sound", tell(ui.StorageFullRes{Shown: true, Text: said})), []string{tr.T("Sound off")}; !slices.Equal(got, want) {
		t.Errorf("the dialog shown: toasts %q, want %q", got, want)
	}
	refuse := func(m ui.Msg) {
		_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, Err: `unknown capability "storage.full"`})
	}
	if got, want := press("faster", refuse), []string{own}; !slices.Equal(got, want) {
		t.Errorf("an older system: toasts %q, want %q", got, want)
	}
	diskFull.Store(false)
	press("walls", nil)
	if p := loadPrefs(s.path()); p.Wrap || !p.Mute || p.Level != defaultLvl+1 {
		t.Fatalf("kept %+v", p)
	}
}

// A write that fails midway keeps the top score.
func TestPrefsKeptWhole(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snake.json")
	if err := savePrefs(path, prefs{Top: 42, Level: 3}); err != nil {
		t.Fatal(err)
	}
	statefiletest.FailPast(t, 4, func() {
		if savePrefs(path, prefs{Top: 43, Level: 3}) == nil {
			t.Error("no write failed past the size limit")
		}
	})
	if p := loadPrefs(path); p.Top != 42 {
		t.Fatalf("after a failed write: %+v", p)
	}
}
