package jsrt

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// pictureApp puts cached files as pictures and changes its pages as the
// test's actions say, each answer a toast.
const pictureApp = `import * as kario from "kario";

const { cache } = kario;
const say = (t) => kario.toast(t);
const page = (id) => ({ id, title: id, body: [{ kind: "text", text: id }] });
let answers = 0;

// picture is n bytes that tell one picture from another (seed).
function picture(n, seed) {
  const b = new Uint8Array(n).fill(seed);
  for (let i = 0; i < Math.min(n, 4096); i++) b[i] = (i * 31 + seed) & 0xff;
  return b;
}

// put caches n bytes and puts that file as the picture id (for screen, if
// any), closing it once the system has answered.
async function put(id, screen, n = 3000) {
  await cache.put(id, picture(n, id.charCodeAt(0)));
  const f = await cache.get(id);
  try {
    const r = await kario.call("image.put", screen ? { id, screen } : { id }, { files: [f] });
    answers++;
    return "put " + id + " " + r.w + "x" + r.h;
  } catch (e) {
    return "put " + id + ": " + e.message;
  } finally {
    f.close();
  }
}

kario.on("start", () => kario.reset(page("main")));
kario.on("resync", () => say("resynced"));
kario.on("popped", (id) => say("popped " + id));

const actions = {
  async put(v) {
    const [id, screen] = v.split(" ");
    say(await put(id, screen));
  },
  async many(v) {
    for (let i = 0; i < Number(v); i++) await put("p" + i, "", 100);
    say("many " + v);
  },
  async big() {
    for (let i = 0; i < 3; i++) await put("big" + i, "", 3 << 20);
    say("big");
  },
  async data(id) {
    const r = await kario.call("image.put", { id, data: "AAAA" });
    say("data " + r.id);
  },
  async drop(id) {
    const r = await kario.call("image.drop", { id });
    say("drop " + r.dropped);
  },
  push: (id) => kario.push(page(id)),
  replace: (id) => kario.replace(page(id)),
  reset: (id) => kario.reset(page(id)),
  pop: () => kario.pop(),
  copy() {
    kario.call("clipboard.set", { text: "x" }).catch((e) => say("copy " + e.message));
  },
  answers: () => say("answers " + answers),
};
kario.on("action", (e) => actions[e.action](e.value));
`

// picture is what pictureApp caches for id (n bytes).
func picture(n int, id string) []byte {
	seed := id[0]
	b := bytes.Repeat([]byte{seed}, n)
	for i := 0; i < min(n, 4096); i++ {
		b[i] = byte(i*31 + int(seed))
	}
	return b
}

func startPictures(t *testing.T, start engine) (*shell, string) {
	t.Helper()
	main := filepath.Join(t.TempDir(), "main.js")
	if err := os.WriteFile(main, []byte(pictureApp), 0o644); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	s := start(t, data, "en", main)
	s.hello("", nil)
	s.screenText("main")
	return s, data
}

// next is the app's next message, whatever it is.
func (s *shell) next() ui.Msg {
	s.t.Helper()
	select {
	case m, ok := <-s.msgs:
		if !ok {
			s.t.Fatalf("the app exited; log:\n%s", s.log())
		}
		return m
	case <-time.After(15 * time.Second):
		s.t.Fatalf("nothing from the app; log:\n%s", s.log())
	}
	return ui.Msg{}
}

// nextIs is the app's next message, which is of type typ.
func (s *shell) nextIs(typ string) ui.Msg {
	s.t.Helper()
	m := s.next()
	if m.T != typ {
		s.t.Fatalf("%+v, want %s; log:\n%s", m, typ, s.log())
	}
	return m
}

// answerPut answers image.put req for id: with err when there is one.
func (s *shell) answerPut(req int, id, err string) {
	s.t.Helper()
	if err != "" {
		s.send(ui.Msg{T: ui.MsgRes, Req: req, Err: err})
		return
	}
	s.send(ui.Msg{T: ui.MsgRes, Req: req, OK: true, Data: json.RawMessage(fmt.Sprintf(`{"id":%q,"w":3,"h":2,"mime":"image/png"}`, id))})
}

