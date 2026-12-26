package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/tts"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// Sound goes through phone-audiod. The shell plays the system sounds itself
// (ringtone, ringback, call audio, alarm, notification) and relays app
// playback; audiod's focus policy decides what may sound together. Without
// audiod everything works silently.

type audioEvent struct {
	ID      int             `json:"id"`
	OK      bool            `json:"ok"`
	Result  json.RawMessage `json:"result"`
	Event   string          `json:"event"`
	Stream  *audio.Stream   `json:"stream"`
	Outputs *outputsView    `json:"outputs"`
}

const (
	outputsReq = 2
	runReq     = 3
	speechReq  = 4
)

func (c *Core) audioSock() string { return filepath.Join(c.cfg.RunDir, svc.AudiodSock) }

func (c *Core) startAudio() {
	go func() {
		for !c.stopping.Load() {
			nc, err := net.Dial("unix", c.audioSock())
			if err != nil {
				time.Sleep(500 * time.Millisecond)
				continue
			}
			conn := eventConn(nc)
			_ = conn.Send(wire.RPC{ID: 1, Method: wire.Subscribe})
			for {
				var ev audioEvent
				if err := conn.Recv(&ev); err != nil {
					break
				}
				switch {
				case ev.ID == 1:
					// audiod handles each request in its own goroutine and
					// tells only the subscribers it already has: what the
					// Shell read or started before this answer may have
					// changed unheard.
					_ = conn.Send(wire.RPC{ID: outputsReq, Method: svc.AudioOutputs})
					_ = conn.Send(wire.RPC{ID: runReq, Method: svc.AudioState})
					_ = conn.Send(wire.RPC{ID: speechReq, Method: svc.SpeechState})
				case ev.ID == runReq:
					// The run of the audiod this connection is to, which
					// its streams' IDs end in ("" for an audiod without
					// runs): up once the loop knows it.
					var st struct {
						Run string `json:"run"`
					}
					_ = json.Unmarshal(ev.Result, &st)
					c.Post(func() { c.audiod.run = st.Run; c.audioUp = true; c.applyVolumes(); c.audioBack() })
				case ev.Event == svc.AudioEventStream && ev.Stream != nil:
					s := *ev.Stream
					c.Post(func() { c.audioStream(s) })
				case ev.Event == svc.AudioEventOutputs && ev.Outputs != nil:
					v := *ev.Outputs
					c.Post(func() { c.audioOutputs(v) })
				case ev.ID == outputsReq && ev.OK:
					var v outputsView
					if json.Unmarshal(ev.Result, &v) == nil {
						c.Post(func() { c.audioOutputs(v) })
					}
				case ev.ID == speechReq && ev.OK:
					var st tts.State
					if json.Unmarshal(ev.Result, &st) == nil {
						c.Post(func() { c.heardVoice(st) })
					}
				}
			}
			nc.Close()
			c.audiod.broke.Add(1)
			c.Post(c.audioLost)
			time.Sleep(500 * time.Millisecond)
		}
	}()
}

// audiodRuns tells the audiod the Shell's streams are of from a later
// one, which numbers its streams from 1 again: by the run their IDs end
// in (audio.RunOf), or, for an audiod without runs, by its connections.
// It also tells a stream that ended from one that plays.
type audiodRuns struct {
	broke atomic.Int64         // the connections to its events that broke (startAudio)
	seen  int64                // of those, the ones the loop has taken in (audioLost)
	run   string               // the run of the audiod that runs, "" until the loop knows it
	lost  string               // the run of the last audiod that went away
	gone  map[string]bool      // the streams of the audiods that went away, until the next is up (audioBack)
	ended map[string]time.Time // the streams the loop heard end, when, for endedKept (audioStream)
	held  time.Time            // since when a stream plays (nextSleep's "sound"), zero while none
}

var errAudiodRestarted = errors.New("audiod restarted")

