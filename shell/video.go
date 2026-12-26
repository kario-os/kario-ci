package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// Video playback (video.open, video.control). The shell owns the videos:
// it opens the file and an audiod ring (category media, in the app's name,
// so audio focus treats it like the app's music) and hands both to mediad,
// which decodes and paces the picture by the sound. The app gets a stream
// name for a media node and controls; it never sees the file. A player
// plays only while its stream is on the app's top screen in the
// foreground, and closes with the last screen that names it.

const maxAppPlayers = 2

type videoPlayer struct {
	id      string
	app     *App
	media   string // the library's ID, or "own" (logs)
	title   string // what its sound is called
	own     bool   // the app's own video (openOwnVideo)
	audioID string // the audiod stream, "" for a silent video; once open, only order's controls touch it
	w, h    int
	fps     int  // the frames a second mediad sends
	held    bool // paused by the user (the app), not by the system
	away    bool // paused because the stream is not on screen
	named   bool // a screen of the app has named its stream
	refused bool // mediad has refused a control (logged once: the app's polls go on)
	opened  time.Time
	// order: the controls reach audiod and mediad one after another, as
	// they came. Each service answers its calls concurrently, and a pause
	// overtaken by its resume would hold the video for good.
	order inOrder
}

// playerGrace: how long a new player waits for the app to name its stream.
const playerGrace = 5 * time.Second

// playerOpenWait: how long an app waits for a video to open (the sound's
// ring, mediad's probe and the decoder's start) before it is told the
// media service did not answer, and may ask again. mediad's answer is
// awaited up to playerOpenLate: a player it opens after playerOpenWait is
// closed, else it went on decoding for no one and counted against mediad's
// players until mediad restarted.
var playerOpenWait = 15 * time.Second

const playerOpenLate = time.Minute

// videoOpened is mediad's answer to an open, and the sound's stream that
// goes with it ("" for none).
type videoOpened struct {
	st     ui.VideoState
	stream string
	err    error
}

func (b *broker) rpcWith(service, method string, params any, files []*os.File, out any) error {
	got, err := b.callService(service, method, params, files, out)
	closeFiles(got)
	return err
}

func (c *Core) openVideo(a *App, args ui.VideoArgs, reply func(any, error)) {
	if f := a.reqFile; f != nil || args.Size != 0 {
		a.reqFile = nil
		c.openOwnVideo(a, args, f, reply)
		return
	}
	it := c.media.get(args.Media)
	// Log lines name the video by its library ID: its name is the user's,
	// and so are the music library's IDs (paths).
	id := strings.TrimPrefix(args.Media, ui.MediaPrefix)
	if it != nil {
		id = it.ID
	} else if id == args.Media {
		id = "?"
	}
	refuse := func(err error) {
		c.log.Printf("%s: video %s not opened: %v", a.M.ID, id, err)
		reply(nil, err)
	}
	if it == nil || !it.video() || !c.mediaAllowed(a, it) {
		refuse(errors.New("no such video"))
		return
	}
	c.askVideo(it)
	if c.appPlayers(a) >= maxAppPlayers {
		refuse(errors.New("too many videos open"))
		return
	}
	f, err := os.Open(c.media.path(it))
	if err != nil {
		// Without the path: the app never learns where the library is.
		refuse(fmt.Errorf("cannot read the video: %v", errors.Unwrap(err)))
		return
	}
	c.startPlayer(a, playerReq{id: it.ID, title: it.Name, file: f}, args.AtMS, reply)
}

func (c *Core) appPlayers(a *App) int {
	n := 0
	for _, p := range c.players {
		if p.app == a {
			n++
		}
	}
	return n
}

