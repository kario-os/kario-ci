package sdk

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// imageFDs counts this process's descriptors of PutImage's memfds: the
// app's and, until it closes them, the test Shell's.
func imageFDs(t *testing.T) int {
	t.Helper()
	ents, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Skip(err)
	}
	n := 0
	for _, e := range ents {
		if l, err := os.Readlink("/proc/self/fd/" + e.Name()); err == nil && strings.HasPrefix(l, "/memfd:kario-image") {
			n++
		}
	}
	return n
}

// pages takes the page messages next, "reset main" for a reset of main.
func (r *orderRig) pages(want ...string) {
	r.t.Helper()
	for _, w := range want {
		m := r.recv()
		got := m.T
		if m.Screen != nil {
			got += " " + m.Screen.ID
		}
		if got != w {
			r.t.Fatalf("got %s (%s), want %s", got, m.Cap, w)
		}
	}
}

// put takes the next message, which must be an image.put of p with one
// file holding data; the Shell's copy of the file is closed.
func (r *orderRig) put(p ui.ImagePutArgs, data string) ui.Msg {
	r.t.Helper()
	m := r.recv()
	var args ui.ImagePutArgs
	if m.T != ui.MsgReq || m.Cap != ui.CapImagePut || json.Unmarshal(m.Args, &args) != nil || args != p {
		r.t.Fatalf("got %s %s %s, want %s %+v", m.T, m.Cap, m.Args, ui.CapImagePut, p)
	}
	files := r.shell.TakeFiles(m.FDs)
	for _, f := range files {
		defer f.Close()
	}
	if len(files) != 1 {
		r.t.Fatalf("%s %s with %d files", m.Cap, m.Args, len(files))
	}
	if raw, err := io.ReadAll(io.NewSectionReader(files[0], 0, 16<<20)); err != nil || string(raw) != data {
		r.t.Fatalf("%s %s: the file holds %d bytes (%v), want %d", m.Cap, m.Args, len(raw), err, len(data))
	}
	return m
}

// req takes the next message, which must be a request for capName.
func (r *orderRig) req(capName string) ui.Msg {
	r.t.Helper()
	m := r.recv()
	if m.T != ui.MsgReq || m.Cap != capName {
		r.t.Fatalf("got %s %s %s, want %s", m.T, m.Cap, m.Args, capName)
	}
	for _, f := range r.shell.TakeFiles(m.FDs) {
		f.Close()
	}
	return m
}

// hangUp closes the Shell's end of the connection and waits for Run.
func (r *orderRig) hangUp() {
	r.t.Helper()
	r.shell.Close()
	select {
	case <-r.ran:
	case <-time.After(5 * time.Second):
		r.t.Fatal("Run did not return in 5s")
	}
}

func putAnswer(req ui.Msg, w int) ui.Msg {
	var args ui.ImagePutArgs
	_ = json.Unmarshal(req.Args, &args)
	data, _ := json.Marshal(ui.ImageInfo{ID: args.ID, W: w, H: 1, Mime: "image/png"})
	return ui.Msg{T: ui.MsgRes, Req: req.Req, OK: true, Data: data}
}

// A new Shell knows none of the pictures put before (MsgResync): the SDK
// puts each again from its memfd, with its ID and page, in the order put,
// after the pages and before OnResync; done does not run for that. It
// keeps a descriptor of each memfd, no more, and none once the
// connection has ended.
func TestPicturesPutAgainAfterAResync(t *testing.T) {
	before := imageFDs(t)
	r := newOrderRig(t)
	r.a.OnResync = func() { r.a.Toast("resynced") }
	pics := []ui.ImagePutArgs{{ID: "a", Screen: "chat"}, {ID: "b"}, {ID: "c", Screen: "main"}}
	r.a.Post(func() {
		r.a.Reset(ui.Screen{ID: "main"})
		r.a.Push(ui.Screen{ID: "chat"})
		for _, p := range pics {
			r.a.PutImage(p.ID, []byte("bytes of "+p.ID), p.Screen, func(info ui.ImageInfo, err error) {
				r.heard <- fmt.Sprintf("done %s %d %v", p.ID, info.W, err)
			})
		}
	})
	r.pages("reset main", "push chat")
	for _, p := range pics {
		r.write(putAnswer(r.put(p, "bytes of "+p.ID), 1))
	}
	for _, p := range pics {
		if got, want := r.next(), "done "+p.ID+" 1 <nil>"; got != want {
			t.Fatalf("ran %q, want %q", got, want)
		}
	}
	if n := imageFDs(t) - before; n != len(pics) {
		t.Fatalf("%d descriptors of the pictures' memfds held, want %d", n, len(pics))
	}
	r.write(ui.Msg{T: ui.MsgResync})
	r.pages("reset main", "push chat")
	var answers []ui.Msg
	for _, p := range pics {
		answers = append(answers, putAnswer(r.put(p, "bytes of "+p.ID), 2))
	}
	if m := r.recv(); m.T != ui.MsgToast || m.Text != "resynced" {
		t.Fatalf("after the pictures: %s %s, want OnResync's toast", m.T, m.Cap)
	}
	later := laterMsgs[1]
	r.write(append(answers, later.m)...)
	if got := r.next(); got != later.heard {
		t.Fatalf("%q ran for a picture put again", got)
	}
	if n := imageFDs(t) - before; n != len(pics) {
		t.Fatalf("%d descriptors of the pictures' memfds held after the resync, want %d", n, len(pics))
	}
	r.hangUp()
	if n := imageFDs(t) - before; n != 0 {
		t.Fatalf("%d descriptors of the pictures' memfds held after the end", n)
	}
}