// ofAudiod reports whether stream id is of the audiod that runs, as far as
// the loop knows: of its run or, until the loop knows the run of the one
// after an audiod that went away, of any run but that one's. IDs without
// a run are taken as before.
func (c *Core) ofAudiod(id string) bool {
	run := audio.RunOf(id)
	return run == "" || run == c.audiod.run || (c.audiod.run == "" && run != c.audiod.lost)
}

// keepStarted reports whether a stream audiod has just started (its answer
// to a play or an open) is the Shell's to keep. One of an audiod that went
// away went with it; one of another (the next, which the request reached
// before the Shell heard the last go) is stopped there, else it would play
// on with no one to stop it.
func (c *Core) keepStarted(id string) bool {
	if c.ofAudiod(id) {
		return true
	}
	if audio.RunOf(id) != c.audiod.lost {
		c.controlAudio(id, ui.OpStop, nil)
	}
	return false
}

// keptStream is a request about one of audiod's streams, as the loop knew
// it when asked (keepStream); streamRPC sends it.
type keptStream struct {
	id    string
	seen  int64
	drops int // the broker's dropped connections to audiod
}

func (c *Core) keepStream(id string) keptStream {
	return keptStream{id: id, seen: c.audiod.seen, drops: c.broker.dropped(svc.Audiod)}
}

// streamRPC is audioRPC for a request about k's stream that reaches only
// the audiod the stream is of: phone-audiod.socket keeps the socket while
// audiod restarts, so a request that waited on controlW would reach the
// next audiod, which numbers its streams from 1 again. A stream's ID that
// ends in its audiod's run is no other audiod's, which refuses it. For an
// audiod without runs the request is refused if, since k was asked, the
// connection to audiod's events broke (the loop perhaps not yet told:
// audioLost) or the broker had to connect to audiod again.
func (c *Core) streamRPC(k keptStream, method string, params, out any) error {
	if _, err := os.Stat(c.audioSock()); err != nil {
		return errors.New("no audio service")
	}
	if audio.RunOf(k.id) != "" {
		return c.broker.rpc(svc.Audiod, method, params, out)
	}
	err := errRestarted
	if c.audiod.broke.Load() <= k.seen {
		err = c.broker.rpcKept(svc.Audiod, method, params, out, k.drops)
	}
	if errors.Is(err, errRestarted) {
		return fmt.Errorf("no stream %s: audiod restarted", k.id)
	}
	return err
}

// audioLost: phone-audiod went away (it crashed and restarts) and its
// streams with it. Each app learns that its own stopped, as when audiod
// stops one, so none shows playing what nobody plays; the system sounds
// still wanted sound again from the next process (audioBack).
func (c *Core) audioLost() {
	c.audiod.seen++
	if c.audiod.run != "" {
		c.audiod.lost = c.audiod.run
	}
	c.audiod.run = ""
	c.audioUp = false
	c.a11y.voice = nil
	clear(c.audiod.ended)
	was := c.soundPlaying()
	for id, s := range c.streams {
		if c.audiod.gone == nil {
			c.audiod.gone = map[string]bool{}
		}
		c.audiod.gone[id] = true
		delete(c.streams, id)
		s.State, s.ByFocus = ui.PlayStopped, false
		if a := c.appByID(s.App); a != nil && a.running {
			raw, _ := json.Marshal(s)
			a.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventAudio, Value: string(raw)})
		}
	}
	clear(c.sysStream)
	c.soundChanged(was)
}

// lastingSounds are the system sounds that last until the Shell quiets
// them, by key prefix: the tone and category each is played with.
var lastingSounds = []struct{ prefix, tone, category string }{
	{"ring:", "ringtone", audio.Ring},
	{"voip-ring:", "ringtone", audio.Ring},
	{"ringback:", "ringback", audio.Call},
	{"voice:", "voice", audio.Call},
	{"alarm:", "alarm", audio.Alarm},
	{"alert:", "alert", audio.Alert},
}

