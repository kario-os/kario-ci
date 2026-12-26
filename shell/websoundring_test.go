package shell

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/audio"
)

// kariosink's ring (webview/soundring.h, built here without GStreamer as
// webview/soundring_test.c) is audio/ring.go's. The test is phone-webview
// on the other end of the C side's socket and phone-audiod on the other
// side of its rings.
type soundRingC struct {
	t    *testing.T
	in   io.WriteCloser
	out  *bufio.Reader
	sock int
}

func startSoundRingC(t *testing.T) *soundRingC {
	t.Helper()
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no cc: soundring.h not built")
	}
	bin := filepath.Join(t.TempDir(), "soundring_test")
	if out, err := exec.Command(cc, "-O2", "-Wall", "-Wextra", "-Werror", "-o", bin, "../webview/soundring_test.c").CombinedOutput(); err != nil {
		t.Fatalf("cc soundring_test.c: %v\n%s", err, out)
	}
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	child := os.NewFile(uintptr(fds[1]), "sound-socket")
	defer child.Close()
	cmd := exec.Command(bin)
	cmd.ExtraFiles = []*os.File{child}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		in.Close()
		_ = cmd.Wait()
		unix.Close(fds[0])
	})
	return &soundRingC{t: t, in: in, out: bufio.NewReader(out), sock: fds[0]}
}

func (s *soundRingC) send(cmd string) {
	s.t.Helper()
	if _, err := fmt.Fprintln(s.in, cmd); err != nil {
		s.t.Fatalf("soundring_test %s: %v", cmd, err)
	}
}

func (s *soundRingC) answer(cmd string) string {
	s.t.Helper()
	line, err := s.out.ReadString('\n')
	if err != nil {
		s.t.Fatalf("soundring_test %s: no answer: %v", cmd, err)
	}
	return strings.TrimSuffix(line, "\n")
}

func (s *soundRingC) do(cmd string) string {
	s.t.Helper()
	s.send(cmd)
	return s.answer(cmd)
}

// want runs cmd and fails the test unless it answers want.
func (s *soundRingC) want(cmd, want string) {
	s.t.Helper()
	if got := s.do(cmd); got != want {
		s.t.Fatalf("soundring_test %s: %q, want %q", cmd, got, want)
	}
}

// message is what the C side sent next on its socket, with its fd if any.
func (s *soundRingC) message() (string, *os.File) {
	s.t.Helper()
	buf, oob := make([]byte, 64), make([]byte, unix.CmsgSpace(4))
	n, oobn, _, _, err := unix.Recvmsg(s.sock, buf, oob, 0)
	if err != nil {
		s.t.Fatalf("no message from soundring_test: %v", err)
	}
	var f *os.File
	if cms, _ := unix.ParseSocketControlMessage(oob[:oobn]); len(cms) == 1 {
		if fds, _ := unix.ParseUnixRights(&cms[0]); len(fds) == 1 {
			f = os.NewFile(uintptr(fds[0]), "ring")
		}
	}
	return string(buf[:n]), f
}

// ask has the C side ask for a ring as kariosink does, answers it with
// reply and f (if not nil) as phone-webview would, and is what it says.
func (s *soundRingC) ask(reply string, f *os.File) string {
	s.t.Helper()
	s.send("ask")
	if m, got := s.message(); m != "open" || got != nil {
		s.t.Fatalf("kariosink asked for a ring with %q", m)
	}
	var oob []byte
	if f != nil {
		oob = unix.UnixRights(int(f.Fd()))
	}
	if err := unix.Sendmsg(s.sock, []byte(reply), oob, nil, 0); err != nil {
		s.t.Fatal(err)
	}
	return s.answer("ask")
}

func readRing(t *testing.T, r *audio.RingBuf, max int) []int16 {
	t.Helper()
	buf := make([]int16, max)
	return buf[:r.Read(buf)]
}

func wantSamples(t *testing.T, what string, got []int16, first, n int) {
	t.Helper()
	if len(got) != n {
		t.Fatalf("%s: %d samples, want %d", what, len(got), n)
	}
	for i, v := range got {
		if v != int16(first+i) {
			t.Fatalf("%s: sample %d is %d, want %d", what, i, v, int16(first+i))
		}
	}
}

func soundRingOf(t *testing.T, frames int) (*os.File, *audio.RingBuf) {
	t.Helper()
	f, err := audio.NewRingFile("test", frames)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	r, err := audio.MapRing(f)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return f, r
}

