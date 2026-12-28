// phone-audiod mixes every sound on the phone: system tones from the shell
// (ringtone, ringback, alarm, notification, call audio) and media from apps,
// under one focus policy (see package audio). Music that plays alone goes
// to the sound card at its own format instead (audio/hifi): bit-perfect,
// DoP or native DSD where the card takes it.
//
//	phone-audiod --run-dir DIR [--sink auto|null|alsa[:device]|file:PATH] [--ucm-card CARD ...]
//
// The shell is its only client (socket mode 0600); apps reach it through the
// broker. Production replaces the output with PipeWire and keeps the policy.
// It also runs the speech service the screen reader talks to (audio/tts).
//
// On a phone whose sound card is routed by an ALSA UCM profile the device
// configuration adds the --ucm-* flags: audiod then sets the card up for
// media, and, following telephonyd's calls and the apps' VoIP calls in its
// mixer, for the call on the earpiece or the speaker (audio/ucm).
package audiod

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/hifi"
	"github.com/kario-os/kario/audio/musicfile"
	"github.com/kario-os/kario/audio/opusfile"
	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/audio/ucm"
	"github.com/kario-os/kario/audio/vorbisfile"
	"github.com/kario-os/kario/media/decoder"
	"github.com/kario-os/kario/sdwatch"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

type playArgs struct {
	App      string `json:"app"`
	Name     string `json:"name"`
	Category string `json:"category"`
	Source   string `json:"source"` // tone:<name> | demo:<id> | file:<path>
	// Music: the track (in place of Source), the one after it, where to
	// start and the DSD output setting; Loop plays the track over and
	// over (a ringtone that is a song).
	Track   *hifi.Spec `json:"track,omitempty"`
	Next    *hifi.Spec `json:"next,omitempty"`
	StartMS int64      `json:"start_ms,omitempty"`
	DSD     string     `json:"dsd,omitempty"`
	Loop    bool       `json:"loop,omitempty"`
}

// controlArgs: op is pause | resume | stop, and for music seek (AtMS),
// queue (Next, nil to clear) and options (DSD).
type controlArgs struct {
	ID   string     `json:"id"`
	Op   string     `json:"op"`
	AtMS int64      `json:"at_ms"`
	Next *hifi.Spec `json:"next"`
	DSD  string     `json:"dsd"`
}

func source(spec string) (audio.Source, error) {
	switch {
	case strings.HasPrefix(spec, "tone:"):
		mk, ok := audio.SystemTones[strings.TrimPrefix(spec, "tone:")]
		if !ok {
			return nil, fmt.Errorf("unknown tone %q", spec)
		}
		return mk(), nil
	case strings.HasPrefix(spec, "demo:"):
		t, ok := audio.TrackByID(spec)
		if !ok {
			return nil, fmt.Errorf("unknown track %q", spec)
		}
		return audio.NewSynth(t)
	case strings.HasPrefix(spec, "file:"):
		path := strings.TrimPrefix(spec, "file:")
		switch {
		case strings.EqualFold(filepath.Ext(path), ".mp3"):
			return audio.OpenMP3(path)
		case audio.IsOgg(path):
			if codec, err := audio.OggCodec(path); err != nil {
				return nil, err
			} else if codec == audio.CodecVorbis {
				return vorbisfile.Open(path)
			}
			return opusfile.Open(path)
		}
		return audio.OpenWav(path)
	}
	return nil, errors.New("source must be tone:, demo: or file:")
}

func dsdMode(m string) string {
	switch m {
	case hifi.DSDDoP, hifi.DSDPCM:
		return m
	}
	return hifi.DSDAuto
}

// maxStreams bounds the shared memory audiod hands out, whatever the shell
// allows each app.
const maxStreams = 32

// ringFrames is the size of an app's stream's ring: 2 s.
const ringFrames = audio.Rate * 2