// Only the pictures the Shell still has are put again: not one dropped,
// refused, put for a page that has since left the stack (replaced,
// popped, reset away), or put again in data or from a file that could
// change. One put for a page not on the stack yet is, as the Shell keeps
// it for when that page comes. What is let go is closed at once.
func TestGonePicturesNotPutAgain(t *testing.T) {
	before := imageFDs(t)
	r := newOrderRig(t)
	r.a.OnResync = func() { r.a.Toast("resynced") }
	r.a.OnPopped = func(id string) { r.heard <- "popped " + id }
	plain, err := os.CreateTemp(t.TempDir(), "plain")
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	if _, err := plain.WriteString("plain"); err != nil {
		t.Fatal(err)
	}
	pics := []ui.ImagePutArgs{{ID: "kept"}, {ID: "onmain", Screen: "main"}, {ID: "popped", Screen: "chat"}, {ID: "replaced", Screen: "photo"},
		{ID: "dropped"}, {ID: "refused"}, {ID: "later", Screen: "detail"}, {ID: "data"}}
	r.a.Post(func() {
		r.a.Reset(ui.Screen{ID: "main"})
		r.a.Push(ui.Screen{ID: "chat"})
		r.a.Push(ui.Screen{ID: "photo"})
		for _, p := range pics {
			r.a.PutImage(p.ID, []byte(p.ID), p.Screen, func(_ ui.ImageInfo, err error) { r.heard <- strings.TrimSpace(p.ID + " " + Reason(err)) })
		}
		r.a.DropImage("dropped")
		r.a.Go(ui.CapImagePut, ui.ImagePutArgs{ID: "data", Data: "ZGF0YQ=="}, nil, nil)
		r.a.GoFiles(ui.CapImagePut, ui.ImagePutArgs{ID: "plain"}, []*os.File{plain}, nil, nil)
		r.a.Replace(ui.Screen{ID: "photo2"})
	})
	r.pages("reset main", "push chat", "push photo")
	for _, p := range pics {
		m := r.put(p, p.ID)
		if p.ID == "refused" {
			r.write(ui.Msg{T: ui.MsgRes, Req: m.Req, Err: "picture damaged"})
		} else {
			r.write(putAnswer(m, 1))
		}
	}
	r.write(reply(r.req(ui.CapImageDrop), 0))
	r.write(putAnswer(r.req(ui.CapImagePut), 1))
	r.write(putAnswer(r.put(ui.ImagePutArgs{ID: "plain"}, "plain"), 1))
	r.pages("replace photo2")
	for _, p := range pics {
		want := p.ID
		if p.ID == "refused" {
			want += " picture damaged"
		}
		if got := r.next(); got != want {
			t.Fatalf("ran %q, want %q", got, want)
		}
	}
	r.write(ui.Msg{T: ui.MsgPopped, ScreenID: "photo2"}, ui.Msg{T: ui.MsgPopped, ScreenID: "chat"})
	for _, want := range []string{"popped photo2", "popped chat"} {
		if got := r.next(); got != want {
			t.Fatalf("ran %q, want %q", got, want)
		}
	}
	r.a.Post(func() {
		r.a.Reset(ui.Screen{ID: "home"})
		r.heard <- "home"
	})
	r.pages("reset home")
	if got := r.next(); got != "home" {
		t.Fatalf("ran %q", got)
	}
	if n := imageFDs(t) - before; n != 2 {
		t.Fatalf("%d descriptors of the pictures' memfds held, want 2 (kept, later)", n)
	}
	r.write(ui.Msg{T: ui.MsgResync})
	r.pages("reset home")
	r.write(putAnswer(r.put(ui.ImagePutArgs{ID: "kept"}, "kept"), 1))
	r.write(putAnswer(r.put(ui.ImagePutArgs{ID: "later", Screen: "detail"}, "later"), 1))
	if m := r.recv(); m.T != ui.MsgToast {
		t.Fatalf("after the pictures: %s %s %s, want OnResync's toast", m.T, m.Cap, m.Args)
	}
	r.hangUp()
	if n := imageFDs(t) - before; n != 0 {
		t.Fatalf("%d descriptors of the pictures' memfds held after the end", n)
	}
}

