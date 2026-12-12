package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kario-os/kario/audio"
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

const outputsReq = 2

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
					c.Post(func() { c.audioUp = true; c.applyVolumes(); c.audioBack() })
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
				}
			}
			nc.Close()
			c.Post(c.audioLost)
			time.Sleep(500 * time.Millisecond)
		}
	}()
}

// audioLost: phone-audiod went away (it crashed and restarts) and its
// streams with it. Each app learns that its own stopped, as when audiod
// stops one, so none shows playing what nobody plays; the system sounds
// still wanted sound again from the next process (audioBack).
func (c *Core) audioLost() {
	c.audioUp = false
	for id, s := range c.streams {
		delete(c.streams, id)
		s.State, s.ByFocus = ui.PlayStopped, false
		if a := c.appByID(s.App); a != nil && a.running {
			raw, _ := json.Marshal(s)
			a.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventAudio, Value: string(raw)})
		}
	}
	clear(c.sysStream)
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
}

func (c *Core) audioStream(s audio.Stream) {
	if c.streams == nil {
		c.streams = map[string]audio.Stream{}
	}
	if s.State == ui.PlayEnded {
		delete(c.streams, s.ID)
	} else {
		c.streams[s.ID] = s
	}
	if c.onAudio != nil {
		c.onAudio(s)
	}
	if a := c.appByID(s.App); a != nil && a.running {
		raw, _ := json.Marshal(s)
		a.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventAudio, Value: string(raw)})
	}
}

func (c *Core) audioRPC(method string, params, out any) error {
	if _, err := os.Stat(c.audioSock()); err != nil {
		return errors.New("no audio service")
	}
	return c.broker.rpc(svc.Audiod, method, params, out)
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
	go func() {
		var s audio.Stream
		err := c.audioRPC("play", map[string]string{"app": "system", "name": tone, "category": category, "source": "tone:" + tone}, &s)
		c.Post(func() {
			if err != nil {
				if _, _, lasting := lastingSound(key); !lasting {
					delete(c.sysWant, key)
				}
				return
			}
			// The mode may have changed while it started (soundModeChanged),
			// which also starts a ringtone again: one stream a key.
			if !c.sysWant[key] || c.silentSound(category) || c.sysStream[key] != "" {
				go func() { _ = c.audioRPC("control", map[string]string{"id": s.ID, "op": "stop"}, nil) }()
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
		go func() { _ = c.audioRPC("control", map[string]string{"id": id, "op": "stop"}, nil) }()
	}
}

const maxAppStreams = 4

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
			go func() { _ = c.audioRPC("control", map[string]string{"id": id, "op": "stop"}, nil) }()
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
	for _, t := range audio.DemoTracks {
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
		go func() {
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
				if err == nil {
					c.audioStream(s)
				}
				reply(s, err)
			})
		}()
	case ui.CapAudioControl:
		var args ui.AudioControlArgs
		_ = json.Unmarshal(m.Args, &args)
		if s, ok := c.streams[args.ID]; !ok || s.App != a.M.ID {
			reply(nil, errors.New("no such stream for this app"))
			return
		}
		go func() {
			req, err := c.musicControl(args)
			var s audio.Stream
			if err == nil {
				err = b.rpc(svc.Audiod, svc.AudioControl, req, &s)
			}
			c.Post(func() {
				if err == nil {
					c.audioStream(s)
				}
				reply(s, err)
			})
		}()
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
				reply(nil, errors.New("only the foreground app or one in a call may record"))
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
		go func() {
			var s audio.Stream
			files, err := b.rpcFiles(svc.Audiod, svc.AudioOpen, map[string]string{"app": a.M.ID, "name": args.Name, "category": cat, "dir": dir}, &s)
			c.Post(func() {
				if err == nil {
					c.audioStream(s)
				}
				reply(withFiles{data: s, files: files}, err)
			})
		}()
	case ui.CapAudioRoute:
		var args ui.AudioRouteArgs
		_ = json.Unmarshal(m.Args, &args)
		b.call(svc.Audiod, svc.AudioRoute, args, nil, func(err error) {
			if err == nil {
				c.callRouted(args.Route)
			}
			reply(map[string]string{"route": args.Route}, err)
		})
	default:
		b.dispatchPhone(a, m, reply)
	}
}
