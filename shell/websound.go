package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"syscall"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// A web page's sound (14-tui-route-and-app-framework.md §5, 20-audio.md
// §3.1): as a page's sound starts, its web process's kariosink asks
// phone-webview for a ring and phone-webview asks the Shell ("sound", with
// the page's origin). The Shell has audiod open a media stream in the host
// app's name, named for the page's site, as for the app's own audio.stream,
// and sends the ring back ("ring"), which phone-webview passes on to the
// sink. The stream takes the media focus as an app's does, and the media
// controls name the site with the app beside it (mediaTitle).

// webSound is a page's sound: its view, phone-webview's number for it, the
// site it is named for and audiod's stream ("" until audiod opened it);
// closed: it is over, and a stream audiod opens for it late is stopped.
type webSound struct {
	view   *webView
	id     int
	site   string
	stream string
	closed bool
}

// webSoundDrain is how long a sound phone-webview says is over plays on
// before its stream is stopped: a ring the sink gave back ends by itself
// once audiod has played what is left in it (kariosink lets 100 ms wait),
// while one whose sink went without (its web process ended) would play
// silence on.
const webSoundDrain = 300 * time.Millisecond

// soundSite is the site a page's sound is named for, its origin's host;
// "" for a page that is not a web site's.
func soundSite(origin string) string {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return u.Host
}

// webSoundOpen answers phone-webview's sound: a page of the view m names
// wants a ring for its sound.
func (c *Core) webSoundOpen(p *webProc, m webMsg) {
	wv := c.webViewOf(p, m.View)
	refuse := func(why string) {
		c.appLogf(p.app, "web view %d of %s: no sound for the page: %s", m.View, p.app.M.ID, why)
		p.send(map[string]any{"t": "ring", "view": m.View, "id": m.ID, "error": why})
	}
	if wv == nil {
		refuse("no such view")
		return
	}
	site := soundSite(wv.origin)
	switch {
	case m.ID <= 0 || p.sounds[m.ID] != nil:
		refuse("not a new sound")
		return
	case m.Origin != wv.origin:
		refuse("not from the page shown")
		return
	case site == "":
		refuse("not a web site's page")
		return
	case c.appStreams(p) >= maxAppStreams:
		refuse(fmt.Sprintf("too many audio streams (at most %d)", maxAppStreams))
		return
	}
	// A page's sound needs of the app's manifest what the app's own stream
	// would.
	for _, perm := range capPerms[ui.CapAudioStream] {
		if !p.app.M.Has(perm) {
			refuse("permission not declared in manifest: " + perm)
			return
		}
	}
	ws := &webSound{view: wv, id: m.ID, site: site}
	if p.sounds == nil {
		p.sounds = map[int]*webSound{}
	}
	p.sounds[m.ID] = ws
	app := p.app.M.ID
	// On controlW, as an app's open: it ends the media stream before it.
	c.controlW.do(func() {
		var s audio.Stream
		files, err := c.broker.rpcFiles(svc.Audiod, svc.AudioOpen, map[string]string{"app": app, "name": site, "category": audio.Media, "dir": svc.AudioDirPlay}, &s)
		c.Post(func() { c.webSoundOpened(p, ws, s, files, err) })
	})
}

// appStreams counts the streams of p's app: audiod's and its pages' sounds
// not yet opened.
func (c *Core) appStreams(p *webProc) int {
	n := 0
	for _, s := range c.streams {
		if s.App == p.app.M.ID {
			n++
		}
	}
	for _, ws := range p.sounds {
		if ws.stream == "" {
			n++
		}
	}
	return n
}

func (c *Core) webSoundOpened(p *webProc, ws *webSound, s audio.Stream, files []*os.File, err error) {
	defer closeFiles(files)
	if err == nil && len(files) != 1 {
		err = errors.New("no ring from audiod")
	}
	if err == nil && !c.keepStarted(s.ID) {
		err = errAudiodRestarted
	}
	if err != nil {
		if p.sounds[ws.id] == ws {
			delete(p.sounds, ws.id)
		}
		c.appLogf(p.app, "web view %s: no sound for the page: %v", ws.view.key, err)
		if !ws.closed && !p.ended {
			p.send(map[string]any{"t": "ring", "view": ws.view.id, "id": ws.id, "error": err.Error()})
		}
		return
	}
	c.audioStream(s)
	ws.stream = s.ID
	if ws.closed || p.ended {
		c.controlAudio(s.ID, ui.OpStop, nil)
		return
	}
	if err := p.sendFile(map[string]any{"t": "ring", "view": ws.view.id, "id": ws.id}, files[0]); err != nil {
		c.log.Printf("web view %s: the ring of %s not handed over: %v", ws.view.key, s.ID, err)
		delete(p.sounds, ws.id)
		c.controlAudio(s.ID, ui.OpStop, nil)
		return
	}
	c.appLogf(p.app, "web view %s: the page's sound plays as %s", ws.view.key, streamName(s))
}

// webSoundClose: phone-webview says the sound is over (its ring given
// back, its sink gone, the page left, the view closed).
func (c *Core) webSoundClose(p *webProc, id int) {
	ws := p.sounds[id]
	if ws == nil {
		return
	}
	delete(p.sounds, id)
	ws.closed = true
	if ws.stream == "" {
		return
	}
	stream := ws.stream
	time.AfterFunc(webSoundDrain, func() {
		c.Post(func() {
			if _, playing := c.streams[stream]; playing {
				c.controlAudio(stream, ui.OpStop, nil)
			}
		})
	})
}

// endWebSounds stops the sounds of p's view wv (nil: all of p's) at once.
func (c *Core) endWebSounds(p *webProc, wv *webView, why string) {
	for id, ws := range p.sounds {
		if wv != nil && ws.view != wv {
			continue
		}
		delete(p.sounds, id)
		ws.closed = true
		if ws.stream != "" {
			c.log.Printf("web view %s: the page's sound %s stopped: %s", ws.view.key, ws.stream, why)
			c.controlAudio(ws.stream, ui.OpStop, nil)
		}
	}
}

// mediaTitle names a media stream in the media controls: a page's by its
// site with the app it plays in beside it, any other by its own name.
func (c *Core) mediaTitle(s audio.Stream) string {
	for _, p := range c.webprocs {
		for _, ws := range p.sounds {
			if ws.stream == s.ID {
				return tr.T("%s (%s)", s.Name, p.app.M.Name)
			}
		}
	}
	return s.Name
}

func (p *webProc) sendFile(v any, f *os.File) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, _, err = p.ctl.WriteMsgUnix(raw, syscall.UnixRights(int(f.Fd())), nil)
	return err
}