func lastingSound(key string) (tone, category string, ok bool) {
	for _, s := range lastingSounds {
		if strings.HasPrefix(key, s.prefix) {
			return s.tone, s.category, true
		}
	}
	return "", "", false
}

// audioBack starts the lasting system sounds still wanted that no stream
// plays: those of a phone-audiod that went away, or that failed to start
// or waited while none answered (a call's voice, a ringtone, an alarm).
// The videos whose sound went with an audiod get it again.
func (c *Core) audioBack() {
	var keys []string
	for k := range c.sysWant {
		if _, _, ok := lastingSound(k); ok && c.sysStream[k] == "" {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		tone, category, _ := lastingSound(k)
		delete(c.sysWant, k)
		c.sound(k, tone, category)
	}
	if gone := c.audiod.gone; len(gone) > 0 {
		c.audiod.gone = nil
		for _, p := range c.players {
			c.videoSoundBack(p, gone)
		}
	}
}

// endedKept is how long the loop remembers a stream that ended. audiod
// never plays one again, so a state of it heard after its end is stale (an
// answer that crossed the end on the events' connection) and, taken in,
// would hold the phone awake for sound for good.
const endedKept = time.Minute

func (c *Core) audioStream(s audio.Stream) {
	if !c.ofAudiod(s.ID) {
		return
	}
	if _, ended := c.audiod.ended[s.ID]; ended {
		if s.State != ui.PlayEnded {
			c.log.Printf("audio: stream %s heard %s after its end, left ended", s.ID, s.State)
		}
		return
	}
	was := c.soundPlaying()
	if c.streams == nil {
		c.streams = map[string]audio.Stream{}
	}
	if s.State == ui.PlayEnded {
		delete(c.streams, s.ID)
		c.streamEnded(s.ID)
	} else {
		c.streams[s.ID] = s
	}
	if s.Category == audio.Speech {
		c.a11y.spoke = time.Now()
	}
	c.soundChanged(was)
	if c.onAudio != nil {
		c.onAudio(s)
	}
	if a := c.appByID(s.App); a != nil && a.running {
		raw, _ := json.Marshal(s)
		a.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventAudio, Value: string(raw)})
	}
}

func (c *Core) streamEnded(id string) {
	now := time.Now()
	if c.audiod.ended == nil {
		c.audiod.ended = map[string]time.Time{}
	}
	if len(c.audiod.ended) >= 64 {
		maps.DeleteFunc(c.audiod.ended, func(_ string, at time.Time) bool { return now.Sub(at) >= endedKept })
	}
	c.audiod.ended[id] = now
}

// soundChanged keeps when the phone's hold for sound began, was whether a
// stream played before the change.
func (c *Core) soundChanged(was bool) {
	switch now := c.soundPlaying(); {
	case now && !was:
		c.audiod.held = time.Now()
	case !now:
		c.audiod.held = time.Time{}
	}
}

// soundStreams names the streams that hold the phone awake for sound.
func (c *Core) soundStreams() string {
	var held []string
	for _, s := range c.streams {
		if s.State == ui.PlayPlaying {
			held = append(held, streamName(s))
		}
	}
	if len(held) == 0 {
		return "nothing plays"
	}
	slices.Sort(held)
	return strings.Join(held, ", ")
}

func streamName(s audio.Stream) string {
	return fmt.Sprintf("%s %s %q %s", s.ID, s.App, s.Name, s.Category)
}

func (c *Core) audioRPC(method string, params, out any) error {
	if _, err := os.Stat(c.audioSock()); err != nil {
		return errors.New("no audio service")
	}
	return c.broker.rpc(svc.Audiod, method, params, out)
}

// controlAudio has audiod pause, resume or stop a stream off the loop,
// after every request on controlW sent before it (the streams' controls,
// the apps' plays, opens and routes, the output picks): audiod answers
// each request on a goroutine of its own, so two sent at once could reach
// it reversed. done, if set, runs on the loop with audiod's answer.
func (c *Core) controlAudio(id, op string, done func(error)) {
	k := c.keepStream(id)
	c.controlW.do(func() {
		err := c.streamRPC(k, svc.AudioControl, map[string]string{"id": id, "op": op}, nil)
		if done != nil {
			c.Post(func() { done(err) })
		}
	})
}

