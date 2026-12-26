package mediad

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/media/codecs"
	"github.com/kario-os/kario/media/testmedia"
	"github.com/kario-os/kario/media/testmedia/testmediatest"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

// TestPhoneVideoFormats: mediad plays each video format phones play
// (media/testmedia's clips; 11-platform-architecture.md §18.1): the probe
// reads its size and sound and gives a still, and a player's decoder
// sends sound and pictures. Where the image leaves the patented formats
// out (media/codecs), a picture in one is refused as a format the device
// does not decode, and sound in one plays as none.
func TestPhoneVideoFormats(t *testing.T) {
	dir, clips := testmediatest.For(t)
	s := &server{started: time.Now(), streams: map[string]media.Source{}, players: map[string]*player{}}
	open := func(name string) *os.File {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	probe := func(name string) (probeInfo, []byte, error) {
		res, err := s.handlePlayer("player.probe", nil, []*os.File{open(name)})
		if err != nil {
			return probeInfo{}, nil, err
		}
		fr, ok := res.(wire.Files)
		if !ok {
			return res.(probeInfo), nil, nil
		}
		head := make([]byte, 4)
		for _, f := range fr.Files {
			f.Read(head)
			f.Close()
		}
		return fr.Result.(probeInfo), head, nil
	}
	for _, c := range clips {
		if !c.IsVideo() {
			continue
		}
		t.Run(c.Name, func(t *testing.T) {
			info, head, err := probe(c.Name)
			if err != nil {
				t.Fatal(err)
			}
			if info.W != c.Width || info.H != c.Height || !info.Sound || info.Dur < testmedia.Seconds-0.5 || !bytes.Equal(head, []byte("\x89PNG")) {
				t.Fatalf("probe %+v, still %q", info, head)
			}
			ringFile, err := audio.NewRingFile("test", audio.Rate*2)
			if err != nil {
				t.Fatal(err)
			}
			defer ringFile.Close()
			mixer, err := audio.MapRing(ringFile)
			if err != nil {
				t.Fatal(err)
			}
			defer mixer.Close()
			fd, err := syscall.Dup(int(ringFile.Fd()))
			if err != nil {
				t.Fatal(err)
			}
			args, _ := json.Marshal(playerArgs{App: "t", Title: c.Format, MaxW: c.Width, MaxH: c.Height})
			res, err := s.handlePlayer("player.open", args, []*os.File{open(c.Name), os.NewFile(uintptr(fd), "ring")})
			if err != nil {
				t.Fatal(err)
			}
			st := res.(playerState)
			defer func() {
				cl, _ := json.Marshal(playerArgs{Player: st.ID})
				s.handlePlayer("player.close", cl, nil)
			}()
			buf := make([]int16, audio.Rate/4)
			got := 0
			frame := media.NewFrame(st.W, st.H)
			p := s.players[st.ID]
			shown := false
			for end := time.Now().Add(15 * time.Second); (got < len(buf) || !shown) && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
				got += mixer.Read(buf[got:])
				s.streams[st.ID](0, frame)
				p.mu.Lock()
				shown = p.cur != nil
				state := p.stateLocked()
				p.mu.Unlock()
				if state.State == "failed" {
					t.Fatalf("player failed: %s", state.Error)
				}
			}
			if got < len(buf) || !shown {
				t.Fatalf("%d of %d samples of sound, picture %v", got, len(buf), shown)
			}
		})
	}
	defer codecs.Pretend(nil)()
	for _, c := range clips {
		if !c.IsVideo() {
			continue
		}
		info, _, err := probe(c.Name)
		switch {
		case codecs.IsPatented(c.Video):
			if err == nil || !strings.HasPrefix(err.Error(), svc.MediaErrNoCodec+": "+c.Video) {
				t.Errorf("%s without the patented formats: %+v, %v", c.Name, info, err)
			}
		case err != nil:
			t.Errorf("%s without the patented formats: %v", c.Name, err)
		case info.Sound == codecs.IsPatented(c.Audio):
			t.Errorf("%s without the patented formats: sound %v", c.Name, info.Sound)
		}
	}
}
