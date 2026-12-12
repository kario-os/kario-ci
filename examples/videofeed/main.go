// Streaming Video Sample, a sample third-party app that plays a video
// while it downloads, as a chat client plays a video message: video.open
// with the app's own file and the byte ranges that have arrived
// (22-developer-api.md §4.6). Its stand-in network copies the clip
// packaged with it (clip.webm) into a file in its data directory, a piece
// each tick while the network is on (N switches it): the start arrives
// before the player opens, the rest only once the network is on. The
// system's player reads the file within those ranges, waits where they
// end and says which byte it needs (the video event's need), and the
// downloader fetches from there next, as Telegram's does after a seek.
// OK plays and pauses, → goes 5 s on.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

const (
	preload = 128 << 10 // what has arrived when the player opens
	piece   = 32 << 10  // what the network brings a tick
	tick    = 100 * time.Millisecond
)

type feed struct {
	app     *sdk.App
	server  []byte   // the clip as the server has it
	file    *os.File // the download
	have    [][2]int64
	next    int64 // where the downloader fetches next
	net     bool
	st      ui.VideoState
	opening bool
	ticker  *time.Ticker // while the video plays or downloads
	ticks   int
}

func main() {
	log.SetFlags(0)
	app, err := sdk.New()
	if err != nil {
		log.Fatal(err)
	}
	f := &feed{app: app}
	app.OnStart = func(string) { app.Reset(f.screen()) }
	app.OnAction = func(e sdk.ActionEvent) {
		switch e.Action {
		case "start":
			f.start()
		case "toggle":
			switch f.st.State {
			case ui.PlayPaused:
				f.control(ui.OpResume, 0)
			case ui.PlayEnded:
				f.control(ui.OpSeek, 0)
			default:
				f.control(ui.OpPause, 0)
			}
		case "fwd5":
			f.control(ui.OpSeek, f.st.PosMS+5000)
		case "net":
			f.net = !f.net
		}
		f.tick()
		app.Update(f.screen())
	}
	app.OnEvent = func(name, value string) {
		if name != ui.EventVideo {
			return
		}
		var st ui.VideoState
		if json.Unmarshal([]byte(value), &st) != nil || st.Player != f.st.Player {
			return
		}
		f.st = st
		if st.Need != nil {
			f.next = *st.Need
		}
		f.tick()
		app.Update(f.screen())
	}
	if err := app.Run(); err != nil {
		log.Print(err)
	}
}

// start downloads the start of the clip and opens the player on it.
func (f *feed) start() {
	if f.opening || f.st.Player != "" {
		return
	}
	server, err := os.ReadFile("clip.webm")
	if err == nil {
		f.file, err = os.Create(filepath.Join(f.app.DataDir, "video.webm"))
	}
	if err != nil {
		f.st.State, f.st.Error = ui.PlayFailed, err.Error()
		return
	}
	f.server, f.have, f.next, f.opening = server, nil, 0, true
	f.fetch(preload)
	args := ui.VideoArgs{Size: int64(len(server)), Ranges: f.have}
	go func() {
		var st ui.VideoState
		err := f.app.CallWithFile(ui.CapVideoOpen, args, f.file, &st)
		f.app.Post(func() {
			f.opening = false
			if err != nil {
				st = ui.VideoState{State: ui.PlayFailed, Error: sdk.Reason(err)}
			}
			f.st = st
			f.tick()
			f.app.Update(f.screen())
		})
	}()
}

// arrived is how much of the clip has arrived, and whether all of it.
func (f *feed) arrived() (int64, bool) {
	var n int64
	for _, r := range f.have {
		n += r[1] - r[0]
	}
	return n, n == int64(len(f.server))
}

// fetch brings up to n bytes from next on, as a ranged request would, to
// the end of the gap next is in; the next fetch starts at the first byte
// still missing after them.
func (f *feed) fetch(n int64) {
	end := min(f.next+n, int64(len(f.server)))
	for _, r := range f.have {
		if r[0] > f.next {
			end = min(end, r[0])
		}
	}
	if end > f.next {
		if _, err := f.file.WriteAt(f.server[f.next:end], f.next); err != nil {
			log.Printf("download: %v", err)
			return
		}
		f.have = join(append(f.have, [2]int64{f.next, end}))
	}
	f.next = end
	for _, r := range f.have {
		if r[0] <= f.next && f.next < r[1] {
			f.next = r[1]
		}
	}
	if f.next >= int64(len(f.server)) && len(f.have) > 0 {
		f.next = 0
		if f.have[0][0] == 0 {
			f.next = f.have[0][1]
		}
	}
}