// Main is the program: kario-system runs it by the name it was called by.
func Main() {
	runDir := flag.String("run-dir", "/run/phone", "directory for audiod.sock")
	sinkSpec := flag.String("sink", "auto", "auto | null | alsa[:device] | file:PATH")
	simOutputs := flag.Bool("sim-outputs", false, "take output.sim: a selftest's stand-ins for headsets, USB and Bluetooth devices")
	simMic := flag.Bool("sim-mic", false, "take mic.take: a selftest's recordings of a set length, whatever the time they stay open")
	simSpeech := flag.Bool("sim-speech", false, "take speech.sim: a selftest's stuck or failing speech engine")
	var uc ucmConfig
	uc.flags()
	flag.Parse()
	hifi.Decoders = decoder.Find()
	log.Printf("phone-audiod: decoders: ffmpeg (hi-fi): %s", hifi.Decoders)
	out, err := openSink(*sinkSpec)
	if err != nil {
		log.Fatal(err)
	}
	router, err := uc.router(*runDir)
	if err != nil {
		log.Fatal(err)
	}
	// The modem carries a call's sound when the card has a call set-up,
	// or the audio HAL takes the call to the card. With no card to set up
	// (the emulator's board) the modem is simulated, whose far end audiod
	// plays.
	modemVoice := router != nil && (router.Earpiece.Verb != "" || router.HAL != nil && router.Tool != nil)
	if router != nil {
		if err := router.Start(); err != nil {
			log.Printf("phone-audiod: %v", err)
		}
		switch {
		case router.HAL != nil:
			log.Printf("phone-audiod: calls: through the audio HAL (phone-hal-audio on %s)", uc.halCall)
		case modemVoice:
			log.Printf("phone-audiod: %s", callVolumes(router))
			log.Printf("phone-audiod: %s", callMics(router))
		}
		if modemVoice || router.HAL != nil {
			go followCalls(filepath.Join(*runDir, svc.TelephonydSock), router)
		}
		if b, ok := router.HAL.(ucm.HALBridge); ok {
			go b.Watch(func() { halBack(router, b.Sock) }, 500*time.Millisecond, nil)
		}
	}
	m, rec := newStreams()
	pico, err := findPico(m)
	log.Printf("phone-audiod: %s", speechSays(pico, err, *simSpeech))
	d := &daemon{m: m, out: out, router: router, modemVoice: modemVoice, rec: rec, simMic: *simMic,
		play: newPlayer(m, out, router, rec), speech: newSpeech(pico, *simSpeech)}
	m.OnChange = func(s audio.Stream) {
		if s.State == ui.PlayEnded && s.HeardMS > 0 {
			log.Printf("phone-audiod: stream %s of %s (%s, %q) ended: %d ms of sound read from its ring", s.ID, s.App, s.Category, s.Name, s.HeardMS)
		}
		if d.hub != nil {
			d.hub.Broadcast(map[string]any{"event": svc.AudioEventStream, "stream": s})
		}
	}
	outs := newOutputs(m, out, router)
	outs.sim = *simOutputs
	outs.ucmVerb = func(card string) error { return ucm.Alsaucm{Card: card}.Run([]string{"set", "_verb", "HiFi"}) }
	outs.changed = func(v outputsView) {
		if d.hub != nil {
			d.hub.Broadcast(map[string]any{"event": svc.AudioEventOutputs, "outputs": v})
		}
	}
	d.outs = outs
	d.play.outs = outs
	if _, ok := out.(*alsaSink); ok {
		go outs.watchUSB("/proc/asound")
		go outs.watchBluetooth(func() (*dbus.Conn, error) { return dbus.ConnectSystemBus() })
	}
	go watchJack("/sys/class/input", "/dev/input", outs)
	d.hub, err = wire.ServeHub(filepath.Join(*runDir, svc.AudiodSock), d.handle)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("phone-audiod: sink %s on %s/audiod.sock", out.Name(), *runDir)
	sdwatch.Watch(d.play.probe)
	d.play.run(time.NewTicker(time.Second / 50).C)
}

// newStreams are this run's mixer and recordings. The run's own word ends
// their streams' IDs: phone-audiod.socket outlives the process, so the
// Shell's request about a stream of one that died reaches the next, which
// numbers its streams from 1 again; it is refused there, not taken for
// that one's stream of the same number.
func newStreams() (*audio.Mixer, *recordings) {
	m := audio.NewMixer()
	m.Run = strconv.FormatUint(uint64(rand.Uint32()), 36)
	return m, &recordings{run: m.Run}
}

// daemon is what audiod.sock's requests act on.
type daemon struct {
	m          *audio.Mixer
	out        sink
	router     *ucm.Router
	modemVoice bool
	rec        *recordings
	simMic     bool // takes mic.take (--sim-mic)
	play       *player
	speech     *speech
	hub        *wire.Hub
	outs       *outputs

	logMu  sync.Mutex
	logged map[string]time.Time // music refusals logged in the last minute, by app, ref and reason
}

// As the shell logs its own refusals of audio.play: once a minute for the
// same app, track and reason, at most maxRefusals lines a minute.
const (
	refusalEvery = time.Minute
	maxRefusals  = 32
)