// routeAudio has audiod take the calls' sound to route (the call screen's
// speaker; the earpiece once the last call ended) on controlW: two quick
// presses of the speaker, or one just before the call ends, reach audiod
// as pressed. done runs on the loop with audiod's answer.
func (c *Core) routeAudio(route string, done func(error)) {
	c.controlW.do(func() {
		err := c.broker.rpc(svc.Audiod, svc.AudioRoute, ui.AudioRouteArgs{Route: route}, nil)
		c.Post(func() { done(err) })
	})
}

// sound starts a system sound under key unless it is already playing; the
// key's stream is stopped by quiet. Both may be called in any order.
func (c *Core) sound(key, tone, category string) {
	if c.sysWant == nil {
		c.sysWant, c.sysStream = map[string]bool{}, map[string]string{}
	}
	if c.sysWant[key] {
		return
	}
	c.sysWant[key] = true
	if c.silentSound(category) || c.silenced[key] {
		// Vibrate mode: the ringtone pulses the motor instead
		// (vibrateRinging), a notification vibrates once; silent mode:
		// neither.
		if category == audio.Notify && c.soundMode() == ui.SoundVibrate {
			c.vibrateMS(300)
		}
		return
	}
	if _, _, lasting := lastingSound(key); lasting && !c.audioUp {
		// Its stream would not reach the Shell's copy (startAudio);
		// audioBack starts it.
		return
	}
	picked := c.pickedTrack(key, tone)
	go func() {
		var s audio.Stream
		err := c.playSound(picked, tone, category, &s)
		c.Post(func() {
			if err == nil && !c.keepStarted(s.ID) {
				// A lasting one is still wanted: audioBack starts it
				// on the next audiod.
				err = errAudiodRestarted
			}
			if err != nil {
				if _, _, lasting := lastingSound(key); !lasting {
					delete(c.sysWant, key)
				}
				return
			}
			// The mode may have changed while it started (soundModeChanged),
			// which also starts a ringtone again: one stream a key.
			if !c.sysWant[key] || c.silentSound(category) || c.sysStream[key] != "" {
				c.controlAudio(s.ID, ui.OpStop, nil)
				return
			}
			c.sysStream[key] = s.ID
		})
	}()
}

func (c *Core) quiet(key string) {
	delete(c.silenced, key)
	if !c.sysWant[key] {
		return
	}
	delete(c.sysWant, key)
	if id := c.sysStream[key]; id != "" {
		delete(c.sysStream, key)
		c.controlAudio(id, ui.OpStop, nil)
	}
}

const maxAppStreams = 4

var errNoRecording = errors.New("only the foreground app or one in a call may record")

// recording reports whether some app is recording (the status bar shows it).
func (c *Core) recording() bool {
	for _, s := range c.streams {
		if s.Category == "record" && s.State == ui.PlayPlaying {
			return true
		}
	}
	return false
}

// stopRecording ends an app's recordings when it leaves the foreground:
// apps cannot listen in the background (as on Android and iOS), except
// during a call.
func (c *Core) stopRecording(a *App) {
	if c.inCall(a) {
		return
	}
	for id, s := range c.streams {
		if s.App == a.M.ID && s.Category == "record" {
			c.log.Printf("%s left the foreground: recording %s stopped", a.M.ID, id)
			c.controlAudio(id, ui.OpStop, nil)
		}
	}
}

// ping plays the notification sound, except during a call.
func (c *Core) ping() {
	if c.activeCell() != nil || len(c.calls) > 0 {
		return
	}
	c.notifySeq++
	c.sound(fmt.Sprintf("notify:%d", c.notifySeq), "notify", audio.Notify)
}

