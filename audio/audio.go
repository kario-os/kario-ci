// Package audio is the core of phone-audiod: sources (synthesised system
// sounds, demo tracks, WAV files), a stereo mixer at 48 kHz, and the
// focus policy that decides what may sound at the same time. Music that
// plays alone can skip the mixer and reach the sound card at its own
// format (Solo; audio/hifi).
package audio

import (
	"fmt"
	"maps"
	"math"
	"sort"
	"strings"
	"sync"

	"github.com/kario-os/kario/ui"
)

const (
	Rate     = 48000
	Frame    = Rate / 50 // 20 ms per mix tick
	Channels = 2         // the mixer's output: interleaved stereo
)

// Categories, highest priority first. A higher category takes focus from
// lower ones: media pauses during a call, the ringtone or an alarm and
// resumes afterwards; the speech service's voice (the screen reader, a
// reading aloud; Android's accessibility stream) and a notification only
// duck media. An emergency alert (a cell broadcast) sounds over
// everything, at full volume, silent mode or not.
const (
	Alert  = "alert"
	Call   = "call"
	Ring   = "ring"
	Alarm  = "alarm"
	Media  = "media"
	Speech = "speech"
	Notify = "notify"
)

var priority = map[string]int{Alert: 7, Call: 6, Ring: 5, Alarm: 4, Media: 3, Speech: 2, Notify: 1}

// ducks: a category that turns media down while it plays, not pausing it.
func ducks(category string) bool { return category == Speech || category == Notify }

// Source produces mono samples in [-1, 1]. Fill returns false once it is
// done.
type Source interface {
	Fill(buf []float64) bool
	// Pos and Len are in samples at Rate; Len is 0 for endless sources.
	Pos() int
	Len() int
}

// Stereo sources fill both channels (music); the others play in the
// middle.
type Stereo interface {
	FillStereo(left, right []float64) bool
}

// Described sources say what plays now: a queue moves on to its next
// track by itself (gapless), and Changed reports that once.
type Described interface {
	Now() (media, title, label string)
	Changed() bool
}

type Stream struct {
	ID       string `json:"id"`
	App      string `json:"app"`
	Name     string `json:"name"`
	Category string `json:"category"`
	State    string `json:"state"`              // playing | paused | ended
	ByFocus  bool   `json:"by_focus,omitempty"` // paused by a higher category, resumes by itself
	Ducked   bool   `json:"ducked,omitempty"`
	PosMS    int    `json:"pos_ms"`
	LenMS    int    `json:"len_ms"`
	// HeardMS: of what was read from an app's ring, how much was sound
	// rather than silence (RingSource.Heard).
	HeardMS int `json:"heard_ms,omitempty"`
	// Buffering: playing, the sound waits for its decoder (starting, or
	// behind the card): silence plays and PosMS stays.
	Buffering bool `json:"buffering,omitempty"`
	// Music: what plays (the app's media name, the format) and how it
	// reaches the sound card ("mixer 48 kHz", "pcm S32_LE 96000 Hz 2ch
	// bit-perfect", "dop …", "dsd …").
	Media    string  `json:"media,omitempty"`
	Format   string  `json:"format,omitempty"`
	Output   string  `json:"output,omitempty"`
	Gain     float64 `json:"-"`
	src      Source
	userStop bool
}

// Mixer holds the streams; Mix produces the next frame. Safe for concurrent
// use: RPC handlers change streams while the output loop mixes.
type Mixer struct {
	mu      sync.Mutex
	streams map[string]*Stream
	seq     int
	volume  map[string]float64
	route   string
	output  string // how the solo stream reaches the card
	shared  int64  // Frames when sounds last had to be mixed
	// mono and balance: Settings › Accessibility (SetChannels).
	mono    bool
	balance float64
	// OnChange is called (outside the lock) when a stream changes state,
	// in the order the changes were made. It must not call the mixer's
	// methods that change streams: those wait until it has returned.
	OnChange func(Stream)
	// untold: the changes OnChange has not been told of yet, in the order
	// they were made; telling: held by the goroutine that tells them.
	untold  []Stream
	telling sync.Mutex
	Frames  int64
	// Run ends its streams' IDs (StreamID): the process's own word, set
	// before the first Play.
	Run string
	// Mix's sums and a stream's samples, kept: it runs 50 times a second
	// whether anything plays or not.
	accL, accR, l, r []float64
}

// MixedOutput is the output of a media stream mixed with the others.
const MixedOutput = "mixer 48 kHz"

var defaultVolume = map[string]float64{Alert: 1, Call: 0.8, Ring: 0.9, Alarm: 1, Media: 0.7, Speech: 0.7, Notify: 0.6}