// openOwnVideo plays the app's own video: f, the file it sent with the
// request, which mediad reads only within the byte ranges the app says
// have arrived, waiting at those that have not (programs/mediad/appsrc.go).
func (c *Core) openOwnVideo(a *App, args ui.VideoArgs, f *os.File, reply func(any, error)) {
	refuse := func(err error) {
		if f != nil {
			f.Close()
		}
		c.log.Printf("%s: video own not opened: %v", a.M.ID, err)
		reply(nil, err)
	}
	switch {
	case args.Media != "":
		refuse(errors.New("a video of the media library or the app's own file, not both"))
	case f == nil:
		refuse(errors.New("no file: the app's own video is sent with the request"))
	case args.Size <= 0 || args.Size > ui.VideoMaxSize:
		refuse(fmt.Errorf("size is the video's length in bytes, at most %d", int64(ui.VideoMaxSize)))
	case len(args.Ranges) > ui.VideoMaxRanges:
		refuse(fmt.Errorf("at most %d ranges", ui.VideoMaxRanges))
	case c.appPlayers(a) >= maxAppPlayers:
		refuse(errors.New("too many videos open"))
	default:
		if err := readableFile(f); err != nil {
			refuse(err)
			return
		}
		c.startPlayer(a, playerReq{id: "own", title: a.M.Name, file: f, own: true,
			extra: map[string]any{"size": args.Size, "ranges": args.Ranges}}, args.AtMS, reply)
	}
}

// readableFile: f is a regular file the system can read (what the app may
// send as its own video), not a socket, a pipe or a path.
func readableFile(f *os.File) error {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
		return errors.New("the video's file is not a regular file")
	}
	fl, err := unix.FcntlInt(f.Fd(), unix.F_GETFL, 0)
	if err != nil || fl&unix.O_ACCMODE == unix.O_WRONLY || fl&unix.O_PATH != 0 {
		return errors.New("the video's file is not open for reading")
	}
	return nil
}

// playerReq is what a new player plays: id names it in the log (the
// library's ID, never the user's name for it), title is what its sound is
// called, file is what mediad reads; own players' extra goes to mediad.
type playerReq struct {
	id, title string
	file      *os.File
	own       bool
	extra     map[string]any
}

// startPlayer asks mediad for a player of r (its file is closed after).
func (c *Core) startPlayer(a *App, r playerReq, atMS int64, reply func(any, error)) {
	id, f := r.id, r.file
	refuse := func(err error) {
		c.log.Printf("%s: video %s not opened: %v", a.M.ID, id, err)
		reply(nil, err)
	}
	maxW, maxH := 320, 240
	if d := c.screenDev; d.Width > 0 && d.Height > 0 {
		maxW, maxH = d.Width, d.Height*3/5
	}
	b := c.broker
	t0 := time.Now()
	opened := make(chan videoOpened, 1)
	go func() {
		defer f.Close()
		ring, stream := c.openVideoSound(a, id, r.title)
		send := []*os.File{f}
		if ring != nil {
			send = append(send, ring)
			defer ring.Close()
		}
		c.log.Printf("%s: video %s: asking mediad (sound ring %v, %v after the request)", a.M.ID, id, ring != nil, time.Since(t0).Round(time.Millisecond))
		params := map[string]any{"app": a.M.ID, "title": r.title, "max_w": maxW, "max_h": maxH, "at": float64(atMS) / 1000}
		maps.Copy(params, r.extra)
		var st ui.VideoState
		err := b.rpcWith(svc.Mediad, svc.MediaPlayerOpen, params, send, &st)
		if stream != "" && (err != nil || !st.Sound) {
			_ = b.rpc(svc.Audiod, svc.AudioControl, map[string]string{"id": stream, "op": ui.OpStop}, nil)
			stream = ""
		}
		opened <- videoOpened{st: st, stream: stream, err: err}
	}()
	go func() {
		var o videoOpened
		select {
		case o = <-opened:
		case <-time.After(playerOpenWait):
			c.Post(func() {
				c.log.Printf("%s: video %s not opened: mediad did not answer in %v", a.M.ID, id, playerOpenWait)
				reply(nil, errors.New(tr.T("the media service did not answer")))
			})
			if o = <-opened; o.err == nil {
				c.log.Printf("%s: video %s opened as %s %v after the request, too late: closed", a.M.ID, id, o.st.Player, time.Since(t0).Round(time.Millisecond))
				b.dropPlayer(o)
			}
			return
		}
		c.Post(func() {
			if o.err != nil {
				refuse(o.err)
				return
			}
			st := o.st
			if !a.running {
				go b.dropPlayer(o)
				refuse(errors.New("app stopped"))
				return
			}
			p := &videoPlayer{id: st.Player, app: a, media: id, title: r.title, own: r.own, audioID: o.stream, w: st.W, h: st.H, fps: st.FPS, opened: time.Now()}
			c.players[st.Player] = p
			c.log.Printf("%s: video %s as %s (%dx%d, sound %v) in %v", a.M.ID, id, st.Player, st.W, st.H, o.stream != "", time.Since(t0).Round(time.Millisecond))
			if p.own {
				c.watchVideo(p)
			}
			reply(st, nil)
		})
	}()
}

