package sdk

import (
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// CallWithFile sends the file with its request (the app's own video for
// video.open) and returns the answer; the app keeps its file.
func TestCallWithFile(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	shell := wire.New(os.NewFile(uintptr(fds[1]), "shell"))
	defer shell.Close()
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	a, err := New()
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = a.Run() }()
	path := filepath.Join(t.TempDir(), "video")
	if err := os.WriteFile(path, []byte("own video"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got := make(chan error, 1)
	var st ui.VideoState
	go func() {
		got <- a.CallWithFile(ui.CapVideoOpen, ui.VideoArgs{Size: 9, Ranges: [][2]int64{{0, 9}}}, f, &st)
	}()
	var m ui.Msg
	for m.T != ui.MsgReq {
		if err := shell.Recv(&m); err != nil {
			t.Fatal(err)
		}
	}
	files := shell.TakeFiles(m.FDs)
	if m.Cap != ui.CapVideoOpen || m.FDs != 1 || len(files) != 1 {
		t.Fatalf("the request %+v came with %d files", m, len(files))
	}
	raw, _ := io.ReadAll(files[0])
	files[0].Close()
	if string(raw) != "own video" {
		t.Fatalf("the file holds %q", raw)
	}
	if err := shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: []byte(`{"player":"play1","state":"buffering","need":7}`)}); err != nil {
		t.Fatal(err)
	}
	if err := <-got; err != nil || st.Player != "play1" || st.Need == nil || *st.Need != 7 {
		t.Fatalf("answered %+v, %v", st, err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatalf("the app's file was closed: %v", err)
	}
}
