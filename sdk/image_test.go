package sdk

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"io"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/media/thumbhash"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
	"golang.org/x/sys/unix"
)

// PutImage sends image.put with one file: a memfd sealed against any
// change holding the bytes, and nothing else; the answer reaches done on
// the dispatch goroutine. DropImage names the picture.
func TestPutImage(t *testing.T) {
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
	got := make(chan ui.ImageInfo, 1)
	a.OnStart = func(string) {
		a.PutImage("p1", []byte("picture bytes"), "chat", func(info ui.ImageInfo, err error) {
			if err != nil {
				t.Errorf("done: %v", err)
			}
			got <- info
			a.DropImage("p1")
		})
	}
	go func() { _ = a.Run() }()
	var m ui.Msg
	for m.T != ui.MsgHello {
		if err := shell.Recv(&m); err != nil {
			t.Fatal(err)
		}
	}
	_ = shell.Send(ui.Msg{T: ui.MsgStart})
	m = ui.Msg{}
	if err := shell.Recv(&m); err != nil || m.T != ui.MsgReq || m.Cap != ui.CapImagePut || m.FDs != 1 {
		t.Fatalf("%+v %v", m, err)
	}
	var args ui.ImagePutArgs
	if err := json.Unmarshal(m.Args, &args); err != nil || args != (ui.ImagePutArgs{ID: "p1", Screen: "chat"}) {
		t.Fatalf("%s %v", m.Args, err)
	}
	files := shell.TakeFiles(1)
	if len(files) != 1 {
		t.Fatal("no file with the request")
	}
	f := files[0]
	defer f.Close()
	seals, err := unix.FcntlInt(f.Fd(), unix.F_GET_SEALS, 0)
	if want := unix.F_SEAL_SHRINK | unix.F_SEAL_GROW | unix.F_SEAL_WRITE | unix.F_SEAL_SEAL; err != nil || seals&want != want {
		t.Fatalf("seals %#x, %v", seals, err)
	}
	raw, _ := io.ReadAll(f)
	if string(raw) != "picture bytes" {
		t.Fatalf("%q", raw)
	}
	data, _ := json.Marshal(ui.ImageInfo{ID: "p1", W: 3, H: 2, Mime: "image/png"})
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: data})
	select {
	case info := <-got:
		if info.W != 3 || info.H != 2 {
			t.Fatalf("%+v", info)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no answer")
	}
	var drop ui.Msg
	if err := shell.Recv(&drop); err != nil || drop.Cap != ui.CapImageDrop || drop.FDs != 0 || !bytes.Contains(drop.Args, []byte(`"p1"`)) {
		t.Fatalf("%+v %v", drop, err)
	}
}

// Thumb is the picture's ThumbHash and its size.
func TestThumb(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 640, 480))
	for i := 0; i < 640*480; i++ {
		img.Set(i%640, i/640, color.NRGBA{R: uint8(i % 640 / 3), G: 90, B: uint8(i / 640 / 2), A: 255})
	}
	th := Thumb(img)
	raw, err := base64.StdEncoding.DecodeString(th.Hash)
	if err != nil || th.W != 640 || th.H != 480 || len(raw) > 32 {
		t.Fatalf("%+v %v", th, err)
	}
	if _, err := thumbhash.Parse(raw); err != nil {
		t.Fatal(err)
	}
}