// watchVideo passes on what mediad says of a player of the app's own
// video (it buffers or plays again, the byte it needs, its end) as video
// events, until the player is gone.
func (c *Core) watchVideo(p *videoPlayer) {
	go func() {
		var seen int64
		for {
			var st struct {
				ui.VideoState
				Version int64 `json:"version"`
			}
			if err := c.broker.rpc(svc.Mediad, svc.MediaPlayerWait, map[string]any{"player": p.id, "seen": seen}, &st); err != nil {
				return
			}
			seen = st.Version
			c.Post(func() {
				if c.players[p.id] != p {
					return
				}
				raw, _ := json.Marshal(p.appState(st.VideoState))
				p.app.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventVideo, Value: string(raw)})
			})
		}
	}()
}

// dropPlayer closes a player mediad opened that no app shows, and its
// sound's stream (off the core loop).
func (b *broker) dropPlayer(o videoOpened) {
	if o.stream != "" {
		_ = b.rpc(svc.Audiod, svc.AudioControl, map[string]string{"id": o.stream, "op": ui.OpStop}, nil)
	}
	_ = b.rpc(svc.Mediad, svc.MediaPlayerClose, map[string]string{"player": o.st.Player}, nil)
}

// openVideoSound opens the ring a video's sound goes to (off the core loop).
func (c *Core) openVideoSound(a *App, media, name string) (*os.File, string) {
	var s audio.Stream
	files, err := c.broker.rpcFiles(svc.Audiod, svc.AudioOpen, map[string]string{"app": a.M.ID, "name": name, "category": "media", "dir": "play"}, &s)
	if err != nil || len(files) != 1 {
		closeFiles(files)
		if err == nil {
			err = errors.New("no ring from audiod")
		}
		c.log.Printf("%s: video %s plays without sound: %v", a.M.ID, media, err)
		return nil, ""
	}
	c.Post(func() { c.audioStream(s) })
	return files[0], s.ID
}

func (c *Core) controlVideo(a *App, args ui.VideoArgs, reply func(any, error)) {
	p := c.players[args.Player]
	if p == nil || p.app != a {
		reply(nil, errors.New("no such player"))
		return
	}
	switch args.Op {
	case ui.OpPause:
		p.held = true
	case ui.OpResume:
		p.held = false
		if p.away {
			// Off screen: it plays once the stream shows again.
			c.videoState(p, ui.OpState, reply)
			return
		}
	case ui.OpClose:
		c.closeVideo(p)
		reply(map[string]bool{"closed": true}, nil)
		return
	case ui.OpSeek:
		c.seekVideo(p, args.AtMS, reply)
		return
	case ui.OpRanges:
		if !p.own {
			reply(nil, errors.New("ranges are for the app's own video"))
			return
		}
		if len(args.Ranges) > ui.VideoMaxRanges {
			reply(nil, fmt.Errorf("at most %d ranges", ui.VideoMaxRanges))
			return
		}
		c.videoStateWith(p, args.Op, map[string]any{"ranges": args.Ranges}, reply)
		return
	case ui.OpState:
	default:
		reply(nil, errors.New("op is pause, resume, seek, state, ranges or close"))
		return
	}
	c.videoState(p, args.Op, reply)
}

