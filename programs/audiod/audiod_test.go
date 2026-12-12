package audiod

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/hifi"
	"github.com/kario-os/kario/svc"
)

func wav(t testing.TB, rate, frames int) string {
	t.Helper()
	le := binary.LittleEndian
	b := make([]byte, 44+4*frames)
	copy(b, "RIFF")
	le.PutUint32(b[4:], uint32(36+4*frames))
	copy(b[8:], "WAVEfmt ")
	le.PutUint32(b[16:], 16)
	le.PutUint16(b[20:], 1)
	le.PutUint16(b[22:], 2)
	le.PutUint32(b[24:], uint32(rate))
	le.PutUint32(b[28:], uint32(rate*4))
	le.PutUint16(b[32:], 4)
	le.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	le.PutUint32(b[40:], uint32(4*frames))
	p := filepath.Join(t.TempDir(), "a.wav")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// Music alone goes to the sink at its own format; with a notification
// sounding the mixer plays; a file sink only ever takes the mixer.
func TestSoloAndBack(t *testing.T) {
	m := audio.NewMixer()
	m.SetVolume(audio.Media, 1)
	s, err := hifi.Open(hifi.Spec{Path: wav(t, 44100, 44100), Media: "music:a.wav", Label: "WAV 16/44.1"}, hifi.Options{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := m.Play("com.phone.music", "a", audio.Media, s)
	null := &nullSink{}
	solo := func(out sink) bool { return newPlayer(m, out, nil, &recordings{}).solo() }
	if !solo(null) {
		t.Fatal("music alone should go past the mixer")
	}
	if p := null.plan; p.Mode != hifi.ModePCM || p.Format != "S16_LE" || p.Rate != 44100 || !p.BitPerfect {
		t.Fatalf("plan %v", p)
	}
	if out := m.State()[0].Output; !strings.Contains(out, "bit-perfect") || m.State()[0].Media != "music:a.wav" {
		t.Fatalf("state %+v", m.State()[0])
	}
	m.SetChannels(true, 0)
	if solo(null) {
		t.Fatal("mono audio needs the mixer")
	}
	m.SetChannels(false, 0)
	m.Play("system", "notify", audio.Notify, audio.SystemTones["notify"]())
	if solo(null) {
		t.Fatal("a notification needs the mixer")
	}
	f, err := newFileSink(filepath.Join(t.TempDir(), "out.wav"))
	if err != nil {
		t.Fatal(err)
	}
	if solo(f) {
		t.Fatal("a WAV file takes only the mixer's output")
	}
	m.Control(st.ID, "stop")
}

// A track hifi.Open refuses is logged with the app, the shell's ref for
// the track and the kind of refusal, never the path or the file's name the
// error carries; once a minute for the same app, track and reason. audiod
// logged nothing of it.
func TestMusicOpenRefusalLogged(t *testing.T) {
	b := logged(t)
	d := &daemon{m: audio.NewMixer(), rec: &recordings{}}
	dir := filepath.Join(t.TempDir(), "Music")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	damaged := filepath.Join(dir, "Secret Song.flac")
	if err := os.WriteFile(damaged, []byte("not a FLAC file"), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(wav(t, 44100, 100))
	if err != nil {
		t.Fatal(err)
	}
	binary.LittleEndian.PutUint16(raw[20:], 0x55) // MP3 in a WAV file
	mp3InWAV := filepath.Join(dir, "Secret Song.wav")
	if err := os.WriteFile(mp3InWAV, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	asks := []struct{ path, ref, line string }{
		{"/home/u/Music/Secret Song.flac", "1a2b3c4d", "music 1a2b3c4d not opened: cannot read the file: no such file or directory"},
		{damaged, "5e6f7a8b", "music 5e6f7a8b not opened: the decoder failed"},
		{mp3InWAV, "9c0d1e2f", "music 9c0d1e2f not opened: not a format this phone plays"},
		{"/home/u/Music/Secret Song.flac", "", "music ? not opened: cannot read the file: no such file or directory"},
	}
	for i, ask := range asks {
		params, _ := json.Marshal(map[string]any{"app": "com.test.player", "name": "Secret Song", "category": audio.Media,
			"track": map[string]string{"path": ask.path, "media": "music:Music/Secret Song.flac", "ref": ask.ref}})
		for range 3 {
			if _, err := d.handle(svc.AudioPlay, params); err == nil {
				t.Fatalf("%s played", ask.path)
			}
		}
		var got []string
		for _, l := range lines(b) {
			if strings.Contains(l, "not opened") {
				got = append(got, l)
			}
		}
		if len(got) != i+1 {
			t.Fatalf("%d refusals logged for %d tracks asked for three times each:\n%s", len(got), i+1, b)
		}
		if want := "phone-audiod: com.test.player: " + ask.line; !strings.HasSuffix(got[i], want) {
			t.Errorf("logged as %q, want %q", got[i], want)
		}
	}
	for _, s := range []string{"Secret", "Song", "Music", ".flac", ".wav", "home", "/u/"} {
		if strings.Contains(b.String(), s) {
			t.Errorf("the log has %q:\n%s", s, b)
		}
	}
}

func TestSinks(t *testing.T) {
	if s, err := openSink("alsa:hw:1,0"); err != nil || s.(*alsaSink).hw() != "hw:1,0" || s.(*alsaSink).card() != "1" {
		t.Fatalf("%v %v", s, err)
	}
	if s, _ := openSink("alsa"); s.(*alsaSink).hw() != "hw:0,0" {
		t.Fatal(s.Name())
	}
	if _, err := openSink("pulse"); err == nil {
		t.Fatal("unknown sink accepted")
	}
}