// putIs takes the next message, image.put of id for screen with one file
// holding n of picture's bytes, and returns its request.
func (s *shell) putIs(id, screen string, n int) int {
	s.t.Helper()
	m := s.nextIs(ui.MsgReq)
	files := s.filesOf(m.Req)
	defer func() {
		for _, f := range files {
			f.Close()
		}
	}()
	args, _ := json.Marshal(ui.ImagePutArgs{ID: id, Screen: screen})
	if m.Cap != ui.CapImagePut || string(m.Args) != string(args) || m.FDs != 1 || len(files) != 1 {
		s.t.Fatalf("%+v with %d files, want %s %s with one", m, len(files), ui.CapImagePut, args)
	}
	got, err := io.ReadAll(io.NewSectionReader(files[0], 0, 4<<20))
	if err != nil || !bytes.Equal(got, picture(n, id)) {
		s.t.Fatalf("%s: the file holds %d bytes (%v), want the %d put", id, len(got), err, n)
	}
	return m.Req
}

// put has the app put the cached picture id for screen, answered.
func (s *shell) put(id, screen string) {
	s.t.Helper()
	s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "put", Value: strings.TrimSpace(id + " " + screen)})
	s.answerPut(s.putIs(id, screen, 3000), id, "")
	if got := s.nextIs(ui.MsgToast).Text; got != "put "+id+" 3x2" {
		s.t.Fatalf("put %s: %q", id, got)
	}
}

// page has the app send a page message of type typ and takes it.
func (s *shell) page(typ, id string) {
	s.t.Helper()
	s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: typ, Value: id})
	if m := s.nextIs(typ); m.Screen == nil || m.Screen.ID != id {
		s.t.Fatalf("%s %+v, want %s", typ, m.Screen, id)
	}
}

// heldPictures counts the app's descriptors of its cached entries' files
// (the cache's index aside).
func (s *shell) heldPictures(data string) int {
	s.t.Helper()
	dir, err := filepath.EvalSymlinks(filepath.Join(data, CacheDir))
	if err != nil {
		s.t.Fatal(err)
	}
	fds := filepath.Join("/proc", itoa(s.cmd.Process.Pid), "fd")
	es, err := os.ReadDir(fds)
	if err != nil {
		s.t.Fatal(err)
	}
	n := 0
	for _, e := range es {
		to, err := os.Readlink(filepath.Join(fds, e.Name()))
		if err == nil && filepath.Dir(to) == dir && !strings.HasPrefix(filepath.Base(to), CacheIndex) {
			n++
		}
	}
	return n
}

// heldAre fails the test unless the app holds want descriptors of its
// pictures' files (its own KarioFiles are closed before it says how a put
// went).
func (s *shell) heldAre(data string, want int, what string) {
	s.t.Helper()
	if n := s.heldPictures(data); n != want {
		s.t.Fatalf("%d descriptors of the pictures' files held, want %d (%s); log:\n%s", n, want, what, s.log())
	}
}

// A new Shell (resync) gets the pictures put in a file again, after the
// pages and before the app's handler, with their IDs, pages and bytes
// (a page not on the stack yet too: the Shell keeps it for that page);
// the app's put does not hear of it. The runtime holds one descriptor of
// each file (the same file the app put, closed since), as the Go SDK does
// (sdk/image.go).
func TestPicturesPutAgainAfterAResync(t *testing.T) { testPicturesPutAgain(t, jsrtEngine(t)) }

func TestNodePicturesPutAgainAfterAResync(t *testing.T) { testPicturesPutAgain(t, nativeNodeEngine(t)) }