// DefaultVolume is a category's volume until it is set.
func DefaultVolume(category string) float64 { return defaultVolume[category] }

// StreamID is the ID of a process's nth stream of a kind ("a" the mixer's,
// "r" a recording), ended by the process's run (Mixer.Run): a phone-audiod
// started after one that died numbers its streams from 1 again, and its
// IDs are still not the other's.
func StreamID(kind string, n int, run string) string {
	if run == "" {
		return fmt.Sprintf("%s%d", kind, n)
	}
	return fmt.Sprintf("%s%d.%s", kind, n, run)
}

// RunOf is the run a stream's ID ends in (StreamID), "" for none.
func RunOf(id string) string {
	_, run, _ := strings.Cut(id, ".")
	return run
}

func NewMixer() *Mixer {
	vol := map[string]float64{}
	for k, v := range defaultVolume {
		vol[k] = v
	}
	return &Mixer{streams: map[string]*Stream{}, route: "earpiece", output: MixedOutput, shared: -Rate, volume: vol}
}

func (m *Mixer) Play(app, name, category string, src Source) (Stream, error) {
	if _, ok := priority[category]; !ok {
		return Stream{}, fmt.Errorf("unknown category %q", category)
	}
	m.mu.Lock()
	m.seq++
	s := &Stream{ID: StreamID("a", m.seq, m.Run), App: app, Name: name, Category: category, State: ui.PlayPlaying, Gain: 1, src: src}
	if d, ok := src.(Described); ok {
		media, title, label := d.Now()
		s.Media, s.Format = media, label
		if title != "" {
			s.Name = title
		}
	}
	var changed []Stream
	if category == Media {
		// One media stream at a time: a new song ends the previous one.
		for _, o := range m.streams {
			if o.Category == Media && o.State != ui.PlayEnded {
				o.State, o.userStop = ui.PlayEnded, true
				changed = append(changed, o.view(m))
				o.release()
				delete(m.streams, o.ID)
			}
		}
	} else {
		m.shared = m.Frames
	}
	m.streams[s.ID] = s
	changed = append(changed, m.applyFocus()...)
	out := s.view(m)
	m.untold = append(append(m.untold, changed...), out)
	m.mu.Unlock()
	m.tell()
	return out, nil
}

func (m *Mixer) Control(id, op string) (Stream, error) {
	m.mu.Lock()
	s := m.streams[id]
	if s == nil {
		m.mu.Unlock()
		return Stream{}, fmt.Errorf("no stream %s", id)
	}
	switch op {
	case "pause":
		s.State, s.ByFocus = ui.PlayPaused, false
	case "resume":
		s.State = ui.PlayPlaying
	case "stop":
		s.State, s.userStop = ui.PlayEnded, true
		s.release()
		delete(m.streams, id)
	default:
		m.mu.Unlock()
		return Stream{}, fmt.Errorf("unknown control %q", op)
	}
	m.untold = append(append(m.untold, s.view(m)), m.applyFocus()...)
	out := s.view(m)
	m.mu.Unlock()
	m.tell()
	return out, nil
}

// Source is a stream's source (audiod queues, seeks and sets options on
// music through it); nil when there is no such stream.
func (m *Mixer) Source(id string) Source {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.streams[id]; s != nil {
		return s.src
	}
	return nil
}

// Touch reports a stream's state again (after a seek or a queue change).
func (m *Mixer) Touch(id string) (Stream, error) {
	m.mu.Lock()
	s := m.streams[id]
	if s == nil {
		m.mu.Unlock()
		return Stream{}, fmt.Errorf("no stream %s", id)
	}
	m.describe(s)
	out := s.view(m)
	m.untold = append(m.untold, out)
	m.mu.Unlock()
	m.tell()
	return out, nil
}

// SetVolume sets a category's volume, 0 to 1; speech's is never below
// ui.MinSpeechVolume, whoever asks for less.
func (m *Mixer) SetVolume(category string, v float64) {
	lo := 0.0
	if category == Speech {
		lo = ui.MinSpeechVolume
	}
	m.mu.Lock()
	m.volume[category] = math.Max(lo, math.Min(1, v))
	m.mu.Unlock()
}

// Volume is a category's volume.
func (m *Mixer) Volume(category string) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.volume[category]
}

// Volumes is every category's volume.
func (m *Mixer) Volumes() map[string]float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return maps.Clone(m.volume)
}

func (m *Mixer) SetRoute(route string) {
	m.mu.Lock()
	m.route = route
	m.mu.Unlock()
}