// kariosink maps a ring phone-audiod made (audio.NewRingFile) and writes it
// as RingBuf.Write does: phone-audiod reads every sample in its place,
// across the capacity's wrap; it waits no more than kariosink lets wait;
// its delay is what phone-audiod has not read; its reset takes back what
// waits but a tick; finishing is RingBuf.Finished; giving the ring back
// tells phone-webview.
func TestWebSoundRing(t *testing.T) {
	c := startSoundRingC(t)
	f, r := soundRingOf(t, 8)
	if got := c.ask("ring", f); got != "ring 8" {
		t.Fatalf("a ring of phone-audiod's: %q", got)
	}
	c.want("write 5 100", "5")
	if r.Buffered() != 5 {
		t.Fatalf("phone-audiod sees %d frames waiting, want 5", r.Buffered())
	}
	wantSamples(t, "the first write", readRing(t, r, 16), 100, 5)
	c.want("delay", "0")
	c.want("write 10 105", "8")
	wantSamples(t, "part of a full ring", readRing(t, r, 3), 105, 3)
	c.want("delay", "5")
	c.want("write 10 113", "3")
	wantSamples(t, "across the wrap", readRing(t, r, 16), 108, 8)

	c.want("write 10 200 3", "3")
	c.want("write 10 203 3", "0")
	wantSamples(t, "kept to 3 waiting", readRing(t, r, 1), 200, 1)
	c.want("write 10 203 3", "1")
	wantSamples(t, "kept to 3 waiting", readRing(t, r, 16), 201, 3)

	// A read position past the write position (a peer's) moves the
	// write position up to it, where RingBuf.Write would write nothing.
	mem, err := unix.Mmap(int(f.Fd()), 0, 64+2*8, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Munmap(mem)
	w := binary.LittleEndian.Uint64(mem[16:])
	binary.LittleEndian.PutUint64(mem[24:], w+3)
	c.want("delay", "0")
	c.want("write 3 300", "3")
	wantSamples(t, "after the read position went past", readRing(t, r, 16), 300, 3)

	c.want("finish", "ok")
	if !r.Finished() {
		t.Fatal("phone-audiod does not see the producer finished")
	}
	c.want("close", "ok")
	if m, got := c.message(); m != "close" || got != nil {
		t.Fatalf("giving the ring back said %q", m)
	}

	f2, r2 := soundRingOf(t, audio.Rate/10)
	if got := c.ask("ring", f2); got != "ring 4800" {
		t.Fatalf("a second ring: %q", got)
	}
	c.want("write 3000 0", "3000")
	wantSamples(t, "before the reset", readRing(t, r2, 100), 0, 100)
	c.want("drop", "960")
	if r2.Buffered() != 960 {
		t.Fatalf("after the reset phone-audiod sees %d frames waiting, want a tick's 960", r2.Buffered())
	}
	wantSamples(t, "the tick kept by the reset", readRing(t, r2, 4800), 100, 960)
	c.want("write 10 5000", "10")
	wantSamples(t, "after the reset", readRing(t, r2, 4800), 5000, 10)
	c.want("write 500 7000", "500")
	c.want("drop", "500")
	wantSamples(t, "less than a tick, kept", readRing(t, r2, 4800), 7000, 500)
}

// memfdRing is a memfd laid out as a ring's header says, sealed or not.
func memfdRing(t *testing.T, sealed bool, magic, version, rate, frames uint32, size int) *os.File {
	t.Helper()
	flags := unix.MFD_CLOEXEC
	if sealed {
		flags |= unix.MFD_ALLOW_SEALING
	}
	fd, err := unix.MemfdCreate("bad", flags)
	if err != nil {
		t.Skip(err)
	}
	f := os.NewFile(uintptr(fd), "bad")
	t.Cleanup(func() { f.Close() })
	if err := unix.Ftruncate(fd, int64(size)); err != nil {
		t.Fatal(err)
	}
	head := make([]byte, 16)
	for i, v := range []uint32{magic, version, rate, frames} {
		binary.LittleEndian.PutUint32(head[4*i:], v)
	}
	if size >= 16 {
		if _, err := f.WriteAt(head, 0); err != nil {
			t.Fatal(err)
		}
	}
	if sealed {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_ADD_SEALS, unix.F_SEAL_SHRINK|unix.F_SEAL_GROW); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// kariosink refuses what audio.MapRing refuses (a memfd that could shrink
// under its mapping, a size no ring has, a header not a ring's of its
// size), a ring of another rate than its caps', and an answer without one.
func TestWebSoundRingRefused(t *testing.T) {
	c := startSoundRingC(t)
	const magic, size = 0x474e5250, 64 + 2*8
	for _, k := range []struct {
		what  string
		reply string
		f     *os.File
		want  string
	}{
		{"not sealed", "ring", memfdRing(t, false, magic, 1, audio.Rate, 8, size), "refused the ring is not sealed against shrinking"},
		{"too small", "ring", memfdRing(t, true, magic, 1, audio.Rate, 8, 32), "refused the ring has a size no ring has"},
		{"too big", "ring", memfdRing(t, true, magic, 1, audio.Rate, 8, 64+2*audio.Rate*10+2), "refused the ring has a size no ring has"},
		{"another magic", "ring", memfdRing(t, true, magic+1, 1, audio.Rate, 8, size), "refused not a sound ring"},
		{"another version", "ring", memfdRing(t, true, magic, 2, audio.Rate, 8, size), "refused not a sound ring"},
		{"a capacity other than its size", "ring", memfdRing(t, true, magic, 1, audio.Rate, 9, size), "refused not a sound ring"},
		{"44.1 kHz", "ring", memfdRing(t, true, magic, 1, 44100, 8, size), "refused a ring of another rate"},
		{"none", "none", nil, "refused phone-webview has none for it"},
		{"ring without its memfd", "ring", nil, "refused phone-webview has none for it"},
	} {
		if got := c.ask(k.reply, k.f); got != k.want {
			t.Errorf("%s: %q, want %q", k.what, got, k.want)
		}
	}
	f, _ := soundRingOf(t, 8)
	if got := c.ask("ring", f); got != "ring 8" {
		t.Errorf("a ring after the refused ones: %q", got)
	}
}

// The ring phone-webview's fake audiod makes and hands over is one
// audio.NewRingFile would make (sealed alike, the same header), which
// audio.MapRing takes; what a producer writes into it the fake reads.
func TestWebSoundRingGiven(t *testing.T) {
	c := startSoundRingC(t)
	c.want(fmt.Sprintf("give %d", audio.Rate*2), "ok")
	m, f := c.message()
	if m != "ring" || f == nil {
		t.Fatalf("the fake audiod's ring came as %q (memfd %v)", m, f != nil)
	}
	defer f.Close()
	ref, _ := soundRingOf(t, audio.Rate*2)
	want, _ := unix.FcntlInt(ref.Fd(), unix.F_GET_SEALS, 0)
	if seals, err := unix.FcntlInt(f.Fd(), unix.F_GET_SEALS, 0); err != nil || seals != want {
		t.Errorf("the fake audiod's ring has seals %#x (%v), audio.NewRingFile's %#x", seals, err, want)
	}
	head, ours := make([]byte, 64), make([]byte, 64)
	if _, err := f.ReadAt(head, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := ref.ReadAt(ours, 0); err != nil {
		t.Fatal(err)
	}
	if string(head) != string(ours) {
		t.Errorf("the fake audiod's header %x, audio.NewRingFile's %x", head, ours)
	}
	r, err := audio.MapRing(f)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if r.Cap() != audio.Rate*2 {
		t.Errorf("capacity %d", r.Cap())
	}
	if n := r.Write([]int16{1, -2, 3, -4, 5}); n != 5 {
		t.Fatalf("wrote %d", n)
	}
	c.want("read 10", "5 1 -2 3 -4 5")
	c.want("read 10", "0")
	c.want("finished", "0")
	r.Finish()
	c.want("finished", "1")
}

// The sound socket is in the app's web run directory, whose path may be
// longer than a socket's address holds; it is reached all the same.
func TestWebSoundSocket(t *testing.T) {
	c := startSoundRingC(t)
	short := t.TempDir()
	c.want("pair "+short, "ok")
	long := filepath.Join(short, strings.Repeat("d", 120))
	if err := os.Mkdir(long, 0o700); err != nil {
		t.Fatal(err)
	}
	if n := len(filepath.Join(long, "kario-sound")); n < len(syscall.RawSockaddrUnix{}.Path) {
		t.Fatalf("the long path is %d bytes", n)
	}
	c.want("pair "+long, "ok")
	if got := c.do("pair " + filepath.Join(short, "none")); !strings.HasPrefix(got, "listen: ") {
		t.Errorf("listening in a directory that is not there: %q", got)
	}
}