func testPicturesPutAgain(t *testing.T, start engine) {
	s, data := startPictures(t, start)
	pics := [][2]string{{"a", ""}, {"b", "main"}, {"c", "later"}}
	for _, p := range pics {
		s.put(p[0], p[1])
	}
	s.heldAre(data, len(pics), "kept")
	s.send(ui.Msg{T: ui.MsgResync})
	if m := s.nextIs(ui.MsgReset); m.Screen == nil || m.Screen.ID != "main" {
		t.Fatalf("reset %+v", m.Screen)
	}
	var reqs []int
	for _, p := range pics {
		reqs = append(reqs, s.putIs(p[0], p[1], 3000))
	}
	if got := s.nextIs(ui.MsgToast).Text; got != "resynced" {
		t.Fatalf("after the pictures: %q", got)
	}
	for i, req := range reqs {
		s.answerPut(req, pics[i][0], "")
	}
	if got := s.do("answers", ""); got != "answers 3" {
		t.Fatalf("the app's puts heard %q", got)
	}
	s.heldAre(data, len(pics), "put again")
}

// What the Shell has let go is not put again: a picture dropped, refused,
// put again in data, or whose page was replaced, popped or reset away
// after it was on the stack. One put for no page and one for a page not
// on the stack yet are; the runtime holds their descriptors only.
func TestGonePicturesNotPutAgain(t *testing.T) { testGonePictures(t, jsrtEngine(t)) }

func TestNodeGonePicturesNotPutAgain(t *testing.T) { testGonePictures(t, nativeNodeEngine(t)) }

func testGonePictures(t *testing.T, start engine) {
	s, data := startPictures(t, start)
	s.put("dropped", "")
	s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "drop", Value: "dropped"})
	if m := s.nextIs(ui.MsgReq); m.Cap != ui.CapImageDrop {
		t.Fatalf("%+v", m)
	} else {
		s.send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: json.RawMessage(`{"dropped":true}`)})
	}
	s.nextIs(ui.MsgToast)

	s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "put", Value: "refused"})
	s.answerPut(s.putIs("refused", "", 3000), "refused", "picture damaged: no end")
	if got := s.nextIs(ui.MsgToast).Text; got != "put refused: picture damaged: no end" {
		t.Fatalf("%q", got)
	}

	s.page("push", "p1")
	s.put("replaced", "p1")
	s.page("replace", "p2")

	s.page("push", "p3")
	s.put("popped", "p3")
	s.send(ui.Msg{T: ui.MsgAction, ScreenID: "p3", Action: "pop"})
	s.nextIs(ui.MsgPop)
	s.send(ui.Msg{T: ui.MsgPopped, ScreenID: "p3"})
	if got := s.nextIs(ui.MsgToast).Text; got != "popped p3" {
		t.Fatalf("%q", got)
	}

	s.page("push", "p4")
	s.put("reset", "p4")
	s.page("reset", "main")

	s.put("data", "")
	s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "data", Value: "data"})
	if m := s.nextIs(ui.MsgReq); m.Cap != ui.CapImagePut || m.FDs != 0 {
		t.Fatalf("%+v", m)
	} else {
		s.answerPut(m.Req, "data", "")
	}
	s.nextIs(ui.MsgToast)

	s.put("later", "later")
	s.put("free", "")
	s.heldAre(data, 2, "kept: later, free")
	s.send(ui.Msg{T: ui.MsgResync})
	s.nextIs(ui.MsgReset)
	s.answerPut(s.putIs("later", "later", 3000), "later", "")
	s.answerPut(s.putIs("free", "", 3000), "free", "")
	if got := s.nextIs(ui.MsgToast).Text; got != "resynced" {
		t.Fatalf("after the pictures: %q", got)
	}
}

// A put the Shell before never answered goes to the new one again, under a
// request ID of its own, after the pages: the app's put hears the new
// Shell's answer, not one to the old ID. Another call still fails.
func TestUnansweredPutAfterAResync(t *testing.T) { testUnansweredPut(t, jsrtEngine(t)) }

func TestNodeUnansweredPutAfterAResync(t *testing.T) { testUnansweredPut(t, nativeNodeEngine(t)) }