// openRefused logs a track that did not open (hifi.Open's, or a queued one
// when its stream came to it), named by the shell's ref for it: its path
// is the user's names for folders and songs.
func (d *daemon) openRefused(app, ref string, err error) {
	if ref == "" {
		ref = "?"
	}
	why := openRefusal(err)
	key := app + " " + ref + " " + why
	now := time.Now()
	d.logMu.Lock()
	defer d.logMu.Unlock()
	for k, at := range d.logged {
		if now.Sub(at) >= refusalEvery {
			delete(d.logged, k)
		}
	}
	if _, ok := d.logged[key]; ok || len(d.logged) >= maxRefusals {
		return
	}
	if d.logged == nil {
		d.logged = map[string]time.Time{}
	}
	d.logged[key] = now
	log.Printf("phone-audiod: %s: music %s not opened: %s", app, ref, why)
}

// openRefusal is the kind of a hifi.Open error, for the log: the error's
// own text has the file's path or name in it.
func openRefusal(err error) string {
	var errno syscall.Errno
	switch {
	case errors.Is(err, musicfile.ErrUnsupported):
		return musicfile.ErrUnsupported.Error()
	case errors.Is(err, hifi.ErrNoFFmpeg):
		return hifi.ErrNoFFmpeg.Error()
	case errors.Is(err, hifi.ErrNoSynth):
		return hifi.ErrNoSynth.Error()
	case errors.Is(err, decoder.ErrUnconfined):
		return "ffmpeg " + decoder.ErrUnconfined.Error()
	case errors.As(err, &errno):
		return "cannot read the file: " + errno.Error()
	}
	return "the decoder failed"
}

// musicFailed logs a music track that stopped on an error, not at its
// end, through the mixer as straight to the card; the queue goes on to
// the next track when next.
func musicFailed(err error, next bool) {
	if next {
		log.Printf("phone-audiod: music stopped: %s; the next track plays", stopReason(err))
		return
	}
	log.Printf("phone-audiod: music stopped: %s", stopReason(err))
}

// stopReason is a track's error without the path of a file it could not
// read (a cue sheet's next file).
func stopReason(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return "cannot read the file: " + pe.Err.Error()
	}
	return err.Error()
}

func (d *daemon) music(id string) (*hifi.Stream, error) {
	if s, ok := d.m.Source(id).(*hifi.Stream); ok {
		return s, nil
	}
	return nil, fmt.Errorf("stream %s is not music", id)
}