// videoState sends op to mediad and the sound's stream to audiod.
func (c *Core) videoState(p *videoPlayer, op string, reply func(any, error)) {
	c.videoStateWith(p, op, nil, reply)
}

// videoStateWith is videoState telling mediad more (op ranges' ranges).
func (c *Core) videoStateWith(p *videoPlayer, op string, extra map[string]any, reply func(any, error)) {
	b := c.broker
	p.order.run(func() {
		if p.audioID != "" && (op == ui.OpPause || op == ui.OpResume) {
			_ = b.rpc(svc.Audiod, svc.AudioControl, map[string]string{"id": p.audioID, "op": op}, nil)
		}
		params := map[string]any{"player": p.id, "op": op}
		maps.Copy(params, extra)
		var st ui.VideoState
		err := b.rpc(svc.Mediad, svc.MediaPlayerControl, params, &st)
		c.Post(func() {
			c.controlRefused(p, op, err)
			if lost, ok := c.playerLost(p, err); ok {
				st, err = lost, nil
			}
			if reply != nil {
				reply(p.appState(st), err)
			}
		})
	})
}

// playerLost: mediad no longer has the player (it was killed and started
// again) and the video has stopped for good. The Shell lets the player go
// and answers as for a decoder that stopped, with no player: the app shows
// that it failed and can open the video again, not a picture that stands
// still while it says playing.
func (c *Core) playerLost(p *videoPlayer, err error) (ui.VideoState, bool) {
	if err == nil || !strings.Contains(err.Error(), "no such player") || c.players[p.id] != p {
		return ui.VideoState{}, false
	}
	c.closeVideo(p)
	return ui.VideoState{State: ui.PlayFailed, Error: tr.T("the media service stopped")}, true
}

// controlRefused logs mediad refusing a control of a player still open:
// it lost the player (restarted) or could not decode on, and the video
// has stopped. Once per player; a closed player's refusals are not news.
func (c *Core) controlRefused(p *videoPlayer, op string, err error) {
	if err == nil || p.refused || c.players[p.id] != p {
		return
	}
	p.refused = true
	c.log.Printf("%s: video %s (%s) %s refused: %v", p.app.M.ID, p.media, p.id, op, err)
}

// appState is st as the app sees it: paused only when the app paused it.
// The system's hold (the stream off screen) lets go by itself; an app
// told paused would wait for the user and stop following the video.
func (p *videoPlayer) appState(st ui.VideoState) ui.VideoState {
	if st.State == ui.PlayPaused && !p.held {
		st.State = ui.PlayPlaying
	}
	return st
}

// seekVideo restarts decoding at a position: the sound already in the
// ring cannot be taken back, so it goes to a new ring.
func (c *Core) seekVideo(p *videoPlayer, atMS int64, reply func(any, error)) {
	b, title := c.broker, p.title
	p.order.run(func() {
		var send []*os.File
		if old := p.audioID; old != "" {
			_ = b.rpc(svc.Audiod, svc.AudioControl, map[string]string{"id": old, "op": ui.OpStop}, nil)
			var ring *os.File
			if ring, p.audioID = c.openVideoSound(p.app, p.media, title); ring != nil {
				send = append(send, ring)
				defer ring.Close()
			}
		}
		var st ui.VideoState
		err := b.rpcWith(svc.Mediad, svc.MediaPlayerControl, map[string]any{"player": p.id, "op": ui.OpSeek, "at": float64(atMS) / 1000}, send, &st)
		c.Post(func() {
			c.controlRefused(p, ui.OpSeek, err)
			if lost, ok := c.playerLost(p, err); ok {
				reply(lost, nil)
				return
			}
			if p.held || p.away {
				c.videoState(p, ui.OpPause, nil)
				st.State = ui.PlayPaused
			}
			reply(p.appState(st), err)
		})
	})
}

