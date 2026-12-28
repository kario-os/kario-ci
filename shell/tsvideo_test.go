package shell

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/jsrt"
	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

// standInDecoderEnv makes the test binary an ffmpeg for phone-mediad
// (standInDecoder, from TestMain), as programs/mediad's tests have one:
// pictures come only as the video's bytes do.
const standInDecoderEnv = "KARIO_SHELL_TEST_DECODER"

// standInPictureBytes: the stand-in writes a picture for every this many
// bytes it reads.
const standInPictureBytes = 16 << 10

// standInDecoder is that ffmpeg, its runs noted in dir: it copies what it
// reads of its input (fd 3) into a file of its own (<pid>.data), notes its
// arguments (<pid>.args) and its pid (runs), and writes a picture of the
// size its scale filter says for every standInPictureBytes it reads.
func standInDecoder(dir string) int {
	args := os.Args[1:]
	run := filepath.Join(dir, strconv.Itoa(os.Getpid()))
	_ = os.WriteFile(run+".args", []byte(strings.Join(args, "\n")), 0o600)
	w, h := 16, 16
	for i, a := range args {
		if k := strings.LastIndex(a, "scale="); i > 0 && args[i-1] == "-vf" && k >= 0 {
			fmt.Sscanf(a[k:], "scale=%d:%d", &w, &h)
		}
	}
	out, err := os.Create(run + ".data")
	if err != nil {
		return 2
	}
	defer out.Close()
	runs, err := os.OpenFile(filepath.Join(dir, "runs"), os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return 2
	}
	fmt.Fprintln(runs, os.Getpid())
	runs.Close()
	in := os.NewFile(3, "input")
	pic := make([]byte, w*h*3)
	buf := make([]byte, 4096)
	for read := 0; ; {
		n, err := in.Read(buf)
		_, _ = out.Write(buf[:n])
		for k := read / standInPictureBytes; k < (read+n)/standInPictureBytes; k++ {
			if _, err := os.Stdout.Write(pic); err != nil {
				return 0
			}
		}
		read += n
		if err != nil {
			return 0
		}
	}
}

// tsVideoApp opens the video its deep link holds ("<cut> <hex>") from a
// MemFile it has written up to byte cut, and writes the rest into it,
// sealed, once the player waits at cut. Its page's title says what it did
// and the player's states as they came (<state>@<byte needed>); its page
// shows the video.
const tsVideoApp = `import * as kario from "kario";

const hex = (s) => Uint8Array.from(s.match(/../g) ?? [], (h) => parseInt(h, 16));
const seen = [];
let file, video, cut, player, stream;
let rest = false;
const show = () =>
  kario.update({ id: "main", title: seen.join(" "), body: stream ? [{ kind: "media", stream }] : [{ kind: "text", text: "opening" }] });

kario.on("start", async (arg) => {
  kario.reset({ id: "main", title: "opening", body: [{ kind: "text", text: "opening" }] });
  try {
    const [at, bytes] = arg.split(" ");
    cut = Number(at);
    video = hex(bytes);
    file = kario.memFile();
    file.write(video.subarray(0, cut));
    seen.push("wrote " + file.size);
    const st = await kario.call("video.open", { size: video.length, ranges: [[0, cut]] }, { files: [file] });
    ({ player, stream } = st);
    seen.push("opened " + st.state);
  } catch (e) {
    seen.push("open: " + e.name + " " + e.message);
  }
  show();
});

kario.on("event", async (name, value) => {
  if (name !== "video") return;
  const st = JSON.parse(value);
  seen.push(st.state + (st.need === undefined ? "" : "@" + st.need));
  show();
  if (st.state === "buffering" && st.need === cut && !rest) {
    rest = true;
    file.write(video.subarray(cut));
    file.seal();
    try {
      await kario.call("video.control", { player, op: "ranges", ranges: [[0, video.length]] });
      seen.push("rest " + file.size + " " + file.sealed);
    } catch (e) {
      seen.push("ranges: " + e.message);
    }
    show();
  }
  if (st.state === "ended" || st.state === "failed") file.close();
});
`