// SetChannels makes the output mono (both sides the sum of the two, for
// one ear or one earphone) and moves it towards one side: balance -1 plays
// on the left only, 1 on the right only, 0 both as they are. Either way
// music no longer goes past the mixer (Solo).
func (m *Mixer) SetChannels(mono bool, balance float64) {
	m.mu.Lock()
	m.mono, m.balance = mono, math.Max(-1, math.Min(1, balance))
	m.mu.Unlock()
}

// Channels is what SetChannels set.
func (m *Mixer) Channels() (mono bool, balance float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.mono, m.balance
}

// sides is the gain of each side for the balance: the side it moves away
// from is turned down, the other stays (Android's audio balance).
func sides(balance float64) (left, right float64) {
	return math.Min(1, 1-balance), math.Min(1, 1+balance)
}

// SetOutput records how the solo stream reaches the card (shown in its
// state); it reports whether that changed.
func (m *Mixer) SetOutput(o string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.output == o {
		return false
	}
	m.output = o
	return true
}

// State lists the streams, highest priority first.
func (m *Mixer) State() []Stream {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Stream{}
	for _, s := range m.streams {
		out = append(out, s.view(m))
	}
	sort.Slice(out, func(i, j int) bool {
		if priority[out[i].Category] != priority[out[j].Category] {
			return priority[out[i].Category] > priority[out[j].Category]
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (m *Mixer) Route() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.route
}

// Top is the highest category playing, "" when nothing is.
func (m *Mixer) Top() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	top := ""
	for _, s := range m.streams {
		if s.State == ui.PlayPlaying && (top == "" || priority[s.Category] > priority[top]) {
			top = s.Category
		}
	}
	return top
}

// Noisy pauses media as the user's pause would, the streams a higher
// category holds paused included, so that none resumes by itself: the
// output media played on went away. It returns the streams it paused.
func (m *Mixer) Noisy() []Stream {
	m.mu.Lock()
	var changed []Stream
	for _, s := range m.streams {
		if s.Category == Media && (s.State == ui.PlayPlaying || s.ByFocus) {
			s.State, s.ByFocus = ui.PlayPaused, false
			changed = append(changed, s.view(m))
		}
	}
	m.untold = append(m.untold, changed...)
	m.mu.Unlock()
	if len(changed) > 0 {
		m.tell()
	}
	return changed
}

// release frees what the source holds (an app's shared ring, a decoder).
func (s *Stream) release() {
	if c, ok := s.src.(interface{ Close() error }); ok {
		_ = c.Close()
	}
}

func (s *Stream) view(m *Mixer) Stream {
	v := *s
	v.src = nil
	if s.src != nil {
		v.PosMS = s.src.Pos() * 1000 / Rate
		v.LenMS = s.src.Len() * 1000 / Rate
		if h, ok := s.src.(interface{ Heard() int }); ok {
			v.HeardMS = h.Heard() * 1000 / Rate
		}
		if b, ok := s.src.(interface{ Buffering() bool }); ok && s.State == ui.PlayPlaying {
			v.Buffering = b.Buffering()
		}
	}
	if s.Category == Media && s.Format != "" {
		v.Output = m.output
	}
	return v
}

// describe takes a queue's new track into the stream; true if it moved.
func (m *Mixer) describe(s *Stream) bool {
	d, ok := s.src.(Described)
	if !ok || !d.Changed() {
		return false
	}
	media, title, label := d.Now()
	s.Media, s.Format = media, label
	if title != "" {
		s.Name = title
	}
	return true
}

// applyFocus pauses media under higher categories and ducks it under those
// that only duck; called with the lock held, returns the streams that
// changed.
func (m *Mixer) applyFocus() []Stream {
	top, notifying := 0, false
	for _, s := range m.streams {
		if s.State == ui.PlayPlaying && s.Category != Media && !ducks(s.Category) {
			top = max(top, priority[s.Category])
		}
		notifying = notifying || (s.State == ui.PlayPlaying && ducks(s.Category))
	}
	var changed []Stream
	for _, s := range m.streams {
		if s.Category != Media {
			continue
		}
		switch {
		case top > priority[Media] && s.State == ui.PlayPlaying:
			s.State, s.ByFocus = ui.PlayPaused, true
			changed = append(changed, s.view(m))
		case top <= priority[Media] && s.State == ui.PlayPaused && s.ByFocus:
			s.State, s.ByFocus = ui.PlayPlaying, false
			changed = append(changed, s.view(m))
		}
		if s.Ducked != notifying {
			s.Ducked = notifying
		}
	}
	return changed
}

// tell passes the changes made so far on to OnChange, one goroutine at a
// time: a sound shorter than a frame (the key click) ends in the player's
// next Mix, which can come before the Play that started it has told of
// it, and audiod's subscribers would then hear it end before it plays and
// keep it playing for good.
func (m *Mixer) tell() {
	m.telling.Lock()
	defer m.telling.Unlock()
	for {
		m.mu.Lock()
		changed := m.untold
		m.untold = nil
		m.mu.Unlock()
		if len(changed) == 0 {
			return
		}
		for _, s := range changed {
			if m.OnChange != nil {
				m.OnChange(s)
			}
		}
	}
}

// Mix renders the next frame as interleaved 16-bit stereo; out holds
// Channels * Frame samples.
func (m *Mixer) Mix(out []int16) {
	n := len(out) / Channels
	var changed []Stream
	m.mu.Lock()
	if cap(m.accL) < n {
		m.accL, m.accR, m.l, m.r = make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n)
	}
	accL, accR, l, r := m.accL[:n], m.accR[:n], m.l[:n], m.r[:n]
	clear(accL)
	clear(accR)
	playing := 0
	for _, s := range m.streams {
		if s.State == ui.PlayPlaying {
			playing++
			if s.Category != Media {
				m.shared = m.Frames
			}
		}
	}
	if playing > 1 {
		m.shared = m.Frames
	}
	ended := false
	for id, s := range m.streams {
		if s.State != ui.PlayPlaying {
			continue
		}
		clear(l)
		clear(r)
		var more bool
		if st, ok := s.src.(Stereo); ok {
			more = st.FillStereo(l, r)
		} else {
			more = s.src.Fill(l)
			copy(r, l)
		}
		g := s.Gain * m.volume[s.Category]
		if s.Ducked {
			g *= 0.3
		}
		if s.Category == Call && m.route == "speaker" {
			g *= 1.4
		}
		for i := range accL {
			accL[i] += l[i] * g
			accR[i] += r[i] * g
		}
		if m.describe(s) {
			changed = append(changed, s.view(m))
		}
		if !more {
			s.State = ui.PlayEnded
			changed = append(changed, s.view(m))
			s.release()
			delete(m.streams, id)
			ended = true
		}
	}
	if ended {
		changed = append(changed, m.applyFocus()...)
	}
	m.Frames += int64(n)
	mono, gl, gr := m.mono, 1.0, 1.0
	if m.balance != 0 {
		gl, gr = sides(m.balance)
	}
	if mono || gl != 1 || gr != 1 {
		for i := range accL {
			if mono {
				accL[i] = (accL[i] + accR[i]) / 2
				accR[i] = accL[i]
			}
			accL[i] *= gl
			accR[i] *= gr
		}
	}
	for i := range accL {
		out[2*i] = int16(math.Max(-1, math.Min(1, accL[i])) * 32767)
		out[2*i+1] = int16(math.Max(-1, math.Min(1, accR[i])) * 32767)
	}
	m.untold = append(m.untold, changed...)
	m.mu.Unlock()
	if len(changed) > 0 {
		m.tell()
	}
}

// Solo is the stream that may go to the sound card by itself: the only
// one playing, a media stream, a second after anything else last needed
// mixing in. gain is its volume. ok is false when the mixer is needed.
func (m *Mixer) Solo() (id string, src Source, gain float64, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Frames-m.shared < Rate || m.mono || m.balance != 0 {
		return "", nil, 0, false
	}
	var solo *Stream
	for _, s := range m.streams {
		if s.State != ui.PlayPlaying {
			continue
		}
		if solo != nil || s.Category != Media || s.Ducked {
			return "", nil, 0, false
		}
		solo = s
	}
	if solo == nil {
		return "", nil, 0, false
	}
	return solo.ID, solo.src, solo.Gain * m.volume[Media], true
}

// Played accounts for a frame's worth (20 ms) the solo stream played
// past the mixer: the clock moves on, the stream ends when it has no
// more, a queue's new track is reported.
func (m *Mixer) Played(id string, more bool) {
	m.mu.Lock()
	m.Frames += Frame
	s := m.streams[id]
	var changed []Stream
	if s != nil {
		if m.describe(s) {
			changed = append(changed, s.view(m))
		}
		if !more {
			s.State = ui.PlayEnded
			changed = append(changed, s.view(m))
			s.release()
			delete(m.streams, id)
			changed = append(changed, m.applyFocus()...)
		}
	}
	m.untold = append(m.untold, changed...)
	m.mu.Unlock()
	if len(changed) > 0 {
		m.tell()
	}
}