// videoSoundBack gives p its sound again after phone-audiod went away with
// it (gone: that audiod's streams): no one reads its ring any more, and
// the picture, which follows what audiod has played of it, stands still.
// On order, as a seek: the sound gets a stream of the audiod that runs,
// paused before any of it plays if the video is held, and mediad its ring
// with a seek to where the picture stands. A video that has ended gets
// none.
func (c *Core) videoSoundBack(p *videoPlayer, gone map[string]bool) {
	b, held := c.broker, p.held || p.away
	p.order.run(func() {
		if !gone[p.audioID] {
			return
		}
		op := ui.OpState
		var st ui.VideoState
		err := b.rpc(svc.Mediad, svc.MediaPlayerControl, map[string]any{"player": p.id, "op": op}, &st)
		if err == nil && st.State != ui.PlayEnded && st.State != ui.PlayFailed {
			var send []*os.File
			ring, id := c.openVideoSound(p.app, p.media, p.title)
			if ring != nil {
				send = append(send, ring)
				defer ring.Close()
				if held {
					_ = b.rpc(svc.Audiod, svc.AudioControl, map[string]string{"id": id, "op": ui.OpPause}, nil)
				}
				c.log.Printf("%s: video %s (%s): sound again as %s from %v, audiod restarted", p.app.M.ID, p.media, p.id, id, time.Duration(st.PosMS)*time.Millisecond)
			}
			p.audioID, op = id, ui.OpSeek
			err = b.rpcWith(svc.Mediad, svc.MediaPlayerControl, map[string]any{"player": p.id, "op": op, "at": float64(st.PosMS) / 1000}, send, &st)
		}
		if err != nil {
			c.Post(func() {
				c.controlRefused(p, op, err)
				c.playerLost(p, err)
			})
		}
	})
}

func (c *Core) closeVideo(p *videoPlayer) {
	delete(c.players, p.id)
	b := c.broker
	p.order.run(func() {
		if p.audioID != "" {
			_ = b.rpc(svc.Audiod, svc.AudioControl, map[string]string{"id": p.audioID, "op": ui.OpStop}, nil)
		}
		_ = b.rpc(svc.Mediad, svc.MediaPlayerClose, map[string]string{"player": p.id}, nil)
	})
}

// reconcileVideos (each render): pause players whose stream left the
// screen, resume those back on it, close those no screen of the app names.
func (c *Core) reconcileVideos() {
	for _, p := range c.players {
		named := appNames(p.app, p.id)
		p.named = p.named || named
		if !p.app.running || (!named && (p.named || time.Since(p.opened) > playerGrace)) {
			c.closeVideo(p)
			continue
		}
		top := p.app.top()
		shown := c.fg == p.app && top != nil && viewNames(top, p.id) && len(c.overlays) == 0 && !c.keylock
		switch {
		case !shown && !p.away:
			p.away = true
			if !p.held {
				c.videoState(p, ui.OpPause, nil)
			}
		case shown && p.away:
			p.away = false
			if !p.held {
				c.videoState(p, ui.OpResume, nil)
			}
		}
	}
}

func viewNames(v *View, stream string) bool {
	for _, n := range v.S.Body {
		if n.Kind == ui.KindMedia && (n.Stream == stream || n.Pip == stream) {
			return true
		}
	}
	return false
}

func appNames(a *App, stream string) bool {
	for _, v := range a.stack {
		if viewNames(v, stream) {
			return true
		}
	}
	return false
}

// streamShown: whether the app on screen may show a media stream there,
// its own calls' and players' only.
func (c *Core) streamShown(a *App, stream string) bool {
	if a == nil || a.system {
		return true
	}
	if p := c.players[stream]; p != nil {
		return p.app == a
	}
	for _, ci := range c.calls {
		if stream == ci.local || stream == ci.remote {
			return ci.app == a
		}
	}
	return false
}

// CanPlayVideo: mediad has read a video of the library (it has a decoder).
func (c *Core) CanPlayVideo() bool {
	for _, it := range c.media.items {
		if it.video() && it.W > 0 {
			return true
		}
	}
	return false
}

