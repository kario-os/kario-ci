package jsrt

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/ui"
)

// memFileApp writes MemFiles (kario.memFile) as the test's actions say,
// each answer a toast.
const memFileApp = `import * as kario from "kario";

const say = (t) => kario.toast(t);
const utf8 = new TextEncoder();
const text = (b) => new TextDecoder().decode(b);
const caught = (f) => {
  try {
    return String(f());
  } catch (e) {
    return e.name + " " + e.message;
  }
};
let f;

kario.on("start", () => kario.reset({ id: "main", title: "main", body: [{ kind: "text", text: "main" }] }));
kario.on("resync", () => say("resynced"));

const actions = {
  // fill: MemFiles until there is no more room among the 64 files open.
  fill() {
    const held = [];
    let why = "";
    try {
      for (;;) held.push(kario.memFile());
    } catch (e) {
      why = e.message;
    }
    for (const g of held) g.close();
    return held.length + " " + why;
  },
  // make: a MemFile written in parts, one byte written over, read back.
  make() {
    f = kario.memFile();
    const counts = [f.write(utf8.encode("hello ")), f.write(utf8.encode("world").slice().buffer), f.write(new Uint8Array([72]), 0)];
    return [Object.prototype.toString.call(f), counts, f.size, f.sealed, text(f.read(5)), text(f.readAll()), text(f.read())].join("|");
  },
  // send: hands it over half written, as video.open's video.
  async send() {
    const r = await kario.call("video.open", { size: 21, ranges: [[0, f.size]] }, { files: [f] });
    return "sent " + r.player + " open " + !f.closed;
  },
  // more: writes on after the hand-over, at the end and past it.
  more: () => [f.write(utf8.encode(" again")), f.write(utf8.encode("!"), 20), f.size].join("|"),
  // seal: no more writes, for the app and for whoever has the file.
  seal() {
    f.seal();
    return [f.sealed, caught(() => f.write(utf8.encode("x"))), caught(() => f.seal()), f.size, text(f.readAll().subarray(0, 5))].join("|");
  },
  close() {
    f.close();
    return "closed " + f.closed;
  },
  // bad: what write refuses, and a closed MemFile.
  bad() {
    const g = kario.memFile();
    const one = new Uint8Array(1);
    const out = [
      caught(() => g.write("text")),
      caught(() => g.write()),
      caught(() => g.write(one, -1)),
      caught(() => g.write(one, 1.5)),
      caught(() => g.write(one, "x")),
      caught(() => g.write(new Uint8Array(0))),
      caught(() => g.write(new ArrayBuffer(0), 3)),
      g.size,
    ];
    g.close();
    out.push(caught(() => g.write(one)), caught(() => g.seal()), caught(() => g.sealed), g.closed);
    return out.join("|");
  },
  // picture: puts a MemFile holding "picture <id>" as the picture id,
  // sealed or not, and closes it once the system has answered.
  async picture(v) {
    const [id, how] = v.split(" ");
    const g = kario.memFile();
    g.write(utf8.encode("picture " + id));
    if (how === "sealed") g.seal();
    try {
      const r = await kario.call("image.put", { id }, { files: [g] });
      return "put " + r.id;
    } finally {
      g.close();
    }
  },
};
kario.on("action", (e) => {
  Promise.resolve()
    .then(() => actions[e.action](e.value))
    .then(say, (err) => say("failed " + err.name + " " + err.message));
});
`

const memSeals = unix.F_SEAL_SHRINK | unix.F_SEAL_GROW | unix.F_SEAL_WRITE | unix.F_SEAL_SEAL

