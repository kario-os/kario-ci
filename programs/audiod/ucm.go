package audiod

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/audio/ucm"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// ucmConfig turns on routing through the card's ALSA UCM profile: the
// device configuration's flags (the OnePlus 6T's drop-in from
// phone-qcom-audio). Without --ucm-card audiod leaves the card alone;
// --hal-call alone takes cellular calls to the audio HAL with no card to
// set up (the emulator's board, phone-sku's drop-in).
type ucmConfig struct {
	card, verb, device              string
	callVerb, earpiece, earpiecePCM string
	speaker, speakerPCM, mic        string
	// The 3.5 mm jack's devices: in the media verb, in the call verb and
	// the headset's microphone there.
	headphones, headphonesPCM  string
	callHeadphones, headsetMic string
	sku                        string
	// halCall: phone-hal-audio's socket, which takes cellular calls.
	halCall string
}

func (c *ucmConfig) flags() {
	flag.StringVar(&c.card, "ucm-card", "", "sound card whose ALSA UCM profile audiod sets up (hw:0); none when empty")
	flag.StringVar(&c.verb, "ucm-verb", "", "UCM verb for media (HiFi)")
	flag.StringVar(&c.device, "ucm-device", "", "UCM device for media (Speaker)")
	flag.StringVar(&c.callVerb, "ucm-call-verb", "", "UCM verb during a call (Voice Call); calls change nothing when empty")
	flag.StringVar(&c.earpiece, "ucm-earpiece", "", "UCM device of the earpiece during a call")
	flag.StringVar(&c.earpiecePCM, "ucm-earpiece-pcm", "", "PCM the mixer plays to while the call is on the earpiece (the sink's when empty)")
	flag.StringVar(&c.speaker, "ucm-speaker", "", "UCM device of the speaker during a call; calls stay on the earpiece when empty")
	flag.StringVar(&c.speakerPCM, "ucm-speaker-pcm", "", "PCM the mixer plays to while the call is on the speaker (the sink's when empty)")
	flag.StringVar(&c.mic, "ucm-mic", "", "UCM device of the microphone during a call, left out while the call is muted")
	flag.StringVar(&c.headphones, "ucm-headphones", "", "UCM device of the 3.5 mm jack's headphones for media (Headphones); media stays on the speaker when empty")
	flag.StringVar(&c.headphonesPCM, "ucm-headphones-pcm", "", "PCM the mixer plays to while media is on the headphones (the sink's when empty)")
	flag.StringVar(&c.callHeadphones, "ucm-call-headphones", "", "UCM device of the jack's headphones during a call; calls stay off the jack when empty")
	flag.StringVar(&c.headsetMic, "ucm-call-headset-mic", "", "UCM device of a headset's microphone during a call, in place of --ucm-mic")
	flag.StringVar(&c.halCall, "hal-call", "", "socket of phone-hal-audio, which takes cellular calls through the vendor's audio HAL (/run/phone/hal-audio.sock), in place of --ucm-call-verb, or with no --ucm-card at all (the emulator's board); none when empty")
	exe, _ := os.Executable()
	flag.StringVar(&c.sku, "sku", filepath.Join(filepath.Dir(filepath.Dir(exe)), "share", "phone", "sku.json"), "the board's sku.json: the controls its audio.call_controls names go in the log at each cellular call's start and end; its audio.call_mute is at its floor while a call is muted, in place of leaving --ucm-mic out")
}

func (c *ucmConfig) router(runDir string) (*ucm.Router, error) {
	if c.halCall != "" && c.callVerb != "" {
		return nil, errors.New("--hal-call takes calls to the audio HAL: no --ucm-call-verb with it")
	}
	say := func(l string) { log.Printf("phone-audiod: %s", l) }
	if c.card == "" {
		if c.halCall == "" {
			return nil, nil
		}
		return &ucm.Router{HAL: ucm.HALBridge{Sock: c.halCall}, Log: say}, nil
	}
	if c.verb == "" {
		return nil, errors.New("--ucm-card needs --ucm-verb")
	}
	board := skuAudio(c.sku)
	r := &ucm.Router{Tool: ucm.Alsaucm{Card: c.card}, Mixer: ucm.Amixer{Card: c.card}, Media: ucm.Setup{Verb: c.verb, Devices: devices(c.device)},
		Mic: c.mic, State: filepath.Join(stateDir(runDir), "audiod-ucm.json"),
		Rec: &ucm.Arecord{Log: say}, CallControls: board.CallControls, Log: say}
	if c.headphones != "" {
		r.Headphones = ucm.Setup{Verb: c.verb, Devices: devices(c.headphones), PCM: c.headphonesPCM}
	}
	if c.halCall != "" {
		r.HAL = ucm.HALBridge{Sock: c.halCall}
		return r, nil
	}
	if c.callVerb == "" {
		return r, nil
	}
	if c.earpiece == "" {
		return nil, errors.New("--ucm-call-verb needs --ucm-earpiece")
	}
	r.Earpiece = ucm.Setup{Verb: c.callVerb, Devices: devices(c.earpiece, c.mic), PCM: c.earpiecePCM}
	if c.mic != "" {
		r.MicMute = board.CallMute
	}
	if c.speaker != "" {
		r.Speaker = ucm.Setup{Verb: c.callVerb, Devices: devices(c.speaker, c.mic), PCM: c.speakerPCM}
	}
	if c.callHeadphones != "" {
		r.Headset = ucm.Setup{Verb: c.callVerb, Devices: devices(c.callHeadphones, c.mic), PCM: c.headphonesPCM}
		r.HeadsetMic = c.headsetMic
	}
	return r, nil
}