// A video's probe that fails (mediad not answering in time while every
// service starts with the phone, a loaded emulator's ffprobe past its
// limit) or answers without the still is made again while the video is
// in the library: probeRetry later, then twice as long after each up to
// probeRetryMax, until probeFor after the first try; without its still
// the video's tile in a grid stays blank. mediad's answer that the phone
// has no decoder ends the tries at once.
var (
	probeRetry    = time.Second
	probeRetryMax = 15 * time.Second
	probeFor      = 3 * time.Minute
)

// probeSlots bounds the probes out to mediad at once; the others wait in
// the Shell (videoProbes). mediad runs two decoders for probes at once,
// first come first served, and a probe is two of them in turn, ffprobe
// and then the still's ffmpeg: with every video asked at once (a library
// imported) each still would wait behind every other video's ffprobe,
// each call's deadline would count the whole library's decoders, and the
// decoders of a call given up would go on ahead of its next try.
const probeSlots = 2

// videoProbes are the videos' probes waiting for one of probeSlots, and
// how many are out; on the loop. wait[:shown] are videos shown (a grid's
// tile drawn, a video opened) while they waited or when asked: those the
// newest frame showed first (wait[:now], frame number at), in the order
// it drew them, then those of the frames before; the others follow,
// first asked first. After a library imported, a tile on screen would
// otherwise wait for every video asked before it, minutes at a phone's
// seconds a probe, and after a fast scroll for every tile scrolled past.
// frames counts the frames made (Core.frame).
type videoProbes struct {
	wait       []*mediaItem
	shown, now int
	at, frames uint64
	out        int
}

// add queues it after the videos shown in this frame when it is shown,
// else last.
func (q *videoProbes) add(it *mediaItem, shown bool) {
	q.wait = append(q.wait, it)
	if shown {
		q.show(it)
	}
}

// show moves it, when it waits and this frame has not shown it yet, to
// after the videos this frame showed.
func (q *videoProbes) show(it *mediaItem) {
	if q.at != q.frames {
		q.at, q.now = q.frames, 0
	}
	i := slices.Index(q.wait, it)
	if i < q.now {
		return
	}
	if i >= q.shown {
		q.shown++
	}
	copy(q.wait[q.now+1:i+1], q.wait[q.now:i])
	q.wait[q.now] = it
	q.now++
}

// next takes the first video waiting.
func (q *videoProbes) next() *mediaItem {
	it := q.wait[0]
	q.wait = slices.Delete(q.wait, 0, 1)
	q.shown, q.now = max(q.shown-1, 0), max(q.now-1, 0)
	return it
}

// probeVideos asks mediad for the size, length and a still of videos
// added without them (samples at first start), but those being asked.
func (c *Core) probeVideos() {
	for _, it := range c.media.items {
		if it.video() && it.W == 0 && it.probes == 0 {
			c.probeVideo(it, false)
		}
	}
}

// askVideo: a video opened or shown without its size asks mediad again,
// unless it is being asked or its last tries ended under probeRetryMax
// ago; one waiting goes before those earlier frames showed and those not
// shown.
func (c *Core) askVideo(it *mediaItem) {
	if !it.video() || it.W != 0 {
		return
	}
	if it.probes > 0 {
		c.probing.show(it)
	} else if time.Since(it.probeEnd) >= probeRetryMax {
		c.probeVideo(it, true)
	}
}

// askStill: a video shown without its stored still asks mediad again, as
// askVideo: the Shell has nothing to make it from, and Settings' clean
// caches deletes it with the photos' thumbnails (storageCleanCaches).
func (c *Core) askStill(it *mediaItem) {
	if !it.video() {
		return
	}
	if it.probes > 0 {
		c.probing.show(it)
		return
	}
	if time.Since(it.probeEnd) < probeRetryMax {
		return
	}
	thumb := c.media.thumb(it.ID)
	for _, p := range []string{thumb, legacyThumb(thumb)} {
		if _, err := os.Stat(p); err == nil {
			return
		}
	}
	c.probeVideo(it, true)
}

