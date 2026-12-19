package factorytest

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/kario-os/kario/factory"
	"github.com/kario-os/kario/sdwatch"
	"github.com/kario-os/kario/sdwatch/sdwatchtest"
)

func TestMain(m *testing.M) {
	sdwatchtest.AsMain(Main)
	os.Exit(m.Run())
}

// refSKU is a phone whose plan asks alsaucm for the card's verbs and
// telephonyd for the modem.
const refSKU = "../../factory/testdata/ref-t9-qcm6490-4g.json"

func fakeUnit(t *testing.T) (*factory.Fake, factory.SKU) {
	t.Helper()
	sku, err := factory.LoadSKU(refSKU)
	if err != nil {
		t.Fatal(err)
	}
	f, err := factory.NewFake(filepath.Join(shortDir(t), "unit"), sku, factory.FakeOptions{Keystore: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	return f, sku
}

// A check held up (an alsaucm that does not return: a card whose UCM
// hangs) holds the test's steps up: the pets stop, and systemd ends
// phone-factory-test a minute later, the station's request with it.
func TestAHeldUpCheckStopsThePets(t *testing.T) {
	f, sku := fakeUnit(t)
	run := f.Env.Run
	var stuck atomic.Bool
	in, held := make(chan struct{}), make(chan struct{})
	f.Env.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if stuck.Swap(false) {
			in <- struct{}{}
			<-held
		}
		return run(ctx, name, args...)
	}
	srv := factory.NewServer(f.Env, sku, "")
	done := make(chan *factory.Report, 1)
	sdwatchtest.HeldUp(t, srv.Probe, func() {
		stuck.Store(true)
		go func() { done <- srv.Run(context.Background(), factory.ModeAuto, 0) }()
		<-in
	}, func() { close(held) })
	if c, _ := (<-done).Result("audio.ucm"); c.Result != factory.Pass {
		t.Errorf("audio.ucm once alsaucm returned: %+v", c)
	}
}

// The wait for the modem (up to 90 s on the phone, longer than the
// watchdog's minute) passes a step at each try of telephonyd: the pets go
// on while a phone without a modem is tested.
func TestAWaitForTheModemPets(t *testing.T) {
	f, sku := fakeUnit(t)
	f.SetTelephony("", "")
	// A wait that passed no step would leave no pet for all of it; the gap
	// allowed is half of it, room for a busy machine's pauses.
	f.Env.ModemWait = 200 * sdwatchtest.Beat
	srv := factory.NewServer(f.Env, sku, "")
	pets := sdwatchtest.Systemd(t)
	stop := sdwatch.Watch(srv.Probe)
	defer stop()
	done := make(chan *factory.Report, 1)
	go func() { done <- srv.Run(context.Background(), factory.ModeAuto, 0) }()
	for {
		select {
		case rep := <-done:
			if c, _ := rep.Result("modem"); c.Result != factory.Fail || c.DurationMS < f.Env.ModemWait.Milliseconds() {
				t.Errorf("modem after a wait of %s: %+v", f.Env.ModemWait, c)
			}
			return
		default:
		}
		if !pets.Next(t, f.Env.ModemWait/2) {
			t.Fatalf("no pet for %s while the test waited for the modem", f.Env.ModemWait/2)
		}
	}
}

func TestMainPetsSystemdsWatchdog(t *testing.T) {
	dir := shortDir(t)
	sdwatchtest.MainPets(t, "--serve", "--fake", filepath.Join(dir, "unit"), "--run-dir", dir, "--sku", qemuSKU, "--listen", "")
}