func (d *daemon) handle(method string, params json.RawMessage) (any, error) {
	m, rec := d.m, d.rec
	if d.play != nil {
		defer d.play.poke()
	}
	switch method {
	case svc.AudioPlay:
		var a playArgs
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		var src audio.Source
		var err error
		if a.Track != nil {
			s, err := hifi.Open(*a.Track, hifi.Options{DSD: dsdMode(a.DSD)}, a.StartMS)
			if err != nil {
				d.openRefused(a.App, a.Track.Ref, err)
				return nil, err
			}
			s.OnFail = musicFailed
			s.OnOpenFail = func(next hifi.Spec, err error) { d.openRefused(a.App, next.Ref, err) }
			s.Loop, s.Live = a.Loop, true
			if a.Next != nil {
				s.Queue(a.Next)
			}
			src = s
		} else if d.modemVoice && a.Source == "tone:voice" {
			src = &silence{}
		} else if src, err = source(a.Source); err != nil {
			return nil, err
		}
		return m.Play(a.App, a.Name, a.Category, src)
	case svc.AudioOpen:
		// An app's own stream: a sealed shared ring the caller passes on
		// to the app. "play": the app writes, the mixer plays it in the
		// given category. "record": the microphone writes, the app reads.
		var a struct{ App, Name, Category, Dir string }
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		if rec.count()+len(m.State()) >= maxStreams {
			return nil, fmt.Errorf("audiod: %d streams open", maxStreams)
		}
		f, err := audio.NewRingFile("phone-audio-"+a.App, ringFrames)
		if err != nil {
			return nil, err
		}
		ring, err := audio.MapRing(f)
		if err != nil {
			f.Close()
			return nil, err
		}
		switch a.Dir {
		case svc.AudioDirPlay:
			s, err := m.Play(a.App, a.Name, a.Category, audio.NewRingSource(ring))
			if err != nil {
				ring.Close()
				f.Close()
				return nil, err
			}
			if a.Category == audio.Call {
				d.outs.voipStream(s.ID)
			}
			return wire.Files{Result: s, Files: []*os.File{f}}, nil
		case svc.AudioDirRecord:
			s := rec.start(a.App, a.Name, ring)
			d.hub.Broadcast(map[string]any{"event": svc.AudioEventStream, "stream": s})
			return wire.Files{Result: s, Files: []*os.File{f}}, nil
		}
		ring.Close()
		f.Close()
		return nil, fmt.Errorf("unknown direction %q", a.Dir)
	case svc.AudioControl:
		var a controlArgs
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		switch a.Op {
		case "stop":
			if s, ok := rec.stop(a.ID); ok {
				d.hub.Broadcast(map[string]any{"event": svc.AudioEventStream, "stream": s})
				return s, nil
			}
		case ui.OpSeek, ui.OpQueue, ui.OpOptions:
			s, err := d.music(a.ID)
			if err != nil {
				return nil, err
			}
			switch a.Op {
			case ui.OpSeek:
				if err := s.SeekMS(a.AtMS); err != nil {
					return nil, err
				}
			case ui.OpQueue:
				s.Queue(a.Next)
			case ui.OpOptions:
				s.SetOptions(hifi.Options{DSD: dsdMode(a.DSD)})
			}
			return m.Touch(a.ID)
		}
		return m.Control(a.ID, a.Op)
	case svc.AudioState:
		streams := append(m.State(), rec.streams()...)
		mono, balance := m.Channels()
		st := map[string]any{"streams": streams, "route": m.Route(), "sink": d.out.Name(), "frames": m.Frames, "mono": mono, "balance": balance, "run": m.Run,
			"volumes": m.Volumes()}
		// No sound device: the mixer runs on, its output lost.
		if e := d.play.sink.failure(); e != "" {
			st["sink_error"] = e
		}
		if d.router != nil {
			st["ucm"] = d.router.Setup()
		}
		st["outputs"] = d.outs.View()
		return st, nil
	case svc.AudioOutputs:
		return d.outs.View(), nil
	case svc.AudioOutputPick:
		var a struct{ ID string }
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		if err := d.outs.Pick(a.ID); err != nil {
			return nil, err
		}
		return d.outs.View(), nil
	case svc.AudioOutputSim:
		var a simArgs
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		if err := d.outs.Sim(a); err != nil {
			return nil, err
		}
		return d.outs.View(), nil
	case svc.AudioMicTake:
		if !d.simMic {
			return nil, errors.New("mic.take: audiod runs without --sim-mic")
		}
		var a struct{ MS int }
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		if err := rec.setTake(a.MS); err != nil {
			return nil, err
		}
		return map[string]int{"ms": a.MS}, nil
	case svc.AudioVolume:
		// Media's volume is an output's ("" the speaker's: key), and so
		// is a call's: a cellular call's on the card's call set-up for
		// it, a VoIP call's in the mixer (outputs.voipCall).
		var a struct {
			Category string
			Level    float64
			Output   string
		}
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		switch a.Category {
		case audio.Media:
			d.outs.SetVolume(a.Output, a.Level)
		case audio.Call:
			key := cmp.Or(a.Output, route.Earpiece)
			d.outs.SetCallVolume(key, a.Level)
			if d.router != nil {
				if err := d.router.SetCallVolume(key, a.Level); err != nil {
					log.Printf("phone-audiod: %v", err)
				}
			}
		default:
			m.SetVolume(a.Category, a.Level)
		}
		return map[string]bool{"ok": true}, nil
	case svc.AudioRoute:
		var a struct{ Route string }
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		m.SetRoute(a.Route)
		d.outs.SetCallSpeaker(a.Route == ui.RouteSpeaker)
		if d.router != nil {
			if err := d.router.SetRoute(a.Route); err != nil {
				log.Printf("phone-audiod: call routing: %v", err)
				return nil, err
			}
		}
		return map[string]string{"route": a.Route}, nil
	case svc.AudioChannels:
		var a struct {
			Mono    bool
			Balance float64
		}
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		m.SetChannels(a.Mono, a.Balance)
		mono, balance := m.Channels()
		return map[string]any{"mono": mono, "balance": balance}, nil
	case svc.SpeechSay:
		var a struct {
			Text, Lang string
			Interrupt  bool
		}
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		s, err := d.speech.say(a.Text, a.Lang, a.Interrupt)
		if err != nil {
			return nil, err
		}
		return s.State(), nil
	case svc.SpeechStop:
		s, err := d.speech.stop()
		if err != nil {
			return nil, err
		}
		return s.State(), nil
	case svc.SpeechState:
		return d.speech.service().State(), nil
	case svc.SpeechSim:
		var a struct{ Fault, Engine string }
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		s, err := d.speech.sim(a.Fault, a.Engine)
		if err != nil {
			return nil, err
		}
		return s.State(), nil
	}
	return nil, fmt.Errorf("unknown method %q", method)
}

// touchMedia reports the music streams again: their output changed.
func touchMedia(m *audio.Mixer) {
	for _, s := range m.State() {
		if s.Category == audio.Media && s.Format != "" {
			_, _ = m.Touch(s.ID)
		}
	}
}