// probeVideo is a try of the probe of video it, while it is in the
// library: sent once one of probeSlots is free, before the videos earlier
// frames showed and those not shown when it is shown.
func (c *Core) probeVideo(it *mediaItem, shown bool) {
	if c.media.get(it.ID) != it {
		it.probes = 0
		return
	}
	it.probes++
	c.probing.add(it, shown)
	c.sendProbes()
}

// sendProbes sends the probes waiting, in videoProbes' order, while one
// of probeSlots is free. probeFor counts from a video's first try sent.
func (c *Core) sendProbes() {
	for c.probing.out < probeSlots && len(c.probing.wait) > 0 {
		it := c.probing.next()
		if c.media.get(it.ID) != it {
			it.probes = 0
			continue
		}
		f, err := os.Open(c.media.path(it))
		if err != nil {
			it.probes, it.probeEnd, it.probeErr = 0, time.Now(), fmt.Sprintf("cannot read the video: %v", errors.Unwrap(err))
			continue
		}
		if it.probes == 1 {
			it.probeAt = time.Now()
		}
		c.probing.out++
		c.sendProbe(it, f)
	}
}

// sendProbe asks mediad about video it, whose file is f, and takes the
// answer on the loop; it holds one of probeSlots until then.
func (c *Core) sendProbe(it *mediaItem, f *os.File) {
	go func() {
		defer f.Close()
		var info struct {
			W   int     `json:"w"`
			H   int     `json:"h"`
			Dur float64 `json:"duration"`
		}
		files, err := c.broker.callService(svc.Mediad, svc.MediaPlayerProbe, nil, []*os.File{f}, &info)
		var still image.Image
		if len(files) == 1 {
			still, _ = readPhoto(files[0])
		}
		closeFiles(files)
		c.Post(func() {
			c.probing.out--
			defer c.sendProbes()
			if err == nil && c.media.get(it.ID) == it {
				it.W, it.H, it.DurMS = info.W, info.H, int64(info.Dur*1000)
				if still != nil {
					c.media.storeThumb(it.ID, still)
				} else {
					err = errNoStill
				}
				c.media.save()
			}
			if err != nil {
				it.probeErr = err.Error()
				wait := min(probeRetry<<min(it.probes-1, 16), probeRetryMax)
				final := it.probeErr == svc.MediaErrNoDecoder || strings.HasPrefix(it.probeErr, svc.MediaErrNoCodec)
				if !final && c.media.get(it.ID) == it && time.Since(it.probeAt)+wait <= probeFor {
					c.log.Printf("video %s: %v (try %d, again in %v)", it.ID, err, it.probes, wait)
					time.AfterFunc(wait, func() { c.Post(func() { c.probeVideo(it, false) }) })
				} else {
					c.log.Printf("video %s: %v (try %d, the last for now)", it.ID, err, it.probes)
					it.probes, it.probeEnd = 0, time.Now()
				}
				return
			}
			it.probes, it.probeErr = 0, ""
		})
	}()
}

// errNoStill: mediad read a video's size but not its still (it logs why).
var errNoStill = errors.New("no still")

// probingVideos: a video's probe is out, waits for one of probeSlots or
// is to be made again; its still, a grid's thumbnail of it, comes after.
func (c *Core) probingVideos() bool {
	return slices.ContainsFunc(c.media.items, func(it *mediaItem) bool { return it.probes > 0 })
}

// videoWait is how long, in ms times the run's Scale, require-video waits
// at most for mediad to read a video: on the emulator (Scale 4) a try at
// its deadline and the next.
const videoWait = 30000

// videoOff says why no video of the library can be played: the last
// failure of a probe, or none asked or answered.
func (c *Core) videoOff() string {
	for _, it := range c.media.items {
		if it.video() && it.W == 0 && it.probeErr != "" {
			return fmt.Sprintf("mediad's probe of video %s failed: %s", it.ID, it.probeErr)
		}
	}
	if c.probingVideos() {
		return "mediad has not answered the probe of a video yet"
	}
	return "no video in the library"
}