// stateDir is where the card's set-up outlives audiod's restarts: the
// runtime directory systemd makes for its user (RuntimeDirectory=, kept
// until the phone reboots), as the run directory is root's on the image;
// the run directory where there is none (a selftest's own audiod).
func stateDir(runDir string) string {
	if d, _, _ := strings.Cut(os.Getenv("RUNTIME_DIRECTORY"), ":"); d != "" {
		return d
	}
	return runDir
}

func devices(names ...string) []string {
	return slices.DeleteFunc(names, func(s string) bool { return s == "" })
}

// boardAudio is what audiod reads of the board's sku.json: the controls
// it names for the call log (audio.call_controls) and the gain that mutes
// a call's microphone (audio.call_mute).
type boardAudio struct {
	CallControls []string `json:"call_controls"`
	CallMute     string   `json:"call_mute"`
}

// skuAudio reads them; none without the file (a developer machine).
func skuAudio(path string) boardAudio {
	raw, err := os.ReadFile(path)
	if err != nil {
		return boardAudio{}
	}
	var sku struct {
		Audio boardAudio `json:"audio"`
	}
	if err := json.Unmarshal(raw, &sku); err != nil {
		log.Printf("phone-audiod: %s: %v", path, err)
		return boardAudio{}
	}
	return sku.Audio
}

// callMics says what audiod records from in a cellular call to run the
// microphone's stream: the capture PCM the profile names for each call
// microphone (ucm.Router).
func callMics(r *ucm.Router) string {
	pcm := r.CallMics()
	var on []string
	for _, d := range devices(r.Mic, r.HeadsetMic) {
		if pcm[d] != "" {
			on = append(on, fmt.Sprintf("%s on %s", d, pcm[d]))
		} else {
			on = append(on, d+" not held (no CapturePCM in the profile)")
		}
	}
	line := "call microphone: " + cmp.Or(strings.Join(on, ", "), "none")
	if r.MicMute != "" {
		line += fmt.Sprintf("; muted by '%s' at its floor", r.MicMute)
	}
	return line
}

// callVolumes says which call set-ups the call volume reaches: the
// controls the profile names (PlaybackVolume), and the outputs it names
// none for, where the Shell's volume keys keep setting the ring volume.
func callVolumes(r *ucm.Router) string {
	ctl := r.CallVolumes()
	var on, off []string
	for _, s := range []struct {
		out   string
		setup ucm.Setup
	}{{route.Earpiece, r.Earpiece}, {route.Speaker, r.Speaker}, {route.Wired, r.Headset}} {
		switch {
		case s.setup.Verb == "":
		case ctl[s.out] != "":
			on = append(on, fmt.Sprintf("%s on %q", s.out, ctl[s.out]))
		default:
			off = append(off, s.out)
		}
	}
	line := "call volume: " + cmp.Or(strings.Join(on, ", "), "none")
	if len(off) > 0 {
		line += "; no PlaybackVolume in the profile for " + strings.Join(off, ", ") + " (calls there keep its volume)"
	}
	return line
}

type telEvent struct {
	ID     int             `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Event  string          `json:"event"`
	Call   *ui.TelCall     `json:"call"`
}

const callsReq = 2

// followCalls tells the router telephonyd's calls, as q6voiced follows
// ModemManager's: the list on each connection, then every change. While
// telephonyd is away the card stays as it is.
func followCalls(sock string, r *ucm.Router) {
	for {
		if nc, err := net.Dial("unix", sock); err == nil {
			followSession(nc, r)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func followSession(nc net.Conn, r *ucm.Router) {
	conn := wire.New(nc)
	defer conn.Close()
	if conn.Send(wire.RPC{ID: 1, Method: wire.Subscribe}) != nil || conn.Send(wire.RPC{ID: callsReq, Method: svc.TelCalls}) != nil {
		return
	}
	for {
		var ev telEvent
		if conn.Recv(&ev) != nil {
			return
		}
		var err error
		switch {
		case ev.ID == callsReq && ev.OK:
			var calls []ui.TelCall
			if err = json.Unmarshal(ev.Result, &calls); err == nil {
				err = r.SetCalls(calls)
			}
		case ev.Event == svc.TelEventCall && ev.Call != nil:
			err = r.Call(*ev.Call)
		}
		if err != nil {
			log.Printf("phone-audiod: call routing: %v", err)
		}
	}
}

// halBack: phone-hal-audio there, at audiod's start or back after it
// restarted; the call as it is goes to it again.
func halBack(r *ucm.Router, sock string) {
	log.Printf("phone-audiod: phone-hal-audio on %s: connected", sock)
	if err := r.HALBack(); err != nil {
		log.Printf("phone-audiod: call routing: %v", err)
	}
}

// silence stands in for the simulated far end of a call when the modem
// carries the call's sound: its stream still holds the focus that keeps
// media paused.
type silence struct{ n int }

func (s *silence) Fill(buf []float64) bool {
	clear(buf)
	s.n += len(buf)
	return true
}

func (s *silence) Pos() int { return s.n }
func (s *silence) Len() int { return 0 }

// routeSink plays to the PCM of the card's set-up.
func routeSink(out sink, pcm string) {
	if a, ok := out.(*alsaSink); ok {
		a.route(pcm)
	}
}