// cellSound follows a cellular call through its states.
func (c *Core) cellSound(call ui.TelCall) {
	id := call.ID
	if call.State != "incoming" {
		c.quiet("ring:" + id)
	}
	if call.State != "alerting" && call.State != "dialing" {
		c.quiet("ringback:" + id)
	}
	if call.State != "active" {
		c.quiet("voice:" + id)
	}
	switch call.State {
	case "incoming":
		c.sound("ring:"+id, "ringtone", audio.Ring)
	case "alerting":
		c.sound("ringback:"+id, "ringback", audio.Call)
	case "active":
		c.sound("voice:"+id, "voice", audio.Call)
	case ui.PlayEnded:
		if call.Reason == "busy" {
			c.sound("busy:"+id, "busy", audio.Call)
			// busy ends by itself; forget the key so a later call can reuse it
			go func() { time.Sleep(3 * time.Second); c.Post(func() { c.quiet("busy:" + id) }) }()
		}
	}
}

// appAudioPlaying reports whether the app has media playing (or paused only
// because something more important is sounding).
func (c *Core) appAudioPlaying(app string) bool {
	for _, s := range c.streams {
		if s.App == app && s.Category == audio.Media && (s.State == ui.PlayPlaying || s.ByFocus) {
			return true
		}
	}
	return false
}

// AudioState is what audiod reports (selftest).
func (c *Core) AudioState() ([]audio.Stream, error) {
	var st struct {
		Streams []audio.Stream `json:"streams"`
	}
	err := c.audioRPC("state", nil, &st)
	return st.Streams, err
}

func (c *Core) HasAudio() bool { return c.audioUp }

// musicDir holds the user's music, in folders (shell/music.go); apps see
// tracks as "music:<path in it>[#track]" and never get a path.
func (c *Core) musicDir() string { return filepath.Join(c.cfg.StateDir, "media", "music") }

// Media library: the music library's tracks, then the demo tracks audiod
// synthesises.
func (c *Core) mediaTracks() []musicTrack {
	out := c.music().scan()
	for _, t := range audio.DemoTracks() {
		out = append(out, musicTrack{MediaItem: ui.MediaItem{ID: t.ID, Kind: ui.MediaAudio, Title: t.Title, Artist: t.Artist, LenMS: audio.TrackLenMS(t)}})
	}
	return out
}

// mediaListArgs reads media.list@2's arguments, which unlike version 1's
// are held to their types and ranges.
func mediaListArgs(raw json.RawMessage) (ui.MediaListArgs, error) {
	var args ui.MediaListArgs
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return args, fmt.Errorf("arguments: %v", err)
		}
	}
	switch {
	case args.Kind != "" && args.Kind != ui.MediaAudio && args.Kind != ui.MediaImage && args.Kind != ui.MediaVideo:
		return args, fmt.Errorf("kind %q: audio, image or video", args.Kind)
	case args.Offset < 0:
		return args, fmt.Errorf("offset %d: 0 or more", args.Offset)
	case args.Limit < 0 || args.Limit > ui.MediaPageMax:
		return args, fmt.Errorf("limit %d: 1 to %d", args.Limit, ui.MediaPageMax)
	}
	return args, nil
}

// mediaPickArgs reads media.pick@2's arguments, which unlike version 1's
// are held to their types and kinds.
func mediaPickArgs(raw json.RawMessage) (ui.MediaPickArgs, error) {
	var args ui.MediaPickArgs
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return args, fmt.Errorf("arguments: %v", err)
		}
	}
	switch {
	case args.Kind != "" && args.Kind != ui.MediaImage && args.Kind != ui.MediaVideo:
		return args, fmt.Errorf("kind %q: image or video", args.Kind)
	case args.Kind == ui.MediaVideo && args.MaxSide != 0:
		return args, errors.New("max_side is for photos: a video is handed over as it is")
	}
	return args, nil
}