// join sorts ranges and joins those that touch.
func join(rs [][2]int64) [][2]int64 {
	for i := 1; i < len(rs); i++ {
		for j := i; j > 0 && rs[j][0] < rs[j-1][0]; j-- {
			rs[j], rs[j-1] = rs[j-1], rs[j]
		}
	}
	out := rs[:0]
	for _, r := range rs {
		if len(out) > 0 && r[0] <= out[len(out)-1][1] {
			out[len(out)-1][1] = max(out[len(out)-1][1], r[1])
			continue
		}
		out = append(out, r)
	}
	return out
}

// tick runs the network and the position's reading while there is a
// player that has not ended, or a download that has not.
func (f *feed) tick() {
	_, all := f.arrived()
	done := f.st.State == ui.PlayEnded || f.st.State == ui.PlayFailed
	switch {
	case f.ticker == nil && f.st.Player != "" && (!done || !all):
		t := time.NewTicker(tick)
		f.ticker = t
		go func() {
			for range t.C {
				f.app.Post(f.onTick)
			}
		}()
	case f.ticker != nil && (f.st.Player == "" || done && all):
		f.ticker.Stop()
		f.ticker = nil
	}
}

// onTick: the network brings a piece and the player hears of it; the
// position is read every half second.
func (f *feed) onTick() {
	f.ticks++
	if _, all := f.arrived(); f.net && !all {
		f.fetch(piece)
		f.control(ui.OpRanges, 0)
	} else if f.ticks%5 == 0 {
		f.control(ui.OpState, 0)
	}
	f.tick()
}

func (f *feed) control(op string, atMS int64) {
	player := f.st.Player
	if player == "" {
		return
	}
	var st ui.VideoState
	f.app.Go(ui.CapVideoControl, ui.VideoArgs{Player: player, Op: op, AtMS: atMS, Ranges: f.have}, &st, func(err error) {
		if err != nil || f.st.Player != player {
			return
		}
		f.st = st
		if st.Need != nil {
			f.next = *st.Need
		}
		f.app.Update(f.screen())
	})
}

func clock(ms int64) string {
	return fmt.Sprintf("%d:%02d", ms/60000, ms/1000%60)
}

func (f *feed) screen() ui.Screen {
	s := ui.Screen{ID: "main", Title: tr.T("Streaming Video Sample"), Layout: ui.LayoutCenter,
		Actions: []ui.Action{{ID: "net", Label: tr.T("Network on or off"), Key: "n"}}}
	st := f.st
	if st.Player == "" && st.State != ui.PlayFailed {
		label := tr.T("Download and play")
		if f.opening {
			label = tr.T("Opening…")
		}
		s.Body = append(s.Body, sdk.Button("start", label, "start"))
		return s
	}
	toggle := ui.Action{ID: "toggle", Label: tr.T("Pause"), Primary: true}
	status := tr.T("Playing")
	switch st.State {
	case ui.PlayPaused:
		toggle.Label, status = tr.T("Play"), tr.T("Paused")
	case ui.PlayBuffering:
		status = tr.T("Buffering")
	case ui.PlayEnded:
		toggle.Label, status = tr.T("Replay"), tr.T("Finished")
	case ui.PlayFailed:
		status = tr.T("Cannot play: %s", st.Error)
	}
	frac := 0.0
	if st.DurMS > 0 {
		frac = float64(st.PosMS) / float64(st.DurMS)
	}
	n, _ := f.arrived()
	pct := 0
	if len(f.server) > 0 {
		pct = int(n * 100 / int64(len(f.server)))
	}
	netState := tr.T("Network paused (N goes on)")
	if f.net {
		netState = tr.T("Network on (N pauses)")
	}
	s.Body = append(s.Body,
		ui.Node{Kind: ui.KindMedia, ID: "video", Stream: st.Stream, Rows: 8, A11yLabel: status, Actions: []ui.Action{toggle,
			{ID: "fwd5", Label: tr.T("Forward 5 s"), Key: "right"}}},
		sdk.Progress(clock(st.PosMS)+" / "+clock(st.DurMS), frac, status),
		sdk.Text(tr.T("Arrived: %d%%", pct)),
		sdk.Styled(ui.StyleDim, netState))
	if st.Need != nil {
		s.Body = append(s.Body, sdk.Styled(ui.StyleAccent, tr.T("The player waits for byte %d", *st.Need)))
	}
	return s
}