func testUnansweredPut(t *testing.T, start engine) {
	s, data := startPictures(t, start)
	s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "put", Value: "u"})
	old := s.putIs("u", "", 3000)
	s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "copy"})
	s.nextIs(ui.MsgReq)
	s.send(ui.Msg{T: ui.MsgResync})
	s.nextIs(ui.MsgReset)
	req := s.putIs("u", "", 3000)
	if req == old {
		t.Fatalf("put again under its old request ID %d", old)
	}
	toasts := []string{s.nextIs(ui.MsgToast).Text, s.nextIs(ui.MsgToast).Text}
	if toasts[0] != "resynced" || toasts[1] != "copy the shell restarted" {
		t.Fatalf("toasts %q", toasts)
	}
	s.send(ui.Msg{T: ui.MsgRes, Req: old, OK: true, Data: json.RawMessage(`{"id":"u","w":9,"h":9,"mime":"image/png"}`)})
	s.answerPut(req, "u", "")
	if got := s.nextIs(ui.MsgToast).Text; got != "put u 3x2" {
		t.Fatalf("the app's put heard %q", got)
	}
	s.heldAre(data, 1, "put again")
}

// At most ui.ImagesMax pictures are kept, the oldest let go first with a
// line in the log: 65 put, 64 descriptors held, and the first not put
// again.
func TestPicturesKeptAtMost(t *testing.T) { testPicturesKeptAtMost(t, jsrtEngine(t)) }

func TestNodePicturesKeptAtMost(t *testing.T) { testPicturesKeptAtMost(t, nativeNodeEngine(t)) }

func testPicturesKeptAtMost(t *testing.T, start engine) {
	s, data := startPictures(t, start)
	n := ui.ImagesMax + 1
	s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "many", Value: itoa(n)})
	for i := range n {
		id := "p" + itoa(i)
		s.answerPut(s.putIs(id, "", 100), id, "")
	}
	if got := s.nextIs(ui.MsgToast).Text; got != "many "+itoa(n) {
		t.Fatalf("%q", got)
	}
	s.heldAre(data, ui.ImagesMax, "the most kept")
	if line := fmt.Sprintf(`image.put: %d pictures of %d KB kept for a new Shell at most; "p0" is let go`, ui.ImagesMax, ui.ImageBytesMax>>10); !s.logHas(line) {
		t.Errorf("no %q in the log:\n%s", line, s.log())
	}
	s.send(ui.Msg{T: ui.MsgResync})
	s.nextIs(ui.MsgReset)
	for i := 1; i < n; i++ {
		s.putIs("p"+itoa(i), "", 100)
	}
	if got := s.nextIs(ui.MsgToast).Text; got != "resynced" {
		t.Fatalf("after the pictures: %q", got)
	}
}

// At most ui.ImageBytesMax of files are kept: of three 3 MB pictures the
// first is let go, and the other two are put again.
func TestPictureBytesKeptAtMost(t *testing.T) { testPictureBytesKeptAtMost(t, jsrtEngine(t)) }

func TestNodePictureBytesKeptAtMost(t *testing.T) { testPictureBytesKeptAtMost(t, nativeNodeEngine(t)) }

func testPictureBytesKeptAtMost(t *testing.T, start engine) {
	s, data := startPictures(t, start)
	s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "big"})
	for i := range 3 {
		id := "big" + itoa(i)
		s.answerPut(s.putIs(id, "", 3<<20), id, "")
	}
	if got := s.nextIs(ui.MsgToast).Text; got != "big" {
		t.Fatalf("%q", got)
	}
	s.heldAre(data, 2, "two of 3 MB")
	if !s.logHas(`kept for a new Shell at most; "big0" is let go`) {
		t.Errorf("log:\n%s", s.log())
	}
	s.send(ui.Msg{T: ui.MsgResync})
	s.nextIs(ui.MsgReset)
	s.putIs("big1", "", 3<<20)
	s.putIs("big2", "", 3<<20)
	if got := s.nextIs(ui.MsgToast).Text; got != "resynced" {
		t.Fatalf("after the pictures: %q", got)
	}
}