// mediaPage is media.list@2's page of all.
func mediaPage(all []ui.MediaItem, args ui.MediaListArgs) ui.MediaPage {
	limit := args.Limit
	if limit == 0 {
		limit = ui.MediaPageDefault
	}
	from := min(args.Offset, len(all))
	to := min(from+limit, len(all))
	p := ui.MediaPage{Items: append([]ui.MediaItem{}, all[from:to]...), Total: len(all)}
	if to < len(all) {
		p.Next = to
	}
	return p
}

func (b *broker) dispatchAudio(a *App, m ui.Msg, reply func(any, error)) {
	c := b.c
	switch m.Cap {
	case ui.CapMediaList, ui.CapMediaList2:
		var args ui.MediaArgs
		_ = json.Unmarshal(m.Args, &args)
		answer := func(out []ui.MediaItem) { reply(out, nil) }
		if m.Cap == ui.CapMediaList2 {
			page, err := mediaListArgs(m.Args)
			if err != nil {
				reply(nil, err)
				return
			}
			args.Kind = page.Kind
			answer = func(out []ui.MediaItem) { reply(mediaPage(out, page), nil) }
		}
		if args.Kind != ui.MediaImage && args.Kind != ui.MediaVideo {
			// A first listing reads every file's headers: off the loop.
			go func() {
				tracks := c.mediaTracks()
				out := make([]ui.MediaItem, len(tracks))
				for i, t := range tracks {
					out[i] = t.MediaItem
				}
				c.Post(func() { answer(out) })
			}()
			return
		}
		out := []ui.MediaItem{}
		for _, it := range c.media.newestFirst() {
			if u := it.ui(); u.Kind == args.Kind {
				out = append(out, u)
			}
		}
		answer(out)
	case ui.CapCameraCapture:
		c.capturePhoto(a, m.Origin, reply)
	case ui.CapMediaPick:
		var args ui.MediaArgs
		_ = json.Unmarshal(m.Args, &args)
		c.pickPhoto(a, m.Origin, args.MaxSide, reply)
	case ui.CapMediaPick2:
		args, err := mediaPickArgs(m.Args)
		switch {
		case err != nil:
			reply(nil, err)
		case args.Kind == ui.MediaVideo:
			c.pickVideo(a, m.Origin, reply)
		default:
			c.pickPhoto(a, m.Origin, args.MaxSide, reply)
		}
	case ui.CapMediaSave:
		var args ui.MediaSaveArgs
		_ = json.Unmarshal(m.Args, &args)
		c.savePhoto(a, m.Origin, args, reply)
	case ui.CapFileSave, ui.CapFilePick, ui.CapFileOpen:
		var args ui.FileArgs
		_ = json.Unmarshal(m.Args, &args)
		switch m.Cap {
		case ui.CapFileSave:
			c.saveFile(a, m.Origin, args, reply)
		case ui.CapFilePick:
			c.pickFile(a, m.Origin, args, reply)
		default:
			c.openFile(a, m.Origin, args, reply)
		}
	case ui.CapMediaDelete:
		var args ui.MediaArgs
		_ = json.Unmarshal(m.Args, &args)
		c.deletePhoto(a, args.ID, reply)
	case ui.CapAudioPlay:
		var args ui.AudioPlayArgs
		_ = json.Unmarshal(m.Args, &args)
		app := a.M.ID
		// On controlW: audiod plays one media stream at a time, a new one
		// ending the one before, so two quick plays (the music app's next,
		// next) reaching it reversed would leave the first playing.
		c.controlW.do(func() {
			var req any
			var err error
			if t, ok := audio.TrackByID(args.Media); ok {
				req = map[string]string{"app": app, "name": t.Title, "category": audio.Media, "source": t.ID}
			} else {
				req, _, err = c.musicPlay(app, args)
			}
			var s audio.Stream
			if err == nil {
				err = b.rpc(svc.Audiod, svc.AudioPlay, req, &s)
			}
			c.Post(func() {
				if err == nil && !c.keepStarted(s.ID) {
					err = errAudiodRestarted
				}
				if err == nil {
					c.audioStream(s)
				}
				reply(s, err)
			})
		})
	case ui.CapAudioControl:
		var args ui.AudioControlArgs
		_ = json.Unmarshal(m.Args, &args)
		if s, ok := c.streams[args.ID]; !ok || s.App != a.M.ID {
			reply(nil, errors.New("no such stream for this app"))
			return
		}
		// On controlW: an app's quick pause and resume, and its requests
		// and the headset's, reach audiod as asked.
		answered := c.askMedia(args.ID, args.Op)
		k := c.keepStream(args.ID)
		c.controlW.do(func() {
			req, err := c.musicControl(args)
			var s audio.Stream
			if err == nil {
				err = c.streamRPC(k, svc.AudioControl, req, &s)
			}
			c.Post(func() {
				if err == nil {
					c.audioStream(s)
				}
				answered()
				reply(s, err)
			})
		})
	case ui.CapAudioState:
		out := []audio.Stream{}
		var all struct {
			Streams []audio.Stream `json:"streams"`
		}
		b.call(svc.Audiod, svc.AudioState, nil, &all, func(err error) {
			for _, s := range all.Streams {
				if s.App == a.M.ID {
					out = append(out, s)
				}
			}
			reply(out, err)
		})
	case ui.CapAudioStream, ui.CapAudioRecord:
		// The shell decides what the stream is (call audio during a call,
		// media otherwise) and hands the ring to the app; samples then
		// flow between app and audiod directly.
		var args ui.AudioOpenArgs
		_ = json.Unmarshal(m.Args, &args)
		dir, cat := "play", audio.Media
		if c.inCall(a) {
			cat = audio.Call
		}
		if m.Cap == ui.CapAudioRecord {
			dir = "record"
			if c.fg != a && !c.inCall(a) {
				reply(nil, errNoRecording)
				return
			}
		}
		// Each stream costs audiod a shared ring: bound what one app holds.
		streams, recs := 0, 0
		for _, s := range c.streams {
			if s.App == a.M.ID {
				streams++
				if s.Category == "record" {
					recs++
				}
			}
		}
		if streams >= maxAppStreams || (dir == "record" && recs > 0) {
			reply(nil, fmt.Errorf("too many audio streams (at most %d, one recording)", maxAppStreams))
			return
		}
		// On controlW: a play stream outside a call is media, and ends
		// the media stream before it as audio.play does.
		c.controlW.do(func() {
			var s audio.Stream
			files, err := b.rpcFiles(svc.Audiod, svc.AudioOpen, map[string]string{"app": a.M.ID, "name": args.Name, "category": cat, "dir": dir}, &s)
			c.Post(func() {
				if err == nil && !c.keepStarted(s.ID) {
					closeFiles(files)
					reply(nil, errAudiodRestarted)
					return
				}
				if err == nil && dir == "record" && c.fg != a && !c.inCall(a) {
					// It left the foreground while the open waited, and
					// stopRecording found no stream to stop.
					c.log.Printf("%s left the foreground: recording %s stopped", a.M.ID, s.ID)
					closeFiles(files)
					c.controlAudio(s.ID, ui.OpStop, nil)
					reply(nil, errNoRecording)
					return
				}
				if err == nil {
					c.audioStream(s)
				}
				reply(withFiles{data: s, files: files}, err)
			})
		})
	case ui.CapAudioRoute:
		var args ui.AudioRouteArgs
		_ = json.Unmarshal(m.Args, &args)
		if args.Route != ui.RouteEarpiece && args.Route != ui.RouteSpeaker {
			reply(nil, errors.New("route must be earpiece or speaker"))
			return
		}
		own := c.callSoundOf(a)
		c.routeAudio(args.Route, func(err error) {
			if err == nil {
				c.callRouteKnown(a, args.Route)
				c.callRoutedBy(args.Route, own)
				c.tellCallRoute()
			}
			reply(map[string]string{"route": args.Route}, err)
		})
	default:
		b.dispatchPhone(a, m, reply)
	}
}