// A put the Shell before never answered is put again rather than failed:
// done runs once, with the new Shell's answer (an answer to the request
// it was sent in is not taken); other calls fail as before.
func TestUnansweredPutAfterAResync(t *testing.T) {
	r := newOrderRig(t)
	r.a.OnResync = func() { r.heard <- "resync" }
	r.a.Post(func() {
		r.a.PutImage("p", []byte("p"), "", func(info ui.ImageInfo, err error) { r.heard <- fmt.Sprintf("done %d %v", info.W, err) })
		r.a.Go("test.get", nil, nil, func(err error) { r.heard <- "get: " + Reason(err) })
	})
	first := r.put(ui.ImagePutArgs{ID: "p"}, "p")
	r.req("test.get")
	r.write(ui.Msg{T: ui.MsgResync})
	again := r.put(ui.ImagePutArgs{ID: "p"}, "p")
	if again.Req == first.Req {
		t.Fatalf("put again as request %d, the one the Shell before had", again.Req)
	}
	for _, want := range []string{"resync", "get: the shell restarted"} {
		if got := r.next(); got != want {
			t.Fatalf("ran %q, want %q", got, want)
		}
	}
	later := laterMsgs[1]
	r.write(putAnswer(first, 1), putAnswer(again, 2), later.m)
	for _, want := range []string{"done 2 <nil>", later.heard} {
		if got := r.next(); got != want {
			t.Fatalf("ran %q, want %q", got, want)
		}
	}
	r.hangUp()
}

// A kept memfd's pages stay in the app's memory: the SDK keeps at most
// ui.ImageBytesMax of them, letting the oldest go first.
func TestPictureBytesKeptAtMost(t *testing.T) {
	before := imageFDs(t)
	r := newOrderRig(t)
	r.a.OnResync = func() { r.a.Toast("resynced") }
	big := func(i int) string { return strings.Repeat(string(rune('a'+i)), ui.ImageBytesMax*3/8) }
	r.a.Post(func() {
		for i := range 3 {
			r.a.PutImage(fmt.Sprint("big", i), []byte(big(i)), "", nil)
		}
		r.heard <- "put"
	})
	for i := range 3 {
		r.write(putAnswer(r.put(ui.ImagePutArgs{ID: fmt.Sprint("big", i)}, big(i)), 1))
	}
	if got := r.next(); got != "put" {
		t.Fatalf("ran %q", got)
	}
	if held := imageFDs(t) - before; held != 2 {
		t.Fatalf("%d descriptors of the pictures' memfds held, want 2", held)
	}
	r.write(ui.Msg{T: ui.MsgResync})
	r.put(ui.ImagePutArgs{ID: "big1"}, big(1))
	r.put(ui.ImagePutArgs{ID: "big2"}, big(2))
	if m := r.recv(); m.T != ui.MsgToast {
		t.Fatalf("after the pictures: %s %s %s, want OnResync's toast", m.T, m.Cap, m.Args)
	}
	r.hangUp()
	if held := imageFDs(t) - before; held != 0 {
		t.Fatalf("%d descriptors of the pictures' memfds held after the end", held)
	}
}

// The SDK keeps at most ui.ImagesMax pictures, the Shell's own limit on
// an app's: one more lets the oldest go, and it is not put again.
func TestPicturesKeptAtMost(t *testing.T) {
	before := imageFDs(t)
	r := newOrderRig(t)
	r.a.OnResync = func() { r.a.Toast("resynced") }
	n := ui.ImagesMax + 1
	r.a.Post(func() {
		for i := range n {
			r.a.PutImage(fmt.Sprint("p", i), []byte{byte(i)}, "", nil)
		}
		r.heard <- "put"
	})
	for i := range n {
		r.write(putAnswer(r.put(ui.ImagePutArgs{ID: fmt.Sprint("p", i)}, string([]byte{byte(i)})), 1))
	}
	if got := r.next(); got != "put" {
		t.Fatalf("ran %q", got)
	}
	if held := imageFDs(t) - before; held != ui.ImagesMax {
		t.Fatalf("%d descriptors of the pictures' memfds held, want %d", held, ui.ImagesMax)
	}
	r.write(ui.Msg{T: ui.MsgResync})
	for i := 1; i < n; i++ {
		r.put(ui.ImagePutArgs{ID: fmt.Sprint("p", i)}, string([]byte{byte(i)}))
	}
	if m := r.recv(); m.T != ui.MsgToast {
		t.Fatalf("after the pictures: %s %s %s, want OnResync's toast", m.T, m.Cap, m.Args)
	}
	r.hangUp()
	if held := imageFDs(t) - before; held != 0 {
		t.Fatalf("%d descriptors of the pictures' memfds held after the end", held)
	}
}