func seals(t *testing.T, f *os.File) int {
	t.Helper()
	n, err := unix.FcntlInt(f.Fd(), unix.F_GET_SEALS, 0)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func contents(t *testing.T, f *os.File) string {
	t.Helper()
	b, err := io.ReadAll(io.NewSectionReader(f, 0, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMemFile(t *testing.T)     { testMemFile(t, jsrtEngine(t)) }
func TestNodeMemFile(t *testing.T) { testMemFile(t, nativeNodeEngine(t)) }

// kario.memFile() is a KarioFile of a new memfd the app writes: in parts,
// at the end by default or at a byte (pwrite: read() goes on where it
// was), handed over with a call half written as any KarioFile, the
// system's descriptor the same file (what the app writes after shows
// through it), sealed against writes for both sides. It counts among the
// 64 files open, and write says what it refuses.
func testMemFile(t *testing.T, start engine) {
	main := filepath.Join(t.TempDir(), "main.js")
	if err := os.WriteFile(main, []byte(memFileApp), 0o644); err != nil {
		t.Fatal(err)
	}
	s := start(t, t.TempDir(), "en", main)
	s.hello("", nil)
	s.screenText("main")
	base := s.openFDs()
	tooMany := "too many files open from replies (at most 64): close() the ones done with"
	if got := s.do("fill", ""); got != "64 "+tooMany {
		t.Fatalf("fill: %q", got)
	}
	s.fdsBack(base)

	if got, want := s.do("make", ""), "[object KarioFile]|6,5,1|11|false|Hello|Hello world| world"; got != want {
		t.Fatalf("make:\n got %q\nwant %q", got, want)
	}
	s.send(action("send"))
	req := s.expect(ui.MsgReq)
	files := s.filesOf(req.Req)
	if req.Cap != ui.CapVideoOpen || string(req.Args) != `{"size":21,"ranges":[[0,11]]}` || req.FDs != 1 || len(files) != 1 {
		t.Fatalf("request %+v with %d files", req, len(files))
	}
	sent := files[0]
	defer sent.Close()
	if l, _ := os.Readlink("/proc/self/fd/" + strconv.Itoa(int(sent.Fd()))); !strings.HasPrefix(l, "/memfd:kario-file ") {
		t.Errorf("the file sent is %q, want a memfd named kario-file", l)
	}
	if c, n := contents(t, sent), seals(t, sent); c != "Hello world" || n != 0 {
		t.Fatalf("the file sent holds %q, seals %#x; want the 11 bytes written, no seals", c, n)
	}
	s.send(ui.Msg{T: ui.MsgRes, Req: req.Req, OK: true, Data: json.RawMessage(`{"player":"p1"}`)})
	if got := s.toast(); got != "sent p1 open true" {
		t.Fatalf("send: %q; log:\n%s", got, s.log())
	}

	if got := s.do("more", ""); got != "6|1|21" {
		t.Fatalf("more: %q", got)
	}
	if c := contents(t, sent); c != "Hello world again\x00\x00\x00!" {
		t.Fatalf("after more the system's file holds %q", c)
	}
	if got, want := s.do("seal", ""), "true|TypeError KarioFile.write: the file is sealed|undefined|21|Hello"; got != want {
		t.Fatalf("seal:\n got %q\nwant %q", got, want)
	}
	if n := seals(t, sent); n&memSeals != memSeals {
		t.Fatalf("sealed, the system's file has the seals %#x, want %#x", n, memSeals)
	}
	if _, err := sent.WriteAt([]byte("x"), 0); err == nil {
		t.Fatal("the system wrote to the sealed file")
	}
	if got := s.do("close", ""); got != "closed true" {
		t.Fatalf("close: %q", got)
	}
	if c := contents(t, sent); c != "Hello world again\x00\x00\x00!" {
		t.Fatalf("the app's close left the system %q", c)
	}

	notBytes := "TypeError KarioFile.write: the bytes are an ArrayBuffer or a view on one"
	badAt := "RangeError KarioFile.write: at is a byte of the file, a whole number from 0"
	if got, want := s.do("bad", ""), strings.Join([]string{notBytes, notBytes, badAt, badAt, badAt, "0", "0", "0",
		"TypeError KarioFile.write: the file is closed", "TypeError KarioFile.seal: the file is closed",
		"TypeError KarioFile.sealed: the file is closed", "true"}, "|"); got != want {
		t.Fatalf("bad:\n got %q\nwant %q", got, want)
	}
	s.fdsBack(base)
	if l := s.log(); strings.Contains(l, "unhandled") {
		t.Errorf("log:\n%s", l)
	}
}

// Without kario-native.node (no C compiler) Node.js makes no memfd:
// memFile throws and says why.
func TestNodeMemFileWithoutAddon(t *testing.T) {
	main := filepath.Join(t.TempDir(), "main.js")
	if err := os.WriteFile(main, []byte(memFileApp), 0o644); err != nil {
		t.Fatal(err)
	}
	s := nodeEngine(t)(t, t.TempDir(), "en", main)
	s.hello("", nil)
	s.screenText("main")
	if got := s.do("make", ""); !strings.HasPrefix(got, "failed Error memFile: Node.js makes a memfd through kario-native.node") {
		t.Fatalf("%q", got)
	}
}

func TestMemFilePictures(t *testing.T)     { testMemFilePictures(t, jsrtEngine(t)) }
func TestNodeMemFilePictures(t *testing.T) { testMemFilePictures(t, nativeNodeEngine(t)) }

// A picture put in a sealed MemFile is put again for a new Shell (resync),
// from the runtime's own descriptor of it, as a cached file's; one put in
// a MemFile not sealed, which the app could change since, is not (the
// app's resync handler puts it again).
func testMemFilePictures(t *testing.T, start engine) {
	main := filepath.Join(t.TempDir(), "main.js")
	if err := os.WriteFile(main, []byte(memFileApp), 0o644); err != nil {
		t.Fatal(err)
	}
	s := start(t, t.TempDir(), "en", main)
	s.hello("", nil)
	s.screenText("main")
	base := s.openFDs()
	put := func(id, how string) {
		t.Helper()
		s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "picture", Value: id + " " + how})
		req := s.expect(ui.MsgReq)
		files := s.filesOf(req.Req)
		for _, f := range files {
			if c := contents(t, f); c != "picture "+id {
				t.Errorf("%s: the file holds %q", id, c)
			}
			f.Close()
		}
		if req.Cap != ui.CapImagePut || string(req.Args) != `{"id":"`+id+`"}` || len(files) != 1 {
			t.Fatalf("%s: request %+v with %d files", id, req, len(files))
		}
		s.answerPut(req.Req, id, "")
		if got := s.toast(); got != "put "+id {
			t.Fatalf("%s: %q; log:\n%s", id, got, s.log())
		}
	}
	put("o", "open")
	put("s", "sealed")
	s.fdsBack(base + 1)
	s.send(ui.Msg{T: ui.MsgResync})
	if m := s.nextIs(ui.MsgReset); m.Screen == nil || m.Screen.ID != "main" {
		t.Fatalf("reset %+v", m.Screen)
	}
	m := s.nextIs(ui.MsgReq)
	files := s.filesOf(m.Req)
	if m.Cap != ui.CapImagePut || string(m.Args) != `{"id":"s"}` || len(files) != 1 {
		t.Fatalf("put again %+v with %d files, want the sealed s alone", m, len(files))
	}
	if c := contents(t, files[0]); c != "picture s" {
		t.Errorf("put again: the file holds %q", c)
	}
	files[0].Close()
	if got := s.nextIs(ui.MsgToast).Text; got != "resynced" {
		t.Fatalf("after the sealed picture: %q, want no other", got)
	}
}
