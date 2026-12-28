package audiod

import (
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/media/decoder/decodertest"
	"github.com/kario-os/kario/sdwatch"
	"github.com/kario-os/kario/sdwatch/sdwatchtest"
)

func TestMain(m *testing.M) {
	decodertest.Run()
	sdwatchtest.AsMain(Main)
	os.Exit(m.Run())
}

// stuckCard is a card whose next write, once stuck, waits until held is
// closed: a card (or its aplay) that does not take the sound.
type stuckCard struct {
	nullSink
	stuck    atomic.Bool
	in, held chan struct{}
}

func (s *stuckCard) Write([]int16) error {
	if s.stuck.Swap(false) {
		s.in <- struct{}{}
		<-s.held
	}
	return nil
}

// running runs p at a tick a millisecond until the test's end.
func running(t *testing.T, p *player) {
	ticks, done, ended := make(chan time.Time), make(chan struct{}), make(chan struct{})
	go func() { p.run(ticks); close(ended) }()
	go func() {
		defer close(ticks)
		for {
			select {
			case ticks <- time.Now():
			case <-done:
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	t.Cleanup(func() {
		close(done)
		p.poke()
		<-ended
	})
}

// A step held up in the card's write holds the loop up: the pets stop,
// and systemd ends phone-audiod a minute later.
func TestAHeldUpPlayerStopsThePets(t *testing.T) {
	logged(t)
	out := &stuckCard{in: make(chan struct{}), held: make(chan struct{})}
	p := newPlayer(audio.NewMixer(), out, nil, &recordings{})
	running(t, p)
	sdwatchtest.HeldUp(t, p.probe, func() {
		out.stuck.Store(true)
		p.poke()
		<-out.in
	}, func() { close(out.held) })
}

// Standing by (3 s with nothing to play), the player takes no ticks and
// still answers the probes: an idle phone-audiod is not ended.
func TestAStandingByPlayerPets(t *testing.T) {
	logged(t)
	out := &standing{closed: make(chan struct{}, 1)}
	p := newPlayer(audio.NewMixer(), out, nil, &recordings{})
	running(t, p)
	select {
	case <-out.closed:
	case <-time.After(10 * time.Second):
		t.Fatal("the player did not stand by")
	}
	pets := sdwatchtest.Systemd(t)
	stop := sdwatch.Watch(p.probe)
	defer stop()
	for i := range 3 {
		if !pets.Next(t, 10*time.Second) {
			t.Fatalf("standing by, pet %d did not come", i+1)
		}
	}
	if n := out.writes.Load(); n < int64(standbyTicks) {
		t.Fatalf("%d writes before standing by, want %d", n, standbyTicks)
	}
}

func TestMainPetsSystemdsWatchdog(t *testing.T) {
	sdwatchtest.MainPets(t, "--run-dir", t.TempDir(), "--sink", "null")
}