// A TypeScript app hands video.open its own video in a MemFile it has
// written part of (kario.memFile, 22-developer-api.md §4.6), on
// kario-jsrt, to phone-mediad as the device runs them: the player starts
// on what has arrived and waits at the first byte that has not, the app
// hears so (the video event: buffering, that byte), writes the rest into
// the same file, seals it, says it has arrived (video.control's ranges),
// and the video plays to its end. The decoder (a stand-in ffmpeg) is the
// one run started before the end, fed through a pipe, and reads the whole
// video, the bytes written after the hand-over too. The Shell keeps no
// descriptor of the app's file.
func TestTSAppVideoFromAMemFile(t *testing.T) {
	if !alone(t) {
		return
	}
	if os.Geteuid() == 0 {
		t.Skip("the app and the decoder run without phone-sandbox, which root refuses")
	}
	samples, _ := filepath.Glob(filepath.Join("..", "examples", "videos", "*.webm"))
	if len(samples) == 0 {
		t.Fatal("no sample video in examples/videos")
	}
	video, err := os.ReadFile(samples[0])
	if err != nil {
		t.Fatal(err)
	}
	cut := len(video) * 2 / 5
	root := t.TempDir()
	apps, bin, tools, ffmpeg, decoded := filepath.Join(root, "apps"), filepath.Join(root, "bin"), filepath.Join(root, "tools"),
		filepath.Join(root, "ffmpeg"), filepath.Join(root, "decoded")
	for _, d := range []string{filepath.Join(apps, "tsvideo"), bin, tools, ffmpeg, decoded} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(jsrtBin(t), filepath.Join(bin, jsrt.Program)); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"manifest.json": `{"id":"test.tsvideo","name":"tsvideo","runtime":"js"}`, jsrt.DefaultMain: tsVideoApp} {
		if err := os.WriteFile(filepath.Join(apps, "tsvideo", name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mediad := filepath.Join(tools, "phone-mediad")
	if out, err := exec.Command("go", "build", "-o", mediad, "github.com/kario-os/kario/cmd/phone-mediad").CombinedOutput(); err != nil {
		t.Fatalf("go build cmd/phone-mediad: %v\n%s", err, out)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ffmpeg, "ffmpeg"), []byte("#!/bin/sh\nexec '"+self+"' \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run, err := os.MkdirTemp("", "tsvideo-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })

	mlog, err := os.Create(filepath.Join(root, "mediad.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer mlog.Close()
	cmd := exec.Command(mediad, "--run-dir", run)
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return k == "PATH" || k == "RUNTIME_DIRECTORY" || k == "NOTIFY_SOCKET"
	}), "PATH="+ffmpeg+string(os.PathListSeparator)+os.Getenv("PATH"), standInDecoderEnv+"="+decoded)
	cmd.Stdout, cmd.Stderr = mlog, mlog
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := StartProcess(cmd); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	logs := func() string {
		m, _ := os.ReadFile(mlog.Name())
		app, _ := os.ReadFile(filepath.Join(run, "test.tsvideo.log"))
		return "phone-mediad:\n" + string(m) + "\nthe app:\n" + string(app)
	}
	for _, s := range []string{svc.MediadSock, svc.MediadFramesSock} {
		for end := time.Now().Add(raceScale * 20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(run, s)); err == nil {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("no %s; %s", s, logs())
			}
		}
	}
	go wire.Serve(filepath.Join(run, svc.AudiodSock), refuseAll("audiod: 32 streams open"))

	c, err := New(Config{W: 40, H: 24, AppsDir: apps, AppBinDir: bin, RunDir: run, StateDir: filepath.Join(root, "state"), Log: testLog(t), FreezeAfter: -1})
	if err != nil {
		t.Fatal(err)
	}
	runLoop(t, c)
	var a *App
	_ = c.onLoop(func() error {
		a = c.appByID("test.tsvideo")
		c.Launch(a, strconv.Itoa(cut)+" "+hex.EncodeToString(video))
		return nil
	})
	// Its frames drawn, as the screen draws them while the page shows it,
	// the player goes on (mediad's frame loop moves it).
	var sub *media.Sub
	defer func() {
		if sub != nil {
			sub.Close()
		}
	}()
	var got string
	for end := time.Now().Add(raceScale * 60 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		stream := ""
		_ = c.onLoop(func() error {
			got = title(a)
			for id, p := range c.players {
				if p.app == a && p.own {
					stream = id
				}
			}
			return nil
		})
		if sub == nil && stream != "" {
			if sub, err = media.Subscribe(filepath.Join(run, svc.MediadFramesSock), stream, 32, 18, nil); err != nil {
				t.Fatal(err)
			}
		}
		if strings.HasSuffix(got, " ended") || strings.Contains(got, "failed") || strings.Contains(got, ": ") {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("title %q; %s", got, logs())
		}
	}
	waited, rest := fmt.Sprintf(" buffering@%d ", cut), fmt.Sprintf(" rest %d true", len(video))
	w, r := strings.Index(got, waited), strings.Index(got, rest)
	if !strings.HasPrefix(got, fmt.Sprintf("wrote %d opened playing ", cut)) || w < 0 || r < w || !strings.HasSuffix(got, " ended") {
		t.Fatalf("title %q: want it to have waited at byte %d, had the rest and ended; %s", got, cut, logs())
	}
	raw, _ := os.ReadFile(filepath.Join(decoded, "runs"))
	pids := strings.Fields(string(raw))
	if len(pids) != 1 {
		t.Fatalf("the decoder ran %d times, want once; %s", len(pids), logs())
	}
	data, _ := os.ReadFile(filepath.Join(decoded, pids[0]+".data"))
	args, _ := os.ReadFile(filepath.Join(decoded, pids[0]+".args"))
	if !bytes.Equal(data, video) || !slices.Contains(strings.Split(string(args), "\n"), "pipe:3") {
		t.Fatalf("the decoder read %d bytes of the video's %d (equal %v) with %q", len(data), len(video), bytes.Equal(data, video), args)
	}
	if n := namedMemfds(t, "kario-file"); n > 0 {
		t.Errorf("the Shell holds %d descriptors of the app's MemFile", n)
	}
}
